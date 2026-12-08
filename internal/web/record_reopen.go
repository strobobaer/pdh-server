package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/archive"
)

// Aus dem Archiv zurückholen (0.82.102, Entwurf 2026-12-02 Entscheidungen 8, 10, 11).
//
//	GET  /records/{art}/{id}/reopen  Fenster (Weg, Status, Grund) als Fragment
//	POST /records/{art}/{id}/reopen  ausführen (archive.Reopen), danach zur Detailseite
//
// Art = Schlüssel aus archive.Kinds (ticket, fault, task, maintenance_task, setup, downtime).
// Recht: <bereich>.reopen am Datensatz (Abteilung zählt, hasPermRec); das Recht
// <bereich>.admin schließt es ein (rbac.Scope) – wie in gateRules. Ein ausdrückliches
// Verbot des Einzelrechts gilt auch gegen den Bereichsadministrator (Regel des PDH).
// Der Schreibschutz (ArchivedWriteGuard) lässt genau diesen Weg durch. Nicht am Spiegel und
// nicht in der Wartung – auch nicht für Administratoren, die in der Wartung angemeldet bleiben.

// reopenKind: Recht und Detailseite je Art ("" = keine eigene Seite, die Seite lädt neu).
type reopenKind struct{ Perm, Detail string }

var reopenKinds = map[string]reopenKind{
	"ticket":           {"tickets.reopen", "/tickets/"},
	"fault":            {"faults.reopen", "/faults/"},
	"task":             {"tasks.reopen", "/tasks/"},
	"maintenance_task": {"maintenance.reopen", "/maintenance/tasks/"},
	setupRef:           {"setup.reopen", "/setup/"},
	"downtime":         {"downtime.reopen", ""}, // Stillstände: Reiter „Vorgänge“ der Anlage
}

// reopenStatusKind: Arten der Vorgangsseiten, deren Status-Namen (Flow) das Fenster zeigt.
var reopenStatusKind = map[string]string{"ticket": "ticket", "fault": "fault", "task": "task", "maintenance_task": "maintenance"}

// reopenURL: Adresse des Fensters.
func reopenURL(kind, id string) string {
	return "/records/" + kind + "/" + url.PathEscape(id) + "/reopen"
}

// mayReopen: darf die Person den Vorgang aus dem Archiv zurückholen? Abteilungen nicht
// lesbar → nein (lieber nicht anbieten als ungeprüft).
func (h *Handler) mayReopen(r *http.Request, kind, id string) bool {
	rk, ok := reopenKinds[kind]
	return ok && id != "" && h.mayOnRecord(r, rk.Perm, kind, id)
}

// mayOnRecord: Recht am Vorgang (Abteilung zählt); Abteilungen nicht lesbar → nein.
func (h *Handler) mayOnRecord(r *http.Request, perm, kind, id string) bool {
	if h.rbac == nil { // Tests ohne Rechte-Dienst
		return h.hasPermHook != nil && h.hasPermHook(r, perm)
	}
	if !h.hasPerm(r, perm) {
		return false
	}
	u := getUser(r)
	if u == nil {
		return false
	}
	// Abteilung und Bau-Sperre (recordPermCheck)
	check, _, err := h.recordPermCheck(r.Context(), u.ID, string(u.Role), kind, id)
	if err != nil {
		componentLog("archiv").Warn().Err(err).Str("art", kind).Str("id", id).Str("recht", perm).Msg("abteilungen nicht lesbar")
		return false
	}
	return check(perm)
}

// reopenURLFor: Fenster-Adresse, wenn die Person den (archivierten) Vorgang zurückholen
// darf, sonst "". refType wie in den Pfaden (maintenance → maintenance_task).
func (h *Handler) reopenURLFor(r *http.Request, refType, id string) string {
	kind, ok := archive.KindOf(refAlias(refType))
	if !ok || !h.mayReopen(r, kind, id) {
		return ""
	}
	return reopenURL(kind, id)
}

// reopenStatus: ein offener Status im Fenster.
type reopenStatus struct{ Value, Label string }

// reopenDialog: Daten des Fensters (Vorlage „record-reopen“).
type reopenDialog struct {
	Lang, Kind, ID, Action string
	Statuses               []reopenStatus // offene Status der Art (leer bei Rüstzeit und Stillstand)
	Running                bool           // Rüstzeit, Stillstand: „Wieder öffnen“ = läuft wieder
	Blocked                string         // „Wieder öffnen“ geht nicht (läuft schon einer): Grund
}

func (d *reopenDialog) Language() string { return d.Lang }

// reopenStatuses: offene Status der Art mit ihren Namen auf den Vorgangsseiten.
func reopenStatuses(kind string) []reopenStatus {
	wk, ok := workKinds[reopenStatusKind[kind]]
	if !ok {
		return nil
	}
	var out []reopenStatus
	for _, st := range archive.OpenStatuses[kind] {
		label := statusLabel(st)
		for _, f := range wk.Flow {
			if f.Key == st {
				label = f.Label
			}
		}
		out = append(out, reopenStatus{Value: st, Label: label})
	}
	return out
}

// reopenRunningText: Grund, warum Rüstzeit bzw. Stillstand nicht wieder laufen kann.
func reopenRunningText(lang, kind string) string {
	if kind == "downtime" {
		return tr(lang, "An der Anlage läuft schon ein Stillstand – nur „Erledigt lassen, nur nachbearbeiten“ ist möglich.")
	}
	return tr(lang, "An der Anlage läuft schon eine Rüstzeit dieser Art – nur „Erledigt lassen, nur nachbearbeiten“ ist möglich.")
}

// reopenTarget: Art und Kennung aus dem Pfad; ok = false → 404 ist geschrieben.
func (h *Handler) reopenTarget(w http.ResponseWriter, r *http.Request) (kind, id string, ok bool) {
	kind, id = chi.URLParam(r, "refType"), chi.URLParam(r, "id")
	if _, known := reopenKinds[kind]; !known || !isUUIDString(id) {
		reopenFail(w, r, http.StatusNotFound, tr(h.requestLang(r), "Vorgang nicht gefunden."))
		return "", "", false
	}
	return kind, id, true
}

// RecordReopenFormWeb: GET /records/{art}/{id}/reopen – das Fenster.
func (h *Handler) RecordReopenFormWeb(w http.ResponseWriter, r *http.Request) {
	kind, id, ok := h.reopenTarget(w, r)
	if !ok {
		return
	}
	lang := h.requestLang(r)
	if !h.mayReopen(r, kind, id) {
		reopenFail(w, r, http.StatusForbidden, tr(lang, "Keine Berechtigung: Diesen Vorgang darfst du nicht aus dem Archiv zurückholen."))
		return
	}
	ctx := r.Context()
	archived, err := archive.Archived(ctx, h.db, kind, id)
	if err != nil {
		componentLog("archiv").Error().Err(err).Str("art", kind).Str("id", id).Msg("zurückholen: fenster")
		reopenFail(w, r, http.StatusServiceUnavailable, tr(lang, "Archiv-Prüfung nicht möglich – bitte später erneut versuchen."))
		return
	}
	if !archived {
		reopenFail(w, r, http.StatusConflict, tr(lang, "Der Vorgang ist nicht archiviert."))
		return
	}
	d := &reopenDialog{Lang: lang, Kind: kind, ID: id, Action: reopenURL(kind, id), Statuses: reopenStatuses(kind)}
	if kind == setupRef || kind == "downtime" {
		d.Running = true
		if busy, err := archive.RunningConflict(ctx, h.db, kind, id); err != nil || busy {
			d.Blocked = reopenRunningText(lang, kind)
		}
	}
	h.renderFragment(w, "record-reopen", d)
}

// RecordReopenWeb: POST /records/{art}/{id}/reopen (mode=keep|open, status, reason).
// Antwort: JSON {success, url, error} für fetch/htmx, sonst Weiterleitung zur Detailseite.
func (h *Handler) RecordReopenWeb(w http.ResponseWriter, r *http.Request) {
	kind, id, ok := h.reopenTarget(w, r)
	if !ok {
		return
	}
	lang := h.requestLang(r)
	switch {
	case h.Mirror().On:
		reopenFail(w, r, http.StatusConflict, tr(lang, "Dieser Server ist der Spiegel – nur lesen. Änderungen bitte am aktiven Server."))
		return
	case h.MaintLocked():
		reopenFail(w, r, http.StatusServiceUnavailable, tr(lang, "Wartung läuft – bitte später erneut versuchen."))
		return
	}
	if !h.mayReopen(r, kind, id) {
		reopenFail(w, r, http.StatusForbidden, tr(lang, "Keine Berechtigung: Diesen Vorgang darfst du nicht aus dem Archiv zurückholen."))
		return
	}
	in := archive.ReopenInput{Kind: kind, ID: id, Mode: r.FormValue("mode"), Status: r.FormValue("status"),
		Reason: r.FormValue("reason"), UserID: getUser(r).ID}
	if _, _, err := archive.ValidateReopen(in); err != nil {
		code, msg := reopenErrText(lang, kind, err)
		reopenFail(w, r, code, msg)
		return
	}
	if err := h.reopenTx(r.Context(), in); err != nil {
		code, msg := reopenErrText(lang, kind, err)
		if code == http.StatusInternalServerError {
			componentLog("archiv").Error().Err(err).Str("art", kind).Str("id", id).Msg("zurückholen")
		}
		reopenFail(w, r, code, msg)
		return
	}
	dest := ""
	if d := reopenKinds[kind].Detail; d != "" {
		dest = d + url.PathEscape(id)
	}
	if reopenWantsJSON(r) {
		writeJSON(w, http.StatusOK, struct {
			Success bool   `json:"success"`
			URL     string `json:"url"`
		}{true, dest})
		return
	}
	if dest == "" {
		dest = "/"
		// zurück zur Seite, von der das Formular kam – nur eigene Pfade (kein //fremd)
		if ref, err := url.Parse(r.Referer()); err == nil && ref.Host == r.Host {
			if p := ref.RequestURI(); strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "//") && !strings.Contains(p, `\`) {
				dest = p
			}
		}
	}
	http.Redirect(w, r, dest, http.StatusSeeOther)
}

// reopenTx: Zurückholen in einer Transaktion.
func (h *Handler) reopenTx(ctx context.Context, in archive.ReopenInput) error {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := archive.Reopen(ctx, tx, in); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// reopenErrText: HTTP-Status und Meldung zu einem Fehler des Zurückholens.
func reopenErrText(lang, kind string, err error) (int, string) {
	switch {
	case errors.Is(err, archive.ErrReasonRequired):
		return http.StatusBadRequest, tr(lang, "Bitte einen Grund angeben.")
	case errors.Is(err, archive.ErrReasonTooLong):
		return http.StatusBadRequest, tr(lang, "Der Grund darf höchstens 1000 Zeichen lang sein.")
	case errors.Is(err, archive.ErrStatusNotOpen):
		return http.StatusBadRequest, tr(lang, "Bitte einen offenen Status wählen.")
	case errors.Is(err, archive.ErrBadMode):
		return http.StatusBadRequest, tr(lang, "Bitte einen Weg wählen: nur nachbearbeiten oder wieder öffnen.")
	case errors.Is(err, archive.ErrNotFound):
		return http.StatusNotFound, tr(lang, "Vorgang nicht gefunden.")
	case errors.Is(err, archive.ErrNotArchived):
		return http.StatusConflict, tr(lang, "Der Vorgang ist nicht archiviert.")
	case errors.Is(err, archive.ErrRunning):
		return http.StatusConflict, reopenRunningText(lang, kind)
	}
	return http.StatusInternalServerError, tr(lang, "Nicht gespeichert – bitte später erneut versuchen.")
}

// reopenWantsJSON: Aufruf aus dem Fenster (fetch) oder per htmx.
func reopenWantsJSON(r *http.Request) bool {
	return r.Header.Get("HX-Request") == "true" || strings.Contains(r.Header.Get("Accept"), "json")
}

// reopenFail: Fehler als JSON (Fenster) bzw. Text.
func reopenFail(w http.ResponseWriter, r *http.Request, code int, msg string) {
	if reopenWantsJSON(r) && r.Method != http.MethodGet {
		writeJSON(w, code, struct {
			Success bool   `json:"success"`
			Error   string `json:"error"`
		}{false, msg})
		return
	}
	http.Error(w, msg, code)
}
