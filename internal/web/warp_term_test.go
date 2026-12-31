package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"pdh/internal/core/users"
	"pdh/internal/integrations/cloudflare"
)

// Terminals mit eigenem Zugang über Cloudflare gegen das nachgestellte Cloudflare aus warp_test.go.

// serveTokens: Dienst-Token (…/access/service_tokens), rest = "", "/id", "/id/refresh", "/id/rotate".
func (f *warpFake) serveTokens(rest, method string, body []byte, ok func(any), deny func(int, string), write func(string) bool) {
	id, act, _ := strings.Cut(strings.TrimPrefix(rest, "/"), "/")
	i := slices.IndexFunc(f.tokens, func(t cloudflare.ServiceToken) bool { return t.ID == id })
	if f.secrets == nil {
		f.secrets, f.oldUntil = map[string]string{}, map[string]string{}
	}
	switch {
	case id == "" && method == http.MethodGet:
		if f.fail["GET tokens"] {
			deny(500, "gestört")
			return
		}
		ok(f.tokens)
	case id == "" && method == http.MethodPost:
		if !write("POST token") {
			return
		}
		var v struct{ Name, Duration string }
		_ = json.Unmarshal(body, &v)
		life, _ := time.ParseDuration(v.Duration)
		t := cloudflare.ServiceToken{ID: "tok" + strconv.Itoa(f.nextID), Name: v.Name, ClientID: "c" + strconv.Itoa(f.nextID) + ".access", ExpiresAt: time.Now().Add(life)}
		f.tokens = append(f.tokens, t)
		f.secrets[t.ID] = "geheim-" + t.ID + "-1"
		t.ClientSecret = f.secrets[t.ID]
		ok(t)
	case i < 0:
		deny(404, "unbekannt")
	case act == "refresh":
		if write("refresh token") {
			f.tokens[i].ExpiresAt = time.Now().Add(warpTokenLife)
			ok(f.tokens[i])
		}
	case act == "rotate":
		if write("rotate token") {
			var v map[string]string
			_ = json.Unmarshal(body, &v)
			f.oldUntil[id] = v["previous_client_secret_expires_at"]
			f.secrets[id] += "+"
			t := f.tokens[i]
			t.ClientSecret = f.secrets[id]
			ok(t)
		}
	case method == http.MethodDelete:
		if write("DELETE token") {
			for _, p := range f.reusable {
				for _, r := range p.Include {
					if r.ServiceTokenOf() == id {
						deny(400, "Token wird noch benutzt")
						return
					}
				}
			}
			f.tokens = slices.Delete(f.tokens, i, i+1)
			ok(nil)
		}
	default:
		deny(405, "unbekannt")
	}
}

const (
	termA = "00000000-0000-7000-8000-00000000000a"
	termB = "00000000-0000-7000-8000-00000000000b"
)

type termLab struct {
	*warpLab
	tmu    sync.Mutex
	tstate warpState
	rows   []warpTermRow
}

func newTermLab(t *testing.T) *termLab {
	t.Helper()
	l := &termLab{warpLab: newWarpLab(t)}
	l.h.warpTerms.store = func(set *warpState) (warpState, error) {
		l.tmu.Lock()
		defer l.tmu.Unlock()
		if set != nil {
			if set.Rev != l.tstate.Rev+1 {
				return warpState{}, errWarpMoved
			}
			raw, _ := json.Marshal(*set)
			l.tstate = warpState{}
			_ = json.Unmarshal(raw, &l.tstate)
		}
		return l.tstate, nil
	}
	l.h.warpTerms.rows = func() ([]warpTermRow, error) {
		l.tmu.Lock()
		defer l.tmu.Unlock()
		return slices.Clone(l.rows), nil
	}
	l.h.jwtSecret = "test-geheim"
	l.h.users = users.NewService(nil, "test-geheim", 1)
	l.setRows(termRow("1", termA), termRow("2", termB))
	return l
}

func termRow(n, dev string) warpTermRow {
	now := time.Now()
	return warpTermRow{ID: "z" + n, Device: dev, Name: "Halle " + n, Account: "acc1", TokenName: warpTokenPrefix + "Halle " + n, TokenID: "tok" + n, Client: "c" + n + ".access",
		Version: 1, Active: true, Given: now, Confirmed: now, Seen: now, Expires: now.Add(80 * 24 * time.Hour)}
}

func (l *termLab) setRows(rows ...warpTermRow) {
	l.tmu.Lock()
	l.rows = rows
	l.tmu.Unlock()
	l.h.warpTermForget()
}

func (l *termLab) tnow() warpState { l.tmu.Lock(); defer l.tmu.Unlock(); return l.tstate }

func (l *termLab) twait() {
	for l.h.warpTerms.stop.Load() > 0 {
		time.Sleep(time.Millisecond)
	}
	l.h.warpTerms.mu.Lock()
	l.h.warpTerms.mu.Unlock()
}

func (l *termLab) topen(t *testing.T) error {
	t.Helper()
	err := l.h.warpTerm().warpOpenStart(context.Background(), "a1", "terminal.firma.de", func() error { return nil })
	l.twait()
	return err
}

func (l *termLab) ruleTokens() (out []string) {
	l.f.mu.Lock()
	defer l.f.mu.Unlock()
	for _, p := range l.f.reusable {
		for _, r := range p.Include {
			out = append(out, r.ServiceTokenOf())
		}
	}
	slices.Sort(out)
	return out
}

func TestWarpTermOpen(t *testing.T) {
	l := newTermLab(t)
	if err := l.topen(t); err != nil || !l.tnow().Open() {
		t.Fatalf("nicht offen: %v %+v", err, l.tnow())
	}
	if l.now().Active() {
		t.Error("Zugang für Personen mit geöffnet")
	}
	l.f.mu.Lock()
	if len(l.f.reusable) != 1 || l.f.reusable[0].Decision != "non_identity" || len(l.f.reusable[0].Require)+len(l.f.reusable[0].Exclude) != 0 {
		t.Errorf("Regel %+v", l.f.reusable)
	}
	if _, ok := l.f.lastApp["allowed_idps"]; ok || len(l.f.posture) != 0 {
		t.Errorf("Anmeldeart oder Geräteprüfung an der Anwendung der Terminals: %+v", l.f.lastApp)
	}
	l.f.mu.Unlock()
	if got := l.ruleTokens(); !slices.Equal(got, []string{"tok1", "tok2"}) {
		t.Errorf("Token in der Regel: %v", got)
	}

	// Personen und Terminals nebeneinander, jeder mit eigener Anwendung; ein Name gehört nur einem.
	if err := l.h.warpOpenStart(context.Background(), "a1", "terminal.firma.de", func() error { return nil }); err == nil {
		t.Error("Name der Terminals für Personen angenommen")
	}
	if err := l.open(t); err != nil || !l.now().Open() || l.now().AUD == l.tnow().AUD {
		t.Fatalf("zweiter Zugang: %v %+v", err, l.now())
	}
	if err := l.h.warpGuard(context.Background(), "terminal.firma.de", ""); err == nil {
		t.Error("Tunnelpflege darf den Namen der Terminals ändern")
	}
	if err := l.h.warpTerm().warpCloseStart(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	l.twait()
	if l.tnow().Active() || !l.now().Open() {
		t.Error("Ausschalten der Terminals traf den falschen Zugang")
	}
}

func TestWarpTermNeedsTerminal(t *testing.T) {
	l := newTermLab(t)
	bad := termRow("1", termA)
	bad.Expires = time.Now().Add(-time.Minute)
	l.setRows(bad)
	if err := l.topen(t); err == nil || l.tnow().Active() {
		t.Error("ohne gültiges Terminal geöffnet")
	}
}

// Eine weichere Regel schließt, geänderte Terminals werden gemeldet.
func TestWarpTermRuleWatch(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(p *cloudflare.ReusablePolicy)
		closed bool
	}{
		"jeder": {func(p *cloudflare.ReusablePolicy) {
			p.Include = append(p.Include, cloudflare.AccessRule{"everyone": []byte("{}")})
		}, true},
		"jeder Token": {func(p *cloudflare.ReusablePolicy) {
			p.Include = append(p.Include, cloudflare.AccessRule{"any_valid_service_token": []byte("{}")})
		}, true},
		"ohne Prüfung":   {func(p *cloudflare.ReusablePolicy) { p.Decision = "bypass" }, true},
		"Token entfernt": {func(p *cloudflare.ReusablePolicy) { p.Include = p.Include[:1] }, false},
		"fremder Token da": {func(p *cloudflare.ReusablePolicy) {
			p.Include = append(p.Include, cloudflare.ServiceTokenRule("fremd"))
		}, false},
	} {
		l := newTermLab(t)
		if err := l.topen(t); err != nil || !l.tnow().Open() {
			t.Fatal(err, l.tnow())
		}
		l.f.mu.Lock()
		tc.change(&l.f.reusable[0])
		l.f.mu.Unlock()
		l.h.warpTerm().warpOnce(context.Background(), time.Now().Add(6*time.Minute))
		l.twait()
		if l.tnow().Open() == tc.closed {
			t.Errorf("%s: offen=%v, %+v", name, l.tnow().Open(), l.tnow())
		}
		if c := l.tnow(); !tc.closed && (c.RuleNote != warpTermChanged || !strings.Contains(l.say(), "Terminals über Cloudflare")) { // melden, nie von selbst ändern
			t.Errorf("%s: nicht gemeldet: %q %s", name, c.RuleNote, l.say())
		}
	}
}

func TestWarpTermNarrows(t *testing.T) {
	l := newTermLab(t)
	if err := l.topen(t); err != nil {
		t.Fatal(err)
	}
	gone := termRow("2", termB)
	gone.Blocked = time.Now()
	l.setRows(termRow("1", termA), gone)
	l.h.warpTerm().warpOnce(context.Background(), time.Now())
	if got := l.ruleTokens(); !slices.Equal(got, []string{"tok1"}) || !l.tnow().Open() {
		t.Errorf("gesperrtes Terminal noch in der Regel: %v", got)
	}
	l.setRows(gone)
	l.h.warpTerm().warpOnce(context.Background(), time.Now())
	l.twait()
	if l.tnow().Active() {
		t.Error("ohne Terminals noch offen")
	}
}

// termReq: Anfrage über den Zugang der Terminals.
func termReq(method, path, proof string, cookies ...*http.Cookie) *http.Request {
	r := warpReq("terminal.firma.de", proof)
	r.Method, r.URL.Path = method, path
	for _, c := range cookies {
		r.AddCookie(c)
	}
	return r
}

func (l *termLab) cookie(t *testing.T, name string, claims map[string]any) *http.Cookie {
	t.Helper()
	tok, err := l.h.users.IssueToken(&users.User{ID: "u1", Username: "t"}, time.Hour, claims)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Cookie{Name: name, Value: tok}
}

// Der Kern von Abschnitt 5.4: Nur eigener Dienst-Token UND Kopplung desselben Terminals kommen herein.
func TestWarpTermGate(t *testing.T) {
	l := newTermLab(t)
	sign := warpSigner(t, l.warpLab)
	l.h.warpTerms.gate.client = l.h.warpGate.client
	if err := l.topen(t); err != nil {
		t.Fatal(err)
	}
	if err := l.open(t); err != nil {
		t.Fatal(err)
	}
	aud := l.tnow().AUD
	proof := func(client string, change func(jwt.MapClaims)) string {
		return sign("", func(c jwt.MapClaims) {
			delete(c, "email")
			c["aud"], c["sub"], c["common_name"] = []string{aud}, "", client
			if change != nil {
				change(c)
			}
		})
	}
	a, b := l.cookie(t, sessionCookieName, map[string]any{"device": termA}), l.cookie(t, sessionCookieName, map[string]any{"device": termB})
	person := l.cookie(t, sessionCookieName, nil)
	back := l.cookie(t, "pdh_return_token", map[string]any{"device": termA})
	backB := l.cookie(t, "pdh_return_token", map[string]any{"device": termB})
	ask := func(r *http.Request) (code int, v warpVisit, o requestOrigin) {
		rec := httptest.NewRecorder()
		l.h.WarpMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			v, _ = warpVisitOf(r)
			o = l.h.requestOrigin(r)
			w.WriteHeader(204)
		})).ServeHTTP(rec, r)
		return rec.Code, v, o
	}
	good := proof("c1.access", nil)
	bearer := termReq("GET", "/api/terminal/v1/device", good)
	bearer.Header.Set("Authorization", "Bearer x")
	for name, tc := range map[string]struct {
		r  *http.Request
		ok bool
	}{
		"Terminal":                           {termReq("GET", "/terminal", good, a), true},
		"Person am Terminal":                 {termReq("GET", "/", good, person, back), true},
		"anmelden":                           {termReq("POST", "/terminal/geraet", good), true},
		"Statusabfrage":                      {bearer, true},
		"Statusabfrage ohne Geheimnis":       {termReq("GET", "/api/terminal/v1/device", good), false},
		"ohne Kopplung":                      {termReq("GET", "/terminal", good), false},
		"nur Person":                         {termReq("GET", "/", good, person), false},
		"falsche Sitzung":                    {termReq("GET", "/terminal", good, &http.Cookie{Name: sessionCookieName, Value: a.Value + "x"}), false},
		"vertauscht":                         {termReq("GET", "/terminal", good, b), false},
		"vertauscht hinter Person":           {termReq("GET", "/", good, person, backB), false},
		"eigene und fremde Kopplung":         {termReq("GET", "/", good, a, backB), false},
		"Koppeln über diese Adresse":         {termReq("POST", "/api/terminal/v1/pair", good), false},
		"Anmeldeseite":                       {termReq("GET", "/login", good), false},
		"ohne Nachweis":                      {termReq("GET", "/terminal", "", a), false},
		"unbekannter Token":                  {termReq("GET", "/terminal", proof("c9.access", nil), a), false},
		"Nachweis abgelaufen":                {termReq("GET", "/terminal", proof("c1.access", func(c jwt.MapClaims) { c["exp"] = time.Now().Add(-time.Hour).Unix() }), a), false},
		"Nachweis der Personen":              {termReq("GET", "/terminal", sign("a@firma.de", nil), a), false},
		"Person mit Anwendung der Terminals": {termReq("GET", "/terminal", sign("a@firma.de", func(c jwt.MapClaims) { c["aud"] = []string{aud} }), a), false},
		"Token mit Person":                   {termReq("GET", "/terminal", proof("c1.access", func(c jwt.MapClaims) { c["sub"] = "s1" }), a), false},
	} {
		code, v, o := ask(tc.r)
		if (code == 204) != tc.ok {
			t.Errorf("%s: %d", name, code)
		}
		if tc.ok && (v.Device != termA || !o.Terminal || o.Inside || o.Tailnet || o.CardNet) {
			t.Errorf("%s: Besuch %+v, Herkunft %+v", name, v, o)
		}
	}
	if !strings.Contains(l.say(), "Halle") && !strings.Contains(l.say(), termB) {
		t.Errorf("vertauschter Zugang nicht gemeldet: %s", l.say())
	}
	if n := strings.Count(l.say(), "🚨"); n != 1 {
		t.Errorf("%d Meldungen zu demselben Paar", n)
	}
	// Dienst-Token am Zugang der Personen
	r := warpReq("intern.firma.de", good)
	r.AddCookie(a)
	if code, _, _ := ask(r); code == 204 {
		t.Error("Dienst-Token kommt am Zugang der Personen herein")
	}
	if _, ok := l.h.passkeyRPFor(r.WithContext(context.WithValue(r.Context(), warpCtxKey{}, warpVisit{Host: "terminal.firma.de", Device: termA}))); ok {
		t.Error("Passkeys unter dem Namen der Terminals")
	}

	// Gesperrt, abgelaufen, entkoppelt, abgeschaltet: sofort draußen.
	for name, change := range map[string]func(*warpTermRow){
		"gesperrt":     func(r *warpTermRow) { r.Blocked = time.Now() },
		"abgelaufen":   func(r *warpTermRow) { r.Expires = time.Now().Add(-time.Second) },
		"entkoppelt":   func(r *warpTermRow) { r.Active = false },
		"gelöscht":     func(r *warpTermRow) { r.Device = "" },
		"abgeschaltet": func(r *warpTermRow) { r.Off = true },
	} {
		row := termRow("1", termA)
		change(&row)
		l.setRows(row, termRow("2", termB))
		if code, _, _ := ask(termReq("GET", "/terminal", good, a)); code == 204 {
			t.Errorf("%s: kommt noch herein", name)
		}
		l.setRows(termRow("1", termA), termRow("2", termB))
		if code, _, _ := ask(termReq("GET", "/terminal", good, a)); code != 204 {
			t.Errorf("nach %s: kommt nicht mehr herein", name)
		}
	}
	// Die gemerkte Sicht des Eingangs ist noch „offen“, der gespeicherte Stand aber weiter: sofort draußen.
	for name, change := range map[string]func(*warpState){
		"wird geschlossen":     func(c *warpState) { c.Phase = warpClosing },
		"ruht":                 func(c *warpState) { c.CheckBad = warpProbeMax },
		"nicht mehr geprüft":   func(c *warpState) { c.Proven = []string{"tok2"} },
		"neue Anwendung":       func(c *warpState) { c.AUD = "andere" },
		"anderes Konto":        func(c *warpState) { c.Account = "acc9" },
		"Stand ist weggeräumt": func(c *warpState) { *c = warpState{} },
	} {
		if code, _, _ := ask(termReq("GET", "/terminal", good, a)); code != 204 {
			t.Fatalf("vor „%s“: %d", name, code)
		}
		l.tmu.Lock()
		was := l.tstate
		change(&l.tstate) // ohne warpTermForget: etwa vom anderen Server gespeichert
		l.tmu.Unlock()
		if v := l.h.warpTerm().warpGateNow(context.Background()); !v.Open || v.Terms["c1.access"] == "" {
			t.Fatalf("„%s“: Die gemerkte Sicht ist nicht mehr alt", name)
		}
		code, _, _ := ask(termReq("GET", "/terminal", good, a))
		l.tmu.Lock()
		l.tstate = was
		l.tmu.Unlock()
		if code == 204 {
			t.Errorf("%s: kommt mit alter Sicht noch herein", name)
		}
	}
	dup := termRow("2", termB)
	dup.Client = "c1.access"
	l.setRows(termRow("1", termA), dup)
	if code, _, _ := ask(termReq("GET", "/terminal", good, a)); code == 204 {
		t.Error("doppelte Client-ID angenommen")
	}
	l.setRows(termRow("1", termA))
	l.tmu.Lock()
	l.tstate.RuleAt = time.Now().Add(-warpRuleMax - time.Minute)
	l.tmu.Unlock()
	l.h.warpTermForget()
	if code, _, _ := ask(termReq("GET", "/terminal", good, a)); code == 204 {
		t.Error("Regel zu lange nicht geprüft, trotzdem herein")
	}
}

func TestCardPlaceCloudflareTerminal(t *testing.T) {
	cf, tail := requestOrigin{Via: viaWarp, Terminal: true}, requestOrigin{Tailnet: true}
	only, both := authNetConfig{TailnetOnly: true}, authNetConfig{TailnetOnly: true, CFTerminals: true}
	for i, tc := range []struct {
		cfg    authNetConfig
		o      requestOrigin
		paired bool
		ok     bool
	}{
		{only, tail, true, true}, {only, cf, true, false}, {both, tail, true, true}, {both, cf, true, true},
		{both, cf, false, false}, {both, requestOrigin{Via: viaWarp}, true, false}, {both, requestOrigin{Via: viaCloudflare}, true, false},
		{both, requestOrigin{Inside: true, CardNet: true}, true, false}, {authNetConfig{Broken: true, CFTerminals: true}, cf, true, false},
		{authNetConfig{}, cf, false, false},
		// Ohne „nur Tailnet“ gehen Karten an gekoppelten Terminals von überall, aber nicht über Cloudflare-Geräte: Das braucht die zweite Stufe.
		{authNetConfig{}, cf, true, false}, {authNetConfig{}, requestOrigin{Via: viaWarp}, true, false}, {authNetConfig{}, requestOrigin{Via: viaCloudflare}, true, true},
	} {
		if ok, why := cardPlaceRule(tc.cfg, tc.o, tc.paired); ok != tc.ok || !ok && why == "" {
			t.Errorf("Fall %d: %v %q", i, ok, why)
		}
	}
	for _, cfg := range []authNetConfig{only, {}} {
		if _, why := cardPlaceRule(cfg, cf, true); why != msgCardCFTerminal {
			t.Errorf("Grund %q", why)
		}
	}
}

func TestWarpTermPage(t *testing.T) {
	l := newTermLab(t)
	page := func() string { return warpSend(l.warpLab, l.h.WarpPage, warpPath, nil) }
	if out := page(); !strings.Contains(out, "Halle 1") || !strings.Contains(out, "terminal.firma.de") || !strings.Contains(out, warpPath+"/terminalein") || !strings.Contains(out, "/terminalsperren") {
		t.Errorf("Seite:\n%s", out)
	}
	if out := warpAct(l.warpLab, "terminalein", url.Values{"host": {"halle"}, "password": {"falsch"}}); !strings.Contains(out, "Das Kennwort stimmt nicht.") || !strings.Contains(out, `value="halle"`) || !strings.Contains(out, "intern.firma.de") || l.tnow().Active() {
		t.Error("falsches Kennwort oder falsche Vorbelegung")
	}
	_ = warpAct(l.warpLab, "terminalein", url.Values{"host": {"terminal"}, "password": {"richtig"}})
	l.twait()
	if !l.tnow().Open() || l.now().Active() {
		t.Fatalf("%+v", l.tnow())
	}
	for _, deny := range []string{permWarp, permCloudflare} {
		l := newTermLab(t)
		l.warpLab = func() *warpLab {
			n := newWarpLab(t, deny)
			n.h.warpTerms.rows, n.h.warpTerms.store = l.h.warpTerms.rows, l.h.warpTerms.store
			return n
		}()
		if out := warpSend(l.warpLab, l.h.WarpPage, warpPath, nil); strings.Contains(out, "Halle 1") != (deny == permCloudflare) || strings.Contains(out, "/terminalein") {
			t.Errorf("ohne %s: Terminals oder Schalter sichtbar", deny)
		}
		for _, act := range []string{"terminalein", "terminalpruefen", "terminalregel", "terminalfrei", "terminalgeben", "terminalerneuern", "terminalwieder", "terminalersetzen", "terminalzeile"} {
			if out := warpAct(l.warpLab, act, url.Values{"password": {"richtig"}}); !strings.Contains(out, "keine berechtigung") {
				t.Errorf("ohne %s: %s erlaubt", deny, act)
			}
		}
		if out := warpAct(l.warpLab, "terminalaus", nil); strings.Contains(out, "keine berechtigung") != (deny == permWarp) {
			t.Errorf("ohne %s: terminalaus %s", deny, out)
		}
		l.twait()
	}
}

// Der Eingang lässt nur herein, was in der Regel nachgelesen und danach geprobt ist, und nur aus dem Konto des Zugangs.
func TestWarpTermProven(t *testing.T) {
	l := newTermLab(t)
	if err := l.topen(t); err != nil {
		t.Fatal(err)
	}
	in := func() []string {
		l.h.warpTermForget()
		out := []string{}
		for c := range l.h.warpTerm().warpGateNow(context.Background()).Terms {
			out = append(out, c)
		}
		slices.Sort(out)
		return out
	}
	if got := in(); !slices.Equal(got, []string{"c1.access", "c2.access"}) || !slices.Equal(l.tnow().Proven, []string{"tok1", "tok2"}) {
		t.Fatalf("nach dem Einschalten: %v %+v", got, l.tnow())
	}
	termC := "00000000-0000-7000-8000-00000000000c"
	l.setRows(termRow("1", termA), termRow("2", termB), termRow("3", termC))
	if got := in(); len(got) != 2 {
		t.Error("neues Terminal kommt vor der Prüfung herein:", got)
	}
	write := func() error {
		return l.h.warpTerm().warpLocked(context.Background(), func(ctx context.Context, c *warpState) error { return l.h.warpTerm().warpWriteAll(ctx, c) })
	}
	l.mu.Lock()
	l.out = func(int, warpState) warpOutside { return warpOutside{Err: "gestört"} }
	l.mu.Unlock()
	if err := write(); err == nil || len(in()) != 2 || len(l.ruleTokens()) != 3 {
		t.Errorf("Probe gescheitert, trotzdem herein: %v %v", err, in())
	}
	l.mu.Lock()
	l.out = nil
	l.mu.Unlock()
	if err := write(); err != nil || len(in()) != 3 {
		t.Errorf("nach der Probe: %v %v", err, in())
	}
	// Fremdes Konto zählt nie; ein bei Cloudflare entfernter Token fällt heraus und kommt nicht von selbst zurück.
	far := termRow("3", termC)
	far.Account = "anderes"
	l.setRows(termRow("1", termA), termRow("2", termB), far)
	if got := in(); len(got) != 2 {
		t.Error("Token aus fremdem Konto:", got)
	}
	l.setRows(termRow("1", termA), termRow("2", termB))
	check := func(d time.Duration) {
		l.h.warpTerm().warpOnce(context.Background(), time.Now().Add(d))
		l.twait()
		l.tmu.Lock()
		l.tstate.RuleAt = time.Now() // für den Eingang wieder die wirkliche Zeit
		l.tmu.Unlock()
	}
	check(6 * time.Minute)
	l.f.mu.Lock()
	all := slices.Clone(l.f.reusable[0].Include)
	l.f.reusable[0].Include = all[:1]
	l.f.mu.Unlock()
	check(12 * time.Minute)
	if got := in(); len(got) != 1 {
		t.Errorf("nicht mehr in der Regel, kommt noch herein: %v %+v", got, l.tnow())
	}
	l.f.mu.Lock()
	l.f.reusable[0].Include = all
	l.f.mu.Unlock()
	check(18 * time.Minute)
	if got := in(); len(got) != 1 {
		t.Errorf("von selbst wieder zugelassen: %v", got)
	}
}

// Beim Einschalten wird die Regel vor der letzten Probe nachgelesen; geprüft gilt erst, was danach auch geprobt ist.
func TestWarpTermOpenOrder(t *testing.T) {
	l := newTermLab(t)
	l.out = func(_ int, c warpState) warpOutside {
		if len(c.Proven) != 0 || len(l.tnow().Proven) != 0 {
			t.Error("vor der Probe schon als geprüft geführt")
		}
		return warpOutside{}
	}
	if err := l.topen(t); err != nil || !l.tnow().Open() || l.probes != 2 || len(l.tnow().Proven) != 2 {
		t.Fatalf("Reihenfolge: %v, %d Proben, %+v", err, l.probes, l.tnow())
	}
	// Ist die Regel schon vor der letzten Probe falsch, wird nicht mehr geprobt und nichts geöffnet.
	l = newTermLab(t)
	l.f.afterPut = func() { l.f.reusable[0].Decision = "bypass" }
	_ = l.topen(t)
	if l.tnow().Open() || l.probes != 1 || len(l.tnow().Proven) != 0 {
		t.Errorf("mit falscher Regel: %d Proben, %+v", l.probes, l.tnow())
	}
}

// Gehört der Stand zu einem anderen Tunnel (Kopie der Daten, früherer Token), ändert das Ausschalten dort nichts.
func TestWarpDropForeignTunnel(t *testing.T) {
	l := newWarpLab(t)
	if err := l.open(t); err != nil {
		t.Fatal(err)
	}
	l.set(func(c *warpState) { c.Tunnel = "produktion" })
	l.f.mu.Lock()
	for i := range l.f.records {
		if l.f.records[i].Name == "intern.firma.de" {
			l.f.records[i].Content = "produktion.cfargotunnel.com"
		}
	}
	l.f.calls = nil
	l.f.mu.Unlock()
	_ = l.h.warpCloseStart(context.Background(), "")
	l.wait()
	l.h.warpOnce(context.Background(), time.Now().Add(time.Hour))
	l.wait()
	l.f.mu.Lock()
	defer l.f.mu.Unlock()
	if len(l.f.calls) != 0 || len(l.f.records) != 2 {
		t.Errorf("fremder Tunnel geändert: %v %+v", l.f.calls, l.f.records)
	}
	if c := l.now(); c.Open() || !strings.Contains(c.CloseErr, "anderen Tunnel") {
		t.Errorf("nicht genannt: %q", c.CloseErr)
	}
}

func TestTerminalFailKeys(t *testing.T) {
	old := terminalFailLimit
	terminalFailLimit = newFailLimiter(5, 5*time.Minute)
	t.Cleanup(func() { terminalFailLimit = old })
	from := func(addr, cf string, v *warpVisit) *http.Request {
		r := httptest.NewRequest("POST", "/api/terminal/v1/pair", strings.NewReader("{}"))
		if r.RemoteAddr = addr + ":1"; cf != "" {
			r.Header.Set("Cf-Connecting-Ip", cf)
			r.Header.Set("X-Forwarded-For", cf)
		}
		if v != nil {
			r = r.WithContext(context.WithValue(r.Context(), warpCtxKey{}, *v))
		}
		return r
	}
	a, b := from("127.0.0.1", "203.0.113.1", nil), from("127.0.0.1", "203.0.113.2", nil)
	ta, tb := from("127.0.0.1", "203.0.113.1", &warpVisit{Device: termA}), from("127.0.0.1", "203.0.113.1", &warpVisit{Device: strings.ToUpper(termB)})
	lan := from("192.168.1.5", "", nil)
	now := time.Now()
	for range 5 {
		terminalFailLimit.fail(terminalFailKey(a), now)
	}
	if !terminalFailLimit.blocked(terminalFailKey(a), now) {
		t.Error("Angreifer nicht gebremst")
	}
	for name, r := range map[string]*http.Request{"andere Adresse": b, "Terminal hinter derselben Adresse": ta, "zweites Terminal": tb, "Haus": lan} {
		if terminalFailLimit.blocked(terminalFailKey(r), now) {
			t.Errorf("%s mitgesperrt", name)
		}
	}
	if terminalFailKey(ta) == terminalFailKey(tb) || terminalFailKey(from("127.0.0.1", "203.0.113.9", &warpVisit{Email: "a@firma.de"})) != "person:a@firma.de" {
		t.Error("Schlüssel je Gerät und Person")
	}
	// Koppeln: viele Adressen über Cloudflare geben zusammen nicht mehr Versuche, das Haus bleibt frei.
	h := &Handler{}
	for i := range 5 {
		for _, k := range terminalPairKeys(from("127.0.0.1", "198.51.100."+strconv.Itoa(i+1), nil)) {
			terminalFailLimit.fail(k, now)
		}
	}
	w := httptest.NewRecorder()
	h.TerminalPairAPI(w, from("127.0.0.1", "198.51.100.99", nil))
	if w.Code != http.StatusTooManyRequests {
		t.Errorf("Koppeln mit immer neuer Adresse nicht gebremst: %d", w.Code)
	}
	if slices.ContainsFunc(terminalPairKeys(lan), func(k string) bool { return terminalFailLimit.blocked(k, now) }) {
		t.Error("Koppeln im Haus mitgesperrt")
	}
	if got := adoptCardsNote(false, authNetConfig{TailnetOnly: true, CFTerminals: true}); !strings.Contains(got, "Tailnet") || !strings.Contains(got, "Cloudflare") {
		t.Errorf("Text nach der Übernahme: %q", got)
	}
}

// Was die Liste je Zustand anbietet.
func TestWarpTermOffers(t *testing.T) {
	now := time.Now()
	for name, tc := range map[string]struct {
		change                        func(*warpTermRow)
		renew, again, replace, unlist bool
	}{
		"in Ordnung":          {func(*warpTermRow) {}, true, false, false, false},
		"abgeschaltet":        {func(r *warpTermRow) { r.Off = true }, false, true, true, false},
		"unklar":              {func(r *warpTermRow) { r.Rotating, r.Err = now, warpTermUnsure }, false, false, true, false},
		"anderes Konto":       {func(r *warpTermRow) { r.Err = warpTermOtherAcc }, true, false, true, false},
		"gesperrt":            {func(r *warpTermRow) { r.Blocked = now }, false, false, false, false},
		"gesperrt, umbenannt": {func(r *warpTermRow) { r.Blocked, r.Err = now, warpTermRenamed }, false, false, false, true},
		"gesperrt, fern":      {func(r *warpTermRow) { r.Blocked, r.Err = now, warpTermFarAway }, false, false, false, true},
	} {
		r := termRow("1", termA)
		tc.change(&r)
		if v := warpTermShow("de", r, now); v.CanRenew != tc.renew || v.CanAgain != tc.again || v.CanReplace != tc.replace || v.CanDrop != tc.unlist {
			t.Errorf("%s: %+v", name, v)
		}
	}
	l := newTermLab(t)
	off, far := termRow("1", termA), termRow("2", termB)
	off.Off, far.Blocked, far.Err = true, now, warpTermFarAway
	l.setRows(off, far)
	out := warpSend(l.warpLab, l.h.WarpPage, warpPath, nil)
	for _, want := range []string{"/terminalwieder", "/terminalersetzen", "/terminalzeile", far.TokenName} {
		if !strings.Contains(out, want) {
			t.Errorf("%s fehlt auf der Seite", want)
		}
	}
}

func TestWarpTermStat(t *testing.T) {
	now := time.Now()
	soon, bad := termRow("1", termA), termRow("1", termA)
	soon.Expires, bad.Err = now.Add(5*24*time.Hour), "x"
	open := warpState{Phase: warpOpen, RuleAt: now}
	for i, tc := range []struct {
		r    []warpTermRow
		warn bool
		sub  string
	}{{[]warpTermRow{termRow("1", termA)}, false, "1 Terminals freigegeben"}, {[]warpTermRow{soon}, true, "1 Terminals laufen bald ab"}, {[]warpTermRow{bad}, true, "1 Terminals mit Problem"}} {
		if d := warpTermStat("de", open, tc.r, now); d.Warn != tc.warn || d.Sub != tc.sub || d.Value != "an" {
			t.Errorf("%d: %+v", i, d)
		}
	}
	// Liste, Widget und Meldung meinen dasselbe „bald“: 30 Tage, nach dem Erneuern 15 Tage vor dem Ende des alten Geheimnisses.
	renewed := termRow("1", termA)
	renewed.Version, renewed.Waiting, renewed.Expires, renewed.OldUntil = 2, true, now.Add(90*24*time.Hour), now.Add(29*24*time.Hour)
	late := renewed
	late.OldUntil = now.Add(10 * 24 * time.Hour)
	for i, tc := range []struct {
		r     warpTermRow
		soon  bool
		state string
	}{{termRow("1", termA), false, "ok"}, {soon, true, "warn"}, {renewed, false, "warn"}, {late, true, "warn"}, {bad, false, "warn"}} {
		if v := warpTermShow("de", tc.r, now); tc.r.Soon(now) != tc.soon || v.State != tc.state || strings.Contains(v.Text, "läuft bald ab") != tc.soon {
			t.Errorf("Liste %d: %+v", i, v)
		}
	}
}

// Ein gesperrtes Terminal erfährt es über Cloudflare: 401 mit JSON, aber nur bei der Statusabfrage, nur mit gültigem Nachweis und nur, wenn
// das PDH den Zugang selbst endgültig gesperrt hat. Sonst bleibt es bei der Seite mit 403, denn nach 401 löscht das Terminal sein Geheimnis.
func TestWarpTermTellsBlocked(t *testing.T) {
	l := newTermLab(t)
	sign := warpSigner(t, l.warpLab)
	l.h.warpTerms.gate.client = l.h.warpGate.client
	if err := l.topen(t); err != nil {
		t.Fatal(err)
	}
	if err := l.open(t); err != nil {
		t.Fatal(err)
	}
	proof := func(client string, change func(jwt.MapClaims)) string {
		return sign("", func(c jwt.MapClaims) {
			delete(c, "email")
			c["aud"], c["sub"], c["common_name"] = []string{l.tnow().AUD}, "", client
			if change != nil {
				change(c)
			}
		})
	}
	good := proof("c1.access", nil)
	status := func(proof string) *http.Request {
		r := termReq("GET", "/api/terminal/v1/device", proof)
		r.Header.Set("Authorization", "Bearer x")
		return r
	}
	ask := func(name string, r *http.Request, want int) {
		t.Helper()
		rec := httptest.NewRecorder()
		l.h.WarpMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(204)
		})).ServeHTTP(rec, r)
		body, kind := rec.Body.String(), rec.Header().Get("Content-Type")
		if rec.Code != want {
			t.Errorf("%s: %d statt %d", name, rec.Code, want)
		}
		switch rec.Code {
		case 401:
			var e struct{ Error, Code string }
			if json.Unmarshal(rec.Body.Bytes(), &e) != nil || e.Error == "" || e.Code != "cloudflare_gesperrt" || !strings.HasPrefix(kind, "application/json") || rec.Header().Get("Cache-Control") != "no-store" {
				t.Errorf("%s: Antwort %q %s", name, kind, body)
			}
		case 403:
			if !strings.HasPrefix(kind, "text/html") || r.Method != "HEAD" && !strings.Contains(body, "<title>PDH</title><h1>") {
				t.Errorf("%s: Seite %q %s", name, kind, body)
			}
		}
	}
	blocked := func() warpTermRow { r := termRow("1", termA); r.Blocked, r.Why = time.Now(), warpTermByHand; return r }
	other := termRow("2", termB)

	ask("gültig", status(good), 204)
	gone := blocked()
	gone.Device, gone.Active, gone.Why = "", false, warpTermGone
	swapped := blocked()
	swapped.Why = warpTermSwapped // und der neue ist inzwischen auch weg
	for name, row := range map[string]warpTermRow{"gesperrt": blocked(), "entkoppelt und gelöscht": gone, "ersetzt": swapped} {
		l.setRows(row, other)
		ask(name, status(good), 401)
	}

	// Nicht endgültig oder nicht eindeutig: nie 401.
	for name, change := range map[string]func(*warpTermRow){
		"abgelaufen":                  func(r *warpTermRow) { r.Expires = time.Now().Add(-time.Second) },
		"bei Cloudflare abgeschaltet": func(r *warpTermRow) { r.Off = true },
		"Konto gerade nicht aktiv":    func(r *warpTermRow) { r.Active = false },
		"gesperrt, anderes Konto":     func(r *warpTermRow) { r.Blocked, r.Why, r.Account = time.Now(), warpTermByHand, "acc9" },
		"gesperrt, ohne Kennung":      func(r *warpTermRow) { r.Blocked, r.Why, r.TokenID = time.Now(), warpTermByHand, "" },
		"abgelaufen und ersetzt":      func(r *warpTermRow) { r.Blocked, r.Why = time.Now(), warpTermExpired },
		"Anlegen abgebrochen":         func(r *warpTermRow) { r.Blocked, r.Why = time.Now(), warpTermHalf },
		"gesperrt ohne Grund":         func(r *warpTermRow) { r.Blocked = time.Now() },
	} {
		row := termRow("1", termA)
		change(&row)
		l.setRows(row, other)
		ask(name, status(good), 403)
	}
	l.setRows(other)
	ask("Zeile weggeräumt", status(good), 403)
	fresh := termRow("3", termA)
	l.setRows(blocked(), fresh, other)
	ask("ersetzt, neuer Zugang gilt", status(good), 403) // sonst löschte das Terminal auch den neuen, schon abgeholten
	twin := other
	twin.Client, twin.Blocked, twin.Why = "c1.access", time.Now(), warpTermByHand
	l.setRows(blocked(), twin)
	ask("doppelte Client-ID", status(good), 403)

	l.setRows(blocked(), other)
	for name, r := range map[string]*http.Request{
		"ohne Geheimnis":      termReq("GET", "/api/terminal/v1/device", good),
		"anderer Weg":         func() *http.Request { r := status(good); r.URL.Path = "/api/terminal/v1/functions"; return r }(),
		"Ereigniskanal":       func() *http.Request { r := status(good); r.URL.Path = "/terminal/events"; return r }(),
		"Schrägstrich":        func() *http.Request { r := status(good); r.URL.Path += "/"; return r }(),
		"POST":                func() *http.Request { r := status(good); r.Method = "POST"; return r }(),
		"HEAD":                func() *http.Request { r := status(good); r.Method = "HEAD"; return r }(),
		"Seite":               termReq("GET", "/terminal", good, l.cookie(t, sessionCookieName, map[string]any{"device": termA})),
		"ohne Nachweis":       status(""),
		"unbekannter Token":   status(proof("c9.access", nil)),
		"Nachweis abgelaufen": status(proof("c1.access", func(c jwt.MapClaims) { c["exp"] = time.Now().Add(-time.Hour).Unix() })),
		"andere Anwendung":    status(proof("c1.access", func(c jwt.MapClaims) { c["aud"] = []string{l.now().AUD} })),
		"Nachweis mit Person": status(proof("c1.access", func(c jwt.MapClaims) { c["sub"] = "s1" })),
		"nicht über den Tunnel": func() *http.Request {
			r := status(good)
			r.RemoteAddr = "192.168.1.30:4000"
			return r
		}(),
	} {
		ask(name, r, 403)
	}
	r := warpReq("intern.firma.de", good) // der Zugang der Personen
	r.URL.Path = "/api/terminal/v1/device"
	r.Header.Set("Authorization", "Bearer x")
	ask("Name der Personen", r, 403)

	// Stand oder Tabelle nicht lesbar, Zugang ruht oder schließt: 403.
	rows, store := l.h.warpTerms.rows, l.h.warpTerms.store
	l.h.warpTerms.rows = func() ([]warpTermRow, error) { return nil, errWarpMoved }
	ask("Tabelle nicht lesbar, alte Sicht", status(good), 403)
	l.h.warpTermForget()
	ask("Tabelle nicht lesbar", status(good), 403)
	l.h.warpTerms.rows = rows
	l.h.warpTermForget()
	ask("wieder lesbar", status(good), 401)
	l.h.warpTerms.store = func(*warpState) (warpState, error) { return warpState{}, errWarpMoved }
	ask("Stand nicht lesbar, alte Sicht", status(good), 403)
	l.h.warpTerms.store = store
	for name, change := range map[string]func(*warpState){
		"schließt":       func(c *warpState) { c.Phase = warpClosing },
		"ruht":           func(c *warpState) { c.CheckBad = warpProbeMax },
		"neue Anwendung": func(c *warpState) { c.AUD = "andere" },
	} {
		l.tmu.Lock()
		was := l.tstate
		change(&l.tstate)
		l.tmu.Unlock()
		ask(name, status(good), 403)
		l.tmu.Lock()
		l.tstate = was
		l.tmu.Unlock()
	}
	l.h.warpTerms.shut.Add(1)
	ask("wird gerade ausgeschaltet", status(good), 403)
	l.h.warpTerms.shut.Add(-1)
	ask("am Ende wieder", status(good), 401)
}

// Vor dem Einschalten steht da, was ein anderer Name für die Terminals bedeutet – sobald es einen bisherigen Namen gibt und eines ein
// Geheimnis dafür hat.
func TestWarpTermNameHint(t *testing.T) {
	l := newTermLab(t)
	page := func() string { return warpSend(l.warpLab, l.h.WarpPage, warpPath, nil) }
	const hint = `id="wp-term-name"`
	if strings.Contains(page(), hint) {
		t.Error("Hinweis auf einen anderen Namen, obwohl es noch nie einen gab")
	}
	l.tmu.Lock()
	l.tstate.ClosedAt = time.Now() // ausgeschaltet, Name schon freigegeben: Die Terminals haben ihn noch
	l.tmu.Unlock()
	if !strings.Contains(page(), hint) {
		t.Error("Hinweis fehlt nach dem Freigeben des Namens")
	}
	l.tmu.Lock()
	l.tstate.Host, l.tstate.ClosedAt = "terminal.firma.de", time.Time{}
	l.tmu.Unlock()
	if out := page(); strings.Count(out, hint) != 1 || !strings.Contains(out, "braucht jedes Terminal ein neues Geheimnis") {
		t.Error("Hinweis fehlt vor dem Einschalten")
	}
	renewed := termRow("1", termA)
	renewed.Version, renewed.Waiting, renewed.Confirmed = 2, true, time.Time{}
	l.setRows(renewed)
	if !strings.Contains(page(), hint) {
		t.Error("nach dem Erneuern hat das Terminal noch das alte Geheimnis")
	}
	waits, gone := termRow("1", termA), termRow("2", termB)
	waits.Waiting, waits.Confirmed, gone.Blocked = true, time.Time{}, time.Now()
	l.setRows(waits, gone)
	if strings.Contains(page(), hint) {
		t.Error("Hinweis, obwohl noch kein Terminal ein Geheimnis hat")
	}
}
