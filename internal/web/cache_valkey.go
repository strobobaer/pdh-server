package web

// Zwischenspeicher Valkey (Paket 0.82.289, Entwurf docs/superpowers/specs/2026-12-19-valkey-zwischenspeicher-design.md).
//
// Optional: Ohne Valkey läuft das PDH unverändert. Jeder Server hat seinen eigenen, unabhängigen Valkey (lokal, vom
// Update-Agenten eingerichtet) oder nutzt einen vom Betreiber gestellten (extern, nur mit TLS). Keine Replikation, kein
// Sentinel, kein Cluster. Die Datenbank bleibt maßgeblich; bei Ausfall gilt für Sicherheitsdaten „nicht gefunden“
// (Datenbank fragen), nie „erlaubt“. Rechte-Freigaben der Abteilungsgrenze liegen nicht im Zwischenspeicher.
//
// Ablage: EIN Datensatz in app_settings (Schlüssel cache.config, JSON) mit Modus, Adresse, Benutzer, TLS,
// Installationskennung und dem verschlüsselten Kennwort (purposeCache). Das Kennwort ist an Modus, Adresse und Benutzer
// gebunden (Feld bind): Ändert sich das Ziel, ohne dass ein neues Kennwort eingegeben wird, gilt das alte nicht mehr.
// Der Datensatz wird immer als Ganzes geschrieben und als Ganzes gelesen.
//
// Karte: Server-Einstellungen → Reiter „Zwischenspeicher“ (widgets/cache_settings.gohtml), Recht system.server_config.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"pdh/internal/core/cache"
)

const (
	cacheSetConfig = "cache.config"

	cacheModeOff      = "off"
	cacheModeLocal    = "local"
	cacheModeExternal = "external"

	// Der lokale Valkey „valkey-pdh“ hört nur auf einem Unix-Socket (kein TCP-Port): Zugriff haben nur der PDH-Dienstbenutzer
	// und der Valkey-Dienst (Gruppe pdh-valkey, Verzeichnis 0750, Socket 0660).
	cacheLocalSocket = "/run/pdh-valkey/valkey.sock"
	cacheLocalUser = "pdh"

	cacheAgentTimeout = 5 * time.Second
	cacheTestTimeout  = 4 * time.Second
	cacheReloadEvery  = 30 * time.Second
)

var (
	errCacheDocker  = errors.New("Die Installation von Valkey gibt es im Docker-Betrieb nicht (Testsystem). Ein externer Valkey lässt sich eintragen.")
	errCacheSave    = errors.New("Speichern hat nicht geklappt. Näheres steht im Server-Protokoll.")
	errCacheNewPass = errors.New("Das Ziel hat sich geändert. Bitte das Kennwort neu eingeben – das alte wird nicht übernommen.")
	cacheInstanceRE = regexp.MustCompile(`^[0-9a-f]{12,32}$`)
)

func (h *Handler) cacheKey() secretKey { return h.purposeKey(purposeCache, "pdh-cache") }

// cacheRecord: der gespeicherte Datensatz (ein Stück).
type cacheRecord struct {
	Mode        string `json:"mode"`
	Addr        string `json:"addr,omitempty"`
	User        string `json:"user,omitempty"`
	TLS         bool   `json:"tls,omitempty"`
	Instance    string `json:"instance,omitempty"`
	PasswordEnc string `json:"password_enc,omitempty"`
	Bind        string `json:"bind,omitempty"` // Ziel, für das das Kennwort gilt
}

// cacheBind: Bindung des Kennworts an Modus, Adresse und Benutzer (lokal: fest der Unix-Socket und pdh).
func cacheBind(mode, addr, user string) string {
	if mode == cacheModeLocal {
		addr, user = cacheLocalSocket, cacheLocalUser
	}
	sum := sha256.Sum256([]byte(mode + "\x00" + strings.ToLower(strings.TrimSpace(addr)) + "\x00" + strings.TrimSpace(user)))
	return hex.EncodeToString(sum[:])
}

// cacheStored: gelesene Einstellungen (Kennwort entschlüsselt, nur wenn es zum Ziel passt).
type cacheStored struct {
	Mode, Addr, User, Instance string
	TLS                        bool
	Password                   string
	HasPassword                bool
}

func (h *Handler) cacheRecordLoad(ctx context.Context) cacheRecord {
	var r cacheRecord
	if h.db == nil {
		return r
	}
	raw := h.appSetting(ctx, cacheSetConfig, "")
	if raw == "" || json.Unmarshal([]byte(raw), &r) != nil {
		return cacheRecord{}
	}
	return r
}

func (h *Handler) cacheRecordSave(ctx context.Context, r cacheRecord) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if err := h.setAppSetting(ctx, cacheSetConfig, string(b)); err != nil {
		componentLog("cache").Error().Err(err).Msg("einstellung speichern")
		return errCacheSave
	}
	return nil
}

func (h *Handler) cacheLoad(ctx context.Context) cacheStored {
	r := h.cacheRecordLoad(ctx)
	s := cacheStored{Mode: strings.ToLower(strings.TrimSpace(r.Mode)), Addr: strings.TrimSpace(r.Addr), User: strings.TrimSpace(r.User),
		TLS: r.TLS, Instance: r.Instance}
	if s.Mode != cacheModeLocal && s.Mode != cacheModeExternal {
		s.Mode = cacheModeOff
	}
	if s.Mode == cacheModeOff {
		// Aus: kein Kennwort wird benutzt; „Einschalten“ ist möglich, wenn eines für den lokalen Dienst vorliegt
		s.HasPassword = r.PasswordEnc != "" && r.Bind == cacheBind(cacheModeLocal, "", "")
		return s
	}
	if r.PasswordEnc != "" {
		s.HasPassword = true
		switch {
		case r.Bind != cacheBind(s.Mode, s.Addr, s.User):
			// Das Kennwort gehört zu einem anderen Ziel: nicht übernehmen, der Zwischenspeicher bleibt aus
			s.HasPassword = false
			if s.Mode != cacheModeOff {
				componentLog("cache").Warn().Msg("kennwort gehört zu einem anderen ziel – zwischenspeicher bleibt aus")
				s.Mode = cacheModeOff
			}
		default:
			pw, err := decryptSecret(h.cacheKey(), r.PasswordEnc)
			if err != nil {
				componentLog("cache").Warn().Msg("kennwort nicht lesbar – zwischenspeicher bleibt aus")
				s.HasPassword = false
				s.Mode = cacheModeOff
			} else {
				s.Password = pw
			}
		}
	}
	return s
}

// cacheConfig: die Verbindung, die zu den Einstellungen gehört. Lokal nur der Unix-Socket des eigenen Dienstes, extern nur
// TCP mit TLS und ohne Loopback-, Link-local- und eigene Adressen des Servers.
func cacheConfig(s cacheStored, enabled bool) cache.Config {
	c := cache.Config{Enabled: enabled, User: s.User, Password: s.Password, Instance: s.Instance}
	if s.Mode == cacheModeLocal {
		c.Socket = cacheLocalSocket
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
	sum := sha256.Sum256([]byte(fmt.Sprintf("%v|%s|%s|%s|%s|%v|%s|%s", cfg.Enabled, cfg.Socket, cfg.Addr, cfg.User, cfg.Password, cfg.TLS, cfg.Instance, s.Mode)))
	key := hex.EncodeToString(sum[:])
	cacheApplied.Lock()
	defer cacheApplied.Unlock()
	if key == cacheApplied.key {
		return
	}
	cacheApplied.key = key
	cache.Default().Configure(cfg)
	if enabled {
		componentLog("cache").Info().Str("modus", s.Mode).Msg("zwischenspeicher eingeschaltet")
	}
}

// cacheConfigOK: ist die Einstellung vollständig und zulässig? Ohne Installationskennung nie; extern nur mit TLS.
func cacheConfigOK(s cacheStored) bool {
	if !cacheInstanceRE.MatchString(s.Instance) {
		return false
	}
	if s.Mode == cacheModeLocal {
		return s.Password != ""
	}
	if s.Mode != cacheModeExternal || !s.TLS {
		return false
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

// cacheEnsureInstance liefert die Installationskennung; beim ersten Einschalten wird sie am aktiven Server angelegt und im
// selben Datensatz gespeichert. Gelingt Erzeugen, Speichern oder das Zurücklesen nicht, gibt es einen Fehler – der
// Zwischenspeicher lässt sich dann nicht einschalten (keine gemeinsame Vorgabe).
func (h *Handler) cacheEnsureInstance(ctx context.Context) (string, error) {
	if h.db == nil {
		return "", errors.New("Ohne Datenbank lässt sich der Zwischenspeicher nicht einstellen")
	}
	r := h.cacheRecordLoad(ctx)
	if cacheInstanceRE.MatchString(r.Instance) {
		return r.Instance, nil
	}
	if h.Mirror().On {
		return "", errors.New("Dieser Server ist der Spiegel. Die Kennung des Zwischenspeichers legt der aktive Server an – bitte dort zuerst einrichten.")
	}
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", errors.New("Die Kennung des Zwischenspeichers konnte nicht erzeugt werden")
	}
	r.Instance = hex.EncodeToString(b)
	if err := h.cacheRecordSave(ctx, r); err != nil {
		return "", err
	}
	if back := h.cacheRecordLoad(ctx); back.Instance != r.Instance {
		return "", errors.New("Die Kennung des Zwischenspeichers ließ sich nicht dauerhaft speichern")
	}
	return r.Instance, nil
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

// Bereiche (Generationen) des Zwischenspeichers. REGEL: Im Zwischenspeicher liegen nie Berechtigungsentscheidungen
// (Freigaben, Sicht auf Dateien, Netze innen/außen, Rechte). Dafür gibt es Wächtertests (TestNoPermissionDecisionsInCache).
// Dieses Paket legt die Grundlage; Verbraucher folgen nur für unkritische Daten.
const cacheAreaGeneral = "general"

func cacheOn() bool { return cache.Default().Enabled() }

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

// cacheTestMsg macht aus einem Fehler einen festen Text für die Anzeige. Rohe Antworten des Dienstes, Adressen und
// Zugangsdaten erscheinen nie.
func cacheTestMsg(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, cache.ErrTarget):
		return errors.New("Dieses Ziel ist nicht zulässig (Rechner im eigenen Gerät, Link-Local- und Metadaten-Adressen sind gesperrt).")
	case errors.Is(err, cache.ErrPlain):
		return errors.New("Ohne verschlüsselte Verbindung (TLS) wird nicht verbunden.")
	case errors.Is(err, cache.ErrAuth):
		return errors.New("Valkey hat die Anmeldung abgewiesen. Stimmen Benutzer und Kennwort?")
	case errors.Is(err, cache.ErrProtocol):
		return errors.New("Valkey hat unerwartet geantwortet. Ist das wirklich ein Valkey-Dienst?")
	case errors.Is(err, cache.ErrTimeout):
		return errors.New("Valkey antwortet zu langsam.")
	}
	return errors.New("Valkey ist nicht erreichbar. Läuft der Dienst, stimmen Adresse und TLS?")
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
		rec := h.cacheRecordLoad(ctx)
		rec.Mode = cacheModeOff
		if err = h.cacheRecordSave(ctx, rec); err == nil {
			msg = "Der Zwischenspeicher ist ausgeschaltet. Das PDH fragt wieder allein die Datenbank."
		}
	case mode == cacheModeLocal:
		s := h.cacheLoad(ctx)
		// Das Kennwort muss zum lokalen Dienst gehören (sonst hat der Agent es nie eingerichtet)
		stored := h.cacheRecordLoad(ctx)
		if stored.Bind != cacheBind(cacheModeLocal, "", "") || stored.PasswordEnc == "" {
			s.Password, s.HasPassword = "", false
		} else if pw, e := decryptSecret(h.cacheKey(), stored.PasswordEnc); e == nil {
			s.Password, s.HasPassword = pw, true
		}
		s.Mode = cacheModeLocal
		switch {
		case inDocker():
			err = errCacheDocker
		case !s.HasPassword || s.Password == "":
			err = errors.New("Valkey ist noch nicht eingerichtet. Bitte zuerst „Valkey installieren“ drücken.")
		default:
			var inst string
			if inst, err = h.cacheEnsureInstance(ctx); err == nil {
				s.Instance = inst
				if e := cacheTest(ctx, cacheConfig(s, true)); e != nil {
					err = fmt.Errorf("%w Wurde Valkey gerade erst eingerichtet, muss das PDH einmal neu starten (Zugriff auf den Socket; beim nächsten Update automatisch).", cacheTestMsg(e))
				} else {
					stored = h.cacheRecordLoad(ctx)
					stored.Mode = cacheModeLocal
					if err = h.cacheRecordSave(ctx, stored); err == nil {
						msg = "Der Zwischenspeicher ist eingeschaltet (Valkey auf diesem Server)."
					}
				}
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

// cacheSaveExternal: externer Valkey. TLS ist Pflicht. Das Kennwort gilt nur für das Ziel (Modus, Adresse, Benutzer), für
// das es eingegeben wurde: Ändert sich das Ziel ohne neues Kennwort, gibt es einen Fehler. Alles wird als ein Datensatz
// gespeichert, erst nach gelungener Prüfung.
func (h *Handler) cacheSaveExternal(ctx context.Context, r *http.Request, msg *string) error {
	inst, err := h.cacheEnsureInstance(ctx)
	if err != nil {
		return err
	}
	rec := h.cacheRecordLoad(ctx)
	addr := strings.TrimSpace(r.FormValue("addr"))
	user := strings.TrimSpace(r.FormValue("user"))
	tlsOn := r.FormValue("tls") == "1"
	newPass := r.FormValue("password")
	if _, _, err := cacheSplitAddr(addr); err != nil {
		return err
	}
	if !tlsOn {
		return errors.New("Für einen externen Valkey ist die verschlüsselte Verbindung (TLS) Pflicht. Bitte „Verschlüsselte Verbindung (TLS)“ ankreuzen.")
	}
	if len(user) > 64 || len(newPass) > 256 || strings.ContainsAny(user+newPass, "\r\n\x00") {
		return errors.New("Benutzer oder Kennwort enthält unzulässige Zeichen oder ist zu lang")
	}
	bind := cacheBind(cacheModeExternal, addr, user)
	next := rec
	next.Mode, next.Addr, next.User, next.TLS, next.Instance = cacheModeExternal, addr, user, tlsOn, inst
	var password string
	switch {
	case newPass != "":
		enc, e := encryptSecret(h.cacheKey(), newPass)
		if e != nil {
			return errors.New("Das Kennwort ließ sich nicht verschlüsseln")
		}
		next.PasswordEnc, next.Bind, password = enc, bind, newPass
	case rec.PasswordEnc != "" && rec.Bind == bind:
		pw, e := decryptSecret(h.cacheKey(), rec.PasswordEnc)
		if e != nil {
			return errCacheNewPass
		}
		next.PasswordEnc, next.Bind, password = rec.PasswordEnc, rec.Bind, pw
	case rec.PasswordEnc != "":
		return errCacheNewPass // anderes Ziel: das alte Kennwort wird nicht übernommen
	default:
		next.PasswordEnc, next.Bind = "", ""
	}
	s := cacheStored{Mode: cacheModeExternal, Addr: addr, User: user, TLS: tlsOn, Instance: inst, Password: password}
	if err := cacheTest(ctx, cacheConfig(s, true)); err != nil {
		return cacheTestMsg(err)
	}
	if err := h.cacheRecordSave(ctx, next); err != nil {
		return err
	}
	*msg = "Der Zwischenspeicher ist eingeschaltet (externer Valkey)."
	return nil
}

// CacheInstallWeb: POST /admin/server-config/cache/install – der Update-Agent installiert Valkey auf diesem Server
// (Betriebssystem-Paket, eigener systemd-Dienst valkey-pdh, nur Unix-Socket, ohne Speichern auf die Festplatte). Das Kennwort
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
	inst, err := h.cacheEnsureInstance(ctx)
	if err != nil {
		return err
	}
	rec := h.cacheRecordLoad(ctx)
	if rec.Mode == cacheModeExternal {
		return errors.New("Es ist ein externer Valkey eingetragen. Bitte zuerst den Zwischenspeicher ausschalten.")
	}
	localBind := cacheBind(cacheModeLocal, "", "")
	var pw string
	if rec.PasswordEnc != "" && rec.Bind == localBind {
		if p, e := decryptSecret(h.cacheKey(), rec.PasswordEnc); e == nil {
			pw = p
		}
	}
	if pw == "" {
		if h.Mirror().On {
			return errors.New("Dieser Server ist der Spiegel. Das Kennwort für Valkey legt der aktive Server an – bitte dort zuerst „Valkey installieren“ drücken.")
		}
		if pw, err = cacheNewPassword(); err != nil {
			return errors.New("Kennwort konnte nicht erzeugt werden")
		}
		enc, e := encryptSecret(h.cacheKey(), pw)
		if e != nil {
			return errors.New("Das Kennwort ließ sich nicht verschlüsseln")
		}
		// Das neue lokale Kennwort ersetzt ein Kennwort eines anderen Ziels; der Betrieb bleibt solange aus
		next := rec
		next.Mode, next.PasswordEnc, next.Bind, next.Addr, next.User, next.TLS = cacheModeOff, enc, localBind, "", "", false
		if err = h.cacheRecordSave(ctx, next); err != nil {
			return err
		}
	}
	actx, cancel := context.WithTimeout(ctx, cacheAgentTimeout)
	defer cancel()
	e := h.agentJSON(actx, http.MethodPost, "/v1/valkey/install", map[string]any{"password": pw, "instance": inst}, nil)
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

// cacheFlushAll entwertet alle Bereiche (Berechtigungsentscheidungen liegen nie im Zwischenspeicher).
func cacheFlushAll(ctx context.Context) error {
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*cache.DefaultBudget)
	defer cancel()
	var first error
	for _, a := range []string{cacheAreaGeneral} {
		if err := cache.Default().Bump(cctx, a); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// cacheAfterRestore: nach dem Zurückspielen der Datenbank gelten alle Abschriften als ungültig (Festlegung des Anwenders
// 19.12.2026; ein Update startet das PDH neu – jeder Start und jede Neueinrichtung beginnt mit einem eigenen Namensraum).
// Danach werden die Einstellungen neu gelesen, denn die Sicherung bringt ihre eigenen mit. Fehler hier stören nie.
func (h *Handler) cacheAfterRestore(ctx context.Context) {
	if cache.Default().Enabled() {
		if err := cacheFlushAll(ctx); err != nil {
			componentLog("cache").Warn().Msg("zwischenspeicher nach wiederherstellung nicht geleert")
		}
	}
	cacheApplied.Lock()
	cacheApplied.key = "" // erzwingt die Neueinrichtung (und damit einen frischen Namensraum)
	cacheApplied.Unlock()
	h.cacheReload(context.WithoutCancel(ctx))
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
			rec := h.cacheRecordLoad(ctx)
				rec.Mode = cacheModeOff
				if e := h.cacheRecordSave(ctx, rec); e != nil {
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

// Serverauslastung (serverload_*.go): nur Zustand und Messwerte, nie Inhalte. Der Zugriff bleibt in dieser Datei
// (TestNoPermissionDecisionsInCache).
type loadCacheStatus = cache.Status

func loadCacheEnabled() bool { return cache.Default().Enabled() }

func loadCacheStatusNow(ctx context.Context) loadCacheStatus { return cache.Default().Status(ctx) }
