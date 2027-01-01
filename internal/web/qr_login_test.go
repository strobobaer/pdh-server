package web

import (
	"net/netip"
	"strings"
	"testing"
	"time"
)

func TestQRSameNet(t *testing.T) {
	at := func(addr string, via originVia, inside bool) requestOrigin {
		return requestOrigin{Addr: netip.MustParseAddr(addr), Via: via, Inside: inside}
	}
	for _, c := range []struct {
		name, ip, via string
		inside        bool
		phone         requestOrigin
		want          bool
	}{
		{"beide im Haus", "10.1.0.5", string(viaDirect), true, at("10.2.0.9", viaDirect, true), true},
		{"PC draußen, Handy im Haus", "203.0.113.5", string(viaCloudflare), false, at("10.2.0.9", viaDirect, true), false},
		{"gleiche öffentliche Adresse", "203.0.113.5", string(viaCloudflare), false, at("203.0.113.5", viaCloudflare, false), true},
		{"verschiedene öffentliche Adressen", "203.0.113.5", string(viaCloudflare), false, at("203.0.113.6", viaCloudflare, false), false},
		{"gleiches IPv6-Netz", "2001:db8:1:2::5", string(viaCloudflare), false, at("2001:db8:1:2:aaaa::1", viaCloudflare, false), true},
		{"anderes IPv6-Netz", "2001:db8:1:3::5", string(viaCloudflare), false, at("2001:db8:1:2::5", viaCloudflare, false), false},
		{"PC ohne Adresse", "", "", false, at("203.0.113.5", viaCloudflare, false), false},
	} {
		if got := qrSameNet(c.ip, c.via, c.inside, c.phone); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

func TestQRBrowserAndCode(t *testing.T) {
	for ua, want := range map[string]string{
		"Mozilla/5.0 (Windows NT 10.0) Chrome/140 Safari/537 Edg/140":   "Edge Windows",
		"Mozilla/5.0 (X11; Linux x86_64; rv:140.0) Firefox/140.0":       "Firefox Linux",
		"Mozilla/5.0 (Macintosh; Intel Mac OS X) Version/19 Safari/605": "Safari macOS",
		"Mozilla/5.0 (X11; CrOS x86_64) Chrome/140 Safari/537":          "Chrome ChromeOS",
		"<script>": " ",
	} {
		b, o := qrBrowser(ua)
		if b+" "+o != want {
			t.Errorf("%s: %q %q", ua, b, o)
		}
	}
	good := qrLoginPrefix + strings.Repeat("a", 43)
	if qrCodeHash(" "+good+"\n") == "" || qrCodeHash(good) == qrCodeHash(qrLoginPrefix+strings.Repeat("b", 43)) {
		t.Error("gültiger Code")
	}
	for _, bad := range []string{"", "pdh-login:", good + "a", strings.Repeat("a", 43)} {
		if qrCodeHash(bad) != "" {
			t.Errorf("%q angenommen", bad)
		}
	}
}

// Anmeldeseite: QR-Code nur, wenn angeboten; Passkey und Code stehen daneben.
func TestQRLoginPage(t *testing.T) {
	both := renderLogin(t, LoginData{Mode: "2fa", QRLogin: true, Passkey: true, Lang: defaultLang})
	for _, w := range []string{`id="qr-login"`, `action="/login/qr"`, `pdh-qr-login.js`, `id="pk-login"`, `action="/login/2fa"`, msgQRNextPasskey} {
		if !strings.Contains(both, w) {
			t.Errorf("fehlt: %s", w)
		}
	}
	if strings.Contains(both, "ZgotmplZ") || strings.Contains(both, "data-error") {
		t.Error("Vorlage fehlerhaft")
	}
	only := renderLogin(t, LoginData{Mode: "2fa", QRLogin: true, Error: msgQRWrong, Lang: defaultLang})
	if !strings.Contains(only, "data-error") || !strings.Contains(only, msgQRNext) || strings.Contains(only, `id="pk-login"`) {
		t.Error("ohne Passkey oder nach einem Fehler falsch")
	}
	for _, d := range []LoginData{{Mode: "2fa"}, {Mode: "2fa-setup", QRLogin: true}, {QRLogin: true}} {
		if s := renderLogin(t, d); strings.Contains(s, "qr-login") {
			t.Errorf("QR-Code ohne Angebot: %+v", d.Mode)
		}
	}
}

// Seite am Handy: je Stand nur das Passende; Zwei-Faktor-Seite: Verknüpfen nur in der installierten Webseite.
func TestQRPhonePages(t *testing.T) {
	tmpl := loadTestTemplates(t)
	now := time.Now()
	page := func(d qrApproveData) string {
		d.BaseData = BaseData{NewFrame: true, Lang: defaultLang}
		return renderPage(t, tmpl, "qr_approve", d)
	}
	scan := page(qrApproveData{Own: true, On: true, Linked: true})
	if !strings.Contains(scan, `data-scan-to="/am-pc-anmelden?code="`) || strings.Contains(scan, "pk-confirm") {
		t.Error("Scannen fehlt")
	}
	v := qrView{Browser: "Edge", OS: "Windows", IP: "203.0.113.5", At: now, Until: now, State: qrOpen}
	d := qrApproveData{Own: true, On: true, Linked: true, View: &v, Ask: `{"challenge":"x"}`, Stand: "s", Code: "pdh-login:abc"}
	far := page(d)
	for _, w := range []string{"Edge · Windows", "203.0.113.5", "Achtung: anderes Netz.", `id="pk-confirm"`, `action="/am-pc-anmelden/ablehnen"`, "pdh-passkey.js"} {
		if !strings.Contains(far, w) {
			t.Errorf("fehlt: %s", w)
		}
	}
	v.SameNet = true
	if strings.Contains(page(d), "Achtung: anderes Netz.") {
		t.Error("Warnung im selben Netz")
	}
	for name, x := range map[string]qrApproveData{"aus": {Own: true}, "nicht verknüpft": {Own: true, On: true}, "fremde Sitzung": {}} {
		if s := page(x); strings.Contains(s, "data-scan-to=\"/am-pc") || strings.Contains(s, "pk-confirm") {
			t.Errorf("%s: trotzdem bedienbar", name)
		}
	}

	two := func(q qrPageData) string {
		return renderPage(t, tmpl, "two_factor", TwoFactorData{BaseData: BaseData{NewFrame: true, Lang: defaultLang}, Active: true, CanEnrol: true, NeedPassword: true, qrPageData: q})
	}
	if s := two(qrPageData{}); strings.Contains(s, `id="handy"`) {
		t.Error("Karte trotz Schalter aus")
	}
	if s := two(qrPageData{QROn: true}); !strings.Contains(s, `id="handy"`) || strings.Contains(s, "handy/verknuepfen") {
		t.Error("Verknüpfen im Browser angeboten")
	}
	s := two(qrPageData{QROn: true, QRInstalled: true, QRPasskey: true, QRAsk: "{}", QRStand: "s", QRPhones: []qrPhoneRow{{ID: "1", Name: "iPhone", Created: now}, {ID: "2", Name: "App", App: true, Created: now}}})
	for _, w := range []string{"/zwei-faktor/handy/verknuepfen", "/zwei-faktor/handy/web/1/entfernen", "/zwei-faktor/handy/app/2/entfernen"} {
		if !strings.Contains(s, w) {
			t.Errorf("fehlt: %s", w)
		}
	}
}
