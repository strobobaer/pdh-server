package inventory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/rs/zerolog/log"

	"pdh/pkg/database"
	"pdh/pkg/response"
)

type StocktakeStatus string

const (
	StocktakeOpen      StocktakeStatus = "open"
	StocktakeBooked    StocktakeStatus = "booked"
	StocktakeCancelled StocktakeStatus = "cancelled"
	StocktakeReversed  StocktakeStatus = "reversed" // gebuchte Inventur als Ganzes storniert
)

// StocktakeSession: eine Inventur-Sitzung über einen Lagerort-Bereich
// ("von"-"bis", Geschwister unter demselben Elternknoten).
type StocktakeSession struct {
	ID         string          `json:"id"`
	Number     string          `json:"number"` // z. B. INV-2026-0007, vergibt die Datenbank
	FromNodeID string          `json:"from_node_id"`
	FromName   string          `json:"from_name,omitempty"`
	ToNodeID   string          `json:"to_node_id"`
	ToName     string          `json:"to_name,omitempty"`
	Status     StocktakeStatus `json:"status"`
	CreatedBy  string          `json:"created_by"`
	CreatedAt  time.Time       `json:"created_at"`
	BookedBy   *string         `json:"booked_by,omitempty"` // gebucht – oder abgebrochen (bis 0.82.102 dann leer)
	BookedAt   *time.Time      `json:"booked_at,omitempty"`

	CancelledBy    *string    `json:"cancelled_by,omitempty"`
	CancelledAt    *time.Time `json:"cancelled_at,omitempty"`
	CancelReason   string     `json:"cancel_reason,omitempty"`
	ReversedBy     *string    `json:"reversed_by,omitempty"`
	ReversedAt     *time.Time `json:"reversed_at,omitempty"`
	ReversedReason string     `json:"reversed_reason,omitempty"`
}

// StocktakeItem: eine Zeile der Zählliste (ein Lagerort + ein Ersatzteil).
// PartID ist NULL bei Platzhalterzeilen für leere Plätze.
type StocktakeItem struct {
	ID            string     `json:"id"`
	SessionID     string     `json:"session_id"`
	StorageNodeID string     `json:"storage_node_id"`
	StorageName   string     `json:"storage_name,omitempty"`
	PartID        *string    `json:"part_id,omitempty"`
	PartName      string     `json:"part_name,omitempty"`
	PartNumber    string     `json:"part_number,omitempty"`
	PartHidden    bool       `json:"-"` // Teil einer anderen Abteilung: Name neutral, keine Nummer (Handler.StocktakeItems)
	ExpectedQty   float64    `json:"expected_qty"`
	ReservedQty   float64    `json:"reserved_qty,omitempty"` // offene Inventur: jetzt am Ort reserviert – schon abgebucht, also nicht im Soll
	CountedQty    *float64   `json:"counted_qty,omitempty"`
	CountedBy     *string    `json:"counted_by,omitempty"`
	CountedAt     *time.Time `json:"counted_at,omitempty"`
}

type CreateStocktakeInput struct {
	FromNodeID string `json:"from_node_id"`
	ToNodeID   string `json:"to_node_id"`
}

// CountItemInput: eine gezählte Zeile. PartID ordnet ihr ein Teil zu. SeenPartID ist das Teil,
// das der Absender an der Zeile sieht ("" = leerer Platz), SeenCountedQty die gezählte Menge, die er
// sieht ("" = noch nicht gezählt, Komma oder Punkt). Steht dort inzwischen etwas anderes, wird nichts
// gespeichert (ErrStocktakeChanged) – außer beide haben dasselbe Teil mit derselben Menge gezählt.
// Fehlt eine Angabe, wird sie nicht verglichen (das Fenster „Inventur“ schickt keine).
type CountItemInput struct {
	ItemID         string   `json:"item_id"`
	PartID         *string  `json:"part_id,omitempty"`
	SeenPartID     *string  `json:"seen_part_id,omitempty"`
	SeenCountedQty *string  `json:"seen_counted_qty,omitempty"`
	CountedQty     *float64 `json:"counted_qty"`
}

type SubmitCountsInput struct {
	Items  []CountItemInput `json:"items"`
	Source string           `json:"-"` // CountSourcePage oder CountSourceAPI (leer)
}

type AddStocktakeItemInput struct {
	StorageNodeID string `json:"storage_node_id"`
	PartID        string `json:"part_id"`
}

// StocktakeError: eine Ablehnung der Inventur mit dem HTTP-Code der Antwort. Alle anderen
// Fehler sind technisch (500).
type StocktakeError struct {
	Status int
	Msg    string
}

func (e *StocktakeError) Error() string { return e.Msg }

var (
	// ErrStocktakeClosed: Zählen, Ergänzen, Buchen und Abbrechen gehen nur an offenen Inventuren.
	ErrStocktakeClosed error = &StocktakeError{http.StatusConflict, "Inventur ist nicht mehr offen (schon gebucht oder abgebrochen)"}

	// ErrStocktakeChanged: An der Zeile steht ein anderes Teil oder eine andere gezählte Menge, als
	// der Absender sieht.
	ErrStocktakeChanged error = &StocktakeError{http.StatusConflict, "die Zeile wurde inzwischen geändert – bitte die Zählliste neu laden"}

	errStocktakeRange error = &StocktakeError{http.StatusConflict, "der Bereich hat sich gerade geändert – bitte erneut anlegen"}

	errStocktakeNotFound error = &StocktakeError{http.StatusNotFound, "Inventur nicht gefunden"}
	errStocktakeNoPart   error = &StocktakeError{http.StatusBadRequest, "Ersatzteil nicht gefunden"}
	errStocktakeDouble   error = &StocktakeError{http.StatusBadRequest, "das Ersatzteil steht an diesem Lagerort schon in der Zählliste"}
)

// StocktakeRowError: Ablehnung einer Zeile beim Zählen (Row ab 1, Stelle in der Eingabe). Die
// Seite nennt statt der Nummer Lagerort und Teil, weil sie nur geänderte Zeilen schickt.
type StocktakeRowError struct {
	Row int
	Err error
}

func (e *StocktakeRowError) Error() string { return fmt.Sprintf("Zeile %d: %v", e.Row, e.Err) }
func (e *StocktakeRowError) Unwrap() error { return e.Err }

func stocktakeBad(msg string) error { return &StocktakeError{http.StatusBadRequest, msg} }

// StocktakeDenied macht aus dem Ergebnis einer Rechteprüfung (Code und Text, Code 0 = erlaubt)
// den Fehler für BookStocktakeChecked.
func StocktakeDenied(status int, msg string) error {
	if status == 0 {
		return nil
	}
	return &StocktakeError{status, msg}
}

// ── Repository ───────────────────────────────────────────────

// rangeNode: ein aktiver Lagerort im Bereich einer Inventur; Leaf = ohne aktive Unterorte.
type rangeNode struct {
	ID   string
	Leaf bool
}

// rangeQuerier: Pool oder Transaktion.
type rangeQuerier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// resolveSubtree: nodeID und alle aktiven Lagerorte darunter.
func resolveSubtree(ctx context.Context, q rangeQuerier, nodeID string) ([]rangeNode, error) {
	rows, err := q.Query(ctx, `
		WITH RECURSIVE sub AS (
			SELECT id, parent_id FROM storage_nodes WHERE id = $1 AND active = true
			UNION ALL
			SELECT sn.id, sn.parent_id FROM storage_nodes sn
			JOIN sub ON sn.parent_id = sub.id
			WHERE sn.active = true
		)
		SELECT s.id::text, NOT EXISTS (SELECT 1 FROM storage_nodes c WHERE c.parent_id = s.id AND c.active = true)
		FROM sub s`, nodeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var nodes []rangeNode
	for rows.Next() {
		var n rangeNode
		if err := rows.Scan(&n.ID, &n.Leaf); err != nil {
			return nil, err
		}
		nodes = append(nodes, n)
	}
	return nodes, rows.Err()
}

// resolveRange: alle aktiven Lagerorte von fromNodeID bis toNodeID samt ihren Unterorten –
// Grundlage für die Rechteprüfung und für die Zeilen der Inventur (CreateStocktakeSession).
// Beide muessen Geschwister mit demselben Elternknoten sein (oder beide
// oberste Ebene ohne Elternknoten).
func resolveRange(ctx context.Context, q rangeQuerier, fromNodeID, toNodeID string) ([]rangeNode, error) {
	fromNodeID, toNodeID = normID(fromNodeID), normID(toNodeID)
	parentOf := func(id, which string) (parent *string, err error) {
		if _, err = uuid.Parse(id); err == nil {
			err = q.QueryRow(ctx, `SELECT parent_id::text FROM storage_nodes WHERE id=$1 AND active=true`, id).Scan(&parent)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return nil, err
			}
		}
		if err != nil {
			return nil, stocktakeBad("Lagerort '" + which + "' nicht gefunden")
		}
		return parent, nil
	}
	fromParent, err := parentOf(fromNodeID, "von")
	if err != nil {
		return nil, err
	}
	toParent, err := parentOf(toNodeID, "bis")
	if err != nil {
		return nil, err
	}
	sameParent := (fromParent == nil && toParent == nil) || (fromParent != nil && toParent != nil && *fromParent == *toParent)
	if !sameParent {
		return nil, stocktakeBad("'von' und 'bis' müssen unter demselben übergeordneten Lagerort liegen")
	}

	var siblingsQuery string
	var args []interface{}
	if fromParent == nil {
		siblingsQuery = `SELECT id::text FROM storage_nodes WHERE parent_id IS NULL AND active=true ORDER BY name`
	} else {
		siblingsQuery = `SELECT id::text FROM storage_nodes WHERE parent_id=$1 AND active=true ORDER BY name`
		args = append(args, *fromParent)
	}
	rows, err := q.Query(ctx, siblingsQuery, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var siblings []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		siblings = append(siblings, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	fromIdx, toIdx := -1, -1
	for i, id := range siblings {
		if id == fromNodeID {
			fromIdx = i
		}
		if id == toNodeID {
			toIdx = i
		}
	}
	if fromIdx == -1 || toIdx == -1 {
		return nil, stocktakeBad("Lagerorte konnten in der Geschwisterliste nicht gefunden werden")
	}
	if fromIdx > toIdx {
		fromIdx, toIdx = toIdx, fromIdx
	}
	rangeNodes := siblings[fromIdx : toIdx+1]

	var result []rangeNode // die Teilbäume von Geschwistern überschneiden sich nicht
	for _, nodeID := range rangeNodes {
		sub, err := resolveSubtree(ctx, q, nodeID)
		if err != nil {
			return nil, err
		}
		result = append(result, sub...)
	}
	return result, nil
}

// sameNodes: dieselben Orte, Reihenfolge egal (jeder kommt einmal vor).
func sameNodes(a, b []rangeNode) bool {
	in := make(map[string]bool, len(a))
	for _, n := range a {
		in[n.ID] = true
	}
	for _, n := range b {
		if !in[n.ID] {
			return false
		}
	}
	return len(a) == len(b)
}

// CreateStocktakeSession legt die Inventur über alle Lagerorte des Bereichs an: je Teil mit Bestand
// eine Zeile, an einem leeren Ort ohne Unterorte eine Platzhalterzeile. Ein leerer Ort mit
// Unterorten bekommt keine. Jeder Ort mit Zeilen ist bis zum Buchen oder Abbrechen gesperrt.
//
// check bekommt alle Orte des Bereichs (auch leere Oberorte) zur Prüfung der Rechte, und nur aus
// ihnen entstehen die Zeilen. Ein Fehler von check bricht ab und kommt unverändert zurück. check läuft
// vor der Inventursperre, hält also keine Buchung auf. Unter der Sperre muss der Bereich noch
// dieselben Orte haben (errStocktakeRange): Einer kann dazwischen ausgeblendet oder verschoben worden
// sein – ausblenden und löschen nehmen dieselbe Sperre geteilt (storage.GuardStocktake).
func (r *Repository) CreateStocktakeSession(ctx context.Context, fromNodeID, toNodeID, userID string, check func(nodeIDs []string) error) (*StocktakeSession, []*StocktakeItem, error) {
	if check == nil {
		return nil, nil, errors.New("Inventur anlegen: Prüfung der Rechte fehlt")
	}
	nodes, err := resolveRange(ctx, r.db, fromNodeID, toNodeID)
	if err != nil {
		return nil, nil, err
	}
	if len(nodes) == 0 {
		return nil, nil, stocktakeBad("im gewählten Bereich wurden keine Lagerorte gefunden")
	}
	ids := make([]string, len(nodes))
	for i, n := range nodes {
		ids[i] = n.ID
	}
	if err := check(slices.Clone(ids)); err != nil {
		return nil, nil, err
	}

	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback(ctx)
	// Inventursperre exklusiv: wartet auf laufende Buchungen (die sie geteilt halten), und
	// jede spätere Buchung sieht die neue Inventur erst nach deren Commit (stocktakeLockName).
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, stocktakeLockName); err != nil {
		return nil, nil, err
	}
	now, err := resolveRange(ctx, tx, fromNodeID, toNodeID)
	var refused *StocktakeError // z. B. gewählter Ort ausgeblendet
	if err != nil && !errors.As(err, &refused) {
		return nil, nil, err
	}
	if refused != nil || !sameNodes(nodes, now) {
		return nil, nil, errStocktakeRange
	}
	nodes = now                            // dieselben Orte; welcher Unterorte hat, gilt jetzt
	stock := map[string][]*StocktakeItem{} // Zeilen je Ort mit Bestand
	stockRows, err := tx.Query(ctx, `SELECT storage_node_id::text, part_id::text, qty FROM spare_part_stock
		WHERE storage_node_id = ANY($1::uuid[]) AND qty <> 0`, ids)
	if err != nil {
		return nil, nil, err
	}
	defer stockRows.Close()
	for stockRows.Next() {
		it := &StocktakeItem{}
		if err := stockRows.Scan(&it.StorageNodeID, &it.PartID, &it.ExpectedQty); err != nil {
			return nil, nil, err
		}
		stock[it.StorageNodeID] = append(stock[it.StorageNodeID], it)
	}
	if err := stockRows.Err(); err != nil {
		return nil, nil, err
	}
	var items []*StocktakeItem
	var used []string // Orte mit Zeilen
	for _, n := range nodes {
		rows := stock[n.ID]
		if len(rows) == 0 && n.Leaf {
			rows = []*StocktakeItem{{StorageNodeID: n.ID}}
		}
		if len(rows) > 0 {
			items, used = append(items, rows...), append(used, n.ID)
		}
	}
	// Gesperrt ist, was selbst oder über einen Oberort in einer offenen Inventur liegt – auch ein
	// Unterort, der bei deren Start ausgeblendet war; ebenso jeder Unterort des neuen Bereichs.
	var locked bool
	if err := tx.QueryRow(ctx, `
		WITH RECURSIVE sub AS (
			SELECT unnest($1::uuid[]) AS id
			UNION
			SELECT c.id FROM sub JOIN storage_nodes c ON c.parent_id = sub.id
		)
		SELECT EXISTS (SELECT 1 FROM sub WHERE pdh_open_stocktake_for(sub.id) IS NOT NULL)`, ids).Scan(&locked); err != nil {
		return nil, nil, err
	}
	if locked {
		return nil, nil, stocktakeBad("mindestens ein Lagerort im gewählten Bereich ist bereits durch eine laufende Inventur gesperrt")
	}

	session := &StocktakeSession{FromNodeID: fromNodeID, ToNodeID: toNodeID, Status: StocktakeOpen, CreatedBy: userID}
	if err := tx.QueryRow(ctx, `
		INSERT INTO inventory_sessions (id, from_node_id, to_node_id, status, created_by)
		VALUES (pdh_uuid_v7(), $1, $2, 'open', $3)
		RETURNING id, created_at, COALESCE(number, '')`, fromNodeID, toNodeID, userID,
	).Scan(&session.ID, &session.CreatedAt, &session.Number); err != nil {
		return nil, nil, err
	}

	// Bereich der Inventur: alle Orte, auch leere Oberorte – der Bereich ist gesperrt (B9)
	if _, err := tx.Exec(ctx, `INSERT INTO inventory_session_nodes (session_id, node_id)
		SELECT $1::uuid, x FROM unnest($2::uuid[]) x ON CONFLICT DO NOTHING`, session.ID, ids); err != nil {
		return nil, nil, err
	}
	for _, it := range items {
		it.SessionID = session.ID
		if err := tx.QueryRow(ctx, `
			INSERT INTO inventory_session_items (id, session_id, storage_node_id, part_id, expected_qty)
			VALUES (pdh_uuid_v7(), $1, $2, $3, $4)
			RETURNING id`, session.ID, it.StorageNodeID, it.PartID, it.ExpectedQty).Scan(&it.ID); err != nil {
			return nil, nil, err
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, nil, err
	}
	return session, items, nil
}

const stocktakeSessionSQL = `
		SELECT ses.id, COALESCE(ses.number, ''), ses.from_node_id, COALESCE(fn.name,''), ses.to_node_id, COALESCE(tn.name,''),
			ses.status, ses.created_by, ses.created_at, ses.booked_by, ses.booked_at,
			ses.cancelled_by, ses.cancelled_at, COALESCE(ses.cancel_reason, ''),
			ses.reversed_by, ses.reversed_at, COALESCE(ses.reversed_reason, '')
		FROM inventory_sessions ses
		LEFT JOIN storage_nodes fn ON ses.from_node_id = fn.id
		LEFT JOIN storage_nodes tn ON ses.to_node_id = tn.id`

func scanStocktakeSession(row pgx.Row) (*StocktakeSession, error) {
	s := &StocktakeSession{}
	err := row.Scan(&s.ID, &s.Number, &s.FromNodeID, &s.FromName, &s.ToNodeID, &s.ToName, &s.Status, &s.CreatedBy, &s.CreatedAt, &s.BookedBy, &s.BookedAt,
		&s.CancelledBy, &s.CancelledAt, &s.CancelReason, &s.ReversedBy, &s.ReversedAt, &s.ReversedReason)
	if err != nil {
		return nil, err
	}
	return s, nil
}

func (r *Repository) GetStocktakeSession(ctx context.Context, sessionID string) (*StocktakeSession, error) {
	return scanStocktakeSession(r.db.QueryRow(ctx, stocktakeSessionSQL+` WHERE ses.id=$1`, sessionID))
}

const stocktakeItemSQL = `
		SELECT isi.id, isi.session_id, isi.storage_node_id, COALESCE(sn.name,''),
			isi.part_id, COALESCE(sp.name,''), COALESCE(sp.part_number,''),
			isi.expected_qty, CASE WHEN ses.status = 'open' THEN COALESCE(rv.qty, 0) ELSE 0 END::float8, isi.counted_qty, isi.counted_by, isi.counted_at
		FROM inventory_session_items isi
		JOIN inventory_sessions ses ON ses.id = isi.session_id
		JOIN storage_nodes sn ON isi.storage_node_id = sn.id
		LEFT JOIN spare_parts sp ON isi.part_id = sp.id
		LEFT JOIN (SELECT part_id, storage_node_id, SUM(qty) AS qty FROM spare_part_reservations GROUP BY 1, 2) rv
			ON rv.part_id = isi.part_id AND rv.storage_node_id = isi.storage_node_id`

func scanStocktakeItem(row pgx.Row) (*StocktakeItem, error) {
	it := &StocktakeItem{}
	err := row.Scan(&it.ID, &it.SessionID, &it.StorageNodeID, &it.StorageName,
		&it.PartID, &it.PartName, &it.PartNumber,
		&it.ExpectedQty, &it.ReservedQty, &it.CountedQty, &it.CountedBy, &it.CountedAt)
	return it, err
}

func (r *Repository) GetStocktakeItems(ctx context.Context, sessionID string) ([]*StocktakeItem, error) {
	rows, err := r.db.Query(ctx, stocktakeItemSQL+` WHERE isi.session_id=$1 ORDER BY sn.name, sp.name`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []*StocktakeItem
	for rows.Next() {
		it, err := scanStocktakeItem(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, it)
	}
	return items, rows.Err()
}

func (r *Repository) ListOpenStocktakeSessions(ctx context.Context) ([]*StocktakeSession, error) {
	rows, err := r.db.Query(ctx, stocktakeSessionSQL+` WHERE ses.status='open' ORDER BY ses.created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var sessions []*StocktakeSession
	for rows.Next() {
		s, err := scanStocktakeSession(rows)
		if err != nil {
			return nil, err
		}
		sessions = append(sessions, s)
	}
	return sessions, rows.Err()
}

// openStocktakeTx: f in einer Transaktion, in der die offene Inventur gesperrt ist. Buchen,
// Zählen, Ergänzen und Abbrechen derselben Inventur laufen dadurch nacheinander; wer nach dem
// Buchen oder Abbrechen drankommt, bekommt ErrStocktakeClosed. Ein Fehler von f verwirft alles.
func (r *Repository) openStocktakeTx(ctx context.Context, sessionID string, f func(tx pgx.Tx) error) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := lockOpenStocktake(ctx, tx, sessionID); err != nil {
		return err
	}
	if err := f(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func lockOpenStocktake(ctx context.Context, tx pgx.Tx, sessionID string) error {
	if _, err := uuid.Parse(sessionID); err != nil {
		return errStocktakeNotFound
	}
	var status StocktakeStatus
	err := tx.QueryRow(ctx, `SELECT status::text FROM inventory_sessions WHERE id = $1 FOR UPDATE`, sessionID).Scan(&status)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return errStocktakeNotFound
	case err != nil:
		return err
	case status != StocktakeOpen:
		return ErrStocktakeClosed
	}
	return nil
}

// lockStocktakeItems sperrt und liest die Zeilen der Inventur (ohne Namen).
func lockStocktakeItems(ctx context.Context, tx pgx.Tx, sessionID string) ([]*StocktakeItem, error) {
	rows, err := tx.Query(ctx, `SELECT id::text, storage_node_id::text, part_id::text, expected_qty, counted_qty
		FROM inventory_session_items WHERE session_id = $1 ORDER BY id FOR UPDATE`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []*StocktakeItem
	for rows.Next() {
		it := &StocktakeItem{SessionID: sessionID}
		if err := rows.Scan(&it.ID, &it.StorageNodeID, &it.PartID, &it.ExpectedQty, &it.CountedQty); err != nil {
			return nil, err
		}
		items = append(items, it)
	}
	return items, rows.Err()
}

// stocktakePartID: Kennung eines Teils in einheitlicher Schreibweise ("" = keine gültige).
func stocktakePartID(partID string) string {
	u, err := uuid.Parse(normID(partID))
	if err != nil {
		return ""
	}
	return u.String()
}

// lockStocktakeParts hält die Teile fest, die gleich einer Zeile zugeordnet werden, und liefert
// die vorhandenen. Der Fremdschlüssel der Zeile sperrt sie beim Speichern ohnehin bis zum Ende
// der Transaktion – hier aber alle vorab und sortiert wie lockPart, sonst verklemmt das Zählen
// mit Buchungen mehrerer Teile. Sortiert wird die Spalte (uuid, gleiche Folge wie der Vergleich
// der Texte in Go) – „ORDER BY id“ wäre der ausgegebene Text in der Sortierregel der Datenbank.
func lockStocktakeParts(ctx context.Context, tx pgx.Tx, partIDs []string) (map[string]bool, error) {
	known := map[string]bool{}
	if len(partIDs) == 0 {
		return known, nil
	}
	rows, err := tx.Query(ctx, `SELECT id::text FROM spare_parts WHERE id = ANY($1::uuid[]) ORDER BY spare_parts.id FOR KEY SHARE`, partIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		known[id] = true
	}
	return known, rows.Err()
}

// stocktakeHas: steht das Teil am Ort schon in der Liste?
func stocktakeHas(items []*StocktakeItem, partID, nodeID string) bool {
	for _, it := range items {
		if it.StorageNodeID == nodeID && it.PartID != nil && *it.PartID == partID {
			return true
		}
	}
	return false
}

// SubmitCounts speichert gezählte Mengen – alle Zeilen oder keine. Eine Zeile ohne Menge bleibt,
// wie sie ist (das Fenster „Inventur“ schickt immer alle). Fehlertexte nennen die Zeile.
//
// Jede Zeile darf nur einmal vorkommen: Die Menge wäre sonst nicht eindeutig, und ein zweites
// Speichern derselben Zeile sperrte ihr Teil außer der Reihe (lockStocktakeParts).
func (r *Repository) SubmitCounts(ctx context.Context, sessionID string, items []CountItemInput, userID, source string) error {
	if source == "" {
		source = CountSourceAPI
	}
	return r.openStocktakeTx(ctx, sessionID, func(tx pgx.Tx) error {
		if err := ensureCountable(ctx, tx, sessionID); err != nil {
			return err
		}
		rows, err := lockStocktakeItems(ctx, tx, sessionID)
		if err != nil {
			return err
		}
		byID := make(map[string]*StocktakeItem, len(rows))
		for _, it := range rows {
			byID[it.ID] = it
		}
		var parts []string
		for _, in := range items {
			if id := stocktakePartID(in.assigns()); id != "" {
				parts = append(parts, id)
			}
		}
		known, err := lockStocktakeParts(ctx, tx, parts)
		if err != nil {
			return err
		}
		done, saved := map[string]bool{}, 0
		for i, in := range items {
			it := byID[normID(in.ItemID)]
			var err error
			if it != nil && done[it.ID] { // vor dem Vergleich mit SeenPartID: die erste kann das Teil geändert haben
				err = stocktakeBad("die Zeile kommt mehrfach vor")
			} else {
				err = checkStocktakeCount(rows, it, in, known)
			}
			if err == nil && in.CountedQty != nil {
				done[it.ID] = true
				saved++
				err = saveStocktakeCount(ctx, tx, it, in, userID, source)
			}
			if err != nil {
				return &StocktakeRowError{Row: i + 1, Err: err}
			}
		}
		if saved == 0 {
			return nil
		}
		return writeStocktakeEvent(ctx, tx, sessionID, "counted", userID, "", map[string]any{"rows": saved, "source": source})
	})
}

// saveStocktakeCount: jedes Speichern einer Zeile ist ein Zähleintrag (B6); die Spalten counted_*
// der Zeile bleiben der letzte Stand. Zeit = jetzt, nicht Beginn der Transaktion: die Bestätigung
// vergleicht damit.
func saveStocktakeCount(ctx context.Context, tx pgx.Tx, it *StocktakeItem, in CountItemInput, userID, source string) error {
	var seen *float64
	if in.SeenCountedQty != nil { // checkSeenQty hat sie geprüft
		if q, err := strconv.ParseFloat(strings.ReplaceAll(strings.TrimSpace(*in.SeenCountedQty), ",", "."), 64); err == nil {
			seen = &q
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE inventory_session_items SET part_id=$1, counted_qty=$2, counted_by=$3, counted_at=clock_timestamp() WHERE id=$4`,
		it.PartID, *in.CountedQty, userID, it.ID); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO inventory_count_entries (session_id, item_id, part_id, counted_qty, counted_by, counted_at, source, seen_qty)
		SELECT session_id, id, part_id, counted_qty, counted_by, counted_at, $2, $3 FROM inventory_session_items WHERE id = $1`,
		it.ID, source, seen)
	return err
}

// assigns: das Teil, das diese Eingabe der Zeile zuordnen will ("" = keins; ohne Menge wird
// nichts gespeichert).
func (in CountItemInput) assigns() string {
	if in.CountedQty == nil || in.PartID == nil {
		return ""
	}
	return *in.PartID
}

// checkStocktakeCount prüft eine Eingabe gegen ihre Zeile (nil = nicht in dieser Inventur) und
// ordnet in it das Teil zu. known: vorhandene Teile (lockStocktakeParts).
func checkStocktakeCount(rows []*StocktakeItem, it *StocktakeItem, in CountItemInput, known map[string]bool) error {
	if it == nil {
		return stocktakeBad("die Zeile gehört nicht zu dieser Inventur")
	}
	if in.CountedQty == nil {
		return nil
	}
	now := ""
	if it.PartID != nil {
		now = *it.PartID
	}
	if in.SeenPartID != nil && normID(*in.SeenPartID) != now {
		return ErrStocktakeChanged
	}
	if err := checkQty(*in.CountedQty); err != nil {
		return stocktakeBad(err.Error())
	}
	if *in.CountedQty < 0 {
		return stocktakeBad("Menge darf nicht negativ sein")
	}
	part := in.assigns()
	if err := checkSeenQty(it.CountedQty, in.SeenCountedQty, *in.CountedQty, part == "" || stocktakePartID(part) == now); err != nil {
		return err
	}
	if part != "" {
		return assignStocktakePart(rows, it, stocktakePartID(part), known)
	}
	return nil
}

// checkSeenQty: Hat seit dem Laden jemand eine andere Menge gespeichert, als der Absender sieht, und
// auch eine andere, als er sendet? Dieselbe Menge zählt nur, wenn die Zeile ihr Teil behält
// (samePart) – sonst ginge die Zählung des bisherigen Teils verloren. Verglichen wird auf die drei
// Stellen der Spalte.
func checkSeenQty(stored *float64, seen *string, sent float64, samePart bool) error {
	if seen == nil {
		return nil
	}
	same := func(a, b float64) bool { return math.Round(a*1000) == math.Round(b*1000) }
	text := strings.ReplaceAll(strings.TrimSpace(*seen), ",", ".")
	if text == "" {
		if stored != nil && !(samePart && same(*stored, sent)) {
			return ErrStocktakeChanged
		}
		return nil
	}
	q, err := strconv.ParseFloat(text, 64)
	if err != nil || checkQty(q) != nil {
		return stocktakeBad("gesehene Menge ungültig")
	}
	if stored == nil || !same(*stored, q) && !(samePart && same(*stored, sent)) {
		return ErrStocktakeChanged
	}
	return nil
}

// assignStocktakePart: Teil einer Zeile zuordnen oder neu zuordnen – nur an Zeilen ohne Soll
// (leerer Platz oder ergänztes Teil). Zeilen mit Soll-Teil haben immer ein Soll ungleich 0
// (CreateStocktakeSession); an ihnen ginge sonst die Differenz des Soll-Teils verloren.
func assignStocktakePart(rows []*StocktakeItem, it *StocktakeItem, partID string, known map[string]bool) error {
	switch {
	case it.PartID != nil && *it.PartID == partID:
		return nil
	case it.PartID != nil && it.ExpectedQty != 0:
		return stocktakeBad("hier wird ein anderes Teil gezählt – bitte das gefundene Teil am Lagerort ergänzen")
	case !known[partID]:
		return errStocktakeNoPart
	case stocktakeHas(rows, partID, it.StorageNodeID):
		return errStocktakeDouble
	}
	it.PartID = &partID
	return nil
}

// AddStocktakeItem ergänzt ein Teil an einem Ort der offenen Inventur (Soll 0, noch nicht
// gezählt). Ist der Platz leer und noch nicht gezählt, übernimmt das Teil dessen Zeile – sonst
// bliebe „leerer Platz“ ungezählt stehen und sperrte das Buchen.
func (r *Repository) AddStocktakeItem(ctx context.Context, sessionID, storageNodeID, partID, userID string) (*StocktakeItem, error) {
	var added *StocktakeItem
	err := r.openStocktakeTx(ctx, sessionID, func(tx pgx.Tx) error {
		if err := ensureCountable(ctx, tx, sessionID); err != nil {
			return err
		}
		rows, err := lockStocktakeItems(ctx, tx, sessionID)
		if err != nil {
			return err
		}
		node, inSession, empty := normID(storageNodeID), false, ""
		for _, it := range rows {
			if it.StorageNodeID != node {
				continue
			}
			inSession = true
			if it.PartID == nil && it.CountedQty == nil {
				empty = it.ID
			}
		}
		if !inSession {
			return stocktakeBad("der Lagerort gehört nicht zu dieser Inventur")
		}
		part := stocktakePartID(partID)
		if part == "" {
			return errStocktakeNoPart
		}
		known, err := lockStocktakeParts(ctx, tx, []string{part})
		if err != nil {
			return err
		}
		if !known[part] {
			return errStocktakeNoPart
		}
		if stocktakeHas(rows, part, node) {
			return errStocktakeDouble
		}
		id := empty
		if empty != "" {
			_, err = tx.Exec(ctx, `UPDATE inventory_session_items SET part_id = $1 WHERE id = $2`, part, empty)
		} else {
			err = tx.QueryRow(ctx, `INSERT INTO inventory_session_items (id, session_id, storage_node_id, part_id, expected_qty)
				VALUES (pdh_uuid_v7(), $1, $2, $3, 0) RETURNING id::text`, sessionID, node, part).Scan(&id)
		}
		if err != nil {
			return err
		}
		if err := writeStocktakeEvent(ctx, tx, sessionID, "item_added", userID, "",
			map[string]any{"item_id": id, "part_id": part, "storage_node_id": node}); err != nil {
			return err
		}
		added, err = scanStocktakeItem(tx.QueryRow(ctx, stocktakeItemSQL+` WHERE isi.id = $1`, id))
		return err
	})
	if err != nil {
		return nil, err
	}
	return added, nil
}

// BookStocktakeOpts: WithoutConfirmationReason erlaubt das Buchen, obwohl Zählende nicht bestätigt
// haben (Festlegung F3).
type BookStocktakeOpts struct {
	WithoutConfirmationReason string
}

// BookStocktakeSessionChecked bucht die Inventur und schließt sie – eine Transaktion, ganz oder gar
// nicht: je gezählter Zeile mit Teil eine Inventurbuchung (Ist ungleich Soll) oder eine Zählung ohne
// Abweichung, dazu der Stückpreis an der Zeile und „zuletzt gezählt“ am Lagerplatz. Damit endet auch
// die Buchungssperre des Bereichs. Alle Zeilen müssen gezählt sein, eine Menge größer 0 braucht ein
// Teil, und alle Zählenden haben bestätigt (oder es gibt einen Grund, BookStocktakeOpts).
//
// check bekommt Teil und Ort jeder Zeile mit Abweichung aus den gesperrten Zeilen, also genau
// das, was den Bestand ändert; ein Fehler bricht ab und kommt unverändert zurück.
//
// Sperrreihenfolge: Inventursperre geteilt, Inventur, Zeilen, Teile sortiert, Lagerplätze.
func (r *Repository) BookStocktakeSessionChecked(ctx context.Context, sessionID, userID string, check func([]PartAtNode) error, opts ...BookStocktakeOpts) error {
	if check == nil {
		return errors.New("Inventur buchen: Prüfung der Rechte fehlt")
	}
	var opt BookStocktakeOpts
	if len(opts) > 0 {
		opt = opts[0]
	}
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := lockStocktakeShared(ctx, tx); err != nil {
		return err
	}
	if err := lockOpenStocktake(ctx, tx, sessionID); err != nil {
		return err
	}
	campaignPart, err := campaignBookPrepare(ctx, tx, sessionID, userID)
	if err != nil {
		return err
	}
	items, err := lockStocktakeItems(ctx, tx, sessionID)
	if err != nil {
		return err
	}
	for _, it := range items {
		if it.CountedQty == nil {
			return stocktakeBad("es sind noch nicht alle Positionen gezählt worden")
		}
	}
	for _, it := range items {
		if it.PartID == nil && *it.CountedQty != 0 { // ginge sonst still verloren
			var name string
			if err := tx.QueryRow(ctx, `SELECT name FROM storage_nodes WHERE id = $1`, it.StorageNodeID).Scan(&name); err != nil {
				return err
			}
			return stocktakeBad("am Lagerort " + name + " wurde eine Menge ohne Ersatzteil gezählt – bitte ein Teil zuordnen oder 0 eintragen")
		}
	}
	if err := check(StocktakeBookPairs(items)); err != nil {
		return err
	}
	if campaignPart == "" { // ein Teil der Gesamtinventur bestätigt schon beim Abgeben
		if err := confirmOrExcept(ctx, tx, sessionID, userID, opt.WithoutConfirmationReason); err != nil {
			return err
		}
	}
	var number string
	if err := tx.QueryRow(ctx, `SELECT number FROM inventory_sessions WHERE id = $1`, sessionID).Scan(&number); err != nil {
		return err
	}
	var moves, changed []*StockMovement // alle Buchungen; davon die mit Abweichung
	for _, it := range items {
		if it.PartID == nil {
			continue
		}
		m := &StockMovement{PartID: *it.PartID, Type: MovementCount, Qty: *it.CountedQty,
			StorageNodeID: it.StorageNodeID, Reference: "Inventur " + number, CreatedBy: userID, StocktakeID: sessionID}
		if it.differs() {
			m.Type = MovementInventory
		}
		moves = append(moves, m)
	}
	sort.Slice(moves, func(a, b int) bool {
		if moves[a].PartID != moves[b].PartID {
			return moves[a].PartID < moves[b].PartID
		}
		return moves[a].StorageNodeID < moves[b].StorageNodeID
	})
	for _, m := range moves { // alle Teile vor dem ersten Lagerplatz
		if err := lockPart(ctx, tx, m.PartID); err != nil {
			return err
		}
		if m.Type == MovementInventory {
			changed = append(changed, m)
		}
	}
	if err := checkStocktakeLocked(ctx, tx, changed); err != nil {
		return err
	}
	for _, m := range moves {
		if err := bookTx(ctx, tx, m); err != nil {
			return err
		}
	}
	// Preise und „zuletzt gezählt“, solange die Inventur offen ist (danach sind die Zeilen fest)
	if _, err := tx.Exec(ctx, `UPDATE inventory_session_items i
		SET unit_price = CASE WHEN p.price > 0 THEN p.price END, price_source = CASE WHEN p.price > 0 THEN 'master' ELSE 'none' END
		FROM spare_parts p WHERE i.session_id = $1 AND p.id = i.part_id`, sessionID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE spare_part_stock s SET last_counted_at = NOW(), last_counted_session_id = i.session_id
		FROM inventory_session_items i WHERE i.session_id = $1 AND s.part_id = i.part_id AND s.storage_node_id = i.storage_node_id`, sessionID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE inventory_sessions SET status='booked', booked_by=$1, booked_at=NOW() WHERE id=$2`, userID, sessionID); err != nil {
		return err
	}
	if campaignPart != "" {
		if err := campaignBookDone(ctx, tx, campaignPart, userID); err != nil {
			return err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	PublishBooked(changed...)
	return nil
}

// ── Service ──────────────────────────────────────────────────

// StocktakeSessionNodes: die Lagerorte einer Inventur (Orte ihrer Zeilen; sie ändern sich nach
// dem Anlegen nicht mehr). Leer = die Inventur gibt es nicht.
func (s *Service) StocktakeSessionNodes(ctx context.Context, sessionID string) ([]string, error) {
	if _, err := uuid.Parse(sessionID); err != nil {
		return nil, nil
	}
	nodes, err := s.stocktakeNodes(ctx, []string{sessionID})
	return nodes[normID(sessionID)], err
}

// stocktakeNodes: Lagerorte je Inventur.
func (s *Service) stocktakeNodes(ctx context.Context, sessionIDs []string) (map[string][]string, error) {
	rows, err := s.repo.db.Query(ctx, `SELECT DISTINCT session_id::text, storage_node_id::text
		FROM inventory_session_items WHERE session_id = ANY($1::uuid[])`, sessionIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var sid, node string
		if err := rows.Scan(&sid, &node); err != nil {
			return nil, err
		}
		out[sid] = append(out[sid], node)
	}
	return out, rows.Err()
}

// CreateStocktake: Inventur anlegen; check prüft die Rechte an allen Orten des Bereichs
// (CreateStocktakeSession).
func (s *Service) CreateStocktake(ctx context.Context, in *CreateStocktakeInput, userID string, check func(nodeIDs []string) error) (*StocktakeSession, []*StocktakeItem, error) {
	return s.repo.CreateStocktakeSession(ctx, in.FromNodeID, in.ToNodeID, userID, check)
}
func (s *Service) GetStocktakeSession(ctx context.Context, id string) (*StocktakeSession, error) {
	return s.repo.GetStocktakeSession(ctx, id)
}
func (s *Service) GetStocktakeItems(ctx context.Context, id string) ([]*StocktakeItem, error) {
	return s.repo.GetStocktakeItems(ctx, id)
}

// OpenStocktakesFor: die offenen Inventuren, deren Lagerorte allowed zulässt (Code 0). Code 403
// lässt eine Inventur weg, jeder andere Code ist ein Fehler.
func (s *Service) OpenStocktakesFor(ctx context.Context, allowed func(nodeIDs []string) (status int, msg string)) ([]*StocktakeSession, error) {
	sessions, err := s.repo.ListOpenStocktakeSessions(ctx)
	if err != nil {
		return nil, err
	}
	ids := make([]string, len(sessions))
	for i, x := range sessions {
		ids[i] = x.ID
	}
	nodes, err := s.stocktakeNodes(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := []*StocktakeSession{}
	for _, x := range sessions {
		switch code, msg := allowed(nodes[x.ID]); code {
		case 0:
			out = append(out, x)
		case http.StatusForbidden:
		default:
			return nil, StocktakeDenied(code, msg)
		}
	}
	return out, nil
}
func (s *Service) SubmitCounts(ctx context.Context, sessionID string, in *SubmitCountsInput, userID string) error {
	return s.repo.SubmitCounts(ctx, sessionID, in.Items, userID, in.Source)
}
func (s *Service) AddStocktakeItem(ctx context.Context, sessionID, storageNodeID, partID, userID string) (*StocktakeItem, error) {
	return s.repo.AddStocktakeItem(ctx, sessionID, storageNodeID, partID, userID)
}
func (s *Service) BookStocktakeChecked(ctx context.Context, sessionID, userID string, check func([]PartAtNode) error, opts ...BookStocktakeOpts) error {
	return s.repo.BookStocktakeSessionChecked(ctx, sessionID, userID, check, opts...)
}

// BookRefusal: Fehler des Buchens für die Person. Lehnt die Datenbank ab, weil ein Teil oder
// Lagerplatz gesperrt ist (Migration 073), steht das Teil mit Nummer und Name im Text – neutral, wenn
// die Person irgendein Teil der Inventur nicht sehen darf (ob es eine Differenz hatte, kann sich seit
// der Ablehnung geändert haben). hide: wie Handler.StocktakeItems.
func (s *Service) BookRefusal(ctx context.Context, sessionID string, err error, hide func([]*StocktakeItem) error) error {
	var locked *StocktakeLockedError
	if errors.As(err, &locked) {
		err = locked.Unwrap()
	} else if !database.IsRefusal(err) {
		return err
	}
	items, lerr := s.GetStocktakeItems(ctx, sessionID)
	if lerr == nil {
		lerr = hide(items)
	}
	if lerr != nil || slices.ContainsFunc(items, func(it *StocktakeItem) bool { return it.PartHidden }) {
		return &StocktakeError{http.StatusConflict, "ein Ersatzteil oder Lagerplatz dieser Inventur ist gesperrt – keine Buchung möglich"}
	}
	return err
}

// ── Handler ──────────────────────────────────────────────────

const stocktakeNotWired = "inventur über die schnittstelle ist nicht eingerichtet"

// stocktakeFail: Antwort zu einem Fehler der Inventur – Ablehnungen mit ihrem Code und Text,
// Ablehnungen der Datenbank (z. B. gesperrtes Teil) mit 409 und deren Text, alles andere 500
// (Einzelheiten nur im Protokoll).
func stocktakeFail(w http.ResponseWriter, err error) {
	var se *StocktakeError
	if errors.As(err, &se) {
		response.Error(w, se.Status, err.Error())
		return
	}
	if database.IsRefusal(err) {
		response.Error(w, http.StatusConflict, database.Refused(err).Error())
		return
	}
	log.Error().Err(err).Str("component", "lager").Msg("inventur")
	response.Error(w, http.StatusInternalServerError, "die Inventur ist gerade nicht erreichbar – bitte erneut versuchen")
}

// stocktakeNames: „von“ und „bis“ nur für Orte beim Namen, die die Person sehen darf (StocktakeNames).
// Das Recht an der Inventur gilt für die Orte ihrer Zeilen – ein leerer Oberort kann fremd sein.
// Ohne Prüfung und bei einem Fehler: keine Namen.
func (h *Handler) stocktakeNames(r *http.Request, sessions ...*StocktakeSession) error {
	var err error
	if h.StocktakeNames != nil {
		if err = h.StocktakeNames(r, sessions); err == nil {
			return nil
		}
	}
	for _, s := range sessions {
		s.FromName, s.ToName = "", ""
	}
	return err
}

// stocktakeItems: Teile der Zeilen nur beim Namen, wenn die Person sie sehen darf (StocktakeItems).
// Ohne Prüfung: keine.
func (h *Handler) stocktakeItems(r *http.Request, items []*StocktakeItem) error {
	if h.StocktakeItems != nil {
		return h.StocktakeItems(r, items)
	}
	for _, it := range items {
		if it.PartID != nil {
			it.PartName, it.PartNumber, it.PartHidden = "", "", true
		}
	}
	return nil
}

// stocktakeAllowed: Prüfung mit den Lagerorten (StocktakeAllowed); false = Antwort geschrieben.
func (h *Handler) stocktakeAllowed(w http.ResponseWriter, r *http.Request, nodeIDs []string) bool {
	if h.StocktakeAllowed == nil {
		response.Error(w, 503, stocktakeNotWired)
		return false
	}
	if code, msg := h.StocktakeAllowed(r, nodeIDs); code != 0 {
		response.Error(w, code, msg)
		return false
	}
	return true
}

// sessionAllowed: Prüfung mit den Orten einer vorhandenen Inventur; ok = false: Antwort geschrieben.
func (h *Handler) sessionAllowed(w http.ResponseWriter, r *http.Request, sessionID string) (nodes []string, ok bool) {
	nodes, err := h.svc.StocktakeSessionNodes(r.Context(), sessionID)
	if err != nil {
		stocktakeFail(w, err)
		return nil, false
	}
	if len(nodes) == 0 {
		stocktakeFail(w, errStocktakeNotFound)
		return nil, false
	}
	return nodes, h.stocktakeAllowed(w, r, nodes)
}

// partsVisible: sieht die Person die Teile, die sie ergänzen oder zuordnen will
// (StocktakePartsAllowed)? rows: Zeile der Eingabe je Teil für den Fehlertext (nil = ohne).
// false = Antwort geschrieben.
func (h *Handler) partsVisible(w http.ResponseWriter, r *http.Request, partIDs []string, rows []int) bool {
	if len(partIDs) == 0 {
		return true
	}
	if h.StocktakePartsAllowed == nil {
		response.Error(w, 503, stocktakeNotWired)
		return false
	}
	if bad, code, msg := h.StocktakePartsAllowed(r, partIDs); code != 0 {
		if bad >= 0 && rows != nil {
			msg = fmt.Sprintf("zeile %d: %s", rows[bad], msg)
		}
		response.Error(w, code, msg)
		return false
	}
	return true
}

// differs: erzeugt die Zeile beim Buchen eine Bewegung (Teil gesetzt, gezählt, abweichend)?
func (it *StocktakeItem) differs() bool {
	return it.PartID != nil && it.CountedQty != nil && *it.CountedQty != it.ExpectedQty
}

// StocktakeBookPairs: Teil und Ort jeder Zeile, die beim Buchen eine Bewegung erzeugt.
func StocktakeBookPairs(items []*StocktakeItem) []PartAtNode {
	var out []PartAtNode
	seen := map[PartAtNode]bool{}
	for _, it := range items {
		if !it.differs() {
			continue
		}
		p := PartAtNode{PartID: *it.PartID, NodeID: it.StorageNodeID}
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}

func (h *Handler) CreateStocktake(w http.ResponseWriter, r *http.Request) {
	var in CreateStocktakeInput
	if err := decodeJSONOrForm(r, &in, func() {
		in.FromNodeID = r.FormValue("from_node_id")
		in.ToNodeID = r.FormValue("to_node_id")
	}); err != nil {
		response.Error(w, 400, "ungültige eingabe")
		return
	}
	if h.StocktakeAllowed == nil {
		response.Error(w, 503, stocktakeNotWired)
		return
	}
	session, _, err := h.svc.CreateStocktake(r.Context(), &in, uid(r), func(nodes []string) error {
		return StocktakeDenied(h.StocktakeAllowed(r, nodes))
	})
	if err != nil {
		stocktakeFail(w, err)
		return
	}
	// mit den Namen von Orten und Teilen wie beim Öffnen: das Fenster zeigt die Antwort als Zählliste.
	// Angelegt ist sie – lässt sie sich nicht lesen, fehlen „items“, und das Fenster öffnet sie neu.
	named, items, err := h.loadStocktake(r, session.ID)
	if err != nil {
		log.Error().Err(err).Str("component", "lager").Str("inventur", session.ID).Msg("inventur nach dem anlegen lesen")
		session.FromName, session.ToName = "", ""
		response.JSON(w, 201, map[string]interface{}{"session": session, "items": nil})
		return
	}
	response.JSON(w, 201, map[string]interface{}{"session": named, "items": items})
}

// loadStocktake: Inventur und Zeilen, Orte und Teile nur beim Namen, wenn die Person sie sehen darf.
func (h *Handler) loadStocktake(r *http.Request, id string) (*StocktakeSession, []*StocktakeItem, error) {
	session, err := h.svc.GetStocktakeSession(r.Context(), id)
	if err != nil {
		return nil, nil, err
	}
	items, err := h.svc.GetStocktakeItems(r.Context(), id)
	if err == nil {
		err = h.stocktakeItems(r, items)
	}
	if err == nil {
		err = h.stocktakeNames(r, session)
	}
	return session, items, err
}

// GetStocktake: eine Inventur mit ihren Zeilen. Wer sie nicht zählen darf, sieht sie nicht (404,
// als gäbe es sie nicht).
func (h *Handler) GetStocktake(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "sessionID")
	nodes, err := h.svc.StocktakeSessionNodes(r.Context(), id)
	if err == nil && len(nodes) == 0 {
		err = errStocktakeNotFound
	}
	if err != nil {
		stocktakeFail(w, err)
		return
	}
	if h.StocktakeAllowed == nil {
		response.Error(w, 503, stocktakeNotWired)
		return
	}
	switch code, msg := h.StocktakeAllowed(r, nodes); code {
	case 0:
	case http.StatusForbidden:
		stocktakeFail(w, errStocktakeNotFound)
		return
	default:
		response.Error(w, code, msg)
		return
	}
	session, items, err := h.loadStocktake(r, id)
	if err != nil {
		stocktakeFail(w, err)
		return
	}
	response.JSON(w, 200, map[string]interface{}{"session": session, "items": items})
}

func (h *Handler) ListOpenStocktakes(w http.ResponseWriter, r *http.Request) {
	if h.StocktakeAllowed == nil {
		response.Error(w, 503, stocktakeNotWired)
		return
	}
	sessions, err := h.svc.OpenStocktakesFor(r.Context(), func(nodes []string) (int, string) { return h.StocktakeAllowed(r, nodes) })
	if err == nil {
		err = h.stocktakeNames(r, sessions...)
	}
	if err != nil {
		stocktakeFail(w, err)
		return
	}
	response.JSON(w, 200, sessions)
}

func (h *Handler) SubmitStocktakeCounts(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "sessionID")
	if _, ok := h.sessionAllowed(w, r, id); !ok {
		return
	}
	var in SubmitCountsInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		response.Error(w, 400, "ungültige eingabe")
		return
	}
	var parts []string
	var rows []int
	for i, it := range in.Items {
		if p := it.assigns(); p != "" {
			parts, rows = append(parts, p), append(rows, i+1)
		}
	}
	if !h.partsVisible(w, r, parts, rows) {
		return
	}
	if err := h.svc.SubmitCounts(r.Context(), id, &in, uid(r)); err != nil {
		stocktakeFail(w, err)
		return
	}
	response.JSON(w, 200, map[string]string{"status": "gespeichert"})
}

// AddStocktakeItem: POST /stocktake/{sessionID}/items – Teil an einem Ort der Inventur ergänzen.
func (h *Handler) AddStocktakeItem(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "sessionID")
	if _, ok := h.sessionAllowed(w, r, id); !ok {
		return
	}
	var in AddStocktakeItemInput
	if err := decodeJSONOrForm(r, &in, func() {
		in.StorageNodeID, in.PartID = r.FormValue("storage_node_id"), r.FormValue("part_id")
	}); err != nil {
		response.Error(w, 400, "ungültige eingabe")
		return
	}
	if !h.partsVisible(w, r, []string{in.PartID}, nil) {
		return
	}
	item, err := h.svc.AddStocktakeItem(r.Context(), id, in.StorageNodeID, in.PartID, uid(r))
	if err != nil {
		stocktakeFail(w, err)
		return
	}
	response.JSON(w, 201, item)
}

// BookStocktake: die Rechte je Zeile prüft StocktakeBookAllowed in der Buchungstransaktion –
// mit den gesperrten Zeilen, sonst könnte jemand dazwischen weiterzählen.
func (h *Handler) BookStocktake(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "sessionID")
	nodes, ok := h.sessionAllowed(w, r, id)
	if !ok {
		return
	}
	if h.StocktakeBookAllowed == nil {
		response.Error(w, 503, stocktakeNotWired)
		return
	}
	reason, ok := stocktakeReasonOf(w, r) // nur nötig, wenn Bestätigungen fehlen
	if !ok {
		return
	}
	var booked []PartAtNode
	if err := h.svc.BookStocktakeChecked(r.Context(), id, uid(r), func(pairs []PartAtNode) error {
		booked = pairs
		return StocktakeDenied(h.StocktakeBookAllowed(r, nodes, pairs))
	}, BookStocktakeOpts{WithoutConfirmationReason: reason}); err != nil {
		stocktakeFail(w, h.svc.BookRefusal(r.Context(), id, err, func(items []*StocktakeItem) error { return h.stocktakeItems(r, items) }))
		return
	}
	if h.StocktakeBooked != nil {
		h.StocktakeBooked(r.Context(), booked)
	}
	if h.StocktakeClosed != nil {
		h.StocktakeClosed(r.Context(), id)
	}
	out := map[string]any{"status": "gebucht"}
	if n, err := h.svc.StocktakeWithoutPrice(r.Context(), id); err != nil {
		log.Error().Err(err).Str("component", "lager").Str("inventur", id).Msg("positionen ohne preis zählen")
	} else if n > 0 {
		out["without_price"] = n
	}
	response.JSON(w, 200, out)
}

// stocktakeReasonOf: Feld „reason“ aus JSON oder Formular; ein leerer Rumpf ist erlaubt.
// false = Antwort geschrieben.
func stocktakeReasonOf(w http.ResponseWriter, r *http.Request) (string, bool) {
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") &&
		!strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/") {
		var in struct {
			Reason string `json:"reason"`
		}
		if r.Body != nil {
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil && !errors.Is(err, io.EOF) {
				response.Error(w, 400, "ungültige eingabe")
				return "", false
			}
		}
		return in.Reason, true
	}
	return r.FormValue("reason"), true
}

// ConfirmStocktake: POST /stocktake/{sessionID}/confirm – die eigene Zählung bestätigen.
func (h *Handler) ConfirmStocktake(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "sessionID")
	if _, ok := h.sessionAllowed(w, r, id); !ok {
		return
	}
	if err := h.svc.ConfirmStocktake(r.Context(), id, uid(r)); err != nil {
		stocktakeFail(w, err)
		return
	}
	response.JSON(w, 200, map[string]string{"status": "bestätigt"})
}

func (h *Handler) CancelStocktake(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "sessionID")
	nodes, ok := h.sessionAllowed(w, r, id)
	if !ok {
		return
	}
	if h.StocktakeCancelAllowed == nil {
		response.Error(w, 503, stocktakeNotWired)
		return
	}
	reason, ok := stocktakeReasonOf(w, r)
	if !ok {
		return
	}
	if err := h.svc.CancelStocktake(r.Context(), id, uid(r), reason, func(info StocktakeCancelInfo) error {
		return StocktakeDenied(h.StocktakeCancelAllowed(r, nodes, info))
	}); err != nil {
		stocktakeFail(w, err)
		return
	}
	if h.StocktakeClosed != nil {
		h.StocktakeClosed(r.Context(), id)
	}
	response.JSON(w, 200, map[string]string{"status": "abgebrochen"})
}
