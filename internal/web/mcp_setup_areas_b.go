package web

// „Einrichten“, Teil b: Etiketten, Export-Vorlagen, Export-Zuordnungen, Folien, Leitstände,
// Startseite, Schnellstart, Menü – dazu als Vorschlag neue Export-Verbindungen und der
// Einkaufsbericht. Regeln wie in mcp_setup_areas.go: Recht, Prüfung und Speichern sind die der
// jeweiligen Seite, alles läuft über die Transaktion, nichts löst etwas nach außen aus.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/scheduler"
	"pdh/internal/modules/calc"
)

type setupCtxKey int

// setupCtxUndo: dieses Speichern nimmt eine Änderung zurück.
const setupCtxUndo setupCtxKey = 1

func setupUndoing(r *http.Request) bool {
	on, _ := r.Context().Value(setupCtxUndo).(bool)
	return on
}

// setupByAI: die Anfrage kommt vom KI-Zugang (auch beim Probelauf eines Vorschlags).
func setupByAI(r *http.Request) bool {
	_, ai := mcpTokenFrom(r)
	return ai
}

// setupSetting: eine Einstellung auf der Transaktion lesen.
func setupSetting(ctx context.Context, q setupDB, key, fallback string) (string, error) {
	var v string
	err := q.QueryRow(ctx, `SELECT value FROM app_settings WHERE key = $1`, key).Scan(&v)
	if errors.Is(err, pgx.ErrNoRows) {
		return fallback, nil
	}
	return v, err
}

// setupDecode: Wert aus JSON in die Form der Seite bringen.
func setupDecode(v, into any) error {
	b, err := json.Marshal(v)
	if err == nil {
		err = json.Unmarshal(b, into)
	}
	if err != nil {
		return uiError("Ungültige Eingabe – bitte die Form wie bei setup_get angeben.")
	}
	return nil
}

func setupStrings(m map[string]any, k string) []string {
	l, _ := m[k].([]any)
	out := []string{}
	for _, e := range l {
		if s, ok := e.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// setupListItems: Auswahlliste mit festem Recht (Kennung, Titel); ohne Treffer leer statt null.
func (h *Handler) setupListItems(ctx context.Context, query string) ([]setupItem, error) {
	out, err := h.setupItems(ctx, query)
	if out == nil {
		out = []setupItem{}
	}
	return out, err
}

const (
	setupDepartmentsSQL = `SELECT id::text, name FROM departments ORDER BY lower(name) LIMIT 500`
	setupGroupsSQL      = `SELECT id::text, name FROM user_groups ORDER BY lower(name) LIMIT 500`
)

func (h *Handler) setupChoiceLists(ctx context.Context, queries map[string]string) (map[string][]setupItem, error) {
	out := map[string][]setupItem{}
	for k, q := range queries {
		list, err := h.setupListItems(ctx, q)
		if err != nil {
			return nil, err
		}
		out[k] = list
	}
	return out, nil
}

// ── Etiketten ───────────────────────────────────────────────

var setupLabelElementFields = []setupField{
	{Key: "key", Label: "Feld", Type: "text", Max: 40},
	{Key: "x", Label: "X (mm)", Type: "number"},
	{Key: "y", Label: "Y (mm)", Type: "number"},
	{Key: "w", Label: "Breite", Type: "number"},
	{Key: "h", Label: "Höhe", Type: "number"},
	{Key: "size", Label: "Schrift (pt)", Type: "number"},
	{Key: "minsize", Label: "Verkleinern bis (pt, 0 = aus)", Type: "number"},
	{Key: "bold", Label: "Fett", Type: "bool"},
	{Key: "mono", Label: "Festbreite", Type: "bool"},
	{Key: "align", Label: "Ausrichtung", Type: "enum", Options: []string{"", "left", "center", "right"}},
	{Key: "max", Label: "Zeichen höchstens", Type: "number"},
	{Key: "lines", Label: "Zeilen", Type: "number"},
	{Key: "line", Label: "Unterstrich", Type: "bool"},
	{Key: "prefix", Label: "Vorsatz", Type: "text", Max: 100},
	{Key: "text", Label: "Freitext", Type: "text", Max: 500},
	{Key: "visible", Label: "Sichtbar", Type: "bool"},
	{Key: "id", Label: "Kennung", Type: "text", Max: 40},
	{Key: "name", Label: "Name", Type: "text", Max: 100},
	{Key: "rot", Label: "Drehung", Type: "number"},
	{Key: "th", Label: "Strichstärke", Type: "number"},
	{Key: "src", Label: "Barcode-Feld", Type: "text", Max: 40},
	{Key: "hri", Label: "Klartext", Type: "bool"},
	{Key: "asset", Label: "Bild der Vorlage (Kennung)", Type: "text", Max: 40},
	{Key: "fit", Label: "Darstellung des Bilds", Type: "enum", Options: labelImageFits},
}

func (h *Handler) setupCanLabels(r *http.Request) bool {
	return h.canLabelDesign(r) && (h.db == nil || !h.labelsLegacy(r.Context()))
}

func setupLabelSizeKeys() []string {
	out := []string{""}
	for _, s := range allLabelSizes() {
		out = append(out, s.Key)
	}
	return out
}

func setupLabelArea() setupArea {
	return setupArea{Key: "etiketten", Label: "Etikettenvorlage", Right: permLabelsDesign,
		Help: "elements ist die ganze Liste (Maße in mm); am besten eine vorhandene Vorlage lesen und anpassen. size leer = eigene Größe mit width und height. Die Standardvorlage legt nur die Seite fest.",
		Fields: []setupField{
			{Key: "kind", Label: "Art", Type: "enum", Options: []string{"part", "asset", "it", "kanban", "tool"}, CreateOnly: true},
			{Key: "name", Label: "Name", Type: "text", Max: labelNameMax},
			{Key: "size", Label: "Format", Type: "enum", Options: setupLabelSizeKeys()},
			{Key: "width", Label: "Breite (mm)", Type: "number"},
			{Key: "height", Label: "Höhe (mm)", Type: "number"},
			{Key: "elements", Label: "Elemente", Type: "list", Max: 100, Items: setupLabelElementFields},
		},
		Can: func(h *Handler, r *http.Request, _ string) bool { return h.setupCanLabels(r) },
		URL: func(id string) string { return "/labels/designer/" + id },
		List: func(h *Handler, r *http.Request) ([]setupItem, error) {
			list, err := h.listLabelDocs(r.Context(), "")
			out := []setupItem{}
			for _, t := range list {
				out = append(out, setupItem{ID: t.ID, Title: t.Name + " (" + labelKindLabel(t.Kind) + ")"})
			}
			return out, err
		},
		Lock: setupLockRows(`SELECT 1 FROM documents WHERE id = $1::uuid AND kind LIKE 'label.%' FOR UPDATE`),
		Load: func(_ *Handler, ctx context.Context, q setupDB, id string) (map[string]any, error) {
			t, err := getLabelDocQ(ctx, q, id)
			if errors.Is(err, errLabelGone) {
				return nil, errKISetupNotFound
			}
			if err != nil {
				return nil, err
			}
			s := t.Size()
			return map[string]any{"kind": t.Kind, "name": t.Name, "size": s.Key, "width": s.W, "height": s.H,
				"elements": t.Layout().Elements}, nil
		},
		Save: setupSaveLabel,
		Off: func(h *Handler, r *http.Request, tx pgx.Tx, id string) error {
			ctx := r.Context()
			t, err := getLabelDocQ(ctx, tx, id)
			if err != nil {
				return err
			}
			if !h.canLabelDelete(r, t.Kind) {
				return uiError("Zurücknehmen würde die Vorlage löschen – das darf nur, wer diesen Bereich verwaltet.")
			}
			var uses int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM document_uses WHERE document_id = $1::uuid`, id).Scan(&uses); err != nil {
				return err
			}
			if t.IsDefault || t.SizeDefault || uses > 0 {
				return uiError("Die Vorlage wird inzwischen verwendet (Vorgabe oder Druck) – bitte auf der Seite löschen.")
			}
			_, err = h.docStore().LabelDelete(ctx, tx, id)
			return err
		},
	}
}

func setupSaveLabel(h *Handler, r *http.Request, tx pgx.Tx, id string, cur, changed map[string]any) (string, error) {
	ctx := r.Context()
	state := setupMerge(cur, changed)
	has := func(k string) bool { _, ok := changed[k]; return ok }
	kind := setupStr(state, "kind")
	if labelKindLabel(kind) == "" {
		return id, errLabelKind
	}
	key := setupStr(state, "size")
	if (has("width") || has("height")) && !has("size") {
		key = ""
	}
	if id == "" && !has("size") && !has("width") && !has("height") {
		key = labelDefaultSize(kind).Key
	}
	var w, ht float64
	if p := setupFloat(state, "width"); p != nil {
		w = *p
	}
	if p := setupFloat(state, "height"); p != nil {
		ht = *p
	}
	s, ok := labelSizeFor(key, w, ht)
	if !ok {
		return id, errLabelSize
	}
	var elements []labelElement
	if has("elements") {
		if err := setupDecode(changed["elements"], &elements); err != nil {
			return id, err
		}
	}
	if id == "" {
		return h.createLabelDocTx(ctx, tx, kind, setupStr(state, "name"), s, elements, getUser(r).ID)
	}
	if !has("elements") {
		t, err := getLabelDocQ(ctx, tx, id)
		if err != nil {
			return id, err
		}
		elements = t.LayoutFor(s).Elements
	}
	_, err := h.saveLabelDocTx(ctx, tx, id, setupStr(state, "name"), s, elements, getUser(r).ID, "")
	return id, err
}

// ── Export-Vorlagen ─────────────────────────────────────────

func setupExportCan(h *Handler, r *http.Request, _ string) bool {
	return h.canConnectionWrite(r, "export")
}

func setupExportTemplates() setupArea {
	return setupArea{Key: "exportvorlagen", Label: "Export-Vorlage", Right: "export.write",
		Help: "Verwendet eine eingeschaltete Export-Verbindung die Vorlage, ist sie nur als Vorschlag änderbar.",
		Fields: []setupField{
			{Key: "in_use", Label: "Von eingeschaltetem Export verwendet", Type: "bool", ReadOnly: true},
			{Key: "kind", Label: "Art", Type: "enum", Options: []string{"pdf", "excel"}, CreateOnly: true},
			{Key: "name", Label: "Name", Type: "text", Max: 150},
			{Key: "title", Label: "Titel", Type: "text", Max: 200},
			{Key: "sheet_name", Label: "Tabellenblatt", Type: "text", Max: 100},
			{Key: "orientation", Label: "Ausrichtung", Type: "enum", Options: []string{"P", "L"}},
		},
		Can: setupExportCan,
		List: func(h *Handler, r *http.Request) ([]setupItem, error) {
			return h.setupListItems(r.Context(), `SELECT id::text, name || ' (' || kind || ')' FROM export_templates ORDER BY lower(name) LIMIT 500`)
		},
		// Auch die Export-Verbindungen: solange geschrieben wird, schaltet keine die Vorlage ein.
		// Tabellensperre, weil Zeilensperren neu angelegte Verbindungen nicht erfassen. Wer
		// Verbindungen schreibt, sperrt keine Vorlage – so entsteht kein Kreis.
		Lock: func(_ *Handler, ctx context.Context, tx pgx.Tx, id string) error {
			if _, err := tx.Exec(ctx, `SELECT 1 FROM export_templates WHERE id = $1::uuid FOR UPDATE`, id); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `LOCK TABLE import_export_connections IN SHARE MODE`)
			return err
		},
		NeedsProposal: func(cur, _ map[string]any) string {
			if setupBool(cur, "in_use") {
				return "Eine eingeschaltete Export-Verbindung verwendet diese Vorlage – sie ändert nur ein Mensch."
			}
			return ""
		},
		Load: func(_ *Handler, ctx context.Context, q setupDB, id string) (map[string]any, error) {
			var kind, name, title, sheet, orient string
			var inUse bool
			if err := q.QueryRow(ctx, `SELECT kind, name, title, sheet_name, orientation,
					EXISTS (SELECT 1 FROM import_export_connections c WHERE c.direction = 'export' AND c.enabled AND c.config->>'template_id' = t.id::text)
				FROM export_templates t WHERE id = $1::uuid`, id).
				Scan(&kind, &name, &title, &sheet, &orient, &inUse); err != nil {
				return nil, setupQueryState(err)
			}
			return map[string]any{"in_use": inUse, "kind": kind, "name": name, "title": title, "sheet_name": sheet, "orientation": orient}, nil
		},
		Save: func(_ *Handler, r *http.Request, tx pgx.Tx, id string, cur, changed map[string]any) (string, error) {
			state := setupMerge(cur, changed)
			kind, name, title, sheet, orient, ok, notice := checkExportTemplate(setupStr(state, "kind"), setupStr(state, "name"),
				setupStr(state, "title"), setupStr(state, "sheet_name"), setupStr(state, "orientation"))
			if !ok {
				return id, uiError(notice)
			}
			return storeExportTemplate(r.Context(), tx, id, kind, name, title, sheet, orient, getUser(r).ID)
		},
		// Ohne Schalter: löschen, aber nur unbenutzt.
		Off: func(_ *Handler, r *http.Request, tx pgx.Tx, id string) error {
			tag, err := tx.Exec(r.Context(), `DELETE FROM export_templates t WHERE t.id = $1::uuid
				AND NOT EXISTS (SELECT 1 FROM import_export_connections c WHERE c.config->>'template_id' = t.id::text)`, id)
			if err == nil && tag.RowsAffected() == 0 {
				return uiError("Die Vorlage wird inzwischen von einem Export verwendet – bitte erst dort ändern.")
			}
			return err
		},
	}
}

// ── Export-Zuordnungen ──────────────────────────────────────

const setupExportMappingMax = 1000

// setupExportConnCond: Verbindungen mit eigenen Zuordnungen (Efficio, Fuhrpark und „berechnet“ haben keine).
var setupExportConnCond = `direction = 'export' AND kind NOT IN ('efficio', 'fuhrpark', '` + calc.Kind + `')`

func setupExportMappings() setupArea {
	return setupArea{Key: "exportzuordnungen", Label: "Export-Zuordnungen", Right: "export.write", NoCreate: true,
		Help: "Kennung = Export-Verbindung. fields: Einträge mit id ändern Feldname und Notiz, ohne id mit import_mapping_id kommen dazu, nicht genannte bleiben. Bei eingeschalteter Verbindung nur als Vorschlag.",
		Fields: []setupField{
			{Key: "name", Label: "Verbindung", Type: "text", ReadOnly: true},
			{Key: "enabled", Label: "Eingeschaltet", Type: "bool", ReadOnly: true},
			{Key: "fields", Label: "Zuordnungen", Type: "list", Max: setupExportMappingMax, Merge: true, Items: []setupField{
				{Key: "id", Label: "Kennung", Type: "text", Max: 36},
				{Key: "import_mapping_id", Label: "Wert", Type: "text", Max: 36},
				{Key: "field_name", Label: "Zielfeld", Type: "text", Max: 150},
				{Key: "note", Label: "Notiz", Type: "text", Max: 500},
				{Key: "source", Label: "Quelle", Type: "text"},
			}},
		},
		Can: setupExportCan,
		URL: func(id string) string { return "/export/connections/" + id + "/preview" },
		List: func(h *Handler, r *http.Request) ([]setupItem, error) {
			return h.setupListItems(r.Context(), `SELECT id::text, name || CASE WHEN enabled THEN ' (eingeschaltet)' ELSE '' END
				FROM import_export_connections WHERE `+setupExportConnCond+` ORDER BY lower(name) LIMIT 500`)
		},
		Lock: setupLockRows(`SELECT 1 FROM import_export_connections WHERE id = $1::uuid FOR UPDATE`),
		NeedsProposal: func(cur, _ map[string]any) string {
			if setupBool(cur, "enabled") {
				return "Die Export-Verbindung ist eingeschaltet – ihre Zuordnungen ändert nur ein Mensch."
			}
			return ""
		},
		Load: func(_ *Handler, ctx context.Context, q setupDB, id string) (map[string]any, error) {
			var name string
			var enabled bool
			if err := q.QueryRow(ctx, `SELECT name, enabled FROM import_export_connections WHERE id = $1::uuid AND `+setupExportConnCond, id).
				Scan(&name, &enabled); err != nil {
				return nil, setupQueryState(err)
			}
			rows, err := q.Query(ctx, `SELECT e.id::text, e.import_mapping_id::text, e.field_name, e.note, im.name
				FROM export_mappings e JOIN import_mappings im ON im.id = e.import_mapping_id
				WHERE e.connection_id = $1::uuid ORDER BY e.created_at, e.id`, id)
			if err != nil {
				return nil, err
			}
			defer rows.Close()
			fields := []map[string]any{}
			for rows.Next() {
				var mid, imp, field, note, source string
				if err := rows.Scan(&mid, &imp, &field, &note, &source); err != nil {
					return nil, err
				}
				fields = append(fields, map[string]any{"id": mid, "import_mapping_id": imp, "field_name": field, "note": note, "source": source})
			}
			return map[string]any{"name": name, "enabled": enabled, "fields": fields}, rows.Err()
		},
		// Nur Zeilen, deren Anlage die Person im Datenaustausch sehen darf.
		Shown: func(h *Handler, r *http.Request, id string, state map[string]any) map[string]any {
			list, _ := state["fields"].([]any)
			assets, err := h.setupMappingAssets(r.Context(), list)
			var ids []string
			for _, a := range assets {
				ids = append(ids, a)
			}
			ok := map[string]bool{}
			if err == nil {
				ok = h.mcpIOReadAllow(r)("import.read", ids)
			}
			shown := []any{}
			for _, e := range list {
				if ok[assets[setupStr(setupMap(e), "import_mapping_id")]] {
					shown = append(shown, e)
				}
			}
			return setupMerge(state, map[string]any{"fields": shown})
		},
		Save: setupSaveExportMappings,
	}
}

// setupMappingAssets: Anlage je Import-Wert.
func (h *Handler) setupMappingAssets(ctx context.Context, list []any) (map[string]string, error) {
	var ids []string
	for _, e := range list {
		if id := setupStr(setupMap(e), "import_mapping_id"); isUUIDString(id) {
			ids = append(ids, id)
		}
	}
	out := map[string]string{}
	rows, err := h.db.Query(ctx, `SELECT id::text, COALESCE(infrastructure_id::text, '') FROM import_mappings WHERE id = ANY($1::uuid[])`, ids)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, asset string
		if err := rows.Scan(&id, &asset); err != nil {
			return out, err
		}
		out[id] = asset
	}
	return out, rows.Err()
}

func setupSaveExportMappings(h *Handler, r *http.Request, tx pgx.Tx, id string, cur, changed map[string]any) (string, error) {
	ctx := r.Context()
	list, ok := changed["fields"].([]any)
	if !ok {
		return id, nil
	}
	curList, _ := cur["fields"].([]any)
	old := map[string]map[string]any{}
	for _, e := range curList {
		m := setupMap(e)
		old[setupStr(m, "id")] = m
	}
	write := h.assetGuardFor(r, "export.write")
	// guard: Abteilung der Anlage des Werts, wie beim Ändern auf der Seite.
	guard := func(importMappingID string, isNew bool) error {
		var asset string
		if !isUUIDString(importMappingID) {
			return uiError(errExportSourceGone)
		}
		if err := tx.QueryRow(ctx, `SELECT COALESCE(infrastructure_id::text, '') FROM import_mappings WHERE id = $1::uuid`, importMappingID).Scan(&asset); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return uiError(errExportSourceGone)
			}
			return err
		}
		if !write(asset) || (isNew && !h.mcpIOReadAllow(r)("import.read", []string{asset})[asset]) {
			return uiError(errAssetDenied)
		}
		return nil
	}
	tok, ai := mcpTokenFrom(r)
	seen := map[string]bool{}
	for _, e := range list {
		m := setupMap(e)
		rowID := setupStr(m, "id")
		o := old[rowID]
		if rowID != "" {
			if o == nil || seen[rowID] {
				return id, uiError("Unbekannte oder doppelte Zuordnung – sie gehört nicht zu dieser Verbindung.")
			}
			seen[rowID] = true
			if imp := setupStr(m, "import_mapping_id"); imp != "" && imp != setupStr(o, "import_mapping_id") {
				return id, uiError("Der Wert einer Zuordnung bleibt – für einen anderen Wert eine neue Zeile ohne id angeben.")
			}
			m = setupMerge(o, m)
		}
		in := exportMappingCreateInput{ImportMappingID: setupStr(m, "import_mapping_id"), FieldName: setupStr(m, "field_name"), Note: setupStr(m, "note")}
		if err := in.normalize(); err != nil {
			return id, uiError(err.Error())
		}
		if o != nil && in.FieldName == setupStr(o, "field_name") && in.Note == setupStr(o, "note") {
			continue
		}
		if err := guard(in.ImportMappingID, o == nil); err != nil {
			return id, err
		}
		if o != nil {
			if _, err := tx.Exec(ctx, `UPDATE export_mappings SET field_name = $3, note = $4, updated_at = NOW()
				WHERE id = $1::uuid AND connection_id = $2::uuid`, rowID, id, in.FieldName, in.Note); err != nil {
				return id, err
			}
			continue
		}
		if ai {
			in.Note = mcpIONote(in.Note, "", tok.Prefix)
		}
		tag, err := tx.Exec(ctx, `INSERT INTO export_mappings (connection_id, import_mapping_id, field_name, note, created_by)
			SELECT $1::uuid, $2::uuid, $3::text, $4::text, NULLIF($5::text, '')::uuid
			WHERE NOT EXISTS (SELECT 1 FROM export_mappings WHERE connection_id = $1::uuid AND import_mapping_id = $2::uuid)`,
			id, in.ImportMappingID, in.FieldName, in.Note, getUser(r).ID)
		if err != nil {
			return id, err
		}
		if tag.RowsAffected() == 0 {
			return id, uiError("Dieser Wert ist in diesem Export schon ein Feld")
		}
	}
	// Entfernt wird nur beim Zurücknehmen (was die KI angelegt hat), und nur Unbenutztes.
	if !setupUndoing(r) {
		return id, nil
	}
	for rowID, o := range old {
		if seen[rowID] {
			continue
		}
		if err := guard(setupStr(o, "import_mapping_id"), false); err != nil {
			return id, err
		}
		tag, err := tx.Exec(ctx, `DELETE FROM export_mappings WHERE id = $1::uuid AND connection_id = $2::uuid AND last_exported_at IS NULL`, rowID, id)
		if err != nil {
			return id, err
		}
		if tag.RowsAffected() == 0 {
			return id, uiError("Eine Zuordnung wurde inzwischen exportiert – bitte auf der Seite entfernen.")
		}
	}
	return id, nil
}

// ── Folien des Infobildschirms ──────────────────────────────

func setupSlideKinds() []string {
	return []string{slideKindText, slideKindVorgaenge, slideKindStatsFaults, slideKindStatsTickets, slideKindStatsSetup,
		slideKindStatsDown, slideKindGrafana, slideKindWebsite, slideKindPlanShifts, slideKindPlanAbsences, slideKindPlanDuties,
		slideKindPlanMaint, slideKindTasks, slideKindProjectsYear}
}

func setupSlideState(s terminalSlide) map[string]any {
	list := func(v []string) []string { return append([]string{}, v...) }
	return map[string]any{"kind": s.Kind, "title": s.Title, "body": s.Body, "duration_seconds": s.DurationSeconds, "active": s.Active,
		"infra_ids": list(s.InfraIDs), "show_faults": s.ShowFaults, "show_tickets": s.ShowTickets, "stats_days": s.StatsDays,
		"url": s.URL, "reload_minutes": s.ReloadMinutes, "plan_range": s.PlanRange, "plan_days": s.PlanDays,
		"department_ids": list(s.DepartmentIDs), "shift_plan_id": s.ShiftPlanID, "task_range": s.TaskRange, "task_until": s.TaskUntil,
		"year_mode": s.YearMode, "only_active": s.OnlyActive, "text_bg": s.TextBG, "text_fg": s.TextFG, "text_font": s.TextFont,
		"screensaver": s.SaverRelease}
}

func setupSlideApply(s *terminalSlide, changed map[string]any) {
	str := map[string]*string{"kind": &s.Kind, "title": &s.Title, "body": &s.Body, "url": &s.URL, "plan_range": &s.PlanRange,
		"shift_plan_id": &s.ShiftPlanID, "task_range": &s.TaskRange, "task_until": &s.TaskUntil, "year_mode": &s.YearMode,
		"text_bg": &s.TextBG, "text_fg": &s.TextFG, "text_font": &s.TextFont}
	flags := map[string]*bool{"active": &s.Active, "show_faults": &s.ShowFaults, "show_tickets": &s.ShowTickets, "only_active": &s.OnlyActive}
	nums := map[string]*int{"duration_seconds": &s.DurationSeconds, "stats_days": &s.StatsDays, "reload_minutes": &s.ReloadMinutes, "plan_days": &s.PlanDays}
	for k := range changed {
		if p := str[k]; p != nil {
			*p = setupStr(changed, k)
		}
		if p := flags[k]; p != nil {
			*p = setupBool(changed, k)
		}
		if p := nums[k]; p != nil {
			*p = setupInt(changed, k)
		}
	}
	if _, ok := changed["infra_ids"]; ok {
		s.InfraIDs = setupStrings(changed, "infra_ids")
	}
	if _, ok := changed["department_ids"]; ok {
		s.DepartmentIDs = setupStrings(changed, "department_ids")
	}
}

// setupInternetURL: eine Adresse mit Schema (http, https …) führt nach außen; Pfade auf dem PDH nicht.
// Browser lesen „\“ wie „/“ und übergehen Tabulator und Zeilenumbruch – „/\host“ führt also auch hinaus.
func setupInternetURL(u string) bool {
	u = strings.NewReplacer(`\`, "/", "\t", "", "\r", "", "\n", "").Replace(strings.TrimSpace(u))
	return strings.Contains(u, "://") || strings.HasPrefix(u, "//")
}

func (h *Handler) setupCanSlides(r *http.Request) bool {
	return h.hasPermEverywhere(r, permTerminalSlides)
}

func setupSlides() setupArea {
	text := func(key, label string, max int) setupField {
		return setupField{Key: key, Label: label, Type: "text", Max: max}
	}
	flag := func(key, label string) setupField { return setupField{Key: key, Label: label, Type: "bool"} }
	return setupArea{Key: "folien", Label: "Folie", Right: permTerminalSlides,
		Help: "Bild- und gestaltete Folien legt nur die Seite an. Folien mit Internetadresse nur als Vorschlag. Eine Änderung am Inhalt nimmt die Freigabe für den Bildschirmschoner zurück.",
		Fields: []setupField{
			{Key: "kind", Label: "Art", Type: "enum", Options: append(setupSlideKinds(), slideKindImage, slideKindDokument), CreateOnly: true},
			text("title", "Titel", slideMaxTitle), text("body", "Text", slideMaxBody),
			{Key: "duration_seconds", Label: "Dauer (Sekunden)", Type: "int", Min: slideMinSeconds, Max: slideMaxSeconds},
			flag("active", "Aktiv"),
			{Key: "infra_ids", Label: "Anlagen", Type: "strings"},
			flag("show_faults", "Störungen zeigen"), flag("show_tickets", "Tickets zeigen"),
			{Key: "stats_days", Label: "Zeitraum Statistik (Tage)", Type: "int", Min: 7, Max: 30},
			text("url", "Adresse", slideMaxWebsiteURL),
			{Key: "reload_minutes", Label: "Neu laden alle (Minuten)", Type: "int", Min: 0, Max: slideMaxReloadMinutes},
			text("plan_range", "Zeitraum Planung", 20),
			{Key: "plan_days", Label: "Tage Planung", Type: "int", Min: 0, Max: 31},
			{Key: "department_ids", Label: "Abteilungen", Type: "strings"},
			text("shift_plan_id", "Schichtplan", 36), text("task_range", "Zeitraum Aufgaben", 10), text("task_until", "Aufgaben bis", 10),
			text("year_mode", "Jahr Projekte", 10), flag("only_active", "Nur aktive Projekte"),
			text("text_bg", "Hintergrund", 20), text("text_fg", "Schriftfarbe", 20), text("text_font", "Schriftart", 40),
			{Key: "screensaver", Label: "Für Bildschirmschoner freigegeben", Type: "bool", ReadOnly: true},
		},
		Can: func(h *Handler, r *http.Request, _ string) bool { return h.setupCanSlides(r) },
		URL: func(id string) string { return "/terminal-slides/" + id },
		List: func(h *Handler, r *http.Request) ([]setupItem, error) {
			list, err := h.listTerminalSlides(r.Context(), false)
			out := []setupItem{}
			for _, s := range list {
				title := s.Title
				if title == "" {
					title = s.Kind
				}
				if !s.Active {
					title += " (ausgeschaltet)"
				}
				out = append(out, setupItem{ID: s.ID, Title: truncateRunes(title, 200)})
			}
			return out, err
		},
		Choices: func(h *Handler, r *http.Request) (map[string][]setupItem, error) {
			return h.setupChoiceLists(r.Context(), map[string]string{"departments": setupDepartmentsSQL})
		},
		Lock: setupLockRows(`SELECT 1 FROM terminal_slides WHERE id = $1::uuid FOR UPDATE`),
		NeedsProposal: func(cur, changed map[string]any) string {
			if setupInternetURL(setupStr(cur, "url")) || setupInternetURL(setupStr(changed, "url")) {
				return "Folien mit Internetadresse ändert nur ein Mensch."
			}
			return ""
		},
		Load: func(_ *Handler, ctx context.Context, q setupDB, id string) (map[string]any, error) {
			s, err := getTerminalSlideQ(ctx, q, id)
			if err != nil {
				return nil, setupQueryState(err)
			}
			return setupSlideState(s), nil
		},
		Save: setupSaveSlide,
		Off: func(h *Handler, r *http.Request, tx pgx.Tx, id string) error {
			ctx := r.Context()
			s, err := getTerminalSlideQ(ctx, tx, id)
			if err != nil {
				return err
			}
			s.Active, s.SaverKeep = false, true // nur ausschalten: die Freigabe bleibt, wie sie ist
			return h.saveTerminalSlideTx(ctx, tx, &s)
		},
		After: func(h *Handler, _ *http.Request, _ string, _ map[string]any) error {
			h.notifySlideTerminals()
			return nil
		},
	}
}

func setupSaveSlide(h *Handler, r *http.Request, tx pgx.Tx, id string, _, changed map[string]any) (string, error) {
	ctx := r.Context()
	s := terminalSlide{ShowFaults: true, ShowTickets: true, Active: true}
	if id != "" {
		var err error
		if s, err = getTerminalSlideQ(ctx, tx, id); err != nil {
			return id, setupQueryState(err)
		}
		if s.Kind == slideKindDokument {
			for k := range changed {
				if k != "title" && k != "duration_seconds" && k != "active" {
					return id, uiError("Eine gestaltete Folie ändert sich nur im Designer (hier: Titel, Dauer, Aktiv).")
				}
			}
		}
	} else if kind := setupStr(changed, "kind"); kind == slideKindImage || kind == slideKindDokument {
		return id, uiError("Bild- und gestaltete Folien legt ein Mensch auf der Seite an.")
	}
	oldInfra, oldDepts := s.InfraIDs, s.DepartmentIDs
	setupSlideApply(&s, changed)
	u := getUser(r)
	for _, a := range s.InfraIDs {
		if !slices.Contains(oldInfra, a) &&
			(!isUUIDString(a) || !h.infraExists(ctx, a) || h.recordLocked(ctx, u.ID, string(u.Role), "infrastructure", a)) {
			return id, uiError("Anlage nicht gefunden oder keine Berechtigung.")
		}
	}
	for _, d := range s.DepartmentIDs {
		if slices.Contains(oldDepts, d) {
			continue
		}
		var ok bool
		if isUUIDString(d) {
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM departments WHERE id = $1::uuid)`, d).Scan(&ok); err != nil {
				return id, err
			}
		}
		if !ok {
			return id, uiError("Abteilung nicht gefunden.")
		}
	}
	check := s
	if err := validateTerminalSlide(&check); err != nil {
		return id, uiError(err.Error())
	}
	if check.Kind == slideKindWebsite && websiteIsOwnHost(check.URL, r.Host) {
		return id, uiError("Die eigene PDH-Adresse lässt sich nicht als Website einbetten (für Grafana gibt es die Grafana-Folie)")
	}
	s.SaverKeep = false
	if err := h.saveTerminalSlideTx(ctx, tx, &s); err != nil {
		return id, err
	}
	return s.ID, nil
}

// ── Leitstände ──────────────────────────────────────────────

func setupBoardTypeKeys() []string {
	var out []string
	for _, t := range boardTypes {
		out = append(out, t.Key)
	}
	return out
}

func setupBoardState(b *leitstand) map[string]any {
	blocks := append([]BoardBlock{}, b.Blocks...)
	return map[string]any{"name": b.Name, "slug": b.Slug, "subtitle": b.Subtitle, "active": b.Active, "department_id": b.DepartmentID,
		"group_id": b.GroupID, "types": append([]string{}, b.Types...), "blocks": blocks, "rotate_seconds": b.RotateSeconds,
		"rotate_next": b.RotateNext, "is_default": b.IsDefault}
}

func setupBoardQuery(ctx context.Context, q setupDB, id string) (*leitstand, error) {
	b, err := scanLeitstand(q.QueryRow(ctx, leitstandSelect+` WHERE l.id = $1::uuid`, id))
	if err != nil {
		return nil, setupQueryState(err)
	}
	return b, nil
}

// setupBoardInternet: zeigt der Leitstand eine Webseite aus dem Internet?
func setupBoardInternet(state map[string]any) bool {
	list, _ := state["blocks"].([]any)
	for _, e := range list {
		m := setupMap(e)
		cfg := setupMap(m["config"])
		if setupStr(m, "type") == "webseite" && setupInternetURL(setupStr(cfg, "url")) {
			return true
		}
	}
	return false
}

func setupBoards() setupArea {
	return setupArea{Key: "leitstaende", Label: "Leitstand", Right: permLeitstand,
		Help: "blocks ist die ganze Liste; vorhandene Bausteine behalten ihre id. Dokumente, Grafana und Dashboard fügt nur die Seite hinzu. Mit Webseite aus dem Internet nur als Vorschlag.",
		Fields: []setupField{
			{Key: "name", Label: "Name", Type: "text", Max: 120},
			{Key: "slug", Label: "Adresse", Type: "text", Max: 59},
			{Key: "subtitle", Label: "Untertitel", Type: "text", Max: 200},
			{Key: "active", Label: "Aktiv", Type: "bool"},
			{Key: "department_id", Label: "Abteilung", Type: "text", Max: 36},
			{Key: "group_id", Label: "Gruppe", Type: "text", Max: 36},
			{Key: "types", Label: "Vorgangsarten", Type: "strings", Options: setupBoardTypeKeys()},
			{Key: "blocks", Label: "Bausteine", Type: "list", Max: maxBoardBlocks, Items: []setupField{
				{Key: "id", Label: "Kennung", Type: "text", Max: 40},
				{Key: "type", Label: "Baustein", Type: "text", Max: 30},
				{Key: "size", Label: "Breite", Type: "int", Min: 0, Max: 4},
				{Key: "config", Label: "Einstellung", Type: "map"},
				{Key: "col", Label: "Spalte", Type: "int", Min: 0, Max: 12},
				{Key: "row", Label: "Zeile", Type: "int", Min: 0, Max: 1000},
				{Key: "span", Label: "Spalten breit", Type: "int", Min: 0, Max: 12},
				{Key: "height", Label: "Zeilen hoch", Type: "int", Min: 0, Max: 100},
			}},
			{Key: "rotate_seconds", Label: "Weiterblättern (Sekunden)", Type: "int", Min: 0, Max: maxRotateSeconds},
			{Key: "rotate_next", Label: "Nächster Leitstand", Type: "text", Max: 36},
			{Key: "is_default", Label: "Standard", Type: "bool", ReadOnly: true},
		},
		Can: func(h *Handler, r *http.Request, id string) bool {
			if isBoardVisit(r) {
				return false
			}
			if id == "" {
				return h.hasPerm(r, permLeitstand)
			}
			return h.canEditLeitstandRaster(r, h.leitstandWhere(r.Context(), "l.id = $1::uuid", id))
		},
		URL: func(id string) string { return "/leitstaende/" + id },
		List: func(h *Handler, r *http.Request) ([]setupItem, error) {
			out := []setupItem{}
			for _, b := range h.listLeitstaende(r.Context()) {
				if h.canEditLeitstandRaster(r, b) {
					out = append(out, setupItem{ID: b.ID, Title: b.Name})
				}
			}
			return out, nil
		},
		Choices: func(h *Handler, r *http.Request) (map[string][]setupItem, error) {
			return h.setupChoiceLists(r.Context(), map[string]string{"departments": setupDepartmentsSQL, "groups": setupGroupsSQL})
		},
		Lock: setupLockRows(`SELECT 1 FROM leitstaende WHERE id = $1::uuid FOR UPDATE`),
		NeedsProposal: func(cur, changed map[string]any) string {
			if setupBoardInternet(cur) || setupBoardInternet(changed) {
				return "Leitstände mit einer Webseite aus dem Internet ändert nur ein Mensch."
			}
			return ""
		},
		Load: func(_ *Handler, ctx context.Context, q setupDB, id string) (map[string]any, error) {
			b, err := setupBoardQuery(ctx, q, id)
			if err != nil {
				return nil, err
			}
			return setupBoardState(b), nil
		},
		Save: setupSaveBoard,
		Off: func(_ *Handler, r *http.Request, tx pgx.Tx, id string) error {
			tag, err := tx.Exec(r.Context(), `UPDATE leitstaende SET active = false, updated_at = NOW() WHERE id = $1::uuid AND NOT is_default`, id)
			if err == nil && tag.RowsAffected() == 0 {
				return uiError("Der Standard-Leitstand lässt sich nicht ausschalten.")
			}
			return err
		},
	}
}

// setupBoardBlocks: Bausteine der KI prüfen. Unbekannte Bausteine werden genannt statt still
// verworfen; Dokumente, Grafana und Dashboard behalten ihre Einstellung und kommen nicht neu dazu.
func setupBoardBlocks(old, sent []BoardBlock) ([]BoardBlock, error) {
	byID := map[string]BoardBlock{}
	for _, b := range old {
		byID[b.ID] = b
	}
	for i, b := range sent {
		if _, ok := boardBlockDefFor(b.Type); !ok {
			return nil, uiError("Unbekannter Baustein: " + b.Type)
		}
		if b.Type != "dokumente" && b.Type != "grafana" && b.Type != "dashboard" {
			continue
		}
		o, ok := byID[b.ID]
		if !ok || o.Type != b.Type {
			return nil, uiError("Dokumente, Grafana und Dashboard fügt ein Mensch auf der Seite hinzu.")
		}
		cfg := map[string]string{}
		for k, v := range o.Config {
			cfg[k] = v
		}
		delete(cfg, "title")
		if t := b.Config["title"]; t != "" {
			cfg["title"] = t
		}
		sent[i].Config = cfg
	}
	return sent, nil
}

func setupSaveBoard(h *Handler, r *http.Request, tx pgx.Tx, id string, cur, changed map[string]any) (string, error) {
	ctx := r.Context()
	var old *leitstand
	if id != "" {
		var err error
		if old, err = setupBoardQuery(ctx, tx, id); err != nil {
			return id, err
		}
	}
	state := setupMerge(map[string]any{"active": true, "types": []any{"fault", "ticket"}}, setupMerge(cur, changed))
	dept, group, next := setupStr(state, "department_id"), setupStr(state, "group_id"), setupStr(state, "rotate_next")
	for _, v := range []string{dept, group, next} {
		if v != "" && !isUUIDString(v) {
			return id, uiError("Abteilung, Gruppe und nächster Leitstand als Kennung angeben oder leer lassen.")
		}
	}
	// Die neue Abteilung muss ebenso erlaubt sein wie die bisherige.
	if !h.canLeitstandDept(r, dept) {
		return id, uiError("Für diese Abteilung darfst du keinen Leitstand verwalten.")
	}
	var blocks []BoardBlock
	if err := setupDecode(state["blocks"], &blocks); err != nil {
		return id, err
	}
	var oldBlocks []BoardBlock
	if old != nil {
		oldBlocks = old.Blocks
	}
	if _, set := changed["blocks"]; set && setupByAI(r) {
		var err error
		if blocks, err = setupBoardBlocks(oldBlocks, blocks); err != nil {
			return id, err
		}
	}
	if id == "" && len(blocks) == 0 {
		blocks = defaultBoardBlocks()
	}
	in := leitstandInput{Name: setupStr(state, "name"), Slug: setupStr(state, "slug"), Subtitle: setupStr(state, "subtitle"),
		Active: setupBool(state, "active"), Department: dept, Group: group, Next: next, Types: setupStrings(state, "types"),
		Blocks: blocks, Rotate: setupInt(state, "rotate_seconds")}
	if old != nil {
		in.Grafana = old.RotateGrafana
	}
	target := id
	if target == "" {
		target = "new"
	}
	newID, err := h.storeLeitstand(r, tx, target, old, in)
	if err != nil {
		return id, err
	}
	return newID, nil
}

// ── Startseite, Schnellstart, Menü als Firmenvorgabe ────────

func setupNoList(*Handler, *http.Request) ([]setupItem, error) { return nil, nil }

func setupDefaultStartWidgets() []WidgetInstance {
	out, _ := sanitizeWidgets(layoutWidgets(defaultWidgets()))
	return out
}

func setupStartPage() setupArea {
	return setupArea{Key: "startseite", Label: "Startseite (Firmenvorgabe)", Right: permDefaults, Singleton: true,
		Help: "widgets ist die ganze Zusammenstellung; wer eine eigene hat, behält sie.",
		Fields: []setupField{{Key: "widgets", Label: "Bausteine", Type: "list", Max: 60, Items: []setupField{
			{Key: "id", Label: "Kennung", Type: "text", Max: 40},
			{Key: "type", Label: "Baustein", Type: "text", Max: 60},
			{Key: "size", Label: "Breite", Type: "int", Min: 0, Max: 4},
			{Key: "col", Label: "Spalte", Type: "int", Min: 0, Max: 12},
			{Key: "row", Label: "Zeile", Type: "int", Min: 0, Max: 1000},
			{Key: "span", Label: "Spalten breit", Type: "int", Min: 0, Max: 12},
			{Key: "height", Label: "Zeilen hoch", Type: "int", Min: 0, Max: 100},
			{Key: "config", Label: "Einstellung", Type: "map"},
		}}},
		Can:  func(h *Handler, r *http.Request, _ string) bool { return h.coreMay(r, permDefaults) },
		Lock: setupLockSettings,
		List: setupNoList,
		Load: func(_ *Handler, ctx context.Context, q setupDB, _ string) (map[string]any, error) {
			raw, err := setupSetting(ctx, q, keyDefaultWidgets, "")
			if err != nil {
				return nil, err
			}
			var list []WidgetInstance
			if raw == "" || json.Unmarshal([]byte(raw), &list) != nil {
				list = setupDefaultStartWidgets()
			}
			return map[string]any{"widgets": append([]WidgetInstance{}, layoutWidgets(list)...)}, nil
		},
		Save: func(h *Handler, r *http.Request, tx pgx.Tx, _ string, _, changed map[string]any) (string, error) {
			ctx := r.Context()
			var list []WidgetInstance
			if err := setupDecode(changed["widgets"], &list); err != nil {
				return "", err
			}
			for _, w := range list {
				if _, ok := widgetDef(w.Type); !ok {
					return "", uiError("Unbekannter Baustein: " + w.Type)
				}
			}
			clean, err := sanitizeWidgets(list)
			if err != nil {
				return "", uiError(err.Error())
			}
			value := ""
			if !reflect.DeepEqual(clean, setupDefaultStartWidgets()) {
				b, err := json.Marshal(append([]WidgetInstance{}, clean...))
				if err != nil {
					return "", err
				}
				value = string(b)
			}
			if err := putSetting(ctx, tx, keyDefaultWidgets, value); err != nil {
				return "", err
			}
			info := ""
			if value != "" {
				u := getUser(r)
				info = time.Now().Format("02.01.2006 15:04") + " von " + strings.TrimSpace(u.FirstName+" "+u.LastName)
			}
			return "", putSetting(ctx, tx, defaultsInfoKey("dashboard"), info)
		},
		After: func(*Handler, *http.Request, string, map[string]any) error {
			resetDefaultsCache()
			return nil
		},
	}
}

var setupQuickFields = []setupField{
	{Key: "area", Label: "Bereich", Type: "text", Max: 40},
	{Key: "items", Label: "Funktionen", Type: "strings", Max: maxQuickStored},
}

func setupQuickAreas(m map[string][]string) []map[string]any {
	out := []map[string]any{}
	for _, a := range navAreaDefs {
		if items, ok := m[a.Key]; ok {
			out = append(out, map[string]any{"area": a.Key, "items": append([]string{}, items...)})
		}
	}
	return out
}

func setupQuickstart() setupArea {
	return setupArea{Key: "schnellstart", Label: "Schnellstart (Firmenvorgabe)", Right: permUIDefaults, Singleton: true,
		Help:   "areas ist die ganze Vorgabe; je Bereich höchstens acht Funktionen wie „new:fault“ oder „page:inventory“. Fehlende Bereiche haben die Vorgabe des PDH.",
		Fields: []setupField{{Key: "areas", Label: "Bereiche", Type: "list", Max: maxNavAreas, Items: setupQuickFields}},
		Can:    func(h *Handler, r *http.Request, _ string) bool { return h.coreMay(r, permUIDefaults) },
		Lock:   setupLockSettings,
		List:   setupNoList,
		Load: func(_ *Handler, ctx context.Context, q setupDB, _ string) (map[string]any, error) {
			raw, err := setupSetting(ctx, q, keyDefaultQuickstart, "")
			if err != nil {
				return nil, err
			}
			var m map[string][]string
			_ = json.Unmarshal([]byte(raw), &m)
			return map[string]any{"areas": setupQuickAreas(sanitizeQuick(m))}, nil
		},
		Save: func(_ *Handler, r *http.Request, tx pgx.Tx, _ string, cur, changed map[string]any) (string, error) {
			before := map[string][]string{}
			curList, _ := cur["areas"].([]any)
			for _, e := range curList {
				before[setupStr(setupMap(e), "area")] = setupStrings(setupMap(e), "items")
			}
			m := map[string][]string{}
			list, _ := changed["areas"].([]any)
			for _, e := range list {
				area, items := setupStr(setupMap(e), "area"), setupStrings(setupMap(e), "items")
				if !quickAreaKnown(area) {
					return "", uiError("Unbekannter Bereich: " + area)
				}
				for _, k := range items {
					if !quickKnown(k) {
						return "", uiError("Unbekannte Funktion: " + k)
					}
				}
				if len(items) > maxQuickItems && !slices.Equal(items, before[area]) && !setupUndoing(r) {
					return "", uiError(fmt.Sprintf("Höchstens %d Funktionen je Bereich", maxQuickItems))
				}
				m[area] = items
			}
			value := ""
			if m = sanitizeQuick(m); len(m) > 0 {
				b, err := json.Marshal(m)
				if err != nil {
					return "", err
				}
				value = string(b)
			}
			return "", putSetting(r.Context(), tx, keyDefaultQuickstart, value)
		},
	}
}

func setupMenu() setupArea {
	return setupArea{Key: "menue", Label: "Menü (Firmenvorgabe)", Right: permUIDefaults, Singleton: true,
		Help: "Zuordnung der Menüeinträge zu den Bereichen (Gestaltung → Zuordnen). areas und outside sind jeweils die ganze Liste.",
		Fields: []setupField{
			{Key: "areas", Label: "Bereiche", Type: "list", Max: maxNavAreas, Items: []setupField{
				{Key: "key", Label: "Bereich", Type: "text", Max: 40},
				{Key: "label", Label: "Name", Type: "text", Max: maxNavAreaLabelLen},
				{Key: "items", Label: "Einträge", Type: "strings"},
			}},
			{Key: "outside", Label: "Ohne Bereich", Type: "strings"},
		},
		Can:  func(h *Handler, r *http.Request, _ string) bool { return h.coreMay(r, permUIDefaults) },
		Lock: setupLockSettings,
		List: setupNoList,
		Load: func(_ *Handler, ctx context.Context, q setupDB, _ string) (map[string]any, error) {
			raw, err := setupSetting(ctx, q, keyNavAssignment, "")
			if err != nil {
				return nil, err
			}
			a, ok := decodeNavAssignment(raw)
			if !ok {
				a = defaultNavAssignment()
			}
			a = sanitizeNavAssignment(a)
			return map[string]any{"areas": a.Areas, "outside": append([]string{}, a.Outside...)}, nil
		},
		Save: func(_ *Handler, r *http.Request, tx pgx.Tx, _ string, cur, changed map[string]any) (string, error) {
			var a navAssignment
			if err := setupDecode(setupMerge(cur, changed), &a); err != nil {
				return "", err
			}
			keys := append([]string{}, a.Outside...)
			for _, area := range a.Areas {
				if navAreaDefaultLabel(area.Key) == "" {
					return "", uiError("Unbekannter Bereich: " + area.Key)
				}
				keys = append(keys, area.Items...)
			}
			for _, k := range keys {
				if _, ok := navDefByKey(k); !ok {
					return "", uiError("Unbekannter Menüeintrag: " + k)
				}
			}
			a = sanitizeNavAssignment(a)
			value := ""
			if !reflect.DeepEqual(a, sanitizeNavAssignment(defaultNavAssignment())) {
				b, err := json.Marshal(a)
				if err != nil {
					return "", err
				}
				value = string(b)
			}
			return "", putSetting(r.Context(), tx, keyNavAssignment, value)
		},
		After: func(*Handler, *http.Request, string, map[string]any) error {
			resetDefaultsCache()
			return nil
		},
	}
}

// ── Export-Verbindung (nur Vorschlag) ───────────────────────

// setupExportSettingKeys: was ein Vorschlag an einer neuen Verbindung ausfüllen darf. Kennwörter,
// Benutzernamen, Schlüssel, Netzweg und Zertifikate trägt ein Mensch auf der Seite ein.
var setupExportSettingKeys = []string{"template_id", "destination_path", "delimiter", "file_path", "table_name",
	"host", "port", "database", "instance_name", "use_tls", "unit_id", "endpoint_url", "auth_mode"}

func setupExportKinds() []string {
	var out []string
	for k := range exportKindFields {
		if !fileExportKind(k) {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

// setupExportConfig: Einstellung einer neuen Verbindung wie beim Anlegen auf der Seite.
func setupExportConfig(kind string, settings map[string]any, cron string) (map[string]string, error) {
	fields, ok := connectionKindFields("export", kind)
	if !ok || fileExportKind(kind) {
		return nil, uiError("Unbekannter Verbindungstyp")
	}
	config := map[string]string{}
	for _, f := range fields {
		config[f] = ""
		if booleanConfigFields[f] {
			config[f] = "false"
		}
	}
	for k, v := range settings {
		if !slices.Contains(fields, k) || !slices.Contains(setupExportSettingKeys, k) {
			return nil, uiError("Die Einstellung „" + k + "“ gibt es hier nicht. Kennwort, Benutzername und Netzweg trägt ein Mensch auf der Seite ein.")
		}
		s, _ := v.(string)
		s = strings.TrimSpace(s)
		if booleanConfigFields[k] && s != "true" {
			s = "false"
		}
		config[k] = s
	}
	config["schedule_cron"] = strings.TrimSpace(cron)
	switch kind {
	case "mssql":
		normalizeMssqlRouteFields(config)
	case "mysql":
		normalizeRouteFields(config)
	}
	return config, nil
}

func setupExportConnections() setupArea {
	return setupArea{Key: "exportverbindungen", Label: "Export-Verbindung", Right: "export.write", ProposeOnly: true,
		Help: "Neue Verbindungen sind ausgeschaltet und ohne Kennwort; beides setzt ein Mensch auf der Seite. settings nur beim Anlegen (" +
			strings.Join(setupExportSettingKeys, ", ") + "). Bei vorhandenen nur der Zeitplan.",
		Fields: []setupField{
			{Key: "name", Label: "Name", Type: "text", Max: 150, CreateOnly: true},
			{Key: "kind", Label: "Art", Type: "enum", Options: setupExportKinds(), CreateOnly: true},
			{Key: "settings", Label: "Einstellungen", Type: "map", CreateOnly: true},
			{Key: "schedule_cron", Label: "Zeitplan (Cron)", Type: "text", Max: 100},
			{Key: "enabled", Label: "Eingeschaltet", Type: "bool", ReadOnly: true},
		},
		Can: setupExportCan,
		URL: func(id string) string { return "/export/connections/" + id + "/preview" },
		List: func(h *Handler, r *http.Request) ([]setupItem, error) {
			return h.setupListItems(r.Context(), `SELECT id::text, name || ' (' || kind || ')' FROM import_export_connections
				WHERE `+setupExportConnCond+` ORDER BY lower(name) LIMIT 500`)
		},
		Choices: func(h *Handler, r *http.Request) (map[string][]setupItem, error) {
			return h.setupChoiceLists(r.Context(), map[string]string{"templates": `SELECT id::text, name || ' (' || kind || ')' FROM export_templates ORDER BY lower(name) LIMIT 500`})
		},
		Lock: setupLockRows(`SELECT 1 FROM import_export_connections WHERE id = $1::uuid FOR UPDATE`),
		// Nur diese vier Angaben – die Konfiguration mit Zugangsdaten wird nie gelesen.
		Load: func(_ *Handler, ctx context.Context, q setupDB, id string) (map[string]any, error) {
			var name, kind, cron string
			var enabled bool
			if err := q.QueryRow(ctx, `SELECT name, kind, enabled, COALESCE(config->>'schedule_cron', '') FROM import_export_connections
				WHERE id = $1::uuid AND `+setupExportConnCond, id).Scan(&name, &kind, &enabled, &cron); err != nil {
				return nil, setupQueryState(err)
			}
			return map[string]any{"name": name, "kind": kind, "enabled": enabled, "schedule_cron": cron}, nil
		},
		Save: setupSaveExportConnection,
		After: func(h *Handler, r *http.Request, id string, _ map[string]any) error {
			var enabled bool
			var cron string
			if err := h.db.QueryRow(context.WithoutCancel(r.Context()), `SELECT enabled, COALESCE(config->>'schedule_cron', '')
				FROM import_export_connections WHERE id = $1::uuid`, id).Scan(&enabled, &cron); err != nil {
				return err
			}
			h.reconcileExportSchedule(id, "export", enabled, map[string]string{"schedule_cron": cron})
			return nil
		},
	}
}

func setupSaveExportConnection(h *Handler, r *http.Request, tx pgx.Tx, id string, cur, changed map[string]any) (string, error) {
	ctx := r.Context()
	state := setupMerge(cur, changed)
	cron := strings.TrimSpace(setupStr(state, "schedule_cron"))
	if err := scheduler.ValidateCronSpec(cron); err != nil {
		return id, uiError(err.Error())
	}
	if id != "" {
		_, err := tx.Exec(ctx, `UPDATE import_export_connections SET config = jsonb_set(config, '{schedule_cron}', to_jsonb($2::text)),
			updated_at = NOW() WHERE id = $1::uuid AND `+setupExportConnCond, id, cron)
		return id, err
	}
	name := strings.TrimSpace(setupStr(state, "name"))
	if l := len([]rune(name)); l < 2 || l > 150 {
		return id, uiError("Name muss 2 bis 150 Zeichen lang sein")
	}
	kind := setupStr(state, "kind")
	config, err := setupExportConfig(kind, setupMap(state["settings"]), cron)
	if err != nil {
		return id, err
	}
	if err := validateConnRoute(kind, config); err != nil {
		return id, uiError(err.Error())
	}
	sealed, err := sealConnConfig(h.connKey(), config)
	if err != nil {
		return id, uiError("Konfiguration ungültig")
	}
	raw, err := json.Marshal(sealed)
	if err != nil {
		return id, err
	}
	err = tx.QueryRow(ctx, `INSERT INTO import_export_connections (direction, kind, name, config, created_by, enabled)
		VALUES ('export', $1, $2, $3, $4, false) RETURNING id::text`, kind, name, raw, getUser(r).ID).Scan(&id)
	return id, err
}

// ── Einkaufsbericht (nur Vorschlag) ─────────────────────────

func setupPurchaseReport() setupArea {
	return setupArea{Key: "einkaufsbericht", Label: "Einkaufsbericht", Right: "directory.edit", Singleton: true, ProposeOnly: true,
		Help:   "Nur der Standard-Einkäufer (Empfänger für Teile ohne Einkäufer). Versendet wird dabei nichts.",
		Fields: []setupField{{Key: "default_buyer", Label: "Standard-Einkäufer", Type: "text", Max: 36}},
		Can:    setupPerm("directory.edit"),
		Lock:   setupLockSettings,
		List:   setupNoList,
		Choices: func(h *Handler, r *http.Request) (map[string][]setupItem, error) {
			return h.setupChoiceLists(r.Context(), map[string]string{"users": `SELECT id::text,
				COALESCE(NULLIF(TRIM(first_name || ' ' || last_name), ''), username) FROM users WHERE active ORDER BY 2 LIMIT 500`})
		},
		Load: func(_ *Handler, ctx context.Context, q setupDB, _ string) (map[string]any, error) {
			v, err := setupSetting(ctx, q, keyPurchaseDefaultBuyer, "")
			return map[string]any{"default_buyer": v}, err
		},
		Save: func(_ *Handler, r *http.Request, tx pgx.Tx, _ string, _, changed map[string]any) (string, error) {
			v := setupStr(changed, "default_buyer")
			if v != "" {
				var ok bool
				if isUUIDString(v) {
					if err := tx.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM users WHERE id = $1::uuid AND active)`, v).Scan(&ok); err != nil {
						return "", err
					}
				}
				if !ok {
					return "", uiError("Person nicht gefunden.")
				}
			}
			return "", putSetting(r.Context(), tx, keyPurchaseDefaultBuyer, v)
		},
	}
}
