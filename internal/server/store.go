//go:build linux

package server

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	v1 "code.jeanavril.com/jean/steckwerk/gen/steckwerk/v1"
	"code.jeanavril.com/jean/steckwerk/internal/identity"
)

// The server's memory is one JSON file: few entries, rarely changed.
type storedState struct {
	Agents []storedAgent `json:"agents"`
	Rules  []storedRule  `json:"rules"`
	Pins   []storedPin   `json:"pins"`
	// Language is "en" or "de"; empty until somebody chooses.
	Language string `json:"language,omitempty"`
}

type storedAgent struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	TokenHash string `json:"token_hash"`
	AutoNew   bool   `json:"auto_new"`
}

type storedRule struct {
	ID        string        `json:"id"`
	AgentID   string        `json:"agent_id"`
	VendorID  uint32        `json:"vendor_id"`
	ProductID uint32        `json:"product_id"`
	BusID     string        `json:"bus_id,omitempty"`
	Action    v1.RuleAction `json:"action"`
	Name      string        `json:"name,omitempty"`
}

type storedPin struct {
	ID            string `json:"id"`
	AgentID       string `json:"agent_id"`
	Name          string `json:"name"`
	Offset        uint32 `json:"offset"`
	Output        bool   `json:"output"`
	ActiveLow     bool   `json:"active_low"`
	InitialActive bool   `json:"initial_active"`
	LockPrinting  bool   `json:"lock_while_printing"`
}

func (p storedPin) config() *v1.GpioConfig {
	d := v1.GpioDirection_GPIO_DIRECTION_INPUT
	if p.Output {
		d = v1.GpioDirection_GPIO_DIRECTION_OUTPUT
	}
	return &v1.GpioConfig{Offset: p.Offset, Direction: d, ActiveLow: p.ActiveLow, InitialActive: p.InitialActive}
}

func (r storedRule) proto() *v1.Rule {
	return &v1.Rule{
		Id: r.ID, AgentId: r.AgentID, VendorId: r.VendorID, ProductId: r.ProductID,
		BusId: r.BusID, Action: r.Action, Name: r.Name,
	}
}

func (s *storedState) agent(id string) *storedAgent {
	i := slices.IndexFunc(s.Agents, func(a storedAgent) bool { return a.ID == id })
	if i < 0 {
		return nil
	}
	return &s.Agents[i]
}

func (s *storedState) pin(id string) *storedPin {
	i := slices.IndexFunc(s.Pins, func(p storedPin) bool { return p.ID == id })
	if i < 0 {
		return nil
	}
	return &s.Pins[i]
}

// rule finds the most specific rule for a device, or nil.
func (s *storedState) rule(agentID string, d *v1.UsbDevice) *storedRule {
	var found *storedRule
	for i := range s.Rules {
		r := &s.Rules[i]
		if r.AgentID != agentID || r.VendorID != d.GetVendorId() || r.ProductID != d.GetProductId() {
			continue
		}
		if r.BusID == d.GetBusId() {
			return r
		}
		if r.BusID == "" {
			found = r
		}
	}
	return found
}

// action says what applies to a device.
func (s *storedState) action(agentID string, d *v1.UsbDevice) v1.RuleAction {
	if d.GetProtectedReason() != "" {
		return v1.RuleAction_RULE_ACTION_NEVER
	}
	if r := s.rule(agentID, d); r != nil {
		return r.Action
	}
	if a := s.agent(agentID); a != nil && a.AutoNew && !d.GetVideo() {
		return v1.RuleAction_RULE_ACTION_AUTO
	}
	return v1.RuleAction_RULE_ACTION_SHOW
}

var notSlug = regexp.MustCompile(`[^a-z0-9]+`)

// slug makes a readable, unique ID for use in URLs.
func slug(name string, taken func(string) bool) string {
	s := strings.NewReplacer("ä", "ae", "ö", "oe", "ü", "ue", "ß", "ss").Replace(strings.ToLower(name))
	s = strings.Trim(notSlug.ReplaceAllString(s, "-"), "-")
	if s == "" {
		s = "pin"
	}
	out := s
	for i := 2; taken(out); i++ {
		out = fmt.Sprintf("%s-%d", s, i)
	}
	return out
}

const joinCodeLife = time.Hour

// Join codes are files named after the hash of the secret, so that the
// command line can make one while the server is running.
func createJoinCode(dir, server, fingerprint string) (string, time.Time, error) {
	d := filepath.Join(dir, "join")
	if err := os.MkdirAll(d, 0o700); err != nil {
		return "", time.Time{}, err
	}
	c := identity.JoinCode{Server: server, Fingerprint: fingerprint, Secret: identity.Secret()}
	if err := identity.WriteFile(filepath.Join(d, identity.Hash(c.Secret)), nil); err != nil {
		return "", time.Time{}, err
	}
	return c.String(), time.Now().Add(joinCodeLife), nil
}

// useJoinCode spends a code. It also clears away old ones.
func useJoinCode(dir, secret string) bool {
	d := filepath.Join(dir, "join")
	entries, _ := os.ReadDir(d)
	for _, e := range entries {
		if i, err := e.Info(); err == nil && time.Since(i.ModTime()) > joinCodeLife {
			os.Remove(filepath.Join(d, e.Name()))
		}
	}
	return os.Remove(filepath.Join(d, identity.Hash(secret))) == nil
}
