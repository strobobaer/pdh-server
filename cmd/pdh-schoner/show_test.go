package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pdh/internal/schoner"
)

func TestInputWatch(t *testing.T) {
	w := newInputWatch(100, point{500, 500})
	if end, _ := w.step(100, point{500, 500}); end {
		t.Fatal("ohne Eingabe beendet")
	}
	if end, _ := w.step(110, point{503, 502}); end {
		t.Fatal("Zittern der Maus beendet")
	}
	if end, why := w.step(120, point{503, 502}); !end || why == "" {
		t.Fatal("Taste ohne Bewegung nicht erkannt")
	}
	w = newInputWatch(100, point{500, 500})
	if end, _ := w.step(110, point{507, 505}); !end {
		t.Fatal("Bewegung über 10 px nicht erkannt")
	}
}

func TestStartState(t *testing.T) {
	cases := []struct {
		secret bool
		err    error
		want   screenState
	}{
		{false, nil, stateNotPaired}, {true, nil, stateShow}, {true, errOffline, stateOffline},
		{true, errOutside, stateOutside}, {true, errRevoked, stateRevoked}, {true, errDisabled, stateDisabled},
		{true, errMirror, stateOffline},
	}
	for _, c := range cases {
		if got := startState(c.secret, c.err); got != c.want {
			t.Errorf("%v/%v: %v, want %v", c.secret, c.err, got, c.want)
		}
	}
	for s := stateShow; s <= stateNoWebView; s++ {
		h := fallbackHTML(s, "de")
		if strings.Contains(h, "http://") || strings.Contains(h, "https://") || strings.Contains(h, "<script src") {
			t.Errorf("Ersatzseite %d lädt von außen", s)
		}
	}
}

// Die Ersatzseite nennt den Zustand, hat eine Uhr ohne Netz und setzt Texte nur maskiert ein.
func TestFallbackHTMLContent(t *testing.T) {
	h := fallbackHTML(stateOffline, "de")
	for _, want := range []string{"PDH nicht erreichbar", "Neuer Versuch in 60 s", `id="uhr"`, "setInterval", `lang="de"`, "default-src 'none'"} {
		if !strings.Contains(h, want) {
			t.Errorf("Ersatzseite ohne %q", want)
		}
	}
	if strings.Contains(h, "{{") {
		t.Error("Platzhalter nicht ersetzt")
	}
	if en := fallbackHTML(stateRevoked, "en"); !strings.Contains(en, `lang="en"`) || strings.Contains(en, "gekoppelt") {
		t.Error("englische Ersatzseite enthält deutschen Text")
	}
	if !strings.Contains(fallbackHTML(stateRevoked, "de"), "Gerät nicht mehr gekoppelt") {
		t.Error("Text für gesperrte Geräte fehlt")
	}
	if !strings.Contains(fallbackHTML(stateNoWebView, "de"), "WebView2 fehlt") {
		t.Error("Text für fehlendes WebView2 fehlt")
	}
	// unbekannte Sprache → Englisch, Sprachkennung nie ungeprüft in die Seite
	if x := fallbackHTML(stateOffline, `"><script>`); strings.Contains(x, "<script>\"") || !strings.Contains(x, `lang="en"`) {
		t.Error("Sprachkennung ungeprüft übernommen")
	}
}

func TestUILang(t *testing.T) {
	for id, want := range map[uint16]string{0x0407: "de", 0x0C07: "de", 0x0807: "de", 0x0409: "en", 0x040C: "en", 0: "en"} {
		if got := langFromLangID(id); got != want {
			t.Errorf("%04x: %s, want %s", id, got, want)
		}
	}
}

// Navigationen und Teilressourcen werden getrennt geprüft: die leere Seite und die eigene Ersatzseite
// (NavigateToString) sind als Navigation erlaubt, als Ressource nie.
func TestNavAllowed(t *testing.T) {
	a, err := newAllowList("https://pdh.example", []string{"https://grafana.example/d/"}, false)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		uri               string
		frame, expectHTML bool
		want              bool
	}{
		{"https://pdh.example/schoner?pc=1", false, false, true},
		{"https://pdh.example/tickets", false, false, false},
		{"https://pdh.example/schoner/pc/anmelden", false, false, false},
		{"about:blank", false, false, true},
		{"about:blank", true, false, true},
		{"about:srcdoc", true, false, true},
		{"about:srcdoc", false, false, false},
		{"data:text/html;charset=utf-8;base64,PGI+", false, true, true},
		{"data:text/html;charset=utf-8;base64,PGI+", false, false, false},
		{"data:text/html;charset=utf-8;base64,PGI+", true, true, false},
		{"javascript:alert(1)", false, true, false},
		{"blob:https://pdh.example/0a1b", false, false, false},
		{"mailto:x@example.com", false, false, false},
		{"https://grafana.example/d/abc", true, false, true},
		{"https://evil.example/", true, false, false},
		{"file:///C:/Windows/win.ini", false, true, false},
		// M5: die Hauptseite bleibt auf /schoner des eigenen Servers, Fremdquellen nur im Rahmen
		{"https://grafana.example/d/abc", false, false, false},
		{"https://pdh.example/vendor/1/x.css", false, false, false},
		{"https://pdh.example/schoner/folie/3", false, false, true},
		{"https://pdh.example/schonerx", false, false, false},
		{"https://pdh.example/vendor/1/x.css", true, false, true},
	}
	for _, c := range cases {
		if got := navAllowed(a, c.uri, c.frame, c.expectHTML); got != c.want {
			t.Errorf("navAllowed(%q, frame=%v, html=%v) = %v, want %v", c.uri, c.frame, c.expectHTML, got, c.want)
		}
	}
	for _, u := range []string{"about:blank", "data:text/html,x", "blob:https://pdh.example/1", "https://pdh.example/tickets"} {
		if resourceAllowed(a, u) {
			t.Errorf("Ressource %q erlaubt", u)
		}
	}
	if !resourceAllowed(a, "https://pdh.example/vendor/1/x.css") {
		t.Error("eigene Ressource abgelehnt")
	}
	// ohne Sperrliste (noch kein Server bekannt) ist nichts erlaubt außer der leeren Seite
	if resourceAllowed(nil, "https://pdh.example/schoner") || navAllowed(nil, "https://pdh.example/schoner", false, false) ||
		!navAllowed(nil, "about:blank", false, false) {
		t.Error("leere Sperrliste falsch")
	}
}

func TestWakeScript(t *testing.T) {
	for _, want := range []string{"keydown", "pointerdown", "wheel", "touchstart", "contextmenu", "mousemove", `postMessage("ende")`, "window.open", "true"} {
		if !strings.Contains(wakeScript, want) {
			t.Errorf("wakeScript ohne %q", want)
		}
	}
	if strings.Contains(wakeScript, "http") {
		t.Error("wakeScript enthält eine Adresse")
	}
	// I1, zweite Schicht: WebSocket nur zum eigenen Host der Seite, kein WebRTC, kein WebTransport
	for _, want := range []string{"WebSocket", "location.host", "RTCPeerConnection", "webkitRTCPeerConnection", "WebTransport"} {
		if !strings.Contains(wakeScript, want) {
			t.Errorf("wakeScript ohne %q", want)
		}
	}
	// N1: über WebSocket.prototype.constructor kommt die Seite nicht an den ungesicherten Konstruktor
	if !strings.Contains(wakeScript, `Object.defineProperty(NativeWS.prototype, "constructor"`) {
		t.Error("wakeScript setzt WebSocket.prototype.constructor nicht fest")
	}
}

// N1, im Verhalten: das Seitenskript in einer nachgebauten Fensterumgebung (Node.js) ausführen.
func TestWakeScriptBehaviour(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht gefunden")
	}
	harness := `
globalThis.window = globalThis;
globalThis.location = { href: "https://pdh.example/schoner", host: "pdh.example" };
function NativeWS(u, p) { this.url = String(u); }
NativeWS.CONNECTING = 0;
globalThis.WebSocket = NativeWS;
globalThis.RTCPeerConnection = function () {};
globalThis.webkitRTCPeerConnection = function () {};
window.addEventListener = function () {};
window.chrome = { webview: { postMessage: function () {} } };
eval(require("fs").readFileSync(process.argv[3], "utf8"));
var out = {};
function probe(name, f) { try { out[name] = f(); } catch (e) { out[name] = "ausnahme:" + e.name; } }
probe("eigen", function () { return new WebSocket("wss://pdh.example/schoner/ws").url; });
probe("fremd", function () { return new WebSocket("wss://fremd.example/").url; });
probe("prototyp", function () { return new WebSocket.prototype.constructor("wss://fremd.example/").url; });
probe("instanz", function () { var w = new WebSocket("wss://pdh.example/x"); return new (Object.getPrototypeOf(w).constructor)("wss://fremd.example/").url; });
probe("prototyp_neu", function () { try { WebSocket.prototype.constructor = NativeWS; } catch (e) {} return new WebSocket.prototype.constructor("wss://fremd.example/").url; });
probe("loeschen", function () { try { delete window.WebSocket; } catch (e) {} return new WebSocket("wss://fremd.example/").url; });
probe("rtc", function () { return typeof RTCPeerConnection + "," + typeof webkitRTCPeerConnection; });
process.stdout.write(JSON.stringify(out));
`
	dir := t.TempDir()
	h := filepath.Join(dir, "probe.js")
	s := filepath.Join(dir, "seitenskript.js")
	if err := os.WriteFile(h, []byte(harness), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s, []byte(wakeScript), 0o600); err != nil {
		t.Fatal(err)
	}
	b, err := exec.Command(node, h, "--", s).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, b)
	}
	var got map[string]string
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatalf("Ausgabe: %s", b)
	}
	want := map[string]string{
		"eigen":        "wss://pdh.example/schoner/ws",
		"fremd":        "ausnahme:SecurityError",
		"prototyp":     "ausnahme:SecurityError",
		"instanz":      "ausnahme:SecurityError",
		"prototyp_neu": "ausnahme:SecurityError",
		"loeschen":     "ausnahme:SecurityError",
		"rtc":          "undefined,undefined",
	}
	for k, w := range want {
		if got[k] != w {
			t.Errorf("%s: %q, erwartet %q", k, got[k], w)
		}
	}
}

// Selbstprüfung nach jedem Laden der Folienseite: WebRTC muss in der Seite und in einem frischen Rahmen fehlen.
func TestRTCGuard(t *testing.T) {
	for _, want := range []string{"typeof RTCPeerConnection", "typeof webkitRTCPeerConnection", `createElement("iframe")`,
		"contentWindow", "w.RTCPeerConnection", "w.webkitRTCPeerConnection"} {
		if !strings.Contains(rtcGuardScript, want) {
			t.Errorf("Prüfskript ohne %q", want)
		}
	}
	cases := map[string]bool{
		`["undefined","undefined","undefined","undefined"]`:             true,
		` [ "undefined", "undefined", "undefined", "undefined" ] `:      true,
		`["function","undefined","undefined","undefined"]`:              false,
		`["undefined","undefined","function","undefined"]`:              false,
		`["undefined","undefined","undefined","object"]`:                false,
		`["undefined","undefined","fehlt","fehlt"]`:                     false,
		`["undefined","undefined","fehler","fehler"]`:                   false,
		`["undefined","undefined"]`:                                     false,
		`["undefined","undefined","undefined","undefined","undefined"]`: false,
		`"undefined"`:       false,
		`null`:              false,
		``:                  false,
		`kaputt`:            false,
		`{"a":"undefined"}`: false,
	}
	for in, want := range cases {
		if got := rtcGuardOK(in); got != want {
			t.Errorf("%q: %v, erwartet %v", in, got, want)
		}
	}
	// verschließend: der Zustand nach einer gescheiterten Prüfung versucht nicht neu und nennt die IT
	if retryState(stateGuard) {
		t.Error("nach gescheiterter Selbstprüfung neuer Versuch")
	}
	if title, line := stateText(stateGuard, "de"); !strings.Contains(title, "abgeschaltet") || !strings.Contains(line, "IT") {
		t.Errorf("Text: %q %q", title, line)
	}
	if title, _ := stateText(stateGuard, "en"); title == "" || strings.Contains(title, "abgeschaltet") {
		t.Errorf("englischer Text: %q", title)
	}
}

// M1: Rahmen (auch anderer Herkunft) werden nach jeder ihrer Navigationen geprüft – im Rahmen selbst, ohne neuen
// Rahmen anzulegen (das Skript ändert die fremde Seite nicht).
func TestRTCFrameGuard(t *testing.T) {
	for _, want := range []string{"RTCPeerConnection", "webkitRTCPeerConnection", "RTCDataChannel", "WebTransport"} {
		if !strings.Contains(rtcFrameGuardScript, "window."+want) {
			t.Errorf("Rahmen-Prüfskript ohne %q", want)
		}
		if !strings.Contains(netLockJS, `"`+want+`"`) {
			t.Errorf("Netzsperre sperrt %s nicht – die Rahmenprüfung verlangte etwas, das es nicht gibt", want)
		}
	}
	for _, bad := range []string{"createElement", "appendChild", "postMessage", "fetch", "XMLHttpRequest"} {
		if strings.Contains(rtcFrameGuardScript, bad) {
			t.Errorf("Rahmen-Prüfskript verändert die Seite oder spricht nach außen: %q", bad)
		}
	}
	for in, want := range map[string]bool{
		`["undefined","undefined","undefined","undefined"]`: true,
		`["function","undefined","undefined","undefined"]`:  false,
		`["undefined","undefined","undefined","function"]`:  false,
		`["undefined","undefined","undefined"]`:             false,
		`null`:                                              false,
		``:                                                  false,
	} {
		if got := rtcFrameGuardOK(in); got != want {
			t.Errorf("%q: %v, erwartet %v", in, got, want)
		}
	}
}

// N4: ohne Profilordner zeigt der GDI-Text den eigentlichen Zustand, nicht „WebView2 fehlt“.
func TestPaintState(t *testing.T) {
	cases := []struct {
		st        screenState
		noProfile bool
		want      screenState
	}{
		{stateNotPaired, true, stateNotPaired},
		{stateOffline, true, stateOffline},
		{stateShow, true, stateNoWebView},
		{stateNotPaired, false, stateNoWebView},
		{stateShow, false, stateNoWebView},
		{stateGuard, false, stateGuard},
		{stateGuard, true, stateGuard},
	}
	for _, c := range cases {
		if got := paintState(c.st, c.noProfile); got != c.want {
			t.Errorf("%d/%v: %d, erwartet %d", c.st, c.noProfile, got, c.want)
		}
	}
}

// I2: Antwort der Folienseite → nächster Schritt.
func TestPageOutcome(t *testing.T) {
	cases := []struct {
		name           string
		ok             bool
		webErr, status int
		blocked, tried bool
		step           pageStep
		state          screenState
	}{
		{"geladen", true, 0, 200, false, false, pageKeep, stateShow},
		{"401 Ausweis abgelaufen: neu anmelden", false, 0, 401, false, false, pageRelogin, stateShow},
		{"401 nach neuer Anmeldung: offline mit Wiederholung", false, 0, 401, false, true, pageFallback, stateOffline},
		{"403", false, 0, 403, false, false, pageFallback, stateOutside},
		{"409", false, 0, 409, false, false, pageFallback, stateDisabled},
		{"503", false, 0, 503, false, false, pageFallback, stateOffline},
		{"Zeitlimit", false, 7, 0, false, false, pageFallback, stateOffline},
		{"nicht erreichbar", false, 9, 0, false, false, pageFallback, stateOffline},
		{"selbst abgebrochen (neue Navigation)", false, webErrCanceled, 0, false, false, pageKeep, stateShow},
		{"M1: Weiterleitung auf gesperrten Weg", false, webErrCanceled, 0, true, false, pageFallback, stateOffline},
		{"M1: auch nach neuer Anmeldung", false, webErrCanceled, 302, true, true, pageFallback, stateOffline},
	}
	for _, c := range cases {
		step, st := pageOutcome(c.ok, c.webErr, c.status, c.blocked, c.tried)
		if step != c.step || (step == pageFallback && st != c.state) {
			t.Errorf("%s: %v/%v, erwartet %v/%v", c.name, step, st, c.step, c.state)
		}
	}
	// 401 + Anmeldung meldet gesperrt bzw. offline: Zustand kommt aus startState
	if startState(true, errRevoked) != stateRevoked || startState(true, errOffline) != stateOffline || startState(true, errLocked) != stateLocked {
		t.Error("Anmeldung nach 401 falsch zugeordnet")
	}
}

// I1: Browser-Schalter der Umgebung – alles außer dem eigenen Server und den erlaubten Quellen geht an einen toten Proxy.
func TestBrowserArgs(t *testing.T) {
	get := func(args []string, name string) (string, bool) {
		for _, a := range args {
			if v, ok := strings.CutPrefix(a, "--"+name+"="); ok {
				return v, true
			}
			if a == "--"+name {
				return "", true
			}
		}
		return "", false
	}
	args, err := browserArgs("https://pdh.example", []string{"https://grafana.example:3000", "http://127.0.0.1:18732", "https://[fd00::7]:8443"})
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := get(args, "proxy-server"); v != deadProxy {
		t.Errorf("proxy-server = %q", v)
	}
	if v, _ := get(args, "proxy-bypass-list"); v != "<-loopback>,pdh.example:443,grafana.example:3000,127.0.0.1:18732,[fd00::7]:8443" {
		t.Errorf("proxy-bypass-list = %q", v)
	}
	if v, _ := get(args, "host-resolver-rules"); v != "MAP * ~NOTFOUND, EXCLUDE pdh.example, EXCLUDE grafana.example, EXCLUDE 127.0.0.1, EXCLUDE fd00::7" {
		t.Errorf("host-resolver-rules = %q", v)
	}
	for _, want := range []string{"force-webrtc-ip-handling-policy", "disable-quic", "dns-prefetch-disable", "block-new-web-contents", "disable-features"} {
		if _, ok := get(args, want); !ok {
			t.Errorf("Schalter %s fehlt", want)
		}
	}
	if v, _ := get(args, "force-webrtc-ip-handling-policy"); v != "disable_non_proxied_udp" {
		t.Errorf("WebRTC: %q", v)
	}
	// http ohne Port → 80; leere Liste
	args, err = browserArgs("http://127.0.0.1:18731", nil)
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := get(args, "proxy-bypass-list"); v != "<-loopback>,127.0.0.1:18731" {
		t.Errorf("ohne Zusatzquellen: %q", v)
	}
	if v, _ := get(args, "host-resolver-rules"); v != "MAP * ~NOTFOUND, EXCLUDE 127.0.0.1" {
		t.Errorf("nur IP: %q", v)
	}
	// ohne eigenen Server (Ersatzseite vor der Anmeldung): nichts erreichbar
	args, err = browserArgs("", nil)
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := get(args, "proxy-bypass-list"); v != "<-loopback>" {
		t.Errorf("ohne Server: %q", v)
	}
	if v, _ := get(args, "host-resolver-rules"); v != "MAP * ~NOTFOUND" {
		t.Errorf("ohne Server: %q", v)
	}
	// Sonderzeichen: eigener Server → Fehler, Zusatzquelle → weggelassen (nie eingefügt)
	for _, bad := range []string{"https://a,b.example", "https://a;b.example", "https://a b.example", "https://*.example", "https://ä.example", "https://a\"b.example", "ftp://x.example"} {
		if _, err := browserArgs(bad, nil); err == nil {
			t.Errorf("eigener Server %q angenommen", bad)
		}
		args, err := browserArgs("https://pdh.example", []string{bad, "https://ok.example"})
		if err != nil {
			t.Fatalf("%q: %v", bad, err)
		}
		if v, _ := get(args, "proxy-bypass-list"); v != "<-loopback>,pdh.example:443,ok.example:443" {
			t.Errorf("Zusatzquelle %q: %q", bad, v)
		}
	}
	// N2: Hostnamen als echte DNS-Namen – ein führender Punkt hieße in der Ausnahmeliste „alle Unterdomänen“
	for _, bad := range []string{"https://.firma.de", "https://firma.de.", "https://a..b.example", "https://.", "https://*.firma.de",
		"https://-a.example", "https://a-.example", "https://" + strings.Repeat("a", 64) + ".example"} {
		if _, err := browserArgs(bad, nil); err == nil {
			t.Errorf("N2: eigener Server %q angenommen", bad)
		}
		args, err := browserArgs("https://pdh.example", []string{bad})
		if err != nil {
			t.Fatalf("%q: %v", bad, err)
		}
		if v, _ := get(args, "proxy-bypass-list"); v != "<-loopback>,pdh.example:443" {
			t.Errorf("N2: Zusatzquelle %q: %q", bad, v)
		}
		if _, err := parseOrigin(bad, false); err == nil {
			t.Errorf("N2: parseOrigin nimmt %q an", bad)
		}
	}
	for _, ok := range []string{"https://pdh.firma.de", "https://pdh_1.firma.de:8443", "https://pdh", "https://10.1.2.3", "https://[fd00::7]"} {
		if _, err := parseOrigin(ok, false); err != nil {
			t.Errorf("N2: parseOrigin lehnt %q ab: %v", ok, err)
		}
		if _, err := browserArgs(ok, nil); err != nil {
			t.Errorf("N2: browserArgs lehnt %q ab: %v", ok, err)
		}
	}
	// als Befehlszeile: Werte mit Leerzeichen in Anführungszeichen
	line := joinArgs([]string{"--a=b", "--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE x"})
	if line != `--a=b "--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE x"` {
		t.Errorf("joinArgs: %s", line)
	}
}

func TestAllowOrigins(t *testing.T) {
	a, err := newAllowList("https://PDH.example:443", []string{"https://grafana.example/d/", "https://b.example:8443"}, false)
	if err != nil {
		t.Fatal(err)
	}
	own, extra := a.origins()
	if own != "https://pdh.example" || strings.Join(extra, " ") != "https://grafana.example https://b.example:8443" {
		t.Errorf("%q %q", own, extra)
	}
	if own, extra := (*allowList)(nil).origins(); own != "" || extra != nil {
		t.Error("leere Sperrliste")
	}
	// M4: ohne Filter für alle Quellen nur der eigene Server
	o := a.ownOnly()
	if resourceAllowed(o, "https://grafana.example/d/x") || !resourceAllowed(o, "https://pdh.example/schoner") {
		t.Error("ownOnly lässt Fremdquellen zu oder sperrt den eigenen Server")
	}
	if !resourceAllowed(a, "https://grafana.example/d/x") {
		t.Error("ownOnly hat die ursprüngliche Liste verändert")
	}
	if (*allowList)(nil).ownOnly() != nil {
		t.Error("ownOnly(nil)")
	}
}

// M2: beim Start bleibt im Profilordner nur der Zwischenspeicher.
func TestProfileKeep(t *testing.T) {
	cases := map[string][2]bool{ // keep, descend
		"EBWebView":                                 {false, true},
		"EBWebView/Default":                         {false, true},
		"EBWebView/Default/Cache":                   {true, false},
		"ebwebview/default/cache":                   {true, false},
		"EBWebView/Default/Cache/Cache_Data/data_1": {true, false},
		"EBWebView/Default/Network":                 {false, false},
		"EBWebView/Default/Local Storage":           {false, false},
		"EBWebView/Default/IndexedDB":               {false, false},
		"EBWebView/Default/Service Worker":          {false, false},
		"EBWebView/Default/Code Cache":              {false, false},
		"EBWebView/Local State":                     {false, false},
		"Ersatz":                                    {false, false},
	}
	for rel, want := range cases {
		if keep, descend := profileKeep(rel); keep != want[0] || descend != want[1] {
			t.Errorf("%s: keep=%v descend=%v, erwartet %v", rel, keep, descend, want)
		}
	}
}

func TestCleanProfile(t *testing.T) {
	dir := t.TempDir()
	mk := func(rel string) {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{"EBWebView/Default/Cache/Cache_Data/data_1", "EBWebView/Default/Network/Cookies",
		"EBWebView/Default/Local Storage/leveldb/1.log", "EBWebView/Local State", "Ersatz/EBWebView/x"} {
		mk(f)
	}
	if err := cleanProfile(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "EBWebView", "Default", "Cache", "Cache_Data", "data_1")); err != nil {
		t.Error("Zwischenspeicher gelöscht")
	}
	for _, gone := range []string{"EBWebView/Default/Network", "EBWebView/Default/Local Storage", "EBWebView/Local State", "Ersatz"} {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(gone))); !os.IsNotExist(err) {
			t.Errorf("%s nicht gelöscht", gone)
		}
	}
	if err := cleanProfile(filepath.Join(dir, "gibt-es-nicht")); err != nil {
		t.Errorf("fehlender Ordner: %v", err)
	}
}

// M6: Vorprüfung, ob die Kopplung gespeichert werden könnte.
func TestCheckSavable(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "PDH", "Bildschirmschoner")
	if err := checkSavable(dir, fakeProtector{}); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("Prüfung hinterlässt Dateien: %v", entries)
	}
	if err := checkSavable(dir, fakeProtector{fail: true}); err == nil {
		t.Error("DPAPI-Fehler nicht erkannt")
	}
	if err := checkSavable("", fakeProtector{}); err == nil {
		t.Error("ohne Ordner nicht erkannt")
	}
	blocker := filepath.Join(t.TempDir(), "datei")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkSavable(filepath.Join(blocker, "x"), fakeProtector{}); err == nil {
		t.Error("nicht beschreibbarer Ordner nicht erkannt")
	}
}

type fakeProtector struct{ fail bool }

func (f fakeProtector) Protect(b []byte) ([]byte, error) {
	if f.fail {
		return nil, errors.New("DPAPI")
	}
	return append([]byte("x"), b...), nil
}

func (f fakeProtector) Unprotect(b []byte) ([]byte, error) { return b[1:], nil }

func TestRenewDelay(t *testing.T) {
	for in, want := range map[int]time.Duration{0: 30 * time.Minute, 5: time.Minute, 1800: 30 * time.Minute, 100000: time.Hour} {
		if got := renewDelay(in); got != want {
			t.Errorf("renewDelay(%d) = %v, want %v", in, got, want)
		}
	}
}

// fakeConn spielt das PDH für connect.
type fakeConn struct {
	pairs     []schoner.PairRequest
	logins    []string
	pairErr   error
	loginErrs []error // je Anmeldung, danach nil
}

func (f *fakeConn) pair(_ context.Context, code, name, osInfo, prevID, prevSecret string) (schoner.PairResponse, error) {
	f.pairs = append(f.pairs, schoner.PairRequest{Code: code, Name: name, OS: osInfo, PrevDeviceID: prevID, PrevSecret: prevSecret})
	if f.pairErr != nil {
		return schoner.PairResponse{}, f.pairErr
	}
	return schoner.PairResponse{DeviceID: "neu-1", Secret: "neues-geheimnis", Profile: "P"}, nil
}

func (f *fakeConn) login(_ context.Context, secret, _ string) (schoner.LoginResponse, error) {
	f.logins = append(f.logins, secret)
	if n := len(f.logins) - 1; n < len(f.loginErrs) && f.loginErrs[n] != nil {
		return schoner.LoginResponse{}, f.loginErrs[n]
	}
	return schoner.LoginResponse{Pass: "ausweis", RenewAfter: 1800, Allow: []string{"https://grafana.example"}}, nil
}

func TestConnect(t *testing.T) {
	type saved struct {
		c      config
		secret string
	}
	run := func(e connectEnv, f *fakeConn) (session, []saved, []string) {
		var s []saved
		var dialed []string
		if e.save == nil {
			e.save = func(c config, secret string) error { s = append(s, saved{c, secret}); return nil }
		}
		e.dial = func(server string) (connector, error) { dialed = append(dialed, server); return f, nil }
		return connect(context.Background(), e), s, dialed
	}

	t.Run("nicht gekoppelt ohne Richtlinie", func(t *testing.T) {
		f := &fakeConn{}
		got, s, dialed := run(connectEnv{name: "PC1"}, f)
		if got.state != stateNotPaired || len(s) != 0 || len(dialed) != 0 {
			t.Fatalf("%+v %v %v", got, s, dialed)
		}
	})

	t.Run("nicht speicherbar: nie koppeln", func(t *testing.T) {
		f := &fakeConn{}
		e := connectEnv{name: "PC1", pol: policy{Server: "https://pdh.example", Code: "ABCD"}, noSave: true}
		got, _, dialed := run(e, f)
		if got.state != stateNotPaired || len(f.pairs) != 0 || len(dialed) != 0 {
			t.Fatalf("%+v %+v", got, f.pairs)
		}
	})

	t.Run("koppeln über die Richtlinie", func(t *testing.T) {
		f := &fakeConn{}
		e := connectEnv{name: "PC1", osInfo: "Windows 10.0", pol: policy{Server: "https://pdh.example", Code: "ABCD"}, cfg: config{MainOnly: true}}
		got, s, _ := run(e, f)
		if got.state != stateShow || got.server != "https://pdh.example" || got.login.Pass != "ausweis" {
			t.Fatalf("%+v", got)
		}
		if len(f.pairs) != 1 || f.pairs[0].Code != "ABCD" || f.pairs[0].Name != "PC1" || f.pairs[0].PrevDeviceID != "" {
			t.Fatalf("Kopplung: %+v", f.pairs)
		}
		if len(s) != 1 || s[0].secret != "neues-geheimnis" || s[0].c.DeviceID != "neu-1" || s[0].c.Server != "https://pdh.example" || !s[0].c.MainOnly {
			t.Fatalf("gespeichert: %+v", s)
		}
		if len(f.logins) != 1 || f.logins[0] != "neues-geheimnis" {
			t.Fatalf("Anmeldung: %v", f.logins)
		}
	})

	t.Run("Kopplung scheitert", func(t *testing.T) {
		f := &fakeConn{pairErr: errOffline}
		e := connectEnv{name: "PC1", pol: policy{Server: "https://pdh.example", Code: "ABCD"}}
		got, s, _ := run(e, f)
		if got.state != stateOffline || len(s) != 0 {
			t.Fatalf("%+v %v", got, s)
		}
		f = &fakeConn{pairErr: errCode}
		if got, _, _ := run(e, f); got.state != stateNotPaired {
			t.Fatalf("ungültiger Code: %v", got.state)
		}
	})

	t.Run("gesperrt: neu koppeln mit alter Kennung", func(t *testing.T) {
		f := &fakeConn{loginErrs: []error{errRevoked}}
		e := connectEnv{name: "PC1", secret: "altes", cfg: config{Server: "https://pdh.example", DeviceID: "alt-1", Name: "Büro"},
			pol: policy{Server: "https://PDH.example:443", Code: "NEU1"}}
		got, s, _ := run(e, f)
		if got.state != stateShow {
			t.Fatalf("%+v", got)
		}
		if len(f.pairs) != 1 || f.pairs[0].PrevDeviceID != "alt-1" || f.pairs[0].PrevSecret != "altes" || f.pairs[0].Name != "Büro" {
			t.Fatalf("Kopplung: %+v", f.pairs)
		}
		if len(s) != 1 || s[0].secret != "neues-geheimnis" || len(f.logins) != 2 || f.logins[1] != "neues-geheimnis" {
			t.Fatalf("%+v %v", s, f.logins)
		}
	})

	t.Run("gesperrt ohne Verteilcode", func(t *testing.T) {
		f := &fakeConn{loginErrs: []error{errRevoked}}
		e := connectEnv{name: "PC1", secret: "altes", cfg: config{Server: "https://pdh.example", DeviceID: "alt-1"}}
		got, _, _ := run(e, f)
		if got.state != stateRevoked || len(f.pairs) != 0 {
			t.Fatalf("%+v %+v", got, f.pairs)
		}
	})

	t.Run("gesperrt, Richtlinie nennt anderen Server", func(t *testing.T) {
		f := &fakeConn{loginErrs: []error{errRevoked}}
		e := connectEnv{name: "PC1", secret: "altes", cfg: config{Server: "https://pdh.example", DeviceID: "alt-1"},
			pol: policy{Server: "https://anderer.example", Code: "NEU1"}}
		if got, _, _ := run(e, f); got.state != stateRevoked || len(f.pairs) != 0 {
			t.Fatalf("%+v %+v", got, f.pairs)
		}
	})

	t.Run("gesperrt, neue Kopplung scheitert", func(t *testing.T) {
		f := &fakeConn{loginErrs: []error{errRevoked}, pairErr: errCode}
		e := connectEnv{name: "PC1", secret: "altes", cfg: config{Server: "https://pdh.example", DeviceID: "alt-1"},
			pol: policy{Code: "NEU1"}}
		if got, s, _ := run(e, f); got.state != stateRevoked || len(s) != 0 {
			t.Fatalf("%+v %v", got, s)
		}
	})

	// M6: scheitert das Speichern, entsteht nicht bei jedem Start eine neue Gerätezeile.
	t.Run("Fehler beim Speichern: Hinweis statt Sitzung", func(t *testing.T) {
		f := &fakeConn{}
		e := connectEnv{name: "PC1", pol: policy{Server: "https://pdh.example", Code: "ABCD"},
			save: func(config, string) error { return errors.New("voll") }}
		if got, _, _ := run(e, f); got.state != stateSaveFailed || len(f.logins) != 0 {
			t.Fatalf("%+v %v", got, f.logins)
		}
	})

	t.Run("nicht speicherbar: gar nicht erst koppeln", func(t *testing.T) {
		f := &fakeConn{}
		e := connectEnv{name: "PC1", pol: policy{Server: "https://pdh.example", Code: "ABCD"},
			canSave: func() error { return errors.New("DPAPI") }}
		if got, _, dialed := run(e, f); got.state != stateSaveFailed || len(f.pairs) != 0 || len(dialed) != 0 {
			t.Fatalf("%+v %+v %v", got, f.pairs, dialed)
		}
		f = &fakeConn{loginErrs: []error{errRevoked}}
		e = connectEnv{name: "PC1", secret: "altes", cfg: config{Server: "https://pdh.example", DeviceID: "alt-1"},
			pol: policy{Code: "NEU1"}, canSave: func() error { return errors.New("DPAPI") }}
		if got, _, _ := run(e, f); got.state != stateSaveFailed || len(f.pairs) != 0 {
			t.Fatalf("Neu-Kopplung: %+v %+v", got, f.pairs)
		}
	})

	// I3: von Hand gesperrt – die Neu-Kopplung über den Verteilcode lehnt der Server ab (403 locked).
	t.Run("von Hand gesperrt: Hinweis, Kopplung bleibt gespeichert", func(t *testing.T) {
		f := &fakeConn{loginErrs: []error{errRevoked}, pairErr: errLocked}
		e := connectEnv{name: "PC1", secret: "altes", cfg: config{Server: "https://pdh.example", DeviceID: "alt-1"},
			pol: policy{Code: "NEU1"}}
		got, s, _ := run(e, f)
		if got.state != stateLocked || len(s) != 0 || len(f.pairs) != 1 || len(f.logins) != 1 {
			t.Fatalf("%+v gespeichert=%v Kopplungen=%d Anmeldungen=%d", got, s, len(f.pairs), len(f.logins))
		}
		if retryState(got.state) {
			t.Fatal("gesperrt wird in diesem Lauf erneut versucht")
		}
		// auch ohne gespeicherte Kopplung (Computername eines gesperrten Geräts)
		f = &fakeConn{pairErr: errLocked}
		e = connectEnv{name: "PC1", pol: policy{Server: "https://pdh.example", Code: "ABCD"}}
		if got, s, _ := run(e, f); got.state != stateLocked || len(s) != 0 {
			t.Fatalf("ohne Kopplung: %+v %v", got, s)
		}
		if !strings.Contains(fallbackHTML(stateLocked, "de"), "Dieses Gerät wurde gesperrt") ||
			!strings.Contains(fallbackHTML(stateLocked, "de"), "IT") {
			t.Error("Text für von Hand gesperrte Geräte fehlt")
		}
	})

	t.Run("Geheimnis ohne Server", func(t *testing.T) {
		f := &fakeConn{}
		if got, _, dialed := run(connectEnv{name: "PC1", secret: "x"}, f); got.state != stateNotPaired || len(dialed) != 0 {
			t.Fatalf("%+v", got)
		}
	})

	t.Run("Anmeldefehler", func(t *testing.T) {
		for err, want := range map[error]screenState{errOffline: stateOffline, errOutside: stateOutside, errDisabled: stateDisabled, errMirror: stateOffline, errReply: stateOffline} {
			f := &fakeConn{loginErrs: []error{err}}
			e := connectEnv{name: "PC1", secret: "s", cfg: config{Server: "https://pdh.example", DeviceID: "d"}}
			if got, _, _ := run(e, f); got.state != want {
				t.Errorf("%v: %v, want %v", err, got.state, want)
			}
		}
	})
}

// Der Platzhalter für das Selbst-Update (Aufgabe 14) tut nichts.
func TestApplyStagedPlaceholder(t *testing.T) {
	if applied, err := applyStaged(t.TempDir() + "/x.scr"); applied || err != nil {
		t.Fatalf("%v %v", applied, err)
	}
}

func TestValidPass(t *testing.T) {
	long := strings.Repeat("a", 4096)
	for _, c := range []struct {
		pass string
		want bool
	}{
		{"probe.Ausweis-123", true}, {"aB9._~+/=-", true}, {long, true}, {long + "a", false},
		{"", false}, {"a b", false}, {"a;b", false}, {"a\r\nSet-Cookie: x", false}, {"ä", false}, {"a,b", false},
	} {
		if got := validPass(c.pass); got != c.want {
			t.Errorf("validPass(%.20q) = %v, will %v", c.pass, got, c.want)
		}
	}
}
