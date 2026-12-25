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
		ok, err := bmChainAllowed(ctx, tx, point, n)
		if err != nil {
			return err
		}
		if !ok {
			return ErrBMNoNodeRight
		}
	}
	return nil
}

// bmChainAllowed: darf die Person an dem Ort und an jedem Ort der Kette bis unter die Ausgabestelle buchen? Ein erlaubtes
// Fach unter einem (nach der Vorprüfung verschobenen) gesperrten Regal ist nicht erlaubt. Liegt der Ort nicht unter der
// Ausgabestelle, ist er nicht erlaubt. Ohne Prüfung im Kontext: erlaubt. Ein Fehler der Prüfung ist ein Fehler (nie „erlaubt“).
func bmChainAllowed(ctx context.Context, tx pgx.Tx, point, node string) (bool, error) {
	g, _ := ctx.Value(bmGuardKey{}).(BMNodeGuard)
	if g == nil {
		return true, nil
	}
	point, node = normID(point), normID(node)
	rows, err := tx.Query(ctx, `WITH RECURSIVE up AS (
			SELECT id, parent_id, 0 AS d FROM storage_nodes WHERE id = $1::uuid
			UNION ALL
			SELECT p.id, p.parent_id, up.d + 1 FROM storage_nodes p JOIN up ON p.id = up.parent_id WHERE up.d < 50 AND up.id <> $2::uuid)
		SELECT id::text FROM up ORDER BY d`, node, point)
	if err != nil {
		return false, err
	}
	var chain []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return false, err
		}
		chain = append(chain, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return false, err
	}
	for _, id := range chain {
		if id == point {
			return true, nil
		}
		ok, err := g(ctx, id)
		if err != nil || !ok {
			return false, err
		}
	}
	return false, nil // die Kette endet, ohne die Ausgabestelle zu erreichen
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
		if p.Mode == "in" && p.Person != "" { // Rückgabe: nur an einen Ort der Liste, mit höchstens dessen offener Menge
			return bmReturnNodes(ctx, tx, p, BMSubtree(ctx))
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

// ErrBMNoReturnNode: für eine Rückgabe gibt es keinen zulässigen Ursprungsort (oder nicht genug offene Menge an den
// zulässigen Orten).
var ErrBMNoReturnNode = errors.New("Diese Rückgabe lässt sich nicht an die Orte der Ausgabe buchen (der Ort ist gesperrt, nicht mehr aktiv, fehlt Ihnen im Recht oder dort wurde nicht so viel ausgegeben). Es wird nie ins Hauptlager oder an einen anderen Ort gebucht – bitte beim Verantwortlichen der Ausgabestelle melden")

// bmReturnNodes verteilt eine Rückgabe auf die Orte der ursprünglichen Ausgaben (Person, Teil, Ausgabestelle und
// Verwendungsort wie bei der Rechnung der Gutschrift). Offene Menge je Ort = dort ausgegeben − dort zurückgegeben; an
// einen Ort geht höchstens seine offene Menge, nie die Menge eines anderen Ortes. Zulässig sind nur aktive Orte unter der
// Ausgabestelle, an denen die Person (samt Elternkette) buchen darf; die Reihenfolge ist die der ersten Ausgabe je Ort
// (Zeit, dann Kennung). Ist p.Requested gesetzt, muss dieser Ort in der Liste stehen und genug offen haben. Bleibt Menge
// übrig, die nur an unzulässigen Orten offen ist, wird abgelehnt. Hat die Person insgesamt weniger offen, als
// zurückgegeben wird, meldet das die Gutschriftsrechnung (hier: Buchung am Lagerort, die dort abgelehnt wird).
func bmReturnNodes(ctx context.Context, tx pgx.Tx, p bmPick, sub string) ([]bmAlloc, error) {
	rows, err := tx.Query(ctx, sub+` SELECT b.kind, b.qty::text, sm.storage_node_id::text, (sub.id IS NOT NULL) AS allowed
		FROM bm_issues_valid b JOIN bm_issues x ON x.id = b.id JOIN stock_movements sm ON sm.id = COALESCE(b.movement_id, x.loss_of)
		LEFT JOIN sub ON sub.id = sm.storage_node_id
		WHERE b.person_id = $3::uuid AND b.part_id = $2::uuid AND b.storage_node_id = $1::uuid
		  AND b.cost_center_id IS NOT DISTINCT FROM NULLIF($4, '')::uuid AND b.infrastructure_id IS NOT DISTINCT FROM NULLIF($5, '')::uuid
		ORDER BY b.created_at, b.id`, p.Point, p.Part, p.Person, normID(p.CostCenter), normID(p.Infra))
	if err != nil {
		return nil, err
	}
	type place struct {
		node    string
		open    *big.Rat
		allowed bool
		first   int // Zeile der ersten Ausgabe (−1: nie ausgegeben)
		any     int // Zeile der ersten Bewegung
	}
	byNode := map[string]*place{}
	var all []*place // alle Orte mit Bewegungen
	total := new(big.Rat)
	for idx := 0; rows.Next(); idx++ {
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
		pl := byNode[node]
		if pl == nil {
			pl = &place{node: node, open: new(big.Rat), allowed: allowed, first: -1, any: idx}
			byNode[node] = pl
			all = append(all, pl)
		}
		if kind == "issue" {
			if pl.first < 0 {
				pl.first = idx
			}
			pl.open.Add(pl.open, q)
			total.Add(total, q)
		} else {
			pl.open.Sub(pl.open, q)
			total.Sub(total, q)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	need := normQtyRat(new(big.Rat).SetFloat64(p.Qty))
	if total.Cmp(need) < 0 {
		// mehr zurück als offen: die Rechnung der Gutschrift meldet es mit dem klaren Text
		if p.Requested != "" {
			return []bmAlloc{{p.Requested, p.Qty}}, nil
		}
		return []bmAlloc{{p.Point, p.Qty}}, nil
	}
	// zulässige Orte mit offener Menge (Elternkette gegen die Rechte prüfen)
	// Reihenfolge: erste Ausgabe je Ort, Orte ohne Ausgabe (nur Rückgaben davor, später ausgegeben ist eine Ausgabe)
	// nach ihrer ersten Bewegung; die Zeilen sind nach Zeit und Kennung sortiert, die Reihenfolge ist also eindeutig
	sort.SliceStable(all, func(i, j int) bool {
		a, b := all[i], all[j]
		if (a.first >= 0) != (b.first >= 0) {
			return a.first >= 0
		}
		if a.first >= 0 {
			return a.first < b.first
		}
		return a.any < b.any
	})
	var cand []*place
	for _, pl := range all {
		if !pl.allowed || pl.open.Sign() <= 0 {
			continue
		}
		ok, err := bmChainAllowed(ctx, tx, p.Point, pl.node)
		if err != nil {
			return nil, err
		}
		if ok {
			cand = append(cand, pl)
		}
	}
	if p.Requested != "" {
		for _, pl := range cand {
			if pl.node == p.Requested && pl.open.Cmp(need) >= 0 {
				return []bmAlloc{{p.Requested, p.Qty}}, nil
			}
		}
		return nil, ErrBMNoReturnNode
	}
	per := map[string]*big.Rat{}
	var nodes []string
	for _, pl := range cand {
		if need.Sign() <= 0 {
			break
		}
		d := ratMin(need, pl.open)
		need = new(big.Rat).Sub(need, d)
		per[pl.node] = d
		nodes = append(nodes, pl.node)
	}
	if need.Sign() > 0 {
		return nil, ErrBMNoReturnNode
	}
	sort.Strings(nodes)
	out := make([]bmAlloc, 0, len(nodes))
	for _, n := range nodes {
		f, _ := per[n].Float64()
		out = append(out, bmAlloc{n, roundQty(f)})
	}
	return out, nil
}
