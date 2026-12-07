//go:build integration

// Einstellbaum im neuen Rahmen gegen die Labor-Datenbank (Baum und Detail Paket 3a,
// Aufgabe 4): Blätter nur mit dem Recht dahinter, klassischer Rahmen ohne Baum.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestSettingsTreeRightsIntegration ./internal/web/
package web

import (
	"net/http"
	"strings"
	"testing"
)

func TestSettingsTreeRightsIntegration(t *testing.T) {
	e := newSREnv(t)
	uBackup := e.newFrameUser("stbk", "system.backup")
	uRoles := e.newFrameUser("strl", "system.manage_roles")
	uAdm := e.newFrameUser("sthn", "system.network", "system.network_admin")
	e.warm()
	e.inRepoRoot()

	page := func(name, pattern string, fn http.HandlerFunc, path, uid string) string {
		t.Helper()
		w := e.serve(pattern, fn, e.req("GET", path, uid, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("%s: HTTP %d %.300s", name, w.Code, w.Body.String())
		}
		return w.Body.String()
	}

	// nur system.backup: Datensicherung mit Einstellbaum, nur das eigene Blatt
	body := page("Datensicherung", "/admin/backup", e.h.BackupPage, "/admin/backup", uBackup)
	for _, want := range []string{`data-wt-kind="settings"`, `class="wt-tree"`, `data-wt-leaf="nav:backup"`, "Datensicherung",
		`data-wt-view="detail"`, `href="/admin/backup?baum=1"`} {
		if !strings.Contains(body, want) {
			t.Errorf("Datensicherung: %q fehlt", want)
		}
	}
	for _, not := range []string{"abschnitt=faelligkeiten", `data-wt-leaf="core:`, `data-wt-leaf="srv:`, `data-wt-leaf="nav:cleanup"`} {
		if strings.Contains(body, not) {
			t.Errorf("Datensicherung zeigt %q ohne Recht", not)
		}
	}

	// genau eine Überschrift: der Seitentitel steht in der Kopfzeile, die Seite bringt keine zweite
	// <h1> mit (Datensicherung, Kategorien, Netzwerk im Einstellbaum)
	if n := strings.Count(body, "<h1"); n != 1 {
		t.Errorf("Datensicherung: %d <h1> statt 1", n)
	}
	for _, c := range []struct {
		name, path string
		fn         http.HandlerFunc
	}{
		{"Kategorien", "/categories", e.h.CategoriesPage},
		{"Netzwerk", "/admin/network", e.h.NetworkPage},
	} {
		b := page(c.name, c.path, c.fn, c.path, uAdm)
		if n := strings.Count(b, "<h1"); n != 1 {
			t.Errorf("%s: %d <h1> statt 1", c.name, n)
		}
	}

	// system.manage_roles: Core-Einstellungen mit den Core-Blättern, ohne Server-Reiter
	body = page("Core", "/core/settings", e.h.CoreSettingsPage, "/core/settings", uRoles)
	for _, want := range []string{`data-wt-kind="settings"`, `data-wt-leaf="core:faelligkeiten"`, `data-wt-leaf="core:push"`,
		`data-wt-leaf="page:pki"`, `data-wt-view="tree"`} {
		if !strings.Contains(body, want) {
			t.Errorf("Core: %q fehlt", want)
		}
	}
	for _, not := range []string{"tab=mail", `data-wt-leaf="srv:`, `data-wt-leaf="nav:backup"`} {
		if strings.Contains(body, not) {
			t.Errorf("Core zeigt %q ohne Recht", not)
		}
	}

	// dieselbe Person im klassischen Rahmen: kein Baum
	e.exec(`UPDATE users SET ui_frame = 'classic' WHERE id = $1::uuid`, uRoles)
	body = page("Core klassisch", "/core/settings", e.h.CoreSettingsPage, "/core/settings", uRoles)
	if strings.Contains(body, `class="wt-tree"`) || strings.Contains(body, `data-wt-kind="settings"`) {
		t.Error("klassischer Rahmen mit Einstellbaum")
	}
}
