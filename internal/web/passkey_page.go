package web

// Passkeys auf der Seite „Zwei-Faktor-Anmeldung“: einrichten (Kennwort und Code, dann bestätigt das Gerät), auflisten,
// entfernen. Nur am aktiven Server und nur mit eingerichtetem Code (TOTP).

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
	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/users"
)

// passkeyPageData: was die Seite über Passkeys zeigt.
type passkeyPageData struct {
	Passkeys     []passkeyRow
	PasskeyHere  bool     // unter dieser Adresse möglich
	PasskeyAddrs []string // sonst: Adressen, unter denen es geht
	// zweiter Schritt des Einrichtens: Frage an das Gerät, unterschriebener Stand, vorgeschlagener Name
	PasskeyAsk, PasskeyState, PasskeyName string
}

func (h *Handler) passkeyPage(r *http.Request, uid string) (d passkeyPageData, err error) {
	rp, ok := h.passkeyRPFor(r)
	if d.PasskeyHere = ok; !ok {
		d.PasskeyAddrs = h.passkeyAddrs(r.Context())
	}
	d.Passkeys, err = h.passkeyRows(r.Context(), uid, rp.ID)
	return d, err
}

// passkeySession: Bindung der Einrichtung an die laufende Anmeldung. In der installierten Web-App wird das Token
// zwischendurch verlängert – dort zählt die Kennung der Kette.
func passkeySession(r *http.Request) string {
	c, err := r.Cookie(sessionCookieName)
	if err != nil || c.Value == "" {
		return ""
	}
	return tokenFingerprint(firstNonEmpty(sessionChain(c.Value), c.Value))
}

// passkeyDeviceName: Namensvorschlag aus der Kennung des Browsers.
func passkeyDeviceName(ua string) string {
	for _, d := range [][2]string{{"iPhone", "iPhone"}, {"iPad", "iPad"}, {"Android", "Android"}, {"Windows", "Windows-PC"},
		{"Macintosh", "Mac"}, {"Linux", "Linux-PC"}} {
		if strings.Contains(ua, d[0]) {
			return d[1]
		}
	}
	return "Passkey"
}

// passkeyActor: gemeinsame Bedingungen vor dem Einrichten; "" = in Ordnung, sonst der Schlüssel der Meldung.
func (h *Handler) passkeyActor(r *http.Request) (*users.User, sessionTok, passkeyRP, string) {
	u, s, own := h.twoFactorActor(r)
	if !own || h.Mirror().On {
		return u, s, passkeyRP{}, "sitzung"
	}
	rp, ok := h.passkeyRPFor(r)
	if !ok {
		return u, s, rp, "pk-adresse"
	}
	if active, err := h.totpActive(r.Context(), u.ID); err != nil {
		return u, s, rp, "fehler"
	} else if !active {
		return u, s, rp, "pk-erst"
	}
	return u, s, rp, ""
}

// PasskeySetup: POST /zwei-faktor/passkey/einrichten – nach Kennwort und Code die Frage an das Gerät zeigen.
func (h *Handler) PasskeySetup(w http.ResponseWriter, r *http.Request) {
	u, s, rp, bad := h.passkeyActor(r)
	if bad != "" {
		twoFactorBack(w, r, "err", bad)
		return
	}
	if !h.twoFactorProve(r, u, s) {
		twoFactorBack(w, r, "err", "kennwort")
		return
	}
	if totpIsBackup(r.PostFormValue("code")) { // gar nicht erst prüfen: Er wäre verbraucht und nähme alle Passkeys mit
		twoFactorBack(w, r, "err", "pk-app")
		return
	}
	if res, err := h.totpCheckAt(r, u.ID, r.PostFormValue("code"), ""); err != nil || !res.OK {
		twoFactorBack(w, r, "err", "code")
		return
	}
	ask, state, err := h.passkeyAsk(r, u, rp)
	if err != nil {
		componentLog("auth").Error().Err(err).Msg("passkey: einrichten")
		twoFactorBack(w, r, "err", "fehler")
		return
	}
	h.twoFactorShow(w, r, func(d *TwoFactorData) {
		d.PasskeyAsk, d.PasskeyState, d.PasskeyName = ask, state, passkeyDeviceName(r.UserAgent())
	})
}

func (h *Handler) passkeyAsk(r *http.Request, u *users.User, rp passkeyRP) (ask, state string, err error) {
	wa, err := rp.webauthn()
	if err != nil {
		return "", "", err
	}
	pu, err := newPasskeyUser(u)
	if err != nil {
		return "", "", err
	}
	have, err := h.passkeyDescriptors(r.Context(), u.ID, rp.ID)
	if err != nil {
		return "", "", err
	}
	opts, sess, err := wa.BeginRegistration(pu, webauthn.WithExclusions(have))
	if err != nil {
		return "", "", err
	}
	raw, err := json.Marshal(opts.Response)
	if err != nil {
		return "", "", err
	}
	state, err = h.passkeySeal(passkeyState{Use: passkeyUseNew, Challenge: sess.Challenge, RP: rp.ID, Bind: passkeySession(r), Sub: u.ID, Epoch: passkeyEpoch(u)})
	return string(raw), state, err
}

// PasskeyConfirm: POST /zwei-faktor/passkey/bestaetigen – Antwort des Geräts prüfen und den Passkey speichern.
func (h *Handler) PasskeyConfirm(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, passkeyBodyMax)
	u, _, rp, bad := h.passkeyActor(r)
	if bad != "" {
		twoFactorBack(w, r, "err", bad)
		return
	}
	challenge, err := h.passkeyOpen(r.PostFormValue("stand"), passkeyState{Use: passkeyUseNew, RP: rp.ID, Bind: passkeySession(r), Sub: u.ID, Epoch: passkeyEpoch(u)})
	if err == nil {
		err = h.passkeyConsume(r.Context(), challenge)
	}
	if errors.Is(err, errPasskeyStale) {
		twoFactorBack(w, r, "err", "pk-alt")
		return
	}
	var cred *webauthn.Credential
	if err == nil {
		if cred, err = passkeyCreated(rp, u, challenge, r.PostFormValue("antwort")); err != nil {
			componentLog("auth").Warn().Err(err).Str("user", u.ID).Msg("passkey: bestätigung des geräts ungültig")
			twoFactorBack(w, r, "err", "pk-fehler")
			return
		}
		name := truncateRunes(strings.TrimSpace(r.PostFormValue("name")), passkeyNameMax)
		if name == "" || hasControlChar(name) {
			name = passkeyDeviceName(r.UserAgent())
		}
		if err = h.passkeyStore(r.Context(), u, rp.ID, name, cred); err == nil {
			authLog(r, true, "passkey", u.Username, u.ID, strings.TrimSpace(u.FirstName+" "+u.LastName), "eingerichtet")
			h.ssoNotifyPerson(r.Context(), u.ID, passkeyNoticeOn(name))
			passkeyRemember(w, r)
			twoFactorBack(w, r, "msg", "pk-an")
			return
		}
	}
	switch {
	case errors.Is(err, errPasskeyStale): // seit Beginn Ersatzcode benutzt oder zurückgesetzt
		twoFactorBack(w, r, "err", "pk-alt")
	case errors.Is(err, errPasskeyFull):
		twoFactorBack(w, r, "err", "pk-voll")
	case errors.Is(err, errPasskeyDup):
		twoFactorBack(w, r, "err", "pk-doppelt")
	case errors.Is(err, pgx.ErrNoRows): // der Code wurde inzwischen zurückgesetzt
		twoFactorBack(w, r, "err", "pk-erst")
	default:
		componentLog("auth").Error().Err(err).Msg("passkey: speichern")
		twoFactorBack(w, r, "err", "fehler")
	}
}

func passkeyCreated(rp passkeyRP, u *users.User, challenge, answer string) (*webauthn.Credential, error) {
	wa, err := rp.webauthn()
	if err != nil {
		return nil, err
	}
	pu, err := newPasskeyUser(u)
	if err != nil {
		return nil, err
	}
	ans, err := protocol.ParseCredentialCreationResponseBytes([]byte(answer))
	if err != nil {
		return nil, err
	}
	return wa.CreateCredential(pu, webauthn.SessionData{Challenge: challenge, RelyingPartyID: rp.ID, UserID: pu.id,
		UserVerification: protocol.VerificationRequired, CredParams: webauthn.CredentialParametersDefault()}, ans)
}

// PasskeyRemove: POST /zwei-faktor/passkey/{id}/entfernen – mit Kennwort oder Code. Beendet alle anderen Anmeldungen der
// Person: Meist fehlt das Gerät, und dort ist sie vielleicht noch angemeldet.
func (h *Handler) PasskeyRemove(w http.ResponseWriter, r *http.Request) {
	u, s, own := h.twoFactorActor(r)
	id := chi.URLParam(r, "id")
	if !own || h.Mirror().On || !bareUUIDRe.MatchString(id) {
		twoFactorBack(w, r, "err", "sitzung")
		return
	}
	if !h.twoFactorFresh(r, u, s) {
		twoFactorBack(w, r, "err", "nachweis")
		return
	}
	name, gone := "", false
	err := pgx.BeginFunc(r.Context(), h.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(r.Context(), endSessionsSQL, u.ID); err != nil {
			return err
		}
		err := tx.QueryRow(r.Context(), `DELETE FROM user_passkeys WHERE id = $1::uuid AND user_id = $2::uuid RETURNING name`, id, u.ID).Scan(&name)
		if gone = errors.Is(err, pgx.ErrNoRows); gone { // schon weg (zweiter Reiter, Ersatzcode): Die Anmeldungen enden trotzdem
			return nil
		}
		return err
	})
	if err != nil {
		componentLog("auth").Error().Err(err).Msg("passkey: entfernen")
		twoFactorBack(w, r, "err", "fehler")
		return
	}
	if gone {
		authLog(r, true, "passkey", u.Username, u.ID, strings.TrimSpace(u.FirstName+" "+u.LastName), "war schon entfernt, anmeldungen beendet")
	} else {
		authLog(r, true, "passkey", u.Username, u.ID, strings.TrimSpace(u.FirstName+" "+u.LastName), "entfernt")
		h.ssoNotifyPerson(r.Context(), u.ID, passkeyNoticeOff(name))
	}
	h.twoFactorForgetCaches(u.ID)
	h.twoFactorKeepSession(w, r, u.ID, s)
	twoFactorBack(w, r, "msg", "pk-weg")
}

// twoFactorKeepSession: diese Anmeldung läuft weiter, wenn alle anderen beendet wurden.
func (h *Handler) twoFactorKeepSession(w http.ResponseWriter, r *http.Request, uid string, s sessionTok) {
	if fresh, err := h.loadAccount(context.WithoutCancel(r.Context()), uid); err == nil && fresh != nil {
		h.reissueSession(w, r, fresh, s)
	}
}

// Hinweise an die Person (Direktnachricht und E-Mail, wie beim Code).
func passkeyNoticeOn(name string) string {
	return fmt.Sprintf("Für dein PDH-Konto wurde der Passkey „%s“ eingerichtet (%s). Warst du das nicht, melde dich bitte sofort bei der IT.",
		name, time.Now().Format("02.01.2006 15:04"))
}

func passkeyNoticeOff(name string) string {
	return fmt.Sprintf("Der Passkey „%s“ deines PDH-Kontos wurde entfernt (%s). Warst du das nicht, melde dich bitte sofort bei der IT.",
		name, time.Now().Format("02.01.2006 15:04"))
}

// backupCodeNotice: Hinweis nach einem Ersatzcode – passkeys und apps: was er außer den Anmeldungen beendet hat.
func backupCodeNotice(passkeys, apps bool) string {
	s := fmt.Sprintf("Für dein PDH-Konto wurde ein Ersatzcode benutzt (%s). Alle anderen Anmeldungen sind deshalb beendet.", time.Now().Format("02.01.2006 15:04"))
	if passkeys {
		s += " Deine Passkeys sind entfernt; du kannst sie neu einrichten."
	}
	if apps {
		s += " Die PDH-App ist auf allen deinen Geräten abgemeldet; für ein neues Gerät stellst du in der App wieder eine Anfrage."
	}
	return s + " Warst du das nicht, melde dich bitte sofort bei der IT."
}

func passkeyNoticeClone(name string) string {
	return fmt.Sprintf("Eine Anmeldung mit deinem Passkey „%s“ wurde abgewiesen (%s): Vielleicht gibt es eine Kopie davon. Entferne ihn unter „Zwei-Faktor-Anmeldung“ und richte ihn neu ein.",
		name, time.Now().Format("02.01.2006 15:04"))
}
