//go:build integration

// „Zuständig“ auf der Schnellübersicht (plant_watch_responsible.go): Recht, Speichern, Erben und
// Zuweisung des nOK-Tickets. Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run PlantWatch ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/infrastructure"
	"pdh/internal/core/rbac"
	"pdh/internal/core/users"
	"pdh/internal/modules/tickets"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestPlantWatchResponsibleIntegration(t *testing.T) {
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
	exec := func(q string, args ...interface{}) {
		t.Helper()
		_, err := pool.Exec(ctx, q, args...)
		must(err)
	}
	h := &Handler{db: pool, tickets: tickets.NewService(tickets.NewRepository(pool)),
		infra: infrastructure.NewService(infrastructure.NewRepository(pool))}
	h.tmpl = loadTestTemplates(t)
	sfx := strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")
	rb := rbac.NewService(rbac.NewRepository(pool))
	role := func(key string, perms ...string) {
		exec(`INSERT INTO roles (key, label) VALUES ($1::text, $1::text)`, key)
		exec(`INSERT INTO role_permissions (role_id, permission_id)
			SELECT r.id, p.id FROM roles r, permissions p WHERE r.key = $1 AND p.key = ANY($2::text[])`, key, perms)
	}
	role("pwview"+sfx, "infrastructure.view")
	role("pwedit"+sfx, "infrastructure.view", "infrastructure.edit")
	user := func(name, roleKey, first string) string {
		return id(`INSERT INTO users (username, email, password_hash, first_name, last_name, role, department, phone)
			VALUES ($1::text, $1::text || '@x', 'x', $3::text, 'PW', $2::text, '', '') RETURNING id::text`, name+sfx, roleKey, first)
	}
	viewer := user("pwv", "pwview"+sfx, "Vera")
	editor := user("pwe", "pwedit"+sfx, "Emil")
	chef := user("pwc", "pwview"+sfx, "Carla")
	must(rb.Warm(ctx))
	h.rbac = rb

	hall := id(`INSERT INTO infrastructure (name, type, responsible_to) VALUES ('Halle '||$1::text, 'building', $2::uuid) RETURNING id::text`, sfx, chef)
	kammer := id(`INSERT INTO infrastructure (name, type, parent_id) VALUES ('Kammer '||$1::text, 'drying_chamber', $2::uuid) RETURNING id::text`, sfx, hall)
	board := id(`INSERT INTO plant_watch_boards (name, created_by) VALUES ('Z '||$1::text, $2::uuid) RETURNING id::text`, sfx, editor)
	exec(`INSERT INTO plant_watch_items (board_id, infrastructure_id) VALUES ($1::uuid, $2::uuid)`, board, kammer)
	exec(`INSERT INTO plant_watch_access (board_id, user_id) VALUES ($1::uuid, $2::uuid)`, board, viewer)
	defer func() {
		_, _ = pool.Exec(ctx, `DELETE FROM plant_watch_boards WHERE id = $1::uuid`, board)
		_, _ = pool.Exec(ctx, `DELETE FROM tickets WHERE infrastructure_id = $1::uuid`, kammer)
		_, _ = pool.Exec(ctx, `DELETE FROM infrastructure WHERE id = ANY($1::text[]::uuid[])`, []string{kammer, hall})
		_, _ = pool.Exec(ctx, `UPDATE users SET active = FALSE WHERE id = ANY($1::text[]::uuid[])`, []string{viewer, editor, chef})
	}()

	call := func(uid, roleKey, to, from string) (int, string) {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/plant-watch/"+board+"/responsible",
			strings.NewReader(url.Values{"infra": {kammer}, "responsible_to": {to}, "from": {from}}.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		u := &users.User{ID: uid}
		u.Role = users.Role(roleKey + sfx)
		rc := chi.NewRouteContext()
		rc.URLParams.Add("id", board)
		r = r.WithContext(context.WithValue(context.WithValue(r.Context(), chi.RouteCtxKey, rc), "user", u))
		w := httptest.NewRecorder()
		h.PlantWatchResponsibleWeb(w, r)
		return w.Code, w.Body.String()
	}
	own := func() string {
		return id(`SELECT COALESCE(responsible_to::text, '') FROM infrastructure WHERE id = $1::uuid`, kammer)
	}
	// nok legt wie die Schnellübersicht ein Ticket an und liefert Kennung und Zugewiesenen.
	nok := func(title string) (string, string) {
		t.Helper()
		tx, err := pool.Begin(ctx)
		must(err)
		defer tx.Rollback(ctx)
		tk, err := h.nokCreateTx(ctx, tx, kammer, "", 0, title, "x", viewer)
		must(err)
		must(tx.Commit(ctx))
		return tk.ID, id(`SELECT COALESCE(assigned_to::text, '') FROM tickets WHERE id = $1::uuid`, tk.ID)
	}

	// geerbt von der Halle
	if x := h.watchRespFor(ctx, []string{kammer})[kammer]; x.Own != "" || x.Name != "Carla PW" || x.From == "" {
		t.Errorf("geerbte Person: %+v", x)
	}
	first, assigned := nok("Kammer: nOK – eins")
	if assigned != chef {
		t.Errorf("nOK-Ticket geht nicht an die geerbte Person: %q", assigned)
	}
	if got := h.changeRecipients(ctx, "ticket", first); !slices.Contains(got, chef) {
		t.Errorf("Zugewiesene fehlt bei den Empfaengern: %v", got)
	}

	if c, _ := call(viewer, "pwview", editor, ""); c != http.StatusForbidden || own() != "" {
		t.Errorf("ohne infrastructure.edit: %d, gespeichert %q", c, own())
	}
	c, body := call(editor, "pwedit", editor, "")
	if c != http.StatusOK || own() != editor {
		t.Fatalf("speichern: %d, gespeichert %q: %s", c, own(), body)
	}
	for _, want := range []string{"Zuständig", "<b>Emil PW</b>", `data-pw-resp="` + kammer + `"`, `data-pw-own="` + editor + `"`} {
		if !strings.Contains(body, want) {
			t.Errorf("Karte ohne %q", want)
		}
	}
	if n := id(`SELECT COUNT(*)::text FROM record_history WHERE ref_type = 'infrastructure' AND ref_id = $1::uuid AND field_name = 'Verantwortlich'`, kammer); n != "1" {
		t.Errorf("Historie: %s Eintraege", n)
	}
	// veralteter Stand
	if c, _ := call(editor, "pwedit", chef, ""); c != http.StatusConflict || own() != editor {
		t.Errorf("veralteter Stand: %d, gespeichert %q", c, own())
	}
	if _, assigned := nok("Kammer: nOK – zwei"); assigned != editor {
		t.Errorf("eigene Angabe geht vor: %q", assigned)
	}
	// bestehende Tickets bleiben
	if got := id(`SELECT COALESCE(assigned_to::text, '') FROM tickets WHERE id = $1::uuid`, first); got != chef {
		t.Errorf("bestehendes Ticket geaendert: %q", got)
	}
	// gesperrte Person: unzugewiesen, Auswahl lehnt sie ab
	exec(`UPDATE users SET active = FALSE WHERE id = $1::uuid`, editor)
	if _, assigned := nok("Kammer: nOK – drei"); assigned != "" {
		t.Errorf("gesperrte Person zugewiesen: %q", assigned)
	}
	exec(`UPDATE users SET active = TRUE WHERE id = $1::uuid`, editor)
	exec(`UPDATE users SET active = FALSE WHERE id = $1::uuid`, viewer)
	if c, _ := call(editor, "pwedit", viewer, editor); c != http.StatusBadRequest || own() != editor {
		t.Errorf("gesperrte Person gewaehlt: %d", c)
	}
	exec(`UPDATE users SET active = TRUE WHERE id = $1::uuid`, viewer)
	// wieder erben
	if c, _ := call(editor, "pwedit", "", editor); c != http.StatusOK || own() != "" {
		t.Errorf("erben: %d, gespeichert %q", c, own())
	}
}
