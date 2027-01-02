package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"pdh/internal/core/assignees"
)

// Zuweisung (Broker-Eingang): alle offenen, nicht zugewiesenen Vorgaenge der
// Arten, fuer die der Benutzer Broker ist, auf einer Seite - jeder Vorgang
// laesst sich direkt einer Person, einer Gruppe oder sich selbst zuweisen.
// Nur fuer Broker (users.broker_*). Der neue Zustaendige bekommt den
// Aenderungshinweis von PDH-System (pdh_system.go).

const assignmentBoardLimit = 200

type AssignmentBoardData struct {
	BaseData
	Groups []unassignedGroup
	Users  []UserOption
	Teams  []groupView
	Total  int
}

// brokerFor: ist der Benutzer Broker fuer diese Art (ref wie in unassignedKinds)?
func (h *Handler) brokerFor(ctx context.Context, userID, ref string) bool {
	flags := h.brokerFlags(ctx, userID)
	for i, def := range unassignedKinds {
		if def.ref == ref {
			return flags[i]
		}
	}
	return false
}

func (h *Handler) isBroker(ctx context.Context, userID string) bool {
	f := h.brokerFlags(ctx, userID)
	return f[0] || f[1] || f[2] || f[3]
}

// AssignmentBoardPage: GET /assignments
func (h *Handler) AssignmentBoardPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := getUser(r)
	admin := h.canManageRoles(r)
	if !h.isBroker(ctx, u.ID) && !admin {
		http.Error(w, "Die Zuweisung steht nur Brokern und Administratoren zur Verfügung.", http.StatusForbidden)
		return
	}
	data := AssignmentBoardData{
		BaseData: h.baseData(r, "assignments", "Zuweisung", "Offene Vorgänge ohne Zuweisung"),
		// alle Arten zeigen – zuweisen darf der Broker der Art bzw. ein Admin
		Groups: h.brokerUnassigned(ctx, r, u.ID, assignmentBoardLimit, true, admin),
		Users:  h.assigneeOptions(ctx),
		Teams:  h.loadGroups(ctx),
	}
	for _, g := range data.Groups {
		data.Total += len(g.Items) + g.More
	}
	h.render(w, "assignment_board", data)
}

// AssignmentBoardAssign: POST /assignments/{ref}/{id} mit target = "me",
// "u:<Benutzer-ID>" oder "g:<Gruppen-ID>". Zugewiesen wird nur, solange der
// Vorgang noch frei ist - greifen zwei Broker gleichzeitig zu, gewinnt der erste.
func (h *Handler) AssignmentBoardAssign(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := getUser(r)
	ref, id := chi.URLParam(r, "ref"), chi.URLParam(r, "id")
	table, ok := groupTable(ref)
	if !ok || ref == "project" || ref == "maintenance_plan" || !(h.brokerFor(ctx, u.ID, ref) || h.canManageRoles(r)) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	if s := h.requestScope(r); s != nil && !h.recordInScope(ctx, s, ref, id) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	if err := h.recordWritable(ctx, ref, id); err != nil { // archiviert (archive_guard.go)
		assignBoardResult(w, false, h.archiveBlockMsg(r))
		return
	}
	_ = r.ParseForm()
	label, why, err := h.assignUnassigned(ctx, ref, table, id, r.FormValue("target"), u.ID, false)
	switch {
	case err != nil:
		componentLog("zuweisung").Error().Err(err).Str("art", ref).Str("id", id).Msg("zuweisen fehlgeschlagen")
		assignBoardResult(w, false, "Zuweisen hat nicht geklappt.")
	case why != "":
		assignBoardResult(w, false, why)
	default:
		assignBoardResult(w, true, "Zugewiesen an "+label)
	}
}

const msgAssignTaken = "Schon vergeben – jemand anderes hat den Vorgang inzwischen zugewiesen."

// assignUnassigned weist einen freien Vorgang zu: target = "me", "u:<Benutzer-ID>" oder "g:<Gruppen-ID>". label = wem;
// why = Ablehnung in Worten. Rechte prüft der Aufrufer. member: an einer Anlage im Bau muss die Person Projektmitglied
// sein (im Web prüft das schon constructionAssignCheck).
func (h *Handler) assignUnassigned(ctx context.Context, ref, table, id, target, actor string, member bool) (label, why string, err error) {
	target = strings.TrimSpace(target)
	if target == "me" {
		target = "u:" + actor
	}
	kind, who, _ := strings.Cut(target, ":")
	if who == "" || (kind != "u" && kind != "g") {
		return "", "Bitte eine Person oder Gruppe auswählen.", nil
	}
	if kind == "u" {
		label = h.chatUserName(ctx, who)
	} else {
		_ = h.db.QueryRow(ctx, `SELECT name FROM user_groups WHERE id = $1::uuid`, who).Scan(&label)
	}
	if label == "" {
		return "", "Person oder Gruppe nicht gefunden.", nil
	}
	if kind == "u" && member {
		var infra string
		if err := h.db.QueryRow(ctx, `SELECT COALESCE(infrastructure_id::text, '') FROM `+table+` WHERE id = $1::uuid`, id).Scan(&infra); err != nil {
			return "", "", err
		}
		err := pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error { return h.constructionAssignDenied(ctx, tx, infra, []string{who}) })
		if err != nil {
			return "", err.Error(), nil
		}
	}
	var done bool
	if kind == "u" {
		done, err = h.assignFree(ctx, ref, table, id, who, actor, true) // samt Verlauf
	} else {
		var tag pgconn.CommandTag
		tag, err = h.db.Exec(ctx, fmt.Sprintf(`UPDATE %s SET assigned_group_id = $1::uuid%s WHERE id = $2::uuid AND %s`,
			table, staffManualSQL(ref), unassignedSQL(ref == "task")), who, id)
		done = tag.RowsAffected() > 0
	}
	switch {
	case errors.Is(err, assignees.ErrUnknownUser):
		return "", err.Error(), nil
	case err != nil:
		return "", "", err
	case !done:
		return "", msgAssignTaken, nil
	}
	if kind == "g" {
		h.addHistory(ctx, ref, id, "people", "assigned_group_id", "", who, "Vom Broker der Gruppe zugewiesen", actor)
	}
	return label, "", nil
}

// unassignedSQL: Bedingung „niemand zugewiesen“ (keine Person, keine Gruppe) für
// UPDATE/INSERT … WHERE; Aufgaben haben mehrere Zuständige in task_assignees.
func unassignedSQL(task bool) string {
	if task {
		return `assigned_group_id IS NULL AND NOT EXISTS (SELECT 1 FROM task_assignees a WHERE a.task_id = tasks.id)`
	}
	return `assigned_to IS NULL AND assigned_group_id IS NULL`
}

// assignBoardResult: Rueckmeldung, die die Zeile auf der Seite ersetzt.
func assignBoardResult(w http.ResponseWriter, ok bool, msg string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if ok {
		fmt.Fprintf(w, `<div class="ab-done"><i class="ti ti-circle-check"></i> %s</div>`, esc(msg))
		return
	}
	fmt.Fprintf(w, `<div class="ab-err"><i class="ti ti-alert-circle"></i> %s</div>`, esc(msg))
}
