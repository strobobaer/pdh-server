package extsync

import (
	"context"
	"testing"
	"time"
)

// manualTicket legt ein normal angelegtes Ticket an (origin leer).
func (f *inFix) manualTicket(title string) string {
	f.t.Helper()
	var id string
	must(f.t, f.sf.pool.QueryRow(context.Background(), `INSERT INTO tickets (title, description, priority, status, created_by)
		VALUES ($1, 'von Hand', 'medium', 'open', $2::uuid) RETURNING id::text`, title, systemUser).Scan(&id))
	f.t.Cleanup(func() { _, _ = f.sf.pool.Exec(context.Background(), `DELETE FROM tickets WHERE id = $1::uuid`, id) })
	return id
}

func TestPurgeSelectNeverManualOrForeignProfile(t *testing.T) {
	f := newInFix(t, fixOpt{target: RefTicket})
	g := newInFix(t, fixOpt{target: RefTicket}) // zweites Profil
	f.row(1, "Lager heiß", "hoch", "offen")
	f.run(RunOptions{})
	g.row(1, "Lager heiß", "hoch", "offen")
	g.run(RunOptions{})
	manual := f.manualTicket(f.title("Lager heiß"))
	must(t, g.sf.s.DeleteProfile(context.Background(), g.p.ID)) // auch gelöschte fremde Profile zählen nicht
	items, err := SelectImports(context.Background(), f.sf.pool, PurgeFilter{ProfileID: f.p.ID})
	must(t, err)
	if len(items) != 1 || items[0].ForeignKey != k(1) {
		t.Fatalf("Auswahl: %+v", items)
	}
	if items[0].ID == manual {
		t.Fatal("normal angelegter Vorgang ausgewählt")
	}
	if items[0].State != PurgeStateOpen || items[0].OtherProfile {
		t.Fatalf("Zustand: %+v", items[0])
	}
}

func TestPurgeSelectFilters(t *testing.T) {
	f := newInFix(t, fixOpt{target: RefTicket})
	f.row(1, "Offen", "hoch", "offen")
	f.row(2, "Erledigt", "hoch", "erledigt")
	f.row(3, "Offen zwei", "hoch", "in Arbeit")
	f.run(RunOptions{})
	ctx := context.Background()
	all, err := SelectImports(ctx, f.sf.pool, PurgeFilter{ProfileID: f.p.ID})
	must(t, err)
	if len(all) != 3 {
		t.Fatalf("alle: %d", len(all))
	}
	done, err := SelectImports(ctx, f.sf.pool, PurgeFilter{ProfileID: f.p.ID, States: []string{PurgeStateDone}})
	must(t, err)
	if len(done) != 1 || done[0].ForeignKey != k(2) {
		t.Fatalf("erledigt: %+v", done)
	}
	// Art
	none, err := SelectImports(ctx, f.sf.pool, PurgeFilter{ProfileID: f.p.ID, Kinds: []string{RefFault}})
	must(t, err)
	if len(none) != 0 {
		t.Fatalf("Störungen: %+v", none)
	}
	// Zeitraum der Übernahme
	later, err := SelectImports(ctx, f.sf.pool, PurgeFilter{ProfileID: f.p.ID, From: time.Now().Add(time.Hour)})
	must(t, err)
	if len(later) != 0 {
		t.Fatalf("ab morgen: %+v", later)
	}
	upTo, err := SelectImports(ctx, f.sf.pool, PurgeFilter{ProfileID: f.p.ID, To: time.Now().Add(time.Hour)})
	must(t, err)
	if len(upTo) != 3 {
		t.Fatalf("bis morgen: %+v", upTo)
	}
	// nicht mehr geliefert
	miss, err := SelectImports(ctx, f.sf.pool, PurgeFilter{ProfileID: f.p.ID, Missing: map[string]bool{k(3): true}})
	must(t, err)
	if len(miss) != 1 || miss[0].ForeignKey != k(3) {
		t.Fatalf("nicht geliefert: %+v", miss)
	}
}

func TestPurgeSelectDeletedProfile(t *testing.T) {
	f := newInFix(t, fixOpt{target: RefFault})
	f.row(1, "A", "hoch", "offen")
	f.row(2, "B", "hoch", "offen")
	f.run(RunOptions{})
	ctx := context.Background()
	before, err := SelectImports(ctx, f.sf.pool, PurgeFilter{ProfileID: f.p.ID})
	must(t, err)
	must(t, f.sf.s.DeleteProfile(ctx, f.p.ID))
	after, err := SelectImports(ctx, f.sf.pool, PurgeFilter{ProfileID: f.p.ID})
	must(t, err)
	if len(before) != 2 || len(after) != 2 {
		t.Fatalf("vorher %d, nachher %d", len(before), len(after))
	}
	for i := range after {
		if after[i].ID != before[i].ID || after[i].ForeignKey != before[i].ForeignKey || after[i].OtherProfile {
			t.Fatalf("Unterschied: %+v / %+v", before[i], after[i])
		}
	}
	// Die Übersicht kennt das gelöschte Profil.
	counts, err := ImportCounts(ctx, f.sf.pool)
	must(t, err)
	found := false
	for _, c := range counts {
		if c.ProfileID == f.p.ID && c.Kind == RefFault && c.Open == 2 && c.ProfileGone {
			found = true
		}
	}
	if !found {
		t.Fatalf("Zählung ohne das gelöschte Profil: %+v", counts)
	}
}
