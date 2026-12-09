//go:build integration

// Labor (0.82.140), Korrekturrunde 2: Abteilung ab dem Anlegen fest, Messmittel je Stück, Statistik mit
// zu wenigen Werten, Vollständigkeit am Server, Import-Sperren und Zwischenspeicher, Zielordner,
// Auftragszahl der Planliste.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestLabR2 ./internal/web/
package web

import (
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// Wechselt die Anlage die Abteilung, bekommen dadurch nicht mehr Personen Rechte am Auftrag: er bleibt
// in der Abteilung, in der er angelegt wurde (Detail, Liste, Planliste, Aktionen).
func TestLabR2DepartmentFixedAtCreation(t *testing.T) {
	e := newLabEnv(t)
	plant := e.infra("LR1", e.dA, "")
	plan := e.plan("Plan Fest ", plant, "", false, "each", labFeat{key: "d", name: "Durchmesser", kind: "measure", lower: 9.0, upper: 11.0})
	a := e.person("lr1a", "lab.view@"+e.dA, "lab.test@"+e.dA)
	b := e.person("lr1b", "lab.view@"+e.dB, "lab.test@"+e.dB)
	e.inRepoRoot()
	o, loc := e.createOrder(a, plan, plant, "1")
	if o == "" {
		t.Fatal(loc)
	}
	if e.id(`SELECT dept_ids[1]::text FROM lab_orders WHERE id = $1::uuid`, o) != e.dA {
		t.Fatal("Abteilung am Auftrag nicht festgehalten")
	}
	// die Anlage wechselt in Abteilung B
	e.exec(`UPDATE infrastructure SET department_id = $2::uuid WHERE id = $1::uuid`, plant, e.dB)
	for who, want := range map[string]int{a: 200, b: 403} {
		if w := e.serve("/lab/{id}", e.h.LabOrderPage, e.req("GET", "/lab/"+o, who, nil)); w.Code != want {
			t.Errorf("Detail nach Abteilungswechsel: %d, erwartet %d", w.Code, want)
		}
	}
	fd := e.featureID(o, "d")
	if w := e.post(e.h.LabValuesWeb, o, "values", b, url.Values{"v_1_" + fd: {"10"}}); w.Code != 403 {
		t.Errorf("Werte der fremden Abteilung: %d", w.Code)
	}
	if w := e.serve("/lab", e.h.LabPage, e.req("GET", "/lab?q="+e.sfx, b, nil)); strings.Contains(w.Body.String(), "Auftrag "+e.sfx) {
		t.Error("Liste zeigt den Auftrag nach dem Wechsel der Anlagenabteilung")
	}
	if w := e.serve("/lab", e.h.LabPage, e.req("GET", "/lab?q="+e.sfx, a, nil)); !strings.Contains(w.Body.String(), "Auftrag "+e.sfx) {
		t.Error("Liste zeigt den Auftrag in der eigenen Abteilung nicht")
	}
	// ein Auftrag ohne jede Abteilung ist nur mit dem Recht „überall“ sichtbar
	o2 := e.id(`INSERT INTO lab_orders (title, plan_name) VALUES ('Ohne ' || $1::text, 'x') RETURNING id::text`, e.sfx)
	if w := e.serve("/lab/{id}", e.h.LabOrderPage, e.req("GET", "/lab/"+o2, a, nil)); w.Code != 403 {
		t.Errorf("Auftrag ohne Abteilung für Abteilungsrecht: %d", w.Code)
	}
	all := e.person("lr1all", "lab.view")
	if w := e.serve("/lab/{id}", e.h.LabOrderPage, e.req("GET", "/lab/"+o2, all, nil)); w.Code != 200 {
		t.Errorf("Auftrag ohne Abteilung mit Recht überall: %d", w.Code)
	}
}

// Messmittel je Stück: eine Wertkorrektur ohne Wechsel der Messmittel-Spalte behält das Messmittel des
// Stücks (auch wenn es inzwischen gesperrt ist); ein Spaltenwechsel greift nicht bei geänderten Zellen.
func TestLabR2GaugePerPiece(t *testing.T) {
	e := newLabEnv(t)
	plant := e.infra("LR2", e.dA, "")
	plan := e.plan("Plan Stück ", plant, "", false, "each", labFeat{key: "d", name: "Durchmesser", kind: "measure", lower: 9.0, upper: 11.0, gauge: true})
	u := e.person("lr2", "lab.view", "lab.test", "gauges.view")
	e.inRepoRoot()
	o, loc := e.createOrder(u, plan, plant, "2")
	if o == "" {
		t.Fatal(loc)
	}
	fd := e.featureID(o, "d")
	g1 := e.id(`INSERT INTO gauges (name, next_due) VALUES ('MM eins ' || $1::text, CURRENT_DATE + 30) RETURNING number`, e.sfx)
	g2 := e.id(`INSERT INTO gauges (name, next_due) VALUES ('MM zwei ' || $1::text, CURRENT_DATE + 30) RETURNING number`, e.sfx)
	gauge := func(piece int) string {
		return e.id(`SELECT gauge_number FROM lab_values WHERE order_id = $1::uuid AND feature_id = $2::uuid AND piece = $3`, o, fd, piece)
	}
	raw := func(piece int) string {
		return e.id(`SELECT raw FROM lab_values WHERE order_id = $1::uuid AND feature_id = $2::uuid AND piece = $3`, o, fd, piece)
	}
	// Stück 1 mit g1, Stück 2 mit g2
	e.post(e.h.LabValuesWeb, o, "values", u, url.Values{"v_1_" + fd: {"10"}, "g_" + fd: {g1}})
	e.post(e.h.LabValuesWeb, o, "values", u, url.Values{"v_2_" + fd: {"10"}, "g_" + fd: {g2}})
	if gauge(1) == "" || gauge(2) == "" {
		t.Fatalf("Ausgangslage: %q %q", gauge(1), gauge(2))
	}
	// g1 wird gesperrt (ausgemustert); die Spalte zeigt g2 (sub == og): Stück 1 behält g1
	e.exec(`UPDATE gauges SET status = 'retired' WHERE number = $1`, g1)
	w := e.post(e.h.LabValuesWeb, o, "values", u, url.Values{"o_1_" + fd: {"10"}, "v_1_" + fd: {"10,2"}, "g_" + fd: {g2}, "og_" + fd: {g2}})
	if locQuery(w, "fehler") != "" {
		t.Fatalf("Wertkorrektur mit gesperrtem Altmessmittel: %s", w.Header().Get("Location"))
	}
	if raw(1) != "10.2" || gauge(1) != g1 {
		t.Errorf("Stück 1: Wert %q Messmittel %q (erwartet 10.2 und %s)", raw(1), gauge(1), g1)
	}
	// ein neu gewähltes, gesperrtes Messmittel wird abgelehnt
	w = e.post(e.h.LabValuesWeb, o, "values", u, url.Values{"o_2_" + fd: {"10"}, "v_2_" + fd: {"10,3"}, "g_" + fd: {g1}, "og_" + fd: {g2}})
	if locQuery(w, "fehler") == "" || raw(2) != "10" {
		t.Errorf("neu gewähltes gesperrtes Messmittel angenommen: %s", w.Header().Get("Location"))
	}
	// Spaltenwechsel auf g2 → g3 für eine Zelle, die inzwischen jemand anderes geändert hat: Konflikt, Messmittel bleibt
	g3 := e.id(`INSERT INTO gauges (name, next_due) VALUES ('MM drei ' || $1::text, CURRENT_DATE + 30) RETURNING number`, e.sfx)
	e.post(e.h.LabValuesWeb, o, "values", u, url.Values{"o_2_" + fd: {"10"}, "v_2_" + fd: {"9,5"}, "g_" + fd: {g2}, "og_" + fd: {g2}})
	w = e.post(e.h.LabValuesWeb, o, "values", u, url.Values{"o_2_" + fd: {"10"}, "v_2_" + fd: {"10"}, "g_" + fd: {g3}, "og_" + fd: {g2}})
	if gauge(2) != g2 || raw(2) != "9.5" {
		t.Errorf("Spaltenwechsel überschrieb eine geänderte Zelle: %q %q", raw(2), gauge(2))
	}
	_ = w
}

// Statistik mit zu wenigen Werten bewertet nicht vorzeitig; „jedes Stück“ darf es.
func TestLabR2StatsFallbackAndCompleteness(t *testing.T) {
	e := newLabEnv(t)
	plant := e.infra("LR3", e.dA, "")
	// Statistik, 3 Stücke, nur ein Wert außerhalb: weder vorschlagen noch bewerten
	for _, fourEyes := range []bool{false, true} {
		plan := e.plan("Plan Rückfall ", plant, "", fourEyes, "stats", labFeat{key: "d", name: "Durchmesser", kind: "measure", lower: 9.0, upper: 11.0})
		u := e.person("lr3"+map[bool]string{false: "n", true: "v"}[fourEyes], "lab.view", "lab.test", "lab.release")
		e.inRepoRoot()
		o, loc := e.createOrder(u, plan, plant, "3")
		if o == "" {
			t.Fatal(loc)
		}
		fd := e.featureID(o, "d")
		e.post(e.h.LabValuesWeb, o, "values", u, url.Values{"v_1_" + fd: {"50"}})
		step, h := "evaluate", e.h.LabEvaluateWeb
		if fourEyes {
			step, h = "propose", e.h.LabProposeWeb
		}
		w := e.post(h, o, step, u, url.Values{})
		if locQuery(w, "fehler") == "" || e.id(`SELECT status FROM lab_orders WHERE id = $1::uuid`, o) != "in_test" {
			t.Errorf("Statistik mit einem Wert (Vier-Augen %v): bewertet/vorgeschlagen (%s)", fourEyes, w.Header().Get("Location"))
		}
		// alle drei Werte da: jetzt wird bewertet
		e.post(e.h.LabValuesWeb, o, "values", u, url.Values{"o_1_" + fd: {"50"}, "v_1_" + fd: {"50"}, "v_2_" + fd: {"10"}, "v_3_" + fd: {"10"}})
		w = e.post(h, o, step, u, url.Values{})
		if locQuery(w, "fehler") != "" {
			t.Errorf("vollständig, aber nicht bewertet: %s", w.Header().Get("Location"))
		}
	}
	// „jedes Stück“ mit Vier-Augen: ein Wert außerhalb genügt zum Vorschlagen (einzige Ausnahme)
	plan := e.plan("Plan Ausnahme ", plant, "", true, "each", labFeat{key: "d", name: "Durchmesser", kind: "measure", lower: 9.0, upper: 11.0})
	u := e.person("lr3x", "lab.view", "lab.test", "lab.release")
	o, loc := e.createOrder(u, plan, plant, "3")
	if o == "" {
		t.Fatal(loc)
	}
	fd := e.featureID(o, "d")
	e.post(e.h.LabValuesWeb, o, "values", u, url.Values{"v_1_" + fd: {"10"}})
	if w := e.post(e.h.LabProposeWeb, o, "propose", u, url.Values{}); locQuery(w, "fehler") == "" {
		t.Errorf("unvollständig und ohne Verstoß vorgeschlagen: %s", w.Header().Get("Location"))
	}
	e.post(e.h.LabValuesWeb, o, "values", u, url.Values{"o_1_" + fd: {"10"}, "v_1_" + fd: {"10"}, "v_2_" + fd: {"50"}})
	if w := e.post(e.h.LabProposeWeb, o, "propose", u, url.Values{}); locQuery(w, "fehler") != "" || e.id(`SELECT COALESCE(proposed_result,'') FROM lab_orders WHERE id = $1::uuid`, o) != "nok" {
		t.Errorf("each mit Verstoß: %s", w.Header().Get("Location"))
	}
}

// Import: die Tabelle liegt kurz auf dem Server (Person und Auftrag gebunden); die Spaltenzuordnung merkt nur,
// wer lab.edit am Plan hat; Plan löschen und Import-Übernehmen verklemmen sich nicht.
func TestLabR2ImportCacheAndLocks(t *testing.T) {
	e := newLabEnv(t)
	plant := e.infra("LR4", e.dA, "")
	plan := e.plan("Plan Import ", plant, "", false, "each", labFeat{key: "d", name: "Durchmesser", kind: "measure", lower: 9.0, upper: 11.0})
	u := e.person("lr4", "lab.view", "lab.test", "lab.edit")
	other := e.person("lr4o", "lab.view", "lab.test")
	e.inRepoRoot()
	o, loc := e.createOrder(u, plan, plant, "1")
	if o == "" {
		t.Fatal(loc)
	}
	fd := e.featureID(o, "d")
	table := [][]string{{"Stück", "Durchmesser"}, {"1", "10"}}
	id := labImports.put(time.Now(), u, o, table)
	form := url.Values{"table_id": {id}, "source": {"csv"}, "col_piece": {"0"}, "col_" + fd: {"1"}, "save_map": {"1"}}
	// eine andere Person kann die Kennung nicht benutzen
	if w := e.post(e.h.LabImportApplyWeb, o, "import/apply", other, form); locQuery(w, "fehler") == "" {
		t.Error("Kennung einer anderen Person angenommen")
	}
	if w := e.post(e.h.LabImportApplyWeb, o, "import/apply", u, form); locQuery(w, "fehler") != "" {
		t.Fatalf("Übernehmen: %s", w.Header().Get("Location"))
	}
	if e.count(`SELECT COUNT(*) FROM lab_plans WHERE id = $1::uuid AND import_map <> '{}'::jsonb`, plan) != 1 {
		t.Error("Zuordnung mit lab.edit nicht gemerkt")
	}
	// nach dem Übernehmen ist die Kennung verbraucht
	if w := e.post(e.h.LabImportApplyWeb, o, "import/apply", u, form); locQuery(w, "fehler") == "" {
		t.Error("Kennung zweimal benutzt")
	}
	// ohne lab.view am Auftrag: weder Werte speichern noch Import übernehmen
	noView := e.person("lr4n", "lab.test")
	if w := e.post(e.h.LabValuesWeb, o, "values", noView, url.Values{"v_1_" + fd: {"10"}}); w.Code != 403 {
		t.Errorf("Werte ohne lab.view: %d", w.Code)
	}
	id = labImports.put(time.Now(), noView, o, table)
	if w := e.post(e.h.LabImportApplyWeb, o, "import/apply", noView, url.Values{"table_id": {id}, "col_" + fd: {"1"}}); w.Code != 403 {
		t.Errorf("Import ohne lab.view: %d", w.Code)
	}

	// Plan löschen und gleichzeitig Übernehmen mit Merken der Zuordnung: darf nicht verklemmen
	admin := e.person("lr4a", "lab.view", "lab.test", "lab.edit", "lab.admin")
	for i := 0; i < 6; i++ {
		p := e.plan("Plan Sperre ", plant, "", false, "each", labFeat{key: "d", name: "Durchmesser", kind: "measure", lower: 9.0, upper: 11.0})
		oo, loc := e.createOrder(admin, p, plant, "1")
		if oo == "" {
			t.Fatal(loc)
		}
		f2 := e.featureID(oo, "d")
		tid := labImports.put(time.Now(), admin, oo, table)
		var wg sync.WaitGroup
		done := make(chan struct{})
		wg.Add(2)
		go func() {
			defer wg.Done()
			e.post(e.h.LabImportApplyWeb, oo, "import/apply", admin, url.Values{"table_id": {tid}, "source": {"csv"}, "col_piece": {"0"}, "col_" + f2: {"1"}, "save_map": {"1"}})
		}()
		go func() {
			defer wg.Done()
			e.serve("/lab/plans/{id}/delete", e.h.LabPlanDeleteWeb, e.req("POST", "/lab/plans/"+p+"/delete", admin, url.Values{}))
		}()
		go func() { wg.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(30 * time.Second):
			t.Fatal("Verklemmung zwischen Import-Übernehmen und Löschen des Plans")
		}
		if e.count(`SELECT COUNT(*) FROM lab_plans WHERE id = $1::uuid`, p) != 0 {
			t.Error("Plan nicht gelöscht")
		}
	}
}

// Zielordner am schon eingetragenen Laufwerk ändert nur, wer Netzlaufwerke verwalten darf.
func TestLabR2DriveSubfolder(t *testing.T) {
	e := newLabEnv(t)
	plant := e.infra("LR5", e.dA, "")
	plan := e.plan("Plan Ordner ", plant, "", false, "each", labFeat{key: "d", name: "Durchmesser", kind: "measure", lower: 9.0, upper: 11.0})
	u := e.person("lr5", "lab.view", "lab.edit")
	drive := e.id(`INSERT INTO network_drives (name, kind, source, key) VALUES ('Lab ' || $1::text, 'local', $2, 'labr' || $1::text) RETURNING id::text`, e.sfx, t.TempDir())
	e.exec(`UPDATE lab_plans SET drive_id = $2::uuid, drive_subfolder = 'alt' WHERE id = $1::uuid`, plan, drive)
	e.inRepoRoot()
	form := url.Values{"name": {"Plan Ordner " + e.sfx}, "infrastructure_id": {plant}, "drive_id": {drive}, "drive_subfolder": {"neu"}, "f_name": {"Maß"}, "f_kind": {"measure"}}
	w := e.serve("/lab/plans/{id}/edit", e.h.LabPlanSaveWeb, e.req("POST", "/lab/plans/"+plan+"/edit", u, form))
	if locQuery(w, "fehler") == "" || e.id(`SELECT drive_subfolder FROM lab_plans WHERE id = $1::uuid`, plan) != "alt" {
		t.Errorf("Zielordner ohne Verwaltungsrecht geändert: %s", w.Header().Get("Location"))
	}
	form.Set("drive_subfolder", "alt")
	w = e.serve("/lab/plans/{id}/edit", e.h.LabPlanSaveWeb, e.req("POST", "/lab/plans/"+plan+"/edit", u, form))
	if locQuery(w, "fehler") != "" {
		t.Errorf("unveränderter Zielordner abgelehnt: %s", w.Header().Get("Location"))
	}
}

// Die Auftragszahl der Planliste zählt nur sichtbare Aufträge (hier: nicht die an einer Anlage im Bau).
func TestLabR2PlanCountVisibleOnly(t *testing.T) {
	e := newLabEnv(t)
	plant := e.infra("LR6a", e.dA, "")
	locked := e.infra("LR6b", e.dA, "")
	plan := e.plan("Plan Zählen ", plant, "", false, "each", labFeat{key: "d", name: "Durchmesser", kind: "measure", lower: 9.0, upper: 11.0})
	u := e.person("lr6", "lab.view", "lab.test")
	e.inRepoRoot()
	if o, loc := e.createOrder(u, plan, plant, "1"); o == "" {
		t.Fatal(loc)
	}
	o2, loc := e.createOrder(u, plan, locked, "1")
	if o2 == "" {
		t.Fatal(loc)
	}
	owner := e.person("lr6o")
	project := e.id(`INSERT INTO projects (name, created_by) VALUES ($1, $2::uuid) RETURNING id::text`, "LR6 P "+e.sfx, owner)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(e.ctx, `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = $1::uuid`, locked)
		_, _ = e.pool.Exec(e.ctx, `DELETE FROM project_members WHERE project_id = $1::uuid`, project)
		_, _ = e.pool.Exec(e.ctx, `DELETE FROM projects WHERE id = $1::uuid`, project)
	})
	count := func() string {
		w := e.serve("/lab/plans", e.h.LabPlansPage, e.req("GET", "/lab/plans?q="+e.sfx, u, nil))
		row := regexp.MustCompile(`(?s)Plan Zählen.*?</tr>`).FindString(w.Body.String())
		m := regexp.MustCompile(`<td>(\d+)</td>`).FindAllStringSubmatch(row, -1)
		if len(m) == 0 {
			return ""
		}
		return m[len(m)-1][1]
	}
	e.h.construction = &constructionCache{load: e.h.loadConstructionSnapshot}
	if got := count(); got != "2" {
		t.Fatalf("vor dem Bau: %q", got)
	}
	e.exec(`UPDATE infrastructure SET construction_project_id = $2::uuid, construction_since = NOW() WHERE id = $1::uuid`, locked, project)
	e.h.construction = &constructionCache{load: e.h.loadConstructionSnapshot}
	if got := count(); got != "1" {
		t.Errorf("Auftragszahl mit gesperrtem Auftrag: %q (erwartet 1)", got)
	}
}
