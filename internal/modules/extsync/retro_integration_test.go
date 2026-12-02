package extsync

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"
)

// „Auf alle bisherigen Importe anwenden“ (0.82.101, Entwurf Abschnitt 3,
// Festlegungen 7, 12, 13; Review Focus 3 und 4): umwandeln, nie überspringen,
// still, Vorschau = Ausführung, Protokoll.

// quiet ändert eine Spalte der Fremdzeile, ohne dass ihre rowversion steigt –
// so liest ein normaler Lauf die Zeile als unverändert und überspringt sie.
func (f *inFix) quiet(key any, col string, val any) {
	f.ff.mu.Lock()
	defer f.ff.mu.Unlock()
	k0 := f.ff.keyCols()[0]
	for _, r := range f.ff.rows {
		if fmt.Sprint(r[k0]) == fmt.Sprint(key) {
			r[col] = val
		}
	}
}

// drop entfernt die Fremdzeile (die Quelle liefert sie nicht mehr).
func (f *inFix) drop(key any) {
	f.ff.mu.Lock()
	defer f.ff.mu.Unlock()
	k0 := f.ff.keyCols()[0]
	out := f.ff.rows[:0]
	for _, r := range f.ff.rows {
		if fmt.Sprint(r[k0]) != fmt.Sprint(key) {
			out = append(out, r)
		}
	}
	f.ff.rows = out
}

func (f *inFix) retro(dry bool) *Run {
	f.t.Helper()
	r, err := f.in.Retro(context.Background(), f.p, f.maps, f.ff, f.d, dry, nil)
	if err != nil {
		f.t.Fatalf("rückwirkend (Vorschau %v): %v", dry, err)
	}
	if r.SkippedReason != "" || r.Retro == nil {
		f.t.Fatalf("rückwirkend (Vorschau %v) übersprungen: %+v", dry, r)
	}
	return r
}

// cleanupMoved: Weiterleitungen der umgestellten Vorgänge (vor dem Aufräumen
// des Profils, Cleanup läuft rückwärts).
func (f *inFix) cleanupMoved() {
	f.t.Cleanup(func() {
		_, _ = f.sf.pool.Exec(context.Background(), `DELETE FROM record_moved WHERE new_id IN (
			SELECT ref_id FROM sync_links WHERE profile_id = $1 AND ref_id IS NOT NULL)`, f.p.ID)
	})
}

// refIDs: Kennungen aller verknüpften Datensätze des Profils.
func (f *inFix) refIDs() []string {
	f.t.Helper()
	rows, err := f.sf.pool.Query(context.Background(), `SELECT ref_id::text FROM sync_links WHERE profile_id = $1 AND ref_id IS NOT NULL`, f.p.ID)
	must(f.t, err)
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		must(f.t, rows.Scan(&id))
		out = append(out, id)
	}
	return out
}

func (f *inFix) clearQueue(ids []string) {
	_, err := f.sf.pool.Exec(context.Background(), `DELETE FROM record_change_queue WHERE record_id = ANY($1::uuid[])`, ids)
	must(f.t, err)
}

func (f *inFix) queued(ids []string) int {
	return f.count(`SELECT count(*) FROM record_change_queue WHERE record_id = ANY($1::uuid[])`, ids)
}

func retroRuleMaps() []FieldMap {
	return []FieldMap{
		{ForeignColumn: "Titel", PDHField: "title", Direction: DirBoth, Position: 0},
		{ForeignColumn: "Beschreibung", PDHField: "description", Direction: DirIn, Position: 1},
		{ForeignColumn: "Prio", PDHField: "priority", Direction: DirIn, Translate: stdTranslatePrio, Position: 2},
		{ForeignColumn: "Prio", PDHField: "severity", Direction: DirIn, Translate: stdTranslatePrio, Position: 3},
	}
}

// newRetroRuleFix: Ticket-Profil mit Regel-Liste „Art = S → Störmeldung“, sonst Ticket.
func newRetroRuleFix(t *testing.T) *inFix {
	t.Helper()
	f := newInFix(t, fixOpt{target: RefTicket, info: ruleInfo(), maps: retroRuleMaps()})
	f.p.RowRules = []TargetRule{{Kind: RefFault, Rule: ruleIn("Art", "S")}}
	f.p.RowDefault = RefTicket
	must(t, f.s.SaveProfile(context.Background(), f.p, systemUser))
	f.reload()
	f.cleanupMoved()
	return f
}

func (f *inFix) artRow(nr int64, art string) {
	f.ff.put(map[string]any{"Nr": nr, "Titel": f.title(fmt.Sprintf("U%d", nr)), "Beschreibung": "Text", "Prio": "hoch", "Art": art})
}

func TestRetroConvertsLinkedRows(t *testing.T) {
	f := newRetroRuleFix(t)
	ctx := context.Background()
	for nr := int64(1); nr <= 3; nr++ {
		f.artRow(nr, "T")
	}
	if r := f.mustRun(); r.New != 3 {
		t.Fatalf("erster Lauf: %+v", r)
	}
	old := map[string]string{}
	for nr := 1; nr <= 3; nr++ {
		old[k(nr)] = *f.link(k(nr)).RefID
	}
	// Die Regeln machen 1 und 2 jetzt zu Störmeldungen; der normale Lauf behält die Art.
	f.ff.set(1, "Art", "S")
	f.ff.set(2, "Art", "S")
	f.mustRun()
	if l := f.link(k(1)); l.RefType != RefTicket {
		t.Fatalf("normaler Lauf hat umgestellt: %+v", l)
	}
	ids := f.refIDs()
	f.clearQueue(ids)

	r := f.retro(false)
	s := r.Retro
	if s.To[RefFault] != 2 || s.Kept != 1 || len(s.Blocked) != 0 || s.NotInSource != 0 {
		t.Fatalf("Ergebnis: %+v", s)
	}
	for nr := 1; nr <= 2; nr++ {
		key := k(nr)
		l := f.link(key)
		if l.RefType != RefFault || l.RefID == nil || *l.RefID == old[key] {
			t.Fatalf("%s: Verknüpfung %+v", key, l)
		}
		var status, title string
		must(t, f.sf.pool.QueryRow(ctx, `SELECT status::text, title FROM faults WHERE id = $1::uuid`, *l.RefID).Scan(&status, &title))
		if status != "detected" || title != f.title(fmt.Sprintf("U%d", nr)) {
			t.Fatalf("%s: Störmeldung %q %q", key, status, title)
		}
		if n := f.count(`SELECT count(*) FROM tickets WHERE id = $1::uuid`, old[key]); n != 0 {
			t.Fatalf("%s: altes Ticket noch da", key)
		}
		if n := f.count(`SELECT count(*) FROM record_moved WHERE old_id = $1::uuid AND new_id = $2::uuid`, old[key], *l.RefID); n != 1 {
			t.Fatalf("%s: keine Weiterleitung", key)
		}
		ids = append(ids, *l.RefID)
	}
	if l := f.link(k(3)); l.RefType != RefTicket || *l.RefID != old[k(3)] {
		t.Fatalf("Zeile 3 geändert: %+v", l)
	}
	if n := f.queued(ids); n != 0 {
		t.Fatalf("%d Änderungshinweise beim rückwirkenden Anwenden", n)
	}
	// Danach läuft der normale Abgleich mit der neuen Art weiter.
	f.ff.set(1, "Titel", f.title("U1 neu"))
	if r := f.mustRun(); r.Changed != 1 || r.New != 0 {
		t.Fatalf("Lauf danach: %+v", r)
	}
	var title string
	must(t, f.sf.pool.QueryRow(ctx, `SELECT title FROM faults WHERE id = $1::uuid`, *f.link(k(1)).RefID).Scan(&title))
	if title != f.title("U1 neu") {
		t.Fatalf("Titel nach dem Umstellen: %q", title)
	}
}

func blockedKeys(s *RetroSummary) []string {
	var out []string
	for _, b := range s.Blocked {
		out = append(out, b.ForeignKey+"/"+b.Kind)
	}
	sort.Strings(out)
	return out
}

// Review Focus 3: dieselben Zahlen in Vorschau und Ausführung, die Vorschau schreibt nichts.
func TestRetroPreviewEqualsRun(t *testing.T) {
	f := newKindFix(t, "")
	f.cleanupMoved()
	ctx := context.Background()
	f.ff.info.Columns = append(f.ff.info.Columns, Column{Name: "Ende", Type: "datetime2", Nullable: true})
	maps := append(kindMaps(), FieldMap{ForeignColumn: "Ende", PDHField: "closed_at", Direction: DirIn, Position: 8})
	must(t, f.s.ReplaceMaps(ctx, f.p.ID, maps))
	f.reload()
	begin := time.Date(2026, 11, 30, 6, 0, 0, 0, time.UTC)
	for nr := int64(1); nr <= 4; nr++ {
		f.put(nr, "T", int64(7), int64(3), begin.Add(time.Duration(nr)*time.Hour))
	}
	if r := f.mustRun(); r.New != 4 {
		t.Fatalf("erster Lauf: %+v", r)
	}
	f.ff.set(1, "Art", "R")                     // → Rüstzeit
	f.ff.set(2, "Art", "R")                     // → Rüstzeit, aber ohne Rüstgrund: gesperrt
	f.ff.set(2, "GrundNr", nil)                 //
	f.ff.set(3, "Art", "D")                     // → Stillstand
	f.quiet(4, "Ende", begin.Add(48*time.Hour)) // bleibt Ticket, bekommt ein Beendigungsdatum
	f.mustRun()
	runs := f.runsCount()
	before := map[string]string{}
	for nr := 1; nr <= 4; nr++ {
		l := f.link(k(nr))
		before[k(nr)] = l.RefType + "/" + *l.RefID
	}

	var calls int
	dry, err := f.in.Retro(ctx, f.p, f.maps, f.ff, f.d, true, func(done, total int) { calls++ })
	must(t, err)
	if calls == 0 {
		t.Fatal("Vorschau meldet keinen Fortschritt")
	}
	for nr := 1; nr <= 4; nr++ {
		l := f.link(k(nr))
		if got := l.RefType + "/" + *l.RefID; got != before[k(nr)] {
			t.Fatalf("Vorschau hat %s geändert: %s → %s", k(nr), before[k(nr)], got)
		}
	}
	if n := f.runsCount(); n != runs {
		t.Fatalf("Vorschau hat einen Protokolleintrag geschrieben (%d → %d)", runs, n)
	}
	if c := f.ticketClose(*f.link(k(4)).RefID); c.resolvedAt != nil {
		t.Fatalf("Vorschau hat Zeile 4 abgeschlossen: %+v", c)
	}

	var last [2]int
	real, err := f.in.Retro(ctx, f.p, f.maps, f.ff, f.d, false, func(done, total int) { last = [2]int{done, total} })
	must(t, err)
	d, s := dry.Retro, real.Retro
	if fmt.Sprint(d.To) != fmt.Sprint(s.To) || d.Kept != s.Kept || d.Closed != s.Closed || d.Reopened != s.Reopened ||
		d.NotInSource != s.NotInSource || strings.Join(blockedKeys(d), ",") != strings.Join(blockedKeys(s), ",") {
		t.Fatalf("Vorschau %+v ≠ Ausführung %+v", d, s)
	}
	if s.To[RefSetup] != 1 || s.To[RefDowntime] != 1 || s.Kept != 1 || s.Closed != 1 ||
		strings.Join(blockedKeys(s), ",") != k(2)+"/"+RefSetup {
		t.Fatalf("Ergebnis: %+v (gesperrt %v)", s, blockedKeys(s))
	}
	if !strings.Contains(s.Blocked[0].Reason, "Rüstgrund fehlt") {
		t.Fatalf("Grund der Sperre: %q", s.Blocked[0].Reason)
	}
	if last != [2]int{4, 4} {
		t.Fatalf("letzter Fortschritt %v", last)
	}
	if l := f.link(k(1)); l.RefType != RefSetup {
		t.Fatalf("Zeile 1: %+v", l)
	}
	if l := f.link(k(3)); l.RefType != RefDowntime {
		t.Fatalf("Zeile 3: %+v", l)
	}
	if l := f.link(k(2)); l.RefType != RefTicket {
		t.Fatalf("gesperrte Zeile 2: %+v", l)
	}
	if c := f.ticketClose(*f.link(k(4)).RefID); !sameInstant(c.resolvedAt, begin.Add(48*time.Hour)) {
		t.Fatalf("Zeile 4 nicht mit dem Fremddatum abgeschlossen: %+v", c)
	}
}

// Review Focus 4: keine Änderungshinweise (auch keine Kommentare), nichts auf
// die Warteliste ins Fremdsystem.
func TestRetroIsSilent(t *testing.T) {
	f := newClosedFix(t)
	for nr := int64(1); nr <= 4; nr++ {
		f.endRow(nr, fmt.Sprintf("S%d", nr), "offen", nil)
	}
	f.mustRun()
	f.quiet(1, "Titel", f.title("S1 neu"))                            // Feld übernehmen
	f.quiet(2, "Ende", time.Date(2026, 11, 20, 8, 0, 0, 0, time.UTC)) // Beendet am
	f.quiet(3, "Zustand", "erledigt")                                 // erledigt über den Status
	id4, _, _, _, _ := f.rec(k(4))                                    // Widerspruch: PDH gewinnt
	f.pdhUpdate(id4, "title = $2", f.title("S4 im PDH"))
	f.quiet(4, "Titel", f.title("S4 fremd"))
	ids := f.refIDs()
	f.clearQueue(ids)
	outbox := f.outbox()

	r := f.retro(false)
	if r.Retro.Kept != 4 || r.Retro.Closed != 1 {
		t.Fatalf("Ergebnis: %+v", r.Retro)
	}
	if _, title, _, _, _ := f.rec(k(1)); title != f.title("S1 neu") {
		t.Fatalf("Titel nicht übernommen: %q", title)
	}
	if c := f.ticketClose(*f.link(k(2)).RefID); c.status != "resolved" {
		t.Fatalf("Zeile 2 nicht erledigt: %+v", c)
	}
	if c := f.ticketClose(*f.link(k(3)).RefID); c.status != "resolved" || c.archived { // archiviert erst der Tageslauf
		t.Fatalf("Zeile 3 nicht erledigt: %+v", c)
	}
	if n := f.queued(ids); n != 0 {
		var kinds []string
		rows, _ := f.sf.pool.Query(context.Background(), `SELECT module || ':' || kind FROM record_change_queue WHERE record_id = ANY($1::uuid[])`, ids)
		for rows.Next() {
			var s string
			_ = rows.Scan(&s)
			kinds = append(kinds, s)
		}
		rows.Close()
		t.Fatalf("%d Änderungshinweise beim rückwirkenden Anwenden: %v", n, kinds)
	}
	if n := f.outbox(); n != outbox {
		t.Fatalf("Warteliste %d → %d", outbox, n)
	}
}

func TestRetroNotInSource(t *testing.T) {
	f := newClosedFix(t)
	f.endRow(1, "A", "offen", nil)
	f.endRow(2, "B", "offen", nil)
	f.mustRun()
	l2 := f.link(k(2))
	f.drop(2)
	r := f.retro(false)
	if r.Retro.NotInSource != 1 || r.Retro.Kept != 1 {
		t.Fatalf("Ergebnis: %+v", r.Retro)
	}
	_, title, _, _, status := f.rec(k(2))
	if title != f.title("B") || status != "open" {
		t.Fatalf("Datensatz geändert: %q %q", title, status)
	}
	if l := f.link(k(2)); l.SeenMark != l2.SeenMark || *l.RefID != *l2.RefID || l.LastError != l2.LastError {
		t.Fatalf("Verknüpfung geändert: %+v → %+v", l2, l)
	}
}

func TestRetroRereadsUnchangedRows(t *testing.T) {
	f := newClosedFix(t)
	f.endRow(1, "A", "offen", nil)
	f.mustRun()
	end := time.Date(2026, 11, 21, 9, 30, 0, 0, time.UTC)
	// Wert ändert sich, die Änderungsmarke nicht (z. B. „Beendet am“ neu zugeordnet).
	f.quiet(1, "Ende", end)
	if r := f.mustRun(); r.Changed != 0 {
		t.Fatalf("normaler Lauf hat die unveränderte Zeile abgeglichen: %+v", r)
	}
	id, _, _, _, _ := f.rec(k(1))
	if c := f.ticketClose(id); c.resolvedAt != nil {
		t.Fatalf("schon abgeschlossen: %+v", c)
	}
	r := f.retro(false)
	if r.Retro.Closed != 1 || r.Retro.Kept != 1 {
		t.Fatalf("Ergebnis: %+v", r.Retro)
	}
	if c := f.ticketClose(id); c.status != "resolved" || !sameInstant(c.resolvedAt, end) {
		t.Fatalf("nicht mit dem Fremddatum abgeschlossen: %+v", c)
	}
}

func TestRetroWritesRunProtocol(t *testing.T) {
	f := newClosedFix(t)
	f.endRow(1, "A", "offen", nil)
	f.endRow(2, "B", "offen", nil)
	f.mustRun()
	f.quiet(1, "Ende", time.Date(2026, 11, 22, 7, 0, 0, 0, time.UTC))
	runs := f.runsCount()
	f.retro(true)
	if n := f.runsCount(); n != runs {
		t.Fatalf("Vorschau im Protokoll (%d → %d)", runs, n)
	}
	r := f.retro(false)
	if r.ID == "" {
		t.Fatal("kein Protokolleintrag")
	}
	var dir string
	var changed, failed int
	var errs string
	must(t, f.sf.pool.QueryRow(context.Background(), `SELECT direction, n_changed, n_failed, errors::text, finished_at IS NOT NULL
		FROM sync_runs WHERE id = $1`, r.ID).Scan(&dir, &changed, &failed, &errs, new(bool)))
	if dir != DirRetro || changed != 1 || failed != 0 {
		t.Fatalf("Protokoll: %s, geändert %d, fehlgeschlagen %d", dir, changed, failed)
	}
	if !strings.Contains(errs, RetroSummaryField) || !strings.Contains(errs, "2 bleiben") || !strings.Contains(errs, "1 bekommen ein Beendigungsdatum") {
		t.Fatalf("Zusammenfassung fehlt: %s", errs)
	}
	runsList, err := f.s.ListRuns(context.Background(), f.p.ID, 5)
	must(t, err)
	if runsList[0].Direction != DirRetro {
		t.Fatalf("neuester Lauf: %+v", runsList[0])
	}
}

// Läuft das Profil gerade (Sperre gehalten), geschieht nichts – kein Eintrag.
func TestRetroSkipsWhenBusy(t *testing.T) {
	f := newClosedFix(t)
	f.endRow(1, "A", "offen", nil)
	f.mustRun()
	runs := f.runsCount()
	release, why, err := f.in.profileLock(context.Background(), f.p.ID)
	must(t, err)
	if why != "" {
		t.Fatalf("Sperre: %s", why)
	}
	defer release()
	r, err := f.in.Retro(context.Background(), f.p, f.maps, f.ff, f.d, false, nil)
	must(t, err)
	if r.SkippedReason != SkippedBusy || f.runsCount() != runs {
		t.Fatalf("Lauf trotz Sperre: %+v", r)
	}
}

// Störung → Ticket mit Kommentar und Maßnahme: keine Änderungshinweise, auch
// nicht aus dem Kommentar-Auslöser der Tickets (Review Focus 4).
func TestRetroFaultToTicketSilentComments(t *testing.T) {
	f := newInFix(t, fixOpt{target: RefFault, info: ruleInfo(), maps: retroRuleMaps()})
	ctx := context.Background()
	f.p.RowRules = []TargetRule{{Kind: RefTicket, Rule: ruleIn("Art", "T")}}
	f.p.RowDefault = RefFault
	must(t, f.s.SaveProfile(ctx, f.p, systemUser))
	f.reload()
	f.cleanupMoved()
	f.artRow(1, "S")
	f.artRow(2, "S")
	if r := f.mustRun(); r.New != 2 {
		t.Fatalf("erster Lauf: %+v", r)
	}
	old := *f.link(k(1)).RefID
	tx, err := f.sf.pool.Begin(ctx)
	must(t, err)
	_, err = tx.Exec(ctx, `SET LOCAL pdh.sync_origin = '1'`)
	must(t, err)
	_, err = tx.Exec(ctx, `INSERT INTO fault_comments (fault_id, user_id, text) VALUES ($1::uuid, $2::uuid, 'Lager prüfen')`, old, systemUser)
	must(t, err)
	_, err = tx.Exec(ctx, `INSERT INTO fault_actions (fault_id, description, created_by) VALUES ($1::uuid, 'Lager getauscht', $2::uuid)`, old, systemUser)
	must(t, err)
	must(t, tx.Commit(ctx))
	f.ff.set(1, "Art", "T")
	ids := f.refIDs()
	f.clearQueue(ids)
	outbox := f.outbox()

	r := f.retro(false)
	if r.Retro.To[RefTicket] != 1 || r.Retro.Kept != 1 || len(r.Retro.Blocked) != 0 {
		t.Fatalf("Ergebnis: %+v", r.Retro)
	}
	l := f.link(k(1))
	if l.RefType != RefTicket || *l.RefID == old {
		t.Fatalf("Verknüpfung: %+v", l)
	}
	if n := f.count(`SELECT count(*) FROM ticket_comments WHERE ticket_id = $1::uuid AND text = 'Lager prüfen'`, *l.RefID); n != 1 {
		t.Fatalf("Kommentar nicht mitgezogen: %d", n)
	}
	if n := f.count(`SELECT count(*) FROM ticket_actions WHERE ticket_id = $1::uuid AND description = 'Lager getauscht'`, *l.RefID); n != 1 {
		t.Fatalf("Maßnahme nicht mitgezogen: %d", n)
	}
	all := append(ids, *l.RefID)
	if n := f.queued(all); n != 0 {
		t.Fatalf("%d Änderungshinweise (auch Kommentare zählen)", n)
	}
	if n := f.count(`SELECT count(*) FROM record_change_queue WHERE record_id = ANY($1::uuid[]) AND kind = 'comment'`, all); n != 0 {
		t.Fatalf("%d Kommentar-Hinweise", n)
	}
	if n := f.outbox(); n != outbox {
		t.Fatalf("Warteliste %d → %d", outbox, n)
	}
}

// Eine abgebrochene Vorschau gilt nicht als vollständig.
func TestRetroPreviewIncomplete(t *testing.T) {
	f := newClosedFix(t)
	for nr := int64(1); nr <= 3; nr++ {
		f.endRow(nr, fmt.Sprintf("V%d", nr), "offen", nil)
	}
	f.mustRun()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r, err := f.in.Retro(ctx, f.p, f.maps, f.ff, f.d, true, func(done, total int) {
		if done == 1 {
			cancel()
		}
	})
	if !errors.Is(err, ErrRetroIncomplete) {
		t.Fatalf("abgebrochene Vorschau: %v (%+v)", err, r)
	}
}

// Exclusive belegt nur seine Verbindung: der Takt überspringt sie, die übrigen
// Verbindungen gleichen weiter ab, „Jetzt abgleichen“ meldet besetzt.
func TestRunnerExclusiveKeepsOtherConnections(t *testing.T) {
	a := newInFix(t, fixOpt{})
	a.row(1, "eins", "hoch", "offen")
	a.armed()
	b := newInFix(t, fixOpt{})
	b.row(1, "zwei", "hoch", "offen")
	b.armed()
	rf := newRunFix(t, nil, a, b)
	ctx := context.Background()
	entered, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		done <- rf.r.Exclusive(ctx, a.p.ConnectionID, func(context.Context) error {
			close(entered)
			<-release
			return nil
		})
	}()
	<-entered
	passed := make(chan struct{})
	go func() { rf.in(); close(passed) }()
	select {
	case <-passed:
	case <-time.After(10 * time.Second):
		close(release)
		t.Fatal("Takt hängt, solange Exclusive läuft")
	}
	if n := len(b.runs(DirIn)); n != 1 {
		t.Fatalf("andere Verbindung: %d Läufe, erwartet 1", n)
	}
	if n := len(a.runs(DirIn)); n != 0 {
		t.Fatalf("belegte Verbindung lief: %d", n)
	}
	if _, err := rf.r.RunNow(ctx, a.p.ID); !errors.Is(err, ErrRetroBusy) {
		t.Fatalf("RunNow während Exclusive: %v", err)
	}
	close(release)
	must(t, <-done)
	a.dueNow()
	rf.in()
	if n := len(a.runs(DirIn)); n != 1 {
		t.Fatalf("nach Exclusive: %d Läufe", n)
	}
}

// Schlusskorrektur A1: zwei Aufträge „Auf alle bisherigen Importe anwenden“
// auf zwei Verbindungen belegen nicht beide Plätze des Taktgebers – eine dritte
// Verbindung gleicht weiter ab, die Warteliste läuft.
func TestRunnerTwoExclusivesKeepOthersRunning(t *testing.T) {
	a := newInFix(t, fixOpt{})
	b := newInFix(t, fixOpt{})
	c := newOutFix(t, fixOpt{})
	id := c.synced(1, "weg", "hoch", "offen")
	c.userUpdate(id, `title = $2`, c.title("neu"))
	c.row(2, "dazu", "hoch", "offen")
	c.armed()
	rf := newRunFix(t, c.out, c.inFix, a, b)
	ctx := context.Background()
	before := len(c.runs(DirIn))
	release := make(chan struct{})
	entered := make(chan string, 2)
	done := make(chan error, 2)
	for _, f := range []*inFix{a, b} {
		go func() {
			done <- rf.r.Exclusive(ctx, f.p.ConnectionID, func(context.Context) error {
				entered <- f.p.ConnectionID
				<-release
				return nil
			})
		}()
	}
	defer func() {
		close(release)
		for i := 0; i < 2; i++ {
			if err := <-done; err != nil {
				t.Errorf("Exclusive: %v", err)
			}
		}
	}()
	<-entered
	time.Sleep(300 * time.Millisecond) // der zweite Auftrag hätte Zeit, einen Platz zu nehmen
	passed := make(chan struct{})
	go func() { rf.in(); rf.out(); close(passed) }()
	select {
	case <-passed:
	case <-time.After(10 * time.Second):
		t.Fatal("Takt hängt, solange zwei Aufträge laufen")
	}
	if n := len(c.runs(DirIn)); n != before+1 {
		t.Fatalf("dritte Verbindung: %d Läufe, erwartet %d", n, before+1)
	}
	if n := len(c.openItems()); n != 0 {
		t.Fatalf("Warteliste: %d offen, erwartet 0", n)
	}
}

// Zusatzrunde (Codex): RetroWithLookups nutzt genau die übergebenen
// Nachschlagetabellen. Wird die Einrichtung nach der Prüfung geändert (hier:
// eine Nachschlagetabelle, die mit der Attrappe nicht lesbar ist), wirkt das
// nicht auf den laufenden Auftrag; Retro ohne Übergabe lädt sie neu.
func TestRetroUsesPassedLookups(t *testing.T) {
	f := newInFix(t, fixOpt{})
	f.row(1, "eins", "hoch", "offen")
	f.mustRun()
	ctx := context.Background()
	checked, err := f.s.Lookups(ctx, f.p.ID)
	must(t, err)
	// Änderung nach der Prüfung des Fingerabdrucks
	must(t, f.s.ReplaceLookups(ctx, f.p.ID, []Lookup{{ForeignColumn: "Nr", Schema: "dbo", Table: "Gibtsnicht", KeyColumn: "Nr", TextColumn: "Text"}}))
	if _, err := f.in.Retro(ctx, f.p, f.maps, f.ff, f.d, true, nil); err == nil {
		t.Fatal("Retro ohne Übergabe hat die geänderten Nachschlagetabellen nicht neu geladen")
	}
	r, err := f.in.RetroWithLookups(ctx, f.p, f.maps, checked, f.ff, f.d, true, nil)
	if err != nil || r.SkippedReason != "" || r.Retro == nil {
		t.Fatalf("mit übergebenen Nachschlagetabellen: %v %+v", err, r)
	}
}
