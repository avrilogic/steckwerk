package identity

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"crypto/tls"
)

func TestJoinCodeRoundTrip(t *testing.T) {
	in := JoinCode{Server: "vm.example:7240", Fingerprint: "ab", Secret: Secret()}
	s := in.String()
	// Copying from a terminal may add line breaks.
	out, err := ParseJoinCode("  " + s[:20] + "\n" + s[20:] + "\r\n")
	if err != nil || out != in {
		t.Fatalf("%+v, %v", out, err)
	}
	for _, bad := range []string{"", "swk1-", "swk1-!!", "swk1-e30", "hello"} {
		if _, err := ParseJoinCode(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestPinnedClientTalksToOneServerOnly(t *testing.T) {
	cert, fingerprint, err := LoadOrCreateCert(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ProtoMajor != 2 {
			t.Errorf("protocol %s, sessions need HTTP/2", r.Proto)
		}
	}))
	s.EnableHTTP2 = true
	s.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	s.StartTLS()
	defer s.Close()
	res, err := PinnedClient(fingerprint).Get(s.URL)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if _, err := PinnedClient(Hash("another")).Get(s.URL); err == nil {
		t.Error("talked to a server with another key")
	}
}

func TestCertIsKept(t *testing.T) {
	dir := t.TempDir()
	_, a, err := LoadOrCreateCert(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, b, _ := LoadOrCreateCert(dir); a != b {
		t.Error("a restart made a new key, all agents would have to join again")
	}
}

func TestReadJSON(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.json")
	v := map[string]int{"a": 1}
	if err := ReadJSON(path, &v); err != nil || v["a"] != 1 {
		t.Fatalf("missing file: %v %v", v, err)
	}
	if err := WriteJSON(path, map[string]int{"a": 2}); err != nil {
		t.Fatal(err)
	}
	if err := ReadJSON(path, &v); err != nil || v["a"] != 2 {
		t.Fatalf("%v %v", v, err)
	}
}
