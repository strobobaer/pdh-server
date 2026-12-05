package web

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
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

func TestTerminalOnceKeyMultipart(t *testing.T) {
	good := strings.Repeat("cd34", 8)
	body := &bytes.Buffer{}
	mw := multipart.NewWriter(body)
	_ = mw.WriteField("once", good)
	_ = mw.WriteField("text", "x")
	_ = mw.Close()
	r := httptest.NewRequest(http.MethodPost, "/x", body)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	if got := terminalOnceKey(r); got != good {
		t.Fatalf("multipart: %q", got)
	}
	// nur in der Adresse: leer
	body2 := &bytes.Buffer{}
	mw2 := multipart.NewWriter(body2)
	_ = mw2.WriteField("text", "x")
	_ = mw2.Close()
	r2 := httptest.NewRequest(http.MethodPost, "/x?once="+good+"&_once="+good, body2)
	r2.Header.Set("Content-Type", mw2.FormDataContentType())
	if got := terminalOnceKey(r2); got != "" {
		t.Fatalf("Adresse: %q", got)
	}
}

// Zu großer Körper: 413 als JSON, do() läuft nicht.
func TestTerminalWizOnceTooBig(t *testing.T) {
	body := &bytes.Buffer{}
	mw := multipart.NewWriter(body)
	fw, _ := mw.CreateFormFile("files", "a.bin")
	_, _ = fw.Write(make([]byte, terminalFormMax+1024))
	_ = mw.WriteField("once", strings.Repeat("ab", 8))
	_ = mw.Close()
	r := httptest.NewRequest(http.MethodPost, "/terminal/assistent/stoerung", body)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	w := httptest.NewRecorder()
	ran := false
	(&Handler{}).terminalWizOnce(w, r, "u", "x", func() (int, terminalWizReply) { ran = true; return 200, terminalWizReply{OK: true} })
	if ran || w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("ran=%v code=%d body=%s", ran, w.Code, w.Body.String())
	}
	var rep terminalWizReply
	if err := json.Unmarshal(w.Body.Bytes(), &rep); err != nil || rep.OK || rep.Error == "" || rep.Step == "" {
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
