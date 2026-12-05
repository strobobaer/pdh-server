package inventory

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/pkg/database"
)

// Ersatzteil-Reservierung
//
// Ein fuer einen Vorgang (Stoerung, Ticket, Aufgabe, Wartung) vorgemerktes
// Teil wird sofort vom Lagerort abgebucht (Bewegung 'reserve'). Der Bestand
// zeigt damit nur noch die freie Menge, die reservierte steht in Klammern
// daneben. Beim Abschluss des Vorgangs wird die Reservierung zum Verbrauch
// ('out'); nicht benoetigte Mengen werden zurueckgebucht ('unreserve').
// Die Rueckbuchung selbst erledigt der Datenbank-Trigger
// pdh_reservation_return (Migration 090), damit sie auch beim Loeschen des
// Vorgangs greift.

type reservationKind struct {
	table  string // Vormerk-Tabelle
	refCol string // Spalte des Vorgangs in der Vormerk-Tabelle
	label  string
	url    string
	src    string // Tabelle des Vorgangs
	title  string // Titelspalte in src
}

var reservationKinds = map[string]reservationKind{
	"fault":            {"fault_pending_parts", "fault_id", "Störung", "/faults/", "faults", "title"},
	"ticket":           {"ticket_pending_parts", "ticket_id", "Ticket", "/tickets/", "tickets", "title"},
	"task":             {"task_pending_parts", "task_id", "Aufgabe", "/tasks/", "tasks", "title"},
	"maintenance_task": {"maintenance_task_pending_parts", "task_id", "Wartung", "/maintenance/tasks/", "maintenance_tasks", "title"},
	// Reservierung direkt auf eine Anlage (Buchungserfassung per Etiketten-QR, Migration 132)
	"infrastructure": {"infrastructure_pending_parts", "infrastructure_id", "Anlage", "/infrastructure/", "infrastructure", "name"},
}

func kindOf(kind string) (reservationKind, error) {
	k, ok := reservationKinds[kind]
	if !ok {
		return k, fmt.Errorf("unbekannte Vorgangsart %q", kind)
	}
	return k, nil
}

// Reservation: eine aktive Reservierung (fuer die Lager-Detailseite).
type Reservation struct {
	ID            string    `json:"id"`
	Kind          string    `json:"kind"`
	KindLabel     string    `json:"kind_label"`
	RefID         string    `json:"ref_id"`
	RefTitle      string    `json:"ref_title"`
	RefURL        string    `json:"ref_url"`
	PartID        string    `json:"part_id"`
	StorageNodeID string    `json:"storage_node_id"`
	StorageName   string    `json:"storage_name"`
	Qty           float64   `json:"qty"`
	CreatedByName string    `json:"created_by_name"`
	CreatedAt     time.Time `json:"created_at"`
}

func fmtQty(q float64) string { return strconv.FormatFloat(q, 'f', -1, 64) }

// Reserve bucht qty vom Lagerort ab und legt die Reservierung beim Vorgang
// an. Liefert die ID des Vormerk-Eintrags. Nur an offenen Vorgängen (ErrRecordClosed u. a.).
// Dieselbe Einmal-Kennung (OnceContext) bucht nur einmal und liefert dieselbe ID.
func (s *Service) Reserve(ctx context.Context, kind, refID, partID, storageNodeID string, qty float64, userID string) (string, error) {
	_, err := kindOf(kind)
	if err != nil {
		return "", err
	}
	partID, storageNodeID = normID(partID), normID(storageNodeID)
	if partID == "" || storageNodeID == "" {
		return "", errors.New("Ersatzteil und Lagerort sind Pflicht")
	}
	if qty <= 0 {
		return "", errors.New("Menge muss größer als 0 sein")
	}
	if err := checkQty(qty); err != nil {
		return "", err
	}
	tx, err := s.repo.db.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	in := &ReserveInput{Kind: kind, RefID: refID, PartID: partID, StorageNodeID: storageNodeID, Qty: qty}
	prev, done, keep, err := reserveOnce(ctx, tx, in, userID)
	if err != nil || done {
		return prev, err
	}
	// Der Vorgang muss offen sein und es bis zum Commit bleiben (wartet auf einen laufenden Abschluss)
	if err := lockOpenRecord(ctx, tx, kind, refID); err != nil {
		return "", err
	}
	// Inventurprüfung in der Transaktion unter der geteilten Inventursperre (vor den Zeilensperren von Teil und Platz)
	locked, err := lockedTx(ctx, tx, storageNodeID)
	if err != nil {
		return "", err
	}
	if locked {
		return "", errors.New("dieser Lagerort ist aktuell durch eine laufende Inventur gesperrt")
	}

	id, m, err := reserveTx(ctx, tx, in, userID)
	if err != nil {
		return "", err
	}
	if err := keep(id); err != nil {
		return "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	if eventBus != nil {
		eventBus.Publish("inventory.booked", map[string]interface{}{
			"part_id": m.PartID, "type": string(m.Type), "qty": m.Qty,
			"qty_before": m.QtyBefore, "qty_after": m.QtyAfter,
			"storage_node_id": m.StorageNodeID, "created_by": m.CreatedBy,
		})
	}
	return id, nil
}

// ReturnReservation bucht qty einer Reservierung an den Lagerort zurueck
// (qty <= 0 oder >= reservierte Menge: alles, der Eintrag entfaellt). Bei
// einer alten, noch nicht abgebuchten Vormerkung wird nur die Menge
// verringert bzw. der Eintrag entfernt. refID muss zum Eintrag passen. Liegt der
// Lagerort in einer laufenden Inventur, lehnt der Trigger ab (database.Refusal).
func (s *Service) ReturnReservation(ctx context.Context, kind, refID, id string, qty float64, userID string) (float64, error) {
	k, err := kindOf(kind)
	if err != nil {
		return 0, err
	}
	tx, err := s.repo.db.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	if userID != "" {
		if _, err := tx.Exec(ctx, `SELECT set_config('pdh.user_id', $1, true)`, userID); err != nil {
			return 0, err
		}
	}
	var cur float64
	if err := tx.QueryRow(ctx, `SELECT qty::float8 FROM `+k.table+` WHERE id=$1::uuid AND `+k.refCol+`=$2::uuid FOR UPDATE`, id, refID).Scan(&cur); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, errors.New("Reservierung nicht gefunden")
		}
		return 0, err
	}
	back := qty
	if qty <= 0 || qty >= cur {
		back = cur
		_, err = tx.Exec(ctx, `DELETE FROM `+k.table+` WHERE id=$1`, id)
	} else {
		_, err = tx.Exec(ctx, `UPDATE `+k.table+` SET qty = qty - $2 WHERE id=$1`, id, qty)
	}
	if err != nil { // läuft am Lagerort eine Inventur, lehnt der Auslöser ab
		return 0, database.Refused(err)
	}
	return back, tx.Commit(ctx)
}

// ConsumeReservations: beim Abschluss des Vorgangs werden alle abgebuchten
// Reservierungen zum Verbrauch (Bewegung 'reserve' -> 'out', Rueckbuchungen
// 'unreserve' -> 'in'). Der Bestand aendert sich dabei nicht mehr.
// Alte, noch nicht abgebuchte Vormerkungen bleiben stehen und werden vom
// Modul wie bisher gebucht.
func (s *Service) ConsumeReservations(ctx context.Context, kind, refID string) error {
	k, err := kindOf(kind)
	if err != nil {
		return err
	}
	tx, err := s.repo.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	sub := `SELECT id FROM ` + k.table + ` WHERE ` + k.refCol + `=$1::uuid AND reserved`
	if _, err := tx.Exec(ctx, `UPDATE stock_movements SET type = CASE type WHEN 'reserve' THEN 'out'::stock_movement_type ELSE 'in'::stock_movement_type END,
			notes = CASE WHEN COALESCE(notes,'') = '' THEN 'aus Reservierung' ELSE notes || ' · aus Reservierung' END
		WHERE reservation_id IN (`+sub+`) AND type IN ('reserve', 'unreserve')`, refID); err != nil {
		return err
	}
	// reserved=false vor dem Loeschen: der Trigger bucht dann nichts zurueck
	if _, err := tx.Exec(ctx, `UPDATE `+k.table+` SET reserved = false WHERE `+k.refCol+`=$1::uuid AND reserved`, refID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM `+k.table+` t WHERE t.`+k.refCol+`=$1::uuid AND NOT t.reserved
			AND EXISTS (SELECT 1 FROM stock_movements sm WHERE sm.reservation_id = t.id)`, refID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ConsumeReservation: eine einzelne Reservierung als verbraucht buchen
// (z. B. Anlagen-Reservierung, die keinen Vorgangsabschluss hat). Wie
// ConsumeReservations, nur für einen Eintrag.
func (s *Service) ConsumeReservation(ctx context.Context, kind, refID, id string) error {
	k, err := kindOf(kind)
	if err != nil {
		return err
	}
	tx, err := s.repo.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `UPDATE `+k.table+` SET reserved = false WHERE id = $1::uuid AND `+k.refCol+` = $2::uuid AND reserved`, id, refID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errors.New("Reservierung nicht gefunden")
	}
	if _, err := tx.Exec(ctx, `UPDATE stock_movements SET type = CASE type WHEN 'reserve' THEN 'out'::stock_movement_type ELSE 'in'::stock_movement_type END,
			notes = CASE WHEN COALESCE(notes,'') = '' THEN 'aus Reservierung' ELSE notes || ' · aus Reservierung' END
		WHERE reservation_id = $1::uuid AND type IN ('reserve', 'unreserve')`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM `+k.table+` WHERE id = $1::uuid`, id); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Reservations: aktive Reservierungen eines Teils (partID leer: alle).
func (s *Service) Reservations(ctx context.Context, partID string) ([]*Reservation, error) {
	var parts []string
	for kind, k := range reservationKinds {
		parts = append(parts, `SELECT rv.id::text, '`+kind+`', rv.ref_id::text, COALESCE(x.`+k.title+`::text,''), rv.part_id::text,
			rv.storage_node_id::text, COALESCE(sn.name,''), rv.qty::float8, COALESCE(u.first_name || ' ' || u.last_name, ''), rv.created_at
			FROM spare_part_reservations rv
			JOIN `+k.src+` x ON x.id = rv.ref_id
			LEFT JOIN storage_nodes sn ON sn.id = rv.storage_node_id
			LEFT JOIN users u ON u.id = rv.created_by
			WHERE rv.kind = '`+kind+`' AND ($1 = '' OR rv.part_id::text = $1)`)
	}
	rows, err := s.repo.db.Query(ctx, `SELECT * FROM (`+strings.Join(parts, " UNION ALL ")+`) q ORDER BY 10`, partID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Reservation
	for rows.Next() {
		r := &Reservation{}
		if err := rows.Scan(&r.ID, &r.Kind, &r.RefID, &r.RefTitle, &r.PartID, &r.StorageNodeID, &r.StorageName,
			&r.Qty, &r.CreatedByName, &r.CreatedAt); err != nil {
			return nil, err
		}
		k := reservationKinds[r.Kind]
		r.KindLabel, r.RefURL = k.label, k.url+r.RefID
		out = append(out, r)
	}
	return out, rows.Err()
}
