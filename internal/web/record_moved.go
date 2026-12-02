package web

import (
	"net/http"

	"pdh/internal/core/recmove"
)

// Weiterleitung umgewandelter Vorgänge (0.82.101, Migration 244): Wird ein
// Ticket zur Störmeldung (oder umgekehrt, oder zur Rüstzeit …), verschwindet
// die alte Kennung. Lesezeichen und Verweise auf die alte Adresse führen auf
// den neuen Datensatz – aber nur, wenn die Person ihn sehen darf; sonst
// bleibt es beim bisherigen Verhalten („nicht gefunden“ bzw. Rücksprung).

// movedTarget: Art, Kennung und Adresse des neuen Datensatzes, wenn die alte
// Kennung umgezogen ist und die Person den neuen sehen darf.
func (h *Handler) movedTarget(r *http.Request, kind, id string) (newKind, newID, url string, ok bool) {
	if h.db == nil {
		return "", "", "", false
	}
	nk, nid, moved, err := recmove.Resolve(r.Context(), h.db, kind, id)
	if err != nil {
		componentLog("vorgang").Error().Err(err).Str("art", kind).Msg("weiterleitung lesen")
		return "", "", "", false
	}
	if !moved {
		return "", "", "", false
	}
	infra := ""
	if nk == recmove.KindDowntime {
		if h.db.QueryRow(r.Context(), `SELECT infrastructure_id::text FROM downtimes WHERE id = $1::uuid`, nid).Scan(&infra) != nil {
			return "", "", "", false
		}
	}
	if !h.movedVisible(r, nk, nid, infra) {
		return "", "", "", false
	}
	if u := recmove.DetailURL(nk, nid, infra); u != "" {
		return nk, nid, u, true
	}
	return "", "", "", false
}

// movedRedirect antwortet mit 302 auf die Detailseite des neuen Datensatzes
// (true) oder tut nichts (false).
func (h *Handler) movedRedirect(w http.ResponseWriter, r *http.Request, kind, id string) bool {
	_, _, u, ok := h.movedTarget(r, kind, id)
	if !ok {
		return false
	}
	http.Redirect(w, r, u, http.StatusFound)
	return true
}

// movedVisible: Sicht wie auf der Detailseite der Zielart – Abteilung,
// Ansichtsrecht der Art in der Abteilung des Datensatzes; Stillstand: Sicht
// auf die Anlage.
func (h *Handler) movedVisible(r *http.Request, kind, id, infra string) bool {
	if kind == recmove.KindDowntime {
		return infra != "" && h.setupCanPlant(r, infra)
	}
	module, perm := "", ""
	switch kind {
	case recmove.KindTicket:
		module, perm = "ticket", "tickets.view"
	case recmove.KindFault:
		module, perm = "fault", "faults.view"
	case recmove.KindSetup, recmove.KindClean:
		module, perm = setupRef, permSetupView
	default:
		return false
	}
	if s := h.requestScope(r); s != nil && !h.recordInScope(r.Context(), s, module, id) {
		return false
	}
	if !h.canViewRec(r, module, id) {
		return false
	}
	if h.hasPermHook != nil {
		return h.hasPermHook(r, perm)
	}
	return h.hasPermRec(r, perm, module, id)
}

// movedWorkRedirect: Kurzansicht und Vorschau der Vorgangsliste
// (/work/{kind}/{id}/brief|peek) leiten auf denselben Weg des neuen
// Datensatzes weiter, wenn die Zielart in der Vorgangsliste vorkommt.
func (h *Handler) movedWorkRedirect(w http.ResponseWriter, r *http.Request, kind, id, suffix string) bool {
	nk, nid, _, ok := h.movedTarget(r, kind, id)
	if !ok {
		return false
	}
	if nk == recmove.KindClean {
		nk = recmove.KindSetup
	}
	if _, known := workKinds[nk]; !known {
		return false
	}
	http.Redirect(w, r, "/work/"+nk+"/"+nid+"/"+suffix, http.StatusFound)
	return true
}
