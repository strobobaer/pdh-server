package web

import (
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/assignees"
)

// Vorschau eines Vorgangs fuer die Liste (Entwurf 5.3: „Am breiten Bildschirm
// Detail rechts daneben“). Sie zeigt Kopf, Schilder und Eckdaten; gearbeitet
// wird auf der Detailseite, die der Knopf „Öffnen“ oeffnet. Kein neues Recht:
// die Abteilungs-Sichtbarkeit des Moduls gilt wie in der Liste.

type workPeekData struct {
	Kind                                   workKind
	ID, Title                              string
	Status, StatusLabel, StatusClass       string
	Priority, PriorityLabel, PriorityClass string
	InfraName, Who, Created, Due           string
	CreatedAt                              time.Time // für gedruckte Scheine: dort zählt das Datum, nicht „vor 3 Tagen“
	Overdue, HasPrio, HasDue               bool
	URL                                    string // Detailseite
	WaitText, WaitReason                   string // Wartet (wait.go)
	WaitDue                                bool
	Paused                                 bool   // Wartung unterbrochen (WaitText nennt es dann)
	Planned                                bool   // geplant in produktionsfreier Zeit
	Origin                                 string // Herkunft („App“, Name des Fremdsystems …), "" = von Hand (peekOrigin)
	OriginLogo                             *OriginLogo
}

// peekOrigin setzt Herkunft und Logo eines Vorgangs (Kurzansicht, Lesebereich) – nur für angemeldete Personen, der
// Profilname wie in den Listen nur mit dem Recht, den Abgleich zu sehen.
func (h *Handler) peekOrigin(r *http.Request, d *workPeekData) {
	u := getUser(r)
	if u == nil || u.ID == "" {
		return
	}
	texts, logos := h.originInfo(r.Context(), d.Kind.Key, []string{d.ID}, h.syncProfileVisible(r.Context(), u.ID, string(u.Role)))
	d.Origin, d.OriginLogo = texts[d.ID], logos[d.ID]
}

// workPeekRow: die Eckdaten eines Vorgangs (Art-unabhaengig, ohne Statusfilter).
func (h *Handler) workPeekRow(r *http.Request, k workKind, id string) (workPeekData, error) {
	d := workPeekData{Kind: k, ID: id, HasPrio: !k.NoPrio, HasDue: !k.NoDue, URL: k.Detail + id}
	group := exprOr(k.GroupExpr, `r.assigned_group_id`)
	who := `COALESCE(NULLIF(TRIM(u.first_name || ' ' || u.last_name), ''), g.name, '')`
	userJoin := `r.assigned_to`
	switch k.Key {
	case "task":
		userJoin = `NULL::uuid`
		who = `COALESCE((SELECT string_agg(TRIM(au.first_name || ' ' || au.last_name), ', ' ORDER BY au.last_name)
		          FROM task_assignees ta JOIN users au ON au.id = ta.user_id WHERE ta.task_id = r.id), g.name, '')`
	case "setup":
		userJoin = `COALESCE(r.assigned_to, r.created_by)`
	}
	if k.Key != "task" && assignees.Supported(k.Key) { // erste Person, weitere als „+n“
		who = `COALESCE(NULLIF(TRIM(u.first_name || ' ' || u.last_name), '') || ` + assigneeMoreSQL(k.Key, "r") + `, g.name, '')`
	}
	var due, waitUntil *time.Time
	var created time.Time
	wait := `NULL::date, ''`
	if waitKinds[k.Key] {
		wait = `r.wait_until, COALESCE(r.wait_reason, '')`
	}
	err := h.db.QueryRow(r.Context(), `
		SELECT r.id::text, COALESCE(`+exprOr(k.TitleExpr, `r.title`)+`, ''), r.status::text,
		       `+k.PrioExpr+`, `+exprOr(k.DueExpr, `r.due_date`)+`, COALESCE(i.name, ''), `+who+`, r.created_at, `+wait+`, `+plannedColumn(k.Key, "r.")+`
		  FROM `+k.Table+` r
		  LEFT JOIN infrastructure i ON i.id = r.infrastructure_id
		  LEFT JOIN users u ON u.id = `+userJoin+`
		  LEFT JOIN user_groups g ON g.id = `+group+`
		 WHERE r.id = $1::uuid`, id).Scan(&d.ID, &d.Title, &d.Status, &d.Priority, &due, &d.InfraName, &d.Who, &created, &waitUntil, &d.WaitReason, &d.Planned)
	if err != nil {
		return d, err
	}
	d.StatusLabel, d.StatusClass = k.statusText(d.Status), statusClass(d.Status)
	if k.Key == "maintenance" && d.Status == "open" {
		d.StatusLabel = "Anstehend"
	}
	if d.HasPrio {
		d.PriorityLabel = severityWord(d.Priority)
		if k.Key == "fault" {
			d.PriorityClass = severityClass(d.Priority)
		} else {
			d.PriorityClass = priorityClass(d.Priority)
		}
	}
	if due != nil {
		now := time.Now()
		today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
		dl := time.Date(due.Year(), due.Month(), due.Day(), 0, 0, 0, 0, time.Local)
		d.Due, d.Overdue = dl.Format("02.01.2006"), dl.Before(today) &&
			(d.Status != waitStatus || k.Key == "maintenance" && h.maintLate(r.Context(), []string{id})[id])
	}
	d.WaitText, d.WaitDue = waitLine(ctxLang(r.Context()), d.Status, waitUntil, time.Now())
	if k.Key == "maintenance" && d.Status == waitStatus && h.frameOf(r) {
		if p, ok := h.maintPaused(r.Context(), []string{id})[id]; ok {
			d.Paused = true
			d.WaitText = pauseWaitText(maintPauseText(ctxLang(r.Context()), p), d.WaitText, waitUntil)
		}
	}
	d.Created, d.CreatedAt = timeAgo(created), created
	return d, nil
}

// WorkPeek: GET /work/{kind}/{id}/peek – Vorschau fuer die rechte Spalte.
func (h *Handler) WorkPeek(w http.ResponseWriter, r *http.Request) {
	k, ok := workKinds[chi.URLParam(r, "kind")]
	if !ok || h.db == nil {
		http.NotFound(w, r)
		return
	}
	id := chi.URLParam(r, "id")
	if h.movedWorkRedirect(w, r, k.Module, id, "peek") { // umgewandelt (record_moved)
		return
	}
	// Abteilungs-Sichtbarkeit wie in der Liste: unsichtbar = nicht vorhanden
	if scope := h.scopeAllowedIDs(r, k.Module); !scope.OK(id) {
		http.NotFound(w, r)
		return
	}
	if !h.workKindViewOK(r, k, id) { // Rüstzeiten: setup.view wie die Detailseite (bis 0.82.98 ohne)
		http.NotFound(w, r)
		return
	}
	d, err := h.workPeekRow(r, k, id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	h.renderFragment(w, "wa-peek", d)
}
