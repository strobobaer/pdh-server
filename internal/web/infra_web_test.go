package web

import (
	"net/url"
	"os"
	"strings"
	"testing"
)

func TestInfraDetailRender(t *testing.T) {
	tmpl := loadTestTemplates(t)
	d := InfraDetailData{
		Node:          InfraNodeView{ID: "n1", Name: "Presse 3", Type: "plant", TypeLabel: "Anlage", Model: "HP-400", Description: "Hydraulik", InstalledAt: "2021-04-01", ParentID: "h1"},
		Types:         infraTypes,
		ParentPath:    "Werk › Halle A",
		ParentExclude: []string{"n1", "c1"},
		Message:       "Stammdaten gespeichert",
	}
	d.CanEditInfra = true
	out := renderPage(t, tmpl, "infra_detail", d)
	checkTabs(t, "infra_detail", out, "overview", "master", "events", "fields", "docs", "links", "history")
	for _, want := range []string{
		`action="/infrastructure/n1/edit"`, `value="HP-400"`, ">Hydraulik</textarea>", `value="2021-04-01"`,
		`<option value="plant" selected>`, "01.04.2021", "Stammdaten gespeichert",
		// Übergeordnet über den Infra-Picker, vorbelegt; das Element selbst und seine Unteranlagen ausgeblendet
		`id="infra-edit-parent-id" name="parent_id" value="h1" data-initial="h1"`, `name="parent_from" value="h1"`, "Werk › Halle A",
		`#infra-parent-pick [data-infra-node="n1"],#infra-parent-pick [data-infra-node="c1"]{display:none}`,
		`<input type="hidden" name="from" value="detail">`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("Detailseite ohne %q", want)
		}
	}
	if strings.Contains(out, `<select name="parent_id"`) {
		t.Error("Übergeordnet noch als lange Auswahlliste statt Infra-Picker")
	}
	if strings.Contains(out, "hx-post=\"/infrastructure\"") || strings.Contains(out, `hx-post="/infrastructure/n1/edit"`) {
		t.Error("Anlegen/Speichern sollen ohne htmx-Austausch laufen")
	}

	// ohne Bearbeitungsrecht: kein Stammdaten-Reiter, kein Formular
	d.CanEditInfra = false
	out = renderPage(t, tmpl, "infra_detail", d)
	checkTabs(t, "infra_detail (lesen)", out, "overview", "events", "fields", "docs", "links", "history")
	if strings.Contains(out, `data-pane="master"`) || strings.Contains(out, `id="add-child"`) {
		t.Error("ohne Berechtigung keine Bearbeitungsformulare")
	}
}

// Die Zählzeile zählt nur den Baum, den die Person sieht – eine verborgene Unteranlage (Anlage im
// Bau, fremde Abteilung) darf die Zahl nicht erhöhen.
func TestInfraTypeCountsVisibleOnly(t *testing.T) {
	visible := []InfraNodeView{
		{ID: "h", Name: "Halle A", Type: "building", Children: []InfraNodeView{
			{ID: "l1", Name: "Linie 1", Type: "line"},
		}},
	}
	got := infraTypeCounts(flattenNodes(visible, "", ""))
	if got["building"] != 1 || got["line"] != 1 || got["plant"] != 0 {
		t.Fatalf("Zählung = %v, erwartet 1 Gebäude, 1 Linie, 0 Anlagen", got)
	}
}

func TestInfraFlattenAndSort(t *testing.T) {
	tree := []InfraNodeView{
		{ID: "d", Name: "Kompressor", Type: "device"},
		{ID: "h", Name: "Halle A", Type: "building", Children: []InfraNodeView{
			{ID: "l", Name: "Linie 1", Type: "line", Children: []InfraNodeView{{ID: "p", Name: "Presse", Type: "plant"}}},
		}},
	}
	sortInfraNodes(tree)
	if tree[0].ID != "h" {
		t.Fatalf("Gebäude zuerst erwartet, erhalten %q", tree[0].ID)
	}
	all := flattenNodes(tree, "", "")
	if len(all) != 4 || all[2].Path != "Halle A › Linie 1 › Presse" {
		t.Errorf("Pfade falsch: %+v", all)
	}
	// als Übergeordnetes weder das Element selbst noch seine Unteranlagen
	for _, n := range flattenNodes(tree, "", "l") {
		if n.ID == "l" || n.ID == "p" {
			t.Errorf("%q darf nicht als Übergeordnetes angeboten werden", n.ID)
		}
	}
	if _, ok := infraTypeOf("plant"); !ok {
		t.Error("Typ plant unbekannt")
	}
	if _, ok := infraTypeOf("halle"); ok {
		t.Error("ungültiger Typ akzeptiert")
	}
	if got := (InfraNodeView{InstalledAt: "2021-04-01"}).InstalledLabel(); got != "01.04.2021" {
		t.Errorf("InstalledLabel = %q", got)
	}
}

func TestFaultTicketPendingNotice(t *testing.T) {
	tmpl := loadTestTemplates(t)
	d := FaultDetailData{Fault: FaultDetailView{ID: "f1", Title: "Band steht", TicketPending: true}}
	if !strings.Contains(renderPage(t, tmpl, "fault_detail", d), "Ticket wird angelegt, sobald die Störung") {
		t.Error("Hinweis „Ticket wartet auf Zuweisung“ fehlt")
	}
	d.Fault.TicketPending = false
	if strings.Contains(renderPage(t, tmpl, "fault_detail", d), "Ticket wird angelegt, sobald") {
		t.Error("Hinweis ohne Vormerkung")
	}
}

// Übersicht: Hinzufügen, Sammelanlegen und Kopieren wählen das Übergeordnete über den Infra-Picker
func TestInfraParentPickersRender(t *testing.T) {
	tmpl := loadTestTemplates(t)
	d := InfraPageData{Types: infraTypes, AllNodes: []InfraNodeView{{ID: "i1", Name: "Halle", Path: "Werk › Halle"}},
		Tree: []InfraNodeView{{ID: "i1", Name: "Halle", Type: "building"}}}
	d.CanEditInfra = true
	out := renderPage(t, tmpl, "infrastructure", d)
	mustContain(t, "Infrastruktur", out,
		`id="nn-parent-id" name="parent_id"`, `data-target="nn-parent-id"`,
		`id="ib-parent-id" name="parent_id"`, `data-target="ib-parent-id"`,
		`id="ic-target-id" name="target_id"`, `data-target="ic-target-id"`, `id="ic-target-exclude"`,
		`setParentPicker('nn-parent-id', parentId)`, `"i1": "Werk › Halle"`, "Leer lassen = oberste Ebene")
	for _, bad := range []string{`<select name="parent_id"`, `<select name="target_id"`} {
		if strings.Contains(out, bad) {
			t.Errorf("noch lange Auswahlliste: %s", bad)
		}
	}
}

func TestInfraDetailMachineTabs(t *testing.T) {
	tmpl := loadTestTemplates(t)
	base := InfraDetailData{
		Node:  InfraNodeView{ID: "n1", Name: "Transporter", Type: "vehicle", TypeLabel: "Fahrzeug"},
		Types: infraTypes,
	}
	base.CanEditInfra = true
	hidden := base
	hidden.HideMachineTabs = true
	out := renderPage(t, tmpl, "infra_detail", hidden)
	for _, bad := range []string{`data-tab="easy"`, `data-tab="setup"`, `data-tab="downtime"`, `data-pane="setup"`, `data-pane="easy"`, `data-pane="downtime"`} {
		if strings.Contains(out, bad) {
			t.Errorf("Fahrzeug zeigt Maschinen-Reiter: %s", bad)
		}
	}
	plant := base
	plant.Node.Type = "plant"
	out = renderPage(t, tmpl, "infra_detail", plant)
	for _, want := range []string{`data-tab="easy"`, `data-tab="setup"`, `data-tab="downtime"`} {
		if !strings.Contains(out, want) {
			t.Errorf("Anlage ohne Reiter %s", want)
		}
	}
	if !infraDetailHideTabs("vehicle") || infraDetailHideTabs("plant") || infraDetailHideTabs("") {
		t.Error("infraDetailHideTabs falsch")
	}
}

func TestInfrastructureNewPrefill(t *testing.T) {
	tmpl := loadTestTemplates(t)
	const pid = "11111111-1111-1111-1111-111111111111"
	d := InfraPageData{Types: infraTypes, NewType: "vehicle", NewParent: pid}
	d.CanEditInfra = true
	out := renderPage(t, tmpl, "infrastructure", d)
	mustContain(t, "Infrastruktur", out, `<option value="vehicle" selected>`, `openNewNode("`+pid+`")`)
	d.NewType, d.NewParent = "", ""
	out = renderPage(t, tmpl, "infrastructure", d)
	if strings.Contains(out, `value="vehicle" selected>`) {
		t.Error("Typ ohne ?new= vorbelegt")
	}
	if strings.Contains(out, "DOMContentLoaded',function(){openNewNode") {
		t.Error("Formular ohne ?new= geöffnet")
	}
}

// „Neues Gerät“ unter Betriebsmittel öffnet das Formular mit den Arten des Bereichs, ohne Vorauswahl.
func TestEquipmentNewForm(t *testing.T) {
	d := InfraPageData{Types: infraTypes, NewEquipment: true, NewTypes: equipmentNewTypes()}
	d.CanEditInfra = true
	out := renderPage(t, loadTestTemplates(t), "infrastructure", d)
	mustContain(t, "Neues Gerät", out, `<option value="">– Art wählen –</option>`, `<option value="vehicle">`, `<option value="hose">`, `<option value="building">`, `openNewNode("")`)
	form := out[strings.Index(out, `id="new-node-form"`):]
	if form = form[:strings.Index(form, "</form>")]; strings.Contains(form, `value="plant"`) {
		t.Error("Maschinen gehören nicht zu den Betriebsmitteln")
	}
	for _, f := range []string{"equipment_web.go", "equipment_capture.go"} {
		if b, _ := os.ReadFile(f); !strings.Contains(string(b), "Href: equipmentNewURL") {
			t.Errorf("%s: „Neues Gerät“ öffnet nicht das Formular", f)
		}
	}
}

func TestInfraNewQuery(t *testing.T) {
	const pid = "11111111-1111-1111-1111-111111111111"
	none := func(string) bool { return false }
	all := func(string) bool { return true }
	if typ, p := infraNewFromQuery(url.Values{"new": {"vehicle"}, "parent": {"kein-uuid"}}, all); typ != "vehicle" || p != "" {
		t.Errorf("kein UUID: %q %q", typ, p)
	}
	if typ, p := infraNewFromQuery(url.Values{"new": {"halle"}, "parent": {pid}}, all); typ != "" || p != "" {
		t.Errorf("unbekannter Typ: %q %q", typ, p)
	}
	if _, p := infraNewFromQuery(url.Values{"new": {"vehicle"}, "parent": {pid}}, none); p != "" {
		t.Errorf("unsichtbarer Knoten übernommen: %q", p)
	}
	if typ, p := infraNewFromQuery(url.Values{"new": {"vehicle"}, "parent": {pid}}, all); typ != "vehicle" || p != pid {
		t.Errorf("sichtbarer Knoten: %q %q", typ, p)
	}
}
