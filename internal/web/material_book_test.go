package web

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// Material buchen (material_book.go, 0.82.97) – ohne Datenbank.

func TestBookOwnQR(t *testing.T) {
	id, loc := "11111111-1111-7111-8111-111111111111", "22222222-2222-7222-8222-222222222222"
	for code, want := range map[string][2]string{
		"https://pdh.example/inventory/" + id + "/booking?loc=" + loc: {id, loc},
		"/inventory/" + id + "/booking":                               {id, ""},
		"/inventory/" + id:                                            {id, ""},
		"https://pdh.example/inventory/" + id + "?loc=kaputt":         {id, ""},
	} {
		gid, gloc, ok := bookOwnQR(code)
		if !ok || gid != want[0] || gloc != want[1] {
			t.Errorf("%s → %q %q %v", code, gid, gloc, ok)
		}
	}
	for _, code := range []string{"4711", "/k/" + id, "/inventory/book", "https://evil.example/x/" + id} {
		if _, _, ok := bookOwnQR(code); ok {
			t.Errorf("%s gilt fälschlich als eigener QR-Code", code)
		}
	}
}

func TestMaterialBookNavAndRibbon(t *testing.T) {
	d, ok := navDefByKey("inventory-book")
	if !ok || d.Href != "/inventory/book" || pageTemplateOf["inventory-book"] != tplAktion {
		t.Fatalf("Menüeintrag/Vorlage: %+v", d)
	}
	if !d.show(&BaseData{navCan: func(p string) bool { return p == "inventory.book" }}) ||
		!d.show(&BaseData{navCan: func(p string) bool { return p == "inventory.correct" }}) ||
		d.show(&BaseData{navCan: func(p string) bool { return p == "inventory.view" || p == "inventory.edit" }}) {
		t.Error("Menüeintrag hängt nicht an inventory.book/inventory.correct")
	}
	if q := quickDefaults["material"]; len(q) == 0 || q[0] != "page:inventory-book" {
		t.Errorf("Schnellstart Material: %v", q)
	}
	acts := pageActions(&BaseData{Lang: "de", Page: "inventory-book", navCan: func(p string) bool { return p == "inventory.view" }})
	var groups []string
	known := map[string]bool{}
	for _, a := range ribbonActions {
		known[a] = true
	}
	for _, g := range acts.Band {
		groups = append(groups, g.Label)
		for _, it := range g.Items {
			if it.Href == "" && !known[it.Action] {
				t.Errorf("Aktion %q nicht in ribbonActions", it.Action)
			}
		}
	}
	if strings.Join(groups, ",") != "Buchen,Position,Verlauf" || len(acts.Start) != 1 || acts.Start[0].Action != "book-submit" {
		t.Errorf("Menüband: %v Start %+v", groups, acts.Start)
	}
	// Tasten der Gruppe Buchen stehen im Seitenaufbau der Vorlage Aktion
	def, _ := pageTemplateDef(tplAktion)
	for _, it := range acts.Band[0].Items {
		found := false
		for _, b := range def.Buttons {
			found = found || b == it.Label
		}
		if !found {
			t.Errorf("Taste %q fehlt im Seitenaufbau Aktion", it.Label)
		}
	}
	if acts := pageActions(&BaseData{Lang: "de", Page: "inventory-book", navCan: func(string) bool { return false }}); len(acts.Band) != 2 {
		t.Error("Verlauf ohne inventory.view sichtbar")
	}
	js, err := os.ReadFile("../../web/static/ui/pdh-frame.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range []string{"'book-submit'", "'book-cancel'", "'book-add'", "'book-scan'", "'book-remove'"} {
		if !strings.Contains(string(js), a) {
			t.Errorf("pdh-frame.js kennt %s nicht", a)
		}
	}
	for _, p := range []string{"/inventory/book", "/inventory/0198c0de-0000-7000-8000-000000000001/booking"} { // fester Menüpfad vor /inventory/{id}
		if tpl, _ := templateForRequest(p, "inventory-book"); tpl != tplAktion {
			t.Errorf("Vorlage für %s: %s", p, tpl)
		}
	}
	if tpl, _ := templateForRequest("/inventory/movements", "inventory-movements"); tpl != tplListe {
		t.Errorf("Lagerbewegungen: %s", tpl)
	}
}

func TestMaterialBookRender(t *testing.T) {
	tpls := loadTestTemplates(t)
	d := MaterialBookData{
		BaseData: BaseData{Lang: "de", Page: "inventory-book"},
		Arts:     bookArts, Art: "return", CanBook: true, CanCorrect: true, CanMovements: true,
		Prefill:  []BookPart{{ID: "p1", Number: "6205", Name: "Lager", Unit: "Stk", Locs: []BookLoc{{ID: "n1", Path: "Regal 1", Qty: 4}}}},
		Storages: []partnerOption{{Value: "n1", Label: "Regal 1"}}, Target: "record",
		RefValue: "fault:f1", RefLabel: "Störung: Lager Presse 3", CorrectReasons: bookingCorrectReasons,
		Once: "abc", Message: "Rückgabe: 1 Position(en) gebucht",
	}
	out := renderPage(t, tpls, "inventory_book", d)
	for _, want := range []string{`action="/inventory/book"`, `name="once" value="abc"`, `value="return" checked`, `value="correct"`,
		"Störung: Lager Presse 3", `name="ref" id="mb-ref" value="fault:f1"`, `id="mb-data"`, `"prefill"`, "6205", "Lagerbewegungen",
		"90 Tagen", `data-show="correct"`, `id="mb-submit"`, `data-mb="cancel"`} {
		if !strings.Contains(out, want) {
			t.Errorf("Seite enthält %q nicht", want)
		}
	}
	// am Terminal: größere Flächen, wer bucht, Zurück zum Terminal
	d.Terminal = &bookTerminal{Name: "Presse 3", Person: "Anna Muster", Device: true}
	out = renderPage(t, tpls, "inventory_book", d)
	for _, want := range []string{`class="mb mb-touch"`, "Anna Muster", `href="/terminal/neu"`, `"device":true`} {
		if !strings.Contains(out, want) {
			t.Errorf("Terminal-Ansicht enthält %q nicht", want)
		}
	}
	d.Terminal = &bookTerminal{Name: "Presse 3", NeedCard: true}
	if out = renderPage(t, tpls, "inventory_book", d); !strings.Contains(out, "Karte vorhalten") {
		t.Error("Hinweis Karte fehlt")
	}
	// Terminal: Kachel nur mit Schalter
	if src, _ := os.ReadFile("../../web/templates/terminal.gohtml"); !strings.Contains(string(src), `{{if .MaterialTile}}<a class="t-tilebtn t-rzlink t-zlink" href="/inventory/book">`) {
		t.Error("Kachel Material buchen fehlt am Terminal")
	}
	if !(terminalFnSet{"material": {Enabled: true}}).flags().Material {
		t.Error("Schalter material nicht in den Flags")
	}
}

func TestMaterialBookNeedsRight(t *testing.T) {
	h := &Handler{hasPermHook: func(*http.Request, string) bool { return false }}
	for _, f := range []http.HandlerFunc{h.MaterialBookPage, h.MaterialBookPartWeb, h.MaterialBookWeb} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/inventory/book", strings.NewReader("art=in"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		f(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("ohne Recht: HTTP %d", rec.Code)
		}
	}
}

// Einmal-Kennung: je Person und Kennung ein fester Schlüssel in UUID-Form (request_once.token).
func TestBookOnceToken(t *testing.T) {
	a := bookOnceToken("u1", "abc")
	if a != bookOnceToken("u1", "abc") {
		t.Error("Schlüssel nicht fest")
	}
	if a == bookOnceToken("u2", "abc") || a == bookOnceToken("u1", "abd") {
		t.Error("Schlüssel hängt nicht an Person und Kennung")
	}
	if !onceTokenRe.MatchString(a) {
		t.Errorf("keine UUID-Form: %q", a)
	}
}

// Knopf „Buchen“ auf dem Scan-Ergebnis und „Material buchen“ auf der Kanban-Karte nur mit CanBook.
func TestBookButtonsNeedCanBook(t *testing.T) {
	tmpl := loadTestTemplates(t)
	for _, can := range []bool{true, false} {
		p := InventoryScanDetailData{Scan: scanListRow{ID: "s2", Kind: "part", Status: "done"}, CanBook: can,
			Part:           &partResult{Recognized: true, Name: "Rillenkugellager"},
			PartCandidates: []partCandidate{{ID: "p9", PartNumber: "6205", Name: "Kugellager", Reason: "Teilenummer"}}}
		if got := strings.Contains(renderPage(t, tmpl, "inventory_scan_detail", p), `/inventory/book?teil=p9`); got != can {
			t.Errorf("Scan-Ergebnis mit CanBook=%v: Knopf %v", can, got)
		}
		k := testKanbanLoop()
		out := renderPage(t, tmpl, "kanban_card", KanbanCardPageData{Loop: k, Card: &k.Cards[0], CanBook: can})
		if got := strings.Contains(out, `/inventory/book?teil=`); got != can {
			t.Errorf("Kanban-Karte mit CanBook=%v: Knopf %v", can, got)
		}
	}
}
