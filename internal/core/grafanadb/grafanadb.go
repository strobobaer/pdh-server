// Package grafanadb richtet den Nur-Lese-Datenbankbenutzer für Grafana ein
// (Datenquelle „PDH“, grafana/provisioning/datasources/pdh.yaml).
//
// Läuft bei jedem Start nach den Migrationen, wenn PDH_GRAFANA_DB_PASSWORD
// gesetzt ist: Benutzer anlegen bzw. Passwort setzen, Lesezugriff auf alle
// Tabellen – außer Spalten mit Passwörtern, Schlüsseln, Tokens und Geheimnissen.
package grafanadb

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Role ist der Datenbankbenutzer, mit dem Grafana liest.
const Role = "pdh_grafana"

// sensitive: Spaltennamen, die Grafana nie lesen darf.
var sensitive = regexp.MustCompile(`(?i)(password|passwd|secret|token|hash|credential|private_key|api_key|_key_enc|encrypted|p256dh|auth_key|salt|community|rfid|card_uid|pin_code)`)

// Sensitive meldet, ob eine Spalte für Grafana gesperrt ist.
func Sensitive(column string) bool { return sensitive.MatchString(column) }

// blockedTables: Tabellen, die Grafana gar nicht liest. app_settings enthält neben
// harmlosen Werten auch Zugangsdaten und Schlüssel der Zusatzdienste; die übrigen sind
// Sitzungs- und Anmelde-Verwaltung ohne statistischen Nutzen. Die mitgelieferten
// Dashboards (grafana/provisioning/dashboards) lesen keine davon (TestGrafanaBlocklist).
var blockedTables = map[string]bool{
	"app_settings":        true,
	"login_devices":       true,
	"request_once":        true,
	"auth_throttle":       true,
	"session_revocations": true,
}

// blockedColumns: Spalten mit Zugangsdaten in einer Sammelspalte (JSON), deren Name nicht
// auf ein Geheimnis hinweist („config“ trägt die verschlüsselten Kennwörter der Verbindungen).
var blockedColumns = map[string]bool{
	"import_export_connections.config": true,
	"connection_templates.payload":     true,
	"directory_coupling.old_key_sha256": true,
	"spare_parts.stock_qty":             true, // Bestand, siehe areaPrefixes
}

// SensitiveColumn: wie Sensitive, zusätzlich mit den Sperren je Tabelle.
func SensitiveColumn(table, column string) bool {
	return TableBlocked(table) || blockedColumns[table+"."+column] || Sensitive(column)
}

// blockedPrefix: Messwerte der Serverauslastung liest nur die Leserolle pdh_stat_load über die Sichten im Schema
// stat_load (Recht system.load_view) – nie die Datenquelle „PDH“.
const blockedPrefix = "server_load"

// areaPrefixes: Bestände, Lagerbewegungen, Bestellungen und Messmittel (Tabellen und Sichten in public). Sie brauchen das Recht
// des Fachbereichs und stehen nur in den Quellen „PDH Lager“, „PDH Bestellungen“ und „PDH Messmittel“ (area.go) – „PDH“ kennt
// keine Fachrechte und keine Abteilungen. TestReaderHasNoAreaDataIntegration findet Sichten, die hier fehlen.
var areaPrefixes = []string{"inventory_", "spare_part_stock", "spare_part_suppliers", "spare_part_reservations", "spare_part_department",
	"stock_", "storage_part_levels", "purchase_", "kanban_", "bm_", "gauge", "tooling_stock_moves", "tooling_part"}

// TableBlocked meldet, ob Grafana die Tabelle oder Sicht über die Datenquelle „PDH“ gar nicht lesen darf.
func TableBlocked(table string) bool {
	return blockedTables[table] || strings.HasPrefix(table, blockedPrefix) ||
		slices.ContainsFunc(areaPrefixes, func(p string) bool { return strings.HasPrefix(table, p) })
}

// EnsureReader legt den Benutzer an (oder setzt sein Passwort) und vergibt die Leserechte.
func EnsureReader(ctx context.Context, db *pgxpool.Pool, password string) error {
	if strings.TrimSpace(password) == "" {
		return nil
	}
	var exists bool
	if err := db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_roles WHERE rolname = $1)`, Role).Scan(&exists); err != nil {
		return err
	}
	verb := "CREATE"
	if exists {
		verb = "ALTER"
	}
	var stmt string
	if err := db.QueryRow(ctx, `SELECT format('%s ROLE %I LOGIN PASSWORD %L NOSUPERUSER NOCREATEDB NOCREATEROLE', $1::text, $2::text, $3::text)`,
		verb, Role, password).Scan(&stmt); err != nil {
		return err
	}
	if _, err := db.Exec(ctx, stmt); err != nil && !exists {
		// ohne CREATEROLE: Rolle als Postgres-Superuser anlegen (scripts/install-grafana.sh)
		return fmt.Errorf("grafana-datenbankbenutzer: %w", err)
	}
	var grant string
	if err := db.QueryRow(ctx, `SELECT format('GRANT CONNECT ON DATABASE %I TO %I', current_database(), $1::text)`, Role).Scan(&grant); err != nil {
		return err
	}
	// Rollen-/Datenbankrechte sind optional (gibt ggf. der Superuser), Tabellenrechte nicht
	for _, q := range []string{grant, `GRANT USAGE ON SCHEMA public TO ` + Role, `ALTER ROLE ` + Role + ` SET default_transaction_read_only = on`} {
		_, _ = db.Exec(ctx, q)
	}
	if err := grantReader(ctx, db); err != nil {
		// Neue Rechte gab es nicht – früher vergebene auf gesperrte Tabellen trotzdem entziehen
		return errors.Join(fmt.Errorf("grafana-leserechte: %w", err), restrictSensitive(ctx, db))
	}
	return nil
}

// grantReader vergibt die Leserechte und nimmt die gesperrten Tabellen und Spalten im selben Schritt wieder aus. Das gilt bei
// jedem Start: Ein Rücksetzen auf ein älteres Programm gibt alle Tabellen wieder frei, und keine Migration liefe danach noch einmal.
func grantReader(ctx context.Context, db *pgxpool.Pool) error {
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	for _, q := range []string{
		`GRANT SELECT ON ALL TABLES IN SCHEMA public TO ` + Role,
		`ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT SELECT ON TABLES TO ` + Role,
	} {
		if _, err := tx.Exec(ctx, q); err != nil {
			return err
		}
	}
	if err := restrictSensitive(ctx, tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// execer: Verbindung oder Transaktion.
type execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// restrictSensitive: Tabellen und Sichten (sie lesen mit den Rechten ihres Eigentümers) mit geheimen Spalten nur spaltenweise freigeben.
func restrictSensitive(ctx context.Context, db execer) error {
	rows, err := db.Query(ctx, `SELECT c.table_name, c.column_name
		FROM information_schema.columns c JOIN information_schema.tables t
		  ON t.table_schema = c.table_schema AND t.table_name = c.table_name AND t.table_type IN ('BASE TABLE', 'VIEW')
		WHERE c.table_schema = 'public' ORDER BY c.table_name, c.ordinal_position`)
	if err != nil {
		return err
	}
	cols := map[string][]string{}
	var order []string
	blocked := map[string]bool{}
	for rows.Next() {
		var table, col string
		if err := rows.Scan(&table, &col); err != nil {
			rows.Close()
			return err
		}
		if _, ok := cols[table]; !ok {
			order = append(order, table)
		}
		if SensitiveColumn(table, col) {
			blocked[table] = true
			cols[table] = append(cols[table], "")
			continue
		}
		cols[table] = append(cols[table], col)
	}
	rows.Close()
	for _, table := range order {
		if !blocked[table] {
			continue
		}
		var allowed []string
		for _, c := range cols[table] {
			if c != "" {
				allowed = append(allowed, c)
			}
		}
		var revoke string
		if err := db.QueryRow(ctx, `SELECT format('REVOKE SELECT ON %I FROM %I', $1::text, $2::text)`, table, Role).Scan(&revoke); err != nil {
			return err
		}
		if _, err := db.Exec(ctx, revoke); err != nil {
			return err
		}
		if len(allowed) == 0 {
			continue
		}
		var grant string
		if err := db.QueryRow(ctx, `SELECT format('GRANT SELECT (%s) ON %I TO %I',
				(SELECT string_agg(format('%I', c), ', ') FROM unnest($1::text[]) c), $2::text, $3::text)`,
			allowed, table, Role).Scan(&grant); err != nil {
			return err
		}
		if _, err := db.Exec(ctx, grant); err != nil {
			return err
		}
	}
	return nil
}
