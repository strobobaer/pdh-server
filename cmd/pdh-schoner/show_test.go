package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"pdh/internal/schoner"
)

func TestInputWatch(t *testing.T) {
	w := newInputWatch(100, point{500, 500})
	if end, _ := w.step(100, point{500, 500}); end {
		t.Fatal("ohne Eingabe beendet")
	}
	if end, _ := w.step(110, point{503, 502}); end {
		t.Fatal("Zittern der Maus beendet")
	}
	if end, why := w.step(120, point{503, 502}); !end || why == "" {
		t.Fatal("Taste ohne Bewegung nicht erkannt")
	}
	w = newInputWatch(100, point{500, 500})
	if end, _ := w.step(110, point{507, 505}); !end {
		t.Fatal("Bewegung über 10 px nicht erkannt")
	}
}

func TestStartState(t *testing.T) {
	cases := []struct {
		secret bool
		err    error
		want   screenState
	}{
		{false, nil, stateNotPaired}, {true, nil, stateShow}, {true, errOffline, stateOffline},
		{true, errOutside, stateOutside}, {true, errRevoked, stateRevoked}, {true, errDisabled, stateDisabled},
		{true, errMirror, stateOffline},
	}
	for _, c := range cases {
		if got := startState(c.secret, c.err); got != c.want {
			t.Errorf("%v/%v: %v, want %v", c.secret, c.err, got, c.want)
		}
	}
	for s := stateShow; s <= stateNoWebView; s++ {
		h := fallbackHTML(s, "de")
		if strings.Contains(h, "http://") || strings.Contains(h, "https://") || strings.Contains(h, "<script src") {
			t.Errorf("Ersatzseite %d lädt von außen", s)
		}
	}
}

// Die Ersatzseite nennt den Zustand, hat eine Uhr ohne Netz und setzt Texte nur maskiert ein.
func TestFallbackHTMLContent(t *testing.T) {
	h := fallbackHTML(stateOffline, "de")
	for _, want := range []string{"PDH nicht erreichbar", "Neuer Versuch in 60 s", `id="uhr"`, "setInterval", `lang="de"`, "default-src 'none'"} {
		if !strings.Contains(h, want) {
			t.Errorf("Ersatzseite ohne %q", want)
		}
	}
	if strings.Contains(h, "{{") {
		t.Error("Platzhalter nicht ersetzt")
	}
	if en := fallbackHTML(stateRevoked, "en"); !strings.Contains(en, `lang="en"`) || strings.Contains(en, "gekoppelt") {
		t.Error("englische Ersatzseite enthält deutschen Text")
	}
	if !strings.Contains(fallbackHTML(stateRevoked, "de"), "Gerät nicht mehr gekoppelt") {
		t.Error("Text für gesperrte Geräte fehlt")
	}
	if !strings.Contains(fallbackHTML(stateNoWebView, "de"), "WebView2 fehlt") {
		t.Error("Text für fehlendes WebView2 fehlt")
	}
	// unbekannte Sprache → Englisch, Sprachkennung nie ungeprüft in die Seite
	if x := fallbackHTML(stateOffline, `"><script>`); strings.Contains(x, "<script>\"") || !strings.Contains(x, `lang="en"`) {
		t.Error("Sprachkennung ungeprüft übernommen")
	}
}

func TestUILang(t *testing.T) {
	for id, want := range map[uint16]string{0x0407: "de", 0x0C07: "de", 0x0807: "de", 0x0409: "en", 0x040C: "en", 0: "en"} {
		if got := langFromLangID(id); got != want {
			t.Errorf("%04x: %s, want %s", id, got, want)
		}
	}
}

// Navigationen und Teilressourcen werden getrennt geprüft: die leere Seite und die eigene Ersatzseite
// (NavigateToString) sind als Navigation erlaubt, als Ressource nie.
func TestNavAllowed(t *testing.T) {
	a, err := newAllowList("https://pdh.example", []string{"https://grafana.example/d/"}, false)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		uri               string
		frame, expectHTML bool
		want              bool
	}{
		{"https://pdh.example/schoner?pc=1", false, false, true},
		{"https://pdh.example/tickets", false, false, false},
		{"https://pdh.example/schoner/pc/anmelden", false, false, false},
		{"about:blank", false, false, true},
		{"about:blank", true, false, true},
		{"about:srcdoc", true, false, true},
		{"about:srcdoc", false, false, false},
		{"data:text/html;charset=utf-8;base64,PGI+", false, true, true},
		{"data:text/html;charset=utf-8;base64,PGI+", false, false, false},
		{"data:text/html;charset=utf-8;base64,PGI+", true, true, false},
		{"javascript:alert(1)", false, true, false},
		{"blob:https://pdh.example/0a1b", false, false, false},
		{"mailto:x@example.com", false, false, false},
		{"https://grafana.example/d/abc", true, false, true},
		{"https://evil.example/", true, false, false},
		{"file:///C:/Windows/win.ini", false, true, false},
	}
	for _, c := range cases {
		if got := navAllowed(a, c.uri, c.frame, c.expectHTML); got != c.want {
			t.Errorf("navAllowed(%q, frame=%v, html=%v) = %v, want %v", c.uri, c.frame, c.expectHTML, got, c.want)
		}
	}
	for _, u := range []string{"about:blank", "data:text/html,x", "blob:https://pdh.example/1", "https://pdh.example/tickets"} {
		if resourceAllowed(a, u) {
			t.Errorf("Ressource %q erlaubt", u)
		}
	}
	if !resourceAllowed(a, "https://pdh.example/vendor/1/x.css") {
		t.Error("eigene Ressource abgelehnt")
	}
	// ohne Sperrliste (noch kein Server bekannt) ist nichts erlaubt außer der leeren Seite
	if resourceAllowed(nil, "https://pdh.example/schoner") || navAllowed(nil, "https://pdh.example/schoner", false, false) ||
		!navAllowed(nil, "about:blank", false, false) {
		t.Error("leere Sperrliste falsch")
	}
}

func TestWakeScript(t *testing.T) {
	for _, want := range []string{"keydown", "pointerdown", "wheel", "touchstart", "contextmenu", "mousemove", `postMessage("ende")`, "window.open", "true"} {
		if !strings.Contains(wakeScript, want) {
			t.Errorf("wakeScript ohne %q", want)
		}
	}
	if strings.Contains(wakeScript, "http") {
		t.Error("wakeScript enthält eine Adresse")
	}
}

func TestRenewDelay(t *testing.T) {
	for in, want := range map[int]time.Duration{0: 30 * time.Minute, 5: time.Minute, 1800: 30 * time.Minute, 100000: time.Hour} {
		if got := renewDelay(in); got != want {
			t.Errorf("renewDelay(%d) = %v, want %v", in, got, want)
		}
	}
}

// fakeConn spielt das PDH für connect.
type fakeConn struct {
	pairs     []schoner.PairRequest
	logins    []string
	pairErr   error
	loginErrs []error // je Anmeldung, danach nil
}

func (f *fakeConn) pair(_ context.Context, code, name, osInfo, prevID, prevSecret string) (schoner.PairResponse, error) {
	f.pairs = append(f.pairs, schoner.PairRequest{Code: code, Name: name, OS: osInfo, PrevDeviceID: prevID, PrevSecret: prevSecret})
	if f.pairErr != nil {
		return schoner.PairResponse{}, f.pairErr
	}
	return schoner.PairResponse{DeviceID: "neu-1", Secret: "neues-geheimnis", Profile: "P"}, nil
}

func (f *fakeConn) login(_ context.Context, secret, _ string) (schoner.LoginResponse, error) {
	f.logins = append(f.logins, secret)
	if n := len(f.logins) - 1; n < len(f.loginErrs) && f.loginErrs[n] != nil {
		return schoner.LoginResponse{}, f.loginErrs[n]
	}
	return schoner.LoginResponse{Pass: "ausweis", RenewAfter: 1800, Allow: []string{"https://grafana.example"}}, nil
}

func TestConnect(t *testing.T) {
	type saved struct {
		c      config
		secret string
	}
	run := func(e connectEnv, f *fakeConn) (session, []saved, []string) {
		var s []saved
		var dialed []string
		if e.save == nil {
			e.save = func(c config, secret string) error { s = append(s, saved{c, secret}); return nil }
		}
		e.dial = func(server string) (connector, error) { dialed = append(dialed, server); return f, nil }
		return connect(context.Background(), e), s, dialed
	}

	t.Run("nicht gekoppelt ohne Richtlinie", func(t *testing.T) {
		f := &fakeConn{}
		got, s, dialed := run(connectEnv{name: "PC1"}, f)
		if got.state != stateNotPaired || len(s) != 0 || len(dialed) != 0 {
			t.Fatalf("%+v %v %v", got, s, dialed)
		}
	})

	t.Run("nicht speicherbar: nie koppeln", func(t *testing.T) {
		f := &fakeConn{}
		e := connectEnv{name: "PC1", pol: policy{Server: "https://pdh.example", Code: "ABCD"}, noSave: true}
		got, _, dialed := run(e, f)
		if got.state != stateNotPaired || len(f.pairs) != 0 || len(dialed) != 0 {
			t.Fatalf("%+v %+v", got, f.pairs)
		}
	})

	t.Run("koppeln über die Richtlinie", func(t *testing.T) {
		f := &fakeConn{}
		e := connectEnv{name: "PC1", osInfo: "Windows 10.0", pol: policy{Server: "https://pdh.example", Code: "ABCD"}, cfg: config{MainOnly: true}}
		got, s, _ := run(e, f)
		if got.state != stateShow || got.server != "https://pdh.example" || got.login.Pass != "ausweis" {
			t.Fatalf("%+v", got)
		}
		if len(f.pairs) != 1 || f.pairs[0].Code != "ABCD" || f.pairs[0].Name != "PC1" || f.pairs[0].PrevDeviceID != "" {
			t.Fatalf("Kopplung: %+v", f.pairs)
		}
		if len(s) != 1 || s[0].secret != "neues-geheimnis" || s[0].c.DeviceID != "neu-1" || s[0].c.Server != "https://pdh.example" || !s[0].c.MainOnly {
			t.Fatalf("gespeichert: %+v", s)
		}
		if len(f.logins) != 1 || f.logins[0] != "neues-geheimnis" {
			t.Fatalf("Anmeldung: %v", f.logins)
		}
	})

	t.Run("Kopplung scheitert", func(t *testing.T) {
		f := &fakeConn{pairErr: errOffline}
		e := connectEnv{name: "PC1", pol: policy{Server: "https://pdh.example", Code: "ABCD"}}
		got, s, _ := run(e, f)
		if got.state != stateOffline || len(s) != 0 {
			t.Fatalf("%+v %v", got, s)
		}
		f = &fakeConn{pairErr: errCode}
		if got, _, _ := run(e, f); got.state != stateNotPaired {
			t.Fatalf("ungültiger Code: %v", got.state)
		}
	})

	t.Run("gesperrt: neu koppeln mit alter Kennung", func(t *testing.T) {
		f := &fakeConn{loginErrs: []error{errRevoked}}
		e := connectEnv{name: "PC1", secret: "altes", cfg: config{Server: "https://pdh.example", DeviceID: "alt-1", Name: "Büro"},
			pol: policy{Server: "https://PDH.example:443", Code: "NEU1"}}
		got, s, _ := run(e, f)
		if got.state != stateShow {
			t.Fatalf("%+v", got)
		}
		if len(f.pairs) != 1 || f.pairs[0].PrevDeviceID != "alt-1" || f.pairs[0].PrevSecret != "altes" || f.pairs[0].Name != "Büro" {
			t.Fatalf("Kopplung: %+v", f.pairs)
		}
		if len(s) != 1 || s[0].secret != "neues-geheimnis" || len(f.logins) != 2 || f.logins[1] != "neues-geheimnis" {
			t.Fatalf("%+v %v", s, f.logins)
		}
	})

	t.Run("gesperrt ohne Verteilcode", func(t *testing.T) {
		f := &fakeConn{loginErrs: []error{errRevoked}}
		e := connectEnv{name: "PC1", secret: "altes", cfg: config{Server: "https://pdh.example", DeviceID: "alt-1"}}
		got, _, _ := run(e, f)
		if got.state != stateRevoked || len(f.pairs) != 0 {
			t.Fatalf("%+v %+v", got, f.pairs)
		}
	})

	t.Run("gesperrt, Richtlinie nennt anderen Server", func(t *testing.T) {
		f := &fakeConn{loginErrs: []error{errRevoked}}
		e := connectEnv{name: "PC1", secret: "altes", cfg: config{Server: "https://pdh.example", DeviceID: "alt-1"},
			pol: policy{Server: "https://anderer.example", Code: "NEU1"}}
		if got, _, _ := run(e, f); got.state != stateRevoked || len(f.pairs) != 0 {
			t.Fatalf("%+v %+v", got, f.pairs)
		}
	})

	t.Run("gesperrt, neue Kopplung scheitert", func(t *testing.T) {
		f := &fakeConn{loginErrs: []error{errRevoked}, pairErr: errCode}
		e := connectEnv{name: "PC1", secret: "altes", cfg: config{Server: "https://pdh.example", DeviceID: "alt-1"},
			pol: policy{Code: "NEU1"}}
		if got, s, _ := run(e, f); got.state != stateRevoked || len(s) != 0 {
			t.Fatalf("%+v %v", got, s)
		}
	})

	t.Run("Fehler beim Speichern: Sitzung läuft trotzdem", func(t *testing.T) {
		f := &fakeConn{}
		e := connectEnv{name: "PC1", pol: policy{Server: "https://pdh.example", Code: "ABCD"},
			save: func(config, string) error { return errors.New("voll") }}
		if got, _, _ := run(e, f); got.state != stateShow {
			t.Fatalf("%+v", got)
		}
	})

	t.Run("Geheimnis ohne Server", func(t *testing.T) {
		f := &fakeConn{}
		if got, _, dialed := run(connectEnv{name: "PC1", secret: "x"}, f); got.state != stateNotPaired || len(dialed) != 0 {
			t.Fatalf("%+v", got)
		}
	})

	t.Run("Anmeldefehler", func(t *testing.T) {
		for err, want := range map[error]screenState{errOffline: stateOffline, errOutside: stateOutside, errDisabled: stateDisabled, errMirror: stateOffline, errReply: stateOffline} {
			f := &fakeConn{loginErrs: []error{err}}
			e := connectEnv{name: "PC1", secret: "s", cfg: config{Server: "https://pdh.example", DeviceID: "d"}}
			if got, _, _ := run(e, f); got.state != want {
				t.Errorf("%v: %v, want %v", err, got.state, want)
			}
		}
	})
}

// Der Platzhalter für das Selbst-Update (Aufgabe 14) tut nichts.
func TestApplyStagedPlaceholder(t *testing.T) {
	if applied, err := applyStaged(t.TempDir() + "/x.scr"); applied || err != nil {
		t.Fatalf("%v %v", applied, err)
	}
}

func TestValidPass(t *testing.T) {
	long := strings.Repeat("a", 4096)
	for _, c := range []struct {
		pass string
		want bool
	}{
		{"probe.Ausweis-123", true}, {"aB9._~+/=-", true}, {long, true}, {long + "a", false},
		{"", false}, {"a b", false}, {"a;b", false}, {"a\r\nSet-Cookie: x", false}, {"ä", false}, {"a,b", false},
	} {
		if got := validPass(c.pass); got != c.want {
			t.Errorf("validPass(%.20q) = %v, will %v", c.pass, got, c.want)
		}
	}
}
