package web

// Die feste Liste der Bereiche von „Einrichten“ (mcp_setup.go). Ein neuer Bereich kommt hier dazu,
// nicht als neues Werkzeug. Jeder liest nur seine eigenen Spalten – nie allgemeine Einstellungen,
// denn in derselben Tabelle liegen auch Schlüssel. Recht, Prüfung und Speichern sind die der
// jeweiligen Seite.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/duedate"
	"pdh/internal/modules/maintenance"
	"pdh/pkg/appsettings"
)

const setupListMax = 500

// setupLockRows sperrt die Zeilen der Abfragen (… FOR UPDATE) bis zum Ende der Transaktion.
func setupLockRows(queries ...string) func(*Handler, context.Context, pgx.Tx, string) error {
	return func(_ *Handler, ctx context.Context, tx pgx.Tx, id string) error {
		for _, q := range queries {
			if _, err := tx.Exec(ctx, q, id); err != nil {
				return err
			}
		}
		return nil
	}
}

// setupLockSettings: Einstellungen haben oft noch keine Zeile – darum die Tabelle gegen Schreiben
// sperren (Lesen geht weiter).
func setupLockSettings(_ *Handler, ctx context.Context, tx pgx.Tx, _ string) error {
	_, err := tx.Exec(ctx, `LOCK TABLE app_settings IN SHARE ROW EXCLUSIVE MODE`)
	return err
}

// setupRepo: Wartungsspeicher auf der Transaktion, sonst der übliche.
func (h *Handler) setupRepo(q setupDB) *maintenance.Repository {
	if tx, ok := q.(pgx.Tx); ok {
		return h.maint.Repo().InTx(tx)
	}
	return h.maint.Repo()
}

func setupPerm(perm string) func(*Handler, *http.Request, string) bool {
	return func(h *Handler, r *http.Request, _ string) bool { return h.hasPerm(r, perm) }
}

var setupUnits = []string{maintenance.UnitDay, maintenance.UnitWeek, maintenance.UnitMonth, maintenance.UnitYear}

// setupAreas: Reihenfolge = Anzeige.
func setupAreas() []setupArea {
	return []setupArea{
		setupChecklists(), setupPlans(), setupCategories(), setupSetupReasons(), setupDowntimeReasons(),
		setupButtonsArea(), setupEasyTexts(), setupDueDays(), setupArchiveDays(),
		// Teil b (mcp_setup_areas_b.go)
		setupLabelArea(), setupExportTemplates(), setupExportMappings(), setupSlides(), setupBoards(),
		setupStartPage(), setupQuickstart(), setupMenu(),
		setupExportConnections(), setupPurchaseReport(),
		// Teil c (mcp_setup_areas_c.go)
		setupSignatures(), setupCompany(), setupAppearance(), setupNotifications(),
	}
}

func setupQueryState(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return errKISetupNotFound
	}
	return err
}

func setupStr(m map[string]any, k string) string { s, _ := m[k].(string); return s }
func setupBool(m map[string]any, k string) bool  { b, _ := m[k].(bool); return b }
func setupInt(m map[string]any, k string) int    { f, _ := m[k].(float64); return int(f) }

func setupFloat(m map[string]any, k string) *float64 {
	if f, ok := m[k].(float64); ok {
		return &f
	}
	return nil
}

// setupMerge: bisheriger Stand, darüber die geänderten Felder.
func setupMerge(cur, changed map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range cur {
		out[k] = v
	}
	for k, v := range changed {
		out[k] = v
	}
	return out
}

func setupMap(e any) map[string]any { m, _ := e.(map[string]any); return m }

// ── Checklistenvorlagen der Wartung ─────────────────────────

func setupChecklists() setupArea {
	return setupArea{Key: "checklisten", Label: "Checklistenvorlage", Right: "maintenance.edit",
		Help: "items ist die ganze Liste in Reihenfolge; Punkte mit id bleiben, ohne id kommen dazu, fehlende werden entfernt.",
		Fields: []setupField{
			{Key: "name", Label: "Name", Type: "text", Max: 200},
			{Key: "description", Label: "Beschreibung", Type: "text", Max: 2000},
			{Key: "items", Label: "Punkte", Type: "list", Items: []setupField{
				{Key: "id", Label: "Kennung", Type: "text", Max: 36},
				{Key: "label", Label: "Punkt", Type: "text", Max: 500},
				{Key: "description", Label: "Hinweis", Type: "text", Max: 2000},
				{Key: "item_type", Label: "Art", Type: "enum", Options: []string{"checkbox", "number", "text"}},
				{Key: "required", Label: "Pflicht", Type: "bool"},
				{Key: "unit", Label: "Einheit", Type: "text", Max: 20},
				{Key: "target_value", Label: "Soll", Type: "number", Nullable: true},
				{Key: "min_value", Label: "Min", Type: "number", Nullable: true},
				{Key: "max_value", Label: "Max", Type: "number", Nullable: true},
				{Key: "group_path", Label: "Gruppe", Type: "text", Max: 300},
			}},
		},
		Can: setupPerm("maintenance.edit"),
		List: func(h *Handler, r *http.Request) ([]setupItem, error) {
			list, err := h.maint.Repo().ListTemplates(r.Context())
			var out []setupItem
			for _, t := range list {
				out = append(out, setupItem{ID: t.ID, Title: t.Name})
			}
			return out, err
		},
		Lock: setupLockRows(`SELECT 1 FROM maintenance_checklist_templates WHERE id = $1::uuid FOR UPDATE`,
			`SELECT 1 FROM maintenance_checklist_template_items WHERE template_id = $1::uuid FOR UPDATE`),
		Load: func(h *Handler, ctx context.Context, q setupDB, id string) (map[string]any, error) {
			t, err := h.setupRepo(q).GetTemplate(ctx, id)
			if err != nil {
				return nil, setupQueryState(err)
			}
			if !t.Active {
				return nil, errKISetupNotFound
			}
			items := []map[string]any{}
			for _, it := range t.Items {
				items = append(items, map[string]any{"id": it.ID, "label": it.Label, "description": it.Description, "item_type": it.ItemType,
					"required": it.Required, "unit": it.Unit, "target_value": it.TargetValue, "min_value": it.MinValue,
					"max_value": it.MaxValue, "group_path": it.GroupPath})
			}
			return map[string]any{"name": t.Name, "description": t.Description, "items": items}, nil
		},
		Save: setupSaveChecklist,
		Off: func(h *Handler, r *http.Request, tx pgx.Tx, id string) error {
			// Löschen wie auf der Seite nur mit dem Verwaltungsrecht der Wartung.
			if !h.hasPerm(r, "maintenance.admin") {
				return uiError("Zurücknehmen würde die Checkliste löschen – das darf nur, wer die Wartung verwaltet.")
			}
			var used bool
			if err := tx.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM maintenance_plan_checklists WHERE template_id = $1::uuid)`, id).Scan(&used); err != nil {
				return err
			}
			if used {
				return uiError("Die Checkliste steht inzwischen an einem Wartungsplan – bitte erst dort entfernen.")
			}
			return h.maint.Repo().InTx(tx).DeleteTemplate(r.Context(), id)
		},
	}
}

func setupItemInput(m map[string]any, sort int) maintenance.ChecklistItemInput {
	group := setupStr(m, "group_path")
	return maintenance.ChecklistItemInput{Label: setupStr(m, "label"), Description: setupStr(m, "description"),
		ItemType: setupStr(m, "item_type"), Required: setupBool(m, "required"), SortOrder: sort, Unit: setupStr(m, "unit"),
		TargetValue: setupFloat(m, "target_value"), MinValue: setupFloat(m, "min_value"), MaxValue: setupFloat(m, "max_value"),
		GroupPath: &group}
}

func setupSaveChecklist(h *Handler, r *http.Request, tx pgx.Tx, id string, cur, changed map[string]any) (string, error) {
	ctx, repo := r.Context(), h.maint.Repo().InTx(tx)
	state := setupMerge(cur, changed)
	name := strings.TrimSpace(setupStr(state, "name"))
	if name == "" {
		return "", uiError("Bitte einen Namen angeben")
	}
	// Alle Punkte prüfen, bevor etwas geschrieben wird.
	var items []map[string]any
	_, withItems := changed["items"]
	if withItems {
		list, _ := changed["items"].([]any)
		seen := map[string]bool{}
		for _, e := range list {
			m := setupMap(e)
			if itemID := setupStr(m, "id"); itemID != "" {
				if id == "" || !isUUIDString(itemID) || seen[itemID] {
					return "", uiError("Unbekannter oder doppelter Punkt – Punkte mit id aus setup_get angeben, neue ohne id.")
				}
				seen[itemID] = true
			}
			items = append(items, m)
		}
		// Punkte mit id: vorhandene und früher entfernte dieser Checkliste; fremde gibt es nicht.
		for itemID := range seen {
			var ok bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM maintenance_checklist_template_items WHERE id = $1::uuid AND template_id = $2::uuid)`,
				itemID, id).Scan(&ok); err != nil {
				return "", err
			}
			if !ok {
				return "", uiError("Unbekannter Punkt – er gehört nicht zu dieser Checkliste.")
			}
		}
		// Ein Punkt, dem Felder fehlen, behält sie vom bisherigen.
		old := map[string]map[string]any{}
		curItems, _ := cur["items"].([]any)
		for _, e := range curItems {
			m := setupMap(e)
			old[setupStr(m, "id")] = m
		}
		for i, m := range items {
			if o := old[setupStr(m, "id")]; o != nil {
				items[i] = setupMerge(o, m)
			}
			if err := maintenance.ValidateTemplateItem(setupItemInput(items[i], i+1)); err != nil {
				return "", err
			}
		}
	}
	if id == "" {
		t, err := repo.CreateTemplate(ctx, name, setupStr(state, "description"), getUser(r).ID)
		if err != nil {
			return "", err
		}
		id = t.ID
	} else if err := repo.RenameTemplate(ctx, id, name, setupStr(state, "description")); err != nil {
		return id, err
	}
	if !withItems {
		return id, nil
	}
	for _, m := range items {
		if itemID := setupStr(m, "id"); itemID != "" {
			if _, err := repo.RestoreTemplateItem(ctx, id, itemID); err != nil {
				return id, err
			}
		}
	}
	now, err := repo.TemplateItems(ctx, id)
	if err != nil {
		return id, err
	}
	have := map[string]*maintenance.ChecklistTemplateItem{}
	for _, it := range now {
		have[it.ID] = it
	}
	for i, m := range items {
		in := setupItemInput(m, (i+1)*10)
		itemID := setupStr(m, "id")
		if it := have[itemID]; it != nil {
			in.ServiceID = it.ServiceID // Dienst und Messgröße pflegt nur die Seite
			err = repo.UpdateTemplateItem(ctx, itemID, &in)
			delete(have, itemID)
		} else {
			_, err = repo.AddTemplateItem(ctx, id, &in)
		}
		if err != nil {
			return id, err
		}
	}
	for itemID := range have {
		if err := repo.DeleteTemplateItem(ctx, itemID); err != nil {
			return id, err
		}
	}
	return id, nil
}

// ── Wartungspläne ───────────────────────────────────────────

// setupPlanCan: wie der Plan-Editor – Recht in der Abteilung des Plans, innerhalb der Abteilung der Rolle, Anlagen im
// Bau gesperrt.
func setupPlanCan(h *Handler, r *http.Request, id string) bool {
	if id == "" {
		return h.hasPerm(r, "maintenance.edit")
	}
	u := getUser(r)
	return h.hasPermRec(r, "maintenance.edit", "maintenance_plan", id) && h.recordInScope(r.Context(), h.requestScope(r), "maintenance_plan", id) &&
		!h.recordLocked(r.Context(), u.ID, string(u.Role), "maintenance_plan", id)
}

// setupPlanInfra: Anlage, an der die Person Wartung planen darf.
func (h *Handler) setupPlanInfra(r *http.Request, id string) error {
	u := getUser(r)
	if !isUUIDString(id) || !h.infraExists(r.Context(), id) || h.recordLocked(r.Context(), u.ID, string(u.Role), "infrastructure", id) ||
		!h.hasPermRec(r, "maintenance.edit", "infrastructure", id) {
		return uiError("Anlage nicht gefunden oder keine Berechtigung.")
	}
	return nil
}

func setupPlans() setupArea {
	return setupArea{Key: "wartungsplaene", Label: "Wartungsplan", Right: "maintenance.edit",
		Help: "Neue Pläne sind ausgeschaltet; Ein- und Ausschalten nur als Vorschlag. checklists ist die ganze Liste (Vorlagen aus dem Bereich checklisten). Zuständige, Zähler und Rundgang-Stationen pflegt nur die Seite.",
		Fields: []setupField{
			{Key: "name", Label: "Name", Type: "text", Max: 255},
			{Key: "description", Label: "Beschreibung", Type: "text", Max: 4000},
			{Key: "type", Label: "Wartungsart", Type: "enum", Options: []string{"preventive", "inspection", "calibration", "cleaning"}},
			{Key: "infrastructure_id", Label: "Anlage", Type: "text", Max: 36},
			{Key: "interval_unit", Label: "Einheit", Type: "enum", Options: setupUnits},
			{Key: "interval_count", Label: "Alle", Type: "int", Min: 1, Max: 1000},
			{Key: "schedule_mode", Label: "Terminberechnung", Type: "enum", Options: []string{maintenance.ScheduleFromCompletion, maintenance.ScheduleFixed}},
			{Key: "lead_workdays", Label: "Vorlauf in Arbeitstagen", Type: "int", Min: 0, Max: 60, Nullable: true},
			{Key: "estimated_min", Label: "Geplante Dauer (Minuten)", Type: "int", Min: 0, Max: 24 * 60 * 7},
			{Key: "priority", Label: "Priorität", Type: "enum", Options: []string{"low", "medium", "high", "critical"}},
			{Key: "next_due_at", Label: "Nächster Termin", Type: "date"},
			{Key: "checklists", Label: "Checklisten", Type: "list", Items: []setupField{
				{Key: "template_id", Label: "Checkliste", Type: "text", Max: 36},
				{Key: "rhythm_unit", Label: "Takt", Type: "enum", Options: append([]string{maintenance.RhythmAlways}, setupUnits...)},
				{Key: "rhythm_count", Label: "Takt alle", Type: "int", Min: 1, Max: 1000},
				{Key: "infrastructure_id", Label: "Station", Type: "text", Max: 36},
			}},
			{Key: "active", Label: "Eingeschaltet", Type: "bool", Propose: true},
			{Key: "is_round", Label: "Rundgang", Type: "bool", ReadOnly: true},
			{Key: "counter", Label: "Zählerplan", Type: "bool", ReadOnly: true},
		},
		Can: setupPlanCan,
		URL: func(id string) string { return "/maintenance/plans/" + id },
		// Frühere und jetzige Anlage samt Stationen: wer eine davon nicht planen darf, sieht den
		// gemerkten Stand nicht und nimmt ihn nicht zurück.
		Visible: func(h *Handler, r *http.Request, states ...map[string]any) bool {
			for _, s := range states {
				ids := []string{setupStr(s, "infrastructure_id")}
				lists, _ := s["checklists"].([]any)
				for _, e := range lists {
					ids = append(ids, setupStr(setupMap(e), "infrastructure_id"))
				}
				for _, id := range ids {
					if id != "" && h.setupPlanInfra(r, id) != nil {
						return false
					}
				}
			}
			return true
		},
		Lock: func(_ *Handler, ctx context.Context, tx pgx.Tx, id string) error {
			return maintenance.LockPlan(ctx, tx, id)
		},
		List: func(h *Handler, r *http.Request) ([]setupItem, error) {
			list, err := h.maint.Repo().ListPlans(r.Context(), "", true)
			var out []setupItem
			for _, p := range list {
				if len(out) < setupListMax && setupPlanCan(h, r, p.ID) {
					title := p.Name + " – " + p.InfraName
					if !p.Active {
						title += " (ausgeschaltet)"
					}
					out = append(out, setupItem{ID: p.ID, Title: title})
				}
			}
			return out, err
		},
		Load: func(h *Handler, ctx context.Context, q setupDB, id string) (map[string]any, error) {
			p, err := h.setupRepo(q).GetPlan(ctx, id)
			if err != nil {
				return nil, setupQueryState(err)
			}
			lists := []map[string]any{}
			for _, c := range p.Checklists {
				lists = append(lists, map[string]any{"template_id": c.TemplateID, "rhythm_unit": c.RhythmUnit,
					"rhythm_count": c.RhythmCount, "infrastructure_id": c.InfrastructureID})
			}
			return map[string]any{"name": p.Name, "description": p.Description, "type": p.Type, "infrastructure_id": p.InfrastructureID,
				"interval_unit": p.IntervalUnit, "interval_count": p.IntervalCount, "schedule_mode": p.ScheduleMode,
				"lead_workdays": p.LeadWorkdays, "estimated_min": p.EstimatedMin, "priority": p.Priority,
				"next_due_at": p.NextDueAt.Local().Format("2006-01-02"), "checklists": lists,
				"active": p.Active, "is_round": p.IsRound, "counter": p.Counter()}, nil
		},
		Save: setupSavePlan,
		Off: func(h *Handler, r *http.Request, tx pgx.Tx, id string) error {
			return h.maint.Repo().InTx(tx).SetPlanActive(r.Context(), id, false)
		},
		Apply: func(h *Handler, r *http.Request, tx pgx.Tx, id, field string, v any) error {
			on, ok := v.(bool)
			if field != "active" || !ok {
				return errKISetupDenied
			}
			if on {
				return h.maint.Repo().InTx(tx).MarkPlanActive(r.Context(), id)
			}
			return h.maint.Repo().InTx(tx).SetPlanActive(r.Context(), id, false)
		},
		// Jahresplan und Auftrag (mit Nachricht) erst, wenn alles festgeschrieben ist.
		After: func(h *Handler, r *http.Request, id string, changed map[string]any) error {
			ctx := context.WithoutCancel(r.Context())
			if on, _ := changed["active"].(bool); on {
				return h.maint.PlanActivated(ctx, id)
			}
			if changed == nil {
				return nil
			}
			return h.maint.EnsurePlanTask(ctx, id, getUser(r).ID)
		},
	}
}

// setupPlanDue: ein gesetzter Termin auf einem freien Tag – die KI setzt keinen (nur ein Mensch
// nach Rückfrage auf der Seite); beim Zurücknehmen stellt der Mensch den früheren Tag wieder her.
func (h *Handler) setupPlanDue(r *http.Request, planID string, in *maintenance.PlanInput) error {
	_, ai := mcpTokenFrom(r)
	_, err := h.maint.CheckPlanDue(r.Context(), planID, in, duedate.Answer{Keep: !ai})
	var free *duedate.FreeDayError
	if errors.As(err, &free) {
		return uiError(free.Error() + " Einen freien Tag setzt nur ein Mensch auf der Seite des Plans.")
	}
	if err != nil {
		return err
	}
	in.SetDueBy(getUser(r).ID)
	return nil
}

// setupPlanLists: Checklisten des Plans; jede Vorlage muss es (aktiv) geben, neue Stationen nur an
// Anlagen, an denen die Person planen darf (have = Stationen, die der Plan schon hat).
func (h *Handler) setupPlanLists(r *http.Request, q setupDB, v any, have map[string]bool) ([]maintenance.PlanChecklistInput, error) {
	list, _ := v.([]any)
	out := []maintenance.PlanChecklistInput{}
	seen := map[string]bool{}
	for _, e := range list {
		m := setupMap(e)
		tid := setupStr(m, "template_id")
		var ok bool
		if isUUIDString(tid) {
			if err := q.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM maintenance_checklist_templates WHERE id = $1::uuid AND active)`, tid).Scan(&ok); err != nil {
				return nil, err
			}
		}
		if !ok {
			return nil, uiError("Checkliste nicht gefunden – Kennungen aus dem Bereich checklisten verwenden.")
		}
		station := strings.ToLower(setupStr(m, "infrastructure_id"))
		if station != "" && !have[station] {
			if err := h.setupPlanInfra(r, station); err != nil {
				return nil, err
			}
		}
		if seen[tid+"/"+station] {
			return nil, uiError("Dieselbe Checkliste steht zweimal in der Liste.")
		}
		seen[tid+"/"+station] = true
		out = append(out, maintenance.PlanChecklistInput{TemplateID: tid, RhythmUnit: setupStr(m, "rhythm_unit"),
			RhythmCount: setupInt(m, "rhythm_count"), InfrastructureID: station})
	}
	return out, nil
}

func setupSavePlan(h *Handler, r *http.Request, tx pgx.Tx, id string, cur, changed map[string]any) (string, error) {
	ctx, repo := r.Context(), h.maint.Repo().InTx(tx)
	has := func(k string) bool { _, ok := changed[k]; return ok }
	state := setupMerge(cur, changed)
	in := &maintenance.PlanInput{}
	var p *maintenance.MaintenancePlan
	if id != "" {
		var err error
		if p, err = repo.GetPlan(ctx, id); err != nil {
			return id, err
		}
		if p.IsRound && (has("checklists") || has("infrastructure_id")) {
			return id, uiError("Bei einem Rundgang lassen sich Anlage und Stationen nur auf der Seite ändern.")
		}
		if p.Counter() && has("next_due_at") {
			return id, uiError("Bei einem Zählerplan entsteht der Termin aus dem Zähler.")
		}
		// Alles, was „Einrichten“ nicht kennt, bleibt wie es ist.
		in.AssignedTo, in.ResponsibleTo, in.AssignedGroupID, in.CostCenterID = p.AssignedTo, p.ResponsibleTo, p.AssignedGroupID, p.CostCenterID
		in.IsRound, in.LeadWorkdays = p.IsRound, p.LeadWorkdays
		if p.Counter() {
			in.CounterFieldID, in.CounterMode, in.CounterEvery, in.CounterBase = p.CounterFieldID, p.CounterMode, p.CounterEvery, p.CounterBase
		}
	}
	in.Name, in.Description = setupStr(state, "name"), setupStr(state, "description")
	in.Type, in.Priority = maintenance.PlanType(setupStr(state, "type")), maintenance.Priority(setupStr(state, "priority"))
	in.InfrastructureID = setupStr(state, "infrastructure_id")
	in.IntervalUnit, in.IntervalCount = setupStr(state, "interval_unit"), setupInt(state, "interval_count")
	in.ScheduleMode, in.EstimatedMin = setupStr(state, "schedule_mode"), setupInt(state, "estimated_min")
	if has("lead_workdays") {
		in.LeadWorkdays = nil
		if f := setupFloat(changed, "lead_workdays"); f != nil {
			n := int(*f)
			in.LeadWorkdays = &n
		}
	}
	if has("next_due_at") {
		in.NextDueAt = setupStr(changed, "next_due_at")
		if err := h.setupPlanDue(r, id, in); err != nil {
			return id, err
		}
	}
	if p == nil || has("infrastructure_id") {
		if err := h.setupPlanInfra(r, in.InfrastructureID); err != nil {
			return id, err
		}
	}
	var lists any = state["checklists"]
	if p != nil && !has("checklists") { // unverändert übernehmen
		for _, c := range p.Checklists {
			in.Checklists = append(in.Checklists, maintenance.PlanChecklistInput{TemplateID: c.TemplateID, RhythmUnit: c.RhythmUnit,
				RhythmCount: c.RhythmCount, InfrastructureID: c.InfrastructureID})
		}
	} else {
		var err error
		have := map[string]bool{}
		if p != nil {
			for _, c := range p.Checklists {
				have[c.InfrastructureID] = true
			}
		}
		if in.Checklists, err = h.setupPlanLists(r, tx, lists, have); err != nil {
			return id, err
		}
	}
	if p == nil {
		in.Inactive = true
		return repo.CreatePlan(ctx, in, getUser(r).ID)
	}
	return id, repo.UpdatePlan(ctx, id, in)
}

// ── Kategorien ──────────────────────────────────────────────

func setupCategories() setupArea {
	return setupArea{Key: "kategorien", Label: "Kategorie", Right: "categories.manage",
		Help: "Zuständige Gruppe und Personen pflegt nur die Seite.",
		Fields: []setupField{
			{Key: "name", Label: "Name", Type: "text", Max: 60},
			{Key: "color", Label: "Farbe", Type: "text", Max: 7, Help: "#RRGGBB"},
			{Key: "icon", Label: "Symbol", Type: "text", Max: 60, Help: "Tabler-Symbol, z. B. ti-hash"},
			{Key: "sort_order", Label: "Reihenfolge", Type: "int", Min: 0, Max: 100000},
			{Key: "active", Label: "Aktiv", Type: "bool"},
		},
		Can: setupPerm("categories.manage"),
		List: func(h *Handler, r *http.Request) ([]setupItem, error) {
			return h.setupItems(r.Context(), `SELECT id::text, name || CASE WHEN active THEN '' ELSE ' (inaktiv)' END FROM categories ORDER BY sort_order, lower(name) LIMIT 500`)
		},
		Lock: setupLockRows(`SELECT 1 FROM categories WHERE id = $1::uuid FOR UPDATE`),
		After: func(h *Handler, _ *http.Request, _ string, _ map[string]any) error {
			h.iconChoicesChanged()
			return nil
		},
		Load: func(h *Handler, ctx context.Context, q setupDB, id string) (map[string]any, error) {
			var name, color, icon string
			var sort int
			var active bool
			err := q.QueryRow(ctx, `SELECT name, color, icon, sort_order, active FROM categories WHERE id = $1::uuid`, id).
				Scan(&name, &color, &icon, &sort, &active)
			if err != nil {
				return nil, setupQueryState(err)
			}
			return map[string]any{"name": name, "color": color, "icon": icon, "sort_order": sort, "active": active}, nil
		},
		Save: setupSaveCategory,
		Off: func(_ *Handler, r *http.Request, tx pgx.Tx, id string) error {
			_, err := tx.Exec(r.Context(), `UPDATE categories SET active = false WHERE id = $1::uuid`, id)
			return err
		},
	}
}

func setupSaveCategory(_ *Handler, r *http.Request, tx pgx.Tx, id string, cur, changed map[string]any) (string, error) {
	ctx := r.Context()
	state := setupMerge(map[string]any{"color": "#6366f1", "icon": "ti-hash", "sort_order": float64(100), "active": true}, setupMerge(cur, changed))
	name := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(setupStr(state, "name")), "#"))
	color, icon := setupStr(state, "color"), setupStr(state, "icon")
	if err := checkCategoryName(name); err != nil {
		return id, uiError(err.Error())
	}
	// Die Seite ersetzt Unpassendes still; hier wird es genannt. Unveränderte Altwerte bleiben.
	if _, set := changed["color"]; set && !colorRe.MatchString(color) {
		return id, uiError("Farbe als #RRGGBB angeben.")
	}
	if _, set := changed["icon"]; set && !categoryIconOK(icon) {
		return id, uiError("Symbol als Tabler-Name angeben, z. B. ti-hash.")
	}
	var assign assignValues
	if id != "" {
		if err := tx.QueryRow(ctx, `SELECT COALESCE(assign_group_id::text, ''), COALESCE(assign_user_id::text, ''),
			COALESCE(responsible_user_id::text, '') FROM categories WHERE id = $1::uuid FOR UPDATE`, id).
			Scan(&assign.Group, &assign.User, &assign.Responsible); err != nil {
			return id, setupQueryState(err)
		}
	}
	newID, err := storeCategory(ctx, tx, id, name, color, icon, setupInt(state, "sort_order"), assign)
	if err == nil {
		_, err = tx.Exec(ctx, `UPDATE categories SET active = $2 WHERE id = $1::uuid`, newID, setupBool(state, "active"))
	}
	if err != nil {
		if strings.Contains(err.Error(), "idx_categories_name") {
			return id, uiError("Eine Kategorie mit diesem Namen gibt es bereits.")
		}
		return id, err
	}
	return newID, nil
}

// setupItems: Auswahlliste aus einer festen Abfrage (Kennung, Titel).
func (h *Handler) setupItems(ctx context.Context, query string) ([]setupItem, error) {
	rows, err := h.db.Query(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []setupItem
	for rows.Next() {
		var it setupItem
		if err := rows.Scan(&it.ID, &it.Title); err != nil {
			return nil, err
		}
		it.Title = truncateRunes(it.Title, 200)
		out = append(out, it)
	}
	return out, rows.Err()
}

// ── Rüst- und Stillstandsgründe ─────────────────────────────

func setupReasonArea(key, label, perm, list, load, off, lock string, save func(*Handler, context.Context, setupDB, string, string, bool) (string, error)) setupArea {
	return setupArea{Key: key, Label: label, Right: perm,
		Fields: []setupField{{Key: "name", Label: "Name", Type: "text", Max: 80}, {Key: "active", Label: "Aktiv", Type: "bool"}},
		Can:    setupPerm(perm),
		List: func(h *Handler, r *http.Request) ([]setupItem, error) {
			return h.setupItems(r.Context(), list)
		},
		Lock: setupLockRows(lock),
		Load: func(h *Handler, ctx context.Context, q setupDB, id string) (map[string]any, error) {
			var name string
			var active bool
			if err := q.QueryRow(ctx, load, id).Scan(&name, &active); err != nil {
				return nil, setupQueryState(err)
			}
			return map[string]any{"name": name, "active": active}, nil
		},
		Save: func(h *Handler, r *http.Request, tx pgx.Tx, id string, cur, changed map[string]any) (string, error) {
			state := setupMerge(map[string]any{"active": true}, setupMerge(cur, changed))
			newID, err := save(h, r.Context(), tx, id, setupStr(state, "name"), setupBool(state, "active"))
			if err != nil {
				return id, uiError(err.Error())
			}
			return newID, nil
		},
		Off: func(_ *Handler, r *http.Request, tx pgx.Tx, id string) error {
			_, err := tx.Exec(r.Context(), off, id)
			return err
		},
	}
}

func setupSetupReasons() setupArea {
	return setupReasonArea("ruestgruende", "Rüstgrund", permSetupEdit,
		`SELECT id::text, name || CASE WHEN active THEN '' ELSE ' (inaktiv)' END FROM setup_reasons WHERE grp = 'setup' ORDER BY sort, lower(name) LIMIT 500`,
		`SELECT name, active FROM setup_reasons WHERE id = $1::uuid AND grp = 'setup'`,
		`UPDATE setup_reasons SET active = false WHERE id = $1::uuid`,
		`SELECT 1 FROM setup_reasons WHERE id = $1::uuid FOR UPDATE`,
		(*Handler).saveSetupReason)
}

func setupDowntimeReasons() setupArea {
	return setupReasonArea("stillstandsgruende", "Stillstandsgrund", permDowntimeEdit,
		`SELECT id::text, name || CASE WHEN active THEN '' ELSE ' (inaktiv)' END FROM downtime_reasons ORDER BY sort, lower(name) LIMIT 500`,
		`SELECT name, active FROM downtime_reasons WHERE id = $1::uuid`,
		`UPDATE downtime_reasons SET active = false, updated_at = now() WHERE id = $1::uuid`,
		`SELECT 1 FROM downtime_reasons WHERE id = $1::uuid FOR UPDATE`,
		(*Handler).saveDowntimeReason)
}

// ── Rüsttasten ──────────────────────────────────────────────

func setupButtonsArea() setupArea {
	return setupArea{Key: "ruesttasten", Label: "Rüsttaste", Right: permSetupEdit,
		Help: "Welche Anlage welche Taste zeigt, pflegt nur die Seite.",
		Fields: []setupField{
			{Key: "name", Label: "Name", Type: "text", Max: 60},
			{Key: "reason_id", Label: "Grund", Type: "text", Max: 36, Help: "Kennung aus ruestgruende"},
			{Key: "active", Label: "Aktiv", Type: "bool"},
		},
		Can: setupPerm(permSetupEdit),
		List: func(h *Handler, r *http.Request) ([]setupItem, error) {
			return h.setupItems(r.Context(), `SELECT id::text, name || CASE WHEN active THEN '' ELSE ' (inaktiv)' END FROM setup_buttons ORDER BY sort, lower(name) LIMIT 500`)
		},
		Lock: setupLockRows(`SELECT 1 FROM setup_buttons WHERE id = $1::uuid FOR UPDATE`),
		Load: func(h *Handler, ctx context.Context, q setupDB, id string) (map[string]any, error) {
			var name, reason string
			var active bool
			if err := q.QueryRow(ctx, `SELECT name, reason_id::text, active FROM setup_buttons WHERE id = $1::uuid`, id).
				Scan(&name, &reason, &active); err != nil {
				return nil, setupQueryState(err)
			}
			return map[string]any{"name": name, "reason_id": reason, "active": active}, nil
		},
		Save: func(h *Handler, r *http.Request, tx pgx.Tx, id string, cur, changed map[string]any) (string, error) {
			state := setupMerge(map[string]any{"active": true}, setupMerge(cur, changed))
			reason := setupStr(state, "reason_id")
			if isUUIDString(reason) {
				var ok bool
				if err := tx.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM setup_reasons WHERE id = $1::uuid AND grp = 'setup')`, reason).Scan(&ok); err != nil {
					return id, err
				}
				if !ok {
					return id, uiError("Grund nicht gefunden.")
				}
			}
			newID, err := h.saveSetupButton(r.Context(), tx, id, setupStr(state, "name"), reason, setupBool(state, "active"))
			if err != nil {
				return id, uiError(err.Error())
			}
			return newID, nil
		},
		Off: func(_ *Handler, r *http.Request, tx pgx.Tx, id string) error {
			_, err := tx.Exec(r.Context(), `UPDATE setup_buttons SET active = false, updated_at = now() WHERE id = $1::uuid`, id)
			return err
		},
	}
}

// ── Meldetexte ──────────────────────────────────────────────

func setupEasyTexts() setupArea {
	return setupArea{Key: "meldetexte", Label: "Meldetext", Right: "infrastructure.edit",
		Help: "Welche Anlage welchen Text anbietet, pflegt nur die Seite.",
		Fields: []setupField{
			{Key: "text", Label: "Text", Type: "text", Max: 200},
			{Key: "report_type", Label: "Gilt für", Type: "enum", Options: []string{"both", "fault", "ticket"}},
			{Key: "kind", Label: "Art der Meldung", Type: "enum", Options: []string{"", "electrical", "mechanical"}, Help: "leer = beim Melden fragen"},
		},
		Can: setupPerm("infrastructure.edit"),
		List: func(h *Handler, r *http.Request) ([]setupItem, error) {
			return h.setupItems(r.Context(), `SELECT id::text, text FROM easy_report_texts ORDER BY sort, lower(text) LIMIT 500`)
		},
		Lock: setupLockRows(`SELECT 1 FROM easy_report_texts WHERE id = $1::uuid FOR UPDATE`),
		Load: func(h *Handler, ctx context.Context, q setupDB, id string) (map[string]any, error) {
			var text, typ, kind string
			if err := q.QueryRow(ctx, `SELECT text, report_type, kind FROM easy_report_texts WHERE id = $1::uuid`, id).
				Scan(&text, &typ, &kind); err != nil {
				return nil, setupQueryState(err)
			}
			return map[string]any{"text": text, "report_type": typ, "kind": kind}, nil
		},
		Save: func(h *Handler, r *http.Request, tx pgx.Tx, id string, cur, changed map[string]any) (string, error) {
			state := setupMerge(map[string]any{"report_type": "both", "kind": ""}, setupMerge(cur, changed))
			text, typ, kind, err := checkEasyText(setupStr(state, "text"), setupStr(state, "report_type"), setupStr(state, "kind"))
			if err != nil {
				return id, uiError(err.Error())
			}
			if id == "" {
				return h.insertEasyText(r.Context(), tx, text, typ, kind, getUser(r).ID)
			}
			return id, h.updateEasyText(r.Context(), tx, id, text, typ, kind)
		},
		// Ohne Schalter: löschen, aber nur unbenutzt.
		Off: func(h *Handler, r *http.Request, tx pgx.Tx, id string) error {
			// Endgültig löschen darf nur der Bereichsadministrator.
			if !h.hasPerm(r, "infrastructure.admin") {
				return uiError("Zurücknehmen würde den Meldetext löschen – das darf nur, wer die Anlagen verwaltet.")
			}
			tag, err := tx.Exec(r.Context(), `DELETE FROM easy_report_texts t WHERE t.id = $1::uuid
				AND NOT EXISTS (SELECT 1 FROM infra_easy_texts x WHERE x.text_id = t.id)`, id)
			if err == nil && tag.RowsAffected() == 0 {
				return uiError("Der Meldetext ist inzwischen an einer Anlage zugeordnet – bitte erst dort entfernen.")
			}
			return err
		},
	}
}

// ── Standard-Fristen und Tage bis zum Archivieren ───────────

var setupDueKeys = []struct{ field, label, key string }{
	{"fault", "Störungen", appsettings.KeyDefaultDueDaysFault},
	{"ticket", "Tickets", appsettings.KeyDefaultDueDaysTicket},
	{"task", "Aufgaben", appsettings.KeyDefaultDueDaysTask},
	{"maintenance", "Wartungen", appsettings.KeyDefaultDueDaysMaintenance},
}

func setupDueDays() setupArea {
	a := setupArea{Key: "fristen", Label: "Standard-Fristen", Right: permManageRoles, Singleton: true,
		Help: "Tage nach dem Anlegen, wenn kein eigener Termin angegeben wird.",
		Can:  func(h *Handler, r *http.Request, _ string) bool { return h.coreMay(r, permManageRoles) },
		Lock: setupLockSettings,
		List: func(*Handler, *http.Request) ([]setupItem, error) { return nil, nil },
	}
	for _, k := range setupDueKeys {
		a.Fields = append(a.Fields, setupField{Key: k.field, Label: k.label, Type: "int", Min: 1, Max: 365})
	}
	a.Load = func(_ *Handler, ctx context.Context, q setupDB, _ string) (map[string]any, error) {
		out := map[string]any{}
		for _, k := range setupDueKeys {
			out[k.field] = appsettings.GetInt(ctx, q, k.key, appsettings.DefaultDueDaysFallback)
		}
		return out, nil
	}
	a.Save = func(_ *Handler, r *http.Request, tx pgx.Tx, _ string, _, changed map[string]any) (string, error) {
		for _, k := range setupDueKeys {
			if _, ok := changed[k.field]; !ok {
				continue
			}
			days := setupInt(changed, k.field)
			if !validDueDays(days) {
				return "", uiError("Standard-Fristen müssen zwischen 1 und 365 Tagen liegen")
			}
			if err := putSetting(r.Context(), tx, k.key, fmt.Sprint(days)); err != nil {
				return "", err
			}
		}
		return "", nil
	}
	return a
}

// Rechte je Art wie auf der jeweiligen Seite.
var setupArchiveKinds = []struct {
	field, label, kind string
	can                func(*Handler, *http.Request) bool
}{
	{"fault", "Störungen", "fault", func(h *Handler, r *http.Request) bool { return h.coreMay(r, permManageRoles) }},
	{"ticket", "Tickets", "ticket", func(h *Handler, r *http.Request) bool { return h.coreMay(r, permManageRoles) }},
	{"task", "Aufgaben", "task", func(h *Handler, r *http.Request) bool { return h.coreMay(r, permManageRoles) }},
	{"maintenance", "Wartungen", "maintenance_task", func(h *Handler, r *http.Request) bool { return h.coreMay(r, "maintenance.admin") }},
	{"setup", "Rüstzeiten", "setup", func(h *Handler, r *http.Request) bool { return h.coreMay(r, permSetupEdit) }},
	{"downtime", "Stillstände", "downtime", func(h *Handler, r *http.Request) bool { return h.coreMay(r, permDowntimeEdit) }},
}

func setupArchiveDays() setupArea {
	a := setupArea{Key: "archivtage", Label: "Tage bis zum Archivieren", Right: permManageRoles + " / Recht des Bereichs", Singleton: true,
		Help: "Erledigte nach so vielen Tagen archivieren (0 = nie). Nur als Vorschlag.",
		Lock: setupLockSettings,
		List: func(*Handler, *http.Request) ([]setupItem, error) { return nil, nil },
	}
	for _, k := range setupArchiveKinds {
		a.Fields = append(a.Fields, setupField{Key: k.field, Label: k.label, Type: "int", Min: 0, Max: appsettings.MaxArchiveDays, Propose: true})
	}
	a.FieldCan = func(h *Handler, r *http.Request, field string) bool {
		for _, k := range setupArchiveKinds {
			if k.field == field {
				return k.can(h, r)
			}
		}
		return false
	}
	a.Can = func(h *Handler, r *http.Request, _ string) bool {
		for _, k := range setupArchiveKinds {
			if k.can(h, r) {
				return true
			}
		}
		return false
	}
	a.Load = func(_ *Handler, ctx context.Context, q setupDB, _ string) (map[string]any, error) {
		out := map[string]any{}
		for _, k := range setupArchiveKinds {
			n, err := archiveDaysFrom(ctx, q, k.kind)
			if err != nil {
				return nil, err
			}
			out[k.field] = n
		}
		return out, nil
	}
	a.Apply = func(_ *Handler, r *http.Request, tx pgx.Tx, _, field string, v any) error {
		n, ok := v.(float64)
		for _, k := range setupArchiveKinds {
			if k.field == field && ok {
				key, value, err := archiveDaysEntry(k.kind, fmt.Sprint(int(n)))
				if err != nil {
					return err
				}
				return putSetting(r.Context(), tx, key, value)
			}
		}
		return errKISetupDenied
	}
	return a
}
