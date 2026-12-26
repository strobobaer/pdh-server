package synclink

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/rs/zerolog/log"

	"pdh/pkg/database"
)

// Linker verbindet Stoerungen, Tickets und Aufgaben untereinander, ohne
// dass die Module sich gegenseitig importieren muessen. Jedes Modul
// registriert beim Start (main.go) seine Callback-Funktionen; Linker ruft
// diese bei Statusaenderungen bzw. neuen Massnahmen der jeweils anderen
// Seite auf. Alle Spiegel-Aufrufe schreiben DIREKT in die Datenbank (nicht
// ueber die normale Service-Methode), damit keine Endlosschleife entsteht.
type Linker struct {
	faultSetStatusDirect   func(ctx context.Context, faultID, status, userID string) error
	faultAddActionDirect   func(ctx context.Context, faultID, description, userID string) error
	faultGetLinkedTicketID func(ctx context.Context, faultID string) (string, error)
	faultGetLinkedTaskID   func(ctx context.Context, faultID string) (string, error)

	ticketSetStatusDirect  func(ctx context.Context, ticketID, status, userID string) error
	ticketAddActionDirect  func(ctx context.Context, ticketID, description, userID string) error
	ticketGetLinkedFaultID func(ctx context.Context, ticketID string) (string, error)
	ticketGetLinkedTaskID  func(ctx context.Context, ticketID string) (string, error)

	taskSetStatusDirect   func(ctx context.Context, taskID, status, userID string) error
	taskAddActionDirect   func(ctx context.Context, taskID, description, userID string) error
	taskGetLinkedFaultID  func(ctx context.Context, taskID string) (string, error)
	taskGetLinkedTicketID func(ctx context.Context, taskID string) (string, error)
}

func New() *Linker {
	return &Linker{}
}

// ── Registrierung ──────────────────────────────────────────────

func (l *Linker) RegisterFault(
	setStatusDirect func(ctx context.Context, faultID, status, userID string) error,
	addActionDirect func(ctx context.Context, faultID, description, userID string) error,
	getLinkedTicketID func(ctx context.Context, faultID string) (string, error),
	getLinkedTaskID func(ctx context.Context, faultID string) (string, error),
) {
	l.faultSetStatusDirect = setStatusDirect
	l.faultAddActionDirect = addActionDirect
	l.faultGetLinkedTicketID = getLinkedTicketID
	l.faultGetLinkedTaskID = getLinkedTaskID
}

func (l *Linker) RegisterTicket(
	setStatusDirect func(ctx context.Context, ticketID, status, userID string) error,
	addActionDirect func(ctx context.Context, ticketID, description, userID string) error,
	getLinkedFaultID func(ctx context.Context, ticketID string) (string, error),
	getLinkedTaskID func(ctx context.Context, ticketID string) (string, error),
) {
	l.ticketSetStatusDirect = setStatusDirect
	l.ticketAddActionDirect = addActionDirect
	l.ticketGetLinkedFaultID = getLinkedFaultID
	l.ticketGetLinkedTaskID = getLinkedTaskID
}

func (l *Linker) RegisterTask(
	setStatusDirect func(ctx context.Context, taskID, status, userID string) error,
	addActionDirect func(ctx context.Context, taskID, description, userID string) error,
	getLinkedFaultID func(ctx context.Context, taskID string) (string, error),
	getLinkedTicketID func(ctx context.Context, taskID string) (string, error),
) {
	l.taskSetStatusDirect = setStatusDirect
	l.taskAddActionDirect = addActionDirect
	l.taskGetLinkedFaultID = getLinkedFaultID
	l.taskGetLinkedTicketID = getLinkedTicketID
}

// ── Status-Uebersetzung ────────────────────────────────────────
// Ticket und Aufgabe nutzen das gleiche Vokabular (open/in_progress/
// resolved/closed), daher 1:1 durchreichen. Stoerung hat eigenes
// Vokabular (detected/analyzing/in_progress/resolved/closed).

// FaultToTicketStatus setzt einen Störungsstatus in den Status von Ticket
// bzw. Aufgabe um ("" = unbekannt).
func FaultToTicketStatus(status string) string {
	switch status {
	case "detected":
		return "open"
	case "analyzing", "in_progress":
		return "in_progress"
	case "pending":
		return "pending"
	case "resolved":
		return "resolved"
	case "closed":
		return "closed"
	}
	return ""
}

// TicketToFaultStatus setzt einen Ticket- bzw. Aufgabenstatus in den
// Störungsstatus um ("" = unbekannt).
func TicketToFaultStatus(status string) string {
	switch status {
	case "open":
		return "detected"
	case "in_progress":
		return "in_progress"
	case "pending":
		return "pending"
	case "resolved":
		return "resolved"
	case "closed":
		return "closed"
	}
	return ""
}

func passthroughStatus(status string) string {
	switch status {
	case "open", "in_progress", "pending", "resolved", "closed":
		return status
	}
	return ""
}

// ── Aufrufe von Fault ────────────────────────────────────────

func (l *Linker) OnFaultStatusChanged(ctx context.Context, faultID, status, userID string) {
	mapped := FaultToTicketStatus(status)
	if mapped == "" {
		return
	}
	if l.faultGetLinkedTicketID != nil && l.ticketSetStatusDirect != nil {
		if id, err := l.faultGetLinkedTicketID(ctx, faultID); err == nil && id != "" {
			l.setTicketStatus(ctx, id, mapped, userID)
		}
	}
	if l.faultGetLinkedTaskID != nil && l.taskSetStatusDirect != nil {
		if id, err := l.faultGetLinkedTaskID(ctx, faultID); err == nil && id != "" {
			_ = l.taskSetStatusDirect(ctx, id, mapped, userID)
		}
	}
}

func (l *Linker) OnFaultActionAdded(ctx context.Context, faultID, description, userID string) {
	if l.faultGetLinkedTicketID != nil && l.ticketAddActionDirect != nil {
		if id, err := l.faultGetLinkedTicketID(ctx, faultID); err == nil && id != "" {
			_ = l.ticketAddActionDirect(ctx, id, description, userID)
		}
	}
	if l.faultGetLinkedTaskID != nil && l.taskAddActionDirect != nil {
		if id, err := l.faultGetLinkedTaskID(ctx, faultID); err == nil && id != "" {
			_ = l.taskAddActionDirect(ctx, id, description, userID)
		}
	}
}

// ── Aufrufe von Ticket ───────────────────────────────────────

func (l *Linker) OnTicketStatusChanged(ctx context.Context, ticketID, status, userID string) {
	if l.ticketGetLinkedFaultID != nil && l.faultSetStatusDirect != nil {
		if mapped := TicketToFaultStatus(status); mapped != "" {
			if id, err := l.ticketGetLinkedFaultID(ctx, ticketID); err == nil && id != "" {
				_ = l.faultSetStatusDirect(ctx, id, mapped, userID)
			}
		}
	}
	if l.ticketGetLinkedTaskID != nil && l.taskSetStatusDirect != nil {
		if mapped := passthroughStatus(status); mapped != "" {
			if id, err := l.ticketGetLinkedTaskID(ctx, ticketID); err == nil && id != "" {
				_ = l.taskSetStatusDirect(ctx, id, mapped, userID)
			}
		}
	}
}

func (l *Linker) OnTicketActionAdded(ctx context.Context, ticketID, description, userID string) {
	if l.ticketGetLinkedFaultID != nil && l.faultAddActionDirect != nil {
		if id, err := l.ticketGetLinkedFaultID(ctx, ticketID); err == nil && id != "" {
			_ = l.faultAddActionDirect(ctx, id, description, userID)
		}
	}
	if l.ticketGetLinkedTaskID != nil && l.taskAddActionDirect != nil {
		if id, err := l.ticketGetLinkedTaskID(ctx, ticketID); err == nil && id != "" {
			_ = l.taskAddActionDirect(ctx, id, description, userID)
		}
	}
}

// ── Aufrufe von Task ─────────────────────────────────────────

func (l *Linker) OnTaskStatusChanged(ctx context.Context, taskID, status, userID string) {
	if l.taskGetLinkedFaultID != nil && l.faultSetStatusDirect != nil {
		if mapped := TicketToFaultStatus(status); mapped != "" {
			if id, err := l.taskGetLinkedFaultID(ctx, taskID); err == nil && id != "" {
				_ = l.faultSetStatusDirect(ctx, id, mapped, userID)
			}
		}
	}
	if l.taskGetLinkedTicketID != nil && l.ticketSetStatusDirect != nil {
		if mapped := passthroughStatus(status); mapped != "" {
			if id, err := l.taskGetLinkedTicketID(ctx, taskID); err == nil && id != "" {
				l.setTicketStatus(ctx, id, mapped, userID)
			}
		}
	}
}

func (l *Linker) OnTaskActionAdded(ctx context.Context, taskID, description, userID string) {
	if l.taskGetLinkedFaultID != nil && l.faultAddActionDirect != nil {
		if id, err := l.taskGetLinkedFaultID(ctx, taskID); err == nil && id != "" {
			_ = l.faultAddActionDirect(ctx, id, description, userID)
		}
	}
	if l.taskGetLinkedTicketID != nil && l.ticketAddActionDirect != nil {
		if id, err := l.taskGetLinkedTicketID(ctx, taskID); err == nil && id != "" {
			_ = l.ticketAddActionDirect(ctx, id, description, userID)
		}
	}
}

// ErrRootCauseRequired: Das Ticket verweigert das Erledigen, weil bei einem
// Alarm-Ticket die Ursache fehlt. tickets.ErrRootCauseRequired ist derselbe Wert
// (synclink darf tickets nicht importieren).
var ErrRootCauseRequired = errors.New("Bitte beschreiben, warum der Alarm kam (Feld Ursache).")

// LinkedRefused: Antwort der SetStatusDirect-Wege. Lehnt ein Datenbank-Auslöser ab (an einem
// Lagerort des verknüpften Vorgangs läuft eine Inventur, seine Reservierungen gehen also noch nicht
// zurück), bleibt dieser Vorgang offen. Der auslösende ist da schon erledigt und bekommt keinen
// Fehler mehr zu sehen – deshalb steht der Grund im Verlauf des verknüpften. Die Reservierung
// bleibt, jemand schließt ihn nach der Inventur.
func LinkedRefused(ctx context.Context, db interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}, refType, id, userID string, err error) error {
	err = database.Refused(err)
	if !database.IsRefusal(err) {
		return err
	}
	log.Warn().Err(err).Str("typ", refType).Str("id", id).Msg("synclink: verknüpfter Vorgang bleibt offen")
	if _, herr := db.Exec(ctx, `INSERT INTO record_history (ref_type, ref_id, action, message, created_by)
		VALUES ($1, $2::uuid, 'still_open', $3, NULLIF($4, '')::uuid)`, refType, id,
		"Verknüpfter Vorgang ist erledigt, dieser bleibt offen: "+err.Error(), userID); herr != nil {
		log.Error().Err(herr).Str("typ", refType).Str("id", id).Msg("synclink: verlauf schreiben")
	}
	return err
}

// setTicketStatus gibt den Status an das verknüpfte Ticket weiter. Verweigert das
// Ticket den Wechsel, weil bei einem Alarm-Ticket die Ursache fehlt, wird das
// protokolliert, statt es stillschweigend zu verwerfen.
func (l *Linker) setTicketStatus(ctx context.Context, ticketID, status, userID string) {
	err := l.ticketSetStatusDirect(ctx, ticketID, status, userID)
	if err != nil && errors.Is(err, ErrRootCauseRequired) {
		log.Info().Err(err).Str("ticket", ticketID).Str("status", status).Msg("synclink: Ticket-Status nicht übernommen, Ursache fehlt")
	} else if err != nil {
		log.Warn().Err(err).Str("ticket", ticketID).Str("status", status).Msg("synclink: Ticket-Status nicht übernommen")
	}
}
