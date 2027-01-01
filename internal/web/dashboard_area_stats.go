package web

import (
	"context"
	"fmt"
	"strconv"
)

// Kennzahlen der Bereiche (0.90.0, Übersicht je Bereich): je eine Zahl mit „davon überfällig“ für
// Messmittel, Labor, Prüfpflichten und Bestellungen. Jede prüft das Recht ihrer Fachseite und
// zählt nur, was die Person dort auch sieht (Abteilung, Anlagen im Bau) – dieselbe Sicht wie das
// Listen-Widget des Bereichs (dashboard_areas.go, gauges_job.go). Ohne Anmeldung leer.

// statNone: Kennzahl ohne Sicht (kein Recht oder niemand angemeldet).
func statNone(url string) statData { return statData{Value: "–", URL: url, Color: "accent"} }

// loadStatGauges: Messmittel mit abgelaufener oder bald ablaufender Kalibrierfrist.
func loadStatGauges(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	r, err := h.areaRequest(ctx, uid, permGaugesView)
	if r == nil || err != nil {
		return statNone("/gauges"), err
	}
	sight, err := h.gaugeSight(r)
	if err != nil {
		return nil, err
	}
	where, args := gaugeFilter{sight: sight, today: gaugeToday()}.where(false)
	var due, overdue int
	err = h.db.QueryRow(ctx, `SELECT COUNT(*), COUNT(*) FILTER (WHERE g.next_due < $1::date) FROM gauges g`+where+
		` AND g.status <> 'retired' AND g.next_due IS NOT NULL AND g.next_due - g.lead_days <= $1::date`, args...).Scan(&due, &overdue)
	return statData{Value: fmt.Sprint(due), Sub: tr(ctxLang(ctx), "%d überfällig", overdue), Color: "amber", URL: "/gauges", Alert: overdue > 0}, err
}

// loadStatLab: offene Prüfaufträge, davon über dem Termin.
func loadStatLab(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	r, err := h.areaRequest(ctx, uid, permLabView)
	if r == nil || err != nil {
		return statNone("/lab"), err
	}
	sight, err := h.labSight(r)
	if err != nil {
		return nil, err
	}
	where, args := labFilter{tab: "offen", sight: sight, lock: h.labLockScope(r)}.where(true)
	var open, overdue int
	err = h.db.QueryRow(ctx, `SELECT COUNT(*), COUNT(*) FILTER (WHERE o.due_on < $`+strconv.Itoa(len(args)+1)+`::date) FROM lab_orders o`+where, append(args, gaugeToday())...).Scan(&open, &overdue)
	return statData{Value: fmt.Sprint(open), Sub: tr(ctxLang(ctx), "%d überfällig", overdue), Color: "blue", URL: "/lab", Alert: overdue > 0}, err
}

// loadStatObligations: fällige Prüfpflichten an Anlagen, davon überfällig.
func loadStatObligations(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	r, err := h.areaRequest(ctx, uid, "infrastructure.view|infrastructure.edit|infrastructure.obligations")
	if r == nil || err != nil {
		return statNone("/infrastructure"), err
	}
	cond, args, ok := h.obligationSight(r, "o", 0)
	if !ok {
		return statNone("/infrastructure"), nil
	}
	var due, overdue int
	err = h.db.QueryRow(ctx, `SELECT COUNT(*), COUNT(*) FILTER (WHERE o.next_due < CURRENT_DATE)
		FROM infra_obligations o JOIN infrastructure i ON i.id = o.infrastructure_id
		WHERE `+obligationDueCond+` AND `+cond, args...).Scan(&due, &overdue)
	return statData{Value: fmt.Sprint(due), Sub: tr(ctxLang(ctx), "%d überfällig", overdue), Color: "amber", URL: "/infrastructure", Alert: overdue > 0}, err
}

// loadStatPurchases: offene Bestellvorgänge, davon überfällig.
func loadStatPurchases(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	r, err := h.areaRequest(ctx, uid, permPurchaseView)
	if r == nil || err != nil {
		return statNone("/purchases"), err
	}
	open, _, err := h.openPurchasesFor(r)
	if err != nil {
		return nil, err
	}
	late := 0
	for _, p := range open {
		if p.Late {
			late++
		}
	}
	return statData{Value: fmt.Sprint(len(open)), Sub: tr(ctxLang(ctx), "%d überfällig", late), Color: "green", URL: "/purchases", Alert: late > 0}, nil
}
