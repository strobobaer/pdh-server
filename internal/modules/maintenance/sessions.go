// Abschnitte einer Wartung: wer wann daran gearbeitet hat (Tabelle maintenance_task_sessions, Migration 750).
// Der erste gespeicherte Punkt öffnet den Abschnitt der Person (SaveStepTx), „Unterbrechen“, „Fertig“ und der
// Lauf nach 2 Stunden ohne Punkt schließen ihn (internal/web/maint_pause.go, maint_session_job.go). Die Zeit
// bucht allein internal/core/timecheck; hier steht nur der Verweis auf die Buchung.
//
// Sperrreihenfolge wie überall: Auftrag (LockTask) → Person (timecheck.Lock) → Zeilen.
package maintenance

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

// Ende eines Abschnitts (end_kind).
const (
	EndPaused        = "paused"          // „Unterbrechen“
	EndFinished      = "finished"        // „Fertig“ der Person selbst
	EndAuto          = "auto"            // vergessen: nach 2 Stunden ohne Punkt geschlossen
	EndClosedByOther = "closed_by_other" // eine andere Person hat den Auftrag abgeschlossen
)

// SessionNoteMax: längste Übergabe-Notiz (Zeichen).
const SessionNoteMax = 500

// openedMax: Ein älteres Öffnen des Assistenten zählt nicht als Beginn (Fenster über Nacht offen).
const openedMax = 12 * time.Hour

// ErrSessionClosed: Der Abschnitt ist schon beendet (zweites Gerät, Lauf nach 2 Stunden).
var ErrSessionClosed = errors.New("Der Abschnitt ist schon beendet.")

// ErrOthersWorking: Der Abschluss soll keine Abschnitte anderer mit schließen (CompleteTaskInput.RefuseOthers), und
// jemand arbeitet noch daran.
var ErrOthersWorking = errors.New("An diesem Auftrag arbeitet noch jemand – bitte über „Fertigstellen“ abschließen.")

// runningFor: Eine laufende Uhr oder Terminal-Arbeit, die länger offen ist, gilt als vergessen (timecheck.StaleAfter).
const runningFor = "18 hours"

// RunningCond: SQL-Bedingung „an diesem Auftrag läuft eine Uhr oder Arbeit am Terminal“. task und user sind Spalten
// oder Parameter vom Typ uuid; user leer = irgendeine Person.
func RunningCond(task, user string) string {
	who := func(alias string) string {
		if user == "" {
			return ""
		}
		return " AND " + alias + ".user_id = " + user
	}
	return `(EXISTS (SELECT 1 FROM time_entries rt WHERE rt.ref_type::text = 'maintenance' AND rt.ref_id = ` + task + ` AND rt.ended_at IS NULL
			AND rt.started_at > now() - interval '` + runningFor + `'` + who("rt") + `)
		OR EXISTS (SELECT 1 FROM work_sessions rw WHERE rw.ref_type = 'maintenance' AND rw.ref_id = ` + task + ` AND rw.ended_at IS NULL
			AND rw.started_at > now() - interval '` + runningFor + `'` + who("rw") + `))`
}

// PausedCond: SQL-Bedingung „der Auftrag ist unterbrochen“, gleichbedeutend mit PauseInfo.Paused. t = Alias der
// Tabelle maintenance_tasks.
func PausedCond(t string) string {
	return `(` + t + `.status::text = 'pending'
		AND COALESCE((SELECT pl.end_kind IN ('` + EndPaused + `', '` + EndAuto + `') FROM maintenance_task_sessions pl
			WHERE pl.task_id = ` + t + `.id AND pl.ended_at IS NOT NULL ORDER BY pl.ended_at DESC, pl.id DESC LIMIT 1), false)
		AND NOT EXISTS (SELECT 1 FROM maintenance_task_sessions po WHERE po.task_id = ` + t + `.id AND po.ended_at IS NULL)
		AND NOT ` + RunningCond(t+".id", "") + `)`
}

// RunningTx: läuft am Auftrag eine Uhr oder Terminal-Arbeit (userID leer = irgendeiner Person)?
func RunningTx(ctx context.Context, tx pgx.Tx, taskID, userID string) (yes bool, err error) {
	q, args := RunningCond("$1::uuid", ""), []any{taskID}
	if userID != "" {
		q, args = RunningCond("$1::uuid", "$2::uuid"), append(args, userID)
	}
	err = tx.QueryRow(ctx, `SELECT `+q, args...).Scan(&yes)
	return yes, err
}

// OthersOpenTx: hat außer userID noch jemand einen offenen Abschnitt am Auftrag? Der Aufrufer hält LockTask.
func OthersOpenTx(ctx context.Context, tx pgx.Tx, taskID, userID string) (yes bool, err error) {
	err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM maintenance_task_sessions
		WHERE task_id = $1::uuid AND user_id::text <> $2::text AND ended_at IS NULL)`, taskID, userID).Scan(&yes)
	return yes, err
}

// PauseLaterTx: Der letzte Abschnitt ist unterbrochen, es läuft aber noch die Uhr oder Terminal-Arbeit einer anderen
// Person. Der Auftrag bleibt, wie er ist, und geht auf „wartet“, sobald dort nichts mehr läuft (Lauf in
// internal/web/maint_session_job.go). Jeder Statuswechsel und jeder neue Abschnitt hebt das auf.
func PauseLaterTx(ctx context.Context, tx pgx.Tx, taskID string) error {
	_, err := tx.Exec(ctx, `UPDATE maintenance_tasks SET pause_due = true WHERE id = $1::uuid AND status IN ('open', 'in_progress')`, taskID)
	return err
}

// Session: ein Abschnitt. UserName nur bei Sessions und PauseInfos.
type Session struct {
	ID, TaskID, UserID, UserName         string
	StartedAt, LastStepAt                time.Time
	EndedAt                              *time.Time
	EndKind, StationInfraID, StationName string
	Note, OriginVia, TimeEntryID         string
}

const sessionCols = `s.id::text, s.task_id::text, s.user_id::text, s.started_at, s.last_step_at, s.ended_at, COALESCE(s.end_kind, ''),
	COALESCE(s.station_infra_id::text, ''), s.station_name, s.note, s.origin_via, COALESCE(s.time_entry_id::text, '')`

func (s *Session) dest() []any {
	return []any{&s.ID, &s.TaskID, &s.UserID, &s.StartedAt, &s.LastStepAt, &s.EndedAt, &s.EndKind,
		&s.StationInfraID, &s.StationName, &s.Note, &s.OriginVia, &s.TimeEntryID}
}

// SessionStart: Beginn eines neuen Abschnitts – das Öffnen des Assistenten; ohne Angabe, älter als 12 Stunden oder
// in der Zukunft gilt jetzt.
func SessionStart(opened *time.Time, now time.Time) time.Time {
	if opened == nil || opened.After(now) || now.Sub(*opened) > openedMax {
		return now
	}
	return *opened
}

// TouchSessionTx: offenen Abschnitt der Person anlegen oder last_step_at fortschreiben. opened = neu angelegt;
// startedAt gilt nur beim Anlegen und liegt nie vor dem Ende ihres letzten Abschnitts an diesem Auftrag.
// Der Aufrufer hält LockTask.
func TouchSessionTx(ctx context.Context, tx pgx.Tx, taskID, userID, via string, startedAt, now time.Time) (s *Session, opened bool, err error) {
	s = &Session{}
	err = tx.QueryRow(ctx, `UPDATE maintenance_task_sessions s SET last_step_at = GREATEST(s.last_step_at, $3)
		WHERE s.task_id = $1::uuid AND s.user_id = $2::uuid AND s.ended_at IS NULL RETURNING `+sessionCols, taskID, userID, now).Scan(s.dest()...)
	if err == nil {
		return s, false, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, false, err
	}
	if via == "" {
		via = "pdh"
	}
	err = tx.QueryRow(ctx, `INSERT INTO maintenance_task_sessions AS s (task_id, user_id, started_at, last_step_at, origin_via)
		VALUES ($1::uuid, $2::uuid, LEAST($4, GREATEST($3, COALESCE((SELECT MAX(p.ended_at) FROM maintenance_task_sessions p
			WHERE p.task_id = $1::uuid AND p.user_id = $2::uuid), $3))), $4, $5) RETURNING `+sessionCols,
		taskID, userID, startedAt, now, via).Scan(s.dest()...)
	if err != nil {
		return nil, false, err
	}
	return s, true, nil
}

// OpenSessionTx: der offene Abschnitt der Person am Auftrag, gesperrt; nil = keiner.
func OpenSessionTx(ctx context.Context, tx pgx.Tx, taskID, userID string) (*Session, error) {
	s := &Session{}
	err := tx.QueryRow(ctx, `SELECT `+sessionCols+` FROM maintenance_task_sessions s
		WHERE s.task_id = $1::uuid AND s.user_id = $2::uuid AND s.ended_at IS NULL FOR UPDATE`, taskID, userID).Scan(s.dest()...)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return s, nil
}

// OpenSessionsTx: alle offenen Abschnitte des Auftrags, gesperrt, nach Person sortiert (Reihenfolge der
// Personensperren).
func OpenSessionsTx(ctx context.Context, tx pgx.Tx, taskID string) ([]*Session, error) {
	rows, err := tx.Query(ctx, `SELECT `+sessionCols+` FROM maintenance_task_sessions s
		WHERE s.task_id = $1::uuid AND s.ended_at IS NULL ORDER BY s.user_id::text FOR UPDATE`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Session
	for rows.Next() {
		s := &Session{}
		if err := rows.Scan(s.dest()...); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// SessionEnd: womit ein Abschnitt endet.
type SessionEnd struct {
	Kind, StationInfraID, StationName, Note, TimeEntryID string
	At                                                   time.Time
}

// EndSessionTx beendet einen offenen Abschnitt – genau einmal (sonst ErrSessionClosed).
func EndSessionTx(ctx context.Context, tx pgx.Tx, id string, e SessionEnd) error {
	if utf8.RuneCountInString(e.Note) > SessionNoteMax {
		return inputErr("Die Notiz darf höchstens 500 Zeichen haben")
	}
	tag, err := tx.Exec(ctx, `UPDATE maintenance_task_sessions SET ended_at = GREATEST($2, started_at), end_kind = $3,
			station_infra_id = NULLIF($4, '')::uuid, station_name = $5, note = $6, time_entry_id = NULLIF($7, '')::uuid
		WHERE id = $1::uuid AND ended_at IS NULL`, id, e.At, e.Kind, e.StationInfraID, e.StationName, strings.TrimSpace(e.Note), e.TimeEntryID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrSessionClosed
	}
	return nil
}

// LastEndedSession: der zuletzt beendete Abschnitt der Person am Auftrag; nil = keiner.
func LastEndedSession(ctx context.Context, tx pgx.Tx, taskID, userID string) (*Session, error) {
	s := &Session{}
	err := tx.QueryRow(ctx, `SELECT `+sessionCols+` FROM maintenance_task_sessions s
		WHERE s.task_id = $1::uuid AND s.user_id = $2::uuid AND s.ended_at IS NOT NULL ORDER BY s.ended_at DESC, s.id DESC LIMIT 1`, taskID, userID).Scan(s.dest()...)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return s, nil
}

// Sessions: alle Abschnitte des Auftrags mit Namen, neueste zuerst.
func (r *Repository) Sessions(ctx context.Context, taskID string) ([]*Session, error) {
	rows, err := r.db.Query(ctx, `SELECT `+sessionCols+`, COALESCE(NULLIF(TRIM(u.first_name || ' ' || u.last_name), ''), u.username)
		FROM maintenance_task_sessions s JOIN users u ON u.id = s.user_id
		WHERE s.task_id = $1::uuid ORDER BY s.started_at DESC, s.id DESC`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Session
	for rows.Next() {
		s := &Session{}
		if err := rows.Scan(append(s.dest(), &s.UserName)...); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// PauseInfo: Stand eines Auftrags für Listen, Board, Leitstand und Terminal.
type PauseInfo struct {
	Paused, Auto            bool // „unterbrochen“ bzw. „unterbrochen (automatisch)“
	By, ByID                string
	StationID, StationName  string
	Note                    string // Übergabe; bleibt auch nach einem von selbst geschlossenen Abschnitt ohne Notiz
	NoteBy                  string // wer sie geschrieben hat, wenn nicht By
	At                      time.Time
	StationNo, StationCount int
	Filled, Total           int
	Working                 []Session // offene Abschnitte: wer arbeitet gerade
}

// HasStation: Die Station der Unterbrechung ist bekannt („Station 3/5“).
func (p PauseInfo) HasStation() bool { return p.StationNo > 0 && p.StationCount > 0 }

// PauseInfos: je Auftrag der Stand (eine Abfrage je Liste, nicht je Karte).
// Paused = Status „wartet“ UND kein offener Abschnitt UND der letzte beendete Abschnitt war unterbrochen oder von
// selbst geschlossen UND keine Uhr oder Terminal-Arbeit läuft daran. Aufträge ohne Abschnitt fehlen in der Antwort.
func (r *Repository) PauseInfos(ctx context.Context, taskIDs []string) (map[string]PauseInfo, error) {
	out := map[string]PauseInfo{}
	if len(taskIDs) == 0 {
		return out, nil
	}
	rows, err := r.db.Query(ctx, `SELECT `+sessionCols+`, COALESCE(NULLIF(TRIM(u.first_name || ' ' || u.last_name), ''), u.username), t.status::text, `+RunningCond("s.task_id", "")+`
		FROM maintenance_task_sessions s JOIN maintenance_tasks t ON t.id = s.task_id JOIN users u ON u.id = s.user_id
		WHERE s.task_id = ANY($1::uuid[]) AND (s.ended_at IS NULL OR s.id = (SELECT l.id FROM maintenance_task_sessions l
			WHERE l.task_id = s.task_id AND l.ended_at IS NOT NULL ORDER BY l.ended_at DESC, l.id DESC LIMIT 1))
		ORDER BY s.task_id, s.started_at, s.id`, taskIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var s Session
		var status string
		var running bool
		if err := rows.Scan(append(s.dest(), &s.UserName, &status, &running)...); err != nil {
			return nil, err
		}
		p, seen := out[s.TaskID]
		if !seen {
			ids = append(ids, s.TaskID)
		}
		if s.EndedAt == nil {
			p.Working = append(p.Working, s)
		} else {
			p.Paused = status == string(TaskPending) && !running && (s.EndKind == EndPaused || s.EndKind == EndAuto)
			p.Auto = s.EndKind == EndAuto
			p.By, p.ByID, p.At, p.Note = s.UserName, s.UserID, *s.EndedAt, s.Note
			p.StationID, p.StationName = s.StationInfraID, s.StationName
		}
		out[s.TaskID] = p
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	if len(ids) == 0 {
		return out, nil
	}
	if err := r.keptNotes(ctx, ids, out); err != nil {
		return nil, err
	}
	sums, err := r.StepSummaries(ctx, ids)
	if err != nil {
		return nil, err
	}
	stations, err := r.stationOrder(ctx, ids)
	if err != nil {
		return nil, err
	}
	for id, p := range out {
		if len(p.Working) > 0 {
			p.Paused = false
		}
		p.Filled, p.Total = sums[id].Filled, sums[id].Total
		p.StationCount = len(stations[id])
		for i, st := range stations[id] {
			if p.StationID != "" && st == p.StationID {
				p.StationNo = i + 1
			}
		}
		out[id] = p
	}
	return out, nil
}

// keptNotes: Endete der letzte Abschnitt von selbst und ohne Notiz, gilt die Übergabe davor weiter – niemand hat
// inzwischen selbst unterbrochen.
func (r *Repository) keptNotes(ctx context.Context, ids []string, out map[string]PauseInfo) error {
	var auto []string
	for _, id := range ids {
		if p := out[id]; p.Auto && p.Note == "" {
			auto = append(auto, id)
		}
	}
	if len(auto) == 0 {
		return nil
	}
	rows, err := r.db.Query(ctx, `SELECT DISTINCT ON (s.task_id) s.task_id::text, s.note, s.user_id::text, COALESCE(NULLIF(TRIM(u.first_name || ' ' || u.last_name), ''), u.username)
		FROM maintenance_task_sessions s JOIN users u ON u.id = s.user_id
		WHERE s.task_id = ANY($1::uuid[]) AND s.ended_at IS NOT NULL AND s.end_kind <> 'auto'
		ORDER BY s.task_id, s.ended_at DESC, s.id DESC`, auto)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, note, uid, name string
		if err := rows.Scan(&id, &note, &uid, &name); err != nil {
			return err
		}
		if p := out[id]; note != "" {
			if p.Note = note; uid != p.ByID {
				p.NoteBy = name
			}
			out[id] = p
		}
	}
	return rows.Err()
}

// stationOrder: Anlagen der Stationen je Auftrag in der Reihenfolge des Rundgangs (gespeicherte Punkte).
func (r *Repository) stationOrder(ctx context.Context, taskIDs []string) (map[string][]string, error) {
	rows, err := r.db.Query(ctx, `SELECT task_id::text, station_infra_id::text FROM maintenance_task_steps
		WHERE task_id = ANY($1::uuid[]) AND station_infra_id IS NOT NULL GROUP BY task_id, station_infra_id ORDER BY task_id, MIN(sort_order), station_infra_id`, taskIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var t, s string
		if err := rows.Scan(&t, &s); err != nil {
			return nil, err
		}
		out[t] = append(out[t], s)
	}
	return out, rows.Err()
}

// sessionStepTx: Folge eines gespeicherten Punkts – der Abschnitt der Person beginnt oder läuft weiter, und ein
// offener oder wartender Auftrag geht auf „in Arbeit“ (wer erfasst, arbeitet). Nur für offene Aufträge: Das
// Nachtragen an einem erledigten Auftrag ist keine neue Arbeit. Der Aufrufer hält LockTask und die Auftragszeile.
// same: Der Punkt stand schon genau so da (Wiederholung, z. B. aus der Warteschlange der App) – das setzt nur einen
// offenen Abschnitt fort, beginnt keinen neuen und ändert den Status nicht.
func sessionStepTx(ctx context.Context, tx pgx.Tx, in StepSave, now time.Time, same bool) error {
	if in.Via == "" || in.UserID == "" { // ohne Herkunft (KI-Zugang, ältere Wege): kein Abschnitt
		return nil
	}
	var status string
	if err := tx.QueryRow(ctx, `SELECT status::text FROM maintenance_tasks WHERE id = $1::uuid`, in.TaskID).Scan(&status); err != nil {
		return err
	}
	switch TaskStatus(status) {
	case TaskOpen, TaskPending, TaskInProgress:
	default:
		return nil
	}
	if same {
		_, err := tx.Exec(ctx, `UPDATE maintenance_task_sessions SET last_step_at = GREATEST(last_step_at, $3)
			WHERE task_id = $1::uuid AND user_id = $2::uuid AND ended_at IS NULL`, in.TaskID, in.UserID, now)
		return err
	}
	_, opened, err := TouchSessionTx(ctx, tx, in.TaskID, in.UserID, in.Via, SessionStart(in.OpenedAt, now), now)
	if err != nil {
		return err
	}
	if opened { // es geht weiter: Die frühere Unterbrechung zieht den Auftrag nicht mehr auf „wartet“
		if _, err := tx.Exec(ctx, `UPDATE maintenance_tasks SET pause_due = false WHERE id = $1::uuid AND pause_due`, in.TaskID); err != nil {
			return err
		}
	}
	if TaskStatus(status) == TaskInProgress {
		return nil
	}
	if _, err := tx.Exec(ctx, `UPDATE maintenance_tasks SET status = 'in_progress', started_at = COALESCE(started_at, NOW()), updated_at = NOW()
		WHERE id = $1::uuid AND status IN ('open','pending')`, in.TaskID); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO record_history (ref_type, ref_id, action, field_name, old_value, new_value, message, created_by)
		VALUES ('maintenance_task', $1::uuid, 'status', 'status', $2, 'in_progress', 'In Arbeit: Punkt der Checkliste erfasst', $3::uuid)`, in.TaskID, status, in.UserID)
	return err
}
