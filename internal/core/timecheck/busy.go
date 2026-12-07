package timecheck

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"pdh/pkg/database"
)

type busyKind int

const (
	busyEntry    busyKind = iota // abgeschlossene Zeitbuchung
	busyRunning                  // laufende Zeitbuchung
	busyTerminal                 // laufende Arbeit am Terminal (jünger als StaleAfter)
)

// farFuture: Ende einer laufenden Belegung.
var farFuture = time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)

// busyIv: eine belegte Strecke [Start, End); laufend = End bei farFuture.
type busyIv struct {
	Start, End time.Time
	Kind       busyKind
}

const (
	msgEndBeforeStart = "Das Ende liegt vor dem Beginn."
	msgFuture         = "Beginn und Ende dürfen höchstens 5 Minuten in der Zukunft liegen."
	futureTolerance   = 5 * time.Minute
	msgNoGap          = "Keine freie Lücke – im gewünschten Zeitraum ist schon alles gebucht."
)

// validate: dieselben Regeln wie der Auslöser (Ende vor Beginn, Zukunft).
func validate(s time.Time, e *time.Time, now time.Time) error {
	if e != nil && e.Before(s) {
		return &database.Refusal{Msg: msgEndBeforeStart}
	}
	limit := now.Add(futureTolerance)
	if s.After(limit) || (e != nil && e.After(limit)) {
		return &database.Refusal{Msg: msgFuture}
	}
	return nil
}

// Validate prüft eine Eingabe mit denselben Regeln wie der Auslöser (Ende vor Beginn, mehr als 5 Minuten
// Zukunft) – für Wege, die vor dem Schreiben schon antworten (z. B. „die Zeit läuft schon“).
func Validate(s time.Time, e *time.Time) error { return validate(s, e, time.Now()) }

// readBusy liest die belegten Strecken der Person im Bereich [s, e) (e nil = offen) genau wie der
// Auslöser pdh_time_hard_rules: eigene Zeile ausgenommen, leere und negative Zeilen ausgenommen,
// Terminal-Arbeit nur jünger als StaleAfter. Mit skipRunning (Create mit StopRunning) zählen die
// laufenden Zeitbuchungen nicht – StopRunning beendet sie vorher; die Terminal-Arbeit bleibt.
// Abgeschlossene und laufende Zeiten zuerst (nach
// Beginn), danach die Terminal-Arbeit.
func readBusy(ctx context.Context, q Querier, userID, excludeID string, s time.Time, e *time.Time, skipRunning bool) ([]busyIv, error) {
	var out []busyIv
	rows, err := q.Query(ctx, `SELECT t.started_at, t.ended_at FROM time_entries t
		WHERE t.user_id = $1::uuid AND t.id IS DISTINCT FROM NULLIF($2::text, '')::uuid
		  AND t.started_at < COALESCE($4::timestamptz, 'infinity') AND COALESCE(t.ended_at, 'infinity') > $3::timestamptz
		  AND COALESCE(t.ended_at, 'infinity') > t.started_at
		  AND ($5::boolean IS NOT TRUE OR t.ended_at IS NOT NULL)
		ORDER BY t.started_at`, userID, excludeID, s, e, skipRunning)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var st time.Time
		var en *time.Time
		if err := rows.Scan(&st, &en); err != nil {
			rows.Close()
			return nil, err
		}
		iv := busyIv{Start: st, End: farFuture, Kind: busyRunning}
		if en != nil {
			iv.End, iv.Kind = *en, busyEntry
		}
		out = append(out, iv)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	wrows, err := q.Query(ctx, `SELECT w.started_at FROM work_sessions w
		WHERE w.user_id = $1::uuid AND w.ended_at IS NULL
		  AND w.started_at > clock_timestamp() - make_interval(secs => $2::float8)
		  AND w.started_at < COALESCE($3::timestamptz, 'infinity')
		ORDER BY w.started_at`, userID, StaleAfter.Seconds(), e)
	if err != nil {
		return nil, err
	}
	for wrows.Next() {
		var st time.Time
		if err := wrows.Scan(&st); err != nil {
			wrows.Close()
			return nil, err
		}
		out = append(out, busyIv{Start: st, End: farFuture, Kind: busyTerminal})
	}
	wrows.Close()
	if err := wrows.Err(); err != nil {
		return nil, err
	}
	sort.SliceStable(out, func(i, j int) bool {
		if (out[i].Kind == busyTerminal) != (out[j].Kind == busyTerminal) {
			return out[j].Kind == busyTerminal
		}
		return out[i].Start.Before(out[j].Start)
	})
	return out, nil
}

// precheck: Strict-Vorprüfung. Liefert eine *database.Refusal mit dem Satz für die Person.
func precheck(ctx context.Context, q Querier, userID, actorID, excludeID string, s time.Time, e *time.Time, skipRunning bool) error {
	if e != nil && !e.After(s) {
		return nil // leere Zeit belegt nichts
	}
	busy, err := readBusy(ctx, q, userID, excludeID, s, e, skipRunning)
	if err != nil {
		return err
	}
	if len(busy) == 0 {
		return nil
	}
	msg, err := overlapText(ctx, q, userID, actorID, busy[0])
	if err != nil {
		return err
	}
	return &database.Refusal{Msg: msg}
}

// Check: Vorprüfung ohne Sperre und ohne Schreiben. Im Modus FitGap ist nur die Gültigkeit
// (Ende vor Beginn, Zukunft) zu prüfen – eine Überschneidung wird dort gekürzt.
func (w *Writer) Check(ctx context.Context, q Querier, e Entry, o Opts) error {
	s, end := trunc(e.StartedAt), truncPtr(e.EndedAt)
	if err := validate(s, end, time.Now()); err != nil {
		return err
	}
	if o.Mode != Strict {
		return nil
	}
	return precheck(ctx, q, e.UserID, o.ActorID, "", s, end, o.StopRunning)
}

// overlapText: der Satz für eine Überschneidung (wörtlich nach dem Entwurf).
func overlapText(ctx context.Context, q Querier, userID, actorID string, b busyIv) (string, error) {
	own := actorID == "" || strings.EqualFold(actorID, userID)
	var what string
	switch b.Kind {
	case busyRunning:
		what = "laufenden Zeit seit " + atText(b.Start)
	case busyTerminal:
		what = "laufenden Arbeit am Terminal seit " + atText(b.Start)
	default:
		what = "Buchung von " + spanText(b.Start, b.End)
	}
	if own {
		switch b.Kind {
		case busyRunning:
			return "Die Zeit überschneidet sich mit deiner " + what + " – bitte sie zuerst beenden.", nil
		case busyTerminal:
			return "Die Zeit überschneidet sich mit deiner " + what + " – bitte sie zuerst am Terminal beenden.", nil
		default:
			return "Die Zeit überschneidet sich mit deiner " + what + ".", nil
		}
	}
	var name string
	if err := q.QueryRow(ctx, `SELECT COALESCE(NULLIF(TRIM(COALESCE(first_name, '') || ' ' || COALESCE(last_name, '')), ''), username)
		FROM users WHERE id = $1::uuid`, userID).Scan(&name); err != nil {
		return "", err
	}
	return "Bei " + name + " überschneidet sich die Zeit mit einer " + what + ".", nil
}

var weekdays = [...]string{"So", "Mo", "Di", "Mi", "Do", "Fr", "Sa"}

// atText: "Sa 05.12. 08:00" in Ortszeit.
func atText(t time.Time) string {
	l := t.In(Location)
	return fmt.Sprintf("%s %02d.%02d. %02d:%02d", weekdays[l.Weekday()], l.Day(), int(l.Month()), l.Hour(), l.Minute())
}

// spanText: "Sa 05.12. 10:00 bis 11:30", über Tage "Fr 04.12. 22:00 bis Sa 05.12. 06:00".
func spanText(s, e time.Time) string {
	ls, le := s.In(Location), e.In(Location)
	if ls.Year() == le.Year() && ls.YearDay() == le.YearDay() {
		return fmt.Sprintf("%s bis %02d:%02d", atText(s), le.Hour(), le.Minute())
	}
	return atText(s) + " bis " + atText(e)
}
