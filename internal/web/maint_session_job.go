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
// Bestätigen, je freier Lücke einer (proposeGapsTx) – sie geht nicht verloren und wird nie ungefragt gültig. Läuft am
// Auftrag noch die Uhr oder Terminal-Arbeit der Person, arbeitet sie daran: Der Abschnitt bleibt offen.

const (
	maintSessionIdle  = 2 * time.Hour // Entscheidung des Anwenders vom 05.12.2026
	maintSessionEvery = 5 * time.Minute
)

// maintJustDone: Der Abschluss ist gespeichert, seine Abschnitte beendet gleich danach der Abschlussweg selbst
// (maintFinishSessions: eigene Buchung, Zeit bis jetzt, Nachricht an die anderen). Der Lauf ist nur das Netz darunter
// und hält sich so lange heraus.
const maintJustDone = `(t.status IN ('done','skipped') AND GREATEST(t.completed_at, t.updated_at) > now() - interval '10 minutes')`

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
		WHERE s.ended_at IS NULL AND (s.last_step_at < $1 AND NOT `+maintenance.RunningCond("s.task_id", "s.user_id")+` OR t.status IN ('done','skipped')) AND NOT COALESCE(`+maintJustDone+`, false) ORDER BY 1 LIMIT 500`, now.Add(-maintSessionIdle))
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
	due, err := h.queryStrings(ctx, `SELECT t.id::text FROM maintenance_tasks t WHERE t.pause_due AND NOT `+maintenance.RunningCond("t.id", "")+` ORDER BY 1 LIMIT 500`)
	if err != nil {
		return closed, errors.Join(append(errs, err)...)
	}
	for _, id := range due {
		if err := h.maintPauseDue(ctx, id); err != nil {
			errs = append(errs, fmt.Errorf("auftrag %s: %w", id, err))
		}
	}
	return closed, errors.Join(errs...)
}

// maintPauseDue holt „wartet“ nach: Beim Unterbrechen lief am Auftrag noch die Uhr oder Terminal-Arbeit einer anderen
// Person (maintenance.PauseLaterTx), inzwischen nicht mehr. Die Übergabe steht am letzten Abschnitt.
func (h *Handler) maintPauseDue(ctx context.Context, taskID string) error {
	return h.timeWriter().InTx(ctx, func(tx pgx.Tx) error {
		if err := maintenance.LockTask(ctx, tx, taskID); err != nil {
			return err
		}
		var status string
		err := tx.QueryRow(ctx, `SELECT status::text FROM maintenance_tasks WHERE id = $1::uuid AND pause_due FOR NO KEY UPDATE`, taskID).Scan(&status)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		open, err := maintenance.OpenSessionsTx(ctx, tx, taskID)
		if err != nil || len(open) > 0 {
			return err
		}
		if works, err := maintenance.RunningTx(ctx, tx, taskID, ""); err != nil || works {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE maintenance_tasks SET status = 'pending', updated_at = NOW() WHERE id = $1::uuid`, taskID); err != nil {
			return err
		}
		return writeHistory(ctx, tx, "maintenance_task", taskID, "status", "status", status, string(maintenance.TaskPending), "Unterbrochen – inzwischen arbeitet niemand mehr daran", "")
	})
}

func (h *Handler) maintCloseIdle(ctx context.Context, taskID string, now time.Time) (int, error) {
	n := 0
	err := h.timeWriter().InTx(ctx, func(tx pgx.Tx) error {
		n = 0
		c, err := h.sessionCloserTx(ctx, tx, taskID)
		if err != nil || c == nil || c.justDone {
			return err
		}
		left := 0
		for _, s := range c.open {
			if !c.closed && !s.LastStepAt.Before(now.Add(-maintSessionIdle)) {
				left++
				continue
			}
			if !c.closed {
				if works, err := maintenance.RunningTx(ctx, tx, taskID, s.UserID); err != nil {
					return err
				} else if works {
					left++
					continue
				}
			}
			if _, err := c.close(ctx, s, s.LastStepAt, maintenance.EndAuto, "", "Nicht unterbrochen – Abschnitt von selbst geschlossen"); err != nil {
				return err
			}
			n++
		}
		if c.closed || left > 0 || n == 0 || c.status == string(maintenance.TaskPending) {
			return nil
		}
		if works, err := maintenance.RunningTx(ctx, tx, taskID, ""); err != nil {
			return err
		} else if works {
			return maintenance.PauseLaterTx(ctx, tx, taskID)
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

// maintOwnTime: was die abschließende Person beim Abschluss gebucht hat.
type maintOwnTime struct {
	Entry    string    // ihre Zeitbuchung, leer = keine
	RunStart time.Time // die Buchung war ihre laufende Uhr mit diesem Beginn
	Proposed bool      // KI-Zugang: Die Zeit wartet schon dort als Vorschlag
}

// maintCloseSessions: nach einem gespeicherten Abschluss. Der Abschnitt der Person selbst endet mit ihrer Buchung; hat
// sie keine erfasst, kommt die Zeit als Vorschlag, ebenso die Zeit vor einer erst später gestarteten Uhr. Die
// Abschnitte anderer enden mit einem Zeitvorschlag an diese Personen. Liefert, wer einen bekommen hat, und den eigenen.
func (h *Handler) maintCloseSessions(ctx context.Context, taskID, finisher string, own maintOwnTime, now time.Time) (proposed []string, mine gapProposal, err error) {
	err = h.timeWriter().InTx(ctx, func(tx pgx.Tx) error {
		proposed, mine = nil, gapProposal{}
		c, err := h.sessionCloserTx(ctx, tx, taskID)
		if err != nil || c == nil {
			return err
		}
		for _, s := range c.open {
			if s.UserID == finisher && (own.Entry != "" || own.Proposed) {
				if err := maintenance.EndSessionTx(ctx, tx, s.ID, maintenance.SessionEnd{Kind: maintenance.EndFinished, TimeEntryID: own.Entry, At: now}); err != nil {
					return err
				}
				if !own.RunStart.IsZero() {
					if mine, err = c.propose(ctx, s, s.StartedAt, own.RunStart, ""); err != nil {
						return err
					}
				}
				continue
			}
			until, kind, from, msg := s.LastStepAt, maintenance.EndClosedByOther, finisher, "Auftrag abgeschlossen, Abschnitt mit geschlossen"
			if s.UserID == finisher {
				kind, from, msg = maintenance.EndFinished, "", "Abgeschlossen ohne Zeit"
				if now.Sub(s.LastStepAt) < maintSessionIdle { // sie arbeitete bis eben daran
					until = now
				}
			}
			p, err := c.close(ctx, s, until, kind, from, msg)
			if err != nil {
				return err
			}
			if s.UserID == finisher {
				mine = p
			} else if p.ID != "" {
				proposed = append(proposed, s.UserID)
			}
		}
		return nil
	})
	return proposed, mine, err
}

// msgOthersWorking ohne Namen: Die Antwort geht auch an den KI-Zugang; die Namen stehen in others_open.
const msgOthersWorking = "An diesem Auftrag arbeitet noch jemand. Trotzdem abschließen?"

// maintFinishSessions: maintCloseSessions samt Nachricht an die Personen, deren Abschnitt mit geschlossen wurde.
// Der Abschluss ist schon gespeichert – ein Fehler hier wird nur protokolliert (der Lauf holt es nach). Liefert den
// Hinweis auf den eigenen Zeitvorschlag, "" ohne.
func (h *Handler) maintFinishSessions(ctx context.Context, k completionKind, id, title string, own maintOwnTime, u *users.User) string {
	lang := ctxLang(ctx)
	ctx = context.WithoutCancel(ctx)
	people, mine, err := h.maintCloseSessions(ctx, id, u.ID, own, time.Now())
	if err != nil {
		componentLog("wartung").Warn().Err(err).Str("id", id).Msg("abschnitte nach dem abschluss beenden")
		return ""
	}
	if len(people) > 0 {
		h.completionNotifyShared(ctx, k, id, people, fmt.Sprintf("⏱ %s hat %s „%s“ abgeschlossen, während du noch daran gearbeitet hast. Deine Zeit bis zum letzten Punkt bitte bestätigen: /time",
			strings.TrimSpace(u.FirstName+" "+u.LastName), k.Label, title))
	}
	return mine.ownText(lang)
}

// maintOthersWorking: „Eva Muster (Station 4)“ für jede andere Person mit offenem Abschnitt. Die Station nur mit
// Nummer: Ihr Name könnte eine Anlage im Bau verraten. Am Leitstand ohne Namen der Person.
func (h *Handler) maintOthersWorking(r *http.Request, taskID, self string) ([]string, error) {
	lang, named := ctxLang(r.Context()), h.completionVia(r) != vorgViaLeitstand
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
		if !named {
			name = tr(lang, "Eine andere Person")
		}
		if p, err := h.maintProgress(r.Context(), taskID, s.UserID); err != nil {
			return nil, err
		} else if p.StationNo > 0 {
			name += " (" + tr(lang, "Station %d", p.StationNo) + ")"
		}
		out = append(out, name)
	}
	return out, nil
}

// maintNobodyElse: Wege ohne Rückfrage (Board, Leitstand-Schnellweg) schließen keine Abschnitte anderer. Nur die
// Vorprüfung, damit nichts geschrieben wird; verbindlich prüft der Abschluss unter der Sperre (RefuseOthers).
func (h *Handler) maintNobodyElse(ctx context.Context, taskID, self string) error {
	var busy bool
	if err := h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM maintenance_task_sessions
		WHERE task_id = $1::uuid AND user_id::text <> $2::text AND ended_at IS NULL)`, taskID, self).Scan(&busy); err != nil {
		return err
	}
	if busy {
		return maintenance.ErrOthersWorking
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
// Nur was vor einer später gestarteten Uhr lag, kommt als Vorschlag.
func (h *Handler) maintEndOwn(ctx context.Context, taskID, userID string, own maintOwnTime, now time.Time) (mine gapProposal, err error) {
	err = h.timeWriter().InTx(ctx, func(tx pgx.Tx) error {
		mine = gapProposal{}
		if err := maintenance.LockTask(ctx, tx, taskID); err != nil {
			return err
		}
		if err := timeLockPeople(ctx, tx, []string{userID}); err != nil { // vor den Zeilen; erst darunter zählt die freie Lücke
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
		if err := maintenance.EndSessionTx(ctx, tx, s.ID, maintenance.SessionEnd{Kind: maintenance.EndPaused, StationInfraID: prog.StationID,
			StationName: prog.StationName, TimeEntryID: own.Entry, At: now}); err != nil || own.RunStart.IsZero() {
			return err
		}
		c := &sessionCloser{h: h, tx: tx, taskID: taskID}
		if err := tx.QueryRow(ctx, `SELECT title FROM maintenance_tasks WHERE id = $1::uuid`, taskID).Scan(&c.title); err != nil {
			return err
		}
		mine, err = c.propose(ctx, s, s.StartedAt, own.RunStart, "")
		return err
	})
	return mine, err
}

// gapProposal: Zeitvorschläge für eine Strecke, die niemand gebucht hat.
type gapProposal struct {
	ID      string // der längste Vorschlag, leer = keiner
	Minutes int    // zusammen vorgeschlagen
	Want    int    // ganze Strecke
	Cut     bool   // ein Teil war schon gebucht
}

// ownText: Hinweis für die Person selbst, "" ohne Vorschlag.
func (p gapProposal) ownText(lang string) string {
	switch {
	case p.ID == "":
		return ""
	case p.Cut:
		return tr(lang, "Nicht gebuchte Zeit (%s von %s, der Rest war schon gebucht) steht als Vorschlag in deinen Zeitbuchungen – bitte bestätigen.", durationText(p.Minutes), durationText(p.Want))
	}
	return tr(lang, "Nicht gebuchte Zeit (%s) steht als Vorschlag in deinen Zeitbuchungen – bitte bestätigen.", durationText(p.Minutes))
}

// historyText: derselbe Stand für den Verlauf (deutsch).
func (p gapProposal) historyText() string {
	switch {
	case p.Want == 0:
		return ""
	case p.ID == "":
		return " – keine Zeit zum Bestätigen, sie war schon gebucht"
	case p.Cut:
		return fmt.Sprintf(" – Zeit zum Bestätigen angelegt (%s von %s, der Rest war schon gebucht)", durationText(p.Minutes), durationText(p.Want))
	}
	return " – Zeit zum Bestätigen angelegt"
}

// proposeGapsTx legt für from–to je freier Lücke ab einer Minute einen gelben Eintrag an: Was zwischen anderen
// Buchungen liegt, geht nicht verloren, und eine Kürzung steht dabei. e trägt Person, Vorgang, Text und von wem der
// Vorschlag kommt. Die Person ist gesperrt. Eine Ablehnung der Schreibstelle hält den Aufrufer nicht auf.
func (h *Handler) proposeGapsTx(ctx context.Context, tx pgx.Tx, e timecheck.Entry, from, to time.Time) (p gapProposal, err error) {
	if to.Sub(from) < time.Minute {
		return p, nil
	}
	p.Want = int(to.Sub(from) / time.Minute)
	busy, err := timecheck.Busy(ctx, tx, e.UserID, from, to)
	if err != nil {
		return p, err
	}
	gaps := timecheck.FreeGaps(busy, from, to, time.Minute)
	var free time.Duration
	for _, g := range gaps {
		free += g.End.Sub(g.Start)
	}
	p.Cut = to.Sub(from)-free >= time.Minute
	e.Pending = true
	if p.Cut {
		e.Description += " – nur die freie Zeit, der Rest war schon gebucht"
	}
	e.Description += " – bitte bestätigen"
	var longest time.Duration
	for _, g := range gaps {
		end := g.End
		e.StartedAt, e.EndedAt = g.Start, &end
		res, err := h.timeWriter().Create(ctx, tx, e, timecheck.Opts{Mode: timecheck.FitGap, ActorID: e.UserID})
		var refused *database.Refusal
		if errors.As(err, &refused) {
			componentLog("wartung").Warn().Err(err).Str("auftrag", e.RefID).Msg("zeitvorschlag abgelehnt")
			p.Cut = true
			continue
		}
		if err != nil {
			return p, err
		}
		if res.Skipped {
			p.Cut = true
			continue
		}
		p.Minutes += res.Minutes
		if d := g.End.Sub(g.Start); d > longest {
			longest, p.ID = d, res.ID
		}
	}
	return p, nil
}

// sessionCloser: offene Abschnitte eines Auftrags unter den Sperren Auftrag → Personen (sortiert) → Zeilen.
type sessionCloser struct {
	h             *Handler
	tx            pgx.Tx
	taskID, title string
	status        string
	closed        bool // der Auftrag ist abgeschlossen
	justDone      bool // … und zwar eben erst (maintJustDone)
	open          []*maintenance.Session
}

// sessionCloserTx sperrt und liest; nil = nichts offen.
func (h *Handler) sessionCloserTx(ctx context.Context, tx pgx.Tx, taskID string) (*sessionCloser, error) {
	if err := maintenance.LockTask(ctx, tx, taskID); err != nil {
		return nil, err
	}
	c := &sessionCloser{h: h, tx: tx, taskID: taskID}
	err := tx.QueryRow(ctx, `SELECT t.title, t.status::text, COALESCE(`+maintJustDone+`, false) FROM maintenance_tasks t WHERE t.id = $1::uuid FOR NO KEY UPDATE`, taskID).Scan(&c.title, &c.status, &c.justDone)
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

// propose: Zeitvorschlag für einen Teil des Abschnitts. by = wer ihn vorschlägt, leer = das PDH.
func (c *sessionCloser) propose(ctx context.Context, s *maintenance.Session, from, to time.Time, by string) (gapProposal, error) {
	return c.h.proposeGapsTx(ctx, c.tx, timecheck.Entry{UserID: s.UserID, RefType: completionKinds["maintenance"].RefType, RefID: c.taskID,
		Description: "Wartung: " + c.title, PendingFrom: by}, from, to)
}

// close beendet einen Abschnitt bei until (meist der letzte Punkt) und legt die Zeit bis dahin zum Bestätigen an.
// from = wer sie vorschlägt, leer = das PDH.
func (c *sessionCloser) close(ctx context.Context, s *maintenance.Session, until time.Time, kind, from, msg string) (gapProposal, error) {
	p, err := c.propose(ctx, s, s.StartedAt, until, from)
	if err != nil {
		return p, err
	}
	prog, err := maintProgressTx(ctx, c.tx, c.taskID, s.UserID, "")
	if err != nil {
		return p, err
	}
	if err := maintenance.EndSessionTx(ctx, c.tx, s.ID, maintenance.SessionEnd{Kind: kind, StationInfraID: prog.StationID, StationName: prog.StationName,
		TimeEntryID: p.ID, At: until}); err != nil {
		return p, err
	}
	_, err = c.tx.Exec(ctx, `INSERT INTO record_history (ref_type, ref_id, action, field_name, old_value, new_value, message, created_by, origin_via, place, people_ids)
		VALUES ('maintenance_task', $1::uuid, 'session_closed', '', '', '', $2, $3, $4, '', ARRAY[$5::uuid])`,
		c.taskID, msg+p.historyText(), nullID(from), s.OriginVia, s.UserID)
	return p, err
}
