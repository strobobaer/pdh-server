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

// dueKinds: Vorgänge mit zentraler Sicht (sightSQL). sight = Vorgangsart der Sicht, label "" = die des Vorgangs.
var dueKinds = []struct{ ref, work, sight, edit, path, label string }{
	{duedate.Ticket, "ticket", "ticket", "tickets.edit", "/tickets/", ""},
	{duedate.Task, "task", "task", "tasks.edit", "/tasks/", ""},
	{duedate.Maintenance, "maintenance", "maintenance_task", "maintenance.edit", "/maintenance/tasks/", ""},
	{duedate.WaitTicket, "ticket", "ticket", "tickets.edit", "/tickets/", "Wiedervorlage Ticket"},
	{duedate.WaitTask, "task", "task", "tasks.edit", "/tasks/", "Wiedervorlage Aufgabe"},
	{duedate.WaitMaintenance, "maintenance", "maintenance_task", "maintenance.edit", "/maintenance/tasks/", "Wiedervorlage Wartung"},
}

// dueOtherKinds: übrige Arten; Sicht und Bearbeiten-Recht je Datensatz in dueItems (duedate_items.go).
var dueOtherKinds = []struct{ ref, label string }{
	{duedate.Obligation, "Prüfpflicht"},
	{duedate.Gauge, "Messmittel"},
	{duedate.Loan, "Leihe (Rückgabe)"},
	{duedate.Milestone, "Meilenstein"},
	{duedate.KVP, "KVP-Vorschlag"},
	{duedate.KVPFeedback, "KVP-Rückmeldung"},
	{duedate.KVPAction, "KVP-Maßnahme"},
	{duedate.Document, "Dokumentenprüfung"},
	{duedate.Tooling, "Werkzeugwechsel"},
	{duedate.ToolingReturn, "Werkzeuge: Rückkehr vom Schärfen"},
	{duedate.LegalDuty, "Betriebliche Pflicht"},
	{duedate.LabOrder, "Prüfauftrag"},
}

// dueActionPath: Adresse für Zurücksetzen/Bestätigen.
func dueActionPath(ref, id string) string {
	return duedateURL + "/" + ref + "/" + id + "/"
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
		wk := workKinds[k.work]
		cond, args := sightSQL(scope, k.sight, "r", 2)
		from := ` FROM due_shifts s JOIN ` + wk.Table + ` r ON r.id = s.ref_id
			WHERE s.ref_type = $1 AND ($2 = '' OR s.ref_id::text = $2) AND s.confirmed_at IS NULL
			  AND ` + duedate.ValidSQL(k.ref, "s", "r") + `
			  AND (s.confirm_open OR (NOT s.protected AND s.set_day <> s.planned_day)) AND ` + duedate.OpenSQL(k.ref, "r") + cond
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
		label := k.label
		if label == "" {
			label = wk.Label
		}
		list, confirm, err := h.dueRows(ctx, lang, label, `SELECT r.id::text, `+wk.TitleExpr+`, s.set_day, s.planned_day, s.reason, s.confirm_open, s.away`+
			from+` ORDER BY s.set_day, r.id LIMIT `+itoa(dueListLimit), params...)
		if err != nil {
			return dueLists{}, err
		}
		ids := make([]string, len(list))
		for i := range list {
			list[i].URL, ids[i] = k.path+list[i].ID, list[i].ID
		}
		may := func(string) bool { return false }
		if u != nil && h.hasPerm(r, k.edit) {
			if check, ok := h.recordPermBatch(ctx, u.ID, string(u.Role), k.sight, ids); ok {
				may = func(id string) bool { return check(id, k.edit) }
			} else {
				may = func(id string) bool { return h.hasPermRec(r, k.edit, k.sight, id) }
			}
		}
		for i := range list {
			list[i].CanEdit = may(list[i].ID)
		}
		out.add(k.ref, today, list, confirm)
	}
	for _, k := range dueOtherKinds {
		if onlyRef != "" && onlyRef != k.ref {
			continue
		}
		table, key := duedate.Table(k.ref)
		list, confirm, err := h.dueRows(ctx, lang, k.label, `SELECT r.`+key+`::text, '', s.set_day, s.planned_day, s.reason, s.confirm_open, s.away
			FROM due_shifts s JOIN `+table+` r ON r.`+key+` = s.ref_id
			WHERE s.ref_type = $1 AND ($2 = '' OR s.ref_id::text = $2) AND s.confirmed_at IS NULL
			  AND `+duedate.ValidSQL(k.ref, "s", "r")+`
			  AND (s.confirm_open OR (NOT s.protected AND s.set_day <> s.planned_day)) AND `+duedate.OpenSQL(k.ref, "r")+`
			ORDER BY s.set_day, s.ref_id`, k.ref, onlyID)
		if err != nil {
			return dueLists{}, err
		}
		if len(list) == 0 {
			continue
		}
		ids := make([]string, len(list))
		for i := range list {
			ids[i] = list[i].ID
		}
		items, err := h.dueItems(r, k.ref, ids) // Sicht: was fehlt, sieht die Person nicht
		if err != nil {
			return dueLists{}, err
		}
		seen, seenConfirm := list[:0], confirm[:0]
		for i, row := range list {
			it, ok := items[row.ID]
			if !ok {
				continue
			}
			row.Title, row.URL, row.CanEdit = it.Title, it.URL, it.CanEdit
			if confirm[i] {
				out.AskTotal++
			} else {
				out.ShiftedTotal++
			}
			if len(seen) < dueListLimit {
				seen, seenConfirm = append(seen, row), append(seenConfirm, confirm[i])
			}
		}
		out.add(k.ref, today, seen, seenConfirm)
	}
	for _, l := range [][]dueRow{out.Shifted, out.Ask} {
		sort.SliceStable(l, func(i, j int) bool { return l[i].Set.Before(l[j].Set) })
	}
	return out, nil
}

// dueRows liest die Zeilen einer Art: Kennung, Titel, Tage, Grund, „bitte bestätigen“, lange weg.
func (h *Handler) dueRows(ctx context.Context, lang, label, sql string, args ...any) (list []dueRow, confirm []bool, err error) {
	rows, err := h.db.Query(ctx, sql, args...)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var row dueRow
		var reason string
		var confirmOpen bool
		if err := rows.Scan(&row.ID, &row.Title, &row.Set, &row.Planned, &reason, &confirmOpen, &row.Away); err != nil {
			return nil, nil, err
		}
		row.Kind, row.Reason = tr(lang, label), tr(lang, dueReasons[reason])
		list, confirm = append(list, row), append(confirm, confirmOpen)
	}
	return list, confirm, rows.Err()
}

// add ordnet die Zeilen einer Art ein.
func (l *dueLists) add(ref string, today time.Time, list []dueRow, confirm []bool) {
	for i, row := range list {
		row.Action = dueActionPath(ref, row.ID)
		row.CanReset = row.CanEdit && !duedate.Day(row.Planned).Before(today)
		if confirm[i] {
			l.Ask = append(l.Ask, row)
		} else {
			l.Shifted = append(l.Shifted, row)
		}
	}
}

// dueMayEdit: darf die Person die Fälligkeit dieses Datensatzes ändern (für die Meldung „Stand veraltet“)?
func (h *Handler) dueMayEdit(r *http.Request, refType, id string) bool {
	for _, k := range dueKinds {
		if k.ref == refType {
			return h.hasPermRec(r, k.edit, k.sight, id)
		}
	}
	items, err := h.dueItems(r, refType, []string{id})
	return err == nil && items[id].CanEdit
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

// dueShiftAction: POST /faelligkeiten/{kind}/{id}/{action} – „reset“ (gerechneter Tag) oder „confirm“ (so
// lassen), mit dem angezeigten Tag im Feld „set“. Beides gilt als bestätigt: der Termin wird nicht mehr
// automatisch verlegt.
func (h *Handler) dueShiftAction(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	refType, id, action := chi.URLParam(r, "kind"), chi.URLParam(r, "id"), chi.URLParam(r, "action")
	shown, planned := r.FormValue("set"), r.FormValue("planned")
	if !duedate.Supported(refType) || !uuidInPathRe.MatchString(id) || (action != "reset" && action != "confirm") || shown == "" ||
		(action == "reset" && planned == "") {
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
	if len(list) == 0 && h.hasPerm(r, permDueView) && h.dueMayEdit(r, refType, id) {
		stale()
		return
	}
	if len(list) != 1 || !list[0].CanEdit || (action == "reset" && !list[0].CanReset) {
		http.Error(w, tr(lang, "Keine Berechtigung, diesen Vorgang zu ändern."), http.StatusForbidden)
		return
	}
	switch refType { // archivierte Vorgänge bleiben unverändert
	case duedate.Ticket, duedate.Task, duedate.Maintenance:
		if err := h.recordWritable(r.Context(), refType, id); err != nil {
			http.Error(w, h.archiveBlockMsg(r), http.StatusLocked)
			return
		}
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

// applyDueShiftAction prüft den angezeigten Stand unter Zeilensperre und schreibt Datum, Verlauf und Merker in
// einer Transaktion.
func (h *Handler) applyDueShiftAction(ctx context.Context, refType, id, action, shown, shownPlanned, userID string) error {
	if !duedate.Supported(refType) {
		return errors.New("unbekannte vorgangsart")
	}
	table, key := duedate.Table(refType)
	derived := duedate.Derived(refType)
	return pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
		var due *time.Time
		if err := tx.QueryRow(ctx, `SELECT `+duedate.DaySQL(refType, "r")+` FROM `+table+` r WHERE r.`+key+` = $1::uuid FOR UPDATE OF r`,
			id).Scan(&due); err != nil {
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
		current := set // der Termin, zu dem die Frist bzw. Fälligkeit passen muss
		if derived {
			current = planned
		}
		if due == nil || set.Format(dayISO) != shown || due.Format(dayISO) != current.Format(dayISO) {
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
			if err := h.resetDueDay(ctx, tx, refType, id, duedate.Day(set), day); err != nil {
				return err
			}
			if err := duedate.History(ctx, tx, refType, id, duedate.Day(set), day, userID, "Verlegte Fälligkeit zurückgesetzt"); err != nil {
				return err
			}
		}
		return duedate.Confirm(ctx, tx, refType, id, day, userID)
	})
}

// resetDueDay: zurück auf den gerechneten Tag. Bei Fristen bleibt die Frist, nur die Kalibrieraufgabe zieht mit.
func (h *Handler) resetDueDay(ctx context.Context, tx pgx.Tx, refType, id string, from, to time.Time) error {
	switch {
	case duedate.Derived(refType):
		return duedate.Follow(ctx, tx, refType, id, from, to)
	case refType == duedate.Ticket || refType == duedate.Task || refType == duedate.Maintenance:
		table, _ := duedate.Table(refType)
		return h.moveDueDay(ctx, tx, table, id, to)
	}
	return duedate.SetDue(ctx, tx, refType, id, nil, to)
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
