package tasks

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Eine schon gelöste Aufgabe (z. B. eben auf dem Board) wird von Resolve nicht noch
// einmal abgeschlossen: Lösung bleibt, ErrAlreadyClosed. Auch verworfene Aufgaben
// bleiben verworfen. ResolveFrom meldet „inzwischen geändert“ ohne Fehler.
func TestResolveNotTwice(t *testing.T) {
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
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	sfx := strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")
	id := func(q string, args ...any) string {
		t.Helper()
		var v string
		must(pool.QueryRow(ctx, q, args...).Scan(&v))
		return v
	}
	uid := id(`INSERT INTO users (username, email, password_hash, first_name, last_name, department, phone)
		VALUES ($1::text, $1::text || '@x', 'x', 'Zora', 'Zweimal', '', '') RETURNING id::text`, "rt"+sfx)
	t1 := id(`INSERT INTO tasks (title, description, priority, status, created_by) VALUES ('Zweimal', 'x', 'medium', 'open', $1::uuid) RETURNING id::text`, uid)
	t2 := id(`INSERT INTO tasks (title, description, priority, status, created_by) VALUES ('Verworfen', 'x', 'medium', 'open', $1::uuid) RETURNING id::text`, uid)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = pool.Exec(bg, `DELETE FROM tasks WHERE id IN ($1::uuid, $2::uuid)`, t1, t2)
		_, _ = pool.Exec(bg, `DELETE FROM users WHERE id = $1::uuid`, uid)
	})
	svc := NewService(NewRepository(pool))
	for _, tid := range []string{t1, t2} {
		_, err := svc.AddAction(ctx, tid, "gemacht", uid)
		must(err)
	}

	must(svc.Resolve(ctx, t1, "Erste Lösung", "Ursache", uid, true))
	if err := svc.Resolve(ctx, t1, "Zweite Lösung", "Andere", uid, true); !errors.Is(err, ErrAlreadyClosed) {
		t.Fatalf("zweiter Abschluss: %v, erwartet ErrAlreadyClosed", err)
	}
	if ok, err := svc.ResolveFrom(ctx, t1, "open", "Dritte", "", uid, true); ok || err != nil {
		t.Fatalf("ResolveFrom auf gelöster Aufgabe: ok=%v err=%v", ok, err)
	}
	var res string
	must(pool.QueryRow(ctx, `SELECT COALESCE(resolution,'') FROM tasks WHERE id=$1::uuid`, t1).Scan(&res))
	if res != "Erste Lösung" {
		t.Errorf("Lösung überschrieben: %q", res)
	}
	// abschließendes Update allein: auch ohne erwarteten Status nur für offene Aufgaben
	if err := svc.repo.resolveFrom(ctx, t1, "", "x", "", "", true); !errors.Is(err, ErrAlreadyClosed) {
		t.Fatalf("bedingtes Abschluss-Update: %v", err)
	}
	// direkter Weg über das Repository (0.82.102 c2.1): ebenfalls kein zweiter Abschluss
	if err := svc.repo.Resolve(ctx, t1, "Repo-Lösung", "", uid, true); !errors.Is(err, ErrAlreadyClosed) {
		t.Fatalf("Repository.Resolve auf gelöster Aufgabe: %v", err)
	}

	must(svc.Discard(ctx, t2, uid))
	if err := svc.Resolve(ctx, t2, "doch gelöst", "", uid, true); !errors.Is(err, ErrAlreadyClosed) {
		t.Fatalf("verworfene Aufgabe gelöst: %v", err)
	}
	if err := svc.repo.Resolve(ctx, t2, "doch gelöst", "", uid, true); !errors.Is(err, ErrAlreadyClosed) {
		t.Fatalf("verworfene Aufgabe über das Repository gelöst: %v", err)
	}
	var st string
	must(pool.QueryRow(ctx, `SELECT status::text FROM tasks WHERE id=$1::uuid`, t2).Scan(&st))
	if st != "closed" {
		t.Errorf("Status der verworfenen Aufgabe %q, erwartet closed", st)
	}
}
