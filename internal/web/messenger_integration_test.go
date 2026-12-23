//go:build integration

// Messenger (Telegram): Kopplung, Fälschungsversuche, Ausgang. Nur mit Attrappe, nie mit einem echten Bot.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run Messenger ./internal/web/
package web

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/messenger"
)

type msgrEnv struct {
	*atEnv
	h    *Handler
	fake *messenger.Fake
	row  msgrChannelRow
	n    int64
}

func newMsgrEnv(t *testing.T) *msgrEnv {
	e := newATEnv(t)
	e.warm()
	e.exec(`UPDATE messenger_channels SET enabled = true, show_titles = false WHERE kind = 'telegram'`)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `UPDATE messenger_channels SET enabled = false, show_titles = false WHERE kind = 'telegram'`)
		_, _ = e.pool.Exec(bg, `DELETE FROM messenger_inbox WHERE ext_id LIKE $1`, "%"+e.sfx)
	})
	f := &messenger.Fake{}
	h := &Handler{db: e.pool, rbac: e.rb, jwtSecret: "test-geheim"}
	h.messenger.channel = func(string) messenger.Channel { return f }
	row, err := h.msgrLoadChannel(e.ctx, messenger.KindTelegram)
	e.must(err)
	return &msgrEnv{atEnv: e, h: h, fake: f, row: row, n: time.Now().UnixNano() % 1_000_000_000}
}

// chat liefert eine frische Chat-Kennung.
func (m *msgrEnv) chat(name string) string { return name + m.sfx }

// code legt einen Einmal-Code für eine Person an (wie die Seite „Meine Kanäle“).
func (m *msgrEnv) code(uid string, valid time.Duration, assigned bool) string {
	m.t.Helper()
	c, err := messenger.NewCode()
	m.must(err)
	m.exec(`INSERT INTO messenger_codes (user_id, channel, code_hash, enable_assigned, expires_at)
		VALUES ($1::uuid, 'telegram', $2, $3, now() + $4::interval)`, uid, messenger.CodeHash(c), assigned, fmt.Sprintf("%d seconds", int(valid.Seconds())))
	m.t.Cleanup(func() { _, _ = m.pool.Exec(context.Background(), `DELETE FROM messenger_codes WHERE user_id = $1::uuid`, uid) })
	return c
}

// send spielt eine Telegram-Nachricht ein.
func (m *msgrEnv) send(chat, text string) {
	m.n++
	m.h.messengerHandle(m.ctx, m.fake, m.row, messenger.Update{ID: m.n, Chat: chat, Text: text, Private: true})
}

func (m *msgrEnv) linkCount(uid string) int {
	var n int
	m.must(m.pool.QueryRow(m.ctx, `SELECT count(*) FROM messenger_links WHERE user_id = $1::uuid`, uid).Scan(&n))
	return n
}

func (m *msgrEnv) last() string {
	ms := m.fake.Messages()
	if len(ms) == 0 {
		return ""
	}
	return ms[len(ms)-1].Text
}

func TestMessengerPairingIntegration(t *testing.T) {
	m := newMsgrEnv(t)
	alice := m.user("ma", "viewer", false)
	bob := m.user("mb", "viewer", false)
	ca, cb := m.chat("chatA"), m.chat("chatB")

	// ohne Code, Gruppe und Bot: keine Kopplung
	m.send(ca, "hallo")
	if m.linkCount(alice) != 0 || m.last() != messenger.Bot("de", "needpair") {
		t.Fatalf("Fremder Chat ohne Code muss abgewiesen werden, Antwort %q", m.last())
	}

	// falscher Code
	m.send(ca, "/start ABCDEFGH")
	if m.linkCount(alice) != 0 || m.last() != messenger.Bot("de", "badcode") {
		t.Fatalf("falscher Code: Antwort %q", m.last())
	}

	// abgelaufener Code
	old := m.code(alice, -time.Minute, true)
	m.send(ca, "/start "+old)
	if m.linkCount(alice) != 0 {
		t.Fatal("abgelaufener Code darf nicht koppeln")
	}

	// richtiger Code koppelt, schaltet „zugewiesen“ ein, nichts sonst
	good := m.code(alice, 10*time.Minute, true)
	m.send(ca, "/start "+good)
	if m.linkCount(alice) != 1 {
		t.Fatal("richtiger Code muss koppeln")
	}
	var prefs string
	m.must(m.pool.QueryRow(m.ctx, `SELECT COALESCE(string_agg(event_kind, ',' ORDER BY event_kind), '') FROM messenger_prefs WHERE user_id = $1::uuid AND enabled`, alice).Scan(&prefs))
	if prefs != "assigned" {
		t.Fatalf("nur „zugewiesen“ darf an sein, ist %q", prefs)
	}
	// die Adresse steht nie im Klartext in der Datenbank
	var plain int
	m.must(m.pool.QueryRow(m.ctx, `SELECT count(*) FROM messenger_links WHERE address_enc LIKE '%' || $1 || '%' OR address_hash LIKE '%' || $1 || '%'`, ca).Scan(&plain))
	if plain != 0 {
		t.Fatal("Chat-Kennung steht im Klartext in der Datenbank")
	}

	// Code ist einmalig: ein zweiter Chat kann ihn nicht erneut nutzen
	m.send(cb, "/start "+good)
	if m.linkCount(bob) != 0 {
		t.Fatal("benutzter Code darf nicht erneut gelten")
	}

	// fremder Chat: Bob versucht mit eigenem Code den Chat von Alice zu übernehmen
	bc := m.code(bob, 10*time.Minute, false)
	m.send(ca, "/start "+bc)
	if m.linkCount(bob) != 0 {
		t.Fatal("ein Chat darf nicht zwei Personen gehören")
	}

	// gesperrte Person (Verwaltung): kann sich nicht neu koppeln
	m.exec(`UPDATE messenger_links SET state = 'blocked', address_enc = '', address_hash = NULL WHERE user_id = $1::uuid`, alice)
	again := m.code(alice, 10*time.Minute, true)
	m.send(m.chat("chatA2"), "/start "+again)
	var st string
	m.must(m.pool.QueryRow(m.ctx, `SELECT state FROM messenger_links WHERE user_id = $1::uuid`, alice).Scan(&st))
	if st != "blocked" {
		t.Fatalf("gesperrte Kopplung muss gesperrt bleiben, ist %q", st)
	}

	// gesperrtes Konto
	m.exec(`UPDATE users SET active = false WHERE id = $1::uuid`, bob)
	m.send(m.chat("chatB2"), "/start "+m.code(bob, 10*time.Minute, false))
	if m.linkCount(bob) != 0 {
		t.Fatal("inaktives Konto darf nicht koppeln")
	}

	// Zeitarbeitskraft nach Einsatzende
	temp := m.user("mt", "viewer", false)
	m.exec(`UPDATE users SET valid_until = CURRENT_DATE - 1 WHERE id = $1::uuid`, temp)
	m.send(m.chat("chatT"), "/start "+m.code(temp, 10*time.Minute, false))
	if m.linkCount(temp) != 0 {
		t.Fatal("abgelaufener Einsatz darf nicht koppeln")
	}

	// Wiederholung desselben Eingangs (gleiche update_id) wird nicht noch einmal verarbeitet
	before := len(m.fake.Messages())
	m.h.messengerHandle(m.ctx, m.fake, m.row, messenger.Update{ID: m.n, Chat: m.chat("chatZ"), Text: "hi", Private: true})
	if len(m.fake.Messages()) != before {
		t.Fatal("doppelter Eingang darf nicht erneut beantwortet werden")
	}
	// Gruppenchats werden ignoriert
	m.n++
	m.h.messengerHandle(m.ctx, m.fake, m.row, messenger.Update{ID: m.n, Chat: m.chat("grp"), Text: "/start " + good, Private: false})
	if len(m.fake.Messages()) != before {
		t.Fatal("Gruppenchat muss ignoriert werden")
	}
}

func TestMessengerOutboxIntegration(t *testing.T) {
	m := newMsgrEnv(t)
	uid := m.user("mo", "viewer", false)
	other := m.user("mp", "viewer", false) // ohne Kopplung
	chat := m.chat("chatO")
	m.send(chat, "/start "+m.code(uid, 10*time.Minute, true))
	if m.linkCount(uid) != 1 {
		t.Fatal("Kopplung fehlt")
	}
	ref := m.id(`SELECT gen_random_uuid()::text`)

	// ohne Kopplung kein Eintrag; mit Kopplung, aber Ereignis aus (alarm): kein Eintrag
	m.h.messengerNotify(m.ctx, msgEvAssigned, "ticket", ref, "", []string{other})
	m.h.messengerNotify(m.ctx, msgEvAlarm, "fault", ref, "", []string{uid})
	var n int
	m.must(m.pool.QueryRow(m.ctx, `SELECT count(*) FROM messenger_outbox`).Scan(&n))
	base := n
	// zugewiesen: genau ein Eintrag, auch bei Wiederholung
	m.h.messengerNotify(m.ctx, msgEvAssigned, "ticket", ref, "", []string{uid, uid})
	m.h.messengerNotify(m.ctx, msgEvAssigned, "ticket", ref, "", []string{uid})
	m.must(m.pool.QueryRow(m.ctx, `SELECT count(*) FROM messenger_outbox`).Scan(&n))
	if n != base+1 {
		t.Fatalf("Hinweis muss genau einmal eingereiht werden (vorher %d, jetzt %d)", base, n)
	}
	m.h.messengerSendDue(m.ctx)
	var found *messenger.FakeMsg
	for _, x := range m.fake.Messages() {
		x := x
		if x.To == chat && strings.Contains(x.Text, "Ticket") {
			found = &x
		}
	}
	if found == nil {
		t.Fatalf("Hinweis wurde nicht gesendet: %+v", m.fake.Messages())
	}
	// ohne Schalter „Titel in Nachrichten“ kein Titel
	title := "GEHEIMER-TITEL-" + m.sfx
	tref := m.id(`INSERT INTO tickets (title, description, created_by) VALUES ($1, '', $2::uuid) RETURNING id::text`, title, uid)
	m.t.Cleanup(func() { _, _ = m.pool.Exec(context.Background(), `DELETE FROM tickets WHERE id = $1::uuid`, tref) })
	m.h.messengerNotify(m.ctx, msgEvAssigned, "ticket", tref, "", []string{uid})
	m.h.messengerSendDue(m.ctx)
	for _, x := range m.fake.Messages() {
		if strings.Contains(x.Text, title) {
			t.Fatalf("Titel darf ohne Schalter nie in der Nachricht stehen: %q", x.Text)
		}
	}

	// gesperrte Person bekommt nichts mehr
	m.exec(`UPDATE users SET active = false WHERE id = $1::uuid`, uid)
	cnt := len(m.fake.Messages())
	m.h.messengerNotify(m.ctx, msgEvAssigned, "ticket", m.id(`SELECT gen_random_uuid()::text`), "", []string{uid})
	m.h.messengerSendDue(m.ctx)
	if len(m.fake.Messages()) != cnt {
		t.Fatal("gesperrtes Konto darf keine Hinweise bekommen")
	}

	// Chat nicht mehr erreichbar (Bot blockiert): Kopplung wird gelöst
	m.exec(`UPDATE users SET active = true WHERE id = $1::uuid`, uid)
	m.fake.FailErr = &messenger.SendError{Permanent: true, Msg: "blocked"}
	m.h.messengerNotify(m.ctx, msgEvAssigned, "ticket", m.id(`SELECT gen_random_uuid()::text`), "", []string{uid})
	m.h.messengerSendDue(m.ctx)
	if m.linkCount(uid) != 0 {
		t.Fatal("unerreichbarer Chat muss die Kopplung lösen")
	}
}

// Firmenlogo im Bot (0.82.377): einmal zur Begrüßung (nach dem Koppeln, /start und /hilfe ohne Kopplung), sonst nie.
func TestMessengerLogoIntegration(t *testing.T) {
	m := newMsgrEnv(t)
	t.Cleanup(func() { _, _ = m.pool.Exec(context.Background(), `DELETE FROM app_settings WHERE key = $1`, keyMessengerLogo) })
	m.exec(`DELETE FROM app_settings WHERE key = $1`, keyMessengerLogo) // Vorgabe: an
	setTestBranding(t, writeTestLogo(t, 300, 150))
	alice := m.user("ml", "viewer", false)
	photos := func() int { return len(m.fake.PhotoList()) }

	// fremder Chat: /start und /hilfe bekommen Logo und Text, eine andere Nachricht nur Text
	m.send(m.chat("lgA"), "/start")
	if photos() != 1 || m.last() != messenger.Bot("de", "needpair") {
		t.Fatalf("/start ohne Kopplung: Bilder %d, Antwort %q", photos(), m.last())
	}
	m.send(m.chat("lgB"), "/hilfe")
	if photos() != 2 {
		t.Fatalf("/hilfe ohne Kopplung: Bilder %d", photos())
	}
	m.send(m.chat("lgC"), "hallo")
	if photos() != 2 {
		t.Fatalf("normaler Text darf kein Logo auslösen: Bilder %d", photos())
	}

	// falscher Code: kein Logo; richtiger Code: Logo vor dem Begrüßungstext
	ca := m.chat("lgD")
	m.send(ca, "/start ABCDEFGH")
	if photos() != 2 || m.last() != messenger.Bot("de", "badcode") {
		t.Fatalf("falscher Code: Bilder %d, Antwort %q", photos(), m.last())
	}
	m.send(ca, "/start "+m.code(alice, 10*time.Minute, false))
	if photos() != 3 || m.linkCount(alice) != 1 || m.last() != messenger.Bot("de", "paired") {
		t.Fatalf("Kopplung: Bilder %d, Antwort %q", photos(), m.last())
	}

	// Benachrichtigungen und Befehle der gekoppelten Person: nie ein Logo
	m.send(ca, "/hilfe")
	m.send(ca, "/status")
	if photos() != 3 {
		t.Fatalf("gekoppelt: kein Logo, Bilder %d", photos())
	}

	// Schalter aus
	m.exec(`INSERT INTO app_settings (key, value) VALUES ($1, '0') ON CONFLICT (key) DO UPDATE SET value = '0'`, keyMessengerLogo)
	m.send(m.chat("lgE"), "/start")
	bob := m.user("ml2", "viewer", false)
	m.send(m.chat("lgF"), "/start "+m.code(bob, 10*time.Minute, false))
	if photos() != 3 || m.linkCount(bob) != 1 || m.last() != messenger.Bot("de", "paired") {
		t.Fatalf("Schalter aus: Bilder %d, Antwort %q", photos(), m.last())
	}

	// Fehler beim Bild: Text kommt trotzdem
	m.exec(`UPDATE app_settings SET value = '1' WHERE key = $1`, keyMessengerLogo)
	m.fake.FailPhotoErr = errors.New("Telegram nicht erreichbar")
	carol := m.user("ml3", "viewer", false)
	m.send(m.chat("lgG"), "/start "+m.code(carol, 10*time.Minute, false))
	if photos() != 3 || m.linkCount(carol) != 1 || m.last() != messenger.Bot("de", "paired") {
		t.Fatalf("Bildfehler: Bilder %d, Antwort %q", photos(), m.last())
	}
}