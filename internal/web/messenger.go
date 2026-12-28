package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/messenger"
)

// Messenger-Anbindung (Telegram, 0.82.346/0.82.347; Entwurf docs/superpowers/specs/2026-12-22-messenger-telegram-whatsapp-design.md).
//
//   - Ein Bot je Betrieb. Telegram wird per Abruf (getUpdates) abgefragt, es gibt keinen öffentlichen Eingang.
//   - Das Bot-Token liegt verschlüsselt (Zweck „messenger“) in messenger_channels, wird nie angezeigt oder protokolliert.
//     Ausgehende Anfragen laufen über den geschützten Client (newOutboundClient, nur öffentliche Ziele).
//   - Koppeln per Einmal-Code (nur Hash, 10 Minuten, Bremse je Chat und insgesamt). Die Chat-Adresse steht verschlüsselt
//     und als Fingerabdruck (HMAC) in messenger_links; beim Lösen, bei Sperre der Person und bei Einsatzende wird sie gelöscht.
//   - Nachrichten sind Kurzhinweise mit Link: Art des Vorgangs, nie Titel (nur mit Schalter „Titel in Nachrichten“),
//     nie Namen, Beschreibungen oder Kommentare.
//   - Zugestellt wird über messenger_outbox (eindeutig je Kopplung und Ereignis); die Empfänger ermittelt der Fachcode wie
//     bisher (Sicht, Abteilung, Anlage im Bau) und übergibt sie an messengerNotify.

const (
	msgEvAssigned = messenger.EventAssigned
	msgEvAlarm    = messenger.EventAlarm
	msgEvDue      = messenger.EventDue
	msgEvReply    = messenger.EventReply

	permMessengerUse   = "messenger.use"
	permMessengerView  = "messenger.view"
	permMessengerBlock = "messenger.block"
	permMessengerSetup = "messenger.setup"
	permMessengerAdmin = "messenger.admin"

	msgrCodeTTL = 10 * time.Minute
)

// Bremsen (Prozessspeicher; abgefragt wird nur am aktiven Server).
var (
	msgrChatFail     = messenger.NewLimiter(5, time.Hour)   // falsche Codes je Chat
	msgrGlobalFail   = messenger.NewLimiter(100, time.Hour) // falsche Codes insgesamt
	msgrStranger     = messenger.NewLimiter(1, time.Hour)   // Antworten an nicht Gekoppelte je Chat
	msgrCodeLimit    = messenger.NewLimiter(10, time.Hour)  // neue Codes je Person
	msgrTestLimit    = messenger.NewLimiter(1, time.Minute) // Testnachrichten je Person
	msgrBackoffSteps = []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute, time.Hour, 6 * time.Hour}
)

// messengerState: Zustand und Prüfhaken der Anbindung.
type messengerState struct {
	mu      sync.Mutex
	client  *http.Client                        // nil → geschützter Ausgangs-Client; Tests: Attrappen-Server
	base    string                              // nur Tests
	channel func(kind string) messenger.Channel // nur Tests: Attrappe statt Telegram
	wake    chan struct{}
	started bool
	dialogs map[string]*msgrDialog // laufende /melden-Dialoge je Kopplung (nur Arbeitsspeicher, messenger_cmd.go)
}

func (h *Handler) messengerKey() secretKey { return h.purposeKey(purposeMessenger, "pdh-messenger") }

func (h *Handler) msgrHTTP() *http.Client {
	h.messenger.mu.Lock()
	defer h.messenger.mu.Unlock()
	if h.messenger.client == nil {
		h.messenger.client = newOutboundClient(outboundPublic, 45*time.Second, 0, true)
	}
	return h.messenger.client
}

// msgrChannelRow: eine Zeile messenger_channels.
type msgrChannelRow struct {
	Kind       string
	Enabled    bool
	TokenEnc   string
	Bot        string
	ShowTitles bool
	Offset     int64
	State      string
	LastCheck  *time.Time
	LastPoll   *time.Time
	LastError  string
}

func (h *Handler) msgrLoadChannel(ctx context.Context, kind string) (msgrChannelRow, error) {
	var c msgrChannelRow
	err := h.db.QueryRow(ctx, `SELECT kind, enabled, token_enc, bot_username, show_titles, poll_offset, state,
		last_check_at, last_poll_at, last_error FROM messenger_channels WHERE kind = $1`, kind).
		Scan(&c.Kind, &c.Enabled, &c.TokenEnc, &c.Bot, &c.ShowTitles, &c.Offset, &c.State, &c.LastCheck, &c.LastPoll, &c.LastError)
	return c, err
}

// msgrOpen baut den Anbieter aus der gespeicherten Zeile (ohne Token: Fehler).
func (h *Handler) msgrOpen(row msgrChannelRow) (messenger.Channel, error) {
	if h.messenger.channel != nil {
		return h.messenger.channel(row.Kind), nil
	}
	if row.TokenEnc == "" {
		return nil, errors.New("kein Bot-Token eingetragen")
	}
	tok, err := decryptSecret(h.messengerKey(), row.TokenEnc)
	if err != nil || tok == "" {
		return nil, errors.New("Bot-Token nicht lesbar – bitte neu eintragen")
	}
	if row.Kind != messenger.KindTelegram {
		return nil, errors.New("unbekannter Anbieter")
	}
	return &messenger.Telegram{Token: tok, Base: h.messenger.base, HTTP: h.msgrHTTP()}, nil
}

func (h *Handler) msgrLog(ctx context.Context, channel, event, user, actor, note string) {
	if _, err := h.db.Exec(ctx, `INSERT INTO messenger_log (channel, event, user_id, actor_id, note)
		VALUES ($1, $2, NULLIF($3, '')::uuid, NULLIF($4, '')::uuid, $5)`, channel, event, user, actor, note); err != nil {
		componentLog("messenger").Warn().Err(err).Str("ereignis", event).Msg("messenger: protokoll nicht geschrieben")
	}
}

// msgrAddr: Fingerabdruck einer Chat-Adresse.
func (h *Handler) msgrAddr(kind, addr string) string {
	return messenger.AddrHash(h.messengerKey().legacy, kind, addr)
}

// ── Hinweise einreihen ───────────────────────────────────────────────────────

// messengerNotify reiht Kurzhinweise für Personen ein, die den Kanal gekoppelt und die Ereignisart eingeschaltet haben.
// Die Empfänger hat der Fachcode schon nach Sicht, Abteilung und Anlage im Bau ausgewählt. variant trennt Wiederholungen
// desselben Vorgangs (z. B. das Datum einer Fristerinnerung); ohne variant gibt es je Kopplung höchstens einen Hinweis.
func (h *Handler) messengerNotify(ctx context.Context, event, refType, refID, variant string, userIDs []string) {
	if h.db == nil || !messenger.ValidEvent(event) {
		return
	}
	ids := uniqueStrings(userIDs)
	if len(ids) == 0 {
		return
	}
	key := event + ":" + refType + ":" + refID + ":" + variant
	tag, err := h.db.Exec(ctx, `
		INSERT INTO messenger_outbox (link_id, event_kind, ref_type, ref_id, dedupe_key)
		SELECT l.id, $1, $2, NULLIF($3, '')::uuid, $4
		  FROM messenger_links l
		  JOIN messenger_channels c ON c.kind = l.channel AND c.enabled
		  JOIN users u ON u.id = l.user_id AND u.active AND NOT u.is_bot AND NOT u.is_system_user
		       AND (u.valid_until IS NULL OR u.valid_until >= CURRENT_DATE)
		  JOIN messenger_prefs p ON p.user_id = l.user_id AND p.channel = l.channel AND p.event_kind = $1 AND p.enabled
		 WHERE l.state = 'active' AND l.user_id::text = ANY($5::text[])
		ON CONFLICT (link_id, dedupe_key) DO NOTHING`, event, refType, refID, key, ids)
	if err != nil {
		componentLog("messenger").Warn().Err(err).Str("ereignis", event).Msg("messenger: hinweis nicht eingereiht")
		return
	}
	if tag.RowsAffected() > 0 {
		select {
		case h.messenger.wake <- struct{}{}:
		default:
		}
	}
}

// ── Läufer ───────────────────────────────────────────────────────────────────

// StartMessenger startet Abruf (Telegram) und Versand. Nur am aktiven Server aufrufen.
func (h *Handler) StartMessenger(ctx context.Context) {
	if h.db == nil {
		return
	}
	h.messenger.mu.Lock()
	if h.messenger.started {
		h.messenger.mu.Unlock()
		return
	}
	h.messenger.started = true
	if h.messenger.wake == nil {
		h.messenger.wake = make(chan struct{}, 1)
	}
	h.messenger.mu.Unlock()
	go h.messengerPollLoop(ctx, messenger.KindTelegram)
	go h.messengerSendLoop(ctx)
}

func (h *Handler) messengerPollLoop(ctx context.Context, kind string) {
	fails := 0
	for ctx.Err() == nil {
		if h.maintSkip("messenger") {
			if !sleepCtx(ctx, 10*time.Second) {
				return
			}
			continue
		}
		row, err := h.msgrLoadChannel(ctx, kind)
		if err != nil || !row.Enabled {
			if !sleepCtx(ctx, 10*time.Second) {
				return
			}
			continue
		}
		wait, ok := h.messengerPollOnce(ctx, row)
		if ok {
			fails = 0
		} else {
			fails++
			wait = min(time.Duration(1<<min(fails, 6))*time.Second, time.Minute)
		}
		if wait > 0 && !sleepCtx(ctx, wait) {
			return
		}
	}
}

// messengerPollOnce: ein Abruf. Gibt die Pause danach und ob er gelang zurück.
func (h *Handler) messengerPollOnce(ctx context.Context, row msgrChannelRow) (time.Duration, bool) {
	ch, err := h.msgrOpen(row)
	if err != nil {
		h.msgrState(ctx, row.Kind, "error", err.Error())
		return 0, false
	}
	pctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	ups, err := ch.Updates(pctx, row.Offset, 20)
	cancel()
	if err != nil {
		if ctx.Err() == nil {
			var se *messenger.SendError
			msg := "Abruf fehlgeschlagen"
			if errors.As(err, &se) {
				msg = se.Msg
			}
			h.msgrState(ctx, row.Kind, "error", msg)
		}
		return 0, false
	}
	if row.State != "active" || row.LastError != "" {
		h.msgrState(ctx, row.Kind, "active", "")
	}
	_, _ = h.db.Exec(ctx, `UPDATE messenger_channels SET last_poll_at = now() WHERE kind = $1`, row.Kind)
	for _, u := range ups {
		h.messengerHandle(ctx, ch, row, u)
		// Offset erst nach der Verarbeitung (nach einem Absturz kommt der Eingang erneut; der Duplikatschutz fängt ihn)
		if _, err := h.db.Exec(ctx, `UPDATE messenger_channels SET poll_offset = GREATEST(poll_offset, $2) WHERE kind = $1`, row.Kind, u.ID+1); err != nil {
			return 0, false
		}
	}
	if len(ups) == 0 {
		return time.Second, true // Langabfrage kam leer zurück (oder die Attrappe antwortet sofort)
	}
	return 0, true
}

func (h *Handler) msgrState(ctx context.Context, kind, state, errText string) {
	if len(errText) > 200 {
		errText = errText[:200]
	}
	_, _ = h.db.Exec(ctx, `UPDATE messenger_channels SET state = $2, last_error = $3, updated_at = now() WHERE kind = $1`, kind, state, errText)
}

// messengerHandle verarbeitet einen Eingang. Es wird nie Text gespeichert; fremde Absender bekommen höchstens eine
// Antwort je Stunde.
func (h *Handler) messengerHandle(ctx context.Context, ch messenger.Channel, row msgrChannelRow, u messenger.Update) {
	if u.Chat == "" || !u.Private || u.FromBot {
		return // Gruppen, Kanäle, Bots, Eingänge ohne Nachricht
	}
	kind := row.Kind
	tag, err := h.db.Exec(ctx, `INSERT INTO messenger_inbox (channel, ext_id, kind) VALUES ($1, $2, '') ON CONFLICT (channel, ext_id) DO NOTHING`, kind, fmt.Sprint(u.ID))
	if err != nil || tag.RowsAffected() == 0 {
		return // schon verarbeitet (Wiederholung vom Anbieter oder nach Rollentausch)
	}
	cmd, arg, _ := messenger.ParseCommand(u.Text)
	ahash := h.msgrAddr(kind, u.Chat)
	var linkID, uid, lang, role string
	err = h.db.QueryRow(ctx, `SELECT l.id::text, l.user_id::text, COALESCE(NULLIF(u.language, ''), 'de'), u.role::text
		FROM messenger_links l JOIN users u ON u.id = l.user_id
		WHERE l.channel = $1 AND l.address_hash = $2 AND l.state = 'active' AND u.active
		  AND (u.valid_until IS NULL OR u.valid_until >= CURRENT_DATE)`, kind, ahash).Scan(&linkID, &uid, &lang, &role)
	linked := err == nil
	ctx, role = h.messengerRole(ctx, uid, role)
	// say sendet reinen Text und liefert die Kennung der Nachricht (für Antworten als Kommentar)
	say := func(text string) string {
		sctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		id, err := ch.Send(sctx, u.Chat, text)
		if err != nil {
			componentLog("messenger").Debug().Msg("messenger: antwort nicht zugestellt")
			return ""
		}
		return id
	}
	reply := func(l, key string) { say(messenger.Bot(l, key)) }
	setKind := func(k string) {
		_, _ = h.db.Exec(ctx, `UPDATE messenger_inbox SET kind = $3, link_id = NULLIF($4, '')::uuid WHERE channel = $1 AND ext_id = $2`, kind, fmt.Sprint(u.ID), k, linkID)
	}
	switch {
	case cmd == "start" && arg != "":
		setKind("start")
		h.messengerPair(ctx, ch, kind, u.Chat, arg, func(l, key string) {
			if key == "paired" {
				h.msgrSendLogo(ctx, ch, u.Chat) // Firmenlogo zur Begrüßung (nur nach erfolgreicher Kopplung)
			}
			reply(l, key)
		})
	case !linked:
		setKind("fremd")
		if !msgrStranger.Blocked(u.Chat, time.Now()) {
			msgrStranger.Fail(u.Chat, time.Now())
			if cmd == messenger.CmdStart || cmd == messenger.CmdHelp { // nur /start und /hilfe, nicht jede Nachricht
				h.msgrSendLogo(ctx, ch, u.Chat)
			}
			reply("de", "needpair")
		}
	case cmd == "stopp":
		setKind("stopp")
		if _, err := h.db.Exec(ctx, `DELETE FROM messenger_links WHERE id = $1::uuid AND state = 'active'`, linkID); err == nil {
			h.msgrLog(ctx, kind, "released", uid, uid, "über den Bot gelöst")
			reply(lang, "unlinked")
		}
	default:
		_, _ = h.db.Exec(ctx, `UPDATE messenger_links SET last_seen_at = now() WHERE id = $1::uuid`, linkID)
		// Befehle der Stufe 2 (/melden, /status, Antworten als Kommentar): messenger_cmd.go
		h.messengerLinked(ctx, msgrSession{row: row, linkID: linkID, uid: uid, role: role, lang: lang, say: say, setKind: setKind}, u)
	}
}

// messengerPair koppelt den Chat mit dem Konto, dem der Einmal-Code gehört. Jede Ablehnung hat dieselbe Antwort.
func (h *Handler) messengerPair(ctx context.Context, ch messenger.Channel, kind, chat, arg string, reply func(lang, key string)) {
	now := time.Now()
	if msgrChatFail.Blocked(chat, now) || msgrGlobalFail.Blocked("alle", now) {
		return // gesperrt: keine Antwort (kein Echo für Angreifer)
	}
	fail := func() {
		msgrChatFail.Fail(chat, now)
		msgrGlobalFail.Fail("alle", now)
		reply("de", "badcode")
	}
	code, ok := messenger.NormalizeCode(arg)
	if !ok {
		fail()
		return
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return
	}
	defer tx.Rollback(ctx)
	var uid string
	var enableAssigned bool
	err = tx.QueryRow(ctx, `UPDATE messenger_codes SET used_at = now()
		WHERE code_hash = $1 AND channel = $2 AND used_at IS NULL AND expires_at > now()
		RETURNING user_id::text, enable_assigned`, messenger.CodeHash(code), kind).Scan(&uid, &enableAssigned)
	if err != nil {
		fail()
		return
	}
	var lang string
	var okUser bool
	if err := tx.QueryRow(ctx, `SELECT active AND NOT is_bot AND NOT is_system_user AND (valid_until IS NULL OR valid_until >= CURRENT_DATE),
		COALESCE(NULLIF(language, ''), 'de') FROM users WHERE id = $1::uuid`, uid).Scan(&okUser, &lang); err != nil || !okUser {
		fail()
		return
	}
	var state string
	if err := tx.QueryRow(ctx, `SELECT state FROM messenger_links WHERE user_id = $1::uuid AND channel = $2`, uid, kind).Scan(&state); err == nil && state == "blocked" {
		fail() // von der Verwaltung gesperrt
		return
	} else if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return
	}
	ahash := h.msgrAddr(kind, chat)
	var other string
	if err := tx.QueryRow(ctx, `SELECT user_id::text FROM messenger_links WHERE channel = $1 AND address_hash = $2`, kind, ahash).Scan(&other); err == nil && other != uid {
		fail() // dieser Chat gehört schon einer anderen Person
		return
	}
	enc, err := encryptSecret(h.messengerKey(), chat)
	if err != nil {
		return
	}
	if _, err := tx.Exec(ctx, `INSERT INTO messenger_links (user_id, channel, state, address_enc, address_hash, created_at)
		VALUES ($1::uuid, $2, 'active', $3, $4, now())
		ON CONFLICT (user_id, channel) DO UPDATE SET state = 'active', address_enc = EXCLUDED.address_enc,
			address_hash = EXCLUDED.address_hash, created_at = now(), locked_by = NULL`, uid, kind, enc, ahash); err != nil {
		fail()
		return
	}
	if enableAssigned {
		if _, err := tx.Exec(ctx, `INSERT INTO messenger_prefs (user_id, channel, event_kind, enabled) VALUES ($1::uuid, $2, 'assigned', true)
			ON CONFLICT (user_id, channel, event_kind) DO UPDATE SET enabled = true`, uid, kind); err != nil {
			return
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE messenger_codes SET used_at = now() WHERE user_id = $1::uuid AND channel = $2 AND used_at IS NULL`, uid, kind); err != nil {
		return
	}
	if err := tx.Commit(ctx); err != nil {
		return
	}
	msgrChatFail.Reset(chat)
	h.msgrLog(ctx, kind, "paired", uid, uid, "")
	reply(lang, "paired")
}

// messengerSendLoop: Ausgang abarbeiten, Aufräumen.
func (h *Handler) messengerSendLoop(ctx context.Context) {
	lastClean := time.Time{}
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-h.messenger.wake:
		}
		if h.maintSkip("messenger") {
			continue
		}
		h.messengerSendDue(ctx)
		if time.Since(lastClean) > time.Minute {
			lastClean = time.Now()
			h.messengerHousekeeping(ctx)
		}
	}
}

// messengerHousekeeping: Kopplungen gesperrter oder ausgelaufener Konten lösen, alte Zeilen löschen.
func (h *Handler) messengerHousekeeping(ctx context.Context) {
	if _, err := h.db.Exec(ctx, `WITH d AS (
			DELETE FROM messenger_links WHERE user_id IN (
				SELECT id FROM users WHERE NOT active OR (valid_until IS NOT NULL AND valid_until < CURRENT_DATE))
			RETURNING channel, user_id)
		INSERT INTO messenger_log (channel, event, user_id, note) SELECT channel, 'ended', user_id, 'Konto gesperrt oder Einsatz beendet' FROM d`); err != nil {
		componentLog("messenger").Warn().Err(err).Msg("messenger: kopplungen beenden")
	}
	for _, q := range []string{
		`DELETE FROM messenger_codes WHERE created_at < now() - interval '24 hours'`,
		`DELETE FROM messenger_inbox WHERE created_at < now() - interval '30 days'`,
		`DELETE FROM messenger_outbox WHERE created_at < now() - interval '30 days' AND state <> 'new'`,
		`DELETE FROM messenger_log WHERE at < now() - interval '90 days'`,
		`UPDATE messenger_outbox SET state = 'gave_up', last_error = 'zu alt' WHERE state = 'new' AND created_at < now() - interval '24 hours'`,
	} {
		if _, err := h.db.Exec(ctx, q); err != nil {
			componentLog("messenger").Warn().Err(err).Msg("messenger: aufräumen")
		}
	}
}

type msgrOut struct {
	ID, LinkID, Event, RefType, RefID, Chan, Enc, UID, Lang, Role string
	Attempts                                                      int
	Created                                                       time.Time
	Enabled, Active                                               bool
	ShowTitles                                                    bool
	Row                                                           msgrChannelRow
}

// messengerSendDue sendet fällige Ausgangszeilen. Eine Zeile wird zuerst für 2 Minuten „beansprucht“, damit zwei Läufer
// nie dieselbe senden.
func (h *Handler) messengerSendDue(ctx context.Context) {
	rows, err := h.db.Query(ctx, `UPDATE messenger_outbox SET attempts = attempts + 1, next_try_at = now() + interval '2 minutes'
		WHERE id IN (SELECT id FROM messenger_outbox WHERE state = 'new' AND next_try_at <= now()
		             ORDER BY next_try_at LIMIT 20 FOR UPDATE SKIP LOCKED)
		RETURNING id::text`)
	if err != nil {
		componentLog("messenger").Warn().Err(err).Msg("messenger: ausgang lesen")
		return
	}
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	lastChat := map[string]time.Time{}
	for _, id := range ids {
		if ctx.Err() != nil {
			return
		}
		h.messengerSendOne(ctx, id, lastChat)
	}
}

func (h *Handler) messengerSendOne(ctx context.Context, id string, lastChat map[string]time.Time) {
	var o msgrOut
	err := h.db.QueryRow(ctx, `SELECT o.id::text, o.link_id::text, o.event_kind, o.ref_type, COALESCE(o.ref_id::text, ''), o.attempts, o.created_at,
			l.channel, l.address_enc, l.user_id::text, l.state = 'active',
			COALESCE(NULLIF(u.language, ''), 'de'), u.role::text,
			u.active AND NOT u.is_bot AND NOT u.is_system_user AND (u.valid_until IS NULL OR u.valid_until >= CURRENT_DATE)
		FROM messenger_outbox o JOIN messenger_links l ON l.id = o.link_id JOIN users u ON u.id = l.user_id WHERE o.id = $1::uuid`, id).
		Scan(&o.ID, &o.LinkID, &o.Event, &o.RefType, &o.RefID, &o.Attempts, &o.Created, &o.Chan, &o.Enc, &o.UID, &o.Active, &o.Lang, &o.Role, &o.Enabled)
	if err != nil {
		return
	}
	ctx, o.Role = h.messengerRole(ctx, o.UID, o.Role)
	finish := func(state, errText string) {
		_, _ = h.db.Exec(ctx, `UPDATE messenger_outbox SET state = $2, last_error = $3, sent_at = CASE WHEN $2 = 'sent' THEN now() ELSE sent_at END WHERE id = $1::uuid`, id, state, errText)
	}
	if !o.Active || !o.Enabled || (h.rbac != nil && !h.rbac.HasPermissionForUser(o.UID, o.Role, permMessengerUse)) {
		finish("dropped", "Person nicht mehr berechtigt")
		return
	}
	row, err := h.msgrLoadChannel(ctx, o.Chan)
	if err != nil {
		return
	}
	if !row.Enabled {
		// Anbieter aus: Zeile bleibt liegen (nach 24 Stunden gibt das Aufräumen sie auf), kein Versuch zählt
		_, _ = h.db.Exec(ctx, `UPDATE messenger_outbox SET attempts = GREATEST(attempts - 1, 0), next_try_at = now() + interval '5 minutes' WHERE id = $1::uuid`, id)
		return
	}
	ch, err := h.msgrOpen(row)
	if err != nil {
		finish("gave_up", err.Error())
		return
	}
	chat, err := decryptSecret(h.messengerKey(), o.Enc)
	if err != nil || chat == "" {
		finish("gave_up", "Adresse nicht lesbar")
		return
	}
	// Obergrenzen je Person: 30 je Stunde, 100 je Tag; darüber nur eine Sammelnachricht je Stunde
	var perHour, perDay int
	_ = h.db.QueryRow(ctx, `SELECT count(*) FILTER (WHERE o.sent_at > now() - interval '1 hour'), count(*)
		FROM messenger_outbox o JOIN messenger_links l ON l.id = o.link_id
		WHERE l.user_id = $1::uuid AND o.state = 'sent' AND o.sent_at > now() - interval '24 hours'`, o.UID).Scan(&perHour, &perDay)
	text := ""
	if perHour >= 30 || perDay >= 100 {
		var summarized bool
		_ = h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM messenger_outbox o JOIN messenger_links l ON l.id = o.link_id
			WHERE l.user_id = $1::uuid AND o.event_kind = 'summary' AND o.created_at > now() - interval '1 hour')`, o.UID).Scan(&summarized)
		if !summarized {
			_, _ = h.db.Exec(ctx, `INSERT INTO messenger_outbox (link_id, event_kind, dedupe_key, state, sent_at)
				VALUES ($1::uuid, 'summary', 'summary:' || $2, 'sent', now()) ON CONFLICT DO NOTHING`, o.LinkID, time.Now().Format("2006-01-02T15"))
			h.messengerSendText(ctx, ch, chat, messenger.Bot(o.Lang, "summary"), lastChat)
		}
		finish("dropped", "Obergrenze erreicht")
		return
	}
	text = h.messengerText(ctx, row, o)
	if text == "" {
		finish("dropped", "kein Text")
		return
	}
	ext, err := h.messengerSendText(ctx, ch, chat, text, lastChat)
	if err == nil {
		_, _ = h.db.Exec(ctx, `UPDATE messenger_outbox SET state = 'sent', sent_at = now(), ext_id = $2, last_error = '' WHERE id = $1::uuid`, id, ext)
		return
	}
	var se *messenger.SendError
	if errors.As(err, &se) && se.Permanent {
		// Chat gesperrt oder gelöscht: Kopplung lösen (Adresse löschen), die Person koppelt bei Bedarf neu
		h.msgrLog(ctx, o.Chan, "unreachable", o.UID, "", "Chat nicht erreichbar – Kopplung gelöst")
		_, _ = h.db.Exec(ctx, `DELETE FROM messenger_links WHERE id = $1::uuid`, o.LinkID)
		return
	}
	msg := "Senden fehlgeschlagen"
	if se != nil {
		msg = se.Msg
	}
	if len(msg) > 200 {
		msg = msg[:200]
	}
	if o.Attempts >= len(msgrBackoffSteps)+1 || time.Since(o.Created) > 24*time.Hour {
		finish("gave_up", msg)
		h.msgrLog(ctx, o.Chan, "gave_up", o.UID, "", msg)
		return
	}
	wait := msgrBackoffSteps[min(o.Attempts-1, len(msgrBackoffSteps)-1)]
	if se != nil && se.RetryAfter > wait {
		wait = se.RetryAfter
	}
	_, _ = h.db.Exec(ctx, `UPDATE messenger_outbox SET last_error = $2, next_try_at = now() + $3::interval WHERE id = $1::uuid`, id, msg, fmt.Sprintf("%d seconds", int(wait.Seconds())))
}

// messengerSendText sendet mit höchstens einer Nachricht je Sekunde und Chat.
func (h *Handler) messengerSendText(ctx context.Context, ch messenger.Channel, chat, text string, lastChat map[string]time.Time) (string, error) {
	if t, ok := lastChat[chat]; ok {
		if d := time.Second - time.Since(t); d > 0 {
			sleepCtx(ctx, d)
		}
	}
	sctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	ext, err := ch.Send(sctx, chat, text)
	lastChat[chat] = time.Now()
	return ext, err
}

// messengerText baut den Hinweis: Art, Link, Titel nur mit dem Schalter des Betriebs.
func (h *Handler) messengerText(ctx context.Context, row msgrChannelRow, o msgrOut) string {
	link := ""
	if mi, ok := recordModules[o.RefType]; ok && o.RefID != "" {
		if base := strings.TrimRight(strings.TrimSpace(h.mailConfig().PublicURL), "/"); base != "" {
			link = base + mi.Path + o.RefID
		}
	}
	title := ""
	if row.ShowTitles && o.RefID != "" {
		title = h.recordTitle(ctx, o.RefType, o.RefID) // mit Vorgangsnummer („ST-0012 · …“)
	} else if o.RefID != "" {
		title = h.recordNumber(ctx, o.RefType, o.RefID) // ohne Titel nur die Nummer, kein Inhalt
	}
	if link == "" {
		link = "(PDH)"
	}
	return messenger.Notice(o.Lang, o.Event, o.RefType, link, title)
}
