//go:build integration

// Projektbudget: Zusammenführen, wenn die behaltene Kostenstelle unter der Dublette liegt; Stempel der Ziele.
package web

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/masterdata"
	"pdh/pkg/testdb"
)

// Die behaltene ist Unterstelle der Dublette und erbt abschnittsweise: jeder vorher bewertete Tag behält
// seinen Satz, auch über Satzwechsel der Hauptstelle während eines Eintrags ohne Betrag.
func TestBudgetMergeChildKeepsInherited(t *testing.T) {
	e := newBudgetEnv(t)
	n := 0
	mk := func(parent string, rates ...string) string {
		n++
		id := e.id(`INSERT INTO cost_centers (number, name, parent_id, created_by) VALUES ($1 || $2::text, 'BUD Kind ' || $1, NULLIF($4, '')::uuid, $3::uuid) RETURNING id::text`,
			fmt.Sprintf("MK%d", n), e.sfx, e.admin, parent)
		t.Cleanup(func() {
			_ = testdb.ExecFrozen(context.Background(), e.pool, `UPDATE cost_centers SET merged_into_id = NULL, active = false, parent_id = NULL WHERE id = $1::uuid`, id)
		})
		for _, r := range rates {
			from, rate, _ := strings.Cut(r, "=")
			e.exec(`INSERT INTO cost_center_rates (cost_center_id, valid_from, rate) VALUES ($1::uuid, $2::date, NULLIF($3, '-')::numeric)`, id, from, rate)
		}
		return id
	}
	// Satz je Tag des Jahres, wie die Buchungen ihn sehen
	effective := func(cc string) (out []string) {
		rows, err := e.pool.Query(e.ctx, `SELECT COALESCE(COALESCE(`+strings.ReplaceAll(budgetRateSQL("cc.id"), "$4", "$1")+`, `+strings.ReplaceAll(budgetRateSQL("cc.parent_id"), "$4", "$1")+`)::text, '')
			FROM generate_series('2026-01-01'::date, '2026-12-31'::date, '1 day') day,
				LATERAL (SELECT day::date::timestamp AT TIME ZONE $1::text AS started_at) te, cost_centers cc
			WHERE cc.id = $2::uuid ORDER BY day`, workLocation.String(), cc)
		e.must(err)
		for rows.Next() {
			var v string
			e.must(rows.Scan(&v))
			out = append(out, v)
		}
		e.must(rows.Err())
		return
	}
	check := func(name string, mainRates, childRates []string, want, taken, dropped string) {
		t.Helper()
		src := mk("", mainRates...)
		dst := mk(src, childRates...)
		before := effective(dst)
		tx, err := e.pool.Begin(e.ctx)
		e.must(err)
		p, err := masterdata.PreviewTx(e.ctx, tx, masterdata.CostCenter, src, dst)
		_ = tx.Rollback(e.ctx)
		e.must(err)
		if p.Rates == nil || strings.Join(p.Rates.Taken, "; ") != taken || strings.Join(p.Rates.Dropped, "; ") != dropped {
			t.Errorf("%s Vorschau: %+v", name, p.Rates)
		}
		_, err = masterdata.Merge(e.ctx, e.pool, masterdata.CostCenter, src, dst, "Test", e.admin, "Test")
		e.must(err)
		var got string
		e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(string_agg(valid_from::text || '=' || COALESCE(rate::text, '-'), ',' ORDER BY valid_from), '')
			FROM cost_center_rates WHERE cost_center_id = $1::uuid AND removed_at IS NULL`, dst).Scan(&got))
		if got != want {
			t.Errorf("%s: %s, erwartet %s", name, got, want)
		}
		after := effective(dst)
		for i, v := range before {
			if v != "" && after[i] != v {
				t.Errorf("%s: ab %s umbewertet: %q -> %q", name, time.Date(2026, 1, 1+i, 0, 0, 0, 0, time.UTC).Format("02.01."), v, after[i])
				break
			}
		}
	}

	check("Beispiel", []string{"2026-01-01=40"}, []string{"2026-02-01=50", "2026-03-01=-"},
		"2026-01-01=40.00,2026-02-01=50.00,2026-03-01=40.00",
		"01.01.2026: 40,00 €/h; 01.03.2026: 40,00 €/h", "")

	check("Wechsel im Abschnitt", []string{"2026-01-01=40", "2026-04-01=42", "2026-05-01=44", "2026-07-01=46", "2026-09-01=48", "2026-11-01=49"},
		[]string{"2026-02-01=50", "2026-03-01=-", "2026-06-01=60", "2026-09-01=-"},
		"2026-01-01=40.00,2026-02-01=50.00,2026-03-01=40.00,2026-04-01=42.00,2026-05-01=44.00,2026-06-01=60.00,2026-09-01=48.00,2026-11-01=49.00",
		"01.01.2026: 40,00 €/h; 01.03.2026: 40,00 €/h; 01.04.2026: 42,00 €/h; 01.05.2026: 44,00 €/h; 01.09.2026: 48,00 €/h; 01.11.2026: 49,00 €/h",
		"01.07.2026: 46,00 €/h")

	// Beginnt mit dem Eintrag ohne Betrag; die Dublette hat im Abschnitt erst später einen Satz.
	check("zuerst geerbt", []string{"2026-04-01=40"}, []string{"2026-02-01=-", "2026-06-01=60"},
		"2026-02-01=-,2026-04-01=40.00,2026-06-01=60.00", "01.04.2026: 40,00 €/h", "")

	// Eigener Satz zwischen Satz der Dublette und dem Eintrag ohne Betrag.
	check("Satz von früher", []string{"2026-01-01=40", "2026-08-01=45"}, []string{"2026-02-01=50", "2026-03-01=-", "2026-05-01=55"},
		"2026-01-01=40.00,2026-02-01=50.00,2026-03-01=40.00,2026-05-01=55.00",
		"01.01.2026: 40,00 €/h; 01.03.2026: 40,00 €/h", "01.08.2026: 45,00 €/h")
}

// Stempel: die Felder stehen getrennt, ein leeres rückt nicht an die Stelle eines anderen.
func TestBudgetStampDistinct(t *testing.T) {
	e := newBudgetEnv(t)
	plant := e.plant("BUD-Stempel ", e.dA)
	stamp := func(taskDept *string) (s string) {
		t.Helper()
		e.must(e.pool.QueryRow(e.ctx, `SELECT `+budgetStampSQL+` FROM (SELECT $1::uuid AS infrastructure_id, $2::text AS department_id) x`,
			plant, taskDept).Scan(&s))
		return
	}
	onTask := func() string {
		e.exec(`UPDATE infrastructure SET department_id = NULL WHERE id = $1::uuid`, plant)
		return stamp(&e.dB)
	}()
	e.exec(`UPDATE infrastructure SET department_id = $2::uuid WHERE id = $1::uuid`, plant, e.dB)
	if onPlant := stamp(nil); onPlant == onTask {
		t.Errorf("gleicher Stempel: %s", onPlant)
	}
}
