package grafanadb

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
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
	AreaCost     Area = "c" // Werkzeugkosten und Stundensätze: kein eigenes Schema, nur Tabellen für „PDH“

	areaRolePrefix = "pdh_fach_"
)

var allAreas = []Area{AreaStock, AreaPurchase, AreaGauge, AreaCost}

// Schema des Bereichs; "" = keines.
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

// RawRole ist die Leserolle für freie Abfragen an die Tabellen („PDH“) mit den genannten Bereichen dazu.
func RawRole(areas []Area) string {
	key := ""
	for _, a := range allAreas {
		if slices.Contains(areas, a) {
			key += string(a)
		}
	}
	return areaRolePrefix + "r_" + key
}

// EnsureRawReader legt die Leserolle an: dieselben Tabellen wie „PDH“, dazu die der genannten Bereiche.
func EnsureRawReader(ctx context.Context, db *pgxpool.Pool, areas []Area, password string) (role, pw string, err error) {
	role = RawRole(areas)
	if strings.HasSuffix(role, "_") || strings.TrimSpace(password) == "" {
		return "", "", fmt.Errorf("leserolle für „PDH“: ohne Bereich oder ohne Kennwort")
	}
	pw = AreaPassword(password, role)
	if err := ensureRole(ctx, db, role, pw, nil); err != nil {
		return "", "", err
	}
	if _, err := db.Exec(ctx, `GRANT USAGE ON SCHEMA public TO `+role); err != nil {
		return "", "", err
	}
	return role, pw, grantReader(ctx, db, role, areas)
}
