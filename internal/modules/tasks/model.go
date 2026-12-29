package tasks

import (
	"context"
	"encoding/json"
	"pdh/internal/core/assignees"
	"pdh/internal/core/urgency"
	"pdh/internal/modules/attachments"
	"pdh/pkg/middleware"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/internal/core/duedate"
	"pdh/internal/core/tooling"
	"pdh/pkg/database"
)

type Priority string
type Status string

const (
	PrioLow      Priority = "low"
	PrioMedium   Priority = "medium"
	PrioHigh     Priority = "high"
	PrioCritical Priority = "critical"

	StatusOpen       Status = "open"
	StatusInProgress Status = "in_progress"
	StatusPending    Status = "pending" // wartet
	StatusResolved   Status = "resolved"
	StatusClosed     Status = "closed"
)

// Assignee ist ein einzelner Eintrag der Mehrfach-Zuweisung einer
// Aufgabe (task_assignees) - anders als ResponsibleTo (genau eine
// Person, die Verantwortung traegt) koennen einer Aufgabe beliebig
// viele Assignees zugewiesen sein (z.B. ein Team arbeitet gemeinsam
// daran).
type Assignee struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type Task struct {
	ID               string             `json:"id"`
	Number           int                `json:"number"` // fortlaufende Nummer (AU-0001, Migration 447)
	Title            string             `json:"title"`
	Description      string             `json:"description,omitempty"`
	Status           Status             `json:"status"`
	Priority         Priority           `json:"priority"`
	ResponsibleTo    *string            `json:"responsible_to,omitempty"`
	DueDate          *time.Time         `json:"due_date,omitempty"`
	StartDate        *time.Time         `json:"start_date,omitempty"`
	ProjectID        *string            `json:"project_id,omitempty"`
	InfrastructureID *string            `json:"infrastructure_id,omitempty"`
	Color            string             `json:"color,omitempty"`
	due              duedate.HandResult // beim Anlegen: Handeingabe, wird mit gespeichert
	LinkedFaultID    *string            `json:"linked_fault_id,omitempty"`
	LinkedTicketID   *string            `json:"linked_ticket_id,omitempty"`
	Resolution       string             `json:"resolution,omitempty"`
	RootCause        string             `json:"root_cause,omitempty"`
	NoPartsNeeded    bool               `json:"no_parts_needed"`
	ResolvedAt       *time.Time         `json:"resolved_at,omitempty"`
	CreatedBy        string             `json:"created_by"`
	CreatedAt        time.Time          `json:"created_at"`
	UpdatedAt        time.Time          `json:"updated_at"`

	// AssignedToIDs ist reines Schreib-Eingabefeld fuer Create/SetAssignees
	// (vom Aufrufer gesetzt), Assignees das beim Lesen befuellte Ergebnis.
	AssignedToIDs []string `json:"assigned_to_ids,omitempty"`

	// Joined
	Assignees          []Assignee `json:"assignees,omitempty"`
	ResponsibleName    string     `json:"responsible_name,omitempty"`
	ProjectName        string     `json:"project_name,omitempty"`
	InfrastructureName string     `json:"infrastructure_name,omitempty"`
}

type CreateTaskInput struct {
	Title            string   `json:"title"`
	Description      string   `json:"description"`
	Priority         Priority `json:"priority"`
	AssignedToIDs    []string `json:"assigned_to_ids,omitempty"`
	Assignees        []string `json:"assignees,omitempty"` // wie assigned_to_ids
	ResponsibleTo    *string  `json:"responsible_to,omitempty"`
	DueDate          string   `json:"due_date"`
	StartDate        string   `json:"start_date"`
	ProjectID        *string  `json:"project_id,omitempty"`
	InfrastructureID *string  `json:"infrastructure_id,omitempty"`
	Color            string   `json:"color,omitempty"`
	// ConfirmDue: die von Hand gesetzte Fälligkeit darf auf einem freien Tag liegen.
	ConfirmDue bool `json:"confirm_due,omitempty"`
	// due: Ergebnis der Handeingabe-Prüfung (CheckDue).
	due duedate.HandResult
}

type UpdateTaskInput struct {
	Title        string   `json:"title"`
	Description  string   `json:"description"`
	Priority     Priority `json:"priority"`
	DueDate      string   `json:"due_date"`
	StartDate    string   `json:"start_date"`
	ProjectID    *string  `json:"project_id,omitempty"`
	ClearProject bool     `json:"clear_project,omitempty"`
	Color        string   `json:"color,omitempty"`
	// AssignedToIDs bleibt nil, wenn im Formular/JSON nicht mitgeschickt
	// (Zuweisung unveraendert) - ein leeres, aber nicht-nil Array leert
	// die Zuweisung bewusst.
	AssignedToIDs []string `json:"assigned_to_ids"`
	// Assignees: gleichbedeutend mit assigned_to_ids (wie bei Tickets und Störungen).
	Assignees []string `json:"assignees,omitempty"`
	// ConfirmDue: wie beim Anlegen.
	ConfirmDue bool `json:"confirm_due,omitempty"`
	due        duedate.HandResult
	dueBy      string
	sent       map[string]json.RawMessage // Felder der Anfrage (DecodeUpdate): fehlt = unverändert, leer = geleert oder Ablehnung
	// InfrastructureID: nil = unveraendert, leerer String = Verknuepfung
	// entfernen (siehe ClearInfrastructure), sonst neue Anlage setzen.
	InfrastructureID    *string `json:"infrastructure_id,omitempty"`
	ClearInfrastructure bool    `json:"clear_infrastructure,omitempty"`
}

type Repository struct{ db *pgxpool.Pool }

func NewRepository(db *pgxpool.Pool) *Repository { return &Repository{db: db} }

func (r *Repository) Create(ctx context.Context, t *Task) error {
	// Aufgabe und Zuständige in einer Transaktion (sonst bliebe bei einem Fehler eine Aufgabe
	// ohne Personen zurück, die beim erneuten Senden doppelt angelegt würde).
	return pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `
		INSERT INTO tasks (id, title, description, priority, responsible_to,
			due_date, start_date, project_id, infrastructure_id, created_by, color)
		VALUES (pdh_uuid_v7(), $1, $2, $3, $4, $5, $6, $7, $8, $9, NULLIF($10,''))
		RETURNING id, number, status, created_at, updated_at`,
			t.Title, t.Description, t.Priority, t.ResponsibleTo,
			t.DueDate, t.StartDate, t.ProjectID, t.InfrastructureID, t.CreatedBy, t.Color,
		).Scan(&t.ID, &t.Number, &t.Status, &t.CreatedAt, &t.UpdatedAt); err != nil {
			return err
		}
		if _, err := setAssigneesTx(ctx, tx, t.ID, t.AssignedToIDs); err != nil {
			return err
		}
		return duedate.Remember(ctx, tx, duedate.Task, t.ID, t.due, t.CreatedBy)
	})
}

// setAssigneesTx ersetzt die komplette Mehrfach-Zuweisung einer Aufgabe -
// aufgerufen bei Create (initiale Zuweisung) sowie bei Update, wenn das
// Formular/JSON explizit ein (auch leeres) assigned_to_ids-Array mitschickt.
func setAssigneesTx(ctx context.Context, tx pgx.Tx, taskID string, userIDs []string) (assignees.Change, error) {
	actor, _ := ctx.Value(middleware.UserIDKey).(string)
	return assignees.Set(ctx, tx, assignees.Task, taskID, userIDs, actor)
}

func scanTask(row interface{ Scan(...interface{}) error }) (*Task, error) {
	t := &Task{}
	var assigneesJSON []byte
	err := row.Scan(&t.ID, &t.Number, &t.Title, &t.Description, &t.Status, &t.Priority,
		&t.ResponsibleTo, &t.DueDate, &t.StartDate, &t.ProjectID, &t.InfrastructureID,
		&t.LinkedFaultID, &t.LinkedTicketID, &t.Resolution, &t.RootCause, &t.NoPartsNeeded,
		&t.ResolvedAt, &t.CreatedBy, &t.CreatedAt, &t.UpdatedAt,
		&t.ResponsibleName, &t.ProjectName, &t.InfrastructureName, &t.Color, &assigneesJSON)
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal(assigneesJSON, &t.Assignees)
	return t, nil
}

const selectTaskColumns = `
	t.id, t.number, t.title, COALESCE(t.description,''), t.status, t.priority,
	t.responsible_to, t.due_date, t.start_date, t.project_id, t.infrastructure_id,
	t.linked_fault_id, t.linked_ticket_id, COALESCE(t.resolution,''), COALESCE(t.root_cause,''), t.no_parts_needed,
	t.resolved_at, t.created_by, t.created_at, t.updated_at,
	COALESCE(ur.first_name || ' ' || ur.last_name, ''),
	COALESCE(p.name, ''), COALESCE(i.name, ''), COALESCE(t.color, ''),
	COALESCE((
		SELECT json_agg(json_build_object('id', au.id::text, 'name', au.first_name || ' ' || au.last_name) ORDER BY ta.position, au.last_name)
		FROM task_assignees ta JOIN users au ON au.id = ta.user_id WHERE ta.task_id = t.id
	), '[]'::json)`

const taskJoins = `
	FROM tasks t
	LEFT JOIN users ur ON t.responsible_to = ur.id
	LEFT JOIN projects p ON t.project_id = p.id
	LEFT JOIN infrastructure i ON t.infrastructure_id = i.id`

func (r *Repository) GetByID(ctx context.Context, id string) (*Task, error) {
	query := "SELECT " + selectTaskColumns + " " + taskJoins + " WHERE t.id=$1"
	return scanTask(r.db.QueryRow(ctx, query, id))
}

func (r *Repository) List(ctx context.Context, status Status, projectID string, unassignedOnly bool) ([]*Task, error) {
	query := "SELECT " + selectTaskColumns + " " + taskJoins + " WHERE 1=1"
	args := []interface{}{}
	n := 1
	if status != "" {
		query += fmt_sprintf_status(n)
		args = append(args, status)
		n++
	}
	if projectID != "" {
		query += fmt_sprintf_project(n)
		args = append(args, projectID)
		n++
	}
	if unassignedOnly {
		query += " AND t.project_id IS NULL"
	}
	// Dringlichkeit (internal/core/urgency): hoch/kritisch zuerst, dann Fälligkeit, dann Anlagedatum
	query += " ORDER BY " + urgency.OrderBy("t.priority", "t.due_date", "t.created_at", "t.id")

	rows, err := r.db.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var tasks []*Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		tasks = append(tasks, t)
	}
	return tasks, rows.Err()
}

func fmt_sprintf_status(n int) string {
	return " AND t.status=$" + itoa(n)
}
func fmt_sprintf_project(n int) string {
	return " AND t.project_id=$" + itoa(n)
}
func itoa(n int) string {
	digits := "0123456789"
	if n < 10 {
		return string(digits[n])
	}
	return itoa(n/10) + string(digits[n%10])
}

// Update ändert die Aufgabe und – wenn mitgeschickt – ihre Zuständigen in einer Transaktion.
func (r *Repository) Update(ctx context.Context, id string, in *UpdateTaskInput) error {
	var change assignees.Change
	if err := pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `
		UPDATE tasks SET
			title=COALESCE(NULLIF($1,''), title),
			description=CASE WHEN $12 THEN $2 ELSE description END,
			priority=COALESCE(NULLIF($3,''), priority),
			due_date=COALESCE($4, due_date),
			start_date=CASE WHEN $13 THEN $5 ELSE COALESCE($5, start_date) END,
			project_id=CASE WHEN $6::uuid IS NOT NULL OR $8 THEN $6 ELSE project_id END,
			infrastructure_id=CASE WHEN $10::uuid IS NOT NULL OR $11 THEN $10 ELSE infrastructure_id END,
			color=COALESCE(NULLIF($9,''), color),
			updated_at=NOW()
		WHERE id=$7`,
			in.Title, in.Description, in.Priority, nullDate(in.DueDate), nullDate(in.StartDate), in.ProjectID, id, in.ClearProject, in.Color,
			in.InfrastructureID, in.ClearInfrastructure, in.has("description") || (in.sent == nil && in.Title != ""), in.has("start_date")); err != nil {
			return err
		}
		// Merker zum Datum in derselben Transaktion (das UPDATE hält die Zeile)
		if err := duedate.Remember(ctx, tx, duedate.Task, id, in.due, in.dueBy); err != nil {
			return err
		}
		if in.AssignedToIDs == nil {
			return nil
		}
		var err error
		change, err = setAssigneesTx(ctx, tx, id, in.AssignedToIDs)
		return err
	}); err != nil {
		return err
	}
	actor, _ := ctx.Value(middleware.UserIDKey).(string)
	assignees.Notify(ctx, assignees.Task, id, change, actor)
	return nil
}

func nullDate(s string) interface{} {
	if s == "" {
		return nil
	}
	return s
}

// Delete löscht eine Aufgabe, solange weder Zeit gebucht noch Arbeit am Terminal offen ist (ErrTimeBooked,
// ErrWorkOpen). Hat sie Lagerbuchungen (festgeschrieben, Migration 282), wird sie
// stattdessen verworfen und archiviert; die Reservierungen gehen zurück (Auslöser). Ergebnis dann
// *database.ArchivedInstead – kein Fehler, sondern die Meldung für die Person.
func (r *Repository) Delete(ctx context.Context, id string) error {
	return r.delete(ctx, id, nil)
}

// delete: guard läuft unter der Sperre der Aufgabe, vor dem Löschen (Service.DeleteGuard); nil = keine Prüfung.
func (r *Repository) delete(ctx context.Context, id string, guard func(context.Context, pgx.Tx) error) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if guard != nil {
		if err := LockForDelete(ctx, tx, id); err != nil {
			return database.Refused(err)
		}
		if err := guard(ctx, tx); err != nil {
			return database.Refused(err)
		}
	}
	archived, removed, err := r.DeleteIn(ctx, tx, id)
	if err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return database.Refused(err)
	}
	attachments.RemoveFiles(ctx, r.db, removed)
	if archived {
		return &database.ArchivedInstead{Noun: "Aufgabe"}
	}
	return nil
}

// DeleteIn ist Delete in einer laufenden Transaktion des Aufrufers (Löschantrag des KI-Zugangs:
// prüfen und löschen gehören zusammen). archived = verworfen und archiviert statt gelöscht (die Anhänge
// bleiben dann). Die Dateien zu removed räumt der Aufrufer erst nach seinem Commit weg (attachments.RemoveFiles).
func (r *Repository) DeleteIn(ctx context.Context, tx pgx.Tx, id string) (archived bool, removed attachments.Removed, err error) {
	if err := LockForDelete(ctx, tx, id); err != nil {
		return false, nil, database.Refused(err)
	}
	if err := Blocked(ctx, tx, id); err != nil {
		return false, nil, err
	}
	var booked bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM stock_movements WHERE task_id = $1::uuid)`, id).Scan(&booked); err != nil {
		return false, nil, database.Refused(err)
	}
	// Schärfauftrag des Werkzeugarchivs: Werkzeuge ohne Ergebnis warten wieder – auch wenn die Aufgabe nur archiviert wird
	if err := tooling.ReleaseTask(ctx, tx, id, booked); err != nil {
		return false, nil, database.Refused(err)
	}
	if !booked {
		if _, err := tx.Exec(ctx, `DELETE FROM tasks WHERE id=$1`, id); err != nil {
			return false, nil, database.Refused(err)
		}
		// Die Anhänge gehen mit (die Tabelle ist seit LockForDelete gesperrt, es kommt keiner dazu).
		removed, err = attachments.DeleteRecordRows(ctx, tx, "task", id)
		if err != nil {
			return false, nil, database.Refused(err)
		}
		return false, removed, nil
	}
	if _, err := tx.Exec(ctx, `DELETE FROM task_pending_parts WHERE task_id = $1::uuid`, id); err != nil {
		return false, nil, database.Refused(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE tasks SET status = CASE WHEN status IN ('open','in_progress','pending') THEN 'closed' ELSE status END,
		archived_at = COALESCE(archived_at, NOW()), updated_at = NOW() WHERE id = $1::uuid`, id); err != nil {
		return false, nil, database.Refused(err)
	}
	return true, nil, nil
}
