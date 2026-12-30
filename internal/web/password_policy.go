package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/golang-jwt/jwt/v5"

	"pdh/internal/core/users"
)

// Passwortwechsel-Zwang und Richtlinie (users/password_policy.go).
//
// Wer sich mit Passwort anmeldet und wechseln muss (Erstanmeldung, Passwort
// vom Administrator gesetzt, Wechsel verlangt oder Passwort abgelaufen),
// bekommt noch KEINE Sitzung: PDH setzt nur ein zweckgebundenes Token
// (scope "pwchange", 15 Minuten) und zeigt /login/change. Erst mit dem neuen
// Passwort entsteht die normale Anmeldung. Anmeldung per Karte, Microsoft
// oder Nextcloud braucht kein Passwort und bleibt unberuehrt; Systemnutzer
// (Terminals) sind ausgenommen.
//
// „Später“: Ein abgelaufenes Passwort und ein verlangter Wechsel lassen sich einige
// Male verschieben (Richtlinie, LaterMax) – nur auf dieser Seite. Ein vom Administrator
// vergebenes Passwort nie. Der Wechsel bleibt faellig: Schnittstelle, Override,
// gemerktes Geraet, Bildschirmschoner, Wartung, KI-Zugang und „PDH öffnen“ nach einer Anmeldung mit
// Passwort am Terminal (terminal_pdh.go) verlangen ihn weiter; stempeln und buchen geht dort trotzdem.

const (
	pwChangeCookie = "pdh_pwchange"
	pwChangeScope  = "pwchange"
	pwChangeTTL    = 15 * time.Minute
	pwLaterClaim   = "later" // laufende Nummer bei der Anmeldung (password_later_seq): jedes Token verschiebt hoechstens einmal
)

// passwordChangeDue: muss dieser Benutzer bei der Passwort-Anmeldung wechseln?
func (h *Handler) passwordChangeDue(r *http.Request, u *users.User) (bool, string) {
	if u == nil || u.IsSystemUser || h.db == nil {
		return false, ""
	}
	st := h.users.PasswordState(r.Context(), u.ID)
	switch {
	case st.MustChange:
		return true, "Bitte vergib jetzt ein eigenes Passwort – das bisherige wurde vom Administrator vergeben oder der Wechsel wurde verlangt."
	case st.Expired:
		return true, "Dein Passwort ist abgelaufen. Bitte vergib ein neues."
	}
	return false, ""
}

// startPasswordChange: statt der Sitzung nur das Wechsel-Token setzen.
func (h *Handler) startPasswordChange(w http.ResponseWriter, r *http.Request, u *users.User, next string) {
	target, err := h.passwordChangeTarget(r.Context(), w, u, next, false)
	if err != nil {
		h.render(w, "login", h.loginDataFor(r, "Anmeldung fehlgeschlagen"))
		return
	}
	http.Redirect(w, r, target, http.StatusFound)
}

// passwordChangeTarget setzt das Wechsel-Token und liefert die Adresse der Wechsel-Seite. mfa: der zweite Schritt ist
// schon geschafft (LoginTwoFactorPost) – nach dem Wechsel wird nicht noch einmal gefragt.
func (h *Handler) passwordChangeTarget(ctx context.Context, w http.ResponseWriter, u *users.User, next string, mfa bool) (string, error) {
	extra := map[string]interface{}{"scope": pwChangeScope, pwLaterClaim: h.users.PasswordState(ctx, u.ID).LaterSeq}
	if mfa {
		extra[claimMFA] = true
	}
	tok, err := h.users.IssueToken(u, pwChangeTTL, extra)
	if err != nil {
		return "", err
	}
	http.SetCookie(w, &http.Cookie{Name: pwChangeCookie, Value: tok, Path: "/login", MaxAge: int(pwChangeTTL.Seconds()),
		HttpOnly: true, SameSite: http.SameSiteLaxMode})
	target := "/login/change"
	if next != "" && next != "/" {
		target += "?next=" + url.QueryEscape(next)
	}
	return target, nil
}

// pwChangeUser: Benutzer aus dem Wechsel-Token (nil = abgelaufen/ungueltig).
func (h *Handler) pwChangeUser(r *http.Request) *users.User {
	u, _, _ := h.pwChangeState(r)
	return u
}

// pwChangeState: wie pwChangeUser; mfa = der zweite Schritt der Anmeldung ist
// geschafft, later = laufende Nummer für „Später“ bei der Anmeldung (-1 = unbekannt).
// Wurde das Konto seither zurückgesetzt, gilt das Token nicht mehr.
func (h *Handler) pwChangeState(r *http.Request) (u *users.User, mfa bool, later int) {
	c, err := r.Cookie(pwChangeCookie)
	if err != nil || c.Value == "" {
		return nil, false, -1
	}
	tok, err := jwt.Parse(c.Value, func(t *jwt.Token) (interface{}, error) {
		if t.Method != jwt.SigningMethodHS256 {
			return nil, jwt.ErrSignatureInvalid
		}
		return []byte(h.jwtSecret), nil
	})
	if err != nil || !tok.Valid {
		return nil, false, -1
	}
	claims, _ := tok.Claims.(jwt.MapClaims)
	if scope, _ := claims["scope"].(string); scope != pwChangeScope {
		return nil, false, -1
	}
	sub, _ := claims["sub"].(string)
	u, err = h.loadAccount(r.Context(), sub)
	if err != nil || !u.Active {
		return nil, false, -1
	}
	if ok, _ := externalAllows(u, false); !ok {
		return nil, false, -1 // Zeitarbeitskraft: inzwischen abgelaufen oder nur noch Karte
	}
	iat, _ := claims["iat"].(float64)
	if u.TokenStale(int64(iat)) {
		return nil, false, -1 // seither Kennwort oder zweiter Faktor zurückgesetzt: neu anmelden
	}
	mfa, _ = claims[claimMFA].(bool)
	later = -1
	if n, ok := claims[pwLaterClaim].(float64); ok {
		later = int(n)
	}
	return u, mfa, later
}

func (h *Handler) passwordRules(r *http.Request, lang string) []string {
	if h.db == nil {
		return nil
	}
	var out []string
	for _, rule := range h.users.Policy(r.Context()).Rules() {
		out = append(out, tr(lang, rule))
	}
	return out
}

// LoginChangePage: GET /login/change – Pflichtwechsel.
func (h *Handler) LoginChangePage(w http.ResponseWriter, r *http.Request) {
	u := h.pwChangeUser(r)
	if u == nil || h.ssoPasswordDenied(r.Context(), u, "passwort") { // „Nur SSO“: auch ein schon ausgestelltes Wechsel-Token gilt nicht mehr
		u = nil
		h.render(w, "login", h.loginDataFor(r, "Die Anmeldung ist abgelaufen. Bitte melde dich erneut an."))
		return
	}
	h.render(w, "login", h.pwChangeData(r, u, r.URL.Query().Get("next")))
}

// pwChangeData: die Wechselseite mit Grund, Regeln und – solange erlaubt – „Später“.
func (h *Handler) pwChangeData(r *http.Request, u *users.User, next string) LoginData {
	d := h.loginDataFor(r, "")
	d.Mode = "change"
	d.Next = loginNext(next)
	_, d.Notice = h.passwordChangeDue(r, u)
	d.Notice = tr(d.Lang, d.Notice)
	d.Rules = h.passwordRules(r, d.Lang)
	if n := h.users.PasswordState(r.Context(), u.ID).LaterLeft; n > 0 {
		d.Later = fmt.Sprintf(tr(d.Lang, "Später (noch %d-mal)"), n)
	}
	return d
}

// LoginChangePost: POST /login/change – neues Passwort, danach normale Anmeldung.
func (h *Handler) LoginChangePost(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	u, mfa, seen := h.pwChangeState(r)
	later := r.FormValue("later") == "1"
	if u != nil && h.ssoPasswordDenied(r.Context(), u, "passwort") { // „Nur SSO“: kein Token aus einem alten Wechsel
		u = nil
	}
	if u == nil {
		if later && h.pwLaterDone(w, r, "") {
			return
		}
		h.render(w, "login", h.loginDataFor(r, "Die Anmeldung ist abgelaufen. Bitte melde dich erneut an."))
		return
	}
	// Kein neues Kennwort ohne den zweiten Schritt (z. B. inzwischen eingerichtet oder zurückgesetzt)
	if !mfa {
		needCode, needEnrol, err := h.secondStep(r, u)
		if err != nil {
			h.render(w, "login", h.loginDataFor(r, "Anmeldung fehlgeschlagen"))
			return
		}
		if needCode || needEnrol {
			http.SetCookie(w, &http.Cookie{Name: pwChangeCookie, Value: "", Path: "/login", MaxAge: -1})
			h.startSecondStep(w, r, u, loginNext(r.FormValue("next")), needEnrol, "")
			return
		}
	}
	if later {
		h.pwLater(w, r, u, mfa, seen)
		return
	}
	d := h.pwChangeData(r, u, r.FormValue("next"))
	d.Notice = ""
	pw := r.FormValue("password")
	if pw != r.FormValue("password2") {
		d.Error = tr(d.Lang, "Die beiden Passwörter stimmen nicht überein.")
		h.render(w, "login", d)
		return
	}
	if users.CheckPassword(u, pw) {
		d.Error = tr(d.Lang, "Das neue Passwort muss sich vom bisherigen unterscheiden.")
		h.render(w, "login", d)
		return
	}
	if err := h.users.SetPassword(r.Context(), u.ID, pw); err != nil {
		d.Error = tr(d.Lang, err.Error())
		h.render(w, "login", d)
		return
	}
	if fresh, err := h.loadAccount(r.Context(), u.ID); err == nil && fresh != nil {
		u = fresh // nach dem Wechsel: die Sitzung muss zum neuen Stand des Kontos passen
	}
	h.finishPwChange(w, r, u, mfa, "passwort-pflichtwechsel", nil)
}

// pwLater: „Später“ auf der Wechselseite – dieselben Prüfungen wie der Wechsel sind schon durch (Token, „Nur SSO“,
// Zeitarbeit, zweiter Schritt). Gezählt wird genau einmal je Anmeldung (users.UseLater), erst danach gibt es die Sitzung.
func (h *Handler) pwLater(w http.ResponseWriter, r *http.Request, u *users.User, mfa bool, seen int) {
	h.finishPwChange(w, r, u, mfa, "passwort-verschoben", func() bool {
		ok, err := h.users.UseLater(r.Context(), u.ID, seen)
		if err != nil {
			componentLog("auth").Error().Err(err).Msg("passwortwechsel verschieben")
			h.render(w, "login", h.loginDataFor(r, "Anmeldung gerade nicht möglich. Bitte später erneut versuchen."))
			return false
		}
		if ok || h.pwLaterDone(w, r, u.ID) {
			return ok
		}
		d := h.pwChangeData(r, u, r.FormValue("next"))
		if st := h.users.PasswordState(r.Context(), u.ID); st.Required() && st.LaterLeft == 0 {
			d.Error = tr(d.Lang, "Verschieben geht nicht mehr. Bitte vergib jetzt ein neues Passwort.")
		} else { // dieses Token ist verbraucht oder überholt
			http.SetCookie(w, &http.Cookie{Name: pwChangeCookie, Value: "", Path: "/login", MaxAge: -1})
			d = h.loginDataFor(r, "Die Anmeldung ist abgelaufen. Bitte melde dich erneut an.")
		}
		h.render(w, "login", d)
		return false
	})
}

// pwLaterDone: „Später“ noch einmal abgeschickt (Doppelklick, zweiter Tab), die Person ist aber schon angemeldet:
// weiter zum Ziel, ohne zu zählen und ohne neue Sitzung. uid: nur in der Sitzung dieser Person ("" = Wechsel-Token schon
// weg, die bestehende Sitzung bleibt einfach). true = Antwort ist geschrieben.
func (h *Handler) pwLaterDone(w http.ResponseWriter, r *http.Request, uid string) bool {
	if s := h.sessionUser(r); s == nil || s.IsSystemUser || (uid != "" && s.ID != uid) {
		return false
	}
	http.Redirect(w, r, loginNext(r.FormValue("next")), http.StatusFound)
	return true
}

// finishPwChange: Sitzung nach der Wechselseite. claim läuft, wenn das Token bereitliegt, unmittelbar bevor es vergeben
// wird; false = keine Sitzung, die Antwort ist geschrieben.
func (h *Handler) finishPwChange(w http.ResponseWriter, r *http.Request, u *users.User, mfa bool, method string, claim func() bool) {
	next := loginNext(r.FormValue("next"))
	if mfa {
		tfaFull(r.Context(), u.ID)
	} else {
		tfaLimit(r.Context(), u.ID)
	}
	token, err := h.issueBrowserSession(r, u, "pwd", h.requestOrigin(r), mfa)
	if err != nil {
		h.render(w, "login", h.loginDataFor(r, "Anmeldung fehlgeschlagen"))
		return
	}
	if claim != nil && !claim() {
		return
	}
	http.SetCookie(w, &http.Cookie{Name: pwChangeCookie, Value: "", Path: "/login", MaxAge: -1})
	setSessionCookie(w, r, &http.Cookie{Value: token, Path: "/", MaxAge: 86400, SameSite: http.SameSiteLaxMode})
	http.SetCookie(w, &http.Cookie{Name: "pdh_user_id", Value: u.ID, Path: "/", MaxAge: 86400, SameSite: http.SameSiteLaxMode})
	markWelcome(w) // Willkommensklang (sounds.go)
	if claim != nil && !mfa {
		markTwoFactorHint(w, u.ID) // wie bei der normalen Anmeldung
	}
	h.scanJumpMark(w, r, u.ID, next) // Sprung vom QR-Code (scan_jump.go)
	authLog(r, true, method, "", u.ID, strings.TrimSpace(u.FirstName+" "+u.LastName), "")
	http.Redirect(w, r, h.afterLogin(r.Context(), u.ID, next), http.StatusFound)
}

// UserRequirePasswordChangeWeb: POST /users/{id}/password-change – Wechsel bei der
// naechsten Anmeldung verlangen (oder mit on=0 erlassen). Nur Benutzerverwaltung.
func (h *Handler) UserRequirePasswordChangeWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	target, err := h.loadAccount(r.Context(), id)
	if err != nil {
		http.Error(w, "Benutzer nicht gefunden", http.StatusNotFound)
		return
	}
	if !h.rbac.HasPermissionForUser(getUser(r).ID, string(getUser(r).Role), "system.manage_users") ||
		(target.ID != getUser(r).ID && (!h.outranksRole(r, string(target.Role)) || !h.mayTouchSystemUser(r, target))) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	on := r.FormValue("on") != "0"
	if err := h.users.SetMustChange(r.Context(), id, on); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	msg := "Passwortwechsel bei der nächsten Anmeldung erlassen"
	if on {
		msg = "Passwortwechsel bei der nächsten Anmeldung verlangt"
	}
	h.addHistory(r.Context(), "user", id, "update", "must_change_password", "", strconv.FormatBool(on), msg, getUser(r).ID)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(`<span style="color:var(--green);font-size:12px"><i class="ti ti-check"></i> ` + esc(msg) + `</span>`))
}

// PasswordPolicySaveWeb: POST /admin/server-config/password-policy
func (h *Handler) PasswordPolicySaveWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canServerConfig(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	r.ParseForm()
	num := func(k string) int { n, _ := strconv.Atoi(strings.TrimSpace(r.FormValue(k))); return n }
	on := func(k string) bool { return r.FormValue(k) == "on" }
	p := users.PasswordPolicy{
		MinLength: num("min_length"), MaxAgeDays: num("max_age_days"), History: num("history"),
		RequireUpper: on("require_upper"), RequireLower: on("require_lower"), RequireDigit: on("require_digit"), RequireSpecial: on("require_special"),
		ChangeOnFirstLogin: on("change_on_first_login"), ChangeAfterAdminReset: on("change_after_admin_reset"),
		LaterMax: h.users.Policy(r.Context()).LaterMax,
	}
	// fehlt das Feld (Seite von vor dem Update), ist es leer oder keine Zahl, bleibt die Anzahl: 0 hieße „sofort wechseln“
	if n, err := strconv.Atoi(strings.TrimSpace(r.FormValue("later_max"))); err == nil {
		p.LaterMax = n
	}
	err := h.users.SavePolicy(r.Context(), p)
	if err == nil {
		componentLog("auth").Info().Str("user", getUser(r).ID).Interface("richtlinie", p.Normalize()).Msg("passwort-richtlinie geaendert")
		if r.FormValue("expire_all") == "on" {
			// alle Konten mit Passwort (ausser Systemnutzern) muessen beim naechsten Mal wechseln
			err = h.users.RequireChangeAll(r.Context())
		}
	}
	serverConfigRedirect(w, r, "passwords", "Passwort-Richtlinie gespeichert", err)
}

// passwordHint: Regeln fuer Passwortfelder; admin = vom Administrator gesetzt
// (Benutzerstamm), first = beim Anlegen.
func (h *Handler) passwordHint(r *http.Request, admin, first bool) string {
	if h.db == nil {
		return ""
	}
	p := h.users.Policy(r.Context())
	s := "Richtlinie: " + strings.Join(p.Rules(), ", ") + "."
	if admin && ((first && p.ChangeOnFirstLogin) || (!first && p.ChangeAfterAdminReset)) {
		s += " Die Person muss es bei der nächsten Anmeldung ändern."
	}
	return s
}
