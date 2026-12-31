package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/users"
	"pdh/internal/inet"
)

const proxyTestPass = "geheim-4711-x"

func proxyWebEnv(t *testing.T) *inetWebFix {
	f := inetWebEnv(t)
	inner := f.h.netAgentHook
	f.h.netAgentHook = func(ctx context.Context, method, path string, body, out any) error {
		err := inner(ctx, method, path, body, out)
		if path == "/v1/internet/proxy/check" && err == nil {
			f.st.Draft = &inetProxyDraft{ID: "abc", Proxy: inetProxyState{URL: "http://proxy.example:3128", User: "ada", Direct: []string{".haus.example"}, Relay: true},
				Results: []inet.Result{{Key: "github", State: inet.StateOK}}}
			b, _ := json.Marshal(map[string]any{"draft": f.st.Draft})
			return json.Unmarshal(b, out)
		}
		return err
	}
	return f
}

func proxyForm() url.Values {
	return url.Values{"proxy_url": {"proxy.example:3128"}, "proxy_user": {"ada"}, "proxy_pass": {proxyTestPass}, "proxy_direct": {".haus.example"}}
}

func TestInternetProxyCheckAndApply(t *testing.T) {
	f := proxyWebEnv(t)
	f.st.HasDocker = true
	var told []string
	f.h.inetTellHook = func(s string) { told = append(told, s) }
	b := f.post(f.h.InternetProxyCheckWeb, proxyForm()).Body.String()
	if f.body["password"] != proxyTestPass || f.body["user"] != "ada" {
		t.Fatalf("Agent bekam %v", f.body)
	}
	for _, want := range []string{"noch nichts geändert", "http://proxy.example:3128", "mit Kennwort als „ada“", ".haus.example", `name="draft" value="abc"`, `name="docker"`, `name="reauth_password"`, "auf dem Weg zur Firewall lesbar", "Nimm https://", "In Ordnung"} {
		if !strings.Contains(b, want) {
			t.Errorf("Vorschau ohne %q", want)
		}
	}
	const apply = "POST /v1/internet/apply"
	f.pwOK = false
	w := f.post(f.h.InternetProxyApplyWeb, url.Values{"draft": {"abc"}})
	if f.called(apply) || w.Header().Get("X-PDH-Field") != "reauth_password" || !strings.Contains(w.Body.String(), `value="abc"`) {
		t.Error("falsches Kennwort: angewendet oder Vorschau weg")
	}
	f.pwOK = true
	if b := f.post(f.h.InternetProxyApplyWeb, url.Values{"draft": {"alt"}}).Body.String(); f.called(apply) || !strings.Contains(b, "gelten nicht mehr") {
		t.Error("fremde Kennung angenommen")
	}
	b2 := f.post(f.h.InternetProxyApplyWeb, url.Values{"draft": {"abc"}, "docker": {"1"}}).Body.String()
	if !f.called(apply) || f.body["action"] != "proxy_set" || f.body["draft"] != "abc" || f.body["docker"] != true || !strings.Contains(b2, "Die Änderung läuft") {
		t.Fatalf("Auftrag: %v", f.body)
	}
	if len(told) != 1 || !strings.Contains(told[0], "http://proxy.example:3128") || !strings.Contains(told[0], "mit Anmeldung") || strings.Contains(told[0], "ada") {
		t.Errorf("Nachricht: %q", told)
	}
	job, _ := json.Marshal(f.body)
	if s := b + b2 + strings.Join(told, "") + string(job); strings.Contains(s, proxyTestPass) {
		t.Error("Das Kennwort des Proxys steht in Antwort, Nachricht oder Auftrag")
	}
}

func TestInternetProxyRefusals(t *testing.T) {
	const check = "POST /v1/internet/proxy/check"
	for name, c := range map[string]struct {
		field, val, head, want string
	}{
		"leer":      {"proxy_url", "", "proxy_url", "Bitte die Proxy-Adresse eintragen"},
		"Anmeldung": {"proxy_url", "http://ada:" + proxyTestPass + "@proxy.example:3128", "proxy_url", "eigenen Felder"},
		"SOCKS":     {"proxy_url", "socks5://proxy.example:1080", "proxy_url", "SOCKS"},
		"Benutzer":  {"proxy_user", "a:b", "proxy_user", "Doppelpunkt"},
		"Ausnahme":  {"proxy_direct", "http://x", "proxy_direct", "unbrauchbar"},
	} {
		f := proxyWebEnv(t)
		v := proxyForm()
		v.Set(c.field, c.val)
		w := f.post(f.h.InternetProxyCheckWeb, v)
		if f.called(check) || w.Header().Get("X-PDH-Field") != c.head || !strings.Contains(w.Body.String(), c.want) || !strings.Contains(w.Body.String(), "<details open>") {
			t.Errorf("%s: Feld %q", name, w.Header().Get("X-PDH-Field"))
		}
		if name != "Anmeldung" && strings.Contains(w.Body.String(), proxyTestPass) {
			t.Errorf("%s: Kennwort in der Antwort", name)
		}
	}
	for name, prep := range map[string]func(*inetWebFix){
		"Verbund": func(f *inetWebFix) { f.st.Cluster, f.st.HA = true, &inet.ClusterView{Active: true, PeerID: "b"} },
		"Docker":  func(f *inetWebFix) { f.st.Docker = true },
		"von Hand": func(f *inetWebFix) {
			f.st.Found = []inetFoundProxy{{Where: "/etc/pdh/proxy.env", Addr: "alt.example:3128"}}
		},
		"wartet": func(f *inetWebFix) { f.st.State = &inetAgentState{ID: "x", Phase: "wait"} },
		"Agent":  func(f *inetWebFix) { f.fail["/v1/internet/status"] = errors.New("weg") },
	} {
		f := proxyWebEnv(t)
		f.pwOK = true
		prep(f)
		b := f.post(f.h.InternetProxyCheckWeb, proxyForm()).Body.String()
		f.post(f.h.InternetProxyApplyWeb, url.Values{"draft": {"abc"}})
		if f.called(check) || f.called("POST /v1/internet/apply") || !strings.Contains(b, `data-answer="err"`) || strings.Contains(b, `name="proxy_url"`) {
			t.Errorf("%s: nicht abgelehnt", name)
		}
	}
}

// Meldungen des Agenten zum Kennwort stehen am Kennwortfeld; die Warnung vor http:// steht schon dort, bevor jemand prüft.
func TestInternetProxyPasswordField(t *testing.T) {
	f := proxyWebEnv(t)
	if b := f.post(f.h.InternetPanelWeb, nil).Body.String(); !strings.Contains(b, "auf dem Weg zur Firewall lesbar, auch schon beim Prüfen. Nimm https://") {
		t.Error("Formular ohne Hinweis auf die unverschlüsselte Anmeldung")
	}
	for _, msg := range []string{"Bitte das Kennwort eintragen. Das gespeicherte gilt nur für die bisherige Adresse und den bisherigen Benutzer.", "Das gespeicherte Kennwort ist nicht lesbar. Bitte neu eintragen."} {
		f.fail["/v1/internet/proxy/check"] = errors.New(msg)
		w := f.post(f.h.InternetProxyCheckWeb, proxyForm())
		if w.Header().Get("X-PDH-Field") != "proxy_pass" || !strings.Contains(w.Body.String(), msg) {
			t.Errorf("%q: Feld %q", msg, w.Header().Get("X-PDH-Field"))
		}
	}
	f.fail["/v1/internet/proxy/check"] = errors.New("Diese Angaben sind schon eingetragen.")
	if w := f.post(f.h.InternetProxyCheckWeb, proxyForm()); w.Header().Get("X-PDH-Field") != "" {
		t.Error("andere Meldung am Kennwortfeld")
	}
}

// Auf einem Server, der die Verbindung nicht starten kann, nennt die Seite Grund und Stand.
func TestInternetProxyRestoredSaysWhy(t *testing.T) {
	f := proxyWebEnv(t)
	f.st.State = &inetAgentState{ID: "x", Phase: "restored", Changed: time.Now(), Msg: "Die Verbindung zum Proxy startet auf diesem Server nicht (z. B. in einem LXC-Container)."}
	if b := f.post(f.h.InternetPanelWeb, nil).Body.String(); !strings.Contains(b, "LXC-Container). Der vorige Stand gilt wieder.") {
		t.Error("Grund oder Stand fehlt")
	}
}

// „Update prüfen“ nennt den Proxy, wenn es an ihm liegt.
func TestUpdateProxyTrouble(t *testing.T) {
	f := proxyWebEnv(t)
	inner, state := f.h.netAgentHook, inet.StateProxyDown
	f.h.netAgentHook = func(ctx context.Context, method, path string, body, out any) error {
		if path == "/v1/internet/probe" {
			f.calls = append(f.calls, method+" "+path)
			b, _ := json.Marshal(map[string]any{"results": []inet.Result{{Key: "github", State: state, Proxy: true}}})
			return json.Unmarshal(b, out)
		}
		return inner(ctx, method, path, body, out)
	}
	if s := f.h.updateProxyTrouble(context.Background(), "de"); s != "" || f.called("POST /v1/internet/probe") {
		t.Errorf("ohne Proxy: %q", s)
	}
	f.st.Proxy = &inetProxyState{URL: "http://proxy.example:3128", ID: "7"}
	if s := f.h.updateProxyTrouble(context.Background(), "de"); !strings.HasPrefix(s, "Der Proxy ist nicht erreichbar (proxy.example:3128). ") {
		t.Errorf("%q", s)
	}
	state = inet.StateDown
	if s := f.h.updateProxyTrouble(context.Background(), "de"); s != "GitHub antwortet über den Proxy nicht (proxy.example:3128). Der Grund kann auch der Proxy selbst sein." {
		t.Errorf("%q", s)
	}
	if state = inet.StateOK; f.h.updateProxyTrouble(context.Background(), "de") != "" {
		t.Error("dem Proxy angelastet, obwohl GitHub über ihn antwortet")
	}
}

func TestInternetProxyRightsAndRemove(t *testing.T) {
	f := proxyWebEnv(t)
	f.pwOK = true
	f.h.inetTellHook = func(string) {}
	for name, fn := range map[string]http.HandlerFunc{"proxy-check": f.h.InternetProxyCheckWeb, "proxy-apply": f.h.InternetProxyApplyWeb, "proxy-remove": f.h.InternetProxyRemoveWeb} {
		if w := f.do(fn, http.MethodPost, users.RoleTechnician, proxyForm()); w.Code != http.StatusForbidden {
			t.Errorf("%s ohne Verwaltungsrolle: %d", name, w.Code)
		}
		if !slices.ContainsFunc(gateRules, func(g gateRule) bool { return g.perm == permServerConfig && g.re.MatchString(inetURL+"/"+name) }) {
			t.Errorf("keine Torregel für %s", name)
		}
	}
	if len(f.calls) != 0 {
		t.Errorf("Agent trotz fehlendem Recht gefragt: %v", f.calls)
	}
	f.post(f.h.InternetProxyRemoveWeb, nil)
	if f.called("POST /v1/internet/apply") {
		t.Error("entfernt, obwohl keiner eingetragen ist")
	}
	f.st.Proxy = &inetProxyState{URL: "http://proxy.example:3128", User: "ada", Relay: true, ID: "7"}
	b := f.post(f.h.InternetPanelWeb, nil).Body.String()
	for _, want := range []string{"Verbindung zum Proxy läuft nicht", "sudo pdh-internet aus", "nimmt er das Entfernen von selbst zurück", "Proxy entfernen", "Proxy ändern", `value="ada"`, "behält das eingetragene Kennwort"} {
		if !strings.Contains(b, want) {
			t.Errorf("Karte ohne %q", want)
		}
	}
	f.post(f.h.InternetProxyRemoveWeb, nil)
	if f.body["action"] != "proxy_off" {
		t.Errorf("%v", f.body)
	}
}

func TestInternetProxyWidgetAndStale(t *testing.T) {
	for want, st := range map[string]inetAgentStatus{
		"":                              {},
		"err Die Verbindung zum Proxy":  {Proxy: &inetProxyState{URL: "http://p.example:1", Relay: true}},
		"ok Proxy: http://p.example:1":  {Proxy: &inetProxyState{URL: "http://p.example:1", Relay: true, RelayUp: true}},
		"info Proxy am Server von Hand": {Found: []inetFoundProxy{{Where: "/x"}}},
		" ":                             {Found: []inetFoundProxy{{Where: "/etc/environment", Info: true}}},
	} {
		got := ""
		for _, l := range inetProxyLines("de", st) {
			got += l.Kind + " " + l.Text
		}
		if want = strings.TrimSpace(want); !strings.HasPrefix(got, want) || (want == "" && got != "") {
			t.Errorf("%q statt %q", got, want)
		}
	}
	p := inetLastProbe{At: time.Now()}
	if p.stale(inetAgentStatus{}) || !p.stale(inetAgentStatus{Proxy: &inetProxyState{ID: "7"}}) {
		t.Error("altes Prüfergebnis gilt nach dem Eintragen des Proxys weiter oder ohne Proxy nicht mehr")
	}
}

func TestInetPrivateNames(t *testing.T) {
	look := func(_ context.Context, _, n string) ([]netip.Addr, error) {
		return map[string][]netip.Addr{"cloud.example": {netip.MustParseAddr("10.1.1.1")}, "a.haus.example": {netip.MustParseAddr("192.168.1.2")}, "api.example": {netip.MustParseAddr("8.8.8.8")}}[n], nil
	}
	names := inetPrivateNames(context.Background(), []string{"cloud.example", "a.haus.example", "api.example", "weg.example"}, look)
	if strings.Join(names, " ") != "cloud.example a.haus.example" {
		t.Fatalf("%v", names)
	}
	if got := inetNotDirect(names, []string{".haus.example"}); strings.Join(got, " ") != "cloud.example" {
		t.Errorf("%v", got)
	}
}
