package inventory

import (
	"context"
	"errors"
	"sort"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Erweiterte Korrektur einer Zeile der Betriebsmittelausgabe: Person, Kostenstelle oder Anlage waren
// falsch. Bestand, Menge, Preis und Kosten bleiben, es entsteht keine Lagerbewegung. Nichts wird
// überschrieben: die alte Zeile wird als ersetzt gekennzeichnet (wer, wann, Grund), eine neue Zeile
// zur selben Bewegung tritt an ihre Stelle.

// BMCorrection: der richtige Stand der Zeile (alle Felder, auch die unveränderten).
type BMCorrection struct {
	PersonID, CostCenterID, InfraID string
	Reason                          string
}

var (
	// ErrBMCorrectGone: die Zeile gilt nicht (mehr).
	ErrBMCorrectGone = errors.New("Diese Zeile gibt es nicht mehr oder sie wurde schon storniert oder berichtigt – bitte die Liste neu laden.")
	// ErrBMCorrectReason: ohne Grund keine Berichtigung.
	ErrBMCorrectReason = errors.New("Für eine Berichtigung ist ein Grund Pflicht")
	// ErrBMCorrectNothing: nichts zu berichtigen.
	ErrBMCorrectNothing = errors.New("Person, Kostenstelle und Anlage sind unverändert.")
	// ErrBMCorrectReturned: eine Person hätte danach mehr zurückgegeben als ausgegeben.
	ErrBMCorrectReturned = errors.New("Dadurch wäre bei einer Person mehr zurückgegeben als ausgegeben. Bitte erst die Rückgabe berichtigen oder stornieren.")
)

// BMCorrect berichtigt die Zeile issueID. check (freiwillig) prüft das Recht am Lagerort der Buchung
// (Teil und Ort der Bewegung), innerhalb der Transaktion.
func (s *Service) BMCorrect(ctx context.Context, issueID string, c BMCorrection, actor string, check func(partID, nodeID string) error) error {
	reason := strings.TrimSpace(c.Reason)
	if reason == "" {
		return ErrBMCorrectReason
	}
	if _, err := uuid.Parse(normID(issueID)); err != nil {
		return ErrBMCorrectGone
	}
	issueID = normID(issueID)
	person, kst, infra := normID(c.PersonID), normID(c.CostCenterID), normID(c.InfraID)
	if person == "" {
		return errors.New("Person fehlt")
	}
	tx, err := s.repo.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	var part, oldPerson string
	err = tx.QueryRow(ctx, `SELECT part_id::text, person_id::text FROM bm_issues_valid WHERE id = $1::uuid`, issueID).Scan(&part, &oldPerson)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrBMCorrectGone
	}
	if err != nil {
		return err
	}
	// Reihenfolge wie beim Buchen und Stornieren: erst das Teil, dann die Personen (sortiert)
	if err := lockPart(ctx, tx, part); err != nil {
		return err
	}
	keys := []string{"bm:" + oldPerson + ":" + part}
	if person != oldPerson {
		keys = append(keys, "bm:"+person+":"+part)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, k); err != nil {
			return err
		}
	}
	var kind, point, oldKst, oldInfra, moveNode string
	// erneut lesen: unter der Sperre kann die Zeile inzwischen storniert oder berichtigt sein
	err = tx.QueryRow(ctx, `SELECT b.kind, b.person_id::text, b.storage_node_id::text,
			COALESCE(b.cost_center_id::text, ''), COALESCE(b.infrastructure_id::text, ''), m.storage_node_id::text
		FROM bm_issues b JOIN stock_movements m ON m.id = b.movement_id
		WHERE b.id = $1::uuid AND b.storno_movement_id IS NULL AND b.superseded_at IS NULL FOR UPDATE OF b`, issueID).
		Scan(&kind, &oldPerson, &point, &oldKst, &oldInfra, &moveNode)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrBMCorrectGone
	}
	if err != nil {
		return err
	}
	var lossed bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM bm_issues b JOIN bm_issues l ON l.loss_of = b.movement_id AND l.superseded_at IS NULL
		WHERE b.id = $1::uuid)`, issueID).Scan(&lossed); err != nil {
		return err
	}
	if lossed {
		return ErrBMHasLoss
	}
	if check != nil {
		if err := check(part, moveNode); err != nil {
			return err
		}
	}
	// Kostenstelle wie bei der Ausgabe (Anlage geht vor) – nur, wenn am Ziel etwas geändert wird;
	// ein reiner Personenwechsel verschiebt keine Kosten.
	if kst != oldKst || infra != oldInfra {
		if infra != "" {
			cc, err := infraCostCenter(ctx, tx, infra)
			if err != nil {
				return err
			}
			if cc != "" {
				kst = cc
			}
		}
		if kst == "" && infra == "" {
			return ErrBMNoCostCenter
		}
	}
	if person == oldPerson && kst == oldKst && infra == oldInfra {
		return ErrBMCorrectNothing
	}
	if person != oldPerson {
		var ok bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE id = $1::uuid AND active AND NOT is_system_user)`, person).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return errors.New("Die gewählte Person ist nicht aktiv.")
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE bm_issues SET superseded_at = NOW(), superseded_by = $2::uuid, superseded_reason = $3
		WHERE id = $1::uuid`, issueID, actor, reason); err != nil {
		return err
	}
	// Zeitpunkt und Buchender bleiben die der Buchung (Reihenfolge der Rücknahme, Auswertung)
	if _, err := tx.Exec(ctx, `INSERT INTO bm_issues (movement_id, kind, part_id, storage_node_id, person_id, cost_center_id, infrastructure_id,
			qty, unit_price, cost, created_by, created_at, replaces_id)
		SELECT movement_id, kind, part_id, storage_node_id, $2::uuid, NULLIF($3, '')::uuid, NULLIF($4, '')::uuid,
			qty, unit_price, cost, created_by, created_at, id
		  FROM bm_issues WHERE id = $1::uuid`, issueID, person, kst, infra); err != nil {
		return err
	}
	for _, g := range [][3]string{{oldPerson, oldKst, oldInfra}, {person, kst, infra}} {
		var short bool
		if err := tx.QueryRow(ctx, `SELECT COALESCE(SUM(CASE kind WHEN 'issue' THEN qty ELSE -qty END), 0) < 0 FROM bm_issues_valid
			WHERE person_id = $1::uuid AND part_id = $2::uuid AND storage_node_id = $3::uuid
			  AND cost_center_id IS NOT DISTINCT FROM NULLIF($4, '')::uuid AND infrastructure_id IS NOT DISTINCT FROM NULLIF($5, '')::uuid`,
			g[0], part, point, g[1], g[2]).Scan(&short); err != nil {
			return err
		}
		if short {
			return ErrBMCorrectReturned
		}
	}
	return tx.Commit(ctx)
}
