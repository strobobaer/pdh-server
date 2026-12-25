package web

import (
	"context"
	"time"
)

// Dauern in Produktionszeit: Stillstände und Vorgänge zeigen die Zeit, in der die Anlage hätte produzieren
// sollen, daneben die Dauer nach Uhrzeit. Die Regel selbst steht in production_time.go und work_times.go.

type prodSpan struct {
	Infra    string // "" = ohne Anlage, dann gilt die Vorgabe
	From, To time.Time
}

// productionMinutesOf: Produktionsminuten je Zeitraum. plans braucht den Eintrag "" für Zeiträume ohne
// (bekannte) Anlage.
func productionMinutesOf(plans map[string]*workPlan, spans []prodSpan) []float64 {
	out := make([]float64, len(spans))
	for i, s := range spans {
		p := plans[s.Infra]
		if p == nil {
			p = plans[""]
		}
		out[i] = workOverlapMinutes(p.intervals(s.From, s.To, workLocation), s.From, s.To)
	}
	return out
}

func (h *Handler) productionMinutes(ctx context.Context, spans []prodSpan) ([]float64, error) {
	if len(spans) == 0 {
		return nil, nil
	}
	from, to := spans[0].From, spans[0].To
	seen := map[string]bool{"": true}
	var ids []string
	for _, s := range spans {
		if s.From.Before(from) {
			from = s.From
		}
		if s.To.After(to) {
			to = s.To
		}
		if !seen[s.Infra] {
			seen[s.Infra], ids = true, append(ids, s.Infra)
		}
	}
	plans, err := h.loadWorkPlans(ctx, ids)
	if err != nil {
		return nil, err
	}
	plans[""] = &workPlan{}
	h.applyCalendar(ctx, plans, from, to)
	return productionMinutesOf(plans, spans), nil
}

// fillProduction ergänzt die Produktionszeit der Stillstände. Schlägt das fehl, bleibt nur die Uhrzeit-Dauer.
func (h *Handler) fillProduction(ctx context.Context, entries []downtimeEntry) {
	spans := make([]prodSpan, len(entries))
	for i, e := range entries {
		end := time.Now()
		if e.End != nil {
			end = *e.End
		}
		spans[i] = prodSpan{e.InfraID, e.Start, end}
	}
	min, err := h.productionMinutes(ctx, spans)
	if err != nil {
		componentLog("arbeitszeit").Warn().Err(err).Msg("produktionszeit der stillstände")
		return
	}
	for i := range min {
		entries[i].ProdMin, entries[i].HasProd = min[i], true
	}
}

// recordDuration: Dauer eines Vorgangs von der Meldung bis zur Erledigung (offene: bis jetzt).
type recordDuration struct{ Production, Clock string }

var recordDurationQueries = map[string]string{
	"fault":  `SELECT COALESCE(infrastructure_id::text, ''), detected_at, resolved_at, status::text, archived_at IS NOT NULL FROM faults WHERE id = $1::uuid`,
	"ticket": `SELECT COALESCE(infrastructure_id::text, ''), created_at, resolved_at, status::text, archived_at IS NOT NULL FROM tickets WHERE id = $1::uuid`,
	"task":   `SELECT COALESCE(infrastructure_id::text, ''), created_at, resolved_at, status::text, archived_at IS NOT NULL FROM tasks WHERE id = $1::uuid`,
}

// recordDurationFor: nil, wenn es nichts Verlässliches zu zeigen gibt (andere Art, geschlossen oder
// archiviert ohne Erledigungszeit). Das Leserecht prüft der Aufrufer.
func (h *Handler) recordDurationFor(ctx context.Context, kind, id string) *recordDuration {
	q := recordDurationQueries[kind]
	if q == "" || h.db == nil {
		return nil
	}
	var infra, status string
	var from time.Time
	var done *time.Time
	var archived bool
	if err := h.db.QueryRow(ctx, q, id).Scan(&infra, &from, &done, &status, &archived); err != nil {
		componentLog("arbeitszeit").Warn().Err(err).Str("art", kind).Msg("dauer des vorgangs")
		return nil
	}
	to := time.Now()
	switch {
	case done != nil:
		to = *done
	case archived || closedStatus[status]:
		return nil
	}
	if !to.After(from) {
		return nil
	}
	min, err := h.productionMinutes(ctx, []prodSpan{{infra, from, to}})
	if err != nil {
		componentLog("arbeitszeit").Warn().Err(err).Str("art", kind).Msg("produktionszeit des vorgangs")
		return nil
	}
	return &recordDuration{Production: downtimeDuration(min[0]), Clock: downtimeDuration(to.Sub(from).Minutes())}
}
