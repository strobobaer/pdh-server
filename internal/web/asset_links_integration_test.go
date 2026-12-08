//go:build integration

// Verknüpfungen zwischen Geräten (asset_links): Tabelle, Löschauslöser, Feldsätze.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run AssetLinks ./internal/web/
package web

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

// assetLinkEnv: Umgebung der Verknüpfungs-Tests (Aufgaben 4 bis 7 erweitern den Router).
type assetLinkEnv struct {
	*atEnv
	h      *Handler
	router chi.Router
}

func newAssetLinkEnv(t *testing.T) *assetLinkEnv {
	t.Helper()
	e := newATEnv(t)
	h := &Handler{db: e.pool, rbac: e.rb, jwtSecret: "test-geheim"}
	return &assetLinkEnv{atEnv: e, h: h, router: chi.NewRouter()}
}

// asset legt eine Anlage mit Typ an; Aufräumen löscht sie samt Verknüpfungen.
func (e *assetLinkEnv) asset(name, typ, dept, parent string) string {
	e.t.Helper()
	i := e.id(`INSERT INTO infrastructure (name, type, department_id, parent_id)
		VALUES ($1, $2::infra_type, NULLIF($3,'')::uuid, NULLIF($4,'')::uuid) RETURNING id::text`,
		name+e.sfx, typ, dept, parent)
	e.t.Cleanup(func() {
		bg := e.ctx
		_, _ = e.pool.Exec(bg, `DELETE FROM asset_links WHERE from_id = $1::uuid OR to_id = $1::uuid`, i)
		_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_id = $1::uuid`, i)
		_, _ = e.pool.Exec(bg, `DELETE FROM infrastructure WHERE id = $1::uuid`, i)
	})
	return i
}

func (e *assetLinkEnv) link(from, to, role string) error {
	_, err := e.pool.Exec(e.ctx, `INSERT INTO asset_links (from_kind, from_id, to_kind, to_id, role)
		VALUES ('infrastructure', $1::uuid, 'infrastructure', $2::uuid, $3)`, from, to, role)
	return err
}

func (e *assetLinkEnv) count(q string, args ...any) int {
	e.t.Helper()
	var n int
	e.must(e.pool.QueryRow(e.ctx, q, args...).Scan(&n))
	return n
}

func (e *assetLinkEnv) history(ref, field string) (old, newv string, n int) {
	e.t.Helper()
	n = e.count(`SELECT count(*) FROM record_history WHERE ref_type='infrastructure' AND ref_id=$1::uuid AND field_name=$2`, ref, field)
	if n > 0 {
		e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(old_value,''), COALESCE(new_value,'') FROM record_history
			WHERE ref_type='infrastructure' AND ref_id=$1::uuid AND field_name=$2 ORDER BY created_at DESC LIMIT 1`, ref, field).Scan(&old, &newv))
	}
	return
}

func TestAssetLinksMigrationIntegration(t *testing.T) {
	e := newAssetLinkEnv(t)

	// Enum: alle acht neuen Werte da
	var enum []string
	e.must(e.pool.QueryRow(e.ctx, `SELECT array_agg(v::text) FROM unnest(enum_range(NULL::infra_type)) v`).Scan(&enum))
	for _, w := range []string{"group", "vehicle", "trailer", "pressure_device", "hydraulic_unit", "hose", "building_part", "building_system"} {
		found := false
		for _, v := range enum {
			if v == w {
				found = true
			}
		}
		if !found {
			t.Errorf("Enum-Wert %s fehlt", w)
		}
	}

	a := e.asset("AL Stapler ", "vehicle", "", "")
	h1 := e.asset("AL Halle1 ", "building", "", "")
	h2 := e.asset("AL Halle2 ", "building", "", "")

	if err := e.link(a, h1, "located_at"); err != nil {
		t.Fatalf("Standort: %v", err)
	}
	if err := e.link(a, h2, "located_at"); err == nil {
		t.Error("zweiter Standort sollte an der Eindeutigkeit scheitern")
	}
	if err := e.link(a, a, "part_of"); err == nil {
		t.Error("Selbstbezug sollte scheitern")
	}
	if err := e.link(a, h2, "xyz"); err == nil {
		t.Error("unbekannte Rolle sollte scheitern")
	}
	if err := e.link(a, h1, "part_of"); err != nil {
		t.Fatalf("part_of h1: %v", err)
	}
	if err := e.link(a, h2, "part_of"); err != nil {
		t.Fatalf("part_of h2: %v", err)
	}
	if n := e.count(`SELECT count(*) FROM asset_links WHERE from_id=$1::uuid AND role='part_of'`, a); n != 2 {
		t.Errorf("part_of: %d Zeilen, erwartet 2", n)
	}
	// Menge: nur bei uses_part und dann > 0
	if _, err := e.pool.Exec(e.ctx, `INSERT INTO asset_links (from_kind, from_id, to_kind, to_id, role, qty)
		VALUES ('infrastructure', $1::uuid, 'infrastructure', $2::uuid, 'supplies', 1)`, a, h2); err == nil {
		t.Error("Menge bei supplies sollte scheitern")
	}
	if _, err := e.pool.Exec(e.ctx, `INSERT INTO asset_links (from_kind, from_id, to_kind, to_id, role, qty)
		VALUES ('infrastructure', $1::uuid, 'spare_part', pdh_uuid_v7(), 'uses_part', 0)`, a); err == nil {
		t.Error("uses_part mit Menge 0 sollte scheitern")
	}

	// Ziel gelöscht: Verknüpfungen weg, Historie am Gerät
	e.exec(`DELETE FROM infrastructure WHERE id=$1::uuid`, h1)
	if n := e.count(`SELECT count(*) FROM asset_links WHERE to_id=$1::uuid OR from_id=$1::uuid`, h1); n != 0 {
		t.Errorf("nach dem Löschen noch %d Verknüpfungen", n)
	}
	if old, nv, n := e.history(a, "link_located_at"); n != 1 || old != h1 || nv != "" {
		t.Errorf("Historie link_located_at: n=%d old=%q new=%q", n, old, nv)
	}
	if old, _, n := e.history(a, "link_part_of"); n != 1 || old != h1 {
		t.Errorf("Historie link_part_of: n=%d old=%q", n, old)
	}
	// Gerät gelöscht: Historie an der Gegenseite
	e.exec(`DELETE FROM infrastructure WHERE id=$1::uuid`, a)
	if n := e.count(`SELECT count(*) FROM asset_links WHERE from_id=$1::uuid`, a); n != 0 {
		t.Errorf("Verknüpfungen des gelöschten Geräts: %d", n)
	}
	if old, _, n := e.history(h2, "linked_part_of"); n != 1 || old != a {
		t.Errorf("Historie linked_part_of: n=%d old=%q", n, old)
	}

	// Feldsätze
	for name, am := range map[string]string{"Fahrzeug": "vehicle", "Druckgerät": "pressure_device", "Schlauchleitung": "hose", "Brandmeldeanlage": ""} {
		var got string
		if err := e.pool.QueryRow(e.ctx, `SELECT auto_match FROM field_sets WHERE module='infrastructure' AND name=$1 AND active`, name).Scan(&got); err != nil {
			t.Errorf("Feldsatz %s: %v", name, err)
		} else if got != am {
			t.Errorf("Feldsatz %s: auto_match %q, erwartet %q", name, got, am)
		}
	}
	if n := e.count(`SELECT count(*) FROM field_defs d JOIN field_sets s ON s.id=d.field_set_id
		WHERE s.module='infrastructure' AND s.name='Schlauchleitung' AND s.active`); n != 12 {
		t.Errorf("Schlauchleitung: %d Felder, erwartet 12 (4 + 8)", n)
	}
	if n := e.count(`SELECT count(*) FROM field_options o JOIN field_defs d ON d.id=o.field_id JOIN field_sets s ON s.id=d.field_set_id
		WHERE s.module='infrastructure' AND s.name='Schlauchleitung' AND d.name='Anschluss A Bauform'`); n != 11 {
		t.Errorf("Anschluss A Bauform: %d Werte, erwartet 11", n)
	}
	// Wächter: Materialangaben gehören in den Lagerstamm
	if n := e.count(`SELECT count(*) FROM field_defs d JOIN field_sets s ON s.id=d.field_set_id
		WHERE s.module='infrastructure' AND s.name='Schlauchleitung' AND d.name IN ('Nennweite','Länge','Betriebsdruck','Medium')`); n != 0 {
		t.Errorf("Schlauchleitung bringt %d Materialfelder mit", n)
	}

	// Doppel-Schutz: Feldsatz-Teil noch einmal ausführen
	raw, err := os.ReadFile("../../migrations/265_asset_links.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?s)-- feldsaetze:begin(.*)-- feldsaetze:end`).FindStringSubmatch(string(raw))
	if m == nil {
		t.Fatal("Markierungen feldsaetze:begin/end fehlen")
	}
	tx, err := e.pool.Begin(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(e.ctx)
	if _, err := tx.Exec(e.ctx, `UPDATE field_sets SET active=false WHERE module='infrastructure' AND name='Fahrzeug' AND active`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(e.ctx, `INSERT INTO field_sets (module, name) VALUES ('infrastructure', 'fahrzeug')`); err != nil {
		t.Fatal(err)
	}
	var before int
	_ = tx.QueryRow(e.ctx, `SELECT count(*) FROM field_defs`).Scan(&before)
	if _, err := tx.Exec(e.ctx, strings.TrimSpace(m[1])); err != nil {
		t.Fatalf("Feldsatz-Teil wiederholt: %v", err)
	}
	var after, sets, fahrzeugDefs int
	_ = tx.QueryRow(e.ctx, `SELECT count(*) FROM field_defs`).Scan(&after)
	_ = tx.QueryRow(e.ctx, `SELECT count(*) FROM field_sets WHERE module='infrastructure' AND active AND lower(name)='fahrzeug'`).Scan(&sets)
	_ = tx.QueryRow(e.ctx, `SELECT count(*) FROM field_defs d JOIN field_sets s ON s.id=d.field_set_id
		WHERE s.module='infrastructure' AND s.active AND lower(s.name)='fahrzeug'`).Scan(&fahrzeugDefs)
	if after != before {
		t.Errorf("Wiederholung legte %d Felder an", after-before)
	}
	if sets != 1 || fahrzeugDefs != 0 {
		t.Errorf("Fahrzeug: %d Sätze, %d Felder (erwartet 1 und 0)", sets, fahrzeugDefs)
	}
}
