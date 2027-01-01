package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/timecheck"
	"pdh/internal/core/users"
	"pdh/internal/modules/maintenance"
	"pdh/pkg/database"
)

// Abschnitte einer Wartung, die niemand selbst beendet hat: vergessen zu unterbrechen (2 Stunden ohne Punkt) oder der
// Auftrag ist inzwischen abgeschlossen. Die Zeit vom Beginn bis zum letzten Punkt kommt als gelber Eintrag zum
// Bestätigen, eingepasst in die freie Lücke – sie geht nicht verloren und wird nie ungefragt gültig.

const (
	maintSessionIdle  = 2 * time.Hour // Entscheidung des Anwenders vom 05.12.2026
	maintSessionEvery = 5 * time.Minute
)

// StartMaintSessionCloser: alle 5 Minuten vergessene Abschnitte schließen (nur am aktiven Server, cmd/server/main.go).
func (h *Handler) StartMaintSessionCloser(ctx context.Context) {
	if h.db == nil || h.maint == nil {
		return
	}
	go func() {
		t := time.NewTicker(maintSessionEvery)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				runCtx, cancel := context.WithTimeout(ctx, maintSessionEvery)
				if n, err := h.maintSessionTick(runCtx, time.Now()); err != nil {
					componentLog("wartung").Warn().Err(err).Msg("vergessene abschnitte schließen")
				} else if n > 0 {
					componentLog("wartung").Info().Int("abschnitte", n).Msg("vergessene abschnitte geschlossen")
				}
				cancel()
			}
		}
	}()
}

// maintSessionTick schließt vergessene Abschnitte und solche an abgeschlossenen Aufträgen, je Auftrag in einer
// eigenen Transaktion. Liefert die Zahl der geschlossenen Abschnitte; ein Fehler an einem Auftrag hält die übrigen
// nicht auf.
func (h *Handler) maintSessionTick(ctx context.Context, now time.Time) (int, error) {
	if h.maintSkip("rundgang") {
		return 0, nil
	}
	ids, err := h.queryStrings(ctx, `SELECT DISTINCT s.task_id::text FROM maintenance_task_sessions s JOIN maintenance_tasks t ON t.id = s.task_id
		WHERE s.ended_at IS NULL AND (s.last_step_at < $1 OR t.status IN ('done','skipped')) ORDER BY 1 LIMIT 500`, now.Add(-maintSessionIdle))
	if err != nil {
		return 0, err
	}
	closed := 0
	var errs []error
	for _, id := range ids {
		n, err := h.maintCloseIdle(ctx, id, now)
		closed += n
		if err != nil {
			errs = append(errs, fmt.Errorf("auftrag %s: %w", id, err))
		}
	}
	return closed, errors.Join(errs...)
}

func (h *Handler) maintCloseIdle(ctx context.Context, taskID string, now time.Time) (int, error) {
	n := 0
	err := h.timeWriter().InTx(ctx, func(tx pgx.Tx) error {
		n = 0
		c, err := h.sessionCloserTx(ctx, tx, taskID)
		if err != nil || c == nil {
			return err
		}
		left := 0
		for _, s := range c.open {
			if !c.closed && !s.LastStepAt.Before(now.Add(-maintSessionIdle)) {
				left++
				continue
			}
			if _, err := c.close(ctx, s, maintenance.EndAuto, "", "Nicht unterbrochen – Abschnitt von selbst geschlossen"); err != nil {
				return err
			}
			n++
		}
		if c.closed || left > 0 || n == 0 || c.status == string(maintenance.TaskPending) {
			return nil
		}
		if _, err := tx.Exec(ctx, `UPDATE maintenance_tasks SET status = 'pending', updated_at = NOW() WHERE id = $1::uuid`, taskID); err != nil {
			return err
		}
		return writeHistory(ctx, tx, "maintenance_task", taskID, "status", "status", c.status, string(maintenance.TaskPending), "Unterbrochen (automatisch nach 2 Stunden ohne neuen Punkt)", "")
	})
	if err != nil {
		return 0, err
	}
	return n, nil
}

// maintCloseSessions: nach einem gespeicherten Abschluss. Der Abschnitt der Person selbst endet mit ihrer Buchung
// (ownEntry); hat der Weg keine Zeit erfasst (proposeOwn, z. B. App), kommt sie als Vorschlag. Die Abschnitte anderer
// enden mit einem Zeitvorschlag an diese Personen. Liefert, wer einen Vorschlag bekommen hat.
func (h *Handler) maintCloseSessions(ctx context.Context, taskID, finisher, ownEntry string, proposeOwn bool, now time.Time) (proposed []string, err error) {
	err = h.timeWriter().InTx(ctx, func(tx pgx.Tx) error {
		proposed = nil
		c, err := h.sessionCloserTx(ctx, tx, taskID)
		if err != nil || c == nil {
			return err
		}
		for _, s := range c.open {
			if s.UserID == finisher && (ownEntry != "" || !proposeOwn) {
				if err := maintenance.EndSessionTx(ctx, tx, s.ID, maintenance.SessionEnd{Kind: maintenance.EndFinished, TimeEntryID: ownEntry, At: now}); err != nil {
					return err
				}
				continue
			}
			kind, from, msg := maintenance.EndClosedByOther, finisher, "Auftrag abgeschlossen, Abschnitt mit geschlossen"
			if s.UserID == finisher {
				kind, from, msg = maintenance.EndFinished, "", "Abgeschlossen ohne Zeit"
			}
			booked, err := c.close(ctx, s, kind, from, msg)
			if err != nil {
				return err
			}
			if booked && s.UserID != finisher {
				proposed = append(proposed, s.UserID)
			}
		}
		return nil
	})
	return proposed, err
}

// msgOthersWorking ohne Namen: Die Antwort geht auch an den KI-Zugang; die Namen stehen in others_open.
const msgOthersWorking = "An diesem Auftrag arbeitet noch jemand. Trotzdem abschließen?"

// maintFinishSessions: maintCloseSessions samt Nachricht an die Personen, deren Abschnitt mit geschlossen wurde.
// Der Abschluss ist schon gespeichert – ein Fehler hier wird nur protokolliert.
func (h *Handler) maintFinishSessions(ctx context.Context, k completionKind, id, title, ownEntry string, proposeOwn bool, u *users.User) {
	ctx = context.WithoutCancel(ctx)
	people, err := h.maintCloseSessions(ctx, id, u.ID, ownEntry, proposeOwn, time.Now())
	if err != nil {
		componentLog("wartung").Warn().Err(err).Str("id", id).Msg("abschnitte nach dem abschluss beenden")
		return
	}
	if len(people) > 0 {
		h.completionNotifyShared(ctx, k, id, people, fmt.Sprintf("⏱ %s hat %s „%s“ abgeschlossen, während du noch daran gearbeitet hast. Deine Zeit bis zum letzten Punkt bitte bestätigen: /time",
			strings.TrimSpace(u.FirstName+" "+u.LastName), k.Label, title))
	}
}

// maintOthersWorking: „Eva Muster (Station 4)“ für jede andere Person mit offenem Abschnitt. Die Station nur mit
// Nummer: Ihr Name könnte eine Anlage im Bau verraten.
func (h *Handler) maintOthersWorking(r *http.Request, taskID, self string) ([]string, error) {
	lang := ctxLang(r.Context())
	info, err := h.maint.Repo().PauseInfos(r.Context(), []string{taskID})
	if err != nil {
		return nil, err
	}
	var out []string
	for _, s := range info[taskID].Working {
		if s.UserID == self {
			continue
		}
		name := s.UserName
		if p, err := h.maintProgress(r.Context(), taskID, s.UserID); err != nil {
			return nil, err
		} else if p.StationNo > 0 {
			name += " (" + tr(lang, "Station %d", p.StationNo) + ")"
		}
		out = append(out, name)
	}
	return out, nil
}

// maintNobodyElse: Wege ohne Rückfrage (Board, Leitstand-Schnellweg) schließen keine Abschnitte anderer.
func (h *Handler) maintNobodyElse(ctx context.Context, taskID, self string) error {
	var busy bool
	if err := h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM maintenance_task_sessions
		WHERE task_id = $1::uuid AND user_id::text <> $2::text AND ended_at IS NULL)`, taskID, self).Scan(&busy); err != nil {
		return err
	}
	if busy {
		return uiError("An diesem Auftrag arbeitet noch jemand – bitte über „Fertigstellen“ abschließen.")
	}
	return nil
}

// maintHasChecklist: der Auftrag hat Prüfpunkte (gespeichert oder aus dem Plan).
func (h *Handler) maintHasChecklist(ctx context.Context, taskID string) (bool, error) {
	steps, err := h.maint.Repo().StepsView(ctx, taskID)
	return len(steps) > 0, err
}

// maintProgress: maintProgressTx ohne eigene Transaktion des Aufrufers (nur lesend).
func (h *Handler) maintProgress(ctx context.Context, taskID, userID string) (p maintProgress, err error) {
	err = pgx.BeginTxFunc(ctx, h.db, pgx.TxOptions{AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		p, err = maintProgressTx(ctx, tx, taskID, userID, "")
		return err
	})
	return p, err
}

// maintEndOwn beendet den eigenen offenen Abschnitt, wenn die Person ihre Zeit auf einem anderen Weg gebucht hat
// („Warten“, Verschieben auf dem Board): Ihre Zeit ist erfasst, der Abschnitt darf sie nicht noch einmal vorschlagen.
func (h *Handler) maintEndOwn(ctx context.Context, taskID, userID, entryID string, now time.Time) error {
	return h.timeWriter().InTx(ctx, func(tx pgx.Tx) error {
		if err := maintenance.LockTask(ctx, tx, taskID); err != nil {
			return err
		}
		s, err := maintenance.OpenSessionTx(ctx, tx, taskID, userID)
		if err != nil || s == nil {
			return err
		}
		prog, err := maintProgressTx(ctx, tx, taskID, userID, "")
		if err != nil {
			return err
		}
		return maintenance.EndSessionTx(ctx, tx, s.ID, maintenance.SessionEnd{Kind: maintenance.EndPaused, StationInfraID: prog.StationID,
			StationName: prog.StationName, TimeEntryID: entryID, At: now})
	})
}

// sessionCloser: offene Abschnitte eines Auftrags unter den Sperren Auftrag → Personen (sortiert) → Zeilen.
type sessionCloser struct {
	h             *Handler
	tx            pgx.Tx
	taskID, title string
	status        string
	closed        bool // der Auftrag ist abgeschlossen
	open          []*maintenance.Session
}

// sessionCloserTx sperrt und liest; nil = nichts offen.
func (h *Handler) sessionCloserTx(ctx context.Context, tx pgx.Tx, taskID string) (*sessionCloser, error) {
	if err := maintenance.LockTask(ctx, tx, taskID); err != nil {
		return nil, err
	}
	c := &sessionCloser{h: h, tx: tx, taskID: taskID}
	err := tx.QueryRow(ctx, `SELECT title, status::text FROM maintenance_tasks WHERE id = $1::uuid FOR NO KEY UPDATE`, taskID).Scan(&c.title, &c.status)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	c.closed = closedStatus[c.status]
	rows, err := tx.Query(ctx, `SELECT user_id::text FROM maintenance_task_sessions WHERE task_id = $1::uuid AND ended_at IS NULL`, taskID)
	if err != nil {
		return nil, err
	}
	people, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil || len(people) == 0 {
		return nil, err
	}
	if err := timeLockPeople(ctx, tx, people); err != nil {
		return nil, err
	}
	c.open, err = maintenance.OpenSessionsTx(ctx, tx, taskID)
	return c, err
}

// close beendet einen Abschnitt beim letzten Punkt und legt die Zeit als gelben Eintrag an (auf die freie Lücke
// gekürzt; nichts frei oder keine Minute = kein Eintrag). from = wer sie vorschlägt, leer = das PDH.
func (c *sessionCloser) close(ctx context.Context, s *maintenance.Session, kind, from, msg string) (booked bool, err error) {
	entry := ""
	if s.LastStepAt.Sub(s.StartedAt) >= time.Minute {
		end := s.LastStepAt
		res, err := c.h.timeWriter().Create(ctx, c.tx, timecheck.Entry{UserID: s.UserID, RefType: completionKinds["maintenance"].RefType, RefID: c.taskID,
			Description: "Wartung: " + c.title + " – bitte bestätigen", StartedAt: s.StartedAt, EndedAt: &end, Pending: true, PendingFrom: from},
			timecheck.Opts{Mode: timecheck.FitGap, ActorID: s.UserID})
		var refused *database.Refusal
		switch {
		case errors.As(err, &refused): // der Abschnitt muss trotzdem enden
			componentLog("wartung").Warn().Err(err).Str("auftrag", c.taskID).Msg("zeitvorschlag eines abschnitts abgelehnt")
		case err != nil:
			return false, err
		default:
			entry = res.ID
		}
	}
	prog, err := maintProgressTx(ctx, c.tx, c.taskID, s.UserID, "")
	if err != nil {
		return false, err
	}
	if err := maintenance.EndSessionTx(ctx, c.tx, s.ID, maintenance.SessionEnd{Kind: kind, StationInfraID: prog.StationID, StationName: prog.StationName,
		TimeEntryID: entry, At: s.LastStepAt}); err != nil {
		return false, err
	}
	if entry != "" {
		msg += " – Zeit zum Bestätigen angelegt"
	}
	_, err = c.tx.Exec(ctx, `INSERT INTO record_history (ref_type, ref_id, action, field_name, old_value, new_value, message, created_by, origin_via, place, people_ids)
		VALUES ('maintenance_task', $1::uuid, 'session_closed', '', '', '', $2, $3, $4, '', ARRAY[$5::uuid])`,
		c.taskID, msg, nullID(from), s.OriginVia, s.UserID)
	return entry != "", err
}
