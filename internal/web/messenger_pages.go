package web

import (
	"context"
	"errors"
	"html/template"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/messenger"
)

// Seiten der Messenger-Anbindung (messenger.go):
//   - /account/channels  „Meine Kanäle“ (messenger.use): koppeln, lösen, Hinweise einstellen, Testnachricht
//   - /admin/messenger   Verwaltung → Messenger: Telegram einrichten (messenger.setup), Kopplungen und Protokoll
//     ansehen (messenger.view), sperren und freigeben (messenger.block, Abteilung der Person)

func (h *Handler) messengerRoutes(r chi.Router) {
	r.Get("/account/channels", h.AccountChannelsPage)
	r.Post("/account/channels/telegram/code", h.AccountChannelsCode)
	r.Post("/account/channels/telegram/release", h.AccountChannelsRelease)
	r.Post("/account/channels/telegram/test", h.AccountChannelsTest)
	r.Post("/account/channels/prefs", h.AccountChannelsPrefs)
	r.Get("/admin/messenger", h.MessengerAdminPage)
	r.Post("/admin/messenger/telegram/token", h.MessengerSetToken)
	r.Post("/admin/messenger/telegram/check", h.MessengerCheck)
	r.Post("/admin/messenger/telegram/enable", h.MessengerSwitch)
	r.Post("/admin/messenger/telegram/disable", h.MessengerSwitch)
	r.Post("/admin/messenger/telegram/options", h.MessengerOptions)
	r.Post("/admin/messenger/links/{id}/block", h.MessengerBlock)
	r.Post("/admin/messenger/links/{id}/unblock", h.MessengerBlock)
}

const msgrTimeDisplay = "02.01.2006 15:04"

func msgrTime(t *time.Time) string {
	if t == nil {
		return "–"
	}
	return t.Local().Format(msgrTimeDisplay)
}

// ── Meine Kanäle ─────────────────────────────────────────────────────────────

// AccountChannelsData: Seite „Meine Kanäle“.
type AccountChannelsData struct {
	BaseData
	Notice, Err string // Kürzel; der Text steht in der Vorlage
	Available   bool   // Telegram ist eingerichtet und eingeschaltet
	Bot         string
	Linked      bool
	Blocked     bool
	Since       string
	Prefs       map[string]bool
	Code        string // nur direkt nach dem Erzeugen
	CodeShown   string
	CodeLink    string
	CodeUntil   string

	CodeQR       template.HTML // QR-Code des Links (nur direkt nach dem Erzeugen; enthält nur den Einmal-Code)
	CodeAssigned bool          // „Code erneuern“ behält die Wahl „bei Zuweisungen benachrichtigen“
}

func (h *Handler) msgrAccountOK(w http.ResponseWriter, r *http.Request, post bool) bool {
	u := getUser(r)
	if h.db == nil || u == nil || u.ID == "" || u.IsSystemUser || !h.hasPerm(r, permMessengerUse) {
		http.Redirect(w, r, "/", http.StatusFound)
		return false
	}
	if post && foreignSite(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return false
	}
	return true
}

func (h *Handler) accountChannelsData(r *http.Request) AccountChannelsData {
	u := getUser(r)
	d := AccountChannelsData{BaseData: h.baseData(r, "account-channels", "Meine Kanäle", "Konto"), Prefs: map[string]bool{}}
	q := r.URL.Query()
	d.Notice, d.Err = q.Get("ok"), q.Get("err")
	if row, err := h.msgrLoadChannel(r.Context(), messenger.KindTelegram); err == nil {
		d.Available = row.Enabled && row.Bot != ""
		d.Bot = row.Bot
	}
	var state string
	var since time.Time
	if err := h.db.QueryRow(r.Context(), `SELECT state, created_at FROM messenger_links WHERE user_id = $1::uuid AND channel = $2`, u.ID, messenger.KindTelegram).Scan(&state, &since); err == nil {
		d.Linked, d.Blocked = state == "active", state == "blocked"
		d.Since = since.Local().Format(msgrTimeDisplay)
	}
	if rows, err := h.db.Query(r.Context(), `SELECT event_kind, enabled FROM messenger_prefs WHERE user_id = $1::uuid AND channel = $2`, u.ID, messenger.KindTelegram); err == nil {
		defer rows.Close()
		for rows.Next() {
			var k string
			var on bool
			if rows.Scan(&k, &on) == nil {
				d.Prefs[k] = on
			}
		}
	}
	return d
}

// AccountChannelsPage: GET /account/channels
func (h *Handler) AccountChannelsPage(w http.ResponseWriter, r *http.Request) {
	if !h.msgrAccountOK(w, r, false) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	h.render(w, "account_channels", h.accountChannelsData(r))
}

func (h *Handler) msgrBack(w http.ResponseWriter, r *http.Request, key, code string) {
	http.Redirect(w, r, "/account/channels?"+key+"="+url.QueryEscape(code), http.StatusSeeOther)
}

// AccountChannelsCode: POST /account/channels/telegram/code – erzeugt den Einmal-Code und zeigt ihn (nie in der Adresse).
func (h *Handler) AccountChannelsCode(w http.ResponseWriter, r *http.Request) {
	if !h.msgrAccountOK(w, r, true) {
		return
	}
	u := getUser(r)
	row, err := h.msgrLoadChannel(r.Context(), messenger.KindTelegram)
	if err != nil || !row.Enabled || row.Bot == "" {
		h.msgrBack(w, r, "err", "unavailable")
		return
	}
	if msgrCodeLimit.Blocked(u.ID, time.Now()) {
		h.msgrBack(w, r, "err", "many")
		return
	}
	var state string
	if h.db.QueryRow(r.Context(), `SELECT state FROM messenger_links WHERE user_id = $1::uuid AND channel = $2`, u.ID, row.Kind).Scan(&state) == nil && state == "blocked" {
		h.msgrBack(w, r, "err", "blocked")
		return
	}
	msgrCodeLimit.Fail(u.ID, time.Now())
	code, err := messenger.NewCode()
	if err != nil {
		h.msgrBack(w, r, "err", "failed")
		return
	}
	tx, err := h.db.Begin(r.Context())
	if err != nil {
		h.msgrBack(w, r, "err", "failed")
		return
	}
	defer tx.Rollback(r.Context())
	// ein neuer Code macht alle alten ungültig
	if _, err := tx.Exec(r.Context(), `DELETE FROM messenger_codes WHERE user_id = $1::uuid AND channel = $2 AND used_at IS NULL`, u.ID, row.Kind); err != nil {
		h.msgrBack(w, r, "err", "failed")
		return
	}
	until := time.Now().Add(msgrCodeTTL)
	if _, err := tx.Exec(r.Context(), `INSERT INTO messenger_codes (user_id, channel, code_hash, enable_assigned, expires_at) VALUES ($1::uuid, $2, $3, $4, $5)`,
		u.ID, row.Kind, messenger.CodeHash(code), r.FormValue("assigned") == "1", until); err != nil || tx.Commit(r.Context()) != nil {
		h.msgrBack(w, r, "err", "failed")
		return
	}
	h.msgrLog(r.Context(), row.Kind, "code", u.ID, u.ID, "")
	d := h.accountChannelsData(r)
	d.Notice, d.Err = "", ""
	d.CodeShown = messenger.FormatCode(code)
	d.CodeLink = messenger.StartLink(row.Bot, code) // leer bei unplausiblem Bot-Namen: dann nur der Code als Text
	d.CodeAssigned = r.FormValue("assigned") == "1"
	if d.CodeLink != "" {
		if svg, err := messenger.QRSVG(d.CodeLink); err == nil {
			d.CodeQR = template.HTML(svg) // selbst erzeugt: nur Zahlen und feste Wörter, nie Eingaben
		}
	}
	d.CodeUntil = until.Local().Format("15:04")
	w.Header().Set("Cache-Control", "no-store")
	h.render(w, "account_channels", d)
}

// AccountChannelsRelease: POST /account/channels/telegram/release – löscht die eigene Kopplung samt Adresse.
func (h *Handler) AccountChannelsRelease(w http.ResponseWriter, r *http.Request) {
	if !h.msgrAccountOK(w, r, true) {
		return
	}
	u := getUser(r)
	// nur die eigene, aktive Kopplung; eine von der Verwaltung gesperrte bleibt gesperrt
	tag, err := h.db.Exec(r.Context(), `DELETE FROM messenger_links WHERE user_id = $1::uuid AND channel = $2 AND state = 'active'`, u.ID, messenger.KindTelegram)
	if err != nil {
		h.msgrBack(w, r, "err", "failed")
		return
	}
	if tag.RowsAffected() > 0 {
		h.msgrLog(r.Context(), messenger.KindTelegram, "released", u.ID, u.ID, "in „Meine Kanäle“ gelöst")
	}
	h.msgrBack(w, r, "ok", "released")
}

// AccountChannelsPrefs: POST /account/channels/prefs – Ereignisarten ein- und ausschalten (nur mit aktiver Kopplung).
func (h *Handler) AccountChannelsPrefs(w http.ResponseWriter, r *http.Request) {
	if !h.msgrAccountOK(w, r, true) {
		return
	}
	u := getUser(r)
	var linked bool
	_ = h.db.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM messenger_links WHERE user_id = $1::uuid AND channel = $2 AND state = 'active')`, u.ID, messenger.KindTelegram).Scan(&linked)
	if !linked {
		h.msgrBack(w, r, "err", "notlinked")
		return
	}
	_ = r.ParseForm()
	for _, k := range messenger.EventKinds {
		if _, err := h.db.Exec(r.Context(), `INSERT INTO messenger_prefs (user_id, channel, event_kind, enabled) VALUES ($1::uuid, $2, $3, $4)
			ON CONFLICT (user_id, channel, event_kind) DO UPDATE SET enabled = EXCLUDED.enabled`, u.ID, messenger.KindTelegram, k, r.PostForm.Get("ev_"+k) == "1"); err != nil {
			h.msgrBack(w, r, "err", "failed")
			return
		}
	}
	h.msgrBack(w, r, "ok", "saved")
}

// AccountChannelsTest: POST /account/channels/telegram/test – Testnachricht an die eigene Kopplung (1 je Minute).
func (h *Handler) AccountChannelsTest(w http.ResponseWriter, r *http.Request) {
	if !h.msgrAccountOK(w, r, true) {
		return
	}
	u := getUser(r)
	if msgrTestLimit.Blocked(u.ID, time.Now()) {
		h.msgrBack(w, r, "err", "wait")
		return
	}
	msgrTestLimit.Fail(u.ID, time.Now())
	var enc, lang string
	if err := h.db.QueryRow(r.Context(), `SELECT l.address_enc, COALESCE(NULLIF(u.language, ''), 'de') FROM messenger_links l JOIN users u ON u.id = l.user_id
		WHERE l.user_id = $1::uuid AND l.channel = $2 AND l.state = 'active'`, u.ID, messenger.KindTelegram).Scan(&enc, &lang); err != nil {
		h.msgrBack(w, r, "err", "notlinked")
		return
	}
	row, err := h.msgrLoadChannel(r.Context(), messenger.KindTelegram)
	if err != nil || !row.Enabled {
		h.msgrBack(w, r, "err", "unavailable")
		return
	}
	ch, err := h.msgrOpen(row)
	chat, err2 := decryptSecret(h.messengerKey(), enc)
	if err != nil || err2 != nil || chat == "" {
		h.msgrBack(w, r, "err", "testfail")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	if _, err := ch.Send(ctx, chat, messenger.Bot(lang, "test")); err != nil {
		h.msgrBack(w, r, "err", "testfail")
		return
	}
	h.msgrLog(r.Context(), row.Kind, "test", u.ID, u.ID, "")
	h.msgrBack(w, r, "ok", "tested")
}

// ── Verwaltung → Messenger ───────────────────────────────────────────────────

type msgrLinkRow struct {
	ID, Name, Dept, Channel, State, Created, Seen string
	Blocked                                       bool
	CanBlock                                      bool
}

type msgrLogRow struct {
	At, Event, Person, Actor, Note string
}

// MessengerAdminData: Seite Verwaltung → Messenger.
type MessengerAdminData struct {
	BaseData
	Notice, Err                     string
	CanSetup, CanBlock, CanView     bool
	Enabled, HasToken, ShowTitles   bool
	SendLogo                        bool // Firmenlogo im Bot senden (messenger.send_logo)
	Bot, State, LastPoll, LastCheck string
	LastError                       string
	Active, Blocked                 int
	Sent24, Failed24, Waiting       int
	Links                           []msgrLinkRow
	Log                             []msgrLogRow
}

var msgrEventLabels = map[string]string{
	"paired": "gekoppelt", "released": "gelöst", "blocked": "gesperrt", "unblocked": "freigegeben", "code": "Code erzeugt",
	"test": "Testnachricht", "ended": "beendet (Konto)", "unreachable": "Chat nicht erreichbar", "gave_up": "aufgegeben",
	"token": "Token geändert", "check": "Verbindung geprüft", "enabled": "eingeschaltet", "disabled": "ausgeschaltet", "options": "Einstellung geändert",
	"reported": "per Bot gemeldet", "commented": "per Bot kommentiert",
}

// MessengerAdminPage: GET /admin/messenger – Einrichten (messenger.setup), Kopplungen und Protokoll (messenger.view).
func (h *Handler) MessengerAdminPage(w http.ResponseWriter, r *http.Request) {
	canSetup := h.hasPermEverywhere(r, permMessengerSetup)
	canView := h.hasPerm(r, permMessengerView)
	canBlock := h.hasPerm(r, permMessengerBlock)
	if h.db == nil || !(canSetup || canView || canBlock) {
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	ctx := r.Context()
	q := r.URL.Query()
	d := MessengerAdminData{BaseData: h.baseData(r, "messenger", "Messenger", "Messenger"),
		CanSetup: canSetup, CanBlock: canBlock, CanView: canView || canSetup || canBlock,
		Notice: q.Get("ok"), Err: q.Get("err")}
	d.SendLogo = h.msgrLogoOn(ctx)
	row, err := h.msgrLoadChannel(ctx, messenger.KindTelegram)
	if err != nil {
		d.Err = "load"
	} else {
		d.Enabled, d.HasToken, d.ShowTitles = row.Enabled, row.TokenEnc != "", row.ShowTitles
		d.Bot, d.State, d.LastError = row.Bot, row.State, row.LastError
		d.LastPoll, d.LastCheck = msgrTime(row.LastPoll), msgrTime(row.LastCheck)
	}
	_ = h.db.QueryRow(ctx, `SELECT count(*) FILTER (WHERE state = 'active'), count(*) FILTER (WHERE state = 'blocked') FROM messenger_links WHERE channel = $1`, messenger.KindTelegram).Scan(&d.Active, &d.Blocked)
	_ = h.db.QueryRow(ctx, `SELECT count(*) FILTER (WHERE state = 'sent' AND sent_at > now() - interval '24 hours'),
		count(*) FILTER (WHERE state = 'gave_up' AND created_at > now() - interval '24 hours'), count(*) FILTER (WHERE state = 'new')
		FROM messenger_outbox`).Scan(&d.Sent24, &d.Failed24, &d.Waiting)
	if d.CanView {
		h.msgrAdminLists(ctx, r, &d)
	}
	w.Header().Set("Cache-Control", "no-store")
	h.render(w, "messenger", d)
}

func (h *Handler) msgrAdminLists(ctx context.Context, r *http.Request, d *MessengerAdminData) {
	allow := map[string]bool{}
	may := func(perm, dept string) bool {
		k := perm + "|" + dept
		if v, ok := allow[k]; ok {
			return v
		}
		var depts []string
		if dept != "" {
			depts = []string{dept}
		}
		v := h.hasPermIn(r, perm, depts)
		allow[k] = v
		return v
	}
	rows, err := h.db.Query(ctx, `SELECT l.id::text, u.first_name, u.last_name, u.username, COALESCE(u.department_id::text, ''), COALESCE(dp.name, ''),
			l.channel, l.state, l.created_at, l.last_seen_at
		FROM messenger_links l JOIN users u ON u.id = l.user_id LEFT JOIN departments dp ON dp.id = u.department_id
		ORDER BY lower(u.last_name), lower(u.first_name) LIMIT 2000`)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var id, first, last, uname, dept, deptName, ch, st string
			var created time.Time
			var seen *time.Time
			if rows.Scan(&id, &first, &last, &uname, &dept, &deptName, &ch, &st, &created, &seen) != nil {
				break
			}
			if !may(permMessengerView, dept) && !may(permMessengerBlock, dept) {
				continue
			}
			d.Links = append(d.Links, msgrLinkRow{ID: id, Name: displayUserName(first, last, uname), Dept: deptName, Channel: ch, State: st,
				Created: created.Local().Format(msgrTimeDisplay), Seen: msgrTime(seen), Blocked: st == "blocked", CanBlock: may(permMessengerBlock, dept)})
		}
	}
	lrows, err := h.db.Query(ctx, `SELECT g.at, g.event, COALESCE(u.first_name || ' ' || u.last_name, ''), COALESCE(a.first_name || ' ' || a.last_name, ''), g.note
		FROM messenger_log g LEFT JOIN users u ON u.id = g.user_id LEFT JOIN users a ON a.id = g.actor_id ORDER BY g.at DESC, g.id DESC LIMIT 30`)
	if err == nil {
		defer lrows.Close()
		for lrows.Next() {
			var at time.Time
			var ev, p, a, n string
			if lrows.Scan(&at, &ev, &p, &a, &n) != nil {
				break
			}
			lbl := msgrEventLabels[ev]
			if lbl == "" {
				lbl = ev
			}
			d.Log = append(d.Log, msgrLogRow{At: at.Local().Format(msgrTimeDisplay), Event: lbl, Person: strings.TrimSpace(p), Actor: strings.TrimSpace(a), Note: n})
		}
	}
}

func (h *Handler) msgrAdminBack(w http.ResponseWriter, r *http.Request, key, code string) {
	http.Redirect(w, r, "/admin/messenger?"+key+"="+url.QueryEscape(code), http.StatusSeeOther)
}

func (h *Handler) msgrSetupOK(w http.ResponseWriter, r *http.Request) bool {
	if h.db == nil || foreignSite(r) || !h.hasPermEverywhere(r, permMessengerSetup) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return false
	}
	return true
}

// MessengerSetToken: POST /admin/messenger/telegram/token – Bot-Token speichern (verschlüsselt, nie wieder angezeigt).
func (h *Handler) MessengerSetToken(w http.ResponseWriter, r *http.Request) {
	if !h.msgrSetupOK(w, r) {
		return
	}
	tok := strings.TrimSpace(r.FormValue("token"))
	if !messenger.ValidTelegramToken(tok) {
		h.msgrAdminBack(w, r, "err", "token_invalid")
		return
	}
	enc, err := encryptSecret(h.messengerKey(), tok)
	if err != nil {
		h.msgrAdminBack(w, r, "err", "failed")
		return
	}
	// neuer Bot: alter Abruf-Zähler und Botname gelten nicht mehr, der Kanal wird ausgeschaltet bis zur Prüfung
	if _, err := h.db.Exec(r.Context(), `UPDATE messenger_channels SET token_enc = $2, bot_username = '', enabled = false, state = 'open',
		last_error = '', poll_offset = 0, updated_at = now() WHERE kind = $1`, messenger.KindTelegram, enc); err != nil {
		h.msgrAdminBack(w, r, "err", "failed")
		return
	}
	h.msgrLog(r.Context(), messenger.KindTelegram, "token", "", getUser(r).ID, "")
	h.msgrAdminBack(w, r, "ok", "token_saved")
}

// MessengerCheck: POST /admin/messenger/telegram/check – getMe.
func (h *Handler) MessengerCheck(w http.ResponseWriter, r *http.Request) {
	if !h.msgrSetupOK(w, r) {
		return
	}
	ctx := r.Context()
	row, err := h.msgrLoadChannel(ctx, messenger.KindTelegram)
	if err != nil {
		h.msgrAdminBack(w, r, "err", "failed")
		return
	}
	ch, err := h.msgrOpen(row)
	if err != nil {
		h.msgrAdminBack(w, r, "err", "no_token")
		return
	}
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	me, err := ch.Me(cctx)
	if err != nil {
		msg := "Verbindung fehlgeschlagen"
		var se *messenger.SendError
		if errors.As(err, &se) {
			msg = se.Msg
		}
		_, _ = h.db.Exec(ctx, `UPDATE messenger_channels SET state = 'error', last_error = $2, last_check_at = now(), enabled = false WHERE kind = $1`, row.Kind, msg)
		h.msgrAdminBack(w, r, "err", "check_failed")
		return
	}
	state := "checked"
	if row.Enabled {
		state = row.State
	}
	_, _ = h.db.Exec(ctx, `UPDATE messenger_channels SET bot_username = $2, state = $3, last_error = '', last_check_at = now() WHERE kind = $1`, row.Kind, me.Username, state)
	h.msgrLog(ctx, row.Kind, "check", "", getUser(r).ID, "")
	h.msgrAdminBack(w, r, "ok", "checked")
}

// MessengerSwitch: POST /admin/messenger/telegram/{enable|disable}.
func (h *Handler) MessengerSwitch(w http.ResponseWriter, r *http.Request) {
	if !h.msgrSetupOK(w, r) {
		return
	}
	on := strings.HasSuffix(r.URL.Path, "/enable")
	if on {
		row, err := h.msgrLoadChannel(r.Context(), messenger.KindTelegram)
		if err != nil || row.Bot == "" {
			h.msgrAdminBack(w, r, "err", "not_checked")
			return
		}
	}
	state := "checked"
	if _, err := h.db.Exec(r.Context(), `UPDATE messenger_channels SET enabled = $2, state = CASE WHEN $2 THEN state ELSE $3 END, updated_at = now() WHERE kind = $1`,
		messenger.KindTelegram, on, state); err != nil {
		h.msgrAdminBack(w, r, "err", "failed")
		return
	}
	ev := "disabled"
	if on {
		ev = "enabled"
	}
	h.msgrLog(r.Context(), messenger.KindTelegram, ev, "", getUser(r).ID, "")
	h.msgrAdminBack(w, r, "ok", ev)
}

// MessengerOptions: POST /admin/messenger/telegram/options – „Titel in Nachrichten“.
func (h *Handler) MessengerOptions(w http.ResponseWriter, r *http.Request) {
	if !h.msgrSetupOK(w, r) {
		return
	}
	if _, err := h.db.Exec(r.Context(), `UPDATE messenger_channels SET show_titles = $2, updated_at = now() WHERE kind = $1`, messenger.KindTelegram, r.FormValue("show_titles") == "1"); err != nil {
		h.msgrAdminBack(w, r, "err", "failed")
		return
	}
	logo := "0"
	if r.FormValue("send_logo") == "1" {
		logo = "1"
	}
	if err := h.setAppSetting(r.Context(), keyMessengerLogo, logo); err != nil {
		h.msgrAdminBack(w, r, "err", "failed")
		return
	}
	h.msgrLog(r.Context(), messenger.KindTelegram, "options", "", getUser(r).ID, "")
	h.msgrAdminBack(w, r, "ok", "options")
}

// MessengerBlock: POST /admin/messenger/links/{id}/(block|unblock) – sperren (Adresse wird gelöscht) und freigeben
// (die gesperrte Zeile verschwindet, die Person kann neu koppeln). Nur mit messenger.block für die Abteilung der Person.
func (h *Handler) MessengerBlock(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if h.db == nil || foreignSite(r) || !slideUUIDRe.MatchString(id) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	var uid, dept, chn string
	if err := h.db.QueryRow(r.Context(), `SELECT l.user_id::text, COALESCE(u.department_id::text, ''), l.channel
		FROM messenger_links l JOIN users u ON u.id = l.user_id WHERE l.id = $1::uuid`, id).Scan(&uid, &dept, &chn); err != nil {
		h.msgrAdminBack(w, r, "err", "gone")
		return
	}
	var depts []string
	if dept != "" {
		depts = []string{dept}
	}
	if !h.hasPermIn(r, permMessengerBlock, depts) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	actor := getUser(r).ID
	if strings.HasSuffix(r.URL.Path, "/unblock") {
		if _, err := h.db.Exec(r.Context(), `DELETE FROM messenger_links WHERE id = $1::uuid AND state = 'blocked'`, id); err != nil {
			h.msgrAdminBack(w, r, "err", "failed")
			return
		}
		h.msgrLog(r.Context(), chn, "unblocked", uid, actor, "")
		h.msgrAdminBack(w, r, "ok", "unblocked")
		return
	}
	tx, err := h.db.Begin(r.Context())
	if err != nil {
		h.msgrAdminBack(w, r, "err", "failed")
		return
	}
	defer tx.Rollback(r.Context())
	if _, err := tx.Exec(r.Context(), `DELETE FROM messenger_outbox WHERE link_id = $1::uuid AND state = 'new'`, id); err != nil {
		h.msgrAdminBack(w, r, "err", "failed")
		return
	}
	if _, err := tx.Exec(r.Context(), `UPDATE messenger_links SET state = 'blocked', address_enc = '', address_hash = NULL, locked_by = $2::uuid WHERE id = $1::uuid`, id, actor); err != nil || tx.Commit(r.Context()) != nil {
		h.msgrAdminBack(w, r, "err", "failed")
		return
	}
	h.msgrLog(r.Context(), chn, "blocked", uid, actor, "")
	h.msgrAdminBack(w, r, "ok", "blocked")
}
