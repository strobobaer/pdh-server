package inventory

import (
	"context"
	"errors"
	"math/big"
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

// ErrBMNoNodeRight: an einem tatsächlich belasteten Ort fehlt der Person das Recht.
var ErrBMNoNodeRight = errors.New("Für einen der betroffenen Lagerorte fehlt das Recht zum Buchen")

// BMNodeGuard prüft, ob die handelnde Person an einem Lagerort buchen darf.
type BMNodeGuard func(ctx context.Context, node string) (bool, error)

type bmGuardKey struct{}

// WithBMNodeGuard hängt die Rechteprüfung an den Kontext. Der Buchungskern ruft sie in der Transaktion für jeden
// gewählten Ort auf, nachdem die Orte samt Elternkette gesperrt sind: ein Ort, der zwischen Rechteprüfung der
// Anfrage und Buchung verschoben wurde, wird so nie belastet.
func WithBMNodeGuard(ctx context.Context, g BMNodeGuard) context.Context {
	return context.WithValue(ctx, bmGuardKey{}, g)
}

// bmGuardAllocs sperrt die Orte samt Elternkette (FOR SHARE: kein Verschieben bis zum Ende der Transaktion) und prüft
// dann Lage unter der Ausgabestelle und Recht.
func bmGuardAllocs(ctx context.Context, tx pgx.Tx, point string, al []bmAlloc) error {
	g, _ := ctx.Value(bmGuardKey{}).(BMNodeGuard)
	if g == nil {
		return nil
	}
	nodes := make([]string, 0, len(al))
	for _, a := range al {
		if a.Node != normID(point) {
			nodes = append(nodes, a.Node)
		}
	}
	sort.Strings(nodes)
	for _, n := range nodes {
		if _, err := tx.Exec(ctx, `WITH RECURSIVE up AS (
				SELECT id, parent_id, 0 AS d FROM storage_nodes WHERE id = $1::uuid
				UNION ALL
				SELECT p.id, p.parent_id, up.d + 1 FROM storage_nodes p JOIN up ON p.id = up.parent_id WHERE up.d < 50)
			SELECT 1 FROM storage_nodes WHERE id IN (SELECT id FROM up) ORDER BY id FOR SHARE`, n); err != nil {
			return err
		}
	}
	for _, n := range nodes {
		in, err := bmInSubtree(ctx, tx, point, n)
		if err != nil {
			return err
		}
		if !in {
			return ErrBMOutsidePoint
		}
		ok, err := g(ctx, n)
		if err != nil {
			return err
		}
		if !ok {
			return ErrBMNoNodeRight
		}
	}
	return nil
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
//	„in“ (Rückgabe, mit Person): nur an die Orte, an denen die Ausgabe gebucht wurde (älteste Ausgabe zuerst, je Ort
//	           höchstens deren offene Menge), und nur an aktive Orte, an denen die Person buchen darf; gibt es keinen
//	           solchen Ort, wird abgelehnt (nie stillschweigend das Hauptlager). „in“ ohne Person (Zugang): der Lagerort selbst
//
// Das Ergebnis ist nach Ort-Kennung sortiert (feste Sperrreihenfolge).
func bmPickNodes(ctx context.Context, tx pgx.Tx, p bmPick) ([]bmAlloc, error) {
	al, err := bmPickNodesRaw(ctx, tx, p)
	if err != nil {
		return nil, err
	}
	if err := bmGuardAllocs(ctx, tx, p.Point, al); err != nil {
		return nil, err
	}
	return al, nil
}

func bmPickNodesRaw(ctx context.Context, tx pgx.Tx, p bmPick) ([]bmAlloc, error) {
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
		return bmReturnNodes(ctx, tx, p, sub)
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

// ErrBMNoReturnNode: für eine Rückgabe gibt es keinen zulässigen Ursprungsort.
var ErrBMNoReturnNode = errors.New("Für diese Rückgabe gibt es keinen Lagerort, an den zurückgebucht werden darf (der Ort der Ausgabe ist gesperrt, nicht mehr aktiv oder fehlt Ihnen im Recht). Bitte beim Verantwortlichen der Ausgabestelle melden")

// bmReturnNodes verteilt eine Rückgabe auf die Orte der ursprünglichen Ausgaben (Person, Teil, Ausgabestelle und
// Verwendungsort wie bei der Rechnung der Gutschrift): die ältesten Ausgaben werden zuerst aufgezehrt (Zeit, dann
// Kennung), je Ort wird höchstens die dort noch offene Menge zurückgebucht. Orte ohne Buchungsrecht, ausgeschlossene
// und inaktive Orte zählen nicht. Reicht die Menge der zulässigen Orte nicht, scheitert die Rückgabe –
// außer die Person hat insgesamt weniger offen als zurückgegeben wird; das lehnt die Gutschriftsrechnung ab.
func bmReturnNodes(ctx context.Context, tx pgx.Tx, p bmPick, sub string) ([]bmAlloc, error) {
	rows, err := tx.Query(ctx, sub+` SELECT b.kind, b.qty::text, sm.storage_node_id::text, (sub.id IS NOT NULL) AS allowed
		FROM bm_issues b JOIN stock_movements sm ON sm.id = b.movement_id LEFT JOIN sub ON sub.id = sm.storage_node_id
		WHERE b.person_id = $3::uuid AND b.part_id = $2::uuid AND b.storage_node_id = $1::uuid
		  AND b.cost_center_id IS NOT DISTINCT FROM NULLIF($4, '')::uuid AND b.infrastructure_id IS NOT DISTINCT FROM NULLIF($5, '')::uuid
		ORDER BY b.created_at, b.id`, p.Point, p.Part, p.Person, normID(p.CostCenter), normID(p.Infra))
	if err != nil {
		return nil, err
	}
	type lot struct {
		node    string
		qty     *big.Rat
		allowed bool
	}
	var lots []lot
	returned, issued := new(big.Rat), new(big.Rat)
	for rows.Next() {
		var kind, qs, node string
		var allowed bool
		if err := rows.Scan(&kind, &qs, &node, &allowed); err != nil {
			rows.Close()
			return nil, err
		}
		q, ok := new(big.Rat).SetString(qs)
		if !ok {
			rows.Close()
			return nil, errors.New("ungültige Menge in der Ausgabe")
		}
		q = normQtyRat(q)
		if kind == "issue" {
			lots = append(lots, lot{node, q, allowed})
			issued.Add(issued, q)
		} else {
			returned.Add(returned, q)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	need := normQtyRat(new(big.Rat).SetFloat64(p.Qty))
	if new(big.Rat).Sub(issued, returned).Cmp(need) < 0 {
		// mehr zurück als offen: die Rechnung der Gutschrift meldet es mit dem klaren Text
		return []bmAlloc{{p.Point, p.Qty}}, nil
	}
	guard, _ := ctx.Value(bmGuardKey{}).(BMNodeGuard)
	skip := returned // frühere Rückgaben zehren die ältesten Ausgaben auf
	per := map[string]*big.Rat{}
	var order []string
	for _, l := range lots {
		q := new(big.Rat).Set(l.qty)
		if skip.Sign() > 0 {
			d := ratMin(skip, q)
			skip = new(big.Rat).Sub(skip, d)
			q = new(big.Rat).Sub(q, d)
		}
		if q.Sign() <= 0 || need.Sign() <= 0 || !l.allowed {
			continue
		}
		if guard != nil && l.node != normID(p.Point) {
			ok, err := guard(ctx, l.node)
			if err != nil {
				return nil, err
			}
			if !ok {
				continue
			}
		}
		d := ratMin(need, q)
		need = new(big.Rat).Sub(need, d)
		if per[l.node] == nil {
			per[l.node] = new(big.Rat)
			order = append(order, l.node)
		}
		per[l.node].Add(per[l.node], d)
	}
	if need.Sign() > 0 {
		return nil, ErrBMNoReturnNode
	}
	sort.Strings(order)
	out := make([]bmAlloc, 0, len(order))
	for _, n := range order {
		f, _ := per[n].Float64()
		out = append(out, bmAlloc{n, roundQty(f)})
	}
	return out, nil
}