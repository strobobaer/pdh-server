package web

import (
	"os"
	"strings"
	"testing"
)

// Der Erstellungs-Assistent fängt jeden Klick auf [data-create] ab (widgets/create_wizard.gohtml). Trug die Personenzeile
// dieses Merkmal, ließ sich bei der App-Freigabe niemand auswählen (behoben mit 0.82.479).
func TestAppRequestRowsNotCaughtByCreateWizard(t *testing.T) {
	b, err := os.ReadFile("../../web/templates/app_request.gohtml")
	if err != nil {
		t.Fatal(err)
	}
	if s := string(b); strings.Contains(s, " data-create") || strings.Contains(s, "'data-create'") {
		t.Error("app_request.gohtml: data-create gehört dem Erstellungs-Assistenten")
	}
}
