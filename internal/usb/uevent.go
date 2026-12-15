//go:build linux

package usb

import (
	"bytes"
	"context"

	"golang.org/x/sys/unix"
)

// Watch calls changed whenever the kernel reports a USB change. It returns
// when ctx ends or the kernel refuses the socket; callers poll as well.
func Watch(ctx context.Context, changed func()) error {
	fd, err := unix.Socket(unix.AF_NETLINK, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, unix.NETLINK_KOBJECT_UEVENT)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	if err := unix.Bind(fd, &unix.SockaddrNetlink{Family: unix.AF_NETLINK, Groups: 1}); err != nil {
		return err
	}
	// Wake up once a second to notice the end of ctx.
	if err := unix.SetsockoptTimeval(fd, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &unix.Timeval{Sec: 1}); err != nil {
		return err
	}
	buf := make([]byte, 16<<10)
	for ctx.Err() == nil {
		n, err := unix.Read(fd, buf)
		switch err {
		case nil:
			if bytes.Contains(buf[:n], []byte("SUBSYSTEM=usb\x00")) {
				changed()
			}
		case unix.EAGAIN, unix.EINTR:
		case unix.ENOBUFS:
			changed() // events were lost
		default:
			return err
		}
	}
	return ctx.Err()
}
