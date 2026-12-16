package web

import (
	"context"
	"fmt"
	"pdh/internal/core/assignees"
	"strings"

	"pdh/internal/core/archive"
)

// Hinweis an die Projektleitung, wenn ein Mitglied entfernt wird (Projektmodus B1, Aufgabe 9;
// eigene Datei seit der Korrekturrunde 1, K3): Die Ausnahme von der Sichtregel
// (testdata/construction_allow.txt) gilt nur hierfür – eine Zahl an die Projektleitung bzw. wer das
// Projekt angelegt hat; beide stehen immer in project_people und sehen alle gezählten Vorgänge.

// memberOpenAssignedSQL: offene, nicht archivierte Vorgänge an den Anlagen im Bau eines Projekts
// ($1), die der Person ($2) zugewiesen sind – Störungen, Tickets, Wartung, Rüstzeiten (assigned_to)
// und Aufgaben (task_assignees). „Offen“ wie im Archiv (archive.Kinds).
func memberOpenAssignedSQL() string {
	in := `infrastructure_id IN (SELECT infrastructure_id FROM infrastructure_construction WHERE project_id = $1::uuid)`
	open := func(kind string) string {
		return `archived_at IS NULL AND NOT (` + archive.Kinds[kind].DoneCond + `) AND ` + in
	}
	var parts []string
	for _, k := range []string{"fault", "ticket", "maintenance_task", "setup"} {
		mine := `assigned_to = $2::uuid`
		if assignees.Supported(k) { // auch weitere Zuständige (record_assignees)
			mine = `(` + mine + ` OR ` + assignees.Cond(k, archive.Kinds[k].Table, "$2::uuid") + `)`
		}
		parts = append(parts, `(SELECT count(*) FROM `+archive.Kinds[k].Table+` WHERE `+mine+` AND `+open(k)+`)`)
	}
	parts = append(parts, `(SELECT count(*) FROM tasks WHERE `+open("task")+
		` AND EXISTS (SELECT 1 FROM task_assignees ta WHERE ta.task_id = tasks.id AND ta.user_id = $2::uuid))`)
	return `SELECT ` + strings.Join(parts, " + ") + `,
	       EXISTS (SELECT 1 FROM project_people WHERE project_id = $1::uuid AND user_id = $2::uuid),
	       (SELECT name FROM projects WHERE id = $1::uuid),
	       (SELECT COALESCE(COALESCE(responsible_to, created_by)::text, '') FROM projects WHERE id = $1::uuid)`
}

// memberRemovedHint: Hinweis an die Projektleitung, wenn der entfernten Person noch offene Vorgänge
// an den Anlagen im Bau zugewiesen sind, die sie jetzt nicht mehr sieht.
func (h *Handler) memberRemovedHint(ctx context.Context, projectID, uid, name string) {
	var n int
	var still bool
	var project, lead string
	if err := h.db.QueryRow(ctx, memberOpenAssignedSQL(), projectID, uid).Scan(&n, &still, &project, &lead); err != nil {
		componentLog("projekte").Error().Err(err).Str("projekt", projectID).Msg("offene vorgänge des entfernten mitglieds")
		return
	}
	if n == 0 || still || lead == "" {
		return
	}
	h.systemNotify(ctx, []string{lead}, fmt.Sprintf("%s ist nicht mehr Mitglied im Projekt „%s“. %d offene Vorgänge an Anlagen im Bau sind der Person weiter zugewiesen – ohne das Sonderrecht „Anlagen im Bau“ sieht sie sie nicht mehr. Bitte prüfen und gegebenenfalls neu zuweisen.", name, project, n))
}
