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
	fakeTailscale(t, map[string]string{"status --json --peers=false": status, "serve status --json": serve}, nil)
	l := readTailnetLocal(context.Background())
	if !l.Installed || !l.Readable || !l.LoggedIn || l.Name != "pdh.taildf6b.ts.net" || len(l.Addrs) != 2 || !l.ServeKnown || !l.ServeHTTPS {
		t.Fatalf("falsch gelesen: %+v", l)
	}
	if got := l.SuggestURL(); got != "https://pdh.taildf6b.ts.net" {
		t.Errorf("Vorschlag: %q", got)
	}

	// nicht angemeldet, serve ohne https
	fakeTailscale(t, map[string]string{"status --json --peers=false": `{"BackendState":"NeedsLogin","Self":{"DNSName":""}}`, "serve status --json": `{}`}, nil)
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
	fakeTailscale(t, map[string]string{"status --json --peers=false": "kein json"}, nil)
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
		if c != "status --json --peers=false" && c != "serve status --json" {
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
	d := tailnetPageData{BaseData: BaseData{CanDataNet: true}, Local: local, Lang: "de", CanNet: true, CanNames: true, CanTerms: true,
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
	out = renderPage(t, tmpl, "tailnet", tailnetPageData{Lang: "de", CanNet: true, Local: tailnetLocal{Problem: tnMissing}, CardMode: cardModeView{State: "Z", Lang: "de"}})
	if !strings.Contains(out, "nicht installiert") {
		t.Error("Hinweis ‚nicht installiert‘ fehlt")
	}
	out = renderPage(t, tmpl, "tailnet", tailnetPageData{Lang: "de", CanNet: true, Local: tailnetLocal{Installed: true, Problem: tnUnknown}, CardMode: cardModeView{State: "Z", Lang: "de"}})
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
	if tailnetMessage("de", "<script>") != "" || tailnetMessage("de", "invalid") == "" {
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

func TestTailnetServeTargetAndFunnel(t *testing.T) {
	for proxy, want := range map[string]bool{
		"http://localhost:8090": true, "http://127.0.0.1:8090": true, "http://[::1]:8090": true,
		"http://localhost:9999": false, "http://10.0.0.5:8090": false, "http://example.com:8090": false, "": false, "kaputt": false,
	} {
		if got := serveTargetIsPDH(proxy, "8090"); got != want {
			t.Errorf("%q: %v, erwartet %v", proxy, got, want)
		}
	}
	serve := `{"TCP":{"443":{"HTTPS":true}},"Web":{"pdh.x.ts.net:443":{"Handlers":{"/":{"Proxy":"http://127.0.0.1:3000"}}}},"AllowFunnel":{"pdh.x.ts.net:443":true}}`
	fakeTailscale(t, map[string]string{"status --json --peers=false": `{"BackendState":"NeedsMachineAuth","Self":{"DNSName":"a.ts.net."}}`, "serve status --json": serve}, nil)
	l := readTailnetLocal(context.Background())
	if l.ServeProxy != "http://127.0.0.1:3000" || l.ServeToPDH || !l.Funnel || l.LoggedIn {
		t.Errorf("serve/funnel: %+v", l)
	}
	if got := l.StateText("de"); got != "wartet auf Freigabe in der Tailscale-Verwaltung" {
		t.Errorf("Zustand: %q", got)
	}
	out := renderPage(t, loadTestTemplates(t), "tailnet", tailnetPageData{Lang: "de", CanNet: true, Local: l, CardMode: cardModeView{Lang: "de"}})
	l.LoggedIn = true
	out += renderPage(t, loadTestTemplates(t), "tailnet", tailnetPageData{Lang: "de", CanNet: true, Local: l, CardMode: cardModeView{Lang: "de"}})
	for _, want := range []string{"öffentlich im Internet erreichbar", "nicht dieses PDH", "wartet auf Freigabe"} {
		if !strings.Contains(out, want) {
			t.Errorf("Seite enthält %q nicht", want)
		}
	}
	if strings.Contains(out, "Ohne „tailscale serve“ für https") {
		t.Error("Serve-Hinweis darf ohne Anmeldung nicht erscheinen")
	}
}

func TestClassifyTailnetErr(t *testing.T) {
	for err, want := range map[error]tailnetProblem{
		errTailscaleMissing: tnMissing,
		errors.New("Access denied: status access denied | exit status 1"):                tnDenied,
		errors.New("failed to connect to local tailscaled | exit status 1"):               tnDown,
		errors.New("timeout"):                                                              tnDown,
		errors.New("irgendwas"):                                                            tnUnknown,
	} {
		if got := classifyTailnetErr(err); got != want {
			t.Errorf("%v: %v, erwartet %v", err, got, want)
		}
	}
}

func TestTailnetEnvIsSlim(t *testing.T) {
	t.Setenv("PDH_SECRET_X", "geheim")
	for _, kv := range tailnetEnv() {
		if strings.Contains(kv, "PDH_SECRET_X") || strings.Contains(kv, "geheim") {
			t.Fatalf("Umgebung des PDH weitergereicht: %s", kv)
		}
	}
	if len(tailnetEnv()) != 3 {
		t.Errorf("Umgebung: %v", tailnetEnv())
	}
}

func TestTailnetLocalCached(t *testing.T) {
	var n int
	old := tailnetRunner
	tailnetRunner = func(ctx context.Context, args ...string) ([]byte, error) {
		n++
		return []byte(`{"BackendState":"Running"}`), nil
	}
	t.Cleanup(func() { tailnetRunner = old; resetTailnetCache() })
	resetTailnetCache()
	tailnetLocalCached(context.Background())
	tailnetLocalCached(context.Background())
	if n != 2 { // ein Abruf = zwei Aufrufe, der zweite kommt aus dem Zwischenspeicher
		t.Errorf("Aufrufe: %d", n)
	}
}

func TestTailnetPageMirrorReadOnly(t *testing.T) {
	d := tailnetPageData{BaseData: BaseData{Mirror: &MirrorBanner{}}, Lang: "de", CanNet: true, CanNames: true,
		Local:    tailnetLocal{Installed: true, Readable: true, LoggedIn: true, State: "Running"},
		Servers:  []tailnetServerView{{Name: "pdh", Self: true, Value: "https://x.t-1.ts.net"}},
		CardMode: cardModeView{State: "Z", Lang: "de", CanSet: true, CanOn: true}}
	out := renderPage(t, loadTestTemplates(t), "tailnet", d)
	if strings.Contains(out, `name="tailnet.`) || strings.Contains(out, `action="/admin/network/card-mode"`) {
		t.Error("am Spiegel dürfen keine Formulare erscheinen")
	}
	if !strings.Contains(out, "Am aktiven Server ändern") || !strings.Contains(out, "x.t-1.ts.net") {
		t.Error("Hinweis oder Namen fehlen am Spiegel")
	}
	if !strings.Contains(out, "angemeldet") {
		t.Error("Zustand muss am Spiegel sichtbar bleiben")
	}
}

func TestParseTailnetServePicksOwnName(t *testing.T) {
	raw := []byte(`{"TCP":{"443":{"HTTPS":true}},"Web":{"a.ts.net:443":{"Handlers":{"/":{"Proxy":"http://localhost:1"}}},"pdh.ts.net:443":{"Handlers":{"/":{"Proxy":"http://localhost:8090"}}},"pdh.ts.net:8443":{"Handlers":{"/":{"Proxy":"http://localhost:2"}}}},"AllowFunnel":{"pdh.ts.net:8443":true}}`)
	for i := 0; i < 20; i++ { // nie vom Zufall der Map abhängig
		var l tailnetLocal
		parseTailnetServe(raw, "8090", "pdh.ts.net", &l)
		if l.ServeProxy != "http://localhost:8090" || !l.ServeToPDH || !l.Funnel {
			t.Fatalf("%+v", l)
		}
	}
	// kein Handler für den eigenen Namen: kein Ziel, https grün wäre trügerisch -> ServeToPDH false
	var l tailnetLocal
	parseTailnetServe([]byte(`{"TCP":{"443":{"HTTPS":true}},"Web":{}}`), "8090", "pdh.ts.net", &l)
	if !l.ServeHTTPS || l.ServeToPDH || l.ServeProxy != "" {
		t.Errorf("%+v", l)
	}
}

func TestFlagRejected(t *testing.T) {
	if !flagRejected(errors.New("flag provided but not defined: -peers | exit status 2")) || flagRejected(errors.New("timeout")) {
		t.Error("flagRejected")
	}
}

func TestTailnetCardTerminalsOnlyWithRight(t *testing.T) {
	cm := cardModeView{State: "Z", Lang: "de", CanSet: true, Other: []tailnetTerminal{{Name: "Geheim-Terminal"}}}
	d := tailnetPageData{Lang: "de", CanNet: true, CanTerms: false, Local: tailnetLocal{Problem: tnMissing}, CardMode: cm}
	if out := renderPage(t, loadTestTemplates(t), "tailnet", d); strings.Contains(out, "Geheim-Terminal") {
		t.Error("Terminalname ohne hmi.manage sichtbar")
	}
	d.CanTerms = true
	if out := renderPage(t, loadTestTemplates(t), "tailnet", d); !strings.Contains(out, "Geheim-Terminal") {
		t.Error("Terminalname mit hmi.manage fehlt")
	}
}
