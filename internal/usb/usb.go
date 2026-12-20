//go:build linux

// Package usb finds the USB devices of the machine and hands them to the
// kernel's usbip-host driver. It speaks to sysfs only; no usbip tools needed.
package usb

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"code.jeanavril.com/jean/steckwerk/internal/l10n"
)

// Status values of usbip_status (enum usbip_device_status, stub side).
const (
	StatusNone  = 0 // not bound to usbip-host
	StatusReady = 1
	StatusInUse = 2
	StatusError = 3
)

// Device is one plugged-in USB device.
type Device struct {
	BusID     string
	VendorID  uint16
	ProductID uint16
	Serial    string
	Product   string
	DevID     uint32 // busnum << 16 | devnum
	Speed     uint32 // enum usb_device_speed
	Driver    string
	Status    int
	Video     bool
	// Protected says why the machine itself needs the device; "" if it does not.
	Protected string
}

// Host is the USB side of one machine. Root is "/" except in tests.
type Host struct{ Root string }

var busIDPattern = regexp.MustCompile(`^\d+-\d+(\.\d+)*$`)

// ValidBusID reports whether s names a port the way sysfs does ("1-1.3").
// Everything that ends up in a sysfs path goes through this.
func ValidBusID(s string) bool { return len(s) < 32 && busIDPattern.MatchString(s) }

func (h Host) path(elem ...string) string {
	return filepath.Join(append([]string{h.Root}, elem...)...)
}
func (h Host) device(busID string, elem ...string) string {
	return h.path(append([]string{"sys/bus/usb/devices", busID}, elem...)...)
}
func (h Host) driver(elem ...string) string {
	return h.path(append([]string{"sys/bus/usb/drivers/usbip-host"}, elem...)...)
}

// Scan lists all devices except root hubs, ordered by port.
func (h Host) Scan() ([]Device, error) {
	entries, err := os.ReadDir(h.path("sys/bus/usb/devices"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil // no USB at all
	}
	if err != nil {
		return nil, err
	}
	var needed []reason
	var out []Device
	for _, e := range entries {
		if !ValidBusID(e.Name()) {
			continue
		}
		d, err := h.read(e.Name())
		if err != nil {
			continue // unplugged while reading
		}
		if d.Protected == "" {
			if needed == nil {
				needed = h.neededPaths()
			}
			d.Protected = h.protectedBy(e.Name(), needed)
		}
		out = append(out, d)
	}
	slices.SortFunc(out, func(a, b Device) int { return strings.Compare(a.BusID, b.BusID) })
	return out, nil
}

// Get reads one device.
func (h Host) Get(busID string) (Device, error) {
	if !ValidBusID(busID) {
		return Device{}, fmt.Errorf(l10n.T("invalid port %q", "ungültiger Anschluss %q"), busID)
	}
	d, err := h.read(busID)
	if err != nil {
		return Device{}, fmt.Errorf(l10n.T("no device is plugged into %s", "an %s steckt kein Gerät"), busID)
	}
	if d.Protected == "" {
		d.Protected = h.protectedBy(busID, h.neededPaths())
	}
	return d, nil
}

func (h Host) read(busID string) (Device, error) {
	d := Device{BusID: busID}
	vid, err := h.attrUint(busID, "idVendor", 16)
	if err != nil {
		return d, err
	}
	pid, err := h.attrUint(busID, "idProduct", 16)
	if err != nil {
		return d, err
	}
	bus, err := h.attrUint(busID, "busnum", 10)
	if err != nil {
		return d, err
	}
	dev, err := h.devnum(busID)
	if err != nil {
		return d, err
	}
	d.VendorID, d.ProductID = uint16(vid), uint16(pid)
	d.DevID = uint32(bus)<<16 | uint32(dev)
	d.Serial = h.attr(busID, "serial")
	d.Product = h.attr(busID, "product")
	d.Speed = speedCode(h.attr(busID, "speed"))
	if link, err := os.Readlink(h.device(busID, "driver")); err == nil {
		d.Driver = filepath.Base(link)
	}
	if d.Driver == "usbip-host" {
		if s, err := h.attrUint(busID, "usbip_status", 10); err == nil {
			d.Status = int(s)
		}
	}
	d.Video = hasVideoInterface(h.descriptors(busID))
	class, _ := h.attrUint(busID, "bDeviceClass", 16)
	real, _ := filepath.EvalSymlinks(h.device(busID))
	switch {
	case strings.Contains(filepath.ToSlash(real), "/vhci_hcd."):
		// Agent and server on one machine: passing it on again would never end.
		d.Protected = l10n.T("comes over USB/IP itself", "kommt selbst über USB/IP")
	case class == 0x09:
		d.Protected = "USB-Hub"
	case d.VendorID == 0x0424 && slices.Contains([]uint16{0x9512, 0x9514, 0x2514, 0xec00, 0x7800}, d.ProductID):
		d.Protected = l10n.T("network chip of the Raspberry Pi", "Netzwerkchip des Raspberry Pi")
	}
	return d, nil
}

// devnum reads the device number. The kernel resets a device when its link ends;
// for that moment the number is 0, which must not look like another device.
func (h Host) devnum(busID string) (uint64, error) {
	for range 50 {
		n, err := h.attrUint(busID, "devnum", 10)
		if err != nil || n != 0 {
			return n, err
		}
		time.Sleep(20 * time.Millisecond)
	}
	return 0, errors.New(l10n.T("the device is being reset", "das Gerät wird gerade zurückgesetzt"))
}

func (h Host) attr(busID, name string) string {
	b, err := os.ReadFile(h.device(busID, name))
	if err != nil {
		return ""
	}
	return strings.ToValidUTF8(strings.TrimSpace(string(b)), "")
}

func (h Host) attrUint(busID, name string, base int) (uint64, error) {
	b, err := os.ReadFile(h.device(busID, name))
	if err != nil {
		return 0, err
	}
	return strconv.ParseUint(strings.TrimSpace(string(b)), base, 32)
}

func (h Host) descriptors(busID string) []byte {
	b, _ := os.ReadFile(h.device(busID, "descriptors"))
	return b
}

// speedCode turns the sysfs speed in Mbit/s into enum usb_device_speed.
func speedCode(s string) uint32 {
	switch s {
	case "1.5":
		return 1
	case "12":
		return 2
	case "480":
		return 3
	case "5000":
		return 5
	case "10000", "20000":
		return 6
	}
	return 0
}

// hasVideoInterface walks the raw descriptors. The interface directories in
// sysfs would be easier to read, but vanish once usbip-host has the device.
func hasVideoInterface(desc []byte) bool {
	for len(desc) >= 2 {
		n := int(desc[0])
		if n < 2 || n > len(desc) {
			return false
		}
		if desc[1] == 0x04 && n >= 9 && desc[5] == 0x0e {
			return true
		}
		desc = desc[n:]
	}
	return false
}

type reason struct{ path, text string }

// neededPaths lists the sysfs paths of what the machine cannot do without:
// network interfaces that are up and block devices that are mounted.
func (h Host) neededPaths() []reason {
	out := []reason{}
	nets, _ := os.ReadDir(h.path("sys/class/net"))
	for _, n := range nets {
		state, _ := os.ReadFile(h.path("sys/class/net", n.Name(), "operstate"))
		if strings.TrimSpace(string(state)) == "down" {
			continue
		}
		if p, err := filepath.EvalSymlinks(h.path("sys/class/net", n.Name())); err == nil {
			out = append(out, reason{p, l10n.T("the network runs over it (", "Netzwerk läuft darüber (") + n.Name() + ")"})
		}
	}
	mounts, _ := os.ReadFile(h.path("proc/self/mountinfo"))
	seen := map[string]bool{}
	for line := range strings.Lines(string(mounts)) {
		f := strings.Fields(line)
		if len(f) < 5 || seen[f[2]] || strings.HasPrefix(f[2], "0:") {
			continue
		}
		seen[f[2]] = true
		if p, err := filepath.EvalSymlinks(h.path("sys/dev/block", f[2])); err == nil {
			out = append(out, reason{p, l10n.T("mounted drive (", "eingehängter Datenträger (") + f[4] + ")"})
		}
	}
	return out
}

func (h Host) protectedBy(busID string, needed []reason) string {
	for _, r := range needed {
		if slices.Contains(strings.Split(filepath.ToSlash(r.path), "/"), busID) {
			return r.text
		}
	}
	return ""
}

// Bind gives the device to usbip-host. It is a no-op if that is done already.
func (h Host) Bind(busID string) error {
	d, err := h.Get(busID)
	if err != nil {
		return err
	}
	if d.Protected != "" {
		return fmt.Errorf(l10n.T("%s is locked: %s", "%s ist gesperrt: %s"), busID, d.Protected)
	}
	if d.Driver == "usbip-host" {
		return nil
	}
	if _, err := os.Stat(h.driver()); err != nil {
		return errors.New(l10n.T("the kernel driver usbip-host is not loaded", "der Kernel-Treiber usbip-host ist nicht geladen"))
	}
	if d.Driver != "" {
		if err := write(h.device(busID, "driver", "unbind"), busID); err != nil {
			return fmt.Errorf(l10n.T("releasing the previous driver: %w", "bisherigen Treiber lösen: %w"), err)
		}
	}
	// From here on a failure must not leave the device without any driver.
	if err := write(h.driver("match_busid"), "add "+busID); err != nil {
		h.giveBack(busID)
		return fmt.Errorf(l10n.T("registering with usbip-host: %w", "usbip-host anmelden: %w"), err)
	}
	if err := write(h.driver("bind"), busID); err != nil {
		h.giveBack(busID)
		return fmt.Errorf(l10n.T("binding to usbip-host: %w", "an usbip-host binden: %w"), err)
	}
	return nil
}

// Release gives the device back to its normal driver.
func (h Host) Release(busID string) error {
	d, err := h.Get(busID)
	if err != nil {
		return err
	}
	if d.Driver != "usbip-host" {
		return nil
	}
	if d.Status == StatusInUse {
		return fmt.Errorf(l10n.T("%s is still connected", "%s ist noch verbunden"), busID)
	}
	if err := write(h.driver("unbind"), busID); err != nil {
		return fmt.Errorf(l10n.T("releasing from usbip-host: %w", "von usbip-host lösen: %w"), err)
	}
	h.giveBack(busID)
	return nil
}

func (h Host) giveBack(busID string) {
	_ = write(h.driver("match_busid"), "del "+busID)
	if write(h.driver("rebind"), busID) != nil {
		_ = write(h.path("sys/bus/usb/drivers_probe"), busID)
	}
}

// HandOver passes a connected TCP socket to usbip-host, which serves the
// device over it from then on. The caller may close its copy afterwards.
func (h Host) HandOver(busID string, fd uintptr) error {
	if !ValidBusID(busID) {
		return fmt.Errorf(l10n.T("invalid port %q", "ungültiger Anschluss %q"), busID)
	}
	return write(h.device(busID, "usbip_sockfd"), strconv.FormatUint(uint64(fd), 10))
}

// Drop ends a connection the other side no longer knows about and waits until
// the device is ready again.
func (h Host) Drop(busID string) error {
	if !ValidBusID(busID) {
		return fmt.Errorf(l10n.T("invalid port %q", "ungültiger Anschluss %q"), busID)
	}
	if err := write(h.device(busID, "usbip_sockfd"), "-1"); err != nil {
		return err
	}
	return h.WaitReady(busID, 5*time.Second)
}

// WaitReady waits for usbip-host to finish cleaning up after a connection.
func (h Host) WaitReady(busID string, timeout time.Duration) error {
	for deadline := time.Now().Add(timeout); ; time.Sleep(50 * time.Millisecond) {
		s, err := h.attrUint(busID, "usbip_status", 10)
		if err == nil && s == StatusReady {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf(l10n.T("%s does not become free (usbip_status %d)", "%s wird nicht frei (usbip_status %d)"), busID, s)
		}
	}
}

func write(path, value string) error {
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	_, err = f.WriteString(value)
	return errors.Join(err, f.Close())
}

// Glance is a cheap summary of the devices bound to usbip-host and their
// state. The kernel does not announce when a link ends.
func (h Host) Glance() string {
	entries, err := os.ReadDir(h.driver())
	if err != nil {
		return ""
	}
	var b strings.Builder
	for _, e := range entries {
		if ValidBusID(e.Name()) {
			b.WriteString(e.Name() + "=" + h.attr(e.Name(), "usbip_status") + " ")
		}
	}
	return b.String()
}
