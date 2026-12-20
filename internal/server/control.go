//go:build linux

package server

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "code.jeanavril.com/jean/steckwerk/gen/steckwerk/v1"
	"code.jeanavril.com/jean/steckwerk/gen/steckwerk/v1/steckwerkv1connect"
	"code.jeanavril.com/jean/steckwerk/internal/l10n"
	"code.jeanavril.com/jean/steckwerk/internal/usb"
)

// controlService is the side the web UI talks to, and part of it what the
// control socket offers.
type controlService struct {
	c    *core
	auth *auth // nil behind the control socket, which has no login
	// joinCode makes a code for a new agent.
	joinCode func() (string, time.Time, error)
}

func invalid(en, de string, args ...any) error {
	return connect.NewError(connect.CodeInvalidArgument, fmt.Sprintf(l10n.T(en, de), args...))
}

// notFound says that something is gone, e.g. notFound("This rule", "Diese Regel").
func notFound(en, de string) error {
	return connect.NewError(connect.CodeNotFound, l10n.T(en+" no longer exists", de+" gibt es nicht mehr"))
}

// Watch sends the state at once and after every change, at most 10 times a
// second.
func (s controlService) Watch(ctx context.Context, _ *v1.WatchRequest, stream steckwerkv1connect.ControlServiceWatchServerStream) error {
	ch := make(chan struct{}, 1)
	s.c.mu.Lock()
	s.c.watchers[ch] = struct{}{}
	s.c.mu.Unlock()
	defer func() {
		s.c.mu.Lock()
		delete(s.c.watchers, ch)
		s.c.mu.Unlock()
	}()
	// A message now and then lets a dead connection be noticed.
	again := time.NewTicker(20 * time.Second)
	defer again.Stop()
	for {
		if err := stream.Send(s.c.snapshot()); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(100 * time.Millisecond):
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ch:
		case <-again.C:
			if s.auth == nil {
				continue
			}
			if err := s.auth.check(ctx); err != nil {
				return err
			}
		}
	}
}

func (s controlService) CreateJoinCode(context.Context, *v1.CreateJoinCodeRequest) (*v1.CreateJoinCodeResponse, error) {
	code, expires, err := s.joinCode()
	if err != nil {
		return nil, internal(err)
	}
	return &v1.CreateJoinCodeResponse{Code: code, Expires: timestamppb.New(expires)}, nil
}

// update changes the stored state and puts it back if it cannot be saved
// (c.mu held).
func (c *core) update(change func(st *storedState) error) error {
	old := storedState{Agents: slices.Clone(c.st.Agents), Rules: slices.Clone(c.st.Rules), Pins: slices.Clone(c.st.Pins), Language: c.st.Language}
	err := change(&c.st)
	if err == nil {
		if err = c.save(); err != nil {
			err = internal(err)
		}
	}
	if err != nil {
		c.st = old
		return err
	}
	c.changed()
	c.wake()
	return nil
}

// SetLanguage changes the language for the web UI, the server and its agents.
func (s controlService) SetLanguage(_ context.Context, req *v1.SetLanguageRequest) (*v1.SetLanguageResponse, error) {
	lang := req.GetLanguage()
	if lang != l10n.EN && lang != l10n.DE {
		return nil, invalid("unknown language %q", "unbekannte Sprache %q", lang)
	}
	s.c.mu.Lock()
	defer s.c.mu.Unlock()
	if err := s.c.update(func(st *storedState) error { st.Language = lang; return nil }); err != nil {
		return nil, err
	}
	_ = l10n.Set(lang)
	for _, a := range s.c.agents {
		if a.session != nil {
			s.c.pushLanguage(s.c.ctx, a.session)
		}
	}
	return &v1.SetLanguageResponse{}, nil
}

func (s controlService) RemoveAgent(_ context.Context, req *v1.RemoveAgentRequest) (*v1.RemoveAgentResponse, error) {
	c := s.c
	c.mu.Lock()
	defer c.mu.Unlock()
	a := c.agents[req.GetAgentId()]
	if a == nil {
		return nil, notFound("This agent", "Diesen Agenten")
	}
	for _, l := range c.links {
		if l.AgentID == req.GetAgentId() {
			return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Sprintf(l10n.T("%s is still connected. Disconnect it first, then remove.", "%s ist noch verbunden. Erst lösen, dann entfernen."), l.Name))
		}
	}
	name := c.agentName(req.GetAgentId())
	err := c.update(func(st *storedState) error {
		st.Agents = slices.DeleteFunc(st.Agents, func(a storedAgent) bool { return a.ID == req.GetAgentId() })
		st.Rules = slices.DeleteFunc(st.Rules, func(r storedRule) bool { return r.AgentID == req.GetAgentId() })
		st.Pins = slices.DeleteFunc(st.Pins, func(p storedPin) bool { return p.AgentID == req.GetAgentId() })
		return nil
	})
	if err != nil {
		return nil, err
	}
	delete(c.agents, req.GetAgentId())
	if a.session != nil {
		a.session.end(errors.New(l10n.T("the agent was removed", "der Agent wurde entfernt")))
	}
	c.event(false, l10n.F("%s was removed", "%s wurde entfernt", name))
	return &v1.RemoveAgentResponse{}, nil
}

func (s controlService) SetAutoNew(_ context.Context, req *v1.SetAutoNewRequest) (*v1.SetAutoNewResponse, error) {
	s.c.mu.Lock()
	defer s.c.mu.Unlock()
	return &v1.SetAutoNewResponse{}, s.c.update(func(st *storedState) error {
		a := st.agent(req.GetAgentId())
		if a == nil {
			return notFound("This agent", "Diesen Agenten")
		}
		a.AutoNew = req.GetAutoNew()
		return nil
	})
}

func (s controlService) SetRule(ctx context.Context, req *v1.SetRuleRequest) (*v1.SetRuleResponse, error) {
	in := req.GetRule()
	r := storedRule{
		AgentID: in.GetAgentId(), VendorID: in.GetVendorId(), ProductID: in.GetProductId(),
		BusID: in.GetBusId(), Action: in.GetAction(), Name: strings.TrimSpace(in.GetName()),
	}
	switch {
	case r.VendorID > 0xffff || r.ProductID > 0xffff || r.VendorID == 0:
		return nil, invalid("invalid VID:PID", "VID:PID ist ungültig")
	case r.BusID != "" && !usb.ValidBusID(r.BusID):
		return nil, invalid("invalid port %q", "der Anschluss %q ist ungültig", r.BusID)
	case r.Action < v1.RuleAction_RULE_ACTION_AUTO || r.Action > v1.RuleAction_RULE_ACTION_NEVER:
		return nil, invalid("unknown rule", "die Regel ist unbekannt")
	case len(r.Name) > 80:
		return nil, invalid("the name is too long", "der Name ist zu lang")
	}
	s.c.mu.Lock()
	defer s.c.mu.Unlock()
	err := s.c.update(func(st *storedState) error {
		if st.agent(r.AgentID) == nil {
			return notFound("This agent", "Diesen Agenten")
		}
		r.ID = fmt.Sprintf("%s-%04x-%04x-%s", r.AgentID, r.VendorID, r.ProductID, r.BusID)
		st.Rules = slices.DeleteFunc(st.Rules, func(o storedRule) bool { return o.ID == r.ID })
		st.Rules = append(st.Rules, r)
		return nil
	})
	if err != nil {
		return nil, err
	}
	for k, a := range s.c.attempts {
		if k.agent == r.AgentID && r.Action == v1.RuleAction_RULE_ACTION_AUTO && s.c.ruleFits(r, k) {
			a.held, a.next = time.Time{}, time.Time{} // asked for just now
		}
	}
	s.ruleEvent(ctx, r, false)
	return &v1.SetRuleResponse{Rule: r.proto()}, nil
}

var actionNames = map[v1.RuleAction]l10n.Text{
	v1.RuleAction_RULE_ACTION_AUTO:  {EN: "Automatic", DE: "Automatisch"},
	v1.RuleAction_RULE_ACTION_SHOW:  {EN: "Show only", DE: "Nur anzeigen"},
	v1.RuleAction_RULE_ACTION_NEVER: {EN: "Never", DE: "Nie"},
}

// ruleEvent notes a rule that another program has set or deleted (c.mu held).
// Whoever does it in the web UI sees it there.
func (s controlService) ruleEvent(ctx context.Context, r storedRule, deleted bool) {
	if s.auth != nil {
		return
	}
	name, by, action := r.Name, s.by(ctx), actionNames[r.Action]
	if name == "" {
		name = fmt.Sprintf("%04x:%04x", r.VendorID, r.ProductID)
	}
	text := l10n.Text{EN: fmt.Sprintf("%s: rule “%s”", name, action.EN), DE: fmt.Sprintf("%s: Regel „%s“", name, action.DE)}
	if r.BusID != "" {
		text.EN += " at " + r.BusID
		text.DE += " an " + r.BusID
	}
	if deleted {
		text.EN += " deleted"
		text.DE += " gelöscht"
	}
	s.c.event(false, l10n.Text{EN: text.EN + by.EN, DE: text.DE + by.DE})
}

func (c *core) ruleFits(r storedRule, k devKey) bool {
	d := c.deviceOf(k)
	return d != nil && d.GetVendorId() == r.VendorID && d.GetProductId() == r.ProductID && (r.BusID == "" || r.BusID == k.bus)
}

func (s controlService) DeleteRule(ctx context.Context, req *v1.DeleteRuleRequest) (*v1.DeleteRuleResponse, error) {
	s.c.mu.Lock()
	defer s.c.mu.Unlock()
	var gone storedRule
	err := s.c.update(func(st *storedState) error {
		i := slices.IndexFunc(st.Rules, func(r storedRule) bool { return r.ID == req.GetRuleId() })
		if i < 0 {
			return notFound("This rule", "Diese Regel")
		}
		gone = st.Rules[i]
		st.Rules = slices.Delete(st.Rules, i, i+1)
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.ruleEvent(ctx, gone, true)
	return &v1.DeleteRuleResponse{}, nil
}

func (s controlService) ConnectUsb(ctx context.Context, req *v1.ConnectUsbRequest) (*v1.ConnectUsbResponse, error) {
	c, k := s.c, devKey{req.GetAgentId(), req.GetBusId()}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, err := c.agentSession(k.agent); err != nil {
		return nil, err
	}
	d := c.deviceOf(k)
	switch {
	case d == nil:
		return nil, notFound("This device", "Dieses Gerät")
	case d.GetProtectedReason() != "":
		return nil, connect.NewError(connect.CodeFailedPrecondition, l10n.T("The device belongs to the Pi: ", "Das Gerät gehört dem Pi: ")+d.GetProtectedReason())
	case c.st.action(k.agent, d) == v1.RuleAction_RULE_ACTION_NEVER:
		return nil, connect.NewError(connect.CodeFailedPrecondition, l10n.T("This device is set to “Never”.", "Für dieses Gerät gilt „Nie“."))
	case c.linkOf(k) != nil:
		return &v1.ConnectUsbResponse{}, nil
	case d.GetState() == v1.UsbState_USB_STATE_IN_USE && d.GetLinkId() == "":
		return nil, connect.NewError(connect.CodeFailedPrecondition, l10n.T("The device is already passed on by another program.", "Das Gerät wird schon von einem anderen Programm weitergereicht."))
	}
	a := c.attemptFor(k, d.GetDevId())
	if !a.running {
		a.held, a.problem = time.Time{}, ""
		if by := s.by(ctx); by != (l10n.Text{}) {
			name := c.deviceName(k.agent, d)
			c.event(false, l10n.Text{EN: name + " is to be connected" + by.EN, DE: name + " soll verbunden werden" + by.DE})
		}
		c.connect(c.ctx, k, d)
	}
	return &v1.ConnectUsbResponse{}, nil
}

func (s controlService) DisconnectUsb(ctx context.Context, req *v1.DisconnectUsbRequest) (*v1.DisconnectUsbResponse, error) {
	c, k := s.c, devKey{req.GetAgentId(), req.GetBusId()}
	if err := c.guardLink(ctx, req.GetForce()); err != nil {
		return nil, err
	}
	c.mu.Lock()
	l := c.linkOf(k)
	if l == nil {
		c.mu.Unlock()
		return nil, connect.NewError(connect.CodeFailedPrecondition, l10n.T("The device is not connected.", "Das Gerät ist nicht verbunden."))
	}
	if err := c.vhci.Detach(l.Port); err != nil {
		c.mu.Unlock()
		return nil, internal(err)
	}
	// Stay away until it is replugged or someone connects it again.
	c.attemptFor(k, l.DevID).held = time.Now()
	by := s.by(ctx)
	c.event(false, l10n.Text{EN: l.Name + " disconnected by hand" + by.EN, DE: l.Name + " von Hand gelöst" + by.DE})
	if session := c.agents[k.agent].session; session != nil {
		c.background(func() { c.giveBack(session, k) })
	}
	c.mu.Unlock()
	c.wake()
	return &v1.DisconnectUsbResponse{}, nil
}

// giveBack returns a device to the Pi once its end of the link is down.
func (c *core) giveBack(s *session, k devKey) {
	var err error
	for range 10 {
		time.Sleep(500 * time.Millisecond)
		err = s.command(c.ctx, &v1.SessionResponse{Command: &v1.SessionResponse_ReleaseUsb{ReleaseUsb: &v1.ReleaseUsb{BusId: k.bus}}})
		if err == nil || errors.Is(err, errGone) || c.ctx.Err() != nil {
			return
		}
	}
	c.log.Warn("device not given back", "agent", k.agent, "bus", k.bus, "err", err)
}

func (s controlService) SetPin(ctx context.Context, req *v1.SetPinRequest) (*v1.SetPinResponse, error) {
	in := req.GetPin()
	p := storedPin{
		ID: in.GetId(), AgentID: in.GetAgentId(), Name: strings.TrimSpace(in.GetName()),
		Offset:    in.GetConfig().GetOffset(),
		Output:    in.GetConfig().GetDirection() == v1.GpioDirection_GPIO_DIRECTION_OUTPUT,
		ActiveLow: in.GetConfig().GetActiveLow(), InitialActive: in.GetConfig().GetInitialActive(),
		LockPrinting: in.GetLockWhilePrinting(),
	}
	if p.Name == "" || len(p.Name) > 80 {
		return nil, invalid("The switch needs a name.", "Der Schalter braucht einen Namen.")
	}
	if in.GetConfig().GetDirection() == v1.GpioDirection_GPIO_DIRECTION_UNSPECIFIED {
		return nil, invalid("Input or output?", "Ein- oder Ausgang?")
	}
	c := s.c
	if p.ID != "" {
		// A changed line may switch, so an existing lock covers this too.
		if err := s.guardPin(ctx, p.ID, req.GetForce()); err != nil {
			return nil, err
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	err := c.update(func(st *storedState) error {
		if st.agent(p.AgentID) == nil {
			return notFound("This agent", "Diesen Agenten")
		}
		for _, o := range st.Pins {
			if o.ID != p.ID && o.AgentID == p.AgentID && o.Offset == p.Offset {
				return invalid("GPIO %d already belongs to “%s”.", "GPIO %d gehört schon zu „%s“.", p.Offset, o.Name)
			}
		}
		if p.ID == "" {
			p.ID = slug(p.Name, func(id string) bool { return st.pin(id) != nil })
			st.Pins = append(st.Pins, p)
			return nil
		}
		old := st.pin(p.ID)
		if old == nil {
			return notFound("This switch", "Diesen Schalter")
		}
		if old.AgentID != p.AgentID {
			return invalid("A switch cannot move to another agent.", "Ein Schalter kann den Agenten nicht wechseln.")
		}
		*old = p
		return nil
	})
	if err != nil {
		return nil, err
	}
	if a := c.agents[p.AgentID]; a.session != nil {
		c.pushPins(c.ctx, a.session)
	}
	return &v1.SetPinResponse{Pin: c.pinProto(p)}, nil
}

func (s controlService) DeletePin(ctx context.Context, req *v1.DeletePinRequest) (*v1.DeletePinResponse, error) {
	if err := s.guardPin(ctx, req.GetPinId(), req.GetForce()); err != nil {
		return nil, err
	}
	c := s.c
	c.mu.Lock()
	defer c.mu.Unlock()
	var p storedPin
	err := c.update(func(st *storedState) error {
		found := st.pin(req.GetPinId())
		if found == nil {
			return notFound("This switch", "Diesen Schalter")
		}
		p = *found
		st.Pins = slices.DeleteFunc(st.Pins, func(o storedPin) bool { return o.ID == p.ID })
		return nil
	})
	if err != nil {
		return nil, err
	}
	c.event(false, l10n.F("%s removed", "%s entfernt", p.Name))
	if a := c.agents[p.AgentID]; a.session != nil {
		c.pushPins(c.ctx, a.session)
	}
	return &v1.DeletePinResponse{}, nil
}

func (s controlService) guardPin(ctx context.Context, id string, force bool) error {
	s.c.mu.Lock()
	p := s.c.st.pin(id)
	locked := p != nil && p.LockPrinting
	s.c.mu.Unlock()
	if p == nil {
		return notFound("This switch", "Diesen Schalter")
	}
	if !locked {
		return nil
	}
	return s.c.guardPin(ctx, force)
}

func (s controlService) SwitchPin(ctx context.Context, req *v1.SwitchPinRequest) (*v1.SwitchPinResponse, error) {
	p, err := s.c.switchPin(ctx, req.GetPinId(), req.GetActive(), req.GetForce(), s.by(ctx))
	if err != nil {
		return nil, err
	}
	return &v1.SwitchPinResponse{Pin: p}, nil
}

// switchPin sets an output. by names who asked, for the event; "" is the web
// UI.
func (c *core) switchPin(ctx context.Context, id string, active, force bool, by l10n.Text) (*v1.Pin, error) {
	want := v1.PinState_PIN_STATE_OFF
	if active {
		want = v1.PinState_PIN_STATE_ON
	}
	c.mu.Lock()
	p := c.st.pin(id)
	if p == nil {
		c.mu.Unlock()
		return nil, notFound("This switch", "Diesen Schalter")
	}
	pin := *p
	before := c.pinProto(pin)
	session, err := c.agentSession(pin.AgentID)
	c.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if !pin.Output {
		return nil, invalid("%s is an input.", "%s ist ein Eingang.", pin.Name)
	}
	if before.GetState() == want {
		return before, nil // nothing to do, so nothing to refuse
	}
	if pin.LockPrinting {
		if err := c.guardPin(ctx, force); err != nil {
			return nil, err
		}
	}
	err = session.command(ctx, &v1.SessionResponse{Command: &v1.SessionResponse_SwitchGpio{SwitchGpio: &v1.SwitchGpio{Offset: pin.Offset, Active: active}}})
	if err != nil {
		return nil, connect.NewError(connect.CodeUnavailable, err.Error())
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	// The agent's next report says the same; do not wait for it.
	if a := c.agents[pin.AgentID]; a != nil && int(pin.Offset) < len(a.lines) {
		a.lines = slices.Clone(a.lines)
		l := cloneLine(a.lines[pin.Offset])
		l.Active = active
		a.lines[pin.Offset] = l
	}
	text := l10n.F("%s switched off", "%s ausgeschaltet", pin.Name)
	if active {
		text = l10n.F("%s switched on", "%s eingeschaltet", pin.Name)
	}
	c.event(false, l10n.Text{EN: text.EN + by.EN, DE: text.DE + by.DE})
	return c.pinProto(pin), nil
}
