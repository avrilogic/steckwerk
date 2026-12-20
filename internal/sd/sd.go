//go:build linux

// Package sd speaks the systemd notification protocol, mainly to let systemd
// keep file descriptors while the agent restarts (FileDescriptorStoreMax=).
package sd

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/sys/unix"

	"code.jeanavril.com/jean/steckwerk/internal/l10n"
)

// Store keeps descriptors by name.
type Store struct {
	mu    sync.Mutex
	marks map[string]int // name -> status flags that tell the descriptor apart
}

// ErrNoSystemd means that nobody keeps the descriptors across a restart.
var ErrNoSystemd error = l10n.Error{EN: "not running under systemd", DE: "läuft nicht unter systemd"}

// Take returns the descriptors systemd kept for us.
func Take() (*Store, map[string]int) {
	s := &Store{marks: map[string]int{}}
	out := map[string]int{}
	defer func() {
		for _, k := range []string{"LISTEN_PID", "LISTEN_FDS", "LISTEN_FDNAMES"} {
			os.Unsetenv(k)
		}
	}()
	if pid, _ := strconv.Atoi(os.Getenv("LISTEN_PID")); pid != os.Getpid() {
		return s, out
	}
	n, _ := strconv.Atoi(os.Getenv("LISTEN_FDS"))
	names := strings.Split(os.Getenv("LISTEN_FDNAMES"), ":")
	for i := range n {
		fd := 3 + i
		unix.CloseOnExec(fd)
		if i >= len(names) {
			continue
		}
		out[names[i]] = fd
		s.marks[names[i]] = flags(fd) & markMask
	}
	return s, out
}

// systemd drops a descriptor it believes to have already. To compare two it
// uses kcmp(2), which the Raspberry Pi kernel 5.10 does not have, and falls
// back to inode plus status flags. All GPIO lines share one anonymous inode,
// so the second line would silently not be kept. Every stored descriptor
// therefore gets its own combination of status flags that mean nothing to a
// GPIO line.
var markBits = []int{unix.O_APPEND, unix.O_NONBLOCK, unix.O_NOATIME}

const markMask = unix.O_APPEND | unix.O_NONBLOCK | unix.O_NOATIME

// MaxStored is the number of descriptors that can be told apart.
const MaxStored = 8

func flags(fd int) int {
	f, err := unix.FcntlInt(uintptr(fd), unix.F_GETFL, 0)
	if err != nil {
		return 0
	}
	return f
}

// Keep hands a copy of fd to systemd.
func (s *Store) Keep(name string, fd int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	mark, err := s.freeMark(name)
	if err != nil {
		return err
	}
	if _, err := unix.FcntlInt(uintptr(fd), unix.F_SETFL, flags(fd)&^markMask|mark); err != nil {
		return fmt.Errorf(l10n.T("setting the mark: %w", "Merkmal setzen: %w"), err)
	}
	if got := flags(fd) & markMask; got != mark {
		return fmt.Errorf(l10n.T("setting the mark: wanted %#x, got %#x", "Merkmal setzen: wollte %#x, habe %#x"), mark, got)
	}
	if err := notify("FDSTORE=1\nFDNAME="+name, fd); err != nil {
		return err
	}
	s.marks[name] = mark
	return nil
}

func (s *Store) freeMark(name string) (int, error) {
	used := map[int]bool{}
	for n, m := range s.marks {
		if n != name {
			used[m] = true
		}
	}
	for i := range 1 << len(markBits) {
		mark := 0
		for b, v := range markBits {
			if i>>b&1 == 1 {
				mark |= v
			}
		}
		if !used[mark] {
			return mark, nil
		}
	}
	return 0, fmt.Errorf(l10n.T("systemd cannot hold more than %d GPIOs", "mehr als %d GPIOs kann systemd nicht festhalten"), MaxStored)
}

// Forget makes systemd close its copy.
func (s *Store) Forget(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.marks, name)
	return notify("FDSTOREREMOVE=1\nFDNAME=" + name)
}

// Ready tells systemd that the service is up. Without systemd it does nothing.
func Ready() error {
	if err := notify("READY=1"); !errors.Is(err, ErrNoSystemd) {
		return err
	}
	return nil
}

func notify(state string, fds ...int) error {
	addr := os.Getenv("NOTIFY_SOCKET")
	if addr == "" {
		return ErrNoSystemd
	}
	// Not package net: it refuses to send descriptors over a connected datagram
	// socket.
	s, err := unix.Socket(unix.AF_UNIX, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer unix.Close(s)
	var oob []byte
	if len(fds) > 0 {
		oob = unix.UnixRights(fds...)
	}
	if err := unix.Sendmsg(s, []byte(state), oob, &unix.SockaddrUnix{Name: addr}, unix.MSG_NOSIGNAL); err != nil {
		return fmt.Errorf(l10n.T("notifying systemd: %w", "Meldung an systemd: %w"), err)
	}
	return nil
}
