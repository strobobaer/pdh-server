package web

// Ausfallschutz mit zwei Servern (docs/superpowers/specs/2026-10-25-pdh-ha-kern-design.md §2.3):
// Bereich „Betriebsart“ im Reiter Ausfallschutz. Das PDH spricht über den
// Unix-Socket mit dem Dienst pdh-ha (cmd/pdh-ha/api.go), zeigt Knoten, Rollen,
// Wege und Ereignisse und reicht die Knöpfe weiter. Die Installation auf dem
// ersten Server macht der Update-Agent (cmd/update-agent/ha.go). Alarme:
// ha_watch.go.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"pdh"
	"pdh/internal/core/sshnode"
	"pdh/internal/core/sysload"
	"pdh/internal/core/users"
	"pdh/internal/ha"
	"pdh/internal/hostnet"
)

// haTimeout: ein hängender Dienst darf den Reiter nicht blockieren.
const haTimeout = 3 * time.Second

// Spiegel von apiStatus (cmd/pdh-ha/api.go).
type haStatus struct {
	OK             bool        `json:"ok"`
	Configured     bool        `json:"configured"`
	Mode           string      `json:"mode"`
	Self           haNode      `json:"self"`
	Peers          []haNode    `json:"peers"`
	Maint          bool        `json:"maint"`
	Settings       ha.Settings `json:"settings"`
	GatewayTargets []string    `json:"gateway_targets"`
	Blocked        string      `json:"blocked"`
	Observe        bool        `json:"observe"` // automatische Umschaltung nur gemeldet
	SwapTested     bool        `json:"swap_tested"`
	AutoMode       string      `json:"auto_mode"`
	Busy           bool        `json:"busy"`
	Warnings       []string    `json:"warnings"`
	CatchUp        string      `json:"catch_up"` // Commit zum Nachziehen des passiven Partners
	CAHolder       bool        `json:"ca_holder"`
	Error          string      `json:"error"`
	Access         haAccess    `json:"access"`

	// Update im Verbund (Spec 4, 6)
	Window        ha.Window     `json:"window"`
	Update        ha.UpdateView `json:"update"`
	Faulty        []string      `json:"faulty"`
	WindowLastRun time.Time     `json:"window_last_run"`

	Mirror *haMirror `json:"mirror"` // Datei-Spiegelung; fehlt am Zeugen (ha_mirror.go)
}

// haAccess: Zugangsweg aus dem Status von pdh-ha (hier nur, was der Abgleich braucht).
type haAccess struct {
	VIP   string `json:"vip"` // mit Präfixlänge, z. B. 10.77.1.50/24
	VIPOn bool   `json:"vip_on"`
	// IPv6-Zusatz der mitwandernden Adresse: eingestelltes Ende, aktuelle
	// Adresse beim Halter ("" = keine) und Hinweistext ("" = keiner).
	VIP6Suffix string       `json:"vip6_suffix"`
	VIP6       string       `json:"vip6"`
	VIP6Note   string       `json:"vip6_note"`
	HooksOn    bool         `json:"hooks_on"`
	Iface      string       `json:"iface"` // eigene Netzwerkkarte
	IfaceErr   string       `json:"iface_err"`
	Holder     string       `json:"holder"` // Server, der die Adresse hält ("" = keiner)
	Tested     *haVIPTested `json:"tested"`
	Hooks      struct {
		Names []string    `json:"names"`
		Sum   string      `json:"sum"`
		Same  bool        `json:"same"`
		Last  *haHooksRun `json:"last"`
	} `json:"hooks"`
	Tunnel struct {
		Sum       string `json:"sum"` // Prüfsumme (SHA-256) des bei pdh-ha abgelegten Tunnel-Tokens
		Installed bool   `json:"installed"`
		Running   bool   `json:"running"`
	} `json:"tunnel"`
}

type haNode struct {
	ID          string   `json:"id"`
	Kind        string   `json:"kind"`
	Role        string   `json:"role"`
	Term        uint64   `json:"term"`
	Version     string   `json:"version"`
	Commit      string   `json:"commit"`
	Gateway     bool     `json:"gateway"`
	Seen        bool     `json:"seen"`
	LastSeenAgo float64  `json:"last_seen_ago"` // Sekunden, -1 = nie
	ClockSkew   float64  `json:"clock_skew"`    // Sekunden
	Paths       []haPath `json:"paths"`
	Self        bool     `json:"-"`

	// Auslastung, die der Ausfallschutz selbst gemessen hat (nil = älterer Partner), serverload.go
	Load *sysload.Sample `json:"load"`

	// SSH-Dienst, Schlüssel und Host-Schlüssel (nil = unbekannt, älterer Ausfallschutz), ssh_nodes.go
	SSH *sshnode.Info `json:"ssh"`

	// Zugangsweg
	VIPHeld   bool   `json:"vip_held"`
	HooksSum  string `json:"hooks_sum"`
	TunnelSum string `json:"tunnel_sum"`
	KeyFP     string `json:"key_fp"` // Kennung des Datenschlüssels PDH_SETTINGS_KEY ("" = unbekannt, älterer Ausfallschutz)

	// Netzwerkzustand des Servers laut Ausfallschutz (nil = unbekannt, z. B. älterer Partner)
	Net *hostnet.Summary `json:"net"`

	// Datenbank-Spiegel
	PG          string       `json:"pg"` // primary, standby, stopped, error, unknown
	LSN         uint64       `json:"lsn"`
	LagBytes    int64        `json:"lag_bytes"`
	Sync        bool         `json:"sync"`
	Stale       bool         `json:"stale"`
	Timeline    uint32       `json:"timeline"`
	DataCurrent bool         `json:"data_current"`
	Diverged    []haDiverged `json:"diverged"`
}

// haDiverged: abgezweigte Daten auf einem Server (nur dort gespeichert).
type haDiverged struct {
	ID     string          `json:"id"`
	At     time.Time       `json:"at"`
	Term   uint64          `json:"term"`
	Bytes  int64           `json:"bytes"`
	Tables []haTableChange `json:"tables"`
	Node   string          `json:"-"` // Server, auf dem die Daten liegen
}

type haTableChange struct {
	Table  string
	Insert int
	Update int
	Delete int
}

type haPath struct {
	Addr        string  `json:"addr"`
	Alive       bool    `json:"alive"`
	LastRecvAgo float64 `json:"last_recv_ago"`
	Err         string  `json:"err"`
}

type haEvent struct {
	Seq  uint64    `json:"seq"`
	At   time.Time `json:"at"`
	Kind string    `json:"kind"` // role, action, alarm, info, warn
	Text string    `json:"text"`
}

// haInstall: GET /v1/ha/install des Update-Agenten.
type haInstall struct {
	Running bool   `json:"running"`
	Done    bool   `json:"done"`
	Error   string `json:"error"`
	Log     string `json:"log"`
}

type haView struct {
	NewFrame     bool   // neuer Rahmen: Formulare als Einstellformulare markieren (pdh-settings.js)
	Installed    bool   // Socket vorhanden
	Err          string // nicht erreichbar bzw. Fehler des Dienstes
	Status       haStatus
	Events       []haEvent // neueste zuerst, höchstens 50
	Install      haInstall
	InstallErr   string
	JoinCode     string
	JoinCmd      string
	JoinExpires  time.Time
	SuggestAddrs []string // LAN- und WireGuard-Adresse dieses Servers
	Origin       string   // PDH_CLOUDFLARE_ORIGIN: Ziel des Tunnels
	TokenSet     bool     // Tunnel-Token in den Server-Einstellungen eingetragen

	// Wartungsfenster und Update (maint_window.go)
	Window       ha.Window     // Einstellungen (ungültig/leer: Standard)
	Update       ha.UpdateView // laufender bzw. letzter Auftrag
	Faulty       []string      // als fehlerhaft gemerkte Stände
	NextWindow   time.Time     // nächster möglicher Beginn (Null = Fenster aus)
	LastResult   string        // Ergebnis des letzten Auftrags
	WitnessStale string        // „Zeuge veraltet (<v>, Server <v>)“ oder leer
	WitnessCmd   string        // Befehl für den Zeugen-Rechner (Notweg)

	SwapNote string // was ein Rollentausch mit SSH-Zugang und offenen Terminals macht (ssh_nodes.go)

	NoWindowPerm bool // ohne Recht system.maintenance_window: Fenster nur anzeigen

	// Rechte der Sitzung für Durchführen bzw. Absagen/Abbrechen (Fortschrittskasten)
	CanConfirmUpdate, CanAbortUpdate bool

	// Datei-Spiegelung (ha_mirror.go): Rechte der Sitzung und die Nextcloud-Adresse des PDH
	MirrorCan, MirrorAdmin bool
	NCBaseURL              string
}

// UpdateBox: Auftrag samt Rechten der Sitzung für den Fortschrittskasten.
func (v haView) UpdateBox() maintBox {
	return maintBox{UpdateView: v.Update, CanConfirm: v.CanConfirmUpdate, CanAbort: v.CanAbortUpdate}
}

// IsCluster: Verbund aus zwei Servern eingerichtet und erreichbar.
func (v haView) IsCluster() bool {
	return v.Installed && v.Err == "" && v.Status.Configured && v.Status.Mode != string(ha.Single)
}

// fillWindow übernimmt Fenster, Auftrag und „Zeuge veraltet“ aus dem Status.
func (v *haView) fillWindow(now time.Time) {
	v.Window = v.Status.Window
	if v.Window.Validate() != nil {
		v.Window = ha.DefaultWindow()
	}
	v.Update, v.Faulty = v.Status.Update, v.Status.Faulty
	if !v.Update.Active {
		v.LastResult = v.Update.Result
	}
	v.WitnessStale, v.WitnessCmd = "", ""
	self := v.Status.Self
	if self.Kind != "node" || self.Commit == "" || v.Update.Active || v.Update.EndedAt.IsZero() || now.Sub(v.Update.EndedAt) <= witnessStaleAfter {
		return
	}
	for _, p := range v.Status.Peers {
		if p.Kind == "witness" && p.Commit != "" && p.Commit != self.Commit {
			v.WitnessStale = fmt.Sprintf("Zeuge veraltet (%s, Server %s)", p.Version, self.Version)
			v.WitnessCmd = "sudo bash /opt/pdh-ha-src/scripts/pdh-ha-join.sh --update " + self.Commit
			return
		}
	}
}

// setNext berechnet den nächsten möglichen Beginn des Fensters.
func (v *haView) setNext(baseHour int, hasBackup bool, now time.Time) {
	v.NextWindow = ha.NextWindow(v.Window, baseHour, hasBackup, now)
}

// NextWindowText: „04.11.2026 02:00“ oder leer.
func (v haView) NextWindowText() string {
	if v.NextWindow.IsZero() {
		return ""
	}
	return v.NextWindow.Local().Format("02.01.2006 15:04")
}

// KindText: Update-Art in Anwendersprache.
func (v haView) KindText() string { return updateKindText(v.Window.Kind) }

func updateKindText(k ha.UpdateKind) string {
	if k == ha.UpdateSequential {
		return "alle nacheinander"
	}
	return "ohne Unterbrechung"
}

func (v haView) ModeText() string {
	switch v.Status.Mode {
	case "duo":
		return "Duo"
	case "trio":
		return "Trio"
	}
	return "Einzel"
}

// NeedsSetup: Knopf „Ausfallschutz einrichten“ anbieten.
func (v haView) NeedsSetup() bool {
	return !v.Installed || (v.Err == "" && !v.Status.Configured)
}

func (v haView) Nodes() []haNode {
	self := v.Status.Self
	self.Self = true
	return append([]haNode{self}, v.Status.Peers...)
}

func (v haView) countKind(kind string) int {
	n := 0
	for _, p := range v.Nodes() {
		if p.Kind == kind {
			n++
		}
	}
	return n
}

func (v haView) CanJoinNode() bool { return v.Status.CAHolder && v.countKind("node") < 2 }
func (v haView) CanJoinWitness() bool {
	return v.Status.CAHolder && v.countKind("node") == 2 && v.countKind("witness") == 0
}
func (v haView) HasPeers() bool             { return len(v.Status.Peers) > 0 }
func (v haView) SuggestText() string        { return strings.Join(v.SuggestAddrs, ", ") }
func (v haView) TargetsText() string        { return strings.Join(v.Status.GatewayTargets, ", ") }
func (v haView) JoinUntil() string          { return v.JoinExpires.Local().Format("02.01.2006 15:04") }
func (haView) EventTime(t time.Time) string { return t.Local().Format("02.01. 15:04:05") }

// CanCommand: Wartung und Befehle nur auf einem Server, der noch im Verbund ist.
func (v haView) CanCommand() bool {
	if v.Status.Self.Kind == "witness" {
		return false
	}
	for _, w := range v.Status.Warnings {
		if w == "Aus dem Cluster entfernt" {
			return false
		}
	}
	return true
}

// CanSwap: Rollentausch nur auf dem aktiven Server.
func (v haView) CanSwap() bool {
	return v.HasPeers() && v.CanCommand() && v.Status.Self.Role == "aktiv"
}

// CanForce: Übernahme erzwingen nur auf einem nicht aktiven Server.
func (v haView) CanForce() bool {
	return v.HasPeers() && v.CanCommand() && v.Status.Self.Role != "aktiv"
}

// VersionDiff: pdh-ha meldet „Versionen unterschiedlich“.
func (v haView) VersionDiff() bool {
	for _, w := range v.Status.Warnings {
		if strings.HasPrefix(w, "Versionen unterschiedlich") {
			return true
		}
	}
	return false
}

// CanEditSettings: Zeiten am ersten Server oder am aktiven (mit Spiegel läuft
// das PDH nur dort).
func (v haView) CanEditSettings() bool {
	return v.Status.CAHolder || v.Status.Self.Role == "aktiv"
}

// FirstCommit: Commit des ersten Servers (CA-Knoten) – hier oder der andere Server.
func (v haView) FirstCommit() string {
	if v.Status.CAHolder {
		return v.Status.Self.Commit
	}
	for _, p := range v.Status.Peers {
		if p.Kind == "node" {
			return p.Commit
		}
	}
	return ""
}

// UpdateCmd: Befehl für zweiten Server und Zeugen-Rechner ("" = Commit unbekannt).
func (v haView) UpdateCmd() string {
	if c := v.FirstCommit(); c != "" {
		return "sudo bash /opt/pdh-ha-src/scripts/pdh-ha-join.sh --update " + c
	}
	return ""
}

// Form: Zeiten für das Formular in ganzen Sekunden bzw. Minuten.
func (v haView) Form() map[string]int {
	s := v.Status.Settings
	if s == (ha.Settings{}) {
		s = ha.DefaultSettings()
	}
	d := ha.DefaultSettings()
	if s.AsyncAfter == 0 {
		s.AsyncAfter, s.LagLimit, s.SlotKeep = d.AsyncAfter, d.LagLimit, d.SlotKeep
	}
	return map[string]int{"tick_s": int(s.Tick / time.Second), "fence_s": int(s.FenceAfter / time.Second),
		"takeover_trio_s": int(s.TakeoverTrio / time.Second), "takeover_duo_s": int(s.TakeoverDuo / time.Second),
		"cooldown_min": int(s.Cooldown / time.Minute), "max_per_day": s.MaxPerDay,
		"async_after_s": int(s.AsyncAfter / time.Second), "lag_limit_mb": int(s.LagLimit >> 20), "slot_keep_gb": int(s.SlotKeep >> 30)}
}

// PGText: Zustand der Datenbank in Anwendersprache.
func (n haNode) PGText() string {
	switch n.PG {
	case "primary":
		return "schreibend"
	case "standby":
		return "Standby"
	case "stopped":
		return "gestoppt"
	case "error":
		return "Fehler"
	}
	return "–"
}

// HasDB: der Server meldet einen Datenbank-Spiegel.
func (n haNode) HasDB() bool { return n.PG != "" && n.PG != "unknown" }

// LagText: Rückstand des Partners in MB (nur am schreibbaren Server).
func (n haNode) LagText() string { return fmt.Sprintf("%.1f MB", float64(n.LagBytes)/(1<<20)) }

// Diverged: abgezweigte Daten aller Server, neueste zuerst.
func (v haView) Diverged() []haDiverged {
	var out []haDiverged
	for _, n := range v.Nodes() {
		for _, d := range n.Diverged {
			d.Node = n.ID
			out = append(out, d)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].At.After(out[j].At) })
	return out
}

// HasMirror: mindestens ein Server meldet einen Datenbank-Spiegel.
func (v haView) HasMirror() bool {
	for _, n := range v.Nodes() {
		if n.HasDB() {
			return true
		}
	}
	return false
}

// AutoReal: automatische Umschaltung ist „echt“.
func (v haView) AutoReal() bool { return v.Status.AutoMode == ha.AutoReal }

func (d haDiverged) SizeText() string { return fmt.Sprintf("%.1f MB", float64(d.Bytes)/(1<<20)) }
func (d haDiverged) TimeText() string { return d.At.Local().Format("02.01.2006 15:04") }

// ShortCommit: die ersten 7 Zeichen des Commits.
func (n haNode) ShortCommit() string {
	if len(n.Commit) > 7 {
		return n.Commit[:7]
	}
	return n.Commit
}

func (n haNode) KindText() string {
	if n.Kind == "witness" {
		return "Zeuge"
	}
	return "Server"
}

func (n haNode) SeenText() string {
	if n.Self {
		return "dieser Server"
	}
	return haAgo(n.LastSeenAgo)
}

// SkewWarn: Uhrabweichung über 5 s.
func (n haNode) SkewWarn() bool { return n.ClockSkew > 5 || n.ClockSkew < -5 }

func (p haPath) Age() string { return haAgo(p.LastRecvAgo) }

func haAgo(sec float64) string {
	switch {
	case sec < 0:
		return "noch nie"
	case sec < 60:
		return "vor " + strings.Replace(fmt.Sprintf("%.1f", sec), ".", ",", 1) + " s"
	case sec < 3600:
		return fmt.Sprintf("vor %d min", int(sec/60))
	}
	return fmt.Sprintf("vor %d h", int(sec/3600))
}

// ── Socket ──────────────────────────────────────────────────

func haSocket() string {
	if v := os.Getenv("PDH_HA_SOCKET"); v != "" {
		return v
	}
	return "/run/pdh-ha/api.sock"
}

// haClient: HTTP über den Unix-Socket von pdh-ha, Zeitlimit 3 s.
func (h *Handler) haClient() *http.Client { return h.haClientT(haTimeout) }

func (h *Handler) haClientT(timeout time.Duration) *http.Client {
	sock := haSocket()
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", sock)
		}},
	}
}

// haDo ruft die Socket-API; Fehlerantworten (400) kommen als Text des Dienstes.
func (h *Handler) haDo(ctx context.Context, method, path string, in, out any) error {
	return h.haDoT(ctx, haTimeout, method, path, in, out)
}

// haDoRaw ruft die Socket-API und liefert Statuscode und Rumpf unverändert
// (für Antworten mit Zusatzfeldern wie 409 mit Hinweisen).
func (h *Handler) haDoRaw(ctx context.Context, timeout time.Duration, method, path string, in any) (int, []byte, error) {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return 0, nil, err
		}
		body = strings.NewReader(string(b))
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://pdh-ha"+path, body)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := h.haClientT(timeout).Do(req)
	if err != nil {
		return 0, nil, errors.New("pdh-ha nicht erreichbar: " + err.Error())
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return resp.StatusCode, b, nil
}

// haDoT wie haDo, mit eigener Frist (langsame Aufrufe wie der Tunnel-Token).
func (h *Handler) haDoT(ctx context.Context, timeout time.Duration, method, path string, in, out any) error {
	code, b, err := h.haDoRaw(ctx, timeout, method, path, in)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(b, &e) != nil || e.Error == "" {
			e.Error = fmt.Sprintf("pdh-ha antwortet mit %d %s", code, http.StatusText(code))
		}
		return errors.New(e.Error)
	}
	if out != nil {
		if err := json.Unmarshal(b, out); err != nil {
			return errors.New("pdh-ha: Antwort unlesbar")
		}
	}
	return nil
}

func haInstalled() bool {
	_, err := os.Stat(haSocket())
	return err == nil
}

// haEvents: bis zu limit Ereignisse mit Seq > since, aufsteigend.
func (h *Handler) haEvents(ctx context.Context, since uint64, limit int) ([]haEvent, error) {
	var res struct {
		Events []haEvent `json:"events"`
	}
	err := h.haDo(ctx, http.MethodGet, fmt.Sprintf("/v1/events?since=%d&limit=%d", since, limit), nil, &res)
	return res.Events, err
}

func haStatusErr(st haStatus) string {
	if !st.Configured && st.Error != "" {
		return "pdh-ha meldet: " + st.Error
	}
	return ""
}

// haSetting: App-Einstellung, ohne Datenbank (Tests) der Standardwert.
func (h *Handler) haSetting(ctx context.Context, key, def string) string {
	if h.db == nil {
		return def
	}
	return h.appSetting(ctx, key, def)
}

func (h *Handler) haLoadView(ctx context.Context) haView {
	v := haView{SuggestAddrs: h.haSuggestAddrs(ctx), Installed: haInstalled(), NCBaseURL: effectiveValue(nil, "PDH_NEXTCLOUD_BASEURL")}
	if uid := haUserID(ctx); uid != "" {
		if c, ok := haJoinCodes.take(uid, time.Now()); ok {
			v.JoinCode, v.JoinCmd, v.JoinExpires = c.code, c.cmd, c.expires
		}
	}
	if v.Installed {
		ctx, cancel := context.WithTimeout(ctx, haTimeout)
		defer cancel()
		if err := h.haDo(ctx, http.MethodGet, "/v1/status", nil, &v.Status); err != nil {
			v.Err = err.Error()
			return v
		}
		v.Err = haStatusErr(v.Status)
		v.fillWindow(time.Now())
		v.Events = h.haRecentEvents(ctx, 50)
		cf := h.cloudflareSettings(ctx)
		v.Origin, v.TokenSet = cf.Origin, cf.Token != ""
	}
	if v.NeedsSetup() && h.driveAgentConfigured() {
		ctx, cancel := context.WithTimeout(ctx, haTimeout)
		defer cancel()
		if err := h.agentJSON(ctx, http.MethodGet, "/v1/ha/install", nil, &v.Install); err != nil {
			v.InstallErr = err.Error()
		}
	}
	return v
}

// haRecentEvents: die neuesten n Ereignisse, neueste zuerst. Der Prüfpunkt der
// Überwachung (ha.event_seq) hält die Abfrage kurz.
func (h *Handler) haRecentEvents(ctx context.Context, n int) []haEvent {
	cp := parseSeq(h.haSetting(ctx, haSetEventSeq, ""))
	since := uint64(0)
	if cp > uint64(n) {
		since = cp - uint64(n)
	}
	evs, err := h.haEvents(ctx, since, 1000)
	if err == nil && len(evs) == 0 && since > 0 { // Protokoll neu begonnen
		evs, err = h.haEvents(ctx, 0, 1000)
	}
	if err != nil {
		return nil
	}
	if len(evs) > n {
		evs = evs[len(evs)-n:]
	}
	out := make([]haEvent, 0, len(evs))
	for i := len(evs) - 1; i >= 0; i-- {
		out = append(out, evs[i])
	}
	return out
}

// ── Adressvorschlag ─────────────────────────────────────────

type haIfAddr struct{ Name, IP string }

// haPickAddrs: erste LAN-IPv4 (ohne Loopback, Docker, Bridges) und erste
// WireGuard-IPv4 (Schnittstelle wg*).
func haPickAddrs(addrs []haIfAddr) []string {
	var lan, wg string
	for _, a := range addrs {
		ip := net.ParseIP(a.IP)
		if ip == nil || ip.To4() == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
			continue
		}
		name := strings.ToLower(a.Name)
		switch {
		case strings.HasPrefix(name, "wg"):
			if wg == "" {
				wg = ip.String()
			}
		case strings.HasPrefix(name, "docker"), strings.HasPrefix(name, "br-"), strings.HasPrefix(name, "veth"),
			strings.HasPrefix(name, "virbr"), strings.HasPrefix(name, "lo"):
		default:
			if lan == "" {
				lan = ip.String()
			}
		}
	}
	var out []string
	for _, s := range []string{lan, wg} {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

func (h *Handler) haSuggestAddrs(ctx context.Context) []string {
	var all []haIfAddr
	ifs, _ := net.Interfaces()
	hasWG := false
	for _, i := range ifs {
		if i.Flags&net.FlagUp == 0 {
			continue
		}
		addrs, _ := i.Addrs()
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok {
				all = append(all, haIfAddr{Name: i.Name, IP: n.IP.String()})
				if strings.HasPrefix(strings.ToLower(i.Name), "wg") && n.IP.To4() != nil {
					hasWG = true
				}
			}
		}
	}
	out := haPickAddrs(all)
	// WireGuard des PDH (Reiter VPN), falls die Schnittstelle hier nicht sichtbar ist
	if !hasWG && h.db != nil && h.appSetting(ctx, vpnSetEnabled, "") == "1" {
		if sub, err := vpnSubnet(h.appSetting(ctx, vpnSetSubnet, vpnDefSubnet)); err == nil {
			out = append(out, vpnServerAddress(sub).String())
		}
	}
	return out
}

// haParseAddrs: Adressen aus dem Formular (Komma, Semikolon oder Leerzeichen).
func haParseAddrs(s string) []string {
	var out []string
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\n' || r == '\r' }) {
		out = append(out, f)
	}
	return out
}

// ── Beitrittscode (einmalig anzeigen) ───────────────────────

type haShownCode struct {
	code, cmd string
	expires   time.Time
}

type haCodeStore struct {
	mu sync.Mutex
	m  map[string]haShownCode
}

// haJoinCodes: frisch erzeugter Code je Benutzer bis zur nächsten Anzeige.
var haJoinCodes = &haCodeStore{m: map[string]haShownCode{}}

func (s *haCodeStore) put(uid string, c haShownCode) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[uid] = c
}

func (s *haCodeStore) take(uid string, now time.Time) (haShownCode, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.m[uid]
	delete(s.m, uid)
	return c, ok && now.Before(c.expires)
}

func haUserID(ctx context.Context) string {
	if u, ok := ctx.Value("user").(*users.User); ok && u != nil {
		return u.ID
	}
	return ""
}

// ── Aktionen ────────────────────────────────────────────────

var haIDRe = regexp.MustCompile(`^[a-z0-9-]{1,32}$`)

func (h *Handler) haDoSetup(ctx context.Context, f url.Values) (string, error) {
	addrs := haParseAddrs(f.Get("addrs"))
	if len(addrs) == 0 || len(addrs) > 8 {
		return "", errors.New("Bitte 1 bis 8 Adressen dieses Servers angeben")
	}
	for _, a := range addrs {
		if net.ParseIP(a) == nil {
			return "", fmt.Errorf("Ungültige IP-Adresse: %s", a)
		}
	}
	if err := h.agentJSON(ctx, http.MethodPost, "/v1/ha/install", map[string]any{"addrs": addrs}, nil); err != nil {
		return "", err
	}
	return "Einrichtung gestartet – der Fortschritt erscheint beim Neuladen", nil
}

func (h *Handler) haDoJoinCode(ctx context.Context, f url.Values) (string, error) {
	role := f.Get("role")
	if role != "node" && role != "witness" {
		return "", errors.New("Ungültige Rolle")
	}
	var res struct {
		Code    string    `json:"code"`
		Expires time.Time `json:"expires"`
	}
	if err := h.haDo(ctx, http.MethodPost, "/v1/join-code", map[string]string{"role": role}, &res); err != nil {
		return "", err
	}
	cmd := "sudo bash pdh-ha-join.sh "
	if role == "witness" {
		cmd += "--witness "
	}
	if uid := haUserID(ctx); uid != "" {
		haJoinCodes.put(uid, haShownCode{code: res.Code, cmd: cmd + res.Code, expires: res.Expires})
	}
	return "Beitrittscode erzeugt – 30 Minuten gültig, nur einmal verwendbar", nil
}

func (h *Handler) haDoMaintenance(ctx context.Context, f url.Values) (string, error) {
	on := f.Get("on") == "1"
	if err := h.haDo(ctx, http.MethodPost, "/v1/maintenance", map[string]bool{"on": on}, nil); err != nil {
		return "", err
	}
	if on {
		return "Wartung an – Automatik aus", nil
	}
	return "Wartung aus – Automatik an", nil
}

func (h *Handler) haDoCommand(ctx context.Context, f url.Values) (string, error) {
	cmd := f.Get("cmd")
	msg := ""
	switch cmd {
	case "swap":
		msg = "Rollen tauschen angefordert"
	case "force_takeover":
		if strings.TrimSpace(f.Get("confirm")) != "ÜBERNEHMEN" {
			return "", errors.New("Bitte ÜBERNEHMEN eintippen")
		}
		msg = "Übernahme erzwungen"
	default:
		return "", errors.New("Unbekannter Befehl")
	}
	if err := h.haDo(ctx, http.MethodPost, "/v1/command", map[string]string{"cmd": cmd}, nil); err != nil {
		return "", err
	}
	return msg + " – siehe Ereignisse", nil
}

func (h *Handler) haDoDivergedDelete(ctx context.Context, f url.Values) (string, error) {
	id, node := strings.TrimSpace(f.Get("id")), strings.TrimSpace(f.Get("node"))
	if !haDivergedIDRe.MatchString(id) || !haIDRe.MatchString(node) {
		return "", errors.New("Ungültiger Eintrag")
	}
	if strings.TrimSpace(f.Get("confirm")) != "GEPRÜFT" {
		return "", errors.New("Bitte GEPRÜFT eintippen")
	}
	if err := h.haDo(ctx, http.MethodPost, "/v1/diverged/delete", map[string]string{"id": id, "node": node}, nil); err != nil {
		return "", err
	}
	return "Abgezweigte Daten " + id + " gelöscht", nil
}

var haDivergedIDRe = regexp.MustCompile(`^[0-9a-z-]{1,64}$`)

func (h *Handler) haDoRemove(ctx context.Context, f url.Values) (string, error) {
	id := strings.TrimSpace(f.Get("id"))
	if !haIDRe.MatchString(id) {
		return "", errors.New("Bitte einen Server oder Zeugen wählen")
	}
	if err := h.haDo(ctx, http.MethodPost, "/v1/nodes/remove", map[string]any{"id": id, "gone": f.Get("gone") == "1"}, nil); err != nil {
		return "", err
	}
	return id + " entfernt", nil
}

func (h *Handler) haDoSettings(ctx context.Context, f url.Values) (string, error) {
	sec := func(k string, def int) time.Duration { return time.Duration(drFormInt(f, k, def)) * time.Second }
	s := ha.Settings{
		Tick:         sec("tick_s", 1),
		FenceAfter:   sec("fence_s", 10),
		TakeoverTrio: sec("takeover_trio_s", 30),
		TakeoverDuo:  sec("takeover_duo_s", 60),
		Cooldown:     time.Duration(drFormInt(f, "cooldown_min", 15)) * time.Minute,
		MaxPerDay:    drFormInt(f, "max_per_day", 3),
		AsyncAfter:   sec("async_after_s", 10),
		LagLimit:     int64(drFormInt(f, "lag_limit_mb", 16)) << 20,
		SlotKeep:     int64(drFormInt(f, "slot_keep_gb", 20)) << 30,
		AutoMode:     ha.AutoObserve,
	}
	if f.Get("auto_mode") == ha.AutoReal {
		s.AutoMode = ha.AutoReal
	}
	if err := s.Validate(); err != nil {
		return "", err
	}
	// Die Spiegel-Felder gehören nicht zu diesem Formular: aktuelle Werte lesen und behalten,
	// sonst setzte jedes Speichern der Zeiten die Datei-Spiegelung zurück.
	haSettingsMu.Lock()
	defer haSettingsMu.Unlock()
	cur, err := h.haCurrent(ctx)
	if err != nil {
		return "", err
	}
	s.MirrorOn, s.MirrorNextcloud, s.MirrorEvery, s.MirrorTrashDays = cur.Settings.MirrorOn, cur.Settings.MirrorNextcloud, cur.Settings.MirrorEvery, cur.Settings.MirrorTrashDays
	s.MirrorAlarmAfter, s.MirrorFinalMax, s.MirrorBWLimitKB = cur.Settings.MirrorAlarmAfter, cur.Settings.MirrorFinalMax, cur.Settings.MirrorBWLimitKB
	s.NCDataDir, s.NCAppDir = cur.Settings.NCDataDir, cur.Settings.NCAppDir
	targets := haParseAddrs(f.Get("gateway_targets"))
	if targets == nil {
		targets = []string{} // leer = keine Ziele (nil hieße „unverändert“)
	}
	if err := h.haDo(ctx, http.MethodPut, "/v1/settings", map[string]any{"settings": s, "gateway_targets": targets}, nil); err != nil {
		return "", err
	}
	return "Zeiten gespeichert", nil
}

// haRoute: Recht prüfen, Aktion ausführen, auf den Reiter zurück.
func (h *Handler) haRoute(do func(context.Context, url.Values) (string, error), action string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !h.vpnAdminGuard(w, r) {
			return
		}
		_ = r.ParseForm()
		msg, err := do(r.Context(), r.Form)
		ev := componentLog("ha").Info()
		if err != nil {
			ev = componentLog("ha").Warn().Err(err)
		}
		ev.Str("action", action).Str("user", getUser(r).ID).Msg("ausfallschutz-betriebsart")
		drRedirect(w, r, msg, err)
	}
}

// HASetupWeb: POST /admin/server-config/ha/setup (addrs) – Installation über den Update-Agenten.
func (h *Handler) HASetupWeb(w http.ResponseWriter, r *http.Request) {
	h.haRoute(h.haDoSetup, "setup")(w, r)
}

// HAJoinCodeWeb: POST /admin/server-config/ha/join-code (role=node|witness)
func (h *Handler) HAJoinCodeWeb(w http.ResponseWriter, r *http.Request) {
	h.haRoute(h.haDoJoinCode, "join-code")(w, r)
}

// HAMaintenanceWeb: POST /admin/server-config/ha/maintenance (on=1|0)
func (h *Handler) HAMaintenanceWeb(w http.ResponseWriter, r *http.Request) {
	h.haRoute(h.haDoMaintenance, "maintenance")(w, r)
}

// HACommandWeb: POST /admin/server-config/ha/command (cmd=swap|force_takeover, confirm)
func (h *Handler) HACommandWeb(w http.ResponseWriter, r *http.Request) {
	h.haRoute(h.haDoCommand, "command")(w, r)
}

// HACatchUpWeb: POST /admin/server-config/ha/catch-up – nur den
// zurückgebliebenen passiven Server auf den Stand des aktiven bringen. Recht
// wie „Update installieren“.
func (h *Handler) HACatchUpWeb(w http.ResponseWriter, r *http.Request) {
	if !h.vpnAdminGuard(w, r) {
		return
	}
	if !h.coreMay(r, permManageRoles) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	h.haRoute(h.haDoCatchUp, "catch-up")(w, r)
}

// haDoCatchUp: Den Commit bestimmt pdh-ha selbst (nicht das Formular).
func (h *Handler) haDoCatchUp(ctx context.Context, _ url.Values) (string, error) {
	var st haStatus
	if err := h.haDo(ctx, http.MethodGet, "/v1/status", nil, &st); err != nil {
		return "", err
	}
	if !commitIDRe.MatchString(st.CatchUp) {
		return "", errors.New("Es gibt nichts nachzuziehen")
	}
	in := map[string]any{"commit": st.CatchUp, "source": "knopf"}
	if err := h.haDo(ctx, http.MethodPost, "/v1/update/start", in, nil); err != nil {
		return "", err
	}
	return "Der Partner wird nachgezogen – dieser Server bleibt in Betrieb", nil
}

// HARemoveWeb: POST /admin/server-config/ha/remove (id, gone=1)
func (h *Handler) HARemoveWeb(w http.ResponseWriter, r *http.Request) {
	h.haRoute(h.haDoRemove, "remove")(w, r)
}

// HADivergedDeleteWeb: POST /admin/server-config/ha/diverged-delete (id, node, confirm=GEPRÜFT)
func (h *Handler) HADivergedDeleteWeb(w http.ResponseWriter, r *http.Request) {
	h.haRoute(h.haDoDivergedDelete, "diverged-delete")(w, r)
}

// HASettingsWeb: POST /admin/server-config/ha/settings
func (h *Handler) HASettingsWeb(w http.ResponseWriter, r *http.Request) {
	h.haRoute(h.haDoSettings, "settings")(w, r)
}

// HAJoinScriptWeb: GET /admin/server-config/ha/join-script – pdh-ha-join.sh
func (h *Handler) HAJoinScriptWeb(w http.ResponseWriter, r *http.Request) {
	if !h.vpnAdminGuard(w, r) {
		return
	}
	w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="pdh-ha-join.sh"`)
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(pdh.HAJoinScript))
}
