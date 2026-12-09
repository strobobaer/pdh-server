package inventory

import (
	"context"
	"errors"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Betriebsmittelausgabe: Ausgabestelle = Lagerort (Typ „lagerort“), Bestand = Lagerort samt allen Unterorten
// (Regal, Fach, Platz). Die Ausgabestelle bleibt der Schlüssel für offene Mengen, Ausgaben und Reservierungen;
// gebucht wird am Unterort, an dem das Teil liegt (BMItem.BookNodeID, sonst automatisch, auch auf mehrere Orte
// verteilt). Unterorte, an denen die handelnde Person nicht buchen darf, zählen nicht (WithBMExcluded).

// ErrBMNotLocation: der Ort ist kein Lagerort.
var ErrBMNotLocation = errors.New("Eine Ausgabestelle muss ein Lagerort sein (kein Regal, Fach oder Platz)")

// ErrBMOutsidePoint: der gewählte Lagerort liegt nicht unter der Ausgabestelle (oder ist der Person nicht freigegeben).
var ErrBMOutsidePoint = errors.New("Der Lagerort gehört nicht zu dieser Ausgabestelle")

type bmExclKey struct{}

// WithBMExcluded merkt Unterorte (samt ihrem ganzen Zweig), an denen die Person kein Buchungsrecht hat; sie zählen
// weder im Bestand noch bei der Ortswahl und nehmen keine Buchung an.
func WithBMExcluded(ctx context.Context, ids []string) context.Context {
	var ok []string
	for _, id := range ids {
		if id = normID(id); len(id) == 36 {
			good := true
			for _, c := range id {
				if !(c == '-' || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
					good = false
				}
			}
			if good {
				ok = append(ok, id)
			}
		}
	}
	if len(ok) == 0 {
		return ctx
	}
	sort.Strings(ok)
	return context.WithValue(ctx, bmExclKey{}, ok)
}

// BMSubtree: SQL-Anfang „WITH RECURSIVE sub“ mit dem Lagerort ($1) samt aller aktiven, nicht ausgeschlossenen
// Unterorte (id, Tiefe d).
func BMSubtree(ctx context.Context) string {
	excl := ""
	if ids, _ := ctx.Value(bmExclKey{}).([]string); len(ids) > 0 {
		excl = ` AND c.id <> ALL('{` + strings.Join(ids, ",") + `}'::uuid[])`
	}
	return `WITH RECURSIVE sub AS (
		SELECT id, 0 AS d FROM storage_nodes WHERE id = $1::uuid
		UNION ALL
		SELECT c.id, sub.d + 1 FROM storage_nodes c JOIN sub ON c.parent_id = sub.id WHERE c.active AND sub.d < 50` + excl + `)`
}

// bmInSubtree: liegt node unter (oder gleich) point?
func bmInSubtree(ctx context.Context, tx pgx.Tx, point, node string) (bool, error) {
	var ok bool
	err := tx.QueryRow(ctx, BMSubtree(ctx)+` SELECT EXISTS (SELECT 1 FROM sub WHERE id = $2::uuid)`, point, node).Scan(&ok)
	return ok, err
}

// bmPick: Anfrage an bmPickNodes.
type bmPick struct {
	Mode       string // „out“ (Ausgabe, Reservierung, Abgang) oder „in“ (Rückgabe, Zugang)
	Point      string // Ausgabestelle
	Part       string
	Person     string // Rückgabe: wer zurückgibt
	Requested  string // ausdrücklich gewählter Ort („“ = automatisch); muss unter Point liegen
	Prefer     string // Ort, an dem zuerst gebucht wird, wenn er reicht (Abholung: Ort der Reservierung)
	CostCenter string // Rückgabe: Verwendungsort der Position
	Infra      string
	Qty        float64
}

// bmAlloc: ein Teil der Menge an einem Ort.
type bmAlloc struct {
	Node string
	Qty  float64
}

// bmPickNodes wählt die Orte unter der Ausgabestelle für eine Buchung.
//
//	ausdrücklich gewählt: genau dieser Ort (die Menge muss dort reichen, das prüft die Buchung)
//	„out“ automatisch: ein Ort, an dem die Menge reicht (zuerst Prefer, sonst der mit dem meisten Bestand); reicht kein
//	           einzelner Ort, wird auf mehrere Orte verteilt (größter Bestand zuerst); reicht die Summe nicht,
//	           wird der größte Ort genommen und die Buchung meldet den Mangel
//	„in“ automatisch: Ort der letzten Ausgabe dieses Teils an die Person an dieser Stelle (passend zu Verwendungsort),
//	           sonst der Lagerort selbst
//
// Das Ergebnis ist nach Ort-Kennung sortiert (feste Sperrreihenfolge).
func bmPickNodes(ctx context.Context, tx pgx.Tx, p bmPick) ([]bmAlloc, error) {
	p.Requested = normID(p.Requested)
	if p.Requested != "" {
		ok, err := bmInSubtree(ctx, tx, p.Point, p.Requested)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, ErrBMOutsidePoint
		}
		return []bmAlloc{{p.Requested, p.Qty}}, nil
	}
	sub := BMSubtree(ctx)
	if p.Mode == "out" {
		rows, err := tx.Query(ctx, sub+` SELECT s.storage_node_id::text, s.qty::float8 FROM spare_part_stock s JOIN sub ON sub.id = s.storage_node_id
			WHERE s.part_id = $2::uuid AND s.qty > 0 ORDER BY s.qty DESC, sub.d, s.storage_node_id`, p.Point, p.Part)
		if err != nil {
			return nil, err
		}
		var cand []bmAlloc
		for rows.Next() {
			var a bmAlloc
			if err := rows.Scan(&a.Node, &a.Qty); err != nil {
				rows.Close()
				return nil, err
			}
			cand = append(cand, a)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
		if len(cand) == 0 {
			return []bmAlloc{{p.Point, p.Qty}}, nil
		}
		prefer := normID(p.Prefer)
		if prefer != "" { // der Ort der Reservierung zuerst
			sort.SliceStable(cand, func(i, j int) bool { return cand[i].Node == prefer && cand[j].Node != prefer })
		}
		// reicht ein einzelner Ort? Prefer zuerst, sonst der größte
		for _, c := range cand {
			if c.Qty >= p.Qty && (prefer == "" || c.Node == prefer) {
				return []bmAlloc{{c.Node, p.Qty}}, nil
			}
		}
		sort.SliceStable(cand, func(i, j int) bool { return cand[i].Qty > cand[j].Qty })
		if cand[0].Qty >= p.Qty {
			return []bmAlloc{{cand[0].Node, p.Qty}}, nil
		}
		if prefer != "" {
			sort.SliceStable(cand, func(i, j int) bool { return cand[i].Node == prefer && cand[j].Node != prefer })
		}
		// auf mehrere Orte verteilen
		var out []bmAlloc
		rest := p.Qty
		for _, c := range cand {
			if rest <= 0 {
				break
			}
			take := c.Qty
			if take > rest {
				take = rest
			}
			out = append(out, bmAlloc{c.Node, roundQty(take)})
			rest = roundQty(rest - take)
		}
		if rest > 0 { // Summe reicht nicht: die Buchung am größten Ort meldet den Mangel
			return []bmAlloc{{cand[0].Node, p.Qty}}, nil
		}
		sort.Slice(out, func(i, j int) bool { return out[i].Node < out[j].Node })
		return out, nil
	}
	if p.Person != "" {
		var node string
		err := tx.QueryRow(ctx, sub+` SELECT sm.storage_node_id::text FROM bm_issues b
			JOIN stock_movements sm ON sm.id = b.movement_id JOIN sub ON sub.id = sm.storage_node_id
			WHERE b.person_id = $3::uuid AND b.part_id = $2::uuid AND b.kind = 'issue' AND b.storage_node_id = $1::uuid
			ORDER BY (COALESCE(b.cost_center_id::text, '') = $4 AND COALESCE(b.infrastructure_id::text, '') = $5) DESC, b.created_at DESC LIMIT 1`,
			p.Point, p.Part, p.Person, normID(p.CostCenter), normID(p.Infra)).Scan(&node)
		if err == nil {
			return []bmAlloc{{node, p.Qty}}, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
	}
	return []bmAlloc{{p.Point, p.Qty}}, nil
}

// BMPlace: Ort unter einer Ausgabestelle mit dem Bestand eines Teils.
type BMPlace struct {
	NodeID string
	Qty    float64
}

// BMPlaces liefert die Orte unter der Ausgabestelle mit Bestand des Teils (für die Auswahl im Korb).
func (s *Service) BMPlaces(ctx context.Context, point, partID string) ([]BMPlace, error) {
	rows, err := s.repo.db.Query(ctx, BMSubtree(ctx)+` SELECT s.storage_node_id::text, s.qty::float8 FROM spare_part_stock s JOIN sub ON sub.id = s.storage_node_id
		WHERE s.part_id = $2::uuid AND s.qty > 0 ORDER BY s.qty DESC, sub.d, s.storage_node_id`, normID(point), normID(partID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BMPlace
	for rows.Next() {
		var p BMPlace
		if err := rows.Scan(&p.NodeID, &p.Qty); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
