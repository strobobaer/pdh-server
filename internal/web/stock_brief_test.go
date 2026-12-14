package web

import (
	"bytes"
	"encoding/csv"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

// Kurzansicht einer Zeile der Ersatzteilliste, Export und Anbindung (Baum und Detail – Paket 2
// Material, B7, stock_brief.go, parts.go, stock_frame.go).

// Gleiches Markup wie die Kurzansicht der Vorgänge: pdh-tree.js tauscht „Ersatzteil“ und
// „Reiter“ im Menüband, die Kurzansicht selbst hat keine Knöpfe; fremde Orte ohne Pfad.
func TestPartBriefTemplate(t *testing.T) {
	tmpl := loadTestTemplates(t)
	groups := stockBriefGroups(srBase("parts", stockSel{OpenID: srPart}, true, 0))
	d := partBriefData{ID: srPart, Name: "Kugellager", Number: "4711", Unit: "Stk", StatusLabel: "Niedrig", StatusClass: "b-amber",
		Stock: "6", Min: "8", Crit: "2", Reserved: "4", Supplier: "ACME <GmbH>", Lang: "de",
		Locs: []PartStockRow{{NodeID: "n1", Path: "Halle 1 › Regal A", Qty: "4", Reserved: "4"},
			{NodeID: "n2", Path: "Lagerort einer anderen Abteilung", Qty: "2"}},
		Moves:  []PartMovementRow{{Date: "01.12.2026 08:00", TypeLabel: "Abgang", Qty: "2", Path: "Halle 1 › Regal A", User: "Tim Technik"}},
		Groups: groups}
	var buf bytes.Buffer
	if err := bindLang(tmpl, "de").ExecuteTemplate(&buf, "stock-brief", d); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{`class="wa-brief" data-wa-brief-for="` + srPart + `"`, "Niedrig", "Mindestbestand", "Kritischer Bestand",
		"Halle 1 › Regal A", "Lagerort einer anderen Abteilung", "Letzte Bewegungen", "Tim Technik", "ACME &lt;GmbH&gt;",
		`<template class="wa-brief-ribbon"><div class="ribbon-group" role="group" aria-label="Ersatzteil">`,
		`aria-label="Reiter"`} {
		if !strings.Contains(out, want) {
			t.Errorf("ohne %q:\n%s", want, out)
		}
	}
	cut := strings.Index(out, `<template class="wa-brief-ribbon">`)
	if cut < 0 {
		t.Fatal("Band-Vorlage fehlt")
	}
	if body := out[:cut]; strings.Contains(body, "<button") || strings.Contains(body, `class="btn`) {
		t.Errorf("Knöpfe in der Kurzansicht:\n%s", body)
	}
	// genau die beiden Gruppen, mit dem Teil als Ziel
	if len(groups) != 2 || groups[0].Label != "Ersatzteil" || groups[1].Label != "Reiter" {
		t.Fatalf("Gruppen: %+v", groups)
	}
	if it, ok := wrItemByKey(groups[0].Items, "part-open"); !ok || it.Href != "/inventory/"+srPart || it.Why != "" {
		t.Errorf("Öffnen: %+v", it)
	}
}

// Ohne Lager-Recht oder ohne Sicht auf das Teil: 404 wie eine unbekannte Kennung.
func TestPartBriefNeedsSight(t *testing.T) {
	for name, h := range map[string]*Handler{
		"ohne Recht": {hasPermHook: func(*http.Request, string) bool { return false }},
		"Recht, aber ohne Rechtedienst (Sicht nicht prüfbar)": {hasPermHook: func(*http.Request, string) bool { return true }},
	} {
		rt := chi.NewRouter()
		rt.Get("/inventory/{id}/brief", h.PartBrief)
		for _, id := range []string{srPart, "kein-uuid"} {
			rec := httptest.NewRecorder()
			rt.ServeHTTP(rec, withTestUser(httptest.NewRequest("GET", "/inventory/"+id+"/brief", nil)))
			if rec.Code != http.StatusNotFound {
				t.Errorf("%s, %s: HTTP %d, erwartet 404", name, id, rec.Code)
			}
		}
	}
}

// Export der Ersatzteilliste: Spalten laut Plan, Lagerorte als sichtbare Pfade, Formelschutz.
func TestInventoryExportCSV(t *testing.T) {
	rows := []PartListRow{
		{ID: "p1", PartNumber: "4711", Name: "Kugellager", Category: "Lager", ManufacturerName: "SKF", Supplier: "ACME",
			Stock: "6,5", MinQty: "2", Unit: "Stk", StatusLabel: "OK", LastCounted: "03.12.2026 (INV-2026-0007)"},
		{ID: "p2", PartNumber: "0815", Name: "=HYPERLINK(1)", Unit: "Stk", Stock: "0", MinQty: "5", StatusLabel: "Leer"},
	}
	rec := httptest.NewRecorder()
	writeListCSV(rec, "ersatzteile.csv", inventoryCSVHead,
		inventoryCSVRecords(rows, map[string][]string{"p1": {"Halle 1 › Regal A", "Halle 2"}}))
	body := strings.TrimPrefix(rec.Body.String(), "\xEF\xBB\xBF")
	cr := csv.NewReader(strings.NewReader(body))
	cr.Comma = ';'
	recs, err := cr.ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	want := "Teilenummer,Name,Kategorie,Hersteller,Hauptlieferant,Bestand,Mindestbestand,Einheit,Status,Lagerorte,Zuletzt gezählt"
	if len(recs) != 3 || strings.Join(recs[0], ",") != want {
		t.Fatalf("Kopf/Zeilen: %v", recs)
	}
	if got := strings.Join(recs[1], "|"); got != "4711|Kugellager|Lager|SKF|ACME|6,5|2|Stk|OK|Halle 1 › Regal A; Halle 2|03.12.2026 (INV-2026-0007)" {
		t.Errorf("Zeile 1: %s", got)
	}
	if recs[2][1] == "=HYPERLINK(1)" || recs[2][9] != "" {
		t.Errorf("Zeile 2 (Formelschutz, ohne Ort): %v", recs[2])
	}
	if rec.Header().Get("Content-Disposition") == "" || !strings.Contains(rec.Header().Get("Content-Type"), "text/csv") {
		t.Errorf("Kopfzeilen: %v", rec.Header())
	}
}

// attachStockTree baut das Menüband neu: vorher (baseData ohne Stock) ohne Lager-Gruppen,
// danach mit; die Gruppe „Reiter“ steht auf der Liste auch ohne aufgeklappte Zeile (grau).
func TestAttachStockTreeRebuildsRibbon(t *testing.T) {
	h := &Handler{hasPermHook: func(*http.Request, string) bool { return true }}
	groupsOf := func(b *BaseData) []string {
		var out []string
		for _, tab := range b.Ribbon {
			if tab.Page {
				for _, g := range tab.Groups {
					out = append(out, g.Label)
				}
			}
		}
		return out
	}
	for _, c := range []struct {
		page string
		sel  stockSel
		want string
	}{
		{"parts", stockSel{}, "Ersatzteil,Reiter"},
		{"part", stockSel{PartID: srPart}, "Ersatzteil,Reiter"},
		{"storage", stockSel{}, "Lagerort"},
		{"storage-node", stockSel{NodeID: srNode}, "Reiter,Lagerort"},
	} {
		req := withTestUser(httptest.NewRequest("GET", "/inventory?embed=1", nil))
		b := &BaseData{Lang: "de", Page: "inventory", NewFrame: true, navCan: func(string) bool { return true }, reqQuery: url.Values{}}
		b.Ribbon = ribbonFor(b)
		before := strings.Join(groupsOf(b), ",")
		if strings.Contains(before, "Ersatzteil") || strings.Contains(before, "Lagerort") {
			t.Fatalf("%s: Lager-Gruppen schon vor der Anbindung: %s", c.page, before)
		}
		h.attachStockTree(req, b, c.page, c.sel, nil)
		after := strings.Join(groupsOf(b), ",")
		for _, g := range strings.Split(c.want, ",") {
			if !strings.Contains(after, g) {
				t.Errorf("%s: Gruppe %s fehlt nach der Anbindung: %s", c.page, g, after)
			}
		}
	}
	// Liste ohne Auswahl: Reiter grau mit Grund
	a := pageActions(srBase("parts", stockSel{}, true, 0))
	tabs := wrGroupItems(a, "Reiter")
	if len(tabs) == 0 {
		t.Fatal("Reiter fehlen ohne Auswahl")
	}
	for _, it := range tabs {
		if it.Why == "" || it.Href != "" {
			t.Errorf("Reiter ohne Auswahl nicht grau: %+v", it)
		}
	}
}

// „Unterort anlegen“ am Platz: grau mit Grund, auch mit allen Rechten.
func TestStockActsPlatzNoChild(t *testing.T) {
	all := func(string) bool { return true }
	in := stockActInput{Page: "storage-node", Sel: stockSel{NodeID: srNode}, Lang: "de", Can: all, Anywhere: all, CanNode: all, BookOK: true}
	if a := buildStockActs(in); !a.NodeAdd.OK {
		t.Fatalf("Regal: Unterort anlegen nicht erlaubt: %+v", a.NodeAdd)
	}
	in.NodeType = "platz"
	if a := buildStockActs(in); a.NodeAdd.OK || a.NodeAdd.Why != "Ein Platz hat keine Unterorte." || !a.NodeEdit.OK {
		t.Errorf("Platz: %+v / %+v", a.NodeAdd, a.NodeEdit)
	}
}

// Neuer oberster Lagerort ohne wählbare Abteilung (inventory.create nur dort, wo nichts wählbar
// ist): Taste „Lagerort“ grau mit Grund (Ruling B7).
func TestStockActsNoRootDept(t *testing.T) {
	all := func(string) bool { return true }
	in := stockActInput{Page: "storage", Lang: "de", Can: all, Anywhere: all, CanNode: all, BookOK: true}
	if a := buildStockActs(in); !a.NewNode.OK {
		t.Fatalf("mit Abteilung: %+v", a.NewNode)
	}
	in.NoRootDept = true
	a := buildStockActs(in)
	if a.NewNode.OK || a.NewNode.Why != "Dafür fehlt das Recht ‚inventory.create‘ in einer Abteilung." || !a.NewPart.OK {
		t.Errorf("ohne wählbare Abteilung: %+v / Teil %+v", a.NewNode, a.NewPart)
	}
}

// Auswahl „Liegt in“: ohne den Ort selbst und alles darunter.
func TestWithoutStorageSubtree(t *testing.T) {
	tree := []StorageNodeView{{ID: "l1", Name: "L", Type: "lagerort", Children: []StorageNodeView{
		{ID: "r1", Name: "R", Type: "regal", Children: []StorageNodeView{{ID: "f1", Name: "F", Type: "fach"}}},
		{ID: "r2", Name: "R2", Type: "regal"}}}}
	var ids []string
	for _, t := range storageTargets(withoutStorageSubtree(tree, "r1")) {
		ids = append(ids, t.ID)
	}
	if strings.Join(ids, ",") != "l1,r2" {
		t.Errorf("Ziele: %v", ids)
	}
	if n := findStorageNodeView(tree, "f1"); n == nil || n.Name != "F" {
		t.Errorf("findStorageNodeView: %+v", n)
	}
	if findStorageNodeView(tree, "x") != nil {
		t.Error("unbekannter Ort gefunden")
	}
}
