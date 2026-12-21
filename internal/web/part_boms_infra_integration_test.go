//go:build integration

// Stücklisten an der Anlage (0.82.315): Reiter „Ersatzteile“ mit Sicht je Abteilung, Summe und Einzelbuchungen (eigene
// immer, fremde nur mit inventory.view an der Anlage), nur Buchungen, die auch die Auswertung zählt (keine Reservierung),
// Bestätigung nur durch die verantwortliche Person oder den Bereichsadministrator, Anhängen und Lösen im Editor der
// Stückliste mit infrastructure.edit, Migration 434.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'InfraParts|BomInfra' ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"pdh/pkg/testdb"
)

func (e *gaugeEnv) getPartsTab(uid, infra string) (int, string) {
	e.t.Helper()
	w := e.serve("/infrastructure/{id}/parts-tab", e.h.InfraPartsTab, e.req("GET", "/infrastructure/"+infra+"/parts-tab", uid, nil))
	return w.Code, w.Body.String()
}

func (e *gaugeEnv) move(part, typ, infraFault, by string, before, after int) {
	e.t.Helper()
	e.exec(`INSERT INTO stock_movements (part_id, type, qty, qty_before, qty_after, created_by, fault_id)
		VALUES ($1::uuid, $2::stock_movement_type, 1, $3, $4, $5::uuid, $6::uuid)`, part, typ, before, after, by, infraFault)
}

func TestInfraPartsTabSightAndSums(t *testing.T) {
	e := newBomEnv(t)
	in := e.infra("PartsTab", e.dA, "")
	other := e.person("ptother", "inventory.view@"+e.dA)
	// faults.view: Teile über Vorgänge einer Art ohne Ansichtsrecht zählt die Auswertung der Person nicht (wie die Historie)
	viewer := e.person("ptview", "infrastructure.view@"+e.dA, "inventory.view@"+e.dA, "faults.view")
	plain := e.person("ptplain", "infrastructure.view@"+e.dA, "faults.view") // sieht die Anlage, aber keine Lagerbewegungen
	stranger := e.person("ptfremd", "infrastructure.view@"+e.dB)
	p1, n1 := e.bomPart("T1")
	p2, n2 := e.bomPart("T2")
	fault := e.id(`INSERT INTO faults (title, status, infrastructure_id, created_by) VALUES ('PT-Stoerung', 'detected'::fault_status, $1::uuid, $2::uuid) RETURNING id::text`, in, other)
	t.Cleanup(func() {
		bg := context.Background()
		_ = testdb.PurgeStock(bg, e.pool, testdb.Scope{Parts: []string{p1, p2}})
		_, _ = e.pool.Exec(bg, `DELETE FROM faults WHERE id = $1::uuid`, fault)
	})
	// Teil 1: zweimal entnommen (einmal fremd, einmal von „plain“), einmal zurückgebucht; Teil 2 nur reserviert (zählt nicht)
	e.move(p1, "out", fault, other, 5, 4)
	e.move(p1, "out", fault, plain, 4, 3)
	e.move(p1, "in", fault, other, 3, 4)
	e.move(p2, "reserve", fault, other, 5, 5)
	bom := e.bom("Anlagensatz ", e.dA)
	e.exec(`UPDATE part_boms SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, bom, in)
	e.exec(`INSERT INTO part_bom_items (bom_id, pos, part_id, free_number, free_name, qty) VALUES ($1::uuid, 1, $2::uuid, $3, 'x', 1), ($1::uuid, 2, NULL, 'F-1', 'Sonderteil', 2)`, bom, p1, n1)
	e.inRepoRoot()

	// Fremde Abteilung: keine Sicht auf die Anlage
	if code, _ := e.getPartsTab(stranger, in); code != http.StatusForbidden {
		t.Errorf("fremde Abteilung: %d", code)
	}
	// Mit Lagerrecht: Stückliste, Summe 1 (2 raus, 1 zurück), alle 3 Buchungen, Reservierung nicht
	code, body := e.getPartsTab(viewer, in)
	if code != http.StatusOK {
		t.Fatalf("Reiter: %d %s", code, body)
	}
	if !strings.Contains(body, "Anlagensatz ") || !strings.Contains(body, "1 nicht im Lager") {
		t.Errorf("Stückliste fehlt: %s", body)
	}
	if !strings.Contains(body, n1) || strings.Contains(body, n2) {
		t.Errorf("Teile: n1=%v n2(Reservierung)=%v", strings.Contains(body, n1), strings.Contains(body, n2))
	}
	if !strings.Contains(body, `<td class="ip-num">1 Stk</td>`) {
		t.Errorf("Summe nicht 1 Stk: %s", body)
	}
	if c := strings.Count(body, "<li>"); c != 3 {
		t.Errorf("Einzelbuchungen mit Recht: %d, erwartet 3", c)
	}
	// Ohne Lagerrecht: Summe ja, Einzelbuchungen nur die eigene (1), kein Link in die Lagerbewegungen, Stücklistenname ohne Link
	code, body = e.getPartsTab(plain, in)
	if code != http.StatusOK || !strings.Contains(body, n1) || !strings.Contains(body, `<td class="ip-num">1 Stk</td>`) {
		t.Fatalf("ohne Lagerrecht: %d %s", code, body)
	}
	if c := strings.Count(body, "<li>"); c != 1 {
		t.Errorf("eigene Einzelbuchungen: %d, erwartet 1", c)
	}
	if strings.Contains(body, "/inventory/movements") || strings.Contains(body, "/inventory/boms?bom=") {
		t.Error("Links in das Lager ohne inventory.view")
	}
	if !strings.Contains(body, "Anlagensatz ") {
		t.Error("wer die Anlage sieht, sieht auch den Namen der Stückliste")
	}
}

func TestInfraPartConfirm(t *testing.T) {
	e := newBomEnv(t)
	in := e.infra("PartsConfirm", e.dA, "")
	part, number := e.bomPart("C1")
	resp := e.person("pcresp", "infrastructure.view@"+e.dA, "infrastructure.edit@"+e.dA, "inventory.view@"+e.dA, "faults.view")
	editor := e.person("pcedit", "infrastructure.view@"+e.dA, "infrastructure.edit@"+e.dA)
	admin := e.person("pcadm", "infrastructure.view@"+e.dA, "infrastructure.edit@"+e.dA, "infrastructure.admin@"+e.dA)
	viewer := e.person("pcview", "infrastructure.view@"+e.dA)
	e.exec(`UPDATE infrastructure SET responsible_to = $2::uuid WHERE id = $1::uuid`, in, resp)
	e.inRepoRoot()
	post := func(uid, kind string) int {
		return e.serve("/infrastructure/{id}/parts-confirm", e.h.InfraPartConfirmWeb,
			e.req("POST", "/infrastructure/"+in+"/parts-confirm", uid, url.Values{"part_id": {part}, "kind": {kind}})).Code
	}
	kind := func() string {
		return e.id(`SELECT COALESCE((SELECT kind FROM infra_part_confirmations WHERE infrastructure_id = $1::uuid AND part_id = $2::uuid), '')`, in, part)
	}
	// Nicht verantwortlich und kein Administrator: nichts
	for _, who := range []string{editor, viewer} {
		if c := post(who, "original"); c != http.StatusForbidden {
			t.Errorf("ohne Verantwortung: %d", c)
		}
	}
	if kind() != "" {
		t.Fatal("Bestätigung ohne Recht gespeichert")
	}
	// Verantwortliche Person: Originalteil, dann Alternativartikel (überschreibt), Eintrag im Verlauf der Anlage
	if c := post(resp, "original"); c != http.StatusSeeOther || kind() != "original" {
		t.Errorf("Originalteil: %d %q", c, kind())
	}
	if c := post(resp, "alternative"); c != http.StatusSeeOther || kind() != "alternative" {
		t.Errorf("Alternativartikel: %d %q", c, kind())
	}
	if n := e.count(`SELECT count(*) FROM infra_part_confirmations WHERE infrastructure_id = $1::uuid`, in); n != 1 {
		t.Errorf("Zeilen: %d, erwartet 1", n)
	}
	if n := e.count(`SELECT count(*) FROM record_history WHERE ref_type = 'infrastructure' AND ref_id = $1::uuid AND field_name = 'Ersatzteil'`, in); n != 2 {
		t.Errorf("Verlauf: %d, erwartet 2", n)
	}
	// Ungültige Art, unbekanntes Teil
	if loc := e.serve("/infrastructure/{id}/parts-confirm", e.h.InfraPartConfirmWeb,
		e.req("POST", "/infrastructure/"+in+"/parts-confirm", resp, url.Values{"part_id": {part}, "kind": {"egal"}})).Header().Get("Location"); !strings.Contains(loc, "msg=") || kind() != "alternative" {
		t.Errorf("ungültige Art: %s %q", loc, kind())
	}
	// Die Anzeige zeigt die Bestätigung samt Knöpfen für die verantwortliche Person, nicht für die anderen
	_, body := e.getPartsTab(resp, in)
	if !strings.Contains(body, number) || !strings.Contains(body, `data-kind="alternative"`) || !strings.Contains(body, "parts-confirm") {
		t.Errorf("Anzeige der Verantwortlichen: %s", body)
	}
	if _, body = e.getPartsTab(viewer, in); strings.Contains(body, "parts-confirm") {
		t.Error("Knöpfe zum Bestätigen ohne Recht")
	}
	// Bereichsadministrator der Anlage darf, auch ohne Verantwortung; zurücknehmen geht
	if c := post(admin, "clear"); c != http.StatusSeeOther || kind() != "" {
		t.Errorf("zurücknehmen als Bereichsadministrator: %d %q", c, kind())
	}
}

func TestBomInfraAttach(t *testing.T) {
	e := newBomEnv(t)
	in := e.infra("BomAnlage", e.dA, "")
	other := e.infra("BomAnlageB", e.dB, "")
	bom := e.bom("Anhang ", e.dA)
	full := e.person("baf", "inventory.view@"+e.dA, "inventory.bom@"+e.dA, "infrastructure.view@"+e.dA, "infrastructure.edit@"+e.dA)
	noInfra := e.person("ban", "inventory.view@"+e.dA, "inventory.bom@"+e.dA)
	e.inRepoRoot()
	edit := func(uid string, f url.Values) string {
		f.Set("name", "Anhang "+e.sfx)
		f.Set("department_id", e.dA)
		f.Set("active", "1")
		return e.serve("/inventory/boms/{id}/edit", e.h.PartBomEditWeb, e.req("POST", "/inventory/boms/"+bom+"/edit", uid, f)).Header().Get("Location")
	}
	cur := func() string {
		return e.id(`SELECT COALESCE(infrastructure_id::text, '') FROM part_boms WHERE id = $1::uuid`, bom)
	}
	// Ohne infrastructure.edit: Fehler, nichts geändert; ohne das Feld bleibt die Anlage unberührt
	if loc := edit(noInfra, url.Values{"infrastructure_id": {in}}); !strings.Contains(loc, "fehler=") || cur() != "" {
		t.Errorf("anhängen ohne Recht: %s %q", loc, cur())
	}
	// Eine Anlage einer fremden Abteilung: auch mit dem Recht in A nicht
	if loc := edit(full, url.Values{"infrastructure_id": {other}}); !strings.Contains(loc, "fehler=") || cur() != "" {
		t.Errorf("anhängen an fremde Anlage: %s %q", loc, cur())
	}
	if loc := edit(full, url.Values{"infrastructure_id": {in}}); !strings.Contains(loc, "ok=saved") || cur() != in {
		t.Fatalf("anhängen: %s %q", loc, cur())
	}
	if n := e.count(`SELECT count(*) FROM record_history WHERE ref_type = 'infrastructure' AND ref_id = $1::uuid AND field_name = 'Stückliste'`, in); n != 1 {
		t.Errorf("Verlauf der Anlage: %d, erwartet 1", n)
	}
	// Speichern ohne das Feld (altes Formular) und ohne Recht an der Anlage lässt die Anlage stehen
	if loc := edit(noInfra, url.Values{}); !strings.Contains(loc, "ok=saved") || cur() != in {
		t.Errorf("Speichern ohne Feld: %s %q", loc, cur())
	}
	// Dasselbe Feld unverändert: auch ohne Recht an der Anlage erlaubt
	if loc := edit(noInfra, url.Values{"infrastructure_id": {in}}); !strings.Contains(loc, "ok=saved") || cur() != in {
		t.Errorf("unverändert: %s %q", loc, cur())
	}
	// Lösen braucht das Recht an der bisherigen Anlage
	if loc := edit(noInfra, url.Values{"infrastructure_id": {""}}); !strings.Contains(loc, "fehler=") || cur() != in {
		t.Errorf("lösen ohne Recht: %s %q", loc, cur())
	}
	if loc := edit(full, url.Values{"infrastructure_id": {""}}); !strings.Contains(loc, "ok=saved") || cur() != "" {
		t.Errorf("lösen: %s %q", loc, cur())
	}
	// Die Seite zeigt die Auswahl nur mit Recht zum Pflegen und nennt die Anlage
	e.exec(`UPDATE part_boms SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, bom, in)
	w := e.serve("/inventory/boms", e.h.PartBomsPage, e.req("GET", "/inventory/boms?bom="+bom, full, nil))
	if !strings.Contains(w.Body.String(), `name="infrastructure_id"`) || !strings.Contains(w.Body.String(), "BomAnlage") {
		t.Error("Auswahl der Anlage fehlt im Editor")
	}
	// Anlage gelöscht: die Stückliste bleibt bestehen
	e.exec(`DELETE FROM infrastructure WHERE id = $1::uuid`, in)
	if n := e.count(`SELECT count(*) FROM part_boms WHERE id = $1::uuid AND infrastructure_id IS NULL`, bom); n != 1 {
		t.Error("Stückliste nach dem Löschen der Anlage")
	}
}

func TestMigration434(t *testing.T) {
	e := newBomEnv(t)
	for _, c := range []struct{ table, col string }{{"part_boms", "infrastructure_id"}, {"infra_part_confirmations", "kind"}} {
		if n := e.count(`SELECT count(*) FROM information_schema.columns WHERE table_name = $1 AND column_name = $2`, c.table, c.col); n != 1 {
			t.Errorf("%s.%s fehlt", c.table, c.col)
		}
	}
}
