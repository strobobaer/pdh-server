package web

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
)

// Sicherheitspaket 5b: Kennwortänderung, Rollenwechsel und Sperren beenden bestehende Sitzungen.
//
// Die Grundlage ist users.tokens_valid_after (Migration 404): ein Auslöser setzt den Wert, sobald sich
// Kennwort, Rolle oder Sperre eines Kontos ändern – auf jedem Weg, auch per SQL. Tokens (Cookie und Bearer),
// die davor ausgestellt wurden, gelten nicht mehr: in der Oberfläche sofort (sessionUser), an der
// Schnittstelle nach höchstens apiAccountRecheck (api_guard.go). Ausgenommen sind
//   - Gerätesitzungen eines Anlagenterminals (Claim device): sie hängen an der Sperre des Geräts
//     (terminal_devices.go), nicht am Kennwort,
//   - App-Geräte und KI-Zugangsschlüssel: eigene Schlüssel mit eigener Verwaltung (App-Geräte, KI-Zugang);
//     sie bleiben bei einer Kennwortänderung gültig und enden mit „Gerät sperren“ bzw. „Schlüssel zurückziehen“.
//     Eine Anmeldung mit Ersatzcode meldet zusätzlich alle App-Geräte der Person ab (totpCheckAt).
//     Wird das Konto gesperrt, sperrt auch jede Prüfung (Konto nicht aktiv).

// endSessionsSQL beendet alle Anmeldungen eines Kontos ($1), auch die dieser Sekunde: Die Grenze steht auf dem Beginn der
// nächsten Sekunde. Eine gleich danach neu ausgestellte Anmeldung gilt (User.TokenIAT; das Konto dafür neu laden). Steht
// die Grenze schon dort, rückt sie eine Sekunde weiter und nie zurück – sonst lebten ältere Anmeldungen wieder auf.
// Höchstens users.TokenLead voraus: Eine Grenze weit in der Zukunft (Uhr falsch) holt das nächste Beenden zurück;
// bis dahin gelten neue Anmeldungen dieses Kontos nicht.
const endSessionsSQL = `UPDATE users SET tokens_valid_after = LEAST(GREATEST(tokens_valid_after, date_trunc('second', now())),
	date_trunc('second', now()) + interval '9 seconds') + interval '1 second' WHERE id = $1::uuid`

// keepOwnSession stellt der Person nach der Änderung des eigenen Kennworts eine frische Sitzung aus, damit sie
// auf diesem Gerät angemeldet bleibt; alle anderen Sitzungen (auch dieses Kontos auf anderen Geräten) enden.
// Gerätesitzungen, PDH-Sitzungen am Terminal und Kurzsitzungen bleiben unberührt.
//
// Das neue Token behält den Zeitpunkt der ursprünglichen Anmeldung (Claim auth_at): freshLogin (sso_reauth.go)
// rechnet damit, nicht mit der Ausstellungszeit – sonst machte „Alle Anmeldungen beenden“ aus einer alten
// Sitzung eine frische und hebelte die Bestätigung bei SSO-Änderungen aus (auch nach einer Kennwortänderung gilt
// die Sitzung nicht als frisch angemeldet).
func (h *Handler) keepOwnSession(w http.ResponseWriter, r *http.Request, u *users.User) {
	c, err := r.Cookie(sessionCookieName)
	if err != nil || c.Value == "" || u == nil {
		return
	}
	s := h.parseSessionToken(c.Value)
	if s.problem != "" || s.sub != u.ID || s.device != "" || s.tsess != "" || s.override || s.boardVisit {
		return
	}
	h.reissueSession(w, r, u, s)
}

// reissueSession: die eigene Anmeldung s neu ausstellen (Ablauf und Zeitpunkt der Anmeldung bleiben).
func (h *Handler) reissueSession(w http.ResponseWriter, r *http.Request, u *users.User, s sessionTok) {
	ttl := 24 * time.Hour
	if s.exp > 0 {
		if d := time.Until(time.Unix(s.exp, 0)); d > time.Minute {
			ttl = d
		}
	}
	amr := s.amr
	if amr == "" {
		amr = "pwd"
	}
	extra := map[string]interface{}{}
	if s.mfa {
		extra[claimMFA] = true
	}
	if s.pwa {
		if _, c := h.browserClaims(r, u, h.requestOrigin(r), s.mfa, false); c["pwa"] != nil {
			extra["pwa"], extra["sid"] = c["pwa"], c["sid"]
		}
	}
	if s.sso != "" {
		extra["sso"] = s.sso
	}
	at := s.authAt
	if at <= 0 {
		at = s.iat
	}
	if at > 0 {
		extra["auth_at"] = at
	}
	token, err := h.issueSessionWith(u, ttl, amr, h.requestOrigin(r), extra)
	if err != nil {
		return // die Sitzung endet dann mit dem nächsten Aufruf; die Person meldet sich neu an
	}
	// das alte Token zusätzlich zurückziehen (gilt ohnehin nicht mehr) – kein Fehler, wenn das scheitert
	h.revokeRequestSession(r)
	maxAge := int(ttl.Seconds())
	setSessionCookie(w, r, &http.Cookie{Value: token, Path: "/", MaxAge: maxAge, SameSite: http.SameSiteLaxMode})
}

// UserEndSessionsWeb: POST /users/{id}/end-sessions – alle Anmeldungen dieses Kontos beenden (Tokens in
// Cookies und an der Schnittstelle, gemerkte Geräte). Die eigene Person darf es immer („überall abmelden“,
// diese Sitzung bleibt); fremde Konten nur mit Recht und Rang (mayManageAccount; Systembenutzer zusätzlich
// users.system). Für Systembenutzer ist das die Schlüsselerneuerung: ihre Anmeldungen laufen sonst lange.
func (h *Handler) UserEndSessionsWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	self := getUser(r)
	if !bareUUIDRe.MatchString(id) || h.db == nil {
		http.Error(w, "Benutzer nicht gefunden", http.StatusNotFound)
		return
	}
	target, err := h.loadAccount(r.Context(), id)
	if err != nil || target == nil {
		http.Error(w, "Benutzer nicht gefunden", http.StatusNotFound)
		return
	}
	if target.ID != self.ID && !h.mayManageAccount(r, target.ID, string(target.Role)) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	if target.ID == self.ID {
		// Das eigene Konto: wie bei den SSO-Änderungen frische Sitzung oder Kennwort (sso_reauth.go) – eine gestohlene
		// ältere Sitzung soll dem Konto nicht die übrigen Anmeldungen nehmen und sich selbst frisch machen.
		if !h.ssoReauth(r, self) { // frische Sitzung (auth_at) oder richtiges Kennwort im Feld reauth_password
			http.Error(w, tr(h.requestLang(r), "Bitte gib zur Bestätigung dein Kennwort ein."), http.StatusForbidden)
			return
		}
	}
	adminHomeRevoke(target.ID, "") // Freigaben der Abteilungsgrenze enden mit den Anmeldungen
	if _, err := h.db.Exec(r.Context(), endSessionsSQL, target.ID); err != nil {
		componentLog("auth").Error().Err(err).Str("user", target.ID).Msg("sitzungen beenden")
		http.Error(w, "Die Anmeldungen konnten gerade nicht beendet werden. Bitte noch einmal versuchen.", http.StatusInternalServerError)
		return
	}
	// gemerkte Geräte vergessen – beim eigenen Konto bleibt dieses Gerät gemerkt, sonst stünde sein Cookie ins Leere
	keep := ""
	if target.ID == self.ID {
		if v := rememberValue(r); v != "" {
			keep = rememberHash(v)
		}
	}
	_, _ = h.db.Exec(r.Context(), `DELETE FROM login_devices WHERE user_id = $1::uuid AND ($2 = '' OR token_hash <> $2)`, target.ID, keep)
	h.apiAcc.forget(target.ID)
	authLog(r, true, "sitzungen-beenden", target.Username, target.ID, strings.TrimSpace(target.FirstName+" "+target.LastName), "")
	h.addHistory(r.Context(), "user", target.ID, "update", "sessions", "", "beendet", "Alle Anmeldungen beendet", self.ID)
	if target.ID == self.ID {
		if fresh, err := h.loadAccount(context.WithoutCancel(r.Context()), target.ID); err == nil { // mit der neuen Grenze
			h.keepOwnSession(w, r, fresh)
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(`<span style="color:var(--green);font-size:12px"><i class="ti ti-check"></i> ` +
		esc(tr(h.requestLang(r), "Alle Anmeldungen beendet – die Person muss sich neu anmelden.")) + `</span>`))
}
