package web

// Stundensätze je Kostenstelle mit „gültig ab“ (Projektbudget, Migration 482). Ein Satz gilt ab seinem Tag bis
// zum nächsten; ein Satz mit gleichem Datum ersetzt den bisherigen, Einträge lassen sich entfernen. Nichts wird
// gelöscht: ersetzte und entfernte Sätze bleiben als Verlauf. Recht wie die Kostenstellen.
// Ein Eintrag ohne Betrag (Rate "", entsteht beim Zusammenführen) heißt: ab hier wieder der Satz der
// Hauptkostenstelle.

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

type ccRate struct {
	ID, From, Rate, By, At, Removed, RemovedBy string
}

// costRateDefaultDay: Vorbelegung von „gültig ab“. Beim ersten Satz der 1. Januar (sonst blieben alle schon
// gebuchten Stunden des Jahres ohne Satz), danach heute (ältere Buchungen bleiben unverändert). Heute auch beim
// ersten eigenen Satz einer Unterstelle, deren Hauptstelle schon Sätze hat: deren Buchungen sind bereits bewertet.
func costRateDefaultDay(rates, parentRated any) string {
	now := time.Now().In(workLocation)
	list, _ := rates.([]ccRate)
	if inherited, _ := parentRated.(bool); inherited || hasRate(list) {
		return now.Format(dayISO)
	}
	return time.Date(now.Year(), 1, 1, 0, 0, 0, 0, workLocation).Format(dayISO)
}

func hasRate(list []ccRate) bool {
	return slices.ContainsFunc(list, func(r ccRate) bool { return r.Removed == "" && r.Rate != "" })
}

// parseCostRate: Eingaben des Formulars; leerer Satz = nil (nichts ändern).
func parseCostRate(rate, from string) (*int64, time.Time, error) {
	v, err := parseCents(rate)
	if err != nil || (v != nil && *v > costRateMaxCents) {
		return nil, time.Time{}, inField("hourly_rate", errors.New("Bitte den Stundensatz als Zahl ab 0 eingeben, zum Beispiel 65,00"))
	}
	if v == nil {
		return nil, time.Time{}, nil
	}
	day, err := time.Parse(dayISO, strings.TrimSpace(from))
	if err != nil || day.Year() < 2000 || day.Year() > 2100 {
		return nil, time.Time{}, inField("rate_from", errors.New("Bitte angeben, ab wann der Stundensatz gilt"))
	}
	return v, day, nil
}

// saveCostRate: Satz ab einem Tag; ein gültiger Eintrag desselben Tags wird ersetzt. Unverändert = nichts tun
// (added false). old ist der ersetzte Satz für den Änderungsverlauf.
func saveCostRate(ctx context.Context, tx pgx.Tx, costCenter string, cents int64, day time.Time, uid string) (old string, added bool, err error) {
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('pdh_cost_rate:' || $1, 0))`, costCenter); err != nil {
		return
	}
	err = tx.QueryRow(ctx, `UPDATE cost_center_rates SET removed_at = now(), removed_by = $4::uuid
		WHERE cost_center_id = $1::uuid AND valid_from = $2::date AND removed_at IS NULL AND rate IS DISTINCT FROM $3::text::numeric
		RETURNING COALESCE(replace(rate::text, '.', ','), '')`, costCenter, day, centsDecimal(cents), uid).Scan(&old)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return
	}
	tag, err := tx.Exec(ctx, `INSERT INTO cost_center_rates (cost_center_id, valid_from, rate, created_by)
		VALUES ($1::uuid, $2::date, $3::text::numeric, $4::uuid)
		ON CONFLICT (cost_center_id, valid_from) WHERE removed_at IS NULL DO NOTHING`, costCenter, day, centsDecimal(cents), uid)
	return old, err == nil && tag.RowsAffected() > 0, err
}

// CostCenterRateRemoveWeb: POST /core/costcenters/{id}/rates/{rate}/remove
func (h *Handler) CostCenterRateRemoveWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canManageCostCenters(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	ctx := r.Context()
	id, rate, uid := chi.URLParam(r, "id"), chi.URLParam(r, "rate"), getUser(r).ID
	if !isUUIDString(id) || !isUUIDString(rate) {
		http.NotFound(w, r)
		return
	}
	var cents *int64
	var day time.Time
	err := h.db.QueryRow(ctx, `UPDATE cost_center_rates SET removed_at = now(), removed_by = $3::uuid
		WHERE id = $1::uuid AND cost_center_id = $2::uuid AND removed_at IS NULL
		RETURNING `+centsCol("rate")+`, valid_from`, rate, id, uid).Scan(&cents, &day)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		costCenterBack(w, r, "centers", "", errors.New("Inzwischen geändert – bitte neu laden"))
		return
	case err == nil:
		old, what := "", "Verweis auf den Satz der Hauptkostenstelle"
		if cents != nil {
			old, what = centsInput(*cents), "Stundensatz "+formatCents(*cents)
		}
		h.addHistory(ctx, "cost_center", id, "update", "rate", old, "", what+" gültig ab "+day.Format("02.01.2006")+" entfernt", uid)
	}
	costCenterBack(w, r, "centers", "Stundensatz entfernt", err)
}

// loadCostRates: Verlauf aller Kostenstellen der Seite.
func (h *Handler) loadCostRates(ctx context.Context, centers []ccRow) error {
	rows, err := h.db.Query(ctx, `SELECT r.cost_center_id::text, r.id::text, to_char(r.valid_from, 'DD.MM.YYYY'), `+centsCol("r.rate")+`,
			COALESCE(TRIM(c.first_name || ' ' || c.last_name), ''), r.created_at,
			r.removed_at, COALESCE(TRIM(d.first_name || ' ' || d.last_name), '')
		FROM cost_center_rates r LEFT JOIN users c ON c.id = r.created_by LEFT JOIN users d ON d.id = r.removed_by
		ORDER BY r.valid_from DESC, r.created_at DESC`)
	if err != nil {
		return err
	}
	list := map[string][]ccRate{}
	var cc string
	var x ccRate
	var cents *int64
	var at time.Time
	var removed *time.Time
	if _, err := pgx.ForEachRow(rows, []any{&cc, &x.ID, &x.From, &cents, &x.By, &at, &removed, &x.RemovedBy}, func() error {
		row := x
		row.Rate, row.At, row.Removed = "", at.In(workLocation).Format("02.01.2006"), ""
		if cents != nil {
			row.Rate = formatCents(*cents)
		}
		if removed != nil {
			row.Removed = removed.In(workLocation).Format("02.01.2006")
		}
		list[cc] = append(list[cc], row)
		return nil
	}); err != nil {
		return err
	}
	for i := range centers {
		centers[i].Rates = list[centers[i].ID]
		centers[i].ParentRated = hasRate(list[centers[i].ParentID])
	}
	return nil
}
