package main

import (
	"context"
	"errors"
	"io"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func dockerLine(t time.Time, msg string) string {
	return t.UTC().Format(time.RFC3339Nano) + " " + msg + "\n"
}

func TestLogsContainerSource(t *testing.T) {
	at := logFrom.Add(time.Hour)
	a, calls := logTestAgent(t, map[string]string{
		"docker ps": "pdh-grafana\tgrafana/grafana-oss:12.1.0\nfremd\tnginx:1\n",
		"exec docker logs": dockerLine(at, `logger=x level=info msg="Request" error=""`) +
			dockerLine(at.Add(time.Minute), `logger=x level=eror msg="kaputt" password=geheim`) +
			dockerLine(at.Add(2*time.Minute), "\x1b[33mlevel=warn\x1b[0m msg=langsam") +
			"ohne Zeitstempel\n",
	})
	_, r := logGet(t, a, "source=grafana&"+logRange())
	if !r.OK || r.Absent || len(r.Entries) != 3 {
		t.Fatalf("%+v", r)
	}
	if r.Entries[0].Level != "warn" || r.Entries[1].Level != "error" || r.Entries[2].Level != "info" {
		t.Errorf("Stufen: %+v", r.Entries)
	}
	if strings.Contains(r.Entries[1].Msg, "geheim") || strings.Contains(r.Entries[0].Msg, "\x1b") {
		t.Errorf("Kennwort oder Farbcode sichtbar: %+v", r.Entries)
	}
	all := strings.Join(*calls, "\n")
	if !strings.Contains(all, "sh "+logUnix(logFrom)+" ") || !strings.Contains(all, " pdh-grafana") || strings.Contains(all, "fremd") {
		t.Errorf("Aufrufe: %q", all)
	}
}

// Ein Container mit anderem Namen wird am Image erkannt.
func TestLogsContainerByImage(t *testing.T) {
	a, calls := logTestAgent(t, map[string]string{"docker ps": "mein-n8n\tdocker.n8n.io/n8nio/n8n:2.0\n",
		"exec docker logs": dockerLine(logFrom.Add(time.Hour), "Error: Workflow N8N_ENCRYPTION_KEY=abc123")})
	_, r := logGet(t, a, "source=n8n&"+logRange())
	if len(r.Entries) != 1 || r.Entries[0].Level != "error" || strings.Contains(r.Entries[0].Msg, "abc123") {
		t.Fatalf("%+v", r)
	}
	if !strings.Contains(strings.Join(*calls, "\n"), "mein-n8n") {
		t.Errorf("Aufrufe: %v", *calls)
	}
}

func TestLogsUnitSource(t *testing.T) {
	at := logFrom.Add(time.Hour)
	a, calls := logTestAgent(t, map[string]string{"list-unit-files": "gitea.service enabled enabled\n",
		"journalctl": journalLine(at, "6", "2026/12/25 01:00:00 x.go:1:f() [E] Datenbank weg") +
			journalLine(at.Add(time.Minute), "6", "2026/12/25 01:01:00 x.go:1:f() [I] GET /error 200")})
	_, r := logGet(t, a, "source=gitea&"+logRange())
	if !r.OK || len(r.Entries) != 2 || r.Entries[0].Level != "info" || r.Entries[1].Level != "error" {
		t.Fatalf("%+v", r)
	}
	if !strings.Contains(strings.Join(*calls, "\n"), "-u gitea") {
		t.Errorf("Aufrufe: %v", *calls)
	}
}

// Nicht eingerichtet ist kein Fehler.
func TestLogsAbsent(t *testing.T) {
	a, calls := logTestAgent(t, map[string]string{"nextcloud.log": "PDH-ABSENT\n"})
	for _, src := range []string{"grafana", "n8n", "code-server", "gitea", "nginx", "postgresql", "nextcloud&ncdir=/var/www/nextcloud"} {
		_, r := logGet(t, a, "source="+src+"&"+logRange())
		if !r.OK || !r.Absent || r.Error != "" {
			t.Errorf("%s: %+v", src, r)
		}
	}
	if strings.Contains(strings.Join(*calls, "\n"), "journalctl") {
		t.Errorf("Journal gelesen: %v", *calls)
	}
	// Verzeichnis da, aber keine Datei: das bleibt ein Fehler
	writeLog(t, a, "nginx/anderes.txt", "x")
	if _, r := logGet(t, a, "source=nginx&"+logRange()); r.OK || r.Absent {
		t.Errorf("nginx ohne Protokolldatei: %+v", r)
	}
}

func TestLogsDockerUnavailable(t *testing.T) {
	for name, tc := range map[string]struct {
		err    error
		absent bool
	}{"ohne Docker": {&exec.Error{Name: "docker", Err: exec.ErrNotFound}, true}, "Docker gestört": {errors.New("exit status 1"), false}} {
		a, _ := logTestAgent(t, nil)
		a.logRun = func(_ context.Context, cmd string, _ ...string) (io.ReadCloser, func() error, error) {
			if cmd == "docker" {
				return nil, nil, tc.err
			}
			return io.NopCloser(strings.NewReader("")), func() error { return nil }, nil
		}
		_, r := logGet(t, a, "source=grafana&"+logRange())
		if r.Absent != tc.absent || r.OK != tc.absent {
			t.Errorf("%s: %+v", name, r)
		}
	}
}
