//go:build linux

package vhci

import "golang.org/x/sys/unix"

const errBusy = unix.EBUSY
