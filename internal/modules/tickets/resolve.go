package tickets

import (
	"pdh/internal/core/rowtag"
	"pdh/internal/core/feedtext"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"pdh/internal/modules/inventory"
	"pdh/pkg/database"
	"pdh/pkg/middleware"
	"pdh/pkg/response"
)

// ── Maßnahmen-Verlauf ────────────────────────────────────────

type TicketAction struct {
	ID            string    `json:"id"`
	TicketID      string    `json:"ticket_id"`
	Description   string    `json:"description"`
	CreatedBy     string    `json:"created_by"`
	CreatedByName string    `json:"created_by_name,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
}

func (r *Repository) AddAction(ctx context.Context, ticketID, description, userID string) (*TicketAction, error) {
	a := &TicketAction{TicketID: ticketID, Description: description, CreatedBy: userID}
	err := r.db.QueryRow(ctx, `
		INSERT INTO ticket_actions (id, ticket_id, description, created_by, origin)
		VALUES (pdh_uuid_v7(), $1, $2, $3, NULLIF($4, ''))
		RETURNING id, created_at`,
		ticketID, description, userID, rowtag.Origin(ctx),
	).Scan(&a.ID, &a.CreatedAt)
	return a, err
}

func (r *Repository) GetActions(ctx context.Context, ticketID string) ([]*TicketAction, error) {
	rows, err := r.db.Query(ctx, `
		SELECT ta.id, ta.ticket_id, ta.description, ta.created_by, u.first_name || ' ' || u.last_name, ta.created_at
		FROM ticket_actions ta
		JOIN users u ON ta.created_by = u.id
		WHERE ta.ticket_id = $1
		ORDER BY ta.created_at`, ticketID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*TicketAction
	for rows.Next() {
		a := &TicketAction{}
		if err := rows.Scan(&a.ID, &a.TicketID, &a.Description, &a.CreatedBy, &a.CreatedByName, &a.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (r *Repository) CountActions(ctx context.Context, ticketID string) (int, error) {
	var n int
	err := r.db.QueryRow(ctx, `SELECT COUNT(*) FROM ticket_actions WHERE ticket_id=$1`, ticketID).Scan(&n)
	return n, err
}

// ErrActionNotFound: die Maßnahme gibt es nicht oder sie gehört zu einem anderen Ticket.
var ErrActionNotFound = errors.New("maßnahme nicht gefunden")

// DeleteAction löscht die Maßnahme nur, wenn sie zum Ticket ticketID gehört.
func (r *Repository) DeleteAction(ctx context.Context, ticketID, id string) error {
	tag, err := r.db.Exec(ctx, `DELETE FROM ticket_actions WHERE id=$1 AND ticket_id=$2`, id, ticketID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrActionNotFound
	}
	return nil
}

// ── Ersatzteil-Merkliste (Buchung erst beim Schließen) ────────

type PendingPart struct {
	ID            string    `json:"id"`
	TicketID      string    `json:"ticket_id"`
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

func (r *Repository) AddPendingPart(ctx context.Context, ticketID, partID, storageNodeID string, qty float64, userID string) (*PendingPart, error) {
	p := &PendingPart{TicketID: ticketID, PartID: partID, StorageNodeID: storageNodeID, Qty: qty, CreatedBy: userID}
	err := r.db.QueryRow(ctx, `
		INSERT INTO ticket_pending_parts (id, ticket_id, part_id, storage_node_id, qty, created_by)
		VALUES (pdh_uuid_v7(), $1, $2, $3, $4, $5)
		RETURNING id, created_at`,
		ticketID, partID, storageNodeID, qty, userID,
	).Scan(&p.ID, &p.CreatedAt)
	return p, err
}

func (r *Repository) GetPendingParts(ctx context.Context, ticketID string) ([]*PendingPart, error) {
	rows, err := r.db.Query(ctx, `
		SELECT tp.id, tp.ticket_id, tp.part_id, sp.name, sp.part_number, tp.reserved,
			tp.storage_node_id, sn.name, tp.qty, tp.created_by, u.first_name || ' ' || u.last_name, tp.created_at
		FROM ticket_pending_parts tp
		JOIN spare_parts sp ON tp.part_id = sp.id
		JOIN storage_nodes sn ON tp.storage_node_id = sn.id
		JOIN users u ON tp.created_by = u.id
		WHERE tp.ticket_id = $1
		ORDER BY tp.created_at`, ticketID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*PendingPart
	for rows.Next() {
		p := &PendingPart{}
		if err := rows.Scan(&p.ID, &p.TicketID, &p.PartID, &p.PartName, &p.PartNumber, &p.Reserved,
			&p.StorageNodeID, &p.StorageName, &p.Qty, &p.CreatedBy, &p.CreatedByName, &p.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// DeletePendingPart entfernt einen Eintrag der Merkliste – nur, wenn er zu diesem Ticket gehört.
func (r *Repository) DeletePendingPart(ctx context.Context, ticketID, itemID string) error {
	return inventory.DeletePending(ctx, r.db, "ticket", ticketID, itemID)
}

// PartUsage: ein tatsächlich für dieses Ticket gebuchtes Ersatzteil
// (stock_movements.ticket_id).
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

func (r *Repository) GetPartsUsage(ctx context.Context, ticketID string) ([]*PartUsage, error) {
	rows, err := r.db.Query(ctx, `
		SELECT sm.id, sm.part_id, sp.name, sp.part_number, (sm.qty_before - sm.qty_after), sm.created_by,
			u.first_name || ' ' || u.last_name, sm.created_at
		FROM stock_movements sm
		JOIN spare_parts sp ON sm.part_id = sp.id
		JOIN users u ON sm.created_by = u.id
		WHERE sm.ticket_id = $1
		ORDER BY sm.created_at DESC`, ticketID)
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

// ── Resolve (Ticket lösen) ───────────────────────────────────

// quickResolve setzt ein noch offenes Ticket ohne Pflichtprüfung auf gelöst (keine
// Teile benötigt); ein schon erledigtes bleibt, wie es ist (Lösung, Abschlusszeit).
// Eine leere Ursache überschreibt eine schon gespeicherte nicht (die zählt für die
// Ursachen-Pflicht mit). archive: danach sofort archivieren (Verwerfen im Leitstand,
// POST /records/…/archive); sonst archiviert erst der Tageslauf nach der Frist.
// resolved: jetzt erledigt.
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
	if err := tx.QueryRow(ctx, `SELECT status::text IN ('resolved', 'closed') FROM tickets WHERE id = $1::uuid FOR UPDATE`,
		id).Scan(&final); err != nil {
		return false, err
	}
	if !final {
		if archive { // Verwerfen: am Bauteil einer nOK-Meldung ändert sich nichts
			if _, err := tx.Exec(ctx, `SELECT set_config('pdh.nok_discard', '1', true)`); err != nil {
				return false, err
			}
		}
		if err := resolveFromTx(ctx, tx, id, "", true, resolution, rootCause, userID, true); err != nil {
			return false, err
		}
		resolved = true
	}
	if archive {
		// nur, was noch nicht archiviert ist – ein schon archiviertes behält Zeit, Person
		// und updated_at (c2.5)
		if _, err := tx.Exec(ctx, `UPDATE tickets SET archived_by = $2::uuid, archived_at = NOW(), updated_at = NOW()
			WHERE id = $1::uuid AND archived_at IS NULL`, id, nullUUID(userID)); err != nil {
			return false, err
		}
	}
	return resolved, tx.Commit(ctx)
}

// nullUUID: leere Kennung als NULL.
func nullUUID(id string) any {
	if id == "" {
		return nil
	}
	return id
}

// errStatusChanged: das Ticket hat nicht mehr den erwarteten Status (ResolveFrom).
var errStatusChanged = errors.New("ticket inzwischen geändert")

// ErrAlreadyClosed: das Ticket ist schon gelöst bzw. geschlossen (z. B. eben auf dem
// Board oder am anderen Server) – Service.Resolve schließt nie zweimal ab, nichts
// wird gebucht oder überschrieben. Der Text ist für Anwender (übersetzt über tr).
var ErrAlreadyClosed = errors.New("Inzwischen geändert – bitte die Seite neu laden.")

// resolveFrom wie Resolve. onlyOpen oder from != "": nur, wenn das Ticket noch nicht
// erledigt ist (und mit from noch im Status „from“) – sonst errStatusChanged (from
// gesetzt) bzw. ErrAlreadyClosed und nichts geschrieben. Seit 0.82.102 archiviert der
// Abschluss nicht mehr; geprüft wird deshalb der Status, nicht das Archiv.
func (r *Repository) resolveFrom(ctx context.Context, id, from string, onlyOpen bool, resolution, rootCause, userID string, noPartsNeeded bool) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := resolveFromTx(ctx, tx, id, from, onlyOpen, resolution, rootCause, userID, noPartsNeeded); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// resolveFromTx: Abschluss-Update samt Verlauf in der Transaktion des Aufrufers
// (Service.resolveFrom bucht in derselben Transaktion die vorgemerkten Teile).
func resolveFromTx(ctx context.Context, tx pgx.Tx, id, from string, onlyOpen bool, resolution, rootCause, userID string, noPartsNeeded bool) error {
	guard := onlyOpen || from != ""
	// eine im Lesebereich eingetragene Lösung bleibt: der Text wird angehängt (Zeile gesperrt)
	resolution, err := feedtext.ResolutionForClose(ctx, tx, "tickets", id, userID, resolution)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `SELECT set_config('pdh.nok_actor', $1::text, true), set_config('pdh.nok_outcome', $2::text, true)`,
		userID, componentOutcome(ctx)); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx,
		`UPDATE tickets SET status='resolved', resolution=$1,
		root_cause=CASE WHEN btrim($2::text) = '' THEN root_cause ELSE $2::text END, no_parts_needed=$3,
		resolved_at=NOW(), updated_at=NOW()
		WHERE id=$4 AND (NOT $6::bool OR status::text NOT IN ('resolved', 'closed')) AND ($5::text = '' OR status::text = $5::text)`,
		resolution, rootCause, noPartsNeeded, id, from, guard)
	if err != nil {
		return database.Refused(err)
	}
	if guard && tag.RowsAffected() != 1 {
		if from != "" {
			return errStatusChanged
		}
		return ErrAlreadyClosed
	}
	// Verlauf wie bisher „am Rande“: ein Fehler hier hält den Abschluss nicht auf
	// (eigener Sicherungspunkt, damit die Transaktion gültig bleibt)
	if sp, err := tx.Begin(ctx); err == nil {
		if _, err := sp.Exec(ctx, `INSERT INTO record_history (ref_type, ref_id, action, field_name, new_value, created_by, message)
			VALUES ('ticket', $1, 'resolved', 'status', 'resolved', $2, 'Ticket gelöst')`, id, userID); err != nil {
			_ = sp.Rollback(ctx)
		} else {
			_ = sp.Commit(ctx)
		}
	}
	return nil
}

// checkOpen: Vorprüfung vor dem Abschluss. Schon erledigt → ErrAlreadyClosed;
// mit from: nicht mehr im Status „from“ (oder nicht gefunden) → errStatusChanged.
func (r *Repository) checkOpen(ctx context.Context, id, from string) error {
	var open bool
	err := r.db.QueryRow(ctx, `SELECT status::text NOT IN ('resolved', 'closed') AND ($2::text = '' OR status::text = $2::text)
		FROM tickets WHERE id=$1::uuid`, id, from).Scan(&open)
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
	tag, err := tx.Exec(ctx, `DELETE FROM ticket_pending_parts WHERE id=$1::uuid AND NOT reserved`, id)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

var invService *inventory.Service

// SetInventoryService verbindet das tickets-Modul mit dem Lager-Service
// (wird in main.go gesetzt) - noetig, um vorgemerkte Ersatzteile beim
// Loesen tatsaechlich zu buchen.
func SetInventoryService(inv *inventory.Service) { invService = inv }

// Resolve schließt ein Ticket ab: mindestens eine Maßnahme ist Pflicht,
// Ersatzteile ODER die "keine Teile benötigt"-Bestätigung ebenso. Beim
// Abschluss werden alle vorgemerkten Ersatzteile tatsächlich gebucht
// (Warenausgang, verknüpft mit dem Ticket). Alarm-Tickets brauchen eine
// Ursache (ErrRootCauseRequired) – geprüft, bevor etwas gebucht wird.
func (s *Service) Resolve(ctx context.Context, ticketID, resolution, rootCause, userID string, noPartsNeeded bool) error {
	return s.resolveFrom(ctx, ticketID, "", resolution, rootCause, userID, noPartsNeeded)
}

// ResolveFrom wie Resolve, aber nur, wenn das Ticket noch den Status „from“ hat und
// nicht erledigt ist (Board per Ziehen; Wettlaufschutz über die Datenbank, also auch
// über beide Server). changed = false: inzwischen geändert oder abgeschlossen – dann
// ist nichts abgeschlossen. Geprüft vor dem Buchen der Teile und im Abschluss-Update.
func (s *Service) ResolveFrom(ctx context.Context, ticketID, from, resolution, rootCause, userID string, noPartsNeeded bool) (bool, error) {
	if from == "" {
		return false, fmt.Errorf("erwarteter status fehlt")
	}
	err := s.resolveFrom(ctx, ticketID, from, resolution, rootCause, userID, noPartsNeeded)
	if errors.Is(err, errStatusChanged) {
		return false, nil
	}
	return err == nil, err
}

func (s *Service) resolveFrom(ctx context.Context, ticketID, from, resolution, rootCause, userID string, noPartsNeeded bool) error {
	// schon abgeschlossen bzw. nicht mehr im erwarteten Status → nichts tun
	if err := s.repo.checkOpen(ctx, ticketID, from); err != nil {
		return err
	}
	if err := s.repo.RequireRootCause(ctx, ticketID, rootCause); err != nil {
		return err
	}
	actionCount, err := s.repo.CountActions(ctx, ticketID)
	if err != nil {
		return err
	}
	if actionCount == 0 {
		return fmt.Errorf("bitte mindestens eine durchgeführte maßnahme erfassen, bevor das ticket geschlossen werden kann")
	}

	pendingParts, err := s.repo.GetPendingParts(ctx, ticketID)
	if err != nil {
		return err
	}
	if !noPartsNeeded && len(pendingParts) == 0 {
		return fmt.Errorf(`bitte verwendete Ersatzteile erfassen oder "keine Teile benötigt" bestätigen`)
	}

	// Reservierungen sind bereits abgebucht und werden nur noch zum Verbrauch
	// (bedingt auf „reserviert“, ein zweiter Aufruf ändert nichts mehr)
	if invService != nil {
		if err := invService.ConsumeReservations(ctx, "ticket", ticketID); err != nil {
			return fmt.Errorf("Reservierungen konnten nicht verbucht werden: %w", err)
		}
	}
	// Merkliste leeren, Teile buchen und Ticket abschließen in EINER Transaktion: ganz
	// oder gar nicht. Nur wer einen Eintrag entfernt hat, bucht ihn – zwei gleichzeitige
	// Abschlüsse (Board und Assistent, beide Server) buchen ein Teil so nie doppelt; der
	// zweite wartet, bis der erste fertig ist. Scheitert eine Buchung oder das
	// Abschluss-Update, bleibt die Merkliste unverändert und das Ticket offen.
	tx, err := s.repo.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := inventory.LockRecord(ctx, tx, "ticket", ticketID); err != nil { // vor den Buchungen, sonst Verklemmung mit Reservieren
		return err
	}
	var booked []*inventory.StockMovement
	if invService != nil {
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
				StorageNodeID: pp.StorageNodeID, Reference: "Ticket " + ticketID, TicketID: ticketID,
			}, pp.CreatedBy)
			if bookErr != nil {
				return fmt.Errorf("Buchung für Ersatzteil \"%s\" fehlgeschlagen: %w", pp.PartName, bookErr)
			}
			booked = append(booked, m)
		}
	}
	if err := resolveFromTx(ctx, tx, ticketID, from, true, resolution, rootCause, userID, noPartsNeeded); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	inventory.PublishBooked(booked...)
	if eventBus != nil {
		eventBus.Publish("ticket.resolved", map[string]interface{}{
			"id": ticketID, "resolved_by": userID,
		})
	}
	if ticketLinker != nil {
		ticketLinker.OnTicketStatusChanged(ctx, ticketID, "resolved", userID)
	}
	return nil
}

// QuickResolve schließt ein Ticket OHNE die Pflichtprüfung (Maßnahmen/
// Ersatzteile) ab - für den generischen Archivieren-Weg (RecordArchiveWeb),
// z.B. bei versehentlich angelegten Datensätzen, das Verwerfen im Leitstand und
// den Abgleich. Die Ursachen-Pflicht der Alarm-Tickets gilt auch hier. Ein schon
// erledigtes Ticket wird nicht noch einmal abgeschlossen. archive: zusätzlich
// sofort archivieren (Verwerfen, POST /records/…/archive) – sonst archiviert erst der
// Tageslauf nach der Frist (0.82.102).
func (s *Service) QuickResolve(ctx context.Context, ticketID, resolution, rootCause, userID string, archive bool) error {
	if err := s.repo.RequireRootCause(ctx, ticketID, rootCause); err != nil {
		return err
	}
	resolved, err := s.repo.quickResolve(ctx, ticketID, resolution, rootCause, userID, archive)
	if err == nil && resolved && eventBus != nil {
		eventBus.Publish("ticket.resolved", map[string]interface{}{
			"id": ticketID, "resolved_by": userID,
		})
	}
	return err
}

// ── Service-Wrapper ──────────────────────────────────────────

func (s *Service) AddAction(ctx context.Context, ticketID, description, userID string) (*TicketAction, error) {
	if strings.TrimSpace(description) == "" {
		return nil, fmt.Errorf("beschreibung ist pflicht")
	}
	a, err := s.repo.AddAction(ctx, ticketID, description, userID)
	if err == nil && ticketLinker != nil {
		ticketLinker.OnTicketActionAdded(ctx, ticketID, description, userID)
	}
	return a, err
}
func (s *Service) GetActions(ctx context.Context, ticketID string) ([]*TicketAction, error) {
	return s.repo.GetActions(ctx, ticketID)
}
func (s *Service) DeleteAction(ctx context.Context, ticketID, id string) error {
	return s.repo.DeleteAction(ctx, ticketID, id)
}
func (s *Service) AddPendingPart(ctx context.Context, ticketID string, in *AddPendingPartInput, userID string) (*PendingPart, error) {
	if in.PartID == "" || in.StorageNodeID == "" {
		return nil, fmt.Errorf("Ersatzteil und Lagerort sind Pflicht")
	}
	if in.Qty <= 0 {
		return nil, fmt.Errorf("Menge muss größer als 0 sein")
	}
	if invService != nil {
		// Reservierung: Menge wird sofort vom Lagerort abgebucht
		id, err := invService.Reserve(ctx, "ticket", ticketID, in.PartID, in.StorageNodeID, in.Qty, userID)
		if err != nil {
			return nil, err
		}
		return &PendingPart{ID: id, TicketID: ticketID, PartID: in.PartID, StorageNodeID: in.StorageNodeID, Qty: in.Qty, Reserved: true, CreatedBy: userID}, nil
	}
	return s.repo.AddPendingPart(ctx, ticketID, in.PartID, in.StorageNodeID, in.Qty, userID)
}
func (s *Service) GetPendingParts(ctx context.Context, ticketID string) ([]*PendingPart, error) {
	return s.repo.GetPendingParts(ctx, ticketID)
}
func (s *Service) DeletePendingPart(ctx context.Context, ticketID, itemID string) error {
	return s.repo.DeletePendingPart(ctx, ticketID, itemID)
}
func (s *Service) GetPartsUsage(ctx context.Context, ticketID string) ([]*PartUsage, error) {
	return s.repo.GetPartsUsage(ctx, ticketID)
}

// ── Handler ──────────────────────────────────────────────────

func (h *Handler) Resolve(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var in struct {
		Resolution    string `json:"resolution"`
		RootCause     string `json:"root_cause"`
		NoPartsNeeded bool   `json:"no_parts_needed"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		response.Error(w, http.StatusBadRequest, "ungültige eingabe")
		return
	}
	userID, _ := r.Context().Value(middleware.UserIDKey).(string)
	if err := h.svc.Resolve(r.Context(), id, in.Resolution, in.RootCause, userID, in.NoPartsNeeded); err != nil {
		response.Fail(w, errStatus(err), err)
		return
	}
	response.JSON(w, http.StatusOK, map[string]string{"status": "resolved"})
}

func (h *Handler) AddAction(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Description string `json:"description"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		response.Error(w, http.StatusBadRequest, "ungültige eingabe")
		return
	}
	userID, _ := r.Context().Value(middleware.UserIDKey).(string)
	a, err := h.svc.AddAction(r.Context(), chi.URLParam(r, "id"), in.Description, userID)
	if err != nil {
		response.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	response.JSON(w, http.StatusCreated, a)
}

func (h *Handler) GetActions(w http.ResponseWriter, r *http.Request) {
	actions, err := h.svc.GetActions(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		response.Error(w, http.StatusInternalServerError, err.Error())
		return
	}
	response.JSON(w, http.StatusOK, actions)
}

func (h *Handler) DeleteAction(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.DeleteAction(r.Context(), chi.URLParam(r, "id"), chi.URLParam(r, "actionID")); err != nil {
		if errors.Is(err, ErrActionNotFound) {
			response.Error(w, http.StatusNotFound, err.Error())
			return
		}
		response.Error(w, http.StatusInternalServerError, err.Error())
		return
	}
	response.JSON(w, http.StatusOK, map[string]string{"status": "gelöscht"})
}

func (h *Handler) AddPendingPart(w http.ResponseWriter, r *http.Request) {
	var in AddPendingPartInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		response.Error(w, http.StatusBadRequest, "ungültige eingabe")
		return
	}
	id := chi.URLParam(r, "id")
	if code, msg := h.PendingPartAllowed.Reserve(r, id, in.PartID, in.StorageNodeID); code != 0 {
		response.Error(w, code, msg)
		return
	}
	userID, _ := r.Context().Value(middleware.UserIDKey).(string)
	p, err := h.svc.AddPendingPart(inventory.OnceContext(r), id, &in, userID)
	if err != nil {
		response.Fail(w, http.StatusBadRequest, err)
		return
	}
	response.JSON(w, http.StatusCreated, p)
}

func (h *Handler) GetPendingParts(w http.ResponseWriter, r *http.Request) {
	parts, err := h.svc.GetPendingParts(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		response.Error(w, http.StatusInternalServerError, err.Error())
		return
	}
	response.JSON(w, http.StatusOK, parts)
}

func (h *Handler) DeletePendingPart(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if code, msg := h.PendingPartAllowed.Remove(r, id); code != 0 {
		response.Error(w, code, msg)
		return
	}
	if err := h.svc.DeletePendingPart(r.Context(), id, chi.URLParam(r, "partItemID")); err != nil {
		response.Fail(w, http.StatusInternalServerError, err)
		return
	}
	response.JSON(w, http.StatusOK, map[string]string{"status": "entfernt"})
}

func (h *Handler) GetPartsUsage(w http.ResponseWriter, r *http.Request) {
	usage, err := h.svc.GetPartsUsage(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		response.Error(w, http.StatusInternalServerError, err.Error())
		return
	}
	response.JSON(w, http.StatusOK, usage)
}
