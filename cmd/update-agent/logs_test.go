package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func logTestAgent(t *testing.T, outputs map[string]string) (*updateAgent, *[]string) {
	t.Helper()
	var calls []string
	a := &updateAgent{token: "t", mode: "native", logDir: t.TempDir()}
	a.logRun = func(_ context.Context, name string, args ...string) (io.ReadCloser, func() error, error) {
		line := name + " " + strings.Join(args, " ")
		calls = append(calls, line)
		for key, out := range outputs {
			if strings.Contains(line, key) {
				return io.NopCloser(strings.NewReader(out)), func() error { return nil }, nil
			}
		}
		return io.NopCloser(strings.NewReader("")), func() error { return nil }, nil
	}
	return a, &calls
}

func logGet(t *testing.T, a *updateAgent, query string) (int, logReply) {
	t.Helper()
	w := httptest.NewRecorder()
	a.logsHandler(w, httptest.NewRequest(http.MethodGet, "/v1/logs?"+query, nil))
	var r logReply
	_ = json.Unmarshal(w.Body.Bytes(), &r)
	return w.Code, r
}

func writeLog(t *testing.T, a *updateAgent, rel, text string) {
	t.Helper()
	p := filepath.Join(a.logDir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

var (
	logFrom = time.Date(2026, 12, 25, 0, 0, 0, 0, time.Local)
	logTo   = time.Date(2026, 12, 25, 23, 0, 0, 0, time.Local)
)

func logRange() string {
	return "from=" + logUnix(logFrom) + "&to=" + logUnix(logTo)
}

func journalLine(t time.Time, prio, msg string) string {
	b, _ := json.Marshal(map[string]string{"__REALTIME_TIMESTAMP": logUnix(t) + "000000", "PRIORITY": prio, "MESSAGE": msg})
	return string(b) + "\n"
}

func TestLogsJournalSource(t *testing.T) {
	at := logFrom.Add(time.Hour)
	a, calls := logTestAgent(t, map[string]string{"journalctl": journalLine(at, "6", "INF Verbindung steht") +
		journalLine(at.Add(time.Minute), "6", "ERR Verbindung verloren token=abc123") +
		journalLine(at.Add(2*time.Minute), "4", "langsam")})
	code, r := logGet(t, a, "source=cloudflared&"+logRange())
	if code != 200 || !r.OK || len(r.Entries) != 3 {
		t.Fatalf("%d %+v", code, r)
	}
	// neueste zuerst, Stufe aus Priorität bzw. Text, Geheimnis unkenntlich
	if r.Entries[0].Level != "warn" || r.Entries[1].Level != "error" || r.Entries[2].Level != "info" {
		t.Errorf("Stufen: %+v", r.Entries)
	}
	if strings.Contains(r.Entries[1].Msg, "abc123") {
		t.Errorf("Token sichtbar: %q", r.Entries[1].Msg)
	}
	if c := (*calls)[0]; !strings.Contains(c, "-u cloudflared") || !strings.Contains(c, "--since @"+logUnix(logFrom)) {
		t.Errorf("Aufruf: %q", c)
	}
}

func TestLogsFilterBeforeLimit(t *testing.T) {
	out := journalLine(logFrom.Add(time.Minute), "3", "Fehler alt")
	for i := 0; i < 20; i++ {
		out += journalLine(logFrom.Add(time.Duration(i+2)*time.Minute), "6", "normal")
	}
	a, _ := logTestAgent(t, map[string]string{"journalctl": out})
	_, r := logGet(t, a, "source=tailscale&limit=5&level=error&"+logRange())
	if len(r.Entries) != 1 || r.More {
		t.Fatalf("der alte Fehler muss trotz Grenze gefunden werden: %+v", r)
	}
	_, r = logGet(t, a, "source=tailscale&limit=5&"+logRange())
	if len(r.Entries) != 5 || !r.More {
		t.Errorf("Grenze und Hinweis: %d %v", len(r.Entries), r.More)
	}
	_, r = logGet(t, a, "source=tailscale&q=ALT&"+logRange())
	if len(r.Entries) != 1 {
		t.Errorf("Suchwort: %+v", r.Entries)
	}
}

func TestLogsFileSources(t *testing.T) {
	a, _ := logTestAgent(t, nil)
	writeLog(t, a, "nginx/error.log", "2026/12/25 10:00:00 [error] 1#1: upstream weg\n")
	writeLog(t, a, "nginx/access.log", `10.0.0.1 - - [25/Dec/2026:11:00:00 `+logFrom.Format("-0700")+`] "GET /x?token=geheim HTTP/1.1" 502 10 "-" "curl"`+"\n"+
		`10.0.0.1 - - [24/Dec/2026:11:00:00 `+logFrom.Format("-0700")+`] "GET /alt HTTP/1.1" 200 10 "-" "curl"`+"\n")
	writeLog(t, a, "postgresql/postgresql-18-main.log", "2026-12-25 09:00:00.100 CET [1] pdh@pdh ERROR:  kaputt\n\tSTATEMENT: ALTER USER x PASSWORD 'geheim'\n")
	_, r := logGet(t, a, "source=nginx&"+logRange())
	if len(r.Entries) != 2 || r.Entries[0].Level != "error" || !strings.Contains(r.Entries[1].Msg, "upstream weg") {
		t.Fatalf("nginx (Zeitraum, neueste zuerst): %+v", r.Entries)
	}
	if strings.Contains(r.Entries[0].Msg, "geheim") {
		t.Errorf("Token sichtbar: %q", r.Entries[0].Msg)
	}
	_, r = logGet(t, a, "source=postgresql&"+logRange())
	if len(r.Entries) != 1 || r.Entries[0].Level != "error" || !strings.Contains(r.Entries[0].Msg, "STATEMENT") {
		t.Fatalf("PostgreSQL mit Folgezeile: %+v", r.Entries)
	}
	if strings.Contains(r.Entries[0].Msg, "geheim") {
		t.Errorf("Kennwort sichtbar: %q", r.Entries[0].Msg)
	}
}

func TestLogsNextcloud(t *testing.T) {
	a, calls := logTestAgent(t, map[string]string{"nextcloud.log": `{"level":3,"time":"` + logFrom.Add(time.Hour).Format(time.RFC3339) + `","app":"user_oidc","message":"Anmeldung fehlgeschlagen","user":"anna"}` + "\n"})
	_, r := logGet(t, a, "source=nextcloud&ncdir=/var/www/nextcloud&"+logRange())
	if len(r.Entries) != 1 || r.Entries[0].Level != "error" || !strings.Contains(r.Entries[0].Msg, "user_oidc") || !strings.Contains(r.Entries[0].Msg, "Anmeldung fehlgeschlagen") {
		t.Fatalf("Nextcloud: %+v", r)
	}
	// gelesen als Eigentümer von occ, nie als root (der Pfad stammt aus der Nextcloud-Einstellung)
	if c := (*calls)[0]; !strings.Contains(c, `runuser -u "$U" -- tail`) {
		t.Errorf("Aufruf: %q", c)
	}
	if code, r := logGet(t, a, "source=nextcloud&ncdir=/tmp/a';rm&"+logRange()); code != 400 || r.OK {
		t.Errorf("ungültiges Verzeichnis: %d %+v", code, r)
	}
}

func TestLogsRefusals(t *testing.T) {
	a, calls := logTestAgent(t, nil)
	for _, q := range []string{"source=shadow&" + logRange(), "source=../x&" + logRange()} {
		if code, r := logGet(t, a, q); code != 400 || r.OK {
			t.Errorf("%s: %d %+v", q, code, r)
		}
	}
	a.mode = "docker"
	if _, r := logGet(t, a, "source=nginx&"+logRange()); r.OK || r.Error == "" {
		t.Errorf("Docker: %+v", r)
	}
	if len(*calls) != 0 {
		t.Errorf("es wurde etwas ausgeführt: %v", *calls)
	}
}
