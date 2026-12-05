package web

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"pdh/internal/modules/inventory"
)

// Seite „Umbuchen“ (stock_transfer.go, 0.82.103) – ohne Datenbank.

func TestStockTransferNavAndRibbon(t *testing.T) {
	d, ok := navDefByKey("inventory-transfer")
	if !ok || d.Href != "/inventory/transfer" || pageTemplateOf["inventory-transfer"] != tplAktion {
		t.Fatalf("Menüeintrag/Vorlage: %+v", d)
	}
	if !d.show(&BaseData{navCan: func(p string) bool { return p == "inventory.book" }}) ||
		d.show(&BaseData{navCan: func(p string) bool { return p != "inventory.book" }}) {
		t.Error("Menüeintrag hängt nicht allein an inventory.book")
	}
	for _, a := range navAreaDefs {
		if a.Key == "material" && !strings.Contains(strings.Join(a.Items, ","), "inventory-book,inventory-transfer") {
			t.Errorf("Bereich Material: %v – Umbuchen steht nicht nach Material buchen", a.Items)
		}
	}
	if !quickKnown("page:inventory-transfer") {
		t.Error("Schnellstart kennt Umbuchen nicht")
	}
	if tpl, _ := templateForRequest("/inventory/transfer", "inventory-transfer"); tpl != tplAktion {
		t.Errorf("Vorlage: %s", tpl)
	}
	acts := pageActions(&BaseData{Lang: "de", Page: "inventory-transfer", navCan: func(p string) bool { return p == "inventory.view" }})
	if got := strings.Join(wrGroupLabels(acts), ","); got != "Aktion,Position,Verlauf" {
		t.Errorf("Menüband: %s", got)
	}
	items := wrGroupItems(acts, "Aktion")
	if len(items) != 2 || items[0].Label != "Umbuchen" || !items[0].Primary || items[1].Label != "Abbrechen" {
		t.Errorf("Gruppe Aktion: %+v", items)
	}
	if len(acts.Start) != 1 || acts.Start[0].Label != "Umbuchen" {
		t.Errorf("Start: %+v", acts.Start)
	}
	known := map[string]bool{}
	for _, a := range ribbonActions {
		known[a] = true
	}
	for _, g := range acts.Band {
		for _, it := range g.Items {
			if it.Href == "" && !known[it.Action] {
				t.Errorf("Aktion %q nicht in ribbonActions", it.Action)
			}
		}
	}
	if acts := pageActions(&BaseData{Lang: "de", Page: "inventory-transfer", navCan: func(string) bool { return false }}); len(acts.Band) != 2 {
		t.Error("Verlauf ohne inventory.view sichtbar")
	}
}

func stockTransferTestData(newFrame bool) StockTransferData {
	d := StockTransferData{
		BaseData: BaseData{Lang: "de", Page: "inventory-transfer", Title: "Umbuchen"},
		Prefill:  []BookPart{{ID: "p1", Number: "6205", Name: "Lager", Unit: "Stk", Locs: []BookLoc{{ID: "n1", Path: "Regal 1", Qty: 4}}}},
		Storages: []partnerOption{{Value: "n1", Label: "Regal 1"}, {Value: "n2", Label: "Regal 2"}},
		From:     "n1", To: "n2", CanMovements: true, Once: "abc", Reference: "Regal voll", Notes: "N1", MaxPositions: inventory.MaxTransferItems,
	}
	d.NewFrame, d.Look = newFrame, d.Brand.DefaultLook()
	return d
}

func TestStockTransferRender(t *testing.T) {
	for _, newFrame := range []bool{true, false} {
		out := renderFrameForTest(t, "inventory_transfer", stockTransferTestData(newFrame))
		for _, want := range []string{`action="/inventory/transfer"`, `name="once" value="abc"`,
			`<option value="n1" selected>Regal 1</option>`, `<option value="n2" selected>Regal 2</option>`,
			`name="from"`, `name="to"`, `value="Regal voll"`, ">N1</textarea>", `"prefill"`, "6205", `"mode":"transfer"`, `"max":100`,
			`"restore":false`, `id="mb-submit"`, `data-mb="cancel"`, `href="/inventory/movements"`} {
			if !strings.Contains(out, want) {
				t.Errorf("neuer Rahmen %v: %q fehlt", newFrame, want)
			}
		}
		if n := len(h1Re.FindAllString(out, -1)); n != 1 {
			t.Errorf("neuer Rahmen %v: %d Überschriften <h1>, erwartet eine", newFrame, n)
		}
		for _, bad := range []string{`name="art"`, `name="pos_loc"`, `name="ref"`} {
			if strings.Contains(out, bad) {
				t.Errorf("neuer Rahmen %v: %q gehört nicht auf die Seite", newFrame, bad)
			}
		}
	}
	// nach einem Fehler: die Positionen kommen zurück, die Meldung steht oben
	d := stockTransferTestData(false)
	d.Error, d.Restore = "Position 1 (6205): nicht genug Bestand", true
	if out := workContentRender(t, "inventory_transfer", d); !strings.Contains(out, `"restore":true`) || !strings.Contains(out, "Position 1 (6205)") {
		t.Error("nach einem Fehler: Meldung oder Wiederherstellen fehlt")
	}
	// am Terminal: größere Flächen, wer bucht, zurück zum Terminal; ohne Karte der Hinweis
	d = stockTransferTestData(false)
	d.Terminal = &bookTerminal{Name: "Presse 3", Person: "Anna Muster", Device: true}
	out := workContentRender(t, "inventory_transfer", d)
	for _, want := range []string{"mb-touch", "Anna Muster", `href="/terminal/neu"`, `"device":true`, `"back":"/terminal/neu"`} {
		if !strings.Contains(out, want) {
			t.Errorf("Terminal-Ansicht ohne %q", want)
		}
	}
	d.Terminal = &bookTerminal{Name: "Presse 3", NeedCard: true}
	if out = workContentRender(t, "inventory_transfer", d); !strings.Contains(out, "Karte vorhalten") {
		t.Error("Hinweis Karte fehlt")
	}
}

func TestStockTransferNeedsRight(t *testing.T) {
	// Korrektur-Recht allein genügt nicht
	h := &Handler{hasPermHook: func(_ *http.Request, p string) bool { return p != "inventory.book" }}
	for _, f := range []http.HandlerFunc{h.StockTransferPage, h.StockTransferWeb} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/inventory/transfer", strings.NewReader("from=x"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		f(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("ohne inventory.book: HTTP %d", rec.Code)
		}
	}
	rec := httptest.NewRecorder()
	h.MaterialBookPartWeb(rec, httptest.NewRequest(http.MethodGet, "/inventory/book/part?art=transfer&q=6205", nil))
	if rec.Code != http.StatusForbidden {
		t.Errorf("Teilesuche der Seite ohne inventory.book: HTTP %d", rec.Code)
	}
}

// Einmal-Kennung: dieselbe Kennung gilt auf beiden Seiten getrennt, „Material buchen“ bleibt gleich.
func TestStockTransferOnceToken(t *testing.T) {
	book, move := bookOnceToken("u1", "abc"), pageOnceToken("transfer", "u1", "abc")
	if book != pageOnceToken("book", "u1", "abc") || book == move || !onceTokenRe.MatchString(move) {
		t.Errorf("Schlüssel: %s und %s", book, move)
	}
}

// Das Skript der Seite ist pdh-book.js; die Zahl der Positionen steht nicht fest darin.
func TestStockTransferScript(t *testing.T) {
	js, err := os.ReadFile("../../web/static/ui/pdh-book.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"data.mode === 'transfer'", "data.max", "art=transfer", "pdh_transfer_rows"} {
		if !strings.Contains(string(js), want) {
			t.Errorf("pdh-book.js ohne %q", want)
		}
	}
}

// Verhalten des Skripts (testdata/book_dom.js) mit dem HTML der echten Vorlagen: Dezimalmengen genau
// in Höhe des Bestands, eine lange Notiz übersteht die Rückkehr nach einem Fehler.
func TestBookScriptBehaviour(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht gefunden")
	}
	part := BookPart{ID: "p1", Number: "6205", Name: "Lager", Unit: "Stk", Loc: "n1", Locs: []BookLoc{{ID: "n1", Path: "Regal 1", Qty: 0.3}}}
	move := stockTransferTestData(false)
	move.Prefill, move.Notes = nil, ""
	failed := move
	failed.Error, failed.Restore, failed.Notes = "nicht genug Bestand", true, bookKeepText(strings.Repeat("д", 400))
	book := MaterialBookData{BaseData: BaseData{Lang: "de", Page: "inventory-book", Title: "Material buchen"},
		Arts: bookArts, Art: "out", Target: "infra", Storages: move.Storages, Once: "abc", CanMovements: true}
	book.Look = book.Brand.DefaultLook()
	b, err := json.Marshal(map[string]any{"part": part, "umbuchen": workContentRender(t, "inventory_transfer", move),
		"umbuchenFehler": workContentRender(t, "inventory_transfer", failed), "entnahme": workContentRender(t, "inventory_book", book)})
	if err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(t.TempDir(), "fixtures.json")
	if err := os.WriteFile(f, b, 0o644); err != nil {
		t.Fatal(err)
	}
	js := filepath.Join("..", "..", "web", "static", "ui", "pdh-book.js")
	if out, err := exec.Command(node, filepath.Join("testdata", "book_dom.js"), js, f).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// Nach einem Fehler gehen die Texte in der Adresse zurück: höchstens 300 Zeichen, sonst sprengte eine
// lange kyrillische Notiz (sechs Zeichen je Buchstabe) den Platz für den Antwortkopf im nginx.
func TestBookKeepText(t *testing.T) {
	long := bookKeepText(strings.Repeat("д", 1000))
	if n := len([]rune(long)); n != 301 || !strings.HasSuffix(long, "…") {
		t.Errorf("%d Zeichen", n)
	}
	if s := bookKeepText("  kurz "); s != "kurz" {
		t.Errorf("kurz: %q", s)
	}
}

// Vorbelegen (?teil=): Ein Ladefehler heißt nicht „gibt es nicht oder kein Recht“.
func TestTransferPartText(t *testing.T) {
	if got := transferPartText("de", errBookNoPart); !strings.Contains(got, "fehlt das Recht") {
		t.Errorf("fehlendes Teil: %q", got)
	}
	if got := transferPartText("de", errors.New("verbindung weg")); !strings.Contains(got, "konnte nicht geladen werden") || strings.Contains(got, "Recht") || strings.Contains(got, "verbindung") {
		t.Errorf("Ladefehler: %q", got)
	}
}
