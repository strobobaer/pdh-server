package web

import (
	"net/netip"
	"strings"
	"testing"
)

func mustAddr(s string) netip.Addr { return netip.MustParseAddr(s) }

func TestClassifyOriginDefault(t *testing.T) {
	cfg := authNetConfig{}
	cases := []struct {
		name                       string
		addr                       string
		via                        originVia
		cfg                        authNetConfig
		inside, cardNet, tailnet   bool
		zone                       string
	}{
		{"privat direkt", "10.10.20.5", viaDirect, cfg, true, true, false, "innen"},
		{"öffentlich direkt", "203.0.113.7", viaDirect, cfg, false, false, false, "aussen"},
		{"tailnet direkt", "100.101.1.2", viaDirect, cfg, false, false, true, "aussen"},
		{"tailnet proxy", "100.101.1.2", viaProxy, cfg, false, false, true, "aussen"},
		{"privat proxy", "10.10.20.5", viaProxy, cfg, true, true, false, "innen"},
		{"privat cloudflare", "10.10.20.5", viaCloudflare, cfg, false, false, false, "aussen"},
		{"tailnet cloudflare", "100.101.1.2", viaCloudflare, cfg, false, false, false, "aussen"},
		{"privat fremde Kopfzeilen", "10.10.20.5", viaForeign, cfg, false, false, false, "aussen"},
		{"privat unbekannt", "10.10.20.5", viaUnknown, cfg, false, false, false, "aussen"},
		{"server", "127.0.0.1", viaServer, cfg, true, false, false, "server"},
		{"gestörte Einstellung", "10.10.20.5", viaDirect, authNetConfig{Broken: true}, false, false, false, "aussen"},
		{"gestörte Einstellung tailnet", "100.101.1.2", viaProxy, authNetConfig{Broken: true}, false, false, false, "aussen"},
		{"v4 in v6 verpackt", "::ffff:10.10.20.5", viaDirect, cfg, true, true, false, "innen"},
	}
	for _, c := range cases {
		o := classifyOrigin(mustAddr(c.addr), c.via, c.cfg)
		if o.Inside != c.inside || o.CardNet != c.cardNet || o.Tailnet != c.tailnet || o.Zone() != c.zone {
			t.Errorf("%s: got inside=%v card=%v tailnet=%v zone=%s", c.name, o.Inside, o.CardNet, o.Tailnet, o.Zone())
		}
	}
	if o := classifyOrigin(mustAddr("127.0.0.1"), viaServer, cfg); o.Net != "dieser Server" {
		t.Errorf("Net Server: %q", o.Net)
	}
}

// Im Zweifel außerhalb: ungültige Adresse oder unsicherer Weg ist nie innen.
func TestClassifyOriginDoubtIsOutside(t *testing.T) {
	cfgs := []authNetConfig{
		{},
		{Inside: []namedPrefix{{netip.MustParsePrefix("10.10.20.0/24"), "Büro"}}, Cards: []namedPrefix{{netip.MustParsePrefix("10.10.20.0/24"), "Büro"}}},
		{Broken: true},
	}
	for _, cfg := range cfgs {
		for _, via := range []originVia{viaProxy, viaDirect, viaCloudflare, viaForeign, viaUnknown} {
			o := classifyOrigin(netip.Addr{}, via, cfg)
			if o.Inside || o.CardNet || o.Tailnet || o.Zone() != "aussen" {
				t.Errorf("ungültige Adresse via %s: %+v", via, o)
			}
		}
		// unbestimmte und Loopback-Adressen sind nie innen
		for _, s := range []string{"0.0.0.0", "::", "169.254.1.1"} {
			o := classifyOrigin(mustAddr(s), viaProxy, cfg)
			if o.Inside || o.CardNet {
				t.Errorf("%s: %+v", s, o)
			}
		}
	}
}

func TestClassifyOriginWithFlags(t *testing.T) {
	cfg := authNetConfig{
		Inside: []namedPrefix{{netip.MustParsePrefix("10.10.20.0/24"), "Büro"}},
		Cards:  []namedPrefix{{netip.MustParsePrefix("10.10.30.0/24"), "Werkstatt"}},
	}
	o := classifyOrigin(mustAddr("10.10.20.5"), viaDirect, cfg)
	if !o.Inside || o.CardNet || o.Net != "Büro" {
		t.Errorf("Büro: %+v", o)
	}
	o = classifyOrigin(mustAddr("10.10.30.5"), viaDirect, cfg)
	if o.Inside || !o.CardNet || o.Net != "Werkstatt" {
		t.Errorf("Werkstatt: %+v", o)
	}
	o = classifyOrigin(mustAddr("10.10.40.5"), viaDirect, cfg)
	if o.Inside || o.CardNet || o.Net != "" {
		t.Errorf("fremd: %+v", o)
	}
	// längster passender Bereich bestimmt den Namen
	cfg.Inside = append(cfg.Inside, namedPrefix{netip.MustParsePrefix("10.10.0.0/16"), "Haus"})
	if o := classifyOrigin(mustAddr("10.10.20.5"), viaDirect, cfg); o.Net != "Büro" || !o.Inside {
		t.Errorf("längster: %+v", o)
	}
	// ein Netz im Tailnet-Bereich darf "innen" sein, wenn es ausdrücklich so eingestellt ist
	cfg.Inside = []namedPrefix{{netip.MustParsePrefix("100.101.0.0/16"), "Tailnet Büro"}}
	if o := classifyOrigin(mustAddr("100.101.1.2"), viaProxy, cfg); !o.Inside || !o.Tailnet {
		t.Errorf("tailnet innen: %+v", o)
	}
}

// Ein unlesbarer Bereich darf "innerhalb" nie auf alle privaten Adressen ausweiten.
func TestClassifyOriginUnreadableRangeDoesNotWiden(t *testing.T) {
	cfg := authNetConfig{InsideBad: true, CardsBad: true}
	if !cfg.AnyInside() || !cfg.AnyCards() {
		t.Fatal("unlesbarer Bereich zählt als eingestellt")
	}
	o := classifyOrigin(mustAddr("10.10.20.5"), viaDirect, cfg)
	if o.Inside || o.CardNet {
		t.Errorf("geweitet: %+v", o)
	}
}

func TestAuthNetConfigAny(t *testing.T) {
	var c authNetConfig
	if c.AnyInside() || c.AnyCards() {
		t.Fatal("leer")
	}
	c.Inside = []namedPrefix{{netip.MustParsePrefix("10.0.0.0/8"), "x"}}
	if !c.AnyInside() || c.AnyCards() {
		t.Fatal("nur innen")
	}
}

func TestOriginZoneAndLabel(t *testing.T) {
	cfg := authNetConfig{Inside: []namedPrefix{{netip.MustParsePrefix("10.10.20.0/24"), "Büro"}}}
	cases := []struct {
		addr string
		via  originVia
		cfg  authNetConfig
		want string
	}{
		{"10.10.20.5", viaDirect, cfg, "Firmennetz „Büro“ (10.10.20.5)"},
		{"10.20.1.5", viaDirect, authNetConfig{}, "Firmennetz (10.20.1.5)"},
		{"100.101.1.2", viaProxy, cfg, "Tailnet (100.101.1.2)"},
		{"203.0.113.7", viaCloudflare, cfg, "außerhalb über Cloudflare (203.0.113.7)"},
		{"203.0.113.7", viaDirect, cfg, "außerhalb (203.0.113.7)"},
		{"127.0.0.1", viaServer, cfg, "dieser Server"},
		{"", viaUnknown, cfg, "außerhalb (Herkunft unbekannt)"},
		{"", viaProxy, cfg, "außerhalb (Herkunft unbekannt)"},
		{"10.10.20.5", viaDirect, authNetConfig{Broken: true}, "außerhalb (10.10.20.5)"},
	}
	for _, c := range cases {
		var a netip.Addr
		if c.addr != "" {
			a = mustAddr(c.addr)
		}
		o := classifyOrigin(a, c.via, c.cfg)
		if got := o.Label("de"); got != c.want {
			t.Errorf("%s %s: %q, want %q", c.addr, c.via, got, c.want)
		}
	}
	cards := authNetConfig{Cards: []namedPrefix{{netip.MustParsePrefix("10.10.30.0/24"), "Werkstatt"}}}
	o := classifyOrigin(mustAddr("10.10.30.5"), viaDirect, cards)
	if got := o.Label("de"); !strings.Contains(got, "Werkstatt") || !strings.Contains(got, "10.10.30.5") {
		t.Errorf("Kartennetz: %q", got)
	}
}

func TestAuthRangeOK(t *testing.T) {
	ok := []string{"10.10.20.0/24", "10.0.0.0/8", "192.168.1.0/24", "100.64.0.0/10", "100.101.0.0/16", "fd7a:115c:a1e0::/48", "fd00:1::/64", "172.16.0.0/12"}
	bad := []string{"10.0.0.0/7", "0.0.0.0/0", "203.0.113.0/24", "127.0.0.0/8", "fe80::/64", "2001:db8::/32", "fd00::/31", "100.0.0.0/8", "::/0", "ff00::/8", "169.254.0.0/16", "224.0.0.0/8", "::1/128"}
	for _, s := range ok {
		if got, why := authRangeOK(netip.MustParsePrefix(s)); !got {
			t.Errorf("%s abgelehnt: %s", s, why)
		}
	}
	for _, s := range bad {
		if got, why := authRangeOK(netip.MustParsePrefix(s)); got || why == "" {
			t.Errorf("%s angenommen (ok=%v why=%q)", s, got, why)
		}
	}
}

func TestSegmentPrefixes(t *testing.T) {
	ps, err := segmentPrefixes("10.10.20.0/24", []string{"fd00:20::/64"})
	if err != nil || len(ps) != 2 {
		t.Fatalf("zwei Präfixe: %v %v", ps, err)
	}
	ps, err = segmentPrefixes("", nil)
	if err != nil || len(ps) != 0 {
		t.Fatalf("leer: %v %v", ps, err)
	}
	if _, err = segmentPrefixes("kaputt", nil); err == nil {
		t.Fatal("kaputt ohne Fehler")
	}
	// Hostbits werden abgeschnitten, Leerzeichen toleriert
	ps, err = segmentPrefixes(" 10.10.20.7/24 ", []string{"", " "})
	if err != nil || len(ps) != 1 || ps[0].String() != "10.10.20.0/24" {
		t.Fatalf("Hostbits: %v %v", ps, err)
	}
	// ein kaputter Eintrag lässt die lesbaren gelten und meldet den Fehler
	ps, err = segmentPrefixes("10.10.20.0/24", []string{"nein"})
	if err == nil || len(ps) != 1 {
		t.Fatalf("teilweise: %v %v", ps, err)
	}
}

// „dieser Server“ gilt nur für Loopback – alles andere mit Weg „server“ ist außen.
func TestClassifyOriginServerNeedsLoopback(t *testing.T) {
	cfg := authNetConfig{}
	for _, a := range []string{"127.0.0.1", "::1", "::ffff:127.0.0.1"} {
		if o := classifyOrigin(mustAddr(a), viaServer, cfg); !o.Inside || o.Zone() != "server" {
			t.Errorf("%s: %+v", a, o)
		}
	}
	for name, a := range map[string]netip.Addr{"ungültig": {}, "privat": mustAddr("10.10.20.5"), "öffentlich": mustAddr("203.0.113.7")} {
		o := classifyOrigin(a, viaServer, cfg)
		if o.Inside || o.CardNet || o.Zone() != "aussen" || o.Net == "dieser Server" {
			t.Errorf("%s: %+v", name, o)
		}
	}
}