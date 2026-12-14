package extsync

import (
	"context"
	"pdh/pkg/testdb"
	"strings"
	"testing"
	"time"

	"pdh/internal/modules/inventory"
)

// „Beendet am“ aus dem Fremdsystem (0.82.101, Entwurf Abschnitt 2 und 6.1–6.2,
// Festlegung 9): gesetzt schließt den Vorgang mit dem Datum aus dem
// Fremdsystem ab (ohne Material- und Zeitbuchung, ohne Pflichtprüfung,
// Reservierungen gehen zurück), geändert ändert nur die Zeit, geleert öffnet
// wieder – außer ein zugeordneter Status sagt gleichzeitig „erledigt“.

func closedInfo() *TableInfo {
	info := fakeMeldungenInfo(true)
	info.Columns = append(info.Columns, Column{Name: "Ende", Type: "datetime2", Nullable: true})
	return info
}

func closedMaps(target string) []FieldMap {
	return append(stdMaps(target), FieldMap{ForeignColumn: "Ende", PDHField: "closed_at", Direction: DirIn, Position: 4})
}

func newClosedFix(t *testing.T) *inFix {
	t.Helper()
	return newInFix(t, fixOpt{info: closedInfo(), maps: closedMaps(RefTicket)})
}

func newClosedFixFor(t *testing.T, target string) *inFix {
	t.Helper()
	return newInFix(t, fixOpt{target: target, info: closedInfo(), maps: closedMaps(target)})
}

// endRow legt eine Zeile mit Zustand und Ende an (ende nil = leer).
func (f *inFix) endRow(nr int64, titel, zustand string, ende any) {
	f.ff.put(map[string]any{"Nr": nr, "Titel": f.title(titel), "Beschreibung": "Text " + titel, "Prio": "hoch",
		"Zustand": zustand, "Ende": ende})
}

type ticketClose struct {
	status, resolution string
	resolvedAt         *time.Time
	archived           bool
}

func (f *inFix) ticketClose(id string) ticketClose {
	f.t.Helper()
	var c ticketClose
	tbl := map[string]string{RefTicket: "tickets", RefFault: "faults"}[f.target]
	must(f.t, f.sf.pool.QueryRow(context.Background(), `SELECT status::text, COALESCE(resolution, ''), resolved_at,
			archived_at IS NOT NULL FROM `+tbl+` WHERE id = $1::uuid`, id).Scan(&c.status, &c.resolution, &c.resolvedAt, &c.archived))
	return c
}

func (f *inFix) mustRun() *Run {
	f.t.Helper()
	r := f.run(RunOptions{})
	if r.Failed != 0 {
		f.t.Fatalf("Lauf mit Fehlern: %+v", r.Errors)
	}
	return r
}

func sameInstant(a *time.Time, b time.Time) bool { return a != nil && a.Equal(b) }

func TestClosedAtResolvesWithForeignDate(t *testing.T) {
	f := newClosedFix(t)
	ctx := context.Background()
	pool := f.sf.pool
	f.endRow(1, "Lager", "offen", nil)
	f.mustRun()
	id, _, _, _, status := f.rec(k(1))
	if status != "open" {
		t.Fatalf("Status nach dem Anlegen %q", status)
	}
	// Reservierung: 2 von 10 Stück am Lagerort.
	var node, part string
	must(t, pool.QueryRow(ctx, `INSERT INTO storage_nodes (name, type, created_by) VALUES ($1, 'regal', $2::uuid) RETURNING id::text`,
		"Regal "+f.tag, systemUser).Scan(&node))
	must(t, pool.QueryRow(ctx, `INSERT INTO spare_parts (part_number, name, unit, created_by) VALUES ($1, 'Lager 6204', 'Stk', $2::uuid) RETURNING id::text`,
		"CA-"+f.tag, systemUser).Scan(&part))
	t.Cleanup(func() {
		c := context.Background()
		_, _ = pool.Exec(c, `DELETE FROM ticket_pending_parts WHERE part_id = $1::uuid`, part)
		_ = testdb.PurgeStock(c, pool, testdb.Scope{Parts: []string{part}})
		_, _ = pool.Exec(c, `DELETE FROM spare_part_stock WHERE part_id = $1::uuid`, part)
		_, _ = pool.Exec(c, `DELETE FROM spare_parts WHERE id = $1::uuid`, part)
		_, _ = pool.Exec(c, `DELETE FROM storage_nodes WHERE id = $1::uuid`, node)
	})
	inv := inventory.NewService(inventory.NewRepository(pool))
	_, err := inv.Book(ctx, &inventory.BookMovementInput{PartID: part, Type: inventory.MovementIn, Qty: 10, StorageNodeID: node}, systemUser)
	must(t, err)
	_, err = inv.Reserve(ctx, "ticket", id, part, node, 2, systemUser)
	must(t, err)
	stock := func() float64 {
		var v float64
		must(t, pool.QueryRow(ctx, `SELECT qty::float8 FROM spare_part_stock WHERE part_id = $1::uuid AND storage_node_id = $2::uuid`,
			part, node).Scan(&v))
		return v
	}
	if s := stock(); s != 8 {
		t.Fatalf("Bestand nach Reservierung %v (8)", s)
	}

	end := time.Date(2026, 11, 20, 14, 0, 0, 0, time.UTC)
	f.ff.set(1, "Ende", end)
	f.mustRun()
	c := f.ticketClose(id)
	if c.status != "resolved" || !sameInstant(c.resolvedAt, end) || c.resolution != resolvedText || c.archived {
		t.Fatalf("nach Beendet am: %+v (resolved, %v, %q, nicht archiviert)", c, end, resolvedText)
	}
	if n := f.count(`SELECT count(*) FROM ticket_pending_parts WHERE ticket_id = $1::uuid`, id); n != 0 {
		t.Fatalf("Reservierung noch da: %d", n)
	}
	if n := f.count(`SELECT count(*) FROM stock_movements WHERE ticket_id = $1::uuid AND type::text NOT IN ('reserve', 'unreserve')`, id); n != 0 {
		t.Fatalf("%d Lagerbewegungen außer Reservierung/Freigabe", n)
	}
	if n := f.count(`SELECT count(*) FROM stock_movements WHERE ticket_id = $1::uuid AND type::text = 'unreserve'`, id); n != 1 {
		t.Fatalf("Freigaben der Reservierung: %d (1)", n)
	}
	if s := stock(); s != 10 {
		t.Fatalf("Bestand nach Abschluss %v (10)", s)
	}
	if n := f.count(`SELECT count(*) FROM time_entries WHERE ref_id = $1::uuid`, id); n != 0 {
		t.Fatalf("%d Zeitbuchungen", n)
	}
	// Ein weiterer Lauf ohne Änderung ändert nichts.
	if r := f.mustRun(); r.Changed != 0 {
		t.Fatalf("zweiter Lauf ändert %d", r.Changed)
	}
}

func TestClosedAtNoRootCauseCheck(t *testing.T) {
	f := newClosedFix(t)
	f.endRow(1, "Alarm", "offen", nil)
	f.mustRun()
	id, _, _, _, _ := f.rec(k(1))
	f.pdhUpdate(id, "requires_root_cause = true")
	end := time.Date(2026, 11, 21, 8, 15, 0, 0, time.UTC)
	f.ff.set(1, "Ende", end)
	f.mustRun()
	if c := f.ticketClose(id); c.status != "resolved" || !sameInstant(c.resolvedAt, end) {
		t.Fatalf("mit Ursachen-Pflicht nicht erledigt: %+v", c)
	}
}

func TestClosedAtChangedUpdatesTime(t *testing.T) {
	f := newClosedFix(t)
	first := time.Date(2026, 11, 20, 14, 0, 0, 0, time.UTC)
	f.endRow(1, "Zeit", "offen", nil)
	f.mustRun()
	id, _, _, _, _ := f.rec(k(1))
	f.ff.set(1, "Ende", first)
	f.mustRun()
	second := time.Date(2026, 11, 22, 9, 30, 0, 0, time.UTC)
	f.ff.set(1, "Ende", second)
	f.mustRun()
	if c := f.ticketClose(id); c.status != "resolved" || !sameInstant(c.resolvedAt, second) || c.archived {
		t.Fatalf("geändertes Datum: %+v (resolved, %v)", c, second)
	}
	var found bool
	for _, h := range f.history(id, actionSync) {
		if h.field == "closed_at" && h.oldV == canonTime(first) && h.newV == canonTime(second) {
			found = true
		}
	}
	if !found {
		t.Fatalf("kein Verlauf für das geänderte Datum: %+v", f.history(id, actionSync))
	}
}

func TestClosedAtClearedReopens(t *testing.T) {
	f := newClosedFix(t)
	f.endRow(1, "Wieder", "in Arbeit", nil)
	f.mustRun()
	id, _, _, _, status := f.rec(k(1))
	if status != "in_progress" {
		t.Fatalf("Status nach dem Anlegen %q", status)
	}
	f.ff.set(1, "Ende", time.Date(2026, 11, 20, 14, 0, 0, 0, time.UTC))
	f.mustRun()
	if c := f.ticketClose(id); c.status != "resolved" {
		t.Fatalf("nicht erledigt: %+v", c)
	}
	f.ff.set(1, "Ende", nil)
	f.mustRun()
	c := f.ticketClose(id)
	if c.status != "in_progress" || c.resolvedAt != nil || c.archived {
		t.Fatalf("nicht wieder geöffnet: %+v (in_progress, ohne Lösungszeit und Archiv)", c)
	}
	var found bool
	for _, h := range f.history(id, actionSync) {
		if h.field == "status" && h.newV == "in_progress" && strings.Contains(h.msg, "Im Fremdsystem wieder geöffnet") {
			found = true
		}
	}
	if !found {
		t.Fatalf("Verlauf ohne „Im Fremdsystem wieder geöffnet“: %+v", f.history(id, ""))
	}
	if r := f.mustRun(); r.Changed != 0 {
		t.Fatalf("zweiter Lauf ändert %d", r.Changed)
	}
}

func TestClosedAtClearedButStatusFinal(t *testing.T) {
	f := newClosedFix(t)
	end := time.Date(2026, 11, 20, 14, 0, 0, 0, time.UTC)
	f.endRow(1, "Fertig", "offen", nil)
	f.mustRun()
	id, _, _, _, _ := f.rec(k(1))
	f.endRow(1, "Fertig", "erledigt", end)
	f.mustRun()
	if c := f.ticketClose(id); c.status != "resolved" || !sameInstant(c.resolvedAt, end) {
		t.Fatalf("nicht erledigt: %+v", c)
	}
	f.ff.set(1, "Ende", nil)
	f.mustRun()
	if c := f.ticketClose(id); c.status != "resolved" || !sameInstant(c.resolvedAt, end) || c.archived {
		t.Fatalf("Status „erledigt“ zugeordnet, trotzdem geändert: %+v", c)
	}
}

func TestClosedAtWinsOverStatusTime(t *testing.T) {
	f := newClosedFix(t)
	end := time.Date(2026, 11, 19, 7, 45, 0, 0, time.UTC)
	// Verknüpft: Status „erledigt“ und Beendet am in einem Lauf.
	f.endRow(1, "Beides", "offen", nil)
	f.mustRun()
	id, _, _, _, _ := f.rec(k(1))
	f.endRow(1, "Beides", "erledigt", end)
	f.mustRun()
	if c := f.ticketClose(id); c.status != "resolved" || !sameInstant(c.resolvedAt, end) || c.resolution != resolvedText {
		t.Fatalf("verknüpft: %+v (resolved_at %v)", c, end)
	}
	// Neu: gleich mit Status „erledigt“ und Beendet am angelegt.
	f.endRow(2, "Neu", "erledigt", end)
	f.mustRun()
	id2, _, _, _, _ := f.rec(k(2))
	if c := f.ticketClose(id2); c.status != "resolved" || !sameInstant(c.resolvedAt, end) || c.archived {
		t.Fatalf("neu angelegt: %+v (resolved_at %v)", c, end)
	}
	// Neu ohne Status, nur mit Beendet am.
	f.endRow(3, "NurEnde", "offen", end)
	f.mustRun()
	id3, _, _, _, _ := f.rec(k(3))
	if c := f.ticketClose(id3); c.status != "resolved" || !sameInstant(c.resolvedAt, end) || c.resolution != resolvedText {
		t.Fatalf("neu mit Beendet am: %+v (resolved_at %v)", c, end)
	}
}

func TestClosedAtSetupAndDowntime(t *testing.T) {
	f := newKindFix(t, "")
	ctx := context.Background()
	pool := f.sf.pool
	f.ff.info.Columns = append(f.ff.info.Columns, Column{Name: "Ende", Type: "datetimeoffset", Nullable: true})
	b := time.Date(2026, 12, 1, 6, 0, 0, 0, time.UTC)
	endOf := func(table, id string) *time.Time {
		t.Helper()
		var e *time.Time
		must(t, pool.QueryRow(ctx, `SELECT ended_at FROM `+table+` WHERE id = $1::uuid`, id).Scan(&e))
		return e
	}
	// 1) Stillstand ohne Zuordnung „Beendet am“; am Terminal beendet.
	f.put(1, "D", int64(7), nil, b)
	f.mustRun()
	dt1 := *f.link(k(1)).RefID
	terminalEnd := b.Add(2 * time.Hour)
	_, err := pool.Exec(ctx, `UPDATE downtimes SET ended_at = $2 WHERE id = $1::uuid`, dt1, terminalEnd)
	must(t, err)
	// 2) „Beendet am“ wird zugeordnet: das leere Feld im Fremdsystem leert das
	// am Terminal gesetzte Ende nicht (es kam nicht aus dem Abgleich).
	must(t, f.s.ReplaceMaps(ctx, f.p.ID, append(kindMaps(), FieldMap{ForeignColumn: "Ende", PDHField: "closed_at", Direction: DirIn, Position: 8})))
	f.reload()
	f.put(2, "R", int64(7), int64(3), b)
	f.mustRun()
	if e := endOf("downtimes", dt1); !sameInstant(e, terminalEnd) {
		t.Fatalf("Ende vom Terminal geleert: %v (%v)", e, terminalEnd)
	}
	s2 := *f.link(k(2)).RefID
	if e := endOf("setup_times", s2); e != nil {
		t.Fatalf("Rüstzeit gleich beendet: %v", e)
	}
	// 3) Rüstzeit: Ende aus dem Fremdsystem, dann wieder leer.
	f.ff.set(2, "Ende", b.Add(time.Hour))
	f.mustRun()
	if e := endOf("setup_times", s2); !sameInstant(e, b.Add(time.Hour)) {
		t.Fatalf("Ende der Rüstzeit %v (%v)", e, b.Add(time.Hour))
	}
	if s, _ := f.setupRec(k(2)); s.status != "done" {
		t.Fatalf("Rüstzeit-Status %q (done)", s.status)
	}
	f.ff.set(2, "Ende", nil)
	f.mustRun()
	if e := endOf("setup_times", s2); e != nil {
		t.Fatalf("Ende der Rüstzeit nicht geleert: %v", e)
	}
	if s, _ := f.setupRec(k(2)); s.status != "running" {
		t.Fatalf("Rüstzeit-Status %q (running)", s.status)
	}
	// 4) Ende vor dem Beginn: Vermerk, die übrigen Felder werden trotzdem übernommen.
	f.ff.set(2, "Ende", b.Add(-time.Hour))
	f.ff.set(2, "Melder", "Maier")
	f.mustRun()
	s, _ := f.setupRec(k(2))
	if s.operator != "Maier" || endOf("setup_times", s2) != nil {
		t.Fatalf("Ende vor Beginn: Kürzel %q, Ende %v", s.operator, endOf("setup_times", s2))
	}
	var noted bool
	for _, h := range f.history(s2, actionSync) {
		if h.field == "closed_at" && strings.Contains(h.msg, "nicht nach dem Beginn") {
			noted = true
		}
	}
	if !noted {
		t.Fatalf("kein Vermerk zum Ende vor dem Beginn: %+v", f.history(s2, ""))
	}
	// 5) Stillstand gleich mit Ende angelegt, dann im Fremdsystem wieder leer.
	b3 := b.Add(4 * time.Hour)
	f.put(3, "D", int64(7), nil, b3)
	f.ff.set(3, "Ende", b3.Add(time.Hour))
	f.mustRun()
	dt3 := *f.link(k(3)).RefID
	if e := endOf("downtimes", dt3); !sameInstant(e, b3.Add(time.Hour)) {
		t.Fatalf("Stillstand-Ende beim Anlegen %v (%v)", e, b3.Add(time.Hour))
	}
	f.ff.set(3, "Ende", nil)
	f.mustRun()
	if e := endOf("downtimes", dt3); e != nil {
		t.Fatalf("Stillstand-Ende nicht geleert: %v", e)
	}
}

// keptNotes zählt Vermerke „PDH-Wert bleibt“ am Datensatz.
func (f *inFix) keptNotes(id string) int {
	n := 0
	for _, h := range f.history(id, actionSync) {
		if strings.Contains(h.msg, "PDH-Wert bleibt") {
			n++
		}
	}
	return n
}

// Status „erledigt“ schließt zuerst (Lösungszeit = jetzt), „Beendet am“ kommt
// in einem späteren Lauf: das Datum aus dem Fremdsystem gewinnt (Entwurf 2).
func TestClosedAtStatusFirstEndLater(t *testing.T) {
	for _, target := range []string{RefTicket, RefFault} {
		t.Run(target, func(t *testing.T) {
			f := newClosedFixFor(t, target)
			end := time.Date(2026, 11, 20, 14, 0, 0, 0, time.UTC)
			f.endRow(1, "Zuerst", "offen", nil)
			f.mustRun()
			id, _, _, _, _ := f.rec(k(1))
			f.ff.set(1, "Zustand", "erledigt")
			f.mustRun()
			if c := f.ticketClose(id); c.status != "resolved" || c.resolvedAt == nil || c.resolvedAt.Equal(end) {
				t.Fatalf("über den Status: %+v", c)
			}
			// Der Status-Weg (QuickResolve) stellt seine eigene Änderung in die
			// Warteliste (Bestand); „Beendet am“ darf nichts dazulegen.
			queued := f.outbox()
			f.ff.set(1, "Ende", end)
			f.mustRun()
			if c := f.ticketClose(id); c.status != "resolved" || !sameInstant(c.resolvedAt, end) {
				t.Fatalf("Beendet am später: %+v (resolved_at %v)", c, end)
			}
			if n := f.keptNotes(id); n != 0 {
				t.Fatalf("%d Vermerke „PDH-Wert bleibt“: %+v", n, f.history(id, actionSync))
			}
			if n := f.outbox(); n != queued {
				t.Fatalf("%d Wartelisteneinträge (vorher %d)", n, queued)
			}
			// Neu mit Status „erledigt“ ohne Ende, das Ende kommt später.
			f.endRow(2, "NeuZuerst", "erledigt", nil)
			f.mustRun()
			id2, _, _, _, _ := f.rec(k(2))
			if c := f.ticketClose(id2); c.status != "resolved" {
				t.Fatalf("neu: %+v", c)
			}
			queued = f.outbox()
			f.ff.set(2, "Ende", end)
			f.mustRun()
			if c := f.ticketClose(id2); !sameInstant(c.resolvedAt, end) || f.keptNotes(id2) != 0 || f.outbox() != queued {
				t.Fatalf("neu, Beendet am später: %+v (resolved_at %v), Vermerke %d, Warteliste %d (vorher %d)",
					c, end, f.keptNotes(id2), f.outbox(), queued)
			}
		})
	}
}

// Schlusskorrektur A5: Der Status im Fremdsystem wird wieder offen, „Beendet
// am“ bleibt gesetzt (unverändert, also nicht im Schreibsatz): „Beendet am“
// gewinnt, der Vorgang bleibt erledigt mit dem Datum aus dem Fremdsystem. Wird
// der Status danach wieder erledigt, ändert sich nichts.
func TestClosedAtStatusReopenThenCloseAgain(t *testing.T) {
	f := newClosedFix(t)
	end := time.Date(2026, 11, 20, 14, 0, 0, 0, time.UTC)
	f.endRow(1, "Hin", "erledigt", end)
	f.mustRun()
	id, _, _, _, _ := f.rec(k(1))
	queued := f.outbox()
	f.ff.set(1, "Zustand", "in Arbeit")
	f.mustRun()
	if c := f.ticketClose(id); c.status != "resolved" || !sameInstant(c.resolvedAt, end) || c.archived {
		t.Fatalf("offener Status trotz „Beendet am“ wieder geöffnet: %+v (resolved_at %v)", c, end)
	}
	f.ff.set(1, "Zustand", "erledigt")
	f.mustRun()
	if c := f.ticketClose(id); c.status != "resolved" || !sameInstant(c.resolvedAt, end) {
		t.Fatalf("wieder erledigt: %+v (resolved_at %v)", c, end)
	}
	if n := f.keptNotes(id); n != 0 || f.outbox() != queued {
		t.Fatalf("Vermerke %d, Warteliste %d (vorher %d)", n, f.outbox(), queued)
	}
	if r := f.mustRun(); r.Changed != 0 {
		t.Fatalf("weiterer Lauf ändert %d", r.Changed)
	}
}
