package web

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
)

// Adresse der Web-App (PDH_APP_URL, z. B. https://app.firma.de): dasselbe PDH unter einem zweiten Namen. „/“ öffnet
// dort den Startbildschirm (cockpit_start.go); alles andere, auch Anmeldung und Rechte, bleibt gleich.

const appURLKey = "PDH_APP_URL"

// normalizeAppURL: „app.firma.de“ und „https://app.firma.de/“ werden zu „https://app.firma.de“.
func normalizeAppURL(v string) string {
	v = strings.TrimSpace(v)
	if v != "" && !strings.Contains(v, "://") {
		v = "https://" + v
	}
	if b := ssoCleanBase(v); b != "" {
		return strings.TrimSuffix(b, ":443")
	}
	return v
}

// appAddressErr: Die Adresse braucht https (Kamera, Push, Passkeys) und einen anderen Namen als die öffentliche.
func (h *Handler) appAddressErr(lang string, updates map[string]string) error {
	app, changed := updates[appURLKey]
	if !changed {
		app = h.mailConfig().AppURL
	}
	pub, pubChanged := updates["PDH_PUBLIC_URL"]
	if !pubChanged {
		pub = h.mailConfig().PublicURL
	}
	if app == "" || !changed && !pubChanged {
		return nil
	}
	if changed && !strings.HasPrefix(app, "https://") {
		return errors.New(tr(lang, "Adresse der Web-App: bitte mit https:// eingeben. Kamera und Push gehen sonst nicht."))
	}
	a, errA := url.Parse(app)
	p, errP := url.Parse(strings.TrimSpace(pub))
	if errA == nil && errP == nil && p.Hostname() != "" && strings.EqualFold(a.Hostname(), p.Hostname()) {
		return errors.New(tr(lang, "Adresse der Web-App: bitte einen anderen Namen als bei der öffentlichen Adresse eingeben, z. B. app.firma.de."))
	}
	return nil
}

// appAddressHost: der Name der Web-App, "" = keiner eingetragen.
func (h *Handler) appAddressHost() string {
	u, err := url.Parse(ssoCleanBase(h.mailConfig().AppURL))
	if err != nil {
		return ""
	}
	return u.Hostname()
}

// onAppAddress: kommt die Anfrage über die Adresse der Web-App?
func (h *Handler) onAppAddress(r *http.Request) bool {
	app := ssoCleanBase(h.mailConfig().AppURL)
	if app == "" {
		return false
	}
	base, local := h.ssoBaseFor(r)
	return local && base == app
}

// appPasskeyRP: Liegt die Web-App unter dem Namen der öffentlichen Adresse (app.firma.de unter firma.de), gelten dort
// dieselben Passkeys. Der Browser erlaubt das nur für übergeordnete Namen; geprüft wird weiter die Adresse der Anfrage.
func (h *Handler) appPasskeyRP(rp passkeyRP) passkeyRP {
	app, ok := passkeyRPFrom(h.mailConfig().AppURL)
	if !ok || app != rp {
		return rp
	}
	if pub, ok := passkeyRPFrom(h.mailConfig().PublicURL); ok && strings.HasSuffix(rp.ID, "."+pub.ID) {
		rp.ID = pub.ID
	}
	return rp
}
