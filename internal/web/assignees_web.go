package web

// Mehrere Zuständige (0.82.202) in der Oberfläche: Formular „Personen und Gruppe“ an Ticket und
// Störung. Geschrieben wird nur über internal/core/assignees.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"pdh/internal/core/assignees"
	"pdh/pkg/database"
)

// notifyUnassigned: Hinweis an Personen, die nicht mehr zuständig sind (auch über die
// Schnittstelle, assignees.SetRemovedHook). Neue Personen meldet die Änderungswarteschlange.
func (h *Handler) notifyUnassigned(ctx context.Context, refType, id string, removed []string, _ string) {
	h.systemNotify(ctx, removed, fmt.Sprintf("Du bist nicht mehr zuständig: %s „%s“.", recordModules[refType].Label, h.recordTitle(ctx, refType, id)))
}

// assigneesOf: Zuständige eines Vorgangs in Reihenfolge (erste = hauptzuständig).
func (h *Handler) assigneesOf(ctx context.Context, refType, id string) []assignees.Person {
	if h.db == nil {
		return nil
	}
	all, err := assignees.Load(ctx, h.db, refType, []string{id})
	if err != nil {
		componentLog("zustaendige").Warn().Err(err).Str(refType, id).Msg("zuständige lesen")
	}
	return all[id]
}

func assigneeNames(list []assignees.Person) string {
	names := make([]string, 0, len(list))
	for _, p := range list {
		names = append(names, p.Name)
	}
	return strings.Join(names, ", ")
}

// savePeopleWithAssignees speichert Zuständige (Liste) und Verantwortlichen in einer
// Transaktion. assigned_to führt die Datenbank selbst nach (Position 1). Wer nicht mehr
// zuständig ist, bekommt einen Hinweis; neue Personen meldet die Änderungswarteschlange.
// false = schon beantwortet.
func (h *Handler) savePeopleWithAssignees(w http.ResponseWriter, r *http.Request, refType, id, table string) bool {
	ctx := r.Context()
	u := getUser(r)
	old := h.recordPeople(ctx, refType, id)
	fail := func(err error) bool {
		switch {
		case errors.Is(err, assignees.ErrTooMany), errors.Is(err, assignees.ErrUnknownUser):
			http.Error(w, err.Error(), http.StatusBadRequest)
		case errors.Is(err, assignees.ErrNotFound):
			http.Error(w, err.Error(), http.StatusNotFound)
		default:
			http.Error(w, database.UserError(err).Error(), refusedCode(err, http.StatusInternalServerError))
		}
		return false
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return fail(err)
	}
	defer tx.Rollback(ctx)
	change, err := assignees.Set(ctx, tx, refType, id, r.Form["assignees"], u.ID)
	if err != nil {
		return fail(err)
	}
	_, hasResponsible := r.Form["responsible_to"]
	responsible := r.FormValue("responsible_to")
	if hasResponsible && responsible != old.ResponsibleID {
		if _, err := tx.Exec(ctx, fmt.Sprintf(`UPDATE %s SET responsible_to=$1, updated_at=NOW() WHERE id=$2`, table), nullID(responsible), id); err != nil {
			return fail(err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fail(err)
	}
	if hasResponsible && responsible != old.ResponsibleID {
		h.addHistory(ctx, refType, id, "people", "responsible_to", old.ResponsibleID, responsible, "Verantwortlicher Mitarbeiter geändert", u.ID)
	}
	assignees.Notify(ctx, refType, id, change, u.ID)
	return true
}
