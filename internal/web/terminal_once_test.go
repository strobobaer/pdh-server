package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func onceReq(target string, form url.Values) *http.Request {
	r := httptest.NewRequest(http.MethodPost, target, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return r
}

func TestTerminalOnceKey(t *testing.T) {
	good := strings.Repeat("ab12", 8)
	cases := []struct {
		name, target string
		form         url.Values
		want         string
	}{
		{"gültig", "/x", url.Values{"once": {good}}, good},
		{"16 Zeichen", "/x", url.Values{"once": {strings.Repeat("a", 16)}}, strings.Repeat("a", 16)},
		{"64 Zeichen", "/x", url.Values{"once": {strings.Repeat("a", 64)}}, strings.Repeat("a", 64)},
		{"Großbuchstaben", "/x", url.Values{"once": {strings.ToUpper(good)}}, ""},
		{"15 Zeichen", "/x", url.Values{"once": {strings.Repeat("a", 15)}}, ""},
		{"65 Zeichen", "/x", url.Values{"once": {strings.Repeat("a", 65)}}, ""},
		{"Pfadangabe", "/x", url.Values{"once": {"../x"}}, ""},
		{"leer", "/x", url.Values{"once": {""}}, ""},
		{"fehlt", "/x", url.Values{}, ""},
		{"nur Adresse", "/x?_once=" + good + "&once=" + good, url.Values{}, ""},
	}
	for _, c := range cases {
		if got := terminalOnceKey(onceReq(c.target, c.form)); got != c.want {
			t.Errorf("%s: %q, erwartet %q", c.name, got, c.want)
		}
	}
}

func TestTerminalWizOnceWithoutKey(t *testing.T) {
	h := &Handler{}
	calls := 0
	w := httptest.NewRecorder()
	h.terminalWizOnce(w, onceReq("/terminal/assistent/stoerung", url.Values{}), "u", "fertig", func() (int, terminalWizReply) {
		calls++
		return http.StatusCreated, terminalWizReply{OK: true, Message: "ja"}
	})
	if calls != 1 {
		t.Fatalf("do lief %d-mal", calls)
	}
	if w.Code != http.StatusCreated {
		t.Fatalf("Status %d", w.Code)
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("Cache-Control %q", w.Header().Get("Cache-Control"))
	}
	var rep terminalWizReply
	if err := json.Unmarshal(w.Body.Bytes(), &rep); err != nil || !rep.OK || rep.Message != "ja" {
		t.Fatalf("Antwort %s (%v)", w.Body.String(), err)
	}
}

func TestTerminalWantsJSON(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/x", nil)
	if terminalWantsJSON(r) {
		t.Fatal("ohne Accept")
	}
	r.Header.Set("Accept", "text/html, application/json;q=0.9")
	if !terminalWantsJSON(r) {
		t.Fatal("mit Accept")
	}
}
