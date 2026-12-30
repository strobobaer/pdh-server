//go:build integration

// Labor (0.82.140), Teil 1: Rechte je Abteilung und Aktion, fest kopierte Merkmale, Werte mit
// Dezimalkomma, Grenzen, Division durch 0, Import aus CSV und Excel, gesperrte Messmittel,
// Vier-Augen-Freigabe, PDF-Protokoll samt Kopie auf ein Laufwerk, Löschen nur mit lab.admin.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestLab ./internal/web/
package web

import (
	"bytes"
	"context"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"
)

type labEnv struct {
	*gaugeEnv
}

func newLabEnv(t *testing.T) *labEnv {
	e := &labEnv{gaugeEnv: newGaugeEnv(t)}
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM attachments WHERE ref_type = 'lab_order' AND ref_id IN (SELECT id FROM lab_orders WHERE title LIKE '%' || $1)`, e.sfx)
		_, _ = e.pool.Exec(bg, `DELETE FROM lab_orders WHERE title LIKE '%' || $1`, e.sfx)
		_, _ = e.pool.Exec(bg, `DELETE FROM lab_plans WHERE name LIKE '%' || $1`, e.sfx)
		_, _ = e.pool.Exec(bg, `DELETE FROM gauges WHERE name LIKE '%' || $1`, e.sfx)
		_, _ = e.pool.Exec(bg, `DELETE FROM network_drives WHERE name LIKE '%' || $1`, e.sfx)
	})
	return e
}

type labFeat struct {
	key, name, kind string
	lower, upper    any
	formula         string
	gauge           bool
	mode            string
}

// plan legt einen Plan mit Merkmalen direkt an.
func (e *labEnv) plan(name, infra, dept string, fourEyes bool, mode string, feats ...labFeat) string {
	e.t.Helper()
	id := e.id(`INSERT INTO lab_plans (name, infrastructure_id, department_id, four_eyes, eval_mode) VALUES ($1 || $2::text, NULLIF($3,'')::uuid, NULLIF($4,'')::uuid, $5, $6) RETURNING id::text`,
		name, e.sfx, infra, dept, fourEyes, mode)
	for i, f := range feats {
		e.exec(`INSERT INTO lab_plan_features (plan_id, position, key, name, kind, lower_limit, upper_limit, formula, gauge_required, eval_mode)
			VALUES ($1::uuid, $2, $3, $4, $5, $6, $7, $8, $9, $10)`, id, i, f.key, f.name, f.kind, f.lower, f.upper, f.formula, f.gauge, f.mode)
	}
	return id
}

func (e *labEnv) createOrder(uid, plan, infra string, pieces string) (id string, loc string) {
	e.t.Helper()
	form := url.Values{"plan_id": {plan}, "infrastructure_id": {infra}, "title": {"Auftrag " + e.sfx}, "pieces": {pieces}}
	w := e.serve("/lab", e.h.LabCreateWeb, e.req("POST", "/lab", uid, form))
	loc = w.Header().Get("Location")
	if w.Code == http.StatusSeeOther && strings.HasPrefix(loc, "/lab/") && !strings.HasPrefix(loc, "/lab/new") {
		id = strings.TrimPrefix(loc, "/lab/")
		id, _, _ = strings.Cut(id, "?")
	}
	return id, loc
}

func (e *labEnv) featureID(order, key string) string {
	return e.id(`SELECT id::text FROM lab_order_features WHERE order_id = $1::uuid AND key = $2`, order, key)
}

func locQuery(w *httptest.ResponseRecorder, key string) string {
	u, err := url.Parse(w.Header().Get("Location"))
	if err != nil {
		return ""
	}
	return u.Query().Get(key)
}

// post ruft einen POST-Handler mit /lab/{id}/<suffix> auf.
func (e *labEnv) post(fn http.HandlerFunc, id, suffix, uid string, form url.Values) *httptest.ResponseRecorder {
	return e.serve("/lab/{id}/"+suffix, fn, e.req("POST", "/lab/"+id+"/"+suffix, uid, form))
}

func TestLabRightsPerDepartment(t *testing.T) {
	e := newLabEnv(t)
	plantA := e.infra("LP-A", e.dA, "")
	plantB := e.infra("LP-B", e.dB, "")
	planA := e.plan("Plan A ", plantA, "", false, "each", labFeat{key: "d", name: "Durchmesser", kind: "measure", lower: 9.0, upper: 11.0})
	planB := e.plan("Plan B ", plantB, "", false, "each", labFeat{key: "d", name: "Durchmesser", kind: "measure", lower: 9.0, upper: 11.0})
	tester := e.person("ltest", "lab.view@"+e.dA, "lab.test@"+e.dA)
	viewer := e.person("lview", "lab.view@"+e.dA)
	nobody := e.person("lnone")
	admin := e.person("ladmin", "lab.view@"+e.dA, "lab.admin@"+e.dA)
	e.inRepoRoot()

	oA, loc := e.createOrder(tester, planA, plantA, "2")
	if oA == "" {
		t.Fatalf("Auftrag in Abteilung A nicht angelegt: %s", loc)
	}
	// Auftrag in Abteilung B: ohne Recht dort abgelehnt (Anlage B), Plan B ist für A unsichtbar
	if id, loc := e.createOrder(tester, planB, plantB, "1"); id != "" {
		t.Errorf("Auftrag in fremder Abteilung angelegt: %s", loc)
	}
	if id, _ := e.createOrder(tester, planA, plantB, "1"); id != "" {
		t.Error("Plan A an Anlage B: darf nicht gehen")
	}
	// ohne lab.test
	if w := e.serve("/lab", e.h.LabCreateWeb, e.req("POST", "/lab", viewer, url.Values{"plan_id": {planA}, "infrastructure_id": {plantA}})); w.Code != http.StatusForbidden {
		t.Errorf("Anlegen ohne lab.test: %d", w.Code)
	}
	oB := e.id(`INSERT INTO lab_orders (plan_id, plan_name, title, infrastructure_id) VALUES ($1::uuid, 'x', 'Fremd ' || $2::text, $3::uuid) RETURNING id::text`, planB, e.sfx, plantB)

	// Liste
	w := e.serve("/lab", e.h.LabPage, e.req("GET", "/lab?q="+e.sfx, viewer, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("Liste: %d %s", w.Code, w.Body.String())
	}
	if b := w.Body.String(); !strings.Contains(b, "Auftrag "+e.sfx) || strings.Contains(b, "Fremd "+e.sfx) {
		t.Errorf("Liste zeigt falsche Aufträge (A=%v B=%v)", strings.Contains(b, "Auftrag "+e.sfx), strings.Contains(b, "Fremd "+e.sfx))
	}
	if w := e.serve("/lab", e.h.LabPage, e.req("GET", "/lab", nobody, nil)); w.Code != http.StatusForbidden {
		t.Errorf("Liste ohne Recht: %d", w.Code)
	}
	for id, want := range map[string]int{oA: 200, oB: 404} {
		if w := e.serve("/lab/{id}/brief", e.h.LabBrief, e.req("GET", "/lab/"+id+"/brief", viewer, nil)); w.Code != want {
			t.Errorf("Kurzansicht %s: %d, erwartet %d", id, w.Code, want)
		}
	}
	for id, want := range map[string]int{oA: 200, oB: 403} {
		if w := e.serve("/lab/{id}", e.h.LabOrderPage, e.req("GET", "/lab/"+id, viewer, nil)); w.Code != want {
			t.Errorf("Detail %s: %d, erwartet %d", id, w.Code, want)
		}
	}
	// Strg+K
	var hrefs []string
	for _, it := range e.h.paletteLab(e.req("GET", "/", viewer, nil), "Auftrag", "de") {
		hrefs = append(hrefs, it.Href)
	}
	if got := strings.Join(hrefs, " "); !strings.Contains(got, oA) || strings.Contains(got, oB) {
		t.Errorf("Strg+K: %v", hrefs)
	}
	// Werte und Bewerten ohne lab.test bzw. lab.release
	fid := e.featureID(oA, "d")
	vals := url.Values{"v_1_" + fid: {"10"}, "v_2_" + fid: {"10"}}
	if w := e.post(e.h.LabValuesWeb, oA, "values", viewer, vals); w.Code != http.StatusForbidden {
		t.Errorf("Werte ohne lab.test: %d", w.Code)
	}
	if w := e.post(e.h.LabValuesWeb, oA, "values", tester, vals); w.Code != http.StatusSeeOther || locQuery(w, "fehler") != "" {
		t.Errorf("Werte mit lab.test: %d %s", w.Code, w.Header().Get("Location"))
	}
	if w := e.post(e.h.LabEvaluateWeb, oA, "evaluate", tester, url.Values{}); w.Code != http.StatusForbidden {
		t.Errorf("Bewerten ohne lab.release: %d", w.Code)
	}
	// Löschen: nur lab.admin, nur in der eigenen Abteilung
	if w := e.post(e.h.LabDeleteWeb, oA, "delete", tester, url.Values{}); w.Code != http.StatusForbidden {
		t.Errorf("Löschen mit lab.test: %d", w.Code)
	}
	if w := e.post(e.h.LabDeleteWeb, oB, "delete", admin, url.Values{}); w.Code != http.StatusForbidden {
		t.Errorf("Löschen in fremder Abteilung: %d", w.Code)
	}
	if w := e.post(e.h.LabDeleteWeb, oA, "delete", admin, url.Values{}); w.Code != http.StatusSeeOther {
		t.Errorf("Löschen mit lab.admin: %d", w.Code)
	}
	if n := e.count(`SELECT COUNT(*) FROM lab_orders WHERE id = $1::uuid`, oA); n != 0 {
		t.Error("Auftrag nach dem Löschen noch da")
	}
	// Plan löschen ebenso
	if w := e.serve("/lab/plans/{id}/delete", e.h.LabPlanDeleteWeb, e.req("POST", "/lab/plans/"+planA+"/delete", tester, url.Values{})); w.Code != http.StatusForbidden {
		t.Errorf("Plan löschen mit lab.test: %d", w.Code)
	}
	if w := e.serve("/lab/plans/{id}/delete", e.h.LabPlanDeleteWeb, e.req("POST", "/lab/plans/"+planA+"/delete", admin, url.Values{})); w.Code != http.StatusSeeOther {
		t.Errorf("Plan löschen mit lab.admin: %d", w.Code)
	}
	// Plan anlegen/ändern braucht lab.edit
	if w := e.serve("/lab/plans", e.h.LabPlanSaveWeb, e.req("POST", "/lab/plans", tester, url.Values{"name": {"X"}})); w.Code != http.StatusForbidden {
		t.Errorf("Plan anlegen ohne lab.edit: %d", w.Code)
	}
}

// Die Merkmale eines Auftrags sind eine feste Kopie: Änderungen am Plan wirken nur auf neue Aufträge.
func TestLabFeaturesFixedCopy(t *testing.T) {
	e := newLabEnv(t)
	plant := e.infra("LF", e.dA, "")
	plan := e.plan("Plan Kopie ", plant, "", false, "each", labFeat{key: "d", name: "Durchmesser", kind: "measure", lower: 9.0, upper: 11.0})
	u := e.person("lcopy", "lab.view", "lab.test")
	e.inRepoRoot()
	o, loc := e.createOrder(u, plan, plant, "1")
	if o == "" {
		t.Fatal(loc)
	}
	e.exec(`UPDATE lab_plan_features SET upper_limit = 12, name = 'geändert' WHERE plan_id = $1::uuid`, plan)
	e.exec(`INSERT INTO lab_plan_features (plan_id, position, key, name, kind) VALUES ($1::uuid, 5, 'neu', 'Neu', 'text')`, plan)
	var up float64
	var name string
	e.must(e.pool.QueryRow(e.ctx, `SELECT upper_limit, name FROM lab_order_features WHERE order_id = $1::uuid AND key = 'd'`, o).Scan(&up, &name))
	if up != 11 || name != "Durchmesser" {
		t.Errorf("Kopie hat sich mit dem Plan geändert: %v %q", up, name)
	}
	if n := e.count(`SELECT COUNT(*) FROM lab_order_features WHERE order_id = $1::uuid`, o); n != 1 {
		t.Errorf("Merkmale im Auftrag: %d, erwartet 1", n)
	}
	o2, _ := e.createOrder(u, plan, plant, "1")
	if n := e.count(`SELECT COUNT(*) FROM lab_order_features WHERE order_id = $1::uuid`, o2); n != 2 {
		t.Errorf("Neuer Auftrag soll die neue Fassung haben: %d Merkmale", n)
	}
	// Plan ohne Merkmale: kein Auftrag
	empty := e.plan("Plan leer ", plant, "", false, "each")
	if id, _ := e.createOrder(u, empty, plant, "1"); id != "" {
		t.Error("Auftrag ohne Merkmale angelegt")
	}
}

// Werte mit Dezimalkomma, Grenzen (gleich = in Ordnung), berechnetes Merkmal, Division durch 0.
func TestLabValuesAndCalc(t *testing.T) {
	e := newLabEnv(t)
	plant := e.infra("LV", e.dA, "")
	plan := e.plan("Plan Rechnen ", plant, "", false, "each",
		labFeat{key: "a", name: "Länge A", kind: "measure", lower: 9.0, upper: 11.0},
		labFeat{key: "b", name: "Länge B", kind: "measure"},
		labFeat{key: "q", name: "Verhältnis", kind: "calc", formula: "a / b"},
		labFeat{key: "t", name: "Hinweis", kind: "text"})
	u := e.person("lval", "lab.view", "lab.test", "lab.release")
	e.inRepoRoot()
	o, loc := e.createOrder(u, plan, plant, "3")
	if o == "" {
		t.Fatal(loc)
	}
	fa, fb, ft := e.featureID(o, "a"), e.featureID(o, "b"), e.featureID(o, "t")
	form := url.Values{
		"v_1_" + fa: {"11,0"}, "v_1_" + fb: {"2,0"}, // genau auf der Obergrenze: in Ordnung
		"v_2_" + fa: {"9"}, "v_2_" + fb: {"0"}, // Division durch 0 → Fehlertext, kein Absturz
		"v_3_" + fa: {"10,5"}, "v_3_" + fb: {"3"}, "v_3_" + ft: {"ok so"},
	}
	w := e.post(e.h.LabValuesWeb, o, "values", u, form)
	if w.Code != http.StatusSeeOther || locQuery(w, "fehler") != "" {
		t.Fatalf("Speichern: %d %s", w.Code, w.Header().Get("Location"))
	}
	var num float64
	e.must(e.pool.QueryRow(e.ctx, `SELECT num FROM lab_values WHERE order_id = $1::uuid AND piece = 1 AND feature_id = $2::uuid`, o, fa).Scan(&num))
	if num != 11 {
		t.Errorf("11,0 gelesen als %v", num)
	}
	var errText string
	e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(error,'') FROM lab_values WHERE order_id = $1::uuid AND piece = 2 AND feature_id = $2::uuid`, o, e.featureID(o, "q")).Scan(&errText))
	if !strings.Contains(strings.ToLower(errText), "division") {
		t.Errorf("Division durch 0 ohne Hinweis: %q", errText)
	}
	e.must(e.pool.QueryRow(e.ctx, `SELECT num FROM lab_values WHERE order_id = $1::uuid AND piece = 1 AND feature_id = $2::uuid`, o, e.featureID(o, "q")).Scan(&num))
	if num != 5.5 {
		t.Errorf("a/b = %v, erwartet 5,5", num)
	}
	// Seite zeigt sich ohne Fehler, auch mit Rechenfehler
	if w := e.serve("/lab/{id}", e.h.LabOrderPage, e.req("GET", "/lab/"+o+"?tab=values", u, nil)); w.Code != http.StatusOK {
		t.Errorf("Werte-Reiter: %d", w.Code)
	}
	// Eine Zahl, die keine ist: Fehlermeldung, nichts geschrieben
	w = e.post(e.h.LabValuesWeb, o, "values", u, url.Values{"v_1_" + fa: {"abc"}})
	if locQuery(w, "fehler") == "" {
		t.Error("Text statt Zahl wurde nicht abgelehnt")
	}
	// Bewerten mit Fehler im Rechenwert: Stück 2 hat einen Rechenfehler → n.i.O. oder unvollständig, nie ok
	w = e.post(e.h.LabEvaluateWeb, o, "evaluate", u, url.Values{})
	var res string
	_ = e.pool.QueryRow(e.ctx, `SELECT COALESCE(result,'') FROM lab_orders WHERE id = $1::uuid`, o).Scan(&res)
	if res == "ok" {
		t.Error("Auftrag mit Rechenfehler als i.O. bewertet")
	}
}

// Import aus CSV (Semikolon, Dezimalkomma) und Excel, falsche Spalten.
func TestLabImport(t *testing.T) {
	e := newLabEnv(t)
	plant := e.infra("LI", e.dA, "")
	plan := e.plan("Plan Import ", plant, "", false, "each",
		labFeat{key: "d", name: "Durchmesser", kind: "measure", lower: 9.0, upper: 11.0},
		labFeat{key: "h", name: "Höhe", kind: "measure", lower: 1.0, upper: 2.0})
	u := e.person("limp", "lab.view", "lab.test", "lab.edit")
	e.inRepoRoot()
	o, loc := e.createOrder(u, plan, plant, "2")
	if o == "" {
		t.Fatal(loc)
	}
	fd, fh := e.featureID(o, "d"), e.featureID(o, "h")

	upload := func(name string, data []byte) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		fw, _ := mw.CreateFormFile("file", name)
		_, _ = fw.Write(data)
		_ = mw.Close()
		r := e.req("POST", "/lab/"+o+"/import", u, nil)
		r.Body = io.NopCloser(&buf)
		r.Header.Set("Content-Type", mw.FormDataContentType())
		r.ContentLength = int64(buf.Len())
		return e.serve("/lab/{id}/import", e.h.LabImportWeb, r)
	}
	// Spalten stimmen nicht: Hinweis in der Vorschau, nichts übernommen
	w := upload("falsch.csv", []byte("Nr;Foo;Bar\n1;1;2\n"))
	if w.Code != http.StatusOK {
		t.Fatalf("Vorschau: %d %s", w.Code, w.Header().Get("Location"))
	}
	if n := e.count(`SELECT COUNT(*) FROM lab_values WHERE order_id = $1::uuid`, o); n != 0 {
		t.Errorf("Vorschau hat Werte geschrieben: %d", n)
	}
	// Richtige Spalten, Semikolon und Dezimalkomma
	w = upload("werte.csv", []byte("Stück;Durchmesser;Höhe\n1;10,5;1,5\n2;9,0;1,25\n"))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Durchmesser") {
		t.Fatalf("Vorschau CSV: %d", w.Code)
	}
	tid := regexp.MustCompile(`name="table_id" value="([0-9a-f]+)"`).FindStringSubmatch(w.Body.String())
	if tid == nil {
		t.Fatal("Kennung der Tabelle fehlt in der Vorschau")
	}
	apply := url.Values{"table_id": {tid[1]}, "source": {"csv"}, "col_piece": {"0"}, "col_" + fd: {"1"}, "col_" + fh: {"2"}, "save_map": {"1"}}
	w = e.post(e.h.LabImportApplyWeb, o, "import/apply", u, apply)
	if w.Code != http.StatusSeeOther || locQuery(w, "fehler") != "" {
		t.Fatalf("Übernehmen: %d %s", w.Code, w.Header().Get("Location"))
	}
	var num float64
	e.must(e.pool.QueryRow(e.ctx, `SELECT num FROM lab_values WHERE order_id = $1::uuid AND piece = 1 AND feature_id = $2::uuid`, o, fd).Scan(&num))
	if num != 10.5 {
		t.Errorf("10,5 gelesen als %v", num)
	}
	e.must(e.pool.QueryRow(e.ctx, `SELECT num FROM lab_values WHERE order_id = $1::uuid AND piece = 2 AND feature_id = $2::uuid`, o, fh).Scan(&num))
	if num != 1.25 {
		t.Errorf("1,25 gelesen als %v", num)
	}
	var src string
	e.must(e.pool.QueryRow(e.ctx, `SELECT source FROM lab_values WHERE order_id = $1::uuid AND piece = 1 AND feature_id = $2::uuid`, o, fd).Scan(&src))
	if src != "csv" {
		t.Errorf("Herkunft %q", src)
	}
	// Die Zuordnung ist am Plan gemerkt: zweite Datei mit denselben Spalten, andere Reihenfolge, wird erkannt
	if n := e.count(`SELECT COUNT(*) FROM lab_plans WHERE id = $1::uuid AND import_map <> '{}'::jsonb`, plan); n != 1 {
		t.Error("Spaltenzuordnung wurde nicht am Plan gemerkt")
	}
	// Excel
	x := excelize.NewFile()
	sheet := x.GetSheetName(0)
	for i, row := range [][]any{{"Stück", "Höhe", "Durchmesser"}, {1, 1.75, 10.25}, {2, 1.1, 10}} {
		cell, _ := excelize.CoordinatesToCellName(1, i+1)
		_ = x.SetSheetRow(sheet, cell, &row)
	}
	var xb bytes.Buffer
	_, _ = x.WriteTo(&xb)
	w = upload("werte.xlsx", xb.Bytes())
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Höhe") {
		t.Fatalf("Vorschau Excel: %d", w.Code)
	}
	tid = regexp.MustCompile(`name="table_id" value="([0-9a-f]+)"`).FindStringSubmatch(w.Body.String())
	if tid == nil {
		t.Fatal("Kennung der Excel-Tabelle fehlt")
	}
	apply = url.Values{"table_id": {tid[1]}, "source": {"excel"}, "col_piece": {"0"}, "col_" + fd: {"2"}, "col_" + fh: {"1"}}
	if w = e.post(e.h.LabImportApplyWeb, o, "import/apply", u, apply); locQuery(w, "fehler") != "" {
		t.Fatalf("Excel übernehmen: %s", w.Header().Get("Location"))
	}
	e.must(e.pool.QueryRow(e.ctx, `SELECT num FROM lab_values WHERE order_id = $1::uuid AND piece = 1 AND feature_id = $2::uuid`, o, fd).Scan(&num))
	if num != 10.25 {
		t.Errorf("Excel: %v", num)
	}
	// falsche Datei und ungültige Spaltennummer
	if w = upload("x.pdf", []byte("%PDF")); w.Code == http.StatusOK {
		t.Error("PDF als Import angenommen")
	}
	apply["col_"+fd] = []string{"x"}
	if w = e.post(e.h.LabImportApplyWeb, o, "import/apply", u, apply); locQuery(w, "fehler") == "" {
		t.Error("ungültige Spalte angenommen")
	}
}

// Ein gesperrtes Messmittel wird abgelehnt, ein freigegebenes angenommen; fehlendes bei Pflicht ebenso.
func TestLabBlockedGauge(t *testing.T) {
	e := newLabEnv(t)
	plant := e.infra("LG", e.dA, "")
	plan := e.plan("Plan Messmittel ", plant, "", false, "each", labFeat{key: "d", name: "Durchmesser", kind: "measure", lower: 9.0, upper: 11.0, gauge: true})
	u := e.person("lgauge", "lab.view", "lab.test", "gauges.view")
	e.inRepoRoot()
	o, loc := e.createOrder(u, plan, plant, "1")
	if o == "" {
		t.Fatal(loc)
	}
	fd := e.featureID(o, "d")
	good := e.id(`INSERT INTO gauges (name, next_due) VALUES ('MM gut ' || $1::text, CURRENT_DATE + 30) RETURNING number`, e.sfx)
	bad := e.id(`INSERT INTO gauges (name, next_due) VALUES ('MM alt ' || $1::text, CURRENT_DATE - 3) RETURNING number`, e.sfx)
	if w := e.post(e.h.LabValuesWeb, o, "values", u, url.Values{"v_1_" + fd: {"10"}}); locQuery(w, "fehler") == "" {
		t.Error("Pflicht-Messmittel fehlt, wurde aber angenommen")
	}
	w := e.post(e.h.LabValuesWeb, o, "values", u, url.Values{"v_1_" + fd: {"10"}, "g_" + fd: {bad}})
	if f := locQuery(w, "fehler"); f == "" || !strings.Contains(f, "gesperrt") {
		t.Errorf("gesperrtes Messmittel: %q", f)
	}
	if n := e.count(`SELECT COUNT(*) FROM lab_values WHERE order_id = $1::uuid`, o); n != 0 {
		t.Errorf("trotz Ablehnung geschrieben: %d", n)
	}
	w = e.post(e.h.LabValuesWeb, o, "values", u, url.Values{"v_1_" + fd: {"10"}, "g_" + fd: {good}})
	if f := locQuery(w, "fehler"); f != "" {
		t.Fatalf("gültiges Messmittel abgelehnt: %s", f)
	}
	if n := e.count(`SELECT COUNT(*) FROM lab_values WHERE order_id = $1::uuid AND gauge_number = $2`, o, good); n != 1 {
		t.Error("Messmittel nicht festgehalten")
	}
	w = e.post(e.h.LabValuesWeb, o, "values", u, url.Values{"v_1_" + fd: {"10"}, "g_" + fd: {"MM-99999999"}})
	if locQuery(w, "fehler") == "" {
		t.Error("unbekanntes Messmittel angenommen")
	}
}

// Vier-Augen-Freigabe und das Protokoll samt Kopie auf ein Laufwerk.
func TestLabFourEyesAndProtocol(t *testing.T) {
	e := newLabEnv(t)
	plant := e.infra("L4", e.dA, "")
	plan := e.plan("Plan Vier-Augen ", plant, "", true, "mean",
		labFeat{key: "d", name: "Durchmesser", kind: "measure", lower: 9.0, upper: 11.0})
	dir := t.TempDir()
	drive := e.id(`INSERT INTO network_drives (name, kind, source, key) VALUES ('Lab ' || $1::text, 'local', $2, 'lab' || $1::text) RETURNING id::text`, e.sfx, dir)
	e.exec(`UPDATE lab_plans SET drive_id = $2::uuid, drive_subfolder = 'Pruefung/2026' WHERE id = $1::uuid`, plan, drive)
	tester := e.person("l4t", "lab.view", "lab.test")
	r1 := e.person("l4r1", "lab.view", "lab.test", "lab.release")
	r2 := e.person("l4r2", "lab.view", "lab.release")
	e.inRepoRoot()
	o, loc := e.createOrder(tester, plan, plant, "3")
	if o == "" {
		t.Fatal(loc)
	}
	t.Cleanup(func() { _ = os.RemoveAll(filepath.Join("uploads", "lab_order", o)) })
	fd := e.featureID(o, "d")
	status := func() string { return e.id(`SELECT status FROM lab_orders WHERE id = $1::uuid`, o) }
	rev := func() string { // Fassung des Vorschlags, wie sie das Formular mitschickt
		return e.id(`SELECT COALESCE((extract(epoch FROM date_trunc('microseconds', proposed_at)) * 1000000)::bigint::text, '') FROM lab_orders WHERE id = $1::uuid`, o)
	}

	// unvollständig: nicht vorschlagen
	if w := e.post(e.h.LabProposeWeb, o, "propose", tester, url.Values{}); locQuery(w, "fehler") == "" || status() != "in_test" {
		t.Error("Vorschlag mit fehlenden Werten angenommen")
	}
	e.post(e.h.LabValuesWeb, o, "values", tester, url.Values{"v_1_" + fd: {"10"}, "v_2_" + fd: {"10,2"}, "v_3_" + fd: {"9,8"}})
	// direktes Bewerten ist bei Vier-Augen nicht erlaubt
	if w := e.post(e.h.LabEvaluateWeb, o, "evaluate", r1, url.Values{}); locQuery(w, "fehler") == "" || status() != "in_test" {
		t.Error("Direktes Bewerten trotz Vier-Augen")
	}
	if w := e.post(e.h.LabProposeWeb, o, "propose", r1, url.Values{}); locQuery(w, "fehler") != "" || status() != "review" {
		t.Fatalf("Vorschlag: %s, Status %s", w.Header().Get("Location"), status())
	}
	// dieselbe Person darf nicht freigeben
	if w := e.post(e.h.LabApproveWeb, o, "approve", r1, url.Values{"rev": {rev()}}); locQuery(w, "fehler") == "" || status() != "review" {
		t.Error("Dieselbe Person konnte freigeben")
	}
	if w := e.post(e.h.LabRejectWeb, o, "reject", r1, url.Values{"reason": {"selbst"}, "rev": {rev()}}); locQuery(w, "fehler") == "" || status() != "review" {
		t.Error("Dieselbe Person konnte zurückweisen")
	}
	// Zurückweisen braucht einen Grund
	if w := e.post(e.h.LabRejectWeb, o, "reject", r2, url.Values{"rev": {rev()}}); locQuery(w, "fehler") == "" || status() != "review" {
		t.Error("Zurückweisen ohne Grund angenommen")
	}
	if w := e.post(e.h.LabRejectWeb, o, "reject", r2, url.Values{"reason": {"Messung wiederholen"}, "rev": {rev()}}); locQuery(w, "fehler") != "" || status() != "in_test" {
		t.Fatalf("Zurückweisen: %s %s", w.Header().Get("Location"), status())
	}
	if e.id(`SELECT reject_reason FROM lab_orders WHERE id = $1::uuid`, o) != "Messung wiederholen" {
		t.Error("Grund nicht gespeichert")
	}
	// Protokoll erst nach der Freigabe
	if w := e.post(e.h.LabProtocolWeb, o, "protocol", r2, url.Values{"job": {newPrintJob()}}); locQuery(w, "fehler") == "" {
		t.Error("Protokoll vor der Bewertung erzeugt")
	}
	e.post(e.h.LabProposeWeb, o, "propose", r1, url.Values{})
	if w := e.post(e.h.LabApproveWeb, o, "approve", r2, url.Values{"rev": {rev()}}); locQuery(w, "fehler") != "" || status() != "done" {
		t.Fatalf("Freigabe: %s %s", w.Header().Get("Location"), status())
	}
	if e.id(`SELECT result FROM lab_orders WHERE id = $1::uuid`, o) != "ok" {
		t.Error("Mittelwert 10,0 muss i.O. sein")
	}
	// Werte sind nach der Freigabe gesperrt
	if w := e.post(e.h.LabValuesWeb, o, "values", tester, url.Values{"v_1_" + fd: {"5"}}); locQuery(w, "fehler") == "" {
		t.Error("Werte nach der Freigabe geändert")
	}
	// Protokoll
	if w := e.post(e.h.LabProtocolWeb, o, "protocol", tester, url.Values{}); w.Code != http.StatusForbidden {
		t.Errorf("Protokoll ohne lab.release: %d", w.Code)
	}
	// Die Vorschau legt nichts ab, ohne Kennung führt der Weg dorthin
	// Die Auswertung nimmt nur im neuen Rahmen die ganze Breite; die Seite des klassischen Rahmens bleibt, wie sie war
	for _, frame := range []string{"classic", "new"} {
		e.exec(`UPDATE users SET ui_frame = $2 WHERE id = $1::uuid`, r2, frame)
		e.warm()
		s := e.serve("/lab/{id}", e.h.LabOrderPage, e.req("GET", "/lab/"+o, r2, nil)).Body.String()
		if !strings.Contains(s, `id="bewertung"`) || strings.Contains(s, `id="bewertung" style=`) != (frame == "new") {
			t.Errorf("Karte „Bewertung“ im Rahmen %s", frame)
		}
	}
	pre := e.serve("/lab/{id}/protocol", e.h.printPreview(e.h.LabProtocolPreview), e.req("GET", "/lab/"+o+"/protocol", r2, nil))
	if pre.Code != http.StatusOK || !strings.HasPrefix(pre.Body.String(), "%PDF") {
		t.Fatalf("Vorschau: %d %.200s", pre.Code, pre.Body)
	}
	if c := e.serve("/lab/{id}/protocol", e.h.printPreview(e.h.LabProtocolPreview), e.req("GET", "/lab/"+o+"/protocol", tester, nil)).Code; c != http.StatusForbidden {
		t.Errorf("Vorschau ohne lab.release: %d", c)
	}
	if w := e.post(e.h.LabProtocolWeb, o, "protocol", r2, url.Values{}); w.Header().Get("Location") != "/lab/"+o+"/protocol" {
		t.Errorf("ohne Kennung: %d %s", w.Code, w.Header().Get("Location"))
	}
	if n := e.count(`SELECT COUNT(*) FROM attachments WHERE ref_type = 'lab_order' AND ref_id = $1::uuid`, o); n != 0 {
		t.Errorf("Vorschau hat %d Protokolle abgelegt", n)
	}
	if pages, marked := stMarkPages(t, pre.Body.Bytes(), printDraftMark); pages == 0 || marked != pages {
		t.Errorf("Vorschau: %d von %d Seiten mit „Entwurf“", marked, pages)
	}
	// gezeigter Stand gilt nicht mehr: nichts ablegen, die Kennung bleibt brauchbar
	job := url.Values{"job": {newPrintJob()}, "stand": {"alt"}}
	if w := e.post(e.h.LabProtocolWeb, o, "protocol", r2, job); locQuery(w, "fehler") != msgDepositStale {
		t.Errorf("veralteter Stand: %s", w.Header().Get("Location"))
	}
	run := &printRun{}
	e.serve("/lab/{id}/protocol", func(w http.ResponseWriter, r *http.Request) { e.h.LabProtocolPreview(w, withPrintRun(r, run)) }, e.req("GET", "/lab/"+o+"/protocol", r2, nil))
	if run.deposit == nil || run.deposit.Stand == "" {
		t.Fatal("Vorschau ohne Stand zum Ablegen")
	}
	stored := func() int {
		return e.count(`SELECT COUNT(*) FROM attachments WHERE ref_type = 'lab_order' AND ref_id = $1::uuid`, o)
	}
	if n := stored(); n != 0 {
		t.Errorf("veralteter Stand hat %d Protokolle abgelegt", n)
	}
	// Ein Versuch, der gerade läuft, ist nicht „abgelegt“ …
	hang := url.Values{"job": {newPrintJob()}, "stand": {run.deposit.Stand}}
	target := printTarget(e.req("POST", "/lab/"+o+"/protocol", r2, hang), "ablage")
	e.exec(`INSERT INTO request_once (token, user_id, path) VALUES ($1::uuid, $2::uuid, $3)`, hang.Get("job"), r2, printJobPrefix+printStateRun+":"+target)
	if w := e.post(e.h.LabProtocolWeb, o, "protocol", r2, hang); locQuery(w, "fehler") != msgDepositRunning || stored() != 0 {
		t.Errorf("laufende Ablage: %s, %d abgelegt", w.Header().Get("Location"), stored())
	}
	if w := e.post(e.h.LabProtocolWeb, o, "protocol", r1, hang); locQuery(w, "fehler") != msgPrintForeign {
		t.Errorf("fremde Kennung: %s", w.Header().Get("Location"))
	}
	// … und einer, an dem niemand mehr arbeitet, wird beim nächsten Versuch abgelegt
	e.exec(`UPDATE request_once SET created_at = NOW() - INTERVAL '10 minutes' WHERE token = $1::uuid`, hang.Get("job"))
	job = hang
	w := e.post(e.h.LabProtocolWeb, o, "protocol", r2, job)
	if w := e.post(e.h.LabProtocolWeb, o, "protocol", r2, job); locQuery(w, "fehler") != "" { // Doppelklick: siehe Anzahl unten
		t.Errorf("Wiederholung: %s", w.Header().Get("Location"))
	}
	if w.Code != http.StatusSeeOther || locQuery(w, "fehler") != "" {
		t.Fatalf("Protokoll: %d %s", w.Code, w.Header().Get("Location"))
	}
	var fp string
	e.must(e.pool.QueryRow(e.ctx, `SELECT filepath FROM attachments WHERE ref_type = 'lab_order' AND ref_id = $1::uuid`, o).Scan(&fp))
	data, err := os.ReadFile(filepath.Join("uploads", filepath.FromSlash(fp)))
	if err != nil || !bytes.HasPrefix(data, []byte("%PDF")) {
		t.Fatalf("Protokoll-PDF fehlt oder ist keins: %v", err)
	}
	copied, _ := filepath.Glob(filepath.Join(dir, "Pruefung", "2026", "*.pdf"))
	if len(copied) != 1 {
		t.Fatalf("Kopie auf dem Laufwerk: %v", copied)
	}
	if !strings.Contains(filepath.Base(copied[0]), "Pr") || !strings.HasPrefix(e.id(`SELECT filename FROM attachments WHERE ref_type = 'lab_order' AND ref_id = $1::uuid`, o), "Prüfprotokoll ") {
		t.Error("Dateiname ohne „Prüfprotokoll“")
	}
	// Zurück-Taste: neue Kennung, gleicher Stand → Hinweis statt zweiter Datei, die Vorschau bietet das Ablegen nicht mehr an
	if w := e.post(e.h.LabProtocolWeb, o, "protocol", r2, url.Values{"job": {newPrintJob()}, "stand": {run.deposit.Stand}}); locQuery(w, "msg") != msgLabProtocolSame || stored() != 1 {
		t.Errorf("zweite Ablage: %s, %d abgelegt", w.Header().Get("Location"), stored())
	}
	run = &printRun{}
	e.serve("/lab/{id}/protocol", func(w http.ResponseWriter, r *http.Request) { e.h.LabProtocolPreview(w, withPrintRun(r, run)) }, e.req("GET", "/lab/"+o+"/protocol", r2, nil))
	if run.deposit != nil || run.note != msgLabProtocolKept {
		t.Errorf("Vorschau nach dem Ablegen: %+v %q", run.deposit, run.note)
	}
	// Protokoll von früher ohne Stand im Pfad: erst nach dem Häkchen noch einmal ablegen
	_, err = e.pool.Exec(e.ctx, `UPDATE attachments SET filepath = regexp_replace(filepath, '-[0-9a-f]{32}-', '-') WHERE ref_type = 'lab_order' AND ref_id = $1::uuid`, o)
	e.must(err)
	run = &printRun{}
	e.serve("/lab/{id}/protocol", func(w http.ResponseWriter, r *http.Request) { e.h.LabProtocolPreview(w, withPrintRun(r, run)) }, e.req("GET", "/lab/"+o+"/protocol", r2, nil))
	if run.deposit == nil || run.deposit.Confirm == "" || run.note != msgLabProtocolOld {
		t.Fatalf("Vorschau bei altem Protokoll: %+v %q", run.deposit, run.note)
	}
	old := url.Values{"job": {newPrintJob()}, "stand": {run.deposit.Stand}}
	if w := e.post(e.h.LabProtocolWeb, o, "protocol", r2, old); locQuery(w, "fehler") != msgLabProtocolOld || stored() != 1 {
		t.Errorf("ohne Häkchen: %s, %d abgelegt", w.Header().Get("Location"), stored())
	}
	old.Set(depositAgain, "1")
	if w := e.post(e.h.LabProtocolWeb, o, "protocol", r2, old); locQuery(w, "fehler") != "" || stored() != 2 {
		t.Errorf("mit Häkchen: %s, %d abgelegt", w.Header().Get("Location"), stored())
	}
	_, err = e.pool.Exec(e.ctx, `DELETE FROM attachments WHERE ref_type = 'lab_order' AND ref_id = $1::uuid AND filepath ~ '-[0-9a-f]{32}-'`, o)
	e.must(err)
	_, err = e.pool.Exec(e.ctx, `UPDATE attachments SET filepath = $2 WHERE ref_type = 'lab_order' AND ref_id = $1::uuid`, o, fp)
	e.must(err)
	// Datei nur mit Sicht
	aid := e.id(`SELECT id::text FROM attachments WHERE ref_type = 'lab_order' AND ref_id = $1::uuid`, o)
	rr := e.serve("/lab/{id}/files/{aid}", e.h.LabFileWeb, e.req("GET", "/lab/"+o+"/files/"+aid, r2, nil))
	if rr.Code != http.StatusOK {
		t.Errorf("Protokoll abrufen: %d", rr.Code)
	}
	// Wieder öffnen: Protokolle bleiben
	if w := e.post(e.h.LabReopenWeb, o, "reopen", r2, url.Values{}); locQuery(w, "fehler") != "" || status() != "in_test" {
		t.Errorf("Wieder öffnen: %s %s", w.Header().Get("Location"), status())
	}
	if n := e.count(`SELECT COUNT(*) FROM attachments WHERE ref_type = 'lab_order' AND ref_id = $1::uuid`, o); n != 1 {
		t.Errorf("Protokolle nach dem Öffnen: %d", n)
	}
}

// Rechte aus der Migration: admin alles, manager alles außer lab.admin, andere nur ansehen und beantragen.
func TestLabMigrationRights(t *testing.T) {
	e := newLabEnv(t)
	has := func(role, perm string) bool {
		return e.count(`SELECT COUNT(*) FROM role_permissions rp JOIN permissions p ON p.id = rp.permission_id JOIN roles r ON r.id = rp.role_id WHERE r.key = $1 AND p.key = $2`, role, perm) > 0
	}
	for _, p := range []string{"lab.view", "lab.request", "lab.test", "lab.release", "lab.edit", "lab.admin"} {
		if !has("admin", p) {
			t.Errorf("admin ohne %s", p)
		}
		// Entscheidung des Anwenders 09.12.2026: andere Rollen nur ansehen und beantragen.
		want := p == "lab.view" || p == "lab.request"
		if has("manager", p) != want {
			t.Errorf("manager und %s: erwartet %v", p, want)
		}
	}
	for _, r := range []string{"terminal", "bildschirmschoner"} {
		if has(r, "lab.view") || has(r, "lab.request") {
			t.Errorf("%s soll das Labor nicht automatisch haben", r)
		}
	}
	if has("viewer", "lab.view") {
		t.Error("viewer soll das Labor nicht automatisch sehen")
	}
}

// Alle Seiten des Bereichs rendern ohne Fehler (beide Rahmen-Daten stecken in BaseData).
func TestLabPagesRender(t *testing.T) {
	e := newLabEnv(t)
	plant := e.infra("LR", e.dA, "")
	plan := e.plan("Plan Seiten ", plant, "", true, "stats", labFeat{key: "d", name: "Durchmesser", kind: "measure", lower: 9.0, upper: 11.0, gauge: true})
	u := e.person("lrender", "lab.view", "lab.test", "lab.release", "lab.edit", "lab.admin")
	e.inRepoRoot()
	o, loc := e.createOrder(u, plan, plant, "2")
	if o == "" {
		t.Fatal(loc)
	}
	get := func(pattern string, fn http.HandlerFunc, path string) {
		t.Helper()
		if w := e.serve(pattern, fn, e.req("GET", path, u, nil)); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "</html>") {
			t.Errorf("%s: %d", path, w.Code)
		}
	}
	get("/lab/plans", e.h.LabPlansPage, "/lab/plans")
	get("/lab/plans/new", e.h.LabPlanPage, "/lab/plans/new")
	get("/lab/plans/{id}", e.h.LabPlanPage, "/lab/plans/"+plan)
	get("/lab/new", e.h.LabNewPage, "/lab/new?plan="+plan)
	for _, tab := range []string{"", "values", "import", "protocol", "history"} {
		get("/lab/{id}", e.h.LabOrderPage, "/lab/"+o+"?tab="+tab)
	}
	get("/lab", e.h.LabPage, "/lab?sel="+o)
}
