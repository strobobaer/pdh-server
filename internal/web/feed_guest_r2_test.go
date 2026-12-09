package web

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// Schlussprüfung 0.82.138, Runde 2: Prüfungen ohne Datenbank.

func TestGuestShortName(t *testing.T) {
	for in, want := range map[string]string{
		"Michael Strobl":    "Michael S.",
		"anna müller":       "anna M.",
		"Özlem Éder-Kaya":   "Özlem É.",
		"Hans van der Berg": "Hans B.",
		"Cher":              "Cher",
		"":                  "",
	} {
		if got := guestShortName(in); got != want {
			t.Errorf("%q -> %q, erwartet %q", in, got, want)
		}
	}
	es := []feedEntry{{Who: "Anna Müller"}, {Who: "Gast", Guest: true}, {Who: "Unbekannt"}}
	guestShortNames(es)
	if es[0].Who != "Anna M." || es[1].Who != "Gast" || es[2].Who != "Unbekannt" {
		t.Errorf("Kürzung der Verfasser: %+v", es)
	}
}

func TestGuestKeyGroupsIPv6By64(t *testing.T) {
	key := func(remote string) string {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = remote
		return guestKey(r)
	}
	a, b := key("[2001:db8:1:2::1]:1000"), key("[2001:db8:1:2:ffff::9]:2000")
	if a != b {
		t.Errorf("gleiches /64 muss gleich zählen: %q %q", a, b)
	}
	if c := key("[2001:db8:1:3::1]:1"); c == a {
		t.Errorf("anderes /64 muss getrennt zählen: %q", c)
	}
	if x, y := key("198.51.100.1:1"), key("198.51.100.2:1"); x == y {
		t.Errorf("IPv4 je Adresse: %q %q", x, y)
	}
	if key("[::ffff:198.51.100.1]:1") != key("198.51.100.1:1") {
		t.Errorf("IPv4 in IPv6 gehört zur IPv4-Adresse")
	}
}

func TestGuestAccountGuard(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	h := GuestAccountGuardMiddleware(next)
	do := func(method, path string) int {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
		return rec.Code
	}
	g := pdhGuestUserID
	for _, c := range []struct {
		m, p string
		want int
	}{
		{"POST", "/users/" + g + "/role-web", 403},
		{"DELETE", "/users/" + g + "/deactivate-web", 403},
		{"POST", "/users/" + g + "/password-change", 403},
		{"PUT", "/api/v1/users/" + g, 403},
		{"DELETE", "/api/v1/users/" + g, 403},
		{"POST", "/users/" + g + "/permissions", 403},
		{"GET", "/users/" + g, 204},
		{"POST", "/users/00000000-0000-4000-8000-000000000001/role-web", 204},
		{"POST", "/tickets/" + g + "/comment", 204},
	} {
		if got := do(c.m, c.p); got != c.want {
			t.Errorf("%s %s: %d, erwartet %d", c.m, c.p, got, c.want)
		}
	}
}

func TestCSVFormulaStart(t *testing.T) {
	for in, want := range map[string]bool{
		"=1+1": true, "+1": true, "-1": true, "@x": true, "\tx": true, "\rx": true, "\nx": true,
		"\x01x": true, " =1": true, " @x": true, "Anna": false, "": false, "a=b": false, " ": false,
	} {
		if got := csvFormulaStart(in); got != want {
			t.Errorf("%q: %v, erwartet %v", in, got, want)
		}
	}
	if got := listCSVCell("-12,5"); got != "-12,5" {
		t.Errorf("Zahl bleibt Zahl: %q", got)
	}
}

// Ohne Herkunft im Kopf prüft die Referer-Seite (kein Origin, kein Sec-Fetch-Site).
func TestForeignOriginFallsBackToReferer(t *testing.T) {
	r := httptest.NewRequest("POST", "/global/feed/ticket/x", nil)
	r.Host = "pdh.example"
	r.Header.Set("Referer", "https://boese.example/x")
	if !foreignOrigin(r, "") {
		t.Error("fremder Referer nicht erkannt")
	}
	r.Header.Set("Referer", "https://pdh.example/global/")
	if foreignOrigin(r, "") {
		t.Error("eigener Referer abgewiesen")
	}
}
