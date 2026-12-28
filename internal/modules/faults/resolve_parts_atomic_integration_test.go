//go:build integration

// Abschluss mit vorgemerkten Teilen ganz oder gar nicht: scheitert eine Buchung,
// bleiben alle Einträge der Merkliste, keine Bewegung ist gebucht (auch nicht die
// eines vorher erfolgreich gebuchten Teils) und die Störung bleibt offen.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run ResolvePartsAtomic ./internal/modules/faults/
package faults

import (
	"context"
	"os"
	"pdh/pkg/testdb"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"pdh/internal/modules/inventory"
)

func TestResolvePartsAtomicIntegration(t *testing.T) {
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
		VALUES ($1::text, $1::text || '@x', 'x', 'Gisela', 'Ganzodergar', '', '') RETURNING id::text`, "pa"+sfx)
	nodeA := id(`INSERT INTO storage_nodes (name, type, created_by) VALUES ('Regal A'||$1::text, 'regal', $2::uuid) RETURNING id::text`, sfx, uid)
	nodeB := id(`INSERT INTO storage_nodes (name, type, created_by) VALUES ('Regal B'||$1::text, 'regal', $2::uuid) RETURNING id::text`, sfx, uid)
	part := id(`INSERT INTO spare_parts (part_number, name, unit, created_by) VALUES ('PA-'||$1::text, 'Lager', 'Stk', $2::uuid) RETURNING id::text`, sfx, uid)
	f := id(`INSERT INTO faults (title, description, severity, status, created_by) VALUES ('Ganz oder gar nicht '||$1::text, '', 'medium', 'detected', $2::uuid) RETURNING id::text`, sfx, uid)
	var session string
	t.Cleanup(func() {
		bg := context.Background()
		if session != "" {
			_ = testdb.PurgeStock(bg, pool, testdb.Scope{Sessions: []string{session}})
		}
		_, _ = pool.Exec(bg, `DELETE FROM record_history WHERE ref_id = $1::uuid`, f)
		_, _ = pool.Exec(bg, `DELETE FROM fault_pending_parts WHERE fault_id = $1::uuid`, f)
		_ = testdb.PurgeStock(bg, pool, testdb.Scope{Parts: []string{part}})
		_, _ = pool.Exec(bg, `DELETE FROM faults WHERE id = $1::uuid`, f)
		_, _ = pool.Exec(bg, `DELETE FROM spare_part_stock WHERE part_id = $1::uuid`, part)
		_, _ = pool.Exec(bg, `DELETE FROM spare_parts WHERE id = $1::uuid`, part)
		_, _ = pool.Exec(bg, `DELETE FROM storage_nodes WHERE id IN ($1::uuid, $2::uuid)`, nodeA, nodeB)
		_, _ = pool.Exec(bg, `DELETE FROM users WHERE id = $1::uuid`, uid)
	})

	inv := inventory.NewService(inventory.NewRepository(pool))
	SetInventoryService(inv)
	defer SetInventoryService(nil)
	repo := NewRepository(pool)
	svc := NewService(repo, nil)
	for _, n := range []string{nodeA, nodeB} {
		_, err = inv.Book(ctx, &inventory.BookMovementInput{PartID: part, Type: inventory.MovementIn, Qty: 10, StorageNodeID: n}, uid)
		must(err)
	}
	stock := func(node string) float64 {
		return num(`SELECT qty::float8 FROM spare_part_stock WHERE part_id=$1::uuid AND storage_node_id=$2::uuid`, part, node)
	}
	_, err = svc.AddAction(ctx, f, "Lager getauscht", uid)
	must(err)
	// erst ein Teil, das sich buchen ließe, dann eins an einem gesperrten Lagerort
	_, err = repo.AddPendingPart(ctx, f, part, nodeA, 2, uid)
	must(err)
	_, err = repo.AddPendingPart(ctx, f, part, nodeB, 3, uid)
	must(err)
	// dazu eine Reservierung (schon abgebucht): auch ihr Verbrauch gehört zum Ganzen
	_, err = inv.Reserve(ctx, "fault", f, part, nodeA, 1, uid)
	must(err)
	reserved := func() float64 {
		return num(`SELECT count(*)::float8 FROM fault_pending_parts WHERE fault_id=$1::uuid AND reserved`, f)
	}
	session = id(`INSERT INTO inventory_sessions (from_node_id, to_node_id, status, created_by) VALUES ($1::uuid, $1::uuid, 'open', $2::uuid) RETURNING id::text`, nodeB, uid)
	_ = id(`INSERT INTO inventory_session_items (session_id, storage_node_id) VALUES ($1::uuid, $2::uuid) RETURNING id::text`, session, nodeB)
	_ = id(`INSERT INTO inventory_session_nodes (session_id, node_id) VALUES ($1::uuid, $2::uuid) RETURNING node_id::text`, session, nodeB)

	if err := svc.Resolve(ctx, f, "Lösung", "Verschleiß", uid, false); err == nil {
		t.Fatal("Abschluss trotz gesperrtem Lagerort")
	}
	if n := num(`SELECT count(*)::float8 FROM fault_pending_parts WHERE fault_id=$1::uuid`, f); n != 3 {
		t.Errorf("Merkliste nach gescheiterter Buchung: %v Einträge, erwartet 3", n)
	}
	if n := reserved(); n != 1 {
		t.Errorf("Reservierungen nach gescheiterter Buchung: %v, erwartet 1 (nicht verbraucht)", n)
	}
	if n := num(`SELECT count(*)::float8 FROM stock_movements WHERE fault_id=$1::uuid`, f); n != 1 {
		t.Errorf("Bewegungen nach gescheiterter Buchung: %v, erwartet 1 (nur die Reservierung)", n)
	}
	if a, b := stock(nodeA), stock(nodeB); a != 9 || b != 10 {
		t.Errorf("Bestand nach gescheiterter Buchung %v/%v, erwartet 9/10", a, b)
	}
	if open := num(`SELECT (archived_at IS NULL AND status::text <> 'resolved')::int::float8 FROM faults WHERE id=$1::uuid`, f); open != 1 {
		t.Error("Störung nach gescheiterter Buchung abgeschlossen")
	}

	// Sperre weg: derselbe Abschluss gelingt, beide Teile einmal gebucht
	err = testdb.PurgeStock(ctx, pool, testdb.Scope{Sessions: []string{session}})
	must(err)
	session = ""
	must(svc.Resolve(ctx, f, "Lösung", "Verschleiß", uid, false))
	if n := num(`SELECT count(*)::float8 FROM fault_pending_parts WHERE fault_id=$1::uuid`, f); n != 0 {
		t.Errorf("Merkliste nach Abschluss: %v Einträge, erwartet 0", n)
	}
	if a, b := stock(nodeA), stock(nodeB); a != 7 || b != 7 {
		t.Errorf("Bestand nach Abschluss %v/%v, erwartet 7/7", a, b)
	}
	if st := id(`SELECT status::text FROM faults WHERE id=$1::uuid`, f); st != "resolved" {
		t.Errorf("Status %q, erwartet resolved", st)
	}
}
