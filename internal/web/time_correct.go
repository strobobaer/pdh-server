package web

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/users"
)

// Zeitkorrektur (0.82.164): Eigene Zeiten ändert jede Person nur im laufenden Monat.
// Vorgesetzte (users.manager_id, auch über mehrere Ebenen) ändern alle Zeiten ihrer
// Mitarbeitenden, die Verwaltung („Zeiten aller sehen“ bzw. attendance.edit) wie bisher.

const permAttendanceOwn = "attendance.correct_own"

// correctMonthStart: erster Tag des laufenden Monats, 00:00 Ortszeit.
func correctMonthStart() time.Time { return monthStart(time.Now()) }

// monthStart: erster Tag des Monats von t, 00:00 Ortszeit.
func monthStart(t time.Time) time.Time {
	n := t.In(workLocation)
	return time.Date(n.Year(), n.Month(), 1, 0, 0, 0, 0, workLocation)
}

const msgOwnTimeMonth = "Eigene Zeiten lassen sich nur im laufenden Monat ändern. Ältere korrigiert die vorgesetzte Person oder die Verwaltung."

const msgOtherTimeMonth = "Zeiten vor dem laufenden Monat trägt für andere nur die vorgesetzte Person oder die Verwaltung nach."

// isSupervisorOf: Ist die angemeldete Person vorgesetzt (auch mittelbar)?
func (h *Handler) isSupervisorOf(r *http.Request, target string) bool {
	u := getUser(r)
	if u == nil || h.db == nil {
		return false
	}
	ok, err := users.IsSubordinate(r.Context(), h.db, u.ID, target)
	if err != nil {
		componentLog("zeit").Error().Err(err).Msg("vorgesetzte prüfen")
		return false
	}
	return ok
}

// subordinateSet: alle Mitarbeitenden unter der Person (leer bei Fehler).
func (h *Handler) subordinateSet(ctx context.Context, uid string) map[string]bool {
	out := map[string]bool{}
	if h.users == nil || h.db == nil {
		return out
	}
	ids, err := h.users.SubordinateIDs(ctx, uid)
	if err != nil {
		componentLog("zeit").Error().Err(err).Msg("mitarbeitende laden")
		return out
	}
	for _, id := range ids {
		out[id] = true
	}
	return out
}

// ownTimeLocked: Die Buchung gehört der Person selbst, eine der Zeiten liegt vor dem
// laufenden Monat und sie hat kein Verwaltungsrecht dafür.
func (h *Handler) ownTimeLocked(r *http.Request, cur timeEntryCur, times ...time.Time) bool {
	u := getUser(r)
	if u == nil || cur.UserID != u.ID {
		return false
	}
	first := correctMonthStart()
	for _, t := range times {
		if t.Before(first) {
			return !h.mayEditOtherTime(r, cur)
		}
	}
	return false
}

// apiTimeOwnDelete: eigene Buchung an der Schnittstelle löschen – dieselbe Monatsgrenze
// wie TimeDeleteWeb. status 0 = weiter (auch bei fremden oder unbekannten Buchungen,
// die der normale Weg behandelt).
func (h *Handler) apiTimeOwnDelete(r *http.Request, id string) (int, error) {
	req, code, msg := h.apiReq(r, apiNoPerm)
	if code != 0 {
		return code, errors.New(msg)
	}
	if h.db == nil || !bareUUIDRe.MatchString(id) {
		return 0, nil
	}
	ctx := r.Context()
	cur, err := readTimeEntryCur(ctx, h.db, id, false)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return http.StatusInternalServerError, err
	}
	var started time.Time
	if err := h.db.QueryRow(ctx, `SELECT started_at FROM time_entries WHERE id = $1::uuid`, id).Scan(&started); err != nil {
		return http.StatusInternalServerError, err
	}
	if h.ownTimeLocked(req, cur, started) {
		return http.StatusForbidden, errors.New(msgOwnTimeMonth)
	}
	return 0, nil
}

// apiTimeStart: eine Buchung mit eigenem Beginn an der Schnittstelle (Nachtragen).
func (h *Handler) apiTimeStart(r *http.Request, started time.Time) (int, error) {
	if started.IsZero() || !started.Before(correctMonthStart()) {
		return 0, nil
	}
	req, code, msg := h.apiReq(r, apiNoPerm)
	if code != 0 {
		return code, errors.New(msg)
	}
	u := getUser(req)
	if h.ownTimeLocked(req, timeEntryCur{UserID: u.ID}, started) {
		return http.StatusForbidden, errors.New(msgOwnTimeMonth)
	}
	return 0, nil
}
