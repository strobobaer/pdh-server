package grafanadb

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Leserollen für die geprüften Statistik-Sichten (Migration 453): Die mitgelieferten Grafana-Dashboards lesen
// nur noch aus dem Schema stat (StatRole) bzw. – personenbezogen und nur mit dem Recht statistics.persons –
// aus stat_person (PersonRole). Die Serverauslastung liest nur LoadRole aus stat_load (Migration 539, Recht
// system.load_view). Keine der Rollen hat ein Recht auf Tabellen in public.
const (
	StatRole   = "pdh_stat"
	PersonRole = "pdh_stat_person"

	StatSchema   = "stat"
	PersonSchema = "stat_person"

	LoadRole   = "pdh_stat_load"
	LoadSchema = "stat_load"
)

// LoadPassword: Kennwort der Leserolle der Serverauslastung, abgeleitet aus dem Grafana-Kennwort. Es unterscheidet
// sich bewusst von dem der übrigen Datenquellen: Wer in Grafana bei einer davon den Benutzer umstellt, kommt damit
// nicht an die Messwerte. Dieselbe Rechnung steht in scripts/install-grafana.sh (load_pw).
func LoadPassword(password string) string {
	sum := sha256.Sum256([]byte("pdh-server-load:" + password))
	return hex.EncodeToString(sum[:])
}

// EnsureStatReaders legt die Rollen an (oder setzt ihr Kennwort) und vergibt Leserechte auf genau ein Schema.
// Das Schema muss vorhanden sein (Migration 453); fehlt es, meldet die Funktion den Fehler.
func EnsureStatReaders(ctx context.Context, db *pgxpool.Pool, password string) error {
	if strings.TrimSpace(password) == "" {
		return nil
	}
	for _, r := range []struct{ role, schema, password string }{{StatRole, StatSchema, password}, {PersonRole, PersonSchema, password},
		{LoadRole, LoadSchema, LoadPassword(password)}} {
		if err := ensureSchemaReader(ctx, db, r.role, r.schema, r.password); err != nil {
			return err
		}
	}
	return nil
}

func ensureSchemaReader(ctx context.Context, db *pgxpool.Pool, role, schema, password string) error {
	// Fachbereiche: Abfragen nennen das Schema immer selbst – daran erkennt das PDH Momentaufnahmen mit solchen Zahlen
	path := schema
	if strings.HasPrefix(role, areaRolePrefix) {
		path = "pg_catalog"
	}
	if err := ensureRole(ctx, db, role, password, []string{"statement_timeout = '15s'", "search_path = " + path}); err != nil {
		return err
	}
	for _, q := range []string{
		fmt.Sprintf(`GRANT USAGE ON SCHEMA %s TO %s`, schema, role),
		fmt.Sprintf(`GRANT SELECT ON ALL TABLES IN SCHEMA %s TO %s`, schema, role),
		fmt.Sprintf(`ALTER DEFAULT PRIVILEGES IN SCHEMA %s GRANT SELECT ON TABLES TO %s`, schema, role),
	} {
		if _, err := db.Exec(ctx, q); err != nil {
			return fmt.Errorf("statistik-leserolle %s: %w", role, err)
		}
	}
	return nil
}

// ensureRole legt eine Leserolle an (oder setzt ihr Kennwort) und stellt sie ein.
func ensureRole(ctx context.Context, db *pgxpool.Pool, role, password string, settings []string) error {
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
	if alterErr != nil {
		return nil
	}
	for _, set := range append([]string{"default_transaction_read_only = on", "idle_in_transaction_session_timeout = '30s'"}, settings...) {
		if _, err := db.Exec(ctx, fmt.Sprintf(`ALTER ROLE %s SET %s`, role, set)); err != nil {
			return fmt.Errorf("statistik-leserolle %s: %w", role, err)
		}
	}
	return nil
}
