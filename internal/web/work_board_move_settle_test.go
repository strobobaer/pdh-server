package web

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Offener Ausgang beim Verschieben (Codex-Befund 6): Scheitert das Lesen der Antwort
// oder das Auswerten, muss das Board trotzdem entsperrt werden und den Stand vom
// Server neu laden – sonst bleibt es gesperrt und die Karte in der Zielspalte, obwohl
// der Server vielleicht gespeichert hat. Dasselbe gilt, wenn fetch ohne Antwort
// abgelehnt wird (Verbindung abgebrochen): zurückgelegt wird nur bei einer Fehlerantwort.
func TestPdhBoardUnclearResult(t *testing.T) {
	js := uiFile(t, "pdh-board.js")
	for _, want := range []string{"settle(post(", "reloadState", "location.reload()", "T('Ergebnis unklar – der Stand wird neu geladen.')"} {
		if !strings.Contains(js, want) {
			t.Errorf("pdh-board.js ohne %q", want)
		}
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht vorhanden – nur Quelltextprüfung")
	}
	script := "const T=k=>k;\n" + jsFunc(t, js, "unclearResult") + "\n" + jsFunc(t, js, "post") + "\n" + jsFunc(t, js, "settle") + `
const out=[];
const res=(ok,status,text)=>({ok, status, redirected:false, text:()=>text});
async function probe(name, fetchImpl, handle){
  globalThis.fetch=fetchImpl;
  let cleaned=0, unclear=null, handled=null;
  await settle(post('/work/x/1/move',{status:'open'}), j=>{ handled=j; if(handle) handle(j); }, ()=>{ cleaned++; }, m=>{ unclear=m||'(leer)'; });
  out.push(name+':'+cleaned+':'+(unclear?'neu':'-')+':'+(handled?(handled.success?'ok':'err'):'-'));
}
(async()=>{
  // Text der Antwort nicht lesbar (200) → offen, neu laden
  await probe('lesen', ()=>Promise.resolve(res(true,200,Promise.reject(new Error('abgebrochen')))));
  // Auswerten wirft → offen, neu laden, trotzdem aufgeräumt
  await probe('auswerten', ()=>Promise.resolve(res(true,200,Promise.resolve('{"success":true}'))), ()=>{ throw new Error('kaputt'); });
  // fetch wirft synchron → keine Verbindung, kein Neuladen
  await probe('sync', ()=>{ throw new Error('weg'); });
  // fetch abgelehnt (Verbindung abgebrochen, keine Antwort) → offen, neu laden:
  // der Server kann gespeichert haben, die Karte darf nicht zurückgelegt werden
  await probe('netz', ()=>Promise.reject(new Error('offline')));
  // dasselbe beim Verschieben mehrerer Karten
  globalThis.fetch=()=>Promise.reject(new Error('offline'));
  { let u=null, h=null; await settle(post('/work/x/move',{status:'open',ids:['1','2']}), j=>{ h=j; }, ()=>{}, m=>{ u=m||'(leer)'; });
    out.push('mehrere:'+(u==='Ergebnis unklar – der Stand wird neu geladen.'?'neu':'-')+':'+(h?'handled':'-')); }
  // normaler Erfolg
  await probe('gut', ()=>Promise.resolve(res(true,200,Promise.resolve('{"success":true}'))));
  // Text bei 500 nicht lesbar → nicht verschoben (Server meldet Fehler)
  await probe('fehler', ()=>Promise.resolve(res(false,500,Promise.reject(new Error('x')))));
  console.log(out.join(','));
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
	want := "lesen:1:neu:-,auswerten:1:neu:ok,sync:1:-:err,netz:1:neu:-,mehrere:neu:-,gut:1:-:ok,fehler:1:-:err"
	if got := strings.TrimSpace(string(out)); got != want {
		t.Errorf("Ergebnis\n got %q\nwant %q", got, want)
	}
}
