package maintenance

import (
	"context"
	"strconv"
	"time"

	"pdh/internal/core/workdays"
	"pdh/pkg/appsettings"
)

// Vorlauf des Durchführungsauftrags in Arbeitstagen (Wartungsregeln):
// Vorgabe in app_settings, je Plan überschreibbar.

// DefaultLead: Vorgabe der Wartungsregeln (5, außerhalb 0–60 → 5).
func (r *Repository) DefaultLead(ctx context.Context) int {
	return defaultLeadQ(ctx, r.db)
}

// defaultLeadQ: wie DefaultLead, liest über q (Pool oder die Transaktion, die Sperren hält).
func defaultLeadQ(ctx context.Context, q workdays.Querier) int {
	n := appsettings.DefaultMaintenanceLeadWorkdays
	var v string
	if q.QueryRow(ctx, `SELECT value FROM app_settings WHERE key=$1`, appsettings.KeyMaintenanceLeadWorkdays).Scan(&v) == nil {
		if i, err := strconv.Atoi(v); err == nil {
			n = i
		}
	}
	if n < 0 || n > 60 {
		return appsettings.DefaultMaintenanceLeadWorkdays
	}
	return n
}

// EffectiveLead: Vorlauf des Plans, ohne eigenen Wert die Vorgabe.
func (r *Repository) EffectiveLead(ctx context.Context, planLead *int) int {
	if planLead != nil {
		return *planLead
	}
	return r.DefaultLead(ctx)
}

// OrderDay: Tag, an dem der Auftrag für einen Termin am Tag day entsteht.
func (r *Repository) OrderDay(ctx context.Context, day time.Time, planLead *int) time.Time {
	if r.db == nil { // ohne Datenbank wie bisher: nur bundesweite Feiertage
		return workdays.LeadDay(ctx, nil, day, r.EffectiveLead(ctx, planLead))
	}
	return orderDayQ(ctx, r.db, day, planLead)
}

// orderDayQ: wie OrderDay, liest Einstellungen und Feiertage über q. Unter gehaltenen Sperren immer mit der
// Transaktion aufrufen – nie eine zweite Verbindung aus dem Pool nehmen.
func orderDayQ(ctx context.Context, q workdays.Querier, day time.Time, planLead *int) time.Time {
	var n int
	if planLead != nil {
		n = *planLead
	} else {
		n = defaultLeadQ(ctx, q)
	}
	return workdays.LeadDayQ(ctx, q, day, n)
}

// civil: Kalendertag einer DATE-Spalte (pgx: Mitternacht UTC) als 0 Uhr Ortszeit.
func civil(d time.Time) time.Time {
	return time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, time.Local)
}
