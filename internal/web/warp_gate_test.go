package web

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"pdh/internal/core/cfaccess"
	"pdh/internal/integrations/cloudflare"
)

type warpRT func(*http.Request) (*http.Response, error)

func (f warpRT) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// warpSigner: Schlüssel von Cloudflare, nachgestellt.
func warpSigner(t *testing.T, l *warpLab) func(mail string, change func(jwt.MapClaims)) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	set, _ := json.Marshal(map[string]any{"keys": []map[string]string{{"kid": "k1", "kty": "RSA", "alg": "RS256", "use": "sig",
		"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()), "e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes())}}})
	l.h.warpGate.client = &http.Client{Transport: warpRT(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != "https://firma.cloudflareaccess.com/cdn-cgi/access/certs" {
			t.Errorf("fremde Adresse %s", r.URL)
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(string(set)))}, nil
	})}
	return func(mail string, change func(jwt.MapClaims)) string {
		c := jwt.MapClaims{"iss": "https://firma.cloudflareaccess.com", "aud": []string{l.now().AUD}, "sub": "s1", "email": mail, "type": "app",
			"iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix()}
		if change != nil {
			change(c)
		}
		tok := jwt.NewWithClaims(jwt.SigningMethodRS256, c)
		tok.Header["kid"] = "k1"
		s, err := tok.SignedString(key)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
}

func warpReq(host, proof string) *http.Request {
	r := httptest.NewRequest("GET", "http://"+host+"/login", nil)
	r.RemoteAddr = "127.0.0.1:5000"
	r.Header.Set("Cf-Connecting-Ip", "192.168.1.20")
	r.Header.Set("Cf-Ray", "abc")
	r.Header.Set("X-Forwarded-For", "192.168.1.20")
	if proof != "" {
		r.Header.Set(cfaccess.Header, proof)
	}
	return r
}

func TestWarpGate(t *testing.T) {
	l := newWarpLab(t)
	if err := l.open(t); err != nil || !l.now().Open() {
		t.Fatal(err, l.now())
	}
	sign := warpSigner(t, l)
	good := sign("A@firma.de", nil)
	var seen *http.Request
	mw := l.h.WarpMiddleware(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { seen = r }))
	try := func(r *http.Request) (bool, string) {
		seen = nil
		rec := httptest.NewRecorder()
		mw.ServeHTTP(rec, r)
		if seen == nil && rec.Code != http.StatusForbidden {
			t.Errorf("abgewiesen mit %d", rec.Code)
		}
		return seen != nil, rec.Body.String()
	}
	if ok, body := try(warpReq("intern.firma.de", good)); !ok {
		t.Fatalf("gültiger Nachweis abgewiesen: %s", body)
	}
	v, _ := warpVisitOf(seen)
	if a, via := originAddr(seen); via != viaWarp || v.Email != "a@firma.de" || !a.IsValid() {
		t.Errorf("Herkunft %v %v %+v", a, via, v)
	}
	if rp, ok := l.h.passkeyRPFor(seen); !ok || rp.ID != "intern.firma.de" || rp.Origin != "https://intern.firma.de" {
		t.Errorf("Passkey-Adresse %+v", rp)
	}
	if l.h.HealthDetailAllowed(seen) {
		t.Error("Einzelheiten unter /health über Cloudflare")
	}
	if ok, _ := try(warpReq("Intern.Firma.de:443", good)); !ok {
		t.Error("Schreibweise des Namens")
	}

	double := warpReq("intern.firma.de", good)
	double.Header.Add(cfaccess.Header, good)
	direct := warpReq("intern.firma.de", good)
	direct.RemoteAddr = "192.168.1.20:5000"
	noCF := httptest.NewRequest("GET", "http://intern.firma.de/login", nil)
	noCF.RemoteAddr = "192.168.1.20:5000"
	noCF.Header.Set(cfaccess.Header, good)
	other, _ := rsa.GenerateKey(rand.Reader, 2048)
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{"iss": "https://firma.cloudflareaccess.com", "aud": l.now().AUD, "sub": "s", "email": "a@firma.de", "type": "app", "exp": time.Now().Add(time.Hour).Unix()})
	tok.Header["kid"] = "k1"
	forged, _ := tok.SignedString(other)
	for name, r := range map[string]*http.Request{
		"ohne Nachweis":    warpReq("intern.firma.de", ""),
		"Unsinn":           warpReq("intern.firma.de", "abc"),
		"doppelt":          double,
		"direkt":           direct,
		"im Haus":          noCF,
		"fremde Signatur":  warpReq("intern.firma.de", forged),
		"andere Anwendung": warpReq("intern.firma.de", sign("a@firma.de", func(c jwt.MapClaims) { c["aud"] = "ssh" })),
		"andere Firma":     warpReq("intern.firma.de", sign("a@firma.de", func(c jwt.MapClaims) { c["iss"] = "https://x.cloudflareaccess.com" })),
		"abgelaufen":       warpReq("intern.firma.de", sign("a@firma.de", func(c jwt.MapClaims) { c["exp"] = time.Now().Add(-5 * time.Minute).Unix() })),
		"Dienst-Token":     warpReq("intern.firma.de", sign("", func(c jwt.MapClaims) { c["sub"] = "" })),
		"nicht zugelassen": warpReq("intern.firma.de", sign("fremd@firma.de", nil)),
	} {
		if ok, body := try(r); ok || !strings.Contains(body, "Kein Zugang") {
			t.Errorf("%s: durchgelassen", name)
		}
	}

	// andere Namen bleiben, wie sie sind; ein mitgeschickter Nachweis ändert die Herkunft nicht
	if ok, _ := try(warpReq("pdh.firma.de", good)); !ok {
		t.Error("anderer Name gesperrt")
	}
	if _, via := originAddr(seen); via != viaCloudflare {
		t.Errorf("anderer Name mit Nachweis: %v", via)
	}

	l.setPeople("b@firma.de")
	if ok, _ := try(warpReq("intern.firma.de", good)); ok {
		t.Error("nach dem Entfernen noch zugelassen")
	}
	l.setPeople("a@firma.de")
	if ok, _ := try(warpReq("intern.firma.de", good)); !ok {
		t.Error("nach dem Zulassen gesperrt")
	}
	l.h.warpStop.Add(1)
	if ok, _ := try(warpReq("intern.firma.de", good)); ok {
		t.Error("beim Ausschalten noch offen")
	}
	l.h.warpStop.Add(-1)
	for name, fn := range map[string]func(c *warpState){
		"öffnet":    func(c *warpState) { c.Phase = warpOpening },
		"schliesst": func(c *warpState) { c.Phase = warpClosing },
		"ruht":      func(c *warpState) { c.Phase, c.RuleAt = warpOpen, time.Now().Add(-3*time.Hour) },
	} {
		old := l.now()
		l.set(fn)
		if ok, _ := try(warpReq("intern.firma.de", good)); ok {
			t.Errorf("%s: durchgelassen", name)
		}
		l.set(func(c *warpState) { *c = old })
	}
	_, _ = try(warpReq("intern.firma.de", good))
	l.mu.Lock()
	l.fail = errors.New("Datenbank weg")
	l.mu.Unlock()
	l.h.warpGateForget()
	if ok, _ := try(warpReq("intern.firma.de", good)); ok {
		t.Error("bei nicht lesbarem Stand durchgelassen")
	}
}

// Nach einem Neustart ohne lesbaren Stand ist der Name unbekannt: Was über Cloudflare kommt, bleibt draußen, mit und ohne
// Nachweis; nur die fest eingetragene öffentliche Adresse und das Haus nicht.
func TestWarpGateBlind(t *testing.T) {
	l := newWarpLab(t)
	l.mu.Lock()
	l.fail = errors.New("Datenbank weg")
	l.mu.Unlock()
	n := 0
	mw := l.h.WarpMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { n++ }))
	l.h.mailCfg.PublicURL = "https://pdh.firma.de"
	for _, proof := range []string{"abc", ""} {
		mw.ServeHTTP(httptest.NewRecorder(), warpReq("intern.firma.de", proof))
	}
	if n != 0 {
		t.Error("bei unbekanntem Stand durchgelassen")
	}
	mw.ServeHTTP(httptest.NewRecorder(), warpReq("pdh.firma.de", ""))
	home := httptest.NewRequest("GET", "http://192.168.1.5:8090/login", nil)
	home.RemoteAddr = "192.168.1.20:5000"
	mw.ServeHTTP(httptest.NewRecorder(), home)
	if n != 2 {
		t.Error("gewöhnliche Anfrage gesperrt")
	}
	// War der Stand schon einmal lesbar und nichts eingerichtet, stört ein Aussetzer niemanden
	l.mu.Lock()
	l.fail = nil
	l.mu.Unlock()
	l.h.warpGateForget()
	_ = l.h.warpGateNow(context.Background())
	l.mu.Lock()
	l.fail = errors.New("Datenbank weg")
	l.mu.Unlock()
	l.h.warpGateForget()
	mw.ServeHTTP(httptest.NewRecorder(), warpReq("andere.firma.de", ""))
	if n != 3 {
		t.Error("Aussetzer ohne eingerichteten Zugang sperrt andere Namen")
	}
}

// Nach dem Ausschalten bleibt der Name zu, auch wenn noch etwas dorthin führt; erst „Namen freigeben“ löst ihn.
func TestWarpNameStaysReserved(t *testing.T) {
	l := newWarpLab(t)
	if err := l.open(t); err != nil {
		t.Fatal(err)
	}
	l.h.warpCloseStart(context.Background(), "")
	l.wait()
	through := func() bool {
		ok := false
		l.h.WarpMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { ok = true })).ServeHTTP(httptest.NewRecorder(), warpReq("intern.firma.de", ""))
		return ok
	}
	if through() {
		t.Fatal("nach dem Ausschalten ohne Prüfung erreichbar")
	}
	ctx := context.Background()
	if l.h.warpGuard(ctx, "intern.firma.de", "") == nil {
		t.Error("reservierter Name lässt sich anders verwenden")
	}
	yes := func() error { return nil }
	l.f.mu.Lock()
	old := l.f.ingress
	l.f.ingress = append([]cloudflare.Ingress{{Hostname: "intern.firma.de", Service: "http://localhost:8090"}}, old...)
	l.f.mu.Unlock()
	if l.h.warpRelease(ctx, yes) == nil || through() {
		t.Error("freigegeben, obwohl der Tunnel noch hierher führt")
	}
	l.f.mu.Lock()
	l.f.ingress = old
	l.f.mu.Unlock()
	if err := l.h.warpRelease(ctx, func() error { return errors.New("falsch") }); err == nil || through() {
		t.Error("ohne Kennwort freigegeben")
	}
	if err := l.h.warpRelease(ctx, yes); err != nil || !through() || l.h.warpGuard(ctx, "intern.firma.de", "") != nil {
		t.Error("nicht freigegeben", err)
	}
	// Wechselt der Name, bleibt der alte reserviert
	l = newWarpLab(t)
	l.set(func(c *warpState) { c.Host = "alt.firma.de" })
	if err := l.open(t); err != nil || !slices.Equal(l.now().reserved(), []string{"intern.firma.de", "alt.firma.de"}) {
		t.Error(err, l.now().reserved())
	}
}

// Eine Person wird entfernt, während der Eingang gerade liest: Die überholte Sicht lässt sie nicht mehr herein.
func TestWarpGateDropsStaleView(t *testing.T) {
	l := newWarpLab(t)
	if err := l.open(t); err != nil {
		t.Fatal(err)
	}
	people := l.h.warpPeopleHook
	first := true
	l.h.warpPeopleHook = func() []warpPerson {
		ps := people()
		if first {
			first = false
			l.setPeople("b@firma.de")
		}
		return ps
	}
	l.h.warpGateForget()
	if v := l.h.warpGateNow(context.Background()); !slices.Equal(v.Emails, []string{"b@firma.de"}) {
		t.Errorf("überholte Sicht: %+v", v.Emails)
	}
}

// Schlüsseladresse ausgefallen: geschlossen, nicht offen.
func TestWarpGateKeysDown(t *testing.T) {
	l := newWarpLab(t)
	if err := l.open(t); err != nil {
		t.Fatal(err)
	}
	proof := warpSigner(t, l)("a@firma.de", nil)
	l.h.warpGate.client = &http.Client{Transport: warpRT(func(*http.Request) (*http.Response, error) { return nil, errors.New("weg") })}
	rec := httptest.NewRecorder()
	l.h.WarpMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("durchgelassen") })).ServeHTTP(rec, warpReq("intern.firma.de", proof))
	if rec.Code != 403 || !strings.Contains(rec.Body.String(), "gerade nicht prüfen") {
		t.Error(rec.Code, rec.Body.String())
	}
}

// Die Herkunft ist nie Firmennetz, Tailnet oder Kartennetz, egal welche Adresse das Gerät hat.
func TestWarpOriginNeverInside(t *testing.T) {
	all := []namedPrefix{{Name: "alles", P: netip.MustParsePrefix("0.0.0.0/0")}}
	for _, a := range []string{"192.168.1.20", "10.10.0.5", "100.96.0.7", "100.101.1.2", "127.0.0.1", "8.8.8.8"} {
		o := classifyOrigin(netip.MustParseAddr(a), viaWarp, authNetConfig{Inside: all, Cards: all})
		if o.Inside || o.Tailnet || o.CardNet || o.Via != viaWarp {
			t.Errorf("%s: %+v", a, o)
		}
	}
	if o := classifyOrigin(netip.MustParseAddr("192.168.1.20"), viaWarp, authNetConfig{}); o.Inside {
		t.Error("ohne Einstellung innerhalb")
	}
}

// ── Probe von außen ───────────────────────────────────────────────────────

func TestWarpProbeOutside(t *testing.T) {
	var answer func(w http.ResponseWriter, r *http.Request)
	edge := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { answer(w, r) }))
	defer edge.Close()
	ip := "127.0.0.1"
	doh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("name") != "example.com" {
			t.Errorf("Name %q", r.URL.Query().Get("name"))
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"Answer": []map[string]any{{"type": 1, "data": ip}}})
	}))
	defer doh.Close()
	u, _ := url.Parse(edge.URL)
	_, port, _ := net.SplitHostPort(u.Host)
	o1, o2, o3, o4 := warpDoH, warpEdgePort, warpRoots, warpAnyIP
	defer func() { warpDoH, warpEdgePort, warpRoots, warpAnyIP = o1, o2, o3, o4 }()
	warpDoH, warpEdgePort, warpAnyIP = doh.URL, port, true
	warpRoots = &tls.Config{RootCAs: edge.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs}

	h := &Handler{}
	c := warpState{Host: "example.com", Team: "firma"} // auf diesen Namen lautet das Zertifikat des Testservers
	login := func(w http.ResponseWriter, team string) {
		w.Header().Set("CF-Ray", "x")
		w.Header().Set("Location", "https://"+team+".cloudflareaccess.com/cdn-cgi/access/login/x")
		w.WriteHeader(302)
	}
	answer = func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(cfaccess.Header) != "" {
			w.Header().Set("CF-Ray", "x")
			w.Header().Set("Cf-Access-Domain", "example.com")
			w.WriteHeader(403)
			return
		}
		login(w, "firma")
	}
	if g := h.warpProbe(context.Background(), c); g != (warpOutside{}) {
		t.Errorf("Anmeldung davor: %+v", g)
	}
	for name, fn := range map[string]func(http.ResponseWriter, *http.Request){
		"Seite des PDH": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("CF-Ray", "x")
			_, _ = w.Write([]byte("PDH"))
		},
		"nicht Cloudflare": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", "https://firma.cloudflareaccess.com/")
			w.WriteHeader(302)
		},
		"fremde Firma": func(w http.ResponseWriter, _ *http.Request) { login(w, "fremd") },
		"403 des PDH":  func(w http.ResponseWriter, _ *http.Request) { w.Header().Set("CF-Ray", "x"); w.WriteHeader(403) },
		"nur ein Weg offen": func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/mcp" {
				w.WriteHeader(401)
				return
			}
			login(w, "firma")
		},
		"nur mit Unfug offen": func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get(cfaccess.Header) != "" {
				return
			}
			login(w, "firma")
		},
	} {
		answer = fn
		if g := h.warpProbe(context.Background(), c); !g.Open || g.Err == "" {
			t.Errorf("%s: %+v", name, g)
		}
	}
	block := func(head, body string) func(http.ResponseWriter, *http.Request) {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("CF-Ray", "x")
			w.Header().Set("Cf-Mitigated", head)
			w.WriteHeader(403)
			_, _ = w.Write([]byte(body))
		}
	}
	for name, fn := range map[string]func(http.ResponseWriter, *http.Request){
		"Bot-Prüfung": block("challenge", "Just a moment"), "Firewall-Regel": block("", `<div id="cf-error-details">Sorry</div>`), "kurze Sperre": block("", "error code: 1020"),
		"Bot-Prüfung mit 200": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("CF-Ray", "x")
			w.Header().Set("Cf-Mitigated", "challenge")
		},
		"Bot-Prüfung ohne CF-Ray": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Cf-Mitigated", "challenge")
			w.WriteHeader(403)
		},
	} {
		answer = fn
		if g := h.warpProbe(context.Background(), c); g.Open || !strings.Contains(g.Err, "Firewall-Regel") {
			t.Errorf("%s: %+v", name, g)
		}
	}
	answer = func(w http.ResponseWriter, r *http.Request) { // Bot-Prüfung vorn, aber ein Weg ist offen
		if r.URL.Path == "/mcp" {
			w.Header().Set("CF-Ray", "x")
			return
		}
		block("challenge", "")(w, r)
	}
	if g := h.warpProbe(context.Background(), c); !g.Open {
		t.Errorf("offener Weg hinter der Bot-Prüfung übersehen: %+v", g)
	}
	answer = func(w http.ResponseWriter, _ *http.Request) { w.Header().Set("CF-Ray", "x"); w.WriteHeader(530) }
	if g := h.warpProbe(context.Background(), c); g.Open || g.Err == "" {
		t.Errorf("Störung: %+v", g)
	}
	warpAnyIP = false
	if g := h.warpProbe(context.Background(), c); g.Open || !strings.Contains(g.Err, "im Haus") {
		t.Errorf("Adresse im Haus: %+v", g)
	}
	warpAnyIP, warpRoots = true, nil
	if g := h.warpProbe(context.Background(), c); g.Open || !strings.Contains(g.Err, "Zertifikat") {
		t.Errorf("Zertifikat: %+v", g)
	}
}
