package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"pdh/internal/core/users"
)

func TestSaverReleaseHint(t *testing.T) {
	tmpl := loadTestTemplates(t)
	// Entwurf 5.7: „solange keine Folie freigegeben ist“ – unabhängig vom Schalter der Firmeneinstellung
	// (die Vorlage liest ihn nicht; auch bei ausgeschaltetem Schoner, Vorgabe nach dem Update)
	out := renderPage(t, tmpl, "terminal_slides", map[string]any{"SaverReleased": 0, "CanRelease": true})
	if !strings.Contains(out, `<div class="hint" data-saver-hint`) {
		t.Fatal("Hinweis „keine Folie für den Bildschirmschoner freigegeben“ fehlt")
	}
	out = renderPage(t, tmpl, "terminal_slides", map[string]any{"SaverReleased": 2, "CanRelease": true})
	if strings.Contains(out, `<div class="hint" data-saver-hint`) { // (die Formatvorlage nennt das Merkmal ebenfalls)
		t.Fatal("Hinweis erscheint trotz freigegebener Folien")
	}
}

// Ohne Rechte-Dienst gibt es kein „Recht überall“ – nur der Prüfhaken der Tests entscheidet allein.
func TestMayReleaseSaverWithoutRBAC(t *testing.T) {
	r := httptest.NewRequest("GET", "/terminal-slides", nil)
	r = r.WithContext(context.WithValue(r.Context(), "user", &users.User{ID: "u1", Role: users.RoleAdmin}))
	if (&Handler{}).mayReleaseSaver(r) {
		t.Error("ohne Rechte-Dienst: mayReleaseSaver = true, want false")
	}
	if (&Handler{}).hasPermEverywhere(r, permUIDefaults) {
		t.Error("ohne Rechte-Dienst: hasPermEverywhere = true, want false")
	}
	yes := &Handler{hasPermHook: func(*http.Request, string) bool { return true }}
	no := &Handler{hasPermHook: func(*http.Request, string) bool { return false }}
	if !yes.mayReleaseSaver(r) || no.mayReleaseSaver(r) {
		t.Error("Prüfhaken der Tests wird nicht befolgt")
	}
}
