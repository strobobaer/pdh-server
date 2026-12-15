package extsync

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Rückmeldung (0.82.109), Korrekturen der Schlussprüfung: Wettlauf mit dem Fremdsystem,
// zurückgelesene Schreibweise, Reihenfolge der Maßnahmen, Auslöser bei Fehlern, veraltete
// Einträge und der Schreibversuch in beiden Richtungen. Gegen die Labor-Datenbanken.

// A1: Ändert jemand die Meldung im Fremdsystem zwischen dem Lesen und dem Schreiben, schreibt
// das PDH nicht blind darüber – weder beim Beenden noch beim Wiederöffnen.
func TestFeedbackForeignChangeBeforeWrite(t *testing.T) {
	f := newFbOut(t)
	ctx := context.Background()
	k := fbKinds[0]
	between := func(sql string) {
		f.fr.onExec = func(run func() (int64, error)) (int64, error) {
			f.fr.onExec = nil
			_, err := f.fr.tx.ExecContext(ctx, sql)
			must(t, err)
			return run()
		}
	}

	// Beenden: Dort beendet jemand die Meldung, während das PDH schreiben will.
	id := f.linked(k, 1)
	f.finish(k, id, "Motor getauscht")
	between(`UPDATE dbo.MeldungenRueck SET Resolved = 1, ResolvedBy = N'Huber', FaultEnd = '2026-11-21T07:00:00' WHERE Nr = 1`)
	f.sent(true)
	f.wantRow(1, "dort gerade beendet", [3]string{"1", "Huber", "2026-11-21 07:00:00"})
	f.wantComments(1, "dort gerade beendet")
	if p := f.phase(id); p != "" {
		t.Errorf("dort gerade beendet: Stand %q", p)
	}

	// Wiederöffnen: Dort trägt jemand eine andere Person ein, während das PDH zurücknimmt.
	id = f.linked(k, 2)
	f.finish(k, id, "Motor getauscht")
	f.sent(true)
	end := f.endOf(k, id)
	f.set(k, id, k.reopenSet)
	between(`UPDATE dbo.MeldungenRueck SET ResolvedBy = N'Huber' WHERE Nr = 2`)
	f.sent(true)
	f.wantRow(2, "dort gerade nachbearbeitet", [3]string{"1", "Huber", end})
	if p := f.phase(id); p != "" {
		t.Errorf("dort gerade nachbearbeitet: Stand %q", p)
	}

	// Ändert sich die Zeile nur in einer Spalte, die das PDH nicht schreibt, geht es weiter.
	id = f.linked(k, 3)
	f.finish(k, id, "Motor getauscht")
	between(`UPDATE dbo.MeldungenRueck SET Titel = N'Rück 3 geändert' WHERE Nr = 3`)
	f.sent(true)
	f.wantRow(3, "andere Spalte geändert", [3]string{"1", "Erika Muster", f.endOf(k, id)})
	f.wantComments(3, "andere Spalte geändert", "true|Erika Muster|Motor getauscht")
}

// A2: Eine Spalte ohne Unicode legt den Namen verändert ab, und die Verbindung reißt nach
// dem Schreiben ab (kein Zurücklesen). Der nächste Versuch erkennt die Zeile trotzdem als
// eigene: Verglichen wird mit dem, was das Fremdsystem ablegt.
func TestFeedbackStoredFormAfterAbort(t *testing.T) {
	f := newFbOut(t)
	ctx := context.Background()
	k := fbKinds[1]
	id := f.linked(k, 1)
	f.finish(k, id, "Motor getauscht")
	end := f.endOf(k, id)
	// So gibt der Server den Namen zurück, wie ihn eine Spalte ohne Unicode ablegt …
	f.fr.onQuery = func(rows []map[string]any) ([]map[string]any, error) {
		for _, r := range rows {
			if r["ResolvedBy"] == "Erika Muster" {
				r["ResolvedBy"] = "Erika M?ster"
			}
		}
		return rows, nil
	}
	// … und so legt er ihn ab; danach reißt die Verbindung ab.
	f.fr.onExec = func(run func() (int64, error)) (int64, error) {
		f.fr.onExec = nil
		if n, err := run(); err != nil || n != 1 {
			t.Errorf("Änderung: %d, %v", n, err)
		}
		_, err := f.fr.tx.ExecContext(ctx, `UPDATE dbo.MeldungenRueck SET ResolvedBy = N'Erika M?ster' WHERE Nr = 1`)
		must(t, err)
		return 0, context.DeadlineExceeded
	}
	if err := f.drain(true); err == nil {
		t.Fatal("erster Versuch ohne Fehler")
	}
	if p := f.phase(id); p != closeSending {
		t.Fatalf("nach dem Abbruch: Stand %q", p)
	}
	f.sent(true)
	f.wantRow(1, "zweiter Versuch", [3]string{"1", "Erika M?ster", end})
	f.wantComments(1, "zweiter Versuch", "true|Erika Muster|Motor getauscht")
	if st := f.linkOf(id).CloseState; st == nil || st.Phase != closeWritten || st.Values["ResolvedBy"] != "Erika M?ster" {
		t.Errorf("zweiter Versuch: Stand %+v", st)
	}
	// Das Wiederöffnen nimmt den abgelegten Namen zurück.
	f.set(k, id, k.reopenSet)
	f.sent(true)
	f.wantRow(1, "wieder geöffnet", [3]string{"0", "-", "-"})
}

// A3: Eine Maßnahme, die NACH dem Beenden eingereiht wurde, wird nie von diesem Beenden
// zurückgehalten – auch wenn sie vor ihm an die Reihe kommt (z. B. weil das Beenden auf
// einen neuen Versuch wartet).
func TestFeedbackActionAfterPendingClose(t *testing.T) {
	f := newFbOut(t)
	ctx := context.Background()
	k := fbKinds[1]
	id := f.linked(k, 1)
	f.finish(k, id, "Motor getauscht")
	f.act(k, id, "Motor getauscht")
	l := f.linkOf(id)
	it := OutboxItem{LinkID: l.ID, Kind: KindComment}
	must(t, f.pool.QueryRow(ctx, `SELECT id, payload FROM sync_outbox WHERE link_id = $1 AND kind = 'comment'`, l.ID).Scan(&it.ID, &it.Payload))
	res, err := f.out.Process(ctx, it, l, f.p, f.maps, f.fr, f.d, true)
	if err != nil || !res.Done {
		t.Fatalf("Maßnahme: %+v, %v", res, err)
	}
	must(t, f.s.OutboxDoneNote(ctx, it.ID, res.Note))
	f.sent(true)
	f.wantComments(1, "Maßnahme nach dem Beenden", "false|Erika Muster|Motor getauscht", "true|Erika Muster|Motor getauscht")
	var held int
	must(t, f.pool.QueryRow(ctx, `SELECT count(*) FROM sync_outbox WHERE link_id = $1 AND payload->>'folded' = 'true'`, l.ID).Scan(&held))
	if held != 0 {
		t.Errorf("%d Maßnahmen bleiben zurückgehalten", held)
	}
}

// A5: Ein Eintrag meldet nur den Abschluss, zu dem er gehört. Hing er mit einem ungewissen
// Versuch und wurde der Vorgang inzwischen wieder geöffnet und neu beendet, beschreiben
// Fremdwerte und Lösungskommentar trotzdem denselben Abschluss.
func TestFeedbackCloseStaleEntry(t *testing.T) {
	f := newFbOut(t)
	k := fbKinds[1]
	id := f.linked(k, 1)
	f.finish(k, id, "Motor getauscht")
	end := f.endOf(k, id)
	f.fr.onExec = func(run func() (int64, error)) (int64, error) {
		f.fr.onExec = nil
		if n, err := run(); err != nil || n != 1 {
			t.Errorf("Änderung: %d, %v", n, err)
		}
		return 0, context.DeadlineExceeded
	}
	if err := f.drain(true); err == nil {
		t.Fatal("erster Versuch ohne Fehler")
	}
	f.set(k, id, k.reopenSet)
	time.Sleep(1100 * time.Millisecond) // anderer Zeitpunkt der Erledigung
	f.finish(k, id, "Lager getauscht")
	f.want(id, "drei Einträge", KindClose, KindReopen, KindClose)
	f.sent(true)
	f.wantRow(1, "veralteter Eintrag", [3]string{"1", "Erika Muster", end})
	f.wantComments(1, "veralteter Eintrag", "true|Erika Muster|Motor getauscht")

	// Ohne ungewissen Versuch: Der ältere Eintrag schreibt nichts, der neuere meldet den
	// jetzigen Abschluss – ein Befehl, ein Lösungskommentar.
	id = f.linked(k, 2)
	f.finish(k, id, "Erster Anlauf")
	f.set(k, id, k.reopenSet)
	f.act(k, id, "Motor getauscht")
	f.finish(k, id, "Motor getauscht")
	n := len(f.fr.log)
	f.sent(true)
	f.wantRow(2, "neu beendet", [3]string{"1", "Erika Muster", f.endOf(k, id)})
	f.wantComments(2, "neu beendet", "true|Erika Muster|Erster Anlauf\n\n{Zeit} Erika Muster: Motor getauscht")
	if got := len(f.fr.log) - n; got != 2 {
		t.Errorf("neu beendet: %d Befehle, erwartet eine Änderung und einen Kommentar", got)
	}
}

// A4: Die Auslöser brechen das Speichern nie ab – auch nicht, wenn schon die erste Abfrage
// scheitert (hier: Verknüpfungen von einer anderen Sitzung gesperrt, Wartezeit abgelaufen).
func TestFeedbackTriggerNeverBreaksSave(t *testing.T) {
	f := newFbFix(t)
	ctx := context.Background()
	on := f.prof(&Feedback{Close: true, DoneColumn: "Resolved", DoneValue: "1", OpenValue: "0", Actions: true})
	fault := f.record(fbKinds[1], on)
	down := f.record(fbKinds[4], on)

	lock, err := f.pool.Begin(ctx)
	must(t, err)
	defer lock.Rollback(ctx) //nolint:errcheck
	_, err = lock.Exec(ctx, `LOCK TABLE sync_links IN ACCESS EXCLUSIVE MODE`)
	must(t, err)
	conn, err := f.pool.Acquire(ctx)
	must(t, err)
	defer conn.Release()
	_, err = conn.Exec(ctx, `SET lock_timeout = '300ms'`)
	must(t, err)
	defer conn.Exec(context.Background(), `RESET lock_timeout`) //nolint:errcheck

	if _, err := conn.Exec(ctx, `INSERT INTO fault_actions (fault_id, description, created_by) VALUES ($1::uuid, 'Sicherung geprüft', $2::uuid)`, fault, systemUser); err != nil {
		t.Errorf("Maßnahme speichern: %v", err)
	}
	if _, err := conn.Exec(ctx, `UPDATE downtimes SET ended_at = now() WHERE id = $1::uuid`, down); err != nil {
		t.Errorf("Stillstand beenden: %v", err)
	}
	must(t, lock.Rollback(ctx))
	var ended bool
	must(t, f.pool.QueryRow(ctx, `SELECT ended_at IS NOT NULL FROM downtimes WHERE id = $1::uuid`, down).Scan(&ended))
	if !ended {
		t.Error("Stillstand nicht beendet")
	}
	// Ohne Sperre entsteht der Eintrag wie gewohnt.
	f.set(fbKinds[4], down, fbKinds[4].reopenSet)
	f.want(down, "ohne Sperre", KindReopen)
}

// B2: Der Schreibversuch prüft Beenden UND Wiederöffnen in derselben zurückgenommenen
// Transaktion – gleich, in welchem Zustand die gewählte Meldung ist.
func TestProbeFeedbackBothDirections(t *testing.T) {
	db := openLab(t)
	ctx := context.Background()
	ms, err := DialectFor("mssql")
	must(t, err)
	p, maps := rueckProfile()
	for _, c := range []struct {
		nr   int
		want string // die zweite Richtung
	}{{1, "Wiederöffnen"}, {7, "Beenden"}} {
		before := rueckState(t, db)
		conn := &secondUpdateConn{probeConn: newSQLProbeConn(db, ms, 30*time.Second)}
		res := probeWrite(ctx, conn, ms, p, maps, EncodeKey([]string{strconv.Itoa(c.nr)}), nil, true, probeEnv{})
		t.Logf("Meldung %d: OK=%v Fehler=%q", c.nr, res.OK, res.Error)
		if res.OK || !res.RolledBack || !strings.Contains(res.Error, c.want) {
			t.Errorf("Meldung %d: zweite Richtung abgelehnt, aber %+v", c.nr, res)
		}
		if after := rueckState(t, db); after != before {
			t.Fatalf("Meldung %d: Stand verändert", c.nr)
		}
		// Ohne Ablehnung bestehen beide Richtungen, und der Versuch nennt beide Befehle.
		res = ProbeWrite(ctx, db, ms, p, maps, EncodeKey([]string{strconv.Itoa(c.nr)}), nil, true, 30*time.Second)
		if !res.OK || !strings.HasPrefix(res.FeedbackBackStatement, "UPDATE ") {
			t.Errorf("Meldung %d: %+v", c.nr, res)
		}
		if after := rueckState(t, db); after != before {
			t.Fatalf("Meldung %d: Stand nach dem Versuch verändert", c.nr)
		}
	}
}

// B1: Die Spalte für „Lösung“ gehört zum Schritt „Rückmeldung“. Solange er nie gespeichert
// ist, bleiben gespeicherte Kommentartabelle und Fingerabdruck wie vor 0.82.109.
func TestResolvingColumnWithoutFeedback(t *testing.T) {
	f := newStoreFixture(t)
	ctx := context.Background()
	p := f.profile(t, "ohne-rueck-loesung")
	p.CommentTable = &CommentTable{Schema: "dbo", Table: "Kommentare", FKColumn: "MeldungNr", TextColumn: "Text"}
	must(t, f.s.SaveProfile(ctx, p, systemUser))
	stored := func() string {
		t.Helper()
		var s string
		must(t, f.pool.QueryRow(ctx, `SELECT comment_table::text FROM sync_profiles WHERE id = $1`, p.ID).Scan(&s))
		return s
	}
	before, fp := stored(), ProfileFingerprint(p, nil, nil)

	q, err := f.s.GetProfile(ctx, p.ID)
	must(t, err)
	q.CommentTable.ResolvingColumn = "IstLsg"
	if got := ProfileFingerprint(q, nil, nil); got != fp {
		t.Error("Fingerabdruck ändert sich durch die Spalte für „Lösung“ ohne Rückmeldung")
	}
	must(t, f.s.SaveProfile(ctx, q, systemUser))
	if got := stored(); got != before {
		t.Errorf("gespeichert %s, vorher %s", got, before)
	}
	if g, _ := f.s.GetProfile(ctx, p.ID); g.CommentTable == nil || g.CommentTable.ResolvingColumn != "" {
		t.Errorf("Spalte für „Lösung“ ohne Rückmeldung gespeichert: %+v", g.CommentTable)
	}
	// Die Vorlage nennt sie ohne Rückmeldung nicht (wie vor 0.82.109).
	if raw, _ := json.Marshal(TemplateFromProfile(q, nil, nil)); strings.Contains(string(raw), "resolving_column") {
		t.Errorf("Vorlage ohne Rückmeldung nennt die Spalte für „Lösung“: %s", raw)
	}

	// Mit gespeicherter Rückmeldung (auch ausgeschaltet) gilt sie.
	q.Feedback = &Feedback{}
	q.CommentTable.ResolvingColumn = "IstLsg"
	must(t, f.s.SaveProfile(ctx, q, systemUser))
	if g, _ := f.s.GetProfile(ctx, p.ID); g.CommentTable == nil || g.CommentTable.ResolvingColumn != "IstLsg" {
		t.Errorf("mit Rückmeldung: %+v", g.CommentTable)
	}
}

// secondUpdateConn lehnt im Versuch die zweite Änderung der Meldungstabelle ab – wie ein
// Auslöser des Fremdsystems, der nur eine der beiden Richtungen zulässt.
type secondUpdateConn struct{ probeConn }

func (c *secondUpdateConn) Begin(ctx context.Context) (probeTx, error) {
	tx, err := c.probeConn.Begin(ctx)
	return &secondUpdateTx{probeTx: tx}, err
}

type secondUpdateTx struct {
	probeTx
	updates int
}

func (t *secondUpdateTx) Exec(ctx context.Context, st Stmt) (int64, error) {
	if strings.HasPrefix(st.SQL, "UPDATE TOP (1) [dbo].[MeldungenRueck]") {
		if t.updates++; t.updates == 2 {
			return 0, errors.New("Der Auslöser lehnt diese Änderung ab")
		}
	}
	return t.probeTx.Exec(ctx, st)
}
