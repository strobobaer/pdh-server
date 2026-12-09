//go:build integration

package timecheck

import (
	"testing"
	"time"
)

// TestBusyMatchesTrigger: Busy liefert genau die Strecken, die Vorprüfung und Auslöser als belegt sehen;
// jede gemeldete Lücke lässt sich buchen, jede Belegung nicht.
func TestBusyMatchesTrigger(t *testing.T) {
	e := newEnv(t)
	u := e.user("zt-busy")
	now := time.Now().Truncate(time.Minute)
	e.must(e.add(u, e.day(1, 8, 0), tp(e.day(1, 9, 0))))
	e.legacy(func() { e.must(e.add(u, e.day(1, 10, 0), tp(e.day(1, 10, 0)))) }) // leere Zeile belegt nichts
	e.must(e.add(u, now.Add(-3*time.Hour), nil))
	_, err := e.pool.Exec(e.ctx, `INSERT INTO work_sessions (user_id, ref_type, ref_id, started_at) VALUES ($1::uuid, 'ticket', gen_random_uuid(), $2)`, u, now.Add(-time.Hour))
	e.must(err)

	from, to := e.day(1, 0, 0), now.Add(time.Hour)
	busy, err := Busy(e.ctx, e.pool, u, from, to)
	e.must(err)
	if len(busy) != 3 {
		t.Fatalf("Belegung %+v, erwartet 3 Strecken", busy)
	}
	kinds := map[string]bool{}
	for _, b := range busy {
		kinds[b.Kind] = true
		if b.Kind != "entry" && !b.Open {
			t.Fatalf("laufende Strecke nicht offen: %+v", b)
		}
	}
	for _, k := range []string{"entry", "running", "terminal"} {
		if !kinds[k] {
			t.Fatalf("Art %q fehlt: %+v", k, busy)
		}
	}

	w := e.writer()
	check := func(s, en time.Time) error {
		return w.Check(e.ctx, e.pool, Entry{UserID: u, RefType: "other", StartedAt: s, EndedAt: &en}, Opts{Mode: Strict})
	}
	for _, b := range busy {
		s := b.Start.Add(time.Minute)
		refusal(t, check(s, s.Add(5*time.Minute)))
	}
	gaps := FreeGaps(busy, from, now, 15*time.Minute)
	if len(gaps) == 0 {
		t.Fatal("keine Lücke gefunden")
	}
	for _, g := range gaps {
		if g.End.After(now.Add(-3 * time.Hour)) {
			t.Fatalf("Lücke nach Beginn der laufenden Zeit: %+v", g)
		}
		if err := check(g.Start, g.End); err != nil {
			t.Fatalf("Lücke %v–%v abgelehnt: %v", g.Start, g.End, err)
		}
	}
}
