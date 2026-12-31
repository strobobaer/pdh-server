package tooling

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/pkg/database"
)

// Kosten nachtragen: Die Rechnung des Schärfdienstes kommt oft erst nach dem Werkzeug. Der Betrag steht immer am Ergebnis
// (tooling_events.cost); so stimmen alle Summen. Jede Änderung ist ein eigener Schritt „cost“ mit Person, Zeit und altem
// Betrag. Er ändert den Zustand des Werkzeugs nicht und ist deshalb nie der letzte Schritt (LastStep): Er macht kein
// offenes Formular ungültig und steht dem Zurücknehmen nicht im Weg.

// CostEntry: Kosten eines Ergebnisses. Seen = letzter gesehener Nachtrag dazu (leer = noch keiner).
type CostEntry struct {
	ItemID, EventID, Seen string
	Cost                  *float64 // nil = unbekannt
}

// costBefore: Merker im Schritt „cost“.
type costBefore struct {
	Cost *float64 `json:"cost"`
}

// SetCosts trägt Kosten zu gebuchten Ergebnissen nach oder ändert sie: alle oder keine. Unveränderte Beträge schreiben
// keinen Schritt; n = geänderte Ergebnisse.
func SetCosts(ctx context.Context, tx pgx.Tx, list []CostEntry, note, by string) (n int, err error) {
	if len(list) == 0 {
		return 0, refuse("Bitte mindestens einen Betrag eintragen.")
	}
	ids := make([]string, 0, len(list))
	for _, c := range list {
		ids = append(ids, c.ItemID)
	}
	items, err := lockItems(ctx, tx, ids...)
	if err != nil {
		return 0, err
	}
	events := make([]string, len(list))
	for i, c := range list {
		events[i] = c.EventID
	}
	if err := lockOrdersOf(ctx, tx, events...); err != nil {
		return 0, err
	}
	for _, c := range list {
		if c.Cost != nil {
			v := math.Round(*c.Cost*100) / 100
			if v < 0 {
				return n, refuseAt("cost", "Die Kosten dürfen nicht negativ sein.")
			}
			c.Cost = &v
		}
		changed, err := items[c.ItemID].setCost(ctx, tx, c, note, by)
		if err != nil {
			return n, err
		}
		if changed {
			n++
		}
	}
	return n, nil
}

// lockOrdersOf sperrt die Aufträge zu diesen Ergebnissen, nach den Werkzeugen und nach Kennung: Wer Kosten am Auftrag schreibt,
// hält ihn bis zum Ende der Buchung. Nur so sieht CheckCosts auch Beträge anderer Werkzeuge, die gerade gebucht werden.
func lockOrdersOf(ctx context.Context, tx pgx.Tx, events ...string) error {
	_, err := tx.Exec(ctx, `SELECT 1 FROM tooling_orders WHERE id IN (SELECT order_id FROM tooling_order_items WHERE end_event_id = ANY($1::uuid[]))
		ORDER BY id FOR UPDATE`, events)
	return err
}

// ErrCostsMoved: Am Auftrag stehen andere Kosten als gezeigt.
var ErrCostsMoved = &database.Refusal{Msg: "Am Auftrag wurden inzwischen Kosten eingetragen oder geändert. Bitte den Hinweis am Feld prüfen und dann noch einmal buchen."}

type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// CostStamp: Prüfwert über die eingetragenen Kosten des Auftrags. Er enthält nur Kennungen der Schritte, nie Beträge: Auch wer nicht
// alle Werkzeuge sieht, bekommt ihn.
func CostStamp(ctx context.Context, q querier, order string) (string, error) {
	rows, err := q.Query(ctx, `SELECT e.id::text || ' ' || COALESCE((SELECT c.id::text FROM tooling_events c WHERE c.cost_for = e.id ORDER BY c.seq DESC LIMIT 1), '-')
		FROM tooling_order_items x JOIN tooling_events e ON e.id = x.end_event_id
		WHERE x.order_id = $1::uuid AND e.cost IS NOT NULL AND e.undone_at IS NULL ORDER BY e.id`, order)
	if err != nil {
		return "", err
	}
	list, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(strings.Join(list, "|")))
	return hex.EncodeToString(sum[:]), nil
}

// CheckCosts sperrt den Auftrag (nach den Werkzeugen) und vergleicht den gesehenen Kostenstand.
func CheckCosts(ctx context.Context, tx pgx.Tx, order, seen string) error {
	if _, err := tx.Exec(ctx, `SELECT 1 FROM tooling_orders WHERE id = $1::uuid FOR UPDATE`, order); err != nil {
		return err
	}
	now, err := CostStamp(ctx, tx, order)
	if err == nil && now != seen {
		return ErrCostsMoved
	}
	return err
}

// CostsComplete: Der Rechnungsbetrag wurde auf list verteilt – fehlt dort ein Werkzeug des Auftrags, das inzwischen ein Ergebnis hat,
// stimmt die Verteilung nicht mehr.
func CostsComplete(ctx context.Context, tx pgx.Tx, order string, list []CostEntry) error {
	events := make([]string, len(list))
	for i, c := range list {
		events[i] = c.EventID
	}
	var more bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM tooling_order_items WHERE order_id = $1::uuid AND result IN ($2, $3, $4)
		AND end_event_id IS NOT NULL AND end_event_id <> ALL($5::uuid[]))`, order, ResSharpened, ResBlunt, ResRetired, events).Scan(&more); err != nil {
		return err
	}
	if more {
		return ErrStale
	}
	return nil
}

func (it *item) setCost(ctx context.Context, tx pgx.Tx, c CostEntry, note, by string) (bool, error) {
	var action, partner, seen string
	var external, ordered bool
	var undone *time.Time
	var old *float64
	err := tx.QueryRow(ctx, `SELECT e.action, COALESCE(e.partner_id::text, ''), e.external, e.undone_at, e.cost::float8,
			EXISTS (SELECT 1 FROM tooling_order_items x WHERE x.end_event_id = e.id),
			COALESCE((SELECT c.id::text FROM tooling_events c WHERE c.cost_for = e.id ORDER BY c.seq DESC LIMIT 1), '')
		FROM tooling_events e WHERE e.id = $1::uuid AND e.item_id = $2::uuid FOR UPDATE OF e`, c.EventID, it.id).
		Scan(&action, &partner, &external, &undone, &old, &ordered, &seen)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrStale
	}
	if err != nil {
		return false, err
	}
	switch {
	case undone != nil || seen != c.Seen:
		return false, ErrStale
	case !CostAction(action, external || ordered || old != nil):
		return false, refuse("Zu diesem Schritt gibt es keine Kosten.")
	case sameValue(old, c.Cost):
		return false, nil
	}
	raw, err := json.Marshal(costBefore{old})
	if err != nil {
		return false, err
	}
	if _, err := tx.Exec(ctx, `UPDATE tooling_events SET cost = $2 WHERE id = $1::uuid`, c.EventID, c.Cost); err != nil {
		return false, err
	}
	_, err = tx.Exec(ctx, `INSERT INTO tooling_events (item_id, action, happened_at, recorded_by, status_before, status_after, partner_id, external, cost, note, before, cost_for)
		VALUES ($1::uuid, 'cost', NOW(), NULLIF($2, '')::uuid, $3, $3, NULLIF($4, '')::uuid, $5, $6, $7, $8::jsonb, $9::uuid)`,
		it.id, by, it.Status, partner, external, c.Cost, note, string(raw), c.EventID)
	return err == nil, err
}

// SharpCost: Zählt der Betrag dieses Schritts zu den Schärfkosten? Die eine Regel für Akte, Anlage, Kleinteil und Auswertung: jedes
// Ergebnis beim Schärfen; ein Ausmustern nur als Ergebnis eines Schärfauftrags (ordered). Sonst ist es etwa eine Entsorgung.
func SharpCost(action string, ordered bool) bool { return CostAction(action, ordered) }

// SharpCostSQL: dieselbe Regel für Werkzeuge als Bedingung; e ist der Name von tooling_events in der Abfrage.
func SharpCostSQL(e string) string {
	return `(` + SharpCostPartSQL(e) + ` OR (` + e + `.action = 'retire' AND EXISTS (SELECT 1 FROM tooling_order_items sc WHERE sc.end_event_id = ` + e + `.id)))`
}

// SharpCostPartSQL: für Kleinteile (tooling_part_events). Sie haben keine Schärfaufträge, ein Ausmustern zählt dort nie.
func SharpCostPartSQL(e string) string { return e + `.action IN ('sharpened', 'back_blunt')` }

// CostAction: Darf an diesem Schritt ein Betrag stehen? Weiter als SharpCost, damit sich auch ein Betrag berichtigen lässt, der nicht
// zu den Schärfkosten zählt. Ein Ausmustern nur, wenn sharpening gilt.
func CostAction(action string, sharpening bool) bool {
	return action == "sharpened" || action == "back_blunt" || (action == "retire" && sharpening)
}
