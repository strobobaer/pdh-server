package web

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// IPv6 länger als /64: genau das eingestellte Netz, nie das umgebende /64.
func TestAutoNetPrefixLongIPv6(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"2a02:f90:e128:500::14/80", "2a02:f90:e128:500::/80"},
		{"2a02:f90:e128:500:0:1:2:3/96", "2a02:f90:e128:500:0:1::/96"},
		{"2a02:f90:e128:500::14/65", "2a02:f90:e128:500::/65"},
		{"2a02:f90:e128:500::14/127", "2a02:f90:e128:500::14/127"},
		{"2a02:f90:e128:500::14/64", "2a02:f90:e128:500::/64"},
		{"2a02:f90:e128:500::14/56", "2a02:f90:e128:500::/64"},
		{"2a02:f90:e128:500::14/48", "2a02:f90:e128:500::/64"},
	} {
		q, ok := autoNetPrefix(netip.MustParsePrefix(c.in))
		if !ok || q.String() != c.want {
			t.Errorf("%s: %v %v, erwartet %s", c.in, q, ok, c.want)
		}
	}
	for _, in := range []string{"2a02:f90:e128:500::14/128", "2a02:f90::1/47"} {
		if _, ok := autoNetPrefix(netip.MustParsePrefix(in)); ok {
			t.Errorf("%s darf nicht zählen", in)
		}
	}
	// gleiche /64, außerhalb des eingestellten /80 → außen
	cfg := authNetConfig{Auto: []namedPrefix{{netip.MustParsePrefix("2a02:f90:e128:500::/80"), autoNetName}}}
	if o := classifyOrigin(netip.MustParseAddr("2a02:f90:e128:500::99"), viaDirect, cfg); !o.Inside {
		t.Error("innerhalb des /80 muss innen sein")
	}
	if o := classifyOrigin(netip.MustParseAddr("2a02:f90:e128:500:1::99"), viaDirect, cfg); o.Inside {
		t.Error("gleiches /64, außerhalb des /80: muss außen sein")
	}
}

// Änderungen des Standes stehen genau einmal im Protokoll (logAutoNetsChange meldet nur bei Änderung).
func TestAutoNetsStateChangeOnce(t *testing.T) {
	var c autoNetCache
	l1 := []namedPrefix{{netip.MustParsePrefix("192.168.1.0/24"), autoNetName}}
	logAutoNetsChange(&c, nil, nil)
	s0 := c.lastState
	logAutoNetsChange(&c, l1, nil)
	if c.lastState == s0 {
		t.Error("Änderung nicht erkannt")
	}
	s1 := c.lastState
	logAutoNetsChange(&c, l1, nil)
	if c.lastState != s1 {
		t.Error("gleicher Stand ändert den Merker")
	}
	logAutoNetsChange(&c, l1, []string{"IPv6-Routen nicht lesbar: x"})
	if c.lastState == s1 {
		t.Error("neues Problem nicht erkannt")
	}
}

// IPv4 über IPv6 verpackt (::ffff:a.b.c.d) kommt als dieselbe Adresse an wie die IPv4-Adresse –
// vom Eingang der Anfrage bis zur Einordnung.
func TestAutoNetsIPv4Mapped(t *testing.T) {
	cfg := authNetConfig{
		Inside: []namedPrefix{{netip.MustParsePrefix("10.10.20.0/24"), "Büro"}},
		Auto:   []namedPrefix{{netip.MustParsePrefix("192.168.1.0/24"), autoNetName}},
	}
	mk := func(remote string, hdr map[string]string) requestOrigin {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = remote
		for k, v := range hdr {
			r.Header.Set(k, v)
		}
		a, via := originAddr(r)
		return classifyOrigin(a, via, cfg)
	}
	if o := mk("[::ffff:192.168.1.50]:5555", nil); !o.Inside || o.Net != autoNetName {
		t.Errorf("verpackte eigene Adresse: %+v", o)
	}
	if o := mk("[::ffff:10.10.20.5]:5555", nil); !o.Inside || o.Net != "Büro" {
		t.Errorf("verpackte Büro-Adresse: %+v", o)
	}
	if o := mk("[::ffff:203.0.113.7]:5555", nil); o.Inside {
		t.Errorf("verpackte fremde Adresse: %+v", o)
	}
	if o := mk("127.0.0.1:5555", map[string]string{"X-Forwarded-For": "::ffff:192.168.1.50"}); !o.Inside {
		t.Errorf("verpackt über Proxy: %+v", o)
	}
	if o := mk("127.0.0.1:5555", map[string]string{"X-Forwarded-For": "::ffff:203.0.113.7"}); o.Inside {
		t.Errorf("verpackt fremd über Proxy: %+v", o)
	}
}

func autoCfg() authNetConfig {
	return authNetConfig{Auto: []namedPrefix{
		{netip.MustParsePrefix("192.168.1.0/24"), autoNetName},
		{netip.MustParsePrefix("2a02:f90:e128:500::/64"), autoNetName},
		{netip.MustParsePrefix("fd00:20::/64"), autoNetName},
	}}
}

func TestClassifyOriginAutoNets(t *testing.T) {
	explicit := autoCfg()
	explicit.Inside = []namedPrefix{{netip.MustParsePrefix("10.10.20.0/24"), "Büro"}}
	cases := []struct {
		name   string
		cfg    authNetConfig
		addr   string
		via    originVia
		inside bool
		net    string
	}{
		{"ohne Einstellung: eigenes globales IPv6", autoCfg(), "2a02:f90:e128:500::99", viaDirect, true, autoNetName},
		{"ohne Einstellung: anderes /64 des Providers", autoCfg(), "2a02:f90:e128:501::99", viaDirect, false, ""},
		{"ohne Einstellung: privat wie bisher", autoCfg(), "10.1.2.3", viaDirect, true, ""},
		{"ohne Einstellung: fremdes IPv4", autoCfg(), "203.0.113.7", viaDirect, false, ""},
		{"mit Netzliste: Büro", explicit, "10.10.20.5", viaDirect, true, "Büro"},
		{"mit Netzliste: eigenes IPv4 zusätzlich", explicit, "192.168.1.50", viaDirect, true, autoNetName},
		{"mit Netzliste: eigenes IPv6 zusätzlich", explicit, "2a02:f90:e128:500::5", viaProxy, true, autoNetName},
		{"mit Netzliste: anderes privates Netz bleibt außen", explicit, "10.99.0.1", viaDirect, false, ""},
		{"ULA", explicit, "fd00:20::77", viaDirect, true, autoNetName},
		{"Cloudflare", autoCfg(), "2a02:f90:e128:500::99", viaCloudflare, false, ""},
		{"fremde Kopfzeilen", autoCfg(), "2a02:f90:e128:500::99", viaForeign, false, ""},
		{"unbekannter Weg", autoCfg(), "2a02:f90:e128:500::99", viaUnknown, false, ""},
	}
	for _, c := range cases {
		o := classifyOrigin(netip.MustParseAddr(c.addr), c.via, c.cfg)
		if o.Inside != c.inside || (c.net != "" && o.Net != c.net) {
			t.Errorf("%s: inside=%v net=%q", c.name, o.Inside, o.Net)
		}
		cfg0 := c.cfg
		cfg0.Auto = nil
		if o0 := classifyOrigin(netip.MustParseAddr(c.addr), c.via, cfg0); o.CardNet != o0.CardNet {
			t.Errorf("%s: das eigene Netz darf die Kartennetze nie ändern", c.name)
		}
	}
	// gestörte Einstellung: auch das eigene Netz ist nicht innen
	broken := autoCfg()
	broken.Broken = true
	if o := classifyOrigin(netip.MustParseAddr("192.168.1.50"), viaDirect, broken); o.Inside {
		t.Error("gestörte Einstellung: innen")
	}
	// das Tailnet ist nie das eigene Netz, auch wenn eine Liste es enthielte
	tail := authNetConfig{Auto: []namedPrefix{{netip.MustParsePrefix("100.101.0.0/16"), autoNetName}}}
	if o := classifyOrigin(netip.MustParseAddr("100.101.1.2"), viaDirect, tail); o.Inside || !o.Tailnet {
		t.Errorf("Tailnet: %+v", o)
	}
}

// Wächter: Die automatisch erkannten Netze erweitern nie die Kartennetze – weder in der Einordnung noch in
// der Kartenregel, noch im Quelltext.
func TestAutoNetsNeverCardNets(t *testing.T) {
	for _, cfg := range []authNetConfig{
		autoCfg(),
		{Auto: autoCfg().Auto, Cards: []namedPrefix{{netip.MustParsePrefix("10.10.30.0/24"), "Werkstatt"}}},
		{Auto: autoCfg().Auto, CardsExplicit: true},
	} {
		for _, a := range []string{"2a02:f90:e128:500::99", "fd00:20::77"} {
			o := classifyOrigin(netip.MustParseAddr(a), viaDirect, cfg)
			if !o.Inside {
				t.Errorf("%s: nicht innen", a)
			}
			if a == "2a02:f90:e128:500::99" && o.CardNet {
				t.Errorf("%s: Kartennetz", a)
			}
			cfg0 := cfg
			cfg0.Auto = nil
			o0 := classifyOrigin(netip.MustParseAddr(a), viaDirect, cfg0)
			ok, _ := cardPlaceRule(cfg, o, false)
			ok0, _ := cardPlaceRule(cfg0, o0, false)
			if ok != ok0 {
				t.Errorf("%s: das eigene Netz ändert die Kartenregel", a)
			}
			if a == "2a02:f90:e128:500::99" && ok {
				t.Errorf("%s: Karte über öffentliches IPv6 des eigenen Netzes", a)
			}
		}
	}
	// Quelltext: `.Auto` kommt nur in Dateien vor, die darüber entscheiden (innerhalb), nie in der Kartenregel
	re := regexp.MustCompile(`\bcfg\.Auto\b|\.authNets\([^)]*\)\.Auto\b`)
	files, _ := filepath.Glob("*.go")
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if re.Match(b) && f != "auth_nets.go" && f != "auth_autonets.go" {
			t.Errorf("%s greift auf die automatischen Netze zu – nur auth_nets.go darf das (nie für Karten)", f)
		}
	}
	b, _ := os.ReadFile("auth_card.go")
	if re.Match(b) {
		t.Error("auth_card.go nutzt die automatischen Netze")
	}
}

// Ein Angreifer von außen darf nie ins eigene Netz fallen: gefälschte Weiterleitungs-Kopfzeilen und
// Cloudflare ergeben nie innen; nur die echte Verbindungsadresse zählt.
func TestAutoNetsSpoofing(t *testing.T) {
	cfg := autoCfg()
	own := "2a02:f90:e128:500::99"
	mk := func(remote string, hdr map[string]string) requestOrigin {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = remote
		for k, v := range hdr {
			r.Header.Set(k, v)
		}
		a, via := originAddr(r)
		return classifyOrigin(a, via, cfg)
	}
	// echte Verbindung aus dem eigenen Netz
	if o := mk("["+own+"]:5555", nil); !o.Inside {
		t.Errorf("direkt: %+v", o)
	}
	// fremder Absender schickt eine gefälschte Kopfzeile mit einer Adresse aus dem eigenen Netz
	if o := mk("[2001:db8::7]:5555", map[string]string{"X-Forwarded-For": own}); o.Inside {
		t.Errorf("gefälschte Kopfzeile von außen: %+v", o)
	}
	if o := mk("203.0.113.7:5555", map[string]string{"X-Forwarded-For": own, "CF-Connecting-IP": own}); o.Inside {
		t.Errorf("gefälschte Kopfzeile: %+v", o)
	}
	// Cloudflare-Tunnel (Loopback + CF-Merkmal): nie innen, auch wenn die Adresse im eigenen Netz läge
	if o := mk("127.0.0.1:5555", map[string]string{"X-Forwarded-For": own, "CF-Connecting-IP": own, "Cf-Ray": "x"}); o.Inside {
		t.Errorf("Cloudflare: %+v", o)
	}
	// einziger Weg „innen“ über Proxy: nginx auf diesem Rechner mit der echten Adresse
	if o := mk("127.0.0.1:5555", map[string]string{"X-Forwarded-For": own}); !o.Inside {
		t.Errorf("Proxy mit echter Adresse: %+v", o)
	}
	// ein Absender setzt eigene Adressen links an: es zählt der rechteste Eintrag (die von nginx gesehene Adresse)
	if o := mk("127.0.0.1:5555", map[string]string{"X-Forwarded-For": own + ", 2001:db8::7"}); o.Inside {
		t.Errorf("links angehängte Adresse: %+v", o)
	}
}

// Die Nachricht nach „Angleichen“ nennt genau die Haken, die wirklich weggefallen sind.
func TestAdoptClearedMsg(t *testing.T) {
	for _, c := range []struct {
		in, cards bool
		want      string
	}{
		{true, true, "die Haken „innerhalb“ und „Karten erlaubt“ wurden entfernt."},
		{true, false, "der Haken „innerhalb“ wurde entfernt."},
		{false, true, "der Haken „Karten erlaubt“ wurde entfernt."},
		{false, false, ""},
	} {
		got := adoptClearedMsg("Büro", "UniFi", c.in, c.cards)
		if c.want == "" && got != "" || c.want != "" && !strings.HasSuffix(got, c.want) {
			t.Errorf("in=%v cards=%v: %q", c.in, c.cards, got)
		}
		if c.in != c.cards && strings.Contains(got, "und „") {
			t.Errorf("nennt beide Haken: %q", got)
		}
	}
}

// Die Hinweiszeile nennt das eigene Netz des Servers.
func TestOriginLabelAutoNet(t *testing.T) {
	o := classifyOrigin(netip.MustParseAddr("2a02:f90:e128:500::99"), viaDirect, autoCfg())
	if got := o.Label("de"); !strings.Contains(got, "eigenes Netz des Servers") || !strings.Contains(got, "2a02:f90:e128:500::99") {
		t.Errorf("Label: %q", got)
	}
}
