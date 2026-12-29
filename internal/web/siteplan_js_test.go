package web

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Ansicht „Lageplan“ der Anlagen-Auswahl (pdh-siteplan.js): Ebenenwechsel, Liste ohne Plan, Untereinträge ohne
// Fläche, Artenfilter, gesperrte Einträge, Startebene und Rückfall ohne Geländeplan.
func TestSitePlanViewScript(t *testing.T) {
	js, err := filepath.Abs(filepath.Join("..", "..", "web", "static", "ui", "pdh-siteplan.js"))
	if err != nil {
		t.Fatal(err)
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht vorhanden")
	}
	script := `global.window={};
require(process.argv[2]);
const {pdhSitePlanView:view, pdhSitePlanStart:start, pdhSitePlanReady:ready}=window;
const n=(id,type,children,extra)=>Object.assign({id,name:id,type,children:children||[]},extra);
const tree=[n('werk','site',[n('halle','building',[n('linie','line',[n('presse','plant')]),n('ofen','plant')]),n('bau','building',[],{locked:true})]),n('hof','site')];
const sq=[[0,0],[1,0],[1,1]];
const plans=[{node:'',image:'/g',areas:[{target:'halle',points:sq},{target:'weg',points:sq},{target:'bau',points:sq}]},
  {node:'presse',image:'/p',areas:[]},{node:'halle',image:'/h',areas:[{target:'presse',points:sq},{target:'ofen',points:sq}]}];
const show=(cur,types)=>{const v=view(tree,plans,cur,types);
  return [v.path.map(p=>p.id).join('>'), v.image, v.here?'hier':'-', v.areas.map(a=>a.id+':'+a.action).join(','), v.rest.map(a=>a.id+':'+a.action).join(',')].join('|')};
console.log([show(''), show('halle'), show('linie'), show('presse'), show('', ['plant']), show('halle', ['plant']), show('weg'),
  start(tree,'presse'), start(tree,'werk'), start(tree,''), start(tree,'weg'),
  ready(plans), ready(plans.slice(1)), ready(null)].join('\n'));
`
	dir := t.TempDir()
	f := filepath.Join(dir, "probe.js")
	if err := os.WriteFile(f, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(node, f, js).CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	want := []string{
		// Gelände: Halle anklickbar, Unbekanntes und Gesperrtes ohne Fläche; Einträge oberster Ebene ohne Fläche als Liste
		"|/g|-|halle:open|werk:open,hof:pick",
		"werk>halle|/h|hier|presse:open,ofen:pick|linie:open,bau:none",
		"werk>halle>linie||hier||presse:open",
		"werk>halle>linie>presse|/p|hier||",
		// Artenfilter: durchgehen ja, wählen nur Passendes
		"|/g|-|halle:open|werk:open,hof:none",
		"werk>halle|/h|-|presse:open,ofen:pick|linie:open,bau:none",
		"|/g|-|halle:open|werk:open,hof:pick", // unbekannte Ebene: Gelände
		"linie", "", "", "",
		"true", "false", "false",
	}
	got := strings.Split(strings.TrimRight(strings.ReplaceAll(string(out), "\r", ""), "\n"), "\n")
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("Ansicht:\n%s\nerwartet:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// Fingerfläche: Treffer mit Rand für kleine Flächen, Nachfrage bei Überlappung, Zoomen und Schieben, Menge des Terminals.
func TestSitePlanTouchScript(t *testing.T) {
	wizNode(t, filepath.Join("testdata", "siteplan_touch_dom.js"), filepath.Join("..", "..", "web", "static", "ui", "pdh-siteplan.js"))
}

// Der Knopf „Lageplan“ kommt nur mit Geländeplan und nur im neuen Rahmen.
func TestSitePlanPickerWiring(t *testing.T) {
	app := uiFile(t, "pdh-app.js")
	for _, want := range []string{"function infraPickerLoadPlans(", "function infraPickerPick(", "data-infra-noplan", "=== 'plan'"} {
		if !strings.Contains(app, want) {
			t.Errorf("%q fehlt in pdh-app.js", want)
		}
	}
	if !strings.Contains(readTemplate(t, "frame.gohtml"), "pdh-siteplan.js") {
		t.Error("neuer Rahmen bindet pdh-siteplan.js nicht ein")
	}
	if strings.Contains(readTemplate(t, "base.gohtml"), "pdh-siteplan.js") || strings.Contains(readTemplate(t, "widgets/frame_shared.gohtml"), "pdh-siteplan.js") {
		t.Error("der klassische Rahmen darf pdh-siteplan.js nicht einbinden")
	}
}
