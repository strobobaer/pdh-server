package web

// Anmeldung per QR-Code, installierte Webseite am Handy: Seite „Am PC anmelden“ (scannen, ansehen, mit Passkey und Zahl
// bestätigen), dazu Verknüpfen, Entfernen und der Schalter auf der Seite „Zwei-Faktor-Anmeldung“.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-webauthn/webauthn/protocol"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/users"
)

const (
	qrPhonePath   = "/am-pc-anmelden"
	qrPhoneCookie = "pdh_qr" // dieses Handy ist verknüpft (nur Bedienung, kein Nachweis)

	passkeyUseQRLink    = "handy-verknuepfen"
	passkeyUseQRApprove = "am-pc-bestaetigen"
)

// qrPhoneTexts: Ergebnisse auf der Seite am Handy (übersetzt mit tr).
var qrPhoneTexts = map[string]string{
	qrOK:        "Bestätigt. Der PC meldet dich jetzt an.",
	qrRejected:  "Abgelehnt. Warst du das nicht, kennt jemand dein Kennwort: Ändere es sofort und melde dich bei der IT.",
	qrWrong:     "Die Zahl war falsch. Lass dir am PC einen neuen QR-Code zeigen.",
	qrExpired:   "Dieser QR-Code gilt nicht mehr. Lass dir am PC einen neuen zeigen.",
	qrUnknown:   "Dieser QR-Code gehört nicht zu einer Anmeldung deines Kontos.",
	qrUsed:      "Zu spät: Der PC ist bereits angemeldet. Warst du das nicht, beende alle Anmeldungen deines Kontos und ändere sofort dein Kennwort.",
	qrNoPhone:   "Dieses Handy ist nicht verknüpft. Schalte es unter „Zwei-Faktor-Anmeldung“ ein.",
	"passkey":   "Das Handy hat dich nicht bestätigt. Bitte erneut versuchen.",
	"abgelehnt": "Die Anmeldung wurde bereits abgelehnt.",
	"fehler":    "Das hat nicht geklappt. Bitte erneut versuchen.",
}

type qrApproveData struct {
	BaseData
	On, Own, Linked bool
	Code            string
	View            *qrView // Angaben zum PC; nil = noch nichts gescannt
	Ask, Stand      string
	Msg, Err        string
}

// qrPhoneRow: ein verknüpftes Handy auf der Zwei-Faktor-Seite.
type qrPhoneRow struct {
	ID, Name string
	App      bool
	Created  time.Time
	LastUsed *time.Time
}

// Kind: Teil der Adresse zum Entfernen.
func (p qrPhoneRow) Kind() string {
	if p.App {
		return "app"
	}
	return "web"
}

// qrPageData: Abschnitt „Mit dem Handy am PC anmelden“ der Zwei-Faktor-Seite.
type qrPageData struct {
	QROn        bool
	QRInstalled bool // Seite läuft als installierte Webseite
	QRThis      bool // dieses Handy ist schon verknüpft
	QRPasskey   bool // unter dieser Adresse gibt es einen Passkey der Person
	QRAsk       string
	QRStand     string
	QRPhones    []qrPhoneRow
}

func (h *Handler) qrPhones(ctx context.Context, uid string) ([]qrPhoneRow, error) {
	rows, err := h.db.Query(ctx, `SELECT l.id::text, k.name, false, l.created_at, l.last_used_at
			FROM login_qr_phones l JOIN user_passkeys k ON k.id = l.passkey_id WHERE l.user_id = $1::uuid
		UNION ALL SELECT id::text, COALESCE(NULLIF(trim(label), ''), 'PDH-App'), true, qr_login_at, NULL
			FROM app_devices WHERE user_id = $1::uuid AND `+qrAppReady+` ORDER BY 4, 1`, uid)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[qrPhoneRow])
}

func qrPhoneMarked(r *http.Request) bool {
	c, err := r.Cookie(qrPhoneCookie)
	return err == nil && c.Value == "1"
}

func (h *Handler) qrPage(r *http.Request, u *users.User) (d qrPageData, err error) {
	if d.QROn = h.qrLoginOn(r.Context()); !d.QROn {
		return d, nil
	}
	if d.QRPhones, err = h.qrPhones(r.Context(), u.ID); err != nil {
		return d, err
	}
	web := false
	for _, p := range d.QRPhones {
		web = web || !p.App
	}
	d.QRInstalled = pwaClient(r)
	d.QRThis = d.QRInstalled && web && qrPhoneMarked(r)
	if rp, ok := h.passkeyRPFor(r); ok && d.QRInstalled && !d.QRThis {
		if d.QRPasskey = h.passkeyExists(r.Context(), u.ID, rp.ID); d.QRPasskey {
			d.QRAsk, d.QRStand, err = h.qrPasskeyAsk(r, u, passkeyUseQRLink, "")
		}
	}
	return d, err
}

// qrPasskeyAsk: Frage an das Handy (Gesicht, Finger, PIN) und der unterschriebene Stand dazu. about bindet sie an den
// gescannten Code.
func (h *Handler) qrPasskeyAsk(r *http.Request, u *users.User, use, about string) (ask, stand string, err error) {
	rp, ok := h.passkeyRPFor(r)
	if !ok {
		return "", "", nil
	}
	wa, err := rp.webauthn()
	if err != nil {
		return "", "", err
	}
	q, sess, err := wa.BeginDiscoverableLogin()
	if err != nil {
		return "", "", err
	}
	raw, err := json.Marshal(q.Response)
	if err != nil {
		return "", "", err
	}
	stand, err = h.passkeySeal(passkeyState{Use: use, Challenge: sess.Challenge, RP: rp.ID, Bind: passkeySession(r), Sub: u.ID,
		Epoch: passkeyEpoch(u) + "/" + about})
	return string(raw), stand, err
}

// qrPasskeyProof prüft die Antwort des Handys: ein Passkey genau dieser Person. Liefert seine Kennung; why != "" = abgewiesen
// (skip: gar nicht verglichen, kein Fehlversuch). Nur hinter factorBrake aufrufen.
func (h *Handler) qrPasskeyProof(ctx context.Context, r *http.Request, u *users.User, use, about string) (cred []byte, why string, skip bool, err error) {
	rp, ok := h.passkeyRPFor(r)
	if !ok {
		return nil, "unter dieser adresse nicht möglich", true, nil
	}
	challenge, err := h.passkeyOpen(r.PostFormValue("stand"), passkeyState{Use: use, RP: rp.ID, Bind: passkeySession(r), Sub: u.ID,
		Epoch: passkeyEpoch(u) + "/" + about})
	if err != nil {
		return nil, "herausforderung abgelaufen oder fremd", true, nil
	}
	if err := h.passkeyConsume(ctx, challenge); errors.Is(err, errPasskeyStale) {
		return nil, "herausforderung schon benutzt", true, nil
	} else if err != nil {
		return nil, "", true, err
	}
	ans, err := protocol.ParseCredentialRequestResponseBytes([]byte(r.PostFormValue("antwort")))
	if err != nil {
		return nil, "antwort unlesbar", false, nil
	}
	if id, err := uuid.FromBytes(ans.Response.UserHandle); err != nil || id.String() != u.ID {
		return nil, "passkey einer anderen person", false, nil
	}
	var v passkeyVerdict
	ok, err = h.passkeyVerify(ctx, rp, challenge, ans, u, "", &v)
	if err != nil {
		return nil, "", true, err
	}
	if !ok {
		return nil, firstNonEmpty(v.why, "passkey nicht angenommen"), false, nil
	}
	return ans.RawID, "", false, nil
}

func qrName(u *users.User) string { return strings.TrimSpace(u.FirstName + " " + u.LastName) }

// qrApproveShow zeigt die Seite am Handy; code "" = zum Scannen. msg und errText sind fertige Texte.
func (h *Handler) qrApproveShow(w http.ResponseWriter, r *http.Request, code, msg, errText string) {
	tfaNoStore(w)
	u, _, own := h.twoFactorActor(r)
	d := qrApproveData{BaseData: h.baseData(r, "qr_approve", "Am PC anmelden", "Am PC anmelden"), Own: own, Msg: msg, Err: errText}
	lang := h.requestLang(r)
	d.On = own && h.qrLoginOn(r.Context())
	if d.On {
		if err := h.qrApproveFill(w, r, u, code, lang, &d); err != nil {
			componentLog("auth").Error().Err(err).Msg("qr-anmeldung: seite am handy")
			d.View, d.Err = nil, tr(lang, qrPhoneTexts["fehler"])
		}
	}
	h.render(w, "qr_approve", d)
}

func (h *Handler) qrApproveFill(w http.ResponseWriter, r *http.Request, u *users.User, code, lang string, d *qrApproveData) error {
	phones, err := h.qrPhones(r.Context(), u.ID)
	if err != nil {
		return err
	}
	for _, p := range phones {
		d.Linked = d.Linked || !p.App
	}
	if !d.Linked {
		if qrPhoneMarked(r) { // inzwischen entfernt: Der Eintrag im Benutzermenü verschwindet
			http.SetCookie(w, &http.Cookie{Name: qrPhoneCookie, Path: "/", MaxAge: -1})
		}
		return nil
	}
	if code == "" {
		return nil
	}
	v, err := h.qrLookup(r.Context(), u.ID, code, h.requestOrigin(r), "")
	if err != nil {
		return err
	}
	switch v.State {
	case qrOpen:
		if d.Ask, d.Stand, err = h.qrPasskeyAsk(r, u, passkeyUseQRApprove, qrCodeHash(code)); err != nil {
			return err
		}
		d.View, d.Code = &v, strings.TrimSpace(code)
	case qrOK:
		d.Msg = tr(lang, qrPhoneTexts[qrOK])
	case qrRejected:
		d.Err = tr(lang, qrPhoneTexts["abgelehnt"])
	default:
		d.Err = tr(lang, qrPhoneTexts[v.State])
	}
	return nil
}

// QRApprovePage: GET /am-pc-anmelden – zum Scannen. Ein Code in der Adresse zählt nicht (ein fremder Link könnte sonst die
// Frage nach der Bestätigung öffnen). „Bestätigt“ und „abgelehnt“ stehen hier nur mit der Kennung einer eigenen Anfrage,
// die wirklich so steht (?vorgang=).
func (h *Handler) QRApprovePage(w http.ResponseWriter, r *http.Request) {
	q, lang := r.URL.Query(), h.requestLang(r)
	msg, bad := "", q.Get("err")
	if bad == qrOK || bad == qrRejected {
		bad = ""
	}
	if id := q.Get("vorgang"); id != "" {
		if u, _, own := h.twoFactorActor(r); own && h.qrLoginOn(r.Context()) {
			switch state, err := h.qrDone(r.Context(), u.ID, id); {
			case err != nil:
				componentLog("auth").Error().Err(err).Msg("qr-anmeldung: ergebnis lesen")
				bad = "fehler"
			case state == qrOK || state == qrRejected:
				msg = state
			case state == qrExpired:
				bad = qrExpired
			}
		}
	}
	h.qrApproveShow(w, r, "", tr(lang, qrPhoneTexts[msg]), tr(lang, qrPhoneTexts[bad]))
}

// QRApproveScan: POST /am-pc-anmelden – der eben gescannte Code. Nur von einer Seite des PDH (pdhScanDone in pdh-code.js);
// sonst bleibt es beim Scannen.
func (h *Handler) QRApproveScan(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, passkeyBodyMax)
	code := ""
	if !h.qrForeign(r) {
		if code = strings.TrimSpace(r.PostFormValue("code")); code == "" {
			code = "-" // nichts Lesbares gescannt: „gehört nicht zu einer Anmeldung deines Kontos“
		}
	}
	h.qrApproveShow(w, r, code, "", "")
}

func qrApproveBack(w http.ResponseWriter, r *http.Request, key, value string) {
	http.Redirect(w, r, qrPhonePath+"?"+key+"="+value, http.StatusSeeOther)
}

// qrIDOf: Kennung der Anfrage zu einem Code für die Weiterleitung; "" = nicht lesbar (dann ohne Meldung).
func (h *Handler) qrIDOf(ctx context.Context, uid, code string) (id string) {
	if err := h.db.QueryRow(ctx, `SELECT id::text FROM login_qr_requests WHERE code_hash = $1 AND user_id = $2::uuid`, qrCodeHash(code), uid).Scan(&id); err != nil {
		componentLog("auth").Warn().Err(err).Msg("qr-anmeldung: kennung der anfrage")
	}
	return id
}

// QRApproveConfirm: POST /am-pc-anmelden/bestaetigen – Passkey des verknüpften Handys und die Zahl vom PC.
func (h *Handler) QRApproveConfirm(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, passkeyBodyMax)
	u, _, own := h.twoFactorActor(r)
	if !own || !h.qrLoginOn(r.Context()) {
		qrApproveBack(w, r, "err", "fehler")
		return
	}
	code, state, why, phone := r.PostFormValue("code"), "passkey", "", ""
	res, err := h.factorBrake(r, func(ctx context.Context) (totpResult, error) {
		cred, bad, skip, err := h.qrPasskeyProof(ctx, r, u, passkeyUseQRApprove, qrCodeHash(code))
		if why = bad; err != nil || bad != "" {
			return totpResult{Unchecked: skip}, err
		}
		var by qrPhone
		err = h.db.QueryRow(ctx, `SELECT l.id::text FROM login_qr_phones l JOIN user_passkeys k ON k.id = l.passkey_id
			WHERE k.credential_id = $1 AND l.user_id = $2::uuid`, cred, u.ID).Scan(&by.Phone)
		if errors.Is(err, pgx.ErrNoRows) {
			state = qrNoPhone
			return totpResult{Unchecked: true}, nil
		}
		if err != nil {
			return totpResult{Unchecked: true}, err
		}
		state, phone, err = h.qrApprove(ctx, u.ID, code, r.PostFormValue("number"), by)
		return totpResult{OK: state == qrOK, Unchecked: state != qrWrong}, err
	})
	if err != nil {
		componentLog("auth").Error().Err(err).Msg("qr-anmeldung: bestätigen")
		qrApproveBack(w, r, "err", "fehler")
		return
	}
	if res.OK {
		authLog(r, true, "qr-code", u.Username, u.ID, qrName(u), "am handy bestätigt: "+phone)
		qrApproveBack(w, r, "vorgang", h.qrIDOf(r.Context(), u.ID, code))
		return
	}
	if why == "" && state == "passkey" {
		why = "gebremst"
	}
	authLog(r, false, "qr-code", u.Username, u.ID, qrName(u), "am handy nicht bestätigt: "+firstNonEmpty(why, state))
	if state != "passkey" {
		qrApproveBack(w, r, "err", state)
		return
	}
	// die Anfrage gilt noch: gleich noch einmal, mit neuer Frage an das Handy
	lang := h.requestLang(r)
	text := tr(lang, qrPhoneTexts["passkey"])
	if res.Wait > 0 {
		text = authWaitText(lang, res.Wait)
	}
	h.qrApproveShow(w, r, code, "", text)
}

// QRApproveReject: POST /am-pc-anmelden/ablehnen – ohne weiteren Nachweis, aber wie die Angaben zum PC nur mit verknüpftem
// Handy.
func (h *Handler) QRApproveReject(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, passkeyBodyMax)
	u, _, own := h.twoFactorActor(r)
	if !own || !h.qrLoginOn(r.Context()) {
		qrApproveBack(w, r, "err", "fehler")
		return
	}
	var linked bool
	err := h.db.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM login_qr_phones WHERE user_id = $1::uuid)`, u.ID).Scan(&linked)
	if err == nil && !linked {
		qrApproveBack(w, r, "err", qrNoPhone)
		return
	}
	var v qrView
	if err == nil {
		v, err = h.qrReject(r.Context(), u.ID, r.PostFormValue("code"), "")
	}
	if err != nil {
		componentLog("auth").Error().Err(err).Msg("qr-anmeldung: ablehnen")
		qrApproveBack(w, r, "err", "fehler")
		return
	}
	authLog(r, false, "qr-code", u.Username, u.ID, qrName(u), v.rejectNote())
	if v.State != qrRejected {
		qrApproveBack(w, r, "err", v.State)
		return
	}
	qrApproveBack(w, r, "vorgang", v.ID)
}

// ── Seite „Zwei-Faktor-Anmeldung“ ────────────────────────────

// QRPhoneLink: POST /zwei-faktor/handy/verknuepfen – der Passkey dieses Handys bestätigt ab jetzt Anmeldungen am PC.
func (h *Handler) QRPhoneLink(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, passkeyBodyMax)
	u, _, own := h.twoFactorActor(r)
	if !own || !h.qrLoginOn(r.Context()) {
		twoFactorBack(w, r, "err", "sitzung")
		return
	}
	if !pwaClient(r) {
		twoFactorBack(w, r, "err", "qr-seite")
		return
	}
	name, why, fresh := "", "", false
	res, err := h.factorBrake(r, func(ctx context.Context) (totpResult, error) {
		cred, bad, skip, err := h.qrPasskeyProof(ctx, r, u, passkeyUseQRLink, "")
		if why = bad; err != nil || bad != "" {
			return totpResult{Unchecked: skip}, err
		}
		err = pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
			var one int
			if err := tx.QueryRow(ctx, `SELECT 1 FROM user_totp WHERE user_id = $1::uuid AND confirmed_at IS NOT NULL FOR UPDATE`, u.ID).Scan(&one); err != nil {
				return err
			}
			var pk string
			if err := tx.QueryRow(ctx, `SELECT id::text, name FROM user_passkeys WHERE credential_id = $1 AND user_id = $2::uuid FOR KEY SHARE`,
				cred, u.ID).Scan(&pk, &name); err != nil {
				return err
			}
			tag, err := tx.Exec(ctx, `INSERT INTO login_qr_phones (user_id, passkey_id) VALUES ($1::uuid, $2::uuid) ON CONFLICT (passkey_id) DO NOTHING`, u.ID, pk)
			fresh = err == nil && tag.RowsAffected() == 1
			return err
		})
		return totpResult{OK: err == nil, Unchecked: true}, err
	})
	if errors.Is(err, pgx.ErrNoRows) { // Code oder Passkey eben zurückgesetzt
		twoFactorBack(w, r, "err", "pk-alt")
		return
	}
	if err != nil {
		componentLog("auth").Error().Err(err).Msg("qr-anmeldung: handy verknüpfen")
		twoFactorBack(w, r, "err", "fehler")
		return
	}
	if !res.OK {
		authLog(r, false, "qr-code", u.Username, u.ID, qrName(u), "handy nicht verknüpft: "+firstNonEmpty(why, "gebremst"))
		twoFactorBack(w, r, "err", "pk-fehler")
		return
	}
	http.SetCookie(w, &http.Cookie{Name: qrPhoneCookie, Value: "1", Path: "/", MaxAge: 365 * 24 * 3600, HttpOnly: true,
		Secure: requestIsHTTPS(r), SameSite: http.SameSiteLaxMode})
	if fresh {
		authLog(r, true, "qr-code", u.Username, u.ID, qrName(u), "handy verknüpft: "+name)
		h.ssoNotifyPerson(r.Context(), u.ID, qrNotice(name, true))
	}
	twoFactorBack(w, r, "msg", "qr-handy")
}

// QRPhoneRemove: POST /zwei-faktor/handy/{art}/{id}/entfernen – das Handy bestätigt keine Anmeldungen mehr. Passkey und
// PDH-App bleiben.
func (h *Handler) QRPhoneRemove(w http.ResponseWriter, r *http.Request) {
	u, s, own := h.twoFactorActor(r)
	kind, id := chi.URLParam(r, "art"), chi.URLParam(r, "id")
	if !own || h.Mirror().On || !bareUUIDRe.MatchString(id) || (kind != "web" && kind != "app") {
		twoFactorBack(w, r, "err", "sitzung")
		return
	}
	if !h.twoFactorFresh(r, u, s) {
		twoFactorBack(w, r, "err", "nachweis")
		return
	}
	var name string
	var err error
	if kind == "app" {
		name, err = h.qrAppLink(r.Context(), u.ID, id, false)
	} else {
		name, err = h.qrUnlink(r.Context(), u.ID, `DELETE FROM login_qr_phones l USING user_passkeys k WHERE k.id = l.passkey_id
			AND l.id = $1::uuid AND l.user_id = $2::uuid RETURNING k.name`, id)
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		componentLog("auth").Error().Err(err).Msg("qr-anmeldung: handy entfernen")
		twoFactorBack(w, r, "err", "fehler")
		return
	}
	if err == nil {
		authLog(r, true, "qr-code", u.Username, u.ID, qrName(u), "handy entfernt: "+name)
		h.ssoNotifyPerson(r.Context(), u.ID, qrNotice(name, false))
	}
	twoFactorBack(w, r, "msg", "qr-weg")
}

// qrAppLink schaltet die QR-Anmeldung an einem App-Gerät der Person ein oder aus; pgx.ErrNoRows: Gerät ungeeignet
// (gesperrt, Team-Gerät, ohne zweiten Faktor) oder schon aus.
func (h *Handler) qrAppLink(ctx context.Context, uid, device string, on bool) (name string, err error) {
	const back = ` RETURNING COALESCE(NULLIF(trim(label), ''), 'PDH-App')`
	if !on {
		return h.qrUnlink(ctx, uid, `UPDATE app_devices SET qr_login_at = NULL WHERE id = $1::uuid AND user_id = $2::uuid AND qr_login_at IS NOT NULL`+back, device)
	}
	err = h.db.QueryRow(ctx, `UPDATE app_devices SET qr_login_at = COALESCE(qr_login_at, now()) WHERE id = $1::uuid AND user_id = $2::uuid
		AND revoked_at IS NULL AND mfa AND NOT team`+back, device, uid).Scan(&name)
	return name, err
}

// qrUnlink entfernt ein Handy (q mit Kennung und Person, liefert den Namen) und macht in derselben Transaktion alle offenen
// und bestätigten Anfragen ungültig.
func (h *Handler) qrUnlink(ctx context.Context, uid, q, id string) (name string, err error) {
	err = pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT 1 FROM user_totp WHERE user_id = $1::uuid FOR UPDATE`, uid); err != nil { // Sperrreihenfolge, hält qrApprove und qrStart auf
			return err
		}
		if err := tx.QueryRow(ctx, q, id, uid).Scan(&name); err != nil {
			return err
		}
		return qrDropOpen(ctx, tx, uid)
	})
	return name, err
}

// QRSwitchSave: POST /zwei-faktor/qr-schalter – wie die Regel nur mit dem Recht „Security“ und selbst mit Zwei-Faktor
// angemeldet. Einschalten eröffnet einen weiteren Weg zum zweiten Faktor und braucht deshalb einen frischen Nachweis.
func (h *Handler) QRSwitchSave(w http.ResponseWriter, r *http.Request) {
	u, s, own := h.twoFactorActor(r)
	if !h.hasPermEverywhere(r, permTwoFactorSwitch) {
		twoFactorBack(w, r, "err", "recht")
		return
	}
	active, err := false, error(nil)
	if own {
		active, err = h.totpActive(r.Context(), u.ID)
	}
	if err != nil || !active || !tfaIsFull(r.Context(), u.ID) || h.Mirror().On {
		twoFactorBack(w, r, "err", "selbst")
		return
	}
	v, msg := "off", "qr-ab"
	if r.PostFormValue("on") == "1" {
		if v, msg = "on", "qr-an"; !h.twoFactorFresh(r, u, s) {
			twoFactorBack(w, r, "err", "nachweis")
			return
		}
	}
	err = pgx.BeginFunc(r.Context(), h.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(r.Context(), `INSERT INTO app_settings (key, value, updated_at) VALUES ($1, $2, now())
			ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()`, qrLoginSetting, v); err != nil {
			return err
		}
		_, err := tx.Exec(r.Context(), `DELETE FROM login_qr_requests`) // offene Anfragen gelten nicht weiter
		return err
	})
	if err != nil {
		componentLog("auth").Error().Err(err).Msg("qr-anmeldung: schalter")
		twoFactorBack(w, r, "err", "fehler")
		return
	}
	authLog(r, true, "qr-code", u.Username, u.ID, qrName(u), "schalter: "+v)
	twoFactorBack(w, r, "msg", msg)
}

func qrNotice(name string, on bool) string {
	what := "kann jetzt Anmeldungen am PC bestätigen"
	if !on {
		what = "bestätigt keine Anmeldungen am PC mehr"
	}
	return fmt.Sprintf("Das Handy „%s“ %s (%s). Warst du das nicht, melde dich bitte sofort bei der IT.", name, what, time.Now().Format("02.01.2006 15:04"))
}
