//go:build integration

// Anlagen › Infrastruktur mit Baum (0.82.156): Sicht und Rechte wie die bisherige Seite, Liste,
// Kurzansicht, Anlagenseite, CSV; klassischer Rahmen ohne Baum.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run InfraTree ./internal/web/
package web

import (
	"net/http"
	"strings"
	"testing"

	"pdh/internal/core/users"
)

func TestInfraTreeFramesAndRights(t *testing.T) {
	e := newGaugeEnv(t)
	e.inRepoRoot()
	e.h.users = users.NewService(users.NewRepository(e.pool), "test-secret", 1)
	hall := e.infra("Halle", e.dA, "")
	plant := e.infra("Presse", e.dA, hall)
	other := e.infra("Fremdanlage", e.dB, "")
	// sehen überall (wie bisher), bearbeiten nur in Abteilung A
	uid := e.person("itree", "infrastructure.view", "infrastructure.edit@"+e.dA)

	page := func(path string) string {
		w := e.serve("/infrastructure", e.h.Infrastructure, e.req("GET", path, uid, nil))
		if w.Code != 200 {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	classic := page("/infrastructure")
	if strings.Contains(classic, "wt-tree") || !strings.Contains(classic, `id="infra-tree"`) || strings.Contains(classic, "data-wa-row") {
		t.Fatal("klassischer Rahmen: kein Baum, Seite wie bisher")
	}

	e.exec(`UPDATE users SET ui_frame = 'new' WHERE id = $1::uuid`, uid)
	body := page("/infrastructure")
	for _, want := range []string{`class="wt-tree"`, `data-tree-move="/infrastructure/"`, `data-wa-row="` + plant + `"`,
		`data-wa-brief="/infrastructure/` + plant + `/brief"`, "Fremdanlage" + e.sfx, `data-wt-view="tree"`, `id="new-node-form"`, `id="easy-texts"`} {
		if !strings.Contains(body, want) {
			t.Errorf("Liste ohne %s", want)
		}
	}
	if strings.Contains(body, `id="infra-tree"`) || strings.Contains(body, "Infrastruktur-Topologie") {
		t.Error("neuer Rahmen: alter Baum bzw. doppelte Überschrift")
	}
	if csv := page("/infrastructure?export=csv"); !strings.Contains(csv, "Presse"+e.sfx) || strings.Contains(csv, "<html") {
		t.Errorf("CSV: %.300s", csv)
	}

	brief := func(id string) string {
		w := e.serve("/infrastructure/{id}/brief", e.h.InfraBrief, e.req("GET", "/infrastructure/"+id+"/brief", uid, nil))
		if w.Code != 200 {
			t.Fatalf("Kurzansicht: %d %s", w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	own := brief(hall)
	for _, want := range []string{`data-wa-brief-for="` + hall + `"`, "wa-brief-ribbon", `data-std-sel="` + hall + `"`,
		`data-std-can="cut mark into"`, "Presse" + e.sfx} {
		if !strings.Contains(own, want) {
			t.Errorf("Kurzansicht ohne %s", want)
		}
	}
	if foreign := brief(other); !strings.Contains(foreign, `data-std-can="-"`) || strings.Contains(foreign, "?verschieben=1") {
		t.Error("fremde Abteilung: Bearbeiten-Tasten nicht gesperrt")
	}

	for id, can := range map[string]string{plant: "cut mark into", other: "-"} {
		w := e.serve("/infrastructure/{id}", e.h.InfraDetail, e.req("GET", "/infrastructure/"+id, uid, nil))
		b := w.Body.String()
		if w.Code != 200 || !strings.Contains(b, `class="wt-tree"`) || !strings.Contains(b, `class="wt-dtitle"`) ||
			!strings.Contains(b, `data-std-can="`+can+`"`) || !strings.Contains(b, `data-tab="records"`) {
			t.Errorf("Anlagenseite %s: %d", id, w.Code)
		}
		if strings.Contains(b, `id="infra-menu"`) {
			t.Error("Tasten der Anlagenseite doppelt (Band und Kopf)")
		}
	}

	// Hinweisseite „Anlage im Bau“: Baum und Band, aber keine Taste frei; im Baum kein Ziel
	proj := e.id(`INSERT INTO projects (name, created_by) VALUES ($1, $2::uuid) RETURNING id::text`, "Bau "+e.sfx, e.person("itreeboss"))
	e.exec(`UPDATE infrastructure SET construction_project_id = $1::uuid, construction_since = NOW() WHERE id = $2::uuid`, proj, other)
	defer func() {
		e.exec(`UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = $1::uuid`, other)
		e.exec(`DELETE FROM projects WHERE id = $1::uuid`, proj)
	}()
	guarded := e.h.ConstructionInfraMiddleware(http.HandlerFunc(e.h.InfraDetail))
	w := e.serve("/infrastructure/{id}", guarded.ServeHTTP, e.req("GET", "/infrastructure/"+other, uid, nil))
	hint := w.Body.String()
	if w.Code != 200 || !strings.Contains(hint, `class="cn-hint"`) || !strings.Contains(hint, "data-tree-locked") ||
		!strings.Contains(hint, `data-std-into="-"`) || strings.Contains(hint, `data-ribbon-action="std-`) {
		t.Errorf("Hinweisseite: %d, Standardtasten nicht gesperrt: %v %v %v %v", w.Code, strings.Contains(hint, `class="cn-hint"`), strings.Contains(hint, "data-tree-locked"), strings.Contains(hint, `data-std-into="-"`), strings.Contains(hint, `data-ribbon-action="std-`))
	}

	// ohne Ansichtsrecht wie bisher: weder Liste noch Kurzansicht
	no := e.person("itreeno")
	for path, fn := range map[string]func() int{
		"liste": func() int {
			return e.serve("/infrastructure", e.h.Infrastructure, e.req("GET", "/infrastructure", no, nil)).Code
		},
		"brief": func() int {
			return e.serve("/infrastructure/{id}/brief", e.h.InfraBrief, e.req("GET", "/infrastructure/"+hall+"/brief", no, nil)).Code
		},
	} {
		if code := fn(); code != 403 {
			t.Errorf("%s ohne Recht: %d", path, code)
		}
	}
}
