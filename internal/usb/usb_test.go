//go:build linux

package usb

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// tree builds a small copy of sysfs as it looks on Jean's Raspberry Pi 1: the
// hub and network chip, a camera and the printer.
type tree struct {
	t    *testing.T
	root string
}

const ctrl = "sys/devices/platform/soc/20980000.usb/usb1/"

func (f tree) file(path, content string) {
	f.t.Helper()
	p := filepath.Join(f.root, path)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

func (f tree) link(target, path string) {
	f.t.Helper()
	p := filepath.Join(f.root, path)
	os.Remove(p)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(f.root, target), p); err != nil {
		f.t.Fatal(err)
	}
}

func (f tree) read(path string) string {
	b, err := os.ReadFile(filepath.Join(f.root, path))
	if err != nil {
		f.t.Fatal(err)
	}
	return string(b)
}

func (f tree) device(bus, dir, vid, pid, class, devnum, driver string, descriptors ...byte) {
	for name, v := range map[string]string{
		"idVendor": vid, "idProduct": pid, "bDeviceClass": class, "busnum": "1", "devnum": devnum,
		"speed": "12", "descriptors": string(descriptors),
	} {
		f.file(ctrl+dir+"/"+name, v+"\n")
	}
	f.file(ctrl+dir+"/descriptors", string(descriptors))
	f.link(ctrl+dir, "sys/bus/usb/devices/"+bus)
	f.file("sys/bus/usb/drivers/"+driver+"/unbind", "")
	f.link("sys/bus/usb/drivers/"+driver, ctrl+dir+"/driver")
}

var (
	serialInterface = []byte{9, 4, 0, 0, 3, 0xff, 1, 2, 0}
	videoInterface  = []byte{9, 4, 0, 0, 1, 0x0e, 1, 0, 0}
	deviceDesc      = []byte{18, 1, 0, 2, 0, 0, 0, 64, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1}
)

func newTree(t *testing.T) tree {
	f := tree{t, t.TempDir()}
	for _, n := range []string{"bind", "unbind", "match_busid", "rebind"} {
		f.file("sys/bus/usb/drivers/usbip-host/"+n, "")
	}
	f.file(ctrl+"idVendor", "1d6b\n")
	f.link(ctrl, "sys/bus/usb/devices/usb1")
	f.device("1-1", "1-1", "0424", "9512", "09", "2", "usb")
	f.device("1-1.1", "1-1/1-1.1", "0424", "ec00", "ff", "3", "usb")
	f.device("1-1.2", "1-1/1-1.2", "1902", "8301", "ef", "5", "usb", append(append([]byte{}, deviceDesc...), videoInterface...)...)
	f.device("1-1.3", "1-1/1-1.3", "1a86", "7523", "ff", "4", "usb", append(append([]byte{}, deviceDesc...), serialInterface...)...)
	f.file("proc/self/mountinfo", "")
	return f
}

func TestScan(t *testing.T) {
	f := newTree(t)
	devices, err := Host{f.root}.Scan()
	if err != nil {
		t.Fatal(err)
	}
	if len(devices) != 4 {
		t.Fatalf("%d devices: %+v", len(devices), devices)
	}
	hub, eth, cam, printer := devices[0], devices[1], devices[2], devices[3]
	if hub.Protected == "" || eth.Protected == "" {
		t.Errorf("hub and network chip must be protected: %+v %+v", hub, eth)
	}
	if !cam.Video || cam.Protected != "" {
		t.Errorf("camera: %+v", cam)
	}
	if printer.Video || printer.Protected != "" || printer.VendorID != 0x1a86 || printer.DevID != 1<<16|4 || printer.Speed != 2 {
		t.Errorf("printer: %+v", printer)
	}
}

func TestNetworkAndMountedDisksAreProtected(t *testing.T) {
	f := newTree(t)
	f.device("1-1.4", "1-1/1-1.4", "0bda", "8153", "00", "6", "usb")
	f.file(ctrl+"1-1/1-1.4/1-1.4:1.0/net/eth1/operstate", "up\n")
	f.link(ctrl+"1-1/1-1.4/1-1.4:1.0/net/eth1", "sys/class/net/eth1")
	f.device("1-1.5", "1-1/1-1.5", "0781", "5567", "00", "7", "usb")
	f.file(ctrl+"1-1/1-1.5/1-1.5:1.0/host0/block/sda/sda1/dev", "8:1\n")
	f.link(ctrl+"1-1/1-1.5/1-1.5:1.0/host0/block/sda/sda1", "sys/dev/block/8:1")
	f.file("proc/self/mountinfo", "22 1 8:1 / /mnt/stick rw - ext4 /dev/sda1 rw\n25 1 0:5 / /proc rw - proc proc rw\n")
	h := Host{f.root}
	for bus, want := range map[string]string{"1-1.4": "eth1", "1-1.5": "/mnt/stick", "1-1.3": ""} {
		d, err := h.Get(bus)
		if err != nil {
			t.Fatal(err)
		}
		if (want == "") != (d.Protected == "") || !strings.Contains(d.Protected, want) {
			t.Errorf("%s: %q, want %q", bus, d.Protected, want)
		}
		if want != "" && h.Bind(bus) == nil {
			t.Errorf("%s was bound", bus)
		}
	}
	// An interface that is down is not needed.
	f.file(ctrl+"1-1/1-1.4/1-1.4:1.0/net/eth1/operstate", "down\n")
	if d, _ := h.Get("1-1.4"); d.Protected != "" {
		t.Errorf("unused adapter: %q", d.Protected)
	}
}

func TestBind(t *testing.T) {
	f := newTree(t)
	if err := (Host{f.root}).Bind("1-1.3"); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{
		"sys/bus/usb/drivers/usb/unbind":             "1-1.3",
		"sys/bus/usb/drivers/usbip-host/match_busid": "add 1-1.3",
		"sys/bus/usb/drivers/usbip-host/bind":        "1-1.3",
	} {
		if got := f.read(path); got != want {
			t.Errorf("%s: %q, want %q", path, got, want)
		}
	}
}

func TestBindLeavesABoundDeviceAlone(t *testing.T) {
	f := newTree(t)
	f.link("sys/bus/usb/drivers/usbip-host", ctrl+"1-1/1-1.3/driver")
	f.file(ctrl+"1-1/1-1.3/usbip_status", "2\n")
	h := Host{f.root}
	if err := h.Bind("1-1.3"); err != nil {
		t.Fatal(err)
	}
	if err := h.Release("1-1.3"); err == nil {
		t.Error("a device in use was released")
	}
	for _, n := range []string{"bind", "unbind", "match_busid"} {
		if got := f.read("sys/bus/usb/drivers/usbip-host/" + n); got != "" {
			t.Errorf("%s written: %q", n, got)
		}
	}
}

func TestBusIDs(t *testing.T) {
	for s, want := range map[string]bool{
		"1-1": true, "1-1.3": true, "2-1.4.2": true,
		"": false, "usb1": false, "1-1:1.0": false, "../1-1": false, "1-1/driver": false, "1-1.3\n": false,
	} {
		if ValidBusID(s) != want {
			t.Errorf("%q: want %v", s, want)
		}
	}
}

func TestVideoWithBrokenDescriptors(t *testing.T) {
	for _, d := range [][]byte{nil, {0}, {0, 4}, {9, 4, 0}, {200, 4, 0, 0, 0, 0x0e}} {
		if hasVideoInterface(d) {
			t.Errorf("%v", d)
		}
	}
}

func TestGlanceSeesALinkEnd(t *testing.T) {
	f := newTree(t)
	h := Host{f.root}
	if got := h.Glance(); got != "" {
		t.Errorf("nothing bound: %q", got)
	}
	f.file(ctrl+"1-1/1-1.3/usbip_status", "2\n")
	f.link(ctrl+"1-1/1-1.3", "sys/bus/usb/drivers/usbip-host/1-1.3")
	used := h.Glance()
	f.file(ctrl+"1-1/1-1.3/usbip_status", "1\n")
	if got := h.Glance(); used == "" || got == used {
		t.Errorf("%q, then %q", used, got)
	}
}

func TestDevicesFromUSBIPAreNotPassedOnAgain(t *testing.T) {
	f := newTree(t)
	for name, v := range map[string]string{"idVendor": "1a86", "idProduct": "7523", "busnum": "2", "devnum": "2"} {
		f.file("sys/devices/platform/vhci_hcd.0/usb2/2-1/"+name, v+"\n")
	}
	f.link("sys/devices/platform/vhci_hcd.0/usb2/2-1", "sys/bus/usb/devices/2-1")
	d, err := Host{f.root}.Get("2-1")
	if err != nil || d.Protected == "" {
		t.Errorf("%+v, %v", d, err)
	}
}

func TestAResetIsNotAReplug(t *testing.T) {
	f := newTree(t)
	devnum := filepath.Join(f.root, ctrl+"1-1/1-1.3/devnum")
	if err := os.WriteFile(devnum, []byte("0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(60 * time.Millisecond)
		_ = os.WriteFile(devnum, []byte("4\n"), 0o644)
	}()
	if d, err := (Host{f.root}).Get("1-1.3"); err != nil || d.DevID != 1<<16|4 {
		t.Errorf("%+v, %v", d, err)
	}
}
