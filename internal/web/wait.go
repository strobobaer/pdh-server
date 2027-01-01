package web

// Wiedervorlage bei wartenden Vorgängen (Entwurf 2026-12-16-wiedervorlage-design.md).
// Hier steht die eine Regel für „überfällig“ und „Wiedervorlage fällig“ – alle Listen,
// Kalender und Läufe nutzen sie (Tests: wait_integration_test.go). Dazu das Setzen des Termins:
//
//	POST /work/{kind}/{id}/wait   wait_until (JJJJ-MM-TT), wait_reason

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"pdh/internal/core/duedate"
	"pdh/internal/core/waitdate"
	"pdh/internal/modules/maintenance"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	waitStatus      = "pending" // „Wartet“
	waitReasonMax   = waitdate.ReasonMax
	waitDefaultDays = 7 // vorbelegt: 1 Woche
)

// waitKinds: Vorgangsarten mit Status „Wartet“ (Schlüssel wie workKinds).
var waitKinds = map[string]bool{"ticket": true, "fault": true, "task": true, "maintenance": true}

// waitLinks: Spalten der verknüpften Vorgänge, die den Termin übernehmen.
var waitLinks = map[string]map[string]string{
	"fault":  {"ticket": "linked_ticket_id", "task": "linked_task_id"},
	"ticket": {"fault": "linked_fault_id", "task": "linked_task_id"},
	"task":   {"fault": "linked_fault_id", "ticket": "linked_ticket_id"},
}

// waitSpec: Wiedervorlage aus einer Eingabe; Until zero = ohne Termin. Ein Datum ist wie ein
// DATE aus der Datenbank: Mitternacht UTC des Ortstags (localDate).
type waitSpec struct {
	Until  time.Time
	Reason string
	// KeepReason: vorhandenen Wartegrund stehen lassen (Leitstand ohne Kommentar)
	KeepReason bool
	// Hand: Ergebnis der Rückfrage „freier Tag“ (askWait); ein bestätigter Tag wird gemerkt.
	Hand duedate.HandResult
}

// parseWait prüft Datum und Grund (core/waitdate); Fehler als Satz für die Oberfläche.
func parseWait(until, reason string, required bool, now time.Time) (waitSpec, error) {
	d, r, err := waitdate.Parse(until, reason, required, now)
	if err != nil {
		return waitSpec{}, uiError(err.Error())
	}
	return waitSpec{Until: d, Reason: r}, nil
}

// waitDefault: heute + 1 Woche.
func waitDefault(now time.Time) time.Time { return localDate(now).AddDate(0, 0, waitDefaultDays) }

// waitQuick: Schnellwahl am Terminal und in den Dialogen (Schlüssel → Tage).
var waitQuick = map[string]int{"1d": 1, "1w": 7, "2w": 14}

// recordOverdue: überfällig ist, was vor heute fällig war und nicht wartet.
// due ist ein Datum (localDate).
func recordOverdue(status string, due, now time.Time) bool {
	return status != waitStatus && !due.IsZero() && due.Before(localDate(now))
}

// waitIsDue: wartet, und der Termin der Wiedervorlage ist erreicht.
func waitIsDue(status string, until *time.Time, now time.Time) bool {
	return status == waitStatus && until != nil && !until.IsZero() && !until.After(localDate(now))
}

// sqlNotWaiting gehört zu jeder Bedingung „überfällig“ (a = Alias der Vorgangstabelle); bei Wartungen sqlDueCounts.
func sqlNotWaiting(a string) string { return a + `.status::text <> '` + waitStatus + `'` }

// sqlMaintLate: unterbrochene Wartung, deren Termin zählt wie bei jeder offenen (Anwender 01.01.2027): ohne Wiedervorlage
// immer, mit Wiedervorlage erst, wenn deren Tag und der Termin vorbei sind. Bis dahin gilt die Wiedervorlage.
// Enthält den heutigen Ortstag – nie in einer Variable des Pakets ablegen.
func sqlMaintLate(a string) string {
	return `((` + a + `.wait_until IS NULL OR ` + a + `.wait_until < ` + sqlLocalToday() + ` AND ` + a + `.due_date < ` + sqlDayStart(0) + `) AND ` +
		maintenance.PausedCond(a) + `)`
}

// sqlDueCounts: wie sqlNotWaiting, für die Art ref (auch „maintenance“): unterbrochene Wartungen zählen mit.
func sqlDueCounts(ref, a string) string {
	if ref == "maintenance" || ref == "maintenance_task" {
		return `(` + sqlNotWaiting(a) + ` OR ` + sqlMaintLate(a) + `)`
	}
	return sqlNotWaiting(a)
}

// maintLate: die unter den Aufträgen ids, für die sqlMaintLate gilt. Ein Lesefehler lässt nur die Kennzeichnung weg.
func (h *Handler) maintLate(ctx context.Context, ids []string) map[string]bool {
	out := map[string]bool{}
	if h.db == nil || len(ids) == 0 {
		return out
	}
	rows, err := h.db.Query(ctx, `SELECT m.id::text FROM maintenance_tasks m WHERE m.id::text = ANY($1) AND m.archived_at IS NULL AND `+sqlMaintLate("m"), ids)
	if err != nil {
		componentLog("wartung").Warn().Err(err).Msg("unterbrochene aufträge lesen")
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			out[id] = true
		}
	}
	if err := rows.Err(); err != nil {
		componentLog("wartung").Warn().Err(err).Msg("unterbrochene aufträge lesen")
	}
	return out
}

// sqlPlanDay: Tag, an dem ein Vorgang in Kalender, Planer und Terminal steht: wartend am
// Termin der Wiedervorlage (vergangene unter heute), sonst am bisherigen Tag (dueExpr, DATE).
func sqlPlanDay(a, dueExpr string) string {
	return `(CASE WHEN ` + a + `.status::text = '` + waitStatus + `' AND ` + a + `.wait_until IS NOT NULL THEN GREATEST(` +
		a + `.wait_until, CURRENT_DATE) ELSE ` + dueExpr + ` END)`
}

// sqlPlanDayOf: wie sqlPlanDay, für die Art ref: eine unterbrochene Wartung, deren Termin zählt, steht an ihrem Termin.
func sqlPlanDayOf(ref, a, dueExpr string) string {
	if ref == "maintenance" || ref == "maintenance_task" {
		return `(CASE WHEN ` + sqlMaintLate(a) + ` THEN ` + dueExpr + ` ELSE ` + sqlPlanDay(a, dueExpr) + ` END)`
	}
	return sqlPlanDay(a, dueExpr)
}

// waitShortDE: „TT.MM.“, im anderen Jahr mit Jahr.
func waitShortDE(d, now time.Time) string {
	if d.Year() != now.Year() {
		return d.Format("02.01.2006")
	}
	return d.Format("02.01.")
}

// waitLine: Anzeige eines wartenden Vorgangs („Wiedervorlage 23.12.“) und ob der Termin erreicht
// ist. Wartet er nicht: leer.
func waitLine(lang, status string, until *time.Time, now time.Time) (string, bool) {
	if status != waitStatus {
		return "", false
	}
	if until == nil || until.IsZero() {
		return tr(lang, "ohne Wiedervorlage"), false
	}
	return tr(lang, "Wiedervorlage %s", waitShortDE(*until, now)), waitIsDue(status, until, now)
}

// waitHistoryText: Verlaufseintrag.
func waitHistoryText(w waitSpec) string {
	msg := "Wiedervorlage ohne Termin"
	if !w.Until.IsZero() {
		msg = "Wiedervorlage " + w.Until.Format("02.01.2006")
	}
	if w.Reason != "" {
		msg += " – " + w.Reason
	}
	return msg
}

// waitMarks: die wartenden unter den Vorgängen ids (alle vier Arten) mit ihrem Termin;
// nil = ohne Wiedervorlage. Sicht prüft der Aufrufer.
func (h *Handler) waitMarks(ctx context.Context, ids []string) map[string]*time.Time {
	out := map[string]*time.Time{}
	if h.db == nil || len(ids) == 0 {
		return out
	}
	q := ""
	for _, t := range []string{"faults", "tickets", "tasks", "maintenance_tasks"} {
		if q != "" {
			q += " UNION ALL "
		}
		q += `SELECT id::text, wait_until FROM ` + t + ` WHERE id::text = ANY($1) AND status::text = 'pending' AND archived_at IS NULL`
	}
	rows, err := h.db.Query(ctx, q, ids)
	if err != nil {
		componentLog("wiedervorlage").Warn().Err(err).Msg("termine lesen")
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var until *time.Time
		if rows.Scan(&id, &until) == nil {
			out[id] = until
		}
	}
	return out
}

// waitBadge: kurze Marke für Kacheln und Tabellen: ab dem Termin „Wiedervorlage fällig“,
// davor „Wiedervorlage TT.MM.“ bzw. „ohne Wiedervorlage“.
func waitBadge(lang string, until *time.Time, now time.Time) (string, bool) {
	text, due := waitLine(lang, waitStatus, until, now)
	if due {
		text = tr(lang, "Wiedervorlage fällig")
	}
	return text, due
}

// setWait setzt Termin und Grund an einem wartenden Vorgang und an seinen wartenden
// Verknüpfungen. Wartet der Vorgang nicht (mehr): errWorkMoveChanged.
func (h *Handler) setWait(ctx context.Context, kind, id string, w waitSpec, uid string) error {
	k, ok := workKinds[kind]
	if !ok || !waitKinds[kind] {
		return uiError("Unbekannter Vorgang")
	}
	var until any
	if !w.Until.IsZero() {
		until = w.Until
	}
	apply := func(kd workKind, rid, msg string) (bool, error) {
		var old, oldReason string
		err := h.db.QueryRow(ctx, `SELECT COALESCE(to_char(wait_until, 'DD.MM.YYYY'), ''), COALESCE(wait_reason, '') FROM `+kd.Table+
			` WHERE id = $1::uuid AND status::text = 'pending' AND archived_at IS NULL`, rid).Scan(&old, &oldReason)
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil // wartet nicht (mehr): nichts zu tun
		}
		if err != nil {
			return false, err
		}
		var tag pgconn.CommandTag
		// Datum und Merker der Rückfrage (nur am gewählten Vorgang) in einer Transaktion
		err = pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
			var err error
			tag, err = tx.Exec(ctx, `UPDATE `+kd.Table+` SET wait_until = $2::date,
				wait_reason = CASE WHEN $4::boolean THEN wait_reason ELSE NULLIF($3, '') END, updated_at = NOW()
				WHERE id = $1::uuid AND status::text = 'pending' AND archived_at IS NULL
				  AND (wait_until IS DISTINCT FROM $2::date OR (NOT $4::boolean AND wait_reason IS DISTINCT FROM NULLIF($3, '')))`,
				rid, until, w.Reason, w.KeepReason)
			if err != nil || rid != id || !(w.Hand.Confirmed || w.Hand.Unchecked) {
				return err
			}
			return rememberDay(ctx, tx, waitRef(kd.Key), rid, w.Hand, uid)
		})
		if err != nil {
			return false, err
		}
		if tag.RowsAffected() > 0 {
			newDate := ""
			if !w.Until.IsZero() {
				newDate = w.Until.Format("02.01.2006")
			}
			h.addHistory(ctx, historyRef(kd.Key), rid, "wait", "wait_until", old, newDate, msg, uid)
		}
		return true, nil
	}
	waiting, err := apply(k, id, waitHistoryText(w))
	if err != nil {
		return err
	}
	if !waiting {
		return errWorkMoveChanged
	}
	for other, col := range waitLinks[kind] {
		var rid string
		if err := h.db.QueryRow(ctx, `SELECT COALESCE(`+col+`::text, '') FROM `+k.Table+` WHERE id = $1::uuid`, id).Scan(&rid); err != nil || rid == "" {
			continue
		}
		if _, err := apply(workKinds[other], rid, waitHistoryText(w)+" (verknüpfter Vorgang)"); err != nil {
			componentLog("wiedervorlage").Warn().Err(err).Str("art", other).Str("id", rid).Msg("verknüpften vorgang nicht nachgezogen")
		}
	}
	return nil
}

// moveWaitDate: Kalender und Planer zeigen einen wartenden Vorgang am Termin seiner
// Wiedervorlage; wird er dort verschoben, ändert sich die Wiedervorlage, nie die Fälligkeit.
// handled=false: der Vorgang wartet nicht mit Termin.
// Ein freier Tag braucht die Bestätigung aus answer, sonst *duedate.FreeDayError (Rückfrage).
func (h *Handler) moveWaitDate(ctx context.Context, kind, id string, day time.Time, uid string, answer duedate.Answer) (bool, error) {
	k, ok := workKinds[kind]
	if !ok || !waitKinds[kind] {
		return false, nil
	}
	var until time.Time
	var reason string
	err := h.db.QueryRow(ctx, `SELECT wait_until, COALESCE(wait_reason, '') FROM `+k.Table+
		` WHERE id = $1::uuid AND status::text = 'pending' AND wait_until IS NOT NULL`, id).Scan(&until, &reason)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return true, err
	}
	now := time.Now()
	to, today := localDate(day), localDate(now)
	shown := until
	if shown.Before(today) {
		shown = today // vergangene Termine stehen unter heute
	}
	if to.Equal(shown) {
		return true, nil
	}
	spec, err := parseWait(to.Format(dayISO), reason, true, now)
	if err != nil {
		return true, err
	}
	if err := h.waitHand(ctx, kind, id, &spec, answer); err != nil {
		return true, err
	}
	return true, h.setWait(ctx, kind, id, spec, uid)
}

// putOnWait setzt den Vorgang auf „Wartet“ (falls er es noch nicht ist) und den Termin.
// Rechte und Sicht prüft der Aufrufer.
func (h *Handler) putOnWait(ctx context.Context, kind, id, from string, w waitSpec, uid, msg string) error {
	if from != waitStatus {
		if err := h.workSetStatusFrom(ctx, kind, id, from, waitStatus, uid, msg); err != nil {
			return err
		}
	}
	return h.setWaitOrRevert(ctx, kind, id, from, w, uid)
}

// setWaitOrRevert: Termin nach einem Statuswechsel. Lässt er sich nicht speichern, geht der
// Vorgang in den Status „from“ zurück – nie bleibt ein neu wartender Vorgang ohne Termin stehen.
func (h *Handler) setWaitOrRevert(ctx context.Context, kind, id, from string, w waitSpec, uid string) error {
	err := h.setWait(ctx, kind, id, w, uid)
	if err != nil && from != waitStatus {
		if rerr := h.workSetStatusFrom(ctx, kind, id, waitStatus, from, uid, "Wiedervorlage nicht gespeichert – zurückgenommen"); rerr != nil {
			componentLog("wiedervorlage").Error().Err(rerr).Str("art", kind).Str("id", id).Msg("status nach fehler nicht zurückgenommen")
		}
	}
	return err
}

// WorkWaitWeb: POST /work/{kind}/{id}/wait – „Warten“ bzw. „Weiter warten“. Recht wie beim
// Statuswechsel (perm_gate.go: Bearbeiten-Recht der Art oder beteiligt).
func (h *Handler) WorkWaitWeb(w http.ResponseWriter, r *http.Request) {
	lang := ctxLang(r.Context())
	fail := func(code int, msg string) {
		completionJSON(w, code, map[string]any{"success": false, "error": tr(lang, msg)})
	}
	k, ok := workMoveKind(r)
	if !ok || !waitKinds[k.Key] || h.db == nil {
		fail(http.StatusNotFound, "Unbekannter Vorgang")
		return
	}
	u := getUser(r)
	if u == nil || u.ID == "" {
		fail(http.StatusUnauthorized, "Bitte neu anmelden.")
		return
	}
	id := chi.URLParam(r, "id")
	if !bareUUIDRe.MatchString(id) {
		fail(http.StatusBadRequest, "Unbekannter Vorgang")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil {
		fail(http.StatusBadRequest, "ungültige Daten")
		return
	}
	spec, err := parseWait(r.PostForm.Get("wait_until"), r.PostForm.Get("wait_reason"), true, time.Now())
	if err != nil {
		fail(http.StatusBadRequest, err.Error())
		return
	}
	mu := workMoveLock(k.Key, id)
	mu.Lock()
	defer mu.Unlock()
	rec, err := h.workMoveLoad(r.Context(), k, id)
	if err != nil || !h.recordInScope(r.Context(), h.requestScope(r), k.Module, id) {
		fail(http.StatusNotFound, "Vorgang nicht gefunden")
		return
	}
	// Rechte wie beim Statuswechsel, auch ohne Gate (Schnelltests, direkte Aufrufe)
	if ck := completionKinds[k.Key]; !h.hasPermRec(r, ck.EditPerm, k.Module, id) && !h.recordInvolved(r.Context(), u.ID, k.Module, id) {
		fail(http.StatusForbidden, "Keine Berechtigung, diesen Vorgang zu ändern.")
		return
	}
	open := false
	for _, s := range k.OpenStatuses {
		open = open || s == rec.Status
	}
	if !open || rec.Archived {
		fail(http.StatusConflict, "Der Vorgang ist nicht mehr offen")
		return
	}
	if rec.Upcoming {
		fail(http.StatusConflict, "Anstehende Wartungen lassen sich nicht verschieben.")
		return
	}
	if !h.askWait(w, r, k.Key, id, &spec) {
		return
	}
	if err := h.putOnWait(r.Context(), k.Key, id, rec.Status, spec, u.ID, "Auf Warten gesetzt"); err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, errWorkMoveChanged) {
			code = http.StatusConflict
		}
		fail(code, h.closeErrText(r, err))
		return
	}
	completionJSON(w, http.StatusOK, map[string]any{"success": true, "kind": k.Key, "id": id,
		"message": tr(lang, "Wartet – Wiedervorlage am %s.", spec.Until.Format("02.01.2006"))})
}

// WorkWaitBox: GET /work/{kind}/{id}/wait – Zeile der Detailseite: Wartet mit Wiedervorlage
// (samt „Weiter warten“) bzw. die Taste „Warten“. Erledigte, archivierte und nicht sichtbare
// Vorgänge: nichts.
func (h *Handler) WorkWaitBox(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	k, ok := workMoveKind(r)
	u := getUser(r)
	id := chi.URLParam(r, "id")
	if !ok || !waitKinds[k.Key] || h.db == nil || u == nil || !bareUUIDRe.MatchString(id) ||
		!h.recordInScope(r.Context(), h.requestScope(r), k.Module, id) {
		return
	}
	var status, iso, reason string
	var archived bool
	if err := h.db.QueryRow(r.Context(), `SELECT status::text, COALESCE(to_char(wait_until, 'YYYY-MM-DD'), ''), COALESCE(wait_reason, ''),
		archived_at IS NOT NULL FROM `+k.Table+` WHERE id = $1::uuid`, id).Scan(&status, &iso, &reason, &archived); err != nil {
		return
	}
	open := false
	for _, s := range k.OpenStatuses {
		open = open || s == status
	}
	if !open || archived {
		return
	}
	ck := completionKinds[k.Key]
	edit := h.hasPermRec(r, ck.EditPerm, k.Module, id) || h.recordInvolved(r.Context(), u.ID, k.Module, id)
	if status != waitStatus && !edit {
		return
	}
	lang := ctxLang(r.Context())
	now := time.Now()
	var until *time.Time
	if d, err := time.Parse("2006-01-02", iso); err == nil {
		until = &d
	}
	due := waitIsDue(status, until, now)
	var b strings.Builder
	cls := "wait-box"
	if due {
		cls += " due"
	}
	fmt.Fprintf(&b, `<div class="%s" data-wait-box data-wait-kind="%s" data-wait-id="%s" data-wait-until="%s" data-wait-reason="%s">`,
		cls, k.Key, esc(id), iso, esc(reason))
	label := tr(lang, "Warten")
	paused := false // unterbrochene Wartung ohne Termin: „ohne Wiedervorlage“ sagt dort nichts (maint_pause_view.go)
	if k.Key == "maintenance" && status == waitStatus && until == nil && h.frameOf(r) {
		_, paused = h.maintPaused(r.Context(), []string{id})[id]
	}
	if paused {
		b.WriteString(`<i class="ti ti-player-pause" aria-hidden="true"></i><span class="wait-text"><b>` + esc(tr(lang, "Unterbrochen")) + `</b>`)
		if reason != "" {
			b.WriteString(" · " + esc(reason))
		}
		b.WriteString(`</span>`)
	} else if status == waitStatus {
		label = tr(lang, "Weiter warten")
		b.WriteString(`<i class="ti ti-hourglass" aria-hidden="true"></i><span class="wait-text"><b>`)
		b.WriteString(esc(tr(lang, "Wartet")) + `</b> · `)
		if until != nil {
			b.WriteString(esc(tr(lang, "Wiedervorlage %s", until.Format("02.01.2006"))))
		} else {
			b.WriteString(esc(tr(lang, "ohne Wiedervorlage")))
		}
		if reason != "" {
			b.WriteString(" · " + esc(reason))
		}
		b.WriteString(`</span>`)
		if due {
			b.WriteString(`<span class="wait-mark">` + esc(tr(lang, "Wiedervorlage fällig")) + `</span>`)
		}
	} else {
		b.WriteString(`<span class="wait-text"></span>`)
	}
	if edit {
		b.WriteString(`<button type="button" class="btn btn-small" data-wait-open><i class="ti ti-hourglass" aria-hidden="true"></i> ` + esc(label) + `</button>`)
	}
	b.WriteString(`<span data-wait-msg role="alert"></span></div>`)
	_, _ = io.WriteString(w, b.String())
}

// waitRef: Art der Wiedervorlage zu einer Vorgangsart ("" = ohne Arbeitstagsregel, z. B. Störungen).
func waitRef(kind string) string {
	switch kind {
	case "ticket":
		return duedate.WaitTicket
	case "task":
		return duedate.WaitTask
	case "maintenance", duedate.Maintenance:
		return duedate.WaitMaintenance
	}
	return ""
}

// waitHand prüft eine von Hand gewählte Wiedervorlage und setzt den zu speichernden Tag in w.
func (h *Handler) waitHand(ctx context.Context, kind, id string, w *waitSpec, answer duedate.Answer) error {
	ref := waitRef(kind)
	if ref == "" || w.Until.IsZero() {
		return nil
	}
	res, err := duedate.Hand(ctx, h.db, duedate.HandInput{RefType: ref, ID: id, Day: w.Until}, answer)
	if err != nil {
		return err
	}
	if !res.Day.Equal(duedate.Day(w.Until)) {
		y, m, d := res.Day.Date()
		w.Until = time.Date(y, m, d, 0, 0, 0, 0, w.Until.Location())
	}
	w.Hand = res
	return nil
}

// askWait: waitHand mit der Antwort der Anfrage; false = Rückfrage beantwortet. Erst nach der Rechteprüfung.
func (h *Handler) askWait(w http.ResponseWriter, r *http.Request, kind, id string, spec *waitSpec) bool {
	err := h.waitHand(r.Context(), kind, id, spec, duedate.AnswerFrom(r, r.FormValue("confirm_due") == "1"))
	if duedate.WriteFreeDay(w, err) {
		return false
	}
	return true
}
