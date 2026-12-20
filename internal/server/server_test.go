//go:build linux

package server

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"golang.org/x/sys/unix"

	v1 "code.jeanavril.com/jean/steckwerk/gen/steckwerk/v1"
	"code.jeanavril.com/jean/steckwerk/gen/steckwerk/v1/steckwerkv1connect"
	"code.jeanavril.com/jean/steckwerk/internal/datalink"
	"code.jeanavril.com/jean/steckwerk/internal/identity"
	"code.jeanavril.com/jean/steckwerk/internal/l10n"
	"code.jeanavril.com/jean/steckwerk/internal/printer"
	"code.jeanavril.com/jean/steckwerk/internal/vhci"
)

// fakeVHCI is a virtual controller with 4 ports. Like the kernel, it keeps its
// own copy of the socket.
type fakeVHCI struct {
	mu       sync.Mutex
	ports    [4]vhci.Port
	fds      [4]int
	detached atomic.Int32
}

func newVHCI() *fakeVHCI {
	f := &fakeVHCI{}
	for i := range f.ports {
		f.ports[i].Number = i
	}
	return f
}

func (f *fakeVHCI) Ports() ([]vhci.Port, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]vhci.Port{}, f.ports[:]...), nil
}

func (f *fakeVHCI) Attach(fd uintptr, devID, _ uint32) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.ports {
		if !f.ports[i].Used {
			dup, err := unix.Dup(int(fd))
			if err != nil {
				return 0, err
			}
			f.fds[i] = dup
			f.ports[i] = vhci.Port{Number: i, Used: true, Assigned: true, DevID: devID, LocalBus: "2-" + strconv.Itoa(i+1)}
			return i, nil
		}
	}
	return 0, errors.New("no free port")
}

// cut is what happens when the connection breaks.
func (f *fakeVHCI) cut(port int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ports[port].Used && f.fds[port] != 0 {
		unix.Close(f.fds[port])
	}
	f.fds[port] = 0
	f.ports[port] = vhci.Port{Number: port}
}

func (f *fakeVHCI) Detach(port int) error {
	f.detached.Add(1)
	f.cut(port)
	return nil
}

func (f *fakeVHCI) Nodes(local string) []string { return []string{"/dev/tty" + local} }

// moonraker is a printer whose state the test sets.
type moonraker struct {
	*httptest.Server
	state atomic.Value // print_stats.state, or "down"
	ask   atomic.Value // func() string: the state of its power device
	shown atomic.Value // what it last got from there
}

func newMoonraker(t *testing.T) *moonraker {
	m := &moonraker{}
	m.state.Store("standby")
	m.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case m.state.Load() == "down":
			http.Error(w, "down", http.StatusBadGateway)
		case r.URL.Path == "/server/info":
			io.WriteString(w, `{"result":{"klippy_connected":true}}`)
		case r.URL.Path == "/machine/device_power/devices":
			io.WriteString(w, `{"result":{"devices":[{"device":"lamp","type":"mqtt"},{"device":"printer 1","type":"http"}]}}`)
		case r.URL.Path == "/machine/device_power/device":
			if r.URL.Query().Get("device") != "printer 1" {
				t.Errorf("asked for %s", r.URL)
			}
			m.shown.Store(m.ask.Load().(func() string)())
			io.WriteString(w, `{"result":{}}`)
		default:
			io.WriteString(w, `{"result":{"status":{"webhooks":{"state":"ready"},"print_stats":{"state":"`+m.state.Load().(string)+`"}}}}`)
		}
	}))
	t.Cleanup(m.Close)
	return m
}

// octoprint is a printer whose state the test sets: one of the flags, "ready",
// or "down".
type octoprint struct {
	*httptest.Server
	state atomic.Value
}

func newOctoPrint(t *testing.T) *octoprint {
	o := &octoprint{}
	o.state.Store("ready")
	o.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		state := o.state.Load().(string)
		if state == "down" || r.URL.Path != "/api/printer" {
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"state": map[string]any{"flags": map[string]bool{"printing": state == "printing", state: true}}})
	}))
	t.Cleanup(o.Close)
	return o
}

// rig is a server with everything around it faked except the network.
type rig struct {
	t         *testing.T
	c         *core
	vhci      *fakeVHCI
	moonraker *moonraker
	octoprint *octoprint // nil: none configured
	agentsURL string
	finger    string
	stateDir  string
	runDir    string
	stop      func()
	control   controlService
	local     *httptest.Server
}

func newRig(t *testing.T) *rig {
	r := &rig{t: t, vhci: newVHCI(), moonraker: newMoonraker(t), stateDir: t.TempDir(), runDir: t.TempDir()}
	r.start()
	return r
}

func (r *rig) start() {
	r.t.Helper()
	cert, finger, err := identity.LoadOrCreateCert(r.stateDir)
	if err != nil {
		r.t.Fatal(err)
	}
	data, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		r.t.Fatal(err)
	}
	octo := ""
	if r.octoprint != nil {
		octo = r.octoprint.URL
	}
	c, err := newCore(slog.New(slog.NewTextHandler(r.t.Output(), nil)), r.vhci, printer.New(r.moonraker.URL), printer.NewOctoPrint(octo, ""), r.stateDir, r.runDir, uint32(data.Addr().(*net.TCPAddr).Port))
	if err != nil {
		r.t.Fatal(err)
	}
	c.graceDead = 300 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	c.ctx = ctx
	agents := httptest.NewUnstartedServer(c.agentHandler())
	agents.EnableHTTP2 = true
	agents.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	agents.StartTLS()
	local := httptest.NewServer(c.localHandler())
	go c.serveData(ctx, data)
	done := make(chan struct{})
	go func() { c.run(ctx); close(done) }()

	r.c, r.finger, r.agentsURL, r.local = c, finger, strings.TrimPrefix(agents.URL, "https://"), local
	r.control = controlService{c: c, auth: &auth{dir: r.stateDir, now: time.Now}}
	r.stop = sync.OnceFunc(func() {
		cancel()
		agents.CloseClientConnections()
		agents.Close()
		local.Close()
		data.Close()
		<-done
	})
	r.t.Cleanup(r.stop)
}

func (r *rig) eventually(what string, ok func(s *v1.WatchResponse) bool) *v1.WatchResponse {
	r.t.Helper()
	for deadline := time.Now().Add(8 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		s := r.c.snapshot()
		if ok(s) {
			return s
		}
		if time.Now().After(deadline) {
			r.t.Fatalf("never happened: %s\n%v", what, s)
		}
	}
}

// fakeAgent speaks the real protocol and fakes the Pi behind it.
type fakeAgent struct {
	language string // last told by the server (mu)
	r        *rig
	id       identity.Agent
	cancel   context.CancelFunc
	stream   steckwerkv1connect.AgentServiceSessionClientStream
	exports  atomic.Int32
	refuse   atomic.Bool

	mu      sync.Mutex
	devices []*v1.UsbDevice
	conns   map[string]net.Conn
	lines   []*v1.GpioLine
}

func (r *rig) join(name string) *fakeAgent {
	r.t.Helper()
	code, _, err := createJoinCode(r.stateDir, r.agentsURL, r.finger)
	if err != nil {
		r.t.Fatal(err)
	}
	jc, err := identity.ParseJoinCode(code)
	if err != nil {
		r.t.Fatal(err)
	}
	res, err := r.client().Join(r.t.Context(), &v1.JoinRequest{Code: jc.Secret, Hostname: name})
	if err != nil {
		r.t.Fatal(err)
	}
	return &fakeAgent{r: r, id: identity.Agent{AgentID: res.GetAgentId(), Token: res.GetToken()}, conns: map[string]net.Conn{}}
}

func (r *rig) client() steckwerkv1connect.AgentServiceClient {
	return steckwerkv1connect.NewAgentServiceClient(connect.NewClient(connecthttp.NewTransport(identity.PinnedClient(r.finger), "https://"+r.agentsURL)))
}

func (a *fakeAgent) connect(devices ...*v1.UsbDevice) *fakeAgent {
	a.r.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	a.cancel = cancel
	a.r.t.Cleanup(cancel)
	ctx, info := connect.NewClientContext(ctx)
	info.RequestHeader().Set("Authorization", "Bearer "+a.id.Token)
	stream, err := a.r.client().Session(ctx)
	if err != nil {
		a.r.t.Fatal(err)
	}
	a.stream = stream
	a.mu.Lock()
	defer a.mu.Unlock()
	a.send(&v1.SessionRequest{Event: &v1.SessionRequest_Hello{Hello: &v1.Hello{Hostname: "pi"}}})
	if devices != nil {
		a.devices = devices
	}
	a.report()
	go a.serve(ctx, stream)
	return a
}

func (a *fakeAgent) send(m *v1.SessionRequest) {
	if err := a.stream.Send(m); err != nil {
		a.r.t.Logf("agent send: %v", err)
	}
}

// report sends copies, the fake keeps changing its own (a.mu held).
func (a *fakeAgent) report() {
	a.send(&v1.SessionRequest{Event: &v1.SessionRequest_UsbDevices{UsbDevices: &v1.UsbDevices{Devices: a.devices}}})
	a.send(&v1.SessionRequest{Event: &v1.SessionRequest_GpioLines{GpioLines: &v1.GpioLines{Lines: a.lines}}})
}

func (a *fakeAgent) update(change func()) {
	a.mu.Lock()
	defer a.mu.Unlock()
	change()
	a.report()
}

func (a *fakeAgent) serve(ctx context.Context, stream steckwerkv1connect.AgentServiceSessionClientStream) {
	defer context.AfterFunc(ctx, func() { stream.Close() })() // as the real one does
	for {
		m, err := stream.Receive()
		if err != nil {
			return
		}
		res := &v1.CommandResult{CommandId: m.GetCommandId()}
		if err := a.do(ctx, m); err != nil {
			res.Error = err.Error()
		}
		a.mu.Lock()
		a.report()
		a.send(&v1.SessionRequest{Event: &v1.SessionRequest_Result{Result: res}})
		a.mu.Unlock()
	}
}

func (a *fakeAgent) device(bus string) *v1.UsbDevice {
	for _, d := range a.devices {
		if d.GetBusId() == bus {
			return d
		}
	}
	return nil
}

func (a *fakeAgent) do(ctx context.Context, m *v1.SessionResponse) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	switch {
	case m.GetExportUsb() != nil:
		a.exports.Add(1)
		if a.refuse.Load() {
			return errors.New("geht nicht")
		}
		e := m.GetExportUsb()
		conn, err := datalink.Dial(ctx, net.JoinHostPort("127.0.0.1", strconv.Itoa(int(e.GetDataPort()))), e.GetLinkId(), e.GetTicket())
		if err != nil {
			return err
		}
		a.conns[e.GetBusId()] = conn
		d := a.device(e.GetBusId())
		d.State, d.LinkId = v1.UsbState_USB_STATE_IN_USE, e.GetLinkId()
	case m.GetReleaseUsb() != nil:
		d := a.device(m.GetReleaseUsb().GetBusId())
		d.State, d.LinkId = v1.UsbState_USB_STATE_LOCAL, ""
	case m.GetSetGpio() != nil:
		for _, l := range a.lines {
			l.Held, l.Config = false, nil
		}
		for _, c := range m.GetSetGpio().GetLines() {
			l := a.lines[c.GetOffset()]
			l.Held, l.Config = true, c
		}
	case m.GetSetLanguage() != nil:
		a.language = m.GetSetLanguage().GetLanguage()
	case m.GetSwitchGpio() != nil:
		a.lines[m.GetSwitchGpio().GetOffset()].Active = m.GetSwitchGpio().GetActive()
	}
	return nil
}

func dev(bus string, devID uint32) *v1.UsbDevice {
	return &v1.UsbDevice{BusId: bus, VendorId: 0x1a86, ProductId: 0x7523, DevId: devID, Speed: 2, State: v1.UsbState_USB_STATE_LOCAL}
}

func (r *rig) rule(agent, bus string, action v1.RuleAction) {
	r.t.Helper()
	_, err := r.control.SetRule(r.t.Context(), &v1.SetRuleRequest{Rule: &v1.Rule{AgentId: agent, VendorId: 0x1a86, ProductId: 0x7523, BusId: bus, Action: action, Name: "Drucker"}})
	if err != nil {
		r.t.Fatal(err)
	}
}

func linkIs(bus string, want v1.LinkState) func(*v1.WatchResponse) bool {
	return func(s *v1.WatchResponse) bool {
		for _, a := range s.GetAgents() {
			for _, d := range a.GetDevices() {
				if d.GetUsb().GetBusId() == bus {
					return d.GetLink() == want
				}
			}
		}
		return false
	}
}

const (
	connected = v1.LinkState_LINK_STATE_CONNECTED
	none      = v1.LinkState_LINK_STATE_NONE
	auto      = v1.RuleAction_RULE_ACTION_AUTO
)

func TestAutomaticDeviceComesBack(t *testing.T) {
	r := newRig(t)
	a := r.join("3dp1")
	a.connect(dev("1-1.3", 65540))
	r.rule(a.id.AgentID, "1-1.3", auto)
	s := r.eventually("connected", linkIs("1-1.3", connected))
	if n := s.GetAgents()[0].GetDevices()[0].GetNodes(); len(n) == 0 {
		s = r.eventually("device file shown", func(s *v1.WatchResponse) bool { return len(s.GetAgents()[0].GetDevices()[0].GetNodes()) == 1 })
	}
	if got := s.GetAgents()[0].GetDevices()[0].GetName(); got != "Drucker" {
		t.Errorf("name %q", got)
	}

	// Pulled out and plugged in again: the kernel ends the link, the device
	// comes back with a new number.
	a.update(func() { a.devices = nil })
	r.vhci.cut(0)
	a.update(func() { a.devices = []*v1.UsbDevice{dev("1-1.3", 65541)} })
	r.eventually("connected again", func(s *v1.WatchResponse) bool {
		return linkIs("1-1.3", connected)(s) && a.exports.Load() == 2
	})
}

func TestNetworkOutage(t *testing.T) {
	r := newRig(t)
	a := r.join("3dp1")
	a.connect(dev("1-1.3", 65540))
	r.rule(a.id.AgentID, "", auto)
	r.eventually("connected", linkIs("1-1.3", connected))

	// Long enough for both kernels to give up.
	a.cancel()
	r.vhci.cut(0)
	a.mu.Lock()
	d := a.device("1-1.3")
	d.State, d.LinkId = v1.UsbState_USB_STATE_READY, ""
	a.mu.Unlock()
	r.eventually("agent offline", func(s *v1.WatchResponse) bool { return !s.GetAgents()[0].GetOnline() })
	a.connect()
	r.eventually("connected again", linkIs("1-1.3", connected))
}

func TestHalfDeadLinkIsReplaced(t *testing.T) {
	r := newRig(t)
	a := r.join("3dp1")
	a.connect(dev("1-1.3", 65540))
	r.rule(a.id.AgentID, "", auto)
	r.eventually("connected", linkIs("1-1.3", connected))
	// Only our end is gone, the agent still reports the device as in use.
	r.vhci.cut(0)
	r.eventually("replaced", func(s *v1.WatchResponse) bool {
		return linkIs("1-1.3", connected)(s) && a.exports.Load() == 2
	})
}

func TestRestartsLeaveTheLinkAlone(t *testing.T) {
	r := newRig(t)
	a := r.join("3dp1")
	a.connect(dev("1-1.3", 65540))
	r.rule(a.id.AgentID, "", auto)
	r.eventually("connected", linkIs("1-1.3", connected))

	// The agent restarts.
	a.cancel()
	r.eventually("agent offline", func(s *v1.WatchResponse) bool { return !s.GetAgents()[0].GetOnline() })
	if l := r.c.snapshot().GetAgents()[0].GetDevices()[0].GetLink(); l != connected {
		t.Errorf("link is %v while the agent is away", l)
	}
	a.connect()
	r.eventually("agent back", func(s *v1.WatchResponse) bool { return s.GetAgents()[0].GetOnline() })

	// The server restarts, once with its notes and once without.
	for _, forget := range []bool{false, true} {
		r.stop()
		if forget {
			r.runDir = t.TempDir()
		}
		r.start()
		a.connect()
		r.eventually("link known after the restart", linkIs("1-1.3", connected))
	}
	time.Sleep(1500 * time.Millisecond) // a round of the loop
	if n := a.exports.Load(); n != 1 {
		t.Errorf("link was made %d times", n)
	}
	if n := r.vhci.detached.Load(); n != 0 {
		t.Errorf("link was cut %d times", n)
	}
}

func TestForeignLinksAreNeverTouched(t *testing.T) {
	r := newRig(t)
	a := r.join("3dp1")
	// The old scripts have the printer.
	r.vhci.ports[0] = vhci.Port{Used: true, Assigned: true, DevID: 65540, LocalBus: "2-1"}
	d := dev("1-1.3", 65540)
	d.State = v1.UsbState_USB_STATE_IN_USE
	a.connect(d)
	r.rule(a.id.AgentID, "", auto)
	r.eventually("shown as foreign", linkIs("1-1.3", v1.LinkState_LINK_STATE_FOREIGN))
	time.Sleep(1500 * time.Millisecond)
	if a.exports.Load() != 0 || r.vhci.detached.Load() != 0 {
		t.Error("touched a connection of someone else")
	}
	if _, err := r.control.ConnectUsb(t.Context(), &v1.ConnectUsbRequest{AgentId: a.id.AgentID, BusId: "1-1.3"}); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Errorf("by hand: %v", err)
	}
}

func TestWhatAutoNewCovers(t *testing.T) {
	r := newRig(t)
	a := r.join("3dp1")
	camera := &v1.UsbDevice{BusId: "1-1.2", VendorId: 0x1902, ProductId: 0x8301, DevId: 65541, Video: true, State: v1.UsbState_USB_STATE_LOCAL}
	hub := &v1.UsbDevice{BusId: "1-1", VendorId: 0x0424, ProductId: 0x9512, DevId: 65538, ProtectedReason: "USB-Hub", State: v1.UsbState_USB_STATE_LOCAL}
	a.connect(dev("1-1.3", 65540), camera, hub)
	if _, err := r.control.SetAutoNew(t.Context(), &v1.SetAutoNewRequest{AgentId: a.id.AgentID, AutoNew: true}); err != nil {
		t.Fatal(err)
	}
	r.eventually("serial adapter connected", linkIs("1-1.3", connected))
	time.Sleep(1200 * time.Millisecond)
	if n := a.exports.Load(); n != 1 {
		t.Errorf("%d devices connected, want only the serial adapter", n)
	}
	// By hand the camera works, the hub never does.
	if _, err := r.control.ConnectUsb(t.Context(), &v1.ConnectUsbRequest{AgentId: a.id.AgentID, BusId: "1-1.2"}); err != nil {
		t.Error(err)
	}
	r.eventually("camera connected", linkIs("1-1.2", connected))
	if _, err := r.control.ConnectUsb(t.Context(), &v1.ConnectUsbRequest{AgentId: a.id.AgentID, BusId: "1-1"}); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Errorf("hub: %v", err)
	}
}

func TestTheMostSpecificRuleWins(t *testing.T) {
	st := storedState{Agents: []storedAgent{{ID: "pi", AutoNew: true}}, Rules: []storedRule{
		{ID: "here", AgentID: "pi", VendorID: 0x1a86, ProductID: 0x7523, BusID: "1-1.3", Action: v1.RuleAction_RULE_ACTION_NEVER},
		{ID: "all", AgentID: "pi", VendorID: 0x1a86, ProductID: 0x7523, Action: v1.RuleAction_RULE_ACTION_SHOW},
	}}
	for bus, want := range map[string]v1.RuleAction{"1-1.3": v1.RuleAction_RULE_ACTION_NEVER, "1-1.4": v1.RuleAction_RULE_ACTION_SHOW} {
		if got := st.action("pi", dev(bus, 1)); got != want {
			t.Errorf("%s: %v", bus, got)
		}
	}
	if got := st.action("pi", &v1.UsbDevice{VendorId: 1, ProductId: 2}); got != auto {
		t.Errorf("device without a rule: %v", got)
	}
}

func TestDisconnectHoldsUntilReplugged(t *testing.T) {
	r := newRig(t)
	a := r.join("3dp1")
	a.connect(dev("1-1.3", 65540))
	r.rule(a.id.AgentID, "", auto)
	r.eventually("connected", linkIs("1-1.3", connected))
	if _, err := r.control.DisconnectUsb(t.Context(), &v1.DisconnectUsbRequest{AgentId: a.id.AgentID, BusId: "1-1.3"}); err != nil {
		t.Fatal(err)
	}
	r.eventually("given back to the Pi", func(s *v1.WatchResponse) bool {
		d := s.GetAgents()[0].GetDevices()[0]
		return d.GetLink() == none && d.GetUsb().GetState() == v1.UsbState_USB_STATE_LOCAL
	})
	time.Sleep(1200 * time.Millisecond)
	if n := a.exports.Load(); n != 1 {
		t.Fatalf("reconnected at once (%d)", n)
	}
	if at := r.c.snapshot().GetAgents()[0].GetDevices()[0].GetReleased(); at == nil || time.Since(at.AsTime()) > 10*time.Second {
		t.Errorf("released since %v", at)
	}
	a.update(func() { a.devices = []*v1.UsbDevice{dev("1-1.3", 65550)} })
	if at := r.eventually("connected after replugging", linkIs("1-1.3", connected)).GetAgents()[0].GetDevices()[0].GetReleased(); at != nil {
		t.Errorf("still released since %v", at)
	}
}

func TestNothingIsCutDuringAPrint(t *testing.T) {
	r := newRig(t)
	a := r.join("3dp1")
	a.lines = []*v1.GpioLine{{Offset: 0}, {Offset: 1}}
	a.connect(dev("1-1.3", 65540))
	r.rule(a.id.AgentID, "", auto)
	r.eventually("connected", linkIs("1-1.3", connected))
	res, err := r.control.SetPin(t.Context(), &v1.SetPinRequest{Pin: &v1.Pin{
		AgentId: a.id.AgentID, Name: "Drucker-Netzteil", LockWhilePrinting: true,
		Config: &v1.GpioConfig{Offset: 1, Direction: v1.GpioDirection_GPIO_DIRECTION_OUTPUT, ActiveLow: true},
	}})
	if err != nil {
		t.Fatal(err)
	}
	id := res.GetPin().GetId()
	if id != "drucker-netzteil" {
		t.Errorf("id %q", id)
	}
	r.eventually("pin held", func(s *v1.WatchResponse) bool { return s.GetPins()[0].GetState() == v1.PinState_PIN_STATE_OFF })
	off := func(force bool) error {
		_, err := r.control.SwitchPin(t.Context(), &v1.SwitchPinRequest{PinId: id, Force: force})
		return err
	}
	on := func() error {
		_, err := r.control.SwitchPin(t.Context(), &v1.SwitchPinRequest{PinId: id, Active: true})
		return err
	}
	if err := on(); err != nil {
		t.Fatal(err)
	}
	cut := func(force bool) error {
		_, err := r.control.DisconnectUsb(t.Context(), &v1.DisconnectUsbRequest{AgentId: a.id.AgentID, BusId: "1-1.3", Force: force})
		return err
	}
	edit := func(force bool) error {
		_, err := r.control.SetPin(t.Context(), &v1.SetPinRequest{Force: force, Pin: &v1.Pin{Id: id, AgentId: a.id.AgentID, Name: "x", Config: &v1.GpioConfig{Offset: 0, Direction: v1.GpioDirection_GPIO_DIRECTION_OUTPUT}}})
		return err
	}
	remove := func(force bool) error {
		_, err := r.control.DeletePin(t.Context(), &v1.DeletePinRequest{PinId: id, Force: force})
		return err
	}
	for _, state := range []string{"printing", "paused"} {
		r.moonraker.state.Store(state)
		for what, f := range map[string]func(bool) error{"off": off, "cut": cut, "edit": edit, "remove": remove} {
			for _, force := range []bool{false, true} {
				if err := f(force); connect.CodeOf(err) != connect.CodeFailedPrecondition {
					t.Errorf("%s while %s, force %v: %v", what, state, force, err)
				}
			}
		}
	}
	if err := on(); err != nil {
		t.Errorf("switching on what is on is no change: %v", err)
	}
	r.moonraker.state.Store("down")
	for what, f := range map[string]func(bool) error{"off": off, "cut": cut, "edit": edit, "remove": remove} {
		if err := f(false); connect.CodeOf(err) != connect.CodeAborted {
			t.Errorf("%s without Moonraker: %v", what, err)
		}
	}
	if r.vhci.detached.Load() != 0 {
		t.Fatal("the link was cut")
	}
	if err := off(true); err != nil {
		t.Errorf("force without Moonraker: %v", err)
	}
	r.moonraker.state.Store("complete")
	if err := cut(false); err != nil {
		t.Errorf("after the print: %v", err)
	}
}

// The other printer hangs on the same Pi: its print must not be cut, but must
// not keep the switch of Moonraker's printer on either.
func TestOctoPrintLocksDevicesOnly(t *testing.T) {
	r := &rig{t: t, vhci: newVHCI(), moonraker: newMoonraker(t), octoprint: newOctoPrint(t), stateDir: t.TempDir(), runDir: t.TempDir()}
	r.start()
	if s := r.c.snapshot().GetOctoprint(); s != v1.PrinterState_PRINTER_STATE_UNKNOWN {
		t.Errorf("before asking: %v", s)
	}
	a := r.join("klippercmd")
	a.lines = []*v1.GpioLine{{Offset: 0}}
	a.connect(dev("1-1.2", 65540))
	r.rule(a.id.AgentID, "", auto)
	r.eventually("connected", linkIs("1-1.2", connected))
	res, err := r.control.SetPin(t.Context(), &v1.SetPinRequest{Pin: &v1.Pin{
		AgentId: a.id.AgentID, Name: "drucker", LockWhilePrinting: true,
		Config: &v1.GpioConfig{Direction: v1.GpioDirection_GPIO_DIRECTION_OUTPUT},
	}})
	if err != nil {
		t.Fatal(err)
	}
	r.eventually("pin held", func(s *v1.WatchResponse) bool { return s.GetPins()[0].GetState() == v1.PinState_PIN_STATE_OFF })
	cut := func(force bool) error {
		_, err := r.control.DisconnectUsb(t.Context(), &v1.DisconnectUsbRequest{AgentId: a.id.AgentID, BusId: "1-1.2", Force: force})
		return err
	}
	toggle := func() {
		t.Helper()
		for _, active := range []bool{true, false} {
			if _, err := r.control.SwitchPin(t.Context(), &v1.SwitchPinRequest{PinId: res.GetPin().GetId(), Active: active}); err != nil {
				t.Errorf("switching: %v", err)
			}
		}
	}
	for _, state := range []string{"printing", "paused", "cancelling"} {
		r.octoprint.state.Store(state)
		for _, force := range []bool{false, true} {
			if err := cut(force); connect.CodeOf(err) != connect.CodeFailedPrecondition {
				t.Errorf("while %s, force %v: %v", state, force, err)
			}
		}
		toggle()
	}
	if s := r.c.snapshot(); s.GetOctoprint() != v1.PrinterState_PRINTER_STATE_BUSY || s.GetPrinter() != v1.PrinterState_PRINTER_STATE_FREE {
		t.Errorf("shown: OctoPrint %v, Moonraker %v", s.GetOctoprint(), s.GetPrinter())
	}
	r.octoprint.state.Store("down")
	if err := cut(false); connect.CodeOf(err) != connect.CodeAborted || !strings.Contains(err.Error(), "OctoPrint") {
		t.Errorf("without an answer: %v", err)
	}
	toggle()
	r.octoprint.state.Store("ready")
	r.moonraker.state.Store("printing")
	if err := cut(false); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Errorf("while the other one prints: %v", err)
	}
	r.moonraker.state.Store("standby")
	if r.vhci.detached.Load() != 0 {
		t.Fatal("the link was cut")
	}
	if err := cut(false); err != nil {
		t.Errorf("after the print: %v", err)
	}
}

func TestOctoPrintsReasonIsLoggedOnce(t *testing.T) {
	var out bytes.Buffer
	octo := newOctoPrint(t)
	octo.state.Store("down") // from the start
	c, err := newCore(slog.New(slog.NewTextHandler(&out, nil)), newVHCI(), printer.New(""), printer.NewOctoPrint(octo.URL, ""), t.TempDir(), t.TempDir(), 0)
	if err != nil {
		t.Fatal(err)
	}
	logged := func(want int) {
		t.Helper()
		c.checkOctoPrint(t.Context())
		if n := strings.Count(out.String(), "502 Bad Gateway"); n != want {
			t.Errorf("logged %d times, want %d:\n%s", n, want, out.String())
		}
	}
	logged(1)
	logged(1)
	octo.state.Store("ready")
	logged(1)
	octo.state.Store("down")
	logged(2)
}

func TestMoonrakerSwitch(t *testing.T) {
	r := newRig(t)
	a := r.join("3dp1")
	a.lines = []*v1.GpioLine{{Offset: 0}}
	a.connect()
	if _, err := r.control.SetPin(t.Context(), &v1.SetPinRequest{Pin: &v1.Pin{
		AgentId: a.id.AgentID, Name: "Drucker", LockWhilePrinting: true,
		Config: &v1.GpioConfig{Direction: v1.GpioDirection_GPIO_DIRECTION_OUTPUT},
	}}); err != nil {
		t.Fatal(err)
	}
	r.eventually("pin held", func(s *v1.WatchResponse) bool { return s.GetPins()[0].GetState() == v1.PinState_PIN_STATE_OFF })
	call := func(method, path string) (int, string) {
		req, _ := http.NewRequest(method, r.local.URL+path, nil)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	expect := func(method, path string, code int, part string) {
		t.Helper()
		if c, b := call(method, path); c != code || !strings.Contains(b, part) {
			t.Errorf("%s %s: %d %s", method, path, c, b)
		}
	}
	expect("GET", "/pins/drucker", 200, `"state":"off"`)
	expect("POST", "/pins/drucker/on", 200, `"state":"on"`)
	expect("GET", "/pins/drucker", 200, `"state":"on"`)
	r.moonraker.state.Store("printing")
	expect("POST", "/pins/drucker/off", 409, `print is running`)
	expect("GET", "/pins/drucker", 200, `"state":"on"`)
	expect("GET", "/pins/drucker/off", 405, "")
	expect("GET", "/pins/nix", 404, "")
}

func TestMoonrakerHearsOfSwitching(t *testing.T) {
	r := newRig(t)
	a := r.join("3dp1")
	a.lines = []*v1.GpioLine{{Offset: 0}}
	a.connect()
	if _, err := r.control.SetPin(t.Context(), &v1.SetPinRequest{Pin: &v1.Pin{
		AgentId: a.id.AgentID, Name: "Drucker", Config: &v1.GpioConfig{Direction: v1.GpioDirection_GPIO_DIRECTION_OUTPUT},
	}}); err != nil {
		t.Fatal(err)
	}
	state := func(want v1.PinState) func(*v1.WatchResponse) bool {
		return func(s *v1.WatchResponse) bool { return s.GetPins()[0].GetState() == want }
	}
	asked := 0
	r.moonraker.ask.Store(func() string {
		asked++
		return r.c.snapshot().GetPins()[0].GetState().String()
	})
	told := map[string]v1.PinState{}
	expect := func(what string, times int, shown v1.PinState) {
		t.Helper()
		r.c.tellMoonraker(t.Context(), told)
		r.c.tellMoonraker(t.Context(), told)
		if got := r.moonraker.shown.Load(); asked != times || got != shown.String() {
			t.Errorf("%s: asked %d times, shows %v", what, asked, got)
		}
	}
	r.eventually("off", state(v1.PinState_PIN_STATE_OFF))
	expect("at the start", 1, v1.PinState_PIN_STATE_OFF)

	if _, err := r.control.SwitchPin(t.Context(), &v1.SwitchPinRequest{PinId: "drucker", Active: true}); err != nil {
		t.Fatal(err)
	}
	expect("switched in the web UI", 2, v1.PinState_PIN_STATE_ON)

	a.update(func() { a.lines[0].Held = false })
	r.eventually("not held", state(v1.PinState_PIN_STATE_UNSPECIFIED))
	expect("Pi restarting", 2, v1.PinState_PIN_STATE_ON)

	r.moonraker.state.Store("down")
	a.update(func() { a.lines[0].Held, a.lines[0].Active = true, false })
	r.eventually("off after the restart", state(v1.PinState_PIN_STATE_OFF))
	expect("Moonraker away", 2, v1.PinState_PIN_STATE_ON)
	r.moonraker.state.Store("standby")
	expect("Moonraker back", 3, v1.PinState_PIN_STATE_OFF)
}

func TestLanguage(t *testing.T) {
	t.Cleanup(func() { _ = l10n.Set(l10n.EN) })
	r := newRig(t)
	a := r.join("3dp1")
	a.connect()
	newest := func(lang, text string) func(*v1.WatchResponse) bool {
		return func(s *v1.WatchResponse) bool {
			e := s.GetEvents()
			return s.GetLanguage() == lang && len(e) > 0 && e[0].GetText() == text
		}
	}
	r.eventually("English at first", newest("en", "3dp1 is connected"))
	if _, err := r.control.SetLanguage(t.Context(), &v1.SetLanguageRequest{Language: "fr"}); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("French: %v", err)
	}
	if _, err := r.control.SetLanguage(t.Context(), &v1.SetLanguageRequest{Language: "de"}); err != nil {
		t.Fatal(err)
	}
	r.eventually("earlier events in German too", newest("de", "3dp1 ist verbunden"))
	r.eventually("agent told", func(*v1.WatchResponse) bool {
		a.mu.Lock()
		defer a.mu.Unlock()
		return a.language == "de"
	})
	if _, err := r.control.SwitchPin(t.Context(), &v1.SwitchPinRequest{PinId: "nix"}); err == nil || !strings.Contains(err.Error(), "gibt es nicht mehr") {
		t.Errorf("error not in German: %v", err)
	}
	_ = l10n.Set(l10n.EN)
	r.stop()
	r.start()
	if l10n.Get() != l10n.DE {
		t.Error("the language did not survive a restart")
	}
}

func TestFailuresAreShownAndRetried(t *testing.T) {
	r := newRig(t)
	a := r.join("3dp1")
	a.refuse.Store(true)
	a.connect(dev("1-1.3", 65540))
	r.rule(a.id.AgentID, "", auto)
	r.eventually("reason shown", func(s *v1.WatchResponse) bool {
		d := s.GetAgents()[0].GetDevices()
		return len(d) == 1 && d[0].GetProblem() == "geht nicht"
	})
	a.refuse.Store(false)
	r.eventually("connected after all", linkIs("1-1.3", connected))
}

func TestJoinCodesWorkOnce(t *testing.T) {
	r := newRig(t)
	code, _, err := createJoinCode(r.stateDir, r.agentsURL, r.finger)
	if err != nil {
		t.Fatal(err)
	}
	jc, _ := identity.ParseJoinCode(code)
	if _, err := r.client().Join(t.Context(), &v1.JoinRequest{Code: jc.Secret, Hostname: "a"}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []string{jc.Secret, "", "../state.json"} {
		if _, err := r.client().Join(t.Context(), &v1.JoinRequest{Code: c, Hostname: "b"}); connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Errorf("%q: %v", c, err)
		}
	}
}

func TestJoiningAgainKeepsRules(t *testing.T) {
	r := newRig(t)
	a := r.join("3dp1")
	r.rule(a.id.AgentID, "", auto)
	b := r.join("3dp1")
	if a.id.AgentID != b.id.AgentID || len(r.c.snapshot().GetAgents()) != 1 {
		t.Fatalf("%q became %q", a.id.AgentID, b.id.AgentID)
	}
	b.connect(dev("1-1.3", 65540))
	r.eventually("rule still works", linkIs("1-1.3", connected))
}

func TestUnknownTokensAreRefused(t *testing.T) {
	r := newRig(t)
	ctx, info := connect.NewClientContext(t.Context())
	info.RequestHeader().Set("Authorization", "Bearer nope")
	s, err := r.client().Session(ctx)
	if err == nil {
		_ = s.Send(&v1.SessionRequest{Event: &v1.SessionRequest_Hello{Hello: &v1.Hello{}}})
		_, err = s.Receive()
	}
	if connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Errorf("%v", err)
	}
}

func TestWebLogin(t *testing.T) {
	r := newRig(t)
	a := &auth{dir: r.stateDir, now: time.Now}
	s := httptest.NewServer(r.c.webHandler(a, nil))
	defer s.Close()
	post := func(method, body, cookie string) *http.Response {
		req, _ := http.NewRequest("POST", s.URL+"/steckwerk.v1.ControlService/"+method, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Cookie", cookie)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { res.Body.Close() })
		return res
	}
	if c := post("Login", `{"password":""}`, "").StatusCode; c != 400 {
		t.Errorf("login without a password set: %d", c)
	}
	if err := SetPassword(r.stateDir, "kurz"); err == nil {
		t.Error("short password accepted")
	}
	if err := SetPassword(r.stateDir, "lang genug"); err != nil {
		t.Fatal(err)
	}
	if c := post("CreateJoinCode", `{}`, "").StatusCode; c != 401 {
		t.Errorf("without a cookie: %d", c)
	}
	if c := post("Login", `{"password":"falsch!!"}`, "").StatusCode; c != 403 {
		t.Errorf("wrong password: %d", c)
	}
	res := post("Login", `{"password":"lang genug"}`, "")
	if res.StatusCode != 200 || len(res.Cookies()) != 1 || !res.Cookies()[0].HttpOnly {
		t.Fatalf("login: %d %v", res.StatusCode, res.Cookies())
	}
	cookie := cookieName + "=" + res.Cookies()[0].Value
	if c := post("DeleteRule", `{"ruleId":"x"}`, cookie).StatusCode; c != 404 {
		t.Errorf("with the cookie: %d", c)
	}
	if c := post("DeleteRule", `{"ruleId":"x"}`, cookie+"x").StatusCode; c != 401 {
		t.Errorf("forged cookie: %d", c)
	}
	a.now = func() time.Time { return time.Now().Add(sessionLife + time.Hour) }
	if c := post("DeleteRule", `{"ruleId":"x"}`, cookie).StatusCode; c != 401 {
		t.Errorf("expired cookie: %d", c)
	}
	a.now = time.Now
	if err := SetPassword(r.stateDir, "ein anderes"); err != nil {
		t.Fatal(err)
	}
	if c := post("DeleteRule", `{"ruleId":"x"}`, cookie).StatusCode; c != 401 {
		t.Errorf("after a password change: %d", c)
	}
}

func TestSlug(t *testing.T) {
	taken := map[string]bool{"lüfter": false, "luefter": true}
	if got := slug("Lüfter", func(s string) bool { return taken[s] }); got != "luefter-2" {
		t.Error(got)
	}
	if got := slug("///", func(string) bool { return false }); got != "pin" {
		t.Error(got)
	}
}
