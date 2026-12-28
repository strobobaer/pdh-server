package web

// Zwei-Faktor: zweiter Schritt der Anmeldung, Sitzungen und gleitende Frist der installierten Web-App.
//
// Halbe Anmeldung (Kennwort richtig, Code fehlt): keine Sitzung, kein Token. Der Zwischenstand steht in einem eigenen
// Cookie, unterschrieben mit einem eigenen Schlüssel – es gilt nirgends sonst als Anmeldung.

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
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
	twoFACookie = "pdh_2fa"
	twoFATTL    = 10 * time.Minute
	pwaCookie   = "pdh_app" // setzt der Browser in der installierten Web-App (display-mode: standalone)
	pwaIdle     = 24 * time.Hour
	msgTOTPBad  = "Der Code stimmt nicht."
	msgTOTPNeed = "Bitte den 6-stelligen Code aus der Authenticator-App eingeben."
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

// startSecondStep merkt die halbe Anmeldung und zeigt die Code-Seite.
func (h *Handler) startSecondStep(w http.ResponseWriter, r *http.Request, u *users.User, next string, enrol bool) {
	now := time.Now()
	tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"sub": u.ID, "next": next, "enrol": enrol, "iat": now.Unix(), "exp": now.Add(twoFATTL).Unix(),
	}).SignedString(h.twoFAKey())
	if err != nil {
		h.render(w, "login", h.loginDataFor(r, "Anmeldung fehlgeschlagen"))
		return
	}
	http.SetCookie(w, &http.Cookie{Name: twoFACookie, Value: tok, Path: "/login", MaxAge: int(twoFATTL.Seconds()),
		HttpOnly: true, Secure: requestIsHTTPS(r), SameSite: http.SameSiteLaxMode})
	http.Redirect(w, r, "/login/2fa", http.StatusFound)
}

// secondStepUser: Person und Stand der halben Anmeldung; nil = abgelaufen oder Konto inzwischen geändert.
func (h *Handler) secondStepUser(r *http.Request) (*users.User, string, bool) {
	c, err := r.Cookie(twoFACookie)
	if err != nil || c.Value == "" {
		return nil, "", false
	}
	tok, err := jwt.Parse(c.Value, func(t *jwt.Token) (interface{}, error) {
		if t.Method != jwt.SigningMethodHS256 {
			return nil, jwt.ErrSignatureInvalid
		}
		return h.twoFAKey(), nil
	})
	if err != nil || !tok.Valid {
		return nil, "", false
	}
	claims, _ := tok.Claims.(jwt.MapClaims)
	sub, _ := claims["sub"].(string)
	iat, _ := claims["iat"].(float64)
	u, err := h.users.GetByID(r.Context(), sub)
	if err != nil || u == nil || !u.Active || u.TokenStale(int64(iat)) {
		return nil, "", false
	}
	if ok, _ := externalAllows(u, false); !ok || h.ssoPasswordDenied(r.Context(), u, "passwort") {
		return nil, "", false
	}
	next, _ := claims["next"].(string)
	enrol, _ := claims["enrol"].(bool)
	return u, loginNext(next), enrol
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
	res, err := h.totpCheck(r.Context(), u.ID, code, false)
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

func (h *Handler) twoFAData(r *http.Request, u *users.User, enrol bool, errText string) (LoginData, error) {
	d := h.loginDataFor(r, "")
	d.Mode, d.Error = "2fa", errText
	if !enrol {
		return d, nil
	}
	secret, err := h.totpPending(r.Context(), u.ID, false)
	if err != nil {
		return d, err
	}
	d.Mode = "2fa-setup"
	d.QR, d.Secret = totpEnrolView(u, secret)
	return d, nil
}

// LoginTwoFactorPage: GET /login/2fa.
func (h *Handler) LoginTwoFactorPage(w http.ResponseWriter, r *http.Request) {
	u, _, enrol := h.secondStepUser(r)
	if u == nil {
		h.render(w, "login", h.loginDataFor(r, "Die Anmeldung ist abgelaufen. Bitte melde dich erneut an."))
		return
	}
	d, err := h.twoFAData(r, u, enrol, "")
	if err != nil {
		componentLog("auth").Error().Err(err).Msg("zwei-faktor: seite")
		d = h.loginDataFor(r, "Anmeldung fehlgeschlagen")
	}
	w.Header().Set("Cache-Control", "no-store")
	h.render(w, "login", d)
}

// LoginTwoFactorPost: POST /login/2fa – erst mit richtigem Code entsteht die Sitzung.
func (h *Handler) LoginTwoFactorPost(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	u, next, enrol := h.secondStepUser(r)
	if u == nil {
		h.render(w, "login", h.loginDataFor(r, "Die Anmeldung ist abgelaufen. Bitte melde dich erneut an."))
		return
	}
	name := strings.TrimSpace(u.FirstName + " " + u.LastName)
	res, err := h.totpCheck(r.Context(), u.ID, r.FormValue("code"), enrol)
	if err != nil {
		componentLog("auth").Error().Err(err).Msg("zwei-faktor: prüfen")
		h.render(w, "login", h.loginDataFor(r, "Anmeldung gerade nicht möglich. Bitte später erneut versuchen."))
		return
	}
	if !res.OK {
		authLog(r, false, "zwei-faktor", u.Username, u.ID, name, "code falsch oder gebremst")
		d, err := h.twoFAData(r, u, enrol, h.totpWaitText(r, res))
		if err != nil {
			d = h.loginDataFor(r, "Anmeldung fehlgeschlagen")
		}
		h.render(w, "login", d)
		return
	}
	tfaFull(r.Context(), u.ID)
	if h.mirrorLoginRefused(w, r, u, "zwei-faktor", u.Username) {
		return
	}
	o := h.requestOrigin(r)
	token, err := h.issueBrowserSession(r, u, "pwd", o, true)
	if err != nil {
		h.render(w, "login", h.loginDataFor(r, "Anmeldung fehlgeschlagen"))
		return
	}
	http.SetCookie(w, &http.Cookie{Name: twoFACookie, Value: "", Path: "/login", MaxAge: -1})
	setSessionCookie(w, r, &http.Cookie{Value: token, Path: "/", MaxAge: 86400, SameSite: http.SameSiteLaxMode})
	http.SetCookie(w, &http.Cookie{Name: "pdh_user_id", Value: u.ID, Path: "/", MaxAge: 86400, SameSite: http.SameSiteLaxMode})
	markWelcome(w)
	reason := ""
	if res.Backup {
		reason = "mit Ersatzcode"
	}
	authLog(r, true, "zwei-faktor", u.Username, u.ID, name, reason)
	h.forgetDevice(w, r) // Konten mit zweitem Faktor werden nie gemerkt
	h.scanJumpMark(w, r, u.ID, next)
	target := h.afterLogin(r.Context(), u.ID, next)
	if enrol { // Ersatzcodes einmal zeigen
		d := h.loginDataFor(r, "")
		d.Mode, d.Codes, d.Next = "2fa-codes", res.Codes, target
		w.Header().Set("Cache-Control", "no-store")
		h.render(w, "login", d)
		return
	}
	http.Redirect(w, r, target, http.StatusFound)
}

const twoFAHintCookie = "pdh_2fa_hint"

// markTwoFactorHint: nach einer Anmeldung ohne zweiten Faktor ein paar Minuten daran erinnern.
func markTwoFactorHint(w http.ResponseWriter, uid string) {
	http.SetCookie(w, &http.Cookie{Name: twoFAHintCookie, Value: uid, Path: "/", MaxAge: 120, HttpOnly: true, SameSite: http.SameSiteLaxMode})
}

func twoFactorHintFor(r *http.Request, uid string) bool {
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
