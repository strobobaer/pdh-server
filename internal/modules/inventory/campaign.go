// Gesamtinventur: eine Klammer mit einem Teil je Abteilung (Entwurf
// docs/superpowers/specs/2026-12-14-gesamtinventur-design.md, Migration 346).
//
// Ein Teil ist eine Inventur wie bisher (inventory_sessions mit campaign_part_id); Sperre, Buchung,
// Protokoll und Siegel bleiben dort. Die Klammer fügt nur Zuschnitt, Abgeben, Stichprobe, Stichtag
// und das Gesamtprotokoll hinzu. Sperrreihenfolge: Inventursperre, Inventur (Sitzung), Teil, Zeilen.
package inventory

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Zustände eines Teils.
const (
	PartPlanned   = "planned"   // noch nicht gestartet
	PartCounting  = "counting"  // die Abteilung zählt
	PartSubmitted = "submitted" // abgegeben, der Prüfer prüft
	PartBooked    = "booked"    // gebucht
	PartSkipped   = "skipped"   // mit Begründung ausgelassen
)

// CampaignWindowDays: so viele Tage vor oder nach dem Stichtag gilt eine Zählung als zeitnah.
const CampaignWindowDays = 10

// Campaign: eine Gesamtinventur.
type Campaign struct {
	ID, Number, Title string
	Stichtag          time.Time
	Threshold, Pct    float64
	Status            string // open | finished
	CreatedBy         string
	CreatedAt         time.Time
	FinishedBy        *string
	FinishedAt        *time.Time
	NextDue           *time.Time
	RemindDays        int
	Incomplete        bool
	ReportSHA         string
}

// CampaignPart: der Teil einer Abteilung.
type CampaignPart struct {
	ID, CampaignID           string
	DepartmentID             *string
	DeptName, Status         string
	SessionID, SessionNumber string // aktuelle Inventur des Teils ("" = keine)
	Nodes                    int
	StartReason, SkipReason  string
	SubmittedAt              *time.Time
	Returned                 int
	Drawn                    bool
	DrawBase, DrawN          int
	SampleDone               int
	OffWindow                bool
}

// CampaignEvent: ein Eintrag im Verlauf.
type CampaignEvent struct {
	Kind, UserName, Reason string
	PartID                 string
	At                     time.Time
	Details                map[string]any
}

func campaignConflict(msg string) error { return &StocktakeError{http.StatusConflict, msg} }

var (
	errCampaignNotFound error = &StocktakeError{http.StatusNotFound, "Gesamtinventur nicht gefunden"}
	errPartNotFound     error = &StocktakeError{http.StatusNotFound, "Teil der Gesamtinventur nicht gefunden"}
	errCampaignFinished error = campaignConflict("Die Gesamtinventur ist beendet.")
)

const campaignSQL = `SELECT c.id::text, c.number, c.title, c.stichtag, c.value_threshold::float8, c.sample_pct::float8,
	c.status, c.created_by::text, c.created_at, c.finished_by::text, c.finished_at, c.next_due, c.remind_days,
	c.incomplete, COALESCE(c.report_sha256, '') FROM inventory_campaigns c`

func scanCampaign(row pgx.Row) (*Campaign, error) {
	c := &Campaign{}
	err := row.Scan(&c.ID, &c.Number, &c.Title, &c.Stichtag, &c.Threshold, &c.Pct, &c.Status, &c.CreatedBy,
		&c.CreatedAt, &c.FinishedBy, &c.FinishedAt, &c.NextDue, &c.RemindDays, &c.Incomplete, &c.ReportSHA)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errCampaignNotFound
	}
	return c, err
}

func writeCampaignEvent(ctx context.Context, tx pgx.Tx, campaignID, partID, kind, userID, reason string, details map[string]any) error {
	if details == nil {
		details = map[string]any{}
	}
	raw, err := json.Marshal(details)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO inventory_campaign_events (campaign_id, part_id, kind, user_id, reason, details)
		VALUES ($1::uuid, NULLIF($2, '')::uuid, $3, NULLIF($4, '')::uuid, NULLIF($5, ''), $6::jsonb)`,
		campaignID, partID, kind, userID, reason, string(raw))
	return err
}

// pctHundredths: Anteil in Hundertstel Prozent (ganzzahlig rechnen, nie mit Gleitkomma aufrunden).
func pctHundredths(pct float64) int { return int(pct*100 + 0.5) }

func checkCampaignSettings(threshold, pct float64) error {
	if threshold < 0 || threshold > 1e9 {
		return stocktakeBad("Die Wertgrenze muss zwischen 0 und 1 Milliarde Euro liegen.")
	}
	if pct < 0 || pct > 100 {
		return stocktakeBad("Der Anteil muss zwischen 0 und 100 Prozent liegen.")
	}
	return nil
}

// CreateCampaign legt die Gesamtinventur an und hält den Zuschnitt fest: ein Teil je wirksamer
// Abteilung der Lagerorte (ein Unterort mit eigener Abteilung gehört zu dieser), dazu ein Teil
// „ohne Abteilung“. Noch ist nichts gesperrt.
func (r *Repository) CreateCampaign(ctx context.Context, title string, stichtag time.Time, threshold, pct float64, userID string) (*Campaign, error) {
	title = strings.TrimSpace(title)
	if title == "" || utf8.RuneCountInString(title) > 200 {
		return nil, stocktakeBad("Bitte eine Bezeichnung angeben (höchstens 200 Zeichen).")
	}
	if stichtag.IsZero() {
		return nil, stocktakeBad("Bitte einen Stichtag angeben.")
	}
	if err := checkCampaignSettings(threshold, pct); err != nil {
		return nil, err
	}
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	rows, err := tx.Query(ctx, `SELECT n.id::text, COALESCE(sd.department_id::text, ''), COALESCE(d.name, ''), n.active
		FROM storage_nodes n
		LEFT JOIN storage_department sd ON sd.storage_node_id = n.id
		LEFT JOIN departments d ON d.id = sd.department_id
		ORDER BY n.id`)
	if err != nil {
		return nil, err
	}
	type group struct {
		name   string
		nodes  []string
		active bool
	}
	groups := map[string]*group{}
	var order []string
	for rows.Next() {
		var id, dept, name string
		var active bool
		if err := rows.Scan(&id, &dept, &name, &active); err != nil {
			rows.Close()
			return nil, err
		}
		g := groups[dept]
		if g == nil {
			g = &group{name: name}
			groups[dept], order = g, append(order, dept)
		}
		g.nodes, g.active = append(g.nodes, id), g.active || active
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	slices.SortFunc(order, func(a, b string) int { // „ohne Abteilung“ zuletzt, sonst nach Name
		switch {
		case a == "" && b != "":
			return 1
		case b == "" && a != "":
			return -1
		}
		return strings.Compare(strings.ToLower(groups[a].name), strings.ToLower(groups[b].name))
	})
	var useful []string
	for _, k := range order {
		if groups[k].active {
			useful = append(useful, k)
		}
	}
	if len(useful) == 0 {
		return nil, stocktakeBad("Es gibt keine Lagerorte, die sich zählen lassen.")
	}
	var id string
	if err := tx.QueryRow(ctx, `INSERT INTO inventory_campaigns (number, title, stichtag, value_threshold, sample_pct, created_by)
		VALUES ('GI-' || to_char(pdh_local_day(now()), 'YYYY') || '-' || lpad(nextval('inventory_campaign_seq')::text, 3, '0'),
		        $1, $2::date, $3, $4, $5::uuid) RETURNING id::text`,
		title, stichtag.Format("2006-01-02"), threshold, pct, userID).Scan(&id); err != nil {
		return nil, err
	}
	for _, k := range useful {
		g := groups[k]
		name := g.name
		if k == "" {
			name = "ohne Abteilung"
		}
		var pid string
		if err := tx.QueryRow(ctx, `INSERT INTO inventory_campaign_parts (campaign_id, department_id, dept_name)
			VALUES ($1::uuid, NULLIF($2, '')::uuid, $3) RETURNING id::text`, id, k, name).Scan(&pid); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO inventory_campaign_part_nodes (part_id, node_id)
			SELECT $1::uuid, x FROM unnest($2::uuid[]) x`, pid, g.nodes); err != nil {
			return nil, err
		}
	}
	if err := writeCampaignEvent(ctx, tx, id, "", "created", userID, "", map[string]any{
		"stichtag": stichtag.Format("2006-01-02"), "threshold": threshold, "pct": pct, "parts": len(useful)}); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return r.GetCampaign(ctx, id)
}

func (r *Repository) GetCampaign(ctx context.Context, id string) (*Campaign, error) {
	if _, err := uuid.Parse(id); err != nil {
		return nil, errCampaignNotFound
	}
	return scanCampaign(r.db.QueryRow(ctx, campaignSQL+` WHERE c.id = $1::uuid`, id))
}

// ListCampaigns: alle Gesamtinventuren, neueste zuerst.
func (r *Repository) ListCampaigns(ctx context.Context) ([]*Campaign, error) {
	rows, err := r.db.Query(ctx, campaignSQL+` ORDER BY c.created_at DESC, c.id`)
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

const campaignPartSQL = `SELECT p.id::text, p.campaign_id::text, p.department_id::text, p.dept_name, p.status,
	COALESCE(cur.id::text, ''), COALESCE(cur.number, ''),
	(SELECT count(*) FROM inventory_campaign_part_nodes pn WHERE pn.part_id = p.id),
	COALESCE(p.start_reason, ''), COALESCE(p.skip_reason, ''), p.submitted_at, p.returned_count,
	p.drawn_at IS NOT NULL, COALESCE(p.draw_base, 0),
	(SELECT count(*) FROM inventory_campaign_samples sm JOIN inventory_session_items i ON i.id = sm.item_id
	   WHERE sm.part_id = p.id AND i.session_id = cur.id),
	(SELECT count(*) FROM inventory_campaign_samples sm JOIN inventory_session_items i ON i.id = sm.item_id
	   WHERE sm.part_id = p.id AND i.session_id = cur.id AND sm.review_qty IS NOT NULL),
	p.off_window
	FROM inventory_campaign_parts p
	LEFT JOIN LATERAL (SELECT s.id, s.number FROM inventory_sessions s
	                    WHERE s.campaign_part_id = p.id AND s.status::text IN ('open', 'booked', 'reversed')
	                    ORDER BY s.created_at DESC LIMIT 1) cur ON true`

func scanCampaignPart(row pgx.Row) (*CampaignPart, error) {
	p := &CampaignPart{}
	err := row.Scan(&p.ID, &p.CampaignID, &p.DepartmentID, &p.DeptName, &p.Status, &p.SessionID, &p.SessionNumber,
		&p.Nodes, &p.StartReason, &p.SkipReason, &p.SubmittedAt, &p.Returned, &p.Drawn, &p.DrawBase, &p.DrawN,
		&p.SampleDone, &p.OffWindow)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errPartNotFound
	}
	return p, err
}

func (r *Repository) GetCampaignPart(ctx context.Context, partID string) (*CampaignPart, error) {
	if _, err := uuid.Parse(partID); err != nil {
		return nil, errPartNotFound
	}
	return scanCampaignPart(r.db.QueryRow(ctx, campaignPartSQL+` WHERE p.id = $1::uuid`, partID))
}

// CampaignParts: die Teile einer Gesamtinventur (nach Abteilung, „ohne Abteilung“ zuletzt).
func (r *Repository) CampaignParts(ctx context.Context, campaignID string) ([]*CampaignPart, error) {
	rows, err := r.db.Query(ctx, campaignPartSQL+` WHERE p.campaign_id = $1::uuid ORDER BY (p.department_id IS NULL), lower(p.dept_name), p.id`, campaignID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*CampaignPart
	for rows.Next() {
		p := &CampaignPart{}
		if err := rows.Scan(&p.ID, &p.CampaignID, &p.DepartmentID, &p.DeptName, &p.Status, &p.SessionID, &p.SessionNumber,
			&p.Nodes, &p.StartReason, &p.SkipReason, &p.SubmittedAt, &p.Returned, &p.Drawn, &p.DrawBase, &p.DrawN,
			&p.SampleDone, &p.OffWindow); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// PartNodeIDs: die Lagerorte des Zuschnitts.
func (r *Repository) PartNodeIDs(ctx context.Context, partID string) ([]string, error) {
	rows, err := r.db.Query(ctx, `SELECT node_id::text FROM inventory_campaign_part_nodes WHERE part_id = $1::uuid ORDER BY 1`, partID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// CampaignEvents: der Verlauf, ältester zuerst.
func (r *Repository) CampaignEvents(ctx context.Context, campaignID string) ([]CampaignEvent, error) {
	rows, err := r.db.Query(ctx, `SELECT e.kind, COALESCE(NULLIF(btrim(concat_ws(' ', u.first_name, u.last_name)), ''), u.username, ''),
		COALESCE(e.reason, ''), COALESCE(e.part_id::text, ''), e.created_at, e.details
		FROM inventory_campaign_events e LEFT JOIN users u ON u.id = e.user_id
		WHERE e.campaign_id = $1::uuid ORDER BY e.created_at, e.id`, campaignID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CampaignEvent
	for rows.Next() {
		var ev CampaignEvent
		var raw []byte
		if err := rows.Scan(&ev.Kind, &ev.UserName, &ev.Reason, &ev.PartID, &ev.At, &raw); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(raw, &ev.Details)
		out = append(out, ev)
	}
	return out, rows.Err()
}

// UpdateCampaignSettings ändert Wertgrenze und Anteil – nur solange noch kein Teil abgegeben ist.
func (r *Repository) UpdateCampaignSettings(ctx context.Context, id string, threshold, pct float64, userID string) error {
	if err := checkCampaignSettings(threshold, pct); err != nil {
		return err
	}
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var oldT, oldP float64
	var status string
	if err := tx.QueryRow(ctx, `SELECT status, value_threshold::float8, sample_pct::float8 FROM inventory_campaigns
		WHERE id = $1::uuid FOR UPDATE`, id).Scan(&status, &oldT, &oldP); errors.Is(err, pgx.ErrNoRows) {
		return errCampaignNotFound
	} else if err != nil {
		return err
	}
	if status != "open" {
		return errCampaignFinished
	}
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM inventory_campaign_parts WHERE campaign_id = $1::uuid
		AND (drawn_at IS NOT NULL OR status IN ('submitted', 'booked'))`, id).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return campaignConflict("Wertgrenze und Anteil lassen sich nicht mehr ändern, weil schon ein Teil abgegeben ist.")
	}
	if oldT == threshold && oldP == pct {
		return nil
	}
	if _, err := tx.Exec(ctx, `UPDATE inventory_campaigns SET value_threshold = $2, sample_pct = $3 WHERE id = $1::uuid`, id, threshold, pct); err != nil {
		return err
	}
	if err := writeCampaignEvent(ctx, tx, id, "", "settings", userID, "", map[string]any{
		"threshold_old": oldT, "threshold": threshold, "pct_old": oldP, "pct": pct}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
