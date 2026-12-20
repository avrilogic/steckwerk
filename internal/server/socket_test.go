//go:build linux

package server

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"

	v1 "code.jeanavril.com/jean/steckwerk/gen/steckwerk/v1"
	"code.jeanavril.com/jean/steckwerk/gen/steckwerk/v1/steckwerkv1connect"
)

// asProgram calls as the program of that name.
type asProgram struct {
	name string
	next http.RoundTripper
}

func (a asProgram) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	if a.name != "" {
		r.Header.Set(viaHeader, a.name)
	}
	return a.next.RoundTrip(r)
}

// socket serves the control socket of r and returns clients for it.
func (r *rig) socket() (path string, client func(name string) steckwerkv1connect.ControlServiceClient) {
	r.t.Helper()
	path = filepath.Join(r.runDir, "control.sock")
	l, err := listenControl(path)
	if err != nil {
		r.t.Fatal(err)
	}
	s := &http.Server{Handler: r.c.socketHandler(), ReadHeaderTimeout: time.Second}
	go func() { _ = s.Serve(l) }()
	r.t.Cleanup(func() { s.Close() })
	dial := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", path)
	}}
	r.t.Cleanup(dial.CloseIdleConnections)
	return path, func(name string) steckwerkv1connect.ControlServiceClient {
		return steckwerkv1connect.NewControlServiceClient(connect.NewClient(connecthttp.NewTransport(&http.Client{Transport: asProgram{name, dial}}, "http://steckwerk")))
	}
}

func TestSocketOperatesDevices(t *testing.T) {
	r := newRig(t)
	a := r.join("3dp1")
	a.lines = []*v1.GpioLine{{Offset: 0}}
	a.connect(dev("1-1.3", 65540))
	r.eventually("device seen", linkIs("1-1.3", none))
	r.c.webURL = "http://vm:7242"
	_, client := r.socket()
	c := client("edgegate")

	stream, err := c.Watch(t.Context(), &v1.WatchRequest{})
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	first, err := stream.Receive()
	if err != nil || first.GetWebUrl() != "http://vm:7242" || len(first.GetAgents()) != 1 {
		t.Fatalf("watch: %v, %v", first, err)
	}

	events := func(want string) {
		t.Helper()
		r.eventually("event "+want, func(s *v1.WatchResponse) bool {
			for _, e := range s.GetEvents() {
				if e.GetText() == want {
					return true
				}
			}
			return false
		})
	}
	agent, bus := a.id.AgentID, "1-1.3"
	if _, err := c.ConnectUsb(t.Context(), &v1.ConnectUsbRequest{AgentId: agent, BusId: bus}); err != nil {
		t.Fatal(err)
	}
	r.eventually("connected", linkIs(bus, connected))
	events("CH340 is to be connected, via edgegate")
	r.moonraker.state.Store("printing")
	if _, err := c.DisconnectUsb(t.Context(), &v1.DisconnectUsbRequest{AgentId: agent, BusId: bus, Force: true}); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Errorf("the print lock does not hold here: %v", err)
	}
	r.moonraker.state.Store("standby")
	if _, err := c.DisconnectUsb(t.Context(), &v1.DisconnectUsbRequest{AgentId: agent, BusId: bus}); err != nil {
		t.Fatal(err)
	}
	events("CH340 disconnected by hand, via edgegate")

	res, err := c.SetRule(t.Context(), &v1.SetRuleRequest{Rule: &v1.Rule{AgentId: agent, VendorId: 0x1a86, ProductId: 0x7523, BusId: bus, Action: auto, Name: "Printer"}})
	if err != nil {
		t.Fatal(err)
	}
	events("Printer: rule “Automatic” at 1-1.3, via edgegate")
	if _, err := c.DeleteRule(t.Context(), &v1.DeleteRuleRequest{RuleId: res.GetRule().GetId()}); err != nil {
		t.Fatal(err)
	}
	events("Printer: rule “Automatic” at 1-1.3 deleted, via edgegate")

	pin, err := r.control.SetPin(t.Context(), &v1.SetPinRequest{Pin: &v1.Pin{AgentId: agent, Name: "Light", Config: &v1.GpioConfig{Direction: v1.GpioDirection_GPIO_DIRECTION_OUTPUT}}})
	if err != nil {
		t.Fatal(err)
	}
	r.eventually("pin held", func(s *v1.WatchResponse) bool { return s.GetPins()[0].GetState() == v1.PinState_PIN_STATE_OFF })
	if _, err := c.SwitchPin(t.Context(), &v1.SwitchPinRequest{PinId: pin.GetPin().GetId(), Active: true}); err != nil {
		t.Fatal(err)
	}
	events("Light switched on, via edgegate")

	// The stream followed all of it.
	for {
		s, err := stream.Receive()
		if err != nil {
			t.Fatalf("the stream ended: %v", err)
		}
		if strings.HasPrefix(s.GetEvents()[0].GetText(), "Light switched on") {
			break
		}
	}
}

func TestSocketRefusesTheRest(t *testing.T) {
	r := newRig(t)
	a := r.join("3dp1")
	path, client := r.socket()
	c, ctx := client("edgegate"), t.Context()
	for name, call := range map[string]func() error{
		"Login":          func() error { _, err := c.Login(ctx, &v1.LoginRequest{Password: "x"}); return err },
		"Logout":         func() error { _, err := c.Logout(ctx, &v1.LogoutRequest{}); return err },
		"CreateJoinCode": func() error { _, err := c.CreateJoinCode(ctx, &v1.CreateJoinCodeRequest{}); return err },
		"RemoveAgent":    func() error { _, err := c.RemoveAgent(ctx, &v1.RemoveAgentRequest{AgentId: a.id.AgentID}); return err },
		"SetAutoNew": func() error {
			_, err := c.SetAutoNew(ctx, &v1.SetAutoNewRequest{AgentId: a.id.AgentID, AutoNew: true})
			return err
		},
		"SetPin":      func() error { _, err := c.SetPin(ctx, &v1.SetPinRequest{}); return err },
		"DeletePin":   func() error { _, err := c.DeletePin(ctx, &v1.DeletePinRequest{}); return err },
		"SetLanguage": func() error { _, err := c.SetLanguage(ctx, &v1.SetLanguageRequest{Language: "de"}); return err },
	} {
		if err := call(); connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, name := range []string{"", "two words", strings.Repeat("a", 33), "ünicode"} {
		if _, err := client(name).DeleteRule(ctx, &v1.DeleteRuleRequest{RuleId: "x"}); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("caller %q: %v", name, err)
		}
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("%v, %v", fi, err)
	}
}

func TestSocketReplacesOneLeftBehind(t *testing.T) {
	path := filepath.Join(t.TempDir(), "control.sock")
	old, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	old.(*net.UnixListener).SetUnlinkOnClose(false) // as after a kill
	old.Close()
	l, err := listenControl(path)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		if c, err := l.Accept(); err == nil {
			_, _ = io.WriteString(c, "new")
			c.Close()
		}
	}()
	c, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := io.ReadAll(c); string(b) != "new" {
		t.Errorf("got %q", b)
	}
	l.Close()
	if err := os.WriteFile(path, []byte("precious"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := listenControl(path); err == nil {
		t.Error("replaced a file")
	}
}

func TestWebURL(t *testing.T) {
	for addr, want := range map[string]string{
		":7242": "http://vm:7242", "0.0.0.0:80": "http://vm:80", "[::]:7242": "http://vm:7242",
		"10.0.0.5:7242": "http://10.0.0.5:7242", "[fd00::5]:7242": "http://[fd00::5]:7242",
		"127.0.0.1:7242": "", "localhost:7242": "", "[::1]:7242": "", "nonsense": "",
	} {
		if got := (Config{WebAddr: addr, PublicHost: "vm"}).webURL(); got != want {
			t.Errorf("%s: got %q, want %q", addr, got, want)
		}
	}
}
