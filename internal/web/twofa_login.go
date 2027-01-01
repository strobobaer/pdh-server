package web

// Zwei-Faktor: zweiter Schritt der Anmeldung, Sitzungen und gleitende Frist der installierten Web-App.
//
// Halbe Anmeldung (Kennwort richtig, Code fehlt): keine Sitzung, kein Token. Der Zwischenstand steht in einem eigenen
// Cookie, unterschrieben mit einem eigenen Schlüssel – es gilt nirgends sonst als Anmeldung.

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"rsc.io/qr"

	"pdh/internal/core/totp"
	"pdh/internal/core/users"
)

const (
	twoFACookie     = "pdh_2fa"
	twoFATTL        = 10 * time.Minute
	pwaCookie       = "pdh_app" // setzt der Browser in der installierten Web-App (display-mode: standalone)
	pwaIdle         = 24 * time.Hour
	msgLoginExpired = "Die Anmeldung ist abgelaufen. Bitte melde dich erneut an."
	msgTOTPBad      = "Der Code stimmt nicht."
	msgTOTPNeed     = "Bitte den 6-stelligen Code aus der Authenticator-App eingeben."
)

// pwaClient: Anfrage aus der installierten Web-App? Die Angabe kommt vom Browser und ist fälschbar – sie bewirkt nur
// die gleitende statt der festen Frist (nie mehr Rechte, nie länger als 24 Stunden ohne Benutzung).
func pwaClient(r *http.Request) bool {
	c, err := r.Cookie(pwaCookie)
	return err == nil && c.Value == "1"
}

// browserClaims: Laufzeit und zusätzliche Claims einer Browser-Sitzung.
func (h *Handler) browserClaims(r *http.Request, u *users.User, o requestOrigin, mfa, sso bool) (time.Duration, map[string]interface{}) {
	ttl, extra := h.sessionTTL(u, o), map[string]interface{}{}
	if mfa {
		extra[claimMFA] = true
	}
	if sso {
		ttl = 24 * time.Hour // eine SSO-Anmeldung gilt 24 Stunden
	}
	if pwaClient(r) && !u.IsSystemUser {
		b := make([]byte, 12)
		if _, err := rand.Read(b); err == nil {
			ttl, extra["pwa"], extra["sid"] = pwaIdle, true, hex.EncodeToString(b)
		}
	}
	return ttl, extra
}

// issueBrowserSession stellt das Token einer Anmeldung im Browser aus.
func (h *Handler) issueBrowserSession(r *http.Request, u *users.User, amr string, o requestOrigin, mfa bool) (string, error) {
	ttl, extra := h.browserClaims(r, u, o, mfa, false)
	return h.issueSessionWith(u, ttl, amr, o, extra)
}

// secondStep: braucht die Anmeldung mit Kennwort noch einen Schritt? code: Konto mit zweitem Faktor. enrol: der
// Schalter ist an, die Person ist Administrator und kein aktiver Administrator hat den zweiten Faktor.
func (h *Handler) secondStep(r *http.Request, u *users.User) (code, enrol bool, err error) {
	code, err = h.totpActive(r.Context(), u.ID)
	if err != nil || code {
		return code, false, err
	}
	if h.db == nil || u.Role.Base() != users.RoleAdmin || u.IsSystemUser || h.Mirror().On || !h.twoFactorOn(r.Context()) {
		return false, false, nil
	}
	exists, err := h.totpAdminExists(r.Context(), "")
	return false, err == nil && !exists, err
}

func (h *Handler) twoFAKey() []byte { return []byte("pdh/2fa-pending/" + h.jwtSecret) }

// pendingLogin: halbe Anmeldung – der erste Schritt ist geschafft, der zweite fehlt.
type pendingLogin struct {
	User  *users.User
	Next  string
	Enrol string // Kennung des Schlüssels beim Pflicht-Einrichten (totpPrint); "" = Code eines eingerichteten Faktors
	Via   string // "" = Kennwort, viaNextcloud = Start aus Nextcloud
	Bind  string // Prüfsumme der Zufallskennung dieser halben Anmeldung (QR-Code, qr_login.go); "" = älterer Ausweis
	IAT   int64  // Ausstellungszeit des Ausweises
}

const viaNextcloud = "nextcloud"

// startSecondStep merkt die halbe Anmeldung und zeigt die Code-Seite. Beim Pflicht-Einrichten entsteht dafür immer ein
// neuer Schlüssel: einen früher angezeigten kann jemand anderes gesehen haben.
func (h *Handler) startSecondStep(w http.ResponseWriter, r *http.Request, u *users.User, next string, enrol bool, via string) {
	print := ""
	var err error
	if enrol {
		var secret []byte
		if secret, err = h.totpPending(r.Context(), u.ID, true); err == nil {
			print = totpPrint(secret)
		}
	}
	now := time.Now()
	tok := ""
	if err == nil {
		tok, err = jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
			"sub": u.ID, "next": next, "enrol": print, "via": via, "sid": ssoRandom(16), "iat": u.TokenIAT(now), "exp": now.Add(twoFATTL).Unix(),
		}).SignedString(h.twoFAKey())
	}
	if err != nil {
		componentLog("auth").Error().Err(err).Msg("zwei-faktor: zweiter schritt")
		h.render(w, "login", h.loginDataFor(r, "Anmeldung fehlgeschlagen"))
		return
	}
	http.SetCookie(w, &http.Cookie{Name: twoFACookie, Value: tok, Path: "/login", MaxAge: int(twoFATTL.Seconds()),
		HttpOnly: true, Secure: requestIsHTTPS(r), SameSite: http.SameSiteLaxMode})
	http.Redirect(w, r, "/login/2fa", http.StatusFound)
}

// secondStepUser: Stand der halben Anmeldung; nil = abgelaufen oder Konto inzwischen geändert.
func (h *Handler) secondStepUser(r *http.Request) *pendingLogin {
	c, err := r.Cookie(twoFACookie)
	if err != nil || c.Value == "" {
		return nil
	}
	tok, err := jwt.Parse(c.Value, func(t *jwt.Token) (interface{}, error) {
		if t.Method != jwt.SigningMethodHS256 {
			return nil, jwt.ErrSignatureInvalid
		}
		return h.twoFAKey(), nil
	})
	if err != nil || !tok.Valid {
		return nil
	}
	claims, _ := tok.Claims.(jwt.MapClaims)
	sub, _ := claims["sub"].(string)
	iat, _ := claims["iat"].(float64)
	u, err := h.loadAccount(r.Context(), sub)
	if err != nil || u == nil || !u.Active || u.TokenStale(int64(iat)) {
		return nil
	}
	p := &pendingLogin{User: u, IAT: int64(iat)}
	if sid, _ := claims["sid"].(string); sid != "" {
		p.Bind = qrHash("browser", sid)
	}
	p.Via, _ = claims["via"].(string)
	denied := false
	if p.Via == viaNextcloud {
		denied = h.ssoNextcloudDenied(r.Context(), u.ID)
	} else {
		denied = h.ssoPasswordDenied(r.Context(), u, "passwort")
	}
	if ok, _ := externalAllows(u, false); !ok || denied {
		return nil
	}
	next, _ := claims["next"].(string)
	p.Next = loginNext(next)
	p.Enrol, _ = claims["enrol"].(string)
	return p
}

// confirmSecondFactor: Kennwort-Wege mit eigenem Formular (Wartung, Schnellanmeldung, Entsperren). Konto ohne
// zweiten Faktor: unverändert (beschränkt). Mit: nur mit richtigem Code; dann die Person mit ihren Rechten.
// msg != "" = abweisen.
func (h *Handler) confirmSecondFactor(r *http.Request, u *users.User, code string) (*users.User, string) {
	has, err := h.totpActive(r.Context(), u.ID)
	if err != nil {
		componentLog("auth").Error().Err(err).Msg("zwei-faktor: konto prüfen")
		return u, tr(h.requestLang(r), msgAuthDown)
	}
	if !has {
		return u, ""
	}
	if strings.TrimSpace(code) == "" {
		return u, tr(h.requestLang(r), msgTOTPNeed)
	}
	res, err := h.totpCheckAt(r, u.ID, code, "")
	if err != nil {
		componentLog("auth").Error().Err(err).Msg("zwei-faktor: prüfen")
		return u, tr(h.requestLang(r), msgAuthDown)
	}
	if !res.OK {
		return u, h.totpWaitText(r, res)
	}
	tfaFull(r.Context(), u.ID)
	c := *u
	c.Role = u.Role.Base()
	res.renew(&c)
	return &c, ""
}

// qrDataURI: QR-Code auf dem Server erzeugen (nie über einen fremden Dienst).
func qrDataURI(text string) template.URL {
	code, err := qr.Encode(text, qr.M)
	if err != nil {
		return ""
	}
	return template.URL("data:image/png;base64," + base64.StdEncoding.EncodeToString(code.PNG()))
}

func groupSecret(s string) string {
	var out []string
	for len(s) > 4 {
		out, s = append(out, s[:4]), s[4:]
	}
	return strings.Join(append(out, s), " ")
}

func totpAccountName(u *users.User) string {
	if u.Username != "" {
		return u.Username
	}
	return u.Email
}

func totpEnrolView(u *users.User, secret []byte) (template.URL, string) {
	return qrDataURI(totp.URI("PDH", totpAccountName(u), secret)), groupSecret(totp.EncodeSecret(secret))
}

func (h *Handler) totpWaitText(r *http.Request, res totpResult) string {
	if res.Wait > 0 {
		return authWaitText(h.requestLang(r), res.Wait)
	}
	return tr(h.requestLang(r), msgTOTPBad)
}

func (h *Handler) twoFAData(r *http.Request, p *pendingLogin, errText string) (LoginData, error) {
	d := h.loginDataFor(r, "")
	d.Mode, d.Error, d.Passkey, d.PasskeyElsewhere = "2fa", errText, false, false
	if p.Enrol == "" {
		rp, ok := h.passkeyRPFor(r)
		d.Passkey = ok && h.passkeyExists(r.Context(), p.User.ID, rp.ID)
		d.QRLogin = h.qrOffered(r, p)
		return d, nil
	}
	secret, err := h.totpShown(r.Context(), p.User.ID, p.Enrol)
	if err != nil {
		return d, err
	}
	d.Mode = "2fa-setup"
	d.QR, d.Secret = totpEnrolView(p.User, secret)
	return d, nil
}

// LoginTwoFactorPage: GET /login/2fa.
func (h *Handler) LoginTwoFactorPage(w http.ResponseWriter, r *http.Request) {
	tfaNoStore(w)
	p := h.secondStepUser(r)
	if p == nil {
		h.render(w, "login", h.loginDataFor(r, msgLoginExpired))
		return
	}
	d, err := h.twoFAData(r, p, "")
	if errors.Is(err, errTOTPOther) {
		d = h.loginDataFor(r, msgLoginExpired)
	} else if err != nil {
		componentLog("auth").Error().Err(err).Msg("zwei-faktor: seite")
		d = h.loginDataFor(r, "Anmeldung fehlgeschlagen")
	}
	h.render(w, "login", d)
}

// LoginTwoFactorPost: POST /login/2fa – erst mit richtigem Code entsteht die Sitzung.
func (h *Handler) LoginTwoFactorPost(w http.ResponseWriter, r *http.Request) {
	tfaNoStore(w) // jede Antwort: Schlüssel und Ersatzcodes bleiben nie im Zwischenspeicher
	_ = r.ParseForm()
	p := h.secondStepUser(r)
	if p == nil {
		h.render(w, "login", h.loginDataFor(r, msgLoginExpired))
		return
	}
	u := p.User
	name := strings.TrimSpace(u.FirstName + " " + u.LastName)
	res, err := h.totpCheckAt(r, u.ID, r.FormValue("code"), p.Enrol)
	if errors.Is(err, errTOTPOther) {
		h.render(w, "login", h.loginDataFor(r, msgLoginExpired))
		return
	}
	if err != nil {
		componentLog("auth").Error().Err(err).Msg("zwei-faktor: prüfen")
		h.render(w, "login", h.loginDataFor(r, "Anmeldung gerade nicht möglich. Bitte später erneut versuchen."))
		return
	}
	if !res.OK {
		authLog(r, false, "zwei-faktor", u.Username, u.ID, name, "code falsch oder gebremst")
		d, err := h.twoFAData(r, p, h.totpWaitText(r, res))
		if err != nil {
			d = h.loginDataFor(r, "Anmeldung fehlgeschlagen")
		}
		h.render(w, "login", d)
		return
	}
	tfaFull(r.Context(), u.ID)
	res.renew(u)
	if p.Enrol != "" {
		h.ssoNotifyPerson(r.Context(), u.ID, twoFactorNoticeOn())
	}
	reason := ""
	if res.Backup {
		reason = "mit Ersatzcode"
	}
	h.loginWithFactor(w, r, p, "zwei-faktor", reason, res.Codes)
}

// loginWithFactor: beide Faktoren sind geprüft (Kennwort und Code oder Passkey) – Spiegel-Regel, Pflichtwechsel des
// Kennworts, Sitzung, Protokoll und Weiterleitung. codes: neue Ersatzcodes nach dem Pflicht-Einrichten.
func (h *Handler) loginWithFactor(w http.ResponseWriter, r *http.Request, p *pendingLogin, method, reason string, codes []string) {
	u, next := p.User, p.Next
	name := strings.TrimSpace(u.FirstName + " " + u.LastName)
	if h.mirrorLoginRefused(w, r, u, method, u.Username) {
		return
	}
	http.SetCookie(w, &http.Cookie{Name: twoFACookie, Value: "", Path: "/login", MaxAge: -1})
	if p.Via == viaNextcloud {
		authLog(r, true, method, u.Username, u.ID, name, firstNonEmpty(reason, "start aus nextcloud"))
		h.ssoFinish(w, r, u, "nextcloud", u.Username, map[string]interface{}{"sso": "nextcloud"}, next, true)
		return
	}
	finish := func(target string) {
		if p.Enrol == "" {
			http.Redirect(w, r, target, http.StatusFound)
			return
		}
		d := h.loginDataFor(r, "") // Ersatzcodes einmal zeigen
		d.Mode, d.Codes, d.Next = "2fa-codes", codes, target
		h.render(w, "login", d)
	}
	if due, why := h.passwordChangeDue(r, u); due {
		// Pflichtwechsel erst nach dem zweiten Schritt; das Wechsel-Token trägt den Nachweis, dass er geschafft ist
		authLog(r, true, method, u.Username, u.ID, name, "passwortwechsel noetig: "+why)
		target, err := h.passwordChangeTarget(r.Context(), w, u, next, true)
		if err != nil {
			h.render(w, "login", h.loginDataFor(r, "Anmeldung fehlgeschlagen"))
			return
		}
		finish(target)
		return
	}
	o := h.requestOrigin(r)
	token, err := h.issueBrowserSession(r, u, "pwd", o, true)
	if err != nil {
		h.render(w, "login", h.loginDataFor(r, "Anmeldung fehlgeschlagen"))
		return
	}
	setSessionCookie(w, r, &http.Cookie{Value: token, Path: "/", MaxAge: 86400, SameSite: http.SameSiteLaxMode})
	http.SetCookie(w, &http.Cookie{Name: "pdh_user_id", Value: u.ID, Path: "/", MaxAge: 86400, SameSite: http.SameSiteLaxMode})
	markWelcome(w)
	authLog(r, true, method, u.Username, u.ID, name, reason)
	h.forgetDevice(w, r) // Konten mit zweitem Faktor werden nie gemerkt
	h.scanJumpMark(w, r, u.ID, next)
	finish(h.afterLogin(r.Context(), u.ID, next))
}

func tfaNoStore(w http.ResponseWriter) { w.Header().Set("Cache-Control", "no-store") }

// Hinweise an die Person, wenn sich ihr zweiter Faktor ändert (wie bei der Bindung an einen SSO-Anbieter).
func twoFactorNoticeOn() string {
	return fmt.Sprintf("Für dein PDH-Konto wurde die Zwei-Faktor-Anmeldung eingerichtet (%s). Warst du das nicht, melde dich bitte sofort bei der IT.",
		time.Now().Format("02.01.2006 15:04"))
}

func twoFactorNoticeOff() string {
	return fmt.Sprintf("Die Zwei-Faktor-Anmeldung deines PDH-Kontos wurde abgeschaltet (%s). Warst du das nicht, melde dich bitte sofort bei der IT.",
		time.Now().Format("02.01.2006 15:04"))
}

func twoFactorNoticeReset(by string) string {
	return fmt.Sprintf("Die Zwei-Faktor-Anmeldung deines PDH-Kontos wurde zurückgesetzt (durch %s, %s). Du bist überall abgemeldet, auch in der PDH-App. Weißt du davon nichts, melde dich bitte sofort bei der IT.",
		by, time.Now().Format("02.01.2006 15:04"))
}

const (
	twoFAHintCookie = "pdh_2fa_hint"
	// twoFALaterCookie: „Später“ am Hinweis (setzt der Knopf, frame-2fa-hint); gilt bis zur nächsten Anmeldung.
	twoFALaterCookie = "pdh_2fa_later"
)

// markTwoFactorHint: nach einer Anmeldung ohne zweiten Faktor ein paar Minuten daran erinnern.
func markTwoFactorHint(w http.ResponseWriter, uid string) {
	http.SetCookie(w, &http.Cookie{Name: twoFAHintCookie, Value: uid, Path: "/", MaxAge: 120, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	http.SetCookie(w, &http.Cookie{Name: twoFALaterCookie, Path: "/", MaxAge: -1, SameSite: http.SameSiteLaxMode})
}

func twoFactorHintFor(r *http.Request, uid string) bool {
	if later, err := r.Cookie(twoFALaterCookie); err == nil && later.Value == "1" {
		return false
	}
	c, err := r.Cookie(twoFAHintCookie)
	return err == nil && c.Value == uid
}

// SessionActive: POST /session/aktiv – die installierte Web-App meldet eine Benutzung (Tipp, Taste). Nur dieser Weg
// verlängert die Sitzung; Hintergrundabfragen (Live-Verbindungen, Polling, Push) tun es nie.
func (h *Handler) SessionActive(w http.ResponseWriter, r *http.Request) {
	c, err := r.Cookie(sessionCookieName)
	u := h.sessionUser(r) // Rückzug, Sperre, Kennwort- und Rollenwechsel beenden auch diese Sitzungen
	if err != nil || u == nil {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	s := h.parseSessionToken(c.Value)
	claims := h.jwtClaims(c.Value)
	if s.problem != "" || claims == nil || !s.pwa || s.device != "" || s.tsess != "" || s.override || s.boardVisit ||
		time.Until(time.Unix(s.exp, 0)) > pwaIdle-5*time.Minute {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	claims["exp"] = time.Now().Add(pwaIdle).Unix() // iat bleibt: Kennwortwechsel usw. wirken weiter
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(h.jwtSecret))
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	setSessionCookie(w, r, &http.Cookie{Value: token, Path: "/", MaxAge: 86400, SameSite: http.SameSiteLaxMode})
	http.SetCookie(w, &http.Cookie{Name: "pdh_user_id", Value: u.ID, Path: "/", MaxAge: 86400, SameSite: http.SameSiteLaxMode})
	w.WriteHeader(http.StatusNoContent)
}
