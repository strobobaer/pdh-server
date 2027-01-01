package maintenance

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/readings"
)

// ── Checklisten (Vorlagen) ───────────────────────────────────

var checklistItemTypes = map[string]bool{"checkbox": true, "number": true, "text": true}

// ListTemplates: aktive Checklisten mit Anzahl Punkte und Plaene.
func (r *Repository) ListTemplates(ctx context.Context) ([]*ChecklistTemplate, error) {
	rows, err := r.db.Query(ctx, `SELECT t.id::text, t.name, t.description, t.active, t.created_at,
			(SELECT COUNT(*) FROM maintenance_checklist_template_items i WHERE i.template_id = t.id AND i.active),
			(SELECT COUNT(*) FROM maintenance_plan_checklists pc JOIN maintenance_plans p ON p.id = pc.plan_id
			  WHERE pc.template_id = t.id AND p.active)
		FROM maintenance_checklist_templates t WHERE t.active ORDER BY lower(t.name)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*ChecklistTemplate{}
	for rows.Next() {
		t := &ChecklistTemplate{}
		if err := rows.Scan(&t.ID, &t.Name, &t.Description, &t.Active, &t.CreatedAt, &t.ItemCount, &t.PlanCount); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// GetTemplate: Checkliste mit ihren Punkten (inkl. Bilder).
func (r *Repository) GetTemplate(ctx context.Context, id string) (*ChecklistTemplate, error) {
	t := &ChecklistTemplate{}
	if err := r.db.QueryRow(ctx, `SELECT id::text, name, description, active, created_at FROM maintenance_checklist_templates WHERE id=$1::uuid`, id).
		Scan(&t.ID, &t.Name, &t.Description, &t.Active, &t.CreatedAt); err != nil {
		return nil, err
	}
	items, err := r.TemplateItems(ctx, id)
	t.Items, t.ItemCount = items, len(items)
	return t, err
}

func (r *Repository) CreateTemplate(ctx context.Context, name, description, userID string) (*ChecklistTemplate, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, inputErr("Bitte einen Namen angeben")
	}
	t := &ChecklistTemplate{Name: name, Description: strings.TrimSpace(description), Active: true}
	err := r.db.QueryRow(ctx, `INSERT INTO maintenance_checklist_templates (name, description, created_by)
		VALUES ($1, $2, NULLIF($3,'')::uuid) RETURNING id::text, created_at`, t.Name, t.Description, userID).Scan(&t.ID, &t.CreatedAt)
	if err != nil && strings.Contains(err.Error(), "idx_maintenance_checklist_templates_name_active") {
		return nil, inputErr("Eine Checkliste mit diesem Namen gibt es schon")
	}
	return t, err
}

func (r *Repository) RenameTemplate(ctx context.Context, id, name, description string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return inputErr("Bitte einen Namen angeben")
	}
	_, err := r.db.Exec(ctx, `UPDATE maintenance_checklist_templates SET name=$2, description=$3 WHERE id=$1::uuid`, id, name, strings.TrimSpace(description))
	if err != nil && strings.Contains(err.Error(), "idx_maintenance_checklist_templates_name_active") {
		return inputErr("Eine Checkliste mit diesem Namen gibt es schon")
	}
	return err
}

// DeleteTemplate: Checkliste ausblenden und von allen Plaenen loesen (Ergebnisse bleiben).
// Offene, noch unberührte Aufträge dieser Pläne verlieren ihre Punkte dazu – wie beim Entfernen
// aus dem Plan (gleiche Sperren, gleiche Reihenfolge). Alles in einer Transaktion.
func (r *Repository) DeleteTemplate(ctx context.Context, id string) error {
	return doubleChecklistErr(r.deleteTemplate(ctx, id), "Checkliste nicht gelöscht")
}

func (r *Repository) deleteTemplate(ctx context.Context, id string) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	ids, err := queryIDs(ctx, tx, `SELECT DISTINCT mt.id::text FROM maintenance_tasks mt
		JOIN maintenance_plan_checklists pc ON pc.plan_id = mt.plan_id
		WHERE pc.template_id = $1::uuid AND mt.status IN `+openStatuses+` ORDER BY 1`, id)
	if err != nil {
		return err
	}
	live, untouched, err := lockTasksTx(ctx, tx, ids)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE maintenance_checklist_templates SET active=false WHERE id=$1::uuid`, id); err != nil {
		return err
	}
	if len(untouched) > 0 {
		if _, err := tx.Exec(ctx, `DELETE FROM maintenance_task_steps s WHERE s.task_id = ANY($2::uuid[]) `+untouchedStep+`
			AND s.plan_checklist_id IN (SELECT id FROM maintenance_plan_checklists WHERE template_id = $1::uuid)`, id, untouched); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `DELETE FROM maintenance_plan_checklists WHERE template_id=$1::uuid`, id); err != nil {
		return err
	}
	for _, taskID := range live {
		if err := r.EnsureStepsTx(ctx, tx, taskID); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// TemplateItems: Punkte einer Checkliste samt Bildern zur Darstellung.
func (r *Repository) TemplateItems(ctx context.Context, templateID string) ([]*ChecklistTemplateItem, error) {
	rows, err := r.db.Query(ctx, `SELECT id::text, template_id::text, label, description, item_type, required, sort_order,
			unit, target_value::float8, min_value::float8, max_value::float8, COALESCE(service_id::text,''), group_path,
			COALESCE(measure_field_id::text,'')
		FROM maintenance_checklist_template_items WHERE template_id=$1::uuid AND active ORDER BY sort_order, label`, templateID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*ChecklistTemplateItem{}
	ids := []string{}
	for rows.Next() {
		it := &ChecklistTemplateItem{}
		if err := rows.Scan(&it.ID, &it.TemplateID, &it.Label, &it.Description, &it.ItemType, &it.Required, &it.SortOrder,
			&it.Unit, &it.TargetValue, &it.MinValue, &it.MaxValue, &it.ServiceID, &it.GroupPath, &it.MeasureFieldID); err != nil {
			return nil, err
		}
		out = append(out, it)
		ids = append(ids, it.ID)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	imgs, err := r.images(ctx, RefChecklistItemImage, ids)
	for _, it := range out {
		it.Images = nonNil(imgs[it.ID])
	}
	return out, err
}

const (
	maxGroupDepth = 5
	maxGroupName  = 60
)

// cleanGroupPath: "Antrieb/ Motor" → "Antrieb / Motor"; leere Ebenen fallen weg.
func cleanGroupPath(s string) (string, error) {
	var parts []string
	for _, p := range strings.Split(s, "/") {
		if p = strings.TrimSpace(p); p == "" {
			continue
		}
		if len([]rune(p)) > maxGroupName {
			return "", inputErr("Gruppenname höchstens 60 Zeichen")
		}
		parts = append(parts, p)
	}
	if len(parts) > maxGroupDepth {
		return "", inputErr("Höchstens 5 Ebenen in einer Gruppe")
	}
	return strings.Join(parts, " / "), nil
}

func normalizeItem(in *ChecklistItemInput) error {
	if in.GroupPath != nil {
		p, err := cleanGroupPath(*in.GroupPath)
		if err != nil {
			return err
		}
		in.GroupPath = &p
	}
	in.Label = strings.TrimSpace(in.Label)
	in.Description = strings.TrimSpace(in.Description)
	if in.Label == "" {
		return inputErr("Bitte den Punkt benennen")
	}
	if in.ItemType == "" {
		in.ItemType = "checkbox"
	}
	if !checklistItemTypes[in.ItemType] {
		return inputErr("Art muss Abhaken, Messwert oder Freitext sein")
	}
	if in.MeasureFieldID != nil {
		v := strings.TrimSpace(*in.MeasureFieldID)
		if v != "" && !uuidRe.MatchString(v) {
			return inputErr("Unbekanntes Feld")
		}
		in.MeasureFieldID = &v
	}
	if in.ItemType != "number" {
		in.Unit, in.TargetValue, in.MinValue, in.MaxValue = "", nil, nil, nil
	}
	if in.ServiceID = strings.TrimSpace(in.ServiceID); in.ServiceID != "" && !uuidRe.MatchString(in.ServiceID) {
		return inputErr("Unbekannter Dienst")
	}
	in.Unit = strings.TrimSpace(in.Unit)
	if len([]rune(in.Unit)) > 20 {
		return inputErr("Einheit höchstens 20 Zeichen")
	}
	if in.MinValue != nil && in.MaxValue != nil && *in.MinValue > *in.MaxValue {
		return inputErr("Min darf nicht größer als Max sein")
	}
	return nil
}

func (r *Repository) AddTemplateItem(ctx context.Context, templateID string, in *ChecklistItemInput) (string, error) {
	if err := normalizeItem(in); err != nil {
		return "", err
	}
	if in.SortOrder == 0 {
		_ = r.db.QueryRow(ctx, `SELECT COALESCE(MAX(sort_order),0)+10 FROM maintenance_checklist_template_items WHERE template_id=$1::uuid AND active`, templateID).Scan(&in.SortOrder)
	}
	var id string
	err := r.db.QueryRow(ctx, `INSERT INTO maintenance_checklist_template_items
			(template_id, label, description, item_type, required, sort_order, unit, target_value, min_value, max_value, service_id, group_path, measure_field_id)
		VALUES ($1::uuid, $2, $3, $4, $5, $6, $7, $8, $9, $10, (SELECT id FROM ui_services WHERE id = NULLIF($11,'')::uuid), COALESCE($12,''),
			(SELECT id FROM field_defs WHERE id = NULLIF($13,'')::uuid)) RETURNING id::text`,
		templateID, in.Label, in.Description, in.ItemType, in.Required, in.SortOrder, in.Unit, in.TargetValue, in.MinValue, in.MaxValue, in.ServiceID, in.GroupPath, in.MeasureFieldID).Scan(&id)
	return id, err
}

func (r *Repository) UpdateTemplateItem(ctx context.Context, itemID string, in *ChecklistItemInput) error {
	if err := normalizeItem(in); err != nil {
		return err
	}
	_, err := r.db.Exec(ctx, `UPDATE maintenance_checklist_template_items SET label=$2, description=$3, item_type=$4, required=$5,
			sort_order=CASE WHEN $6 > 0 THEN $6 ELSE sort_order END, unit=$7, target_value=$8, min_value=$9, max_value=$10, service_id=(SELECT id FROM ui_services WHERE id = NULLIF($11,'')::uuid), group_path=COALESCE($12, group_path),
			measure_field_id=CASE WHEN $13::text IS NULL THEN measure_field_id ELSE (SELECT id FROM field_defs WHERE id = NULLIF($13,'')::uuid) END
		WHERE id=$1::uuid`, itemID, in.Label, in.Description, in.ItemType, in.Required, in.SortOrder, in.Unit, in.TargetValue, in.MinValue, in.MaxValue, in.ServiceID, in.GroupPath, in.MeasureFieldID)
	return err
}

func (r *Repository) DeleteTemplateItem(ctx context.Context, itemID string) error {
	_, err := r.db.Exec(ctx, `UPDATE maintenance_checklist_template_items SET active=false WHERE id=$1::uuid`, itemID)
	return err
}

// ValidateTemplateItem prüft einen Punkt, ohne zu speichern (dieselbe Regel wie beim Speichern).
func ValidateTemplateItem(in ChecklistItemInput) error { return normalizeItem(&in) }

// RestoreTemplateItem holt einen entfernten Punkt dieser Checkliste zurück (ok=false: gehört nicht dazu).
func (r *Repository) RestoreTemplateItem(ctx context.Context, templateID, itemID string) (bool, error) {
	tag, err := r.db.Exec(ctx, `UPDATE maintenance_checklist_template_items SET active=true WHERE id=$1::uuid AND template_id=$2::uuid`, itemID, templateID)
	return err == nil && tag.RowsAffected() == 1, err
}

// ReorderTemplateItems: Reihenfolge der Punkte (ids in neuer Reihenfolge).
func (r *Repository) ReorderTemplateItems(ctx context.Context, templateID string, ids []string) error {
	for i, id := range ids {
		if _, err := r.db.Exec(ctx, `UPDATE maintenance_checklist_template_items SET sort_order=$3 WHERE id=$1::uuid AND template_id=$2::uuid`,
			id, templateID, (i+1)*10); err != nil {
			return err
		}
	}
	return nil
}

// stepServicesQ: Dienst-Verweis und Gruppe der Vorlagen-Punkte an die Schritte hängen (gilt
// wie die Bilder zur Darstellung immer im Stand der Vorlage).
func stepServicesQ(ctx context.Context, q rowsQuerier, steps []*TaskStep) error {
	var ids []string
	for _, s := range steps {
		if s.TemplateItemID != "" {
			ids = append(ids, s.TemplateItemID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := q.Query(ctx, `SELECT id::text, COALESCE(service_id::text,''), group_path FROM maintenance_checklist_template_items
		WHERE id = ANY($1::uuid[]) AND (service_id IS NOT NULL OR group_path <> '')`, ids)
	if err != nil {
		return err
	}
	defer rows.Close()
	svc, grp := map[string]string{}, map[string]string{}
	for rows.Next() {
		var item, id, path string
		if err := rows.Scan(&item, &id, &path); err != nil {
			return err
		}
		svc[item], grp[item] = id, path
	}
	for _, s := range steps {
		s.ServiceID, s.GroupPath = svc[s.TemplateItemID], grp[s.TemplateItemID]
	}
	return rows.Err()
}

// ── Schritte am Auftrag ──────────────────────────────────────

// dueChecklists: Plan-Checklisten, die zum Faelligkeitstag des Auftrags dran
// sind – Takt „immer“ oder seit der letzten Erledigung abgelaufen.
// q ist die Transaktion des Abgleichs (sieht dort eben geänderte Plan-Checklisten).
func dueChecklists(ctx context.Context, q rowsQuerier, planID string, due time.Time) ([]*PlanChecklist, error) {
	all, err := planChecklists(ctx, q, planID)
	if err != nil {
		return nil, err
	}
	end := dayStart(due).AddDate(0, 0, 1) // Ende des Faelligkeitstags
	var out []*PlanChecklist
	for _, c := range all {
		if c.RhythmUnit == RhythmAlways || c.NextFrom == nil || c.NextFrom.Before(end) {
			out = append(out, c)
		}
	}
	return out, nil
}

// AddTemplateSteps haengt die Punkte einer Checkliste an einen Auftrag an
// (z. B. Auftrag ohne Plan, oder zusaetzliche Liste vor Ort). Unter LockTask:
// Zwei gleichzeitige Aufrufe ergeben die Liste genau einmal, der zweite meldet
// „schon am Auftrag“ (nie die Verletzung des eindeutigen Index). Ein Plan-Auftrag wird unter derselben
// Sperre zuerst abgeglichen: Das Ansehen legt keine Punkte an (StepsView) – steht die Checkliste
// (fällig) im Plan, ist sie damit „schon am Auftrag“, auch wenn ihn noch niemand bearbeitet hat.
func (r *Repository) AddTemplateSteps(ctx context.Context, taskID, templateID string) (int, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	if err := LockTask(ctx, tx, taskID); err != nil {
		return 0, err
	}
	if err := r.EnsureStepsTx(ctx, tx, taskID); err != nil {
		return 0, err
	}
	var already bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM maintenance_task_steps WHERE task_id=$1::uuid AND template_id=$2::uuid)`,
		taskID, templateID).Scan(&already); err != nil {
		return 0, err
	}
	if already {
		// der Abgleich bleibt (er hätte beim nächsten Speichern ohnehin stattgefunden)
		if err := tx.Commit(ctx); err != nil {
			return 0, err
		}
		return 0, inputErr("Diese Checkliste ist schon am Auftrag")
	}
	var base int
	if err := tx.QueryRow(ctx, `SELECT COALESCE(MAX(sort_order),0) FROM maintenance_task_steps WHERE task_id=$1::uuid
		AND NOT (template_id IS NULL AND measure_field_id IS NOT NULL)`, taskID).Scan(&base); err != nil {
		return 0, err
	}
	base = (base/1000 + 1) * 1000
	tag, err := tx.Exec(ctx, `INSERT INTO maintenance_task_steps (task_id, template_id, template_item_id, checklist_name, sort_order,
			label, description, item_type, required, unit, target_value, min_value, max_value)
		SELECT $1::uuid, t.id, i.id, t.name, $2 + ROW_NUMBER() OVER (ORDER BY i.sort_order, i.label),
			i.label, i.description, CASE WHEN i.item_type IN ('checkbox','number','text') THEN i.item_type ELSE 'checkbox' END,
			i.required, i.unit, i.target_value, i.min_value, i.max_value
		FROM maintenance_checklist_template_items i JOIN maintenance_checklist_templates t ON t.id = i.template_id
		WHERE i.template_id = $3::uuid AND i.active AND t.active
		ON CONFLICT (task_id, template_id, template_item_id)
			WHERE plan_checklist_id IS NULL AND template_id IS NOT NULL AND template_item_id IS NOT NULL
			  AND station_infra_id IS NULL AND station_name = ''
		DO NOTHING`, taskID, base, templateID)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

// RemoveTemplateSteps entfernt die unberührten Punkte einer Zusatz-Checkliste vom Auftrag – unter der Sperre
// des Auftrags und mit derselben Bedingung wie der Abgleich: Ein Punkt mit Wert, Haken oder Foto bleibt.
func (r *Repository) RemoveTemplateSteps(ctx context.Context, taskID, templateID string) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := LockTask(ctx, tx, taskID); err != nil {
		return err
	}
	if !uuidRe.MatchString(strings.TrimSpace(templateID)) {
		return inputErr("Checkliste nicht gefunden")
	}
	if _, err := tx.Exec(ctx, `DELETE FROM maintenance_task_steps s WHERE s.task_id=$1::uuid AND s.template_id=$2::uuid
		AND s.plan_checklist_id IS NULL `+untouchedStep, taskID, templateID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Steps: gespeicherte Schritte eines Auftrags mit Ergebnissen und Bildern (ohne Abgleich – Protokoll,
// Archiv, Antwort nach dem Speichern). Zum Ansehen eines offenen Auftrags StepsView.
func (r *Repository) Steps(ctx context.Context, taskID string) ([]*TaskStep, error) {
	return r.stepsQ(ctx, r.db, taskID)
}

func (r *Repository) stepsQ(ctx context.Context, q rowsQuerier, taskID string) ([]*TaskStep, error) {
	rows, err := q.Query(ctx, `SELECT s.id::text, s.task_id::text, COALESCE(s.plan_checklist_id::text,''), COALESCE(s.template_id::text,''),
			COALESCE(s.template_item_id::text,''), s.checklist_name, COALESCE(s.station_infra_id::text,''), s.station_name, s.sort_order, s.label, s.description, s.item_type, s.required,
			s.unit, s.target_value::float8, s.min_value::float8, s.max_value::float8, s.value, s.done, s.in_range, s.checked_at,
			COALESCE(TRIM(u.first_name||' '||u.last_name),''), s.version, COALESCE(TRIM(ub.first_name||' '||ub.last_name),''),
			COALESCE(s.measure_field_id::text,''), COALESCE(s.measure_infra_id::text,'')
		FROM maintenance_task_steps s LEFT JOIN users u ON u.id = s.checked_by LEFT JOIN users ub ON ub.id = s.updated_by
		WHERE s.task_id=$1::uuid ORDER BY s.sort_order, s.label`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*TaskStep{}
	itemIDs, stepIDs := []string{}, []string{}
	for rows.Next() {
		s := &TaskStep{}
		if err := rows.Scan(&s.ID, &s.TaskID, &s.PlanChecklistID, &s.TemplateID, &s.TemplateItemID, &s.ChecklistName,
			&s.StationInfraID, &s.StationName, &s.SortOrder,
			&s.Label, &s.Description, &s.ItemType, &s.Required, &s.Unit, &s.TargetValue, &s.MinValue, &s.MaxValue,
			&s.Value, &s.Done, &s.InRange, &s.CheckedAt, &s.CheckedBy, &s.Version, &s.UpdatedBy, &s.MeasureFieldID, &s.MeasureInfraID); err != nil {
			return nil, err
		}
		out = append(out, s)
		stepIDs = append(stepIDs, s.ID)
		if s.TemplateItemID != "" {
			itemIDs = append(itemIDs, s.TemplateItemID)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	refs, err := imagesQ(ctx, q, RefChecklistItemImage, itemIDs)
	if err != nil {
		return nil, err
	}
	docs, err := imagesQ(ctx, q, RefChecklistResultImage, stepIDs)
	if err != nil {
		return nil, err
	}
	for _, s := range out {
		s.RefImages = nonNil(refs[s.TemplateItemID])
		s.DocImages = nonNil(docs[s.ID])
	}
	if err := stepServicesQ(ctx, q, out); err != nil {
		return nil, err
	}
	if err := decorateMeasures(ctx, q.(readings.Querier), taskID, out); err != nil {
		return nil, err
	}
	return out, nil
}

// ── Ansehen ohne Schreiben, Vorschau-Kennungen ───────────────

// ErrStepNotFound: Kennung gehört zu keinem Punkt dieses Auftrags (→ 404).
var ErrStepNotFound = inputErr("Punkt nicht gefunden")

// ErrStepGone: Die Vorschau-Kennung zeigt auf einen Punkt, den es nach dem Abgleich nicht mehr gibt
// (z. B. aus der Vorlage entfernt) – das Gerät muss neu laden (→ 409).
var ErrStepGone = errors.New("Die Checkliste wurde inzwischen geändert – bitte neu laden.")

// uuidRe: Kennung in der üblichen Schreibweise (8-4-4-4-12 Hex).
var uuidRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// StepRef: Vorschau-Kennung eines Punkts, der noch nicht angelegt ist: "<plan_checklist_id>.<template_item_id>".
func StepRef(planChecklistID, templateItemID string) string {
	return strings.ToLower(planChecklistID) + "." + strings.ToLower(templateItemID)
}

// ParseStepRef zerlegt eine Vorschau-Kennung (beide Teile UUID, sonst ok=false).
func ParseStepRef(ref string) (planChecklistID, templateItemID string, ok bool) {
	a, b, cut := strings.Cut(ref, ".")
	if !cut || !uuidRe.MatchString(a) || !uuidRe.MatchString(b) {
		return "", "", false
	}
	return strings.ToLower(a), strings.ToLower(b), true
}

// StepsView: wie der Auftrag jetzt aussieht – ohne zu schreiben (geht auch am Spiegel, der nur lesen darf).
// Ist nichts abzugleichen (etwas erfasst, ohne Plan, abgeschlossen, schon abgeglichen): die gespeicherten
// Punkte. Sonst rechnet die Ansicht den Abgleich nach (wantedSteps, dieselben Bausteine wie EnsureStepsTx):
// vorhandene Punkte behalten ihre Kennung, fehlende tragen ihre Vorschau-Kennung (StepRef), bis jemand den
// ersten Punkt speichert. Zusatz-Checklisten stehen gespeichert dahinter.
func (r *Repository) StepsView(ctx context.Context, taskID string) ([]*TaskStep, error) {
	taskID = strings.TrimSpace(taskID) // nur lesend: die bereinigte Kennung gilt durchgängig
	if !uuidRe.MatchString(taskID) {
		return nil, ErrTaskNotFound
	}
	tx, err := r.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	st, err := wantedSteps(ctx, tx, taskID, false)
	if err != nil {
		return nil, err
	}
	out, err := r.stepsQ(ctx, tx, taskID)
	if err != nil {
		return nil, err
	}
	if st.work() {
		if out, err = r.previewPlanSteps(ctx, tx, taskID, out, st); err != nil {
			return nil, err
		}
	}
	md, err := wantedMeasures(ctx, tx, taskID, out)
	if err != nil {
		return nil, err
	}
	if !md.work() && !st.work() {
		return out, nil
	}
	drop := map[string]bool{}
	for _, id := range md.drop {
		drop[id] = true
	}
	kept := out[:0:0]
	for _, s := range out {
		if !drop[s.ID] {
			kept = append(kept, s)
		}
	}
	if err := decorateMeasures(ctx, tx, taskID, md.add); err != nil {
		return nil, err
	}
	out = append(kept, md.add...)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].SortOrder != out[j].SortOrder {
			return out[i].SortOrder < out[j].SortOrder
		}
		return out[i].Label < out[j].Label
	})
	return out, nil
}

// previewPlanSteps: der vorgerechnete Abgleich der Plan-Checklisten.
func (r *Repository) previewPlanSteps(ctx context.Context, tx pgx.Tx, taskID string, out []*TaskStep, st syncState) ([]*TaskStep, error) {
	if st.adopt {
		drop, move, err := adoptPlan(ctx, tx, st.args)
		if err != nil {
			return nil, err
		}
		kept := out[:0:0]
		for _, s := range out {
			if drop[s.ID] {
				continue
			}
			if m, ok := move[s.ID]; ok {
				s.PlanChecklistID, s.SortOrder = m.pcl, m.so
			}
			kept = append(kept, s)
		}
		out = kept
	}
	if !st.touched {
		var err error
		if out, err = applyWanted(ctx, tx, taskID, out, st); err != nil {
			return nil, err
		}
		if err := decorateMeasures(ctx, tx, taskID, out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// applyWanted: EnsureStepsTx ab „entfallen“ für einen unberührten Auftrag, nur im Speicher.
func applyWanted(ctx context.Context, q rowsQuerier, taskID string, rows []*TaskStep, st syncState) ([]*TaskStep, error) {
	wants, err := wantList(ctx, q, st.args)
	if err != nil {
		return nil, err
	}
	key := func(pcl, item string) string { return strings.ToLower(pcl) + "." + strings.ToLower(item) }
	byKey := map[string]*wantRow{}
	for i := range wants {
		byKey[key(wants[i].pcl, wants[i].item)] = &wants[i]
	}
	have := map[string]bool{}
	out := make([]*TaskStep, 0, len(rows)+len(wants))
	for _, s := range rows {
		if s.PlanChecklistID != "" {
			w := byKey[key(s.PlanChecklistID, s.TemplateItemID)]
			if w == nil {
				continue // entfallen
			}
			have[key(w.pcl, w.item)] = true
			setWanted(s, w)
		}
		out = append(out, s)
	}
	newItems := []string{}
	var added []*TaskStep
	for i := range wants {
		w := &wants[i]
		if have[key(w.pcl, w.item)] {
			continue
		}
		s := &TaskStep{ID: StepRef(w.pcl, w.item), TaskID: taskID, PlanChecklistID: w.pcl, TemplateID: w.tpl,
			TemplateItemID: w.item, DocImages: []ChecklistImage{}}
		setWanted(s, w)
		added = append(added, s)
		newItems = append(newItems, w.item)
	}
	refs, err := imagesQ(ctx, q, RefChecklistItemImage, newItems)
	if err != nil {
		return nil, err
	}
	for _, s := range added {
		s.RefImages = nonNil(refs[s.TemplateItemID])
	}
	if err := stepServicesQ(ctx, q, added); err != nil {
		return nil, err
	}
	out = append(out, added...)
	// Zusatz-Checklisten rücken blockweise hinter den letzten Plan-Block (wie EnsureStepsTx)
	b, first := 0, true
	for _, s := range out {
		if s.PlanChecklistID == "" && (first || s.SortOrder < b) {
			b, first = s.SortOrder, false
		}
	}
	if b = b / 1000 * 1000; !first && b < (st.lists+1)*1000 {
		for _, s := range out {
			if s.PlanChecklistID == "" {
				s.SortOrder += (st.lists+1)*1000 - b
			}
		}
	}
	return out, nil
}

// setWanted: Inhalt des Soll-Punkts übernehmen (wie ON CONFLICT DO UPDATE im Abgleich).
func setWanted(s *TaskStep, w *wantRow) {
	s.SortOrder, s.Label, s.Description, s.ItemType, s.Required, s.Unit = w.so, w.label, w.description, w.itype, w.required, w.unit
	s.TargetValue, s.MinValue, s.MaxValue = w.target, w.min, w.max
	s.ChecklistName, s.StationInfraID, s.StationName = w.cname, w.infra, w.iname
}

// ResolveStepTx: aus Kennung oder Vorschau-Kennung die gespeicherte Kennung eines Punkts dieses Auftrags.
// Nimmt LockTask und gleicht zuerst ab (EnsureStepsTx), damit eine Vorschau-Kennung ihre Zeile findet –
// zwei Geräte mit derselben Vorschau-Kennung treffen dieselbe Zeile. Eine weggefallene Kennung findet ihren
// Nachfolger über app_id_aliases (nur, wenn der zu diesem Auftrag gehört).
// Fehler: ErrStepNotFound (unbekannt, fremd, kaputt), ErrStepGone (Punkt nach dem Abgleich nicht mehr da).
func (r *Repository) ResolveStepTx(ctx context.Context, tx pgx.Tx, taskID, ref string) (string, error) {
	id, _, err := r.resolveStepTx(ctx, tx, taskID, ref)
	return id, err
}

// resolveStepTx: wie ResolveStepTx; viaAlias meldet, dass die Kennung über einen Alias aufgelöst wurde
// (für die Versionsprüfung beim Speichern, Aufgabe 4).
func (r *Repository) resolveStepTx(ctx context.Context, tx pgx.Tx, taskID, ref string) (id string, viaAlias bool, err error) {
	ref = strings.TrimSpace(ref)
	pcl, item, isRef := ParseStepRef(ref)
	mInfra, mField, isMeasure := parseMeasureRef(ref)
	if !isRef && !isMeasure && !uuidRe.MatchString(ref) {
		return "", false, ErrStepNotFound
	}
	if err := LockTask(ctx, tx, taskID); err != nil {
		return "", false, err
	}
	if err := r.EnsureStepsTx(ctx, tx, taskID); err != nil {
		return "", false, err
	}
	if isMeasure {
		err := tx.QueryRow(ctx, `SELECT id::text FROM maintenance_task_steps WHERE task_id = $1::uuid AND template_id IS NULL
			AND measure_infra_id = $2::uuid AND measure_field_id = $3::uuid`, taskID, mInfra, mField).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return "", false, ErrStepGone
		}
		return id, false, err
	}
	if isRef {
		err := tx.QueryRow(ctx, `SELECT id::text FROM maintenance_task_steps
			WHERE task_id = $1::uuid AND plan_checklist_id = $2::uuid AND template_item_id = $3::uuid`, taskID, pcl, item).Scan(&id)
		if err == nil {
			return id, false, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return "", false, err
		}
		// Gehört die Vorschau-Kennung zum Plan dieses Auftrags (Checkliste und deren Punkt)? Dann ist der
		// Punkt inzwischen weggefallen – sonst ist sie fremd.
		var ours bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM maintenance_plan_checklists pc
				JOIN maintenance_tasks t ON t.plan_id = pc.plan_id
				JOIN maintenance_checklist_template_items i ON i.template_id = pc.template_id
				WHERE t.id = $1::uuid AND pc.id = $2::uuid AND i.id = $3::uuid)`, taskID, pcl, item).Scan(&ours); err != nil {
			return "", false, err
		}
		if ours {
			return "", false, ErrStepGone
		}
		return "", false, ErrStepNotFound
	}
	err = tx.QueryRow(ctx, `SELECT id::text FROM maintenance_task_steps WHERE id = $1::uuid AND task_id = $2::uuid`, ref, taskID).Scan(&id)
	if err == nil {
		return id, false, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return "", false, err
	}
	// weggefallene Kennung (Abgleich, Migration 256): Alias auf einen Punkt dieses Auftrags
	err = tx.QueryRow(ctx, `SELECT s.id::text FROM app_id_aliases a
			JOIN maintenance_task_steps s ON s.id = a.target_id AND s.task_id = $2::uuid
		WHERE a.id = $1::uuid AND a.target_type = 'maintenance_step'
		  AND NOT EXISTS (SELECT 1 FROM maintenance_task_steps WHERE id = $1::uuid)`, ref, taskID).Scan(&id)
	if err == nil {
		return id, true, nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, ErrStepNotFound
	}
	return "", false, err
}

// ResolveStep: ResolveStepTx in eigener Transaktion (der Abgleich wird dabei gespeichert).
// Zum Schreiben eines Punkts nicht verwenden – SaveStepTx und PhotoStepTx lösen in ihrer Transaktion auf.
func (r *Repository) ResolveStep(ctx context.Context, taskID, ref string) (string, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	id, err := r.ResolveStepTx(ctx, tx, taskID, ref)
	if err != nil {
		return "", err
	}
	return id, tx.Commit(ctx)
}

// ── Speichern mit Prüfung je Punkt ───────────────────────────

// ErrTaskArchived: Der Auftrag ist archiviert – Punkte und Fotos erst nach dem Zurückholen (→ 423, derselbe Satz
// wie der Archivschutz der Weboberfläche). Erledigte und übersprungene, noch nicht archivierte Aufträge nehmen
// weiter Werte und Fotos an (Nachtragen, wie vorher).
var ErrTaskArchived = errors.New("Archiviert – zuerst aus dem Archiv zurückholen.")

// ErrTaskClosed: Der Auftrag ist nicht mehr offen (StepSave.OnlyOpen).
var ErrTaskClosed = errors.New("Der Auftrag ist inzwischen abgeschlossen.")

// StepSave: ein Punkt, wie ihn Assistent, Leitstand, App oder Schnittstelle speichern.
type StepSave struct {
	TaskID, StepRef, Value string // StepRef: gespeicherte Kennung, Vorschau-Kennung oder Alias
	Done                   bool
	UserID                 string
	Version                *int // Stand, auf dem die Eingabe beruht; nil = ohne Prüfung (ältere App, /api/v1)
	// Strict: Ohne Version ist auch eine gespeicherte Kennung ein Konflikt, wenn der Punkt einen Wert oder Haken
	// einer anderen Person trägt (Assistent der Oberfläche: dort fehlt die Version nur bei vor dem Update geöffneten
	// Seiten). App und /api/v1 bleiben ohne Version nachsichtig wie bisher.
	Strict bool
	// Anlagenwerte: Zähler getauscht oder zurückgesetzt (Grund in Note), ungewöhnlicher Anstieg bestätigt.
	MeterReset       bool
	Note             string
	ConfirmRise      bool
	ConfirmPlausible bool // unplausibler Wert bestätigt (Grund in Note)
	PlausMarkOnly    bool // Unplausibles nur kennzeichnen, nie nachfragen (die App kann die Rückfrage noch nicht)
	// MayReset: Darf die Person an dieser Anlage einen Zähler tauschen oder zurücksetzen (bzw. einen
	// Tausch zurücknehmen)? nil = nein.
	MayReset func(infraID string) bool
	// Allow: Darf dieser Punkt (Anlage seiner Station, Anlage seines Messwerts) gespeichert werden? Gefragt wird mit der
	// aufgelösten Kennung unter der Sperre; nein = ErrStepNotFound. nil = ohne diese Grenze.
	Allow func(stationInfraID, measureInfraID string) bool
	// OnlyOpen: nur an einem offenen Auftrag speichern (geprüft unter der Sperre), sonst ErrTaskClosed.
	OnlyOpen bool
	// Via: Herkunft (origin_via des Abschnitts: "pdh", "terminal_karte", "terminal_gewaehlt", "leitstand", "app",
	// "api"); leer = kein Abschnitt, kein Statuswechsel. OpenedAt: Öffnen des Assistenten (SessionStart).
	Via      string
	OpenedAt *time.Time
}

// ErrMeterReset: Zählertausch ohne Recht an der Anlage (→ 403).
var ErrMeterReset = errors.New("Den Zählertausch darf nur eintragen oder zurücknehmen, wer an dieser Anlage Anlagenwerte eintragen oder die Anlage bearbeiten darf.")

// StepConflict: der Punkt wurde inzwischen mit einem anderen Wert gespeichert.
type StepConflict struct {
	Current *TaskStep // jetziger Stand samt Version
	By      string    // Name (updated_by, sonst checked_by)
	At      time.Time // updated_at
}

// Value: der jetzige Wert zum Anzeigen – Messwert mit Einheit, Abhaken „erledigt“; leer = zurückgesetzt.
func (e *StepConflict) Value() string {
	if e.Current == nil {
		return ""
	}
	v := e.Current.Value
	if e.Current.ItemType == "checkbox" {
		v = ""
		if e.Current.Done {
			v = "erledigt"
		}
	} else if v != "" && e.Current.ItemType == "number" && e.Current.Unit != "" {
		v += " " + e.Current.Unit
	}
	return v
}

// Error: „Inzwischen von <By> erfasst: <Wert> (<HH:MM>).“ – zurückgesetzt bzw. ohne Namen in eigener Form.
// Die Weboberfläche übersetzt dieselben Sätze (stepConflictText in internal/web).
func (e *StepConflict) Error() string {
	at, v := e.At.In(time.Local).Format("15:04"), e.Value()
	switch {
	case v == "" && e.By != "":
		return fmt.Sprintf("Inzwischen von %s zurückgesetzt (%s).", e.By, at)
	case v == "":
		return fmt.Sprintf("Inzwischen zurückgesetzt (%s).", at)
	case e.By != "":
		return fmt.Sprintf("Inzwischen von %s erfasst: %s (%s).", e.By, v, at)
	}
	return fmt.Sprintf("Inzwischen erfasst: %s (%s).", v, at)
}

// taskWritableTx: Der Auftrag nimmt Punkte an – jeder nicht archivierte, auch ein erledigter oder übersprungener
// (Nachtragen wie vorher; die App lässt an geschlossenen Aufträgen ohnehin keine Punkte zu, appWorkCan).
// Archiviert → ErrTaskArchived. Hält die Zeile des Auftrags bis zum Ende der Transaktion (FOR NO KEY UPDATE: der
// erste Punkt setzt „in Arbeit“ und schreibt sie, sessionStepTx): Ein gleichzeitiges Setzen auf „erledigt“ (UPDATE der Zeile) wartet, bis der Punkt gespeichert ist. Der Abschluss prüft
// die Pflichtpunkte unter derselben Sperre (completeTx).
// Aufrufer halten LockTask (Reihenfolge: Sperre des Auftrags, dann seine Zeile, dann der Punkt).
func taskWritableTx(ctx context.Context, tx pgx.Tx, taskID string) error {
	if !uuidRe.MatchString(taskID) { // genau die Kennung, die unten in die Abfrage geht
		return ErrStepNotFound
	}
	var archived bool
	err := tx.QueryRow(ctx, `SELECT archived_at IS NOT NULL FROM maintenance_tasks WHERE id = $1::uuid FOR NO KEY UPDATE`, taskID).Scan(&archived)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrStepNotFound
	}
	if err != nil {
		return err
	}
	if archived {
		return ErrTaskArchived
	}
	return nil
}

// PhotoStepTx: Kennung (oder Vorschau-Kennung, Alias) eines Punkts, an den in tx ein Foto kommt – unter
// LockTask, nur an einem nicht archivierten Auftrag, mit gehaltener Zeile des Punkts. Der Aufrufer schreibt das Foto in
// derselben Transaktion; scheitert es, legt der Rollback auch die Liste nicht an. Ein Foto ändert die Version
// nicht (es wird angehängt, nie ersetzt).
func (r *Repository) PhotoStepTx(ctx context.Context, tx pgx.Tx, taskID, ref string) (string, error) {
	if err := LockTask(ctx, tx, taskID); err != nil {
		return "", err
	}
	if err := taskWritableTx(ctx, tx, taskID); err != nil {
		return "", err
	}
	id, _, err := r.resolveStepTx(ctx, tx, taskID, ref)
	if err != nil {
		return "", err
	}
	tag, err := tx.Exec(ctx, `SELECT 1 FROM maintenance_task_steps WHERE id = $1::uuid AND task_id = $2::uuid FOR SHARE`, id, taskID)
	if err != nil {
		return "", err
	}
	if tag.RowsAffected() != 1 {
		return "", ErrStepNotFound
	}
	return id, nil
}

// SaveStepTx speichert einen Punkt in tx: Sperre des Auftrags (LockTask), Auftrag nicht archiviert, Kennung auflösen
// (legt beim ersten Punkt die Liste an), Zeile FOR UPDATE, Wert wie bisher normalisieren (Abhaken →
// „erledigt“, Zahl prüfen, Min/Max bewerten). Leerer Wert bzw. nicht abgehakt setzt zurück – auch das ist ein
// Wert.
//
// Prüfung des Stands: Derselbe Wert wie gespeichert gilt immer (nichts wird geschrieben). Ein anderer Wert ist
// ein *StepConflict, wenn die Eingabe auf einem alten Stand beruht:
//   - Version gesetzt und ungleich der gespeicherten;
//   - ohne Version mit Vorschau-Kennung (meint „noch nie ausgefüllt“), Alias oder Strict (Assistent): wenn der
//     Punkt jetzt einen Wert oder Haken trägt und zuletzt eine andere Person gespeichert hat – die eigene
//     Berichtigung geht durch wie bisher, ein leerer Punkt nimmt den Wert immer an, ein schnelleres anderes
//     Gerät wird nicht still überschrieben;
//   - Kennung über einen Alias (weggefallener Doppelpunkt) mit Version: immer – die Version gehört zu einem
//     anderen Punkt.
//
// Sonst UPDATE mit version + 1 und updated_by. Fehler: ErrStepNotFound, ErrStepGone, ErrTaskArchived,
// *StepConflict, Eingabefehler – der Aufrufer rollt dann zurück (die Liste entsteht nicht).
func (r *Repository) SaveStepTx(ctx context.Context, tx pgx.Tx, in StepSave) (*TaskStep, error) {
	if err := LockTask(ctx, tx, in.TaskID); err != nil {
		return nil, err
	}
	if err := taskWritableTx(ctx, tx, in.TaskID); err != nil {
		return nil, err
	}
	if in.OnlyOpen {
		var open bool
		if err := tx.QueryRow(ctx, `SELECT status IN `+openStatuses+` FROM maintenance_tasks WHERE id = $1::uuid`, in.TaskID).Scan(&open); err != nil {
			return nil, err
		}
		if !open {
			return nil, ErrTaskClosed
		}
	}
	isRef := IsPreviewRef(strings.TrimSpace(in.StepRef))
	id, viaAlias, err := r.resolveStepTx(ctx, tx, in.TaskID, in.StepRef)
	if err != nil {
		return nil, err
	}
	var typ, cur, lastBy, station, measured string
	var curDone bool
	var version int
	var min, max *float64
	if err := tx.QueryRow(ctx, `SELECT item_type, min_value::float8, max_value::float8, value, done, version,
			COALESCE(COALESCE(updated_by, checked_by)::text, ''), COALESCE(station_infra_id::text, ''), COALESCE(measure_infra_id::text, '')
		FROM maintenance_task_steps WHERE id=$1::uuid AND task_id=$2::uuid FOR UPDATE`, id, in.TaskID).
		Scan(&typ, &min, &max, &cur, &curDone, &version, &lastBy, &station, &measured); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrStepNotFound
		}
		return nil, err
	}
	if in.Allow != nil && !in.Allow(station, measured) {
		return nil, ErrStepNotFound
	}
	measure, err := stepMeasure(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	if measure != nil {
		typ, min, max = measure.StepType(), measure.Min, measure.Max
	}
	value, done := strings.TrimSpace(in.Value), in.Done
	if len([]rune(value)) > 4000 {
		return nil, inputErr("Text zu lang")
	}
	if typ == "checkbox" {
		value = ""
		if done {
			value = "erledigt"
		}
	} else {
		done = value != ""
	}
	var inRange *bool
	if typ == "number" && value != "" {
		// gespeicherter Wert unverändert: gilt (auch ein alter, heute mehrdeutiger)
		if _, ok := ParseMeasure(value); !ok && value != cur {
			return nil, inputErr(readings.NumberError(value))
		}
		inRange = MeasureInRange(value, min, max)
	}
	if value == cur && done == curDone { // derselbe Wert: gilt, am Punkt nichts schreiben
		if err := sessionStepTx(ctx, tx, in, time.Now(), true); err != nil {
			return nil, err
		}
		s, err := r.stepTx(ctx, tx, in.TaskID, id)
		if s != nil {
			s.Unchanged = true
		}
		return s, err
	}
	// foreign: Der Punkt trägt jetzt einen Wert oder Haken, und zuletzt hat ihn jemand anderes gespeichert (oder
	// es ist unbekannt, wer). Ein leerer Punkt – auch ein zurückgesetzter – ist ohne Version nie ein Konflikt.
	foreign := (cur != "" || curDone) && (lastBy == "" || !strings.EqualFold(lastBy, in.UserID))
	stale := false
	switch {
	case viaAlias && in.Version != nil: // Version eines anderen Punkts: immer ein Konflikt
		stale = true
	case in.Version != nil:
		stale = *in.Version != version
	case viaAlias || isRef || in.Strict:
		stale = foreign
	}
	if stale {
		return nil, r.conflictTx(ctx, tx, in.TaskID, id)
	}
	readingID := ""
	if measure != nil {
		wasReset := false
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM asset_readings WHERE step_id = $1::uuid AND voided_at IS NULL AND meter_reset)`,
			id).Scan(&wasReset); err != nil {
			return nil, err
		}
		if (wasReset || in.MeterReset && measure.Kind == readings.KindCounter) && (in.MayReset == nil || !in.MayReset(measure.InfraID)) {
			return nil, ErrMeterReset
		}
		readingID, err = readings.Write(ctx, tx, readings.Entry{InfraID: measure.InfraID, FieldID: measure.FieldID, Value: value,
			By: in.UserID, Source: "maintenance", TaskID: in.TaskID, StepID: id, Note: in.Note, Reset: in.MeterReset,
			ConfirmRise: in.ConfirmRise, ConfirmPlausible: in.ConfirmPlausible, PlausMarkOnly: in.PlausMarkOnly})
		if err != nil {
			err = hidePrev(ctx, err, in.TaskID, tx)
			var ie *readings.InputError
			if errors.As(err, &ie) {
				return nil, inputErr(ie.Msg)
			}
			return nil, err
		}
		if value != "" {
			var num *float64
			if n, ok := readings.ParseNumber(value); ok && measure.Numeric() {
				num = &n
			}
			inRange = readings.InRange(*measure, value, num)
		}
	}
	tag, err := tx.Exec(ctx, `UPDATE maintenance_task_steps SET value=$3, done=$4, in_range=$5,
			checked_by=CASE WHEN $4 THEN NULLIF($6,'')::uuid ELSE NULL END, checked_at=CASE WHEN $4 THEN NOW() ELSE NULL END,
			updated_by=NULLIF($6,'')::uuid, version=version+1, updated_at=NOW()
		WHERE id=$1::uuid AND task_id=$2::uuid AND version=$7`, id, in.TaskID, value, done, inRange, in.UserID, version)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() != 1 { // unter FOR UPDATE nicht zu erwarten – lieber melden als still verlieren
		return nil, r.conflictTx(ctx, tx, in.TaskID, id)
	}
	if err := sessionStepTx(ctx, tx, in, time.Now(), false); err != nil {
		return nil, err
	}
	s, err := r.stepTx(ctx, tx, in.TaskID, id)
	if s != nil {
		s.ReadingID = readingID
	}
	return s, err
}

// ClearVoidedStepTx leert den Punkt eines offenen Auftrags, dessen Messwert am Anlagenstamm ungültig
// gesetzt wurde. Vorher LockTask (Reihenfolge: Auftrag, dann Messgröße).
func ClearVoidedStepTx(ctx context.Context, tx pgx.Tx, taskID, stepID, userID string) error {
	_, err := tx.Exec(ctx, `UPDATE maintenance_task_steps s SET value = '', done = false, in_range = NULL, checked_by = NULL,
			checked_at = NULL, updated_by = NULLIF($3, '')::uuid, version = version + 1, updated_at = NOW()
		FROM maintenance_tasks t WHERE t.id = s.task_id AND s.id = $2::uuid AND s.task_id = $1::uuid
			AND t.status::text NOT IN ('done', 'skipped') AND t.archived_at IS NULL`, taskID, stepID, userID)
	return err
}

// stepTx: ein gespeicherter Punkt des Auftrags, gelesen in tx (mit Bildern).
func (r *Repository) stepTx(ctx context.Context, tx pgx.Tx, taskID, id string) (*TaskStep, error) {
	steps, err := r.stepsQ(ctx, tx, taskID)
	if err != nil {
		return nil, err
	}
	for _, s := range steps {
		if strings.EqualFold(s.ID, id) {
			return s, nil
		}
	}
	return nil, ErrStepNotFound
}

// conflictTx: der jetzige Stand des Punkts als *StepConflict (Name: wer zuletzt gespeichert hat, sonst wer
// abgehakt hat; Zeit: letzte Änderung).
func (r *Repository) conflictTx(ctx context.Context, tx pgx.Tx, taskID, id string) error {
	s, err := r.stepTx(ctx, tx, taskID, id)
	if err != nil {
		return err
	}
	c := &StepConflict{Current: s, By: s.UpdatedBy}
	if c.By == "" {
		c.By = s.CheckedBy
	}
	if err := tx.QueryRow(ctx, `SELECT COALESCE(updated_at, checked_at, created_at, NOW()) FROM maintenance_task_steps WHERE id = $1::uuid`, id).
		Scan(&c.At); err != nil {
		return err
	}
	return c
}

// SaveStep: Punkt ohne Versionsprüfung speichern (Tests, ältere Wege) – stepID ist eine gespeicherte Kennung.
func (r *Repository) SaveStep(ctx context.Context, taskID, stepID, value string, done bool, userID string) (*TaskStep, error) {
	if !uuidRe.MatchString(stepID) {
		return nil, ErrStepNotFound
	}
	return r.saveStepWith(ctx, StepSave{TaskID: taskID, StepRef: stepID, Value: value, Done: done, UserID: userID})
}

// saveStepWith: SaveStepTx in eigener Transaktion; jeder Fehler rollt zurück (auch das Anlegen der Liste).
func (r *Repository) saveStepWith(ctx context.Context, in StepSave) (*TaskStep, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	s, err := r.SaveStepTx(ctx, tx, in)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	ReadingSaved(ctx, s.ReadingID, in.UserID)
	return s, nil
}

// MissingRequired: Bezeichnungen der noch offenen Pflichtpunkte.
func (r *Repository) MissingRequired(ctx context.Context, taskID string) ([]string, error) {
	return missingRequired(ctx, r.db, taskID)
}

func missingRequired(ctx context.Context, q rowsQuerier, taskID string) ([]string, error) {
	rows, err := q.Query(ctx, `SELECT label FROM maintenance_task_steps WHERE task_id=$1::uuid AND required
		AND NOT (CASE WHEN item_type='checkbox' THEN done ELSE value <> '' END) ORDER BY sort_order`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var l string
		if rows.Scan(&l) == nil {
			out = append(out, l)
		}
	}
	return out, rows.Err()
}

// StepSummary: Anzahl Schritte, erfasst und Checklisten eines Auftrags (fuer Listen).
type StepSummary struct {
	Total, Filled, Lists, OutOfRange, Unchecked int
}

// StepSummaries je Auftrag; Plan-Auftraege ohne Schritte zaehlen die faelligen Checklisten.
func (r *Repository) StepSummaries(ctx context.Context, taskIDs []string) (map[string]StepSummary, error) {
	out := map[string]StepSummary{}
	if len(taskIDs) == 0 {
		return out, nil
	}
	rows, err := r.db.Query(ctx, `SELECT task_id::text, COUNT(*), COUNT(*) FILTER (WHERE CASE WHEN item_type='checkbox' THEN done ELSE value <> '' END),
			COUNT(DISTINCT COALESCE(template_id::text, checklist_name)),
			COUNT(*) FILTER (WHERE in_range = false),
			COUNT(*) FILTER (WHERE item_type = 'checkbox' AND NOT done)
		FROM maintenance_task_steps WHERE task_id::text = ANY($1) GROUP BY task_id`, taskIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var s StepSummary
		if rows.Scan(&id, &s.Total, &s.Filled, &s.Lists, &s.OutOfRange, &s.Unchecked) == nil {
			out[id] = s
		}
	}
	return out, rows.Err()
}

// ParseMeasure liest einen Messwert – dieselbe Lesart wie am Anlagenstamm (readings.ParseNumber).
func ParseMeasure(v string) (float64, bool) { return readings.ParseNumber(v) }

// MeasureInRange: nil, wenn weder Min noch Max gesetzt sind oder der Wert keine Zahl ist.
func MeasureInRange(value string, min, max *float64) *bool {
	if min == nil && max == nil {
		return nil
	}
	f, ok := ParseMeasure(value)
	if !ok {
		return nil
	}
	in := (min == nil || f >= *min) && (max == nil || f <= *max)
	return &in
}

// images liefert die Bilder je ref_id (aelteste zuerst).
func (r *Repository) images(ctx context.Context, refType string, refIDs []string) (map[string][]ChecklistImage, error) {
	return imagesQ(ctx, r.db, refType, refIDs)
}

func imagesQ(ctx context.Context, q rowsQuerier, refType string, refIDs []string) (map[string][]ChecklistImage, error) {
	out := map[string][]ChecklistImage{}
	if len(refIDs) == 0 {
		return out, nil
	}
	rows, err := q.Query(ctx, `SELECT id::text, ref_id::text, filepath, filename FROM attachments
		WHERE ref_type=$1 AND ref_id::text = ANY($2) AND lower(mimetype) LIKE 'image/%' ORDER BY created_at`, refType, refIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var img ChecklistImage
		var refID, path string
		if err := rows.Scan(&img.ID, &refID, &path, &img.Filename); err != nil {
			return nil, err
		}
		img.URL = "/uploads/" + strings.ReplaceAll(path, `\`, "/")
		out[refID] = append(out[refID], img)
	}
	return out, rows.Err()
}

func nonNil(in []ChecklistImage) []ChecklistImage {
	if in == nil {
		return []ChecklistImage{}
	}
	return in
}
