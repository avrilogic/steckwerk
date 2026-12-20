//go:build linux

// Package agent runs on the Raspberry Pi. It reports USB devices and GPIO
// lines to the server and does what the server asks. It decides nothing by
// itself and never ends a working USB link.
package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/proto"

	v1 "code.jeanavril.com/jean/steckwerk/gen/steckwerk/v1"
	"code.jeanavril.com/jean/steckwerk/gen/steckwerk/v1/steckwerkv1connect"
	"code.jeanavril.com/jean/steckwerk/internal/identity"
	"code.jeanavril.com/jean/steckwerk/internal/l10n"
	"code.jeanavril.com/jean/steckwerk/internal/sd"
	"code.jeanavril.com/jean/steckwerk/internal/usb"
	"code.jeanavril.com/jean/steckwerk/internal/version"
)

// Config is everything the agent needs to run.
type Config struct {
	StateDir   string // survives reboots: identity, list of pins
	RuntimeDir string // gone after a reboot, like the links it describes
	GPIOChip   string
	Root       string // "/" except in tests
}

const (
	pollEvery  = 2 * time.Second  // a glance at links and lines
	fullEvery  = 30 * time.Second // everything, costs a Pi 1 about 0.2 s
	pingEvery  = 10 * time.Second
	deadAfter  = 30 * time.Second // without any message from the server
	retryFirst = time.Second
	retryMax   = 15 * time.Second
)

func identityFile(dir string) string { return filepath.Join(dir, "agent.json") }

// Join trades a join code for a token and remembers it.
func Join(ctx context.Context, cfg Config, code string) error {
	c, err := identity.ParseJoinCode(code)
	if err != nil {
		return err
	}
	hostname, err := os.Hostname()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(cfg.StateDir, 0o700); err != nil {
		return err
	}
	res, err := client(identity.PinnedClient(c.Fingerprint), c.Server).Join(ctx, &v1.JoinRequest{Code: c.Secret, Hostname: hostname})
	if err != nil {
		return fmt.Errorf(l10n.T("join: %w", "Beitritt: %w"), err)
	}
	return identity.WriteJSON(identityFile(cfg.StateDir), identity.Agent{
		Server: c.Server, Fingerprint: c.Fingerprint, AgentID: res.GetAgentId(), Token: res.GetToken(),
	})
}

func client(h *http.Client, server string) steckwerkv1connect.AgentServiceClient {
	return steckwerkv1connect.NewAgentServiceClient(connect.NewClient(connecthttp.NewTransport(h, "https://"+server)))
}

type agent struct {
	log   *slog.Logger
	id    identity.Agent
	http  *http.Client
	links *links
	pins  *pins
	root  string
	dir   string // state directory
}

// Run connects to the server and stays connected until ctx ends.
func Run(ctx context.Context, log *slog.Logger, cfg Config) error {
	// The lines come first: until they are taken over, nothing else matters.
	store, kept := sd.Take()
	if err := os.MkdirAll(cfg.StateDir, 0o700); err != nil {
		return err
	}
	if b, err := os.ReadFile(filepath.Join(cfg.StateDir, "language")); err == nil {
		_ = l10n.Set(strings.TrimSpace(string(b)))
	}
	p, err := openPins(log, cfg.GPIOChip, cfg.StateDir, store, kept)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(cfg.RuntimeDir, 0o700); err != nil {
		return err
	}
	l, err := openLinks(log, usb.Host{Root: cfg.Root}, cfg.RuntimeDir)
	if err != nil {
		log.Error("list of data links unreadable, starting empty", "err", err)
	}
	a := &agent{log: log, links: l, pins: p, root: cfg.Root, dir: cfg.StateDir}
	if err := sd.Ready(); err != nil {
		log.Error("cannot tell systemd that the agent is ready", "err", err)
	}

	for a.id.Token == "" {
		if err := identity.ReadJSON(identityFile(cfg.StateDir), &a.id); err != nil {
			return err
		}
		if a.id.Token != "" {
			break
		}
		log.Warn("not joined to a server yet, see: steckwerk join")
		if !sleep(ctx, 10*time.Second) {
			return nil
		}
	}
	a.http = identity.PinnedClient(a.id.Fingerprint)

	wait := retryFirst
	for ctx.Err() == nil {
		start := time.Now()
		err := a.session(ctx)
		if ctx.Err() != nil {
			break
		}
		a.http.CloseIdleConnections()
		if time.Since(start) > deadAfter {
			wait = retryFirst
		}
		log.Warn("no connection to the server", "err", err, "retry", wait)
		if !sleep(ctx, wait+time.Duration(rand.Int64N(int64(wait/4)))) {
			break
		}
		wait = min(wait*2, retryMax)
	}
	return nil
}

func sleep(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

func (a *agent) session(parent context.Context) error {
	ctx, cancel := context.WithCancelCause(parent)
	defer cancel(nil)
	ctx, info := connect.NewClientContext(ctx)
	info.RequestHeader().Set("Authorization", "Bearer "+a.id.Token)
	stream, err := client(a.http, a.id.Server).Session(ctx)
	if err != nil {
		return err
	}
	defer stream.Close()
	// Canceling ctx alone does not end Receive: Go's HTTP/2 client does not look
	// at it while it waits for the next message to send.
	defer context.AfterFunc(ctx, func() { stream.Close() })()

	var sendMu sync.Mutex
	send := func(m *v1.SessionRequest) error {
		sendMu.Lock()
		defer sendMu.Unlock()
		return stream.Send(m)
	}
	if err := send(&v1.SessionRequest{Event: &v1.SessionRequest_Hello{Hello: a.hello()}}); err != nil {
		return firstError(err, stream)
	}

	watchdog := time.AfterFunc(deadAfter, func() { cancel(errors.New(l10n.T("the server is silent", "der Server schweigt"))) })
	defer watchdog.Stop()

	changed := make(chan struct{}, 1)
	poke := func() {
		select {
		case changed <- struct{}{}:
		default:
		}
	}
	go func() {
		if err := usb.Watch(ctx, poke); err != nil && ctx.Err() == nil {
			a.log.Warn("kernel USB events unavailable, polling instead", "err", err)
		}
	}()
	go func() { cancel(a.reportLoop(ctx, send, changed)) }()

	a.log.Info("connected", "server", a.id.Server)
	for {
		msg, err := stream.Receive()
		if err != nil {
			if cause := context.Cause(ctx); cause != nil && parent.Err() == nil {
				return cause
			}
			return err
		}
		watchdog.Reset(deadAfter)
		if msg.GetPing() != nil {
			continue
		}
		go func() {
			res := &v1.CommandResult{CommandId: msg.GetCommandId()}
			if err := a.do(ctx, msg); err != nil {
				a.log.Error("command", "err", err)
				res.Error = err.Error()
			}
			poke()
			_ = send(&v1.SessionRequest{Event: &v1.SessionRequest_Result{Result: res}})
		}()
	}
}

// firstError prefers the server's reason over the bare end of the stream that
// Send reports.
func firstError(err error, stream steckwerkv1connect.AgentServiceSessionClientStream) error {
	if _, rerr := stream.Receive(); rerr != nil {
		return rerr
	}
	return err
}

func (a *agent) do(ctx context.Context, msg *v1.SessionResponse) error {
	switch c := msg.GetCommand().(type) {
	case *v1.SessionResponse_ExportUsb:
		return a.links.export(ctx, a.id.Server, c.ExportUsb)
	case *v1.SessionResponse_ReleaseUsb:
		return a.links.release(c.ReleaseUsb.GetBusId())
	case *v1.SessionResponse_SetGpio:
		var w []pinConfig
		for _, l := range c.SetGpio.GetLines() {
			w = append(w, pinConfig{
				Offset:        l.GetOffset(),
				Output:        l.GetDirection() == v1.GpioDirection_GPIO_DIRECTION_OUTPUT,
				ActiveLow:     l.GetActiveLow(),
				InitialActive: l.GetInitialActive(),
			})
		}
		return a.pins.set(w)
	case *v1.SessionResponse_SwitchGpio:
		return a.pins.switchTo(c.SwitchGpio.GetOffset(), c.SwitchGpio.GetActive())
	case *v1.SessionResponse_SetLanguage:
		return a.setLanguage(c.SetLanguage.GetLanguage())
	}
	return errors.New(l10n.T("the agent does not know this command, please update it", "der Agent kennt diesen Auftrag nicht, bitte aktualisieren"))
}

// setLanguage words the agent's messages as the server says, also after a
// restart.
func (a *agent) setLanguage(lang string) error {
	if err := l10n.Set(lang); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(a.dir, "language"), []byte(lang+"\n"), 0o600)
}

// reportLoop sends devices and lines whenever they changed, and pings.
func (a *agent) reportLoop(ctx context.Context, send func(*v1.SessionRequest) error, changed <-chan struct{}) error {
	poll, ping, full := time.NewTicker(pollEvery), time.NewTicker(pingEvery), time.NewTicker(fullEvery)
	defer poll.Stop()
	defer ping.Stop()
	defer full.Stop()
	var lastUSB *v1.UsbDevices
	var lastGPIO *v1.GpioLines
	for {
		seen := a.glance()
		if devices, err := a.links.report(); err != nil {
			a.log.Error("reading USB devices", "err", err)
		} else if u := (&v1.UsbDevices{Devices: devices}); lastUSB == nil || !proto.Equal(u, lastUSB) {
			if err := send(&v1.SessionRequest{Event: &v1.SessionRequest_UsbDevices{UsbDevices: u}}); err != nil {
				return err
			}
			lastUSB = u
		}
		if g := (&v1.GpioLines{Lines: a.pins.report()}); lastGPIO == nil || !proto.Equal(g, lastGPIO) {
			if err := send(&v1.SessionRequest{Event: &v1.SessionRequest_GpioLines{GpioLines: g}}); err != nil {
				return err
			}
			lastGPIO = g
		}
	wait:
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ping.C:
			if err := send(&v1.SessionRequest{Event: &v1.SessionRequest_Ping{Ping: &v1.Ping{}}}); err != nil {
				return err
			}
			goto wait
		case <-changed:
			// A replug comes as a burst of events.
			if !sleep(ctx, 150*time.Millisecond) {
				return ctx.Err()
			}
		case <-poll.C:
			if a.glance() == seen {
				goto wait
			}
		case <-full.C:
		}
	}
}

// glance is a cheap summary of what changes without a message from the kernel:
// the state of the links and the level of the lines.
func (a *agent) glance() string { return a.links.glance() + "/" + a.pins.glance() }

func (a *agent) hello() *v1.Hello {
	h := &v1.Hello{Version: version.Version}
	h.Hostname, _ = os.Hostname()
	var u unix.Utsname
	if unix.Uname(&u) == nil {
		h.Kernel = strings.TrimRight(string(u.Release[:]), "\x00")
	}
	return h
}
