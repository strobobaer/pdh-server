package web

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/duedate"
)

// Seite und Widget „Verschobene Fälligkeiten“ (/faelligkeiten). due.view ist das Seitenrecht; welche Vorgänge
// erscheinen, bestimmt allein die Sicht wie in den Vorgangslisten (sightSQL). Zurücksetzen und Bestätigen
// verlangen das Bearbeiten-Recht am Datensatz.

const (
	permDueView  = "due.view"
	duedateURL   = "/faelligkeiten"
	dueListLimit = 500 // angezeigte Zeilen je Art
)

// errDueStale: der angezeigte Stand gilt nicht mehr.
var errDueStale = errors.New("termin inzwischen geändert")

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

// dueLists: die angezeigten Zeilen und die volle Zahl (die Zeilen sind je Art gekappt).
type dueLists struct {
	Shifted, Ask           []dueRow
	ShiftedTotal, AskTotal int
}

// dueShiftLists: verlegte Termine und Handtermine auf freien Tagen („Bitte bestätigen“), soweit sichtbar.
// Gefiltert wird vollständig in SQL, damit Zahl und Kappung stimmen.
func (h *Handler) dueShiftLists(r *http.Request, onlyRef, onlyID string) (out dueLists, err error) {
	if h.db == nil || !h.hasPerm(r, permDueView) {
		return out, nil
	}
	ctx := r.Context()
	scope := h.requestScope(r)
	lang := h.requestLang(r)
	u := getUser(r)
	today := duedate.Day(time.Now())
	for _, k := range dueKinds {
		if onlyRef != "" && onlyRef != k.ref {
			continue
		}
		w := workKinds[k.work]
		cond, args := sightSQL(scope, k.ref, "r", 2)
		from := ` FROM due_shifts s JOIN ` + w.Table + ` r ON r.id = s.ref_id
			WHERE s.ref_type = $1 AND ($2 = '' OR s.ref_id::text = $2) AND s.confirmed_at IS NULL
			  AND r.due_date IS NOT NULL AND s.set_day = ` + duedate.DaySQL(k.ref, "r") + `
			  AND (s.confirm_open OR (NOT s.protected AND s.set_day <> s.planned_day)) AND ` + duedate.OpenSQL("r") + cond
		params := append([]any{k.ref, onlyID}, args...)
		var shifted, ask int
		if err := h.db.QueryRow(ctx, `SELECT count(*) FILTER (WHERE NOT s.confirm_open), count(*) FILTER (WHERE s.confirm_open)`+from,
			params...).Scan(&shifted, &ask); err != nil {
			return dueLists{}, err
		}
		out.ShiftedTotal += shifted
		out.AskTotal += ask
		if shifted+ask == 0 {
			continue
		}
		rows, err := h.db.Query(ctx, `SELECT r.id::text, `+w.TitleExpr+`, s.set_day, s.planned_day, s.reason, s.confirm_open, s.away`+
			from+` ORDER BY s.set_day, r.id LIMIT `+itoa(dueListLimit), params...)
		if err != nil {
			return dueLists{}, err
		}
		var list []dueRow
		var confirm []bool
		var ids []string
		for rows.Next() {
			var row dueRow
			var reason string
			var confirmOpen bool
			if err := rows.Scan(&row.ID, &row.Title, &row.Set, &row.Planned, &reason, &confirmOpen, &row.Away); err != nil {
				rows.Close()
				return dueLists{}, err
			}
			row.Kind, row.URL = tr(lang, w.Label), k.path+row.ID
			row.Action = k.path + row.ID + "/due-shift/"
			row.Reason = tr(lang, dueReasons[reason])
			list, confirm, ids = append(list, row), append(confirm, confirmOpen), append(ids, row.ID)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return dueLists{}, err
		}
		may := func(string) bool { return false }
		if u != nil && h.hasPerm(r, k.edit) {
			if check, ok := h.recordPermBatch(ctx, u.ID, string(u.Role), k.ref, ids); ok {
				may = func(id string) bool { return check(id, k.edit) }
			} else {
				may = func(id string) bool { return h.hasPermRec(r, k.edit, k.ref, id) }
			}
		}
		for i, row := range list {
			row.CanEdit = may(row.ID)
			row.CanReset = row.CanEdit && !duedate.Day(row.Planned).Before(today)
			if confirm[i] {
				out.Ask = append(out.Ask, row)
			} else {
				out.Shifted = append(out.Shifted, row)
			}
		}
	}
	for _, l := range [][]dueRow{out.Shifted, out.Ask} {
		sort.SliceStable(l, func(i, j int) bool { return l[i].Set.Before(l[j].Set) })
	}
	return out, nil
}

// DueShiftsData: Vorlage due_shifts.
type DueShiftsData struct {
	BaseData
	dueLists
	Error string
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
	if d.dueLists, err = h.dueShiftLists(r, "", ""); err != nil {
		componentLog("faelligkeit").Error().Err(err).Msg("liste laden")
		d.Error = tr(lang, "Die Liste konnte gerade nicht geladen werden.")
	} else if r.URL.Query().Get("stale") == "1" {
		d.Error = tr(lang, "Der Termin wurde inzwischen geändert – bitte den neuen Stand prüfen.")
	}
	h.render(w, "due_shifts", d)
}

// dueShiftAction: POST …/{id}/due-shift/{action} – „reset“ (gerechneter Tag) oder „confirm“ (so lassen), mit
// dem angezeigten Tag im Feld „set“. Beides gilt als bestätigt: der Termin wird nicht mehr automatisch verlegt.
func (h *Handler) dueShiftAction(refType string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		lang := h.requestLang(r)
		id, action := chi.URLParam(r, "id"), chi.URLParam(r, "action")
		shown, planned := r.FormValue("set"), r.FormValue("planned")
		if !uuidInPathRe.MatchString(id) || (action != "reset" && action != "confirm") || shown == "" || (action == "reset" && planned == "") {
			http.Error(w, tr(lang, "Ungültige Eingabe."), http.StatusBadRequest)
			return
		}
		fail := func(err error) {
			componentLog("faelligkeit").Error().Err(err).Str("id", id).Msg("zurücksetzen/bestätigen")
			http.Error(w, tr(lang, "Nicht gespeichert – bitte später erneut versuchen."), http.StatusInternalServerError)
		}
		stale := func() { http.Redirect(w, r, duedateURL+"?stale=1", http.StatusSeeOther) }
		l, err := h.dueShiftLists(r, refType, id)
		if err != nil {
			fail(err)
			return
		}
		list := append(l.Shifted, l.Ask...)
		edit := ""
		for _, k := range dueKinds {
			if k.ref == refType {
				edit = k.edit
			}
		}
		if len(list) == 0 && h.hasPerm(r, permDueView) && h.hasPermRec(r, edit, refType, id) {
			stale()
			return
		}
		if len(list) != 1 || !list[0].CanEdit || (action == "reset" && !list[0].CanReset) {
			http.Error(w, tr(lang, "Keine Berechtigung, diesen Vorgang zu ändern."), http.StatusForbidden)
			return
		}
		if err := h.recordWritable(r.Context(), refType, id); err != nil {
			http.Error(w, h.archiveBlockMsg(r), http.StatusLocked)
			return
		}
		switch err := h.applyDueShiftAction(r.Context(), refType, id, action, shown, planned, getUser(r).ID); {
		case errors.Is(err, errDueStale):
			stale()
		case err != nil:
			fail(err)
		default:
			http.Redirect(w, r, duedateURL, http.StatusSeeOther)
		}
	}
}

// applyDueShiftAction prüft den angezeigten Stand unter Zeilensperre und schreibt Datum, Verlauf und Merker in
// einer Transaktion.
func (h *Handler) applyDueShiftAction(ctx context.Context, refType, id, action, shown, shownPlanned, userID string) error {
	table := ""
	for _, k := range dueKinds {
		if k.ref == refType {
			table = workKinds[k.work].Table
		}
	}
	if table == "" {
		return errors.New("unbekannte vorgangsart")
	}
	return pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
		var due *time.Time
		if err := tx.QueryRow(ctx, `SELECT due_date FROM `+table+` WHERE id = $1::uuid FOR UPDATE`, id).Scan(&due); err != nil {
			return err
		}
		var planned, set time.Time
		err := tx.QueryRow(ctx, `SELECT planned_day, set_day FROM due_shifts
			WHERE ref_type = $1 AND ref_id = $2::uuid AND confirmed_at IS NULL FOR UPDATE`, refType, id).Scan(&planned, &set)
		if errors.Is(err, pgx.ErrNoRows) {
			return errDueStale
		}
		if err != nil {
			return err
		}
		if due == nil || set.Format(dayISO) != shown || duedate.Day(*due).Format(dayISO) != shown {
			return errDueStale
		}
		day := duedate.Day(set)
		if action == "reset" {
			day = duedate.Day(planned)
			if planned.Format(dayISO) != shownPlanned { // gerechneter Tag inzwischen ein anderer als angezeigt
				return errDueStale
			}
			if day.Before(duedate.Day(time.Now())) {
				return errDueStale
			}
			if err := h.moveDueDay(ctx, tx, table, id, day); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO record_history (ref_type, ref_id, action, field_name, old_value, new_value, message, created_by)
				VALUES ($1, $2::uuid, 'update', 'due_date', $3, $4, 'Verlegte Fälligkeit zurückgesetzt', $5)`,
				refType, id, set.Format("02.01.2006"), day.Format("02.01.2006"), nullID(userID)); err != nil {
				return err
			}
		}
		return duedate.Confirm(ctx, tx, refType, id, day, userID)
	})
}

// moveDueDay legt die Fälligkeit eines Vorgangs von Hand auf den Tag to (Uhrzeit in Ortszeit bleibt; ohne
// Termin: 12 Uhr). Datum und Merker des Aufrufers gehören in dieselbe Transaktion tx.
func (h *Handler) moveDueDay(ctx context.Context, tx pgx.Tx, table, id string, to time.Time) error {
	var value any = to.Format(dayISO)
	if table != "tasks" {
		var due *time.Time
		if err := tx.QueryRow(ctx, `SELECT due_date FROM `+table+` WHERE id = $1::uuid FOR UPDATE`, id).Scan(&due); err != nil {
			return err
		}
		old := duedate.Day(to).Add(12 * time.Hour)
		if due != nil {
			old = *due
		}
		value = duedate.OnDay(old, duedate.Day(to))
	}
	if _, err := tx.Exec(ctx, `UPDATE `+table+` SET due_date = $2, updated_at = NOW() WHERE id = $1::uuid`, id, value); err != nil {
		return err
	}
	if table == "maintenance_tasks" && h.maint != nil { // von Hand: merken, „anstehend ab“ neu
		return h.maint.Repo().AfterDueChangeTx(ctx, tx, id)
	}
	return nil
}

// loadStatDueShifts: Widget – dieselbe Liste wie die Seite, als Zahlen mit den ersten Einträgen.
func loadStatDueShifts(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	r, err := h.areaRequest(ctx, uid, permDueView)
	if r == nil || err != nil {
		return nil, err
	}
	l, err := h.dueShiftLists(r, "", "")
	if err != nil {
		return nil, err
	}
	out := struct {
		Shifted, Ask int
		Next         []dueRow
	}{Shifted: l.ShiftedTotal, Ask: l.AskTotal}
	out.Next = l.Shifted
	if len(out.Next) > 5 {
		out.Next = out.Next[:5]
	}
	return out, nil
}
