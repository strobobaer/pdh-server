package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"pdh/pkg/logger"
)

func TestLogSourcesExtra(t *testing.T) {
	for id, name := range map[string]string{"grafana": "Grafana", "n8n": "n8n", "code-server": "code-server", "gitea": "Gitea"} {
		if logSourceName(id) != name {
			t.Errorf("Quelle %s fehlt", id)
		}
	}
}

// Nicht eingerichtete Dienste sind ein Hinweis, kein Fehler; ein alter Agent wird benannt.
func TestLogSourcesAbsentAndOldAgent(t *testing.T) {
	agent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("source") == "gitea" {
			w.Write([]byte(`{"ok":true,"absent":true,"entries":null}`))
			return
		}
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"ok":false,"error":"unbekannte Quelle oder kein Zeitraum"}`))
	}))
	defer agent.Close()
	h := &Handler{updateAgentURL: agent.URL, updateAgentToken: "x"}
	_, notes := h.collectLogs(context.Background(), []string{"gitea", "n8n"}, logger.Filter{From: time.Now().Add(-time.Hour), Limit: 10})
	if len(notes) != 2 || notes[0] != "Gitea"+logAbsentNote || !strings.Contains(notes[1], "zu alt") {
		t.Fatalf("%q", notes)
	}
	errs, hints := splitLogNotes(notes)
	if len(errs) != 1 || len(hints) != 1 || hints[0] != notes[0] {
		t.Errorf("Aufteilung: %q / %q", errs, hints)
	}
	out := renderPage(t, loadTestTemplates(t), "server_logs", ServerLogsData{Hints: hints})
	if !strings.Contains(out, `<div class="lg-meta">Gitea: auf diesem Server nicht eingerichtet</div>`) {
		t.Error("Hinweis fehlt oder sieht wie ein Fehler aus")
	}
}

// Das Widget meldet nicht eingerichtete Dienste nicht als „Nicht gelesen“.
func TestLogErrorsWidgetIgnoresAbsent(t *testing.T) {
	logErrTestStore(t)
	agent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`{"ok":true,"absent":true}`))
	}))
	defer agent.Close()
	h := &Handler{updateAgentURL: agent.URL, updateAgentToken: "x"}
	if d := h.logErrors(context.Background()); len(d.Missing) != 0 || d.More {
		t.Fatalf("%+v", d)
	}
}
