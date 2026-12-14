package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/users"
	"pdh/internal/modules/inventory"
)

// Seiten „Inventur“ (stock_stocktake.go, 0.82.103) – ohne Datenbank.

func TestStocktakeNav(t *testing.T) {
	d, ok := navDefByKey("inventory-stocktake")
	if !ok || d.Href != "/inventory/stocktake" {
		t.Fatalf("Menüeintrag: %+v", d)
	}
	for _, c := range []struct {
		perm   string
		system bool
		want   bool
	}{{"inventory.book", false, true}, {"inventory.correct", false, false}, {"inventory.book", true, false}} {
		if got := d.show(&BaseData{IsSystemUser: c.system, navCan: func(p string) bool { return p == c.perm }}); got != c.want {
			t.Errorf("Menüeintrag mit %s, Terminal %v: %v", c.perm, c.system, got)
		}
	}
	for _, a := range navAreaDefs {
		if a.Key == "material" && !strings.Contains(strings.Join(a.Items, ","), "inventory-book,inventory-transfer,inventory-stocktake") {
			t.Errorf("Bereich Material: %v", a.Items)
		}
	}
	for _, p := range []string{"/inventory/stocktake", "/inventory/stocktake/" + srPart} {
		want := tplAktion
		if p == "/inventory/stocktake" {
			want = tplListe // Übersicht: Reiter, Filter, Export
		}
		if tpl, _ := templateForRequest(p, "inventory-stocktake"); tpl != want {
			t.Errorf("%s: Vorlage %s", p, tpl)
		}
	}
}

func TestStocktakeRibbon(t *testing.T) {
	known := map[string]bool{}
	for _, a := range ribbonActions {
		known[a] = true
	}
	js := uiFile(t, "pdh-frame.js")
	view := func(p string) bool { return p == "inventory.view" }
	ok, no := workAct{OK: true}, workAct{Why: "Dafür fehlt das Recht ‚X‘."}
	for name, c := range map[string]struct {
		band  *stocktakeBand
		want  string
		start string
		grey  string
	}{
		"Übersicht":        {nil, "Aktion,Liste,Verlauf", "st-new", ""},
		"mit Korrektur":    {&stocktakeBand{Count: ok, Book: ok, Cancel: ok}, "Aktion,Zählen,Drucken,Verlauf", "st-save", ""},
		"ohne Korrektur":   {&stocktakeBand{Count: ok, Book: no, Cancel: ok}, "Aktion,Zählen,Drucken,Verlauf", "st-save", "st-book"},
		"nicht mehr offen": {&stocktakeBand{Count: no, Book: no, Cancel: no}, "Aktion,Zählen,Drucken,Verlauf", "st-save", "st-save,st-book,st-cancel,st-scan"},
	} {
		acts := pageActions(&BaseData{Lang: "de", Page: "inventory-stocktake", Stocktake: c.band, navCan: view})
		if got := strings.Join(wrGroupLabels(acts), ","); got != c.want {
			t.Errorf("%s: Menüband %s", name, got)
		}
		if len(acts.Start) != 1 || acts.Start[0].Key != c.start {
			t.Errorf("%s: Start %+v", name, acts.Start)
		}
		var grey []string
		for _, g := range acts.Band {
			for _, it := range g.Items {
				if it.Why != "" {
					grey = append(grey, it.Key)
				}
				if it.Href == "" && (!known[it.Action] || !strings.Contains(js, "'"+it.Action+"': function")) {
					t.Errorf("%s: Aktion %q nicht bekannt", name, it.Action)
				}
			}
		}
		if got := strings.Join(grey, ","); got != c.grey {
			t.Errorf("%s: grau %q, erwartet %q", name, got, c.grey)
		}
	}
	// ohne „Lager ansehen“ kein Verweis auf die Lagerbewegungen
	if acts := pageActions(&BaseData{Lang: "de", Page: "inventory-stocktake", navCan: func(string) bool { return false }}); len(acts.Band) != 2 {
		t.Errorf("Übersicht ohne inventory.view: %+v", acts.Band)
	}
}

// Am Terminal steht die Inventur auch nicht im Band der Lagerseiten.
func TestStocktakeRibbonTerminal(t *testing.T) {
	b := srBase("parts", stockSel{NodeID: srNode}, true, 0)
	if it, ok := wrItemByKey(wrGroupItems(pageActions(b), "Buchen"), "stock-stocktake"); !ok || it.Href != "/inventory/stocktake?loc="+srNode {
		t.Errorf("Lagerseite: %+v", it)
	}
	b.IsSystemUser = true
	if got := wrItemKeys(wrGroupItems(pageActions(b), "Buchen")); got != "stock-book,stock-transfer,stock-labels" {
		t.Errorf("Terminal: %s", got)
	}
}

// Ein Lagerort steht nur zur Wahl, wenn man auch an allen aktiven Unterorten zählen darf.
func TestStocktakeBlocked(t *testing.T) {
	n := func(id, parent, dept string, active bool) stockNode {
		return stockNode{ID: id, ParentID: parent, Name: id, Active: active, DeptEff: dept}
	}
	nodes := []stockNode{
		n("w", "", "", true), n("wA", "w", "A", true), n("wA1", "wA", "A", true), n("wB", "w", "B", true),
		n("x", "", "A", true), n("xOff", "x", "B", false), n("xOff1", "xOff", "B", true), // unter einem inaktiven Ort: nicht Teil der Inventur
		n("frei", "", "", true),
	}
	for name, c := range map[string]struct {
		sc   stockScope
		want string
	}{
		"nur A":   {stockScope{Depts: []string{"A"}}, "w,wB,xOff1"},
		"überall": {stockScope{All: true}, ""},
		"nichts":  {stockScope{}, "frei,w,wA,wA1,wB,x,xOff1"},
	} {
		var got []string
		for id := range stocktakeBlocked(nodes, c.sc) {
			got = append(got, id)
		}
		if s := strings.Join(slices.Sorted(slices.Values(got)), ","); s != c.want {
			t.Errorf("%s: gesperrt %s, erwartet %s", name, s, c.want)
		}
	}
}

func stocktakeTestItems() ([]*inventory.StocktakeItem, map[string][2]string) {
	s := func(v string) *string { return &v }
	f := func(v float64) *float64 { return &v }
	at := time.Date(2026, 12, 3, 12, 5, 0, 0, time.UTC)
	return []*inventory.StocktakeItem{
		{ID: "r1", StorageNodeID: "n10", StorageName: "Fach 10", PartID: s("p1"), PartNumber: "6205", PartName: "Lager <b>", ExpectedQty: 5, CountedQty: f(5), CountedBy: s("u1"), CountedAt: &at},
		{ID: "r2", StorageNodeID: "n2", StorageName: "Fach 2", PartID: s("p3"), PartNumber: "10-A", PartName: "Riemen", ExpectedQty: 1.1, CountedQty: f(1.4)},
		{ID: "r3", StorageNodeID: "n2", StorageName: "Fach 2", PartID: s("p2"), PartNumber: "9-A", PartName: "Dichtung", ExpectedQty: 2.5, CountedQty: f(0)},
		{ID: "r4", StorageNodeID: "n3", StorageName: "Fach 3", ExpectedQty: 0, CountedQty: f(4)},
		{ID: "r5", StorageNodeID: "n4", StorageName: "Fach 4", ExpectedQty: 0},
		{ID: "r6", StorageNodeID: "n4", StorageName: "Fach 4", PartID: s("p4"), PartNumber: "7", PartName: "Neu", ExpectedQty: 0, CountedQty: f(0.0004)},
	}, map[string][2]string{"p1": {"Stk", "4012345678901"}, "p2": {"m", ""}}
}

func stocktakeTestView(open bool) stocktakeView {
	items, info := stocktakeTestItems()
	return buildStocktakeView("de", open, items, map[string]string{"n10": "Halle › Fach 10", "n2": "Halle › Fach 2", "n3": "Halle › Fach 3"}, info, map[string]string{"u1": "Anna Muster"})
}

func TestStocktakeView(t *testing.T) {
	v := stocktakeTestView(true)
	if v.Counted != 5 || v.Total != 6 || v.Diffs != 2 {
		t.Errorf("gezählt %d von %d, Korrekturen %d", v.Counted, v.Total, v.Diffs)
	}
	var got []string
	for _, g := range v.Groups {
		got = append(got, g.Path+":")
		for _, r := range g.Rows {
			got = append(got, r.ID+"|"+r.Expected+"|"+r.Counted+"|"+r.Diff+r.DiffClass)
		}
	}
	// Fach 4 ist nicht mehr aktiv: kein Pfad, der Name genügt. „Fach 2“ vor „Fach 10“, 9-A vor 10-A.
	want := "Fach 4: r5|0|| r6|0|0|0ok Halle › Fach 2: r3|2,5|0|−2,5err r2|1,1|1,4|+0,3warn Halle › Fach 3: r4|0|4|+4warn Halle › Fach 10: r1|5|5|0ok"
	if s := strings.Join(got, " "); s != want {
		t.Errorf("Zeilen:\n%s\nerwartet:\n%s", s, want)
	}
	last := v.Groups[3].Rows[0]
	if last.Meta != "gezählt: Anna Muster, 03.12. 13:05" || last.Unit != "Stk" || last.EAN != "4012345678901" || !v.Groups[2].Rows[0].NoPart {
		t.Errorf("Angaben: %+v, Menge ohne Teil %v", last, v.Groups[2].Rows[0].NoPart)
	}
}

func stocktakeTestPage(newFrame, open bool) StocktakePageData {
	d := StocktakePageData{BaseData: BaseData{Lang: "de", Page: "inventory-stocktake", Title: "Inventur"}, ID: srPart, Place: "Halle",
		Started: "Max Muster, 03.12.2026 08:00", View: stocktakeTestView(open), Book: workAct{Why: "Dafür fehlt das Recht ‚Korrektur‘."}, CanMovements: true}
	d.NewFrame, d.Look = newFrame, d.Brand.DefaultLook()
	return d
}

func TestStocktakeCountRender(t *testing.T) {
	for _, newFrame := range []bool{true, false} {
		out := renderFrameForTest(t, "inventory_stocktake_count", stocktakeTestPage(newFrame, true))
		for _, want := range []string{`data-id="r1"`, `data-part="p1"`, `data-num="6205"`, `data-ean="4012345678901"`, `data-soll="2,5"`, `data-ist="1,4"`,
			`value="1,4"`, "Lager &lt;b&gt;", "Halle › Fach 10", "kein Teil", `data-st="assign"`, "5 von 6 gezählt", "Max Muster, 03.12.2026 08:00",
			"gezählt: Anna Muster, 03.12. 13:05", `id="st-find"`, `id="st-place"`, "pdh-stocktake.js", "Dafür fehlt das Recht ‚Korrektur‘."} {
			if !strings.Contains(out, want) {
				t.Errorf("neuer Rahmen %v: %q fehlt", newFrame, want)
			}
		}
		if n := strings.Count(out, `class="form-input mb-qty st-qty"`); n != 6 {
			t.Errorf("neuer Rahmen %v: %d Eingabefelder, erwartet 6", newFrame, n)
		}
		if n := len(h1Re.FindAllString(out, -1)); n != 1 {
			t.Errorf("neuer Rahmen %v: %d Überschriften <h1>, erwartet eine", newFrame, n)
		}
		if strings.Contains(out, `id="mb"`) { // sonst liefe pdh-book.js mit
			t.Errorf("neuer Rahmen %v: Kennung der Buchungsseite", newFrame)
		}
	}
	// Buchen ist ohne Recht grau und nennt den Grund, mit Recht frei
	d := stocktakeTestPage(false, true)
	d.Cancel = workAct{OK: true}
	if out := workContentRender(t, "inventory_stocktake_count", d); !strings.Contains(out, `aria-disabled="true" title="Dafür fehlt das Recht`) {
		t.Error("Buchen ohne Recht ist nicht grau")
	}
	d.Book = workAct{OK: true}
	if out := workContentRender(t, "inventory_stocktake_count", d); strings.Contains(out, `aria-disabled="true"`) {
		t.Error("Buchen mit Recht ist grau")
	}
	// geschlossen: Stand, Person und Zeit, keine Eingaben
	for _, booked := range []bool{true, false} {
		d = stocktakeTestPage(false, false)
		d.Closed, d.Booked = "Eva Muster, 03.12.2026 14:00", booked
		out := workContentRender(t, "inventory_stocktake_count", d)
		want := map[bool]string{true: "Gebucht", false: "Abgebrochen"}[booked]
		if !strings.Contains(out, want) || !strings.Contains(out, "Eva Muster, 03.12.2026 14:00") || !strings.Contains(out, "−2,5") {
			t.Errorf("geschlossen (gebucht %v): Stand oder Differenz fehlt", booked)
		}
		// Abschnitt „Nachweis“ (Scan hochladen) gibt es auch geschlossen – der Rest ist nur zum Lesen
		out = proofSectionRe.ReplaceAllString(out, "")
		for _, bad := range []string{"<input", `data-st=`, "<button"} {
			if strings.Contains(out, bad) {
				t.Errorf("geschlossen (gebucht %v): %q auf der Seite", booked, bad)
			}
		}
	}
}

var proofSectionRe = regexp.MustCompile(`(?s)<section class="mb-sec st-proof".*?</section>`)

func TestStocktakeListRender(t *testing.T) {
	for _, newFrame := range []bool{true, false} {
		d := StocktakeListData{BaseData: BaseData{Lang: "de", Page: "inventory-stocktake", Title: "Inventur"},
			Rows: []stocktakeListRow{{ID: srPart, Number: "INV-2026-0001", Place: "Halle › Regal 1", Created: "Max Muster, 03.12.2026 08:00",
				Counted: 3, Total: 12, StatusLabel: "Offen", Stale: "seit 16 Tagen offen"}}, Status: "offen",
			Places: []partnerOption{{Value: "n1", Label: "Halle"}, {Value: "n2", Label: "Halle › Regal 1"}}, Place: "n2"}
		d.NewFrame, d.Look = newFrame, d.Brand.DefaultLook()
		out := renderFrameForTest(t, "inventory_stocktake", d)
		for _, want := range []string{`href="/inventory/stocktake/` + srPart + `"`, "Halle › Regal 1", "3 von 12", "INV-2026-0001", "seit 16 Tagen offen", "Max Muster", `id="st-new"`,
			`action="/inventory/stocktake"`, `<option value="n2" selected>Halle › Regal 1</option>`} {
			if !strings.Contains(out, want) {
				t.Errorf("neuer Rahmen %v: %q fehlt", newFrame, want)
			}
		}
		d.Rows, d.Places = nil, nil
		if out = renderFrameForTest(t, "inventory_stocktake", d); !strings.Contains(out, "Keine offene Inventur") || strings.Contains(out, `name="loc"`) {
			t.Errorf("neuer Rahmen %v: leere Übersicht", newFrame)
		}
	}
}

func TestStocktakeNeedsRight(t *testing.T) {
	correct := &Handler{hasPermHook: func(_ *http.Request, p string) bool { return p != "inventory.book" && p != "inventory.audit" }}
	all := &Handler{hasPermHook: func(*http.Request, string) bool { return true }}
	term := &users.User{ID: srPart, IsSystemUser: true}
	for name, c := range map[string]struct {
		h *Handler
		u *users.User
	}{"ohne inventory.book": {correct, &users.User{ID: srPart}}, "Terminal": {all, term}} {
		for i, f := range []http.HandlerFunc{c.h.StocktakeListPage, c.h.StocktakeCreateWeb, c.h.StocktakePage, c.h.StocktakeCountsWeb,
			c.h.StocktakeItemsWeb, c.h.StocktakeBookWeb, c.h.StocktakeCancelWeb} {
			rec := httptest.NewRecorder()
			f(rec, withUserCtx(httptest.NewRequest(http.MethodPost, "/inventory/stocktake", nil), c.u))
			if rec.Code != http.StatusForbidden {
				t.Errorf("%s, Weg %d: HTTP %d", name, i, rec.Code)
			}
		}
	}
}

// Das Skript schickt nur geänderte Zeilen mit dem gesehenen Teil, warnt beim Verlassen und nutzt
// die Teilesuche der Buchungsseiten.
func TestStocktakeScript(t *testing.T) {
	js := uiFile(t, "pdh-stocktake.js")
	for _, want := range []string{"beforeunload", "seen:", "seen_qty:", "/inventory/book/part?art=transfer&", "window.pdhStocktake", "?zeilen=1"} {
		if !strings.Contains(js, want) {
			t.Errorf("pdh-stocktake.js ohne %q", want)
		}
	}
}

// Verhalten des Skripts (testdata/stocktake_dom.js) mit dem HTML der echten Vorlagen: Buchen und
// Abbrechen verlieren keine Eingaben, Zuordnen übersteht ersetzte Zeilen, Differenz bei negativem Soll.
func TestStocktakeScriptBehaviour(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht gefunden")
	}
	type row struct {
		id, node, part, num string
		soll                float64
		ist                 string
	}
	view := func(rows ...row) stocktakeView {
		var items []*inventory.StocktakeItem
		for _, r := range rows {
			it := &inventory.StocktakeItem{ID: r.id, StorageNodeID: r.node, StorageName: "Fach " + r.node, PartNumber: r.num, PartName: r.num, ExpectedQty: r.soll}
			if r.part != "" {
				it.PartID = &r.part
			}
			if q, err := parseQty(r.ist); err == nil {
				it.CountedQty = &q
			}
			items = append(items, it)
		}
		return buildStocktakeView("de", true, items, nil, nil, nil)
	}
	const pa, pb = "aaaaaaaa-0000-7000-8000-000000000001", "aaaaaaaa-0000-7000-8000-000000000002" // Etiketten tragen echte Kennungen
	fx := map[string]map[string]string{"pages": {}, "lists": {}}
	for name, v := range map[string]stocktakeView{
		"negativ":      view(row{"r1", "n1", "p1", "A", -3, "2"}),
		"zwei":         view(row{"r1", "n1", "p1", "A", 5, "5"}, row{"r2", "n1", "p2", "B", 5, "5"}),
		"zwei4":        view(row{"r1", "n1", "p1", "A", 5, "4"}, row{"r2", "n1", "p2", "B", 5, "5"}),
		"zwei41":       view(row{"r1", "n1", "p1", "A", 5, "4"}, row{"r2", "n1", "p2", "B", 5, "1"}),
		"zweiFremd":    view(row{"r1", "n1", "p7", "FREMD", 5, "3"}, row{"r2", "n1", "p2", "B", 5, "4"}),
		"leer":         view(row{"r1", "n1", "", "", 0, ""}, row{"r2", "n1", "p2", "B", 5, ""}),
		"leerFremd":    view(row{"r1", "n1", "p7", "FREMD", 0, "3"}, row{"r2", "n1", "p2", "B", 5, ""}),
		"zweimal":      view(row{"r1", "n1", "p1", "A", 0, ""}, row{"r2", "n2", "p1", "A", 5, ""}),
		"etikett":      view(row{"r1", "n1", pa, "A", 5, ""}, row{"r2", "n2", pb, "B", 5, ""}, row{"r3", "n3", "", "", 0, ""}),
		"zweimalFremd": view(row{"r1", "n1", "p7", "FREMD", 0, ""}, row{"r2", "n2", "p1", "A", 5, "3"}),
	} {
		d := stocktakeTestPage(true, true)
		d.View, d.Book = v, workAct{OK: true}
		fx["pages"][name] = workContentRender(t, "inventory_stocktake_count", d) +
			`<div class="ribbon-panel" data-ribbon-page><div class="ribbon-group"><button>Speichern</button></div></div>`
		h := &Handler{tmpl: loadTestTemplates(t)}
		if fx["lists"][name], err = h.fragment("st-list", v); err != nil {
			t.Fatal(err)
		}
	}
	b, err := json.Marshal(fx)
	if err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(t.TempDir(), "fixtures.json")
	if err := os.WriteFile(f, b, 0o644); err != nil {
		t.Fatal(err)
	}
	js := filepath.Join("..", "..", "web", "static", "ui", "pdh-stocktake.js")
	if out, err := exec.Command(node, filepath.Join("testdata", "stocktake_dom.js"), js, f).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// Liste „Nachweis“: die Art steht nur einmal da, nicht noch einmal vor dem Dateinamen.
func TestStocktakeDocName(t *testing.T) {
	for _, c := range [][3]string{
		{stocktakeDocProtocol, "Inventurprotokoll INV-2026-0007.pdf", "INV-2026-0007.pdf"},
		{stocktakeDocReversal, "Storno-Nachtrag INV-2026-0007.pdf", "INV-2026-0007.pdf"},
		{stocktakeDocSigned, "Unterschrieben INV-2026-0007 (2).pdf", "INV-2026-0007 (2).pdf"},
		{stocktakeDocSigned, "Scan vom Flur.pdf", "Scan vom Flur.pdf"},
	} {
		if got := stDocName(c[0], c[1]); got != c[2] {
			t.Errorf("stDocName(%q, %q) = %q, erwartet %q", c[0], c[1], got, c[2])
		}
	}
}

// Negativer Bestand als Soll: Differenz, Zahl der Korrekturen und Anzeige der Vorlage.
func TestStocktakeNegativeExpected(t *testing.T) {
	p, q := "p1", 2.0
	v := buildStocktakeView("de", false, []*inventory.StocktakeItem{{ID: "r1", StorageNodeID: "n", PartID: &p, ExpectedQty: -3, CountedQty: &q}}, nil, nil, nil)
	if r := v.Groups[0].Rows[0]; r.Expected != "-3" || r.Diff != "+5" || r.DiffClass != "warn" || v.Diffs != 1 {
		t.Errorf("Zeile: %+v, Korrekturen %d", r, v.Diffs)
	}
}
