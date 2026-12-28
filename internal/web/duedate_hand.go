package web

// Rückfrage „freier Tag“ für die Handwege der Fälligkeiten außerhalb der Vorgänge und der Wiedervorlage.

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/duedate"
	"pdh/internal/modules/inventory"
)

// askDay prüft eine Handeingabe. false: die Rückfrage (409) ist beantwortet, der Aufrufer bricht ab.
// Erst nach der Rechteprüfung aufrufen (sonst ließen sich fremde Abwesenheiten abfragen).
func (h *Handler) askDay(w http.ResponseWriter, r *http.Request, in duedate.HandInput) (duedate.HandResult, bool) {
	res, err := duedate.Hand(r.Context(), h.db, in, duedate.AnswerFrom(r, r.FormValue("confirm_due") == "1"))
	if duedate.WriteFreeDay(w, err) {
		return res, false
	}
	return res, true
}

// askISO: wie askDay für ein Formularfeld JJJJ-MM-TT; liefert den zu speichernden Text. Ein leerer oder
// ungültiger Wert bleibt, wie er ist (die Prüfung des Formulars meldet ihn).
func (h *Handler) askISO(w http.ResponseWriter, r *http.Request, in duedate.HandInput, value string) (string, duedate.HandResult, bool) {
	day, res, err := h.askISOFor(r.Context(), duedate.AnswerFrom(r, r.FormValue("confirm_due") == "1"), in, value)
	return day, res, !duedate.WriteFreeDay(w, err)
}

// askISOFor: askISO ohne Anfrage und Antwort; der Fehler ist die Rückfrage (*duedate.FreeDayError).
func (h *Handler) askISOFor(ctx context.Context, answer duedate.Answer, in duedate.HandInput, value string) (string, duedate.HandResult, error) {
	day, err := time.ParseInLocation(dayISO, value, duedate.Location)
	if err != nil {
		return value, duedate.HandResult{}, nil
	}
	in.Day = day
	res, err := duedate.Hand(ctx, h.db, in, answer)
	if err != nil {
		return value, res, err
	}
	return res.Day.Format(dayISO), res, nil
}

// bmAskDueDays: Rückfrage für Rückgabedaten, die bei der Ausgabe von der Vorgabe (heute + Leihdauer) geändert
// wurden; die Vorgabe selbst wird ohne Frage an einen Arbeitstag gelegt. „Vorschlag nehmen“ gilt für alle
// Positionen mit ihrem jeweiligen Vorschlag. Die Person ist die gewählte, das Recht an der Ausgabestelle geprüft.
func (h *Handler) bmAskDueDays(w http.ResponseWriter, r *http.Request, person string, items []inventory.BMItem) bool {
	answer := duedate.AnswerFrom(r, r.FormValue("confirm_due") == "1")
	type open struct {
		i   int
		err *duedate.FreeDayError
	}
	var ask []open
	matched := false // „Vorschlag nehmen“ muss zu einer der gefragten Positionen passen
	for i, it := range items {
		if !it.DueSet || it.DueOn == "" {
			continue
		}
		day, err := time.ParseInLocation(dayISO, it.DueOn, duedate.Location)
		if err != nil {
			continue // BMBook meldet das ungültige Datum
		}
		if it.DueOn < listToday().Format(dayISO) {
			continue // Vergangenheit: BMBook lehnt ab
		}
		var loanDays int
		if err := h.db.QueryRow(r.Context(), `SELECT COALESCE(loan_days, 0) FROM spare_parts WHERE id = $1::uuid`, it.PartID).Scan(&loanDays); err == nil &&
			loanDays > 0 && listToday().AddDate(0, 0, loanDays).Format(dayISO) == it.DueOn {
			continue
		}
		res, err := duedate.Hand(r.Context(), h.db, duedate.HandInput{RefType: duedate.Loan, People: []string{person}, Day: day}, answer)
		var fe *duedate.FreeDayError
		if errors.As(err, &fe) {
			ask = append(ask, open{i, fe})
			continue
		}
		matched = matched || (answer.Use != "" && !res.Day.Equal(duedate.Day(day)))
		items[i].DueOn, items[i].DueConfirmed = res.Day.Format(dayISO), res.Confirmed
	}
	for _, a := range ask {
		if !matched {
			duedate.WriteFreeDay(w, a.err)
			return false
		}
		items[a.i].DueOn = a.err.Suggest.Format(dayISO)
	}
	return true
}

// rememberDay merkt die Handeingabe in der Transaktion tx, die das Datum geschrieben hat.
func rememberDay(ctx context.Context, tx pgx.Tx, refType, id string, res duedate.HandResult, userID string) error {
	return duedate.Remember(ctx, tx, refType, id, res, userID)
}

// execDue schreibt das Datum (sql) und den Merker in einer Transaktion.
func (h *Handler) execDue(ctx context.Context, refType, id string, res duedate.HandResult, userID, sql string, args ...any) error {
	return pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, sql, args...); err != nil {
			return err
		}
		return rememberDay(ctx, tx, refType, id, res, userID)
	})
}

// kvpAskDay: Rückfrage für einen von Hand eingetragenen KVP-Termin; liefert den zu speichernden Tag (wie
// optDate). Ein ungültiges Datum meldet optDate beim Aufrufer.
func (h *Handler) kvpAskDay(w http.ResponseWriter, r *http.Request, refType, id, person, value string) (any, duedate.HandResult, bool) {
	people := []string{}
	if bareUUIDRe.MatchString(person) {
		people = []string{person}
	}
	day, res, ok := h.askISO(w, r, duedate.HandInput{RefType: refType, ID: id, People: people}, value)
	if !ok {
		return nil, res, false
	}
	due, err := optDate(day)
	if err != nil {
		return nil, res, true
	}
	return due, res, true
}
