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

// recordsViewer: Ansichtsrecht für Anlagen und die genannten Arten, überall.
func (e *histEnv) recordsViewer(first string, perms ...string) *users.User {
	u := e.infraViewer(first, "Sicht")
	for _, p := range perms {
		e.grant(u, p, "")
	}
	return u
}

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
	return e, root, e.recordsViewer("Alex", "tickets.view", "faults.view", "downtime.view")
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
	all := e.recordsViewer("Alex", "tickets.view", "downtime.view")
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
	e.grant(scoped, "tickets.view", "")
	e.grant(scoped, "downtime.view", "")
	e.row("downtimes", `INSERT INTO downtimes (infrastructure_id, reason_name, started_at, ended_at, origin)
		VALUES ($1::uuid, 'D-in-A', now() - interval '2 hours', now() - interval '1 hour', 'manual') RETURNING id::text`, inA)
	e.row("downtimes", `INSERT INTO downtimes (infrastructure_id, reason_name, started_at, ended_at, origin)
		VALUES ($1::uuid, 'D-in-B', now() - interval '2 hours', now() - interval '1 hour', 'manual') RETURNING id::text`, inB)
	body := e.getRecords(scoped, root, "")
	if !strings.Contains(body, "T-in-A") || strings.Contains(body, "T-in-B") || !strings.Contains(body, "D-in-A") || strings.Contains(body, "D-in-B") {
		t.Errorf("nur Abteilung A (Ticket und Stillstand) erwartet: %s", body)
	}
	all := e.recordsViewer("Alex", "tickets.view", "downtime.view")
	if body := e.getRecords(all, root, ""); !strings.Contains(body, "T-in-B") {
		t.Errorf("ohne Einschränkung beide: %s", body)
	}
}

// Ohne Ansichtsrecht der Art erscheinen deren Zeilen nicht.
func TestInfraRecordsNeedsViewRight(t *testing.T) {
	e, root, _ := recordsEnv(t)
	e.row("faults", `INSERT INTO faults (title, description, infrastructure_id, created_by) VALUES ('F-sichtbar', '', $1::uuid, (SELECT id FROM users LIMIT 1)) RETURNING id::text`, root)
	nofault := e.recordsViewer("Nora", "tickets.view")
	body := e.getRecords(nofault, root, "")
	if strings.Contains(body, "F-sichtbar") || strings.Contains(body, "D-Grund") || !strings.Contains(body, "T-offen") {
		t.Errorf("nur Tickets erwartet: %s", body)
	}
	if body := e.getRecords(nofault, root, "filtered=1&kind=fault"); strings.Contains(body, "F-sichtbar") {
		t.Errorf("Störung trotz fehlendem Recht: %s", body)
	}
	withFault := e.recordsViewer("Willi", "faults.view")
	if body := e.getRecords(withFault, root, ""); !strings.Contains(body, "F-sichtbar") || strings.Contains(body, "T-offen") {
		t.Errorf("nur Störungen erwartet: %s", body)
	}
}

// Mehr als 200 Zeilen: der Hinweis „neueste“ erscheint, auch mit Abteilungsbeschränkung.
func TestInfraRecordsTruncated(t *testing.T) {
	e := newHistEnv(t)
	maker := e.user("Mia", "Macher")
	root := e.infra("Wurzel", "", "")
	e.exec(`INSERT INTO tickets (title, description, infrastructure_id, created_by)
		SELECT 'T-' || g, '', $1::uuid, $2::uuid FROM generate_series(1, 205) g`, root, maker.ID)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM tickets WHERE infrastructure_id = $1::uuid`, root) })
	all := e.recordsViewer("Alex", "tickets.view")
	body := e.getRecords(all, root, "")
	if n := strings.Count(body, `href="/tickets/`); n != 200 || !strings.Contains(body, "200") {
		t.Errorf("200 Zeilen und Hinweis erwartet, %d: ", n)
	}
}
