package extsync

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

// Kommentare kommen bei jedem echten Lauf zu allen verknüpften Vorgängen herein
// (0.82.174) – auch ohne Änderung an der Meldung.

var cmtAt = time.Date(2026, 11, 20, 8, 0, 0, 0, time.UTC)

func (f *cmtFix) comments(id string) int {
	return f.count(`SELECT count(*) FROM ticket_comments WHERE ticket_id = $1::uuid`, id)
}

func TestCommentOnUnchangedRecordArrives(t *testing.T) {
	f := newCommentFix(t, RefTicket, stdCommentRules)
	id := f.recID()
	f.comment(1, 1, "Nachtrag", "Meier", "", cmtAt)
	f.comment(2, 1, "Lager getauscht", "Meier", "M", cmtAt)
	f.comment(3, 1, "Welle gebrochen", "Meier", "U", cmtAt)
	// Die Meldung selbst ist unverändert, die Fortschrittsmarke bleibt stehen.
	run := f.mustRun()
	if n := f.comments(id); n != 1 {
		t.Fatalf("%d Kommentare, erwartet 1", n)
	}
	if n := f.count(`SELECT count(*) FROM ticket_actions WHERE ticket_id = $1::uuid AND description = 'Meier: Lager getauscht'`, id); n != 1 {
		t.Errorf("Maßnahme nach Regel: %d, erwartet 1", n)
	}
	if got := f.rootCause(id); !strings.HasSuffix(got, ": Welle gebrochen") {
		t.Errorf("Ursache nach Regel: %q", got)
	}
	if got := hintText(run); !strings.Contains(got, "3 Kommentar(e) aus dem Fremdsystem übernommen") {
		t.Errorf("Hinweise: %q", got)
	}
	// Auch Änderungen an einem alten Kommentar werden nachgezogen.
	f.setComment(1, "Text", "Nachtrag berichtigt")
	f.mustRun()
	if n := f.count(`SELECT count(*) FROM ticket_comments WHERE ticket_id = $1::uuid AND text = 'Meier: Nachtrag berichtigt'`, id); n != 1 {
		t.Error("geänderter Kommentar nicht nachgezogen")
	}
}

func TestCommentPassClosedAndArchived(t *testing.T) {
	f := newCommentFix(t, RefTicket, nil)
	id := f.recID()
	f.pdhUpdate(id, `status = 'closed', archived_at = now()`)
	f.clearQueue([]string{id})
	f.comment(1, 1, "Nach Abschluss", "Meier", "", time.Now().UTC().Add(time.Minute))
	f.mustRun()
	if n := f.comments(id); n != 1 {
		t.Fatalf("%d Kommentare am erledigten, archivierten Vorgang, erwartet 1", n)
	}
	// Ein wirklich neuer Kommentar meldet sich wie ein interner.
	if n := f.count(`SELECT count(*) FROM record_change_queue WHERE record_id = $1::uuid AND kind = 'comment'`, id); n != 1 {
		t.Errorf("%d Änderungshinweise, erwartet 1", n)
	}
	if n := f.count(`SELECT count(*) FROM tickets WHERE id = $1::uuid AND archived_at IS NOT NULL AND status = 'closed'`, id); n != 1 {
		t.Error("Kommentar hat den Vorgang aus dem Archiv geholt")
	}
	if n := f.outbox(); n != 0 {
		t.Errorf("%d Einträge in der Warteliste", n)
	}
}

func TestCommentPassDryRunWritesNothing(t *testing.T) {
	f := newCommentFix(t, RefTicket, nil)
	f.comment(1, 1, "Nachtrag", "Meier", "", cmtAt)
	f.run(RunOptions{Dry: true})
	if n := f.comments(f.recID()); n != 0 {
		t.Errorf("Trockenlauf hat %d Kommentare geschrieben", n)
	}
}

// Stapel: eine Abfrage in die Kommentartabelle je Stapel Verknüpfungen, nie eine
// je Meldung. Ein Fehler hält den Lauf nicht an.
func TestCommentPassBatchesAndErrors(t *testing.T) {
	f := newCommentFix(t, RefTicket, nil)
	for nr := int64(2); nr <= 5; nr++ {
		f.row(nr, "Pumpe", "hoch", "offen")
	}
	f.mustRun()
	old := commentLinkBatch
	commentLinkBatch = 2
	defer func() { commentLinkBatch = old }()
	for nr := int64(1); nr <= 5; nr++ {
		f.comment(nr, nr, "Nachtrag", "Meier", "", cmtAt)
	}
	before := f.ff.queryCount()
	f.mustRun()
	// eine Seite Meldungen (leer) und drei Stapel Kommentare
	if got := f.ff.queryCount() - before; got > 4 {
		t.Errorf("%d Abfragen ins Fremdsystem, erwartet höchstens 4", got)
	}
	if n := f.count(`SELECT count(*) FROM sync_comment_imports i JOIN sync_links l ON l.id = i.link_id WHERE l.profile_id = $1`, f.p.ID); n != 5 {
		t.Errorf("%d Kommentare übernommen, erwartet 5", n)
	}
	f.p.CommentTable.Table = "GibtEsNicht"
	run := f.mustRun()
	if got := hintText(run); !strings.Contains(got, "Kommentartabelle nicht lesbar") {
		t.Errorf("Hinweise: %q", got)
	}
}

// Wer eine Kommentartabelle an ein laufendes Profil hängt (oder sie umstellt),
// bekommt die alten Kommentare still; neue melden sich.
func TestCommentTableChangeSetsSilentCutoff(t *testing.T) {
	f := newCommentFix(t, RefTicket, nil)
	ctx := context.Background()
	id := f.recID()
	_, err := f.sf.pool.Exec(ctx, `UPDATE sync_profiles SET notify_from = now() - interval '30 days', comments_from = NULL WHERE id = $1`, f.p.ID)
	must(t, err)
	f.reload()
	ct := *f.p.CommentTable
	// Nur Regeln ändern verschiebt nichts.
	f.p.CommentRules = stdCommentRules
	must(t, f.s.SaveProfile(ctx, f.p, systemUser))
	f.reload()
	if f.p.CommentsFrom != nil {
		t.Fatalf("Regeländerung setzt CommentsFrom: %v", f.p.CommentsFrom)
	}
	f.p.CommentTable = nil
	must(t, f.s.SaveProfile(ctx, f.p, systemUser))
	f.p.CommentTable = &ct
	f.p.CommentRules = nil
	must(t, f.s.SaveProfile(ctx, f.p, systemUser))
	f.reload()
	if f.p.CommentsFrom == nil || time.Since(*f.p.CommentsFrom) > time.Minute {
		t.Fatalf("CommentsFrom nach neuer Kommentartabelle: %v", f.p.CommentsFrom)
	}
	f.clearQueue([]string{id})
	f.comment(1, 1, "Vor zwei Tagen", "Meier", "", time.Now().UTC().Add(-48*time.Hour))
	f.mustRun()
	if n := f.comments(id); n != 1 {
		t.Fatalf("%d Kommentare, erwartet 1", n)
	}
	if n := f.count(`SELECT count(*) FROM record_change_queue WHERE record_id = $1::uuid AND kind = 'comment'`, id); n != 0 {
		t.Errorf("%d Hinweise beim Nachholen", n)
	}
	f.comment(2, 1, "Jetzt neu", "Meier", "", time.Now().UTC().Add(time.Minute))
	f.mustRun()
	if n := f.count(`SELECT count(*) FROM record_change_queue WHERE record_id = $1::uuid AND kind = 'comment'`, id); n != 1 {
		t.Errorf("%d Hinweise für den neuen Kommentar, erwartet 1", n)
	}
}

// Übernommene Einträge wie interne: erkannter Benutzer als Verfasser, sonst
// Systembenutzer mit Namen im Text; Herkunft „sync“.
func TestImportedEntriesAuthorAndOrigin(t *testing.T) {
	f := newCommentFix(t, RefFault, stdCommentRules)
	uid, name := f.knownUser()
	f.t.Cleanup(func() {
		_, _ = f.sf.pool.Exec(context.Background(), `DELETE FROM fault_comments WHERE user_id = $1::uuid`, uid)
	})
	id := f.recID()
	f.comment(1, 1, "Von Hand", name, "", cmtAt)
	f.comment(2, 1, "Fremd", "Fremder Name", "", cmtAt)
	f.comment(3, 1, "Getauscht", name, "M", cmtAt)
	f.mustRun()
	q := `SELECT count(*) FROM fault_comments WHERE fault_id = $1::uuid AND user_id = $2::uuid AND text = $3 AND origin = 'sync'`
	if f.count(q, id, uid, "Von Hand") != 1 {
		t.Error("Kommentar des erkannten Benutzers: Verfasser, Text oder Herkunft falsch")
	}
	if f.count(q, id, systemUser, "Fremder Name: Fremd") != 1 {
		t.Error("Kommentar eines Unbekannten: Verfasser, Text oder Herkunft falsch")
	}
	if f.count(`SELECT count(*) FROM fault_actions WHERE fault_id = $1::uuid AND created_by = $2::uuid AND origin = 'sync'`, id, uid) != 1 {
		t.Error("Maßnahme: Verfasser oder Herkunft falsch")
	}
	f.setComment(1, "Text", "Von Hand berichtigt")
	f.setComment(2, "Text", "Fremd berichtigt")
	f.mustRun()
	if f.count(q, id, uid, "Von Hand berichtigt") != 1 || f.count(q, id, systemUser, "Fremder Name: Fremd berichtigt") != 1 {
		t.Error("Änderung: Verfasser oder Vorsatz verloren")
	}
}

// Migration 295: scharfe Profile holen die ältere Geschichte still nach, und
// schon übernommene Einträge bekommen die Herkunft „sync“.
func TestMigration295(t *testing.T) {
	f := newCommentFix(t, RefTicket, stdCommentRules)
	ctx := context.Background()
	id := f.recID()
	f.comment(1, 1, "Hinweis", "Meier", "", cmtAt)
	f.comment(2, 1, "Getauscht", "Meier", "M", cmtAt)
	f.mustRun()
	for _, sql := range []string{
		`UPDATE sync_profiles SET notify_from = now() - interval '30 days', comments_from = now() - interval '20 days' WHERE id = '` + f.p.ID + `'`,
		`UPDATE ticket_comments SET origin = NULL WHERE ticket_id = '` + id + `'`,
		`UPDATE ticket_actions SET origin = NULL WHERE ticket_id = '` + id + `'`,
	} {
		_, err := f.sf.pool.Exec(ctx, sql)
		must(t, err)
	}
	mig, err := os.ReadFile("../../../migrations/295_extsync_comments_all.up.sql")
	must(t, err)
	_, err = f.sf.pool.Exec(ctx, string(mig))
	must(t, err)
	f.reload()
	if f.p.CommentsFrom == nil || time.Since(*f.p.CommentsFrom) > time.Minute {
		t.Errorf("CommentsFrom: %v", f.p.CommentsFrom)
	}
	for _, table := range []string{"ticket_comments", "ticket_actions"} {
		if n := f.count(`SELECT count(*) FROM `+table+` WHERE ticket_id = $1::uuid AND origin = 'sync'`, id); n != 1 {
			t.Errorf("%s: %d mit Herkunft sync, erwartet 1", table, n)
		}
	}
}

func hintText(run *Run) string {
	var out []string
	for _, e := range run.Errors {
		out = append(out, e.Message)
	}
	return strings.Join(out, "\n")
}

// Nur lesen: ohne „Schreiben erlaubt“ lässt sich die Kommentartabelle speichern,
// die Kommentare kommen herein, und nichts geht hinaus – auch nicht, wenn das
// Schreiben später eingeschaltet wird, ohne den Schritt neu zu speichern.
func TestReadOnlyCommentTable(t *testing.T) {
	f := newOutFix(t, fixOpt{})
	id := f.synced(1, "Rund", "hoch", "offen")
	info := kommentareInfo()
	ct := *stdCommentTable
	ct.ReadOnly = true
	f.withComments(&ct, info)
	f.reload()
	if f.p.CommentTable == nil || !f.p.CommentTable.ReadOnly {
		t.Fatalf("ReadOnly nicht gespeichert: %+v", f.p.CommentTable)
	}
	if f.p.EffectiveCommentTable() != nil {
		t.Error("nur lesbare Kommentartabelle gilt beim Schreiben")
	}
	if NeedsWriteTest(nil, f.p) {
		t.Error("Schreibversuch für reines Lesen verlangt")
	}
	meldung, err := f.ff.Describe(context.Background(), f.p.SourceSchema, f.p.SourceTable)
	must(t, err)
	if errs := CheckCommentTable(meldung, info, f.p, false); len(errs) != 0 {
		t.Errorf("Prüfung ohne Schreibrecht: %+v", errs)
	}
	writing := *f.p
	writing.CommentTable = stdCommentTable
	if errs := CheckCommentTable(meldung, info, &writing, false); len(errs) == 0 {
		t.Error("schreibende Kommentartabelle ohne Schreibrecht angenommen")
	}
	f.p.Feedback = &Feedback{Actions: true}
	if errs := CheckFeedback(meldung, f.p, nil, true); len(errs) == 0 {
		t.Error("Maßnahmen zurückmelden mit nur lesbarer Kommentartabelle angenommen")
	}
	f.p.Feedback = nil

	f.addComment(id, f.testUser(), "Nur im PDH", cmtAt)
	f.processAll(true)
	if rows := f.ff.childRows("dbo", "MeldungKommentare"); len(rows) != 0 {
		t.Fatalf("ins Fremdsystem geschrieben: %+v", rows)
	}
	if n := len(f.openItems()); n != 0 {
		t.Errorf("%d Einträge bleiben in der Warteliste", n)
	}
	f.ff.mu.Lock()
	c := f.ff.children[fakeTableName(info)]
	c.rows = append(c.rows, map[string]any{"MeldungNr": "1", "Text": "Fremd geprüft", "Verfasser": "Meier", "Zeit": cmtAt})
	f.ff.mu.Unlock()
	f.mustRun()
	if n := f.count(`SELECT count(*) FROM ticket_comments WHERE ticket_id = $1::uuid AND text = 'Meier: Fremd geprüft'`, id); n != 1 {
		t.Errorf("fremder Kommentar: %d, erwartet 1", n)
	}
}

// Ist „Schreiben erlaubt“ aus und die Kommentartabelle nur zum Lesen
// gespeichert, stauen sich PDH-Kommentare nicht in der Warteliste.
func TestRunnerReadOnlyDropsCommentJobs(t *testing.T) {
	f := newOutFix(t, fixOpt{})
	id := f.synced(1, "nurlesen", "hoch", "offen")
	ct := *stdCommentTable
	ct.ReadOnly = true
	f.withComments(&ct, kommentareInfo())
	f.addComment(id, f.testUser(), "Nur im PDH", cmtAt)
	f.userUpdate(id, `title = $2`, f.title("neu"))
	f.armed()
	rf := newRunFix(t, f.out, f.inFix)
	rf.r.c.Conn = func(context.Context, string) (string, map[string]string, error) {
		return "attrappe", map[string]string{"allow_write": "false"}, nil
	}
	rf.out()
	items := f.openItems()
	if len(items) != 1 || items[0].Kind == KindComment {
		t.Fatalf("Warteliste: %+v, erwartet nur die Titeländerung", items)
	}
}
