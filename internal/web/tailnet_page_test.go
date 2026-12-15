package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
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
	var mu sync.Mutex
	var calls []string
	old := tailnetRunner
	tailnetRunner = func(ctx context.Context, args ...string) ([]byte, error) {
		mu.Lock()
		calls = append(calls, strings.Join(args, " "))
		mu.Unlock()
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
	fakeTailscale(t, map[string]string{"status --json --peers=false": `{"BackendState":"NeedsMachineAuth","Self":{"DNSName":"pdh.x.ts.net."}}`, "serve status --json": serve}, nil)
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
	var n atomic.Int32
	old := tailnetRunner
	tailnetRunner = func(ctx context.Context, args ...string) ([]byte, error) {
		n.Add(1)
		return []byte(`{"BackendState":"Running"}`), nil
	}
	t.Cleanup(func() { tailnetRunner = old; resetTailnetCache() })
	resetTailnetCache()
	tailnetLocalCached(context.Background())
	tailnetLocalCached(context.Background())
	if n.Load() != 2 { // ein Abruf = zwei Aufrufe, der zweite kommt aus dem Zwischenspeicher
		t.Errorf("Aufrufe: %d", n.Load())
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

// Gleichzeitige Abrufe innerhalb der Frist: genau ein Aufruf je Befehl (singleflight, 15 s Zwischenspeicher).
func TestTailnetConcurrentSingleCall(t *testing.T) {
	var mu sync.Mutex
	calls := map[string]int{}
	old := tailnetRunner
	tailnetRunner = func(ctx context.Context, args ...string) ([]byte, error) {
		mu.Lock()
		calls[strings.Join(args, " ")]++
		mu.Unlock()
		time.Sleep(50 * time.Millisecond)
		return []byte(`{"BackendState":"Running"}`), nil
	}
	t.Cleanup(func() { tailnetRunner = old; resetTailnetCache() })
	resetTailnetCache()
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); tailnetLocalCached(context.Background()) }()
	}
	wg.Wait()
	tailnetLocalCached(context.Background()) // noch in der Frist
	mu.Lock()
	defer mu.Unlock()
	if len(calls) != 2 || calls["status --json --peers=false"] != 1 || calls["serve status --json"] != 1 {
		t.Errorf("Aufrufe: %v", calls)
	}
}

// Kein Eintrag für den eigenen Namen: nie auf einen fremden Host ausweichen, auch wenn dessen Root auf den PDH-Port zeigt.
func TestTailnetServeForeignHostNotUsed(t *testing.T) {
	raw := []byte(`{"TCP":{"443":{"HTTPS":true}},"Web":{"fremd.ts.net:443":{"Handlers":{"/":{"Proxy":"http://127.0.0.1:8090"}}}}}`)
	var l tailnetLocal
	parseTailnetServe(raw, "8090", "pdh.ts.net", &l)
	if l.ServeToPDH || l.ServeProxy != "" || !l.ServeNoEntry || len(l.ServeOthers) != 1 || l.ServeOthers[0] != "fremd.ts.net" {
		t.Fatalf("%+v", l)
	}
	l.LoggedIn = true
	l.Readable, l.Installed, l.ServeKnown = true, true, true
	out := renderPage(t, loadTestTemplates(t), "tailnet", tailnetPageData{Lang: "de", CanNet: true, Local: l, CardMode: cardModeView{Lang: "de"}})
	for _, want := range []string{"kein Serve-Eintrag für diesen Server", "fremd.ts.net", "zeigt nicht auf dieses PDH"} {
		if !strings.Contains(out, want) {
			t.Errorf("Seite enthält %q nicht", want)
		}
	}
}

func TestTailnetFunnelNamesPorts(t *testing.T) {
	var l tailnetLocal
	parseTailnetServe([]byte(`{"TCP":{"8443":{"HTTPS":true}},"Web":{"pdh.ts.net:8443":{"Handlers":{"/":{"Proxy":"http://127.0.0.1:8090"}}}},"AllowFunnel":{"pdh.ts.net:8443":true,"pdh.ts.net:443":false}}`), "8090", "pdh.ts.net", &l)
	if !l.Funnel || len(l.FunnelPorts) != 1 || l.FunnelPorts[0] != "8443" {
		t.Fatalf("%+v", l)
	}
	l.Readable, l.Installed, l.LoggedIn = true, true, true
	out := renderPage(t, loadTestTemplates(t), "tailnet", tailnetPageData{Lang: "de", CanNet: true, Local: l, CardMode: cardModeView{Lang: "de"}})
	if !strings.Contains(out, "tailscale funnel --https=8443 off") || strings.Contains(out, "--https=443 off") || strings.Contains(out, "tailscale funnel status") {
		t.Error("Abschaltbefehl nennt nicht den betroffenen Port")
	}
}

func TestTailnetProxyShowsNoSecrets(t *testing.T) {
	var l tailnetLocal
	parseTailnetServe([]byte(`{"TCP":{"443":{"HTTPS":true}},"Web":{"pdh.ts.net:443":{"Handlers":{"/":{"Proxy":"http://user:pw@127.0.0.1:8090/x?token=abc"}}}}}`), "8090", "pdh.ts.net", &l)
	if l.ServeProxy != "http://127.0.0.1:8090" || !l.ServeToPDH {
		t.Fatalf("%q %v", l.ServeProxy, l.ServeToPDH)
	}
	for _, bad := range []string{"user", "pw", "token", "/x"} {
		if strings.Contains(l.ServeProxy, bad) {
			t.Errorf("Anzeige enthält %q", bad)
		}
	}
}
// Vordergrund-Sitzung (ohne --bg): https, Ziel und Funnel stehen unter „Foreground“.
func TestTailnetServeForeground(t *testing.T) {
	raw := []byte(`{"Foreground":{"sess1":{"TCP":{"443":{"HTTPS":true}},"Web":{"pdh.ts.net:443":{"Handlers":{"/":{"Proxy":"http://localhost:8090"}}}},"AllowFunnel":{"pdh.ts.net:443":true}}}}`)
	var l tailnetLocal
	parseTailnetServe(raw, "8090", "pdh.ts.net", &l)
	if !l.ServeHTTPS || !l.ServeToPDH || l.ServeNoEntry || !l.Funnel || len(l.FunnelPorts) != 1 {
		t.Fatalf("%+v", l)
	}
	// Vordergrund: kein erfundener Befehl, sondern der Hinweis auf „funnel status“
	if len(l.FunnelCmdPorts) != 0 || !l.FunnelOther {
		t.Errorf("Vordergrund darf keinen genauen Befehl bekommen: %+v", l)
	}
	l.Readable, l.Installed, l.LoggedIn = true, true, true
	out := renderPage(t, loadTestTemplates(t), "tailnet", tailnetPageData{Lang: "de", CanNet: true, Local: l, CardMode: cardModeView{Lang: "de"}})
	if strings.Contains(out, "tailscale funnel --https=") || !strings.Contains(out, "tailscale funnel status") {
		t.Error("Hinweis auf „tailscale funnel status“ fehlt oder Befehl erfunden")
	}
}

// TCP-Weiterleitung und eigener Pfad: nie ein genauer Abschaltbefehl.
func TestTailnetFunnelNoInventedCommand(t *testing.T) {
	for name, raw := range map[string]string{
		"TCP":  `{"TCP":{"8443":{"TCPForward":"127.0.0.1:22"}},"AllowFunnel":{"pdh.ts.net:8443":true}}`,
		"Pfad": `{"TCP":{"8443":{"HTTPS":true}},"Web":{"pdh.ts.net:8443":{"Handlers":{"/pfad":{"Proxy":"http://127.0.0.1:8090"}}}},"AllowFunnel":{"pdh.ts.net:8443":true}}`,
	} {
		var l tailnetLocal
		parseTailnetServe([]byte(raw), "8090", "pdh.ts.net", &l)
		if !l.Funnel || len(l.FunnelCmdPorts) != 0 || !l.FunnelOther {
			t.Errorf("%s: %+v", name, l)
		}
		l.Readable, l.Installed, l.LoggedIn = true, true, true
		out := renderPage(t, loadTestTemplates(t), "tailnet", tailnetPageData{Lang: "de", CanNet: true, Local: l, CardMode: cardModeView{Lang: "de"}})
		if strings.Contains(out, "tailscale funnel --https=") || !strings.Contains(out, "tailscale funnel status") {
			t.Errorf("%s: erfundener Befehl oder Hinweis fehlt", name)
		}
	}
}

// Der Rückfall ohne --peers=false teilt sich die Frist mit dem ersten Aufruf.
func TestTailnetFallbackSharesDeadline(t *testing.T) {
	oldT, oldR := tailnetCmdTimeout, tailnetRunner
	tailnetCmdTimeout = 400 * time.Millisecond
	tailnetRunner = func(ctx context.Context, args ...string) ([]byte, error) {
		switch strings.Join(args, " ") {
		case "status --json --peers=false":
			time.Sleep(250 * time.Millisecond)
			return nil, errors.New("flag provided but not defined: -peers")
		case "status --json":
			<-ctx.Done() // hängt, bis die gemeinsame Frist abläuft
			return nil, errors.New("timeout")
		}
		return []byte(`{}`), nil
	}
	t.Cleanup(func() { tailnetCmdTimeout, tailnetRunner = oldT, oldR })
	start := time.Now()
	l := readTailnetLocal(context.Background())
	if d := time.Since(start); d > 700*time.Millisecond {
		t.Errorf("Rückfall dauerte %v, mehr als die gemeinsame Frist", d)
	}
	if l.Readable {
		t.Error("hängender Rückfall darf nicht lesbar sein")
	}
}
// Fehler bei `tailscale status` verwirft die Serve-Auswertung nicht: Funnel-Warnung samt Statusfehler.
func TestTailnetServeSurvivesStatusError(t *testing.T) {
	serve := `{"TCP":{"8443":{"HTTPS":true}},"Web":{"pdh.ts.net:8443":{"Handlers":{"/":{"Proxy":"http://127.0.0.1:8090"}}}},"AllowFunnel":{"pdh.ts.net:8443":true}}`
	fakeTailscale(t, map[string]string{"serve status --json": serve}, nil) // status fehlt: Fehler
	l := readTailnetLocal(context.Background())
	if l.Readable || !l.Funnel || len(l.FunnelPorts) != 1 || l.Problem == tnOK {
		t.Fatalf("%+v", l)
	}
	if len(l.FunnelCmdPorts) != 0 { // ohne bekannten Namen kein genauer Befehl
		t.Errorf("Befehl ohne bekannten Namen: %+v", l)
	}
	out := renderPage(t, loadTestTemplates(t), "tailnet", tailnetPageData{Lang: "de", CanNet: true, Local: l, CardMode: cardModeView{Lang: "de"}})
	if !strings.Contains(out, "öffentlich im Internet erreichbar") || !strings.Contains(out, "gerade nicht lesbar") {
		t.Error("Funnel-Warnung oder Statusfehler fehlt")
	}
}

// Wie in Tailscale (FindWeb) gilt für denselben Host und Port zuerst der Vordergrund.
func TestTailnetServeForegroundWinsOverBackground(t *testing.T) {
	raw := []byte(`{"TCP":{"443":{"HTTPS":true}},"Web":{"pdh.ts.net:443":{"Handlers":{"/":{"Proxy":"http://127.0.0.1:8090"}}}},` +
		`"Foreground":{"s":{"TCP":{"443":{"HTTPS":true}},"Web":{"pdh.ts.net:443":{"Handlers":{"/":{"Proxy":"http://127.0.0.1:3000"}}}}}}}`)
	var l tailnetLocal
	parseTailnetServe(raw, "8090", "pdh.ts.net", &l)
	if l.ServeToPDH || l.ServeProxy != "http://127.0.0.1:3000" {
		t.Fatalf("Vordergrund muss gelten: %+v", l)
	}
	// umgekehrt: nur im Hintergrund auf das PDH
	var l2 tailnetLocal
	parseTailnetServe([]byte(`{"Web":{"pdh.ts.net:443":{"Handlers":{"/":{"Proxy":"http://127.0.0.1:8090"}}}}}`), "8090", "pdh.ts.net", &l2)
	if !l2.ServeToPDH {
		t.Errorf("%+v", l2)
	}
}

// Genauer Abschaltbefehl nur, wenn der Host des Funnel-Eintrags der aktuelle Name des Knotens ist
// (ohne Punkt am Ende, ohne Groß-/Kleinschreibung).
func TestTailnetFunnelCommandOnlyForCurrentName(t *testing.T) {
	mk := func(host string) string {
		return `{"TCP":{"8443":{"HTTPS":true}},"Web":{"` + host + `:8443":{"Handlers":{"/":{"Proxy":"http://127.0.0.1:8090"}}}},"AllowFunnel":{"` + host + `:8443":true}}`
	}
	for host, wantCmd := range map[string]bool{"pdh.ts.net": true, "PDH.ts.net.": true, "alt.ts.net": false, "fremd.example.com": false} {
		var l tailnetLocal
		parseTailnetServe([]byte(mk(host)), "8090", "pdh.ts.net", &l)
		if got := len(l.FunnelCmdPorts) == 1; got != wantCmd || l.FunnelOther == wantCmd || !l.Funnel {
			t.Errorf("%s: Befehl %v statt %v (%+v)", host, got, wantCmd, l)
		}
	}
}

// Eine Vordergrund-TCP-Weiterleitung auf 443 überdeckt den https-Eintrag im Hintergrund:
// weder „https“ noch „dieses PDH“ gelten für diesen Port.
func TestTailnetServeForegroundTCPForwardOn443(t *testing.T) {
	raw := []byte(`{"TCP":{"443":{"HTTPS":true}},"Web":{"pdh.ts.net:443":{"Handlers":{"/":{"Proxy":"http://127.0.0.1:8090"}}}},` +
		`"Foreground":{"s":{"TCP":{"443":{"TCPForward":"127.0.0.1:9000"}}}}}`)
	var l tailnetLocal
	parseTailnetServe(raw, "8090", "pdh.ts.net", &l)
	if l.ServeHTTPS || l.ServeToPDH || l.ServeProxy != "" || !l.ServeNoEntry {
		t.Fatalf("TCP-Weiterleitung im Vordergrund muss https und PDH abschalten: %+v", l)
	}
	// ohne Vordergrund bleibt alles wie gehabt
	var l2 tailnetLocal
	parseTailnetServe([]byte(`{"TCP":{"443":{"HTTPS":true}},"Web":{"pdh.ts.net:443":{"Handlers":{"/":{"Proxy":"http://127.0.0.1:8090"}}}}}`), "8090", "pdh.ts.net", &l2)
	if !l2.ServeHTTPS || !l2.ServeToPDH {
		t.Errorf("%+v", l2)
	}
}

// Der Abschaltbefehl nennt, dass „off“ bei einer Freigabe auf das PDH auch den Terminalzugang entfernt,
// samt Befehl zum Wiederherstellen mit dem PDH-Port.
func TestTailnetFunnelRestoreHint(t *testing.T) {
	raw := []byte(`{"TCP":{"443":{"HTTPS":true}},"Web":{"pdh.ts.net:443":{"Handlers":{"/":{"Proxy":"http://127.0.0.1:8090"}}}},"AllowFunnel":{"pdh.ts.net:443":true}}`)
	l := tailnetLocal{Installed: true, Readable: true, LoggedIn: true, Name: "pdh.ts.net", PDHPort: "8090"}
	parseTailnetServe(raw, "8090", "pdh.ts.net", &l)
	tmpl := loadTestTemplates(t)
	out := renderPage(t, tmpl, "tailnet", tailnetPageData{Lang: "de", CanNet: true, Local: l, CardMode: cardModeView{Lang: "de"}})
	for _, want := range []string{"tailscale funnel --https=443 off", "auch den privaten Zugang der Terminals", "tailscale serve --bg --https=443 http://127.0.0.1:8090"} {
		if !strings.Contains(out, want) {
			t.Errorf("Seite enthält %q nicht", want)
		}
	}
	// zeigt die Freigabe nicht auf das PDH, entfällt der Hinweis
	l2 := tailnetLocal{Installed: true, Readable: true, LoggedIn: true, Name: "pdh.ts.net", PDHPort: "8090"}
	parseTailnetServe([]byte(`{"TCP":{"443":{"HTTPS":true}},"Web":{"pdh.ts.net:443":{"Handlers":{"/":{"Proxy":"http://127.0.0.1:3000"}}}},"AllowFunnel":{"pdh.ts.net:443":true}}`), "8090", "pdh.ts.net", &l2)
	out = renderPage(t, tmpl, "tailnet", tailnetPageData{Lang: "de", CanNet: true, Local: l2, CardMode: cardModeView{Lang: "de"}})
	if strings.Contains(out, "tailscale serve --bg") {
		t.Error("Wiederherstellungsbefehl darf ohne PDH-Ziel nicht erscheinen")
	}
}

// Der Wiederherstellungshinweis gehört zur selben Freigabe wie der Abschaltbefehl (eigener Port).
func TestTailnetFunnelRestoreHintPerPort(t *testing.T) {
	tmpl := loadTestTemplates(t)
	render := func(raw string) string {
		l := tailnetLocal{Installed: true, Readable: true, LoggedIn: true, Name: "pdh.ts.net", PDHPort: "8090"}
		parseTailnetServe([]byte(raw), "8090", "pdh.ts.net", &l)
		return renderPage(t, tmpl, "tailnet", tailnetPageData{Lang: "de", CanNet: true, Local: l, CardMode: cardModeView{Lang: "de"}})
	}
	// PDH privat auf 443, Funnel eines anderen Dienstes auf 8443: kein Hinweis
	out := render(`{"TCP":{"443":{"HTTPS":true},"8443":{"HTTPS":true}},"Web":{` +
		`"pdh.ts.net:443":{"Handlers":{"/":{"Proxy":"http://127.0.0.1:8090"}}},` +
		`"pdh.ts.net:8443":{"Handlers":{"/":{"Proxy":"http://127.0.0.1:3000"}}}},"AllowFunnel":{"pdh.ts.net:8443":true}}`)
	if !strings.Contains(out, "tailscale funnel --https=8443 off") || strings.Contains(out, "tailscale serve --bg") {
		t.Errorf("kein Hinweis erwartet bei Funnel auf fremdem Dienst")
	}
	// Funnel auf 8443 zeigt auf das PDH, 443 auf einen anderen Dienst: Hinweis mit Port 8443
	out = render(`{"TCP":{"443":{"HTTPS":true},"8443":{"HTTPS":true}},"Web":{` +
		`"pdh.ts.net:443":{"Handlers":{"/":{"Proxy":"http://127.0.0.1:3000"}}},` +
		`"pdh.ts.net:8443":{"Handlers":{"/":{"Proxy":"http://127.0.0.1:8090"}}}},"AllowFunnel":{"pdh.ts.net:8443":true}}`)
	if !strings.Contains(out, "tailscale serve --bg --https=8443 http://127.0.0.1:8090") || strings.Contains(out, "--https=443 http") {
		t.Errorf("Hinweis mit Port 8443 erwartet")
	}
}

// Quelltext-Wächter: In cmd/server/main.go hängt die Spiegelsperre vor dem Einhängen der Web-Routen,
// damit sie vor den beiden alten POST-Routen der Seite Tailnet greift.
func TestMirrorMiddlewareBeforeWebRoutes(t *testing.T) {
	b, err := os.ReadFile("../../cmd/server/main.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	use := strings.Index(src, "r.Use(webHandler.MirrorMiddleware)")
	mount := strings.Index(src, `r.Mount("/", webHandler.Routes())`)
	if use < 0 || mount < 0 || use > mount {
		t.Fatalf("MirrorMiddleware (%d) muss vor dem Einhängen der Web-Routen (%d) stehen", use, mount)
	}
}
