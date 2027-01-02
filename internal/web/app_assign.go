package web

import (
	"encoding/json"
	"io"
	"net/http"

	"github.com/go-chi/chi/v5"
)

// Offene Zuweisungen in der PDH-App (docs/app-startbildschirm-api.md, Abschnitt 5) – wie die Seite „Zuweisung“ am PC
// (assignment_board.go): Broker verteilen ihre Arten, Administratoren alle.
//
//	GET  /api/app/v1/assign               Vorgänge ohne Zuständige, dazu Personen und Gruppen
//	POST /api/app/v1/assign/{type}/{id}   {"target": "me" | "u:<id>" | "g:<id>"}

const appAssignLimit = 100 // je Art

// appAssignKinds: Arten, die die Person verteilen darf. Am Team-Gerät keine: Verteilen ist Sache einer Person.
func (h *Handler) appAssignKinds(r *http.Request) []string {
	if crewOf(r.Context()) != nil {
		return nil
	}
	flags, admin := h.brokerFlags(r.Context(), getUser(r).ID), h.canManageRoles(r)
	var out []string
	for i, k := range unassignedKinds {
		if flags[i] || admin {
			out = append(out, k.kind)
		}
	}
	return out
}

// appUnassigned: die freien Vorgänge der Arten, die Person verteilen und Gerät zeigen darf.
func (h *Handler) appUnassigned(r *http.Request) []unassignedGroup {
	dev := appDevice(r)
	if crewOf(r.Context()) != nil {
		return nil
	}
	admin := h.canManageRoles(r)
	var out []unassignedGroup
	for _, g := range h.brokerUnassigned(r.Context(), r, getUser(r).ID, appAssignLimit, admin, admin) {
		if g.CanAssign && appKindAllowed(dev, g.Kind) {
			out = append(out, g)
		}
	}
	return out
}

func (h *Handler) appMayAssign(r *http.Request) bool {
	for _, k := range h.appAssignKinds(r) {
		if appKindAllowed(appDevice(r), k) {
			return true
		}
	}
	return false
}

// AppAssignListAPI: GET /api/app/v1/assign.
func (h *Handler) AppAssignListAPI(w http.ResponseWriter, r *http.Request) {
	if !h.appLibraryGate(w, r, h.appMayAssign) {
		return
	}
	items, total := []map[string]any{}, 0
	for _, g := range h.appUnassigned(r) {
		total += len(g.Items) + g.More
		for _, it := range g.Items {
			items = append(items, map[string]any{"type": g.Kind, "id": it.ID, "title": it.Title, "priority": it.Priority,
				"priority_label": it.PrioLabel, "asset": it.Infra, "age": it.Age, "creator": it.Creator})
		}
	}
	people := h.assigneeOptions(r.Context())
	if people == nil {
		people = []UserOption{}
	}
	groups := []map[string]string{}
	for _, g := range h.loadGroups(r.Context()) {
		groups = append(groups, map[string]string{"id": g.ID, "name": g.Name})
	}
	terminalJSON(w, http.StatusOK, map[string]any{"items": items, "total": total, "me": getUser(r).ID, "people": people, "groups": groups})
}

// AppAssignAPI: POST /api/app/v1/assign/{type}/{id}. Antwort {"label"}; 409 = inzwischen vergeben.
func (h *Handler) AppAssignAPI(w http.ResponseWriter, r *http.Request) {
	ctx, kind, id := r.Context(), chi.URLParam(r, "type"), chi.URLParam(r, "id")
	if !h.appLibraryGate(w, r, func(r *http.Request) bool {
		for _, k := range h.appAssignKinds(r) {
			if k == kind {
				return appKindAllowed(appDevice(r), k)
			}
		}
		return false
	}) {
		return
	}
	ref := historyRef(kind)
	table, ok := groupTable(ref)
	if s := h.requestScope(r); !ok || !bareUUIDRe.MatchString(id) || (s != nil && !h.recordInScope(ctx, s, ref, id)) {
		appJSONErr(w, http.StatusNotFound, "app_not_found", "app_not_found")
		return
	}
	if appIsReplay(r) { // schon zugewiesen, nur die Antwort ging verloren
		terminalJSON(w, http.StatusOK, map[string]any{"label": ""})
		return
	}
	if err := h.recordWritable(ctx, ref, id); err != nil {
		appJSONErr(w, http.StatusLocked, "app_archived", h.archiveBlockMsg(r))
		return
	}
	var in struct {
		Target string `json:"target"`
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 4<<10))
	if err != nil || json.Unmarshal(body, &in) != nil {
		appJSONErr(w, http.StatusUnprocessableEntity, "app_invalid_input", "ungültige Daten")
		return
	}
	label, why, err := h.assignUnassigned(ctx, ref, table, id, in.Target, getUser(r).ID, true)
	switch {
	case err != nil:
		appUnavailable(w, err, kind, id, "app: zuweisen")
	case why == msgAssignTaken:
		appJSONErr(w, http.StatusConflict, "app_conflict", tr(h.requestLang(r), why))
	case why != "":
		appJSONErr(w, http.StatusUnprocessableEntity, "app_invalid_input", tr(h.requestLang(r), why))
	default:
		appKeepOnce(r)
		terminalJSON(w, http.StatusOK, map[string]any{"label": label})
	}
}
