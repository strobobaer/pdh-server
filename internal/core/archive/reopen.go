package archive

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Zurückholen aus dem Archiv (0.82.102). Zwei Wege (Entscheidung 10 des Entwurfs):
//
//   - ModeKeep „Erledigt lassen, nur nachbearbeiten“: Status und Abschlusszeit bleiben,
//     nur der Schreibschutz fällt (archived_at, archived_by leer). Der Status ändert sich
//     nicht – der Auslöser pdh_reopen_unarchive (Migration 108) greift also nicht.
//   - ModeOpen „Wieder öffnen“: offener Status der Art (OpenStatuses), Abschlusszeit leer;
//     Wartung zusätzlich reopened = true (der erneute Abschluss plant nicht neu,
//     maintenance.ScheduleNext); Rüstzeit und Stillstand „laufen wieder“ (Ende leer) – nur,
//     wenn an der Anlage kein Eintrag gleicher Art läuft (ErrRunning).
//
// In beiden Fällen gilt unarchived_at = Zeitpunkt des Zurückholens: die Frist bis zum
// erneuten Archivieren zählt ab dann mit voller Tagezahl (Due, Entscheidung 11). Ein
// Verlaufseintrag „Aus dem Archiv zurückgeholt: <Grund>“ hält alten und neuen Status fest;
// beim Weg „nur nachbearbeiten“ ohne Status-Paar, nur als Text „Aus dem Archiv
// zurückgeholt (nur nachbearbeiten): <Grund>“ (der Status ändert sich ja nicht).
// Rechte prüft das Paket nicht (internal/web/record_reopen.go).

// Wege beim Zurückholen.
const (
	ModeKeep = "keep" // „Erledigt lassen, nur nachbearbeiten“
	ModeOpen = "open" // „Wieder öffnen“
)

const (
	// MaxReasonLen: höchstens so viele Zeichen hat der Grund.
	MaxReasonLen = 1000
	// HistoryReopenAction: record_history.action des Zurückholens (Feld "status").
	HistoryReopenAction = "unarchive"
	// HistoryReopenPrefix: Verlaufstext vor dem Grund.
	HistoryReopenPrefix = "Aus dem Archiv zurückgeholt: "
	// HistoryKeepPrefix: Verlaufstext vor dem Grund beim Weg „nur nachbearbeiten“.
	HistoryKeepPrefix = "Aus dem Archiv zurückgeholt (nur nachbearbeiten): "
	// StatusRunning: Rüstzeit und Stillstand „laufen wieder“.
	StatusRunning = "running"
)

// Fehler des Zurückholens (Texte deutsch, die Oberfläche übersetzt sie).
var (
	ErrNotFound       = errors.New("Vorgang nicht gefunden.")
	ErrNotArchived    = errors.New("Der Vorgang ist nicht archiviert.")
	ErrReasonRequired = errors.New("Bitte einen Grund angeben.")
	ErrReasonTooLong  = errors.New("Der Grund darf höchstens 1000 Zeichen lang sein.")
	ErrStatusNotOpen  = errors.New("Dieser Status ist kein offener Status der Art.")
	ErrBadMode        = errors.New("Unbekannter Weg beim Zurückholen.")
	ErrRunning        = errors.New("An der Anlage läuft schon ein Eintrag dieser Art.")
)

// OpenStatuses: offene Status je Art für „Wieder öffnen“ (der erste ist die Vorgabe).
// Wartung nur „open“ (Festlegung 4 des Plans); Rüstzeit und Stillstand „laufen wieder“.
var OpenStatuses = map[string][]string{
	"ticket":           {"open", "in_progress", "pending"},
	"fault":            {"detected", "analyzing", "in_progress", "pending"},
	"task":             {"open", "in_progress", "pending"},
	"maintenance_task": {"open"},
	"setup":            {StatusRunning},
	"downtime":         {StatusRunning},
}

// ReopenInput: was beim Zurückholen gewählt wurde. Status nur bei ModeOpen (leer = Vorgabe);
// Now leer = jetzt.
type ReopenInput struct {
	Kind, ID, Mode, Status, Reason, UserID string
	Now                                    time.Time
}

// ReopenResult: Status vor und nach dem Zurückholen (Stillstand: running/done).
type ReopenResult struct{ OldStatus, NewStatus string }

// statusSQL: jetziger Status je Art (Stillstand hat keinen: Ende leer = running).
func statusSQL(kind string) string {
	switch kind {
	case "downtime":
		return `CASE WHEN ended_at IS NULL THEN 'running' ELSE 'done' END`
	default:
		return `status::text`
	}
}

// ValidateReopen prüft Weg, Grund und Status ohne Datenbank; Ergebnis: der zu setzende
// Status bei ModeOpen ("" bei ModeKeep) und der bereinigte Grund.
func ValidateReopen(in ReopenInput) (status, reason string, err error) {
	if _, err := kindOf(in.Kind); err != nil {
		return "", "", err
	}
	reason = strings.TrimSpace(in.Reason)
	switch {
	case reason == "":
		return "", "", ErrReasonRequired
	case utf8.RuneCountInString(reason) > MaxReasonLen:
		return "", "", ErrReasonTooLong
	}
	switch in.Mode {
	case ModeKeep:
		return "", reason, nil
	case ModeOpen:
		open := OpenStatuses[in.Kind]
		status = in.Status
		if status == "" || ((in.Kind == "setup" || in.Kind == "downtime") && status == StatusRunning) {
			status = open[0]
		}
		if !slices.Contains(open, status) {
			return "", "", ErrStatusNotOpen
		}
		return status, reason, nil
	}
	return "", "", ErrBadMode
}

// RunningConflict: läuft an der Anlage des Eintrags schon ein anderer Eintrag gleicher
// Art (Rüstzeit: gleiche kind, Stillstand: irgendeiner)? Nur für setup und downtime.
func RunningConflict(ctx context.Context, q Querier, kind, id string) (bool, error) {
	var sql string
	switch kind {
	case "setup":
		sql = `SELECT EXISTS (SELECT 1 FROM setup_times o JOIN setup_times s ON s.id = $1::uuid
			WHERE o.infrastructure_id = s.infrastructure_id AND o.kind = s.kind AND o.status = 'running' AND o.id <> s.id)`
	case "downtime":
		sql = `SELECT EXISTS (SELECT 1 FROM downtimes o JOIN downtimes s ON s.id = $1::uuid
			WHERE o.infrastructure_id = s.infrastructure_id AND o.ended_at IS NULL AND o.archived_at IS NULL AND o.id <> s.id)`
	default:
		return false, nil
	}
	var busy bool
	err := q.QueryRow(ctx, sql, id).Scan(&busy)
	return busy, err
}

// Reopen holt den Eintrag in tx aus dem Archiv (siehe oben). Der Aufrufer bestätigt tx;
// bei einem Fehler bleibt der Eintrag archiviert (tx zurückrollen).
func Reopen(ctx context.Context, tx pgx.Tx, in ReopenInput) (ReopenResult, error) {
	status, reason, err := ValidateReopen(in)
	if err != nil {
		return ReopenResult{}, err
	}
	k := Kinds[in.Kind]
	now := in.Now
	if now.IsZero() {
		now = time.Now()
	}
	var res ReopenResult
	var archived bool
	err = tx.QueryRow(ctx, `SELECT `+statusSQL(in.Kind)+`, archived_at IS NOT NULL FROM `+k.Table+` WHERE id = $1::uuid FOR UPDATE`, in.ID).
		Scan(&res.OldStatus, &archived)
	if errors.Is(err, pgx.ErrNoRows) {
		return ReopenResult{}, ErrNotFound
	}
	if err != nil {
		return ReopenResult{}, err
	}
	if !archived {
		return ReopenResult{}, ErrNotArchived
	}
	res.NewStatus = res.OldStatus

	// Schreibschutz aufheben, Frist neu ab jetzt. „Nur nachbearbeiten“ lässt updated_at
	// stehen: Ersatz-Abschlusszeiten (COALESCE(resolved_at, updated_at), übersprungene
	// Wartung) und die 90-Tage-Frist der Material-Rückgabe hängen daran. Kein Auslöser der
	// sechs Tabellen setzt updated_at von selbst (geprüft 02.12.2026).
	set := `archived_at = NULL, archived_by = NULL, unarchived_at = $2`
	args := []any{in.ID, now}
	if in.Mode == ModeOpen {
		if in.Kind != "downtime" { // downtimes hat kein updated_at
			set += `, updated_at = $2`
		}
		if busy, err := RunningConflict(ctx, tx, in.Kind, in.ID); err != nil {
			return ReopenResult{}, err
		} else if busy {
			return ReopenResult{}, ErrRunning
		}
		switch in.Kind {
		case "ticket":
			set += `, status = $3::ticket_status, resolved_at = NULL`
		case "fault":
			set += `, status = $3::fault_status, resolved_at = NULL`
		case "task":
			set += `, status = $3, resolved_at = NULL`
		case "maintenance_task":
			set += `, status = $3::maintenance_status, completed_at = NULL, reopened = true`
		case "setup":
			set += `, status = $3, ended_at = NULL, updated_by = NULLIF($4, '')::uuid`
			args = append(args, status, in.UserID)
		case "downtime":
			set += `, ended_at = NULL, ended_by = NULL`
		}
		if in.Kind != "setup" && in.Kind != "downtime" {
			args = append(args, status)
		}
		res.NewStatus = status
	}
	if in.Kind == "ticket" { // nOK-Bauteil (Migration 493): wer wieder öffnet
		if _, err := tx.Exec(ctx, `SELECT set_config('pdh.nok_actor', $1, true)`, in.UserID); err != nil {
			return ReopenResult{}, err
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE `+k.Table+` SET `+set+` WHERE id = $1::uuid`, args...); err != nil {
		var pe *pgconn.PgError
		if errors.As(err, &pe) && pe.Code == "23505" { // gleichzeitig angefangen (uq_setup_times_running, uq_downtimes_running)
			return ReopenResult{}, ErrRunning
		}
		return ReopenResult{}, err
	}
	field, oldV, newV, msg := any("status"), any(res.OldStatus), any(res.NewStatus), HistoryReopenPrefix+reason
	if in.Mode == ModeKeep { // Status bleibt: kein Paar „erledigt → erledigt“ im Verlauf
		field, oldV, newV, msg = nil, nil, nil, HistoryKeepPrefix+reason
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO record_history (ref_type, ref_id, action, field_name, old_value, new_value, message, created_by, created_at)
		VALUES ($1, $2::uuid, 'unarchive', $3::text, $4::text, $5::text, $6, NULLIF($7, '')::uuid, $8)`,
		k.HistoryRef, in.ID, field, oldV, newV, msg, in.UserID, now); err != nil {
		return ReopenResult{}, err
	}
	return res, nil
}
