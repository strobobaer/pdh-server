package inventory

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// CampaignNotCovered: was die Inventur nicht erfasst – steht im Gesamtprotokoll.
const CampaignNotCovered = "Nicht erfasst sind ausgegebene Betriebsmittel (Betriebsmittelausgabe) und an Anlagen gebuchte Teile."

// CampaignReport ist der beim Beenden festgeschriebene Bericht (Gesamtprotokoll).
type CampaignReport struct {
	Number     string       `json:"number"`
	Title      string       `json:"title"`
	Stichtag   string       `json:"stichtag"`
	Threshold  float64      `json:"threshold"`
	Pct        float64      `json:"pct"`
	FinishedAt time.Time    `json:"finished_at"`
	FinishedBy string       `json:"finished_by"`
	NextDue    string       `json:"next_due"`
	RemindDays int          `json:"remind_days"`
	Incomplete bool         `json:"incomplete"`
	Hint       string       `json:"hint"` // Kontrolle der Zählung, keine Stichprobeninventur nach § 241 HGB
	NotCovered string       `json:"not_covered"`
	Parts      []ReportPart `json:"parts"`
}

// ReportPart: ein Teil im Gesamtprotokoll.
type ReportPart struct {
	Dept          string       `json:"dept"`
	Status        string       `json:"status"`
	Session       string       `json:"session,omitempty"`
	StartedAt     *time.Time   `json:"started_at,omitempty"`
	SubmittedAt   *time.Time   `json:"submitted_at,omitempty"`
	BookedAt      *time.Time   `json:"booked_at,omitempty"`
	OffWindow     bool         `json:"off_window,omitempty"`
	StartReason   string       `json:"start_reason,omitempty"`
	SkipReason    string       `json:"skip_reason,omitempty"`
	Returned      int          `json:"returned,omitempty"`
	DrawBase      int          `json:"draw_base"`
	DrawThreshold float64      `json:"draw_threshold"`
	DrawPct       float64      `json:"draw_pct"`
	Positions     int          `json:"positions"`
	Diffs         int          `json:"diffs"`
	DiffValue     float64      `json:"diff_value"`
	StichtagValue float64      `json:"stichtag_value"`
	NoProof       int          `json:"no_proof"` // Positionen ohne Buchungsnachweis
	Samples       []ReportSamp `json:"samples,omitempty"`
	Uncounted     []string     `json:"uncounted,omitempty"` // Lagerorte, die nicht gezählt wurden
	Items         []ReportItem `json:"items,omitempty"`
}

// ReportSamp: eine geprüfte Position.
type ReportSamp struct {
	Part, Node string
	Counted    float64
	Review     *float64
	Manual     bool
	Differs    bool
	Value      float64
}

// ReportItem: eine Position mit dem Bestand zum Stichtag.
type ReportItem struct {
	Part      string   `json:"part"`
	Node      string   `json:"node"`
	Counted   float64  `json:"counted"`
	CountedAt string   `json:"counted_at"`
	AtStich   float64  `json:"at_stichtag"`
	Price     *float64 `json:"price,omitempty"`
}

// FinishCampaign beendet die Gesamtinventur: ab dem Stichtag, wenn jeder Teil gebucht oder mit
// Begründung ausgelassen ist. Der nächste Termin ist Pflicht. Der Bericht wird festgeschrieben.
func (r *Repository) FinishCampaign(ctx context.Context, id, userID string, nextDue time.Time, remindDays int) (*CampaignReport, error) {
	if _, err := uuid.Parse(id); err != nil {
		return nil, errCampaignNotFound
	}
	if nextDue.IsZero() {
		return nil, stocktakeBad("Bitte den nächsten Termin eintragen.")
	}
	if remindDays < 0 || remindDays > 365 {
		return nil, stocktakeBad("Die Erinnerung muss zwischen 0 und 365 Tage vorher liegen.")
	}
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if err := lockStocktakeShared(ctx, tx); err != nil {
		return nil, err
	}
	var status string
	var stichtag time.Time
	var todayAfter, nextOK bool
	err = tx.QueryRow(ctx, `SELECT status, stichtag, pdh_local_day(now()) >= stichtag, $2::date > pdh_local_day(now())
		FROM inventory_campaigns WHERE id = $1::uuid FOR UPDATE`, id, nextDue.Format("2006-01-02")).Scan(&status, &stichtag, &todayAfter, &nextOK)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errCampaignNotFound
	}
	if err != nil {
		return nil, err
	}
	if status != "open" {
		return nil, errCampaignFinished
	}
	if !todayAfter {
		return nil, campaignConflict("Beenden geht erst ab dem Stichtag (" + stichtag.Format("02.01.2006") + ").")
	}
	if !nextOK {
		return nil, stocktakeBad("Der nächste Termin muss in der Zukunft liegen.")
	}
	var open int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM inventory_campaign_parts WHERE campaign_id = $1::uuid AND status NOT IN ('booked', 'skipped')`, id).Scan(&open); err != nil {
		return nil, err
	}
	if open > 0 {
		return nil, campaignConflict("Es sind noch " + strconv.Itoa(open) + " Teile weder gebucht noch ausgelassen.")
	}
	rep, err := buildCampaignReport(ctx, tx, id, userID, nextDue, remindDays)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(rep)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(raw)
	if _, err := tx.Exec(ctx, `UPDATE inventory_campaigns SET status = 'finished', finished_by = $2::uuid, finished_at = $3, next_due = $4::date,
		remind_days = $5, incomplete = $6, report = $7::jsonb, report_sha256 = $8 WHERE id = $1::uuid`,
		id, userID, rep.FinishedAt, nextDue.Format("2006-01-02"), remindDays, rep.Incomplete, string(raw), hex.EncodeToString(sum[:])); err != nil {
		return nil, err
	}
	if err := writeCampaignEvent(ctx, tx, id, "", "finished", userID, "", map[string]any{
		"next_due": nextDue.Format("2006-01-02"), "remind_days": remindDays, "incomplete": rep.Incomplete, "sha256": hex.EncodeToString(sum[:])}); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return rep, nil
}

func buildCampaignReport(ctx context.Context, tx pgx.Tx, id, userID string, nextDue time.Time, remindDays int) (*CampaignReport, error) {
	rep := &CampaignReport{NextDue: nextDue.Format("02.01.2006"), RemindDays: remindDays, NotCovered: CampaignNotCovered,
		Hint:       "Die Stichprobe ist eine Kontrolle der Zählung, keine Stichprobeninventur nach § 241 Abs. 1 HGB: Gezählt wurde jeweils alles.",
		FinishedAt: time.Now().UTC()}
	var stichtag time.Time
	if err := tx.QueryRow(ctx, `SELECT c.number, c.title, c.stichtag, c.value_threshold::float8, c.sample_pct::float8,
		COALESCE(NULLIF(btrim(concat_ws(' ', u.first_name, u.last_name)), ''), u.username, '')
		FROM inventory_campaigns c LEFT JOIN users u ON u.id = $2::uuid WHERE c.id = $1::uuid`, id, userID).
		Scan(&rep.Number, &rep.Title, &stichtag, &rep.Threshold, &rep.Pct, &rep.FinishedBy); err != nil {
		return nil, err
	}
	rep.Stichtag = stichtag.Format("02.01.2006")
	prows, err := tx.Query(ctx, `SELECT p.id::text, p.dept_name, p.status, COALESCE(p.start_reason, ''), COALESCE(p.skip_reason, ''),
		p.started_at, p.submitted_at, p.off_window, p.returned_count, COALESCE(p.draw_base, 0),
		COALESCE(p.draw_threshold, 0)::float8, COALESCE(p.draw_pct, 0)::float8
		FROM inventory_campaign_parts p WHERE p.campaign_id = $1::uuid ORDER BY (p.department_id IS NULL), lower(p.dept_name), p.id`, id)
	if err != nil {
		return nil, err
	}
	type pr struct {
		id string
		p  ReportPart
	}
	var parts []pr
	for prows.Next() {
		var x pr
		p := &x.p
		if err := prows.Scan(&x.id, &p.Dept, &p.Status, &p.StartReason, &p.SkipReason, &p.StartedAt, &p.SubmittedAt,
			&p.OffWindow, &p.Returned, &p.DrawBase, &p.DrawThreshold, &p.DrawPct); err != nil {
			prows.Close()
			return nil, err
		}
		parts = append(parts, x)
	}
	prows.Close()
	if err := prows.Err(); err != nil {
		return nil, err
	}
	for _, x := range parts {
		p := &x.p
		if p.Status == PartSkipped {
			rep.Incomplete = true
			rows, err := tx.Query(ctx, `SELECT n.name FROM inventory_campaign_part_nodes pn JOIN storage_nodes n ON n.id = pn.node_id
				WHERE pn.part_id = $1::uuid AND n.active ORDER BY n.name`, x.id)
			if err != nil {
				return nil, err
			}
			for rows.Next() {
				var n string
				if err := rows.Scan(&n); err != nil {
					rows.Close()
					return nil, err
				}
				p.Uncounted = append(p.Uncounted, n)
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return nil, err
			}
			rep.Parts = append(rep.Parts, *p)
			continue
		}
		var sid string
		if err := tx.QueryRow(ctx, `SELECT id::text, number, booked_at FROM inventory_sessions WHERE campaign_part_id = $1::uuid AND status::text = 'booked'
			ORDER BY created_at DESC LIMIT 1`, x.id).Scan(&sid, &p.Session, &p.BookedAt); err != nil {
			return nil, err
		}
		if err := fillPartReport(ctx, tx, p, x.id, sid, stichtag); err != nil {
			return nil, err
		}
		rep.Parts = append(rep.Parts, *p)
	}
	return rep, nil
}

func fillPartReport(ctx context.Context, tx pgx.Tx, p *ReportPart, partID, sessionID string, stichtag time.Time) error {
	rows, err := tx.Query(ctx, `SELECT sp.part_number || ' · ' || sp.name, n.name, i.counted_qty::float8, i.counted_at,
		i.expected_qty::float8, i.unit_price::float8,
		i.counted_qty::float8
		  + COALESCE((SELECT sum(m.qty_after - m.qty_before) FROM stock_movements m WHERE m.part_id = i.part_id AND m.storage_node_id = i.storage_node_id
		        AND m.stocktake_id IS DISTINCT FROM i.session_id AND m.created_at > i.counted_at
		        AND m.created_at < pdh_local_day_start($2::date + 1)), 0)::float8
		  - COALESCE((SELECT sum(m.qty_after - m.qty_before) FROM stock_movements m WHERE m.part_id = i.part_id AND m.storage_node_id = i.storage_node_id
		        AND m.stocktake_id IS DISTINCT FROM i.session_id AND m.created_at >= pdh_local_day_start($2::date + 1)
		        AND m.created_at <= i.counted_at), 0)::float8
		FROM inventory_session_items i JOIN spare_parts sp ON sp.id = i.part_id JOIN storage_nodes n ON n.id = i.storage_node_id
		WHERE i.session_id = $1::uuid AND i.part_id IS NOT NULL ORDER BY n.name, sp.part_number`, sessionID, stichtag.Format("2006-01-02"))
	if err != nil {
		return err
	}
	for rows.Next() {
		var it ReportItem
		var at *time.Time
		var expected float64
		var atStich float64
		if err := rows.Scan(&it.Part, &it.Node, &it.Counted, &at, &expected, &it.Price, &atStich); err != nil {
			rows.Close()
			return err
		}
		it.AtStich = atStich
		if at != nil {
			it.CountedAt = at.In(time.Local).Format("02.01.2006 15:04")
		}
		price := 0.0
		if it.Price != nil {
			price = *it.Price
		}
		p.Positions++
		p.StichtagValue += atStich * price
		if it.Counted != expected {
			p.Diffs++
			p.DiffValue += (it.Counted - expected) * price
		}
		p.Items = append(p.Items, it)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	srows, err := tx.Query(ctx, `SELECT sp.part_number || ' · ' || sp.name, n.name, i.counted_qty::float8, sm.review_qty::float8, sm.manual, sm.value::float8
		FROM inventory_campaign_samples sm JOIN inventory_session_items i ON i.id = sm.item_id
		JOIN spare_parts sp ON sp.id = i.part_id JOIN storage_nodes n ON n.id = i.storage_node_id
		WHERE sm.part_id = $1::uuid AND i.session_id = $2::uuid ORDER BY n.name, sp.part_number`, partID, sessionID)
	if err != nil {
		return err
	}
	defer srows.Close()
	for srows.Next() {
		var s ReportSamp
		if err := srows.Scan(&s.Part, &s.Node, &s.Counted, &s.Review, &s.Manual, &s.Value); err != nil {
			return err
		}
		p.Samples = append(p.Samples, s)
	}
	if err := srows.Err(); err != nil {
		return err
	}
	// Abweichung: Menge der Abteilung laut Zähleintrag vor der Prüfung gegen die Prüfmenge
	for i := range p.Samples {
		p.Samples[i].Differs = false
	}
	return fillSampleDiffs(ctx, tx, p, partID, sessionID)
}

// fillSampleDiffs: bei einer Abweichung hat die Prüfmenge die Menge der Abteilung ersetzt – der
// Zähleintrag mit Herkunft „review“ trägt die frühere Menge in seiner Spalte „seen_qty“.
func fillSampleDiffs(ctx context.Context, tx pgx.Tx, p *ReportPart, partID, sessionID string) error {
	rows, err := tx.Query(ctx, `SELECT sp.part_number || ' · ' || sp.name, n.name, e.seen_qty::float8
		FROM inventory_count_entries e JOIN inventory_session_items i ON i.id = e.item_id
		JOIN spare_parts sp ON sp.id = i.part_id JOIN storage_nodes n ON n.id = i.storage_node_id
		WHERE e.session_id = $1::uuid AND e.source = 'review'`, sessionID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var part, node string
		var before *float64
		if err := rows.Scan(&part, &node, &before); err != nil {
			return err
		}
		for i := range p.Samples {
			if p.Samples[i].Part == part && p.Samples[i].Node == node {
				p.Samples[i].Differs = true
				if before != nil {
					p.Samples[i].Counted = *before
				}
			}
		}
	}
	return rows.Err()
}

// StoredCampaignReport liest den festgeschriebenen Bericht und prüft die Prüfsumme.
func (r *Repository) StoredCampaignReport(ctx context.Context, id string) (rep *CampaignReport, sha string, valid bool, err error) {
	if _, e := uuid.Parse(id); e != nil {
		return nil, "", false, errCampaignNotFound
	}
	var raw []byte
	err = r.db.QueryRow(ctx, `SELECT report, COALESCE(report_sha256, '') FROM inventory_campaigns WHERE id = $1::uuid AND status = 'finished'`, id).Scan(&raw, &sha)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, "", false, errCampaignNotFound
	}
	if err != nil {
		return nil, "", false, err
	}
	rep = &CampaignReport{}
	if err = json.Unmarshal(raw, rep); err != nil {
		return nil, "", false, err
	}
	again, err := json.Marshal(rep)
	if err != nil {
		return nil, "", false, err
	}
	sum := sha256.Sum256(again)
	return rep, sha, hex.EncodeToString(sum[:]) == sha, nil
}

// DueCampaignReminders: beendete Gesamtinventuren, deren Termin in höchstens remind_days Tagen
// fällig ist, ohne neuere Gesamtinventur und ohne schon gesendete Erinnerung.
func (r *Repository) DueCampaignReminders(ctx context.Context) ([]*Campaign, error) {
	rows, err := r.db.Query(ctx, campaignSQL+` WHERE c.status = 'finished' AND c.next_due IS NOT NULL AND c.remind_sent_at IS NULL
		AND pdh_local_day(now()) >= c.next_due - c.remind_days
		AND NOT EXISTS (SELECT 1 FROM inventory_campaigns n WHERE n.created_at > c.finished_at)
		ORDER BY c.next_due`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Campaign
	for rows.Next() {
		c := &Campaign{}
		if err := rows.Scan(&c.ID, &c.Number, &c.Title, &c.Stichtag, &c.Threshold, &c.Pct, &c.Status, &c.CreatedBy,
			&c.CreatedAt, &c.FinishedBy, &c.FinishedAt, &c.NextDue, &c.RemindDays, &c.Incomplete, &c.ReportSHA); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// MarkCampaignReminded: die Erinnerung ist raus (nur einmal).
func (r *Repository) MarkCampaignReminded(ctx context.Context, id string) (bool, error) {
	tag, err := r.db.Exec(ctx, `UPDATE inventory_campaigns SET remind_sent_at = now() WHERE id = $1::uuid AND remind_sent_at IS NULL`, id)
	return tag.RowsAffected() == 1, err
}

// Campaigns: die Gesamtinventur (für die Oberfläche).
func (s *Service) Campaigns() *Repository { return s.repo }
