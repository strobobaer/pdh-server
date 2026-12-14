package web

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// Wächter „klassisch unverändert“ (Baum und Detail, Paket 1b Anlagen): Der Inhalt von
// Messstellen und Schnellübersicht im klassischen Rahmen (NewFrame=false, Plant=nil) bleibt Byte
// für Byte gleich. Festgehalten in testdata/classic_plant_<vorlage>.golden, neu schreiben nur
// bewusst mit PDH_GOLDEN_UPDATE=1 (und den Unterschied im Commit nennen).

func classicPlantCases(t *testing.T) map[string][]classicCase {
	t.Helper()
	cases := map[string][]classicCase{}

	row := MeterRow{KindText: "Zählerstand", FactorText: "1", LastText: "12 kWh", LastAtText: "01.12.2026 08:00",
		CanEdit: true, CanDelete: true, ThrText: "1", EditJSON: `{"id":"m1"}`}
	row.ID, row.Key, row.Name, row.InfraID, row.InfraPath = "m1", "Z-1", "Hauptzähler", "i1", "Halle › Linie"
	row.SourceID, row.SourceLabel, row.ConnectionName, row.Unit, row.Active, row.Export = "s1", "Wert 1", "MQTT", "kWh", true, true
	calc := MeterRow{Calc: true, KindText: "Momentanwert", FactorText: "1", CanEdit: true}
	calc.ID, calc.Key, calc.Name, calc.Formula = "m2", "V-1", "Rest", "[Z-1]*2"

	list := EnergyMetersData{Rows: []MeterRow{row, calc}, Total: 2, CanCreate: true, FilterOn: true, Units: []string{"kWh"},
		Filter:  MeterFilterView{Infra: "i1", InfraLabel: "Linie", Unit: "kWh", Kind: "counter", Q: "z", Stale: true},
		Conns:   []MeterConnOption{{ID: "c1", Name: "MQTT"}},
		Sources: []MeterSourceOption{{ID: "s1", Label: "Wert 1"}},
		Sort:    "key", SortURL: map[string]string{"key": "/energy/meters?sort=key"}, SortMark: map[string]string{"key": "▲"}}
	list.Title = "Messstellen"
	empty := EnergyMetersData{Err: "Fehler beim Laden", Sort: "name", Desc: true, SortURL: map[string]string{}, SortMark: map[string]string{}}
	empty.Title = "Messstellen"
	cases["energy_meters"] = []classicCase{{"list", list}, {"empty_error", empty}}

	board := watchBoard{ID: "b1", Name: "Trockenkammern", Icon: "ti-eye", Description: "Alle", OwnerName: "Eva", Shares: 1, CanEdit: true}
	cards := watchCards{BoardID: "b1", Total: 1, Red: 1, Lang: "de", Cards: []watchCard{{ID: "i1", Name: "Kammer 1", Path: "Halle › Kammer 1",
		Type: "plant", TypeLabel: "Anlage", TypeIcon: "ti-building", CanToggle: true, watchStats: watchStats{Faults: 2, Critical: 1},
		Children: []watchChild{{ID: "i2", Name: "Motor", TypeIcon: "ti-engine", TypeLabel: "Gerät"}}}}}
	full := PlantWatchData{Boards: []watchBoard{board}, Board: &board, Body: cards, Message: "Gespeichert."}
	full.Title = "Anlagen-Schnellübersicht"
	only := full
	only.Body.Only = true
	only.Message, only.Error = "", "Fehler"
	edit := board
	edit.Items, edit.Types, edit.Users, edit.Groups = map[string]bool{"i1": true}, map[string]bool{}, map[string]bool{}, map[string]bool{}
	form := PlantWatchData{Boards: []watchBoard{board}, Board: &board, Edit: &edit, CanManage: true,
		Nodes: []InfraNodeView{{ID: "i1", Name: "Kammer 1", Path: "Halle › Kammer 1", TypeLabel: "Anlage", TypeIcon: "ti-building"}}}
	form.Title = "Anlagen-Schnellübersicht"
	none := PlantWatchData{}
	none.Title = "Anlagen-Schnellübersicht"
	cases["plant_watch"] = []classicCase{{"cards", full}, {"only", only}, {"form", form}, {"none", none}}
	return cases
}

func TestClassicPlantContentUnchanged(t *testing.T) {
	base := loadTestTemplates(t)
	cases := classicPlantCases(t)
	pages := make([]string, 0, len(cases))
	for p := range cases {
		pages = append(pages, p)
	}
	sort.Strings(pages)
	for _, page := range pages {
		c, err := base.Clone()
		if err != nil {
			t.Fatal(err)
		}
		c = bindLang(c, "de")
		if _, err := c.ParseFiles(filepath.Join("..", "..", "web", "templates", page+".gohtml")); err != nil {
			t.Fatalf("%s: %v", page, err)
		}
		var out strings.Builder
		for _, cc := range cases[page] {
			var buf bytes.Buffer
			if err := c.ExecuteTemplate(&buf, "content", cc.data); err != nil {
				t.Fatalf("%s/%s: %v", page, cc.name, err)
			}
			fmt.Fprintf(&out, "===== %s =====\n%s\n", cc.name, buf.String())
		}
		got := classicVendorRe.ReplaceAllString(strings.ReplaceAll(out.String(), "\r\n", "\n"), "/vendor/V/")
		golden := filepath.Join("testdata", "classic_plant_"+page+".golden")
		if os.Getenv("PDH_GOLDEN_UPDATE") == "1" {
			if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		want, err := os.ReadFile(golden)
		if err != nil {
			t.Fatalf("%s fehlt – mit PDH_GOLDEN_UPDATE=1 erzeugen: %v", golden, err)
		}
		if w := strings.ReplaceAll(string(want), "\r\n", "\n"); w != got {
			t.Errorf("Inhalt von %s im klassischen Rahmen hat sich verändert (%s): %s", page, golden, firstDiff(w, got))
		}
	}
}
