//go:build integration

// Kostenstellen zusammenführen: Unterstellen ohne eigenen Satz behalten jeden bisher bewerteten Tag.
package web

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/masterdata"
	"pdh/pkg/testdb"
)

func TestBudgetMergeSubKeepsInherited(t *testing.T) {
	e := newBudgetEnv(t)
	n := 0
	mk := func(parent string, rates ...string) (string, string) {
		n++
		num := fmt.Sprintf("MS%d%s", n, e.sfx)
		id := e.id(`INSERT INTO cost_centers (number, name, parent_id, created_by) VALUES ($1::text, 'BUD Unter ' || $1::text, NULLIF($3, '')::uuid, $2::uuid) RETURNING id::text`,
			num, e.admin, parent)
		t.Cleanup(func() {
			_ = testdb.ExecFrozen(context.Background(), e.pool, `UPDATE cost_centers SET merged_into_id = NULL, active = false, parent_id = NULL WHERE id = $1::uuid`, id)
		})
		for _, r := range rates {
			from, rate, _ := strings.Cut(r, "=")
			e.exec(`INSERT INTO cost_center_rates (cost_center_id, valid_from, rate) VALUES ($1::uuid, $2::date, NULLIF($3, '-')::numeric)`, id, from, rate)
		}
		return id, num
	}
	effective := func(cc string) (out []string) {
		rows, err := e.pool.Query(e.ctx, `SELECT COALESCE(COALESCE(`+strings.ReplaceAll(budgetRateSQL("cc.id"), "$4", "$1")+`, `+strings.ReplaceAll(budgetRateSQL("cc.parent_id"), "$4", "$1")+`)::text, '')
			FROM generate_series('2026-01-01'::date, '2027-03-31'::date, '1 day') day,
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
	day := func(i int) string { return time.Date(2026, 1, 1+i, 0, 0, 0, 0, time.UTC).Format("02.01.2006") }
	// sub: eine Unterstelle; where = "dup" (hängt an der Dublette) oder "keep" (an der behaltenen)
	type sub struct {
		where  string
		rates  []string
		copied bool // Vorschau nennt sie als „bekommt Sätze“
		rated  bool // Vorschau nennt sie als „bisher unbewertete Tage bekommen einen Satz“
	}
	check := func(name string, dupRates, keepRates []string, subs ...sub) {
		t.Helper()
		main, _ := mk("")
		src, _ := mk(main, dupRates...)
		dst, _ := mk(main, keepRates...)
		var ids, nums []string
		var before [][]string
		for _, s := range subs {
			parent := src
			if s.where == "keep" {
				parent = dst
			}
			id, num := mk(parent, s.rates...)
			ids, nums, before = append(ids, id), append(nums, num), append(before, effective(id))
		}
		tx, err := e.pool.Begin(e.ctx)
		e.must(err)
		p, err := masterdata.PreviewTx(e.ctx, tx, masterdata.CostCenter, src, dst)
		_ = tx.Rollback(e.ctx)
		e.must(err)
		var copied, rated []string
		if p.Rates != nil {
			copied, rated = p.Rates.Children, p.Rates.NewlyRated
		}
		has := func(list []string, num string) bool {
			return slices.ContainsFunc(list, func(l string) bool { return strings.HasPrefix(l, num+" ") })
		}
		for i, s := range subs {
			if has(copied, nums[i]) != s.copied || has(rated, nums[i]) != s.rated {
				t.Errorf("%s Unterstelle %d Vorschau: Sätze %v, neu bewertet %v", name, i, copied, rated)
			}
		}
		_, err = masterdata.Merge(e.ctx, e.pool, masterdata.CostCenter, src, dst, "Test", e.admin, "Test")
		e.must(err)
		for i, s := range subs {
			after := effective(ids[i])
			for d, v := range before[i] {
				if v != "" && after[d] != v {
					t.Errorf("%s Unterstelle %d: ab %s umbewertet: %q -> %q", name, i, day(d), v, after[d])
					break
				}
			}
			newly := false
			for d, v := range before[i] {
				newly = newly || v == "" && after[d] != ""
			}
			if newly != s.rated {
				t.Errorf("%s Unterstelle %d: neu bewertet %v, erwartet %v", name, i, newly, s.rated)
			}
		}
	}

	check("einfach", []string{"2026-02-01=40"}, []string{"2026-01-01=50"},
		sub{where: "dup", copied: true, rated: true}) // Januar war unbewertet, jetzt Satz der behaltenen
	check("Satzwechsel", []string{"2026-01-01=40", "2026-04-01=42", "2026-09-01=-", "2026-11-01=44"}, []string{"2026-01-01=50", "2026-06-01=55"},
		sub{where: "dup", copied: true, rated: true}, // September/Oktober ohne Satz an der Dublette
		sub{where: "dup", rates: []string{"2026-03-01=60", "2026-05-01=-", "2026-07-01=70"}, copied: true})
	check("eigene Sätze", []string{"2026-01-01=40"}, []string{"2026-01-01=50"},
		sub{where: "dup", rates: []string{"2026-01-01=60"}},                               // erbt nie
		sub{where: "dup", rates: []string{"2026-03-01=60"}, copied: true},                 // nur davor geerbt
		sub{where: "dup", rates: []string{"2026-01-01=60", "2026-06-01=-"}, copied: true}) // erst danach
	check("gleicher Satz", []string{"2026-01-01=40"}, []string{"2026-01-01=40"},
		sub{where: "dup"}) // nichts zu kopieren: folgt weiter der behaltenen
	check("Dublette ohne Sätze", nil, []string{"2026-03-01=50"},
		sub{where: "dup", rated: true})
	check("Unterstelle der behaltenen", []string{"2026-01-01=40"}, []string{"2026-05-01=50"},
		sub{where: "keep", rated: true}, // Januar bis April bekommen den übernommenen Satz
		sub{where: "keep", rates: []string{"2026-01-01=60"}})
	// Drei Ebenen: die Unterstelle bekommt Kopien, ihre Unterstellen erben diese – bewertete Tage bleiben,
	// bisher unbewertete nennt die Vorschau.
	{
		main, _ := mk("")
		src, _ := mk(main, "2026-02-01=40", "2026-06-01=44")
		dst, _ := mk(main, "2026-01-01=50")
		sub1, num1 := mk(src)
		bare, numBare := mk(sub1)
		part, numPart := mk(sub1, "2026-01-01=70", "2026-04-01=-")
		own, numOwn := mk(sub1, "2026-01-01=80")
		leaf, numLeaf := mk(bare) // erbt nur eine Ebene: bleibt unbewertet
		ids := []string{sub1, bare, part, own, leaf}
		var before [][]string
		for _, id := range ids {
			before = append(before, effective(id))
		}
		tx, err := e.pool.Begin(e.ctx)
		e.must(err)
		p, err := masterdata.PreviewTx(e.ctx, tx, masterdata.CostCenter, src, dst)
		_ = tx.Rollback(e.ctx)
		e.must(err)
		_, err = masterdata.Merge(e.ctx, e.pool, masterdata.CostCenter, src, dst, "Test", e.admin, "Test")
		e.must(err)
		for i, num := range []string{num1, numBare, numPart, numOwn, numLeaf} {
			after := effective(ids[i])
			newly := false
			for d, v := range before[i] {
				if v != "" && after[d] != v {
					t.Errorf("drei Ebenen %d: ab %s umbewertet: %q -> %q", i, day(d), v, after[d])
					break
				}
				newly = newly || v == "" && after[d] != ""
			}
			named := p.Rates != nil && slices.ContainsFunc(p.Rates.NewlyRated, func(l string) bool { return strings.HasPrefix(l, num+" ") })
			if newly != named {
				t.Errorf("drei Ebenen %d: neu bewertet %v, in der Vorschau %v", i, newly, named)
			}
		}
	}

	// Behaltene Stelle zwei Ebenen unter der Dublette, und Kreis über die ergänzte Hauptstelle: abgelehnt.
	blocked := func(name, src, dst string) {
		t.Helper()
		tx, err := e.pool.Begin(e.ctx)
		e.must(err)
		p, err := masterdata.PreviewTx(e.ctx, tx, masterdata.CostCenter, src, dst)
		_ = tx.Rollback(e.ctx)
		e.must(err)
		if len(p.Blockers) != 1 || !strings.Contains(p.Blockers[0], "direkt") {
			t.Errorf("%s Vorschau: %v", name, p.Blockers)
		}
		if _, err := masterdata.Merge(e.ctx, e.pool, masterdata.CostCenter, src, dst, "Test", e.admin, "Test"); !errors.Is(err, masterdata.ErrBlocked) {
			t.Errorf("%s Ausführung: %v", name, err)
		}
	}
	dup, _ := mk("")
	mid, _ := mk(dup)
	deep, _ := mk(mid)
	blocked("zwei Ebenen", dup, deep)
	root, _ := mk("")
	x, _ := mk(root)
	leaf, _ := mk(x)
	blocked("Kreis", leaf, root)

	// Gleichzeitig entfernter Satz: das Zusammenführen wartet und kopiert ihn nicht.
	{
		main, _ := mk("")
		src, _ := mk(main, "2026-01-01=40", "2026-06-01=70")
		dst, _ := mk(main, "2026-01-01=50")
		child, _ := mk(src)
		tx, err := e.pool.Begin(e.ctx)
		e.must(err)
		defer func() { _ = tx.Rollback(e.ctx) }()
		_, err = tx.Exec(e.ctx, `UPDATE cost_center_rates SET removed_at = now() WHERE cost_center_id = $1::uuid AND valid_from = '2026-06-01'`, src)
		e.must(err)
		done := make(chan error, 1)
		go func() {
			_, err := masterdata.Merge(context.Background(), e.pool, masterdata.CostCenter, src, dst, "Test", e.admin, "Test")
			done <- err
		}()
		time.Sleep(700 * time.Millisecond)
		e.must(tx.Commit(e.ctx))
		e.must(<-done)
		if got := effective(child)[200]; got != "40.00" {
			t.Errorf("entfernter Satz kopiert: %q", got)
		}
	}

	check("behaltene unverändert", []string{"2026-06-01=40"}, []string{"2026-01-01=50"},
		sub{where: "keep"})
}
