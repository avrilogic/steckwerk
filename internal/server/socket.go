//go:build linux

package server

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"os"
	"regexp"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"

	"code.jeanavril.com/jean/steckwerk/gen/steckwerk/v1/steckwerkv1connect"
	"code.jeanavril.com/jean/steckwerk/internal/l10n"
)

// The control socket is for programs of root on this machine, such as an agent
// that shows steckwerk in another interface. It serves ControlService without
// a password, and only the calls somebody operating the devices needs. Agents,
// switches, the language and the password stay with the web UI.

// viaHeader names the calling program. Events tell it.
const viaHeader = "Steckwerk-Via"

var viaName = regexp.MustCompile(`^[A-Za-z0-9-]{1,32}$`)

var socketCalls = map[string]bool{
	steckwerkv1connect.ControlServiceWatchProcedure:         true,
	steckwerkv1connect.ControlServiceConnectUsbProcedure:    true,
	steckwerkv1connect.ControlServiceDisconnectUsbProcedure: true,
	steckwerkv1connect.ControlServiceSetRuleProcedure:       true,
	steckwerkv1connect.ControlServiceDeleteRuleProcedure:    true,
	steckwerkv1connect.ControlServiceSwitchPinProcedure:     true,
}

// listenControl opens the socket at path for this user alone. It replaces one
// that a killed server left behind.
func listenControl(path string) (net.Listener, error) {
	switch fi, err := os.Lstat(path); {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return nil, err
	case fi.Mode().Type() != fs.ModeSocket:
		return nil, errors.New(path + l10n.T(" exists and is no socket", " gibt es schon und ist kein Socket"))
	default:
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		l.Close()
		return nil, err
	}
	return l, nil
}

func (c *core) socketHandler() http.Handler {
	s := connect.NewServer(func(next connect.ServerFunc) connect.ServerFunc {
		return func(ctx context.Context, spec connect.Spec, stream connect.ServerStream) error {
			if !socketCalls[spec.Procedure] {
				return connect.NewError(connect.CodePermissionDenied, l10n.T("This is only possible in the web interface.", "Das geht nur in der Weboberfläche."))
			}
			if !viaName.MatchString(via(ctx)) {
				return invalid("The header %s must name the calling program.", "Der Header %s muss das aufrufende Programm nennen.", viaHeader)
			}
			return next(ctx, spec, stream)
		}
	})
	steckwerkv1connect.RegisterControlServiceHandler(s, controlService{c: c})
	mux := http.NewServeMux()
	connecthttp.Mount(mux, s, connecthttp.WithReadMaxBytes(1<<20))
	return mux
}

func via(ctx context.Context) string {
	info, ok := connect.CallInfoForServerContext(ctx)
	if !ok {
		return ""
	}
	return info.RequestHeader().Get(viaHeader)
}

// by is the end of an event: who called, if it was not the web UI.
func (s controlService) by(ctx context.Context) l10n.Text {
	if s.auth != nil {
		return l10n.Text{}
	}
	return l10n.F(", via %s", ", über %s", via(ctx))
}
