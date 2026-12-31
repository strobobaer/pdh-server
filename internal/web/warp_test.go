package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"pdh/internal/integrations/cloudflare"
)

// Zugang für Cloudflare-Geräte gegen ein nachgestelltes Cloudflare (sshFakeCF, um Geräteprüfung, wiederverwendbare Regeln und
// Konto-Einstellungen ergänzt). Es gibt keine echte Verbindung und keine Zugangsdaten.

type warpFake struct {
	*sshFakeCF
	posture  []cloudflare.PostureRule
	reusable []cloudflare.ReusablePolicy
	links    map[string][]string // Anwendung → Regeln
	idps     []map[string]string
	profile  map[string]any
	proxy    bool
	seats    int
	denied   string // Teil eines Wegs, den der Token nicht darf
	lastApp  map[string]any
	tokens   []cloudflare.ServiceToken
	secrets  map[string]string // Dienst-Token → jetziges Geheimnis
	oldUntil map[string]string
}

func (f *warpFake) serve(w http.ResponseWriter, r *http.Request, body []byte, ok func(any), deny func(int, string)) bool {
	if id, dns := strings.CutPrefix(r.URL.Path, "/zones/z1/dns_records/"); dns && r.Method == http.MethodPut {
		f.log("PUT dns")
		for i := range f.records {
			if f.records[i].ID == id {
				f.records[i] = cloudflare.Record{} // wie bei Cloudflare: Was fehlt, ist danach leer
				_ = json.Unmarshal(body, &f.records[i])
				f.records[i].ID = id
			}
		}
		ok(nil)
		return true
	}
	p, isPath := strings.CutPrefix(r.URL.Path, "/accounts/acc1")
	if !isPath {
		return false
	}
	if f.denied != "" && strings.Contains(p, f.denied) {
		deny(403, "Authentication error")
		return true
	}
	write := func(key string) bool {
		f.log(key)
		if f.fail[key] {
			deny(500, "gestört")
			return false
		}
		f.nextID++
		return true
	}
	id := p[strings.LastIndex(p, "/")+1:]
	switch {
	case strings.HasPrefix(p, "/access/service_tokens"):
		f.serveTokens(strings.TrimPrefix(p, "/access/service_tokens"), r.Method, body, ok, deny, write)
	case p == "/devices/posture" && r.Method == http.MethodGet:
		if f.fail["GET posture"] {
			deny(500, "gestört")
			return true
		}
		ok(f.posture)
	case p == "/devices/posture" && r.Method == http.MethodPost:
		if write("POST posture") {
			var x cloudflare.PostureRule
			_ = json.Unmarshal(body, &x)
			x.ID = "post" + strconv.Itoa(f.nextID)
			f.posture = append(f.posture, x)
			ok(x)
		}
	case strings.HasPrefix(p, "/devices/posture/") && r.Method == http.MethodDelete:
		if write("DELETE posture") {
			f.posture = slices.DeleteFunc(f.posture, func(x cloudflare.PostureRule) bool { return x.ID == id })
			ok(nil)
		}
	case p == "/devices/policy":
		ok(f.profile)
	case p == "/devices/settings":
		ok(map[string]any{"gateway_proxy_enabled": f.proxy})
	case p == "/access/identity_providers":
		ok(f.idps)
	case p == "/access/users":
		var us []map[string]bool
		for range f.seats {
			us = append(us, map[string]bool{"access_seat": true})
		}
		ok(append(us, map[string]bool{"access_seat": false}))
	case p == "/access/policies" && r.Method == http.MethodGet:
		out := slices.Clone(f.reusable)
		for i := range out {
			for _, l := range f.links {
				if slices.Contains(l, out[i].ID) {
					out[i].AppCount++
				}
			}
		}
		ok(out)
	case p == "/access/policies" && r.Method == http.MethodPost:
		if write("POST rule") {
			var x cloudflare.ReusablePolicy
			_ = json.Unmarshal(body, &x)
			x.ID = "rule" + strconv.Itoa(f.nextID)
			f.reusable = append(f.reusable, x)
			ok(x)
		}
	case strings.HasPrefix(p, "/access/policies/") && r.Method == http.MethodPut:
		if write("PUT rule") {
			for i := range f.reusable {
				if f.reusable[i].ID == id {
					f.reusable[i] = cloudflare.ReusablePolicy{}
					_ = json.Unmarshal(body, &f.reusable[i])
					f.reusable[i].ID = id
				}
			}
			ok(nil)
		}
	case strings.HasPrefix(p, "/access/policies/") && r.Method == http.MethodDelete:
		if write("DELETE rule") {
			for _, l := range f.links {
				if slices.Contains(l, id) {
					deny(400, "Regel wird noch benutzt")
					return true
				}
			}
			f.reusable = slices.DeleteFunc(f.reusable, func(x cloudflare.ReusablePolicy) bool { return x.ID == id })
			ok(nil)
		}
	case p == "/access/apps" && r.Method == http.MethodPost:
		if !write("POST app") {
			return true
		}
		var v struct {
			Name, Domain, Type string
			Policies           []struct{ ID string }
		}
		_ = json.Unmarshal(body, &v)
		_ = json.Unmarshal(body, &f.lastApp)
		a := cloudflare.AccessApp{ID: "app" + strconv.Itoa(f.nextID), Name: v.Name, Domain: v.Domain, Type: v.Type, SelfHostedDomains: []string{v.Domain}}
		if !f.noAUD {
			a.AUD = "aud-" + a.ID
		}
		for _, l := range v.Policies {
			f.links[a.ID] = append(f.links[a.ID], l.ID)
		}
		f.apps = append(f.apps, a)
		ok(a)
	case strings.HasPrefix(p, "/access/apps/") && !strings.HasSuffix(p, "/policies") && r.Method == http.MethodGet:
		i := slices.IndexFunc(f.apps, func(x cloudflare.AccessApp) bool { return x.ID == id })
		if i < 0 {
			deny(404, "unbekannt")
			return true
		}
		ok(f.apps[i])
	case strings.HasPrefix(p, "/access/apps/") && r.Method == http.MethodPut:
		if write("PUT app") {
			var v struct {
				Policies *[]struct{ ID string }
			}
			_ = json.Unmarshal(body, &v)
			if v.Policies != nil {
				f.links[id] = nil
				for _, l := range *v.Policies {
					f.links[id] = append(f.links[id], l.ID)
				}
			}
			ok(nil)
		}
	case strings.HasPrefix(p, "/access/apps/") && r.Method == http.MethodDelete:
		if !write("DELETE app") {
			return true
		}
		delete(f.links, id)
		f.apps = slices.DeleteFunc(f.apps, func(x cloudflare.AccessApp) bool { return x.ID == id })
		ok(nil)
	case strings.HasSuffix(p, "/policies") && r.Method == http.MethodGet:
		app := strings.TrimSuffix(strings.TrimPrefix(p, "/access/apps/"), "/policies")
		l, known := f.links[app]
		if !known {
			return false
		}
		if f.fail["GET policies"] {
			deny(500, "gestört")
			return true
		}
		var out []cloudflare.AccessPolicy
		for _, x := range f.reusable {
			if slices.Contains(l, x.ID) {
				out = append(out, x.AccessPolicy)
			}
		}
		ok(out)
	default:
		return false
	}
	return true
}

type warpLab struct {
	h      *Handler
	f      *warpFake
	mu     sync.Mutex
	state  warpState
	fail   error // Speicher gestört
	saves  []warpState
	people []warpPerson
	told   []string
	out    func(n int, c warpState) warpOutside // Probe von außen
	probes int
}

func (l *warpLab) now() warpState { l.mu.Lock(); defer l.mu.Unlock(); return l.state }
func (l *warpLab) set(fn func(c *warpState)) {
	l.mu.Lock()
	fn(&l.state)
	l.mu.Unlock()
	l.h.warpGateForget()
}
func (l *warpLab) say() string { l.mu.Lock(); defer l.mu.Unlock(); return strings.Join(l.told, "\n") }

func (l *warpLab) setPeople(mails ...string) {
	var ps []warpPerson
	for i, m := range mails {
		ps = append(ps, warpPerson{ID: "p" + strconv.Itoa(i), Name: "Person " + strconv.Itoa(i), Email: m, Now: m, Active: true})
	}
	l.mu.Lock()
	l.people = ps
	l.mu.Unlock()
	l.h.warpGateForget()
}

func newWarpLab(t *testing.T, deny ...string) *warpLab {
	t.Helper()
	h, f, _, _ := sshTestHandler(t, deny...)
	l := &warpLab{h: h, f: &warpFake{sshFakeCF: f, links: map[string][]string{}, proxy: true, seats: 3,
		idps:    []map[string]string{{"id": "idp1", "type": "onetimepin"}},
		profile: map[string]any{"service_mode_v2": map[string]string{"mode": "warp"}, "exclude": []map[string]string{{"address": "100.64.0.0/10"}}}}}
	f.extra = l.f.serve
	f.ingress = []cloudflare.Ingress{{Hostname: "pdh.firma.de", Service: "http://localhost:8090"}, {Service: "http_status:404"}}
	f.records = []cloudflare.Record{{ID: "fremd", Type: "CNAME", Name: "pdh.firma.de", Content: "tun1.cfargotunnel.com", Proxied: true}}
	h.warpStore = func(set *warpState) (warpState, error) {
		l.mu.Lock()
		defer l.mu.Unlock()
		if l.fail != nil {
			return warpState{}, l.fail
		}
		if set != nil {
			if set.Rev != l.state.Rev+1 {
				return warpState{}, errWarpMoved
			}
			raw, _ := json.Marshal(*set)
			l.state = warpState{}
			_ = json.Unmarshal(raw, &l.state)
			l.saves = append(l.saves, l.state)
		}
		return l.state, nil
	}
	h.warpPeopleHook = func() []warpPerson { l.mu.Lock(); defer l.mu.Unlock(); return slices.Clone(l.people) }
	h.warpOutHook = func(_ context.Context, c warpState) warpOutside {
		l.mu.Lock()
		l.probes++
		n, fn := l.probes, l.out
		l.mu.Unlock()
		if fn != nil {
			return fn(n, c)
		}
		return warpOutside{}
	}
	h.warpTell = func(_ context.Context, body string) { l.mu.Lock(); l.told = append(l.told, body); l.mu.Unlock() }
	h.warpShow = func(w http.ResponseWriter, d warpPageData) { _, _ = w.Write([]byte(renderArea5bContent(t, "warp", d))) }
	old := warpEvery
	warpEvery = time.Millisecond
	t.Cleanup(func() { h.warpMu.Lock(); h.warpMu.Unlock(); warpEvery = old })
	l.setPeople("a@firma.de", "b@firma.de")
	return l
}

func (l *warpLab) open(t *testing.T) error {
	t.Helper()
	err := l.h.warpOpenStart(context.Background(), "a1", "intern.firma.de", func() error { return nil })
	l.wait()
	return err
}

// wait: bis niemand mehr arbeitet.
func (l *warpLab) wait() {
	for l.h.warpStop.Load() > 0 {
		time.Sleep(time.Millisecond)
	}
	l.h.warpMu.Lock()
	l.h.warpMu.Unlock()
}

func (l *warpLab) release() error {
	return l.h.warpRelease(context.Background(), func() error { return nil })
}

// clean: Der Weg ins PDH ist weg, Fremdes unberührt, und nach „Namen freigeben“ ist vom Zugang nichts übrig.
func (l *warpLab) clean(t *testing.T) {
	t.Helper()
	f := l.f
	if len(f.records) != 1 || len(f.ingress) != 2 {
		t.Errorf("Weg steht noch: DNS %+v, Ziele %+v", f.records, f.ingress)
	}
	if err := l.release(); err != nil {
		t.Error("freigeben:", err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.apps)+len(f.reusable)+len(f.posture) != 0 || len(f.records) != 1 || f.records[0].ID != "fremd" || len(f.ingress) != 2 || f.ingress[0].Hostname != "pdh.firma.de" {
		t.Errorf("nicht sauber abgebaut: Anwendungen %+v, Regeln %+v, Prüfungen %+v, DNS %+v, Ziele %+v", f.apps, f.reusable, f.posture, f.records, f.ingress)
	}
}

func TestWarpOpenAndClose(t *testing.T) {
	l := newWarpLab(t)
	l.out = func(n int, c warpState) warpOutside {
		l.f.mu.Lock()
		defer l.f.mu.Unlock()
		if n == 1 && len(l.f.ingress) != 2 {
			t.Error("erste Probe erst nach dem Ziel im Tunnel")
		}
		if n == 1 {
			return warpOutside{Open: true, Err: "noch nicht verteilt"} // wird wiederholt
		}
		return warpOutside{}
	}
	if err := l.open(t); err != nil {
		t.Fatal(err)
	}
	c := l.now()
	if !c.Open() || c.Host != "intern.firma.de" || c.AUD == "" || !slices.Equal(c.Emails, []string{"a@firma.de", "b@firma.de"}) {
		t.Fatalf("nicht offen: %+v", c)
	}
	f := l.f
	if got := strings.Join(f.calls, ","); got != "POST posture,POST rule,POST app,POST dns,PUT tunnel" {
		t.Errorf("Reihenfolge: %s", got)
	}
	if p := f.reusable[0]; p.Decision != "allow" || len(p.Include) != 2 || len(p.Require) != 1 || p.Require[0].PostureOf() != f.posture[0].ID || f.posture[0].Type != "gateway" {
		t.Errorf("Regel: %+v, Prüfung %+v", p, f.posture)
	}
	if idps, _ := f.lastApp["allowed_idps"].([]any); len(idps) != 1 || idps[0] != "idp1" {
		t.Errorf("Anmeldung nicht auf Code per E-Mail beschränkt: %v", f.lastApp)
	}
	i := slices.IndexFunc(f.ingress, func(x cloudflare.Ingress) bool { return x.Hostname == "intern.firma.de" })
	if i < 0 || i == len(f.ingress)-1 || !f.ingress[i].Access().Required || !slices.Equal(f.ingress[i].Access().AudTag, []string{c.AUD}) || f.ingress[i].Access().TeamName != "firma" {
		t.Errorf("Ziel ohne Prüfung am Tunnel: %+v", f.ingress)
	}
	if strings.Contains(l.say(), "@") || !strings.Contains(l.say(), "intern.firma.de") {
		t.Errorf("Nachricht: %s", l.say())
	}

	f.calls = nil
	l.h.warpCloseStart(context.Background(), "")
	l.wait()
	if c := l.now(); c.Active() || !slices.Equal(c.OldAUD, []string{l.saves[len(l.saves)-2].AUD}) {
		t.Errorf("nicht aus: %+v", c)
	}
	if got := strings.Join(f.calls, ","); got != "PUT tunnel,DELETE dns" {
		t.Errorf("Reihenfolge beim Ausschalten: %s", got)
	}
	l.h.warpOnce(context.Background(), time.Now())
	if k := l.now().Kept; len(k) != 1 || len(f.apps) != 1 || len(f.reusable) != 1 || len(f.posture) != 1 || len(l.now().Rest) != 0 {
		t.Errorf("Schutz des Namens: %+v, Rest %v", k, l.now().Rest)
	}

	// Wieder einschalten benutzt Anwendung und Regel weiter; die Regel bekommt die heutigen Personen
	f.calls = nil
	l.setPeople("b@firma.de")
	if err := l.open(t); err != nil || !l.now().Open() || l.now().AUD != c.AUD || l.now().AppID != c.AppID || len(l.now().Kept) != 0 {
		t.Fatalf("wieder einschalten: %v %+v", err, l.now())
	}
	if got := strings.Join(f.calls, ","); got != "PUT rule,POST dns,PUT tunnel" || len(f.reusable[0].Include) != 1 {
		t.Errorf("beim Wiedereinschalten: %s, Regel %+v", got, f.reusable)
	}
	f.calls = nil
	l.h.warpCloseStart(context.Background(), "")
	l.wait()
	l.clean(t)
	if got := strings.Join(f.calls, ","); got != "PUT tunnel,DELETE dns,PUT app,DELETE rule,DELETE posture,DELETE app" {
		t.Errorf("Reihenfolge beim Freigeben: %s", got)
	}
}

// Beim Wiedereinschalten zählt nur, was eindeutig das Eigene ist; mehrere Namen teilen sich eine Geräteprüfung und gehen zusammen.
func TestWarpReopen(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(f *warpFake)
		want   string // "" = gelingt
	}{
		"Anwendung gelöscht":  {func(f *warpFake) { delete(f.links, f.apps[0].ID); f.apps = nil }, ""},
		"alles gelöscht":      {func(f *warpFake) { f.links = map[string][]string{}; f.apps, f.reusable, f.posture = nil, nil, nil }, ""},
		"Regel gelockert":     {func(f *warpFake) { f.reusable[0].Require = nil }, ""},
		"Anwendung erweitert": {func(f *warpFake) { f.apps[0].SelfHostedDomains = append(f.apps[0].SelfHostedDomains, "wiki.firma.de") }, "verändert"},
		"Regel gelöscht":      {func(f *warpFake) { f.links[f.apps[0].ID] = nil; f.reusable = nil }, "fehlt"},
		"Regel geteilt":       {func(f *warpFake) { f.links["fremd"] = []string{f.reusable[0].ID} }, "eindeutig"},
		"weitere Regel": {func(f *warpFake) {
			f.reusable = append(f.reusable, cloudflare.ReusablePolicy{AccessPolicy: cloudflare.AccessPolicy{ID: "r2", Name: "Service", Decision: "bypass"}})
			f.links[f.apps[0].ID] = append(f.links[f.apps[0].ID], "r2")
		}, "ohne Anmeldung"},
	} {
		t.Run(name, func(t *testing.T) {
			l := newWarpLab(t)
			if err := l.open(t); err != nil {
				t.Fatal(err)
			}
			l.h.warpCloseStart(context.Background(), "")
			l.wait()
			tc.change(l.f)
			apps := len(l.f.apps)
			_ = l.open(t)
			c := l.now()
			if tc.want == "" {
				if !c.Open() || len(l.f.apps) != 1 || len(l.f.reusable) != 1 || len(l.f.posture) != 1 || len(l.f.reusable[0].Require) != 1 {
					t.Errorf("%+v, Anwendungen %+v", c, l.f.apps)
				}
				l.h.warpCloseStart(context.Background(), "")
				l.wait()
				l.clean(t)
				return
			}
			if c.Active() || !strings.Contains(c.Err, tc.want) || len(l.f.apps) != apps || len(c.Kept) != 1 || len(l.f.ingress) != 2 || len(l.f.records) != 1 {
				t.Errorf("%+v, Anwendungen %+v", c, l.f.apps)
			}
		})
	}
	l := newWarpLab(t)
	for _, n := range []string{"intern", "mobil"} {
		if err := l.h.warpOpenStart(context.Background(), "a1", n, func() error { return nil }); err != nil {
			t.Fatal(err)
		}
		l.wait()
		l.h.warpCloseStart(context.Background(), "")
		l.wait()
	}
	l.h.warpOnce(context.Background(), time.Now())
	if c := l.now(); len(c.Kept) != 2 || len(l.f.apps) != 2 || len(l.f.posture) != 1 || len(c.Rest) != 0 {
		t.Errorf("zwei Namen: %+v", c)
	}
	l.clean(t)
}

// Der Eingang geht erst mit „offen“ auf: Bei allem, was vorher bei Cloudflare geschieht, ist er zu; beim Ausschalten zuerst.
func TestWarpGateOrder(t *testing.T) {
	l := newWarpLab(t)
	l.f.hook = func(key string) {
		if key != "GET apps" && l.now().Open() {
			t.Errorf("%s bei offenem Eingang", key)
		}
	}
	if err := l.open(t); err != nil || !l.now().Open() {
		t.Fatal(err, l.now())
	}
	l.h.warpCloseStart(context.Background(), "")
	l.wait()
	l.clean(t)
}

// Bricht ein Schritt ab, bleibt nichts stehen und nichts offen.
func TestWarpOpenFailures(t *testing.T) {
	for _, key := range []string{"POST posture", "POST rule", "POST app", "GET policies", "POST dns", "PUT tunnel"} {
		t.Run(key, func(t *testing.T) {
			l := newWarpLab(t)
			l.f.fail[key] = true
			_ = l.open(t)
			if c := l.now(); c.Open() || c.Err == "" {
				t.Fatalf("Stand: %+v", c)
			}
			l.f.fail[key] = false
			l.h.warpOnce(context.Background(), time.Now()) // „PUT tunnel“ scheitert auch beim Abbauen: der Lauf holt es nach
			if c := l.now(); c.Active() || c.Err == "" {
				t.Errorf("nicht aus: %+v", c)
			}
			l.clean(t)
		})
	}
	for name, out := range map[string]func(int, warpState) warpOutside{
		"erste Probe": func(int, warpState) warpOutside { return warpOutside{Open: true, Err: "Antwort ohne Anmeldung"} },
		"zweite Probe": func(n int, _ warpState) warpOutside {
			return map[bool]warpOutside{true: {}, false: {Open: true, Err: "Antwort ohne Anmeldung"}}[n == 1]
		},
	} {
		t.Run(name, func(t *testing.T) {
			l := newWarpLab(t)
			l.out = out
			_ = l.open(t)
			if c := l.now(); c.Active() || !strings.Contains(c.Err, "Antwort ohne Anmeldung") {
				t.Errorf("Stand: %+v", c)
			}
			if name == "erste Probe" && l.f.count("PUT tunnel") > 0 {
				t.Error("Ziel trotz gescheiterter Probe angelegt")
			}
			l.clean(t)
		})
	}
	t.Run("ohne Kennung", func(t *testing.T) {
		l := newWarpLab(t)
		l.f.noAUD = true
		_ = l.open(t)
		if l.now().Active() {
			t.Error(l.now())
		}
		l.clean(t)
	})
	t.Run("Regel anders als angelegt", func(t *testing.T) {
		l := newWarpLab(t)
		l.f.hook = func(key string) {
			if key == "POST app" {
				l.f.reusable[0].Require = nil
			}
		}
		_ = l.open(t)
		if c := l.now(); c.Active() || !strings.Contains(c.Err, "Gerät der Organisation") {
			t.Error(c)
		}
		l.clean(t)
	})
}

// Was dem Einschalten entgegensteht, legt gar nichts an.
func TestWarpOpenRefused(t *testing.T) {
	for name, tc := range map[string]struct {
		prep func(*warpLab)
		want string
	}{
		"Name im DNS": {func(l *warpLab) {
			l.f.records = append(l.f.records, cloudflare.Record{ID: "x", Type: "A", Name: "intern.firma.de"})
		}, "DNS-Eintrag"},
		"Name im Tunnel": {func(l *warpLab) {
			l.f.ingress = append([]cloudflare.Ingress{{Hostname: "intern.firma.de", Service: "http://localhost:1"}}, l.f.ingress...)
		}, "intern.firma.de"},
		"fremde App": {func(l *warpLab) {
			l.f.apps = []cloudflare.AccessApp{{ID: "f", Name: "Fremd", Domain: "intern.firma.de", Type: "self_hosted"}}
		}, "intern.firma.de"},
		"kein Code":    {func(l *warpLab) { l.f.idps = []map[string]string{{"id": "g", "type": "google"}} }, "One-time PIN"},
		"Recht fehlt":  {func(l *warpLab) { l.f.denied = "/devices/posture" }, "Zero Trust"},
		"Niemand":      {func(l *warpLab) { l.setPeople() }, "niemand"},
		"Rollentausch": {func(l *warpLab) { l.h.sshGiveUntil.Store(l.h.sshNow().Add(time.Minute).UnixNano()) }, "Rolle"},
	} {
		t.Run(name, func(t *testing.T) {
			l := newWarpLab(t)
			tc.prep(l)
			err := l.open(t)
			got := l.now().Err
			if err != nil {
				got = err.Error()
			}
			if l.now().Active() || !strings.Contains(got, tc.want) {
				t.Errorf("Stand %+v, Meldung %q", l.now(), got)
			}
			for _, k := range l.f.calls {
				if k != "GET apps" {
					t.Errorf("trotzdem geschrieben: %s", k)
				}
			}
		})
	}
	for _, in := range []string{"a.b", "*.firma.de", "firma.de", "intern.fremd.de", "x y"} {
		l := newWarpLab(t)
		if err := l.h.warpOpenStart(context.Background(), "a1", in, func() error { return nil }); err == nil {
			t.Errorf("Name %q angenommen", in)
		}
		l.wait()
	}
	l := newWarpLab(t)
	asked := errors.New("Kennwort falsch")
	if err := l.h.warpOpenStart(context.Background(), "a1", "intern", func() error { return asked }); !errors.Is(err, asked) || l.now().Active() || len(l.saves) > 0 {
		t.Errorf("ohne Bestätigung: %v %+v", err, l.now())
	}
}

// Eine vorhandene Geräteprüfung wird mitbenutzt und bleibt stehen.
func TestWarpUsesExistingPosture(t *testing.T) {
	l := newWarpLab(t)
	l.f.posture = []cloudflare.PostureRule{{ID: "warp1", Name: "WARP", Type: "warp"}, {ID: "gw1", Name: "Vorhanden", Type: "gateway"}}
	if err := l.open(t); err != nil || !l.now().Open() || l.now().PostureID != "gw1" || l.now().Posture {
		t.Fatal(err, l.now())
	}
	l.h.warpCloseStart(context.Background(), "")
	l.wait()
	if l.now().Active() || len(l.f.posture) != 2 {
		t.Errorf("fremde Geräteprüfung angefasst: %+v", l.f.posture)
	}
}

// Umbenanntes oder anderweitig Benutztes ist nicht mehr belegt eigen: melden, nicht löschen.
func TestWarpCloseLeavesUnclear(t *testing.T) {
	l := newWarpLab(t)
	if err := l.open(t); err != nil {
		t.Fatal(err)
	}
	l.f.mu.Lock()
	rule := l.f.reusable[0]
	l.f.apps = append(l.f.apps, cloudflare.AccessApp{ID: "fremd", Name: "Andere", Domain: "wiki.firma.de", Type: "self_hosted", Policies: []cloudflare.AccessPolicy{rule.AccessPolicy}})
	l.f.links["fremd"] = []string{rule.ID}
	l.f.mu.Unlock()
	l.h.warpCloseStart(context.Background(), "")
	l.wait()
	if err := l.release(); err != nil {
		t.Fatal(err)
	}
	c := l.now()
	if c.Active() || len(l.f.apps) != 1 || len(l.f.reusable) != 1 || len(l.f.posture) != 1 || len(c.Rest) != 2 {
		t.Errorf("Rest %v, Anwendungen %+v, Regeln %+v, Prüfungen %+v", c.Rest, l.f.apps, l.f.reusable, l.f.posture)
	}
	if len(l.f.ingress) != 2 || len(l.f.records) != 1 {
		t.Error("Weg ins PDH steht noch")
	}
}

// Ist Cloudflare beim Ausschalten gestört, ist der Eingang trotzdem zu; der Lauf räumt nach. Gemeldet wird einmal.
func TestWarpCloseRetries(t *testing.T) {
	for _, key := range []string{"PUT tunnel", "DELETE dns"} {
		t.Run(key, func(t *testing.T) {
			l := newWarpLab(t)
			if err := l.open(t); err != nil {
				t.Fatal(err)
			}
			l.f.fail[key] = true
			l.h.warpCloseStart(context.Background(), "")
			l.wait()
			l.h.warpOnce(context.Background(), time.Now())
			c := l.now()
			if c.Phase != warpClosing || c.CloseErr == "" || l.h.warpGateNow(context.Background()).Open {
				t.Fatalf("Stand: %+v", c)
			}
			if key != "PUT tunnel" && len(l.f.ingress) != 2 {
				t.Error("Ziel steht noch")
			}
			if n := strings.Count(l.say(), "noch nicht ganz abgebaut"); n != 1 {
				t.Errorf("%d Meldungen", n)
			}
			l.f.fail[key] = false
			l.h.warpOnce(context.Background(), time.Now())
			if l.now().Active() {
				t.Errorf("nicht nachgeholt: %+v", l.now())
			}
			l.clean(t)
		})
	}
}

// Scheitert das Freigeben, bleiben die Namen reserviert; noch einmal drücken holt es nach.
func TestWarpReleaseRetries(t *testing.T) {
	for _, key := range []string{"PUT app", "DELETE app", "DELETE rule", "DELETE posture", "GET posture"} {
		l := newWarpLab(t)
		if err := l.open(t); err != nil {
			t.Fatal(err)
		}
		l.h.warpCloseStart(context.Background(), "")
		l.wait()
		l.f.fail[key] = true
		err := l.release()
		if err == nil || len(l.now().Kept) != 1 || len(l.now().reserved()) != 1 || len(l.f.apps) != 1 { // die Anwendung geht zuletzt
			t.Errorf("%s: %v %+v %+v", key, err, l.now(), l.f.apps)
			continue
		}
		for what, there := range map[string]bool{"Anwendung": true, "Zugriffsregel": len(l.f.reusable) == 1, "Geräteprüfung": len(l.f.posture) == 1} {
			if key != "GET posture" && strings.Contains(err.Error(), what+" „") != there {
				t.Errorf("%s: Meldung zu %s (steht noch: %v): %v", key, what, there, err)
			}
		}
		if key == "GET posture" && (l.f.count("PUT app")+l.f.count("DELETE app")+l.f.count("DELETE rule") != 0 || l.now().Kept[0].Cut) {
			t.Error("gelöscht, bevor alles gelesen war")
		}
		l.f.fail[key] = false
		l.clean(t)
	}
}

// Lässt sich nach dem Entfernen nicht speichern, sagt die Meldung, dass bei Cloudflare nichts mehr davon steht.
func TestWarpReleaseNotSaved(t *testing.T) {
	l := newWarpLab(t)
	if err := l.open(t); err != nil {
		t.Fatal(err)
	}
	l.h.warpCloseStart(context.Background(), "")
	l.wait()
	l.f.hook = func(key string) {
		if key == "DELETE app" {
			l.mu.Lock()
			l.fail = errors.New("Datenbank weg")
			l.mu.Unlock()
		}
	}
	err := l.release()
	l.f.hook = nil
	l.mu.Lock()
	l.fail = nil
	l.mu.Unlock()
	if err == nil || !strings.Contains(err.Error(), "nichts mehr") || len(l.now().reserved()) != 1 || len(l.now().Kept) != 1 || !l.now().Kept[0].Cut {
		t.Errorf("%v %+v", err, l.now())
	}
	l.clean(t)
}

func TestWarpStopWhileOpening(t *testing.T) {
	l := newWarpLab(t)
	l.out = func(int, warpState) warpOutside {
		if l.h.warpStop.Load() == 0 {
			l.h.warpCloseStart(context.Background(), "")
		}
		return warpOutside{Err: "noch nicht"}
	}
	_ = l.open(t)
	l.wait()
	if l.now().Active() {
		t.Errorf("Stand: %+v", l.now())
	}
	l.clean(t)
}

// „oeffnet“ ohne Bearbeiter (Neustart, Rollentausch) wird abgebaut, nie fortgesetzt – auch wenn die Kennungen nie gespeichert wurden.
func TestWarpOrphanOpening(t *testing.T) {
	l := newWarpLab(t)
	if err := l.open(t); err != nil {
		t.Fatal(err)
	}
	l.set(func(c *warpState) { c.Phase, c.AppID, c.PolicyID, c.PostureID = warpOpening, "", "", "" })
	l.h.warpOnce(context.Background(), time.Now())
	if c := l.now(); c.Active() || !strings.Contains(c.Err, "unterbrochen") {
		t.Errorf("Stand: %+v", c)
	}
	l.clean(t)
}

// Gelockerter Schutz schließt; nur geänderte Personen werden gemeldet; nicht lesbar lässt den Eingang nach einer Viertelstunde ruhen.
func TestWarpRuleWatch(t *testing.T) {
	everyone := cloudflare.AccessRule{"everyone": json.RawMessage(`{}`)}
	for name, change := range map[string]func(f *warpFake){
		"jeder":         func(f *warpFake) { f.reusable[0].Include = append(f.reusable[0].Include, everyone) },
		"ohne Gerät":    func(f *warpFake) { f.reusable[0].Require = nil },
		"anderes Gerät": func(f *warpFake) { f.reusable[0].Require = []cloudflare.AccessRule{cloudflare.PostureUse("anders")} },
		"bypass":        func(f *warpFake) { f.reusable[0].Decision = "bypass" },
		"zweite Regel": func(f *warpFake) {
			f.reusable = append(f.reusable, cloudflare.ReusablePolicy{AccessPolicy: cloudflare.AccessPolicy{ID: "r2", Name: "Service", Decision: "non_identity"}})
			f.links[f.apps[0].ID] = append(f.links[f.apps[0].ID], "r2")
		},
		"Anwendung weg":    func(f *warpFake) { f.apps = nil },
		"weiterer Name":    func(f *warpFake) { f.apps[0].SelfHostedDomains = append(f.apps[0].SelfHostedDomains, "x.firma.de") },
		"nur ein Pfad":     func(f *warpFake) { f.apps[0].Domain = "intern.firma.de/login" },
		"Prüfung weg":      func(f *warpFake) { f.posture = nil },
		"Prüfung Art warp": func(f *warpFake) { f.posture[0].Type = "warp" },
		"Tunnel ohne Prüfung": func(f *warpFake) {
			i := slices.IndexFunc(f.ingress, func(x cloudflare.Ingress) bool { return x.Hostname == "intern.firma.de" })
			f.ingress[i].OriginRequest = nil
		},
		"Anwendung davor": func(f *warpFake) {
			f.apps = append(f.apps, cloudflare.AccessApp{ID: "b", Name: "Bypass", Domain: "intern.firma.de/api", Type: "self_hosted"})
		},
	} {
		t.Run(name, func(t *testing.T) {
			l := newWarpLab(t)
			if err := l.open(t); err != nil {
				t.Fatal(err)
			}
			l.f.mu.Lock()
			change(l.f)
			l.f.mu.Unlock()
			l.h.warpOnce(context.Background(), time.Now().Add(6*time.Minute))
			if l.now().Open() || !strings.Contains(l.say(), "geschlossen") {
				t.Errorf("bleibt offen: %+v", l.now())
			}
		})
	}
	t.Run("Personen geändert", func(t *testing.T) {
		l := newWarpLab(t)
		if err := l.open(t); err != nil {
			t.Fatal(err)
		}
		l.f.reusable[0].Include = append(l.f.reusable[0].Include, cloudflare.EmailRule("fremd@firma.de"))
		for i := range 3 {
			l.h.warpOnce(context.Background(), time.Now().Add(time.Duration(i+1)*6*time.Minute))
		}
		if c := l.now(); !c.Open() || c.RuleNote == "" || strings.Count(l.say(), "Regel neu schreiben") != 1 || l.f.count("PUT rule") != 0 {
			t.Errorf("Stand: %+v\n%s", c, l.say())
		}
		if v := l.h.warpGateNow(context.Background()); slices.Contains(v.Emails, "fremd@firma.de") {
			t.Error("Fremde Adresse kommt ins PDH")
		}
		if err := l.h.warpRewrite(context.Background()); err != nil || len(l.f.reusable[0].Include) != 2 || l.now().RuleNote != "" {
			t.Errorf("neu schreiben: %v %+v", err, l.f.reusable)
		}
	})
	t.Run("nicht lesbar", func(t *testing.T) {
		l := newWarpLab(t)
		if err := l.open(t); err != nil {
			t.Fatal(err)
		}
		l.f.fail["GET posture"] = true
		l.h.warpOnce(context.Background(), time.Now().Add(6*time.Minute))
		if c := l.now(); !c.Open() || c.RuleErr == "" || c.Resting(time.Now().Add(14*time.Minute)) || !c.Resting(time.Now().Add(15*time.Minute)) {
			t.Errorf("Stand: %+v", c)
		}
		l.set(func(c *warpState) { c.RuleAt = time.Now().Add(-3 * time.Hour) })
		if l.h.warpGateNow(context.Background()).Open {
			t.Error("Eingang offen, obwohl die Regel lange nicht lesbar ist")
		}
	})
}

// Der Lauf nimmt heraus, wer nicht mehr zugelassen ist, und fügt nie jemanden hinzu.
func TestWarpNarrowsOnly(t *testing.T) {
	l := newWarpLab(t)
	if err := l.open(t); err != nil {
		t.Fatal(err)
	}
	l.setPeople("b@firma.de", "neu@firma.de")
	l.h.warpOnce(context.Background(), time.Now())
	if in := l.f.reusable[0].Include; len(in) != 1 || in[0].EmailOf() != "b@firma.de" || len(l.f.reusable[0].Require) != 1 {
		t.Errorf("Regel: %+v", l.f.reusable[0])
	}
	l.setPeople("neu@firma.de")
	l.h.warpOnce(context.Background(), time.Now())
	if l.now().Active() {
		t.Error("offen, obwohl in der Regel niemand Zugelassenes mehr steht")
	}
	l.clean(t)

	l = newWarpLab(t)
	if err := l.open(t); err != nil {
		t.Fatal(err)
	}
	l.setPeople()
	l.h.warpOnce(context.Background(), time.Now())
	if c := l.now(); c.Active() || !strings.Contains(c.ClosedWhy, "niemand") {
		t.Errorf("Stand: %+v", c)
	}
	l.clean(t)
}

func TestWarpPeopleOK(t *testing.T) {
	ps := []warpPerson{{Email: "a@x.de", Now: "a@x.de", Active: true}, {Email: "b@x.de", Now: "c@x.de", Active: true}, {Email: "d@x.de", Now: "d@x.de"}, {Active: true}, {Email: "a@x.de", Now: "a@x.de", Active: true}}
	if got := warpEmails(ps); !slices.Equal(got, []string{"a@x.de"}) {
		t.Error(got)
	}
}

func TestWarpProbeCloses(t *testing.T) {
	l := newWarpLab(t)
	if err := l.open(t); err != nil {
		t.Fatal(err)
	}
	l.out = func(int, warpState) warpOutside { return warpOutside{Err: "keine Antwort"} }
	for i := range 4 {
		l.h.warpOnce(context.Background(), time.Now().Add(7*time.Hour+time.Duration(i)*11*time.Minute))
	}
	if c := l.now(); !c.Open() || c.CheckBad != 4 || strings.Count(l.say(), "Probe von außen gelingt nicht") != 1 {
		t.Errorf("Stand: %+v\n%s", c, l.say())
	}
	l.out = func(int, warpState) warpOutside { return warpOutside{Open: true, Err: "Antwort ohne Anmeldung"} }
	l.h.warpOnce(context.Background(), time.Now().Add(9*time.Hour))
	if l.now().Active() {
		t.Error("offen, obwohl ohne Anmeldung eine Antwort kam")
	}
	l.clean(t)
}

// Reste werden nur gemeldet; Teile eines zweiten PDH mit eigenem Tunnel gehen dieses nichts an.
func TestWarpRests(t *testing.T) {
	l := newWarpLab(t)
	if err := l.open(t); err != nil {
		t.Fatal(err)
	}
	f := l.f
	f.mu.Lock()
	f.apps = append(f.apps, cloudflare.AccessApp{ID: "alt", Name: "PDH: WARP alt.firma.de · 0011", Domain: "alt.firma.de", Type: "self_hosted"},
		cloudflare.AccessApp{ID: "zwei", Name: "PDH: WARP zwei.firma.de · 0022", Domain: "zwei.firma.de", Type: "self_hosted"})
	f.records = append(f.records, cloudflare.Record{ID: "z", Type: "CNAME", Name: "zwei.firma.de", Content: "tun2.cfargotunnel.com", Comment: "PDH: WARP · 0022"})
	n := len(f.calls)
	f.mu.Unlock()
	for i := range 2 {
		l.h.warpOnce(context.Background(), time.Now().Add(time.Duration(i)*25*time.Hour))
	}
	if c := l.now(); !c.Open() || len(c.Rest) != 1 || !strings.Contains(c.Rest[0], "alt.firma.de") || strings.Count(l.say(), "löscht es nicht") != 1 {
		t.Errorf("Rest: %v\n%s", c.Rest, l.say())
	}
	if len(f.calls) != n {
		t.Errorf("etwas geändert: %v", f.calls[n:])
	}
}

// Rollentausch: Der Zugang hält ihn nicht auf, und der Lauf rührt nichts an.
func TestWarpRoleSwap(t *testing.T) {
	l := newWarpLab(t)
	if err := l.open(t); err != nil {
		t.Fatal(err)
	}
	l.h.sshGiveUntil.Store(l.h.sshNow().Add(time.Minute).UnixNano())
	l.f.mu.Lock() // Cloudflare antwortet nicht
	done := make(chan struct{})
	go func() { l.h.warpOnce(context.Background(), time.Now().Add(7*time.Hour)); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Error("der Lauf wartet beim Abgeben der Rolle auf Cloudflare")
	}
	l.f.mu.Unlock()
	<-done
	if !l.now().Open() {
		t.Error("beim Rollentausch geschlossen")
	}
}

// Die allgemeine Pflege des Tunnels lässt den Namen in Ruhe; das Zurückspielen eines alten Standes belebt und entfernt nichts.
func TestWarpGuardsTunnel(t *testing.T) {
	l := newWarpLab(t)
	if err := l.open(t); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if l.h.warpGuard(ctx, "intern.firma.de", "") == nil || l.h.warpGuard(ctx, "neu.firma.de", "Intern.Firma.de") == nil || l.h.warpGuard(ctx, "pdh.firma.de", "") != nil {
		t.Error("Schutz des Namens")
	}
	l.mu.Lock()
	l.fail = errors.New("Datenbank weg")
	l.mu.Unlock()
	if l.h.warpGuard(ctx, "pdh.firma.de", "") == nil {
		t.Error("nicht lesbarer Stand gilt als frei")
	}
	l.mu.Lock()
	l.fail = nil
	l.mu.Unlock()
	raw, _ := json.Marshal(l.now())
	own := slices.Clone(l.f.ingress)
	base := []cloudflare.Ingress{{Hostname: "pdh.firma.de", Service: "http://localhost:8090"}, {Service: "http_status:404"}}
	has := func(xs []cloudflare.Ingress) bool {
		return slices.ContainsFunc(xs, func(x cloudflare.Ingress) bool { return x.Hostname == "intern.firma.de" })
	}
	if !has(cfRestoreKeepSSH(base, own, warpIngressOf(string(raw)))) {
		t.Error("offenes Ziel beim Zurückspielen verloren")
	}
	if has(cfRestoreKeepSSH(own, base, warpIngressOf(string(raw)))) {
		t.Error("altes Ziel beim Zurückspielen wiederbelebt")
	}
}

func TestWarpChecks(t *testing.T) {
	l := newWarpLab(t)
	get := func() map[string]string {
		if err := l.h.warpCheckNow(context.Background()); err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, c := range l.now().List {
			if c.Text("de") == "" {
				t.Errorf("ohne Text: %+v", c)
			}
			out[c.Key] = c.State
		}
		return out
	}
	want := func(got map[string]string, kv ...string) {
		t.Helper()
		for i := 0; i < len(kv); i += 2 {
			if got[kv[i]] != kv[i+1] {
				t.Errorf("%s: %q statt %q", kv[i], got[kv[i]], kv[i+1])
			}
		}
	}
	want(get(), "code", "ok", "proxy", "ok", "mode", "ok", "split", "ok", "tailnet", "ok", "enroll", "err", "seats", "ok")
	l.f.idps, l.f.proxy, l.f.seats = nil, false, 41
	l.f.profile = map[string]any{"service_mode_v2": map[string]string{"mode": "1dot1"}, "exclude": []map[string]string{{"host": "*.firma.de"}}}
	l.f.apps = []cloudflare.AccessApp{{ID: "w", Type: "warp"}}
	l.f.links["w"] = []string{"r"}
	l.f.reusable = []cloudflare.ReusablePolicy{{AccessPolicy: cloudflare.AccessPolicy{ID: "r", Decision: "allow", Include: []cloudflare.AccessRule{{"everyone": json.RawMessage(`{}`)}}}}}
	want(get(), "code", "err", "proxy", "err", "mode", "err", "split", "err", "tailnet", "warn", "enroll", "warn", "seats", "warn")
	l.f.profile = map[string]any{"include": []map[string]string{{"host": "intern.firma.de"}}}
	want(get(), "split", "ok", "tailnet", "ok", "mode", "ok")
	l.f.denied = "/devices/"
	want(get(), "proxy", "unknown", "mode", "unknown")
	for k := range warpCheckTexts {
		if key, state, _ := strings.Cut(k, "."); key == "" || !slices.Contains([]string{"ok", "warn", "err", "unknown"}, state) {
			t.Errorf("Schlüssel %q", k)
		}
	}
}

// ── Seite und Rechte ──────────────────────────────────────────────────────

func warpAct(l *warpLab, act string, form url.Values) string {
	return warpSend(l, l.h.WarpActWeb, warpPath+"/"+act, form)
}

// warpSend: Anfrage der Person mit gültigem Kennwort „richtig“.
func warpSend(l *warpLab, fn http.HandlerFunc, path string, form url.Values) string {
	rec := httptest.NewRecorder()
	r := mwReq(path, form)
	u := *getUser(r)
	u.PasswordHash = authTestHash("richtig")
	fn(rec, withUserCtx(r, &u))
	return rec.Body.String()
}

func TestWarpPageAndRights(t *testing.T) {
	l := newWarpLab(t)
	page := func() string { return warpSend(l, l.h.WarpPage, warpPath, nil) }
	if out := page(); !strings.Contains(out, "ausgeschaltet") || !strings.Contains(out, `action="`+warpPath+`/einschalten"`) || !strings.Contains(out, "intern.firma.de") {
		t.Errorf("Seite aus:\n%s", out)
	}
	if out := warpAct(l, "einschalten", url.Values{"host": {"intern"}, "password": {"falsch"}}); !strings.Contains(out, "Das Kennwort stimmt nicht.") || l.now().Active() {
		t.Error("falsches Kennwort angenommen")
	}
	_ = warpAct(l, "einschalten", url.Values{"host": {"intern"}, "password": {"richtig"}})
	l.wait()
	if !l.now().Open() {
		t.Fatalf("nicht offen: %+v", l.now())
	}
	if out := page(); !strings.Contains(out, "eingeschaltet") || !strings.Contains(out, "https://intern.firma.de") || !strings.Contains(out, "a@firma.de") || !strings.Contains(out, "/ausschalten") {
		t.Errorf("Seite offen:\n%s", out)
	}
	_ = warpAct(l, "ausschalten", nil)
	l.wait()
	if l.now().Active() {
		t.Error("nicht aus")
	}

	for _, d := range []string{permWarp, permCloudflare} {
		l := newWarpLab(t, d)
		if out := warpSend(l, l.h.WarpPage, warpPath, nil); strings.Contains(out, "a@firma.de") || strings.Contains(out, "/einschalten") || !strings.Contains(out, "Prüfliste") {
			t.Errorf("ohne %s: Personen oder Schalter sichtbar", d)
		}
		for _, act := range []string{"einschalten", "pruefen", "regel", "person", "entfernen", "plaetze"} {
			if out := warpAct(l, act, url.Values{"host": {"intern"}, "password": {"richtig"}}); !strings.Contains(out, "keine berechtigung") {
				t.Errorf("ohne %s: %s erlaubt", d, act)
			}
		}
		if out := warpAct(l, "ausschalten", nil); strings.Contains(out, "keine berechtigung") != (d == permWarp) {
			t.Errorf("ohne %s: ausschalten: %s", d, out)
		}
		l.wait()
	}
	l = newWarpLab(t, permNetwork)
	if out := warpSend(l, l.h.WarpPage, warpPath, nil); !strings.Contains(out, "keine berechtigung") {
		t.Error("ohne „Netzwerk“ sichtbar")
	}
}

func TestWarpStat(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		c   warpState
		val string
		bad bool
	}{
		{warpState{}, "aus", false},
		{warpState{Phase: warpOpen, RuleAt: now, Seats: 3}, "an", false},
		{warpState{Phase: warpOpen, RuleAt: now, Seats: 49}, "an", true},
		{warpState{Phase: warpOpen, RuleAt: now.Add(-3 * time.Hour)}, "ruht", true},
		{warpState{Phase: warpClosing}, "wird abgebaut", true},
	} {
		if d := warpStat("de", tc.c, 2, 50, now); d.Value != tc.val || (d.Warn || d.Alert) != tc.bad {
			t.Errorf("%+v: %+v", tc.c, d)
		}
	}
}
