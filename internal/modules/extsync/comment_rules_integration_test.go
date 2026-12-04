package extsync

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"pdh/internal/modules/tickets"
)

// Kommentare als Kommentar, Maßnahme oder Ursache (0.82.101, Entwurf Abschnitt 7,
// Festlegung 11) – gegen die Labor-Datenbank mit der Attrappe des Fremdsystems.

func artKommentarInfo() *TableInfo {
	info := kommentarInfo(true)
	info.Columns = append(info.Columns, Column{Name: "Art", Type: "nvarchar", Nullable: true})
	return info
}

type cmtFix struct {
	*inFix
	child *TableInfo
}

// newCommentFix: Profil mit Kommentartabelle dbo.MeldungKommentare (Spalte Art)
// und den Regeln; eine Meldung Nr 1 ist schon übernommen.
func newCommentFix(t *testing.T, target string, rules []CommentRule) *cmtFix {
	t.Helper()
	f := newInFix(t, fixOpt{target: target})
	child := artKommentarInfo()
	f.ff.addChild(child)
	f.p.CommentTable = kommentarTabelle()
	f.p.CommentRules = rules
	must(t, f.s.SaveProfile(context.Background(), f.p, systemUser))
	f.reload()
	cf := &cmtFix{inFix: f, child: child}
	f.row(1, "Pumpe", "hoch", "offen")
	f.mustRun()
	return cf
}

// comment legt eine Kommentarzeile im Fremdsystem an (Id = Schlüssel).
func (f *cmtFix) comment(id, nr int64, text, author, art string, at time.Time) {
	f.ff.mu.Lock()
	defer f.ff.mu.Unlock()
	row := map[string]any{"Id": id, "MeldungNr": nr, "Text": text, "Verfasser": author, "Art": nil, "Zeit": nil}
	if art != "" {
		row["Art"] = art
	}
	if !at.IsZero() {
		row["Zeit"] = at
	}
	c := f.ff.children[fakeTableName(f.child)]
	c.rows = append(c.rows, row)
}

// setComment ändert eine Spalte einer Kommentarzeile.
func (f *cmtFix) setComment(id int64, col string, v any) {
	f.ff.mu.Lock()
	defer f.ff.mu.Unlock()
	for _, r := range f.ff.children[fakeTableName(f.child)].rows {
		if r["Id"] == id {
			r[col] = v
		}
	}
}

// again: Lauf über alle Zeilen (Kommentare kommen je gelesener Seite).
func (f *cmtFix) again() *Run {
	f.t.Helper()
	f.p.Cursor = ""
	return f.mustRun()
}

func (f *cmtFix) recID() string {
	f.t.Helper()
	l := f.link(k(1))
	if l.RefID == nil {
		f.t.Fatal("Meldung 1 ohne Datensatz")
	}
	return *l.RefID
}

func (f *cmtFix) rootCause(id string) string {
	f.t.Helper()
	tbl := map[string]string{RefTicket: "tickets", RefFault: "faults"}[f.target]
	var v string
	must(f.t, f.sf.pool.QueryRow(context.Background(), `SELECT COALESCE(root_cause, '') FROM `+tbl+` WHERE id = $1::uuid`, id).Scan(&v))
	return v
}

// knownUser legt einen aktiven Benutzer an, den FindReporter am vollen Namen erkennt.
func (f *cmtFix) knownUser() (id, name string) {
	f.t.Helper()
	last := "Weber" + f.tag
	must(f.t, f.sf.pool.QueryRow(context.Background(), `INSERT INTO users (username, email, password_hash, first_name, last_name)
		VALUES ('extsync-cmt-' || $1, 'extsync-cmt-' || $1 || '@example.invalid', 'x', 'Hans', $2) RETURNING id::text`,
		f.tag, last).Scan(&id))
	f.t.Cleanup(func() {
		c := context.Background()
		_, _ = f.sf.pool.Exec(c, `DELETE FROM fault_actions WHERE created_by = $1::uuid`, id)
		_, _ = f.sf.pool.Exec(c, `DELETE FROM ticket_actions WHERE created_by = $1::uuid`, id)
		_, _ = f.sf.pool.Exec(c, `DELETE FROM users WHERE id = $1::uuid`, id)
	})
	return id, "Hans " + last
}

var stdCommentRules = []CommentRule{artRule(CommentToAction, "M"), artRule(CommentToCause, "U")}

func TestImportCommentAsAction(t *testing.T) {
	f := newCommentFix(t, RefFault, stdCommentRules)
	uid, name := f.knownUser()
	at := time.Date(2026, 11, 20, 8, 0, 0, 0, time.UTC)
	f.comment(1, 1, "Lager getauscht", name, "M", at)
	f.comment(2, 1, "Welle geprüft", "Fremder Name", "M", at.Add(time.Hour))
	f.comment(3, 1, "Bitte prüfen", "Meier", "", at)
	f.again()
	id := f.recID()
	var by, desc string
	var created time.Time
	must(t, f.sf.pool.QueryRow(context.Background(), `SELECT created_by::text, description, created_at FROM fault_actions
		WHERE fault_id = $1::uuid AND description = 'Lager getauscht'`, id).Scan(&by, &desc, &created))
	if by != uid || !created.Equal(at) {
		t.Errorf("Maßnahme des bekannten Verfassers: von %s um %v, erwartet %s um %v", by, created, uid, at)
	}
	if n := f.count(`SELECT count(*) FROM fault_actions WHERE fault_id = $1::uuid AND created_by = $2::uuid
		AND description = 'Fremder Name: Welle geprüft' AND created_at = $3`, id, systemUser, at.Add(time.Hour)); n != 1 {
		t.Errorf("Maßnahme des unbekannten Verfassers: %d, erwartet 1 mit Systembenutzer und Vorsatz", n)
	}
	if n := f.count(`SELECT count(*) FROM fault_comments WHERE fault_id = $1::uuid AND text = 'Meier: Bitte prüfen'`, id); n != 1 {
		t.Errorf("Kommentar ohne Regel: %d, erwartet 1", n)
	}
	if n := f.count(`SELECT count(*) FROM fault_comments WHERE fault_id = $1::uuid`, id); n != 1 {
		t.Errorf("%d Kommentare, erwartet 1 (Maßnahmen sind keine Kommentare)", n)
	}
	if n := f.count(`SELECT count(*) FROM sync_comment_imports WHERE link_id = $1::uuid AND target = 'action' AND comment_id IS NOT NULL`, f.link(k(1)).ID); n != 2 {
		t.Errorf("%d vermerkte Maßnahmen, erwartet 2", n)
	}
	// Keine Rückwirkung ins Fremdsystem: nichts in der Warteliste.
	if n := f.outbox(); n != 0 {
		t.Errorf("%d Einträge in der Warteliste", n)
	}
}

func TestImportCommentAsCause(t *testing.T) {
	f := newCommentFix(t, RefFault, stdCommentRules)
	id := f.recID()
	f.pdhUpdate(id, `root_cause = 'Lager defekt'`)
	t1 := time.Date(2026, 11, 20, 8, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 11, 21, 9, 30, 0, 0, time.UTC)
	// Später zuerst eingetragen: sortiert wird nach der Zeit.
	f.comment(2, 1, "Dichtung verschlissen", "Huber", "U", t2)
	f.comment(1, 1, "Welle gebrochen", "Meier", "U", t1)
	f.again()
	want := "Lager defekt\n\n" + CauseSeparator + "\n" +
		"Meier, " + t1.In(time.Local).Format("02.01.2006 15:04") + ": Welle gebrochen\n" +
		"Huber, " + t2.In(time.Local).Format("02.01.2006 15:04") + ": Dichtung verschlissen"
	if got := f.rootCause(id); got != want {
		t.Fatalf("Ursache:\n%q\nerwartet\n%q", got, want)
	}
	if n := f.count(`SELECT count(*) FROM sync_comment_imports WHERE link_id = $1::uuid AND target = 'cause' AND comment_id IS NULL`, f.link(k(1)).ID); n != 2 {
		t.Errorf("%d vermerkte Ursachen, erwartet 2 (ohne Kennung)", n)
	}
	if n := f.count(`SELECT count(*) FROM record_history WHERE ref_id = $1::uuid AND field_name = 'root_cause' AND message = $2`, id, noteCauseImported); n < 1 {
		t.Error("Ursache nicht im Verlauf")
	}
	// Der Abgleich der Felder sieht nur den Teil von Hand; eine zugeordnete Spalte
	// „Ursache“ ersetzt ihn und lässt die übernommenen Ursachen stehen.
	tg := f.in.Targets[RefFault]
	cur, err := tg.Read(context.Background(), id)
	must(t, err)
	if cur["root_cause"] != "Lager defekt" {
		t.Fatalf("Read liefert %q, erwartet nur den Teil von Hand", cur["root_cause"])
	}
	must(t, tg.Apply(context.Background(), id, map[string]string{"root_cause": "Lager neu"}, nil, systemUser))
	if got := f.rootCause(id); got != strings.Replace(want, "Lager defekt", "Lager neu", 1) {
		t.Fatalf("nach Apply: %q", got)
	}
	// Eine weitere Ursache später: der Teil von Hand bleibt davor.
	f.comment(3, 1, "Schmierung fehlt", "", "U", t2.Add(24*time.Hour))
	f.again()
	if got := f.rootCause(id); !strings.HasPrefix(got, "Lager neu\n\n"+CauseSeparator+"\n") ||
		!strings.HasSuffix(got, ": Schmierung fehlt") || strings.Count(got, "\n") != 5 {
		t.Fatalf("dritte Ursache: %q", got)
	}
}

func TestImportCommentOnceAllTargets(t *testing.T) {
	f := newCommentFix(t, RefTicket, stdCommentRules)
	at := time.Date(2026, 11, 20, 8, 0, 0, 0, time.UTC)
	f.comment(1, 1, "Hinweis", "Meier", "", at)
	f.comment(2, 1, "Getauscht", "Meier", "M", at)
	f.comment(3, 1, "Verschleiß", "Meier", "U", at)
	f.again()
	id := f.recID()
	cause := f.rootCause(id)
	counts := func() [3]int {
		return [3]int{
			f.count(`SELECT count(*) FROM ticket_comments WHERE ticket_id = $1::uuid`, id),
			f.count(`SELECT count(*) FROM ticket_actions WHERE ticket_id = $1::uuid`, id),
			f.count(`SELECT count(*) FROM sync_comment_imports WHERE link_id = $1::uuid`, f.link(k(1)).ID),
		}
	}
	first := counts()
	if first != [3]int{1, 1, 3} {
		t.Fatalf("erster Lauf: %v, erwartet Kommentar 1, Maßnahme 1, vermerkt 3", first)
	}
	f.again()
	f.again()
	if got := counts(); got != first {
		t.Fatalf("doppelt angelegt: %v → %v", first, got)
	}
	if got := f.rootCause(id); got != cause || strings.Count(got, "Verschleiß") != 1 {
		t.Fatalf("Ursache verändert: %q → %q", cause, got)
	}
}

func TestImportCommentTextChanged(t *testing.T) {
	f := newCommentFix(t, RefFault, stdCommentRules)
	at := time.Date(2026, 11, 20, 8, 0, 0, 0, time.UTC)
	f.comment(1, 1, "Bitte prüfen", "Meier", "", at)
	f.comment(2, 1, "Lager getauscht", "Meier", "M", at)
	f.comment(3, 1, "Welle gebrochen", "Meier", "U", at)
	f.again()
	id := f.recID()
	f.setComment(1, "Text", "Bitte heute prüfen")
	f.setComment(2, "Text", "Lager und Dichtung getauscht")
	f.setComment(3, "Text", "Welle verbogen")
	f.again()
	if n := f.count(`SELECT count(*) FROM fault_comments WHERE fault_id = $1::uuid`, id); n != 1 {
		t.Fatalf("%d Kommentare, erwartet 1 (geändert, nicht neu)", n)
	}
	if n := f.count(`SELECT count(*) FROM fault_comments WHERE fault_id = $1::uuid AND text = 'Meier: Bitte heute prüfen'`, id); n != 1 {
		t.Error("Kommentartext nicht nachgezogen")
	}
	if n := f.count(`SELECT count(*) FROM fault_actions WHERE fault_id = $1::uuid AND description = 'Meier: Lager und Dichtung getauscht'`, id); n != 1 {
		t.Error("Maßnahme nicht nachgezogen")
	}
	if got := f.rootCause(id); !strings.HasSuffix(got, ": Welle verbogen") || strings.Contains(got, "gebrochen") {
		t.Errorf("Ursache nicht nachgezogen: %q", got)
	}
	if n := f.count(`SELECT count(*) FROM record_history WHERE ref_id = $1::uuid AND message = $2`, id, noteCommentChanged); n != 3 {
		t.Errorf("%d Vermerke „%s“, erwartet 3", n, noteCommentChanged)
	}
	// Unverändert: kein weiterer Vermerk.
	f.again()
	if n := f.count(`SELECT count(*) FROM record_history WHERE ref_id = $1::uuid AND message = $2`, id, noteCommentChanged); n != 3 {
		t.Errorf("nach unverändertem Lauf %d Vermerke", n)
	}
}

func TestRetroMovesCommentTarget(t *testing.T) {
	// auch an einem automatisch archivierten Vorgang (0.82.104): er bleibt im Archiv
	for _, archived := range []bool{false, true} {
		t.Run(map[bool]string{false: "offen", true: "im Archiv"}[archived], func(t *testing.T) { retroMovesCommentTarget(t, archived) })
	}
}

func retroMovesCommentTarget(t *testing.T, archived bool) {
	f := newCommentFix(t, RefFault, nil)
	f.cleanupMoved()
	at := time.Date(2026, 11, 20, 8, 0, 0, 0, time.UTC)
	f.comment(1, 1, "Lager getauscht", "Meier", "M", at)
	f.comment(2, 1, "Welle gebrochen", "Huber", "U", at.Add(time.Hour))
	f.comment(3, 1, "Nur ein Hinweis", "Huber", "", at)
	f.again()
	id := f.recID()
	if n := f.count(`SELECT count(*) FROM fault_comments WHERE fault_id = $1::uuid`, id); n != 3 {
		t.Fatalf("ohne Regeln %d Kommentare, erwartet 3", n)
	}
	// Die Regel kommt erst jetzt: normale Läufe lassen die Kommentare, wo sie sind.
	f.p.CommentRules = stdCommentRules
	must(t, f.s.SaveProfile(context.Background(), f.p, systemUser))
	f.reload()
	f.again()
	if n := f.count(`SELECT count(*) FROM fault_actions WHERE fault_id = $1::uuid`, id); n != 0 {
		t.Fatalf("normaler Lauf hat %d Kommentare verschoben", n)
	}
	if archived {
		f.pdhUpdate(id, "status = 'resolved', resolved_at = now(), resolution = 'x'")
		f.nightArchive("fault", id)
		defer func() {
			if s := f.archState("fault", id); s.archivedAt == nil || s.archivedBy != systemUser {
				t.Errorf("nicht mehr im Archiv: %+v", s)
			}
		}()
	}
	f.clearQueue([]string{id})
	outbox := f.outbox()
	if r := f.retro(true); r.Retro.CommentsMoved != 2 {
		t.Fatalf("Vorschau: %d neu eingeordnet, erwartet 2", r.Retro.CommentsMoved)
	}
	if n := f.count(`SELECT count(*) FROM fault_actions WHERE fault_id = $1::uuid`, id); n != 0 {
		t.Fatal("Vorschau hat geschrieben")
	}
	r := f.retro(false)
	if r.Retro.CommentsMoved != 2 || !strings.Contains(r.Retro.Text(), "2 Kommentare neu eingeordnet") {
		t.Fatalf("rückwirkend: %+v / %s", r.Retro, r.Retro.Text())
	}
	if n := f.count(`SELECT count(*) FROM fault_comments WHERE fault_id = $1::uuid`, id); n != 1 {
		t.Errorf("%d Kommentare, erwartet 1", n)
	}
	if n := f.count(`SELECT count(*) FROM fault_actions WHERE fault_id = $1::uuid AND description = 'Meier: Lager getauscht' AND created_at = $2`, id, at); n != 1 {
		t.Errorf("Kommentar nicht zur Maßnahme verschoben (%d)", n)
	}
	if got := f.rootCause(id); !strings.HasSuffix(got, ": Welle gebrochen") {
		t.Errorf("Kommentar nicht zur Ursache verschoben: %q", got)
	}
	lid := f.link(k(1)).ID
	if n := f.count(`SELECT count(*) FROM sync_comment_imports WHERE link_id = $1::uuid AND target = 'action' AND comment_id IS NOT NULL`, lid); n != 1 {
		t.Error("Vermerk der Maßnahme fehlt")
	}
	if n := f.count(`SELECT count(*) FROM sync_comment_imports WHERE link_id = $1::uuid AND target = 'cause' AND comment_id IS NULL`, lid); n != 1 {
		t.Error("Vermerk der Ursache fehlt")
	}
	if n := f.queued([]string{id}); n != 0 {
		t.Errorf("%d Änderungshinweise beim rückwirkenden Anwenden", n)
	}
	if n := f.outbox(); n != outbox {
		t.Errorf("Warteliste %d → %d", outbox, n)
	}
	// Ein zweites Anwenden ändert nichts mehr.
	if r := f.retro(false); r.Retro.CommentsMoved != 0 {
		t.Errorf("zweites Anwenden: %d neu eingeordnet", r.Retro.CommentsMoved)
	}
}

func TestCommentForSetupIsHistory(t *testing.T) {
	f := newKindFix(t, "")
	child := artKommentarInfo()
	f.ff.addChild(child)
	f.p.CommentTable = kommentarTabelle()
	f.p.CommentRules = stdCommentRules
	must(t, f.s.SaveProfile(context.Background(), f.p, systemUser))
	f.reload()
	begin := time.Date(2026, 12, 1, 7, 0, 0, 0, time.UTC)
	f.put(1, "R", int64(7), int64(3), begin)
	f.mustRun()
	cf := &cmtFix{inFix: f.inFix, child: child}
	cf.comment(1, 1, "Werkzeug getauscht", "Meier", "M", begin)
	cf.comment(2, 1, "Falsches Werkzeug", "Meier", "U", begin)
	cf.comment(3, 1, "Hinweis", "Meier", "", begin)
	cf.again()
	l := f.link(k(1))
	if l.RefType != RefSetup || l.RefID == nil {
		t.Fatalf("Verknüpfung: %+v", l)
	}
	if n := f.count(`SELECT count(*) FROM record_history WHERE ref_type = 'setup' AND ref_id = $1::uuid AND field_name = 'comment'
		AND message LIKE 'Kommentar aus dem Fremdsystem: Meier: %'`, *l.RefID); n != 3 {
		t.Errorf("%d Verlaufseinträge, erwartet 3 (alles als Kommentar)", n)
	}
	if n := f.count(`SELECT count(*) FROM sync_comment_imports WHERE link_id = $1::uuid AND target = 'comment'`, l.ID); n != 3 {
		t.Errorf("%d Vermerke als Kommentar, erwartet 3", n)
	}
	// Geänderter Text ändert den Verlaufseintrag.
	cf.setComment(1, "Text", "Werkzeug neu")
	cf.again()
	if n := f.count(`SELECT count(*) FROM record_history WHERE ref_type = 'setup' AND ref_id = $1::uuid AND field_name = 'comment'
		AND new_value = 'Werkzeug neu'`, *l.RefID); n < 1 {
		t.Error("Verlaufseintrag nicht nachgezogen")
	}
}

// Fix-Runde 1: Was das PDH selbst ins Fremdsystem schreibt, kommt nicht als
// Kommentar „<Name>: <Text>“ zurück – auch gekürzt und auch ohne Schlüssel der
// Kommentartabelle (Prüfwert); ein fremder Kommentar daneben kommt herein.
func TestOutboundCommentNotReimported(t *testing.T) {
	f := newOutFix(t, fixOpt{})
	id := f.synced(1, "Rund", "hoch", "offen")
	info := kommentareInfo()
	info.Columns[2].MaxLen = 12 // Text: der Ausgang kürzt
	f.withComments(stdCommentTable, info)
	user := f.testUser()
	at := time.Date(2026, 11, 20, 8, 0, 0, 0, time.UTC)
	f.addComment(id, user, "Dichtung getauscht", at)
	f.addComment(id, user, "Kurz", at.Add(time.Minute))
	f.processAll(true)
	if rows := f.ff.childRows("dbo", "MeldungKommentare"); len(rows) != 2 || rows[0]["Verfasser"] != "Erika Muster" {
		t.Fatalf("hinausgeschrieben: %+v", rows)
	}
	f.ff.mu.Lock()
	c := f.ff.children[fakeTableName(info)]
	c.rows = append(c.rows, map[string]any{"MeldungNr": "1", "Text": "Fremd geprüft", "Verfasser": "Meier", "Zeit": at})
	f.ff.mu.Unlock()
	for i := 0; i < 2; i++ {
		f.p.Cursor = ""
		f.mustRun()
	}
	if n := f.count(`SELECT count(*) FROM ticket_comments WHERE ticket_id = $1::uuid`, id); n != 3 {
		t.Errorf("%d Kommentare, erwartet 3 (zwei eigene, einer fremd)", n)
	}
	if n := f.count(`SELECT count(*) FROM ticket_comments WHERE ticket_id = $1::uuid AND text LIKE 'Erika Muster:%'`, id); n != 0 {
		t.Errorf("%d eigene Kommentare kamen zurück", n)
	}
	if n := f.count(`SELECT count(*) FROM ticket_comments WHERE ticket_id = $1::uuid AND text = 'Meier: Fremd geprüft'`, id); n != 1 {
		t.Errorf("fremder Kommentar: %d, erwartet 1", n)
	}
}

// Fix-Runde 1: Kommentare von vor dem Stichtag (der erste Lauf nach dem Update
// bringt die ganze Geschichte) und ohne Zeit kommen still; neue melden sich.
func TestImportCommentOldIsSilent(t *testing.T) {
	f := newCommentFix(t, RefTicket, nil)
	id := f.recID()
	f.clearQueue([]string{id})
	cutoff := DayStart(time.Now(), time.UTC)
	f.p.NotifyFrom = &cutoff
	f.comment(1, 1, "Alt", "Meier", "", cutoff.Add(-48*time.Hour))
	f.comment(2, 1, "Ohne Zeit", "Meier", "", time.Time{})
	f.again()
	if n := f.count(`SELECT count(*) FROM ticket_comments WHERE ticket_id = $1::uuid`, id); n != 2 {
		t.Fatalf("%d Kommentare, erwartet 2", n)
	}
	if n := f.count(`SELECT count(*) FROM record_change_queue WHERE record_id = $1::uuid AND kind = 'comment'`, id); n != 0 {
		t.Errorf("%d Hinweise für alte Kommentare", n)
	}
	f.comment(3, 1, "Neu", "Meier", "", time.Now().UTC().Add(-time.Minute))
	f.again()
	if n := f.count(`SELECT count(*) FROM record_change_queue WHERE record_id = $1::uuid AND kind = 'comment'`, id); n != 1 {
		t.Errorf("neuer Kommentar: %d Hinweise, erwartet 1", n)
	}
	f.clearQueue([]string{id})
}

// Der Ticket-Kommentar-Auslöser kennt seit Migration 246 pdh.sync_silent
// (Review Focus 4): still eingefügt entsteht kein Änderungshinweis.
func TestTicketCommentSilent(t *testing.T) {
	f := newInFix(t, fixOpt{})
	f.row(1, "Stille", "hoch", "offen")
	f.mustRun()
	id := *f.link(k(1)).RefID
	ctx := context.Background()
	insert := func(silent bool, text string) {
		tx, err := f.sf.pool.Begin(ctx)
		must(t, err)
		defer tx.Rollback(ctx) //nolint:errcheck
		_, err = tx.Exec(ctx, `SET LOCAL pdh.sync_origin = '1'`)
		must(t, err)
		if silent {
			_, err = tx.Exec(ctx, `SET LOCAL pdh.sync_silent = '1'`)
			must(t, err)
		}
		_, err = tx.Exec(ctx, `INSERT INTO ticket_comments (ticket_id, user_id, text) VALUES ($1::uuid, $2::uuid, $3)`, id, systemUser, text)
		must(t, err)
		must(t, tx.Commit(ctx))
	}
	f.clearQueue([]string{id})
	insert(true, "still")
	if n := f.count(`SELECT count(*) FROM record_change_queue WHERE record_id = $1::uuid AND kind = 'comment'`, id); n != 0 {
		t.Fatalf("%d Hinweise trotz sync_silent", n)
	}
	insert(false, "laut")
	if n := f.count(`SELECT count(*) FROM record_change_queue WHERE record_id = $1::uuid AND kind = 'comment'`, id); n != 1 {
		t.Fatalf("ohne sync_silent %d Hinweise, erwartet 1", n)
	}
	f.clearQueue([]string{id})
	_, _ = f.sf.pool.Exec(ctx, `DELETE FROM ticket_comments WHERE ticket_id = $1::uuid`, id)
}

// Ende-zu-Ende gegen den Labor-SQL-Server (nur lesend): dbo.MeldungKommentare mit
// Spalte Art (Seed): M = Maßnahme, U = Ursache, sonst Kommentar.
func TestCommentRulesLab(t *testing.T) {
	db := openLab(t)
	sf := newStoreFixture(t)
	ctx := context.Background()
	d, err := DialectFor("mssql")
	must(t, err)
	p := &Profile{Name: fmt.Sprintf("extsync-lab-cmt-%d", time.Now().UnixNano()), ConnectionID: sf.connID, TargetType: RefTicket,
		SourceSchema: "dbo", SourceTable: "Meldungen", KeyColumns: []string{"MeldungNr"},
		ChangeColumn: "RV", ChangeKind: changeKindRowVersion, TimeZone: "UTC",
		CommentTable: &CommentTable{Schema: "dbo", Table: "MeldungKommentare", FKColumn: "MeldungNr", TextColumn: "Text",
			AuthorColumn: "Verfasser", TimeColumn: "Zeit"},
		CommentRules: stdCommentRules}
	must(t, sf.s.SaveProfile(ctx, p, systemUser))
	t.Cleanup(func() { cleanupProfileRecords(sf, p.ID) })
	must(t, sf.s.ReplaceMaps(ctx, p.ID, []FieldMap{
		{ForeignColumn: "Titel", PDHField: "title", Direction: DirIn, Position: 0},
		{ForeignColumn: "Prio", PDHField: "priority", Direction: DirIn, Translate: stdTranslatePrio, Position: 1},
	}))
	maps, err := sf.s.ListMaps(ctx, p.ID)
	must(t, err)
	p, err = sf.s.GetProfile(ctx, p.ID)
	must(t, err)
	if len(p.CommentRules) != 2 {
		t.Fatalf("Regeln nicht gespeichert: %+v", p.CommentRules)
	}
	in := &Inbound{Store: sf.s, SystemUser: systemUser, Location: time.UTC, Targets: map[string]Target{
		RefTicket: NewTicketTarget(sf.pool, tickets.NewService(tickets.NewRepository(sf.pool))),
	}}
	fr := NewSQLForeign(db, d, 30*time.Second)
	if _, _, err := in.Run(ctx, p, maps, fr, d, RunOptions{}); err != nil {
		t.Fatal(err)
	}
	// Zweiter Lauf über alle Zeilen: die Kommentare der jetzt verknüpften Meldungen.
	r, _, err := in.Run(ctx, p, maps, fr, d, RunOptions{})
	must(t, err)
	for _, e := range r.Errors {
		if e.Field == "comment" && !strings.Contains(e.Message, "übernommen") {
			t.Errorf("Hinweis: %s", e.Message)
		}
	}
	l, err := sf.s.LinkByKey(ctx, p.ID, `["1"]`)
	must(t, err)
	if l.RefID == nil {
		t.Fatal("Meldung 1 nicht verknüpft")
	}
	id := *l.RefID
	count := func(sql string, args ...any) int {
		var n int
		must(t, sf.pool.QueryRow(ctx, sql, args...).Scan(&n))
		return n
	}
	at := time.Date(2026, 11, 20, 8, 0, 0, 0, time.UTC)
	if n := count(`SELECT count(*) FROM ticket_actions WHERE ticket_id = $1::uuid AND description = 'Müller: Dichtring getauscht' AND created_at = $2`, id, at); n != 1 {
		t.Errorf("Maßnahme aus Art M: %d, erwartet 1", n)
	}
	var cause string
	must(t, sf.pool.QueryRow(ctx, `SELECT COALESCE(root_cause, '') FROM tickets WHERE id = $1::uuid`, id).Scan(&cause))
	if !strings.HasPrefix(cause, CauseSeparator+"\nHuber, ") || !strings.HasSuffix(cause, ": Dichtring verschlissen") {
		t.Errorf("Ursache aus Art U: %q", cause)
	}
	if n := count(`SELECT count(*) FROM ticket_comments WHERE ticket_id = $1::uuid AND text = 'Müller: Dichtung bestellt'`, id); n != 1 {
		t.Errorf("Kommentar ohne Art: %d, erwartet 1", n)
	}
	// Ein weiterer Lauf legt nichts doppelt an.
	if _, _, err := in.Run(ctx, p, maps, fr, d, RunOptions{}); err != nil {
		t.Fatal(err)
	}
	if n := count(`SELECT count(*) FROM ticket_actions WHERE ticket_id = $1::uuid`, id); n != 1 {
		t.Errorf("nach dem dritten Lauf %d Maßnahmen", n)
	}
	t.Cleanup(func() {
		_, _ = sf.pool.Exec(context.Background(), `DELETE FROM ticket_comments WHERE ticket_id IN (SELECT ref_id FROM sync_links WHERE profile_id = $1)`, p.ID)
	})
}

// Schlusskorrektur A2 (Migration 247): ein schon lange scharfes Profil
// (NotifyFrom vor Wochen) bekommt beim Update comments_from = jetzt – der erste
// Lauf bringt die Geschichte still, auch Kommentare von gestern.
func TestImportCommentSilentBeforeCommentsFrom(t *testing.T) {
	f := newCommentFix(t, RefTicket, nil)
	id := f.recID()
	f.clearQueue([]string{id})
	weeks := DayStart(time.Now(), time.UTC).Add(-21 * 24 * time.Hour)
	now := time.Now().UTC().Truncate(time.Microsecond)
	_, err := f.sf.pool.Exec(context.Background(), `UPDATE sync_profiles SET notify_from = $2, comments_from = $3 WHERE id = $1::uuid`, f.p.ID, weeks, now)
	must(t, err)
	cursor := f.p.Cursor
	f.reload()
	f.p.Cursor = cursor
	if f.p.CommentsFrom == nil || !f.p.CommentsFrom.Equal(now) {
		t.Fatalf("comments_from nicht gelesen: %v", f.p.CommentsFrom)
	}
	f.comment(1, 1, "Gestern", "Meier", "", now.Add(-24*time.Hour))
	f.again()
	if n := f.count(`SELECT count(*) FROM ticket_comments WHERE ticket_id = $1::uuid`, id); n != 1 {
		t.Fatalf("%d Kommentare, erwartet 1", n)
	}
	if n := f.count(`SELECT count(*) FROM record_change_queue WHERE record_id = $1::uuid AND kind = 'comment'`, id); n != 0 {
		t.Errorf("%d Hinweise für einen Kommentar vor comments_from", n)
	}
	f.comment(2, 1, "Neu", "Meier", "", time.Now().UTC().Add(time.Minute))
	f.again()
	if n := f.count(`SELECT count(*) FROM record_change_queue WHERE record_id = $1::uuid AND kind = 'comment'`, id); n != 1 {
		t.Errorf("neuer Kommentar: %d Hinweise, erwartet 1", n)
	}
	f.clearQueue([]string{id})
}

// Schlusskorrektur A4: Vermerke von vor 0.82.101 (ohne Prüfwert) ändert eine
// Vorschau nicht – erst ein echter Lauf trägt den Prüfwert nach.
func TestCommentLegacyImportPreviewWritesNothing(t *testing.T) {
	f := newCommentFix(t, RefTicket, stdCommentRules)
	f.cleanupMoved()
	f.comment(1, 1, "Alt übernommen", "Meier", "", time.Date(2026, 11, 20, 8, 0, 0, 0, time.UTC))
	f.again()
	lid := f.link(k(1)).ID
	ctx := context.Background()
	_, err := f.sf.pool.Exec(ctx, `UPDATE sync_comment_imports SET text_hash = '', body = '', author = '', commented_at = NULL WHERE link_id = $1::uuid`, lid)
	must(t, err)
	legacy := `SELECT count(*) FROM sync_comment_imports WHERE link_id = $1::uuid AND text_hash = '' AND body = ''`
	if n := f.count(legacy, lid); n != 1 {
		t.Fatalf("Ausgangslage: %d Altvermerke", n)
	}
	f.p.Cursor = ""
	f.run(RunOptions{Dry: true})
	f.p.Cursor = ""
	f.retro(true)
	if n := f.count(legacy, lid); n != 1 {
		t.Fatalf("Trockenlauf/Vorschau hat den Altvermerk geändert (%d unverändert)", n)
	}
	f.again()
	if n := f.count(legacy, lid); n != 0 {
		t.Fatal("echter Lauf trägt den Prüfwert nicht nach")
	}
}
