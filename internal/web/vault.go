package web

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/mail"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
)

// Kennwort-Tresor (Vaultwarden) – Dienst und Ausfallschutz-Verbund, Entwurf 2026-12-29-kennwort-tresor-design.md.
//
// Der Tresor ist ein eigener Dienst auf dem Server, den allein der Update-Agent einrichtet, prüft und pflegt
// (cmd/update-agent/vault*.go). Hier liegen nur die Karte in den Server-Einstellungen, die Angaben und die beiden
// Geheimnisse, die das PDH dem Agenten je Auftrag mitgibt: der Admin-Schlüssel (erzeugt das PDH) und das Kennwort des
// Postfachs. Beide liegen verschlüsselt in app_settings, erscheinen nie in Antworten oder im Protokoll, und das
// Postfach-Kennwort gilt nur für den Mail-Server und Benutzer, für den es eingegeben wurde.
// Ab Werk gibt es den Tresor nicht; dann fragt niemand außer der geöffneten Karte den Agenten danach.

const (
	permVaultView  = "vault.view"
	permVaultAdmin = "vault.admin"

	vaultSetConfig = "vault.config"
	vaultSetSMTPPw = "vault.smtp_password"
	vaultSetAdmin  = "vault.admin_token"
	vaultSetNotify = "vault.notify"

	vaultLogSource    = "tresor"
	vaultAgentTimeout = 10 * time.Second
)

var (
	errVaultDocker = errors.New("Den Kennwort-Tresor gibt es im Docker-Betrieb nicht (Testsystem). Er braucht einen Server mit systemd.")
	errVaultAgent  = errors.New("Der Update-Agent ist nicht eingerichtet – ohne ihn lässt sich der Kennwort-Tresor nicht einrichten.")
	errVaultNoConf = errors.New("Bitte zuerst Adresse und Postfach eintragen und speichern.")
	errVaultNewPw  = errors.New("Mail-Server oder Benutzer haben sich geändert. Bitte das Kennwort des Postfachs neu eingeben – das alte wird nicht übernommen.")
	errVaultSave   = errors.New("Speichern hat nicht geklappt. Näheres steht im Server-Protokoll.")
	vaultNameRE    = regexp.MustCompile(`^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.){2,}[a-z]{2,63}$`)
	vaultHostRE    = regexp.MustCompile(`^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)
)

func (h *Handler) vaultKey() secretKey { return h.purposeKey(purposeVault, "pdh-vault") }

// vaultRecord: die Angaben der Karte (ohne Geheimnisse).
type vaultRecord struct {
	Name     string `json:"name"`
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Security string `json:"security"` // starttls | force_tls
	User     string `json:"user"`
	From     string `json:"from"`
	FromName string `json:"from_name,omitempty"`
	Bind     string `json:"bind,omitempty"`  // Mail-Server und Benutzer, für die das Kennwort gilt
	Setup    bool   `json:"setup,omitempty"` // eingerichtet: Wächter aktiv
	Off      bool   `json:"off,omitempty"`   // abgeschaltet: außer der Karte ist nichts zu sehen
	// Owners: die Hauptverwalter – nur sie dürfen im Tresor eine Organisation anlegen (vault_people_web.go)
	Owners []vaultOwner `json:"owners,omitempty"`
}

func vaultBind(host, user string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(host)) + "\x00" + strings.TrimSpace(user)))
	return hex.EncodeToString(sum[:])
}

// fingerprint: Kennung der Angaben samt (verschlüsseltem) Kennwort. Der Agent merkt sie sich, wenn das Einrichten gelungen ist;
// weicht sie ab, sind die Angaben noch nicht übernommen.
func (v vaultRecord) fingerprint(pwEnc string) string {
	v.Setup, v.Off = false, false
	b, _ := json.Marshal(v)
	sum := sha256.Sum256(append(b, pwEnc...))
	return hex.EncodeToString(sum[:])
}

func (h *Handler) vaultRecordLoad(ctx context.Context) vaultRecord {
	v, _ := h.vaultLoadBoth(ctx)
	return v
}

// vaultLoadBoth liest Angaben und (verschlüsseltes) Kennwort in einem Zug, damit beides zusammengehört.
func (h *Handler) vaultLoadBoth(ctx context.Context) (v vaultRecord, pwEnc string) {
	if h.db == nil {
		return v, ""
	}
	var raw string
	if err := h.db.QueryRow(ctx, `SELECT COALESCE(max(value) FILTER (WHERE key = $1), ''), COALESCE(max(value) FILTER (WHERE key = $2), '')
		FROM app_settings WHERE key IN ($1, $2)`, vaultSetConfig, vaultSetSMTPPw).Scan(&raw, &pwEnc); err != nil {
		componentLog("tresor").Warn().Err(err).Msg("angaben lesen")
		return v, ""
	}
	if raw == "" || json.Unmarshal([]byte(raw), &v) != nil {
		return vaultRecord{}, pwEnc
	}
	return v, pwEnc
}

// vaultSave schreibt die Angaben und – falls angegeben – ein neues Kennwort in einem Schritt. „Eingerichtet“ und
// „abgeschaltet“ gehören vaultMark, die Hauptverwalter vaultSaveOwners; sie bleiben, wie sie in der Datenbank stehen.
func (h *Handler) vaultSave(ctx context.Context, v vaultRecord, pw string) error {
	v.Setup, v.Off, v.Owners = false, false, nil
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	enc := ""
	if pw != "" {
		if enc, err = encryptSecret(h.vaultKey(), pw); err != nil {
			return errors.New("Das Kennwort ließ sich nicht verschlüsseln")
		}
	}
	if _, err := h.db.Exec(ctx, `INSERT INTO app_settings (key, value, updated_at)
		SELECT k, v, NOW() FROM (VALUES ($1::text, $2::text), ($3::text, $4::text)) AS t(k, v) WHERE v <> ''
		ON CONFLICT (key) DO UPDATE SET updated_at = NOW(), value = CASE WHEN app_settings.key <> $1 THEN EXCLUDED.value
			ELSE (EXCLUDED.value::jsonb || jsonb_strip_nulls(jsonb_build_object('setup', NULLIF(app_settings.value, '')::jsonb->'setup',
				'off', NULLIF(app_settings.value, '')::jsonb->'off', 'owners', NULLIF(app_settings.value, '')::jsonb->'owners')))::text END`, vaultSetConfig, string(b), vaultSetSMTPPw, enc); err != nil {
		componentLog("tresor").Error().Err(err).Msg("angaben speichern")
		return errVaultSave
	}
	return nil
}

// vaultMark merkt nur „eingerichtet“ und „abgeschaltet“; die Angaben bleiben unberührt.
func (h *Handler) vaultMark(ctx context.Context, setup, off bool) error {
	_, err := h.db.Exec(ctx, `UPDATE app_settings SET value = (value::jsonb || jsonb_build_object('setup', $2::boolean, 'off', $3::boolean))::text, updated_at = NOW()
		WHERE key = $1`, vaultSetConfig, setup, off)
	h.vaultOnAt.Store(vaultOnCache{})
	return err
}

// vaultSaveOwners merkt nur die Hauptverwalter; gelten tun sie im Tresor erst nach „Angaben übernehmen“.
func (h *Handler) vaultSaveOwners(ctx context.Context, owners []vaultOwner) error {
	b, _ := json.Marshal(owners)
	tag, err := h.db.Exec(ctx, `UPDATE app_settings SET value = (value::jsonb || jsonb_build_object('owners', $2::jsonb))::text, updated_at = NOW() WHERE key = $1`, vaultSetConfig, string(b))
	if err != nil {
		componentLog("tresor").Error().Err(err).Msg("hauptverwalter speichern")
		return errVaultSave
	}
	if tag.RowsAffected() == 0 {
		return errVaultNoConf
	}
	return nil
}

// vaultShown: Ist der Tresor eingerichtet und nicht abgeschaltet? (nur die gemerkte Angabe, ohne den Agenten zu fragen)
func (h *Handler) vaultShown(ctx context.Context) bool {
	v := h.vaultRecordLoad(ctx)
	return v.Setup && !v.Off
}

// vaultSecret: Geheimnis entschlüsseln; "" = nicht vorhanden oder nicht lesbar.
func (h *Handler) vaultSecret(ctx context.Context, key string) string {
	return h.vaultOpenSecret(key, h.appSetting(ctx, key, ""))
}

func (h *Handler) vaultOpenSecret(key, enc string) string {
	if enc == "" {
		return ""
	}
	plain, err := decryptSecret(h.vaultKey(), enc)
	if err != nil {
		componentLog("tresor").Warn().Str("schluessel", key).Msg("geheimnis nicht lesbar")
		return ""
	}
	return plain
}

// vaultMaySee: Karte sehen – Server-Einstellungen und „Zustand ansehen“.
func (h *Handler) vaultMaySee(r *http.Request) bool {
	return h.canServerConfig(r) && h.hasPerm(r, permVaultView)
}

// vaultMayAct: einrichten, abschalten, sichern … – Server-Einstellungen und Bereichsadministrator, überall.
func (h *Handler) vaultMayAct(r *http.Request) bool {
	return h.canServerConfig(r) && h.hasPermEverywhere(r, permVaultAdmin)
}

// ── Stand vom Update-Agenten (GET /v1/vault/status) ───────────────────────

type vaultJob struct {
	Running bool   `json:"running"`
	Done    bool   `json:"done"`
	Error   string `json:"error"`
	Log     string `json:"log"`
}

type vaultBackupRow struct {
	ID      string    `json:"id"`
	At      time.Time `json:"at"`
	Version string    `json:"version"`
	Kind    string    `json:"kind"`
	Size    int64     `json:"size"`
	Missing int       `json:"missing"` // so vielen Anhängen fehlt darin die Datei
}

// Label: eine Sicherung in der Auswahl.
func (b vaultBackupRow) Label() string {
	kind := map[string]string{"taeglich": "täglich", "hand": "von Hand", "update": "vor Update", "vorher": "vor dem Zurückspielen"}[b.Kind]
	if kind == "" {
		kind = b.Kind
	}
	gap := ""
	if b.Missing > 0 {
		gap = fmt.Sprintf(" · unvollständig, %d Dateien fehlen", b.Missing)
	}
	return fmt.Sprintf("%s · %s · Version %s · %s MB", b.At.Local().Format("02.01.2006 15:04"), kind, b.Version,
		strings.Replace(fmt.Sprintf("%.1f", float64(b.Size)/(1<<20)), ".", ",", 1)) + gap
}

type vaultStatus struct {
	Installed      bool   `json:"installed"`
	DataKept       bool   `json:"data_kept"`
	Running        bool   `json:"running"`
	Version        string `json:"version"`
	MailOK         bool   `json:"mail_ok"`
	Newer          bool   `json:"newer"`
	Cluster        bool   `json:"cluster"`
	ClusterUnknown bool   `json:"cluster_unknown"`
	Standby        bool   `json:"standby"`   // dieser Server ist gerade nicht der aktive
	Wanted         bool   `json:"wanted"`    // im Verbund eingerichtet, hier aber noch nicht bereit
	EnvStale       bool   `json:"env_stale"` // Einstellungen hier älter als zuletzt übernommen
	JobMin         int    `json:"job_min"`   // so lange läuft der Auftrag schon

	Here *struct { // Meldung des passiven Servers über sich
		Ready   bool   `json:"ready"`
		Problem string `json:"problem"`
	} `json:"here"`
	Partner *vaultPartner `json:"partner"`
	Pending bool          `json:"pending"`
	State   struct {
		Name      string    `json:"name"`
		TestAt    time.Time `json:"test_at"`
		Live      bool      `json:"live"`
		GateAt    time.Time `json:"gate_at"`
		GateErr   string    `json:"gate_err"`
		GateOpen  bool      `json:"gate_open"`
		GateHow   string    `json:"gate_how"` // danach gemessen: zu, gestoppt oder offen
		Rev       string    `json:"rev"`      // Kennung der übernommenen Angaben (fingerprint)
		Note      string    `json:"note"`
		Latest    string    `json:"latest"`
		LatestAt  time.Time `json:"latest_at"`
		LatestErr string    `json:"latest_err"`
		NewSince  time.Time `json:"new_since"`
		BackupAt  time.Time `json:"backup_at"`
		BackupErr string    `json:"backup_err"`
		Missing   int       `json:"missing"` // Anhänge ohne Datei nach einem Serverwechsel
		MovedAt   time.Time `json:"moved_at"`
	} `json:"state"`
	Backups []vaultBackupRow `json:"backups"`
	Job     vaultJob         `json:"job"`

	Port      int  `json:"port"`       // Dienst des Tresors auf 127.0.0.1
	Tunnel    int  `json:"tunnel"`     // Eingang für Cloudflare auf 127.0.0.1; 0 = zu
	FailsHour int  `json:"fails_hour"` // gescheiterte Anmeldungen der letzten Stunde
	Outside   bool `json:"-"`          // Zugang von außen eingeschaltet (vault_cf.go)
}

// vaultPartner: der andere Server im Ausfallschutz-Verbund.
type vaultPartner struct {
	Name    string `json:"name"`
	Seen    bool   `json:"seen"`
	Known   bool   `json:"known"` // er hat sich zum Tresor gemeldet
	Ready   bool   `json:"ready"`
	Problem string `json:"problem"`
}

// PartnerProblem: warum der andere Server den Tresor nicht übernehmen könnte; "" = er ist bereit oder es gibt keinen.
func (s vaultStatus) PartnerProblem() string {
	p := s.Partner
	switch {
	case p == nil || s.Standby || s.ClusterUnknown || !s.Installed || p.Seen && p.Known && p.Ready:
		return ""
	case !p.Seen:
		return "Er ist gerade nicht erreichbar."
	case !p.Known:
		return "Er meldet nichts zum Tresor (ältere PDH-Version, Update-Agent steht oder er wird gerade vorbereitet)."
	}
	return p.Problem + "."
}

// off: eingerichtet, aber abgeschaltet (kein Zugang, Dienst steht).
func (s vaultStatus) off() bool { return s.Installed && !s.Running && !s.State.Live }

func (h *Handler) vaultStatusGet(ctx context.Context) (vaultStatus, error) {
	var st vaultStatus
	ctx, cancel := context.WithTimeout(ctx, vaultAgentTimeout)
	defer cancel()
	err := h.agentJSON(ctx, http.MethodGet, "/v1/vault/status", nil, &st)
	return st, err
}

// ── Karte ─────────────────────────────────────────────────────────────────

type vaultCert struct {
	Known, Running, OK bool
	Until, Error       string
}

type vaultPanel struct {
	Can, CanAct, CanUpdate, CanCert bool
	Docker, Mirror, AgentReady      bool
	AgentErr                        string
	Rec                             vaultRecord
	HasPassword, Dirty              bool
	To                              string // Vorschlag für die Testmail
	St                              vaultStatus
	Cert                            vaultCert
	CF                              vaultCFView
	Msg, Err                        string
}

func (p vaultPanel) Polling() bool { return p.St.Job.Running || p.Cert.Running || p.CF.Running }

// Usable: Knöpfe gibt es nur am aktiven Einzelserver mit Agent und dem Recht.
func (p vaultPanel) Usable() bool {
	return p.CanAct && !p.Docker && !p.Mirror && p.AgentReady && p.AgentErr == ""
}

// Blocked: nicht der aktive Server (oder nicht feststellbar) – dann geht nur Abschalten.
func (p vaultPanel) Blocked() bool { return p.St.Standby || p.St.ClusterUnknown }

func (p vaultPanel) Configured() bool { return p.Rec.Name != "" && p.HasPassword }

func (p vaultPanel) URL() string { return "https://" + p.St.State.Name }

func (p vaultPanel) PortText() string {
	if p.Rec.Port == 0 {
		return "587"
	}
	return strconv.Itoa(p.Rec.Port)
}

// GateResult: was nach einer offenen Sperre gemessen wurde.
func (s vaultStatus) GateResult() string {
	switch s.State.GateHow {
	case "zu":
		return "Der Zugang ist deshalb geschlossen."
	case "gestoppt":
		return "Der Dienst ist deshalb gestoppt, weil sich der Zugang nicht sicher schließen ließ."
	}
	return "ACHTUNG: Der Zugang ließ sich nicht schließen, der Tresor ist weiter erreichbar."
}

// StateWord: Zustand in Worten.
func (p vaultPanel) StateWord() string {
	switch {
	case p.St.Standby && p.St.Here != nil && p.St.Here.Ready:
		return "liegt auf diesem Server bereit"
	case p.St.Standby && (p.St.Installed || p.St.Wanted):
		return "auf diesem Server noch nicht bereit"
	case p.St.Wanted:
		return "wird auf diesem Server vorbereitet"
	case p.St.State.GateOpen && p.St.State.GateHow == "zu":
		return "Zugang geschlossen"
	case p.St.State.GateOpen && p.St.State.GateHow == "gestoppt":
		return "Dienst gestoppt"
	case p.St.State.GateOpen:
		return "Zugang offen"
	case !p.St.Installed && p.St.DataKept:
		return "entfernt, Daten sind noch da"
	case !p.St.Installed:
		return "nicht eingerichtet"
	case !p.St.Running && !p.St.State.Live:
		return "abgeschaltet, Daten sind noch da"
	case !p.St.Running:
		return "gestört"
	case p.St.State.Live:
		return "läuft"
	}
	return "eingerichtet, noch nicht erreichbar"
}

func vaultTime(t time.Time) string {
	if t.IsZero() {
		return "noch nie"
	}
	return t.Local().Format("02.01.2006 15:04")
}

func (p vaultPanel) GateText() string   { return vaultTime(p.St.State.GateAt) }
func (p vaultPanel) BackupText() string { return vaultTime(p.St.State.BackupAt) }
func (p vaultPanel) TestText() string   { return vaultTime(p.St.State.TestAt) }
func (p vaultPanel) LatestText() string { return vaultTime(p.St.State.LatestAt) }

func (h *Handler) vaultPanelFor(r *http.Request) vaultPanel {
	ctx := r.Context()
	p := vaultPanel{Can: h.vaultMaySee(r), Docker: inDocker(), Mirror: h.Mirror().On, AgentReady: h.driveAgentConfigured()}
	if !p.Can {
		return p
	}
	p.CanAct = h.vaultMayAct(r)
	p.CanUpdate = p.CanAct && h.hasPermEverywhere(r, permServiceUpdateRun)
	p.CanCert = p.CanAct && h.certCanManage(r)
	if u := getUser(r); u != nil {
		p.To = u.Email
	}
	var pwEnc string
	if h.db != nil {
		p.Rec, pwEnc = h.vaultLoadBoth(ctx)
		p.HasPassword = pwEnc != "" && p.Rec.Bind == vaultBind(p.Rec.Host, p.Rec.User)
	}
	if p.Docker || !p.AgentReady {
		return p
	}
	st, err := h.vaultStatusGet(ctx)
	if err != nil {
		p.AgentErr = plainErr(err)
		return p
	}
	p.St = st
	if h.db != nil && p.Rec.Name != "" {
		p.Dirty = st.Installed && st.State.Rev != p.Rec.fingerprint(pwEnc)
		h.vaultReconcile(ctx, &p.Rec, st)
		p.Cert = h.vaultCertFor(ctx, p.Rec.Name)
		p.CF = h.vaultCFViewFor(r, p)
	}
	return p
}

// vaultReconcile hält „eingerichtet“ und „abgeschaltet“ mit dem Server gleich (z. B. nach „Entfernen“ oder einem gescheiterten Einrichten).
func (h *Handler) vaultReconcile(ctx context.Context, rec *vaultRecord, st vaultStatus) {
	off := st.off()
	if st.Job.Running || st.Standby || st.ClusterUnknown || st.Wanted || rec.Setup == st.Installed && rec.Off == off || h.Mirror().On {
		return
	}
	rec.Setup, rec.Off = st.Installed, off
	if err := h.vaultMark(ctx, st.Installed, off); err != nil {
		componentLog("tresor").Warn().Err(err).Msg("stand merken")
	}
}

func (h *Handler) vaultCertFor(ctx context.Context, name string) (c vaultCert) {
	rows, err := h.certList(ctx)
	if err != nil {
		return c
	}
	for _, row := range rows {
		if row.Name != name {
			continue
		}
		c.Known, c.Running, c.Error = true, row.State == certStateLaeuft, certSafeText(row.LastError)
		if !row.NotAfter.IsZero() {
			c.Until, c.OK = row.NotAfter.Local().Format("02.01.2006"), row.NotAfter.After(time.Now())
		}
	}
	return c
}

func (h *Handler) vaultRender(w http.ResponseWriter, r *http.Request, msg string, err error) {
	p := h.vaultPanelFor(r)
	p.Msg = msg
	if err != nil {
		p.Msg, p.Err = "", plainErr(err)
		setErrHead(w, p.Err)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	writePanel(w, func(b io.Writer) error {
		tm, e := h.tmpl.Clone()
		if e != nil {
			return e
		}
		return tm.ExecuteTemplate(b, "vault-panel", p)
	}, func(e error) string {
		return fmt.Sprintf(`<div id="vault-panel" class="card" style="color:var(--err)">Kennwort-Tresor: %s</div>`, esc(e.Error()))
	})
}

// VaultPanelWeb: GET /admin/server-config/vault – Karte neu zeichnen (alle 2 s, solange ein Auftrag läuft).
func (h *Handler) VaultPanelWeb(w http.ResponseWriter, r *http.Request) {
	if !h.vaultMaySee(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	h.vaultRender(w, r, "", nil)
}

// vaultActions: die Aufträge der Karte.
var vaultActions = []string{"settings", "setup", "testmail", "cert", "enable", "disable", "update", "backup", "restore", "check", "remove", "cfopen", "cfclose", "cfcheck", "cfdone"}

// VaultActionWeb: POST /admin/server-config/vault/{aktion}.
func (h *Handler) VaultActionWeb(w http.ResponseWriter, r *http.Request) {
	act := chi.URLParam(r, "aktion")
	if !slices.Contains(vaultActions, act) {
		http.NotFound(w, r)
		return
	}
	may := h.vaultMayAct(r)
	switch act {
	case "update":
		may = may && h.hasPermEverywhere(r, permServiceUpdateRun)
	case "cert":
		may = may && h.certCanManage(r)
	case "cfopen", "cfclose", "cfcheck", "cfdone":
		may = may && h.canCloudflare(r)
	}
	if !may {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	if h.Mirror().On {
		http.Error(w, mirrorReadOnlyMsg, http.StatusConflict)
		return
	}
	var msg string
	var err error
	switch {
	case inDocker():
		err = errVaultDocker
	case h.db == nil:
		err = errors.New("Ohne Datenbank lässt sich der Kennwort-Tresor nicht einrichten")
	case act == "settings":
		msg, err = h.vaultSettings(r)
	case !h.driveAgentConfigured():
		err = errVaultAgent
	case act == "cert":
		msg, err = h.vaultCertGet(r)
	case strings.HasPrefix(act, "cf"):
		msg, err = h.vaultCFAction(r, act)
	default:
		msg, err = h.vaultOrder(r, act)
	}
	lg := componentLog("tresor")
	if err != nil {
		lg.Warn().Str("von", getUser(r).ID).Str("aktion", act).Str("fehler", err.Error()).Msg("kennwort-tresor")
	} else {
		lg.Info().Str("von", getUser(r).ID).Str("aktion", act).Msg("kennwort-tresor")
	}
	h.vaultRender(w, r, msg, err)
}

// vaultSettings speichert Adresse und Postfach.
func (h *Handler) vaultSettings(r *http.Request) (string, error) {
	ctx := r.Context()
	old, oldPw := h.vaultLoadBoth(ctx)
	next, err := vaultForm(r.FormValue)
	if err != nil {
		return "", err
	}
	if slices.Contains(h.vaultTakenNames(ctx), next.Name) {
		return "", errors.New("Unter dieser Adresse läuft schon das PDH oder Nextcloud. Der Tresor braucht eine eigene Unteradresse.")
	}
	if err := h.warpGuard(ctx, next.Name, ""); err != nil {
		return "", err
	}
	next.Bind = vaultBind(next.Host, next.User)
	pw := r.FormValue("password")
	if pw != "" {
		if len(pw) > 512 || strings.ContainsFunc(pw, func(c rune) bool { return c < 0x20 || c == 0x7f }) {
			return "", errors.New("Das Kennwort des Postfachs enthält unzulässige Zeichen oder ist zu lang")
		}
	} else if oldPw == "" {
		return "", errors.New("Bitte das Kennwort des Postfachs eingeben")
	} else if old.Bind != next.Bind {
		return "", errVaultNewPw
	}
	if err := h.vaultSave(ctx, next, pw); err != nil {
		return "", err
	}
	if old.Setup {
		return "Gespeichert. Mit „Angaben übernehmen“ gelten sie auch im Tresor.", nil
	}
	return "Gespeichert. Weiter mit „Tresor einrichten“.", nil
}

// vaultForm prüft die Angaben der Karte (der Update-Agent prüft sie noch einmal).
func vaultForm(form func(string) string) (vaultRecord, error) {
	get := func(k string) string { return strings.TrimSpace(form(k)) }
	v := vaultRecord{Name: strings.ToLower(get("name")), Host: strings.ToLower(get("host")), Security: get("security"),
		User: get("user"), From: get("from"), FromName: get("from_name")}
	port, perr := strconv.Atoi(get("port"))
	v.Port = port
	from, ferr := mail.ParseAddress(v.From)
	bad := func(s string, max int) bool {
		return len(s) > max || strings.ContainsFunc(s, func(c rune) bool { return c < 0x20 || c == 0x7f })
	}
	switch {
	case len(v.Name) > 253 || !vaultNameRE.MatchString(v.Name):
		return v, errors.New("Der Tresor braucht eine eigene Unteradresse, z. B. tresor.example.org")
	case len(v.Host) > 253 || !vaultHostRE.MatchString(v.Host):
		return v, errors.New("Der Mail-Server braucht einen vollständigen Namen, z. B. smtp.example.org")
	case perr != nil || port < 1 || port > 65535:
		return v, errors.New("Der Port des Mail-Servers muss zwischen 1 und 65535 liegen")
	case v.Security != "starttls" && v.Security != "force_tls":
		return v, errors.New("Bitte die Verschlüsselung wählen (STARTTLS oder TLS). Ohne Verschlüsselung geht es nicht.")
	case v.User == "" || bad(v.User, 254):
		return v, errors.New("Bitte den Benutzer des Postfachs eintragen")
	case ferr != nil || from.Address != v.From || bad(v.From, 254):
		return v, errors.New("Die Absenderadresse ist ungültig")
	case bad(v.FromName, 80):
		return v, errors.New("Der Absendername ist ungültig")
	}
	return v, nil
}

// vaultTakenNames: Adressen, die schon PDH oder Nextcloud gehören.
func (h *Handler) vaultTakenNames(ctx context.Context) (out []string) {
	for _, key := range []string{cfHostKey, "PDH_NEXTCLOUD_BASEURL", "PDH_PUBLIC_URL", appURLKey} {
		raw, _ := h.nextStartValue(ctx, key)
		raw = strings.ToLower(strings.TrimSpace(raw))
		if u, err := url.Parse(raw); err == nil && u.Hostname() != "" {
			raw = u.Hostname()
		}
		if raw != "" {
			out = append(out, raw)
		}
	}
	return out
}

// vaultCertGet: Namen bei den Zertifikaten eintragen (falls nötig) und holen – der vorhandene Weg aus certs_web.go.
func (h *Handler) vaultCertGet(r *http.Request) (string, error) {
	rec := h.vaultRecordLoad(r.Context())
	if rec.Name == "" {
		return "", errVaultNoConf
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	d := h.certActLive()
	if !h.vaultCertFor(ctx, rec.Name).Known {
		if _, err := certDoAdd(ctx, d, rec.Name); err != nil {
			return "", err
		}
	}
	if _, err := certDoIssue(ctx, d, rec.Name); err != nil {
		return "", err
	}
	return "Das Zertifikat wird geholt. Das dauert ein bis zwei Minuten.", nil
}

// vaultOrder gibt einen Auftrag an den Update-Agenten; das Ergebnis zeigt die Karte.
func (h *Handler) vaultOrder(r *http.Request, act string) (string, error) {
	ctx := r.Context()
	body := map[string]any{}
	switch act {
	case "setup":
		rec, pwEnc := h.vaultLoadBoth(ctx)
		pw := h.vaultOpenSecret(vaultSetSMTPPw, pwEnc)
		if rec.Name == "" || pw == "" || rec.Bind != vaultBind(rec.Host, rec.User) {
			return "", errVaultNoConf
		}
		token, err := h.vaultToken(ctx)
		if err != nil {
			return "", err
		}
		owners := []string{}
		for _, o := range rec.Owners {
			owners = append(owners, o.Email)
		}
		body = map[string]any{"name": rec.Name, "admin_token": token, "owners": owners, "rev": rec.fingerprint(pwEnc), "smtp": map[string]any{"host": rec.Host, "port": rec.Port,
			"security": rec.Security, "user": rec.User, "password": pw, "from": rec.From, "from_name": rec.FromName}}
	case "testmail":
		token := h.vaultSecret(ctx, vaultSetAdmin)
		if token == "" {
			return "", errors.New("Der Admin-Schlüssel des Tresors ist nicht lesbar. Bitte „Angaben übernehmen“ drücken, dann gilt ein neuer.")
		}
		to := strings.TrimSpace(r.FormValue("to"))
		if a, err := mail.ParseAddress(to); err != nil || a.Address != to {
			return "", errors.New("Bitte eine gültige E-Mail-Adresse für die Testmail eintragen")
		}
		body["admin_token"], body["to"] = token, to
	case "restore":
		if body["backup"] = r.FormValue("backup"); body["backup"] == "" {
			return "", errors.New("Bitte eine Sicherung auswählen")
		}
	case "update":
		body["version"] = r.FormValue("version")
	}
	actx, cancel := context.WithTimeout(ctx, vaultAgentTimeout)
	defer cancel()
	if err := h.agentJSON(actx, http.MethodPost, "/v1/vault/"+act, body, nil); err != nil {
		return "", err
	}
	if act == "setup" || act == "enable" || act == "update" || act == "restore" {
		h.vaultPeopleAgain.Store(true) // danach können andere Konten offen sein als vorher: gleich abgleichen
	}
	if act == "disable" || act == "remove" { // der Agent schließt seinen Eingang selbst; hier folgen Ziel und Name bei Cloudflare
		h.vaultCFCloseStart(ctx, "Der Tresor wurde abgeschaltet", nil)
	}
	if act == "setup" { // ab jetzt sieht der Wächter hin; ob es gelang, sagt der Agent
		if err := h.vaultMark(ctx, true, false); err != nil {
			componentLog("tresor").Warn().Err(err).Msg("stand merken")
			return "", errVaultSave
		}
	}
	return "", nil
}

// vaultToken: der Admin-Schlüssel; beim ersten Einrichten (oder wenn er nicht mehr lesbar ist) wird er neu erzeugt.
func (h *Handler) vaultToken(ctx context.Context) (string, error) {
	if t := h.vaultSecret(ctx, vaultSetAdmin); t != "" {
		return t, nil
	}
	b := make([]byte, 48)
	if _, err := rand.Read(b); err != nil {
		return "", errors.New("Der Admin-Schlüssel konnte nicht erzeugt werden")
	}
	t := base64.RawURLEncoding.EncodeToString(b)
	enc, err := encryptSecret(h.vaultKey(), t)
	if err == nil {
		err = h.setAppSetting(ctx, vaultSetAdmin, enc)
	}
	if err != nil {
		componentLog("tresor").Error().Err(err).Msg("admin-schlüssel ablegen")
		return "", errVaultSave
	}
	return t, nil
}
