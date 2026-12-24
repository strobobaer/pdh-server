package grafanadb

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Leserollen für die geprüften Statistik-Sichten (Migration 453): Die mitgelieferten Grafana-Dashboards lesen
// nur noch aus dem Schema stat (StatRole) bzw. – personenbezogen und nur mit dem Recht statistics.persons –
// aus stat_person (PersonRole). Beide Rollen haben keinerlei Recht auf Tabellen in public.
const (
	StatRole   = "pdh_stat"
	PersonRole = "pdh_stat_person"

	StatSchema   = "stat"
	PersonSchema = "stat_person"
)

// EnsureStatReaders legt die Rollen an (oder setzt ihr Kennwort) und vergibt Leserechte auf genau ein Schema.
// Das Schema muss vorhanden sein (Migration 453); fehlt es, meldet die Funktion den Fehler.
func EnsureStatReaders(ctx context.Context, db *pgxpool.Pool, password string) error {
	if strings.TrimSpace(password) == "" {
		return nil
	}
	for _, r := range []struct{ role, schema string }{{StatRole, StatSchema}, {PersonRole, PersonSchema}} {
		if err := ensureSchemaReader(ctx, db, r.role, r.schema, password); err != nil {
			return err
		}
	}
	return nil
}

func ensureSchemaReader(ctx context.Context, db *pgxpool.Pool, role, schema, password string) error {
	var exists bool
	if err := db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_roles WHERE rolname = $1)`, role).Scan(&exists); err != nil {
		return err
	}
	verb := "CREATE"
	if exists {
		verb = "ALTER"
	}
	var stmt string
	if err := db.QueryRow(ctx, `SELECT format('%s ROLE %I LOGIN PASSWORD %L NOSUPERUSER NOCREATEDB NOCREATEROLE CONNECTION LIMIT 12', $1::text, $2::text, $3::text)`,
		verb, role, password).Scan(&stmt); err != nil {
		return err
	}
	// Ohne CREATEROLE legt der Datenbank-Administrator die Rolle samt Einstellungen an
	// (scripts/install-grafana.sh); das PDH vergibt dann nur die Leserechte auf sein Schema.
	_, alterErr := db.Exec(ctx, stmt)
	if alterErr != nil && !exists {
		return fmt.Errorf("statistik-leserolle %s (als Datenbank-Administrator anlegen: sudo bash scripts/install-grafana.sh): %w", role, alterErr)
	}
	var grant string
	if err := db.QueryRow(ctx, `SELECT format('GRANT CONNECT ON DATABASE %I TO %I', current_database(), $1::text)`, role).Scan(&grant); err != nil {
		return err
	}
	_, _ = db.Exec(ctx, grant) // Datenbankrecht ist bei den meisten Installationen schon über PUBLIC da
	var stmts []string
	if alterErr == nil {
		stmts = []string{
			fmt.Sprintf(`ALTER ROLE %s SET default_transaction_read_only = on`, role),
			fmt.Sprintf(`ALTER ROLE %s SET statement_timeout = '15s'`, role),
			fmt.Sprintf(`ALTER ROLE %s SET idle_in_transaction_session_timeout = '30s'`, role),
			fmt.Sprintf(`ALTER ROLE %s SET search_path = %s`, role, schema),
		}
	}
	stmts = append(stmts,
		fmt.Sprintf(`GRANT USAGE ON SCHEMA %s TO %s`, schema, role),
		fmt.Sprintf(`GRANT SELECT ON ALL TABLES IN SCHEMA %s TO %s`, schema, role),
		fmt.Sprintf(`ALTER DEFAULT PRIVILEGES IN SCHEMA %s GRANT SELECT ON TABLES TO %s`, schema, role),
	)
	for _, q := range stmts {
		if _, err := db.Exec(ctx, q); err != nil {
			return fmt.Errorf("statistik-leserolle %s: %w", role, err)
		}
	}
	return nil
}
