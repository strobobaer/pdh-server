package web

// Vorgänge-Board per Ziehen (Entwurf docs/superpowers/specs/2026-11-30-board-ziehen-design.md):
//
//	POST /work/{kind}/{id}/move  status            – ein Vorgang
//	POST /work/{kind}/move       ids[], status     – mehrere (nur mit work.board_move)
//
// kind = ticket, fault, task, maintenance. status = eine Spalte des Boards der Art
// oder „done“ (Erledigt: Ticket, Störung, Aufgabe → resolved, Wartung → done).
//
// Mit dem Recht work.board_move (am Vorgang, hasPermRec) wird sofort verschoben:
// offene Spalte → bedingtes Status-Update über die Dienste (Verlauf, Verknüpfungen);
// Erledigt → Maßnahme „Auf dem Board nach Erledigt verschoben (Name)“ (zählt nicht als
// Ursache), Abschluss über Resolve(keine Teile nötig) bzw. CompleteTaskValidated (nie
// QuickResolve – Reservierungen werden verbraucht). Jedes Verschieben bucht 1 h auf die
// verschiebende Person; läuft ihre Uhr auf dem Vorgang, wird sie stattdessen gestoppt.
//
// Ohne das Recht: nur eigene Vorgänge (zugewiesen, verantwortlich, eigene Gruppe, bei
// Aufgaben Mitwirkende – wie „Meine“ im Board), und der Server verschiebt nicht selbst:
// Die Antwort {needWizard:true} lässt die Oberfläche den Fertigstellen-Assistenten mit
// dem Ziel öffnen. Rüstzeiten und anstehende Wartungen lassen sich nicht verschieben.

import (
	"context"
	"encoding/json"
	"errors"
	"hash/fnv"
	"io"
	"net/http"
	"pdh/internal/core/assignees"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/duedate"
	"pdh/internal/core/timecheck"
	"pdh/internal/core/waitdate"
	"pdh/internal/modules/faults"
	"pdh/internal/modules/maintenance"
	"pdh/internal/modules/tasks"
	"pdh/internal/modules/tickets"
)

// permWorkBoardMove: Vorgänge auf dem Board ohne Abfrage verschieben (auch mehrere), Migration 238.
const permWorkBoardMove = "work.board_move"

// workMoveDone: Ziel „Erledigt“ (letzte Spalte des Boards).
const workMoveDone = "done"

// workMoveMaxBulk: höchstens so viele Vorgänge je Sammel-Verschiebung.
const workMoveMaxBulk = 200

// workMoveMinutes: Standardzeit je Verschieben (Entscheidung des Anwenders: 1 h).
const workMoveMinutes = 60

// workMoveKinds: verschiebbare Arten (Rüstzeiten nicht – sie werden per Knopf beendet).
var workMoveKinds = map[string]bool{"ticket": true, "fault": true, "task": true, "maintenance": true}

// workMoveLocks: Sperren je Vorgang (gestreut), damit zwei gleichzeitige Verschiebungen
// desselben Vorgangs auf diesem Server nacheinander laufen. Sie gelten nur in diesem
// Prozess – den eigentlichen Schutz (auch gegen den normalen Abschluss und den zweiten
// Server) geben die bedingten Updates: Statuswechsel und Abschluss schreiben nur, wenn
// der Vorgang noch den gelesenen Status hat (UpdateStatusFrom, ResolveFrom).
var workMoveLocks [64]sync.Mutex

func workMoveLock(kind, id string) *sync.Mutex {
	f := fnv.New32a()
	_, _ = f.Write([]byte(kind + ":" + id))
	return &workMoveLocks[f.Sum32()%uint32(len(workMoveLocks))]
}

// errWorkMoveChanged: der Vorgang hat inzwischen einen anderen Status.
var errWorkMoveChanged = uiError("Inzwischen geändert – bitte die Seite neu laden.")

// workMoveTimeWarning: verschoben bzw. abgeschlossen, aber die Zeit ließ sich nicht buchen (echter Fehler – ist
// nur keine Lücke frei, ist das kein Fehler, sondern ein Hinweis, siehe workMoveOutcome.timeNote).
// Ein neuer Versuch über das Board bucht nicht mehr (der Vorgang steht schon im Ziel) –
// deshalb deutlich melden statt still „verschoben“.
const workMoveTimeWarning = "Verschoben, aber Zeit nicht gebucht – bitte von Hand nachtragen."

// workMoveTarget: gültiges Ziel einer Art? Spalten des Boards oder „done“.
func workMoveTarget(k workKind, target string) bool {
	if target == workMoveDone {
		return true
	}
	for _, s := range k.Flow {
		if s.Key == target {
			return true
		}
	}
	return false
}

// workMoveRequest: Status und (Sammel-Verschiebung) IDs aus JSON oder Formular.
type workMoveRequest struct {
	Status string   `json:"status"`
	IDs    []string `json:"ids"`
	// nur beim Ziel „Wartet“: Wiedervorlage (Pflicht) und Wartegrund
	WaitUntil  string `json:"wait_until"`
	WaitReason string `json:"wait_reason"`
	wait       waitSpec
}

func readWorkMoveRequest(w http.ResponseWriter, r *http.Request) (workMoveRequest, error) {
	var in workMoveRequest
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if strings.Contains(r.Header.Get("Content-Type"), "json") {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			return in, err
		}
		if err := json.Unmarshal(body, &in); err != nil {
			return in, err
		}
	} else {
		if err := r.ParseForm(); err != nil {
			return in, err
		}
		in.Status = r.PostForm.Get("status")
		in.WaitUntil, in.WaitReason = r.PostForm.Get("wait_until"), r.PostForm.Get("wait_reason")
		in.IDs = append(append(in.IDs, r.PostForm["ids"]...), r.PostForm["ids[]"]...)
	}
	in.Status = strings.TrimSpace(in.Status)
	seen := map[string]bool{}
	ids := in.IDs[:0]
	for _, id := range in.IDs {
		id = strings.TrimSpace(id)
		if id != "" && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	in.IDs = ids
	return in, nil
}

// checkWait prüft die Wiedervorlage beim Ziel „Wartet“; dass sie Pflicht ist, prüft workMoveOne
// erst beim direkten Verschieben (nach den Rechten; der Assistent fragt sie selbst ab).
func (in *workMoveRequest) checkWait() error {
	if in.Status != waitStatus {
		return nil
	}
	var err error
	in.wait, err = parseWait(in.WaitUntil, in.WaitReason, false, time.Now())
	return err
}

// workMoveRecord: Stand eines Vorgangs für das Verschieben.
type workMoveRecord struct {
	Title, Status, Resolution, RootCause string
	Archived, Upcoming                   bool
}

func (h *Handler) workMoveLoad(ctx context.Context, k workKind, id string) (workMoveRecord, error) {
	var rec workMoveRecord
	upcoming := `false`
	resolution, rootCause := `COALESCE(r.resolution, '')`, `COALESCE(r.root_cause, '')`
	if k.Key == "maintenance" {
		upcoming = `COALESCE(r.status = 'open' AND r.due_date::date > CURRENT_DATE + 7
		   AND COALESCE(r.upcoming_from, r.due_date::date) > CURRENT_DATE, false)`
		resolution, rootCause = `''`, `''`
	}
	err := h.db.QueryRow(ctx, `SELECT COALESCE(r.title::text, ''), r.status::text, `+resolution+`, `+rootCause+`,
		r.archived_at IS NOT NULL, `+upcoming+` FROM `+k.Table+` r WHERE r.id = $1::uuid`, id).
		Scan(&rec.Title, &rec.Status, &rec.Resolution, &rec.RootCause, &rec.Archived, &rec.Upcoming)
	return rec, err
}

// workMoveMine: eigener Vorgang wie „Meine“ im Board (work_board.go) – zugewiesen,
// verantwortlich, über die eigene Gruppe, bei Aufgaben auch als Mitwirkender.
// Selbst angelegt allein zählt nicht.
func (h *Handler) workMoveMine(ctx context.Context, k workKind, id, uid string) bool {
	if uid == "" {
		return false
	}
	cond := `r.assigned_to = $1::uuid OR r.responsible_to = $1::uuid OR r.assigned_group_id IN ` + myGroupIDs
	if assignees.Supported(k.Key) {
		cond = `r.responsible_to = $1::uuid OR r.assigned_group_id IN ` + myGroupIDs +
			` OR ` + assignees.Cond(k.Key, "r", "$1::uuid")
	}
	var mine bool
	err := h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM `+k.Table+` r WHERE r.id = $2::uuid AND (`+cond+`))`, uid, id).Scan(&mine)
	return err == nil && mine
}

// workMoveOutcome: Ergebnis eines Vorgangs.
type workMoveOutcome struct {
	code       int
	err        error
	needWizard bool
	closed     bool
	noop       bool
	timeFailed bool   // verschoben, aber die Zeit wurde nicht gebucht (Fehler)
	timeNote   string // Hinweis zur Zeit: gekürzt, keine Lücke frei, laufende Zeit beendet (kein Fehler)
	title      string // Titel des Vorgangs (Hinweise der Sammel-Verschiebung)
}

// workMoveBooked: die Zeit eines Verschiebens – Ergebnis der Schreibstelle oder ihr Fehler (verschoben bzw.
// abgeschlossen, aber nicht gebucht; protokolliert).
type workMoveBooked struct {
	res timecheck.Result
	err error
}

// workMoveTimeOutcome trägt die gebuchte Zeit in das Ergebnis ein: Fehler → timeFailed, sonst der Hinweis
// (Titel beendeter Zeiten nachgelesen, in der Sprache der Anfrage).
func (h *Handler) workMoveTimeOutcome(ctx context.Context, out workMoveOutcome, bt workMoveBooked) workMoveOutcome {
	if bt.err != nil {
		out.timeFailed = true
		return out
	}
	h.timeTitles(ctx, &bt.res)
	out.timeNote = timeNote(ctxLang(ctx), bt.res)
	return out
}

// workMoveOne prüft und verschiebt einen Vorgang. bulk: Sammel-Verschiebung (ohne Recht
// kein Assistent, sondern ein Fehler je Vorgang).
func (h *Handler) workMoveOne(r *http.Request, k workKind, id, target string, wait waitSpec, bulk bool) workMoveOutcome {
	ctx := r.Context()
	u := getUser(r)
	if u == nil || u.ID == "" {
		return workMoveOutcome{code: http.StatusUnauthorized, err: uiError("Bitte neu anmelden.")}
	}
	if !bareUUIDRe.MatchString(id) {
		return workMoveOutcome{code: http.StatusBadRequest, err: uiError("Unbekannter Vorgang")}
	}
	mu := workMoveLock(k.Key, id)
	mu.Lock()
	defer mu.Unlock()

	rec, err := h.workMoveLoad(ctx, k, id)
	if err != nil {
		return workMoveOutcome{code: http.StatusNotFound, err: uiError("Vorgang nicht gefunden")}
	}
	// Sichtbarkeit (Abteilung): nicht sichtbar = wie nicht vorhanden
	if !h.recordInScope(ctx, h.requestScope(r), k.Module, id) {
		return workMoveOutcome{code: http.StatusNotFound, err: uiError("Vorgang nicht gefunden")}
	}
	// Sitzung über den QR-Sprung: Störungen und Tickets nur wie im Abschluss-Assistenten (scan_jump.go); andere
	// Sitzungen laufen unverändert durch
	if (k.Key == "fault" || k.Key == "ticket") && h.scanStrict(r) && !h.scanMayFinish(r, completionKinds[k.Key], id) {
		return workMoveOutcome{code: http.StatusForbidden, err: uiError(msgScanFinishDenied)}
	}
	// Rechte vor den Status-Prüfungen (ohne Recht: 403, nicht „unverändert“ oder 409).
	// Ohne Abfrage nur mit work.board_move UND dem Bearbeiten-Recht der Art am Vorgang,
	// nach „Erledigt“ zusätzlich mit ihrem Abschluss-Recht – wie einzeln über die Seite.
	direct := h.workMoveDirect(r, k, id, target)
	if !direct {
		if bulk {
			return workMoveOutcome{code: http.StatusForbidden, err: uiError("Keine Berechtigung, diesen Vorgang ohne Abfrage zu verschieben.")}
		}
		if !h.workMoveMine(ctx, k, id, u.ID) {
			if target == workMoveDone && h.hasPermRec(r, permWorkBoardMove, k.Module, id) {
				return workMoveOutcome{code: http.StatusForbidden, err: uiError("Keine Berechtigung, diesen Vorgang abzuschließen.")}
			}
			return workMoveOutcome{code: http.StatusForbidden, err: uiError("Du kannst nur Vorgänge verschieben, die dir zugewiesen sind oder die du verantwortest.")}
		}
	}
	open := false
	for _, s := range k.OpenStatuses {
		open = open || s == rec.Status
	}
	if !open || rec.Archived {
		return workMoveOutcome{code: http.StatusConflict, err: uiError("Der Vorgang ist nicht mehr offen")}
	}
	if rec.Upcoming {
		return workMoveOutcome{code: http.StatusConflict, err: uiError("Anstehende Wartungen lassen sich nicht verschieben.")}
	}
	if rec.Status == target {
		return workMoveOutcome{code: http.StatusOK, noop: true}
	}
	if !direct {
		// eigener Vorgang: Zeit, Mitwirkende, Text (und Material) fragt der Assistent ab;
		// ob er abschließen darf, prüft er selbst (canFinish)
		return workMoveOutcome{code: http.StatusOK, needWizard: true}
	}
	if target == workMoveDone {
		bt, err := h.workMoveFinish(ctx, k, id, rec, u.ID, workMoveActorName(u.FirstName, u.LastName, u.Username))
		if err != nil {
			code := http.StatusBadRequest
			if errors.Is(err, errWorkMoveChanged) {
				code = http.StatusConflict
			}
			return workMoveOutcome{code: code, err: err}
		}
		return h.workMoveTimeOutcome(ctx, workMoveOutcome{code: http.StatusOK, closed: true, title: rec.Title}, bt)
	}
	if target == waitStatus && wait.Until.IsZero() {
		return workMoveOutcome{code: http.StatusBadRequest, err: uiError(waitdate.ErrRequired.Error())}
	}
	if target == waitStatus { // freier Tag als Wiedervorlage: Rückfrage (Rechte sind geprüft)
		answer := duedate.AnswerFrom(r, false)
		if bulk {
			// WorkMoveBulkWeb hat nur nach Wochenende und Feiertag gefragt. Die Abwesenheit wird hier je Vorgang
			// geprüft, denn eine Wiedervorlage wird später nie verlegt; ohne „Trotzdem setzen“ scheitert nur er.
			answer.Use = ""
		}
		if err := h.waitHand(ctx, k.Key, id, &wait, answer); err != nil {
			if bulk {
				err = errors.New(err.Error() + " " + tr(ctxLang(ctx), "Bitte diesen Vorgang einzeln verschieben."))
			}
			return workMoveOutcome{code: http.StatusConflict, err: err}
		}
	}
	bt, err := h.workMoveStatus(ctx, k, id, rec, target, wait, u.ID)
	if err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, errWorkMoveChanged) {
			code = http.StatusConflict
		}
		return workMoveOutcome{code: code, err: err}
	}
	return h.workMoveTimeOutcome(ctx, workMoveOutcome{code: http.StatusOK, title: rec.Title}, bt)
}

// workMoveDirect: ohne Abfrage verschieben? work.board_move, Bearbeiten-Recht der Art
// und (nach „Erledigt“) ihr Abschluss-Recht – alle am Vorgang (Abteilung, hasPermRec).
func (h *Handler) workMoveDirect(r *http.Request, k workKind, id, target string) bool {
	ck, ok := completionKinds[k.Key]
	if !ok || !h.hasPermRec(r, permWorkBoardMove, k.Module, id) || !h.hasPermRec(r, ck.EditPerm, k.Module, id) {
		return false
	}
	return target != workMoveDone || h.hasPermRec(r, ck.DonePerm, k.Module, id)
}

func workMoveActorName(first, last, username string) string {
	if n := strings.TrimSpace(first + " " + last); n != "" {
		return n
	}
	return username
}

// workMoveStatus: Wechsel in eine offene Spalte – bedingt auf den alten Status in einem
// Schritt mit Verlauf und Abgleich verknüpfter Vorgänge (workSetStatusFrom), dazu 1 h Zeit
// (auf die freie Lücke). Erster Wert: die gebuchte Zeit bzw. ihr Fehler (verschoben, aber
// nicht gebucht – protokolliert, der Aufrufer meldet es); err: nicht verschoben.
func (h *Handler) workMoveStatus(ctx context.Context, k workKind, id string, rec workMoveRecord, target string, wait waitSpec, uid string) (workMoveBooked, error) {
	if err := h.workSetStatusFrom(ctx, k.Key, id, rec.Status, target, uid, "Auf dem Board verschoben"); err != nil {
		if !errors.Is(err, errWorkMoveChanged) {
			componentLog("arbeitsbereich").Warn().Err(err).Str("art", k.Key).Str("id", id).Msg("board: status")
		}
		return workMoveBooked{}, err
	}
	// Termin vor der Zeit: scheitert er, wird zurückgenommen und nichts gebucht
	if target == waitStatus {
		if err := h.setWaitOrRevert(ctx, k.Key, id, rec.Status, wait, uid); err != nil {
			return workMoveBooked{}, err
		}
	}
	runID, minutes := h.workMovePeekTime(ctx, k, id, uid)
	res, timeErr := h.workMoveBookTimeLogged(ctx, k, id, rec.Title, uid, runID, minutes)
	return workMoveBooked{res: res, err: timeErr}, nil
}

// workMoveBookTimeLogged bucht die Zeit des Verschiebens und protokolliert einen Fehler
// als ERR (Rückgabe: der Fehler, damit die Antwort ihn meldet – nie still „verschoben“).
// Keine freie Lücke ist kein Fehler (Result.Skipped, nichts im Protokoll).
func (h *Handler) workMoveBookTimeLogged(ctx context.Context, k workKind, id, title, uid, runID string, minutes int) (timecheck.Result, error) {
	res, err := workMoveBookTimeHook(h, ctx, k, id, title, uid, runID, minutes)
	if err != nil {
		componentLog("arbeitsbereich").Error().Err(err).Str("art", k.Key).Str("id", id).Str("benutzer", uid).
			Int("minuten", minutes).Msg("board: verschoben, aber Zeit nicht gebucht")
	}
	return res, err
}

// workMoveBookTimeHook: im Test austauschbar (Fehler beim Zeitbuchen nachstellen).
var workMoveBookTimeHook = func(h *Handler, ctx context.Context, k workKind, id, title, uid, runID string, minutes int) (timecheck.Result, error) {
	return h.workMoveBookTime(ctx, k, id, title, uid, runID, minutes)
}

// workSetStatusFrom: offener Status → offener Status, nur wenn der Status noch „from“
// ist (sonst errWorkMoveChanged, nichts geschrieben). Das bedingte Update schreibt der
// Dienst selbst und zieht danach Verlauf und verknüpfte Vorgänge nach – kein zweites,
// unbedingtes Update (Wettlauf mit einem Abschluss dazwischen). Aufgabe und Wartung
// bekommen den Verlaufseintrag hier. Genutzt vom Board und vom Assistenten.
func (h *Handler) workSetStatusFrom(ctx context.Context, kind, id, from, to, uid, msg string) error {
	if closedStatus[to] || to == workMoveDone {
		return uiError("Abschließen nur über „Fertig“.")
	}
	var changed bool
	var err error
	switch kind {
	case "ticket":
		changed, err = h.tickets.UpdateStatusFrom(ctx, id, from, tickets.Status(to), uid)
	case "fault":
		changed, err = h.faults.UpdateStatusFrom(ctx, id, from, faults.FaultStatus(to), uid)
	case "task":
		changed, err = h.tasks.UpdateStatusFrom(ctx, id, from, tasks.Status(to), uid)
	case "maintenance":
		changed, err = h.maint.Repo().SetStatusFrom(ctx, id, from, maintenance.TaskStatus(to))
	default:
		return uiError("Unbekannter Vorgang")
	}
	if err != nil {
		return err
	}
	if !changed {
		return errWorkMoveChanged
	}
	if kind == "task" || kind == "maintenance" {
		h.addHistory(ctx, historyRef(kind), id, "status", "status", from, to, msg, uid)
	}
	return nil
}

// workMoveFinish: nach „Erledigt“ ohne Abfrage. Pflichtprüfungen zuerst (Alarm-Ticket
// braucht eine Ursache, Wartung ihre Pflicht-Checkliste), dann Maßnahme (der Abschluss
// verlangt eine) und Abschluss; die Zeit wird erst nach erfolgreichem Abschluss gebucht.
// Der Abschluss ist bedingt auf den gelesenen Status (ResolveFrom; Wartung: markDone nur
// bei offenem Auftrag): Hat ihn inzwischen jemand anders abgeschlossen oder verschoben –
// auch am anderen Server –, gibt es errWorkMoveChanged, und es wird nichts gebucht.
// Scheitert der Abschluss (z. B. Material nicht buchbar), wird die eben angelegte
// Maßnahme wieder entfernt – ein neuer Versuch bucht also weder Zeit noch Maßnahme doppelt.
// Erster Wert: die gebuchte Zeit bzw. ihr Fehler (abgeschlossen, aber nicht gebucht –
// protokolliert, der Aufrufer meldet es).
func (h *Handler) workMoveFinish(ctx context.Context, k workKind, id string, rec workMoveRecord, uid, name string) (workMoveBooked, error) {
	switch k.Key {
	case "ticket":
		// leere Ursache: der Board-Text zählt nicht als Ursache eines Alarm-Tickets
		if err := h.tickets.RequireRootCause(ctx, id, ""); err != nil {
			return workMoveBooked{}, err
		}
	case "maintenance":
		if err := h.completionChecklistDone(ctx, id); err != nil {
			return workMoveBooked{}, err
		}
		if err := h.maintNobodyElse(ctx, id, uid); err != nil {
			return workMoveBooked{}, err
		}
	}
	text := "Auf dem Board nach Erledigt verschoben (" + name + ")"
	actionID, err := h.workMoveAddAction(ctx, k.Key, id, text, uid)
	if err != nil {
		return workMoveBooked{}, err
	}
	runID, minutes := h.workMovePeekTime(ctx, k, id, uid)
	// vorhandene Lösung und Ursache bleiben (Resolve überschreibt beide)
	resolution := rec.Resolution
	if strings.TrimSpace(resolution) == "" {
		resolution = text
	}
	changed := true
	switch k.Key {
	case "ticket":
		changed, err = h.tickets.ResolveFrom(ctx, id, rec.Status, resolution, "", uid, true)
	case "fault":
		changed, err = h.faults.ResolveFrom(ctx, id, rec.Status, resolution, rec.RootCause, uid, true)
	case "task":
		changed, err = h.tasks.ResolveFrom(ctx, id, rec.Status, resolution, rec.RootCause, uid, true)
	case "maintenance":
		// Complete prüft „offen“, markDone schließt nur offene Aufträge ab (bedingtes Update)
		err = h.maint.CompleteTaskValidated(ctx, id, uid, &maintenance.CompleteTaskInput{Notes: text, DurationMin: minutes, RefuseOthers: true}, true)
	}
	if err == nil && !changed {
		err = errWorkMoveChanged
	}
	if err != nil {
		if actionID != "" {
			if derr := h.workMoveDeleteAction(ctx, k.Key, id, actionID); derr != nil {
				componentLog("arbeitsbereich").Warn().Err(derr).Str("art", k.Key).Str("id", id).Msg("board: maßnahme zurücknehmen")
			}
		}
		// inzwischen anderswo abgeschlossen oder verschoben (z. B. Wartung „bereits
		// abgeschlossen“) → einheitlich „Inzwischen geändert“
		if !errors.Is(err, errWorkMoveChanged) {
			if now, lerr := h.workMoveLoad(ctx, k, id); lerr == nil && (now.Status != rec.Status || now.Archived) {
				err = errWorkMoveChanged
			}
		}
		return workMoveBooked{}, err
	}
	res, timeErr := h.workMoveBookTimeLogged(ctx, k, id, rec.Title, uid, runID, minutes)
	return workMoveBooked{res: res, err: timeErr}, nil
}

// workMoveAddAction legt die Board-Maßnahme an und liefert ihre ID (zum Zurücknehmen).
func (h *Handler) workMoveAddAction(ctx context.Context, kind, id, text, uid string) (string, error) {
	switch kind {
	case "ticket":
		a, err := h.tickets.AddAction(ctx, id, text, uid)
		if err != nil || a == nil {
			return "", err
		}
		return a.ID, nil
	case "fault":
		a, err := h.faults.AddAction(ctx, id, text, uid)
		if err != nil || a == nil {
			return "", err
		}
		return a.ID, nil
	case "task":
		a, err := h.tasks.AddAction(ctx, id, text, uid)
		if err != nil || a == nil {
			return "", err
		}
		return a.ID, nil
	case "maintenance":
		a, err := h.maint.AddAction(ctx, id, text, uid)
		if err != nil || a == nil {
			return "", err
		}
		return a.ID, nil
	}
	return "", nil
}

// workMoveDeleteAction nimmt die Board-Maßnahme nach einem gescheiterten Abschluss zurück.
func (h *Handler) workMoveDeleteAction(ctx context.Context, kind, id, actionID string) error {
	switch kind {
	case "ticket":
		return h.tickets.DeleteAction(ctx, id, actionID)
	case "fault":
		return h.faults.DeleteAction(ctx, id, actionID)
	case "task":
		return h.tasks.DeleteAction(ctx, id, actionID)
	case "maintenance":
		return h.maint.DeleteAction(ctx, id, actionID)
	}
	return nil
}

// workMovePeekTime: läuft die Uhr der Person auf dem Vorgang? Liefert ihre ID und die
// Minuten bis jetzt, sonst die Standardzeit (1 h). Schreibt nichts.
func (h *Handler) workMovePeekTime(ctx context.Context, k workKind, id, uid string) (string, int) {
	ck := completionKinds[k.Key]
	var runID string
	var runStart time.Time
	_ = h.db.QueryRow(ctx, `SELECT id::text, started_at FROM time_entries
		WHERE user_id = $1::uuid AND ref_type::text = $2 AND ref_id = $3::uuid AND ended_at IS NULL
		ORDER BY started_at DESC LIMIT 1`, uid, ck.RefType, id).Scan(&runID, &runStart)
	if runID == "" {
		return "", workMoveMinutes
	}
	return runID, max(1, int(time.Since(runStart).Minutes()))
}

// workMoveBookTime bucht die Zeit des Verschiebens über die Schreibstelle (timecheck): Läuft die Uhr
// (runID), wird sie beendet (Stopp von Hand: volle Dauer, auf die freie Lücke); sonst „minutes“ bis
// jetzt, gekürzt auf die freie Lücke (FitGap). Keine Lücke ist kein Fehler (Result.Skipped); hat
// inzwischen jemand anders die Uhr beendet, wird nichts mehr gebucht (ebenfalls Skipped). Jede
// Transaktion sperrt zuerst die Person, dann die Zeilen.
func (h *Handler) workMoveBookTime(ctx context.Context, k workKind, id, title, uid, runID string, minutes int) (timecheck.Result, error) {
	ck := completionKinds[k.Key]
	tw := h.timeWriter()
	end := time.Now()
	var res timecheck.Result
	err := tw.InTx(ctx, func(tx pgx.Tx) error {
		var err error
		if runID != "" {
			res, err = tw.Stop(ctx, tx, runID, uid, end)
			if errors.Is(err, timecheck.ErrNotRunning) || errors.Is(err, timecheck.ErrNotFound) {
				res, err = timecheck.Result{Skipped: true}, nil
			}
			return err
		}
		start := end.Add(-time.Duration(minutes) * time.Minute)
		res, err = tw.Create(ctx, tx, timecheck.Entry{UserID: uid, RefType: ck.RefType, RefID: id,
			Description: ck.Label + ": " + title + " (Board)", StartedAt: start, EndedAt: &end},
			timecheck.Opts{Mode: timecheck.FitGap, ActorID: uid})
		return err
	})
	if err != nil {
		return timecheck.Result{}, err
	}
	return res, nil
}

// workMoveKind: Art aus dem Pfad (nur verschiebbare Arten).
func workMoveKind(r *http.Request) (workKind, bool) {
	key := chi.URLParam(r, "kind")
	k, ok := workKinds[key]
	return k, ok && workMoveKinds[key]
}

// WorkMoveWeb: POST /work/{kind}/{id}/move – einen Vorgang auf dem Board verschieben.
func (h *Handler) WorkMoveWeb(w http.ResponseWriter, r *http.Request) {
	lang := ctxLang(r.Context())
	fail := func(code int, msg string) {
		completionJSON(w, code, map[string]any{"success": false, "error": tr(lang, msg)})
	}
	k, ok := workMoveKind(r)
	if !ok || h.db == nil {
		fail(http.StatusNotFound, "Unbekannter Vorgang")
		return
	}
	in, err := readWorkMoveRequest(w, r)
	if err != nil {
		fail(http.StatusBadRequest, "ungültige Daten")
		return
	}
	if !workMoveTarget(k, in.Status) {
		fail(http.StatusBadRequest, "Unbekannte Spalte")
		return
	}
	if err := in.checkWait(); err != nil {
		fail(http.StatusBadRequest, err.Error())
		return
	}
	id := chi.URLParam(r, "id")
	res := h.workMoveOne(r, k, id, in.Status, in.wait, false)
	if duedate.WriteFreeDay(w, res.err) {
		return
	}
	if res.err != nil {
		fail(res.code, h.closeErrText(r, res.err))
		return
	}
	if res.needWizard {
		completionJSON(w, http.StatusOK, map[string]any{"success": true, "needWizard": true, "kind": k.Key, "id": id, "target": in.Status})
		return
	}
	out := map[string]any{"success": true, "ok": true, "kind": k.Key, "id": id, "status": in.Status,
		"closed": res.closed, "unchanged": res.noop, "message": workMoveMessage(lang, k, in.Status)}
	if res.timeNote != "" {
		// gekürzt oder keine Lücke frei: verschoben, kein Fehler – der Hinweis gehört zur Meldung
		out["notice"], out["message"] = res.timeNote, workMoveMessage(lang, k, in.Status)+" "+res.timeNote
	}
	if res.timeFailed {
		// verschoben, aber ohne Zeit: deutlich melden (ein neuer Versuch bucht nicht mehr)
		warn := tr(lang, workMoveTimeWarning)
		out["timeBooked"], out["warning"], out["message"] = false, warn, warn
	}
	completionJSON(w, http.StatusOK, out)
}

// workMoveMessage: Meldung für die Statusleiste („Nach … verschoben“).
func workMoveMessage(lang string, k workKind, target string) string {
	label := "Erledigt"
	for _, s := range k.Flow {
		if s.Key == target {
			label = s.Label
		}
	}
	return tr(lang, "Nach „%s“ verschoben.", tr(lang, label))
}

// workMoveResult: Ergebnis je Vorgang der Sammel-Verschiebung.
type workMoveResult struct {
	ID     string `json:"id"`
	OK     bool   `json:"ok"`
	Closed bool   `json:"closed,omitempty"`
	Error  string `json:"error,omitempty"`
	// Warning: verschoben, aber die Zeit wurde nicht gebucht
	Warning string `json:"warning,omitempty"`
	// Notice: Hinweis zur Zeit (gekürzt, keine Lücke frei) – kein Fehler
	Notice string `json:"notice,omitempty"`
}

// workMoveNoticeSummary: Hinweise der Sammel-Verschiebung für die Meldung – ein Hinweis mit dem Titel des
// Vorgangs, gleiche Hinweise mehrerer Vorgänge zusammengefasst („3 Vorgänge: …“), in der Reihenfolge des
// ersten Auftretens.
func workMoveNoticeSummary(lang string, titles, notes []string) string {
	var order []string
	count := map[string]int{}
	first := map[string]string{}
	for i, n := range notes {
		if n == "" {
			continue
		}
		if count[n] == 0 {
			order = append(order, n)
			first[n] = titles[i]
		}
		count[n]++
	}
	var out []string
	for _, n := range order {
		switch {
		case count[n] > 1:
			out = append(out, tr(lang, "%d Vorgänge: %s", count[n], n))
		case strings.TrimSpace(first[n]) != "":
			out = append(out, "„"+first[n]+"“: "+n)
		default:
			out = append(out, n)
		}
	}
	return strings.Join(out, " ")
}

// WorkMoveBulkWeb: POST /work/{kind}/move – mehrere Vorgänge (nur mit work.board_move;
// das Recht prüft der Handler zusätzlich je Vorgang in seiner Abteilung).
func (h *Handler) WorkMoveBulkWeb(w http.ResponseWriter, r *http.Request) {
	lang := ctxLang(r.Context())
	fail := func(code int, msg string) {
		completionJSON(w, code, map[string]any{"success": false, "error": tr(lang, msg)})
	}
	k, ok := workMoveKind(r)
	if !ok || h.db == nil {
		fail(http.StatusNotFound, "Unbekannter Vorgang")
		return
	}
	if !h.hasPerm(r, permWorkBoardMove) {
		fail(http.StatusForbidden, "Keine Berechtigung, mehrere Vorgänge zu verschieben.")
		return
	}
	in, err := readWorkMoveRequest(w, r)
	if err != nil {
		fail(http.StatusBadRequest, "ungültige Daten")
		return
	}
	if !workMoveTarget(k, in.Status) {
		fail(http.StatusBadRequest, "Unbekannte Spalte")
		return
	}
	if len(in.IDs) == 0 {
		fail(http.StatusBadRequest, "Bitte mindestens einen Vorgang auswählen.")
		return
	}
	if len(in.IDs) > workMoveMaxBulk {
		fail(http.StatusBadRequest, "Zu viele Vorgänge auf einmal.")
		return
	}
	if err := in.checkWait(); err != nil {
		fail(http.StatusBadRequest, err.Error())
		return
	}
	// freier Tag als Wiedervorlage: eine Frage für alle (ohne Blick in Abwesenheiten)
	if ref := waitRef(k.Key); ref != "" && in.Status == waitStatus && !in.wait.Until.IsZero() {
		res, ok := h.askDay(w, r, duedate.HandInput{RefType: ref, People: []string{}, Day: in.wait.Until})
		if !ok {
			return
		}
		if y, m, d := res.Day.Date(); !res.Day.Equal(duedate.Day(in.wait.Until)) {
			in.wait.Until = time.Date(y, m, d, 0, 0, 0, 0, in.wait.Until.Location())
		}
		in.wait.Hand = res
	}
	results := make([]workMoveResult, 0, len(in.IDs))
	moved, failed, timeFailed := 0, 0, 0
	var titles, notes []string // Hinweise zur Zeit je Vorgang
	for _, id := range in.IDs {
		if r.Context().Err() != nil {
			results = append(results, workMoveResult{ID: id, Error: tr(lang, "abgebrochen")})
			failed++
			continue
		}
		res := h.workMoveOne(r, k, id, in.Status, in.wait, true)
		if res.err != nil {
			results = append(results, workMoveResult{ID: id, Error: h.closeErrText(r, res.err)})
			failed++
			continue
		}
		mr := workMoveResult{ID: id, OK: true, Closed: res.closed, Notice: res.timeNote}
		if res.timeFailed {
			mr.Warning = tr(lang, workMoveTimeWarning)
			timeFailed++
		}
		titles, notes = append(titles, res.title), append(notes, res.timeNote)
		results = append(results, mr)
		moved++
	}
	msg := workMoveMessage(lang, k, in.Status)
	if sum := workMoveNoticeSummary(lang, titles, notes); sum != "" {
		msg += " " + sum
	}
	out := map[string]any{"success": failed == 0, "kind": k.Key, "status": in.Status,
		"moved": moved, "failed": failed, "results": results, "message": msg}
	if timeFailed > 0 {
		warn := tr(lang, workMoveTimeWarning)
		out["timeFailed"], out["warning"] = timeFailed, warn
		out["message"] = msg + " " + warn
	}
	completionJSON(w, http.StatusOK, out)
}
