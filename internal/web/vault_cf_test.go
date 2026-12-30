package web

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"pdh/internal/integrations/cloudflare"
)

// Zugang zum Kennwort-Tresor über Cloudflare: Cloudflare und Update-Agent sind Attrappen, der Stand liegt im Speicher.

const vcHost = "tresor.firma.de"

type vcEnv struct {
	h   *Handler
	f   *sshFakeCF
	now time.Time

	mu       sync.Mutex
	st       vaultStatus // wie der Agent sie meldet
	order    []string    // Reihenfolge: Agent und Cloudflare
	agentOff bool        // der Agent schließt nicht
	saved    vaultCF
	saveErr  error
	told     []string
	out      vaultOutside
	outN     int
}

func (e *vcEnv) add(s string) { e.mu.Lock(); e.order = append(e.order, s); e.mu.Unlock() }

func (e *vcEnv) cf() vaultCF { e.mu.Lock(); defer e.mu.Unlock(); return e.saved }

func (e *vcEnv) set(fn func(*vcEnv)) { e.mu.Lock(); fn(e); e.mu.Unlock() }

func vcNew(t *testing.T) *vcEnv {
	t.Helper()
	h, f, _, _ := sshTestHandler(t)
	e := &vcEnv{h: h, f: f, now: time.Now()}
	e.st.Installed, e.st.Running, e.st.State.Live, e.st.State.Name = true, true, true, vcHost
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		e.mu.Lock()
		defer e.mu.Unlock()
		switch r.URL.Path {
		case "/v1/vault/tunnel/open":
			e.order = append(e.order, "Agent auf")
			e.st.Tunnel = 8300
		case "/v1/vault/tunnel/close":
			e.order = append(e.order, "Agent zu")
			if e.agentOff {
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "Ein anderer Auftrag läuft"})
				return
			}
			e.st.Tunnel = 0
		case "/v1/vault/status":
			b, _ := json.Marshal(e.st)
			m := map[string]any{}
			_ = json.Unmarshal(b, &m)
			m["ok"] = true
			_ = json.NewEncoder(w).Encode(m)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	}))
	t.Cleanup(srv.Close)
	h.updateAgentURL, h.updateAgentToken = srv.URL, "tok"
	f.hook = e.add
	h.vaultCFStore = func(set *vaultCF) (vaultCF, error) {
		e.mu.Lock()
		defer e.mu.Unlock()
		if set != nil {
			if e.saveErr != nil {
				return e.saved, e.saveErr
			}
			e.saved = *set
		}
		return e.saved, nil
	}
	h.vaultCFTell = func(_ context.Context, b string) { e.mu.Lock(); e.told = append(e.told, b); e.mu.Unlock() }
	h.vaultCFOutHook = func(context.Context, string) vaultOutside { e.mu.Lock(); defer e.mu.Unlock(); e.outN++; return e.out }
	oldW, oldS, oldE := vaultCFAgentWait, vaultCFAgentStep, vaultCFEvery
	vaultCFAgentWait, vaultCFAgentStep, vaultCFEvery = 300*time.Millisecond, 5*time.Millisecond, time.Millisecond
	t.Cleanup(func() { vaultCFAgentWait, vaultCFAgentStep, vaultCFEvery = oldW, oldS, oldE })
	f.ingress = []cloudflare.Ingress{{Hostname: "pdh.firma.de", Service: "http://localhost:8090"}, {Service: "http_status:404"}}
	f.records = []cloudflare.Record{{ID: "p", Type: "CNAME", Name: "pdh.firma.de", Content: "tun1" + cfTunnelSuffix, Proxied: true}}
	return e
}

func (e *vcEnv) open(t *testing.T, bind string) {
	t.Helper()
	e.h.vaultCFOpenRun(context.Background(), vaultCF{Phase: vaultCFOpening, Host: vcHost, By: "a1", At: e.now, Binding: bind, Swept: bind})
	if c := e.cf(); !c.Open() {
		t.Fatalf("nicht offen: %+v", c)
	}
	e.set(func(e *vcEnv) { e.order, e.told = nil, nil })
}

// closed: überall zu, Fremdes unberührt.
func (e *vcEnv) closed(t *testing.T, what string) {
	t.Helper()
	c := e.cf()
	e.f.mu.Lock()
	defer e.f.mu.Unlock()
	if c.Active() || c.Ingress || c.DNS || c.Rule || e.st.Tunnel != 0 || len(e.f.ingress) != 2 || len(e.f.records) != 1 {
		t.Errorf("%s: nicht ganz zu: %+v, Eingang %d, %v, %v", what, c, e.st.Tunnel, e.f.ingress, e.f.records)
	}
	if slices.ContainsFunc(e.f.rules, func(x cloudflare.CustomRule) bool { return strings.HasPrefix(x.Description, vaultCFRule) }) {
		t.Errorf("%s: Sperrregel steht noch", what)
	}
}

func TestVaultCFOpenClose(t *testing.T) {
	e := vcNew(t)
	e.f.rules = []cloudflare.CustomRule{{ID: "fremd", Description: "meine", Action: "block", Expression: "ip.src eq 1.2.3.4"}}
	e.h.vaultCFOpenRun(context.Background(), vaultCF{Phase: vaultCFOpening, Host: vcHost, At: e.now})
	c := e.cf()
	if !c.Open() || c.Port != 8300 || !c.Ingress || !c.DNS || !c.Rule || c.CheckAt.IsZero() || len(e.told) != 1 {
		t.Fatalf("offen: %+v %v", c, e.told)
	}
	if want := []string{"Agent auf", "POST rule", "PUT tunnel", "POST dns"}; !slices.Equal(e.order, want) {
		t.Errorf("Reihenfolge beim Öffnen: %v", e.order)
	}
	i := slices.IndexFunc(e.f.ingress, func(x cloudflare.Ingress) bool { return x.Hostname == vcHost })
	if i < 0 || e.f.ingress[i].Service != "http://127.0.0.1:8300" || !strings.Contains(string(e.f.ingress[i].OriginRequest), vcHost) || e.f.ingress[len(e.f.ingress)-1].Hostname != "" {
		t.Errorf("Ziel im Tunnel: %v", e.f.ingress)
	}
	if r := e.f.records[1]; r.Name != vcHost || !r.Proxied || r.Comment != vaultCFComment || r.Content != "tun1"+cfTunnelSuffix {
		t.Errorf("DNS: %+v", r)
	}
	if x := e.f.rules[1]; x.Action != "block" || !strings.Contains(x.Expression, `"/admin"`) || !strings.Contains(x.Expression, `"/api/public"`) || !strings.Contains(x.Expression, vcHost) {
		t.Errorf("Sperrregel: %+v", x)
	}
	e.set(func(e *vcEnv) { e.order, e.told = nil, nil })
	if err := e.h.vaultCFClose(context.Background(), &c, ""); err != nil {
		t.Fatal(err)
	}
	e.closed(t, "von Hand")
	if want := []string{"Agent zu", "PUT tunnel", "DELETE dns", "DELETE rule"}; !slices.Equal(e.order, want) {
		t.Errorf("Reihenfolge beim Schließen: %v", e.order)
	}
	if len(e.f.rules) != 1 || len(e.told) != 0 {
		t.Errorf("fremde Regel weg oder unnötige Nachricht: %v %v", e.f.rules, e.told)
	}
}

// Jeder Fehler beim Öffnen lässt nichts offen.
func TestVaultCFOpenFails(t *testing.T) {
	for _, c := range []struct {
		name, want string
		prep       func(e *vcEnv)
	}{
		{"fremder DNS-Eintrag", "schon einen Eintrag", func(e *vcEnv) {
			e.f.records[0] = cloudflare.Record{ID: "x", Type: "A", Name: vcHost, Content: "203.0.113.5"}
		}},
		{"fremdes Ziel", "schon ein Ziel", func(e *vcEnv) { e.f.ingress[0].Hostname = vcHost }},
		{"Tunnel", "tunnel kaputt", func(e *vcEnv) {
			e.f.fail["PUT tunnel"] = true
			e.f.hook = func(k string) {
				if e.add(k); k == "PUT tunnel" && e.f.count2("PUT tunnel") > 1 {
					e.f.fail["PUT tunnel"] = false
				}
			}
		}},
		{"DNS", "dns kaputt", func(e *vcEnv) { e.f.fail["POST dns"] = true }},
		{"Sperre offen", "Prüfung von außen", func(e *vcEnv) { e.out = vaultOutside{Open: true, Err: "/admin ist erreichbar"} }},
		{"nicht erreichbar", "Prüfung von außen", func(e *vcEnv) { e.out = vaultOutside{Err: "antwortet nicht"} }},
		{"Abgabe", "gibt gerade die Rolle ab", func(e *vcEnv) {
			e.h.vaultCFOutHook = func(context.Context, string) vaultOutside {
				e.h.sshGiveUntil.Store(e.h.sshNow().Add(time.Minute).UnixNano())
				return vaultOutside{}
			}
		}},
	} {
		e := vcNew(t)
		c.prep(e)
		e.h.vaultCFOpenRun(context.Background(), vaultCF{Phase: vaultCFOpening, Host: vcHost})
		e.closed(t, c.name)
		if s := e.cf(); !strings.Contains(s.Err, c.want) {
			t.Errorf("%s: %q", c.name, s.Err)
		}
	}
}

// count2 zählt innerhalb eines Aufrufs (die Sperre ist schon gehalten).
func (f *sshFakeCF) count2(key string) (n int) {
	for _, c := range f.calls {
		if c == key {
			n++
		}
	}
	return n
}

func TestVaultCFRuleOptional(t *testing.T) {
	e := vcNew(t)
	e.f.authRule = true
	e.open(t, "")
	if c := e.cf(); c.Rule || !strings.Contains(c.RuleNote, "WAF") {
		t.Errorf("ohne Recht: %+v", c)
	}
	c := e.cf()
	if err := e.h.vaultCFClose(context.Background(), &c, ""); err != nil {
		t.Error(err)
	}
	e.closed(t, "ohne Recht für Regeln")
}

// Antwortet eine Stelle nicht, schließen die anderen trotzdem; „zu“ heißt es erst, wenn alles zu ist, und gemeldet wird einmal.
func TestVaultCFCloseRetries(t *testing.T) {
	e := vcNew(t)
	e.open(t, "")
	e.set(func(e *vcEnv) { e.agentOff = true })
	e.f.fail["DELETE dns"] = true
	c := e.cf()
	if e.h.vaultCFClose(context.Background(), &c, "Test") == nil {
		t.Fatal("kein Fehler")
	}
	if s := e.cf(); s.Phase != vaultCFClosing || s.Ingress || !s.DNS || !s.Rule || s.CloseErr == "" {
		t.Errorf("Zwischenstand: %+v", s)
	}
	e.h.vaultCFOnce(context.Background(), e.now)
	if len(e.told) != 1 {
		t.Errorf("Nachrichten: %v", e.told)
	}
	if w, _ := e.h.vaultCFWarn.Load().(string); !strings.Contains(w, "noch geschlossen") {
		t.Errorf("Statusleiste: %q", w)
	}
	e.set(func(e *vcEnv) { e.agentOff = false })
	e.f.fail["DELETE dns"] = false
	e.h.vaultCFOnce(context.Background(), e.now)
	e.closed(t, "beim nächsten Lauf")
	if w, _ := e.h.vaultCFWarn.Load().(string); w != "" || len(e.told) != 2 {
		t.Errorf("danach: %q %v", w, e.told)
	}
}

// Auch wenn die Datenbank nicht schreibt, wird geschlossen.
func TestVaultCFCloseWithoutDatabase(t *testing.T) {
	e := vcNew(t)
	e.open(t, "")
	e.set(func(e *vcEnv) { e.saveErr = io.ErrClosedPipe })
	c := e.cf()
	if e.h.vaultCFClose(context.Background(), &c, "Test") == nil {
		t.Error("gilt als zu, obwohl nicht gespeichert")
	}
	if e.st.Tunnel != 0 || len(e.f.ingress) != 2 || len(e.f.records) != 1 {
		t.Error("ohne Datenbank blieb etwas offen")
	}
	e.set(func(e *vcEnv) { e.saveErr = nil })
	e.h.vaultCFOnce(context.Background(), e.now)
	e.closed(t, "mit Datenbank")
}

func TestVaultCFWatch(t *testing.T) {
	for _, c := range []struct {
		name, why string
		prep      func(e *vcEnv)
	}{
		{"alles gut", "", func(*vcEnv) {}},
		{"Auftrag läuft", "", func(e *vcEnv) { e.st.Job.Running, e.st.Tunnel = true, 0 }},
		{"abgeschaltet", "abgeschaltet", func(e *vcEnv) { e.st.State.Live = false }},
		{"Sperre offen", "Sperre der Verwaltungsseite", func(e *vcEnv) { e.st.State.GateOpen = true }},
		{"Eingang weg", "Eingang am Server", func(e *vcEnv) { e.st.Tunnel = 0 }},
		{"umbenannt", "andere Adresse", func(e *vcEnv) { e.st.State.Name = "anders.firma.de" }},
		{"abgebrochen", "unterbrochen", func(e *vcEnv) { e.saved.Phase = vaultCFOpening }},
		{"von außen offen", "/admin", func(e *vcEnv) { e.saved.CheckAt, e.out = time.Time{}, vaultOutside{Open: true, Err: "/admin offen"} }},
	} {
		e := vcNew(t)
		e.open(t, "")
		e.set(c.prep)
		e.h.vaultCFOnce(context.Background(), e.now.Add(time.Minute))
		if c.why == "" {
			if s := e.cf(); !s.Open() || len(e.told) > 0 {
				t.Errorf("%s: %+v %v", c.name, s, e.told)
			}
			continue
		}
		e.closed(t, c.name)
		if s := e.cf(); !strings.Contains(s.ClosedWhy, c.why) {
			t.Errorf("%s: Grund %q", c.name, s.ClosedWhy)
		}
	}
	good := vaultPeopleState{OKAt: time.Now(), Org: "o", Owners: 2}
	if vaultCFPeopleBad(good) != "" || vaultCFPeopleBad(vaultPeopleState{}) != "" {
		t.Error("Personen in Ordnung, aber beanstandet")
	}
	for _, f := range []func(*vaultPeopleState){func(p *vaultPeopleState) { p.Owners = 0 }, func(p *vaultPeopleState) { p.OwnersOpen = 1 }, func(p *vaultPeopleState) { p.PolMiss = []string{"x"} }} {
		p := good
		if f(&p); vaultCFPeopleBad(p) == "" {
			t.Errorf("nicht beanstandet: %+v", p)
		}
	}
}

// Eine nicht gelungene Prüfung schließt nicht; gemeldet wird beim zweiten Mal.
func TestVaultCFCheckUnclear(t *testing.T) {
	e := vcNew(t)
	e.open(t, "")
	e.set(func(e *vcEnv) { e.out = vaultOutside{Err: "antwortet nicht"}; e.outN = 0 })
	at := e.now.Add(vaultCFCheckAll + time.Minute)
	e.h.vaultCFOnce(context.Background(), at)
	e.h.vaultCFOnce(context.Background(), at.Add(time.Minute))
	if e.outN != 1 || len(e.told) != 0 || !e.cf().Open() {
		t.Errorf("nach dem ersten: %d %v", e.outN, e.told)
	}
	e.h.vaultCFOnce(context.Background(), at.Add(vaultCFCheckBad))
	e.h.vaultCFOnce(context.Background(), at.Add(2*vaultCFCheckBad))
	if e.outN != 3 || len(e.told) != 1 || !e.cf().Open() {
		t.Errorf("danach: %d %v", e.outN, e.told)
	}
}

func TestVaultCFSwap(t *testing.T) {
	e := vcNew(t)
	at := &haAt{node: "a", term: 5, role: "aktiv"}
	sshDuoOn(e.h, at)
	e.h.updateAgentToken = "tok"
	ctx := context.Background()
	e.h.vaultCFOnce(ctx, e.now)
	if e.cf().Swept != "a:5" {
		t.Fatalf("erste Übernahme nicht nachgesehen: %+v", e.cf())
	}
	e.open(t, "a:5")
	e.h.vaultCFOnce(ctx, e.now)
	if !e.cf().Open() {
		t.Fatal("ohne Rollentausch geschlossen")
	}
	at.role = "passiv"
	e.h.vaultCFOnce(ctx, e.now)
	if !e.cf().Open() || len(e.order) > 0 {
		t.Error("der passive Server hat gehandelt")
	}
	// Der neue aktive Server: sein Agent hat keinen Eingang, bei Cloudflare steht noch alles
	*at = haAt{node: "b", term: 6, role: "aktiv"}
	e.h.vaultCFOnce(ctx, e.now)
	e.closed(t, "Rollentausch")
	if s := e.cf(); s.Swept != "b:6" || s.ClosedWhy != vaultCFSwapWhy {
		t.Errorf("Merker: %+v", s)
	}

	// Die Datenbank kannte die Freigabe nicht mehr: gefunden und entfernt, Unklares nur gemeldet
	e.f.ingress = append([]cloudflare.Ingress{{Hostname: vcHost, Service: "http://127.0.0.1:8300"}, {Hostname: "alt.firma.de", Service: "http://127.0.0.1:8301"}}, e.f.ingress...)
	e.f.records = append(e.f.records, cloudflare.Record{ID: "t", Type: "CNAME", Name: vcHost, Content: "tun1" + cfTunnelSuffix, Comment: vaultCFComment},
		cloudflare.Record{ID: "z", Type: "CNAME", Name: "zweit.firma.de", Content: "tun2" + cfTunnelSuffix, Comment: vaultCFComment})
	*at = haAt{node: "a", term: 7, role: "aktiv"}
	e.set(func(e *vcEnv) { e.told = nil })
	e.h.vaultCFOnce(ctx, e.now)
	s := e.cf()
	if s.Active() || s.Swept != "a:7" || !slices.Equal(s.Rest, []string{"alt.firma.de"}) {
		t.Errorf("Nachsehen: %+v", s)
	}
	if len(e.f.ingress) != 3 || len(e.f.records) != 2 || e.f.records[1].ID != "z" {
		t.Errorf("Fremdes angefasst oder Eigenes übrig: %v %v", e.f.ingress, e.f.records)
	}
}

// Antwortet Cloudflare nach dem Rollentausch nicht, gilt nicht als nachgesehen.
func TestVaultCFSwapCloudflareDown(t *testing.T) {
	e := vcNew(t)
	at := &haAt{node: "a", term: 5, role: "aktiv"}
	sshDuoOn(e.h, at)
	e.h.updateAgentToken = "tok"
	e.h.vaultCFOnce(context.Background(), e.now)
	e.open(t, "a:5")
	e.f.fail["PUT tunnel"] = true
	*at = haAt{node: "b", term: 6, role: "aktiv"}
	e.h.vaultCFOnce(context.Background(), e.now)
	if s := e.cf(); s.Phase != vaultCFClosing || s.Swept == "b:6" {
		t.Errorf("Stand: %+v", s)
	}
	e.f.fail["PUT tunnel"] = false
	e.h.vaultCFOnce(context.Background(), e.now)
	e.closed(t, "später")
}

// „Ausschalten“ bricht ein laufendes Öffnen ab.
func TestVaultCFAbort(t *testing.T) {
	e := vcNew(t)
	in, goOn := make(chan struct{}), make(chan struct{})
	var once sync.Once
	e.h.vaultCFOutHook = func(context.Context, string) vaultOutside {
		once.Do(func() { close(in); <-goOn })
		return vaultOutside{Err: "noch nicht"}
	}
	e.h.vaultCFMu.Lock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer e.h.vaultCFMu.Unlock()
		e.h.vaultCFOpenRun(context.Background(), vaultCF{Phase: vaultCFOpening, Host: vcHost})
	}()
	<-in
	e.h.vaultCFCloseStart(context.Background(), "")
	close(goOn)
	<-done
	e.closed(t, "Abbruch")
	if s := e.cf(); !strings.Contains(s.Err, "abgebrochen") {
		t.Errorf("%+v", s)
	}
}

// Ein Eingang ohne Freigabe wird geschlossen, ein Ziel an der Sperre vorbei nur gemeldet.
func TestVaultCFStray(t *testing.T) {
	e := vcNew(t)
	e.st.Tunnel = 8300
	e.f.ingress = append([]cloudflare.Ingress{{Hostname: "schlau.firma.de", Service: "http://localhost:8222"}}, e.f.ingress...)
	e.h.vaultCFOnce(context.Background(), e.now)
	if e.st.Tunnel != 0 {
		t.Error("Eingang ohne Freigabe blieb offen")
	}
	if len(e.f.ingress) != 3 || len(e.told) != 1 || !strings.Contains(e.told[0], "schlau.firma.de") {
		t.Errorf("fremdes Ziel: %v %v", e.f.ingress, e.told)
	}
	if w, _ := e.h.vaultCFWarn.Load().(string); !strings.Contains(w, "vorbei") {
		t.Errorf("Statusleiste: %q", w)
	}
}

func TestVaultCFGuard(t *testing.T) {
	e := vcNew(t)
	ctx := context.Background()
	for _, c := range []struct {
		host, old, act, svc string
		ok                  bool
	}{
		{"x.firma.de", "", "save", "http://localhost:8090", true},
		{"x.firma.de", "", "save", "http://127.0.0.1:8222", false},
		{"x.firma.de", "", "save", "https://LOCALHOST:8300/pfad", false},
		{"x.firma.de", "", "save", "http://[::1]:8301", false},
		{"x.firma.de", "", "save", "http://10.1.2.3:8300", true},
		{"x.firma.de", "", "delete", "http://127.0.0.1:8300", true},
		{vcHost, "", "delete", "", true},
	} {
		if err := e.h.sshGuardTunnelEdit(ctx, c.host, c.old, c.act, c.svc); (err == nil) != c.ok {
			t.Errorf("zu, %+v: %v", c, err)
		}
	}
	e.open(t, "")
	for _, c := range [][3]string{{vcHost, "", "delete"}, {vcHost, "", "save"}, {"neu.firma.de", vcHost, "save"}} {
		if e.h.sshGuardTunnelEdit(ctx, c[0], c[1], c[2], "http://localhost:8090") == nil {
			t.Errorf("offen, %v: erlaubt", c)
		}
	}
	before := []cloudflare.Ingress{{Hostname: "alt.firma.de", Service: "http://127.0.0.1:8300"}, {Service: "http_status:404"}}
	got := cfRestoreKeepSSH(before, []cloudflare.Ingress{{Hostname: vcHost, Service: "http://127.0.0.1:8301"}, {Service: "http_status:404"}})
	if len(got) != 2 || got[0].Hostname != vcHost {
		t.Errorf("Zurückstellen: %v", got)
	}
}

func TestVaultCFBlock(t *testing.T) {
	e := vcNew(t)
	p := vaultPeopleState{OKAt: e.now, Org: "o", Owners: 1}
	if w := e.h.vaultCFBlock(context.Background(), e.st, sshHA{}, vaultCF{}, p, e.now); len(w) != 0 {
		t.Fatalf("alles erfüllt, aber: %v", w)
	}
	duo := sshHA{Cluster: true, Node: "a", Term: 5, Role: "aktiv"}
	for name, f := range map[string]func(st *vaultStatus, n *sshHA, c *vaultCF, p *vaultPeopleState){
		"aus":               func(st *vaultStatus, _ *sshHA, _ *vaultCF, _ *vaultPeopleState) { st.State.Live = false },
		"Sperre unklar":     func(st *vaultStatus, _ *sshHA, _ *vaultCF, _ *vaultPeopleState) { st.State.GateErr = "x" },
		"fremde Domain":     func(st *vaultStatus, _ *sshHA, _ *vaultCF, _ *vaultPeopleState) { st.State.Name = "tresor.anders.de" },
		"nicht nachgesehen": func(_ *vaultStatus, n *sshHA, _ *vaultCF, _ *vaultPeopleState) { *n = duo },
		"unsicher": func(_ *vaultStatus, n *sshHA, _ *vaultCF, _ *vaultPeopleState) {
			*n = sshHA{Cluster: true, Unread: "x"}
		},
		"Rest":              func(_ *vaultStatus, _ *sshHA, c *vaultCF, _ *vaultPeopleState) { c.Rest = []string{"x"} },
		"alt":               func(_ *vaultStatus, _ *sshHA, _ *vaultCF, p *vaultPeopleState) { p.OKAt = p.OKAt.Add(-time.Hour) },
		"angehalten":        func(_ *vaultStatus, _ *sshHA, _ *vaultCF, p *vaultPeopleState) { p.Halt = []string{"x"} },
		"ohne Organisation": func(_ *vaultStatus, _ *sshHA, _ *vaultCF, p *vaultPeopleState) { p.Org = "" },
		"ohne 2FA":          func(_ *vaultStatus, _ *sshHA, _ *vaultCF, p *vaultPeopleState) { p.OwnersOpen = 1 },
	} {
		st, n, c, q := e.st, sshHA{}, vaultCF{}, p
		if f(&st, &n, &c, &q); len(e.h.vaultCFBlock(context.Background(), st, n, c, q, e.now)) != 1 {
			t.Errorf("%s: %v", name, e.h.vaultCFBlock(context.Background(), st, n, c, q, e.now))
		}
	}
	if w := e.h.vaultCFBlock(context.Background(), e.st, duo, vaultCF{Swept: "a:5"}, p, e.now); len(w) != 0 {
		t.Errorf("aktiv und nachgesehen: %v", w)
	}
}

// Die Prüfung von außen gegen einen nachgestellten Rand von Cloudflare mit echtem TLS.
func TestVaultCFOutside(t *testing.T) {
	alive := func(w http.ResponseWriter) { io.WriteString(w, `"2026-12-30T10:00:00.000000Z"`) }
	var serve func(w http.ResponseWriter, r *http.Request)
	edge := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("CF-Ray", "8f-FRA")
		serve(w, r)
	}))
	defer edge.Close()
	const host = "example.com" // steht im Zertifikat von httptest
	answer := `{"Answer":[{"type":5,"data":"x."},{"type":1,"data":"127.0.0.1"}]}`
	doh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("name") != host || r.Header.Get("Accept") != "application/dns-json" {
			t.Errorf("DNS-Anfrage: %s", r.URL)
		}
		io.WriteString(w, answer)
	}))
	defer doh.Close()
	pool := x509.NewCertPool()
	pool.AddCert(edge.Certificate())
	oD, oP, oR := vaultCFDoH, vaultCFEdgePort, vaultCFRoots
	defer func() { vaultCFDoH, vaultCFEdgePort, vaultCFRoots, vaultCFAnyIP = oD, oP, oR, false }()
	vaultCFAnyIP = true
	_, port, _ := net.SplitHostPort(edge.Listener.Addr().String())
	vaultCFDoH, vaultCFEdgePort, vaultCFRoots = doh.URL, port, &tls.Config{RootCAs: pool}
	h := &Handler{}
	good := func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/alive" && r.Host == host {
			alive(w)
			return
		}
		w.WriteHeader(404)
	}
	var mu sync.Mutex
	raw := map[string]bool{}
	for _, c := range []struct {
		name, want string
		open       bool
		fn         func(w http.ResponseWriter, r *http.Request)
	}{
		{"in Ordnung", "", false, func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			raw[r.RequestURI] = true
			mu.Unlock()
			good(w, r)
		}},
		{"Verwaltungsseite offen", "erreichbar", true, func(w http.ResponseWriter, r *http.Request) {
			if r.RequestURI == "/%61dmin" {
				return
			}
			good(w, r)
		}},
		{"Umleitung", "erreichbar", true, func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/api/public") {
				http.Redirect(w, r, "/", http.StatusFound)
				return
			}
			good(w, r)
		}},
		{"Tunnel weg", "HTTP 530", false, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(530) }},
		{"Access davor", "Access", false, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", "https://firma.cloudflareaccess.com/login")
			w.WriteHeader(302)
		}},
		{"gedrosselt", "nicht vollständig", false, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/alive" {
				w.WriteHeader(429)
				return
			}
			alive(w)
		}},
		{"nicht Cloudflare", "nicht über Cloudflare", false, func(w http.ResponseWriter, r *http.Request) { w.Header().Del("CF-Ray"); good(w, r) }},
	} {
		serve = c.fn
		if g := h.vaultCFOutside(context.Background(), host); g.Open != c.open || (c.want == "") != (g.Err == "") || !strings.Contains(g.Err, c.want) {
			t.Errorf("%s: %+v", c.name, g)
		}
	}
	for _, p := range []string{"/%61dmin", "//admin", "/x/../admin"} {
		if !raw[p] {
			t.Errorf("%s kam nicht unverändert an", p)
		}
	}
	vaultCFRoots = nil
	if g := h.vaultCFOutside(context.Background(), host); !strings.Contains(g.Err, "Zertifikat") {
		t.Errorf("falsches Zertifikat: %+v", g)
	}
	vaultCFAnyIP = false
	if g := h.vaultCFOutside(context.Background(), host); !strings.Contains(g.Err, "im Haus") {
		t.Errorf("Adresse im Haus: %+v", g)
	}
	answer = `{"Status":3}`
	if g := h.vaultCFOutside(context.Background(), host); !strings.Contains(g.Err, "nicht bekannt") {
		t.Errorf("ohne Eintrag: %+v", g)
	}
}

func TestVaultCFPanel(t *testing.T) {
	p := vaultBasePanel()
	p.Rec.Setup = true
	p.St.Installed, p.St.Running, p.St.MailOK, p.St.State.Live, p.St.State.Name = true, true, true, true, vcHost
	has := func(name string, want, not []string) {
		t.Helper()
		out := renderSNMPTemplate(t, "vault-panel", p)
		for _, x := range want {
			if !strings.Contains(out, x) {
				t.Errorf("%s: %q fehlt", name, x)
			}
		}
		for _, x := range not {
			if strings.Contains(out, x) {
				t.Errorf("%s: %q zu viel", name, x)
			}
		}
		if a, b := strings.Count(out, "<form"), strings.Count(out, "<form data-band-action"); a != b+1 {
			t.Errorf("%s: %d Formulare, %d als Aktion", name, a, b)
		}
	}
	has("ohne Recht", []string{"7. Zugang von außen", "Ausgeschaltet", "auch Cloudflare verwalten"}, []string{"vault/cf"})
	p.CF.Can, p.CF.Block = true, []string{"Es fehlt etwas."}
	has("fehlt", []string{"<li>Es fehlt etwas.</li>"}, []string{"vault/cfopen"})
	p.CF.Block, p.CF.NeedPassword = nil, true
	has("bereit", []string{"vault/cfopen", "Dein PDH-Kennwort", "hx-confirm"}, []string{"vault/cfclose"})
	p.CF.C = vaultCF{Phase: vaultCFOpen, Host: vcHost, CheckErr: "geht nicht", RuleNote: "Recht fehlt."}
	has("offen", []string{"vault/cfclose", "vault/cfcheck", "Nicht gelungen: geht nicht", "Recht fehlt."}, []string{"vault/cfopen", "every 2s"})
	p.CF.C, p.CF.Running = vaultCF{Phase: vaultCFOpening, Step: "DNS-Name"}, true
	has("öffnet", []string{"every 2s", "DNS-Name", "Abbrechen"}, []string{"vault/cfopen"})
	p.CF.C = vaultCF{Phase: vaultCFClosing, Why: "Test", CloseErr: "DNS", Foreign: []string{"f (x)"}, Rest: []string{"r"}}
	has("schließt", []string{"Wird geschlossen", "Noch offen: DNS", "vorbei zum Tresor: f (x)", "steht für r noch"}, []string{"vault/cf"})
}

func TestVaultCFRights(t *testing.T) {
	esppdhTestEnv(t, false)
	srv, _ := esppdhFakeAgent(t, vaultIdle, vaultIdle)
	const sc = "system.server_config"
	for _, a := range []string{"cfopen", "cfclose", "cfcheck"} {
		h := vaultHandler(t, srv.URL, sc, permVaultView, permVaultAdmin)
		if w := vaultPost(h, a, "admin", url.Values{}); w.Code != http.StatusForbidden {
			t.Errorf("%s ohne Cloudflare-Recht: %d", a, w.Code)
		}
		h = vaultHandler(t, srv.URL, sc, permVaultView, permCloudflare)
		if w := vaultPost(h, a, "admin", url.Values{}); w.Code != http.StatusForbidden {
			t.Errorf("%s ohne Tresor-Recht: %d", a, w.Code)
		}
	}
}

func TestVaultCFMessages(t *testing.T) {
	now := time.Now()
	st := vaultStatus{Installed: true, Running: true, Newer: true, FailsHour: vaultCFFailAlarm}
	st.State.Live, st.State.Latest, st.State.NewSince = true, "2", now.Add(-8*24*time.Hour)
	msgs, _ := vaultMessages(st, vaultNotified{}, now)
	if all := strings.Join(msgs, "|"); strings.Contains(all, "so lange aus") || !strings.Contains(all, "Anmeldungen gescheitert") {
		t.Errorf("nur im Haus: %v", msgs)
	}
	st.Outside = true
	if msgs, _ = vaultMessages(st, vaultNotified{}, now); !strings.Contains(strings.Join(msgs, "|"), "so lange aus") {
		t.Errorf("von außen: %v", msgs)
	}
}
