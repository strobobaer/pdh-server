//go:build integration

package web

import (
	"net/http"
	"strings"
	"testing"

	"pdh/internal/core/infrastructure"
)

// KVP im neuen Rahmen: Liste mit Baum, Kurzansicht, Detail und Export – ohne Ansichtsrecht nie
// fremde Vorschläge, mit Ansichtsrecht beide samt Gruppe „Ohne Anlage“.
func TestKVPNewFrameTree(t *testing.T) {
	e := newKVPEnv(t)
	e.h.infra = infrastructure.NewService(infrastructure.NewRepository(e.pool))
	viewer := e.person("vf_kt1", e.roleView)
	own := e.person("vf_kt2", e.roleNone)
	other := e.idea("KVTFREMD", e.infraA)
	mine := e.idea("KVTEIGEN", "")
	e.exec(`UPDATE kvp_ideas SET submitter_id = $2::uuid WHERE id = $1::uuid`, mine, own.ID)
	for _, u := range []string{viewer.ID, own.ID} {
		e.exec(`UPDATE users SET ui_frame = 'new' WHERE id = $1::uuid`, u)
	}

	w := e.page(viewer, "/kvp?q="+e.sfx)
	body := w.Body.String()
	if w.Code != http.StatusOK {
		t.Fatalf("Liste: %d", w.Code)
	}
	for _, want := range []string{"wt-main", "KVTFREMD" + e.sfx, "KVTEIGEN" + e.sfx, "Ohne Anlage",
		`data-wa-brief="/kvp/` + other + `/brief?q=`, `data-list-cols="kvp"`, `data-tab="dashboard"`} {
		if want == `data-tab="dashboard"` {
			if strings.Contains(body, want) {
				t.Errorf("Liste: Reiterleiste noch auf der Seite")
			}
			continue
		}
		if !strings.Contains(body, want) {
			t.Errorf("Liste ohne %q", want)
		}
	}

	w = e.page(own, "/kvp")
	if body := w.Body.String(); strings.Contains(body, "KVTFREMD"+e.sfx) || !strings.Contains(body, "KVTEIGEN"+e.sfx) {
		t.Errorf("Liste ohne Recht: falsche Vorschläge (%d)", w.Code)
	}
	w = e.page(own, "/kvp?export=csv")
	if body := w.Body.String(); strings.Contains(body, "KVTFREMD"+e.sfx) || !strings.Contains(body, "KVTEIGEN"+e.sfx) {
		t.Errorf("Export ohne Recht: falsche Zeilen (%d): %s", w.Code, body)
	}
	for _, target := range []string{"/kvp?tab=dashboard", "/kvp?tab=board"} {
		if body := e.page(own, target).Body.String(); !strings.Contains(body, `data-wa-brief="/kvp/`+mine+`/brief"`) {
			t.Errorf("%s ohne Recht: erwartet die Liste", target)
		}
	}
	for _, target := range []string{"/kvp?tab=dashboard", "/kvp?tab=board", "/kvp?tab=rules"} {
		if w := e.page(viewer, target); w.Code != http.StatusOK {
			t.Errorf("%s: %d", target, w.Code)
		}
	}

	brief := e.do(e.h.KVPBriefWeb, "GET", "/kvp/"+mine+"/brief", own, map[string]string{"id": mine}, nil)
	for _, want := range []string{`data-wa-brief-for="` + mine + `"`, "wa-brief-ribbon", "A3-Report"} {
		if !strings.Contains(brief.Body.String(), want) {
			t.Errorf("Kurzansicht ohne %q (%d)", want, brief.Code)
		}
	}
	if w := e.do(e.h.KVPBriefWeb, "GET", "/kvp/"+other+"/brief", own, map[string]string{"id": other}, nil); w.Code != http.StatusNotFound {
		t.Errorf("fremde Kurzansicht: %d (wie unbekannt: 404)", w.Code)
	}

	filtered := e.do(e.h.KVPBriefWeb, "GET", "/kvp/"+mine+"/brief?q="+e.sfx, own, map[string]string{"id": mine}, nil).Body.String()
	if !strings.Contains(filtered, "/kvp/"+mine+"?q="+e.sfx) {
		t.Errorf("Kurzansicht: Band verliert den Filter")
	}

	detail := e.do(e.h.KVPDetailPage, "GET", "/kvp/"+mine+"?q="+e.sfx, own, map[string]string{"id": mine}, nil)
	dbody := detail.Body.String()
	for _, want := range []string{"wt-dtitle", "wt-main", "KVTEIGEN" + e.sfx, `data-ribbon-action="rec-tab"`} {
		if !strings.Contains(dbody, want) {
			t.Errorf("Detail ohne %q (%d)", want, detail.Code)
		}
	}
	if strings.Contains(dbody, "KVTFREMD"+e.sfx) {
		t.Errorf("Detail: fremder Vorschlag im Baum")
	}
}
