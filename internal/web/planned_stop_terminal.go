package web

// Geplanter Stillstand am Terminal (planned_stop.go): dieselben Fragen als Leiste auf den Terminalseiten, für die
// Vorgänge an den Anlagen des Terminals. Regeln wie beim Stillstand am Terminal (terminal_downtime.go): die Person
// der Karte ist der Akteur, ohne Karte der Terminal-Benutzer in der Gerätesitzung; downtime.edit hat der
// Terminal-Benutzer für die Abteilung der Anlage.

import (
	"net/http"

	"pdh/internal/modules/stillstand"
)

// terminalStopQuestions: offene Fragen für die Anlagen dieses Terminals.
func (h *Handler) terminalStopQuestions(r *http.Request, uid, root, rootName string) []plannedStopQuestion {
	if h.db == nil || h.Mirror().On {
		return nil
	}
	actor := h.terminalDowntimeActor(r, uid, root)
	if !actor.Card && !h.terminalScreen(r) {
		return nil
	}
	who := actor.ID
	if who == "" {
		who = uid
	}
	list, err := h.plannedStopQuestions(r.Context(), "de", who, "", "", true)
	if err != nil {
		componentLog("terminal").Warn().Err(err).Msg("offene stillstandsfragen")
		return nil
	}
	if len(list) == 0 {
		return nil
	}
	tree := h.terminalPlantTree(r, root, rootName)
	var out []plannedStopQuestion
	for _, q := range list {
		if tree.ok(q.InfraID) && h.terminalDowntimeActor(r, uid, q.InfraID).Can && len(out) < 3 {
			out = append(out, q)
		}
	}
	return out
}

// TerminalPlannedStop: POST /terminal/geplanter-stillstand (kind, id, phase, answer).
func (h *Handler) TerminalPlannedStop(w http.ResponseWriter, r *http.Request) {
	if terminalForeignPost(w, r) {
		return
	}
	p, uid, ok := h.terminalSetupGate(w, r, "stillstand")
	if !ok {
		return
	}
	kind, id, phase, answer := r.FormValue("kind"), r.FormValue("id"), r.FormValue("phase"), r.FormValue("answer")
	if _, known := plannedStopKinds[kind]; !known || !isUUIDString(id) || (phase != "start" && phase != "end") || (answer != "yes" && answer != "no") {
		http.Error(w, "Ungültige Eingabe.", http.StatusBadRequest)
		return
	}
	if h.Mirror().On || h.MaintLocked() {
		http.Error(w, "Gerade sind keine Änderungen möglich.", http.StatusServiceUnavailable)
		return
	}
	rec := plannedStopRecord{Kind: kind, ID: id}
	err := h.db.QueryRow(r.Context(), `SELECT COALESCE(s.infrastructure_id::text, ''), s.closed, s.archived, s.stop_from IS NOT NULL
		  FROM `+plannedStopRows+` s WHERE s.kind = $1 AND s.id = $2::uuid`, kind, id).Scan(&rec.Infra, &rec.Closed, &rec.Archived, &rec.Period)
	if err != nil || rec.Infra == "" || !h.terminalPlantTree(r, p.InfraID, p.Name).ok(rec.Infra) {
		http.NotFound(w, r)
		return
	}
	actor := h.terminalDowntimeActor(r, uid, rec.Infra)
	if !actor.Can || (!actor.Card && !h.terminalScreen(r)) {
		http.Error(w, terminalDowntimeNoPerm, http.StatusForbidden)
		return
	}
	who := actor.ID
	if who == "" {
		who = uid
	}
	if _, err := h.plannedStopAnswer(r.Context(), "de", rec, phase, answer == "yes", who, who, stillstand.OriginTerminal); err != nil {
		componentLog("terminal").Error().Err(err).Msg("antwort zum geplanten stillstand")
		http.Error(w, "Das hat nicht geklappt – bitte noch einmal versuchen.", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/terminal/info", http.StatusSeeOther)
}
