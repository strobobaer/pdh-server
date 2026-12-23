//go:build integration

// Integrationstest Dringlichkeit: die SQL-Ordnung der zentralen Regel (internal/core/urgency) gegen echte Postgres –
// hoch/kritisch zuerst, dann Fälligkeit (überfällig zuerst, ohne Termin zuletzt), dann Anlagedatum/Kennung.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run UrgencyOrder ./internal/web/
package web

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"pdh/internal/core/rbac"
	"pdh/internal/core/urgency"
	"pdh/internal/core/users"
	"pdh/internal/modules/faults"
	"pdh/internal/modules/tickets"
)

func TestUrgencyOrderIntegration(t *testing.T) {
	dsn := os.Getenv("PDH_TEST_DSN")
	if dsn == "" {
		t.Skip("PDH_TEST_DSN nicht gesetzt")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close) // zuerst eingetragen = zuletzt ausgeführt, nach dem Aufräumen unten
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
	rb := rbac.NewService(rbac.NewRepository(pool))
	must(rb.Warm(ctx))
	us := users.NewService(users.NewRepository(pool), "test-secret", 1)
	h := &Handler{db: pool, rbac: rb, users: us, jwtSecret: "test-secret"}
	sfx := strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")

	plainRole := "urgplain" + sfx
	_, err = pool.Exec(ctx, `INSERT INTO roles (key, label) VALUES ($1, 'URG ohne Abteilung')`, plainRole)
	must(err)
	admin := id(`INSERT INTO users (username, email, password_hash, first_name, last_name, role, department, phone)
		VALUES ($1::text, $1::text || '@x', 'x', 'Urg', 'S', $2, '', '') RETURNING id::text`, "urgadam"+sfx, plainRole)
	hall := id(`INSERT INTO infrastructure (name, type) VALUES ('URG Halle', 'building') RETURNING id::text`)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = pool.Exec(bg, `DELETE FROM tickets WHERE title LIKE 'URG-%' AND created_by = $1::uuid`, admin)
		_, _ = pool.Exec(bg, `DELETE FROM faults WHERE title LIKE 'URG-%' AND created_by = $1::uuid`, admin)
		_, _ = pool.Exec(bg, `DELETE FROM infrastructure WHERE id = $1::uuid`, hall)
		_, _ = pool.Exec(bg, `DELETE FROM users WHERE id = $1::uuid`, admin)
		_, _ = pool.Exec(bg, `DELETE FROM roles WHERE key = $1`, plainRole)
	})

	// Tickets: (Name, Priorität, Fälligkeit in Tagen ab heute; 99 = ohne Termin)
	type row struct {
		name string
		prio string
		due  int
	}
	rows := []row{
		{"mittel-bald", "medium", 1},
		{"niedrig-ueberfaellig", "low", -4},
		{"hoch-spaet", "high", 20},
		{"mittel-ohne", "medium", 99},
		{"kritisch-bald", "critical", 2},
		{"hoch-ohne", "high", 99},
	}
	want := "kritisch-bald,hoch-spaet,hoch-ohne,niedrig-ueberfaellig,mittel-bald,mittel-ohne"
	for _, r := range rows {
		due := any(nil)
		if r.due != 99 {
			due = time.Now().AddDate(0, 0, r.due)
		}
		must(execOnly(pool, ctx, `INSERT INTO tickets (title, description, priority, status, created_by, infrastructure_id, due_date)
			VALUES ($1, '', $2, 'open', $3::uuid, $4::uuid, $5)`, "URG-"+r.name+"-"+sfx, r.prio, admin, hall, due))
	}
	names := func(titles []string) string {
		var out []string
		for _, ti := range titles {
			if strings.HasPrefix(ti, "URG-") && strings.HasSuffix(ti, "-"+sfx) {
				out = append(out, strings.TrimSuffix(strings.TrimPrefix(ti, "URG-"), "-"+sfx))
			}
		}
		return strings.Join(out, ",")
	}

	// 1. die Regel selbst als SQL
	var direct []string
	rs, err := pool.Query(ctx, `SELECT t.title FROM tickets t WHERE t.title LIKE $1 ORDER BY `+urgency.OrderBy("t.priority", "t.due_date", "t.created_at", "t.id"), "URG-%-"+sfx)
	must(err)
	for rs.Next() {
		var s string
		must(rs.Scan(&s))
		direct = append(direct, s)
	}
	rs.Close()
	if got := names(direct); got != want {
		t.Errorf("SQL-Regel: %s, erwartet %s", got, want)
	}

	// 2. Modul-Liste (Seiten, API)
	list, err := tickets.NewRepository(pool).List(ctx, "")
	must(err)
	var mod []string
	for _, tk := range list {
		mod = append(mod, tk.Title)
	}
	if got := names(mod); got != want {
		t.Errorf("tickets.List: %s, erwartet %s", got, want)
	}

	// 3. Widget „Aktuelle Tickets“ (ohne Fälligkeitsgrenze)
	d, err := loadListFaults(h, ctx, admin, WidgetInstance{Type: "list_faults", Config: map[string]string{"art": "ticket", "tage": "0"}}, func(string) bool { return true })
	must(err)
	var wid []string
	for _, it := range d.(widgetList).Items {
		wid = append(wid, it.Title)
	}
	if got := names(wid); got != want {
		t.Errorf("Widget: %s, erwartet %s", got, want)
	}

	// 4. „Meine Vorgänge“ (Union über Arten, Fälligkeit als Datum): hoch zuerst, ohne Termin zuletzt
	_, err = pool.Exec(ctx, `UPDATE tickets SET assigned_to = $1::uuid WHERE title LIKE $2`, admin, "URG-%-"+sfx)
	must(err)
	mine, err := h.myOpenWork(ctx, admin, []string{"ticket"}, 50)
	must(err)
	var my []string
	for _, w := range mine {
		my = append(my, w.Title)
	}
	if got := names(my); got != want {
		t.Errorf("myOpenWork: %s, erwartet %s", got, want)
	}

	// 5. Störungen: Schweregrad zählt wie Priorität
	for _, r := range []row{{"f-mittel", "medium", 1}, {"f-hoch", "high", 30}, {"f-niedrig", "low", 99}} {
		due := any(nil)
		if r.due != 99 {
			due = time.Now().AddDate(0, 0, r.due)
		}
		must(execOnly(pool, ctx, `INSERT INTO faults (title, description, severity, status, created_by, infrastructure_id, due_date)
			VALUES ($1, '', $2, 'detected', $3::uuid, $4::uuid, $5)`, "URG-"+r.name+"-"+sfx, r.prio, admin, hall, due))
	}
	fl, err := faults.NewRepository(pool).List(ctx, "")
	must(err)
	var fn []string
	for _, f := range fl {
		fn = append(fn, f.Title)
	}
	if got := names(fn); got != "f-hoch,f-mittel,f-niedrig" {
		t.Errorf("faults.List: %s, erwartet f-hoch,f-mittel,f-niedrig", got)
	}
}
