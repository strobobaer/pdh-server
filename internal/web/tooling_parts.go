package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/tooling"
	"pdh/pkg/database"
)

// Werkzeugarchiv: Kleinteile als Menge (Paket 5a). Sie bleiben Ersatzteile; „scharf / im Einsatz / stumpf / außer Haus“ sind Lagerorte
// (tooling.PartNode, Migration 640). Sehen: tooling.view und ein Lagerrecht am Teil. Buchen: das Werkzeugrecht und „Lager buchen“ an
// jedem beteiligten Lagerort (toolingPartNodesAllowed). Gebucht wird nur über internal/core/tooling, nie direkt im Lager.

const (
	toolingPartForeign = "Kleinteile einer anderen Abteilung"
	toolingPartPick    = "teil:" // Wert der Auswahl im Assistenten: teil:<Teil>:<Lagerort>
	permStockBook      = "inventory.book"
)

var errToolingPartsTerminal = &database.Refusal{Msg: "Kleinteile werden als Menge gewechselt. Bitte am PC wechseln."}

// toolingItemURL: Seite eines Werkzeugs oder Kleinteils; "" = fremd oder leer.
func toolingItemURL(item, part string) string {
	switch {
	case item != "":
		return toolingURL + "/" + item
	case part != "":
		return toolingPartsURL + "/" + part
	}
	return ""
}

// toolingQty: Menge mit Einheit.
func toolingQty(v float64, unit string) string { return strings.TrimSpace(toolingNum(&v) + " " + unit) }

// toolingPartsSeen: Kleinteile des Werkzeugarchivs, die die Person sieht.
func (h *Handler) toolingPartsSeen(r *http.Request) (map[string]bool, error) {
	seen := map[string]bool{}
	if h.db == nil || !h.hasPerm(r, permToolingView) {
		return seen, nil
	}
	sc, err := h.stockScopeFor(r)
	if err != nil || sc.None() {
		return seen, err
	}
	rows, err := h.db.Query(r.Context(), `WITH `+stockPartDeptCTE+` SELECT s.id::text FROM tooling_parts t JOIN spare_parts s ON s.id = t.part_id WHERE `+stockPartVisibleSQL("s", 1), sc.Arg())
	if err != nil {
		return seen, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	for _, id := range ids {
		seen[id] = true
	}
	return seen, err
}

// toolingPartNodesAllowed: „Lager buchen“ an jedem beteiligten Lagerort.
func (h *Handler) toolingPartNodesAllowed(r *http.Request, nodes []tooling.PartNode) error {
	for _, n := range nodes {
		if !h.bookAllowedAt(r, permStockBook, n.Part, n.Node) {
			return errors.New("Dafür fehlt dir das Recht „Lager buchen“ an einem der beteiligten Lagerorte.")
		}
	}
	return nil
}

// toolingPartOut: die an einer Einsatzstelle eingebauten Kleinteile.
type toolingPartOut struct {
	ID, Unit, From string // From: Lagerort, von dem sie kamen
	Qty            float64
	Sharpenable    bool
	CanRetire      bool
}

func (h *Handler) toolingPartOut(r *http.Request, p toolingPlaceRow) (*toolingPartOut, error) {
	x := &toolingPartOut{ID: p.PartID, Qty: p.Qty, CanRetire: h.toolingAtInfra(r, permToolingRetire, p.InfraID)}
	err := h.db.QueryRow(r.Context(), `SELECT s.unit, k.sharpenable, COALESCE((SELECT e.from_node_id::text FROM tooling_part_events e
			WHERE e.use_id = $2::uuid AND e.action = 'mount' AND e.undone_at IS NULL), '')
		FROM spare_parts s JOIN tooling_parts t ON t.part_id = s.id JOIN tooling_kinds k ON k.id = t.kind_id WHERE s.id = $1::uuid`, p.PartID, p.UseID).
		Scan(&x.Unit, &x.Sharpenable, &x.From)
	return x, err
}

// toolingPartStock: ein scharfes Kleinteil an einem Lagerort.
type toolingPartStock struct {
	PartID, Node, Number, Name, Unit, Codes, Path string
	Qty                                           float64
}

func (s toolingPartStock) Pick() string { return toolingPartPick + s.PartID + ":" + s.Node }
func (s toolingPartStock) Have() string { return toolingQty(s.Qty, s.Unit) }

// toolingPartStocks: scharfe Kleinteile einer Art an Orten, an denen die Person buchen darf.
func (h *Handler) toolingPartStocks(r *http.Request, places toolingPlaces, kind string) ([]toolingPartStock, error) {
	rows, err := h.db.Query(r.Context(), `SELECT s.id::text, b.storage_node_id::text, s.part_number, s.name, s.unit, COALESCE(s.ean, '') || ' ' || COALESCE(s.manufacturer_part, ''), b.qty::float8
		FROM tooling_parts t JOIN tooling_kinds k ON k.id = t.kind_id AND k.tracking <> 'single' JOIN spare_parts s ON s.id = t.part_id AND s.active
		JOIN spare_part_stock b ON b.part_id = s.id AND b.qty > 0 JOIN storage_nodes n ON n.id = b.storage_node_id AND n.active
		WHERE t.kind_id = $1::uuid AND NOT EXISTS (SELECT 1 FROM tooling_node_roles x WHERE x.storage_node_id = b.storage_node_id)
		ORDER BY lower(s.name), s.part_number, b.qty DESC LIMIT 500`, kind)
	if err != nil {
		return nil, err
	}
	all, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (s toolingPartStock, err error) {
		return s, row.Scan(&s.PartID, &s.Node, &s.Number, &s.Name, &s.Unit, &s.Codes, &s.Qty)
	})
	if err != nil {
		return nil, err
	}
	var out []toolingPartStock
	for _, s := range all { // die Rechte fragen selbst die Datenbank, deshalb erst nach dem Lesen
		if places.parts[s.PartID] && h.bookAllowedAt(r, permStockBook, s.PartID, s.Node) {
			s.Path = stockNodePath(places.lang, s.Node, places.storagePath, places.storageHidden)
			out = append(out, s)
		}
	}
	return out, nil
}

// toolingPartSplit: wie die ausgebaute Menge eines Einsatzes aufgeteilt wurde.
func (h *Handler) toolingPartSplit(ctx context.Context, lang, use string) (string, error) {
	var blunt, back, gone float64
	var retired bool
	err := h.db.QueryRow(ctx, `SELECT e.qty_blunt::float8, e.qty_back::float8, e.qty_gone::float8, e.reason_id IS NOT NULL FROM tooling_part_events e
		WHERE e.use_id = $1::uuid AND e.action = 'unmount' AND e.undone_at IS NULL`, use).Scan(&blunt, &back, &gone, &retired)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return toolingSplitText(lang, blunt, back, gone, retired), err
}

// toolingSplitText: „20 stumpf · 4 unbenutzt zurück · 1 ausgemustert“; retired = die Art wird geschärft, sonst heißt es „verbraucht“.
func toolingSplitText(lang string, blunt, back, gone float64, retired bool) string {
	away := "%s verbraucht"
	if retired {
		away = "%s ausgemustert"
	}
	var out []string
	for _, x := range []struct {
		text string
		v    float64
	}{{"%s stumpf", blunt}, {"%s unbenutzt zurück", back}, {away, gone}} {
		if x.v > 0 {
			out = append(out, fmt.Sprintf(tr(lang, x.text), toolingNum(&x.v)))
		}
	}
	return joinSub(out...)
}

// toolingOrigin: Grundlage für das Löschen eines Werkzeugs. Kam es aus dem Lager, geht das Stück dorthin zurück (moved).
type toolingOrigin struct {
	toolingBasis
	moved []tooling.PartNode
}

func (h *Handler) toolingOriginBasis(ctx context.Context, item string) (toolingOrigin, error) {
	b := toolingOrigin{toolingBasis: toolingBasis{items: []string{item}, stock: true}}
	rows, err := h.db.Query(ctx, `SELECT m.part_id::text, m.storage_node_id::text FROM tooling_stock_moves t JOIN stock_movements m ON m.id = t.movement_id
		WHERE t.item_id = $1::uuid AND m.storage_node_id IS NOT NULL`, item)
	if err != nil {
		return b, err
	}
	b.moved, err = pgx.CollectRows(rows, pgx.RowToStructByPos[tooling.PartNode])
	for _, n := range b.moved {
		b.parts, b.nodes = append(b.parts, n.Part), append(b.nodes, n.Node)
	}
	return b, err
}
