//go:build integration

// Labor (0.82.140), Korrekturrunde 1: Vier-Augen-Freigabe gebunden an die Vorschlagsfassung und nie durch
// den Ersteller, Werte ohne Datenverlust bei zwei Personen, Bewertung bei fehlenden Werten, Import-Rechte,
// festgehaltene Abteilung, Messmittel-Sicht, Netzlaufwerk, Bau-Sperre.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestLabFix ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// Der Ersteller des Auftrags gibt nicht frei (auch wenn er nicht vorgeschlagen hat); eine veraltete
// Fassung des Vorschlags ergibt 409 und ändert nichts.
func TestLabFixApprovalBinding(t *testing.T) {
	e := newLabEnv(t)
	plant := e.infra("LX1", e.dA, "")
	plan := e.plan("Plan Bindung ", plant, "", true, "each", labFeat{key: "d", name: "Durchmesser", kind: "measure", lower: 9.0, upper: 11.0})
	creator := e.person("lx1c", "lab.view", "lab.test", "lab.release")
	prop := e.person("lx1p", "lab.view", "lab.test")
	other := e.person("lx1o", "lab.view", "lab.release")
	e.inRepoRoot()
	o, loc := e.createOrder(creator, plan, plant, "1")
	if o == "" {
		t.Fatal(loc)
	}
	fd := e.featureID(o, "d")
	status := func() string { return e.id(`SELECT status FROM lab_orders WHERE id = $1::uuid`, o) }
	rev := func() string {
		return e.id(`SELECT COALESCE((extract(epoch FROM date_trunc('microseconds', proposed_at)) * 1000000)::bigint::text, '') FROM lab_orders WHERE id = $1::uuid`, o)
	}
	e.post(e.h.LabValuesWeb, o, "values", prop, url.Values{"v_1_" + fd: {"10"}})
	if w := e.post(e.h.LabProposeWeb, o, "propose", prop, url.Values{}); locQuery(w, "fehler") != "" || status() != "review" {
		t.Fatalf("Vorschlag: %s", w.Header().Get("Location"))
	}
	// der Ersteller hat nicht vorgeschlagen, darf aber nicht freigeben
	if w := e.post(e.h.LabApproveWeb, o, "approve", creator, url.Values{"rev": {rev()}}); locQuery(w, "fehler") == "" || status() != "review" {
		t.Errorf("Ersteller konnte freigeben (%d)", w.Code)
	}
	if w := e.post(e.h.LabRejectWeb, o, "reject", creator, url.Values{"rev": {rev()}, "reason": {"x"}}); locQuery(w, "fehler") == "" || status() != "review" {
		t.Errorf("Ersteller konnte zurückweisen (%d)", w.Code)
	}
	// ohne und mit falscher Fassung: 409
	for _, v := range []url.Values{{}, {"rev": {"123"}}} {
		if w := e.post(e.h.LabApproveWeb, o, "approve", other, v); w.Code != http.StatusConflict || status() != "review" {
			t.Errorf("veraltete Fassung: %d, Status %s", w.Code, status())
		} else if !strings.Contains(w.Body.String(), "geändert") {
			t.Errorf("Text: %q", w.Body.String())
		}
	}
	if w := e.post(e.h.LabApproveWeb, o, "approve", other, url.Values{"rev": {rev()}}); locQuery(w, "fehler") != "" || status() != "done" {
		t.Errorf("Freigabe mit richtiger Fassung: %d %s", w.Code, w.Header().Get("Location"))
	}
}

// Zwei Personen speichern gleichzeitig: nur geänderte Zellen werden geschrieben, ein inzwischen geänderter
// Wert wird nicht überschrieben, unveränderte Zellen behalten Herkunft und Messmittel.
func TestLabFixValuesTwoPersons(t *testing.T) {
	e := newLabEnv(t)
	plant := e.infra("LX2", e.dA, "")
	plan := e.plan("Plan Zwei ", plant, "", false, "each", labFeat{key: "d", name: "Durchmesser", kind: "measure", lower: 9.0, upper: 11.0, gauge: true})
	a := e.person("lx2a", "lab.view", "lab.test", "gauges.view")
	b := e.person("lx2b", "lab.view", "lab.test", "gauges.view")
	e.inRepoRoot()
	o, loc := e.createOrder(a, plan, plant, "3")
	if o == "" {
		t.Fatal(loc)
	}
	fd := e.featureID(o, "d")
	g1 := e.id(`INSERT INTO gauges (name, next_due) VALUES ('MM eins ' || $1::text, CURRENT_DATE + 30) RETURNING number`, e.sfx)
	g2 := e.id(`INSERT INTO gauges (name, next_due) VALUES ('MM zwei ' || $1::text, CURRENT_DATE + 30) RETURNING number`, e.sfx)
	raw := func(piece int) (string, string, string) {
		var r, s, g string
		_ = e.pool.QueryRow(e.ctx, `SELECT raw, source, gauge_number FROM lab_values WHERE order_id = $1::uuid AND feature_id = $2::uuid AND piece = $3`, o, fd, piece).Scan(&r, &s, &g)
		return r, s, g
	}
	// Stück 1 kommt aus einem Import (Herkunft csv, Messmittel g1)
	if w := e.post(e.h.LabValuesWeb, o, "values", a, url.Values{"v_1_" + fd: {"10"}, "g_" + fd: {g1}}); locQuery(w, "fehler") != "" {
		t.Fatal(w.Header().Get("Location"))
	}
	e.exec(`UPDATE lab_values SET source = 'csv' WHERE order_id = $1::uuid AND piece = 1`, o)
	// B hatte die Seite mit dem Stand von Stück 1 = 10 offen und speichert nur Stück 2 neu; Stück 1 bleibt unverändert
	// im Formular, das Messmittel wird nicht mitgeschickt (leer)
	w := e.post(e.h.LabValuesWeb, o, "values", b, url.Values{
		"o_1_" + fd: {"10"}, "v_1_" + fd: {"10"},
		"o_2_" + fd: {""}, "v_2_" + fd: {"10,5"}, "g_" + fd: {g2}, "og_" + fd: {""},
	})
	if locQuery(w, "fehler") != "" {
		t.Fatalf("Speichern: %s", w.Header().Get("Location"))
	}
	if r, s, g := raw(1); r != "10" || s != "csv" || g != g1 {
		t.Errorf("unveränderte Zelle verändert: %q %q %q", r, s, g)
	}
	if r, s, g := raw(2); r != "10.5" || s != "manual" || g != g2 {
		t.Errorf("neue Zelle: %q %q %q", r, s, g)
	}
	// A ändert Stück 2 auf 9,5; B hat noch 10,5 gesehen und schickt 11 – abweichender Stand: nicht überschreiben
	e.post(e.h.LabValuesWeb, o, "values", a, url.Values{"o_2_" + fd: {"10,5"}, "v_2_" + fd: {"9,5"}, "g_" + fd: {g2}, "og_" + fd: {g2}})
	w = e.post(e.h.LabValuesWeb, o, "values", b, url.Values{"o_2_" + fd: {"10,5"}, "v_2_" + fd: {"11"}, "g_" + fd: {g2}, "og_" + fd: {g2}})
	if r, _, _ := raw(2); r != "9.5" {
		t.Errorf("Wert der anderen Person überschrieben: %q", r)
	}
	if loc := w.Header().Get("Location"); locQuery(w, "fehler") == "" && !strings.Contains(loc, "msg=") {
		t.Errorf("Konflikt nicht gemeldet: %s", loc)
	}
	// nichts geändert: kein Pflicht-Messmittel nötig, nichts geschrieben
	before := e.count(`SELECT COUNT(*) FROM lab_values WHERE order_id = $1::uuid AND updated_by = $2::uuid`, o, b)
	e.post(e.h.LabValuesWeb, o, "values", b, url.Values{"o_1_" + fd: {"10"}, "v_1_" + fd: {"10"}, "og_" + fd: {g1}})
	if after := e.count(`SELECT COUNT(*) FROM lab_values WHERE order_id = $1::uuid AND updated_by = $2::uuid`, o, b); after != before {
		t.Errorf("Speichern ohne Änderung schrieb: %d -> %d", before, after)
	}
}

// Mittelwert und Statistik werden bei fehlenden Werten nicht bewertet, auch nicht über die direkte Bewertung.
func TestLabFixMissingValuesNoVerdict(t *testing.T) {
	e := newLabEnv(t)
	plant := e.infra("LX3", e.dA, "")
	for _, mode := range []string{"mean", "stats"} {
		plan := e.plan("Plan Fehlt "+mode+" ", plant, "", false, mode, labFeat{key: "d", name: "Durchmesser", kind: "measure", lower: 9.0, upper: 11.0})
		u := e.person("lx3"+mode, "lab.view", "lab.test", "lab.release")
		e.inRepoRoot()
		o, loc := e.createOrder(u, plan, plant, "3")
		if o == "" {
			t.Fatal(loc)
		}
		fd := e.featureID(o, "d")
		// zwei von drei Werten, einer weit außerhalb: trotzdem keine Bewertung
		e.post(e.h.LabValuesWeb, o, "values", u, url.Values{"v_1_" + fd: {"50"}, "v_2_" + fd: {"10"}})
		w := e.post(e.h.LabEvaluateWeb, o, "evaluate", u, url.Values{})
		if locQuery(w, "fehler") == "" || e.id(`SELECT status FROM lab_orders WHERE id = $1::uuid`, o) != "in_test" {
			t.Errorf("%s: unvollständiger Auftrag bewertet (%s)", mode, w.Header().Get("Location"))
		}
	}
	// „jedes Stück“: ein Wert außerhalb genügt für n.i.O., auch wenn noch Werte fehlen
	plan := e.plan("Plan Fehlt each ", plant, "", false, "each", labFeat{key: "d", name: "Durchmesser", kind: "measure", lower: 9.0, upper: 11.0})
	u := e.person("lx3each", "lab.view", "lab.test", "lab.release")
	o, loc := e.createOrder(u, plan, plant, "3")
	if o == "" {
		t.Fatal(loc)
	}
	fd := e.featureID(o, "d")
	e.post(e.h.LabValuesWeb, o, "values", u, url.Values{"v_1_" + fd: {"50"}})
	w := e.post(e.h.LabEvaluateWeb, o, "evaluate", u, url.Values{})
	if locQuery(w, "fehler") != "" || e.id(`SELECT COALESCE(result,'') FROM lab_orders WHERE id = $1::uuid`, o) != "nok" {
		t.Errorf("each: vorzeitig n.i.O. erwartet: %s", w.Header().Get("Location"))
	}
}

// Die Spaltenzuordnung des Imports merkt sich nur, wer den Plan bearbeiten darf; die Vorschau braucht lab.view.
func TestLabFixImportRights(t *testing.T) {
	e := newLabEnv(t)
	plant := e.infra("LX4", e.dA, "")
	plan := e.plan("Plan Importrechte ", plant, "", false, "each", labFeat{key: "d", name: "Durchmesser", kind: "measure", lower: 9.0, upper: 11.0})
	u := e.person("lx4", "lab.view", "lab.test")
	e.inRepoRoot()
	o, loc := e.createOrder(u, plan, plant, "1")
	if o == "" {
		t.Fatal(loc)
	}
	fd := e.featureID(o, "d")
	apply := url.Values{"table_id": {labImports.put(time.Now(), u, o, [][]string{{"Stück", "Durchmesser"}, {"1", "10"}})}, "source": {"csv"}, "col_piece": {"0"}, "col_" + fd: {"1"}, "save_map": {"1"}}
	if w := e.post(e.h.LabImportApplyWeb, o, "import/apply", u, apply); locQuery(w, "fehler") != "" {
		t.Fatalf("Übernehmen: %s", w.Header().Get("Location"))
	}
	if e.count(`SELECT COUNT(*) FROM lab_values WHERE order_id = $1::uuid`, o) != 1 {
		t.Error("Wert nicht übernommen")
	}
	if n := e.count(`SELECT COUNT(*) FROM lab_plans WHERE id = $1::uuid AND import_map <> '{}'::jsonb`, plan); n != 0 {
		t.Error("Zuordnung ohne lab.edit am Plan gemerkt")
	}
	// ohne lab.view am Auftrag: keine Vorschau
	none := e.person("lx4n", "lab.test")
	if w := e.post(e.h.LabImportWeb, o, "import", none, url.Values{}); w.Code != http.StatusForbidden {
		t.Errorf("Vorschau ohne lab.view: %d", w.Code)
	}
}

// Löscht jemand die Anlage, bleiben Aufträge und Pläne in ihrer Abteilung (kein Sichtgewinn für alle).
func TestLabFixDepartmentSnapshot(t *testing.T) {
	e := newLabEnv(t)
	plant := e.infra("LX5", e.dA, "")
	plan := e.plan("Plan Abteilung ", plant, "", false, "each", labFeat{key: "d", name: "Durchmesser", kind: "measure", lower: 9.0, upper: 11.0})
	a := e.person("lx5a", "lab.view@"+e.dA, "lab.test@"+e.dA)
	b := e.person("lx5b", "lab.view@"+e.dB)
	e.inRepoRoot()
	o, loc := e.createOrder(a, plan, plant, "1")
	if o == "" {
		t.Fatal(loc)
	}
	// Plan festhalten wie beim Speichern im Formular
	e.exec(`UPDATE lab_plans SET dept_ids = ARRAY[$2::uuid] WHERE id = $1::uuid`, plan, e.dA)
	if e.count(`SELECT cardinality(dept_ids) FROM lab_orders WHERE id = $1::uuid`, o) != 1 {
		t.Fatal("Abteilung am Auftrag nicht festgehalten")
	}
	e.exec(`DELETE FROM infrastructure WHERE id = $1::uuid`, plant)
	for who, want := range map[string]int{a: 200, b: 403} {
		if w := e.serve("/lab/{id}", e.h.LabOrderPage, e.req("GET", "/lab/"+o, who, nil)); w.Code != want {
			t.Errorf("Detail nach dem Löschen der Anlage: %d, erwartet %d", w.Code, want)
		}
	}
	if w := e.serve("/lab", e.h.LabPage, e.req("GET", "/lab?q="+e.sfx, b, nil)); strings.Contains(w.Body.String(), "Auftrag "+e.sfx) {
		t.Error("Liste zeigt den Auftrag einer fremden Abteilung")
	}
	if w := e.serve("/lab/plans", e.h.LabPlansPage, e.req("GET", "/lab/plans?q="+e.sfx, b, nil)); strings.Contains(w.Body.String(), "Plan Abteilung") {
		t.Error("Planliste zeigt den Plan einer fremden Abteilung")
	}
}

// Messmittel nur mit Sicht (gauges.view); Netzlaufwerke legt nur fest, wer sie verwalten darf.
func TestLabFixGaugeSightAndDrive(t *testing.T) {
	e := newLabEnv(t)
	plant := e.infra("LX6", e.dA, "")
	plan := e.plan("Plan Sicht ", plant, "", false, "each", labFeat{key: "d", name: "Durchmesser", kind: "measure", lower: 9.0, upper: 11.0, gauge: true})
	u := e.person("lx6", "lab.view", "lab.test", "lab.edit")
	e.inRepoRoot()
	o, loc := e.createOrder(u, plan, plant, "1")
	if o == "" {
		t.Fatal(loc)
	}
	fd := e.featureID(o, "d")
	g := e.id(`INSERT INTO gauges (name, next_due) VALUES ('MM sicht ' || $1::text, CURRENT_DATE + 30) RETURNING number`, e.sfx)
	w := e.post(e.h.LabValuesWeb, o, "values", u, url.Values{"v_1_" + fd: {"10"}, "g_" + fd: {g}})
	if locQuery(w, "fehler") == "" {
		t.Error("Messmittel ohne gauges.view angenommen")
	}
	drive := e.id(`INSERT INTO network_drives (name, kind, source, key) VALUES ('Lab ' || $1::text, 'local', $2, 'labx' || $1::text) RETURNING id::text`, e.sfx, t.TempDir())
	form := url.Values{"name": {"Plan neu " + e.sfx}, "infrastructure_id": {plant}, "drive_id": {drive}, "f_name": {"Maß"}, "f_kind": {"measure"}}
	w = e.serve("/lab/plans", e.h.LabPlanSaveWeb, e.req("POST", "/lab/plans", u, form))
	if locQuery(w, "fehler") == "" {
		t.Errorf("Netzlaufwerk ohne Verwaltungsrecht angenommen: %s", w.Header().Get("Location"))
	}
	if e.count(`SELECT COUNT(*) FROM lab_plans WHERE name = $1`, "Plan neu "+e.sfx) != 0 {
		t.Error("Plan mit fremdem Laufwerk angelegt")
	}
}

// Prüfaufträge an Anlagen im Bau sehen nur Projektmitglieder und das Sonderrecht (wie andere Vorgänge).
func TestLabFixConstructionLock(t *testing.T) {
	e := newLabEnv(t)
	plant := e.infra("LX7", e.dA, "")
	plan := e.plan("Plan Bau ", plant, "", false, "each", labFeat{key: "d", name: "Durchmesser", kind: "measure", lower: 9.0, upper: 11.0})
	u := e.person("lx7", "lab.view", "lab.test")
	e.inRepoRoot()
	o, loc := e.createOrder(u, plan, plant, "1")
	if o == "" {
		t.Fatal(loc)
	}
	e.h.construction = &constructionCache{load: e.h.loadConstructionSnapshot}
	owner := e.person("lx7o")
	project := e.id(`INSERT INTO projects (name, created_by) VALUES ($1, $2::uuid) RETURNING id::text`, "LX7 P "+e.sfx, owner)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = $1::uuid`, plant)
		_, _ = e.pool.Exec(bg, `DELETE FROM project_members WHERE project_id = $1::uuid`, project)
		_, _ = e.pool.Exec(bg, `DELETE FROM projects WHERE id = $1::uuid`, project)
	})
	if w := e.serve("/lab/{id}", e.h.LabOrderPage, e.req("GET", "/lab/"+o, u, nil)); w.Code != 200 {
		t.Fatalf("Detail vor dem Bau: %d", w.Code)
	}
	e.exec(`UPDATE infrastructure SET construction_project_id = $2::uuid, construction_since = NOW() WHERE id = $1::uuid`, plant, project)
	e.h.construction = &constructionCache{load: e.h.loadConstructionSnapshot}
	if w := e.serve("/lab/{id}", e.h.LabOrderPage, e.req("GET", "/lab/"+o, u, nil)); w.Code != http.StatusForbidden {
		t.Errorf("Detail an Anlage im Bau: %d", w.Code)
	}
	if w := e.serve("/lab", e.h.LabPage, e.req("GET", "/lab?q="+e.sfx, u, nil)); strings.Contains(w.Body.String(), "Auftrag "+e.sfx) {
		t.Error("Liste zeigt Auftrag an Anlage im Bau")
	}
}
