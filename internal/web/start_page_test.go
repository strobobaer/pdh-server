package web

import (
	"context"
	"testing"
)

// Nach der Anmeldung: Startseite, auf Wunsch der Leitstand; ein aufgerufenes Ziel
// bleibt. Die Wahl übersteht das Speichern der anderen Oberflächen-Einstellungen.
func TestAfterLoginStartPage(t *testing.T) {
	if got := sanitizeAreaPrefs(uiAreaPrefs{Start: startPageLeitstand}).Start; got != startPageLeitstand {
		t.Fatalf("Wahl geht beim Prüfen verloren: %q", got)
	}
	if got := sanitizeAreaPrefs(uiAreaPrefs{Start: "https://example.org"}).Start; got != "" {
		t.Errorf("unbekannter Wert bleibt: %q", got)
	}
	h := &Handler{}
	ctx := context.Background()
	if got := h.afterLogin(ctx, "u1", "/"); got != "/" {
		t.Errorf("ohne Wahl: %q", got)
	}
}