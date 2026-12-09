package web

// Anmeldeseite: Knöpfe für die angebotenen Anbieter, Meldungen nach der Rückkehr, Darstellung bei „Nur SSO“.

import (
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ssoButton: ein Anmelde-Knopf auf der Anmeldeseite.
type ssoButton struct {
	ID, Label, Kind string
}

// ssoWho: Name oder Adresse aus der abgelehnten Anmeldung (für die Meldung „kein Konto“), kurz im Cookie.
type ssoWho struct {
	Who string
	At  int64
}

const ssoWhoCookie = "pdh_sso_who"

// ssoLoginExtras ergänzt die Anmeldeseite (nur im Modus „Anmelden“).
func (h *Handler) ssoLoginExtras(r *http.Request, d LoginData) LoginData {
	if h.db == nil {
		return d
	}
	ctx := r.Context()
	for _, p := range h.ssoOffered(ctx) {
		d.SSO = append(d.SSO, ssoButton{ID: p.ID, Label: p.Label, Kind: p.Kind})
	}
	d.SSOOnly = len(d.SSO) > 0 && h.ssoOnly(ctx)
	d.SSOOutage = len(d.SSO) > 0 && h.ssoOnlyFlag(ctx) && h.ssoOutageOpen(ctx)
	return d
}

// ssoLoginMessage: Meldung nach der Rückkehr vom Anbieter (?sso=<code>).
func (h *Handler) ssoLoginMessage(w http.ResponseWriter, r *http.Request, d LoginData) LoginData {
	if code := r.URL.Query().Get("sso"); code != "" && d.Error == "" {
		if msg, ok := ssoMessages[code]; ok && w != nil {
			d.Error = tr(d.Lang, msg)
			if code == "nokonto" {
				if c, err := r.Cookie(ssoWhoCookie); err == nil {
					var who ssoWho
					if h.ssoOpen("sso-who", c.Value, &who) == nil && time.Since(time.Unix(who.At, 0)) < 5*time.Minute && who.Who != "" {
						d.Error = tr(d.Lang, "Für das Konto %s gibt es im PDH kein aktives Konto. Bitte wende dich an deinen PDH-Administrator.", who.Who)
					}
					ssoSetCookie(w, ssoWhoCookie, "", false, -1)
				}
			}
		}
	}
	return d
}

// ssoRememberWho merkt sich, für wen die Anmeldung abgewiesen wurde (nur Anzeige, 5 Minuten).
func (h *Handler) ssoRememberWho(w http.ResponseWriter, r *http.Request, c *ssoClaims) {
	if c == nil {
		return
	}
	who := strings.TrimSpace(firstNonEmpty(c.Email, c.Pref, c.Name))
	if who == "" {
		return
	}
	var b strings.Builder
	for _, ch := range who {
		if ch >= 0x20 && ch != '<' && ch != '>' && ch != '"' && b.Len() < 120 {
			b.WriteRune(ch)
		}
	}
	if s, err := h.ssoSeal("sso-who", ssoWho{Who: b.String(), At: time.Now().Unix()}); err == nil {
		ssoSetCookie(w, ssoWhoCookie, s, h.ssoRequestSecure(r), 300)
	}
}

func ssoStartHref(id, next string) string {
	q := "p=" + url.QueryEscape(id)
	if next != "" && next != "/" {
		q += "&next=" + url.QueryEscape(next)
	}
	return "/login/sso/start?" + q
}
