package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func fakeTailscale(t *testing.T, out map[string]string, err error) {
	t.Helper()
	old := tailnetRunner
	tailnetRunner = func(ctx context.Context, args ...string) ([]byte, error) {
		if err != nil {
			return nil, err
		}
		v, ok := out[strings.Join(args, " ")]
		if !ok {
			return nil, errors.New("unbekannter Aufruf")
		}
		return []byte(v), nil
	}
	t.Cleanup(func() { tailnetRunner = old })
}

func TestReadTailnetLocal(t *testing.T) {
	status := `{"BackendState":"Running","TailscaleIPs":["100.64.0.5","fd7a::1"],"Self":{"DNSName":"PDH.taildf6b.ts.net."},"Peer":{"x":{"DNSName":"geheim.ts.net."}}}`
	serve := `{"TCP":{"443":{"HTTPS":true}},"Web":{"pdh.taildf6b.ts.net:443":{"Handlers":{"/":{"Proxy":"http://localhost:8090"}}}}}`
	fakeTailscale(t, map[string]string{"status --json": status, "serve status --json": serve}, nil)
	l := readTailnetLocal(context.Background())
	if !l.Installed || !l.Readable || !l.LoggedIn || l.Name != "pdh.taildf6b.ts.net" || len(l.Addrs) != 2 || !l.ServeKnown || !l.ServeHTTPS {
		t.Fatalf("falsch gelesen: %+v", l)
	}
	if got := l.SuggestURL(); got != "https://pdh.taildf6b.ts.net" {
		t.Errorf("Vorschlag: %q", got)
	}

	// nicht angemeldet, serve ohne https
	fakeTailscale(t, map[string]string{"status --json": `{"BackendState":"NeedsLogin","Self":{"DNSName":""}}`, "serve status --json": `{}`}, nil)
	l = readTailnetLocal(context.Background())
	if l.LoggedIn || l.ServeHTTPS || !l.ServeKnown || l.SuggestURL() != "" || l.StateText("de") != "nicht angemeldet" {
		t.Errorf("nicht angemeldet falsch: %+v", l)
	}

	// kein Tailscale installiert
	fakeTailscale(t, nil, errTailscaleMissing)
	if l = readTailnetLocal(context.Background()); l.Installed || l.Readable {
		t.Errorf("ohne Tailscale: %+v", l)
	}

	// Aufruf scheitert (Dienst läuft nicht), unlesbare Ausgabe
	fakeTailscale(t, nil, errors.New("exit 1"))
	if l = readTailnetLocal(context.Background()); !l.Installed || l.Readable {
		t.Errorf("Fehler: %+v", l)
	}
	fakeTailscale(t, map[string]string{"status --json": "kein json"}, nil)
	if l = readTailnetLocal(context.Background()); !l.Installed || l.Readable {
		t.Errorf("Unsinn: %+v", l)
	}
}

// Es werden nur die zwei lesenden Aufrufe gemacht – nie anmelden, nie ändern.
func TestTailnetOnlyReadingCalls(t *testing.T) {
	var calls []string
	old := tailnetRunner
	tailnetRunner = func(ctx context.Context, args ...string) ([]byte, error) {
		calls = append(calls, strings.Join(args, " "))
		return []byte(`{"BackendState":"Running"}`), nil
	}
	t.Cleanup(func() { tailnetRunner = old })
	readTailnetLocal(context.Background())
	for _, c := range calls {
		if c != "status --json" && c != "serve status --json" {
			t.Errorf("unerlaubter Aufruf: tailscale %s", c)
		}
	}
	if len(calls) != 2 {
		t.Errorf("Aufrufe: %v", calls)
	}
}

func TestTailnetPageRendered(t *testing.T) {
	tmpl := loadTestTemplates(t)
	local := tailnetLocal{Installed: true, Readable: true, LoggedIn: true, State: "Running", Name: "pdh.t-1.ts.net", Addrs: []string{"100.64.0.5"}, ServeKnown: true, ServeHTTPS: true}
	d := tailnetPageData{BaseData: BaseData{CanDataNet: true}, Local: local, Lang: "de", CanNames: true, CanTerms: true,
		Servers:  []tailnetServerView{{Name: "pdh", Self: true}, {Name: "pdh-server", Value: "https://x.t-1.ts.net"}},
		CardMode: cardModeView{State: "Z", Lang: "de"},
		Terminals: []pdhTerminalView{{Name: "Presse 2", Online: true, Route: "Tailnet", Link: "/users/1"},
			{Name: "Lager", Route: "LAN", TailnetHint: true, Link: "/users/2"}}}
	out := renderPage(t, tmpl, "tailnet", d)
	for _, want := range []string{"Dieser Server im Tailnet", "pdh.t-1.ts.net", "100.64.0.5", `action="/core/settings/terminal/tailnet"`,
		`name="tailnet.pdh"`, `name="tailnet.pdh-server"`, `name="back" value="tailnet"`, "übernehmen", "https://pdh.t-1.ts.net",
		"Presse 2", "Weg Tailnet", "Weg LAN", "Seit über 3 Tagen nur über das Firmennetz", `href="/datanet"`} {
		if !strings.Contains(out, want) {
			t.Errorf("Seite enthält %q nicht", want)
		}
	}
	// ohne Recht zum Ändern: keine Felder; ohne hmi.manage: keine Terminal-Daten
	d.CanNames, d.CanTerms = false, false
	out = renderPage(t, tmpl, "tailnet", d)
	if strings.Contains(out, `name="tailnet.`) || strings.Contains(out, "Presse 2") || strings.Contains(out, "Weg LAN") {
		t.Error("Felder oder Terminals ohne Recht sichtbar")
	}
	if !strings.Contains(out, "x.t-1.ts.net") {
		t.Error("Namen sollen ohne Änderungsrecht lesbar bleiben")
	}
	// Tailscale fehlt / nicht lesbar
	out = renderPage(t, tmpl, "tailnet", tailnetPageData{Lang: "de", CardMode: cardModeView{State: "Z", Lang: "de"}})
	if !strings.Contains(out, "nicht installiert") {
		t.Error("Hinweis ‚nicht installiert‘ fehlt")
	}
	out = renderPage(t, tmpl, "tailnet", tailnetPageData{Lang: "de", Local: tailnetLocal{Installed: true}, CardMode: cardModeView{State: "Z", Lang: "de"}})
	if !strings.Contains(out, "gerade nicht lesbar") {
		t.Error("Hinweis ‚nicht lesbar‘ fehlt")
	}
}

func TestTailnetBackIsFixed(t *testing.T) {
	// Die Rückleitung führt nur auf die eigene Seite und nimmt nie Freitext aus der Adresse.
	for _, u := range []string{tailnetBackURL("names", ""), tailnetBackURL("", "invalid"), tailnetCardBackURL("card-on", ""), tailnetCardBackURL("", "card-none")} {
		if !strings.HasPrefix(u, "/admin/network/tailnet") {
			t.Errorf("Ziel %q", u)
		}
	}
	if tailnetMessage("<script>") != "" || tailnetMessage("invalid") == "" {
		t.Error("tailnetMessage übernimmt Freitext oder kennt den Schlüssel nicht")
	}
	r := httptest.NewRequest(http.MethodPost, "/admin/network/card-mode", strings.NewReader("on=0&back=tailnet"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if !wantsTailnetBack(r) {
		t.Error("back=tailnet nicht erkannt")
	}
	r = httptest.NewRequest(http.MethodPost, "/admin/network/card-mode", strings.NewReader("on=0&back=http://evil.example"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if wantsTailnetBack(r) {
		t.Error("fremdes Ziel als Rückleitung akzeptiert")
	}
}

func TestTailnetErrKey(t *testing.T) {
	for err, want := range map[error]string{errTailnetURL: "invalid", errTailnetUnknownState: "unknown", errTailnetContradiction: "contra", errTailnetSave: "save", errors.New("x"): "server"} {
		if got := tailnetErrKey(err); got != want {
			t.Errorf("%v -> %s, erwartet %s", err, got, want)
		}
	}
}
