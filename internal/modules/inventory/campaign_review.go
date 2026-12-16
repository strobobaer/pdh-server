package inventory

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// ReviewRow: eine zu prüfende Position – blind: weder Soll noch die Menge der Abteilung.
type ReviewRow struct {
	SampleID, PartNumber, PartName, Unit, NodeID, NodeName string
	Manual                                                 bool
	ReviewQty                                              *float64
	ReviewedBy                                             string
	ReviewedAt                                             *time.Time
	OwnCount                                               bool // die Person hat diese Position selbst gezählt: sie prüft ein anderer
}

// ReviewList: die Stichprobe des Teils für den Prüfer.
func (r *Repository) ReviewList(ctx context.Context, partID, userID string) ([]ReviewRow, error) {
	rows, err := r.db.Query(ctx, `SELECT sm.id::text, p.part_number, p.name, COALESCE(p.unit, ''), n.id::text, n.name, sm.manual,
			sm.review_qty::float8, COALESCE(NULLIF(btrim(concat_ws(' ', u.first_name, u.last_name)), ''), u.username, ''), sm.reviewed_at,
			EXISTS (SELECT 1 FROM inventory_count_entries e WHERE e.item_id = i.id AND e.counted_by = $2::uuid AND e.source <> 'review')
		FROM inventory_campaign_samples sm
		JOIN inventory_session_items i ON i.id = sm.item_id
		JOIN inventory_sessions s ON s.id = i.session_id AND s.status::text = 'open'
		JOIN spare_parts p ON p.id = i.part_id
		JOIN storage_nodes n ON n.id = i.storage_node_id
		LEFT JOIN users u ON u.id = sm.reviewed_by
		WHERE sm.part_id = $1::uuid ORDER BY n.name, p.part_number, sm.id`, partID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ReviewRow
	for rows.Next() {
		var x ReviewRow
		if err := rows.Scan(&x.SampleID, &x.PartNumber, &x.PartName, &x.Unit, &x.NodeID, &x.NodeName, &x.Manual,
			&x.ReviewQty, &x.ReviewedBy, &x.ReviewedAt, &x.OwnCount); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// lockSubmittedSample sperrt Inventur, Teil und Stichprobe eines abgegebenen Teils.
func lockSubmittedSample(ctx context.Context, tx pgx.Tx, sampleID string) (partID, campaignID, itemID, sessionID string, err error) {
	if _, e := uuid.Parse(sampleID); e != nil {
		return "", "", "", "", campaignConflict("Die Position der Stichprobe gibt es nicht.")
	}
	err = tx.QueryRow(ctx, `SELECT sm.part_id::text, i.id::text, i.session_id::text FROM inventory_campaign_samples sm
		JOIN inventory_session_items i ON i.id = sm.item_id WHERE sm.id = $1::uuid`, sampleID).Scan(&partID, &itemID, &sessionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", "", "", campaignConflict("Die Position der Stichprobe gibt es nicht.")
	}
	if err != nil {
		return
	}
	if err = lockStocktakeShared(ctx, tx); err != nil {
		return
	}
	if err = lockOpenStocktake(ctx, tx, sessionID); err != nil {
		return
	}
	var st, cs string
	if st, cs, campaignID, err = lockCampaignPart(ctx, tx, partID); err != nil {
		return
	}
	if cs != "open" {
		err = errCampaignFinished
		return
	}
	if st != PartSubmitted {
		err = campaignConflict("Dieser Teil ist nicht zur Prüfung abgegeben.")
	}
	return
}

// ErrOwnCount: wer eine Position selbst gezählt hat, prüft sie nicht.
var ErrOwnCount error = &StocktakeError{http.StatusForbidden, "Diese Position hast du selbst gezählt – sie prüft eine andere Person."}

// SaveReview speichert die vom Prüfer gezählte Menge einer Position der Stichprobe. Sie gilt beim
// Buchen statt der Menge der Abteilung; beide stehen im Protokoll.
func (r *Repository) SaveReview(ctx context.Context, sampleID string, qty float64, userID string) error {
	if qty < 0 || qty > 1e9 {
		return stocktakeBad("Die Menge muss zwischen 0 und 1 Milliarde liegen.")
	}
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	partID, campaignID, itemID, _, err := lockSubmittedSample(ctx, tx, sampleID)
	if err != nil {
		return err
	}
	var own bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM inventory_count_entries e
		WHERE e.item_id = $1::uuid AND e.counted_by = $2::uuid AND e.source <> 'review')`, itemID, userID).Scan(&own); err != nil {
		return err
	}
	if own {
		return ErrOwnCount
	}
	if _, err := tx.Exec(ctx, `UPDATE inventory_campaign_samples SET review_qty = $2, reviewed_by = $3::uuid, reviewed_at = now() WHERE id = $1::uuid`,
		sampleID, qty, userID); err != nil {
		return err
	}
	if err := writeCampaignEvent(ctx, tx, campaignID, partID, "review_saved", userID, "",
		map[string]any{"sample_id": sampleID, "review_qty": qty}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// AddManualSample nimmt eine weitere Position von Hand in die Stichprobe (Position der Inventur
// des Teils; die Menge der Abteilung bleibt dem Prüfer verborgen).
func (r *Repository) AddManualSample(ctx context.Context, partID, itemID, userID string) error {
	if _, err := uuid.Parse(partID); err != nil {
		return errPartNotFound
	}
	sessionID, err := currentPartSession(ctx, r.db, partID)
	if err != nil {
		return err
	}
	if sessionID == "" {
		return campaignConflict("Dieser Teil ist nicht gestartet.")
	}
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := lockStocktakeShared(ctx, tx); err != nil {
		return err
	}
	if err := lockOpenStocktake(ctx, tx, sessionID); err != nil {
		return err
	}
	st, cs, campaignID, err := lockCampaignPart(ctx, tx, partID)
	if err != nil {
		return err
	}
	if cs != "open" {
		return errCampaignFinished
	}
	if st != PartSubmitted {
		return campaignConflict("Dieser Teil ist nicht zur Prüfung abgegeben.")
	}
	var expected, counted float64
	var price *float64
	var value float64
	err = tx.QueryRow(ctx, `SELECT i.expected_qty::float8, COALESCE(i.counted_qty, 0)::float8,
			CASE WHEN p.price > 0 THEN p.price::float8 END,
			(GREATEST(i.expected_qty, COALESCE(i.counted_qty, 0)) * COALESCE(NULLIF(p.price, 0), 0))::float8
		FROM inventory_session_items i JOIN spare_parts p ON p.id = i.part_id
		WHERE i.id = $1::uuid AND i.session_id = $2::uuid AND i.part_id IS NOT NULL`, itemID, sessionID).Scan(&expected, &counted, &price, &value)
	if errors.Is(err, pgx.ErrNoRows) {
		return campaignConflict("Die Position gehört nicht zu diesem Teil.")
	}
	if err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `INSERT INTO inventory_campaign_samples (part_id, item_id, manual, drawn_by, qty_expected, qty_counted, unit_price, value)
		VALUES ($1::uuid, $2::uuid, true, $3::uuid, $4, $5, $6, $7) ON CONFLICT (part_id, item_id) DO NOTHING`,
		partID, itemID, userID, expected, counted, price, value)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return campaignConflict("Die Position steht schon in der Stichprobe.")
	}
	if err := writeCampaignEvent(ctx, tx, campaignID, partID, "sample_added", userID, "", map[string]any{"item_id": itemID}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ReviewCandidate: eine Position, die der Prüfer von Hand dazunehmen kann (blind).
type ReviewCandidate struct{ ItemID, PartNumber, PartName, NodeName string }

// ReviewCandidates: Positionen mit Teil, die noch nicht in der Stichprobe stehen.
func (r *Repository) ReviewCandidates(ctx context.Context, partID, search string) ([]ReviewCandidate, error) {
	rows, err := r.db.Query(ctx, `SELECT i.id::text, p.part_number, p.name, n.name
		FROM inventory_session_items i
		JOIN inventory_sessions s ON s.id = i.session_id AND s.status::text = 'open' AND s.campaign_part_id = $1::uuid
		JOIN spare_parts p ON p.id = i.part_id JOIN storage_nodes n ON n.id = i.storage_node_id
		WHERE NOT EXISTS (SELECT 1 FROM inventory_campaign_samples sm WHERE sm.part_id = $1::uuid AND sm.item_id = i.id)
		  AND ($2 = '' OR p.part_number ILIKE '%' || $2 || '%' OR p.name ILIKE '%' || $2 || '%')
		ORDER BY p.part_number, n.name LIMIT 50`, partID, strings.TrimSpace(search))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ReviewCandidate
	for rows.Next() {
		var c ReviewCandidate
		if err := rows.Scan(&c.ItemID, &c.PartNumber, &c.PartName, &c.NodeName); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// ReturnCampaignPart gibt den Teil mit Begründung an die Abteilung zurück: die Prüfmengen verfallen
// (der Verlauf behält sie), dieselben Positionen werden erneut geprüft, die Abteilung zählt nach.
func (r *Repository) ReturnCampaignPart(ctx context.Context, partID, userID, reason string) error {
	reason, ok := stocktakeReason(reason)
	if !ok {
		return stocktakeBad("Zum Zurückgeben bitte einen Grund angeben (mindestens 10 Zeichen).")
	}
	if _, err := uuid.Parse(partID); err != nil {
		return errPartNotFound
	}
	sessionID, err := currentPartSession(ctx, r.db, partID)
	if err != nil {
		return err
	}
	if sessionID == "" {
		return campaignConflict("Dieser Teil ist nicht gestartet.")
	}
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := lockStocktakeShared(ctx, tx); err != nil {
		return err
	}
	if err := lockOpenStocktake(ctx, tx, sessionID); err != nil {
		return err
	}
	st, cs, campaignID, err := lockCampaignPart(ctx, tx, partID)
	if err != nil {
		return err
	}
	if cs != "open" {
		return errCampaignFinished
	}
	if st != PartSubmitted {
		return campaignConflict("Dieser Teil ist nicht zur Prüfung abgegeben.")
	}
	var had int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM inventory_campaign_samples WHERE part_id = $1::uuid AND review_qty IS NOT NULL`, partID).Scan(&had); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE inventory_campaign_samples SET review_qty = NULL, reviewed_by = NULL, reviewed_at = NULL WHERE part_id = $1::uuid`, partID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE inventory_campaign_parts SET status = 'counting', returned_count = returned_count + 1 WHERE id = $1::uuid`, partID); err != nil {
		return err
	}
	if err := writeCampaignEvent(ctx, tx, campaignID, partID, "part_returned", userID, reason, map[string]any{"reviews_dropped": had}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ── Einhängen in Buchen, Abbrechen, Stornieren ────────────────

// campaignBookPrepare: Aufruf von BookStocktakeSessionChecked unter der Inventursperre. Gehört die
// Inventur zu einem Teil, muss er abgegeben und die Stichprobe vollständig geprüft sein; die
// Prüfmengen ersetzen die Zählmengen (als Zähleintrag mit Herkunft „review“). Gibt die Kennung des
// Teils zurück ("" = Einzel-Inventur).
func campaignBookPrepare(ctx context.Context, tx pgx.Tx, sessionID, userID string) (string, error) {
	var partID *string
	if err := tx.QueryRow(ctx, `SELECT campaign_part_id::text FROM inventory_sessions WHERE id = $1::uuid`, sessionID).Scan(&partID); err != nil {
		return "", err
	}
	if partID == nil {
		return "", nil
	}
	st, cs, _, err := lockCampaignPart(ctx, tx, *partID)
	if err != nil {
		return "", err
	}
	if cs != "open" {
		return "", errCampaignFinished
	}
	if st != PartSubmitted {
		return "", campaignConflict("Dieser Teil der Gesamtinventur muss erst abgegeben und geprüft werden, bevor er sich buchen lässt.")
	}
	var open int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM inventory_campaign_samples sm JOIN inventory_session_items i ON i.id = sm.item_id
		WHERE sm.part_id = $1::uuid AND i.session_id = $2::uuid AND sm.review_qty IS NULL`, *partID, sessionID).Scan(&open); err != nil {
		return "", err
	}
	if open > 0 {
		return "", campaignConflict("Die Prüfung ist noch nicht abgeschlossen – es fehlen " + strconv.Itoa(open) + " Positionen der Stichprobe.")
	}
	rows, err := tx.Query(ctx, `SELECT sm.id::text, i.id::text, i.part_id::text, i.counted_qty::float8, sm.review_qty::float8, sm.reviewed_by::text
		FROM inventory_campaign_samples sm JOIN inventory_session_items i ON i.id = sm.item_id
		WHERE sm.part_id = $1::uuid AND i.session_id = $2::uuid AND sm.review_qty IS DISTINCT FROM i.counted_qty ORDER BY i.id`, *partID, sessionID)
	if err != nil {
		return "", err
	}
	type diff struct {
		sample, item, part, by string
		counted, review        float64
	}
	var diffs []diff
	for rows.Next() {
		var d diff
		if err := rows.Scan(&d.sample, &d.item, &d.part, &d.counted, &d.review, &d.by); err != nil {
			rows.Close()
			return "", err
		}
		diffs = append(diffs, d)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return "", err
	}
	for _, d := range diffs {
		if _, err := tx.Exec(ctx, `INSERT INTO inventory_count_entries (session_id, item_id, part_id, counted_qty, counted_by, counted_at, source, seen_qty, note)
			VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5::uuid, clock_timestamp(), 'review', $6, 'Prüfmenge des Inventurprüfers')`,
			sessionID, d.item, d.part, d.review, d.by, d.counted); err != nil {
			return "", err
		}
		if _, err := tx.Exec(ctx, `UPDATE inventory_session_items SET counted_qty = $2, counted_by = $3::uuid, counted_at = clock_timestamp() WHERE id = $1::uuid`,
			d.item, d.review, d.by); err != nil {
			return "", err
		}
	}
	if len(diffs) > 0 {
		if err := writeStocktakeEvent(ctx, tx, sessionID, "review_applied", userID, "", map[string]any{"positions": len(diffs)}); err != nil {
			return "", err
		}
	}
	return *partID, nil
}

// campaignBookDone: die Inventur des Teils ist gebucht.
func campaignBookDone(ctx context.Context, tx pgx.Tx, partID, userID string) error {
	var campaignID string
	if err := tx.QueryRow(ctx, `UPDATE inventory_campaign_parts SET status = 'booked' WHERE id = $1::uuid RETURNING campaign_id::text`, partID).Scan(&campaignID); err != nil {
		return err
	}
	return writeCampaignEvent(ctx, tx, campaignID, partID, "part_booked", userID, "", nil)
}

// campaignSessionEnded: die Inventur eines Teils wurde abgebrochen oder storniert – der Teil ist
// wieder offen (neu starten oder mit Grund auslassen). Nach dem Beenden der Gesamtinventur bleibt
// der Teil „gebucht“, der Verlauf hält den Nachtrag fest.
func campaignSessionEnded(ctx context.Context, tx pgx.Tx, sessionID, userID, kind, reason string) error {
	var partID, campaignID, campStatus, partStatus *string
	err := tx.QueryRow(ctx, `SELECT s.campaign_part_id::text, p.campaign_id::text, c.status, p.status
		FROM inventory_sessions s JOIN inventory_campaign_parts p ON p.id = s.campaign_part_id
		JOIN inventory_campaigns c ON c.id = p.campaign_id WHERE s.id = $1::uuid`, sessionID).Scan(&partID, &campaignID, &campStatus, &partStatus)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if *campStatus == "open" {
		if _, err := tx.Exec(ctx, `UPDATE inventory_campaign_parts SET status = 'planned', submitted_by = NULL, submitted_at = NULL,
			drawn_at = NULL, draw_threshold = NULL, draw_pct = NULL, draw_base = NULL WHERE id = $1::uuid`, *partID); err != nil {
			return err
		}
	}
	return writeCampaignEvent(ctx, tx, *campaignID, *partID, kind, userID, reason,
		map[string]any{"session_id": sessionID, "after_finish": *campStatus != "open"})
}

// BlindPartOf: ist die Inventur der abgegebene Teil einer Gesamtinventur und hat die Person nicht selbst
// gezählt? Dann bleibt für sie – falls sie dort prüfen darf – die Zählliste blind (Soll, Ist, Differenz).
// Liefert den Teil (nil = keine Blindheit nötig).
func (r *Repository) BlindPartOf(ctx context.Context, sessionID, userID string) (*CampaignPart, error) {
	var partID string
	err := r.db.QueryRow(ctx, `SELECT p.id::text FROM inventory_sessions s
		JOIN inventory_campaign_parts p ON p.id = s.campaign_part_id
		WHERE s.id = $1::uuid AND s.status::text = 'open' AND p.status = 'submitted'`, sessionID).Scan(&partID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	counters, err := stocktakeCounters(ctx, r.db, sessionID)
	if err != nil {
		return nil, err
	}
	for _, c := range counters {
		if strings.EqualFold(c.UserID, userID) {
			return nil, nil
		}
	}
	return r.GetCampaignPart(ctx, partID)
}

// NewSinceDraw: wie viele Positionen ab der damaligen Wertgrenze es jetzt mehr gibt als bei der Ziehung
// (Positionen, die nach einem Zurückgeben dazukamen). Sie stehen nicht in der Stichprobe.
func (r *Repository) NewSinceDraw(ctx context.Context, partID string) (int, error) {
	var n int
	err := r.db.QueryRow(ctx, `SELECT GREATEST(0, count(*) - COALESCE(max(p.draw_base), 0))::int
		FROM inventory_campaign_parts p JOIN inventory_sessions s ON s.campaign_part_id = p.id AND s.status::text = 'open'
		JOIN inventory_session_items i ON i.session_id = s.id AND i.part_id IS NOT NULL
		JOIN spare_parts sp ON sp.id = i.part_id
		WHERE p.id = $1::uuid AND p.drawn_at IS NOT NULL
		  AND GREATEST(i.expected_qty, COALESCE(i.counted_qty, 0)) * COALESCE(NULLIF(sp.price, 0), 0) >= COALESCE(p.draw_threshold, 0)`, partID).Scan(&n)
	return n, err
}
