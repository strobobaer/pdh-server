package web

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/jackc/pgx/v5"
	"pdh/internal/core/assignees"
	"pdh/internal/core/duedate"
	"pdh/internal/modules/maintenance"
)

// Wartungsplanung im Planer: Monatskalender mit offenen Wartungsaufträgen
// (Fälligkeit) und Prüfpflichten der Anlagen. Zu jedem Auftrag prüft PDH, ob
// die zugewiesene Person an dem Tag abwesend ist oder keine Schicht hat, und
// zeigt je Tag, wie viele Leute im Dienst sind. Verschieben und Zuweisen mit
// maintenance.edit – die Auswahl nennt, wer an dem Tag verfügbar ist.

type maintItem struct {
	ID, Kind, Title, Infra, URL string
	Assignee, AssigneeID, Group string
	Minutes                     int
	Warn, WarnClass             string
	Overdue                     bool
	Date                        string
	Planned, OffPlan            bool     // geplanter Termin aus dem Jahresplan (noch kein Auftrag)
	People                      []string // alle Zuständigen (Kennungen, die erste = AssigneeID)
	Names                       string   // ihre Namen
	More                        string   // weitere Zuständige (Namen, ohne die erste)
	StaffID                     string   // tatsächlich besetzte Person (Vorbelegung im Dialog); AssigneeID fällt auf die Verantwortliche zurück
}

type maintDay struct {
	plannerDay
	InMonth bool
	OnDuty  int
	Minutes int
	Items   []maintItem
	Avail   []UserOption // verfügbar (im Dienst, nicht abwesend)
}

type maintTabData struct {
	Month, MonthLabel, PrevMonth, NextMonth string
	Weeks                                   [][]maintDay
	Overdue                                 []maintItem
	Users                                   []UserOption
	Warnings                                int
	Avail                                   map[string][]UserOption // Tag → verfügbar (für die Auswahl im Dialog)
}

func (h *Handler) maintTab(r *http.Request) *maintTabData {
	ctx := r.Context()
	q := r.URL.Query()
	now := time.Now()
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.Local)
	if t, err := time.ParseInLocation("2006-01", q.Get("month"), time.Local); err == nil {
		month = t
	}
	d := &maintTabData{Month: month.Format("2006-01"), MonthLabel: germanMonth(month.Month()) + " " + strconv.Itoa(month.Year()),
		PrevMonth: month.AddDate(0, -1, 0).Format("2006-01"), NextMonth: month.AddDate(0, 1, 0).Format("2006-01"), Avail: map[string][]UserOption{}}
	first := mondayOf(month)
	last := month.AddDate(0, 1, -1)
	end := mondayOf(last).AddDate(0, 0, 6)
	free := h.freeDays(ctx, first, end)
	today := now.Format(dayISO)

	// Dienst und Abwesenheit je Tag
	onShift := map[string]map[string]bool{} // Tag → Person
	absent := map[string]map[string]string{}
	deptOf := map[string]string{} // Abteilung der Abwesenden (Recht auf den Grund)
	if rows, err := h.db.Query(ctx, `SELECT sa.date::text, sa.user_id::text FROM shift_assignments sa LEFT JOIN shift_plans sp ON sp.id = sa.plan_id
		WHERE sa.date BETWEEN $1 AND $2 AND (sa.plan_id IS NULL OR sp.status = 'published')`, first, end); err == nil {
		for rows.Next() {
			var day, uid string
			if rows.Scan(&day, &uid) == nil {
				if onShift[day] == nil {
					onShift[day] = map[string]bool{}
				}
				onShift[day][uid] = true
			}
		}
		rows.Close()
	}
	if rows, err := h.db.Query(ctx, `SELECT a.user_id::text, a.type::text, a.start_date, a.end_date, COALESCE(u.department_id::text, '')
		FROM absences a JOIN users u ON u.id = a.user_id
		WHERE a.status = 'approved' AND a.start_date <= $2 AND a.end_date >= $1`, first, end); err == nil {
		for rows.Next() {
			var uid, typ, dept string
			var a, b time.Time
			if rows.Scan(&uid, &typ, &a, &b, &dept) != nil {
				continue
			}
			deptOf[uid] = dept
			for t := a; !t.After(b); t = t.AddDate(0, 0, 1) {
				k := t.Format(dayISO)
				if absent[k] == nil {
					absent[k] = map[string]string{}
				}
				absent[k][uid] = absenceTypeLabels[typ]
			}
		}
		rows.Close()
	}
	hasShifts := map[string]bool{} // Person hat im Zeitraum überhaupt Schichten (sonst keine „keine Schicht“-Warnung)
	for _, m := range onShift {
		for u := range m {
			hasShifts[u] = true
		}
	}
	d.Users = h.assigneeOptions(ctx)
	names, other := map[string]string{}, map[string]bool{}
	for _, u := range d.Users {
		names[u.ID], other[u.ID] = u.Name, u.Other
	}

	// Grund einer Abwesenheit („Krank“): nur mit dem Recht in der Abteilung der Person und bei sich selbst
	me := ""
	if u := getUser(r); u != nil {
		me = u.ID
	}
	reasonFor := h.absenceReason(r)
	byDay := map[string][]maintItem{}
	check := func(it *maintItem) {
		if it.AssigneeID == "" {
			if it.Group == "" {
				it.Warn, it.WarnClass = "niemand zugewiesen", "b-amber"
			}
			return
		}
		people := it.People
		if len(people) == 0 {
			people = []string{it.AssigneeID}
		}
		var warn []string // jede zuständige Person, nicht nur die erste
		for _, uid := range people {
			if why := absent[it.Date][uid]; why != "" {
				text := names[uid] + " ist abwesend"
				if uid == me || reasonFor(deptOf[uid]) {
					text += " (" + why + ")"
				}
				warn = append(warn, text)
				it.WarnClass = "b-red"
			} else if hasShifts[uid] && !onShift[it.Date][uid] {
				warn = append(warn, names[uid]+" hat keine Schicht")
				if it.WarnClass == "" {
					it.WarnClass = "b-amber"
				}
			}
		}
		it.Warn = strings.Join(warn, " · ")
	}
	// staff: alle Zuständigen am Eintrag, kurz „Anna +2“
	staff := func(it *maintItem, list []assignees.Person) {
		for _, p := range list {
			it.People = append(it.People, p.ID)
			if names[p.ID] == "" { // inaktiv, nicht in der Auswahl
				names[p.ID] = p.Name
			}
		}
		if len(list) == 0 {
			it.Assignee = names[it.AssigneeID]
			it.Names = it.Assignee
			return
		}
		it.Assignee, it.Names = assigneeShort(list), assigneeNames(list)
		if len(list) > 1 {
			it.More = assigneeNames(list[1:])
		}
	}
	// offene Wartungsaufträge (Abteilungsrechte beachten)
	args := []any{first, end}
	scope, sargs := sightSQL(h.requestScope(r), "maintenance_task", "t", len(args))
	args = append(args, sargs...)
	day := sqlPlanDayOf("maintenance", "t", "t.due_date") // Wartende am Termin der Wiedervorlage
	rows, err := h.db.Query(ctx, `
		SELECT t.id::text, t.title, COALESCE(i.name, ''), COALESCE(t.assigned_to::text, ''), COALESCE(g.name, ''),
		       COALESCE(p.estimated_min, 0), `+day+`, NOT `+sqlDueCounts("maintenance", "t")+`
		FROM maintenance_tasks t
		LEFT JOIN infrastructure i ON i.id = t.infrastructure_id
		LEFT JOIN user_groups g ON g.id = t.assigned_group_id
		LEFT JOIN maintenance_plans p ON p.id = t.plan_id
		WHERE t.status::text IN ('open', 'in_progress', 'pending') AND t.archived_at IS NULL
		  AND (`+day+`::date BETWEEN $1 AND $2 OR `+day+`::date < CURRENT_DATE)`+scope+`
		ORDER BY `+day+`, t.title LIMIT 1000`, args...)
	if err == nil {
		type order struct {
			it      maintItem
			due     time.Time
			waiting bool
		}
		var orders []order
		var ids []string
		for rows.Next() {
			var it maintItem
			var due time.Time
			var waiting bool
			if rows.Scan(&it.ID, &it.Title, &it.Infra, &it.AssigneeID, &it.Group, &it.Minutes, &due, &waiting) != nil {
				continue
			}
			orders, ids = append(orders, order{it, due, waiting}), append(ids, it.ID)
		}
		rows.Close()
		people, err := assignees.Load(ctx, h.db, assignees.Maintenance, ids)
		if err != nil {
			componentLog("planer").Warn().Err(err).Msg("wartungskalender: zuständige")
		}
		for _, o := range orders {
			it, due, waiting := o.it, o.due, o.waiting
			it.Kind, it.URL = "maintenance", "/maintenance/tasks/"+it.ID
			it.Date = due.Local().Format(dayISO)
			staff(&it, people[it.ID])
			check(&it)
			if waiting {
				it.Title = "⌛ " + it.Title // wartet: nie überfällig
				if it.Date < today && due.Before(first) {
					continue
				}
			} else if it.Date < today {
				it.Overdue = true
				d.Overdue = append(d.Overdue, it)
				continue
			}
			byDay[it.Date] = append(byDay[it.Date], it)
		}
	} else {
		componentLog("planer").Warn().Err(err).Msg("wartungskalender")
	}
	// geplante Wartungstermine (Jahresplan): wie Aufträge geprüft und mitgezählt;
	// vergangene stehen an ihrem Tag, nicht unter „Überfällig“ (sie werden beauftragt)
	if h.maint != nil {
		visits, err := h.maint.Repo().VisitsInRange(ctx, first, end, maintenance.VisitPlanned)
		if err != nil {
			componentLog("planer").Warn().Err(err).Msg("wartungstermine")
		}
		access := h.visitAccess(r)
		for _, v := range visits {
			if view, _ := access(v.PlanID); !view {
				continue
			}
			it := maintItem{ID: v.ID, Kind: "planned", Title: v.PlanName, Infra: v.InfraName, URL: "/maintenance/plans/" + v.PlanID,
				AssigneeID: derefOr(v.AssignedTo, derefOr(v.ResponsibleTo, "")), Group: v.GroupName, Minutes: v.EstimatedMin,
				Date: v.Day.Format(dayISO), Planned: true, OffPlan: v.OffPlan, StaffID: derefOr(v.AssignedTo, "")}
			staff(&it, v.Assignees)
			check(&it)
			byDay[it.Date] = append(byDay[it.Date], it)
		}
	}
	// Prüfpflichten der Anlagen
	if sight, sargs, ok := h.obligationSight(r, "o", 2); ok {
		if rows, err := h.db.Query(ctx, `SELECT o.infrastructure_id::text, o.title, COALESCE(i.name, ''), COALESCE(o.responsible_to::text, ''), o.next_due
			FROM infra_obligations o JOIN infrastructure i ON i.id = o.infrastructure_id
			WHERE o.next_due BETWEEN $1 AND $2 AND `+obligationNotSuperseded("o")+` AND `+sight+` ORDER BY o.next_due`, append([]any{first, end}, sargs...)...); err == nil {
			for rows.Next() {
				var it maintItem
				var due time.Time
				var infraID string
				if rows.Scan(&infraID, &it.Title, &it.Infra, &it.AssigneeID, &due) != nil {
					continue
				}
				it.Kind, it.URL, it.Date = "obligation", "/infrastructure/"+infraID+"?tab=checks", due.Format(dayISO)
				it.Assignee = names[it.AssigneeID]
				if it.AssigneeID != "" {
					check(&it)
				}
				byDay[it.Date] = append(byDay[it.Date], it)
			}
			rows.Close()
		}
	}
	for t := first; !t.After(end); t = t.AddDate(0, 0, 7) {
		var week []maintDay
		for i := 0; i < 7; i++ {
			day := t.AddDate(0, 0, i)
			ds := day.Format(dayISO)
			md := maintDay{plannerDay: plannerDay{Date: ds, Label: day.Format("2"), Short: weekdayShort[day.Weekday()], Holiday: free[ds],
				Weekend: day.Weekday() == time.Saturday || day.Weekday() == time.Sunday, Today: ds == today},
				InMonth: day.Month() == month.Month(), Items: byDay[ds]}
			for uid := range onShift[ds] {
				if absent[ds][uid] == "" {
					md.OnDuty++
					md.Avail = append(md.Avail, UserOption{ID: uid, Name: names[uid], Other: other[uid]})
				}
			}
			for _, it := range md.Items {
				md.Minutes += it.Minutes
				if it.Warn != "" {
					d.Warnings++
				}
			}
			d.Avail[ds] = md.Avail
			week = append(week, md)
		}
		d.Weeks = append(d.Weeks, week)
	}
	return d
}

// Hours: geplante Arbeitszeit eines Tages
func (m maintDay) Hours() string {
	if m.Minutes == 0 {
		return ""
	}
	return strings.Replace(strconv.FormatFloat(float64(m.Minutes)/60, 'f', 1, 64), ".", ",", 1) + " h"
}

// PlannerMaintSaveWeb: POST /planner/maintenance/{id} – Fälligkeit verschieben
// und/oder zuweisen (assigned_to leer = unverändert, "-" = niemand).
func (h *Handler) PlannerMaintSaveWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !h.hasPermRec(r, "maintenance.edit", "maintenance_task", id) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	ctx := r.Context()
	if !uuidInPathRe.MatchString(id) || !h.recordInScope(ctx, h.requestScope(r), "maintenance_task", id) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	_ = r.ParseForm()
	month := r.FormValue("month")
	back := func(msg string, err error) { plannerBack(w, r, "maintenance", "&month="+month, msg, err) }
	due, err := time.ParseInLocation(dayISO, r.FormValue("due_date"), time.Local)
	if err != nil {
		back("", errors.New("Datum ungültig"))
		return
	}
	assignee := r.FormValue("assigned_to")
	var title, oldDue, current string
	if err := h.db.QueryRow(ctx, `SELECT title, to_char(due_date, 'DD.MM.YYYY'), COALESCE(assigned_to::text, '') FROM maintenance_tasks WHERE id = $1::uuid`, id).Scan(&title, &oldDue, &current); err != nil {
		back("", errors.New("Wartungsauftrag nicht gefunden"))
		return
	}
	// Wartet der Auftrag mit Termin, gilt das Datum des Fensters der Wiedervorlage;
	// die Fälligkeit bleibt.
	if handled, werr := h.moveWaitDate(ctx, "maintenance", id, due, getUser(r).ID, duedate.AnswerFrom(r, r.FormValue("confirm_due") == "1")); handled {
		if duedate.WriteFreeDay(w, werr) {
			return
		}
		if werr != nil {
			back("", werr)
			return
		}
		if err := h.db.QueryRow(ctx, `SELECT due_date FROM maintenance_tasks WHERE id = $1::uuid`, id).Scan(&due); err != nil {
			back("", err)
			return
		}
		oldDue = due.Local().Format("02.01.2006")
		due = due.Local()
	}
	// Das Fenster schickt die jetzige Person immer mit: nur eine wirklich
	// andere Besetzung gilt als „von Hand besetzt“ (sonst käme eine geänderte
	// Besetzung des Plans nie mehr am Auftrag an).
	if assignee == current || (assignee == "-" && current == "") {
		assignee = ""
	}
	switch {
	case assignee == "", assignee == "-", uuidInPathRe.MatchString(assignee):
	default:
		back("", errors.New("Mitarbeiter ungültig"))
		return
	}
	var people []string // nil = die bisher Zuständigen
	switch {
	case assignee == "-":
		people = []string{}
	case uuidInPathRe.MatchString(assignee):
		people = []string{assignee}
	}
	check, err := duedate.Hand(ctx, h.db, duedate.HandInput{RefType: duedate.Maintenance, ID: id, Day: due, People: people},
		duedate.AnswerFrom(r, r.FormValue("confirm_due") == "1"))
	if duedate.WriteFreeDay(w, err) {
		return
	}
	if !check.Day.Equal(duedate.Day(due)) {
		due, _ = time.ParseInLocation(dayISO, check.Day.Format(dayISO), time.Local)
	}
	uid := getUser(r).ID
	newDue := due.Format("02.01.2006")
	// Termin, Besetzung und Merker der Handeingabe in einer Transaktion; ein unveränderter Termin wird nicht geschrieben
	moved := !check.Same() && newDue != oldDue
	var change assignees.Change
	err = pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
		if !check.Same() {
			if _, err := tx.Exec(ctx, `UPDATE maintenance_tasks SET due_date = $2 WHERE id = $1::uuid`, id, due); err != nil {
				return err
			}
		}
		if assignee != "" {
			// nur die Hauptperson wechselt, weitere Zuständige bleiben; „niemand“ entfernt alle (Verlauf schreibt SetMain)
			var err error
			if change, err = assignees.SetMain(ctx, tx, assignees.Maintenance, id, strings.TrimPrefix(assignee, "-"), uid); err != nil {
				return err
			}
			if change.Changed() {
				if _, err := tx.Exec(ctx, `UPDATE maintenance_tasks SET staff_manual = true, updated_at = NOW() WHERE id = $1::uuid`, id); err != nil {
					return err
				}
			}
		}
		if moved && h.maint != nil { // von Hand verschoben: merken, „anstehend ab“ neu
			if err := h.maint.Repo().AfterDueChangeTx(ctx, tx, id); err != nil {
				return err
			}
		}
		return duedate.Remember(ctx, tx, duedate.Maintenance, id, check, uid)
	})
	if err != nil {
		back("", err)
		return
	}
	if moved {
		h.addHistory(ctx, "maintenance_task", id, "update", "Fälligkeit", oldDue, newDue, "Im Planer verschoben", uid)
	}
	if change.Changed() {
		assignees.Notify(ctx, assignees.Maintenance, id, change, uid)
		if assignee != "-" && assignee != uid {
			h.notifyMaintAssigned(ctx, assignee, title, due, id)
		}
	}
	back(fmt.Sprintf("„%s“ auf %s geplant", title, due.Format("02.01.2006")), nil)
}

// PlannerVisitSaveWeb: POST /planner/maintenance-visits/{id} – geplanten
// Wartungstermin verschieben und/oder besetzen (wie PlannerMaintSaveWeb).
func (h *Handler) PlannerVisitSaveWeb(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	month := r.FormValue("month")
	back := func(msg string, err error) { plannerBack(w, r, "maintenance", "&month="+month, msg, err) }
	id := chi.URLParam(r, "id")
	if !uuidInPathRe.MatchString(id) || h.maint == nil {
		back("", errors.New("Termin ungültig"))
		return
	}
	if h.MaintLocked() {
		back("", errors.New(errMaintLater))
		return
	}
	ctx := r.Context()
	v, err := h.maint.GetVisit(ctx, id)
	if err != nil {
		back("", err)
		return
	}
	if !h.visitAllowed(r, v) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	due, err := time.ParseInLocation(dayISO, r.FormValue("due_date"), time.Local)
	if err != nil {
		back("", errors.New("Datum ungültig"))
		return
	}
	uid := getUser(r).ID
	var before, after *maintenance.Visit // Stand vor und nach dem Besetzen (nil: noch nicht besetzt)
	if !due.Equal(v.Day) {
		// gefragt wird für die Person, die danach zuständig ist
		if due, err = h.checkVisitDue(r, v, visitPerson(v, r.FormValue("assigned_to")), due, duedate.AnswerFrom(r, r.FormValue("confirm_due") == "1")); duedate.WriteFreeDay(w, err) {
			return
		}
		// wechselt auch die Person, wird beides in einem Schritt gespeichert
		assignee, current := r.FormValue("assigned_to"), derefOr(v.AssignedTo, "")
		switch {
		case uuidInPathRe.MatchString(assignee) && assignee != current:
			before, after, err = h.maint.MoveStaffVisit(ctx, id, due, maintenance.VisitStaff{Person: assignee}, uid)
		case assignee == maintenance.StaffNobody && current != "":
			before, after, err = h.maint.MoveStaffVisit(ctx, id, due, maintenance.VisitStaff{Person: assignee}, uid)
		default:
			err = h.maint.MoveVisit(ctx, id, due, uid)
		}
		if err != nil {
			back("", plannerVisitErr(err))
			return
		}
		h.addHistory(ctx, "maintenance_plan", v.PlanID, "update", "Termin", v.Day.Format("02.01.2006"), due.Format("02.01.2006"), "Wartungstermin im Planer verschoben", uid)
	} else {
		day, keep, err := h.checkVisitStaff(r, v, r.FormValue("assigned_to"), duedate.AnswerFrom(r, r.FormValue("confirm_due") == "1"))
		if duedate.WriteFreeDay(w, err) {
			return
		}
		if keep {
			// checkVisitStaff: bei keep eine neue Person
			before, after, err = h.maint.MoveStaffVisit(ctx, id, day, maintenance.VisitStaff{Person: r.FormValue("assigned_to")}, uid)
			if err != nil {
				back("", plannerVisitErr(err))
				return
			}
			if !day.Equal(v.Day) {
				h.addHistory(ctx, "maintenance_plan", v.PlanID, "update", "Termin", v.Day.Format("02.01.2006"), day.Format("02.01.2006"), "Wartungstermin im Planer verschoben", uid)
				due = day
			}
		}
	}
	current := derefOr(v.AssignedTo, "")
	switch assignee := r.FormValue("assigned_to"); {
	case assignee == "", assignee == current, assignee == "-" && current == "": // unverändert
	case assignee == maintenance.StaffNobody || uuidInPathRe.MatchString(assignee):
		if after == nil {
			if before, after, err = h.maint.StaffVisit(ctx, id, maintenance.VisitStaff{Person: assignee}, uid); err != nil {
				back("", plannerVisitErr(err))
				return
			}
		}
		h.addHistory(ctx, "maintenance_plan", v.PlanID, "update", "Zugewiesen", visitStaffText(before), visitStaffText(after), "Wartungstermin im Planer besetzt", uid)
	default:
		back("", errors.New("Mitarbeiter ungültig"))
		return
	}
	if err := h.maint.EnsurePlanTask(ctx, v.PlanID, uid); err != nil { // im Vorlauf: Auftrag gleich anlegen
		componentLog("wartung").Warn().Err(err).Str("plan", v.PlanID).Msg("auftrag nach änderung des termins")
	}
	back(fmt.Sprintf("„%s“ geplant am %s", v.PlanName, due.Format("02.01.2006")), nil)
}

// plannerVisitErr: Eingabefehler des Wartungsmoduls ohne technisches Präfix.
func plannerVisitErr(err error) error {
	if maintenance.IsInputError(err) {
		return errors.New(maintenance.InputMessage(err))
	}
	return err
}
