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
func (s toolingPartStock) Whole() bool  { return tooling.Pieces(s.Unit) }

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

// toolingPartsAt: Kleinteile an einem Lagerort samt Unterplätzen.
func (h *Handler) toolingPartsAt(r *http.Request, places toolingPlaces, node string) ([]toolingPartPlace, error) {
	rows, err := h.db.Query(r.Context(), `WITH RECURSIVE t AS (SELECT $1::uuid AS id UNION SELECT n.id FROM storage_nodes n JOIN t ON n.parent_id = t.id)
		SELECT s.id::text, s.part_number || ' · ' || s.name, s.unit, b.storage_node_id::text, COALESCE(x.role, ''), b.qty::float8
		FROM tooling_parts p JOIN spare_parts s ON s.id = p.part_id JOIN spare_part_stock b ON b.part_id = s.id AND b.qty <> 0
		LEFT JOIN tooling_node_roles x ON x.storage_node_id = b.storage_node_id WHERE b.storage_node_id IN (SELECT id FROM t) ORDER BY lower(s.name), s.part_number, b.storage_node_id`, node)
	if err != nil {
		return nil, err
	}
	var out []toolingPartPlace
	var p toolingPartPlace
	var unit string
	_, err = pgx.ForEachRow(rows, []any{&p.Part, &p.Name, &unit, &p.Node, &p.Role, &p.Qty}, func() error {
		if places.parts[p.Part] {
			p.Path, p.Text = stockNodePath(places.lang, p.Node, places.storagePath, places.storageHidden), toolingQty(p.Qty, unit)
			out = append(out, p)
		}
		return nil
	})
	return out, err
}

// toolingPartCard: Karte „Werkzeugarchiv“ am Ersatzteil.
type toolingPartCard struct {
	Row     *toolingPartRow // nil = gehört (noch) nicht dazu
	Part    string
	Changes int
	Items   []toolingItem // daraus entstandene Einzelwerkzeuge
	CanAdd  bool
}

// toolingPartCardFor: nil = nichts zu zeigen. Gezählt werden dieselben Wechsel wie auf der Seite des Kleinteils.
func (h *Handler) toolingPartCardFor(r *http.Request, id string) *toolingPartCard {
	if !h.hasPerm(r, permToolingView) {
		return nil
	}
	c := &toolingPartCard{Part: id, CanAdd: h.toolingPartCan(r, permToolingEdit, id)}
	list, err := h.toolingPartRows(r.Context(), map[string]bool{id: true}, "")
	if err == nil && len(list) > 0 {
		c.Row = &list[0]
		err = h.db.QueryRow(r.Context(), `SELECT COUNT(*) FROM tooling_uses WHERE part_id = $1::uuid AND voided_at IS NULL AND parent_use_id IS NULL AND ended_at IS NOT NULL`, id).Scan(&c.Changes)
	}
	if err == nil {
		var sight stockScope
		if sight, err = h.toolingSight(r); err == nil {
			c.Items, err = h.toolingItems(r.Context(), sight, `i.part_id = $2::uuid`, id)
		}
	}
	if err != nil {
		componentLog("werkzeuge").Error().Err(err).Msg("karte am ersatzteil laden")
		return nil
	}
	if c.Row == nil && len(c.Items) == 0 && !c.CanAdd {
		return nil
	}
	return c
}

// ── „Aus dem Lager übernehmen“ ──

// toolingTake: das Ersatzteil, aus dem ein neues Werkzeug entsteht.
type toolingTake struct {
	ID, Label string
	From      []toolingPartPlace // Lagerorte mit scharfem Bestand, an denen die Person buchen darf
}

// toolingTakeFor: Teil und Lagerorte; nil = unbekannt oder nicht sichtbar. fill bekommt die Angaben des Teils als Vorschlag.
func (h *Handler) toolingTakeFor(r *http.Request, places toolingPlaces, id string, fill func(k, v string)) (*toolingTake, error) {
	if !bareUUIDRe.MatchString(id) || !h.canSeePart(r, id) {
		return nil, nil
	}
	t := &toolingTake{ID: id}
	var number, name, unit, maker, model, kind string
	var price float64
	err := h.db.QueryRow(r.Context(), `SELECT s.part_number, s.name, s.unit, COALESCE(s.manufacturer_id::text, ''), COALESCE(NULLIF(s.manufacturer_part, ''), s.part_number), COALESCE(s.price, 0)::float8,
			COALESCE((SELECT p.kind_id::text FROM tooling_parts p JOIN tooling_kinds k ON k.id = p.kind_id AND k.tracking <> 'quantity' WHERE p.part_id = s.id), '')
		FROM spare_parts s WHERE s.id = $1::uuid`, id).Scan(&number, &name, &unit, &maker, &model, &price, &kind)
	if err != nil {
		return nil, err
	}
	t.Label = number + " · " + name
	if fill != nil {
		for k, v := range map[string]string{"name": name, "manufacturer_id": maker, "model_text": model, "kind_id": kind} {
			if v != "" {
				fill(k, v)
			}
		}
		if price > 0 {
			fill("price", toolingNum(&price))
		}
	}
	all, err := h.toolingPartPlaces(r, places, toolingPartRow{ID: id, Unit: unit})
	for _, p := range all {
		if p.Role == tooling.RoleSharp && p.Qty >= 1 && h.bookAllowedAt(r, permStockBook, id, p.Node) {
			t.From = append(t.From, p)
		}
	}
	if fill != nil && len(t.From) == 1 {
		fill("aus_lager", t.From[0].Node)
		fill("storage_node_id", t.From[0].Node)
	}
	return t, err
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
