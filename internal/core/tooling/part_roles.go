package tooling

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Lagerorte für Kleinteile einrichten. Gesperrt wird wie beim Buchen: Inventursperre, Lagerorte, dann die Aufgabe. Eine Buchung hält ihre
// Lagerorte und die gelesene Aufgabe FOR SHARE; eine Änderung wartet darauf und umgekehrt.

const (
	partsBelow = `WITH RECURSIVE t AS (SELECT $1::uuid AS id UNION SELECT n.id FROM storage_nodes n JOIN t ON n.parent_id = t.id)
		SELECT EXISTS (SELECT 1 FROM spare_part_stock b JOIN tooling_parts p ON p.part_id = b.part_id WHERE b.qty <> 0 AND b.storage_node_id IN (SELECT id FROM t))
			OR EXISTS (SELECT 1 FROM spare_part_reservations v JOIN tooling_parts p ON p.part_id = v.part_id WHERE v.qty <> 0 AND v.storage_node_id IN (SELECT id FROM t))`
	roleBusy = "Am bisherigen Lagerort liegen noch Kleinteile oder sie sind dort reserviert. Bitte zuerst umbuchen oder die Schritte abschließen."
)

func partsAt(ctx context.Context, q Querier, node string) (bool, error) {
	var some bool
	err := q.QueryRow(ctx, partsBelow, node).Scan(&some)
	return some, err
}

// RoleInput: Aufgabe eines Lagerorts. ID leer = neu; dann zählen auch DepartmentID (leer = für alle) und Role.
type RoleInput struct{ ID, DepartmentID, Role, NodeID, By string }

// SetRole legt den Lagerort einer Aufgabe fest. Solange am bisherigen Ort Kleinteile liegen, bleibt er: Sie gälten sonst plötzlich als scharf.
func SetRole(ctx context.Context, tx pgx.Tx, in RoleInput) error {
	if err := LockStockFirst(ctx, tx); err != nil {
		return err
	}
	if in.NodeID == "" {
		return refuseAt("storage_node_id", "Bitte einen Lagerort wählen.")
	}
	var old string
	if in.ID != "" {
		err := tx.QueryRow(ctx, `SELECT storage_node_id::text, role FROM tooling_stock_roles WHERE id = $1::uuid`, in.ID).Scan(&old, &in.Role)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrStale
		}
		if err != nil {
			return err
		}
	}
	if roleNames[in.Role] == "" {
		return refuseAt("role", "Bitte einen Zustand wählen.")
	}
	if err := lockRoleNodes(ctx, tx, in.NodeID, old); err != nil {
		return err
	}
	var active bool
	err := tx.QueryRow(ctx, `SELECT active FROM storage_nodes WHERE id = $1::uuid`, in.NodeID).Scan(&active)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && !active) {
		return refuseAt("storage_node_id", "Diesen Lagerort gibt es nicht mehr.")
	}
	if err != nil {
		return err
	}
	if old == in.NodeID {
		return nil
	}
	if old != "" {
		if busy, err := partsAt(ctx, tx, old); err != nil {
			return err
		} else if busy {
			return refuseAt("storage_node_id", roleBusy)
		}
	}
	if in.Role == RoleInUse { // „im Einsatz“ entsteht nur durch einen Einbau
		if busy, err := partsAt(ctx, tx, in.NodeID); err != nil {
			return err
		} else if busy {
			return refuseAt("storage_node_id", "An diesem Lagerort liegen schon Kleinteile oder sie sind dort reserviert. Für „im Einsatz“ bitte einen eigenen, leeren Lagerort wählen.")
		}
	}
	if in.ID != "" {
		var now string
		if err := tx.QueryRow(ctx, `SELECT storage_node_id::text FROM tooling_stock_roles WHERE id = $1::uuid FOR UPDATE`, in.ID).Scan(&now); errors.Is(err, pgx.ErrNoRows) || (err == nil && now != old) {
			return ErrStale
		} else if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE tooling_stock_roles SET storage_node_id = $2::uuid WHERE id = $1::uuid`, in.ID, in.NodeID)
	} else {
		_, err = tx.Exec(ctx, `INSERT INTO tooling_stock_roles (department_id, role, storage_node_id, created_by) VALUES (NULLIF($1, '')::uuid, $2, $3::uuid, NULLIF($4, '')::uuid)`,
			in.DepartmentID, in.Role, in.NodeID, in.By)
	}
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == "23505" {
		if pe.ConstraintName == "tooling_stock_roles_uq" {
			return refuseAt("role", "Für diese Abteilung ist dieser Zustand schon vergeben. Bitte dort den Lagerort ändern.")
		}
		return refuseAt("storage_node_id", "Dieser Lagerort steht schon für einen Zustand.")
	}
	return err
}

// DropRole nimmt einem Lagerort seine Aufgabe.
func DropRole(ctx context.Context, tx pgx.Tx, id string) error {
	if err := LockStockFirst(ctx, tx); err != nil {
		return err
	}
	var node string
	err := tx.QueryRow(ctx, `SELECT storage_node_id::text FROM tooling_stock_roles WHERE id = $1::uuid`, id).Scan(&node)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := lockRoleNodes(ctx, tx, node); err != nil {
		return err
	}
	if busy, err := partsAt(ctx, tx, node); err != nil {
		return err
	} else if busy {
		return refuse(roleBusy)
	}
	tag, err := tx.Exec(ctx, `DELETE FROM tooling_stock_roles WHERE id = $1::uuid AND storage_node_id = $2::uuid`, id, node)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrStale
	}
	return err
}

func lockRoleNodes(ctx context.Context, tx pgx.Tx, nodes ...string) error {
	_, err := tx.Exec(ctx, `SELECT 1 FROM storage_nodes WHERE id::text = ANY($1) ORDER BY id FOR UPDATE`, nodes)
	return err
}

// BluntParts: Liegen von dieser Art noch stumpfe Kleinteile oder welche außer Haus?
func BluntParts(ctx context.Context, q Querier, kind string) (bool, error) {
	var some bool
	err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM tooling_parts p JOIN spare_part_stock b ON b.part_id = p.part_id AND b.qty <> 0
		JOIN tooling_node_roles r ON r.storage_node_id = b.storage_node_id AND r.role IN ('blunt', 'away') WHERE p.kind_id = $1::uuid)`, kind).Scan(&some)
	return some, err
}
