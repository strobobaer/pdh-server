//go:build integration

// Abteilung der Lagerorte und Ersatzteile (0.82.100, Migration 241, Plan 2026-12-02 Paket 2
// Material): Vererbung im Lagerbaum, Vereinigung beim Ersatzteil, Einzel- und Sammelabfrage
// gleich, niemand wird durch das Update ausgesperrt.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'Storage|PartDepartments|RecordDepartmentsStorage|NoLockout' ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"

	"pdh/internal/core/storage"
	"pdh/internal/core/users"
)

// stockEnv: Testdaten im Lager mit Aufräumen in der richtigen Reihenfolge
// (Reservierungen ohne Rückbuchung, dann Teile, dann Orte).
type stockEnv struct {
	*atEnv
	by                     string
	parts, nodes, reserved []string
}

func newStockEnv(t *testing.T) *stockEnv {
	e := newATEnv(t)
	s := &stockEnv{atEnv: e}
	s.by = e.user("stsc", "viewer", false)
	t.Cleanup(func() {
		bg := context.Background()
		for _, id := range s.reserved { // reserved = false: der Lösch-Auslöser bucht nichts zurück
			_, _ = e.pool.Exec(bg, `UPDATE infrastructure_pending_parts SET reserved = false WHERE id = $1::uuid`, id)
			_, _ = e.pool.Exec(bg, `DELETE FROM infrastructure_pending_parts WHERE id = $1::uuid`, id)
		}
		for _, id := range s.parts {
			_, _ = e.pool.Exec(bg, `DELETE FROM spare_parts WHERE id = $1::uuid`, id)
		}
		for i := len(s.nodes) - 1; i >= 0; i-- {
			_, _ = e.pool.Exec(bg, `DELETE FROM storage_nodes WHERE id = $1::uuid`, s.nodes[i])
		}
	})
	return s
}

func (s *stockEnv) node(name, typ, parent, dept string) string {
	s.t.Helper()
	id := s.id(`INSERT INTO storage_nodes (name, type, parent_id, department_id, created_by)
		VALUES ($1 || $2::text, $3::storage_node_type, NULLIF($4,'')::uuid, NULLIF($5,'')::uuid, $6::uuid) RETURNING id::text`,
		name, s.sfx, typ, parent, dept, s.by)
	s.nodes = append(s.nodes, id)
	return id
}

func (s *stockEnv) part(name, infra string) string {
	s.t.Helper()
	id := s.id(`INSERT INTO spare_parts (part_number, name, unit, infrastructure_id, created_by)
		VALUES ($1 || $2::text, $1, 'Stk', NULLIF($3,'')::uuid, $4::uuid) RETURNING id::text`, name, s.sfx, infra, s.by)
	s.parts = append(s.parts, id)
	return id
}

func (s *stockEnv) stock(part, node string, qty float64) {
	s.t.Helper()
	s.exec(`INSERT INTO spare_part_stock (part_id, storage_node_id, qty) VALUES ($1::uuid, $2::uuid, $3)`, part, node, qty)
}

func (s *stockEnv) reserve(infra, part, node string) {
	s.t.Helper()
	s.reserved = append(s.reserved, s.id(`INSERT INTO infrastructure_pending_parts (infrastructure_id, part_id, storage_node_id, qty, created_by)
		VALUES ($1::uuid, $2::uuid, $3::uuid, 1, $4::uuid) RETURNING id::text`, infra, part, node, s.by))
}

func sortedJoin(ds []string) string {
	c := append([]string(nil), ds...)
	sort.Strings(c)
	return strings.Join(c, ",")
}

func TestStorageDepartmentInherit(t *testing.T) {
	s := newStockEnv(t)
	dA, dB := s.dept("SDA"), s.dept("SDB")
	root := s.node("SD-Halle ", "lagerort", "", dA)
	shelf := s.node("SD-Regal ", "regal", root, "")     // erbt A
	bin := s.node("SD-Fach ", "fach", shelf, dB)        // eigene überschreibt
	place := s.node("SD-Platz ", "platz", bin, "")      // erbt B vom Fach
	free := s.node("SD-Frei ", "lagerort", "", "")      // ohne Abteilung
	freeShelf := s.node("SD-FreiR ", "regal", free, "") // auch ohne
	h := &Handler{db: s.pool}
	want := map[string]string{root: dA, shelf: dA, bin: dB, place: dB, free: "", freeShelf: ""}
	for id, d := range want {
		got, err := h.recordDepartmentsErr(s.ctx, "storage", id)
		if err != nil {
			t.Fatal(err)
		}
		if sortedJoin(got) != d {
			t.Errorf("Ort %s: Abteilung %v, erwartet %q", id, got, d)
		}
		var n int
		s.must(s.pool.QueryRow(s.ctx, `SELECT COUNT(*) FROM storage_department WHERE storage_node_id = $1::uuid`, id).Scan(&n))
		if (d == "") != (n == 0) || n > 1 {
			t.Errorf("Ort %s: %d Zeilen in storage_department (Abteilung %q)", id, n, d)
		}
	}
	// ChangeStructure: DepartmentID nil = unverändert, "" = keine eigene, sonst setzen
	svc := storage.NewService(storage.NewRepository(s.pool))
	in := storage.StructureInput{Name: "SD-Regal " + s.sfx, Type: storage.TypeRegal, ParentID: &root}
	s.must(svc.ChangeStructure(s.ctx, shelf, in)) // ohne DepartmentID: bleibt ohne eigene
	ownOf := func(id string) string {
		var d string
		s.must(s.pool.QueryRow(s.ctx, `SELECT COALESCE(department_id::text, '') FROM storage_nodes WHERE id = $1::uuid`, id).Scan(&d))
		return d
	}
	if ownOf(shelf) != "" {
		t.Error("ChangeStructure ohne DepartmentID hat eine Abteilung gesetzt")
	}
	in.DepartmentID = &dB
	s.must(svc.ChangeStructure(s.ctx, shelf, in))
	if ownOf(shelf) != dB || sortedJoin(h.recordDepartments(s.ctx, "storage", shelf)) != dB {
		t.Errorf("ChangeStructure mit Abteilung B: eigene %q", ownOf(shelf))
	}
	in.DepartmentID = nil
	s.must(svc.ChangeStructure(s.ctx, shelf, in))
	if ownOf(shelf) != dB {
		t.Error("ChangeStructure mit nil hat die Abteilung verändert")
	}
	empty := ""
	in.DepartmentID = &empty
	s.must(svc.ChangeStructure(s.ctx, shelf, in))
	if ownOf(shelf) != "" || sortedJoin(h.recordDepartments(s.ctx, "storage", shelf)) != dA {
		t.Errorf("ChangeStructure mit \"\": eigene %q, erwartet keine (erbt A)", ownOf(shelf))
	}

	// Abteilung gelöscht: der Ort erbt wieder (ON DELETE SET NULL)
	s.exec(`DELETE FROM departments WHERE id = $1::uuid`, dB)
	if got := h.recordDepartments(s.ctx, "storage", place); sortedJoin(got) != dA {
		t.Errorf("nach Löschen der Abteilung B: %v, erwartet A", got)
	}
}

func TestPartDepartmentsUnion(t *testing.T) {
	s := newStockEnv(t)
	dA, dB, dC, dD, dE := s.dept("PDA"), s.dept("PDB"), s.dept("PDC"), s.dept("PDD"), s.dept("PDE")
	plant := s.infra("PD-Anlage ", dA, "")
	nB := s.node("PD-B ", "lagerort", "", dB)
	nC := s.node("PD-C ", "lagerort", "", dC)
	nD := s.node("PD-D ", "lagerort", "", dD)
	nE := s.node("PD-E ", "lagerort", "", dE)
	nFree := s.node("PD-Frei ", "lagerort", "", "")
	p := s.part("PD-Teil ", plant)
	s.stock(p, nB, 3)       // Bestand → B
	s.reserve(plant, p, nC) // Reservierung (ohne Bestand) → C
	s.stock(p, nD, -1)      // negativer Bestand zählt auch (qty <> 0) → D
	s.stock(p, nE, 0)       // qty = 0 zählt nicht
	s.stock(p, nFree, 5)    // Ort ohne Abteilung: keine
	lone := s.part("PD-Ohne ", "")
	s.stock(lone, nFree, 2)
	h := &Handler{db: s.pool}
	if got := h.recordDepartments(s.ctx, "part", p); sortedJoin(got) != sortedJoin([]string{dA, dB, dC, dD}) {
		t.Errorf("Teil: %v, erwartet A, B, C, D (nicht E)", got)
	}
	if got, err := h.recordDepartmentsErr(s.ctx, "part", lone); err != nil || len(got) != 0 {
		t.Errorf("Teil ohne Anlage, nur Ort ohne Abteilung: %v, %v", got, err)
	}
	// Bestand verschwindet: die Abteilung des Orts fällt weg
	s.exec(`UPDATE spare_part_stock SET qty = 0 WHERE part_id = $1::uuid AND storage_node_id = $2::uuid`, p, nB)
	if got := h.recordDepartments(s.ctx, "part", p); sortedJoin(got) != sortedJoin([]string{dA, dC, dD}) {
		t.Errorf("nach Bestand 0 an B: %v", got)
	}
}

func TestRecordDepartmentsStorageAndPart(t *testing.T) {
	s := newStockEnv(t)
	dA, dB := s.dept("RDA"), s.dept("RDB")
	plant := s.infra("RD-Anlage ", dA, "")
	root := s.node("RD-Halle ", "lagerort", "", dB)
	shelf := s.node("RD-Regal ", "regal", root, "")
	free := s.node("RD-Frei ", "lagerort", "", "")
	p1 := s.part("RD-1 ", plant)
	s.stock(p1, shelf, 2)
	p2 := s.part("RD-2 ", "")
	s.stock(p2, free, 1)
	p3 := s.part("RD-3 ", "")
	s.reserve(plant, p3, shelf)
	h := &Handler{db: s.pool}
	for typ, ids := range map[string][]string{"storage": {root, shelf, free}, "part": {p1, p2, p3}} {
		batch, ok := h.recordDepartmentsBatch(s.ctx, typ, ids)
		if !ok {
			t.Fatalf("%s: Sammelabfrage nicht unterstützt", typ)
		}
		for _, id := range ids {
			single, err := h.recordDepartmentsErr(s.ctx, typ, id)
			s.must(err)
			if sortedJoin(single) != sortedJoin(batch[id]) {
				t.Errorf("%s %s: einzeln %v, gesammelt %v", typ, id, single, batch[id])
			}
		}
	}
	if got := h.recordDepartments(s.ctx, "part", p1); sortedJoin(got) != sortedJoin([]string{dA, dB}) {
		t.Errorf("Teil 1: %v, erwartet A (Anlage) und B (geerbt vom Lagerort)", got)
	}
	if got := h.recordDepartments(s.ctx, "part", p3); sortedJoin(got) != dB {
		t.Errorf("Teil 3 (nur Reservierung): %v, erwartet B", got)
	}
	// Fehler heißt nicht „keine Abteilung“: ohne Datenbank meldet die Variante mit Fehler einen Fehler
	if _, err := (&Handler{}).recordDepartmentsErr(s.ctx, "part", p1); err == nil {
		t.Error("ohne Datenbank: Fehler erwartet")
	}
}

func TestNoLockoutAfterMigration(t *testing.T) {
	s := newStockEnv(t)
	dA, dB := s.dept("NLA"), s.dept("NLB")
	dA1 := s.id(`INSERT INTO departments (name, parent_id) VALUES ('NLA1'||$1::text, $2::uuid) RETURNING id::text`, s.sfx, dA)
	t.Cleanup(func() { _, _ = s.pool.Exec(context.Background(), `DELETE FROM departments WHERE id = $1::uuid`, dA1) })
	plantA := s.infra("NL-Anlage ", dA, "")
	root := s.node("NL-Halle ", "lagerort", "", "")
	shelf := s.node("NL-Regal ", "regal", root, "")
	pA := s.part("NL-A ", plantA) // Anlage in A, Bestand an einem Ort ohne Abteilung
	s.stock(pA, shelf, 4)
	pFree := s.part("NL-Frei ", "")
	s.stock(pFree, shelf, 1)

	// 1. Zustand direkt nach der Migration (kein Ort hat eine Abteilung): spare_part_department
	//    ist genau die Anlagen-Regel, storage_department ist leer. In einer Transaktion geprüft,
	//    die zurückgerollt wird – die Labor-Datenbank bleibt unverändert.
	tx, err := s.pool.Begin(s.ctx)
	s.must(err)
	defer func() { _ = tx.Rollback(context.Background()) }()
	_, err = tx.Exec(s.ctx, `UPDATE storage_nodes SET department_id = NULL WHERE department_id IS NOT NULL`)
	s.must(err)
	var extra, missing, nodes int
	s.must(tx.QueryRow(s.ctx, `SELECT
		(SELECT COUNT(*) FROM (SELECT part_id, department_id FROM spare_part_department
			EXCEPT SELECT p.id, idp.department_id FROM spare_parts p JOIN infrastructure_department idp ON idp.infrastructure_id = p.infrastructure_id) x),
		(SELECT COUNT(*) FROM (SELECT p.id, idp.department_id FROM spare_parts p JOIN infrastructure_department idp ON idp.infrastructure_id = p.infrastructure_id
			EXCEPT SELECT part_id, department_id FROM spare_part_department) y),
		(SELECT COUNT(*) FROM storage_department)`).Scan(&extra, &missing, &nodes))
	if extra != 0 || missing != 0 || nodes != 0 {
		t.Errorf("ohne Abteilungen an Orten: %d zusätzliche, %d fehlende Teil-Abteilungen, %d Orte mit Abteilung", extra, missing, nodes)
	}
	s.must(tx.Rollback(s.ctx))

	// 2. Rechte: wer heute ein Lager-Recht hat, darf es an Orten ohne Abteilung weiter.
	role := "nltest" + s.sfx
	editB := s.user("nleb", role, false) // Lager bearbeiten nur in B
	s.grant(editB, "inventory.edit", dB, true)
	editA := s.user("nlea", role, false) // Lager bearbeiten nur in A
	s.grant(editA, "inventory.edit", dA, true)
	nobody := s.user("nlno", role, false)
	s.warm()
	h := &Handler{db: s.pool, rbac: s.rb}
	req := func(uid string) *http.Request {
		return withUser(httptest.NewRequest(http.MethodGet, "/storage", nil), &users.User{ID: uid, Role: users.Role(role)})
	}
	for _, c := range []struct {
		name string
		uid  string
	}{{"Recht in B", editB}, {"Recht in A", editA}, {"ohne Recht", nobody}} {
		r := req(c.uid)
		for _, n := range []string{root, shelf} {
			if got, want := h.hasPermRec(r, "inventory.edit", "storage", n), h.hasPerm(r, "inventory.edit"); got != want {
				t.Errorf("%s: hasPermRec(edit, storage) = %v, hasPerm = %v", c.name, got, want)
			}
			if got, want := h.canSeeStorage(r, n), c.uid != nobody; got != want {
				t.Errorf("%s: canSeeStorage = %v, erwartet %v", c.name, got, want)
			}
		}
		// Teil der Anlage A: wie bisher nur mit Recht in A; Teil ohne Anlage: jeder mit Lager-Recht
		if got, want := h.canSeePart(r, pA), c.uid == editA; got != want {
			t.Errorf("%s: canSeePart(Teil in A) = %v, erwartet %v", c.name, got, want)
		}
		if got, want := h.canSeePart(r, pFree), c.uid != nobody; got != want {
			t.Errorf("%s: canSeePart(Teil ohne Abteilung) = %v, erwartet %v", c.name, got, want)
		}
		// dieselbe Regel in SQL (Listen): stockPartVisibleSQL / stockNodeVisibleSQL
		sc, err := h.stockScopeFor(r)
		s.must(err)
		var parts, nodesSeen []string
		s.must(s.pool.QueryRow(s.ctx, `WITH `+stockPartDeptCTE+` SELECT COALESCE(array_agg(sp.id::text ORDER BY sp.id), '{}')
			FROM spare_parts sp WHERE sp.id = ANY($1::uuid[]) AND `+stockPartVisibleSQL("sp", 2), []string{pA, pFree}, sc.sqlDepts()).Scan(&parts))
		s.must(s.pool.QueryRow(s.ctx, `SELECT COALESCE(array_agg(n.id::text ORDER BY n.id), '{}')
			FROM storage_nodes n WHERE n.id = ANY($1::uuid[]) AND `+stockNodeVisibleSQL("n", 2), []string{root, shelf}, sc.sqlDepts()).Scan(&nodesSeen))
		var wantParts, wantNodes []string
		if c.uid == editA {
			wantParts = append(wantParts, pA)
		}
		if c.uid != nobody {
			wantParts = append(wantParts, pFree)
			wantNodes = []string{root, shelf}
		}
		if sortedJoin(parts) != sortedJoin(wantParts) || sortedJoin(nodesSeen) != sortedJoin(wantNodes) {
			t.Errorf("%s: SQL sieht Teile %v (erwartet %v), Orte %v (erwartet %v)", c.name, parts, wantParts, nodesSeen, wantNodes)
		}
	}

	// 3. Buchen: Ort ohne Abteilung → Abteilung der Anlage (wie bisher); Ort mit Abteilung → die des Orts
	if got, err := h.bookDeptsFor(s.ctx, pA, shelf); err != nil || sortedJoin(got) != dA {
		t.Errorf("Buchen am Ort ohne Abteilung: %v, %v – erwartet A", got, err)
	}
	if got, err := h.bookDeptsFor(s.ctx, pFree, ""); err != nil || len(got) != 0 {
		t.Errorf("Buchen ohne Anlage und Ort: %v, %v – erwartet keine", got, err)
	}
	s.exec(`UPDATE storage_nodes SET department_id = $2::uuid WHERE id = $1::uuid`, root, dB)
	if got, err := h.bookDeptsFor(s.ctx, pA, shelf); err != nil || sortedJoin(got) != dB {
		t.Errorf("Buchen am Ort in B (geerbt): %v, %v – erwartet B", got, err)
	}
	// jetzt mit Abteilung: Ort in B nur noch für B; das Teil liegt in A ∪ B
	if h.canSeeStorage(req(editA), shelf) || !h.canSeeStorage(req(editB), shelf) {
		t.Error("Ort in B: nur mit Recht in B sichtbar")
	}
	if !h.canSeePart(req(editB), pA) || !h.canSeePart(req(editA), pA) {
		t.Error("Teil mit Anlage A und Bestand in B: für A und B sichtbar")
	}

	// 4. Zuordnen nur mit eigenem inventory.edit in der Abteilung (auch Unterabteilung)
	rA := req(editA)
	if !h.mayAssignStorageDept(rA, dA) || !h.mayAssignStorageDept(rA, dA1) || h.mayAssignStorageDept(rA, dB) || h.mayAssignStorageDept(rA, "") {
		t.Error("mayAssignStorageDept: A und Unterabteilung ja, B und „keine“ nein")
	}
	if h.mayAssignStorageDept(req(nobody), dA) {
		t.Error("ohne Recht: zuordnen nein")
	}
}
