package web

// Terminal zum Host: Bestätigung per SSO-Neuanmeldung für Personen, deren Kennwort bei „Nur SSO“ nicht zählt (W1).
// Der Anbieter wird mit prompt=login und max_age=0 aufgerufen; zurück zählt nur die schon vorhandene Bindung dieser
// Person (nie eine neue) und ein auth_time von höchstens hostTermSSOMaxAge. Das Ergebnis gilt für genau ein Ticket,
// höchstens hostTermSSOFor lang, und nur für die Sitzung, die die Neuanmeldung begonnen hat.

import (
	"context"
	"net/http"
	"time"
)

// ssoModeHostTerm: Art des SSO-Ablaufs (ssoState.Mode) für die Neuanmeldung vor dem Terminal.
const ssoModeHostTerm = "hostterm"

// hostTermSSOOpt: ein Anbieter, mit dem die Person verbunden ist.
type hostTermSSOOpt struct{ ID, Label string }

// hostTermSSOOptions: angebotene Anbieter, mit denen die Person schon verbunden ist.
func (h *Handler) hostTermSSOOptions(ctx context.Context, uid string) []hostTermSSOOpt {
	if h.db == nil || uid == "" {
		return nil
	}
	var out []hostTermSSOOpt
	for _, o := range h.ssoOffered(ctx) {
		var n int
		if h.db.QueryRow(ctx, `SELECT count(*) FROM sso_identities WHERE user_id = $1::uuid AND provider_id = $2::uuid`, uid, o.ID).Scan(&n) == nil && n > 0 {
			out = append(out, hostTermSSOOpt{ID: o.ID, Label: o.Label})
		}
	}
	return out
}

// HostTerminalSSO: GET /services/terminal/sso?p=<Anbieter> – Neuanmeldung beim Anbieter beginnen.
func (h *Handler) HostTerminalSSO(w http.ResponseWriter, r *http.Request) {
	if code, why := h.hostTermDenied(r); why != "" {
		http.Error(w, why, code)
		return
	}
	if foreignSite(r) { // nur von der eigenen Seite aus
		http.Error(w, tr(h.requestLang(r), "Anfrage von einer fremden Seite abgelehnt."), http.StatusForbidden)
		return
	}
	u := getUser(r)
	p := r.URL.Query().Get("p")
	for _, o := range h.hostTermSSOOptions(r.Context(), u.ID) {
		if o.ID == p {
			h.ssoBegin(w, r, p, ssoModeHostTerm, u.ID, "")
			return
		}
	}
	http.Redirect(w, r, ssoBackURL(ssoModeHostTerm, "nichteinger"), http.StatusFound)
}

// hostTermSSOFresh: auth_time vorhanden, nicht in der Zukunft (Uhrtoleranz) und höchstens hostTermSSOMaxAge alt.
func hostTermSSOFresh(authTime int64, now time.Time) bool {
	if authTime <= 0 {
		return false
	}
	at := time.Unix(authTime, 0)
	return now.Sub(at) <= hostTermSSOMaxAge && at.Sub(now) <= ssoExpSkew
}

// hostTermSSODone: Rückkehr vom Anbieter (aus SSOCallback; Sitzung, state, nonce und ID-Token sind dort geprüft).
func (h *Handler) hostTermSSODone(w http.ResponseWriter, r *http.Request, p ssoProvider, c *ssoClaims, st ssoState,
	fail func(code, reason string, count bool, p *ssoProvider, c *ssoClaims)) {
	issuer, subject := ssoBindingKey(p, c)
	var uid string
	if err := h.db.QueryRow(r.Context(), `SELECT user_id::text FROM sso_identities WHERE provider_id = $1::uuid AND issuer = $2 AND subject = $3`,
		p.ID, issuer, subject).Scan(&uid); err != nil || uid == "" || uid != st.UID {
		fail("bindung", "terminal: andere oder keine verbundene identität", true, &p, c)
		return
	}
	now := time.Now()
	if !hostTermSSOFresh(c.AuthTime, now) {
		fail("fehler", "terminal: auth_time fehlt oder zu alt (keine echte neuanmeldung)", false, &p, c)
		return
	}
	ck, err := r.Cookie("pdh_token")
	if err != nil || ck.Value == "" {
		fail("abgelaufen", "terminal: sitzung fehlt", false, &p, c)
		return
	}
	hostTermState.mu.Lock()
	hostTermPrune(now)
	if len(hostTermState.confirmed) > 1000 {
		hostTermState.confirmed = map[string]time.Time{}
	}
	hostTermState.confirmed[hostTermFP(ck.Value)] = now.Add(hostTermSSOFor)
	hostTermState.mu.Unlock()
	authLog(r, true, "hostterm-sso", ssoLoginLabel(p, c), uid, "", "neuanmeldung für das terminal zum host")
	http.Redirect(w, r, "/services/terminal?sso=ok", http.StatusFound)
}
