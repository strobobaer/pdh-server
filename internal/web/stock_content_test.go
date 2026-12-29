package web

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
)

// Inhaltsvorlagen der Lagerseiten im Baum-Modus (Baum und Detail – Paket 2 Material, B6):
// Im neuen Rahmen (BaseData.Stock gesetzt) stehen Titel, Knöpfe und Reiter im Menüband –
// im Inhalt keine zweite <h1>, kein alter Kopf, Suche und Status im Baum; die Ersatzteil-
// Liste klappt die Kurzansicht auf. Klassisch bleibt alles gleich
// (TestClassicStockContentUnchanged) – bis auf das Feld „Abteilung“ am Lagerort.

// stockNewFrame: BaseData des neuen Rahmens mit Lager-Baum.
func stockNewFrame(b *BaseData, page string) {
	b.NewFrame = true
	b.Look = b.Brand.DefaultLook()
	b.Stock = &stockFrame{Page: page, Tree: stockTreeRenderView()}
}

func stockListCase(t *testing.T) InventoryListData {
	t.Helper()
	return classicStockCases(t)["inventory"][0].data.(InventoryListData)
}

func TestStockListNewFrameNoHeadNoSearch(t *testing.T) {
	d := stockListCase(t)
	d.Lagerort = "r1"
	stockNewFrame(&d.BaseData, "parts")
	out := renderFrameForTest(t, "inventory", d)
	if n := len(h1Re.FindAllString(out, -1)); n != 1 || !strings.Contains(out, `<h1 class="ft-title"`) {
		t.Errorf("%d <h1> – erwartet genau eine (ft-title)", n)
	}
	c := workContentRender(t, "inventory", d)
	for _, bad := range []string{`class="rec-head"`, `type="search"`, `<select name="status"`, `href="/inventory/stocktake"><i`, "Ersatzteillager</h1>"} {
		if strings.Contains(c, bad) {
			t.Errorf("Baum-Modus: %q im Inhalt", bad)
		}
	}
	for _, want := range []string{`<input type="hidden" name="q" value="lager">`, `<input type="hidden" name="status" value="low">`,
		`<input type="hidden" name="lagerort" value="r1">`, `<input type="hidden" name="cat" value="Lager">`,
		`class="kpis"`, `class="list-tabs"`, `<a href="/inventory?status=low&q=lager&lagerort=r1"`} {
		if !strings.Contains(c, want) {
			t.Errorf("Baum-Modus: %q fehlt im Inhalt", want)
		}
	}
	// „Teil anlegen“ nach inventory.create (CanCreate), klassisch wie bisher immer da
	if strings.Contains(c, `id="new-part-form"`) {
		t.Error("Baum-Modus: Formular „Teil anlegen“ ohne CanCreate")
	}
	d.CanCreate = true
	if c := workContentRender(t, "inventory", d); !strings.Contains(c, `id="new-part-form"`) {
		t.Error("Baum-Modus: Formular „Teil anlegen“ fehlt mit CanCreate")
	}
	classic := workContentRender(t, "inventory", stockListCase(t))
	for _, want := range []string{`class="rec-head"`, `type="search" name="q"`, `<select name="status"`, `id="new-part-form"`} {
		if !strings.Contains(classic, want) {
			t.Errorf("klassisch: %q fehlt", want)
		}
	}
	if strings.Contains(classic, "lagerort") {
		t.Error("klassisch: Lagerort in den Verweisen")
	}
}

// stockDetailNewFrame: Teil, Lagerort, Lagerbewegungen und Material buchen im neuen Rahmen.
func stockDetailNewFrame(t *testing.T) map[string]any {
	t.Helper()
	cases := classicStockCases(t)
	part := cases["inventory_detail"][0].data.(PartDetailData)
	stockNewFrame(&part.BaseData, "part")
	node := cases["storage_detail"][0].data.(StorageDetailData)
	node.CanEdit, node.CanCreate = true, true
	stockNewFrame(&node.BaseData, "storage-node")
	moves := cases["inventory_movements"][0].data.(MovementsData)
	stockNewFrame(&moves.BaseData, "moves")
	book := MaterialBookData{BaseData: BaseData{Lang: "de", Page: "inventory-book", Title: "Material buchen"},
		Arts: bookArts, Art: "out", CanBook: true, CanMovements: true, Once: "abc"}
	book.NewFrame, book.Look = true, book.Brand.DefaultLook()
	return map[string]any{"inventory_detail": part, "storage_detail": node, "inventory_movements": moves, "inventory_book": book}
}

func TestStockDetailSingleH1(t *testing.T) {
	for page, d := range stockDetailNewFrame(t) {
		out := renderFrameForTest(t, page, d)
		if n := len(h1Re.FindAllString(out, -1)); n != 1 || !strings.Contains(out, `<h1 class="ft-title"`) {
			t.Errorf("%s: %d <h1> – erwartet genau eine (ft-title)", page, n)
		}
	}
	d := stockDetailNewFrame(t)
	part := workContentRender(t, "inventory_detail", d["inventory_detail"])
	head := part[:strings.Index(part, `class="rec-tabs"`)] // Kopf bis zur Reiterleiste
	for _, bad := range []string{`title="Ersatzteilliste"`, `/inventory/labels?part=`, `/inventory/book?teil=`} {
		if strings.Contains(head, bad) {
			t.Errorf("Teil: %q im Detailkopf des neuen Rahmens", bad)
		}
	}
	for _, want := range []string{`<h2 class="wt-dtitle">Kugellager</h2>`, `<div data-rec-field="state">`, `class="rec-tabs"`} {
		if !strings.Contains(part, want) {
			t.Errorf("Teil: %q fehlt", want)
		}
	}
	node := workContentRender(t, "storage_detail", d["storage_detail"])
	for _, bad := range []string{`title="Zurück"`, `/inventory/labels?node=`} {
		if strings.Contains(node[:strings.Index(node, `class="rec-tabs"`)], bad) {
			t.Errorf("Lagerort: %q im Detailkopf des neuen Rahmens", bad)
		}
	}
	if !strings.Contains(node, `<h2 class="wt-dtitle">Regal A</h2>`) {
		t.Error("Lagerort: Detailkopf ohne <h2 class=\"wt-dtitle\">")
	}
	moves := workContentRender(t, "inventory_movements", d["inventory_movements"])
	if strings.Contains(moves, `<select class="form-input" name="lagerort">`) || !strings.Contains(moves, `<input type="hidden" name="lagerort" value="">`) {
		t.Error("Lagerbewegungen: Lagerort-Auswahl im Baum-Modus nicht versteckt")
	}
	book := workContentRender(t, "inventory_book", d["inventory_book"])
	if h1Re.MatchString(book) || !strings.Contains(book, `href="/inventory/movements"`) {
		t.Error("Material buchen: eigene <h1> im neuen Rahmen oder Verweis Lagerbewegungen fehlt")
	}
	// klassisch: <h1>, Zurück und Kopfknöpfe wie bisher
	for page, cs := range classicStockCases(t) {
		if page == "inventory_movements" || page == "storage" {
			continue
		}
		c := workContentRender(t, page, cs[0].data)
		if !h1Re.MatchString(c) || strings.Contains(c, "wt-dtitle") {
			t.Errorf("%s: klassisch ohne <h1> oder mit Baum-Kopf", page)
		}
	}
	book2 := d["inventory_book"].(MaterialBookData)
	book2.NewFrame = false
	if c := workContentRender(t, "inventory_book", book2); !strings.Contains(c, `<h1><i class="ti ti-arrows-exchange-2"`) {
		t.Error("Material buchen: klassisch ohne <h1>")
	}
}

func TestStockRowsBriefInTreeMode(t *testing.T) {
	d := stockListCase(t)
	stockNewFrame(&d.BaseData, "parts")
	out := workContentRender(t, "inventory", d)
	for _, want := range []string{
		`<tr data-wa-row="s1" data-wa-brief="/inventory/s1/brief" data-wa-detail="/inventory/s1" tabindex="0" aria-expanded="false">`,
		`<a class="wa-title-link" href="/inventory/s1">Kugellager</a>`,
		`<table data-list-cols="ersatzteile">`} {
		if !strings.Contains(out, want) {
			t.Errorf("Baum-Modus: %q fehlt", want)
		}
	}
	if strings.Contains(out, "data-rx") {
		t.Error("Baum-Modus: alte Zeilen-Aktionen (data-rx)")
	}
	for _, c := range []string{"hersteller", "lieferant", "bestand", "gezaehlt", "status"} {
		if !strings.Contains(out, `<th data-col="`+c+`"`) || !strings.Contains(out, `<td data-col="`+c+`"`) {
			t.Errorf("Spalte %s ohne data-col an th und td", c)
		}
	}
	if n := strings.Count(out, `<th data-col=`); n != 5 {
		t.Errorf("%d abwählbare Spalten, erwartet 5 (Teil bleibt immer)", n)
	}
	classic := workContentRender(t, "inventory", stockListCase(t))
	if !strings.Contains(classic, `<tr data-rx data-rx-title="Kugellager"`) || strings.Contains(classic, "data-wa-row") ||
		strings.Contains(classic, "data-list-cols") || strings.Contains(classic, "data-col=") {
		t.Error("klassisch: Zeilen verändert")
	}
}

var renderedTabRe = regexp.MustCompile(`<a class="rec-tab" data-tab="([a-z]+)"`)

// renderedTabs: Reiter der Reiterleiste einer gerenderten Seite in ihrer Reihenfolge.
func renderedTabs(t *testing.T, out string) string {
	t.Helper()
	i := strings.Index(out, `<div class="rec-tabs"`)
	if i < 0 {
		t.Fatal(".rec-tabs fehlt")
	}
	b := out[i:]
	b = b[:strings.Index(b, "</div>")]
	var keys []string
	for _, m := range renderedTabRe.FindAllStringSubmatch(b, -1) {
		keys = append(keys, m[1])
	}
	return strings.Join(keys, ",")
}

func workTabKeys(tabs []workTab) string {
	var k []string
	for _, x := range tabs {
		k = append(k, x.Key)
	}
	return strings.Join(k, ",")
}

func TestPartDetailTabsMatchTemplate(t *testing.T) {
	d := stockDetailNewFrame(t)["inventory_detail"].(PartDetailData)
	for _, c := range []struct{ edit, kanban bool }{{true, true}, {false, false}, {true, false}} {
		d.CanEdit, d.CanKanbanView = c.edit, c.kanban
		if got, want := renderedTabs(t, workContentRender(t, "inventory_detail", d)), workTabKeys(partDetailTabs(c.edit, c.kanban)); got != want {
			t.Errorf("Teil (Bearbeiten %v, Kanban %v): Reiter %s, partDetailTabs %s", c.edit, c.kanban, got, want)
		}
	}
}

func TestStorageNodeTabsMatchTemplate(t *testing.T) {
	d := stockDetailNewFrame(t)["storage_detail"].(StorageDetailData)
	// „Werkzeuge“ gibt es nur im neuen Rahmen und nur mit dem Leserecht (toolingTabData.Show).
	ohne := func(tree bool) string {
		return strings.Replace(workTabKeys(storageNodeTabs(tree)), "werkzeuge,", "", 1)
	}
	d.Tooling.Show = true
	if got, want := renderedTabs(t, workContentRender(t, "storage_detail", d)), workTabKeys(storageNodeTabs(true)); got != want {
		t.Errorf("Lagerort im Baum-Modus: Reiter %s, storageNodeTabs %s", got, want)
	}
	d.Tooling.Show = false
	if got, want := renderedTabs(t, workContentRender(t, "storage_detail", d)), ohne(true); got != want {
		t.Errorf("Lagerort ohne Leserecht für Werkzeuge: Reiter %s, erwartet %s", got, want)
	}
	classic := classicStockCases(t)["storage_detail"][0].data
	if got, want := renderedTabs(t, workContentRender(t, "storage_detail", classic)), ohne(false); got != want {
		t.Errorf("Lagerort klassisch: Reiter %s, storageNodeTabs %s", got, want)
	}
	if strings.Contains(workContentRender(t, "storage_detail", classic), `data-pane="edit"`) {
		t.Error("klassisch: Reiter „Bearbeiten“")
	}
}

func TestStorageDeptField(t *testing.T) {
	st := classicStockCases(t)["storage"][0].data.(StoragePageData)
	out := workContentRender(t, "storage", st)
	for _, want := range []string{
		// Neuer Lagerort: ohne Abteilung erlaubt, eigene vorgewählt
		`<select name="department_id" class="form-input"><option value="">– keine (für alle mit Lager-Recht sichtbar) –</option><option value="d1" selected>Instandhaltung</option><option value="d2">Werkzeugbau</option></select>`,
		// Knoten-Formular: jetzige Abteilung, Auswahl aus der Vorlage (storageEditPrep)
		`<select name="department_id" class="form-input" data-current="d1"><option value="d1">(aktuelle Abteilung)</option></select>`,
		`<select name="department_id" class="form-input" data-current=""><option value="">– keine eigene (erbt) –</option></select>`,
		`<template id="storage-dept-opts"><option value="">– keine eigene (erbt) –</option><option value="d1">Instandhaltung</option>`} {
		if !strings.Contains(out, want) {
			t.Errorf("Lagerorte: %q fehlt", want)
		}
	}
	// ohne inventory.create überall: keine Wahl „keine Abteilung“
	st.RootNeedsDept = true
	if out := workContentRender(t, "storage", st); strings.Contains(out, "– keine (für alle mit Lager-Recht sichtbar) –") {
		t.Error("Neuer Lagerort: „keine Abteilung“ trotz RootNeedsDept")
	}
	// storageEditPrep füllt die Auswahl und behält die jetzige Abteilung
	if src := renderFrameForTest(t, "storage", st); !strings.Contains(src, "document.getElementById('storage-dept-opts')") || !strings.Contains(src, "ds.value = cur;") {
		t.Error("storageEditPrep füllt die Abteilung nicht")
	}

	// Lagerort-Seite: Angabe in der Übersicht (beide Rahmen), Feld im Reiter Bearbeiten
	cs := classicStockCases(t)["storage_detail"]
	for _, c := range []struct {
		d    StorageDetailData
		want string
	}{
		{cs[0].data.(StorageDetailData), "Instandhaltung (eigene)"},
		{cs[1].data.(StorageDetailData), "keine – sichtbar für alle mit Lager-Recht"},
	} {
		if out := workContentRender(t, "storage_detail", c.d); !strings.Contains(out, `<div class="rec-l">Abteilung</div><div class="rec-v">`+c.want+`</div>`) {
			t.Errorf("Übersicht ohne „Abteilung: %s“", c.want)
		}
	}
	inh := cs[0].data.(StorageDetailData)
	inh.DeptOwn = ""
	if out := workContentRender(t, "storage_detail", inh); !strings.Contains(out, "Instandhaltung (geerbt)") {
		t.Error("Übersicht: geerbte Abteilung nicht als „geerbt“")
	}
	d := stockDetailNewFrame(t)["storage_detail"].(StorageDetailData)
	d.DeptOptions = []deptOption{{ID: "d2", Name: "Werkzeugbau"}}
	out = workContentRender(t, "storage_detail", d)
	for _, want := range []string{`<select id="sd-dept" name="department_id" class="form-input">`,
		`<option value="">– keine eigene (erbt) –</option>`,
		`<option value="d1" selected>Instandhaltung</option>`, // jetzige, nicht wählbare bleibt stehen
		`<option value="d2">Werkzeugbau</option>`,
		`hx-post="/storage/r1/edit-web"`, `<select id="sd-parent" class="form-input" data-parent-sel>`} {
		if !strings.Contains(out, want) {
			t.Errorf("Reiter Bearbeiten: %q fehlt", want)
		}
	}
	// „Liegt in“ hat keinen Namen, bis man es ändert – sonst verschöbe Speichern den Ort
	if regexp.MustCompile(`<select[^>]*name="parent_id"`).MatchString(out) {
		t.Error("Reiter Bearbeiten: „Liegt in“ schickt die Lage ohne Änderung mit")
	}
	d.CanEdit = false
	if out := workContentRender(t, "storage_detail", d); strings.Contains(out, `id="sd-edit-form"`) || !strings.Contains(out, `data-pane="edit"`) {
		t.Error("Reiter Bearbeiten ohne Recht: Formular da oder Reiter fehlt")
	}
}

// Die Ziele der Tasten im Menüband (stock_ribbon.go) gibt es in Vorlagen und Skripten.
func TestStockRibbonTargetsExist(t *testing.T) {
	hrefs, shows := map[string]bool{}, map[string]bool{}
	for _, c := range srCases {
		sb := srBase(c.page, c.sel, true, 0)
		pa := pageActions(sb)
		for _, g := range append(pa.Band, ribbonGroup{Items: stdBar(sb, pa.Std)}) {
			for _, it := range g.Items {
				if it.Href != "" {
					hrefs[it.Href] = true
				}
				if strings.HasPrefix(it.Arg, "show:") {
					shows[strings.TrimPrefix(it.Arg, "show:")] = true
				}
				if it.Action == "show" {
					shows[it.Arg] = true
				}
			}
		}
	}
	has := func(sub string) bool {
		for h := range hrefs {
			if strings.Contains(h, sub) {
				return true
			}
		}
		return false
	}
	for _, h := range []string{"/inventory?neu=1", "/inventory/stocktake", "?tab=edit#new-child"} {
		if !has(h) {
			t.Errorf("Menüband: Ziel %q nicht mehr im Band – Test anpassen", h)
		}
	}
	for _, id := range []string{"new-part-form", "new-root"} {
		if !shows[id] {
			t.Errorf("Menüband: show %q fehlt", id)
		}
	}

	// ?neu=1 und die ältere Adresse /inventory#inventur (führt zur Seite „Inventur“)
	list := stockListCase(t)
	stockNewFrame(&list.BaseData, "parts")
	list.CanCreate = true
	page := renderFrameForTest(t, "inventory", list)
	for _, want := range []string{`id="new-part-form"`, `location.hash==='#inventur'`, `location.replace('/inventory/stocktake')`, `q.get('neu')==='1'`, "inventoryDeepLinks"} {
		if !strings.Contains(page, want) {
			t.Errorf("Ersatzteile: %q fehlt", want)
		}
	}

	// /storage?neu=1 (NewOpen) und ?kopieren=<id> (CopyNode)
	st := classicStockCases(t)["storage"][0].data.(StoragePageData)
	stockNewFrame(&st.BaseData, "storage")
	if out := workContentRender(t, "storage", st); !strings.Contains(out, `<div id="new-root" style="display:none"`) || !strings.Contains(out, `<div id="storage-copy" style="display:none"`) {
		t.Error("Lagerorte: Karten ohne Parameter offen")
	}
	st.NewOpen = true
	regal := st.Tree[0].Children[0]
	st.CopyNode = &regal
	out := workContentRender(t, "storage", st)
	for _, want := range []string{`<div id="new-root" style="display:block"`, `<div id="storage-copy" style="display:block"`,
		`<span id="sc-title">„Regal A“ kopieren</span>`, `<form method="post" id="storage-copy-form" action="/storage/r1/copy">`,
		`name="c_prefix" class="form-input" placeholder="z. B. Fach " value="Regal A (Kopie)"`,
		`<option value="" data-depth="-1" hidden disabled>– als neuer Lagerort –</option>`,
		`<option value="l1" data-depth="0" selected>Hauptlager</option>`,
		`<option value="r1" data-depth="1" hidden disabled>Hauptlager › Regal A</option>`,
		`<option value="f1" data-depth="2" hidden disabled>`} {
		if !strings.Contains(out, want) {
			t.Errorf("Lagerorte mit Karte: %q fehlt", want)
		}
	}
	// Baum-Modus: Kennzahlen statt Kopf, kein alter Knotenbaum
	for _, bad := range []string{"Lagerverwaltung</h1>", `class="storage-node`, `data-tree-move="/storage/"`} {
		if strings.Contains(out, bad) {
			t.Errorf("Lagerorte im Baum-Modus: %q im Inhalt", bad)
		}
	}
	if !strings.Contains(out, `class="kpis"`) {
		t.Error("Lagerorte im Baum-Modus: Kennzahlen fehlen")
	}
	if src := renderFrameForTest(t, "storage", st); !strings.Contains(src, "storageCopyUpd = pdhRangeBind(f)") || !strings.Contains(src, "searchParams.delete('kopieren')") {
		t.Error("Lagerorte: Kopieren-Karte nicht gebunden oder Parameter bleibt")
	}

	// /storage/{id}?tab=edit#new-child
	d := stockDetailNewFrame(t)["storage_detail"].(StorageDetailData)
	if out := workContentRender(t, "storage_detail", d); !strings.Contains(out, `<div class="card" id="new-child">`) ||
		!strings.Contains(out, `hx-post="/storage/r1/children-web"`) || !strings.Contains(out, `<option value="fach">Fach</option>`) ||
		strings.Contains(out, `<option value="regal">`) {
		t.Error("Lagerort: „Unterort anlegen“ (#new-child) fehlt oder bietet falsche Arten")
	}
	d.CanCreate = false
	if out := workContentRender(t, "storage_detail", d); !strings.Contains(out, `id="new-child"`) || strings.Contains(out, "children-web") {
		t.Error("Lagerort ohne Anlege-Recht: Anker fehlt oder Formular da")
	}

	// /storage/{id}?verschieben=1
	js := uiFile(t, "pdh-tree.js")
	for _, want := range []string{"searchParams.get('verschieben') === '1'", "window.pdhTreeMoveTo(mvNode)", "searchParams.delete('verschieben')"} {
		if !strings.Contains(js, want) {
			t.Errorf("pdh-tree.js ohne %q", want)
		}
	}
}

func TestTreeJSNodeFilter(t *testing.T) {
	js := uiFile(t, "pdh-tree.js")
	for _, want := range []string{"getAttribute('data-wt-filter') === 'nodes'", "function ownName(li)",
		"norm(ownName(li)).indexOf(q) < 0 && !li.querySelector('.wt-node:not([hidden]), .wt-leaf:not([hidden])')",
		"e.key === 'Enter' && localOnly) e.preventDefault()"} {
		if !strings.Contains(js, want) {
			t.Errorf("pdh-tree.js ohne %q", want)
		}
	}
	// Vorgänge filtern weiter nach Blättern
	if !strings.Contains(js, "else li.hidden = !!q && !li.querySelector('.wt-leaf:not([hidden])');") {
		t.Error("Filter nach Blättern (Vorgänge) verändert")
	}
	// der Baum kennt den Modus über data-wt-filter
	v := stockTreeRenderView()
	out := renderTreeForTest(t, v)
	if !strings.Contains(out, `data-wt-filter="nodes"`) {
		t.Error("Lager-Baum ohne data-wt-filter=\"nodes\"")
	}
}

func TestTreeDragScrollsContainer(t *testing.T) {
	js := uiFile(t, "pdh-tree-drag.js")
	for _, want := range []string{"function scrollerOf(el)", "window.getComputedStyle(x).overflowY", "x.scrollHeight > x.clientHeight",
		"scroller: scrollerOf(root)", "box.scrollTop -= 12", "box.scrollTop += 12", "window.scrollBy(0, -12)"} {
		if !strings.Contains(js, want) {
			t.Errorf("pdh-tree-drag.js ohne %q", want)
		}
	}
}

// renderTreeForTest: nur der Baum (widgets/work_tree.gohtml).
func renderTreeForTest(t *testing.T, v *treeView) string {
	t.Helper()
	var b strings.Builder
	if err := loadTestTemplates(t).ExecuteTemplate(&b, "work-tree", v); err != nil {
		t.Fatal(fmt.Errorf("work-tree: %w", err))
	}
	return b.String()
}
