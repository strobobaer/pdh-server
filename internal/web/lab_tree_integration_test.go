//go:build integration

// Labor im neuen Rahmen (0.82.155): Baum mit Sicht je Abteilung, ?ort=, Kurzansicht mit Menüband,
// keine Namen fremder Anlagen, klassischer Rahmen unverändert. Reiter-Bedingungen in Go wie in SQL.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run Lab ./internal/web/
package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"pdh/internal/core/users"
)

func TestLabTreeSightAndFrames(t *testing.T) {
	e := newLabEnv(t)
	e.inRepoRoot()
	e.h.users = users.NewService(users.NewRepository(e.pool), "test", 1)
	top := e.id(`INSERT INTO infrastructure (name, type, department_id) VALUES ('Geheim' || $1::text, 'plant', $2::uuid) RETURNING id::text`, e.sfx, e.dB)
	sub := e.id(`INSERT INTO infrastructure (name, type, department_id, parent_id) VALUES ('Unten' || $1::text, 'plant', $2::uuid, $3::uuid) RETURNING id::text`, e.sfx, e.dA, top)
	plan := e.plan("Baumplan ", sub, "", false, "each", labFeat{key: "d", name: "Dicke", kind: "measure"})
	deptPlan := e.plan("Abteilungsplan ", "", e.dA, false, "each", labFeat{key: "d", name: "Dicke", kind: "measure"})
	hiddenPlan := e.plan("Fremdplan ", top, e.dA, false, "each", labFeat{key: "d", name: "Dicke", kind: "measure"})
	uid := e.person("ltree", permLabView+"@"+e.dA, permLabTest+"@"+e.dA, permLabEdit+"@"+e.dA)
	o1, loc := e.createOrder(uid, plan, sub, "2")
	if o1 == "" {
		t.Fatalf("Auftrag nicht angelegt: %s", loc)
	}
	// Auftrag mit eigener Abteilung an einer Anlage, die die Person nicht sieht
	o2 := e.id(`INSERT INTO lab_orders (plan_name, title, infrastructure_id, dept_ids) VALUES ('x', 'Versteckt ' || $1::text, $2::uuid, ARRAY[$3::uuid]) RETURNING id::text`, e.sfx, sub, e.dA)
	e.exec(`UPDATE lab_orders SET infrastructure_id = $2::uuid, dept_ids = ARRAY[$3::uuid] WHERE id = $1::uuid`, o2, top, e.dA)

	get := func(pattern string, fn http.HandlerFunc, path string) string {
		w := e.serve(pattern, fn, e.req("GET", path, uid, nil))
		if w.Code != 200 {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	// nur Baum und Seiteninhalt (die Assistenten dahinter liefern den ganzen Anlagenbaum)
	cut := func(body, from, end string) string {
		i := strings.Index(body, from)
		if i < 0 {
			t.Fatalf("%q fehlt", from)
		}
		body = body[i:]
		j := strings.Index(body, end)
		if j < 0 {
			t.Fatalf("Ende %q fehlt", end)
		}
		return body[:j]
	}
	check := func(what, s string) {
		if strings.Contains(s, "Geheim"+e.sfx) {
			t.Errorf("%s nennt die fremde Anlage", what)
		}
	}
	q := "?q=" + url.QueryEscape(e.sfx)

	classic := get("/lab", e.h.LabPage, "/lab"+q)
	if strings.Contains(classic, "wt-tree") || !strings.Contains(classic, "lb-open") || strings.Contains(classic, "data-wa-row") {
		t.Error("klassischer Rahmen: kein Baum, Zeilen wie bisher")
	}

	e.exec(`UPDATE users SET ui_frame = 'new' WHERE id = $1::uuid`, uid)
	body := get("/lab", e.h.LabPage, "/lab"+q)
	tree := cut(body, `class="wt-tree"`, "</aside>")
	list := cut(body, `class="lb-page"`, "</main>")
	check("Baum", tree)
	check("Liste", list)
	for _, want := range []string{"Unten" + e.sfx, "Anlage ohne Zugang", o1, o2} {
		if !strings.Contains(tree, want) {
			t.Errorf("Baum: %s fehlt", want)
		}
	}
	if !strings.Contains(list, `data-wa-row="`+o1+`"`) || strings.Contains(list, "<h1") {
		t.Error("Liste: Zeile fehlt oder doppelte Überschrift")
	}
	csv := get("/lab", e.h.LabPage, "/lab"+q+"&export=csv")
	check("CSV", csv)
	if only := get("/lab", e.h.LabPage, "/lab?ort="+sub); !strings.Contains(only, `data-wa-row="`+o1+`"`) || strings.Contains(only, `data-wa-row="`+o2+`"`) {
		t.Error("Knotenfilter zeigt nicht genau die Anlage")
	}
	if f := get("/lab", e.h.LabPage, "/lab?anlage="+top); !strings.Contains(cut(f, `class="lb-page"`, "</main>"), "Anlage einer anderen Abteilung") {
		t.Error("?anlage= nicht als Filter sichtbar")
	}
	for _, id := range []string{o1, o2} {
		br := get("/lab/{id}/brief", e.h.LabBrief, "/lab/"+id+"/brief")
		check("Kurzansicht", br)
		if !strings.Contains(br, "wa-brief-ribbon") || !strings.Contains(br, "?tab=values") {
			t.Errorf("Kurzansicht ohne Menüband: %s", br)
		}
		for _, tab := range []string{"", "?tab=values"} {
			page := get("/lab/{id}", e.h.LabOrderPage, "/lab/"+id+tab)
			check("Detail-Baum", cut(page, `class="wt-tree"`, "</aside>"))
			main := cut(page, `class="lb-page"`, "</main>")
			check("Detail"+tab, main)
			if strings.Contains(main, "list-tabs") || strings.Contains(main, "<h1") || !strings.Contains(main, "wt-dtitle") {
				t.Errorf("Detail%s: doppelte Überschrift oder Reiterleiste", tab)
			}
		}
	}
	if page := get("/lab/new", e.h.LabNewPage, "/lab/new"); !strings.Contains(page, "wt-tree") {
		t.Error("Neuer Prüfauftrag ohne Baum")
	}

	plans := get("/lab/plans", e.h.LabPlansPage, "/lab/plans"+q)
	pt := cut(plans, `class="wt-tree"`, "</aside>")
	pl := cut(plans, `class="lb-page"`, "</main>")
	check("Plan-Baum", pt)
	check("Plan-Liste", pl)
	for _, want := range []string{plan, deptPlan, hiddenPlan, "Anlage ohne Zugang", "Abteilung "} {
		if !strings.Contains(pt, want) {
			t.Errorf("Plan-Baum: %s fehlt", want)
		}
	}
	if only := get("/lab/plans", e.h.LabPlansPage, "/lab/plans?ort="+labNodeDept+e.dA); !strings.Contains(only, `data-wa-row="`+deptPlan+`"`) || strings.Contains(only, `data-wa-row="`+plan+`"`) {
		t.Error("Abteilungsknoten zeigt nicht genau den Plan ohne Anlage")
	}
	for _, id := range []string{plan, hiddenPlan} {
		br := get("/lab/plans/{id}/brief", e.h.LabPlanBrief, "/lab/plans/"+id+"/brief")
		check("Plan-Kurzansicht", br)
		if !strings.Contains(br, "?plan="+id) {
			t.Errorf("Plan-Kurzansicht ohne Menüband: %s", br)
		}
		page := get("/lab/plans/{id}", e.h.LabPlanPage, "/lab/plans/"+id)
		check("Plan-Detail", cut(page, `class="lb-page"`, "</main>"))
		check("Plan-Detail-Baum", cut(page, `class="wt-tree"`, "</aside>"))
	}
	if w := e.serve("/lab/plans/{id}/brief", e.h.LabPlanBrief, e.req("GET", "/lab/plans/"+plan+"/brief", e.person("lkein"), nil)); w.Code != 404 {
		t.Errorf("Plan-Kurzansicht ohne Recht: %d", w.Code)
	}
}

func TestLabTabMatchLikeSQL(t *testing.T) {
	e := newLabEnv(t)
	for _, c := range [][2]string{{"applied", ""}, {"in_test", ""}, {"review", ""}, {"done", "ok"}, {"done", "nok"}, {"rejected", ""}} {
		e.exec(`INSERT INTO lab_orders (plan_name, title, status, result) VALUES ('x', 'Reiter ' || $1::text, $2, NULLIF($3,''))`, e.sfx, c[0], c[1])
	}
	f := labFilter{q: e.sfx}
	f.sight.All = true
	rows, _, err := e.h.labTreeOrderRows(e.ctx, f)
	e.must(err)
	for _, tab := range e.h.labTabs(e.ctx, f, url.Values{}) {
		n := 0
		for _, o := range rows {
			if labTabMatch(o, tab.Key) {
				n++
			}
		}
		if n != tab.Count {
			t.Errorf("Reiter %q: Baum %d, Liste %d", tab.Key, n, tab.Count)
		}
	}
}
