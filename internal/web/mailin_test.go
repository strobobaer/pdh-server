package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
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
		"Wörter zu lang":   {"fault_keywords": strings.Repeat("x", 41)},
		"Ticketwörter":     {"ticket_keywords": "w01,w02,w03,w04,w05,w06,w07,w08,w09,w10,w11,w12,w13,w14,w15,w16,w17,w18,w19,w20,w21"},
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

func TestMailinKeywordsAndReplyForm(t *testing.T) {
	m, err := parseMailinForm(mailinForm(map[string]string{"fault_keywords": " Störung ,Ausfall;störung", "ticket_keywords": "Anfrage\nWunsch",
		"reply_comment": "on", "fault_keyword": "on"}))
	if err != nil || m.FaultKeywords != "Störung, Ausfall" || m.TicketKeywords != "Anfrage, Wunsch" || !m.ReplyComment || m.ReplyClosed {
		t.Fatalf("Formular: %+v %v", m, err)
	}
	for subj, want := range map[string]string{"Störung an Presse": "fault", "Wunsch: Schrank": "ticket", "Hallo": "", "AUSFÄLLE": ""} {
		if got := m.kindByKeyword(subj); got != want {
			t.Errorf("%q: %q, erwartet %q", subj, got, want)
		}
	}
	m.FaultKeyword = false // Störungswörter abgeschaltet: nur noch Ticketwörter zählen
	if got := m.kindByKeyword("Störung an Presse"); got != "" {
		t.Errorf("abgeschaltet: %q", got)
	}
	if got := m.kindByKeyword("Wunsch"); got != "ticket" {
		t.Errorf("Ticketwort bei ausgeschalteten Störungswörtern: %q", got)
	}
}

func TestMailinCommentText(t *testing.T) {
	at := time.Date(2026, 12, 23, 10, 15, 0, 0, time.UTC)
	got := mailinCommentText("Ist erledigt.\n\nAm 23.12.2026 um 09:00 schrieb X <x@firma.de>:\n> Hallo", "Max", "max@firma.de", at, false)
	if !strings.HasPrefix(got, "Ist erledigt.") || strings.Contains(got, "Hallo") || !strings.Contains(got, "per E-Mail") {
		t.Fatalf("automatisch: %q", got)
	}
	got = mailinCommentText("Danke", "Max", "max@firma.de", at, true)
	if !strings.HasPrefix(got, "E-Mail von Max <max@firma.de>") || !strings.HasSuffix(got, "Danke") {
		t.Fatalf("von Hand: %q", got)
	}
	long := mailinCommentText(strings.Repeat("ä", 9000), "", "a@b.de", at, false)
	if n := len([]rune(long)); n > mailinCommentMax {
		t.Fatalf("zu lang: %d", n)
	}
	if got := mailinCommentText("", "", "a@b.de", at, false); !strings.Contains(got, "ohne Text") {
		t.Fatalf("leer: %q", got)
	}
}

func TestMailinKeepDefaults(t *testing.T) {
	if k := defaultMailinKeep(); k.ReviewDays != 30 || k.DiscardedDays != 30 || k.CreatedDays != 365 {
		t.Fatalf("Vorgaben: %+v", k)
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
