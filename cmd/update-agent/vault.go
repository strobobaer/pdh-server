package main

// Kennwort-Tresor (Vaultwarden) als abschaltbarer Zusatzdienst, Etappe 1 (Entwurf
// docs/superpowers/specs/2026-12-29-kennwort-tresor-design.md). Muster wie Valkey: POST startet einen Auftrag im
// Hintergrund (202), GET /v1/vault/status liefert Zustand und Verlauf.
//
//	GET  /v1/vault/status
//	POST /v1/vault/setup    {name, admin_token, rev, smtp{…}}  einrichten oder Einstellungen ändern (Dienst nur lokal)
//	POST /v1/vault/testmail {admin_token, to}             Testmail; ihr Erfolg gilt nur für genau diese SMTP-Angaben
//	POST /v1/vault/enable                                 nginx-Seite anlegen, Sperre prüfen
//	POST /v1/vault/disable                                Seite weg, Dienst aus, Daten bleiben
//	POST /v1/vault/update   {version}                     sichern, tauschen, prüfen, sonst zurück
//	POST /v1/vault/backup | restore {backup} | check | remove
//	POST /v1/vault/tunnel/open | tunnel/close             Eingang für den Cloudflare-Tunnel (vault_tunnel.go)
//
// Der Agent speichert keinen Admin-Schlüssel (nur den Argon2id-Prüfwert in tresor.env) und gibt nie Antworttexte des
// Tresors weiter, die Geheimnisse enthalten könnten.

import (
	"context"
	cryptorand "crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/mail"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/argon2"

	"pdh/internal/core/vaultdist"
	"pdh/internal/core/vaultnode"
	"pdh/internal/core/vaultpeople"
)

const (
	vaultUnsupportedMsg = "Den Kennwort-Tresor gibt es nur bei systemd-Installationen (Docker ist das Testsystem)"

	vaultUnitPath = "/etc/systemd/system/pdh-tresor.service"
	vaultEnvPath  = "/etc/pdh-tresor/tresor.env"
	vaultOptDir   = "/opt/pdh-tresor"
	vaultMetaDir  = "/var/lib/pdh-tresor-meta"
	vaultTrustDir = vaultOptDir + "/.sigstore" // nie im Ordner des Besitznachweises: der darf vor dem Einrichten nicht da sein
	vaultBakDir   = "/var/lib/pdh-tresor-sicherung"
	vaultPortFrom = 8222
	vaultPortTo   = 8299
)

// vaultRuntime: Zustand und Test-Haken. Leer = Betrieb.
type vaultRuntime struct {
	job     haJob
	rec     vaultJobRec                // gehört dem laufenden Auftrag
	release func()                     // gemeinsame Sperre; job.mu
	recheck atomic.Bool                // nginx wurde neu geladen: Sperre bald prüfen
	resumed atomic.Bool                // der Auftrag von vor dem Start ist aufgenommen
	mu      sync.Mutex                 // Zustandsdatei
	unsaved atomic.Pointer[vaultState] // gilt, solange sich die Datei nicht schreiben lässt
	root    string                     // Tests: Präfix vor allen Pfaden
	run     func(ctx context.Context, script string, env map[string]string, stdin string, out io.Writer) error
	fetch   func(ctx context.Context, version string, out io.Writer) error
	latest  func(ctx context.Context) (string, error)
	active  func(ctx context.Context) bool
	probe   func(ctx context.Context, name string, port int) vaultGate
	role    func(ctx context.Context) (vaultRole, haVerbund)
	db      func(ctx context.Context) (vaultnode.DB, error)
	dbSet   func(ctx context.Context, comment string) error
	since   atomic.Int64 // Beginn des laufenden Auftrags (Unix-Zeit)
	pair    atomic.Bool  // im Verbund: kürzerer Takt
	reach   func(ctx context.Context, name string) bool
	tunUp   func(ctx context.Context, port int, name string) bool // antwortet der Eingang des Tunnels?
	fails   atomic.Pointer[vaultFails]
	api     func(port int) string // Basisadresse des Dienstes
	cookie  vaultCookie
	org     vaultOrgLogin
	people  sync.Mutex // Wege aus vault_people.go: immer nur einer
}

// vaultState liegt in zustand.json neben dem Besitznachweis (nur root lesbar, keine Geheimnisse).
type vaultState struct {
	Name      string    `json:"name"`       // eigene Unteradresse
	Rev       string    `json:"rev"`        // Kennung der übernommenen Angaben (vergibt das PDH)
	MailRev   string    `json:"mail_rev"`   // zufällige Kennung der geltenden Mail-Angaben
	TestRev   string    `json:"test_rev"`   // … mit denen zuletzt eine Testmail gelang
	TestAt    time.Time `json:"test_at"`    //
	Live      bool      `json:"live"`       // nginx-Seite ist da
	GateAt    time.Time `json:"gate_at"`    // letzte Sperrprüfung
	GateErr   string    `json:"gate_err"`   // Grund, wenn nicht bestanden
	GateOpen  bool      `json:"gate_open"`  // Sperre war offen (bleibt bis zum nächsten Einschalten)
	GateHow   string    `json:"gate_how"`   // was danach gemessen wurde: vaultShut…
	Autostart bool      `json:"autostart"`  // gestoppt, startet aber mit dem Server wieder: noch herausnehmen
	Latest    string    `json:"latest"`     //
	LatestAt  time.Time `json:"latest_at"`  // zuletzt abgefragt
	LatestErr string    `json:"latest_err"` //
	NewSince  time.Time `json:"new_since"`  // seit wann eine neuere Version bekannt ist
	BackupAt  time.Time `json:"backup_at"`
	BackupErr string    `json:"backup_err"`
	Halt      bool      `json:"halt,omitempty"`     // abschalten verlangt, der Dienst läuft aber noch
	Nr        int64     `json:"nr,omitempty"`       // Zähler des Stands in der Datenbank (vaultnode.Stand)
	Unsent    bool      `json:"unsent,omitempty"`   // der eigene Stand ist dort noch nicht vermerkt
	Off       bool      `json:"off,omitempty"`      // … und zwar das Abschalten
	Env       string    `json:"env,omitempty"`      // Prüfsumme der geltenden tresor.env
	Next      string    `json:"next,omitempty"`     // dem anderen Server angekündigte Version
	Passive   bool      `json:"passive,omitempty"`  // war zuletzt der passive Server
	MovedAt   time.Time `json:"moved_at,omitzero"`  // zuletzt übernommen
	Missing   int       `json:"missing,omitempty"`  // Anhänge ohne Datei nach einem Wechsel
	UnitRev   string    `json:"unit_rev,omitempty"` // Fassung von Einheit und Startprüfung
	Note      string    `json:"note,omitempty"`     // Hinweis zum Zustand selbst; weg nach der nächsten Testmail
	// Eingang des Cloudflare-Tunnels: nur an diesem Server und in dieser Amtszeit, deshalb nie in der Datenbank
	Tunnel     int    `json:"tunnel,omitempty"`
	TunnelTerm uint64 `json:"tunnel_term,omitempty"`
}

func (st vaultState) mailOK() bool { return st.MailRev != "" && st.MailRev == st.TestRev }

func (a *updateAgent) vaultPath(p string) string {
	if a.vault.root != "" {
		return filepath.Join(a.vault.root, filepath.FromSlash(p))
	}
	return a.hp(p)
}

// vaultRead liest den Zustand. Ist die Datei beschädigt oder fehlt sie, kommt das Wichtigste aus den Einstellungen des
// Dienstes und den nginx-Seiten: Ein offener Zugang wird so weiter geprüft. bad nennt den Grund für die Karte.
func (a *updateAgent) vaultRead() (st vaultState, bad, err error) {
	if p := a.vault.unsaved.Load(); p != nil {
		return *p, nil, nil
	}
	b, err := os.ReadFile(a.vaultPath(vaultMetaDir + "/zustand.json"))
	missing := errors.Is(err, os.ErrNotExist)
	if err != nil && !missing {
		return a.vaultDerive(), errors.New("Der gespeicherte Zustand des Tresors ist nicht lesbar"), err
	}
	if !missing && json.Unmarshal(b, &st) == nil {
		return st, nil, nil
	}
	if missing {
		return a.vaultDerive(), nil, nil
	}
	return a.vaultDerive(), errors.New("Der gespeicherte Zustand des Tresors war beschädigt und wurde aus den Einstellungen des Servers neu gebildet. Bitte die Testmail wiederholen."), nil
}

var vaultDomainRe = regexp.MustCompile(`(?m)^DOMAIN="https://([a-z0-9.-]+)"$`)

func (a *updateAgent) vaultDerive() (st vaultState) {
	if b, err := os.ReadFile(a.vaultPath(vaultEnvPath)); err == nil {
		if m := vaultDomainRe.FindSubmatch(b); m != nil {
			st.Name = string(m[1])
		}
	}
	st.Live = len(a.vaultOwnSites()) > 0
	st.Tunnel = a.vaultTunnelPort()
	return st
}

func (a *updateAgent) vaultLoad() vaultState {
	st, _, _ := a.vaultRead()
	return st
}

var errVaultUnsaved = errors.New("der Zustand des Tresors ließ sich nicht speichern")

// vaultChange liest, ändert und schreibt den Zustand in einem Zug. Geht das Schreiben nicht, gilt die Änderung trotzdem bis
// zum Neustart des Agenten, und die nächste Änderung schreibt sie mit.
func (a *updateAgent) vaultChange(f func(*vaultState)) error {
	a.vault.mu.Lock()
	defer a.vault.mu.Unlock()
	st, bad, err := a.vaultRead()
	if err != nil { // nicht mit einem geratenen Stand überschreiben
		return errors.New("der Zustand des Tresors ist nicht lesbar")
	}
	if bad != nil {
		log.Printf("kennwort-tresor: %v", bad)
		st.Note = bad.Error()
	}
	f(&st)
	b, _ := json.MarshalIndent(st, "", "  ")
	if err := vaultWriteFile(a.vaultPath(vaultMetaDir+"/zustand.json"), b); err != nil {
		a.vault.unsaved.Store(&st)
		return errVaultUnsaved
	}
	a.vault.unsaved.Store(nil)
	return nil
}

func (a *updateAgent) vaultExists(p string) bool {
	_, err := os.Stat(a.vaultPath(p))
	return err == nil
}

// vaultInstalled: vom PDH eingerichtet und nicht entfernt.
func (a *updateAgent) vaultInstalled() bool {
	return a.vaultExists(vaultMetaDir+"/managed") && a.vaultExists(vaultUnitPath)
}

func (a *updateAgent) vaultCurrent() string {
	l, err := os.Readlink(a.vaultPath(vaultOptDir + "/current"))
	if err != nil || !vaultdist.ValidVersion(filepath.Base(l)) {
		return ""
	}
	return filepath.Base(l)
}

var vaultPortRe = regexp.MustCompile(`(?m)^ROCKET_PORT="(\d+)"$`)

func (a *updateAgent) vaultPort() int {
	b, err := os.ReadFile(a.vaultPath(vaultEnvPath))
	if err != nil {
		return 0
	}
	m := vaultPortRe.FindSubmatch(b)
	if m == nil {
		return 0
	}
	n, _ := strconv.Atoi(string(m[1]))
	return n
}

func (a *updateAgent) vaultFreePort() (int, error) {
	if p := a.vaultPort(); p != 0 {
		return p, nil
	}
	for p := vaultPortFrom; p <= vaultPortTo; p++ {
		l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(p)))
		if err != nil {
			continue
		}
		_ = l.Close()
		return p, nil
	}
	return 0, errors.New("zwischen 8222 und 8299 ist kein Anschluss frei")
}

func (a *updateAgent) vaultActive(ctx context.Context) bool {
	if a.vault.active != nil {
		return a.vault.active(ctx)
	}
	out, _ := a.certRun(ctx, "systemctl", "is-active", "pdh-tresor.service")
	return strings.TrimSpace(out) == "active"
}

// ── Eingaben ──────────────────────────────────────────────────────────────

type vaultSMTP struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Security string `json:"security"` // starttls | force_tls
	User     string `json:"user"`
	Password string `json:"password"`
	From     string `json:"from"`
	FromName string `json:"from_name"`
}

// vaultMailLines: die Mail-Angaben aus tresor.env. Bleiben sie gleich, gilt die bestandene Testmail weiter.
func vaultMailLines(env string) string {
	var out []string
	for _, l := range strings.Split(strings.ReplaceAll(env, "\r", ""), "\n") {
		if strings.HasPrefix(l, "SMTP_") {
			out = append(out, l)
		}
	}
	slices.Sort(out)
	return strings.Join(out, "\n")
}

var vaultTokenRe = regexp.MustCompile(`^[A-Za-z0-9_-]{40,128}$`)

var vaultRevRe = regexp.MustCompile(`^[0-9a-f]{0,64}$`)

func vaultPlain(s string, max int) bool {
	if len(s) > max {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f || r == 0xfffd {
			return false
		}
	}
	return true
}

func vaultMailOK(s string) bool {
	ad, err := mail.ParseAddress(s)
	return err == nil && ad.Address == s && len(s) <= 254 && vaultPlain(s, 254)
}

func (s vaultSMTP) check() error {
	switch {
	case !certValidName(strings.ToLower(s.Host)) || !strings.Contains(s.Host, "."):
		return errors.New("Der Mail-Server braucht einen vollständigen Namen, z. B. smtp.example.org")
	case s.Port < 1 || s.Port > 65535:
		return errors.New("Der Anschluss des Mail-Servers ist ungültig")
	case s.Security != "starttls" && s.Security != "force_tls":
		return errors.New("Ohne Verschlüsselung verschickt der Tresor keine Mails (STARTTLS oder TLS wählen)")
	case !vaultMailOK(s.From):
		return errors.New("Die Absenderadresse ist ungültig")
	case s.User == "" || !vaultPlain(s.User, 254) || s.Password == "" || !vaultPlain(s.Password, 512):
		return errors.New("Benutzer und Kennwort des Postfachs fehlen oder enthalten unzulässige Zeichen")
	case !vaultPlain(s.FromName, 80):
		return errors.New("Der Absendername ist ungültig")
	}
	return nil
}

// vaultEnvQuote: Wert für EnvironmentFile. In doppelten Anführungszeichen gelten nur \ " ` und $ als besonders.
func vaultEnvQuote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "`", "\\`", `$`, `\$`).Replace(s) + `"`
}

// vaultPHC: Argon2id-Prüfwert des Admin-Schlüssels (OWASP-Vorgabe; der Schlüssel selbst ist zufällig und lang).
func vaultPHC(token string) string {
	salt := make([]byte, 16)
	_, _ = cryptorand.Read(salt)
	k := argon2.IDKey([]byte(token), salt, 2, 19456, 1, 32)
	e := base64.RawStdEncoding.EncodeToString
	return "$argon2id$v=19$m=19456,t=2,p=1$" + e(salt) + "$" + e(k)
}

// vaultEnvFile: feste Einstellungen (Entwurf Abschnitt 4). DATABASE_URL ergänzt das Skript auf dem Host.
func vaultEnvFile(name string, port int, token string, m vaultSMTP, owners []string) string {
	creators := "none"
	if len(owners) > 0 {
		creators = strings.Join(owners, ",")
	}
	fromName := m.FromName
	if fromName == "" {
		fromName = "Kennwort-Tresor"
	}
	kv := [][2]string{
		{"DOMAIN", "https://" + name},
		{"ROCKET_ADDRESS", "127.0.0.1"},
		{"ROCKET_PORT", strconv.Itoa(port)},
		{"IP_HEADER", "X-Real-IP"}, // setzt immer nginx
		{"DATA_FOLDER", "/var/lib/pdh-tresor"},
		{"WEB_VAULT_FOLDER", vaultOptDir + "/current/web-vault"},
		{"CONFIG_FILE", "/etc/pdh-tresor/config.json"}, // für den Dienst nicht schreibbar: es gilt nur diese Datei
		{"ADMIN_TOKEN", vaultPHC(token)},
		{"SIGNUPS_ALLOWED", "false"}, // Konten nur auf Einladung
		{"INVITATIONS_ALLOWED", "true"},
		{"ORG_CREATION_USERS", creators}, // die Organisation legen nur Hauptverwalter an
		{"ORG_GROUPS_ENABLED", "true"}, // je Abteilung eine Gruppe
		{"SHOW_PASSWORD_HINT", "false"},
		{"PASSWORD_HINTS_ALLOWED", "false"},
		{"ICON_SERVICE", "internal"},
		{"DISABLE_ICON_DOWNLOAD", "true"}, // Symbole aus dem Internet verraten besuchte Seiten
		{"PUSH_ENABLED", "false"},
		{"USER_ATTACHMENT_LIMIT", "0"}, // Anhänge vorerst aus
		{"ORG_ATTACHMENT_LIMIT", "0"},
		{"USER_SEND_LIMIT", "0"}, // Dateien zum Weitergeben („Sends“) sind Anhänge: ebenfalls aus
		{"LOGIN_RATELIMIT_SECONDS", "60"},
		{"LOGIN_RATELIMIT_MAX_BURST", "10"},
		{"ADMIN_RATELIMIT_SECONDS", "300"},
		{"ADMIN_RATELIMIT_MAX_BURST", "3"},
		{"LOG_LEVEL", "info"},
		{"EXTENDED_LOGGING", "true"},
		{"INVITATION_ORG_NAME", "Kennwort-Tresor"},
		{"SMTP_HOST", strings.ToLower(m.Host)},
		{"SMTP_PORT", strconv.Itoa(m.Port)},
		{"SMTP_SECURITY", m.Security},
		{"SMTP_USERNAME", m.User},
		{"SMTP_PASSWORD", m.Password},
		{"SMTP_FROM", m.From},
		{"SMTP_FROM_NAME", fromName},
		{"SMTP_TIMEOUT", "15"},
	}
	var b strings.Builder
	for _, p := range kv {
		b.WriteString(p[0] + "=" + vaultEnvQuote(p[1]) + "\n")
	}
	return b.String()
}

// ── Programm ──────────────────────────────────────────────────────────────

func (a *updateAgent) vaultSource(out io.Writer) *vaultdist.Source {
	return &vaultdist.Source{Client: svcGuardedClient(20 * time.Minute), Arch: runtime.GOARCH,
		Trust: vaultdist.SigstoreTrust(a.vaultPath(vaultTrustDir)),
		Log:   func(f string, v ...any) { fmt.Fprintf(out, f+"\n", v...) }}
}

// vaultFetch lädt und prüft das Programm. Beim ersten Einrichten gehört der Ordner nur dann dem PDH, wenn es ihn angelegt hat.
func (a *updateAgent) vaultFetch(ctx context.Context, version string, out io.Writer) error {
	mark := vaultOptDir + "/.pdh"
	if !a.vaultExists(vaultMetaDir+"/managed") && a.vaultExists(vaultOptDir) && !a.vaultExists(mark) {
		return errors.New(vaultOptDir + " existiert und gehört nicht zum PDH. Es wurde nichts verändert.")
	}
	if err := os.MkdirAll(a.vaultPath(vaultOptDir), 0o755); err != nil {
		return errors.New("Der Ordner für das Programm ließ sich nicht anlegen")
	}
	if err := os.WriteFile(a.vaultPath(mark), []byte("PDH-verwaltet: pdh-tresor\n"), 0o644); err != nil {
		return errors.New("Der Ordner für das Programm ließ sich nicht anlegen")
	}
	if a.vault.fetch != nil {
		return a.vault.fetch(ctx, version, out)
	}
	_, err := a.vaultSource(out).Fetch(ctx, version, a.vaultPath(vaultOptDir))
	return err
}

func (a *updateAgent) vaultLatest(ctx context.Context) (string, error) {
	if a.vault.latest != nil {
		return a.vault.latest(ctx)
	}
	return a.vaultSource(io.Discard).Latest(ctx)
}

// ── Schnittstelle ─────────────────────────────────────────────────────────

func (a *updateAgent) vaultRoutes(mux *http.ServeMux) {
	h := func(p string, f http.HandlerFunc) {
		mux.Handle(p, a.authorized(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !a.drSupported() {
				drRefuse(w, vaultUnsupportedMsg)
				return
			}
			f(w, r)
		})))
	}
	h("GET /v1/vault/status", a.vaultStatusHandler)
	h("POST /v1/vault/setup", a.vaultSetupHandler)
	h("POST /v1/vault/testmail", a.vaultTestmailHandler)
	h("POST /v1/vault/enable", a.vaultEnableHandler)
	h("POST /v1/vault/disable", a.vaultDisableHandler)
	h("POST /v1/vault/update", a.vaultUpdateHandler)
	h("POST /v1/vault/backup", a.vaultBackupHandler)
	h("POST /v1/vault/restore", a.vaultRestoreHandler)
	h("POST /v1/vault/check", a.vaultCheckHandler)
	h("POST /v1/vault/remove", a.vaultRemoveHandler)
	h("POST /v1/vault/tunnel/open", a.vaultTunnelOpenHandler)
	h("POST /v1/vault/tunnel/close", a.vaultTunnelCloseHandler)
	a.vaultPeopleRoutes(h)
}

type vaultRequest struct {
	Name       string    `json:"name"`
	AdminToken string    `json:"admin_token"`
	Rev        string    `json:"rev"`
	SMTP       vaultSMTP `json:"smtp"`
	To         string    `json:"to"`
	Version    string    `json:"version"`
	Backup     string    `json:"backup"`
	Owners     []string  `json:"owners"` // Adressen der Hauptverwalter
}

func vaultBad(w http.ResponseWriter, code int, msg string) {
	writeMountJSON(w, code, map[string]any{"ok": false, "error": msg})
}

func vaultRead(w http.ResponseWriter, r *http.Request) (vaultRequest, bool) {
	var req vaultRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		vaultBad(w, http.StatusBadRequest, "ungültige Anfrage")
		return req, false
	}
	return req, true
}

// vaultStart: Auftrag im Hintergrund, sofort 202.
func (a *updateAgent) vaultStart(w http.ResponseWriter, rec vaultJobRec, f func(ctx context.Context, out io.Writer) error) {
	if err := a.vaultMay(context.Background()); err != nil && rec.Kind != "disable" && rec.Kind != "tunnel-zu" { // Schließen geht immer
		vaultBad(w, http.StatusConflict, err.Error())
		return
	}
	if err := a.vaultBegin(); err != nil {
		vaultBad(w, http.StatusConflict, err.Error())
		return
	}
	// Kurz nach dem Start des Agenten: Der alte Auftrag geht vor, sonst ginge sein Vermerk verloren
	if old, ok := a.vaultUnfinished(); ok {
		go a.vaultResumeJob(old)
		vaultBad(w, http.StatusConflict, "Ein unterbrochener Auftrag ("+old.What+") wird zuerst zu Ende geführt. Bitte danach erneut versuchen.")
		return
	}
	go func() { _ = a.vaultRunJob(rec, f) }()
	writeMountJSON(w, http.StatusAccepted, map[string]any{"ok": true})
}

func (a *updateAgent) vaultNeed(w http.ResponseWriter) bool {
	if !a.vaultInstalled() {
		vaultBad(w, http.StatusConflict, "Der Kennwort-Tresor ist auf diesem Server nicht eingerichtet")
		return false
	}
	return true
}

func (a *updateAgent) vaultSetupHandler(w http.ResponseWriter, r *http.Request) {
	req, ok := vaultRead(w, r)
	if !ok {
		return
	}
	if !certValidName(req.Name) || strings.Count(req.Name, ".") < 2 {
		vaultBad(w, http.StatusBadRequest, "Der Tresor braucht eine eigene Unteradresse in Kleinbuchstaben, z. B. tresor.example.org")
		return
	}
	if !vaultTokenRe.MatchString(req.AdminToken) {
		vaultBad(w, http.StatusBadRequest, "ungültiger Admin-Schlüssel")
		return
	}
	if !vaultRevRe.MatchString(req.Rev) {
		vaultBad(w, http.StatusBadRequest, "ungültige Kennung der Angaben")
		return
	}
	if len(req.Owners) > 20 || slices.ContainsFunc(req.Owners, func(e string) bool { return e == "" || vaultpeople.Email(e) != e }) {
		vaultBad(w, http.StatusBadRequest, "Die Adresse eines Hauptverwalters ist ungültig")
		return
	}
	if err := req.SMTP.check(); err != nil {
		vaultBad(w, http.StatusBadRequest, err.Error())
		return
	}
	if st := a.vaultLoad(); st.Live && st.Name != req.Name {
		vaultBad(w, http.StatusConflict, "Zum Ändern der Adresse den Tresor zuerst abschalten")
		return
	}
	a.vaultStart(w, vaultJobRec{What: "Einrichten", Kind: "setup", Name: req.Name, Rev: req.Rev}, func(ctx context.Context, out io.Writer) error {
		v := a.vaultCurrent()
		fresh := v == "" || !a.vaultInstalled()
		if fresh {
			var err error
			fmt.Fprintln(out, "### Neueste Version beim Hersteller abfragen")
			if v, err = a.vaultLatest(ctx); err != nil {
				return err
			}
			if err := a.vaultFetch(ctx, v, out); err != nil {
				return err
			}
		}
		if err := a.vaultMay(ctx); err != nil { // das Laden kann Minuten dauern
			return err
		}
		port, err := a.vaultFreePort()
		if err != nil {
			return err
		}
		env := vaultEnvFile(req.Name, port, req.AdminToken, req.SMTP, req.Owners)
		rec := &a.vault.rec
		if old, err := os.ReadFile(a.vaultPath(vaultEnvPath)); err == nil && vaultMailLines(string(old)) == vaultMailLines(env) {
			rec.MailRev = a.vaultLoad().MailRev
		}
		if rec.MailRev == "" {
			rec.MailRev = cryptorand.Text()
		}
		if fresh {
			rec.Version = v
		}
		a.vault.cookie.drop()
		a.vault.people.Lock() // nicht mitten in eine Einladung hinein
		defer a.vault.people.Unlock()
		if err := a.vaultExec(ctx, vaultInstallInner, map[string]string{"PDH_TRESOR_VERSION": v, "PDH_TRESOR_PORT": strconv.Itoa(port)}, env, out); err != nil {
			return err
		}
		return a.vaultSetupDone(*rec)
	})
}

func (a *updateAgent) vaultSetupDone(rec vaultJobRec) error {
	sum, rev := a.vaultEnvSum(), vaultUnitRev()
	return a.vaultChange(func(st *vaultState) {
		st.Name, st.Rev, st.MailRev, st.Autostart, st.Halt, st.Off = rec.Name, rec.Rev, rec.MailRev, false, false, false
		st.Env, st.UnitRev, st.Passive = sum, rev, false
		if rec.Version != "" {
			st.Latest, st.LatestAt = rec.Version, time.Now()
		}
	})
}

func (a *updateAgent) vaultTestmailHandler(w http.ResponseWriter, r *http.Request) {
	req, ok := vaultRead(w, r)
	if !ok || !a.vaultNeed(w) {
		return
	}
	if !vaultMailOK(req.To) || !vaultTokenRe.MatchString(req.AdminToken) {
		vaultBad(w, http.StatusBadRequest, "Die Empfängeradresse ist ungültig")
		return
	}
	a.vaultStart(w, vaultJobRec{What: "Testmail", Kind: "testmail"}, func(ctx context.Context, out io.Writer) error {
		rev := a.vaultLoad().MailRev
		if err := a.vaultSendTest(ctx, req.AdminToken, req.To); err != nil {
			return err
		}
		fmt.Fprintln(out, "### Der Mail-Server hat die Testmail angenommen")
		return a.vaultChange(func(st *vaultState) { st.TestRev, st.TestAt, st.Note = rev, time.Now(), "" })
	})
}

func (a *updateAgent) vaultEnableHandler(w http.ResponseWriter, r *http.Request) {
	if !a.vaultNeed(w) {
		return
	}
	st := a.vaultLoad()
	if st.Name == "" || !st.mailOK() {
		vaultBad(w, http.StatusConflict, "Vor dem Einschalten muss eine Testmail mit den eingetragenen Mail-Angaben gelungen sein")
		return
	}
	a.vaultStart(w, vaultJobRec{What: "Einschalten", Kind: "enable", Name: st.Name}, func(ctx context.Context, out io.Writer) error {
		if err := a.vaultMay(ctx); err != nil {
			return err
		}
		if err := a.vaultExec(ctx, vaultStartInner, nil, "", out); err != nil {
			return err
		}
		return a.vaultOpen(ctx, st.Name, out)
	})
}

func (a *updateAgent) vaultDisableHandler(w http.ResponseWriter, _ *http.Request) {
	if !a.vaultNeed(w) {
		return
	}
	a.vaultStart(w, vaultJobRec{What: "Abschalten", Kind: "disable"}, a.vaultDisable)
}

// vaultDisable stoppt den Dienst in jedem Fall; was an nginx nicht ging, kommt danach zur Sprache.
func (a *updateAgent) vaultDisable(ctx context.Context, out io.Writer) error {
	how, err := a.vaultShut(ctx, out, true)
	switch {
	case how == vaultShutOpen:
		return errors.New("Der Dienst lässt sich nicht stoppen, der Tresor ist weiter erreichbar")
	case how == vaultShutClosed:
		return errors.New("Der Zugang ist geschlossen, der Dienst lässt sich aber nicht stoppen. Das PDH versucht es weiter")
	case err != nil:
		return fmt.Errorf("Der Dienst ist gestoppt, niemand erreicht den Tresor mehr. Offen ist noch: %w. Das PDH versucht es weiter", err)
	}
	if err := a.vaultPush(ctx, true); errors.Is(err, errVaultDB) {
		return fmt.Errorf("Der Dienst ist gestoppt, niemand erreicht den Tresor mehr. Offen ist noch: %w. Das PDH versucht es weiter", err)
	}
	fmt.Fprintln(out, "### Datenbank, Dateien und Sicherungen bleiben.")
	return nil
}

func (a *updateAgent) vaultRemoveHandler(w http.ResponseWriter, _ *http.Request) {
	a.vaultStart(w, vaultJobRec{What: "Entfernen", Kind: "remove"}, func(ctx context.Context, out io.Writer) error {
		if a.vaultInstalled() {
			how, err := a.vaultShut(ctx, out, false)
			if err != nil {
				return fmt.Errorf("Es wurde nichts entfernt: %w. %s", err, vaultShutText(how))
			}
			if how == vaultShutOpen {
				return errors.New("Es wurde nichts entfernt. " + vaultShutText(how))
			}
		}
		a.vault.cookie.drop()
		a.vault.people.Lock() // eine laufende Handlung an einem Konto endet zuerst (höchstens 90 Sekunden)
		defer a.vault.people.Unlock()
		if err := a.vaultExec(ctx, vaultRemoveInner, nil, "", out); err != nil {
			return err
		}
		return a.vaultRemoveDone()
	})
}

// vaultRemoveDone: Name und Mail-Angaben gelten nach einem neuen Einrichten nicht weiter.
func (a *updateAgent) vaultRemoveDone() error {
	if !a.vaultExists(vaultMetaDir) {
		return nil
	}
	return a.vaultChange(func(st *vaultState) { *st = vaultState{BackupAt: st.BackupAt, Nr: st.Nr} })
}

func (a *updateAgent) vaultUpdateHandler(w http.ResponseWriter, r *http.Request) {
	req, ok := vaultRead(w, r)
	if !ok || !a.vaultNeed(w) {
		return
	}
	cur := a.vaultCurrent()
	if !vaultdist.ValidVersion(req.Version) || vaultdist.Compare(req.Version, cur) <= 0 {
		vaultBad(w, http.StatusBadRequest, "Nur eine neuere Version der Reihe 1.x lässt sich einspielen. Zurück geht es über eine Sicherung.")
		return
	}
	a.vaultStart(w, vaultJobRec{What: "Update auf " + req.Version, Kind: "update", Version: req.Version}, func(ctx context.Context, out io.Writer) error {
		if err := a.vaultFetch(ctx, req.Version, out); err != nil {
			return err
		}
		if err := a.vaultAnnounce(ctx, req.Version, out); err != nil {
			return err
		}
		if err := a.vaultMay(ctx); err != nil {
			return err
		}
		a.vault.cookie.drop()
		a.vault.people.Lock() // eine laufende Handlung an einem Konto endet zuerst (höchstens 90 Sekunden)
		defer a.vault.people.Unlock()
		if err := a.vaultExec(ctx, vaultUpdateInner, map[string]string{"PDH_TRESOR_VERSION": req.Version}, "", out); err != nil {
			return err
		}
		return a.vaultUpdateDone(ctx, req.Version, out)
	})
}

func (a *updateAgent) vaultUpdateDone(ctx context.Context, version string, out io.Writer) error {
	if err := a.vaultChange(func(st *vaultState) {
		if vaultdist.Compare(st.Latest, version) <= 0 {
			st.NewSince = time.Time{}
		}
	}); err != nil {
		return err
	}
	if a.vaultLoad().Live {
		return a.vaultGateCheck(ctx, out)
	}
	return nil
}

func (a *updateAgent) vaultBackupHandler(w http.ResponseWriter, _ *http.Request) {
	if !a.vaultNeed(w) {
		return
	}
	a.vaultStart(w, vaultJobRec{What: "Sicherung", Kind: "backup"}, func(ctx context.Context, out io.Writer) error { return a.vaultBackup(ctx, "hand", out) })
}

func (a *updateAgent) vaultBackup(ctx context.Context, art string, out io.Writer) error {
	return a.vaultBackupDone(a.vaultExec(ctx, vaultBackupInner, map[string]string{"PDH_TRESOR_ARG": art}, "", out))
}

func (a *updateAgent) vaultBackupDone(err error) error {
	cerr := a.vaultChange(func(st *vaultState) {
		if err != nil {
			st.BackupErr = vaultJobError(err, a.vaultLog())
			return
		}
		st.BackupAt, st.BackupErr = time.Now(), ""
	})
	if err == nil {
		err = cerr
	}
	return err
}

func (a *updateAgent) vaultRestoreHandler(w http.ResponseWriter, r *http.Request) {
	req, ok := vaultRead(w, r)
	if !ok || !a.vaultNeed(w) {
		return
	}
	if !slices.ContainsFunc(a.vaultBackups(), func(b vaultBackupInfo) bool { return b.ID == req.Backup }) {
		vaultBad(w, http.StatusBadRequest, "Diese Sicherung gibt es nicht")
		return
	}
	a.vaultStart(w, vaultJobRec{What: "Rückspielen", Kind: "restore"}, func(ctx context.Context, out io.Writer) error {
		a.vault.cookie.drop()
		a.vault.people.Lock() // eine laufende Handlung an einem Konto endet zuerst (höchstens 90 Sekunden)
		defer a.vault.people.Unlock()
		return a.vaultExec(ctx, vaultRestoreInner, map[string]string{"PDH_TRESOR_ARG": req.Backup}, "", out)
	})
}

func (a *updateAgent) vaultCheckHandler(w http.ResponseWriter, _ *http.Request) {
	if !a.vaultNeed(w) {
		return
	}
	a.vaultStart(w, vaultJobRec{What: "Prüfen", Kind: "gate"}, func(ctx context.Context, out io.Writer) error {
		verr := a.vaultCheckLatest(ctx, time.Now())
		if a.vaultLoad().Live {
			if err := a.vaultGateCheck(ctx, out); err != nil {
				return err
			}
		}
		return verr
	})
}

type vaultBackupInfo struct {
	ID      string    `json:"id"`
	At      time.Time `json:"at"`
	Version string    `json:"version"`
	Kind    string    `json:"kind"`
	Size    int64     `json:"size"`
	Missing int       `json:"missing,omitempty"` // so vielen Anhängen fehlt darin die Datei
}

var vaultBackupRe = regexp.MustCompile(`^(\d{8}T\d{6}Z)-(1\.\d+\.\d+)-(taeglich|hand|update|vorher)$`)

// vaultBackups: neueste zuerst.
func (a *updateAgent) vaultBackups() []vaultBackupInfo {
	es, _ := os.ReadDir(a.vaultPath(vaultBakDir))
	out := []vaultBackupInfo{}
	for _, e := range es {
		m := vaultBackupRe.FindStringSubmatch(e.Name())
		if m == nil || !e.IsDir() {
			continue
		}
		at, err := time.Parse("20060102T150405Z", m[1])
		if err != nil {
			continue
		}
		b := vaultBackupInfo{ID: e.Name(), At: at, Version: m[2], Kind: m[3]}
		for _, f := range []string{"db.dump", "daten.tar.gz"} {
			if st, err := os.Stat(a.vaultPath(vaultBakDir + "/" + e.Name() + "/" + f)); err == nil {
				b.Size += st.Size()
			}
		}
		if n, err := os.ReadFile(a.vaultPath(vaultBakDir + "/" + e.Name() + "/fehlend")); err == nil {
			b.Missing, _ = strconv.Atoi(strings.TrimSpace(string(n)))
		}
		out = append(out, b)
	}
	slices.SortFunc(out, func(x, y vaultBackupInfo) int { return y.At.Compare(x.At) })
	return out
}

func (a *updateAgent) vaultStatusHandler(w http.ResponseWriter, r *http.Request) {
	st, bad, _ := a.vaultRead()
	inst := a.vaultInstalled()
	if inst && bad != nil {
		st.Note = bad.Error()
	}
	if inst && st.Autostart {
		st.Note = errVaultAutostart.Error() + ". Das PDH versucht es weiter."
	}
	cur := ""
	if inst {
		cur = a.vaultCurrent()
	}
	if inst && st.Halt {
		st.Note = "Der Dienst ließ sich nicht stoppen. Das PDH versucht es weiter."
	}
	role, hs := a.vaultRoleNow(r.Context())
	var since time.Duration
	if at := a.vault.since.Load(); at != 0 {
		since = time.Since(time.Unix(at, 0))
	}
	wanted := false // am Verbund gewollt, hier aber noch nicht bereit
	if !inst && role != vaultAlone {
		if d, err := a.vaultDB(r.Context()); err == nil {
			wanted = d.Soll == vaultnode.On || d.Soll == vaultnode.Off
		}
	}
	writeMountJSON(w, http.StatusOK, map[string]any{
		"ok": true, "wanted": wanted, "here": a.vaultReadyRead(), "installed": inst, "data_kept": !inst && a.vaultExists(vaultMetaDir+"/managed"),
		"running": inst && a.vaultActive(r.Context()), "version": cur, "port": a.vaultPort(),
		"state":   st,
		"mail_ok": st.mailOK(),
		"newer":   cur != "" && vaultdist.Compare(st.Latest, cur) > 0,
		"cluster": role != vaultAlone, "cluster_unknown": role == vaultBetween, "standby": role == vaultThere,
		"partner":   vaultPartnerStatus(hs),
		"env_stale": inst && role != vaultThere && st.Env != "" && a.vaultEnvSum() != st.Env,
		"job_min":   int(since.Minutes()),
		"tunnel":    a.vaultTunnelPort(), "tunnel_term": st.TunnelTerm, "fails_hour": a.vaultFailsNow(),
		"backups":   a.vaultBackups(), "job": a.vault.job.status(), "pending": a.vaultPending(),
	})
}
