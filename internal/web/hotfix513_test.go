package web

import (
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"pdh/internal/hostnet"
)

// „no-referrer“ lässt den Browser beim Absenden „Origin: null“ schicken; über einfaches http weist die
// Herkunftsprüfung (csrf.go) das ab. „same-origin“ verrät fremden Seiten genauso wenig.
func TestPagesKeepOwnOrigin(t *testing.T) {
	re := regexp.MustCompile(`<meta name="referrer" content="([^"]*)"`)
	seen := 0
	for _, g := range []string{"../../web/templates/*.gohtml", "../../web/templates/widgets/*.gohtml", "*.go"} {
		files, _ := filepath.Glob(g)
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range re.FindAllStringSubmatch(string(b), -1) {
				if seen++; m[1] != "same-origin" {
					t.Errorf("%s: referrer %q – eigene Formulare würden über http abgewiesen", f, m[1])
				}
			}
		}
	}
	if seen < 5 {
		t.Fatalf("nur %d Stellen gefunden – der Wächter sieht nichts mehr", seen)
	}
	r := httptest.NewRequest("POST", "http://pdh.example/terminal/x", nil)
	if r.Header.Set("Origin", "null"); !foreignOrigin(r, "") {
		t.Error("„Origin: null“ gilt als eigene Seite")
	}
	if r.Header.Set("Referer", "http://pdh.example/x"); !foreignOrigin(r, "") {
		t.Error("ein eigener Referer hebt „Origin: null“ auf")
	}
	if r.Header.Set("Origin", "http://pdh.example"); foreignOrigin(r, "") {
		t.Error("eigene Seite abgewiesen")
	}
	if r.Header.Set("Sec-Fetch-Site", "cross-site"); !foreignOrigin(r, "") {
		t.Error("Sec-Fetch-Site einer fremden Seite zählt nicht")
	}
}

// Jede Funktion am Terminal ist beim Benutzer schaltbar; fehlt der Haken, schaltet Speichern sie aus.
func TestUserPageHasAllTerminalFunctions(t *testing.T) {
	b, err := os.ReadFile("../../web/templates/user_detail.gohtml")
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range terminalFnDefs {
		if d.Key == "saver_slides" {
			continue // eigener Haken weiter oben
		}
		for _, n := range []string{`name="orig_` + d.Key + `"`, `name="terminal_fn_` + d.Key + `"`} {
			if strings.Count(string(b), n) != 1 {
				t.Errorf("%s: %s steht nicht genau einmal in user_detail.gohtml", d.Label, n)
			}
		}
	}
}

// Nimmt dieser Server die Verbindung an, stehen in den Wegen des anderen die eigenen Adressen.
func TestPeerAddrIsNeverOwn(t *testing.T) {
	own := &hostnet.Summary{Addr: "192.0.2.17/24"}
	in := haNode{ID: "b", Kind: "node", Role: "aktiv", Seen: true, Paths: []haPath{{Addr: "192.0.2.17:7480", Alive: true}}, Net: &hostnet.Summary{Addr: "192.0.2.14/24"}}
	if a := peerAddr(in, own); a != "192.0.2.14" {
		t.Errorf("gemeldete Adresse: %q", a)
	}
	if s := inetSheetServers(inetSheetServer{"a", "192.0.2.17"}, []haNode{in}); s[1].Addr != "192.0.2.14" {
		t.Errorf("Freigabeliste: %+v", s)
	}
	if p := mirrorPeerPaths(haStatus{Self: haNode{Net: own}, Peers: []haNode{in}}); p.ActiveAddr != "192.0.2.14" {
		t.Errorf("Verweis auf den aktiven Server: %+v", p)
	}
	old := ifaceAddrs
	t.Cleanup(func() { ifaceAddrs = old })
	ifaceAddrs = func() ([]net.Addr, error) {
		return []net.Addr{&net.IPNet{IP: net.ParseIP("198.51.100.17")}, &net.IPNet{IP: net.ParseIP("2001:db8::17")}}, nil
	}
	in.Paths = append(in.Paths, haPath{Addr: "198.51.100.17:7480", Alive: true}, haPath{Addr: "[2001:DB8:0::17]:7480", Alive: true}, haPath{Addr: "198.51.100.14:7480"})
	if s := inetSheetServers(inetSheetServer{"a", "192.0.2.17"}, []haNode{in}); s[1].Addr != "192.0.2.14, 198.51.100.14" {
		t.Errorf("weitere Wege zum anderen Server: %+v", s)
	}
	in.Net, in.Paths = nil, in.Paths[:3] // älterer Partner, nur eigene Adressen
	if a := peerAddr(in, own); a != "" {
		t.Errorf("eigene Adresse genommen: %q", a)
	}
	in.Paths = []haPath{{Addr: "192.0.2.14:7480"}, {Addr: "[2001:db8::14]:7480", Alive: true}}
	if a := peerAddr(in, own); a != "2001:db8::14" {
		t.Errorf("lebender Weg zuerst: %q", a)
	}
}

// terminal.js lädt die Stillstandseite neu, wenn die Anmeldung nicht zu data-card-in passt – fehlt die Marke
// trotz Anmeldung, lädt sie endlos.
func TestTerminalStillstandMarksLogin(t *testing.T) {
	h, _ := terminalTestHandler(t)
	page := func(card bool) string {
		rec := httptest.NewRecorder()
		p := terminalPage{Mode: "stillstand", InfraID: "33333333-3333-3333-3333-333333333333", Name: "Halle"}
		p.Down.Card = card
		h.renderTerminal(rec, p)
		return rec.Body.String()
	}
	if !strings.Contains(page(true), ` data-card-in="1"`) {
		t.Error("angemeldet, aber ohne data-card-in")
	}
	if strings.Contains(page(false), "data-card-in") {
		t.Error("ohne Anmeldung als angemeldet gekennzeichnet")
	}
}
