package web

import (
	"errors"
	"net/http"
	"net/url"

	"github.com/go-chi/chi/v5"
	"pdh/internal/core/timecheck"
	"pdh/internal/modules/projects"
	"pdh/internal/modules/tasks"
	"pdh/pkg/database"
)

// Endgültig löschen aus dem Menüband (0.82.496): dieselben Dienste wie DELETE /api/v1/tasks/{id} und
// /api/v1/projects/{id}. Recht und Abteilung prüft gateRules (Bereichsadministrator, perm_gate.go).

// TaskDeleteWeb: POST /tasks/{id}/delete-web. Mit gebuchter Zeit oder offener Arbeit am Terminal bleibt die
// Aufgabe (409); mit Lagerbuchungen wird sie verworfen und archiviert, die Meldung steht dann in ?msg=.
func (h *Handler) TaskDeleteWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if err := h.tasks.Delete(r.Context(), id); err != nil {
		var ai *database.ArchivedInstead
		switch {
		case errors.As(err, &ai):
			http.Redirect(w, r, "/tasks?msg="+url.QueryEscape(ai.Error()), http.StatusSeeOther)
		case errors.Is(err, tasks.ErrTimeBooked), errors.Is(err, tasks.ErrWorkOpen):
			http.Error(w, h.errText(r, err), http.StatusConflict)
		case tasks.DeleteBusy(err):
			http.Error(w, tr(h.requestLang(r), "Auf die Aufgabe wird gerade gebucht – bitte gleich noch einmal versuchen."), http.StatusConflict)
		default:
			http.Error(w, h.errText(r, err), refusedCode(err, http.StatusInternalServerError))
		}
		return
	}
	http.Redirect(w, r, "/tasks", http.StatusSeeOther)
}

// ProjectDeleteWeb: POST /projects/{id}/delete-web. Mit Anlagen im Bau, gebuchter oder laufender Zeit bleibt es (409).
func (h *Handler) ProjectDeleteWeb(w http.ResponseWriter, r *http.Request) {
	if err := h.projects.Delete(r.Context(), chi.URLParam(r, "id")); err != nil {
		code := refusedCode(err, http.StatusInternalServerError)
		switch {
		case projects.DeleteKept(err):
			code = http.StatusConflict
		case timecheck.DeleteBusy(err):
			http.Error(w, tr(h.requestLang(r), "Auf das Projekt wird gerade gebucht – bitte gleich noch einmal versuchen."), http.StatusConflict)
			return
		}
		http.Error(w, h.errText(r, err), code)
		return
	}
	http.Redirect(w, r, "/projects", http.StatusSeeOther)
}
