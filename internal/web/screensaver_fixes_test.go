package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"golang.org/x/net/html"

	"pdh/internal/core/rbac"
	"pdh/internal/core/users"
)

// Korrekturrunde nach der Schlussprüfung (Bildschirmschoner Weg 1): Verhaltenstests der Skripte.

// jsPart: Ausschnitt einer Skriptdatei von from (einschließlich) bis to (ausschließlich).
func jsPart(t *testing.T, src, from, to string) string {
	t.Helper()
	src = strings.ReplaceAll(src, "\r\n", "\n")
	i := strings.Index(src, from)
	if i < 0 {
		t.Fatalf("Skript ohne %q", from)
	}
	j := strings.Index(src[i:], to)
	if j < 0 {
		t.Fatalf("Skript ohne %q nach %q", to, from)
	}
	return src[i : i+j]
}

// F2 (N2): Nur ein geladenes und gestartetes pdh-saver.js schaltet den alten Auto-Logout ab. Fehlt das Skript (404
// beim Rollentausch) oder bricht es beim Start ab, meldet pdh-app.js nach der alten Wartezeit ab.
func TestAutoLogoutWithoutSaverScript(t *testing.T) {
	app := readStatic(t, "../../web/static/ui/pdh-app.js")
	code := jsPart(t, app, "function pdhSaverOn()", "\n") + "\n" +
		jsPart(t, app, "// ── Auto-Logout nach Inaktivität", "// Reiter der rechten Seitenleiste")
	runNode(t, `const code = `+jsLit(code)+`;
const out = [];
const eq = (got, want, what) => { if (got !== want) out.push(what + ': ' + got + ' statt ' + want); };
function run(saverOn, saverScript) {
  const timers = [];
  const PDH_BOOT = { saver: { on: saverOn }, idleMinutes: 30, isSystemUser: false, isOverride: false, isAdmin: false };
  const window = { PDH_BOOT, location: '/tickets' };
  if (saverScript) window.pdhSaverActive = () => false;
  const document = { addEventListener() {} };
  new Function('window', 'PDH_BOOT', 'document', 'setTimeout', 'clearTimeout', 'location', 'fetch', 'alert', 'history', 'URLSearchParams', code)(
    window, PDH_BOOT, document, (f, ms) => { timers.push({ f, ms }); return timers.length; }, () => {},
    { search: '', pathname: '/tickets' }, () => Promise.reject(new Error('kein Netz')), () => {}, { replaceState() {} }, URLSearchParams);
  const last = timers[timers.length - 1];
  if (last) last.f();
  return { timers: timers.length, ms: last ? last.ms : 0, loc: window.location };
}
let r = run(true, false);
eq(r.timers > 0 && r.ms, 30 * 60000, 'Schoner an, Skript fehlt: Auto-Logout nach 30 min');
eq(r.loc, '/logout', 'Schoner an, Skript fehlt: abgemeldet');
r = run(true, true);
eq(r.timers, 0, 'Schoner an, Skript gestartet: kein Auto-Logout');
r = run(false, false);
eq(r.loc, '/logout', 'Schoner aus: Auto-Logout wie bisher');
if (out.length) console.log(out.join('\n'));`)
}

// jsLit: Go-Zeichenkette als JavaScript-Literal (JSON ist gültiges JavaScript).
func jsLit(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// F6 (N1, C-C1): Die Probe der Sitzung nennt den Schlüssel der angemeldeten Person – derselbe wie userKey in
// pdh-boot, nie die Kennung selbst. Ohne Anmeldung kein Schlüssel.
func TestAdminToolsActiveNamesOwnUserKey(t *testing.T) {
	h := &Handler{}
	ask := func(u *users.User) map[string]any {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/admin-tools/active", nil)
		if u != nil {
			req = req.WithContext(context.WithValue(req.Context(), "user", u))
		}
		rec := httptest.NewRecorder()
		h.AdminToolsActive(rec, req)
		var got map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	sum := sha256.Sum256([]byte("pdh-opened:u-123"))
	want := hex.EncodeToString(sum[:6])
	got := ask(&users.User{ID: "u-123", Role: users.RoleViewer})
	if got["user"] != want {
		t.Errorf("user = %v, want %s (userKey in pdh-boot)", got["user"], want)
	}
	if strings.Contains(fmt.Sprint(got), "u-123") {
		t.Errorf("Kennung im Klartext: %v", got)
	}
	if _, ok := ask(nil)["user"]; ok {
		t.Error("ohne Anmeldung ein Schlüssel")
	}
}

// F7 (N5): Die HMI-Anzeige trennt beim Anspringen des Schoners die Verbindung zur Anlage (sie liefe sonst hinter
// der Sperre weiter) und verbindet nach dem Entsperren neu (Entwurf 5.4 Punkt 3). Das Modul-Skript der Seite läuft
// mit einer Attrappe von noVNC (RFB) und der Maus-Leiste.
func TestHMIViewerDisconnectsOnSaver(t *testing.T) {
	tpl := readStatic(t, "../../web/templates/hmi_viewer.gohtml")
	code := jsPart(t, tpl, `<script type="module">`, "</script>")
	code = strings.TrimPrefix(code, `<script type="module">`)
	code = strings.Replace(code, "import { RFB } from '/vendor/novnc/rfb.min.js';", "", 1)
	code = strings.NewReplacer("{{.HMI.InfraID}}", "infra-1", "{{.HMI.ID}}", "hmi-1", "{{.Mode}}", "control").Replace(code)
	if strings.Contains(code, "{{") || strings.Contains(code, "import ") {
		t.Fatalf("Modul-Skript nicht ausführbar herausgelöst:\n%s", code)
	}
	runNode(t, `const code = `+jsLit(code)+`;
const out = [];
const eq = (got, want, what) => { if (String(got) !== String(want)) out.push(what + ': ' + got + ' statt ' + want); };
const el = () => ({ l: {}, addEventListener(t, f) { (this.l[t] = this.l[t] || []).push(f); }, replaceChildren() {}, setAttribute() {}, textContent: '', className: '' });
const els = {};
const docL = {};
const document = { getElementById: id => (els[id] = els[id] || el()), addEventListener: (t, f) => { (docL[t] = docL[t] || []).push(f); }, fullscreenElement: null };
const conns = [], mice = [];
class RFB {
  constructor(screen, url) { this.url = url; this.l = {}; this.closed = false; conns.push(this); }
  addEventListener(t, f) { (this.l[t] = this.l[t] || []).push(f); }
  disconnect() { if (this.closed) return; this.closed = true; (this.l.disconnect || []).forEach(f => f({ detail: { clean: true } })); }
  focus() {}
}
const window = { PdhHmiMouse: { attach: () => { const m = { destroyed: false, destroy() { this.destroyed = true; } }; mice.push(m); return m; } }, addEventListener() {} };
const saver = t => (docL['pdh:saver'] || []).forEach(f => f({ detail: { t } }));
new Function('RFB', 'document', 'window', 'location', 'fetch', 'PdhHmiMouse', code)(
  RFB, document, window, { protocol: 'http:', host: 'pdh.test' }, () => Promise.reject(new Error('kein Netz')), window.PdhHmiMouse);
(async () => {
  eq(conns.length, 1, 'verbunden');
  saver('start');
  await new Promise(r => setImmediate(r));
  eq(conns[0].closed, true, 'Schoner springt an: Verbindung getrennt');
  eq(mice[0] && mice[0].destroyed, true, 'Schoner springt an: Maus-Leiste weg');
  eq(conns.length, 1, 'während des Schoners keine neue Verbindung');
  saver('ende');
  eq(conns.length, 2, 'nach dem Entsperren neu verbunden');
  eq(conns[1] && conns[1].closed, false, 'neue Verbindung offen');
  saver('ende');
  eq(conns.length, 2, 'zweites ende ohne start: keine weitere Verbindung');
  if (out.length) console.log(out.join('\n'));
})();`)
}

// G6 (Codex F7, Claude K5): Der Viewer verpasst kein frühes start (Sperre schon aktiv, bevor das Modul läuft –
// dann gar nicht verbinden) und hört im Rahmen auf das oberste Fenster (dort läuft der Schoner).
func TestHMIViewerEarlyAndEmbeddedSaver(t *testing.T) {
	tpl := readStatic(t, "../../web/templates/hmi_viewer.gohtml")
	code := jsPart(t, tpl, `<script type="module">`, "</script>")
	code = strings.TrimPrefix(code, `<script type="module">`)
	code = strings.Replace(code, "import { RFB } from '/vendor/novnc/rfb.min.js';", "", 1)
	code = strings.NewReplacer("{{.HMI.InfraID}}", "infra-1", "{{.HMI.ID}}", "hmi-1", "{{.Mode}}", "control").Replace(code)
	runNode(t, `const code = `+jsLit(code)+`;
const out = [];
const eq = (got, want, what) => { if (String(got) !== String(want)) out.push(what + ': ' + got + ' statt ' + want); };
const el = () => ({ l: {}, addEventListener(t, f) { (this.l[t] = this.l[t] || []).push(f); }, replaceChildren() {}, setAttribute() {}, textContent: '', className: '' });
function run(opts) {
  const els = {}, conns = [];
  const mkDoc = () => { const d = { l: {}, fullscreenElement: null, getElementById: id => (els[id] = els[id] || el()), addEventListener: (t, f) => { (d.l[t] = d.l[t] || []).push(f); } }; d.fire = t => (d.l['pdh:saver'] || []).forEach(f => f({ detail: { t } })); return d; };
  const doc = mkDoc(), topDoc = opts.embedded ? mkDoc() : doc;
  class RFB {
    constructor() { this.l = {}; this.closed = false; conns.push(this); }
    addEventListener(t, f) { (this.l[t] = this.l[t] || []).push(f); }
    disconnect() { if (this.closed) return; this.closed = true; (this.l.disconnect || []).forEach(f => f({ detail: { clean: true } })); }
    focus() {}
  }
  const win = { addEventListener() {} };
  const top = opts.embedded ? { document: topDoc } : win;
  if (opts.locked) top.pdhSaverLocked = () => true;
  win.top = top;
  new Function('RFB', 'document', 'window', 'location', 'fetch', code)(RFB, doc, win, { protocol: 'http:', host: 'pdh.test' }, () => Promise.reject(new Error('kein Netz')));
  return { conns, doc, topDoc, top };
}
(async () => {
  // Sperre schon aktiv, bevor das Modul läuft: keine Verbindung hinter der Sperre
  let r = run({ locked: true });
  eq(r.conns.length, 0, 'Sperre schon aktiv: nicht verbinden');
  r.top.pdhSaverLocked = () => false;
  r.doc.fire('ende');
  eq(r.conns.length, 1, 'nach dem Entsperren verbunden');
  // eingebettet: das oberste Fenster entscheidet
  r = run({ embedded: true });
  eq(r.conns.length, 1, 'eingebettet verbunden');
  r.topDoc.fire('start');
  await new Promise(x => setImmediate(x));
  eq(r.conns[0].closed, true, 'eingebettet: Schoner oben trennt');
  r.topDoc.fire('ende');
  eq(r.conns.length, 2, 'eingebettet: nach dem Entsperren neu verbunden');
  r = run({ embedded: true, locked: true });
  eq(r.conns.length, 0, 'eingebettet, oben schon gesperrt: nicht verbinden');
  if (out.length) console.log(out.join('\n'));
})();`)
}

// F8 (N10, C-D1): Fehlt am Terminal der Player (pdh-slides.js beim Rollentausch nicht geladen), lädt die Seite nach
// einer Minute neu – im Schoner weckt bis dahin jede Berührung und jede Taste das Terminal wie sonst.
func TestTerminalWithoutPlayerWakes(t *testing.T) {
	src, err := os.ReadFile("../../web/static/terminal.js")
	if err != nil {
		t.Fatal(err)
	}
	runNode(t, extractJSFuncs(t, src, "withoutPlayer")+`
const out = [];
const eq = (got, want, what) => { if (String(got) !== String(want)) out.push(what + ': ' + got + ' statt ' + want); };
function env() {
  const e = { timers: [], l: {}, replaced: null, reloaded: false };
  e.win = { setTimeout: (f, ms) => { e.timers.push({ f, ms }); }, location: { reload: () => { e.reloaded = true; }, replace: u => { e.replaced = u; } } };
  e.doc = { addEventListener: (t, f) => { (e.l[t] = e.l[t] || []).push(f); } };
  e.fire = t => (e.l[t] || []).forEach(f => f({ type: t }));
  return e;
}
let e = env();
withoutPlayer(true, e.win, e.doc);
e.fire('pointerup');
eq(e.replaced, '/terminal/info', 'Schoner: Berührung weckt');
e = env();
withoutPlayer(true, e.win, e.doc);
e.fire('keydown');
eq(e.replaced, '/terminal/info', 'Schoner: Taste weckt');
eq(e.timers.length === 1 && e.timers[0].ms, 60000, 'Schoner: neu laden nach einer Minute');
e.timers[0].f();
eq(e.reloaded, true, 'neu geladen');
e = env();
withoutPlayer(false, e.win, e.doc);
e.fire('pointerup');
eq(e.replaced, null, 'globales Terminal: Berührung bleibt');
eq(e.timers.length, 1, 'globales Terminal: neu laden');
if (out.length) console.log(out.join('\n'));`)
}

// F13 (N11, C-C6): Auf der Seite „Rollen & Rechte“ zählt ein getippter, noch nicht gespeicherter Rang als Arbeit;
// nur die sofort speichernden Haken der Matrix nimmt der Schoner aus. Die gerenderte Seite wird ausgewertet (Attribute
// am Feld und an seinen Vorfahren) und saverFieldDirty aus pdh-saver.js darauf angewandt.
func TestRolesPageRankCountsAsWork(t *testing.T) {
	out := renderPage(t, loadTestTemplates(t), "roles", RolesPageData{
		Roles: []RoleColumn{
			{Role: &rbac.Role{ID: "r1", Key: "elektriker", Label: "Elektriker", Level: 10}, CanManage: true},
		},
		Matrix:           map[string]map[string]bool{},
		Departments:      []deptView{{ID: "d1", Name: "Elektro"}},
		RoleDepartments:  map[string]string{"r1": "d1"},
		PermissionGroups: []PermissionGroup{{Category: "Tickets", Permissions: []*rbac.Permission{{ID: "p1", Key: "tickets.view", Label: "Tickets ansehen"}}}},
		CanGrant:         map[string]bool{"tickets.view": true},
	})
	doc, err := html.Parse(strings.NewReader(out))
	if err != nil {
		t.Fatal(err)
	}
	attr := func(n *html.Node, k string) (string, bool) {
		for _, a := range n.Attr {
			if a.Key == k {
				return a.Val, true
			}
		}
		return "", false
	}
	type fieldInfo struct {
		Class, Type string
		Self, Above bool // data-saver-ignore am Feld bzw. an einem Vorfahren (oder role="search")
	}
	found := map[string]fieldInfo{}
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && (n.Data == "input" || n.Data == "select") {
			cls, _ := attr(n, "class")
			for _, want := range []string{"rl-in", "rl-sel", "pm-cb", "pm-gcb"} {
				if strings.Contains(" "+cls+" ", " "+want+" ") {
					fi := fieldInfo{Class: want, Type: n.Data}
					if v, ok := attr(n, "type"); ok {
						fi.Type = v
					}
					_, fi.Self = attr(n, "data-saver-ignore")
					for p := n.Parent; p != nil; p = p.Parent {
						_, ig := attr(p, "data-saver-ignore")
						if r, _ := attr(p, "role"); ig || r == "search" {
							fi.Above = true
						}
					}
					found[want] = fi
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	if len(found) != 4 {
		t.Fatalf("Felder der Seite: %+v", found)
	}
	js, _ := json.Marshal(found)
	saver := readStatic(t, "../../web/static/ui/pdh-saver.js")
	runNode(t, extractJSFuncs(t, []byte(saver), "saverFieldDirty", "saverValueChanged")+`
const found = `+string(js)+`;
const out = [];
const eq = (got, want, what) => { if (String(got) !== String(want)) out.push(what + ': ' + got + ' statt ' + want); };
function el(f, extra) {
  return Object.assign({ type: f.Type === 'select' ? 'select-one' : f.Type, value: '', defaultValue: '', disabled: false, form: null,
    dataset: f.Self ? { saverIgnore: '' } : {}, closest: () => (f.Above ? {} : null), getAttribute: () => null }, extra);
}
eq(saverFieldDirty(el(found['rl-in'], { value: '12', defaultValue: '10' })), true, 'getippter Rang zählt als Arbeit');
eq(saverFieldDirty(el(found['rl-in'], { value: '10', defaultValue: '10' })), false, 'unveränderter Rang');
eq(saverFieldDirty(el(found['pm-cb'], { checked: true, defaultChecked: false })), false, 'Haken der Matrix (speichert sofort)');
eq(saverFieldDirty(el(found['pm-gcb'], { checked: true, defaultChecked: false })), false, 'Gruppenhaken der Matrix');
const opts = [{ defaultSelected: true, selected: false }, { defaultSelected: false, selected: true }];
eq(saverFieldDirty(el(found['rl-sel'], { options: opts })), true, 'Abteilung gewählt, Speichern läuft noch');
if (out.length) console.log(out.join('\n'));`)
}

// F13: Nach dem Speichern der Abteilung einer Rolle gilt die neue Wahl als geladener Stand (defaultSelected) – sonst
// zählte die längst gespeicherte Auswahl als offene Eingabe.
func TestRolesSaveDepartmentMarksSaved(t *testing.T) {
	tpl := readStatic(t, "../../web/templates/roles.gohtml")
	fn := jsPart(t, tpl, "async function saveRoleDepartment(", "async function saveRoleLevel(")
	saver := readStatic(t, "../../web/static/ui/pdh-saver.js")
	runNode(t, extractJSFuncs(t, []byte(saver), "saverValueChanged")+fn+`
const out = [];
const eq = (got, want, what) => { if (String(got) !== String(want)) out.push(what + ': ' + got + ' statt ' + want); };
let status = 200;
global.fetch = async () => ({ ok: status < 400, status, text: async () => 'Fehler' });
global.alert = () => {};
global.location = { reload() {} };
const sel = { disabled: false, value: 'd2', options: [{ value: '', defaultSelected: false, selected: false }, { value: 'd1', defaultSelected: true, selected: false }, { value: 'd2', defaultSelected: false, selected: true }] };
(async () => {
  await saveRoleDepartment(sel, 'r1');
  eq(saverValueChanged(sel, 'select-one'), false, 'gespeichert: keine offene Eingabe');
  eq(sel.options[2].defaultSelected + '/' + sel.options[1].defaultSelected, 'true/false', 'Vorgabe = gespeicherte Wahl');
  if (out.length) console.log(out.join('\n'));
})();`)
}

// F13 (C-C7): Ein überholtes Hochladen (das Feld hat inzwischen neue Dateien) setzt die Marke „hochgeladen“ nicht –
// scheitert das neue, zählt das Feld weiter als offene Eingabe.
func TestUploadGenerationKeepsWork(t *testing.T) {
	src := readStatic(t, "../../web/static/ui/pdh-upload.js")
	fn := jsPart(t, src, "async function uploadFiles(", "async function deleteAttachment(")
	runNode(t, "let pdhUploadsRunning = 0;\n"+fn+`
const out = [];
const eq = (got, want, what) => { if (String(got) !== String(want)) out.push(what + ': ' + got + ' statt ' + want); };
global.document = { cookie: '', getElementById: () => null };
global.FormData = class { append() {} };
const pending = [];
global.fetch = () => new Promise(res => pending.push(res));
const input = { files: ['a'], dataset: { saverIgnore: '' } };
(async () => {
  const first = uploadFiles(input, 'ticket', 't1');
  input.files = ['b'];
  const second = uploadFiles(input, 'ticket', 't1');
  pending[0]({ json: async () => ({ data: [] }) }); // erstes (überholtes) gelingt
  await first;
  eq('saverIgnore' in input.dataset, false, 'überholtes Hochladen: Feld bleibt offene Eingabe');
  pending[1]({ json: async () => ({ error: 'zu groß' }) }); // neues scheitert
  await second;
  eq('saverIgnore' in input.dataset, false, 'neues gescheitert: Feld bleibt offene Eingabe');
  input.files = ['c'];
  const third = uploadFiles(input, 'ticket', 't1');
  pending[2]({ json: async () => ({ data: [] }) });
  await third;
  eq('saverIgnore' in input.dataset, true, 'jüngstes gelungen: keine offene Eingabe mehr');
  if (out.length) console.log(out.join('\n'));
})();`)
}
