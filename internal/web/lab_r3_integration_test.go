//go:build integration

// Labor (0.82.140), Korrekturrunde 3: Auftrag ohne Abteilung bleibt ohne, Messmittel mit abweichender Spalte,
// Zielordner unter der Planssperre, Tabellenkennung genau einmal.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestLabR3 ./internal/web/
package web

import (
	"net/url"
	"sync"
	"testing"
	"time"
)

// Haben weder Anlage noch Plan eine Abteilung, bleibt der Auftrag ohne Abteilung; die Abteilungen des
// Anlegers werden nie übernommen.
func TestLabR3NoDepartmentStaysEmpty(t *testing.T) {
	e := newLabEnv(t)
	plant := e.infra("LR7", "", "")
	plan := e.plan("Plan Ohne ", plant, "", false, "each", labFeat{key: "d", name: "Durchmesser", kind: "measure", lower: 9.0, upper: 11.0})
	u := e.person("lr7", "lab.view", "lab.test", "lab.edit")
	e.inRepoRoot()
	o, loc := e.createOrder(u, plan, plant, "1")
	if o == "" {
		t.Fatalf("Anlegen ohne Abteilung: %s", loc)
	}
	if n := e.count(`SELECT COALESCE(cardinality(dept_ids), 0) FROM lab_orders WHERE id = $1::uuid`, o); n != 0 {
		t.Errorf("Auftrag hat %d Abteilungen, erwartet keine", n)
	}
	dept := e.person("lr7d", "lab.view@"+e.dA, "lab.test@"+e.dA)
	if w := e.serve("/lab/{id}", e.h.LabOrderPage, e.req("GET", "/lab/"+o, dept, nil)); w.Code != 403 {
		t.Errorf("Abteilungsrecht sieht den Auftrag ohne Abteilung: %d", w.Code)
	}
	if w := e.serve("/lab/{id}", e.h.LabOrderPage, e.req("GET", "/lab/"+o, u, nil)); w.Code != 200 {
		t.Errorf("Recht überall: %d", w.Code)
	}
	// ein zweiter Lauf der Migrationsfüllung ändert nichts: „ohne Abteilung“ ist '{}', nie NULL
	if n := e.count(`SELECT COUNT(*) FROM lab_orders WHERE dept_ids IS NULL`); n != 0 {
		t.Errorf("%d Aufträge mit NULL als Abteilung", n)
	}
}

// Ein Stück mit anderem Messmittel als die angezeigte Spalte behält seines, auch wenn der Wert geändert wird.
func TestLabR3GaugeDiffersFromColumn(t *testing.T) {
	e := newLabEnv(t)
	plant := e.infra("LR8", e.dA, "")
	plan := e.plan("Plan Spalte ", plant, "", false, "each", labFeat{key: "d", name: "Durchmesser", kind: "measure", lower: 9.0, upper: 11.0, gauge: true})
	u := e.person("lr8", "lab.view", "lab.test", "gauges.view")
	e.inRepoRoot()
	o, loc := e.createOrder(u, plan, plant, "2")
	if o == "" {
		t.Fatal(loc)
	}
	fd := e.featureID(o, "d")
	g1 := e.id(`INSERT INTO gauges (name, next_due) VALUES ('MM a ' || $1::text, CURRENT_DATE + 30) RETURNING number`, e.sfx)
	g2 := e.id(`INSERT INTO gauges (name, next_due) VALUES ('MM b ' || $1::text, CURRENT_DATE + 30) RETURNING number`, e.sfx)
	g3 := e.id(`INSERT INTO gauges (name, next_due) VALUES ('MM c ' || $1::text, CURRENT_DATE + 30) RETURNING number`, e.sfx)
	gauge := func(piece int) string {
		return e.id(`SELECT gauge_number FROM lab_values WHERE order_id = $1::uuid AND feature_id = $2::uuid AND piece = $3`, o, fd, piece)
	}
	e.post(e.h.LabValuesWeb, o, "values", u, url.Values{"v_1_" + fd: {"10"}, "g_" + fd: {g1}})
	e.post(e.h.LabValuesWeb, o, "values", u, url.Values{"v_2_" + fd: {"10"}, "g_" + fd: {g2}})
	// die Spalte zeigte g2 und wird auf g3 gestellt; Stück 1 hat g1 und wird im selben Zug korrigiert: bleibt g1
	e.post(e.h.LabValuesWeb, o, "values", u, url.Values{
		"o_1_" + fd: {"10"}, "v_1_" + fd: {"10,4"},
		"o_2_" + fd: {"10"}, "v_2_" + fd: {"10"},
		"g_" + fd: {g3}, "og_" + fd: {g2}})
	if gauge(1) != g1 {
		t.Errorf("Stück 1 verlor sein Messmittel: %q statt %q", gauge(1), g1)
	}
	if gauge(2) != g3 {
		t.Errorf("Stück 2 ohne Wertänderung: %q statt %q", gauge(2), g3)
	}
}

// Laufwerk und Zielordner werden gegen den gesperrten Stand geprüft: wechselt das Laufwerk zwischen
// Lesen und Sperre, zählt der neue Stand.
func TestLabR3DriveCheckedUnderLock(t *testing.T) {
	e := newLabEnv(t)
	plant := e.infra("LR9", e.dA, "")
	plan := e.plan("Plan Sperre Ordner ", plant, "", false, "each", labFeat{key: "d", name: "Durchmesser", kind: "measure", lower: 9.0, upper: 11.0})
	u := e.person("lr9", "lab.view", "lab.edit")
	drive := e.id(`INSERT INTO network_drives (name, kind, source, key) VALUES ('Lab3 ' || $1::text, 'local', $2, 'labr3' || $1::text) RETURNING id::text`, e.sfx, t.TempDir())
	e.exec(`UPDATE lab_plans SET drive_id = $2::uuid, drive_subfolder = 'alt' WHERE id = $1::uuid`, plan, drive)
	e.inRepoRoot()
	// das Laufwerk ist schon eingetragen und unverändert: erlaubt; ein anderes Laufwerk nicht
	other := e.id(`INSERT INTO network_drives (name, kind, source, key) VALUES ('Lab3b ' || $1::text, 'local', $2, 'labr3b' || $1::text) RETURNING id::text`, e.sfx, t.TempDir())
	form := url.Values{"name": {"Plan Sperre Ordner " + e.sfx}, "infrastructure_id": {plant}, "drive_id": {other}, "drive_subfolder": {"alt"}, "f_name": {"Maß"}, "f_kind": {"measure"}}
	w := e.serve("/lab/plans/{id}/edit", e.h.LabPlanSaveWeb, e.req("POST", "/lab/plans/"+plan+"/edit", u, form))
	if locQuery(w, "fehler") == "" || e.id(`SELECT drive_id::text FROM lab_plans WHERE id = $1::uuid`, plan) != drive {
		t.Errorf("anderes Laufwerk ohne Verwaltungsrecht: %s", w.Header().Get("Location"))
	}
}

// Die Tabellenkennung wird genau einmal verbraucht: zwei gleichzeitige Übernahmen schreiben nur einmal,
// der zweite bekommt „bereits übernommen“.
func TestLabR3ImportIDSingleUse(t *testing.T) {
	e := newLabEnv(t)
	plant := e.infra("LR10", e.dA, "")
	plan := e.plan("Plan Einmal ", plant, "", false, "each", labFeat{key: "d", name: "Durchmesser", kind: "measure", lower: 9.0, upper: 11.0})
	u := e.person("lr10", "lab.view", "lab.test")
	e.inRepoRoot()
	o, loc := e.createOrder(u, plan, plant, "1")
	if o == "" {
		t.Fatal(loc)
	}
	fd := e.featureID(o, "d")
	table := [][]string{{"Stück", "Durchmesser"}, {"1", "10"}}
	id := labImports.put(time.Now(), u, o, table)
	form := url.Values{"table_id": {id}, "source": {"csv"}, "col_piece": {"0"}, "col_" + fd: {"1"}}
	var wg sync.WaitGroup
	errs := make([]string, 2)
	for i := range errs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			w := e.post(e.h.LabImportApplyWeb, o, "import/apply", u, form)
			errs[i] = locQuery(w, "fehler")
		}(i)
	}
	wg.Wait()
	ok := 0
	for _, s := range errs {
		if s == "" {
			ok++
		}
	}
	if ok != 1 {
		t.Errorf("%d erfolgreiche Übernahmen (erwartet 1): %q", ok, errs)
	}
	w := e.post(e.h.LabImportApplyWeb, o, "import/apply", u, form)
	if got := locQuery(w, "fehler"); got != "Diese Datei wurde bereits übernommen." {
		t.Errorf("dritter Versuch: %q", got)
	}
	// scheitert die Übernahme vor dem Schreiben, bleibt die Tabelle für einen neuen Versuch da
	id2 := labImports.put(time.Now(), u, o, table)
	bad := url.Values{"table_id": {id2}, "col_piece": {"0"}, "col_" + fd: {"7"}}
	if w := e.post(e.h.LabImportApplyWeb, o, "import/apply", u, bad); locQuery(w, "fehler") == "" {
		t.Error("ungültige Spalte angenommen")
	}
	good := url.Values{"table_id": {id2}, "source": {"csv"}, "col_piece": {"0"}, "col_" + fd: {"1"}}
	if w := e.post(e.h.LabImportApplyWeb, o, "import/apply", u, good); locQuery(w, "fehler") != "" {
		t.Errorf("zweiter Versuch nach Fehler: %s", w.Header().Get("Location"))
	}
}

// Ein eingetragenes Laufwerk entfernen darf nur, wer Netzlaufwerke verwalten darf.
func TestLabR3DriveRemoveNeedsRight(t *testing.T) {
	e := newLabEnv(t)
	plant := e.infra("LR11", e.dA, "")
	plan := e.plan("Plan Entfernen ", plant, "", false, "each", labFeat{key: "d", name: "Durchmesser", kind: "measure", lower: 9.0, upper: 11.0})
	u := e.person("lr11", "lab.view", "lab.edit")
	drive := e.id(`INSERT INTO network_drives (name, kind, source, key) VALUES ('Lab4 ' || $1::text, 'local', $2, 'labr4' || $1::text) RETURNING id::text`, e.sfx, t.TempDir())
	e.exec(`UPDATE lab_plans SET drive_id = $2::uuid, drive_subfolder = 'alt' WHERE id = $1::uuid`, plan, drive)
	e.inRepoRoot()
	form := url.Values{"name": {"Plan Entfernen " + e.sfx}, "infrastructure_id": {plant}, "drive_id": {""}, "drive_subfolder": {""}, "f_name": {"Maß"}, "f_kind": {"measure"}}
	w := e.serve("/lab/plans/{id}/edit", e.h.LabPlanSaveWeb, e.req("POST", "/lab/plans/"+plan+"/edit", u, form))
	if locQuery(w, "fehler") == "" || e.id(`SELECT COALESCE(drive_id::text,'') FROM lab_plans WHERE id = $1::uuid`, plan) != drive {
		t.Errorf("Laufwerk ohne Verwaltungsrecht entfernt: %s", w.Header().Get("Location"))
	}
}