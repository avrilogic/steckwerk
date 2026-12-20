//go:build linux

package server

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect/v2"

	v1 "code.jeanavril.com/jean/steckwerk/gen/steckwerk/v1"
	"code.jeanavril.com/jean/steckwerk/gen/steckwerk/v1/steckwerkv1connect"
	"code.jeanavril.com/jean/steckwerk/internal/identity"
	"code.jeanavril.com/jean/steckwerk/internal/l10n"
)

// silentAfter ends a session without any message; agents ping every 10 s.
const silentAfter = 30 * time.Second

// session is one open connection of an agent.
type session struct {
	agentID string
	stream  steckwerkv1connect.AgentServiceSessionServerStream
	end     context.CancelCauseFunc

	mu      sync.Mutex
	lastID  uint64
	waiting map[uint64]chan error
}

var errGone error = l10n.Error{EN: "the agent is not connected", DE: "der Agent ist nicht verbunden"}

func (s *session) send(m *v1.SessionResponse) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stream.Send(m)
}

// command sends an order and waits for the agent's answer.
func (s *session) command(ctx context.Context, m *v1.SessionResponse) error {
	if s == nil {
		return errGone
	}
	ch := make(chan error, 1)
	s.mu.Lock()
	if s.waiting == nil {
		s.mu.Unlock()
		return errGone
	}
	s.lastID++
	m.CommandId = s.lastID
	s.waiting[m.CommandId] = ch
	err := s.stream.Send(m)
	s.mu.Unlock()
	if err != nil {
		return errGone
	}
	select {
	case err := <-ch:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(commandLimit):
		return errors.New(l10n.T("the agent does not answer", "der Agent antwortet nicht"))
	}
}

func (s *session) result(r *v1.CommandResult) {
	s.mu.Lock()
	ch := s.waiting[r.GetCommandId()]
	delete(s.waiting, r.GetCommandId())
	s.mu.Unlock()
	if ch == nil {
		return
	}
	if r.GetError() != "" {
		ch <- errors.New(r.GetError())
		return
	}
	ch <- nil
}

func (s *session) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, ch := range s.waiting {
		ch <- errGone
	}
	s.waiting = nil
}

// agentService is the side the agents talk to.
type agentService struct{ c *core }

func (a agentService) Join(ctx context.Context, req *v1.JoinRequest) (*v1.JoinResponse, error) {
	name := strings.TrimSpace(req.GetHostname())
	if name == "" || len(name) > 64 {
		return nil, connect.NewError(connect.CodeInvalidArgument, l10n.T("host name missing", "Name des Rechners fehlt"))
	}
	if !useJoinCode(a.c.stateDir, req.GetCode()) {
		return nil, connect.NewError(connect.CodePermissionDenied, l10n.T("the join code has expired or was used already", "der Beitrittscode ist abgelaufen oder schon benutzt"))
	}
	token := identity.Secret()
	c := a.c
	c.mu.Lock()
	defer c.mu.Unlock()
	// A machine that joins again keeps its rules and pins.
	for i := range c.st.Agents {
		if sa := &c.st.Agents[i]; sa.Name == name && c.agents[sa.ID].session == nil {
			old := sa.TokenHash
			sa.TokenHash = identity.Hash(token)
			if err := c.save(); err != nil {
				sa.TokenHash = old
				return nil, internal(err)
			}
			c.event(false, l10n.F("%s joined again", "%s ist neu beigetreten", name))
			return &v1.JoinResponse{AgentId: sa.ID, Token: token}, nil
		}
	}
	id := slug(name, func(s string) bool { return c.st.agent(s) != nil })
	c.st.Agents = append(c.st.Agents, storedAgent{ID: id, Name: name, TokenHash: identity.Hash(token)})
	if err := c.save(); err != nil {
		c.st.Agents = c.st.Agents[:len(c.st.Agents)-1]
		return nil, internal(err)
	}
	c.agents[id] = &agentState{since: time.Now()}
	c.event(false, l10n.F("%s joined", "%s ist beigetreten", name))
	return &v1.JoinResponse{AgentId: id, Token: token}, nil
}

func internal(err error) error { return connect.NewError(connect.CodeInternal, err.Error()) }

func (a agentService) authenticate(ctx context.Context) (string, error) {
	info, ok := connect.CallInfoForServerContext(ctx)
	if !ok {
		return "", connect.NewError(connect.CodeUnauthenticated, l10n.T("token missing", "Token fehlt"))
	}
	token, ok := strings.CutPrefix(info.RequestHeader().Get("Authorization"), "Bearer ")
	if ok {
		a.c.mu.Lock()
		defer a.c.mu.Unlock()
		for _, sa := range a.c.st.Agents {
			if identity.HashMatches(sa.TokenHash, token) {
				return sa.ID, nil
			}
		}
	}
	return "", connect.NewError(connect.CodeUnauthenticated, l10n.T("unknown token, the agent has to join again", "unbekanntes Token, der Agent muss neu beitreten"))
}

func (a agentService) Session(ctx context.Context, stream steckwerkv1connect.AgentServiceSessionServerStream) error {
	id, err := a.authenticate(ctx)
	if err != nil {
		return err
	}
	first, err := stream.Receive()
	if err != nil {
		return err
	}
	if first.GetHello() == nil {
		return connect.NewError(connect.CodeInvalidArgument, l10n.T("the first message must be Hello", "die erste Nachricht muss Hello sein"))
	}
	ctx, end := context.WithCancelCause(ctx)
	defer end(nil)
	s := &session{agentID: id, stream: stream, end: end, waiting: map[uint64]chan error{}}
	if !a.c.opened(ctx, s, first.GetHello()) {
		return connect.NewError(connect.CodeUnauthenticated, l10n.T("the agent was removed", "der Agent wurde entfernt"))
	}
	defer a.c.closed(s)
	defer s.close()

	// Receive does not end with ctx, so it runs beside the loop. Returning
	// from here tears the stream down and ends it.
	msgs := make(chan *v1.SessionRequest)
	go func() {
		for {
			m, err := stream.Receive()
			if err != nil {
				end(err)
				return
			}
			select {
			case msgs <- m:
			case <-ctx.Done():
				return
			}
		}
	}()
	silent := time.NewTimer(silentAfter)
	defer silent.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-silent.C:
			return connect.NewError(connect.CodeDeadlineExceeded, l10n.T("the agent is silent", "der Agent schweigt"))
		case m := <-msgs:
			silent.Reset(silentAfter)
			switch {
			case m.GetPing() != nil:
				if err := s.send(&v1.SessionResponse{Command: &v1.SessionResponse_Ping{Ping: &v1.Ping{}}}); err != nil {
					return err
				}
			case m.GetResult() != nil:
				s.result(m.GetResult())
			case m.GetUsbDevices() != nil:
				a.c.gotDevices(s, m.GetUsbDevices().GetDevices())
			case m.GetGpioLines() != nil:
				a.c.gotLines(s, m.GetGpioLines().GetLines())
			}
		}
	}
}

func (c *core) opened(ctx context.Context, s *session, hello *v1.Hello) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	a := c.agents[s.agentID]
	if a == nil {
		return false
	}
	if a.session != nil {
		a.session.end(errors.New(l10n.T("replaced by a new session", "durch eine neue Sitzung ersetzt")))
	} else {
		a.since = time.Now()
		c.event(false, l10n.F("%s is connected", "%s ist verbunden", c.agentName(s.agentID)))
	}
	a.session, a.hello, a.usbKnown = s, hello, false
	if info, ok := connect.CallInfoForServerContext(ctx); ok {
		a.address = peer(info)
	}
	for k, at := range c.attempts {
		if k.agent == s.agentID {
			at.next, at.fails = time.Time{}, 0
		}
	}
	c.pushLanguage(ctx, s)
	c.pushPins(ctx, s)
	c.changed()
	return true
}

func peer(info *connect.CallInfo) string {
	host, _, err := net.SplitHostPort(info.PeerAddr)
	if err != nil {
		return info.PeerAddr
	}
	return host
}

// pushLanguage tells the agent how to word its messages (c.mu held).
func (c *core) pushLanguage(ctx context.Context, s *session) {
	set := &v1.SetLanguage{Language: l10n.Get()}
	c.background(func() {
		err := s.command(ctx, &v1.SessionResponse{Command: &v1.SessionResponse_SetLanguage{SetLanguage: set}})
		if err != nil && !errors.Is(err, errGone) && ctx.Err() == nil {
			c.log.Warn("language not passed on", "agent", s.agentID, "err", err)
		}
	})
}

// pushPins tells the agent which lines to hold (c.mu held).
func (c *core) pushPins(ctx context.Context, s *session) {
	set := &v1.SetGpio{}
	for _, p := range c.st.Pins {
		if p.AgentID == s.agentID {
			set.Lines = append(set.Lines, p.config())
		}
	}
	c.background(func() {
		err := s.command(ctx, &v1.SessionResponse{Command: &v1.SessionResponse_SetGpio{SetGpio: set}})
		if err != nil && !errors.Is(err, errGone) && ctx.Err() == nil {
			c.mu.Lock()
			defer c.mu.Unlock()
			c.event(true, l10n.F("%s: %v", "%s: %v", c.agentName(s.agentID), err))
		}
	})
}

func (c *core) closed(s *session) {
	c.mu.Lock()
	defer c.mu.Unlock()
	a := c.agents[s.agentID]
	if a == nil || a.session != s {
		return
	}
	// The USB links stay as they are. They do not depend on this session.
	a.session, a.since = nil, time.Now()
	c.event(true, l10n.F("%s is no longer connected", "%s ist nicht mehr verbunden", c.agentName(s.agentID)))
}

func (c *core) gotDevices(s *session, devices []*v1.UsbDevice) {
	c.mu.Lock()
	defer c.mu.Unlock()
	a := c.agents[s.agentID]
	if a == nil || a.session != s {
		return
	}
	if a.usbKnown {
		c.reportPlugged(s.agentID, a.devices, devices)
	}
	a.devices, a.usbKnown = devices, true
	c.changed()
	c.wake()
}

// reportPlugged notes what was plugged in or pulled out.
func (c *core) reportPlugged(agentID string, before, after []*v1.UsbDevice) {
	has := func(list []*v1.UsbDevice, d *v1.UsbDevice) bool {
		for _, o := range list {
			if o.GetBusId() == d.GetBusId() && o.GetDevId() == d.GetDevId() {
				return true
			}
		}
		return false
	}
	for _, d := range before {
		if !has(after, d) {
			c.event(false, l10n.F("%s unplugged from %s", "%s an %s abgezogen", c.deviceName(agentID, d), d.GetBusId()))
		}
	}
	for _, d := range after {
		if !has(before, d) {
			c.event(false, l10n.F("%s plugged into %s", "%s an %s eingesteckt", c.deviceName(agentID, d), d.GetBusId()))
		}
	}
}

func (c *core) gotLines(s *session, lines []*v1.GpioLine) {
	c.mu.Lock()
	defer c.mu.Unlock()
	a := c.agents[s.agentID]
	if a == nil || a.session != s {
		return
	}
	a.lines = lines
	c.changed()
}

// agentSession returns the open session of an agent.
func (c *core) agentSession(id string) (*session, error) {
	a := c.agents[id]
	if a == nil {
		return nil, connect.NewError(connect.CodeNotFound, l10n.T("this agent does not exist", "diesen Agenten gibt es nicht"))
	}
	if a.session == nil {
		return nil, connect.NewError(connect.CodeUnavailable, fmt.Sprintf(l10n.T("%s is not connected", "%s ist nicht verbunden"), c.agentName(id)))
	}
	return a.session, nil
}
