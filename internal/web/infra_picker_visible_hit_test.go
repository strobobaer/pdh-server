package web

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Enter im Suchfeld wählt nur einen sichtbaren Treffer: Seiten blenden nicht
// wählbare Knoten per CSS aus (Detailseite: das Element selbst und seine
// Unteranlagen als „Übergeordnet“; Kopieren: Quelle samt Unteranlagen).
// Ein ausgeblendeter Treffer davor darf nicht gewählt werden.
func TestInfraPickerEnterSkipsHiddenHits(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "web", "static", "ui", "pdh-app.js"))
	if err != nil {
		t.Fatal(err)
	}
	js := string(b)
	if !strings.Contains(js, "infraPickerFirstHit(event.target.closest('[data-infra-picker]'))") {
		t.Fatal("Enter im Suchfeld muss den ersten sichtbaren Treffer über infraPickerFirstHit wählen")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht vorhanden – nur Quelltextprüfung")
	}
	script := jsFunc(t, js, "infraPickerFirstHit") + `
const btn=(id, visible, disabled)=>({id, disabled:!!disabled, getClientRects:()=>visible?[{}]:[]});
const mk=list=>({querySelectorAll:sel=>{ if(sel!=='[data-infra-tree] .infra-picker-select[data-infra-hit]') throw new Error('Selektor: '+sel); return list; }});
const out=[];
out.push((infraPickerFirstHit(mk([btn('selbst',false), btn('unter',false), btn('frei',true)]))||{}).id||'-');
out.push((infraPickerFirstHit(mk([btn('selbst',false)]))||{}).id||'-');
out.push((infraPickerFirstHit(mk([btn('aus',true,true), btn('ok',true)]))||{}).id||'-');
out.push((infraPickerFirstHit(null)||{}).id||'-');
console.log(out.join(','));
`
	f := filepath.Join(t.TempDir(), "probe.js")
	if err := os.WriteFile(f, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(node, f).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	if got := strings.TrimSpace(string(out)); got != "frei,-,ok,-" {
		t.Errorf("sichtbarer Treffer: %q, erwartet „frei,-,ok,-“", got)
	}
}
