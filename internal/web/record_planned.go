package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

// Kennzeichen „geplant in produktionsfreier Zeit“ (0.82.400, Entwurf 2026-12-24-produktionszeit-design.md,
// Abschnitt 4): Störung, Ticket oder Aufgabe. Ein gekennzeichneter Vorgang zählt in den Auswertungen nicht als
// Störung, sondern getrennt als „geplant“; in den Arbeitslisten bleibt er mit dem Kennzeichen stehen.
// Stillstände ändert das Kennzeichen nie. Der Abgleich mit Fremdsystemen schreibt die Spalte nicht.
//
//	POST /records/{fault|ticket|task}/{id}/planned?on=1|0
//
// Recht <bereich>.planned am Vorgang (Abteilung zählt, gateRules und Handler); archiviert = nur lesen.

type plannedKind struct{ Table, Perm, Detail string }

var plannedKinds = map[string]plannedKind{
	"fault":  {"faults", "faults.planned", "/faults/"},
	"ticket": {"tickets", "tickets.planned", "/tickets/"},
	"task":   {"tasks", "tasks.planned", "/tasks/"},
}

const (
	plannedSetText   = "Als „geplant in produktionsfreier Zeit“ gekennzeichnet"
	plannedUnsetText = "Kennzeichen „geplant in produktionsfreier Zeit“ entfernt"
)

// plannedColumn: Spaltenausdruck der Art (Alias mit Punkt, z. B. "r."); Arten ohne Kennzeichen: false.
func plannedColumn(kind, alias string) string {
	if _, ok := plannedKinds[kind]; ok {
		return alias + "planned_offhours"
	}
	return "false"
}

// notPlanned: Bedingung „ AND NOT …“ für Auswertungen; Arten ohne Kennzeichen: leer.
func notPlanned(kind, alias string) string {
	if _, ok := plannedKinds[kind]; ok {
		return " AND NOT " + alias + "planned_offhours"
	}
	return ""
}

func plannedURL(kind, id string, on bool) string {
	v := "0"
	if on {
		v = "1"
	}
	return "/records/" + kind + "/" + url.PathEscape(id) + "/planned?on=" + v
}

// plannedView: Kennzeichen der Detailseite und des Menübands.
type plannedView struct {
	On, May bool
	URL     string // schaltet um
}

// plannedFor: nil, wenn die Art kein Kennzeichen hat oder es nicht lesbar ist. Das Leserecht prüft der Aufrufer.
func (h *Handler) plannedFor(r *http.Request, kind, id string, archived bool) *plannedView {
	k, ok := plannedKinds[kind]
	if !ok || h.db == nil {
		return nil
	}
	var on bool
	if err := h.db.QueryRow(r.Context(), `SELECT planned_offhours FROM `+k.Table+` WHERE id = $1::uuid`, id).Scan(&on); err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			componentLog("vorgang").Warn().Err(err).Str("art", kind).Msg("kennzeichen geplant lesen")
		}
		return nil
	}
	return &plannedView{On: on, May: !archived && h.mayOnRecord(r, k.Perm, kind, id), URL: plannedURL(kind, id, !on)}
}

// RecordPlannedWeb: POST /records/{art}/{id}/planned?on=1|0.
func (h *Handler) RecordPlannedWeb(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	kind, id := chi.URLParam(r, "refType"), chi.URLParam(r, "id")
	k, ok := plannedKinds[kind]
	value := r.FormValue("on")
	switch {
	case !ok || !isUUIDString(id) || h.db == nil:
		reopenFail(w, r, http.StatusNotFound, tr(lang, "Vorgang nicht gefunden."))
		return
	case value != "0" && value != "1":
		reopenFail(w, r, http.StatusBadRequest, tr(lang, "Ungültige Eingabe."))
		return
	case h.Mirror().On:
		reopenFail(w, r, http.StatusConflict, tr(lang, "Dieser Server ist der Spiegel – nur lesen. Änderungen bitte am aktiven Server."))
		return
	case h.MaintLocked():
		reopenFail(w, r, http.StatusServiceUnavailable, tr(lang, "Wartung läuft – bitte später erneut versuchen."))
		return
	}
	ctx := r.Context()
	// wie die Detailseite: fremde Abteilung = nicht vorhanden
	if s := h.requestScope(r); s != nil && !h.recordInScope(ctx, s, kind, id) {
		reopenFail(w, r, http.StatusNotFound, tr(lang, "Vorgang nicht gefunden."))
		return
	}
	if !h.mayOnRecord(r, k.Perm, kind, id) {
		reopenFail(w, r, http.StatusForbidden, tr(lang, "Keine Berechtigung: Diesen Vorgang darfst du nicht bearbeiten."))
		return
	}
	err := h.setPlanned(ctx, kind, id, value == "1", getUser(r).ID)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		reopenFail(w, r, http.StatusNotFound, tr(lang, "Vorgang nicht gefunden."))
		return
	case errors.Is(err, errPlannedArchived):
		reopenFail(w, r, http.StatusLocked, tr(lang, "Archiviert – zuerst aus dem Archiv zurückholen."))
		return
	case err != nil:
		componentLog("vorgang").Error().Err(err).Str("art", kind).Str("id", id).Msg("kennzeichen geplant speichern")
		reopenFail(w, r, http.StatusInternalServerError, tr(lang, "Nicht gespeichert – bitte später erneut versuchen."))
		return
	}
	dest := k.Detail + url.PathEscape(id)
	// zurück zur Liste oder Detailseite, von der die Taste kam – nur eigene Pfade
	if ref, perr := url.Parse(r.Referer()); perr == nil && ref.Host == r.Host {
		if p := ref.RequestURI(); strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "//") && !strings.Contains(p, `\`) {
			dest = p
		}
	}
	if reopenWantsJSON(r) {
		writeJSON(w, http.StatusOK, struct {
			Success bool   `json:"success"`
			URL     string `json:"url"`
		}{true, dest})
		return
	}
	http.Redirect(w, r, dest, http.StatusSeeOther)
}

var errPlannedArchived = errors.New("archiviert")

// setPlanned: Kennzeichen und Verlauf in einer Transaktion; ohne Änderung bleibt alles, wie es ist.
func (h *Handler) setPlanned(ctx context.Context, kind, id string, on bool, userID string) error {
	k := plannedKinds[kind]
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var was, archived bool
	if err := tx.QueryRow(ctx, `SELECT planned_offhours, archived_at IS NOT NULL FROM `+k.Table+` WHERE id = $1::uuid FOR UPDATE`, id).Scan(&was, &archived); err != nil {
		return err
	}
	if archived {
		return errPlannedArchived
	}
	if was == on {
		return nil
	}
	if _, err := tx.Exec(ctx, `UPDATE `+k.Table+` SET planned_offhours = $2, updated_at = now() WHERE id = $1::uuid`, id, on); err != nil {
		return err
	}
	oldValue, newValue, message := "", "geplant", plannedSetText
	if !on {
		oldValue, newValue, message = "geplant", "", plannedUnsetText
	}
	if err := historyTx(ctx, tx, kind, id, "update", "planned_offhours", oldValue, newValue, message, userID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
