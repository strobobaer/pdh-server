//go:build integration

// Abschluss im Wettlauf (Board per Ziehen und Assistent bzw. beide Server):
// genau ein Abschluss, jedes vorgemerkte Teil genau einmal gebucht.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run ResolveRace ./internal/modules/faults/
package faults

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"pdh/internal/modules/inventory"
)

func TestResolveRaceIntegration(t *testing.T) {
	dsn := os.Getenv("PDH_TEST_DSN")
	if dsn == "" {
		t.Skip("PDH_TEST_DSN nicht gesetzt")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	id := func(q string, args ...interface{}) string {
		t.Helper()
		var v string
		must(pool.QueryRow(ctx, q, args...).Scan(&v))
		return v
	}
	num := func(q string, args ...interface{}) float64 {
		t.Helper()
		var v float64
		must(pool.QueryRow(ctx, q, args...).Scan(&v))
		return v
	}
	sfx := strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")
	uid := id(`INSERT INTO users (username, email, password_hash, first_name, last_name, department, phone)
		VALUES ($1::text, $1::text || '@x', 'x', 'Wera', 'Wettlauf', '', '') RETURNING id::text`, "rr"+sfx)
	node := id(`INSERT INTO storage_nodes (name, type, created_by) VALUES ('Regal W'||$1::text, 'regal', $2::uuid) RETURNING id::text`, sfx, uid)
	part := id(`INSERT INTO spare_parts (part_number, name, unit, created_by) VALUES ('RR-'||$1::text, 'Riemen', 'Stk', $2::uuid) RETURNING id::text`, sfx, uid)
	var faults []string
	newFault := func(title string) string {
		f := id(`INSERT INTO faults (title, description, severity, status, created_by) VALUES ($1, '', 'medium', 'detected', $2::uuid) RETURNING id::text`, title+sfx, uid)
		faults = append(faults, f)
		return f
	}
	t.Cleanup(func() {
		bg := context.Background()
		for _, f := range faults {
			_, _ = pool.Exec(bg, `DELETE FROM record_history WHERE ref_id = $1::uuid`, f)
			_, _ = pool.Exec(bg, `DELETE FROM stock_movements WHERE fault_id = $1::uuid`, f)
			_, _ = pool.Exec(bg, `DELETE FROM faults WHERE id = $1::uuid`, f)
		}
		_, _ = pool.Exec(bg, `DELETE FROM stock_movements WHERE part_id = $1::uuid`, part)
		_, _ = pool.Exec(bg, `DELETE FROM spare_part_stock WHERE part_id = $1::uuid`, part)
		_, _ = pool.Exec(bg, `DELETE FROM spare_parts WHERE id = $1::uuid`, part)
		_, _ = pool.Exec(bg, `DELETE FROM storage_nodes WHERE id = $1::uuid`, node)
		_, _ = pool.Exec(bg, `DELETE FROM users WHERE id = $1::uuid`, uid)
	})

	inv := inventory.NewService(inventory.NewRepository(pool))
	SetInventoryService(inv)
	defer SetInventoryService(nil)
	repo := NewRepository(pool)
	svc := NewService(repo, nil)
	_, err = inv.Book(ctx, &inventory.BookMovementInput{PartID: part, Type: inventory.MovementIn, Qty: 10, StorageNodeID: node}, uid)
	must(err)
	stock := func() float64 {
		return num(`SELECT qty::float8 FROM spare_part_stock WHERE part_id=$1::uuid AND storage_node_id=$2::uuid`, part, node)
	}

	// 1) Viele gleichzeitige Abschlüsse (bedingt wie das Board, unbedingt wie der
	//    Assistent): genau einer gewinnt, das nicht reservierte Teil geht einmal ab.
	f := newFault("Wettlauf ")
	_, err = svc.AddAction(ctx, f, "Riemen getauscht", uid)
	must(err)
	_, err = repo.AddPendingPart(ctx, f, part, node, 2, uid) // nicht reserviert
	must(err)
	const n = 8
	var wg sync.WaitGroup
	var mu sync.Mutex
	wins, closedErrs := 0, 0
	var other []error
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			var ok bool
			var err error
			if i%2 == 0 {
				ok, err = svc.ResolveFrom(ctx, f, "detected", "Lösung", "Verschleiß", uid, true)
			} else {
				err = svc.Resolve(ctx, f, "Lösung", "Verschleiß", uid, true)
				ok = err == nil
				if errors.Is(err, ErrAlreadyClosed) {
					err = nil
				}
			}
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err != nil:
				other = append(other, err)
			case ok:
				wins++
			default:
				closedErrs++
			}
		}(i)
	}
	wg.Wait()
	if len(other) > 0 {
		t.Fatalf("unerwartete Fehler: %v", other)
	}
	if wins != 1 {
		t.Fatalf("Abschlüsse: %d, erwartet genau 1 (abgewiesen: %d)", wins, closedErrs)
	}
	if s := stock(); s != 8 {
		t.Errorf("Bestand %v, erwartet 8 (Teil genau einmal gebucht)", s)
	}
	if c := num(`SELECT COUNT(*)::float8 FROM stock_movements WHERE fault_id=$1::uuid AND type='out'`, f); c != 1 {
		t.Errorf("Warenausgänge: %v, erwartet 1", c)
	}
	if c := num(`SELECT COUNT(*)::float8 FROM record_history WHERE ref_id=$1::uuid AND action='resolved'`, f); c != 1 {
		t.Errorf("Verlaufseinträge „gelöst“: %v, erwartet 1", c)
	}

	// 2) Schon abgeschlossen: Resolve schließt nicht noch einmal ab, Lösung bleibt.
	if err := svc.Resolve(ctx, f, "Überschrieben", "Anders", uid, true); !errors.Is(err, ErrAlreadyClosed) {
		t.Fatalf("zweiter Abschluss: %v, erwartet ErrAlreadyClosed", err)
	}
	var res string
	must(pool.QueryRow(ctx, `SELECT COALESCE(resolution,'') FROM faults WHERE id=$1::uuid`, f).Scan(&res))
	if res != "Lösung" {
		t.Errorf("Lösung überschrieben: %q", res)
	}

	// 3) Buchung scheitert (Menge 0 lehnt das Lager ab): Eintrag kommt mit gleicher Kennung zurück.
	f2 := newFault("Buchung scheitert ")
	_, err = svc.AddAction(ctx, f2, "versucht", uid)
	must(err)
	pp, err := repo.AddPendingPart(ctx, f2, part, node, 0, uid)
	must(err)
	if err := svc.Resolve(ctx, f2, "x", "y", uid, false); err == nil {
		t.Fatal("Abschluss trotz gescheiterter Buchung")
	}
	if c := num(`SELECT COUNT(*)::float8 FROM fault_pending_parts WHERE id=$1::uuid AND NOT reserved`, pp.ID); c != 1 {
		t.Errorf("vorgemerktes Teil nach gescheiterter Buchung verloren: %v", c)
	}
	if s := stock(); s != 8 {
		t.Errorf("Bestand nach gescheiterter Buchung %v, erwartet 8", s)
	}
	_, _ = pool.Exec(ctx, `DELETE FROM fault_pending_parts WHERE id=$1::uuid`, pp.ID)
}
