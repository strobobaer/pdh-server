package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"pdh/internal/core/users"
	"pdh/internal/ha"
)

// Wächter für cloudflared (cloudflared_watch.go): Attrappe des Update-Agenten, Rechte über mwHandler,
// Einstellungen im Speicher (h.memSettings), keine Datenbank.

type cfdNote struct {
	mu   sync.Mutex
	ids  [][]string
	body []string
}

func (n *cfdNote) fn(_ context.Context, ids []string, body string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.ids = append(n.ids, ids)
	n.body = append(n.body, body)
}

func (n *cfdNote) count() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return len(n.body)
}

func cfdWatchHandler(t *testing.T, over map[string]any) (*Handler, *mwAgent, *cfdNote) {
	t.Helper()
	h, a := cfdTestHandler(t, cfdStatus(over))
	n := &cfdNote{}
	h.cfdNotify = n.fn
	h.cfdAdminIDs = func(context.Context) []string { return []string{"A"} }
	h.cfdCandidates = func(context.Context) []string { return nil }
	h.cfdScopeAll = func(_ context.Context, id string) bool { return id == "A" }
	h.cfdServerCfg = func(context.Context, string) bool { return true }
	return h, a, n
}

func cfdLastRunMap(outcome string) map[string]any {
	return map[string]any{"id": "cfd-1", "kind": "aktualisieren", "from": "2026.11.2", "to": "2026.12.0",
		"outcome": outcome, "message": "", "journal": "", "console_cmd": "sudo dpkg -i /opt/pdh/cloudflared_2026.11.2.deb",
		"at": time.Now().Format(time.RFC3339), "ok": outcome == "ok"}
}

func TestCloudflaredWatchLogsOnce(t *testing.T) {
	h, _, n := cfdWatchHandler(t, map[string]any{"last_run": cfdLastRunMap("ok")})
	_ = h.setUpdateSetting(context.Background(), h.cfdLoggedKey(), "alt")
	lr := &cfdAgentLastRun{ID: "cfd-1", Kind: "aktualisieren", From: "2026.11.2", To: "2026.12.0", Outcome: "ok"}
	ctx := context.Background()
	if !h.cfdLogLastRun(ctx, lr) {
		t.Fatal("erster Lauf nicht gemeldet")
	}
	if got := h.getUpdateSetting(ctx, h.cfdLoggedKey(), ""); got != "cfd-1" {
		t.Errorf("Setting %q, erwartet cfd-1", got)
	}
	if h.cfdLogLastRun(ctx, lr) {
		t.Error("gleicher Lauf zweimal gemeldet")
	}
	if n.count() != 0 {
		t.Errorf("ok benachrichtigt niemanden: %d", n.count())
	}
	// über den Wächter: kein zweites Mal
	h.cfdWatchOnce(ctx)
	if got := h.getUpdateSetting(ctx, h.cfdLoggedKey(), ""); got != "cfd-1" {
		t.Errorf("Setting nach Watch %q", got)
	}
}

func TestCloudflaredWatchSettingFailsNoMessage(t *testing.T) {
	// Das Setting wird vor der Meldung geschrieben; scheitert das, gibt es weder Zeile noch Nachricht.
	h, _, n := cfdWatchHandler(t, nil)
	_ = h.setUpdateSetting(context.Background(), h.cfdLoggedKey(), "alt")
	ctx := context.Background()
	lr := &cfdAgentLastRun{ID: "cfd-9", From: "a", To: "b", Outcome: "gestoert", ConsoleCmd: "x"}
	h.cfdSetSetting = func(context.Context, string, string) error { return errors.New("Datenbank weg") }
	if h.cfdLogLastRun(ctx, lr) || n.count() != 0 {
		t.Fatalf("trotz Fehler gemeldet: %d", n.count())
	}
	h.cfdSetSetting = nil
	// Das Setting steht vor der Nachricht
	h.cfdNotify = func(c context.Context, ids []string, body string) {
		if h.getUpdateSetting(c, h.cfdLoggedKey(), "") != "cfd-9" {
			t.Error("Nachricht vor dem Setting")
		}
		n.fn(c, ids, body)
	}
	if !h.cfdLogLastRun(ctx, lr) || n.count() != 1 {
		t.Fatalf("nicht gemeldet: %d", n.count())
	}
	if h.cfdLogLastRun(ctx, &cfdAgentLastRun{ID: "cfd-10"}) {
		t.Error("Lauf ohne Ausgang gemeldet")
	}
}

func TestCloudflaredWatchNotifiesOnFailure(t *testing.T) {
	ctx := context.Background()
	h, _, n := cfdWatchHandler(t, nil)
	_ = h.setUpdateSetting(context.Background(), h.cfdLoggedKey(), "alt")
	cmd := "sudo dpkg -i /opt/pdh/cloudflared_2026.11.2.deb && sudo systemctl restart cloudflared"
	if !h.cfdLogLastRun(ctx, &cfdAgentLastRun{ID: "g1", From: "2026.11.2", To: "2026.12.0", Outcome: "gestoert", ConsoleCmd: cmd}) {
		t.Fatal("gestoert nicht gemeldet")
	}
	if n.count() != 1 {
		t.Fatalf("Nachrichten: %d", n.count())
	}
	want := "Tunnel gestört: cloudflared 2026.12.0 ist gescheitert, und der Rückfall auf 2026.11.2 hat nicht geklappt. Das PDH ist von außen vermutlich nicht erreichbar. Befehl für die Konsole im Haus: " + cmd
	if n.body[0] != want {
		t.Errorf("Text:\n%q\nerwartet:\n%q", n.body[0], want)
	}
	if len(n.ids[0]) != 1 || n.ids[0][0] != "A" {
		t.Errorf("Empfänger %v", n.ids[0])
	}
	// unklar: ebenso
	h.cfdLogLastRun(ctx, &cfdAgentLastRun{ID: "u1", From: "a", To: "b", Outcome: "unklar", ConsoleCmd: "c"})
	if n.count() != 2 || !strings.HasPrefix(n.body[1], "Tunnel gestört: cloudflared b") {
		t.Errorf("unklar: %v", n.body)
	}
	// zurück: mit Grund aus Failed (Version == To)
	failed := []cfdAgentFailed{{Version: "x", Reason: "falsch"}, {Version: "2026.12.0", Reason: "Tunnel kam nicht hoch"}}
	if !h.cfdLogRun(ctx, &cfdAgentLastRun{ID: "z1", From: "2026.11.2", To: "2026.12.0", Outcome: "zurueck"}, failed) {
		t.Fatal("zurueck nicht gemeldet")
	}
	wantZ := "cloudflared 2026.12.0 ist gescheitert (Tunnel kam nicht hoch). Das PDH hat 2026.11.2 wieder eingespielt. Details: Server-Einstellungen → Cloudflare-Tunnel."
	if n.count() != 3 || n.body[2] != wantZ {
		t.Errorf("zurueck: %q", n.body[len(n.body)-1])
	}
	// ok, fehlgeschlagen, abgebrochen: niemand benachrichtigt
	for i, o := range []string{"ok", "fehlgeschlagen", "abgebrochen"} {
		h.cfdLogLastRun(ctx, &cfdAgentLastRun{ID: "n" + o, From: "a", To: "b", Outcome: o})
		if n.count() != 3 {
			t.Errorf("%d %s: benachrichtigt (%d)", i, o, n.count())
		}
	}
}

func TestCloudflaredWatchRecipientsEverywhere(t *testing.T) {
	ctx := context.Background()
	h := mwHandler()
	h.cfdAdminIDs = func(context.Context) []string { return []string{"A"} }
	h.cfdCandidates = func(context.Context) []string { return []string{"A", "B", "C"} }
	h.cfdScopeAll = func(_ context.Context, id string) bool { return id != "C" } // C nur in einer Abteilung
	h.cfdServerCfg = func(context.Context, string) bool { return true }
	got := h.cfdRecipients(ctx)
	if len(got) != 2 || got[0] != "A" || got[1] != "B" {
		t.Errorf("Empfänger %v, erwartet [A B]", got)
	}
	// ohne Datenbank und ohne Nähte: keine Panik, niemand
	h2 := mwHandler()
	if got := h2.cfdRecipients(ctx); len(got) != 0 {
		t.Errorf("ohne Datenbank: %v", got)
	}
	if got := h2.cfdFilterEverywhere(ctx, []string{"X"}); len(got) != 0 {
		t.Errorf("Filter ohne rbac nahm auf: %v", got)
	}
}

func TestCloudflaredWatchSkipsMirror(t *testing.T) {
	h, a, _ := cfdWatchHandler(t, map[string]any{"broken": true})
	h.cfdWarn.Store("alt")
	h.mirror = MirrorInfo{On: true}
	h.cfdWatchOnce(context.Background())
	if a.callsTo("GET /v1/cloudflared/status") != 0 {
		t.Error("Agent am Spiegel gefragt")
	}
	if h.cfdWarnGet() != "" {
		t.Errorf("Warnung am Spiegel: %q", h.cfdWarnGet())
	}
}

func TestCloudflaredWarnState(t *testing.T) {
	ctx := context.Background()
	h, a, _ := cfdWatchHandler(t, map[string]any{"broken": true, "last_run": cfdLastRunMap("gestoert")})
	h.cfdWatchOnce(ctx)
	if !strings.HasPrefix(h.cfdWarnGet(), "Tunnel gestört: cloudflared läuft nicht richtig – Server-Einstellungen › Cloudflare-Tunnel") {
		t.Fatalf("Warnung %q", h.cfdWarnGet())
	}
	// der Lauf ist schon gemeldet, die Warnung wird trotzdem gesetzt
	h.cfdWarn.Store("")
	h.cfdWatchOnce(ctx)
	if h.cfdWarnGet() == "" {
		t.Error("Warnung hängt an last_logged")
	}
	if a.callsTo("GET /v1/cloudflared/status") != 2 {
		t.Errorf("Aufrufe: %v", a.callList())
	}
	// kurzer Weg ?kurz=1
	var hit bool
	for _, c := range a.callList() {
		_ = c
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit = r.URL.Query().Get("kurz") == "1"
		_, _ = w.Write([]byte(cfdStatus(map[string]any{"broken": false})))
	}))
	defer srv.Close()
	h.updateAgentURL = srv.URL
	// Broken false im nächsten Lauf: leer
	h.cfdWatchOnce(ctx)
	if !hit || h.cfdWarnGet() != "" {
		t.Errorf("kurz=%v, Warnung %q", hit, h.cfdWarnGet())
	}
	// Agent weg: bisherige Warnung bleibt; 404: leer; ohne Agent: leer
	h.cfdWarn.Store("x")
	h.updateAgentURL = "http://127.0.0.1:1"
	h.cfdWatchOnce(ctx)
	if h.cfdWarnGet() != "x" {
		t.Errorf("Warnung bei Fehler verändert: %q", h.cfdWarnGet())
	}
	a.mu.Lock()
	a.replies["GET /v1/cloudflared/status"] = fakeReply{404, `{}`}
	a.mu.Unlock()
	startMWAgent(t, h, a)
	h.cfdWatchOnce(ctx)
	if h.cfdWarnGet() != "" {
		t.Errorf("Warnung bei 404: %q", h.cfdWarnGet())
	}
	h.cfdWarn.Store("x")
	h.updateAgentURL = ""
	h.cfdWatchOnce(ctx)
	if h.cfdWarnGet() != "" {
		t.Errorf("Warnung ohne Agent: %q", h.cfdWarnGet())
	}
}

func TestCloudflaredWarnTextRule(t *testing.T) {
	if cfdWarnText(&cfdAgentStatus{Broken: false}) != "" || cfdWarnText(nil) != "" {
		t.Error("Warnung ohne Broken")
	}
}

func cfdMaintGet(h *Handler, tok string) map[string]any {
	hd, _ := maintPlain(h)
	rec := maintDo(hd, maintReq{method: "GET", path: "/wartung/status", tok: tok})
	var m map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &m)
	return m
}

func TestMaintStatusCfdWarn(t *testing.T) {
	h, _ := maintTestHandler(t, ha.UpdateView{})
	h.hasPermHook = func(r *http.Request, perm string) bool { return getUser(r).ID == "admin" }
	h.cfdWarn.Store("Tunnel gestört: Text")
	if m := cfdMaintGet(h, maintToken(t, "admin", time.Now())); m["cfd_warn"] != "Tunnel gestört: Text" {
		t.Errorf("mit Zugang: %v", m)
	}
	if m := cfdMaintGet(h, maintToken(t, "erika", time.Now())); m["cfd_warn"] != nil {
		t.Errorf("ohne Zugang: %v", m)
	}
	if m := cfdMaintGet(h, ""); m["cfd_warn"] != nil || m["locked"] != false {
		t.Errorf("ohne Anmeldung: %v", m)
	}
	h.cfdWarn.Store("")
	if m := cfdMaintGet(h, maintToken(t, "admin", time.Now())); m["cfd_warn"] != nil {
		t.Errorf("ohne Warnung: %v", m)
	}
}

func TestMaintStatusCfdWarnLocked(t *testing.T) {
	h, _ := maintTestHandler(t, lockedView())
	h.hasPermHook = func(r *http.Request, perm string) bool { return getUser(r).ID == "admin" }
	h.cfdWarn.Store("Tunnel gestört: Text")
	m := cfdMaintGet(h, maintToken(t, "admin", time.Now()))
	if m["locked"] != true || m["cfd_warn"] != "Tunnel gestört: Text" {
		t.Errorf("gesperrt mit Zugang: %v", m)
	}
	m = cfdMaintGet(h, maintToken(t, "erika", time.Now()))
	if m["locked"] != true || m["cfd_warn"] != nil {
		t.Errorf("gesperrt ohne Zugang: %v", m)
	}
}

func TestFrameScriptShowsCfdWarn(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "web", "static", "ui", "pdh-frame.js"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	i := strings.Index(s, "addEventListener('pdh:maint'")
	if i < 0 {
		t.Fatal("kein pdh:maint-Hörer")
	}
	j := strings.Index(s[i:], "});")
	body := s[i : i+j]
	if strings.Contains(body, "innerHTML") {
		t.Errorf("Hörer schreibt HTML:\n%s", body)
	}
	// Verhalten: den Hörer mit einer Attrappe ausführen
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht gefunden")
	}
	k := strings.Index(s, "var mirrorText")
	e := strings.Index(s, "// ── Bänder schieben")
	if k < 0 || e < k {
		t.Fatal("Hörer-Abschnitt nicht gefunden")
	}
	dir := t.TempDir()
	part := filepath.Join(dir, "part.js")
	if err := os.WriteFile(part, []byte(s[k:e]), 0o644); err != nil {
		t.Fatal(err)
	}
	harness := filepath.Join(dir, "h.js")
	if err := os.WriteFile(harness, []byte(cfdFrameHarness), 0o644); err != nil {
		t.Fatal(err)
	}
	outB, err := exec.Command(node, harness, part).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, outB)
	}
	var got map[string]struct {
		Text   string `json:"text"`
		Hidden bool   `json:"hidden"`
	}
	if err := json.Unmarshal(outB, &got); err != nil {
		t.Fatalf("Ausgabe: %v\n%s", err, outB)
	}
	const w = "Tunnel gestört: <b>x</b>"
	if g := got["nur"]; g.Text != w || g.Hidden {
		t.Errorf("nur Warnung: %+v", g)
	}
	if g := got["mit"]; g.Text != "Update läuft – PDH ist gleich kurz weg · Spiegel · "+w || g.Hidden {
		t.Errorf("Warnung neben Update und Spiegel: %+v", g)
	}
	if g := got["leer"]; !g.Hidden {
		t.Errorf("ohne Warnung sichtbar: %+v", g)
	}
}

const cfdFrameHarness = `
const fs = require('fs'), vm = require('vm');
const src = fs.readFileSync(process.argv[2], 'utf8');
function run(mirror, v) {
  const warn = { textContent: mirror, title: '', hidden: true };
  let handler = null;
  const ctx = { $: sel => sel === '#frame-warn' ? warn : null, T: s => s,
    document: { addEventListener: (t, f) => { if (t === 'pdh:maint') handler = f; } } };
  vm.createContext(ctx);
  vm.runInContext(src, ctx);
  handler({ detail: v });
  return { text: warn.textContent, hidden: warn.hidden };
}
console.log(JSON.stringify({
  nur: run('', { locked: false, cfd_warn: 'Tunnel gestört: <b>x</b>' }),
  mit: run('Spiegel', { locked: true, cfd_warn: 'Tunnel gestört: <b>x</b>' }),
  leer: run('', { locked: false }),
}));
`

const cfdFooterHarness = `
const fs = require('fs'), vm = require('vm');
const src = fs.readFileSync(process.argv[2], 'utf8');
function run(opts) {
  const timers = [];
  const footer = { _c: new Set(opts.footer || ['ok']), classList: null };
  footer.classList = { contains: c => footer._c.has(c), add() {}, remove() {}, toggle() {} };
  const text = { textContent: opts.text === undefined ? 'Bereit' : opts.text };
  const act = { textContent: '' };
  const band = { hidden: true, classList: { add() {}, remove() {}, toggle() {} }, querySelector: () => act };
  const calls = [];
  const doc = {
    hidden: false, documentElement: { classList: { contains: () => false, toggle() {} } },
    getElementById(id) {
      if (id === 'maint-band') return band;
      if (id === 'maint-band-text') return { textContent: '' };
      if (id === 'global-status-footer') return footer;
      if (id === 'footer-status-text') return text;
      if (id === 'frame-warn') return opts.frameWarn ? {} : null;
      return null;
    },
    addEventListener() {}, dispatchEvent() {},
  };
  const ctx = { document: doc, pdhT: s => s, confirm: () => true, console, Date,
    CustomEvent: function () {}, location: {},
    setTimeout: (f, ms) => { timers.push(f); return timers.length; }, clearTimeout() {}, setInterval: () => 1, clearInterval() {},
    setGlobalStatus: (...a) => { calls.push(a); text.textContent = a[1]; footer._c.clear(); footer._c.add(a[0]); },
    fetch: async () => ({ json: async () => opts.v, headers: { get: () => '' } }) };
  vm.createContext(ctx);
  vm.runInContext(src, ctx);
  return { timers, calls, text, opts, footer, async step(v) { opts.v = v; await timers[timers.length - 1](); } };
}
(async () => {
  const out = {};
  async function poll(name, opts) {
    const r = run(opts);
    await r.step(opts.v); // erster Abruf
    out[name] = { calls: r.calls, text: r.text.textContent };
    return r;
  }
  await poll('warn', { v: { locked: false, active: false, cfd_warn: 'Tunnel gestört: X' } });
  await poll('busy', { v: { locked: false, cfd_warn: 'Tunnel gestört: X' }, footer: ['busy'] });
  await poll('error', { v: { locked: false, cfd_warn: 'Tunnel gestört: X' }, footer: ['error'] });
  { // frische Erfolgsmeldung bleibt beim ersten Abruf, beim zweiten (gleicher Text) wird sie ersetzt
    const r = run({ v: {}, text: 'Gespeichert' });
    await r.step({ locked: false, cfd_warn: 'Tunnel gestört: X' });
    const erst = r.calls.length;
    await r.step({ locked: false, cfd_warn: 'Tunnel gestört: X' });
    out.fremdErfolg = { calls: r.calls, erst };
  }
  { // Text A, dann B, dann B: B wird erst beim zweiten Abruf ersetzt
    const r = run({ v: {}, text: 'A' });
    const w = { locked: false, cfd_warn: 'Tunnel gestört: X' };
    await r.step(w);
    r.text.textContent = 'B';
    await r.step(w);
    const nachB1 = r.calls.length;
    await r.step(w);
    out.abb = { calls: r.calls, nachB1 };
  }
  { // Warnung endet zwischen den Abrufen: der gemerkte Text zählt nicht mehr
    const r = run({ v: {}, text: 'A' });
    const w = { locked: false, cfd_warn: 'Tunnel gestört: X' };
    await r.step(w);
    await r.step({ locked: false });
    await r.step(w);
    out.zuruecksetzen = { calls: r.calls };
  }
  await poll('fremdFehler', { v: { locked: false, cfd_warn: 'Tunnel gestört: X' }, footer: ['error'], text: 'Fehler' });
  { // fremde Warnung bleibt; ist sie weg (ok), erscheint die Warnung beim nächsten Takt
    const r = run({ v: {}, footer: ['warn'], text: 'Etwas anderes' });
    await r.step({ locked: false, cfd_warn: 'Tunnel gestört: X' });
    const vorher = r.calls.length;
    r.footer._c.clear(); r.footer._c.add('ok');
    await r.step({ locked: false, cfd_warn: 'Tunnel gestört: X' }); // Text ist jetzt ok, aber neu: bleibt
    await r.step({ locked: false, cfd_warn: 'Tunnel gestört: X' }); // beim nächsten Abruf ersetzt
    out.wieder = { calls: r.calls, vorher };
  }
  await poll('fremdWarn', { v: { locked: false, cfd_warn: 'Tunnel gestört: X' }, footer: ['warn'], text: 'Etwas anderes' });
  { const r = run({ v: {} }); await r.step({ locked: false, cfd_warn: 'Tunnel gestört: X' }); await r.step({ locked: false, cfd_warn: 'Tunnel gestört: X' }); out.eigen = { calls: r.calls }; }
  await poll('frame', { v: { locked: false, cfd_warn: 'Tunnel gestört: X' }, frameWarn: true });
  await poll('leer-fremd', { v: { locked: false }, text: 'anderer Text' });
  // Warnung gesetzt, danach leer: der eigene Text wird zurückgenommen
  const r = run({ v: {} });
  await r.step({ locked: false, cfd_warn: 'Tunnel gestört: X' });
  await r.step({ locked: false });
  out.zurueck = { calls: r.calls };
  // ein fremder Text in der Fußleiste bleibt
  const r2 = run({ v: {} });
  await r2.step({ locked: false, cfd_warn: 'Tunnel gestört: X' });
  r2.text.textContent = 'Speichern …';
  await r2.step({ locked: false });
  out.fremd = { calls: r2.calls };
  console.log(JSON.stringify(out));
})();
`

func TestClassicFooterShowsCfdWarn(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "web", "static", "ui", "pdh-maint-band.js"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	i := strings.Index(s, "function cfdWarnFooter")
	if i < 0 {
		t.Fatal("cfdWarnFooter fehlt")
	}
	fn := s[i : i+strings.Index(s[i:], "\n  document.addEventListener")]
	for _, want := range []string{"setGlobalStatus('warn'", "getElementById('frame-warn')", "classList.contains('ok')", "setGlobalStatus('ok', 'Bereit', 100, 'Keine Fehler')"} {
		if !strings.Contains(fn, want) {
			t.Errorf("cfdWarnFooter ohne %s", want)
		}
	}
	if strings.Contains(fn, "innerHTML") {
		t.Error("cfdWarnFooter schreibt HTML")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht gefunden")
	}
	dir := t.TempDir()
	harness := filepath.Join(dir, "h.js")
	if err := os.WriteFile(harness, []byte(cfdFooterHarness), 0o644); err != nil {
		t.Fatal(err)
	}
	outB, err := exec.Command(node, harness, filepath.Join("..", "..", "web", "static", "ui", "pdh-maint-band.js")).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, outB)
	}
	var out map[string]json.RawMessage
	if err := json.Unmarshal(outB, &out); err != nil {
		t.Fatalf("Ausgabe: %v\n%s", err, outB)
	}
	type res struct {
		Calls [][]any `json:"calls"`
		Text  string  `json:"text"`
	}
	get := func(k string) res {
		var r res
		_ = json.Unmarshal(out[k], &r)
		return r
	}
	if r := get("warn"); len(r.Calls) != 1 || r.Calls[0][0] != "warn" || r.Calls[0][1] != "Tunnel gestört: X" {
		t.Errorf("warn: %+v", r)
	}
	if r := get("zurueck"); len(r.Calls) != 2 || r.Calls[1][0] != "ok" || r.Calls[1][1] != "Bereit" {
		t.Errorf("zurueck: %+v", r.Calls)
	}
	if r := get("fremd"); len(r.Calls) != 1 {
		t.Errorf("fremder Text überschrieben: %+v", r.Calls)
	}
	// K9: zeigt die Fußleiste genau diesen Text schon als Warnung, wird nicht erneut gemeldet (sonst zählt
	// pdhStatus.said hoch und verschluckt eine gleichzeitige Ablehnungsmeldung)
	if r := get("eigen"); len(r.Calls) != 1 {
		t.Errorf("eigener Text unnötig erneuert: %+v", r.Calls)
	}
	var fe struct {
		Calls [][]any `json:"calls"`
		Erst  int     `json:"erst"`
	}
	_ = json.Unmarshal(out["fremdErfolg"], &fe)
	if fe.Erst != 0 || len(fe.Calls) != 1 || fe.Calls[0][0] != "warn" {
		t.Errorf("Erfolgstext: erster Abruf lässt stehen, zweiter ersetzt: %+v", fe)
	}
	var ab struct {
		Calls  [][]any `json:"calls"`
		NachB1 int     `json:"nachB1"`
	}
	_ = json.Unmarshal(out["abb"], &ab)
	if ab.NachB1 != 0 || len(ab.Calls) != 1 || ab.Calls[0][0] != "warn" {
		t.Errorf("A, B, B: B erst beim zweiten Abruf ersetzt: %+v", ab)
	}
	if r := get("zuruecksetzen"); len(r.Calls) != 0 {
		t.Errorf("nach Ende der Warnung gilt der gemerkte Text nicht mehr: %+v", r.Calls)
	}
	var wd struct {
		Calls  [][]any `json:"calls"`
		Vorher int     `json:"vorher"`
	}
	_ = json.Unmarshal(out["wieder"], &wd)
	if wd.Vorher != 0 || len(wd.Calls) != 1 || wd.Calls[0][0] != "warn" {
		t.Errorf("fremde Warnung bleibt, danach erscheint die Warnung: %+v", wd)
	}
	for _, k := range []string{"busy", "error", "frame", "leer-fremd", "fremdWarn", "fremdFehler"} {
		if r := get(k); len(r.Calls) != 0 {
			t.Errorf("%s: Fußleiste verändert: %+v", k, r.Calls)
		}
	}
}

// W1: Die zuletzt gemeldete Lauf-Kennung gilt je Server; der erste Lauf nach dem Update wird still übernommen.
func TestCloudflaredWatchMarkerPerServer(t *testing.T) {
	ctx := context.Background()
	run := map[string]any{"broken": true, "last_run": cfdLastRunMap("gestoert")}
	h, _, n := cfdWatchHandler(t, run)
	host := "pdh"
	h.cfdHost = func() string { return host }
	// Leeres Setting mit „gestört“: keine Nachricht, Warnung gesetzt
	h.cfdWatchOnce(ctx)
	if n.count() != 0 || h.cfdWarnGet() == "" {
		t.Fatalf("erster Lauf: %d Nachrichten, Warnung %q", n.count(), h.cfdWarnGet())
	}
	// ein neuer Lauf danach wird gemeldet; der andere Server übernimmt ihn still (Rollentausch)
	var a *mwAgent
	h, a, n = cfdWatchHandler(t, run)
	h.cfdHost = func() string { return host }
	_ = h.setUpdateSetting(ctx, h.cfdLoggedKey(), "alt")
	h.cfdWatchOnce(ctx)
	if n.count() != 1 {
		t.Fatalf("neuer Lauf nicht gemeldet: %d", n.count())
	}
	// jeder Server hat seine eigene Lauf-Kennung (der Agent führt je Server Buch): mit nur einem gemeinsamen
	// Schlüssel würde der Wechsel erneut melden
	ids := map[string]string{"pdh": "cfd-1", "pdh-server": "cfd-2"}
	for _, hn := range []string{"pdh-server", "pdh", "pdh-server"} {
		host = hn
		lr := cfdLastRunMap("gestoert")
		lr["id"] = ids[hn]
		a.mu.Lock()
		a.replies["GET /v1/cloudflared/status"] = fakeReply{200, cfdStatus(map[string]any{"broken": true, "last_run": lr})}
		a.mu.Unlock()
		h.cfdWatchOnce(ctx)
	}
	if n.count() != 1 {
		t.Errorf("nach dem Rollentausch %d Nachrichten", n.count())
	}
	// Noch kein Lauf beim ersten Tick: ein späterer Lauf wird trotzdem gemeldet
	h2, a2, n2 := cfdWatchHandler(t, map[string]any{})
	h2.cfdHost = func() string { return "pdh" }
	h2.cfdWatchOnce(ctx)
	a2.mu.Lock()
	a2.replies["GET /v1/cloudflared/status"] = fakeReply{200, cfdStatus(run)}
	a2.mu.Unlock()
	h2.cfdWatchOnce(ctx)
	if n2.count() != 1 {
		t.Errorf("späterer Lauf nach leerem ersten Tick: %d", n2.count())
	}
}

// K2: Sitzungsfälle von cfdWarnFor – kein Text für zurückgezogene Token, inaktive Konten, Terminalgeräte und
// den Systembenutzer; ein ungültiges Token erzeugt keine Warnung im Protokoll (die Seite fragt alle 15 s).
func TestCfdWarnForSessions(t *testing.T) {
	h, _ := maintTestHandler(t, ha.UpdateView{})
	h.hasPermHook = func(*http.Request, string) bool { return true }
	h.cfdWarn.Store("Tunnel gestört: Text")
	ok := maintToken(t, "admin", time.Now())
	if m := cfdMaintGet(h, ok); m["cfd_warn"] == nil {
		t.Fatalf("gültige Sitzung ohne Warnung: %v", m)
	}
	// zurückgezogen
	h.revokeSessionToken(context.Background(), ok, "admin", time.Now().Add(time.Hour))
	if m := cfdMaintGet(h, ok); m["cfd_warn"] != nil {
		t.Errorf("zurückgezogenes Token: %v", m)
	}
	// inaktives Konto
	h.userByIDFn = func(_ context.Context, id string) (*users.User, error) {
		return &users.User{ID: id, Role: users.RoleAdmin, Active: false}, nil
	}
	if m := cfdMaintGet(h, maintToken(t, "admin", time.Now().Add(time.Second))); m["cfd_warn"] != nil {
		t.Errorf("inaktives Konto: %v", m)
	}
	// Terminalgerät und Systembenutzer
	h.userByIDFn = func(_ context.Context, id string) (*users.User, error) {
		return &users.User{ID: id, Role: users.RoleAdmin, Active: true}, nil
	}
	dev := boardTestToken(t, jwt.MapClaims{"sub": "admin", "iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix(), "device": "d1"})
	if m := cfdMaintGet(h, dev); m["cfd_warn"] != nil {
		t.Errorf("Terminalgerät: %v", m)
	}
	if m := cfdMaintGet(h, maintToken(t, pdhSystemUserID, time.Now())); m["cfd_warn"] != nil {
		t.Errorf("Systembenutzer: %v", m)
	}
	// ungültiges und abgelaufenes Token: nichts im Protokoll
	var buf bytes.Buffer
	old := log.Logger
	log.Logger = zerolog.New(&buf)
	defer func() { log.Logger = old }()
	expired := boardTestToken(t, jwt.MapClaims{"sub": "admin", "iat": time.Now().Add(-2 * time.Hour).Unix(), "exp": time.Now().Add(-time.Hour).Unix()})
	for _, tok := range []string{expired, "kaputt"} {
		if m := cfdMaintGet(h, tok); m["cfd_warn"] != nil {
			t.Errorf("ungültiges Token: %v", m)
		}
	}
	if buf.Len() != 0 {
		t.Errorf("Protokoll bei ungültigem Token: %s", buf.String())
	}
}

// Nachprüfung K2: Ein erster Lauf ohne Ausgang markiert diesen Server als übernommen; sein Abschluss wird
// später gemeldet (nicht still übernommen).
func TestCloudflaredWatchOpenRunThenFailed(t *testing.T) {
	ctx := context.Background()
	h, _, n := cfdWatchHandler(t, nil)
	open := &cfdAgentLastRun{ID: "r1", From: "a", To: "b"}
	if h.cfdLogRun(ctx, open, nil) || n.count() != 0 {
		t.Fatal("Lauf ohne Ausgang gemeldet")
	}
	done := &cfdAgentLastRun{ID: "r1", From: "a", To: "b", Outcome: "gestoert", ConsoleCmd: "c"}
	if !h.cfdLogRun(ctx, done, nil) || n.count() != 1 {
		t.Fatalf("Abschluss nicht gemeldet: %d", n.count())
	}
	if h.cfdLogRun(ctx, done, nil) || n.count() != 1 {
		t.Errorf("zweimal gemeldet: %d", n.count())
	}
}

// K10: Empfänger sind nur Personen, die die Karte öffnen können: Recht überall und Zugang zu den Server-Einstellungen.
func TestCloudflaredWatchRecipientsNeedServerConfig(t *testing.T) {
	ctx := context.Background()
	h := mwHandler()
	h.cfdAdminIDs = func(context.Context) []string { return []string{"A", "D"} }
	h.cfdCandidates = func(context.Context) []string { return []string{"B", "C"} }
	h.cfdScopeAll = func(_ context.Context, id string) bool { return id != "C" }     // C nur in einer Abteilung
	h.cfdServerCfg = func(_ context.Context, id string) bool { return id != "B" }    // B ohne Server-Einstellungen
	got := h.cfdRecipients(ctx)
	if len(got) != 2 || got[0] != "A" || got[1] != "D" {
		t.Errorf("Empfänger %v, erwartet [A D]", got)
	}
}

// K11: Antwortet der Agent dauerhaft nicht, bleibt die Warnung nicht für immer stehen: nach 10 Minuten ohne
// Antwort steht dort „Stand unbekannt“.
func TestCloudflaredWatchSilentAgent(t *testing.T) {
	ctx := context.Background()
	h, a, _ := cfdWatchHandler(t, map[string]any{"broken": true, "last_run": cfdLastRunMap("gestoert")})
	h.cfdWatchOnce(ctx)
	if !strings.HasPrefix(h.cfdWarnGet(), "Tunnel gestört") {
		t.Fatalf("Warnung %q", h.cfdWarnGet())
	}
	a.mu.Lock()
	a.replies["GET /v1/cloudflared/status"] = fakeReply{500, "kaputt"}
	a.mu.Unlock()
	h.cfdWatchOnce(ctx) // gerade erst keine gültige Antwort: die Warnung bleibt
	if !strings.HasPrefix(h.cfdWarnGet(), "Tunnel gestört") {
		t.Errorf("nach einem Fehler: %q", h.cfdWarnGet())
	}
	h.cfdOKAt.Store(time.Now().Add(-11 * time.Minute).UnixNano())
	h.cfdWatchOnce(ctx)
	if got := h.cfdWarnGet(); got != "Stand von cloudflared unbekannt – Update-Agent antwortet nicht" {
		t.Errorf("nach 10 Minuten: %q", got)
	}
	// ohne vorherige Warnung gibt es keinen Alarm wegen Schweigens
	h2, a2, _ := cfdWatchHandler(t, map[string]any{})
	a2.mu.Lock()
	a2.replies["GET /v1/cloudflared/status"] = fakeReply{500, "kaputt"}
	a2.mu.Unlock()
	h2.cfdOKAt.Store(time.Now().Add(-time.Hour).UnixNano())
	h2.cfdWatchOnce(ctx)
	if got := h2.cfdWarnGet(); got != "" {
		t.Errorf("ohne Warnung: %q", got)
	}
	// eine gültige Antwort setzt alles zurück
	a.mu.Lock()
	a.replies["GET /v1/cloudflared/status"] = fakeReply{200, cfdStatus(map[string]any{})}
	a.mu.Unlock()
	h.cfdWatchOnce(ctx)
	if got := h.cfdWarnGet(); got != "" {
		t.Errorf("nach gültiger Antwort: %q", got)
	}
}
