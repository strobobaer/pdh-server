//go:build integration

// Anlage eines Projekts nur speichern, wenn sie noch die geprüfte ist: ändert
// jemand sie zwischen Rechteprüfung und Speichern, wird nichts gespeichert.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestProjectInfraStale ./internal/modules/projects/
package projects

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestProjectInfraStale(t *testing.T) {
	dsn := os.Getenv("PDH_TEST_DSN")
	if dsn == "" {
		t.Skip("PDH_TEST_DSN nicht gesetzt")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	sfx := strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var uid, infraA, infraB, infraC, pid string
	must(pool.QueryRow(ctx, `INSERT INTO users (username, email, password_hash, first_name, last_name, role, department, phone)
		VALUES ('pst'||$1::text, 'pst'||$1::text||'@x', 'x', 'T', 'U', 'viewer', '', '') RETURNING id::text`, sfx).Scan(&uid))
	for _, p := range []struct {
		name string
		dst  *string
	}{{"PSTA ", &infraA}, {"PSTB ", &infraB}, {"PSTC ", &infraC}} {
		must(pool.QueryRow(ctx, `INSERT INTO infrastructure (name, type) VALUES ($1||$2::text, 'plant') RETURNING id::text`, p.name, sfx).Scan(p.dst))
	}
	must(pool.QueryRow(ctx, `INSERT INTO projects (id, name, infrastructure_id, created_by)
		VALUES (pdh_uuid_v7(), 'PST '||$1::text, $2::uuid, $3::uuid) RETURNING id::text`, sfx, infraA, uid).Scan(&pid))
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = pool.Exec(bg, `DELETE FROM projects WHERE id = $1::uuid`, pid)
		_, _ = pool.Exec(bg, `DELETE FROM infrastructure WHERE id = ANY($1::uuid[])`, []string{infraA, infraB, infraC})
		_, _ = pool.Exec(bg, `DELETE FROM users WHERE id = $1::uuid`, uid)
	})
	read := func() string {
		var got string
		must(pool.QueryRow(ctx, `SELECT COALESCE(infrastructure_id::text,'') FROM projects WHERE id = $1::uuid`, pid).Scan(&got))
		return got
	}
	setTo := func(infra *string) {
		_, err := pool.Exec(ctx, `UPDATE projects SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, pid, infra)
		must(err)
	}
	svc := NewService(NewRepository(pool))

	// Repository: richtiger alter Stand → gespeichert
	if found, err := svc.SetInfrastructure(ctx, pid, &infraA, &infraB); err != nil || !found {
		t.Fatalf("passender Stand: found=%v err=%v", found, err)
	}
	if got := read(); got != infraB {
		t.Fatalf("Anlage %q, erwartet %q", got, infraB)
	}
	// veralteter Stand → ErrInfraChanged, nichts gespeichert
	if found, err := svc.SetInfrastructure(ctx, pid, &infraA, &infraC); !errors.Is(err, ErrInfraChanged) || !found {
		t.Errorf("veralteter Stand: found=%v err=%v", found, err)
	}
	if got := read(); got != infraB {
		t.Errorf("veralteter Stand überschrieben: %q", got)
	}
	// alter Stand „keine Anlage“ (nil) zählt mit
	setTo(nil)
	if _, err := svc.SetInfrastructure(ctx, pid, &infraA, &infraC); !errors.Is(err, ErrInfraChanged) {
		t.Errorf("nil statt geprüfter Anlage: err=%v", err)
	}
	if found, err := svc.SetInfrastructure(ctx, pid, nil, &infraC); err != nil || !found {
		t.Errorf("von keiner Anlage: found=%v err=%v", found, err)
	}
	// Projekt fehlt → nicht gefunden, kein ErrInfraChanged
	if found, err := svc.SetInfrastructure(ctx, "00000000-0000-7000-8000-000000000000", nil, &infraC); err != nil || found {
		t.Errorf("fehlendes Projekt: found=%v err=%v", found, err)
	}

	// Schnittstelle: Anlage ändert sich während der Rechteprüfung → 409
	setTo(&infraA)
	h := NewHandler(svc)
	h.AssetAllowed = func(*http.Request, string) bool { setTo(&infraB); return true }
	r := chi.NewRouter()
	r.Post("/{id}/edit", h.Update)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/"+pid+"/edit",
		strings.NewReader(`{"name":"PST neu `+sfx+`","status":"active","infrastructure_id":"`+infraC+`"}`)))
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "Inzwischen geändert") {
		t.Errorf("Schnittstelle geänderte Anlage: %d %s", rec.Code, rec.Body.String())
	}
	var name string
	must(pool.QueryRow(ctx, `SELECT name FROM projects WHERE id = $1::uuid`, pid).Scan(&name))
	if got := read(); got != infraB || name == "PST neu "+sfx {
		t.Errorf("Schnittstelle trotz Änderung gespeichert: Anlage %q Name %q", got, name)
	}
	// ohne Wettlauf: gespeichert
	h.AssetAllowed = func(*http.Request, string) bool { return true }
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/"+pid+"/edit",
		strings.NewReader(`{"name":"PST neu `+sfx+`","status":"active","infrastructure_id":"`+infraC+`"}`)))
	if rec.Code != http.StatusOK || read() != infraC {
		t.Errorf("Schnittstelle ohne Wettlauf: %d %s, Anlage %q", rec.Code, rec.Body.String(), read())
	}
}
