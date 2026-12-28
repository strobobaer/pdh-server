package tasks

import (
	"pdh/internal/core/rowtag"
	"pdh/internal/core/feedtext"
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"pdh/internal/core/nokctx"
	"pdh/internal/core/synclink"
	"pdh/internal/modules/inventory"
	"pdh/pkg/database"
)

// ── Maßnahmen-Verlauf ────────────────────────────────────────

type TaskAction struct {
	ID            string    `json:"id"`
	TaskID        string    `json:"task_id"`
	Description   string    `json:"description"`
	CreatedBy     string    `json:"created_by"`
	CreatedByName string    `json:"created_by_name,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
}

func (r *Repository) AddAction(ctx context.Context, taskID, description, userID string) (*TaskAction, error) {
	a := &TaskAction{TaskID: taskID, Description: description, CreatedBy: userID}
	err := r.db.QueryRow(ctx, `
		INSERT INTO task_actions (id, task_id, description, created_by, origin)
		VALUES (pdh_uuid_v7(), $1, $2, $3, NULLIF($4, ''))
		RETURNING id, created_at`,
		taskID, description, userID, rowtag.Origin(ctx),
	).Scan(&a.ID, &a.CreatedAt)
	return a, err
}

func (r *Repository) GetActions(ctx context.Context, taskID string) ([]*TaskAction, error) {
	rows, err := r.db.Query(ctx, `
		SELECT ta.id, ta.task_id, ta.description, ta.created_by, u.first_name || ' ' || u.last_name, ta.created_at
		FROM task_actions ta
		JOIN users u ON ta.created_by = u.id
		WHERE ta.task_id = $1
		ORDER BY ta.created_at`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*TaskAction
	for rows.Next() {
		a := &TaskAction{}
		if err := rows.Scan(&a.ID, &a.TaskID, &a.Description, &a.CreatedBy, &a.CreatedByName, &a.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (r *Repository) CountActions(ctx context.Context, taskID string) (int, error) {
	var n int
	err := r.db.QueryRow(ctx, `SELECT COUNT(*) FROM task_actions WHERE task_id=$1`, taskID).Scan(&n)
	return n, err
}

// ErrActionNotFound: die Maßnahme gibt es nicht oder sie gehört zu einer anderen Aufgabe.
var ErrActionNotFound = errors.New("maßnahme nicht gefunden")

// DeleteAction löscht die Maßnahme nur, wenn sie zur Aufgabe taskID gehört.
func (r *Repository) DeleteAction(ctx context.Context, taskID, id string) error {
	tag, err := r.db.Exec(ctx, `DELETE FROM task_actions WHERE id=$1 AND task_id=$2`, id, taskID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrActionNotFound
	}
	return nil
}

// AddActionDirect wird nur vom synclink-Paket aufgerufen (keine erneute
// Sync-Ausloesung, um Endlosschleifen zu vermeiden).
func (r *Repository) AddActionDirect(ctx context.Context, taskID, description, userID string) error {
	_, err := r.db.Exec(ctx, `INSERT INTO task_actions (id, task_id, description, created_by, origin)
		VALUES (pdh_uuid_v7(), $1, $2, $3, NULLIF($4, ''))`,
		taskID, description, userID, rowtag.Origin(ctx))
	return err
}
// ── Ersatzteil-Merkliste ───────────────────────────────────────

type PendingPart struct {
	ID            string    `json:"id"`
	TaskID        string    `json:"task_id"`
	PartID        string    `json:"part_id"`
	PartName      string    `json:"part_name"`
	PartNumber    string    `json:"part_number"`
	StorageNodeID string    `json:"storage_node_id"`
	StorageName   string    `json:"storage_name"`
	Qty           float64   `json:"qty"`
	Reserved      bool      `json:"reserved"` // bereits vom Lager abgebucht
	CreatedBy     string    `json:"created_by"`
	CreatedByName string    `json:"created_by_name"`
	CreatedAt     time.Time `json:"created_at"`
}

type AddPendingPartInput struct {
	PartID        string  `json:"part_id"`
	StorageNodeID string  `json:"storage_node_id"`
	Qty           float64 `json:"qty"`
}

func (r *Repository) AddPendingPart(ctx context.Context, taskID, partID, storageNodeID string, qty float64, userID string) (*PendingPart, error) {
	p := &PendingPart{TaskID: taskID, PartID: partID, StorageNodeID: storageNodeID, Qty: qty, CreatedBy: userID}
	err := r.db.QueryRow(ctx, `
		INSERT INTO task_pending_parts (id, task_id, part_id, storage_node_id, qty, created_by)
		VALUES (pdh_uuid_v7(), $1, $2, $3, $4, $5)
		RETURNING id, created_at`,
		taskID, partID, storageNodeID, qty, userID,
	).Scan(&p.ID, &p.CreatedAt)
	return p, err
}

func (r *Repository) GetPendingParts(ctx context.Context, taskID string) ([]*PendingPart, error) {
	rows, err := r.db.Query(ctx, `
		SELECT tp.id, tp.task_id, tp.part_id, sp.name, sp.part_number, tp.reserved,
			tp.storage_node_id, sn.name, tp.qty, tp.created_by, u.first_name || ' ' || u.last_name, tp.created_at
		FROM task_pending_parts tp
		JOIN spare_parts sp ON tp.part_id = sp.id
		JOIN storage_nodes sn ON tp.storage_node_id = sn.id
		JOIN users u ON tp.created_by = u.id
		WHERE tp.task_id = $1
		ORDER BY tp.created_at`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*PendingPart
	for rows.Next() {
		p := &PendingPart{}
		if err := rows.Scan(&p.ID, &p.TaskID, &p.PartID, &p.PartName, &p.PartNumber, &p.Reserved,
			&p.StorageNodeID, &p.StorageName, &p.Qty, &p.CreatedBy, &p.CreatedByName, &p.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// DeletePendingPart entfernt einen Eintrag der Merkliste – nur, wenn er zu dieser Aufgabe gehört.
func (r *Repository) DeletePendingPart(ctx context.Context, taskID, itemID string) error {
	return inventory.DeletePending(ctx, r.db, "task", taskID, itemID)
}

type PartUsage struct {
	ID            string    `json:"id"`
	PartID        string    `json:"part_id"`
	PartName      string    `json:"part_name"`
	PartNumber    string    `json:"part_number"`
	Qty           float64   `json:"qty"`
	CreatedBy     string    `json:"created_by"`
	CreatedByName string    `json:"created_by_name"`
	CreatedAt     time.Time `json:"created_at"`
}

func (r *Repository) GetPartsUsage(ctx context.Context, taskID string) ([]*PartUsage, error) {
	rows, err := r.db.Query(ctx, `
		SELECT sm.id, sm.part_id, sp.name, sp.part_number, (sm.qty_before - sm.qty_after), sm.created_by,
			u.first_name || ' ' || u.last_name, sm.created_at
		FROM stock_movements sm
		JOIN spare_parts sp ON sm.part_id = sp.id
		JOIN users u ON sm.created_by = u.id
		WHERE sm.task_id = $1
		ORDER BY sm.created_at DESC`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*PartUsage
	for rows.Next() {
		u := &PartUsage{}
		if err := rows.Scan(&u.ID, &u.PartID, &u.PartName, &u.PartNumber, &u.Qty, &u.CreatedBy, &u.CreatedByName, &u.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// ── Status setzen / Resolve ───────────────────────────────────

// SetStatusDirect wird nur vom synclink-Paket aufgerufen. Archiviertes wird nie mitgeändert.
func (r *Repository) SetStatusDirect(ctx context.Context, taskID, status, userID string) error {
	_, err := r.setStatus(ctx, taskID, status)
	return synclink.LinkedRefused(ctx, r.db, "task", taskID, userID, err)
}

// setStatus: false = nichts geändert (archiviert oder gelöscht).
func (r *Repository) setStatus(ctx context.Context, taskID, status string) (bool, error) {
	query := `UPDATE tasks SET status=$1, updated_at=NOW()`
	if status == "resolved" || status == "closed" {
		query += `, resolved_at=COALESCE(resolved_at,NOW())` // archiviert erst der Tageslauf
	}
	tag, err := r.db.Exec(ctx, query+` WHERE id=$2 AND archived_at IS NULL`, status, taskID)
	return tag.RowsAffected() > 0, err
}

// UpdateStatus: archiviert oder inzwischen weg → ErrAlreadyClosed, Verknüpftes bleibt, wie es ist.
func (r *Repository) UpdateStatus(ctx context.Context, id string, status Status, userID string) error {
	changed, err := r.setStatus(ctx, id, string(status))
	if err = synclink.LinkedRefused(ctx, r.db, "task", id, userID, err); err == nil && !changed {
		return ErrAlreadyClosed
	}
	if err == nil && taskLinker != nil && userID != "" {
		taskLinker.OnTaskStatusChanged(ctx, id, string(status), userID)
	}
	return err
}

func (r *Repository) Resolve(ctx context.Context, id, resolution, rootCause, userID string, noPartsNeeded bool) error {
	return r.resolveFrom(ctx, id, "", resolution, rootCause, userID, noPartsNeeded)
}

// errStatusChanged: die Aufgabe hat nicht mehr den erwarteten Status (ResolveFrom).
var errStatusChanged = errors.New("aufgabe inzwischen geändert")

// ErrAlreadyClosed: die Aufgabe ist schon gelöst bzw. verworfen (z. B. eben
// auf dem Board oder am anderen Server) – Service.Resolve schließt nie zweimal ab,
// nichts wird gebucht oder überschrieben. Der Text ist für Anwender (übersetzt über tr).
var ErrAlreadyClosed = errors.New("Inzwischen geändert – bitte die Seite neu laden.")

// resolveFrom wie Resolve: immer nur, wenn die Aufgabe noch nicht erledigt ist (und mit
// from noch im Status „from“) – sonst errStatusChanged (from gesetzt) bzw.
// ErrAlreadyClosed und nichts geschrieben. Seit 0.82.102 archiviert der Abschluss nicht
// mehr; geprüft wird deshalb der Status, nicht das Archiv – auf jedem Weg, auch beim
// direkten Repository.Resolve (sonst überschriebe ein zweiter Aufruf Lösung und
// Abschlusszeit oder machte aus einer verworfenen eine gelöste Aufgabe).
func (r *Repository) resolveFrom(ctx context.Context, id, from string, resolution, rootCause, userID string, noPartsNeeded bool) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := resolveFromTx(ctx, tx, id, from, resolution, rootCause, userID, noPartsNeeded); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// resolveFromTx: Abschluss-Update in der Transaktion des Aufrufers
// (Service.resolveFrom bucht in derselben Transaktion die vorgemerkten Teile).
func resolveFromTx(ctx context.Context, tx pgx.Tx, id, from string, resolution, rootCause, userID string, noPartsNeeded bool) error {
	// eine im Lesebereich eingetragene Lösung/Ursache bleibt: Lösung wird angehängt, eine leere
	// Ursache lässt die eingetragene stehen (die Zeile ist dabei gesperrt)
	resolution, err := feedtext.ResolutionForClose(ctx, tx, "tasks", id, userID, resolution)
	if err != nil {
		return err
	}
	tag, err := tx.Exec(ctx,
		`UPDATE tasks SET status='resolved', resolution=$1,
		root_cause=CASE WHEN btrim($2::text) = '' THEN root_cause ELSE $2::text END, no_parts_needed=$3,
		resolved_at=NOW(), updated_at=NOW()
		WHERE id=$4 AND status::text NOT IN ('resolved', 'closed') AND ($5::text = '' OR status::text = $5::text)`,
		resolution, rootCause, noPartsNeeded, id, from)
	if err != nil {
		return database.Refused(err)
	}
	if tag.RowsAffected() != 1 {
		if from != "" {
			return errStatusChanged
		}
		return ErrAlreadyClosed
	}
	return nil
}

// checkOpen: Vorprüfung vor dem Abschluss. Schon erledigt → ErrAlreadyClosed;
// mit from: nicht mehr im Status „from“ (oder nicht gefunden) → errStatusChanged.
func (r *Repository) checkOpen(ctx context.Context, id, from string) error {
	var open bool
	err := r.db.QueryRow(ctx, `SELECT status::text NOT IN ('resolved', 'closed') AND ($2::text = '' OR status::text = $2::text)
		FROM tasks WHERE id=$1::uuid`, id, from).Scan(&open)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		if from != "" {
			return errStatusChanged
		}
		return nil // wie bisher: der Fehler kommt aus den folgenden Schritten
	case err != nil:
		return err
	case !open && from != "":
		return errStatusChanged
	case !open:
		return ErrAlreadyClosed
	}
	return nil
}

// claimPendingPart nimmt einen nicht reservierten Eintrag der Merkliste in der
// Abschluss-Transaktion an sich (löscht ihn). true nur für den Aufrufer, der ihn
// wirklich entfernt hat – nur der bucht das Teil. Ein paralleler Abschluss wartet auf
// die gesperrte Zeile; scheitert die Buchung, bleibt der Eintrag mit dem Rollback da.
func claimPendingPart(ctx context.Context, tx pgx.Tx, id string) (bool, error) {
	tag, err := tx.Exec(ctx, `DELETE FROM task_pending_parts WHERE id=$1::uuid AND NOT reserved`, id)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func (r *Repository) GetLinkedFaultID(ctx context.Context, taskID string) (string, error) {
	var id *string
	err := r.db.QueryRow(ctx, `SELECT linked_fault_id::text FROM tasks WHERE id=$1`, taskID).Scan(&id)
	if err != nil || id == nil {
		return "", err
	}
	return *id, nil
}

func (r *Repository) GetLinkedTicketID(ctx context.Context, taskID string) (string, error) {
	var id *string
	err := r.db.QueryRow(ctx, `SELECT linked_ticket_id::text FROM tasks WHERE id=$1`, taskID).Scan(&id)
	if err != nil || id == nil {
		return "", err
	}
	return *id, nil
}

var invService *inventory.Service

func SetInventoryService(inv *inventory.Service) { invService = inv }

var taskLinker *synclink.Linker
var globalTaskRepo *Repository

// SetLinker verbindet das tasks-Modul mit dem synclink-Paket.
func SetLinker(l *synclink.Linker) {
	taskLinker = l
	l.RegisterTask(
		func(ctx context.Context, taskID, status, userID string) error {
			return globalTaskRepo.SetStatusDirect(ctx, taskID, status, userID)
		},
		func(ctx context.Context, taskID, description, userID string) error {
			return globalTaskRepo.AddActionDirect(ctx, taskID, description, userID)
		},
		func(ctx context.Context, taskID string) (string, error) {
			return globalTaskRepo.GetLinkedFaultID(ctx, taskID)
		},
		func(ctx context.Context, taskID string) (string, error) {
			return globalTaskRepo.GetLinkedTicketID(ctx, taskID)
		},
	)
}

// ── Service ──────────────────────────────────────────────────

func (s *Service) AddAction(ctx context.Context, taskID, description, userID string) (*TaskAction, error) {
	if description == "" {
		return nil, fmt.Errorf("beschreibung ist pflicht")
	}
	a, err := s.repo.AddAction(ctx, taskID, description, userID)
	if err == nil && taskLinker != nil {
		taskLinker.OnTaskActionAdded(ctx, taskID, description, userID)
	}
	return a, err
}
func (s *Service) GetActions(ctx context.Context, taskID string) ([]*TaskAction, error) {
	return s.repo.GetActions(ctx, taskID)
}
func (s *Service) DeleteAction(ctx context.Context, taskID, id string) error {
	return s.repo.DeleteAction(ctx, taskID, id)
}
func (s *Service) AddPendingPart(ctx context.Context, taskID string, in *AddPendingPartInput, userID string) (*PendingPart, error) {
	if in.PartID == "" || in.StorageNodeID == "" {
		return nil, fmt.Errorf("Ersatzteil und Lagerort sind Pflicht")
	}
	if in.Qty <= 0 {
		return nil, fmt.Errorf("Menge muss größer als 0 sein")
	}
	if invService != nil {
		// Reservierung: Menge wird sofort vom Lagerort abgebucht
		id, err := invService.Reserve(ctx, "task", taskID, in.PartID, in.StorageNodeID, in.Qty, userID)
		if err != nil {
			return nil, err
		}
		return &PendingPart{ID: id, TaskID: taskID, PartID: in.PartID, StorageNodeID: in.StorageNodeID, Qty: in.Qty, Reserved: true, CreatedBy: userID}, nil
	}
	return s.repo.AddPendingPart(ctx, taskID, in.PartID, in.StorageNodeID, in.Qty, userID)
}
func (s *Service) GetPendingParts(ctx context.Context, taskID string) ([]*PendingPart, error) {
	return s.repo.GetPendingParts(ctx, taskID)
}
func (s *Service) DeletePendingPart(ctx context.Context, taskID, itemID string) error {
	return s.repo.DeletePendingPart(ctx, taskID, itemID)
}
func (s *Service) GetPartsUsage(ctx context.Context, taskID string) ([]*PartUsage, error) {
	return s.repo.GetPartsUsage(ctx, taskID)
}

func (s *Service) UpdateStatus(ctx context.Context, id string, status Status, userID string) error {
	if status == StatusResolved || status == StatusClosed {
		return fmt.Errorf(`bitte die Aufgabe über "Aufgabe lösen" abschließen, nicht über die Status-Auswahl`)
	}
	return s.repo.UpdateStatus(ctx, id, status, userID)
}

// nullUUID: leere Kennung als NULL.
func nullUUID(id string) any {
	if id == "" {
		return nil
	}
	return id
}

// Discard verwirft eine offene Aufgabe (Leitstand) und archiviert sie sofort –
// anders als der Abschluss, der erst nach der Frist archiviert (0.82.102).
func (s *Service) Discard(ctx context.Context, id, userID string) error {
	result, err := s.repo.db.Exec(ctx, `
		UPDATE tasks SET status='closed', archived_at=NOW(), archived_by=$2, updated_at=NOW()
		WHERE id=$1::uuid AND status IN ('open','in_progress','pending')`, id, nullUUID(userID))
	if err != nil {
		return database.Refused(err)
	}
	if result.RowsAffected() != 1 {
		return fmt.Errorf("aufgabe ist nicht mehr offen")
	}
	if taskLinker != nil {
		// Verwerfen bleibt am verknüpften Ticket eines: ein nOK-Bauteil wird davon nicht OK.
		taskLinker.OnTaskStatusChanged(nokctx.WithDiscard(ctx), id, string(StatusClosed), userID)
	}
	return nil
}

func (s *Service) Resolve(ctx context.Context, taskID, resolution, rootCause, userID string, noPartsNeeded bool) error {
	return s.resolveFrom(ctx, taskID, "", resolution, rootCause, userID, noPartsNeeded)
}

// ResolveFrom wie Resolve, aber nur, wenn die Aufgabe noch den Status „from“ hat und
// nicht erledigt ist (Board per Ziehen; Wettlaufschutz über die Datenbank, also auch
// über beide Server). changed = false: inzwischen geändert oder abgeschlossen – dann
// ist nichts abgeschlossen. Geprüft vor dem Buchen der Teile und im Abschluss-Update.
func (s *Service) ResolveFrom(ctx context.Context, taskID, from, resolution, rootCause, userID string, noPartsNeeded bool) (bool, error) {
	if from == "" {
		return false, fmt.Errorf("erwarteter status fehlt")
	}
	err := s.resolveFrom(ctx, taskID, from, resolution, rootCause, userID, noPartsNeeded)
	if errors.Is(err, errStatusChanged) {
		return false, nil
	}
	return err == nil, err
}

func (s *Service) resolveFrom(ctx context.Context, taskID, from, resolution, rootCause, userID string, noPartsNeeded bool) error {
	// schon abgeschlossen bzw. nicht mehr im erwarteten Status → nichts tun
	if err := s.repo.checkOpen(ctx, taskID, from); err != nil {
		return err
	}
	actionCount, err := s.repo.CountActions(ctx, taskID)
	if err != nil {
		return err
	}
	if actionCount == 0 {
		return fmt.Errorf("bitte mindestens eine durchgeführte maßnahme erfassen, bevor die aufgabe gelöst werden kann")
	}
	pendingParts, err := s.repo.GetPendingParts(ctx, taskID)
	if err != nil {
		return err
	}
	if !noPartsNeeded && len(pendingParts) == 0 {
		return fmt.Errorf(`bitte verwendete Ersatzteile erfassen oder "keine Teile benötigt" bestätigen`)
	}
	// Reservierungen verbrauchen, Merkliste leeren, Teile buchen (Warenausgang) und die Aufgabe abschließen in EINER
	// Transaktion: ganz oder gar nicht. Nur wer einen Eintrag entfernt hat, bucht ihn –
	// zwei gleichzeitige Abschlüsse (Board und Assistent, beide Server) buchen ein Teil
	// so nie doppelt; der zweite wartet, bis der erste fertig ist. Scheitert eine
	// Buchung oder das Abschluss-Update, bleibt die Merkliste unverändert und der
	// Vorgang offen.
	tx, err := s.repo.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := inventory.LockRecord(ctx, tx, "task", taskID); err != nil { // vor den Buchungen, sonst Verklemmung mit Reservieren
		return err
	}
	var booked []*inventory.StockMovement
	if invService != nil {
		// Reservierungen sind bereits abgebucht und werden nur noch zum Verbrauch
		// (bedingt auf „reserviert“, ein zweiter Aufruf ändert nichts mehr)
		if booked, err = invService.ConsumeReservationsInTx(ctx, tx, "task", taskID); err != nil {
			return fmt.Errorf("Reservierungen konnten nicht verbucht werden: %w", err)
		}
		// Feste Reihenfolge (Teil, Lagerort): gleichzeitige Abschlüsse sperren die Bestände
		// in derselben Reihenfolge – kein Deadlock zwischen zwei Vorgängen.
		sort.SliceStable(pendingParts, func(i, j int) bool {
			if pendingParts[i].PartID != pendingParts[j].PartID {
				return pendingParts[i].PartID < pendingParts[j].PartID
			}
			return pendingParts[i].StorageNodeID < pendingParts[j].StorageNodeID
		})
		for _, pp := range pendingParts {
			if pp.Reserved {
				continue
			}
			claimed, cerr := claimPendingPart(ctx, tx, pp.ID)
			if cerr != nil {
				return cerr
			}
			if !claimed {
				continue // schon von einem anderen Abschluss gebucht
			}
			m, bookErr := invService.BookInTx(ctx, tx, &inventory.BookMovementInput{
				PartID: pp.PartID, Type: inventory.MovementOut, Qty: pp.Qty,
				StorageNodeID: pp.StorageNodeID, Reference: "Aufgabe " + taskID, TaskID: taskID,
			}, pp.CreatedBy)
			if bookErr != nil {
				return fmt.Errorf("Buchung für Ersatzteil \"%s\" fehlgeschlagen: %w", pp.PartName, bookErr)
			}
			booked = append(booked, m)
		}
	}
	if err := resolveFromTx(ctx, tx, taskID, from, resolution, rootCause, userID, noPartsNeeded); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	inventory.PublishBooked(booked...)
	if taskLinker != nil {
		taskLinker.OnTaskStatusChanged(ctx, taskID, "resolved", userID)
	}
	return nil
}

// UpdateStatusFrom wechselt zwischen offenen Status nur, wenn der Status noch
// „from“ ist und die Aufgabe nicht archiviert (Board per Ziehen, Wettlaufschutz).
// changed = false: inzwischen geändert, nichts geschrieben. Danach Abgleich
// verknüpfter Vorgänge wie UpdateStatus (den Verlauf schreibt der Aufrufer).
func (s *Service) UpdateStatusFrom(ctx context.Context, id, from string, status Status, userID string) (bool, error) {
	changed, err := s.UpdateStatusIn(ctx, s.repo.db, id, from, status)
	if changed {
		s.StatusChanged(ctx, id, status, userID)
	}
	return changed, err
}

// UpdateStatusIn schreibt den Wechsel wie UpdateStatusFrom über db – auch in einer Transaktion des
// Aufrufers. Nach dem Commit StatusChanged aufrufen.
func (s *Service) UpdateStatusIn(ctx context.Context, db statusExec, id, from string, status Status) (bool, error) {
	if status == StatusResolved || status == StatusClosed {
		return false, fmt.Errorf(`bitte die Aufgabe über "Aufgabe lösen" abschließen, nicht über die Status-Auswahl`)
	}
	tag, err := db.Exec(ctx, `UPDATE tasks SET status=$1, updated_at=NOW()
		WHERE id=$2::uuid AND status::text=$3 AND archived_at IS NULL`, status, id, from)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

type statusExec interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

// StatusChanged: Abgleich verknüpfter Vorgänge nach einem Statuswechsel.
func (s *Service) StatusChanged(ctx context.Context, id string, status Status, userID string) {
	if taskLinker != nil && userID != "" {
		taskLinker.OnTaskStatusChanged(ctx, id, string(status), userID)
	}
}
