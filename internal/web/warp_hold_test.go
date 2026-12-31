package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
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

// Hängt das Lesen gerade, endet die Verbindung trotzdem mit dem Nachweis, auch eine gewöhnliche Anfrage in ihrer ersten Minute.
func TestWarpLiveExpiresWhileReading(t *testing.T) {
	for _, accept := range []string{"text/event-stream", ""} {
		warpFast(t)
		warpHoldGrace = time.Minute
		l := newWarpLab(t)
		if err := l.open(t); err != nil {
			t.Fatal(err)
		}
		proof := warpSigner(t, l)("a@firma.de", func(c jwt.MapClaims) { c["exp"] = time.Now().Add(2*time.Second - cfaccess.Leeway).Unix() })
		live := warpLive(t, l, proof, accept)
		l.mu.Lock() // die Datenbank antwortet nicht
		l.h.warpGateForget()
		ok := warpEnds(live, 4*time.Second)
		l.mu.Unlock()
		if !ok {
			t.Errorf("%q: Verbindung überlebt den Nachweis", accept)
		}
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

// Ausschalten entfernt nie die Anmeldung vor dem Namen: Ob noch ein Weg hierher führt, ist von hier nicht sicher zu sehen. Erst
// „Namen freigeben“ entfernt sie, und auch das nur, wenn unter dem Namen nichts mehr steht.
func TestWarpKeepsLogin(t *testing.T) {
	rec := func(typ, name, to string) cloudflare.Record {
		return cloudflare.Record{ID: name + typ, Type: typ, Name: name, Content: to}
	}
	for name, c := range map[string]struct {
		change, undo func(f *warpFake)
		want         string // Meldung des Laufs; "" = keine
		refuse       string // Ablehnung beim Freigeben, "" = keine
	}{
		"Ziel ohne Prüfung": {
			func(f *warpFake) { f.ingress[1].OriginRequest = nil },
			func(f *warpFake) { f.ingress = append(f.ingress[:1:1], f.ingress[2:]...) }, "Ziel im Tunnel „intern.firma.de“", "Ziel im Tunnel „intern.firma.de“"},
		"DNS ohne Vermerk": {
			func(f *warpFake) { f.records[1].Comment = "" },
			func(f *warpFake) { f.records = f.records[:1] }, "DNS-Eintrag „intern.firma.de“", "DNS-Eintrag „intern.firma.de“"},
		"Adresse des Servers": {
			func(f *warpFake) { f.records = append(f.records[:1:1], rec("AAAA", "intern.firma.de", "2001:db8::1")) },
			func(f *warpFake) { f.records = f.records[:1] }, "DNS-Eintrag „intern.firma.de“", "DNS-Eintrag „intern.firma.de“"},
		"Umweg über fremde Domain": {
			func(f *warpFake) {
				f.records = append(f.records[:1:1], rec("CNAME", "intern.firma.de", "x.anders.org"))
			},
			func(f *warpFake) { f.records = f.records[:1] }, "DNS-Eintrag „intern.firma.de“", "DNS-Eintrag „intern.firma.de“"},
		"Platzhalter": {
			func(f *warpFake) {
				f.records = append(f.records, rec("A", "*.firma.de", "192.0.2.1"))
				f.ingress = append([]cloudflare.Ingress{{Hostname: "*.firma.de", Service: "http://localhost:8090"}}, f.ingress...)
			},
			func(f *warpFake) { f.records, f.ingress = f.records[:1], f.ingress[1:] }, "", "Ziel im Tunnel „*.firma.de“"},
		"Platzhalter im DNS": {
			func(f *warpFake) { f.records = append(f.records, rec("CNAME", "*.firma.de", "tun1.cfargotunnel.com")) },
			func(f *warpFake) { f.records = f.records[:1] }, "", "DNS-Eintrag „*.firma.de“"},
		"Platzhalter auf eine Adresse": {
			func(f *warpFake) { f.records = append(f.records, rec("A", "*.firma.de", "192.0.2.1")) },
			func(f *warpFake) { f.records = f.records[:1] }, "", "DNS-Eintrag „*.firma.de“ (A)"},
		"Platzhalter auf eine IPv6-Adresse": {
			func(f *warpFake) { f.records = append(f.records, rec("AAAA", "*.firma.de", "2001:db8::1")) },
			func(f *warpFake) { f.records = f.records[:1] }, "", "DNS-Eintrag „*.firma.de“ (AAAA)"},
		"Platzhalter auf einen fremden Namen": {
			func(f *warpFake) { f.records = append(f.records, rec("CNAME", "*.firma.de", "x.anders.org")) },
			func(f *warpFake) { f.records = f.records[:1] }, "", "DNS-Eintrag „*.firma.de“ (CNAME)"},
		"Platzhalter anderswohin": {
			func(f *warpFake) {
				f.records = append(f.records, rec("CNAME", "*.wiki.firma.de", "tun1.cfargotunnel.com"), rec("TXT", "*.firma.de", "v=spf1 -all"))
				f.ingress = append([]cloudflare.Ingress{{Hostname: "*.wiki.firma.de", Service: "http://localhost:8090"}, {Hostname: "*.firma.de", Service: "http_status:404"}}, f.ingress...)
			},
			func(f *warpFake) { f.records, f.ingress = f.records[:1], f.ingress[2:] }, "", ""},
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
			l.h.warpOnce(context.Background(), time.Now())
			if s := l.now(); s.Active() || len(l.f.apps) != 1 || len(l.f.reusable) != 1 || strings.Join(s.Rest, "|") != c.want {
				t.Fatalf("Anmeldung entfernt oder nicht gemeldet: %+v, Anwendungen %+v", s, l.f.apps)
			}
			if c.refuse != "" {
				if err := l.release(); err == nil || !strings.Contains(err.Error(), c.refuse) || len(l.f.apps) != 1 || len(l.now().reserved()) != 1 {
					t.Errorf("freigegeben: %v %+v", err, l.now())
				}
			}
			if c.refuse == "" { // Fremdes steht noch da und stört nicht
				if err := l.release(); err != nil || len(l.f.apps) != 0 {
					t.Errorf("nicht freigegeben: %v", err)
				}
			}
			do(c.undo)
			l.clean(t)
		})
	}
}

// Freigeben braucht den Blick zu Cloudflare, und zwar ins Konto, in die Domain und in den Tunnel von damals; sonst bleibt alles reserviert.
func TestWarpReleaseNeedsLook(t *testing.T) {
	l := newWarpLab(t)
	if err := l.open(t); err != nil {
		t.Fatal(err)
	}
	_ = l.h.warpCloseStart(context.Background(), "")
	l.wait()
	stays := func(name string) {
		t.Helper()
		if err := l.release(); err == nil || len(l.now().Kept) != 1 || len(l.now().reserved()) != 1 || len(l.f.apps) != 1 {
			t.Errorf("%s: freigegeben (%v)", name, err)
		}
	}
	hook := l.h.sshCFHook
	l.h.sshCFHook = func(context.Context) (*cfAccess, error) { return nil, cfNotSetUp("API-Token fehlt") }
	stays("Cloudflare nicht eingerichtet, noch nie nachgesehen")
	l.h.sshCFHook = hook
	l.set(func(c *warpState) { c.Kept[0].Account = "acc2" })
	stays("anderes Konto")
	l.set(func(c *warpState) { c.Kept[0].Account, c.Kept[0].Zone = "acc1", "alt.org" })
	stays("Domain nicht lesbar")
	l.set(func(c *warpState) { c.Kept[0].Zone, c.Kept[0].Tunnel = "firma.de", "weg" }) // im richtigen Konto gibt es ihn nicht mehr
	l.clean(t)
}

// Wechselt der Tunnel zwischen zwei Einschaltungen, zählt beim Freigeben auch der frühere.
func TestWarpReleaseFormerTunnel(t *testing.T) {
	l := newWarpLab(t)
	shut := func() {
		_ = l.h.warpCloseStart(context.Background(), "")
		l.wait()
	}
	if err := l.open(t); err != nil {
		t.Fatal(err)
	}
	shut()
	l.set(func(c *warpState) { c.Kept[0].Tunnel, c.Kept[0].Zone = "frueher", "alt.org" })
	for range 2 {
		if err := l.open(t); err != nil || !l.now().Open() {
			t.Fatal(err, l.now())
		}
		shut()
	}
	k := l.now().Kept
	if len(k) != 2 || len(l.f.apps) != 1 || !slices.ContainsFunc(k, func(k warpState) bool { return k.Tunnel == "frueher" && k.Zone == "alt.org" && k.Mark == "" }) {
		t.Fatalf("früherer Tunnel vergessen: %+v", k)
	}
	if err := l.release(); err == nil || len(l.f.apps) != 1 || len(l.now().reserved()) != 1 { // die frühere Domain ist nicht lesbar
		t.Errorf("freigegeben, ohne den früheren Ort anzusehen: %v", err)
	}
	l.set(func(c *warpState) {
		for i := range c.Kept {
			c.Kept[i].Zone = "firma.de"
		}
	})
	l.clean(t)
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
		if err := l.h.warpDev().warpPutIngress(context.Background(), a, warpState{Host: "intern.firma.de", Account: "acc1", Tunnel: "tun1", Team: "firma", AUD: "x"}, service); err != nil {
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
