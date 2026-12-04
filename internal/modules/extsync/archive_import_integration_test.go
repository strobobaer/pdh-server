package extsync

import (
	"context"
	"testing"
	"time"

	"pdh/internal/core/archive"
)

// Archivfrist bei importierten Vorgängen (0.82.104): Lage vom 03.12.2026 – der
// Abgleich übernahm längst beendete Meldungen, die Zuordnung „Beendet am“ zeigte
// auf die falsche Spalte, der nächste Nachtlauf archivierte alles und „Auf alle
// bisherigen Importe anwenden“ war danach gesperrt.

// dueNow: würde der Nachtlauf den Vorgang jetzt archivieren? (zurückgerollt)
func (f *inFix) dueArchive(kind, id string, days int, now time.Time) bool {
	f.t.Helper()
	ctx := context.Background()
	tx, err := f.sf.pool.Begin(ctx)
	must(f.t, err)
	defer tx.Rollback(ctx) //nolint:errcheck
	_, err = archive.Due(ctx, tx, kind, days, now, systemUser)
	must(f.t, err)
	archived, err := archive.Archived(ctx, tx, kind, id)
	must(f.t, err)
	return archived
}

// nightArchive archiviert genau diese Vorgänge wie der Nachtlauf (still, mit Verlauf).
func (f *inFix) nightArchive(kind string, ids ...string) {
	f.t.Helper()
	ctx := context.Background()
	k := archive.Kinds[kind]
	tx, err := f.sf.pool.Begin(ctx)
	must(f.t, err)
	defer tx.Rollback(ctx) //nolint:errcheck
	_, err = tx.Exec(ctx, `SET LOCAL pdh.sync_silent = '1'`)
	must(f.t, err)
	tag, err := tx.Exec(ctx, `WITH u AS (UPDATE `+k.Table+` SET archived_at = now(), archived_by = $2::uuid
			WHERE id = ANY($1::uuid[]) AND archived_at IS NULL AND `+k.DoneCond+` RETURNING id)
		INSERT INTO record_history (ref_type, ref_id, action, field_name, old_value, new_value, message, created_by)
		SELECT $3, id, 'archive', 'archived_at', '', now()::text, $4, $2::uuid FROM u`, ids, systemUser, k.HistoryRef, archive.HistoryMessage)
	must(f.t, err)
	if int(tag.RowsAffected()) != len(ids) {
		f.t.Fatalf("nur %d von %d archiviert", tag.RowsAffected(), len(ids))
	}
	must(f.t, tx.Commit(ctx))
}

// Punkt 1: die Frist zählt ab der Übernahme ins PDH, nicht ab dem alten Enddatum.
func TestImportedOldClosingWaitsForDeadline(t *testing.T) {
	f := newClosedFix(t)
	old := time.Now().Add(-90 * 24 * time.Hour).UTC().Truncate(time.Second)
	f.cutoffAt(old.Add(-24 * time.Hour))     // nach dem Stichtag beendet: keine Historie
	f.endRow(1, "Neu beendet", "offen", old) // gleich erledigt angelegt
	f.endRow(2, "Später beendet", "offen", nil)
	f.mustRun()
	f.ff.set(2, "Ende", old) // verknüpft, dann mit altem Datum beendet
	f.mustRun()
	for nr := 1; nr <= 2; nr++ {
		id, _, _, _, _ := f.rec(k(nr))
		if c := f.ticketClose(id); c.status != "resolved" || !sameInstant(c.resolvedAt, old) {
			t.Fatalf("Zeile %d: %+v (Abschlussdatum bleibt das echte)", nr, c)
		}
		if f.dueArchive("ticket", id, 10, time.Now()) {
			t.Errorf("Zeile %d: heute übernommen und schon archiviert (Frist 10 Tage)", nr)
		}
		if f.dueArchive("ticket", id, 10, time.Now().Add(9*24*time.Hour)) {
			t.Errorf("Zeile %d: nach 9 Tagen archiviert (Frist 10 Tage)", nr)
		}
		if !f.dueArchive("ticket", id, 10, time.Now().Add(11*24*time.Hour)) {
			t.Errorf("Zeile %d: nach 11 Tagen nicht archiviert", nr)
		}
	}
}

// Punkt 3: „Beendet am“ war falsch zugeordnet, alles wurde geschlossen und archiviert;
// nach dem Berichtigen öffnet das rückwirkende Anwenden die Vorgänge wieder.
func TestRetroReopensWronglyClosedFromArchive(t *testing.T) {
	f := newClosedFix(t)
	ctx := context.Background()
	f.ff.info.Columns = append(f.ff.info.Columns, Column{Name: "Fertig", Type: "datetime2", Nullable: true})
	wrong := time.Date(2026, 9, 1, 8, 0, 0, 0, time.UTC)
	right := time.Date(2026, 9, 2, 10, 0, 0, 0, time.UTC)
	f.endRow(1, "Offen", "in Arbeit", wrong)
	f.endRow(2, "Wirklich fertig", "offen", wrong)
	f.ff.set(2, "Fertig", right)
	f.mustRun()
	id1, _, _, _, _ := f.rec(k(1))
	id2, _, _, _, _ := f.rec(k(2))
	f.nightArchive("ticket", id1, id2)

	maps := append(stdMaps(RefTicket), FieldMap{ForeignColumn: "Fertig", PDHField: "closed_at", Direction: DirIn, Position: 4})
	must(t, f.s.ReplaceMaps(ctx, f.p.ID, maps))
	f.reload()
	f.retro(true)
	if c := f.ticketClose(id1); !c.archived || c.status != "resolved" {
		t.Fatalf("Vorschau hat geändert: %+v", c)
	}
	f.retro(false)
	if c := f.ticketClose(id1); c.status != "in_progress" || c.archived || c.resolvedAt != nil {
		t.Errorf("nicht wieder geöffnet: %+v", c)
	}
	if c := f.ticketClose(id2); c.status != "resolved" || !c.archived || !sameInstant(c.resolvedAt, right) {
		t.Errorf("berichtigtes Datum nicht übernommen oder nicht mehr im Archiv: %+v", c)
	}
}

// cutoffAt setzt den Stichtag des Profils (wie beim Scharfschalten).
func (f *inFix) cutoffAt(at time.Time) {
	f.t.Helper()
	_, err := f.sf.pool.Exec(context.Background(), `UPDATE sync_profiles SET notify_from = $2 WHERE id = $1::uuid`, f.p.ID, at)
	must(f.t, err)
	f.reload()
}

// Historie bleibt Archiv: vor dem Stichtag beendet → nach dem echten Enddatum ins Archiv,
// auch wenn der (womöglich falsch übersetzte) Status „offen“ sagt; ab dem Stichtag beendet
// → Frist ab der Übernahme.
func TestImportHistoryArchivesByRealDate(t *testing.T) {
	f := newClosedFix(t)
	cutoff := time.Now().Add(-20 * 24 * time.Hour).Truncate(time.Second)
	f.cutoffAt(cutoff)
	before, after := cutoff.Add(-100*24*time.Hour).UTC(), cutoff.Add(24*time.Hour).UTC()
	f.endRow(1, "Historie", "erledigt", before)
	f.endRow(2, "Beendet am gewinnt", "offen", before)
	f.endRow(3, "Nach dem Stichtag", "erledigt", after)
	f.mustRun()
	check := func(phase string, want map[int]bool) {
		t.Helper()
		for nr, w := range want {
			id, _, _, _, _ := f.rec(k(nr))
			if got := f.dueArchive("ticket", id, 10, time.Now()); got != w {
				t.Errorf("%s: Zeile %d archiviert %v, erwartet %v", phase, nr, got, w)
			}
		}
	}
	check("verknüpft", map[int]bool{1: true, 2: true, 3: false})
	// Nur ohne „Beendet am“ entscheidet der Status.
	_, err := f.sf.pool.Exec(context.Background(), `UPDATE sync_links SET seen_values = seen_values - 'closed_at' WHERE profile_id = $1::uuid`, f.p.ID)
	must(t, err)
	check("ohne Beendet am", map[int]bool{1: true, 2: false, 3: false})
	// Profil gelöscht: beendet vor dem Tag der Übernahme.
	ids := f.refIDs()
	_, err = f.sf.pool.Exec(context.Background(), `DELETE FROM sync_links WHERE profile_id = $1::uuid`, f.p.ID)
	must(t, err)
	t.Cleanup(func() {
		_, _ = f.sf.pool.Exec(context.Background(), `DELETE FROM tickets WHERE id = ANY($1::uuid[])`, ids)
	})
	for _, id := range ids {
		if !f.dueArchive("ticket", id, 10, time.Now()) {
			t.Errorf("Profil gelöscht: %s nicht archiviert", id)
		}
	}
}

// Falsche Spalte: Import mit dem Status des Fremdsystems; danach wird „Beendet am“ einer
// Spalte zugeordnet, die auch an offenen Meldungen gefüllt ist; alles wird archiviert. Nach
// dem Entfernen der Zuordnung öffnet das Anwenden genau die im Fremdsystem offenen – auch
// aus dem Archiv –, die erledigten bleiben dort.
func TestRetroOpensExactlyForeignOpen(t *testing.T) {
	info := closedInfo()
	f := newInFix(t, fixOpt{info: info, maps: stdMaps(RefTicket)})
	cutoff := time.Now().Add(-8 * 24 * time.Hour).Truncate(time.Second)
	f.cutoffAt(cutoff)
	old := cutoff.Add(-60 * 24 * time.Hour).UTC()
	const rows, open = 12, 4 // 1 bis 4 offen, der Rest erledigt
	for nr := int64(1); nr <= rows; nr++ {
		state := "erledigt"
		if nr <= open {
			state = "offen"
		}
		f.endRow(nr, "Meldung", state, old)
	}
	f.mustRun()
	f.setMaps(closedMaps(RefTicket)) // closed_at ← Ende der Störung, rückwirkend angewendet
	if r := f.retroBoth(); r.Retro.Closed != open || r.Failed != 0 {
		t.Fatalf("nach der falschen Zuordnung: %s", sumKey(r))
	}
	ids, before := map[int]string{}, map[int]archState{}
	for nr := 1; nr <= rows; nr++ {
		ids[nr], _, _, _, _ = f.rec(k(nr))
		if c := f.ticketClose(ids[nr]); c.status != "resolved" || !sameInstant(c.resolvedAt, old) {
			t.Fatalf("Zeile %d: %+v", nr, c)
		}
		f.nightArchive("ticket", ids[nr])
		before[nr] = f.archState("ticket", ids[nr])
	}
	f.setMaps(stdMaps(RefTicket))
	all := f.refIDs()
	f.clearQueue(all)
	outbox := f.outbox()
	r := f.retroBoth()
	if s := r.Retro; s.Reopened != open || s.Unarchived != open || s.FromArchive != open || s.Kept != rows || s.BlockedTotal() != 0 || r.Failed != 0 {
		t.Fatalf("nach dem Entfernen: %s", sumKey(r))
	}
	for nr := 1; nr <= rows; nr++ {
		c := f.ticketClose(ids[nr])
		if nr <= open {
			if c.status != "open" || c.archived || c.resolvedAt != nil {
				t.Errorf("Zeile %d nicht offen: %+v", nr, c)
			}
			continue
		}
		if s := f.archState("ticket", ids[nr]); c.status != "resolved" || !sameInstant(c.resolvedAt, old) || !sameTime(s.archivedAt, before[nr].archivedAt) || !sameTime(s.seenAt, before[nr].seenAt) {
			t.Errorf("Zeile %d nicht unverändert im Archiv: %+v", nr, c)
		}
	}
	if f.queued(all) != 0 || f.outbox() != outbox {
		t.Errorf("Hinweise %d, Warteliste %d → %d", f.queued(all), outbox, f.outbox())
	}
	if r := f.mustRun(); r.Changed != 0 {
		t.Errorf("nächster Lauf ändert %d", r.Changed)
	}
}

// Die Lage auf dem betroffenen Server: Der Status ist verkehrt übersetzt, „Beendet am“
// richtig zugeordnet. Wird nur die Übersetzung berichtigt, öffnet das Anwenden nichts und
// holt nichts aus dem Archiv – „Beendet am“ gewinnt. Nur die wirklich offene Meldung bleibt
// offen.
func TestRetroStatusFixedClosedAtKeepsClosed(t *testing.T) {
	swapped := closedMaps(RefTicket)
	swapped[3].Translate = map[string]string{"offen": "resolved", "erledigt": "open"}
	f := newInFix(t, fixOpt{info: closedInfo(), maps: swapped})
	cutoff := time.Now().Add(-8 * 24 * time.Hour).Truncate(time.Second)
	f.cutoffAt(cutoff)
	old, recent := cutoff.Add(-60*24*time.Hour).UTC(), cutoff.Add(24*time.Hour).UTC()
	ends := []time.Time{old, old, old, recent, recent}
	for i, end := range ends {
		f.endRow(int64(i+1), "Beendet", []string{"erledigt", "offen"}[i%2], end)
	}
	f.endRow(6, "Wirklich offen", "erledigt", nil) // verkehrt: gilt als offen
	f.mustRun()
	ids := map[int]string{}
	before := map[int]ticketClose{}
	for nr := 1; nr <= 6; nr++ {
		ids[nr], _, _, _, _ = f.rec(k(nr))
		before[nr] = f.ticketClose(ids[nr])
		if closed := before[nr].status == "resolved"; closed != (nr <= 5) {
			t.Fatalf("Zeile %d: %+v", nr, before[nr])
		}
		if nr > 5 {
			continue
		}
		// Historie ins Archiv, ab dem Stichtag Beendetes bleibt sichtbar.
		if got := f.dueArchive("ticket", ids[nr], 10, time.Now().Add(5*24*time.Hour)); got != (nr <= 3) {
			t.Errorf("Zeile %d: Nachtlauf archiviert %v", nr, got)
		}
		f.nightArchive("ticket", ids[nr])
	}
	fixed := closedMaps(RefTicket)
	fixed[3].Translate = map[string]string{"offen": "open", "erledigt": "open"} // beide offen: der schärfste Fall
	f.setMaps(fixed)
	r := f.retroBoth()
	if s := r.Retro; s.Reopened != 0 || s.Unarchived != 0 || s.FromArchive != 0 || s.Closed != 0 || s.Kept != 6 || s.BlockedTotal() != 0 || r.Failed != 0 {
		t.Fatalf("Ergebnis: %s", sumKey(r))
	}
	for nr := 1; nr <= 6; nr++ {
		c := f.ticketClose(ids[nr])
		if c.status != before[nr].status || c.archived != (nr <= 5) || !sameTime(c.resolvedAt, before[nr].resolvedAt) {
			t.Errorf("Zeile %d: %+v → %+v", nr, before[nr], c)
		}
	}
	if r := f.mustRun(); r.Changed != 0 {
		t.Errorf("nächster Lauf ändert %d", r.Changed)
	}
}
