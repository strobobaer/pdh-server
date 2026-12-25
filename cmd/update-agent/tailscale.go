package main

// Tailnet-Zugang einrichten – im Auftrag des PDH (Knopf auf der Seite „Tailnet“).
//
//	POST /v1/tailscale/serve {"port":8090,"confirm":""}
//
// Der Agent liest den Stand von Tailscale und führt dann genau einen festen Befehl aus:
// „tailscale serve --bg --https=443 http://127.0.0.1:<Port des PDH>“. Aus der Anfrage kommt nur der
// Port (geprüfte Zahl) – kein Text gelangt in eine Befehlszeile, keine Shell ist beteiligt.
// Liegt auf Port 443 schon etwas anderes (anderes Ziel, TCP-Weiterleitung, Funnel), ändert der Agent
// nichts, sondern meldet den Stand samt Kennung („token“). Erst mit genau dieser Kennung wird ersetzt;
// hat sich der Stand inzwischen geändert, fragt er erneut. Andere Ports und eigene Pfade bleiben.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	tsStepTimeout  = 10 * time.Second
	tsServeTimeout = 25 * time.Second // ohne Freigabe von https wartet tailscale endlos
)

var tsEnableURLRe = regexp.MustCompile(`https://login\.tailscale\.com/[A-Za-z0-9/_.?=&%-]+`)

type tsServeState struct {
	TCP map[string]struct {
		HTTPS      bool   `json:"HTTPS"`
		HTTP       bool   `json:"HTTP"`
		TCPForward string `json:"TCPForward"`
	} `json:"TCP"`
	Web map[string]struct {
		Handlers map[string]struct {
			Proxy string `json:"Proxy"`
			Path  string `json:"Path"`
			Text  string `json:"Text"`
		} `json:"Handlers"`
	} `json:"Web"`
	AllowFunnel map[string]bool         `json:"AllowFunnel"`
	Foreground  map[string]tsServeState `json:"Foreground"`
}

// tsPort443: was auf Port 443 liegt, soweit es den Befehl betrifft.
type tsPort443 struct {
	foreground bool     // eine Sitzung ohne --bg belegt den Port
	current    []string // fremde Einstellungen in Worten (leer = frei oder schon PDH)
	offFlag    string   // vor dem Einrichten abschalten („--tcp=443“ bzw. „--http=443“), sonst leer
	ours       bool     // https 443 zeigt schon auf das PDH, ohne Funnel
}

func (s tsPort443) token() string {
	sum := sha256.Sum256([]byte(strings.Join(s.current, "\n")))
	return hex.EncodeToString(sum[:8])
}

// tsSafeTarget: Ziel für die Anzeige ohne Zugangsdaten und Abfrageteil.
func tsSafeTarget(v string) string {
	if u, err := url.Parse(v); err == nil && u.Host != "" {
		u.User, u.RawQuery, u.Fragment = nil, "", ""
		v = u.String()
	}
	if len(v) > 120 {
		v = v[:120]
	}
	return v
}

func tsTargetIsPDH(proxy string, port int) bool {
	u, err := url.Parse(proxy)
	if err != nil || u.Scheme != "http" || (u.Path != "" && u.Path != "/") {
		return false
	}
	h := u.Hostname()
	return (h == "127.0.0.1" || h == "localhost" || h == "::1") && u.Port() == strconv.Itoa(port)
}

// tsAnalyse wertet den Stand von „serve status“ für den eigenen Namen und Port 443 aus.
func tsAnalyse(sv tsServeState, self string, port int) tsPort443 {
	var out tsPort443
	own := func(hostport string) bool {
		h, p, err := net.SplitHostPort(hostport)
		return err == nil && p == "443" && strings.EqualFold(strings.TrimSuffix(h, "."), self)
	}
	for _, fg := range sv.Foreground {
		if _, ok := fg.TCP["443"]; ok {
			out.foreground = true
		}
	}
	tcp, used := sv.TCP["443"]
	switch {
	case used && tcp.TCPForward != "":
		out.current = append(out.current, "TCP-Weiterleitung Port 443 → "+tsSafeTarget(tcp.TCPForward))
		out.offFlag = "--tcp=443"
	case used && tcp.HTTP:
		out.current = append(out.current, "http (unverschlüsselt) auf Port 443")
		out.offFlag = "--http=443"
	}
	toPDH := false
	for hostport, w := range sv.Web {
		h, ok := w.Handlers["/"]
		if !own(hostport) || !ok {
			continue
		}
		switch {
		case tsTargetIsPDH(h.Proxy, port):
			toPDH = true
		case h.Proxy != "":
			out.current = append(out.current, "https Port 443 → "+tsSafeTarget(h.Proxy))
		case h.Path != "":
			out.current = append(out.current, "https Port 443 → Ordner oder Datei "+tsSafeTarget(h.Path))
		default:
			out.current = append(out.current, "https Port 443 → fester Text")
		}
	}
	funnel := false
	for hostport, on := range sv.AllowFunnel {
		if on && own(hostport) {
			funnel = true
		}
	}
	if funnel {
		out.current = append(out.current, "Funnel (öffentlich im Internet) auf Port 443 – wird dabei abgeschaltet")
	}
	sort.Strings(out.current)
	out.ours = toPDH && !funnel && used && tcp.HTTPS && tcp.TCPForward == ""
	return out
}

// tsExec führt tailscale am Server aus (im Mount-Namensraum des Rechners, ohne Shell).
func (a *updateAgent) tsExec(ctx context.Context, args ...string) ([]byte, []byte, error) {
	if a.tsRun != nil {
		return a.tsRun(ctx, args...)
	}
	full := append([]string{"-t", "1", "-m", "--", "env", "LC_ALL=C", "tailscale"}, args...)
	cmd := exec.CommandContext(ctx, "nsenter", full...)
	var out, errb limitedBuffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	return out.Bytes(), errb.Bytes(), err
}

func tsFail(w http.ResponseWriter, kind, msg string) {
	writeMountJSON(w, http.StatusOK, map[string]any{"ok": false, "kind": kind, "error": msg})
}

func tsCmdText(stdout, stderr []byte, err error) string {
	s := strings.TrimSpace(string(bytes.TrimSpace(stderr)) + " " + string(bytes.TrimSpace(stdout)))
	if s == "" && err != nil {
		s = err.Error()
	}
	if len(s) > 400 {
		s = s[:400]
	}
	return s
}

func (a *updateAgent) tsReadServe(ctx context.Context) (tsServeState, error) {
	var sv tsServeState
	ctx, cancel := context.WithTimeout(ctx, tsStepTimeout)
	defer cancel()
	out, _, err := a.tsExec(ctx, "serve", "status", "--json")
	if err != nil {
		return sv, err
	}
	if len(bytes.TrimSpace(out)) == 0 {
		return sv, nil
	}
	return sv, json.Unmarshal(out, &sv)
}

// tailscaleServeHandler: POST /v1/tailscale/serve
func (a *updateAgent) tailscaleServeHandler(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Port    int    `json:"port"`
		Confirm string `json:"confirm"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil {
		tsFail(w, "input", "ungültige Anfrage")
		return
	}
	if _, err := fwValidPorts([]int{req.Port}); err != nil {
		tsFail(w, "input", err.Error())
		return
	}
	if a.mode != "systemd" {
		tsFail(w, "unsupported", "Im Docker-Betrieb richtet das PDH Tailscale nicht ein")
		return
	}
	if !a.tsMu.TryLock() {
		tsFail(w, "busy", "Die Einrichtung läuft bereits")
		return
	}
	defer a.tsMu.Unlock()
	// vom Aufruf unabhängig: ein abgebrochener Aufruf lässt keinen halben Stand zurück
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 50*time.Second)
	defer cancel()

	sctx, scancel := context.WithTimeout(ctx, tsStepTimeout)
	out, errOut, err := a.tsExec(sctx, "status", "--json", "--peers=false")
	scancel()
	var st struct {
		BackendState string `json:"BackendState"`
		Self         struct {
			DNSName string `json:"DNSName"`
		} `json:"Self"`
	}
	if err != nil || json.Unmarshal(out, &st) != nil {
		tsFail(w, "read", "Tailscale ist am Server nicht lesbar: "+tsCmdText(nil, errOut, err))
		return
	}
	self := strings.ToLower(strings.TrimSuffix(st.Self.DNSName, "."))
	if st.BackendState != "Running" || self == "" {
		tsFail(w, "login", "Tailscale ist am Server nicht angemeldet. Bitte zuerst dort anmelden (tailscale up).")
		return
	}
	sv, err := a.tsReadServe(ctx)
	if err != nil {
		tsFail(w, "read", "Der Stand von „tailscale serve“ ist nicht lesbar: "+err.Error())
		return
	}
	cur := tsAnalyse(sv, self, req.Port)
	if cur.foreground {
		tsFail(w, "blocked", "Ein von Hand gestartetes „tailscale serve“ ohne --bg belegt Port 443. Diesen Prozess zuerst beenden.")
		return
	}
	if cur.ours {
		writeMountJSON(w, http.StatusOK, map[string]any{"ok": true, "state": "already", "name": self})
		return
	}
	if len(cur.current) > 0 && req.Confirm != cur.token() {
		writeMountJSON(w, http.StatusOK, map[string]any{"ok": false, "kind": "confirm", "name": self,
			"error": "Auf Port 443 ist schon etwas anderes eingerichtet", "current": cur.current, "token": cur.token()})
		return
	}
	if len(cur.current) > 0 {
		log.Printf("tailscale serve: ersetze nach Bestätigung: %s", strings.Join(cur.current, "; "))
	}
	if cur.offFlag != "" {
		octx, ocancel := context.WithTimeout(ctx, tsStepTimeout)
		o, e, err := a.tsExec(octx, "serve", cur.offFlag, "off")
		ocancel()
		if err != nil {
			tsFail(w, "", "Die bisherige Einstellung ließ sich nicht abschalten: "+tsCmdText(o, e, err))
			return
		}
	}
	rctx, rcancel := context.WithTimeout(ctx, tsServeTimeout)
	o, e, err := a.tsExec(rctx, "serve", "--bg", "--https=443", "http://127.0.0.1:"+strconv.Itoa(req.Port))
	rcancel()
	if err != nil {
		text := string(o) + "\n" + string(e)
		if link := tsEnableURLRe.FindString(text); link != "" {
			writeMountJSON(w, http.StatusOK, map[string]any{"ok": false, "kind": "enable", "url": link,
				"error": "https ist für „tailscale serve“ in diesem Tailnet noch nicht freigeschaltet"})
			return
		}
		log.Printf("tailscale serve: %s", tsCmdText(o, e, err))
		tsFail(w, "", "„tailscale serve“ ist gescheitert: "+tsCmdText(o, e, err))
		return
	}
	after, err := a.tsReadServe(ctx)
	if err != nil || !tsAnalyse(after, self, req.Port).ours {
		tsFail(w, "", "Der Befehl lief, aber „tailscale serve“ zeigt nicht auf dieses PDH. Am Server mit „tailscale serve status“ prüfen.")
		return
	}
	log.Printf("tailscale serve: https 443 zeigt auf 127.0.0.1:%d", req.Port)
	writeMountJSON(w, http.StatusOK, map[string]any{"ok": true, "state": "done", "name": self})
}
