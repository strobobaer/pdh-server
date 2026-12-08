package web

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/users"
)

// Aufwecken: Die erste Eingabe weckt nur, Klick und Enter in den 400 ms danach zählen nicht; kleine Bewegungen
// wecken nicht. Bildschirm wach halten nur über https, nicht auf Akku ohne Ladung, nur mit Ausweis.
func TestSaverWakeSwallow(t *testing.T) {
	src := []byte(readStatic(t, "../../web/static/ui/pdh-schoner.js"))
	harness := extractJSFuncs(t, src, "swallowWake", "wakeAllowed") + `
const out = [];
const eq = (got, want, what) => { if (got !== want) out.push(what + ': ' + got + ' statt ' + want); };
let r = swallowWake({phase:'schau', since:0}, {type:'keydown', key:'Enter'}, 1000);
eq(r.swallow, true, 'Enter weckt nur'); eq(r.state.phase, 'wach', 'danach wach');
r = swallowWake(r.state, {type:'click'}, 1300);
eq(r.swallow, true, 'Klick 300 ms nach dem Aufwecken verschluckt');
r = swallowWake(r.state, {type:'keydown', key:'Enter'}, 1350);
eq(r.swallow, true, 'Enter 350 ms danach verschluckt');
r = swallowWake(r.state, {type:'click'}, 1500);
eq(r.swallow, false, 'Klick nach 400 ms zählt');
r = swallowWake({phase:'schau', since:0}, {type:'pointermove', dx:4, dy:3}, 1000);
eq(r.swallow, true, 'kleine Bewegung'); eq(r.state.phase, 'schau', 'unter 10 px kein Aufwecken');
eq(wakeAllowed('https:', {charging:false, level:0.5}, true), false, 'Akku ohne Ladung');
eq(wakeAllowed('http:', null, true), false, 'nur https');
eq(wakeAllowed('https:', null, true), true, 'Netzteil oder unbekannt');
eq(wakeAllowed('https:', {charging:true}, false), false, 'ohne Ausweis');
if (out.length) console.log(out.join('\n'));`
	runNode(t, harness)
}

// K1: Die Sperrfrist zählt mit einer monotonen Uhr ab dem Laden der Seite (Restdauer vom Server); eine falsch
// gehende Uhr des Geräts verkürzt sie nicht.
func TestSaverLockLeftMonotonic(t *testing.T) {
	src := []byte(readStatic(t, "../../web/static/ui/pdh-schoner.js"))
	harness := extractJSFuncs(t, src, "lockLeftMs") + `
const out = [];
const eq = (got, want, what) => { if (got !== want) out.push(what + ': ' + got + ' statt ' + want); };
eq(lockLeftMs(1800, 500, 500), 1800000, 'gleich nach dem Laden');
eq(lockLeftMs(1800, 500, 500 + 600000), 1200000, 'nach 10 Minuten');
eq(lockLeftMs(1800, 500, 500 + 1800000), 0, 'Frist vorbei');
eq(lockLeftMs(1800, 500, 500 + 9999999), 0, 'nie negativ');
eq(lockLeftMs(1800, 500, 400), 1800000, 'Uhr läuft nie rückwärts');
eq(lockLeftMs('x', 0, 0), 0, 'Unsinn: keine Frist');
eq(lockLeftMs(-5, 0, 0), 0, 'negative Restdauer: keine Frist');
if (out.length) console.log(out.join('\n'));`
	runNode(t, harness)
	js := readStatic(t, "../../web/static/ui/pdh-schoner.js")
	if strings.Contains(js, "lockUntil") || !strings.Contains(js, "performance.now()") {
		t.Error("pdh-schoner.js: Sperrfrist aus lockLeft mit performance.now() rechnen, nicht aus lockUntil")
	}
}

// renderSaverPage: führt "screensaver" aus wie der Server (SaverPage) – in einer eigenen Kopie der gemeinsamen
// Vorlagen. screensaver.gohtml definiert dafür kein "base.gohtml" (K3).
func renderSaverPage(t *testing.T, data saverPageData) string {
	t.Helper()
	c, err := loadTestTemplates(t).Clone()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.ParseFiles(filepath.Join("..", "..", "web", "templates", "screensaver.gohtml")); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := c.ExecuteTemplate(&buf, "screensaver", data); err != nil {
		t.Fatalf("render: %v", err)
	}
	return buf.String()
}

// Wächter (K3): Die Schoner-Vorlage überschreibt keine gemeinsame Vorlage, wenn sie mit anderen geladen wird.
func TestSaverTemplateDefinesOnlyOwn(t *testing.T) {
	src := readStatic(t, "../../web/templates/screensaver.gohtml")
	for _, m := range regexp.MustCompile(`\{\{-?\s*define\s+"([^"]+)"`).FindAllStringSubmatch(src, -1) {
		if m[1] != "screensaver" {
			t.Errorf("screensaver.gohtml definiert %q – nur \"screensaver\" erlaubt", m[1])
		}
	}
}

// K6: Im Sperrdialog nur Vor- und Nachname, ohne Namen nur „Gesperrt“ – nie der Benutzername.
func TestSaverLockName(t *testing.T) {
	for _, c := range []struct{ first, last, want string }{
		{"Max", "Muster", "Max Muster"}, {" Max ", "", "Max"}, {"", "Muster", "Muster"}, {"", "", ""}, {"  ", " ", ""},
	} {
		if got := saverLockName(c.first, c.last); got != c.want {
			t.Errorf("saverLockName(%q, %q) = %q, erwartet %q", c.first, c.last, got, c.want)
		}
	}
	out := renderSaverPage(t, saverPageData{Style: "fluent", Theme: "light", Locked: true})
	if !strings.Contains(out, `id="sv-title">Gesperrt</h1>`) {
		t.Error("ohne Namen soll der Titel nur „Gesperrt“ lauten")
	}
}

func TestSaverPageRender(t *testing.T) {
	out := renderSaverPage(t, saverPageData{Style: "fiori", Theme: "dark", Locked: true, LockName: "<b>Prüfperson</b>", Layer: true})
	for _, want := range []string{`data-style`, `id="g-stage"`, `pdh-slides.js`, `pdh-schoner.js`, `&lt;b&gt;Prüfperson&lt;/b&gt;`, `autocomplete="current-password"`} {
		if !strings.Contains(out, want) {
			t.Errorf("fehlt: %s", want)
		}
	}
	if strings.Contains(out, "<b>Prüfperson</b>") {
		t.Error("Name nicht maskiert")
	}
}

// Weitere Regeln des Aufweckens: gehaltene Taste und gehaltener Finger lösen nach der Frist nichts aus,
// wiederholte Tasten (gedrückt gehalten) wecken nicht, im Dialog zählt Bewegung nicht als Klick.
func TestSaverWakeHeld(t *testing.T) {
	src := []byte(readStatic(t, "../../web/static/ui/pdh-schoner.js"))
	harness := extractJSFuncs(t, src, "swallowWake") + `
const out = [];
const eq = (got, want, what) => { if (got !== want) out.push(what + ': ' + got + ' statt ' + want); };
let r = swallowWake({phase:'schau', since:0}, {type:'pointerdown'}, 1000);
eq(r.swallow, true, 'Finger weckt nur'); eq(r.state.phase, 'wach', 'Finger: wach');
let s = {phase:'dialog', since:r.state.since, held:r.state.held};
r = swallowWake(s, {type:'pointerup'}, 1900);
eq(r.swallow, true, 'langes Halten: Loslassen trifft keinen Knopf');
r = swallowWake(r.state, {type:'click'}, 1950);
eq(r.swallow, true, 'langes Halten: Klick desselben Fingers verschluckt');
r = swallowWake(r.state, {type:'pointerdown'}, 3000);
eq(r.swallow, false, 'neue Berührung zählt');
r = swallowWake(r.state, {type:'click'}, 3100);
eq(r.swallow, false, 'Klick der neuen Berührung zählt');
r = swallowWake({phase:'schau', since:0}, {type:'keydown', key:'a', repeat:true}, 1000);
eq(r.state.phase, 'schau', 'wiederholte Taste weckt nicht'); eq(r.swallow, true, 'wiederholte Taste verschluckt');
r = swallowWake({phase:'schau', since:0}, {type:'keydown', key:'Enter'}, 1000);
r = swallowWake(r.state, {type:'keydown', key:'Enter', repeat:true}, 2000);
eq(r.swallow, true, 'gehaltenes Enter schickt nach der Frist nichts ab');
r = swallowWake(r.state, {type:'keyup', key:'Enter'}, 2100);
eq(r.swallow, true, 'Loslassen der weckenden Taste verschluckt');
r = swallowWake(r.state, {type:'keydown', key:'Enter'}, 2500);
eq(r.swallow, false, 'neues Enter zählt');
r = swallowWake({phase:'schau', since:0}, {type:'pointermove', dx:9, dy:8}, 1000);
eq(r.state.phase, 'wach', 'Bewegung über 10 px weckt');
r = swallowWake({phase:'schau', since:0}, {type:'keyup', key:'x'}, 1000);
eq(r.state.phase, 'schau', 'Loslassen allein weckt nicht'); eq(r.swallow, true, 'Loslassen verschluckt');
r = swallowWake({phase:'dialog', since:0}, {type:'pointermove', dx:50, dy:50}, 5000);
eq(r.swallow, false, 'im Dialog wird nichts verschluckt');
if (out.length) console.log(out.join('\n'));`
	runNode(t, harness)
}

// Antworten von /schoner/entsperren: Was die Seite daraus macht (Abnahmebedingungen der Aufgaben 7–9), und die
// Bremse gegen eine Neulade-Schleife.
func TestSaverHostDecisions(t *testing.T) {
	src := []byte(readStatic(t, "../../web/static/ui/pdh-schoner.js"))
	harness := extractJSFuncs(t, src, "unlockAction", "reloadStep") + `
const out = [];
const eq = (got, want, what) => { if (got !== want) out.push(what + ': ' + got + ' statt ' + want); };
const F = 'Allgemein';
let a = unlockAction(200, {ok:true}, NaN, F); eq(a.kind, 'ok', '200');
a = unlockAction(200, null, NaN, F); eq(a.kind, 'fehler', '200 ohne ok (fremde Seite)');
a = unlockAction(409, {verwerfen:true}, NaN, F); eq(a.kind, 'verwerfen', '409 verwerfen');
a = unlockAction(409, {msg:'Kennwort ändern'}, NaN, F); eq(a.kind, 'anmeldung', '409 msg'); eq(a.msg, 'Kennwort ändern', '409 Text');
a = unlockAction(401, {msg:'Anmeldung fehlgeschlagen.'}, NaN, F); eq(a.kind, 'fehler', '401'); eq(a.msg, 'Anmeldung fehlgeschlagen.', '401 Text der Antwort');
a = unlockAction(401, null, NaN, F); eq(a.msg, F, '401 ohne Text');
a = unlockAction(429, {msg:'Zu viele'}, 42, F); eq(a.kind, 'warten', '429'); eq(a.wait, 42, 'Retry-After'); eq(a.msg, 'Zu viele', '429 Text');
a = unlockAction(429, {msg:'Zu viele'}, NaN, F); eq(a.wait, 30, '429 ohne Retry-After');
a = unlockAction(429, {msg:'Zu viele'}, 999999, F); eq(a.wait, 3600, '429 höchstens eine Stunde');
a = unlockAction(503, null, 30, F); eq(a.kind, 'fehler', '503'); eq(a.msg, F, '503 Text');
a = unlockAction(415, {msg:'Erwartet wird JSON.'}, NaN, F); eq(a.kind, 'fehler', '415');
let s = reloadStep(null, 1000); eq(s.allow, true, 'erstes Neuladen');
s = reloadStep(s.next, 2000); eq(s.allow, true, 'zweites');
s = reloadStep(s.next, 3000); eq(s.allow, true, 'drittes');
s = reloadStep(s.next, 4000); eq(s.allow, false, 'viertes in 10 min gebremst');
s = reloadStep(s.next, 5000); eq(s.allow, false, 'bleibt gebremst');
s = reloadStep(s.next, 1000 + 600000); eq(s.allow, true, 'nach 10 min wieder erlaubt');
s = reloadStep({n:'x', t:'y'}, 1000); eq(s.allow, true, 'Unsinn im Speicher: neu zählen');
s = reloadStep({n:9, t:999999}, 1000); eq(s.allow, true, 'Zeit in der Zukunft: neu zählen');
if (out.length) console.log(out.join('\n'));`
	runNode(t, harness)
}

// Der gemeinsame Player: Mit onResponse/onReload entscheidet der Host (Schoner) über Antworten und Neuladen;
// ohne diese Angaben verhält er sich wie bisher (Terminal). Nach stop() wirkt keine späte Antwort mehr, ohne url
// fragt er nichts ab.
func TestSaverPlayerHostHooks(t *testing.T) {
	src := readStatic(t, "../../web/static/ui/pdh-slides.js")
	harness := `
globalThis.window = globalThis;
window.addEventListener = () => {}; window.removeEventListener = () => {};
Object.defineProperty(globalThis, 'navigator', {value: {onLine: true}, configurable: true});
let reloads = 0;
Object.defineProperty(globalThis, 'location', {value: {reload: () => { reloads++; }, origin: 'https://pdh.example'}, configurable: true});
globalThis.setInterval = () => 0; globalThis.clearInterval = () => {};
let fetches = 0, answer = null;
globalThis.fetch = () => { fetches++; return typeof answer === 'function' ? answer() : Promise.resolve(answer); };
const resp = (status, body, redirected) => ({status, ok: status >= 200 && status < 300, redirected: !!redirected, headers: {get: () => null}, json: () => Promise.resolve(body)});
const stage = () => ({dataset: {frameCsp: "frame-src 'self'"}, addEventListener() {}, removeEventListener() {}});
` + src + `
const out = [];
const eq = (got, want, what) => { if (got !== want) out.push(what + ': ' + got + ' statt ' + want); };
const tick = () => new Promise((r) => setTimeout(r, 5));
(async () => {
  // Terminal (ohne Haken): 403 lädt neu, 401 lässt den Stand stehen
  answer = resp(403); window.pdhSlides.mount(stage(), {url: '/terminal/slides.json'}); await tick();
  eq(reloads, 1, 'Terminal: 403 lädt neu');
  answer = resp(401); window.pdhSlides.mount(stage(), {url: '/terminal/slides.json'}); await tick();
  eq(reloads, 1, 'Terminal: 401 lädt nicht neu');
  answer = resp(200, {version: '1', slides: [], frame_csp: "frame-src 'self' https://x.example"});
  window.pdhSlides.mount(stage(), {url: '/terminal/slides.json'}); await tick();
  eq(reloads, 2, 'Terminal: andere frame-src lädt neu');
  // Schoner: onResponse erledigt 401, 403 und Umleitung selbst
  let seen = [];
  const host = {url: '/schoner/slides.json', interactive: false, onResponse: (r) => { seen.push(r.status); return r.status !== 200; }, onReload: (why) => { seen.push('neu:' + why); }};
  for (const r of [resp(401), resp(403), resp(409), resp(503), resp(200, null, true)]) { answer = r; window.pdhSlides.mount(stage(), host); await tick(); }
  eq(reloads, 2, 'Schoner: kein Neuladen durch den Player');
  eq(seen.join(','), '401,403,409,503,200', 'Schoner: jede Antwort beim Host');
  seen = [];
  answer = resp(200, {version: '1', slides: [], frame_csp: "frame-src 'self' https://x.example"});
  window.pdhSlides.mount(stage(), host); await tick();
  eq(seen.join(','), '200,neu:csp', 'Schoner: andere frame-src über onReload');
  eq(reloads, 2, 'Schoner: onReload statt Neuladen');
  // nach stop(): späte Antwort wirkt nicht mehr
  seen = [];
  let late;
  answer = () => new Promise((res) => { late = res; });
  const p = window.pdhSlides.mount(stage(), host); p.stop(); late(resp(403)); await tick();
  eq(seen.length, 0, 'nach stop(): kein Aufruf des Hosts');
  const p2 = window.pdhSlides.mount(stage(), {url: '/terminal/slides.json'}); p2.stop(); answer = null;
  // ohne url: keine Abfrage
  const before = fetches;
  window.pdhSlides.mount(stage(), {interactive: false}); await tick();
  eq(fetches, before, 'ohne url keine Abfrage');
  if (out.length) console.log(out.join('\n'));
})();`
	// Der Player ist zu groß für eine Befehlszeile (node -e): als Datei ausführen.
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node fehlt")
	}
	f := filepath.Join(t.TempDir(), "player_hooks.js")
	if err := os.WriteFile(f, []byte(harness), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(node, f).CombinedOutput(); err != nil || strings.TrimSpace(string(out)) != "" {
		t.Fatalf("node: %v\n%s", err, out)
	}
}

// Wächter für pdh-schoner.js: kein Ausweis aus Cookies, kein Kennwort im Speicher oder in der Konsole, kein
// HTML aus Daten, Nachrichten nur an die eigene Herkunft; der Player muss fehlen dürfen (K1) und bekommt immer
// eine Adresse (K6); die Seite bindet den Player vor dem eigenen Skript ein.
func TestSaverScriptRules(t *testing.T) {
	js := readStatic(t, "../../web/static/ui/pdh-schoner.js")
	for _, bad := range []string{"document.cookie", "pdh_saver", "pdh_token", "innerHTML", "outerHTML", "insertAdjacentHTML", "console.", "localStorage", "'*'", `"*"`, "eval(", "kennwort=", "?kennwort"} {
		if strings.Contains(js, bad) {
			t.Errorf("pdh-schoner.js enthält %q", bad)
		}
	}
	for i, line := range strings.Split(js, "\n") {
		if strings.Contains(line, "postMessage(") && !strings.Contains(line, "location.origin") {
			t.Errorf("Zeile %d: postMessage ohne location.origin: %s", i+1, strings.TrimSpace(line))
		}
		if strings.Contains(line, "sessionStorage.") && !strings.Contains(line, "RELOAD_KEY") {
			t.Errorf("Zeile %d: sessionStorage nur für den Neulade-Zähler: %s", i+1, strings.TrimSpace(line))
		}
	}
	for _, want := range []string{"!window.pdhSlides", "url: '/schoner/slides.json'", "interactive: false", "onResponse:", "onReload:",
		"'/schoner/entsperren'", "'Content-Type': 'application/json'", "{ pdhSaver: kind }"} {
		if !strings.Contains(js, want) {
			t.Errorf("pdh-schoner.js ohne %q", want)
		}
	}
	page := readStatic(t, "../../web/templates/screensaver.gohtml")
	i, j, k := strings.Index(page, `uiURL "pdh-slides.js"`), strings.Index(page, `uiURL "pdh-schoner.js"`), strings.Index(page, `uiURL "pdh-slides.css"`)
	if i < 0 || j < 0 || k < 0 || j < i {
		t.Error("screensaver.gohtml: pdh-slides.css/js mit uiURL und pdh-slides.js vor pdh-schoner.js einbinden")
	}
	if !strings.Contains(page, "document.documentElement") || !strings.Contains(page, `html[data-style="fiori"]`) {
		t.Error("screensaver.gohtml: eigener Kopf ohne data-style bzw. Fiori-Regeln")
	}
}

// bootOf: Datenblock pdh-boot einer gerenderten Seite.
func bootOf(t *testing.T, page string) map[string]any {
	t.Helper()
	const open = `<script id="pdh-boot" type="application/json">`
	i := strings.Index(page, open)
	if i < 0 {
		t.Fatal("pdh-boot fehlt")
	}
	rest := page[i+len(open):]
	j := strings.Index(rest, "</script>")
	if j < 0 {
		t.Fatal("pdh-boot ohne Ende")
	}
	m := map[string]any{}
	if err := json.Unmarshal([]byte(rest[:j]), &m); err != nil {
		t.Fatalf("pdh-boot: %v\n%s", err, rest[:j])
	}
	return m
}

// GET /schoner durch den Router: ohne Ausweis nur Uhr und Logo, mit Sperr-Ausweis Name (maskiert), Sperrfrist und
// Ebene; nie ein Cookie, der Kopf wie bisher (frame-ancestors 'self').
func TestSaverPageHandler(t *testing.T) {
	h := saverRouteHandler()
	const uid = "01a18200-0000-7000-8000-00000000c0de"
	h.userByIDFn = func(_ context.Context, id string) (*users.User, error) {
		if id != uid {
			return nil, pgx.ErrNoRows
		}
		return &users.User{ID: uid, FirstName: "<i>Anna", LastName: "Prüf", Active: true}, nil
	}
	rt := h.Routes()
	now := time.Now()
	check := func(name string, w interface {
		Result() *http.Response
	}, body string) {
		t.Helper()
		res := w.Result()
		if res.StatusCode != http.StatusOK || res.Header.Get("Content-Security-Policy") != "frame-ancestors 'self'; frame-src 'self'" ||
			res.Header.Get("Cache-Control") != "no-store" || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/html") {
			t.Errorf("%s: %d CSP=%q", name, res.StatusCode, res.Header.Get("Content-Security-Policy"))
		}
		if n := len(res.Cookies()); n != 0 {
			t.Errorf("%s: %d Cookies gesetzt", name, n)
		}
		if !strings.Contains(body, `id="g-stage"`) || !strings.Contains(body, `data-frame-csp="frame-src &#39;self&#39;"`) {
			t.Errorf("%s: Bühne fehlt oder frame-src passt nicht zum Kopf", name)
		}
	}

	w := saverServe(rt, "GET", "/schoner", "")
	body := w.Body.String()
	check("ohne Ausweis", w, body)
	b := bootOf(t, body)
	if b["pass"] != false || b["locked"] != false || b["layer"] != false || b["wake"] != false {
		t.Errorf("ohne Ausweis: %v", b)
	}
	if strings.Contains(body, `autocomplete="current-password"`) {
		t.Error("ohne Sperre kein Kennwortfeld")
	}

	raw, err := h.issueSaverPass(saverPass{LockUser: uid, LockFP: strings.Repeat("ab", 32), LockUntil: now.Add(30 * time.Minute), Exp: now.Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	w = saverServe(rt, "GET", "/schoner?ebene=1", "", &http.Cookie{Name: saverPassCookie, Value: raw})
	body = w.Body.String()
	check("gesperrt", w, body)
	b = bootOf(t, body)
	if b["pass"] != true || b["locked"] != true || b["layer"] != true || b["wake"] != true || b["lockName"] != "<i>Anna Prüf" || b["card"] != false {
		t.Errorf("gesperrt: %v", b)
	}
	// K1: Restdauer vom Server gerechnet (Sekunden), kein Zeitpunkt – die Uhr des Geräts zählt nicht
	if ll, ok := b["lockLeft"].(float64); !ok || ll < 30*60-5 || ll > 30*60 {
		t.Errorf("lockLeft = %v", b["lockLeft"])
	}
	if _, ok := b["lockUntil"]; ok {
		t.Error("pdh-boot nennt noch den Zeitpunkt lockUntil")
	}
	if !strings.Contains(body, "&lt;i&gt;Anna Prüf") || strings.Contains(body, "<i>Anna") {
		t.Error("Name nicht maskiert")
	}
	if !strings.Contains(body, `autocomplete="current-password"`) || strings.Contains(body, `id="sv-mode"`) {
		t.Error("gesperrt: Kennwortfeld fehlt oder Karte angeboten, obwohl sie hier nicht gilt")
	}
	// Karte nur, wo sie nach den Netz-Einstellungen gilt (ohne Einstellung: private Adressen)
	r := httptest.NewRequest("GET", "/schoner", nil)
	r.RemoteAddr = "192.168.1.20:4000"
	r.AddCookie(&http.Cookie{Name: saverPassCookie, Value: raw})
	rec := httptest.NewRecorder()
	rt.ServeHTTP(rec, r)
	if b := bootOf(t, rec.Body.String()); b["card"] != true || !strings.Contains(rec.Body.String(), `id="sv-mode"`) {
		t.Errorf("Karte aus dem Kartennetz: %v", b["card"])
	}

	// gesperrte Person unbekannt: wie abgemeldet (Aufwecken führt zur Anmeldung)
	raw2, _ := h.issueSaverPass(saverPass{LockUser: "01a18200-0000-7000-8000-00000000dead", LockFP: strings.Repeat("cd", 32), LockUntil: now.Add(time.Minute), Exp: now.Add(time.Hour)})
	w = saverServe(rt, "GET", "/schoner", "", &http.Cookie{Name: saverPassCookie, Value: raw2})
	if b := bootOf(t, w.Body.String()); b["locked"] != false || b["pass"] != true {
		t.Errorf("unbekannte Person: %v", b)
	}
	// ausgeschaltet: keine Folienschau, gesperrte Person kann trotzdem entsperren
	h.saverCache.set(saverSettings{On: false, IdleMin: 10, LockMin: 60, PassHours: 12, Wake: true})
	w = saverServe(rt, "GET", "/schoner", "", &http.Cookie{Name: saverPassCookie, Value: raw})
	if b := bootOf(t, w.Body.String()); b["pass"] != false || b["locked"] != true || b["wake"] != false {
		t.Errorf("ausgeschaltet: %v", b)
	}
}
