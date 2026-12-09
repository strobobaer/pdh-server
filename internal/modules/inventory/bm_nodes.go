package inventory

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

// Betriebsmittelausgabe: Ausgabestelle = Lagerort (Typ „lagerort“), Bestand = Lagerort samt allen Unterorten
// (Regal, Fach, Platz). Die Ausgabestelle bleibt der Schlüssel für offene Mengen, Ausgaben und Reservierungen;
// gebucht wird am Unterort, an dem das Teil liegt (BMItem.BookNodeID, sonst automatisch).

// ErrBMNotLocation: der Ort ist kein Lagerort.
var ErrBMNotLocation = errors.New("Eine Ausgabestelle muss ein Lagerort sein (kein Regal, Fach oder Platz)")

// ErrBMOutsidePoint: der gewählte Lagerort liegt nicht unter der Ausgabestelle.
var ErrBMOutsidePoint = errors.New("Der Lagerort gehört nicht zu dieser Ausgabestelle")

const bmSubtreeSQL = `WITH RECURSIVE sub AS (
		SELECT id, 0 AS d FROM storage_nodes WHERE id = $1::uuid
		UNION ALL
		SELECT c.id, sub.d + 1 FROM storage_nodes c JOIN sub ON c.parent_id = sub.id WHERE c.active AND sub.d < 50)`

// bmInSubtree: liegt node unter (oder gleich) point?
func bmInSubtree(ctx context.Context, tx pgx.Tx, point, node string) (bool, error) {
	var ok bool
	err := tx.QueryRow(ctx, bmSubtreeSQL+` SELECT EXISTS (SELECT 1 FROM sub WHERE id = $2::uuid)`, point, node).Scan(&ok)
	return ok, err
}

// bmPickNode wählt den Lagerort für eine Buchung unter der Ausgabestelle point.
//
//	requested  gewünschter Ort ("" = automatisch); muss unter point liegen
//	mode       "out" (Ausgabe, Reservierung, Abgang): Ort mit dem meisten Bestand (reicht einer für qty, der größte davon);
//	           "in" (Rückgabe, Zugang): Ort der letzten Ausgabe dieses Teils an die Person (person ≠ ""), sonst point selbst
func bmPickNode(ctx context.Context, tx pgx.Tx, mode, point, partID, person, requested string, qty float64) (string, error) {
	requested = normID(requested)
	if requested != "" {
		ok, err := bmInSubtree(ctx, tx, point, requested)
		if err != nil {
			return "", err
		}
		if !ok {
			return "", ErrBMOutsidePoint
		}
		return requested, nil
	}
	if mode == "out" {
		var node string
		err := tx.QueryRow(ctx, bmSubtreeSQL+` SELECT s.storage_node_id::text FROM spare_part_stock s JOIN sub ON sub.id = s.storage_node_id
			WHERE s.part_id = $2::uuid AND s.qty > 0
			ORDER BY (s.qty >= $3::numeric) DESC, s.qty DESC, sub.d, s.storage_node_id LIMIT 1`, point, partID, qty).Scan(&node)
		if errors.Is(err, pgx.ErrNoRows) {
			return point, nil
		}
		return node, err
	}
	if person != "" {
		var node string
		err := tx.QueryRow(ctx, bmSubtreeSQL+` SELECT sm.storage_node_id::text FROM bm_issues b
			JOIN stock_movements sm ON sm.id = b.movement_id JOIN sub ON sub.id = sm.storage_node_id
			WHERE b.person_id = $3::uuid AND b.part_id = $2::uuid AND b.kind = 'issue'
			ORDER BY b.created_at DESC LIMIT 1`, point, partID, person).Scan(&node)
		if err == nil {
			return node, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return "", err
		}
	}
	return point, nil
}

// BMBookNodes: Orte unter einer Ausgabestelle, an denen das Teil Bestand hat (Menge je Ort, größter Bestand zuerst).
type BMPlace struct {
	NodeID string
	Qty    float64
}

// BMPlaces liefert die Orte unter der Ausgabestelle mit Bestand des Teils (für die Auswahl im Korb).
func (s *Service) BMPlaces(ctx context.Context, point, partID string) ([]BMPlace, error) {
	rows, err := s.repo.db.Query(ctx, bmSubtreeSQL+` SELECT s.storage_node_id::text, s.qty::float8 FROM spare_part_stock s JOIN sub ON sub.id = s.storage_node_id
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
