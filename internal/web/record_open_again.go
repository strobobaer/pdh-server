package web

import (
	"errors"
	"net/http"
	"net/url"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/archive"
)

// Wieder öffnen (Anwender 05.12.2026): erledigte, noch nicht archivierte Störungen und Aufgaben
// bekommen mit einem Klick wieder einen offenen Status – beim Ticket geht das über die Status-Auswahl.
//
//	POST /records/{fault|task}/{id}/open-again
//
// Recht wie beim Ticket: Bearbeiten am Vorgang (Abteilung zählt) oder beteiligt. Statuswechsel,
// Verlauf und verknüpfte Vorgänge macht der Statusweg der Art (workSetStatusFrom); „gelöst am“ leert
// der Auslöser pdh_reopen_unarchive. Archiviertes geht hier nie auf – dafür gibt es
// „Aus dem Archiv zurückholen“ mit eigenem Recht und Grund (record_reopen.go).

// openAgainKinds: Arten mit diesem Weg.
var openAgainKinds = map[string]bool{"fault": true, "task": true}

func openAgainURL(kind, id string) string {
	return "/records/" + kind + "/" + url.PathEscape(id) + "/open-again"
}

// mayOpenAgain: dieselbe Regel wie in gateRules.
func (h *Handler) mayOpenAgain(r *http.Request, kind, id string) bool {
	return openAgainKinds[kind] && (h.mayOnRecord(r, recordPerms[kind][0], kind, id) || h.recordInvolved(r.Context(), getUser(r).ID, kind, id))
}

// openAgainFor: Adresse für die Taste der Detailseite, "" = keine Taste.
func (h *Handler) openAgainFor(r *http.Request, kind, id string, open, archived bool) string {
	if open || archived || !h.mayOpenAgain(r, kind, id) {
		return ""
	}
	return openAgainURL(kind, id)
}

// RecordOpenAgainWeb: POST /records/{fault|task}/{id}/open-again. Antwort wie beim Zurückholen.
func (h *Handler) RecordOpenAgainWeb(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	kind, id := chi.URLParam(r, "refType"), chi.URLParam(r, "id")
	if !openAgainKinds[kind] || !isUUIDString(id) {
		reopenFail(w, r, http.StatusNotFound, tr(lang, "Vorgang nicht gefunden."))
		return
	}
	switch {
	case h.Mirror().On:
		reopenFail(w, r, http.StatusConflict, tr(lang, "Dieser Server ist der Spiegel – nur lesen. Änderungen bitte am aktiven Server."))
		return
	case h.MaintLocked():
		reopenFail(w, r, http.StatusServiceUnavailable, tr(lang, "Wartung läuft – bitte später erneut versuchen."))
		return
	}
	ctx := r.Context()
	if !h.mayOpenAgain(r, kind, id) {
		reopenFail(w, r, http.StatusForbidden, tr(lang, "Keine Berechtigung: Diesen Vorgang darfst du nicht bearbeiten."))
		return
	}
	rec, err := h.workMoveLoad(ctx, workKinds[kind], id)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		reopenFail(w, r, http.StatusNotFound, tr(lang, "Vorgang nicht gefunden."))
		return
	case err != nil:
		componentLog("vorgang").Error().Err(err).Str("art", kind).Str("id", id).Msg("wieder öffnen: lesen")
		reopenFail(w, r, http.StatusInternalServerError, tr(lang, "Nicht gespeichert – bitte später erneut versuchen."))
		return
	case rec.Archived:
		reopenFail(w, r, http.StatusLocked, tr(lang, "Archiviert – zuerst aus dem Archiv zurückholen."))
		return
	case !closedStatus[rec.Status]:
		reopenFail(w, r, http.StatusConflict, tr(lang, "Der Vorgang ist nicht erledigt."))
		return
	}
	// bedingt auf den gelesenen Status und „nicht archiviert“
	err = h.workSetStatusFrom(ctx, kind, id, rec.Status, archive.OpenStatuses[kind][0], getUser(r).ID, "Status geändert")
	switch {
	case errors.Is(err, errWorkMoveChanged):
		reopenFail(w, r, http.StatusConflict, tr(lang, err.Error()))
		return
	case err != nil:
		componentLog("vorgang").Error().Err(err).Str("art", kind).Str("id", id).Msg("wieder öffnen")
		reopenFail(w, r, http.StatusInternalServerError, tr(lang, "Nicht gespeichert – bitte später erneut versuchen."))
		return
	}
	dest := workKinds[kind].Detail + url.PathEscape(id)
	if reopenWantsJSON(r) {
		writeJSON(w, http.StatusOK, struct {
			Success bool   `json:"success"`
			URL     string `json:"url"`
		}{true, dest})
		return
	}
	http.Redirect(w, r, dest, http.StatusSeeOther)
}
