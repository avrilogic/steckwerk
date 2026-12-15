//go:build linux

package datalink

import (
	"io"
	"net"
	"testing"
)

type result struct {
	id   string
	conn *net.TCPConn
	err  error
}

func serve(t *testing.T, take func(string) ([]byte, bool)) (string, <-chan result) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	ch := make(chan result, 1)
	go func() {
		c, err := l.Accept()
		if err != nil {
			ch <- result{err: err}
			return
		}
		conn := c.(*net.TCPConn)
		id, err := Accept(conn, take)
		if err != nil {
			conn.Close()
		}
		ch <- result{id, conn, err}
	}()
	return l.Addr().String(), ch
}

func TestHandshakeLeavesTheStreamUntouched(t *testing.T) {
	ticket, link := NewTicket(), NewLinkID()
	addr, done := serve(t, func(id string) ([]byte, bool) { return ticket, id == link })
	agent, err := Dial(t.Context(), addr, link, ticket)
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()
	r := <-done
	if r.err != nil || r.id != link {
		t.Fatalf("server side: id %q, err %v", r.id, r.err)
	}
	defer r.conn.Close()
	// What follows belongs to the kernel and must arrive complete.
	go r.conn.Write([]byte("URB"))
	got := make([]byte, 3)
	if _, err := io.ReadFull(agent, got); err != nil || string(got) != "URB" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestWrongTicketIsRefused(t *testing.T) {
	link := NewLinkID()
	addr, done := serve(t, func(string) ([]byte, bool) { return NewTicket(), true })
	if _, err := Dial(t.Context(), addr, link, NewTicket()); err == nil {
		t.Fatal("agent accepted a server that does not know the ticket")
	}
	if r := <-done; r.err == nil {
		t.Fatal("server accepted a wrong ticket")
	}
}

func TestUnknownLinkIsRefused(t *testing.T) {
	addr, done := serve(t, func(string) ([]byte, bool) { return nil, false })
	if _, err := Dial(t.Context(), addr, NewLinkID(), NewTicket()); err == nil {
		t.Fatal("dial succeeded")
	}
	if r := <-done; r.err == nil {
		t.Fatal("server accepted an unknown link")
	}
}
