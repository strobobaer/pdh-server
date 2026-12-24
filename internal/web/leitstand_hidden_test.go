package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Die Seite für Gäste ohne Zugriff zeigt das Hintergrundbild der Anmeldeseite und nur ein Feld mit Text und Link.
func TestLeitstandHiddenBackground(t *testing.T) {
	render := func(b Branding) string {
		brandMu.Lock()
		brandCache = &b
		brandMu.Unlock()
		defer resetBrandingCache()
		w := httptest.NewRecorder()
		(&Handler{}).renderLeitstandHidden(w, httptest.NewRequest(http.MethodGet, "/leitstand", nil))
		if w.Code != http.StatusForbidden {
			t.Fatalf("HTTP %d statt 403", w.Code)
		}
		return w.Body.String()
	}
	with := render(Branding{LoginBG: "/uploads/branding/login-bg-ab12.jpg", LoginBGDim: 40})
	mustContain(t, "mit Bild", with, `url("/uploads/branding/login-bg-ab12.jpg")`, "black 40%", `<main class="box">`, `<a href="/login">`)
	without := render(Branding{LoginBGDim: 40})
	mustContain(t, "ohne Bild", without, `<main class="box">`, `<a href="/login">`)
	if strings.Contains(without, "url(") {
		t.Error("ohne hochgeladenes Bild kein Hintergrundbild")
	}
}
