package web

import (
	"os"
	"strings"
	"testing"
)

// Der Assistent darf nach dem Laden (await) nicht in einen inzwischen anderen oder
// geschlossenen Zustand schreiben: Antwort von A überschreibt sonst den offenen B.
func TestCompletionWizardIgnoresStaleLoad(t *testing.T) {
	b, err := os.ReadFile("../../web/templates/widgets/completion_wizard.gohtml")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	start := strings.Index(src, "window.pdhComplete = async function")
	end := strings.Index(src, "window.cwClose = function")
	if start < 0 || end < start {
		t.Fatal("pdhComplete nicht gefunden")
	}
	fn := src[start:end]
	load := strings.Index(fn, "const json = await window.pdhMaterial.json(res, matT);")
	if load < 0 || !strings.Contains(fn, "const cur = S;") {
		t.Fatal("Ladeaufruf ohne eigenen Zustand (cur)")
	}
	after := fn[load:]
	guard := strings.Index(after, "if(S !== cur) return;")
	info := strings.Index(after, "cur.info = json.data;")
	if guard < 0 || info < 0 || guard > info {
		t.Fatal("Antwort wird ohne Prüfung auf den offenen Assistenten übernommen")
	}
	if strings.Contains(fn, "S.info = json.data") {
		t.Fatal("Antwort schreibt in den globalen Zustand S")
	}
	// Material: Antwort nur für den Assistenten übernehmen, der sie angefragt hat
	lp := src[strings.Index(src, "async function loadParts(){"):]
	lp = lp[:strings.Index(lp, "window.cwReloadParts")]
	if !strings.Contains(lp, "const cur = S;") || !strings.Contains(lp, "if(S !== cur) return;") {
		t.Fatal("loadParts prüft nach dem Laden nicht, ob der Assistent noch derselbe ist")
	}
}
