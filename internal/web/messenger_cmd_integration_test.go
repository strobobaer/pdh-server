//go:build integration

// Telegram M2 gegen eine echte PostgreSQL: /melden, /status, Antwort = Kommentar. Nur mit Attrappe, nie mit einem echten Bot.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run MessengerCommands ./internal/web/
package web

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/messenger"
	"pdh/internal/core/users"
	"pdh/internal/modules/faults"
	"pdh/internal/modules/tickets"
)

type cmdEnv struct {
	*msgrEnv
	role         string
	deptA, deptB string
	infraA       string
	infraB       string
}

func newCmdEnv(t *testing.T) *cmdEnv {
	m := newMsgrEnv(t)
	m.h.faults = faults.NewService(faults.NewRepository(m.pool), nil)
	m.h.tickets = tickets.NewService(tickets.NewRepository(m.pool))
	m.h.userByIDFn = func(ctx context.Context, id string) (*users.User, error) {
		var role string
		if err := m.pool.QueryRow(ctx, `SELECT role FROM users WHERE id = $1::uuid`, id).Scan(&role); err != nil {
			return nil, err
		}
		return &users.User{ID: id, Role: users.Role(role)}, nil
	}
	e := &cmdEnv{msgrEnv: m}
	e.deptA, e.deptB = m.dept("DA"), m.dept("DB")
	e.infraA, e.infraB = m.infra("PresseA ", e.deptA, ""), m.infra("PresseB ", e.deptB, "")
	// Rolle in Abteilung A: die Sicht der Person endet an der Abteilung
	e.role = "tg" + m.sfx
	m.exec(`INSERT INTO roles (key, label, level, department_id) VALUES ($1, 'TG', 10, $2::uuid)`, e.role, e.deptA)
	t.Cleanup(func() { _, _ = m.pool.Exec(context.Background(), `DELETE FROM roles WHERE key = $1`, e.role) })
	return e
}

// person legt eine gekoppelte Person an (Rechte als Einzelrechte überall) und liefert Kennung und Chat.
func (e *cmdEnv) person(name, role string, perms ...string) (uid, chat string) {
	e.t.Helper()
	uid = e.user(name, role, false)
	for _, p := range perms {
		e.grant(uid, p, "", true)
	}
	e.warm()
	chat = e.chat("chat" + name)
	e.send(chat, "/start "+e.code(uid, 10*time.Minute, false))
	if e.linkCount(uid) != 1 {
		e.t.Fatalf("%s: Kopplung fehlt", name)
	}
	return uid, chat
}

func (e *cmdEnv) linkID(uid string) string {
	return e.id(`SELECT id::text FROM messenger_links WHERE user_id = $1::uuid`, uid)
}

// resetRate hebt die Eingangsbremse der Person auf (ohne Kopplung gibt es nichts zu tun).
func (e *cmdEnv) resetRate(uid string) {
	var id string
	if e.pool.QueryRow(e.ctx, `SELECT id::text FROM messenger_links WHERE user_id = $1::uuid`, uid).Scan(&id) == nil {
		msgrInRate.Reset(id)
	}
}

// say sendet eine Nachricht und hebt die Eingangsbremse auf (Tests schicken viele Nachrichten hintereinander).
func (e *cmdEnv) say(uid, chat, text string) string {
	e.t.Helper()
	e.resetRate(uid)
	e.send(chat, text)
	return e.last()
}

func (e *cmdEnv) reply(uid, chat, text, to string, media bool) string {
	e.t.Helper()
	e.resetRate(uid)
	e.n++
	e.h.messengerHandle(e.ctx, e.fake, e.row, messenger.Update{ID: e.n, Chat: chat, Text: text, Private: true, ReplyTo: to, Media: media})
	return e.last()
}

// sentID: Kennung der letzten Bot-Nachricht zu einem Vorgang dieser Art an die Person.
func (e *cmdEnv) sentID(uid, refType string) string {
	e.t.Helper()
	return e.id(`SELECT o.ext_id FROM messenger_outbox o WHERE o.link_id = $1::uuid AND o.ref_type = $2 AND o.state = 'sent' ORDER BY o.created_at DESC LIMIT 1`, e.linkID(uid), refType)
}

func (e *cmdEnv) count(q string, args ...any) int {
	e.t.Helper()
	var n int
	e.must(e.pool.QueryRow(e.ctx, q, args...).Scan(&n))
	return n
}

func TestMessengerCommandsReportIntegration(t *testing.T) {
	e := newCmdEnv(t)
	alice, ca := e.person("ta", e.role, "messenger.use", "messenger.report", "faults.view", "faults.edit", "tickets.view", "tickets.edit")

	// ohne /melden: Freitext ist kein Befehl, nur die Hilfe kommt (und nichts wird angelegt)
	if got := e.say(alice, ca, "Pumpe kaputt"); got != messenger.Bot("de", "help") {
		t.Fatalf("Freitext: %q", got)
	}
	if !strings.Contains(messenger.Bot("de", "help"), "/melden") {
		t.Fatal("Hilfe nennt /melden nicht")
	}

	// Störung melden: Anlage suchen (nur die in der Sicht), Art wählen, Text
	if got := e.say(alice, ca, "/melden"); got != messenger.Bot("de", "askasset") {
		t.Fatalf("/melden: %q", got)
	}
	if got := e.say(alice, ca, "zzzz"+e.sfx); got != messenger.Bot("de", "assetnone") {
		t.Fatalf("unbekannte Anlage: %q", got)
	}
	got := e.say(alice, ca, e.sfx) // trifft PresseA und PresseB; B liegt in einer fremden Abteilung
	if !strings.Contains(got, "PresseA") || strings.Contains(got, "PresseB") {
		t.Fatalf("Anlagenwahl: %q", got)
	}
	if got := e.say(alice, ca, "x"); !strings.Contains(got, "PresseA") { // „x“ ist weder 1 noch 2: Frage wiederholen
		t.Fatalf("Art wiederholen: %q", got)
	}
	if got := e.say(alice, ca, "1"); !strings.Contains(got, "PresseA") || got == messenger.Bot("de", "askkind") {
		t.Fatalf("Text erfragen: %q", got)
	}
	if got := e.say(alice, ca, "ab"); got != messenger.Bot("de", "textshort") {
		t.Fatalf("zu kurz: %q", got)
	}
	got = e.say(alice, ca, "Pumpe leckt <b>stark</b>\nzweite Zeile")
	if !strings.Contains(got, "ST-") {
		t.Fatalf("keine Vorgangsnummer in der Bestätigung: %q", got)
	}
	var fid, title, desc, origin, by string
	e.must(e.pool.QueryRow(e.ctx, `SELECT id::text, title, description, origin, created_by::text FROM faults WHERE infrastructure_id = $1::uuid AND created_by = $2::uuid`, e.infraA, alice).Scan(&fid, &title, &desc, &origin, &by))
	if origin != "telegram" || by != alice || title != "Pumpe leckt <b>stark</b>" || !strings.Contains(desc, "zweite Zeile") || !strings.Contains(desc, "Telegram") {
		t.Fatalf("Störung: origin=%q by=%q title=%q desc=%q", origin, by, title, desc)
	}
	if nr := e.id(`SELECT 'ST-' || lpad(number::text, 4, '0') FROM faults WHERE id = $1::uuid`, fid); !strings.Contains(got, nr) {
		t.Fatalf("Nummer %s fehlt in %q", nr, got)
	}
	// der Dialog ist zu Ende: weiterer Text ist wieder Freitext
	if got := e.say(alice, ca, "Pumpe"); got != messenger.Bot("de", "help") {
		t.Fatalf("nach der Meldung: %q", got)
	}

	// Ticket melden, mit Anlage gleich im Befehl
	if got := e.say(alice, ca, "/melden PresseA "+e.sfx); !strings.Contains(got, "PresseA") {
		t.Fatalf("/melden mit Anlage: %q", got)
	}
	e.say(alice, ca, "2")
	if got := e.say(alice, ca, "Licht defekt"); !strings.Contains(got, "TK-") {
		t.Fatalf("Ticket: %q", got)
	}
	if n := e.count(`SELECT count(*) FROM tickets WHERE infrastructure_id = $1::uuid AND created_by = $2::uuid AND origin = 'telegram'`, e.infraA, alice); n != 1 {
		t.Fatalf("Tickets: %d", n)
	}

	// abbrechen
	e.say(alice, ca, "/melden")
	if got := e.say(alice, ca, "/abbrechen"); got != messenger.Bot("de", "cancelled") {
		t.Fatalf("abbrechen: %q", got)
	}
	if got := e.say(alice, ca, "/abbrechen"); got != messenger.Bot("de", "nodialog") {
		t.Fatalf("abbrechen ohne Dialog: %q", got)
	}

	// die fremde Anlage B ist nicht meldbar, auch nicht mit genauem Namen
	nameB := e.id(`SELECT name FROM infrastructure WHERE id = $1::uuid`, e.infraB)
	e.say(alice, ca, "/melden")
	if got := e.say(alice, ca, nameB); got != messenger.Bot("de", "assetnone") {
		t.Fatalf("fremde Abteilung: %q", got)
	}
	e.say(alice, ca, "/abbrechen")
	// Sonderzeichen der Suche gelten wörtlich
	e.say(alice, ca, "/melden")
	if got := e.say(alice, ca, "%"); got != messenger.Bot("de", "assetnone") {
		t.Fatalf("Platzhalter wirkt: %q", got)
	}
	e.say(alice, ca, "/abbrechen")

	// Bremse: höchstens 5 Meldungen je Stunde (zwei sind schon angelegt)
	for i := 0; i < 3; i++ {
		e.say(alice, ca, "/melden PresseA "+e.sfx)
		e.say(alice, ca, "1")
		if got := e.say(alice, ca, fmt.Sprintf("Meldung Nummer %d", i)); !strings.Contains(got, "ST-") {
			t.Fatalf("Meldung %d: %q", i, got)
		}
	}
	e.say(alice, ca, "/melden PresseA "+e.sfx)
	e.say(alice, ca, "1")
	if got := e.say(alice, ca, "eine zu viel"); got != messenger.Bot("de", "reportrate") {
		t.Fatalf("Bremse: %q", got)
	}
	if n := e.count(`SELECT count(*) FROM faults WHERE created_by = $1::uuid AND description LIKE '%eine zu viel%'`, alice); n != 0 {
		t.Fatal("trotz Bremse angelegt")
	}
}

func TestMessengerCommandsReportRightsIntegration(t *testing.T) {
	e := newCmdEnv(t)
	// ohne Vorgangsrechte im PDH, ohne Recht messenger.report, Betrachter
	noRec, cr := e.person("tv", e.role, "messenger.use", "messenger.report")
	noPerm, cn := e.person("tn", e.role, "messenger.use", "faults.view", "faults.edit")
	viewer, cw := e.person("tw", "viewer", "messenger.use", "messenger.report", "faults.view", "faults.edit")
	// das Recht messenger.report ist da: der Dialog startet, aber an keiner Anlage darf gemeldet werden
	if got := e.say(noRec, cr, "/melden"); got != messenger.Bot("de", "askasset") {
		t.Fatalf("ohne Vorgangsrechte: %q", got)
	}
	if got := e.say(noRec, cr, e.sfx); got != messenger.Bot("de", "assetnone") {
		t.Fatalf("ohne Vorgangsrechte, Suche: %q", got)
	}
	if got := e.say(noPerm, cn, "/melden"); got != messenger.Bot("de", "noreport") {
		t.Fatalf("ohne messenger.report: %q", got)
	}
	if got := e.say(viewer, cw, "/melden"); got != messenger.Bot("de", "noreport") {
		t.Fatalf("Betrachter: %q", got)
	}
	if n := e.count(`SELECT count(*) FROM faults WHERE created_by = ANY($1::uuid[]) AND origin = 'telegram'`, []string{noRec, noPerm, viewer}); n != 0 {
		t.Fatalf("ohne Recht wurde angelegt: %d", n)
	}	// ungekoppelt: jeder Befehl endet in „bitte koppeln“
	for _, txt := range []string{"/status", "/melden", "/melden PresseA", "Hallo"} {
		e.send(e.chat("fremd"), txt)
		if e.last() != messenger.Bot("de", "needpair") && txt != "Hallo" { // Fremde bekommen höchstens eine Antwort je Stunde
			t.Fatalf("ungekoppelt %q: %q", txt, e.last())
		}
	}
	e.n++
	e.h.messengerHandle(e.ctx, e.fake, e.row, messenger.Update{ID: e.n, Chat: e.chat("fremd2"), Text: "x", Private: true, ReplyTo: "1"})
	if e.last() != messenger.Bot("de", "needpair") {
		t.Fatalf("Antwort ohne Kopplung: %q", e.last())
	}
	// gesperrte Kopplung: wie ungekoppelt
	e.exec(`UPDATE messenger_links SET state = 'blocked', address_enc = '', address_hash = NULL WHERE user_id = $1::uuid`, noPerm)
	if got := e.say(noPerm, cn, "/status"); got == "" {
		// say liest linkID: Zeile bleibt, Chat ist aber nicht mehr bekannt
		t.Log("keine Antwort")
	}
	if n := e.count(`SELECT count(*) FROM messenger_inbox WHERE channel = 'telegram' AND kind = 'status' AND link_id = (SELECT id FROM messenger_links WHERE user_id = $1::uuid)`, noPerm); n != 0 {
		t.Fatal("gesperrte Kopplung bearbeitet Befehle")
	}
}

func TestMessengerCommandsStatusIntegration(t *testing.T) {
	e := newCmdEnv(t)
	alice, ca := e.person("sa", e.role, "messenger.use", "messenger.report", "faults.view", "faults.edit", "tickets.view", "tickets.edit")
	other := e.user("so", e.role, false)
	if got := e.say(alice, ca, "/status"); got != messenger.Bot("de", "statusnone") {
		t.Fatalf("leer: %q", got)
	}
	mkFault := func(title, sev, due string) string {
		return e.id(`INSERT INTO faults (title, description, severity, status, infrastructure_id, assigned_to, created_by, due_date)
			VALUES ($1, '', $2, 'in_progress', $3::uuid, $4::uuid, $5::uuid, `+due+`) RETURNING 'ST-' || lpad(number::text, 4, '0')`, title+" "+e.sfx, sev, e.infraA, alice, other)
	}
	low := mkFault("Niedrig", "low", "now() + interval '1 day'")
	high := mkFault("Hoch", "high", "now() + interval '5 days'")
	tk := e.id(`INSERT INTO tickets (title, priority, status, assigned_to, created_by, due_date) VALUES ($1, 'medium', 'open', $2::uuid, $3::uuid, now() + interval '2 days')
		RETURNING 'TK-' || lpad(number::text, 4, '0')`, "Mittel "+e.sfx, alice, other)
	got := e.say(alice, ca, "/status")
	i1, i2, i3 := strings.Index(got, high), strings.Index(got, low), strings.Index(got, tk)
	if i1 < 0 || i2 < 0 || i3 < 0 || !(i1 < i2 && i2 < i3) {
		t.Fatalf("Reihenfolge hoch, fällig +1, fällig +2 erwartet: %q", got)
	}
	if strings.Contains(got, "Niedrig") || strings.Contains(got, e.sfx) {
		t.Fatalf("Titel in der Antwort ohne den Schalter: %q", got)
	}
	// selbst gemeldet (ohne Zuweisung) steht auch da, und nur einmal
	e.say(alice, ca, "/melden PresseA "+e.sfx)
	e.say(alice, ca, "1")
	conf := e.say(alice, ca, "Selbst gemeldet")
	own := e.id(`SELECT 'ST-' || lpad(number::text, 4, '0') FROM faults WHERE created_by = $1::uuid AND origin = 'telegram'`, alice)
	got = e.say(alice, ca, "/status")
	if strings.Count(got, own) != 1 || !strings.Contains(conf, own) {
		t.Fatalf("selbst gemeldet fehlt oder doppelt: %q", got)
	}
	// über zehn: der Rest steht als Zahl
	for i := 0; i < 11; i++ {
		e.exec(`INSERT INTO tickets (title, priority, status, assigned_to, created_by) VALUES ($1, 'low', 'open', $2::uuid, $3::uuid)`, fmt.Sprintf("Viele %d %s", i, e.sfx), alice, other)
	}
	got = e.say(alice, ca, "/status")
	if n := strings.Count(got, "\n• "); n != 10 || !strings.Contains(got, "weitere") {
		t.Fatalf("zehn Zeilen und Rest erwartet (%d): %q", n, got)
	}
	// Vorgänge anderer ohne Bezug fehlen
	foreign := e.id(`INSERT INTO tickets (title, priority, status, created_by) VALUES ($1, 'high', 'open', $2::uuid) RETURNING 'TK-' || lpad(number::text, 4, '0')`, "Fremd "+e.sfx, other)
	if got = e.say(alice, ca, "/status"); strings.Contains(got, foreign) {
		t.Fatal("fremder Vorgang in /status")
	}
	// Titel nur mit dem Schalter „Titel in Nachrichten“
	e.row.ShowTitles = true
	if got = e.say(alice, ca, "/status"); !strings.Contains(got, "Hoch "+e.sfx) {
		t.Fatalf("Titel mit Schalter fehlt: %q", got)
	}
	// zu viele Nachrichten je Minute: der Überschuss wird still verworfen
	e.row.ShowTitles = false
	msgrInRate.Reset(e.linkID(alice))
	before := len(e.fake.Messages())
	for i := 0; i < 30; i++ {
		e.send(ca, "/status")
	}
	if sent := len(e.fake.Messages()) - before; sent != 20 {
		t.Fatalf("Eingangsbremse: %d Antworten, erwartet 20", sent)
	}
}

func TestMessengerCommandsReplyCommentIntegration(t *testing.T) {
	e := newCmdEnv(t)
	alice, ca := e.person("ca", e.role, "messenger.use", "messenger.report", "faults.view", "faults.edit", "tickets.view", "tickets.edit")
	bob, cb := e.person("cb", e.role, "messenger.use", "messenger.report", "faults.view", "faults.edit", "tickets.view", "tickets.edit")
	e.say(alice, ca, "/melden PresseA "+e.sfx)
	e.say(alice, ca, "1")
	conf := e.say(alice, ca, "Band läuft schief")
	fid := e.id(`SELECT id::text FROM faults WHERE created_by = $1::uuid`, alice)
	ext := e.sentID(alice, "fault")
	comments := func(id string) int { return e.count(`SELECT count(*) FROM fault_comments WHERE fault_id = $1::uuid`, id) }

	// Antwort auf die Bestätigung = Kommentar im Namen der Person, Herkunft sichtbar
	if got := e.reply(alice, ca, "Habe nachgesehen <i>Lager</i>", ext, false); !strings.Contains(got, "ST-") || got == messenger.Bot("de", "commentno") {
		t.Fatalf("Kommentar: %q (Bestätigung war %q)", got, conf)
	}
	var text, by string
	e.must(e.pool.QueryRow(e.ctx, `SELECT text, user_id::text FROM fault_comments WHERE fault_id = $1::uuid`, fid).Scan(&text, &by))
	if by != alice || text != "(über Telegram) Habe nachgesehen <i>Lager</i>" {
		t.Fatalf("Kommentar gespeichert: %q von %q", text, by)
	}
	// Foto dazu: der Text zählt, ein Hinweis sagt, dass das Foto fehlt
	if got := e.reply(alice, ca, "Foto folgt", ext, true); !strings.Contains(got, messenger.Bot("de", "media")) {
		t.Fatalf("Foto-Hinweis: %q", got)
	}
	// leere Antwort (nur Foto): nichts wird gespeichert
	n := comments(fid)
	if got := e.reply(alice, ca, "", ext, true); got != messenger.Bot("de", "textshort") || comments(fid) != n {
		t.Fatalf("leere Antwort: %q", got)
	}
	// Antwort einer anderen Person auf diese Nachricht: gehört nicht zu ihrer Kopplung
	if got := e.reply(bob, cb, "Ich auch", ext, false); got != messenger.Bot("de", "replyunknown") || comments(fid) != n {
		t.Fatalf("fremde Nachricht: %q", got)
	}
	// Antwort auf eine Nachricht ohne Vorgang (Kopplungsbestätigung)
	if got := e.reply(alice, ca, "Danke", "1", false); got != messenger.Bot("de", "replyunknown") {
		t.Fatalf("ohne Vorgang: %q", got)
	}
	// Vorgang in fremder Abteilung: Hinweis war an sie gegangen, aber sie darf ihn nicht (mehr) sehen
	foreign := e.id(`INSERT INTO faults (title, description, severity, status, infrastructure_id, created_by) VALUES ($1, '', 'low', 'detected', $2::uuid, $3::uuid) RETURNING id::text`,
		"FremdB "+e.sfx, e.infraB, bob)
	e.exec(`INSERT INTO messenger_outbox (link_id, event_kind, ref_type, ref_id, state, sent_at, ext_id, dedupe_key)
		VALUES ($1::uuid, 'alarm', 'fault', $2::uuid, 'sent', now(), '9001', 'x:9001')`, e.linkID(alice), foreign)
	if got := e.reply(alice, ca, "Darf ich nicht", "9001", false); got != messenger.Bot("de", "commentno") || comments(foreign) != 0 {
		t.Fatalf("Abteilungsgrenze: %q (%d Kommentare)", got, comments(foreign))
	}
	// ... als Beteiligte(r) schon
	e.exec(`UPDATE faults SET assigned_to = $2::uuid WHERE id = $1::uuid`, foreign, alice)
	if got := e.reply(alice, ca, "Bin zugewiesen", "9001", false); !strings.Contains(got, "ST-") || comments(foreign) != 1 {
		t.Fatalf("Beteiligte: %q (%d)", got, comments(foreign))
	}
	// archivierte Vorgänge nehmen nichts mehr an
	e.exec(`UPDATE faults SET status = 'resolved', archived_at = now() WHERE id = $1::uuid`, foreign)
	if got := e.reply(alice, ca, "zu spät", "9001", false); got != messenger.Bot("de", "commentno") || comments(foreign) != 1 {
		t.Fatalf("archiviert: %q", got)
	}
	// Recht messenger.report entzogen (Einzelverbot): keine Kommentare mehr, Meldungen auch nicht
	e.exec(`UPDATE user_permissions SET granted = false WHERE user_id = $1::uuid AND permission_id = (SELECT id FROM permissions WHERE key = 'messenger.report')`, alice)
	e.warm()
	n = comments(fid)
	if got := e.reply(alice, ca, "nach dem Entzug", ext, false); got != messenger.Bot("de", "commentno") || comments(fid) != n {
		t.Fatalf("Recht entzogen: %q", got)
	}
	if got := e.say(alice, ca, "/melden"); got != messenger.Bot("de", "noreport") {
		t.Fatalf("Meldung ohne Recht: %q", got)
	}
	// Kopplung gelöst: keine Antwort wirkt mehr
	e.say(alice, ca, "/stopp")
	if got := e.reply(alice, ca, "noch da?", ext, false); got != messenger.Bot("de", "needpair") || comments(fid) != n {
		t.Fatalf("nach /stopp: %q", got)
	}
}

// Hinweise tragen die Vorgangsnummer, auch ohne Titel; die Bremse für Kommentare je Person greift.
func TestMessengerCommandsNoticeNumberAndCommentRateIntegration(t *testing.T) {
	e := newCmdEnv(t)
	alice, ca := e.person("na", e.role, "messenger.use", "messenger.report", "faults.view", "faults.edit")
	e.exec(`UPDATE messenger_prefs SET enabled = true WHERE user_id = $1::uuid`, alice) // (kann leer sein)
	e.exec(`INSERT INTO messenger_prefs (user_id, channel, event_kind, enabled) VALUES ($1::uuid, 'telegram', 'alarm', true)
		ON CONFLICT (user_id, channel, event_kind) DO UPDATE SET enabled = true`, alice)
	other := e.user("no", e.role, false)
	fid := e.id(`INSERT INTO faults (title, description, severity, status, infrastructure_id, created_by) VALUES ($1, '', 'low', 'detected', $2::uuid, $3::uuid) RETURNING id::text`,
		"Geheim "+e.sfx, e.infraA, other)
	nr := e.id(`SELECT 'ST-' || lpad(number::text, 4, '0') FROM faults WHERE id = $1::uuid`, fid)
	e.h.messengerNotify(e.ctx, msgEvAlarm, "fault", fid, "", []string{alice})
	e.h.messengerSendDue(e.ctx)
	var notice string
	for _, m := range e.fake.Messages() {
		if m.To == ca && strings.Contains(m.Text, "Neue Meldung") {
			notice = m.Text
		}
	}
	if !strings.Contains(notice, nr) || strings.Contains(notice, "Geheim") {
		t.Fatalf("Hinweis ohne Nummer oder mit Titel: %q", notice)
	}
	// Antwort auf den Hinweis = Kommentar (Hinweise und Bestätigungen laufen über dieselbe Tabelle)
	ext := e.sentID(alice, "fault")
	if got := e.reply(alice, ca, "Ich übernehme", ext, false); !strings.Contains(got, nr) {
		t.Fatalf("Antwort auf Hinweis: %q", got)
	}
	// Kommentare je Stunde: höchstens 30
	for i := 0; i < 29; i++ {
		e.reply(alice, ca, fmt.Sprintf("Kommentar %d", i), ext, false)
	}
	if got := e.reply(alice, ca, "einer zu viel", ext, false); got != messenger.Bot("de", "slow") {
		t.Fatalf("Kommentarbremse: %q", got)
	}
}
