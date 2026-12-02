package web

import (
	"reflect"
	"strings"
	"testing"
)

// Schlussprüfung Baum und Detail – Paket 2 Material (0.82.100): Prüfungen ohne Datenbank.

// Unterort-Zähler der Lagerort-Seite aus denselben Zeilen wie die Bestandstabelle: je
// Unterort verschiedene Teile (samt Unterorten), Bestand am Ort selbst zählt bei keinem.
func TestStorageChildPartCounts(t *testing.T) {
	topOf := map[string]string{"r1": "r1", "f1": "r1", "f2": "r1", "r2": "r2"}
	held := []storagePartAt{
		{Part: "a", Node: "f1"}, {Part: "a", Node: "f2"}, // gleiches Teil zweimal unter r1 → 1
		{Part: "b", Node: "r1"},
		{Part: "a", Node: "self"}, // am Ort selbst
		{Part: "c", Node: "r2"},
	}
	if got, want := storageChildPartCounts(topOf, held), map[string]int{"r1": 2, "r2": 1}; !reflect.DeepEqual(got, want) {
		t.Errorf("Zähler %v, erwartet %v", got, want)
	}
	if got := storageChildPartCounts(topOf, nil); len(got) != 0 {
		t.Errorf("ohne Bestand: %v", got)
	}
}

// Material buchen: die Anlage des Teils nur per EXISTS – ein Join mit mehreren Abteilungen
// der Anlage ergäbe doppelte Bestandszeilen.
func TestBookLocsNoPlantJoin(t *testing.T) {
	if strings.Contains(bookLocsSQL, "JOIN infrastructure_department") {
		t.Error("bookLocsSQL verbindet die Abteilungen der Anlage per Join (doppelte Zeilen)")
	}
	for _, want := range []string{"NOT EXISTS (SELECT 1 FROM infrastructure_department idp", "EXISTS (SELECT 1 FROM infrastructure_department idp",
		"sd.department_id = ANY($2::uuid[])", "st.qty <> 0"} {
		if !strings.Contains(bookLocsSQL, want) {
			t.Errorf("bookLocsSQL ohne %q", want)
		}
	}
}

// Lager-Baum: an der Zeilengrenze eine Warnung ins Protokoll.
func TestStockTreeLimitWarn(t *testing.T) {
	if stockTreeLimitWarn(stockTreeRowLimit - 1) {
		t.Error("unter der Grenze gewarnt")
	}
	if !stockTreeLimitWarn(stockTreeRowLimit) {
		t.Error("an der Grenze nicht gewarnt")
	}
}

func stockReviewBand(t *testing.T, f *stockFrame) map[string]ribbonItem {
	t.Helper()
	all := func(string) bool { return true }
	f.Acts = buildStockActs(stockActInput{Page: f.Page, Sel: f.Sel, Lang: "de", Can: all, Anywhere: all, CanNode: all, BookOK: true})
	out := map[string]ribbonItem{}
	for _, g := range stockPageActs(&BaseData{Lang: "de", Stock: f}).Band {
		for _, it := range g.Items {
			out[it.Key] = it
		}
	}
	return out
}

// Reiter „Kanban“ in der aufgeklappten Listenzeile nur mit Kanban-Recht (wie die Detailseite);
// „Buchen für dieses Teil“ trägt den festen Ort der Liste mit.
func TestStockListKanbanTabAndBookLoc(t *testing.T) {
	band := stockReviewBand(t, &stockFrame{Page: "parts", Sel: stockSel{OpenID: stockTestID}})
	k, ok := band["rtab-kanban"]
	if !ok || k.Why == "" || k.Href != "" {
		t.Errorf("Kanban ohne Recht: %+v", k)
	}
	if m := band["rtab-master"]; m.Why != "" || m.Href == "" {
		t.Errorf("Stammdaten mit Recht: %+v", m)
	}
	band = stockReviewBand(t, &stockFrame{Page: "parts", Sel: stockSel{OpenID: stockTestID, NodeID: "n1"}, CanKanban: true})
	if k := band["rtab-kanban"]; k.Why != "" || !strings.Contains(k.Href, "tab=kanban") {
		t.Errorf("Kanban mit Recht: %+v", k)
	}
	if pb := band["part-book"]; pb.Href != "/inventory/book?loc=n1&teil="+stockTestID {
		t.Errorf("Buchen für dieses Teil mit Ort: %q", pb.Href)
	}
	if b := band["stock-book"]; b.Href != "/inventory/book?loc=n1&teil="+stockTestID {
		t.Errorf("Material buchen mit Ort: %q", b.Href)
	}
}
