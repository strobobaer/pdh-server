//go:build integration

package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"pdh/internal/core/infrastructure"
)

// Projekte im neuen Rahmen: Liste mit Baum, Kurzansicht, Detail und Export – ohne Ansichtsrecht nur
// die eigenen, mit Ansichtsrecht beide samt Gruppe „Ohne Anlage“.
func TestProjectNewFrameTree(t *testing.T) {
	e := newProjEnv(t)
	e.h.infra = infrastructure.NewService(infrastructure.NewRepository(e.pool))
	viewer := e.person("vf_pt1", e.roleView)
	own := e.person("vf_pt2", e.roleNone)
	other := e.named("PRTFREMD", e.infraA, "")
	mine := e.named("PRTEIGEN", "", "")
	e.exec(`UPDATE projects SET responsible_to = $2::uuid WHERE id = $1::uuid`, mine, own.ID)
	for _, u := range []string{viewer.ID, own.ID} {
		e.exec(`UPDATE users SET ui_frame = 'new' WHERE id = $1::uuid`, u)
	}
	q := url.QueryEscape(e.sfx)

	w := e.do(e.h.ProjectsPage, "GET", "/projects?q="+q, viewer, nil, nil)
	body := w.Body.String()
	if w.Code != http.StatusOK {
		t.Fatalf("Liste: %d", w.Code)
	}
	for _, want := range []string{"wt-main", "PRTFREMD" + e.sfx, "PRTEIGEN" + e.sfx, "Ohne Anlage",
		`data-wa-brief="/projects/` + other + `/brief?q=`, "/tasks?view=archive", `data-list-cols="projekte"`} {
		if !strings.Contains(body, want) {
			t.Errorf("Liste ohne %q", want)
		}
	}
	if strings.Contains(body, `class="rec-tabs mt-tabs"`) {
		t.Error("Liste: Reiterleiste noch auf der Seite")
	}

	w = e.do(e.h.ProjectsPage, "GET", "/projects", own, nil, nil)
	if body := w.Body.String(); strings.Contains(body, "PRTFREMD"+e.sfx) || !strings.Contains(body, "PRTEIGEN"+e.sfx) {
		t.Errorf("Liste ohne Recht: falsche Projekte (%d)", w.Code)
	}
	w = e.do(e.h.ProjectsPage, "GET", "/projects?export=csv", own, nil, nil)
	if body := w.Body.String(); strings.Contains(body, "PRTFREMD"+e.sfx) || !strings.Contains(body, "PRTEIGEN"+e.sfx) {
		t.Errorf("Export ohne Recht: falsche Zeilen (%d): %s", w.Code, body)
	}

	brief := e.do(e.h.ProjectBriefWeb, "GET", "/projects/"+mine+"/brief", own, map[string]string{"id": mine}, nil)
	for _, want := range []string{`data-wa-brief-for="` + mine + `"`, "wa-brief-ribbon"} {
		if !strings.Contains(brief.Body.String(), want) {
			t.Errorf("Kurzansicht ohne %q (%d)", want, brief.Code)
		}
	}
	if w := e.do(e.h.ProjectBriefWeb, "GET", "/projects/"+other+"/brief", own, map[string]string{"id": other}, nil); w.Code != http.StatusNotFound {
		t.Errorf("fremde Kurzansicht: %d (wie unbekannt: 404)", w.Code)
	}

	detail := e.do(e.h.ProjectDetail, "GET", "/projects/"+mine+"?q="+q, own, map[string]string{"id": mine}, nil)
	dbody := detail.Body.String()
	for _, want := range []string{"wt-dtitle", "wt-main", "PRTEIGEN" + e.sfx, `data-ribbon-action="rec-tab"`} {
		if !strings.Contains(dbody, want) {
			t.Errorf("Detail ohne %q (%d)", want, detail.Code)
		}
	}
	if strings.Contains(dbody, "PRTFREMD"+e.sfx) {
		t.Errorf("Detail: fremdes Projekt im Baum")
	}

	// Beteiligte ändern: auch ohne projects.edit, wer am Projekt beteiligt ist – sonst niemand
	filtered := e.do(e.h.ProjectBriefWeb, "GET", "/projects/"+mine+"/brief?q="+q, own, map[string]string{"id": mine}, nil).Body.String()
	for _, want := range []string{"#project-people-card", "q=" + q} {
		if !strings.Contains(filtered, want) {
			t.Errorf("Kurzansicht der beteiligten Person ohne %q", want)
		}
	}
	if strings.Contains(e.do(e.h.ProjectBriefWeb, "GET", "/projects/"+mine+"/brief", viewer, map[string]string{"id": mine}, nil).Body.String(), "#project-people-card") {
		t.Error("Beteiligte ändern ohne Recht und ohne Beteiligung")
	}

	// Detailseite: der Baum folgt dem Kategorie-Filter wie die Liste
	leaf := `data-wt-leaf="` + other + `"`
	for target, want := range map[string]bool{"/projects/" + mine: true, "/projects/" + mine + "?tag=00000000-0000-0000-0000-000000000001": false} {
		got := e.do(e.h.ProjectDetail, "GET", target, viewer, map[string]string{"id": mine}, nil).Body.String()
		if strings.Contains(got, leaf) != want {
			t.Errorf("%s: Blatt im Baum = %v erwartet", target, want)
		}
	}
}
