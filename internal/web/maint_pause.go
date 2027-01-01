package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/timecheck"
	"pdh/internal/core/users"
	"pdh/internal/modules/maintenance"
)

// Wartung unterbrechen und woanders oder durch eine andere Person weitermachen
// (Entwurf 2026-12-05-rundgang-pausieren-design.md). Ein Abschnitt je Person beginnt mit dem ersten
// gespeicherten Punkt (maintenance.TouchSessionTx) und endet mit „Unterbrechen“, „Fertig“ oder nach zwei
// Stunden ohne Punkt (maint_session_job.go).

// vorgViaLeitstand: Herkunft eines Abschnitts, der am Leitstand begonnen wurde.
const vorgViaLeitstand = "leitstand"

// completionVia: Herkunft einer Anfrage an /complete/… – Token des Terminals (Karte oder gewählt), Token des
// Leitstands, sonst die angemeldete Sitzung im PDH.
func (h *Handler) completionVia(r *http.Request) string {
	if appDevice(r) != nil {
		return appVia
	}
	c := h.boardCompleteClaims(r)
	if c == nil {
		return zeitViaPDH
	}
	if tv, _ := c["tv"].(string); tv == vorgViaKarte || tv == vorgViaGewaehlt {
		return tv
	}
	return vorgViaLeitstand
}

// parseOpenedAt: Öffnen des Assistenten (RFC 3339); unlesbar = keine Angabe.
func parseOpenedAt(s string) *time.Time {
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(s))
	if err != nil {
		return nil
	}
	return &t
}

// maintPauseRequest: Eingaben des Fensters „Unterbrechen“.
type maintPauseRequest struct {
	Once       string   `json:"once"`       // Einmal-Kennung des Fensters (Pflicht)
	Start      string   `json:"start"`      // YYYY-MM-DDTHH:MM (Ortszeit)
	Minutes    int      `json:"minutes"`    // Pflicht, außer eine eigene Uhr oder Terminal-Arbeit an diesem Auftrag läuft
	Colleagues []string `json:"colleagues"` // wer war dabei (gelbe Einträge wie im Assistenten)
	Note       string   `json:"note"`       // Übergabe, freiwillig
	StationID  string   `json:"station_id"` // leer = Station des letzten eigenen Punkts
	OpenedAt   string   `json:"opened_at"`  // Öffnen des Assistenten (RFC 3339)
}

// maintPauseResult: was „Unterbrechen“ getan hat.
type maintPauseResult struct {
	Minutes int
	Stopped string // "clock" (eigene Uhr), "work" (Terminal-Arbeit) oder ""
	Note    string // Hinweis zur Zeit (gekürzt, nicht gebucht, andere Uhr beendet)
	Waiting bool   // der Auftrag steht jetzt auf „Wartet“
	shared  []string
	start   time.Time
	end     time.Time
	work    *zeitStopped
}

var (
	// errPauseNoList: Unterbrechen gibt es nur mit Checkliste; sonst reicht „Geht noch weiter“.
	errPauseNoList  = uiError("Unterbrechen geht nur bei Wartungen mit Checkliste – bitte „Geht noch weiter“ nutzen.")
	errPauseNoTime  = uiError("Bitte die Zeit angeben.")
	errPauseStation = uiError("Diese Station gehört nicht zum Auftrag.")
)

// pauseRefused: fachliche Ablehnung mit eigenem Status (409 statt 400).
type pauseRefused struct{ msg string }

func (e *pauseRefused) Error() string { return e.msg }

// MaintPauseWeb: POST /complete/maintenance/{id}/pause – eigenen Abschnitt beenden, Zeit buchen, Notiz für den
// Nächsten. Ein zweites Absenden desselben Fensters antwortet „schon erledigt“ und ändert nichts.
func (h *Handler) MaintPauseWeb(w http.ResponseWriter, r *http.Request) {
	k, id, ok := h.completionKind(w, r)
	if !ok {
		return
	}
	lang := ctxLang(r.Context())
	fail := func(code int, msg string) {
		completionJSON(w, code, map[string]any{"success": false, "error": msg})
	}
	if k.Type != "maintenance" || h.maint == nil {
		fail(http.StatusNotFound, tr(lang, "unbekannter Vorgang"))
		return
	}
	var in maintPauseRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&in); err != nil || len(strings.TrimSpace(in.Once)) < 8 {
		fail(http.StatusBadRequest, tr(lang, "ungültige Daten"))
		return
	}
	res, already, code, err := h.maintPause(r, k, id, in)
	if err != nil {
		fail(code, h.closeErrText(r, err))
		return
	}
	if already {
		completionJSON(w, http.StatusOK, map[string]any{"success": true, "message": tr(lang, "Schon unterbrochen."), "data": map[string]any{"already": true}})
		return
	}
	msg := tr(lang, "Unterbrochen – weitermachen kann jeder, der Wartungen dieser Abteilung durchführen darf.")
	if res.Note != "" {
		msg += " " + res.Note
	}
	completionJSON(w, http.StatusOK, map[string]any{"success": true, "message": msg,
		"data": map[string]any{"already": false, "minutes": res.Minutes, "stopped": res.Stopped, "waiting": res.Waiting, "note_text": res.Note}})
}

// maintPause: Prüfungen ohne Sperre, dann alles in einer Transaktion (maintPauseTx), danach die Nachrichten.
// Gemeinsam für Weboberfläche, Leitstand, Terminal und App.
func (h *Handler) maintPause(r *http.Request, k completionKind, id string, in maintPauseRequest) (res maintPauseResult, already bool, code int, err error) {
	ctx, u := r.Context(), getUser(r)
	lang := ctxLang(ctx)
	in.Note = strings.TrimSpace(in.Note)
	if utf8.RuneCountInString(in.Note) > maintenance.SessionNoteMax {
		return res, false, http.StatusBadRequest, uiError("Die Notiz darf höchstens 500 Zeichen haben.")
	}
	if in.Minutes < 0 || in.Minutes > 24*60 {
		return res, false, http.StatusBadRequest, uiError("Die Arbeitszeit muss zwischen 1 Minute und 24 Stunden liegen.")
	}
	if len(in.Colleagues) > 50 {
		return res, false, http.StatusBadRequest, uiError("Zu viele Mitarbeitende ausgewählt.")
	}
	if in.StationID != "" && !isUUIDString(in.StationID) {
		return res, false, http.StatusBadRequest, errPauseStation
	}
	crew := crewOf(ctx) // Team-Gerät: die übrigen Gewählten bekommen dieselbe Zeit, sofort gültig
	colleagues, _, err := h.completionValidColleagues(ctx, append(crewIDs(crew.others()), in.Colleagues...), u.ID)
	if err != nil {
		return res, false, http.StatusBadRequest, err
	}
	now := time.Now()
	var start, end time.Time
	if in.Minutes > 0 {
		start = now.Add(-time.Duration(in.Minutes) * time.Minute)
		if t, e := time.ParseInLocation("2006-01-02T15:04", in.Start, time.Local); e == nil {
			start = t
		}
		end = start.Add(time.Duration(in.Minutes) * time.Minute)
		if err := h.pauseMonthLocked(r, crew, k, id, colleagues, start, now); err != nil {
			return res, false, http.StatusForbidden, err
		}
	}
	title, _, err := h.completionRecord(ctx, k, id)
	if err != nil {
		return res, false, http.StatusNotFound, err
	}
	desc := k.Label + ": " + title
	if n := h.terminalViaNote(r); n != "" { // am Terminal gewählt, nicht selbst angemeldet
		desc += " – " + n
	}
	via, place := h.completionVia(r), h.terminalPlace(r)
	mu := workMoveLock(k.Type, id) // wie Assistent und Board: ein Vorgang nacheinander
	mu.Lock()
	defer mu.Unlock()
	job := maintPauseJob{TaskID: id, RefType: k.RefType, Desc: desc, Via: via, Place: place, User: u, Crew: crew, Colleagues: colleagues,
		Start: start, End: end, Opened: parseOpenedAt(in.OpenedAt), In: in, Lang: lang, Picked: h.completionPicked(r)}
	err = h.timeWriter().InTx(ctx, func(tx pgx.Tx) error {
		var err error
		res, err = h.maintPauseTx(ctx, tx, job, now)
		return err
	})
	var refused *pauseRefused
	switch {
	case errors.Is(err, errBookDone):
		h.terminalTokenUsed(r, k, id)
		return res, true, http.StatusOK, nil
	case errors.As(err, &refused), errors.Is(err, maintenance.ErrSessionClosed):
		return res, false, http.StatusConflict, err
	case errors.Is(err, maintenance.ErrTaskArchived):
		return res, false, http.StatusLocked, uiError("Archiviert – zuerst aus dem Archiv zurückholen.")
	case maintenance.IsInputError(err), errors.Is(err, errPauseNoList), errors.Is(err, errPauseNoTime), errors.Is(err, errPauseStation):
		return res, false, http.StatusBadRequest, err
	case err != nil:
		return res, false, timeWriteStatus(err), err
	}
	bg := context.WithoutCancel(ctx)
	h.terminalTokenUsed(r, k, id)
	if res.work != nil {
		h.zeitStoppedHistory(bg, res.work, u.ID, u.ID, place)
	}
	if len(res.shared) > 0 {
		h.completionNotifyShared(bg, k, id, res.shared, fmt.Sprintf("⏱ %s hat dich bei %s „%s“ als beteiligt eingetragen: %s–%s (%s). Bitte in der Zeiterfassung bestätigen: /time",
			strings.TrimSpace(u.FirstName+" "+u.LastName), k.Label, title, res.start.Local().Format("02.01. 15:04"), res.end.Local().Format("15:04"), durationText(res.Minutes)))
	}
	return res, false, http.StatusOK, nil
}

// pauseMonthLocked: Nachtragen vor dem laufenden Monat – dieselbe Grenze wie im Abschluss-Assistenten und bei /time.
func (h *Handler) pauseMonthLocked(r *http.Request, crew *appCrew, k completionKind, id string, colleagues []string, start, now time.Time) error {
	if !start.Before(correctMonthStart()) || now.Sub(start) <= 24*time.Hour {
		return nil
	}
	if h.ownTimeLocked(r, timeEntryCur{UserID: getUser(r).ID, RefType: k.RefType, RefID: id}, start) {
		return uiError(msgOwnTimeMonth)
	}
	for _, c := range colleagues {
		cur := timeEntryCur{UserID: c, RefType: k.RefType, RefID: id}
		if m := crew.member(c); m != nil {
			if h.ownTimeLocked(asMember(r, m), cur, start) {
				return uiError(msgOwnTimeMonth)
			}
		} else if !h.mayEditOtherTime(r, cur) {
			return uiError(msgOtherTimeMonth)
		}
	}
	return nil
}

// maintPauseJob: geprüfte Angaben für maintPauseTx.
type maintPauseJob struct {
	TaskID, RefType, Desc, Via, Place, Lang string
	User                                    *users.User
	Crew                                    *appCrew
	Colleagues                              []string
	Start, End                              time.Time // leer = keine Minuten angegeben
	Opened                                  *time.Time
	In                                      maintPauseRequest
	Picked                                  bool // am Terminal nur gewählt: ihre übrigen Zeiten bleiben unberührt und ungenannt
}

// maintPauseTx: Unterbrechen in einer Transaktion – ganz oder gar nicht. Reihenfolge der Sperren: Einmal-Kennung,
// Auftrag (LockTask), Personen (sortiert), Zeilen.
func (h *Handler) maintPauseTx(ctx context.Context, tx pgx.Tx, j maintPauseJob, now time.Time) (maintPauseResult, error) {
	var res maintPauseResult
	uid := j.User.ID
	if err := pageOnceClaimTx("maint_pause", "/complete/maintenance/pause", uid, j.In.Once)(ctx, tx); err != nil {
		return res, err
	}
	if err := maintenance.LockTask(ctx, tx, j.TaskID); err != nil {
		return res, err
	}
	var status string
	err := tx.QueryRow(ctx, `SELECT status::text FROM maintenance_tasks WHERE id = $1::uuid FOR NO KEY UPDATE`, j.TaskID).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && closedStatus[status] {
		return res, &pauseRefused{"Der Auftrag ist nicht mehr offen."}
	}
	if err != nil {
		return res, err
	}
	if err := h.maint.Repo().EnsureStepsTx(ctx, tx, j.TaskID); err != nil {
		return res, err
	}
	prog, err := maintProgressTx(ctx, tx, j.TaskID, uid, j.In.StationID)
	if err != nil {
		return res, err
	}
	if prog.Total == 0 {
		return res, errPauseNoList
	}
	if j.In.StationID != "" && prog.StationNo == 0 {
		return res, errPauseStation
	}
	if err := timeLockPeople(ctx, tx, append([]string{uid}, j.Colleagues...)); err != nil {
		return res, err
	}
	// eigener Abschnitt; fehlt er, hat ihn vielleicht schon ein anderes Gerät beendet
	s, err := maintenance.OpenSessionTx(ctx, tx, j.TaskID, uid)
	if err != nil {
		return res, err
	}
	if s == nil {
		last, err := maintenance.LastEndedSession(ctx, tx, j.TaskID, uid)
		if err != nil {
			return res, err
		}
		// nur selbst unterbrochen heißt erledigt: Nach dem Lauf „2 Stunden ohne Punkt“ geht es normal weiter
		if last != nil && last.EndKind == maintenance.EndPaused && j.Opened != nil && last.EndedAt.After(*j.Opened) {
			return res, &pauseRefused{tr(j.Lang, "Schon unterbrochen um %s.", last.EndedAt.In(time.Local).Format("15:04"))}
		}
		if s, _, err = maintenance.TouchSessionTx(ctx, tx, j.TaskID, uid, j.Via, maintenance.SessionStart(j.Opened, now), now); err != nil {
			return res, err
		}
	}
	entryID, err := h.pauseTimeTx(ctx, tx, j, s.StartedAt, now, &res)
	if err != nil {
		return res, err
	}
	if err := maintenance.EndSessionTx(ctx, tx, s.ID, maintenance.SessionEnd{Kind: maintenance.EndPaused, StationInfraID: prog.StationID,
		StationName: prog.StationName, Note: j.In.Note, TimeEntryID: entryID, At: now}); err != nil {
		return res, err
	}
	// arbeitet niemand mehr daran, wartet der Auftrag
	open, err := maintenance.OpenSessionsTx(ctx, tx, j.TaskID)
	if err != nil {
		return res, err
	}
	running, err := maintenance.RunningTx(ctx, tx, j.TaskID, "") // Uhr oder Terminal-Arbeit einer anderen Person
	if err != nil {
		return res, err
	}
	newStatus := status
	if len(open) == 0 && !running {
		newStatus, res.Waiting = string(maintenance.TaskPending), true
	} else if len(open) == 0 {
		if err := maintenance.PauseLaterTx(ctx, tx, j.TaskID); err != nil {
			return res, err
		}
	}
	if newStatus != status {
		if _, err := tx.Exec(ctx, `UPDATE maintenance_tasks SET status = 'pending', updated_at = NOW() WHERE id = $1::uuid`, j.TaskID); err != nil {
			return res, err
		}
	}
	msg := "Unterbrochen" + prog.text()
	if j.In.Note != "" {
		msg += ". Notiz: " + j.In.Note
	}
	_, err = tx.Exec(ctx, `INSERT INTO record_history (ref_type, ref_id, action, field_name, old_value, new_value, message, created_by, origin_via, place, people_ids)
		VALUES ('maintenance_task', $1::uuid, 'paused', 'status', $2, $3, $4, $5::uuid, $6, $7, ARRAY[$5::uuid])`,
		j.TaskID, status, newStatus, msg, uid, j.Via, j.Place)
	return res, err
}

// pauseTimeTx bucht die Zeit des Abschnitts genau einmal: eigene Uhr an diesem Auftrag stoppen, sonst laufende
// Terminal-Arbeit an diesem Auftrag beenden, sonst die angegebenen Minuten (pauseOwnTimeTx). from = Beginn des
// Abschnitts: Begann die Uhr erst später, kommt die Zeit davor als Vorschlag.
func (h *Handler) pauseTimeTx(ctx context.Context, tx pgx.Tx, j maintPauseJob, from, now time.Time, res *maintPauseResult) (entryID string, err error) {
	tw, uid := h.timeWriter(), j.User.ID
	var runID, workID string
	var running *time.Time
	err = tx.QueryRow(ctx, `SELECT COALESCE((SELECT t.id::text FROM time_entries t WHERE t.user_id = $1::uuid AND t.ref_type::text = $2::text AND t.ref_id = $3::uuid
			AND t.ended_at IS NULL ORDER BY t.started_at DESC LIMIT 1), ''),
		COALESCE((SELECT w.id::text FROM work_sessions w WHERE w.user_id = $1::uuid AND w.ref_type = $2::text AND w.ref_id = $3::uuid AND w.ended_at IS NULL LIMIT 1), ''),
		COALESCE((SELECT MAX(t.started_at) FROM time_entries t WHERE t.user_id = $1::uuid AND t.ref_type::text = $2::text AND t.ref_id = $3::uuid AND t.ended_at IS NULL),
			(SELECT MAX(w.started_at) FROM work_sessions w WHERE w.user_id = $1::uuid AND w.ref_type = $2::text AND w.ref_id = $3::uuid AND w.ended_at IS NULL))`,
		uid, j.RefType, j.TaskID).Scan(&runID, &workID, &running)
	if err != nil {
		return "", err
	}
	switch {
	case runID != "":
		out, err := tw.Stop(ctx, tx, runID, uid, now)
		if err != nil {
			return "", err
		}
		h.timeTitles(ctx, &out)
		entryID, res.Stopped, res.Note = runID, "clock", timeNote(j.Lang, out)
		res.start, res.end, res.Minutes = out.StartedAt, *out.EndedAt, out.Minutes
	case workID != "":
		st, err := h.workStopTx(ctx, tx, uid, now)
		if err != nil {
			return "", err
		}
		res.Stopped = "work"
		if st == nil {
			break
		}
		res.work, entryID, res.Minutes = st, st.EntryID, st.Minutes
		switch {
		case st.Forgotten:
			res.Note = tr(j.Lang, "Sie war vergessen und ist ohne Zeitbuchung beendet. Bitte unter Zeitbuchungen im Reiter „Vergessen“ nachtragen.")
		case st.NoTime:
			res.Note = tr(j.Lang, "Keine Zeit gebucht – die Zeit war schon anders gebucht.")
		case st.Shortened:
			res.Note = bookedOnlyText(j.Lang, st.Minutes)
		}
		if entryID != "" {
			if err := tx.QueryRow(ctx, `SELECT started_at, ended_at FROM time_entries WHERE id = $1::uuid`, entryID).Scan(&res.start, &res.end); err != nil {
				return "", err
			}
		}
	case j.Start.IsZero():
		return "", errPauseNoTime
	default:
		if entryID, err = h.pauseOwnTimeTx(ctx, tx, j, now, res); err != nil {
			return "", err
		}
	}
	if running != nil { // die Uhr verdeckt die Zeit davor nicht
		p, err := h.proposeGapsTx(ctx, tx, timecheck.Entry{UserID: uid, RefType: j.RefType, RefID: j.TaskID, Description: j.Desc}, from, *running)
		if err != nil {
			return "", err
		}
		res.Note = joinText(res.Note, p.ownText(j.Lang))
	}
	if !res.end.After(res.start) { // keine eigene Zeit übrig: nichts zu teilen
		return entryID, nil
	}
	me := strings.TrimSpace(j.User.FirstName + " " + j.User.LastName)
	for _, c := range j.Colleagues {
		end := res.end
		e := timecheck.Entry{UserID: c, RefType: j.RefType, RefID: j.TaskID, Description: j.Desc + " (eingetragen von " + me + ")", StartedAt: res.start, EndedAt: &end,
			Pending: true, PendingFrom: uid}
		if j.Crew.has(c) {
			e.Description, e.Pending, e.PendingFrom = j.Desc+" (Team-Gerät)", false, ""
		} else {
			res.shared = append(res.shared, c)
		}
		if _, err := tw.Create(ctx, tx, e, timecheck.Opts{Mode: timecheck.Strict, ActorID: uid}); err != nil {
			return "", err
		}
	}
	return entryID, nil
}

// pauseOwnTimeTx bucht die angegebenen Minuten. Läuft eine Zeit der Person an einem anderen Vorgang, endet sie dabei
// (Entscheidung des Anwenders vom 05.12.2026; das Fenster sagt es vorher), verliert aber nie etwas, was danach kam:
//   - vor dem Beginn dieser Zeit gestartet: sie endet beim Beginn,
//   - später gestartet: sie wird bis jetzt voll gebucht, und die Zeit hier endet davor.
//
// Hat sich die Person nicht ausgewiesen (Picked), bleibt die andere Zeit unberührt; eine Überschneidung wird
// abgelehnt wie im Abschluss-Assistenten.
func (h *Handler) pauseOwnTimeTx(ctx context.Context, tx pgx.Tx, j maintPauseJob, now time.Time, res *maintPauseResult) (string, error) {
	tw, uid, end := h.timeWriter(), j.User.ID, j.End
	var all timecheck.Result
	var later *time.Time // Beginn der anderen Zeit, wenn sie in diese hineinragt
	if !j.Picked {
		clock, work, err := runningElsewhereTx(ctx, tx, uid)
		if err != nil {
			return "", err
		}
		if clock != nil && !clock.Before(j.Start) {
			if all.Stopped, err = tw.StopRunning(ctx, tx, uid, now); err != nil {
				return "", err
			}
			later = clock
		}
		if work != nil {
			at := now
			if work.Before(j.Start) {
				at = j.Start
			} else if later == nil || work.Before(*later) {
				later = work
			}
			st, _, err := h.workStopForStart(ctx, tx, uid, at)
			if err != nil {
				return "", err
			}
			if st != nil {
				res.work, _ = st.Detail.(*zeitStopped)
				all.Stopped = append(all.Stopped, *st)
			}
		}
		if later != nil && later.Before(end) {
			end = *later
		} else {
			later = nil
		}
	}
	note := ""
	if end.Sub(j.Start) >= time.Minute {
		out, err := tw.Create(ctx, tx, timecheck.Entry{UserID: uid, RefType: j.RefType, RefID: j.TaskID, Description: j.Desc, StartedAt: j.Start, EndedAt: &end},
			timecheck.Opts{Mode: timecheck.Strict, ActorID: uid, StopRunning: !j.Picked})
		if err != nil {
			return "", err
		}
		out.Stopped = append(all.Stopped, out.Stopped...)
		all = out
		res.start, res.end, res.Minutes = out.StartedAt, *out.EndedAt, out.Minutes
		if later != nil {
			note = tr(j.Lang, "Hier gebucht bis %s – danach lief deine Zeit an einem anderen Vorgang.", clockOrDay(end, now))
		}
	} else {
		note = tr(j.Lang, "Hier ist keine Zeit gebucht – deine Zeit an einem anderen Vorgang lief schon seit %s.", clockOrDay(end, now))
		if len(j.Colleagues) > 0 {
			note += " " + tr(j.Lang, "Auch für die anderen ist keine Zeit gebucht.")
		}
	}
	// Die andere Zeit endete beim Beginn, diese hier aber schon vor einer Weile: den Rest nennen, nie still weglassen
	if later == nil && len(all.Stopped) > 0 && all.Stopped[len(all.Stopped)-1].EndedAt.Before(end) && now.Sub(end) >= 2*time.Minute {
		note = tr(j.Lang, "Die Zeit danach (%s–%s) ist nicht gebucht – bitte in den Zeitbuchungen nachtragen.", clockOrDay(end, now), clockOrDay(now, now))
	}
	h.timeTitles(ctx, &all)
	res.Note = joinText(timeNote(j.Lang, all), note)
	return all.ID, nil
}

// runningElsewhereTx: Beginn der jüngsten laufenden Uhr und der laufenden Terminal-Arbeit der Person. Aufgerufen, wenn
// an diesem Auftrag nichts läuft; die Person ist gesperrt.
func runningElsewhereTx(ctx context.Context, tx pgx.Tx, userID string) (clock, work *time.Time, err error) {
	err = tx.QueryRow(ctx, `SELECT (SELECT MAX(started_at) FROM time_entries WHERE user_id = $1::uuid AND ended_at IS NULL),
		(SELECT MAX(started_at) FROM work_sessions WHERE user_id = $1::uuid AND ended_at IS NULL)`, userID).Scan(&clock, &work)
	return clock, work, err
}

// joinText verbindet zwei Sätze; leere fallen weg.
func joinText(a, b string) string { return strings.TrimSpace(a + " " + b) }

// maintProgress: Stand der Checkliste beim Unterbrechen.
type maintProgress struct {
	StationID, StationName  string
	StationNo, StationCount int
	Filled, Total           int
}

// text: „ bei Station 3 von 5 – 14 von 32 Punkten“ (ohne Namen der Station – der Verlauf ist weiter sichtbar als
// eine Anlage im Bau).
func (p maintProgress) text() string {
	s := ""
	if p.StationNo > 0 {
		s = fmt.Sprintf(" bei Station %d von %d", p.StationNo, p.StationCount)
	}
	return s + fmt.Sprintf(" – %d von %d Punkten", p.Filled, p.Total)
}

// maintProgressTx liest Fortschritt und Station. want = gewählte Station; leer = Station des letzten Punkts der Person.
func maintProgressTx(ctx context.Context, tx pgx.Tx, taskID, userID, want string) (maintProgress, error) {
	var p maintProgress
	rows, err := tx.Query(ctx, `SELECT COALESCE(station_infra_id::text, ''), COALESCE(MAX(station_name), ''), COUNT(*)::int,
			COUNT(*) FILTER (WHERE done OR value <> '')::int, MAX(updated_at) FILTER (WHERE updated_by = $2::uuid AND (done OR value <> ''))
		FROM maintenance_task_steps WHERE task_id = $1::uuid GROUP BY station_infra_id ORDER BY MIN(sort_order), station_infra_id`, taskID, userID)
	if err != nil {
		return p, err
	}
	defer rows.Close()
	var newest time.Time
	for rows.Next() {
		var id, name string
		var total, filled int
		var at *time.Time
		if err := rows.Scan(&id, &name, &total, &filled, &at); err != nil {
			return p, err
		}
		p.Total += total
		p.Filled += filled
		if id == "" {
			continue
		}
		p.StationCount++
		if want != "" && strings.EqualFold(id, want) || want == "" && at != nil && at.After(newest) {
			p.StationID, p.StationName, p.StationNo = id, name, p.StationCount
			if at != nil {
				newest = *at
			}
		}
	}
	return p, rows.Err()
}

// terminalPlace: Name des Terminals zum Token einer Anfrage; "" ohne Terminal.
func (h *Handler) terminalPlace(r *http.Request) string {
	c := h.boardCompleteClaims(r)
	term, _ := c["tt"].(string)
	if term == "" || h.db == nil {
		return ""
	}
	var first, last, uname string
	_ = h.db.QueryRow(r.Context(), `SELECT first_name, last_name, username FROM users WHERE id = $1::uuid`, term).Scan(&first, &last, &uname)
	return displayUserName(first, last, uname)
}

// terminalTokenUsed: das Einmal-Token eines Terminals gilt nach dem Unterbrechen nicht mehr.
func (h *Handler) terminalTokenUsed(r *http.Request, k completionKind, id string) {
	c := h.boardCompleteClaims(r)
	if tv, _ := c["tv"].(string); tv == "" {
		return
	}
	if jti, _ := c["jti"].(string); jti != "" {
		_, _ = h.db.Exec(context.WithoutCancel(r.Context()), `DELETE FROM app_settings WHERE key = $1 AND value = $2`, vorgTokenKey(k.Type, id), jti)
	}
}
