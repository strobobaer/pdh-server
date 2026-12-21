//go:build integration

// Stücklisten (0.82.312): Sicht und Rechte je Abteilung, Positionen (Teil, Freitext, Menge), Löschen nur
// Bereichsadministrator, Teil gelöscht → Position bleibt Freitext, Rechte aus der Migration 432.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run PartBom ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func newBomEnv(t *testing.T) *gaugeEnv {
	e := newGaugeEnv(t)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM part_boms WHERE name LIKE '%' || $1`, e.sfx)
	})
	return e
}

func (e *gaugeEnv) bom(name, dept string) string {
	e.t.Helper()
	return e.id(`INSERT INTO part_boms (name, department_id) VALUES ($1 || $2::text, NULLIF($3,'')::uuid) RETURNING id::text`, name, e.sfx, dept)
}

func (e *gaugeEnv) bomPart(tag string) (id, number string) {
	e.t.Helper()
	number = "BOM-" + tag + e.sfx
	by := e.user("bomc"+tag, e.role, false)
	id = e.id(`INSERT INTO spare_parts (part_number, name, unit, created_by) VALUES ($1::text, 'Lager ' || $1::text, 'Stk', $2::uuid) RETURNING id::text`, number, by)
	e.t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM spare_parts WHERE id = $1::uuid`, id) })
	return id, number
}

func TestPartBomRightsPerDepartment(t *testing.T) {
	e := newBomEnv(t)
	bA := e.bom("Satz A ", e.dA)
	bB := e.bom("Satz B ", e.dB)
	e.bom("Satz frei ", "")
	viewA := e.person("bva", "inventory.view@"+e.dA)
	editA := e.person("bea", "inventory.view@"+e.dA, "inventory.bom@"+e.dA)
	adminA := e.person("baa", "inventory.view@"+e.dA, "inventory.bom@"+e.dA, "inventory.admin@"+e.dA)
	e.inRepoRoot()

	// Liste: A und „ohne Abteilung“, nicht B
	w := e.serve("/inventory/boms", e.h.PartBomsPage, e.req("GET", "/inventory/boms?q="+e.sfx, viewA, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("Liste: %d %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if !strings.Contains(body, "Satz A ") || !strings.Contains(body, "Satz frei ") || strings.Contains(body, "Satz B ") {
		t.Errorf("Liste zeigt falsche Stücklisten: A=%v frei=%v B=%v", strings.Contains(body, "Satz A "), strings.Contains(body, "Satz frei "), strings.Contains(body, "Satz B "))
	}
	// Detail: fremde Abteilung wie unbekannt (kein Name)
	w = e.serve("/inventory/boms", e.h.PartBomsPage, e.req("GET", "/inventory/boms?bom="+bB, viewA, nil))
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "Satz B ") || !strings.Contains(w.Body.String(), "nicht sehen") {
		t.Errorf("fremde Stückliste: %d, Name sichtbar=%v", w.Code, strings.Contains(w.Body.String(), "Satz B "))
	}
	// Nur ansehen: keine Pflegeformulare
	w = e.serve("/inventory/boms", e.h.PartBomsPage, e.req("GET", "/inventory/boms?bom="+bA, viewA, nil))
	if strings.Contains(w.Body.String(), "data-bom-add") || strings.Contains(w.Body.String(), "data-bom-new") {
		t.Error("ohne inventory.bom dürfen keine Pflegeformulare erscheinen")
	}
	w = e.serve("/inventory/boms", e.h.PartBomsPage, e.req("GET", "/inventory/boms?bom="+bA, editA, nil))
	if !strings.Contains(w.Body.String(), "data-bom-add") || !strings.Contains(w.Body.String(), "data-bom-new") {
		t.Error("mit inventory.bom fehlen die Pflegeformulare")
	}

	post := func(pattern string, fn http.HandlerFunc, path, uid string, f url.Values) *http.Response {
		return e.serve(pattern, fn, e.req("POST", path, uid, f)).Result()
	}
	edit := url.Values{"name": {"Neu " + e.sfx}, "description": {"x"}, "department_id": {e.dA}, "active": {"1"}}
	for _, c := range []struct {
		who, bom string
		want     int
	}{{viewA, bA, 403}, {editA, bB, 403}, {editA, bA, 303}} {
		if res := post("/inventory/boms/{id}/edit", e.h.PartBomEditWeb, "/inventory/boms/"+c.bom+"/edit", c.who, edit); res.StatusCode != c.want {
			t.Errorf("edit %s: %d, erwartet %d", c.bom, res.StatusCode, c.want)
		}
	}
	// Neue Abteilung nur, wenn man dort pflegen darf
	edit.Set("department_id", e.dB)
	if res := post("/inventory/boms/{id}/edit", e.h.PartBomEditWeb, "/inventory/boms/"+bA+"/edit", editA, edit); !strings.Contains(res.Header.Get("Location"), "fehler=") {
		t.Errorf("Abteilung B ohne Recht: %v", res.Header.Get("Location"))
	}
	// Anlegen: in A ja, in B und ohne Abteilung nein
	for dept, ok := range map[string]bool{e.dA: true, e.dB: false, "": false} {
		res := post("/inventory/boms", e.h.PartBomCreateWeb, "/inventory/boms", editA, url.Values{"name": {"Anlage " + dept[:min(4, len(dept))] + e.sfx}, "department_id": {dept}})
		loc := res.Header.Get("Location")
		if ok != strings.Contains(loc, "ok=created") {
			t.Errorf("anlegen in %q: %s", dept, loc)
		}
	}
	// Doppelter Name in derselben Abteilung (Schreibweise egal)
	dup := url.Values{"name": {"Doppelt " + e.sfx}, "department_id": {e.dA}}
	post("/inventory/boms", e.h.PartBomCreateWeb, "/inventory/boms", editA, dup)
	dup.Set("name", "DOPPELT "+e.sfx)
	if res := post("/inventory/boms", e.h.PartBomCreateWeb, "/inventory/boms", editA, dup); !strings.Contains(res.Header.Get("Location"), "fehler=") {
		t.Errorf("doppelter Name: %s", res.Header.Get("Location"))
	}
	// Löschen nur mit inventory.admin
	if res := post("/inventory/boms/{id}/delete", e.h.PartBomDeleteWeb, "/inventory/boms/nicht-gueltig/delete", adminA, nil); res.StatusCode != 403 && res.StatusCode != 404 {
		t.Errorf("löschen mit ungültiger Kennung: %d", res.StatusCode)
	}
	if res := post("/inventory/boms/{id}/delete", e.h.PartBomDeleteWeb, "/inventory/boms/"+bA+"/delete", editA, nil); res.StatusCode != 403 {
		t.Errorf("löschen ohne inventory.admin: %d", res.StatusCode)
	}
	if res := post("/inventory/boms/{id}/delete", e.h.PartBomDeleteWeb, "/inventory/boms/"+bA+"/delete", adminA, nil); res.StatusCode != 303 {
		t.Errorf("löschen als Bereichsadministrator: %d", res.StatusCode)
	}
	if n := e.count(`SELECT count(*) FROM part_boms WHERE id = $1::uuid`, bA); n != 0 {
		t.Error("Stückliste blieb nach dem Löschen stehen")
	}
	// Fremde fremde Sicht: Stückliste B bleibt für A unberührt
	if n := e.count(`SELECT count(*) FROM part_boms WHERE id = $1::uuid`, bB); n != 1 {
		t.Error("Stückliste B wurde angefasst")
	}
}

func TestPartBomItems(t *testing.T) {
	e := newBomEnv(t)
	bom := e.bom("Positionen ", e.dA)
	partID, number := e.bomPart("P1")
	editA := e.person("bie", "inventory.view@"+e.dA, "inventory.bom@"+e.dA)
	viewA := e.person("biv", "inventory.view@"+e.dA)
	e.inRepoRoot()
	add := func(uid string, f url.Values) string {
		return e.serve("/inventory/boms/{id}/items", e.h.PartBomItemSaveWeb, e.req("POST", "/inventory/boms/"+bom+"/items", uid, f)).Result().Header.Get("Location")
	}
	// bekanntes Teil: verknüpft, Einheit vom Teil, Menge mit Dezimalkomma
	if loc := add(editA, url.Values{"number": {strings.ToLower(number)}, "qty": {"2,5"}}); !strings.Contains(loc, "ok=item_added") {
		t.Fatalf("bekanntes Teil: %s", loc)
	}
	var pid, unit string
	var qty float64
	e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(part_id::text,''), unit, qty::float8 FROM part_bom_items WHERE bom_id = $1::uuid`, bom).Scan(&pid, &unit, &qty))
	if pid != partID || unit != "Stk" || qty != 2.5 {
		t.Errorf("Position: part=%s unit=%s qty=%v", pid, unit, qty)
	}
	// unbekanntes Teil ohne Bezeichnung: Fehler; mit Bezeichnung: Freitext
	if loc := add(editA, url.Values{"number": {"GIBT-ES-NICHT"}, "qty": {"1"}}); !strings.Contains(loc, "fehler=") {
		t.Errorf("unbekanntes Teil ohne Name: %s", loc)
	}
	if loc := add(editA, url.Values{"number": {"GIBT-ES-NICHT"}, "name": {"Sonderdichtung"}, "qty": {"4"}}); !strings.Contains(loc, "ok=item_added") {
		t.Errorf("Freitext: %s", loc)
	}
	// ungültige Mengen
	for _, q := range []string{"0", "-1", "abc", "", "0,0001", "2000000"} {
		if loc := add(editA, url.Values{"number": {number}, "qty": {q}}); !strings.Contains(loc, "fehler=") {
			t.Errorf("Menge %q wurde angenommen: %s", q, loc)
		}
	}
	// ohne Recht
	if res := e.serve("/inventory/boms/{id}/items", e.h.PartBomItemSaveWeb, e.req("POST", "/inventory/boms/"+bom+"/items", viewA, url.Values{"number": {number}, "qty": {"1"}})).Result(); res.StatusCode != 403 {
		t.Errorf("Position ohne inventory.bom: %d", res.StatusCode)
	}
	if n := e.count(`SELECT count(*) FROM part_bom_items WHERE bom_id = $1::uuid`, bom); n != 2 {
		t.Errorf("Positionen: %d, erwartet 2", n)
	}
	// Seite zeigt die Marke „nicht im Lager“ genau einmal
	w := e.serve("/inventory/boms", e.h.PartBomsPage, e.req("GET", "/inventory/boms?bom="+bom, editA, nil))
	if c := strings.Count(w.Body.String(), `class="bl-free"`); c != 1 || !strings.Contains(w.Body.String(), "Sonderdichtung") {
		t.Errorf("Freitext-Marke: %d", c)
	}
	// Position ändern und entfernen
	var item string
	e.must(e.pool.QueryRow(e.ctx, `SELECT id::text FROM part_bom_items WHERE bom_id = $1::uuid AND part_id IS NULL`, bom).Scan(&item))
	r := e.serve("/inventory/boms/{id}/items/{iid}/edit", e.h.PartBomItemSaveWeb, e.req("POST", "/inventory/boms/"+bom+"/items/"+item+"/edit", editA,
		url.Values{"number": {"GIBT-ES-NICHT"}, "name": {"Sonderdichtung 2"}, "qty": {"6"}, "note": {"Pumpe"}})).Result()
	if !strings.Contains(r.Header.Get("Location"), "ok=item_saved") {
		t.Errorf("ändern: %s", r.Header.Get("Location"))
	}
	r = e.serve("/inventory/boms/{id}/items/{iid}/delete", e.h.PartBomItemDeleteWeb, e.req("POST", "/inventory/boms/"+bom+"/items/"+item+"/delete", editA, url.Values{})).Result()
	if !strings.Contains(r.Header.Get("Location"), "ok=item_deleted") {
		t.Errorf("entfernen: %s", r.Header.Get("Location"))
	}
	// Teil gelöscht: Position bleibt als Freitext mit Nummer und Name
	e.exec(`DELETE FROM spare_parts WHERE id = $1::uuid`, partID)
	var free, name string
	var still *string
	e.must(e.pool.QueryRow(e.ctx, `SELECT part_id::text, free_number, free_name FROM part_bom_items WHERE bom_id = $1::uuid`, bom).Scan(&still, &free, &name))
	if still != nil || !strings.EqualFold(free, number) || name == "" {
		t.Errorf("nach dem Löschen des Teils: part=%v nummer=%q name=%q", still, free, name)
	}
}

func TestPartBomMigrationRights(t *testing.T) {
	e := newBomEnv(t)
	var cat string
	e.must(e.pool.QueryRow(e.ctx, `SELECT category FROM permissions WHERE key = 'inventory.bom'`).Scan(&cat))
	if cat != "Lager" {
		t.Errorf("Kategorie: %q", cat)
	}
	// Wer inventory.edit hatte (Rolle), hat inventory.bom mit derselben Abteilungsebene – und umgekehrt keiner ohne
	var missing int
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM role_permissions rp
		JOIN permissions o ON o.id = rp.permission_id AND o.key = 'inventory.edit'
		WHERE NOT EXISTS (SELECT 1 FROM role_permissions x JOIN permissions p ON p.id = x.permission_id AND p.key = 'inventory.bom'
			WHERE x.role_id = rp.role_id AND (x.department_id IS NOT DISTINCT FROM rp.department_id OR x.department_id IS NULL))`).Scan(&missing))
	if missing != 0 {
		t.Errorf("%d Rollen mit inventory.edit ohne inventory.bom", missing)
	}
	var extra int
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM role_permissions x JOIN permissions p ON p.id = x.permission_id AND p.key = 'inventory.bom'
		WHERE NOT EXISTS (SELECT 1 FROM role_permissions rp JOIN permissions o ON o.id = rp.permission_id AND o.key = 'inventory.edit' WHERE rp.role_id = x.role_id)`).Scan(&extra))
	if extra != 0 {
		t.Errorf("%d Rollen haben inventory.bom ohne inventory.edit", extra)
	}
}
