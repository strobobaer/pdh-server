package maintenance

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/workdays"
	"pdh/pkg/appsettings"
)

// Vorlauf des Durchführungsauftrags in Arbeitstagen (Wartungsregeln):
// Vorgabe in app_settings, je Plan überschreibbar.

// DefaultLead: Vorgabe der Wartungsregeln (5, außerhalb 0–60 → 5).
func (r *Repository) DefaultLead(ctx context.Context) int {
	// Lesefehler bewusst verworfen: eigene Verbindung aus dem Pool, Rückfall auf die Vorgabe wie bisher.
	n, _ := defaultLeadQ(ctx, r.db)
	return n
}

// defaultLeadQ: wie DefaultLead, liest über q (Pool oder die Transaktion, die Sperren hält). Keine oder eine
// unlesbare Einstellung ergibt die Vorgabe ohne Fehler; ein echter Lesefehler kommt mit der Vorgabe zurück.
func defaultLeadQ(ctx context.Context, q workdays.Querier) (int, error) {
	def := appsettings.DefaultMaintenanceLeadWorkdays
	var v string
	if err := q.QueryRow(ctx, `SELECT value FROM app_settings WHERE key=$1`, appsettings.KeyMaintenanceLeadWorkdays).Scan(&v); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return def, nil
		}
		return def, err
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 || n > 60 {
		return def, nil
	}
	return n, nil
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
	// Lesefehler bewusst verworfen: Die übrigen Aufrufer lesen über den Pool (keine Transaktion bricht ab)
	// und rechnen wie bisher mit Vorgabe und Rückfall-Liste weiter.
	d, _ := orderDayQ(ctx, r.db, day, planLead)
	return d
}

// orderDayQ: wie OrderDay, liest Einstellungen und Feiertage über q. Unter gehaltenen Sperren immer mit der
// Transaktion aufrufen – nie eine zweite Verbindung aus dem Pool nehmen – und den Fehler weitergeben: Nach
// einem Lesefehler ist die Transaktion abgebrochen. Das Datum daneben ist der Rückfall (Vorgabe, Feiertage).
func orderDayQ(ctx context.Context, q workdays.Querier, day time.Time, planLead *int) (time.Time, error) {
	var n int
	var leadErr error
	if planLead != nil {
		n = *planLead
	} else {
		n, leadErr = defaultLeadQ(ctx, q)
	}
	d, err := workdays.LeadDayQ(ctx, q, day, n)
	if leadErr != nil { // der erste Fehler ist die Ursache
		return d, leadErr
	}
	return d, err
}

// civil: Kalendertag einer DATE-Spalte (pgx: Mitternacht UTC) als 0 Uhr Ortszeit.
func civil(d time.Time) time.Time {
	return time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, time.Local)
}
