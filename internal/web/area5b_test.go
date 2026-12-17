package web

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"pdh/internal/modules/it"
)

// Paket 5b (übrige Bereiche): Bäume ohne Datenbank, Menüband mit grauen Tasten und keine doppelte
// Überschrift im neuen Rahmen.

func areaLeafIDs(ns []treeNode) []string {
	var out []string
	var walk func([]treeNode)
	walk = func(ns []treeNode) {
		for _, n := range ns {
			for _, l := range n.Leaves {
				out = append(out, n.ID+"/"+l.ID)
			}
			walk(n.Children)
		}
	}
	walk(ns)
	return out
}

func TestBuildITTreeGroupsByCategory(t *testing.T) {
	cats := []it.Category{{Key: "server", Name: "Server", Icon: "ti-server"}, {Key: "printer", Name: "Drucker"}}
	assets := []itTreeAsset{
		{ID: "a2", Name: "Zeta", Type: "server", Status: "active"},
		{ID: "a1", Name: "alpha", Type: "server", Status: "maintenance", IP: "192.0.2.1", Host: "alpha"},
		{ID: "a3", Name: "Laser", Type: "printer", Offline: true},
		{ID: "a4", Name: "Alt", Type: "weg"}, // Kategorie ausgeblendet: steht trotzdem im Baum
	}
	v := buildITTree(itTreeInput{Cats: cats, Assets: assets, SelID: "a3", Lang: "de"})
	got := strings.Join(areaLeafIDs(v.Nodes), ",")
	if want := "c:server/a1,c:server/a2,c:printer/a3,c:weg/a4"; got != want {
		t.Fatalf("Blätter = %s, erwartet %s", got, want)
	}
	if v.Total != 4 {
		t.Errorf("Total = %d, erwartet 4", v.Total)
	}
	l := v.Nodes[0].Leaves[0]
	if l.Note != "192.0.2.1 · alpha" || l.StatusLabel != "Wartung" || l.URL != "/it/a1" {
		t.Errorf("Blatt a1 = %+v", l)
	}
	if p := v.Nodes[1].Leaves[0]; !p.Active || p.StatusTone != "err" {
		t.Errorf("Blatt a3 (offline, gewählt) = %+v", p)
	}
	off := buildITTree(itTreeInput{Cats: cats, Assets: assets, Net: "offline", Type: "printer", Lang: "de"})
	if got := strings.Join(areaLeafIDs(off.Nodes), ","); got != "c:printer/a3" {
		t.Errorf("nur offline: %s", got)
	}
	if off.Infra != "c:printer" || !off.Nodes[0].Active {
		t.Errorf("Typfilter nicht markiert: %q", off.Infra)
	}
}

func TestBuildMSTreeSystemsAndTypes(t *testing.T) {
	sys := []msSystem{{Code: "QM", Name: "Qualität"}, {Code: "UM", Name: "Umwelt"}}
	docs := []msDocRow{
		{ID: "d1", No: "QM-HB-001", Title: "Handbuch", Type: "handbook", SystemCode: "QM", Version: 2},
		{ID: "d2", No: "QM-PB-001", Title: "Einkauf", Type: "process", SystemCode: "QM", ReadPending: true, Version: 1},
		{ID: "d3", No: "AS-AA-001", Title: "Altes", Type: "instruction", SystemCode: "AS", SystemName: "Arbeitsschutz"},
	}
	v := buildMSTree(msTreeInput{Systems: sys, Docs: docs, Sel: "d2", Lang: "de"})
	got := strings.Join(areaLeafIDs(v.Nodes), ",")
	if want := "s:QM:handbook/d1,s:QM:process/d2,s:AS:instruction/d3"; got != want {
		t.Fatalf("Blätter = %s, erwartet %s", got, want)
	}
	if len(v.Nodes) != 2 || v.Nodes[1].Name != "AS – Arbeitsschutz" {
		t.Errorf("Systeme ohne Dokument fehlen, inaktive mit Dokument stehen hinten: %+v", v.Nodes)
	}
	if l := v.Nodes[0].Children[1].Leaves[0]; !l.Active || l.StatusLabel != "zu lesen" || l.Note != "v1" {
		t.Errorf("Blatt d2 = %+v", l)
	}
	one := buildMSTree(msTreeInput{Systems: sys, Docs: docs[:2], Type: "handbook", System: "QM", Lang: "de"})
	if len(one.Nodes) != 1 || len(one.Nodes[0].Children) != 0 || !one.Nodes[0].Active {
		t.Errorf("mit gewählter Art hängen die Dokumente direkt am System: %+v", one.Nodes)
	}
}

func TestMSViewKeeps(t *testing.T) {
	d := msDocRow{Withdrawn: true}
	if msViewKeeps("", d) || !msViewKeeps("withdrawn", d) {
		t.Error("zurückgezogene Dokumente nur in der Ansicht „Zurückgezogen“")
	}
	if !msViewKeeps("read", msDocRow{ReadPending: true}) || msViewKeeps("review", msDocRow{Open: "draft"}) {
		t.Error("Ansichten lesen/Prüfung falsch")
	}
}

// Menüband: ohne Recht stehen die Tasten grau mit Grund, mit Recht führen sie zum Ziel.
func TestMSPageActsGreyWithoutRight(t *testing.T) {
	b := &BaseData{Lang: "de", NewFrame: true}
	a := msPageActs(nil, b, &MSListData{}, false)
	if w := a.Std.Item[stdNew].Why; !strings.Contains(w, "ms.edit") {
		t.Errorf("Neues Dokument ohne Recht: Grund = %q", w)
	}
	for _, it := range a.Band[0].Items {
		if it.Href != "" || it.Why == "" {
			t.Errorf("%s ohne Recht nicht grau: %+v", it.Key, it)
		}
	}
	a = msPageActs(nil, b, &MSListData{CanEdit: true, CanManage: true}, false)
	if n := a.Std.Item[stdNew]; n.Why != "" || n.Arg != "show:ms-new" {
		t.Errorf("Neues Dokument mit Recht: %+v", n)
	}
	for _, it := range a.Band[0].Items {
		if it.Why != "" || it.Href == "" {
			t.Errorf("%s mit Recht grau: %+v", it.Key, it)
		}
	}
}

// renderArea5bContent: Inhalt einer Vorlage mit den gegebenen Daten (ohne Rahmen).
func renderArea5bContent(t *testing.T, page string, data any) string {
	t.Helper()
	c, err := loadTestTemplates(t).Clone()
	if err != nil {
		t.Fatal(err)
	}
	c = bindLang(c, "de")
	if _, err := c.ParseFiles(filepath.Join("..", "..", "web", "templates", page+".gohtml")); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := c.ExecuteTemplate(&buf, "content", data); err != nil {
		t.Fatalf("%s: %v", page, err)
	}
	return buf.String()
}

// Im neuen Rahmen steht die Überschrift in der Kopfzeile – keine zweite <h1> im Inhalt, und die
// Seitenknöpfe sind ins Menüband gewandert.
func TestArea5bNoSecondHeadingInNewFrame(t *testing.T) {
	for page, data := range area5bNewFrameCases() {
		out := renderArea5bContent(t, page, data)
		if strings.Contains(out, "<h1") {
			t.Errorf("%s: <h1> im neuen Rahmen", page)
		}
	}
	for page, cs := range classicArea5bCases(t) {
		out := renderArea5bContent(t, page, cs[0].data)
		if !strings.Contains(out, "<h1") {
			t.Errorf("%s: klassisch ohne <h1>", page)
		}
	}
}

// area5bNewFrameCases: dieselben Seiten wie im Golden, nur mit NewFrame.
func area5bNewFrameCases() map[string]any {
	nf := BaseData{NewFrame: true}
	itd := ITPageData{BaseData: nf, Stats: map[string]int{}}
	msd := MSListData{BaseData: nf, CanEdit: true, CanManage: true}
	imp := ConnectionsPageData{BaseData: nf, Direction: "import", CanWrite: true}
	exp := ConnectionsPageData{BaseData: nf, Direction: "export", CanWrite: true}
	sy := SyncPageData{BaseData: nf, CanEdit: true}
	return map[string]any{"it": itd, "ms_list": msd, "import": imp, "export": exp, "sync": sy}
}

func TestBuildConnTreeByKind(t *testing.T) {
	conns := []ConnectionView{{ID: "c2", Kind: "mqtt", Name: "b-Broker", Enabled: true}, {ID: "c1", Kind: "mqtt", Name: "A-Broker"},
		{ID: "c3", Kind: "alt", Name: "Altlast", Enabled: true}}
	v := buildConnTree("import", conns, "c1", "de")
	got := strings.Join(areaLeafIDs(v.Nodes), ",")
	if want := "k:mqtt/c1,k:mqtt/c2,k:alt/c3"; got != want {
		t.Fatalf("Blätter = %s, erwartet %s", got, want)
	}
	if l := v.Nodes[0].Leaves[0]; !l.Active || l.StatusLabel != "aus" || l.URL != "/import/connections/c1" {
		t.Errorf("Blatt c1 = %+v", l)
	}
}

func TestBuildSyncTreeByTarget(t *testing.T) {
	rows := []SyncListRow{{ID: "p1", Name: "ERP", Target: "Störmeldung", State: "scharf", StateLabel: "Scharf"},
		{ID: "p2", Name: "Alt", Target: "Ticket", State: "angehalten", LastBad: true}}
	v := buildSyncTree(rows, "p2", "de")
	if got := strings.Join(areaLeafIDs(v.Nodes), ","); got != "t:0/p1,t:1/p2" {
		t.Fatalf("Blätter = %s", got)
	}
	if v.Nodes[0].Name != "Störmeldung" || v.Nodes[0].Leaves[0].StatusTone != "ok" || v.Nodes[1].Leaves[0].StatusTone != "err" {
		t.Errorf("Zielarten/Zustand falsch: %+v", v.Nodes)
	}
}