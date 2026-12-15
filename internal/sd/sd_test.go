//go:build linux

package sd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// systemd listens like the real one and returns a function that reads the next
// message and its descriptor, 0 for none.
func systemd(t *testing.T) func() (string, int) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "notify")
	s, err := unix.Socket(unix.AF_UNIX, unix.SOCK_DGRAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { unix.Close(s) })
	if err := unix.Bind(s, &unix.SockaddrUnix{Name: path}); err != nil {
		t.Fatal(err)
	}
	if err := unix.SetsockoptTimeval(s, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &unix.Timeval{Sec: 2}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NOTIFY_SOCKET", path)
	return func() (string, int) {
		t.Helper()
		b, oob := make([]byte, 1000), make([]byte, 100)
		n, on, _, _, err := unix.Recvmsg(s, b, oob, 0)
		if err != nil {
			t.Fatal(err)
		}
		msgs, err := unix.ParseSocketControlMessage(oob[:on])
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range msgs {
			fds, err := unix.ParseUnixRights(&m)
			if err != nil {
				t.Fatal(err)
			}
			return string(b[:n]), fds[0]
		}
		return string(b[:n]), 0
	}
}

func TestReady(t *testing.T) {
	next := systemd(t)
	if err := Ready(); err != nil {
		t.Fatal(err)
	}
	if m, _ := next(); m != "READY=1" {
		t.Errorf("%q", m)
	}
	t.Setenv("NOTIFY_SOCKET", "")
	if err := Ready(); err != nil {
		t.Errorf("without systemd: %v", err)
	}
	t.Setenv("NOTIFY_SOCKET", "/nowhere")
	if err := Ready(); err == nil {
		t.Error("a lost message went unnoticed")
	}
}

// The fallback of systemd 241 compares inode and status flags. Several event
// descriptors share one inode, like GPIO lines do.
func TestStoredDescriptorsLookDifferent(t *testing.T) {
	next := systemd(t)
	s := &Store{marks: map[string]int{}}
	seen := map[int]string{}
	for i := range MaxStored {
		name := "gpio-" + string(rune('a'+i))
		fd, err := unix.Eventfd(0, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer unix.Close(fd)
		if err := s.Keep(name, fd); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		m, got := next()
		if got == 0 || !strings.Contains(m, "FDSTORE=1") || !strings.Contains(m, "FDNAME="+name) {
			t.Fatalf("message %q, descriptor %d", m, got)
		}
		defer unix.Close(got)
		if other := seen[flags(got)]; other != "" {
			t.Errorf("%s and %s look the same", name, other)
		}
		seen[flags(got)] = name
	}
	fd, err := unix.Eventfd(0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	if err := s.Keep("one-too-many", fd); err == nil {
		t.Error("systemd would silently drop this one")
	}
	if err := s.Forget("gpio-a"); err != nil {
		t.Fatal(err)
	}
	if m, _ := next(); !strings.Contains(m, "FDSTOREREMOVE=1") || !strings.Contains(m, "FDNAME=gpio-a") {
		t.Errorf("%q", m)
	}
	if err := s.Keep("one-too-many", fd); err != nil {
		t.Errorf("after making room: %v", err)
	}
}

func TestTakeIgnoresDescriptorsOfOthers(t *testing.T) {
	t.Setenv("LISTEN_PID", "1")
	t.Setenv("LISTEN_FDS", "1")
	t.Setenv("LISTEN_FDNAMES", "gpio-23")
	if _, kept := Take(); len(kept) != 0 {
		t.Errorf("%v", kept)
	}
	if os.Getenv("LISTEN_FDS") != "" {
		t.Error("children would inherit the variables")
	}
}
