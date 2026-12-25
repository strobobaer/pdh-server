//go:build integration

// Übersicht der Benutzerverwaltung gegen die Labor-Datenbank: Recht, Sicht und Widgets.
package web

import (
	"net/http"
	"strings"
	"testing"

	"pdh/internal/core/users"
)

func TestUserOverviewIntegration(t *testing.T) {
	e := newSREnv(t)
	e.h.users = users.NewService(users.NewRepository(e.pool), "test-secret", 1)
	admin := e.newFrameUser("uoadm", permUsersManage)
	plain := e.newFrameUser("uoplain")
	e.warm()
	e.inRepoRoot()

	w := e.serve("/uebersicht/{area}", e.h.AreaOverviewPage, e.req("GET", overviewUsersURL, admin, nil))
	html := w.Body.String()
	if w.Code != http.StatusOK {
		t.Fatalf("Übersicht: %d %s", w.Code, w.Header().Get("Location"))
	}
	for _, s := range []string{`data-dw-base="/uebersicht/benutzer"`, "list_users_open", "leaf-overview", "grid-edit"} {
		if !strings.Contains(html, s) {
			t.Errorf("Übersicht ohne %q", s)
		}
	}
	w = e.serve("/uebersicht/{area}", e.h.AreaOverviewPage, e.req("GET", overviewUsersURL, plain, nil))
	if w.Code != http.StatusFound || w.Header().Get("Location") != "/users" {
		t.Errorf("ohne Recht: %d %s", w.Code, w.Header().Get("Location"))
	}
	// jedes Widget lädt mit Recht Daten und liefert ohne Recht nichts
	for _, typ := range []string{"stat_users", "stat_users_never", "list_users_open", "list_users_dept", "list_users_role", "list_users_recent"} {
		d, _ := widgetDef(typ)
		for _, uid := range []string{admin, plain} {
			ctx := e.req("GET", "/", uid, nil).Context()
			data, err := d.load(e.h, ctx, uid, WidgetInstance{Type: typ}, func(string) bool { return true })
			if err != nil {
				t.Fatalf("%s: %v", typ, err)
			}
			if st, ok := data.(statData); ok {
				if (st.Value == "–") != (uid == plain) {
					t.Errorf("%s für %s: %q", typ, uid, st.Value)
				}
			} else if l, _ := data.([]listItem); uid == plain && len(l) > 0 {
				t.Errorf("%s ohne Recht: %d Zeilen", typ, len(l))
			}
		}
	}
	rows, ok, err := e.h.userOverviewRows(e.req("GET", "/", admin, nil).Context(), admin)
	if err != nil || !ok || len(rows) < 2 {
		t.Fatalf("Zeilen: %v %v %d", ok, err, len(rows))
	}
}
