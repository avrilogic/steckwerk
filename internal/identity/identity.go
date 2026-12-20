// Package identity holds what agent and server need to trust each other: the
// server's self-made certificate, the join code that carries its fingerprint,
// and the agent's token.
package identity

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"code.jeanavril.com/jean/steckwerk/internal/l10n"
)

// Agent is what an agent remembers after joining.
type Agent struct {
	Server      string `json:"server"` // host:port
	Fingerprint string `json:"fingerprint"`
	AgentID     string `json:"agent_id"`
	Token       string `json:"token"`
}

// JoinCode is what a person carries from the server to a new agent.
type JoinCode struct {
	Server      string `json:"s"`
	Fingerprint string `json:"f"`
	Secret      string `json:"c"`
}

const codePrefix = "swk1-"

// String encodes the code as one word.
func (c JoinCode) String() string {
	b, _ := json.Marshal(c)
	return codePrefix + base64.RawURLEncoding.EncodeToString(b)
}

// ParseJoinCode reads a code back. Line breaks from copying are ignored.
func ParseJoinCode(s string) (JoinCode, error) {
	var c JoinCode
	bad := errors.New(l10n.T("this is not a join code", "das ist kein Beitrittscode"))
	s, ok := strings.CutPrefix(strings.Join(strings.Fields(s), ""), codePrefix)
	if !ok {
		return c, bad
	}
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return c, bad
	}
	if err := json.Unmarshal(b, &c); err != nil || c.Server == "" || c.Fingerprint == "" || c.Secret == "" {
		return c, bad
	}
	return c, nil
}

// Secret returns 32 random bytes as text.
func Secret() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b) // never fails since Go 1.24
	return base64.RawURLEncoding.EncodeToString(b)
}

// Hash is how secrets made by Secret are stored. They are random and long, so
// a plain hash is enough.
func Hash(secret string) string {
	h := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(h[:])
}

// HashMatches compares in constant time.
func HashMatches(hash, secret string) bool {
	return subtle.ConstantTimeCompare([]byte(hash), []byte(Hash(secret))) == 1
}

// Fingerprint identifies a certificate by its public key.
func Fingerprint(cert *x509.Certificate) string {
	h := sha256.Sum256(cert.RawSubjectPublicKeyInfo)
	return hex.EncodeToString(h[:])
}

// PinnedClient returns an HTTP client that talks to exactly one server: the
// one whose key has the fingerprint. Names and dates are not checked, a
// Raspberry Pi has no clock of its own after booting.
func PinnedClient(fingerprint string) *http.Client {
	return &http.Client{Transport: &http.Transport{
		ForceAttemptHTTP2:   true,
		TLSHandshakeTimeout: 15 * time.Second, // a Pi 1 takes its time
		HTTP2:               &http.HTTP2Config{SendPingTimeout: 10 * time.Second, PingTimeout: 10 * time.Second},
		TLSClientConfig: &tls.Config{
			MinVersion:         tls.VersionTLS13,
			InsecureSkipVerify: true, // replaced by VerifyConnection
			VerifyConnection: func(s tls.ConnectionState) error {
				got := Fingerprint(s.PeerCertificates[0])
				if subtle.ConstantTimeCompare([]byte(got), []byte(fingerprint)) != 1 {
					return errors.New(l10n.T("the server has a different key than when it was joined", "der Server hat einen anderen Schlüssel als beim Beitritt"))
				}
				return nil
			},
		},
	}}
}

// LoadOrCreateCert reads the server's certificate from dir and makes one on
// the first start. Losing it means that every agent has to join again.
func LoadOrCreateCert(dir string) (tls.Certificate, string, error) {
	path := filepath.Join(dir, "server.pem")
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		if b, err = newCert(); err == nil {
			err = WriteFile(path, b)
		}
	}
	if err != nil {
		return tls.Certificate{}, "", fmt.Errorf(l10n.T("certificate: %w", "Zertifikat: %w"), err)
	}
	cert, err := tls.X509KeyPair(b, b)
	if err != nil {
		return tls.Certificate{}, "", fmt.Errorf("%s: %w", path, err)
	}
	return cert, Fingerprint(cert.Leaf), nil
}

func newCert() ([]byte, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "steckwerk"},
		NotBefore:    time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC),
		NotAfter:     time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, key.Public(), key)
	if err != nil {
		return nil, err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	out := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	return append(out, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})...), nil
}

// WriteFile replaces a file in one step, readable by its owner only, so that
// pulling the plug never leaves half a file behind.
func WriteFile(path string, b []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(b)
	if err == nil {
		err = tmp.Sync()
	}
	if err := errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// WriteJSON is WriteFile for a value.
func WriteJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return WriteFile(path, append(b, '\n'))
}

// ReadJSON reads a file written by WriteJSON. A missing file leaves v alone.
func ReadJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}
