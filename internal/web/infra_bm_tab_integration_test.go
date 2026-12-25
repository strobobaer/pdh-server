//go:build integration

// Betriebsmittel am Anlagenstamm (0.82.413): Summe samt Unteranlagen für alle, die die Anlage sehen;
// Einzelbuchungen fremder Personen nur mit bm.issue an der Ausgabestelle (Abteilung).
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
	"pdh/internal/modules/inventory"
)

func TestInfraBMTab(t *testing.T) {
	b := newBMLoanEnv(t)
	plant := func(name, parent string) string {
		return b.e.id(`INSERT INTO infrastructure (name, type, parent_id, department_id)
			VALUES ($1, 'line', NULLIF($2, '')::uuid, $3::uuid) RETURNING id::text`, name+" "+b.e.sfx, parent, b.deptA)
	}
	root := plant("BM Anlage", "")
	child := plant("BM Unteranlage", root)
	empty := plant("BM Leer", "")
	t.Cleanup(func() {
		for _, id := range []string{child, root, empty} {
			_, _ = b.e.pool.Exec(context.Background(), `DELETE FROM infrastructure WHERE id = $1::uuid`, id)
		}
	})
	viewer := b.e.user("bmsieht", b.role, false)
	stranger := b.e.user("bmfremd", b.role, false)
	for _, u := range []string{viewer, b.issuer, b.issuerB, b.person} {
		b.e.grant(u, "infrastructure.view", "", true)
	}
	b.e.warm()
	issue := b.h.BMBookWeb(inventory.BMIssue)
	book := func(uid, node, part, qty, anlage string) string {
		t.Helper()
		f := b.issueForm(node, part, qty)
		f.Del("kst")
		f.Set("anlage", anlage)
		if _, er := redirectMsg(t, b.post(uid, "/bm/issue", issue, f)); er != "" {
			t.Fatalf("Ausgabe: %s", er)
		}
		var id string
		b.e.must(b.e.pool.QueryRow(b.e.ctx, `SELECT movement_id::text FROM bm_issues WHERE part_id = $1::uuid ORDER BY created_at DESC, id DESC LIMIT 1`, part).Scan(&id))
		return id
	}
	loan := book(b.issuer, b.pointA, b.partRet, "2", root)  // Leihe: 0 €
	book(b.issuer, b.pointA, b.partCons, "2", child)        // 2,00 € an der Unteranlage
	book(b.issuerB, b.pointB, b.partCons, "3", root)        // 3,00 € aus fremder Abteilung
	gone := book(b.issuer, b.pointA, b.partCons, "1", root) // wird storniert
	if _, err := b.inv.Storno(b.e.ctx, gone, "Irrtum", b.boss, inventory.StornoOpts{}); err != nil {
		t.Fatal(err)
	}
	b.e.grant(b.admin, "bm.approve", "", true)
	b.e.warm()
	if er, _ := b.loss(t, b.admin, loan, "1", true); er != "" { // 2,50 €
		t.Fatal(er)
	}

	h := b.ctxHandler()
	h.tmpl = loadTestTemplates(t)
	get := func(uid, id string) (int, string) {
		req := withUser(httptest.NewRequest(http.MethodGet, "/infrastructure/"+id+"/bm-tab", nil), &users.User{ID: uid, Role: users.Role(b.role)})
		rc := chi.NewRouteContext()
		rc.URLParams.Add("id", id)
		req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rc))
		rec := httptest.NewRecorder()
		h.InfraBMTab(rec, req)
		return rec.Code, rec.Body.String()
	}
	load := func(uid, id string) infraBMData {
		t.Helper()
		var d infraBMData
		req := withUser(httptest.NewRequest(http.MethodGet, "/", nil), &users.User{ID: uid, Role: users.Role(b.role)})
		b.e.must(h.infraBMLoad(req, id, &d))
		return d
	}
	// Summe für alle, die die Anlage sehen: 2,00 + 3,00 + 2,50, ohne das Storno
	for name, uid := range map[string]string{"nur Ansicht": viewer, "Ausgabe A": b.issuer, "Ausgabe B": b.issuerB} {
		if d := load(uid, root); d.Total != "7,50" || len(d.Sums) != 2 {
			t.Errorf("%s: Summe %q %+v", name, d.Total, d.Sums)
		}
	}
	for name, c := range map[string]struct {
		uid    string
		rows   int
		hidden bool
	}{
		"ohne Betriebsmittelrecht": {viewer, 0, true},
		"Abteilung A":              {b.issuer, 3, true},  // Leihe, Unteranlage, Schwund
		"Abteilung B":              {b.issuerB, 1, true}, // nur die eigene Stelle
		"ausleihende Person":       {b.person, 4, false}, // alles eigene
	} {
		if d := load(c.uid, root); len(d.Rows) != c.rows || d.Hidden != c.hidden {
			t.Errorf("%s: %d Zeilen (erwartet %d), verborgen %v", name, len(d.Rows), c.rows, d.Hidden)
		}
	}
	if d := load(viewer, child); d.Total != "2,00" {
		t.Errorf("Unteranlage allein: %q", d.Total)
	}
	code, body := get(viewer, root)
	if code != http.StatusOK || !strings.Contains(body, "7,50") || strings.Contains(body, "T U") {
		t.Errorf("Fragment nur Ansicht: %d %s", code, body)
	}
	if code, _ := get(stranger, root); code != http.StatusForbidden {
		t.Errorf("ohne Anlagenrecht: HTTP %d", code)
	}
	if !h.infraBMTab(b.e.ctx, root) || !h.infraBMTab(b.e.ctx, child) || h.infraBMTab(b.e.ctx, empty) {
		t.Error("Reiter nur, wo etwas gebucht ist")
	}
	// die Anlagenseite hat Reiter und Fenster nur, wo etwas gebucht ist (beide Rahmen nutzen dieselbe Vorlage)
	admin := b.e.user("bmseite", "admin", false)
	b.e.warm()
	t.Chdir("../..")
	for id, want := range map[string]bool{root: true, empty: false} {
		req := withUser(httptest.NewRequest(http.MethodGet, "/infrastructure/"+id, nil), &users.User{ID: admin, Role: "admin"})
		rc := chi.NewRouteContext()
		rc.URLParams.Add("id", id)
		rec := httptest.NewRecorder()
		h.InfraDetail(rec, req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rc)))
		body := rec.Body.String()
		if !strings.Contains(body, "</html>") || strings.Contains(body, `data-pane="bm"`) != want || strings.Contains(body, `data-tab="bm"`) != want {
			t.Errorf("Anlagenseite: HTTP %d, Reiter erwartet %v", rec.Code, want)
		}
	}
}
