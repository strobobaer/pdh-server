package main

// Netzwerk dieses Servers (Seite „Netzwerk“ → Karte „Dieser Server“): Zustand lesen, die
// jetzige Adresse fest einstellen und die DNS-Server ändern – mit Rückfall nach 2 Minuten.
//
// Der Agent ruft scripts/pdh-static-ip.sh im Host-Namensraum per systemd-run auf (Muster
// esppdh.go): außerhalb von Agent-cgroup und -Sandbox (ProtectSystem=full), damit /etc/netplan
// beschreibbar ist und ein Neustart des Agenten den Lauf nicht abbricht. Das Skript stellt vor
// dem Schreiben einen eigenen systemd-Wecker, der ohne Bestätigung die vorige Einstellung
// wiederherstellt – auch wenn Agent oder PDH neu starten. Den Stand hält das Skript in
// /var/lib/pdh-net/state; der Agent liest ihn nur. Nach einem Neustart des ganzen Servers gibt es
// den Wecker nicht mehr: Beim Start ruft der Agent deshalb „--resume“ auf.
//
// Werte (DNS-Server, wer) gehen nur über die Umgebung an das Skript, nie in den Skripttext.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"pdh/internal/ha"
	"pdh/internal/hostnet"
)

const (
	netDockerMsg    = "Im Docker-Testsystem nicht verfügbar"
	netRollbackSecs = 120

	netApplyTimeout   = 10 * time.Minute // Sperre des Skripts (bis 120 s), netplan, Lease- und Laufzeitprüfung
	netConfirmTimeout = 30 * time.Second
	netResumeTimeout  = 2 * time.Minute
	netProbeTimeout   = 3 * time.Second
	netDNSStoreTimeout = 30 * time.Second // Speichern des DNS-Ergebnisses (Skript unter der Sperre)
	netCollectTimeout = 15 * time.Second

	netPendingMsg  = "Eine Änderung wartet noch auf Bestätigung"
	// netMsgRestoreFailed: Die Wiederherstellung der vorigen Einstellung ist gescheitert; der Server versucht es weiter.
	netMsgRestoreFailed = "Die vorige Einstellung ließ sich noch nicht wiederherstellen – der Server versucht es weiter. Bitte danach erneut versuchen."
	netHAUnreach   = "Ausfallschutz nicht erreichbar – bitte später erneut versuchen"
	netNotWaiting  = "Keine Änderung wartet auf Bestätigung"
	netStillApply  = "Die Änderung wird noch angewendet – bitte gleich erneut bestätigen"
	netRunWaitStop = 10 * time.Second // nach Ablauf der Frist höchstens so lange auf die Ausgabe warten
	netLogMaxAge   = 24 * time.Hour   // ältere Ergebnisse schreibt die Wache nicht mehr ins Protokoll

	// Sperrgründe – wörtlich wie auf der Karte (internal/web/network_server.go)
	netMsgMaint    = "Die Wartung des Ausfallschutzes ist an – bitte zuerst beenden."
	netMsgSwap     = "Ein Rollentausch läuft – bitte warten, bis er fertig ist."
	netMsgPeerPending = "Am Partner-Server wartet eine Netzänderung auf Bestätigung – bitte zuerst dort abschließen."
	netMsgActiveAddr  = "Die Adresse des aktiven Servers im Verbund wird erst nach einem Rollentausch geändert – bitte am Spiegel (passiver Server) bearbeiten."
	netMsgDNSWait  = "Die DNS-Server werden noch geprüft – bitte gleich erneut bestätigen"
	netMsgStale    = "Der Zustand hat sich seit der Vorschau geändert – bitte erneut prüfen. Es wurde nichts geändert."
	netMsgPeerGone = "Der Partner-Server ist gerade nicht erreichbar – am aktiven Server erst ändern, wenn beide Server sich sehen."
)

// netWatchEvery: so oft prüft der Agent, ob eine wartende Änderung längst hätte zurückgenommen
// sein müssen (Wecker gescheitert) und ob eine Wartung noch aus muss; netWatchGrace: so lange nach
// Fristende wartet er auf den Wecker; netMaintMaxWait: längster Abstand der Versuche „Wartung aus“.
var (
	netDNSTries     = 6               // Versuche, die DNS-Server nach dem Wechsel in ein anderes Netz zu erreichen
	netDNSPause     = 3 * time.Second // Pause zwischen den Versuchen
	netRestoreRetry = 60 * time.Second // Abstand zwischen Wiederholungen eines gescheiterten Rückfalls
	netWatchEvery   = 30 * time.Second
	netWatchGrace   = 30 * time.Second
	netMaintMaxWait = 10 * time.Minute
)

// netPending: Inhalt der Zustandsdatei des Skripts (jeder Stand, nicht nur „pending“). Die Karte
// bestätigt mit ID; MaintOffPending: die Wartung des Ausfallschutzes aus dieser Änderung ist noch
// an und wird nachgeholt (MaintMsg nennt den Grund).
type netPending struct {
	ID              string    `json:"id"`
	State           string    `json:"state"` // pending, confirmed, restored, failed
	Action          string    `json:"action"`
	By              string    `json:"by"`
	Msg             string    `json:"msg"`
	Started         time.Time `json:"started,omitzero"`
	Deadline        time.Time `json:"deadline,omitzero"`
	Applied         bool      `json:"applied"` // netplan apply gelungen – erst dann lässt sich bestätigen
	Maint           bool      `json:"maint"`   // Wartung des Ausfallschutzes von dieser Änderung eingeschaltet
	MaintOffPending bool      `json:"maint_off_pending"`
	MaintMsg        string    `json:"maint_msg,omitempty"`
	ConfirmedBy     string    `json:"confirmed_by,omitempty"`
	NewAddr         string    `json:"new_ip,omitempty"` // neue Adresse (ohne Präfix) bei „Adresse bearbeiten“
	// DNS-Prüfung nach dem Wechsel in ein anderes Netz (im Zustand des Skripts, übersteht einen Neustart des
	// Agenten): pending = Ergebnis fehlt noch (bestätigen geht noch nicht), ok, warn (nur ausdrücklich bestätigen).
	DNSCheck string   `json:"dns_check,omitempty"`
	DNSWarn  string   `json:"dns_warn,omitempty"`
	DNSList  []string `json:"-"`
}

// netStatusResp: GET /v1/net/status.
type netStatusResp struct {
	OK      bool             `json:"ok"`
	Error   string           `json:"error,omitempty"`
	Net     *hostnet.Summary `json:"net,omitempty"`
	Pending *netPending      `json:"pending,omitempty"`
	Running bool             `json:"running"`
	JobErr  string           `json:"job_error,omitempty"`
	DNSWarn string           `json:"dns_warn,omitempty"` // DNS-Server mit der neuen Einstellung nicht erreichbar
}

// netApplyReq: POST /v1/net/apply. Bestätigen: POST /v1/net/confirm {"id": "…", "by": "…"}.
type netApplyReq struct {
	Action  string   `json:"action"` // fix (jetzige Adresse fest), dns (DNS-Server ändern), set (Adresse bearbeiten) oder dhcp (zurück auf DHCP)
	DNS     []string `json:"dns"`
	IP      string   `json:"ip"`     // nur set: Adresse mit Präfix
	GW      string   `json:"gw"`     // nur set: Gateway
	Search  []string `json:"search"` // nur set: Suchdomänen (freiwillig)
	By      string   `json:"by"`
	HAMaint bool     `json:"ha_maint"`
	// Expect: der Stand, den die Vorschau gesehen hat (hostnet.Generation mit der Kennung der letzten
	// Änderung). Weicht der Stand beim Start ab, wird nichts geändert. Pflicht bei set und dhcp.
	Expect string `json:"expect"`
	// Token: Kennung des Vorgangs (Vorschau-Token der Oberfläche); dieselbe Kennung startet nie zweimal.
	Token string `json:"token"`
}

// netJob: Anwenden im Hintergrund, nur im Speicher. start serialisiert Prüfung und Start, damit
// zwei gleichzeitige Anfragen nie zwei Läufe starten (mu bleibt für den Status frei).
type netJob struct {
	start   sync.Mutex
	mu      sync.Mutex
	running bool
	err     string
	token   string // Kennung des zuletzt gestarteten Vorgangs (Doppelklick, Wiederholung)

	maintNext time.Time     // nächster Versuch „Wartung aus“ (Wache)
	maintWait time.Duration // Abstand nach dem letzten Fehlschlag
	restoreNext time.Time   // nächster Versuch, einen gescheiterten Rückfall zu wiederholen (Wache)
	logged    string        // Kennung der Änderung, deren Ergebnis schon im Protokoll steht
}

func (j *netJob) get() (bool, string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.running, j.err
}

// netApplyScript: Aufruf des Skripts ohne Rückfrage. Die Werte stehen nur in der Umgebung und
// gehen als einzelne Argumente an das Skript.
const netApplyScript = `set -euo pipefail
args=(--auto --rollback "$PDH_NET_ROLLBACK" --by "$PDH_NET_BY" --if "$PDH_NET_IF")
case "$PDH_NET_ACTION" in
  dhcp)
    args+=(--dhcp)
    if [[ -n "${PDH_NET_EXCLUDE:-}" ]]; then args+=(--exclude "$PDH_NET_EXCLUDE"); fi ;;
  set)
    args+=(--change --ip "$PDH_NET_IP" --gw "$PDH_NET_GW" --dns "$PDH_NET_DNS")
    if [[ -n "${PDH_NET_SEARCH:-}" ]]; then args+=(--search "$PDH_NET_SEARCH"); fi ;;
  dns) args+=(--ip "$PDH_NET_IP" --gw "$PDH_NET_GW" --dns "$PDH_NET_DNS") ;;
  *) args+=(--ip "$PDH_NET_IP" --gw "$PDH_NET_GW") ;;
esac
if [[ "$PDH_NET_HA_MAINT" == 1 ]]; then args+=(--ha-maint); fi
if [[ "${PDH_NET_NEED_PASSIVE:-0}" == 1 ]]; then args+=(--need-passive); fi
if [[ "${PDH_NET_CLUSTER:-0}" == 1 ]]; then args+=(--cluster); fi
if [[ "${PDH_NET_EXPECT:-0}" == 1 ]]; then args+=(--expect-addr "$PDH_NET_EXPECT_ADDR" --expect-gw "$PDH_NET_EXPECT_GW" --expect-id "${PDH_NET_EXPECT_ID:-}"); fi
exec systemd-run --wait --pipe --collect --quiet --unit="pdh-static-ip-apply-$(date +%s)-$$" bash "$PDH_NET_SCRIPT" "${args[@]}"
`

const netConfirmScript = `set -euo pipefail
args=(--confirm --id "$PDH_NET_CONFIRM_ID" --by "$PDH_NET_BY")
if [[ "${PDH_NET_ACCEPT_DNS:-0}" == 1 ]]; then args+=(--accept-dns); fi
exec systemd-run --wait --pipe --collect --quiet --unit="pdh-static-ip-confirm-$(date +%s)-$$" bash "$PDH_NET_SCRIPT" "${args[@]}"
`

// netDNSResultScript: Ergebnis der DNS-Prüfung (ok|warn) in den Zustand des Skripts schreiben – dort überlebt es
// einen Neustart des Agenten und sperrt das Bestätigen, solange es fehlt.
const netDNSResultScript = `set -euo pipefail
exec systemd-run --wait --pipe --collect --quiet --unit="pdh-static-ip-dns-$(date +%s)-$$" bash "$PDH_NET_SCRIPT" --dns-result "$PDH_NET_DNS_RESULT" --id "$PDH_NET_CONFIRM_ID" --msg "$PDH_NET_MSG"
`

const netResumeScript = `set -euo pipefail
exec systemd-run --wait --pipe --collect --quiet --unit="pdh-static-ip-resume-$(date +%s)-$$" bash "$PDH_NET_SCRIPT" --resume
`

const netMaintOffScript = `set -euo pipefail
exec systemd-run --wait --pipe --collect --quiet --unit="pdh-static-ip-maint-off-$(date +%s)-$$" bash "$PDH_NET_SCRIPT" --maint-off
`

// netIDRe: Kennung einer Änderung (vom Skript: Datum und Prozessnummer).
var netIDRe = regexp.MustCompile(`^[0-9A-Za-z-]{1,64}$`)

func (a *updateAgent) netStateFile() string {
	dir := a.netStateDir
	if dir == "" {
		dir = "/var/lib/pdh-net"
	}
	return filepath.Join(dir, "state")
}

func (a *updateAgent) netScriptPath() string {
	return a.repoDir + "/scripts/pdh-static-ip.sh"
}

func (a *updateAgent) netRunFn() func(context.Context, string, map[string]string) (string, error) {
	if a.netRun != nil {
		return a.netRun
	}
	return func(ctx context.Context, script string, env map[string]string) (string, error) {
		cmd := a.hostCommandEnv(ctx, false, script, env)
		// Der systemd-Dienst hält die Ausgabe (--pipe) offen, auch wenn der Aufrufer nach Ablauf
		// der Frist beendet ist: nicht unbegrenzt auf das Ende der Ausgabe warten.
		cmd.WaitDelay = netRunWaitStop
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
}

func (a *updateAgent) netProbeFn() func(context.Context, string) error {
	if a.netProbe != nil {
		return a.netProbe
	}
	return hostnet.ProbeDNS
}

// netSummary: Netzwerkzustand dieses Servers; exclude = gemeinsame Adressen des Ausfallschutzes.
func (a *updateAgent) netSummary(ctx context.Context, exclude []netip.Addr) hostnet.Summary {
	if a.netCollect != nil {
		return a.netCollect(ctx)
	}
	run := func(ctx context.Context, name string, args ...string) ([]byte, error) {
		out, err := a.run(ctx, name, args...)
		return []byte(out), err
	}
	return hostnet.Collect(ctx, run, os.ReadFile, exclude...)
}

// netReadState: Zustandsdatei des Skripts (nil = keine).
func (a *updateAgent) netReadState() *netPending {
	b, err := os.ReadFile(a.netStateFile())
	if err != nil {
		return nil
	}
	return parseNetState(b)
}

// parseNetState liest Zeilen „schlüssel=wert“; unbekannte Schlüssel und Zeilen ohne „=“ fallen
// weg, Zeiten sind Unix-Sekunden. Ohne Schlüssel state: nil. MaintOffPending folgt derselben
// Regel wie maint_open im Skript: Die Änderung wartet nicht mehr, und ihre Wartung ist noch
// nicht geklärt (maint_off=pending, oder eingeschaltet/vorgemerkt ohne Ergebnis).
func parseNetState(b []byte) *netPending {
	var p netPending
	maint, maintOff := "", ""
	unix := func(v string) time.Time {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n <= 0 {
			return time.Time{}
		}
		return time.Unix(n, 0).UTC()
	}
	for _, line := range strings.Split(string(b), "\n") {
		k, v, ok := strings.Cut(strings.TrimRight(line, "\r"), "=")
		if !ok || k == "" {
			continue
		}
		switch k {
		case "id":
			p.ID = v
		case "state":
			p.State = v
		case "action":
			p.Action = v
		case "by":
			p.By = v
		case "msg":
			p.Msg = v
		case "started":
			p.Started = unix(v)
		case "deadline":
			p.Deadline = unix(v)
		case "applied":
			p.Applied = v == "1"
		case "maint":
			maint = v
		case "maint_off":
			maintOff = v
		case "maint_msg":
			p.MaintMsg = v
		case "confirmed_by":
			p.ConfirmedBy = v
		case "new_ip":
			if a, ok := hostnet.ValidIPv4Host(v); ok {
				p.NewAddr = a.String()
			}
		case "dns_check":
			p.DNSCheck = v
		case "dns_warn":
			p.DNSWarn = v
		case "dns_list":
			for _, s := range strings.Split(v, ",") {
				if s = strings.TrimSpace(s); hostnet.ValidDNS(s) {
					p.DNSList = append(p.DNSList, s)
				}
			}
		}
	}
	if p.State == "" {
		return nil
	}
	p.Maint = maint == "1"
	// Bei wartender oder nicht zurückgenommener Änderung bleibt die Wartung an (Freigabe erst nach Bestätigen oder
	// gelungenem Rückfall).
	p.MaintOffPending = p.State != "pending" && p.State != "restore_failed" &&
		(maintOff == "pending" || maintOff == "" && (maint == "1" || maint == "on-requested"))
	return &p
}

// netBy: Name für Zustand und Protokoll – ohne Steuerzeichen und „=“, höchstens 80 Zeichen.
func netBy(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == '=' {
			return -1
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > 80 {
		s = strings.TrimSpace(string(r[:80]))
	}
	return s
}

var netANSI = regexp.MustCompile("\x1b\\[[0-9;]*[A-Za-z]")

// netLastLine: letzte nicht leere Zeile der Ausgabe (die Meldung des Skripts), sonst der Fehler.
func netLastLine(out string, err error) string {
	lines := strings.Split(netANSI.ReplaceAllString(out, ""), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); l != "" {
			return l
		}
	}
	if err != nil {
		return err.Error()
	}
	return ""
}

// netHA: was der Agent vor einer Aktion von pdh-ha wissen muss.
type netHA struct {
	Configured bool
	Active     bool // dieser Server ist der aktive (Wartung während der Aktion)
	Passive    bool // dieser Server ist ausdrücklich der passive (Spiegel): nur hier ändern sich Adresse, Präfix und DHCP
	Maint      bool
	Busy       bool // pdh-ha führt eine Aktion aus (Rollentausch, Übernahme …)
	Rejoin     bool
	Fenced     bool // dieser Server hat sich abgeschaltet
	Update     bool // Update im Verbund offen
	Cluster    bool // Verbund mit Partner (Modus nicht „einzel“)
	PeerSeen   bool // es gibt einen Partner-Server, und jeder wird gerade gesehen (Zeuge zählt nicht)
	// PeerPending: am Partner wartet eine Netzänderung auf Bestätigung (Lebenszeichen, Summary.Pending);
	// Exclude: gemeinsame Adresse (IPv4, IPv6); ExcludePeers: Adressen von Partner und Zeuge –
	// diese darf der Server mit „Adresse bearbeiten“ nie bekommen.
	PeerPending  bool
	Exclude      []netip.Addr
	ExcludePeers []netip.Addr
}

// refusal: Sperrgrund laut pdh-ha ("" = frei), Wortlaut wie auf der Karte. Am aktiven Server im
// Verbund nur, wenn er den Partner sieht: Die Wartung gilt nur mit einem Partner, der zustimmt,
// und bei längerem Gateway-Ausfall während der Änderung könnte er sich sonst abschalten.
func (h netHA) refusal() string {
	switch {
	case h.Maint:
		return netMsgMaint
	case h.Busy || h.Rejoin || h.Fenced:
		return netMsgSwap
	case h.Update:
		return "Ein PDH-Update läuft – bitte danach erneut versuchen"
	case h.PeerPending:
		return netMsgPeerPending
	case h.Active && h.Cluster && !h.PeerSeen:
		return netMsgPeerGone
	}
	return ""
}

// netHAInfo: Stand laut pdh-ha. Ohne node.json (kein Verbund) leer und ohne Fehler; eingerichtet,
// aber nicht lesbar: Fehler – ohne die gemeinsame Adresse darf nichts geschrieben werden.
func (a *updateAgent) netHAInfo(ctx context.Context) (netHA, error) {
	if _, err := os.Stat(filepath.Join(haEtcDir(), "node.json")); errors.Is(err, os.ErrNotExist) {
		return netHA{}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var st struct {
		Configured bool   `json:"configured"`
		Error      string `json:"error"`
		Mode       string `json:"mode"`
		Maint      bool   `json:"maint"`
		Busy       bool   `json:"busy"`
		Self       struct {
			Role     string `json:"role"`
			VIP6Held string `json:"vip6_held"`
		} `json:"self"`
		Peers []struct {
			Kind  string `json:"kind"`
			Seen  bool   `json:"seen"`
			Paths []struct {
				Addr string `json:"addr"`
			} `json:"paths"`
			Net *struct {
				Addr    string `json:"addr"`
				Pending bool   `json:"pend"`
			} `json:"net"`
		} `json:"peers"`
		Access struct {
			VIP  string `json:"vip"`
			VIP6 string `json:"vip6"`
		} `json:"access"`
		Update struct {
			Active bool `json:"active"`
		} `json:"update"`
	}
	code, err := haDo(ctx, http.MethodGet, "/v1/status", nil, &st)
	switch {
	case err != nil:
		return netHA{}, err
	case code != http.StatusOK:
		return netHA{}, fmt.Errorf("pdh-ha: HTTP %d", code)
	case st.Error != "":
		return netHA{}, errors.New(st.Error)
	case !st.Configured:
		return netHA{}, nil
	}
	info := netHA{Configured: true, Active: st.Self.Role == string(ha.Active), Passive: st.Self.Role == string(ha.Passive), Maint: st.Maint, Busy: st.Busy,
		Rejoin: st.Self.Role == string(ha.Rejoin), Fenced: st.Self.Role == string(ha.Fenced), Update: st.Update.Active,
		Cluster: st.Mode != string(ha.Single), PeerSeen: true}
	nodes := 0
	for _, p := range st.Peers {
		if p.Kind == "node" {
			nodes++
			info.PeerSeen = info.PeerSeen && p.Seen
			if p.Net != nil && p.Net.Pending {
				info.PeerPending = true
			}
		}
		addPeer := func(s string) {
			if pp, err := netip.ParsePrefix(s); err == nil {
				info.ExcludePeers = append(info.ExcludePeers, pp.Addr().Unmap())
			} else if a, err := netip.ParseAddr(hostOnlyAddr(s)); err == nil {
				info.ExcludePeers = append(info.ExcludePeers, a.Unmap())
			}
		}
		for _, pa := range p.Paths {
			addPeer(pa.Addr)
		}
		if p.Net != nil {
			addPeer(p.Net.Addr)
		}
	}
	info.PeerSeen = info.PeerSeen && nodes > 0
	add := func(a netip.Addr) {
		for _, x := range info.Exclude {
			if x == a {
				return
			}
		}
		info.Exclude = append(info.Exclude, a)
	}
	if p, err := netip.ParsePrefix(st.Access.VIP); err == nil {
		add(p.Addr())
	} else if ad, err := netip.ParseAddr(st.Access.VIP); err == nil {
		add(ad)
	}
	for _, s := range []string{st.Self.VIP6Held, st.Access.VIP6} {
		if ad, err := netip.ParseAddr(s); err == nil {
			add(ad)
		}
	}
	return info, nil
}

// hostOnlyAddr: Adresse ohne Port („192.0.2.14:7946“ → „192.0.2.14“).
func hostOnlyAddr(s string) string {
	if host, _, err := net.SplitHostPort(s); err == nil {
		return host
	}
	return strings.Trim(s, "[]")
}

// Arten einer Ablehnung (Feld "kind" der Antwort): Die Oberfläche unterscheidet danach, nicht am Text.
const (
	netKindRefused = "refused"  // bewusste Ablehnung, Text für Anwender
	netKindStale   = "stale"    // der Stand hat sich seit der Vorschau geändert
	netKindDNSWarn = "dns_warn" // DNS-Prüfung mit Warnung: nur ausdrücklich bestätigen
	netKindDNSWait = "dns_wait" // DNS-Prüfung läuft noch
)

func netRefuse(w http.ResponseWriter, msg string) { netRefuseKind(w, netKindRefused, msg) }

func netRefuseKind(w http.ResponseWriter, kind, msg string) {
	writeMountJSON(w, http.StatusOK, map[string]any{"ok": false, "kind": kind, "error": msg})
}

// netStatusHandler: GET /v1/net/status → Netzwerkzustand, Stand der Änderung, laufender Auftrag.
func (a *updateAgent) netStatusHandler(w http.ResponseWriter, r *http.Request) {
	if a.mode != "systemd" {
		netRefuse(w, netDockerMsg)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), netCollectTimeout)
	defer cancel()
	info, _ := a.netHAInfo(ctx) // nur Anzeige: ohne pdh-ha ohne Ausschluss
	sum := a.netSummary(ctx, info.Exclude)
	running, jobErr := a.netJob.get()
	p := a.netReadState()
	warn := ""
	if p != nil && p.State == "pending" && p.DNSCheck == "warn" {
		warn = p.DNSWarn
	}
	writeMountJSON(w, http.StatusOK, netStatusResp{OK: true, Net: &sum, Pending: p, Running: running, JobErr: jobErr, DNSWarn: warn})
}

// netValidDNS: ein bis drei verschiedene IPv4-Adressen (hostnet.ValidDNS).
func netValidDNS(list []string) ([]string, error) {
	if len(list) < 1 || len(list) > 3 {
		return nil, errors.New("Bitte ein bis drei DNS-Server angeben")
	}
	var out []string
	for _, s := range list {
		s = strings.TrimSpace(s)
		if !hostnet.ValidDNS(s) {
			return nil, fmt.Errorf("Ungültiger DNS-Server: %q", s)
		}
		s = netip.MustParseAddr(s).String()
		for _, x := range out {
			if x == s {
				return nil, fmt.Errorf("DNS-Server %s doppelt angegeben", s)
			}
		}
		out = append(out, s)
	}
	return out, nil
}

// netApplyHandler: POST /v1/net/apply → prüft und startet das Skript im Hintergrund, sofort
// {"ok":true,"running":true}. Abgelehnt wird alles, was nicht eindeutig sicher ist.
func (a *updateAgent) netApplyHandler(w http.ResponseWriter, r *http.Request) {
	if a.mode != "systemd" {
		netRefuse(w, netDockerMsg)
		return
	}
	var req netApplyReq
	body, _ := io.ReadAll(io.LimitReader(r.Body, 4096))
	if len(bytes.TrimSpace(body)) > 0 {
		if err := json.Unmarshal(body, &req); err != nil {
			netRefuse(w, "ungültiger Rumpf")
			return
		}
	}
	var dns []string
	switch req.Action {
	case "fix":
		if len(req.DNS) > 0 {
			netRefuse(w, "DNS-Server nur bei „DNS-Server ändern“")
			return
		}
	case "dhcp":
		if len(req.DNS) > 0 || req.IP != "" || req.GW != "" || len(req.Search) > 0 {
			netRefuse(w, "Beim Zurückstellen auf DHCP sind keine Werte erlaubt")
			return
		}
	case "set":
		// Werte prüft der Agent unten gegen den jetzigen Zustand (hostnet.CheckChange)
		if req.IP == "" || req.GW == "" {
			netRefuse(w, "Adresse und Gateway fehlen")
			return
		}
	case "dns":
		var err error
		if dns, err = netValidDNS(req.DNS); err != nil {
			netRefuse(w, err.Error())
			return
		}
	default:
		netRefuse(w, "Unbekannte Aktion")
		return
	}
	a.mu.RLock()
	updating := a.status.Running
	a.mu.RUnlock()
	if a.osJobOpen() {
		netRefuse(w, lockBusyMsg(lockOS)) // der Besitzer beim Namen nennen
		return
	}
	if updating || a.singleJobActive() {
		netRefuse(w, lockBusyMsg(lockPDH))
		return
	}
	// gemeinsame Sperre für die Laufzeit des Skripts; bei jeder Ablehnung wieder frei
	release, busy := a.lockAcquire(lockNet)
	if busy != "" {
		netRefuse(w, lockBusyMsg(busy))
		return
	}
	held := true
	defer func() {
		if held {
			release()
		}
	}()

	j := &a.netJob
	j.start.Lock()
	defer j.start.Unlock()
	// derselbe Vorgang (Vorschau-Token) startet nie zweimal – eine Wiederholung bekommt dieselbe Antwort
	j.mu.Lock()
	dup := req.Token != "" && req.Token == j.token
	j.mu.Unlock()
	if dup {
		writeMountJSON(w, http.StatusOK, map[string]any{"ok": true, "running": true, "duplicate": true})
		return
	}
	if running, _ := j.get(); running {
		netRefuse(w, netPendingMsg)
		return
	}
	if p := a.netReadState(); p != nil && p.State == "restore_failed" {
		netRefuse(w, netMsgRestoreFailed)
		return
	} else if p != nil && p.State == "pending" {
		netRefuse(w, netPendingMsg)
		return
	} else if p != nil && p.MaintOffPending {
		netRefuse(w, "Die Wartung des Ausfallschutzes aus der vorigen Änderung wird noch ausgeschaltet – bitte danach erneut versuchen")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), netCollectTimeout)
	defer cancel()
	info, err := a.netHAInfo(ctx)
	if err != nil {
		netRefuse(w, netHAUnreach)
		return
	}
	if why := info.refusal(); why != "" {
		netRefuse(w, why)
		return
	}
	sum := a.netSummary(ctx, info.Exclude)
	if !sum.Netplan {
		netRefuse(w, "Fest einstellen nur auf Ubuntu-Servern mit netplan")
		return
	}
	if sum.Iface == "" || sum.Addr == "" || sum.Gateway == "" {
		netRefuse(w, "Adresse oder Gateway dieses Servers nicht erkannt – es wurde nichts geändert")
		return
	}
	rollback := netRollbackSecs
	ip, gw := sum.Addr, sum.Gateway
	var search []string
	var chk hostnet.Checked
	addrChange := false
	switch req.Action {
	case "dhcp":
		if sum.Mode != hostnet.ModeStatic {
			netRefuse(w, "Die Adresse ist schon automatisch (DHCP) – es wurde nichts geändert")
			return
		}
		addrChange = true
	case "set":
		var err error
		if chk, err = a.netCheckSet(req, sum, info); err != nil {
			netRefuse(w, err.Error()+" – es wurde nichts geändert")
			return
		}
		addrChange = chk.AddrChange // Adresse oder Präfix: wie eine neue Adresse
		ip, gw, dns, search, rollback = chk.Addr, chk.Gateway, chk.DNS, chk.Search, chk.Rollback()
	}
	// Im Verbund ändert nur der ausdrücklich passive Server Adresse, Präfix und DHCP; am aktiven ändert sie sich
	// erst nach einem Rollentausch.
	if addrChange && info.Cluster && !info.Passive {
		netRefuse(w, netMsgActiveAddr)
		return
	}
	// DNS-Server vorab erreichbar? Nur im selben Netz: In einem anderen Netz sind sie von hier aus
	// womöglich gar nicht zu erreichen – dann prüft der Agent erst mit der neuen Einstellung.
	if !chk.NewSubnet {
		probe := a.netProbeFn()
		for _, s := range dns {
			pctx, pcancel := context.WithTimeout(context.Background(), netProbeTimeout)
			err := probe(pctx, s)
			pcancel()
			if err != nil {
				netRefuse(w, err.Error()+" – es wurde nichts geändert")
				return
			}
		}
	}
	// Rolle und Sperren unmittelbar vor dem Start noch einmal frisch lesen (nicht aus dem
	// Lebenszeichen): Während der Prüfungen kann ein Rollentausch oder eine Änderung am Partner begonnen haben.
	info2, err := a.netHAInfo(ctx)
	if err != nil {
		netRefuse(w, netHAUnreach)
		return
	}
	if why := info2.refusal(); why != "" {
		netRefuse(w, why)
		return
	}
	if addrChange && info2.Cluster && !info2.Passive {
		netRefuse(w, netMsgActiveAddr)
		return
	}
	// Der Stand, den die Vorschau gesehen hat, muss noch der jetzige sein (Adresse, Gateway, Modus, DNS,
	// Suchdomänen, letzte Änderung) – sonst wurde in der Zwischenzeit etwas anderes geändert.
	sum2 := a.netSummary(ctx, info2.Exclude)
	lastID := ""
	if p := a.netReadState(); p != nil {
		lastID = p.ID
	}
	if sum2.Iface != sum.Iface || sum2.Addr != sum.Addr || sum2.Gateway != sum.Gateway ||
		(req.Expect != "" || req.Action == "set" || req.Action == "dhcp") && hostnet.Generation(sum2, lastID) != req.Expect {
		netRefuseKind(w, netKindStale, netMsgStale)
		return
	}
	if req.Action == "set" {
		if chk, err = a.netCheckSet(req, sum, info2); err != nil {
			netRefuse(w, err.Error()+" – es wurde nichts geändert")
			return
		}
	}
	info = info2

	by := netBy(req.By)
	// Wartung: am aktiven Server immer; im Verbund bei jeder Änderung von Adresse, Präfix oder DHCP
	// (pdh-ha übernimmt währenddessen nicht selbst), auch wenn das PDH es nicht verlangt.
	maint := req.HAMaint || info.Active || (info.Cluster && addrChange)
	env := map[string]string{
		"PDH_NET_ACTION": req.Action, "PDH_NET_DNS": strings.Join(dns, ","), "PDH_NET_BY": by,
		"PDH_NET_HA_MAINT": "0", "PDH_NET_ROLLBACK": strconv.Itoa(rollback), "PDH_NET_SCRIPT": a.netScriptPath(),
		"PDH_NET_IF": sum.Iface, "PDH_NET_IP": ip, "PDH_NET_GW": gw,
	}
	if len(search) > 0 {
		env["PDH_NET_SEARCH"] = strings.Join(search, ",")
	}
	if maint {
		env["PDH_NET_HA_MAINT"] = "1"
	}
	// Im Verbund bei Adresse, Präfix und DHCP: das Skript prüft die Rolle noch einmal unter seiner Sperre,
	// nachdem die Wartung (Reservierung) steht – ist der Server dann nicht mehr passiv, ändert es nichts.
	if info.Cluster && addrChange {
		env["PDH_NET_NEED_PASSIVE"] = "1"
	}
	// Der Ausgangszustand wird unter der Sperre des Skripts noch einmal verglichen (zwischen dieser Prüfung und
	// dem Start kann eine lokale Änderung fertig werden); im Verbund entscheidet das Skript dort selbst, ob die
	// Änderung Adresse, Präfix oder DHCP berührt – dann gilt „nur passiv“ und die Wartung immer.
	env["PDH_NET_EXPECT"] = "1"
	env["PDH_NET_EXPECT_ADDR"], env["PDH_NET_EXPECT_GW"], env["PDH_NET_EXPECT_ID"] = sum2.Addr, sum2.Gateway, lastID
	if info.Cluster {
		env["PDH_NET_CLUSTER"] = "1"
	}
	// Adressen, die ein vom DHCP-Server vergebener Wert nie sein darf (Verbund, Partner, Zeuge); das Skript
	// verlangt IPv4 – die gemeinsame IPv6-Adresse käme sonst als ungültig zurück.
	var exl []string
	for _, x := range append(append([]netip.Addr{}, info.Exclude...), info.ExcludePeers...) {
		if x = x.Unmap(); x.Is4() {
			exl = append(exl, x.String())
		}
	}
	if req.Action == "dhcp" && info.Cluster && len(exl) == 0 {
		// ohne die Adressen des Verbunds ließe sich nicht prüfen, dass der DHCP-Server keine davon vergibt
		netRefuse(w, "Die Adressen des Verbunds (gemeinsame Adresse, Partner, Zeuge) sind nicht bekannt – Zurück auf DHCP wird nicht umgestellt. Es wurde nichts geändert.")
		return
	}
	if len(exl) > 0 {
		env["PDH_NET_EXCLUDE"] = strings.Join(exl, ",")
	}
	j.mu.Lock()
	j.running, j.err, j.token = true, "", req.Token
	j.mu.Unlock()
	log.Printf("netzwerk: %s von %q gestartet (jetzt %s über %s, neu %s via %s, DNS %v, Wartung %v, Frist %d s)", req.Action, by, sum.Addr, sum.Iface, ip, gw, dns, maint, rollback)
	run := a.netRunFn()
	held = false // das Skript gibt die Sperre am Ende frei
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), netApplyTimeout)
		defer cancel()
		out, err := run(ctx, netApplyScript, env)
		msg := ""
		if err != nil {
			msg = netLastLine(out, err)
			log.Printf("netzwerk: %s gescheitert: %s", req.Action, msg)
		} else {
			log.Printf("netzwerk: %s angewendet, wartet auf Bestätigung", req.Action)
		}
		release()
		// Wechsel in ein anderes Netz: die DNS-Prüfung gehört zur Änderung. Ihr Ergebnis steht danach im Zustand
		// des Skripts (übersteht einen Neustart des Agenten); bis dahin lässt sich nicht bestätigen.
		if err == nil && req.Action == "set" {
			if p := a.netReadState(); p != nil && p.State == "pending" && p.DNSCheck == "pending" {
				a.netDNSCheckStore(p)
			}
		}
		j.mu.Lock()
		j.running, j.err = false, msg
		j.mu.Unlock()
	}()
	writeMountJSON(w, http.StatusOK, map[string]any{"ok": true, "running": true})
}

// netCheckSet prüft die Werte von „Adresse bearbeiten“ gegen den jetzigen Zustand. Adressen von
// Verbund, Partner und Zeuge sind für diesen Server tabu.
func (a *updateAgent) netCheckSet(req netApplyReq, sum hostnet.Summary, info netHA) (hostnet.Checked, error) {
	ex := append(append([]netip.Addr{}, info.Exclude...), info.ExcludePeers...)
	return hostnet.CheckChange(hostnet.Change{Addr: req.IP, Gateway: req.GW, DNS: req.DNS, Search: req.Search}, sum, ex)
}

// netDNSAfter: Antworten die DNS-Server mit der neuen Einstellung (anderes Netz)? Kurze Wiederholung,
// weil Netz und Gateway gerade erst umgestellt wurden. "" = erreichbar; sonst ein Hinweis (kein Abbruch:
// die Frist zum Bestätigen läuft weiter, der Anwender entscheidet).
func (a *updateAgent) netDNSAfter(dns []string) string {
	if len(dns) == 0 {
		return "Die DNS-Server dieser Änderung sind nicht bekannt – ihre Erreichbarkeit wurde nicht geprüft."
	}
	probe := a.netProbeFn()
	// alle Server gleichzeitig: die Prüfung darf die Frist zum Bestätigen nicht aufbrauchen
	failed := make([]bool, len(dns))
	var wg sync.WaitGroup
	for i, s := range dns {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var err error
			for try := 0; try < netDNSTries; try++ {
				pctx, cancel := context.WithTimeout(context.Background(), netProbeTimeout)
				err = probe(pctx, s)
				cancel()
				if err == nil {
					break
				}
				time.Sleep(netDNSPause)
			}
			failed[i] = err != nil
		}()
	}
	wg.Wait()
	var bad []string
	for i, s := range dns {
		if failed[i] {
			bad = append(bad, s)
		}
	}
	if len(bad) == 0 {
		return ""
	}
	log.Printf("netzwerk: DNS-Server %s antworten mit der neuen Einstellung nicht", strings.Join(bad, ", "))
	return "Die DNS-Server " + strings.Join(bad, ", ") + " antworten mit der neuen Einstellung nicht – Namen werden womöglich nicht aufgelöst."
}

// netDNSCheckStore: DNS-Server der wartenden Änderung prüfen und das Ergebnis im Zustand des Skripts speichern
// (--dns-result, unter derselben Sperre wie Bestätigen). Erst danach lässt sich bestätigen.
func (a *updateAgent) netDNSCheckStore(p *netPending) {
	warn := a.netDNSAfter(p.DNSList)
	res := "ok"
	if warn != "" {
		res = "warn"
	}
	ctx, cancel := context.WithTimeout(context.Background(), netDNSStoreTimeout) // begrenzt: nie länger als nötig an der Wache
	defer cancel()
	out, err := a.netRunFn()(ctx, netDNSResultScript, map[string]string{
		"PDH_NET_SCRIPT": a.netScriptPath(), "PDH_NET_DNS_RESULT": res, "PDH_NET_CONFIRM_ID": p.ID, "PDH_NET_MSG": warn,
	})
	if err != nil {
		// Das Ergebnis fehlt weiter: bestätigen bleibt gesperrt, die Wache versucht es erneut.
		log.Printf("netzwerk: Ergebnis der DNS-Prüfung nicht gespeichert: %s", netLastLine(out, err))
	}
}

// netConfirmHandler: POST /v1/net/confirm {"id":"…","by":"…"} → Einstellung behalten (synchron).
// Bestätigt wird nur die Änderung mit dieser Kennung, solange sie wartet und angewendet ist; das
// Skript prüft dasselbe noch einmal unter der Sperre.
func (a *updateAgent) netConfirmHandler(w http.ResponseWriter, r *http.Request) {
	if a.mode != "systemd" {
		netRefuse(w, netDockerMsg)
		return
	}
	var req struct {
		ID          string `json:"id"`
		By          string `json:"by"`
		DNSOverride bool   `json:"dns_override"` // „trotzdem bestätigen“ trotz Warnung der DNS-Prüfung
	}
	body, _ := io.ReadAll(io.LimitReader(r.Body, 4096))
	if len(bytes.TrimSpace(body)) > 0 {
		if err := json.Unmarshal(body, &req); err != nil {
			netRefuse(w, "ungültiger Rumpf")
			return
		}
	}
	if !netIDRe.MatchString(req.ID) {
		netRefuse(w, "Kennung der Änderung fehlt")
		return
	}
	if running, _ := a.netJob.get(); running {
		netRefuse(w, netStillApply)
		return
	}
	switch p := a.netReadState(); {
	case p == nil || p.State != "pending":
		netRefuse(w, netNotWaiting)
		return
	case p.ID != req.ID:
		netRefuse(w, "Diese Änderung wartet nicht mehr auf Bestätigung")
		return
	case !p.Applied:
		netRefuse(w, netStillApply)
		return
	case p.DNSCheck == "pending":
		netRefuseKind(w, netKindDNSWait, netMsgDNSWait)
		return
	case p.DNSCheck == "warn" && !req.DNSOverride:
		netRefuseKind(w, netKindDNSWarn, p.DNSWarn)
		return
	}
	by := netBy(req.By)
	ctx, cancel := context.WithTimeout(r.Context(), netConfirmTimeout)
	defer cancel()
	cenv := map[string]string{"PDH_NET_SCRIPT": a.netScriptPath(), "PDH_NET_BY": by, "PDH_NET_CONFIRM_ID": req.ID}
	if req.DNSOverride {
		cenv["PDH_NET_ACCEPT_DNS"] = "1"
	}
	out, err := a.netRunFn()(ctx, netConfirmScript, cenv)
	if err != nil {
		msg := netLastLine(out, err)
		log.Printf("netzwerk: Bestätigung von %q abgelehnt: %s", by, msg)
		netRefuse(w, msg)
		return
	}
	log.Printf("netzwerk: Einstellung %s von %q bestätigt", req.ID, by)
	a.netJob.mu.Lock()
	a.netJob.logged = req.ID // steht schon im Protokoll – die Wache schreibt es nicht noch einmal
	a.netJob.mu.Unlock()
	writeMountJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// netScriptRun: Skript mit festem Ablauf (--resume, --maint-off) aufrufen und ins Protokoll
// schreiben; true = gelungen.
func (a *updateAgent) netScriptRun(ctx context.Context, what, script string) bool {
	rctx, cancel := context.WithTimeout(ctx, netResumeTimeout)
	defer cancel()
	out, err := a.netRunFn()(rctx, script, map[string]string{"PDH_NET_SCRIPT": a.netScriptPath()})
	if err != nil {
		log.Printf("netzwerk: %s gescheitert: %s", what, netLastLine(out, err))
		return false
	}
	log.Printf("netzwerk: %s: %s", what, netLastLine(out, nil))
	return true
}

// netResume: beim Start des Agenten (systemd). Wartet eine Änderung oder ist ihre Wartung noch
// an, ruft er das Skript mit --resume: Frist vorbei → Rückfall, sonst Wecker neu stellen (nach
// einem Neustart des Servers fehlt er); offene Wartung ausschalten. Danach Wache alle
// netWatchEvery (netWatch). Kehrt zurück, wenn ctx endet.
func (a *updateAgent) netResume(ctx context.Context) {
	if a.mode != "systemd" {
		return
	}
	if p := a.netReadState(); p != nil && (p.State == "pending" || p.State == "restore_failed" || p.MaintOffPending) {
		a.netScriptRun(ctx, "Wiederaufnahme", netResumeScript)
	}
	t := time.NewTicker(netWatchEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		a.netWatch(ctx, time.Now())
	}
}

// netLogFinal: Ergebnis einer Änderung (bestätigt, zurückgestellt, gescheitert) einmal je Kennung
// ins Protokoll des Agenten (journalctl -u pdh-update-agent) – auch wenn niemand die Karte öffnet,
// z. B. ein Rückfall in der Nacht. Das Protokoll des PDH bekommt den Eintrag erst, wenn jemand die
// Karte öffnet (internal/web netLogFinal). Ergebnisse älter als netLogMaxAge nicht mehr; nach
// einem Neustart des Agenten erscheint das letzte Ergebnis höchstens einmal erneut.
func (a *updateAgent) netLogFinal(p *netPending, now time.Time) {
	if p == nil || p.ID == "" || (p.State != "confirmed" && p.State != "restored" && p.State != "failed" && p.State != "restore_failed") {
		return
	}
	j := &a.netJob
	j.mu.Lock()
	seen := j.logged == p.ID
	j.logged = p.ID
	j.mu.Unlock()
	if seen || !p.Started.IsZero() && now.Sub(p.Started) > netLogMaxAge {
		return
	}
	what := "Jetzige Adresse fest einstellen"
	switch p.Action {
	case "dns":
		what = "DNS-Server ändern"
	case "set":
		what = "Adresse bearbeiten"
	case "dhcp":
		what = "Zurück auf DHCP"
	}
	switch p.State {
	case "confirmed":
		log.Printf("netzwerk: Änderung %s (%s, von %q) bestätigt von %q", p.ID, what, p.By, p.ConfirmedBy)
	case "restored":
		msg := p.Msg
		if msg == "" {
			msg = "Nicht bestätigt – vorige Einstellung wiederhergestellt"
		}
		log.Printf("netzwerk: Änderung %s (%s, von %q) zurückgenommen: %s", p.ID, what, p.By, msg)
	default:
		log.Printf("netzwerk: Änderung %s (%s, von %q) gescheitert: %s", p.ID, what, p.By, p.Msg)
	}
}

// netWatch: ein Durchgang der Wache.
//   - Eine Änderung wartet und ist seit netWatchGrace über der Frist (Wecker gescheitert) →
//     Rückfall über --resume. Läuft das Anwenden laut Agent noch, wartet die Wache zusätzlich die
//     Höchstdauer des Anwendens ab – nie unbegrenzt.
//   - Die Wartung einer früheren Änderung ist noch an → --maint-off; nicht während eines Updates
//     im Verbund (pdh-ha lehnt dann ab), nach Fehlschlägen mit wachsendem Abstand.
func (a *updateAgent) netWatch(ctx context.Context, now time.Time) {
	p := a.netReadState()
	if p == nil {
		return
	}
	a.netLogFinal(p, now)
	running, _ := a.netJob.get()
	// Vorrang hat der Rückfall: Ist die Frist vorbei, wird zuerst zurückgestellt – die DNS-Nachprüfung darf ihn nie
	// verdrängen (auch nicht, wenn das Speichern ihres Ergebnisses wiederholt scheitert).
	overdue := p.State == "pending" && (p.Deadline.IsZero() || now.After(p.Deadline.Add(netWatchGrace)))
	if p.State == "pending" && p.Applied && p.DNSCheck == "pending" && !running && !overdue {
		// Ergebnis der DNS-Prüfung fehlt (Agent neu gestartet oder Speichern gescheitert): nachholen; währenddessen
		// gilt der Auftrag als laufend, damit nichts anderes startet
		j := &a.netJob
		j.mu.Lock()
		if j.running {
			j.mu.Unlock()
			return
		}
		j.running = true
		j.mu.Unlock()
		a.netDNSCheckStore(p)
		j.mu.Lock()
		j.running = false
		j.mu.Unlock()
		return
	}
	if p.State == "pending" {
		// ohne gültige Frist nimmt das Skript die Änderung ebenfalls zurück
		over := p.Deadline.IsZero() || now.After(p.Deadline.Add(netWatchGrace))
		if over && (!running || now.After(p.Deadline.Add(netWatchGrace+netApplyTimeout))) {
			log.Printf("netzwerk: Frist der Änderung %s seit %s vorbei – Rückfall wird nachgeholt", p.ID, now.Sub(p.Deadline).Round(time.Second))
			a.netScriptRun(ctx, "Rückfall", netResumeScript)
		}
		return
	}
	if p.State == "restore_failed" {
		// Die Wiederherstellung selbst ist gescheitert: weiter versuchen (Sicherungen liegen noch im Zustandsordner),
		// die Wartung bleibt bis zum gelungenen Rückfall an.
		if running {
			return
		}
		j := &a.netJob
		j.mu.Lock()
		wait := now.Before(j.restoreNext)
		if !wait {
			j.restoreNext = now.Add(netRestoreRetry)
		}
		j.mu.Unlock()
		if !wait {
			a.netScriptRun(ctx, "Rückfall wiederholen", netResumeScript)
		}
		return
	}
	if !p.MaintOffPending || running {
		return
	}
	j := &a.netJob
	j.mu.Lock()
	wait := now.Before(j.maintNext)
	j.mu.Unlock()
	if wait {
		return
	}
	if info, err := a.netHAInfo(ctx); err == nil && info.Update {
		return // pdh-ha schaltet die Wartung während eines Updates im Verbund nicht aus
	}
	ok := a.netScriptRun(ctx, "Wartung des Ausfallschutzes aus", netMaintOffScript)
	j.mu.Lock()
	if ok {
		j.maintWait, j.maintNext = 0, time.Time{}
	} else {
		j.maintWait = min(max(2*j.maintWait, netWatchEvery), netMaintMaxWait)
		j.maintNext = now.Add(j.maintWait)
	}
	j.mu.Unlock()
}
