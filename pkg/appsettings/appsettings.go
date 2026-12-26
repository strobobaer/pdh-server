// Package appsettings liest Werte aus der systemweiten app_settings-
// Tabelle (key/value, siehe migrations/045_rbac_and_system_users.up.sql)
// - schreibender Zugriff bleibt bei internal/web/core_settings.go (dort
// wird die Einstellungsseite verwaltet), dieses Paket ist der schlanke
// lesende Zugriff fuer Fachmodule (tasks/tickets/faults/maintenance), die
// internal/web nicht importieren koennen.
package appsettings

import (
	"context"
	"strconv"

	"github.com/jackc/pgx/v5"
)

// Schluessel der konfigurierbaren Standard-Fristen (Tage nach Anlage),
// die greifen, wenn beim Anlegen kein eigener Termin angegeben wird -
// siehe internal/web/core_settings.go fuer die Verwaltungsseite.
const (
	KeyDefaultDueDaysFault       = "default_due_days_fault"
	KeyDefaultDueDaysTicket      = "default_due_days_ticket"
	KeyDefaultDueDaysTask        = "default_due_days_task"
	KeyDefaultDueDaysMaintenance = "default_due_days_maintenance"

	DefaultDueDaysFallback = 14

	// Wartungsregeln: Vorlauf des Durchführungsauftrags in Arbeitstagen
	KeyMaintenanceLeadWorkdays     = "maintenance_lead_workdays"
	DefaultMaintenanceLeadWorkdays = 5

	// Archiv (seit 0.82.102): Tage nach dem Abschluss bzw. dem letzten Zurückholen,
	// bis der Tageslauf einen erledigten Eintrag archiviert (internal/core/archive).
	// 0 = nie. Ohne Zeile in app_settings gilt DefaultArchiveDays – Migration 248
	// legt bewusst keine Zeilen an, die Vorgabe steht nur hier.
	KeyArchiveDaysTicket      = "archive_days_ticket"
	KeyArchiveDaysFault       = "archive_days_fault"
	KeyArchiveDaysTask        = "archive_days_task"
	KeyArchiveDaysMaintenance = "archive_days_maintenance"
	KeyArchiveDaysSetup       = "archive_days_setup" // Rüstzeiten samt Ordnung & Sauberkeit
	KeyArchiveDaysDowntime    = "archive_days_downtime"

	DefaultArchiveDays = 10
	MaxArchiveDays     = 3650

	// Regelarbeitszeit je Tag (Zeit 1): firmenweit, in Minuten. Ohne Zeile gilt die Vorgabe;
	// die Migration legt keine Zeile an. Das Höchstmaß liegt immer unter timecheck.StaleAfter (18 h).
	KeyTimeRegularDayMinutes     = "time_regular_day_minutes"
	DefaultTimeRegularDayMinutes = 480 // 8 Stunden
	MinTimeRegularDayMinutes     = 60
	MaxTimeRegularDayMinutes     = 960 // 16 Stunden
)

// ArchiveDaysKeys: Einstellung der Archiv-Tage je Art (Schlüssel wie archive.Kinds).
var ArchiveDaysKeys = map[string]string{
	"ticket":           KeyArchiveDaysTicket,
	"fault":            KeyArchiveDaysFault,
	"task":             KeyArchiveDaysTask,
	"maintenance_task": KeyArchiveDaysMaintenance,
	"setup":            KeyArchiveDaysSetup,
	"downtime":         KeyArchiveDaysDowntime,
}

// GetInt liest den Ganzzahlwert der Einstellung key - fehlt der
// Schluessel oder ist der Wert nicht als Zahl lesbar, wird fallback
// zurueckgegeben.
func GetInt(ctx context.Context, db interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}, key string, fallback int) int {
	var value string
	if err := db.QueryRow(ctx, `SELECT value FROM app_settings WHERE key=$1`, key).Scan(&value); err != nil {
		return fallback
	}
	n, err := strconv.Atoi(value)
	if err != nil {
		return fallback
	}
	return n
}
