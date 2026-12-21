package extsync

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/archive"
)

// „Auf alle bisherigen Importe anwenden“ und Archiv (0.82.104, Entwurf
// 2026-12-04-archiv-importe Punkt 3): automatisch Archiviertes zählt mit und lässt sich
// berichtigen, Entscheidungen von Personen bleiben, Vorschau und Ausführung zählen gleich.

// person legt einen Benutzer an (keinen technischen).
func (f *inFix) person() string {
	f.t.Helper()
	var id string
	must(f.t, f.sf.pool.QueryRow(context.Background(), `INSERT INTO users (username, email, password_hash, first_name, last_name)
		VALUES ('p' || $1, 'p' || $1 || '@x', 'x', 'Max', 'Maier') RETURNING id::text`, fmt.Sprintf("%d", time.Now().UnixNano())).Scan(&id))
	f.t.Cleanup(func() {
		c := context.Background()
		_, _ = f.sf.pool.Exec(c, `DELETE FROM record_history WHERE created_by = $1::uuid`, id)
		_, _ = f.sf.pool.Exec(c, `UPDATE tickets SET archived_by = NULL WHERE archived_by = $1::uuid`, id)
		_, _ = f.sf.pool.Exec(c, `UPDATE downtimes SET ended_by = NULL WHERE ended_by = $1::uuid`, id)
		_, _ = f.sf.pool.Exec(c, `DELETE FROM users WHERE id = $1::uuid`, id)
	})
	return id
}

// note schreibt einen Verlaufseintrag.
func (f *inFix) note(ref, id, action, field, newV, msg, by string) {
	f.t.Helper()
	_, err := f.sf.pool.Exec(context.Background(), `INSERT INTO record_history (ref_type, ref_id, action, field_name, new_value, message, created_by)
		VALUES ($1, $2::uuid, $3, NULLIF($4, ''), $5, $6, $7::uuid)`, ref, id, action, field, newV, msg, by)
	must(f.t, err)
}

// archState: Archiv- und Fristangaben eines Vorgangs.
type archState struct {
	archivedAt, seenAt, unarchivedAt *time.Time
	archivedBy                       string
}

func (f *inFix) archState(kind, id string) archState {
	f.t.Helper()
	var s archState
	must(f.t, f.sf.pool.QueryRow(context.Background(), `SELECT archived_at, closed_seen_at, unarchived_at, COALESCE(archived_by::text, '')
		FROM `+archive.Kinds[kind].Table+` WHERE id = $1::uuid`, id).Scan(&s.archivedAt, &s.seenAt, &s.unarchivedAt, &s.archivedBy))
	return s
}

func sameTime(a, b *time.Time) bool { return (a == nil) == (b == nil) && (a == nil || a.Equal(*b)) }

// setMaps ersetzt die Zuordnungen (wie in der Oberfläche berichtigt).
func (f *inFix) setMaps(maps []FieldMap) {
	f.t.Helper()
	must(f.t, f.s.ReplaceMaps(context.Background(), f.p.ID, maps))
	f.reload()
}

// sumKey: alle Zahlen einer Zusammenfassung zum Vergleichen.
func sumKey(r *Run) string {
	s := r.Retro
	return fmt.Sprintf("To%v Kept%d Closed%d Reopened%d Reassigned%d FromArchive%d Unarchived%d NotInSource%d Changed%d Failed%d Blocked%d %v",
		s.To, s.Kept, s.Closed, s.Reopened, s.Reassigned, s.FromArchive, s.Unarchived, s.NotInSource, r.Changed, r.Failed, s.BlockedTotal(), s.Blocked)
}

// retroBoth: Vorschau, dann Ausführung; die Zahlen müssen gleich sein.
func (f *inFix) retroBoth() *Run {
	f.t.Helper()
	dry := f.retro(true)
	real := f.retro(false)
	if a, b := sumKey(dry), sumKey(real); a != b {
		f.t.Fatalf("Vorschau ≠ Ausführung\nVorschau:   %s\nAusführung: %s", a, b)
	}
	return real
}

var wrongEnd = time.Date(2026, 9, 1, 8, 0, 0, 0, time.UTC)

// Zuordnung „Beendet am“ ganz entfernt: die allein dadurch geschlossenen Vorgänge sind
// wieder offen (mit dem Status des Fremdsystems), die vom Status geschlossenen bleiben im
// Archiv; alles still, und der nächste normale Lauf schließt nichts wieder.
func TestRetroClosedAtUnmapped(t *testing.T) {
	for _, target := range []string{RefTicket, RefFault} {
		t.Run(target, func(t *testing.T) {
			f := newClosedFixFor(t, target)
			f.endRow(1, "Offen", "in Arbeit", wrongEnd)
			f.endRow(2, "Fertig", "erledigt", wrongEnd)
			f.endRow(3, "Nur erledigt, nicht archiviert", "offen", wrongEnd)
			f.mustRun()
			id1, _, _, _, _ := f.rec(k(1))
			id2, _, _, _, _ := f.rec(k(2))
			id3, _, _, _, _ := f.rec(k(3))
			f.nightArchive(target, id1, id2)
			before2 := f.archState(target, id2)
			f.setMaps(stdMaps(target))
			ids := f.refIDs()
			f.clearQueue(ids)
			outbox := f.outbox()

			r := f.retroBoth()
			if s := r.Retro; s.Reopened != 2 || s.Unarchived != 1 || s.FromArchive != 1 || s.Kept != 3 || r.Failed != 0 || s.BlockedTotal() != 0 {
				t.Fatalf("Ergebnis: %s", sumKey(r))
			}
			if c := f.ticketClose(id1); c.status != "in_progress" || c.archived || c.resolvedAt != nil || c.resolution != "" {
				t.Errorf("Zeile 1 nicht wieder offen: %+v", c)
			}
			if s := f.archState(target, id1); s.seenAt != nil || s.unarchivedAt != nil || s.archivedBy != "" {
				t.Errorf("Zeile 1: %+v (closed_seen_at, unarchived_at, archived_by leer)", s)
			}
			if c := f.ticketClose(id2); c.status != "resolved" || !c.archived {
				t.Errorf("Zeile 2 (Status erledigt) nicht mehr im Archiv: %+v", c)
			}
			if s := f.archState(target, id2); !sameTime(s.archivedAt, before2.archivedAt) || !sameTime(s.seenAt, before2.seenAt) || s.archivedBy != before2.archivedBy {
				t.Errorf("Zeile 2: Archivangaben geändert: %+v → %+v", before2, s)
			}
			if c := f.ticketClose(id3); c.status == "resolved" {
				t.Errorf("Zeile 3 nicht wieder offen: %+v", c)
			}
			if n := f.queued(ids); n != 0 {
				t.Errorf("%d Änderungshinweise", n)
			}
			if n := f.outbox(); n != outbox {
				t.Errorf("Warteliste %d → %d", outbox, n)
			}
			// Danach wie normal offen: kein Lauf schließt sie wieder, auch nicht mit einer
			// anderen Änderung an der Zeile.
			f.ff.set(1, "Titel", f.title("Neu"))
			f.ff.set(3, "Titel", f.title("Neu 3"))
			if r := f.mustRun(); r.Changed != 2 {
				t.Fatalf("Lauf danach: %+v", r)
			}
			for _, id := range []string{id1, id3} {
				if c := f.ticketClose(id); c.status == "resolved" {
					t.Errorf("vom normalen Lauf wieder geschlossen: %+v", c)
				}
			}
			// Nochmal rückwirkend: nichts mehr zu tun.
			if r := f.retroBoth(); r.Changed != 0 || r.Retro.Reopened != 0 || r.Retro.FromArchive != 0 {
				t.Fatalf("zweites Anwenden: %s", sumKey(r))
			}
		})
	}
}

// „Beendet am“ auf eine andere Spalte: leer → wieder offen, anderes Datum → berichtigt und
// weiter im Archiv, gleiches Datum → unverändert im Archiv.
func TestRetroClosedAtOtherColumn(t *testing.T) {
	f := newClosedFix(t)
	f.ff.info.Columns = append(f.ff.info.Columns, Column{Name: "Fertig", Type: "datetime2", Nullable: true})
	right := time.Date(2026, 9, 2, 10, 0, 0, 0, time.UTC)
	for nr := int64(1); nr <= 3; nr++ {
		f.endRow(nr, fmt.Sprintf("Z%d", nr), "offen", wrongEnd)
	}
	f.ff.set(2, "Fertig", right)
	f.ff.set(3, "Fertig", wrongEnd)
	f.mustRun()
	ids := make([]string, 4)
	for nr := 1; nr <= 3; nr++ {
		ids[nr], _, _, _, _ = f.rec(k(nr))
	}
	f.nightArchive("ticket", ids[1:]...)
	seen2 := f.archState("ticket", ids[2])
	f.setMaps(append(stdMaps(RefTicket), FieldMap{ForeignColumn: "Fertig", PDHField: "closed_at", Direction: DirIn, Position: 4}))

	r := f.retroBoth()
	if s := r.Retro; s.Reopened != 1 || s.Unarchived != 1 || s.FromArchive != 2 || s.Kept != 3 {
		t.Fatalf("Ergebnis: %s", sumKey(r))
	}
	if c := f.ticketClose(ids[1]); c.status != "open" || c.archived {
		t.Errorf("leer: %+v", c)
	}
	if c := f.ticketClose(ids[2]); c.status != "resolved" || !c.archived || !sameInstant(c.resolvedAt, right) {
		t.Errorf("anderes Datum: %+v", c)
	}
	if s := f.archState("ticket", ids[2]); !sameTime(s.archivedAt, seen2.archivedAt) || !sameTime(s.seenAt, seen2.seenAt) {
		t.Errorf("anderes Datum: Archivangaben %+v → %+v", seen2, s)
	}
	if c := f.ticketClose(ids[3]); c.status != "resolved" || !c.archived || !sameInstant(c.resolvedAt, wrongEnd) {
		t.Errorf("gleiches Datum: %+v", c)
	}
}

// Status-Übersetzung berichtigt: „offen“ war als erledigt übersetzt.
func TestRetroStatusTranslationFixed(t *testing.T) {
	wrong := stdMaps(RefTicket)
	wrong[3].Translate = map[string]string{"offen": "resolved", "in Arbeit": "in_progress", "erledigt": "resolved"}
	f := newInFix(t, fixOpt{maps: wrong})
	f.row(1, "Offen", "hoch", "offen")
	f.row(2, "Fertig", "hoch", "erledigt")
	f.mustRun()
	id1, _, _, _, _ := f.rec(k(1))
	id2, _, _, _, _ := f.rec(k(2))
	f.nightArchive("ticket", id1, id2)
	f.setMaps(stdMaps(RefTicket))
	r := f.retroBoth()
	if s := r.Retro; s.Reopened != 1 || s.Unarchived != 1 || s.FromArchive != 1 || r.Failed != 0 {
		t.Fatalf("Ergebnis: %s", sumKey(r))
	}
	if c := f.ticketClose(id1); c.status != "open" || c.archived || c.resolvedAt != nil {
		t.Errorf("Zeile 1: %+v", c)
	}
	if c := f.ticketClose(id2); c.status != "resolved" || !c.archived {
		t.Errorf("Zeile 2: %+v", c)
	}
	if r := f.mustRun(); r.Changed != 0 {
		t.Errorf("Lauf danach ändert %d", r.Changed)
	}
}

// Der normale Lauf ändert an archivierten Vorgängen nichts, hält die ausgelassenen Werte
// aber nicht für übernommen; auch der Stand von 0.82.102/103, der sie als gesehen
// vermerkte, lässt sich nachholen.
func TestRetroCatchesUpSkippedChanges(t *testing.T) {
	for _, old := range []bool{false, true} {
		t.Run(map[bool]string{false: "neu", true: "Stand 0.82.103"}[old], func(t *testing.T) {
			f := newClosedFix(t)
			ctx := context.Background()
			f.endRow(1, "Z", "offen", wrongEnd)
			f.mustRun()
			id, _, _, _, _ := f.rec(k(1))
			f.nightArchive("ticket", id)
			f.ff.set(1, "Ende", nil)
			f.ff.set(1, "Titel", f.title("Neuer Titel"))
			f.mustRun()
			if c := f.ticketClose(id); c.status != "resolved" || !c.archived {
				t.Fatalf("normaler Lauf hat Archiviertes geändert: %+v", c)
			}
			if old { // früher galt der Fremdwert trotzdem als gesehen
				_, err := f.sf.pool.Exec(ctx, `UPDATE sync_links SET seen_values = seen_values || jsonb_build_object('closed_at', '', 'title', $2::text)
					WHERE profile_id = $1`, f.p.ID, f.title("Neuer Titel"))
				must(t, err)
			}
			r := f.retroBoth()
			if s := r.Retro; s.Reopened != 1 || s.Unarchived != 1 || s.FromArchive != 1 {
				t.Fatalf("Ergebnis: %s", sumKey(r))
			}
			// Titel: ob ihn früher eine Person geändert hatte, ist nicht zu sehen – der alte Stand bleibt.
			want := map[bool]string{false: f.title("Neuer Titel"), true: f.title("Z")}[old]
			if _, title, _, _, status := f.rec(k(1)); title != want || status != "open" {
				t.Fatalf("nachgeholt: %q %s, erwartet %q open", title, status, want)
			}
		})
	}
}

// Nach dem Zurückholen (hier durch Migration 251) übernimmt auch der normale Lauf eine
// weitere Änderung, statt den alten PDH-Wert für eine Änderung durch einen Benutzer zu
// halten und ins Fremdsystem zu schreiben.
func TestSkippedChangeNotPushedBack(t *testing.T) {
	f := newClosedFix(t)
	f.endRow(1, "Z", "offen", wrongEnd)
	f.mustRun()
	id, _, _, _, _ := f.rec(k(1))
	f.nightArchive("ticket", id)
	f.ff.set(1, "Titel", f.title("Zweiter"))
	f.mustRun()
	f.pdhUpdate(id, "archived_at = NULL, archived_by = NULL")
	outbox := f.outbox()
	f.ff.set(1, "Titel", f.title("Dritter"))
	f.mustRun()
	if _, title, _, _, _ := f.rec(k(1)); title != f.title("Dritter") {
		t.Fatalf("Titel %q", title)
	}
	if f.keptNotes(id) != 0 || f.outbox() != outbox {
		t.Fatalf("alter PDH-Wert behalten (%d) oder hinausgeschrieben (%d → %d)", f.keptNotes(id), outbox, f.outbox())
	}
}

// Was eine Person ins Archiv gelegt hat, bleibt ganz unberührt; was sie abgeschlossen oder
// zurückgeholt hat, wird berichtigt, aber nicht wieder geöffnet.
func TestRetroRespectsPeople(t *testing.T) {
	f := newClosedFix(t)
	ctx := context.Background()
	who := f.person()
	for nr := int64(1); nr <= 6; nr++ {
		end := any(wrongEnd)
		if nr == 3 || nr == 5 {
			end = nil // schließt eine Person
		}
		f.endRow(nr, fmt.Sprintf("P%d", nr), "offen", end)
	}
	f.mustRun()
	ids := map[int]string{}
	for nr := 1; nr <= 6; nr++ {
		ids[nr], _, _, _, _ = f.rec(k(nr))
	}
	// 1: von Hand archiviert (archived_by). 2: „Datensatz archiviert“ im Verlauf.
	f.pdhUpdate(ids[1], "archived_at = now(), archived_by = $2::uuid", who)
	f.nightArchive("ticket", ids[2])
	f.note("ticket", ids[2], "archive", "archived_at", "x", "Datensatz archiviert", who)
	// 3: von einer Person abgeschlossen, dann vom Nachtlauf archiviert. 5: nur abgeschlossen.
	for _, nr := range []int{3, 5} {
		f.pdhUpdate(ids[nr], "status = 'resolved', resolved_at = now(), resolution = 'Lager getauscht'")
		f.note("ticket", ids[nr], "resolved", "status", "resolved", "Ticket gelöst", who)
	}
	f.nightArchive("ticket", ids[3])
	// 4: aus dem Archiv zurückgeholt (nur nachbearbeiten), nicht archiviert.
	f.nightArchive("ticket", ids[4])
	tx, err := f.sf.pool.Begin(ctx)
	must(t, err)
	_, err = archive.Reopen(ctx, tx, archive.ReopenInput{Kind: "ticket", ID: ids[4], Mode: archive.ModeKeep, Reason: "Prüfen", UserID: who})
	must(t, err)
	must(t, tx.Commit(ctx))
	// 6: der normale Fall.
	f.nightArchive("ticket", ids[6])
	before := map[int]ticketClose{}
	links := map[int]*Link{}
	for nr := 1; nr <= 6; nr++ {
		before[nr], links[nr] = f.ticketClose(ids[nr]), f.link(k(nr))
	}
	// Zuordnung „Beendet am“ entfernt und „offen“ → nichts schließt mehr; dazu ein neuer Titel.
	f.setMaps(stdMaps(RefTicket))
	for nr := 1; nr <= 4; nr++ {
		f.quiet(nr, "Titel", f.title("Geändert"))
	}

	r := f.retroBoth()
	s := r.Retro
	if s.Reopened != 1 || s.Unarchived != 1 || s.FromArchive != 2 || s.Kept != 6 || r.Failed != 0 {
		t.Fatalf("Ergebnis: %s", sumKey(r))
	}
	why := map[string]string{}
	for _, b := range s.Blocked {
		if !b.Same {
			t.Errorf("%s: als nicht umgestellt gemeldet, die Art bleibt aber", b.ForeignKey)
		}
		why[b.ForeignKey] = b.Reason
	}
	want := map[string]string{k(1): retroWhyHandArchived, k(2): retroWhyHandArchived, k(4): retroWhyStaysClosed}
	if fmt.Sprint(why) != fmt.Sprint(want) {
		t.Errorf("Liste: %v\nerwartet %v", why, want)
	}
	if _, title, _, _, _ := f.rec(k(3)); title != f.title("Geändert") {
		t.Errorf("Zeile 3 (von einer Person abgeschlossen, automatisch archiviert): Titel %q nicht berichtigt", title)
	}
	if c := f.ticketClose(ids[3]); c.status != "resolved" || !c.archived || c.resolution != "Lager getauscht" || !sameTime(c.resolvedAt, before[3].resolvedAt) {
		t.Errorf("Zeile 3: %+v → %+v", before[3], c)
	}
	for nr := 1; nr <= 2; nr++ { // von Hand archiviert: ganz unberührt, auch die Verknüpfung
		if c := f.ticketClose(ids[nr]); c.status != before[nr].status || !c.archived || !sameTime(c.resolvedAt, before[nr].resolvedAt) {
			t.Errorf("Zeile %d geändert: %+v → %+v", nr, before[nr], c)
		}
		if _, title, _, _, _ := f.rec(k(nr)); title == f.title("Geändert") {
			t.Errorf("Zeile %d: Titel am archivierten Vorgang geändert", nr)
		}
		if l := f.link(k(nr)); fmt.Sprint(l.SeenValues) != fmt.Sprint(links[nr].SeenValues) {
			t.Errorf("Zeile %d: Verknüpfung geändert", nr)
		}
	}
	for _, nr := range []int{4, 5} { // nicht archiviert: bleibt erledigt, Felder gehen weiter
		if c := f.ticketClose(ids[nr]); c.status != "resolved" || c.archived || !sameTime(c.resolvedAt, before[nr].resolvedAt) {
			t.Errorf("Zeile %d wieder geöffnet: %+v → %+v", nr, before[nr], c)
		}
	}
	if _, title, _, _, _ := f.rec(k(4)); title != f.title("Geändert") {
		t.Errorf("Zeile 4: Titel nicht übernommen (%q)", title)
	}
	if c := f.ticketClose(ids[6]); c.status != "open" || c.archived {
		t.Errorf("Zeile 6: %+v", c)
	}
}

// Nach einem Fehler steht der Vorgang wie vorher im Archiv – nichts davon bleibt.
func TestRetroFailureStaysArchived(t *testing.T) {
	for _, step := range []string{"postread", "commit"} {
		t.Run(step, func(t *testing.T) {
			f := newClosedFix(t)
			f.endRow(1, "Z", "offen", wrongEnd)
			f.endRow(2, "Y", "offen", wrongEnd)
			f.mustRun()
			id1, _, _, _, _ := f.rec(k(1))
			id2, _, _, _, _ := f.rec(k(2))
			f.nightArchive("ticket", id1, id2)
			before, st := f.ticketClose(id1), f.archState("ticket", id1)
			entries := len(f.history(id1, ""))
			seen := f.link(k(1)).SeenValues
			f.setMaps(stdMaps(RefTicket))
			f.in.testFail = func(s, fk string) error {
				if s == step && fk == k(1) {
					return errors.New("Verbindung weg")
				}
				return nil
			}
			r := f.retroBoth()
			f.in.testFail = nil
			if s := r.Retro; r.Failed != 1 || s.Reopened != 1 || s.Unarchived != 1 || s.Kept != 1 {
				t.Fatalf("Ergebnis: %s", sumKey(r))
			}
			if c := f.ticketClose(id1); c.status != before.status || !c.archived || !sameTime(c.resolvedAt, before.resolvedAt) {
				t.Errorf("nach dem Fehler: %+v → %+v", before, c)
			}
			if s := f.archState("ticket", id1); !sameTime(s.archivedAt, st.archivedAt) || s.archivedBy != st.archivedBy || !sameTime(s.seenAt, st.seenAt) {
				t.Errorf("Archivangaben: %+v → %+v", st, s)
			}
			if n := len(f.history(id1, "")); n != entries {
				t.Errorf("Verlauf %d → %d Einträge", entries, n)
			}
			l := f.link(k(1))
			if !strings.Contains(l.LastError, "Verbindung weg") || fmt.Sprint(l.SeenValues) != fmt.Sprint(seen) {
				t.Errorf("Verknüpfung: %+v", l)
			}
			if c := f.ticketClose(id2); c.status != "open" {
				t.Errorf("die übrigen Zeilen liefen nicht weiter: %+v", c)
			}
			// Erneut angewendet klappt es.
			if r := f.retroBoth(); r.Failed != 0 || r.Retro.Reopened != 1 {
				t.Fatalf("zweiter Versuch: %s", sumKey(r))
			}
		})
	}
}

// Umwandeln aus dem Archiv: erledigt → wieder im Archiv, mit denselben Angaben und
// derselben Frist; wird er dadurch offen, kommt er heraus.
func TestRetroConvertsFromArchive(t *testing.T) {
	info := closedInfo()
	info.Columns = append(info.Columns, Column{Name: "Art", Type: "nvarchar", Nullable: true})
	maps := append(retroRuleMaps(), FieldMap{ForeignColumn: "Ende", PDHField: "closed_at", Direction: DirIn, Position: 5})
	f := newInFix(t, fixOpt{target: RefTicket, info: info, maps: maps})
	ctx := context.Background()
	f.cleanupMoved()
	f.p.RowRules = []TargetRule{{Kind: RefFault, Rule: ruleIn("Art", "S")}}
	f.p.RowDefault = RefTicket
	must(t, f.s.SaveProfile(ctx, f.p, systemUser))
	f.reload()
	put := func(nr int64, end any) {
		f.ff.put(map[string]any{"Nr": nr, "Titel": f.title(fmt.Sprintf("U%d", nr)), "Beschreibung": "Text", "Prio": "hoch", "Art": "T", "Ende": end})
	}
	put(1, wrongEnd)
	put(2, wrongEnd)
	f.mustRun()
	id1, id2 := *f.link(k(1)).RefID, *f.link(k(2)).RefID
	f.nightArchive("ticket", id1, id2)
	st := f.archState("ticket", id1)
	f.quiet(1, "Art", "S")
	f.quiet(2, "Art", "S")
	f.quiet(2, "Ende", nil) // im Fremdsystem in Wahrheit noch offen

	r := f.retroBoth()
	if s := r.Retro; s.To[RefFault] != 2 || s.FromArchive != 2 || s.Reopened != 1 || s.Unarchived != 1 || s.BlockedTotal() != 0 {
		t.Fatalf("Ergebnis: %s", sumKey(r))
	}
	l1, l2 := f.link(k(1)), f.link(k(2))
	if l1.RefType != RefFault || l2.RefType != RefFault {
		t.Fatalf("Verknüpfungen: %+v %+v", l1, l2)
	}
	if s := f.archState("fault", *l1.RefID); !sameTime(s.archivedAt, st.archivedAt) || s.archivedBy != st.archivedBy || !sameTime(s.seenAt, st.seenAt) {
		t.Errorf("umgewandelt, Archivangaben: %+v → %+v", st, s)
	}
	var status string
	must(t, f.sf.pool.QueryRow(ctx, `SELECT status::text FROM faults WHERE id = $1::uuid`, *l2.RefID).Scan(&status))
	if s := f.archState("fault", *l2.RefID); s.archivedAt != nil || status == "resolved" {
		t.Errorf("umgewandelt und offen: %+v %s", s, status)
	}
}

// Rüstzeit, Ordnung & Sauberkeit und Stillstand: „Beendet am“ entfernt → läuft wieder, außer
// an der Anlage liefe dann eine zweite (Zeilenfehler, bleibt im Archiv) oder eine Person hat
// sie beendet. Vorschau und Ausführung zählen gleich.
func TestRetroTimesFromArchive(t *testing.T) {
	f := newKindFix(t, "")
	ctx := context.Background()
	who := f.person()
	f.ff.info.Columns = append(f.ff.info.Columns, Column{Name: "Ende", Type: "datetimeoffset", Nullable: true})
	f.setMaps(append(kindMaps(), FieldMap{ForeignColumn: "Ende", PDHField: "closed_at", Direction: DirIn, Position: 8}))
	b := time.Date(2026, 9, 1, 6, 0, 0, 0, time.UTC)
	f.cutoffAt(b.Add(-24 * time.Hour)) // keine Historie
	for i, art := range []string{"R", "R", "O", "D", "D"} {
		nr := int64(i + 1)
		start := b.Add(time.Duration(nr) * time.Hour)
		f.put(nr, art, int64(7), int64(3), start)
		f.ff.set(nr, "Ende", start.Add(30*time.Minute))
	}
	f.mustRun()
	kinds := map[int]string{1: "setup", 2: "setup", 3: "setup", 4: "downtime", 5: "downtime"}
	ids := map[int]string{}
	for nr, kind := range kinds {
		ids[nr] = *f.link(k(nr)).RefID
		if f.dueArchive(kind, ids[nr], 10, time.Now()) {
			t.Errorf("Zeile %d: heute übernommen und schon archiviert", nr)
		}
	}
	// 5 hat eine Person am Terminal beendet.
	_, err := f.sf.pool.Exec(ctx, `UPDATE downtimes SET ended_by = $2::uuid WHERE id = $1::uuid`, ids[5], who)
	must(t, err)
	for nr, kind := range kinds {
		f.nightArchive(kind, ids[nr])
	}
	f.setMaps(kindMaps())

	r := f.retroBoth()
	if s := r.Retro; s.Reopened != 3 || s.Unarchived != 3 || s.FromArchive != 3 || r.Failed != 1 || s.BlockedTotal() != 1 {
		t.Fatalf("Ergebnis: %s\n%+v", sumKey(r), r.Errors)
	}
	running := func(nr int) (run, archived bool) {
		must(t, f.sf.pool.QueryRow(ctx, `SELECT ended_at IS NULL, archived_at IS NOT NULL FROM `+archive.Kinds[kinds[nr]].Table+` WHERE id = $1::uuid`, ids[nr]).Scan(&run, &archived))
		return
	}
	for nr, want := range map[int][2]bool{1: {true, false}, 2: {false, true}, 3: {true, false}, 4: {true, false}, 5: {false, true}} {
		if run, arch := running(nr); run != want[0] || arch != want[1] {
			t.Errorf("Zeile %d: läuft %v, archiviert %v – erwartet %v", nr, run, arch, want)
		}
	}
}

// Ein laufender Stillstand im Archiv (Altbestand) wird berichtigt und bleibt dort.
func TestRetroArchivedWhileRunning(t *testing.T) {
	f := newKindFix(t, "")
	ctx := context.Background()
	f.put(1, "D", int64(7), nil, time.Date(2026, 11, 20, 6, 0, 0, 0, time.UTC))
	f.mustRun()
	id := *f.link(k(1)).RefID
	_, err := f.sf.pool.Exec(ctx, `UPDATE downtimes SET archived_at = now() WHERE id = $1::uuid`, id)
	must(t, err)
	before := f.archState("downtime", id)
	f.quiet(1, "Melder", "Maier")
	if r := f.retroBoth(); r.Retro.FromArchive != 1 || r.Retro.Unarchived != 0 || r.Retro.Reopened != 0 {
		t.Fatalf("Ergebnis: %s", sumKey(r))
	}
	var who string
	must(t, f.sf.pool.QueryRow(ctx, `SELECT actor_name FROM downtimes WHERE id = $1::uuid`, id).Scan(&who))
	if s := f.archState("downtime", id); who != "Maier" || !sameTime(s.archivedAt, before.archivedAt) {
		t.Errorf("Kürzel %q, Archiv %+v", who, s)
	}
}

// Der Nachtlauf läuft gleichzeitig: er wartet an der Zeilensperre und archiviert danach
// weder den wieder offenen Vorgang noch überschreibt er die Angaben des anderen.
func TestRetroWithNightRunAtSameTime(t *testing.T) {
	f := newClosedFix(t)
	ctx := context.Background()
	f.endRow(1, "Offen", "offen", wrongEnd)
	f.endRow(2, "Fertig", "erledigt", wrongEnd)
	f.mustRun()
	id1, _, _, _, _ := f.rec(k(1))
	id2, _, _, _, _ := f.rec(k(2))
	f.nightArchive("ticket", id1, id2)
	st := f.archState("ticket", id2)
	f.setMaps(stdMaps(RefTicket))
	other := f.person() // erkennbar an archived_by
	done := make(chan error, 2)
	ids := map[string]string{k(1): id1, k(2): id2}
	f.in.testFail = func(step, fk string) error {
		if step == "commit" {
			go func() {
				_, err := f.sf.pool.Exec(ctx, `UPDATE tickets SET archived_at = now(), archived_by = $2::uuid
					WHERE id = $1::uuid AND archived_at IS NULL AND status::text IN ('resolved', 'closed')`, ids[fk], other)
				done <- err
			}()
			time.Sleep(200 * time.Millisecond) // der Nachtlauf wartet an der Sperre
		}
		return nil
	}
	r := f.retro(false)
	f.in.testFail = nil
	for i := 0; i < 2; i++ {
		must(t, <-done)
	}
	if r.Retro.Unarchived != 1 || r.Failed != 0 {
		t.Fatalf("Ergebnis: %s", sumKey(r))
	}
	if c := f.ticketClose(id1); c.status != "open" || c.archived {
		t.Errorf("wieder offen, aber: %+v", c)
	}
	if s := f.archState("ticket", id2); !sameTime(s.archivedAt, st.archivedAt) || s.archivedBy != st.archivedBy {
		t.Errorf("Archivangaben überschrieben: %+v → %+v", st, s)
	}
}

// Automatisch archivierter Stillstand einer Störmeldung: das berichtigte Ende kommt an, er
// bleibt im Archiv.
func TestRetroFaultDowntimeFromArchive(t *testing.T) {
	info := fakeMeldungenInfo(true)
	info.Columns = append(info.Columns, Column{Name: "Von", Type: "datetime2", Nullable: true},
		Column{Name: "Bis", Type: "datetime2", Nullable: true}, Column{Name: "AnlageNr", Type: "int", Nullable: true})
	maps := append(stdMaps(RefFault), FieldMap{ForeignColumn: "Von", PDHField: "downtime_start", Direction: DirIn, Position: 4},
		FieldMap{ForeignColumn: "Bis", PDHField: "downtime_end", Direction: DirIn, Position: 5},
		FieldMap{ForeignColumn: "AnlageNr", PDHField: "infrastructure_id", Direction: DirIn, Position: 6})
	f := newInFix(t, fixOpt{target: RefFault, info: info, maps: maps})
	ctx := context.Background()
	var infra string
	must(t, f.sf.pool.QueryRow(ctx, `INSERT INTO infrastructure (name, type) VALUES ($1, 'plant') RETURNING id::text`, "Anlage "+f.tag).Scan(&infra))
	t.Cleanup(func() {
		_, _ = f.sf.pool.Exec(context.Background(), `DELETE FROM downtimes WHERE infrastructure_id = $1::uuid`, infra)
		cleanupProfileRecords(f.sf, f.p.ID)
		_, _ = f.sf.pool.Exec(context.Background(), `DELETE FROM infrastructure WHERE id = $1::uuid`, infra)
	})
	must(t, f.s.SetMapEntry(ctx, f.p.ID, KindAsset, "7", infra))
	from, to := wrongEnd, wrongEnd.Add(time.Hour)
	f.ff.put(map[string]any{"Nr": int64(1), "Titel": f.title("S"), "Beschreibung": "Anlage im Stillstand", "Prio": "hoch", "Zustand": "erledigt",
		"Von": from, "Bis": to, "AnlageNr": int64(7)})
	f.mustRun()
	id, _, _, _, _ := f.rec(k(1))
	var dt string
	must(t, f.sf.pool.QueryRow(ctx, `SELECT id::text FROM downtimes WHERE fault_id = $1::uuid`, id).Scan(&dt))
	f.nightArchive("fault", id)
	f.nightArchive("downtime", dt)
	f.quiet(1, "Bis", to.Add(time.Hour))
	r := f.retroBoth()
	if s := r.Retro; s.FromArchive != 1 || s.Reopened != 0 || s.Unarchived != 0 {
		t.Fatalf("Ergebnis: %s", sumKey(r))
	}
	var end *time.Time
	var archived bool
	must(t, f.sf.pool.QueryRow(ctx, `SELECT ended_at, archived_at IS NOT NULL FROM downtimes WHERE id = $1::uuid`, dt).Scan(&end, &archived))
	if !sameInstant(end, to.Add(time.Hour)) || !archived {
		t.Fatalf("Stillstand: Ende %v, archiviert %v", end, archived)
	}
}
