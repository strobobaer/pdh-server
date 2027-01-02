package grafanadb

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Fachbereiche mit eigenem Recht (Migration 800): Lager, Bestellungen und Messmittel stehen je in einem eigenen Schema.
// Gelesen wird es von einer Leserolle je Bereich und Umfang (alles oder eine Abteilung samt Unterabteilungen); der Name
// verrät den Sichten den Umfang, jeder andere Datenbankbenutzer sieht dort nichts. Welche Rolle eine Person bekommt,
// entscheidet der Durchreicher bei jeder Anfrage (internal/web/grafana_area.go).

// Area ist ein Fachbereich: ein Buchstabe im Namen der Leserolle.
type Area string

const (
	AreaStock    Area = "s"
	AreaPurchase Area = "p"
	AreaGauge    Area = "g"

	areaRolePrefix = "pdh_fach_"
)

// Schema des Bereichs.
func (a Area) Schema() string {
	return map[Area]string{AreaStock: "stat_stock", AreaPurchase: "stat_purchase", AreaGauge: "stat_gauge"}[a]
}

// AreaRole ist die Leserolle des Bereichs für eine Abteilung; "" = alles.
func AreaRole(a Area, departmentID string) string {
	scope := "all"
	if departmentID != "" {
		scope = strings.TrimPrefix(DeptRole(departmentID), "pdh_stat_d")
	}
	return areaRolePrefix + string(a) + "_" + scope
}

// AreaPassword: je Rolle ein eigenes Kennwort. Wer in Grafana bei einer anderen Datenquelle den Benutzer umstellt, kommt
// damit nicht an diese Zahlen.
func AreaPassword(password, role string) string {
	sum := sha256.Sum256([]byte("pdh-fach:" + role + ":" + password))
	return hex.EncodeToString(sum[:])
}

// EnsureAreaReader legt die Leserolle an (oder setzt ihr Kennwort) und gibt Rolle und Kennwort zurück. Braucht wie
// EnsureDeptReader das Recht CREATEROLE (scripts/install-grafana.sh).
func EnsureAreaReader(ctx context.Context, db *pgxpool.Pool, a Area, departmentID, password string) (role, pw string, err error) {
	if a.Schema() == "" || strings.TrimSpace(password) == "" {
		return "", "", fmt.Errorf("fachbereich %q: unbekannt oder ohne Kennwort", a)
	}
	role = AreaRole(a, departmentID)
	pw = AreaPassword(password, role)
	return role, pw, ensureSchemaReader(ctx, db, role, a.Schema(), pw)
}
