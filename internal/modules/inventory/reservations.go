package inventory

import (
	"context"
	"errors"
	"fmt"
	"net/http"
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
// daneben. Beim Abschluss des Vorgangs kommt zur Reservierung eine bestands-
// neutrale Folgebuchung 'consume' (Verbrauch); nicht benoetigte Mengen werden
// zurueckgebucht ('unreserve'). Vorhandene Buchungen werden nie geaendert.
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
	if err := busyTx(ctx, tx, storageNodeID); err != nil {
		return "", err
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

// ConsumeReservations: beim Abschluss des Vorgangs werden alle abgebuchten Reservierungen zum
// Verbrauch. Die Reservierung bleibt als Bewegung „reserve“ stehen; je Reservierung kommt eine
// Folgebuchung „consume“ dazu (Menge = reserviert minus zurückgebucht, Bestand vorher = nachher –
// das Material war schon abgebucht, FE-18, B3). Nichts Vorhandenes wird geändert (festgeschrieben,
// Migration 282). Die Folgebuchung ändert keinen Bestand und läuft deshalb auch während einer
// Inventur und bei gesperrten Teilen. Alte, noch nicht abgebuchte Vormerkungen bleiben stehen und
// werden vom Modul wie bisher gebucht. Eigene Transaktion – der Abschluss eines Vorgangs nimmt
// ConsumeReservationsInTx.
func (s *Service) ConsumeReservations(ctx context.Context, kind, refID string) error {
	tx, err := s.repo.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	moves, err := s.ConsumeReservationsInTx(ctx, tx, kind, refID)
	if err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	PublishBooked(moves...)
	return nil
}

// keepReservedKey: siehe KeepReserved.
type keepReservedKey struct{}

// ErrReservedLeft: Abschluss über den KI-Zugang, obwohl am Vorgang noch Material reserviert ist.
var ErrReservedLeft = &RecordError{http.StatusConflict, "Am Vorgang ist noch Material reserviert. Die KI verbraucht es nie – bitte im PDH abschließen oder die Reservierung dort auflösen."}

// KeepReserved: Ein Abschluss mit diesem Kontext verbraucht kein vorgemerktes Material, sondern scheitert mit
// ErrReservedLeft. Geprüft wird unter der Sperre des Vorgangs (ConsumeReservationsInTx) – so entgeht auch eine
// Reservierung nicht, die erst nach der Vorprüfung entstand. Setzt der KI-Zugang (mcpFinish).
func KeepReserved(ctx context.Context) context.Context {
	return context.WithValue(ctx, keepReservedKey{}, true)
}

// ConsumeReservationsInTx: wie ConsumeReservations, in der Transaktion des Aufrufers – Verbrauch, BookInTx für
// die alten Vormerkungen und das Schließen des Vorgangs gelten so zusammen oder gar nicht. Der Aufrufer hat den
// Vorgang schon gesperrt (LockRecord) und meldet die Bewegungen nach dem Commit mit PublishBooked.
//
// Sperrt vor der ersten Buchung alles, was der Abschluss an diesem Vorgang noch bucht: die Einträge der
// Merkliste, die Inventursperre (geteilt) und alle Teile nach Kennung, auch die der alten Vormerkungen. Sonst
// nähme der Verbrauch ein Teil und das spätere Buchen ein kleineres oder die Inventursperre – zwei Abschlüsse
// oder ein Inventurstart könnten sich dann gegenseitig blockieren.
func (s *Service) ConsumeReservationsInTx(ctx context.Context, tx pgx.Tx, kind, refID string) ([]*StockMovement, error) {
	k, err := kindOf(kind)
	if err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, `SELECT t.part_id::text FROM `+k.table+` t WHERE t.`+k.refCol+`=$1::uuid ORDER BY t.id FOR UPDATE`, refID)
	if err != nil {
		return nil, err
	}
	parts, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil || len(parts) == 0 {
		return nil, err
	}
	if keep, _ := ctx.Value(keepReservedKey{}).(bool); keep {
		return nil, ErrReservedLeft
	}
	if err := lockStocktakeShared(ctx, tx); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `SELECT 1 FROM spare_parts WHERE id = ANY($1::uuid[]) ORDER BY id FOR UPDATE`, parts); err != nil {
		return nil, err
	}
	moves, err := consumeTx(ctx, tx, kind, k, `t.`+k.refCol+`=$1::uuid`, refID)
	if err != nil {
		return nil, err
	}
	// Einträge, die schon früher verbraucht (reserved=false) und noch nicht entfernt wurden
	if _, err := tx.Exec(ctx, `DELETE FROM `+k.table+` t WHERE t.`+k.refCol+`=$1::uuid AND NOT t.reserved
			AND EXISTS (SELECT 1 FROM stock_movements sm WHERE sm.reservation_id = t.id)`, refID); err != nil {
		return nil, err
	}
	return moves, nil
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
	moves, err := consumeTx(ctx, tx, kind, k, `t.id = $1::uuid AND t.`+k.refCol+` = $2::uuid`, id, refID)
	if err != nil {
		return err
	}
	if len(moves) == 0 {
		return errors.New("Reservierung nicht gefunden")
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	PublishBooked(moves...)
	return nil
}

// consumeTx verbraucht die abgebuchten Reservierungen (where, Parameter ab $1): je Eintrag eine
// Bewegung „consume“ mit Bezug auf den Vorgang, dann Eintrag aus der Merkliste entfernen (reserved
// wird vorher false, damit der Auslöser nichts zurückbucht). Liefert die gebuchten Bewegungen.
func consumeTx(ctx context.Context, tx pgx.Tx, kind string, k reservationKind, where string, args ...any) ([]*StockMovement, error) {
	// Erst die Einträge und ihre Teile sperren (Teile in fester Reihenfolge wie bei Mehrfach-
	// buchungen), dann in einer neuen Anweisung die Mengen lesen: So zählt eine Teil-Rückgabe mit,
	// auf die gerade gewartet wurde.
	lockRows, err := tx.Query(ctx, `SELECT t.id::text, t.part_id::text FROM `+k.table+` t WHERE `+where+` AND t.reserved ORDER BY t.id FOR UPDATE`, args...)
	if err != nil {
		return nil, err
	}
	var ids, partIDs []string
	for lockRows.Next() {
		var id, part string
		if err := lockRows.Scan(&id, &part); err != nil {
			lockRows.Close()
			return nil, err
		}
		ids, partIDs = append(ids, id), append(partIDs, part)
	}
	lockRows.Close()
	if err := lockRows.Err(); err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, nil
	}
	if _, err := tx.Exec(ctx, `SELECT 1 FROM spare_parts WHERE id = ANY($1::uuid[]) ORDER BY id FOR UPDATE`, partIDs); err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, `SELECT t.id::text, t.part_id::text, t.storage_node_id::text, t.created_by::text, t.`+k.refCol+`::text,
			COALESCE((SELECT SUM(CASE sm.type::text WHEN 'reserve' THEN sm.qty WHEN 'unreserve' THEN -sm.qty ELSE 0 END)
			            FROM stock_movements sm WHERE sm.reservation_id = t.id), t.qty)::float8
		FROM `+k.table+` t WHERE t.id = ANY($1::uuid[]) AND t.reserved ORDER BY t.id`, ids)
	if err != nil {
		return nil, err
	}
	type res struct {
		id, part, node, by, ref string
		qty                     float64
	}
	var list []res
	for rows.Next() {
		var x res
		if err := rows.Scan(&x.id, &x.part, &x.node, &x.by, &x.ref, &x.qty); err != nil {
			rows.Close()
			return nil, err
		}
		list = append(list, x)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var moves []*StockMovement
	for _, x := range list {
		if _, err := tx.Exec(ctx, `UPDATE `+k.table+` SET reserved = false WHERE id = $1::uuid`, x.id); err != nil {
			return nil, err
		}
		if x.qty > 0 && x.node != "" {
			m := &StockMovement{PartID: x.part, Type: MovementConsume, Qty: x.qty, StorageNodeID: x.node,
				Reference: "Verbrauch aus Reservierung", CreatedBy: x.by, ReservationID: x.id}
			setRef(m, kind, x.ref)
			if err := bookTx(ctx, tx, m); err != nil {
				return nil, err
			}
			moves = append(moves, m)
		}
		if _, err := tx.Exec(ctx, `DELETE FROM `+k.table+` WHERE id = $1::uuid`, x.id); err != nil {
			return nil, err
		}
	}
	return moves, nil
}

// setRef trägt den Bezug auf den Vorgang bzw. die Anlage in die Bewegung ein.
func setRef(m *StockMovement, kind, refID string) {
	switch kind {
	case "fault":
		m.FaultID = refID
	case "ticket":
		m.TicketID = refID
	case "task":
		m.TaskID = refID
	case "maintenance_task":
		m.MaintenanceTaskID = refID
	case "infrastructure":
		m.InfrastructureID = refID
	}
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
