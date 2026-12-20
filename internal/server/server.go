//go:build linux

package server

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strconv"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"google.golang.org/protobuf/proto"

	v1 "code.jeanavril.com/jean/steckwerk/gen/steckwerk/v1"
	"code.jeanavril.com/jean/steckwerk/gen/steckwerk/v1/steckwerkv1connect"
	"code.jeanavril.com/jean/steckwerk/internal/datalink"
	"code.jeanavril.com/jean/steckwerk/internal/identity"
	"code.jeanavril.com/jean/steckwerk/internal/l10n"
	"code.jeanavril.com/jean/steckwerk/internal/printer"
	"code.jeanavril.com/jean/steckwerk/internal/vhci"
	"code.jeanavril.com/jean/steckwerk/internal/webui"
)

// Config is everything the server needs to run.
type Config struct {
	StateDir      string // survives reboots: agents, rules, pins, password, key
	RuntimeDir    string // gone after a reboot, like the links it describes
	PublicHost    string // how agents and browsers reach this machine
	AgentAddr     string // control channel, TLS
	DataAddr      string // USB/IP links
	WebAddr       string // web UI
	LocalAddr     string // for Moonraker, must be a loopback address
	ControlSocket string // for programs of root on this machine, "" for none
	Moonraker     string // URL, "" for none
	OctoPrint     string // URL, "" for none
	OctoPrintKey  string // file with its API key
}

func cloneLine(l *v1.GpioLine) *v1.GpioLine { return proto.Clone(l).(*v1.GpioLine) }

// JoinCode makes a join code for a new agent.
func JoinCode(cfg Config) (string, time.Time, error) {
	if err := os.MkdirAll(cfg.StateDir, 0o700); err != nil {
		return "", time.Time{}, err
	}
	_, fingerprint, err := identity.LoadOrCreateCert(cfg.StateDir)
	if err != nil {
		return "", time.Time{}, err
	}
	_, port, err := net.SplitHostPort(cfg.AgentAddr)
	if err != nil {
		return "", time.Time{}, err
	}
	return createJoinCode(cfg.StateDir, net.JoinHostPort(cfg.PublicHost, port), fingerprint)
}

// webURL is where a browser finds the web UI, "" if only this machine reaches
// it.
func (cfg Config) webURL() string {
	host, port, err := net.SplitHostPort(cfg.WebAddr)
	if err != nil {
		return ""
	}
	ip := net.ParseIP(host)
	switch {
	case host == "localhost" || ip.IsLoopback():
		return ""
	case host == "" || ip.IsUnspecified():
		host = cfg.PublicHost
	}
	return "http://" + net.JoinHostPort(host, port)
}

// Run serves until ctx ends. USB links stay up when it does.
func Run(ctx context.Context, log *slog.Logger, cfg Config) error {
	for _, d := range []string{cfg.StateDir, cfg.RuntimeDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return err
		}
	}
	host, _, err := net.SplitHostPort(cfg.LocalAddr)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		return fmt.Errorf(l10n.T("the address for Moonraker (%s) must stay on this machine, e.g. 127.0.0.1:7243", "die Adresse für Moonraker (%s) muss auf dieser Maschine bleiben, z. B. 127.0.0.1:7243"), cfg.LocalAddr)
	}
	cert, _, err := identity.LoadOrCreateCert(cfg.StateDir)
	if err != nil {
		return err
	}
	data, err := net.Listen("tcp", cfg.DataAddr)
	if err != nil {
		return err
	}
	defer data.Close()
	_, portText, err := net.SplitHostPort(data.Addr().String())
	if err != nil {
		return err
	}
	dataPort, err := strconv.ParseUint(portText, 10, 16)
	if err != nil {
		return err
	}
	c, err := newCore(log, vhci.Controller{Root: "/"}, printer.New(cfg.Moonraker), printer.NewOctoPrint(cfg.OctoPrint, cfg.OctoPrintKey), cfg.StateDir, cfg.RuntimeDir, uint32(dataPort))
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	c.ctx, c.webURL = ctx, cfg.webURL()

	agents, web := c.agentHandler(), c.webHandler(&auth{dir: cfg.StateDir, now: time.Now}, func() (string, time.Time, error) { return JoinCode(cfg) })
	servers := []*http.Server{
		{Addr: cfg.AgentAddr, Handler: agents, TLSConfig: &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS13}},
		{Addr: cfg.WebAddr, Handler: web},
		{Addr: cfg.LocalAddr, Handler: c.localHandler()},
	}
	for _, s := range servers {
		s.ReadHeaderTimeout = 20 * time.Second
		s.ErrorLog = slog.NewLogLogger(log.Handler(), slog.LevelDebug)
		l, err := net.Listen("tcp", s.Addr)
		if err != nil {
			return err
		}
		go func() {
			if s.TLSConfig != nil {
				cancel(s.ServeTLS(l, "", ""))
			} else {
				cancel(s.Serve(l))
			}
		}()
		defer s.Close()
	}
	if cfg.ControlSocket == "" {
		log.Info("no control socket")
	} else if l, err := listenControl(cfg.ControlSocket); err != nil {
		// Nothing the devices need, so go on without it.
		log.Error("no control socket", "err", err)
	} else {
		s := &http.Server{Handler: c.socketHandler(), ReadHeaderTimeout: 20 * time.Second, ErrorLog: slog.NewLogLogger(log.Handler(), slog.LevelDebug)}
		go func() { cancel(s.Serve(l)) }()
		defer s.Close()
	}
	go c.serveData(ctx, data)
	go c.watchPrinter(ctx)
	go c.watchOctoPrint(ctx)
	log.Info("ready", "agents", cfg.AgentAddr, "data", cfg.DataAddr, "web", cfg.WebAddr, "moonraker", cfg.LocalAddr, "socket", cfg.ControlSocket)
	c.run(ctx)
	if err := context.Cause(ctx); !errors.Is(err, context.Canceled) {
		return err
	}
	return nil
}

func (c *core) agentHandler() http.Handler {
	s := connect.NewServer()
	steckwerkv1connect.RegisterAgentServiceHandler(s, agentService{c})
	mux := http.NewServeMux()
	connecthttp.Mount(mux, s, connecthttp.WithReadMaxBytes(1<<20))
	return mux
}

func (c *core) webHandler(a *auth, joinCode func() (string, time.Time, error)) http.Handler {
	s := connect.NewServer(a.interceptor)
	steckwerkv1connect.RegisterControlServiceHandler(s, controlService{c: c, auth: a, joinCode: joinCode})
	mux := http.NewServeMux()
	connecthttp.Mount(mux, s, connecthttp.WithReadMaxBytes(1<<20))
	mux.Handle("/", languageCookie(webui.Handler()))
	return http.NewCrossOriginProtection().Handler(mux)
}

// serveData takes the agents' data links.
func (c *core) serveData(ctx context.Context, l net.Listener) {
	slots := make(chan struct{}, 16) // handshakes at the same time
	for {
		conn, err := l.Accept()
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			c.log.Error("accepting a data link", "err", err)
			time.Sleep(time.Second)
			continue
		}
		select {
		case slots <- struct{}{}:
		default:
			conn.Close()
			continue
		}
		go func() {
			defer func() { <-slots }()
			tcp := conn.(*net.TCPConn)
			defer tcp.Close() // the kernel has its own reference by then
			id, err := datalink.Accept(tcp, c.takeTicket)
			if err != nil {
				c.log.Warn("data link refused", "from", conn.RemoteAddr(), "err", err)
				return
			}
			c.arrived(id, tcp)
		}()
	}
}

// languageCookie lets the login page know the language before anybody signs in.
func languageCookie(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "steckwerk_lang", Value: l10n.Get(), Path: "/", SameSite: http.SameSiteStrictMode})
		next.ServeHTTP(w, r)
	})
}

// localHandler is what Moonraker's [power] section talks to. It has no login
// and is therefore bound to the loopback address.
func (c *core) localHandler() http.Handler {
	type answer struct {
		State string `json:"state"`
		Error string `json:"error,omitempty"`
	}
	reply := func(w http.ResponseWriter, p *v1.Pin, err error) {
		out, code := answer{State: "unknown"}, http.StatusOK
		switch p.GetState() {
		case v1.PinState_PIN_STATE_ON:
			out.State = "on"
		case v1.PinState_PIN_STATE_OFF:
			out.State = "off"
		}
		if err != nil {
			out.Error = err.Error()
			switch connect.CodeOf(err) {
			case connect.CodeNotFound:
				code = http.StatusNotFound
			case connect.CodeFailedPrecondition, connect.CodeAborted:
				code = http.StatusConflict
			default:
				code = http.StatusServiceUnavailable
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(out)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /pins/{id}", func(w http.ResponseWriter, r *http.Request) {
		c.mu.Lock()
		defer c.mu.Unlock()
		p := c.st.pin(r.PathValue("id"))
		if p == nil {
			reply(w, nil, notFound("This switch", "Diesen Schalter"))
			return
		}
		reply(w, c.pinProto(*p), nil)
	})
	for word, active := range map[string]bool{"on": true, "off": false} {
		mux.HandleFunc("POST /pins/{id}/"+word, func(w http.ResponseWriter, r *http.Request) {
			p, err := c.switchPin(r.Context(), r.PathValue("id"), active, false, l10n.Text{EN: ", via Moonraker", DE: ", über Moonraker"})
			reply(w, p, err)
		})
	}
	return mux
}
