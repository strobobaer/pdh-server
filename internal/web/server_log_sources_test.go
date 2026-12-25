package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"pdh/pkg/logger"
)

func TestParseLogSources(t *testing.T) {
	for q, want := range map[string]string{
		"":                                       "pdh", // Voreinstellung: nur das PDH, nie die Datenbank
		"src=nginx&src=nextcloud":                "nginx,nextcloud",
		"src=pdh&src=shadow&src=nginx&src=nginx": "pdh,nginx",
		"src=unsinn":                             "pdh",
	} {
		v, _ := url.ParseQuery(q)
		if got := strings.Join(parseLogSources(v), ","); got != want {
			t.Errorf("%q: %q, erwartet %q", q, got, want)
		}
	}
}

func TestCollectLogsFromAgent(t *testing.T) {
	now := time.Now()
	var mu sync.Mutex
	var asked []url.Values
	agent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		asked = append(asked, r.URL.Query())
		mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer geheim" || r.URL.Path != "/v1/logs" {
			http.Error(w, "nein", http.StatusUnauthorized)
			return
		}
		at := func(d time.Duration) string { return now.Add(-d).Format(time.RFC3339Nano) }
		switch r.URL.Query().Get("source") {
		case "nginx":
			w.Write([]byte(`{"ok":true,"more":true,"entries":[{"t":"` + at(time.Minute) + `","level":"error","msg":"502 upstream"},{"t":"` + at(3*time.Minute) + `","level":"info","msg":"200 ok"}]}`))
		case "nextcloud":
			w.Write([]byte(`{"ok":true,"entries":[{"t":"` + at(2*time.Minute) + `","level":"warn","msg":"[core] langsam"}]}`))
		default:
			w.Write([]byte(`{"ok":false,"error":"keine Protokolldatei gefunden"}`))
		}
	}))
	defer agent.Close()
	h := &Handler{updateAgentURL: agent.URL, updateAgentToken: "geheim"}
	f := logger.Filter{From: now.Add(-time.Hour), Limit: 10, Text: ""}

	got, notes := h.collectLogs(context.Background(), []string{"nginx", "nextcloud", "valkey"}, f)
	var lines []string
	for _, e := range got {
		lines = append(lines, e.Component()+":"+e.Msg)
	}
	// zeitlich gemischt, neueste zuerst, jede Zeile nennt ihre Quelle
	if want := "nginx:502 upstream|Nextcloud:[core] langsam|nginx:200 ok"; strings.Join(lines, "|") != want {
		t.Errorf("Zeilen: %v", lines)
	}
	all := strings.Join(notes, " / ")
	if !strings.Contains(all, "Valkey: keine Protokolldatei gefunden") || !strings.Contains(all, "nginx: es gibt mehr") {
		t.Errorf("Hinweise: %q", all)
	}
	for _, q := range asked {
		if q.Get("from") == "" || q.Get("to") == "" || q.Get("limit") != "10" {
			t.Errorf("Abfrage: %v", q)
		}
		if q.Get("source") == "nextcloud" && q.Get("ncdir") != "/var/www/nextcloud" {
			t.Errorf("Nextcloud-Verzeichnis fehlt: %v", q)
		}
	}

	// Filter gelten auch für die neuen Quellen (Bereich); die Grenze gilt für die Mischung
	f.Component, f.Limit = "nginx", 1
	if got, _ := h.collectLogs(context.Background(), []string{"nginx", "nextcloud"}, f); len(got) != 1 || got[0].Msg != "502 upstream" {
		t.Errorf("Filter/Grenze: %+v", got)
	}
}

func TestCollectLogsWithoutAgent(t *testing.T) {
	h := &Handler{}
	got, notes := h.collectLogs(context.Background(), []string{"nginx"}, logger.Filter{Limit: 10})
	if len(got) != 0 || len(notes) != 1 || !strings.Contains(notes[0], "Update-Agent") {
		t.Errorf("%v %v", got, notes)
	}
	for _, s := range h.logSourceViews([]string{"pdh"}) {
		if (s.ID == "pdh") != (s.Reason == "") {
			t.Errorf("ohne Agent nur PDH wählbar: %+v", s)
		}
	}
}

func TestServerLogsPageShowsSources(t *testing.T) {
	d := ServerLogsData{Sources: []logSourceView{{ID: "pdh", Name: "PDH", Checked: true}, {ID: "nextcloud", Name: "Nextcloud", Reason: "Der Update-Agent ist nicht eingerichtet"}},
		Notes: []string{"nginx: keine Protokolldatei gefunden"}}
	out := renderPage(t, loadTestTemplates(t), "server_logs", d)
	for _, want := range []string{`name="src" value="pdh" checked`, `name="src" value="nextcloud" disabled`, "Nextcloud", "nginx: keine Protokolldatei gefunden"} {
		if !strings.Contains(out, want) {
			t.Errorf("Seite ohne %q", want)
		}
	}
}
