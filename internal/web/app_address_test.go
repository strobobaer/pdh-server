package web

import (
	"context"
	"testing"
)

func TestAppAddressNormalize(t *testing.T) {
	for in, want := range map[string]string{
		"app.firma.de": "https://app.firma.de", " https://APP.firma.de/cockpit ": "https://app.firma.de",
		"https://app.firma.de:443": "https://app.firma.de", "": "", "http://app.firma.de": "http://app.firma.de",
	} {
		if got := normalizeAppURL(in); got != want {
			t.Errorf("%q: %q statt %q", in, got, want)
		}
	}
}

func TestAppAddressSave(t *testing.T) {
	h := &Handler{}
	h.mailCfg.PublicURL = "https://firma.de"
	for app, ok := range map[string]bool{"https://app.firma.de": true, "": true, "http://app.firma.de": false, "https://Firma.de": false} {
		if err := h.appAddressErr("de", map[string]string{appURLKey: app}); (err == nil) != ok {
			t.Errorf("%q: %v", app, err)
		}
	}
	h.mailCfg.AppURL = "https://app.firma.de"
	if h.appAddressErr("de", map[string]string{"PDH_PUBLIC_URL": "https://app.firma.de"}) == nil {
		t.Error("öffentliche Adresse gleich der Web-App angenommen")
	}
	if err := h.appAddressErr("de", map[string]string{"PDH_SMTP_PORT": "25"}); err != nil {
		t.Error(err)
	}
}

// Passkeys der öffentlichen Adresse gelten nur, wenn die Web-App unter ihrem Namen liegt.
func TestAppAddressPasskey(t *testing.T) {
	for _, c := range []struct{ pub, app, ask, want string }{
		{"https://firma.de", "https://app.firma.de", "https://app.firma.de", "firma.de"},
		{"https://firma.de", "https://app.firma.de", "https://firma.de", "firma.de"},
		{"https://firma.de", "https://app.firma.de", "https://nc.firma.de", "nc.firma.de"},
		{"https://pdh.firma.de", "https://app.firma.de", "https://app.firma.de", "app.firma.de"},
		{"https://irma.de", "https://app.firma.de", "https://app.firma.de", "app.firma.de"},
		{"https://firma.de", "", "https://app.firma.de", "app.firma.de"},
	} {
		h := &Handler{}
		h.mailCfg.PublicURL, h.mailCfg.AppURL = c.pub, c.app
		rp, _ := passkeyRPFrom(c.ask)
		if got := h.appPasskeyRP(rp); got.ID != c.want || got.Origin != c.ask {
			t.Errorf("%+v: %+v", c, got)
		}
	}
}

func TestAppAddressTunnelTarget(t *testing.T) {
	h := &Handler{}
	h.mailCfg.AppURL = "https://app.firma.de"
	found := false
	for _, x := range h.cfWantedTargets(context.Background(), "firma.de", nil) {
		found = found || x.Label == "Web-App" && x.Host == "app.firma.de" && x.Service == cfOriginDef
	}
	if !found {
		t.Error("Ziel der Web-App fehlt")
	}
	for _, x := range h.cfWantedTargets(context.Background(), "andere.de", nil) {
		if x.Label == "Web-App" {
			t.Error("Ziel in fremder Domain")
		}
	}
}
