package web

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
)

func (e *histEnv) getRecords(u *users.User, infra, query string) string {
	e.t.Helper()
	r := chi.NewRouter()
	r.Get("/infrastructure/{id}/records", e.h.InfraRecordsWeb)
	req := httptest.NewRequest("GET", "/infrastructure/"+infra+"/records?"+query, nil)
	req = req.WithContext(context.WithValue(req.Context(), "user", u))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != 200 {
		e.t.Fatalf("%s: %d %s", query, w.Code, w.Body.String())
	}
	return w.Body.String()
}

// recordsEnv: eine Anlage mit offenem, erledigtem und archiviertem Ticket und einem Stillstand.
func recordsEnv(t *testing.T) (*histEnv, string, *users.User) {
	e := newHistEnv(t)
	maker := e.user("Mia", "Macher")
	root := e.infra("Wurzel", "", "")
	ins := func(title, status, archived string) {
		e.row("tickets", `INSERT INTO tickets (title, description, status, infrastructure_id, created_by, archived_at, resolved_at)
			VALUES ($1, '', $2::text::ticket_status, $3::uuid, $4::uuid, NULLIF($5,'')::timestamptz, CASE WHEN $2::text IN ('resolved','closed') THEN now() END) RETURNING id::text`,
			title, status, root, maker.ID, archived)
	}
	ins("T-offen", "open", "")
	ins("T-erledigt", "resolved", "")
	ins("T-archiviert", "closed", "2026-01-01")
	e.row("downtimes", `INSERT INTO downtimes (infrastructure_id, reason_name, started_at, ended_at, origin)
		VALUES ($1::uuid, 'D-Grund', now() - interval '2 hours', now() - interval '1 hour', 'manual') RETURNING id::text`, root)
	return e, root, e.infraViewer("Alex", "Ueberall")
}

func TestInfraRecordsTab(t *testing.T) {
	e, root, all := recordsEnv(t)
	body := e.getRecords(all, root, "")
	for _, want := range []string{"T-offen", "T-erledigt", "T-archiviert", "D-Grund", "Archiviert", "Erledigt", "Offen"} {
		if !strings.Contains(body, want) {
			t.Errorf("%q fehlt: %s", want, body)
		}
	}
	if strings.Contains(body, `href=""`) {
		t.Error("Stillstand hat keine Detailseite, kein leerer Verweis")
	}
	if !strings.Contains(body, `href="/tickets/`) {
		t.Error("Verweis auf das Ticket fehlt")
	}
	b, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", "infra_detail.gohtml"))
	if err != nil {
		t.Fatal(err)
	}
	tpl := string(b)
	if !strings.Contains(tpl, `data-tab="records"`) || !strings.Contains(tpl, `data-pane="records"`) || !strings.Contains(tpl, `/infrastructure/{{.Node.ID}}/records`) {
		t.Error("Reiter „Vorgänge“ fehlt in infra_detail")
	}
}

func TestInfraRecordsStateFilter(t *testing.T) {
	e, root, all := recordsEnv(t)
	body := e.getRecords(all, root, "filtered=1&children=1&state=archiviert")
	if !strings.Contains(body, "T-archiviert") || strings.Contains(body, "T-offen") || strings.Contains(body, "T-erledigt") {
		t.Errorf("nur archivierte erwartet: %s", body)
	}
	body = e.getRecords(all, root, "filtered=1&children=1&state=erledigt")
	if !strings.Contains(body, "T-erledigt") || strings.Contains(body, "T-archiviert") || strings.Contains(body, "T-offen") {
		t.Errorf("nur erledigte erwartet: %s", body)
	}
	body = e.getRecords(all, root, "filtered=1&children=1&state=offen&kind=ticket")
	if !strings.Contains(body, "T-offen") || strings.Contains(body, "T-erledigt") || strings.Contains(body, "D-Grund") {
		t.Errorf("nur offene Tickets erwartet: %s", body)
	}
	body = e.getRecords(all, root, "filtered=1&children=1&kind=downtime")
	if !strings.Contains(body, "D-Grund") || strings.Contains(body, "T-offen") {
		t.Errorf("nur Stillstand erwartet: %s", body)
	}
}

func TestInfraRecordsChildren(t *testing.T) {
	e := newHistEnv(t)
	maker := e.user("Mia", "Macher")
	root := e.infra("Wurzel", "", "")
	child := e.infra("Kind", root, "")
	e.row("tickets", `INSERT INTO tickets (title, description, infrastructure_id, created_by) VALUES ('T-kind', '', $1::uuid, $2::uuid) RETURNING id::text`, child, maker.ID)
	all := e.infraViewer("Alex", "Ueberall")
	if body := e.getRecords(all, root, ""); !strings.Contains(body, "T-kind") {
		t.Errorf("Standard: Unteranlagen einbeziehen: %s", body)
	}
	if body := e.getRecords(all, root, "filtered=1"); strings.Contains(body, "T-kind") {
		t.Errorf("ohne Haken keine Unteranlagen: %s", body)
	}
	if body := e.getRecords(all, root, "filtered=1&children=1"); !strings.Contains(body, "T-kind") {
		t.Errorf("mit Haken Unteranlagen: %s", body)
	}
}

func TestInfraRecordsDeptScope(t *testing.T) {
	e := newHistEnv(t)
	maker := e.user("Mia", "Macher")
	a, b := e.dept("A"), e.dept("B")
	root := e.infra("Wurzel", "", "")
	inA := e.infra("Halle A", root, a)
	inB := e.infra("Halle B", root, b)
	e.row("tickets", `INSERT INTO tickets (title, description, infrastructure_id, created_by) VALUES ('T-in-A', '', $1::uuid, $2::uuid) RETURNING id::text`, inA, maker.ID)
	e.row("tickets", `INSERT INTO tickets (title, description, infrastructure_id, created_by) VALUES ('T-in-B', '', $1::uuid, $2::uuid) RETURNING id::text`, inB, maker.ID)
	role := "scoped" + e.sfx
	e.exec(`INSERT INTO roles (key, label, department_id) VALUES ($1, 'Nur A', $2::uuid)`, role, a)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM roles WHERE key = $1`, role) })
	scoped := e.user("Sven", "Scoped")
	scoped.Role = users.Role(role)
	e.grant(scoped, "infrastructure.view", "")
	body := e.getRecords(scoped, root, "")
	if !strings.Contains(body, "T-in-A") || strings.Contains(body, "T-in-B") {
		t.Errorf("nur Abteilung A erwartet: %s", body)
	}
	all := e.infraViewer("Alex", "Ueberall")
	if body := e.getRecords(all, root, ""); !strings.Contains(body, "T-in-B") {
		t.Errorf("ohne Einschränkung beide: %s", body)
	}
}
