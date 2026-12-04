package extsync

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// Die Art der Verknüpfung passt zum Datensatz (0.82.104).

// Eine vorgemerkte Zeile (Anlegen gescheitert) bekommt nach einer Regeländerung eine andere
// Art: Datensatz und Art der Verknüpfung passen zusammen.
func TestReservedLinkFollowsNewKind(t *testing.T) {
	f := newKindFix(t, "")
	ctx := context.Background()
	b := time.Date(2026, 11, 20, 6, 0, 0, 0, time.UTC)
	f.in.testFail = func(step, fk string) error {
		if step == "commit" {
			return fmt.Errorf("nicht jetzt")
		}
		return nil
	}
	// Als Rüstzeit vorgemerkt, es fehlt der Rüstgrund.
	f.put(1, "R", int64(7), nil, b)
	f.put(2, "R", int64(7), nil, b.Add(time.Hour))
	f.in.testFail = nil
	if r := f.run(RunOptions{}); r.Failed != 2 {
		t.Fatalf("erster Lauf: %+v", r)
	}
	if l := f.link(k(1)); l.RefID != nil || l.RefType != RefSetup {
		t.Fatalf("Vormerkung: %+v", l)
	}
	f.ff.set(1, "Art", "D")
	f.ff.set(2, "Art", "T")
	f.mustRun()
	for nr, want := range map[int]string{1: RefDowntime, 2: RefTicket} {
		l := f.link(k(nr))
		if l.RefID == nil || l.RefType != want {
			t.Fatalf("Zeile %d: Verknüpfung %+v, erwartet Art %s", nr, l, want)
		}
		table := map[string]string{RefDowntime: "downtimes", RefTicket: "tickets"}[want]
		if n := f.count(`SELECT count(*) FROM `+table+` WHERE id = $1::uuid`, *l.RefID); n != 1 {
			t.Errorf("Zeile %d: Datensatz fehlt in %s", nr, table)
		}
	}
	f.ff.set(1, "Melder", "Maier")
	if r := f.mustRun(); r.Changed != 1 {
		t.Fatalf("Lauf danach: %+v %+v", r, r.Errors)
	}
	var who string
	must(t, f.sf.pool.QueryRow(ctx, `SELECT actor_name FROM downtimes WHERE id = $1::uuid`, *f.link(k(1)).RefID).Scan(&who))
	if who != "Maier" {
		t.Errorf("Änderung nicht übernommen: %q", who)
	}
}

// Angelegt, aber nicht angebunden (Abbruch dazwischen), und die Regeln ergeben inzwischen
// eine andere Art: der vorhandene Datensatz wird mit seiner Art angebunden, nichts doppelt.
func TestOrphanBoundWithItsKind(t *testing.T) {
	f := newKindFix(t, "")
	b := time.Date(2026, 11, 20, 6, 0, 0, 0, time.UTC)
	f.put(1, "D", int64(7), nil, b)
	f.in.testFail = func(step, fk string) error {
		if step == "commit" {
			return fmt.Errorf("Verbindung weg")
		}
		return nil
	}
	if r := f.run(RunOptions{}); r.Failed != 1 {
		t.Fatalf("erster Lauf: %+v", r)
	}
	f.in.testFail = nil
	if l := f.link(k(1)); l.RefID != nil {
		t.Fatalf("schon angebunden: %+v", l)
	}
	f.ff.set(1, "Art", "T")
	f.run(RunOptions{})
	f.mustRun()
	l := f.link(k(1))
	if l.RefID == nil || l.RefType != RefDowntime || l.LastError != "" {
		t.Fatalf("Verknüpfung: %+v", l)
	}
	if n := f.count(`SELECT count(*) FROM downtimes WHERE infrastructure_id = $1::uuid`, f.infra); n != 1 {
		t.Errorf("%d Stillstände", n)
	}
	if n := f.count(`SELECT count(*) FROM tickets WHERE title = $1`, "Zeile "+f.tag); n != 0 {
		t.Errorf("%d Tickets doppelt angelegt", n)
	}
}

// Nach dem Richtigstellen durch Migration 251 (Art stimmt, „Übernahme unterbrochen“) gleicht
// der nächste Lauf die Zeile wieder ab, auch wenn sie sich im Fremdsystem nicht ändert.
func TestHealedLinkSyncsAgain(t *testing.T) {
	f := newKindFix(t, "")
	ctx := context.Background()
	pool := f.sf.pool
	f.put(1, "D", int64(7), nil, time.Date(2026, 11, 20, 6, 0, 0, 0, time.UTC))
	f.mustRun()
	id := *f.link(k(1)).RefID
	_, err := pool.Exec(ctx, `UPDATE sync_links SET ref_type = 'fault', last_error = $2 WHERE profile_id = $1::uuid`, f.p.ID, LinkErrRecordGone)
	must(t, err)
	f.quiet(1, "Melder", "Maier") // ohne neue Änderungsmarke
	if r := f.run(RunOptions{}); r.Changed != 0 {
		t.Fatalf("falsche Art, Endzustand: %+v", r)
	}
	_, err = pool.Exec(ctx, `UPDATE sync_links SET ref_type = 'downtime', seen_mark = '', last_error = $2 WHERE profile_id = $1::uuid`, f.p.ID, LinkErrInterrupted)
	must(t, err)
	if r := f.mustRun(); r.Changed != 1 {
		t.Fatalf("nach dem Richtigstellen: %+v", r)
	}
	var who string
	must(t, pool.QueryRow(ctx, `SELECT actor_name FROM downtimes WHERE id = $1::uuid`, id).Scan(&who))
	if l := f.link(k(1)); who != "Maier" || l.LastError != "" || l.RefType != RefDowntime {
		t.Errorf("Kürzel %q, Verknüpfung %+v", who, l)
	}
}
