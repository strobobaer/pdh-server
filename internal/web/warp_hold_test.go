package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/gorilla/websocket"

	"pdh/internal/core/cfaccess"
	"pdh/internal/integrations/cloudflare"
)

// warpFast: kurze Fristen für offene Verbindungen.
func warpFast(t *testing.T) {
	a, b := warpHoldEvery, warpHoldGrace
	warpHoldEvery, warpHoldGrace = 10*time.Millisecond, 150*time.Millisecond
	t.Cleanup(func() { warpHoldEvery, warpHoldGrace = a, b })
}

// warpLive öffnet eine Verbindung durch den Eingang; ended schließt, wenn ihr Kontext endet.
func warpLive(t *testing.T, l *warpLab, proof, accept string) (ended chan struct{}) {
	t.Helper()
	ended = make(chan struct{})
	in := make(chan struct{})
	base, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	r := warpReq("intern.firma.de", proof).WithContext(base)
	if accept != "" {
		r.Header.Set("Accept", accept)
	}
	go l.h.WarpMiddleware(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		close(in)
		<-r.Context().Done()
		if base.Err() == nil {
			close(ended)
		}
	})).ServeHTTP(httptest.NewRecorder(), r)
	select {
	case <-in:
	case <-time.After(5 * time.Second):
		t.Fatal("gültiger Nachweis kommt nicht herein")
	}
	return ended
}

func warpEnds(ch chan struct{}, d time.Duration) bool {
	select {
	case <-ch:
		return true
	case <-time.After(d):
		return false
	}
}

// Offene Ereignisströme enden, sobald die Person nicht mehr hereinkäme, auch ohne neue Anfrage.
func TestWarpLiveEnds(t *testing.T) {
	const stream = "text/event-stream"
	for name, act := range map[string]func(l *warpLab){
		"ausgeschaltet": func(l *warpLab) { _ = l.h.warpCloseStart(context.Background(), "") },
		"Ausschalten nicht gespeichert": func(l *warpLab) {
			l.mu.Lock()
			l.fail = errors.New("Datenbank weg")
			l.mu.Unlock()
			_ = l.h.warpCloseStart(context.Background(), "")
		},
		"Person entfernt": func(l *warpLab) { l.setPeople("b@firma.de") },
		"ruht":            func(l *warpLab) { l.set(func(c *warpState) { c.CheckBad = warpProbeMax }) },
		"neu eingerichtet": func(l *warpLab) {
			l.set(func(c *warpState) { c.AUD = "andere" })
		},
	} {
		t.Run(name, func(t *testing.T) {
			warpFast(t)
			l := newWarpLab(t)
			if err := l.open(t); err != nil {
				t.Fatal(err)
			}
			live := warpLive(t, l, warpSigner(t, l)("a@firma.de", nil), stream)
			if warpEnds(live, 80*time.Millisecond) {
				t.Fatal("endet ohne Grund")
			}
			act(l)
			if !warpEnds(live, 3*time.Second) {
				t.Error("Verbindung läuft weiter")
			}
			l.wait()
		})
	}
}

// Der Nachweis läuft ab, während die Verbindung offen ist (die Uhr-Toleranz zählt mit).
func TestWarpLiveExpires(t *testing.T) {
	warpFast(t)
	l := newWarpLab(t)
	if err := l.open(t); err != nil {
		t.Fatal(err)
	}
	proof := warpSigner(t, l)("a@firma.de", func(c jwt.MapClaims) { c["exp"] = time.Now().Add(2*time.Second - cfaccess.Leeway).Unix() })
	if !warpEnds(warpLive(t, l, proof, "text/event-stream"), 5*time.Second) {
		t.Error("Verbindung überlebt den Nachweis")
	}
}

// Rollentausch: Die Verbindungen am abgelösten Server enden.
func TestWarpLiveRoleSwap(t *testing.T) {
	warpFast(t)
	a, _, active := warpPair(t)
	if err := a.open(t); err != nil || !a.now().Open() {
		t.Fatal(err, a.now())
	}
	live := warpLive(t, a, warpSigner(t, a)("a@firma.de", nil), "text/event-stream")
	active("b")
	a.h.warpGateForget() // sonst nach höchstens fünf Sekunden
	if !warpEnds(live, 3*time.Second) {
		t.Error("Verbindung am abgelösten Server läuft weiter")
	}
}

// again: Personen entfernt und gleich wieder zugelassen, ohne dass den Zwischenstand jemand sieht.
func (l *warpLab) again() {
	l.mu.Lock()
	for i := range l.people {
		l.people[i].AddedAt = l.people[i].AddedAt.Add(time.Second)
	}
	l.mu.Unlock()
	l.h.warpGateForget()
}

// Wird eine Person entfernt und sofort wieder zugelassen oder der Zugang aus- und wieder eingeschaltet, endet die alte Verbindung.
func TestWarpLiveRevokedAndBack(t *testing.T) {
	for name, act := range map[string]func(l *warpLab){
		"Person":  (*warpLab).again,
		"Zugang":  func(l *warpLab) { l.set(func(c *warpState) { c.At = c.At.Add(time.Second) }) },
		"während": nil,
	} {
		t.Run(name, func(t *testing.T) {
			warpFast(t)
			l := newWarpLab(t)
			if err := l.open(t); err != nil {
				t.Fatal(err)
			}
			proof := warpSigner(t, l)("a@firma.de", nil)
			if act != nil {
				live := warpLive(t, l, proof, "text/event-stream")
				if act(l); !warpEnds(live, 2*time.Second) {
					t.Error("alte Verbindung läuft weiter")
				}
				return
			}
			// Widerruf, während der Nachweis geprüft wird: Die Seite startet gar nicht erst
			keys := l.h.warpGate.client.Transport
			l.h.warpGate.client.Transport = warpRT(func(r *http.Request) (*http.Response, error) { l.again(); return keys.RoundTrip(r) })
			for _, accept := range []string{"text/event-stream", ""} {
				l.h.warpGate.ver = nil
				r := warpReq("intern.firma.de", proof)
				r.Header.Set("Accept", accept)
				w := httptest.NewRecorder()
				l.h.WarpMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Errorf("%q: Seite gestartet", accept) })).ServeHTTP(w, r)
				if w.Code != http.StatusForbidden {
					t.Errorf("%q: %d", accept, w.Code)
				}
			}
			w := httptest.NewRecorder() // die neue Zulassung gilt
			if l.h.WarpMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })).ServeHTTP(w, warpReq("intern.firma.de", proof)); w.Code != 204 {
				t.Errorf("neue Zulassung: %d", w.Code)
			}
		})
	}
}

// Lässt sich der Stand nicht lesen, endet die Verbindung; niemand weiß dann, ob die Zulassung noch gilt.
func TestWarpLiveBlind(t *testing.T) {
	warpFast(t)
	l := newWarpLab(t)
	if err := l.open(t); err != nil {
		t.Fatal(err)
	}
	live := warpLive(t, l, warpSigner(t, l)("a@firma.de", nil), "text/event-stream")
	l.mu.Lock()
	l.fail = errors.New("Datenbank weg")
	l.mu.Unlock()
	l.h.warpGateForget()
	if !warpEnds(live, 2*time.Second) {
		t.Error("bleibt ohne lesbaren Stand offen")
	}
}

// Hängt das Lesen gerade, endet die Verbindung trotzdem mit dem Nachweis.
func TestWarpLiveExpiresWhileReading(t *testing.T) {
	warpFast(t)
	l := newWarpLab(t)
	if err := l.open(t); err != nil {
		t.Fatal(err)
	}
	proof := warpSigner(t, l)("a@firma.de", func(c jwt.MapClaims) { c["exp"] = time.Now().Add(2*time.Second - cfaccess.Leeway).Unix() })
	live := warpLive(t, l, proof, "text/event-stream")
	l.mu.Lock() // die Datenbank antwortet nicht
	l.h.warpGateForget()
	ok := warpEnds(live, 4*time.Second)
	l.mu.Unlock()
	if !ok {
		t.Error("Verbindung überlebt den Nachweis")
	}
}

// Eine gewöhnliche Anfrage läuft zu Ende, etwa das Ausschalten selbst; endlos hält auch sie nicht offen.
func TestWarpLiveOrdinary(t *testing.T) {
	warpFast(t)
	l := newWarpLab(t)
	if err := l.open(t); err != nil {
		t.Fatal(err)
	}
	live := warpLive(t, l, warpSigner(t, l)("a@firma.de", nil), "")
	l.setPeople("b@firma.de")
	if warpEnds(live, 60*time.Millisecond) {
		t.Error("laufende Anfrage abgebrochen")
	}
	if !warpEnds(live, 3*time.Second) {
		t.Error("ohne Kennzeichen als Ereignisstrom bleibt die Verbindung offen")
	}
}

// WebSocket über einen echten Server: Der Kontext überlebt die Übernahme der Verbindung und endet mit der Zulassung.
func TestWarpLiveWebSocket(t *testing.T) {
	warpFast(t)
	l := newWarpLab(t)
	if err := l.open(t); err != nil {
		t.Fatal(err)
	}
	up := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	srv := httptest.NewServer(l.h.WarpMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer ws.Close()
		_ = ws.WriteMessage(websocket.TextMessage, []byte("da"))
		<-r.Context().Done() // so warten HMI und die Weiterleitung an andere Dienste
	})))
	defer srv.Close()
	hd := http.Header{"Host": {"intern.firma.de"}, "Cf-Connecting-Ip": {"192.0.2.7"}, "Cf-Ray": {"x"}}
	hd.Set(cfaccess.Header, warpSigner(t, l)("a@firma.de", nil))
	ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), hd)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	if _, b, err := ws.ReadMessage(); err != nil || string(b) != "da" {
		t.Fatal(string(b), err)
	}
	ended := make(chan struct{})
	go func() { _, _, _ = ws.ReadMessage(); close(ended) }()
	if warpEnds(ended, 100*time.Millisecond) {
		t.Fatal("endet ohne Grund")
	}
	l.setPeople("b@firma.de")
	if !warpEnds(ended, 3*time.Second) {
		t.Error("WebSocket läuft nach dem Entfernen weiter")
	}
}

// Führt unter dem Namen noch etwas hierher, das nicht mehr als eigen zu erkennen ist, bleibt die Anmeldung davor stehen.
func TestWarpKeepsLoginBeforeForeignPath(t *testing.T) {
	for name, c := range map[string]struct {
		change, undo func(f *warpFake)
		want         string
	}{
		"Ziel ohne Prüfung": {
			func(f *warpFake) { f.ingress[1].OriginRequest = nil },
			func(f *warpFake) { f.ingress = append(f.ingress[:1:1], f.ingress[2:]...) }, "Ziel im Tunnel „intern.firma.de“"},
		"DNS ohne Vermerk": {
			func(f *warpFake) { f.records[1].Comment = "" },
			func(f *warpFake) { f.records = f.records[:1] }, "DNS-Eintrag „intern.firma.de“"},
		"Umweg und Platzhalter": {
			func(f *warpFake) {
				f.records = append(f.records[:1:1], cloudflare.Record{ID: "u", Type: "CNAME", Name: "intern.firma.de", Content: "alias.firma.de"},
					cloudflare.Record{ID: "v", Type: "CNAME", Name: "alias.firma.de", Content: "tun1.cfargotunnel.com"})
				f.ingress = append([]cloudflare.Ingress{{Hostname: "*.firma.de", Service: "http://localhost:8090"}}, f.ingress...)
			},
			func(f *warpFake) { f.records, f.ingress = f.records[:1], f.ingress[1:] }, "Ziel im Tunnel „*.firma.de“"},
	} {
		t.Run(name, func(t *testing.T) {
			l := newWarpLab(t)
			if err := l.open(t); err != nil {
				t.Fatal(err)
			}
			do := func(fn func(*warpFake)) { l.f.mu.Lock(); fn(l.f); l.f.mu.Unlock() }
			do(c.change)
			_ = l.h.warpCloseStart(context.Background(), "")
			l.wait()
			s := l.now()
			if s.Phase != warpClosing || !strings.Contains(s.CloseErr, c.want) || len(l.f.apps) != 1 || len(l.f.reusable) != 1 {
				t.Fatalf("Anmeldung entfernt oder nicht gemeldet: %+v, Anwendungen %+v", s, l.f.apps)
			}
			if !strings.Contains(l.say(), c.want) {
				t.Errorf("Nachricht: %s", l.say())
			}
			do(c.undo) // von Hand entfernt: Der Lauf räumt den Rest ab
			l.h.warpOnce(context.Background(), time.Now())
			if l.now().Active() {
				t.Errorf("nicht nachgeholt: %+v", l.now())
			}
			l.clean(t)
		})
	}
}

// Umwege: Platzhalter im Tunnel und im DNS, die letzte Regel für alles, andere Namen. Es zählt nur ein Weg, der ganz offen ist.
func TestWarpPathsRoundabout(t *testing.T) {
	const tun = "tun1.cfargotunnel.com"
	in := func(host, path, service string) cloudflare.Ingress {
		return cloudflare.Ingress{Hostname: host, Path: path, Service: service}
	}
	cn := func(name, to string) cloudflare.Record {
		return cloudflare.Record{Type: "CNAME", Name: name, Content: to}
	}
	end, wild := in("", "", "http_status:404"), in("*.firma.de", "", "http://localhost:8090")
	for name, c := range map[string]struct {
		in   []cloudflare.Ingress
		recs []cloudflare.Record
		want string
	}{
		"Platzhalter und Umweg":           {[]cloudflare.Ingress{wild, end}, []cloudflare.Record{cn("intern.firma.de", "alias.firma.de"), cn("alias.firma.de", tun)}, "DNS-Eintrag „intern.firma.de“|Ziel im Tunnel „*.firma.de“"},
		"Umweg über zwei Namen":           {[]cloudflare.Ingress{wild, end}, []cloudflare.Record{cn("Intern.firma.de.", "a.firma.de."), cn("a.firma.de", "b.firma.de"), cn("b.firma.de", tun)}, "DNS-Eintrag „Intern.firma.de.“|Ziel im Tunnel „*.firma.de“"},
		"Platzhalter an beiden Stellen":   {[]cloudflare.Ingress{wild, end}, []cloudflare.Record{cn("*.firma.de", tun)}, "Ziel im Tunnel „*.firma.de“|DNS-Eintrag „*.firma.de“"},
		"letzte Regel für alles":          {[]cloudflare.Ingress{in("", "", "http://localhost:8090")}, []cloudflare.Record{cn("*.firma.de", tun)}, "Ziel im Tunnel „alle übrigen Namen“|DNS-Eintrag „*.firma.de“"},
		"fremde Domain":                   {[]cloudflare.Ingress{wild, end}, []cloudflare.Record{cn("intern.firma.de", "x.anders.org")}, "Ziel im Tunnel „*.firma.de“|DNS-Eintrag „intern.firma.de“"},
		"Kreis":                           {[]cloudflare.Ingress{wild, end}, []cloudflare.Record{cn("intern.firma.de", "a.firma.de"), cn("a.firma.de", "intern.firma.de")}, "Ziel im Tunnel „*.firma.de“|DNS-Eintrag „intern.firma.de“"},
		"nur ein Pfad":                    {[]cloudflare.Ingress{in("intern.firma.de", "/a", "http_status:404"), wild, end}, []cloudflare.Record{cn("*.firma.de", tun)}, "Ziel im Tunnel „*.firma.de“|DNS-Eintrag „*.firma.de“"},
		"kein DNS":                        {[]cloudflare.Ingress{wild, end}, nil, ""},
		"DNS ohne Ziel":                   {[]cloudflare.Ingress{end}, []cloudflare.Record{cn("*.firma.de", tun)}, ""},
		"eigener Eintrag geht vor":        {[]cloudflare.Ingress{wild, end}, []cloudflare.Record{cn("*.firma.de", tun), {Type: "A", Name: "intern.firma.de", Content: "192.0.2.1"}}, ""},
		"anderer Tunnel":                  {[]cloudflare.Ingress{wild, end}, []cloudflare.Record{cn("*.firma.de", "tun2.cfargotunnel.com")}, ""},
		"im Tunnel ausdrücklich gesperrt": {[]cloudflare.Ingress{in("intern.firma.de", "", "http_status:404"), wild, end}, []cloudflare.Record{cn("*.firma.de", tun)}, ""},
	} {
		if got := strings.Join(warpPaths([]string{"intern.firma.de"}, "firma.de", c.in, c.recs, "tun1"), "|"); got != c.want {
			t.Errorf("%s: %q, erwartet %q", name, got, c.want)
		}
	}
}

// Steht so ein Umweg beim Einschalten schon da, wird nichts angelegt: Der Zugang ließe sich sonst nie ganz abbauen.
func TestWarpOpenRefusesRoundabout(t *testing.T) {
	l := newWarpLab(t)
	l.f.ingress[1].Service = "http://localhost:8090"
	l.f.records = append(l.f.records, cloudflare.Record{ID: "w", Type: "CNAME", Name: "*.firma.de", Content: "tun1.cfargotunnel.com"})
	_ = l.open(t)
	if c := l.now(); c.Active() || !strings.Contains(c.Err, "*.firma.de") || len(l.f.apps)+len(l.f.reusable) != 0 {
		t.Errorf("%+v, Anwendungen %+v", c, l.f.apps)
	}
}

// Ist Cloudflare beim Freigeben nicht eingerichtet, bleibt ein gemeldeter Rest gemeldet, auch wenn später wieder nachgesehen wird.
func TestWarpReleaseKeepsLooking(t *testing.T) {
	l := newWarpLab(t)
	ctx, later := context.Background(), time.Now().Add(48*time.Hour)
	if err := l.open(t); err != nil {
		t.Fatal(err)
	}
	_ = l.h.warpCloseStart(ctx, "")
	l.wait()
	do := func(fn func()) { l.f.mu.Lock(); fn(); l.f.mu.Unlock() }
	do(func() {
		l.f.records = append(l.f.records, cloudflare.Record{ID: "x", Type: "CNAME", Name: "intern.firma.de", Content: "tun1.cfargotunnel.com"})
	})
	l.h.warpOnce(ctx, later)
	const want = "DNS-Eintrag „intern.firma.de“"
	if got := strings.Join(l.now().Rest, "|"); got != want {
		t.Fatal(got)
	}
	hook := l.h.sshCFHook
	l.h.sshCFHook = func(context.Context) (*cfAccess, error) { return nil, cfNotSetUp("API-Token fehlt") }
	if err := l.h.warpRelease(ctx, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	l.h.warpOnce(ctx, later)
	l.h.sshCFHook = hook
	l.h.warpOnce(ctx, later)
	if got := strings.Join(l.now().Rest, "|"); got != want {
		t.Errorf("Rest verschwunden: %q", got)
	}
	do(func() { l.f.records = l.f.records[:len(l.f.records)-1] })
	l.h.warpOnce(ctx, later.Add(48*time.Hour))
	if c := l.now(); len(c.Rest)+len(c.Look) != 0 {
		t.Errorf("nach dem Entfernen: %v %v", c.Rest, c.Look)
	}
}

// Nach dem Ausschalten meldet der Lauf auch Unmarkiertes unter einem reservierten Namen.
func TestWarpRestByName(t *testing.T) {
	l := newWarpLab(t)
	if err := l.open(t); err != nil {
		t.Fatal(err)
	}
	_ = l.h.warpCloseStart(context.Background(), "")
	l.wait()
	l.f.mu.Lock()
	l.f.ingress = append([]cloudflare.Ingress{{Hostname: "Intern.firma.de", Service: "http://localhost:8090"}}, l.f.ingress...)
	l.f.records = append(l.f.records, cloudflare.Record{ID: "x", Type: "CNAME", Name: "intern.firma.de", Content: "tun1.cfargotunnel.com"},
		cloudflare.Record{ID: "y", Type: "A", Name: "intern.firma.de", Content: "192.0.2.1"})
	l.f.mu.Unlock()
	l.h.warpOnce(context.Background(), time.Now().Add(48*time.Hour))
	if got := strings.Join(l.now().Rest, "|"); got != "DNS-Eintrag „intern.firma.de“|Ziel im Tunnel „Intern.firma.de“" {
		t.Errorf("Reste: %s", got)
	}
	// Von Hand entfernt und der Name freigegeben: Die Meldung verschwindet beim nächsten Lauf, nicht erst am nächsten Tag
	l.f.mu.Lock()
	l.f.ingress, l.f.records = l.f.ingress[1:], l.f.records[:len(l.f.records)-2]
	l.f.mu.Unlock()
	if err := l.h.warpRelease(context.Background(), func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	l.h.warpOnce(context.Background(), time.Now())
	if got := l.now().Rest; len(got) != 0 {
		t.Errorf("Meldung bleibt nach dem Freigeben stehen: %v", got)
	}
}

// Die DNS-Seite lässt den Eintrag des Zugangs in Ruhe und behält bei allen anderen den Vermerk.
func TestWarpGuardsDNS(t *testing.T) {
	l := newWarpLab(t)
	if err := l.open(t); err != nil {
		t.Fatal(err)
	}
	l.f.mu.Lock()
	id, other := strings.Repeat("a", 32), strings.Repeat("b", 32)
	l.f.records[1].ID, l.f.records[0].ID = id, other
	l.f.records[0].Comment = "PDH: Tunnel"
	l.f.mu.Unlock()
	send := func(v url.Values) { _ = sshPost(l.h, l.h.CloudflareDNSWeb, "/admin/server-config/cloudflare/dns", v) }
	send(url.Values{"action": {"save"}, "id": {id}, "type": {"CNAME"}, "name": {"intern"}, "content": {"tun1.cfargotunnel.com"}})
	send(url.Values{"action": {"save"}, "id": {id}, "type": {"CNAME"}, "name": {"neu"}, "content": {"tun1.cfargotunnel.com"}})
	send(url.Values{"action": {"save"}, "type": {"A"}, "name": {"intern"}, "content": {"192.0.2.1"}})
	send(url.Values{"action": {"delete"}, "id": {id}})
	l.f.mu.Lock()
	if len(l.f.records) != 2 || l.f.records[1].Name != "intern.firma.de" || !l.now().ownRecord(l.f.records[1]) {
		t.Errorf("Eintrag des Zugangs verändert: %+v", l.f.records)
	}
	l.f.mu.Unlock()
	send(url.Values{"action": {"save"}, "id": {other}, "type": {"CNAME"}, "name": {"pdh"}, "content": {"ziel.firma.de"}})
	if r := l.f.records[0]; r.Content != "ziel.firma.de" || r.Comment != "PDH: Tunnel" {
		t.Errorf("Vermerk verloren: %+v", r)
	}
}

// Läuft das PDH am Server mit https, prüft der Tunnel dessen selbst ausgestelltes Zertifikat nicht; die Anmeldung bleibt Pflicht.
func TestWarpHTTPSOrigin(t *testing.T) {
	for service, want := range map[string]bool{"https://127.0.0.1:8443": true, "http://127.0.0.1:8090": false} {
		l := newWarpLab(t)
		a, _ := l.h.sshAccess(context.Background())
		if err := l.h.warpPutIngress(context.Background(), a, warpState{Host: "intern.firma.de", Account: "acc1", Tunnel: "tun1", Team: "firma", AUD: "x"}, service); err != nil {
			t.Fatal(err)
		}
		x := l.f.ingress[1]
		if x.Service != service || x.NoTLSVerify() != want || !x.Access().Required || len(x.Access().AudTag) != 1 {
			raw, _ := json.Marshal(x)
			t.Errorf("%s: %s", service, raw)
		}
	}
}

// Ein Name der Cloudflare-Geräte wird nie zur Adresse des PDH, auch nicht nach dem Ausschalten.
func TestWarpNameNotPublic(t *testing.T) {
	l := newWarpLab(t)
	ctx := context.Background()
	if err := l.open(t); err != nil {
		t.Fatal(err)
	}
	check := func(when string) {
		for k, v := range map[string]string{cfHostKey: "intern.firma.de", "PDH_PUBLIC_URL": "https://Intern.firma.de:443/"} {
			if l.h.warpAddressErr(ctx, map[string]string{k: v}) == nil {
				t.Errorf("%s: %s angenommen", when, k)
			}
		}
		if err := l.h.warpAddressErr(ctx, map[string]string{cfHostKey: "pdh.firma.de", "PDH_PUBLIC_URL": ""}); err != nil {
			t.Error(err)
		}
	}
	check("offen")
	_ = l.h.warpCloseStart(ctx, "")
	l.wait()
	check("aus")
}

func TestWarpNoSetupText(t *testing.T) {
	h := &Handler{sshCFHook: func(context.Context) (*cfAccess, error) {
		return nil, cfNotSetUp("Zuerst oben den API-Token eintragen und speichern")
	}}
	if _, err := h.warpAccess(context.Background()); err == nil || strings.Contains(err.Error(), "oben") || !strings.Contains(err.Error(), "Server-Einstellungen") {
		t.Errorf("Hinweis: %v", err)
	}
}
