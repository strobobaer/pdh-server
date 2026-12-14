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
type StocktakeOpenError struct{ Node, ID, Number string }

func (e *StocktakeOpenError) Error() string {
	if e.Number == "" {
		return fmt.Sprintf("Am Lagerort „%s“ läuft eine Inventur – bitte erst buchen oder abbrechen.", e.Node)
	}
	return fmt.Sprintf("Am Lagerort „%s“ läuft die Inventur %s – bitte erst buchen oder abbrechen.", e.Node, e.Number)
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
	// der Knoten, ein Unterknoten oder ein Oberknoten liegt im Bereich einer offenen Inventur (seit 282)
	err := tx.QueryRow(ctx, nodeSubtree+` SELECT n.name, n.id::text, s.number FROM sub
		JOIN storage_nodes n ON n.id = sub.id
		JOIN inventory_sessions s ON s.id = pdh_open_stocktake_for(sub.id)
		ORDER BY n.name LIMIT 1`, id).Scan(&open.Node, &open.ID, &open.Number)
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
	return &StocktakeOpenError{Node: stockscope.ForeignNode, ID: open.ID, Number: open.Number}
}

// nodeSubtree: Knoten $1 und alle darunter (auch ausgeblendete) als „sub“.
const nodeSubtree = `WITH RECURSIVE sub AS (
		SELECT id FROM storage_nodes WHERE id = $1::uuid
		UNION ALL SELECT n.id FROM storage_nodes n JOIN sub ON n.parent_id = sub.id)`
