package grafanadb

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Statistik nur für die eigene Abteilung: je Abteilung eine Leserolle. Die Sichten (Migration 458) filtern nach dem
// angemeldeten Datenbankbenutzer; der Name verrät ihnen die Abteilung (dieselbe Rechnung wie in stat_base.my_departments).

// DeptRole ist der Datenbankbenutzer einer Abteilung.
func DeptRole(departmentID string) string {
	sum := md5.Sum([]byte(strings.ToLower(departmentID))) // Kennzeichen, kein Schutz
	return "pdh_stat_d" + hex.EncodeToString(sum[:])[:20]
}

// EnsureDeptReader legt den Benutzer der Abteilung an (oder setzt sein Kennwort). Braucht CREATEROLE
// (scripts/install-grafana.sh).
func EnsureDeptReader(ctx context.Context, db *pgxpool.Pool, departmentID, password string) (string, error) {
	role := DeptRole(departmentID)
	return role, ensureSchemaReader(ctx, db, role, StatSchema, password)
}
