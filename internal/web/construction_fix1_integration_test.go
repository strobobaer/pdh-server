//go:build integration

// Projektmodus B1, Korrekturrunde nach Aufgabe 10: Einschalten unter Sperre (W1), Selbstaufnahme (W2),
// Ablehnungsfälle (W3).
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration ./internal/web -run TestConstructionFix1
package web

import (
	"context"
	"testing"
	"time"

	"pdh/pkg/database"
)

// otherProject: ein zweites Projekt (wird mit dem Test entfernt).
func (e *b5Env) otherProject() string {
	id := e.id(`INSERT INTO projects (name, created_by) VALUES ($1, $2::uuid) RETURNING id::text`, "B10 Zweit "+e.sfx, e.creator)
	e.t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `UPDATE projects SET infrastructure_id = NULL WHERE id = $1::uuid`, id)
		_, _ = e.pool.Exec(bg, `DELETE FROM project_members WHERE project_id = $1::uuid`, id)
		_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_id = $1::uuid`, id)
		_, _ = e.pool.Exec(bg, `DELETE FROM projects WHERE id = $1::uuid`, id)
	})
	return id
}

func b10Cleanup(e *b5Env) {
	e.t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL, construction_by = NULL
			WHERE id = ANY($1::uuid[])`, []string{e.halle, e.linie, e.presse})
		_, _ = e.pool.Exec(bg, `UPDATE projects SET infrastructure_id = NULL WHERE id = $1::uuid`, e.project)
		_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_id = ANY($1::uuid[])`, []string{e.halle, e.linie, e.presse, e.project})
	})
}

// Halle und Linie (Kind der Halle) werden gleichzeitig eingeschaltet: genau eine Transaktion scheitert
// (Go-Weg und Auslöser nehmen dieselbe Sperre).
func TestConstructionFix1ConcurrentNesting(t *testing.T) {
	e := newB5Env(t)
	b10Cleanup(e)
	admin := e.user("f1ad", "admin", false)
	h := newB6Handler(e)

	tx1, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx1.Rollback(context.Background())
	e.must(h.setConstruction(e.ctx, tx1, nil, e.halle, e.project, admin, nil))
	p2 := e.otherProject() // anderes Projekt: die Sperre der Projektzeile hilft nicht
	tx2, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx2.Rollback(context.Background())
	res := make(chan error, 1)
	go func() { res <- h.setConstruction(e.ctx, tx2, nil, e.linie, p2, admin, nil) }()
	select {
	case err := <-res:
		t.Fatalf("zweite Transaktion wartet nicht auf die erste (Ergebnis %v)", err)
	case <-time.After(400 * time.Millisecond):
	}
	e.must(tx1.Commit(e.ctx))
	select {
	case err := <-res:
		if err == nil {
			t.Fatal("Linie unter der Halle im Bau: zweite Transaktion hat verschachtelt eingeschaltet")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("zweite Transaktion hängt")
	}
	_ = tx2.Rollback(e.ctx)
	if got := e.id(`SELECT COALESCE(construction_project_id::text, '') FROM infrastructure WHERE id = $1::uuid`, e.linie); got != "" {
		t.Errorf("Linie trägt trotzdem das Kennzeichen %q", got)
	}
}

// Nur der Auslöser (Wege ohne Go-Sperre: /api/v1, Kopieren, KI-Vorschlag): UPDATE gegen UPDATE.
func TestConstructionFix1TriggerSerializes(t *testing.T) {
	e := newB5Env(t)
	b10Cleanup(e)
	tx1, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx1.Rollback(context.Background())
	_, err = tx1.Exec(e.ctx, `UPDATE infrastructure SET construction_project_id = $2::uuid, construction_since = NOW() WHERE id = $1::uuid`, e.halle, e.project)
	e.must(err)
	p2 := e.otherProject()
	tx2, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx2.Rollback(context.Background())
	res := make(chan error, 1)
	go func() {
		_, err := tx2.Exec(e.ctx, `UPDATE infrastructure SET construction_project_id = $2::uuid, construction_since = NOW() WHERE id = $1::uuid`, e.presse, p2)
		res <- err
	}()
	select {
	case err := <-res:
		t.Fatalf("Auslöser serialisiert nicht (Ergebnis %v)", err)
	case <-time.After(400 * time.Millisecond):
	}
	e.must(tx1.Commit(e.ctx))
	select {
	case err := <-res:
		if err == nil || !database.IsRefusal(err) {
			t.Fatalf("erwartet Ablehnung des Auslösers, erhalten %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("zweite Transaktion hängt")
	}
}
