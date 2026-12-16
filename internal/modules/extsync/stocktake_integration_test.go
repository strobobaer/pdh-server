package extsync

import (
	"context"
	"pdh/pkg/testdb"
	"strings"
	"testing"
	"time"

	"pdh/internal/modules/inventory"
)

// Laufende Inventur (Migration 250): Das Fremdsystem schließt einen Vorgang, dessen Reservierung an
// einem gezählten Lagerort liegt. Nur diese Zeile wartet, die übrigen laufen weiter; nach der
// Inventur holt der nächste Lauf den Abschluss ohne Zutun nach – auf beiden Wegen („Beendet am“ und
// Status „erledigt“).
func TestCloseWaitsForStocktake(t *testing.T) {
	for name, finish := range map[string]func(f *inFix, nr int64){
		"Beendet am": func(f *inFix, nr int64) { f.ff.set(nr, "Ende", time.Date(2026, 11, 20, 14, 0, 0, 0, time.UTC)) },
		"Status":     func(f *inFix, nr int64) { f.ff.set(nr, "Zustand", "erledigt") },
	} {
		t.Run(name, func(t *testing.T) {
			f := newClosedFix(t)
			ctx, pool := context.Background(), f.sf.pool
			f.endRow(1, "Mit Reservierung", "offen", nil)
			f.endRow(2, "Ohne", "offen", nil)
			f.mustRun()
			id1, _, _, _, _ := f.rec(k(1))
			id2, _, _, _, _ := f.rec(k(2))
			var node, part string
			must(t, pool.QueryRow(ctx, `INSERT INTO storage_nodes (name, type, created_by) VALUES ($1, 'regal', $2::uuid) RETURNING id::text`,
				"Regal "+f.tag, systemUser).Scan(&node))
			must(t, pool.QueryRow(ctx, `INSERT INTO spare_parts (part_number, name, unit, created_by) VALUES ($1, 'Lager 6204', 'Stk', $2::uuid) RETURNING id::text`,
				"CW-"+f.tag, systemUser).Scan(&part))
			t.Cleanup(func() {
				c := context.Background()
				_ = testdb.PurgeStock(c, pool, testdb.Scope{Nodes: []string{node}})
				_, _ = pool.Exec(c, `DELETE FROM ticket_pending_parts WHERE part_id = $1::uuid`, part)
				_ = testdb.PurgeStock(c, pool, testdb.Scope{Parts: []string{part}})
				_, _ = pool.Exec(c, `DELETE FROM spare_part_stock WHERE part_id = $1::uuid`, part)
				_, _ = pool.Exec(c, `DELETE FROM spare_parts WHERE id = $1::uuid`, part)
				_, _ = pool.Exec(c, `DELETE FROM storage_nodes WHERE id = $1::uuid`, node)
			})
			inv := inventory.NewService(inventory.NewRepository(pool))
			_, err := inv.Book(ctx, &inventory.BookMovementInput{PartID: part, Type: inventory.MovementIn, Qty: 10, StorageNodeID: node}, systemUser)
			must(t, err)
			_, err = inv.Reserve(ctx, "ticket", id1, part, node, 2, systemUser)
			must(t, err)
			s, items, err := inv.CreateStocktake(ctx, &inventory.CreateStocktakeInput{FromNodeID: node, ToNodeID: node}, systemUser, func([]string) error { return nil })
			must(t, err)

			finish(f, 1)
			finish(f, 2)
			run := f.run(RunOptions{})
			if run.Failed != 1 || len(run.Errors) != 1 {
				t.Fatalf("Lauf während der Inventur: %d fehlerhaft, %+v – erwartet genau eine Zeile", run.Failed, run.Errors)
			}
			if msg := run.Errors[0].Message; !strings.Contains(msg, "läuft die Inventur") || strings.Contains(msg, "SQLSTATE") {
				t.Errorf("Meldung der Zeile: %q", msg)
			}
			if c := f.ticketClose(id1); c.status != "open" {
				t.Errorf("Vorgang mit Reservierung: %+v, erwartet offen", c)
			}
			if c := f.ticketClose(id2); c.status != "resolved" {
				t.Errorf("Vorgang ohne Reservierung: %+v, erwartet erledigt", c)
			}
			if n := f.count(`SELECT count(*) FROM ticket_pending_parts WHERE ticket_id = $1::uuid AND reserved`, id1); n != 1 {
				t.Errorf("Reservierung: %d, erwartet 1", n)
			}

			seven := 7.0
			must(t, inv.SubmitCounts(ctx, s.ID, &inventory.SubmitCountsInput{Items: []inventory.CountItemInput{{ItemID: items[0].ID, CountedQty: &seven}}}, systemUser))
			must(t, inv.BookStocktakeChecked(ctx, s.ID, systemUser, func([]inventory.PartAtNode) error { return nil },
				inventory.BookStocktakeOpts{WithoutConfirmationReason: "Test ohne Bestätigung"}))
			f.mustRun() // im Fremdsystem hat sich nichts mehr geändert
			if c := f.ticketClose(id1); c.status != "resolved" {
				t.Errorf("nach der Inventur: %+v, erwartet erledigt", c)
			}
			var stock float64
			must(t, pool.QueryRow(ctx, `SELECT qty::float8 FROM spare_part_stock WHERE part_id = $1::uuid AND storage_node_id = $2::uuid`, part, node).Scan(&stock))
			if stock != 9 {
				t.Errorf("Bestand %v, erwartet 9 (gezählt 7, zurück 2)", stock)
			}
		})
	}
}
