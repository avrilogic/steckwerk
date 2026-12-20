//go:build linux

package agent

import (
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	v1 "code.jeanavril.com/jean/steckwerk/gen/steckwerk/v1"
	"code.jeanavril.com/jean/steckwerk/internal/gpio"
	"code.jeanavril.com/jean/steckwerk/internal/identity"
	"code.jeanavril.com/jean/steckwerk/internal/l10n"
	"code.jeanavril.com/jean/steckwerk/internal/sd"
)

// pinConfig is a line as remembered on disk, so that a booting Pi puts its
// pins into their initial state without waiting for the server.
type pinConfig struct {
	Offset        uint32 `json:"offset"`
	Output        bool   `json:"output"`
	ActiveLow     bool   `json:"active_low"`
	InitialActive bool   `json:"initial_active"`
}

func (c pinConfig) gpio() gpio.Config {
	return gpio.Config{Output: c.Output, ActiveLow: c.ActiveLow}
}

func (c pinConfig) proto() *v1.GpioConfig {
	d := v1.GpioDirection_GPIO_DIRECTION_INPUT
	if c.Output {
		d = v1.GpioDirection_GPIO_DIRECTION_OUTPUT
	}
	return &v1.GpioConfig{Offset: c.Offset, Direction: d, ActiveLow: c.ActiveLow, InitialActive: c.InitialActive}
}

// pins holds the GPIO lines of one chip.
type pins struct {
	log   *slog.Logger
	chip  string
	file  string
	store *sd.Store

	mu       sync.Mutex
	wanted   map[uint32]pinConfig
	lines    map[uint32]*gpio.Line
	problems map[uint32]string
}

const fdPrefix = "gpio-"

// openPins takes over the lines systemd kept and requests the missing ones.
func openPins(log *slog.Logger, chip, dir string, store *sd.Store, kept map[string]int) (*pins, error) {
	p := &pins{
		log: log, chip: chip, file: filepath.Join(dir, "gpio.json"), store: store,
		wanted: map[uint32]pinConfig{}, lines: map[uint32]*gpio.Line{}, problems: map[uint32]string{},
	}
	if err := identity.ReadJSON(p.file, &p.wanted); err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.adopt(kept)
	p.apply()
	return p, nil
}

// adopt takes lines over from before a restart. How they are set up comes from
// the kernel, not from our file. A line that cannot be adopted is left open:
// closing it might switch the pin.
func (p *pins) adopt(kept map[string]int) {
	offsets := map[uint32]int{}
	for name, fd := range kept {
		if n, ok := strings.CutPrefix(name, fdPrefix); ok {
			if offset, err := strconv.ParseUint(n, 10, 32); err == nil {
				offsets[uint32(offset)] = fd
			}
		}
	}
	if len(offsets) == 0 {
		return
	}
	chip, err := gpio.Open(p.chip)
	if err != nil {
		p.log.Error("GPIOs not adopted", "err", err)
		return
	}
	defer chip.Close()
	infos, err := chip.Lines()
	if err != nil {
		p.log.Error("GPIOs not adopted", "err", err)
		return
	}
	for offset, fd := range offsets {
		if int(offset) >= len(infos) {
			continue
		}
		line, err := gpio.Adopt(fd, infos[offset].Config)
		if err != nil {
			p.log.Error("GPIO not adopted", "gpio", offset, "err", err)
			continue
		}
		p.lines[offset] = line
		p.log.Info("GPIO adopted without interruption", "gpio", offset)
	}
}

// set makes wanted the complete list of lines.
func (p *pins) set(wanted []pinConfig) error {
	if len(wanted) > sd.MaxStored {
		return fmt.Errorf(l10n.T("at most %d GPIOs", "höchstens %d GPIOs"), sd.MaxStored)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.wanted = map[uint32]pinConfig{}
	for _, w := range wanted {
		p.wanted[w.Offset] = w
	}
	if err := identity.WriteJSON(p.file, p.wanted); err != nil {
		p.log.Error("saving the GPIO list", "err", err)
	}
	for offset, line := range p.lines {
		if _, ok := p.wanted[offset]; ok {
			continue
		}
		delete(p.lines, offset)
		if err := p.store.Forget(fdName(offset)); err != nil && !errors.Is(err, sd.ErrNoSystemd) {
			p.log.Error("removing the GPIO from systemd", "gpio", offset, "err", err)
		}
		line.Close()
		p.log.Info("GPIO released", "gpio", offset)
	}
	p.apply()
	var all []string
	for _, o := range slices.Sorted(maps.Keys(p.problems)) {
		all = append(all, p.problems[o])
	}
	if len(all) > 0 {
		return errors.New(strings.Join(all, "; "))
	}
	return nil
}

func fdName(offset uint32) string { return fdPrefix + strconv.Itoa(int(offset)) }

// apply requests and changes lines until they are as wanted. A line that is so
// already is never touched.
func (p *pins) apply() {
	old := p.problems
	p.problems = map[uint32]string{}
	var chip *gpio.Chip
	for offset, w := range p.wanted {
		if err := p.applyOne(&chip, offset, w); err != nil {
			p.problems[offset] = err.Error()
			if old[offset] != err.Error() {
				p.log.Error("GPIO", "gpio", offset, "err", err)
			}
		}
	}
	if chip != nil {
		chip.Close()
	}
}

func (p *pins) applyOne(chip **gpio.Chip, offset uint32, w pinConfig) error {
	if line := p.lines[offset]; line != nil {
		if err := line.Reconfigure(w.gpio(), w.InitialActive); err != nil {
			return fmt.Errorf(l10n.T("changing GPIO %d: %w", "GPIO %d umstellen: %w"), offset, err)
		}
		return nil
	}
	if *chip == nil {
		c, err := gpio.Open(p.chip)
		if err != nil {
			return err
		}
		*chip = c
	}
	line, err := (*chip).Request(offset, w.gpio(), w.InitialActive)
	if err != nil {
		return err
	}
	p.lines[offset] = line
	err = p.store.Keep(fdName(offset), line.FD())
	if errors.Is(err, sd.ErrNoSystemd) {
		p.log.Warn("without systemd nobody holds the GPIO when the agent ends", "gpio", offset)
		return nil
	}
	if err != nil {
		return fmt.Errorf(l10n.T("GPIO %d would not survive a restart of the agent: %w", "GPIO %d würde einen Neustart des Agenten nicht überstehen: %w"), offset, err)
	}
	active, _ := line.Active()
	p.log.Info("GPIO taken", "gpio", offset, "active", active)
	return nil
}

func (p *pins) switchTo(offset uint32, active bool) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	line := p.lines[offset]
	if line == nil {
		return fmt.Errorf(l10n.T("GPIO %d is not held", "GPIO %d wird nicht gehalten"), offset)
	}
	if err := line.Set(active); err != nil {
		return err
	}
	p.log.Info("GPIO switched", "gpio", offset, "active", active)
	return nil
}

// report describes all lines of the chip for the server.
func (p *pins) report() []*v1.GpioLine {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.problems) > 0 {
		p.apply() // perhaps whoever used the line is gone by now
	}
	chip, err := gpio.Open(p.chip)
	if err != nil {
		return nil // no GPIO on this machine
	}
	defer chip.Close()
	infos, err := chip.Lines()
	if err != nil {
		p.log.Error("reading GPIOs", "err", err)
		return nil
	}
	out := make([]*v1.GpioLine, 0, len(infos))
	for _, i := range infos {
		l := &v1.GpioLine{Offset: i.Offset, Name: i.Name, UsedBy: i.Consumer, Problem: p.problems[i.Offset]}
		if w, ok := p.wanted[i.Offset]; ok {
			l.Config = w.proto()
		}
		if line := p.lines[i.Offset]; line != nil {
			l.Held = true
			if l.Active, err = line.Active(); err != nil {
				l.Problem = err.Error()
			}
		}
		out = append(out, l)
	}
	return out
}

func (p *pins) glance() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	b := make([]byte, 0, len(p.lines))
	for _, offset := range slices.Sorted(maps.Keys(p.lines)) {
		v := byte('0')
		if on, err := p.lines[offset].Active(); err != nil {
			v = '?'
		} else if on {
			v = '1'
		}
		b = append(b, v)
	}
	return string(b)
}
