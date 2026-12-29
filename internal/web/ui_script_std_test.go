package web

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Verhalten von pdh-std.js (0.82.145): Ablage ohne Inhalte, Einfügen nach Ausschneiden und
// Kopieren, graue Tasten mit Grund, Vormerken nur mit Grund, Speichern über das Formular.
func TestStdScriptBehaviour(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht gefunden")
	}
	js := filepath.Join("..", "..", "web", "static", "ui", "pdh-std.js")
	out, err := exec.Command(node, filepath.Join("testdata", "std_dom.js"), js, filepath.Join("..", "..", "web", "static", "ui", "pdh-save.js")).CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(string(out), "ok") {
		t.Fatalf("keine Ausgabe des Skripttests: %q", out)
	}
}

// pdh-stay.js: ein Formular zum Anlegen bleibt nach dem Neuladen nur zu, wenn genau dieses mit Erfolg gesendet wurde.
func TestStayScriptNewForm(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht gefunden")
	}
	js := filepath.Join("..", "..", "web", "static", "ui", "pdh-stay.js")
	if out, err := exec.Command(node, filepath.Join("testdata", "stay_dom.js"), js).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// Die Ablage hält nie Inhalte, nur Verweise – und nur im Tab (sessionStorage).
func TestStdScriptClipboardOnlyReferences(t *testing.T) {
	js := uiFile(t, "pdh-std.js")
	if !strings.Contains(js, "sessionStorage") || strings.Contains(js, "localStorage") {
		t.Error("Ablage gehört in sessionStorage")
	}
	if !strings.Contains(js, "{ mode: mode, kind: k, id: String(s.id), label:") {
		t.Error("Ablage mit mehr als Verweis")
	}
	for _, k := range []string{"Zum Löschen vormerken", "Grund für die Löschvormerkung", "Vormerken", "Bitte einen Grund eintragen.",
		"Änderungen verwerfen?", "Erst einen Eintrag markieren.", "Zum Löschen vorgemerkt.", "„%s“ kopiert.", "„%s“ ausgeschnitten.",
		"Keine Änderung zu speichern.", "Keine Änderung zu verwerfen.", "Neu", "Hier kann nichts angelegt werden."} {
		if !strings.Contains(js, "T('"+k+"')") {
			continue // nur Texte prüfen, die das Skript wirklich holt
		}
		if boot := bootText(t, k); !boot {
			t.Errorf("pdhT-Text %q fehlt im Datenblock pdh-boot", k)
		}
	}
}

func bootText(t *testing.T, key string) bool {
	t.Helper()
	b := readTemplate(t, "widgets/frame_shared.gohtml")
	return strings.Contains(b, `"`+key+`"`)
}

// Fehler gehen mit dem Zustand "error" an die Statusleiste ("err" kennt sie nicht und zeigt Erfolg).
func TestStdScriptStatusKinds(t *testing.T) {
	js := uiFile(t, "pdh-std.js")
	if strings.Contains(js, "status('err'") {
		t.Fatal("status('err', …) wird als Erfolg angezeigt – 'error' verwenden")
	}
	if !strings.Contains(js, "status('error'") {
		t.Fatal("Fehlermeldungen fehlen")
	}
}
