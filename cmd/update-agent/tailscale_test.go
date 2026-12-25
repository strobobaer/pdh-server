package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

const (
	tsStatusOK = `{"BackendState":"Running","Self":{"DNSName":"PDH.t-1.ts.net."}}`
	tsFree     = `{}`
	tsOurs     = `{"TCP":{"443":{"HTTPS":true}},"Web":{"pdh.t-1.ts.net:443":{"Handlers":{"/":{"Proxy":"http://127.0.0.1:8090"}}}}}`
	tsForeign  = `{"TCP":{"443":{"HTTPS":true}},"Web":{"pdh.t-1.ts.net:443":{"Handlers":{"/":{"Proxy":"http://127.0.0.1:3000"}}}}}`
	tsTCP      = `{"TCP":{"443":{"TCPForward":"127.0.0.1:5000"}}}`
	tsFg       = `{"Foreground":{"abc":{"TCP":{"443":{"HTTPS":true}},"Web":{"pdh.t-1.ts.net:443":{"Handlers":{"/":{"Proxy":"http://127.0.0.1:3000"}}}}}}}`
	tsFunnel   = `{"TCP":{"443":{"HTTPS":true}},"Web":{"pdh.t-1.ts.net:443":{"Handlers":{"/":{"Proxy":"http://127.0.0.1:8090"}}}},"AllowFunnel":{"pdh.t-1.ts.net:443":true}}`
)

// tsFake: tailscale im Test. Nach einem erfolgreichen „serve --bg“ zeigt „serve status“ das PDH.
type tsFake struct {
	mu          sync.Mutex
	status      string
	serve       string
	after       string // Stand nach „serve --bg“ (leer = tsOurs)
	setErr      error
	setStderr   string
	changeCalls []string
}

func (f *tsFake) run(_ context.Context, args ...string) ([]byte, []byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	line := strings.Join(args, " ")
	switch line {
	case "status --json --peers=false":
		return []byte(f.status), []byte("Warnung: Version weicht ab\n"), nil
	case "serve status --json":
		return []byte(f.serve), nil, nil
	}
	f.changeCalls = append(f.changeCalls, line)
	if strings.HasPrefix(line, "serve --bg") {
		if f.setErr != nil {
			return nil, []byte(f.setStderr), f.setErr
		}
		f.serve = f.after
		if f.serve == "" {
			f.serve = tsOurs
		}
		return nil, nil, nil
	}
	f.serve = tsFree // „… off“
	return nil, nil, nil
}

type tsReply struct {
	OK      bool     `json:"ok"`
	State   string   `json:"state"`
	Name    string   `json:"name"`
	Kind    string   `json:"kind"`
	Error   string   `json:"error"`
	Token   string   `json:"token"`
	URL     string   `json:"url"`
	Current []string `json:"current"`
}

func tsPost(t *testing.T, a *updateAgent, body string) (int, tsReply) {
	t.Helper()
	rec := httptest.NewRecorder()
	a.tailscaleServeHandler(rec, httptest.NewRequest(http.MethodPost, "/v1/tailscale/serve", strings.NewReader(body)))
	var r tsReply
	if err := json.Unmarshal(rec.Body.Bytes(), &r); err != nil {
		t.Fatalf("Antwort %q: %v", rec.Body.String(), err)
	}
	return rec.Code, r
}

func tsAgent(f *tsFake) *updateAgent { return &updateAgent{mode: "systemd", tsRun: f.run} }

const tsSet = "serve --bg --https=443 http://127.0.0.1:8090"

func TestTailscaleServeSetsUp(t *testing.T) {
	f := &tsFake{status: tsStatusOK, serve: tsFree}
	_, r := tsPost(t, tsAgent(f), `{"port":8090}`)
	if !r.OK || r.State != "done" || r.Name != "pdh.t-1.ts.net" {
		t.Fatalf("Antwort: %+v", r)
	}
	if len(f.changeCalls) != 1 || f.changeCalls[0] != tsSet {
		t.Fatalf("Befehle: %q", f.changeCalls)
	}
}

func TestTailscaleServeAlready(t *testing.T) {
	f := &tsFake{status: tsStatusOK, serve: tsOurs}
	_, r := tsPost(t, tsAgent(f), `{"port":8090}`)
	if !r.OK || r.State != "already" || len(f.changeCalls) != 0 {
		t.Fatalf("Antwort: %+v, Befehle %q", r, f.changeCalls)
	}
}

// Fremde Einstellung: zeigen, erst mit passendem Token ändern.
func TestTailscaleServeForeignNeedsConfirm(t *testing.T) {
	for name, c := range map[string]struct {
		serve, shows string
		cmds         []string
	}{
		"Ziel":   {tsForeign, "127.0.0.1:3000", []string{tsSet}},
		"TCP":    {tsTCP, "127.0.0.1:5000", []string{"serve --tcp=443 off", tsSet}},
		"Funnel": {tsFunnel, "Funnel", []string{tsSet}},
	} {
		f := &tsFake{status: tsStatusOK, serve: c.serve}
		a := tsAgent(f)
		_, r := tsPost(t, a, `{"port":8090}`)
		if r.OK || r.Kind != "confirm" || r.Token == "" || !strings.Contains(strings.Join(r.Current, "\n"), c.shows) {
			t.Fatalf("%s: %+v", name, r)
		}
		if _, r2 := tsPost(t, a, `{"port":8090,"confirm":"falsch"}`); r2.OK || r2.Kind != "confirm" {
			t.Fatalf("%s: falsches Token: %+v", name, r2)
		}
		if len(f.changeCalls) != 0 {
			t.Fatalf("%s: ohne Bestätigung geändert: %q", name, f.changeCalls)
		}
		_, r3 := tsPost(t, a, `{"port":8090,"confirm":"`+r.Token+`"}`)
		if !r3.OK || strings.Join(f.changeCalls, ";") != strings.Join(c.cmds, ";") {
			t.Fatalf("%s: %+v, Befehle %q", name, r3, f.changeCalls)
		}
	}
}

func TestTailscaleServeRefuses(t *testing.T) {
	cases := map[string]struct {
		mode, body, status, serve, kind string
	}{
		"Vordergrund":      {"systemd", `{"port":8090}`, tsStatusOK, tsFg, "blocked"},
		"nicht angemeldet": {"systemd", `{"port":8090}`, `{"BackendState":"NeedsLogin"}`, tsFree, "login"},
		"Docker":           {"docker", `{"port":8090}`, tsStatusOK, tsFree, "unsupported"},
		"Port Datenbank":   {"systemd", `{"port":5432}`, tsStatusOK, tsFree, "input"},
		"Port null":        {"systemd", `{"port":0}`, tsStatusOK, tsFree, "input"},
		"Port als Text":    {"systemd", `{"port":"8090; rm -rf /"}`, tsStatusOK, tsFree, "input"},
		"unlesbarer Stand": {"systemd", `{"port":8090}`, tsStatusOK, "kein json", "read"},
	}
	for name, c := range cases {
		f := &tsFake{status: c.status, serve: c.serve}
		a := tsAgent(f)
		a.mode = c.mode
		_, r := tsPost(t, a, c.body)
		if r.OK || r.Kind != c.kind || r.Error == "" || len(f.changeCalls) != 0 {
			t.Errorf("%s: %+v, Befehle %q", name, r, f.changeCalls)
		}
	}
}

// https ist im Tailnet noch nicht freigeschaltet: tailscale wartet und nennt den Link.
func TestTailscaleServeEnableLink(t *testing.T) {
	f := &tsFake{status: tsStatusOK, serve: tsFree, setErr: errors.New("signal: killed"),
		setStderr: "Serve is not enabled on your tailnet.\nTo enable, visit:\n\n         https://login.tailscale.com/f/serve?node=n123\n"}
	_, r := tsPost(t, tsAgent(f), `{"port":8090}`)
	if r.OK || r.Kind != "enable" || r.URL != "https://login.tailscale.com/f/serve?node=n123" {
		t.Fatalf("Antwort: %+v", r)
	}
}

// Meldet der Befehl Erfolg, ohne dass serve danach auf das PDH zeigt, ist das ein Fehler.
func TestTailscaleServeVerifies(t *testing.T) {
	f := &tsFake{status: tsStatusOK, serve: tsFree, after: tsForeign}
	if _, r := tsPost(t, tsAgent(f), `{"port":8090}`); r.OK || r.Error == "" {
		t.Fatalf("Antwort: %+v", r)
	}
}
