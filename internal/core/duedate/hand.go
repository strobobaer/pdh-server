package duedate

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rs/zerolog/log"
)

// HandInput: eine ausdrückliche Handeingabe der Fälligkeit.
type HandInput struct {
	RefType string
	ID      string    // leer beim Anlegen
	People  []string  // beim Anlegen (bzw. geplanter Termin): die zuständigen Personen
	Day     time.Time // eingegebener Tag
	Exempt  bool      // beim Anlegen: Maschinenstillstand
}

// HandResult: was gespeichert werden soll.
type HandResult struct {
	Day       time.Time // zu speichernder Tag
	Changed   bool      // der Tag weicht vom bisherigen ab
	Confirmed bool      // freier Tag, ausdrücklich bestätigt
}

// Hand prüft eine Handeingabe. *FreeDayError = Rückfrage nötig. Ein unveränderter Tag (ganzes Formular
// gespeichert) und Maschinenstillstand fragen nicht. Scheitert das Lesen, gilt die Eingabe (protokolliert).
func Hand(ctx context.Context, q Execer, in HandInput, a Answer) (HandResult, error) {
	res := HandResult{Day: Day(in.Day), Changed: true}
	people, exempt := in.People, in.Exempt
	fail := func(err error) (HandResult, error) {
		log.Warn().Err(err).Str("bereich", "faelligkeit").Str("art", in.RefType).Str("id", in.ID).Msg("handeingabe nicht geprüft")
		return res, nil
	}
	if in.ID != "" {
		var current *time.Time
		switch {
		case in.RefType == Plan:
			err := q.QueryRow(ctx, `SELECT next_due_at FROM maintenance_plans WHERE id = $1::uuid`, in.ID).Scan(&current)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return fail(err)
			}
		case Supported(in.RefType):
			rec, err := load(ctx, q, in.RefType, in.ID, false)
			if errors.Is(err, pgx.ErrNoRows) {
				return res, nil
			}
			if err != nil {
				return fail(err)
			}
			current, exempt = rec.due, rec.exempt
			if people == nil {
				if people, err = People(ctx, q, in.RefType, in.ID); err != nil {
					return fail(err)
				}
			}
		default: // Störung und andere: ausgenommen
			return res, nil
		}
		if current != nil && Day(*current).Equal(res.Day) {
			res.Changed = false
			return res, nil
		}
	}
	if exempt {
		return res, nil
	}
	fe, err := Check(ctx, q, res.Day, people, time.Now())
	if err != nil {
		return fail(err)
	}
	switch {
	case fe == nil:
	case a.Use != "" && a.Use == fe.Suggest.Format(iso):
		res.Day = fe.Suggest
	case a.Keep:
		res.Confirmed = true
	default:
		return res, fe
	}
	return res, nil
}

// Done merkt nach dem Speichern, was die Handeingabe bedeutet: bestätigt (nie verschieben) oder neuer
// gerechneter Tag. Ein Fehler wird nur protokolliert.
func Done(ctx context.Context, q Execer, refType, id string, res HandResult, userID string) {
	if !res.Changed || (!Supported(refType) && refType != Plan) {
		return
	}
	var err error
	if res.Confirmed {
		err = Confirm(ctx, q, refType, id, res.Day, userID)
	} else {
		err = Forget(ctx, q, refType, id)
	}
	if err != nil {
		log.Warn().Err(err).Str("bereich", "faelligkeit").Str("art", refType).Str("id", id).Msg("handeingabe nicht gemerkt")
	}
}
