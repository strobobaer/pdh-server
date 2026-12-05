package web

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/infrastructure"
	"pdh/internal/core/users"
)

// Anlagen-Historie: Einträge zu Vorgängen einer Art ohne Ansichtsrecht erscheinen nicht – weder
// der Vorgang noch seine Maßnahmen, Kommentare und Teile, auch nicht angeheftet (wie im Reiter
// „Vorgänge“). Die Art kommt aus der Quelle (Vorgangsspalten, ref_type), nie aus Adresse oder Titel.

// histViewEnv: eine Anlage mit Störung, Ticket, Rüstzeit, Stillstand und Kommentaren an allen Arten.
func histViewEnv(t *testing.T) (e *histEnv, root, fault string) {
	t.Helper()
	e = newHistEnv(t)
	maker := e.user("Mia", "Macher")
	root = e.infra("Wurzel", "", "")
	fault = e.fault("HF-Stoerung", "x", root, maker)
	e.faultAction(fault, "HF-Massnahme", maker, time.Now())
	ticket := e.row("tickets", `INSERT INTO tickets (title, description, infrastructure_id, created_by) VALUES ('HT-Ticket', '', $1::uuid, $2::uuid) RETURNING id::text`, root, maker.ID)
	setup := e.id(`INSERT INTO setup_times (infrastructure_id, started_at, ended_at, reason_id, origin, status, max_minutes, grace_minutes, created_by)
		VALUES ($1::uuid, now() - interval '2 hours', now() - interval '1 hour', (SELECT id FROM setup_reasons ORDER BY sort LIMIT 1), 'manual', 'done', 120, 15, $2::uuid) RETURNING id::text`, root, maker.ID)
	down := e.id(`INSERT INTO downtimes (infrastructure_id, started_at, ended_at, origin, created_by)
		VALUES ($1::uuid, now() - interval '2 hours', now() - interval '1 hour', 'manual', $2::uuid) RETURNING id::text`, root, maker.ID)
	com := func(text, refType, refID string, pinned bool) {
		e.exec(`INSERT INTO infrastructure_comments (infrastructure_id, ref_type, ref_id, text, pinned, created_by)
			VALUES ($1::uuid, NULLIF($2,''), NULLIF($3,'')::uuid, $4, $5, $6::uuid)`, root, refType, refID, text, pinned, maker.ID)
	}
	com("HK-Fault", "fault", fault, false)
	com("HK-FaultPin", "fault", fault, true)
	com("HK-Setup", "setup", setup, false)
	com("HK-SetupPin", "setup", setup, true)
	com("HK-Down", "downtime", down, false)
	com("HK-DownPin", "downtime", down, true)
	com("HK-Clean", "clean", setup, false)
	com("HK-Unbekannt", "was-anderes", ticket, false)
	com("HK-LeereArt", "", ticket, false)
	com("HK-LeerePin", "", ticket, true)
	com("HK-Frei", "", "", false)
	com("HK-FreiPin", "", "", true)
	t.Cleanup(func() {
		c := context.Background()
		_, _ = e.pool.Exec(c, `DELETE FROM infrastructure_comments WHERE infrastructure_id = $1::uuid`, root)
		_, _ = e.pool.Exec(c, `DELETE FROM fault_actions WHERE fault_id = $1::uuid`, fault)
		_, _ = e.pool.Exec(c, `DELETE FROM setup_times WHERE id = $1::uuid`, setup)
		_, _ = e.pool.Exec(c, `DELETE FROM downtimes WHERE id = $1::uuid`, down)
	})
	return e, root, fault
}

func histHas(t *testing.T, body string, want bool, labels ...string) {
	t.Helper()
	for _, s := range labels {
		if strings.Contains(body, s) != want {
			t.Errorf("%s: sichtbar=%v, erwartet %v", s, !want, want)
		}
	}
}

func TestInfraHistoryNeedsViewRightOfKind(t *testing.T) {
	e, root, _ := histViewEnv(t)
	u := e.recordsViewer("Nora", "tickets.view")
	body := e.getInfra(u, root, "").Body.String()
	histHas(t, body, false, "HF-Stoerung", "HF-Massnahme", "HK-Fault", "HK-FaultPin", "HK-Setup", "HK-SetupPin", "HK-Down", "HK-DownPin", "HK-Clean")
	// Bezug mit unbekannter oder leerer Art ist verborgen (verschließend), freie Kommentare bleiben
	histHas(t, body, false, "HK-Unbekannt", "HK-LeereArt", "HK-LeerePin")
	histHas(t, body, true, "HT-Ticket", "HK-Frei", "HK-FreiPin")

	// Filter-Chips verborgener Arten fehlen (kein „0“)
	req := httptest.NewRequest("GET", "/infrastructure/"+root+"/history", nil)
	req = req.WithContext(context.WithValue(req.Context(), "user", u))
	res, err := e.h.loadInfraHistory(context.Background(), req, root, parseInfraHistoryFilter(req), 50)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range res.Modules {
		if m.Key == "fault" || m.Key == setupRef {
			t.Errorf("Chip %s trotz fehlendem Recht", m.Key)
		}
	}

	body = e.getInfra(e.recordsViewer("Willi", "faults.view"), root, "").Body.String()
	histHas(t, body, true, "HF-Stoerung", "HF-Massnahme", "HK-Fault", "HK-FaultPin", "HK-Frei")
	histHas(t, body, false, "HT-Ticket", "HK-Setup", "HK-Down", "HK-Unbekannt")
}

func TestInfraHistoryCommentsOfSetupAndDowntime(t *testing.T) {
	e, root, _ := histViewEnv(t)
	body := e.getInfra(e.recordsViewer("Sina", "setup.view"), root, "").Body.String()
	histHas(t, body, true, "HK-Setup", "HK-SetupPin", "HK-Clean")
	histHas(t, body, false, "HK-Down", "HK-DownPin", "HK-Fault")
	body = e.getInfra(e.recordsViewer("Dora", "downtime.view"), root, "").Body.String()
	histHas(t, body, true, "HK-Down", "HK-DownPin")
	histHas(t, body, false, "HK-Setup", "HK-SetupPin", "HK-Clean", "HK-Fault")
}

// Teile: Art und Kennung des Vorgangs kommen aus der Lagerbewegung, nicht aus dem Titel.
func TestInfraHistoryPartsFollowKind(t *testing.T) {
	e, root, fault := histViewEnv(t)
	maker := e.user("Pia", "Teile")
	part := e.id(`INSERT INTO spare_parts (part_number, name, created_by) VALUES ($1, 'HP-Teil', $2::uuid) RETURNING id::text`, "HP"+e.sfx, maker.ID)
	ticket := e.row("tickets", `INSERT INTO tickets (title, description, infrastructure_id, created_by) VALUES ('HT-Zwei', '', $1::uuid, $2::uuid) RETURNING id::text`, root, maker.ID)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM stock_movements WHERE part_id = $1::uuid`, part)
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM spare_parts WHERE id = $1::uuid`, part)
	})
	// Der Titel der Störung sieht wie ein Ticket aus – die Art zählt aus der Spalte
	e.exec(`UPDATE faults SET title = 'Ticket: HF-Stoerung' WHERE id = $1::uuid`, fault)
	e.exec(`INSERT INTO stock_movements (part_id, type, qty, qty_before, qty_after, created_by, fault_id) VALUES ($1::uuid, 'out', 1, 5, 4, $2::uuid, $3::uuid)`, part, maker.ID, fault)

	noFault := e.recordsViewer("Tom", "tickets.view")
	body := e.getInfra(noFault, root, "").Body.String()
	histHas(t, body, false, "HP-Teil")
	if strings.Contains(body, "HP"+e.sfx) || !strings.Contains(body, "Keine Ersatzteile über") {
		t.Errorf("Ersatzteil-Auswertung ohne Recht: %s", body)
	}
	withFault := e.recordsViewer("Fia", "faults.view")
	body = e.getInfra(withFault, root, "").Body.String()
	histHas(t, body, true, "HP-Teil")
	if strings.Contains(body, "Keine Ersatzteile über") {
		t.Errorf("Ersatzteil-Auswertung fehlt trotz Recht")
	}
	before := strings.Count(e.getInfra(withFault, root, "filtered=1&children=1&module=part").Body.String(), "HP-Teil")
	// Bewegung an Störung UND Ticket: verborgen, wenn eine der Arten fehlt
	e.exec(`INSERT INTO stock_movements (part_id, type, qty, qty_before, qty_after, created_by, fault_id, ticket_id) VALUES ($1::uuid, 'out', 2, 4, 2, $2::uuid, $3::uuid, $4::uuid)`, part, maker.ID, fault, ticket)
	body = e.getInfra(withFault, root, "filtered=1&children=1&module=part").Body.String()
	if n := strings.Count(body, "HP-Teil"); n != before || before == 0 {
		t.Errorf("nur die reine Störungsbuchung erwartet, gefunden: %d", n)
	}
}

// Ein Ansichtsrecht nur in Abteilung A: Störungen aus A erscheinen, aus B nicht.
// Der Test sichert die Abteilungsgrenze der ROLLE (sie ist hier ebenfalls auf A
// begrenzt). Die Abteilungsebene eines einzelnen Ansichtsrechts gilt für Vorgänge
// bisher nirgends (Bestand, eigenes Paket „Ansichtsrechte mit Abteilungsebene“).
func TestInfraHistoryViewRightOnlyInDepartment(t *testing.T) {
	e := newHistEnv(t)
	maker := e.user("Mia", "Macher")
	a, b := e.dept("A"), e.dept("B")
	root := e.infra("Wurzel", "", "")
	inA := e.infra("Halle A", root, a)
	inB := e.infra("Halle B", root, b)
	e.fault("HD-Fault-A", "", inA, maker)
	e.fault("HD-Fault-B", "", inB, maker)
	role := "deptview" + e.sfx
	e.exec(`INSERT INTO roles (key, label, department_id) VALUES ($1, 'Nur A', $2::uuid)`, role, a)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM roles WHERE key = $1`, role) })
	u := e.user("Dirk", "Dept")
	u.Role = users.Role(role)
	e.grant(u, "infrastructure.view", "")
	e.grant(u, "faults.view", a)
	body := e.getInfra(u, root, "").Body.String()
	histHas(t, body, true, "HD-Fault-A")
	histHas(t, body, false, "HD-Fault-B")
}

// CSV-Export: gleiche Regel wie die Liste.
func TestInfraHistoryCSVNeedsViewRight(t *testing.T) {
	e, root, _ := histViewEnv(t)
	e.h.infra = infrastructure.NewService(infrastructure.NewRepository(e.pool))
	get := func(u *users.User) string {
		r := chi.NewRouter()
		r.Get("/infrastructure/{id}/history.csv", e.h.InfraHistoryCSV)
		req := httptest.NewRequest("GET", "/infrastructure/"+root+"/history.csv", nil)
		req = req.WithContext(context.WithValue(req.Context(), "user", u))
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != 200 {
			t.Fatalf("CSV: %d %s", w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	body := get(e.recordsViewer("Cora", "tickets.view"))
	histHas(t, body, false, "HF-Stoerung", "HF-Massnahme", "HK-Fault", "HK-Setup", "HK-Down", "HK-Unbekannt")
	histHas(t, body, true, "HT-Ticket", "HK-Frei")
	body = get(e.recordsViewer("Cleo", "faults.view", "setup.view", "downtime.view"))
	histHas(t, body, true, "HF-Stoerung", "HK-Fault", "HK-Setup", "HK-Down")
}
