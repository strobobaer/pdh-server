package web

// Freie Einträge im Schichtplan (Migration 352): Personen ohne Benutzerkonto und externe Firmen,
// je Tag in einer Schicht oder einem Sonderdienst. Sie zählen zur Mindestbesetzung.
//
// Anlegen, entfernen, verschieben und kopieren mit shifts.edit in der Abteilung des Eintrags;
// ohne Abteilung (für alle) nur mit dem Recht überall. Gelöscht wird nur gezielt über die Kennung –
// Filter und das Speichern der Benutzer eines Feldes lassen die Einträge stehen.

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	plannerExtName  = 80
	plannerExtPhone = 40
)

// firstPhone: eine Nummer für Anzeigen mit nur einer Zeile (Widget).
func firstPhone(mobile, landline string) string {
	if mobile != "" {
		return mobile
	}
	return landline
}

// plannerExternal: Angaben für das Auswahlfenster.
type plannerExternal struct {
	ID       string `json:"id"`
	Date     string `json:"date"`
	Kind     string `json:"kind"` // shift | duty
	Row      string `json:"row"`
	Name     string `json:"name"`
	Phone    string `json:"phone"`    // Mobil
	Landline string `json:"landline"` // Festnetz mit Durchwahl
	CanEdit  bool   `json:"canEdit"`
}

// plannerExtKnown: früher eingetragen (Vorschlagsliste).
type plannerExtKnown struct {
	Name     string `json:"name"`
	Phone    string `json:"phone"`
	Landline string `json:"landline"`
}

// canEditExternal: shifts.edit in der Abteilung des Eintrags ("" = für alle → Recht überall)
// und der Eintrag ist für die Person im Schichtplan sichtbar.
func (h *Handler) canEditExternal(r *http.Request, dept string) bool {
	u := getUser(r)
	if u == nil || u.ID == "" || !h.canShiftPlan(r) {
		return false
	}
	if h.rbac == nil {
		return true
	}
	if dept == "" {
		all, _ := h.rbac.Scope(u.ID, string(u.Role), "shifts.edit")
		return all
	}
	return h.hasPermIn(r, "shifts.edit", []string{dept}) &&
		h.rbac.HasPermissionInDepartment(u.ID, string(u.Role), shiftPDFPerm, []string{dept})
}

// fillExternalWeek: freie Einträge in die Felder der Woche legen.
func (h *Handler) fillExternalWeek(r *http.Request, d *PlannerData, start time.Time) {
	if h.db == nil || (d.restrict && len(d.allowed) == 0) {
		return
	}
	ctx := r.Context()
	rows, err := h.db.Query(ctx, `SELECT id::text, date::text, COALESCE(shift_id::text, ''), COALESCE(duty_type_id::text, ''),
			name, phone, phone_landline, COALESCE(department_id::text, '')
		FROM plan_externals WHERE date BETWEEN $1 AND $2 ORDER BY lower(name), created_at`, start, start.AddDate(0, 0, 6))
	if err != nil {
		componentLog("planer").Warn().Err(err).Msg("externe eintraege laden")
		d.Error = friendlyDBError(err)
		return
	}
	defer rows.Close()
	shiftIdx, dutyIdx := map[string]int{}, map[string]int{}
	for i, row := range d.Rows {
		shiftIdx[row.Shift.ID] = i
	}
	for i, row := range d.DutyRows {
		dutyIdx[row.Type.ID] = i
	}
	canEdit := map[string]bool{}
	for rows.Next() {
		var id, date, shift, duty, name, phone, landline, dept string
		if err := rows.Scan(&id, &date, &shift, &duty, &name, &phone, &landline, &dept); err != nil {
			componentLog("planer").Warn().Err(err).Msg("externe eintraege laden")
			d.Error = friendlyDBError(err)
			return
		}
		if d.restrict && dept != "" && !d.allowed[dept] {
			continue
		}
		col := int(mustDate(date).Sub(start).Hours()/24 + 0.5)
		if col < 0 || col > 6 {
			continue
		}
		edit, known := canEdit[dept]
		if !known && !d.publicView {
			edit = h.canEditExternal(r, dept)
			canEdit[dept] = edit
		}
		p := plannerPerson{ID: id, Name: name, Short: nameInitials(name), Phone: firstPhone(phone, landline), Mobile: phone, Landline: landline, External: true, CanEdit: edit}
		kind, rowID := "shift", shift
		if i, ok := shiftIdx[shift]; ok {
			if d.publicView {
				p.Phone, p.Mobile, p.Landline = "", "", ""
			}
			c := &d.Rows[i].Cells[col]
			c.People = append(c.People, p)
			c.Under = d.Rows[i].Shift.MinStaff > 0 && len(c.People) < d.Rows[i].Shift.MinStaff
		} else if i, ok := dutyIdx[duty]; ok {
			kind, rowID = "duty", duty
			if d.publicView && !d.DutyRows[i].Type.ShowPhone {
				p.Phone, p.Mobile, p.Landline = "", "", ""
			}
			c := &d.DutyRows[i].Cells[col]
			c.People = append(c.People, p)
			c.Under = d.DutyRows[i].Type.MinStaff > 0 && len(c.People) < d.DutyRows[i].Type.MinStaff
		} else {
			continue
		}
		if !d.publicView {
			d.Externals = append(d.Externals, plannerExternal{ID: id, Date: date, Kind: kind, Row: rowID, Name: name, Phone: p.Mobile, Landline: p.Landline, CanEdit: edit})
		}
	}
	if err := rows.Err(); err != nil {
		componentLog("planer").Warn().Err(err).Msg("externe eintraege laden")
		d.Error = friendlyDBError(err)
	}
}

// plannerExternalChoices: Abteilungen und früher eingetragene Namen für das Auswahlfenster.
func (h *Handler) plannerExternalChoices(r *http.Request, d *PlannerData) {
	u := getUser(r)
	if h.db == nil || h.rbac == nil || u == nil || !d.CanPlan {
		return
	}
	ctx := r.Context()
	all, _ := h.rbac.Scope(u.ID, string(u.Role), "shifts.edit")
	d.ExtAll = all
	for _, o := range d.PDF.Depts {
		if h.canEditExternal(r, o.Value) {
			d.ExtDepts = append(d.ExtDepts, o)
		}
	}
	switch {
	case len(d.DeptIDs) == 1:
		d.ExtDept = d.DeptIDs[0]
	default:
		_ = h.db.QueryRow(ctx, `SELECT COALESCE(department_id::text, '') FROM users WHERE id = $1::uuid`, u.ID).Scan(&d.ExtDept)
		if all {
			d.ExtDept = ""
		}
	}
	d.ExtKnown = h.plannerExtKnown(ctx, all, d.ExtDepts)
}

func (h *Handler) plannerExtKnown(ctx context.Context, all bool, depts []partnerOption) []plannerExtKnown {
	ids := []string{}
	for _, o := range depts {
		ids = append(ids, o.Value)
	}
	rows, err := h.db.Query(ctx, `SELECT name, phone, phone_landline FROM (
			SELECT DISTINCT ON (lower(name)) name, phone, phone_landline, created_at FROM plan_externals
			WHERE $1::boolean OR department_id = ANY($2::uuid[])
			ORDER BY lower(name), created_at DESC) x
		ORDER BY created_at DESC LIMIT 100`, all, ids)
	if err != nil {
		componentLog("planer").Warn().Err(err).Msg("vorschlaege fuer externe eintraege")
		return nil
	}
	defer rows.Close()
	var out []plannerExtKnown
	for rows.Next() {
		var k plannerExtKnown
		if rows.Scan(&k.Name, &k.Phone, &k.Landline) == nil {
			out = append(out, k)
		}
	}
	return out
}

type plannerExtReq struct {
	ID         string `json:"id"`
	Date       string `json:"date"`
	Kind       string `json:"kind"`
	RowID      string `json:"row_id"`
	Name       string `json:"name"`
	Phone      string `json:"phone"`
	Landline   string `json:"landline"`
	Department string `json:"department_id"`
	ToDate     string `json:"to_date"`
	ToRow      string `json:"to_row"`
	Copy       bool   `json:"copy"`
}

func readPlannerExt(w http.ResponseWriter, r *http.Request) (*plannerExtReq, bool) {
	var in plannerExtReq
	if err := json.NewDecoder(io.LimitReader(r.Body, 8<<10)).Decode(&in); err != nil {
		completionJSON(w, http.StatusBadRequest, map[string]any{"error": "ungültige Daten"})
		return nil, false
	}
	return &in, true
}

func plannerExtDate(s string) (time.Time, bool) {
	t, err := time.ParseInLocation(dayISO, s, time.Local)
	return t, err == nil && t.Year() >= 2000 && t.Year() <= 2100
}

// plannerExtRowOK: gibt es die Schicht bzw. den (aktiven) Sonderdienst?
func (h *Handler) plannerExtRowOK(ctx context.Context, kind, row string) bool {
	if !uuidInPathRe.MatchString(row) {
		return false
	}
	q := `SELECT EXISTS (SELECT 1 FROM shift_definitions WHERE id = $1::uuid AND active)`
	if kind == "duty" {
		q = `SELECT EXISTS (SELECT 1 FROM duty_types WHERE id = $1::uuid AND active)`
	}
	var ok bool
	return h.db.QueryRow(ctx, q, row).Scan(&ok) == nil && ok
}

func plannerExtClean(s string, max int) string {
	return truncateRunes(strings.Join(strings.Fields(s), " "), max)
}

// PlannerExternalSaveWeb: POST /planner/externals – JSON {date, kind, row_id, name, phone, department_id}.
func (h *Handler) PlannerExternalSaveWeb(w http.ResponseWriter, r *http.Request) {
	in, ok := readPlannerExt(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	name, phone := plannerExtClean(in.Name, plannerExtName), plannerExtClean(in.Phone, plannerExtPhone)
	landline := plannerExtClean(in.Landline, plannerExtPhone)
	day, dayOK := plannerExtDate(in.Date)
	if in.Kind != "duty" {
		in.Kind = "shift"
	}
	if name == "" {
		completionJSON(w, http.StatusBadRequest, map[string]any{"error": "Bitte einen Namen eingeben"})
		return
	}
	if !dayOK || (in.Department != "" && !uuidInPathRe.MatchString(in.Department)) || !h.plannerExtRowOK(ctx, in.Kind, in.RowID) {
		completionJSON(w, http.StatusBadRequest, map[string]any{"error": "Datum, Zeile oder Abteilung ungültig"})
		return
	}
	if !h.canEditExternal(r, in.Department) {
		completionJSON(w, http.StatusForbidden, map[string]any{"error": "Keine Berechtigung zum Einteilen."})
		return
	}
	var shift, duty string
	if in.Kind == "duty" {
		duty = in.RowID
	} else {
		shift = in.RowID
	}
	if _, err := h.db.Exec(ctx, `INSERT INTO plan_externals (date, shift_id, duty_type_id, name, phone, department_id, created_by, phone_landline)
		VALUES ($1::date, NULLIF($2, '')::uuid, NULLIF($3, '')::uuid, $4, $5, NULLIF($6, '')::uuid, $7::uuid, $8)`,
		day, shift, duty, name, phone, in.Department, getUser(r).ID, landline); err != nil {
		completionJSON(w, http.StatusBadRequest, map[string]any{"error": friendlyDBError(err)})
		return
	}
	componentLog("planer").Info().Str("tag", in.Date).Str("art", in.Kind).Str("durch", getUser(r).ID).Msg("externer eintrag angelegt")
	completionJSON(w, http.StatusOK, map[string]any{"success": true})
}

// plannerExtEntry: Eintrag laden und Recht prüfen (sonst Antwort geschrieben).
func (h *Handler) plannerExtEntry(w http.ResponseWriter, r *http.Request, id string) (date time.Time, kind, row string, ok bool) {
	if !uuidInPathRe.MatchString(id) {
		completionJSON(w, http.StatusBadRequest, map[string]any{"error": "ungültige Daten"})
		return
	}
	var shift, duty, dept string
	if err := h.db.QueryRow(r.Context(), `SELECT date, COALESCE(shift_id::text, ''), COALESCE(duty_type_id::text, ''), COALESCE(department_id::text, '')
		FROM plan_externals WHERE id = $1::uuid`, id).Scan(&date, &shift, &duty, &dept); err != nil {
		completionJSON(w, http.StatusNotFound, map[string]any{"error": "Eintrag nicht gefunden"})
		return
	}
	if !h.canEditExternal(r, dept) {
		completionJSON(w, http.StatusForbidden, map[string]any{"error": "Keine Berechtigung zum Einteilen."})
		return
	}
	if duty != "" {
		return date, "duty", duty, true
	}
	return date, "shift", shift, true
}

// PlannerExternalDeleteWeb: POST /planner/externals/delete – JSON {id}.
func (h *Handler) PlannerExternalDeleteWeb(w http.ResponseWriter, r *http.Request) {
	in, ok := readPlannerExt(w, r)
	if !ok {
		return
	}
	if _, _, _, ok := h.plannerExtEntry(w, r, in.ID); !ok {
		return
	}
	if _, err := h.db.Exec(r.Context(), `DELETE FROM plan_externals WHERE id = $1::uuid`, in.ID); err != nil {
		completionJSON(w, http.StatusBadRequest, map[string]any{"error": friendlyDBError(err)})
		return
	}
	componentLog("planer").Info().Str("eintrag", in.ID).Str("durch", getUser(r).ID).Msg("externer eintrag entfernt")
	completionJSON(w, http.StatusOK, map[string]any{"success": true})
}

// plannerExtInsertSQL: Kopie eines Eintrags auf Tag und Zeile, nicht doppelt.
const plannerExtInsertSQL = `INSERT INTO plan_externals (date, shift_id, duty_type_id, name, phone, department_id, created_by, phone_landline)
	SELECT $2::date, NULLIF($3, '')::uuid, NULLIF($4, '')::uuid, s.name, s.phone, s.department_id, $5::uuid, s.phone_landline
	FROM plan_externals s WHERE s.id = $1::uuid AND NOT EXISTS (SELECT 1 FROM plan_externals t
		WHERE t.date = $2::date AND t.shift_id IS NOT DISTINCT FROM NULLIF($3, '')::uuid
		  AND t.duty_type_id IS NOT DISTINCT FROM NULLIF($4, '')::uuid
		  AND lower(t.name) = lower(s.name) AND t.department_id IS NOT DISTINCT FROM s.department_id)`

// PlannerExternalMoveWeb: POST /planner/externals/move – JSON {id, to_date, to_row, copy}.
// Ohne copy wird verschoben. Die Art (Schicht oder Sonderdienst) bleibt.
func (h *Handler) PlannerExternalMoveWeb(w http.ResponseWriter, r *http.Request) {
	in, ok := readPlannerExt(w, r)
	if !ok {
		return
	}
	from, kind, row, ok := h.plannerExtEntry(w, r, in.ID)
	if !ok {
		return
	}
	ctx := r.Context()
	to, dayOK := plannerExtDate(in.ToDate)
	if in.ToRow == "" {
		in.ToRow = row
	}
	if !dayOK || !h.plannerExtRowOK(ctx, kind, in.ToRow) {
		completionJSON(w, http.StatusBadRequest, map[string]any{"error": "Datum, Zeile oder Abteilung ungültig"})
		return
	}
	if from.Format(dayISO) == to.Format(dayISO) && row == in.ToRow {
		completionJSON(w, http.StatusOK, map[string]any{"success": true})
		return
	}
	shift, duty := in.ToRow, ""
	if kind == "duty" {
		shift, duty = "", in.ToRow
	}
	var err error
	if in.Copy {
		_, err = h.db.Exec(ctx, plannerExtInsertSQL, in.ID, to, shift, duty, getUser(r).ID)
	} else {
		_, err = h.db.Exec(ctx, `UPDATE plan_externals SET date = $2::date, shift_id = NULLIF($3, '')::uuid, duty_type_id = NULLIF($4, '')::uuid
			WHERE id = $1::uuid`, in.ID, to, shift, duty)
	}
	if err != nil {
		completionJSON(w, http.StatusBadRequest, map[string]any{"error": friendlyDBError(err)})
		return
	}
	completionJSON(w, http.StatusOK, map[string]any{"success": true})
}

// PlannerExternalFillWeb: POST /planner/externals/fill – JSON {id, to_date}: am Rand über weitere
// Tage ziehen.
func (h *Handler) PlannerExternalFillWeb(w http.ResponseWriter, r *http.Request) {
	in, ok := readPlannerExt(w, r)
	if !ok {
		return
	}
	from, kind, row, ok := h.plannerExtEntry(w, r, in.ID)
	if !ok {
		return
	}
	to, dayOK := plannerExtDate(in.ToDate)
	start := time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, time.Local)
	if !dayOK || to.Sub(start).Abs() > 62*24*time.Hour {
		completionJSON(w, http.StatusBadRequest, map[string]any{"error": "Höchstens zwei Monate auf einmal."})
		return
	}
	if to.Before(start) {
		start, to = to, start
	}
	shift, duty := row, ""
	if kind == "duty" {
		shift, duty = "", row
	}
	added := 0
	for day := start; !day.After(to); day = day.AddDate(0, 0, 1) {
		tag, err := h.db.Exec(r.Context(), plannerExtInsertSQL, in.ID, day, shift, duty, getUser(r).ID)
		if err != nil {
			completionJSON(w, http.StatusBadRequest, map[string]any{"error": friendlyDBError(err)})
			return
		}
		added += int(tag.RowsAffected())
	}
	completionJSON(w, http.StatusOK, map[string]any{"success": true, "added": added})
}

// copyExternalsWeek: „Vorwoche übernehmen“ nimmt die freien Einträge der Schichten des Modells mit,
// soweit die Person sie bearbeiten darf.
func (h *Handler) copyExternalsWeek(r *http.Request, modelID string, start time.Time) error {
	ctx := r.Context()
	rows, err := h.db.Query(ctx, `SELECT e.id::text, e.date, e.shift_id::text, COALESCE(e.department_id::text, '')
		FROM plan_externals e JOIN shift_definitions sd ON sd.id = e.shift_id AND sd.model_id = $1::uuid AND sd.active
		WHERE e.date BETWEEN $2 AND $3`, modelID, start.AddDate(0, 0, -7), start.AddDate(0, 0, -1))
	if err != nil {
		return err
	}
	type entry struct {
		id, shift, dept string
		date            time.Time
	}
	var list []entry
	for rows.Next() {
		var e entry
		if err := rows.Scan(&e.id, &e.date, &e.shift, &e.dept); err != nil {
			rows.Close()
			return err
		}
		list = append(list, e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, e := range list {
		if !h.canEditExternal(r, e.dept) {
			continue
		}
		if _, err := h.db.Exec(ctx, plannerExtInsertSQL, e.id, e.date.AddDate(0, 0, 7), e.shift, "", getUser(r).ID); err != nil {
			return err
		}
	}
	return nil
}
