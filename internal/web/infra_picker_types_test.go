package web

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestInfraGroupTypesFleet(t *testing.T) {
	if got := infraGroupTypes("fleet"); got != "trailer vehicle" {
		t.Errorf("fleet: %q", got)
	}
	if got := infraGroupTypes("quatsch"); got != "" {
		t.Errorf("unbekannt: %q", got)
	}
}

func TestInfraPickerLazyParam(t *testing.T) {
	tmpl := loadTestTemplates(t)
	lazy := renderFragment(t, tmpl, "infra-tree-picker", map[string]any{"TargetID": "x-id", "SelectedLabelID": "x-label", "Label": "Anlage", "Lazy": true})
	if !strings.Contains(lazy, "data-infra-lazy") {
		t.Error("mit Lazy fehlt data-infra-lazy")
	}
	plain := renderFragment(t, tmpl, "infra-tree-picker", map[string]any{"TargetID": "x-id", "SelectedLabelID": "x-label", "Label": "Anlage"})
	for _, bad := range []string{"data-infra-lazy", "data-infra-types", "data-empty-label", "data-empty-tree"} {
		if strings.Contains(plain, bad) {
			t.Errorf("ohne Parameter steht %q", bad)
		}
	}
}

func TestInfraPickerTypesParam(t *testing.T) {
	html := renderFragment(t, loadTestTemplates(t), "infra-tree-picker", map[string]any{"TargetID": "x-id", "SelectedLabelID": "x-label", "Label": "Fuhrpark",
		"Types": infraGroupTypes("fleet"), "EmptyLabel": "Kein Fahrzeug gewählt", "EmptyTree": "Kein Fahrzeug oder Anhänger angelegt."})
	for _, want := range []string{`data-infra-types="trailer vehicle"`, `data-empty-tree="Kein Fahrzeug oder Anhänger angelegt."`} {
		if !strings.Contains(strings.ReplaceAll(html, "\n        ", ""), want) {
			t.Errorf("%q fehlt", want)
		}
	}
	if !strings.Contains(html, "Kein Fahrzeug gewählt") || strings.Contains(html, "Keine Infrastruktur ausgewählt") {
		t.Error("Text ohne Auswahl ist nicht „Kein Fahrzeug gewählt“")
	}
}

// Beschnittener Baum: Werk › Halle › Stapler (vehicle) + Presse (plant) → Werk und Halle nur als Pfad,
// Stapler wählbar, Presse fehlt; der erste Treffer ist der Stapler; „presse“ findet nichts.
func TestInfraPickerTypeViewScript(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "web", "static", "ui", "pdh-app.js"))
	if err != nil {
		t.Fatal(err)
	}
	js := string(b)
	for _, want := range []string{"function buildInfraTypeView(", "root.dataset.infraTypes", "root.__infraTypeView=null", "n.pathOnly", "root.dataset.emptyTree"} {
		if !strings.Contains(js, want) {
			t.Errorf("%q fehlt in pdh-app.js", want)
		}
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht vorhanden – nur Quelltextprüfung")
	}
	script := `const escapeHtml=s=>String(s??'');const INFRA_TYPE_LABEL={};const infraIcon=()=>'';const infraT=s=>s;
` + jsFunc(t, js, "buildInfraTypeView") + "\n" + jsFunc(t, js, "infraNodeMatches") + "\n" + jsFunc(t, js, "filterInfraTree") + "\n" + jsFunc(t, js, "renderInfraNodes") + `
const tree=[{id:'w',name:'Werk',type:'site',children:[{id:'h',name:'Halle',type:'hall',children:[{id:'s',name:'Stapler 1',type:'vehicle',children:[]},{id:'p',name:'Presse',type:'plant',children:[]}]}]}];
const view=buildInfraTypeView(tree,['trailer','vehicle']);
const ids=[];const walk=(ns)=>ns.forEach(n=>{ids.push((n.pathOnly?'~':'')+n.id);walk(n.children||[])});walk(view);
const render=q=>{const root={__infraExpanded:new Set(),querySelector:()=>({value:q})};return renderInfraNodes(root, q?filterInfraTree(view,q):view, 0)};
const sel=h=>[...h.matchAll(/class="infra-picker-select"( data-infra-hit)? data-infra-id="([^"]+)"/g)].map(m=>(m[1]?'+':'-')+m[2]).join(',');
const all=render('');
console.log(ids.join(',')+'|'+sel(all)+'|'+(all.match(/infra-picker-path/g)||[]).length+'|'+sel(render('stapler'))+'|'+filterInfraTree(view,'presse').length);
`
	dir := t.TempDir()
	f := filepath.Join(dir, "probe.js")
	if err := os.WriteFile(f, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(node, f).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	if got := strings.TrimSpace(string(out)); got != "~w,~h,s|-s|2|+s|0" {
		t.Errorf("Ansicht %q, erwartet ~w,~h,s|-s|2|+s|0", got)
	}
}
