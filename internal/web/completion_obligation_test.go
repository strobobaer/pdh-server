package web

import (
	"os"
	"strings"
	"testing"
)

// Fertigstellen-Assistent: Scheitert der Prüfbericht, darf eine zweite Warnung die Meldung
// nicht verdecken – die Datei ginge sonst still verloren.
func TestCompletionWizardShowsFileError(t *testing.T) {
	b, err := os.ReadFile("../../web/templates/widgets/completion_wizard.gohtml")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	if strings.Contains(s, "msg('warn', json.warning || fileErr)") || !strings.Contains(s, "[json.warning, fileErr].filter(Boolean).join(' ')") {
		t.Error("Warnung und Dateifehler werden nicht beide gezeigt")
	}
}
