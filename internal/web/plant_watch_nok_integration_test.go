//go:build integration

// nOK aus der Schnellübersicht → Ticket (plant_watch_nok.go) und Einfärben durch offene Vorgänge.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run PlantWatch ./internal/web/
package web

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"pdh/internal/modules/tickets"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestPlantWatchNOKTicketIntegration(t *testing.T) {
	dsn := os.Getenv("PDH_TEST_DSN")
	if dsn == "" {
		t.Skip("PDH_TEST_DSN nicht gesetzt")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	id := func(q string, args ...interface{}) string {
		t.Helper()
		var v string
		must(pool.QueryRow(ctx, q, args...).Scan(&v))
		return v
	}
	h := &Handler{db: pool, tickets: tickets.NewService(tickets.NewRepository(pool))}
	sfx := strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")
	user := id(`INSERT INTO users (username, email, password_hash, first_name, last_name, role, department, phone)
		VALUES ($1::text, $1::text || '@x', 'x', 'Nora', 'W', 'technician', '', '') RETURNING id::text`, "nok"+sfx)
	kammer := id(`INSERT INTO infrastructure (name, type) VALUES ('Kammer '||$1::text, 'drying_chamber') RETURNING id::text`, sfx)
	motor, _ := chamberKindOf("motor")

	set := func(nok bool) bool {
		t.Helper()
		tx, err := pool.Begin(ctx)
		must(err)
		defer tx.Rollback(ctx)
		created, err := h.nokComponentTx(ctx, tx, kammer, motor, 2, nok, "Lager defekt", user)
		must(err)
		must(tx.Commit(ctx))
		return created != nil
	}
	count := func(q string) (n int) {
		t.Helper()
		must(pool.QueryRow(ctx, q, kammer).Scan(&n))
		return n
	}
	ticketCount := `SELECT COUNT(*) FROM tickets WHERE infrastructure_id = $1::uuid`
	comments := `SELECT COUNT(*) FROM ticket_comments c JOIN tickets t ON t.id = c.ticket_id WHERE t.infrastructure_id = $1::uuid`

	if !set(true) {
		t.Fatal("erstes nOK legt kein Ticket an")
	}
	if set(false) || set(true) {
		t.Error("solange das Ticket offen ist, darf kein zweites entstehen")
	}
	if n, c := count(ticketCount), count(comments); n != 1 || c != 2 {
		t.Errorf("Tickets %d (soll 1), Vermerke %d (soll 2: wieder OK, erneut nOK)", n, c)
	}
	stats := func() watchStats { return h.watchStatsFor(ctx, []string{kammer}, constructionSight{})[kammer] }
	if s := stats(); s.Tickets != 1 || s.State() != "amber" {
		t.Errorf("offenes Ticket färbt gelb: %+v %s", s, s.State())
	}

	// Ticket erledigt → das nächste nOK legt ein neues an.
	_, err = pool.Exec(ctx, `UPDATE tickets SET status = 'closed' WHERE infrastructure_id = $1::uuid`, kammer)
	must(err)
	if s := stats(); s.Tickets != 0 || s.State() != "green" {
		t.Errorf("erledigtes Ticket färbt nicht: %+v", s)
	}
	if !set(true) {
		t.Error("nach erledigtem Ticket fehlt das neue")
	}

	// Meldung an der Anlage selbst färbt rot, eine offene Aufgabe gelb.
	tx, err := pool.Begin(ctx)
	must(err)
	_, err = h.nokCreateTx(ctx, tx, kammer, "", 0, "Kammer: nOK – Tor klemmt", "Tor klemmt", user)
	must(err)
	must(tx.Commit(ctx))
	if s := stats(); s.Reported != 1 || s.State() != "red" {
		t.Errorf("nOK-Meldung an der Anlage färbt rot: %+v %s", s, s.State())
	}
	_, err = pool.Exec(ctx, `UPDATE tickets SET status = 'closed' WHERE infrastructure_id = $1::uuid`, kammer)
	must(err)
	_, err = pool.Exec(ctx, `INSERT INTO tasks (title, infrastructure_id, created_by) VALUES ('Filter prüfen', $1::uuid, $2::uuid)`, kammer, user)
	must(err)
	if s := stats(); s.Tasks != 1 || s.State() != "amber" {
		t.Errorf("offene Aufgabe färbt gelb: %+v %s", s, s.State())
	}

	_, _ = pool.Exec(ctx, `DELETE FROM tasks WHERE infrastructure_id = $1::uuid`, kammer)
	_, _ = pool.Exec(ctx, `DELETE FROM tickets WHERE infrastructure_id = $1::uuid`, kammer)
	_, _ = pool.Exec(ctx, `DELETE FROM infrastructure WHERE id = $1::uuid`, kammer)
}
