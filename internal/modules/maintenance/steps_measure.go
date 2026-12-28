package maintenance

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rs/zerolog/log"

	"pdh/internal/core/readings"
)

// Anlagenwerte am Wartungsauftrag: fällige Messgrößen der Anlage (beim Rundgang je Station) werden als
// eigene Punkte angehängt – ohne Vorlage, mit measure_field_id und measure_infra_id. Ein Checklistenpunkt,
// der auf ein Feld zeigt, ersetzt den eigenen Punkt. Erfasste Punkte entfernt der Abgleich nie.

// MeasureList: Überschrift der automatisch angehängten Punkte.
const MeasureList = "Anlagenwerte"

// measureSortBase: hinter allen Checklisten (deren Blöcke sind Tausender).
const measureSortBase = 1000000

// measureRef: Vorschau-Kennung eines Messpunkts: "m.<anlage>.<feld>".
func measureRef(infraID, fieldID string) string {
	return "m." + strings.ToLower(infraID) + "." + strings.ToLower(fieldID)
}

func parseMeasureRef(ref string) (infraID, fieldID string, ok bool) {
	rest, ok := strings.CutPrefix(ref, "m.")
	if !ok {
		return "", "", false
	}
	return ParseStepRef(rest)
}

// IsPreviewRef: Vorschau-Kennung eines noch nicht angelegten Punkts (Checkliste oder Anlagenwert).
func IsPreviewRef(ref string) bool {
	if _, _, ok := ParseStepRef(ref); ok {
		return true
	}
	_, _, ok := parseMeasureRef(ref)
	return ok
}

// auto: automatisch angehängter Messpunkt.
func (s *TaskStep) auto() bool { return s.TemplateID == "" && s.MeasureFieldID != "" }

type measureDiff struct {
	add  []*TaskStep
	drop []string
}

func (d measureDiff) work() bool { return len(d.add) > 0 || len(d.drop) > 0 }

// wantedMeasures: was am Auftrag an Messpunkten fehlt oder (unberührt) zu viel ist. steps ist der jetzige
// (gespeicherte oder vorgerechnete) Stand; measure_field_id/-infra_id automatischer Punkte sind gesetzt.
func wantedMeasures(ctx context.Context, tx pgx.Tx, taskID string, steps []*TaskStep) (measureDiff, error) {
	var d measureDiff
	var infraID, status string
	var planID *string
	var due time.Time
	var archived bool
	err := tx.QueryRow(ctx, `SELECT COALESCE(infrastructure_id::text,''), status::text, plan_id::text, due_date, archived_at IS NOT NULL
		FROM maintenance_tasks WHERE id = $1::uuid`, taskID).Scan(&infraID, &status, &planID, &due, &archived)
	if errors.Is(err, pgx.ErrNoRows) {
		return d, nil
	}
	if err != nil || status == string(TaskDone) || status == string(TaskSkipped) || archived {
		return d, err
	}
	// Anlagen: beim Rundgang die Stationen des Plans, sonst die Anlage des Auftrags
	type asset struct{ id, name string }
	var assets []asset
	if planID != nil {
		rows, err := tx.Query(ctx, `SELECT DISTINCT ON (pc.infrastructure_id) pc.infrastructure_id::text, i.name
			FROM maintenance_plan_checklists pc JOIN infrastructure i ON i.id = pc.infrastructure_id
			JOIN maintenance_plans p ON p.id = pc.plan_id AND p.is_round
			WHERE pc.plan_id = $1::uuid ORDER BY pc.infrastructure_id`, *planID)
		if err != nil {
			return d, err
		}
		for rows.Next() {
			var a asset
			if err := rows.Scan(&a.id, &a.name); err != nil {
				rows.Close()
				return d, err
			}
			assets = append(assets, a)
		}
		rows.Close()
		sort.Slice(assets, func(i, j int) bool { return assets[i].name < assets[j].name })
	}
	round := len(assets) > 0
	if !round && infraID != "" {
		assets = []asset{{id: infraID}}
	}

	have := map[string]*TaskStep{}
	var items []string
	for _, s := range steps {
		if s.auto() {
			have[s.MeasureInfraID+"|"+s.MeasureFieldID] = s
		} else if s.TemplateItemID != "" {
			items = append(items, s.TemplateItemID)
		}
	}
	// Felder, nach denen schon ein Checklistenpunkt fragt
	linked := map[string]bool{}
	if len(items) > 0 {
		rows, err := tx.Query(ctx, `SELECT id::text, measure_field_id::text FROM maintenance_checklist_template_items
			WHERE id = ANY($1::uuid[]) AND measure_field_id IS NOT NULL`, items)
		if err != nil {
			return d, err
		}
		fieldOf := map[string]string{}
		for rows.Next() {
			var item, field string
			if err := rows.Scan(&item, &field); err != nil {
				rows.Close()
				return d, err
			}
			fieldOf[item] = field
		}
		rows.Close()
		for _, s := range steps {
			if f := fieldOf[s.TemplateItemID]; f != "" {
				target := s.StationInfraID
				if target == "" {
					target = infraID
				}
				linked[target+"|"+f] = true
			}
		}
	}
	wanted := map[string]bool{}
	for ai, a := range assets {
		cfgs, err := readings.Configs(ctx, tx, a.id, false)
		if err != nil {
			return d, err
		}
		// Werte, die eine Quelle liefert, werden nicht abgelesen (ein Checklistenpunkt fragt weiter).
		supplied, err := readings.Supplied(ctx, tx, a.id, time.Now())
		if err != nil {
			return d, err
		}
		owners, err := readings.LoadPlanOwners(ctx, tx, a.id)
		if err != nil {
			return d, err
		}
		for i, c := range cfgs {
			key := a.id + "|" + c.FieldID
			if linked[key] || supplied[c.FieldID] {
				continue
			}
			// Jeder Messwert wird nur bei einem Plan abgefragt (Zuordnung, sonst der älteste aktive Plan);
			// ein ruhender Plan pausiert seine Messwerte.
			if planID != nil && owners.HasPlan(*planID) && owners.Of(c.FieldID).PlanID != *planID {
				continue
			}
			last, err := readings.Last(ctx, tx, a.id, c.FieldID, "")
			if err != nil {
				return d, err
			}
			isDue, err := readings.Due(ctx, tx, c, last, due)
			if err != nil {
				return d, err
			}
			if !isDue {
				continue
			}
			wanted[key] = true
			if have[key] != nil {
				continue
			}
			s := &TaskStep{ID: measureRef(a.id, c.FieldID), TaskID: taskID, ChecklistName: MeasureList,
				SortOrder: measureSortBase + ai*1000 + i, Label: c.Name, Description: c.CycleLabel(), ItemType: c.StepType(),
				Required: c.Required, Unit: c.Unit, MinValue: c.Min, MaxValue: c.Max, MeasureFieldID: c.FieldID,
				MeasureInfraID: a.id, RefImages: []ChecklistImage{}, DocImages: []ChecklistImage{}}
			if round {
				s.StationInfraID, s.StationName = a.id, a.name
			}
			d.add = append(d.add, s)
		}
	}
	for key, s := range have {
		if !wanted[key] && !s.Done && s.Value == "" && len(s.DocImages) == 0 {
			d.drop = append(d.drop, s.ID)
		}
	}
	return d, nil
}

// lightSteps: was wantedMeasures über die gespeicherten Punkte wissen muss.
func lightSteps(ctx context.Context, tx pgx.Tx, taskID string) ([]*TaskStep, error) {
	rows, err := tx.Query(ctx, `SELECT id::text, COALESCE(template_id::text,''), COALESCE(template_item_id::text,''),
			COALESCE(station_infra_id::text,''), COALESCE(measure_field_id::text,''), COALESCE(measure_infra_id::text,''), value, done
		FROM maintenance_task_steps WHERE task_id = $1::uuid`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*TaskStep{}
	for rows.Next() {
		s := &TaskStep{}
		if err := rows.Scan(&s.ID, &s.TemplateID, &s.TemplateItemID, &s.StationInfraID, &s.MeasureFieldID, &s.MeasureInfraID,
			&s.Value, &s.Done); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func measureWork(ctx context.Context, tx pgx.Tx, taskID string) (measureDiff, error) {
	steps, err := lightSteps(ctx, tx, taskID)
	if err != nil {
		return measureDiff{}, err
	}
	return wantedMeasures(ctx, tx, taskID, steps)
}

// syncMeasureStepsTx gleicht die Messpunkte ab (unter LockTask).
func syncMeasureStepsTx(ctx context.Context, tx pgx.Tx, taskID string) error {
	d, err := measureWork(ctx, tx, taskID)
	if err != nil || !d.work() {
		return err
	}
	if len(d.drop) > 0 {
		if _, err := tx.Exec(ctx, `DELETE FROM maintenance_task_steps s WHERE s.task_id = $1::uuid AND s.id = ANY($2::uuid[]) `+untouchedStep,
			taskID, d.drop); err != nil {
			return err
		}
	}
	for _, s := range d.add {
		if _, err := tx.Exec(ctx, `INSERT INTO maintenance_task_steps (task_id, checklist_name, station_infra_id, station_name, sort_order,
				label, description, item_type, required, unit, min_value, max_value, measure_field_id, measure_infra_id)
			VALUES ($1::uuid, $2, NULLIF($3,'')::uuid, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13::uuid, $14::uuid)
			ON CONFLICT (task_id, measure_infra_id, measure_field_id) WHERE template_id IS NULL AND measure_field_id IS NOT NULL
			DO NOTHING`, taskID, s.ChecklistName, s.StationInfraID, s.StationName, s.SortOrder, s.Label, s.Description, s.ItemType,
			s.Required, s.Unit, s.MinValue, s.MaxValue, s.MeasureFieldID, s.MeasureInfraID); err != nil {
			return err
		}
	}
	return nil
}

// stepMeasure: auf welche Messgröße ein gespeicherter Punkt zeigt (nil = gewöhnlicher Punkt). Der eigene
// Punkt kennt Feld und Anlage; ein Checklistenpunkt nimmt das Feld der Vorlage, die Station bzw. die Anlage
// des Auftrags.
func stepMeasure(ctx context.Context, q readings.Querier, stepID string) (*readings.Config, error) {
	var field, infra string
	err := q.QueryRow(ctx, `SELECT COALESCE(s.measure_field_id::text, i.measure_field_id::text, ''),
			COALESCE(s.measure_infra_id::text, s.station_infra_id::text, t.infrastructure_id::text, '')
		FROM maintenance_task_steps s JOIN maintenance_tasks t ON t.id = s.task_id
		LEFT JOIN maintenance_checklist_template_items i ON i.id = s.template_item_id
		WHERE s.id = $1::uuid`, stepID).Scan(&field, &infra)
	if err != nil || field == "" || infra == "" {
		return nil, err
	}
	c, err := readings.Get(ctx, q, infra, field)
	if errors.Is(err, readings.ErrNoMeasure) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

// PrevHidden: Darf die Person den Vorwert der Anlage nicht sehen? station = Station eines Rundgangs.
type PrevHidden func(infraID string, station bool) bool

type prevHiddenKey struct{}

// WithPrevHidden: Punkte, die in diesem Kontext gelesen werden, kommen ohne verborgene Vorwerte.
func WithPrevHidden(ctx context.Context, f PrevHidden) context.Context {
	return context.WithValue(ctx, prevHiddenKey{}, f)
}

func prevHidden(ctx context.Context, infraID string, station bool) bool {
	f, _ := ctx.Value(prevHiddenKey{}).(PrevHidden)
	return f != nil && f(infraID, station)
}

// hidePrev nimmt den Vorwert auch aus den Rückfragen („kleiner als der letzte Stand …“).
func hidePrev(ctx context.Context, err error, taskID string, q readings.Querier) error {
	var lower *readings.LowerError
	var rise *readings.RiseError
	var later *readings.InputError
	var infra string
	switch {
	case errors.As(err, &later) && later.Hidden != "":
		infra = later.InfraID
	case errors.As(err, &lower):
		infra = lower.InfraID
	case errors.As(err, &rise):
		infra = rise.InfraID
	default:
		return err
	}
	var station bool
	if e := q.QueryRow(ctx, `SELECT COALESCE(infrastructure_id::text,'') <> $2 FROM maintenance_tasks WHERE id = $1::uuid`,
		taskID, infra).Scan(&station); e != nil {
		return e
	}
	if !prevHidden(ctx, infra, station) {
		return err
	}
	if later != nil {
		return &readings.InputError{Msg: later.Hidden}
	}
	if lower != nil {
		return &readings.LowerError{InfraID: infra, Msg: "Der Wert ist kleiner als der letzte Stand. Zähler getauscht oder zurückgesetzt?"}
	}
	if rise.Implausible { // die Meldung nennt den Vorwert
		return &readings.RiseError{InfraID: infra, Implausible: true, Msg: "Der Wert wirkt unplausibel. Stimmt der Wert? Bitte den Grund angeben und bestätigen."}
	}
	return &readings.RiseError{InfraID: infra, Msg: "Der Anstieg ist ungewöhnlich hoch. Trotzdem speichern?"}
}

// decorateMeasures ergänzt Messpunkte um Art, Auswahl, Grenzen und Vorwert.
func decorateMeasures(ctx context.Context, q readings.Querier, taskID string, steps []*TaskStep) error {
	if len(steps) == 0 {
		return nil
	}
	var taskInfra string
	if err := q.QueryRow(ctx, `SELECT COALESCE(infrastructure_id::text,'') FROM maintenance_tasks WHERE id = $1::uuid`, taskID).
		Scan(&taskInfra); err != nil {
		return err
	}
	var items []string
	for _, s := range steps {
		if s.TemplateItemID != "" {
			items = append(items, s.TemplateItemID)
		}
	}
	fieldOf := map[string]string{}
	if len(items) > 0 {
		rows, err := q.Query(ctx, `SELECT id::text, measure_field_id::text FROM maintenance_checklist_template_items
			WHERE id = ANY($1::uuid[]) AND measure_field_id IS NOT NULL`, items)
		if err != nil {
			return err
		}
		for rows.Next() {
			var item, field string
			if err := rows.Scan(&item, &field); err != nil {
				rows.Close()
				return err
			}
			fieldOf[item] = field
		}
		rows.Close()
	}
	cache := map[string]map[string]readings.Config{}
	var plausIDs []string
	plausStep, plausHidden := map[string]*TaskStep{}, map[string]bool{}
	for _, s := range steps {
		if s.MeasureFieldID == "" {
			s.MeasureFieldID = fieldOf[s.TemplateItemID]
		}
		if s.MeasureFieldID == "" {
			continue
		}
		if s.MeasureInfraID == "" {
			s.MeasureInfraID = s.StationInfraID
			if s.MeasureInfraID == "" {
				s.MeasureInfraID = taskInfra
			}
		}
		if s.MeasureInfraID == "" {
			s.MeasureFieldID = ""
			continue
		}
		m := cache[s.MeasureInfraID]
		if m == nil {
			cfgs, err := readings.Configs(ctx, q, s.MeasureInfraID, true)
			if err != nil {
				return err
			}
			m = map[string]readings.Config{}
			for _, c := range cfgs {
				m[c.FieldID] = c
			}
			cache[s.MeasureInfraID] = m
		}
		c, ok := m[s.MeasureFieldID]
		if !ok {
			continue
		}
		s.MeasureKind, s.Options = c.Kind, c.Choices()
		s.ItemType, s.Unit, s.MinValue, s.MaxValue = c.StepType(), c.Unit, c.Min, c.Max
		if s.Description == "" {
			s.Description = c.CycleLabel()
		}
		// Beschreibung/Info des Messwerts als Hinweis zur Messung (nur Anzeige, nicht gespeichert)
		if c.Description != "" && !strings.Contains(s.Description, c.Description) {
			s.Description = strings.TrimSpace(s.Description + "\n" + c.Description)
		}
		stepRow := ""
		if uuidRe.MatchString(s.ID) {
			stepRow = s.ID
			plausIDs = append(plausIDs, s.ID)
			plausStep[s.ID] = s
		}
		if prevHidden(ctx, s.MeasureInfraID, s.StationInfraID != "") {
			plausHidden[s.ID] = true // der Text nennt den Vorwert
			continue
		}
		last, err := readings.Last(ctx, q, s.MeasureInfraID, s.MeasureFieldID, stepRow)
		if err != nil {
			return err
		}
		if last != nil {
			at := last.MeasuredAt
			s.PrevValue, s.PrevAt, s.PrevBy = last.Value, &at, last.ByName
			if last.Num != nil {
				s.PrevValue = readings.Format(*last.Num)
			}
		}
	}
	return decoratePlausibility(ctx, q, plausIDs, plausStep, plausHidden)
}

// decoratePlausibility trägt das Ergebnis der Plausibilitätsprüfung an die gespeicherten Messpunkte ein.
// hidden: der Text nennt den Vorwert – wer ihn nicht sehen darf, bekommt nur das Kennzeichen.
func decoratePlausibility(ctx context.Context, q readings.Querier, ids []string, steps map[string]*TaskStep, hidden map[string]bool) error {
	if len(ids) == 0 {
		return nil
	}
	rows, err := q.Query(ctx, `SELECT step_id::text, plaus_state, plaus_text FROM asset_readings
		WHERE step_id = ANY($1::uuid[]) AND voided_at IS NULL AND plaus_state <> ''`, ids)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, state, text string
		if err := rows.Scan(&id, &state, &text); err != nil {
			return err
		}
		s := steps[id]
		if s == nil {
			continue
		}
		if hidden[id] {
			text = ""
		}
		s.Implausible, s.PlausUnchecked, s.PlausText = state == readings.PlausBad, state == readings.PlausUnchecked, text
	}
	return rows.Err()
}

// ── Nach dem Speichern eines Werts ───────────────────────────

var (
	readingHooksMu sync.RWMutex
	readingHooks   []func(ctx context.Context, readingID, actorID string)
)

// OnReading meldet eine Funktion an, die nach dem Speichern eines Anlagenwerts am Auftrag läuft
// (automatisches Ticket, Zählerpläne).
func OnReading(fn func(ctx context.Context, readingID, actorID string)) {
	readingHooksMu.Lock()
	defer readingHooksMu.Unlock()
	readingHooks = append(readingHooks, fn)
}

// ReadingSaved: Folgen eines gespeicherten Anlagenwerts – erst nach dem Commit aufrufen (SaveStepTx meldet die
// Kennung in TaskStep.ReadingID; saveStepWith ruft selbst auf).
func ReadingSaved(ctx context.Context, readingID, actorID string) {
	if readingID == "" {
		return
	}
	readingHooksMu.RLock()
	hooks := append([]func(context.Context, string, string){}, readingHooks...)
	readingHooksMu.RUnlock()
	ctx = context.WithoutCancel(ctx)
	for _, h := range hooks {
		func() {
			defer func() {
				if rec := recover(); rec != nil {
					log.Error().Interface("panic", rec).Str("bereich", "wartung").Msg("hook nach anlagenwert abgebrochen")
				}
			}()
			h(ctx, readingID, actorID)
		}()
	}
}
