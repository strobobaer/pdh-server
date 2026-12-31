package main

// Internetzugang dieses Servers (Seite „Internetzugang“): Stammzertifikate einer Firewall und Proxy (internet_proxy.go)
// eintragen und prüfen, wie die
// Ziele des PDH erreichbar sind. Muster net.go: Geändert wird nur im Skript pdh-internet (internet_script.sh, im Programm
// eingebettet, nie aus dem Quellordner), als eigene Einheit außerhalb der Sandbox – es startet auch den Agenten neu. Den
// Stand hält das Skript in /var/lib/pdh-internet/state; der Agent liest ihn nur.
//
// Go liest Zertifikate und Proxy je Prozess nur einmal. Geprüft wird deshalb immer in einem frischen Prozess
// („pdh-update-agent internet-probe“).

import (
	"bytes"
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"pdh/internal/core/listenport"
	"pdh/internal/inet"
)

//go:embed internet_script.sh
var inetScript []byte

const (
	inetSelf      = "/usr/local/sbin/pdh-internet"
	inetApplyUnit = "pdh-internet-anwenden"
	inetUndoUnit  = "pdh-internet-zurueck"
	inetFrist     = 300 // Sekunden bis zur Rücknahme ohne Bestätigung

	inetDockerMsg  = "Im Docker-Testsystem lassen sich weder Zertifikate noch ein Proxy eintragen"
	inetPendingMsg = "Eine Änderung am Internetzugang wartet noch auf Bestätigung"
	inetUndoneMsg  = "Eine Rücknahme am Internetzugang ist noch nicht fertig"
	inetRunningMsg = "Eine Änderung am Internetzugang läuft gerade – bitte kurz warten"
)

// inetPaths: Pfade am Server; Tests ersetzen root.
func (a *updateAgent) inetPath(p string) string {
	return filepath.Join(a.inetRoot, filepath.FromSlash(p))
}

// inetState: Zustandsdatei des Skripts (inet.Change).
type inetState = inet.Change

type inetTarget struct {
	Key  string `json:"key"`
	Host string `json:"host"`
	Port string `json:"port"`
}

type inetStatusResp struct {
	OK      bool         `json:"ok"`
	Error   string       `json:"error,omitempty"`
	Cluster bool         `json:"cluster"`
	Docker  bool         `json:"docker"` // Docker-Testsystem: nur prüfen
	HasDock bool         `json:"has_docker"`
	Running bool         `json:"running"`
	State   *inetState   `json:"state,omitempty"`
	Certs   []inet.Cert  `json:"certs"`
	Apt     []inetTarget `json:"apt"`

	Proxy *inetProxyView   `json:"proxy,omitempty"`
	Found []inetFoundProxy `json:"found"` // Proxy-Angaben von Hand
	Fixed []string         `json:"fixed"` // geht nie über den Proxy
	Draft *inetDraftView   `json:"draft,omitempty"`

	HA    *inet.ClusterView `json:"ha,omitempty"`     // beide Server im Verbund
	HAErr string            `json:"ha_err,omitempty"` // der Ausfallschutz antwortet nicht
}

type inetApplyReq struct {
	Action       string   `json:"action"` // add, remove, proxy_set oder proxy_off
	PEM          string   `json:"pem"`
	Fingerprints []string `json:"fingerprints"` // was die Person verglichen hat bzw. entfernen will
	Docker       bool     `json:"docker"`
	Nextcloud    string   `json:"nextcloud"`
	By           string   `json:"by"`
	Draft        string   `json:"draft"` // proxy_set: Kennung der geprüften Angaben
}

type inetProbeReq struct {
	Keys []string `json:"keys"` // leer = alle
	PEM  string   `json:"pem"`  // probeweise zusätzlich vertrauen

	Proxy *inetProbeProxy `json:"proxy,omitempty"` // nur intern (Probe neuer Angaben)
}

func (a *updateAgent) inetRoutes(mux *http.ServeMux) {
	mux.Handle("GET /v1/internet/status", a.authorized(http.HandlerFunc(a.inetStatusHandler)))
	mux.Handle("POST /v1/internet/probe", a.authorized(http.HandlerFunc(a.inetProbeHandler)))
	mux.Handle("POST /v1/internet/proxy/check", a.authorized(http.HandlerFunc(a.inetProxyCheckHandler)))
	mux.Handle("POST /v1/internet/apply", a.authorized(http.HandlerFunc(a.inetApplyHandler)))
	mux.Handle("POST /v1/internet/confirm", a.authorized(http.HandlerFunc(a.inetConfirmHandler)))
	mux.Handle("POST /v1/internet/revert", a.authorized(http.HandlerFunc(a.inetRevertHandler)))
	a.inetNodeRoutes(mux)
}

func (a *updateAgent) inetReadState() *inetState {
	b, _ := os.ReadFile(a.inetPath("/var/lib/pdh-internet/state"))
	note, _ := os.ReadFile(a.inetPath("/var/lib/pdh-internet/hinweis"))
	return parseInetState(b, note)
}

func parseInetState(b, note []byte) *inetState { return inet.ParseChange(b, note) }

// inetPending: Eine Änderung wird angewendet, wartet auf Bestätigung oder wird zurückgenommen. Solange startet kein anderer
// Auftrag (lockTake): Die Rücknahme startet Dienste neu und darf keinem Update dazwischenkommen. Wie lange, sagt inet.Holds.
func (a *updateAgent) inetPending() bool {
	return a.inetReadState().Holds(a.inetRoot, a.now())
}

// inetBlocks: Meldung, solange eine Änderung am Internetzugang offen ist. Für Aufträge, die als Kind des Agenten laufen und
// die gemeinsame Sperre nicht nehmen (Nextcloud-Update, Sicherung, Einrichtungen): Der Neustart des Agenten bräche sie ab.
// Aufrufer melden sich erst als laufend und fragen dann – inetApplyHandler macht es umgekehrt, so sieht einer den anderen.
func (a *updateAgent) inetBlocks() string {
	if a.lockHolder() == lockInternet {
		return lockBusyMsg(lockInternet)
	}
	return ""
}

// inetOther: ein solcher Auftrag läuft gerade.
func (a *updateAgent) inetOther() string {
	if a.mode == "systemd" {
		if st, _ := a.ncJobStatus(); st.Running {
			return "Nextcloud wird gerade aktualisiert – bitte danach erneut versuchen"
		}
	}
	a.dr.mu.Lock()
	dr := a.dr.Running != ""
	a.dr.mu.Unlock()
	a.valkey.mu.Lock()
	vk := a.valkey.running
	a.valkey.mu.Unlock()
	a.ha.mu.Lock()
	ha := a.ha.running
	a.ha.mu.Unlock()
	switch {
	case dr:
		return "Eine Sicherung läuft gerade – bitte danach erneut versuchen"
	case vk:
		return "Der Zwischenspeicher (Valkey) wird gerade eingerichtet – bitte danach erneut versuchen"
	case ha:
		return "Der Ausfallschutz wird gerade eingerichtet – bitte danach erneut versuchen"
	}
	return ""
}

func (a *updateAgent) inetRunning(ctx context.Context) bool {
	return a.mode == "systemd" && (a.osUnitIsActive(ctx, inetApplyUnit) || a.osUnitIsActive(ctx, inetUndoUnit))
}

func (a *updateAgent) inetCluster() bool {
	_, err := os.Stat(a.inetPath("/etc/pdh/ha/node.json"))
	return !errors.Is(err, os.ErrNotExist) // im Zweifel ja: dann wird nichts geändert
}

func (a *updateAgent) inetCerts() []inet.Cert {
	files, _ := filepath.Glob(a.inetPath("/etc/pdh/internet/certs/pdh-internet-*.crt"))
	out := []inet.Cert{}
	for _, f := range files {
		if raw, err := os.ReadFile(f); err == nil {
			if c, err := inet.Installed(raw); err == nil {
				out = append(out, c)
			}
		}
	}
	slices.SortFunc(out, func(x, y inet.Cert) int { return x.NotAfter.Compare(y.NotAfter) })
	return out
}

func inetAptTargets(root string) []inet.Target {
	var lists []string
	for _, p := range []string{"etc/apt/sources.list", "etc/apt/sources.list.d/*.list", "etc/apt/sources.list.d/*.sources"} {
		files, _ := filepath.Glob(filepath.Join(root, p))
		for _, f := range files {
			if raw, err := os.ReadFile(f); err == nil && len(raw) < 1<<20 {
				lists = append(lists, string(raw))
			}
		}
	}
	return inet.AptTargets(lists...)
}

func (a *updateAgent) inetFsRoot() string {
	if a.inetRoot != "" {
		return a.inetRoot
	}
	return "/"
}

func inetFail(w http.ResponseWriter, code int, msg string) {
	writeMountJSON(w, code, map[string]any{"ok": false, "error": msg})
}

func (a *updateAgent) inetStatusHandler(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	res := inetStatusResp{OK: true, Docker: a.mode != "systemd", Cluster: a.inetCluster(), Running: a.inetRunning(ctx),
		State: a.inetReadState(), Certs: a.inetCerts(), Apt: []inetTarget{}, Proxy: a.inetProxyStatus(ctx), Found: a.inetFound(), Fixed: a.inetFixedDirect(), Draft: a.inetDraft.view(a.now())}
	if res.Cluster {
		v, err := a.inetHA(ctx)
		if res.HA, res.Cluster = v, v != nil || err != nil; err != nil {
			res.HAErr = err.Error()
		}
	}
	if !res.Docker {
		res.HasDock = a.osUnitIsActive(ctx, "docker")
	}
	for _, t := range inetAptTargets(a.inetFsRoot()) {
		res.Apt = append(res.Apt, inetTarget{t.Key, t.Host, t.Port})
	}
	writeMountJSON(w, http.StatusOK, res)
}

func (a *updateAgent) inetProbeHandler(w http.ResponseWriter, r *http.Request) {
	var req inetProbeReq
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 2*inet.MaxCertFile)).Decode(&req) != nil {
		inetFail(w, http.StatusBadRequest, "ungültige Anfrage")
		return
	}
	req.Proxy = nil // nie aus dieser Anfrage: Neue Angaben prüft nur inetProxyCheckHandler
	if req.PEM != "" {
		if _, err := inet.ParseCerts([]byte(req.PEM), a.now()); err != nil {
			inetFail(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	if _, err := inetSelect(inetAllTargets(a.inetFsRoot()), req.Keys); err != nil {
		inetFail(w, http.StatusBadRequest, err.Error())
		return
	}
	a.inetProbeAnswer(w, r, req, &inet.ProbeAsk{Keys: req.Keys, PEM: req.PEM})
}

// inetProbeAnswer prüft hier und, mit ask, gleichzeitig am anderen Server des Verbunds.
func (a *updateAgent) inetProbeAnswer(w http.ResponseWriter, r *http.Request, req inetProbeReq, ask *inet.ProbeAsk) {
	res, peer, err := a.inetProbeBoth(r.Context(), req, ask)
	if err != nil {
		log.Printf("internetzugang: Prüfung gescheitert: %v", err)
		inetFail(w, http.StatusOK, "Die Prüfung ist am Server gescheitert – bitte noch einmal versuchen")
		return
	}
	writeMountJSON(w, http.StatusOK, map[string]any{"ok": true, "results": res, "peer": peer})
}

func (a *updateAgent) inetProbeBoth(ctx context.Context, req inetProbeReq, ask *inet.ProbeAsk) ([]inet.Result, *inet.PeerProbe, error) {
	ctx, cancel := context.WithTimeout(ctx, 48*time.Second)
	defer cancel()
	peer := make(chan *inet.PeerProbe, 1)
	if ask == nil {
		peer <- nil
	} else {
		go func() { peer <- a.inetPeerProbe(ctx, *ask) }()
	}
	run := a.inetProbe
	if run == nil {
		run = inetProbeProcess
	}
	pctx, stop := context.WithTimeout(ctx, 45*time.Second)
	defer stop()
	res, err := run(pctx, req)
	if err != nil {
		return nil, nil, err
	}
	return res, <-peer, nil
}

// inetSelect: nur feste Kennungen, nie ein Rechnername aus der Anfrage (sonst ließe sich damit das Netz abtasten).
func inetSelect(all []inet.Target, keys []string) ([]inet.Target, error) {
	var out []inet.Target
	if len(keys) == 0 {
		for _, t := range all {
			if t.Probe != "" {
				out = append(out, t)
			}
		}
		return out, nil
	}
	if len(keys) > 100 {
		return nil, errors.New("zu viele Ziele")
	}
	for _, k := range keys {
		i := slices.IndexFunc(all, func(t inet.Target) bool { return t.Key == k && t.Probe != "" })
		if i < 0 {
			return nil, errors.New("unbekanntes Ziel")
		}
		out = append(out, all[i])
	}
	return out, nil
}

func inetAllTargets(root string) []inet.Target {
	return append(inet.Targets(), inetAptTargets(root)...)
}

func (a *updateAgent) inetApplyHandler(w http.ResponseWriter, r *http.Request) {
	var req inetApplyReq
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 2*inet.MaxCertFile)).Decode(&req) != nil {
		inetFail(w, http.StatusBadRequest, "ungültige Anfrage")
		return
	}
	if a.mode != "systemd" {
		inetFail(w, http.StatusConflict, inetDockerMsg)
		return
	}
	if req.Nextcloud != "" && !inetNCPathOK(req.Nextcloud) {
		inetFail(w, http.StatusBadRequest, "ungültiges Nextcloud-Verzeichnis")
		return
	}
	v, err := a.inetHA(r.Context())
	if err != nil {
		inetFail(w, http.StatusConflict, err.Error())
		return
	}
	if v != nil {
		a.inetClusterApply(w, r, req)
		return
	}
	id := inetNewID()
	ok := a.inetRun(w, r, inetTask{id: id, action: req.Action, by: req.By, docker: req.Docker, nextcloud: req.Nextcloud, frist: inetFrist, cluster: a.inetCluster(), fps: req.Fingerprints,
		build: func() ([]inet.Cert, map[string]string, error) {
			set, err := inetNewSet(a.inetCerts(), req, a.now()) // erst unter der Sperre: Der Bestand darf sich nicht mehr ändern
			if err != nil {
				return nil, nil, err
			}
			proxy, err := a.inetProxyFiles(req, id)
			return set, proxy, err
		}})
	if ok && strings.HasPrefix(req.Action, "proxy_") {
		a.inetDraft.drop(req.Draft)
	}
}

func inetNewID() string {
	id := make([]byte, 16)
	_, _ = rand.Read(id)
	return hex.EncodeToString(id)
}

// inetTask: ein Auftrag an das Skript dieses Servers.
type inetTask struct {
	id, action, by, nextcloud string
	docker, cluster           bool
	frist                     int
	fps                       []string // nur fürs Protokoll
	role                      string   // im Verbund „aktiv“ oder „passiv“: Hat die Rolle inzwischen gewechselt, ändert das Skript nichts
	may                       func(context.Context) error
	build                     func() ([]inet.Cert, map[string]string, error)
}

// inetRun startet das Skript und beantwortet die Anfrage; true = angenommen.
func (a *updateAgent) inetRun(w http.ResponseWriter, r *http.Request, t inetTask) bool {
	release, busy := a.lockTryExclusive(lockInternet)
	if busy != "" {
		inetFail(w, http.StatusLocked, lockBusyMsg(busy))
		return false
	}
	keep := false
	defer func() {
		if !keep {
			release()
		}
	}()
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	if a.inetRunning(ctx) {
		inetFail(w, http.StatusConflict, inetRunningMsg)
		return false
	}
	if s := a.inetReadState(); s.Open() {
		msg := inetPendingMsg
		if s.Phase == "restore_failed" {
			msg = inetUndoneMsg
		}
		inetFail(w, http.StatusConflict, msg)
		return false
	}
	if msg := a.inetOther(); msg != "" {
		inetFail(w, http.StatusLocked, msg)
		return false
	}
	set, proxy, err := t.build()
	if err != nil {
		inetFail(w, http.StatusBadRequest, err.Error())
		return false
	}
	flag := map[bool]string{true: "1", false: "0"}
	job := map[string]string{"id": t.id, "action": t.action, "by": inetBy(t.by), "frist": strconv.Itoa(t.frist),
		"docker": flag[t.docker], "verbund": flag[t.cluster], "rolle": t.role, "nextcloud": t.nextcloud, "agent": inetExecutable(),
		"health_pdh": a.inetPDHHealth(ctx), "health_agent": inetAgentHealth()}
	script, err := a.inetStage(set, proxy, job)
	if err == nil && t.may != nil {
		if err := t.may(ctx); err != nil {
			_ = os.RemoveAll(a.inetPath("/run/pdh-internet/neu"))
			inetFail(w, http.StatusConflict, err.Error())
			return false
		}
	}
	if err == nil {
		err = a.inetStart(inetApplyUnit, script, "anwenden")
	}
	if err != nil {
		_ = os.RemoveAll(a.inetPath("/run/pdh-internet/neu")) // enthält womöglich Kennwort und Schlüssel
		log.Printf("internetzugang: Start gescheitert: %v", err)
		inetFail(w, http.StatusInternalServerError, "Das Anwenden ließ sich nicht starten. Es wurde nichts geändert.")
		return false
	}
	keep = true
	a.waitUnit(inetApplyUnit, a.osOutFile(inetApplyUnit), release)
	if t.fps == nil {
		for _, c := range set {
			t.fps = append(t.fps, c.Fingerprint)
		}
	}
	p, _ := inet.ReadProxyConf([]byte(proxy["conf"]))
	log.Printf("internetzugang: %s, SHA-256 %s, %d Stammzertifikate danach, Proxy %s, mit Anmeldung %v, eigenes Zertifikat %s, Docker-Neustart %v, durch %s, Kennung %s",
		t.action, firstOf(strings.Join(t.fps, " "), "-"), len(set), firstOf(p.URL, "keiner"), p.User != "", firstOf(p.Cert, "keines"), t.docker, job["by"], t.id)
	writeMountJSON(w, http.StatusAccepted, map[string]any{"ok": true, "id": t.id})
	return true
}

// inetNewSet: der gewünschte Stand aus dem jetzigen und der Anfrage. Beim Hinzufügen müssen die Fingerabdrücke genau die
// der übergebenen Zertifikate sein – eingetragen wird nur, was die Person verglichen hat.
func inetNewSet(cur []inet.Cert, req inetApplyReq, now time.Time) ([]inet.Cert, error) {
	has := func(l []inet.Cert, fp string) bool {
		return slices.ContainsFunc(l, func(c inet.Cert) bool { return c.Fingerprint == fp })
	}
	switch req.Action {
	case "proxy_set", "proxy_off": // die Zertifikate bleiben
		return slices.Clone(cur), nil
	case "add":
		add, err := inet.ParseCerts([]byte(req.PEM), now)
		if err != nil {
			return nil, err
		}
		if len(add) != len(req.Fingerprints) {
			return nil, errors.New("Die Zertifikate passen nicht zum verglichenen Fingerabdruck. Es wurde nichts geändert.")
		}
		out := slices.Clone(cur)
		for _, c := range add {
			if !slices.Contains(req.Fingerprints, c.Fingerprint) {
				return nil, errors.New("Die Zertifikate passen nicht zum verglichenen Fingerabdruck. Es wurde nichts geändert.")
			}
			if !has(cur, c.Fingerprint) {
				out = append(out, c)
			}
		}
		if len(out) == len(cur) {
			return nil, errors.New("Dieses Zertifikat ist schon eingetragen")
		}
		if len(out) > inet.MaxCerts {
			return nil, fmt.Errorf("Mehr als %d Stammzertifikate nebeneinander nimmt das PDH nicht an. Bitte zuerst ein altes entfernen.", inet.MaxCerts)
		}
		return out, nil
	case "remove":
		if len(req.Fingerprints) != 1 || !has(cur, req.Fingerprints[0]) {
			return nil, errors.New("Dieses Zertifikat ist nicht eingetragen")
		}
		return slices.DeleteFunc(slices.Clone(cur), func(c inet.Cert) bool { return c.Fingerprint == req.Fingerprints[0] }), nil
	}
	return nil, errors.New("unbekannte Aktion")
}

// inetBy: Name für Zustand und Protokoll. Ohne $ und %: systemd ersetzt beide in Argumenten.
func inetBy(s string) string {
	return netBy(strings.Map(func(r rune) rune {
		if r == '$' || r == '%' || r == '\\' {
			return -1
		}
		return r
	}, s))
}

func inetExecutable() string {
	p, _ := os.Executable()
	return strings.TrimSuffix(p, " (deleted)") // nach einem Update liegt dort schon das neue Programm
}

// inetPDHHealth: Adresse von /health, falls das PDH jetzt antwortet; "" = danach nicht prüfen.
func (a *updateAgent) inetPDHHealth(ctx context.Context) string {
	host := a.pdhEnv("PDH_SERVER_HOST")
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	port := a.pdhEnv("PDH_SERVER_PORT")
	if !portRe.MatchString(port) {
		port = ""
	}
	for _, p := range listenport.Candidates(port, a.repoDir) {
		if addr := net.JoinHostPort(host, p); pdhHealthyAt(ctx, addr, "", "") == nil {
			return "http://" + addr + "/health"
		}
	}
	return ""
}

func inetAgentHealth() string {
	host, port, err := net.SplitHostPort(firstOf(strings.TrimSpace(os.Getenv("PDH_UPDATE_LISTEN")), "127.0.0.1:8091"))
	if err != nil {
		return ""
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port) + "/health"
}

func firstOf(s ...string) string {
	for _, v := range s {
		if v != "" {
			return v
		}
	}
	return ""
}

// inetStage legt Auftrag, Zertifikate und Skript in /run/pdh-internet ab (nur root) und gibt den Pfad des Skripts zurück.
func (a *updateAgent) inetStage(set []inet.Cert, proxy map[string]string, job map[string]string) (string, error) {
	dir := a.inetPath("/run/pdh-internet")
	if err := os.RemoveAll(filepath.Join(dir, "neu")); err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Join(dir, "neu"), 0o700); err != nil {
		return "", err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return "", err
	}
	for _, c := range set {
		if err := os.WriteFile(filepath.Join(dir, "neu", "pdh-internet-"+c.Fingerprint+".crt"), []byte(c.PEM), 0o600); err != nil {
			return "", err
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "neu", "proxy"), 0o700); err != nil { // leer = kein Proxy
		return "", err
	}
	for n, text := range proxy {
		if err := os.WriteFile(filepath.Join(dir, "neu", "proxy", n), []byte(text), 0o600); err != nil {
			return "", err
		}
	}
	var b strings.Builder
	for k, v := range job {
		fmt.Fprintf(&b, "%s=%s\n", k, strings.NewReplacer("\n", "", "\r", "").Replace(v))
	}
	if err := os.WriteFile(filepath.Join(dir, "auftrag"), []byte(b.String()), 0o600); err != nil {
		return "", err
	}
	script := filepath.Join(dir, "pdh-internet.sh")
	return script, os.WriteFile(script, inetScriptLF(), 0o700)
}

func inetScriptLF() []byte { return bytes.ReplaceAll(inetScript, []byte("\r\n"), []byte("\n")) }

// inetStart startet das Skript als eigene Einheit und wartet nicht: Es startet auch diesen Agenten neu.
func (a *updateAgent) inetStart(unit string, argv ...string) error {
	if err := os.MkdirAll(a.osOutDirPath(), 0o700); err != nil {
		return err
	}
	limit := "900"
	if unit == inetUndoUnit {
		limit = "5400" // wartet bis zu einer Stunde auf einen laufenden Auftrag des Agenten
	}
	args := append([]string{"--collect", "--quiet", "--unit=" + unit, "-p", "RuntimeMaxSec=" + limit,
		"-p", "StandardOutput=append:" + a.osOutFile(unit), "-p", "StandardError=inherit", "bash"}, argv...)
	out, err := a.osCommand("systemd-run", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w: %s", err, lastLine(string(out)))
	}
	return nil
}

func (a *updateAgent) inetConfirmHandler(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID   string `json:"id"`
		By   string `json:"by"`
		From string `json:"from"` // nur von pdh-ha für den anderen Server
		Term uint64 `json:"term"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req) != nil || !netIDRe.MatchString(req.ID) {
		inetFail(w, http.StatusBadRequest, "ungültige Anfrage")
		return
	}
	if a.mode != "systemd" {
		inetFail(w, http.StatusConflict, inetDockerMsg)
		return
	}
	if err := a.inetMay(r.Context(), req.From, req.Term); err != nil {
		inetFail(w, http.StatusConflict, err.Error())
		return
	}
	unit := fmt.Sprintf("pdh-internet-ok-%d-%d", a.now().Unix(), a.os.unitSeq.Add(1))
	out, err := a.execUnit(r.Context(), unitCall{Unit: unit, OutFile: a.osOutFile(unit), Label: "bestaetigen", Timeout: 40 * time.Second,
		Argv: []string{inetSelf, "bestaetigen", req.ID, inetBy(req.By)}})
	if err != nil {
		inetFail(w, http.StatusConflict, firstOf(netLastLine(string(out), nil), "Das Bestätigen ist gescheitert – bitte noch einmal versuchen"))
		return
	}
	log.Printf("internetzugang: Kennung %s bestätigt durch %s", req.ID, inetBy(req.By))
	writeMountJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (a *updateAgent) inetRevertHandler(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID   string `json:"id"`
		By   string `json:"by"`
		From string `json:"from"` // nur von pdh-ha für den anderen Server
		Term uint64 `json:"term"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req) != nil || !netIDRe.MatchString(req.ID) {
		inetFail(w, http.StatusBadRequest, "ungültige Anfrage")
		return
	}
	if a.mode != "systemd" {
		inetFail(w, http.StatusConflict, inetDockerMsg)
		return
	}
	s := a.inetReadState()
	if waits := s != nil && (s.Phase == "wait" || s.Phase == "restore_failed"); r.URL.Path == "/v1/internet/revert" && (!waits || s.ID != req.ID) && a.inetCluster() {
		// Hier wartet noch nichts: Der Auftrag ist am anderen Server oder wird gerade angewendet
		if a.inetForward(w, r, "/v1/internet/cancel", map[string]string{"id": req.ID}) {
			log.Printf("internetzugang: Auftrag im Verbund abgebrochen, Kennung %s, durch %s", req.ID, inetBy(req.By))
			writeMountJSON(w, http.StatusAccepted, map[string]any{"ok": true})
		}
		return
	} else if !waits {
		inetFail(w, http.StatusConflict, "Es wartet keine Änderung auf Bestätigung")
		return
	}
	if s.ID != req.ID { // eine alte Karte nimmt keine neuere Änderung zurück; das Skript vergleicht unter seiner Sperre noch einmal
		inetFail(w, http.StatusConflict, "Diese Änderung wartet nicht mehr auf Bestätigung.")
		return
	}
	if a.inetRunning(r.Context()) {
		inetFail(w, http.StatusConflict, inetRunningMsg)
		return
	}
	if err := a.inetMay(r.Context(), req.From, req.Term); err != nil {
		inetFail(w, http.StatusConflict, err.Error())
		return
	}
	if err := a.inetStart(inetUndoUnit, inetSelf, "zurueck", "--id", req.ID); err != nil {
		log.Printf("internetzugang: Rücknahme ließ sich nicht starten: %v", err)
		inetFail(w, http.StatusInternalServerError, "Die Rücknahme ließ sich nicht starten. Ohne Bestätigung nimmt der Server die Änderung nach Ablauf der Frist selbst zurück.")
		return
	}
	log.Printf("internetzugang: Rücknahme gestartet, Kennung %s, durch %s", req.ID, inetBy(req.By))
	writeMountJSON(w, http.StatusAccepted, map[string]any{"ok": true})
}

// ── Prüfung in frischem Prozess ───────────────────────────────────────────

// inetProbeProcess startet dieses Programm noch einmal („internet-probe web“). Der neue Prozess bekommt nur, was er
// braucht: Pfade und Proxy, nicht die Zugangsdaten des Agenten.
func inetProbeProcess(ctx context.Context, req inetProbeReq) ([]inet.Result, error) {
	in, _ := json.Marshal(req)
	cmd := exec.CommandContext(ctx, "/proc/self/exe", "internet-probe", "web")
	cmd.Stdin = bytes.NewReader(in)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
	for _, k := range inetProxyKeys {
		if v := os.Getenv(k); v != "" {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
	}
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	var res []inet.Result
	return res, json.Unmarshal(out, &res)
}

var inetProxyKeys = []string{"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "no_proxy"}

// inetCommand: Aufrufe ohne Dienst – true, wenn einer davon gemeint war. Das Ergebnis steht im Rückgabewert des Programms.
func inetCommand(args []string) (handled bool, code int) {
	if len(args) == 0 {
		return false, 0
	}
	switch args[0] {
	case "internet-health":
		if len(args) != 3 {
			return true, 2
		}
		secs, _ := strconv.Atoi(args[2])
		return true, inetHealth(args[1], time.Duration(secs)*time.Second)
	case "internet-angaben": // vom Skript vor dem Anwenden: dieselbe Prüfung wie beim Start des Vermittlers
		if len(args) != 2 {
			return true, 2
		}
		s, err := inet.ReadProxyStandDir(args[1])
		if err == nil {
			err = s.Whole()
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "internet-angaben: unbrauchbar")
			return true, 1
		}
		return true, 0
	case "internet-vermittler":
		if err := inetRelay(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return true, 1
		}
		return true, 0
	case "internet-probe":
		inetProxyFile(inetProxyDir + "/env")
		inetProxyFile("/etc/pdh/proxy.env")
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if err := inetProbeCommand(ctx, args[1:], os.Stdin, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return true, 3
		}
		return true, 0
	}
	return false, 0
}

func inetHealth(url string, wait time.Duration) int {
	c := &http.Client{Transport: &http.Transport{Proxy: nil}, Timeout: 5 * time.Second}
	for end := time.Now().Add(wait); ; time.Sleep(2 * time.Second) {
		if resp, err := c.Get(url); err == nil {
			resp.Body.Close()
			if resp.StatusCode/100 == 2 {
				return 0
			}
		}
		if time.Now().After(end) {
			return 1
		}
	}
}

// inetProxyFile übernimmt die Proxy-Angaben des PDH bzw. von pdh-install.sh, wenn der Aufrufer keine mitgibt (Skript als eigene Einheit).
func inetProxyFile(path string) {
	for _, k := range inetProxyKeys {
		if os.Getenv(k) != "" {
			return
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(raw), "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if ok && slices.Contains(inetProxyKeys, k) {
			_ = os.Setenv(k, strings.Trim(v, `"'`))
		}
	}
}

func inetProbeCommand(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
	all := inetAllTargets("/")
	var must []inet.Target
	isMust, host := map[string]bool{}, map[string]string{}
	for _, t := range all {
		host[t.Key] = t.Host
		if t.Must {
			must, isMust[t.Key] = append(must, t), true
		}
	}
	mode := ""
	if len(args) > 0 {
		mode = args[0]
	}
	var req inetProbeReq
	if mode == "web" {
		if err := json.NewDecoder(io.LimitReader(in, 2*inet.MaxCertFile)).Decode(&req); err != nil {
			return err
		}
	}
	extra := [][]byte{[]byte(req.PEM)}
	files, _ := filepath.Glob("/usr/local/share/ca-certificates/*.crt")
	for _, f := range files {
		if raw, err := os.ReadFile(f); err == nil {
			extra = append(extra, raw)
		}
	}
	roots, local, err := inet.Roots(extra...)
	if err != nil {
		return err
	}
	o := inet.Options{Roots: roots, Local: local, Proxy: http.ProxyFromEnvironment}
	asked := func() bool { return true }
	if p := req.Proxy; p != nil {
		if o.Proxy, asked, err = (inet.Proxy{URL: p.URL, User: p.User, Direct: p.Direct}).ProbeVia(ctx, p.Pass, p.Ident, p.Fixed, roots); err != nil {
			return errors.New("Angaben zum Proxy unbrauchbar")
		}
	}
	switch mode {
	case "web":
		list, err := inetSelect(all, req.Keys)
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
		defer cancel()
		res := inet.ProbeAll(ctx, o, list)
		if req.Proxy != nil && req.Proxy.Ident != "" && !asked() {
			for i := range res {
				res[i].Unasked = res[i].Proxy && res[i].State.Good()
			}
		}
		return json.NewEncoder(out).Encode(res)
	case "vorher":
		return json.NewEncoder(out).Encode(inet.ProbeAll(ctx, o, must))
	case "vergleich":
		if len(args) != 2 {
			return errors.New("Datei fehlt")
		}
		raw, err := os.ReadFile(args[1])
		if err != nil {
			return err
		}
		var before []inet.Result
		if err := json.Unmarshal(raw, &before); err != nil {
			return err
		}
		var worse []string
		// Ein kurzer Aussetzer im Netz ist kein Grund zur Rücknahme: dreimal nachsehen
		for i := range 3 {
			if i > 0 {
				time.Sleep(5 * time.Second)
			}
			if worse = inet.Worse(before, inet.ProbeAll(ctx, o, must), isMust); len(worse) == 0 {
				return nil
			}
		}
		for i, k := range worse {
			worse[i] = host[k]
		}
		fmt.Fprintln(out, strings.Join(worse, ", "))
		return errors.New("weniger erreichbar als vorher")
	}
	return errors.New("unbekannter Aufruf")
}
