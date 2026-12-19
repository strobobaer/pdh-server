package web

// Zwischenspeicher Valkey (Paket 0.82.289, Entwurf docs/superpowers/specs/2026-12-19-valkey-zwischenspeicher-design.md).
//
// Optional: Ohne Valkey läuft das PDH unverändert. Jeder Server hat seinen eigenen, unabhängigen Valkey (lokal, vom
// Update-Agenten eingerichtet) oder nutzt einen vom Betreiber gestellten (extern). Keine Replikation, kein Sentinel, kein
// Cluster. Die Datenbank bleibt maßgeblich; bei Ausfall gilt für Sicherheitsdaten „nicht gefunden“ (Datenbank fragen),
// nie „erlaubt“. Die Ablage der Einstellungen:
//
//	cache.mode          "off" (Vorgabe), "local" oder "external"
//	cache.addr          nur extern: host:port
//	cache.user          Benutzer (lokal: pdh)
//	cache.tls           "1" = TLS (nur extern)
//	cache.password_enc  Kennwort, verschlüsselt (purposeCache)
//	cache.instance      Installationskennung im Schlüssel
//
// Karte: Server-Einstellungen → Reiter „Zwischenspeicher“ (widgets/cache_settings.gohtml), Recht system.server_config.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"pdh/internal/core/cache"
)

const (
	cacheSetMode     = "cache.mode"
	cacheSetAddr     = "cache.addr"
	cacheSetUser     = "cache.user"
	cacheSetTLS      = "cache.tls"
	cacheSetPass     = "cache.password_enc"
	cacheSetInstance = "cache.instance"

	cacheModeOff      = "off"
	cacheModeLocal    = "local"
	cacheModeExternal = "external"

	cacheLocalPort = 6380 // eigene Instanz „valkey-pdh“ – nie der Standardport einer anderen Redis-Installation
	cacheLocalUser = "pdh"

	cacheAgentTimeout = 5 * time.Second
	cacheTestTimeout  = 4 * time.Second
	cacheReloadEvery  = 30 * time.Second
)

var errCacheDocker = errors.New("Die Installation von Valkey gibt es im Docker-Betrieb nicht (Testsystem). Ein externer Valkey lässt sich eintragen.")

func (h *Handler) cacheKey() secretKey { return h.purposeKey(purposeCache, "pdh-cache") }

// cacheStored: gelesene Einstellungen (Kennwort entschlüsselt).
type cacheStored struct {
	Mode, Addr, User, Instance string
	TLS                        bool
	Password                   string
	HasPassword                bool
}

func (h *Handler) cacheLoad(ctx context.Context) cacheStored {
	var s cacheStored
	if h.db == nil {
		s.Mode = cacheModeOff
		return s
	}
	s.Mode = strings.ToLower(strings.TrimSpace(h.appSetting(ctx, cacheSetMode, cacheModeOff)))
	if s.Mode != cacheModeLocal && s.Mode != cacheModeExternal {
		s.Mode = cacheModeOff
	}
	s.Addr = strings.TrimSpace(h.appSetting(ctx, cacheSetAddr, ""))
	s.User = strings.TrimSpace(h.appSetting(ctx, cacheSetUser, ""))
	s.TLS = h.appSetting(ctx, cacheSetTLS, "") == "1"
	s.Instance = strings.TrimSpace(h.appSetting(ctx, cacheSetInstance, ""))
	if enc := h.appSetting(ctx, cacheSetPass, ""); enc != "" {
		s.HasPassword = true
		if pw, err := decryptSecret(h.cacheKey(), enc); err == nil {
			s.Password = pw
		} else {
			componentLog("cache").Warn().Err(err).Msg("kennwort nicht lesbar – zwischenspeicher bleibt aus")
			s.Mode = cacheModeOff
		}
	}
	return s
}

// cacheConfig: die Verbindung, die zu den Einstellungen gehört. Lokal immer nur 127.0.0.1.
func cacheConfig(s cacheStored, enabled bool) cache.Config {
	c := cache.Config{Enabled: enabled, User: s.User, Password: s.Password, Instance: s.Instance}
	if s.Mode == cacheModeLocal {
		c.Addr = net.JoinHostPort("127.0.0.1", strconv.Itoa(cacheLocalPort))
		c.User = cacheLocalUser
		return c
	}
	c.Addr, c.TLS = s.Addr, s.TLS
	return c
}

var cacheApplied struct {
	sync.Mutex
	key string
}

// cacheReload liest die Einstellungen und richtet den Zwischenspeicher des Prozesses danach ein – nur bei einer
// Änderung (jede Neueinrichtung entwertet alle Bereiche). Der erste Aufruf nach dem Start entwertet immer.
func (h *Handler) cacheReload(ctx context.Context) {
	s := h.cacheLoad(ctx)
	enabled := s.Mode != cacheModeOff && cacheConfigOK(s)
	cfg := cacheConfig(s, enabled)
	sum := sha256.Sum256([]byte(fmt.Sprintf("%v|%s|%s|%s|%v|%s|%s", cfg.Enabled, cfg.Addr, cfg.User, cfg.Password, cfg.TLS, cfg.Instance, s.Mode)))
	key := hex.EncodeToString(sum[:])
	cacheApplied.Lock()
	defer cacheApplied.Unlock()
	if key == cacheApplied.key {
		return
	}
	cacheApplied.key = key
	cache.Default().Configure(cfg)
	if enabled {
		componentLog("cache").Info().Str("modus", s.Mode).Str("adresse", cfg.Addr).Msg("zwischenspeicher eingeschaltet")
	}
}

func cacheConfigOK(s cacheStored) bool {
	if s.Mode == cacheModeLocal {
		return s.Password != ""
	}
	_, _, err := cacheSplitAddr(s.Addr)
	return err == nil
}

// StartCache liest die Einstellungen sofort und danach alle 30 s (der Spiegel übernimmt Änderungen des aktiven Servers).
// Der Zwischenspeicher ist optional: Fehler hier stören den Betrieb nie.
func (h *Handler) StartCache(ctx context.Context) {
	if h.db == nil {
		return
	}
	h.cacheReload(ctx)
	go func() {
		t := time.NewTicker(cacheReloadEvery)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				h.cacheReload(ctx)
			}
		}
	}()
}

// cacheInstance: Installationskennung; wird beim ersten Einschalten am aktiven Server angelegt.
func (h *Handler) cacheEnsureInstance(ctx context.Context) {
	if h.db == nil || h.Mirror().On || h.appSetting(ctx, cacheSetInstance, "") != "" {
		return
	}
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		return
	}
	_ = h.setAppSetting(ctx, cacheSetInstance, hex.EncodeToString(b))
}

func cacheSplitAddr(addr string) (string, int, error) {
	host, ps, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil || host == "" {
		return "", 0, errors.New("Adresse bitte als Rechner:Port eintragen, z. B. valkey.firma.local:6379")
	}
	p, err := strconv.Atoi(ps)
	if err != nil || p < 1 || p > 65535 {
		return "", 0, errors.New("Der Port muss zwischen 1 und 65535 liegen")
	}
	return host, p, nil
}

// cacheNewPassword: 32 Zeichen aus Buchstaben und Ziffern (kommt in eine ACL-Zeile und an den Agenten).
func cacheNewPassword() (string, error) {
	const alphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	for i := range b {
		b[i] = alphabet[int(b[i])%len(alphabet)]
	}
	return string(b), nil
}

// ── Gemeinsame Zugriffe für die Stellen, die den Zwischenspeicher nutzen ────────────────────────────

// Bereiche (Generationen) des Zwischenspeichers.
const (
	cacheAreaUploads = "uploads"
	cacheAreaNets    = "nets"
	cacheAreaGrants  = "grants"
)

func cacheOn() bool { return cache.Default().Enabled() }

// cacheCtx: kurze Zeitgrenze für jeden Zugriff (Entwurf: nie lange warten).
func cacheCtx(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), 3*cache.DefaultOpTimeout)
}

// cacheBumpSight entwertet die zwischengespeicherte Sicht auf Dateien – nach dem Commit einer Änderung, die sie
// beeinflussen kann (Abteilung, Rolle, Stammabteilung). Scheitert es, bleibt der Bereich gesperrt (Datenbank entscheidet).
func cacheBumpSight(ctx context.Context) {
	if !cacheOn() {
		return
	}
	cctx, cancel := cacheCtx(ctx)
	defer cancel()
	if err := cache.Default().Bump(cctx, cacheAreaUploads); err != nil {
		cache.Default().NoteFallback()
	}
}

// ── Karte ───────────────────────────────────────────────────────────────────────────────────────

// cacheJob: Stand der Einrichtung beim Update-Agenten (GET /v1/valkey/install).
type cacheJob struct {
	Running bool   `json:"running"`
	Done    bool   `json:"done"`
	Error   string `json:"error"`
	Log     string `json:"log"`
}

type cachePanel struct {
	Docker, Mirror, AgentReady bool
	Mode                       string
	Addr, User                 string
	TLS, HasPassword           bool
	Status                     cache.Status
	Job                        cacheJob
	Msg, Err                   string
}

func (p cachePanel) Polling() bool { return p.Job.Running }

// IsLocal/IsExternal/IsOff für die Vorlage.
func (p cachePanel) IsLocal() bool    { return p.Mode == cacheModeLocal }
func (p cachePanel) IsExternal() bool { return p.Mode == cacheModeExternal }
func (p cachePanel) IsOff() bool      { return p.Mode == cacheModeOff }

// StateWord: Zustand in einem Wort für die Anzeige.
func (p cachePanel) StateWord() string {
	switch {
	case p.IsOff():
		return "aus"
	case !p.Status.Healthy:
		return "gestört"
	case p.IsExternal():
		return "extern"
	}
	return "läuft"
}

// UsedMB: belegter Speicher für die Anzeige.
func (p cachePanel) UsedMB() string {
	return strings.Replace(fmt.Sprintf("%.1f", float64(p.Status.UsedBytes)/(1<<20)), ".", ",", 1)
}

func (h *Handler) cachePanelFor(ctx context.Context) cachePanel {
	s := h.cacheLoad(ctx)
	p := cachePanel{Docker: inDocker(), Mirror: h.Mirror().On, AgentReady: h.driveAgentConfigured(),
		Mode: s.Mode, Addr: s.Addr, User: s.User, TLS: s.TLS, HasPassword: s.HasPassword}
	sctx, cancel := context.WithTimeout(ctx, cacheTestTimeout)
	p.Status = cache.Default().Status(sctx)
	cancel()
	if p.AgentReady && !p.Docker {
		actx, cancel := context.WithTimeout(ctx, cacheAgentTimeout)
		// Fehler (Agent aus oder zu alt): kein Stand – „Installieren“ meldet ihn dann selbst
		_ = h.agentJSON(actx, http.MethodGet, "/v1/valkey/install", nil, &p.Job)
		cancel()
	}
	return p
}

func (h *Handler) cacheRender(ctx context.Context, w http.ResponseWriter, msg string, err error) {
	p := h.cachePanelFor(ctx)
	p.Msg = msg
	if err != nil {
		p.Err = plainErr(err)
		setErrHead(w, p.Err)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	writePanel(w, func(b io.Writer) error {
		tm, e := h.tmpl.Clone()
		if e != nil {
			return e
		}
		return tm.ExecuteTemplate(b, "cache-panel", p)
	}, func(e error) string {
		return fmt.Sprintf(`<div id="cache-panel" class="card" style="color:var(--red)">Zwischenspeicher: %s</div>`, esc(e.Error()))
	})
}

func (h *Handler) cacheAllowed(w http.ResponseWriter, r *http.Request, writesDB bool) bool {
	if !h.canServerConfig(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return false
	}
	if writesDB && h.Mirror().On {
		http.Error(w, mirrorReadOnlyMsg, http.StatusConflict)
		return false
	}
	return true
}

// CachePanelWeb: GET /admin/server-config/cache – Karte neu zeichnen (alle 2 s, solange die Einrichtung läuft).
func (h *Handler) CachePanelWeb(w http.ResponseWriter, r *http.Request) {
	if !h.cacheAllowed(w, r, false) {
		return
	}
	h.cacheRender(r.Context(), w, "", nil)
}

// cacheTest prüft eine Verbindung mit einem eigenen, kurzlebigen Manager (schreiben, lesen, ablaufen lassen).
func cacheTest(ctx context.Context, cfg cache.Config) error {
	m := cache.New()
	cfg.Enabled = true
	m.Configure(cfg)
	tctx, cancel := context.WithTimeout(ctx, cacheTestTimeout)
	defer cancel()
	return m.SelfTest(tctx)
}

func cacheTestMsg(err error) error {
	if err == nil {
		return nil
	}
	if cache.IsServerError(err) {
		return fmt.Errorf("Valkey antwortet mit einem Fehler (%s). Stimmen Benutzer und Kennwort?", err.Error())
	}
	return fmt.Errorf("Valkey ist nicht erreichbar (%s). Läuft der Dienst, stimmen Adresse und Kennwort?", err.Error())
}

// CacheModeWeb: POST /admin/server-config/cache/mode (mode=off|local|external, bei extern addr, user, password, tls).
// Eingeschaltet wird erst nach einer gelungenen Prüfung (schreiben, lesen, ablaufen lassen). Nur am aktiven Server.
func (h *Handler) CacheModeWeb(w http.ResponseWriter, r *http.Request) {
	if !h.cacheAllowed(w, r, true) {
		return
	}
	ctx := r.Context()
	mode := r.FormValue("mode")
	var msg string
	var err error
	uid := getUser(r).ID
	switch {
	case h.db == nil:
		err = errors.New("Ohne Datenbank lässt sich der Zwischenspeicher nicht einstellen")
	case mode == cacheModeOff:
		if e := h.setAppSetting(ctx, cacheSetMode, cacheModeOff); e != nil {
			componentLog("cache").Error().Err(e).Msg("schalter speichern")
			err = errors.New("Speichern hat nicht geklappt. Näheres steht im Server-Protokoll.")
		} else {
			msg = "Der Zwischenspeicher ist ausgeschaltet. Das PDH fragt wieder allein die Datenbank."
		}
	case mode == cacheModeLocal:
		s := h.cacheLoad(ctx)
		s.Mode = cacheModeLocal
		h.cacheEnsureInstance(ctx)
		s.Instance = h.appSetting(ctx, cacheSetInstance, "")
		switch {
		case inDocker():
			err = errCacheDocker
		case !s.HasPassword || s.Password == "":
			err = errors.New("Valkey ist noch nicht eingerichtet. Bitte zuerst „Valkey installieren“ drücken.")
		default:
			if e := cacheTest(ctx, cacheConfig(s, true)); e != nil {
				err = cacheTestMsg(e)
			} else if e := h.cacheSaveMode(ctx, cacheModeLocal); e != nil {
				err = e
			} else {
				msg = "Der Zwischenspeicher ist eingeschaltet (Valkey auf diesem Server)."
			}
		}
	case mode == cacheModeExternal:
		err = h.cacheSaveExternal(ctx, r, &msg)
	default:
		http.Error(w, "ungültiger Modus", http.StatusBadRequest)
		return
	}
	if err == nil {
		componentLog("cache").Info().Str("von", uid).Str("modus", mode).Msg("zwischenspeicher umgestellt")
		h.cacheReload(ctx)
	} else {
		componentLog("cache").Warn().Str("von", uid).Str("modus", mode).Str("fehler", err.Error()).Msg("zwischenspeicher nicht umgestellt")
	}
	h.cacheRender(ctx, w, msg, err)
}

func (h *Handler) cacheSaveMode(ctx context.Context, mode string) error {
	if e := h.setAppSetting(ctx, cacheSetMode, mode); e != nil {
		componentLog("cache").Error().Err(e).Msg("schalter speichern")
		return errors.New("Speichern hat nicht geklappt. Näheres steht im Server-Protokoll.")
	}
	return nil
}

func (h *Handler) cacheSaveExternal(ctx context.Context, r *http.Request, msg *string) error {
	h.cacheEnsureInstance(ctx)
	s := h.cacheLoad(ctx)
	s.Mode = cacheModeExternal
	s.Addr = strings.TrimSpace(r.FormValue("addr"))
	s.User = strings.TrimSpace(r.FormValue("user"))
	s.TLS = r.FormValue("tls") == "1"
	s.Instance = h.appSetting(ctx, cacheSetInstance, "")
	if _, _, err := cacheSplitAddr(s.Addr); err != nil {
		return err
	}
	if len(s.User) > 64 || len(r.FormValue("password")) > 256 || strings.ContainsAny(s.User+r.FormValue("password"), "\r\n\x00") {
		return errors.New("Benutzer oder Kennwort enthält unzulässige Zeichen oder ist zu lang")
	}
	newPass := r.FormValue("password")
	if newPass != "" {
		s.Password = newPass
	}
	if err := cacheTest(ctx, cacheConfig(s, true)); err != nil {
		return cacheTestMsg(err)
	}
	enc := ""
	if newPass != "" {
		var err error
		if enc, err = encryptSecret(h.cacheKey(), newPass); err != nil {
			return errors.New("Das Kennwort ließ sich nicht verschlüsseln")
		}
	}
	for k, v := range map[string]string{cacheSetAddr: s.Addr, cacheSetUser: s.User, cacheSetTLS: map[bool]string{true: "1", false: "0"}[s.TLS]} {
		if e := h.setAppSetting(ctx, k, v); e != nil {
			componentLog("cache").Error().Err(e).Msg("einstellung speichern")
			return errors.New("Speichern hat nicht geklappt. Näheres steht im Server-Protokoll.")
		}
	}
	if enc != "" {
		if e := h.setAppSetting(ctx, cacheSetPass, enc); e != nil {
			componentLog("cache").Error().Err(e).Msg("kennwort speichern")
			return errors.New("Speichern hat nicht geklappt. Näheres steht im Server-Protokoll.")
		}
	}
	if err := h.cacheSaveMode(ctx, cacheModeExternal); err != nil {
		return err
	}
	*msg = "Der Zwischenspeicher ist eingeschaltet (externer Valkey)."
	return nil
}

// CacheInstallWeb: POST /admin/server-config/cache/install – der Update-Agent installiert Valkey auf diesem Server
// (Betriebssystem-Paket, eigener systemd-Dienst valkey-pdh, nur 127.0.0.1, ohne Speichern auf die Festplatte). Das Kennwort
// legt das PDH an (am aktiven Server) und gibt es dem Agenten; am Spiegelserver wird das vorhandene aus der Datenbank
// benutzt. Eingeschaltet wird danach mit „Einschalten“.
func (h *Handler) CacheInstallWeb(w http.ResponseWriter, r *http.Request) {
	if !h.cacheAllowed(w, r, false) {
		return
	}
	ctx := r.Context()
	var err error
	switch {
	case inDocker():
		err = errCacheDocker
	case !h.driveAgentConfigured():
		err = errors.New("Der Update-Agent ist nicht eingerichtet – ohne ihn lässt sich Valkey nicht installieren")
	case h.db == nil:
		err = errors.New("Ohne Datenbank lässt sich Valkey nicht einrichten")
	default:
		err = h.cacheInstall(ctx, getUser(r).ID)
	}
	h.cacheRender(ctx, w, "", err)
}

func (h *Handler) cacheInstall(ctx context.Context, uid string) error {
	s := h.cacheLoad(ctx)
	if s.Password == "" {
		if h.Mirror().On {
			return errors.New("Dieser Server ist der Spiegel. Das Kennwort für Valkey legt der aktive Server an – bitte dort zuerst „Valkey installieren“ drücken.")
		}
		pw, err := cacheNewPassword()
		if err != nil {
			return errors.New("Kennwort konnte nicht erzeugt werden")
		}
		enc, err := encryptSecret(h.cacheKey(), pw)
		if err != nil {
			return errors.New("Das Kennwort ließ sich nicht verschlüsseln")
		}
		if e := h.setAppSetting(ctx, cacheSetPass, enc); e != nil {
			componentLog("cache").Error().Err(e).Msg("kennwort speichern")
			return errors.New("Speichern hat nicht geklappt. Näheres steht im Server-Protokoll.")
		}
		_ = h.setAppSetting(ctx, cacheSetUser, cacheLocalUser)
		s.Password = pw
	}
	h.cacheEnsureInstance(ctx)
	actx, cancel := context.WithTimeout(ctx, cacheAgentTimeout)
	defer cancel()
	e := h.agentJSON(actx, http.MethodPost, "/v1/valkey/install", map[string]any{"password": s.Password, "port": cacheLocalPort}, nil)
	lg := componentLog("cache")
	if e != nil {
		lg.Warn().Str("von", uid).Str("fehler", e.Error()).Msg("valkey installieren")
		return e
	}
	lg.Info().Str("von", uid).Msg("valkey installieren gestartet")
	return nil
}

// CacheTestWeb: POST /admin/server-config/cache/test – Prüfung der laufenden Verbindung (schreiben, lesen, ablaufen).
func (h *Handler) CacheTestWeb(w http.ResponseWriter, r *http.Request) {
	if !h.cacheAllowed(w, r, false) {
		return
	}
	ctx := r.Context()
	var msg string
	var err error
	if !cache.Default().Enabled() {
		err = errors.New("Der Zwischenspeicher ist ausgeschaltet – es gibt nichts zu prüfen")
	} else {
		tctx, cancel := context.WithTimeout(ctx, cacheTestTimeout)
		e := cache.Default().SelfTest(tctx)
		cancel()
		if e != nil {
			err = cacheTestMsg(e)
		} else {
			msg = "Prüfung gelungen: schreiben, lesen und ablaufen lassen funktionieren."
		}
	}
	h.cacheRender(ctx, w, msg, err)
}

// CacheFlushWeb: POST /admin/server-config/cache/flush – „Leeren“: alle Abschriften gelten als ungültig; das PDH liest
// sie neu aus der Datenbank. Wirkt an diesem Server (jeder Server hat seinen eigenen Zwischenspeicher).
func (h *Handler) CacheFlushWeb(w http.ResponseWriter, r *http.Request) {
	if !h.cacheAllowed(w, r, false) {
		return
	}
	ctx := r.Context()
	var msg string
	var err error
	if !cache.Default().Enabled() {
		err = errors.New("Der Zwischenspeicher ist ausgeschaltet – es gibt nichts zu leeren")
	} else if e := cacheFlushAll(ctx); e != nil {
		err = cacheTestMsg(e)
	} else {
		msg = "Der Zwischenspeicher ist geleert."
		componentLog("cache").Info().Str("von", getUser(r).ID).Msg("zwischenspeicher geleert")
	}
	h.cacheRender(ctx, w, msg, err)
}

// cacheFlushAll entwertet alle Bereiche (außer den Freigaben je Person, die entwerten sich über ihre eigenen Bereiche und
// laufen binnen 15 Minuten ab).
func cacheFlushAll(ctx context.Context) error {
	cctx, cancel := cacheCtx(ctx)
	defer cancel()
	var first error
	for _, a := range []string{cacheAreaUploads, cacheAreaNets} {
		if err := cache.Default().Bump(cctx, a); err != nil && first == nil {
			first = err
		}
	}
	adminHomeGrantsFlush()
	return first
}

// CacheRemoveWeb: POST /admin/server-config/cache/remove – Valkey auf diesem Server deinstallieren (Dienst stoppen, Einheit
// und Einstellungen entfernen; das Paket bleibt). Am aktiven Server wird der Zwischenspeicher vorher ausgeschaltet.
func (h *Handler) CacheRemoveWeb(w http.ResponseWriter, r *http.Request) {
	if !h.cacheAllowed(w, r, false) {
		return
	}
	ctx := r.Context()
	var err error
	switch {
	case inDocker():
		err = errCacheDocker
	case !h.driveAgentConfigured():
		err = errors.New("Der Update-Agent ist nicht eingerichtet")
	default:
		if !h.Mirror().On && h.cacheLoad(ctx).Mode == cacheModeLocal {
			if e := h.cacheSaveMode(ctx, cacheModeOff); e != nil {
				err = e
				break
			}
			h.cacheReload(ctx)
		}
		actx, cancel := context.WithTimeout(ctx, cacheAgentTimeout)
		err = h.agentJSON(actx, http.MethodPost, "/v1/valkey/remove", struct{}{}, nil)
		cancel()
		lg := componentLog("cache")
		if err != nil {
			lg.Warn().Str("von", getUser(r).ID).Str("fehler", err.Error()).Msg("valkey deinstallieren")
		} else {
			lg.Info().Str("von", getUser(r).ID).Msg("valkey deinstallieren gestartet")
		}
	}
	h.cacheRender(ctx, w, "", err)
}
