package extsync

import (
	"context"
	"strings"
	"testing"
	"time"
)

// Rückmeldung ausschalten (0.82.109, Entscheidung des Anwenders 05.12.2026: „rückmeldung
// ausschalten schaltet nur die rückmeldung aus“): Ein scharfes Profil bleibt scharf, offene
// Rückmeldungen werden verworfen und gehen auch nach dem Wiedereinschalten nie hinaus.
// Gegen die Labor-Datenbanken (Aufbau: fbOut).

// fbOpen zählt die offenen Einträge des Profils, getrennt nach Rückmeldung und übrigen.
func (f *fbOut) fbOpen() (feedback, other int) {
	f.t.Helper()
	must(f.t, f.pool.QueryRow(context.Background(), `SELECT
			count(*) FILTER (WHERE o.kind IN ('close', 'reopen') OR o.payload->>'action' = 'true'
			                 OR o.payload->>'resolving' = 'true' OR o.payload->>'released' = 'true'),
			count(*) FILTER (WHERE o.kind = 'comment' AND o.payload->>'action' IS NULL AND o.payload->>'resolving' IS NULL
			                 AND o.payload->>'released' IS NULL)
		FROM sync_outbox o JOIN sync_links l ON l.id = o.link_id WHERE l.profile_id = $1 AND o.done_at IS NULL`, f.p.ID).Scan(&feedback, &other))
	return
}

// armTested setzt das Profil wie nach bestandenen Teststufen auf scharf.
func (f *fbOut) armTested() {
	f.t.Helper()
	_, err := f.pool.Exec(context.Background(), `UPDATE sync_profiles SET state = 'scharf', state_note = '',
		test_dry_at = now(), test_write_at = now() WHERE id = $1`, f.p.ID)
	must(f.t, err)
	f.reload(f.p.ID)
}

func (f *fbOut) testTimes() (dry, write bool) {
	f.t.Helper()
	must(f.t, f.pool.QueryRow(context.Background(), `SELECT test_dry_at IS NOT NULL, test_write_at IS NOT NULL
		FROM sync_profiles WHERE id = $1`, f.p.ID).Scan(&dry, &write))
	return
}

func TestFeedbackOffKeepsArmed(t *testing.T) {
	f := newFbOut(t)
	ctx := context.Background()
	tk, fl := fbKinds[0], fbKinds[1]
	f.armTested()

	// Wartend: Beenden (Ticket), Maßnahme und Beenden (Störung), Wiederöffnen (Ticket, schon
	// zurückgemeldet), dazu ein Lösungskommentar, eine freigegebene Maßnahme, eine
	// zurückgehaltene und ein gewöhnlicher Kommentar.
	reopened := f.linked(tk, 3)
	f.finish(tk, reopened, "Motor getauscht")
	f.sent(true)
	f.set(tk, reopened, tk.reopenSet)
	closed := f.linked(tk, 1)
	f.finish(tk, closed, "Motor getauscht")
	act := f.linked(fl, 2)
	f.act(fl, act, "Sicherung geprüft")
	f.finish(fl, act, "Lager getauscht")
	plain := f.linked(tk, 4)
	l4 := f.linkOf(plain).ID
	now := time.Now()
	must(t, f.s.Enqueue(ctx, l4, KindComment, map[string]any{"text": "Lösung", "user_id": f.user, "created_at": now, "resolving": true}))
	must(t, f.s.Enqueue(ctx, l4, KindComment, map[string]any{"text": "Freigegeben", "user_id": f.user, "created_at": now, "released": true}))
	must(t, f.s.Enqueue(ctx, l4, KindComment, map[string]any{"text": "Hinweis", "user_id": f.user, "created_at": now}))
	_, err := f.pool.Exec(ctx, `INSERT INTO sync_outbox (link_id, kind, payload, done_at) VALUES ($1, 'comment',
		'{"text": "Zurückgehalten", "action": true, "folded": true}'::jsonb, now())`, l4)
	must(t, err)
	if fb, other := f.fbOpen(); fb < 5 || other != 1 {
		t.Fatalf("Ausgangslage: %d Rückmeldungen, %d übrige offen", fb, other)
	}
	before := [4][3]string{f.rueck(1), f.rueck(2), f.rueck(3), f.rueck(4)}
	sent := len(f.fr.log)

	// Nur ausschalten: Zustand und Teststufen bleiben, die Rückmeldung ist weg.
	f.feedback(func(fb *Feedback) { fb.Close, fb.Actions = false, false })
	if f.p.State != StateArmed || f.p.FeedbackFrom != nil {
		t.Fatalf("ausgeschaltet: Zustand %s, feedback_from %v – erwartet scharf, leer", f.p.State, f.p.FeedbackFrom)
	}
	if dry, write := f.testTimes(); !dry || !write {
		t.Errorf("Teststufen verloren: Trockenlauf %t, Schreibversuch %t", dry, write)
	}
	if f.p.CommentTable == nil || f.p.CommentTable.ResolvingColumn != "IsResolvingComment" {
		t.Errorf("Spalte für „Lösung“ nicht mehr gespeichert: %+v", f.p.CommentTable)
	}
	if fb, other := f.fbOpen(); fb != 0 || other != 1 {
		t.Errorf("nach dem Ausschalten: %d Rückmeldungen, %d übrige offen – erwartet 0 und 1", fb, other)
	}
	var notes int
	must(t, f.pool.QueryRow(ctx, `SELECT count(*) FROM sync_outbox o JOIN sync_links l ON l.id = o.link_id
		WHERE l.profile_id = $1 AND o.last_error = $2`, f.p.ID, noteFeedbackOff).Scan(&notes))
	if notes < 5 {
		t.Errorf("%d Einträge mit Vermerk, erwartet mindestens 5", notes)
	}

	// Ein Lauf schickt nur den gewöhnlichen Kommentar – ohne Spalte für „Lösung“, wie ohne
	// Rückmeldung. Nichts hängt. (Die Labortabelle verlangt die Spalte; der Befehl wird
	// deshalb nur festgehalten, nicht ausgeführt.)
	f.fr.onExec = func(func() (int64, error)) (int64, error) { return 1, nil }
	f.sent(true)
	f.fr.onExec = nil
	if got := f.fr.log[sent:]; len(got) != 1 || !strings.HasPrefix(got[0].SQL, "INSERT INTO [dbo].[MeldungRueckKommentare] (") ||
		strings.Contains(got[0].SQL, "IsResolvingComment") {
		t.Errorf("nach dem Ausschalten gesendet: %v", got)
	}
	for i, want := range before {
		f.wantRow(i+1, "ausgeschaltet", want)
	}
	if fb, other := f.fbOpen(); fb != 0 || other != 0 {
		t.Errorf("nach dem Lauf offen: %d / %d", fb, other)
	}

	// Der hereinkommende Lauf geht weiter wie ohne Rückmeldung – ohne neue Einträge.
	e := &fbEcho{fbOut: f, nr: map[string]int{closed: 1}}
	e.run(closed)
	if fb, _ := f.fbOpen(); fb != 0 {
		t.Errorf("Lauf stellt %d Rückmeldungen ein", fb)
	}

	// Wieder einschalten: Entwurf, neuer Stichtag – und nichts Altes geht hinaus.
	from := time.Now().Add(-time.Second)
	f.feedback(func(fb *Feedback) { fb.Close, fb.Actions = true, true })
	if f.p.State != StateDraft || f.p.FeedbackFrom == nil || f.p.FeedbackFrom.Before(from) {
		t.Fatalf("wieder an: Zustand %s, feedback_from %v", f.p.State, f.p.FeedbackFrom)
	}
	f.armTested()
	sent = len(f.fr.log)
	f.sent(true)
	if got := f.fr.log[sent:]; len(got) != 0 {
		t.Errorf("nach dem Wiedereinschalten Altes gesendet: %v", got)
	}
	var folded int
	must(t, f.pool.QueryRow(ctx, `SELECT count(*) FROM sync_outbox WHERE link_id = $1 AND payload->>'folded' = 'true'`, l4).Scan(&folded))
	if folded != 0 {
		t.Errorf("%d zurückgehaltene Maßnahmen behalten ihre Marke", folded)
	}
	// Neues nach dem Wiedereinschalten geht wie gewohnt hinaus.
	fresh := f.linked(tk, 5)
	f.finish(tk, fresh, "Neu beendet")
	f.sent(true)
	f.wantRow(5, "neu nach dem Wiedereinschalten", [3]string{"1", "Erika Muster", f.endOf(tk, fresh)})
	f.wantComments(5, "neu nach dem Wiedereinschalten", "true|Erika Muster|Neu beendet")
}

// Aus und gleich wieder an, ohne Lauf dazwischen: Das alte Beenden geht trotzdem nie hinaus.
func TestFeedbackOffOnWithoutRun(t *testing.T) {
	f := newFbOut(t)
	k := fbKinds[1]
	id := f.linked(k, 1)
	f.act(k, id, "Sicherung geprüft")
	f.finish(k, id, "Motor getauscht")
	before := f.rueck(1)
	f.feedback(func(fb *Feedback) { fb.Close, fb.Actions = false, false })
	f.feedback(func(fb *Feedback) { fb.Close, fb.Actions = true, true })
	f.armTested()
	f.sent(true)
	if n := len(f.fr.log); n != 0 {
		t.Errorf("%d Befehle nach Aus und An, erwartet keiner: %v", n, f.fr.log)
	}
	f.wantRow(1, "aus und an", before)
	f.wantComments(1, "aus und an")
}

// Ein Profil im Entwurf oder getestet bleibt beim reinen Ausschalten in seinem Zustand;
// ausschalten und zugleich etwas anderes ändern macht es zum Entwurf.
func TestFeedbackOffKeepsState(t *testing.T) {
	f := newFbOut(t)
	ctx := context.Background()
	_, err := f.pool.Exec(ctx, `UPDATE sync_profiles SET state = 'getestet', test_dry_at = now(), test_write_at = now() WHERE id = $1`, f.p.ID)
	must(t, err)
	f.reload(f.p.ID)
	f.feedback(func(fb *Feedback) { fb.Close, fb.Actions = false, false })
	if f.p.State != StateTested {
		t.Errorf("getestet, ausgeschaltet: %s", f.p.State)
	}
	// Schon aus: noch einmal gespeichert bleibt alles.
	f.feedback(func(*Feedback) {})
	if f.p.State != StateTested {
		t.Errorf("getestet, erneut gespeichert: %s", f.p.State)
	}

	// Ausschalten und dabei eine Spalte ändern ist mehr als ausschalten.
	f.feedback(func(fb *Feedback) { fb.Close, fb.Actions = true, true })
	f.armTested()
	f.feedback(func(fb *Feedback) { fb.Close, fb.Actions, fb.ByColumn = false, false, "" })
	if f.p.State != StateDraft {
		t.Errorf("ausgeschaltet und geändert: %s, erwartet Entwurf", f.p.State)
	}
}

// Vorlagen und KI-Zugang schreiben über WriteProfile: Schalten sie die Rückmeldung aus,
// wird ebenso verworfen.
func TestFeedbackOffWriteProfile(t *testing.T) {
	f := newFbOut(t)
	ctx := context.Background()
	k := fbKinds[0]
	id := f.linked(k, 1)
	f.finish(k, id, "Motor getauscht")
	if fb, _ := f.fbOpen(); fb == 0 {
		t.Fatal("kein Beenden in der Warteliste")
	}
	p := *f.p
	fb := *p.Feedback
	fb.Close, fb.Actions = false, false
	p.Feedback = &fb
	must(t, f.s.WriteProfile(ctx, ProfileWrite{Profile: &p, UserID: systemUser, DraftNote: "Vorlage angewendet"}))
	f.reload(f.p.ID)
	if fb, _ := f.fbOpen(); fb != 0 {
		t.Errorf("Vorlage schaltet aus: %d Rückmeldungen offen", fb)
	}
	sent := len(f.fr.log)
	f.sent(true)
	if got := f.fr.log[sent:]; len(got) != 0 {
		t.Errorf("nach der Vorlage gesendet: %v", got)
	}
}
