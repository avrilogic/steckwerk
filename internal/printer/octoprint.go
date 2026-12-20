package printer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"
)

// OctoPrint watches one OctoPrint.
type OctoPrint struct {
	url     string
	keyFile string
	client  *http.Client
}

// NewOctoPrint watches the OctoPrint at url, e.g. "http://127.0.0.1:5000".
// keyFile holds an API key whose user may read the status. With an empty url
// every check returns None.
func NewOctoPrint(url, keyFile string) *OctoPrint {
	return &OctoPrint{url: strings.TrimRight(url, "/"), keyFile: keyFile, client: &http.Client{Timeout: 4 * time.Second}}
}

// Configured says whether there is an OctoPrint to ask.
func (o *OctoPrint) Configured() bool { return o.url != "" }

// Check asks OctoPrint now. The error says why the state is Unknown.
func (o *OctoPrint) Check(ctx context.Context) (State, error) {
	if !o.Configured() {
		return None, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, o.url+"/api/printer?exclude=temperature,sd,storage", nil)
	if err != nil {
		return Unknown, err
	}
	if o.keyFile != "" {
		// Read every time, so that a new key needs no restart.
		key, err := os.ReadFile(o.keyFile)
		if err != nil {
			return Unknown, err
		}
		req.Header.Set("X-Api-Key", strings.TrimSpace(string(key)))
	}
	res, err := o.client.Do(req)
	if err != nil {
		return Unknown, err
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusOK:
	case http.StatusConflict:
		return Free, nil // OctoPrint is not connected to a printer
	case http.StatusUnauthorized, http.StatusForbidden:
		return Unknown, fmt.Errorf("octoprint: %s, the API key may not read the status", res.Status)
	default:
		return Unknown, fmt.Errorf("octoprint: %s", res.Status)
	}
	var p struct {
		State struct {
			Flags map[string]any `json:"flags"`
		} `json:"state"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(nil, res.Body, 1<<20)).Decode(&p); err != nil {
		return Unknown, fmt.Errorf("octoprint: %w", err)
	}
	for _, f := range []string{"printing", "paused", "pausing", "resuming", "cancelling", "finishing"} {
		if p.State.Flags[f] == true {
			return Busy, nil
		}
	}
	if p.State.Flags["printing"] != false {
		return Unknown, errors.New("octoprint: the answer does not say whether it is printing")
	}
	return Free, nil
}
