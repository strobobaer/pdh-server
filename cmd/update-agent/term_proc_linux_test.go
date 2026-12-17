//go:build linux

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// readUntil liest aus der Konsole, bis want erscheint.
func readUntil(t *testing.T, p *ptyProc, want string) string {
	t.Helper()
	var got bytes.Buffer
	buf := make([]byte, 4096)
	ch := make(chan struct{})
	go func() {
		defer close(ch)
		for !strings.Contains(got.String(), want) {
			n, err := p.Read(buf)
			got.Write(buf[:n])
			if err != nil {
				return
			}
		}
	}()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatalf("%q nicht gelesen, bisher %q", want, got.String())
	}
	if !strings.Contains(got.String(), want) {
		t.Fatalf("%q nicht gelesen, bisher %q", want, got.String())
	}
	return got.String()
}

func TestPtyProcEchoResizeStop(t *testing.T) {
	cmd := exec.Command("/bin/sh")
	cmd.Env = []string{"PATH=/usr/bin:/bin", "PS1=$ "}
	p, err := termStartCmd(cmd, 80, 24, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Write([]byte("echo pdh-$((40+2))\n")); err != nil {
		t.Fatal(err)
	}
	readUntil(t, p, "pdh-42")
	if err := p.Resize(132, 40); err != nil {
		t.Fatal(err)
	}
	_, _ = p.Write([]byte("stty size\n"))
	readUntil(t, p, "40 132")
	// Umgebung: nur was gesetzt wurde
	_, _ = p.Write([]byte("echo [${PDH_UPDATE_AGENT_TOKEN:-leer}]\n"))
	readUntil(t, p, "[leer]")
	p.Stop()
	select {
	case <-p.Done():
	case <-time.After(termKillGrace + 2*time.Second):
		t.Fatal("Shell läuft nach Stop weiter")
	}
	p.Stop() // mehrfach aufrufbar
}

func TestPtyProcExitEndsRead(t *testing.T) {
	cmd := exec.Command("/bin/sh", "-c", "echo fertig")
	p, err := termStartCmd(cmd, 80, 24, nil)
	if err != nil {
		t.Fatal(err)
	}
	readUntil(t, p, "fertig")
	select {
	case <-p.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("Ende nicht gemeldet")
	}
	p.Stop()
}

// TestTermEndToEndWithRealPty: Agent mit echter Pseudo-Konsole (sh statt systemd-run) über den WebSocket.
func TestTermEndToEndWithRealPty(t *testing.T) {
	a := &updateAgent{token: strings.Repeat("t", 32), mode: "systemd"}
	a.termUser = func(context.Context) (termAccount, error) {
		return termAccount{Name: "pdh", UID: "1000", GID: "1000", Home: "/tmp"}, nil
	}
	a.termStart = func(_ context.Context, s termSpec) (termProc, error) {
		cmd := exec.Command("/bin/sh")
		cmd.Env = []string{"PATH=/usr/bin:/bin", "PS1=$ "}
		return termStartCmd(cmd, s.Cols, s.Rows, nil)
	}
	mux := http.NewServeMux()
	a.termRoutes(mux)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	defer a.termStopAll("test")

	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/terminal/open", strings.NewReader(`{"person":"u-1","cols":100,"rows":30}`))
	req.Header.Set("Authorization", "Bearer "+a.token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]string
	_ = json.NewDecoder(res.Body).Decode(&out)
	res.Body.Close()
	ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/v1/terminal/stream?id="+out["id"],
		http.Header{"Authorization": {"Bearer " + a.token}})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	_ = ws.WriteMessage(websocket.BinaryMessage, []byte("stty size; exit\n"))
	var got strings.Builder
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		_ = ws.SetReadDeadline(deadline)
		_, data, err := ws.ReadMessage()
		if err != nil {
			break
		}
		got.Write(data)
	}
	if !strings.Contains(got.String(), "30 100") {
		t.Fatalf("Ausgabe: %q", got.String())
	}
	if a.termCount() != 0 {
		t.Fatal("Sitzung nach exit nicht entfernt")
	}
}
