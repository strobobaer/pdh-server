package storage

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/stockscope"
)

// StocktakeLockName: Name der gemeinsamen Sperre zwischen Buchungen und Inventurstart (advisory
// lock; siehe stocktakeLockName in internal/modules/inventory, Migration 250).
const StocktakeLockName = "inventory_stocktake"

// StocktakeOpenError: Am Lagerort läuft eine Inventur – er darf nicht verschwinden. Node und ID nennen
// den Ort der Inventur, auch einen Unterort des gemeinten.
type StocktakeOpenError struct{ Node, ID string }

func (e *StocktakeOpenError) Error() string {
	return fmt.Sprintf("Am Lagerort „%s“ läuft eine Inventur – bitte zuerst die Inventur buchen oder abbrechen.", e.Node)
}

// GuardStocktake lehnt ab (*StocktakeOpenError), wenn der Knoten id oder ein Unterknoten in einer
// offenen Inventur steht: Sie würde sonst Bestand an einen gelöschten oder ausgeblendeten Ort
// buchen. Bis zum Ende von tx kann dort auch keine neue beginnen (geteilte Inventursperre – vor den
// Zeilensperren von tx nehmen, wie bei den Buchungen).
func GuardStocktake(ctx context.Context, tx pgx.Tx, id string) error {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock_shared(hashtext($1))`, StocktakeLockName); err != nil {
		return err
	}
	var open StocktakeOpenError
	err := tx.QueryRow(ctx, nodeSubtree+` SELECT n.name, n.id::text FROM sub
		JOIN storage_nodes n ON n.id = sub.id
		JOIN inventory_session_items isi ON isi.storage_node_id = sub.id
		JOIN inventory_sessions s ON s.id = isi.session_id AND s.status = 'open'
		ORDER BY n.name LIMIT 1`, id).Scan(&open.Node, &open.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return &open
}

// HideStocktakeNode: die Ablehnung ohne den Namen eines Orts, den sight nicht sieht (er kann ein
// Unterort mit eigener Abteilung sein). Nicht lesbar heißt nicht sichtbar.
func (s *Service) HideStocktakeNode(ctx context.Context, open *StocktakeOpenError, sight stockscope.Sight) error {
	if ok, err := stockscope.NodeVisible(ctx, s.repo.db, sight, open.ID); err == nil && ok {
		return open
	}
	return &StocktakeOpenError{Node: stockscope.ForeignNode, ID: open.ID}
}

// nodeSubtree: Knoten $1 und alle darunter (auch ausgeblendete) als „sub“.
const nodeSubtree = `WITH RECURSIVE sub AS (
		SELECT id FROM storage_nodes WHERE id = $1::uuid
		UNION ALL SELECT n.id FROM storage_nodes n JOIN sub ON n.parent_id = sub.id)`
