package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"pdh/internal/core/users"
	"pdh/internal/integrations/cloudflare"
)

// Tests für den SSH-Zugang über Cloudflare. Cloudflare ist eine Attrappe (httptest), der sshd-Stand kommt über die
// Naht h.sshProbeHook, die Einstellungen liegen im Speicher. Es gibt keine echte Verbindung und keine Zugangsdaten.

type sshFakeCF struct {
	mu       sync.Mutex
	apps     []cloudflare.AccessApp
	policies map[string][]cloudflare.AccessPolicy
	records  []cloudflare.Record
	ingress  []cloudflare.Ingress
	calls    []string
	fail     map[string]bool // „PUT tunnel“, „POST dns“, „POST app“, „DELETE app“ …
	authApps bool            // Access-Wege lehnen den Token ab (403)
	authOrg  bool            // nur der Team-Name ist nicht lesbar (403)
	authDom  string          // auth_domain der Organisation (leer = firma.cloudflareaccess.com)
	noAUD    bool            // neue Anwendungen ohne AUD
	nextID   int
	hook     func(key string)                                                                                     // bei jedem schreibenden Aufruf und „GET apps“
	rules    []cloudflare.CustomRule                                                                              // eigene Sperrregeln der Zone
	afterPut func()                                                                                               // nach dem Speichern der Tunnel-Ziele
	authRule bool                                                                                                 // dem Token fehlt das Recht dafür
	tunnels  map[string][]cloudflare.Ingress                                                                      // weitere Tunnel; alle anderen gibt es nicht (404)
	twins    int                                                                                                  // weitere Rechner am Tunnel neben dem einen
	anon     bool                                                                                                 // zusätzlich ein Eintrag ohne client_id
	noConn   bool                                                                                                 // kein Rechner am Tunnel
	extra    func(w http.ResponseWriter, r *http.Request, body []byte, ok func(any), deny func(int, string)) bool // eigene Wege anderer Tests, unter mu
}

func (f *sshFakeCF) log(s string) {
	f.calls = append(f.calls, s)
	if f.hook != nil {
		f.hook(s)
	}
}

func (f *sshFakeCF) handler(t *testing.T) http.Handler {
	ok := func(w http.ResponseWriter, result any) {
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "errors": []any{}, "result": result, "result_info": map[string]int{"total_pages": 1}})
	}
	deny := func(w http.ResponseWriter, code int, msg string) {
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "errors": []any{map[string]any{"code": 10000, "message": msg}}})
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		p := r.URL.Path
		body, _ := io.ReadAll(r.Body)
		if r.Header.Get("Authorization") != "Bearer geheim-token" {
			deny(w, 403, "Invalid access token")
			return
		}
		if f.extra != nil && f.extra(w, r, body, func(v any) { ok(w, v) }, func(code int, msg string) { deny(w, code, msg) }) {
			return
		}
		isAccess := strings.Contains(p, "/access/")
		if isAccess && f.authApps {
			deny(w, 403, "Authentication error")
			return
		}
		key := ""
		switch {
		case p == "/accounts/acc1/access/organizations" && r.Method == http.MethodGet:
			if f.authOrg {
				deny(w, 403, "Authentication error")
				return
			}
			ok(w, map[string]string{"auth_domain": firstNonEmpty(f.authDom, "firma.cloudflareaccess.com")})
		case p == "/zones":
			if n := r.URL.Query().Get("name"); n != "" && n != "firma.de" {
				ok(w, []cloudflare.Zone{})
				return
			}
			ok(w, []cloudflare.Zone{{ID: "z1", Name: "firma.de"}})
		case p == "/zones/z1/dns_records" && r.Method == http.MethodGet:
			ok(w, f.records)
		case p == "/zones/z1/dns_records" && r.Method == http.MethodPost:
			key = "POST dns"
			f.log(key)
			if f.fail[key] {
				deny(w, 500, "dns kaputt")
				return
			}
			var rec cloudflare.Record
			_ = json.Unmarshal(body, &rec)
			f.nextID++
			rec.ID = "dns" + strconv.Itoa(f.nextID)
			f.records = append(f.records, rec)
			ok(w, rec)
		case strings.HasPrefix(p, "/zones/z1/dns_records/") && r.Method == http.MethodDelete:
			key = "DELETE dns"
			f.log(key)
			if f.fail[key] {
				deny(w, 500, "dns kaputt")
				return
			}
			id := strings.TrimPrefix(p, "/zones/z1/dns_records/")
			for i := range f.records {
				if f.records[i].ID == id {
					f.records = append(f.records[:i], f.records[i+1:]...)
					break
				}
			}
			ok(w, map[string]string{"id": id})
		case strings.HasPrefix(p, "/zones/z1/rulesets") && f.authRule:
			deny(w, 403, "Authentication error")
		case p == "/zones/z1/rulesets/phases/http_request_firewall_custom/entrypoint":
			if f.rules == nil {
				deny(w, 404, "kein Regelsatz")
				return
			}
			ok(w, map[string]any{"id": "rs1", "rules": f.rules})
		case (p == "/zones/z1/rulesets" || p == "/zones/z1/rulesets/rs1/rules") && r.Method == http.MethodPost:
			f.log("POST rule")
			var v struct {
				cloudflare.CustomRule
				Rules []cloudflare.CustomRule `json:"rules"`
			}
			_ = json.Unmarshal(body, &v)
			x := v.CustomRule
			if p == "/zones/z1/rulesets" {
				x = v.Rules[0]
			}
			f.nextID++
			x.ID = "rule" + strconv.Itoa(f.nextID)
			f.rules = append(f.rules, x)
			ok(w, map[string]string{"id": "rs1"})
		case strings.HasPrefix(p, "/zones/z1/rulesets/rs1/rules/") && r.Method == http.MethodDelete:
			f.log("DELETE rule")
			f.rules = slices.DeleteFunc(f.rules, func(x cloudflare.CustomRule) bool { return strings.HasSuffix(p, "/"+x.ID) })
			ok(w, map[string]string{"id": "rs1"})
		case p == "/accounts/acc1/cfd_tunnel/tun1/configurations":
			if r.Method == http.MethodPut {
				key = "PUT tunnel"
				f.log(key)
				if f.fail[key] {
					deny(w, 500, "tunnel kaputt")
					return
				}
				var v struct {
					Config struct {
						Ingress []cloudflare.Ingress `json:"ingress"`
					} `json:"config"`
				}
				_ = json.Unmarshal(body, &v)
				f.ingress = v.Config.Ingress
				if f.afterPut != nil {
					f.afterPut()
				}
			}
			ok(w, map[string]any{"config": map[string]any{"ingress": f.ingress}})
		case p == "/accounts/acc1/cfd_tunnel/tun1/connections":
			if f.fail["GET conns"] {
				deny(w, 500, "verbindungen kaputt")
				return
			}
			list := []map[string]any{{"id": "alt", "conns": []any{map[string]any{"is_pending_reconnect": true}}}}
			for i := 0; !f.noConn && i <= f.twins; i++ {
				list = append(list, map[string]any{"id": "c" + strconv.Itoa(i), "conns": []any{map[string]any{"client_id": "c" + strconv.Itoa(i), "is_pending_reconnect": false}}})
			}
			if f.anon {
				list = append(list, map[string]any{"id": "c0", "conns": []any{map[string]any{"is_pending_reconnect": false}}})
			}
			ok(w, list)
		case strings.HasPrefix(p, "/accounts/acc1/cfd_tunnel/"):
			id := strings.TrimSuffix(strings.TrimPrefix(p, "/accounts/acc1/cfd_tunnel/"), "/configurations")
			list, known := f.tunnels[id]
			if !known {
				deny(w, 404, "tunnel unbekannt")
				return
			}
			ok(w, map[string]any{"config": map[string]any{"ingress": list}})
		case p == "/accounts/acc1/access/apps" && r.Method == http.MethodGet:
			if f.hook != nil {
				f.hook("GET apps")
			}
			if f.fail["GET apps"] {
				deny(w, 500, "access kaputt")
				return
			}
			ok(w, f.apps)
		case p == "/accounts/acc1/access/apps" && r.Method == http.MethodPost:
			key = "POST app"
			f.log(key)
			if f.fail[key] {
				deny(w, 500, "access kaputt")
				return
			}
			var a cloudflare.AccessApp
			_ = json.Unmarshal(body, &a)
			f.nextID++
			a.ID = "app" + strconv.Itoa(f.nextID)
			if !f.noAUD {
				a.AUD = "aud-" + a.ID
			}
			f.apps = append(f.apps, a)
			ok(w, a)
		case strings.HasPrefix(p, "/accounts/acc1/access/apps/") && strings.HasSuffix(p, "/policies") && r.Method == http.MethodGet:
			id := strings.TrimSuffix(strings.TrimPrefix(p, "/accounts/acc1/access/apps/"), "/policies")
			if f.fail["GET policies"] {
				deny(w, 500, "kaputt")
				return
			}
			ok(w, f.policies[id])
		case strings.HasPrefix(p, "/accounts/acc1/access/apps/") && strings.HasSuffix(p, "/policies") && r.Method == http.MethodPost:
			key = "POST policy"
			f.log(key)
			if f.fail[key] {
				deny(w, 500, "richtlinie kaputt")
				return
			}
			id := strings.TrimSuffix(strings.TrimPrefix(p, "/accounts/acc1/access/apps/"), "/policies")
			var pol cloudflare.AccessPolicy
			_ = json.Unmarshal(body, &pol)
			f.nextID++
			pol.ID = "pol" + strconv.Itoa(f.nextID)
			if f.policies == nil {
				f.policies = map[string][]cloudflare.AccessPolicy{}
			}
			f.policies[id] = append(f.policies[id], pol)
			ok(w, pol)
		case strings.HasPrefix(p, "/accounts/acc1/access/apps/") && r.Method == http.MethodDelete:
			key = "DELETE app"
			f.log(key)
			if f.fail[key] {
				deny(w, 500, "access kaputt")
				return
			}
			id := strings.TrimPrefix(p, "/accounts/acc1/access/apps/")
			for i := range f.apps {
				if f.apps[i].ID == id {
					f.apps = append(f.apps[:i], f.apps[i+1:]...)
					break
				}
			}
			ok(w, map[string]string{"id": id})
		default:
			t.Errorf("unerwarteter Aufruf %s %s", r.Method, p)
			deny(w, 404, "nicht gefunden")
		}
	})
}

func (f *sshFakeCF) count(prefix string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

func (f *sshFakeCF) state() (apps, recs, ingress int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, x := range f.ingress {
		if x.Hostname != "" {
			n++
		}
	}
	return len(f.apps), len(f.records), n
}

type sshNote struct {
	mu   sync.Mutex
	body []string
}

func (n *sshNote) fn(_ context.Context, _ []string, body string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.body = append(n.body, body)
}

func (n *sshNote) all() string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return strings.Join(n.body, "\n")
}

func sshTestHandler(t *testing.T, deny ...string) (*Handler, *sshFakeCF, *sshNote, *time.Time) {
	t.Helper()
	h := mwHandler(deny...)
	h.tmpl = loadTestTemplates(t)
	h.osAllHook = func(r *http.Request, perm string) bool { return h.hasPerm(r, perm) }
	f := &sshFakeCF{fail: map[string]bool{}}
	srv := httptest.NewServer(f.handler(t))
	t.Cleanup(srv.Close)
	h.users = users.NewService(nil, boardTestSecret, 24)
	throttle := &memThrottle{}
	h.throttleFn = func() throttleStore { return throttle }
	person := &users.User{ID: "a1", Username: "admin", Role: users.RoleAdmin, Active: true, PasswordHash: authTestHash("richtig")}
	h.userByIDFn = func(context.Context, string) (*users.User, error) { return person, nil }
	h.sshCFHook = func(context.Context) (*cfAccess, error) {
		c := cloudflare.New("geheim-token")
		c.Base = srv.URL
		return &cfAccess{client: c, zone: "firma.de", account: "acc1", tunnel: "tun1"}, nil
	}
	yes, no := true, false
	h.sshProbeHook = func(context.Context) (*sshdState, error) {
		return &sshdState{Available: true, Installed: true, Active: true, Unit: "ssh", Ports: []int{22}, PasswordAuth: &no, PubkeyAuth: &yes, RootLogin: "prohibit-password"}, nil
	}
	h.sshReachHook = func(context.Context, string) sshReach { return sshReach{Resolves: true, Login: true, Status: 302} }
	n := &sshNote{}
	h.sshNotifyHook = n.fn
	h.sshIDsHook = func(context.Context) []string { return []string{"a1"} }
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	h.sshClock = func() time.Time { return now }
	return h, f, n, &now
}

func sshEnableForm(extra url.Values) url.Values {
	v := url.Values{"host": {"ssh.firma.de"}, "emails": {"admin@firma.de, Zweite@firma.de"}, "duration": {"1h"}, "enable": {"on"}, "password": {"richtig"}, "confirm_cluster": {"on"}}
	for k, x := range extra {
		v[k] = x
	}
	return v
}

func sshPost(h *Handler, fn http.HandlerFunc, path string, form url.Values) string {
	rec := httptest.NewRecorder()
	fn(rec, sshReq(path, form))
	return rec.Body.String()
}

// sshReq: Anfrage, wie die Karte sie schickt (htmx).
func sshReq(path string, form url.Values) *http.Request {
	r := mwReq(path, form)
	r.Header.Set("HX-Request", "true")
	return r
}

func TestSSHEnableDisableHappyPath(t *testing.T) {
	h, f, n, _ := sshTestHandler(t)
	out := sshPost(h, h.SSHEnableWeb, "/admin/server-config/ssh/enable", sshEnableForm(nil))
	if !strings.Contains(out, "data-ssh-state=\"offen\"") {
		t.Fatalf("Zustand nicht offen:\n%s", out)
	}
	apps, recs, ing := f.state()
	if apps != 1 || recs != 1 || ing != 1 {
		t.Fatalf("Access/DNS/Tunnel: %d/%d/%d", apps, recs, ing)
	}
	f.mu.Lock()
	app := f.apps[0]
	pol := f.policies[app.ID]
	rec := f.records[0]
	ingress := f.ingress[0]
	f.mu.Unlock()
	if app.Name != "PDH: SSH ssh.firma.de" || app.Domain != "ssh.firma.de" || app.Type != "self_hosted" {
		t.Errorf("Access-Anwendung: %+v", app)
	}
	if len(pol) != 1 || pol[0].Decision != "allow" || len(pol[0].Include) != 2 || pol[0].Include[0].EmailOf() != "admin@firma.de" || pol[0].Include[1].EmailOf() != "zweite@firma.de" {
		t.Errorf("Richtlinie: %+v", pol)
	}
	if rec.Type != "CNAME" || rec.Content != "tun1.cfargotunnel.com" || !rec.Proxied || rec.Comment != sshDNSComment {
		t.Errorf("DNS: %+v", rec)
	}
	if ingress.Hostname != "ssh.firma.de" || ingress.Service != "ssh://127.0.0.1:22" {
		t.Errorf("Tunnel-Ziel: %+v", ingress)
	}
	// Reihenfolge: Access-Anwendung vor Tunnel vor DNS
	order := strings.Join(f.calls, ",")
	if !(strings.Index(order, "POST app") < strings.Index(order, "PUT tunnel") && strings.Index(order, "PUT tunnel") < strings.Index(order, "POST dns")) {
		t.Errorf("Reihenfolge: %s", order)
	}
	// Karte offen: Verbindungszeilen, Warnung, Nachricht, Verlauf
	for _, w := range []string{"ssh &lt;benutzer&gt;@ssh.firma.de", "ProxyCommand cloudflared access ssh --hostname %h", "cloudflared access login https://ssh.firma.de", "Ausschalten", "SSH-Zugang über Cloudflare freigeschaltet"} {
		if !strings.Contains(out, w) {
			t.Errorf("Karte offen: fehlt %q", w)
		}
	}
	if w := h.sshWarnGet(); !strings.Contains(w, "SSH über Cloudflare offen bis") {
		t.Errorf("Warnung: %q", w)
	}
	if !strings.Contains(n.all(), "freigeschaltet") {
		t.Errorf("keine Nachricht: %q", n.all())
	}
	// Ausschalten räumt alles auf, Reihenfolge Tunnel, DNS, Access zuletzt
	f.mu.Lock()
	f.calls = nil
	f.mu.Unlock()
	out = sshPost(h, h.SSHDisableWeb, "/admin/server-config/ssh/disable", url.Values{})
	if !strings.Contains(out, "data-ssh-state=\"bereit\"") {
		t.Fatalf("nach Ausschalten nicht bereit:\n%s", out)
	}
	apps, recs, ing = f.state()
	if apps != 0 || recs != 0 || ing != 0 {
		t.Errorf("Reste: %d/%d/%d", apps, recs, ing)
	}
	order = strings.Join(f.calls, ",")
	if !(strings.Index(order, "PUT tunnel") < strings.Index(order, "DELETE dns") && strings.Index(order, "DELETE dns") < strings.Index(order, "DELETE app")) {
		t.Errorf("Ausschalten-Reihenfolge: %s", order)
	}
	if h.sshWarnGet() != "" {
		t.Errorf("Warnung bleibt: %q", h.sshWarnGet())
	}
	if len(h.sshHistory(context.Background())) < 2 {
		t.Errorf("Verlauf: %+v", h.sshHistory(context.Background()))
	}
}

func TestSSHEnableRollsBackOnFailure(t *testing.T) {
	for _, step := range []string{"POST policy", "PUT tunnel", "POST dns"} {
		t.Run(step, func(t *testing.T) {
			h, f, _, _ := sshTestHandler(t)
			f.fail[step] = true
			out := sshPost(h, h.SSHEnableWeb, "/admin/server-config/ssh/enable", sshEnableForm(nil))
			if strings.Contains(out, "data-ssh-state=\"offen\"") {
				t.Fatalf("offen trotz Fehler:\n%s", out)
			}
			if !strings.Contains(out, "ssh-n-error") {
				t.Errorf("keine Fehlermeldung")
			}
			apps, recs, ing := f.state()
			if apps != 0 || recs != 0 || ing != 0 {
				t.Errorf("Reste nach Rücknahme: Access %d, DNS %d, Tunnel %d (%v)", apps, recs, ing, f.calls)
			}
			if sv := h.sshLoad(context.Background()); sv.Open() || sv.Dirty() {
				t.Errorf("gespeicherter Stand nicht sauber: %+v", sv)
			}
			if h.sshWarnGet() != "" {
				t.Errorf("Warnung trotz Rücknahme: %q", h.sshWarnGet())
			}
		})
	}
}

func TestSSHRollbackIncompleteStaysOpenAndRetries(t *testing.T) {
	h, f, _, _ := sshTestHandler(t)
	f.fail["POST dns"] = true
	f.fail["PUT tunnel"] = false
	f.fail["DELETE app"] = true // Zurücknehmen scheitert am Schluss
	out := sshPost(h, h.SSHEnableWeb, "/admin/server-config/ssh/enable", sshEnableForm(nil))
	if !strings.Contains(out, "beim Zurücknehmen blieb etwas stehen") {
		t.Fatalf("keine Meldung über Reste:\n%s", out)
	}
	if h.sshWarnGet() == "" {
		t.Error("Reste müssen die Warnung setzen")
	}
	f.fail["DELETE app"] = false
	f.fail["POST dns"] = false
	out = sshPost(h, h.SSHDisableWeb, "/admin/server-config/ssh/disable", url.Values{})
	if !strings.Contains(out, "data-ssh-state=\"bereit\"") {
		t.Fatalf("Aufräumen gelang nicht:\n%s", out)
	}
	if a, r, i := f.state(); a+r+i != 0 {
		t.Errorf("Reste: %d/%d/%d", a, r, i)
	}
}

func TestSSHLockedWithoutAccessRights(t *testing.T) {
	h, f, _, _ := sshTestHandler(t)
	f.authApps = true
	out := sshPost(h, h.SSHCardWeb, "/admin/server-config/ssh/card", url.Values{})
	if !strings.Contains(out, "data-ssh-state=\"gesperrt\"") || !strings.Contains(out, "Zero Trust") {
		t.Fatalf("Karte nicht gesperrt mit Hinweis:\n%s", out)
	}
	if !strings.Contains(out, "data-ssh-on disabled") {
		t.Error("Haken nicht gesperrt")
	}
	out = sshPost(h, h.SSHEnableWeb, "/admin/server-config/ssh/enable", sshEnableForm(nil))
	if strings.Contains(out, "data-ssh-state=\"offen\"") {
		t.Fatal("freigeschaltet ohne Access-Rechte")
	}
	if f.count("PUT tunnel") != 0 || f.count("POST dns") != 0 {
		t.Errorf("Tunnel/DNS ohne Access angefasst: %v", f.calls)
	}
}

func TestSSHOwnAppIsCheckedNeverDeleted(t *testing.T) {
	h, f, _, _ := sshTestHandler(t)
	em := func(e string) []cloudflare.AccessRule { return []cloudflare.AccessRule{cloudflare.EmailRule(e)} }
	f.apps = []cloudflare.AccessApp{{ID: "own1", Name: "Mein SSH", Domain: "ssh.firma.de", Type: "self_hosted"}}
	f.policies = map[string][]cloudflare.AccessPolicy{"own1": {{Name: "alle", Decision: "allow", Include: []cloudflare.AccessRule{{"everyone": json.RawMessage(`{}`)}}}}}
	form := sshEnableForm(url.Values{"own_app": {"Mein SSH"}, "emails": {""}})
	out := sshPost(h, h.SSHEnableWeb, "/admin/server-config/ssh/enable", form)
	if strings.Contains(out, "data-ssh-state=\"offen\"") || !strings.Contains(out, "mehr als einzelne E-Mail-Adressen (everyone)") {
		t.Fatalf("offene Richtlinie angenommen:\n%s", out)
	}
	if a, r, i := f.state(); r != 0 || i != 0 || a != 1 {
		t.Errorf("Zustand: %d/%d/%d", a, r, i)
	}
	f.policies["own1"] = []cloudflare.AccessPolicy{{Name: "nur ich", Decision: "allow", Include: em("ich@firma.de")}}
	out = sshPost(h, h.SSHEnableWeb, "/admin/server-config/ssh/enable", form)
	if !strings.Contains(out, "data-ssh-state=\"offen\"") {
		t.Fatalf("eigene Anwendung nicht angenommen:\n%s", out)
	}
	out = sshPost(h, h.SSHDisableWeb, "/admin/server-config/ssh/disable", url.Values{})
	if !strings.Contains(out, "data-ssh-state=\"bereit\"") {
		t.Fatalf("Ausschalten:\n%s", out)
	}
	if f.count("DELETE app") != 0 {
		t.Error("selbst angelegte Access-Anwendung wurde gelöscht")
	}
	if a, r, i := f.state(); a != 1 || r != 0 || i != 0 {
		t.Errorf("nach Ausschalten: %d/%d/%d", a, r, i)
	}
}

func TestSSHForeignTargetsAreNeverTouched(t *testing.T) {
	h, f, _, _ := sshTestHandler(t)
	f.records = []cloudflare.Record{{ID: "x1", Type: "A", Name: "ssh.firma.de", Content: "203.0.113.9"}}
	out := sshPost(h, h.SSHEnableWeb, "/admin/server-config/ssh/enable", sshEnableForm(nil))
	if strings.Contains(out, "data-ssh-state=\"offen\"") || !strings.Contains(out, "schon einen DNS-Eintrag") {
		t.Fatalf("fremder DNS-Eintrag nicht abgelehnt:\n%s", out)
	}
	if f.count("POST") != 0 || f.count("DELETE") != 0 || f.count("PUT") != 0 {
		t.Errorf("trotz Ablehnung geschrieben: %v", f.calls)
	}
	f.records = nil
	f.ingress = []cloudflare.Ingress{{Hostname: "ssh.firma.de", Service: "http://x"}}
	out = sshPost(h, h.SSHEnableWeb, "/admin/server-config/ssh/enable", sshEnableForm(nil))
	if !strings.Contains(out, "im Tunnel gibt es für") && !strings.Contains(out, "Im Tunnel gibt es") {
		t.Fatalf("fremdes Tunnel-Ziel nicht abgelehnt:\n%s", out)
	}
	if f.count("POST") != 0 {
		t.Errorf("trotz fremdem Ziel geschrieben: %v", f.calls)
	}
}

func TestSSHDurationsAndUnlimitedConfirmation(t *testing.T) {
	h, f, _, now := sshTestHandler(t)
	out := sshPost(h, h.SSHEnableWeb, "/admin/server-config/ssh/enable", sshEnableForm(url.Values{"duration": {"unbegrenzt"}}))
	if strings.Contains(out, "data-ssh-state=\"offen\"") || !strings.Contains(out, "zweite Bestätigung") {
		t.Fatalf("unbegrenzt ohne Bestätigung:\n%s", out)
	}
	if f.count("POST") != 0 {
		t.Error("geschrieben ohne Bestätigung")
	}
	out = sshPost(h, h.SSHEnableWeb, "/admin/server-config/ssh/enable", sshEnableForm(url.Values{"duration": {"unbegrenzt"}, "confirm_unlimited": {"on"}}))
	if !strings.Contains(out, "data-ssh-state=\"offen\"") || !strings.Contains(out, "ohne Frist") {
		t.Fatalf("unbegrenzt mit Bestätigung:\n%s", out)
	}
	// ohne Frist endet der Lauf nie von selbst
	*now = now.Add(100 * time.Hour)
	h.sshWatchOnce(context.Background())
	if sv := h.sshLoad(context.Background()); !sv.Open() {
		t.Error("unbegrenzt wurde automatisch beendet")
	}
	_ = sshPost(h, h.SSHDisableWeb, "/admin/server-config/ssh/disable", url.Values{})
	out = sshPost(h, h.SSHEnableWeb, "/admin/server-config/ssh/enable", sshEnableForm(url.Values{"duration": {"5h"}}))
	if strings.Contains(out, "data-ssh-state=\"offen\"") {
		t.Fatal("beliebige Dauer angenommen")
	}
}

func TestSSHAutoExpiryByWatch(t *testing.T) {
	h, f, n, now := sshTestHandler(t)
	_ = sshPost(h, h.SSHEnableWeb, "/admin/server-config/ssh/enable", sshEnableForm(nil))
	*now = now.Add(30 * time.Minute)
	h.sshWatchOnce(context.Background())
	if a, _, _ := f.state(); a != 1 {
		t.Fatal("vor Fristende beendet")
	}
	*now = now.Add(31 * time.Minute)
	h.sshWatchOnce(context.Background())
	if a, r, i := f.state(); a+r+i != 0 {
		t.Errorf("nach Fristende nicht beendet: %d/%d/%d", a, r, i)
	}
	if h.sshWarnGet() != "" {
		t.Errorf("Warnung bleibt: %q", h.sshWarnGet())
	}
	if !strings.Contains(n.all(), "abgelaufen") {
		t.Errorf("keine Nachricht über das Ende: %q", n.all())
	}
}

func TestSSHWatchDoesNothingAtMirrorOrMaintenance(t *testing.T) {
	h, f, _, now := sshTestHandler(t)
	_ = sshPost(h, h.SSHEnableWeb, "/admin/server-config/ssh/enable", sshEnableForm(nil))
	*now = now.Add(3 * time.Hour)
	h.SetMirror(MirrorInfo{On: true})
	h.sshWatchOnce(context.Background())
	if a, _, _ := f.state(); a != 1 {
		t.Error("am Spiegel beendet")
	}
	if !strings.Contains(h.sshWarnGet(), "abgelaufen") {
		t.Errorf("Warnung am Spiegel: %q", h.sshWarnGet())
	}
}

func TestSSHRefusedAtMirrorClusterAndMaintenance(t *testing.T) {
	h, f, _, _ := sshTestHandler(t)
	h.SetMirror(MirrorInfo{On: true})
	out := sshPost(h, h.SSHEnableWeb, "/admin/server-config/ssh/enable", sshEnableForm(nil))
	if strings.Contains(out, "data-ssh-state=\"offen\"") || f.count("POST") != 0 {
		t.Fatalf("am Spiegel geschaltet:\n%s", out)
	}
	out = sshPost(h, h.SSHCardWeb, "/admin/server-config/ssh/card", url.Values{})
	if !strings.Contains(out, "data-ssh-state=\"spiegel\"") || strings.Contains(out, "data-ssh-form") {
		t.Errorf("Karte am Spiegel:\n%s", out)
	}
	h.SetMirror(MirrorInfo{})
	sshHAMode(h, "duo", nil)
	out = sshPost(h, h.SSHCardWeb, "/admin/server-config/ssh/card", url.Values{})
	if !strings.Contains(out, "data-ssh-state=\"verbund\"") || !strings.Contains(out, "nicht sicher der aktive") || strings.Contains(out, "data-ssh-form") {
		t.Errorf("Karte im Verbund:\n%s", out)
	}
	if _, err := h.sshEnable(context.Background(), "a1", "x", sshEnableIn{Host: "ssh.firma.de", Emails: "a@firma.de"}); err == nil {
		t.Error("im Verbund geschaltet")
	}
}

func TestSSHRights(t *testing.T) {
	// ohne system.ssh: sehen ja, schalten nein
	h, f, _, _ := sshTestHandler(t, permSSH)
	out := sshPost(h, h.SSHCardWeb, "/admin/server-config/ssh/card", url.Values{})
	if strings.Contains(out, "data-ssh-form") || !strings.Contains(out, "Schalten darf") {
		t.Errorf("Karte ohne Recht:\n%s", out)
	}
	rec := httptest.NewRecorder()
	h.SSHEnableWeb(rec, sshReq("/admin/server-config/ssh/enable", sshEnableForm(nil)))
	if rec.Code != http.StatusForbidden || f.count("POST") != 0 {
		t.Errorf("Schalten ohne Recht: %d %v", rec.Code, f.calls)
	}
	// ohne system.cloudflare: auch das Sehen fehlt
	h2, f2, _, _ := sshTestHandler(t, permCloudflare)
	rec = httptest.NewRecorder()
	h2.SSHCardWeb(rec, mwReq("/admin/server-config/ssh/card", url.Values{}))
	if rec.Code != http.StatusForbidden {
		t.Errorf("Karte ohne Cloudflare-Recht: %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h2.SSHDisableWeb(rec, sshReq("/admin/server-config/ssh/disable", url.Values{}))
	if rec.Code != http.StatusForbidden || len(f2.calls) != 0 {
		t.Errorf("Ausschalten ohne Cloudflare-Recht: %d", rec.Code)
	}
	if w := h2.sshWarnFor(mwReq("/wartung/status", nil)); w != "" {
		t.Errorf("Warnung ohne Recht sichtbar: %q", w)
	}
}

func TestSSHGateRuleAndRoutes(t *testing.T) {
	for _, p := range []string{"/admin/server-config/ssh/check", "/admin/server-config/ssh/enable", "/admin/server-config/ssh/disable"} {
		if _, perm, _, _, hit := matchGate("POST", p); !hit || perm != permSSH {
			t.Errorf("%s: keine Gate-Regel für %s", p, permSSH)
		}
	}
	if mirrorAllowedWrite("/admin/server-config/ssh/enable") {
		t.Error("SSH-Schalten ist am Spiegel erlaubt")
	}
	if !mirrorAllowedWrite("/admin/server-config/ssh/disable") {
		t.Error("SSH-Ausschalten muss am Spiegel gehen")
	}
}

func TestSSHPasswordAuthWarning(t *testing.T) {
	h, _, _, _ := sshTestHandler(t)
	yes := true
	h.sshProbeHook = func(context.Context) (*sshdState, error) {
		return &sshdState{Available: true, Installed: true, Active: true, Unit: "ssh", Ports: []int{2222}, PasswordAuth: &yes, RootLogin: "yes"}, nil
	}
	out := sshPost(h, h.SSHCardWeb, "/admin/server-config/ssh/card", url.Values{})
	for _, w := range []string{"nimmt Kennwörter an", "PasswordAuthentication no", "sshd -t", "Port 2222", "PermitRootLogin yes", "fail2ban"} {
		if !strings.Contains(out, w) {
			t.Errorf("fehlt %q", w)
		}
	}
	// der sshd wird nie verändert: kein Aufruf des Agenten außer Lesen
}

func TestSSHSshdMissingLocksCard(t *testing.T) {
	h, _, _, _ := sshTestHandler(t)
	h.sshProbeHook = func(context.Context) (*sshdState, error) {
		return &sshdState{Available: true, Installed: false}, nil
	}
	out := sshPost(h, h.SSHCardWeb, "/admin/server-config/ssh/card", url.Values{})
	if !strings.Contains(out, "data-ssh-state=\"gesperrt\"") || !strings.Contains(out, "sudo apt install openssh-server") {
		t.Errorf("sshd fehlt:\n%s", out)
	}
	rec := sshPost(h, h.SSHEnableWeb, "/admin/server-config/ssh/enable", sshEnableForm(nil))
	if strings.Contains(rec, "data-ssh-state=\"offen\"") {
		t.Error("ohne sshd freigeschaltet")
	}
}

func TestSSHEnableNeedsCheckbox(t *testing.T) {
	h, f, _, _ := sshTestHandler(t)
	form := sshEnableForm(nil)
	form.Del("enable")
	out := sshPost(h, h.SSHEnableWeb, "/admin/server-config/ssh/enable", form)
	if !strings.Contains(out, "Haken") || f.count("POST") != 0 {
		t.Errorf("ohne Haken geschaltet:\n%s", out)
	}
}

func TestSSHCheckShowsResults(t *testing.T) {
	h, _, _, _ := sshTestHandler(t)
	out := sshPost(h, h.SSHCheckWeb, "/admin/server-config/ssh/check", url.Values{"host": {"ssh.firma.de"}, "emails": {"a@firma.de"}})
	for _, w := range []string{"Ergebnis der Prüfung", "Kein DNS-Eintrag für ssh.firma.de", "Cloudflare Access antwortet mit der Anmeldeseite"} {
		if !strings.Contains(out, w) {
			t.Errorf("fehlt %q", w)
		}
	}
	h.sshReachHook = func(context.Context, string) sshReach { return sshReach{ResolveErr: "nicht gefunden"} }
	if out := sshPost(h, h.SSHCheckWeb, "/admin/server-config/ssh/check", url.Values{"emails": {"a@firma.de"}}); !strings.Contains(out, "Namensauflösung: nicht gefunden") {
		t.Errorf("Namensauflösung fehlt:\n%s", out)
	}
	if sv := h.sshLoad(context.Background()); sv.Host != "ssh.firma.de" || sv.Emails != "a@firma.de" {
		t.Errorf("Eingaben nicht gemerkt: %+v", sv)
	}
}

func TestSSHNoSecretsInOutput(t *testing.T) {
	h, f, n, _ := sshTestHandler(t)
	f.fail["PUT tunnel"] = true
	out := sshPost(h, h.SSHEnableWeb, "/admin/server-config/ssh/enable", sshEnableForm(nil))
	out += sshPost(h, h.SSHCardWeb, "/admin/server-config/ssh/card", url.Values{}) + n.all()
	for _, s := range []string{"geheim-token", "Bearer"} {
		if strings.Contains(out, s) {
			t.Errorf("Geheimnis in der Ausgabe: %q", s)
		}
	}
	for k, v := range h.memSettings.m {
		if strings.Contains(v, "geheim-token") {
			t.Errorf("Geheimnis gespeichert unter %s", k)
		}
	}
}

func TestSSHUnitChecks(t *testing.T) {
	if _, err := sshParseEmails("de", "kein-mail"); err == nil {
		t.Error("ungültige Adresse angenommen")
	}
	em, err := sshParseEmails("de", "A@x.de; b@x.de\nA@x.de")
	if err != nil || len(em) != 2 || em[0] != "a@x.de" {
		t.Errorf("Adressen: %v %v", em, err)
	}
	app := &cloudflare.AccessApp{ID: "1", Domain: "ssh.firma.de", Type: "self_hosted"}
	allow := func(rules ...cloudflare.AccessRule) cloudflare.AccessPolicy {
		return cloudflare.AccessPolicy{Name: "p", Decision: "allow", Include: rules}
	}
	cases := []struct {
		name string
		pol  []cloudflare.AccessPolicy
		host string
		ok   bool
	}{
		{"nur E-Mail", []cloudflare.AccessPolicy{allow(cloudflare.EmailRule("a@x.de"))}, "ssh.firma.de", true},
		{"jeder", []cloudflare.AccessPolicy{allow(cloudflare.AccessRule{"everyone": json.RawMessage(`{}`)})}, "ssh.firma.de", false},
		{"bypass", []cloudflare.AccessPolicy{allow(cloudflare.EmailRule("a@x.de")), {Name: "b", Decision: "bypass", Include: []cloudflare.AccessRule{{"everyone": json.RawMessage(`{}`)}}}}, "ssh.firma.de", false},
		{"keine Richtlinie", nil, "ssh.firma.de", false},
		{"falscher Name", []cloudflare.AccessPolicy{allow(cloudflare.EmailRule("a@x.de"))}, "andere.firma.de", false},
		{"leere Include", []cloudflare.AccessPolicy{allow()}, "ssh.firma.de", false},
	}
	for _, c := range cases {
		if ok, why := sshAccessCheck("de", app, c.pol, c.host); ok != c.ok {
			t.Errorf("%s: ok=%v (%s)", c.name, ok, why)
		}
	}
	if _, err := sshHostIn("de", "*.firma.de", "firma.de"); err == nil {
		t.Error("Platzhalter angenommen")
	}
	if _, err := sshHostIn("de", "firma.de", "firma.de"); err == nil {
		t.Error("Hauptname angenommen")
	}
	if h, err := sshHostIn("de", "SSH", "firma.de"); err != nil || h != "ssh.firma.de" {
		t.Errorf("Kurzname: %q %v", h, err)
	}
	if got := sshSessionFor(time.Hour); got != "1h" {
		t.Errorf("Sitzung 1h: %s", got)
	}
	if got := sshSessionFor(24 * time.Hour); got != "8h" {
		t.Errorf("Sitzung 24h: %s", got)
	}
	if got := sshSessionFor(0); got != "8h" {
		t.Errorf("Sitzung unbegrenzt: %s", got)
	}
}
