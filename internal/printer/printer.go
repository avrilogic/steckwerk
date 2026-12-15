// Package printer asks Moonraker whether a print is running.
package printer

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// State of the printer as far as switching things off is concerned.
type State int

const (
	None    State = iota // no Moonraker configured
	Unknown              // Moonraker does not answer
	Free
	Busy // printing or paused
)

// settle is how long Klipper has to be gone before that counts as free.
// Moonraker needs a moment to find Klipper after its own restart, and a print
// may be running then.
const settle = 15 * time.Second

// Monitor watches one Moonraker.
type Monitor struct {
	url    string
	client *http.Client
	now    func() time.Time

	mu        sync.Mutex
	goneSince time.Time // Moonraker up, Klipper not connected; zero otherwise
}

// New watches the Moonraker at url, e.g. "http://127.0.0.1:7125". With an
// empty url every check returns None.
func New(url string) *Monitor {
	return &Monitor{
		url:    strings.TrimRight(url, "/"),
		client: &http.Client{Timeout: 4 * time.Second},
		now:    time.Now,
	}
}

// Check asks Moonraker now.
func (m *Monitor) Check(ctx context.Context) State {
	if m.url == "" {
		return None
	}
	s, gone := m.ask(ctx)
	m.mu.Lock()
	defer m.mu.Unlock()
	if !gone {
		m.goneSince = time.Time{}
		return s
	}
	if m.goneSince.IsZero() {
		m.goneSince = m.now()
	}
	if m.now().Sub(m.goneSince) < settle {
		return Unknown
	}
	return Free
}

// ask returns the state, or gone if Moonraker says that Klipper is not there.
func (m *Monitor) ask(ctx context.Context) (s State, gone bool) {
	var info struct {
		Result struct {
			KlippyConnected *bool `json:"klippy_connected"`
		} `json:"result"`
	}
	if err := m.get(ctx, "/server/info", &info); err != nil || info.Result.KlippyConnected == nil {
		return Unknown, false
	}
	if !*info.Result.KlippyConnected {
		return Unknown, true
	}
	var q struct {
		Result struct {
			Status struct {
				PrintStats *struct {
					State string `json:"state"`
				} `json:"print_stats"`
				Webhooks struct {
					State string `json:"state"`
				} `json:"webhooks"`
			} `json:"status"`
		} `json:"result"`
	}
	if err := m.get(ctx, "/printer/objects/query?print_stats&webhooks", &q); err != nil {
		return Unknown, false
	}
	st := q.Result.Status
	switch st.Webhooks.State {
	case "shutdown", "error":
		// Klipper stopped by itself. Nothing is printing, whatever print_stats
		// still says, and switching off is often just what is needed.
		return Free, false
	}
	if st.PrintStats == nil {
		return Unknown, false
	}
	switch st.PrintStats.State {
	case "printing", "paused":
		return Busy, false
	case "standby", "complete", "cancelled", "error":
		return Free, false
	}
	return Unknown, false
}

// Refresh makes Moonraker look at its HTTP power devices again. It does not poll
// them, so it would go on showing the old state when somebody else switches.
func (m *Monitor) Refresh(ctx context.Context) error {
	if m.url == "" {
		return nil
	}
	var all struct {
		Result struct {
			Devices []struct {
				Device string `json:"device"`
				Type   string `json:"type"`
			} `json:"devices"`
		} `json:"result"`
	}
	if err := m.get(ctx, "/machine/device_power/devices", &all); err != nil {
		return err
	}
	for _, d := range all.Result.Devices {
		if d.Type == "http" {
			// One that fails is not ours or shows its trouble in Moonraker.
			_ = m.get(ctx, "/machine/device_power/device?device="+url.QueryEscape(d.Device), &struct{}{})
		}
	}
	return nil
}

func (m *Monitor) get(ctx context.Context, path string, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.url+path, nil)
	if err != nil {
		return err
	}
	res, err := m.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("moonraker: %s", res.Status)
	}
	return json.NewDecoder(http.MaxBytesReader(nil, res.Body, 1<<20)).Decode(v)
}
