//go:build integration

// Schnittstelle „Projekt bearbeiten“ gegen eine echte PostgreSQL: ein fehlendes
// Feld „infrastructure_id“ lässt die Anlage stehen, null entfernt sie.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestProjectAPIUpdate ./internal/modules/projects/
package projects

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestProjectAPIUpdateKeepsInfraWhenAbsent(t *testing.T) {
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
	var uid, infra, pid string
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(pool.QueryRow(ctx, `INSERT INTO users (username, email, password_hash, first_name, last_name, role, department, phone)
		VALUES ('pau'||$1::text, 'pau'||$1::text||'@x', 'x', 'T', 'U', 'viewer', '', '') RETURNING id::text`, sfx).Scan(&uid))
	must(pool.QueryRow(ctx, `INSERT INTO infrastructure (name, type) VALUES ('PAU '||$1::text, 'plant') RETURNING id::text`, sfx).Scan(&infra))
	must(pool.QueryRow(ctx, `INSERT INTO projects (id, name, infrastructure_id, created_by)
		VALUES (pdh_uuid_v7(), 'PAU '||$1::text, $2::uuid, $3::uuid) RETURNING id::text`, sfx, infra, uid).Scan(&pid))
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = pool.Exec(bg, `DELETE FROM projects WHERE id = $1::uuid`, pid)
		_, _ = pool.Exec(bg, `DELETE FROM infrastructure WHERE id = $1::uuid`, infra)
		_, _ = pool.Exec(bg, `DELETE FROM users WHERE id = $1::uuid`, uid)
	})

	clearAsked := 0
	h := NewHandler(NewService(NewRepository(pool)))
	h.AssetAllowed = func(*http.Request, string) bool { return false }
	h.ClearAllowed = func(*http.Request, string) bool { clearAsked++; return false }
	r := chi.NewRouter()
	r.Post("/{id}/edit", h.Update)
	do := func(body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/"+pid+"/edit", strings.NewReader(body)))
		return rec
	}
	read := func() (name, infraID string) {
		must(pool.QueryRow(ctx, `SELECT name, COALESCE(infrastructure_id::text,'') FROM projects WHERE id = $1::uuid`, pid).Scan(&name, &infraID))
		return
	}

	// ohne Feld: gespeichert, Anlage bleibt, keine Prüfung des Entfernens
	if rec := do(`{"name":"Neu `+sfx+`","status":"active"}`); rec.Code != http.StatusOK {
		t.Fatalf("ohne Feld: %d %s", rec.Code, rec.Body.String())
	}
	if name, got := read(); got != infra || name != "Neu "+sfx {
		t.Errorf("ohne Feld: Name %q Anlage %q, erwartet Anlage %q", name, got, infra)
	}
	if clearAsked != 0 {
		t.Errorf("Entfernen geprüft, obwohl das Feld fehlte")
	}
	// dieselbe Anlage angegeben: erlaubt (bisherige bleibt erlaubt)
	if rec := do(`{"name":"Neu `+sfx+`","status":"active","infrastructure_id":"`+infra+`"}`); rec.Code != http.StatusOK {
		t.Fatalf("gleiche Anlage: %d %s", rec.Code, rec.Body.String())
	}
	// ausdrücklich null ohne Recht zum Entfernen: 403, Anlage bleibt
	if rec := do(`{"name":"Neu `+sfx+`","status":"active","infrastructure_id":null}`); rec.Code != http.StatusForbidden {
		t.Errorf("null ohne Recht: %d %s", rec.Code, rec.Body.String())
	}
	if _, got := read(); got != infra {
		t.Errorf("nach Ablehnung Anlage %q", got)
	}
	// mit Recht zum Entfernen: "" entfernt die Anlage
	h.ClearAllowed = func(*http.Request, string) bool { return true }
	if rec := do(`{"name":"Neu `+sfx+`","status":"active","infrastructure_id":""}`); rec.Code != http.StatusOK {
		t.Fatalf("leer mit Recht: %d %s", rec.Code, rec.Body.String())
	}
	if _, got := read(); got != "" {
		t.Errorf("Anlage nicht entfernt: %q", got)
	}
}
