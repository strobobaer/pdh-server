package extsync

import (
	"context"
	"testing"
	"time"
)

// 0.82.102 Schreibschutz: Änderungen aus dem Fremdsystem an archivierten Vorgängen werden
// nicht übernommen – statt dessen ein Vermerk im Verlauf (einmal, nicht je Lauf).
func TestGuardExtsyncApply(t *testing.T) {
	f := newKindFix(t, "")
	ctx := context.Background()
	pool := f.sf.pool
	begin := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
	f.put(1, "T", int64(7), nil, begin)                 // Ticket
	f.put(2, "R", int64(7), int64(3), begin)            // Rüstzeit
	f.put(3, "D", int64(7), nil, begin.Add(-time.Hour)) // Stillstand
	if r := f.run(RunOptions{}); r.New != 3 || r.Failed != 0 {
		t.Fatalf("Lauf: %+v %+v", r, r.Errors)
	}
	cases := []struct {
		nr                  int
		table, col, histRef string
	}{
		{1, "tickets", "reporter_name", "ticket"},
		{2, "setup_times", "operator_name", "setup"},
		{3, "downtimes", "actor_name", "downtime"},
	}
	ids := map[int]string{}
	for _, c := range cases {
		l := f.link(k(c.nr))
		if l.RefID == nil {
			t.Fatalf("Zeile %d ohne Datensatz: %+v", c.nr, l)
		}
		ids[c.nr] = *l.RefID
		set := `archived_at = now()`
		if c.table == "tickets" { // offen lässt sich nicht archivieren (Auslöser 108)
			set = `status = 'resolved', resolution = 'erledigt', resolved_at = now(), archived_at = now()`
		}
		if _, err := pool.Exec(ctx, `UPDATE `+c.table+` SET `+set+` WHERE id = $1::uuid`, ids[c.nr]); err != nil {
			t.Fatal(err)
		}
		f.ff.set(c.nr, "Melder", "Maier")
		f.ff.set(c.nr, "Titel", "Geändert "+f.tag)
	}
	for run := 0; run < 2; run++ {
		if r := f.run(RunOptions{}); r.Failed != 0 {
			t.Fatalf("Lauf %d: %+v", run, r.Errors)
		}
	}
	for _, c := range cases {
		var who string
		must(t, pool.QueryRow(ctx, `SELECT COALESCE(`+c.col+`, '') FROM `+c.table+` WHERE id = $1::uuid`, ids[c.nr]).Scan(&who))
		if who != "Huber" {
			t.Errorf("%s: archivierter Eintrag geändert (%s = %q)", c.table, c.col, who)
		}
		if n := f.count(`SELECT count(*) FROM record_history WHERE ref_type = $1 AND ref_id = $2::uuid AND message = $3`,
			c.histRef, ids[c.nr], NoteArchivedSkipped); n != 1 {
			t.Errorf("%s: Vermerk %d-mal, erwartet einmal", c.table, n)
		}
	}
	// Ticket: auch der Titel blieb
	var title string
	must(t, pool.QueryRow(ctx, `SELECT title FROM tickets WHERE id = $1::uuid`, ids[1]).Scan(&title))
	if title == "Geändert "+f.tag {
		t.Errorf("Titel des archivierten Tickets übernommen")
	}
}
