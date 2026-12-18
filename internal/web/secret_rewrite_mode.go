package web

// Schalter „v2 schreiben“, Sperre gegen alte Partner und der Hintergrundauftrag der Umstellung
// (Karte „Datenschlüssel“ unter Server-Einstellungen, secret_rewrite.go hat das Umschreiben selbst).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rs/zerolog/log"

	"pdh/internal/ha"
	"pdh/pkg/datakey"
)

// dataKeyPollEvery: so oft liest jeder Server den Schalter aus der Datenbank.
const dataKeyPollEvery = 30 * time.Second

// dataKeyGap: Wartezeit nach dem Ausschalten, bevor zurückgeschrieben wird – länger als ein
// Abfragetakt, damit auch der Partner den Schalter kennt und nichts mehr im neuen Format schreibt.
var dataKeyGap = dataKeyPollEvery + 5*time.Second

// dataKeyMinVersion: erste Fassung, die das neue Format lesen kann.
const dataKeyMinVersion = "0.82.269"

// LoadDataKeyMode liest den Schalter „v2 schreiben“ aus der Datenbank (gilt für beide Server).
func (h *Handler) LoadDataKeyMode(ctx context.Context) {
	if h.db == nil {
		return
	}
	var v string
	err := h.db.QueryRow(ctx, `SELECT value FROM app_settings WHERE key=$1`, settingWriteV2).Scan(&v)
	if errors.Is(err, pgx.ErrNoRows) {
		datakey.SetWriteV2(false)
		return
	}
	if err != nil {
		return // Lesefehler: Zustand beibehalten
	}
	datakey.SetWriteV2(v == "1")
}

// StartDataKeyWatcher hält den Schalter aktuell (auch am Spiegel, der nur liest).
func (h *Handler) StartDataKeyWatcher(ctx context.Context) {
	h.LoadDataKeyMode(ctx)
	go func() {
		t := time.NewTicker(dataKeyPollEvery)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				h.LoadDataKeyMode(ctx)
			}
		}
	}()
}

// setDataKeyMode setzt den Schalter. Der Aufrufer hält die Umstellungssperre (lockRewrite) – erst
// danach darf der Schalter sich ändern, sonst schreibt ein zweiter Lauf gegen den ersten.
func (h *Handler) setDataKeyMode(ctx context.Context, on bool) error {
	v := "0"
	if on {
		v = "1"
	}
	if _, err := h.db.Exec(ctx, `INSERT INTO app_settings (key, value) VALUES ($1, $2)
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, settingWriteV2, v); err != nil {
		return err
	}
	datakey.SetWriteV2(on)
	return nil
}

// dataKeyClusterCheck: darf das neue Format eingeschaltet werden? Im Verbund nur, wenn jeder
// Server (der Zeuge liest keine Geheimnisse) erreichbar ist, mindestens diese Fassung hat und
// dieselbe Schlüssel-Kennung meldet wie dieser. ownFP: Kennung des Schlüssels im PDH-Dienst.
func dataKeyClusterCheck(st haStatus, ownFP string) error {
	if !st.Configured || st.Mode == string(ha.Single) {
		return nil
	}
	selfFP := st.Self.KeyFP
	if selfFP == "" {
		return errors.New("Der Ausfallschutz dieses Servers meldet keine Schlüssel-Kennung – er ist veraltet oder PDH_SETTINGS_KEY steht nicht in seiner Einstellungsdatei. Erst beheben")
	}
	if ownFP != selfFP {
		return errors.New("Der PDH-Dienst und der Ausfallschutz lesen verschiedene PDH_SETTINGS_KEY – die Einstellungsdateien prüfen")
	}
	for _, p := range st.Peers {
		if p.Kind == "witness" {
			continue
		}
		name := p.ID
		switch {
		case !p.Seen:
			return fmt.Errorf("Der Server %s ist gerade nicht erreichbar – er könnte das neue Format nicht lesen. Erst wieder verbinden", name)
		case compareVersions(p.Version, dataKeyMinVersion) < 0:
			return fmt.Errorf("Der Server %s hat Version %s – nötig ist mindestens %s. Erst aktualisieren", name, p.Version, dataKeyMinVersion)
		case p.KeyFP == "":
			return fmt.Errorf("Der Server %s meldet keine Schlüssel-Kennung – sein Ausfallschutz ist veraltet oder PDH_SETTINGS_KEY fehlt dort", name)
		case p.KeyFP != selfFP:
			return fmt.Errorf("Der Server %s hat einen anderen PDH_SETTINGS_KEY (Kennung %s statt %s). Den Schlüssel auf beiden Servern gleich machen", name, p.KeyFP, selfFP)
		}
	}
	return nil
}

// dataKeyEnableCheck: Gesamtprüfung vor dem Einschalten (Hauptschlüssel da, Verbund passt).
func (h *Handler) dataKeyEnableCheck(ctx context.Context) error {
	if !datakey.Available() {
		return errors.New("Der Datenschlüssel PDH_SETTINGS_KEY fehlt oder ist zu kurz")
	}
	if !haInstalled() {
		return nil // Einzelserver
	}
	cctx, cancel := context.WithTimeout(ctx, haTimeout)
	defer cancel()
	st, err := h.haStatusFetch(cctx)
	if err != nil {
		return errors.New("Der Ausfallschutz (pdh-ha) antwortet nicht – ob ein zweiter Server mitliest, ist nicht prüfbar. Später noch einmal versuchen")
	}
	return dataKeyClusterCheck(st, datakey.Fingerprint())
}

// ── Hintergrundauftrag ───────────────────────────────────────────────────

type dataKeyJobState struct {
	mu                 sync.Mutex
	running            bool
	on                 bool
	phase, msg, errTxt string
	ended              time.Time
}

var dkJob dataKeyJobState

func (j *dataKeyJobState) snapshot() (running bool, phase, msg, errTxt string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.running, j.phase, j.msg, j.errTxt
}

func (j *dataKeyJobState) setPhase(p string) {
	j.mu.Lock()
	j.phase = p
	j.mu.Unlock()
}

// startDataKeyJob stellt das Format im Hintergrund um (kein Seitenaufruf wartet darauf – bei
// vielen Werten und dem Warten nach dem Ausschalten dauert das länger als ein Zeitlimit des
// Proxys). Prüfung und Sperre geschehen sofort, Fehler gehen an den Aufrufer.
func (h *Handler) startDataKeyJob(on bool, who string) error {
	dkJob.mu.Lock()
	if dkJob.running {
		dkJob.mu.Unlock()
		return errors.New("Es läuft schon eine Umstellung.")
	}
	dkJob.mu.Unlock()
	if on {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		err := h.dataKeyEnableCheck(ctx)
		cancel()
		if err != nil {
			return err
		}
	}
	lctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	unlock, err := h.lockRewrite(lctx)
	cancel()
	if err != nil {
		return err
	}
	dkJob.mu.Lock()
	dkJob.running, dkJob.on, dkJob.phase, dkJob.msg, dkJob.errTxt = true, on, "Schalter wird gesetzt", "", ""
	dkJob.mu.Unlock()
	go h.runDataKeyJob(on, who, unlock)
	return nil
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func (h *Handler) runDataKeyJob(on bool, who string, unlock func()) {
	defer unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Minute)
	defer cancel()
	finish := func(msg, errTxt string) {
		dkJob.mu.Lock()
		dkJob.running, dkJob.phase, dkJob.msg, dkJob.errTxt, dkJob.ended = false, "", msg, errTxt, time.Now()
		dkJob.mu.Unlock()
	}
	if err := h.setDataKeyMode(ctx, on); err != nil {
		log.Error().Err(err).Msg("datenschlüssel: schalter")
		finish("", "Der Schalter konnte nicht gespeichert werden.")
		return
	}
	var st RewriteStats
	if on {
		dkJob.setPhase("Geheimnisse werden ins neue Format umgeschrieben")
		st = h.rewriteAll(ctx, true)
	} else {
		// Der Partner liest den Schalter nur alle dataKeyPollEvery: Erst danach ist sicher, dass er
		// nichts mehr im neuen Format schreibt. Dann umschreiben, nach einer weiteren Frist noch
		// einmal – das erfasst, was ein Nachzügler dazwischen gespeichert hat.
		dkJob.setPhase("Wartet, bis alle Server den Schalter kennen")
		if !sleepCtx(ctx, dataKeyGap) {
			finish("", "Abgebrochen (Zeitlimit).")
			return
		}
		dkJob.setPhase("Geheimnisse werden ins alte Format zurückgeschrieben (1. Durchgang)")
		st = h.rewriteAll(ctx, false)
		dkJob.setPhase("Wartet auf Nachzügler")
		if !sleepCtx(ctx, dataKeyGap) {
			finish("", "Abgebrochen (Zeitlimit).")
			return
		}
		dkJob.setPhase("Geheimnisse werden ins alte Format zurückgeschrieben (2. Durchgang)")
		st2 := h.rewriteAll(ctx, false)
		st.Converted += st2.Converted
		st.Unreadable, st.Skipped = st2.Unreadable, st2.Skipped
		st.Errors = append(st.Errors, st2.Errors...)
	}
	for _, e := range st.Errors {
		log.Warn().Str("fehler", e).Msg("datenschlüssel: umstellung")
	}
	what := map[bool]string{true: "auf das neue Format umgestellt", false: "zurück auf das alte Format gestellt"}[on]
	msg := "Geheimnisse " + what + ": " + st.String() + "."
	if st.Unreadable > 0 || st.Skipped > 0 || len(st.Errors) > 0 {
		msg += " Nicht lesbare, leere oder übersprungene Werte blieben unverändert – Einzelheiten stehen im Server-Protokoll."
	}
	if !on && st.Converted > 0 {
		msg += " Wer sicher gehen will, drückt den Knopf nach einigen Minuten noch einmal."
	}
	h.notifyAdmins(ctx, "🔑 **Datenschlüssel**: Geheimnisse "+what+" von "+who+" ("+st.String()+")")
	finish(msg, "")
}

// ── Zustand für die Karte ────────────────────────────────────────────────

// DataKeyStatus: Zustand für die Seite Server-Einstellungen.
type DataKeyStatus struct {
	Show        bool   // Karte anzeigen
	Present     bool   // PDH_SETTINGS_KEY gesetzt
	Fingerprint string // Kurzkennung zum Vergleich der Server
	V2On        bool   // neues Format wird geschrieben
	Old         int    // Geheimnisse im alten Format
	New         int    // Geheimnisse im neuen Format
	Mixed       bool   // beide Formate vorhanden
	Blocked     string // Grund, warum das Einschalten gerade nicht geht ("" = frei)
	Running     bool   // eine Umstellung läuft
	Phase       string // …und ihr Schritt
	LastMsg     string // Ergebnis des letzten Laufs dieses Prozesses
	LastErr     string
	Msg, Err    string
	Insecure    []string // weitere Sicherheitshinweise (z. B. SMTP-Anmeldung ohne TLS)
}

// countSecretFormats zählt die Geheimnisse je Format: Spalten, Verbindungs-Konfigurationen,
// Einstellungen und Microsoft-Token (ungefähr genug, um die Karte zu steuern).
func (h *Handler) countSecretFormats(ctx context.Context) (v1, v2 int) {
	add := func(s string) {
		switch {
		case s == "":
		case datakey.IsV2(s):
			v2++
		default:
			v1++
		}
	}
	for _, c := range secretColumns {
		var a, b int
		q := fmt.Sprintf(`SELECT count(*) FILTER (WHERE %[1]s <> '' AND %[1]s NOT LIKE 'v2:%%'), count(*) FILTER (WHERE %[1]s LIKE 'v2:%%') FROM %[2]s`, c.col, c.table)
		if err := h.db.QueryRow(ctx, q).Scan(&a, &b); err != nil {
			continue
		}
		v1 += a
		v2 += b
	}
	if rows, err := h.db.Query(ctx, `SELECT config FROM import_export_connections WHERE config::text LIKE '%\_enc"%'`); err == nil {
		for rows.Next() {
			var raw []byte
			cfg := map[string]any{}
			if rows.Scan(&raw) != nil || json.Unmarshal(raw, &cfg) != nil {
				continue
			}
			for k, v := range cfg {
				if s, ok := v.(string); ok && strings.HasSuffix(k, "_enc") && connSecretFields[strings.TrimSuffix(k, "_enc")] {
					add(s)
				}
			}
		}
		rows.Close()
	}
	var a, b int
	if h.db.QueryRow(ctx, `SELECT count(*) FILTER (WHERE value LIKE 'v1:%'), count(*) FILTER (WHERE value LIKE 'v2:%') FROM app_settings`).Scan(&a, &b) == nil {
		v1 += a
		v2 += b
	}
	if rows, err := h.db.Query(ctx, `SELECT COALESCE(access_token,''), COALESCE(refresh_token,'') FROM microsoft_user_connections`); err == nil {
		for rows.Next() {
			var x, y string
			if rows.Scan(&x, &y) == nil {
				add(x)
				add(y)
			}
		}
		rows.Close()
	}
	return
}

func (h *Handler) dataKeyStatus(ctx context.Context) DataKeyStatus {
	d := DataKeyStatus{Show: true, Present: datakey.Available(), Fingerprint: datakey.Fingerprint(), V2On: datakey.WriteV2()}
	if h.db != nil {
		d.Old, d.New = h.countSecretFormats(ctx)
		d.Mixed = d.Old > 0 && d.New > 0
		if !d.V2On && d.Present {
			if err := h.dataKeyEnableCheck(ctx); err != nil {
				d.Blocked = err.Error()
			}
		}
	}
	var run bool
	run, d.Phase, d.LastMsg, d.LastErr = dkJob.snapshot()
	d.Running = run
	return d
}
