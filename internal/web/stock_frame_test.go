package web

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

// Lager im neuen Rahmen (Baum und Detail – Paket 2 Material, B4): Rechte im Menüband und
// Anbindung ohne Datenbank.

func stockActsAll(a stockActs) map[string]workAct {
	out := map[string]workAct{}
	v := reflect.ValueOf(a)
	for i := 0; i < v.NumField(); i++ {
		out[v.Type().Field(i).Name] = v.Field(i).Interface().(workAct)
	}
	return out
}

func TestBuildStockActs(t *testing.T) {
	label := func(p string) string {
		return map[string]string{"inventory.edit": "Lager bearbeiten", "inventory.book": "Material buchen",
			"inventory.create": "Lager anlegen", "inventory.view": "Lager ansehen", "directory.view": "Verzeichnis ansehen"}[p]
	}
	set := func(perms ...string) func(string) bool {
		return func(p string) bool {
			for _, x := range perms {
				if x == p {
					return true
				}
			}
			return false
		}
	}
	all := set("inventory.edit", "inventory.book", "inventory.correct", "inventory.create", "inventory.view")

	// alles erlaubt, Teil und Ort gewählt
	in := stockActInput{Page: "storage-node", Sel: stockSel{PartID: "P", NodeID: "N"}, Lang: "de",
		Can: all, Anywhere: all, CanNode: all, Label: label, BookOK: true, SeeMoves: true, SeeOrder: true}
	for name, a := range stockActsAll(buildStockActs(in)) {
		if !a.OK || a.Why != "" {
			t.Errorf("%s mit allen Rechten: %+v", name, a)
		}
	}

	// ohne Recht: Grund nennt das Recht
	none := set()
	a := buildStockActs(stockActInput{Sel: stockSel{PartID: "P", NodeID: "N"}, Lang: "de", Can: none, Anywhere: none, CanNode: none, Label: label, BookOK: true})
	if a.PartEdit.OK || a.PartEdit.Why != "Dafür fehlt das Recht ‚Lager bearbeiten‘." {
		t.Errorf("ohne Recht: %+v", a.PartEdit)
	}
	if a.NewPart.OK || !strings.Contains(a.NewPart.Why, "Lager anlegen") || a.NodeAdd.OK || !strings.Contains(a.NodeAdd.Why, "Lager anlegen") {
		t.Errorf("Neu ohne Recht: %+v %+v", a.NewPart, a.NodeAdd)
	}
	if a.ViewMoves.OK || !strings.Contains(a.ViewMoves.Why, "Lager ansehen") || a.ViewOrder.OK || !strings.Contains(a.ViewOrder.Why, "Verzeichnis ansehen") {
		t.Errorf("Ansichten: %+v %+v", a.ViewMoves, a.ViewOrder)
	}

	// nur in einer anderen Abteilung: Grund nennt die Abteilung
	a = buildStockActs(stockActInput{Sel: stockSel{PartID: "P", NodeID: "N"}, Lang: "de", Can: none, CanNode: none, Anywhere: all,
		Label: label, PartDepts: []string{"Instandhaltung"}, NodeDepts: []string{"Werkzeugbau"}, BookOK: true})
	if a.PartEdit.OK || a.PartEdit.Why != "Dafür fehlt das Recht ‚Lager bearbeiten‘ in Abteilung Instandhaltung." {
		t.Errorf("Teil fremde Abteilung: %+v", a.PartEdit)
	}
	if a.NodeEdit.OK || !strings.Contains(a.NodeEdit.Why, "Werkzeugbau") || a.NodeDelete.OK || !strings.Contains(a.NodeDelete.Why, "Werkzeugbau") {
		t.Errorf("Ort fremde Abteilung: %+v %+v", a.NodeEdit, a.NodeDelete)
	}
	if !a.NewPart.OK || !a.Book.OK {
		t.Errorf("Recht irgendwo genügt für Neu/Buchen: %+v %+v", a.NewPart, a.Book)
	}

	// fester Ort (Lagerort-Seite, Liste mit Lagerort): Buchen nur, wenn am Ort erlaubt
	// (bookAllowedAt) – Recht nur anderswo reicht nicht, Grund nennt die Abteilung des Orts
	fixed := in
	fixed.BookAt, fixed.BookDepts = none, []string{"Werkzeugbau"}
	a = buildStockActs(fixed)
	for _, x := range []workAct{a.Book, a.PartBook, a.Transfer} {
		if x.OK || x.Why != "Dafür fehlt das Recht ‚Material buchen‘ in Abteilung Werkzeugbau." {
			t.Errorf("fester Ort ohne Recht dort: %+v", x)
		}
	}
	fixed.BookAt = set("inventory.correct")
	if a = buildStockActs(fixed); !a.Book.OK || !a.PartBook.OK {
		t.Errorf("fester Ort mit Korrektur-Recht dort: %+v %+v", a.Book, a.PartBook)
	}
	if a.Transfer.OK { // Umbuchen braucht inventory.book, Korrektur genügt nicht
		t.Errorf("Umbuchen am festen Ort mit Korrektur-Recht: %+v", a.Transfer)
	}
	fixed.BookAt = set("inventory.book")
	if a = buildStockActs(fixed); !a.Transfer.OK {
		t.Errorf("Umbuchen am festen Ort mit Buchungsrecht: %+v", a.Transfer)
	}
	fixed.BookOK = false
	if a = buildStockActs(fixed); a.Book.OK || a.Book.Why != "Am Terminal ist Buchen nicht freigegeben." {
		t.Errorf("fester Ort am Terminal: %+v", a.Book)
	}

	// Terminal: Buchen nicht freigegeben
	in.BookOK = false
	a = buildStockActs(in)
	for _, x := range []workAct{a.Book, a.PartBook, a.Transfer} {
		if x.OK || x.Why != "Am Terminal ist Buchen nicht freigegeben." {
			t.Errorf("Terminal: %+v", x)
		}
	}
	in.BookOK = true

	// Löschen grau mit Bestand
	in.NodeStock = 3
	if d := buildStockActs(in).NodeDelete; d.OK || d.Why != "Hier liegt noch Bestand – erst umlagern oder ausbuchen." {
		t.Errorf("Löschen mit Bestand: %+v", d)
	}
	in.NodeStock = 0

	// ohne Auswahl grau
	in.Sel = stockSel{}
	a = buildStockActs(in)
	for _, x := range []workAct{a.PartOpen, a.PartEdit, a.PartBook, a.PartBuy, a.PartState} {
		if x.OK || x.Why != "Erst ein Ersatzteil wählen – in der Liste oder links im Baum." {
			t.Errorf("ohne Teil: %+v", x)
		}
	}
	for _, x := range []workAct{a.NodeOpen, a.NodeEdit, a.NodeAdd, a.NodeMove, a.NodeCopy, a.NodeLabels, a.NodeDelete} {
		if x.OK || x.Why != "Erst links einen Lagerort wählen." {
			t.Errorf("ohne Ort: %+v", x)
		}
	}
	if !a.Bulk.OK || !a.NewNode.OK {
		t.Errorf("ohne Auswahl: Sammelanlegen/Neu %+v %+v", a.Bulk, a.NewNode)
	}
	// „Ohne Lagerort“ ist kein Ort; aufgeklappte Zeile zählt als gewähltes Teil
	in.Sel = stockSel{NodeID: "ohne", OpenID: "P"}
	a = buildStockActs(in)
	if a.NodeOpen.OK || !a.PartOpen.OK || !a.PartEdit.OK {
		t.Errorf("ohne/aufgeklappt: %+v %+v", a.NodeOpen, a.PartOpen)
	}
	// nur Korrektur-Recht: Material buchen ja, Umbuchen nein
	onlyCorrect := set("inventory.correct")
	a = buildStockActs(stockActInput{Lang: "de", Can: onlyCorrect, Anywhere: onlyCorrect, CanNode: onlyCorrect, Label: label, BookOK: true})
	if !a.Book.OK || a.Transfer.OK || a.Transfer.Why != "Dafür fehlt das Recht ‚Material buchen‘." {
		t.Errorf("nur Korrektur-Recht: %+v %+v", a.Book, a.Transfer)
	}
	// nichts gesetzt: keine Panik, nichts erlaubt
	for name, x := range stockActsAll(buildStockActs(stockActInput{})) {
		if x.OK || x.Why == "" {
			t.Errorf("leere Eingabe %s: %+v", name, x)
		}
	}
}

func TestStockActsNoRBACNoPanic(t *testing.T) {
	req := withTestUser(httptest.NewRequest("GET", "/inventory/x", nil))
	// weder Hook noch Rechtedienst noch Datenbank: nichts erlaubt, keine Panik
	h := &Handler{}
	b := &BaseData{NewFrame: true, Lang: "de"}
	acts := h.stockActsFor(req, b, stockSel{PartID: "x", NodeID: "y"})
	for name, a := range stockActsAll(acts) {
		if a.OK {
			t.Errorf("ohne Rechte erlaubt: %s", name)
		}
	}
	if acts.PartEdit.Why != "Dafür fehlt das Recht ‚inventory.edit‘." {
		t.Errorf("Bezeichnung ohne Rechtedienst = Schlüssel: %+v", acts.PartEdit)
	}
	// mit Hook: Rechte aus dem Hook
	h = &Handler{hasPermHook: func(_ *http.Request, p string) bool { return p == "inventory.edit" }}
	acts = h.stockActsFor(req, b, stockSel{PartID: "x", NodeID: "y"})
	if !acts.PartEdit.OK || !acts.NodeEdit.OK || acts.PartBook.OK || acts.NewPart.OK {
		t.Errorf("Hook: %+v", acts)
	}
	// Anbindung ohne Rechtedienst und Datenbank
	b = &BaseData{NewFrame: true, Lang: "de"}
	h.attachStockTree(req, b, "storage-node", stockSel{NodeID: "y"}, nil)
	if b.Stock == nil || b.Stock.Tree == nil || len(b.Stock.Tabs) == 0 {
		t.Fatalf("Anbindung: %+v", b.Stock)
	}
}

func TestAttachStockTreeClassicNoop(t *testing.T) {
	h := &Handler{hasPermHook: func(*http.Request, string) bool { return true }}
	req := withTestUser(httptest.NewRequest("GET", "/inventory", nil))
	b := &BaseData{Lang: "de"}
	ribbon := b.Ribbon
	for _, page := range []string{"parts", "part", "storage", "storage-node", "moves"} {
		h.attachStockTree(req, b, page, stockSel{}, nil)
		if b.Stock != nil || !reflect.DeepEqual(b.Ribbon, ribbon) {
			t.Errorf("%s: klassischer Rahmen verändert: %+v", page, b.Stock)
		}
	}
	h.attachStockTree(req, nil, "parts", stockSel{}, nil) // keine Panik
	nb := &BaseData{NewFrame: true, Lang: "de"}
	h.attachStockTree(req, nb, "unbekannt", stockSel{}, nil)
	if nb.Stock != nil {
		t.Error("unbekannte Seite angebunden")
	}
}

func TestAttachStockTreeEmbedNoTree(t *testing.T) {
	h := &Handler{hasPermHook: func(*http.Request, string) bool { return true }}
	req := withTestUser(httptest.NewRequest("GET", "/inventory?embed=1", nil))
	b := &BaseData{NewFrame: true, Lang: "de"}
	h.attachStockTree(req, b, "parts", stockSel{}, nil)
	if b.Stock == nil || b.Stock.Tree != nil || b.SideTree() != nil {
		t.Fatalf("eingebettet: Stock=%+v", b.Stock)
	}
	if b.Stock.Page != "parts" || !b.Stock.Acts.NewPart.OK {
		t.Errorf("eingebettet: Menüband-Daten fehlen: %+v", b.Stock)
	}

	// nicht eingebettet: Baum mit Lager-Beschriftung, Zahlen aus der Liste
	req = withTestUser(httptest.NewRequest("GET", "/inventory?lagerort=ohne&cat=Lager&open=p1", nil))
	b = &BaseData{NewFrame: true, Lang: "de"}
	sc := stockScope{All: true}
	lc := &stockListCtx{Scope: &sc, Nodes: stockTestNodes(), NodesOK: true, RowsOK: true, Total: 7, Value: "12,50 €", Totals: true,
		Rows: []stockLeafRow{{PartID: "P1", NodeID: "F1", Name: "Teil", Qty: 1, Stock: 1, HasSupplier: true}}}
	h.attachStockTree(req, b, "parts", stockSel{NodeID: "ohne", OpenID: "p1"}, lc)
	v := b.SideTree()
	if v == nil || v.Kind != "lager" || v.Summary != "7 Teile · Lagerwert 12,50 €" || v.View != "list" || v.BackURL != v.ListURL {
		t.Fatalf("Baum: %+v", v)
	}
	if len(v.Chips) != 7 || findStockNode(v.Nodes, "F1") == nil || b.Stock.ListQuery.Has("open") || b.Stock.ListQuery.Get("cat") != "Lager" {
		t.Errorf("Baum/ListQuery: %+v %v", v.Nodes, b.Stock.ListQuery)
	}

	// Lager: Summe der Orte, Ziehen nur mit inventory.edit
	req = withTestUser(httptest.NewRequest("GET", "/storage", nil))
	lc.Totals = false
	for _, canEdit := range []bool{true, false} {
		h := &Handler{hasPermHook: func(_ *http.Request, p string) bool { return canEdit || p != "inventory.edit" }}
		b = &BaseData{NewFrame: true, Lang: "de"}
		h.attachStockTree(req, b, "storage", stockSel{}, lc)
		v = b.SideTree()
		if v == nil || v.Summary != "5 Lagerorte" || v.View != "tree" {
			t.Fatalf("Lager: %+v", v)
		}
		if (v.MoveURL != "") != canEdit || findStockNode(v.Nodes, "R1").Movable != canEdit {
			t.Errorf("Ziehen mit inventory.edit=%v: MoveURL=%q", canEdit, v.MoveURL)
		}
		if !canEdit && v.TopDrop {
			t.Error("ganz oben ohne Recht")
		}
	}
}

func TestStockNodeStock(t *testing.T) {
	rows := []stockLeafRow{
		{PartID: "P1", NodeID: "F1", Qty: 1}, {PartID: "P1", NodeID: "F2", Qty: 2},
		{PartID: "P2", NodeID: "F2", Qty: 1}, {PartID: "P3", NodeID: ""},
	}
	flat := stockTestFlat()
	if n := stockNodeStock(flat, rows, "L1"); n != 2 {
		t.Errorf("Lager: %d", n)
	}
	if n := stockNodeStock(flat, rows, "F1"); n != 1 {
		t.Errorf("Fach 1: %d", n)
	}
	if n := stockNodeStock(flat, rows, "L2") + stockNodeStock(flat, rows, "ohne") + stockNodeStock(flat, rows, ""); n != 0 {
		t.Errorf("leer: %d", n)
	}
}

func TestStockTotals(t *testing.T) {
	rows := []stockLeafRow{
		{PartID: "P1", NodeID: "F1", Stock: 3, Price: 2}, {PartID: "P1", NodeID: "F2", Stock: 3, Price: 2},
		{PartID: "P2", Stock: 1, Price: 0.5}, {PartID: "P3", Stock: 9, Price: 9, Inactive: true},
	}
	if n, v := stockTotals(rows); n != 2 || v != "6,50 €" {
		t.Errorf("stockTotals = %d %q", n, v)
	}
}
