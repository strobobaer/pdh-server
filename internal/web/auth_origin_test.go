package web

import (
	"net/http/httptest"
	"net/netip"
	"testing"
)

func TestOriginAddr(t *testing.T) {
	cases := []struct {
		remote string
		hdr    map[string]string
		addr   string
		via    originVia
	}{
		{"10.10.20.5:5123", nil, "10.10.20.5", viaDirect},
		{"[::ffff:10.10.20.5]:5123", nil, "10.10.20.5", viaDirect},
		{"[fe80::1%eth0]:5123", nil, "fe80::1", viaDirect},
		{"10.10.20.5:5123", map[string]string{"X-Forwarded-For": "1.2.3.4"}, "10.10.20.5", viaForeign},
		{"10.10.20.5:5123", map[string]string{"Cf-Ray": "abc"}, "10.10.20.5", viaForeign},
		{"127.0.0.1:4000", nil, "127.0.0.1", viaServer},
		{"[::1]:4000", nil, "::1", viaServer},
		{"127.0.0.1:4000", map[string]string{"X-Forwarded-For": "9.9.9.9, 10.10.20.5"}, "10.10.20.5", viaProxy},
		{"127.0.0.1:4000", map[string]string{"X-Forwarded-For": "6.6.6.6, 203.0.113.7, 127.0.0.1", "Cf-Ray": "x"}, "203.0.113.7", viaCloudflare},
		{"127.0.0.1:4000", map[string]string{"X-Forwarded-For": "10.10.20.5", "CF-Connecting-IP": "10.10.20.9"}, "10.10.20.5", viaCloudflare},
		{"127.0.0.1:4000", map[string]string{"X-Forwarded-For": "kaputt"}, "", viaUnknown},
		{"127.0.0.1:4000", map[string]string{"Forwarded": "for=1.2.3.4"}, "", viaUnknown},
		{"127.0.0.1:4000", map[string]string{"X-Forwarded-For": "127.0.0.1", "Cdn-Loop": "cloudflare"}, "", viaCloudflare},
		{"127.0.0.1:4000", map[string]string{"X-Forwarded-For": " [2001:db8::7]:443 ,kaputt"}, "", viaUnknown},
		{"127.0.0.1:4000", map[string]string{"X-Forwarded-For": "100.64.1.2, kaputt"}, "", viaUnknown},
		{"127.0.0.1:4000", map[string]string{"X-Forwarded-For": "1.2.3.4,"}, "", viaUnknown}, // leerer rechtester Eintrag: unbekannt, so gewollt
		{"127.0.0.1:4000", map[string]string{"X-Forwarded-For": "::ffff:10.10.20.5"}, "10.10.20.5", viaProxy},
		{"kaputt", nil, "", viaUnknown},
		{"127.0.0.1:4000", map[string]string{"X-Forwarded-For": "10.10.20.5, 0.0.0.0"}, "10.10.20.5", viaProxy},
		{"127.0.0.1:4000", map[string]string{"X-Forwarded-For": "10.10.20.5, ::"}, "10.10.20.5", viaProxy},
		{"127.0.0.1:4000", map[string]string{"X-Forwarded-For": "0.0.0.0"}, "", viaUnknown},
		{"127.0.0.1:4000", map[string]string{"X-Forwarded-For": "fe80::1%eth0"}, "fe80::1", viaProxy},
		{"127.0.0.1:4000", map[string]string{"X-Forwarded-For": "[fe80::1%eth0]:443"}, "fe80::1", viaProxy},
	}
	for _, c := range cases {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = c.remote
		for k, v := range c.hdr {
			r.Header.Set(k, v)
		}
		got, via := originAddr(r)
		s := ""
		if got.IsValid() {
			s = got.String()
		}
		if s != c.addr || via != c.via {
			t.Errorf("%s %v: got (%q, %s), want (%q, %s)", c.remote, c.hdr, s, via, c.addr, c.via)
		}
	}
}

func TestOriginAddrMultipleForwardedHeaders(t *testing.T) {
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "127.0.0.1:4000"
	r.Header.Add("X-Forwarded-For", "9.9.9.9")
	r.Header.Add("X-Forwarded-For", "203.0.113.7")
	got, via := originAddr(r)
	if got.String() != "203.0.113.7" || via != viaProxy {
		t.Fatalf("got (%s, %s)", got, via)
	}
}

func TestSenderKeyIgnoresCloudflareHeader(t *testing.T) {
	var keys []string
	for _, cf := range []string{"", "1.1.1.1"} {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = "127.0.0.1:4000"
		r.Header.Set("X-Forwarded-For", "203.0.113.7")
		if cf != "" {
			r.Header.Set("CF-Connecting-IP", cf)
		}
		a, _ := originAddr(r)
		keys = append(keys, senderKey(requestOrigin{Addr: a}))
	}
	if keys[0] != "absender:203.0.113.7" || keys[1] != keys[0] {
		t.Fatalf("keys %v", keys)
	}
	if got := senderKey(requestOrigin{}); got != "absender:unbekannt" {
		t.Fatalf("got %q", got)
	}
}

func TestIsTailnetAddr(t *testing.T) {
	for s, want := range map[string]bool{
		"100.101.1.2": true, "100.63.0.1": false, "100.128.0.1": false,
		"fd7a:115c:a1e0::1": true, "10.10.20.5": false, "::ffff:100.101.1.2": true,
	} {
		a, ok := parseOriginAddr(s)
		if !ok || isTailnetAddr(a) != want {
			t.Errorf("%s: want %v", s, want)
		}
	}
}

func TestEasyClientUsesOriginAddr(t *testing.T) {
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "127.0.0.1:4000"
	r.Header.Set("X-Forwarded-For", "203.0.113.7")
	r.Header.Set("CF-Connecting-IP", "1.1.1.1")
	if got := easyClient(r); got != "203.0.113.7" {
		t.Fatalf("got %q", got)
	}
}

func TestSenderKeyNormalizesAddress(t *testing.T) {
	a := netip.MustParseAddr("::ffff:10.10.20.5")
	b := netip.MustParseAddr("10.10.20.5")
	if senderKey(requestOrigin{Addr: a}) != senderKey(requestOrigin{Addr: b}) || senderKey(requestOrigin{Addr: a}) != "absender:10.10.20.5" {
		t.Fatalf("%q %q", senderKey(requestOrigin{Addr: a}), senderKey(requestOrigin{Addr: b}))
	}
	z := netip.MustParseAddr("fe80::1%eth0")
	if senderKey(requestOrigin{Addr: z}) != "absender:fe80::1" {
		t.Fatalf("%q", senderKey(requestOrigin{Addr: z}))
	}
}
