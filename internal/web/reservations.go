package web

import (
	"encoding/json"
	"io"
	"net/http"

	"github.com/go-chi/chi/v5"
)

// Ersatzteil-Reservierung: Rueckbuchung nicht benoetigter Mengen.
// Die Reservierung selbst entsteht beim Vormerken in den Modulen
// (inventory.Service.Reserve), der Verbrauch beim Abschluss.

// reservationKinds: Vorgangsart -> (Art im Lager-Modul, Bearbeitungsrecht). Das Recht zählt
// beim Verbrauchen (part_booking.go) und an Anlagen; das Zurückbuchen an einem Vorgang folgt
// der Regel „Material am Vorgang“ (record_material.go).
var reservationKinds = map[string][2]string{
	"fault":            {"fault", "faults.edit"},
	"ticket":           {"ticket", "tickets.edit"},
	"task":             {"task", "tasks.edit"},
	"maintenance":      {"maintenance_task", "maintenance.edit"},
	"maintenance_task": {"maintenance_task", "maintenance.edit"},
	"infrastructure":   {"infrastructure", "inventory.book"}, // Reservierung auf eine Anlage (Buchungserfassung)
}

// plantReservationOK: darf die Person eine Reservierung an dieser Anlage zurückbuchen oder verbrauchen?
// Wie beim Buchen auf eine Anlage (checkBookTarget): inventory.book in ihrer Abteilung; ohne Abteilung
// genügt das Recht irgendwo. code 0 = ja, sonst Code und Text.
func (h *Handler) plantReservationOK(r *http.Request, plant string) (code int, msg string) {
	if _, code, err := h.checkBookTarget(r, "inventory.book", "infra", "", plant, false); err != nil {
		return code, err.Error()
	}
	// hasPermRec lässt eine nicht lesbare Abteilung offen – hier heißt sie „nicht erlaubt“
	depts, err := h.recordDepartmentsErr(r.Context(), "infrastructure", plant)
	if err != nil {
		componentLog("lager").Error().Err(err).Msg("abteilung der anlage laden")
		return http.StatusInternalServerError, "Die Daten konnten nicht geladen werden."
	}
	if !h.hasPermIn(r, "inventory.book", depts) {
		return http.StatusForbidden, "Für diese Anlage fehlt das Recht zum Buchen."
	}
	return 0, ""
}

// ReservationReturnWeb: POST /reservations/{kind}/{ref}/{id}/return
// Body {"qty": n} – n <= 0 oder ohne Angabe: alles zurueckbuchen.
func (h *Handler) ReservationReturnWeb(w http.ResponseWriter, r *http.Request) {
	fail := func(status int, msg string) {
		completionJSON(w, status, map[string]any{"success": false, "error": tr(h.requestLang(r), msg)})
	}
	k, ok := reservationKinds[chi.URLParam(r, "kind")]
	if !ok {
		fail(http.StatusNotFound, "Unbekannte Vorgangsart.")
		return
	}
	ref, id := chi.URLParam(r, "ref"), chi.URLParam(r, "id")
	if k[0] == "infrastructure" {
		if code, msg := h.plantReservationOK(r, ref); code != 0 {
			fail(code, msg)
			return
		}
	} else {
		typ := k[0]
		if typ == "maintenance_task" { // completionKinds
			typ = "maintenance"
		}
		if _, code, msg := h.materialAccess(r, typ, ref, MaterialRemove); code != 0 {
			completionJSON(w, code, map[string]any{"success": false, "error": msg})
			return
		}
	}
	var in struct {
		Qty float64 `json:"qty"`
	}
	body, _ := io.ReadAll(io.LimitReader(r.Body, 4<<10))
	if len(body) > 0 {
		if err := json.Unmarshal(body, &in); err != nil {
			fail(http.StatusBadRequest, "ungültige Daten")
			return
		}
	}
	if in.Qty < 0 {
		fail(http.StatusBadRequest, "Die Menge darf nicht negativ sein.")
		return
	}
	back, err := h.inv.ReturnReservation(r.Context(), k[0], ref, id, in.Qty, getUser(r).ID)
	if err != nil {
		completionJSON(w, refusedCode(err, http.StatusBadRequest), map[string]any{"success": false, "error": h.errText(r, err)})
		return
	}
	completionJSON(w, http.StatusOK, map[string]any{"success": true, "returned": back})
}
