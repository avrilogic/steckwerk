//go:build linux

// Package gpio talks to /dev/gpiochipN with the v2 ABI (Linux 5.10 and later).
//
// A line belongs to whoever holds its file descriptor. When the last copy is
// closed, the Raspberry Pi turns the pin into an input and a relay drops. The
// descriptors are therefore also kept by systemd, see package sd, and taken
// over again with Adopt after a restart.
package gpio

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"unsafe"

	"golang.org/x/sys/unix"

	"code.jeanavril.com/jean/steckwerk/internal/l10n"
)

// Consumer is the name the kernel shows for our lines.
const Consumer = "steckwerk"

const (
	flagUsed      = 1 << 0
	flagActiveLow = 1 << 1
	flagInput     = 1 << 2
	flagOutput    = 1 << 3

	attrOutputValues = 2
)

// The structs mirror include/uapi/linux/gpio.h. All fields are naturally
// aligned there, so the layout is the same on 32 and 64 bit.
type (
	chipInfo struct {
		Name, Label [32]byte
		Lines       uint32
	}
	lineAttribute struct {
		ID, Padding uint32
		Value       uint64
	}
	configAttribute struct {
		Attr lineAttribute
		Mask uint64
	}
	lineConfig struct {
		Flags    uint64
		NumAttrs uint32
		Padding  [5]uint32
		Attrs    [10]configAttribute
	}
	lineRequest struct {
		Offsets         [64]uint32
		Consumer        [32]byte
		Config          lineConfig
		NumLines        uint32
		EventBufferSize uint32
		Padding         [5]uint32
		FD              int32
	}
	lineValues struct{ Bits, Mask uint64 }
	lineInfo   struct {
		Name, Consumer [32]byte
		Offset         uint32
		NumAttrs       uint32
		Flags          uint64
		Attrs          [10]lineAttribute
		Padding        [4]uint32
	}
)

// ioctl numbers: _IOC(dir, 0xB4, nr, size).
func ioc(dir, nr, size uintptr) uintptr { return dir<<30 | size<<16 | 0xB4<<8 | nr }

var (
	reqChipInfo  = ioc(2, 0x01, unsafe.Sizeof(chipInfo{}))
	reqLineInfo  = ioc(3, 0x05, unsafe.Sizeof(lineInfo{}))
	reqGetLine   = ioc(3, 0x07, unsafe.Sizeof(lineRequest{}))
	reqSetConfig = ioc(3, 0x0D, unsafe.Sizeof(lineConfig{}))
	reqGetValues = ioc(3, 0x0E, unsafe.Sizeof(lineValues{}))
	reqSetValues = ioc(3, 0x0F, unsafe.Sizeof(lineValues{}))
)

func ioctl(fd int, req uintptr, arg unsafe.Pointer) error {
	for {
		_, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), req, uintptr(arg))
		switch errno {
		case 0:
			return nil
		case unix.EINTR:
		default:
			return errno
		}
	}
}

// Config says how a line is used. Values are logical: with ActiveLow, active
// means 0 V.
type Config struct {
	Output    bool
	ActiveLow bool
}

func (c Config) flags() uint64 {
	f := uint64(flagInput)
	if c.Output {
		f = flagOutput
	}
	if c.ActiveLow {
		f |= flagActiveLow
	}
	return f
}

func (c Config) line(active bool) lineConfig {
	lc := lineConfig{Flags: c.flags()}
	if c.Output {
		lc.NumAttrs = 1
		lc.Attrs[0] = configAttribute{Attr: lineAttribute{ID: attrOutputValues, Value: bit(active)}, Mask: 1}
	}
	return lc
}

func bit(b bool) uint64 {
	if b {
		return 1
	}
	return 0
}

// Info describes a line of a chip.
type Info struct {
	Offset   uint32
	Name     string
	Consumer string // who uses it; "" if free
	Config   Config
}

// Chip is an open /dev/gpiochipN.
type Chip struct{ f *os.File }

// Open opens a GPIO chip.
func Open(path string) (*Chip, error) {
	f, err := os.OpenFile(path, os.O_RDWR|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	return &Chip{f}, nil
}

// Close closes the chip. Lines taken from it stay ours.
func (c *Chip) Close() error { return c.f.Close() }

// Lines describes all lines of the chip.
func (c *Chip) Lines() ([]Info, error) {
	var ci chipInfo
	if err := ioctl(int(c.f.Fd()), reqChipInfo, unsafe.Pointer(&ci)); err != nil {
		return nil, fmt.Errorf(l10n.T("reading the GPIO chip: %w", "GPIO-Chip lesen: %w"), err)
	}
	out := make([]Info, 0, ci.Lines)
	for i := range ci.Lines {
		info, err := c.info(i)
		if err != nil {
			return nil, err
		}
		out = append(out, info)
	}
	return out, nil
}

func (c *Chip) info(offset uint32) (Info, error) {
	li := lineInfo{Offset: offset}
	if err := ioctl(int(c.f.Fd()), reqLineInfo, unsafe.Pointer(&li)); err != nil {
		return Info{}, fmt.Errorf(l10n.T("reading GPIO %d: %w", "GPIO %d lesen: %w"), offset, err)
	}
	info := Info{
		Offset:   offset,
		Name:     cstring(li.Name[:]),
		Consumer: cstring(li.Consumer[:]),
		Config:   Config{Output: li.Flags&flagOutput != 0, ActiveLow: li.Flags&flagActiveLow != 0},
	}
	if li.Flags&flagUsed != 0 && info.Consumer == "" {
		info.Consumer = "Kernel"
	}
	return info, nil
}

// Request takes a line. A pin that already is an output keeps its voltage, so
// that nothing switches when whoever had it before has ended. Any other pin
// becomes an output with the given logical value at once.
func (c *Chip) Request(offset uint32, cfg Config, initial bool) (*Line, error) {
	info, err := c.info(offset)
	if err != nil {
		return nil, err
	}
	if !cfg.Output || !info.Config.Output {
		return c.request(offset, cfg, cfg.line(initial))
	}
	// No direction in the request means "as is".
	l, err := c.request(offset, Config{Output: true}, lineConfig{})
	if err != nil {
		return nil, err
	}
	high, err := l.Active()
	if err == nil {
		lc := cfg.line(high != cfg.ActiveLow)
		err = ioctl(l.fd, reqSetConfig, unsafe.Pointer(&lc))
	}
	if err != nil {
		l.Close()
		return nil, fmt.Errorf(l10n.T("taking over GPIO %d: %w", "GPIO %d übernehmen: %w"), offset, err)
	}
	l.cfg = cfg
	return l, nil
}

func (c *Chip) request(offset uint32, cfg Config, lc lineConfig) (*Line, error) {
	r := lineRequest{NumLines: 1, Config: lc}
	r.Offsets[0] = offset
	copy(r.Consumer[:len(r.Consumer)-1], Consumer)
	if err := ioctl(int(c.f.Fd()), reqGetLine, unsafe.Pointer(&r)); err != nil {
		if errors.Is(err, unix.EBUSY) {
			return nil, fmt.Errorf(l10n.T("GPIO %d is already in use", "GPIO %d wird schon benutzt"), offset)
		}
		return nil, fmt.Errorf(l10n.T("requesting GPIO %d: %w", "GPIO %d holen: %w"), offset, err)
	}
	unix.CloseOnExec(int(r.FD))
	return &Line{fd: int(r.FD), cfg: cfg}, nil
}

func cstring(b []byte) string {
	if i := bytes.IndexByte(b, 0); i >= 0 {
		b = b[:i]
	}
	return string(bytes.ToValidUTF8(b, nil))
}

// Line is a line held by this process.
type Line struct {
	fd  int
	cfg Config
}

// Adopt takes over a line held before a restart without touching the pin.
func Adopt(fd int, cfg Config) (*Line, error) {
	l := &Line{fd: fd, cfg: cfg}
	if _, err := l.Active(); err != nil {
		return nil, fmt.Errorf(l10n.T("the handed-over GPIO line is unusable: %w", "übergebene GPIO-Leitung ist unbrauchbar: %w"), err)
	}
	return l, nil
}

// FD returns the descriptor for handing it to systemd.
func (l *Line) FD() int { return l.fd }

// Config returns how the line is set up.
func (l *Line) Config() Config { return l.cfg }

// Active reads the logical value.
func (l *Line) Active() (bool, error) {
	v := lineValues{Mask: 1}
	if err := ioctl(l.fd, reqGetValues, unsafe.Pointer(&v)); err != nil {
		return false, err
	}
	return v.Bits&1 != 0, nil
}

// Set switches an output.
func (l *Line) Set(active bool) error {
	if !l.cfg.Output {
		return errors.New(l10n.T("the GPIO is an input", "der GPIO ist ein Eingang"))
	}
	v := lineValues{Bits: bit(active), Mask: 1}
	return ioctl(l.fd, reqSetValues, unsafe.Pointer(&v))
}

// Reconfigure changes a held line. An output that stays an output keeps its
// voltage, also when the meaning of 0 and 1 is swapped.
func (l *Line) Reconfigure(cfg Config, initial bool) error {
	if cfg == l.cfg {
		return nil
	}
	active := initial
	if cfg.Output && l.cfg.Output {
		old, err := l.Active()
		if err != nil {
			return err
		}
		active = old != (cfg.ActiveLow != l.cfg.ActiveLow)
	}
	lc := cfg.line(active)
	if err := ioctl(l.fd, reqSetConfig, unsafe.Pointer(&lc)); err != nil {
		return err
	}
	l.cfg = cfg
	return nil
}

// Close gives up our copy of the descriptor.
func (l *Line) Close() error { return unix.Close(l.fd) }
