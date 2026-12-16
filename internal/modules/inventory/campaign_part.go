package inventory

import (
	"context"
	"errors"
	"math/rand/v2"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// lockCampaignPart sperrt den Teil und nennt seinen Zustand. Aufrufer mit offener Inventur sperren
// diese vorher (Reihenfolge Inventur, Teil).
func lockCampaignPart(ctx context.Context, tx pgx.Tx, partID string) (status, campaignStatus, campaignID string, err error) {
	err = tx.QueryRow(ctx, `SELECT p.status, c.status, p.campaign_id::text FROM inventory_campaign_parts p
		JOIN inventory_campaigns c ON c.id = p.campaign_id WHERE p.id = $1::uuid FOR UPDATE OF p`, partID).
		Scan(&status, &campaignStatus, &campaignID)
	if errors.Is(err, pgx.ErrNoRows) {
		err = errPartNotFound
	}
	return
}

// currentPartSession: die offene Inventur eines Teils ("" = keine).
func currentPartSession(ctx context.Context, q rangeQuerier, partID string) (string, error) {
	var id string
	err := q.QueryRow(ctx, `SELECT id::text FROM inventory_sessions WHERE campaign_part_id = $1::uuid AND status::text = 'open'
		ORDER BY created_at DESC LIMIT 1`, partID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// ensureCountable: ein abgegebener Teil lässt sich nicht mehr zählen oder ergänzen. Aufruf in der
// Transaktion der Inventur (sie ist gesperrt, ein Abgeben läuft also nicht dazwischen).
func ensureCountable(ctx context.Context, tx pgx.Tx, sessionID string) error {
	var status *string
	if err := tx.QueryRow(ctx, `SELECT p.status FROM inventory_sessions s
		LEFT JOIN inventory_campaign_parts p ON p.id = s.campaign_part_id WHERE s.id = $1::uuid`, sessionID).Scan(&status); err != nil {
		return err
	}
	if status != nil && *status != PartCounting {
		return campaignConflict("Dieser Teil der Gesamtinventur ist abgegeben – es lässt sich nichts mehr zählen.")
	}
	return nil
}

// StartCampaignPart startet den Teil: legt die Inventur über die Orte des Zuschnitts an (das Soll
// wird erst jetzt festgehalten) und sperrt sie. Liegt der Stichtag mehr als 10 Tage entfernt, braucht
// der Start eine Begründung. check prüft die Rechte an allen Orten und läuft vor der Sperre.
func (r *Repository) StartCampaignPart(ctx context.Context, partID, userID, reason string, check func(nodeIDs []string, departmentID *string) error) (string, error) {
	if check == nil {
		return "", errors.New("Teil starten: Prüfung der Rechte fehlt")
	}
	if _, err := uuid.Parse(partID); err != nil {
		return "", errPartNotFound
	}
	part, err := r.GetCampaignPart(ctx, partID)
	if err != nil {
		return "", err
	}
	ids, err := r.PartNodeIDs(ctx, partID)
	if err != nil {
		return "", err
	}
	if err := check(ids, part.DepartmentID); err != nil {
		return "", err
	}
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, stocktakeLockName); err != nil {
		return "", err
	}
	status, campStatus, campaignID, err := lockCampaignPart(ctx, tx, partID)
	if err != nil {
		return "", err
	}
	if campStatus != "open" {
		return "", errCampaignFinished
	}
	if status != PartPlanned {
		return "", campaignConflict("Dieser Teil ist schon gestartet oder abgeschlossen.")
	}
	var days int
	if err := tx.QueryRow(ctx, `SELECT abs(pdh_local_day(now()) - c.stichtag) FROM inventory_campaigns c WHERE c.id = $1::uuid`, campaignID).Scan(&days); err != nil {
		return "", err
	}
	off := days > CampaignWindowDays
	reason = strings.TrimSpace(reason)
	if off {
		var ok bool
		if reason, ok = stocktakeReason(reason); !ok {
			return "", stocktakeBad("Der Stichtag liegt mehr als 10 Tage entfernt – bitte eine Begründung angeben (mindestens 10 Zeichen).")
		}
	}
	// aktuelle Orte des Zuschnitts mit Blatt-Kennzeichen (nur aktive Orte werden gezählt)
	rows, err := tx.Query(ctx, `SELECT n.id::text, n.name, n.active,
			n.active AND NOT EXISTS (SELECT 1 FROM storage_nodes c WHERE c.parent_id = n.id AND c.active = true)
		FROM inventory_campaign_part_nodes pn JOIN storage_nodes n ON n.id = pn.node_id WHERE pn.part_id = $1::uuid ORDER BY n.id`, partID)
	if err != nil {
		return "", err
	}
	type node struct {
		id, name     string
		active, leaf bool
	}
	var nodes []node
	for rows.Next() {
		var n node
		if err := rows.Scan(&n.id, &n.name, &n.active, &n.leaf); err != nil {
			rows.Close()
			return "", err
		}
		nodes = append(nodes, n)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return "", err
	}
	for _, n := range nodes { // Ort in einer anderen offenen Inventur: nennen
		var number string
		err := tx.QueryRow(ctx, `SELECT s.number FROM inventory_sessions s WHERE s.id = pdh_open_stocktake_for($1::uuid)`, n.id).Scan(&number)
		if err == nil {
			return "", campaignConflict("Der Lagerort „" + n.name + "“ ist schon in der offenen Inventur " + number + " – bitte erst diese buchen oder abbrechen.")
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return "", err
		}
	}
	var activeIDs []string
	for _, n := range nodes {
		if n.active {
			activeIDs = append(activeIDs, n.id)
		}
	}
	stock := map[string][]*StocktakeItem{}
	if len(activeIDs) > 0 {
		srows, err := tx.Query(ctx, `SELECT storage_node_id::text, part_id::text, qty FROM spare_part_stock
			WHERE storage_node_id = ANY($1::uuid[]) AND qty <> 0 ORDER BY storage_node_id, part_id`, activeIDs)
		if err != nil {
			return "", err
		}
		for srows.Next() {
			it := &StocktakeItem{}
			if err := srows.Scan(&it.StorageNodeID, &it.PartID, &it.ExpectedQty); err != nil {
				srows.Close()
				return "", err
			}
			stock[it.StorageNodeID] = append(stock[it.StorageNodeID], it)
		}
		srows.Close()
		if err := srows.Err(); err != nil {
			return "", err
		}
	}
	var items []*StocktakeItem
	for _, n := range nodes {
		if !n.active {
			continue
		}
		rs := stock[n.id]
		if len(rs) == 0 && n.leaf {
			rs = []*StocktakeItem{{StorageNodeID: n.id}}
		}
		items = append(items, rs...)
	}
	anchor := ids[0]
	if len(activeIDs) > 0 {
		anchor = activeIDs[0]
	}
	var sessionID string
	if err := tx.QueryRow(ctx, `INSERT INTO inventory_sessions (id, from_node_id, to_node_id, status, created_by, campaign_part_id)
		VALUES (pdh_uuid_v7(), $1::uuid, $1::uuid, 'open', $2::uuid, $3::uuid) RETURNING id::text`, anchor, userID, partID).Scan(&sessionID); err != nil {
		return "", err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO inventory_session_nodes (session_id, node_id)
		SELECT $1::uuid, x FROM unnest($2::uuid[]) x ON CONFLICT DO NOTHING`, sessionID, ids); err != nil {
		return "", err
	}
	for _, it := range items {
		if _, err := tx.Exec(ctx, `INSERT INTO inventory_session_items (id, session_id, storage_node_id, part_id, expected_qty)
			VALUES (pdh_uuid_v7(), $1::uuid, $2::uuid, $3::uuid, $4)`, sessionID, it.StorageNodeID, it.PartID, it.ExpectedQty); err != nil {
			return "", err
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE inventory_campaign_parts SET status = 'counting', started_by = $2::uuid, started_at = now(),
		start_reason = NULLIF($3, ''), off_window = $4, drawn_at = NULL, draw_threshold = NULL, draw_pct = NULL, draw_base = NULL,
		submitted_by = NULL, submitted_at = NULL WHERE id = $1::uuid`, partID, userID, reason, off); err != nil {
		return "", err
	}
	if err := writeCampaignEvent(ctx, tx, campaignID, partID, "part_started", userID, reason,
		map[string]any{"session_id": sessionID, "positions": len(items), "off_window": off, "days": days}); err != nil {
		return "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	return sessionID, nil
}

// SkipCampaignPart lässt einen nicht gestarteten Teil mit Begründung aus.
func (r *Repository) SkipCampaignPart(ctx context.Context, partID, userID, reason string) error {
	reason, ok := stocktakeReason(reason)
	if !ok {
		return stocktakeBad("Zum Auslassen bitte einen Grund angeben (mindestens 10 Zeichen).")
	}
	if _, err := uuid.Parse(partID); err != nil {
		return errPartNotFound
	}
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := lockStocktakeShared(ctx, tx); err != nil {
		return err
	}
	status, campStatus, campaignID, err := lockCampaignPart(ctx, tx, partID)
	if err != nil {
		return err
	}
	if campStatus != "open" {
		return errCampaignFinished
	}
	if status != PartPlanned {
		return campaignConflict("Ausgelassen werden kann nur ein Teil, der noch nicht gestartet ist (eine laufende Inventur vorher abbrechen).")
	}
	if _, err := tx.Exec(ctx, `UPDATE inventory_campaign_parts SET status = 'skipped', skip_reason = $2, skipped_by = $3::uuid, skipped_at = now()
		WHERE id = $1::uuid`, partID, reason, userID); err != nil {
		return err
	}
	if err := writeCampaignEvent(ctx, tx, campaignID, partID, "part_skipped", userID, reason, nil); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ReopenCampaignPart nimmt einen ausgelassenen Teil wieder auf (er ist danach wieder „geplant“).
func (r *Repository) ReopenCampaignPart(ctx context.Context, partID, userID string) error {
	if _, err := uuid.Parse(partID); err != nil {
		return errPartNotFound
	}
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	status, campStatus, campaignID, err := lockCampaignPart(ctx, tx, partID)
	if err != nil {
		return err
	}
	if campStatus != "open" {
		return errCampaignFinished
	}
	if status != PartSkipped {
		return campaignConflict("Dieser Teil ist nicht ausgelassen.")
	}
	if _, err := tx.Exec(ctx, `UPDATE inventory_campaign_parts SET status = 'planned', skip_reason = NULL, skipped_by = NULL, skipped_at = NULL
		WHERE id = $1::uuid`, partID); err != nil {
		return err
	}
	if err := writeCampaignEvent(ctx, tx, campaignID, partID, "part_unskipped", userID, "", nil); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// SubmitCampaignPart gibt den Teil ab: alles gezählt, alle Zählenden haben bestätigt (oder es gibt
// einen Ausnahmegrund). Danach lässt sich nicht mehr zählen; die Stichprobe wird genau einmal gelost.
func (r *Repository) SubmitCampaignPart(ctx context.Context, partID, userID, exceptReason string) error {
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
	status, campStatus, campaignID, err := lockCampaignPart(ctx, tx, partID)
	if err != nil {
		return err
	}
	if campStatus != "open" {
		return errCampaignFinished
	}
	if status != PartCounting {
		return campaignConflict("Dieser Teil ist schon abgegeben.")
	}
	items, err := lockStocktakeItems(ctx, tx, sessionID)
	if err != nil {
		return err
	}
	for _, it := range items {
		if it.CountedQty == nil {
			return stocktakeBad("Es sind noch nicht alle Positionen gezählt worden.")
		}
		if it.PartID == nil && *it.CountedQty != 0 {
			return stocktakeBad("An einem Lagerort wurde eine Menge ohne Ersatzteil gezählt – bitte ein Teil zuordnen oder 0 eintragen.")
		}
	}
	counters, err := stocktakeCounters(ctx, tx, sessionID)
	if err != nil {
		return err
	}
	var names, missing []string
	for _, c := range counters {
		if !c.Confirmed {
			names, missing = append(names, c.Name), append(missing, c.UserID)
		}
	}
	if len(missing) > 0 {
		reason, ok := stocktakeReason(exceptReason)
		if !ok {
			return &StocktakeUnconfirmedError{Names: names}
		}
		if err := writeStocktakeEvent(ctx, tx, sessionID, "submit_unconfirmed", userID, reason, map[string]any{"missing": missing, "names": names}); err != nil {
			return err
		}
	}
	var threshold, pct float64
	if err := tx.QueryRow(ctx, `SELECT value_threshold::float8, sample_pct::float8 FROM inventory_campaigns WHERE id = $1::uuid`, campaignID).Scan(&threshold, &pct); err != nil {
		return err
	}
	// Gelost wird genau einmal: nach dem Zurückgeben bleiben die gezogenen Positionen.
	var alreadyDrawn bool
	if err := tx.QueryRow(ctx, `SELECT drawn_at IS NOT NULL FROM inventory_campaign_parts WHERE id = $1::uuid`, partID).Scan(&alreadyDrawn); err != nil {
		return err
	}
	var drawn, base int
	if !alreadyDrawn {
		if drawn, base, err = drawSample(ctx, tx, partID, sessionID, userID, threshold, pct); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE inventory_campaign_parts SET status = 'submitted', submitted_by = $2::uuid, submitted_at = now(),
		drawn_at = COALESCE(drawn_at, now()), draw_threshold = COALESCE(draw_threshold, $3), draw_pct = COALESCE(draw_pct, $4),
		draw_base = COALESCE(draw_base, $5) WHERE id = $1::uuid`, partID, userID, threshold, pct, base); err != nil {
		return err
	}
	if err := writeCampaignEvent(ctx, tx, campaignID, partID, "part_submitted", userID, strings.TrimSpace(exceptReason),
		map[string]any{"session_id": sessionID, "positions": len(items), "unconfirmed": len(missing)}); err != nil {
		return err
	}
	if alreadyDrawn {
		return tx.Commit(ctx)
	}
	if err := writeCampaignEvent(ctx, tx, campaignID, partID, "sample_drawn", userID, "",
		map[string]any{"threshold": threshold, "pct": pct, "base": base, "drawn": drawn}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// drawSample lost die Stichprobe: der Anteil der Positionen mit Wert ab der Wertgrenze, aufgerundet
// (mindestens eine, wenn es solche gibt und der Anteil über 0 liegt). Wert = die größere Menge aus Soll
// und gezählt mal Stammpreis; Teile ohne Preis gelten als 0 €. Gibt Anzahl der Gezogenen und die
// Grundmenge zurück.
func drawSample(ctx context.Context, tx pgx.Tx, partID, sessionID, userID string, threshold, pct float64) (drawn, base int, err error) {
	type pos struct {
		item              string
		expected, counted float64
		price             *float64
		value             float64
	}
	rows, err := tx.Query(ctx, `SELECT i.id::text, i.expected_qty::float8, i.counted_qty::float8,
			CASE WHEN p.price > 0 THEN p.price::float8 END,
			(GREATEST(i.expected_qty, i.counted_qty) * COALESCE(NULLIF(p.price, 0), 0))::float8
		FROM inventory_session_items i JOIN spare_parts p ON p.id = i.part_id
		WHERE i.session_id = $1::uuid AND i.part_id IS NOT NULL ORDER BY i.id`, sessionID)
	if err != nil {
		return 0, 0, err
	}
	var eligible []pos
	for rows.Next() {
		var p pos
		if err := rows.Scan(&p.item, &p.expected, &p.counted, &p.price, &p.value); err != nil {
			rows.Close()
			return 0, 0, err
		}
		if p.value >= threshold {
			eligible = append(eligible, p)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, 0, err
	}
	base = len(eligible)
	n := 0
	if base > 0 && pct > 0 {
		n = (base*pctHundredths(pct) + 9999) / 10000
		n = max(1, min(n, base))
	}
	rand.Shuffle(len(eligible), func(a, b int) { eligible[a], eligible[b] = eligible[b], eligible[a] })
	for _, p := range eligible[:n] {
		if _, err := tx.Exec(ctx, `INSERT INTO inventory_campaign_samples (part_id, item_id, drawn_by, qty_expected, qty_counted, unit_price, value)
			VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5, $6, $7)`, partID, p.item, userID, p.expected, p.counted, p.price, p.value); err != nil {
			return 0, 0, err
		}
	}
	return n, base, nil
}
