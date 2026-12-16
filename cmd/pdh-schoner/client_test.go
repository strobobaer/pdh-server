package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"pdh/internal/schoner"
)

func testClient(t *testing.T, h http.Handler) (*client, *httptest.Server) {
	t.Helper()
	srv := httptest.NewTLSServer(h)
	t.Cleanup(srv.Close)
	base, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return newClientWith(base, srv.Client().Transport), srv
}

func reply(status int, kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(schoner.ErrorResponse{Error: "x", Kind: kind})
	}
}

func TestClientErrors(t *testing.T) {
	ctx := context.Background()
	login := func(c *client) error { _, err := c.login(ctx, "pdht_geheim", "Windows"); return err }
	pair := func(c *client) error { _, err := c.pair(ctx, "ABCD", "PC-1", "Windows", "", ""); return err }
	cases := []struct {
		name   string
		status int
		kind   string
		call   func(*client) error
		want   error
	}{
		{"401 gesperrt", 401, "gesperrt", login, errRevoked},
		{"403 aussen", 403, "aussen", login, errOutside},
		{"403 aussen koppeln", 403, "aussen", pair, errOutside},
		{"409 voll", 409, "voll", pair, errFull},
		{"422 code", 422, "code", pair, errCode},
		{"503 spiegel", 503, "spiegel", login, errMirror},
		{"409 Anmeldung aus", 409, "", login, errDisabled},
		{"409 Abmeldung aus", 409, "", func(c *client) error { return c.logout(ctx, "s") }, errDisabled},
		{"401 Programm", 401, "gesperrt", func(c *client) error { return c.program(ctx, "p", io.Discard, 10) }, errRevoked},
		{"403 von Hand gesperrt (koppeln)", 403, schoner.ErrCodeLocked, pair, errLocked},
		{"401 von Hand gesperrt (anmelden)", 401, schoner.ErrCodeLocked, login, errLocked},
	}
	for _, tc := range cases {
		c, _ := testClient(t, reply(tc.status, tc.kind))
		if err := tc.call(c); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v, erwartet %v", tc.name, err, tc.want)
		}
	}
	// ein anderer Fehlerstatus: allgemeiner Fehler, keiner der bekannten
	c, _ := testClient(t, reply(500, ""))
	if err := login(c); err == nil || errors.Is(err, errOffline) || errors.Is(err, errRevoked) {
		t.Errorf("500: %v", err)
	}
}

func TestClientSuccess(t *testing.T) {
	var gotLogin schoner.LoginRequest
	var gotPair schoner.PairRequest
	var gotURL, gotCookie, gotLogout string
	mux := http.NewServeMux()
	mux.HandleFunc(schoner.PathPair, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotPair)
		_ = json.NewEncoder(w).Encode(schoner.PairResponse{DeviceID: "dev-1", Secret: "pdht_neu", Profile: "Allgemein"})
	})
	mux.HandleFunc(schoner.PathLogin, func(w http.ResponseWriter, r *http.Request) {
		gotURL = r.URL.String()
		_ = json.NewDecoder(r.Body).Decode(&gotLogin)
		_ = json.NewEncoder(w).Encode(schoner.LoginResponse{Pass: "ausweis", Exp: 5, RenewAfter: 1800, Allow: []string{"https://wetter.example"}})
	})
	mux.HandleFunc(schoner.PathLogout, func(w http.ResponseWriter, r *http.Request) {
		var l schoner.LoginRequest
		_ = json.NewDecoder(r.Body).Decode(&l)
		gotLogout = l.Secret
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc(schoner.PathProgram, func(w http.ResponseWriter, r *http.Request) {
		if ck, err := r.Cookie("pdh_saver"); err == nil {
			gotCookie = ck.Value
		}
		_, _ = w.Write([]byte("MZ-programm"))
	})
	c, _ := testClient(t, mux)
	ctx := context.Background()

	pr, err := c.pair(ctx, "ABCD", "PC-1", "Windows 11", "alt-id", "alt-geheim")
	if err != nil || pr.DeviceID != "dev-1" || pr.Secret != "pdht_neu" {
		t.Fatalf("pair: %+v %v", pr, err)
	}
	if gotPair.Code != "ABCD" || gotPair.Name != "PC-1" || gotPair.Version != schoner.ProgramVersion || gotPair.PrevDeviceID != "alt-id" || gotPair.PrevSecret != "alt-geheim" {
		t.Errorf("pair-Körper: %+v", gotPair)
	}

	lr, err := c.login(ctx, "pdht_geheim", "Windows 11")
	if err != nil || lr.Pass != "ausweis" || lr.RenewAfter != 1800 || len(lr.Allow) != 1 {
		t.Fatalf("login: %+v %v", lr, err)
	}
	if gotLogin.Secret != "pdht_geheim" || gotLogin.Version != schoner.ProgramVersion {
		t.Errorf("login-Körper: %+v", gotLogin)
	}
	if strings.Contains(gotURL, "pdht_geheim") || strings.Contains(gotURL, "?") {
		t.Errorf("Geheimnis oder Parameter in der Adresse: %s", gotURL)
	}

	if err := c.logout(ctx, "pdht_geheim"); err != nil || gotLogout != "pdht_geheim" {
		t.Errorf("logout: %v %q", err, gotLogout)
	}

	var buf bytes.Buffer
	if err := c.program(ctx, "ausweis", &buf, 100); err != nil || buf.String() != "MZ-programm" || gotCookie != "ausweis" {
		t.Errorf("program: %v %q %q", err, buf.String(), gotCookie)
	}
	// Programmdatei über max
	buf.Reset()
	if err := c.program(ctx, "ausweis", &buf, 5); !errors.Is(err, errTooBig) {
		t.Errorf("Programm über max: %v", err)
	}
	if err := c.program(ctx, "ausweis", &buf, 0); !errors.Is(err, errTooBig) {
		t.Errorf("max 0: %v", err)
	}
}

func TestClientLimits(t *testing.T) {
	ctx := context.Background()
	// Antwort über 64 KB
	c, _ := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"pass":"` + strings.Repeat("a", maxReplySize) + `"}`))
	}))
	if _, err := c.login(ctx, "s", "w"); !errors.Is(err, errTooBig) {
		t.Errorf("große Antwort: %v", err)
	}
	// Unsinn statt JSON
	c, _ = testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("<html>")) }))
	if _, err := c.login(ctx, "s", "w"); err == nil {
		t.Error("kein JSON angenommen")
	}
	// Zeitlimit: Anfrage hängt, Abbruch → "PDH nicht erreichbar"
	done := make(chan struct{})
	c, srv := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-done:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(func() { close(done) })
	_ = srv
	short, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	if _, err := c.login(short, "s", "w"); !errors.Is(err, errOffline) {
		t.Errorf("Zeitlimit: %v", err)
	}
	// Server weg: ebenfalls offline
	c2, srv2 := testClient(t, reply(200, ""))
	srv2.Close()
	if _, err := c2.login(ctx, "s", "w"); !errors.Is(err, errOffline) {
		t.Errorf("Server weg: %v", err)
	}
	// das eingebaute Zeitlimit ist 10 s
	nc, err := newClient("https://pdh.example", false)
	if err != nil || nc.hc.Timeout != 10*time.Second {
		t.Errorf("newClient: %v %v", nc, err)
	}
}

func TestClientRedirects(t *testing.T) {
	ctx := context.Background()
	var other atomic.Int32
	var gotBody atomic.Value
	otherSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		other.Add(1)
		b, _ := io.ReadAll(r.Body)
		gotBody.Store(string(b))
		_ = json.NewEncoder(w).Encode(schoner.LoginResponse{Pass: "fremd"})
	}))
	defer otherSrv.Close()
	for _, code := range []int{301, 302, 307, 308} {
		c, _ := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, otherSrv.URL+"/schoner/pc/anmelden", code)
		}))
		_, err := c.login(ctx, "pdht_geheim", "w")
		if err == nil || !errors.Is(err, errRedirect) {
			t.Errorf("%d: Weiterleitung auf anderen Host nicht abgewiesen: %v", code, err)
		}
		if err != nil && strings.Contains(err.Error(), "pdht_geheim") {
			t.Errorf("Geheimnis im Fehler: %v", err)
		}
	}
	if other.Load() != 0 {
		t.Errorf("anderer Host wurde angefragt (%d mal), Körper %v", other.Load(), gotBody.Load())
	}
	// Weiterleitung auf denselben Host (anderer Weg) geht
	c, srv := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == schoner.PathLogin {
			http.Redirect(w, r, "/schoner/pc/anmelden2", http.StatusTemporaryRedirect)
			return
		}
		_ = json.NewEncoder(w).Encode(schoner.LoginResponse{Pass: "ok"})
	}))
	_ = srv
	if lr, err := c.login(ctx, "s", "w"); err != nil || lr.Pass != "ok" {
		t.Errorf("gleicher Host: %+v %v", lr, err)
	}
	// Endlosschleife wird abgebrochen
	c, _ = testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, r.URL.Path, 307) }))
	if _, err := c.login(ctx, "s", "w"); !errors.Is(err, errRedirect) {
		t.Errorf("Schleife: %v", err)
	}
	// nie von https auf http (CheckRedirect direkt: der Testserver spricht nur https)
	base, _ := url.Parse("https://pdh.example")
	cc := newClientWith(base, nil)
	req, _ := http.NewRequest("GET", "http://pdh.example/x", nil)
	if err := cc.hc.CheckRedirect(req, nil); !errors.Is(err, errRedirect) {
		t.Errorf("https auf http: %v", err)
	}
	req, _ = http.NewRequest("GET", "https://pdh.example/x", nil)
	if err := cc.hc.CheckRedirect(req, nil); err != nil {
		t.Errorf("gleicher Host: %v", err)
	}
	req, _ = http.NewRequest("GET", "https://pdh.example:8443/x", nil)
	if err := cc.hc.CheckRedirect(req, nil); !errors.Is(err, errRedirect) {
		t.Errorf("anderer Port: %v", err)
	}
}

func TestClientSecretOnlyInBody(t *testing.T) {
	const secret = "pdht_nur_im_koerper"
	var seen []string
	c, _ := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		seen = append(seen, r.URL.String(), r.Method, r.Header.Get("Authorization"), r.Header.Get("Referer"))
		for _, ck := range r.Cookies() {
			seen = append(seen, ck.Value)
		}
		var l schoner.LoginRequest
		if err := json.Unmarshal(b, &l); err != nil || l.Secret != secret {
			t.Errorf("Körper enthält das Geheimnis nicht: %s", b)
		}
		_ = json.NewEncoder(w).Encode(schoner.LoginResponse{Pass: "p"})
	}))
	if _, err := c.login(context.Background(), secret, "w"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(seen, "|"), secret) {
		t.Errorf("Geheimnis außerhalb des Körpers: %v", seen)
	}
}

func TestNewClientRules(t *testing.T) {
	for _, s := range []string{"http://pdh.example", "ftp://pdh.example", "https://u@pdh.example", "https://pdh.example/pfad", "", "pdh.example", "https://pdh.example?x=1"} {
		if _, err := newClient(s, false); err == nil {
			t.Errorf("angenommen: %q", s)
		}
	}
	for _, s := range []string{"https://pdh.example", "https://pdh.example:8443", "https://pdh.example/"} {
		if _, err := newClient(s, false); err != nil {
			t.Errorf("abgelehnt: %q: %v", s, err)
		}
	}
	if _, err := newClient("http://127.0.0.1:8090", true); err != nil {
		t.Errorf("Laborbau: %v", err)
	}
}

// Herunterladen der Programmdatei: kein 10-s-Gesamtlimit, nur Stillstand zählt.
func TestClientProgramSlowButSteady(t *testing.T) {
	old := programIdleTimeout
	programIdleTimeout = 300 * time.Millisecond
	t.Cleanup(func() { programIdleTimeout = old })
	c, _ := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for i := 0; i < 20; i++ { // 1 s in Stücken zu 50 ms: länger als die Stillstandsgrenze, aber nie still
			_, _ = w.Write([]byte("0123456789"))
			w.(http.Flusher).Flush()
			time.Sleep(50 * time.Millisecond)
		}
	}))
	var buf bytes.Buffer
	if err := c.program(context.Background(), "p", &buf, 1000); err != nil || buf.Len() != 200 {
		t.Fatalf("langsam, aber stetig: %v %d", err, buf.Len())
	}
	if c.hc.Timeout != clientTimeout || c.programClient().Timeout != 0 {
		t.Error("Gesamtlimit: normaler Client 10 s, Programm-Client keins")
	}
}

func TestClientProgramStall(t *testing.T) {
	old := programIdleTimeout
	programIdleTimeout = 300 * time.Millisecond
	t.Cleanup(func() { programIdleTimeout = old })
	done := make(chan struct{})
	t.Cleanup(func() { close(done) })
	c, _ := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("kopf"))
		w.(http.Flusher).Flush()
		select {
		case <-done:
		case <-r.Context().Done():
		}
	}))
	start := time.Now()
	var buf bytes.Buffer
	err := c.program(context.Background(), "p", &buf, 1000)
	if !errors.Is(err, errOffline) {
		t.Fatalf("Stillstand: %v", err)
	}
	if d := time.Since(start); d < 250*time.Millisecond || d > 3*time.Second {
		t.Errorf("Abbruch nach %v", d)
	}
}

func TestClientProgramRedirect(t *testing.T) {
	var other atomic.Int32
	otherSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		other.Add(1)
		_, _ = w.Write([]byte("fremd"))
	}))
	defer otherSrv.Close()
	c, _ := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, otherSrv.URL+"/x", http.StatusFound)
	}))
	var buf bytes.Buffer
	if err := c.program(context.Background(), "p", &buf, 100); !errors.Is(err, errRedirect) || other.Load() != 0 || buf.Len() != 0 {
		t.Errorf("Weiterleitung: %v %d %d", err, other.Load(), buf.Len())
	}
}
