package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/assignees"
	"pdh/internal/core/duedate"
	"pdh/internal/core/readings"
	"pdh/internal/modules/maintenance"
)

// Wartungsaufträge über den KI-Zugang: anlegen, ändern, Checkliste ausfüllen, Maßnahme, abschließen
// (Entwurf 2026-12-28-ki-zugang-wartung-material-zeiten-design.md). Eigene Werkzeuge statt work_…, damit eine
// in Claude erteilte Freigabe nicht ungefragt auch für Wartungen gilt. Aufträge aus einer Prüfpflicht bereitet
// die KI nur vor – das Ergebnis ist ein Nachweis, den ein Mensch im PDH abschließt.

const mcpMaintStepsMax = 50

func mcpViewsMaint(h *Handler, r *http.Request) bool {
	return h.maint != nil && h.appSees(r, "maintenance")
}

func (h *Handler) mcpMaintOpen(r *http.Request, a mcpArgs) (id string, p appWorkPerms, err error) {
	if h.maint == nil {
		return "", p, errors.New("Die Wartung ist nicht verfügbar.")
	}
	return h.mcpOpenKind(r, a, "maintenance")
}

// ── Lesen: Zusatz zu get_record ─────────────────────────────

// mcpMaintStep: ein Checklistenpunkt für die KI.
type mcpMaintStep struct {
	ID          string   `json:"id"`
	List        string   `json:"list,omitempty"`
	Label       string   `json:"label"`
	Description string   `json:"description,omitempty"`
	Type        string   `json:"type"`
	Required    bool     `json:"required"`
	Unit        string   `json:"unit,omitempty"`
	Min         *float64 `json:"min,omitempty"`
	Max         *float64 `json:"max,omitempty"`
	Target      *float64 `json:"target,omitempty"`
	Options     []string `json:"options,omitempty"`
	Prev        string   `json:"previous,omitempty"`
	Counter     bool     `json:"counter,omitempty"`
	Value       string   `json:"value,omitempty"`
	Done        bool     `json:"done"`
	Version     int      `json:"version"`
}

// mcpMaintDetail: Checkliste, reserviertes Material, Prüfpflicht und „stand“ – nur bei eingeschaltetem
// Bereich und mit dem Recht des KI-Zugangs. Leer = get_record bleibt wie bisher.
func (h *Handler) mcpMaintDetail(r *http.Request, id string) string {
	ctx := r.Context()
	if h.maint == nil || !h.hasPerm(r, permMCPMaint) || !h.mcpAreaOn(ctx, mcpAreaMaint) {
		return ""
	}
	p, err := h.workCan(r, "maintenance", id)
	if err != nil || p.Access != appWorkOK {
		return ""
	}
	steps, err := h.maint.Steps(h.stepContext(r), id)
	if err != nil {
		componentLog("mcp").Error().Err(err).Str("id", id).Msg("checkliste lesen")
		return "\nDie Checkliste konnte nicht gelesen werden – nichts ausfüllen, später erneut lesen."
	}
	maintNeutralSteps(steps, h.constructionSight(r), constructionNeutralName)
	list := []mcpMaintStep{}
	for _, s := range steps {
		list = append(list, mcpMaintStep{ID: s.ID, List: s.GroupName(), Label: s.Label, Description: s.Description, Type: s.ItemType,
			Required: s.Required, Unit: s.Unit, Min: s.MinValue, Max: s.MaxValue, Target: s.TargetValue, Options: s.Options, Prev: s.PrevValue,
			Counter: s.MeasureKind == readings.KindCounter, Value: s.Value, Done: s.Done, Version: s.Version})
	}
	out := map[string]any{"checklist": list}
	parts, err := h.mcpReservedParts(ctx, "maintenance", id)
	if err != nil {
		return "\nDas reservierte Material konnte nicht gelesen werden – später erneut lesen."
	}
	if len(parts) > 0 {
		out["reserved_parts"] = mcpReservedText(parts)
	}
	ob, err := h.completionObligationOf(ctx, id)
	if err != nil {
		return "\nDie Prüfpflicht konnte nicht gelesen werden – später erneut lesen."
	}
	out["inspection_duty"] = ob != nil
	if ob != nil {
		out["inspection_note"] = "Auftrag aus einer Prüfpflicht: nur vorbereiten (maint_steps, maint_action). Abschließen kann ihn nur die Person im PDH."
	}
	stand, err := h.mcpWorkStand(ctx, "maintenance", id)
	if err != nil {
		return ""
	}
	out["stand"] = stand
	b, err := json.Marshal(out)
	if err != nil {
		return ""
	}
	return "\n" + string(b)
}

// ── Anlegen ─────────────────────────────────────────────────

func (h *Handler) mcpMaintCreate(r *http.Request, raw json.RawMessage) (string, error) {
	a, err := mcpParseArgs(raw)
	if err != nil {
		return "", err
	}
	ctx, u := r.Context(), getUser(r)
	asset := strings.ToLower(a.Str("asset_id"))
	if asset == "" {
		return "", errors.New("Bitte die Anlage angeben (asset_id aus search).")
	}
	if u.Role.Base() == "viewer" {
		return "", errors.New("Keine Berechtigung: Als Betrachter kann nichts geändert werden.")
	}
	if err := h.mcpWorkAsset(r, "maintenance", asset); err != nil {
		return "", err
	}
	if !h.hasPermRec(r, "maintenance.edit", "infrastructure", asset) {
		return "", errors.New("Anlage nicht gefunden oder keine Berechtigung.")
	}
	title, err := mcpWorkText(a.Str("title"), mcpWorkTitleMax, "Titel")
	if err != nil {
		return "", err
	}
	if title == "" {
		return "", errors.New("Bitte einen Titel angeben.")
	}
	desc, err := mcpWorkText(a.Str("description"), appTextMax, "Beschreibung")
	if err != nil {
		return "", err
	}
	in := &maintenance.CreateTaskInput{Title: title, Description: desc, InfrastructureID: asset}
	if v := a.Str("priority"); v != "" {
		if v, err = mcpWorkPrio(v); err != nil {
			return "", err
		}
		in.Priority = maintenance.Priority(v)
	}
	due, err := mcpWorkDue(a.Str("due_date"))
	if err != nil {
		return "", errors.New("Bitte die Fälligkeit als JJJJ-MM-TT angeben (due_date).")
	}
	in.DueDate = due.Format("2006-01-02")
	people, err := h.mcpWorkPeople(ctx, a.StrList("assignees"))
	if err != nil {
		return "", err
	}
	in.Assignees = people
	if err := h.maint.CheckDue(ctx, in, duedate.Answer{Keep: a.Bool("confirm_due")}); err != nil {
		return "", mcpFreeDay(err)
	}
	need, err := h.constructionNeedFor(ctx, asset, people) // Anlage im Bau: nur Projektmitglieder
	if err != nil {
		componentLog("mcp").Error().Err(err).Msg("anlage im bau: zuweisung prüfen")
		return "", errors.New(msgConstructionLocked)
	}
	if len(need.ids) > 0 { // die Transaktion hält die Mitgliedschaften fest, bis angelegt ist
		lock, err := h.db.Begin(ctx)
		if err != nil {
			return "", errors.New(h.errText(r, err))
		}
		defer func() { _ = lock.Rollback(context.WithoutCancel(ctx)) }()
		if err := need.denied(ctx, lock); err != nil {
			return "", err
		}
	}
	t, err := h.maint.CreateTask(ctx, in, u.ID)
	if err != nil {
		return "", errors.New(h.errText(r, err))
	}
	h.mcpWorkHistory(r, "maintenance", t.ID, "Angelegt")
	return h.mcpWorkResult(ctx, "maintenance", t.ID, "Wartungsauftrag angelegt, fällig am "+t.DueDate.In(time.Local).Format("02.01.2006")+".")
}

// ── Ändern ──────────────────────────────────────────────────

// mcpMaintHistory: Feld mit altem und neuem Wert, in der Transaktion der Änderung.
func mcpMaintHistory(ctx context.Context, tx pgx.Tx, id, field, old, new, msg, uid string) error {
	_, err := tx.Exec(ctx, `INSERT INTO record_history (ref_type, ref_id, action, field_name, old_value, new_value, message, created_by)
		VALUES ('maintenance_task', $1::uuid, 'work', $2, $3, $4, $5, $6::uuid)`, id, field, old, new, msg, uid)
	return err
}

func (h *Handler) mcpMaintUpdate(r *http.Request, raw json.RawMessage) (string, error) {
	const kind = "maintenance"
	a, err := mcpParseArgs(raw)
	if err != nil {
		return "", err
	}
	id, p, err := h.mcpMaintOpen(r, a)
	if err != nil {
		return "", err
	}
	mu := mcpWorkLock(kind, id)
	mu.Lock()
	defer mu.Unlock()
	board := workMoveLock(kind, id)
	board.Lock()
	defer board.Unlock()
	ctx, u := r.Context(), getUser(r)
	closed := errors.New("Der Auftrag ist abgeschlossen oder archiviert. Nichts geändert.")
	if p.Closed || h.recordArchived(ctx, mcpScopeRef(kind), id) {
		return "", closed
	}
	if !h.mcpWorkMayEdit(r, kind, id) {
		return "", errors.New("Keine Berechtigung, diesen Auftrag zu bearbeiten.")
	}
	if err := h.mcpCheckStand(ctx, a, kind, id); err != nil {
		return "", err
	}
	if !a.Has("due_date") && !a.Has("assignees") && !a.Has("priority") {
		return "", errors.New("Keine Änderung angegeben (due_date, assignees, priority).")
	}
	prio := ""
	if a.Has("priority") {
		if prio, err = mcpWorkPrio(a.Str("priority")); err != nil {
			return "", err
		}
	}
	var people []string
	if a.Has("assignees") {
		if people, err = h.mcpWorkPeople(ctx, a.StrList("assignees")); err != nil {
			return "", err
		}
	}
	var due *time.Time
	var check duedate.HandResult
	if a.Has("due_date") {
		if due, err = mcpWorkDue(a.Str("due_date")); err != nil {
			return "", err
		}
		if check, err = duedate.Hand(ctx, h.db, duedate.HandInput{RefType: duedate.Maintenance, ID: id, Day: *due, People: people},
			duedate.Answer{Keep: a.Bool("confirm_due")}); err != nil {
			return "", mcpFreeDay(err)
		}
	}
	// vor der Transaktion lesen; hat sich der Auftrag dazwischen geändert, passt sein „stand“ nicht mehr
	need, err := h.mcpWorkMembers(ctx, kind, id, "", a.Has("assignees"), people, false, "")
	if err != nil {
		return "", err
	}
	tx, current, err := h.mcpWorkBegin(r, a, kind, id)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if closedStatus[current] {
		return "", closed
	}
	if err := need.denied(ctx, tx); err != nil {
		return "", err
	}
	fail := func(err error) (string, error) { return "", errors.New(h.errText(r, err) + " Nichts geändert.") }
	var oldDue, oldPrio string
	if err := tx.QueryRow(ctx, `SELECT pdh_local_day(due_date)::text, priority::text FROM maintenance_tasks WHERE id = $1::uuid`, id).
		Scan(&oldDue, &oldPrio); err != nil {
		return fail(err)
	}
	var done []string
	if due != nil {
		done = append(done, "Fälligkeit")
		if !check.Same() {
			if _, err := tx.Exec(ctx, `UPDATE maintenance_tasks SET due_date = $2, updated_at = NOW() WHERE id = $1::uuid`, id, *due); err != nil {
				return fail(err)
			}
			if err := mcpMaintHistory(ctx, tx, id, "due_date", oldDue, due.Format("2006-01-02"), "Fälligkeit geändert "+mcpVia(r), u.ID); err != nil {
				return fail(err)
			}
		}
		if check.Changed {
			if err := h.maint.Repo().AfterDueChangeTx(ctx, tx, id); err != nil {
				return fail(err)
			}
		}
		if err := duedate.Remember(ctx, tx, duedate.Maintenance, id, check, u.ID); err != nil {
			return fail(err)
		}
	}
	if prio != "" {
		done = append(done, "Priorität")
		if prio != oldPrio {
			if _, err := tx.Exec(ctx, `UPDATE maintenance_tasks SET priority = $2::maintenance_priority, updated_at = NOW() WHERE id = $1::uuid`, id, prio); err != nil {
				return fail(err)
			}
			if err := mcpMaintHistory(ctx, tx, id, "priority", oldPrio, prio, "Priorität geändert "+mcpVia(r), u.ID); err != nil {
				return fail(err)
			}
		}
	}
	var change assignees.Change
	if a.Has("assignees") {
		done = append(done, "Zuständige")
		if change, err = assignees.Set(ctx, tx, assignees.Maintenance, id, people, u.ID); err != nil {
			return fail(err)
		}
		if change.Changed() { // von Hand besetzt: der Wartungsplan überschreibt die Zuständigen nicht mehr
			if _, err := tx.Exec(ctx, `UPDATE maintenance_tasks SET staff_manual = true, updated_at = NOW() WHERE id = $1::uuid`, id); err != nil {
				return fail(err)
			}
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fail(err)
	}
	if a.Has("assignees") {
		assignees.Notify(ctx, assignees.Maintenance, id, change, u.ID)
	}
	h.mcpWorkHistory(r, kind, id, "Geändert: "+strings.Join(done, ", "))
	return h.mcpWorkResult(ctx, kind, id, "Geändert: "+strings.Join(done, ", ")+".")
}

// ── Checkliste ──────────────────────────────────────────────

type mcpStepInput struct {
	ID      string `json:"id"`
	Value   any    `json:"value"`
	Done    *bool  `json:"done"`
	Version *int   `json:"version"`
	Note    string `json:"note"`
	Confirm bool   `json:"confirm_unusual"`
	Clear   bool   `json:"clear"`
}

// text: der Wert. Nur Text oder Zahl; ein leerer Text ist keiner – geleert wird nur ausdrücklich (clear).
func (s mcpStepInput) text() (string, error) {
	switch v := s.Value.(type) {
	case nil:
		return "", nil
	case string:
		if t := strings.TrimSpace(v); t != "" {
			return t, nil
		}
		return "", errors.New("leerer Wert – zum Leeren clear=true statt value angeben, nur wenn die Person das will")
	case float64:
		return strings.Replace(strconv.FormatFloat(v, 'f', -1, 64), ".", ",", 1), nil // ungerundet
	}
	return "", errors.New("value muss Text oder eine Zahl sein")
}

// mcpMaintSteps: bis zu 50 Punkte in einer Transaktion – passt einer nicht, wird keiner gespeichert.
func (h *Handler) mcpMaintSteps(r *http.Request, raw json.RawMessage) (string, error) {
	const kind = "maintenance"
	a, err := mcpParseArgs(raw)
	if err != nil {
		return "", err
	}
	id, p, err := h.mcpMaintOpen(r, a)
	if err != nil {
		return "", err
	}
	mu := mcpWorkLock(kind, id)
	mu.Lock()
	defer mu.Unlock()
	ctx, u := h.stepContext(r), getUser(r)
	closed := errors.New("Der Auftrag ist abgeschlossen oder archiviert. Nichts gespeichert.")
	if p.Closed || h.recordArchived(ctx, mcpScopeRef(kind), id) {
		return "", closed
	}
	if !p.Step {
		return "", errors.New("Keine Berechtigung, die Checkliste dieses Auftrags auszufüllen.")
	}
	var in []mcpStepInput
	if err := json.Unmarshal(a.Raw("steps"), &in); err != nil || len(in) == 0 {
		return "", errors.New("Bitte die Punkte als Liste angeben (steps: id, value oder done, version). Nichts gespeichert.")
	}
	if len(in) > mcpMaintStepsMax {
		return "", fmt.Errorf("Höchstens %d Punkte je Aufruf. Nichts gespeichert.", mcpMaintStepsMax)
	}
	steps, err := h.maint.Steps(ctx, id)
	if err != nil {
		return "", errors.New(h.errText(r, err) + " Nichts gespeichert.")
	}
	byID := map[string]*maintenance.TaskStep{}
	for _, s := range steps {
		byID[strings.ToLower(s.ID)] = s
	}
	cs := h.constructionSight(r)
	var bad []string
	seen := map[string]bool{}
	for i := range in {
		key := strings.ToLower(strings.TrimSpace(in[i].ID))
		s := byID[key]
		no := func(name, why string) { bad = append(bad, fmt.Sprintf("%d. %s: %s", i+1, name, why)) }
		switch {
		case s == nil || s.StationInfraID != "" && cs.Locked(s.StationInfraID):
			no("Punkt", "nicht gefunden – die Kennung aus get_record verwenden")
			continue
		case seen[key]:
			no(s.Label, "doppelt angegeben")
			continue
		}
		seen[key] = true
		_, valErr := in[i].text()
		switch {
		case s.ItemType == "checkbox" && in[i].Done == nil:
			no(s.Label, "Punkt zum Abhaken – done=true oder done=false angeben")
		case s.ItemType == "checkbox" && (in[i].Value != nil || in[i].Clear):
			no(s.Label, "Punkt zum Abhaken – nimmt keinen Wert (value und clear weglassen)")
		case in[i].Value != nil && in[i].Clear:
			no(s.Label, "entweder value oder clear angeben")
		case valErr != nil:
			no(s.Label, valErr.Error())
		case s.ItemType != "checkbox" && in[i].Value == nil && !in[i].Clear:
			no(s.Label, "braucht einen Wert (value) – die Person fragen, nicht nur abhaken")
		case (s.Done || s.Value != "") && in[i].Version == nil:
			no(s.Label, "ist schon ausgefüllt – zum Ändern die version aus get_record mitgeben")
		case in[i].Confirm && strings.TrimSpace(in[i].Note) == "":
			no(s.Label, "ein ungewöhnlicher Wert braucht den Grund der Person (note)")
		}
	}
	if len(bad) > 0 {
		return "", mcpStepErrors(bad)
	}

	tx, err := h.db.Begin(ctx)
	if err != nil {
		return "", errors.New(h.errText(r, err))
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if err := maintenance.LockTask(ctx, tx, id); err != nil {
		return "", errors.New(h.errText(r, err))
	}
	var status string
	if err := tx.QueryRow(ctx, `SELECT status::text FROM maintenance_tasks WHERE id = $1::uuid FOR UPDATE`, id).Scan(&status); err != nil {
		return "", errors.New(h.errText(r, err))
	}
	if closedStatus[status] {
		return "", closed
	}
	var saved []*maintenance.TaskStep
	same := map[*maintenance.TaskStep]bool{} // stand schon so da, nichts geschrieben
	for i, s := range in {
		old := byID[strings.ToLower(strings.TrimSpace(s.ID))]
		if s.Clear && old.Value == "" {
			saved, same[old] = append(saved, old), true
			continue
		}
		value, _ := s.text() // oben geprüft
		save := maintenance.StepSave{TaskID: id, StepRef: strings.TrimSpace(s.ID), Value: value, Done: s.Done != nil && *s.Done, UserID: u.ID,
			Version: s.Version, Note: strings.TrimSpace(s.Note), ConfirmRise: s.Confirm, ConfirmPlausible: s.Confirm, Strict: true}
		if maintenance.IsPreviewRef(save.StepRef) {
			save.Version = nil // noch nie gespeichert: Strict lehnt einen inzwischen fremden Wert ab
		}
		var step *maintenance.TaskStep
		// eigener Sicherungspunkt je Punkt: so nennt die Antwort alle Fehler auf einmal
		err := pgx.BeginFunc(ctx, tx, func(sp pgx.Tx) error {
			var err error
			if step, err = h.maint.Repo().SaveStepTx(ctx, sp, save); err != nil {
				return err
			}
			if old.Value == "" && !old.Done || step.Version == old.Version {
				return nil
			}
			return mcpMaintHistory(ctx, sp, id, historyField(old.Label), old.Value, step.Value, "Checklistenpunkt geändert "+mcpVia(r), u.ID)
		})
		if err != nil {
			bad = append(bad, fmt.Sprintf("%d. %s: %s", i+1, old.Label, h.mcpStepErr(r, err)))
			continue
		}
		// SaveStepTx schreibt denselben Wert nicht noch einmal
		same[step] = step.Version == old.Version && step.Value == old.Value && step.Done == old.Done
		saved = append(saved, step)
	}
	if len(bad) > 0 {
		return "", mcpStepErrors(bad)
	}
	if err := tx.Commit(ctx); err != nil {
		return "", errors.New(h.errText(r, err) + " Nichts gespeichert.")
	}
	var out []map[string]any
	changed := 0
	for _, s := range saved {
		maintenance.ReadingSaved(ctx, s.ReadingID, u.ID)
		m := map[string]any{"id": s.ID, "label": s.Label, "value": s.Value, "done": s.Done, "version": s.Version}
		if s.InRange != nil && !*s.InRange {
			m["out_of_range"] = true
		}
		if same[s] {
			m["unchanged"] = true
		} else {
			changed++
		}
		out = append(out, m)
	}
	points := func(n int) string {
		if n == 1 {
			return "1 Punkt"
		}
		return fmt.Sprintf("%d Punkte", n)
	}
	text := "Nichts gespeichert – die Angaben standen schon so in der Checkliste."
	if changed > 0 {
		h.mcpWorkHistory(r, kind, id, "Checkliste ausgefüllt ("+points(changed)+")")
		text = points(changed) + " gespeichert."
		if n := len(saved) - changed; n > 0 {
			text += " " + points(n) + " unverändert."
		}
	}
	extra := map[string]any{"steps": out}
	if missing, err := h.maint.Repo().MissingRequired(ctx, id); err == nil {
		extra["required_open"] = missing
	}
	return h.mcpWorkResultWith(ctx, kind, id, text, extra)
}

func historyField(label string) string {
	if r := []rune(label); len(r) > 100 {
		return string(r[:100])
	}
	return label
}

func mcpStepErrors(bad []string) error {
	return &mcpDetailError{msg: fmt.Sprintf("Die Checkliste passt nicht (%d Punkte) – kein Punkt wurde gespeichert.", len(bad)), detail: strings.Join(bad, "\n")}
}

// mcpStepErr: warum ein Punkt nicht gespeichert wurde, mit dem nächsten Schritt für die KI.
func (h *Handler) mcpStepErr(r *http.Request, err error) string {
	var conflict *maintenance.StepConflict
	var lower *readings.LowerError
	var rise *readings.RiseError
	switch {
	case errors.As(err, &conflict):
		return stepConflictText("de", conflict) + " Mit get_record neu lesen und die Person fragen."
	case errors.As(err, &lower):
		return lower.Msg + " Einen getauschten oder zurückgesetzten Zähler trägt die Person im PDH ein."
	case errors.As(err, &rise):
		return rise.Msg + " Die Person fragen, ob der Wert stimmt, und dann mit confirm_unusual=true und dem Grund (note) senden."
	case errors.Is(err, maintenance.ErrStepNotFound), errors.Is(err, maintenance.ErrStepGone):
		return "Punkt gibt es nicht mehr – mit get_record neu lesen"
	}
	return h.closeErrText(r, err)
}

// ── Maßnahme und Abschluss ──────────────────────────────────

func (h *Handler) mcpMaintAction(r *http.Request, raw json.RawMessage) (string, error) {
	const kind = "maintenance"
	a, err := mcpParseArgs(raw)
	if err != nil {
		return "", err
	}
	id, p, err := h.mcpMaintOpen(r, a)
	if err != nil {
		return "", err
	}
	ctx := r.Context()
	if p.Closed || h.recordArchived(ctx, mcpScopeRef(kind), id) || !h.mcpWorkMayEdit(r, kind, id) {
		return "", errors.New("Keine Berechtigung, hier eine Maßnahme einzutragen (oder der Auftrag ist abgeschlossen).")
	}
	text, err := mcpWorkText(a.Str("text"), appTextMax, "Maßnahme")
	if err != nil {
		return "", err
	}
	if text == "" {
		return "", errors.New("Bitte die Maßnahme angeben (text).")
	}
	if _, err := h.maint.AddAction(ctx, id, text, getUser(r).ID); err != nil {
		return "", errors.New(h.errText(r, err))
	}
	h.mcpWorkHistory(r, kind, id, "Maßnahme eingetragen")
	return h.mcpWorkResult(ctx, kind, id, "Maßnahme eingetragen.")
}

func (h *Handler) mcpMaintFinish(r *http.Request, raw json.RawMessage) (string, error) {
	const kind = "maintenance"
	a, err := mcpParseArgs(raw)
	if err != nil {
		return "", err
	}
	id, p, err := h.mcpMaintOpen(r, a)
	if err != nil {
		return "", err
	}
	ob, err := h.completionObligationOf(r.Context(), id)
	if err != nil {
		componentLog("mcp").Error().Err(err).Str("id", id).Msg("prüfpflicht lesen")
		return "", errors.New("Die Prüfpflicht konnte nicht gelesen werden – bitte später erneut versuchen. Nichts geändert.")
	}
	if ob != nil {
		return "", errors.New("Dieser Auftrag kommt aus einer Prüfpflicht – der Abschluss ist ein Prüfnachweis. Die Person schließt ihn selbst im PDH ab: " +
			workKinds[kind].Detail + id + " – Checkliste und Maßnahmen kannst du vorbereiten. Nichts geändert.")
	}
	return h.mcpFinish(r, a, kind, id, p)
}

func init() {
	str := func(d string) map[string]any { return map[string]any{"type": "string", "description": d} }
	boolean := func(d string) map[string]any { return map[string]any{"type": "boolean", "description": d} }
	people := map[string]any{"type": "array", "items": map[string]any{"type": "string"},
		"description": "IDs der Zuständigen aus work_options; die erste ist hauptzuständig. Ersetzt die bisherigen."}
	id := str("ID (UUID) des Wartungsauftrags")
	stand := str("„stand“ aus get_record bzw. aus der letzten Antwort eines maint_-Werkzeugs")
	prio := str("low, medium, high oder critical")
	write := func(name, desc string, props map[string]any, req []string, run func(*Handler, *http.Request, json.RawMessage) (string, error)) {
		mcpRegister(mcpTool{Name: name, Description: desc, Schema: map[string]any{"type": "object", "properties": props, "required": req},
			Write: true, WritePerm: permMCPMaint, Area: mcpAreaMaint, Needs: mcpViewsMaint, Run: run})
	}
	write("maint_create", "Wartungsauftrag an einer Anlage anlegen.", map[string]any{
		"asset_id": str("ID der Anlage aus search"), "title": str("Titel"), "due_date": str("Fälligkeit JJJJ-MM-TT"),
		"description": str("Beschreibung"), "priority": prio, "assignees": people, "confirm_due": mcpConfirmDue},
		[]string{"asset_id", "title", "due_date"}, (*Handler).mcpMaintCreate)
	write("maint_update", "Fälligkeit, Zuständige oder Priorität eines offenen Wartungsauftrags ändern.", map[string]any{
		"id": id, "stand": stand, "due_date": str("JJJJ-MM-TT"), "confirm_due": mcpConfirmDue, "assignees": people, "priority": prio},
		[]string{"id", "stand"}, (*Handler).mcpMaintUpdate)
	write("maint_steps", "Punkte der Checkliste ausfüllen (Kennungen und version aus get_record). Es werden alle gespeichert oder keiner. "+
		"Die offenen Punkte der Person vorlesen; nur eintragen, was sie sagt. „Alles in Ordnung“ gilt nur für Punkte zum Abhaken, nie für Messwerte.",
		map[string]any{"id": id, "steps": map[string]any{"type": "array", "maxItems": mcpMaintStepsMax, "items": map[string]any{"type": "object",
			"properties": map[string]any{"id": str("Kennung des Punkts"), "value": str("Wert bei Zahl, Text oder Auswahl"),
				"clear":           boolean("Wert löschen (statt value, mit version) – nur, wenn die Person das ausdrücklich will"),
				"done":            boolean("nur bei Punkten zum Abhaken"),
				"version":         map[string]any{"type": "integer", "description": "Version aus get_record; Pflicht bei schon ausgefüllten Punkten"},
				"note":            str("Bemerkung bzw. Grund bei einem ungewöhnlichen Wert"),
				"confirm_unusual": boolean("ungewöhnlichen Wert speichern – nur, wenn die Person ihn bestätigt und den Grund genannt hat")},
			"required": []string{"id"}}}},
		[]string{"id", "steps"}, (*Handler).mcpMaintSteps)
	write("maint_action", "Maßnahme (was gemacht wurde) an einem offenen Wartungsauftrag eintragen.",
		map[string]any{"id": id, "text": str("Maßnahme")}, []string{"id", "text"}, (*Handler).mcpMaintAction)
	write("maint_finish", "Wartungsauftrag abschließen wie der Assistent im PDH. Nicht bei Aufträgen aus einer Prüfpflicht – die schließt die Person im PDH ab. "+
		"Der Abschluss gilt sofort; die Arbeitszeit wird nur vorgeschlagen, die Person bestätigt sie im PDH – das immer dazusagen. Fehlende Angaben bei der Person erfragen, nie erfinden. Nur bei closed=true ist der Auftrag abgeschlossen; warning immer weitergeben.",
		map[string]any{"id": id, "stand": stand, "comment": str("was gemacht wurde"),
			"no_parts": mcpNoPartsArg,
			"minutes":  mcpMinutesArg, "start": mcpStartArg, "colleagues": mcpColleaguesArg},
		[]string{"id", "stand", "comment"}, (*Handler).mcpMaintFinish)
}
