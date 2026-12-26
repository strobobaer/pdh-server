//go:build integration

// Baum und Menüband der Vorgangsseiten (work_frame.go) gegen die Labor-Datenbank:
// Abteilungen, Beteiligte und Export.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'TestWorkTree|TestWorkRecActs|TestWorkExport' ./internal/web/
package web

import (
	"context"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"pdh/internal/core/infrastructure"
	"pdh/internal/core/users"
)

// wfEnv: zwei Abteilungen mit je einer Anlage und eine Rolle ohne Rechte.
type wfEnv struct {
	*workMoveEnv
	deptA, deptB, nameB string
	infraA, infraB      string
}

func newWFEnv(t *testing.T) *wfEnv {
	e := &wfEnv{workMoveEnv: newWorkMoveEnv(t)}
	e.h.infra = infrastructure.NewService(infrastructure.NewRepository(e.pool)) // Anlagenbaum
	e.deptA, e.deptB = e.dept("wfA"), e.dept("wfB")
	e.nameB = "wfB" + e.sfx
	e.infraA, e.infraB = e.infra("wfIA", e.deptA, ""), e.infra("wfIB", e.deptB, "")
	t.Cleanup(func() { // vor den Anlagen und Benutzern: Vorgänge dieses Tests
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM maintenance_tasks WHERE title LIKE '%'||$1`, e.sfx)
		_, _ = e.pool.Exec(bg, `DELETE FROM tickets WHERE title LIKE '%'||$1`, e.sfx)
	})
	return e
}

// role: Rolle ohne Rechte (dept "" = ohne Abteilung); Benutzer dazu.
func (e *wfEnv) roleUser(name, dept string) *users.User {
	e.t.Helper()
	key := name + e.sfx
	e.exec(`INSERT INTO roles (key, label, level, department_id) VALUES ($1, $1, 10, NULLIF($2,'')::uuid)`, key, dept)
	e.t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM roles WHERE key = $1`, key) })
	uid := e.user(name, key, false)
	e.t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM user_permissions WHERE user_id = $1::uuid`, uid)
		_, _ = e.pool.Exec(bg, `DELETE FROM maintenance_tasks WHERE created_by = $1::uuid OR assigned_to = $1::uuid`, uid)
	})
	grantViewsRole(e.t, e.pool, e.rb, key)
	return &users.User{ID: uid, Role: users.Role(key), Username: name + e.sfx}
}

// treeText: alle Namen, Pfade und Blätter des Baums als ein Text.
func treeText(v *workTreeView) string {
	var b strings.Builder
	var walk func([]workTreeNode)
	walk = func(ns []workTreeNode) {
		for _, n := range ns {
			fmt.Fprintf(&b, "%s|%s|%s|%s\n", n.ID, n.Name, n.Path, n.Sub)
			for _, l := range n.Leaves {
				fmt.Fprintf(&b, "  %s %s\n", l.ID, l.Title)
			}
			walk(n.Children)
		}
	}
	walk(v.Nodes)
	if v.NoInfra != nil {
		walk([]workTreeNode{*v.NoInfra})
	}
	return b.String()
}

func TestWorkTreeDeptScope(t *testing.T) {
	e := newWFEnv(t)
	u := e.roleUser("wfscope", e.deptA)
	e.warm()
	inA := e.ticket("Baum A", "open", e.other)
	inB := e.ticket("Baum B", "open", e.other)
	e.exec(`UPDATE tickets SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, inA, e.infraA)
	e.exec(`UPDATE tickets SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, inB, e.infraB)

	for _, path := range []string{"/tickets", "/tickets?tab=items&infra=" + e.infraB} {
		req := withUser(httptest.NewRequest("GET", path, nil), u)
		a := e.h.buildWorkAreaFrame(req, workKinds["ticket"], "", true)
		if a.Tab != "items" {
			t.Fatalf("%s: Reiter %q, will items", path, a.Tab)
		}
		b := &BaseData{NewFrame: true, Lang: "de"}
		e.h.attachWorkTree(req, b, "ticket", workSel{}, &a)
		if b.Work == nil || b.Work.Tree == nil {
			t.Fatalf("%s: kein Baum", path)
		}
		txt := treeText(b.Work.Tree)
		if !strings.Contains(txt, inA) {
			t.Errorf("%s: eigener Vorgang fehlt:\n%s", path, txt)
		}
		if strings.Contains(txt, inB) || strings.Contains(txt, e.infraB) || strings.Contains(txt, "wfIB") {
			t.Errorf("%s: fremde Abteilung im Baum:\n%s", path, txt)
		}
	}
	// Detailseite: der Baum lädt selbst – dieselbe Sicht
	req := withUser(httptest.NewRequest("GET", "/tickets/"+inA, nil), u)
	b := &BaseData{NewFrame: true, Lang: "de"}
	e.h.attachWorkTree(req, b, "ticket", workSel{ID: inA, InfraID: e.infraA, Open: true}, nil)
	if b.Work == nil || b.Work.Tree == nil {
		t.Fatal("Detail ohne Baum")
	}
	if txt := treeText(b.Work.Tree); !strings.Contains(txt, inA) || strings.Contains(txt, inB) || strings.Contains(txt, "wfIB") {
		t.Errorf("Detail-Baum:\n%s", txt)
	}
}

func TestWorkRecActsDept(t *testing.T) {
	e := newWFEnv(t)
	u := e.roleUser("wfdept", "")
	e.grant(u.ID, "tickets.edit", e.deptA, true) // nur in Abteilung A
	e.warm()
	inA := e.ticket("Recht A", "open", e.other) // zugewiesen: nicht „frei für alle“
	inB := e.ticket("Recht B", "open", e.other)
	e.exec(`UPDATE tickets SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, inA, e.infraA)
	e.exec(`UPDATE tickets SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, inB, e.infraB)

	acts := func(id string) *workRecActs {
		req := withUser(httptest.NewRequest("GET", "/tickets/"+id, nil), u)
		b := &BaseData{NewFrame: true, Lang: "de"}
		return e.h.workRecActs(req, b, workKinds["ticket"], workSel{ID: id, Open: true})
	}
	if a := acts(inA); !a.Complete.OK || !a.Assign.OK || !a.Status.OK {
		t.Errorf("Abteilung A: Complete=%+v Assign=%+v Status=%+v", a.Complete, a.Assign, a.Status)
	}
	a := acts(inB)
	if a.Complete.OK || a.Assign.OK {
		t.Fatalf("Abteilung B erlaubt: Complete=%+v Assign=%+v", a.Complete, a.Assign)
	}
	if !strings.Contains(a.Assign.Why, "in Abteilung "+e.nameB) {
		t.Errorf("Grund ohne Abteilung: %q", a.Assign.Why)
	}
}

func TestWorkRecActsInvolved(t *testing.T) {
	e := newWFEnv(t)
	u := e.roleUser("wfinv", "")
	viewer := &users.User{ID: e.user("wfview", "viewer", false), Role: "viewer"}
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM user_permissions WHERE user_id = $1::uuid`, viewer.ID)
	})
	for _, p := range []string{"tickets.edit", "maintenance.edit", "inventory.book"} {
		e.grant(viewer.ID, p, "", false) // Betrachter: sicher ohne Recht
	}
	e.warm()
	kind := workKinds["ticket"]
	acts := func(usr *users.User, k workKind, id string) *workRecActs {
		req := withUser(httptest.NewRequest("GET", k.Detail+id, nil), usr)
		b := &BaseData{NewFrame: true, Lang: "de"}
		return e.h.workRecActs(req, b, k, workSel{ID: id, Open: true})
	}

	// Ersteller, an jemand anderen zugewiesen: Zuweisen ja (Rechte-Regel), Fertigstellen nein (Assistent)
	own := e.id(`INSERT INTO tickets (title, priority, status, assigned_to, created_by) VALUES ($1, 'medium', 'open', $2::uuid, $3::uuid) RETURNING id::text`,
		"Eigen "+e.sfx, e.other, u.ID)
	if a := acts(u, kind, own); !a.Assign.OK || a.Complete.OK {
		t.Errorf("Ersteller: Assign=%+v Complete=%+v", a.Assign, a.Complete)
	}
	// ohne Zuweisung: Fertigstellen für Mitarbeitende ja, für Betrachter nein
	free := e.ticket("Frei", "open", "")
	if a := acts(u, kind, free); !a.Complete.OK || a.Assign.OK {
		t.Errorf("frei, Mitarbeitende: Complete=%+v Assign=%+v", a.Complete, a.Assign)
	}
	if a := acts(viewer, kind, free); a.Complete.OK {
		t.Errorf("frei, Betrachter: %+v", a.Complete)
	}
	// Wartung: beteiligt über maintenance_task (nicht „maintenance“)
	mk := workKinds["maintenance"]
	mt := e.id(`INSERT INTO maintenance_tasks (title, infrastructure_id, priority, status, due_date, assigned_to, created_by)
		VALUES ($1, $2::uuid, 'low', 'open', now() + interval '1 day', $3::uuid, $4::uuid) RETURNING id::text`,
		"Wartung "+e.sfx, e.infraA, e.other, u.ID)
	if a := acts(u, mk, mt); !a.Assign.OK || a.Complete.OK || !strings.Contains(a.Material.Arg, "maintenance_task%3A"+mt) {
		t.Errorf("Wartung Ersteller: Assign=%+v Complete=%+v Material=%+v", a.Assign, a.Complete, a.Material)
	}
	mine := e.id(`INSERT INTO maintenance_tasks (title, infrastructure_id, priority, status, due_date, assigned_to, created_by)
		VALUES ($1, $2::uuid, 'low', 'open', now() + interval '1 day', $3::uuid, $4::uuid) RETURNING id::text`,
		"Wartung zugewiesen "+e.sfx, e.infraA, u.ID, e.other)
	if a := acts(u, mk, mine); !a.Complete.OK || !a.Assign.OK {
		t.Errorf("Wartung zugewiesen: Complete=%+v Assign=%+v", a.Complete, a.Assign)
	}
}

func TestWorkExportDeptScope(t *testing.T) {
	e := newWFEnv(t)
	u := e.roleUser("wfexp", e.deptA)
	e.warm()
	inA := e.ticket("Export A", "open", e.other)
	inB := e.ticket("Export B", "open", e.other)
	e.exec(`UPDATE tickets SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, inA, e.infraA)
	e.exec(`UPDATE tickets SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, inB, e.infraB)

	req := withUser(httptest.NewRequest("GET", "/tickets?tab=items&export=csv", nil), u)
	a := e.h.buildWorkAreaFrame(req, workKinds["ticket"], "", true)
	if !workExportWanted(req, &a) {
		t.Fatal("Export nicht erkannt")
	}
	rec := httptest.NewRecorder()
	writeWorkCSV(rec, workKinds["ticket"], a.Items)
	body := rec.Body.String()
	if !strings.Contains(body, "Export A "+e.sfx) || !strings.Contains(body, "wfIA"+e.sfx) {
		t.Errorf("eigener Vorgang fehlt im Export:\n%s", body)
	}
	if strings.Contains(body, "Export B "+e.sfx) || strings.Contains(body, "wfIB") {
		t.Errorf("fremde Abteilung im Export:\n%s", body)
	}
}

// Baum-Ansicht je Benutzer in users.ui_areas: eigener Schreibweg, Favoriten behalten
// ihn, „alles Eigene löschen“ entfernt ihn.
func TestWorkTreeModePerUserDB(t *testing.T) {
	e := newWFEnv(t)
	u := e.roleUser("wftree", "")
	post := func(body string) int {
		req := withUser(httptest.NewRequest("POST", "/account/ui-areas", strings.NewReader(body)), u)
		rec := httptest.NewRecorder()
		e.h.UIAreasSaveWeb(rec, req)
		return rec.Code
	}
	raw := func() string { return e.id(`SELECT COALESCE(ui_areas::text, '') FROM users WHERE id = $1::uuid`, u.ID) }
	mode := func() string { return e.h.workTreeMode(withUser(httptest.NewRequest("GET", "/faults", nil), u)) }
	if c := post(`{"tree":"plant"}`); c != 200 || mode() != workTreeModePlant {
		t.Fatalf("plant: HTTP %d, Modus %q, gespeichert %s", c, mode(), raw())
	}
	if c := post(`{"fav":"tickets"}`); c != 200 || mode() != workTreeModePlant || !strings.Contains(raw(), "tickets") {
		t.Errorf("Favorit: HTTP %d, Modus %q, gespeichert %s", c, mode(), raw())
	}
	if c := post(`{"tree":"x"}`); c != 400 {
		t.Errorf("ungültig: HTTP %d", c)
	}
	if c := post(`{"tree":"full"}`); c != 200 || mode() != workTreeModeFull || !strings.Contains(raw(), "tickets") {
		t.Errorf("full: HTTP %d, Modus %q, gespeichert %s", c, mode(), raw())
	}
	_ = post(`{"tree":"plant"}`)
	if c := post(`{"reset":true}`); c != 200 || mode() != workTreeModeFull || strings.Contains(raw(), "tree") {
		t.Errorf("reset: HTTP %d, Modus %q, gespeichert %s", c, mode(), raw())
	}
}
