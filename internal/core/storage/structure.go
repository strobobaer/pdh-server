package storage

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"pdh/internal/core/stockscope"
)

// Struktur des Lagerbaums ändern (Lagerverwaltung → Bearbeiten): Art eines
// Knotens (Lagerort, Regal, Fach, Platz) und seine Lage im Baum (verschieben
// samt Unterknoten) – und Knoten löschen.
//
// Regeln: Lagerorte stehen ganz oben (ohne übergeordneten Knoten), alle anderen
// liegen unter einem Knoten höherer Ebene; Unterknoten müssen tiefer liegen als
// ihr Knoten (Lagerort → Regal → Fach → Platz, Ebenen dürfen übersprungen werden).

// checkStructure prüft, ob n die Art t bekommen und unter parent (nil = oben)
// liegen darf. n muss mit Children geladen sein. sees: sieht die Person diesen Knoten? Andere stehen in der
// Meldung ohne Namen da.
func checkStructure(n *Node, t NodeType, parent *Node, sees func(*Node) bool) error {
	label := func(x *Node) string {
		if sees(x) {
			return fmt.Sprintf("%s „%s“", typeLabel(x.Type), x.Name)
		}
		return typeLabel(x.Type) + " einer anderen Abteilung"
	}
	if _, ok := validType(string(t)); !ok {
		return fmt.Errorf("unbekannte Art „%s“", t)
	}
	if parent == nil {
		if t != TypeLagerort {
			return fmt.Errorf("ganz oben stehen nur Lagerorte – für %s bitte festlegen, worin er liegt", typeLabel(t))
		}
	} else {
		if t == TypeLagerort {
			return errors.New("ein Lagerort steht ganz oben und liegt in keinem anderen Knoten")
		}
		if isInSubtree(n, parent.ID) {
			return errors.New("ein Knoten kann nicht in sich selbst oder einen seiner Unterknoten verschoben werden")
		}
		if typeDepth[t] <= typeDepth[parent.Type] {
			return fmt.Errorf("%s kann nicht in %s liegen", typeLabel(t), label(parent))
		}
	}
	for _, c := range n.Children {
		if typeDepth[c.Type] <= typeDepth[t] {
			return fmt.Errorf("„%s“ enthält %s – %s kann keine %s enthalten; zuerst die Unterknoten ändern",
				n.Name, label(c), typeLabel(t), typeLabel(c.Type))
		}
	}
	return nil
}

// StructureInput: alle Felder des Formulars „Bearbeiten“.
type StructureInput struct {
	Name, Description, Location, Capacity string
	Type                                  NodeType
	ParentID                              *string // nil = ganz oben (Lagerort)
	// DepartmentID: eigene Abteilung des Knotens (Migration 241). nil = unverändert lassen
	// (Verschieben im Baum), "" = keine eigene (erbt vom Elternknoten), sonst die Abteilung.
	// Die Rechte dazu prüft der Aufrufer (web: storageDeptChangeOK).
	DepartmentID *string
	// Sight: was die Person im Lager sieht – Meldungen nennen nur diese Orte beim Namen (Nullwert: keinen).
	Sight stockscope.Sight
}

// ErrNodeGone, ErrTargetGone: den Knoten bzw. das Ziel gibt es nicht (mehr).
var (
	ErrNodeGone   = errors.New("Knoten nicht gefunden")
	ErrTargetGone = errors.New("Ziel nicht gefunden")
)

// ChangeStructure speichert Name, Angaben, Art und Lage eines Knotens. Fehlt der Knoten oder das Ziel:
// ErrNodeGone, ErrTargetGone.
func (s *Service) ChangeStructure(ctx context.Context, id string, in StructureInput) error {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return errors.New("Name fehlt")
	}
	tree, err := s.GetTree(ctx)
	if err != nil {
		return err
	}
	n := findNode(tree, id)
	if n == nil {
		return ErrNodeGone
	}
	var parent *Node
	siblings := tree
	if in.ParentID != nil {
		if parent = findNode(tree, *in.ParentID); parent == nil {
			return ErrTargetGone
		}
		siblings = parent.Children
	}
	sees := func(x *Node) bool { // nicht lesbar heißt nicht sichtbar
		ok, err := stockscope.NodeVisible(ctx, s.repo.db, in.Sight, x.ID)
		return err == nil && ok
	}
	if err := checkStructure(n, in.Type, parent, sees); err != nil {
		return err
	}
	if err := siblingClash(siblings, id, in.Name, parent == nil); err != nil {
		return err
	}
	if in.Type != TypeLagerort {
		in.Location = ""
	}
	setDept, dept := in.DepartmentID != nil, ""
	if setDept {
		dept = strings.TrimSpace(*in.DepartmentID)
	}
	// eine Anweisung: Lage und Abteilung ändern sich gemeinsam oder gar nicht
	_, err = s.repo.db.Exec(ctx, `UPDATE storage_nodes SET name = $2, description = $3, location = $4, capacity = $5,
			type = $6, parent_id = $7::uuid,
			department_id = CASE WHEN $8::boolean THEN NULLIF($9::text, '')::uuid ELSE department_id END,
			updated_at = NOW() WHERE id = $1::uuid AND active`,
		id, in.Name, in.Description, in.Location, in.Capacity, in.Type, in.ParentID, setDept, dept)
	return err
}

// siblingClash: gibt es neben dem Knoten schon einen gleichnamigen? Die Meldung nennt nur den
// eingegebenen Namen – weder den Elternknoten noch den Nachbarn, die einer anderen Abteilung
// gehören können (Schlussprüfung 0.82.100).
func siblingClash(siblings []*Node, id, name string, top bool) error {
	for _, sib := range siblings {
		if sib.ID != id && strings.EqualFold(strings.TrimSpace(sib.Name), name) {
			if top {
				return fmt.Errorf("Ganz oben gibt es schon einen Lagerort „%s“", name)
			}
			return fmt.Errorf("An dieser Stelle gibt es schon einen Knoten „%s“", name)
		}
	}
	return nil
}

// StockItem: Bestand, der das Löschen verhindert. Part ist leer, wenn die Person das Teil nicht sehen
// darf, Node, wenn sie den Ort nicht sehen darf.
type StockItem struct{ Part, Qty, Node, NodeID string }

// DeleteResult: endgültig gelöscht oder nur ausgeblendet (Buchungen verweisen darauf).
type DeleteResult struct {
	Name    string
	Nodes   int
	Deleted bool
}

// DeleteNode löscht einen Knoten samt Unterknoten – nur ohne Bestand. Verweisen
// Buchungen (Lagerbewegungen, Materialverbrauch, Inventur) darauf, wird er
// stattdessen ausgeblendet, damit die Historie erhalten bleibt. Läuft an einem der
// Orte eine Inventur, geschieht nichts (*StocktakeOpenError). sight: was die Person im Lager sieht –
// den Bestand an fremden Orten und fremde Teile nennt die Liste nur neutral (StockItem).
func (s *Service) DeleteNode(ctx context.Context, id string, sight stockscope.Sight) (DeleteResult, []StockItem, error) {
	var res DeleteResult
	if err := s.repo.db.QueryRow(ctx, nodeSubtree+` SELECT (SELECT name FROM storage_nodes WHERE id = $1::uuid), COUNT(*) FROM sub`, id).
		Scan(&res.Name, &res.Nodes); err != nil {
		return res, nil, errors.New("Knoten nicht gefunden")
	}
	rows, err := s.repo.db.Query(ctx, nodeSubtree+`, `+stockscope.PartDeptCTE+`
		SELECT part, qty, node, node_id FROM (SELECT CASE WHEN `+stockscope.PartVisibleSQL("p", 2)+` THEN COALESCE(NULLIF(p.part_number, ''), p.name) ELSE '' END AS part,
			trim(trailing '.' FROM to_char(st.qty, 'FM999999990.###')) AS qty,
			CASE WHEN `+stockscope.NodeVisibleSQL("n", 2)+` THEN n.name ELSE '' END AS node, n.id::text AS node_id
		FROM spare_part_stock st JOIN sub ON sub.id = st.storage_node_id
		JOIN spare_parts p ON p.id = st.part_id JOIN storage_nodes n ON n.id = st.storage_node_id
		WHERE st.qty <> 0) x ORDER BY node = '', part = '', node, node_id, part, qty LIMIT 1000`, id, sight.Arg())
	if err != nil {
		return res, nil, err
	}
	defer rows.Close()
	var stock []StockItem
	for rows.Next() {
		var it StockItem
		if err := rows.Scan(&it.Part, &it.Qty, &it.Node, &it.NodeID); err != nil {
			return res, nil, err
		}
		stock = append(stock, it)
	}
	if err := rows.Err(); err != nil {
		return res, nil, err
	}
	rows.Close()
	if len(stock) > 0 {
		return res, stock, errors.New("noch Bestand")
	}
	err = pgx.BeginFunc(ctx, s.repo.db, func(tx pgx.Tx) error {
		if err := GuardStocktake(ctx, tx, id); err != nil {
			return err
		}
		err := pgx.BeginFunc(ctx, tx, func(sp pgx.Tx) error { // Sicherungspunkt: danach geht es in tx weiter
			_, err := sp.Exec(ctx, `DELETE FROM storage_nodes WHERE id = $1::uuid`, id) // Unterknoten und leere Bestandszeilen per CASCADE
			return err
		})
		var pg *pgconn.PgError
		if errors.As(err, &pg) && (pg.Code == "23503" || pg.Code == "23001") { // Buchungen verweisen darauf → ausblenden
			return hideSubtree(ctx, tx, id)
		}
		res.Deleted = err == nil
		return err
	})
	if err != nil {
		res.Deleted = false
	}
	return res, nil, err
}
