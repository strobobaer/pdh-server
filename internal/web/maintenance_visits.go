package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/duedate"
	"pdh/internal/modules/maintenance"
	"pdh/pkg/appsettings"
)

// Wartung: Jahresplan (geplante Termine) und Wartungsregeln.
//
//   POST /maintenance/plans/{id}/yearplan  Jahresplan eines Plans erzeugen/aktualisieren
//   POST /maintenance/yearplan             Jahresplan für alle aktiven Pläne (eigene Abteilungen)
//   POST /maintenance/rules                Vorlauf des Durchführungsauftrags (Arbeitstage)

const errMaintLater = "Wartung läuft – bitte später erneut versuchen"

// canMaintRules: Wartungsregeln gelten für alle Pläne – das Recht
// maintenance.admin muss deshalb überall gelten, nicht nur in einer Abteilung.
func (h *Handler) canMaintRules(r *http.Request) bool {
	u := getUser(r)
	if h.rbac == nil || u == nil {
		return false
	}
	all, _ := h.rbac.Scope(u.ID, string(u.Role), "maintenance.admin")
	return all
}

func maintPlural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}

// countText: „1 Ticket“ bzw. „3 Tickets“ in der Sprache lang.
func countText(lang string, n int, one, many string) string {
	return maintPlural(n, tr(lang, one), tr(lang, many))
}

// countLine: Zählzeile eines Baums – „1 Projekt“, sonst der Text der Mehrzahl („%d Projekte“).
func countLine(lang string, n int, one, many string) string {
	if n == 1 {
		return "1 " + tr(lang, one)
	}
	return fmt.Sprintf(tr(lang, many), n)
}

func yearPlanFragment(w http.ResponseWriter, ok bool, text string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if !ok {
		fmt.Fprintf(w, `<span style="color:var(--red);font-size:12px">%s</span>`, esc(text))
		return
	}
	fmt.Fprintf(w, `<span style="color:var(--green);font-size:12px"><i class="ti ti-check"></i> %s</span>`, esc(text))
}

// MaintenanceYearPlanWeb: POST /maintenance/plans/{id}/yearplan.
func (h *Handler) MaintenanceYearPlanWeb(w http.ResponseWriter, r *http.Request) {
	if h.MaintLocked() {
		http.Error(w, errMaintLater, http.StatusServiceUnavailable)
		return
	}
	id := chi.URLParam(r, "id")
	if !h.hasPermRec(r, "maintenance.edit", "maintenance_plan", id) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	n, err := h.maint.GenerateYearPlan(r.Context(), id, getUser(r).ID)
	if err != nil {
		yearPlanFragment(w, false, "Fehler: "+err.Error())
		return
	}
	if n == 0 {
		yearPlanFragment(w, true, "Jahresplan ist aktuell")
		return
	}
	yearPlanFragment(w, true, maintPlural(n, "Termin", "Termine")+" geplant")
}

// yearPlanFor erzeugt den Jahresplan für die Pläne, an denen die Person
// maintenance.edit hat; die übrigen werden übersprungen und gezählt.
func (h *Handler) yearPlanFor(r *http.Request, planIDs []string) (plans, visits, skipped int) {
	uid := getUser(r).ID
	for _, id := range planIDs {
		if !h.hasPermRec(r, "maintenance.edit", "maintenance_plan", id) {
			skipped++
			continue
		}
		n, err := h.maint.GenerateYearPlan(r.Context(), id, uid)
		if err != nil {
			if !maintenance.IsInputError(err) { // zählerbasierte Pläne haben keinen Jahresplan
				componentLog("wartung").Warn().Err(err).Str("plan", id).Msg("jahresplan nicht erzeugt")
			}
			continue
		}
		plans++
		visits += n
	}
	return plans, visits, skipped
}

func yearPlanAllText(plans, visits, skipped int) string {
	s := "Jahresplan für " + maintPlural(plans, "Plan", "Pläne") + " erzeugt (" + maintPlural(visits, "Termin", "Termine") + ")"
	if skipped > 0 {
		s += " · " + maintPlural(skipped, "Plan", "Pläne") + " anderer Abteilungen übersprungen"
	}
	return s
}

// MaintenanceYearPlanAllWeb: POST /maintenance/yearplan – alle aktiven Pläne.
func (h *Handler) MaintenanceYearPlanAllWeb(w http.ResponseWriter, r *http.Request) {
	if h.MaintLocked() {
		http.Error(w, errMaintLater, http.StatusServiceUnavailable)
		return
	}
	list, err := h.maint.Repo().ListPlans(r.Context(), "", false)
	if err != nil {
		yearPlanFragment(w, false, "Fehler: "+err.Error())
		return
	}
	var ids []string
	for _, p := range list {
		if p.Active {
			ids = append(ids, p.ID)
		}
	}
	yearPlanFragment(w, true, yearPlanAllText(h.yearPlanFor(r, ids)))
}

// MaintenanceRulesWeb: POST /maintenance/rules – Vorlauf in Arbeitstagen.
func (h *Handler) MaintenanceRulesWeb(w http.ResponseWriter, r *http.Request) {
	if h.MaintLocked() {
		http.Error(w, errMaintLater, http.StatusServiceUnavailable)
		return
	}
	if !h.canMaintRules(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	back := "/maintenance?tab=rules&notice="
	_ = r.ParseForm()
	_, hasLead := r.Form["lead_workdays"]
	_, hasArch := r.Form["archive_days"]
	if !hasLead && !hasArch {
		hasLead = true // wie bisher: ohne Angabe gilt der Vorlauf als fehlerhaft
	}
	n := 0
	if hasLead {
		var err error
		n, err = strconv.Atoi(r.FormValue("lead_workdays"))
		if err != nil || n < 0 || n > 60 {
			http.Redirect(w, r, back+url.QueryEscape("Der Vorlauf muss zwischen 0 und 60 Arbeitstagen liegen"), http.StatusSeeOther)
			return
		}
	}
	if hasArch {
		if _, err := parseArchiveDays(r.FormValue("archive_days")); err != nil {
			http.Redirect(w, r, back+url.QueryEscape(err.Error()), http.StatusSeeOther)
			return
		}
	}
	if hasLead {
		if err := h.setUpdateSetting(r.Context(), appsettings.KeyMaintenanceLeadWorkdays, strconv.Itoa(n)); err != nil {
			http.Error(w, "Einstellung konnte nicht gespeichert werden", http.StatusInternalServerError)
			return
		}
	}
	if hasArch {
		if err := h.saveArchiveDays(r.Context(), "maintenance_task", r.FormValue("archive_days")); err != nil {
			http.Error(w, "Einstellung konnte nicht gespeichert werden", http.StatusInternalServerError)
			return
		}
	}
	http.Redirect(w, r, back+url.QueryEscape("Gespeichert"), http.StatusSeeOther)
}

// ── Geplante Termine im Kalender: verschieben, besetzen, zurück zum Plan ──

// visitGuard: Termin laden und prüfen – Wartungssperre, vorhanden, Recht am Plan
// (maintenance.edit in seiner Abteilung). Beteiligt sein reicht nicht.
func (h *Handler) visitGuard(w http.ResponseWriter, r *http.Request) (*maintenance.Visit, bool) {
	id := chi.URLParam(r, "id")
	if !uuidInPathRe.MatchString(id) {
		completionJSON(w, http.StatusBadRequest, map[string]any{"error": "Termin ungültig"})
		return nil, false
	}
	if h.MaintLocked() {
		completionJSON(w, http.StatusServiceUnavailable, map[string]any{"error": errMaintLater})
		return nil, false
	}
	v, err := h.maint.GetVisit(r.Context(), id)
	if err != nil {
		if errors.Is(err, maintenance.ErrVisitNotFound) {
			completionJSON(w, http.StatusNotFound, map[string]any{"error": err.Error()})
		} else {
			completionJSON(w, http.StatusBadRequest, map[string]any{"error": friendlyDBError(err)})
		}
		return nil, false
	}
	if !h.hasPermRec(r, "maintenance.edit", "maintenance_plan", v.PlanID) {
		completionJSON(w, http.StatusForbidden, map[string]any{"error": "Keine Berechtigung, diesen Termin zu ändern."})
		return nil, false
	}
	return v, true
}

// visitDone: Antwort nach einer Änderung – Verlauf am Plan, Auftrag anlegen,
// falls der (neue) Termin schon im Vorlauf liegt.
func (h *Handler) visitDone(w http.ResponseWriter, r *http.Request, v *maintenance.Visit, err error, field, oldV, newV, what string) {
	if err != nil {
		if maintenance.IsInputError(err) {
			completionJSON(w, http.StatusBadRequest, map[string]any{"error": maintenance.InputMessage(err)})
			return
		}
		if errors.Is(err, maintenance.ErrVisitNotFound) {
			completionJSON(w, http.StatusNotFound, map[string]any{"error": err.Error()})
			return
		}
		completionJSON(w, http.StatusBadRequest, map[string]any{"error": friendlyDBError(err)})
		return
	}
	ctx := r.Context()
	uid := getUser(r).ID
	if field != "Besetzung" || oldV != newV { // nur gespeichert, nichts geändert: kein Eintrag
		h.addHistory(ctx, "maintenance_plan", v.PlanID, "update", field, oldV, newV, "Wartungstermin im Kalender "+what, uid)
	}
	if err := h.maint.EnsurePlanTask(ctx, v.PlanID, uid); err != nil {
		componentLog("wartung").Warn().Err(err).Str("plan", v.PlanID).Msg("auftrag nach änderung des termins")
	}
	completionJSON(w, http.StatusOK, map[string]any{"success": true})
}

func decodeVisitJSON(w http.ResponseWriter, r *http.Request, into any) bool {
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<10)).Decode(into); err != nil {
		completionJSON(w, http.StatusBadRequest, map[string]any{"error": "ungültige Daten"})
		return false
	}
	return true
}

// MaintenanceVisitMoveWeb: POST /maintenance/visits/{id}/move {to_date}.
func (h *Handler) MaintenanceVisitMoveWeb(w http.ResponseWriter, r *http.Request) {
	v, ok := h.visitGuard(w, r)
	if !ok {
		return
	}
	var in struct {
		ToDate     string `json:"to_date"`
		ConfirmDue bool   `json:"confirm_due"`
	}
	if !decodeVisitJSON(w, r, &in) {
		return
	}
	to, err := time.ParseInLocation(dayISO, in.ToDate, time.Local)
	if err != nil {
		completionJSON(w, http.StatusBadRequest, map[string]any{"error": "Datum ungültig"})
		return
	}
	if !to.Equal(v.Day) {
		if to, err = h.checkVisitDue(r, v, visitPerson(v, ""), to, duedate.AnswerFrom(r, in.ConfirmDue)); duedate.WriteFreeDay(w, err) {
			return
		}
	}
	err = h.maint.MoveVisit(r.Context(), v.ID, to, getUser(r).ID)
	h.visitDone(w, r, v, err, "Termin", v.Day.Format("02.01.2006"), to.Format("02.01.2006"), "verschoben")
}

// visitPerson: wer nach dem Speichern zuständig ist. assignee wie im Planer: "" = unverändert, "-" = niemand.
func visitPerson(v *maintenance.Visit, assignee string) []string {
	switch {
	case assignee == "-":
	case uuidInPathRe.MatchString(assignee):
		return []string{assignee}
	case v.AssignedTo != nil && *v.AssignedTo != "":
		return []string{*v.AssignedTo}
	}
	return []string{}
}

// checkVisitDue: Rückfrage, wenn ein geplanter Termin auf einen freien Tag gelegt wird. Liefert den Tag, der
// gelten soll. Von Hand verschobene Termine verlegt der Nachlauf nie.
func (h *Handler) checkVisitDue(r *http.Request, v *maintenance.Visit, people []string, to time.Time, a duedate.Answer) (time.Time, error) {
	if duedate.Day(to).Before(duedate.Day(time.Now())) {
		return to, nil // Vergangenheit lehnt MoveVisit selbst ab
	}
	res, err := duedate.Hand(r.Context(), h.db, duedate.HandInput{RefType: duedate.Maintenance, People: people, Day: to}, a)
	if err != nil {
		return to, err
	}
	if res.Day.Equal(duedate.Day(to)) {
		return to, nil
	}
	return time.ParseInLocation(dayISO, res.Day.Format(dayISO), time.Local)
}

// checkVisitStaff: Wird nur die Person gewechselt und ist sie am geplanten Tag abwesend, wird gefragt. keep =
// die Antwort (Vorschlag oder trotzdem) gilt; der Tag ist dann mit MoveVisit als von Hand gesetzt zu speichern.
func (h *Handler) checkVisitStaff(r *http.Request, v *maintenance.Visit, assignee string, a duedate.Answer) (day time.Time, keep bool, err error) {
	if !uuidInPathRe.MatchString(assignee) || assignee == derefOr(v.AssignedTo, "") || duedate.Day(v.Day).Before(duedate.Day(time.Now())) {
		return v.Day, false, nil
	}
	fe, err := duedate.Check(r.Context(), h.db, v.Day, []string{assignee}, time.Now())
	if err != nil {
		componentLog("faelligkeit").Warn().Err(err).Str("termin", v.ID).Msg("besetzung nicht geprüft")
		return v.Day, false, nil
	}
	switch {
	case fe == nil || fe.Reason != duedate.Absence:
		return v.Day, false, nil
	case a.Use != "" && a.Use == fe.Suggest.Format(dayISO):
		day, err = time.ParseInLocation(dayISO, a.Use, time.Local)
		return day, err == nil, err
	case a.Keep:
		return v.Day, true, nil
	}
	return v.Day, false, fe
}

// MaintenanceVisitStaffWeb: POST /maintenance/visits/{id}/staff {assigned_to, group_id}. Person wie im Planer:
// leer = unverändert, „-“ = niemand (entfernt alle). Gruppe: fehlt = unverändert, leer = keine.
func (h *Handler) MaintenanceVisitStaffWeb(w http.ResponseWriter, r *http.Request) {
	v, ok := h.visitGuard(w, r)
	if !ok {
		return
	}
	var in struct {
		AssignedTo string  `json:"assigned_to"`
		GroupID    *string `json:"group_id"`
		ConfirmDue bool    `json:"confirm_due"`
	}
	if !decodeVisitJSON(w, r, &in) {
		return
	}
	personOK := in.AssignedTo == "" || in.AssignedTo == maintenance.StaffNobody || uuidInPathRe.MatchString(in.AssignedTo)
	if !personOK || (in.GroupID != nil && *in.GroupID != "" && !uuidInPathRe.MatchString(*in.GroupID)) {
		completionJSON(w, http.StatusBadRequest, map[string]any{"error": "Person oder Gruppe ungültig"})
		return
	}
	day, keep, err := h.checkVisitStaff(r, v, in.AssignedTo, duedate.AnswerFrom(r, in.ConfirmDue))
	if duedate.WriteFreeDay(w, err) {
		return
	}
	staff := maintenance.VisitStaff{Person: in.AssignedTo, Group: in.GroupID, Seen: v.Day}
	var before, after *maintenance.Visit
	if keep { // Tag (als Handtermin) und Person gemeinsam
		before, after, err = h.maint.MoveStaffVisit(r.Context(), v.ID, day, staff, getUser(r).ID)
		if err == nil && !day.Equal(before.Day) {
			h.addHistory(r.Context(), "maintenance_plan", v.PlanID, "update", "Termin", before.Day.Format("02.01.2006"), day.Format("02.01.2006"), "Wartungstermin verschoben", getUser(r).ID)
		}
	} else {
		before, after, err = h.maint.StaffVisit(r.Context(), v.ID, staff, getUser(r).ID)
	}
	oldText, newText := "", ""
	if err == nil {
		oldText, newText = visitStaffText(before), visitStaffText(after)
	}
	h.visitDone(w, r, v, err, "Besetzung", oldText, newText, "besetzt")
}

// MaintenanceVisitResetWeb: POST /maintenance/visits/{id}/reset – Tag und Besetzung aus dem Plan.
func (h *Handler) MaintenanceVisitResetWeb(w http.ResponseWriter, r *http.Request) {
	v, ok := h.visitGuard(w, r)
	if !ok {
		return
	}
	err := h.maint.ResetVisit(r.Context(), v.ID, getUser(r).ID)
	h.visitDone(w, r, v, err, "Termin", v.Day.Format("02.01.2006"), v.CalcDay.Format("02.01.2006"), "zurückgesetzt")
}

// visitStaffText: Besetzung eines Termins für den Verlauf – alle Zuständigen und die Gruppe.
func visitStaffText(v *maintenance.Visit) string {
	var parts []string
	if names := assigneeNames(v.Assignees); names != "" {
		parts = append(parts, names)
	}
	if v.GroupName != "" {
		parts = append(parts, "Gruppe "+v.GroupName)
	}
	if len(parts) == 0 {
		return "niemand"
	}
	return strings.Join(parts, " · ")
}

// visitAccess: je Plan (zwischengespeichert), ob die Person seine geplanten
// Termine sehen (maintenance.view) und ändern (maintenance.edit) darf –
// Abteilungssperre der Rolle und Abteilung des Rechts zählen.
func (h *Handler) visitAccess(r *http.Request) func(planID string) (view, edit bool) {
	scope := h.scopeAllowedIDs(r, "maintenance_plan")
	type acc struct{ view, edit bool }
	memo := map[string]acc{}
	signedIn := getUser(r) != nil && getUser(r).ID != ""
	return func(planID string) (bool, bool) {
		if a, ok := memo[planID]; ok {
			return a.view, a.edit
		}
		var a acc
		if scope.OK(planID) {
			a.view = h.hasPermRec(r, "maintenance.view", "maintenance_plan", planID)
			a.edit = a.view && signedIn && h.hasPermRec(r, "maintenance.edit", "maintenance_plan", planID)
		}
		memo[planID] = a
		return a.view, a.edit
	}
}

// visitAllowed: darf die Person diesen Termin ändern (Formulare im Planer)?
func (h *Handler) visitAllowed(r *http.Request, v *maintenance.Visit) bool {
	return h.hasPermRec(r, "maintenance.edit", "maintenance_plan", v.PlanID)
}

// ganttVisits: geplante Wartungstermine der nächsten 12 Monate als Balken
// (ein Tag, nicht ziehbar). DetailURL ist die Plan-Seite – so prüft
// scopeGantt die Abteilung des Plans.
func (h *Handler) ganttVisits(ctx context.Context, now time.Time) []GanttItem {
	if h.maint == nil {
		return nil
	}
	from := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	visits, err := h.maint.Repo().VisitsInRange(ctx, from, from.AddDate(1, 0, 0), maintenance.VisitPlanned)
	if err != nil {
		componentLog("wartung").Warn().Err(err).Msg("gantt: wartungstermine")
		return nil
	}
	items := make([]GanttItem, 0, len(visits))
	for _, v := range visits {
		day := v.Day.Format("2006-01-02")
		items = append(items, GanttItem{ID: v.ID, RefType: "maintenance_planned", Title: v.PlanName, StartISO: day, EndISO: day,
			IsPlanned: true, IsUpcoming: true, Color: "#c99a3c", DetailURL: "/maintenance/plans/" + v.PlanID})
	}
	return items
}

// boardShowsKind: zeigt der Leitstand diese Art (geplante Wartungstermine
// gehören zur Art „maintenance“) und – bei Zuordnung – diesen Eintrag?
func boardShowsKind(board *leitstand, boardIDs map[string]map[string]bool, kind, id string) bool {
	typ := kind
	if kind == "maintenance_planned" {
		typ = "maintenance"
	}
	if !board.HasType(typ) {
		return false
	}
	return boardIDs == nil || boardIDs[kind][id]
}
