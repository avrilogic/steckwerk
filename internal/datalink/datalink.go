//go:build linux

// Package datalink sets up the TCP connection that carries USB/IP. The agent
// dials, both sides prove that they know the one-time ticket from the control
// channel, and then both kernels take the socket over. USB/IP itself has no
// authentication, this is where it gets one. The data stays unencrypted.
package datalink

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"time"

	"golang.org/x/sys/unix"

	"code.jeanavril.com/jean/steckwerk/internal/l10n"
)

// DeadAfter is how long a link may be silent despite data or probes before the
// kernel gives it up. Klipper gives up after about 5 s anyway.
const DeadAfter = 10 * time.Second

const (
	magic            = "SWK1"
	nonceLen         = 32
	linkLen          = 16
	macLen           = sha256.Size
	handshakeTimeout = 5 * time.Second
)

// NewLinkID returns a random link ID in hex.
func NewLinkID() string {
	b := make([]byte, linkLen)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// NewTicket returns a secret for one connection.
func NewTicket() []byte {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return b
}

func mac(ticket []byte, side string, nonce, link []byte) []byte {
	h := hmac.New(sha256.New, ticket)
	h.Write([]byte(side))
	h.Write(nonce)
	h.Write(link)
	return h.Sum(nil)
}

// Dial connects the agent to the server.
func Dial(ctx context.Context, addr, linkID string, ticket []byte) (*net.TCPConn, error) {
	link, err := hex.DecodeString(linkID)
	if err != nil || len(link) != linkLen {
		return nil, errors.New(l10n.T("invalid data link ID", "ungültige Kennung der Datenleitung"))
	}
	d := net.Dialer{Timeout: handshakeTimeout}
	c, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf(l10n.T("data link: %w", "Datenleitung: %w"), err)
	}
	conn := c.(*net.TCPConn)
	if err := dialHandshake(conn, link, ticket); err != nil {
		conn.Close()
		return nil, fmt.Errorf(l10n.T("data link: %w", "Datenleitung: %w"), err)
	}
	return conn, nil
}

func dialHandshake(conn *net.TCPConn, link, ticket []byte) error {
	if err := prepare(conn); err != nil {
		return err
	}
	// Read exactly what belongs to the handshake. The next byte is USB/IP and
	// belongs to the kernel.
	hello := make([]byte, len(magic)+nonceLen)
	if _, err := io.ReadFull(conn, hello); err != nil {
		return err
	}
	if string(hello[:len(magic)]) != magic {
		return errors.New(l10n.T("the other end is not a steckwerk server", "die Gegenstelle ist kein steckwerk-Server"))
	}
	nonce := hello[len(magic):]
	if _, err := conn.Write(append(append([]byte{}, link...), mac(ticket, "agent", nonce, link)...)); err != nil {
		return err
	}
	answer := make([]byte, macLen)
	if _, err := io.ReadFull(conn, answer); err != nil {
		return errors.New(l10n.T("the server refuses the ticket", "der Server lehnt das Ticket ab"))
	}
	if !hmac.Equal(answer, mac(ticket, "server", nonce, link)) {
		return errors.New(l10n.T("the server does not know the ticket", "der Server kennt das Ticket nicht"))
	}
	return conn.SetDeadline(time.Time{})
}

// Accept runs the server's side of the handshake. take is asked for the ticket
// of a link and must hand it out only once.
func Accept(conn *net.TCPConn, take func(linkID string) ([]byte, bool)) (string, error) {
	if err := prepare(conn); err != nil {
		return "", err
	}
	nonce := make([]byte, nonceLen)
	_, _ = rand.Read(nonce)
	if _, err := conn.Write(append([]byte(magic), nonce...)); err != nil {
		return "", err
	}
	msg := make([]byte, linkLen+macLen)
	if _, err := io.ReadFull(conn, msg); err != nil {
		return "", err
	}
	link := msg[:linkLen]
	id := hex.EncodeToString(link)
	ticket, ok := take(id)
	if !ok || !hmac.Equal(msg[linkLen:], mac(ticket, "agent", nonce, link)) {
		return "", errors.New(l10n.T("unknown ticket", "unbekanntes Ticket"))
	}
	if _, err := conn.Write(mac(ticket, "server", nonce, link)); err != nil {
		return "", err
	}
	return id, conn.SetDeadline(time.Time{})
}

// prepare sets the socket options that stay in force once the kernel has the
// socket: no delay, and an end after DeadAfter without any answer.
func prepare(conn *net.TCPConn) error {
	err := errors.Join(
		conn.SetDeadline(time.Now().Add(handshakeTimeout)),
		conn.SetNoDelay(true),
		conn.SetKeepAliveConfig(net.KeepAliveConfig{Enable: true, Idle: 3 * time.Second, Interval: 2 * time.Second, Count: 4}),
	)
	raw, rawErr := conn.SyscallConn()
	if rawErr != nil {
		return rawErr
	}
	var optErr error
	ctlErr := raw.Control(func(fd uintptr) {
		optErr = unix.SetsockoptInt(int(fd), unix.IPPROTO_TCP, unix.TCP_USER_TIMEOUT, int(DeadAfter/time.Millisecond))
	})
	return errors.Join(err, ctlErr, optErr)
}

// WithFD calls f with the descriptor of the connection.
func WithFD(conn *net.TCPConn, f func(fd uintptr) error) error {
	raw, err := conn.SyscallConn()
	if err != nil {
		return err
	}
	var inner error
	if err := raw.Control(func(fd uintptr) { inner = f(fd) }); err != nil {
		return err
	}
	return inner
}
