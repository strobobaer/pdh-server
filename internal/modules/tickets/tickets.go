package tickets

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"pdh/internal/core/assignees"
	"pdh/internal/core/rowtag"
	"pdh/internal/core/urgency"
	"pdh/internal/core/waitdate"
	"strings"
	"time"

	"pdh/internal/core/addins"
	"pdh/internal/core/duedate"
	"pdh/internal/core/nokctx"
	"pdh/internal/core/origin"
	"pdh/internal/core/synclink"
	"pdh/internal/integrations/nextcloud"
	"pdh/internal/modules/inventory"
	"pdh/pkg/appsettings"
	"pdh/pkg/database"
	"pdh/pkg/middleware"
	"pdh/pkg/response"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rs/zerolog/log"
)

// Priorität und Status
type Priority string
type Status string

const (
	PriorityLow      Priority = "low"
	PriorityMedium   Priority = "medium"
	PriorityHigh     Priority = "high"
	PriorityCritical Priority = "critical"

	StatusOpen       Status = "open"
	StatusInProgress Status = "in_progress"
	StatusPending    Status = "pending"
	StatusResolved   Status = "resolved"
	StatusClosed     Status = "closed"
)

// Ticket - Hauptmodell
type Ticket struct {
	ID               string             `json:"id"`
	Number           int                `json:"number"` // fortlaufende Nummer (TK-0001, Migration 447), vergibt die Datenbank
	Title            string             `json:"title"`
	Description      string             `json:"description"`
	Priority         Priority           `json:"priority"`
	Status           Status             `json:"status"`
	AssignedTo       *string            `json:"assigned_to,omitempty"`
	Assignees        []assignees.Person `json:"assignees,omitempty"` // nur beim Lesen befüllt
	ResponsibleTo    *string            `json:"responsible_to,omitempty"`
	CreatedBy        string             `json:"created_by"`
	InfrastructureID *string            `json:"infrastructure_id,omitempty"`
	RecordImageID    *string            `json:"record_image_attachment_id,omitempty"`
	Tags             []string           `json:"tags"`
	DueDate          *time.Time         `json:"due_date,omitempty"`
	ResolvedAt       *time.Time         `json:"resolved_at,omitempty"`
	ArchivedAt       *time.Time         `json:"archived_at,omitempty"`
	CreatedAt        time.Time          `json:"created_at"`
	UpdatedAt        time.Time          `json:"updated_at"`

	// Kostenstelle (eigenständig, unabhängig von der Infrastruktur)
	CostCenterID     *string `json:"cost_center_id,omitempty"`
	CostCenterNumber string  `json:"cost_center_number,omitempty"`
	CostCenterName   string  `json:"cost_center_name,omitempty"`

	// Pflichtangaben beim Schließen: Maßnahmen-Verlauf + Ersatzteilverwendung
	Resolution    *string `json:"resolution,omitempty"`
	RootCause     *string `json:"root_cause,omitempty"`
	NoPartsNeeded bool    `json:"no_parts_needed,omitempty"`

	// Zugewiesene Gruppe und Alarm-Kennzeichen: Alarm-Tickets (Schwellwerte
	// der Energiedaten) lassen sich nur mit beschriebener Ursache erledigen.
	AssignedGroupID   *string `json:"assigned_group_id,omitempty"`
	RequiresRootCause bool    `json:"requires_root_cause,omitempty"`
	// Herkunft (Migration 202, Paket origin): web, easy, terminal, app, sync, alarm, system; "" = unbekannt
	Origin      string `json:"origin,omitempty"`
	OriginLabel string `json:"origin_label,omitempty"`

	// ReporterName: externer Meldender aus dem Abgleich (Migration 228), "" = keiner.
	ReporterName string `json:"reporter_name,omitempty"`
}

// Kommentar zu einem Ticket
type Comment struct {
	ID        string    `json:"id"`
	TicketID  string    `json:"ticket_id"`
	UserID    string    `json:"user_id"`
	Text      string    `json:"text"`
	CreatedAt time.Time `json:"created_at"`
	UserName  string    `json:"user_name,omitempty"` // nur ListComments
}

// CreateInput
type CreateInput struct {
	Title       string   `json:"title"`
	Description string   `json:"description"`
	Priority    Priority `json:"priority"`
	AssignedTo  *string  `json:"assigned_to,omitempty"`
	// Assignees: alle Zuständigen (die erste ist Hauptzuständiger); ersetzt dann assigned_to.
	Assignees        []string   `json:"assignees,omitempty"`
	ResponsibleTo    *string    `json:"responsible_to,omitempty"`
	InfrastructureID *string    `json:"infrastructure_id,omitempty"`
	Tags             []string   `json:"tags"`
	DueDate          *time.Time `json:"due_date,omitempty"`
	CostCenterID     *string    `json:"cost_center_id,omitempty"`
	AssignedGroupID  *string    `json:"assigned_group_id,omitempty"`
	// RequiresRootCause: Alarm-Ticket, Erledigen nur mit Ursache. Nur intern
	// (Schwellwert-Wächter), nicht über die JSON-Schnittstelle setzbar.
	RequiresRootCause bool `json:"-"`
	// Origin, OriginLabel: Herkunft (Paket origin). Nur intern – jeder Anlege-Weg setzt sie,
	// nie aus der JSON-Schnittstelle.
	Origin      string `json:"-"`
	OriginLabel string `json:"-"`
	// ReporterName: externer Meldender (Abgleich, Migration 228). Nur intern.
	ReporterName string `json:"-"`
	// ConfirmDue: die von Hand gesetzte Fälligkeit darf auf einem freien Tag liegen (Schnittstelle).
	ConfirmDue bool `json:"confirm_due,omitempty"`
	// KeepDue: Fälligkeit nicht auf einen Arbeitstag verlegen (Abgleich, „Anlage steht“). Nur intern.
	KeepDue bool `json:"-"`
	// due: Ergebnis der Handeingabe-Prüfung (CheckDue).
	due duedate.HandResult
}

// ErrRootCauseRequired: Ein Alarm-Ticket ohne Ursache soll erledigt,
// geschlossen, archiviert oder verworfen werden.
var ErrRootCauseRequired = synclink.ErrRootCauseRequired

// Repository
type Repository struct {
	db *pgxpool.Pool
}

func NewRepository(db *pgxpool.Pool) *Repository {
	return &Repository{db: db}
}

func (r *Repository) Create(ctx context.Context, t *Ticket) error {
	return insertTicket(ctx, r.db, t)
}

// CreateTx legt das Ticket in einer laufenden Transaktion an (gleicher Befehl wie Create).
func (r *Repository) CreateTx(ctx context.Context, tx pgx.Tx, t *Ticket) error {
	return insertTicket(ctx, tx, t)
}

// rowQuerier ist Pool oder Transaktion.
type rowQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func insertTicket(ctx context.Context, q rowQuerier, t *Ticket) error {
	tags, _ := json.Marshal(t.Tags)
	query := `
		INSERT INTO tickets (id, title, description, priority, status, assigned_to, responsible_to, created_by, infrastructure_id, due_date, tags, cost_center_id,
			assigned_group_id, requires_root_cause, origin, origin_label, reporter_name)
		VALUES (pdh_uuid_v7(), $1, $2, $3, 'open', $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, NULLIF($15, ''))
		RETURNING id, number, created_at, updated_at`
	return q.QueryRow(ctx, query,
		t.Title, t.Description, t.Priority,
		t.AssignedTo, t.ResponsibleTo, t.CreatedBy, t.InfrastructureID, t.DueDate, tags, t.CostCenterID,
		t.AssignedGroupID, t.RequiresRootCause, t.Origin, t.OriginLabel, t.ReporterName,
	).Scan(&t.ID, &t.Number, &t.CreatedAt, &t.UpdatedAt)
}

func (r *Repository) GetByID(ctx context.Context, id string) (*Ticket, error) {
	t := &Ticket{}
	var tags []byte
	query := `SELECT t.id, t.number, t.title, COALESCE(t.description, ''), t.priority, t.status, t.assigned_to, t.responsible_to,
		t.created_by, t.infrastructure_id, t.record_image_attachment_id, t.due_date, t.resolved_at, t.archived_at, t.created_at, t.updated_at, t.tags,
		t.cost_center_id, COALESCE(cc.number,''), COALESCE(cc.name,''), t.assigned_group_id::text, t.requires_root_cause,
		COALESCE(t.reporter_name, '')
		FROM tickets t
		LEFT JOIN cost_centers cc ON t.cost_center_id = cc.id
		WHERE t.id = $1`
	err := r.db.QueryRow(ctx, query, id).Scan(
		&t.ID, &t.Number, &t.Title, &t.Description, &t.Priority, &t.Status,
		&t.AssignedTo, &t.ResponsibleTo, &t.CreatedBy, &t.InfrastructureID,
		&t.RecordImageID, &t.DueDate, &t.ResolvedAt, &t.ArchivedAt, &t.CreatedAt, &t.UpdatedAt, &tags,
		&t.CostCenterID, &t.CostCenterNumber, &t.CostCenterName, &t.AssignedGroupID, &t.RequiresRootCause,
		&t.ReporterName,
	)
	if err != nil {
		return nil, err
	}
	json.Unmarshal(tags, &t.Tags)
	return t, nil
}

func (r *Repository) List(ctx context.Context, status Status) ([]*Ticket, error) {
	query := `SELECT t.id, t.number, t.title, COALESCE(t.description, ''), t.priority, t.status, t.assigned_to, t.responsible_to,
		t.created_by, t.infrastructure_id, t.due_date, t.archived_at, t.created_at, t.updated_at, t.tags,
		t.cost_center_id, COALESCE(cc.number,''), COALESCE(cc.name,''), t.assigned_group_id::text, t.requires_root_cause,
		COALESCE(t.reporter_name, '')
		FROM tickets t
		LEFT JOIN cost_centers cc ON t.cost_center_id = cc.id`
	args := []interface{}{}
	// Drei Zustände (0.82.102): ohne Angabe die offenen (nicht erledigt, nicht
	// archiviert), "done" = erledigt und noch nicht archiviert, "archive" = archiviert.
	// Seit Erledigen nicht mehr sofort archiviert, genügt „nicht archiviert“ für offen nicht.
	switch status {
	case Status("archive"):
		query += " WHERE t.archived_at IS NOT NULL"
	case Status("done"):
		query += " WHERE t.status IN ('resolved','closed') AND t.archived_at IS NULL"
	case "":
		query += " WHERE t.status NOT IN ('resolved','closed') AND t.archived_at IS NULL"
	default:
		query += " WHERE t.status = $1 AND t.archived_at IS NULL"
		args = append(args, status)
	}
	// Offene: Dringlichkeit (internal/core/urgency) – hoch/kritisch zuerst, dann Fälligkeit; Erledigte und
	// Archivierte nach Priorität, neueste zuerst wie bisher.
	if status == Status("archive") || status == Status("done") {
		query += " ORDER BY CASE t.priority WHEN 'critical' THEN 1 WHEN 'high' THEN 2 WHEN 'medium' THEN 3 ELSE 4 END, t.created_at DESC"
	} else {
		query += " ORDER BY " + urgency.OrderBy("t.priority", "t.due_date", "t.created_at", "t.id")
	}

	rows, err := r.db.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var tickets []*Ticket
	for rows.Next() {
		t := &Ticket{}
		var tags []byte
		err := rows.Scan(
			&t.ID, &t.Number, &t.Title, &t.Description, &t.Priority, &t.Status,
			&t.AssignedTo, &t.ResponsibleTo, &t.CreatedBy, &t.InfrastructureID, &t.DueDate, &t.ArchivedAt,
			&t.CreatedAt, &t.UpdatedAt, &tags,
			&t.CostCenterID, &t.CostCenterNumber, &t.CostCenterName, &t.AssignedGroupID, &t.RequiresRootCause,
			&t.ReporterName,
		)
		if err != nil {
			return nil, err
		}
		json.Unmarshal(tags, &t.Tags)
		tickets = append(tickets, t)
	}
	return tickets, nil
}

func (r *Repository) UpdateStatus(ctx context.Context, id string, status Status, userID string) error {
	// Erledigt setzt nur die Abschlusszeit; archiviert wird nach der Frist im
	// Tageslauf (0.82.102), beim Verwerfen sofort.
	query := `UPDATE tickets SET status=$1, updated_at=NOW()`
	if status == StatusResolved || status == StatusClosed {
		query += ", resolved_at=COALESCE(resolved_at,NOW())"
	}
	query += " FROM nok WHERE id=$2"
	_, err := r.db.Exec(ctx, nokctx.CTE(3)+query, append([]any{status, id}, nokctx.Args(ctx, userID)...)...)
	if err == nil {
		_, _ = r.db.Exec(ctx, `INSERT INTO record_history (ref_type, ref_id, action, field_name, new_value, created_by, message)
			VALUES ('ticket', $1, 'status', 'status', $2, $3, 'Status geändert')`, id, string(status), userID)
	}
	if err == nil && userID != "" {
		notifyTicketLinkerStatus(ctx, id, string(status), userID)
	}
	return err
}

// GetLinkedFaultID liefert die ID der mit diesem Ticket verknuepften
// Stoerung (leer, falls keine verknuepft ist).
func (r *Repository) GetLinkedFaultID(ctx context.Context, ticketID string) (string, error) {
	var id *string
	err := r.db.QueryRow(ctx, `SELECT linked_fault_id::text FROM tickets WHERE id=$1`, ticketID).Scan(&id)
	if err != nil || id == nil {
		return "", err
	}
	return *id, nil
}

// GetLinkedTaskID liefert die ID der mit diesem Ticket verknuepften
// Aufgabe (leer, falls keine verknuepft ist).
func (r *Repository) GetLinkedTaskID(ctx context.Context, ticketID string) (string, error) {
	var id *string
	err := r.db.QueryRow(ctx, `SELECT linked_task_id::text FROM tickets WHERE id=$1`, ticketID).Scan(&id)
	if err != nil || id == nil {
		return "", err
	}
	return *id, nil
}

// SetStatusDirect setzt den Status ohne Pflichtpruefung und OHNE die
// Synchronisation zur verknuepften Stoerung erneut auszuloesen (wird nur
// vom synclink-Paket aufgerufen, um Endlosschleifen zu vermeiden).
func (r *Repository) SetStatusDirect(ctx context.Context, ticketID, status, userID string) error {
	query := `UPDATE tickets SET status=$1, updated_at=NOW()`
	if status == "resolved" || status == "closed" {
		// auch über eine verknüpfte Störung/Aufgabe kein Alarm-Ticket ohne Ursache
		if err := r.RequireRootCause(ctx, ticketID, ""); err != nil {
			return err
		}
		query += `, resolved_at=COALESCE(resolved_at,NOW())` // archiviert erst der Tageslauf
	}
	query += ` FROM nok WHERE id=$2 AND archived_at IS NULL` // Archiviertes wird nie mitgeändert
	_, err := r.db.Exec(ctx, nokctx.CTE(3)+query, append([]any{status, ticketID}, nokctx.Args(ctx, userID)...)...)
	return synclink.LinkedRefused(ctx, r.db, "ticket", ticketID, userID, err)
}

// RequireRootCause ist die eine Prüfung der Ursachen-Pflicht vor dem
// Erledigen, Schließen, Archivieren oder Verwerfen: Bei einem Alarm-Ticket
// (requires_root_cause) muss die übergebene oder die schon gespeicherte
// Ursache Text enthalten, sonst ErrRootCauseRequired.
func (r *Repository) RequireRootCause(ctx context.Context, ticketID, rootCause string) error {
	if strings.TrimSpace(rootCause) != "" {
		return nil
	}
	var missing bool
	err := r.db.QueryRow(ctx, `SELECT requires_root_cause AND btrim(COALESCE(root_cause, '')) = ''
		FROM tickets WHERE id = $1`, ticketID).Scan(&missing)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // unbekanntes Ticket: das Ändern selbst trifft dann nichts
	}
	if err != nil {
		return err
	}
	if missing {
		return ErrRootCauseRequired
	}
	return nil
}

// AddActionDirect erfasst eine Massnahme (wird vom synclink-Paket
// aufgerufen, um eine bei der Stoerung erfasste Massnahme auch beim
// verknuepften Ticket einzutragen).
func (r *Repository) AddActionDirect(ctx context.Context, ticketID, description, userID string) error {
	_, err := r.db.Exec(ctx, `INSERT INTO ticket_actions (id, ticket_id, description, created_by, origin)
		VALUES (pdh_uuid_v7(), $1, $2, $3, NULLIF($4, ''))`,
		ticketID, description, userID, rowtag.Origin(ctx))
	return err
}

// UpdateCostCenter setzt/ändert die Kostenstelle eines bestehenden Tickets.
func (r *Repository) UpdateCostCenter(ctx context.Context, id string, costCenterID *string) error {
	_, err := r.db.Exec(ctx,
		`UPDATE tickets SET cost_center_id=$1, updated_at=NOW() WHERE id=$2`,
		costCenterID, id)
	return err
}

// UpdateDueDate setzt/löscht ausschließlich das Fälligkeitsdatum eines
// Tickets (z.B. per Drag im Dashboard-Zeitstrahl).
func (r *Repository) UpdateDueDate(ctx context.Context, id string, dueDate *time.Time) error {
	_, err := r.db.Exec(ctx,
		`UPDATE tickets SET due_date=$1, updated_at=NOW() WHERE id=$2`,
		dueDate, id)
	return err
}

func (r *Repository) AddComment(ctx context.Context, c *Comment) error {
	return insertComment(ctx, r.db, c)
}

func insertComment(ctx context.Context, q rowQuerier, c *Comment) error {
	query := `INSERT INTO ticket_comments (id, ticket_id, user_id, text, origin)
		VALUES (pdh_uuid_v7(), $1, $2, $3, NULLIF($4, ''))
		RETURNING id, created_at`
	return q.QueryRow(ctx, query, c.TicketID, c.UserID, c.Text, rowtag.Origin(ctx)).
		Scan(&c.ID, &c.CreatedAt)
}

// ListComments: Kommentare eines Tickets, älteste zuerst, mit Namen des Verfassers.
func (r *Repository) ListComments(ctx context.Context, ticketID string) ([]*Comment, error) {
	rows, err := r.db.Query(ctx, `SELECT c.id, c.ticket_id, c.user_id, c.text, c.created_at,
		COALESCE(TRIM(u.first_name || ' ' || u.last_name), '')
		FROM ticket_comments c LEFT JOIN users u ON u.id = c.user_id
		WHERE c.ticket_id = $1 ORDER BY c.created_at`, ticketID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Comment
	for rows.Next() {
		c := &Comment{}
		if err := rows.Scan(&c.ID, &c.TicketID, &c.UserID, &c.Text, &c.CreatedAt, &c.UserName); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// Service
type Service struct {
	repo *Repository
}

func NewService(repo *Repository) *Service {
	globalTicketRepo = repo
	return &Service{repo: repo}
}

var eventBus *addins.EventBus

// SetEventBus verbindet dieses Modul mit dem Add-in-Ereignis-Bus (wird in main.go gesetzt).
func SetEventBus(b *addins.EventBus) { eventBus = b }

var ticketLinker *synclink.Linker
var globalTicketRepo *Repository

// SetLinker verbindet das tickets-Modul mit dem synclink-Paket (wird in
// main.go gesetzt), um Status und Massnahmen mit einer verknuepften
// Stoerung zu synchronisieren.
func SetLinker(l *synclink.Linker) {
	ticketLinker = l
	l.RegisterTicket(
		func(ctx context.Context, ticketID, status, userID string) error {
			return globalTicketRepo.SetStatusDirect(ctx, ticketID, status, userID)
		},
		func(ctx context.Context, ticketID, description, userID string) error {
			return globalTicketRepo.AddActionDirect(ctx, ticketID, description, userID)
		},
		func(ctx context.Context, ticketID string) (string, error) {
			return globalTicketRepo.GetLinkedFaultID(ctx, ticketID)
		},
		func(ctx context.Context, ticketID string) (string, error) {
			return globalTicketRepo.GetLinkedTaskID(ctx, ticketID)
		},
	)
}

// CloseTx schließt das Ticket in der Transaktion tx: dieselben Felder und derselben
// Verlaufseintrag wie UpdateStatus(closed), aber ohne den Weg „Ticket lösen“ (z. B. APP-Ticket).
// Der Aufrufer ruft nach dem Commit Service.AfterClose.
func (r *Repository) CloseTx(ctx context.Context, tx pgx.Tx, id, userID string) error {
	if _, err := tx.Exec(ctx, nokctx.CTE(2)+`UPDATE tickets SET status = 'closed', updated_at = NOW(), resolved_at = COALESCE(resolved_at, NOW())
		FROM nok WHERE id = $1::uuid`, append([]any{id}, nokctx.Args(ctx, userID)...)...); err != nil {
		return database.Refused(err)
	}
	_, err := tx.Exec(ctx, `INSERT INTO record_history (ref_type, ref_id, action, field_name, new_value, created_by, message)
		VALUES ('ticket', $1::uuid, 'status', 'status', 'closed', $2::uuid, 'Status geändert')`, id, userID)
	return err
}

// CloseTx: siehe Repository.CloseTx.
func (s *Service) CloseTx(ctx context.Context, tx pgx.Tx, id, userID string) error {
	return s.repo.CloseTx(ctx, tx, id, userID)
}

// AfterClose meldet den Statuswechsel nach dem Commit an die Verknüpfungen (synclink).
func (s *Service) AfterClose(ctx context.Context, id, userID string) {
	notifyTicketLinkerStatus(ctx, id, string(StatusClosed), userID)
}

// notifyTicketLinkerStatus ruft den synclink-Hook auf (falls gesetzt).
func notifyTicketLinkerStatus(ctx context.Context, ticketID, status, userID string) {
	if ticketLinker != nil {
		ticketLinker.OnTicketStatusChanged(ctx, ticketID, status, userID)
	}
}

func (s *Service) Create(ctx context.Context, in *CreateInput, createdBy string) (*Ticket, error) {
	var ids []string
	if len(in.Assignees) > 0 {
		var err error
		if ids, err = assignees.Check(ctx, s.repo.db, in.Assignees); err != nil {
			return nil, err
		}
		if len(ids) > 0 {
			in.AssignedTo = &ids[0]
		}
	}
	t := s.newTicket(ctx, in, createdBy)
	if len(ids) > 1 || in.due.Confirmed {
		// Vorgang und Liste in einer Transaktion: bei einem Fehler bleibt nichts Halbes zurück,
		// das beim erneuten Senden doppelt angelegt würde.
		if err := pgx.BeginFunc(ctx, s.repo.db, func(tx pgx.Tx) error {
			if err := s.repo.CreateTx(ctx, tx, t); err != nil {
				return err
			}
			if len(ids) > 1 {
				if _, err := assignees.Set(ctx, tx, assignees.Ticket, t.ID, ids, createdBy); err != nil {
					return err
				}
			}
			return duedate.Remember(ctx, tx, duedate.Ticket, t.ID, in.due, createdBy)
		}); err != nil {
			return nil, err
		}
	} else if err := s.repo.Create(ctx, t); err != nil {
		return t, err
	}
	s.workday(ctx, s.repo.db, t, in)
	s.AfterCreate(t)
	return t, nil
}

// CheckDue prüft die von Hand eingegebene Fälligkeit vor dem Anlegen (*duedate.FreeDayError = Rückfrage).
func (s *Service) CheckDue(ctx context.Context, in *CreateInput, a duedate.Answer) error {
	if in.DueDate == nil {
		return nil
	}
	// erst die Zuständigen prüfen, dann den Kalender (sonst ließen sich fremde Abwesenheiten abfragen)
	people := []string{}
	switch {
	case len(in.Assignees) > 0:
		checked, err := assignees.Check(ctx, s.repo.db, in.Assignees)
		if err != nil {
			return err
		}
		people = checked
	case in.AssignedTo != nil && *in.AssignedTo != "":
		// eine inaktive Hauptperson wird angenommen wie bisher – ihre Abwesenheit zählt nicht, der Kalender schon
		checked, err := assignees.Check(ctx, s.repo.db, []string{*in.AssignedTo})
		switch {
		case err == nil:
			people = checked
		case !errors.Is(err, assignees.ErrUnknownUser):
			return err
		}
	}
	res, err := duedate.Hand(ctx, s.repo.db, duedate.HandInput{RefType: duedate.Ticket, People: people, Day: *in.DueDate,
		Exempt: in.KeepDue}, a)
	if err != nil {
		return err
	}
	if !res.Day.Equal(duedate.Day(*in.DueDate)) {
		day, _ := time.Parse("2006-01-02", res.Day.Format("2006-01-02"))
		in.DueDate = &day
	}
	in.due = res
	return nil
}

// workday: nach dem Anlegen die Fälligkeit auf einen Arbeitstag legen (bestätigte sind schon gemerkt).
func (s *Service) workday(ctx context.Context, db interface {
	duedate.Execer
	duedate.Beginner
}, t *Ticket, in *CreateInput) {
	switch {
	case in.KeepDue, in.due.Confirmed:
	default:
		if day, ok := duedate.Apply(ctx, db, duedate.Ticket, t.ID, true); ok && t.DueDate != nil {
			moved := duedate.OnDay(*t.DueDate, day)
			t.DueDate = &moved
		}
	}
}

// CreateInTx legt das Ticket wie Create an, aber in der Transaktion tx des
// Aufrufers (z. B. Abgleich: Ticket und Herkunftseintrag gemeinsam). Ereignis
// und Deck-Abgleich laufen hier NICHT: der Aufrufer ruft nach dem Commit
// AfterCreate auf.
func (s *Service) CreateInTx(ctx context.Context, tx pgx.Tx, in *CreateInput, createdBy string) (*Ticket, error) {
	t := s.newTicket(ctx, in, createdBy)
	if err := s.repo.CreateTx(ctx, tx, t); err != nil {
		return t, err
	}
	if err := duedate.Remember(ctx, tx, duedate.Ticket, t.ID, in.due, createdBy); err != nil {
		return t, err
	}
	s.workday(ctx, tx, t, in)
	return t, nil
}

// AfterCreate erledigt, was nach dem Anlegen eines Tickets folgt (Ereignis
// "ticket.created", Deck-Abgleich). Create ruft es selbst auf.
func (s *Service) AfterCreate(t *Ticket) {
	if eventBus != nil {
		eventBus.Publish("ticket.created", map[string]interface{}{
			"id": t.ID, "title": t.Title, "priority": string(t.Priority), "created_by": t.CreatedBy,
		})
	}
	s.syncTicketToDeckAsync(t)
}

// newTicket baut das Ticket aus der Eingabe samt Vorgabe-Fälligkeit.
func (s *Service) newTicket(ctx context.Context, in *CreateInput, createdBy string) *Ticket {
	o, label := origin.Clean(in.Origin, in.OriginLabel)
	dueDate := in.DueDate
	if dueDate == nil {
		days := appsettings.GetInt(ctx, s.repo.db, appsettings.KeyDefaultDueDaysTicket, appsettings.DefaultDueDaysFallback)
		due := time.Now().AddDate(0, 0, days)
		dueDate = &due
	}
	return &Ticket{
		Title:            in.Title,
		Description:      in.Description,
		Priority:         in.Priority,
		AssignedTo:       in.AssignedTo,
		ResponsibleTo:    in.ResponsibleTo,
		CreatedBy:        createdBy,
		InfrastructureID: in.InfrastructureID,
		Tags:             in.Tags,
		DueDate:          dueDate,
		CostCenterID:     in.CostCenterID,

		AssignedGroupID:   in.AssignedGroupID,
		RequiresRootCause: in.RequiresRootCause,
		Origin:            o,
		OriginLabel:       label,
		ReporterName:      in.ReporterName,
	}
}

func (s *Service) syncTicketToDeckAsync(t *Ticket) {
	deck := nextcloud.DeckClientFromEnv()
	if !deck.Enabled() {
		log.Debug().Str("ticket_id", t.ID).Str("title", t.Title).Msg("nextcloud deck ticket-sync deaktiviert")
		return
	}

	due := ""
	if t.DueDate != nil {
		due = t.DueDate.Format(time.RFC3339)
	}

	input := nextcloud.DeckCardInput{
		RefType:     "ticket",
		RefID:       t.ID,
		Title:       "Ticket: " + t.Title,
		Description: t.Description,
		Priority:    string(t.Priority),
		DueDate:     due,
	}

	go func(ticketID, title string, cardInput nextcloud.DeckCardInput) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()

		card, err := deck.CreateTicketCard(ctx, cardInput)
		if err != nil {
			log.Error().Err(err).Str("ticket_id", ticketID).Str("title", title).Msg("nextcloud deck ticket-karte erstellen fehlgeschlagen")
			return
		}
		if card != nil {
			log.Info().Str("ticket_id", ticketID).Int("deck_card_id", card.ID).Msg("nextcloud deck ticket-karte erstellt")
		}
	}(t.ID, t.Title, input)
}

func (s *Service) GetByID(ctx context.Context, id string) (*Ticket, error) {
	t, err := s.repo.GetByID(ctx, id)
	if err != nil {
		return t, err
	}
	m, err := assignees.Load(ctx, s.repo.db, assignees.Ticket, []string{t.ID})
	t.Assignees = m[t.ID]
	return t, err
}

func (s *Service) List(ctx context.Context, status Status) ([]*Ticket, error) {
	return s.repo.List(ctx, status)
}

func (s *Service) UpdateStatus(ctx context.Context, id string, status Status, userID string) error {
	if status == StatusResolved || status == StatusClosed {
		if err := s.repo.RequireRootCause(ctx, id, ""); err != nil {
			return err
		}
		return fmt.Errorf(`bitte das Ticket über "Ticket lösen" abschließen, nicht über die Status-Auswahl`)
	}
	return s.repo.UpdateStatus(ctx, id, status, userID)
}

// RequireRootCause prüft die Ursachen-Pflicht eines Alarm-Tickets (siehe
// Repository.RequireRootCause), z. B. bevor Zeit oder Maßnahmen gespeichert werden.
func (s *Service) RequireRootCause(ctx context.Context, id, rootCause string) error {
	return s.repo.RequireRootCause(ctx, id, rootCause)
}

func (s *Service) UpdateCostCenter(ctx context.Context, id string, costCenterID *string) error {
	return s.repo.UpdateCostCenter(ctx, id, costCenterID)
}

// UpdateDueDate setzt/löscht das Fälligkeitsdatum eines Tickets (z.B. per
// Drag im Dashboard-Zeitstrahl). dueDate == nil löscht es wieder.
func (s *Service) UpdateDueDate(ctx context.Context, id string, dueDate *time.Time) error {
	return s.repo.UpdateDueDate(ctx, id, dueDate)
}

// updateDueDateHand: Handeingabe samt Merker in einer Transaktion (Zeilensperre durch das UPDATE).
func (s *Service) updateDueDateHand(ctx context.Context, id string, dueDate *time.Time, check duedate.HandResult, userID string) error {
	if check.Same() {
		return nil
	}
	return pgx.BeginFunc(ctx, s.repo.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE tickets SET due_date=$1, updated_at=NOW() WHERE id=$2`, dueDate, id); err != nil {
			return err
		}
		return duedate.Remember(ctx, tx, duedate.Ticket, id, check, userID)
	})
}

func (s *Service) AddComment(ctx context.Context, ticketID, userID, text string) (*Comment, error) {
	c := &Comment{TicketID: ticketID, UserID: userID, Text: text}
	return c, s.repo.AddComment(ctx, c)
}

// AddCommentTx legt den Kommentar wie AddComment an, aber in der Transaktion
// tx des Aufrufers (z. B. Schwellwert-Wächter: Kommentar und Alarm-Zustand gemeinsam).
func (s *Service) AddCommentTx(ctx context.Context, tx pgx.Tx, ticketID, userID, text string) (*Comment, error) {
	c := &Comment{TicketID: ticketID, UserID: userID, Text: text}
	return c, insertComment(ctx, tx, c)
}

func (s *Service) ListComments(ctx context.Context, ticketID string) ([]*Comment, error) {
	return s.repo.ListComments(ctx, ticketID)
}

// Handler
type Handler struct {
	svc *Service
	// PendingPartAllowed: Material am Vorgang reservieren und entfernen (internal/web/record_material.go);
	// nicht verdrahtet = niemand darf es.
	PendingPartAllowed inventory.PendingPartCheck
}

func NewHandler(svc *Service) *Handler {
	return &Handler{svc: svc}
}

func (h *Handler) Routes(jwtSecret string) chi.Router {
	r := chi.NewRouter()
	r.Use(middleware.Auth(jwtSecret))

	r.Get("/", h.List)
	r.Post("/", h.Create)
	r.Get("/{id}", h.GetByID)
	r.Post("/{id}/status", h.UpdateStatus)
	r.Post("/{id}/cost-center", h.UpdateCostCenter)
	r.Post("/{id}/due-date", h.UpdateDueDate)
	r.Post("/{id}/comments", h.AddComment)
	r.Post("/{id}/resolve", h.Resolve)
	r.Post("/{id}/actions", h.AddAction)
	r.Get("/{id}/actions", h.GetActions)
	r.Delete("/{id}/actions/{actionID}", h.DeleteAction)
	r.Get("/{id}/parts-usage", h.GetPartsUsage)
	r.Post("/{id}/pending-parts", h.AddPendingPart)
	r.Get("/{id}/pending-parts", h.GetPendingParts)
	r.Delete("/{id}/pending-parts/{partItemID}", h.DeletePendingPart)

	return r
}

func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	status := Status(r.URL.Query().Get("status"))
	tickets, err := h.svc.List(r.Context(), status)
	if err != nil {
		response.Error(w, http.StatusInternalServerError, err.Error())
		return
	}
	response.JSON(w, http.StatusOK, tickets)
}

func (h *Handler) Create(w http.ResponseWriter, r *http.Request) {
	var in CreateInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		response.Error(w, http.StatusBadRequest, "ungültige eingabe")
		return
	}
	if response.Refused(w, response.Need("title", in.Title, "Bitte einen Titel angeben")) {
		return
	}
	userID, _ := r.Context().Value(middleware.UserIDKey).(string)
	if err := h.svc.CheckDue(r.Context(), &in, duedate.AnswerFrom(r, in.ConfirmDue)); duedate.WriteFreeDay(w, err) {
		return
	} else if err != nil {
		if errors.Is(err, assignees.ErrTooMany) || errors.Is(err, assignees.ErrUnknownUser) {
			response.Error(w, http.StatusBadRequest, err.Error())
		} else {
			response.Error(w, http.StatusInternalServerError, database.UserError(err).Error())
		}
		return
	}
	ticket, err := h.svc.Create(r.Context(), &in, userID)
	if err != nil {
		code := http.StatusInternalServerError
		if errors.Is(err, assignees.ErrTooMany) || errors.Is(err, assignees.ErrUnknownUser) {
			code = http.StatusBadRequest
		}
		response.Error(w, code, err.Error())
		return
	}
	response.JSON(w, http.StatusCreated, ticket)
}

func (h *Handler) GetByID(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	ticket, err := h.svc.GetByID(r.Context(), id)
	if err != nil {
		response.Error(w, http.StatusNotFound, "ticket nicht gefunden")
		return
	}
	response.JSON(w, http.StatusOK, ticket)
}

func (h *Handler) UpdateStatus(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var in struct {
		Status Status `json:"status"`
		// Wiedervorlage bei „pending“, freiwillig
		WaitUntil  string `json:"wait_until"`
		WaitReason string `json:"wait_reason"`
		ConfirmDue bool   `json:"confirm_due"` // freier Tag ausdrücklich bestätigt
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		response.Error(w, http.StatusBadRequest, "ungültige eingabe")
		return
	}
	var until time.Time
	var reason string
	if in.Status == "pending" {
		var werr error
		if until, reason, werr = waitdate.Parse(in.WaitUntil, in.WaitReason, false, time.Now()); werr != nil {
			response.Error(w, http.StatusBadRequest, werr.Error())
			return
		}
	}
	// freier Tag als Wiedervorlage: Rückfrage vor jeder Änderung
	var check duedate.HandResult
	if !until.IsZero() {
		var err error
		check, err = duedate.Hand(r.Context(), h.svc.repo.db, duedate.HandInput{RefType: duedate.WaitTicket, ID: id, Day: until}, duedate.AnswerFrom(r, in.ConfirmDue))
		if duedate.WriteFreeDay(w, err) {
			return
		}
		if y, m, d := check.Day.Date(); !check.Day.Equal(duedate.Day(until)) {
			until = time.Date(y, m, d, 0, 0, 0, 0, until.Location())
		}
	}
	userID, _ := r.Context().Value(middleware.UserIDKey).(string)
	if err := h.svc.UpdateStatus(r.Context(), id, in.Status, userID); err != nil {
		response.Error(w, errStatus(err), err.Error())
		return
	}
	if err := pgx.BeginFunc(r.Context(), h.svc.repo.db, func(tx pgx.Tx) error {
		if err := waitdate.Set(r.Context(), tx, "tickets", id, until, reason, userID); err != nil {
			return err
		}
		return duedate.Remember(r.Context(), tx, duedate.WaitTicket, id, check, userID)
	}); err != nil {
		response.Fail(w, http.StatusInternalServerError, err)
		return
	}
	response.JSON(w, http.StatusOK, map[string]string{"status": string(in.Status)})
}

// errStatus: fehlende Ursache ist eine Eingabe des Anwenders (400), sonst 500 wie bisher.
func errStatus(err error) int {
	if errors.Is(err, ErrRootCauseRequired) {
		return http.StatusBadRequest
	}
	return http.StatusInternalServerError
}

// UpdateCostCenter akzeptiert sowohl JSON (für die JS-Fetch-Formulare in
// tickets.gohtml) als auch normale Formulardaten (für htmx-Formulare wie in
// ticket_detail.gohtml).
func (h *Handler) UpdateDueDate(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var in struct {
		DueDate    string `json:"due_date"`
		ConfirmDue bool   `json:"confirm_due"`
	}
	if strings.Contains(r.Header.Get("Content-Type"), "application/json") {
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			response.Error(w, http.StatusBadRequest, "ungültige eingabe")
			return
		}
	} else {
		if err := r.ParseForm(); err != nil {
			response.Error(w, http.StatusBadRequest, "ungültige eingabe")
			return
		}
		in.DueDate = r.FormValue("due_date")
		in.ConfirmDue = r.FormValue("confirm_due") == "1"
	}
	var dueDate *time.Time
	if in.DueDate != "" {
		parsed, err := time.Parse("2006-01-02", in.DueDate)
		if err != nil {
			response.Error(w, http.StatusBadRequest, "ungültiges datum")
			return
		}
		dueDate = &parsed
	}
	var check duedate.HandResult
	if dueDate != nil {
		res, err := duedate.Hand(r.Context(), h.svc.repo.db, duedate.HandInput{RefType: duedate.Ticket, ID: id, Day: *dueDate},
			duedate.AnswerFrom(r, in.ConfirmDue))
		if duedate.WriteFreeDay(w, err) {
			return
		}
		day, _ := time.Parse("2006-01-02", res.Day.Format("2006-01-02"))
		dueDate, check = &day, res
	}
	userID, _ := r.Context().Value(middleware.UserIDKey).(string)
	if err := h.svc.updateDueDateHand(r.Context(), id, dueDate, check, userID); err != nil {
		response.Error(w, http.StatusInternalServerError, database.UserError(err).Error())
		return
	}
	response.JSON(w, http.StatusOK, map[string]string{"status": "gespeichert"})
}

func (h *Handler) UpdateCostCenter(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var costCenterID *string

	if strings.Contains(r.Header.Get("Content-Type"), "application/json") {
		var in struct {
			CostCenterID *string `json:"cost_center_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			response.Error(w, http.StatusBadRequest, "ungültige eingabe")
			return
		}
		costCenterID = in.CostCenterID
	} else {
		if err := r.ParseForm(); err != nil {
			response.Error(w, http.StatusBadRequest, "ungültige eingabe")
			return
		}
		if v := r.FormValue("cost_center_id"); v != "" {
			costCenterID = &v
		}
	}

	if err := h.svc.UpdateCostCenter(r.Context(), id, costCenterID); err != nil {
		response.Error(w, http.StatusInternalServerError, err.Error())
		return
	}
	response.JSON(w, http.StatusOK, map[string]string{"status": "aktualisiert"})
}

func (h *Handler) AddComment(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var in struct {
		Text string `json:"text"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		response.Error(w, http.StatusBadRequest, "ungültige eingabe")
		return
	}
	userID, _ := r.Context().Value(middleware.UserIDKey).(string)
	comment, err := h.svc.AddComment(r.Context(), id, userID, in.Text)
	if err != nil {
		response.Error(w, http.StatusInternalServerError, err.Error())
		return
	}
	response.JSON(w, http.StatusCreated, comment)
}

// UpdateStatusFrom wechselt zwischen offenen Status nur, wenn der Status noch
// „from“ ist und das Ticket nicht archiviert (Board per Ziehen, Wettlaufschutz).
// changed = false: inzwischen geändert, nichts geschrieben. Danach Verlauf und
// Abgleich verknüpfter Vorgänge wie UpdateStatus. Abschließen nur über Resolve.
func (s *Service) UpdateStatusFrom(ctx context.Context, id, from string, status Status, userID string) (bool, error) {
	changed, err := s.UpdateStatusIn(ctx, s.repo.db, id, from, status, userID)
	if changed {
		s.StatusChanged(ctx, id, status, userID)
	}
	return changed, err
}

// UpdateStatusIn schreibt den Wechsel wie UpdateStatusFrom über db – auch in einer Transaktion des
// Aufrufers. Nach dem Commit StatusChanged aufrufen.
func (s *Service) UpdateStatusIn(ctx context.Context, db statusExec, id, from string, status Status, userID string) (bool, error) {
	if status == StatusResolved || status == StatusClosed {
		return false, fmt.Errorf(`bitte das Ticket über "Ticket lösen" abschließen, nicht über die Status-Auswahl`)
	}
	tag, err := db.Exec(ctx, nokctx.CTE(4)+`UPDATE tickets SET status=$1, updated_at=NOW()
		FROM nok WHERE id=$2::uuid AND status::text=$3 AND archived_at IS NULL`,
		append([]any{status, id, from}, nokctx.Args(ctx, userID)...)...)
	if err != nil || tag.RowsAffected() != 1 {
		return false, err
	}
	_, _ = db.Exec(ctx, `INSERT INTO record_history (ref_type, ref_id, action, field_name, old_value, new_value, created_by, message)
		VALUES ('ticket', $1, 'status', 'status', $2, $3, $4, 'Status geändert')`, id, from, string(status), userID)
	return true, nil
}

type statusExec interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

// StatusChanged: Abgleich verknüpfter Vorgänge nach einem Statuswechsel.
func (s *Service) StatusChanged(ctx context.Context, id string, status Status, userID string) {
	if userID != "" {
		notifyTicketLinkerStatus(ctx, id, string(status), userID)
	}
}
