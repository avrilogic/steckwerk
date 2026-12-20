//go:build linux

package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	v1 "code.jeanavril.com/jean/steckwerk/gen/steckwerk/v1"
	"code.jeanavril.com/jean/steckwerk/internal/datalink"
	"code.jeanavril.com/jean/steckwerk/internal/identity"
	"code.jeanavril.com/jean/steckwerk/internal/l10n"
	"code.jeanavril.com/jean/steckwerk/internal/usb"
)

// link remembers a data link of ours. The kernel keeps it running while the
// agent restarts, so the list lives in the runtime directory.
type link struct {
	LinkID string `json:"link_id"`
	DevID  uint32 `json:"dev_id"`
}

type links struct {
	log  *slog.Logger
	host usb.Host
	file string

	mu   sync.Mutex // also serialises all work on usbip-host
	byID map[string]link
}

func openLinks(log *slog.Logger, host usb.Host, dir string) (*links, error) {
	l := &links{log: log, host: host, file: filepath.Join(dir, "links.json"), byID: map[string]link{}}
	return l, identity.ReadJSON(l.file, &l.byID)
}

// report lists the USB devices for the server.
func (l *links) report() ([]*v1.UsbDevice, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	devices, err := l.host.Scan()
	if err != nil {
		return nil, err
	}
	out := make([]*v1.UsbDevice, 0, len(devices))
	for _, d := range devices {
		u := &v1.UsbDevice{
			BusId: d.BusID, VendorId: uint32(d.VendorID), ProductId: uint32(d.ProductID),
			Serial: d.Serial, Product: d.Product, DevId: d.DevID, Speed: d.Speed,
			State: v1.UsbState_USB_STATE_LOCAL, ProtectedReason: d.Protected, Video: d.Video,
		}
		if d.Driver == "usbip-host" {
			u.State = v1.UsbState_USB_STATE_READY
			if d.Status == usb.StatusInUse {
				u.State = v1.UsbState_USB_STATE_IN_USE
				u.LinkId = l.ours(d)
			}
		}
		out = append(out, u)
	}
	return out, nil
}

// ours returns the ID of our link to a device in use, or "" if something else
// made the connection.
func (l *links) ours(d usb.Device) string {
	if k, ok := l.byID[d.BusID]; ok && k.DevID == d.DevID {
		return k.LinkID
	}
	return ""
}

// export connects a device to the server.
func (l *links) export(ctx context.Context, server string, cmd *v1.ExportUsb) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	busID := cmd.GetBusId()
	d, err := l.host.Get(busID)
	if err != nil {
		return err
	}
	if d.Protected != "" {
		return fmt.Errorf(l10n.T("%s is locked: %s", "%s ist gesperrt: %s"), busID, d.Protected)
	}
	if d.Status == usb.StatusInUse {
		if l.ours(d) == "" {
			return fmt.Errorf(l10n.T("%s is already passed on by another program", "%s wird von einem anderen Programm weitergereicht"), busID)
		}
		// The server only asks when its own end is gone, so this is the dead
		// half of an old link.
		l.log.Info("old data link ended", "bus", busID)
		if err := l.host.Drop(busID); err != nil {
			return err
		}
	}
	if err := l.host.Bind(busID); err != nil {
		return err
	}
	if err := l.host.WaitReady(busID, 5*time.Second); err != nil {
		// usbip-host got stuck. Nobody is connected here, so start over.
		if err := errors.Join(l.host.Release(busID), l.host.Bind(busID)); err != nil {
			return err
		}
		if err := l.host.WaitReady(busID, 5*time.Second); err != nil {
			return err
		}
	}
	host, _, err := net.SplitHostPort(server)
	if err != nil {
		return err
	}
	conn, err := datalink.Dial(ctx, net.JoinHostPort(host, strconv.Itoa(int(cmd.GetDataPort()))), cmd.GetLinkId(), cmd.GetTicket())
	if err != nil {
		return err
	}
	// Closing is right in both cases: after the handover the kernel has its
	// own reference, before it the server notices the end at once.
	defer conn.Close()

	l.byID[busID] = link{LinkID: cmd.GetLinkId(), DevID: d.DevID}
	if err := identity.WriteJSON(l.file, l.byID); err != nil {
		l.log.Error("saving data links", "err", err)
	}
	if err := datalink.WithFD(conn, func(fd uintptr) error { return l.host.HandOver(busID, fd) }); err != nil {
		return fmt.Errorf(l10n.T("handing over to the kernel: %w", "an den Kernel übergeben: %w"), err)
	}
	l.log.Info("device passed on", "bus", busID, "id", fmt.Sprintf("%04x:%04x", d.VendorID, d.ProductID))
	return nil
}

func (l *links) release(busID string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.host.Release(busID); err != nil {
		return err
	}
	delete(l.byID, busID)
	l.log.Info("device given back", "bus", busID)
	return identity.WriteJSON(l.file, l.byID)
}

func (l *links) glance() string { return l.host.Glance() }
