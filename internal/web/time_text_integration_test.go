//go:build integration

package web

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"pdh/internal/core/infrastructure"
	"pdh/internal/core/users"
)

// TestTimeTextCard: Die Seite „Zeitbuchungen“ bietet fehlende Texte zum Nachtragen an und kennzeichnet die Zeile.
func TestTimeTextCard(t *testing.T) {
	i18nDir = filepath.Join("..", "..", "web", "i18n")
	tmpl := loadTestTemplates(t)
	w := newTWEnv(t)
	u := w.person("ztxt")
	h := &Handler{db: w.pool, rbac: w.rb, tmpl: tmpl, infra: infrastructure.NewService(infrastructure.NewRepository(w.pool)),
		time: w.h.time, users: users.NewService(users.NewRepository(w.pool), "test", 1)}
	page := func() string {
		rec := httptest.NewRecorder()
		h.TimeTracking(rec, withUser(httptest.NewRequest(http.MethodGet, "/time?von="+tdAt(2, 0, 0).Format("2006-01-02"), nil), &users.User{ID: u, Role: users.Role(w.role)}))
		if rec.Code != http.StatusOK {
			t.Fatalf("seite: %d", rec.Code)
		}
		return rec.Body.String()
	}
	open := w.entry(u, "Störung: Ölleck am Zylinder", tdAt(1, 8, 0), tptr(tdAt(1, 9, 30)))
	w.entry(u, "Störung: Band 7 steht – Lager getauscht", tdAt(1, 10, 0), tptr(tdAt(1, 11, 0)))
	if strings.Contains(page(), `id="te-text-card"`) {
		t.Error("Karte ohne fehlenden Text")
	}
	w.exec(`UPDATE time_entries SET text_open = true WHERE id = $1::uuid`, open)
	body := page()
	if !strings.Contains(body, `id="te-text-card"`) || strings.Count(body, `id="text-`) != 1 || !strings.Contains(body, `id="text-`+open+`"`) {
		t.Error("Karte „Text nachtragen“ fehlt")
	}
	if strings.Count(body, `class="te-text-open"`) != 1 {
		t.Error("Zeile ohne Kennzeichen „Text fehlt noch“")
	}
}
