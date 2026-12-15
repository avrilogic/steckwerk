package printer

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func fake(t *testing.T, connected bool, webhooks, print string) *Monitor {
	mux := http.NewServeMux()
	mux.HandleFunc("/server/info", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `{"result":{"klippy_connected":%v}}`, connected)
	})
	mux.HandleFunc("/printer/objects/query", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `{"result":{"status":{"print_stats":{"state":%q},"webhooks":{"state":%q}}}}`, print, webhooks)
	})
	s := httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return New(s.URL)
}

func TestStates(t *testing.T) {
	for _, c := range []struct {
		webhooks, print string
		want            State
	}{
		{"ready", "standby", Free},
		{"ready", "complete", Free},
		{"ready", "printing", Busy},
		{"ready", "paused", Busy},
		{"ready", "something new", Unknown},
		{"shutdown", "printing", Free},
	} {
		if got := fake(t, true, c.webhooks, c.print).Check(t.Context()); got != c.want {
			t.Errorf("%s/%s: got %v, want %v", c.webhooks, c.print, got, c.want)
		}
	}
}

func TestNoMoonraker(t *testing.T) {
	if got := New("").Check(t.Context()); got != None {
		t.Errorf("not configured: %v", got)
	}
	s := httptest.NewServer(http.NotFoundHandler())
	s.Close()
	if got := New(s.URL).Check(t.Context()); got != Unknown {
		t.Errorf("unreachable: %v", got)
	}
}

func TestMissingKlipperCountsAsFreeOnlyAfterAWhile(t *testing.T) {
	m := fake(t, false, "", "")
	now := time.Now()
	m.now = func() time.Time { return now }
	if got := m.Check(t.Context()); got != Unknown {
		t.Fatalf("at once: %v", got)
	}
	now = now.Add(settle + time.Second)
	if got := m.Check(t.Context()); got != Free {
		t.Fatalf("later: %v", got)
	}
}
