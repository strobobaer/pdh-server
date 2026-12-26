//go:build integration

// Integrationstest Widget „Aktuelle Vorgänge“: mehrere Arten, Sichtregel je Abteilung, Rechte je Art, Zähler.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run WidgetVorgaenge ./internal/web/
package web

import (
	"context"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"pdh/internal/core/rbac"
	"pdh/internal/core/users"
)

func TestWidgetVorgaengeIntegration(t *testing.T) {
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
	rb := rbac.NewService(rbac.NewRepository(pool))
	must(rb.Warm(ctx))
	us := users.NewService(users.NewRepository(pool), "test-secret", 1)
	h := &Handler{db: pool, rbac: rb, users: us, jwtSecret: "test-secret"}
	sfx := strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")

	prodA := id(`INSERT INTO departments (name) VALUES ('WV Produktion A '||$1::text) RETURNING id::text`, sfx)
	prodB := id(`INSERT INTO departments (name) VALUES ('WV Produktion B '||$1::text) RETURNING id::text`, sfx)
	roleKey := "wva" + sfx
	_, err = pool.Exec(ctx, `INSERT INTO roles (key, label, department_id) VALUES ($1, 'WV A', $2::uuid)`, roleKey, prodA)
	must(err)
	plainRole := "wvplain" + sfx
	_, err = pool.Exec(ctx, `INSERT INTO roles (key, label) VALUES ($1, 'WV ohne Abteilung')`, plainRole)
	must(err)
	newUser := func(name, role string) string {
		return id(`INSERT INTO users (username, email, password_hash, first_name, last_name, role, department, phone)
			VALUES ($1::text, $1::text || '@x', 'x', $2, 'S', $3, '', '') RETURNING id::text`, name+sfx, name, role)
	}
	pUser := newUser("wvpaula", roleKey)
	admin := newUser("wvadam", plainRole)
	hallA := id(`INSERT INTO infrastructure (name, type, department_id) VALUES ('WV Halle A', 'building', $1::uuid) RETURNING id::text`, prodA)
	hallB := id(`INSERT INTO infrastructure (name, type, department_id) VALUES ('WV Halle B', 'building', $1::uuid) RETURNING id::text`, prodB)

	for _, key := range []string{roleKey, plainRole} {
		grantViewsRole(t, pool, rb, key) // geprüft wird die Abteilung der Rolle
	}
	allow := func(string) bool { return true }
	load := func(uid, art string, can func(string) bool) widgetList {
		t.Helper()
		d, err := loadListFaults(h, ctx, uid, WidgetInstance{Type: "list_faults", Config: map[string]string{"art": art}}, can)
		must(err)
		return d.(widgetList)
	}
	before := load(pUser, "ticket", allow)

	insert := func(infra, tag string) {
		must(execOnly(pool, ctx, `INSERT INTO faults (title, description, severity, status, infrastructure_id, created_by) VALUES ($1, '', 'low', 'detected', $2::uuid, $3::uuid)`, "WV-S-"+tag+sfx, infra, admin))
		must(execOnly(pool, ctx, `INSERT INTO tickets (title, description, priority, status, created_by, infrastructure_id) VALUES ($1, '', 'medium', 'open', $3::uuid, $2::uuid)`, "WV-T-"+tag+sfx, infra, admin))
		must(execOnly(pool, ctx, `INSERT INTO tasks (title, status, created_by, infrastructure_id) VALUES ($1, 'open', $3::uuid, $2::uuid)`, "WV-A-"+tag+sfx, infra, admin))
		must(execOnly(pool, ctx, `INSERT INTO maintenance_tasks (title, infrastructure_id, priority, status, due_date, created_by) VALUES ($1, $2::uuid, 'low', 'open', now() + interval '1 day', $3::uuid)`, "WV-W-"+tag+sfx, infra, admin))
	}
	insert(hallA, "A")
	insert(hallB, "B")
	must(execOnly(pool, ctx, `INSERT INTO faults (title, description, severity, status, infrastructure_id, created_by) VALUES ($1, '', 'low', 'resolved', $2::uuid, $3::uuid)`, "WV-S-fertig"+sfx, hallA, admin))

	has := func(w widgetList, title string) bool {
		for _, it := range w.Items {
			if strings.Contains(it.Title, title) {
				return true
			}
		}
		return false
	}
	num := func(w widgetList) string { return strings.TrimSuffix(w.Counter, " offen") }

	// je Art: nur die gewählte, eigene Abteilung sichtbar, fremde und erledigte nicht
	for art, p := range map[string]string{"fault": "WV-S-", "ticket": "WV-T-", "task": "WV-A-", "maintenance": "WV-W-"} {
		got := load(pUser, art, allow)
		if !has(got, p+"A") || has(got, p+"B") || has(got, "fertig") {
			t.Fatalf("%s: %+v", art, got.Items)
		}
		for other, op := range map[string]string{"fault": "WV-S-", "ticket": "WV-T-", "task": "WV-A-", "maintenance": "WV-W-"} {
			if other != art && has(got, op+"A") {
				t.Fatalf("%s zeigt auch %s", art, other)
			}
		}
		if !strings.HasSuffix(got.Counter, " offen") {
			t.Fatalf("Zähler %s: %q", art, got.Counter)
		}
		if len(got.Cols) == 0 {
			t.Fatalf("keine Board-Spalten für %s", art)
		}
	}
	// keine Obergrenze 6: mehr als 6 Einträge kommen mit
	for i := 0; i < 9; i++ {
		must(execOnly(pool, ctx, `INSERT INTO tickets (title, description, priority, status, created_by, infrastructure_id) VALUES ($1, '', 'medium', 'open', $3::uuid, $2::uuid)`, "WV-T-viele"+strconv.Itoa(i)+sfx, hallA, admin))
	}
	many := load(pUser, "ticket", allow)
	if len(many.Items) < 10 { // (hier noch ohne die späteren Termine)
		t.Fatalf("Obergrenze: nur %d Einträge", len(many.Items))
	}
	after, _ := strconv.Atoi(num(many))
	prev, _ := strconv.Atoi(num(before))
	if after-prev != 10 { // genau die 9 + 1 ohne Termin im Zeitraum
		t.Fatalf("Zähler wächst um %d statt 10", after-prev)
	}

	// Zeitspanne: erst in 30 Tagen fälliges entfällt, ohne Termin und überfälliges bleibt; „alle“ zeigt es
	must(execOnly(pool, ctx, `INSERT INTO tickets (title, description, priority, status, created_by, infrastructure_id, due_date) VALUES ($1, '', 'medium', 'open', $3::uuid, $2::uuid, now() + interval '30 days')`, "WV-T-spaet"+sfx, hallA, admin))
	must(execOnly(pool, ctx, `INSERT INTO tickets (title, description, priority, status, created_by, infrastructure_id, due_date) VALUES ($1, '', 'medium', 'open', $3::uuid, $2::uuid, now() - interval '3 days')`, "WV-T-ueberfaellig"+sfx, hallA, admin))
	d14 := load(pUser, "ticket", allow)
	if has(d14, "WV-T-spaet") || !has(d14, "WV-T-ueberfaellig") || !has(d14, "WV-T-A") {
		t.Fatalf("14 Tage: %+v", d14.Items)
	}
	dAll, err := loadListFaults(h, ctx, pUser, WidgetInstance{Config: map[string]string{"art": "ticket", "tage": "0"}}, allow)
	must(err)
	if !has(dAll.(widgetList), "WV-T-spaet") {
		t.Fatal("tage=0 muss alles zeigen")
	}
	// Schweregrad hoch zuerst, dann der Älteste zuerst (FIFO)
	must(execOnly(pool, ctx, `INSERT INTO tickets (title, description, priority, status, created_by, infrastructure_id) VALUES ($1, '', 'high', 'open', $3::uuid, $2::uuid)`, "WV-T-hoch"+sfx, hallA, admin))
	srt := load(pUser, "ticket", allow)
	// Nur die eigenen Tickets vergleichen: ältere hohe Tickets ohne Abteilung aus anderen Tests stehen davor.
	own := srt.Items[:0:0]
	for _, it := range srt.Items {
		if strings.Contains(it.Title, sfx) {
			own = append(own, it)
		}
	}
	if len(own) < 3 || !strings.Contains(own[0].Title, "WV-T-hoch") || !strings.Contains(own[0].Sev, "sev-lv-high") {
		t.Fatalf("hoch nicht zuerst: %+v", own)
	}
	for i := 2; i < len(own); i++ {
		if strings.Contains(own[i].Sev, "sev-lv-high") || strings.Contains(own[i].Sev, "sev-lv-crit") {
			t.Fatalf("hoch nach normal an Stelle %d", i)
		}
	}
	// erledigte Vorgänge nie
	must(execOnly(pool, ctx, `INSERT INTO tickets (title, description, priority, status, created_by, infrastructure_id) VALUES ($1, '', 'high', 'resolved', $3::uuid, $2::uuid)`, "WV-T-erledigt"+sfx, hallA, admin))
	if has(load(pUser, "ticket", allow), "WV-T-erledigt") {
		t.Fatal("erledigter Vorgang angezeigt")
	}
	// ohne Recht der Art: leer, auch ohne Zähler
	none := load(pUser, "ticket", func(p string) bool { return p != "tickets.view" })
	if len(none.Items) != 0 || none.Counter != "" {
		t.Fatalf("ohne Recht: %+v %q", none.Items, none.Counter)
	}
	// Verwaltung ohne Abteilung sieht auch die fremden
	adm := load(admin, "ticket", allow)
	if !has(adm, "WV-T-B") || !has(adm, "WV-T-A") {
		t.Fatalf("Verwaltung sieht nicht alles: %d", len(adm.Items))
	}
	// Zähler aus
	d, err := loadListFaults(h, ctx, pUser, WidgetInstance{Config: map[string]string{"art": "ticket", "zaehler": "0"}}, allow)
	must(err)
	if d.(widgetList).Counter != "" {
		t.Fatalf("Zähler aus: %q", d.(widgetList).Counter)
	}
}
func execOnly(pool *pgxpool.Pool, ctx context.Context, q string, args ...interface{}) error {
	_, err := pool.Exec(ctx, q, args...)
	return err
}
