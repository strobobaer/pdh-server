package web

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Anlagen-Auswahl am Terminal (pdh-app.js): Der Baum kommt immer vom Terminalweg, auch ohne Lageplan und im klassischen
// Rahmen; ohne Terminalbildschirm wie sonst. Liefert ein erneutes Laden keine Pläne mehr, verschwindet die Ansicht.
func TestInfraPickerTerminalScript(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht vorhanden")
	}
	js := uiFile(t, "pdh-app.js")
	var src strings.Builder
	for _, f := range []string{"loadInfraPicker", "infraPlanData", "infraPickerTerminal", "infraPickerLoadPlans"} {
		src.WriteString("async " + jsFunc(t, js, f) + "\n")
	}
	for _, f := range []string{"infraPickerPlanOn", "infraPickerSyncModeButtons"} {
		src.WriteString(jsFunc(t, js, f) + "\n")
	}
	script := `global.window={PDH_TERMINAL_INFRA:'l'};global.localStorage={getItem:()=>null};
const escapeHtml=s=>s, infraT=s=>s, setInfraPickerMode=()=>{};
let drawn=[];const infraPickerReset=r=>infraPickerRender(r), infraPickerRender=r=>drawn.push(infraPickerPlanOn(r)?'plan':'liste');
const infraPickerSavedMode=()=>'plan';
let urls=[], answers={};
global.fetch=async u=>{urls.push(u);const a=answers[u];return {ok:!!a, json:async()=>a||{success:false}}};
const btn=()=>({dataset:{},attrs:{},setAttribute(k,v){this.attrs[k]=v},addEventListener(){},remove(){group.list=group.list.filter(b=>b!==this)}});
let group;
const mk=attrs=>{const box={innerHTML:''};group={list:[Object.assign(btn(),{dataset:{infraMode:'tree'}})],cls:new Set(),
  querySelector:()=>group.list.find(b=>b.dataset.infraMode==='plan')||null,appendChild(b){group.list.push(b)},classList:{add:c=>group.cls.add(c),remove:c=>group.cls.delete(c)}};
  return {box,dataset:{},hasAttribute:a=>(attrs||[]).includes(a),querySelector:s=>s==='[data-infra-tree]'?box:s==='.infra-picker-mode'?group:null,querySelectorAll:()=>group.list}};
global.document={createElement:btn};
` + src.String() + `
const T='/terminal/lageplan/daten', P='/lageplan/daten', A='/api/v1/infrastructure/tree';
const nodes=[{id:'l',name:'Linie 1',type:'line',children:[{id:'p',name:'Presse',type:'plant'}]}];
const wait=()=>new Promise(r=>setTimeout(r,5));
const out=[];const show=(what,r)=>{out.push(what+': '+urls.join(' ')+' | '+(r.__infraTree||[]).map(n=>n.id+':'+n.type).join()+' | '+(r.box.innerHTML.includes('konnte nicht')?'Fehler ':'')+drawn.join()+' | '+group.list.map(b=>b.dataset.infraMode+'='+b.attrs['aria-pressed']).join()+' | '+(r.__infraPlans?'Pläne':'-')+(r.__infraSite?' Finger':''));urls=[];drawn=[]};
const load=async(what,r)=>{await loadInfraPicker(r);await wait();show(what,r)};
(async()=>{
  // klassischer Rahmen: kein pdh-siteplan.js
  answers={[T]:{root:'l',nodes,plans:[]}};
  await load('klassisch', mk());
  await load('ohne Lageplan gewünscht', mk(['data-infra-noplan']));
  window.pdhSitePlan=()=>{}; window.pdhSitePlanReady=(p,root)=>!!(p&&p.length);
  await load('ohne Plan', mk());
  answers={[T]:{root:'l',start:'l',nodes,plans:[{node:'l'}]}};
  const r=mk(); await load('mit Plan', r);
  answers={[T]:{root:'l',nodes,plans:[]}};
  await load('Plan weg', r);
  // Person am Terminal, PC: wie sonst
  answers={[T]:{plans:[]},[P]:{plans:[{node:''}]},[A]:{success:true,data:nodes}};
  await load('Person am Terminal', mk());
  window.PDH_TERMINAL_INFRA=''; await load('PC', mk());
  console.log(out.join('\n'));
})();
`
	f := filepath.Join(t.TempDir(), "probe.js")
	if err := os.WriteFile(f, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(node, f).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	const term, plan, api = "/terminal/lageplan/daten", "/lageplan/daten", "/api/v1/infrastructure/tree"
	want := strings.Join([]string{
		"klassisch: " + term + " | l:line | liste | tree=true | -",
		"ohne Lageplan gewünscht: " + term + " | l:line | liste | tree=true | -",
		"ohne Plan: " + term + " | l:line | liste | tree=true | -",
		"mit Plan: " + term + " | l:line | liste,plan | tree=false,plan=true | Pläne Finger",
		"Plan weg: " + term + " | l:line | liste | tree=true | -",
		"Person am Terminal: " + term + " " + plan + " " + api + " | l:line | liste,plan | tree=false,plan=true | Pläne",
		"PC: " + api + " " + plan + " | l:line | liste,plan | tree=false,plan=true | Pläne",
	}, "\n")
	if got := strings.TrimSpace(strings.ReplaceAll(string(out), "\r", "")); got != want {
		t.Errorf("Auswahl:\n%s\nerwartet:\n%s", got, want)
	}
}

// Betriebsmittelausgabe: Baum und Pläne am Terminal vom Terminalweg; Esc im offenen Planfenster schließt nur das Fenster.
func TestBMPlanWindowScript(t *testing.T) {
	js := uiFile(t, "pdh-bm.js")
	for _, want := range []string{"/terminal/lageplan/daten", "document.querySelector('dialog[open]')"} {
		if !strings.Contains(js, want) {
			t.Errorf("%q fehlt in pdh-bm.js", want)
		}
	}
}
