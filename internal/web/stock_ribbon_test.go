package web

import (
	"net/url"
	"strings"
	"testing"
)

// Menüband der Lagerseiten (Baum und Detail – Paket 2 Material, B5, stock_ribbon.go).

const srPart = "01900000-0000-7000-8000-0000000000aa"
const srNode = "01900000-0000-7000-8000-0000000000bb"

// srBase: BaseData einer Lagerseite im neuen Rahmen; all = alle Rechte, sonst keine.
func srBase(page string, sel stockSel, all bool, stock int) *BaseData {
	can := func(string) bool { return all }
	acts := buildStockActs(stockActInput{Page: page, Sel: sel, Lang: "de", Can: can, Anywhere: can, CanNode: can,
		NodeStock: stock, BookOK: true, SeeMoves: all, SeeOrder: all})
	b := &BaseData{Lang: "de", Page: "inventory", NewFrame: true, navCan: can, reqQuery: url.Values{}}
	b.Stock = &stockFrame{Page: page, Sel: sel, NodeName: "Regal A", NodeStock: stock, Acts: acts, ListQuery: url.Values{"cat": {"Lager"}, "q": {"x"}}, CanKanban: all}
	switch page {
	case "part":
		b.Stock.Tabs = partDetailTabs(all, all)
	case "storage-node":
		b.Stock.Tabs = storageNodeTabs(true)
	}
	return b
}

type srCase struct {
	page string
	sel  stockSel
	want string
}

var srCases = []srCase{
	{"parts", stockSel{}, "Neu,Buchen,Ersatzteil,Reiter,Ansichten,Liste"},
	{"parts", stockSel{OpenID: srPart}, "Neu,Buchen,Ersatzteil,Reiter,Ansichten,Liste"},
	{"part", stockSel{PartID: srPart}, "Neu,Buchen,Ersatzteil,Reiter,Ansichten"},
	{"storage", stockSel{}, "Neu,Buchen,Lagerort,Ansichten"},
	{"storage-node", stockSel{NodeID: srNode}, "Neu,Buchen,Reiter,Lagerort,Ansichten"},
	{"moves", stockSel{}, "Neu,Buchen,Ansichten,Liste,Ansichten"},
}

func TestStockRibbonGroups(t *testing.T) {
	for _, c := range srCases {
		for _, all := range []bool{true, false} {
			got := strings.Join(wrGroupLabels(pageActions(srBase(c.page, c.sel, all, 0))), ",")
			if got != c.want {
				t.Errorf("%s (alle Rechte %v): Gruppen %s, erwartet %s", c.page, all, got, c.want)
			}
		}
	}
	a := pageActions(srBase("parts", stockSel{}, true, 0))
	for g, want := range map[string]string{
		"Neu":        "stock-new-part,stock-new-node,stock-bulk",
		"Buchen":     "stock-book,stock-transfer,stock-stocktake,stock-labels",
		"Ersatzteil": "part-open,part-edit,part-book,part-buy,part-state",
		"Ansichten":  "view-parts,view-storage,view-moves,view-order",
	} {
		if got := wrItemKeys(wrGroupItems(a, g)); got != want {
			t.Errorf("Gruppe %s: %s, erwartet %s", g, got, want)
		}
	}
	if len(a.Start) != 1 || a.Start[0].Key != "stock-book" {
		t.Errorf("Start: %+v", a.Start)
	}
}

// Jede Taste ist für alle da: gleiche Schlüssel mit und ohne Rechte; ohne Recht grau mit Grund.
func TestStockRibbonEveryButtonPresent(t *testing.T) {
	for _, c := range srCases {
		all := pageActions(srBase(c.page, c.sel, true, 0))
		none := pageActions(srBase(c.page, c.sel, false, 0))
		if len(all.Band) != len(none.Band) {
			t.Fatalf("%s: %d bzw. %d Gruppen", c.page, len(all.Band), len(none.Band))
		}
		for i := range all.Band {
			if wrItemKeys(all.Band[i].Items) != wrItemKeys(none.Band[i].Items) {
				t.Errorf("%s/%s: Tasten %s bzw. %s", c.page, all.Band[i].Label, wrItemKeys(all.Band[i].Items), wrItemKeys(none.Band[i].Items))
			}
			for _, it := range all.Band[i].Items {
				// grau bleibt nur, was ohne Auswahl nicht geht
				if it.Why != "" && !strings.HasPrefix(it.Why, "Erst ") {
					t.Errorf("%s/%s: %s mit allen Rechten grau: %s", c.page, all.Band[i].Label, it.Key, it.Why)
				}
			}
		}
		// ohne Rechte: alles, was ein Recht braucht, grau – mindestens Neu und Buchen
		for _, g := range []string{"Neu", "Buchen"} {
			for _, it := range wrGroupItems(none, g) {
				if it.Why == "" {
					t.Errorf("%s/%s: %s ohne Recht nicht grau", c.page, g, it.Key)
				}
				out := renderRibbonItem(t, it)
				if !strings.Contains(out, `aria-disabled="true"`) || !strings.Contains(out, `title="`) {
					t.Errorf("%s: %s ohne aria-disabled/title: %s", c.page, it.Key, out)
				}
			}
		}
	}
}

// Umbuchen: öffnet die Seite mit Teil und Ort der Auswahl; ohne Recht grau mit Grund.
func TestStockRibbonTransfer(t *testing.T) {
	for _, c := range []struct {
		page string
		sel  stockSel
		href string
	}{
		{"parts", stockSel{}, "/inventory/transfer"},
		{"parts", stockSel{NodeID: stockTreeNoneID}, "/inventory/transfer"},
		{"parts", stockSel{OpenID: srPart, NodeID: srNode}, "/inventory/transfer?loc=" + srNode + "&teil=" + srPart},
		{"part", stockSel{PartID: srPart}, "/inventory/transfer?teil=" + srPart},
		{"storage-node", stockSel{NodeID: srNode}, "/inventory/transfer?loc=" + srNode},
	} {
		it, ok := wrItemByKey(wrGroupItems(pageActions(srBase(c.page, c.sel, true, 0)), "Buchen"), "stock-transfer")
		if !ok || it.Why != "" || it.Href != c.href {
			t.Errorf("%s %+v: %+v, erwartet %s", c.page, c.sel, it, c.href)
		}
		it, _ = wrItemByKey(wrGroupItems(pageActions(srBase(c.page, c.sel, false, 0)), "Buchen"), "stock-transfer")
		if it.Why != "Dafür fehlt das Recht ‚inventory.book‘." || strings.Contains(renderRibbonItem(t, it), "href=") {
			t.Errorf("%s ohne Recht: %+v", c.page, it)
		}
	}
}

func TestStockRibbonNodeDeleteGreyWithStock(t *testing.T) {
	sel := stockSel{NodeID: srNode}
	ok, _ := wrItemByKey(wrGroupItems(pageActions(srBase("storage-node", sel, true, 0)), "Lagerort"), "node-delete")
	if ok.Why != "" || ok.Action != "rec-post" || ok.Arg != "/storage/"+srNode+"/delete-web" {
		t.Errorf("Löschen ohne Bestand: %+v", ok)
	}
	if ok.Confirm != "„Regal A“ löschen? Geht nur ohne Bestand." {
		t.Errorf("Rückfrage: %q", ok.Confirm)
	}
	grey, _ := wrItemByKey(wrGroupItems(pageActions(srBase("storage-node", sel, true, 3)), "Lagerort"), "node-delete")
	if !strings.Contains(grey.Why, "Bestand") {
		t.Errorf("Löschen mit Bestand: %+v", grey)
	}
	if out := renderRibbonItem(t, ok); !strings.Contains(out, `data-ribbon-confirm="„Regal A“ löschen? Geht nur ohne Bestand."`) {
		t.Errorf("data-ribbon-confirm fehlt: %s", out)
	}
}

// Ohne Stock (klassischer Rahmen, kein Baum): Lagerbewegungen wie bisher, kein Lager-Band.
func TestStockRibbonOnlyWithStock(t *testing.T) {
	b := &BaseData{Lang: "de", Page: "inventory-movements", navCan: func(string) bool { return true }, reqQuery: url.Values{}}
	if got := strings.Join(wrGroupLabels(pageActions(b)), ","); got != "Liste,Ansichten" {
		t.Errorf("Lagerbewegungen ohne Stock: %s", got)
	}
	b.Page = "book"
	for _, g := range pageActions(b).Band {
		if g.Label == "Buchen" || g.Label == "Ersatzteil" {
			t.Errorf("Material buchen ohne Stock mit Gruppe %s", g.Label)
		}
	}
	b.Stock = srBase("moves", stockSel{}, true, 0).Stock
	if got := strings.Join(wrGroupLabels(pageActions(b)), ","); got != "Neu,Buchen,Ansichten,Liste,Ansichten" {
		t.Errorf("Lagerbewegungen mit Stock: %s", got)
	}
}

// Ohne Reiter des Bereichs trägt eine Lagerseite das Band als eigenen Reiter.
func TestStockRibbonFallbackTab(t *testing.T) {
	b := srBase("parts", stockSel{}, true, 0)
	var page *ribbonTab
	tabs := ribbonFor(b)
	for i := range tabs {
		if tabs[i].Page {
			page = &tabs[i]
		}
	}
	if page == nil || page.Key != "seite" || !page.Selected || len(page.Groups) == 0 || page.Label != "Lager" {
		t.Fatalf("Ersatz-Reiter: %+v", page)
	}
}

func TestStockRibbonLinks(t *testing.T) {
	// Liste: neues Teil per show, Lagerort als Link; Etikett der Liste mit Filter
	a := pageActions(srBase("parts", stockSel{}, true, 0))
	np, _ := wrItemByKey(wrGroupItems(a, "Neu"), "stock-new-part")
	nn, _ := wrItemByKey(wrGroupItems(a, "Neu"), "stock-new-node")
	if np.Action != "show" || np.Arg != "new-part-form" || nn.Href != "/storage?neu=1" {
		t.Errorf("Neu: %+v %+v", np, nn)
	}
	lab, _ := wrItemByKey(wrGroupItems(a, "Buchen"), "stock-labels")
	if !lab.Blank || !strings.HasPrefix(lab.Href, "/inventory/labels?") || !strings.Contains(lab.Href, "list=1") || !strings.Contains(lab.Href, "cat=Lager") {
		t.Errorf("Etikett der Liste: %+v", lab)
	}
	st, _ := wrItemByKey(wrGroupItems(a, "Buchen"), "stock-stocktake")
	if st.Action != "stocktake" {
		t.Errorf("Inventur: %+v", st)
	}
	// Lagerorte-Seite: neuer Lagerort per show; Sammelanlegen mit open
	a = pageActions(srBase("storage", stockSel{NodeID: srNode}, true, 0))
	nn, _ = wrItemByKey(wrGroupItems(a, "Neu"), "stock-new-node")
	bk, _ := wrItemByKey(wrGroupItems(a, "Neu"), "stock-bulk")
	mv, _ := wrItemByKey(wrGroupItems(a, "Lagerort"), "node-move")
	if nn.Action != "show" || nn.Arg != "new-root" || !strings.Contains(bk.Href, "bulk=1") || !strings.Contains(bk.Href, "open="+srNode) ||
		mv.Action != "tree-move" || mv.Arg != srNode {
		t.Errorf("Lagerorte: %+v %+v %+v", nn, bk, mv)
	}
	// Teil-Detail: Bearbeiten als Reiter, Material buchen mit Teil
	a = pageActions(srBase("part", stockSel{PartID: srPart}, true, 0))
	ed, _ := wrItemByKey(wrGroupItems(a, "Ersatzteil"), "part-edit")
	buy, _ := wrItemByKey(wrGroupItems(a, "Ersatzteil"), "part-buy")
	stt, _ := wrItemByKey(wrGroupItems(a, "Ersatzteil"), "part-state")
	bk, _ = wrItemByKey(wrGroupItems(a, "Buchen"), "stock-book")
	if ed.Action != "rec-tab" || ed.Arg != "master" || buy.Arg != "purchasing" || stt.Action != "rec-focus" || stt.Arg != "state" ||
		bk.Href != "/inventory/book?teil="+srPart {
		t.Errorf("Teil: %+v %+v %+v %+v", ed, buy, stt, bk)
	}
	if _, has := wrItemByKey(wrGroupItems(a, "Ersatzteil"), "part-open"); has {
		t.Error("„Öffnen“ nur in der Liste")
	}
	// aufgeklappte Zeile der Liste: Reiter als Links
	a = pageActions(srBase("parts", stockSel{OpenID: srPart}, true, 0))
	for _, it := range wrGroupItems(a, "Reiter") {
		if it.Action != "" || !strings.HasPrefix(it.Href, "/inventory/"+srPart+"?tab=") {
			t.Errorf("Reiter in der Liste: %+v", it)
		}
	}
	// Lagerbewegungen: Ansicht gewählt, lagerort bleibt
	b := srBase("moves", stockSel{}, true, 0)
	b.Stock.ListQuery = url.Values{"lagerort": {srNode}}
	for _, it := range wrGroupItems(pageActions(b), "Ansichten")[:4] {
		switch it.Key {
		case "view-moves":
			if !it.On {
				t.Error("Lagerbewegungen nicht gewählt")
			}
		case "view-parts":
			if it.Href != "/inventory?lagerort="+srNode {
				t.Errorf("lagerort geht verloren: %s", it.Href)
			}
		}
	}
}

func TestRibbonConfirmAttr(t *testing.T) {
	out := renderRibbonItem(t, ribbonItem{Key: "d", Label: "Löschen", Icon: "ti-trash", Action: "rec-post", Arg: "/x/delete-web", Confirm: `"A" löschen?`})
	if !strings.Contains(out, `data-ribbon-confirm="&#34;A&#34; löschen?"`) {
		t.Errorf("Rückfrage nicht maskiert/ausgegeben: %s", out)
	}
	if plain := renderRibbonItem(t, ribbonItem{Key: "d", Label: "Löschen", Icon: "ti-trash", Action: "rec-post", Arg: "/x"}); strings.Contains(plain, "data-ribbon-confirm") {
		t.Errorf("Rückfrage ohne Text: %s", plain)
	}
}

func TestRibbonActionsStock(t *testing.T) {
	known := map[string]bool{}
	for _, a := range ribbonActions {
		known[a] = true
	}
	js := uiFile(t, "pdh-frame.js")
	for _, a := range []string{"show", "stocktake", "tree-move"} {
		if !known[a] {
			t.Errorf("%q fehlt in ribbonActions", a)
		}
		if !strings.Contains(js, "'"+a+"': function") {
			t.Errorf("pdh-frame.js kennt die Aktion %q nicht", a)
		}
	}
	for _, want := range []string{"window.openStocktakeModal()", "window.pdhTreeMoveTo(b)", "data-tree-id", "function showEl(id)",
		"window.pdhFrame.run(act.dataset.ribbonAction, act.dataset.ribbonArg || '', act)", "dataset.ribbonConfirm"} {
		if !strings.Contains(js, want) {
			t.Errorf("pdh-frame.js ohne %q", want)
		}
	}
}

func TestRecPostKeepsDefaultQuestion(t *testing.T) {
	js := uiFile(t, "pdh-frame.js")
	if !strings.Contains(js, "window.confirm(question || T('Vorgang endgültig löschen?'))") {
		t.Error("recPost fällt ohne Rückfrage nicht auf die Standardfrage zurück")
	}
	if !strings.Contains(actionBody(t, js, "rec-post"), "recPost(arg") {
		t.Error("rec-post ruft recPost nicht")
	}
}
