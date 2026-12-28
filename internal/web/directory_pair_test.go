package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Prüfwerte aus der Schnittstellenbeschreibung von domainctl: Beide Seiten müssen genau diese Werte errechnen.
func TestDirectoryProofVectors(t *testing.T) {
	secret := directoryCodeSecret("acde-fhjk-MNPQ-RTUV")
	if secret != "ACDEFHJKMNPQRTUV" {
		t.Fatalf("Geheimnis: %q", secret)
	}
	req, resp := []byte(`{"a":1}`), []byte(`{"b":2}`)
	if got, want := directoryProofRequest(secret, "/kopplung", req), "2cced33da3cb9c40e0d94fe64c3fc9e10af25ada8201b658f7f1f45a70bb469f"; got != want {
		t.Errorf("frage = %s, soll %s", got, want)
	}
	if got, want := directoryProofResponse(secret, "/kopplung", req, resp), "b21387f26d9fcd17de0676a84fdbc492cc424999ea8414e48b5238576818af53"; got != want {
		t.Errorf("antwort = %s, soll %s", got, want)
	}
}

func TestDirectoryPairCode(t *testing.T) {
	seen := map[string]bool{}
	for range 200 {
		c, err := newDirectoryCode()
		if err != nil || len(c) != 16 || strings.Trim(c, "ACDEFHJKMNPQRTUVWXY3479") != "" {
			t.Fatalf("Code %q %v", c, err)
		}
		if seen[c] {
			t.Fatal("Code doppelt")
		}
		seen[c] = true
	}
	if got := directoryCodeShow("ACDEFHJKMNPQRTUV"); got != "ACDE-FHJK-MNPQ-RTUV" {
		t.Errorf("Anzeige %q", got)
	}
}

func TestDirectoryPairWindow(t *testing.T) {
	now := time.Now()
	w := &directoryRun{}
	if c, _ := w.window(now); c != "" {
		t.Fatal("ohne Aktivieren offen")
	}
	gen := w.open("CODE", now)
	if c, g := w.window(now.Add(119 * time.Second)); c != "CODE" || g != gen {
		t.Fatal("Fenster nach 119 s zu")
	}
	if c, _ := w.window(now.Add(120 * time.Second)); c != "" {
		t.Fatal("Fenster nach 120 s noch offen")
	}
	// „unklar“ verlängert genau einmal
	gen = w.open("CODE", now)
	w.renew(gen, "abdruck", now.Add(100*time.Second))
	if c, _ := w.window(now.Add(219 * time.Second)); c == "" {
		t.Fatal("Fenster beginnt nach „unklar“ nicht neu")
	}
	w.renew(gen, "abdruck", now.Add(200*time.Second))
	if c, _ := w.window(now.Add(221 * time.Second)); c != "" {
		t.Fatal("Fenster beginnt ein zweites Mal neu")
	}
	// nach fünf falschen Beweisen zu; ein altes Fenster zählt nicht fürs neue
	old := gen
	gen = w.open("CODE", now)
	w.fail(old)
	for i := range 5 {
		if c, _ := w.window(now); c == "" {
			t.Fatalf("nach %d Fehlversuchen zu", i)
		}
		w.fail(gen)
	}
	if c, _ := w.window(now); c != "" {
		t.Fatal("nach 5 Fehlversuchen noch offen")
	}
}

func TestDirectoryDeviceList(t *testing.T) {
	fp := strings.Repeat("Ab", 32)
	dev := func(addr string) []dirDevice { return []dirDevice{{Name: "geraet-a", Adresse: addr, Abdruck: fp}} }
	good, err := directoryDevices("dclb_abc", dev("https://10.20.30.5:8080/pdh/lebt"))
	if err != nil || len(good) != 1 || good[0].Adresse != "https://10.20.30.5:8080/pdh/lebt" || good[0].Abdruck != strings.ToLower(fp) {
		t.Fatalf("gültig: %v %v", good, err)
	}
	if _, err := directoryDevices("", nil); err != nil {
		t.Errorf("leere Liste: %v", err)
	}
	for _, addr := range []string{
		"http://10.20.30.5:8080/pdh/lebt", "https://8.8.8.8:8080/pdh/lebt", "https://127.0.0.1:8080/pdh/lebt", "https://169.254.1.1/pdh/lebt",
		"https://100.64.0.7:8080/pdh/lebt", "https://[fd7a:115c:a1e0::1]:8080/pdh/lebt", "https://geraet-a.example.org:8080/pdh/lebt",
		"https://10.20.30.5:8080/pdh/lebt/", "https://10.20.30.5:8080/pdh/lebt?x=1", "https://10.20.30.5:8080/pdh/lebt#x", "https://a:b@10.20.30.5:8080/pdh/lebt",
		"https://10.20.30.5:8080/pdh%2Flebt", "https://10.20.30.5:0/pdh/lebt", "https://10.20.30.5:99999/pdh/lebt", "https://[::ffff:8.8.8.8]/pdh/lebt", "",
	} {
		if _, err := directoryDevices("dclb_abc", dev(addr)); err == nil {
			t.Errorf("angenommen: %q", addr)
		}
	}
	if _, err := directoryDevices("pdhd_abc", dev("https://10.20.30.5/pdh/lebt")); err == nil {
		t.Error("fremder Schlüssel angenommen")
	}
	if _, err := directoryDevices("dclb_abc", append(dev("https://10.20.30.5/pdh/lebt"), dev("https://10.20.30.6/pdh/lebt")...)); err == nil {
		t.Error("doppelter Name angenommen")
	}
	if _, err := directoryDevices("dclb_abc", []dirDevice{{Name: "geraet-a", Adresse: "https://10.20.30.5/pdh/lebt", Abdruck: "zz"}}); err == nil {
		t.Error("ungültiger Abdruck angenommen")
	}
}

func certPrint(s *httptest.Server) string {
	sum := sha256.Sum256(s.Certificate().Raw)
	return hex.EncodeToString(sum[:])
}

func TestDirectoryOwnCert(t *testing.T) {
	s := httptest.NewTLSServer(http.NotFoundHandler())
	defer s.Close()
	_, p, _ := net.SplitHostPort(s.Listener.Addr().String())
	port, _ := strconv.Atoi(p)
	for _, name := range []string{"192.168.7.20", "pdh.example.org"} {
		if got, err := directoryOwnCert(context.Background(), port, name); err != nil || got != certPrint(s) {
			t.Errorf("%s: %s %v", name, got, err)
		}
	}
	s.Close()
	if _, err := directoryOwnCert(context.Background(), port, "192.168.7.20"); err == nil {
		t.Error("nicht erreichbar, aber kein Fehler")
	}
}

// Der Geräteschlüssel geht nur an das Gerät mit dem gemeldeten Zertifikat; nur eine richtige 200 zählt.
func TestDirectoryProbe(t *testing.T) {
	status, body, asked := 200, `{"geraet":"geraet-a","hauptgeraet":true,"domaene":true,"anmeldung":false}`, 0
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		if r.Header.Get("Authorization") != "Bearer dclb_x" || r.URL.Path != "/pdh/lebt" {
			t.Errorf("Anfrage: %s %q", r.URL.Path, r.Header.Get("Authorization"))
		}
		if status == 302 {
			w.Header().Set("Location", "/anderswo")
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	defer s.Close()
	d := dirDevice{Name: "geraet-a", Adresse: s.URL + "/pdh/lebt", Abdruck: certPrint(s)}
	// Vorgabe: dieser Rechner ist kein erlaubtes Ziel, es geht keine Anfrage hinaus
	if p := directoryProbe(context.Background(), d, "dclb_x"); p.State != dirGone || asked != 0 {
		t.Fatalf("Loopback erlaubt: %+v, %d Anfragen", p, asked)
	}
	old := directoryOutbound
	directoryOutbound.allowLoopback = true
	defer func() { directoryOutbound = old }()
	p := directoryProbe(context.Background(), d, "dclb_x")
	if p.State != dirOK || !p.Main || !p.Domain {
		t.Fatalf("lebt: %+v", p)
	}
	for code, want := range map[int]string{401: dirDenied, 404: dirUncoupled, 503: dirUnknown, 302: dirOdd, 500: dirOdd} {
		status = code
		if p := directoryProbe(context.Background(), d, "dclb_x"); p.State != want {
			t.Errorf("%d: %q, soll %q", code, p.State, want)
		}
	}
	status, body = 200, `<html>`
	if p := directoryProbe(context.Background(), d, "dclb_x"); p.State != dirOdd {
		t.Errorf("kein JSON: %q", p.State)
	}
	before := asked
	d.Abdruck = strings.Repeat("0", 64)
	if p := directoryProbe(context.Background(), d, "dclb_x"); p.State != dirOtherCert || asked != before {
		t.Errorf("anderes Zertifikat: %q, Anfragen %d statt %d", p.State, asked, before)
	}
	s.Close()
	if p := directoryProbe(context.Background(), d, "dclb_x"); p.State != dirGone {
		t.Errorf("nicht erreichbar: %q", p.State)
	}
}

func TestDirectoryTimes(t *testing.T) {
	for _, c := range []struct {
		warn, ticket int
		ok           bool
	}{{1440, 1440, true}, {5, 5, true}, {5, 5760, true}, {4, 60, false}, {60, 59, false}, {60, 5761, false}} {
		if err := directoryTimesOK(c.warn, c.ticket); (err == nil) != c.ok {
			t.Errorf("%d/%d: %v", c.warn, c.ticket, err)
		}
	}
}
