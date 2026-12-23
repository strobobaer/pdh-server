package faults

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/internal/core/rowtag"
	"pdh/internal/core/synclink"
	"pdh/internal/core/urgency"
)

type Repository struct {
	db *pgxpool.Pool
}

func NewRepository(db *pgxpool.Pool) *Repository {
	return &Repository{db: db}
}

func (r *Repository) Create(ctx context.Context, f *Fault) error {
	return insertFault(ctx, r.db, f)
}

// CreateTx legt die Störung in einer laufenden Transaktion an (gleicher Befehl wie Create).
func (r *Repository) CreateTx(ctx context.Context, tx pgx.Tx, f *Fault) error {
	return insertFault(ctx, tx, f)
}

// rowQuerier ist Pool oder Transaktion.
type rowQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func insertFault(ctx context.Context, q rowQuerier, f *Fault) error {
	symptoms, _ := json.Marshal(f.Symptoms)
	query := `
		INSERT INTO faults (id, title, description, symptoms, severity, status,
			infrastructure_id, assigned_to, responsible_to, created_by, detected_at, due_date, cost_center_id, origin, origin_label, reporter_name,
			assigned_group_id)
		VALUES (COALESCE(NULLIF($13, '')::uuid, pdh_uuid_v7()), $1, $2, $3, $4, 'detected', $5, $6, $7, $8, NOW(), $9, $10, $11, $12, NULLIF($14, ''),
			$15::uuid)
		RETURNING id, number, status, detected_at, created_at, updated_at`
	return q.QueryRow(ctx, query,
		f.Title, f.Description, symptoms, f.Severity,
		f.InfrastructureID, f.AssignedTo, f.ResponsibleTo, f.CreatedBy, f.DueDate, f.CostCenterID, f.Origin, f.OriginLabel, f.ID,
		f.ReporterName, f.AssignedGroupID,
	).Scan(&f.ID, &f.Number, &f.Status, &f.DetectedAt, &f.CreatedAt, &f.UpdatedAt)
}

func (r *Repository) CreateTicketFromFault(ctx context.Context, f *Fault, priority string) (string, error) {
	description := f.Description
	if len(f.Symptoms) > 0 {
		b, _ := json.MarshalIndent(f.Symptoms, "", "  ")
		description += "\n\nSymptome:\n" + string(b)
	}
	description += "\n\nQuelle: PDH-Störung " + f.ID

	var id string
	err := r.db.QueryRow(ctx, `
		INSERT INTO tickets (id, title, description, priority, status, assigned_to, responsible_to, created_by, infrastructure_id, cost_center_id, linked_fault_id, assigned_group_id,
			origin, origin_label)
		VALUES (pdh_uuid_v7(), $1, $2, $3, 'open', $4, $5, $6, $7, $8, $9, (SELECT assigned_group_id FROM faults WHERE id = $9::uuid),
			COALESCE((SELECT origin FROM faults WHERE id = $9::uuid), ''), COALESCE((SELECT origin_label FROM faults WHERE id = $9::uuid), ''))
		RETURNING id`,
		"Störung: "+f.Title, description, priority, f.AssignedTo, f.ResponsibleTo, f.CreatedBy, f.InfrastructureID, f.CostCenterID, f.ID,
	).Scan(&id)
	if err == nil {
		_, _ = r.db.Exec(ctx, `UPDATE faults SET linked_ticket_id=$1 WHERE id=$2`, id, f.ID)
		_, _ = r.db.Exec(ctx, `
			INSERT INTO record_history (ref_type, ref_id, action, field_name, new_value, created_by, message)
			VALUES ('fault', $1, 'ticket', 'ticket_id', $2, $3, 'Ticket aus Störung erstellt')`,
			f.ID, id, f.CreatedBy)
	}
	return id, err
}

// MarkTicketPending: automatisches Ticket erst nach der Zuweisung (migrations/111).
func (r *Repository) MarkTicketPending(ctx context.Context, faultID string) error {
	_, err := r.db.Exec(ctx, `UPDATE faults SET ticket_pending = true WHERE id = $1::uuid AND linked_ticket_id IS NULL`, faultID)
	return err
}

// GetLinkedTicketID liefert die ID des mit dieser Stoerung verknuepften
// Tickets (leer, falls keins verknuepft ist).
func (r *Repository) GetLinkedTicketID(ctx context.Context, faultID string) (string, error) {
	var id *string
	err := r.db.QueryRow(ctx, `SELECT linked_ticket_id::text FROM faults WHERE id=$1`, faultID).Scan(&id)
	if err != nil || id == nil {
		return "", err
	}
	return *id, nil
}

// GetLinkedTaskID liefert die ID der mit dieser Stoerung verknuepften
// Aufgabe (leer, falls keine verknuepft ist).
func (r *Repository) GetLinkedTaskID(ctx context.Context, faultID string) (string, error) {
	var id *string
	err := r.db.QueryRow(ctx, `SELECT linked_task_id::text FROM faults WHERE id=$1`, faultID).Scan(&id)
	if err != nil || id == nil {
		return "", err
	}
	return *id, nil
}

// SetStatusDirect setzt den Status ohne Pflichtpruefung und OHNE die
// Synchronisation zum verknuepften Ticket erneut auszuloesen (wird nur
// vom synclink-Paket aufgerufen, um Endlosschleifen zu vermeiden).
func (r *Repository) SetStatusDirect(ctx context.Context, faultID, status, userID string) error {
	query := `UPDATE faults SET status=$1, updated_at=NOW()`
	if status == "resolved" || status == "closed" {
		query += `, resolved_at=COALESCE(resolved_at,NOW())` // archiviert erst der Tageslauf
	}
	query += ` WHERE id=$2 AND archived_at IS NULL` // Archiviertes wird nie mitgeändert
	_, err := r.db.Exec(ctx, query, status, faultID)
	return synclink.LinkedRefused(ctx, r.db, "fault", faultID, userID, err)
}

// AddActionDirect erfasst eine Massnahme (wird vom synclink-Paket
// aufgerufen, um eine im Ticket erfasste Massnahme auch bei der
// verknuepften Stoerung einzutragen).
func (r *Repository) AddActionDirect(ctx context.Context, faultID, description, userID string) error {
	_, err := r.db.Exec(ctx, `INSERT INTO fault_actions (id, fault_id, description, created_by, origin)
		VALUES (pdh_uuid_v7(), $1, $2, $3, NULLIF($4, ''))`,
		faultID, description, userID, rowtag.Origin(ctx))
	return err
}
func (r *Repository) GetByID(ctx context.Context, id string) (*Fault, error) {
	f := &Fault{}
	var symptoms []byte
	query := `SELECT fl.id, fl.number, fl.title, COALESCE(fl.description, ''), fl.symptoms, fl.severity, fl.status,
		fl.infrastructure_id, fl.assigned_to, fl.responsible_to, fl.created_by, fl.record_image_attachment_id, fl.resolution, fl.root_cause,
		fl.detected_at, fl.due_date, fl.resolved_at, fl.archived_at, fl.created_at, fl.updated_at,
		fl.cost_center_id, COALESCE(cc.number,''), COALESCE(cc.name,''), COALESCE(fl.reporter_name, '')
		FROM faults fl
		LEFT JOIN cost_centers cc ON fl.cost_center_id = cc.id
		WHERE fl.id = $1`
	err := r.db.QueryRow(ctx, query, id).Scan(
		&f.ID, &f.Number, &f.Title, &f.Description, &symptoms, &f.Severity, &f.Status,
		&f.InfrastructureID, &f.AssignedTo, &f.ResponsibleTo, &f.CreatedBy, &f.RecordImageID,
		&f.Resolution, &f.RootCause,
		&f.DetectedAt, &f.DueDate, &f.ResolvedAt, &f.ArchivedAt, &f.CreatedAt, &f.UpdatedAt,
		&f.CostCenterID, &f.CostCenterNumber, &f.CostCenterName, &f.ReporterName,
	)
	if err != nil {
		return nil, err
	}
	json.Unmarshal(symptoms, &f.Symptoms)
	return f, nil
}

func (r *Repository) List(ctx context.Context, status FaultStatus) ([]*Fault, error) {
	query := `SELECT fl.id, fl.number, fl.title, COALESCE(fl.description, ''), fl.symptoms, fl.severity, fl.status,
		fl.infrastructure_id, fl.assigned_to, fl.responsible_to, fl.created_by, fl.detected_at, fl.due_date, fl.archived_at, fl.created_at, fl.updated_at,
		fl.cost_center_id, COALESCE(cc.number,''), COALESCE(cc.name,''), COALESCE(fl.reporter_name, '')
		FROM faults fl
		LEFT JOIN cost_centers cc ON fl.cost_center_id = cc.id`
	args := []interface{}{}
	// Drei Zustände (0.82.102): ohne Angabe die offenen (nicht erledigt, nicht
	// archiviert), "done" = erledigt und noch nicht archiviert, "archive" = archiviert.
	// Seit Erledigen nicht mehr sofort archiviert, genügt „nicht archiviert“ für offen nicht.
	switch status {
	case FaultStatus("archive"):
		query += " WHERE fl.archived_at IS NOT NULL"
	case FaultStatus("done"):
		query += " WHERE fl.status IN ('resolved','closed') AND fl.archived_at IS NULL"
	case "":
		query += " WHERE fl.status NOT IN ('resolved','closed') AND fl.archived_at IS NULL"
	default:
		query += " WHERE fl.status = $1 AND fl.archived_at IS NULL"
		args = append(args, status)
	}
	// Offene: Dringlichkeit (internal/core/urgency) – hoch/kritisch zuerst, dann Fälligkeit; Erledigte und
	// Archivierte nach Schweregrad, neueste zuerst wie bisher.
	if status == FaultStatus("archive") || status == FaultStatus("done") {
		query += " ORDER BY CASE fl.severity WHEN 'critical' THEN 1 WHEN 'high' THEN 2 WHEN 'medium' THEN 3 ELSE 4 END, fl.detected_at DESC"
	} else {
		query += " ORDER BY " + urgency.OrderBy("fl.severity", "fl.due_date", "fl.detected_at", "fl.id")
	}

	rows, err := r.db.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var faults []*Fault
	for rows.Next() {
		f := &Fault{}
		var symptoms []byte
		err := rows.Scan(
			&f.ID, &f.Number, &f.Title, &f.Description, &symptoms, &f.Severity, &f.Status,
			&f.InfrastructureID, &f.AssignedTo, &f.ResponsibleTo, &f.CreatedBy,
			&f.DetectedAt, &f.DueDate, &f.ArchivedAt, &f.CreatedAt, &f.UpdatedAt,
			&f.CostCenterID, &f.CostCenterNumber, &f.CostCenterName, &f.ReporterName,
		)
		if err != nil {
			return nil, err
		}
		json.Unmarshal(symptoms, &f.Symptoms)
		faults = append(faults, f)
	}
	return faults, nil
}

func (r *Repository) UpdateStatus(ctx context.Context, id string, status FaultStatus, userID string) error {
	// Erledigt setzt nur die Abschlusszeit; archiviert wird nach der Frist im
	// Tageslauf (0.82.102), beim Verwerfen sofort.
	query := `UPDATE faults SET status=$1, updated_at=NOW()`
	if status == StatusResolved || status == StatusClosed {
		query += `, resolved_at=COALESCE(resolved_at,NOW())`
	}
	query += ` WHERE id=$2`
	_, err := r.db.Exec(ctx, query, status, id)
	if err == nil && userID != "" {
		_, _ = r.db.Exec(ctx, `INSERT INTO record_history (ref_type, ref_id, action, field_name, new_value, created_by, message)
			VALUES ('fault', $1, 'status', 'status', $2, $3, 'Status geändert')`, id, string(status), userID)
	}
	if err == nil && userID != "" {
		notifyFaultLinkerStatus(ctx, id, string(status), userID)
	}
	return err
}

// UpdateCostCenter setzt/ändert die Kostenstelle einer bestehenden Störung.
func (r *Repository) UpdateCostCenter(ctx context.Context, id string, costCenterID *string) error {
	_, err := r.db.Exec(ctx,
		`UPDATE faults SET cost_center_id=$1, updated_at=NOW() WHERE id=$2`,
		costCenterID, id)
	return err
}

// UpdateDueDate setzt/ändert ausschließlich das Fälligkeitsdatum einer
// Störung (z.B. per Drag im Dashboard-Zeitstrahl). Rührt bewusst keine
// anderen Felder an, um nichts versehentlich zu überschreiben.
func (r *Repository) UpdateDueDate(ctx context.Context, id string, dueDate *time.Time) error {
	_, err := r.db.Exec(ctx,
		`UPDATE faults SET due_date=$1, updated_at=NOW() WHERE id=$2`,
		dueDate, id)
	return err
}

// quickResolve erledigt eine noch offene Störung ohne Pflichtprüfung (keine Teile
// benötigt) – eine schon erledigte bleibt, wie sie ist (Lösung, Abschlusszeit).
// archive: danach sofort archivieren (Verwerfen im Leitstand, POST /records/…/archive);
// sonst archiviert erst der Tageslauf nach der Frist. resolved: jetzt erledigt.
func (r *Repository) quickResolve(ctx context.Context, id, resolution, rootCause, userID string, archive bool) (resolved bool, err error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	// Zeile zuerst sperren und den Status unter der Sperre lesen: sonst könnte ein
	// paralleles Wiederöffnen zwischen Abschluss und Archiv-UPDATE fallen, beide träfen
	// keine Zeile, und der Aufruf meldete trotzdem Erfolg (c2.2). Unbekannt → Fehler.
	var final bool
	if err := tx.QueryRow(ctx, `SELECT status::text IN ('resolved', 'closed') FROM faults WHERE id = $1::uuid FOR UPDATE`,
		id).Scan(&final); err != nil {
		return false, err
	}
	if !final {
		if err := resolveFromTx(ctx, tx, id, "", resolution, rootCause, userID, true); err != nil {
			return false, err
		}
		resolved = true
	}
	if archive {
		if err := archiveDoneTx(ctx, tx, id, userID); err != nil {
			return false, err
		}
	}
	return resolved, tx.Commit(ctx)
}

// archiveDoneTx archiviert die (unter Sperre erledigte) Störung sofort – nur, wenn sie
// noch nicht archiviert ist: eine schon archivierte behält Zeit, Person und updated_at
// (c2.5).
func archiveDoneTx(ctx context.Context, tx pgx.Tx, id, userID string) error {
	_, err := tx.Exec(ctx, `UPDATE faults SET archived_by = $2::uuid, archived_at = NOW(), updated_at = NOW()
		WHERE id = $1::uuid AND archived_at IS NULL AND status::text IN ('resolved', 'closed')`, id, nullUUID(userID))
	return err
}

// nullUUID: leere Kennung als NULL.
func nullUUID(id string) any {
	if id == "" {
		return nil
	}
	return id
}

// CountActions: Anzahl erfasster Maßnahmen (fault_actions) für eine Störung.
func (r *Repository) CountActions(ctx context.Context, faultID string) (int, error) {
	var n int
	err := r.db.QueryRow(ctx, `SELECT COUNT(*) FROM fault_actions WHERE fault_id=$1`, faultID).Scan(&n)
	return n, err
}

// CountPartsUsage: Anzahl mit dieser Störung verknüpfter Lagerbuchungen.
func (r *Repository) CountPartsUsage(ctx context.Context, faultID string) (int, error) {
	var n int
	err := r.db.QueryRow(ctx, `SELECT COUNT(*) FROM stock_movements WHERE fault_id=$1`, faultID).Scan(&n)
	return n, err
}

func (r *Repository) SaveAnalysis(ctx context.Context, a *CopilotAnalysis) error {
	steps, _ := json.Marshal(a.Steps)
	causes, _ := json.Marshal(a.PossibleCauses)
	similar, _ := json.Marshal(a.SimilarFaults)
	query := `
		INSERT INTO fault_analyses (id, fault_id, summary, possible_causes, steps, similar_faults, confidence)
		VALUES (pdh_uuid_v7(), $1, $2, $3, $4, $5, $6)
		ON CONFLICT (fault_id) DO UPDATE
		SET summary=$2, possible_causes=$3, steps=$4, similar_faults=$5,
			confidence=$6, created_at=NOW()
		RETURNING id, created_at`
	return r.db.QueryRow(ctx, query,
		a.FaultID, a.Summary, causes, steps, similar, a.Confidence,
	).Scan(&a.ID, &a.CreatedAt)
}

func (r *Repository) GetAnalysis(ctx context.Context, faultID string) (*CopilotAnalysis, error) {
	a := &CopilotAnalysis{}
	var steps, causes, similar []byte
	query := `SELECT id, fault_id, summary, possible_causes, steps,
		similar_faults, confidence, created_at
		FROM fault_analyses WHERE fault_id = $1`
	err := r.db.QueryRow(ctx, query, faultID).Scan(
		&a.ID, &a.FaultID, &a.Summary, &causes, &steps, &similar,
		&a.Confidence, &a.CreatedAt,
	)
	if err != nil {
		return nil, err
	}
	json.Unmarshal(steps, &a.Steps)
	json.Unmarshal(causes, &a.PossibleCauses)
	json.Unmarshal(similar, &a.SimilarFaults)
	return a, nil
}

func (r *Repository) GetResolvedSimilar(ctx context.Context, keywords []string) ([]*Fault, error) {
	query := `SELECT id, title, resolution, symptoms FROM faults
		WHERE status = 'resolved' AND resolution IS NOT NULL
		ORDER BY resolved_at DESC LIMIT 10`
	rows, err := r.db.Query(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var faults []*Fault
	for rows.Next() {
		f := &Fault{}
		var symptoms []byte
		rows.Scan(&f.ID, &f.Title, &f.Resolution, &symptoms)
		json.Unmarshal(symptoms, &f.Symptoms)
		faults = append(faults, f)
	}
	return faults, nil
}
