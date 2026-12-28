package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/readings"
	"pdh/internal/modules/energie"
)

// Export „Fuhrpark“ (0.82.472, Betriebsmittel Teil 3): eine Datei je Tag mit Betriebsstunden, Kilometerstand und
// Tankmenge der Fahrzeuge und Anhänger. Ablage, Seite „Dateien & Protokoll“, Schlüssel und Takt teilt er sich mit
// dem Efficio-Export (export_efficio.go); die Dateien erzeugt energie.Exporter (daily.go).
//
// Abteilungsgrenze: Eine Einrichtung gilt für alle Geräte oder für eine Abteilung samt Unterabteilungen
// (filter_department_id). Einrichten, bedienen und herunterladen darf sie nur, wer Export-Recht, Betriebsmittel
// und Anlagen in genau diesem Umfang hat.

const (
	fleetKind      = "fuhrpark"
	fleetDeptField = "filter_department_id"

	fleetPrefix    = "fuhrpark"
	fleetRetention = 90 // Tage
)

// fileExportKind: Export-Arten, die Dateien erzeugen und keine Felder zum Zuordnen haben.
func fileExportKind(kind string) bool { return kind == efficioKind || kind == fleetKind }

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
	if _, err := h.fleetDepts(ctx, dept); err != nil {
		return c, err
	}
	c.Daily = func(ctx context.Context) ([]energie.DailyMeter, error) { return h.fleetMeters(ctx, dept) }
	return c, nil
}

// fleetDepts: die Abteilung samt Unterabteilungen; leer bei „alle“. Eine gelöschte Abteilung ist ein Fehler –
// der Export steht dann, statt alle Geräte zu liefern.
func (h *Handler) fleetDepts(ctx context.Context, dept string) ([]string, error) {
	if dept == "" {
		return nil, nil
	}
	if h.db == nil {
		return nil, errors.New("keine Datenbank")
	}
	deps, err := h.deptSubtree(ctx, []string{strings.ToLower(dept)})
	if err != nil {
		componentLog("energiedaten").Error().Err(err).Msg("fuhrpark-export: abteilung laden")
		return nil, errors.New("Die Abteilung konnte nicht geladen werden.")
	}
	if len(deps) == 0 {
		return nil, errors.New("Die gewählte Abteilung gibt es nicht mehr. Bitte in den Einstellungen neu wählen.")
	}
	return deps, nil
}

// fleetMeters: aktive Fahrzeuge und Anhänger mit ihren Größen, nach Name; ohne Anlagen im Bau. Mit Abteilung nur
// deren Geräte (Geräte ohne Abteilung gehören dann nicht dazu).
func (h *Handler) fleetMeters(ctx context.Context, dept string) ([]energie.DailyMeter, error) {
	deps, err := h.fleetDepts(ctx, dept)
	if err != nil {
		return nil, err
	}
	rows, err := h.db.Query(ctx, `SELECT i.id::text, i.name FROM infrastructure i
		WHERE i.active AND i.type::text = ANY($1::text[])
			AND NOT EXISTS (SELECT 1 FROM infrastructure_construction c WHERE c.infrastructure_id = i.id)
			AND ($2 = '' OR EXISTS (SELECT 1 FROM infrastructure_department d WHERE d.infrastructure_id = i.id AND d.department_id::text = ANY($3::text[])))
		ORDER BY lower(i.name), i.id`, strings.Fields(infraGroupTypes("fleet")), dept, deps)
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
	cfgs, err := readings.ConfigsOf(ctx, h.db, ids)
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

const fleetDenied = "Dieser Fuhrpark-Export umfasst Geräte außerhalb deiner Abteilungen. Bitte bei „Nur Abteilung“ eine deiner Abteilungen wählen."

// fleetSaveError: Darf die Person diese Einrichtung speichern? id = vorhandene Verbindung ("" beim Anlegen).
func (h *Handler) fleetSaveError(r *http.Request, id, kind string, config map[string]string) error {
	if kind != fleetKind {
		return nil
	}
	if !h.fleetDeptAllowed(r, "export.write", strings.TrimSpace(config[fleetDeptField])) || id != "" && !h.fleetConnAllowed(r, "export.write", id) {
		return errors.New(fleetDenied)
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
	dept := "alle Fahrzeuge und Anhänger"
	if d := strings.TrimSpace(cfg[fleetDeptField]); d != "" {
		dept = h.deptName(ctx, d) + " mit Unterabteilungen"
	}
	return []connConfigRow{
		{"Datei", "eine je Tag, kurz nach Mitternacht"},
		{"Dateiname", ec.Prefix + "_JJJJMMTT.csv"},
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

func (h *Handler) fleetKeyRows(ctx context.Context, dept string) ([]fleetKeyRow, error) {
	ms, err := h.fleetMeters(ctx, dept)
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
	ms, err := h.fleetMeters(ctx, strings.TrimSpace(cfg[fleetDeptField]))
	n := 0
	if err == nil {
		n, err = h.energyStore().SaveDailyKeys(ctx, ms, keys, getUser(r).ID)
	}
	var ke *energie.DailyKeyError
	switch {
	case errors.As(err, &ke):
		back("err", ke.Error())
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
			COALESCE((SELECT x.result = 'error' AND x.started_at > now() - interval '10 minutes'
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

var errMCPIOFleet = errors.New("Der Fuhrpark-Export hat keine Felder zum Zuordnen – seine Zeilen kommen von den Fahrzeugen und Anhängern")
