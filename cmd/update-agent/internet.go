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
	inetClusterMsg = "Dieser Server gehört zu einem Verbund. Stammzertifikate und Proxy lassen sich dort noch nicht eintragen – „Verbindung prüfen“ und die Freigabeliste gehen."
	inetPendingMsg = "Eine Änderung am Internetzugang wartet noch auf Bestätigung"
	inetUndoneMsg  = "Eine Rücknahme am Internetzugang ist noch nicht fertig"
	inetRunningMsg = "Eine Änderung am Internetzugang läuft gerade – bitte kurz warten"
)

// inetPaths: Pfade am Server; Tests ersetzen root.
func (a *updateAgent) inetPath(p string) string {
	return filepath.Join(a.inetRoot, filepath.FromSlash(p))
}

// inetState: Zustandsdatei des Skripts. Phase: applying, wait, confirmed, restored, restore_failed, off oder leer. Note ist
// ein abgelehnter Auftrag nach der letzten Änderung (eigene Datei: Eine Ablehnung ändert den Zustand nicht).
type inetState struct {
	ID          string    `json:"id"`
	Phase       string    `json:"phase"`
	By          string    `json:"by"`
	Msg         string    `json:"msg,omitempty"`
	Warn        string    `json:"warn,omitempty"`
	Note        string    `json:"note,omitempty"`
	NoteAt      time.Time `json:"note_at,omitzero"`
	Docker      bool      `json:"docker"`
	ConfirmedBy string    `json:"confirmed_by,omitempty"`
	Started     time.Time `json:"started,omitzero"`
	Deadline    time.Time `json:"deadline,omitzero"`
	Changed     time.Time `json:"changed,omitzero"`
	undoAt      time.Time // Beginn der Rücknahme
}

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
}

func (a *updateAgent) inetReadState() *inetState {
	b, _ := os.ReadFile(a.inetPath("/var/lib/pdh-internet/state"))
	note, _ := os.ReadFile(a.inetPath("/var/lib/pdh-internet/hinweis"))
	return parseInetState(b, note)
}

func parseInetState(b, note []byte) *inetState {
	var s inetState
	var ncWarn string
	ncOpen := false
	unix := func(v string) time.Time {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
			return time.Unix(n, 0).UTC()
		}
		return time.Time{}
	}
	for _, line := range strings.Split(string(b), "\n") {
		k, v, _ := strings.Cut(strings.TrimRight(line, "\r"), "=")
		switch k {
		case "id":
			s.ID = v
		case "phase":
			s.Phase = v
		case "by":
			s.By = v
		case "msg":
			s.Msg = v
		case "warn":
			s.Warn = strings.TrimSpace(v)
		case "nc_warn":
			ncWarn = strings.TrimSpace(v)
		case "nc_open":
			ncOpen = v == "1"
		case "docker":
			s.Docker = v == "1"
		case "confirmed_by":
			s.ConfirmedBy = v
		case "started":
			s.Started = unix(v)
		case "deadline":
			s.Deadline = unix(v)
		case "changed":
			s.Changed = unix(v)
		case "undo_at":
			s.undoAt = unix(v)
		}
	}
	if ncWarn != "" {
		if ncOpen {
			ncWarn += " Der Server versucht es noch etwa einen Tag lang weiter."
		}
		s.Warn = strings.TrimSpace(s.Warn + " " + ncWarn)
	}
	for _, line := range strings.Split(string(note), "\n") {
		switch k, v, _ := strings.Cut(strings.TrimRight(line, "\r"), "="); k {
		case "at":
			s.NoteAt = unix(v)
		case "msg":
			s.Note = v
		}
	}
	if s.NoteAt.Before(s.Changed) { // seither hat sich etwas getan
		s.Note, s.NoteAt = "", time.Time{}
	}
	if s.Phase == "" && s.Note == "" {
		return nil
	}
	return &s
}

// open: angewendet, aber noch nicht abgeschlossen.
func (s *inetState) open() bool {
	return s != nil && (s.Phase == "applying" || s.Phase == "wait" || s.Phase == "restore_failed")
}

// inetPending: Eine Änderung wird angewendet, wartet auf Bestätigung oder wird zurückgenommen. Solange startet kein anderer
// Auftrag (lockTake): Die Rücknahme startet Dienste neu und darf keinem Update dazwischenkommen. Solange der Wecker sie
// nachholt, gilt das höchstens 24 Stunden (dann sagt es auch die Meldung des Skripts), ohne Wecker eine halbe Stunde.
func (a *updateAgent) inetPending() bool {
	s := a.inetReadState()
	if !s.open() {
		return false
	}
	since := s.Started
	if !s.undoAt.IsZero() {
		since = s.undoAt
	}
	limit := 30 * time.Minute
	if _, err := os.Stat(a.inetPath("/etc/systemd/system/pdh-internet-wecker.timer")); err == nil {
		limit = 24 * time.Hour
	}
	return a.now().Sub(since) < limit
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
		State: a.inetReadState(), Certs: a.inetCerts(), Apt: []inetTarget{}, Proxy: a.inetProxyStatus(ctx), Found: a.inetFound(), Fixed: inetFixedDirect(), Draft: a.inetDraft.view(a.now())}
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
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	run := a.inetProbe
	if run == nil {
		run = inetProbeProcess
	}
	res, err := run(ctx, req)
	if err != nil {
		log.Printf("internetzugang: Prüfung gescheitert: %v", err)
		inetFail(w, http.StatusOK, "Die Prüfung ist am Server gescheitert – bitte noch einmal versuchen")
		return
	}
	writeMountJSON(w, http.StatusOK, map[string]any{"ok": true, "results": res})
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
	switch {
	case a.mode != "systemd":
		inetFail(w, http.StatusConflict, inetDockerMsg)
		return
	case a.inetCluster():
		inetFail(w, http.StatusConflict, inetClusterMsg)
		return
	}
	if req.Nextcloud != "" && (!ncDirRe.MatchString(req.Nextcloud) || strings.Contains(req.Nextcloud, "..")) {
		inetFail(w, http.StatusBadRequest, "ungültiges Nextcloud-Verzeichnis")
		return
	}
	release, busy := a.lockTryExclusive(lockInternet)
	if busy != "" {
		inetFail(w, http.StatusLocked, lockBusyMsg(busy))
		return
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
		return
	}
	if s := a.inetReadState(); s.open() {
		msg := inetPendingMsg
		if s.Phase == "restore_failed" {
			msg = inetUndoneMsg
		}
		inetFail(w, http.StatusConflict, msg)
		return
	}
	if msg := a.inetOther(); msg != "" {
		inetFail(w, http.StatusLocked, msg)
		return
	}
	set, err := inetNewSet(a.inetCerts(), req, a.now()) // erst unter der Sperre: Der Bestand darf sich nicht mehr ändern
	if err != nil {
		inetFail(w, http.StatusBadRequest, err.Error())
		return
	}
	id := make([]byte, 16)
	_, _ = rand.Read(id)
	proxy, err := a.inetProxyFiles(req, hex.EncodeToString(id))
	if err != nil {
		inetFail(w, http.StatusBadRequest, err.Error())
		return
	}
	job := map[string]string{"id": hex.EncodeToString(id), "action": req.Action, "by": inetBy(req.By), "frist": strconv.Itoa(inetFrist),
		"docker": map[bool]string{true: "1", false: "0"}[req.Docker], "nextcloud": req.Nextcloud, "agent": inetExecutable(),
		"health_pdh": a.inetPDHHealth(ctx), "health_agent": inetAgentHealth()}
	script, err := a.inetStage(set, proxy, job)
	if err == nil {
		err = a.inetStart(inetApplyUnit, script, "anwenden")
	}
	if err != nil {
		_ = os.RemoveAll(a.inetPath("/run/pdh-internet/neu")) // enthält womöglich ein Kennwort
		log.Printf("internetzugang: Start gescheitert: %v", err)
		inetFail(w, http.StatusInternalServerError, "Das Anwenden ließ sich nicht starten. Es wurde nichts geändert.")
		return
	}
	keep = true
	a.waitUnit(inetApplyUnit, a.osOutFile(inetApplyUnit), release)
	if strings.HasPrefix(req.Action, "proxy_") {
		a.inetDraft.drop(req.Draft)
		p, _ := inet.ReadProxyConf([]byte(proxy["conf"]))
		log.Printf("internetzugang: %s, Proxy %s, mit Anmeldung %v, Docker-Neustart %v, durch %s, Kennung %s", req.Action, firstOf(p.URL, "keiner"), p.User != "", req.Docker, job["by"], job["id"])
		writeMountJSON(w, http.StatusAccepted, map[string]any{"ok": true, "id": job["id"]})
		return
	}
	log.Printf("internetzugang: %s, SHA-256 %s, %d Stammzertifikate danach, Docker-Neustart %v, durch %s, Kennung %s",
		req.Action, strings.Join(req.Fingerprints, " "), len(set), req.Docker, job["by"], job["id"])
	writeMountJSON(w, http.StatusAccepted, map[string]any{"ok": true, "id": job["id"]})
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
		ID string `json:"id"`
		By string `json:"by"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req) != nil || !netIDRe.MatchString(req.ID) {
		inetFail(w, http.StatusBadRequest, "ungültige Anfrage")
		return
	}
	if a.mode != "systemd" {
		inetFail(w, http.StatusConflict, inetDockerMsg)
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
		ID string `json:"id"`
		By string `json:"by"`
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
	if s == nil || s.Phase != "wait" && s.Phase != "restore_failed" {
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
	if p := req.Proxy; p != nil {
		if o.Proxy, err = (inet.Proxy{URL: p.URL, User: p.User, Direct: p.Direct}).ProbeFunc(p.Pass, p.Fixed); err != nil {
			return errors.New("Proxy-Adresse unbrauchbar")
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
		return json.NewEncoder(out).Encode(inet.ProbeAll(ctx, o, list))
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
