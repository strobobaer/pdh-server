package web

// Internetzugang (Server-Einstellungen → Reiter „Internetzugang“, nur neuer Rahmen): Stammzertifikat einer Firewall eintragen,
// „Verbindung prüfen“ und Freigabeliste für den Betreuer der Firewall. Alles ab Werk aus.
//
//	GET  /admin/server-config/internet           Karte neu zeichnen (alle 3 s, solange eine Änderung läuft)
//	POST /admin/server-config/internet/check     Datei prüfen, Fingerabdruck zeigen, Probe ohne Änderung
//	POST /admin/server-config/internet/apply     eintragen (eigenes Kennwort)
//	POST /admin/server-config/internet/remove    ein Zertifikat entfernen (eigenes Kennwort)
//	POST /admin/server-config/internet/confirm   Änderung behalten
//	POST /admin/server-config/internet/revert    Änderung sofort zurücknehmen
//	POST /admin/server-config/internet/probe     Verbindung prüfen
//	GET  /admin/server-config/internet/freigabe  Freigabeliste zum Drucken
//	POST /admin/server-config/internet/proxy-…   Proxy prüfen, eintragen, entfernen (internet_proxy.go)
//	POST /admin/server-config/internet/sync      anderen Server im Verbund angleichen (internet_cluster.go)
//
// Maßgeblich ist der Server (/etc/pdh/internet), nicht die Datenbank: Wer nur die Datenbank ändern kann, darf ihm kein
// Stammzertifikat unterschieben. Geschrieben wird allein vom Update-Agenten, der alles noch einmal selbst prüft
// (cmd/update-agent/internet.go). In app_settings stehen nur das letzte Prüfergebnis und Merker der Ablaufwarnung.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"pdh/internal/core/users"
	"pdh/internal/hostnet"
	"pdh/internal/inet"
)

const (
	permServerConfig = "system.server_config"
	inetURL          = "/admin/server-config/internet"
	inetTabURL       = "/admin/server-config?tab=internet"

	keyInetProbe  = "internet.last_probe"
	keyInetExpiry = "internet.expiry_told"
)

type inetAgentState struct {
	ID       string    `json:"id"`
	Phase    string    `json:"phase"`
	By       string    `json:"by"`
	Msg      string    `json:"msg"`
	Warn     string    `json:"warn"`
	Note     string    `json:"note"` // abgelehnter Auftrag nach der letzten Änderung
	NoteAt   time.Time `json:"note_at"`
	Docker   bool      `json:"docker"`
	Deadline time.Time `json:"deadline"`
	Changed  time.Time `json:"changed"`
}

type inetAptHost struct {
	Key  string `json:"key"`
	Host string `json:"host"`
	Port string `json:"port"`
}

type inetAgentStatus struct {
	Cluster   bool            `json:"cluster"`
	Docker    bool            `json:"docker"`
	HasDocker bool            `json:"has_docker"`
	Running   bool            `json:"running"`
	State     *inetAgentState `json:"state"`
	Certs     []inet.Cert     `json:"certs"`
	Apt       []inetAptHost   `json:"apt"`

	Proxy *inetProxyState  `json:"proxy"`
	Found []inetFoundProxy `json:"found"` // von Hand eingetragen
	Fixed []string         `json:"fixed"` // geht nie über den Proxy
	Draft *inetProxyDraft  `json:"draft"`

	HA    *inet.ClusterView `json:"ha"` // beide Server im Verbund
	HAErr string            `json:"ha_err"`
}

// inetRow: eine Zeile von „Verbindung prüfen“.
type inetRow struct {
	Host, Purpose string
	Kind, Icon    string // ok | warn | err
	Text, Next    string
	Issuer        string
	state         inet.State
}

// HostParts: Name an den Punkten geteilt; nur dort bricht er in einer schmalen Tabelle um.
func (r inetRow) HostParts() []string { return strings.SplitAfter(r.Host, ".") }

type inetCertRow struct {
	inet.Cert
	Until, Kind, Note string // Ablauf und Ampel
}

type inetPanel struct {
	Lang, Msg, Err string
	AgentErr       string
	St             inetAgentStatus
	Certs          []inetCertRow
	WhyNot         string // warum sich hier nichts eintragen lässt
	Applying, Wait bool
	Failed         bool // Rücknahme noch nicht fertig, der Server versucht es weiter
	Polling        bool
	Minutes        int // bis zur Rücknahme
	LastMsg        string
	LastKind       string
	Warn, Note     string

	Preview    []inetCertRow // geprüfte Datei vor dem Anwenden
	PreviewPEM string
	Trial      []inetRow

	Rows         []inetRow
	RowsAt       string
	Stale        bool // seit der letzten Prüfung wurden Zertifikate geändert
	NeedPass     bool
	RowsBad      int
	BrokenIssuer string // Firewall bricht auf, ihr Aussteller ist unbekannt

	Proxy inetProxyCard // internet_proxy.go
	HA    *inetHACard   // internet_cluster.go; nil = Einzelserver
	Plain bool          // Seite über http:// offen: kein Hochladen von Zertifikat und Schlüssel
}

func (h *Handler) inetMay(r *http.Request) bool {
	return h.canServerConfig(r) && h.hasPermEverywhere(r, permServerConfig)
}

func (h *Handler) inetAllowed(w http.ResponseWriter, r *http.Request) bool {
	if !h.inetMay(r) {
		http.Error(w, tr(h.requestLang(r), "Keine Berechtigung"), http.StatusForbidden)
		return false
	}
	return true
}

func (h *Handler) inetAgent(ctx context.Context) (inetAgentStatus, error) {
	var st inetAgentStatus
	err := h.netAgentCall(ctx, 8*time.Second, http.MethodGet, "/v1/internet/status", nil, &st)
	return st, err
}

// ── Ziele ───────────────────────────────────────────────────

// inetFeatures: was auf diesem Server eingeschaltet ist. Nur dafür nennt das Blatt Ziele – eine Firewall soll nicht mehr
// öffnen als nötig.
func (h *Handler) inetFeatures(ctx context.Context, st inetAgentStatus) map[inet.Feature]bool {
	env := func(k string) bool { return strings.TrimSpace(os.Getenv(k)) != "" }
	has := func(q string) bool {
		var ok bool
		return h.db != nil && h.db.QueryRow(ctx, `SELECT EXISTS(`+q+`)`).Scan(&ok) == nil && ok
	}
	return map[inet.Feature]bool{
		inet.Always:     true,
		inet.Docker:     st.HasDocker || st.Docker,
		inet.Nextcloud:  env("PDH_NEXTCLOUD_BASEURL"),
		inet.ESPHome:    has(`SELECT 1 FROM esppdh_devices`),
		inet.Microsoft:  env("PDH_MICROSOFT_CLIENT_ID"),
		inet.Claude:     env("PDH_COPILOT_ANTHROPICKEY"),
		inet.Telegram:   has(`SELECT 1 FROM messenger_channels WHERE kind = 'telegram' AND enabled`),
		inet.DeepL:      env("PDH_DEEPL_KEY"),
		inet.Cloudflare: env("PDH_CLOUDFLARE_API_TOKEN"),
		inet.Tunnel:     env("PDH_CLOUDFLARE_TUNNEL_TOKEN") || env("PDH_CLOUDFLARE_HOSTNAME"),
		inet.Warp:       h.warpActive(ctx),
		inet.ACME:       has(`SELECT 1 FROM le_certs`),
		inet.Tailscale:  inetHasInterface("tailscale"),
		inet.Push:       has(`SELECT 1 FROM push_subscriptions`),
		inet.MailSMTP:   env("PDH_SMTP_HOST") && os.Getenv("PDH_MAIL_TRANSPORT") != "graph",
		inet.Laws:       h.db != nil && h.legalAutoOn(ctx),
		inet.Vault:      has(`SELECT 1 FROM app_settings WHERE key = 'vault.config' AND value <> ''`),
		inet.Ollama:     os.Getenv("PDH_COPILOT_BACKEND") == "ollama",
		inet.MQTT:       has(`SELECT 1 FROM import_export_connections WHERE kind = 'mqtt' AND enabled AND COALESCE(config->>'broker_mode','') <> 'integrated'`),
	}
}

func inetHasInterface(prefix string) bool {
	ifs, _ := net.Interfaces()
	return slices.ContainsFunc(ifs, func(i net.Interface) bool { return strings.HasPrefix(i.Name, prefix) })
}

// inetTargets: die Ziele der eingeschalteten Funktionen (all = alle) samt den Paketservern des Betriebssystems.
func (h *Handler) inetTargets(ctx context.Context, st inetAgentStatus, all bool) []inet.Target {
	on := h.inetFeatures(ctx, st)
	var out []inet.Target
	for _, a := range st.Apt {
		out = append(out, inet.Target{Key: a.Key, Host: a.Host, Port: a.Port, Purpose: "Betriebssystem-Updates", Probe: a.Key, Must: true})
	}
	for _, t := range inet.Targets() {
		if all || on[t.Feature] {
			out = append(out, t)
		}
	}
	// die Pflichtziele zuerst, die ohne Proxy zuletzt
	slices.SortStableFunc(out, func(a, b inet.Target) int { return inetOrder(a) - inetOrder(b) })
	return out
}

func inetOrder(t inet.Target) int {
	switch {
	case t.Direct:
		return 3
	case t.Purpose == "PDH-Updates":
		return 0
	case strings.HasPrefix(t.Key, "apt:"):
		return 1
	}
	return 2
}

// inetExplain: Einstufung in Worten samt nächstem Schritt.
func inetExplain(lang string, r inet.Result) (kind, icon, text, next string) {
	l := func(k, i, t, n string) (string, string, string, string) { return k, i, t, n }
	switch r.State {
	case inet.StateOK:
		return l("ok", "ti-circle-check", tr(lang, "In Ordnung"), "")
	case inet.StateBrokenOK:
		return l("warn", "ti-eye", tr(lang, "Erreichbar, aber die Firewall bricht die Verbindung auf"),
			tr(lang, "Sie kann alles mitlesen, auch Kennwörter und Updates. Bitte den Betreuer, dieses Ziel auszunehmen (Freigabeliste)."))
	case inet.StateBroken:
		return l("err", "ti-shield-x", tr(lang, "Aussteller unbekannt – vermutlich bricht die Firewall die Verbindung auf"),
			tr(lang, "Bitte den Betreuer, dieses Ziel auszunehmen, oder das Stammzertifikat der Firewall eintragen."))
	case inet.StateDNS:
		return l("err", "ti-world-off", tr(lang, "Der Name wird nicht aufgelöst"), tr(lang, "DNS-Server unter „Netzwerk“ prüfen: Er muss Internetnamen kennen."))
	case inet.StateInside:
		return l("err", "ti-home-question", tr(lang, "Das Ziel steht im eigenen Netz und geht nicht über den Proxy"), tr(lang, "Den Namen beim Proxy unter „Ausnahmen“ eintragen."))
	case inet.StateProxyDown:
		return l("err", "ti-plug-off", tr(lang, "Der Proxy ist nicht erreichbar"), tr(lang, "Proxy-Adresse am Server und den Proxy selbst prüfen."))
	case inet.StateProxyAuth:
		return l("err", "ti-lock", tr(lang, "Der Proxy verlangt eine Anmeldung (407)"), tr(lang, "Benutzer und Kennwort beim Proxy eintragen oder prüfen. Beides nennt der Betreuer."))
	case inet.StateProxyKind:
		return l("err", "ti-lock", tr(lang, "Der Proxy verlangt eine Anmeldeart, die das PDH nicht kann"), tr(lang, "Den Betreuer um die Anmeldeart „Basic“ bitten oder darum, den Server an seiner Adresse zu erkennen."))
	case inet.StateProxyDeny:
		return l("err", "ti-ban", tr(lang, "Der Proxy lehnt das Ziel ab"), tr(lang, "Freigabe beim Betreuer anfordern (Freigabeliste)."))
	case inet.StateProxyTrust:
		return l("err", "ti-shield-x", tr(lang, "Der Server vertraut dem Zertifikat des Proxys nicht"), tr(lang, "Das Stammzertifikat dazu zuerst oben unter „Stammzertifikate der Firewall“ eintragen. Es kommt vom Betreuer. Stimmt der Name in der Proxy-Adresse?"))
	case inet.StateProxyNeed:
		return l("err", "ti-id-badge-2", tr(lang, "Der Proxy verlangt ein eigenes Zertifikat"), tr(lang, "Beim Proxy unter „Eigenes Zertifikat“ die Datei des Betreuers wählen."))
	case inet.StateProxyCert:
		return l("err", "ti-id-badge-2", tr(lang, "Der Proxy nimmt das eigene Zertifikat offenbar nicht an"), tr(lang, "Den Betreuer fragen: Ist es für diesen Server ausgestellt, noch gültig und am Proxy zugelassen? Passt die Art des Schlüssels?"))
	case inet.StateProxyDate:
		return l("err", "ti-calendar-x", tr(lang, "Das Zertifikat des Proxys gilt gerade nicht"), tr(lang, "Uhrzeit und Datum des Servers prüfen. Stimmen sie, ist das Zertifikat des Proxys abgelaufen: Der Betreuer muss es erneuern."))
	case inet.StateCertDate:
		return l("err", "ti-calendar-x", tr(lang, "Das Zertifikat des Ziels gilt gerade nicht"), tr(lang, "Uhrzeit und Datum des Servers prüfen."))
	case inet.StateCertOther:
		return l("err", "ti-certificate-off", tr(lang, "Unter dieser Adresse antwortet jemand anderes"), tr(lang, "Oft ist das eine Sperrseite der Firewall. Freigabe beim Betreuer anfordern."))
	case inet.StateDenied:
		return l("warn", "ti-ban", tr(lang, "Die Antwort heißt „Zugriff verweigert“ – das kann eine Sperrseite der Firewall sein"), tr(lang, "Scheitern Betriebssystem-Updates, die Freigabe beim Betreuer anfordern (Freigabeliste)."))
	case inet.StateNotTested:
		return l("warn", "ti-clock-x", tr(lang, "Nicht geprüft, die Zeit reichte nicht"), tr(lang, "Bitte noch einmal prüfen."))
	}
	return l("err", "ti-circle-x", tr(lang, "Nicht erreichbar"), tr(lang, "Vermutlich gesperrt. Freigabe beim Betreuer anfordern (Freigabeliste)."))
}

// inetRows: Ergebnisse in fester Reihenfolge, an beiden Servern eines Verbunds gleich: wie in der Zielliste (inetOrder), die
// Paketserver nach Namen – ihre Quellenlisten sind je Server anders sortiert.
func inetRows(lang string, targets []inet.Target, res []inet.Result) []inetRow {
	by := map[string]inet.Result{}
	for _, r := range res {
		by[r.Key] = r
	}
	list := slices.Clone(targets)
	slices.SortStableFunc(list, func(a, b inet.Target) int {
		if inetOrder(a) != inetOrder(b) || !strings.HasPrefix(a.Key, "apt:") {
			return inetOrder(a) - inetOrder(b)
		}
		return strings.Compare(a.Key, b.Key)
	})
	var out []inetRow
	for _, t := range list {
		r, ok := by[t.Key]
		if !ok {
			continue
		}
		row := inetRow{Host: t.Host, Purpose: tr(lang, t.Purpose), state: r.State}
		row.Kind, row.Icon, row.Text, row.Next = inetExplain(lang, r)
		if r.State == inet.StateBroken || r.State == inet.StateBrokenOK {
			row.Issuer = r.Issuer
		}
		out = append(out, row)
	}
	return out
}

// inetProbeRun fragt den Agenten; pem = probeweise zusätzlich vertrauen. Im Verbund prüft gleichzeitig der andere Server.
func (h *Handler) inetProbeRun(ctx context.Context, st inetAgentStatus, pem string) ([]inet.Result, *inet.PeerProbe, error) {
	keys := []string{}
	for _, t := range h.inetTargets(ctx, st, false) {
		if t.Probe != "" {
			keys = append(keys, t.Key)
		}
	}
	var res struct {
		Results []inet.Result   `json:"results"`
		Peer    *inet.PeerProbe `json:"peer"`
	}
	err := h.netAgentCall(ctx, 55*time.Second, http.MethodPost, "/v1/internet/probe", map[string]any{"keys": keys, "pem": pem}, &res)
	return res.Results, res.Peer, err
}

type inetLastProbe struct {
	At    time.Time     `json:"at"`
	Certs string        `json:"certs,omitempty"` // eingetragene Zertifikate bei der Prüfung
	Proxy string        `json:"proxy,omitempty"` // Kennung der Proxy-Angaben bei der Prüfung
	Rows  []inet.Result `json:"rows"`

	Server string          `json:"server,omitempty"`  // im Verbund: von welchem Server aus geprüft
	Peer   *inet.PeerProbe `json:"peer,omitempty"`    // was der andere Server erreicht
	PeerAt string          `json:"peer_at,omitempty"` // Kennung seines Stands bei der Prüfung
}

func inetCertKey(st inetAgentStatus) string {
	var out []string
	for _, c := range st.Certs {
		out = append(out, c.Fingerprint)
	}
	slices.Sort(out)
	return strings.Join(out, ",")
}

// stale: Nach der Prüfung wurden Zertifikate oder Proxy geändert – das alte Ergebnis sagt nichts mehr.
func (p inetLastProbe) stale(st inetAgentStatus) bool {
	return !p.At.IsZero() && (p.Certs != inetCertKey(st) || p.Proxy != inetProxyKey(st) || st.HA != nil && p.Server != st.HA.SelfID)
}

func (h *Handler) inetLast(ctx context.Context) (p inetLastProbe) {
	raw := ""
	if h.inetLastHook != nil {
		raw = h.inetLastHook()
	} else {
		raw = h.certSetting(ctx, keyInetProbe)
	}
	_ = json.Unmarshal([]byte(raw), &p)
	return p
}

// ── Karte ───────────────────────────────────────────────────

func inetCertRows(lang string, certs []inet.Cert, now time.Time) []inetCertRow {
	var out []inetCertRow
	for _, c := range certs {
		row := inetCertRow{Cert: c, Until: c.NotAfter.Local().Format("02.01.2006"), Kind: "ok"}
		switch days := int(c.NotAfter.Sub(now).Hours() / 24); {
		case !now.Before(c.NotAfter):
			row.Kind, row.Note = "err", tr(lang, "abgelaufen")
		case days < 2:
			row.Kind, row.Note = "err", tr(lang, "läuft heute oder morgen ab")
		case days <= 7:
			row.Kind, row.Note = "err", tr(lang, "läuft in %d Tagen ab", days)
		case days <= 60:
			row.Kind, row.Note = "warn", tr(lang, "läuft in %d Tagen ab", days)
		}
		out = append(out, row)
	}
	return out
}

func (h *Handler) inetPanelFor(ctx context.Context, r *http.Request) *inetPanel {
	lang, now := h.requestLang(r), time.Now()
	p := &inetPanel{Lang: lang, NeedPass: !h.freshLogin(r, getUser(r)), Plain: !requestIsHTTPS(r)}
	st, err := h.inetAgent(ctx)
	if err != nil {
		p.AgentErr = inetAgentText(lang, trErr(lang, err))
	}
	p.St = st
	p.Certs = inetCertRows(lang, st.Certs, now)
	switch {
	case err != nil:
		p.WhyNot = p.AgentErr
	case st.Docker:
		p.WhyNot = tr(lang, "Im Docker-Testsystem lassen sich weder Zertifikate noch ein Proxy eintragen. „Verbindung prüfen“ und die Freigabeliste gehen.")
	case st.Cluster:
		p.WhyNot = inetClusterWhyNot(lang, st)
	}
	if s := st.State; s != nil {
		p.Failed = s.Phase == "restore_failed"
		p.Applying = !p.Failed && (st.Running || s.Phase == "applying")
		p.Wait = s.Phase == "wait" && !st.Running
		p.Warn = inetAgentText(lang, s.Warn)
		if p.Wait {
			p.Minutes = max(1, int(s.Deadline.Sub(now).Minutes()+0.99))
		}
		switch s.Phase {
		case "restored":
			p.LastKind, p.LastMsg = "warn", inetAgentText(lang, s.Msg)+" "+tr(lang, "Der vorige Stand gilt wieder.")
		case "restore_failed":
			p.LastKind, p.LastMsg = "err", inetAgentText(lang, s.Msg)
		}
		if p.LastMsg != "" && !s.Changed.IsZero() {
			p.LastMsg = s.Changed.Local().Format("02.01.2006 15:04") + ": " + p.LastMsg
		}
		if s.Note != "" {
			p.Note = s.NoteAt.Local().Format("02.01.2006 15:04") + ": " + inetAgentText(lang, s.Note)
		}
	} else {
		p.Applying = st.Running
	}
	p.Polling = p.Applying || p.Wait || p.Failed
	p.cluster()
	p.Proxy = inetProxyCardFor(lang, st)
	last := h.inetLast(ctx)
	if p.Stale = err == nil && last.stale(st); p.Stale {
		last = inetLastProbe{}
	}
	targets := h.inetTargets(ctx, st, true)
	p.Rows = inetRows(lang, targets, last.Rows)
	if p.HA != nil && last.PeerAt == inetPeerKey(st) {
		p.HA.probe(lang, targets, last.Peer)
	}
	if !last.At.IsZero() {
		p.RowsAt = last.At.Local().Format("02.01.2006 15:04")
	}
	p.sum()
	return p
}

func (p *inetPanel) sum() {
	p.RowsBad, p.BrokenIssuer = 0, ""
	for _, r := range p.Rows {
		if r.Kind == "err" {
			p.RowsBad++
		}
		if r.state == inet.StateBroken && p.BrokenIssuer == "" {
			p.BrokenIssuer = r.Issuer
		}
	}
}

func (h *Handler) inetRender(w http.ResponseWriter, p *inetPanel, err error) {
	if err != nil {
		p.Err = inetAgentText(p.Lang, trErr(p.Lang, err))
		setFieldHead(w, p.Lang, inField(errField(err), errors.New(p.Err)))
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	writePanel(w, func(b io.Writer) error {
		tm, e := h.tmpl.Clone()
		if e != nil {
			return e
		}
		return bindLang(tm, p.Lang).ExecuteTemplate(b, "internet-panel", p)
	}, func(error) string {
		return `<div id="internet-panel" class="card">` + esc(tr(p.Lang, "Die Karte ließ sich nicht anzeigen. Bitte die Seite neu laden.")) + `</div>`
	})
}

// InternetPanelWeb: GET – Karte neu zeichnen.
func (h *Handler) InternetPanelWeb(w http.ResponseWriter, r *http.Request) {
	if h.inetAllowed(w, r) {
		p := h.inetPanelFor(r.Context(), r)
		h.inetProxySuggest(r.Context(), p)
		h.inetRender(w, p, nil)
	}
}

// inetTextErr: Sätze aus internal/inet mit ihren Platzhaltern übersetzbar machen.
func inetTextErr(err error) error {
	var t *inet.TextError
	if errors.As(err, &t) {
		return trErrorf(t.Text, t.Args...)
	}
	return err
}

// inetUpload: Datei oder eingefügter Text.
func inetUpload(w http.ResponseWriter, r *http.Request) ([]inet.Cert, error) {
	r.Body = http.MaxBytesReader(w, r.Body, 2*inet.MaxCertFile+64<<10)
	if err := r.ParseMultipartForm(1 << 20); err != nil && !errors.Is(err, http.ErrNotMultipart) {
		return nil, inField("file", trErrorf("Die Datei ist zu groß für ein Stammzertifikat (höchstens 256 KB)."))
	}
	raw, field := []byte(r.FormValue("pem")), "pem"
	if f, _, err := r.FormFile("file"); err == nil {
		defer f.Close()
		if b, err := io.ReadAll(io.LimitReader(f, inet.MaxCertFile+1)); err == nil && len(b) > 0 {
			raw, field = b, "file"
		}
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return nil, inField("file", trErrorf("Bitte eine Zertifikatsdatei wählen oder den Text einfügen."))
	}
	certs, err := inet.ParseCerts(raw, time.Now())
	if err != nil {
		return nil, inField(field, inetTextErr(err))
	}
	return certs, nil
}

func (p *inetPanel) preview(certs []inet.Cert) {
	p.Preview = inetCertRows(p.Lang, certs, time.Now())
	var b strings.Builder
	for _, c := range certs {
		b.WriteString(c.PEM)
	}
	p.PreviewPEM = b.String()
}

// InternetCheckWeb: POST /check – prüft die Datei und probiert sie am Server aus, ohne etwas zu ändern.
func (h *Handler) InternetCheckWeb(w http.ResponseWriter, r *http.Request) {
	if !h.inetAllowed(w, r) {
		return
	}
	certs, err := inetUpload(w, r)
	p := h.inetPanelFor(r.Context(), r)
	if err == nil && p.WhyNot != "" {
		err = errors.New(p.WhyNot)
	}
	if err != nil {
		h.inetRender(w, p, err)
		return
	}
	p.preview(certs)
	res, peer, err := h.inetProbeRun(r.Context(), p.St, p.PreviewPEM)
	if err != nil {
		h.inetRender(w, p, err)
		return
	}
	targets := h.inetTargets(r.Context(), p.St, true)
	p.Trial = inetRows(p.Lang, targets, res)
	p.HA.trial(p.Lang, targets, peer)
	h.inetRender(w, p, nil)
}

func (h *Handler) inetChange(w http.ResponseWriter, r *http.Request, p *inetPanel, body map[string]any, tell string) {
	u := getUser(r)
	body["docker"] = r.FormValue("docker") == "1"
	body["by"] = ssoActorName(u)
	body["nextcloud"] = h.ncDir(r.Context())
	// Die Nachricht geht vor dem Auftrag hinaus: Er startet das PDH neu. Auch wenn die Seite inzwischen zu ist, läuft er zu Ende.
	if p.HA != nil {
		tell += " Das gilt für beide Server im Verbund."
	}
	h.inetTell(r.Context(), tell+inetTellEnd)
	if err := h.netAgentCall(context.WithoutCancel(r.Context()), 40*time.Second, http.MethodPost, "/v1/internet/apply", body, nil); err != nil {
		if netAgentOutcomeUnknown(err) || errors.Is(err, context.DeadlineExceeded) {
			// Der Agent startet dabei selbst neu: Der Stand auf der Karte entscheidet, nicht die fehlende Antwort.
			err = trErrorf("Der Server hat nicht geantwortet. Bitte gleich die Seite neu laden und den Stand ansehen, bevor du es noch einmal versuchst.")
		} else {
			h.inetTell(r.Context(), "Internetzugang: Der Auftrag von "+ssoActorName(u)+" wurde nicht ausgeführt. Es wurde nichts geändert.")
		}
		h.inetRender(w, p, err)
		return
	}
	componentLog("internetzugang").Info().Str("von", u.ID).Str("aktion", body["action"].(string)).Any("fingerabdruck", body["fingerprints"]).Bool("docker", body["docker"].(bool)).Msg("änderung gestartet")
	q := h.inetPanelFor(r.Context(), r)
	q.started()
	h.inetRender(w, q, nil)
}

// inetChangeText: Meldung an alle Administratoren. Ein Stammzertifikat betrifft den ganzen Server, deshalb erfährt jede
// Änderung mehr als eine Person.
func inetChangeText(add bool, by string, known []inetCertRow, fps []string) string {
	var names []string
	for _, fp := range fps {
		name := ""
		if i := slices.IndexFunc(known, func(c inetCertRow) bool { return c.Fingerprint == fp }); i >= 0 {
			name = "„" + known[i].Name + "“, "
		}
		names = append(names, name+"Fingerabdruck "+inet.PrettyFingerprint(fp))
	}
	what := "entfernt ein Stammzertifikat vom Server"
	if add {
		what = "trägt am Server ein Stammzertifikat ein"
	}
	return "Internetzugang: " + by + " " + what + " (" + strings.Join(names, "; ") + ")."
}

const inetTellEnd = " Ohne Bestätigung gilt nach 5 Minuten wieder der alte Stand. Weißt du davon nichts, bitte gleich nachfragen und unter Server-Einstellungen › Internetzugang nachsehen."

// inetTell: Das PDH startet gleich neu – die Meldung geht vorher hinaus und hängt nicht an der Anfrage.
func (h *Handler) inetTell(ctx context.Context, text string) {
	if h.inetTellHook != nil {
		h.inetTellHook(text)
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	defer cancel()
	h.notifyAdmins(ctx, text)
}

// InternetApplyWeb: POST /apply – fp = verglichene Fingerabdrücke, ok = Häkchen „stimmt überein“, reauth_password.
func (h *Handler) InternetApplyWeb(w http.ResponseWriter, r *http.Request) {
	if !h.inetAllowed(w, r) {
		return
	}
	certs, err := inetUpload(w, r)
	p := h.inetPanelFor(r.Context(), r)
	if err == nil {
		p.preview(certs)
		switch {
		case p.WhyNot != "":
			err = errors.New(p.WhyNot)
		case r.FormValue("ok") != "1":
			err = inField("ok", trErrorf("Bitte erst den Fingerabdruck mit der Angabe des Betreuers vergleichen und das Häkchen setzen."))
		case !h.netReauth(r, getUser(r)):
			err = inField("reauth_password", trErrorf("Bitte gib zur Bestätigung dein richtiges Kennwort ein."))
		}
	}
	if err != nil {
		h.inetRender(w, p, err)
		return
	}
	h.inetChange(w, r, p, map[string]any{"action": "add", "pem": p.PreviewPEM, "fingerprints": r.Form["fp"]},
		inetChangeText(true, ssoActorName(getUser(r)), p.Preview, r.Form["fp"]))
}

// InternetRemoveWeb: POST /remove – fp = Fingerabdruck.
func (h *Handler) InternetRemoveWeb(w http.ResponseWriter, r *http.Request) {
	if !h.inetAllowed(w, r) {
		return
	}
	p := h.inetPanelFor(r.Context(), r)
	switch {
	case p.WhyNot != "":
		h.inetRender(w, p, errors.New(p.WhyNot))
	case !h.netReauth(r, getUser(r)):
		h.inetRender(w, p, inField("reauth_password", trErrorf("Bitte gib zur Bestätigung dein richtiges Kennwort ein.")))
	default:
		fps := []string{r.FormValue("fp")}
		h.inetChange(w, r, p, map[string]any{"action": "remove", "fingerprints": fps}, inetChangeText(false, ssoActorName(getUser(r)), p.Certs, fps))
	}
}

// InternetConfirmWeb: POST /confirm – Änderung behalten.
func (h *Handler) InternetConfirmWeb(w http.ResponseWriter, r *http.Request) {
	if !h.inetAllowed(w, r) {
		return
	}
	u := getUser(r)
	err := h.netAgentCall(context.WithoutCancel(r.Context()), 45*time.Second, http.MethodPost, "/v1/internet/confirm", map[string]any{"id": r.FormValue("id"), "by": ssoActorName(u)}, nil)
	p := h.inetPanelFor(r.Context(), r)
	if err == nil {
		componentLog("internetzugang").Info().Str("von", u.ID).Msg("änderung bestätigt")
		p.Msg = tr(p.Lang, "Bestätigt. Die Änderung bleibt.")
	}
	h.inetRender(w, p, err)
}

// InternetRevertWeb: POST /revert – sofort zurück.
func (h *Handler) InternetRevertWeb(w http.ResponseWriter, r *http.Request) {
	if !h.inetAllowed(w, r) {
		return
	}
	u := getUser(r)
	err := h.netAgentCall(context.WithoutCancel(r.Context()), 30*time.Second, http.MethodPost, "/v1/internet/revert", map[string]any{"id": r.FormValue("id"), "by": ssoActorName(u)}, nil)
	p := h.inetPanelFor(r.Context(), r)
	if err == nil {
		componentLog("internetzugang").Info().Str("von", u.ID).Msg("änderung zurückgenommen")
		p.started()
	}
	h.inetRender(w, p, err)
}

// InternetProbeWeb: POST /probe – „Verbindung prüfen“; ändert nichts am Server.
func (h *Handler) InternetProbeWeb(w http.ResponseWriter, r *http.Request) {
	if !h.inetAllowed(w, r) {
		return
	}
	ctx := r.Context()
	p := h.inetPanelFor(ctx, r)
	res, peer, err := h.inetProbeRun(ctx, p.St, "")
	if err != nil {
		h.inetRender(w, p, err)
		return
	}
	now := time.Now()
	targets := h.inetTargets(ctx, p.St, true)
	p.Rows, p.RowsAt = inetRows(p.Lang, targets, res), now.Format("02.01.2006 15:04")
	p.HA.probe(p.Lang, targets, peer)
	p.Stale = false
	p.sum()
	done := inetLastProbe{At: now.UTC(), Certs: inetCertKey(p.St), Proxy: inetProxyKey(p.St), Rows: res, Peer: peer, PeerAt: inetPeerKey(p.St)}
	if p.St.HA != nil {
		done.Server = p.St.HA.SelfID
	}
	if raw, err := json.Marshal(done); err == nil && h.db != nil {
		if err := h.certPutSetting(ctx, keyInetProbe, string(raw)); err != nil {
			componentLog("internetzugang").Warn().Err(err).Msg("prüfergebnis merken")
		}
	}
	h.inetRender(w, p, nil)
}

// ── Freigabeliste ───────────────────────────────────────────

type inetSheetRow struct {
	Purpose, Port string
	Hosts         []string
}

type inetSheetServer struct{ Name, Addr string }

// inetSheetServers: Nach einem Rollentausch geht der andere Server ins Internet – die Firewall muss beide kennen.
func inetSheetServers(self inetSheetServer, peers []haNode) []inetSheetServer {
	out := []inetSheetServer{self}
	for _, n := range peers {
		addrs := peerPathAddrs(n, &hostnet.Summary{Addr: self.Addr})
		if a := netHost(n.Net); a != "" && !slices.Contains(addrs, a) {
			addrs = append([]string{a}, addrs...)
		}
		out = append(out, inetSheetServer{n.ID, strings.Join(addrs, ", ")})
	}
	return out
}

type inetSheet struct {
	Print             printView
	Switch            string // dieselbe Liste mit bzw. ohne die ausgeschalteten Funktionen
	Lang, Printed, By string
	Servers           []inetSheetServer // dieser Server, im Verbund auch der andere
	PeerMissing       bool              // Verbund, aber der andere Server oder seine Adresse ist gerade nicht bekannt
	Rows, Direct      []inetSheetRow
	All               bool
	AptMissing        bool // der Update-Agent war nicht erreichbar: Paketserver fehlen
}

func inetSheetRows(lang string, targets []inet.Target, direct bool) []inetSheetRow {
	var out []inetSheetRow
	for _, t := range targets {
		if t.Direct != direct {
			continue
		}
		purpose, host := tr(lang, t.Purpose), t.Host
		if direct && !strings.Contains(host, ".") {
			host = tr(lang, host) // „eigener Mailserver“
		}
		if n := len(out); n > 0 && out[n-1].Purpose == purpose && out[n-1].Port == t.Port {
			out[n-1].Hosts = append(out[n-1].Hosts, host)
			continue
		}
		out = append(out, inetSheetRow{purpose, t.Port, []string{host}})
	}
	return out
}

// inetOwnAddr: die Adresse, mit der dieser Server ins Internet geht (es wird kein Paket gesendet).
func inetOwnAddr() string {
	c, err := net.Dial("udp", "192.0.2.1:9")
	if err != nil {
		return ""
	}
	defer c.Close()
	a, _ := c.LocalAddr().(*net.UDPAddr)
	if a == nil {
		return ""
	}
	return a.IP.String()
}

// InternetSheetPage: GET /freigabe[?alle=1] – Blatt für den Betreuer der Firewall.
func (h *Handler) InternetSheetPage(w http.ResponseWriter, r *http.Request) {
	if !h.inetAllowed(w, r) {
		return
	}
	ctx, lang := r.Context(), h.requestLang(r)
	st, err := h.inetAgent(ctx)
	host, _ := os.Hostname()
	d := inetSheet{Print: h.orientedPrintView(r), Lang: lang, Printed: time.Now().Format("02.01.2006 15:04"), By: ssoActorName(getUser(r)), Servers: inetSheetServers(inetSheetServer{host, inetOwnAddr()}, h.haPeerServers(ctx)),
		All: r.URL.Query().Get("alle") == "1", AptMissing: err != nil}
	d.PeerMissing = st.Cluster && (len(d.Servers) == 1 || slices.ContainsFunc(d.Servers[1:], func(s inetSheetServer) bool { return s.Addr == "" }))
	q := url.Values{printBackParam: {d.Print.Back}} // „Abbrechen“ führt auch nach dem Umschalten zurück
	if !d.All {
		q.Set("alle", "1")
	}
	d.Switch = "?" + q.Encode()
	list := h.inetTargets(ctx, st, d.All)
	d.Rows, d.Direct = inetSheetRows(lang, list, false), inetSheetRows(lang, list, true)
	var b bytes.Buffer
	t, err := h.tmpl.Clone()
	if err == nil {
		_, err = parsePages(t, "internet_print.gohtml")
	}
	if err == nil {
		err = bindLang(t, lang).ExecuteTemplate(&b, "internet-print", d)
	}
	if err != nil {
		componentLog("internetzugang").Error().Err(err).Msg("freigabeliste")
		http.Error(w, tr(lang, "Die Freigabeliste ließ sich nicht erzeugen."), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = b.WriteTo(w)
}

// ── Ablaufwarnung ───────────────────────────────────────────

// inetExpiryStage: Stufe der Warnung (60, 30, 7 Tage, „ab“ = abgelaufen), leer = noch keine.
func inetExpiryStage(notAfter, now time.Time) string {
	switch left := notAfter.Sub(now); {
	case left <= 0:
		return "ab"
	case left <= 7*24*time.Hour:
		return "7"
	case left <= 30*24*time.Hour:
		return "30"
	case left <= 60*24*time.Hour:
		return "60"
	}
	return ""
}

// inetExpiryRun: Je Zertifikat und Stufe genau eine Meldung. told = schon gemeldet (Fingerabdruck → Stufe); zurück kommt der
// neue Merker – entfernte Zertifikate fallen heraus.
func inetExpiryRun(certs []inet.Cert, told map[string]string, now time.Time, send func(c inet.Cert, stage string)) map[string]string {
	out := map[string]string{}
	for _, c := range certs {
		stage := inetExpiryStage(c.NotAfter, now)
		if stage == "" {
			continue
		}
		if told[c.Fingerprint] != stage {
			send(c, stage)
		}
		out[c.Fingerprint] = stage
	}
	return out
}

// StartInternetWatch: täglich nachsehen, ob ein eingetragenes Stammzertifikat bald abläuft. Ohne Zertifikate tut der Lauf nichts.
func (h *Handler) StartInternetWatch(ctx context.Context) {
	if h.db == nil {
		return
	}
	go certSchedule(ctx, certTimes{first: 4 * time.Minute, every: 24 * time.Hour, afterRole: 2 * time.Minute, poll: 30 * time.Second},
		func() bool { return h.Mirror().On },
		func() bool {
			if h.maintSkip("internetzugang") {
				return false
			}
			runCtx, cancel := context.WithTimeout(ctx, time.Minute)
			defer cancel()
			h.inetExpiryDaily(runCtx, time.Now())
			return true
		})
}

func (h *Handler) inetExpiryDaily(ctx context.Context, now time.Time) {
	if !h.driveAgentConfigured() && h.netAgentHook == nil {
		return
	}
	st, err := h.inetAgent(ctx)
	if err != nil {
		return // ohne Antwort kein Urteil; morgen wieder
	}
	raw := h.certSetting(ctx, keyInetExpiry)
	told := map[string]string{}
	_ = json.Unmarshal([]byte(raw), &told)
	all, own := st.Certs, ""
	if p := st.Proxy; p != nil && p.Cert != nil && !p.Cert.NotAfter.IsZero() {
		all, own = append(slices.Clone(all), *p.Cert), p.Cert.Fingerprint
	}
	next := inetExpiryRun(all, told, now, func(c inet.Cert, stage string) {
		if c.Fingerprint == own {
			h.notifyAdmins(ctx, inetIdentExpiry(c, stage))
			componentLog("internetzugang").Warn().Str("fingerabdruck", c.Fingerprint).Str("stufe", stage).Time("gueltig_bis", c.NotAfter).Msg("eigenes zertifikat läuft ab")
			return
		}
		day := c.NotAfter.Local().Format("02.01.2006")
		text := "Internetzugang: Das Stammzertifikat „" + c.Name + "“ läuft am " + day + " ab. Bitte beim Betreuer der Firewall das neue anfordern und unter Server-Einstellungen › Internetzugang eintragen. Beide gelten nebeneinander."
		if stage == "ab" {
			text = "Internetzugang: Das Stammzertifikat „" + c.Name + "“ ist seit " + day + " abgelaufen. Bricht die Firewall Verbindungen auf, scheitern jetzt Updates und Dienste im Internet. Bitte das neue unter Server-Einstellungen › Internetzugang eintragen."
		}
		h.notifyAdmins(ctx, text)
		componentLog("internetzugang").Warn().Str("fingerabdruck", c.Fingerprint).Str("stufe", stage).Time("gueltig_bis", c.NotAfter).Msg("stammzertifikat läuft ab")
	})
	b, _ := json.Marshal(next)
	if s := string(b); s != raw && !(raw == "" && len(next) == 0) {
		if err := h.certPutSetting(ctx, keyInetExpiry, s); err != nil {
			componentLog("internetzugang").Warn().Err(err).Msg("ablaufwarnung merken")
		}
	}
}

// ── Widget ──────────────────────────────────────────────────

// loadInternetWidget: Stand der Zertifikate und des Proxys, wartende Änderung und letzte Prüfung – nur für Personen, die die Seite sehen.
func loadInternetWidget(h *Handler, ctx context.Context, uid string, _ WidgetInstance, can func(string) bool) (any, error) {
	u, ok := ctx.Value("user").(*users.User)
	r := (&http.Request{}).WithContext(ctx)
	if !ok || u == nil || u.ID != uid || (can != nil && !can(permServerConfig)) || !h.inetMay(r) {
		return serverAccessData{}, nil
	}
	lang := ctxLang(ctx)
	d := serverAccessData{URL: inetTabURL}
	add := func(kind, icon, text string) { d.Lines = append(d.Lines, sshLine{kind, icon, text}) }
	st, err := h.inetAgent(ctx)
	if err != nil {
		add("info", "ti-plug-off", trErr(lang, err))
	}
	if s := st.State; s != nil {
		switch s.Phase {
		case "wait":
			add("warn", "ti-clock-pause", tr(lang, "Eine Änderung wartet auf Bestätigung"))
		case "applying":
			add("info", "ti-loader-2", tr(lang, "Eine Änderung wird gerade angewendet"))
		case "restore_failed":
			add("err", "ti-alert-circle", tr(lang, "Die Rücknahme einer Änderung ist noch nicht fertig"))
		}
	}
	for _, c := range inetCertRows(lang, st.Certs, time.Now()) {
		text := c.Name + ": " + tr(lang, "gültig bis %s", c.Until)
		if c.Note != "" {
			text = c.Name + ": " + c.Note
		}
		add(c.Kind, "ti-certificate", text)
	}
	if err == nil && len(st.Certs) == 0 {
		add("info", "ti-certificate-off", tr(lang, "Kein Stammzertifikat eingetragen"))
	}
	d.Lines = append(d.Lines, inetProxyLines(lang, st)...)
	d.Lines = append(d.Lines, inetClusterLines(lang, st)...)
	last := h.inetLast(ctx)
	switch rows := inetRows(lang, h.inetTargets(ctx, st, true), last.Rows); {
	case last.At.IsZero(), len(rows) == 0, err == nil && last.stale(st):
		add("info", "ti-world-question", tr(lang, "Verbindung noch nicht geprüft"))
	default:
		bad, broken, denied, open := 0, 0, 0, 0
		for _, x := range rows {
			switch {
			case x.Kind == "err":
				bad++
			case x.state == inet.StateBrokenOK:
				broken++
			case x.state == inet.StateDenied:
				denied++
			case x.state == inet.StateNotTested:
				open++
			}
		}
		day := last.At.Local().Format("02.01.2006")
		switch {
		case bad > 0:
			add("err", "ti-world-x", tr(lang, "%d von %d Zielen nicht erreichbar (Prüfung vom %s)", bad, len(rows), day))
		case broken > 0:
			add("warn", "ti-eye", tr(lang, "Die Firewall bricht %d Verbindungen auf (Prüfung vom %s)", broken, day))
		case denied > 0 || open > 0: // dafür gibt es eine eigene Zeile
		default:
			add("ok", "ti-world-check", tr(lang, "Alle %d Ziele erreichbar (Prüfung vom %s)", len(rows), day))
		}
		if denied > 0 {
			add("warn", "ti-ban", tr(lang, "%d Ziele verweigern den Zugriff (Prüfung vom %s)", denied, day))
		}
		if open > 0 {
			add("warn", "ti-clock-x", tr(lang, "%d Ziele nicht geprüft (Prüfung vom %s)", open, day))
		}
		d.Lines = append(d.Lines, inetPeerProbeLine(lang, st, h.inetTargets(ctx, st, true), last)...)
	}
	return d, nil
}
