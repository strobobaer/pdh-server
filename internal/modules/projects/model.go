package projects

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/internal/core/assignees"
	"pdh/internal/core/timecheck"
	"pdh/internal/modules/attachments"
	"pdh/pkg/database"
)

type Status string

const (
	StatusPlanning  Status = "planning"
	StatusActive    Status = "active"
	StatusPaused    Status = "paused"
	StatusCompleted Status = "completed"
)

type Project struct {
	ID               string     `json:"id"`
	Number           int        `json:"number"` // fortlaufende Nummer (PR-0001, Migration 447)
	Name             string     `json:"name"`
	Description      string     `json:"description,omitempty"`
	StartDate        *time.Time `json:"start_date,omitempty"`
	EndDate          *time.Time `json:"end_date,omitempty"`
	Status           Status     `json:"status"`
	ResponsibleTo    *string    `json:"responsible_to,omitempty"`
	AssignedTo       *string    `json:"assigned_to,omitempty"`
	InfrastructureID *string    `json:"infrastructure_id,omitempty"`
	CostCenterID     *string    `json:"cost_center_id,omitempty"`
	CreatedBy        string     `json:"created_by"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`

	// Joined
	ResponsibleName string `json:"responsible_name,omitempty"`
	AssigneeName    string `json:"assignee_name,omitempty"`
	AssigneeMore    int    `json:"assignee_more,omitempty"` // weitere Zuständige neben der Hauptperson
	// Assignees: alle Zuständigen, Hauptperson zuerst (nur GetByID); Mitglieder gehören nicht dazu
	Assignees        []assignees.Person `json:"assignees,omitempty"`
	InfraName        string             `json:"infra_name,omitempty"`
	CostCenterNumber string             `json:"cost_center_number,omitempty"`
	CostCenterName   string             `json:"cost_center_name,omitempty"`
	TaskCount        int                `json:"task_count,omitempty"`

	// OverhaulTaskID: nur beim Anlegen – Wartung, deren Generalüberholung das Projekt ist (Migration 474)
	OverhaulTaskID *string  `json:"-"`
	assigneeIDs    []string // nur beim Anlegen: mehr als eine Person
}

type CreateProjectInput struct {
	Name             string        `json:"name"`
	Description      string        `json:"description"`
	StartDate        string        `json:"start_date"`
	EndDate          string        `json:"end_date"`
	ResponsibleTo    *string       `json:"responsible_to,omitempty"`
	AssignedTo       *string       `json:"assigned_to,omitempty"`
	Assignees        assignees.IDs `json:"assignees,omitempty"` // alle, Hauptperson zuerst; fehlt = nur assigned_to
	InfrastructureID *string       `json:"infrastructure_id,omitempty"`
	CostCenterID     *string       `json:"cost_center_id,omitempty"`
	OverhaulTaskID   *string       `json:"-"` // setzt nur der Server (Generalüberholung)
}

type UpdateProjectInput struct {
	Name             string  `json:"name"`
	Description      string  `json:"description"`
	StartDate        string  `json:"start_date"`
	EndDate          string  `json:"end_date"`
	Status           Status  `json:"status"`
	ResponsibleTo    *string `json:"responsible_to,omitempty"`
	InfrastructureID *string `json:"infrastructure_id,omitempty"`
	CostCenterID     *string `json:"cost_center_id,omitempty"`
	// InfrastructureSet: Feld „infrastructure_id“ kam in der Anfrage vor (auch als
	// null oder ""). Fehlt es, bleibt die bisherige Anlage (Repository.Update).
	InfrastructureSet bool `json:"-"`
	// InfrastructureCheck: nur speichern, wenn die Anlage noch InfrastructureOld
	// ist (die geprüfte, nil = keine) – sonst ErrInfraChanged.
	InfrastructureCheck bool    `json:"-"`
	InfrastructureOld   *string `json:"-"`
}

// ErrInfraChanged: die Anlage des Projekts wurde inzwischen von jemand anderem
// geändert – die Rechteprüfung galt dem alten Stand, deshalb nichts gespeichert.
var ErrInfraChanged = errors.New("anlage inzwischen geändert")

type Repository struct{ db *pgxpool.Pool }

func NewRepository(db *pgxpool.Pool) *Repository { return &Repository{db: db} }

func (r *Repository) Create(ctx context.Context, p *Project) error {
	return pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `
		INSERT INTO projects (id, name, description, start_date, end_date, responsible_to,
			infrastructure_id, cost_center_id, created_by, assigned_to, overhaul_task_id)
		VALUES (pdh_uuid_v7(), $1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		RETURNING id, number, status, created_at, updated_at`,
			p.Name, p.Description, p.StartDate, p.EndDate, p.ResponsibleTo,
			p.InfrastructureID, p.CostCenterID, p.CreatedBy, p.AssignedTo, p.OverhaulTaskID,
		).Scan(&p.ID, &p.Number, &p.Status, &p.CreatedAt, &p.UpdatedAt); err != nil {
			return err
		}
		if len(p.assigneeIDs) > 1 {
			_, err := assignees.Set(ctx, tx, assignees.Project, p.ID, p.assigneeIDs, p.CreatedBy)
			return err
		}
		return nil
	})
}

const selectProjectColumns = `
	p.id, p.number, p.name, COALESCE(p.description,''), p.start_date, p.end_date, p.status,
	p.responsible_to, p.infrastructure_id, p.cost_center_id, p.created_by, p.created_at, p.updated_at,
	COALESCE(u.first_name || ' ' || u.last_name, ''), COALESCE(i.name, ''),
	COALESCE(cc.number, ''), COALESCE(cc.name, ''),
	(SELECT COUNT(*) FROM tasks t WHERE t.project_id = p.id),
	p.assigned_to, COALESCE(au.first_name || ' ' || au.last_name, ''),
	(SELECT GREATEST(count(*) - 1, 0) FROM record_assignees ra WHERE ra.ref_type = 'project' AND ra.ref_id = p.id)`

const projectJoins = `
	FROM projects p
	LEFT JOIN users u ON p.responsible_to = u.id
	LEFT JOIN users au ON p.assigned_to = au.id
	LEFT JOIN infrastructure i ON p.infrastructure_id = i.id
	LEFT JOIN cost_centers cc ON p.cost_center_id = cc.id`

func scanProject(row interface{ Scan(...interface{}) error }) (*Project, error) {
	p := &Project{}
	err := row.Scan(&p.ID, &p.Number, &p.Name, &p.Description, &p.StartDate, &p.EndDate, &p.Status,
		&p.ResponsibleTo, &p.InfrastructureID, &p.CostCenterID, &p.CreatedBy, &p.CreatedAt, &p.UpdatedAt,
		&p.ResponsibleName, &p.InfraName, &p.CostCenterNumber, &p.CostCenterName, &p.TaskCount,
		&p.AssignedTo, &p.AssigneeName, &p.AssigneeMore)
	return p, err
}

func (r *Repository) GetByID(ctx context.Context, id string) (*Project, error) {
	query := "SELECT " + selectProjectColumns + " " + projectJoins + " WHERE p.id=$1"
	p, err := scanProject(r.db.QueryRow(ctx, query, id))
	if err != nil {
		return p, err
	}
	m, err := assignees.Load(ctx, r.db, assignees.Project, []string{p.ID})
	p.Assignees = m[p.ID]
	return p, err
}

func (r *Repository) List(ctx context.Context, status Status) ([]*Project, error) {
	query := "SELECT " + selectProjectColumns + " " + projectJoins
	args := []interface{}{}
	if status != "" {
		query += " WHERE p.status=$1"
		args = append(args, status)
	}
	query += " ORDER BY p.start_date NULLS LAST, p.created_at DESC"

	rows, err := r.db.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []*Project
	for rows.Next() {
		p, err := scanProject(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// Update schreibt die Felder des Projekts. Die Anlage nur, wenn sie angegeben
// war (in.InfrastructureSet) – sonst bleibt die bisherige.
func (r *Repository) Update(ctx context.Context, id string, in *UpdateProjectInput) error {
	if !in.InfrastructureSet {
		_, err := r.db.Exec(ctx, `
			UPDATE projects SET name=$1, description=$2, start_date=$3, end_date=$4, status=$5,
				responsible_to=$6, cost_center_id=$7, updated_at=NOW()
			WHERE id=$8`,
			in.Name, in.Description, nullDate(in.StartDate), nullDate(in.EndDate), in.Status,
			in.ResponsibleTo, in.CostCenterID, id)
		return err
	}
	// Mit InfrastructureCheck nur, wenn die Anlage noch die geprüfte ist
	// (sonst bliebe die Prüfung der Abteilung ohne Wirkung).
	tag, err := r.db.Exec(ctx, `
		UPDATE projects SET name=$1, description=$2, start_date=$3, end_date=$4, status=$5,
			responsible_to=$6, infrastructure_id=$7, cost_center_id=$8, updated_at=NOW()
		WHERE id=$9 AND (NOT $10::bool OR infrastructure_id IS NOT DISTINCT FROM $11::uuid)`,
		in.Name, in.Description, nullDate(in.StartDate), nullDate(in.EndDate), in.Status,
		in.ResponsibleTo, in.InfrastructureID, in.CostCenterID, id, in.InfrastructureCheck, in.InfrastructureOld)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 && in.InfrastructureCheck {
		if ok, err := r.exists(ctx, id); err != nil {
			return err
		} else if ok {
			return ErrInfraChanged
		}
	}
	return nil
}

// SetInfrastructure ändert nur die Anlage eines Projekts – die übrigen Felder
// bleiben unberührt (Update setzt immer alle Felder). nil = keine Anlage.
// Gespeichert wird nur, wenn die Anlage noch oldID ist (die vom Aufrufer
// geprüfte, nil = keine); sonst ErrInfraChanged. Liefert false, wenn es das
// Projekt nicht gibt.
func (r *Repository) SetInfrastructure(ctx context.Context, id string, oldID, infraID *string) (bool, error) {
	tag, err := r.db.Exec(ctx, `UPDATE projects SET infrastructure_id=$1, updated_at=NOW()
		WHERE id=$2 AND infrastructure_id IS NOT DISTINCT FROM $3::uuid`, infraID, id, oldID)
	if err != nil {
		return false, err
	}
	if tag.RowsAffected() > 0 {
		return true, nil
	}
	ok, err := r.exists(ctx, id)
	if err != nil || !ok {
		return false, err
	}
	return true, ErrInfraChanged
}

// exists: gibt es das Projekt?
func (r *Repository) exists(ctx context.Context, id string) (bool, error) {
	var ok bool
	err := r.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM projects WHERE id = $1)`, id).Scan(&ok)
	return ok, err
}

func nullDate(s string) interface{} {
	if s == "" {
		return nil
	}
	return s
}

// ErrHasConstruction: Das Projekt trägt noch Anlagen im Bau (Fremdschlüssel
// infrastructure.construction_project_id, ON DELETE RESTRICT, Migration 259).
var ErrHasConstruction = errors.New("Das Projekt hat Anlagen im Bau – erst den Projektmodus beenden.")

var (
	ErrTimeBooked    = errors.New("Auf das Projekt ist Zeit gebucht – es wird nicht gelöscht. Stattdessen den Status auf „Abgeschlossen“ setzen.")
	ErrTimeRunning   = errors.New("Auf das Projekt läuft gerade Zeit – es wird nicht gelöscht. Erst beenden, dann den Status auf „Abgeschlossen“ setzen.")
	ErrStatusChanged = errors.New("Inzwischen geändert – bitte neu laden")
	ErrStatusUnknown = errors.New("Diesen Status gibt es nicht.")
)

// DeleteKept: Das Projekt bleibt aus fachlichem Grund stehen (Anlagen im Bau, gebuchte oder laufende Zeit).
func DeleteKept(err error) bool {
	return errors.Is(err, ErrHasConstruction) || errors.Is(err, ErrTimeBooked) || errors.Is(err, ErrTimeRunning)
}

// Statuses: alle Status in der Reihenfolge des Ablaufs.
var Statuses = []Status{StatusPlanning, StatusActive, StatusPaused, StatusCompleted}

// Label: Beschriftung des Status, auch im Verlauf.
func (s Status) Label() string {
	switch s {
	case StatusPlanning:
		return "In Planung"
	case StatusActive:
		return "Aktiv"
	case StatusPaused:
		return "Pausiert"
	case StatusCompleted:
		return "Abgeschlossen"
	}
	return string(s)
}

// SetStatus ändert nur den Status, wenn er noch from ist, samt Eintrag im Verlauf. Die Benachrichtigung hängt wie bei
// Update am Auslöser der Tabelle.
func (r *Repository) SetStatus(ctx context.Context, id string, from, to Status, actor string) error {
	if !slices.Contains(Statuses, to) {
		return ErrStatusUnknown
	}
	return pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		var now Status
		if err := tx.QueryRow(ctx, `SELECT status FROM projects WHERE id = $1::uuid FOR UPDATE`, id).Scan(&now); err != nil {
			return err
		}
		if now == to {
			return nil
		}
		if now != from {
			return ErrStatusChanged
		}
		if _, err := tx.Exec(ctx, `UPDATE projects SET status = $2, updated_at = NOW() WHERE id = $1::uuid`, id, string(to)); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO record_history (ref_type, ref_id, action, field_name, old_value, new_value, message, created_by)
			VALUES ('project', $1::uuid, 'status', 'status', $2, $3, 'Status geändert', NULLIF($4, '')::uuid)`, id, now.Label(), to.Label(), actor)
		return err
	})
}

// Delete löscht das Projekt samt seinen Anhängen; die Dateien fallen erst nach dem Commit.
func (r *Repository) Delete(ctx context.Context, id string) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // nach Commit ohne Wirkung
	if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout = '3s'`); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `SELECT 1 FROM projects WHERE id = $1::uuid FOR UPDATE`, id); err != nil {
		return database.Refused(err)
	}
	// Keine Buchung und kein Anhang zwischen Prüfen und Commit: wer wartet, sieht danach, dass es das Projekt nicht mehr
	// gibt (timecheck.TargetGone, attachments.Save).
	if err := timecheck.LockForDelete(ctx, tx, "time_entries, attachments"); err != nil {
		return database.Refused(err)
	}
	var booked, running bool
	if err := tx.QueryRow(ctx, `SELECT COALESCE(bool_or(ended_at IS NOT NULL), false), COALESCE(bool_or(ended_at IS NULL), false)
		FROM time_entries WHERE ref_type::text = 'project' AND ref_id = $1::uuid`, id).Scan(&booked, &running); err != nil {
		return database.Refused(err)
	}
	if running {
		return ErrTimeRunning
	}
	if booked {
		return ErrTimeBooked
	}
	_, err = tx.Exec(ctx, `DELETE FROM projects WHERE id=$1`, id)
	var pe *pgconn.PgError
	if errors.As(err, &pe) && (pe.Code == "23503" || pe.Code == "23001") && pe.ConstraintName == "infrastructure_construction_project_id_fkey" {
		return ErrHasConstruction
	}
	if err != nil {
		return err
	}
	removed, err := attachments.DeleteRecordRows(ctx, tx, "project", id)
	if err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	attachments.RemoveFiles(ctx, r.db, removed)
	return nil
}
