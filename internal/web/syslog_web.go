package web

// Geräte im Netz (Syslog, „Alle Logs“ Teil 3): Empfang (internal/core/syslog), Absenderliste aus den IT-Assets,
// Einstellung in den Server-Einstellungen, Quelle unter „Protokoll ansehen“, Reiter „Meldungen“ am IT-Asset.
//
// Die Meldungen sind reine Anzeige: UDP-Absender sind fälschbar, nichts davon dient als Grundlage für eine
// Entscheidung (kein Alarm, kein Vorgang, kein Gerätezustand).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/syslog"
	"pdh/pkg/logger"
	"pdh/pkg/redact"
)

const (
	permITMessages    = "it.messages"
	syslogSettingKey  = "syslog.config"
	syslogSourceID    = "syslog"
	syslogDefaultPort = 514
	syslogAltPort     = 5514
)

// Abstände: Geräteliste und Einstellung werden so oft neu gelesen.
const (
	syslogSenderEvery = 15 * time.Second
	syslogApplyEvery  = 30 * time.Second
	// so lange gilt die letzte Liste, wenn sie sich nicht neu laden lässt
	syslogSendersMaxAge = 10 * time.Minute
)

// syslogMaxPerAddr: an mehr IT-Assets darf eine Adresse nicht hängen. Sonst wird sie nicht angenommen – jede
// Meldung muss die Rechte aller ihrer Geräte bestehen, keines darf unter den Tisch fallen.
const syslogMaxPerAddr = 8

type syslogSettings struct {
	Enabled bool `json:"enabled"`
	Port    int  `json:"port"`
}

// syslogState: je Server ein Empfang. active = dieser Server darf empfangen (nicht der Spiegel).
type syslogState struct {
	applyMu sync.Mutex // Einstellung lesen und anwenden in einem Zug
	mu      sync.Mutex
	store   *syslog.Store
	server  *syslog.Server
	port    int
	err     string
	active  bool
	host    string // Lauschadresse ("" = alle); Tests: 127.0.0.1
	cancel  context.CancelFunc
	senders atomic.Pointer[syslogSenders]
}

// syslogSenders: Liste und Ladezeit gehören zusammen und werden gemeinsam ausgetauscht.
type syslogSenders struct {
	m  map[netip.Addr][]string
	at time.Time
}

func (h *Handler) syslogStore() *syslog.Store {
	h.syslog.mu.Lock()
	defer h.syslog.mu.Unlock()
	return h.syslog.store
}

func (h *Handler) syslogConfig(ctx context.Context) syslogSettings {
	c, _ := h.syslogReadConfig(ctx)
	return c
}

// syslogReadConfig: Fehler nur, wenn die Datenbank nicht antwortet (dann bleibt der Empfang, wie er ist).
func (h *Handler) syslogReadConfig(ctx context.Context) (syslogSettings, error) {
	c := syslogSettings{Port: syslogDefaultPort}
	if h.db == nil {
		return c, nil
	}
	var v string
	if err := h.db.QueryRow(ctx, `SELECT value FROM app_settings WHERE key=$1`, syslogSettingKey).Scan(&v); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			err = nil
		}
		return c, err
	}
	_ = json.Unmarshal([]byte(v), &c)
	if c.Port < 1 || c.Port > 65535 {
		c.Port = syslogDefaultPort
	}
	return c, nil
}

// StartSyslog: Ablage neben dem Server-Protokoll (<Protokollordner>/geraete); empfangen wird nur am aktiven
// Server (active), der Spiegel zeigt nur seinen eigenen Altbestand. Kein Fehler hält den Start auf.
func (h *Handler) StartSyslog(ctx context.Context, active bool) {
	store := syslog.NewStore(filepath.Join(logger.Store().Dir(), "geraete"), syslog.StoreOptions{})
	ctx, cancel := context.WithCancel(ctx)
	h.syslog.mu.Lock()
	h.syslog.store, h.syslog.active, h.syslog.cancel = store, active, cancel
	h.syslog.mu.Unlock()
	if !active {
		return
	}
	go func() {
		apply, senders := time.NewTicker(syslogApplyEvery), time.NewTicker(syslogSenderEvery)
		defer apply.Stop()
		defer senders.Stop()
		h.syslogApply(ctx)
		for {
			select {
			case <-ctx.Done():
				return
			case <-apply.C:
				h.syslogApply(ctx)
			case <-senders.C:
				h.syslogRefreshSenders(ctx)
			}
		}
	}()
}

// StopSyslog beendet Empfang und Ablage (Rest wird geschrieben).
func (h *Handler) StopSyslog() {
	h.syslog.mu.Lock()
	srv, store, cancel := h.syslog.server, h.syslog.store, h.syslog.cancel
	h.syslog.server, h.syslog.cancel, h.syslog.active = nil, nil, false
	h.syslog.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if srv != nil {
		srv.Close()
	}
	if store != nil {
		store.Close()
	}
}

// syslogApply bringt den Empfang auf den Stand der Einstellung. Geht der Port nicht auf, steht der Grund in der
// Karte und im Protokoll; der nächste Takt versucht es wieder.
func (h *Handler) syslogApply(ctx context.Context) {
	h.syslog.applyMu.Lock()
	defer h.syslog.applyMu.Unlock()
	cfg, err := h.syslogReadConfig(ctx)
	if err != nil {
		componentLog("syslog").Warn().Err(err).Msg("einstellung lesen")
		return
	}
	if cfg.Enabled {
		h.syslogRefreshSenders(ctx)
	}
	h.syslog.mu.Lock()
	defer h.syslog.mu.Unlock()
	s := &h.syslog
	if !s.active || s.store == nil || ctx.Err() != nil {
		return
	}
	if s.server != nil && (!cfg.Enabled || s.port != cfg.Port) {
		s.server.Close()
		s.server = nil
		componentLog("syslog").Info().Int("port", s.port).Msg("syslog-empfang beendet")
	}
	if !cfg.Enabled {
		s.err = ""
		return
	}
	if s.server != nil {
		return
	}
	store := s.store
	srv, err := syslog.Listen(syslog.ServerConfig{Addr: net.JoinHostPort(s.host, strconv.Itoa(cfg.Port)),
		Lookup: h.syslogLookup, Sink: store.Add})
	if err != nil {
		msg := syslogListenError(cfg.Port, err)
		if msg != s.err {
			componentLog("syslog").Warn().Err(err).Int("port", cfg.Port).Msg("syslog-empfang nicht möglich")
		}
		s.err, s.port = msg, cfg.Port
		return
	}
	s.server, s.port, s.err = srv, cfg.Port, ""
	componentLog("syslog").Info().Int("port", cfg.Port).Msg("syslog-empfang läuft (UDP und TCP)")
}

// syslogListenError: verständlicher Grund, warum der Port nicht aufgeht.
func syslogListenError(port int, err error) string {
	text := strings.ToLower(err.Error())
	switch {
	case errors.Is(err, syscall.EACCES) || strings.Contains(text, "permission denied") || strings.Contains(text, "forbidden by its access permissions"):
		return fmt.Sprintf("Port %d darf der PDH-Dienst nicht öffnen. Auf dem Server im PDH-Ordner einmal „sudo ./install-update-agent.sh“ ausführen oder hier einen höheren Port wählen, z. B. %d (dann auch an den Geräten so eintragen).", port, syslogAltPort)
	case errors.Is(err, syscall.EADDRINUSE) || strings.Contains(text, "address already in use") || strings.Contains(text, "only one usage"):
		return fmt.Sprintf("Port %d ist schon belegt (z. B. von rsyslog). Den anderen Dienst abschalten oder einen anderen Port wählen, z. B. %d.", port, syslogAltPort)
	}
	return fmt.Sprintf("Port %d lässt sich nicht öffnen. Näheres im Server-Protokoll (Bereich syslog).", port)
}

// ── Absender: nur IT-Assets mit Adresse ──────────────────────

// syslogAddrs: Adressen aus dem Feld „IP-Adresse“ (auch mehrere, mit /Präfix, IPv4 in IPv6, Zone).
func syslogAddrs(field string) []netip.Addr {
	var out []netip.Addr
	for _, p := range strings.FieldsFunc(field, func(r rune) bool { return r == ',' || r == ';' || r == ' ' || r == '\t' }) {
		p, _, _ = strings.Cut(p, "/")
		a, err := netip.ParseAddr(strings.Trim(p, "[]"))
		if err != nil {
			continue
		}
		a = a.Unmap().WithZone("")
		if !a.IsUnspecified() && !a.IsMulticast() {
			out = append(out, a)
		}
	}
	return out
}

func (h *Handler) loadSyslogSenders(ctx context.Context) (map[netip.Addr][]string, error) {
	rows, err := h.db.Query(ctx, `SELECT id::text, ip_address FROM it_assets
		WHERE COALESCE(ip_address, '') <> '' AND status <> 'retired' ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := map[netip.Addr][]string{}
	for rows.Next() {
		var id, ip string
		if err := rows.Scan(&id, &ip); err != nil {
			return nil, err
		}
		for _, a := range syslogAddrs(ip) {
			// einer über der Grenze bleibt stehen, damit die Überschreitung auffällt
			if !slices.Contains(m[a], id) && len(m[a]) <= syslogMaxPerAddr {
				m[a] = append(m[a], id)
			}
		}
	}
	for a, ids := range m {
		if len(ids) > syslogMaxPerAddr {
			m[a] = []string{} // gesperrt: leer gilt beim Empfang wie unbekannt
		}
	}
	return m, rows.Err()
}

func (h *Handler) syslogSendersLoaded(m map[netip.Addr][]string, now time.Time) {
	h.syslog.senders.Store(&syslogSenders{m, now})
}

// syslogSendersFailed leert eine zu alte Liste: ein entferntes Gerät soll nicht ewig angenommen werden.
func (h *Handler) syslogSendersFailed(now time.Time) {
	// nur die geprüfte Liste leeren: eine inzwischen frisch geladene bleibt
	if l := h.syslog.senders.Load(); l != nil && now.Sub(l.at) > syslogSendersMaxAge && h.syslog.senders.CompareAndSwap(l, nil) {
		componentLog("syslog").Warn().Msg("geräteliste veraltet – es wird nichts mehr angenommen")
	}
}

// syslogRefreshSenders: bei einem kurzen Fehler gilt die bisherige Liste weiter.
func (h *Handler) syslogRefreshSenders(ctx context.Context) {
	if h.db == nil {
		return
	}
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	m, err := h.loadSyslogSenders(ctx)
	if err != nil {
		if parent.Err() == nil {
			componentLog("syslog").Warn().Err(err).Msg("geräteliste laden")
			h.syslogSendersFailed(time.Now())
		}
		return
	}
	h.syslogSendersLoaded(m, time.Now())
}

func (h *Handler) syslogLookup(a netip.Addr) []string {
	if l := h.syslog.senders.Load(); l != nil && time.Since(l.at) <= syslogSendersMaxAge {
		return l.m[a]
	}
	return nil
}

// ── Sicht ────────────────────────────────────────────────────

// mayDeviceLog: Reiter „Meldungen“ am IT-Asset – wer das Gerät sehen darf und „Geräte-Meldungen ansehen“ in
// dessen Abteilung hat, dazu Administratoren mit „Server-Protokoll ansehen“.
func (h *Handler) mayDeviceLog(r *http.Request, assetID string) bool {
	return h.canViewITRec(r, assetID) && (h.canViewLogs(r) || h.hasPermRec(r, permITMessages, "it_asset", assetID))
}

// deviceAllow: eine Meldung (ggf. an eine Adresse mit mehreren Geräten) nur, wenn alle erlaubt sind.
func deviceAllow(may func(id string) bool) func([]string) bool {
	seen := map[string]bool{}
	var mu sync.Mutex
	return func(ids []string) bool {
		mu.Lock()
		defer mu.Unlock()
		for _, id := range ids {
			ok, done := seen[id]
			if !done {
				ok = may(id)
				seen[id] = ok
			}
			if !ok {
				return false
			}
		}
		return len(ids) > 0
	}
}

type syslogAllowKey struct{}

// syslogCtx: Sicht für die Quelle „Geräte im Netz“ auf der Protokollseite (nur canViewLogs). Ein Administrator
// mit Stammabteilungs-Grenze sieht nur die Geräte, die er sehen darf. Ohne diesen Wert liefert die Quelle nichts.
func (h *Handler) syslogCtx(r *http.Request) context.Context {
	allow := func([]string) bool { return true }
	if h.adminHomeLimit(r) != nil {
		visible := h.itVisibleIDs(r)
		allow = deviceAllow(func(id string) bool { return visible == nil || visible[id] })
	}
	return context.WithValue(r.Context(), syslogAllowKey{}, allow)
}

// syslogNames: Namen der IT-Assets zu den Kennungen.
func (h *Handler) syslogNames(ctx context.Context) map[string]string {
	out := map[string]string{}
	if h.db == nil {
		return out
	}
	rows, err := h.db.Query(ctx, `SELECT id::text, name FROM it_assets`)
	if err != nil {
		componentLog("syslog").Warn().Err(err).Msg("gerätenamen laden")
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id, name string
		if rows.Scan(&id, &name) == nil {
			out[id] = name
		}
	}
	return out
}

func deviceName(names map[string]string, r syslog.Record) string {
	var n []string
	for _, id := range r.Assets {
		if names[id] != "" {
			n = append(n, names[id])
		}
	}
	if len(n) == 0 {
		return r.Sender
	}
	return strings.Join(n, " / ")
}

// ── Quelle auf der Protokollseite ────────────────────────────

// syslogLogEntry: Meldung als Zeile des Server-Protokolls. Kennwörter werden vor der Anzeige (noch einmal)
// unkenntlich gemacht – gespeichert sind sie schon so, neuere Muster wirken damit auch auf den Altbestand.
func syslogLogEntry(r syslog.Record, names map[string]string) logger.Entry {
	name := logSourceName(syslogSourceID)
	msg := redact.Device(r.Msg)
	if r.App != "" {
		msg = redact.Device(r.App) + ": " + msg
	}
	msg = "[" + deviceName(names, r) + "] " + msg
	fields := map[string]interface{}{"bereich": name, "gerät": deviceName(names, r), "ip": r.Sender}
	if r.Host != "" {
		fields["host"] = redact.Device(r.Host)
	}
	if r.DeviceTime != "" {
		fields["gerätezeit"] = r.DeviceTime
	}
	raw := map[string]interface{}{"time": r.Time.Format(time.RFC3339Nano), "level": r.Level, "message": msg}
	for k, v := range fields {
		raw[k] = v
	}
	b, _ := json.Marshal(raw)
	return logger.Entry{Time: r.Time, Level: r.Level, Msg: msg, Fields: fields, Raw: string(b)}
}

func (h *Handler) syslogLogEntries(ctx context.Context, f logger.Filter) (out []logger.Entry, more bool, note string) {
	store := h.syslogStore()
	allow, _ := ctx.Value(syslogAllowKey{}).(func([]string) bool)
	if allow == nil {
		return nil, false, ""
	}
	if store == nil {
		return nil, false, "auf diesem Server nicht gestartet"
	}
	// Benutzer, Pfad, Status und Request-ID haben Geräte-Meldungen nicht – damit passt keine
	if f.User != "" || f.Path != "" || f.Status != "" || f.RequestID != "" || f.Component != "" && f.Component != logSourceName(syslogSourceID) {
		return nil, false, ""
	}
	names := h.syslogNames(ctx)
	q := syslog.Filter{From: f.From, To: f.To, MinLevel: f.MinLevel, Allow: allow, Limit: f.Limit}
	if text := strings.ToLower(f.Text); text != "" {
		// die Zeile (samt Schwärzung) nur für Kandidaten bauen: über einen langen Zeitraum wäre das sonst zu teuer
		q.Match = func(r syslog.Record) bool {
			plain := strings.ToLower(strings.Join([]string{deviceName(names, r), r.App, r.Msg, r.Host, r.Sender, r.DeviceTime}, " "))
			return (strings.Contains(plain, text) || strings.ContainsAny(text, "*[]:")) && f.Match(syslogLogEntry(r, names))
		}
	}
	rs, more := store.Query(ctx, q)
	for _, r := range rs {
		out = append(out, syslogLogEntry(r, names))
	}
	return out, more, ""
}

// ── Reiter „Meldungen“ am IT-Asset ───────────────────────────

type deviceMessageRow struct {
	Time, TimeFull, Level, LevelClass, App, Msg, Host, Sender, DeviceTime string
}

type deviceMessages struct {
	AssetID, Range, Level, Text string
	Rows                        []deviceMessageRow
	More                        bool
	HasAddress, Enabled         bool
	Blocked                     bool // Adresse hängt an zu vielen Geräten
	Problem                     string
}

func (h *Handler) deviceMessagesFor(r *http.Request, assetID, ip string) *deviceMessages {
	q := r.URL.Query()
	d := &deviceMessages{AssetID: assetID, Range: q.Get("range"), Level: q.Get("level"), Text: strings.TrimSpace(q.Get("q")),
		HasAddress: len(syslogAddrs(ip)) > 0, Enabled: h.syslogConfig(r.Context()).Enabled}
	from := time.Now()
	switch d.Range {
	case "7d":
		from = from.AddDate(0, 0, -7)
	case "30d":
		from = from.AddDate(0, 0, -30)
	case "1h":
		from = from.Add(-time.Hour)
	default:
		d.Range = "24h"
		from = from.Add(-24 * time.Hour)
	}
	if m, err := h.loadSyslogSenders(r.Context()); err == nil {
		for _, a := range syslogAddrs(ip) {
			if ids, ok := m[a]; ok && len(ids) == 0 {
				d.Blocked = true
			}
		}
	}
	store := h.syslogStore()
	if store == nil {
		return d
	}
	d.Problem = store.Problem()
	rs, more := store.Query(r.Context(), syslog.Filter{From: from, MinLevel: d.Level, Text: d.Text, Asset: assetID, Limit: 500,
		Allow: deviceAllow(func(id string) bool { return h.mayDeviceLog(r, id) })})
	d.More = more
	for _, x := range rs {
		t := x.Time.Local()
		d.Rows = append(d.Rows, deviceMessageRow{Time: t.Format("02.01. 15:04:05"), TimeFull: t.Format("02.01.2006 15:04:05.000"),
			Level: x.Level, LevelClass: levelClasses[x.Level], App: redact.Device(x.App), Msg: redact.Device(x.Msg),
			Host: redact.Device(x.Host), Sender: x.Sender, DeviceTime: x.DeviceTime})
	}
	return d
}

// ── Server-Einstellungen → Protokoll ─────────────────────────

type syslogStatusView struct {
	Enabled, Listening, Active      bool
	Port, DefaultPort               int
	Error, Size, Last               string
	Devices, Blocked                int
	Problem                         string
	Accepted, Unknown, Limited, Lost int64
}

func (h *Handler) syslogStatus(ctx context.Context) syslogStatusView {
	cfg := h.syslogConfig(ctx)
	v := syslogStatusView{Enabled: cfg.Enabled, Port: cfg.Port, DefaultPort: syslogDefaultPort}
	if n, blocked, err := h.syslogSenderCount(ctx); err == nil {
		v.Devices, v.Blocked = n, blocked
	}
	h.syslog.mu.Lock()
	defer h.syslog.mu.Unlock()
	s := &h.syslog
	v.Active, v.Error = s.active, s.err
	if s.server != nil {
		st := s.server.Stats()
		v.Listening, v.Accepted, v.Unknown, v.Limited = true, st.Accepted, st.Unknown, st.Limited+st.Refused
		if !st.Last.IsZero() {
			v.Last = st.Last.Local().Format("02.01.2006 15:04:05")
		}
	}
	if s.store != nil {
		v.Size, v.Lost, v.Problem = humanSize(s.store.Size()), s.store.Lost(), s.store.Problem()
	}
	return v
}

// syslogSenderCount: wie viele Adressen angenommen würden und wie viele wegen zu vieler Geräte gesperrt sind.
func (h *Handler) syslogSenderCount(ctx context.Context) (n, blocked int, err error) {
	if h.db == nil {
		return 0, 0, nil
	}
	m, err := h.loadSyslogSenders(ctx)
	for _, ids := range m {
		if len(ids) == 0 {
			blocked++
		} else {
			n++
		}
	}
	return n, blocked, err
}

// SyslogSaveWeb: POST /admin/server-config/syslog (system.server_config).
func (h *Handler) SyslogSaveWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canServerConfig(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	port, err := strconv.Atoi(strings.TrimSpace(r.FormValue("port")))
	if err != nil || port < 1 || port > 65535 {
		serverConfigRedirect(w, r, "logging", "", errors.New("Der Port muss eine Zahl von 1 bis 65535 sein"))
		return
	}
	cfg := syslogSettings{Enabled: r.FormValue("enabled") == "1", Port: port}
	b, _ := json.Marshal(cfg)
	if err := h.setAppSetting(r.Context(), syslogSettingKey, string(b)); err != nil {
		serverConfigRedirect(w, r, "logging", "", errors.New(plainErr(err)))
		return
	}
	componentLog("syslog").Info().Str("user_id", getUser(r).ID).Bool("an", cfg.Enabled).Int("port", cfg.Port).Msg("syslog-empfang eingestellt")
	// unabhängig von der Anfrage: der Empfang überlebt sie
	h.syslogApply(context.WithoutCancel(r.Context()))
	st := h.syslogStatus(r.Context())
	switch {
	case st.Error != "":
		serverConfigRedirect(w, r, "logging", "", errors.New(st.Error))
	case st.Listening:
		serverConfigRedirect(w, r, "logging", "Der Empfang läuft auf Port "+strconv.Itoa(port)+" (UDP und TCP).", nil)
	default:
		serverConfigRedirect(w, r, "logging", "Gespeichert. Der Empfang ist aus.", nil)
	}
}

// deviceTabURL: Reiter „Meldungen“ eines IT-Assets.
func deviceTabURL(id string, extra url.Values) string {
	u := "/it/" + id + "?tab=meldungen"
	if len(extra) > 0 {
		u += "&" + extra.Encode()
	}
	return u
}
