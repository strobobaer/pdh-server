package web

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// „Mit Benutzer und Passwort“ öffnet den Dialog auch an Terminals mit funktionierendem Kartenleser. Er schließt sich, wenn
// jemand angemeldet ist oder das Terminal den Knopf nicht anbietet.
func TestTerminalPasswordDialogOpensWithReader(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht vorhanden")
	}
	b, err := os.ReadFile(filepath.Join("..", "..", "web", "static", "terminal.js"))
	if err != nil {
		t.Fatal(err)
	}
	js := string(b)
	i := strings.Index(js, "var render = function () {\n          var view = loginView(")
	if i < 0 {
		js = strings.ReplaceAll(js, "\r\n", "\n")
		i = strings.Index(js, "var render = function () {\n          var view = loginView(")
	}
	end := strings.Index(js[max(i, 0):], "\n        };\n")
	if i < 0 || end < 0 {
		t.Fatal("render der Anmeldung nicht gefunden")
	}
	script := `const el=()=>({hidden:false,setAttribute(){}});
const loginMsg=el(),fieldsEl=el(),padEl=el(),cardIn=el(),pinIn=el(),pwBtn=el(),dialog=el(),panel=el();
let loggedIn=false,dialogOpen=false,reader='ok',padOpen=false,activeIn=cardIn,settings={manual_login:'card_pin',password_button:true};
const padEvent=()=>{},clearInputs=()=>{},CustomEvent=class{};const document={dispatchEvent(){}};
` + jsFunc(t, js, "loginView") + "\n" + jsFunc(t, js, "showPasswordButton") + "\n" + js[i:i+end+len("\n        };\n")] + `
const click=()=>{dialogOpen=true;render();return dialog.hidden?'zu':'offen'};
render();const out=['Anfang '+(dialog.hidden?'zu':'offen'),'Knopf '+!pwBtn.hidden,'Leser ok '+click()];
reader='missing';render();out.push('Leser fällt aus '+(dialog.hidden?'zu':'offen'));
reader='ok';render();out.push('Leser wieder da '+(dialog.hidden?'zu':'offen'));
loggedIn=true;render();out.push('angemeldet '+(dialog.hidden?'zu':'offen'));
loggedIn=false;render();out.push('abgemeldet '+(dialog.hidden?'zu':'offen'));
settings.password_button=false;out.push('ohne Knopf '+click());
console.log(out.join('|'));
`
	f := filepath.Join(t.TempDir(), "probe.js")
	if err := os.WriteFile(f, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(node, f).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	want := "Anfang zu|Knopf true|Leser ok offen|Leser fällt aus offen|Leser wieder da offen|angemeldet zu|abgemeldet zu|ohne Knopf zu"
	if got := strings.TrimSpace(string(out)); got != want {
		t.Errorf("Dialog: %s\nerwartet: %s", got, want)
	}
}
