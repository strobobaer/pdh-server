package web

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

// Ersatzteil-Reservierung: Rueckbuchung nicht benoetigter Mengen.
// Die Reservierung selbst entsteht beim Vormerken in den Modulen
// (inventory.Service.Reserve), der Verbrauch beim Abschluss.

// reservationKinds: Vorgangsart -> (Art im Lager-Modul, Bearbeitungsrecht). Zurückbuchen und
// Verbrauchen folgen am Vorgang der Regel „Material am Vorgang“ (record_material.go), an einer
// Anlage plantReservationOK.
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
// genügt das Recht irgendwo. Ein Terminal nur mit Schalter und Karte. code 0 = ja, sonst Code und Text.
func (h *Handler) plantReservationOK(r *http.Request, plant string) (code int, msg string) {
	switch term, _, ok := h.bookTerminalFor(r); {
	case !ok:
		return http.StatusForbidden, "Material buchen ist an diesem Terminal nicht freigeschaltet."
	case term != nil && term.NeedCard:
		return http.StatusForbidden, "Bitte zuerst am Terminal die Karte vorhalten."
	}
	if _, code, err := h.checkBookTarget(r, "inventory.book", "infra", "", plant, false); err != nil {
		return code, err.Error()
	}
	// hasPermRec lässt eine nicht lesbare Abteilung offen – hier heißt sie „nicht erlaubt“
	u := getUser(r)
	if u == nil {
		return http.StatusForbidden, "Für diese Anlage fehlt das Recht zum Buchen."
	}
	check, _, err := h.recordPermCheck(r.Context(), u.ID, string(u.Role), "infrastructure", plant)
	if err != nil {
		componentLog("lager").Error().Err(err).Msg("abteilung der anlage laden")
		return http.StatusInternalServerError, "Die Daten konnten nicht geladen werden."
	}
	if !check("inventory.book") {
		return http.StatusForbidden, "Für diese Anlage fehlt das Recht zum Buchen."
	}
	return 0, ""
}

// reservationTyp: Art des Vorgangs in completionKinds zu einer Art im Lager-Modul.
func reservationTyp(kind string) string { return strings.TrimSuffix(kind, "_task") } // maintenance_task

// reservationConsumeOK: darf die Person diese Reservierung am Vorgang als verbraucht buchen? Wie beim
// Reservieren („Material am Vorgang“): nur am offenen Vorgang und nur aus einem Lagerort der Auswahl.
// Die unbekannte Reservierung lehnt das Buchen selbst ab.
func (h *Handler) reservationConsumeOK(r *http.Request, kind, ref, id string) (code int, msg string) {
	g, code, msg := h.materialGate(r, reservationTyp(kind), ref, MaterialReserve)
	if code != 0 || !uuidInPathRe.MatchString(id) {
		return code, msg
	}
	var node string
	err := h.db.QueryRow(r.Context(), `SELECT COALESCE(storage_node_id::text, '') FROM spare_part_reservations WHERE kind = $1 AND ref_id = $2::uuid AND id = $3::uuid`, kind, ref, id).Scan(&node)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ""
	}
	ok := false
	if err == nil {
		ok, err = h.materialNodeOK(g, node)
	}
	switch {
	case err != nil:
		componentLog("lager").Error().Err(err).Str("art", kind).Str("vorgang", ref).Msg("reservierung verbrauchen: lagerort")
		return http.StatusInternalServerError, tr(h.requestLang(r), materialFailed)
	case !ok:
		logMaterialDenied(r, g, reservationTyp(kind), ref, "material am vorgang: lagerort nicht erlaubt")
		return http.StatusForbidden, tr(h.requestLang(r), materialNoPlace)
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
	} else if _, code, msg := h.materialAccess(r, reservationTyp(k[0]), ref, MaterialRemove); code != 0 {
		completionJSON(w, code, map[string]any{"success": false, "error": msg})
		return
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
