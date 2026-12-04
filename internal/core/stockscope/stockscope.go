// Package stockscope: wer welche Ersatzteile und Lagerorte sieht – eine Fassung der Abteilungsregel
// im Lager für die Seiten (internal/web/stock_scope.go) und die Schnittstellen /api/v1/inventory und
// /api/v1/storage.
//
//   - Ein Lagerort gehört zur Abteilung, die die Sicht storage_department nennt (eigene oder geerbte).
//   - Ein Ersatzteil gehört zu den Abteilungen aus spare_part_department (Anlage, Orte mit Bestand
//     oder Reservierung).
//   - Ohne Abteilung sieht es jeder mit einem Lager-Recht.
package stockscope

import (
	"context"
	"net/http"
	"strconv"

	"github.com/jackc/pgx/v5"

	"pdh/pkg/response"
)

// ForeignNode: Bezeichnung eines Lagerorts, den die Person nicht sehen darf.
const ForeignNode = "Lagerort einer anderen Abteilung"

// Sight: was eine Person im Lager sieht. All = überall; sonst Depts (samt Unterabteilungen).
// Der Nullwert sieht nichts.
type Sight struct {
	All   bool
	Depts []string
}

// None: keine Sicht (kein Lager-Recht).
func (s Sight) None() bool { return !s.All && len(s.Depts) == 0 }

// Arg: Argument für PartVisibleSQL und NodeVisibleSQL – nil = überall, sonst die Abteilungen
// (leer = nichts sichtbar, nie NULL).
func (s Sight) Arg() any {
	if s.All {
		return nil
	}
	if s.Depts == nil {
		return []string{}
	}
	return s.Depts
}

// Sees: sieht die Person einen Datensatz mit diesen wirksamen Abteilungen? Ohne Abteilung sieht ihn
// jeder mit einem Lager-Recht. inAny(d, Depts): liegt d in den Abteilungen (Depts enthalten die
// Unterabteilungen schon).
func (s Sight) Sees(effDepts []string, inAny func(string, []string) bool) bool {
	if s.All {
		return true
	}
	if len(s.Depts) == 0 {
		return false
	}
	if len(effDepts) == 0 {
		return true
	}
	for _, d := range effDepts {
		if inAny(d, s.Depts) {
			return true
		}
	}
	return false
}

// PartDeptCTE: gemeinsamer Ausdruck für PartVisibleSQL – steht einmal am Anfang der Abfrage
// („WITH “ + PartDeptCTE [+ ", weitere AS (…)"]), damit die rekursiven Sichten einmal je Abfrage
// gerechnet werden, nicht je Zeile.
const PartDeptCTE = `pdept AS MATERIALIZED (SELECT part_id, department_id FROM spare_part_department)`

// PartVisibleSQL: Bedingung „Ersatzteil alias.id ist sichtbar“ für den Platzhalter $p (Wert:
// Sight.Arg()). Braucht PartDeptCTE in derselben Abfrage.
//   - $p NULL: überall;
//   - $p leer: nichts;
//   - sonst: Teil ohne Abteilung oder mit einer Abteilung aus $p.
func PartVisibleSQL(alias string, p int) string {
	col, ph := idCol(alias), "$"+strconv.Itoa(p)+"::uuid[]"
	return `(` + ph + ` IS NULL OR (cardinality(` + ph + `) > 0 AND (` +
		col + ` NOT IN (SELECT part_id FROM pdept) OR ` +
		col + ` IN (SELECT part_id FROM pdept WHERE department_id = ANY(` + ph + `)))))`
}

// NodeVisibleSQL: Bedingung „Lagerort alias.id ist sichtbar“ für den Platzhalter $p (Wert:
// Sight.Arg()) über storage_department: Ort ohne Abteilung oder mit einer Abteilung aus $p;
// $p NULL = überall, leer = nichts.
func NodeVisibleSQL(alias string, p int) string { return NodeColVisibleSQL(idCol(alias), p) }

// NodeColVisibleSQL: wie NodeVisibleSQL für eine beliebige Spalte mit der Kennung eines Lagerorts
// (z. B. st.storage_node_id); eine leere Spalte (NULL) gilt als sichtbar.
func NodeColVisibleSQL(col string, p int) string {
	ph := "$" + strconv.Itoa(p) + "::uuid[]"
	return `(` + ph + ` IS NULL OR (cardinality(` + ph + `) > 0 AND (` + col + ` IS NULL OR ` +
		col + ` NOT IN (SELECT storage_node_id FROM storage_department WHERE department_id <> ALL(` + ph + `)))))`
}

// NodeVisible: gibt es den Lagerort und sieht s ihn?
func NodeVisible(ctx context.Context, db interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}, s Sight, id string) (ok bool, err error) {
	err = db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM storage_nodes n WHERE n.id=$2 AND `+NodeVisibleSQL("n", 1)+`)`, s.Arg(), id).Scan(&ok)
	return ok, err
}

func idCol(alias string) string {
	if alias == "" {
		return "id"
	}
	return alias + ".id"
}

// ── Sicht je Anfrage (Schnittstelle) ─────────────────────────

// Func liefert die Sicht der angemeldeten Person (Weboberfläche, main.go). status 0 = erlaubt,
// sonst Code und Text der Ablehnung (403 ohne Lager-Recht, 500 bei einem Ladefehler).
type Func func(r *http.Request) (s Sight, status int, msg string)

type ctxKey struct{}

// Require: Lesewege nur mit Sicht; From liefert sie danach. sight wird je Anfrage gefragt – ohne
// Prüfung (nil) lehnt der Weg ab (503).
func Require(sight func() Func) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fn := sight()
			if fn == nil {
				response.Error(w, http.StatusServiceUnavailable, "lesen über die schnittstelle ist nicht eingerichtet")
				return
			}
			s, status, msg := fn(r)
			if status == 0 && s.None() {
				status, msg = http.StatusForbidden, "keine berechtigung"
			}
			if status != 0 {
				response.Error(w, status, msg)
				return
			}
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, s)))
		})
	}
}

// From: Sicht der Anfrage (Require). Ohne sie: nichts sichtbar.
func From(ctx context.Context) Sight {
	s, _ := ctx.Value(ctxKey{}).(Sight)
	return s
}
