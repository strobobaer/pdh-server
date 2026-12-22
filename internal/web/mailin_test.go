package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func mailinForm(over map[string]string) *http.Request {
	v := url.Values{"name": {"Betrieb"}, "address": {"eingang@firma.de"}, "poll_minutes": {"2"}, "default_kind": {"ticket"},
		"max_attachment_mb": {"10"}, "max_mail_mb": {"25"}, "per_sender_hour": {"20"}, "processed_folder": {"PDH verarbeitet"},
		"trusted_authserv": {"protection.outlook.com"}}
	for k, s := range over {
		v.Set(k, s)
	}
	r := httptest.NewRequest("POST", "/mailin/settings", strings.NewReader(v.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	_ = r.ParseForm()
	return r
}

func TestParseMailinForm(t *testing.T) {
	m, err := parseMailinForm(mailinForm(nil))
	if err != nil || m.Address != "eingang@firma.de" || m.PollMinutes != 2 {
		t.Fatalf("gültig: %+v %v", m, err)
	}
	bad := map[string]map[string]string{
		"Name leer":        {"name": " "},
		"Adresse":          {"address": "kein-mail"},
		"Adresse mit Name": {"address": "Max <max@firma.de>"},
		"Takt 0":           {"poll_minutes": "0"},
		"Takt 31":          {"poll_minutes": "31"},
		"Art":              {"default_kind": "task"},
		"Anhang 0":         {"max_attachment_mb": "0"},
		"Mail 101":         {"max_mail_mb": "101"},
		"Limit 0":          {"per_sender_hour": "0"},
		"Ordner":           {"processed_folder": "a/b"},
		"Prüfserver":       {"trusted_authserv": "a b"},
		"Scanner":          {"clamd_addr": "ohne-port"},
		"Anlage":           {"default_infrastructure_id": "x"},
	}
	for name, over := range bad {
		if _, err := parseMailinForm(mailinForm(over)); err == nil {
			t.Errorf("%s: erwartet Fehler", name)
		}
	}
	for _, ok := range []string{"127.0.0.1:3310", "unix:/run/clamav/clamd.ctl", ""} {
		if _, err := parseMailinForm(mailinForm(map[string]string{"clamd_addr": ok})); err != nil {
			t.Errorf("Scanner %q: %v", ok, err)
		}
	}
}

func TestMailinAckBody(t *testing.T) {
	got := mailinAckBody("", "Tür klemmt", "fault", "[PDH-S-ABCD2345]")
	if !strings.Contains(got, "Tür klemmt") || !strings.Contains(got, "Störung") || !strings.Contains(got, "[PDH-S-ABCD2345]") {
		t.Fatalf("Standardtext: %q", got)
	}
	if got := mailinAckBody("{art} {code}", "x", "ticket", "C"); got != "Ticket C" {
		t.Fatalf("eigener Text: %q", got)
	}
}

func TestMailinOriginAndUploadsBlocked(t *testing.T) {
	if !uploadsIn(uploadsFirst("mailin/abc/1-x.pdf"), uploadsBlockedDirs) {
		t.Fatal("/uploads muss den Ordner der Mail-Anhänge sperren")
	}
}
