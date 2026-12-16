// Inventur als Nachweis (Inventur Paket A): Zähleinträge, Verlauf, Bestätigung der Zählenden,
// Abbrechen mit Grund.
package inventory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Woher ein Zähleintrag kommt (inventory_count_entries.source).
const (
	CountSourcePage = "page"
	CountSourceAPI  = "api"
)

// stocktakeReasonMin: so lang muss ein Grund mindestens sein (auch die Datenbank prüft das).
const stocktakeReasonMin = 10

// confirmationTextVersion: Fassung des bestätigten Wortlauts („Ich habe die von mir eingetragenen
// Mengen selbst gezählt.“). Ändert sich der Text, zählt die Nummer hoch.
const confirmationTextVersion = "1"

// stocktakeReason: der bereinigte Grund; false = zu kurz.
func stocktakeReason(s string) (string, bool) {
	s = strings.TrimSpace(s)
	return s, utf8.RuneCountInString(s) >= stocktakeReasonMin
}

// writeStocktakeEvent: ein Eintrag im Verlauf. 'created', 'booked', 'cancelled' und 'reversed'
// schreibt die Datenbank selbst.
func writeStocktakeEvent(ctx context.Context, tx pgx.Tx, sessionID, kind, userID, reason string, details map[string]any) error {
	if details == nil {
		details = map[string]any{}
	}
	raw, err := json.Marshal(details)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO inventory_session_events (session_id, kind, user_id, created_at, reason, details)
		VALUES ($1::uuid, $2, NULLIF($3, '')::uuid, clock_timestamp(), NULLIF($4, ''), $5::jsonb)`,
		sessionID, kind, userID, reason, string(raw))
	return err
}

// ── Bestätigung (Festlegung F3, FE-28) ───────────────────────

// StocktakeCounter: eine Person, die in der Inventur gezählt hat. Confirmed = ihre letzte
// Bestätigung deckt alle ihre Zähleinträge ab.
type StocktakeCounter struct {
	UserID      string     `json:"user_id"`
	Name        string     `json:"name"`
	Confirmed   bool       `json:"confirmed"`
	ConfirmedAt *time.Time `json:"confirmed_at,omitempty"`
}

func stocktakeCounters(ctx context.Context, q rangeQuerier, sessionID string) ([]StocktakeCounter, error) {
	rows, err := q.Query(ctx, `
		SELECT e.counted_by::text,
		       COALESCE(NULLIF(btrim(concat_ws(' ', u.first_name, u.last_name)), ''), u.username),
		       COALESCE(c.at >= max(e.counted_at), false), c.at
		  FROM inventory_count_entries e
		  JOIN users u ON u.id = e.counted_by
		  LEFT JOIN LATERAL (SELECT max(confirmed_at) AS at FROM inventory_confirmations x
		                      WHERE x.session_id = e.session_id AND x.user_id = e.counted_by) c ON true
		 WHERE e.session_id = $1::uuid AND e.source NOT IN ('legacy', 'review')
		 GROUP BY e.counted_by, u.first_name, u.last_name, u.username, c.at
		 ORDER BY 2, 1`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []StocktakeCounter{}
	for rows.Next() {
		var c StocktakeCounter
		if err := rows.Scan(&c.UserID, &c.Name, &c.Confirmed, &c.ConfirmedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// StocktakeCountersTx: wie StocktakeCounters, in der Transaktion des Aufrufers (Protokoll).
func StocktakeCountersTx(ctx context.Context, tx pgx.Tx, sessionID string) ([]StocktakeCounter, error) {
	return stocktakeCounters(ctx, tx, sessionID)
}

// StocktakeCounters: wer gezählt hat und wer davon bestätigt hat.
func (s *Service) StocktakeCounters(ctx context.Context, sessionID string) ([]StocktakeCounter, error) {
	if _, err := uuid.Parse(sessionID); err != nil {
		return nil, errStocktakeNotFound
	}
	return stocktakeCounters(ctx, s.repo.db, sessionID)
}

// ConfirmStocktake: die Person bestätigt ihre Zählung. Gedeckt ist, was sie bis jetzt eingetragen
// hat; zählt sie danach neu, muss sie neu bestätigen. Nochmals bestätigen ändert nichts.
func (s *Service) ConfirmStocktake(ctx context.Context, sessionID, userID string) error {
	return s.repo.openStocktakeTx(ctx, sessionID, func(tx pgx.Tx) error {
		counters, err := stocktakeCounters(ctx, tx, sessionID)
		if err != nil {
			return err
		}
		for _, c := range counters {
			if c.UserID != normID(userID) {
				continue
			}
			if c.Confirmed {
				return nil
			}
			if _, err := tx.Exec(ctx, `INSERT INTO inventory_confirmations (session_id, user_id, confirmed_at, text_version)
				VALUES ($1::uuid, $2::uuid, clock_timestamp(), $3)`, sessionID, userID, confirmationTextVersion); err != nil {
				return err
			}
			return writeStocktakeEvent(ctx, tx, sessionID, "confirmed", userID, "", map[string]any{"text_version": confirmationTextVersion})
		}
		return stocktakeBad("Sie haben in dieser Inventur noch nichts gezählt – es gibt nichts zu bestätigen")
	})
}

// StocktakeUnconfirmedError: Buchen ohne Bestätigung aller Zählenden braucht einen Grund.
type StocktakeUnconfirmedError struct{ Names []string }

func (e *StocktakeUnconfirmedError) Error() string { return e.Unwrap().Error() }

func (e *StocktakeUnconfirmedError) Unwrap() error {
	return &StocktakeError{http.StatusConflict, "es fehlt die Bestätigung von " + strings.Join(e.Names, ", ") +
		fmt.Sprintf(" – zum Buchen ohne Bestätigung bitte einen Grund angeben (mindestens %d Zeichen)", stocktakeReasonMin)}
}

// confirmOrExcept: alle Zählenden haben bestätigt – oder die buchende Person nennt den Grund, dann
// steht die Ausnahme samt den Fehlenden im Verlauf.
func confirmOrExcept(ctx context.Context, tx pgx.Tx, sessionID, userID, reason string) error {
	counters, err := stocktakeCounters(ctx, tx, sessionID)
	if err != nil {
		return err
	}
	var names, ids []string
	for _, c := range counters {
		if !c.Confirmed {
			names, ids = append(names, c.Name), append(ids, c.UserID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	reason, ok := stocktakeReason(reason)
	if !ok {
		return &StocktakeUnconfirmedError{Names: names}
	}
	return writeStocktakeEvent(ctx, tx, sessionID, "booked_unconfirmed", userID, reason, map[string]any{"missing": ids, "names": names})
}

// ── Gesperrte Teile und Lagerplätze ──────────────────────────

// StocktakeLockedError: eine Position mit Abweichung ist gesperrt – Teil oder Lagerplatz.
type StocktakeLockedError struct{ What string }

func (e *StocktakeLockedError) Error() string { return e.Unwrap().Error() }

func (e *StocktakeLockedError) Unwrap() error {
	return &StocktakeError{http.StatusConflict, e.What + " ist gesperrt – keine Buchung möglich (entsperren oder die Zeile ohne Abweichung lassen)"}
}

// checkStocktakeLocked nennt die gesperrte Position, bevor die Datenbank die Buchung ablehnt.
func checkStocktakeLocked(ctx context.Context, tx pgx.Tx, moves []*StockMovement) error {
	for _, m := range moves {
		var part, node string
		err := tx.QueryRow(ctx, `SELECT
			COALESCE((SELECT part_number || ' · ' || name FROM spare_parts WHERE id = $1::uuid AND locked_at IS NOT NULL), ''),
			COALESCE((SELECT name FROM storage_nodes WHERE id = $2::uuid AND locked_at IS NOT NULL), '')`,
			m.PartID, m.StorageNodeID).Scan(&part, &node)
		switch {
		case err != nil:
			return err
		case part != "":
			return &StocktakeLockedError{"Ersatzteil „" + part + "“"}
		case node != "":
			return &StocktakeLockedError{"Lagerplatz „" + node + "“"}
		}
	}
	return nil
}

// StocktakeWithoutPrice: Zeilen mit Abweichung, für die beim Buchen kein Preis vorlag (FE-20) –
// der Wert der Differenzen ist dann unvollständig.
func (s *Service) StocktakeWithoutPrice(ctx context.Context, sessionID string) (int, error) {
	var n int
	err := s.repo.db.QueryRow(ctx, `SELECT count(*) FROM inventory_session_items
		WHERE session_id = $1::uuid AND part_id IS NOT NULL AND counted_qty <> expected_qty AND price_source = 'none'`, sessionID).Scan(&n)
	return n, err
}

// ── Abbrechen (Festlegung F2) ────────────────────────────────

// StocktakeCancelInfo: was die Rechteprüfung zum Abbrechen braucht – unter der Sperre gelesen.
type StocktakeCancelInfo struct {
	CreatedBy string
	Counted   bool // schon etwas gezählt
}

// CancelStocktakeSession bricht eine offene Inventur mit Grund ab. check prüft die Rechte; ein
// Fehler kommt unverändert zurück.
func (r *Repository) CancelStocktakeSession(ctx context.Context, sessionID, userID, reason string, check func(StocktakeCancelInfo) error) error {
	if check == nil {
		return errors.New("Inventur abbrechen: Prüfung der Rechte fehlt")
	}
	reason, ok := stocktakeReason(reason)
	if !ok {
		return stocktakeBad(fmt.Sprintf("zum Abbrechen bitte einen Grund angeben (mindestens %d Zeichen)", stocktakeReasonMin))
	}
	return r.openStocktakeTx(ctx, sessionID, func(tx pgx.Tx) error {
		var info StocktakeCancelInfo
		if err := tx.QueryRow(ctx, `SELECT COALESCE(s.created_by::text, ''),
			EXISTS (SELECT 1 FROM inventory_count_entries e WHERE e.session_id = s.id)
			OR EXISTS (SELECT 1 FROM inventory_session_items i WHERE i.session_id = s.id AND i.counted_qty IS NOT NULL)
			FROM inventory_sessions s WHERE s.id = $1::uuid`, sessionID).Scan(&info.CreatedBy, &info.Counted); err != nil {
			return err
		}
		if err := check(info); err != nil {
			return err
		}
		// booked_by/at bleiben mitgeschrieben: so lasen Schnittstellen-Nutzer bisher den Abbruch
		if _, err := tx.Exec(ctx, `UPDATE inventory_sessions SET status='cancelled', booked_by=$1, booked_at=NOW(),
			cancelled_by=$1, cancelled_at=NOW(), cancel_reason=$3 WHERE id=$2`, userID, sessionID, reason); err != nil {
			return err
		}
		return campaignSessionEnded(ctx, tx, sessionID, userID, "part_cancelled", reason)
	})
}

func (s *Service) CancelStocktake(ctx context.Context, sessionID, userID, reason string, check func(StocktakeCancelInfo) error) error {
	return s.repo.CancelStocktakeSession(ctx, sessionID, userID, reason, check)
}
