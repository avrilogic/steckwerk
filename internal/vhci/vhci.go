//go:build linux

// Package vhci drives the kernel's virtual USB controller (vhci-hcd), the
// receiving end of USB/IP.
package vhci

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"code.jeanavril.com/jean/steckwerk/internal/l10n"
)

const (
	statusFree = 4 // VDEV_ST_NULL
	statusUsed = 6 // VDEV_ST_USED
	speedSuper = 5 // USB_SPEED_SUPER
)

// Port is one port of the virtual controller.
type Port struct {
	Number   int
	Super    bool
	Used     bool
	Assigned bool   // the device has an address; DevID and LocalBus are set
	DevID    uint32 // of the device on the remote machine
	LocalBus string // where the device shows up here, e.g. "2-1"
}

// Controller is the virtual controller of this machine. Root is "/" except in
// tests.
type Controller struct{ Root string }

func (c Controller) path(elem ...string) string {
	return filepath.Join(append([]string{c.Root, "sys/devices/platform/vhci_hcd.0"}, elem...)...)
}

// ErrNoController means that vhci-hcd is not loaded.
var ErrNoController error = l10n.Error{EN: "the kernel driver vhci-hcd is not loaded", DE: "der Kernel-Treiber vhci-hcd ist nicht geladen"}

// Ports reads the state of all ports.
func (c Controller) Ports() ([]Port, error) {
	files, _ := filepath.Glob(c.path("status*"))
	if len(files) == 0 {
		return nil, ErrNoController
	}
	var out []Port
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		ports, err := parseStatus(b)
		if err != nil {
			return nil, err
		}
		out = append(out, ports...)
	}
	slices.SortFunc(out, func(a, b Port) int { return a.Number - b.Number })
	return out, nil
}

// parseStatus reads the format of Linux 4.13 and later:
//
//	hub port sta spd dev      sockfd local_busid
//	hs  0000 006 002 00010004 000003 2-1
func parseStatus(b []byte) ([]Port, error) {
	var out []Port
	s := bufio.NewScanner(bytes.NewReader(b))
	for s.Scan() {
		f := strings.Fields(s.Text())
		if len(f) == 0 || f[0] == "hub" {
			continue
		}
		if len(f) != 7 || (f[0] != "hs" && f[0] != "ss") {
			return nil, fmt.Errorf(l10n.T("unknown format of the vhci status: %q", "unbekanntes Format des vhci-Status: %q"), s.Text())
		}
		num, err1 := strconv.Atoi(f[1])
		sta, err2 := strconv.Atoi(f[2])
		dev, err3 := strconv.ParseUint(f[4], 16, 32)
		if err := errors.Join(err1, err2, err3); err != nil {
			return nil, err
		}
		p := Port{Number: num, Super: f[0] == "ss", Used: sta != statusFree}
		if p.Assigned = sta == statusUsed; p.Assigned {
			p.DevID = uint32(dev)
			if f[6] != "0-0" {
				p.LocalBus = f[6]
			}
		}
		out = append(out, p)
	}
	return out, s.Err()
}

// Attach plugs a remote device into a free port. fd is a connected TCP socket
// with usbip-host on the other end; the caller may close its copy afterwards.
func (c Controller) Attach(fd uintptr, devID, speed uint32) (int, error) {
	speed = min(speed, speedSuper) // vhci-hcd knows nothing faster
	ports, err := c.Ports()
	if err != nil {
		return 0, err
	}
	for _, p := range ports {
		if p.Used || p.Super != (speed >= speedSuper) {
			continue
		}
		err := os.WriteFile(c.path("attach"), fmt.Appendf(nil, "%d %d %d %d", p.Number, fd, devID, speed), 0)
		if errors.Is(err, errBusy) {
			continue // taken in between
		}
		if err != nil {
			return 0, fmt.Errorf(l10n.T("attaching to port %d: %w", "einbinden an Port %d: %w"), p.Number, err)
		}
		return p.Number, nil
	}
	return 0, errors.New(l10n.T("all virtual USB ports are in use", "alle virtuellen USB-Ports sind belegt"))
}

// Detach unplugs the device at a port.
func (c Controller) Detach(port int) error {
	return os.WriteFile(c.path("detach"), []byte(strconv.Itoa(port)), 0)
}

// Nodes lists the device files that belong to the device at localBus, such as
// /dev/ttyUSB0.
func (c Controller) Nodes(localBus string) []string {
	if localBus == "" {
		return nil
	}
	dir, err := filepath.EvalSymlinks(filepath.Join(c.Root, "sys/bus/usb/devices", localBus))
	if err != nil {
		return nil
	}
	var out []string
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.Name() != "uevent" {
			return nil
		}
		b, _ := os.ReadFile(path)
		for line := range strings.Lines(string(b)) {
			name, ok := strings.CutPrefix(strings.TrimSpace(line), "DEVNAME=")
			if ok && !strings.HasPrefix(name, "bus/usb/") {
				out = append(out, "/dev/"+name)
			}
		}
		return nil
	})
	slices.Sort(out)
	return slices.Compact(out)
}
