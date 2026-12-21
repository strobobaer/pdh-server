package web

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"net"
	"net/http"
	"strings"
	"time"

	"pdh/internal/core/users"
	"pdh/internal/modules/document"
	"pdh/pkg/database"
)

// Passwort vergessen / zuruecksetzen / aendern.
//
// Ablauf "vergessen": Anmeldeseite → /login/forgot (E-Mail oder Benutzername)
// → PDH schickt einen einmaligen Link (1 Stunde gueltig) an die hinterlegte
// E-Mail-Adresse → /login/reset?token=… → neues Passwort. Gespeichert wird
// nur der SHA-256-Hash des Tokens. Die Antwort ist immer dieselbe, damit
// niemand ausprobieren kann, welche Konten es gibt. Der Link nutzt nur die
// eingestellte oeffentliche Adresse (PDH_PUBLIC_URL), nie den Host der
// Anfrage – sonst koennte ein Angreifer Links auf seinen Server umbiegen.

const (
	passwordResetTTL     = time.Hour
	passwordResetPerUser = 3  // Links je Konto und Stunde
	passwordResetPerIP   = 30 // Anfragen je Adresse und Stunde (hinter einem Proxy teilen sich viele eine Adresse)
)

// passwordResetBaseURL: oeffentliche Adresse fuer den Link ("" = nicht eingerichtet).
func (h *Handler) passwordResetBaseURL() string {
	return strings.TrimRight(strings.TrimSpace(h.mailConfig().PublicURL), "/")
}

func (h *Handler) passwordResetAvailable() bool {
	return h.mailConfigured() && h.passwordResetBaseURL() != ""
}

func hashResetToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (h *Handler) LoginForgotPage(w http.ResponseWriter, r *http.Request) {
	d := h.loginDataFor(r, "")
	d.Mode = "forgot"
	if !h.passwordResetAvailable() {
		d.Error = tr(d.Lang, "Das Zurücksetzen per E-Mail ist auf diesem Server nicht eingerichtet. Bitte wende dich an einen Administrator – er kann dir ein neues Passwort vergeben.")
	}
	h.render(w, "login", d)
}

func (h *Handler) LoginForgotPost(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	d := h.loginDataFor(r, "")
	d.Mode = "forgot"
	if !h.passwordResetAvailable() {
		d.Error = tr(d.Lang, "Das Zurücksetzen per E-Mail ist auf diesem Server nicht eingerichtet. Bitte wende dich an einen Administrator – er kann dir ein neues Passwort vergeben.")
		h.render(w, "login", d)
		return
	}
	login := strings.TrimSpace(r.FormValue("email"))
	if login == "" || len(login) > 255 {
		d.Error = tr(d.Lang, "Bitte E-Mail oder Benutzername eingeben.")
		h.render(w, "login", d)
		return
	}
	// Immer dieselbe Antwort – ob es das Konto gibt, verraet die Seite nicht.
	d.Notice = tr(d.Lang, "Wenn es ein Konto mit diesen Angaben und einer hinterlegten E-Mail-Adresse gibt, haben wir dir einen Link zum Zurücksetzen geschickt. Er gilt eine Stunde. Schau auch im Spam-Ordner nach.") + " " + tr(d.Lang, "Konten ohne E-Mail-Adresse (z. B. Zeitarbeit) haben keinen Link: Bitte einen Administrator bitten, ein neues Kennwort zu vergeben.")
	if h.ssoOnly(r.Context()) { // „Nur SSO“: für alle dieselbe Antwort – wer nicht ausgenommen ist, bekommt keinen Link
		d.Notice = tr(d.Lang, "Die Anmeldung läuft über das Firmenkonto (SSO). Ein Passwort gibt es dafür nicht zurückzusetzen. Wenn du eine Ausnahme hast, haben wir dir einen Link geschickt, sonst wende dich an deinen Administrator.")
	}
	// Absender wie bei der Anmeldebremse (auth_origin.go): hinter Proxy oder Cloudflare zählt die
	// Adresse des Absenders, nicht die des Proxys (sonst teilen sich alle ein Kontingent).
	ip := senderKey(h.requestOrigin(r))
	lang := d.Lang
	go h.sendPasswordReset(login, ip, lang)
	h.render(w, "login", d)
}

// sendPasswordReset laeuft im Hintergrund, damit die Antwortzeit nichts verraet.
func (h *Handler) sendPasswordReset(login, ip, lang string) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	ev := func(ok bool, userID, reason string) {
		e := componentLog("auth").Info()
		if !ok {
			e = componentLog("auth").Warn()
		}
		e.Str("verfahren", "passwort-vergessen").Str("login", login).Str("ip", ip).Str("user", userID).Str("grund", reason).Msg("passwort zuruecksetzen angefordert")
	}
	var ipCount int
	if err := h.db.QueryRow(ctx, `SELECT COUNT(*) FROM password_resets WHERE requested_ip = $1 AND created_at > NOW() - INTERVAL '1 hour'`, ip).Scan(&ipCount); err != nil {
		ev(false, "", err.Error())
		return
	}
	if ipCount >= passwordResetPerIP {
		ev(false, "", "zu viele anfragen von dieser adresse")
		return
	}
	u, err := h.users.GetByIdentifier(ctx, login)
	if err != nil {
		ev(false, "", "kein passendes konto")
		return
	}
	if u.IsSystemUser || strings.TrimSpace(u.Email) == "" {
		ev(false, u.ID, "systemnutzer oder keine e-mail-adresse")
		return
	}
	if h.ssoPasswordDenied(ctx, u, "passwort") { // „Nur SSO“: kein Link an Personen ohne Ausnahme
		ev(false, u.ID, "nur sso: kein passwort-link")
		return
	}
	var userCount int
	_ = h.db.QueryRow(ctx, `SELECT COUNT(*) FROM password_resets WHERE user_id = $1::uuid AND created_at > NOW() - INTERVAL '1 hour'`, u.ID).Scan(&userCount)
	if userCount >= passwordResetPerUser {
		ev(false, u.ID, "zu viele links fuer dieses konto")
		return
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		ev(false, u.ID, err.Error())
		return
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	if _, err := h.db.Exec(ctx, `INSERT INTO password_resets (user_id, token_hash, expires_at, requested_ip) VALUES ($1::uuid, $2, $3, $4)`,
		u.ID, hashResetToken(token), time.Now().Add(passwordResetTTL), ip); err != nil {
		ev(false, u.ID, err.Error())
		return
	}
	link := h.passwordResetBaseURL() + "/login/reset?token=" + token
	app := firstNonEmpty(h.branding().AppName, "PDH")
	name := strings.TrimSpace(u.FirstName + " " + u.LastName)
	esc := template.HTMLEscapeString
	body := fmt.Sprintf(`<div style="font-family:Arial,Helvetica,sans-serif;font-size:14px;color:#111;max-width:520px">
<p>%s %s,</p>
<p>%s</p>
<p><a href="%s" style="display:inline-block;background:#4f6ef7;color:#fff;padding:10px 18px;border-radius:8px;text-decoration:none">%s</a></p>
<p style="font-size:12px;color:#555">%s<br><span style="word-break:break-all">%s</span></p>
<p style="font-size:12px;color:#555">%s</p>
</div>`,
		esc(tr(lang, "Hallo")), esc(name),
		esc(fmt.Sprintf(tr(lang, "für dein Konto bei %s wurde ein neues Passwort angefordert. Über den Link vergibst du ein neues Passwort. Er gilt eine Stunde und nur einmal."), app)),
		esc(link), esc(tr(lang, "Neues Passwort vergeben")),
		esc(tr(lang, "Funktioniert der Knopf nicht, kopiere diese Adresse in den Browser:")), esc(link),
		esc(tr(lang, "Du hast nichts angefordert? Dann ignoriere diese E-Mail – dein Passwort bleibt unverändert.")))
	subject := app + " – " + tr(lang, "Passwort zurücksetzen")
	var sendErr error
	if spec, custom := h.textMailSpec(ctx, document.KindMailReset); custom {
		button := `<p><a href="` + esc(link) + `" style="display:inline-block;background:#4f6ef7;color:#fff;padding:10px 18px;border-radius:8px;text-decoration:none">` +
			esc(tr(lang, "Neues Passwort vergeben")) + `</a></p>`
		s, text := document.RenderMail(spec, map[string]string{"App": app, "Name": name, "Link": link, "Knopf": button})
		sendErr = h.sendMailSpec(spec, []string{u.Email}, s,
			`<div style="font-family:Arial,Helvetica,sans-serif;font-size:14px;color:#111;max-width:520px">`+text+`</div>`, "")
	} else {
		sendErr = h.sendMail([]string{u.Email}, subject, body)
	}
	if err := sendErr; err != nil {
		ev(false, u.ID, "e-mail: "+err.Error())
		return
	}
	ev(true, u.ID, "")
}

// resetTokenUser: gueltiger, unbenutzter Link → Benutzer-ID.
func (h *Handler) resetTokenUser(ctx context.Context, token string) (string, error) {
	if token == "" || len(token) > 100 {
		return "", errors.New("ungueltig")
	}
	var userID string
	err := h.db.QueryRow(ctx, `SELECT pr.user_id::text FROM password_resets pr JOIN users u ON u.id = pr.user_id
		WHERE pr.token_hash = $1 AND pr.used_at IS NULL AND pr.expires_at > NOW() AND u.active = true`, hashResetToken(token)).Scan(&userID)
	if err == nil && h.ssoResetDenied(ctx, userID) {
		return "", errors.New("nur sso")
	}
	return userID, err
}

// ssoResetDenied: „Nur SSO“ – ein schon ausgestellter Link setzt für Personen ohne Ausnahme kein Kennwort mehr.
func (h *Handler) ssoResetDenied(ctx context.Context, userID string) bool {
	u, err := h.users.GetByID(ctx, userID)
	return err == nil && h.ssoPasswordDenied(ctx, u, "passwort")
}

const resetLinkInvalid = "Der Link ist abgelaufen oder wurde schon benutzt. Fordere einfach einen neuen an."

func (h *Handler) LoginResetPage(w http.ResponseWriter, r *http.Request) {
	d := h.loginDataFor(r, "")
	d.Mode = "reset"
	d.Token = r.URL.Query().Get("token")
	d.Rules = h.passwordRules(r, d.Lang)
	if _, err := h.resetTokenUser(r.Context(), d.Token); err != nil {
		d.Mode, d.Token = "forgot", ""
		d.Error = tr(d.Lang, resetLinkInvalid)
	}
	h.render(w, "login", d)
}

func (h *Handler) LoginResetPost(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	ctx := r.Context()
	d := h.loginDataFor(r, "")
	d.Mode = "reset"
	d.Token = r.FormValue("token")
	pw := r.FormValue("password")
	if pw != r.FormValue("password2") {
		d.Error = tr(d.Lang, "Die beiden Passwörter stimmen nicht überein.")
		h.render(w, "login", d)
		return
	}
	d.Rules = h.passwordRules(r, d.Lang)
	// Richtlinie und Wiederverwendung pruefen, bevor der Link verbraucht wird
	if uid, err := h.resetTokenUser(ctx, d.Token); err == nil {
		if err := h.users.CheckNewPassword(ctx, uid, pw); err != nil {
			d.Error = tr(d.Lang, err.Error())
			h.render(w, "login", d)
			return
		}
	} else {
		d.Mode, d.Token = "forgot", ""
		d.Error = tr(d.Lang, resetLinkInvalid)
		h.render(w, "login", d)
		return
	}
	// Link verbrauchen (atomar) – erst dann das Passwort setzen
	var userID string
	err := h.db.QueryRow(ctx, `UPDATE password_resets pr SET used_at = NOW() FROM users u
		WHERE u.id = pr.user_id AND u.active = true AND pr.token_hash = $1 AND pr.used_at IS NULL AND pr.expires_at > NOW()
		RETURNING pr.user_id::text`, hashResetToken(d.Token)).Scan(&userID)
	if err != nil {
		d.Mode, d.Token = "forgot", ""
		d.Error = tr(d.Lang, resetLinkInvalid)
		h.render(w, "login", d)
		return
	}
	if err := h.users.SetPassword(ctx, userID, pw); err != nil {
		componentLog("auth").Error().Err(err).Str("user", userID).Msg("passwort zuruecksetzen fehlgeschlagen")
		d.Mode, d.Token = "forgot", ""
		d.Error = tr(d.Lang, "Das Passwort konnte nicht gespeichert werden. Bitte fordere einen neuen Link an.")
		h.render(w, "login", d)
		return
	}
	// weitere offene Links dieses Kontos entwerten
	_, _ = h.db.Exec(ctx, `UPDATE password_resets SET used_at = NOW() WHERE user_id = $1::uuid AND used_at IS NULL`, userID)
	authLog(r, true, "passwort-zurueckgesetzt", "", userID, h.cachedUserName(ctx, userID), "")
	d = h.loginDataFor(r, "")
	d.Notice = tr(d.Lang, "Dein Passwort wurde geändert. Du kannst dich jetzt damit anmelden.")
	h.render(w, "login", d)
}

// AccountPasswordWeb: POST /users/me/password – eigenes Passwort aendern (HTMX).
func (h *Handler) AccountPasswordWeb(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	u := getUser(r)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fail := func(msg string) {
		fmt.Fprintf(w, `<span style="color:var(--red)"><i class="ti ti-alert-circle"></i> %s</span>`, template.HTMLEscapeString(msg))
	}
	pw := r.FormValue("password")
	if pw != r.FormValue("password2") {
		fail("Die beiden neuen Passwörter stimmen nicht überein.")
		return
	}
	// Das aktuelle Passwort wird wie bei der Anmeldung gebremst geprüft (Konto und Absender). Bei einem
	// Konto ohne Passwort gibt es nichts zu prüfen. Die Prüfung nimmt den Stand aus der Datenbank,
	// nicht den aus der Sitzung.
	cur, err := h.users.GetByID(r.Context(), u.ID)
	if err != nil || cur == nil {
		// Der Stand lässt sich nicht lesen: nicht auf den Sitzungsstand zurückfallen, sondern abbrechen.
		componentLog("auth").Error().Err(err).Str("user", u.ID).Msg("passwort ändern: konto nicht lesbar")
		authLog(r, false, "passwort-aendern", "", u.ID, strings.TrimSpace(u.FirstName+" "+u.LastName), "konto nicht lesbar")
		fail(tr(h.requestLang(r), "Anmeldung gerade nicht möglich. Bitte später erneut versuchen."))
		return
	}
	if out := h.checkCurrentPassword(r, cur, r.FormValue("current")); !out.OK {
		// Das Protokoll hat checkPassword geschrieben.
		if out.Blocked() || out.Down() || out.Place() {
			fail(out.Text(h.requestLang(r)))
		} else {
			fail(users.ErrWrongPassword.Error())
		}
		return
	}
	err = h.users.ChangePassword(r.Context(), u.ID, r.FormValue("current"), pw)
	if err != nil {
		fail(accountPasswordErrText(h.requestLang(r), err))
		return
	}
	authLog(r, true, "passwort-aendern", "", u.ID, strings.TrimSpace(u.FirstName+" "+u.LastName), "")
	h.apiAcc.forget(u.ID)
	h.keepOwnSession(w, r, cur) // dieses Gerät bleibt angemeldet, alle anderen Anmeldungen enden (Migration 404)
	fmt.Fprint(w, `<span style="color:var(--green)"><i class="ti ti-check"></i> Passwort geändert – auf allen anderen Geräten meldest du dich neu an.</span>`)
}

// accountPasswordErrText: Fehler beim Ändern des eigenen Passworts für die Anzeige – Regeln der
// Passwort-Richtlinie im Wortlaut, Fehler der Datenbank als allgemeiner Satz (Ursache im Protokoll).
func accountPasswordErrText(lang string, err error) string {
	return tr(lang, database.UserError(err).Error())
}

// canChangeOwnPassword: zeigt das Benutzermenü „Passwort ändern“? Nur Personen mit lokalem Passwort;
// Konten nur mit Karte/SSO, Systembenutzer (Terminal, Leitstand), Gast und die kurze
// Override-Anmeldung haben keinen Knopf.
func canChangeOwnPassword(u *users.User, override bool) bool {
	return u != nil && u.ID != "" && !u.IsSystemUser && !override && u.PasswordHash != ""
}

// AccountPasswordPage: GET /account/password – Benutzermenü „Passwort ändern“. Zeigt dieselbe
// Maske wie der Pflichtwechsel (login.gohtml, Modus „change“), im angemeldeten Zustand zusätzlich
// mit dem aktuellen Passwort. Kein eigenes Recht: jede Person ändert nur ihr eigenes Passwort,
// wie die Karte unter „Mein Konto“ (POST /users/me/password).
func (h *Handler) AccountPasswordPage(w http.ResponseWriter, r *http.Request) {
	if u := getUser(r); !canChangeOwnPassword(u, false) {
		http.Redirect(w, r, "/users/me", http.StatusSeeOther)
		return
	}
	d := h.loginDataFor(r, "")
	d.Mode, d.Self = "change", true
	d.Next = loginNext(r.URL.Query().Get("next"))
	d.Rules = h.passwordRules(r, d.Lang)
	h.render(w, "login", d)
}

// AccountPasswordPost: POST /account/password – wie „Mein Konto → Passwort ändern“: aktuelles
// Passwort gebremst prüfen, Richtlinie über users.ChangePassword, dieses Gerät bleibt angemeldet.
func (h *Handler) AccountPasswordPost(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	u := getUser(r)
	if !canChangeOwnPassword(u, false) {
		http.Redirect(w, r, "/users/me", http.StatusSeeOther)
		return
	}
	d := h.loginDataFor(r, "")
	d.Mode, d.Self = "change", true
	d.Next = loginNext(r.FormValue("next"))
	d.Rules = h.passwordRules(r, d.Lang)
	fail := func(msg string) {
		d.Error = tr(d.Lang, msg)
		h.render(w, "login", d)
	}
	pw := r.FormValue("password")
	if pw != r.FormValue("password2") {
		fail("Die beiden Passwörter stimmen nicht überein.")
		return
	}
	cur, err := h.users.GetByID(r.Context(), u.ID)
	if err != nil || cur == nil {
		componentLog("auth").Error().Err(err).Str("user", u.ID).Msg("passwort ändern: konto nicht lesbar")
		fail("Anmeldung gerade nicht möglich. Bitte später erneut versuchen.")
		return
	}
	if out := h.checkCurrentPassword(r, cur, r.FormValue("current")); !out.OK {
		if out.Blocked() || out.Down() || out.Place() {
			d.Error = out.Text(d.Lang)
			h.render(w, "login", d)
		} else {
			fail(users.ErrWrongPassword.Error())
		}
		return
	}
	if err := h.users.ChangePassword(r.Context(), u.ID, r.FormValue("current"), pw); err != nil {
		d.Error = accountPasswordErrText(d.Lang, err)
		h.render(w, "login", d)
		return
	}
	authLog(r, true, "passwort-aendern", "", u.ID, strings.TrimSpace(u.FirstName+" "+u.LastName), "")
	h.apiAcc.forget(u.ID)
	h.keepOwnSession(w, r, cur)
	http.Redirect(w, r, d.Next, http.StatusSeeOther)
}
