//go:build linux

// Package server runs on the VM. It knows the rules, keeps USB devices
// connected, guards a running print and serves the web UI.
package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "code.jeanavril.com/jean/steckwerk/gen/steckwerk/v1"
	"code.jeanavril.com/jean/steckwerk/internal/datalink"
	"code.jeanavril.com/jean/steckwerk/internal/identity"
	"code.jeanavril.com/jean/steckwerk/internal/l10n"
	"code.jeanavril.com/jean/steckwerk/internal/printer"
	"code.jeanavril.com/jean/steckwerk/internal/version"
	"code.jeanavril.com/jean/steckwerk/internal/vhci"
)

const (
	maxEvents    = 200
	commandLimit = 30 * time.Second
	backoffFirst = 2 * time.Second
	backoffMax   = time.Minute
)

// controller is what the core needs from package vhci.
type controller interface {
	Ports() ([]vhci.Port, error)
	Attach(fd uintptr, devID, speed uint32) (int, error)
	Detach(port int) error
	Nodes(localBus string) []string
}

// devKey names a port of an agent.
type devKey struct{ agent, bus string }

// link is a USB device plugged into our virtual controller. It is also kept in
// the runtime directory, because the kernel keeps it going without us.
type link struct {
	Port    int       `json:"port"`
	LinkID  string    `json:"link_id"`
	AgentID string    `json:"agent_id"`
	BusID   string    `json:"bus_id"`
	DevID   uint32    `json:"dev_id"`
	Name    string    `json:"name"`
	Since   time.Time `json:"since"`
}

func (l *link) key() devKey { return devKey{l.AgentID, l.BusID} }

// attempt is the memory about a device that is not connected.
type attempt struct {
	devID   uint32
	running bool
	held    time.Time // since when taken off by hand: leave it until it is replugged
	fails   int
	next    time.Time
	problem string
	dead    time.Time // since when the agent holds only its half of a link
	lost    time.Time // when a working link went away, for the event text
}

// pending is a data link that was ordered and has not arrived yet.
type pending struct {
	key    devKey
	ticket []byte
	device *v1.UsbDevice
	name   string
	done   chan error
}

type agentState struct {
	session *session // nil while offline
	since   time.Time
	address string
	hello   *v1.Hello
	devices []*v1.UsbDevice
	lines   []*v1.GpioLine
	// usbKnown is false until the first list of a session has arrived.
	usbKnown bool
}

type core struct {
	ctx      context.Context // ends with the server
	log      *slog.Logger
	vhci     controller
	printer  *printer.Monitor
	octo     *printer.OctoPrint
	webURL   string // for whoever asks through the socket
	stateDir string
	runDir   string
	dataPort uint32
	// graceDead is how long an agent may report a link of ours as in use while
	// our end is gone before we call it dead. Normally it notices by itself.
	graceDead time.Duration

	mu       sync.Mutex
	st       storedState
	agents   map[string]*agentState
	links    map[int]*link // by port
	attempts map[devKey]*attempt
	pending  map[string]*pending // by link ID
	events   []logEntry          // newest first
	nodes    map[int][]string    // by port
	prState  printer.State
	ocState  printer.State
	ocErr    string // why it is unknown, as last logged
	vhciErr  string
	watchers map[chan struct{}]struct{}

	kick    chan struct{}
	wg      sync.WaitGroup
	stopped bool // no new background work
}

func newCore(log *slog.Logger, ctl controller, mon *printer.Monitor, octo *printer.OctoPrint, stateDir, runDir string, dataPort uint32) (*core, error) {
	c := &core{
		log: log, vhci: ctl, printer: mon, octo: octo, stateDir: stateDir, runDir: runDir, dataPort: dataPort,
		agents: map[string]*agentState{}, links: map[int]*link{}, attempts: map[devKey]*attempt{},
		pending: map[string]*pending{}, nodes: map[int][]string{}, watchers: map[chan struct{}]struct{}{},
		kick: make(chan struct{}, 1), prState: printer.Unknown, graceDead: 5 * time.Second,
	}
	if octo.Configured() {
		c.ocState = printer.Unknown
	}
	if err := identity.ReadJSON(filepath.Join(stateDir, "state.json"), &c.st); err != nil {
		return nil, err
	}
	if c.st.Language != "" {
		if err := l10n.Set(c.st.Language); err != nil {
			log.Error("language in state.json", "err", err)
		}
	}
	var ls []*link
	if err := identity.ReadJSON(filepath.Join(runDir, "links.json"), &ls); err != nil {
		log.Error("list of links unreadable, starting empty", "err", err)
	}
	for _, l := range ls {
		c.links[l.Port] = l
	}
	now := time.Now()
	for _, a := range c.st.Agents {
		c.agents[a.ID] = &agentState{since: now}
	}
	return c, nil
}

// --- state and watchers (c.mu held) ------------------------------------------

func (c *core) save() error {
	return identity.WriteJSON(filepath.Join(c.stateDir, "state.json"), c.st)
}

func (c *core) saveLinks() {
	ls := make([]*link, 0, len(c.links))
	for _, l := range c.links {
		ls = append(ls, l)
	}
	if err := identity.WriteJSON(filepath.Join(c.runDir, "links.json"), ls); err != nil {
		c.log.Error("saving links", "err", err)
	}
}

func (c *core) changed() {
	for w := range c.watchers {
		select {
		case w <- struct{}{}:
		default:
		}
	}
}

// logEntry is an event as kept: in both languages, so that it can be shown in
// the one chosen later.
type logEntry struct {
	time    time.Time
	text    l10n.Text
	problem bool
}

func (c *core) event(problem bool, text l10n.Text) {
	c.events = append([]logEntry{{time.Now(), text, problem}}, c.events[:min(len(c.events), maxEvents-1)]...)
	c.log.Info("event", "text", text.EN, "problem", problem)
	c.changed()
}

// background runs f, which must end with c.ctx (c.mu held).
func (c *core) background(f func()) {
	if !c.stopped {
		c.wg.Go(f)
	}
}

func (c *core) wake() {
	select {
	case c.kick <- struct{}{}:
	default:
	}
}

func (c *core) linkOf(k devKey) *link {
	for _, l := range c.links {
		if l.key() == k {
			return l
		}
	}
	return nil
}

func (c *core) deviceOf(k devKey) *v1.UsbDevice {
	a := c.agents[k.agent]
	if a == nil {
		return nil
	}
	for _, d := range a.devices {
		if d.GetBusId() == k.bus {
			return d
		}
	}
	return nil
}

func (c *core) attemptFor(k devKey, devID uint32) *attempt {
	a := c.attempts[k]
	if a == nil {
		a = &attempt{devID: devID}
		c.attempts[k] = a
	} else if a.devID != devID && !a.running {
		// Replugged: a fresh start, but remember since when it was away.
		*a = attempt{devID: devID, lost: a.lost}
	}
	return a
}

var chips = map[uint32]string{
	0x1a867523: "CH340", 0x1a867522: "CH340", 0x1a8655d4: "CH9102", 0x10c4ea60: "CP210x", 0x04036001: "FT232", 0x04036015: "FT231X",
}

// deviceName is what people read: the rule's name or a sensible default.
func (c *core) deviceName(agentID string, d *v1.UsbDevice) string {
	if r := c.st.rule(agentID, d); r != nil && r.Name != "" {
		return r.Name
	}
	if n := chips[d.GetVendorId()<<16|d.GetProductId()]; n != "" {
		return n
	}
	if p := strings.TrimSpace(d.GetProduct()); p != "" {
		return p
	}
	return fmt.Sprintf(l10n.T("USB device %04x:%04x", "USB-Gerät %04x:%04x"), d.GetVendorId(), d.GetProductId())
}

func (c *core) agentName(id string) string {
	if a := c.st.agent(id); a != nil {
		return a.Name
	}
	return id
}

// --- the loop that keeps devices connected -----------------------------------

func (c *core) run(ctx context.Context) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		c.reconcile(ctx)
		select {
		case <-ctx.Done():
			c.mu.Lock()
			c.stopped = true
			c.mu.Unlock()
			c.wg.Wait()
			return
		case <-tick.C:
		case <-c.kick:
		}
	}
}

// reconcile compares what the kernel and the agents say with what the rules
// want. It only ever connects; the one thing it clears away is our record of
// links the kernel has ended.
func (c *core) reconcile(ctx context.Context) {
	c.mu.Lock()
	defer c.mu.Unlock()
	// Read under the lock: arrived may plug something in at any moment.
	ports, err := c.vhci.Ports()
	if err != nil {
		if c.vhciErr != err.Error() {
			c.vhciErr = err.Error()
			c.event(true, l10n.F("USB does not work: %v", "USB geht nicht: %v", err))
		}
		return
	}
	c.vhciErr = ""
	used := map[int]vhci.Port{}
	for _, p := range ports {
		if p.Used {
			used[p.Number] = p
		}
	}
	c.dropEnded(used)
	c.adopt(used)
	c.refreshNodes(used)

	for id, a := range c.agents {
		if a.session == nil || !a.usbKnown {
			continue
		}
		for _, d := range a.devices {
			if c.due(devKey{id, d.GetBusId()}, d, used) {
				c.connect(ctx, devKey{id, d.GetBusId()}, d)
			}
		}
	}
}

func (c *core) dropEnded(used map[int]vhci.Port) {
	for n, l := range c.links {
		if p, ok := used[n]; ok && (p.DevID == l.DevID || !p.Assigned) {
			continue
		}
		delete(c.links, n)
		a := c.attemptFor(l.key(), l.DevID)
		c.saveLinks()
		if a.held.IsZero() {
			a.lost = time.Now()
			c.event(true, l10n.F("%s lost its link", "%s hat die Verbindung verloren", l.Name))
		}
	}
}

// adopt takes over links that an agent made for us but that we have no record
// of, e.g. because the runtime directory was cleared.
func (c *core) adopt(used map[int]vhci.Port) {
	for n, p := range used {
		if c.links[n] != nil || !p.Assigned {
			continue
		}
		var match []*link
		for id, a := range c.agents {
			for _, d := range a.devices {
				k := devKey{id, d.GetBusId()}
				if d.GetState() == v1.UsbState_USB_STATE_IN_USE && d.GetLinkId() != "" && d.GetDevId() == p.DevID && c.linkOf(k) == nil {
					match = append(match, &link{
						Port: n, LinkID: d.GetLinkId(), AgentID: id, BusID: d.GetBusId(), DevID: p.DevID,
						Name: c.deviceName(id, d), Since: time.Now(),
					})
				}
			}
		}
		if len(match) == 1 && !c.isPending(match[0].LinkID) {
			c.links[n] = match[0]
			c.saveLinks()
			c.event(false, l10n.F("%s: took over the running link", "%s: laufende Verbindung übernommen", match[0].Name))
		}
	}
}

func (c *core) isPending(linkID string) bool { _, ok := c.pending[linkID]; return ok }

func (c *core) refreshNodes(used map[int]vhci.Port) {
	for n := range c.nodes {
		if c.links[n] == nil {
			delete(c.nodes, n)
			c.changed()
		}
	}
	for n := range c.links {
		if nodes := c.vhci.Nodes(used[n].LocalBus); !slices.Equal(nodes, c.nodes[n]) {
			c.nodes[n] = nodes
			c.changed()
		}
	}
}

// due says whether a device should be connected now.
func (c *core) due(k devKey, d *v1.UsbDevice, used map[int]vhci.Port) bool {
	if c.st.action(k.agent, d) != v1.RuleAction_RULE_ACTION_AUTO || c.linkOf(k) != nil {
		return false
	}
	a := c.attemptFor(k, d.GetDevId())
	if a.running || !a.held.IsZero() || time.Now().Before(a.next) {
		return false
	}
	if d.GetState() != v1.UsbState_USB_STATE_IN_USE {
		a.dead = time.Time{}
		return true
	}
	if d.GetLinkId() == "" {
		return false // someone else's connection
	}
	// Our link, but our end is gone. Make sure that no port carries it.
	for n, p := range used {
		if (p.DevID == d.GetDevId() || !p.Assigned) && c.links[n] == nil {
			return false
		}
	}
	if a.dead.IsZero() {
		a.dead = time.Now()
	}
	return time.Since(a.dead) >= c.graceDead
}

// connect orders a data link in the background.
func (c *core) connect(ctx context.Context, k devKey, d *v1.UsbDevice) {
	a := c.attemptFor(k, d.GetDevId())
	a.running = true
	s := c.agents[k.agent].session
	name := c.deviceName(k.agent, d)
	p := &pending{key: k, ticket: datalink.NewTicket(), device: d, name: name, done: make(chan error, 1)}
	id := datalink.NewLinkID()
	c.pending[id] = p
	c.changed()
	c.background(func() {
		err := s.command(ctx, &v1.SessionResponse{Command: &v1.SessionResponse_ExportUsb{ExportUsb: &v1.ExportUsb{
			BusId: k.bus, LinkId: id, Ticket: p.ticket, DataPort: c.dataPort,
		}}})
		if err == nil {
			select {
			case err = <-p.done:
			case <-ctx.Done():
				err = ctx.Err()
			case <-time.After(commandLimit):
				err = errors.New(l10n.T("the data link did not arrive", "die Datenleitung ist nicht angekommen"))
			}
		} else {
			// The reason may lie on our side, e.g. no free port.
			select {
			case own := <-p.done:
				if own != nil {
					err = own
				}
			default:
			}
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		delete(c.pending, id)
		a.running = false
		if ctx.Err() != nil {
			return // the server stops, this is no failure
		}
		if err == nil {
			text := l10n.F("%s connected", "%s verbunden", name)
			if !a.lost.IsZero() {
				d := time.Since(a.lost)
				text.EN += fmt.Sprintf(", was away for %s", shortDuration(d, false))
				text.DE += fmt.Sprintf(", war %s weg", shortDuration(d, true))
			}
			*a = attempt{devID: a.devID}
			c.event(false, text)
			return
		}
		wait := min(backoffFirst<<min(a.fails, 5), backoffMax)
		a.fails++
		a.next = time.Now().Add(wait)
		if a.problem != err.Error() {
			a.problem = err.Error()
			c.event(true, l10n.F("%s cannot be connected: %v", "%s lässt sich nicht verbinden: %v", name, err))
		}
		c.changed()
	})
}

func shortDuration(d time.Duration, german bool) string {
	switch {
	case d < 100*time.Second:
		return fmt.Sprintf("%d s", int(d.Seconds()+0.5))
	case d < 100*time.Minute:
		return fmt.Sprintf("%d min", int(d.Minutes()+0.5))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h", int(d.Hours()+0.5))
	}
	if german {
		return fmt.Sprintf("%d Tage", int(d.Hours()/24+0.5))
	}
	return fmt.Sprintf("%d days", int(d.Hours()/24+0.5))
}

// takeTicket hands out the ticket of an ordered link, once.
func (c *core) takeTicket(linkID string) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.pending[linkID]
	if p == nil || p.ticket == nil {
		return nil, false
	}
	t := p.ticket
	p.ticket = nil
	return t, true
}

// arrived plugs a device into the virtual controller once its data link is up.
func (c *core) arrived(linkID string, conn *net.TCPConn) {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.pending[linkID]
	if p == nil {
		return
	}
	var port int
	err := datalink.WithFD(conn, func(fd uintptr) (err error) {
		port, err = c.vhci.Attach(fd, p.device.GetDevId(), p.device.GetSpeed())
		return err
	})
	if err == nil {
		c.links[port] = &link{
			Port: port, LinkID: linkID, AgentID: p.key.agent, BusID: p.key.bus,
			DevID: p.device.GetDevId(), Name: p.name, Since: time.Now(),
		}
		c.saveLinks()
	}
	p.done <- err
}

// --- the guard ---------------------------------------------------------------

// guardPin refuses to switch a locked pin while a print runs. It asks Moonraker
// now, the last known state may be old. OctoPrint is not asked: pins belong to
// Moonraker's printer, and a long print elsewhere must not keep it switched on.
func (c *core) guardPin(ctx context.Context, force bool) error {
	return refuse(force, c.checkPrinter(ctx), printer.None)
}

// guardLink refuses to cut a USB link while any printer prints.
func (c *core) guardLink(ctx context.Context, force bool) error {
	octo := make(chan printer.State, 1)
	go func() { octo <- c.checkOctoPrint(ctx) }()
	moon := c.checkPrinter(ctx)
	return refuse(force, moon, <-octo)
}

func refuse(force bool, moonraker, octoprint printer.State) error {
	switch {
	case moonraker == printer.Busy || octoprint == printer.Busy:
		return connect.NewError(connect.CodeFailedPrecondition, l10n.T("A print is running. This is locked until it ends.", "Es wird gerade gedruckt. Bis zum Ende ist das gesperrt."))
	case force:
		return nil
	case moonraker == printer.Unknown:
		return connect.NewError(connect.CodeAborted, l10n.T("Moonraker does not answer, so a print might be running.", "Moonraker antwortet nicht. Es könnte also gerade gedruckt werden."))
	case octoprint == printer.Unknown:
		return connect.NewError(connect.CodeAborted, l10n.T("OctoPrint does not say whether it is printing, so a print might be running.", "OctoPrint sagt nicht, ob es druckt. Es könnte also gerade gedruckt werden."))
	}
	return nil
}

func (c *core) checkPrinter(ctx context.Context) printer.State {
	s := c.printer.Check(ctx)
	c.mu.Lock()
	defer c.mu.Unlock()
	if s != c.prState {
		c.prState = s
		c.changed()
	}
	return s
}

func (c *core) checkOctoPrint(ctx context.Context) printer.State {
	s, err := c.octo.Check(ctx)
	if ctx.Err() != nil {
		return s // given up, this says nothing about OctoPrint
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if s != c.ocState {
		c.ocState = s
		c.changed()
	}
	why := ""
	if err != nil {
		why = err.Error()
	}
	if why != c.ocErr {
		c.ocErr = why
		if why != "" {
			c.log.Warn("OctoPrint does not tell its state", "err", why)
		}
	}
	return s
}

func (c *core) watchOctoPrint(ctx context.Context) {
	for c.octo.Configured() {
		c.checkOctoPrint(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
	}
}

func (c *core) watchPrinter(ctx context.Context) {
	told := map[string]v1.PinState{}
	for {
		c.checkPrinter(ctx)
		c.tellMoonraker(ctx, told)
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
	}
}

// tellMoonraker lets Moonraker know when a pin differs from what it was told
// last, whoever switched it. A pin nobody holds at the moment is no news: the
// agent is restarting or its Pi is off, and soon we know more.
func (c *core) tellMoonraker(ctx context.Context, told map[string]v1.PinState) {
	news := map[string]v1.PinState{}
	c.mu.Lock()
	for _, p := range c.st.Pins {
		if s := c.pinProto(p).GetState(); s != v1.PinState_PIN_STATE_UNSPECIFIED && s != told[p.ID] {
			news[p.ID] = s
		}
	}
	c.mu.Unlock()
	if len(news) > 0 && c.printer.Refresh(ctx) == nil {
		maps.Copy(told, news)
	}
}

// --- snapshot for the web UI -------------------------------------------------

func (c *core) snapshot() *v1.WatchResponse {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := &v1.WatchResponse{
		Printer: v1.PrinterState(c.prState), Octoprint: v1.PrinterState(c.ocState),
		Version: version.Version, Language: l10n.Get(), WebUrl: c.webURL,
	}
	for _, e := range c.events {
		out.Events = append(out.Events, &v1.Event{Time: timestamppb.New(e.time), Text: e.text.String(), Problem: e.problem})
	}
	for _, r := range c.st.Rules {
		out.Rules = append(out.Rules, r.proto())
	}
	for _, p := range c.st.Pins {
		out.Pins = append(out.Pins, c.pinProto(p))
	}
	for _, sa := range c.st.Agents {
		a := c.agents[sa.ID]
		pa := &v1.Agent{
			Id: sa.ID, Name: sa.Name, Online: a.session != nil, Since: timestamppb.New(a.since),
			Address: a.address, Hello: a.hello, AutoNew: sa.AutoNew, Lines: a.lines,
		}
		for _, d := range a.devices {
			pa.Devices = append(pa.Devices, c.deviceProto(sa.ID, d))
		}
		out.Agents = append(out.Agents, pa)
	}
	return out
}

func (c *core) deviceProto(agentID string, d *v1.UsbDevice) *v1.Device {
	k := devKey{agentID, d.GetBusId()}
	out := &v1.Device{Usb: d, Name: c.deviceName(agentID, d), Action: c.st.action(agentID, d), Link: v1.LinkState_LINK_STATE_NONE}
	if r := c.st.rule(agentID, d); r != nil {
		out.RuleId = r.ID
	}
	if l := c.linkOf(k); l != nil {
		out.Link = v1.LinkState_LINK_STATE_CONNECTED
		out.Since = timestamppb.New(l.Since)
		out.Nodes = c.nodes[l.Port]
		return out
	}
	if a := c.attempts[k]; a != nil && a.devID == d.GetDevId() {
		out.Problem = a.problem
		if !a.held.IsZero() {
			out.Released = timestamppb.New(a.held)
		}
		if a.running {
			out.Link = v1.LinkState_LINK_STATE_CONNECTING
			return out
		}
	}
	if d.GetState() == v1.UsbState_USB_STATE_IN_USE && d.GetLinkId() == "" {
		out.Link = v1.LinkState_LINK_STATE_FOREIGN
	}
	return out
}

func (c *core) pinProto(p storedPin) *v1.Pin {
	out := &v1.Pin{Id: p.ID, AgentId: p.AgentID, Name: p.Name, Config: p.config(), LockWhilePrinting: p.LockPrinting}
	a := c.agents[p.AgentID]
	if a == nil || a.session == nil {
		out.Problem = l10n.T("Agent not connected", "Agent nicht verbunden")
		return out
	}
	if int(p.Offset) >= len(a.lines) {
		out.Problem = l10n.T("this GPIO does not exist", "diesen GPIO gibt es nicht")
		return out
	}
	l := a.lines[p.Offset]
	out.Problem = l.GetProblem()
	if l.GetHeld() {
		out.State = v1.PinState_PIN_STATE_OFF
		if l.GetActive() {
			out.State = v1.PinState_PIN_STATE_ON
		}
	}
	return out
}
