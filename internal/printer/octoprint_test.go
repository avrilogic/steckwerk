package printer

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// fakeOctoPrint answers like OctoPrint 2.0.3 and takes only the key "right".
func fakeOctoPrint(t *testing.T, status int, body string) string {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/printer" {
			t.Errorf("asked for %s", r.URL)
		}
		if r.Header.Get("X-Api-Key") != "right" {
			http.Error(w, "no", http.StatusForbidden)
			return
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(s.Close)
	return s.URL
}

func keyFile(t *testing.T, key string) string {
	f := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(f, []byte(key+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestOctoPrintStates(t *testing.T) {
	for _, c := range []struct {
		name   string
		status int
		body   string
		want   State
	}{
		{"ready", 200, `{"state":{"text":"Operational","flags":{"operational":true,"printing":false,"paused":false,"ready":true}}}`, Free},
		{"printing", 200, `{"state":{"flags":{"operational":true,"printing":true,"paused":false}}}`, Busy},
		{"paused", 200, `{"state":{"flags":{"operational":true,"printing":false,"paused":true}}}`, Busy},
		{"pausing", 200, `{"state":{"flags":{"printing":false,"pausing":true}}}`, Busy},
		{"resuming", 200, `{"state":{"flags":{"printing":false,"resuming":true}}}`, Busy},
		{"cancelling", 200, `{"state":{"flags":{"printing":false,"cancelling":true}}}`, Busy},
		{"finishing", 200, `{"state":{"flags":{"printing":false,"finishing":true}}}`, Busy},
		{"no printer connected", 409, `{"error":"Printer is not operational"}`, Free},
		{"no flags", 200, `{"state":{}}`, Unknown},
		{"not json", 200, `<html>`, Unknown},
		{"broken", 500, ``, Unknown},
	} {
		got, err := NewOctoPrint(fakeOctoPrint(t, c.status, c.body), keyFile(t, "right")).Check(t.Context())
		if got != c.want || (err != nil) != (c.want == Unknown) {
			t.Errorf("%s: got %v, %v, want %v", c.name, got, err, c.want)
		}
	}
}

func TestOctoPrintThatSaysNothing(t *testing.T) {
	if got, err := NewOctoPrint("", "").Check(t.Context()); got != None || err != nil {
		t.Errorf("not configured: %v, %v", got, err)
	}
	url := fakeOctoPrint(t, 200, `{"state":{"flags":{"printing":false}}}`)
	for what, file := range map[string]string{"wrong key": keyFile(t, "wrong"), "no key": "", "key file missing": filepath.Join(t.TempDir(), "none")} {
		if got, err := NewOctoPrint(url, file).Check(t.Context()); got != Unknown || err == nil {
			t.Errorf("%s: %v, %v", what, got, err)
		}
	}
	s := httptest.NewServer(http.NotFoundHandler())
	s.Close()
	if got, err := NewOctoPrint(s.URL, "").Check(t.Context()); got != Unknown || err == nil {
		t.Errorf("unreachable: %v, %v", got, err)
	}
}
