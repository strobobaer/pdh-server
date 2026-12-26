package web

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/duedate"
)

// Seite und Widget „Verschobene Fälligkeiten“ (/faelligkeiten, Recht due.view). Sicht und Abteilungsgrenze wie
// bei den Vorgängen: Ansehen-Recht der Art, sightSQL und due.view am Datensatz. Zurücksetzen und Bestätigen
// verlangen zusätzlich das Bearbeiten-Recht am Datensatz.

const (
	permDueView  = "due.view"
	duedateURL   = "/faelligkeiten"
	dueListLimit = 500 // je Art
)

var dueKinds = []struct{ ref, work, view, edit, path string }{
	{duedate.Ticket, "ticket", "tickets.view", "tickets.edit", "/tickets/"},
	{duedate.Task, "task", "tasks.view", "tasks.edit", "/tasks/"},
	{duedate.Maintenance, "maintenance", "maintenance.view", "maintenance.edit", "/maintenance/tasks/"},
}

var dueReasons = map[string]string{duedate.Weekend: "Wochenende", duedate.Holiday: "Feiertag oder Betriebsruhe",
	duedate.Absence: "Zuständige Person nicht da"}

type dueRow struct {
	Kind, ID, Title, URL, Action, Reason string
	Planned, Set                         time.Time
	Away, CanEdit, CanReset              bool
}

// dueShiftLists: verlegte Termine und Handtermine auf freien Tagen („Bitte bestätigen“), soweit sichtbar.
func (h *Handler) dueShiftLists(r *http.Request, onlyRef, onlyID string) (shifted, ask []dueRow, err error) {
	if h.db == nil || !h.hasPerm(r, permDueView) {
		return nil, nil, nil
	}
	ctx := r.Context()
	scope := h.requestScope(r)
	lang := h.requestLang(r)
	today := duedate.Day(time.Now())
	for _, k := range dueKinds {
		if (onlyRef != "" && onlyRef != k.ref) || !h.hasPerm(r, k.view) {
			continue
		}
		w := workKinds[k.work]
		cond, args := sightSQL(scope, k.ref, "r", 2)
		rows, err := h.db.Query(ctx, `SELECT r.id::text, `+w.TitleExpr+`, r.due_date, s.planned_day, s.set_day, s.reason, s.confirm_open, s.away
			FROM due_shifts s JOIN `+w.Table+` r ON r.id = s.ref_id
			WHERE s.ref_type = $1 AND ($2 = '' OR s.ref_id::text = $2) AND s.confirmed_at IS NULL AND r.due_date IS NOT NULL
			  AND (s.confirm_open OR (NOT s.protected AND s.set_day <> s.planned_day)) AND `+duedate.OpenSQL("r")+cond+`
			ORDER BY s.set_day, r.id LIMIT `+itoa(dueListLimit), append([]any{k.ref, onlyID}, args...)...)
		if err != nil {
			return nil, nil, err
		}
		type found struct {
			row         dueRow
			due, set    time.Time
			confirmOpen bool
			reason      string
		}
		var list []found
		for rows.Next() {
			var f found
			if err := rows.Scan(&f.row.ID, &f.row.Title, &f.due, &f.row.Planned, &f.set, &f.reason, &f.confirmOpen, &f.row.Away); err != nil {
				rows.Close()
				return nil, nil, err
			}
			list = append(list, f)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, nil, err
		}
		for _, f := range list {
			if !duedate.Day(f.due).Equal(duedate.Day(f.set)) || !h.hasPermRec(r, permDueView, k.ref, f.row.ID) ||
				!h.hasPermRec(r, k.view, k.ref, f.row.ID) {
				continue // überholt bzw. nicht sichtbar
			}
			row := f.row
			row.Kind, row.URL = tr(lang, w.Label), k.path+row.ID
			row.Action = k.path + row.ID + "/due-shift/"
			row.Set = f.set
			row.Reason = tr(lang, dueReasons[f.reason])
			row.CanEdit = h.hasPermRec(r, k.edit, k.ref, row.ID)
			row.CanReset = row.CanEdit && !duedate.Day(row.Planned).Before(today)
			if f.confirmOpen {
				ask = append(ask, row)
			} else {
				shifted = append(shifted, row)
			}
		}
	}
	for _, l := range [][]dueRow{shifted, ask} {
		sort.SliceStable(l, func(i, j int) bool { return l[i].Set.Before(l[j].Set) })
	}
	return shifted, ask, nil
}

// DueShiftsData: Vorlage due_shifts.
type DueShiftsData struct {
	BaseData
	Shifted, Ask []dueRow
	Error        string
}

// DueShiftsWeb: GET /faelligkeiten.
func (h *Handler) DueShiftsWeb(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	if !h.hasPerm(r, permDueView) {
		http.Error(w, tr(lang, "Keine Berechtigung."), http.StatusForbidden)
		return
	}
	d := DueShiftsData{BaseData: h.baseData(r, "duedates", "Verschobene Fälligkeiten", "")}
	var err error
	if d.Shifted, d.Ask, err = h.dueShiftLists(r, "", ""); err != nil {
		componentLog("faelligkeit").Error().Err(err).Msg("liste laden")
		d.Error = tr(lang, "Die Liste konnte gerade nicht geladen werden.")
	}
	h.render(w, "due_shifts", d)
}

// dueShiftAction: POST …/{id}/due-shift/{action} – „reset“ (gerechneter Tag) oder „confirm“ (so lassen).
// Beides gilt als bestätigt: der Termin wird nicht mehr automatisch verlegt.
func (h *Handler) dueShiftAction(refType string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		lang := h.requestLang(r)
		id, action := chi.URLParam(r, "id"), chi.URLParam(r, "action")
		if !uuidInPathRe.MatchString(id) || (action != "reset" && action != "confirm") {
			http.Error(w, tr(lang, "Ungültige Eingabe."), http.StatusBadRequest)
			return
		}
		shifted, ask, err := h.dueShiftLists(r, refType, id)
		if err != nil {
			componentLog("faelligkeit").Error().Err(err).Msg("eintrag laden")
			http.Error(w, tr(lang, "Nicht gespeichert – bitte später erneut versuchen."), http.StatusInternalServerError)
			return
		}
		list := append(shifted, ask...)
		if len(list) != 1 || !list[0].CanEdit || (action == "reset" && !list[0].CanReset) {
			http.Error(w, tr(lang, "Keine Berechtigung, diesen Vorgang zu ändern."), http.StatusForbidden)
			return
		}
		if err := h.recordWritable(r.Context(), refType, id); err != nil {
			http.Error(w, h.archiveBlockMsg(r), http.StatusLocked)
			return
		}
		if err := h.applyDueShiftAction(r.Context(), refType, id, action, list[0], getUser(r).ID); err != nil {
			componentLog("faelligkeit").Error().Err(err).Str("id", id).Msg("zurücksetzen/bestätigen")
			http.Error(w, tr(lang, "Nicht gespeichert – bitte später erneut versuchen."), http.StatusInternalServerError)
			return
		}
		http.Redirect(w, r, duedateURL, http.StatusSeeOther)
	}
}

func (h *Handler) applyDueShiftAction(ctx context.Context, refType, id, action string, row dueRow, userID string) error {
	day := row.Set
	if action == "reset" {
		day = row.Planned
		table := ""
		for _, k := range dueKinds {
			if k.ref == refType {
				table = workKinds[k.work].Table
			}
		}
		if table == "" {
			return errors.New("unbekannte vorgangsart")
		}
		to, err := time.ParseInLocation(dayISO, duedate.Day(day).Format(dayISO), time.Local)
		if err != nil {
			return err
		}
		if err := h.moveDueDay(ctx, table, id, to); err != nil {
			return err
		}
		h.addHistory(ctx, refType, id, "update", "due_date", row.Set.Format("02.01.2006"), day.Format("02.01.2006"),
			"Verlegte Fälligkeit zurückgesetzt", userID)
	}
	return duedate.Confirm(ctx, h.db, refType, id, day, userID)
}

// moveDueDay legt die Fälligkeit eines Vorgangs von Hand auf den Tag to (Uhrzeit bleibt).
func (h *Handler) moveDueDay(ctx context.Context, table, id string, to time.Time) error {
	q := `UPDATE ` + table + ` SET due_date = CASE WHEN due_date IS NULL THEN $2::date + time '12:00' ELSE due_date + make_interval(days => $2::date - due_date::date) END, updated_at = NOW() WHERE id = $1::uuid`
	if table == "tasks" {
		q = `UPDATE tasks SET due_date = $2::date, updated_at = NOW() WHERE id = $1::uuid`
	}
	if _, err := h.db.Exec(ctx, q, id, to); err != nil {
		return err
	}
	if table == "maintenance_tasks" && h.maint != nil { // von Hand: merken, „anstehend ab“ neu
		if err := h.maint.Repo().AfterDueChange(ctx, id); err != nil {
			componentLog("wartung").Warn().Err(err).Str("auftrag", id).Msg("fälligkeit von hand: merken fehlgeschlagen")
		}
	}
	return nil
}

// loadStatDueShifts: Widget – dieselbe Liste wie die Seite, als Zahlen mit den ersten Einträgen.
func loadStatDueShifts(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	r, err := h.areaRequest(ctx, uid, permDueView)
	if r == nil || err != nil {
		return nil, err
	}
	shifted, ask, err := h.dueShiftLists(r, "", "")
	if err != nil {
		return nil, err
	}
	out := struct {
		Shifted, Ask int
		Next         []dueRow
	}{Shifted: len(shifted), Ask: len(ask)}
	out.Next = shifted
	if len(out.Next) > 5 {
		out.Next = out.Next[:5]
	}
	return out, nil
}
