package web

import (
	"fmt"
	"net/url"
	"reflect"
	"strings"
	"testing"
)

// Lager-Baum (Baum und Detail – Paket 2 Material, B4): Aufbau ohne Datenbank.

// stockTestNodes: Lager L1 › Regal R1 › Fach F1, F2; dazu Lager L2 (leer).
func stockTestNodes() []stockNode {
	return []stockNode{
		{ID: "L1", Name: "Hauptlager", Type: "lagerort", Active: true},
		{ID: "L2", Name: "Außenlager", Type: "lagerort", Active: true},
		{ID: "R1", ParentID: "L1", Name: "Regal 1", Type: "regal", Active: true},
		{ID: "F2", ParentID: "R1", Name: "Fach 2", Type: "fach", Active: true},
		{ID: "F1", ParentID: "R1", Name: "Fach 1", Type: "fach", Active: true},
	}
}

func stockTestFlat() []treeFlat {
	return visibleStockNodes(stockTestNodes(), stockScope{All: true}, deptListHas)
}

// findStockNode: Knoten im Baum suchen (auch zusammengezogene: Kennung des Kinds).
func findStockNode(ns []treeNode, id string) *treeNode {
	for i := range ns {
		if ns[i].ID == id {
			return &ns[i]
		}
		if n := findStockNode(ns[i].Children, id); n != nil {
			return n
		}
	}
	return nil
}

func leafIDs(ls []treeLeaf) []string {
	var out []string
	for _, l := range ls {
		out = append(out, l.ID)
	}
	return out
}

func TestVisibleStockNodesOrder(t *testing.T) {
	flat := stockTestFlat()
	var got []string
	for _, n := range flat {
		got = append(got, n.ID+"<"+n.ParentID)
	}
	// je Ebene nach Art, dann Name: Außenlager vor Hauptlager, Fach 1 vor Fach 2
	want := []string{"L2<", "L1<", "R1<L1", "F1<R1", "F2<R1"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Reihenfolge %v, erwartet %v", got, want)
	}
	if flat[3].Path != "Hauptlager › Regal 1 › Fach 1" || flat[3].Icon == "" {
		t.Errorf("Pfad/Symbol: %+v", flat[3])
	}
}

func TestBuildStockTreeTwoPlaces(t *testing.T) {
	rows := []stockLeafRow{
		{PartID: "P1", NodeID: "F1", Number: "A-1", Name: "Lager 6204", Unit: "Stk", Qty: 2, Stock: 5, Min: 1, HasSupplier: true},
		{PartID: "P1", NodeID: "F2", Number: "A-1", Name: "Lager 6204", Unit: "Stk", Qty: 3, Stock: 5, Min: 1, HasSupplier: true},
	}
	v := buildStockTree(stockTreeInput{Nodes: stockTestFlat(), Rows: rows, Page: "parts", Lang: "de"})
	if v.Total != 1 {
		t.Errorf("Total = %d, erwartet 1 (ein Teil)", v.Total)
	}
	if !v.Multi || v.Kind != "lager" || len(v.Hidden) == 0 {
		t.Errorf("Multi/Kind/Hidden: %v %q %v", v.Multi, v.Kind, v.Hidden)
	}
	r1 := findStockNode(v.Nodes, "R1")
	if r1 == nil || r1.Count != 1 {
		t.Fatalf("Regal zählt das Teil einmal: %+v", r1)
	}
	if !strings.Contains(r1.Name, "Hauptlager") {
		t.Errorf("Kette Lager › Regal zusammengezogen erwartet: %q", r1.Name)
	}
	f1, f2 := findStockNode(v.Nodes, "F1"), findStockNode(v.Nodes, "F2")
	if f1 == nil || f2 == nil || len(f1.Leaves) != 1 || len(f2.Leaves) != 1 {
		t.Fatalf("zwei Blätter erwartet: %+v %+v", f1, f2)
	}
	if f1.Leaves[0].Note != "A-1" || f2.Leaves[0].Note != "A-1" || f1.Leaves[0].Qty != "2 Stk" || f2.Leaves[0].Qty != "3 Stk" {
		t.Errorf("Note/Menge: %+v %+v", f1.Leaves[0], f2.Leaves[0])
	}
	if f1.Leaves[0].StatusLabel != "" {
		t.Errorf("Status OK ohne Schild: %+v", f1.Leaves[0])
	}
	if findStockNode(v.Nodes, "L2") != nil {
		t.Error("leeres Außenlager gehört nicht in den Teile-Baum")
	}
	if v.NoInfra != nil {
		t.Errorf("kein „Ohne Lagerort“ erwartet: %+v", v.NoInfra)
	}
}

func TestBuildStockTreeNoLocationLast(t *testing.T) {
	nodes := append(stockTestNodes(), stockNode{ID: "X", ParentID: "L1", Name: "Altes Regal", Type: "regal", Active: false})
	flat := visibleStockNodes(nodes, stockScope{All: true}, deptListHas)
	for _, n := range flat {
		if n.ID == "X" {
			t.Fatal("inaktiver Ort im Baum")
		}
	}
	rows := []stockLeafRow{
		{PartID: "PC", NodeID: "F1", Name: "C-Teil", Qty: 1, Stock: 1, HasSupplier: true},
		{PartID: "PA", NodeID: "", Name: "A-Teil", Number: "A-9", Unit: "Stk", Stock: 4, HasSupplier: true}, // nur am inaktiven Ort (stockTreeRows: NodeID leer)
		{PartID: "PB", Name: "B-Teil", Stock: 0, HasSupplier: true},                                         // ohne Bestand
	}
	v := buildStockTree(stockTreeInput{Nodes: flat, Rows: rows, Page: "parts", Lang: "de"})
	if v.NoInfra == nil {
		t.Fatal("„Ohne Lagerort“ fehlt")
	}
	no := v.NoInfra
	if no.ID != "ohne" || no.Icon != "ti-package-off" || no.Count != 2 || !reflect.DeepEqual(leafIDs(no.Leaves), []string{"PA", "PB"}) {
		t.Errorf("Ohne Lagerort: %+v", no)
	}
	if u, _ := url.Parse(no.URL); u == nil || u.Query().Get("lagerort") != "ohne" {
		t.Errorf("Adresse „Ohne Lagerort“: %q", no.URL)
	}
	if no.Leaves[0].Note != "A-9" || no.Leaves[0].Qty != "4 Stk" {
		t.Errorf("Menge ohne Lagerort = Gesamtbestand: %q / %q", no.Leaves[0].Note, no.Leaves[0].Qty)
	}
	if v.Total != 3 {
		t.Errorf("Total = %d", v.Total)
	}
	// ausgewählt: „Ohne Lagerort“ markiert
	v = buildStockTree(stockTreeInput{Nodes: flat, Rows: rows, Page: "parts", Sel: stockSel{NodeID: "ohne"}, Lang: "de"})
	if v.NoInfra == nil || !v.NoInfra.Active || v.SelHint != "" {
		t.Errorf("Auswahl ohne: %+v hint=%q", v.NoInfra, v.SelHint)
	}
}

func TestBuildStockTreeForeignNodesHidden(t *testing.T) {
	nodes := []stockNode{
		{ID: "L1", Name: "Hauptlager", Type: "lagerort", Active: true},
		{ID: "R1", ParentID: "L1", Name: "Regal Fremd", Type: "regal", Active: true, DeptOwn: "B", DeptEff: "B"},
		{ID: "F1", ParentID: "R1", Name: "Fach Eigen", Type: "fach", Active: true, DeptOwn: "A", DeptEff: "A"},
		{ID: "F9", ParentID: "R1", Name: "Fach Geerbt", Type: "fach", Active: true, DeptEff: "B"},
	}
	flat := visibleStockNodes(nodes, stockScope{Depts: []string{"A"}}, deptListHas)
	var ids []string
	for _, n := range flat {
		ids = append(ids, n.ID+"<"+n.ParentID)
		if strings.Contains(n.Path, "Fremd") {
			t.Errorf("Pfad nennt den fremden Ort: %q", n.Path)
		}
	}
	if !reflect.DeepEqual(ids, []string{"L1<", "F1<L1"}) {
		t.Fatalf("sichtbare Orte %v", ids)
	}
	rows := []stockLeafRow{
		{PartID: "P1", NodeID: "F1", Name: "Teil eigen", Qty: 1, Stock: 1, HasSupplier: true},
		{PartID: "P2", NodeID: "F9", Name: "Teil fremd", Qty: 1, Stock: 1, HasSupplier: true}, // nur am fremden Ort
	}
	v := buildStockTree(stockTreeInput{Nodes: flat, Rows: rows, Page: "parts", Lang: "de"})
	out := fmt.Sprintf("%+v", v)
	if strings.Contains(out, "Fremd") || strings.Contains(out, "Geerbt") {
		t.Errorf("fremde Orte im Baum: %s", out)
	}
	f1 := findStockNode(v.Nodes, "F1")
	if f1 == nil || !reflect.DeepEqual(leafIDs(f1.Leaves), []string{"P1"}) {
		t.Fatalf("Fach unter dem Lagerort: %+v", v.Nodes)
	}
	// Teil nur am fremden Ort: kein Blatt, nicht unter „Ohne Lagerort“, zählt aber wie in der Liste
	if v.NoInfra != nil {
		t.Errorf("Teil nur am fremden Ort unter „Ohne Lagerort“: %+v", v.NoInfra)
	}
	if strings.Contains(out, "Teil fremd") {
		t.Errorf("Blatt für das Teil am fremden Ort: %s", out)
	}
	if v.Total != 2 {
		t.Errorf("Total = %d, erwartet 2 (wie die Liste unter „Alle Lagerorte“)", v.Total)
	}
	vp := buildStockTree(stockTreeInput{Nodes: flat, Rows: rows, Page: "part", Sel: stockSel{PartID: "P2"}, Lang: "de"})
	if vp.SelHint == "" {
		t.Error("Teileseite eines Teils nur am fremden Ort ohne Hinweis")
	}
	// ohne Sicht: nichts
	if got := visibleStockNodes(nodes, stockScope{}, deptListHas); len(got) != 0 {
		t.Errorf("ohne Lager-Recht: %v", got)
	}
	// fremder Ort gewählt: Hinweis
	v = buildStockTree(stockTreeInput{Nodes: flat, Rows: rows, Page: "parts", Sel: stockSel{NodeID: "R1"}, Lang: "de"})
	if v.SelHint == "" {
		t.Error("fremder Lagerort gewählt ohne Hinweis")
	}
}

func TestBuildStockTreeChipCounts(t *testing.T) {
	rows := []stockLeafRow{
		{PartID: "P1", NodeID: "F1", Name: "Niedrig", Qty: 1, Stock: 2, Min: 3, Crit: 1, HasSupplier: true},
		{PartID: "P1", NodeID: "F2", Name: "Niedrig", Qty: 1, Stock: 2, Min: 3, Crit: 1, HasSupplier: true},
		{PartID: "P2", NodeID: "", Name: "Leer", Stock: 0, Min: 1, HasSupplier: true},
		{PartID: "P3", NodeID: "F1", Name: "Ohne Lieferant", Qty: 5, Stock: 5, Min: 1},
		{PartID: "P4", NodeID: "F2", Name: "Gesperrt", Qty: 5, Stock: 5, Min: 1, HasSupplier: true, Locked: true},
		{PartID: "P5", NodeID: "F2", Name: "Deaktiviert", Qty: 5, Stock: 5, HasSupplier: true, Inactive: true},
	}
	q := url.Values{"cat": {"Lager"}, "q": {"x"}}
	v := buildStockTree(stockTreeInput{Nodes: stockTestFlat(), Rows: rows, Page: "parts", Chip: "empty", Query: q,
		Sel: stockSel{NodeID: "F1"}, Lang: "de"})
	counts := map[string]int{}
	for _, c := range v.Chips {
		counts[c.Key] = c.Count
		u, err := url.Parse(c.URL)
		if err != nil || u.Path != "/inventory" || u.Query().Get("status") != c.Key || u.Query().Get("cat") != "Lager" ||
			u.Query().Get("q") != "x" || u.Query().Get("lagerort") != "F1" {
			t.Errorf("Chip-Adresse %q: %q", c.Key, c.URL)
		}
		if c.Active != (c.Key == "empty") {
			t.Errorf("Chip %q aktiv=%v", c.Key, c.Active)
		}
	}
	want := map[string]int{"": 4, "low": 2, "critical": 1, "empty": 1, "nosupplier": 1, "locked": 1, "inactive": 1}
	if !reflect.DeepEqual(counts, want) {
		t.Errorf("Anzahl je Chip %v, erwartet %v", counts, want)
	}
	if len(v.Chips) != 7 || v.Chips[0].Key != "" {
		t.Errorf("Chips: %+v", v.Chips)
	}
	// gefiltert: nur das leere Teil (unter „Ohne Lagerort“)
	if v.Total != 1 || v.NoInfra == nil || !reflect.DeepEqual(leafIDs(v.NoInfra.Leaves), []string{"P2"}) || len(v.Nodes) != 1 {
		t.Errorf("Filter „Leer“: total=%d nodes=%+v none=%+v", v.Total, v.Nodes, v.NoInfra)
	}
	// Schilder
	v = buildStockTree(stockTreeInput{Nodes: stockTestFlat(), Rows: rows, Page: "parts", Lang: "de"})
	labels := map[string]string{}
	for _, id := range []string{"F1", "F2"} {
		for _, l := range findStockNode(v.Nodes, id).Leaves {
			labels[l.ID] = l.StatusLabel
		}
	}
	// „Ohne Lieferant“ ohne Schild am Blatt (Titel hat Vorrang, Schlussprüfung 0.82.100)
	if labels["P1"] != "Niedrig" || labels["P3"] != "" || labels["P4"] != "Gesperrt" {
		t.Errorf("Schilder: %v", labels)
	}
	if _, ok := labels["P5"]; ok {
		t.Error("deaktiviertes Teil in „Alle Bestände“")
	}
	if v.NoInfra == nil || v.NoInfra.Leaves[0].StatusLabel != "Leer" {
		t.Errorf("Schild Leer: %+v", v.NoInfra)
	}
}

func TestBuildStockTreeLeafLimit(t *testing.T) {
	var rows []stockLeafRow
	for i := 0; i < 60; i++ {
		rows = append(rows, stockLeafRow{PartID: fmt.Sprintf("P%02d", i), NodeID: "F1", Name: fmt.Sprintf("Teil %02d", i), Qty: 1, Stock: 1, HasSupplier: true})
	}
	v := buildStockTree(stockTreeInput{Nodes: stockTestFlat(), Rows: rows, Page: "parts", Sel: stockSel{OpenID: "P55"}, Lang: "de"})
	f1 := findStockNode(v.Nodes, "F1")
	if f1 == nil || f1.Count != 60 || f1.More != 9 || len(f1.Leaves) != 51 {
		t.Fatalf("Grenze 50 (+ gewähltes Blatt): count=%d more=%d leaves=%d", f1.Count, f1.More, len(f1.Leaves))
	}
	if f1.MoreURL == "" || f1.MoreURL != f1.URL {
		t.Errorf("„weitere N“ ohne Adresse: %q", f1.MoreURL)
	}
	last := f1.Leaves[len(f1.Leaves)-1]
	if last.ID != "P55" || !last.Active {
		t.Errorf("gewähltes Blatt über der Grenze: %+v", last)
	}
	if f1.Leaves[0].ID != "P00" || f1.Leaves[1].ID != "P01" {
		t.Errorf("Blätter nach Name: %v", leafIDs(f1.Leaves[:3]))
	}
	// „Ohne Lagerort“ über der Grenze: „weitere N“ führt zur Liste ohne Lagerort
	for i := range rows {
		rows[i].NodeID = ""
	}
	v = buildStockTree(stockTreeInput{Nodes: stockTestFlat(), Rows: rows, Page: "parts", Lang: "de"})
	if v.NoInfra == nil || v.NoInfra.More != 10 || v.NoInfra.MoreURL == "" || !strings.Contains(v.NoInfra.MoreURL, "lagerort=ohne") {
		t.Errorf("Ohne Lagerort über der Grenze: %+v", v.NoInfra)
	}
}

func TestBuildStockTreeStoragePage(t *testing.T) {
	rows := []stockLeafRow{
		{PartID: "P1", NodeID: "F1", Name: "Teil", Qty: 1, Stock: 1},
		{PartID: "P1", NodeID: "F2", Name: "Teil", Qty: 1, Stock: 1},
		{PartID: "P2", NodeID: "", Name: "ohne Bestand"},
	}
	for _, page := range []string{"storage", "storage-node"} {
		v := buildStockTree(stockTreeInput{Nodes: stockTestFlat(), Rows: rows, Page: page, Sel: stockSel{NodeID: "R1"}, Lang: "de"})
		if v.MoveURL != "/storage/" || !v.FilterNodes || v.Multi || len(v.Chips) != 0 || v.NoInfra != nil || len(v.Hidden) == 0 {
			t.Errorf("%s: MoveURL=%q FilterNodes=%v Chips=%d NoInfra=%v Hidden=%v", page, v.MoveURL, v.FilterNodes, len(v.Chips), v.NoInfra, v.Hidden)
		}
		if v.Base != "/storage" || v.ListURL != "/storage" {
			t.Errorf("%s: Base=%q ListURL=%q", page, v.Base, v.ListURL)
		}
		// alle Knoten, nicht gekürzt (Lager hat genau ein Kind und bleibt eigener Knoten)
		if len(v.Nodes) != 2 || v.Nodes[1].ID != "L1" || v.Nodes[1].Name != "Hauptlager" || len(v.Nodes[1].Children) != 1 {
			t.Fatalf("%s: Knoten %+v", page, v.Nodes)
		}
		l2 := findStockNode(v.Nodes, "L2")
		if l2 == nil || l2.Count != 0 {
			t.Errorf("%s: leeres Außenlager fehlt: %+v", page, l2)
		}
		r1 := findStockNode(v.Nodes, "R1")
		if r1 == nil || r1.Count != 1 || !r1.Movable || r1.ParentID != "L1" || !r1.Active || r1.URL != "/storage/R1" {
			t.Errorf("%s: Regal %+v", page, r1)
		}
		f1 := findStockNode(v.Nodes, "F1")
		if f1 == nil || len(f1.Leaves) != 0 || f1.More != 0 || f1.Count != 1 {
			t.Errorf("%s: keine Blätter, gezählt: %+v", page, f1)
		}
		if v.Nodes[1].ParentID != "" || !v.Nodes[1].Movable {
			t.Errorf("%s: oberster Knoten %+v", page, v.Nodes[1])
		}
	}
}

func TestBuildStockTreeLeafURLs(t *testing.T) {
	rows := []stockLeafRow{
		{PartID: "11111111-1111-1111-1111-111111111111", NodeID: "F1", Name: "Teil", Qty: 1, Stock: 1, HasSupplier: true},
		{PartID: "22222222-2222-2222-2222-222222222222", Name: "ohne", HasSupplier: true},
	}
	q := url.Values{"cat": {"Lager & Ö"}, "q": {"a&b"}, "status": {"low"}, "open": {"alt"}, "lagerort": {"F2"}}
	v := buildStockTree(stockTreeInput{Nodes: stockTestFlat(), Rows: rows, Page: "parts", Query: q, Lang: "de"})
	leaf := findStockNode(v.Nodes, "F1").Leaves[0]
	u, err := url.Parse(leaf.URL)
	if err != nil || u.Path != "/inventory/"+rows[0].PartID { // die Übersicht des Teils
		t.Fatalf("Blatt-Adresse %q", leaf.URL)
	}
	if got := u.Query(); got.Get("lagerort") != "F1" || got.Has("open") || got.Get("cat") != "Lager & Ö" || got.Get("q") != "a&b" {
		t.Errorf("Blatt-Adresse %q", leaf.URL)
	}
	if strings.Contains(leaf.URL, "a&b") {
		t.Errorf("Suche nicht kodiert: %q", leaf.URL)
	}
	nu, _ := url.Parse(findStockNode(v.Nodes, "F1").URL)
	if nu.Query().Get("lagerort") != "F1" || nu.Query().Has("open") {
		t.Errorf("Knoten-Adresse %q", nu)
	}
	if v.NoInfra == nil || !strings.Contains(v.NoInfra.Leaves[0].URL, "lagerort=ohne") {
		t.Errorf("Blatt ohne Lagerort: %+v", v.NoInfra)
	}
	if lu, _ := url.Parse(v.ListURL); lu.Query().Has("lagerort") || lu.Query().Has("open") || lu.Query().Get("cat") != "Lager & Ö" {
		t.Errorf("Liste: %q", v.ListURL)
	}

	// Lagerbewegungen: Blatt mit teil, übrige Filter bleiben
	mq := url.Values{"art": {"in"}, "von": {"2026-11-01"}, "lagerort": {"F2"}, "teil": {"alt"}, "q": {"x y"}, "export": {"csv"}}
	v = buildStockTree(stockTreeInput{Nodes: stockTestFlat(), Rows: rows, Page: "moves", Query: mq, Sel: stockSel{NodeID: "F2"}, Lang: "de"})
	leaf = findStockNode(v.Nodes, "F1").Leaves[0]
	u, _ = url.Parse(leaf.URL)
	if u.Path != "/inventory/movements" || u.Query().Get("lagerort") != "F1" || u.Query().Get("teil") != rows[0].PartID ||
		u.Query().Get("art") != "in" || u.Query().Get("von") != "2026-11-01" || u.Query().Has("export") {
		t.Errorf("Bewegungen-Blatt %q", leaf.URL)
	}
	nu, _ = url.Parse(findStockNode(v.Nodes, "F1").URL)
	if nu.Query().Get("lagerort") != "F1" || nu.Query().Has("teil") || nu.Query().Get("art") != "in" {
		t.Errorf("Bewegungen-Knoten %q", nu)
	}
	if len(v.Chips) != 0 || v.Base != "/inventory/movements" {
		t.Errorf("Bewegungen: Chips=%d Base=%q", len(v.Chips), v.Base)
	}
	hidden := map[string]string{}
	for _, p := range v.Hidden {
		hidden[p.Name] = p.Value
	}
	if hidden["lagerort"] != "F2" || hidden["art"] != "in" || hidden["von"] != "2026-11-01" {
		t.Errorf("versteckte Felder %v", v.Hidden)
	}
	for _, k := range []string{"q", "teil", "export"} {
		if _, ok := hidden[k]; ok {
			t.Errorf("verstecktes Feld %q", k)
		}
	}
}

func TestBuildStockTreeHiddenAlways(t *testing.T) {
	for _, page := range []string{"parts", "part", "storage", "storage-node", "moves"} {
		v := buildStockTree(stockTreeInput{Page: page, Lang: "de"})
		if len(v.Hidden) == 0 {
			t.Errorf("%s: Hidden leer – die Suche fiele auf tab=items zurück", page)
		}
	}
}

func TestBuildStockTreeSelectedPart(t *testing.T) {
	rows := []stockLeafRow{
		{PartID: "P1", NodeID: "F1", Name: "Teil", Qty: 1, Stock: 2, HasSupplier: true},
		{PartID: "P1", NodeID: "F2", Name: "Teil", Qty: 1, Stock: 2, HasSupplier: true},
	}
	v := buildStockTree(stockTreeInput{Nodes: stockTestFlat(), Rows: rows, Page: "part", Sel: stockSel{PartID: "P1"}, Lang: "de"})
	if v.Selected != "P1" || v.SelHint != "" {
		t.Errorf("Selected=%q SelHint=%q", v.Selected, v.SelHint)
	}
	for _, id := range []string{"F1", "F2"} {
		if l := findStockNode(v.Nodes, id).Leaves[0]; !l.Active {
			t.Errorf("Blatt an %s nicht markiert", id)
		}
	}
	v = buildStockTree(stockTreeInput{Nodes: stockTestFlat(), Rows: rows, Page: "part", Sel: stockSel{PartID: "P9"}, Lang: "de"})
	if v.SelHint == "" {
		t.Error("Teil ohne Blatt ohne Hinweis")
	}
}

func TestStorageSubtree(t *testing.T) {
	flat := stockTestFlat()
	if got := storageSubtree(flat, "L1"); !reflect.DeepEqual(got, []string{"L1", "R1", "F1", "F2"}) {
		t.Errorf("L1: %v", got)
	}
	if got := storageSubtree(flat, "F2"); !reflect.DeepEqual(got, []string{"F2"}) {
		t.Errorf("F2: %v", got)
	}
	if got := storageSubtree(flat, "fremd"); got != nil {
		t.Errorf("unbekannt: %v", got)
	}
	if got := storageSubtree(flat, ""); got != nil {
		t.Errorf("leer: %v", got)
	}
}

func TestStockTreeWhereKeepsInactive(t *testing.T) {
	where, args, err := stockTreeWhere(partFilter{Status: "low", Lagerort: "ohne", Category: "Lager"}, stockScope{All: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(where, "(sp.active OR sp.hidden_at IS NULL) AND ") || strings.Contains(where, "stock_qty <=") ||
		strings.Contains(where, "spare_part_stock") || len(args) != 1 {
		t.Errorf("Bedingung %q %v", where, args)
	}
	if where, _, err := stockTreeWhere(partFilter{}, stockScope{All: true}); err != nil || where != "(sp.active OR sp.hidden_at IS NULL)" {
		t.Errorf("ohne Filter: %q %v", where, err)
	}
}

func TestStockStatusChip(t *testing.T) {
	cases := []struct {
		r    stockLeafRow
		want string
	}{
		{stockLeafRow{Stock: 5, Min: 1, HasSupplier: true}, "ok"},
		{stockLeafRow{Stock: 0, Min: 1, HasSupplier: true}, "empty"},
		{stockLeafRow{Stock: 1, Min: 3, Crit: 1, HasSupplier: true}, "critical"},
		{stockLeafRow{Stock: 2, Min: 3, Crit: 1, HasSupplier: true}, "low"},
		{stockLeafRow{Stock: 5, Min: 1}, "ok"}, // ohne Lieferant: kein Schild am Blatt
		{stockLeafRow{Stock: 0, Locked: true}, "locked"},
	}
	for _, c := range cases {
		if got := stockStatusChip(c.r); got != c.want {
			t.Errorf("%+v: %q, erwartet %q", c.r, got, c.want)
		}
	}
}

// Aufgabe 1.6: Symbol, Nummer, Menge und Status-Pille am Blatt eines Teils; Ebene der Orte.
func TestStockLeafSymbols(t *testing.T) {
	base := stockLeafRow{PartID: "P", Name: "Kugellager", Number: "A-1002", Unit: "Stk", Qty: 3, Stock: 3, Min: 1, Crit: 0, HasSupplier: true}
	cases := []struct {
		name        string
		mut         func(*stockLeafRow)
		label, tone string
		low         bool
	}{
		{"ok", func(r *stockLeafRow) {}, "", "", false},
		{"niedrig", func(r *stockLeafRow) { r.Stock, r.Min = 2, 3 }, "Niedrig", "warn", true},
		{"kritisch", func(r *stockLeafRow) { r.Stock, r.Min, r.Crit = 1, 3, 1 }, "Kritisch", "err", true},
		{"leer", func(r *stockLeafRow) { r.Stock, r.Min = 0, 1 }, "Leer", "err", true},
		{"gesperrt", func(r *stockLeafRow) { r.Locked = true }, "Gesperrt", "", false},
	}
	for _, c := range cases {
		r := base
		c.mut(&r)
		l := stockLeaf("de", r, "N1", r.Qty, nil)
		if l.Icon != recordIcon("part") || l.IconTone != "muted" || l.Note != "A-1002" || l.Qty != "3 Stk" ||
			l.StatusLabel != c.label || l.StatusTone != c.tone || l.QtyLow != c.low || l.Title != "Kugellager" {
			t.Errorf("%s: %+v", c.name, l)
		}
	}
}

func TestStockNodeTier(t *testing.T) {
	tiers := map[string]int{}
	for _, n := range stockTestFlat() {
		tiers[n.ID] = n.Tier
	}
	if tiers["L1"] != 1 || tiers["L2"] != 1 || tiers["R1"] != 2 || tiers["F1"] != 0 || tiers["F2"] != 0 {
		t.Errorf("Ebenen: %v", tiers)
	}
	v := buildStockTree(stockTreeInput{Nodes: stockTestFlat(), Page: "storage", Lang: "de"})
	if n := findStockNode(v.Nodes, "L1"); n == nil || n.Tier != 1 {
		t.Errorf("Hauptlager im Baum: %+v", n)
	}
}
