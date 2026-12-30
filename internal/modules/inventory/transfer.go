package inventory

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Umbuchen (0.82.103): Teile von einem Lagerort an einen anderen. Je Position zwei Bewegungen –
// Art „transfer“ an der Quelle, Art „in“ am Ziel –, alle einer Umbuchung mit derselben
// transfer_id und in einer Transaktion, ganz oder gar nicht. Der einzige Weg, der die Art
// „transfer“ bucht; eine Umbuchung trägt nie einen Bezug (Vorgang, Anlage).

// MaxTransferItems: so viele Positionen nimmt eine Umbuchung höchstens an.
const MaxTransferItems = 100

// TransferItem: eine Position – Menge eines Teils von einem Lagerort an einen anderen.
type TransferItem struct {
	PartID, FromNodeID, ToNodeID string
	Qty                          float64
}

// TransferOpts: Referenz und Notiz für alle Bewegungen der Umbuchung.
type TransferOpts struct {
	Reference, Notes string
	// Claim läuft als Erstes in der Transaktion (Einmal-Kennung, wie BookBatchOpts.BeforeBook).
	// Ein Fehler bricht die Umbuchung ab und wird unverändert zurückgegeben.
	Claim func(ctx context.Context, tx pgx.Tx) error
	// Done läuft nach den Bewegungen noch in der Transaktion (mit der Kennung der Umbuchung), z. B. um
	// einen Auftrag abzuschließen. Ein Fehler bricht alles ab.
	Done func(ctx context.Context, tx pgx.Tx, transferID string) error
	// MaxItems hebt die Grenze MaxTransferItems an, wenn der Aufrufer die Positionen selbst bildet
	// (eine Bestellung kann aus vielen Fächern kommen).
	MaxItems int
	// Tooling: Schritt des Werkzeugarchivs, darf am Ort „im Einsatz“ buchen (checkToolingInUse).
	Tooling bool
}

// TransferRefused: Eine Position lässt sich nicht umbuchen (Bestand, Inventur, Lagerort) – der Text ist für die Person bestimmt.
type TransferRefused struct{ error }

func (e *TransferRefused) Unwrap() error { return e.error }

// stockKey: ein Teil an einem Lagerort.
type stockKey struct{ part, node string }

// roundQty: Bestände und Bewegungen haben drei Nachkommastellen (NUMERIC(12,3)). Gerundet wird
// vor dem Buchen, damit Quelle und Ziel dieselbe Menge bekommen.
func roundQty(q float64) float64 { return math.Round(q*1000) / 1000 }

// Transfer bucht alle Positionen um. Ergebnis: die Kennung der Umbuchung und je Position in der
// Reihenfolge der Eingabe die Bewegung an der Quelle, dann die am Ziel. Fehlertexte nennen
// Position und Teilenummer. „inventory.booked“ geht nach dem Commit für jede Bewegung hinaus.
//
// Sperrreihenfolge wie BookBatchWith: Einmal-Kennung, Inventursperre geteilt, Teile sortiert,
// dann Lagerplätze sortiert nach (Teil, Ort). Ob der Bestand reicht, steht bei checkTransferStock.
func (s *Service) Transfer(ctx context.Context, items []TransferItem, userID string, opts TransferOpts) (string, []*StockMovement, error) {
	p, err := planTransfer(items, opts)
	if err != nil {
		return "", nil, err
	}
	tx, err := s.repo.db.Begin(ctx)
	if err != nil {
		return "", nil, err
	}
	defer tx.Rollback(ctx)
	id, moves, err := p.book(ctx, tx, userID, opts)
	if err != nil {
		return "", nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", nil, err
	}
	PublishBooked(moves...)
	return id, moves, nil
}

// TransferInTx bucht wie Transfer in der Transaktion des Aufrufers. Die Ereignisse schickt er nach dem Commit mit PublishBooked.
func TransferInTx(ctx context.Context, tx pgx.Tx, items []TransferItem, userID string, opts TransferOpts) (string, []*StockMovement, error) {
	p, err := planTransfer(items, opts)
	if err != nil {
		return "", nil, err
	}
	return p.book(ctx, tx, userID, opts)
}

// transferPlan: die geprüften Positionen samt Teilen und Orten (ohne Doppelte, sortiert).
type transferPlan struct {
	items        []TransferItem
	parts, nodes []string
	badPos       int // erste Position mit fehlendem oder ungültigem Ort (Meldung mit Teilenummer)
	badNode      string
}

func planTransfer(items []TransferItem, opts TransferOpts) (p transferPlan, err error) {
	if len(items) == 0 {
		return p, errors.New("keine Position")
	}
	if limit := max(MaxTransferItems, opts.MaxItems); len(items) > limit {
		return p, fmt.Errorf("höchstens %d Positionen je Umbuchung", limit)
	}
	p.items = append([]TransferItem(nil), items...) // die Eingabe des Aufrufers bleibt unverändert
	seen := map[string]bool{}
	collect := func(list *[]string, id string) {
		if !seen[id] {
			seen[id] = true
			*list = append(*list, id)
		}
	}
	for i := range p.items {
		it := &p.items[i]
		for n, f := range []struct {
			id   *string
			name string
		}{{&it.PartID, "Ersatzteil"}, {&it.FromNodeID, "Quell-Lagerort"}, {&it.ToNodeID, "Ziel-Lagerort"}} {
			u, err := uuid.Parse(normID(*f.id))
			switch {
			case err == nil:
				*f.id = u.String()
			case n == 0:
				return p, fmt.Errorf("Position %d: %s fehlt oder ist ungültig", i+1, f.name)
			case p.badNode == "":
				p.badPos, p.badNode = i, f.name
			}
		}
		collect(&p.parts, it.PartID)
		collect(&p.nodes, it.FromNodeID)
		collect(&p.nodes, it.ToNodeID)
	}
	sort.Strings(p.parts)
	sort.Strings(p.nodes)
	return p, nil
}

func (p transferPlan) book(ctx context.Context, tx pgx.Tx, userID string, opts TransferOpts) (string, []*StockMovement, error) {
	items, parts, nodes := p.items, p.parts, p.nodes
	if opts.Claim != nil {
		if err := opts.Claim(ctx, tx); err != nil {
			return "", nil, err
		}
	}
	numbers, err := partNumbers(ctx, tx, parts)
	if err != nil {
		return "", nil, err
	}
	fail := func(i int, err error) error {
		if no := numbers[items[i].PartID]; no != "" {
			return fmt.Errorf("Position %d (%s): %w", i+1, no, err)
		}
		return fmt.Errorf("Position %d: %w", i+1, err)
	}
	if p.badNode != "" {
		return "", nil, fail(p.badPos, fmt.Errorf("%s fehlt oder ist ungültig", p.badNode))
	}
	for i := range items {
		if err := checkTransferItem(&items[i], numbers); err != nil {
			return "", nil, fail(i, &TransferRefused{err})
		}
	}

	// Inventursperre vor allen Zeilensperren (siehe lockStocktakeShared), dann die Teile
	if err := lockStocktakeShared(ctx, tx); err != nil {
		return "", nil, err
	}
	for _, p := range parts {
		if err := lockPart(ctx, tx, p); err != nil {
			return "", nil, err
		}
	}
	if i, err := checkTransferNodes(ctx, tx, items, nodes); err != nil {
		if i < 0 {
			return "", nil, err
		}
		return "", nil, fail(i, &TransferRefused{err})
	}
	stock, err := lockStockRows(ctx, tx, parts, nodes)
	if err != nil {
		return "", nil, err
	}
	if i, err := checkTransferStock(items, stock); err != nil {
		return "", nil, fail(i, &TransferRefused{err})
	}

	var id string
	if err := tx.QueryRow(ctx, `SELECT pdh_uuid_v7()::text`).Scan(&id); err != nil {
		return "", nil, err
	}
	// Schritte: an jedem (Teil, Ort) zuerst die Zugänge, dann die Abgänge (siehe checkTransferStock)
	moves := make([]*StockMovement, 2*len(items))
	order := make([]int, len(moves))
	for i, it := range items {
		base := StockMovement{PartID: it.PartID, Qty: it.Qty, Reference: opts.Reference, Notes: opts.Notes, TransferID: id, TransferPos: i + 1, CreatedBy: userID, tooling: opts.Tooling}
		src, dst := base, base
		src.Type, src.StorageNodeID, src.NoNegative = MovementTransfer, it.FromNodeID, true
		dst.Type, dst.StorageNodeID = MovementIn, it.ToNodeID
		moves[2*i], moves[2*i+1] = &src, &dst
		order[2*i], order[2*i+1] = 2*i, 2*i+1
	}
	sort.SliceStable(order, func(a, b int) bool {
		x, y := moves[order[a]], moves[order[b]]
		if x.PartID != y.PartID {
			return x.PartID < y.PartID
		}
		if x.StorageNodeID != y.StorageNodeID {
			return x.StorageNodeID < y.StorageNodeID
		}
		return x.Type == MovementIn && y.Type != MovementIn
	})
	for _, n := range order {
		if err := bookTx(ctx, tx, moves[n]); err != nil {
			return "", nil, fail(n/2, err)
		}
	}
	if opts.Done != nil {
		if err := opts.Done(ctx, tx, id); err != nil {
			return "", nil, err
		}
	}
	return id, moves, nil
}

// partNumbers: Teilenummern für die Fehlertexte (unbekannte Teile fehlen).
func partNumbers(ctx context.Context, tx pgx.Tx, parts []string) (map[string]string, error) {
	rows, err := tx.Query(ctx, `SELECT id::text, part_number FROM spare_parts WHERE id = ANY($1::uuid[])`, parts)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, no string
		if err := rows.Scan(&id, &no); err != nil {
			return nil, err
		}
		out[id] = no
	}
	return out, rows.Err()
}

// checkTransferItem prüft eine Position für sich und rundet ihre Menge (roundQty).
func checkTransferItem(it *TransferItem, numbers map[string]string) error {
	if _, ok := numbers[it.PartID]; !ok {
		return errors.New("Ersatzteil nicht gefunden")
	}
	if it.FromNodeID == it.ToNodeID {
		return errors.New("Quell- und Ziel-Lagerort sind gleich")
	}
	if err := checkQty(it.Qty); err != nil {
		return err
	}
	if it.Qty = roundQty(it.Qty); it.Qty <= 0 {
		return errors.New("Menge muss größer als 0 sein")
	}
	return nil
}

// checkTransferNodes: Quell- und Zielorte müssen da sein (das Ziel nicht gelöscht) und dürfen in
// keiner laufenden Inventur liegen – der Aufrufer hält die geteilte Inventursperre. Ergebnis bei
// einem Fehler: die Position, -1 ohne Bezug auf eine Position.
func checkTransferNodes(ctx context.Context, tx pgx.Tx, items []TransferItem, nodes []string) (int, error) {
	type state struct{ active, counting bool }
	known := map[string]state{}
	rows, err := tx.Query(ctx, `
		SELECT n.id::text, n.active, pdh_open_stocktake_for(n.id) IS NOT NULL
		FROM storage_nodes n WHERE n.id = ANY($1::uuid[])`, nodes)
	if err != nil {
		return -1, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var st state
		if err := rows.Scan(&id, &st.active, &st.counting); err != nil {
			return -1, err
		}
		known[id] = st
	}
	if err := rows.Err(); err != nil {
		return -1, err
	}
	for i, it := range items {
		from, okFrom := known[it.FromNodeID]
		to, okTo := known[it.ToNodeID]
		switch {
		case !okFrom:
			return i, errors.New("Quell-Lagerort nicht gefunden")
		case !okTo || !to.active:
			return i, errors.New("Ziel-Lagerort nicht gefunden")
		case from.counting:
			return i, errors.New("der Quell-Lagerort ist aktuell durch eine laufende Inventur gesperrt")
		case to.counting:
			return i, errors.New("der Ziel-Lagerort ist aktuell durch eine laufende Inventur gesperrt")
		}
	}
	return 0, nil
}

// lockStockRows sperrt die vorhandenen Bestandszeilen der Teile an den Orten, sortiert nach
// (Teil, Ort), und liest sie. Die Teile sind schon gesperrt.
func lockStockRows(ctx context.Context, tx pgx.Tx, parts, nodes []string) (map[stockKey]float64, error) {
	rows, err := tx.Query(ctx, `SELECT part_id::text, storage_node_id::text, qty::float8 FROM spare_part_stock
		WHERE part_id = ANY($1::uuid[]) AND storage_node_id = ANY($2::uuid[])
		ORDER BY part_id, storage_node_id FOR UPDATE`, parts, nodes)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[stockKey]float64{}
	for rows.Next() {
		var k stockKey
		var q float64
		if err := rows.Scan(&k.part, &k.node, &q); err != nil {
			return nil, err
		}
		out[k] = q
	}
	return out, rows.Err()
}

// checkTransferStock: reicht der Bestand? Regel, wenn dasselbe Teil in mehreren Positionen
// vorkommt: Die Reihenfolge der Eingabe zählt nicht. An jedem Ort müssen der Bestand und die
// Zugänge dieser Umbuchung zusammen alle ihre Abgänge decken – A→B und B→A oder eine Kette
// A→B→C in einer Buchung gehen also, auch wenn der Zwischenort vorher leer ist. Gebucht werden
// deshalb an jedem Ort zuerst die Zugänge. Damit aus einem Kreis leerer Orte (A→B und B→A ohne
// Bestand) kein Material entsteht, darf eine Position nicht mehr bewegen, als an ihrer Quelle
// und den Orten liegt, aus denen diese Umbuchung die Quelle beliefert.
//
// Ergebnis bei einem Fehler: die erste Position der Eingabe, ab der es nicht reicht.
func checkTransferStock(items []TransferItem, stock map[stockKey]float64) (int, error) {
	left := map[stockKey]float64{} // Bestand + Zugänge − Abgänge bisher
	for _, it := range items {
		from, to := stockKey{it.PartID, it.FromNodeID}, stockKey{it.PartID, it.ToNodeID}
		for _, k := range []stockKey{from, to} {
			if _, ok := left[k]; !ok {
				left[k] = stock[k]
			}
		}
		left[to] += it.Qty
	}
	for i, it := range items {
		from := stockKey{it.PartID, it.FromNodeID}
		free := roundQty(math.Min(left[from], supplyOf(items, stock, from)))
		if it.Qty > free {
			return i, fmt.Errorf("nicht genug Bestand am Quell-Lagerort (verfügbar: %s)", fmtQty(free))
		}
		left[from] -= it.Qty
	}
	return 0, nil
}

// supplyOf: Bestand an einem Ort und an allen Orten, von denen die Positionen ihn – auch über
// Zwischenorte – mit demselben Teil beliefern.
func supplyOf(items []TransferItem, stock map[stockKey]float64, at stockKey) float64 {
	seen := map[stockKey]bool{at: true}
	sum := 0.0
	for queue := []stockKey{at}; len(queue) > 0; queue = queue[1:] {
		k := queue[0]
		sum += math.Max(stock[k], 0)
		for _, it := range items {
			if from := (stockKey{it.PartID, it.FromNodeID}); it.PartID == k.part && it.ToNodeID == k.node && !seen[from] {
				seen[from] = true
				queue = append(queue, from)
			}
		}
	}
	return sum
}
