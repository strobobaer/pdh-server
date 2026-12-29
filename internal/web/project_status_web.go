package web

import (
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/modules/projects"
)

// ProjectStatusWeb: POST /projects/{id}/status (Menüband „Status“) – nur der Status, mit Eintrag im Verlauf. Felder:
// status = neu, old = der angezeigte (inzwischen geändert → 409). Recht: projects.edit am Projekt (auch perm_gate.go).
func (h *Handler) ProjectStatusWeb(w http.ResponseWriter, r *http.Request) {
	id, lang := chi.URLParam(r, "id"), h.requestLang(r)
	if !bareUUIDRe.MatchString(id) {
		http.Error(w, tr(lang, "Vorgang nicht gefunden"), http.StatusNotFound)
		return
	}
	if !h.hasPermRec(r, "projects.edit", "project", id) {
		http.Error(w, tr(lang, "Keine Berechtigung"), http.StatusForbidden)
		return
	}
	err := h.projects.SetStatus(r.Context(), id, projects.Status(r.FormValue("old")), projects.Status(r.FormValue("status")), getUser(r).ID)
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, pgx.ErrNoRows):
		http.Error(w, tr(lang, "Vorgang nicht gefunden"), http.StatusNotFound)
	case errors.Is(err, projects.ErrStatusUnknown):
		http.Error(w, tr(lang, err.Error()), http.StatusBadRequest)
	case errors.Is(err, projects.ErrStatusChanged):
		http.Error(w, tr(lang, err.Error()), http.StatusConflict)
	default:
		componentLog("projekte").Error().Err(err).Msg("status ändern")
		http.Error(w, tr(lang, "Nicht gespeichert"), http.StatusInternalServerError)
	}
}

// projectStatusItem: Taste „Status“ mit allen Status; der jetzige ist markiert und ohne Aktion.
func projectStatusItem(lang, id string, act workAct, now string) ribbonItem {
	it := ribbonItem{Key: "prj-status", Label: tr(lang, "Status"), Icon: "ti-progress"}
	if !act.OK || id == "" {
		return stockGate(lang, it, act)
	}
	it.Tip = tr(lang, "Status") + ": " + tr(lang, projectStatusLabel(now))
	for _, d := range projectStatusDefs {
		e := ribbonItem{Key: "prj-st-" + d.Key, Label: tr(lang, projectStatusLabel(d.Key)), Icon: d.Icon, Action: "prj-status", Arg: id + ":" + now + ":" + d.Key}
		if d.Key == now {
			e.On, e.Disabled, e.Action, e.Arg = true, true, "noop", ""
		}
		it.Menu = append(it.Menu, e)
	}
	return it
}
