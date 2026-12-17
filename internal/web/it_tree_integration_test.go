//go:build integration

package web

import (
	"html/template"
	"net/http"
	"strings"
	"testing"

	"pdh/internal/core/infrastructure"
	"pdh/internal/modules/it"
)

// IT-Assets im neuen Rahmen (Paket 5b): Der Baum zeigt nur Geräte, die die Person sehen darf (Recht
// samt Abteilung), auf Liste und Detailseite; ohne it.edit steht „Neues Asset“ grau mit Grund.
func TestITNewFrameTreeSight(t *testing.T) {
	e := newKVPEnv(t)
	e.h.infra = infrastructure.NewService(infrastructure.NewRepository(e.pool))
	e.h.it = it.NewService(it.NewRepository(e.pool))
	var dept string
	if err := e.pool.QueryRow(t.Context(), `SELECT COALESCE(department_id::text, '') FROM infrastructure WHERE id = $1::uuid`, e.infraA).Scan(&dept); err != nil || dept == "" {
		t.Fatal("Abteilung der Anlage fehlt", err)
	}
	viewer := e.person("vf_it1", e.role("vf_itr", map[string]string{"it.view": dept}))
	e.exec(`UPDATE users SET ui_frame = 'new' WHERE id = $1::uuid`, viewer.ID)
	maker := e.person("vf_it0", e.role("vf_it0r", nil)) // angelegt von jemand anderem: nicht beteiligt
	own := e.id(`INSERT INTO it_assets (name, type, status, created_by, infrastructure_id) VALUES ($1, 'server', 'active', $2::uuid, $3::uuid) RETURNING id::text`,
		"ITEIGEN"+e.sfx, maker.ID, e.infraA)
	foreign := e.id(`INSERT INTO it_assets (name, type, status, created_by, infrastructure_id) VALUES ($1, 'server', 'active', $2::uuid, $3::uuid) RETURNING id::text`,
		"ITFREMD"+e.sfx, maker.ID, e.infraB)
	t.Cleanup(func() { e.exec(`DELETE FROM it_assets WHERE id = ANY($1::uuid[])`, []string{own, foreign}) })

	w := e.do(e.h.ITPage, "GET", "/it", viewer, nil, nil)
	body := w.Body.String()
	if w.Code != http.StatusOK {
		t.Fatalf("Liste: %d", w.Code)
	}
	for _, want := range []string{"wt-main", `data-wt-leaf="` + own + `"`, "ITEIGEN" + e.sfx, `data-wt-kind="it"`} {
		if !strings.Contains(body, want) {
			t.Errorf("Liste ohne %q", want)
		}
	}
	if strings.Contains(body, "ITFREMD"+e.sfx) || strings.Contains(body, foreign) {
		t.Error("fremdes Gerät in Liste oder Baum")
	}
	if strings.Contains(body, `<h1 style="font-size:19px;font-weight:600">IT-Infrastruktur</h1>`) {
		t.Error("zweite Überschrift im neuen Rahmen")
	}
	label := "it.edit" // Bezeichnung des Rechts wie im Menüband (workPermLabels)
	if e.h.rbac != nil {
		if perms, err := e.h.rbac.ListPermissions(t.Context()); err == nil {
			for _, p := range perms {
				if p.Key == "it.edit" && p.Label != "" {
					label = p.Label
				}
			}
		}
	}
	if want := template.HTMLEscapeString(permWhy("de", label, false, nil)); !strings.Contains(body, want) {
		t.Errorf("„Neues Asset“ ohne den Grund %q", want)
	}
	// K9: ohne it.edit gibt es das Formular im neuen Rahmen nicht – auch nicht über /it?neu=1
	if n := e.do(e.h.ITPage, "GET", "/it?neu=1", viewer, nil, nil).Body.String(); strings.Contains(n, `id="new-asset"`) || strings.Contains(n, "run('show','new-asset')") {
		t.Error("Formular „Neues Asset“ ohne Recht im neuen Rahmen")
	}

	d := e.do(e.h.ITDetail, "GET", "/it/"+own, viewer, map[string]string{"id": own}, nil)
	if d.Code != http.StatusOK {
		t.Fatalf("Detail: %d", d.Code)
	}
	db := d.Body.String()
	if !strings.Contains(db, `data-wt-leaf="`+own+`"`) || strings.Contains(db, "ITFREMD"+e.sfx) {
		t.Error("Detailseite: Baum ohne eigenes oder mit fremdem Gerät")
	}
	if !strings.Contains(db, `class="wt-dtitle"`) {
		t.Error("Detailseite ohne Titel im Baum-Layout")
	}
}
