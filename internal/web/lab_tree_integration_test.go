//go:build integration

// Labor im neuen Rahmen (0.82.155): Baum mit Sicht je Abteilung, ?ort=, Kurzansicht mit Menüband,
// keine Namen fremder Anlagen, klassischer Rahmen unverändert. Reiter-Bedingungen in Go wie in SQL.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run Lab ./internal/web/
package web

import (
	"bytes"
	"context"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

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

// labFailTracer lässt genau die Abfragen mit diesem Text scheitern (abgebrochener Kontext).
type labFailTracer struct{ sql string }

func (f labFailTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	if !strings.Contains(d.SQL, f.sql) {
		return ctx
	}
	c, cancel := context.WithCancel(ctx)
	cancel()
	return c
}

func (labFailTracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestLabTreeActionsAndFailures(t *testing.T) {
	e := newLabEnv(t)
	e.inRepoRoot()
	e.h.users = users.NewService(users.NewRepository(e.pool), "test", 1)
	plant := e.id(`INSERT INTO infrastructure (name, type, department_id) VALUES ('Halle' || $1::text, 'plant', $2::uuid) RETURNING id::text`, e.sfx, e.dA)
	plan := e.plan("Tastenplan ", plant, "", false, "each", labFeat{key: "d", name: "Dicke", kind: "measure"})
	freePlan := e.plan("Freiplan ", "", "", false, "each", labFeat{key: "d", name: "Dicke", kind: "measure"})
	uid := e.person("lakt", permLabView, permLabTest+"@"+e.dA, permLabRelease, permLabAdmin)
	e.exec(`UPDATE users SET ui_frame = 'new' WHERE id = $1::uuid`, uid)
	o, loc := e.createOrder(uid, plan, plant, "2")
	if o == "" {
		t.Fatalf("Auftrag nicht angelegt: %s", loc)
	}
	get := func(pattern string, fn http.HandlerFunc, path string) string {
		w := e.serve(pattern, fn, e.req("GET", path, uid, nil))
		if w.Code != 200 {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	// Menüband = alles vor dem Baum
	band := func(body string) string {
		i := strings.Index(body, `class="wt-tree"`)
		if i < 0 || !strings.Contains(body[:i], "data-ribbon-page") {
			t.Fatal("Menüband oder Baum fehlt")
		}
		return body[:i]
	}

	// Import-Vorschau behält Baum und Labor-Menüband
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", "werte.csv")
	_, _ = fw.Write([]byte("Stück;Dicke\n1;1,5\n"))
	_ = mw.Close()
	req := e.req("POST", "/lab/"+o+"/import", uid, nil)
	req.Body = io.NopCloser(&buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.ContentLength = int64(buf.Len())
	w := e.serve("/lab/{id}/import", e.h.LabImportWeb, req)
	if w.Code != http.StatusOK {
		t.Fatalf("Vorschau: %d %s", w.Code, w.Header().Get("Location"))
	}
	if b := band(w.Body.String()); !strings.Contains(b, "/lab/"+o+"/delete") {
		t.Error("Import-Vorschau: Menüband ohne den Prüfauftrag")
	}

	// ?open=: Band ohne Auswahl (Ausgangszustand für pdh-tree.js), Baum markiert den Eintrag
	page := get("/lab", e.h.LabPage, "/lab?open="+o)
	if b := band(page); strings.Contains(b, "/lab/"+o+"/delete") || strings.Contains(b, "/lab/"+o+"?tab=values") {
		t.Error("Liste mit ?open=: Band gehört schon zum Eintrag")
	}
	if !strings.Contains(page, `data-wt-leaf="`+o+`"`) {
		t.Error("Baum ohne den gewählten Auftrag")
	}
	if b := band(get("/lab/plans", e.h.LabPlansPage, "/lab/plans?open="+plan)); strings.Contains(b, "/lab/plans/"+plan+"/delete") {
		t.Error("Planliste mit ?open=: Band gehört schon zum Plan")
	}
	br := get("/lab/{id}/brief", e.h.LabBrief, "/lab/"+o+"/brief")
	if !strings.Contains(br, "/lab/"+o+"/delete") || !strings.Contains(br, "löschen? (") {
		t.Error("Kurzansicht: Löschen ohne Nennung des Eintrags")
	}

	// Plan ohne Abteilung, lab.test nur in einer Abteilung: Anlegen geht über die Anlage
	if br := get("/lab/plans/{id}/brief", e.h.LabPlanBrief, "/lab/plans/"+freePlan+"/brief"); !strings.Contains(br, "/lab/new?plan="+freePlan) {
		t.Error("Prüfauftrag anlegen ist ausgegraut, obwohl der Server es erlaubt")
	}

	// Baum lädt nicht, Knotenfilter gesetzt: CSV meldet den Fehler statt leer zu sein
	cfg := e.pool.Config()
	cfg.ConnConfig.Tracer = labFailTracer{"COUNT(DISTINCT piece) FROM lab_values"}
	bad, err := pgxpool.NewWithConfig(e.ctx, cfg)
	e.must(err)
	defer bad.Close()
	e.h.db = bad
	defer func() { e.h.db = e.pool }()
	if w := e.serve("/lab", e.h.LabPage, e.req("GET", "/lab?export=csv&ort="+plant, uid, nil)); w.Code != http.StatusInternalServerError {
		t.Errorf("CSV ohne Baumdaten: %d %q", w.Code, w.Body.String())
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
	for _, tab := range e.h.labTabs(e.ctx, f, url.Values{}, true) {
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
