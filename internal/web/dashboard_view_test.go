package web

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os/exec"
	"strings"
	"testing"
)

// Die Wahl wird gemerkt, Unbekanntes ist die Tabelle, andere Einstellungen bleiben.
func TestOpenViewSave(t *testing.T) {
	ctx := context.Background()
	h := &Handler{hasPermHook: func(*http.Request, string) bool { return false }}
	uid := getUser(withTestUser(httptest.NewRequest("GET", "/", nil))).ID
	if err := h.setOwnAreaPrefs(ctx, uid, uiAreaPrefs{RibbonText: true}); err != nil {
		t.Fatal(err)
	}
	load := func() string {
		v, err := loadOpenView(h, ctx, uid, WidgetInstance{}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return v.(openViewData).View
	}
	if got := load(); got != openViewTable {
		t.Fatalf("Vorgabe %q, erwartet Tabelle", got)
	}
	for _, c := range []struct{ send, want string }{
		{"tiles", "tiles"}, {"board", "board"}, {"table", "table"}, {"board", "board"}, {"liste", "table"}, {"tiles", "tiles"}, {"", "table"},
	} {
		req := httptest.NewRequest("POST", "/dashboard/view", strings.NewReader(url.Values{"view": {c.send}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		h.DashboardViewSaveWeb(rec, withTestUser(req))
		if rec.Code != http.StatusNoContent {
			t.Fatalf("speichern %q: HTTP %d %s", c.send, rec.Code, rec.Body.String())
		}
		if got := load(); got != c.want {
			t.Errorf("nach %q: %q, erwartet %q", c.send, got, c.want)
		}
		if !h.ownAreaPrefs(ctx, uid).RibbonText {
			t.Fatalf("nach %q: andere Einstellung verloren", c.send)
		}
	}
	// Schalter „Erledigte“: getrennt von der Ansicht, Vorgabe aus
	done := func() bool { v, _ := loadOpenView(h, ctx, uid, WidgetInstance{}, nil); return v.(openViewData).Done }
	if done() {
		t.Fatal("Erledigte sind ohne Wahl an")
	}
	for _, c := range []struct {
		send string
		want bool
	}{{"1", true}, {"0", false}, {"1", true}} {
		req := httptest.NewRequest("POST", "/dashboard/view", strings.NewReader(url.Values{"done": {c.send}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		h.DashboardViewSaveWeb(rec, withTestUser(req))
		if rec.Code != http.StatusNoContent || done() != c.want {
			t.Fatalf("done=%s: HTTP %d, Erledigte %v", c.send, rec.Code, done())
		}
		if got := load(); got != openViewTable {
			t.Fatalf("done=%s ändert die Ansicht: %q", c.send, got)
		}
		if !h.ownAreaPrefs(ctx, uid).RibbonText {
			t.Fatalf("done=%s: andere Einstellung verloren", c.send)
		}
	}
	if got := sanitizeAreaPrefs(uiAreaPrefs{OpenView: "quatsch"}).OpenView; got != "" {
		t.Errorf("unbekannter Wert bleibt: %q", got)
	}
}

// Alle drei Ansichten: Umschalter, Filter und Gerüst; nur die gewählte ist sichtbar.
func TestOpenViewWidgetRender(t *testing.T) {
	tmpl := loadTestTemplates(t)
	d, _ := widgetDef("vg_table")
	if d.Name != "Offene Vorgänge" {
		t.Errorf("Name %q", d.Name)
	}
	ids := map[string]string{"table": `id="dash-table"`, "tiles": `id="dash-tiles"`, "board": `id="dash-board"`}
	for _, c := range []struct {
		data any
		want string
	}{{nil, "table"}, {openViewData{View: "table"}, "table"}, {openViewData{View: "tiles"}, "tiles"}, {openViewData{View: "board", Done: true}, "board"}} {
		clone, err := tmpl.Clone()
		if err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		if err := clone.ExecuteTemplate(&buf, "dw-body", widgetBody{Def: d, Inst: WidgetInstance{ID: "x", Type: d.Type}, Data: c.data}); err != nil {
			t.Fatal(err)
		}
		out := buf.String()
		if open, closed := strings.Count(out, "<div"), strings.Count(out, "</div>"); open != closed {
			t.Errorf("%v: %d <div, %d </div>", c.data, open, closed)
		}
		wantDone := `data-done="0"`
		wantPressed := `data-dv-done aria-pressed="false"`
		if d, ok := c.data.(openViewData); ok && d.Done {
			wantDone, wantPressed = `data-done="1"`, `data-dv-done aria-pressed="true"`
		}
		if !strings.Contains(out, wantDone) || !strings.Contains(out, wantPressed) {
			t.Errorf("%v: Schalter Erledigte falsch (%s, %s)", c.data, wantDone, wantPressed)
		}
		if !strings.Contains(out, `data-view="`+c.want+`"`) || !strings.Contains(out, `id="dash-table-filter"`) {
			t.Errorf("%v: Ansicht %s oder Filter fehlt", c.data, c.want)
		}
		for view, id := range ids {
			i := strings.Index(out, id)
			if i < 0 {
				t.Fatalf("%v: %s fehlt", c.data, id)
			}
			tag := out[i : i+strings.Index(out[i:], ">")]
			if hidden := strings.Contains(tag, "hidden"); hidden == (view == c.want) {
				t.Errorf("%v: %s hidden=%v", c.data, view, hidden)
			}
			pressed := `data-dv-view="` + view + `" aria-pressed="false"`
			if view == c.want {
				pressed = `data-dv-view="` + view + `" aria-pressed="true"`
			}
			if !strings.Contains(out, pressed) {
				t.Errorf("%v: Umschalter %s falsch", c.data, view)
			}
		}
	}
}

// Die Seite gibt die Angaben der Kacheln mit und entschärft Fremdtext im Skript.
func TestOpenViewPageData(t *testing.T) {
	out := renderPage(t, loadTestTemplates(t), "dashboard", DashboardData{GanttItems: []GanttItem{{
		ID: "g1", RefType: "fault", Title: "Pumpe", EndISO: "2026-01-01", Priority: "Hoch",
		Creator: "Anna </script>", Assignee: "Ben O'Hara", StatusKey: "detected", StatusText: "Erkannt",
	}}})
	for _, want := range []string{"pdh-open-items.js", "pdh-open-items.css", "pdh-tiles.css", "st:'detected'", "stl:'Erkannt'", "prio:'Hoch'"} {
		if !strings.Contains(out, want) {
			t.Errorf("Seite enthält %q nicht", want)
		}
	}
	if strings.Contains(out, "Anna </script>") || strings.Contains(out, "O'Hara'") {
		t.Error("Name steht ungeschützt im Skript")
	}
}

// Sicht und Filter sind in allen Ansichten gleich: Kacheln und Board zeichnen genau die Liste,
// die renderDashTable übergibt – nichts fehlt, nichts kommt dazu, die anderen bleiben leer.
func TestOpenViewScriptSameItems(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht vorhanden")
	}
	const stub = `
const mk = tag => ({ tag, children: [], dataset: {}, style: { setProperty(k, v) { this[k] = v; } }, hidden: false, text: '',
  set textContent(v) { this.text = v; }, appendChild(c) { this.children.push(c); return c; }, setAttribute(k, v) { this[k] = v; },
  replaceChildren() { this.children = []; } });
const byId = { 'dash-open': mk('div'), 'dash-table': mk('table'), 'dash-tiles': mk('div'), 'dash-board': mk('div') };
globalThis.window = {};
globalThis.document = { getElementById: id => byId[id], createElement: mk, createTextNode: t => ({ text: t, children: [] }), addEventListener() {} };
globalThis.DV_LABEL = { fault: 'Störung', ticket: 'Ticket', maintenance: 'Wartung', task: 'Aufgabe' };
globalThis.dvOverdue = t => !t.provisional && t.end < '2026-01-01';
globalThis.dvRowData = (el, t) => { el.row = t.id; };
`
	const run = `
const items = ['a', 'b', 'c', 'd'].map((id, i) => ({ id, name: id, end: '2025-05-05', provisional: i > 1,
  refType: ['fault', 'ticket', 'maintenance', 'task'][i], st: ['analyzing', 'open', 'pending', ''][i], running: i === 3, color: '#000' }));
const rows = e => (e.row ? [e.row] : []).concat((e.children || []).flatMap(rows));
for (const view of ['table', 'tiles', 'board']) {
  byId['dash-open'].dataset.view = view;
  const got = window.pdhOpenItems.render(items);
  console.log(view, got, rows(byId['dash-tiles']).sort().join(''), rows(byId['dash-board']).sort().join(''),
    byId['dash-board'].children.map(c => c.dataset.col).join(','));
}
`
	cmd := exec.Command(node)
	cmd.Stdin = strings.NewReader(stub + uiFile(t, "pdh-open-items.js") + run)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	want := "table table   \ntiles tiles abcd  \nboard board  abcd open,analyzing,in_progress,pending\n"
	if got := strings.ReplaceAll(string(out), "\r", ""); got != want {
		t.Errorf("Ausgabe:\n%q\nerwartet:\n%q", got, want)
	}
}

// Die Doppel-Absende-Sperre verwirft gleiche Aufrufe binnen 0,8 s: jedes Speichern braucht einen
// eigenen Inhalt, sonst geht beim Hin- und Herschalten die letzte Wahl verloren.
func TestOpenViewSaveRequestsUnique(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht vorhanden")
	}
	const stub = `
const handlers = []; const bodies = [];
const wrap = { dataset: { view: 'table' }, querySelectorAll: () => [] };
globalThis.window = { renderDashTable() {} };
globalThis.document = { getElementById: () => wrap, addEventListener(type, fn) { handlers.push(fn); } };
globalThis.fetch = (url, init) => { bodies.push(init.body); return Promise.resolve({ ok: true }); };
`
	const run = `
for (const v of ['tiles', 'board', 'table', 'board']) handlers.forEach(click => click({ target: { closest: sel => sel === '[data-dv-view]' ? { dataset: { dvView: v } } : null } }));
setTimeout(() => console.log(new Set(bodies).size, bodies.map(b => b.split('&')[0]).join(',')), 20);
`
	cmd := exec.Command(node)
	cmd.Stdin = strings.NewReader(stub + uiFile(t, "pdh-open-items.js") + run)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	want := "4 view=tiles,view=board,view=table,view=board\n"
	if got := strings.ReplaceAll(string(out), "\r", ""); got != want {
		t.Errorf("Ausgabe:\n%q\nerwartet:\n%q", got, want)
	}
}

// Erledigte nur mit dem Schalter und nie archiviert; neu = Störung im Status „Erkannt“, rot markiert
// mit Schild in Kachel und Board-Karte; das Board bekommt mit dem Schalter eine Spalte „Erledigt“.
func TestOpenViewDoneAndNew(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht vorhanden")
	}
	const stub = `
const mk = tag => ({ tag, children: [], dataset: {}, style: { setProperty(k, v) { this[k] = v; } }, hidden: false, text: '', className: '',
  set textContent(v) { this.text = v; }, appendChild(c) { this.children.push(c); return c; }, setAttribute(k, v) { this[k] = v; },
  replaceChildren() { this.children = []; } });
const byId = { 'dash-open': mk('div'), 'dash-table': mk('table'), 'dash-tiles': mk('div'), 'dash-board': mk('div') };
globalThis.window = {};
globalThis.document = { getElementById: id => byId[id], createElement: mk, createTextNode: t => ({ text: t, children: [] }), addEventListener() {} };
globalThis.DV_LABEL = { fault: 'Störung', ticket: 'Ticket', maintenance: 'Wartung', task: 'Aufgabe' };
globalThis.dvOverdue = () => false;
globalThis.dvRowData = (el, t) => { el.row = t.id; };
`
	const run = `
const base = { end: '2025-05-05', color: '#000', name: 'x' };
const items = [
  { ...base, id: 'n', refType: 'fault', st: 'detected', stl: 'Erkannt' },
  { ...base, id: 'o', refType: 'fault', st: 'in_progress', stl: 'In Arbeit' },
  { ...base, id: 't', refType: 'ticket', st: 'detected', stl: 'Erkannt' },
  { ...base, id: 'd', refType: 'ticket', done: true, st: 'resolved', stl: 'Erledigt' },
  { ...base, id: 'a', refType: 'ticket', done: true, archived: true, st: 'closed', stl: 'Geschlossen' },
  { ...base, id: 'u', refType: 'maintenance', upcoming: true },
];
const P = window.pdhOpenItems;
const ids = l => l.map(i => i.id).join('');
const walk = (e, f) => { f(e); (e.children || []).forEach(c => walk(c, f)); };
console.log(ids(P.base(items, false)), ids(P.base(items, true)), items.map(i => P.isNew(i) ? i.id : '').join(''));
for (const done of ['0', '1']) {
  byId['dash-open'].dataset.done = done;
  for (const view of ['tiles', 'board']) {
    byId['dash-open'].dataset.view = view;
    byId['dash-tiles'].children = []; byId['dash-board'].children = [];
    P.render(P.base(items, done === '1'));
    const root = byId['dash-' + view];
    const red = [], badges = [];
    walk(root, e => { if (/is-new/.test(e.className)) red.push(e.row); if (/dv-new/.test(e.className)) badges.push(e.children.length); });
    const cols = byId['dash-board'].children.map(c => c.dataset.col).join(',');
    console.log(done, view, red.join(''), badges.length, cols);
  }
}
`
	cmd := exec.Command(node)
	cmd.Stdin = strings.NewReader(stub + uiFile(t, "pdh-open-items.js") + run)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	want := "not notd n\n" +
		"0 tiles n 1 \n" +
		"0 board n 1 open,in_progress,pending\n" +
		"1 tiles n 1 \n" +
		"1 board n 1 open,in_progress,pending,done\n"
	if got := strings.ReplaceAll(string(out), "\r", ""); got != want {
		t.Errorf("Ausgabe:\n%q\nerwartet:\n%q", got, want)
	}
}
