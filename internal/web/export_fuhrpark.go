package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/readings"
	"pdh/internal/modules/energie"
)

// Export „Fuhrpark“ (0.82.470, Betriebsmittel Teil 3): eine Datei je Tag mit Betriebsstunden, Kilometerstand und
// Tankmenge der Fahrzeuge und Anhänger, auf Wunsch auch anderer Betriebsmittel (equipment_types, fleetTypes). Ablage, Seite „Dateien & Protokoll“, Schlüssel und Takt teilt er sich mit
// dem Efficio-Export (export_efficio.go); die Dateien erzeugt energie.Exporter (daily.go).
//
// Abteilungsgrenze: Eine Einrichtung gilt für alle Geräte oder für eine Abteilung samt Unterabteilungen
// (filter_department_id). Einrichten, bedienen und herunterladen darf sie nur, wer Export-Recht, Betriebsmittel
// und Anlagen in genau diesem Umfang hat. Geprüft wird immer an dem Stand, mit dem danach gearbeitet wird; wer
// ändert, sperrt die Verbindung (fleetLocked, fleetSave), und der Exporter hört auf, wenn sich die Einrichtung seit
// dem Laden geändert hat (fleetCheck). Mit einer anderen Abteilung beginnt der Export neu (fleetReset).

const (
	fleetKind      = "fuhrpark"
	fleetDeptField = "filter_department_id"
	fleetTypeField = "equipment_types" // Arten, durch Komma getrennt; leer = Fahrzeuge und Anhänger

	fleetPrefix    = "fuhrpark"
	fleetRetention = 90 // Tage
)

// fileExportKind: Export-Arten, die Dateien erzeugen und keine Felder zum Zuordnen haben.
func fileExportKind(kind string) bool { return kind == efficioKind || kind == fleetKind }

// fleetTypeGroups: Zweige, deren Arten zur Wahl stehen (alle Betriebsmittel; Maschinen gehören nicht dazu).
var fleetTypeGroups = []string{"fleet", "pressure", "building"}

// fleetTypeChoice: eine Art zum Ankreuzen.
type fleetTypeChoice struct {
	Key, Label string
	Default    bool // ohne Auswahl dabei
}

// fleetTypeChoices: alle wählbaren Arten, nach Zweig.
func fleetTypeChoices() []fleetTypeChoice {
	var out []fleetTypeChoice
	for _, g := range fleetTypeGroups {
		for _, t := range infraTypes {
			if infraTypeGroup(t.Key) == g {
				out = append(out, fleetTypeChoice{t.Key, t.Label, g == "fleet"})
			}
		}
	}
	return out
}

// fleetTypes: die gewählten Arten. Leer (so sind auch alle Exporte vor 0.82.488 gespeichert) = Fahrzeuge und Anhänger.
func fleetTypes(cfg map[string]string) ([]string, error) {
	v := strings.TrimSpace(cfg[fleetTypeField])
	var picked []string
	if v != "" {
		picked = strings.Split(v, ",")
	}
	var out []string
	for _, c := range fleetTypeChoices() {
		if v == "" && c.Default || slices.Contains(picked, c.Key) {
			out = append(out, c.Key)
			picked = slices.DeleteFunc(picked, func(x string) bool { return x == c.Key })
		}
	}
	if len(out) == 0 {
		return nil, errors.New("Bitte mindestens eine Art von Betriebsmitteln wählen.")
	}
	if len(picked) > 0 {
		return nil, errors.New("Eine gewählte Art von Betriebsmitteln gibt es nicht.")
	}
	return out, nil
}

// normalizeFleetTypes: feste Reihenfolge; die Vorgabe wird leer gespeichert, damit sie genau die bisherige Einrichtung
// ist. Ungültiges bleibt stehen, fleetConfig lehnt es ab.
func normalizeFleetTypes(cfg map[string]string) {
	types, err := fleetTypes(cfg)
	if err != nil {
		return
	}
	cfg[fleetTypeField] = strings.Join(types, ",")
	if def, _ := fleetTypes(nil); slices.Equal(types, def) {
		cfg[fleetTypeField] = ""
	}
}

// fleetTypeNames: die gewählten Arten in Worten.
func fleetTypeNames(cfg map[string]string) string {
	types, err := fleetTypes(cfg)
	if err != nil {
		return err.Error()
	}
	for i, t := range types {
		types[i] = infraTypeLabel(t)
	}
	return strings.Join(types, ", ")
}

// fleetConfig: Einrichtung ohne die Geräte (Daily setzt fileExportConfig).
func fleetConfig(id string, cfg map[string]string, drive func(id string) (*networkDrive, error)) (energie.ExportConfig, error) {
	c := energie.ExportConfig{ConnectionID: id, RunEvery: 24 * time.Hour}
	var err error
	if c.RetentionDays, err = efficioNumber(cfg, "retention_days", fleetRetention, "Aufbewahrung in Tagen"); err != nil {
		return c, err
	}
	if err = energie.CheckDailyRetention(c.RetentionDays); err != nil {
		return c, err
	}
	if err = fileExportFormat(cfg, &c, fleetPrefix); err != nil {
		return c, err
	}
	if d := strings.TrimSpace(cfg[fleetDeptField]); d != "" && !meterUUIDRe.MatchString(d) {
		return c, errors.New("Die gewählte Abteilung ist ungültig.")
	}
	if _, err = fleetTypes(cfg); err != nil {
		return c, err
	}
	c.Target, err = fileExportTarget(cfg, drive)
	return c, err
}

// fileExportConfig: Einrichtung einer Efficio- oder Fuhrpark-Verbindung.
func (h *Handler) fileExportConfig(ctx context.Context, id, kind string, cfg map[string]string) (energie.ExportConfig, error) {
	if kind != fleetKind {
		return efficioConfig(id, cfg, h.efficioDriveLookup(ctx))
	}
	c, err := fleetConfig(id, cfg, h.efficioDriveLookup(ctx))
	if err != nil {
		return c, err
	}
	dept := strings.TrimSpace(cfg[fleetDeptField])
	if _, err := h.fleetDepts(ctx, h.db, dept); err != nil {
		return c, err
	}
	c.Check = h.fleetCheck(id, cfg)
	c.Daily = func(ctx context.Context, q energie.Querier) ([]energie.DailyMeter, error) {
		return h.fleetMeters(ctx, q, cfg)
	}
	return c, nil
}

// fleetCheck sperrt die Verbindung bis zum Ende der Transaktion q gegen Änderungen; energie.ErrConfigChanged, wenn
// ihre Konfiguration nicht mehr cfg ist oder es sie nicht mehr gibt.
func (h *Handler) fleetCheck(id string, cfg map[string]string) func(context.Context, energie.Querier) error {
	seen := maps.Clone(cfg)
	return func(ctx context.Context, q energie.Querier) error {
		var raw []byte
		err := q.QueryRow(ctx, `SELECT config FROM import_export_connections WHERE id = $1::uuid FOR SHARE`, id).Scan(&raw)
		if errors.Is(err, pgx.ErrNoRows) {
			return energie.ErrConfigChanged
		}
		if err != nil {
			return err
		}
		if now, _ := h.connConfigOf(raw); !maps.Equal(now, seen) {
			return energie.ErrConfigChanged
		}
		return nil
	}
}

// fleetDepts: die Abteilung samt Unterabteilungen; leer bei „alle“. Eine gelöschte Abteilung ist ein Fehler –
// der Export steht dann, statt alle Geräte zu liefern.
func (h *Handler) fleetDepts(ctx context.Context, q energie.Querier, dept string) ([]string, error) {
	if dept == "" {
		return nil, nil
	}
	if h.db == nil {
		return nil, errors.New("keine Datenbank")
	}
	deps, err := deptSubtreeOf(ctx, q, []string{strings.ToLower(dept)})
	if err != nil {
		componentLog("energiedaten").Error().Err(err).Msg("fuhrpark-export: abteilung laden")
		return nil, errors.New("Die Abteilung konnte nicht geladen werden.")
	}
	if len(deps) == 0 {
		return nil, errors.New("Die gewählte Abteilung gibt es nicht mehr. Bitte in den Einstellungen neu wählen.")
	}
	return deps, nil
}

// fleetMeters: aktive Betriebsmittel der gewählten Arten mit ihren Größen, nach Name; ohne Anlagen im Bau. Mit
// Abteilung nur deren Geräte (Geräte ohne Abteilung gehören dann nicht dazu).
func (h *Handler) fleetMeters(ctx context.Context, q energie.Querier, cfg map[string]string) ([]energie.DailyMeter, error) {
	types, err := fleetTypes(cfg)
	if err != nil {
		return nil, err
	}
	dept := strings.TrimSpace(cfg[fleetDeptField])
	deps, err := h.fleetDepts(ctx, q, dept)
	if err != nil {
		return nil, err
	}
	rows, err := q.Query(ctx, `SELECT i.id::text, i.name FROM infrastructure i
		WHERE i.active AND i.type::text = ANY($1::text[])
			AND NOT EXISTS (SELECT 1 FROM infrastructure_construction c WHERE c.infrastructure_id = i.id)
			AND ($2 = '' OR EXISTS (SELECT 1 FROM infrastructure_department d WHERE d.infrastructure_id = i.id AND d.department_id::text = ANY($3::text[])))
		ORDER BY lower(i.name), i.id`, types, dept, deps)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids, names []string
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		ids, names = append(ids, id), append(names, name)
	}
	if err := rows.Err(); err != nil || len(ids) == 0 {
		return nil, err
	}
	cfgs, err := readings.ConfigsOf(ctx, q, ids)
	if err != nil {
		return nil, err
	}
	var out []energie.DailyMeter
	for i, id := range ids {
		s := readings.CountersOf(cfgs[id])
		for _, x := range []struct {
			size string
			cfg  *readings.Config
		}{{energie.SizeHours, s.Hours}, {energie.SizeKm, s.Km}, {energie.SizeFuel, s.Tank}} {
			if x.cfg != nil {
				out = append(out, energie.DailyMeter{InfraID: id, Name: names[i], Size: x.size, FieldID: x.cfg.FieldID})
			}
		}
	}
	return out, nil
}

// ── Rechte ──────────────────────────────────────────────────

// fleetScope: wo die Person einen Fuhrpark-Export mit perm (export.read, export.write) nutzen darf – überall
// oder in deps (samt Unterabteilungen). Es zählt die Schnittmenge aus Export-Recht, Betriebsmitteln und Anlagen.
func (h *Handler) fleetScope(r *http.Request, perm string) (all bool, deps []string, err error) {
	if h.rbac == nil { // nur in Tests mit hasPermHook
		ok := h.hasPermHook != nil && h.hasPermHook(r, perm) && h.hasPermHook(r, permEquipmentView) && h.hasPermHook(r, "infrastructure.view")
		return ok, nil, nil
	}
	u := getUser(r)
	if u == nil {
		return false, nil, nil
	}
	all = true
	for _, perms := range [][]string{{perm}, {permEquipmentView}, {"infrastructure.view", "infrastructure.edit"}} {
		a, d, ok, err := h.permScopeOf(r.Context(), u, perms...)
		switch {
		case err != nil || !ok:
			return false, nil, err
		case a:
		case all:
			all, deps = false, d
		default:
			deps = slices.DeleteFunc(slices.Clone(deps), func(x string) bool { return !slices.Contains(d, x) })
		}
	}
	return all, deps, nil
}

func (h *Handler) fleetDeptAllowed(r *http.Request, perm, dept string) bool {
	all, deps, err := h.fleetScope(r, perm)
	if err != nil {
		componentLog("energiedaten").Error().Err(err).Msg("fuhrpark-export: rechte prüfen")
		return false
	}
	return all || dept != "" && slices.Contains(deps, strings.ToLower(dept))
}

// fleetCfgAllowed: Abteilungsgrenze einer geladenen Export-Verbindung; andere Arten sind immer frei.
func (h *Handler) fleetCfgAllowed(r *http.Request, perm, kind string, cfg map[string]string) bool {
	return kind != fleetKind || h.fleetDeptAllowed(r, perm, strings.TrimSpace(cfg[fleetDeptField]))
}

// fleetConnAllowed: Abteilungsgrenze einer gespeicherten Export-Verbindung; andere Arten sind immer frei.
func (h *Handler) fleetConnAllowed(r *http.Request, perm, id string) bool {
	if h.db == nil || !meterUUIDRe.MatchString(id) {
		return true // die Seite meldet „nicht gefunden“
	}
	var dept string
	if err := h.db.QueryRow(r.Context(), `SELECT COALESCE((SELECT 'x' || COALESCE(config->>'filter_department_id', '')
		FROM import_export_connections WHERE id = $1::uuid AND direction = 'export' AND kind = $2), '')`, id, fleetKind).Scan(&dept); err != nil {
		componentLog("energiedaten").Error().Err(err).Msg("fuhrpark-export: verbindung laden")
		return false
	}
	return dept == "" || h.fleetDeptAllowed(r, perm, strings.TrimSpace(dept[1:]))
}

// Meldungen beim Speichern und Bedienen, für die Person gedacht.
var (
	errFleetDenied = errors.New("Dieser Fuhrpark-Export umfasst Geräte außerhalb deiner Abteilungen. Bitte bei „Nur Abteilung“ eine deiner Abteilungen wählen.")
	errFleetTarget = errors.New("An diesem Ziel legt schon ein anderer Fuhrpark-Export Dateien mit demselben Namen ab. Nicht gespeichert – bitte bei „Dateiname beginnt mit“ etwas anderes eintragen.")
	errFleetStale  = errors.New("Die Verbindung wurde gerade von jemand anderem geändert. Nicht gespeichert – bitte die Seite neu laden.")
)

func fleetUserErr(err error) bool {
	return errors.Is(err, errFleetDenied) || errors.Is(err, errFleetTarget) || errors.Is(err, errFleetStale)
}

const fleetResetNotice = " – Abteilung geändert: Die bisherigen Dateien wurden entfernt, der Export beginnt in der kommenden Nacht neu (sofort mit „Jetzt exportieren“). Schon zugestellte Dateien am Ziel bitte dort löschen."

// fleetLocked führt fn in einer Transaktion aus. Eine Export-Verbindung ist darin gesperrt und die Abteilungsgrenze
// am gesperrten Stand geprüft (errFleetDenied).
func (h *Handler) fleetLocked(r *http.Request, direction, id string, fn func(tx pgx.Tx) error) error {
	ctx := r.Context()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if direction == "export" {
		var kind string
		var raw []byte
		err := tx.QueryRow(ctx, `SELECT kind, config FROM import_export_connections WHERE id = $1 AND direction = 'export' FOR UPDATE`, id).Scan(&kind, &raw)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if cfg, _ := h.connConfigOf(raw); err == nil && !h.fleetCfgAllowed(r, "export.write", kind, cfg) {
			return errFleetDenied
		}
	}
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// fleetSave legt einen Fuhrpark-Export an (id = "") oder ändert ihn. config: Klartext, sealed: zum Speichern,
// stored: die beim Laden gelesene Konfiguration. reset: Die Abteilung ist eine andere, der Export beginnt neu.
func (h *Handler) fleetSave(r *http.Request, id, name string, config map[string]string, sealed, stored []byte) (saved string, reset bool, err error) {
	if !h.fleetCfgAllowed(r, "export.write", fleetKind, config) {
		return "", false, errFleetDenied
	}
	ctx := r.Context()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return "", false, err
	}
	defer tx.Rollback(ctx)
	// Nacheinander speichern: sonst nähmen zwei zugleich dasselbe Ziel.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('fleet_export_save'))`); err != nil {
		return "", false, err
	}
	if id != "" {
		var raw []byte
		if err := tx.QueryRow(ctx, `SELECT config FROM import_export_connections WHERE id = $1 AND direction = 'export' FOR UPDATE`, id).Scan(&raw); err != nil {
			return "", false, err
		}
		if !bytes.Equal(raw, stored) {
			return "", false, errFleetStale
		}
		old, _ := h.connConfigOf(raw)
		if !h.fleetCfgAllowed(r, "export.write", fleetKind, old) {
			return "", false, errFleetDenied
		}
		reset = !strings.EqualFold(strings.TrimSpace(old[fleetDeptField]), strings.TrimSpace(config[fleetDeptField]))
	}
	if err := h.fleetTargetFree(ctx, tx, id, config); err != nil {
		return "", false, err
	}
	if id == "" {
		err = tx.QueryRow(ctx, `INSERT INTO import_export_connections (direction, kind, name, config, created_by)
			VALUES ('export', $1, $2, $3, $4) RETURNING id::text`, fleetKind, name, sealed, getUser(r).ID).Scan(&id)
	} else {
		_, err = tx.Exec(ctx, `UPDATE import_export_connections SET name = $2, config = $3, updated_at = NOW() WHERE id = $1`, id, name, sealed)
	}
	if err == nil && reset {
		err = fleetReset(ctx, tx, id)
	}
	if err != nil {
		return "", false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", false, err
	}
	if reset {
		componentLog("energiedaten").Info().Str("verbindung", id).Str("benutzer", getUser(r).ID).Msg("fuhrpark-export: abteilung geändert, dateien entfernt")
	}
	return id, reset, nil
}

// fleetReset verwirft Dateien, Zeilen und Stand eines Exports: Sie enthalten Geräte der bisherigen Abteilung, auch
// die Hinweise im Protokoll nennen deren Kennungen. Die Zeilen der Läufe bleiben.
func fleetReset(ctx context.Context, tx pgx.Tx, id string) error {
	for _, q := range []string{
		`DELETE FROM energy_export_files WHERE connection_id = $1::uuid`,
		`DELETE FROM energy_export_state WHERE connection_id = $1::uuid`,
		`UPDATE energy_export_runs SET message = '' WHERE connection_id = $1::uuid AND message <> ''`,
		`INSERT INTO energy_export_runs (connection_id, started_at, finished_at, result, message)
			VALUES ($1::uuid, now(), now(), 'nothing', 'Abteilung geändert: bisherige Dateien entfernt, der Export beginnt neu.')`,
	} {
		if _, err := tx.Exec(ctx, q, id); err != nil {
			return err
		}
	}
	return nil
}

// fleetTargetKey: derselbe Ablageort ergibt denselben Schlüssel; "" beim Abholen im PDH (jeder Export hat seine
// eigenen Dateien). FTP und SFTP zählen als derselbe Server. Ein Ordner ohne „/“ am Anfang hängt am Benutzer.
func fleetTargetKey(t energie.Target) string {
	server := func(host, user, folder string) string {
		folder = path.Clean(folder) // "" wird "."
		if !strings.HasPrefix(folder, "/") {
			folder = user + ":" + folder
		}
		return strings.ToLower("ftp|" + host + "|" + folder)
	}
	switch x := t.(type) {
	case energie.DirTarget:
		dir := filepath.Clean(x.Dir)
		if abs, err := filepath.Abs(dir); err == nil {
			dir = abs // „ablage“ und der volle Pfad dorthin sind derselbe Ordner
		}
		return strings.ToLower("dir|" + dir)
	case energie.FTPTarget:
		return server(x.Host, x.User, x.Folder)
	case energie.SFTPTarget:
		return server(x.Host, x.User, x.Folder)
	}
	return ""
}

// fleetTargetFree: errFleetTarget, wenn ein anderer Fuhrpark-Export (auch ein ausgeschalteter) am selben Ziel
// Dateien mit demselben Namen ablegt – sie würden sich gegenseitig überschreiben.
func (h *Handler) fleetTargetFree(ctx context.Context, tx pgx.Tx, id string, config map[string]string) error {
	drive := h.efficioDriveLookup(ctx)
	mine, err := fleetConfig(id, config, drive)
	if err != nil {
		return err
	}
	key := fleetTargetKey(mine.Target)
	if key == "" {
		return nil
	}
	rows, err := tx.Query(ctx, `SELECT config FROM import_export_connections WHERE direction = 'export' AND kind = $1 AND id::text <> $2`, fleetKind, id)
	if err != nil {
		return err
	}
	others, err := pgx.CollectRows(rows, pgx.RowTo[[]byte])
	if err != nil {
		return err
	}
	for _, raw := range others {
		cfg, _ := h.connConfigOf(raw)
		o, err := fleetConfig("", cfg, drive)
		if err == nil && fleetTargetKey(o.Target) == key && strings.EqualFold(o.Prefix, mine.Prefix) {
			return errFleetTarget
		}
	}
	return nil
}

// fleetDeptOptions: Abteilungen für „Nur Abteilung“, die die Person wählen darf, samt schon gespeicherter;
// all: sie darf auch „alle“ wählen.
func (h *Handler) fleetDeptOptions(r *http.Request, stored []string) (opts []KindOption, all bool) {
	all, deps, err := h.fleetScope(r, "export.write")
	if err != nil {
		componentLog("energiedaten").Error().Err(err).Msg("fuhrpark-export: abteilungen laden")
		return nil, false
	}
	for _, o := range h.simpleOptions(r.Context(), `SELECT id::text, name FROM departments
		WHERE (active AND ($1 OR id::text = ANY($2::text[]))) OR id::text = ANY($3::text[]) ORDER BY lower(name), id`, all, deps, stored) {
		opts = append(opts, KindOption(o))
	}
	return opts, all
}

func (h *Handler) deptName(ctx context.Context, id string) string {
	var name string
	if h.db == nil || h.db.QueryRow(ctx, `SELECT name FROM departments WHERE id::text = lower($1)`, id).Scan(&name) != nil {
		return "(Abteilung nicht gefunden)"
	}
	return name
}

// fleetSettings: die wichtigsten Einstellungen in Worten.
func (h *Handler) fleetSettings(ctx context.Context, cfg map[string]string, ec energie.ExportConfig) []connConfigRow {
	dept := "alle Abteilungen"
	if d := strings.TrimSpace(cfg[fleetDeptField]); d != "" {
		dept = h.deptName(ctx, d) + " mit Unterabteilungen"
	}
	return []connConfigRow{
		{"Datei", "eine je Tag, kurz nach Mitternacht"},
		{"Dateiname", ec.Prefix + "_JJJJMMTT.csv"},
		{"Arten", fleetTypeNames(cfg)},
		{"Geräte", dept},
		{"Aufbewahrung", strconv.Itoa(ec.RetentionDays) + " Tage"},
		{"Ablage", ec.Target.Label()},
	}
}

// ── Kennungen ───────────────────────────────────────────────

// fleetKeyRow: ein Gerät in der Karte „Kennungen“.
type fleetKeyRow struct {
	InfraID, Name string
	Keys          []fleetKeyField
}

type fleetKeyField struct {
	Owner, Label, Key string
	Proposed          bool
}

func (h *Handler) fleetKeyRows(ctx context.Context, cfg map[string]string) ([]fleetKeyRow, error) {
	ms, err := h.fleetMeters(ctx, h.db, cfg)
	if err != nil {
		return nil, err
	}
	if ms, err = h.energyStore().DailyKeys(ctx, ms); err != nil {
		return nil, err
	}
	var out []fleetKeyRow
	for _, m := range ms {
		if len(out) == 0 || out[len(out)-1].InfraID != m.InfraID {
			out = append(out, fleetKeyRow{InfraID: m.InfraID, Name: m.Name})
		}
		label := m.Size
		for _, s := range energie.DailySizes {
			if s.Key == m.Size {
				label = s.Label
			}
		}
		row := &out[len(out)-1]
		row.Keys = append(row.Keys, fleetKeyField{Owner: m.Owner(), Label: label, Key: m.Key, Proposed: m.Proposed})
	}
	return out, nil
}

// FleetKeysWeb: POST /export/connections/{id}/efficio/keys-web – Kennungen ändern (Felder key:<Gerät>|<Größe>).
func (h *Handler) FleetKeysWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !h.efficioCan(r, "export.write", id) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	if h.Mirror().On {
		http.Error(w, energie.ErrStandby.Error(), http.StatusConflict)
		return
	}
	ctx := r.Context()
	_, kind, _, cfg, err := h.efficioRow(ctx, id)
	if err != nil && !isConnSecretErr(err) || kind != fleetKind || h.energyStore() == nil {
		http.NotFound(w, r)
		return
	}
	if !h.fleetCfgAllowed(r, "export.write", kind, cfg) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	back := func(key, msg string) {
		http.Redirect(w, r, "/export/connections/"+id+"/efficio?"+key+"="+url.QueryEscape(msg)+"#kennungen", http.StatusSeeOther)
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Formular konnte nicht gelesen werden", http.StatusBadRequest)
		return
	}
	keys := map[string]string{}
	for k, v := range r.PostForm {
		if o, ok := strings.CutPrefix(k, "key:"); ok && len(v) > 0 {
			keys[o] = v[0]
		}
	}
	check := h.fleetCheck(id, cfg)
	n, err := h.energyStore().SaveDailyKeys(ctx, func(ctx context.Context, q energie.Querier) ([]energie.DailyMeter, error) {
		if err := check(ctx, q); err != nil {
			return nil, err
		}
		return h.fleetMeters(ctx, q, cfg)
	}, keys, getUser(r).ID)
	var ke *energie.DailyKeyError
	switch {
	case errors.As(err, &ke):
		back("err", ke.Error())
	case errors.Is(err, energie.ErrConfigChanged):
		back("err", errFleetStale.Error())
	case err != nil:
		componentLog("energiedaten").Error().Err(err).Msg("fuhrpark-export: kennungen speichern")
		back("err", "Die Kennungen konnten nicht gespeichert werden.")
	case n == 0:
		back("notice", "Keine Kennung geändert.")
	default:
		componentLog("energiedaten").Info().Str("verbindung", id).Str("benutzer", getUser(r).ID).Int("anzahl", n).Msg("fuhrpark-export: kennungen geändert")
		back("notice", "Kennungen gespeichert. Sie gelten ab der nächsten Datei; vorhandene Dateien behalten ihre bisherigen.")
	}
}

// ── Widget „Energie-Exporte“ ────────────────────────────────

// loadListFileExports: Zustand der Efficio- und Fuhrpark-Exporte, die die Person sehen darf; Fehler zuerst.
func loadListFileExports(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	r, err := h.areaRequest(ctx, uid, "export.read")
	if r == nil || err != nil {
		return []listItem(nil), err
	}
	out, err := h.fileExportItems(r)
	return out[:min(len(out), widgetRows)], err
}

// fileExportItems: alle sichtbaren Exporte – Fehler zuerst, ausgeschaltete zuletzt.
func (h *Handler) fileExportItems(r *http.Request) ([]listItem, error) {
	ctx := r.Context()
	rows, err := h.db.Query(ctx, `SELECT c.id::text, c.name, c.kind, c.enabled, c.config,
			(SELECT max(started_at) FROM energy_export_runs WHERE connection_id = c.id),
			COALESCE((SELECT x.result = 'error' AND x.started_at > now() - CASE WHEN c.kind = 'fuhrpark' THEN interval '20 minutes' ELSE interval '10 minutes' END
				FROM energy_export_runs x WHERE x.connection_id = c.id ORDER BY x.started_at DESC, x.id DESC LIMIT 1), false),
			(SELECT count(*) FROM energy_export_files WHERE connection_id = c.id AND version > delivered_version),
			EXISTS (SELECT 1 FROM energy_export_files WHERE connection_id = c.id AND version > delivered_version AND last_error <> '')
		FROM import_export_connections c WHERE c.direction = 'export' AND c.kind = ANY($1::text[]) ORDER BY lower(c.name), c.id`,
		[]string{efficioKind, fleetKind})
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type export struct {
		id, name, kind          string
		enabled, runErr, failed bool
		raw                     []byte
		last                    *time.Time
		waiting                 int
	}
	var list []export
	for rows.Next() {
		var x export
		if err := rows.Scan(&x.id, &x.name, &x.kind, &x.enabled, &x.raw, &x.last, &x.runErr, &x.waiting, &x.failed); err != nil {
			return nil, err
		}
		list = append(list, x)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	lang := ctxLang(ctx)
	var bad, good, off []listItem
	for _, x := range list {
		if !h.efficioCan(r, "export.read", x.id) {
			continue
		}
		it := listItem{Icon: "ti-files", Title: x.name, URL: "/export/connections/" + x.id + "/efficio", Badge: tr(lang, "in Ordnung"), BadgeClass: "b-gray"}
		last := tr(lang, "noch kein Lauf")
		if x.last != nil {
			last = tr(lang, "letzter Lauf") + " " + x.last.Local().Format("02.01.2006 15:04")
		}
		it.Sub = joinSub(exportKindLabel(x.kind), last)
		cfg, cerr := h.openConnJSON(x.raw)
		if cerr == nil {
			_, cerr = h.fileExportConfig(ctx, x.id, x.kind, cfg)
		}
		switch {
		case !x.enabled:
			it.Badge = tr(lang, "aus")
		case cerr != nil:
			it.Badge, it.BadgeClass = tr(lang, "Einstellungen prüfen"), "b-red"
		case x.runErr || x.failed:
			it.Badge, it.BadgeClass = tr(lang, "Fehler"), "b-red"
		case x.waiting > 0:
			it.Badge = countText(lang, x.waiting, "Datei wartet", "Dateien warten")
		}
		switch {
		case it.BadgeClass == "b-red":
			bad = append(bad, it)
		case x.enabled:
			good = append(good, it)
		default:
			off = append(off, it)
		}
	}
	return append(append(bad, good...), off...), nil
}

// fleetStoredDepts: die gespeicherten Abteilungen, damit das Formular auch eine inaktive anzeigt.
func fleetStoredDepts(conns []ConnectionView) []string {
	out := []string{}
	for _, c := range conns {
		var cfg map[string]string
		if c.Kind == fleetKind && json.Unmarshal([]byte(c.ConfigJSON), &cfg) == nil && cfg[fleetDeptField] != "" {
			out = append(out, strings.ToLower(cfg[fleetDeptField]))
		}
	}
	return out
}

var errMCPIOFleet = errors.New("Der Fuhrpark-Export hat keine Felder zum Zuordnen – seine Zeilen kommen von den Betriebsmitteln")
