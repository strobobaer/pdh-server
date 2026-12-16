package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"pdh/internal/core/users"
	"pdh/internal/integrations/cloudflare"
)

// Tests zu den Befunden der Sicherheitsprüfung des SSH-Zugangs (K1–K4, W1–W6 und die kleinen Punkte).

func sshOn(t *testing.T, h *Handler, extra url.Values) {
	t.Helper()
	out := sshPost(h, h.SSHEnableWeb, "/admin/server-config/ssh/enable", sshEnableForm(extra))
	if !strings.Contains(out, "data-ssh-state=\"offen\"") {
		t.Fatalf("Freischalten gescheitert:\n%s", out)
	}
}

func sshOff(h *Handler) string {
	return sshPost(h, h.SSHDisableWeb, "/admin/server-config/ssh/disable", url.Values{})
}

func sshWantGone(t *testing.T, f *sshFakeCF, what string) {
	t.Helper()
	if a, r, i := f.state(); a+r+i != 0 {
		t.Errorf("%s: Reste Access %d, DNS %d, Tunnel %d (%v)", what, a, r, i, f.calls)
	}
}

func sshEmailPolicy(e string) cloudflare.AccessPolicy {
	return cloudflare.AccessPolicy{Name: "nur " + e, Decision: "allow", Include: []cloudflare.AccessRule{cloudflare.EmailRule(e)}}
}

var sshEveryone = cloudflare.AccessRule{"everyone": json.RawMessage(`{}`)}

// K1: „Prüfen“ ändert weder die Eingaben noch das Angelegte, solange etwas offen oder halb offen ist, und
// das Ausschalten arbeitet nie mit den Eingaben.
func TestSSHCheckNeverOverwritesOpenOrHalfOpen(t *testing.T) {
	other := url.Values{"host": {"ssh2.firma.de"}, "emails": {"x@firma.de"}, "own_app": {"Fremd"}}
	t.Run("offen", func(t *testing.T) {
		h, f, _, _ := sshTestHandler(t)
		sshOn(t, h, nil)
		before := h.sshLoad(context.Background())
		sshPost(h, h.SSHCheckWeb, "/admin/server-config/ssh/check", other)
		if after := h.sshLoad(context.Background()); after != before {
			t.Errorf("Stand geändert:\n%+v\n%+v", before, after)
		}
		// selbst wenn die Eingaben anders wären: aufgeräumt wird nach dem Angelegten
		_ = h.setUpdateSetting(context.Background(), sshKeyHost, "ssh2.firma.de")
		sshOff(h)
		sshWantGone(t, f, "offen")
	})
	t.Run("halb offen", func(t *testing.T) {
		h, f, _, _ := sshTestHandler(t)
		f.fail["POST dns"], f.fail["DELETE app"] = true, true
		sshPost(h, h.SSHEnableWeb, "/admin/server-config/ssh/enable", sshEnableForm(nil))
		sshPost(h, h.SSHCheckWeb, "/admin/server-config/ssh/check", other)
		if sv := h.sshLoad(context.Background()); sv.Host != "ssh.firma.de" || sv.MadeHost != "ssh.firma.de" {
			t.Errorf("Name überschrieben: %+v", sv)
		}
		f.fail["POST dns"], f.fail["DELETE app"] = false, false
		sshOff(h)
		sshWantGone(t, f, "halb offen")
	})
}

// K2: vorläufige Frist und Merker stehen, bevor bei Cloudflare geschrieben wird.
func TestSSHProvisionalDeadlineBeforeFirstWrite(t *testing.T) {
	h, f, _, _ := sshTestHandler(t)
	seen := map[string]sshSaved{}
	f.hook = func(key string) {
		if key != "GET apps" {
			seen[key] = h.sshLoad(context.Background())
		}
	}
	sshOn(t, h, nil)
	sv := seen["POST app"]
	if !sv.Open() || !sv.Pending || sv.MadeHost != "ssh.firma.de" || sv.MadeTunnel != "tun1" || sv.MadeAccount != "acc1" || sv.MadeZone != "firma.de" || !sv.AppMade {
		t.Errorf("vor „Access-Anwendung anlegen“ nicht gemerkt: %+v", sv)
	}
	if !seen["PUT tunnel"].IngressAdded || !seen["POST dns"].DNSAdded {
		t.Errorf("Merker nach dem Schreiben gesetzt: %+v / %+v", seen["PUT tunnel"], seen["POST dns"])
	}
}

// K2: ein abgebrochener Aufruf lässt nichts halb stehen.
func TestSSHCancelledRequestStillFinishes(t *testing.T) {
	for _, fail := range []bool{false, true} {
		h, f, _, _ := sshTestHandler(t)
		f.fail["POST dns"] = fail
		ctx, cancel := context.WithCancel(context.Background())
		f.hook = func(key string) {
			if key == "PUT tunnel" {
				cancel()
			}
		}
		req := sshReq("/admin/server-config/ssh/enable", sshEnableForm(nil))
		u := getUser(req)
		req = req.WithContext(context.WithValue(ctx, "user", u))
		h.SSHEnableWeb(httptest.NewRecorder(), req)
		sv := h.sshLoad(context.Background())
		if fail {
			sshWantGone(t, f, "Rücknahme nach Abbruch")
			if sv.Active() {
				t.Errorf("Stand nicht sauber: %+v", sv)
			}
		} else if !sv.Open() || sv.Pending {
			t.Errorf("nach Abbruch halb offen: %+v (%v)", sv, f.calls)
		}
	}
}

// K2: Speicherfehler – ohne gemerkten Stand wird bei Cloudflare nichts geschrieben.
func TestSSHSaveErrorStopsBeforeCloudflare(t *testing.T) {
	cases := map[string]string{sshKeyUntil: "POST app", sshKeyAppMade: "POST app", sshKeyIngress: "PUT tunnel", sshKeyDNS: "POST dns"}
	for key, mustNot := range cases {
		t.Run(key, func(t *testing.T) {
			h, f, _, _ := sshTestHandler(t)
			failed := false
			h.sshSetHook = func(k string) error {
				if k == key && !failed {
					failed = true
					return errors.New("platte voll")
				}
				return nil
			}
			out := sshPost(h, h.SSHEnableWeb, "/admin/server-config/ssh/enable", sshEnableForm(nil))
			if strings.Contains(out, "data-ssh-state=\"offen\"") || !strings.Contains(out, "platte voll") {
				t.Fatalf("Speicherfehler verschluckt:\n%s", out)
			}
			if f.count(mustNot) != 0 {
				t.Errorf("trotz Speicherfehler %s: %v", mustNot, f.calls)
			}
			sshWantGone(t, f, key)
		})
	}
}

// K2: Reste (abgebrochen oder ohne Frist) räumt der Lauf auf; die Karte bietet „Ausschalten“ an.
func TestSSHLeftoversAreCleaned(t *testing.T) {
	for name, set := range map[string][2]string{"abgebrochen": {sshKeyPending, "1"}, "ohne Frist": {sshKeyUntil, ""}} {
		t.Run(name, func(t *testing.T) {
			h, f, _, _ := sshTestHandler(t)
			sshOn(t, h, nil)
			_ = h.setUpdateSetting(context.Background(), set[0], set[1])
			out := sshPost(h, h.SSHCardWeb, "/admin/server-config/ssh/card", url.Values{})
			if !strings.Contains(out, "data-ssh-state=\"reste\"") || !strings.Contains(out, "data-ssh-id=\"disable\"") || strings.Contains(out, "data-ssh-form") {
				t.Fatalf("Karte bei Resten:\n%s", out)
			}
			h.sshWatchOnce(context.Background())
			sshWantGone(t, f, name)
			if h.sshLoad(context.Background()).Active() || h.sshWarnGet() != "" {
				t.Errorf("Stand: %+v %q", h.sshLoad(context.Background()), h.sshWarnGet())
			}
		})
	}
}

// K3: Erlaubnisliste für Richtlinien und Anwendungstypen.
func TestSSHAccessAllowList(t *testing.T) {
	raw := func(k, v string) cloudflare.AccessRule { return cloudflare.AccessRule{k: json.RawMessage(v)} }
	mail := cloudflare.EmailRule("a@firma.de")
	allow := func(rules ...cloudflare.AccessRule) []cloudflare.AccessPolicy {
		return []cloudflare.AccessPolicy{{Name: "p", Decision: "allow", Include: rules}}
	}
	bad := map[string][]cloudflare.AccessPolicy{
		"ip":                allow(raw("ip", `{"ip":"0.0.0.0/0"}`)),
		"login_method":      allow(raw("login_method", `{"id":"x"}`)),
		"geo":               allow(raw("geo", `{"country_code":"DE"}`)),
		"email_domain":      allow(raw("email_domain", `{"domain":"gmail.com"}`)),
		"group":             allow(raw("group", `{"id":"g"}`)),
		"everyone":          allow(sshEveryone),
		"service_token":     allow(raw("service_token", `{"token_id":"t"}`)),
		"any token":         allow(raw("any_valid_service_token", `{}`)),
		"certificate":       allow(raw("certificate", `{}`)),
		"email+anderes":     allow(mail, raw("ip", `{"ip":"10.0.0.0/8"}`)),
		"leere Adresse":     allow(raw("email", `{"email":""}`)),
		"zwei in einer":     allow(cloudflare.AccessRule{"email": mail["email"], "everyone": json.RawMessage(`{}`)}),
		"require zählt nie": {{Name: "p", Decision: "allow", Include: []cloudflare.AccessRule{sshEveryone}, Require: []cloudflare.AccessRule{mail}}},
		"non_identity":      append(allow(mail), cloudflare.AccessPolicy{Name: "n", Decision: "non_identity", Include: []cloudflare.AccessRule{mail}}),
		"bypass":            append(allow(mail), cloudflare.AccessPolicy{Name: "b", Decision: "bypass", Include: []cloudflare.AccessRule{sshEveryone}}),
		"nur deny":          {{Name: "d", Decision: "deny", Include: []cloudflare.AccessRule{sshEveryone}}},
	}
	app := &cloudflare.AccessApp{ID: "1", Domain: "ssh.firma.de", Type: "self_hosted"}
	for name, ps := range bad {
		if ok, _ := sshAccessCheck("de", app, ps, "ssh.firma.de"); ok {
			t.Errorf("%s: angenommen", name)
		}
	}
	good := append(allow(mail), cloudflare.AccessPolicy{Name: "d", Decision: "deny", Include: []cloudflare.AccessRule{sshEveryone}})
	for typ, want := range map[string]bool{"self_hosted": true, "ssh": true, "bookmark": false, "saas": false, "": false} {
		x := *app
		x.Type = typ
		if ok, why := sshAccessCheck("de", &x, good, "ssh.firma.de"); ok != want {
			t.Errorf("Typ %q: %v (%s)", typ, ok, why)
		}
	}
	x := *app
	x.Domain = "ssh.firma.de/admin"
	if ok, _ := sshAccessCheck("de", &x, good, "ssh.firma.de"); ok {
		t.Error("Anwendung nur für einen Pfad angenommen")
	}
}

// K3 / klein 9: weitere Anwendungen zum selben Namen (Pfad, Platzhalter, weitere Namen).
func TestSSHOtherAccessAppsForSameName(t *testing.T) {
	bypass := []cloudflare.AccessPolicy{{Name: "b", Decision: "bypass", Include: []cloudflare.AccessRule{sshEveryone}}}
	strict := []cloudflare.AccessPolicy{sshEmailPolicy("a@firma.de")}
	cases := []struct {
		name string
		app  cloudflare.AccessApp
		pol  []cloudflare.AccessPolicy
		ok   bool
	}{
		{"Pfad mit bypass", cloudflare.AccessApp{Domain: "ssh.firma.de/x", Type: "self_hosted"}, bypass, false},
		{"Pfad streng", cloudflare.AccessApp{Domain: "ssh.firma.de/x", Type: "self_hosted"}, strict, false},
		{"Platzhalter mit bypass", cloudflare.AccessApp{Domain: "*.firma.de", Type: "self_hosted"}, bypass, false},
		{"Platzhalter mit Pfad", cloudflare.AccessApp{Domain: "*.firma.de/x", Type: "self_hosted"}, strict, false},
		{"Platzhalter streng", cloudflare.AccessApp{Domain: "*.firma.de", Type: "self_hosted"}, strict, true},
		{"weiterer Name", cloudflare.AccessApp{Domain: "a.firma.de", Type: "self_hosted", SelfHostedDomains: []string{"a.firma.de", "ssh.firma.de/x"}}, bypass, false},
		{"Ziel", cloudflare.AccessApp{Domain: "a.firma.de", Type: "self_hosted", Destinations: []cloudflare.AccessDestination{{Type: "public", URI: "ssh.firma.de"}}}, bypass, false},
		{"anderer Name", cloudflare.AccessApp{Domain: "nc.firma.de", Type: "self_hosted"}, bypass, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h, f, _, _ := sshTestHandler(t)
			c.app.ID, c.app.Name = "x1", "Fremd"
			f.apps = []cloudflare.AccessApp{c.app}
			f.policies = map[string][]cloudflare.AccessPolicy{"x1": c.pol}
			out := sshPost(h, h.SSHEnableWeb, "/admin/server-config/ssh/enable", sshEnableForm(nil))
			if got := strings.Contains(out, "data-ssh-state=\"offen\""); got != c.ok {
				t.Fatalf("offen=%v erwartet %v:\n%s", got, c.ok, out)
			}
			if !c.ok && f.count("POST")+f.count("PUT") != 0 {
				t.Errorf("trotz Ablehnung geschrieben: %v", f.calls)
			}
		})
	}
}

// W1: jeder Lauf prüft Access erneut.
func TestSSHWatchClosesWhenAccessNoLongerProtects(t *testing.T) {
	changes := map[string]func(f *sshFakeCF){
		"gelöscht": func(f *sshFakeCF) { f.apps = nil },
		"jeder": func(f *sshFakeCF) {
			f.policies[f.apps[0].ID] = []cloudflare.AccessPolicy{{Name: "alle", Decision: "allow", Include: []cloudflare.AccessRule{sshEveryone}}}
		},
		"Pfad-Ausnahme": func(f *sshFakeCF) {
			f.apps = append(f.apps, cloudflare.AccessApp{ID: "x1", Name: "Ausnahme", Domain: "ssh.firma.de/x", Type: "self_hosted"})
		},
	}
	for name, change := range changes {
		t.Run(name, func(t *testing.T) {
			h, f, n, _ := sshTestHandler(t)
			sshOn(t, h, url.Values{"duration": {"unbegrenzt"}, "confirm_unlimited": {"on"}})
			h.sshWatchOnce(context.Background())
			if !h.sshLoad(context.Background()).Open() {
				t.Fatal("ohne Änderung beendet")
			}
			f.mu.Lock()
			change(f)
			f.mu.Unlock()
			h.sshWatchOnce(context.Background())
			if _, r, i := f.state(); r+i != 0 || h.sshLoad(context.Background()).Open() {
				t.Errorf("nicht geschlossen: DNS %d, Tunnel %d", r, i)
			}
			if !strings.Contains(n.all(), "schützt nicht mehr") {
				t.Errorf("keine Meldung: %q", n.all())
			}
		})
	}
}

func TestSSHWatchClosesWhenAccessRepeatedlyUnreadable(t *testing.T) {
	h, f, _, _ := sshTestHandler(t)
	sshOn(t, h, nil)
	f.fail["GET apps"] = true
	for i := 1; i < sshUnreadMax; i++ {
		h.sshWatchOnce(context.Background())
		if !h.sshLoad(context.Background()).Open() {
			t.Fatalf("schon nach %d Läufen geschlossen", i)
		}
	}
	h.sshWatchOnce(context.Background())
	if _, r, i := f.state(); r+i != 0 || h.sshLoad(context.Background()).Open() {
		t.Errorf("nicht geschlossen: DNS %d, Tunnel %d (%v)", r, i, f.calls)
	}
}

// W2: fehlender oder anderer Tunnel-Token ist ein Fehler; Access fällt erst, wenn Ziel und Name weg sind.
func TestSSHTeardownWithOtherTunnelOrAccount(t *testing.T) {
	change := func(h *Handler, mod func(a *cfAccess)) {
		old := h.sshCFHook
		h.sshCFHook = func(ctx context.Context) (*cfAccess, error) {
			a, err := old(ctx)
			if a != nil {
				mod(a)
			}
			return a, err
		}
	}
	for name, mod := range map[string]func(a *cfAccess){
		"ohne Token":     func(a *cfAccess) { a.tunnel = "" },
		"anderer Tunnel": func(a *cfAccess) { a.tunnel = "tun2" },
		"anderes Konto":  func(a *cfAccess) { a.account = "acc2" },
	} {
		t.Run(name, func(t *testing.T) {
			h, f, _, _ := sshTestHandler(t)
			sshOn(t, h, nil)
			f.tunnels = map[string][]cloudflare.Ingress{"tun1": nil, "tun2": nil}
			change(h, mod)
			if msg, err := h.sshDisable(context.Background(), "x"); err == nil {
				t.Fatalf("Erfolg gemeldet: %s", msg)
			}
			apps, _, ing := f.state()
			if apps != 1 || ing != 1 || f.count("DELETE app") != 0 {
				t.Errorf("Access %d, Ziel %d, %v", apps, ing, f.calls)
			}
			if sv := h.sshLoad(context.Background()); !sv.Open() || !sv.IngressAdded {
				t.Errorf("gilt als beendet: %+v", sv)
			}
		})
	}
	t.Run("Tunnel gibt es nicht mehr", func(t *testing.T) {
		h, f, _, _ := sshTestHandler(t)
		sshOn(t, h, nil)
		change(h, func(a *cfAccess) { a.tunnel = "tun2" })
		// ein gelöschter Tunnel: der gemerkte ist der Attrappe unbekannt (404)
		_ = h.setUpdateSetting(context.Background(), sshKeyMadeTunnel, "tun-weg")
		out := sshOff(h)
		apps, recs, _ := f.state()
		if apps != 0 || recs != 0 || h.sshLoad(context.Background()).Active() {
			t.Errorf("Access %d, DNS %d:\n%s", apps, recs, out)
		}
	})
}

// K4: die allgemeine Pflege der Tunnel-Ziele legt kein SSH-Ziel an und lässt das Ziel des SSH-Zugangs in Ruhe.
func TestSSHTunnelEditRefused(t *testing.T) {
	h, f, _, _ := sshTestHandler(t)
	edit := func(v url.Values) string {
		rec := httptest.NewRecorder()
		h.CloudflareTunnelWeb(rec, mwReq("/admin/server-config/cloudflare/tunnel", v))
		return rec.Body.String()
	}
	for _, service := range []string{"ssh://127.0.0.1:22", "tcp://localhost:22", "rdp://127.0.0.1:22"} {
		edit(url.Values{"action": {"save"}, "hostname": {"b.firma.de"}, "service": {service}})
		if f.count("PUT tunnel") != 0 {
			t.Fatalf("%s angelegt: %v", service, f.ingress)
		}
	}
	sshOn(t, h, nil)
	puts := f.count("PUT tunnel")
	for name, v := range map[string]url.Values{
		"umbenennen":    {"action": {"save"}, "old_hostname": {"ssh.firma.de"}, "hostname": {"x.firma.de"}, "service": {"http://localhost:80"}},
		"überschreiben": {"action": {"save"}, "hostname": {"ssh.firma.de"}, "service": {"http://localhost:80"}},
		"entfernen":     {"action": {"delete"}, "hostname": {"ssh.firma.de"}},
	} {
		edit(v)
		if f.count("PUT tunnel") != puts {
			t.Fatalf("%s: geschrieben (%v)", name, f.ingress)
		}
	}
	if _, err := h.mqttTunnelWrite(context.Background(), "ssh.firma.de", "http://127.0.0.1:8083"); err == nil {
		t.Error("MQTT überschreibt das SSH-Ziel")
	}
}

// K4: das Ausschalten entfernt jede SSH-Regel des PDH-Namens; fremde SSH-Ziele ohne Access werden gemeldet.
func TestSSHTeardownRemovesAllOwnRulesAndWarnsForeign(t *testing.T) {
	h, f, n, _ := sshTestHandler(t)
	sshOn(t, h, nil)
	f.mu.Lock()
	f.ingress = append([]cloudflare.Ingress{
		{Hostname: "ssh.firma.de", Path: "/x", Service: "ssh://127.0.0.1:22"},
		{Hostname: "alt.firma.de", Service: "ssh://127.0.0.1:22"},
	}, f.ingress...)
	f.mu.Unlock()
	h.sshWatchOnce(context.Background())
	h.sshWatchOnce(context.Background())
	if w := h.sshWarnGet(); !strings.Contains(w, "ohne Cloudflare Access: alt.firma.de") {
		t.Errorf("Warnung: %q", w)
	}
	if got := strings.Count(n.all(), "SSH-Ziele ohne Cloudflare Access"); got != 1 {
		t.Errorf("Meldungen: %d", got)
	}
	if out := sshPost(h, h.SSHCardWeb, "/admin/server-config/ssh/card", url.Values{}); !strings.Contains(out, "SSH-Ziel für alt.firma.de ohne Cloudflare Access") {
		t.Errorf("Karte warnt nicht:\n%s", out)
	}
	sshOff(h)
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, x := range f.ingress {
		if x.Hostname == "ssh.firma.de" {
			t.Errorf("eigene Regel blieb: %+v", x)
		}
	}
	if len(f.ingress) != 2 { // fremde Regel und Auffangregel
		t.Errorf("fremde Regel angefasst: %+v", f.ingress)
	}
}

// W3: ein gemerkter Stand (Full strict) bringt ein beendetes SSH-Ziel nicht zurück.
func TestSSHStrictRestoreKeepsSSHState(t *testing.T) {
	before := []cloudflare.Ingress{{Hostname: "a.firma.de", Service: "http://a"}, {Hostname: "ssh.firma.de", Service: "ssh://127.0.0.1:22"}, {Service: "http_status:404"}}
	got := cfRestoreKeepSSH(before, []cloudflare.Ingress{{Hostname: "a.firma.de", Service: "https://127.0.0.1:443"}, {Service: "http_status:404"}})
	if len(got) != 2 || got[0].Service != "http://a" || got[1].Hostname != "" {
		t.Errorf("SSH-Ziel kehrt zurück: %+v", got)
	}
	got = cfRestoreKeepSSH([]cloudflare.Ingress{{Service: "http_status:404"}}, before)
	if len(got) != 2 || got[0].Hostname != "ssh.firma.de" {
		t.Errorf("offenes SSH-Ziel ging verloren: %+v", got)
	}
	if out := certStrictIngress(before, []string{"ssh.firma.de"}); out[1].Service != "ssh://127.0.0.1:22" {
		t.Errorf("Full strict verbiegt das SSH-Ziel: %+v", out[1])
	}
}

// W3 und Testlücke „gleichzeitige Abläufe“ (mit -race aussagekräftig).
func TestSSHConcurrentRuns(t *testing.T) {
	h, f, _, _ := sshTestHandler(t)
	var wg sync.WaitGroup
	run := func(fn func()) {
		wg.Add(1)
		go func() { defer wg.Done(); fn() }()
	}
	for i := 0; i < 3; i++ {
		run(func() { sshPost(h, h.SSHEnableWeb, "/admin/server-config/ssh/enable", sshEnableForm(nil)) })
		run(func() {
			sshPost(h, h.SSHCheckWeb, "/admin/server-config/ssh/check", url.Values{"host": {"b.firma.de"}})
		})
		run(func() { sshPost(h, h.SSHCardWeb, "/admin/server-config/ssh/card", url.Values{}) })
		run(func() { h.sshWatchOnce(context.Background()) })
		run(func() { h.sshWarnFor(sshReq("/x", nil)) })
	}
	wg.Wait()
	sshOff(h)
	sshWantGone(t, f, "gleichzeitig")
}

// W4: nur aus der Karte selbst, und neue Adressen oder „ohne Frist“ nur mit Kennwort.
func TestSSHWriteNeedsSameOriginAndPassword(t *testing.T) {
	h, f, _, now := sshTestHandler(t)
	call := func(mod func(r *http.Request)) int {
		r := sshReq("/admin/server-config/ssh/enable", sshEnableForm(nil))
		mod(r)
		rec := httptest.NewRecorder()
		h.SSHEnableWeb(rec, r)
		return rec.Code
	}
	for name, mod := range map[string]func(r *http.Request){
		"Nachbar-Subdomain": func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "same-site") },
		"fremde Seite":      func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") },
		"ohne htmx":         func(r *http.Request) { r.Header.Del("HX-Request") },
	} {
		if code := call(mod); code != http.StatusForbidden || len(f.calls) != 0 {
			t.Errorf("%s: %d %v", name, code, f.calls)
		}
	}
	enable := func(extra url.Values) string {
		return sshPost(h, h.SSHEnableWeb, "/admin/server-config/ssh/enable", sshEnableForm(extra))
	}
	open := func(out string) bool { return strings.Contains(out, "data-ssh-state=\"offen\"") }
	if out := enable(url.Values{"password": {""}}); open(out) || !strings.Contains(out, "dein Kennwort ein") || f.count("POST") != 0 {
		t.Fatalf("ohne Kennwort:\n%s", out)
	}
	if out := enable(url.Values{"password": {"falsch"}}); open(out) || f.count("POST") != 0 {
		t.Fatalf("falsches Kennwort:\n%s", out)
	}
	sshOn(t, h, nil)
	sshOff(h)
	*now = now.Add(time.Hour)
	if out := enable(url.Values{"password": {""}}); !open(out) {
		t.Fatalf("bestätigte Adressen befristet ohne Kennwort:\n%s", out)
	}
	sshOff(h)
	if out := enable(url.Values{"password": {""}, "emails": {"admin@firma.de, neu@firma.de"}}); open(out) {
		t.Fatal("neue Adresse ohne Kennwort")
	}
	if out := enable(url.Values{"password": {""}, "duration": {"unbegrenzt"}, "confirm_unlimited": {"on"}}); open(out) {
		t.Fatal("ohne Frist ohne Kennwort")
	}
	h.userByIDFn = func(context.Context, string) (*users.User, error) { return &users.User{ID: "a1"}, nil }
	if out := enable(url.Values{"password": {""}, "emails": {"neu@firma.de"}}); open(out) || !strings.Contains(out, "kein Kennwort hinterlegt") {
		t.Fatalf("Konto ohne Kennwort:\n%s", out)
	}
}

// W5: Verbund und Spiegel – Ausschalten bleibt möglich.
func TestSSHClusterAndMirrorCanStillClose(t *testing.T) {
	t.Run("Verbund", func(t *testing.T) {
		h, f, _, _ := sshTestHandler(t)
		sshOn(t, h, nil)
		sshHAMode(h, "duo", nil)
		out := sshPost(h, h.SSHCardWeb, "/admin/server-config/ssh/card", url.Values{})
		if !strings.Contains(out, "data-ssh-id=\"disable\"") || !strings.Contains(out, "data-ssh-state=\"verbund\"") {
			t.Fatalf("Karte im Verbund:\n%s", out)
		}
		h.sshWatchOnce(context.Background())
		sshWantGone(t, f, "Verbund")
	})
	t.Run("Spiegel", func(t *testing.T) {
		h, f, _, _ := sshTestHandler(t)
		sshOn(t, h, nil)
		h.SetMirror(MirrorInfo{On: true})
		if out := sshPost(h, h.SSHCardWeb, "/admin/server-config/ssh/card", url.Values{}); !strings.Contains(out, "data-ssh-id=\"disable\"") {
			t.Fatalf("Karte am Spiegel:\n%s", out)
		}
		out := sshOff(h)
		sshWantGone(t, f, "Spiegel")
		if !strings.Contains(out, "der aktive Server") || !h.sshLoad(context.Background()).Open() {
			t.Errorf("am Spiegel gespeichert oder keine Meldung:\n%s", out)
		}
		h.SetMirror(MirrorInfo{})
		h.sshWatchOnce(context.Background())
		if h.sshLoad(context.Background()).Active() {
			t.Errorf("aktiver Server räumt den Stand nicht auf: %+v", h.sshLoad(context.Background()))
		}
	})
}

// W6: derselbe Fehler wird höchstens stündlich protokolliert und gemeldet.
func TestSSHFailingExpiryDoesNotFloodHistory(t *testing.T) {
	h, f, n, now := sshTestHandler(t)
	sshOn(t, h, nil)
	f.fail["DELETE app"] = true
	*now = now.Add(2 * time.Hour)
	for i := 0; i < 8; i++ {
		h.sshWatchOnce(context.Background())
		*now = now.Add(sshWatchEvery)
	}
	if got := len(h.sshHistory(context.Background())); got != 2 {
		t.Errorf("Verlauf: %d Einträge %+v", got, h.sshHistory(context.Background()))
	}
	if got := strings.Count(n.all(), "gelang nicht ganz"); got != 1 {
		t.Errorf("Meldungen: %d", got)
	}
	*now = now.Add(time.Hour)
	h.sshWatchOnce(context.Background())
	if got := len(h.sshHistory(context.Background())); got != 3 {
		t.Errorf("nach einer Stunde: %d", got)
	}
}

// klein 3: eine Platzhalter-Regel im Tunnel finge den Namen ab.
func TestSSHWildcardTunnelRuleRefused(t *testing.T) {
	h, f, _, _ := sshTestHandler(t)
	f.ingress = []cloudflare.Ingress{{Hostname: "*.firma.de", Service: "http://localhost:80"}, {Service: "http_status:404"}}
	out := sshPost(h, h.SSHEnableWeb, "/admin/server-config/ssh/enable", sshEnableForm(nil))
	if strings.Contains(out, "data-ssh-state=\"offen\"") || !strings.Contains(out, "fängt die Regel") || f.count("POST")+f.count("PUT") != 0 {
		t.Errorf("Platzhalter nicht erkannt:\n%s", out)
	}
}

// klein 4: in der Wartung wird weiter geschlossen.
func TestSSHExpiryDuringMaintenanceLock(t *testing.T) {
	h, f, _, now := sshTestHandler(t)
	sshOn(t, h, nil)
	h.mlock.locked = true
	*now = now.Add(2 * time.Hour)
	h.sshWatchOnce(context.Background())
	sshWantGone(t, f, "Wartung")
}

// klein 5: das Ansehen der Karte ändert nichts, es stößt nur den Lauf an.
func TestSSHCardViewDoesNotWrite(t *testing.T) {
	h, f, _, now := sshTestHandler(t)
	sshOn(t, h, nil)
	*now = now.Add(2 * time.Hour)
	f.mu.Lock()
	f.calls = nil
	f.mu.Unlock()
	out := sshPost(h, h.SSHCardWeb, "/admin/server-config/ssh/card", url.Values{})
	if !strings.Contains(out, "data-ssh-state=\"abgelaufen\"") || len(f.calls) != 0 {
		t.Errorf("GET hat geändert: %v\n%s", f.calls, out)
	}
	select {
	case <-h.sshKickChan():
	default:
		t.Error("Lauf nicht angestoßen")
	}
}

// klein 6: nie am Terminal – auch nicht mit der Kartensitzung eines Administrators am gekoppelten Gerät.
func TestSSHNeverAtTerminal(t *testing.T) {
	h, f, _, _ := sshTestHandler(t)
	h.jwtSecret = boardTestSecret
	tok := boardTestToken(t, jwt.MapClaims{"sub": "a1", "iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix(), "device": "d1"})
	for name, fn := range map[string]http.HandlerFunc{"card": h.SSHCardWeb, "enable": h.SSHEnableWeb, "disable": h.SSHDisableWeb, "check": h.SSHCheckWeb} {
		r := sshReq("/admin/server-config/ssh/"+name, sshEnableForm(nil))
		r.AddCookie(&http.Cookie{Name: "pdh_token", Value: tok})
		rec := httptest.NewRecorder()
		fn(rec, r)
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s am Terminal: %d", name, rec.Code)
		}
	}
	if len(f.calls) != 0 {
		t.Errorf("geschrieben: %v", f.calls)
	}
}

// Karte in einer anderen Sprache.
func TestSSHCardTranslated(t *testing.T) {
	h, _, _, _ := sshTestHandler(t)
	i18nDir = filepath.Join("..", "..", "web", "i18n")
	r := sshReq("/admin/server-config/ssh/card", url.Values{})
	r.Header.Set("Accept-Language", "en")
	rec := httptest.NewRecorder()
	h.SSHCardWeb(rec, r)
	out := rec.Body.String()
	for _, w := range []string{"SSH access via Cloudflare", "Ready – SSH access is switched off."} {
		if !strings.Contains(out, w) {
			t.Errorf("fehlt %q:\n%s", w, out)
		}
	}
}

// N1: ein gescheitertes „Ausschalten“ wird vom Lauf wiederholt, auch ohne Frist.
func TestSSHFailedDisableIsRetried(t *testing.T) {
	for _, d := range []string{"unbegrenzt", "1"} {
		t.Run(d, func(t *testing.T) {
			h, f, _, _ := sshTestHandler(t)
			extra := url.Values{}
			if d == "unbegrenzt" {
				extra = url.Values{"duration": {d}, "confirm_unlimited": {"on"}}
			}
			sshOn(t, h, extra)
			f.fail["DELETE dns"] = true
			sshOff(h)
			sv := h.sshLoad(context.Background())
			if !sv.Active() || !sv.Expired(h.sshNow()) {
				t.Fatalf("nicht als abgelaufen gemerkt: %+v", sv)
			}
			f.fail["DELETE dns"] = false
			h.sshWatchOnce(context.Background())
			sshWantGone(t, f, "Wiederholung")
			if h.sshLoad(context.Background()).Active() {
				t.Errorf("Stand: %+v", h.sshLoad(context.Background()))
			}
		})
	}
}

// N4: ein Lesefehler bricht das Ausschalten ab, statt den Schutz fallen zu lassen.
func TestSSHReadErrorAbortsDisable(t *testing.T) {
	h, f, _, _ := sshTestHandler(t)
	sshOn(t, h, nil)
	h.sshGetHook = func(k string) error {
		if k == sshKeyIngress {
			return errors.New("datenbank weg")
		}
		return nil
	}
	f.mu.Lock()
	f.calls = nil
	f.mu.Unlock()
	if msg, err := h.sshDisable(context.Background(), "x"); err == nil || !strings.Contains(err.Error(), "datenbank weg") {
		t.Fatalf("kein Abbruch: %q %v", msg, err)
	}
	if apps, recs, ing := f.state(); apps != 1 || recs != 1 || ing != 1 || len(f.calls) != 0 {
		t.Errorf("trotzdem geändert: %d %d %d %v", apps, recs, ing, f.calls)
	}
}

// N9: nicht lesbare Richtlinien heißen nicht „Access fehlt“.
func TestSSHCardUnreadablePoliciesNoAlarm(t *testing.T) {
	h, f, _, _ := sshTestHandler(t)
	sshOn(t, h, nil)
	f.fail["GET policies"] = true
	select {
	case <-h.sshKickChan():
	default:
	}
	out := sshPost(h, h.SSHCardWeb, "/admin/server-config/ssh/card", url.Values{})
	if strings.Contains(out, "schützt nicht mehr") {
		t.Errorf("Fehlalarm:\n%s", out)
	}
	select {
	case <-h.sshKickChan():
		t.Error("Lauf angestoßen")
	default:
	}
}

// N8: beim Antworten der Tunnel-Pflege ist die Sperre wieder frei.
func TestSSHTunnelEditReleasesLockBeforeReply(t *testing.T) {
	h, _, _, _ := sshTestHandler(t)
	w := &lockProbeWriter{ResponseRecorder: httptest.NewRecorder()}
	h.CloudflareTunnelWeb(w, mwReq("/admin/server-config/cloudflare/tunnel", url.Values{"action": {"save"}, "hostname": {"b.firma.de"}, "service": {"ssh://127.0.0.1:22"}}))
	if !w.wrote || w.locked {
		t.Errorf("geschrieben=%v, dabei gesperrt=%v", w.wrote, w.locked)
	}
}

type lockProbeWriter struct {
	*httptest.ResponseRecorder
	wrote, locked bool
}

func (w *lockProbeWriter) probe() {
	w.wrote = true
	if cfTunnelMu.TryLock() {
		cfTunnelMu.Unlock()
	} else {
		w.locked = true
	}
}

func (w *lockProbeWriter) Write(b []byte) (int, error) {
	w.probe()
	return w.ResponseRecorder.Write(b)
}

func (w *lockProbeWriter) WriteString(b string) (int, error) { return w.Write([]byte(b)) }

// sshOurRule: die Regel des SSH-Zugangs in der Attrappe.
func sshOurRule(t *testing.T, f *sshFakeCF) cloudflare.Ingress {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, x := range f.ingress {
		if x.Hostname == "ssh.firma.de" {
			return x
		}
	}
	t.Fatalf("kein SSH-Ziel: %+v", f.ingress)
	return cloudflare.Ingress{}
}

func sshCard(h *Handler) string {
	return sshPost(h, h.SSHCardWeb, "/admin/server-config/ssh/card", url.Values{})
}

// Das Ziel trägt originRequest.access; andere Ziele behalten ihre Angaben.
func TestSSHIngressAccessCheck(t *testing.T) {
	h, f, _, _ := sshTestHandler(t)
	other := cloudflare.Ingress{Hostname: "pdh.firma.de", Service: "https://127.0.0.1:443", OriginRequest: json.RawMessage(`{"noTLSVerify":true}`)}
	f.ingress = []cloudflare.Ingress{other, {Service: "http_status:404"}}
	sshOn(t, h, nil)
	f.mu.Lock()
	aud := f.apps[0].AUD
	first := string(f.ingress[0].OriginRequest)
	f.mu.Unlock()
	want := `{"access":{"required":true,"teamName":"firma","audTag":["` + aud + `"]}}`
	if got := string(sshOurRule(t, f).OriginRequest); aud == "" || got != want {
		t.Errorf("originRequest = %s, want %s", got, want)
	}
	if first != string(other.OriginRequest) {
		t.Errorf("anderes Ziel verändert: %s", first)
	}
	if out := sshCard(h); !strings.Contains(out, "prüft die Access-Anmeldung zusätzlich selbst") {
		t.Errorf("Karte ohne Bestätigung:\n%s", out)
	}
	// Anwendung neu angelegt (andere AUD): sie schützt weiter, also bleibt offen; die Karte warnt.
	f.mu.Lock()
	f.apps[0].AUD = "aud-neu"
	f.mu.Unlock()
	h.sshWatchOnce(context.Background())
	if out := sshCard(h); !strings.Contains(out, "passt nicht mehr zur Access-Anwendung") || !strings.Contains(out, `data-ssh-state="offen"`) {
		t.Errorf("Karte bei anderer AUD:\n%s", out)
	}
	sshOff(h)
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.apps) != 0 || len(f.records) != 0 || len(f.ingress) != 2 || string(f.ingress[0].OriginRequest) != string(other.OriginRequest) {
		t.Errorf("Aufräumen: %+v %+v %+v", f.apps, f.records, f.ingress)
	}
}

// Ohne Team-Namen oder AUD wird wie bisher freigeschaltet, ohne originRequest, und die Karte sagt es.
func TestSSHIngressWithoutAccessCheck(t *testing.T) {
	cases := []struct {
		name  string
		setup func(f *sshFakeCF)
		want  string
	}{
		{"Recht fehlt", func(f *sshFakeCF) { f.authOrg = true }, "Access: Organizations, Identity Providers, and Groups Read"},
		{"fremde Domain", func(f *sshFakeCF) { f.authDom = "firma.example.com" }, "Der Team-Name ließ sich bei Cloudflare nicht lesen"},
		{"keine AUD", func(f *sshFakeCF) { f.noAUD = true }, "keine Kennung (AUD)"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h, f, _, _ := sshTestHandler(t)
			c.setup(f)
			sshOn(t, h, nil)
			if got := sshOurRule(t, f).OriginRequest; len(got) != 0 {
				t.Errorf("originRequest: %s", got)
			}
			if out := sshCard(h); !strings.Contains(out, c.want) {
				t.Errorf("Karte ohne %q:\n%s", c.want, out)
			}
			sshOff(h)
			sshWantGone(t, f, c.name)
		})
	}
}

// Schon vor dem Freischalten nennt die Karte das fehlende Recht, ohne zu sperren.
func TestSSHCardNamesMissingRightBeforeEnable(t *testing.T) {
	h, f, _, _ := sshTestHandler(t)
	f.authOrg = true
	out := sshCard(h)
	if !strings.Contains(out, "Access: Organizations, Identity Providers, and Groups Read") || !strings.Contains(out, `data-ssh-state="bereit"`) {
		t.Errorf("Karte:\n%s", out)
	}
}

// Eine selbst angelegte Anwendung: ihre AUD kommt ins Ziel.
func TestSSHIngressAccessCheckOwnApp(t *testing.T) {
	h, f, _, _ := sshTestHandler(t)
	f.apps = []cloudflare.AccessApp{{ID: "own1", Name: "Meine", Domain: "ssh.firma.de", Type: "self_hosted", AUD: "aud-eigen"}}
	f.policies = map[string][]cloudflare.AccessPolicy{"own1": {sshEmailPolicy("admin@firma.de")}}
	sshOn(t, h, url.Values{"own_app": {"Meine"}, "emails": {""}})
	got := sshOurRule(t, f).Access()
	if !got.Required || got.TeamName != "firma" || len(got.AudTag) != 1 || got.AudTag[0] != "aud-eigen" {
		t.Errorf("Prüfung: %+v", got)
	}
}

// sshHAMode: eingerichtetes pdh-ha (node.json) mit dieser Betriebsart; err = Stand nicht lesbar.
func sshHAMode(h *Handler, mode string, err error) {
	h.mlock.cluster = func() bool { return true }
	h.netHAHook = func(context.Context) (haStatus, error) { return haStatus{Configured: true, Mode: mode}, err }
}

// Betriebsart „einzel“ ist trotz node.json ein Einzelserver.
func TestSSHSingleModeIsNoCluster(t *testing.T) {
	h, f, _, _ := sshTestHandler(t)
	sshHAMode(h, "einzel", nil)
	if out := sshCard(h); strings.Contains(out, "data-ssh-state=\"verbund\"") || !strings.Contains(out, "data-ssh-form") {
		t.Fatalf("Karte in der Betriebsart einzel:\n%s", out)
	}
	sshOn(t, h, nil)
	h.sshWatchOnce(context.Background())
	if f.count("DELETE") != 0 || !strings.Contains(sshCard(h), "data-ssh-state=\"offen\"") {
		t.Fatalf("in der Betriebsart einzel beendet:\n%s", sshCard(h))
	}
}

// Stand nicht lesbar: sicher „Verbund“ mit Grund; ein offener Zugang endet erst, wenn das so bleibt.
func TestSSHUnreadableHAStatus(t *testing.T) {
	h, f, _, _ := sshTestHandler(t)
	sshHAMode(h, "", errors.New("Socket fehlt"))
	out := sshCard(h)
	if !strings.Contains(out, "data-ssh-state=\"verbund\"") || !strings.Contains(out, "Socket fehlt") || strings.Contains(out, "data-ssh-form") {
		t.Fatalf("Karte:\n%s", out)
	}
	if _, err := h.sshEnable(context.Background(), "a1", "x", sshEnableIn{Host: "ssh.firma.de", Emails: "a@firma.de"}); err == nil || !strings.Contains(err.Error(), "Socket fehlt") {
		t.Fatalf("Freischalten: %v", err)
	}
	sshHAMode(h, "einzel", nil)
	sshOn(t, h, nil)
	sshHAMode(h, "", errors.New("Socket fehlt"))
	for i := 1; i < sshUnreadMax; i++ {
		h.sshWatchOnce(context.Background())
	}
	if out := sshCard(h); !strings.Contains(out, "data-ssh-id=\"disable\"") || !strings.Contains(out, "bleibt das so") {
		t.Fatalf("zu früh beendet:\n%s", out)
	}
	h.sshWatchOnce(context.Background())
	sshWantGone(t, f, "pdh-ha nicht lesbar")
}