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

// Prüfpunkte: ckSave schickt den Stand (version) mit; ein 409 mit conflict führt zur Rückfrage unter dem
// Punkt (Übernehmen / Meinen Wert speichern), und Weitergehen wartet auf die Entscheidung.
func TestCompletionWizardStepConflict(t *testing.T) {
	b, err := os.ReadFile("../../web/templates/widgets/completion_wizard.gohtml")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	cut := func(from, to string) string {
		i := strings.Index(src, from)
		if i < 0 {
			t.Fatalf("%q nicht gefunden", from)
		}
		s := src[i:]
		if j := strings.Index(s, to); j > 0 {
			return s[:j]
		}
		t.Fatalf("%q nach %q nicht gefunden", to, from)
		return ""
	}
	save := cut("async function ckSave(c){", "async function ckFlush(){")
	for _, want := range []string{"version: c.version", "res.status === 409", "d.conflict", "c.conflict = {", "if(c.conflict) return c.conflict.text;",
		"c.version = json.data.version"} {
		if !strings.Contains(save, want) {
			t.Errorf("ckSave ohne %q", want)
		}
	}
	for _, want := range []string{"window.cwCkTake = function", "window.cwCkMine = async function", `{{t "Übernehmen"}}`,
		`{{t "Meinen Wert speichern"}}`, `onclick="cwCkTake()"`, `onclick="cwCkMine()"`, "cw-ck-conflict"} {
		if !strings.Contains(src, want) {
			t.Errorf("Rückfrage ohne %q", want)
		}
	}
	take := cut("window.cwCkTake = function", "window.cwCkMine")
	if !strings.Contains(take, "c.version = s.version") || !strings.Contains(take, "c.value = s.value") {
		t.Error("Übernehmen übernimmt fremden Wert und Stand nicht")
	}
	mine := cut("window.cwCkMine = async function", "};")
	if !strings.Contains(mine, "ckRead();") || !strings.Contains(mine, "c.version = s.version") || !strings.Contains(mine, "await ckSave(c)") {
		t.Error("Meinen Wert speichern schickt den eigenen Wert nicht mit dem neuen Stand")
	}
	gofn := cut("async function ckGo(d){", "// ── Zusammenfassung")
	if strings.Count(gofn, "if(c.conflict){ show(-1); return; }") < 2 {
		t.Error("Weitergehen/Zurück wartet nicht auf die Entscheidung")
	}
}
