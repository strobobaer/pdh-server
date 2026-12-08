package main

// cloudflared-Update: Dienst, Programm des Dienstes, Tunnel-Stand und Vorzustand (nur lesend).
// Tunnel-Token und Dienstdatei werden nie gelesen: kein „systemctl cat“, kein ExecStart.
// /proc/<pid>/cmdline wird nur in einen lokalen Puffer gelesen und nur auf ein Argument
// „--no-autoupdate“ verglichen.

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	cfdProcRootDefault = "/proc"
	cfdProbeTimeout    = 800 * time.Millisecond
	cfdCmdlineMax      = 64 << 10
	cfdJournalMax      = 2048
)

var cfdPortsDefault = []int{20241, 20242, 20243, 20244, 20245}

// ── Dienst ────────────────────────────────────────────────────────────────

type cfdService struct {
	Loaded      bool `json:"loaded"`
	Active      bool `json:"active"`
	Activating  bool `json:"activating"`
	Failed      bool `json:"failed"`
	Enabled     bool `json:"enabled"`
	MainPID     int  `json:"main_pid"`
	NRestarts   int  `json:"n_restarts"`
	UpdateTimer bool `json:"update_timer"` // cloudflared-update.timer geladen und aktiv oder aktiviert
}

func cfdShowMap(out string) map[string]string {
	m := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		if k, v, ok := strings.Cut(strings.TrimRight(line, "\r"), "="); ok {
			m[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return m
}

func cfdParseShow(out string) cfdService {
	m := cfdShowMap(out)
	var s cfdService
	s.Loaded = m["LoadState"] == "loaded"
	s.Active = m["ActiveState"] == "active"
	s.Activating = m["ActiveState"] == "activating"
	s.Failed = m["ActiveState"] == "failed"
	s.Enabled = m["UnitFileState"] == "enabled" || m["UnitFileState"] == "enabled-runtime"
	s.MainPID, _ = strconv.Atoi(m["MainPID"])
	s.NRestarts, _ = strconv.Atoi(m["NRestarts"])
	return s
}

func cfdParseTimer(out string) bool {
	s := cfdParseShow(out)
	return s.Loaded && (s.Active || s.Enabled)
}

// cfdServiceState liest nur die genannten Felder des Dienstes und des Update-Zeitgebers.
func (a *updateAgent) cfdServiceState(ctx context.Context) (cfdService, error) {
	out, err := a.cfdExec(ctx, "systemctl", "show", "-p", "LoadState", "-p", "ActiveState", "-p", "UnitFileState", "-p", "MainPID", "-p", "NRestarts", "cloudflared")
	if err != nil {
		return cfdService{}, fmt.Errorf("systemctl show cloudflared: %w", err)
	}
	s := cfdParseShow(string(out))
	tout, terr := a.cfdExec(ctx, "systemctl", "show", "-p", "LoadState", "-p", "ActiveState", "-p", "UnitFileState", "cloudflared-update.timer")
	if terr != nil {
		return cfdService{}, fmt.Errorf("systemctl show cloudflared-update.timer: %w", terr)
	}
	s.UpdateTimer = cfdParseTimer(string(tout))
	return s, nil
}

// ── Tunnel ────────────────────────────────────────────────────────────────

type cfdTunnel struct {
	Known        bool   `json:"known"`
	Ambiguous    bool   `json:"ambiguous"`
	Ready        bool   `json:"ready"`
	Port         int    `json:"port"`
	Connections  int    `json:"connections"`
	Running      string `json:"running"`
	NoAutoupdate *bool  `json:"no_autoupdate"`
}

func (a *updateAgent) cfdProcRootPath() string {
	if a.cfdProcRoot != "" {
		return a.cfdProcRoot
	}
	return cfdProcRootDefault
}

// cfdParseProcNetTCP: Inode → Port aller lauschenden Sockets aus /proc/net/tcp bzw. tcp6.
func cfdParseProcNetTCP(r io.Reader) map[uint64]int {
	m := map[uint64]int{}
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 10 || f[3] != "0A" {
			continue
		}
		_, ph, ok := strings.Cut(f[1], ":")
		if !ok {
			continue
		}
		port, err := strconv.ParseUint(ph, 16, 32)
		inode, err2 := strconv.ParseUint(f[9], 10, 64)
		if err != nil || err2 != nil {
			continue
		}
		m[inode] = int(port)
	}
	return m
}

var cfdSocketRe = regexp.MustCompile(`^socket:\[([0-9]+)\]$`)

// cfdSocketInodes: Inodes aus den Verweisen unter /proc/<pid>/fd.
func cfdSocketInodes(links []string) []uint64 {
	var out []uint64
	for _, l := range links {
		if g := cfdSocketRe.FindStringSubmatch(l); g != nil {
			if n, err := strconv.ParseUint(g[1], 10, 64); err == nil {
				out = append(out, n)
			}
		}
	}
	return out
}

var cfdBuildInfoRe = regexp.MustCompile(`(?m)^build_info\{[^}]*[{,]version="([^"]*)"`)

// cfdParseBuildInfo: laufende Version aus der Zeile build_info der Kennzahlen, "" = nicht lesbar.
func cfdParseBuildInfo(metrics string) string {
	if g := cfdBuildInfoRe.FindStringSubmatch(metrics); g != nil {
		return cfdVersionIn(g[1])
	}
	return ""
}

// cfdPortsOfPID: lauschende Ports des Prozesses (Verweise unter fd, net/tcp, tcp6).
func (a *updateAgent) cfdPortsOfPID(pid int) ([]int, error) {
	if a.cfdPortsOf != nil {
		return a.cfdPortsOf(pid)
	}
	root := a.cfdProcRootPath()
	ents, err := os.ReadDir(filepath.Join(root, strconv.Itoa(pid), "fd"))
	if err != nil {
		return nil, err
	}
	var links []string
	for _, e := range ents {
		if l, err := os.Readlink(filepath.Join(root, strconv.Itoa(pid), "fd", e.Name())); err == nil {
			links = append(links, l)
		}
	}
	inodes := map[uint64]bool{}
	for _, n := range cfdSocketInodes(links) {
		inodes[n] = true
	}
	var ports []int
	read := false
	for _, name := range []string{"tcp", "tcp6"} {
		f, err := os.Open(filepath.Join(root, "net", name))
		if err != nil {
			continue
		}
		read = true
		for inode, port := range cfdParseProcNetTCP(f) {
			if inodes[inode] {
				ports = append(ports, port)
			}
		}
		f.Close()
	}
	if !read {
		return nil, errors.New("net/tcp nicht lesbar")
	}
	return ports, nil
}

type cfdAnswer struct {
	Port, Connections int
	Ready             bool
	Running           string
}

func (a *updateAgent) cfdQueryPort(ctx context.Context, port int) (cfdAnswer, bool) {
	host := a.cfdHost
	if host == "" {
		host = "127.0.0.1"
	}
	cl := &http.Client{Timeout: cfdProbeTimeout, Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }} // keine Weiterleitungen
	get := func(path string) (*http.Response, error) {
		rctx, cancel := context.WithTimeout(ctx, cfdProbeTimeout)
		req, err := http.NewRequestWithContext(rctx, http.MethodGet, "http://"+net.JoinHostPort(host, strconv.Itoa(port))+path, nil)
		if err != nil {
			cancel()
			return nil, err
		}
		resp, err := cl.Do(req)
		if err != nil {
			cancel()
			return nil, err
		}
		resp.Body = &cfdCancelBody{resp.Body, cancel}
		return resp, nil
	}
	resp, err := get("/ready")
	if err != nil {
		return cfdAnswer{}, false
	}
	// cloudflared antwortet auf /ready mit 200 (bereit) oder 503 (noch nicht bereit); alles andere ist ein fremder Dienst.
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusServiceUnavailable {
		resp.Body.Close()
		return cfdAnswer{}, false
	}
	ans := cfdAnswer{Port: port, Ready: resp.StatusCode == http.StatusOK}
	var body struct {
		Ready int `json:"readyConnections"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&body)
	resp.Body.Close()
	ans.Connections = body.Ready
	if mr, err := get("/metrics"); err == nil {
		b, _ := io.ReadAll(io.LimitReader(mr.Body, 2<<20))
		mr.Body.Close()
		ans.Running = cfdParseBuildInfo(string(b))
	}
	return ans, true
}

type cfdCancelBody struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (c *cfdCancelBody) Close() error { err := c.ReadCloser.Close(); c.cancel(); return err }

// cfdProbeTunnel fragt /ready (und /metrics) des Tunnels dieses Dienstes. Port des Dienstes:
// liefert cfdPortsOf(MainPID) genau einen Port aus der Liste, gilt dieser; sonst werden alle Ports
// gefragt: genau einer antwortet → dieser, mehrere → nicht eindeutig, keiner → nicht bekannt.
func (a *updateAgent) cfdProbeTunnel(ctx context.Context, svc cfdService) cfdTunnel {
	var t cfdTunnel
	ports := a.cfdPorts
	if ports == nil {
		ports = cfdPortsDefault
	}
	if svc.MainPID > 0 {
		if known, set := a.cfdHasNoAutoupdate(svc.MainPID); known {
			t.NoAutoupdate = &set
		}
	}
	var chosen []cfdAnswer
	if svc.MainPID > 0 {
		if own, err := a.cfdPortsOfPID(svc.MainPID); err == nil {
			var in []int
			for _, p := range own {
				for _, q := range ports {
					if p == q {
						in = append(in, p)
					}
				}
			}
			if len(in) == 1 {
				if ans, ok := a.cfdQueryPort(ctx, in[0]); ok {
					chosen = append(chosen, ans)
				}
				ports = nil
			}
		}
	}
	for _, p := range ports {
		if ans, ok := a.cfdQueryPort(ctx, p); ok {
			chosen = append(chosen, ans)
		}
	}
	switch len(chosen) {
	case 0:
	case 1:
		c := chosen[0]
		t.Known, t.Ready, t.Port, t.Connections, t.Running = true, c.Ready, c.Port, c.Connections, c.Running
	default:
		t.Ambiguous = true
	}
	return t
}

// cfdHasNoAutoupdate: steht „--no-autoupdate“ als eigenes Argument in der Befehlszeile des Prozesses?
// known = false, wenn sie nicht lesbar ist. Der Puffer wird nie ausgegeben oder protokolliert.
func (a *updateAgent) cfdHasNoAutoupdate(pid int) (known, set bool) {
	f, err := os.Open(filepath.Join(a.cfdProcRootPath(), strconv.Itoa(pid), "cmdline"))
	if err != nil {
		return false, false
	}
	defer f.Close()
	buf, err := io.ReadAll(io.LimitReader(f, cfdCmdlineMax+1))
	if err != nil || len(buf) > cfdCmdlineMax { // abgeschnitten: nicht lesbar, nicht „nicht gesetzt“
		return false, false
	}
	for _, arg := range strings.Split(string(buf), "\x00") {
		if arg == "--no-autoupdate" {
			set = true
			break
		}
	}
	return true, set
}

// ── Programm des Dienstes ─────────────────────────────────────────────────

// cfdExePath: Programmpfad des laufenden Dienstes ohne „ (deleted)“; "" = nicht lesbar. Nur für
// Anzeige und Abgleich.
func (a *updateAgent) cfdExePath(pid int) string {
	var p string
	if a.cfdExeOf != nil {
		p = a.cfdExeOf(pid)
	} else if l, err := os.Readlink(filepath.Join(a.cfdProcRootPath(), strconv.Itoa(pid), "exe")); err == nil {
		p = l
	}
	return strings.TrimSuffix(p, " (deleted)")
}

// cfdServiceUsesKnownBinary: ok = Pfad lesbar; known = der Dienst läuft mit dem Programm, das das
// PDH kennt (Paket: cfdUsrBin, lose Datei: <cfdBinDir>/cloudflared).
func (a *updateAgent) cfdServiceUsesKnownBinary(svc cfdService, inst cfdInstall) (known, ok bool) {
	p := a.cfdExePath(svc.MainPID)
	if p == "" {
		return false, false
	}
	var ref string
	switch inst.Art {
	case cfdArtPackage, cfdArtRepo, cfdArtNoApt, cfdArtRPM:
		ref = a.cfdUsrBinPath()
	case cfdArtBinary:
		ref = filepath.Join(a.cfdBinDirPath(), "cloudflared")
	default:
		return false, true
	}
	if filepath.Clean(p) == filepath.Clean(ref) {
		return true, true
	}
	if r, err := filepath.EvalSymlinks(ref); err == nil && filepath.Clean(p) == filepath.Clean(r) {
		return true, true
	}
	return false, true
}

// cfdCopyRunning kopiert das laufende Programm (auch eine schon ersetzte Datei: /proc/<pid>/exe
// wird selbst geöffnet) als Notfallkopie in den Zwischenspeicher und prüft sie mit „--version“.
func (a *updateAgent) cfdCopyRunning(pid int, version, arch string) (cfdFile, error) {
	return a.cfdCopyFrom(filepath.Join(a.cfdProcRootPath(), strconv.Itoa(pid), "exe"), version, arch)
}

// cfdCopyFrom kopiert die Datei src (Programm des Dienstes oder installierte Datei) als Notfallkopie.
func (a *updateAgent) cfdCopyFrom(srcPath, version, arch string) (cfdFile, error) {
	if !cfdValidVersion(version) {
		return cfdFile{}, errCfdPackage
	}
	path, ok := a.cfdCachePath(cfdCacheName(version, arch, "notfall"))
	if !ok {
		return cfdFile{}, errCfdPackage
	}
	dir, err := a.cfdCache()
	if err != nil {
		return cfdFile{}, err
	}
	src, err := os.Open(srcPath)
	if err != nil {
		return cfdFile{}, err
	}
	defer src.Close()
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".*.part")
	if err != nil {
		return cfdFile{}, err
	}
	part := tmp.Name()
	fail := func(e error) (cfdFile, error) {
		_ = tmp.Close()
		_ = os.Remove(part)
		return cfdFile{}, e
	}
	h := sha256.New()
	max := a.cfdMax()
	n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(src, max+1))
	if err != nil {
		return fail(err)
	}
	if n > max {
		return fail(errCfdDownload)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(part)
		return cfdFile{}, err
	}
	_ = os.Chmod(part, 0o700)
	if err := os.Rename(part, path); err != nil {
		_ = os.Remove(part)
		return cfdFile{}, err
	}
	f := cfdFile{Version: version, Path: path, SHA256: hex.EncodeToString(h.Sum(nil)), Kind: "notfall", Emergency: true}
	if err := a.cfdVerifyBinary(context.Background(), f); err != nil {
		_ = os.Remove(path)
		log.Printf("cloudflared: Notfallkopie des laufenden Programms ungültig")
		return cfdFile{}, err
	}
	return f, nil
}

// ── Journal ───────────────────────────────────────────────────────────────

// cfdJournalTail: die letzten n Zeilen des Dienstprotokolls, geschwärzt, höchstens 2 KB (der Schluss zählt).
func (a *updateAgent) cfdJournalTail(ctx context.Context, n int) string {
	out, err := a.cfdExec(ctx, "journalctl", "-u", "cloudflared", "-n", strconv.Itoa(n), "--no-pager", "-o", "cat")
	if err != nil && len(out) == 0 {
		return ""
	}
	s := cfdRedact(string(out))
	if len(s) > cfdJournalMax {
		s = s[len(s)-cfdJournalMax:]
	}
	return s
}

// ── Vorzustand ────────────────────────────────────────────────────────────

const cfdAskTail = " Trotzdem aktualisieren? Geprüft wird dann nur, ob der Dienst läuft."

// cfdPreState wertet Dienst und Tunnel vor dem Einspielen aus. ask = "" nur bei „Dienst aus“ oder
// „aktiv, Port eindeutig, bereit, mindestens eine Verbindung“; sonst serviceOnly = true (geprüft wird
// nur, ob der Dienst läuft) und eine Rückfrage. conns = Verbindungen bzw. -1.
func cfdPreState(svc cfdService, t cfdTunnel) (wasRunning, serviceOnly bool, conns int, ask string) {
	wasRunning = svc.Active || svc.Activating
	if !wasRunning {
		return false, false, -1, ""
	}
	switch {
	case svc.Activating:
		ask = "Der Dienst cloudflared startet gerade bzw. immer wieder neu."
	case t.Ambiguous:
		ask = "Tunnel-Stand nicht eindeutig (mehrere cloudflared auf diesem Server)."
	case t.Known && t.Ready && t.Connections >= 1:
		return true, false, t.Connections, ""
	case svc.NRestarts > 0:
		ask = "Der Dienst cloudflared startet gerade bzw. immer wieder neu."
	case !t.Known:
		ask = "Der Tunnel-Stand ist nicht lesbar."
	default:
		ask = "Der Tunnel hat jetzt keine Verbindung."
	}
	return true, true, -1, ask + cfdAskTail
}
