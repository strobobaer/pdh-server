package web

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// renderBoardPage rendert den Leitstand mit dem Erstellungs-Assistenten im Leitstand-Modus.
func renderBoardPage(t *testing.T) string {
	t.Helper()
	c, err := loadTestTemplates(t).Clone()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.ParseFiles(filepath.Join("..", "..", "web", "templates", "global_dashboard.gohtml")); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := c.ExecuteTemplate(&buf, "global_dashboard.gohtml", GlobalDashboardPageData{}); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

// Leitstand „Neu anlegen“ → „Wo?“: Anlagenbaum statt flacher Radioliste, damit
// gleich benannte Anlagenteile unterscheidbar sind. Zum Tippen gross genug.
func TestBoardWizardInfraTree(t *testing.T) {
	out := renderBoardPage(t)
	for _, want := range []string{`id="crw-infra-id"`, `id="crw-infra-label"`, `id="crw-infra-clear"`, `class="cw-list crw-tree" id="crw-infra-list" role="tree"`,
		"function buildInfraTree(", "function pickInfra(", "data-pick", "data-tg", "min-height:44px"} {
		if !strings.Contains(out, want) {
			t.Errorf("Leitstand-Assistent enthält %q nicht", want)
		}
	}
	for _, bad := range []string{`name="crw-infra"`, "infra-picker-widget"} {
		if strings.Contains(out, bad) {
			t.Errorf("Leitstand-Assistent enthält noch %q", bad)
		}
	}
}

// Das Skript des Baums laeuft unter node gegen eine kleine Attrappe des DOM:
// zwei Anlagenteile „Pumpe“ stehen in verschiedenen Aesten; die Suche zeigt
// ihren Pfad; die Auswahl setzt crw-infra-id und meldet change.
func TestBoardWizardInfraTreeScript(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht gefunden")
	}
	out := renderBoardPage(t)
	start := strings.Index(out, "  const INFRA_SEP")
	end := strings.Index(out, "\n  function renderReporters(")
	if start < 0 || end < start {
		t.Fatal("Skript des Anlagenbaums nicht gefunden")
	}
	harness := `
const els = {};
const el = id => els[id] || (els[id] = {id, value: '', textContent: '', innerHTML: '', events: [], dispatchEvent(e){ this.events.push(e.type); }});
const $ = el;
const escapeHtml = s => String(s == null ? '' : s).replace(/[&<>"']/g, c => ({'&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;'}[c]));
class Event { constructor(type){ this.type = type; } }
const CSS = {escape: s => String(s).replace(/["\\]/g, '\\$&')};
let opts = {infra: [
  {id: 'b', name: 'Halle 1 › Linie 2'},
  {id: 'a', name: 'Halle 1'},
  {id: 'p1', name: 'Halle 1 › Linie 1 › Pumpe'},
  {id: 'l1', name: 'Halle 1 › Linie 1'},
  {id: 'p2', name: 'Halle 1 › Linie 2 › Pumpe'}
]};
` + out[start:end] + `
const fail = m => { console.error(m); process.exit(1); };
renderInfra();
let h = el('crw-infra-list').innerHTML;
if(!h.includes('data-pick="a"') || h.includes('data-pick="b"')) fail('zugeklappt: nur die Wurzel erwartet: ' + h);
el('crw-infra-q').value = 'pumpe';
renderInfra();
h = el('crw-infra-list').innerHTML;
if(!h.includes('data-pick="p1"') || !h.includes('data-pick="p2"')) fail('Suche findet nicht beide Pumpen: ' + h);
if(!h.includes('<small>Halle 1 › Linie 1</small>') || !h.includes('<small>Halle 1 › Linie 2</small>')) fail('Pfad fehlt bei den Treffern: ' + h);
pickInfra('p2');
if(el('crw-infra-id').value !== 'p2') fail('Auswahl nicht gesetzt');
if(el('crw-infra-label').textContent !== 'Halle 1 › Linie 2 › Pumpe') fail('Beschriftung: ' + el('crw-infra-label').textContent);
if(!el('crw-infra-id').events.includes('change')) fail('change nicht gemeldet');
if(!el('crw-infra-list').innerHTML.includes('crw-node on')) fail('Auswahl nicht markiert');
el('crw-infra-q').value = '';
infraSrc = null; infraOpen = new Set(); el('crw-infra-label').textContent = '';
renderInfra();
h = el('crw-infra-list').innerHTML;
if(!h.includes('data-pick="p2"') || h.includes('data-pick="p1"')) fail('Ast der Auswahl nicht aufgeklappt: ' + h);
if(el('crw-infra-label').textContent !== 'Halle 1 › Linie 2 › Pumpe') fail('Vorbelegung ohne Text nicht beschriftet');
pickInfra('');
if(el('crw-infra-id').value !== '' || el('crw-infra-label').textContent !== '') fail('Entfernen leert nicht');
// Suche: alle Aeste offen, aber kein Knopf, der „Zuklappen“ anbietet
el('crw-infra-q').value = 'pumpe';
renderInfra();
h = el('crw-infra-list').innerHTML;
if(h.includes('data-tg=')) fail('Suche: Ast-Knopf trotz offener Suche: ' + h);
if(!h.includes('crw-tg is-open') || !h.includes('aria-expanded="true"')) fail('Suche: offener Ast nicht als offen gekennzeichnet: ' + h);
el('crw-infra-q').value = '';
infraOpen = new Set();
renderInfra();
h = el('crw-infra-list').innerHTML;
if(!h.includes('data-tg="a" aria-expanded="false"')) fail('zugeklappter Ast ohne aria-expanded=false: ' + h);
// Fokus: nach dem Aufklappen per Tastatur liegt der Fokus wieder auf demselben Ast-Knopf
const focused = [];
const list = el('crw-infra-list');
const oldBtn = {dataset: {tg: 'a'}};
list.contains = x => x === oldBtn;
list.querySelector = sel => ({sel, focus(){ focused.push(sel); }});
globalThis.document = {activeElement: oldBtn};
infraOpen.add('a');
renderInfra();
if(focused[0] !== '[data-tg="a"]') fail('Fokus nicht auf den Ast-Knopf zurueckgesetzt: ' + JSON.stringify(focused));
const oldPick = {dataset: {pick: 'l1'}};
list.contains = x => x === oldPick;
document.activeElement = oldPick;
pickInfra('l1');
if(focused[1] !== '[data-pick="l1"]') fail('Fokus nicht auf den gewaehlten Knoten zurueckgesetzt: ' + JSON.stringify(focused));
`
	f := filepath.Join(t.TempDir(), "tree.js")
	if err := os.WriteFile(f, []byte(harness), 0o644); err != nil {
		t.Fatal(err)
	}
	if b, err := exec.Command(node, f).CombinedOutput(); err != nil {
		t.Fatalf("Anlagenbaum im Leitstand: %v\n%s", err, b)
	}
}
