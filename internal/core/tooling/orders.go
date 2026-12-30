package tooling

import (
	"context"
	"errors"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/duedate"
)

// Schärfaufträge (Migration 551): intern mit einer Aufgabe, extern als Sendung an einen Schärfdienst. Ein Posten bleibt offen, bis
// das Werkzeug „beim Schärfen“ verlässt; das erledigt step() für jeden Weg. Die Aufgabe eines Auftrags sperrt der Aufrufer
// vor den Werkzeugen (LockTasks), denn tasks.DeleteIn sperrt in derselben Reihenfolge.

// Ergebnisse eines Postens.
const (
	ResOpen      = "open"
	ResSharpened = "sharpened"
	ResBlunt     = "blunt"
	ResRetired   = "retired"
	ResUndone    = "undone"
	ResCancelled = "cancelled"
)

// resultOf: Ergebnis des Postens zu dem Schritt, mit dem ein Werkzeug „beim Schärfen“ verlässt.
var resultOf = map[string]string{"sharpened": ResSharpened, "back_blunt": ResBlunt, "retire": ResRetired, "order_cancel": ResCancelled}

const isoDay = "2006-01-02"

func orderDay(t time.Time) string { return t.In(duedate.Location).Format(isoDay) }

func away(status string) bool { return status == SharpInt || status == SharpExt }

// OrderItem: ein Werkzeug für einen Auftrag; Expect = letzter Schritt, den die Person gesehen hat (seenLast).
type OrderItem struct{ ID, Expect string }

// OrderInput: ein Schärfauftrag oder eine Sendung.
type OrderInput struct {
	Items      []OrderItem
	External   bool
	PartnerID  string // Schärfdienst (nur extern)
	At         time.Time
	ExpectedOn *time.Time
	Tracking   string
	Note, By   string
	Auto       bool
}

// CreateOrder gibt Werkzeuge zum Schärfen, alle oder keines. Die Aufgabe eines internen Auftrags hängt der Aufrufer mit
// SetOrderTask in derselben Transaktion an.
func CreateOrder(ctx context.Context, tx pgx.Tx, in OrderInput) (id, number string, err error) {
	if len(in.Items) == 0 {
		return "", "", refuse("Bitte mindestens ein Werkzeug ankreuzen.")
	}
	if in.External && in.PartnerID == "" {
		return "", "", refuse("Bitte den Schärfdienst wählen.")
	}
	list := append([]OrderItem(nil), in.Items...)
	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	ids := make([]string, len(list))
	for i, x := range list {
		ids[i] = x.ID
	}
	items, err := lockItems(ctx, tx, ids...)
	if err != nil {
		return "", "", err
	}
	at := in.At
	for _, x := range list { // ein Zeitpunkt für alle: der späteste, der in derselben Minute gilt
		if items[x.ID] == nil {
			return "", "", refuse("Dieses Werkzeug gibt es nicht mehr.")
		}
		if err := seenLast(ctx, tx, x.ID, x.Expect); err != nil {
			return "", "", err
		}
		if at, err = itemTime(ctx, tx, x.ID, at); err != nil {
			return "", "", err
		}
		switch it := items[x.ID]; {
		case !it.sharpenable:
			return "", "", refuse("Diese Art wird nicht geschärft.")
		case it.Status != Waiting && it.Status != Stock:
			return "", "", refuse("Zum Schärfen geben lässt sich nur ein Werkzeug, das im Lager liegt oder auf Schärfen wartet.")
		}
		if err := items[x.ID].apart(ctx, tx); err != nil {
			return "", "", err
		}
	}
	if in.ExpectedOn != nil && in.ExpectedOn.Format(isoDay) < orderDay(at) {
		return "", "", refuseAt("expected_on", "Die erwartete Rückkehr liegt vor dem Versand.")
	}
	var expected any
	if in.ExpectedOn != nil {
		expected = in.ExpectedOn.Format(isoDay)
	}
	if err := tx.QueryRow(ctx, `INSERT INTO tooling_orders (external, partner_id, sent_at, expected_on, tracking_no, note, auto, created_by)
		VALUES ($1, NULLIF($2, '')::uuid, $3, $4::date, $5, $6, $7, NULLIF($8, '')::uuid) RETURNING id::text, number`,
		in.External, in.PartnerID, at, expected, in.Tracking, in.Note, in.Auto, in.By).Scan(&id, &number); err != nil {
		return "", "", err
	}
	action, status := "sharpen_start", SharpInt
	if in.External {
		action, status = "send", SharpExt
	}
	for i, x := range list {
		if i > 0 && x.ID == list[i-1].ID {
			continue
		}
		it := items[x.ID]
		before := *it
		it.Status = status
		if err := it.step(ctx, tx, before, event{action: action, partner: in.PartnerID, storage: it.Storage, external: in.External, at: at, by: in.By, note: in.Note}); err != nil {
			return "", "", err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO tooling_order_items (order_id, item_id, start_event_id) VALUES ($1::uuid, $2::uuid, $3::uuid)`,
			id, x.ID, it.stepID); err != nil {
			return "", "", taken(err)
		}
	}
	return id, number, nil
}

// SetOrderTask verbindet einen internen Auftrag mit seiner Aufgabe.
func SetOrderTask(ctx context.Context, tx pgx.Tx, order, task string) error {
	_, err := tx.Exec(ctx, `UPDATE tooling_orders SET task_id = $2::uuid WHERE id = $1::uuid`, order, task)
	return err
}

// LockTasks sperrt die Aufgaben, die eine Buchung an diesen Einsatzstellen und Werkzeugen schließen oder wieder öffnen kann – vor den Werkzeugen.
func LockTasks(ctx context.Context, tx pgx.Tx, places, items []string) error {
	_, err := tx.Exec(ctx, `SELECT 1 FROM tasks WHERE id IN (
			SELECT change_task_id FROM tooling_uses WHERE ended_at IS NULL AND voided_at IS NULL AND (place_id::text = ANY($1) OR item_id::text = ANY($2))
			UNION SELECT o.task_id FROM tooling_orders o JOIN tooling_order_items x ON x.order_id = o.id WHERE x.item_id::text = ANY($2)
				AND (x.result = 'open' OR x.end_event_id IN (SELECT DISTINCT ON (item_id) id FROM tooling_events WHERE item_id::text = ANY($2) AND undone_at IS NULL AND action <> 'cost' ORDER BY item_id, seq DESC)))
		ORDER BY id FOR UPDATE`, append([]string{}, places...), append([]string{}, items...))
	return err
}

// closeOrderItem: Das Werkzeug ist nicht mehr beim Schärfen – sein offener Posten bekommt das Ergebnis.
func (it *item) closeOrderItem(ctx context.Context, tx pgx.Tx, action string, cost bool) error {
	res := resultOf[action]
	if res == "" {
		return refuse("Das Werkzeug ist beim Schärfen. Bitte zuerst das Ergebnis buchen.")
	}
	_, err := tx.Exec(ctx, `UPDATE tooling_order_items SET result = $2, end_event_id = $3::uuid WHERE item_id = $1::uuid AND result = 'open'`, it.id, res, it.stepID)
	if err == nil && cost {
		err = lockOrdersOf(ctx, tx, it.stepID)
	}
	return err
}

// orderOf: offener Auftrag eines Werkzeugs beim Schärfen.
func (it *item) orderOf(ctx context.Context, tx pgx.Tx) (id, partner string, external bool, err error) {
	err = tx.QueryRow(ctx, `SELECT o.id::text, COALESCE(o.partner_id::text, ''), o.external FROM tooling_orders o
		JOIN tooling_order_items x ON x.order_id = o.id WHERE x.item_id = $1::uuid AND x.result = 'open'`, it.id).Scan(&id, &partner, &external)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", it.Status == SharpExt, nil
	}
	return id, partner, external, err
}

// ResultInput: Ergebnis eines Werkzeugs aus einem Auftrag.
type ResultInput struct {
	OrderID, ItemID, Expect   string
	Result                    string // ResSharpened, ResBlunt oder ResRetired
	Propose                   bool   // ausmustern nur vorschlagen (ohne das Recht dazu)
	ReasonID, StorageID, Note string
	Size, Cost                *float64
	At                        time.Time
	By                        string
}

// Result bucht das Ergebnis eines Werkzeugs.
func Result(ctx context.Context, tx pgx.Tx, in ResultInput) error {
	it, err := lockOne(ctx, tx, in.ItemID)
	if err == nil {
		err = seenLast(ctx, tx, in.ItemID, in.Expect)
	}
	if err != nil {
		return err
	}
	order, partner, external, err := it.orderOf(ctx, tx)
	if err != nil {
		return err
	}
	if !away(it.Status) || order != in.OrderID {
		return ErrStale
	}
	if in.Result == ResSharpened {
		return Sharpened(ctx, tx, SharpenedInput{ItemID: in.ItemID, Expect: in.Expect, StorageID: in.StorageID, Note: in.Note, By: in.By, At: in.At, Size: in.Size, Cost: in.Cost})
	}
	if in.At, err = itemTime(ctx, tx, it.id, in.At); err != nil {
		return err
	}
	if in.Cost != nil && *in.Cost < 0 {
		return refuse("Die Kosten dürfen nicht negativ sein.")
	}
	retire := RetireInput{At: in.At, ReasonID: in.ReasonID, Note: in.Note, By: in.By, PartnerID: partner, External: external, Cost: in.Cost}
	if in.Result == ResRetired {
		if err := checkReason(ctx, tx, "retire", in.ReasonID); err != nil {
			return err
		}
		if !in.Propose {
			return it.retire(ctx, tx, retire)
		}
	} else if in.Result != ResBlunt {
		return refuse("Bitte für jedes Werkzeug ein Ergebnis wählen.")
	} else if strings.TrimSpace(in.Note) == "" {
		return refuse("Bitte angeben, warum das Werkzeug ungeschärft zurückkommt.")
	}
	before := *it
	if in.StorageID != "" {
		it.Storage = in.StorageID
	}
	it.Status = Waiting
	if err := it.newHome(ctx, tx, before); err != nil {
		return err
	}
	if err := it.step(ctx, tx, before, event{action: "back_blunt", partner: partner, storage: it.Storage, external: external, cost: in.Cost, at: in.At, by: in.By, note: in.Note}); err != nil {
		return err
	}
	if in.Result == ResRetired {
		return it.propose(ctx, tx, retire)
	}
	return nil
}

// Split verteilt einen Gesamtbetrag gleichmäßig auf n Werkzeuge; übrige Cent bekommen die ersten.
func Split(total float64, n int) []float64 {
	if n <= 0 {
		return nil
	}
	cents := int64(math.Round(total * 100))
	each, rest := cents/int64(n), cents%int64(n)
	out := make([]float64, n)
	for i := range out {
		c := each
		if int64(i) < rest {
			c++
		}
		out[i] = float64(c) / 100
	}
	return out
}

// ReleaseTask: Die Aufgabe eines Schärfauftrags wird gelöscht (tasks.DeleteIn hält ihre Sperre). Werkzeuge ohne Ergebnis warten
// wieder auf Schärfen; gebuchte Ergebnisse bleiben. keep: Die Aufgabe geht nur ins Archiv – der Verweis bleibt, damit ihre Zeit am
// Werkzeug sichtbar bleibt, und aufgehoben ist der Auftrag nur, wenn noch etwas offen war.
func ReleaseTask(ctx context.Context, tx pgx.Tx, task string, keep bool) error {
	var order, number string
	err := tx.QueryRow(ctx, `SELECT id::text, number FROM tooling_orders WHERE task_id = $1::uuid`, task).Scan(&order, &number)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `SELECT item_id::text FROM tooling_order_items WHERE order_id = $1::uuid AND result = 'open' ORDER BY item_id`, order)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	items, err := lockItems(ctx, tx, ids...)
	if err != nil {
		return err
	}
	for _, id := range ids {
		it := items[id]
		// Unter der Sperre noch einmal: Das Ergebnis kann beim Warten gebucht worden sein
		if now, _, _, err := it.orderOf(ctx, tx); err != nil {
			return err
		} else if now != order || !away(it.Status) {
			continue
		}
		at, err := itemTime(ctx, tx, id, time.Now())
		if err != nil {
			return err
		}
		before := *it
		it.Status = Waiting
		if err := it.step(ctx, tx, before, event{action: "order_cancel", storage: it.Storage, at: at, note: number}); err != nil {
			return err
		}
	}
	if keep {
		_, err = tx.Exec(ctx, `UPDATE tooling_orders o SET cancelled_at = NOW(), updated_at = NOW() WHERE id = $1::uuid AND cancelled_at IS NULL
			AND EXISTS (SELECT 1 FROM tooling_order_items x WHERE x.order_id = o.id AND x.result = 'cancelled')`, order)
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE tooling_orders SET task_id = NULL, cancelled_at = COALESCE(cancelled_at, NOW()), updated_at = NOW() WHERE id = $1::uuid`, order)
	return err
}

// undoStart: „zum Schärfen gegeben“ bzw. „versendet“ zurücknehmen. War es das letzte Werkzeug, endet der Auftrag samt Aufgabe.
func undoStart(ctx context.Context, tx pgx.Tx, event string) error {
	var order string
	err := tx.QueryRow(ctx, `UPDATE tooling_order_items SET result = 'undone' WHERE start_event_id = $1::uuid RETURNING order_id::text`, event).Scan(&order)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	// Zwei Werkzeuge desselben Auftrags gleichzeitig: Der zweite sieht erst nach dieser Sperre, dass keines mehr da ist
	if _, err := tx.Exec(ctx, `SELECT 1 FROM tooling_orders WHERE id = $1::uuid FOR UPDATE`, order); err != nil {
		return err
	}
	var task string
	err = tx.QueryRow(ctx, `UPDATE tooling_orders o SET cancelled_at = NOW(), updated_at = NOW() WHERE id = $1::uuid AND cancelled_at IS NULL
		AND NOT EXISTS (SELECT 1 FROM tooling_order_items x WHERE x.order_id = o.id AND x.result <> 'undone') RETURNING COALESCE(task_id::text, '')`, order).Scan(&task)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && task == "") {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE tasks SET status = 'resolved', resolution = 'Kein Werkzeug mehr im Schärfauftrag.', resolved_at = NOW(), updated_at = NOW()
		WHERE id = $1::uuid AND status NOT IN ('resolved', 'closed')`, task)
	return err
}

// undoEnd: ein Ergebnis zurücknehmen – der Posten ist wieder offen. Ohne Auftrag (Aufgabe gelöscht) geht das nicht mehr.
func undoEnd(ctx context.Context, tx pgx.Tx, event string) error {
	var gone bool
	err := tx.QueryRow(ctx, `SELECT o.cancelled_at IS NOT NULL OR (NOT o.external AND o.task_id IS NULL) FROM tooling_order_items x
		JOIN tooling_orders o ON o.id = x.order_id WHERE x.end_event_id = $1::uuid FOR UPDATE OF o`, event).Scan(&gone)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if gone {
		return refuse("Den Schärfauftrag dazu gibt es nicht mehr. Der Schritt lässt sich nicht mehr zurücknehmen.")
	}
	_, err = tx.Exec(ctx, `UPDATE tooling_order_items SET result = 'open', end_event_id = NULL WHERE end_event_id = $1::uuid`, event)
	return err
}

// OrderEdit: Angaben einer Sendung, die sich nachträglich ändern lassen. Stand = updated_at, wie es die Person gesehen hat.
type OrderEdit struct {
	ID, Stand, Tracking, Note string
	ExpectedOn                *time.Time
}

// EditOrder ändert erwartete Rückkehr, Sendungsnummer und Bemerkung.
func EditOrder(ctx context.Context, tx pgx.Tx, in OrderEdit) error {
	var stand string
	var sent time.Time
	var external, cancelled bool
	err := tx.QueryRow(ctx, `SELECT to_char(updated_at AT TIME ZONE 'UTC', 'YYYYMMDDHH24MISSUS'), sent_at, external, cancelled_at IS NOT NULL FROM tooling_orders WHERE id = $1::uuid FOR UPDATE`, in.ID).
		Scan(&stand, &sent, &external, &cancelled)
	if errors.Is(err, pgx.ErrNoRows) {
		return refuse("Diesen Auftrag gibt es nicht mehr.")
	}
	if err != nil {
		return err
	}
	if stand != in.Stand {
		return ErrStale
	}
	if cancelled {
		return refuse("Dieser Auftrag ist aufgehoben.")
	}
	var expected any
	if external && in.ExpectedOn != nil {
		day := in.ExpectedOn.Format(isoDay)
		if day < orderDay(sent) {
			return refuseAt("expected_on", "Die erwartete Rückkehr liegt vor dem Versand.")
		}
		expected = day
	}
	if !external {
		in.Tracking = ""
	}
	_, err = tx.Exec(ctx, `UPDATE tooling_orders SET expected_on = $2::date, tracking_no = $3, note = $4, updated_at = clock_timestamp() WHERE id = $1::uuid`,
		in.ID, expected, in.Tracking, in.Note)
	return err
}
