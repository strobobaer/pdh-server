//go:build integration

package web

// E-Mail-Eingang Paket E2 gegen eine echte Datenbank (Attrappe für Graph und Virenscanner wie in mailin_integration_test.go):
// Antworten als Kommentar, Schlüsselwörter, Sperrliste mit Domains, Aufbewahrung und Löschlauf.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run MailinE2 ./internal/web/

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/recmove"
	"pdh/internal/modules/attachments"
)

// mailinTicketCode legt per Mail ein Ticket (oder eine Störung) an und liefert Bezugscode und Vorgangs-Id.
func (e *mailinEnv) createByMail(gid, internetID, from, subject string) (code, refID string) {
	e.t.Helper()
	pass := [][2]string{{"Authentication-Results", mailinPass}}
	e.g.add(gid, internetID, from, subject, "Erste Meldung", pass)
	e.poll()
	e.must(e.pool.QueryRow(e.ctx, `SELECT ref_code, ref_id::text FROM mailin_messages WHERE mailbox_id = $1::uuid AND internet_id = $2 AND ref_code IS NOT NULL`,
		e.mbID, internetID).Scan(&code, &refID))
	return code, refID
}

func (e *mailinEnv) reload() {
	e.t.Helper()
	var err error
	e.mb, err = e.h.mailinMailboxByID(e.ctx, e.mbID)
	e.must(err)
}

func TestMailinE2ReplyAsCommentIntegration(t *testing.T) {
	e := newMailinEnv(t, true)
	pass := [][2]string{{"Authentication-Results", mailinPass}}
	fail := [][2]string{{"Authentication-Results", mailinFail}}
	pdf := fakeAtt{ID: "p1", Name: "foto.pdf", Type: "application/pdf", Data: []byte("%PDF-1.4 antwort")}

	code, tid := e.createByMail("t1", "<t1@x>", e.knownAd, "Tür klemmt")
	acks := len(e.g.sent)
	if acks != 1 {
		t.Fatalf("Bestätigung: %d", acks)
	}

	// Antwort des Absenders mit Anhang und zitiertem Verlauf: Kommentar am Ticket, Anhang dabei, keine zweite Bestätigung
	e.g.add("t2", "<t2@x>", e.knownAd, "AW: [PDH-T-"+code+"] Eingangsbestätigung: Tür klemmt",
		"Die Tür klemmt jetzt auch oben.\n\nAm 23.12.2026 um 10:15 schrieb Instandhaltung <i@firma.de>:\n> Guten Tag\n> Ihre Nachricht ist eingegangen", pass, pdf)
	e.poll()
	if st, why := e.status("<t2@x>"); st != "created" || why != "comment" {
		t.Fatalf("Antwort: %s/%s", st, why)
	}
	var text, origin, author string
	e.must(e.pool.QueryRow(e.ctx, `SELECT text, COALESCE(origin, ''), user_id::text FROM ticket_comments WHERE ticket_id = $1::uuid`, tid).Scan(&text, &origin, &author))
	if !strings.HasPrefix(text, "Die Tür klemmt jetzt auch oben.") || strings.Contains(text, "Guten Tag") || origin != "mail" || author != e.known {
		t.Fatalf("Kommentar: %q %q %q", text, origin, author)
	}
	if n := e.count(`SELECT count(*) FROM attachments WHERE ref_type = 'ticket' AND ref_id = $1::uuid AND filename = 'foto.pdf'`, tid); n != 1 {
		t.Fatalf("Anhang der Antwort am Ticket: %d", n)
	}
	if n := e.count(`SELECT count(*) FROM tickets WHERE origin = 'mail' AND created_by = $1::uuid`, e.known); n != 1 {
		t.Fatalf("aus der Antwort entstand ein neues Ticket: %d", n)
	}
	if len(e.g.sent) != acks {
		t.Fatal("Bestätigung für eine Antwort")
	}
	if n := e.count(`SELECT count(*) FROM record_history WHERE ref_type = 'ticket' AND ref_id = $1::uuid AND action = 'mail' AND new_value = 'comment'`, tid); n != 1 {
		t.Fatalf("Verlauf: %d", n)
	}

	// Vorgang in eine Störung umgewandelt: Der Code der alten Bestätigung findet ihn weiter, ein falscher Buchstabe nicht
	mcode, mid := e.createByMail("u1", "<u1@x>", e.knownAd, "Motor quietscht")
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer func() { _ = tx.Rollback(e.ctx) }()
	res, err := recmove.Convert(e.ctx, tx, recmove.Request{FromKind: recmove.KindTicket, FromID: mid, ToKind: recmove.KindFault, ActorID: e.known})
	e.must(err)
	e.must(tx.Commit(e.ctx))
	e.g.add("u2", "<u2@x>", e.knownAd, "AW: [PDH-T-"+mcode+"] x", "Noch etwas dazu", pass)
	e.g.add("u3", "<u3@x>", e.knownAd, "AW: [PDH-S-"+mcode+"] x", "falscher Buchstabe", pass)
	e.poll()
	if st, why := e.status("<u2@x>"); st != "created" || why != "comment" || e.count(`SELECT count(*) FROM fault_comments WHERE fault_id = $1::uuid`, res.NewID) != 1 {
		t.Fatalf("Antwort nach dem Umwandeln: %s/%s", st, why)
	}
	if st, why := e.status("<u3@x>"); st != "review" || why != "reply_unknown" {
		t.Fatalf("falscher Buchstabe nach dem Umwandeln: %s/%s", st, why)
	}

	// gefälschter Absender: Prüfliste, kein Kommentar
	e.g.add("t3", "<t3@x>", e.knownAd, "AW: [PDH-T-"+code+"] x", "gefälscht", fail)
	// anderer (auch bekannter) Absender: Prüfliste
	other := e.user("mailother", e.role, false)
	otherAd := "other" + e.sfx + "@firma.de"
	e.exec(`UPDATE users SET email = $2 WHERE id = $1::uuid`, other, otherAd)
	e.g.add("t4", "<t4@x>", otherAd, "AW: [PDH-T-"+code+"] x", "ich auch", pass)
	// Bezugscode unbekannt und Buchstabe der falschen Art
	e.g.add("t5", "<t5@x>", e.knownAd, "AW: [PDH-T-ZZZZZZZZ] x", "kenne ich nicht", pass)
	e.g.add("t6", "<t6@x>", e.knownAd, "AW: [PDH-S-"+code+"] x", "falsche Art", pass)
	e.poll()
	for id, want := range map[string]string{"<t3@x>": "auth", "<t4@x>": "reply_foreign", "<t5@x>": "reply_unknown", "<t6@x>": "reply_unknown"} {
		if st, why := e.status(id); st != "review" || why != want {
			t.Fatalf("%s: %s/%s, erwartet review/%s", id, st, why, want)
		}
	}
	if n := e.count(`SELECT count(*) FROM ticket_comments WHERE ticket_id = $1::uuid`, tid); n != 1 {
		t.Fatalf("Kommentare nach Fälschungen: %d", n)
	}

	// Prüfer hängt die Antwort des anderen Absenders von Hand an: Kommentar von der prüfenden Person mit Kopfzeile
	reviewer := e.person("mailrevE2", permMailinReview)
	e.warm()
	var msgID string
	e.must(e.pool.QueryRow(e.ctx, `SELECT id::text FROM mailin_messages WHERE mailbox_id = $1::uuid AND internet_id = '<t4@x>'`, e.mbID).Scan(&msgID))
	w := e.serve("/mailin", e.h.MailinPage, e.req("GET", "/mailin?id="+msgID, reviewer, nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "/mailin/"+msgID+"/comment") {
		t.Fatalf("Knopf „Als Kommentar anhängen“ fehlt: %d", w.Code)
	}
	w = e.serve("/mailin/{id}/comment", e.h.MailinDecide("comment"), e.req("POST", "/mailin/"+msgID+"/comment", reviewer, url.Values{}))
	if w.Code != http.StatusSeeOther {
		t.Fatalf("anhängen: %d %s", w.Code, w.Body.String())
	}
	e.must(e.pool.QueryRow(e.ctx, `SELECT text, user_id::text FROM ticket_comments WHERE ticket_id = $1::uuid ORDER BY created_at DESC LIMIT 1`, tid).Scan(&text, &author))
	if author != reviewer || !strings.HasPrefix(text, "E-Mail von ") || !strings.Contains(text, otherAd) || !strings.HasSuffix(text, "ich auch") {
		t.Fatalf("Kommentar von Hand: %q (%s)", text, author)
	}
	if st, why := e.status("<t4@x>"); st != "created" || why != "comment" {
		t.Fatalf("Mail nach dem Anhängen: %s/%s", st, why)
	}
	// zweites Mal: abgewiesen, kein dritter Kommentar
	w = e.serve("/mailin/{id}/comment", e.h.MailinDecide("comment"), e.req("POST", "/mailin/"+msgID+"/comment", reviewer, url.Values{}))
	if w.Code != http.StatusConflict || e.count(`SELECT count(*) FROM ticket_comments WHERE ticket_id = $1::uuid`, tid) != 2 {
		t.Fatalf("zweite Entscheidung: %d", w.Code)
	}
	// eine Mail, die keine Antwort ist, kann man nicht anhängen
	e.g.add("t7", "<t7@x>", "fremd"+e.sfx+"@firma.de", "Hallo", "neu", pass)
	e.poll()
	var plain string
	e.must(e.pool.QueryRow(e.ctx, `SELECT id::text FROM mailin_messages WHERE mailbox_id = $1::uuid AND internet_id = '<t7@x>'`, e.mbID).Scan(&plain))
	if w := e.serve("/mailin/{id}/comment", e.h.MailinDecide("comment"), e.req("POST", "/mailin/"+plain+"/comment", reviewer, url.Values{})); w.Code != http.StatusConflict {
		t.Fatalf("keine Antwort: %d", w.Code)
	}

	// abgeschlossener Vorgang: Prüfliste, außer das Postfach erlaubt es
	e.exec(`UPDATE tickets SET status = 'closed' WHERE id = $1::uuid`, tid)
	e.g.add("t8", "<t8@x>", e.knownAd, "AW: [PDH-T-"+code+"] x", "nach dem Schließen", pass)
	e.poll()
	if st, why := e.status("<t8@x>"); st != "review" || why != "reply_closed" {
		t.Fatalf("abgeschlossen: %s/%s", st, why)
	}
	e.exec(`UPDATE mailin_mailboxes SET reply_closed = true WHERE id = $1::uuid`, e.mbID)
	e.reload()
	e.g.add("t9", "<t9@x>", e.knownAd, "AW: [PDH-T-"+code+"] y", "darf trotzdem", pass)
	e.poll()
	if st, why := e.status("<t9@x>"); st != "created" || why != "comment" {
		t.Fatalf("abgeschlossen erlaubt: %s/%s", st, why)
	}
	// Antworten ausgeschaltet: alles in die Prüfliste
	e.exec(`UPDATE mailin_mailboxes SET reply_comment = false WHERE id = $1::uuid`, e.mbID)
	e.reload()
	e.g.add("t10", "<t10@x>", e.knownAd, "AW: [PDH-T-"+code+"] z", "aus", pass)
	e.poll()
	if st, why := e.status("<t10@x>"); st != "review" || why != "reply" {
		t.Fatalf("Antworten aus: %s/%s", st, why)
	}
	// Vorgang gelöscht: Code gehört zu keinem Vorgang mehr
	e.exec(`UPDATE mailin_mailboxes SET reply_comment = true WHERE id = $1::uuid`, e.mbID)
	e.reload()
	e.exec(`DELETE FROM attachments WHERE ref_type = 'ticket' AND ref_id = $1::uuid`, tid)
	e.exec(`DELETE FROM tickets WHERE id = $1::uuid`, tid)
	e.g.add("t11", "<t11@x>", e.knownAd, "AW: [PDH-T-"+code+"] w", "weg", pass)
	e.poll()
	if st, why := e.status("<t11@x>"); st != "review" || why != "reply_unknown" {
		t.Fatalf("Vorgang weg: %s/%s", st, why)
	}
}

func TestMailinE2ReplyToFaultIntegration(t *testing.T) {
	e := newMailinEnv(t, false)
	pass := [][2]string{{"Authentication-Results", mailinPass}}
	code, fid := e.createByMail("f1", "<f1@x>", e.knownAd, "Störung Presse 3")
	if n := e.count(`SELECT count(*) FROM faults WHERE id = $1::uuid`, fid); n != 1 {
		t.Fatal("Störung nicht angelegt")
	}
	e.g.add("f2", "<f2@x>", e.knownAd, "Re: [PDH-S-"+code+"] Eingangsbestätigung", "Presse läuft wieder an", pass)
	e.poll()
	if st, why := e.status("<f2@x>"); st != "created" || why != "comment" {
		t.Fatalf("Antwort auf Störung: %s/%s", st, why)
	}
	var author string
	e.must(e.pool.QueryRow(e.ctx, `SELECT user_id::text FROM fault_comments WHERE fault_id = $1::uuid AND text LIKE 'Presse läuft wieder an%'`, fid).Scan(&author))
	if author != e.known {
		t.Fatalf("Verfasser: %s", author)
	}
	var kind string
	e.must(e.pool.QueryRow(e.ctx, `SELECT kind FROM mailin_messages WHERE mailbox_id = $1::uuid AND internet_id = '<f2@x>'`, e.mbID).Scan(&kind))
	if kind != "fault" {
		t.Fatalf("Art der Antwort: %s", kind)
	}
}

func TestMailinE2KeywordsIntegration(t *testing.T) {
	e := newMailinEnv(t, false)
	pass := [][2]string{{"Authentication-Results", mailinPass}}
	kindOf := func(internetID string) string {
		var k string
		e.must(e.pool.QueryRow(e.ctx, `SELECT kind FROM mailin_messages WHERE mailbox_id = $1::uuid AND internet_id = $2`, e.mbID, internetID).Scan(&k))
		return k
	}
	// Vorgabe: Ticket, eigene Störungswörter
	e.exec(`UPDATE mailin_mailboxes SET fault_keywords = 'Ausfall, Notfall' WHERE id = $1::uuid`, e.mbID)
	e.reload()
	e.g.add("k1", "<k1@x>", e.knownAd, "Ausfall Kompressor", "x", pass)
	e.g.add("k2", "<k2@x>", e.knownAd, "Störung Kompressor", "altes Wort gilt nicht mehr", pass)
	e.g.add("k3", "<k3@x>", e.knownAd, "Notfall in Halle 2", "x", pass)
	e.poll()
	if kindOf("<k1@x>") != "fault" || kindOf("<k2@x>") != "ticket" || kindOf("<k3@x>") != "fault" {
		t.Fatalf("Störungswörter: %s %s %s", kindOf("<k1@x>"), kindOf("<k2@x>"), kindOf("<k3@x>"))
	}
	// abgeschaltet
	e.exec(`UPDATE mailin_mailboxes SET fault_keyword = false WHERE id = $1::uuid`, e.mbID)
	e.reload()
	e.g.add("k4", "<k4@x>", e.knownAd, "Ausfall Pumpe", "x", pass)
	e.poll()
	if kindOf("<k4@x>") != "ticket" {
		t.Fatalf("Wörter abgeschaltet: %s", kindOf("<k4@x>"))
	}
	// Vorgabe Störung, Ticketwörter holen es zurück
	e.exec(`UPDATE mailin_mailboxes SET fault_keyword = true, default_kind = 'fault', ticket_keywords = 'Wunsch, Anfrage' WHERE id = $1::uuid`, e.mbID)
	e.reload()
	e.g.add("k5", "<k5@x>", e.knownAd, "Wunsch: neuer Schrank", "x", pass)
	e.g.add("k6", "<k6@x>", e.knownAd, "Irgendetwas", "x", pass)
	e.g.add("k7", "<k7@x>", e.knownAd, "Anfrage zum Notfall", "beides: Störung gewinnt", pass)
	e.poll()
	if kindOf("<k5@x>") != "ticket" || kindOf("<k6@x>") != "fault" || kindOf("<k7@x>") != "fault" {
		t.Fatalf("Ticketwörter: %s %s %s", kindOf("<k5@x>"), kindOf("<k6@x>"), kindOf("<k7@x>"))
	}
	// Einstellungsseite speichert die Wörter
	admin := e.person("mailadmE2", permMailinAdmin)
	e.warm()
	form := url.Values{"id": {e.mbID}, "name": {"Test"}, "address": {e.box}, "poll_minutes": {"2"}, "default_kind": {"ticket"},
		"max_attachment_mb": {"10"}, "max_mail_mb": {"25"}, "per_sender_hour": {"1000"}, "processed_folder": {"PDH verarbeitet"},
		"trusted_authserv": {"protection.outlook.com"}, "fault_keyword": {"on"}, "fault_keywords": {"Havarie; Havarie , Alarm"},
		"ticket_keywords": {"Frage"}, "reply_comment": {"on"}}
	w := e.serve("/mailin/settings", e.h.MailinSettingsSave, e.req("POST", "/mailin/settings", admin, form))
	if w.Code != http.StatusSeeOther {
		t.Fatalf("speichern: %d %s", w.Code, w.Body.String())
	}
	var fw, tw string
	var rc, rcl bool
	e.must(e.pool.QueryRow(e.ctx, `SELECT fault_keywords, ticket_keywords, reply_comment, reply_closed FROM mailin_mailboxes WHERE id = $1::uuid`, e.mbID).Scan(&fw, &tw, &rc, &rcl))
	if fw != "Havarie, Alarm" || tw != "Frage" || !rc || rcl {
		t.Fatalf("gespeichert: %q %q %v %v", fw, tw, rc, rcl)
	}
	form.Set("fault_keywords", strings.Repeat("x", 50))
	if w := e.serve("/mailin/settings", e.h.MailinSettingsSave, e.req("POST", "/mailin/settings", admin, form)); w.Code != http.StatusConflict {
		t.Fatalf("zu langes Wort: %d", w.Code)
	}
}

func TestMailinE2BlockListIntegration(t *testing.T) {
	e := newMailinEnv(t, false)
	pass := [][2]string{{"Authentication-Results", mailinPass}}
	dom := "gesperrt" + e.sfx + ".example"
	admin := e.person("mailadmB", permMailinAdmin)
	reviewer := e.person("mailrevB", permMailinReview)
	e.warm()

	// Rechte: nur der Administrator pflegt die Sperrliste
	for name, c := range map[string]struct {
		path string
		h    http.HandlerFunc
		form url.Values
	}{
		"sperren":  {"/mailin/settings/blocked", e.h.MailinBlockAdd, url.Values{"address": {dom}}},
		"aufheben": {"/mailin/settings/blocked/delete", e.h.MailinBlockDelete, url.Values{"address": {"@" + dom}}},
		"aufräumen": {"/mailin/settings/purge", e.h.MailinPurgeNow, url.Values{}},
		"Fristen":  {"/mailin/settings/keep", e.h.MailinKeepSave, url.Values{"keep_review_days": {"1"}, "keep_discarded_days": {"1"}, "keep_created_days": {"1"}}},
	} {
		if w := e.serve(c.path, c.h, e.req("POST", c.path, reviewer, c.form)); w.Code != http.StatusForbidden {
			t.Fatalf("%s als Prüfer: %d", name, w.Code)
		}
		_, got, ref, _, hit := matchGate("POST", c.path)
		if !hit || got != permMailinAdmin || ref != gateEverywhere {
			t.Fatalf("gateRules %s: %v %q %q", c.path, hit, got, ref)
		}
	}
	for _, p := range []string{"/mailin/x/blockdomain", "/mailin/x/comment"} {
		id := "00000000-0000-0000-0000-000000000001"
		_, got, ref, _, hit := matchGate("POST", strings.Replace(p, "/x/", "/"+id+"/", 1))
		if !hit || got != permMailinReview || ref != gateEverywhere {
			t.Fatalf("gateRules %s: %v %q %q", p, hit, got, ref)
		}
	}
	// ungültige Eingaben
	for _, bad := range []string{"", "kein mensch", "a@b", "@"} {
		if w := e.serve("/mailin/settings/blocked", e.h.MailinBlockAdd, e.req("POST", "/mailin/settings/blocked", admin, url.Values{"address": {bad}})); w.Code != http.StatusConflict {
			t.Fatalf("%q: %d", bad, w.Code)
		}
	}
	// ganze Domain sperren (eingegeben ohne @), danach wird jede Adresse der Domain verworfen – auch Antworten
	if w := e.serve("/mailin/settings/blocked", e.h.MailinBlockAdd, e.req("POST", "/mailin/settings/blocked", admin, url.Values{"address": {strings.ToUpper(dom)}, "reason": {"Spam"}})); w.Code != http.StatusSeeOther {
		t.Fatalf("Domain sperren: %d %s", w.Code, w.Body.String())
	}
	if e.count(`SELECT count(*) FROM mailin_blocked WHERE address = $1 AND reason = 'Spam'`, "@"+dom) != 1 {
		t.Fatal("Domain nicht eingetragen")
	}
	e.g.add("b1", "<b1@x>", "irgendwer@"+dom, "Angebot", "kaufen", pass)
	e.g.add("b2", "<b2@x>", "anderer@"+dom, "AW: [PDH-T-ABCD2345] Angebot", "kaufen", pass)
	e.g.add("b3", "<b3@x>", "kein@andere"+e.sfx+".example", "Angebot", "andere Domain", pass)
	e.poll()
	for _, id := range []string{"<b1@x>", "<b2@x>"} {
		if st, why := e.status(id); st != "discarded" || why != "blocked" {
			t.Fatalf("%s: %s/%s", id, st, why)
		}
	}
	if st, _ := e.status("<b3@x>"); st != "review" {
		t.Fatalf("andere Domain: %s", st)
	}
	// Prüfliste zeigt die Sperrliste
	w := e.serve("/mailin", e.h.MailinPage, e.req("GET", "/mailin", reviewer, nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "*@"+dom) {
		t.Fatalf("Sperrliste in der Prüfliste fehlt: %d", w.Code)
	}
	// Domain aus der Prüfliste sperren
	var msgID string
	e.must(e.pool.QueryRow(e.ctx, `SELECT id::text FROM mailin_messages WHERE mailbox_id = $1::uuid AND internet_id = '<b3@x>'`, e.mbID).Scan(&msgID))
	if w := e.serve("/mailin/{id}/blockdomain", e.h.MailinDecide("blockdomain"), e.req("POST", "/mailin/"+msgID+"/blockdomain", reviewer, url.Values{})); w.Code != http.StatusSeeOther {
		t.Fatalf("Domain aus der Prüfliste: %d", w.Code)
	}
	if e.count(`SELECT count(*) FROM mailin_blocked WHERE address = $1`, "@andere"+e.sfx+".example") != 1 {
		t.Fatal("Domain aus der Prüfliste nicht gesperrt")
	}
	if e.count(`SELECT count(*) FROM mailin_messages WHERE id = $1::uuid AND status = 'discarded' AND body = ''`, msgID) != 1 {
		t.Fatal("Mail nicht verworfen")
	}
	// Sperre aufheben
	if w := e.serve("/mailin/settings/blocked/delete", e.h.MailinBlockDelete, e.req("POST", "/mailin/settings/blocked/delete", admin, url.Values{"address": {"@" + dom}})); w.Code != http.StatusSeeOther {
		t.Fatalf("aufheben: %d", w.Code)
	}
	if e.count(`SELECT count(*) FROM mailin_blocked WHERE address = $1`, "@"+dom) != 0 {
		t.Fatal("Sperre besteht noch")
	}
	e.g.add("b4", "<b4@x>", "irgendwer@"+dom, "Wieder da", "x", pass)
	e.poll()
	if st, _ := e.status("<b4@x>"); st != "review" {
		t.Fatalf("nach dem Aufheben: %s", st)
	}
	// Einstellungsseite zeigt Sperrliste und Fristen
	w = e.serve("/mailin/settings", e.h.MailinSettingsPage, e.req("GET", "/mailin/settings", admin, nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "keep_review_days") || !strings.Contains(w.Body.String(), "@andere"+e.sfx+".example") {
		t.Fatalf("Einstellungsseite: %d", w.Code)
	}
}

// mailinOld legt eine Mail mit Alter an (Zeile, Anhang, Datei) und liefert ihre Id.
func (e *mailinEnv) old(name, status string, ageDays int, withFile bool) string {
	e.t.Helper()
	id := e.id(`INSERT INTO mailin_messages (mailbox_id, internet_id, received_at, from_addr, from_name, subject, body, status, reason, created_at, decided_at)
		VALUES ($1::uuid, $2, now(), 'alt@firma.de', 'Alt', 'Betreff', 'Text', $3, '', now() - make_interval(days => $4), CASE WHEN $3 = 'review' THEN NULL ELSE now() - make_interval(days => $4) END)
		RETURNING id::text`, e.mbID, "<old-"+name+"@x>", status, ageDays)
	if withFile {
		rel := filepath.Join(mailinDir, id, "1-datei.pdf")
		abs := filepath.Join(attachments.UploadDir, rel)
		e.must(os.MkdirAll(filepath.Dir(abs), 0o750))
		e.must(os.WriteFile(abs, []byte("%PDF"), 0o640))
		e.exec(`INSERT INTO mailin_attachments (message_id, filename, mimetype, size_bytes, filepath, status) VALUES ($1::uuid, 'datei.pdf', 'application/pdf', 4, $2, 'clean')`,
			id, filepath.ToSlash(rel))
	}
	return id
}

func (e *mailinEnv) hasFile(id string) bool {
	_, err := os.Stat(filepath.Join(attachments.UploadDir, mailinDir, id, "1-datei.pdf"))
	return err == nil
}

func TestMailinE2RetentionIntegration(t *testing.T) {
	e := newMailinEnv(t, false)
	ctx := context.Background()
	t.Cleanup(func() {
		_, _ = e.pool.Exec(ctx, `DELETE FROM app_settings WHERE key LIKE 'mailin.keep_%' OR key IN ('mailin.purge_at', 'mailin.purge_last')`)
	})
	e.exec(`DELETE FROM app_settings WHERE key IN ('mailin.purge_at', 'mailin.purge_last')`)
	e.must(e.h.setAppSetting(ctx, keyKeepReview, "10"))
	e.must(e.h.setAppSetting(ctx, keyKeepDiscarded, "20"))
	e.must(e.h.setAppSetting(ctx, keyKeepCreated, "100"))

	// Vorgang mit Anhang aus einer angelegten Mail: bleibt nach dem Löschen des Nachweises erhalten
	pass := [][2]string{{"Authentication-Results", mailinPass}}
	e.g.add("o1", "<o1@x>", e.knownAd, "Behalte mich", "x", pass)
	e.poll()
	var keepMsg, keepTicket string
	e.must(e.pool.QueryRow(e.ctx, `SELECT id::text, ref_id::text FROM mailin_messages WHERE mailbox_id = $1::uuid AND internet_id = '<o1@x>'`, e.mbID).Scan(&keepMsg, &keepTicket))
	e.exec(`UPDATE mailin_messages SET created_at = now() - interval '200 days' WHERE id = $1::uuid`, keepMsg)
	e.exec(`INSERT INTO attachments (ref_type, ref_id, filename, filepath, mimetype, size_bytes, created_by) VALUES ('ticket', $1::uuid, 'bleibt.pdf', 'ticket/x/bleibt.pdf', 'application/pdf', 4, $2::uuid)`, keepTicket, e.known)

	reviewOld := e.old("review-old", "review", 15, true)
	reviewNew := e.old("review-new", "review", 5, true)
	discOld := e.old("disc-old", "discarded", 25, true)
	discNew := e.old("disc-new", "discarded", 15, false)
	credNew := e.old("cred-new", "created", 50, true)

	// Waise: Ordner ohne Mail, alt und jung, dazu ein fremder Ordnername
	orphanOld := "00000000-0000-4000-8000-0000000000a1"
	orphanNew := "00000000-0000-4000-8000-0000000000a2"
	foreign := filepath.Join(attachments.UploadDir, mailinDir, "kein-uuid-ordner")
	for _, d := range []string{orphanOld, orphanNew} {
		e.must(os.MkdirAll(filepath.Join(attachments.UploadDir, mailinDir, d), 0o750))
	}
	e.must(os.MkdirAll(foreign, 0o750))
	t.Cleanup(func() {
		for _, d := range []string{orphanOld, orphanNew, "kein-uuid-ordner"} {
			_ = os.RemoveAll(filepath.Join(attachments.UploadDir, mailinDir, d))
		}
	})
	past := time.Now().Add(-72 * time.Hour)
	e.must(os.Chtimes(filepath.Join(attachments.UploadDir, mailinDir, orphanOld), past, past))
	e.must(os.Chtimes(foreign, past, past))

	// Einstellungsseite: Lauf nur mit Recht; Lauf per Knopf
	admin := e.person("mailadmR", permMailinAdmin)
	e.warm()
	w := e.serve("/mailin/settings/purge", e.h.MailinPurgeNow, e.req("POST", "/mailin/settings/purge", admin, url.Values{}))
	if w.Code != http.StatusSeeOther {
		t.Fatalf("aufräumen: %d %s", w.Code, w.Body.String())
	}

	// offene, alte Mail: verworfen ohne Text und Datei; junge bleibt offen
	if st, why := e.statusByID(reviewOld); st != "discarded" || why != "expired" {
		t.Fatalf("alte offene Mail: %s/%s", st, why)
	}
	if e.count(`SELECT count(*) FROM mailin_messages WHERE id = $1::uuid AND body = '' AND subject = '' AND from_name = ''`, reviewOld) != 1 || e.hasFile(reviewOld) {
		t.Fatal("verworfene Mail behielt Text oder Datei")
	}
	if e.count(`SELECT count(*) FROM mailin_attachments WHERE message_id = $1::uuid AND filepath = ''`, reviewOld) != 1 {
		t.Fatal("Anhang der abgelaufenen Mail noch mit Pfad")
	}
	if st, _ := e.statusByID(reviewNew); st != "review" || !e.hasFile(reviewNew) {
		t.Fatalf("junge offene Mail angefasst: %s", st)
	}
	// verworfen: alte gelöscht (Zeile, Anhang, Ordner), junge bleibt
	if e.count(`SELECT count(*) FROM mailin_messages WHERE id = $1::uuid`, discOld) != 0 || e.hasFile(discOld) ||
		e.count(`SELECT count(*) FROM mailin_attachments WHERE message_id = $1::uuid`, discOld) != 0 {
		t.Fatal("alte verworfene Mail nicht ganz gelöscht")
	}
	if e.count(`SELECT count(*) FROM mailin_messages WHERE id = $1::uuid`, discNew) != 1 {
		t.Fatal("junge verworfene Mail gelöscht")
	}
	// die gerade erst verworfene (abgelaufene) Mail wird erst nach der Frist für Verworfene gelöscht
	if e.count(`SELECT count(*) FROM mailin_messages WHERE id = $1::uuid`, reviewOld) != 1 {
		t.Fatal("abgelaufene Mail sofort gelöscht")
	}
	// angelegt: Nachweis nach 100 Tagen weg, der Vorgang samt Anhang bleibt; jüngerer Nachweis bleibt samt Datei
	if e.count(`SELECT count(*) FROM mailin_messages WHERE id = $1::uuid`, keepMsg) != 0 {
		t.Fatal("alter Nachweis nicht gelöscht")
	}
	if e.count(`SELECT count(*) FROM tickets WHERE id = $1::uuid`, keepTicket) != 1 ||
		e.count(`SELECT count(*) FROM attachments WHERE ref_type = 'ticket' AND ref_id = $1::uuid AND filename = 'bleibt.pdf'`, keepTicket) != 1 {
		t.Fatal("Vorgang oder Anhang am Vorgang mit gelöscht")
	}
	if e.count(`SELECT count(*) FROM mailin_messages WHERE id = $1::uuid`, credNew) != 1 || !e.hasFile(credNew) {
		t.Fatal("jüngerer Nachweis angefasst")
	}
	// Ordner ohne Mail
	if _, err := os.Stat(filepath.Join(attachments.UploadDir, mailinDir, orphanOld)); err == nil {
		t.Fatal("alter verwaister Ordner geblieben")
	}
	if _, err := os.Stat(filepath.Join(attachments.UploadDir, mailinDir, orphanNew)); err != nil {
		t.Fatal("junger Ordner entfernt")
	}
	if _, err := os.Stat(foreign); err != nil {
		t.Fatal("fremder Ordnername entfernt")
	}
	// Ergebnis steht in den Einstellungen
	if got := e.h.mailinPurgeLastText(e.ctx, "de"); !strings.Contains(got, "Letzter Lauf") {
		t.Fatalf("Ergebnis des Laufs: %q", got)
	}

	// 0 = nie: nichts mehr anfassen
	e.must(e.h.setAppSetting(ctx, keyKeepReview, "0"))
	e.must(e.h.setAppSetting(ctx, keyKeepDiscarded, "0"))
	e.must(e.h.setAppSetting(ctx, keyKeepCreated, "0"))
	res, err := e.h.mailinPurge(ctx)
	e.must(err)
	if res.Expired != 0 || res.Discarded != 0 || res.Created != 0 {
		t.Fatalf("mit 0 Tagen: %+v", res)
	}

	// Fristen speichern: ungültige Werte werden abgewiesen
	form := url.Values{"keep_review_days": {"7"}, "keep_discarded_days": {"8"}, "keep_created_days": {"9"}}
	if w := e.serve("/mailin/settings/keep", e.h.MailinKeepSave, e.req("POST", "/mailin/settings/keep", admin, form)); w.Code != http.StatusSeeOther {
		t.Fatalf("Fristen: %d", w.Code)
	}
	if k := e.h.mailinKeepSettings(ctx); k != (mailinKeep{7, 8, 9}) {
		t.Fatalf("gespeichert: %+v", k)
	}
	for _, bad := range []string{"-1", "3651", "abc", ""} {
		form.Set("keep_review_days", bad)
		if w := e.serve("/mailin/settings/keep", e.h.MailinKeepSave, e.req("POST", "/mailin/settings/keep", admin, form)); w.Code != http.StatusConflict {
			t.Fatalf("Frist %q: %d", bad, w.Code)
		}
	}
	if k := e.h.mailinKeepSettings(ctx); k.ReviewDays != 7 {
		t.Fatalf("ungültige Frist gespeichert: %+v", k)
	}
	_ = reviewNew
}

func (e *mailinEnv) statusByID(id string) (status, reason string) {
	e.t.Helper()
	e.must(e.pool.QueryRow(e.ctx, `SELECT status, reason FROM mailin_messages WHERE id = $1::uuid`, id).Scan(&status, &reason))
	return
}

func TestMailinE2PurgeTickClaimIntegration(t *testing.T) {
	e := newMailinEnv(t, false)
	ctx := context.Background()
	t.Cleanup(func() { _, _ = e.pool.Exec(ctx, `DELETE FROM app_settings WHERE key IN ('mailin.purge_at', 'mailin.purge_last')`) })
	e.exec(`DELETE FROM app_settings WHERE key IN ('mailin.purge_at', 'mailin.purge_last')`)
	e.h.mailinPurgeTick(ctx)
	first := e.h.appSetting(ctx, keyPurgeLast, "")
	if first == "" {
		t.Fatal("erster Lauf blieb aus")
	}
	e.exec(`UPDATE app_settings SET value = 'leer' WHERE key = $1`, keyPurgeLast)
	e.h.mailinPurgeTick(ctx)
	if got := e.h.appSetting(ctx, keyPurgeLast, ""); got != "leer" {
		t.Fatalf("zweiter Lauf am selben Tag: %q", got)
	}
	e.exec(`UPDATE app_settings SET updated_at = now() - interval '24 hours' WHERE key = $1`, keyPurgeAt)
	e.h.mailinPurgeTick(ctx)
	if got := e.h.appSetting(ctx, keyPurgeLast, ""); got == "leer" {
		t.Fatal("Lauf nach 24 Stunden blieb aus")
	}
}
