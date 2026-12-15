//go:build linux

package vhci

import (
	"os"
	"path/filepath"
	"testing"
)

// The status file of klippercmd with the printer attached, Linux 5.15.
const status = `hub port sta spd dev      sockfd local_busid
hs  0000 006 002 00010004 000003 2-1
hs  0001 005 000 00000000 000000 0-0
hs  0002 004 000 00000000 000000 0-0
ss  0008 004 000 00000000 000000 0-0
`

func controller(t *testing.T) Controller {
	c := Controller{t.TempDir()}
	if err := os.MkdirAll(c.path(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(c.path("status"), []byte(status), 0o644); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestPorts(t *testing.T) {
	ports, err := controller(t).Ports()
	if err != nil {
		t.Fatal(err)
	}
	if len(ports) != 4 {
		t.Fatalf("%+v", ports)
	}
	if p := ports[0]; !p.Used || !p.Assigned || p.DevID != 1<<16|4 || p.LocalBus != "2-1" {
		t.Errorf("printer: %+v", p)
	}
	if p := ports[1]; !p.Used || p.Assigned {
		t.Errorf("port in the middle of attaching: %+v", p)
	}
	if ports[2].Used || !ports[3].Super {
		t.Errorf("free ports: %+v", ports[2:])
	}
}

func TestAttachPicksAFittingFreePort(t *testing.T) {
	c := controller(t)
	for speed, want := range map[uint32]int{2: 2, 3: 2, 5: 8, 6: 8} {
		port, err := c.Attach(7, 65540, speed)
		if err != nil || port != want {
			t.Errorf("speed %d: port %d, %v; want %d", speed, port, err, want)
		}
	}
	if err := os.WriteFile(c.path("status"), []byte(status[:len("hub port sta spd dev      sockfd local_busid\n")+37]), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Attach(7, 65540, 2); err == nil {
		t.Error("attached without a free port")
	}
}

func TestNoController(t *testing.T) {
	if _, err := (Controller{t.TempDir()}).Ports(); err != ErrNoController {
		t.Errorf("%v", err)
	}
}

func TestNodes(t *testing.T) {
	c := Controller{t.TempDir()}
	dev := filepath.Join(c.Root, "sys/devices/platform/vhci_hcd.0/usb2/2-1")
	for path, content := range map[string]string{
		"uevent":                             "MAJOR=189\nDEVNAME=bus/usb/002/004\n",
		"2-1:1.0/ttyUSB0/tty/ttyUSB0/uevent": "MAJOR=188\nDEVNAME=ttyUSB0\n",
	} {
		p := filepath.Join(dev, path)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	devices := filepath.Join(c.Root, "sys/bus/usb/devices")
	if err := os.MkdirAll(devices, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dev, filepath.Join(devices, "2-1")); err != nil {
		t.Fatal(err)
	}
	if got := c.Nodes("2-1"); len(got) != 1 || got[0] != "/dev/ttyUSB0" {
		t.Errorf("%v", got)
	}
}
