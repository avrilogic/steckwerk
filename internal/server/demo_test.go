//go:build linux

package server

import (
	"net/http"
	"os"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	v1 "code.jeanavril.com/jean/steckwerk/gen/steckwerk/v1"
)

// TestDemo serves the web UI with a made-up Raspberry Pi behind it, for work
// on the UI. The password is demo-demo. It only runs when asked to:
//
//	STECKWERK_DEMO=:7242 go test -run TestDemo -timeout 0 ./internal/server
//
// With STECKWERK_DEMO_SOCKET=<path> it also serves the control socket there.
func TestDemo(t *testing.T) {
	addr := os.Getenv("STECKWERK_DEMO")
	if addr == "" {
		t.Skip("STECKWERK_DEMO is not set")
	}
	r := &rig{t: t, vhci: newVHCI(), moonraker: newMoonraker(t), octoprint: newOctoPrint(t), stateDir: t.TempDir(), runDir: t.TempDir()}
	r.start()
	r.c.webURL = Config{WebAddr: addr, PublicHost: "localhost"}.webURL()
	if err := SetPassword(r.stateDir, "demo-demo"); err != nil {
		t.Fatal(err)
	}
	a := r.join("3dp1")
	for i := range 54 {
		a.lines = append(a.lines, &v1.GpioLine{Offset: uint32(i)})
	}
	a.lines[23].UsedBy = "sysfs"
	a.connect(
		&v1.UsbDevice{BusId: "1-1", VendorId: 0x0424, ProductId: 0x9512, DevId: 65538, ProtectedReason: "USB hub", State: v1.UsbState_USB_STATE_LOCAL},
		&v1.UsbDevice{BusId: "1-1.1", VendorId: 0x0424, ProductId: 0xec00, DevId: 65539, ProtectedReason: "network of the Pi", State: v1.UsbState_USB_STATE_LOCAL},
		&v1.UsbDevice{BusId: "1-1.2", VendorId: 0x1902, ProductId: 0x8301, DevId: 65541, Product: "HD camera", Video: true, State: v1.UsbState_USB_STATE_LOCAL},
		dev("1-1.3", 65540),
		&v1.UsbDevice{BusId: "1-1.4", VendorId: 0x10c4, ProductId: 0xea60, DevId: 65542, Speed: 2, State: v1.UsbState_USB_STATE_LOCAL},
	)
	if _, err := r.control.SetRule(t.Context(), &v1.SetRuleRequest{Rule: &v1.Rule{AgentId: a.id.AgentID, VendorId: 0x1a86, ProductId: 0x7523, BusId: "1-1.3", Action: auto, Name: "Printer"}}); err != nil {
		t.Fatal(err)
	}
	// Ping like the real agent, or the server ends the session after 30 s.
	go func() {
		for range time.Tick(10 * time.Second) {
			a.mu.Lock()
			a.send(&v1.SessionRequest{Event: &v1.SessionRequest_Ping{Ping: &v1.Ping{}}})
			a.mu.Unlock()
		}
	}()
	for _, p := range []*v1.Pin{
		{Name: "Printer power", LockWhilePrinting: true, Config: &v1.GpioConfig{Offset: 23, Direction: v1.GpioDirection_GPIO_DIRECTION_OUTPUT, ActiveLow: true}},
		{Name: "Light", Config: &v1.GpioConfig{Offset: 24, Direction: v1.GpioDirection_GPIO_DIRECTION_OUTPUT}},
	} {
		p.AgentId = a.id.AgentID
		res, err := r.control.SetPin(t.Context(), &v1.SetPinRequest{Pin: p})
		if err != nil {
			t.Fatal(err)
		}
		if p.LockWhilePrinting { // the printer is on, it may print
			if _, err := r.control.SwitchPin(t.Context(), &v1.SwitchPinRequest{PinId: res.GetPin().GetId(), Active: true}); err != nil {
				t.Fatal(err)
			}
		}
	}
	go r.c.watchPrinter(t.Context())
	go r.c.watchOctoPrint(t.Context())
	if path := os.Getenv("STECKWERK_DEMO_SOCKET"); path != "" {
		l, err := listenControl(path)
		if err != nil {
			t.Fatal(err)
		}
		go func() { t.Error(http.Serve(l, r.c.socketHandler())) }()
	}
	// GET /demo/printing, /demo/standby, /demo/down set the state of Moonraker's
	// printer; /demo/octoprint/printing, …/ready, …/down that of OctoPrint's.
	mux := http.NewServeMux()
	mux.HandleFunc("/demo/{state}", func(_ http.ResponseWriter, q *http.Request) { r.moonraker.state.Store(q.PathValue("state")) })
	mux.HandleFunc("/demo/octoprint/{state}", func(_ http.ResponseWriter, q *http.Request) { r.octoprint.state.Store(q.PathValue("state")) })
	// GET /demo/replug/1-1.3 unplugs that device and plugs it in again.
	mux.HandleFunc("/demo/replug/{bus}", func(_ http.ResponseWriter, q *http.Request) {
		a.update(func() {
			for i, d := range a.devices {
				if d.GetBusId() == q.PathValue("bus") {
					a.devices[i] = proto.Clone(d).(*v1.UsbDevice)
					a.devices[i].DevId += 100
				}
			}
		})
	})
	mux.Handle("/", r.c.webHandler(&auth{dir: r.stateDir, now: time.Now}, func() (string, time.Time, error) {
		return createJoinCode(r.stateDir, r.agentsURL, r.finger)
	}))
	t.Fatal(http.ListenAndServe(addr, mux))
}
