package inventory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rs/zerolog/log"
	"pdh/internal/core/addins"
	"pdh/internal/core/stockscope"
	"pdh/pkg/middleware"
	"pdh/pkg/response"
)

type MovementType string
type StockStatus string

const (
	MovementIn        MovementType = "in"
	MovementOut       MovementType = "out"
	MovementTransfer  MovementType = "transfer"
	MovementCorrect   MovementType = "correction"
	MovementInventory MovementType = "inventory"
	MovementReserve   MovementType = "reserve"   // Reservierung: vorab ausgebucht
	MovementUnreserve MovementType = "unreserve" // Rueckbuchung einer Reservierung
	MovementConsume   MovementType = "consume"   // Verbrauch einer Reservierung: bestandsneutrale Folgebuchung (Migration 282)
	MovementCount     MovementType = "count"     // Zaehlung ohne Abweichung (nur beim Buchen einer Inventur)
	MovementStorno    MovementType = "storno"    // Gegenbuchung zu einer Buchung, Grund Pflicht

	StatusOK       StockStatus = "ok"
	StatusLow      StockStatus = "low"
	StatusCritical StockStatus = "critical"
	StatusEmpty    StockStatus = "empty"
)

// SparePart - Bestand (StockQty) ist jetzt ein GECACHTER Gesamtwert, der über
// alle Lagerorte summiert wird (Quelle der Wahrheit ist spare_part_stock).
type SparePart struct {
	ID               string      `json:"id"`
	PartNumber       string      `json:"part_number"`
	Name             string      `json:"name"`
	Description      string      `json:"description,omitempty"`
	Category         string      `json:"category,omitempty"`
	Manufacturer     string      `json:"manufacturer,omitempty"`
	ManufacturerID   *string     `json:"manufacturer_id,omitempty"`
	ManufacturerName string      `json:"manufacturer_name,omitempty"`
	ManufacturerPart string      `json:"manufacturer_part,omitempty"`
	Unit             string      `json:"unit"`
	StockQty         float64     `json:"stock_qty"`
	ReservedQty      float64     `json:"reserved_qty"` // bereits abgebuchte, noch nicht verbrauchte Menge
	MinQty           float64     `json:"min_qty"`
	CriticalQty      float64     `json:"critical_qty"`
	ReorderQty       float64     `json:"reorder_qty"`
	Price            float64     `json:"price,omitempty"`
	InfrastructureID *string     `json:"infrastructure_id,omitempty"`
	Active           bool        `json:"active"`
	CreatedBy        string      `json:"created_by"`
	CreatedAt        time.Time   `json:"created_at"`
	UpdatedAt        time.Time   `json:"updated_at"`
	Status           StockStatus `json:"status"`
	InfraName        string      `json:"infra_name,omitempty"`
}

// PartStock: Bestand eines Ersatzteils an einem einzelnen Lagerort (storage_nodes).
type PartStock struct {
	PartID        string  `json:"part_id"`
	StorageNodeID string  `json:"storage_node_id"`
	StorageName   string  `json:"storage_name"`
	StorageType   string  `json:"storage_type"`
	Qty           float64 `json:"qty"`
	ReservedQty   float64 `json:"reserved_qty"`
}

type StockMovement struct {
	ID                string       `json:"id"`
	PartID            string       `json:"part_id"`
	Type              MovementType `json:"type"`
	Qty               float64      `json:"qty"`
	QtyBefore         float64      `json:"qty_before"`
	QtyAfter          float64      `json:"qty_after"`
	StorageNodeID     string       `json:"storage_node_id,omitempty"`
	StorageName       string       `json:"storage_name,omitempty"`
	Reference         string       `json:"reference,omitempty"`
	Notes             string       `json:"notes,omitempty"`
	FaultID           string       `json:"fault_id,omitempty"`
	TicketID          string       `json:"ticket_id,omitempty"`
	MaintenanceTaskID string       `json:"maintenance_task_id,omitempty"`
	TaskID            string       `json:"task_id,omitempty"`
	InfrastructureID  string       `json:"infrastructure_id,omitempty"` // Ausbuchung/Reservierung auf eine Anlage
	ReservationID     string       `json:"reservation_id,omitempty"`
	TransferID        string       `json:"transfer_id,omitempty"`  // Umbuchung: gleich für Quelle und Ziel (transfer.go)
	TransferPos       int          `json:"-"`                      // Position in der Umbuchung (1, 2, …; 0 = alte Umbuchung ohne Nummer)
	NoNegative        bool         `json:"-"`                      // Abgang darf den Lagerplatz nicht ins Minus bringen
	UnitPrice         *float64     `json:"unit_price,omitempty"`   // Stückpreis zum Buchungszeitpunkt (nil = unbekannt); bookTx liest ihn vom Teil, wenn er fehlt
	PriceSource       string       `json:"price_source,omitempty"` // master | issue | origin | none
	Reason            string       `json:"reason,omitempty"`       // Grund einer Korrektur oder eines Storno (Pflicht)
	StocktakeID       string       `json:"stocktake_id,omitempty"` // nur die Inventur setzt es (Art inventory/count)
	CancelsID         string       `json:"cancels_id,omitempty"`   // nur Storno: die stornierte Buchung
	CreatedBy         string       `json:"created_by"`
	CreatedAt         time.Time    `json:"created_at"`
	PartName          string       `json:"part_name,omitempty"`
	UserName          string       `json:"user_name,omitempty"`

	stornoDelta float64 // nur Storno: Bestandsänderung der Gegenbuchung (vorzeichenbehaftet)
	tooling     bool    // Schritt des Werkzeugarchivs: darf am Ort „im Einsatz“ buchen (checkToolingInUse)
	priceFixed  bool    // der Preis (auch „keiner“) ist vorgegeben – bookTx liest dann nicht den Stammpreis
}

// NegativeStockError: eine Buchung mit NoNegative würde den Lagerplatz ins Minus bringen.
// Have ist der Bestand davor, Would der Bestand danach.
type NegativeStockError struct{ Have, Would float64 }

func (e *NegativeStockError) Error() string {
	return fmt.Sprintf("nicht genug Bestand am Lagerplatz (vorhanden: %s)", strconv.FormatFloat(e.Have, 'f', -1, 64))
}

type CustomFieldDef struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	FieldType string    `json:"field_type"`
	SortOrder int       `json:"sort_order"`
	Active    bool      `json:"active"`
	CreatedAt time.Time `json:"created_at"`
}

type CustomFieldValue struct {
	FieldID   string `json:"field_id"`
	Name      string `json:"name,omitempty"`
	FieldType string `json:"field_type,omitempty"`
	Value     string `json:"value"`
}

// CreatePartInput / UpdatePartInput haben KEINE Lagerfelder mehr - der
// Lagerort wird ausschließlich über Buchungen (BookMovementInput) gesetzt,
// da ein Teil jetzt an beliebig vielen Orten liegen kann.
type CreatePartInput struct {
	PartNumber       string  `json:"part_number"`
	Name             string  `json:"name"`
	Description      string  `json:"description"`
	Category         string  `json:"category"`
	Manufacturer     string  `json:"manufacturer"`
	ManufacturerID   *string `json:"manufacturer_id,omitempty"`
	ManufacturerPart string  `json:"manufacturer_part"`
	Unit             string  `json:"unit"`
	MinQty           float64 `json:"min_qty"`
	CriticalQty      float64 `json:"critical_qty"`
	ReorderQty       float64 `json:"reorder_qty"`
	Price            float64 `json:"price"`
	InfrastructureID *string `json:"infrastructure_id,omitempty"`
}

type UpdatePartInput struct {
	PartNumber       string     `json:"part_number"`
	Name             string     `json:"name"`
	Description      string     `json:"description"`
	Category         string     `json:"category"`
	Manufacturer     string     `json:"manufacturer"`
	ManufacturerID   *string    `json:"manufacturer_id,omitempty"`
	ManufacturerPart string     `json:"manufacturer_part"`
	Unit             string     `json:"unit"`
	MinQty           float64    `json:"min_qty"`
	CriticalQty      float64    `json:"critical_qty"`
	ReorderQty       float64    `json:"reorder_qty"`
	Price            float64    `json:"price"`
	InfrastructureID OptionalID `json:"infrastructure_id"` // fehlt: die Anlage bleibt
}

// OptionalID: Kennung, die auch fehlen darf. Fehlt das Feld, ist Set false; null und leerer Text
// sind ausdrückliches Leeren (Set, ID leer).
type OptionalID struct {
	Set bool
	ID  string
	// Was: bisherige Anlage des Teils, zu der die Änderung geprüft ist (Handler.Update). Ist es inzwischen
	// eine andere, wird nichts gespeichert (errAssetChanged).
	Was string
}

// errAssetChanged: Jemand hat die Anlage des Teils seit der Prüfung geändert.
var errAssetChanged = &RecordError{http.StatusConflict, "Die Anlage des Teils wurde inzwischen geändert. Bitte neu laden."}

func (o *OptionalID) UnmarshalJSON(b []byte) error {
	var id *string
	if err := json.Unmarshal(b, &id); err != nil {
		return err
	}
	*o = OptionalID{Set: true, ID: strings.TrimSpace(derefID(id))}
	return nil
}

func derefID(id *string) string {
	if id == nil {
		return ""
	}
	return *id
}

// BookMovementInput - StorageNodeID ist Pflicht: jede Buchung passiert an
// einem konkreten Lagerort (aus dem storage_nodes-Baum).
type BookMovementInput struct {
	PartID            string       `json:"part_id"`
	Type              MovementType `json:"type"`
	Qty               float64      `json:"qty"`
	StorageNodeID     string       `json:"storage_node_id"`
	ToStorageNodeID   string       `json:"to_storage_node_id,omitempty"` // Ziel, nur Art „transfer“ über die Schnittstelle (Handler.Book)
	Reference         string       `json:"reference"`
	Notes             string       `json:"notes"`
	FaultID           string       `json:"fault_id,omitempty"`
	TicketID          string       `json:"ticket_id,omitempty"`
	MaintenanceTaskID string       `json:"maintenance_task_id,omitempty"`
	TaskID            string       `json:"task_id,omitempty"`
	InfrastructureID  string       `json:"infrastructure_id,omitempty"`
	Reason            string       `json:"reason,omitempty"` // Grund; bei einer Korrektur Pflicht (die Schnittstelle nimmt ersatzweise notes)
	NoNegative        bool         `json:"-"`
	Tooling           bool         `json:"-"` // Schritt des Werkzeugarchivs (checkToolingInUse)
}

type CreateFieldDefInput struct {
	Name      string `json:"name"`
	FieldType string `json:"field_type"`
	SortOrder int    `json:"sort_order"`
}

type UpsertFieldValuesInput struct {
	Values map[string]string `json:"values"`
}

type Repository struct{ db *pgxpool.Pool }

func NewRepository(db *pgxpool.Pool) *Repository { return &Repository{db: db} }

func calcStatus(stock, min, critical float64) StockStatus {
	if stock <= 0 {
		return StatusEmpty
	}
	if stock <= critical {
		return StatusCritical
	}
	if stock <= min {
		return StatusLow
	}
	return StatusOK
}

func (r *Repository) ensureCustomFieldTables(ctx context.Context) error {
	_, err := r.db.Exec(ctx, `
		ALTER TABLE spare_parts ADD COLUMN IF NOT EXISTS storage_warehouse TEXT NOT NULL DEFAULT '';
		CREATE TABLE IF NOT EXISTS spare_part_field_defs (id UUID PRIMARY KEY DEFAULT pdh_uuid_v7(), name VARCHAR(100) NOT NULL, field_type VARCHAR(30) NOT NULL DEFAULT 'text', sort_order INTEGER NOT NULL DEFAULT 100, active BOOLEAN NOT NULL DEFAULT true, created_at TIMESTAMPTZ NOT NULL DEFAULT NOW());
		CREATE UNIQUE INDEX IF NOT EXISTS idx_spare_part_field_defs_name_active ON spare_part_field_defs (lower(name)) WHERE active=true;
		CREATE TABLE IF NOT EXISTS spare_part_field_values (part_id UUID NOT NULL REFERENCES spare_parts(id) ON DELETE CASCADE, field_id UUID NOT NULL REFERENCES spare_part_field_defs(id) ON DELETE CASCADE, value TEXT NOT NULL DEFAULT '', updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(), PRIMARY KEY (part_id, field_id));`)
	return err
}

func (r *Repository) Create(ctx context.Context, p *SparePart) error {
	return r.db.QueryRow(ctx, `
		INSERT INTO spare_parts (id, part_number, name, description, category, manufacturer, manufacturer_id, manufacturer_part, unit, stock_qty, min_qty, critical_qty, reorder_qty, price, infrastructure_id, created_by)
		VALUES (pdh_uuid_v7(), $1, $2, $3, $4, $5, $6, $7, $8, 0, $9, $10, $11, $12, $13, $14)
		RETURNING id, active, created_at, updated_at`,
		p.PartNumber, p.Name, p.Description, p.Category, p.Manufacturer, p.ManufacturerID, p.ManufacturerPart, p.Unit,
		p.MinQty, p.CriticalQty, p.ReorderQty, p.Price, p.InfrastructureID, p.CreatedBy,
	).Scan(&p.ID, &p.Active, &p.CreatedAt, &p.UpdatedAt)
}

// Update speichert die Angaben eines Teils; die Anlage (p.InfrastructureID, nil = keine) nur mit setInfra.
// Gibt es das Teil nicht (mehr): pgx.ErrNoRows.
// Update: aktives Teil speichern. infra nicht gesetzt: die Anlage bleibt; sonst nur, wenn die bisherige noch
// infra.Was ist.
func (r *Repository) Update(ctx context.Context, id string, p *SparePart, infra OptionalID) error {
	tag, err := r.db.Exec(ctx, `
		UPDATE spare_parts SET part_number=$1, name=$2, description=$3, category=$4, manufacturer=$5,
			manufacturer_id=$6, manufacturer_part=$7, unit=$8, min_qty=$9, critical_qty=$10, reorder_qty=$11, price=$12,
			infrastructure_id=CASE WHEN $15::boolean THEN $13::uuid ELSE infrastructure_id END, updated_at=NOW()
		WHERE id=$14 AND active=true AND (NOT $15::boolean OR COALESCE(infrastructure_id::text, '') = $16)`,
		p.PartNumber, p.Name, p.Description, p.Category, p.Manufacturer, p.ManufacturerID, p.ManufacturerPart, p.Unit,
		p.MinQty, p.CriticalQty, p.ReorderQty, p.Price, p.InfrastructureID, id, infra.Set, infra.Was)
	if err != nil || tag.RowsAffected() > 0 {
		return err
	}
	var there bool
	if err := r.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM spare_parts WHERE id=$1 AND active=true)`, id).Scan(&there); err != nil {
		return err
	}
	if there {
		return errAssetChanged
	}
	return pgx.ErrNoRows
}

func scanPart(row interface{ Scan(...interface{}) error }) (*SparePart, error) {
	p := &SparePart{}
	err := row.Scan(&p.ID, &p.PartNumber, &p.Name, &p.Description, &p.Category, &p.Manufacturer,
		&p.ManufacturerID, &p.ManufacturerName, &p.ManufacturerPart, &p.Unit, &p.StockQty, &p.MinQty, &p.CriticalQty, &p.ReorderQty,
		&p.Price, &p.InfrastructureID, &p.Active, &p.CreatedBy, &p.CreatedAt, &p.UpdatedAt, &p.InfraName, &p.ReservedQty)
	if err != nil {
		return nil, err
	}
	p.Status = calcStatus(p.StockQty, p.MinQty, p.CriticalQty)
	return p, nil
}

const partSelect = `SELECT sp.id, sp.part_number, sp.name, COALESCE(sp.description,''), COALESCE(sp.category,''),
	COALESCE(sp.manufacturer,''), sp.manufacturer_id, COALESCE(bp.name,''), COALESCE(sp.manufacturer_part,''), sp.unit, sp.stock_qty, sp.min_qty,
	sp.critical_qty, sp.reorder_qty, sp.price, sp.infrastructure_id, sp.active, sp.created_by, sp.created_at,
	sp.updated_at, COALESCE(i.name,''),
	COALESCE((SELECT SUM(rv.qty) FROM spare_part_reservations rv WHERE rv.part_id = sp.id), 0)::float8
	FROM spare_parts sp LEFT JOIN infrastructure i ON sp.infrastructure_id = i.id LEFT JOIN business_partners bp ON sp.manufacturer_id = bp.id`

func (r *Repository) GetByID(ctx context.Context, id string) (*SparePart, error) {
	return scanPart(r.db.QueryRow(ctx, partSelect+` WHERE sp.id=$1 AND sp.active=true`, id))
}

// partScopeSelect: partSelect mit der Abteilungsregel für $1 (Sight.Arg()).
var partScopeSelect = `WITH ` + stockscope.PartDeptCTE + ` ` + partSelect + ` WHERE ` + stockscope.PartVisibleSQL("sp", 1)

// GetVisible: aktives Teil, das s sieht; sonst pgx.ErrNoRows.
func (r *Repository) GetVisible(ctx context.Context, s stockscope.Sight, id string) (*SparePart, error) {
	return scanPart(r.db.QueryRow(ctx, partScopeSelect+` AND sp.id=$2 AND sp.active=true`, s.Arg(), id))
}

// PartVisible: sieht s das Teil (auch ein nicht mehr aktives)? Unbekannt: nein.
func (r *Repository) PartVisible(ctx context.Context, s stockscope.Sight, id string) (ok bool, err error) {
	err = r.db.QueryRow(ctx, `WITH `+stockscope.PartDeptCTE+` SELECT EXISTS (SELECT 1 FROM spare_parts sp
		WHERE sp.id=$2 AND `+stockscope.PartVisibleSQL("sp", 1)+`)`, s.Arg(), id).Scan(&ok)
	return ok, err
}

// List: aktive Teile, die s sieht.
func (r *Repository) List(ctx context.Context, s stockscope.Sight, category, status, q string) ([]*SparePart, error) {
	query := partScopeSelect + ` AND sp.active=true`
	args := []interface{}{s.Arg()}
	n := 2
	if category != "" {
		query += fmt.Sprintf(" AND sp.category=$%d", n)
		args = append(args, category)
		n++
	}
	if q != "" {
		query += fmt.Sprintf(" AND (sp.name ILIKE $%d OR sp.part_number ILIKE $%d OR sp.manufacturer ILIKE $%d)", n, n, n)
		args = append(args, "%"+q+"%")
		n++
	}
	query += " ORDER BY sp.category, sp.name"
	rows, err := r.db.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	parts := []*SparePart{} // leer ist [], nicht null
	for rows.Next() {
		p, err := scanPart(rows)
		if err != nil {
			return nil, err
		}
		if status != "" && string(p.Status) != status {
			continue
		}
		parts = append(parts, p)
	}
	return parts, rows.Err()
}

// GetStockAtLocation: aktueller Bestand eines Teils an einem konkreten
// Lagerort (0 falls dort noch nie etwas gebucht wurde).
func (r *Repository) GetStockAtLocation(ctx context.Context, partID, storageNodeID string) (float64, error) {
	var qty float64
	err := r.db.QueryRow(ctx,
		`SELECT COALESCE(qty,0) FROM spare_part_stock WHERE part_id=$1 AND storage_node_id=$2`,
		partID, storageNodeID).Scan(&qty)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	return qty, err
}

// GetStockLocations: an welchen Lagerorten liegt dieses Teil aktuell. Orte, die s nicht sieht, stehen
// mit ihrer Menge, aber ohne Kennung, Art und Namen am Ende.
func (r *Repository) GetStockLocations(ctx context.Context, s stockscope.Sight, partID string) ([]*PartStock, error) {
	vis := stockscope.NodeColVisibleSQL("sps.storage_node_id", 2)
	rows, err := r.db.Query(ctx, `
		SELECT sps.part_id, CASE WHEN `+vis+` THEN sps.storage_node_id::text ELSE '' END,
			CASE WHEN `+vis+` THEN sn.name ELSE '`+stockscope.ForeignNode+`' END, CASE WHEN `+vis+` THEN sn.type::text ELSE '' END, sps.qty,
			COALESCE((SELECT SUM(rv.qty) FROM spare_part_reservations rv WHERE rv.part_id = sps.part_id AND rv.storage_node_id = sps.storage_node_id), 0)::float8
		FROM spare_part_stock sps
		JOIN storage_nodes sn ON sps.storage_node_id = sn.id
		WHERE sps.part_id=$1 AND (sps.qty <> 0 OR EXISTS (SELECT 1 FROM spare_part_reservations rv WHERE rv.part_id = sps.part_id AND rv.storage_node_id = sps.storage_node_id))
		ORDER BY NOT `+vis+`, CASE WHEN `+vis+` THEN sn.name END, sps.qty`, partID, s.Arg())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*PartStock
	for rows.Next() {
		ps := &PartStock{}
		if err := rows.Scan(&ps.PartID, &ps.StorageNodeID, &ps.StorageName, &ps.StorageType, &ps.Qty, &ps.ReservedQty); err != nil {
			return nil, err
		}
		out = append(out, ps)
	}
	return out, rows.Err()
}

// bookMovementChecked bucht eine Bewegung an einem konkreten Lagerort (Book) und prüft in
// der Transaktion unter der geteilten Inventursperre, ob er in einer laufenden Inventur liegt.
func (r *Repository) bookMovementChecked(ctx context.Context, m *StockMovement) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := busyTx(ctx, tx, m.StorageNodeID); err != nil {
		return err
	}
	if err := bookTx(ctx, tx, m); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// bookTx: Buchung innerhalb einer bestehenden Transaktion (auch fuer Reservierungen und
// Inventuren genutzt). Aktualisiert den Bestand am Lagerort (spare_part_stock) und den
// gecachten Gesamtbestand (spare_parts.stock_qty).
func bookTx(ctx context.Context, tx pgx.Tx, m *StockMovement) error {
	if m.Type == MovementTransfer && m.TransferID == "" {
		return errOneSidedTransfer
	}
	// Bestandsneutrale Arten (Verbrauch einer Reservierung, Zählung ohne Abweichung) ändern keinen
	// Bestand; sie dürfen auch während einer Inventur und an gesperrten Teilen laufen (FE-18, FE-30).
	// Die Zeilensperren nehmen sie trotzdem: Ihr Bestand vorher/nachher ist ein Nachweis und darf
	// keine gleichzeitige Buchung verpassen.
	neutral := m.Type == MovementConsume || m.Type == MovementCount
	// Erst das Teil, dann den Lagerplatz sperren – überall in dieser Reihenfolge (keine
	// Verklemmung mit Mehrfachbuchungen; die Gesamtmenge stock_qty sieht dann alle Buchungen
	// anderer Transaktionen auf dieses Teil). Der Lagerplatz würde sonst bei zwei gleichzeitigen
	// Buchungen vom selben Altbestand ausgehen.
	if err := lockPart(ctx, tx, m.PartID); err != nil {
		return err
	}
	var current float64
	if err := tx.QueryRow(ctx, `SELECT COALESCE(qty,0)::float8 FROM spare_part_stock WHERE part_id=$1 AND storage_node_id=$2 FOR UPDATE`,
		m.PartID, m.StorageNodeID).Scan(&current); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}

	m.QtyBefore = current
	newQty := current
	switch m.Type {
	case MovementIn:
		newQty = current + m.Qty
	case MovementOut, MovementTransfer, MovementReserve:
		newQty = current - m.Qty
	case MovementUnreserve:
		newQty = current + m.Qty
	case MovementCorrect, MovementInventory:
		newQty = m.Qty
		m.Qty = newQty - current
	case MovementStorno: // Gegenbuchung: die Wirkung der stornierten Buchung umkehren (stornoTx)
		newQty = current + m.stornoDelta
		m.Qty = math.Abs(m.stornoDelta)
	case MovementConsume: // Menge = verbraucht; der Bestand war schon bei der Reservierung abgebucht
	case MovementCount:
		m.Qty = 0
	}
	if m.NoNegative && newQty < 0 && newQty < current {
		return &NegativeStockError{Have: current, Would: newQty}
	}
	m.QtyAfter = newQty
	// Inventuren (auch ihr Storno) buchen, was gezählt wurde
	if !neutral && !m.tooling && m.Type != MovementInventory && m.StocktakeID == "" {
		if err := checkToolingInUse(ctx, tx, m.PartID, m.StorageNodeID, current, newQty); err != nil {
			return err
		}
	}

	// Stückpreis zum Buchungszeitpunkt (FE-22): vorgegeben (Ausgabe, Rückgabe, Storno) oder der Stammpreis
	if m.UnitPrice == nil && m.PriceSource == "" && !m.priceFixed {
		var price float64
		if err := tx.QueryRow(ctx, `SELECT COALESCE(price, 0)::float8 FROM spare_parts WHERE id = $1`, m.PartID).Scan(&price); err != nil {
			return err
		}
		if price > 0 {
			m.UnitPrice, m.PriceSource = &price, "master"
		} else {
			m.PriceSource = "none"
		}
	} else if m.UnitPrice != nil && m.PriceSource == "" {
		m.PriceSource = "master"
	}

	if !neutral {
		if _, err := tx.Exec(ctx, `
			INSERT INTO spare_part_stock (part_id, storage_node_id, qty, updated_at)
			VALUES ($1, $2, $3, NOW())
			ON CONFLICT (part_id, storage_node_id) DO UPDATE SET qty=$3, updated_at=NOW()`,
			m.PartID, m.StorageNodeID, newQty); err != nil {
			return err
		}
	}
	if m.StocktakeID != "" && (m.Type == MovementInventory || m.Type == MovementCount) {
		// Freigabe für den Auslöser: Inventurbuchungen entstehen nur beim Buchen dieser Inventur (FE-29)
		if _, err := tx.Exec(ctx, `SELECT set_config('pdh.stocktake_booking', $1, true)`, m.StocktakeID); err != nil {
			return err
		}
	}

	var faultIDArg, ticketIDArg, maintTaskIDArg, taskIDArg interface{}
	if m.FaultID != "" {
		faultIDArg = m.FaultID
	}
	if m.TicketID != "" {
		ticketIDArg = m.TicketID
	}
	if m.MaintenanceTaskID != "" {
		maintTaskIDArg = m.MaintenanceTaskID
	}
	if m.TaskID != "" {
		taskIDArg = m.TaskID
	}
	var reservationArg, infraArg, transferArg, stocktakeArg, cancelsArg interface{}
	if m.ReservationID != "" {
		reservationArg = m.ReservationID
	}
	if m.InfrastructureID != "" {
		infraArg = m.InfrastructureID
	}
	if m.TransferID != "" {
		transferArg = m.TransferID
	}
	if m.StocktakeID != "" {
		stocktakeArg = m.StocktakeID
	}
	if m.CancelsID != "" {
		cancelsArg = m.CancelsID
	}
	var priceSourceArg interface{}
	if m.PriceSource != "" {
		priceSourceArg = m.PriceSource
	}
	if err := tx.QueryRow(ctx, `
		INSERT INTO stock_movements (id, part_id, type, qty, qty_before, qty_after, storage_node_id, reference, notes, created_by, fault_id, ticket_id, maintenance_task_id, task_id, reservation_id, infrastructure_id, transfer_id,
			unit_price, price_source, reason, stocktake_id, cancels_id, transfer_pos)
		VALUES (pdh_uuid_v7(), $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, NULLIF($19, ''), $20, $21, NULLIF($22::int, 0))
		RETURNING id, created_at`,
		m.PartID, m.Type, m.Qty, m.QtyBefore, m.QtyAfter, m.StorageNodeID, m.Reference, m.Notes, m.CreatedBy, faultIDArg, ticketIDArg, maintTaskIDArg, taskIDArg, reservationArg, infraArg, transferArg,
		m.UnitPrice, priceSourceArg, strings.TrimSpace(m.Reason), stocktakeArg, cancelsArg, m.TransferPos,
	).Scan(&m.ID, &m.CreatedAt); err != nil {
		return err
	}
	if neutral {
		return nil
	}

	if _, err := tx.Exec(ctx, `
		UPDATE spare_parts SET stock_qty = COALESCE((SELECT SUM(qty) FROM spare_part_stock WHERE part_id=$1), 0), updated_at=NOW()
		WHERE id=$1`, m.PartID); err != nil {
		return err
	}
	return nil
}

// checkToolingInUse: Den Bestand der Kleinteile an einem Lagerort „im Einsatz“ ändern nur Einbau und Ausbau (internal/core/tooling).
// Sonst gälten eingebaute Teile als frei oder freie als eingebaut. Erlaubt bleibt, was eine Abweichung zur eingebauten Menge
// verkleinert – etwa nach einer Inventur.
func checkToolingInUse(ctx context.Context, tx pgx.Tx, part, node string, before, after float64) error {
	var known bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM tooling_parts WHERE part_id = $1::uuid)`, part).Scan(&known); err != nil || !known {
		return err
	}
	// Die Einstellungen sperren den Lagerort FOR UPDATE, bevor sie seine Aufgabe ändern
	if _, err := tx.Exec(ctx, `SELECT 1 FROM storage_nodes WHERE id = $1::uuid FOR SHARE`, node); err != nil {
		return err
	}
	var inUse bool
	var open float64
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM tooling_node_roles WHERE storage_node_id = $2::uuid AND role = 'in_use'),
			COALESCE((SELECT SUM(u.qty) FROM tooling_uses u JOIN tooling_part_events e ON e.use_id = u.id AND e.action = 'mount' AND e.undone_at IS NULL
				WHERE u.part_id = $1::uuid AND u.ended_at IS NULL AND u.voided_at IS NULL AND e.to_node_id = $2::uuid), 0)::float8`, part, node).Scan(&inUse, &open); err != nil {
		return err
	}
	if inUse && math.Abs(after-open) > math.Abs(before-open)+0.0005 {
		return ErrToolingInUse
	}
	return nil
}

// GetMovements: die letzten 50 Bewegungen eines Teils. Orte, die s nicht sieht, stehen ohne Kennung
// und Namen. Referenz und Notiz kommen, wie sie gespeichert sind – Handler.movementTexts kürzt sie.
func (r *Repository) GetMovements(ctx context.Context, s stockscope.Sight, partID string) ([]*StockMovement, error) {
	vis := stockscope.NodeColVisibleSQL("sm.storage_node_id", 2)
	rows, err := r.db.Query(ctx, `
		SELECT sm.id, sm.part_id, sm.type, sm.qty, sm.qty_before, sm.qty_after,
			CASE WHEN `+vis+` THEN COALESCE(sm.storage_node_id::text,'') ELSE '' END,
			CASE WHEN `+vis+` THEN COALESCE(sn.name,'') ELSE '`+stockscope.ForeignNode+`' END,
			COALESCE(sm.reference,''), COALESCE(sm.notes,''), COALESCE(sm.transfer_id::text,''), sm.created_by, sm.created_at,
			sp.name, u.first_name||' '||u.last_name
		FROM stock_movements sm
		JOIN spare_parts sp ON sm.part_id = sp.id
		JOIN users u ON sm.created_by = u.id
		LEFT JOIN storage_nodes sn ON sm.storage_node_id = sn.id
		WHERE sm.part_id=$1 ORDER BY sm.created_at DESC LIMIT 50`, partID, s.Arg())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var movements []*StockMovement
	for rows.Next() {
		m := &StockMovement{}
		if err := rows.Scan(&m.ID, &m.PartID, &m.Type, &m.Qty, &m.QtyBefore, &m.QtyAfter,
			&m.StorageNodeID, &m.StorageName, &m.Reference, &m.Notes, &m.TransferID, &m.CreatedBy, &m.CreatedAt,
			&m.PartName, &m.UserName); err != nil {
			return nil, err
		}
		movements = append(movements, m)
	}
	return movements, rows.Err()
}

// GetLowStock: aktive Teile unter Mindestbestand, die s sieht.
func (r *Repository) GetLowStock(ctx context.Context, s stockscope.Sight) ([]*SparePart, error) {
	rows, err := r.db.Query(ctx, partScopeSelect+` AND sp.active=true AND sp.stock_qty <= sp.min_qty ORDER BY sp.stock_qty ASC`, s.Arg())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	parts := []*SparePart{}
	for rows.Next() {
		p, err := scanPart(rows)
		if err != nil {
			return nil, err
		}
		parts = append(parts, p)
	}
	return parts, rows.Err()
}

// GetStats: Kennzahlen über die aktiven Teile, die s sieht.
func (r *Repository) GetStats(ctx context.Context, s stockscope.Sight) (map[string]interface{}, error) {
	var total, lowStock, critical, empty int
	var totalValue float64
	if err := r.db.QueryRow(ctx, `WITH `+stockscope.PartDeptCTE+`
		SELECT COUNT(*), COUNT(*) FILTER (WHERE stock_qty <= min_qty), COUNT(*) FILTER (WHERE stock_qty <= critical_qty),
			COUNT(*) FILTER (WHERE stock_qty <= 0), COALESCE(SUM(stock_qty * price), 0)::float8
		FROM spare_parts sp WHERE sp.active=true AND `+stockscope.PartVisibleSQL("sp", 1), s.Arg()).
		Scan(&total, &lowStock, &critical, &empty, &totalValue); err != nil {
		return nil, err
	}
	return map[string]interface{}{"total": total, "low_stock": lowStock, "critical": critical, "empty": empty, "total_value": totalValue}, nil
}

func (r *Repository) ListFieldDefs(ctx context.Context) ([]*CustomFieldDef, error) {
	if err := r.ensureCustomFieldTables(ctx); err != nil {
		return nil, err
	}
	rows, err := r.db.Query(ctx, `SELECT id, name, field_type, sort_order, active, created_at FROM spare_part_field_defs WHERE active=true ORDER BY sort_order, name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var defs []*CustomFieldDef
	for rows.Next() {
		d := &CustomFieldDef{}
		if err := rows.Scan(&d.ID, &d.Name, &d.FieldType, &d.SortOrder, &d.Active, &d.CreatedAt); err != nil {
			return nil, err
		}
		defs = append(defs, d)
	}
	return defs, rows.Err()
}

func (r *Repository) CreateFieldDef(ctx context.Context, d *CustomFieldDef) error {
	if err := r.ensureCustomFieldTables(ctx); err != nil {
		return err
	}
	if d.FieldType == "" {
		d.FieldType = "text"
	}
	if d.SortOrder == 0 {
		d.SortOrder = 100
	}
	return r.db.QueryRow(ctx, `INSERT INTO spare_part_field_defs (id, name, field_type, sort_order) VALUES (pdh_uuid_v7(), $1, $2, $3) RETURNING id, active, created_at`, d.Name, d.FieldType, d.SortOrder).Scan(&d.ID, &d.Active, &d.CreatedAt)
}

func (r *Repository) GetFieldValues(ctx context.Context, partID string) ([]*CustomFieldValue, error) {
	if err := r.ensureCustomFieldTables(ctx); err != nil {
		return nil, err
	}
	rows, err := r.db.Query(ctx, `SELECT d.id, d.name, d.field_type, COALESCE(v.value, '') FROM spare_part_field_defs d LEFT JOIN spare_part_field_values v ON v.field_id=d.id AND v.part_id=$1 WHERE d.active=true ORDER BY d.sort_order, d.name`, partID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var values []*CustomFieldValue
	for rows.Next() {
		v := &CustomFieldValue{}
		if err := rows.Scan(&v.FieldID, &v.Name, &v.FieldType, &v.Value); err != nil {
			return nil, err
		}
		values = append(values, v)
	}
	return values, rows.Err()
}

func (r *Repository) UpsertFieldValues(ctx context.Context, partID string, values map[string]string) error {
	if err := r.ensureCustomFieldTables(ctx); err != nil {
		return err
	}
	for fieldID, value := range values {
		if strings.TrimSpace(fieldID) == "" {
			continue
		}
		if _, err := r.db.Exec(ctx, `INSERT INTO spare_part_field_values (part_id, field_id, value, updated_at) VALUES ($1, $2, $3, NOW()) ON CONFLICT (part_id, field_id) DO UPDATE SET value=EXCLUDED.value, updated_at=NOW()`, partID, fieldID, value); err != nil {
			return err
		}
	}
	return nil
}

type Service struct{ repo *Repository }

func NewService(repo *Repository) *Service { return &Service{repo: repo} }

func (s *Service) Create(ctx context.Context, in *CreatePartInput, userID string) (*SparePart, error) {
	p := &SparePart{
		PartNumber: in.PartNumber, Name: in.Name, Description: in.Description, Category: in.Category,
		Manufacturer: in.Manufacturer, ManufacturerID: in.ManufacturerID, ManufacturerPart: in.ManufacturerPart, Unit: in.Unit,
		MinQty: in.MinQty, CriticalQty: in.CriticalQty, ReorderQty: in.ReorderQty,
		Price: in.Price, InfrastructureID: in.InfrastructureID, CreatedBy: userID,
	}
	if p.Unit == "" {
		p.Unit = "Stück"
	}
	return p, s.repo.Create(ctx, p)
}

func (s *Service) Update(ctx context.Context, id string, in *UpdatePartInput) error {
	p := &SparePart{
		PartNumber: in.PartNumber, Name: in.Name, Description: in.Description, Category: in.Category,
		Manufacturer: in.Manufacturer, ManufacturerID: in.ManufacturerID, ManufacturerPart: in.ManufacturerPart, Unit: in.Unit,
		MinQty: in.MinQty, CriticalQty: in.CriticalQty, ReorderQty: in.ReorderQty,
		Price: in.Price,
	}
	if in.InfrastructureID.ID != "" {
		p.InfrastructureID = &in.InfrastructureID.ID
	}
	if p.Unit == "" {
		p.Unit = "Stück"
	}
	return s.repo.Update(ctx, id, p, in.InfrastructureID)
}

func (s *Service) GetByID(ctx context.Context, id string) (*SparePart, error) {
	return s.repo.GetByID(ctx, id)
}

// List, GetLowStock, GetStats, GetMovements und GetStockLocations: nur, was sight sieht
// (stockscope.Sight{All: true} = alles).
func (s *Service) List(ctx context.Context, sight stockscope.Sight, cat, status, q string) ([]*SparePart, error) {
	return s.repo.List(ctx, sight, cat, status, q)
}
func (s *Service) GetLowStock(ctx context.Context, sight stockscope.Sight) ([]*SparePart, error) {
	return s.repo.GetLowStock(ctx, sight)
}
func (s *Service) GetMovements(ctx context.Context, sight stockscope.Sight, partID string) ([]*StockMovement, error) {
	return s.repo.GetMovements(ctx, sight, partID)
}
func (s *Service) GetStats(ctx context.Context, sight stockscope.Sight) (map[string]interface{}, error) {
	return s.repo.GetStats(ctx, sight)
}
func (s *Service) ListFieldDefs(ctx context.Context) ([]*CustomFieldDef, error) {
	return s.repo.ListFieldDefs(ctx)
}
func (s *Service) CreateFieldDef(ctx context.Context, in *CreateFieldDefInput) (*CustomFieldDef, error) {
	d := &CustomFieldDef{Name: in.Name, FieldType: in.FieldType, SortOrder: in.SortOrder}
	return d, s.repo.CreateFieldDef(ctx, d)
}
func (s *Service) GetFieldValues(ctx context.Context, partID string) ([]*CustomFieldValue, error) {
	return s.repo.GetFieldValues(ctx, partID)
}
func (s *Service) UpsertFieldValues(ctx context.Context, partID string, values map[string]string) error {
	return s.repo.UpsertFieldValues(ctx, partID, values)
}
func (s *Service) GetStockAtLocation(ctx context.Context, partID, storageNodeID string) (float64, error) {
	return s.repo.GetStockAtLocation(ctx, partID, storageNodeID)
}
func (s *Service) GetStockLocations(ctx context.Context, sight stockscope.Sight, partID string) ([]*PartStock, error) {
	return s.repo.GetStockLocations(ctx, sight, partID)
}

var eventBus *addins.EventBus

// SetEventBus verbindet dieses Modul mit dem Add-in-Ereignis-Bus (wird in main.go gesetzt).
func SetEventBus(b *addins.EventBus) { eventBus = b }

func (s *Service) Book(ctx context.Context, in *BookMovementInput, userID string) (*StockMovement, error) {
	if strings.TrimSpace(in.StorageNodeID) == "" {
		return nil, fmt.Errorf("Lagerort ist Pflicht")
	}
	in.PartID, in.StorageNodeID = normID(in.PartID), normID(in.StorageNodeID)
	if err := checkMove(in); err != nil {
		return nil, err
	}
	m := moveOf(in, userID)
	bookErr := s.repo.bookMovementChecked(ctx, m)
	if bookErr == nil && eventBus != nil {
		eventBus.Publish("inventory.booked", map[string]interface{}{
			"part_id": m.PartID, "type": string(m.Type), "qty": m.Qty,
			"qty_before": m.QtyBefore, "qty_after": m.QtyAfter,
			"storage_node_id": m.StorageNodeID, "created_by": m.CreatedBy,
		})
	}
	return m, bookErr
}

// BookMany bucht mehrere Bewegungen in einer Transaktion – ganz oder gar
// nicht (z. B. alle Positionen eines Lieferscheins). Gleiche Prüfungen wie Book,
// gemeinsamer Kern mit der Seite „Material buchen“ (BookBatch).
func (s *Service) BookMany(ctx context.Context, ins []*BookMovementInput, userID string) ([]*StockMovement, error) {
	items := make([]BatchItem, len(ins))
	for i, in := range ins {
		items[i] = BatchItem{Move: in}
	}
	res, err := s.BookBatch(ctx, items, userID)
	if err != nil {
		return nil, err
	}
	moves := make([]*StockMovement, len(res))
	for i, r := range res {
		moves[i] = r.Move
	}
	return moves, nil
}

// Handler: Schnittstelle /api/v1/inventory. BookAllowed prüft eine Buchung über
// POST /book über das Recht der Route hinaus (Korrektur-Recht, Abteilung je Lagerort und
// Bezug, Bezug offen) – gesetzt von der Weboberfläche (main.go). Ohne Prüfung lehnt die
// Route jede Buchung ab (fail-closed). StocktakeAllowed prüft alle Wege der
// Inventur mit allen Lagerorten der Sitzung (Recht in der Abteilung jedes Orts, 0.82.100);
// ohne Prüfung lehnen sie ab. StocktakeBookAllowed prüft beim Buchen der Inventur zusätzlich
// jede Zeile, die eine Buchung erzeugt (Teil und Ort wie eine Einzelbuchung; läuft in der
// Buchungstransaktion), StocktakePartsAllowed die Teile, die jemand beim Zählen ergänzt oder
// zuordnet (bad: Stelle des ersten abgelehnten Teils, -1 = keins bestimmt); ohne Prüfung
// lehnen diese Wege ab. Sight sagt, was die Person im Lager sieht (alle übrigen Lesewege, 0.82.106),
// AssetAllowed prüft die Anlage beim Anlegen und Ändern eines Teils (partID leer = neues Teil); ohne
// sie lehnen die Lesewege bzw. das Setzen, Ändern und Entfernen der Anlage ab.
type Handler struct {
	svc                  *Service
	Sight                stockscope.Func
	AssetAllowed         func(r *http.Request, partID, oldInfra, newInfra string) (status int, msg string)
	BookAllowed          func(r *http.Request, in *BookMovementInput) (status int, msg string)
	StocktakeAllowed     func(r *http.Request, nodeIDs []string) (status int, msg string)
	StocktakeBookAllowed func(r *http.Request, nodeIDs []string, pairs []PartAtNode) (status int, msg string)
	// StocktakeCancelAllowed: Abbrechen (Festlegung F2) – unter der Sperre mit dem Stand der Inventur.
	StocktakeCancelAllowed func(r *http.Request, nodeIDs []string, info StocktakeCancelInfo) (status int, msg string)
	StocktakePartsAllowed  func(r *http.Request, partIDs []string) (bad, status int, msg string)
	StocktakeNames         func(r *http.Request, sessions []*StocktakeSession) error // FromName/ToName nicht sichtbarer Orte neutral; nil = keine Namen
	StocktakeItems         func(r *http.Request, items []*StocktakeItem) error       // Teile neutral, die die Person nicht sehen darf; nil = keine Teile beim Namen
	MovementTexts          func(r *http.Request, moves []*StockMovement) error       // Referenz und Notiz, wie die Person sie sehen darf (Vorgänge, 0.82.106); nil = beide leer
	StocktakeBooked        func(ctx context.Context, pairs []PartAtNode)             // nach dem Buchen: Folgen je Teil (Kanban); nil = keine
	StocktakeClosed        func(ctx context.Context, sessionID string)               // nach Buchen oder Abbrechen: Protokoll (B6); nil = erst der Nachlauf
}

// PartAtNode: ein Teil an einem Lagerort (Zeile einer Inventur, die gebucht wird).
type PartAtNode struct{ PartID, NodeID string }

func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

func (h *Handler) Routes(jwtSecret string) chi.Router {
	r := chi.NewRouter()
	r.Use(middleware.Auth(jwtSecret))
	// Lesen: nur mit Lager-Recht und Sicht (Feldsätze und Felddefinitionen haben keine Abteilung) …
	read := r.With(stockscope.Require(func() stockscope.Func { return h.Sight }))
	read.Get("/", h.List)
	read.Get("/low", h.LowStock)
	read.Get("/stats", h.Stats)
	read.Get("/fields", h.ListFields)
	read.Get("/fields/{fieldID}/options", h.ListFieldOptions)
	read.Get("/field-sets", h.ListFieldSets)
	read.Get("/field-sets/{setID}/fields", h.ListFieldsForSet)
	read.Get("/{id}", h.GetByID)
	// … und alles unter einem Teil nur, wenn die Person das Teil sieht
	part := read.With(h.visiblePart)
	part.Get("/{id}/field-set", h.GetAssignedFieldSet)
	part.Get("/{id}/field-sets", h.GetAssignedFieldSets)
	part.Get("/{id}/fields", h.GetFieldValues)
	part.Get("/{id}/fields-assigned", h.GetAssignedFieldValuesMulti)
	part.Get("/{id}/movements", h.GetMovements)
	part.Get("/{id}/stock", h.GetStockLocations)
	part.Get("/{id}/stock/{nodeID}", h.GetStockAtLocation)
	// Schreiben: Rechte-Sperre (perm_gate.go), dazu die Prüfungen oben an Handler
	r.Post("/", h.Create)
	r.Post("/fields", h.CreateField)
	r.Post("/fields/{fieldID}/options", h.CreateFieldOption)
	r.Post("/field-sets", h.CreateFieldSet)
	r.Post("/field-sets/{setID}/fields", h.CreateFieldInSet)
	r.Post("/book", h.Book)
	r.Post("/{id}", h.Update)                     // FIX: war PUT, wird von Cloudflare/Nginx blockiert
	r.Post("/{id}/field-set", h.AssignFieldSet)   // FIX: war PUT
	r.Post("/{id}/field-sets", h.AssignFieldSets) // FIX: war PUT
	r.Post("/{id}/fields", h.UpsertFieldValues)   // FIX: war PUT
	r.Post("/stocktake", h.CreateStocktake)
	r.Get("/stocktake/open", h.ListOpenStocktakes)
	r.Get("/stocktake/{sessionID}", h.GetStocktake)
	r.Post("/stocktake/{sessionID}/count", h.SubmitStocktakeCounts)
	r.Post("/stocktake/{sessionID}/items", h.AddStocktakeItem)
	r.Post("/stocktake/{sessionID}/book", h.BookStocktake)
	r.Post("/stocktake/{sessionID}/cancel", h.CancelStocktake)
	r.Post("/stocktake/{sessionID}/confirm", h.ConfirmStocktake)
	return r
}

// notFound: ein fremder und ein unbekannter Datensatz antworten gleich.
func notFound(w http.ResponseWriter) { response.Error(w, http.StatusNotFound, "nicht gefunden") }

// validID: Kennung in der Schreibweise 8-4-4-4-12 (alles andere gibt es nicht).
func validID(id string) bool { return len(id) == 36 && uuid.Validate(id) == nil }

// visiblePart: Lesewege unter einem Teil nur, wenn die Person es sieht.
func (h *Handler) visiblePart(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := chi.URLParam(r, "id")
		if !validID(id) {
			notFound(w)
			return
		}
		ok, err := h.svc.repo.PartVisible(r.Context(), stockscope.From(r.Context()), id)
		if err != nil {
			response.Fail(w, 500, err)
			return
		}
		if !ok {
			notFound(w)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func uid(r *http.Request) string { v, _ := r.Context().Value(middleware.UserIDKey).(string); return v }

func decodeJSONOrForm(r *http.Request, v interface{}, apply func()) error {
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if strings.Contains(ct, "application/x-www-form-urlencoded") || strings.Contains(ct, "multipart/form-data") {
		if err := r.ParseForm(); err != nil {
			return err
		}
		apply()
		return nil
	}
	return json.NewDecoder(r.Body).Decode(v)
}

func f64(r *http.Request, name string) float64 {
	v, _ := strconv.ParseFloat(strings.ReplaceAll(r.FormValue(name), ",", "."), 64)
	return v
}

func optionalFormID(r *http.Request, name string) *string {
	v := strings.TrimSpace(r.FormValue(name))
	if v == "" {
		return nil
	}
	return &v
}

// partInputFromForm: Angaben des Formulars samt Anlage (infrastructure_id).
func partInputFromForm(r *http.Request) CreatePartInput {
	return CreatePartInput{
		PartNumber: r.FormValue("part_number"), Name: r.FormValue("name"), Description: r.FormValue("description"),
		Category: r.FormValue("category"), Manufacturer: formManufacturer(r),
		ManufacturerID:   optionalFormID(r, "manufacturer_id"),
		ManufacturerPart: r.FormValue("manufacturer_part"), Unit: r.FormValue("unit"),
		MinQty: f64(r, "min_qty"), CriticalQty: f64(r, "critical_qty"), ReorderQty: f64(r, "reorder_qty"),
		Price: f64(r, "price"), InfrastructureID: optionalFormID(r, "infrastructure_id"),
	}
}

func updateInputFromForm(r *http.Request) UpdatePartInput {
	c := partInputFromForm(r)
	return UpdatePartInput{
		PartNumber: c.PartNumber, Name: c.Name, Description: c.Description, Category: c.Category,
		Manufacturer: c.Manufacturer, ManufacturerID: c.ManufacturerID, ManufacturerPart: c.ManufacturerPart, Unit: c.Unit,
		MinQty: c.MinQty, CriticalQty: c.CriticalQty, ReorderQty: c.ReorderQty, Price: c.Price,
		InfrastructureID: OptionalID{Set: r.Form.Has("infrastructure_id"), ID: derefID(c.InfrastructureID)},
	}
}

// assetAllowed: Anlage eines Teils setzen, ändern oder entfernen; schreibt die Ablehnung (false).
func (h *Handler) assetAllowed(w http.ResponseWriter, r *http.Request, partID, oldInfra, newInfra string) bool {
	if h.AssetAllowed == nil {
		response.Error(w, 503, "die Anlage eines Teils ist über die Schnittstelle nicht eingerichtet")
		return false
	}
	if code, msg := h.AssetAllowed(r, partID, oldInfra, newInfra); code != 0 {
		response.Error(w, code, msg)
		return false
	}
	return true
}

// partSaveError: Antwort, wenn ein Teil nicht gespeichert wurde – mit den Texten der Seite, nie mit dem
// Wortlaut der Datenbank.
func partSaveError(w http.ResponseWriter, err error) {
	var pg *pgconn.PgError
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		notFound(w)
		return
	case errors.Is(err, errAssetChanged):
		response.Fail(w, http.StatusConflict, err)
		return
	case !errors.As(err, &pg):
	case pg.ConstraintName == "idx_spare_partno":
		response.Error(w, http.StatusConflict, "Diese Teilenummer ist bereits vergeben")
		return
	case pg.Code == pgForeignKey && strings.Contains(pg.ConstraintName, "infrastructure"):
		response.Error(w, http.StatusBadRequest, "Diese Anlage gibt es nicht.")
		return
	case pg.Code == pgForeignKey && strings.Contains(pg.ConstraintName, "manufacturer"):
		response.Error(w, http.StatusBadRequest, "Diesen Hersteller gibt es nicht.")
		return
	case strings.HasPrefix(pg.Code, "22") || pg.Code == "23514": // zu lang, keine Zahl, keine Kennung, unzulässiger Wert
		response.Error(w, http.StatusBadRequest, "Eine Angabe ist ungültig oder zu lang.")
		return
	}
	log.Error().Err(err).Str("component", "lager").Msg("ersatzteil über die schnittstelle speichern")
	response.Error(w, http.StatusInternalServerError, "Das Teil konnte nicht gespeichert werden.")
}

const pgForeignKey = "23503"

func (h *Handler) Create(w http.ResponseWriter, r *http.Request) {
	var in CreatePartInput
	if err := decodeJSONOrForm(r, &in, func() { in = partInputFromForm(r) }); err != nil {
		response.Error(w, 400, "ungültige eingabe")
		return
	}
	if response.Refused(w, response.Need("part_number", in.PartNumber, "Bitte eine Teilenummer angeben"), response.Need("name", in.Name, "Bitte einen Namen angeben")) {
		return
	}
	if infra := normID(derefID(in.InfrastructureID)); infra == "" {
		in.InfrastructureID = nil
	} else if !h.assetAllowed(w, r, "", "", infra) {
		return
	} else {
		in.InfrastructureID = &infra
	}
	p, err := h.svc.Create(r.Context(), &in, uid(r))
	if err != nil {
		partSaveError(w, err)
		return
	}
	response.JSON(w, 201, p)
}

func (h *Handler) Update(w http.ResponseWriter, r *http.Request) {
	var in UpdatePartInput
	if err := decodeJSONOrForm(r, &in, func() { in = updateInputFromForm(r) }); err != nil {
		response.Error(w, 400, "ungültige eingabe")
		return
	}
	if response.Refused(w, response.Need("part_number", in.PartNumber, "Bitte eine Teilenummer angeben"), response.Need("name", in.Name, "Bitte einen Namen angeben")) {
		return
	}
	id := chi.URLParam(r, "id")
	if !validID(id) {
		notFound(w)
		return
	}
	if infra := &in.InfrastructureID; infra.Set {
		old, err := h.svc.GetByID(r.Context(), id)
		if errors.Is(err, pgx.ErrNoRows) {
			notFound(w)
			return
		}
		if err != nil {
			partSaveError(w, err)
			return
		}
		infra.ID = normID(infra.ID)
		if oldID := derefID(old.InfrastructureID); infra.ID == oldID {
			infra.Set = false // unverändert: die Anlage bleibt, auch wenn sie gerade jemand anders ändert
		} else if !h.assetAllowed(w, r, id, oldID, infra.ID) {
			return
		} else {
			infra.Was = oldID
		}
	}
	if err := h.svc.Update(r.Context(), id, &in); err != nil {
		partSaveError(w, err)
		return
	}
	response.JSON(w, 200, map[string]string{"status": "gespeichert"})
}

func (h *Handler) GetByID(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !validID(id) {
		notFound(w)
		return
	}
	p, err := h.svc.repo.GetVisible(r.Context(), stockscope.From(r.Context()), id)
	if errors.Is(err, pgx.ErrNoRows) {
		notFound(w)
		return
	}
	if err != nil {
		response.Fail(w, 500, err)
		return
	}
	response.JSON(w, 200, p)
}

func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	parts, err := h.svc.List(r.Context(), stockscope.From(r.Context()), r.URL.Query().Get("category"), r.URL.Query().Get("status"), r.URL.Query().Get("q"))
	if err != nil {
		response.Fail(w, 500, err)
		return
	}
	response.JSON(w, 200, parts)
}

func (h *Handler) LowStock(w http.ResponseWriter, r *http.Request) {
	parts, err := h.svc.GetLowStock(r.Context(), stockscope.From(r.Context()))
	if err != nil {
		response.Fail(w, 500, err)
		return
	}
	response.JSON(w, 200, parts)
}

func (h *Handler) Stats(w http.ResponseWriter, r *http.Request) {
	stats, err := h.svc.GetStats(r.Context(), stockscope.From(r.Context()))
	if err != nil {
		response.Fail(w, 500, err)
		return
	}
	response.JSON(w, 200, stats)
}

func (h *Handler) Book(w http.ResponseWriter, r *http.Request) {
	var in BookMovementInput
	if err := decodeJSONOrForm(r, &in, func() {
		qty, _ := strconv.ParseFloat(strings.ReplaceAll(r.FormValue("qty"), ",", "."), 64)
		in = BookMovementInput{
			PartID: r.FormValue("part_id"), Type: MovementType(r.FormValue("type")), Qty: qty,
			StorageNodeID: r.FormValue("storage_node_id"), ToStorageNodeID: r.FormValue("to_storage_node_id"),
			Reference: r.FormValue("reference"), Notes: r.FormValue("notes"), Reason: r.FormValue("reason"),
		}
	}); err != nil {
		response.Error(w, 400, "ungültige eingabe")
		return
	}
	if h.BookAllowed == nil {
		response.Error(w, 503, "buchen über die Schnittstelle ist nicht eingerichtet")
		return
	}
	if code, msg := h.BookAllowed(r, &in); code != 0 {
		response.Error(w, code, msg)
		return
	}
	if in.Type == MovementOut {
		in.NoNegative = true // kein Minusbestand über die Schnittstelle
	}
	if in.Type == MovementCorrect { // der Grund ist Pflicht (seit Migration 282): Feld reason, ersatzweise notes
		if strings.TrimSpace(in.Reason) == "" {
			in.Reason = in.Notes
		}
		if strings.TrimSpace(in.Reason) == "" {
			response.Error(w, 400, "Eine Korrektur braucht einen Grund (Feld reason oder notes).")
			return
		}
		in.Reason = string([]rune(strings.TrimSpace(in.Reason))[:min(200, len([]rune(strings.TrimSpace(in.Reason))))])
	}
	if len([]rune(in.Reference)) > 255 {
		in.Reference = string([]rune(in.Reference)[:255])
	}
	if in.Type == MovementTransfer { // Umbuchen: beide Seiten; Antwort ist wie bisher die Bewegung an der Quelle
		_, moves, err := h.svc.Transfer(r.Context(), []TransferItem{{PartID: in.PartID, FromNodeID: in.StorageNodeID, ToNodeID: in.ToStorageNodeID, Qty: in.Qty}},
			uid(r), TransferOpts{Reference: in.Reference, Notes: in.Notes})
		if err != nil {
			response.Fail(w, 400, err)
			return
		}
		response.JSON(w, 201, moves[0])
		return
	}
	m, err := h.svc.Book(r.Context(), &in, uid(r))
	if err != nil {
		response.Fail(w, 400, err)
		return
	}
	response.JSON(w, 201, m)
}

func (h *Handler) GetMovements(w http.ResponseWriter, r *http.Request) {
	movements, err := h.svc.GetMovements(r.Context(), stockscope.From(r.Context()), chi.URLParam(r, "id"))
	if err != nil {
		response.Fail(w, 500, err)
		return
	}
	if err := h.movementTexts(r, movements); err != nil {
		log.Error().Err(err).Str("component", "lager").Msg("vorgänge an lagerbewegungen")
		response.Error(w, 500, "Bewegungen nicht lesbar")
		return
	}
	response.JSON(w, 200, movements)
}

// movementTexts: Referenz und Notiz nennen Vorgänge – nur so weit, wie die Person sie sehen darf (MovementTexts).
// Ohne Prüfung: keine Texte.
func (h *Handler) movementTexts(r *http.Request, moves []*StockMovement) error {
	if h.MovementTexts != nil {
		return h.MovementTexts(r, moves)
	}
	for _, m := range moves {
		m.Reference, m.Notes = "", ""
	}
	return nil
}

func (h *Handler) GetStockLocations(w http.ResponseWriter, r *http.Request) {
	locs, err := h.svc.GetStockLocations(r.Context(), stockscope.From(r.Context()), chi.URLParam(r, "id"))
	if err != nil {
		response.Fail(w, 500, err)
		return
	}
	response.JSON(w, 200, locs)
}

func (h *Handler) GetStockAtLocation(w http.ResponseWriter, r *http.Request) {
	node := chi.URLParam(r, "nodeID")
	if !validID(node) {
		notFound(w)
		return
	}
	ok, err := stockscope.NodeVisible(r.Context(), h.svc.repo.db, stockscope.From(r.Context()), node)
	if err == nil && !ok {
		notFound(w)
		return
	}
	var qty float64
	if err == nil {
		qty, err = h.svc.GetStockAtLocation(r.Context(), chi.URLParam(r, "id"), node)
	}
	if err != nil {
		response.Fail(w, 500, err)
		return
	}
	response.JSON(w, 200, map[string]float64{"qty": qty})
}

func (h *Handler) ListFields(w http.ResponseWriter, r *http.Request) {
	defs, err := h.svc.ListFieldDefs(r.Context())
	if err != nil {
		response.Fail(w, 500, err)
		return
	}
	response.JSON(w, 200, defs)
}

func (h *Handler) CreateField(w http.ResponseWriter, r *http.Request) {
	var in CreateFieldDefInput
	if err := decodeJSONOrForm(r, &in, func() {
		in.Name, in.FieldType, in.SortOrder = r.FormValue("name"), r.FormValue("field_type"), int(f64(r, "sort_order"))
	}); err != nil {
		response.Error(w, 400, "ungültige eingabe")
		return
	}
	d, err := h.svc.CreateFieldDef(r.Context(), &in)
	if err != nil {
		response.Fail(w, 500, err)
		return
	}
	response.JSON(w, 201, d)
}

func (h *Handler) GetFieldValues(w http.ResponseWriter, r *http.Request) {
	values, err := h.svc.GetFieldValues(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		response.Fail(w, 500, err)
		return
	}
	response.JSON(w, 200, values)
}

func (h *Handler) UpsertFieldValues(w http.ResponseWriter, r *http.Request) {
	var in UpsertFieldValuesInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		response.Error(w, 400, "ungültige eingabe")
		return
	}
	if err := h.svc.UpsertFieldValues(r.Context(), chi.URLParam(r, "id"), in.Values); err != nil {
		response.Fail(w, 500, err)
		return
	}
	response.JSON(w, 200, map[string]string{"status": "gespeichert"})
}

// formManufacturer: Freitext „Hersteller“ aus einem Formular. Schickt das Formular die
// Auswahl manufacturer_id, zählt nur sie – den Namen schreibt die Datenbank aus dem
// Geschäftspartner (Migration 390). Ein alter Freitext würde sonst eine geleerte Auswahl
// wieder verbinden.
func formManufacturer(r *http.Request) string {
	if _, ok := r.Form["manufacturer_id"]; ok {
		return ""
	}
	return strings.TrimSpace(r.FormValue("manufacturer"))
}
