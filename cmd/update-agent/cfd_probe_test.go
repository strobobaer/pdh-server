package main

import (
	"bytes"
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCfdParseShow(t *testing.T) {
	s := cfdParseShow("LoadState=loaded\nActiveState=active\nUnitFileState=enabled\nMainPID=812\nNRestarts=2\n")
	if !s.Loaded || !s.Active || !s.Enabled || s.MainPID != 812 || s.NRestarts != 2 {
		t.Errorf("%+v", s)
	}
	if cfdParseShow("LoadState=not-found\nActiveState=inactive\nMainPID=0\n").Loaded {
		t.Error("nicht vorhandener Dienst gilt als geladen")
	}
	if !cfdParseShow("LoadState=loaded\nActiveState=activating\n").Activating {
		t.Error("activating")
	}
	if !cfdParseShow("LoadState=loaded\nActiveState=failed\n").Failed {
		t.Error("failed")
	}
	if !cfdParseTimer("LoadState=loaded\nActiveState=active\nUnitFileState=disabled\n") ||
		!cfdParseTimer("LoadState=loaded\nActiveState=inactive\nUnitFileState=enabled\n") ||
		cfdParseTimer("LoadState=not-found\nActiveState=inactive\nUnitFileState=\n") ||
		cfdParseTimer("LoadState=loaded\nActiveState=inactive\nUnitFileState=disabled\n") {
		t.Error("Timer")
	}
}

func TestCfdServiceStateCommands(t *testing.T) {
	f := newCfdFake()
	a := &updateAgent{cfdCmd: f.run}
	f.out["systemctl show -p LoadState -p ActiveState -p UnitFileState -p MainPID -p NRestarts cloudflared"] = "LoadState=loaded\nActiveState=active\nUnitFileState=enabled\nMainPID=5\nNRestarts=0\n"
	f.out["systemctl show -p LoadState -p ActiveState -p UnitFileState cloudflared-update.timer"] = "LoadState=loaded\nActiveState=active\nUnitFileState=enabled\n"
	s, err := a.cfdServiceState(t.Context())
	if err != nil || !s.Active || s.MainPID != 5 || !s.UpdateTimer {
		t.Errorf("%v %+v", err, s)
	}
	for _, c := range f.calls {
		if strings.Contains(c, "cat") || strings.Contains(c, "ExecStart") {
			t.Errorf("verbotener Aufruf %q", c)
		}
	}
	f.err["systemctl show -p LoadState -p ActiveState -p UnitFileState -p MainPID -p NRestarts cloudflared"] = errors.New("x")
	if _, err := a.cfdServiceState(t.Context()); err == nil {
		t.Error("Fehler durchreichen")
	}
}

func TestCfdParseProcNet(t *testing.T) {
	in := "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n" +
		"   0: 0100007F:4F11 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 5555 1 0 100 0 0 10 0\n" +
		"   1: 0100007F:4F12 0100007F:9999 01 00000000:00000000 00:00000000 00000000     0        0 6666 1 0 100 0 0 10 0\n"
	m := cfdParseProcNetTCP(strings.NewReader(in))
	if len(m) != 1 || m[5555] != 20241 {
		t.Errorf("%v", m)
	}
	got := cfdSocketInodes([]string{"socket:[5555]", "pipe:[1]", "/dev/null"})
	if len(got) != 1 || got[0] != 5555 {
		t.Errorf("%v", got)
	}
}

func TestCfdBuildInfo(t *testing.T) {
	m := "# HELP\nbuild_info{goversion=\"go1.24\",revision=\"abc\",type=\"\",version=\"2026.11.2\"} 1\n"
	if cfdParseBuildInfo(m) != "2026.11.2" {
		t.Error("laufende Version nicht gelesen")
	}
	if cfdParseBuildInfo("nichts\n") != "" {
		t.Error("ohne build_info")
	}
}

// cfdTunnelServer: ein „Tunnel“ mit /ready und /metrics.
func cfdTunnelServer(t *testing.T, status int, conns string, version string) (*httptest.Server, int) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ready":
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"status":"x","readyConnections":` + conns + `}`))
		case "/metrics":
			_, _ = w.Write([]byte("build_info{goversion=\"go1\",version=\"" + version + "\"} 1\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, srv.Listener.Addr().(*net.TCPAddr).Port
}

func cfdClosedPort(t *testing.T) int {
	t.Helper()
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	p := l.Addr().(*net.TCPAddr).Port
	l.Close()
	return p
}

func TestCfdProbeUsesPortOfService(t *testing.T) {
	_, p1 := cfdTunnelServer(t, 200, "1", "2026.10.0")
	_, p2 := cfdTunnelServer(t, 200, "4", "2026.11.2")
	a := &updateAgent{cfdPorts: []int{p1, p2}, cfdHost: "127.0.0.1", cfdPortsOf: func(pid int) ([]int, error) {
		if pid != 812 {
			t.Errorf("pid %d", pid)
		}
		return []int{p2}, nil
	}, cfdProcRoot: t.TempDir()}
	tn := a.cfdProbeTunnel(t.Context(), cfdService{Active: true, MainPID: 812})
	if !tn.Known || tn.Ambiguous || tn.Port != p2 || tn.Connections != 4 || !tn.Ready || tn.Running != "2026.11.2" {
		t.Errorf("%+v", tn)
	}
}

func TestCfdProbeAmbiguousPorts(t *testing.T) {
	_, p1 := cfdTunnelServer(t, 200, "1", "2026.10.0")
	_, p2 := cfdTunnelServer(t, 200, "4", "2026.11.2")
	a := &updateAgent{cfdPorts: []int{p1, p2}, cfdHost: "127.0.0.1", cfdPortsOf: func(int) ([]int, error) { return nil, errors.New("kein /proc") }, cfdProcRoot: t.TempDir()}
	if tn := a.cfdProbeTunnel(t.Context(), cfdService{Active: true, MainPID: 812}); !tn.Ambiguous || tn.Known {
		t.Errorf("zwei antworten: %+v", tn)
	}
	a.cfdPorts = []int{p1, cfdClosedPort(t)}
	if tn := a.cfdProbeTunnel(t.Context(), cfdService{Active: true, MainPID: 812}); tn.Ambiguous || !tn.Known || tn.Port != p1 {
		t.Errorf("einer antwortet: %+v", tn)
	}
}

func TestCfdProbeReadyStates(t *testing.T) {
	_, p503 := cfdTunnelServer(t, 503, "0", "2026.11.2")
	a := &updateAgent{cfdPorts: []int{p503}, cfdHost: "127.0.0.1", cfdPortsOf: func(int) ([]int, error) { return nil, errors.New("x") }, cfdProcRoot: t.TempDir()}
	if tn := a.cfdProbeTunnel(t.Context(), cfdService{Active: true}); !tn.Known || tn.Ready || tn.Connections != 0 {
		t.Errorf("503: %+v", tn)
	}
	a.cfdPorts = []int{cfdClosedPort(t), cfdClosedPort(t)}
	if tn := a.cfdProbeTunnel(t.Context(), cfdService{Active: true}); tn.Known || tn.Ambiguous {
		t.Errorf("keiner: %+v", tn)
	}
}

func TestCfdNoAutoupdateFromCmdline(t *testing.T) {
	root := t.TempDir()
	a := &updateAgent{cfdProcRoot: root}
	if err := os.MkdirAll(filepath.Join(root, "812"), 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(s string) {
		if err := os.WriteFile(filepath.Join(root, "812", "cmdline"), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var logs bytes.Buffer
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	write("/usr/bin/cloudflared\x00--no-autoupdate\x00tunnel\x00run\x00--token\x00" + cfdTestToken + "\x00")
	if known, set := a.cfdHasNoAutoupdate(812); !known || !set {
		t.Error("mit Argument")
	}
	write("/usr/bin/cloudflared\x00tunnel\x00run\x00--token\x00eyJabcdefghijklmnopqrstuvwxyz\x00--x=--no-autoupdate\x00")
	if known, set := a.cfdHasNoAutoupdate(812); !known || set {
		t.Error("ohne Argument (nur Teilstring im Wert zählt nicht)")
	}
	if known, _ := a.cfdHasNoAutoupdate(999); known {
		t.Error("Datei fehlt")
	}
	if strings.Contains(logs.String(), cfdTestToken) {
		t.Error("Token im Protokoll")
	}
}

// Ein eingeschleuster Token-Wert (in der Befehlszeile und im Dienstprotokoll) darf nirgends
// im Klartext auftauchen: weder im Protokoll des Agenten noch im geschwärzten Journal.
func TestCfdTokenNeverLeaks(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "812"), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := "/usr/bin/cloudflared\x00tunnel\x00run\x00--token\x00" + cfdTestToken + "\x00"
	if err := os.WriteFile(filepath.Join(root, "812", "cmdline"), []byte(cmd), 0o644); err != nil {
		t.Fatal(err)
	}
	f := newCfdFake()
	f.out["journalctl -u cloudflared -n 20 --no-pager -o cat"] = "start --token " + cfdTestToken + "\nSettings: map[token:" + cfdTestToken + "]\n"
	a := &updateAgent{cfdProcRoot: root, cfdCmd: f.run, cfdPorts: []int{cfdClosedPort(t)}, cfdHost: "127.0.0.1", cfdPortsOf: func(int) ([]int, error) { return nil, errors.New("x") }}
	var logs bytes.Buffer
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	a.cfdProbeTunnel(t.Context(), cfdService{Active: true, MainPID: 812})
	j := a.cfdJournalTail(t.Context(), 20)
	if strings.Contains(j, cfdTestToken) || strings.Contains(j, "eyJ") || !strings.Contains(j, "***") {
		t.Errorf("Journal nicht geschwärzt: %q", j)
	}
	if strings.Contains(logs.String(), cfdTestToken) {
		t.Error("Token im Protokoll")
	}
}

const cfdTestToken = "eyJhIjoiYWJjZGVmZ2hpamtsbW5vcHFyc3R1dnd4eXoiLCJ0IjoiMSJ9"

func TestCfdServiceBinary(t *testing.T) {
	a := &updateAgent{cfdUsrBin: "/usr/bin/cloudflared", cfdBinDir: "/usr/local/bin"}
	exe := "/usr/bin/cloudflared (deleted)"
	a.cfdExeOf = func(int) string { return exe }
	svc := cfdService{MainPID: 812}
	if known, ok := a.cfdServiceUsesKnownBinary(svc, cfdInstall{Art: cfdArtPackage}); !known || !ok {
		t.Error("Paket, gleicher Pfad (auch ersetzt)")
	}
	if p := a.cfdExePath(812); p != "/usr/bin/cloudflared" {
		t.Errorf("%q", p)
	}
	exe = "/opt/x/cloudflared"
	if known, ok := a.cfdServiceUsesKnownBinary(svc, cfdInstall{Art: cfdArtPackage}); known || !ok {
		t.Error("fremdes Programm")
	}
	exe = "/usr/local/bin/cloudflared"
	if known, ok := a.cfdServiceUsesKnownBinary(svc, cfdInstall{Art: cfdArtBinary}); !known || !ok {
		t.Error("Programm in /usr/local/bin")
	}
	exe = ""
	if _, ok := a.cfdServiceUsesKnownBinary(svc, cfdInstall{Art: cfdArtPackage}); ok {
		t.Error("unlesbar")
	}
}

func TestCfdCopyRunning(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "812"), 0o755); err != nil {
		t.Fatal(err)
	}
	content := []byte("X-Programm")
	if err := os.WriteFile(filepath.Join(root, "812", "exe"), content, 0o755); err != nil {
		t.Fatal(err)
	}
	f := newCfdFake()
	a := &updateAgent{cfdProcRoot: root, cfdCacheDir: filepath.Join(t.TempDir(), "c"), cfdCmd: f.run}
	p, _ := a.cfdCachePath("cloudflared-2026.11.2-amd64.notfall")
	f.out[p+" --version"] = cfdVer("2026.11.2")
	file, err := a.cfdCopyRunning(812, "2026.11.2", "amd64")
	if err != nil {
		t.Fatal(err)
	}
	if file.Path != p || file.Kind != "notfall" || !file.Emergency || file.SHA256 != cfdSHA(content) || !file.ok() {
		t.Errorf("%+v", file)
	}
	// falsche Version: Kopie wird verworfen
	f.out[p+" --version"] = cfdVer("2026.10.0")
	if _, err := a.cfdCopyRunning(812, "2026.11.2", "amd64"); err == nil {
		t.Error("falsche Version")
	}
	if _, err := os.Stat(p); err == nil {
		t.Error("Kopie muss weg")
	}
}

func TestCfdJournalTailRedacts(t *testing.T) {
	f := newCfdFake()
	a := &updateAgent{cfdCmd: f.run}
	f.out["journalctl -u cloudflared -n 20 --no-pager -o cat"] = strings.Repeat("zeile\n", 1000) + "token=geheim123\n"
	got := a.cfdJournalTail(context.Background(), 20)
	if len(got) > 2048 || strings.Contains(got, "geheim123") || !strings.Contains(got, "token=***") {
		t.Errorf("%d %q", len(got), got[len(got)-30:])
	}
}

func TestCfdPreState(t *testing.T) {
	ok := cfdTunnel{Known: true, Ready: true, Connections: 4, Port: 20241}
	const tail = " Trotzdem aktualisieren? Geprüft wird dann nur, ob der Dienst läuft."
	cases := []struct {
		label       string
		svc         cfdService
		tn          cfdTunnel
		running     bool
		only        bool
		conns       int
		askContains string
	}{
		{"aus", cfdService{}, cfdTunnel{}, false, false, -1, ""},
		{"gesund", cfdService{Active: true}, ok, true, false, 4, ""},
		{"keine Verbindung", cfdService{Active: true}, cfdTunnel{Known: true}, true, true, -1, "Der Tunnel hat jetzt keine Verbindung."},
		{"nicht lesbar", cfdService{Active: true}, cfdTunnel{}, true, true, -1, "Der Tunnel-Stand ist nicht lesbar."},
		{"nicht eindeutig", cfdService{Active: true}, cfdTunnel{Ambiguous: true}, true, true, -1, "nicht eindeutig (mehrere cloudflared auf diesem Server)."},
		{"startet gerade", cfdService{Activating: true}, cfdTunnel{}, true, true, -1, "startet gerade bzw. immer wieder neu."},
		{"startet immer wieder", cfdService{Active: true, NRestarts: 3}, cfdTunnel{Known: true}, true, true, -1, "startet gerade bzw. immer wieder neu."},
		{"Neustarts, aber gesund", cfdService{Active: true, NRestarts: 3}, ok, true, false, 4, ""},
		{"bereit ohne Verbindung", cfdService{Active: true}, cfdTunnel{Known: true, Ready: true}, true, true, -1, "keine Verbindung"},
	}
	for _, c := range cases {
		running, only, conns, ask := cfdPreState(c.svc, c.tn)
		if running != c.running || only != c.only || conns != c.conns || (c.askContains == "") != (ask == "") || !strings.Contains(ask, c.askContains) {
			t.Errorf("%s: %v %v %d %q", c.label, running, only, conns, ask)
		}
		if ask != "" && !strings.HasSuffix(ask, tail) {
			t.Errorf("%s: Schluss %q", c.label, ask)
		}
	}
}

func TestCfdServiceStateTimerQueryError(t *testing.T) {
	f := newCfdFake()
	a := &updateAgent{cfdCmd: f.run}
	f.out["systemctl show -p LoadState -p ActiveState -p UnitFileState -p MainPID -p NRestarts cloudflared"] = "LoadState=loaded\nActiveState=active\nMainPID=5\n"
	f.err["systemctl show -p LoadState -p ActiveState -p UnitFileState cloudflared-update.timer"] = errors.New("Zeitlimit")
	_, err := a.cfdServiceState(t.Context())
	if err == nil || !strings.Contains(err.Error(), "cloudflared-update.timer") {
		t.Errorf("Fehler der Timer-Abfrage muss durchgereicht werden: %v", err)
	}
}

func TestCfdQueryPortOnlyReadyStatuses(t *testing.T) {
	for _, st := range []int{404, 301, 500, 403} {
		_, p := cfdTunnelServer(t, st, "1", "2026.11.2")
		a := &updateAgent{cfdHost: "127.0.0.1"}
		if _, ok := a.cfdQueryPort(t.Context(), p); ok {
			t.Errorf("Status %d darf nicht als Tunnel gelten", st)
		}
	}
	for _, st := range []int{200, 503} {
		_, p := cfdTunnelServer(t, st, "1", "2026.11.2")
		a := &updateAgent{cfdHost: "127.0.0.1"}
		if _, ok := a.cfdQueryPort(t.Context(), p); !ok {
			t.Errorf("Status %d gilt als Tunnel", st)
		}
	}
}

func TestCfdNoAutoupdateTruncatedCmdlineUnknown(t *testing.T) {
	root := t.TempDir()
	a := &updateAgent{cfdProcRoot: root}
	if err := os.MkdirAll(filepath.Join(root, "812"), 0o755); err != nil {
		t.Fatal(err)
	}
	big := "/usr/bin/cloudflared\x00" + strings.Repeat("x", cfdCmdlineMax+10) + "\x00--no-autoupdate\x00"
	if err := os.WriteFile(filepath.Join(root, "812", "cmdline"), []byte(big), 0o644); err != nil {
		t.Fatal(err)
	}
	if known, set := a.cfdHasNoAutoupdate(812); known || set {
		t.Errorf("abgeschnittene Befehlszeile muss unlesbar sein: known=%v set=%v", known, set)
	}
}
