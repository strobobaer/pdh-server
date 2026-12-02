package web

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestStorageEditPrepForeignParent: klassisches Bearbeiten-Formular eines Lagerorts, dessen
// Elternknoten einer anderen Abteilung gehört (nicht in storage-parent-opts). Die Auswahl
// „Liegt in“ behält „(aktuelle Lage)“ mit der Kennung des Elternknotens (ohne dessen Namen),
// die Art bleibt stehen – vorher sprang beides beim Speichern auf „ganz oben“/„Lagerort“.
func TestStorageEditPrepForeignParent(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht gefunden")
	}
	raw, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", "storage.gohtml"))
	if err != nil {
		t.Fatal(err)
	}
	src := strings.ReplaceAll(string(raw), "\r\n", "\n")
	start := strings.Index(src, "function storageEditPrep(")
	end := strings.Index(src, "// Fehler (400/403/409)")
	if start < 0 || end < start {
		t.Fatal("storageEditPrep nicht gefunden")
	}
	var helpers []string
	for _, ln := range strings.Split(src, "\n") {
		if strings.HasPrefix(ln, "var storageDepth =") || strings.HasPrefix(ln, "function firstFree(") {
			helpers = append(helpers, ln)
		}
	}
	if len(helpers) != 2 {
		t.Fatalf("Hilfsfunktionen: %v", helpers)
	}
	harness := `
const fail = m => { console.error(m); process.exit(1); };
function opt(value, text, depth) { return {value, text, textContent: text, dataset: depth === undefined ? {} : {depth: String(depth)}, disabled: false, hidden: false}; }
function select(opts, current) {
  const s = {options: opts, dataset: current === undefined ? {} : {current}, _v: '', handlers: {},
    get value() { return this._v; }, set value(v) { this._v = this.options.some(o => o.value === v) ? v : (this.options[0] ? this.options[0].value : ''); },
    get selectedIndex() { return this.options.findIndex(o => o.value === this._v); },
    get selectedOptions() { const i = this.selectedIndex; return i < 0 ? [] : [this.options[i]]; },
    set innerHTML(h) { this.options = []; const re = /<option value="([^"]*)"(?: data-depth="(-?\d+)")?>([^<]*)<\/option>/g; let m; while ((m = re.exec(h))) this.options.push(opt(m[1], m[3], m[2])); },
    insertBefore(o, ref) { const i = ref ? this.options.indexOf(ref) : -1; if (i < 0) this.options.push(o); else this.options.splice(i, 0, o); },
    addEventListener(t, fn) { this.handlers[t] = fn; }};
  s._v = opts[0] ? opts[0].value : '';
  return s;
}
const types = ['lagerort', 'regal', 'fach', 'platz'].map(v => opt(v, v));
function setup(type, parent) {
  const ts = select(types.map(o => opt(o.value, o.text)));
  ts.value = type;
  const ps = select([opt(parent, '(aktuelle Lage)')], parent);
  const form = {dataset: {}, elements: {parent_id: ps, type: ts}, querySelector: () => ({style: {}})};
  globalThis.document = {
    getElementById: id => id === 'edit-form-n1' ? form : id === 'storage-parent-opts'
      ? {innerHTML: '<option value="" data-depth="-1">– ganz oben (als Lagerort) –</option><option value="l1" data-depth="0">Hauptlager</option>'} : null,
    querySelector: () => ({querySelectorAll: () => []})};
  return {ps, ts};
}
` + strings.Join(helpers, "\n") + "\n" + src[start:end] + `
// Fach direkt unter einem fremden Regal
let {ps, ts} = setup('fach', 'fremd-r1');
storageEditPrep('n1');
if (ps.value !== 'fremd-r1') fail('Lage verloren: ' + ps.value);
const keep = ps.options.find(o => o.value === 'fremd-r1');
if (!keep || keep.text !== '(aktuelle Lage)' || keep.dataset.depth !== '1') fail('Option „(aktuelle Lage)“ falsch: ' + JSON.stringify(keep));
if (ps.options.some(o => /fremd|Regal/i.test(o.text))) fail('fremder Name sichtbar');
if (ts.value !== 'fach') fail('Art umgesprungen: ' + ts.value);
if (!ts.options.find(o => o.value === 'regal').disabled || ts.options.find(o => o.value === 'platz').disabled) fail('Arten falsch gesperrt');
// Elternknoten sichtbar: keine zusätzliche Option
({ps, ts} = setup('regal', 'l1'));
storageEditPrep('n1');
if (ps.value !== 'l1' || ps.options.length !== 2 || ts.value !== 'regal') fail('sichtbarer Elternknoten: ' + ps.value + ' ' + ps.options.length + ' ' + ts.value);
// ganz oben: keine zusätzliche Option
({ps, ts} = setup('lagerort', ''));
storageEditPrep('n1');
if (ps.value !== '' || ps.options.length !== 2 || ts.value !== 'lagerort') fail('ganz oben: ' + ps.value + ' ' + ps.options.length);
`
	f := filepath.Join(t.TempDir(), "storage_edit.js")
	if err := os.WriteFile(f, []byte(harness), 0o644); err != nil {
		t.Fatal(err)
	}
	if b, err := exec.Command(node, f).CombinedOutput(); err != nil {
		t.Fatalf("storageEditPrep: %v\n%s", err, b)
	}
}

// TestStorageDetailSwapErrors: Lagerort-Seite im neuen Rahmen – eine Fehlermeldung (4xx) wird
// ins Meldungsfeld geschrieben, der Fehlerstatus bleibt (after-request lädt nicht neu und die
// Meldung bleibt stehen). Der Handler hängt auch dann, wenn nur „Unterort anlegen“ da ist.
func TestStorageDetailSwapErrors(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht gefunden")
	}
	raw, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", "storage_detail.gohtml"))
	if err != nil {
		t.Fatal(err)
	}
	src := strings.ReplaceAll(string(raw), "\r\n", "\n")
	start := strings.Index(src, "(function () {\n  // Fehler (400/403/409)")
	end := strings.Index(src[start+1:], "})();")
	if start < 0 || end < 0 {
		t.Fatal("Skript der Lagerort-Seite nicht gefunden")
	}
	script := src[start : start+1+end+len("})();")]
	harness := `
const fail = m => { console.error(m); process.exit(1); };
let handler = null;
globalThis.document = {getElementById: () => null, body: {addEventListener: (t, fn) => { if (t === 'htmx:beforeSwap') handler = fn; }}};
` + script + `
if (!handler) fail('ohne Bearbeiten-Formular kein beforeSwap-Handler');
const tgt = has => ({hasAttribute: a => a === 'data-swap-errors' && has});
const ev = (status, has) => ({detail: {xhr: {status}, target: tgt(has), shouldSwap: false, isError: status >= 400}});
let e = ev(403, true); handler(e);
if (!e.detail.shouldSwap || !e.detail.isError) fail('403: Meldung nicht getauscht oder Fehlerstatus verloren: ' + JSON.stringify(e.detail));
e = ev(409, false); handler(e);
if (e.detail.shouldSwap) fail('Ziel ohne data-swap-errors darf nicht getauscht werden');
e = ev(500, true); handler(e);
if (e.detail.shouldSwap) fail('500 nicht tauschen');
`
	f := filepath.Join(t.TempDir(), "storage_detail.js")
	if err := os.WriteFile(f, []byte(harness), 0o644); err != nil {
		t.Fatal(err)
	}
	if b, err := exec.Command(node, f).CombinedOutput(); err != nil {
		t.Fatalf("Lagerort-Seite: %v\n%s", err, b)
	}
}
