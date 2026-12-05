package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/users"
)

func TestCardPlaceRule(t *testing.T) {
	priv := requestOrigin{Inside: true, CardNet: true}
	out := requestOrigin{}
	tail := requestOrigin{Tailnet: true}
	none := authNetConfig{}
	cards := authNetConfig{Cards: []namedPrefix{{netip.MustParsePrefix("10.10.30.0/24"), "Halle"}}}
	tonly := authNetConfig{TailnetOnly: true}

	cases := []struct {
		name   string
		cfg    authNetConfig
		o      requestOrigin
		paired bool
		want   bool
	}{
		{"ohne Einstellung: privat, nicht gekoppelt", none, priv, false, true},
		{"ohne Einstellung: außen, nicht gekoppelt", none, out, false, false},
		{"ohne Einstellung: außen, gekoppelt", none, out, true, true},
		{"Kartennetz: im Netz", cards, requestOrigin{Inside: true, CardNet: true}, false, true},
		{"Kartennetz: innen, aber nicht im Kartennetz", cards, requestOrigin{Inside: true}, false, false},
		{"Kartennetz: außen, gekoppelt", cards, out, true, true},
		{"nur Tailnet: Tailnet und gekoppelt", tonly, tail, true, true},
		{"nur Tailnet: privat und gekoppelt", tonly, priv, true, false},
		{"nur Tailnet: Tailnet, nicht gekoppelt", tonly, tail, false, false},
		{"nur Tailnet: privat, nicht gekoppelt", tonly, priv, false, false},
	}
	for _, c := range cases {
		ok, why := cardPlaceRule(c.cfg, c.o, c.paired)
		if ok != c.want {
			t.Errorf("%s: ok=%v, erwartet %v", c.name, ok, c.want)
		}
		if !ok && why != msgCardPlace {
			t.Errorf("%s: Grund %q", c.name, why)
		}
		if ok && why != "" {
			t.Errorf("%s: Grund bei Erlaubnis %q", c.name, why)
		}
	}
}

// cardTestHandler: Handler ohne Datenbank, Speicher-Bremse, zwei Karten.
func cardTestHandler(t *testing.T) (*Handler, *countingThrottle, *int32) {
	t.Helper()
	ct := &countingThrottle{throttleStore: &memThrottle{}}
	h := &Handler{}
	h.users = users.NewService(nil, "test-geheim", 24)
	h.throttleFn = func() throttleStore { return ct }
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	h.authNowFn = func() time.Time { return now }
	var lookups int32
	person := &users.User{ID: "u-max", FirstName: "Max", LastName: "Muster", Active: true, Role: users.RoleTechnician}
	sys := &users.User{ID: "u-sys", FirstName: "Term", Active: true, IsSystemUser: true}
	gone := &users.User{ID: "u-weg", FirstName: "Weg", Active: false}
	h.cardLookupFn = func(_ context.Context, uid string) (*users.User, error) {
		atomic.AddInt32(&lookups, 1)
		switch uid {
		case "ZZ-K1":
			return person, nil
		case "ZZ-SYS":
			return sys, nil
		case "ZZ-INAKTIV":
			return gone, nil
		}
		return nil, pgx.ErrNoRows
	}
	return h, ct, &lookups
}

func cardReq(from string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/login/rfid", nil)
	r.RemoteAddr = from + ":5000"
	return r
}

func TestCheckCardPlaceAndOutcomes(t *testing.T) {
	h, ct, lookups := cardTestHandler(t)

	// von außen (Weiterleitung über den eigenen Proxy): abgelehnt, ohne Nachschlagen und ohne Zählen
	r := httptest.NewRequest(http.MethodPost, "/login/rfid", nil)
	r.RemoteAddr = "127.0.0.1:5000"
	r.Header.Set("X-Forwarded-For", "203.0.113.7")
	out := h.checkCard(r, "ZZ-K1", "rfid")
	if out.OK || !out.Place() || out.Msg != msgCardPlace {
		t.Fatalf("von außen: %+v", out)
	}
	if got := atomic.LoadInt32(lookups); got != 0 {
		t.Errorf("von außen wurde nachgeschlagen: %d", got)
	}
	if ct.failSender != 0 {
		t.Errorf("Ortsfehler zählt nicht gegen den Absender: %d", ct.failSender)
	}
	if got := out.Text("de"); got != msgCardPlace {
		t.Errorf("Text: %q", got)
	}

	// im Haus: bekannte Karte
	out = h.checkCard(cardReq("10.10.20.5"), "ZZ-K1", "rfid")
	if !out.OK || out.User == nil || out.User.ID != "u-max" {
		t.Fatalf("bekannte Karte: %+v", out)
	}

	// unbekannt, inaktiv, Systembenutzer: gleiche Antwort, je ein Fehlversuch des Absenders
	for i, uid := range []string{"ZZ-NIE", "ZZ-INAKTIV", "ZZ-SYS"} {
		out = h.checkCard(cardReq("10.10.20.6"), uid, "rfid")
		if out.OK || out.Kind != authBad || out.Msg != msgCardUnknown || out.User != nil {
			t.Fatalf("%s: %+v", uid, out)
		}
		if ct.failSender != i+1 {
			t.Errorf("%s: Fehlversuche des Absenders %d", uid, ct.failSender)
		}
	}
	if ct.failAccount != 0 {
		t.Errorf("Karten haben kein Konto: %d", ct.failAccount)
	}
}

// 20 unbekannte Karten vom selben Absender sperren ihn; auch die bekannte Karte kommt dann nicht mehr durch.
func TestCheckCardSenderBlock(t *testing.T) {
	h, _, lookups := cardTestHandler(t)
	for i := 0; i < 20; i++ {
		out := h.checkCard(cardReq("10.10.20.7"), "ZZ-RATEN-"+strings.Repeat("x", i), "rfid")
		if out.OK || out.Kind != authBad {
			t.Fatalf("Versuch %d: %+v", i+1, out)
		}
	}
	before := atomic.LoadInt32(lookups)
	out := h.checkCard(cardReq("10.10.20.7"), "ZZ-K1", "rfid")
	if out.OK || !out.Blocked() || out.Wait <= 0 {
		t.Fatalf("21. Versuch mit bekannter Karte: %+v", out)
	}
	if atomic.LoadInt32(lookups) != before {
		t.Error("ein gesperrter Absender darf nichts nachschlagen")
	}
	// ein anderer Absender ist nicht betroffen
	if out := h.checkCard(cardReq("10.10.20.8"), "ZZ-K1", "rfid"); !out.OK {
		t.Fatalf("anderer Absender: %+v", out)
	}
}

// Bremse oder Nachschlagen gestört: nie anmelden.
func TestCheckCardDown(t *testing.T) {
	h, _, _ := cardTestHandler(t)
	h.throttleFn = func() throttleStore { return failingThrottle{} }
	out := h.checkCard(cardReq("10.10.20.5"), "ZZ-K1", "rfid")
	if out.OK || !out.Down() || out.Msg != msgAuthDown {
		t.Fatalf("Bremse gestört: %+v", out)
	}
	h, _, _ = cardTestHandler(t)
	h.cardLookupFn = func(context.Context, string) (*users.User, error) { return nil, errThrottleDown }
	out = h.checkCard(cardReq("10.10.20.5"), "ZZ-K1", "rfid")
	if out.OK || !out.Down() {
		t.Fatalf("Nachschlagen gestört: %+v", out)
	}
}

// Anmeldeseite: von außen kein Kartenfeld, sondern der Satz; im Haus das Feld.
func TestLoginPageCardField(t *testing.T) {
	if got := renderLogin(t, LoginData{CardWhy: msgCardPlace}); strings.Contains(got, `action="/login/rfid"`) || !strings.Contains(got, `action="/login"`) || !strings.Contains(got, msgCardPlace) {
		t.Errorf("mit Hinweis: Kartenfeld da, Passwortfeld weg oder Satz fehlt")
	}
	if got := renderLogin(t, LoginData{}); !strings.Contains(got, `action="/login/rfid"`) {
		t.Errorf("ohne Hinweis fehlt das Kartenfeld")
	}
}
