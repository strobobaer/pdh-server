package web

import (
	"bytes"
	"context"
	"net/url"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

// C3: Die Karte zeigt nie ein Token, auch nicht in Prüffehler und Schritttext (erfundene Beispielwerte).
func TestCloudflaredCardRedactsCheckErrAndStep(t *testing.T) {
	status := cfdStatus(map[string]any{
		"check_err": "GitHub: Fehler --token geheim123 und TUNNEL_TOKEN=geheim456",
		"job": map[string]any{"id": "j", "kind": "aktualisieren", "step": "pruefen", "from": "2026.11.2", "to": "2026.12.0",
			"step_text": "Prüfe cloudflared --token \"geheim 789\" run", "abortable": true, "started_at": cfdTestAt},
	})
	h, _ := cfdTestHandler(t, status)
	out := cfdRender(t, h)
	cfdHasNot(t, "Karte", out, "geheim123", "geheim456", "geheim 789", "789")
}

// C3: Fehlertext und Hinweis des Agenten laufen geschwärzt durch die Antwort.
func TestCloudflaredAgentErrorRedacted(t *testing.T) {
	h, a := cfdTestHandler(t, cfdStatus(nil))
	a.replies["POST /v1/cloudflared/check"] = fakeReply{200, `{"ok":true,"hint":"Hinweis --token geheim123 Ende"}`}
	_, out := cfdPost(h.CloudflaredCheckWeb, "/admin/server-config/cloudflared/check", url.Values{})
	cfdHasNot(t, "Hinweis", out, "geheim123")
	a.replies["POST /v1/cloudflared/check"] = fakeReply{502, `{"ok":false,"error":"GitHub nicht erreichbar --token geheim123"}`}
	_, out = cfdPost(h.CloudflaredCheckWeb, "/admin/server-config/cloudflared/check", url.Values{})
	cfdHasNot(t, "Fehler Prüfen", out, "geheim123")
	a.replies["POST /v1/cloudflared/job/start"] = fakeReply{400, `{"ok":false,"error":"Fehler token=geheim123"}`}
	_, out = cfdPost(h.CloudflaredInstallWeb, "/admin/server-config/cloudflared/install", url.Values{"version": {"2026.12.0"}})
	cfdHasNot(t, "Fehler Start", out, "geheim123")
}

// C3: Das Protokollfeld „meldung“ trägt kein Token.
func TestCloudflaredWatchLogRedacted(t *testing.T) {
	var buf bytes.Buffer
	old := log.Logger
	log.Logger = zerolog.New(&buf)
	defer func() { log.Logger = old }()
	h, _, _ := cfdWatchHandler(t, nil)
	h.cfdLogRun(context.Background(), &cfdAgentLastRun{ID: "r-tok", From: "a", To: "b"}, nil) // erster Stand: übernommen
	lr := &cfdAgentLastRun{ID: "r-tok", From: "a", To: "b", Outcome: "gestoert", Message: "Absturz --token geheim123", ConsoleCmd: "c"}
	if !h.cfdLogRun(context.Background(), lr, nil) {
		t.Fatal("nicht gemeldet")
	}
	if strings.Contains(buf.String(), "geheim123") {
		t.Errorf("Token im Protokoll: %s", buf.String())
	}
}

// C3: Das Muster schwärzt Werte in Anführungszeichen samt maskierter Anführungszeichen.
func TestCfdWebRedactEscapedQuotes(t *testing.T) {
	for _, in := range []string{
		`run --token "ab\"cd geheim123" --no-autoupdate`,
		`run --token 'ab\'cd geheim123' x`,
		`run --token=ab\"cd-geheim123`,
	} {
		if out := cfdWebRedact(in); strings.Contains(out, "geheim123") || strings.Contains(out, "cd") {
			t.Errorf("%q -> %q", in, out)
		}
	}
}

// D4: Gibt es für „Tunnel gestört“ keinen Empfänger, steht eine Warnung im Server-Protokoll.
func TestCloudflaredWatchNoRecipientsWarns(t *testing.T) {
	var buf bytes.Buffer
	old := log.Logger
	log.Logger = zerolog.New(&buf)
	defer func() { log.Logger = old }()
	h, _, n := cfdWatchHandler(t, nil)
	h.cfdAdminIDs = func(context.Context) []string { return nil }
	h.cfdScopeAll = func(context.Context, string) bool { return false }
	h.cfdLogRun(context.Background(), &cfdAgentLastRun{ID: "r-norec", From: "a", To: "b"}, nil)
	lr := &cfdAgentLastRun{ID: "r-norec", From: "a", To: "b", Outcome: "gestoert", ConsoleCmd: "c"}
	if !h.cfdLogRun(context.Background(), lr, nil) {
		t.Fatal("nicht gemeldet")
	}
	if n.count() != 1 {
		t.Errorf("Meldungen: %d", n.count())
	}
	out := buf.String()
	if !strings.Contains(out, "keine Empfänger mit Zugang zur Karte") || !strings.Contains(out, `"level":"warn"`) {
		t.Errorf("keine Warnung im Protokoll: %s", out)
	}
	// mit Empfänger: keine Warnung
	buf.Reset()
	h2, _, _ := cfdWatchHandler(t, nil)
	h2.cfdLogRun(context.Background(), &cfdAgentLastRun{ID: "r-rec", From: "a", To: "b"}, nil)
	h2.cfdLogRun(context.Background(), &cfdAgentLastRun{ID: "r-rec", From: "a", To: "b", Outcome: "gestoert", ConsoleCmd: "c"}, nil)
	if strings.Contains(buf.String(), "keine Empfänger") {
		t.Errorf("Warnung trotz Empfänger: %s", buf.String())
	}
}
