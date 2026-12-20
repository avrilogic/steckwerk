//go:build linux

package server

import (
	"context"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect/v2"

	v1 "code.jeanavril.com/jean/steckwerk/gen/steckwerk/v1"
	"code.jeanavril.com/jean/steckwerk/gen/steckwerk/v1/steckwerkv1connect"
	"code.jeanavril.com/jean/steckwerk/internal/identity"
	"code.jeanavril.com/jean/steckwerk/internal/l10n"
)

const (
	cookieName  = "steckwerk"
	sessionLife = 30 * 24 * time.Hour
	pbkdfRounds = 600_000
)

// password is the single password of the web UI. Key signs the session
// cookies; it changes with the password, which ends all sessions.
type password struct {
	Salt   string `json:"salt"`
	Hash   string `json:"hash"`
	Rounds int    `json:"rounds"`
	Key    string `json:"key"`
}

func passwordFile(dir string) string { return filepath.Join(dir, "password.json") }

// SetPassword stores the password of the web UI. A running server picks it up
// by itself.
func SetPassword(stateDir, pw string) error {
	if len(pw) < 8 {
		return errors.New(l10n.T("the password needs at least 8 characters", "das Passwort braucht mindestens 8 Zeichen"))
	}
	salt := make([]byte, 16)
	_, _ = rand.Read(salt)
	h, err := derive(pw, salt, pbkdfRounds)
	if err != nil {
		return err
	}
	return identity.WriteJSON(passwordFile(stateDir), password{
		Salt: hex.EncodeToString(salt), Hash: h, Rounds: pbkdfRounds, Key: identity.Secret(),
	})
}

func derive(pw string, salt []byte, rounds int) (string, error) {
	k, err := pbkdf2.Key(sha256.New, pw, salt, rounds, 32)
	return hex.EncodeToString(k), err
}

type auth struct {
	dir string
	// One try at a time, and a pause after a wrong one, slows guessing down.
	trying sync.Mutex
	now    func() time.Time
}

func errNoPassword() error {
	return connect.NewError(connect.CodeFailedPrecondition, l10n.T("There is no password yet. On the VM: sudo steckwerk password", "Es gibt noch kein Passwort. Auf der VM: sudo steckwerk password"))
}

func (a *auth) load() (password, error) {
	var p password
	if err := identity.ReadJSON(passwordFile(a.dir), &p); err != nil {
		return p, internal(err)
	}
	if p.Hash == "" {
		return p, errNoPassword()
	}
	return p, nil
}

func (p password) sign(expires string) string {
	m := hmac.New(sha256.New, []byte(p.Key))
	m.Write([]byte(expires))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// check says whether the caller carries a valid session cookie.
func (a *auth) check(ctx context.Context) error {
	p, err := a.load()
	if err != nil {
		return err
	}
	signIn := connect.NewError(connect.CodeUnauthenticated, l10n.T("Please sign in.", "Bitte anmelden."))
	info, ok := connect.CallInfoForServerContext(ctx)
	if !ok {
		return signIn
	}
	cookies, err := http.ParseCookie(info.RequestHeader().Get("Cookie"))
	if err != nil {
		return signIn
	}
	for _, c := range cookies {
		expires, mac, ok := strings.Cut(c.Value, ".")
		if c.Name != cookieName || !ok || !hmac.Equal([]byte(mac), []byte(p.sign(expires))) {
			continue
		}
		if t, err := strconv.ParseInt(expires, 10, 64); err == nil && a.now().Unix() < t {
			return nil
		}
	}
	return signIn
}

// interceptor guards every call but Login.
func (a *auth) interceptor(next connect.ServerFunc) connect.ServerFunc {
	return func(ctx context.Context, spec connect.Spec, stream connect.ServerStream) error {
		if spec.Procedure != steckwerkv1connect.ControlServiceLoginProcedure {
			if err := a.check(ctx); err != nil {
				return err
			}
		}
		return next(ctx, spec, stream)
	}
}

func (s controlService) Login(ctx context.Context, req *v1.LoginRequest) (*v1.LoginResponse, error) {
	a := s.auth
	a.trying.Lock()
	defer a.trying.Unlock()
	p, err := a.load()
	if err != nil {
		return nil, err
	}
	salt, err := hex.DecodeString(p.Salt)
	if err != nil {
		return nil, internal(err)
	}
	h, err := derive(req.GetPassword(), salt, p.Rounds)
	if err != nil {
		return nil, internal(err)
	}
	if !hmac.Equal([]byte(h), []byte(p.Hash)) {
		select {
		case <-time.After(time.Second):
		case <-ctx.Done():
		}
		return nil, connect.NewError(connect.CodePermissionDenied, l10n.T("Wrong password.", "Das Passwort stimmt nicht."))
	}
	expires := a.now().Add(sessionLife)
	v := strconv.FormatInt(expires.Unix(), 10)
	setCookie(ctx, v+"."+p.sign(v), int(sessionLife.Seconds()))
	return &v1.LoginResponse{}, nil
}

func (s controlService) Logout(ctx context.Context, _ *v1.LogoutRequest) (*v1.LogoutResponse, error) {
	setCookie(ctx, "", -1)
	return &v1.LogoutResponse{}, nil
}

func setCookie(ctx context.Context, value string, maxAge int) {
	info, ok := connect.CallInfoForServerContext(ctx)
	if !ok {
		return
	}
	c := http.Cookie{
		Name: cookieName, Value: value, Path: "/", MaxAge: maxAge,
		HttpOnly: true, SameSite: http.SameSiteStrictMode,
		Secure: info.RequestHeader().Get("X-Forwarded-Proto") == "https",
	}
	info.ResponseHeader().Add("Set-Cookie", c.String())
}
