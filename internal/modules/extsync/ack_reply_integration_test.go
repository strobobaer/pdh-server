package extsync

import (
	"context"
	"strings"
	"testing"
	"time"
)

// Eingangsbestätigung (0.82.337): ein Kommentar am NEU angelegten Ticket bzw. an der
// neu angelegten Störmeldung – genau einmal, nie bei Änderung, rückwirkend angelegten
// Meldungen, Probelauf oder ausgeschaltet.

func (f *inFix) ackSave(a *AckReply) {
	f.t.Helper()
	f.p.AckReply = a
	must(f.t, f.s.SaveProfile(context.Background(), f.p, systemUser))
	f.reload()
}

// ackComments zählt die Kommentare des Vorgangs von der Art Eingangsbestätigung.
func (f *inFix) ackComments(id string) int {
	f.t.Helper()
	tbl, fk := "ticket_comments", "ticket_id"
	if f.target == RefFault {
		tbl, fk = "fault_comments", "fault_id"
	}
	return f.count(`SELECT count(*) FROM `+tbl+` WHERE `+fk+` = $1::uuid`, id)
}

func (f *inFix) ackHistory(id string) int {
	f.t.Helper()
	return f.count(`SELECT count(*) FROM record_history WHERE ref_id = $1::uuid AND action = 'sync_ack'`, id)
}

func TestAckReplyCreatesExactlyOne(t *testing.T) {
	for _, target := range []string{RefTicket, RefFault} {
		t.Run(target, func(t *testing.T) {
			f := newInFix(t, fixOpt{target: target})
			f.ackSave(&AckReply{Enabled: true, Text: "Danke, {nummer} / {titel} / {unbekannt}"})
			f.row(1, "Pumpe", "hoch", "offen")
			if r := f.mustRun(); r.New != 1 {
				t.Fatalf("Lauf: %+v", r)
			}
			id, title, _, _, _ := f.rec(k(1))
			if n := f.ackComments(id); n != 1 {
				t.Fatalf("%d Kommentare, erwartet 1", n)
			}
			var text, by, origin string
			tbl, fk := "ticket_comments", "ticket_id"
			if target == RefFault {
				tbl, fk = "fault_comments", "fault_id"
			}
			must(t, f.sf.pool.QueryRow(context.Background(), `SELECT text, user_id::text, origin FROM `+tbl+` WHERE `+fk+` = $1::uuid`, id).
				Scan(&text, &by, &origin))
			if want := "Danke, 1 / " + title + " / {unbekannt}"; text != want {
				t.Errorf("Text %q, erwartet %q", text, want)
			}
			if by != systemUser || origin != "sync" {
				t.Errorf("Verfasser %s, Herkunft %q", by, origin)
			}
			if n := f.ackHistory(id); n != 1 {
				t.Errorf("Verlaufseinträge sync_ack: %d", n)
			}
			// Ohne Kommentartabelle im Profil geht nichts ins Fremdsystem.
			if n := f.outbox(); n != 0 {
				t.Errorf("%d Wartelisteneinträge ohne Rückmeldung", n)
			}
			// Wiederholung: Lauf, Lauf ohne Cursor, Änderung im Fremdsystem.
			f.mustRun()
			f.p.Cursor = ""
			f.mustRun()
			f.ff.set(1, "Titel", f.title("Neu"))
			if r := f.mustRun(); r.Changed != 1 || r.New != 0 {
				t.Fatalf("Lauf mit Änderung: %+v", r)
			}
			if n := f.ackComments(id); n != 1 {
				t.Errorf("nach Wiederholung %d Kommentare, erwartet 1", n)
			}
			// Auch ein erneuter Aufruf am Ziel legt keinen zweiten an (Verlaufseintrag).
			ok, err := f.in.Targets[target].(ackTarget).AddAck(context.Background(), id, "nochmal", systemUser)
			must(t, err)
			if ok || f.ackComments(id) != 1 {
				t.Errorf("zweiter Kommentar angelegt")
			}
		})
	}
}

func TestAckReplyOffOrEmptyNoComment(t *testing.T) {
	// nie eingerichtet, ausgeschaltet, eingeschaltet ohne Text (nicht speicherbar)
	f := newInFix(t, fixOpt{})
	f.row(1, "A", "hoch", "offen")
	f.mustRun()
	id, _, _, _, _ := f.rec(k(1))
	if f.ackComments(id) != 0 {
		t.Fatal("Kommentar ohne Einrichtung")
	}
	f.ackSave(&AckReply{Enabled: false, Text: "Hallo"})
	f.row(2, "B", "hoch", "offen")
	f.mustRun()
	id2, _, _, _, _ := f.rec(k(2))
	if f.ackComments(id2) != 0 {
		t.Fatal("Kommentar bei ausgeschalteter Bestätigung")
	}
	f.p.AckReply = &AckReply{Enabled: true, Text: "  "}
	if err := f.s.SaveProfile(context.Background(), f.p, systemUser); err == nil {
		t.Fatal("eingeschaltet ohne Text wurde gespeichert")
	}
	// Einschalten gilt nur für danach neu angelegte, nie nachträglich für bestehende.
	f.reload()
	f.ackSave(&AckReply{Enabled: true, Text: "Hallo"})
	f.p.Cursor = ""
	f.mustRun()
	if f.ackComments(id) != 0 || f.ackComments(id2) != 0 {
		t.Fatal("bestehende Vorgänge bekamen nachträglich einen Kommentar")
	}
	f.row(3, "C", "hoch", "offen")
	f.mustRun()
	id3, _, _, _, _ := f.rec(k(3))
	if f.ackComments(id3) != 1 {
		t.Fatal("neuer Vorgang bekam keinen Kommentar")
	}
}

func TestAckReplyDryRunAndBackfill(t *testing.T) {
	f := newBackfillFix(t, fixOpt{})
	f.ackSave(&AckReply{Enabled: true, Text: "Hallo"})
	f.rowAt(1, "Neu", "hoch", "offen", bfToday)
	f.rowAt(2, "Alt", "hoch", "offen", bfLastMonth)
	if _, _, err := f.in.Run(context.Background(), f.p, f.maps, f.ff, f.d, RunOptions{Dry: true}); err != nil {
		t.Fatal(err)
	}
	if n := f.count(`SELECT count(*) FROM ticket_comments WHERE text = 'Hallo' AND ticket_id IN (SELECT id FROM tickets WHERE title LIKE '%' || $1)`, " "+f.tag); n != 0 {
		t.Fatalf("Probelauf legte %d Kommentare an", n)
	}
	r := f.mustRun()
	if r.New != 1 || r.Backfilled != 1 {
		t.Fatalf("Lauf: %+v", r)
	}
	idNew, _, _, _, _ := f.rec(k(1))
	idOld, _, _, _, _ := f.rec(k(2))
	if f.ackComments(idNew) != 1 {
		t.Error("neue Meldung ohne Bestätigung")
	}
	if f.ackComments(idOld) != 0 {
		t.Error("rückwirkend angelegte Meldung bekam eine Bestätigung")
	}
}

func TestAckReplyReportsAndNoEcho(t *testing.T) {
	f := newCommentFix(t, RefTicket, nil) // Meldung 1 ist schon übernommen (ohne Bestätigung)
	f.ackSave(&AckReply{Enabled: true, Text: "Bestätigt: {nummer}"})
	f.row(2, "Band", "hoch", "offen")
	f.mustRun()
	l := f.link(k(2))
	id := *l.RefID
	if f.ackComments(id) != 1 {
		t.Fatal("neue Meldung ohne Bestätigung")
	}
	// Das Profil schreibt Kommentare zurück: genau ein Eintrag in der Warteliste, Verfasser PDH.
	var n int
	var payload string
	must(t, f.sf.pool.QueryRow(context.Background(), `SELECT count(*), COALESCE(max(payload::text), '') FROM sync_outbox
		WHERE link_id = $1 AND kind = 'comment'`, l.ID).Scan(&n, &payload))
	if n != 1 || !strings.Contains(payload, `"text": "Bestätigt: 2"`) && !strings.Contains(payload, `"text":"Bestätigt: 2"`) ||
		!strings.Contains(payload, `"author"`) {
		t.Fatalf("Warteliste: %d Einträge, %s", n, payload)
	}
	if f.outbox() != 1 {
		t.Errorf("Wartelisteneinträge insgesamt: %d", f.outbox())
	}
	// Echo: Im Fremdsystem steht der Kommentar mit Verfasser PDH (so schreibt der Ausgang ihn).
	// Er kommt nicht als Fremdkommentar zurück – auch nicht nach vielen Läufen.
	f.comment(100, 2, "Bestätigt: 2", "PDH", "", time.Now().UTC())
	f.again()
	f.again()
	if n := f.count(`SELECT count(*) FROM sync_comment_imports WHERE link_id = $1`, l.ID); n != 0 {
		t.Errorf("Echo: %d Kommentare als Fremdkommentar übernommen", n)
	}
	if f.ackComments(id) != 1 {
		t.Errorf("Echo: %d Kommentare am Vorgang", f.ackComments(id))
	}
	// Ohne Rückmeldung (nur lesen) wird nichts eingereiht.
	f.p.CommentTable.ReadOnly = true
	must(t, f.s.SaveProfile(context.Background(), f.p, systemUser))
	f.reload()
	f.row(3, "Lampe", "hoch", "offen")
	f.mustRun()
	l3 := f.link(k(3))
	if f.ackComments(*l3.RefID) != 1 {
		t.Error("Meldung 3 ohne Bestätigung")
	}
	if c := f.count(`SELECT count(*) FROM sync_outbox WHERE link_id = $1`, l3.ID); c != 0 {
		t.Errorf("schreibgeschützte Kommentartabelle: %d Wartelisteneinträge", c)
	}
}
