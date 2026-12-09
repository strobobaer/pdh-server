package web

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// Wächter „klassisch unverändert“ (Baum und Detail, Paket 2 Material): Der Inhalt
// der Lagerseiten im klassischen Rahmen (NewFrame=false, Stock=nil) bleibt Byte für
// Byte gleich, auch wenn die Vorlagen für den neuen Rahmen eigene Zweige bekommen.
// Festgehalten in testdata/classic_stock_<vorlage>.golden, neu schreiben nur bewusst
// mit PDH_GOLDEN_UPDATE=1 (und den Unterschied im Commit nennen).

func classicStockCases(t *testing.T) map[string][]classicCase {
	t.Helper()
	cases := map[string][]classicCase{}

	// inventory: Liste mit Reitern, Reservierung, leer mit Fehler
	list := InventoryListData{Total: 3, LowStock: 1, Critical: 1, Empty: 1, NoSupplier: 1, TotalValue: "1.234,00 €",
		CanEdit: true, CanBook: true, Category: "Lager", Status: "low", Query: "lager",
		Categories: []string{"Lager", "Dichtungen"},
		Tabs:       []partCategoryTab{{Key: "Lager", Label: "Lager", Count: 2}, {Key: partNoCategory, Label: "Ohne Kategorie", Count: 1}},
		Rows: []PartListRow{
			{ID: "s1", Name: "Kugellager", PartNumber: "4711", Category: "Lager", SupplierID: "p1", Supplier: "ACME", ManufacturerID: "m1",
				ManufacturerName: "SKF", Stock: "6", MinQty: "2", Unit: "Stk", StatusKey: "ok", StatusLabel: "OK", StatusClass: "b-green",
				Locations: 2, BuyerName: "Eva Einkauf", Reserved: "4"},
			{ID: "s2", Name: "Dichtung", PartNumber: "0815", Stock: "0", MinQty: "5", Unit: "Stk", StatusKey: "empty", StatusLabel: "Leer", StatusClass: "b-red"},
		}}
	list.Title = "Ersatzteillager"
	list.CanDirectoryEdit = true // „+“ am Herstellerfeld (0.82.133: nur mit directory.edit); die Ansicht bleibt wie gespeichert
	ro := InventoryListData{Error: "Liste nicht lesbar"}
	ro.Title = "Ersatzteillager"
	cases["inventory"] = []classicCase{{"list_edit", list}, {"empty_error", ro}}

	// inventory_detail: Stammdaten mit Lieferant, Reservierung, nur lesen
	p := PartMaster{ID: "s1", Name: "Kugellager", PartNumber: "4711", Description: "6204-2RS", Category: "Lager", Unit: "Stk",
		ManufacturerID: "m1", ManufacturerName: "SKF", ManufacturerPart: "6204", EAN: "4006381333931",
		MinQty: 2, CriticalQty: 1, ReorderQty: 10, Price: 12.5, StockQty: 6, ReservedQty: 4, InfraID: "i1", InfraName: "Presse 3",
		BuyerID: "u1", BuyerName: "Eva Einkauf", StatusKey: "ok", StatusLabel: "OK", StatusClass: "b-green",
		CreatedAt: "01.11.2026", UpdatedAt: "02.11.2026"}
	main := PartSupplierView{PartnerID: "p1", Name: "ACME", SupplierPartNo: "A-1", Price: "12,00 €", PriceRaw: "12", LeadDays: "5", Preferred: true}
	moves := []PartMovementRow{{Date: "01.12.2026 08:00", TypeKey: "out", TypeLabel: "Abgang", Qty: "2", Before: "8", After: "6",
		Path: "Halle 1 › Regal A", User: "Tim Technik", Reference: "Störung", RecordURL: "/faults/f1", RecordLabel: "Presse steht"}}
	full := PartDetailData{Tab: "overview", Message: "Gespeichert.", CanEdit: true, CanPartners: true, CanMovements: true, CanPurchasing: true,
		Part: p, Manufacturer: &partnerContact{ID: "m1", Name: "SKF"}, MainSupplier: &main, MainSupplierID: "p1",
		MainSupplierContact: &partnerContact{ID: "p1", Name: "ACME", Phone: "0800"}, Suppliers: []PartSupplierView{main},
		CanPurchase: true, Stock: []PartStockRow{{NodeID: "n1", Path: "Halle 1 › Regal A", Qty: "4", Reserved: "4"}, {NodeID: "n2", Path: "Halle 1 › Regal B", Qty: "2"}},
		Reservations: []PartReservationRow{{ID: "pp1", Kind: "fault", RefID: "f1", RefLabel: "Störung: Presse steht", RefURL: "/faults/f1", Path: "Halle 1 › Regal A", Qty: "4", QtyRaw: 4, CanReturn: true}},
		StockValue:   "75,00 €", Movements: moves, RecentMoves: moves,
		Usage:      []PartUsageRow{{ModuleLabel: "Störung", Title: "Presse steht", URL: "/faults/f1", Qty: "2", Date: "01.12.2026"}},
		Categories: []string{"Lager"}, Users: []UserOption{{ID: "u1", Name: "Eva Einkauf"}},
		SupplierOptions: []partnerOption{{Value: "p1", Label: "ACME"}}, StorageOptions: []partnerOption{{Value: "n1", Label: "Halle 1 › Regal A"}},
		CanKanban: true, CanKanbanView: true, CanCardActions: true, CanBook: true}
	full.Title = p.Name
	full.CanDirectoryEdit = true // wie oben
	view := PartDetailData{Tab: "stock", Error: "Nicht erlaubt.", Part: p, Stock: []PartStockRow{{NodeID: "n1", Path: "Regal R", Qty: "6"}}}
	view.Title = p.Name
	cases["inventory_detail"] = []classicCase{{"full_edit", full}, {"readonly_stock", view}}

	// storage: Baum mit Unterknoten, Sammelanlegen offen, nur lesen
	tree := []StorageNodeView{{ID: "l1", Name: "Hauptlager", Type: "lagerort", TypeLabel: "Lagerort", TypeIcon: "ti-building-warehouse",
		Description: "Halle 1", Location: "EG", Capacity: "100", CurrentParts: 3, ChildType: "regal", ChildTypeLabel: "Regal",
		Children: []StorageNodeView{{ID: "r1", Name: "Regal A", Type: "regal", TypeLabel: "Regal", TypeIcon: "ti-layout-rows", ParentID: "l1",
			CurrentParts: 2, ChildType: "fach", ChildTypeLabel: "Fach", DeptOwn: "d1", DeptEff: "d1",
			Children: []StorageNodeView{{ID: "f1", Name: "Fach 1", Type: "fach", TypeLabel: "Fach", TypeIcon: "ti-box", ParentID: "r1",
				CurrentParts: 1, ChildType: "platz", ChildTypeLabel: "Platz"}}}}}}
	st := StoragePageData{Tree: tree, Targets: storageTargets(tree), CanEdit: true, Message: "Angelegt.",
		DeptOptions: []deptOption{{ID: "d1", Name: "Instandhaltung"}, {ID: "d2", Name: "Werkzeugbau"}}, RootDept: "d1",
		RootDeptOptions: []deptOption{{ID: "d1", Name: "Instandhaltung"}, {ID: "d2", Name: "Werkzeugbau"}},
		Stats:           map[string]int{"lagerort": 1, "regal": 1, "fach": 1, "platz": 0, "parts": 3}}
	st.Title = "Lagerorte"
	bulk := st
	bulk.BulkOpen, bulk.BulkDone, bulk.OpenID, bulk.Message, bulk.Err = true, "Sammelanlegen: 18 angelegt", "r1", "", "Fehler beim Laden"
	stRO := StoragePageData{Tree: tree, Stats: map[string]int{}}
	stRO.Title = "Lagerorte"
	cases["storage"] = []classicCase{{"edit", st}, {"bulk_open", bulk}, {"readonly", stRO}}

	// storage_detail: Pfad, Unterplätze, Bestand, Bewegungen
	sd := StorageDetailData{ID: "r1", Name: "Regal A", Type: "regal", TypeLabel: "Regal", Icon: "ti-layout-rows",
		Description: "links", Location: "EG", Capacity: "20", Crumbs: []storageCrumb{{ID: "l1", Name: "Hauptlager"}}, ParentID: "l1",
		Children: []storageChild{{ID: "f1", Name: "Fach 1", TypeLabel: "Fach", Icon: "ti-box", Parts: 1}},
		Stock: []storageStockRow{{PartID: "s1", PartNumber: "4711", Name: "Kugellager", Unit: "Stk", Qty: "4", MinQty: "2",
			Path: "Hauptlager › Regal A › Fach 1", NodeID: "f1", StatusLabel: "OK", StatusClass: "b-green"}},
		Movements: moves, MovementParts: map[string]string{"s1": "4711 · Kugellager"}, PartCount: 1, StockValue: "50,00 €",
		DeptOwn: "d1", DeptEff: "d1", DeptName: "Instandhaltung"}
	sd.Title = "Regal A"
	sdEmpty := StorageDetailData{ID: "l9", Name: "Leer", Type: "lagerort", TypeLabel: "Lagerort", Icon: "ti-building-warehouse",
		MovementParts: map[string]string{}, Error: "Nicht gefunden"}
	sdEmpty.Title = "Leer"
	cases["storage_detail"] = []classicCase{{"regal", sd}, {"empty", sdEmpty}}

	// inventory_movements: gruppiert mit Auswahl, ungruppiert leer
	row := MovementRow{ID: "m1", At: "01.12.2026 08:00", TypeKey: "out", TypeLabel: "Abgang", PartID: "p1", PartLabel: "4711 · Lager", Qty: "2", Unit: "Stk",
		Before: "5", After: "3", StorageID: "f1", Path: "Hauptlager › Regal A", User: "Tim Technik", InfraID: "a", InfraName: "Linie",
		InfraPath: "Halle › Linie", RefKind: "fault", RefURL: "/faults/f1", RefLabel: "Störung", RefTitle: "Lager defekt", Selected: true,
		URL: "/inventory/movements?sel=m1"}
	md := MovementsData{Rows: []MovementRow{row}, Grouped: true, Sel: &row, From: "2026-11-01", To: "2026-12-01", Search: "lager",
		Groups:   []listGroup[MovementRow]{{Key: "a", Path: "Halle › Linie", Count: 1, Items: []MovementRow{row}, URL: "/inventory/movements?anlage=a"}},
		Tabs:     []ListTab{{Label: "Alle", URL: "/inventory/movements", Active: true, Count: 1}},
		Storages: []partnerOption{{Value: "f1", Label: "Hauptlager › Regal A"}},
		People:   []UserOption{{ID: "u1", Name: "Tim Technik"}},
		RefKinds: []partnerOption{{Value: "fault", Label: "Störung"}},
		Shown:    1, Limit: 500, ExportURL: "/inventory/movements?export=csv", ResetURL: "/inventory/movements", BaseURL: "/inventory/movements",
		Tools: listTools{Info: "1 Bewegung", ExportURL: "/inventory/movements?export=csv", Buttons: true, GroupOn: "/inventory/movements",
			GroupOff: "/inventory/movements?gruppe=keine", Grouped: true}}
	md.Title, md.Page = "Lagerbewegungen", "inventory-movements"
	mEmpty := MovementsData{Error: "Abfrage fehlgeschlagen", Capped: true, Limit: 500, Tools: listTools{Info: "0 Bewegungen"}}
	mEmpty.Title, mEmpty.Page = "Lagerbewegungen", "inventory-movements"
	cases["inventory_movements"] = []classicCase{{"grouped_sel", md}, {"empty_error", mEmpty}}
	return cases
}

func TestClassicStockContentUnchanged(t *testing.T) {
	base := loadTestTemplates(t)
	cases := classicStockCases(t)
	pages := make([]string, 0, len(cases))
	for p := range cases {
		pages = append(pages, p)
	}
	sort.Strings(pages)
	for _, page := range pages {
		c, err := base.Clone()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.ParseFiles(filepath.Join("..", "..", "web", "templates", page+".gohtml")); err != nil {
			t.Fatalf("%s: %v", page, err)
		}
		var out strings.Builder
		for _, cc := range cases[page] {
			var buf bytes.Buffer
			if err := c.ExecuteTemplate(&buf, "content", cc.data); err != nil {
				t.Fatalf("%s/%s: %v", page, cc.name, err)
			}
			fmt.Fprintf(&out, "===== %s =====\n%s\n", cc.name, buf.String())
		}
		got := classicVendorRe.ReplaceAllString(strings.ReplaceAll(out.String(), "\r\n", "\n"), "/vendor/V/")
		golden := filepath.Join("testdata", "classic_stock_"+page+".golden")
		if os.Getenv("PDH_GOLDEN_UPDATE") == "1" {
			if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		want, err := os.ReadFile(golden)
		if err != nil {
			t.Fatalf("%s fehlt – mit PDH_GOLDEN_UPDATE=1 erzeugen: %v", golden, err)
		}
		if w := strings.ReplaceAll(string(want), "\r\n", "\n"); w != got {
			t.Errorf("Inhalt von %s im klassischen Rahmen hat sich verändert (%s): %s", page, golden, firstDiff(w, got))
		}
	}
}
