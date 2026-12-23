package web

import (
	"encoding/json"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func rasterTestDefs(keys ...string) []rasterDef {
	var out []rasterDef
	for _, k := range keys {
		d, ok := rasterDefByKey(k)
		if !ok {
			panic(k)
		}
		out = append(out, d)
	}
	return out
}

// Grundanordnung: Baum links (3 Spalten), Inhalt rechts (9), weitere Bausteine ausgeblendet.
func TestRasterProgram(t *testing.T) {
	got := rasterProgram(rasterDefs)
	want := []rasterBlock{
		{Key: "tree", Col: 1, Row: 1, Span: 3, Height: 6},
		{Key: "detail", Col: 4, Row: 1, Span: 9, Height: 6},
		{Key: "kennzahlen", Col: 1, Row: 1, Span: 3, Height: 2, Hidden: true},
		{Key: "schnellstart", Col: 1, Row: 1, Span: 3, Height: 2, Hidden: true},
	}
	if len(got) != len(want) {
		t.Fatalf("%+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%d: %+v, erwartet %+v", i, got[i], want[i])
		}
	}
}

// Der Inhalt bleibt immer sichtbar; unbekannte, doppelte und nicht verfügbare Bausteine fallen weg;
// Werte außerhalb des Rasters werden begrenzt; überlappende Bausteine weichen aus.
func TestRasterNormalize(t *testing.T) {
	avail := rasterTestDefs("tree", "detail", "kennzahlen")
	got := rasterNormalize([]rasterBlock{
		{Key: "detail", Col: 0, Row: -3, Span: 40, Height: 99, Hidden: true},
		{Key: "evil", Col: 1, Row: 1, Span: 1, Height: 1},
		{Key: "detail", Col: 5, Row: 5, Span: 4, Height: 2},
		{Key: "schnellstart", Col: 1, Row: 1, Span: 3, Height: 2}, // nicht verfügbar
		{Key: "tree", Col: 1, Row: 1, Span: 1, Height: 1},         // kleiner als erlaubt, liegt auf dem Inhalt
	}, avail)
	if len(got) != 3 || got[0].Key != "tree" || got[1].Key != "detail" || got[2].Key != "kennzahlen" {
		t.Fatalf("Reihenfolge/Auswahl: %+v", got)
	}
	det := got[1]
	if det.Hidden || det.Col != 1 || det.Row != 1 || det.Span != 12 || det.Height != 12 {
		t.Errorf("Inhalt: %+v", det)
	}
	if !got[0].Hidden { // Inhalt füllt alles: kein Platz für den Baum
		t.Errorf("Baum sollte ausgeblendet sein: %+v", got[0])
	}
	if !got[2].Hidden {
		t.Errorf("fehlende Kennzahlen: ausgeblendet erwartet: %+v", got[2])
	}
}

// Ein bewegter Baustein (first) hat Vorrang; der Inhalt weicht auf einen freien Platz aus.
func TestRasterPackFirstWins(t *testing.T) {
	avail := rasterTestDefs("tree", "detail")
	got := rasterPack([]rasterBlock{{Key: "tree", Col: 2, Row: 1, Span: 3, Height: 6}, {Key: "detail", Col: 4, Row: 1, Span: 9, Height: 6}}, avail, "tree")
	if got[0] != (rasterBlock{Key: "tree", Col: 2, Row: 1, Span: 3, Height: 6}) {
		t.Errorf("Baum: %+v", got[0])
	}
	if d := got[1]; d != (rasterBlock{Key: "detail", Col: 5, Row: 1, Span: 8, Height: 6}) {
		t.Errorf("Inhalt sollte zur Seite ausweichen (schmaler): %+v", d)
	}
	// passt es an Ort und Stelle nicht mehr, sucht der Baustein einen freien Platz
	got = rasterPack([]rasterBlock{{Key: "tree", Col: 1, Row: 1, Span: 9, Height: 6}, {Key: "detail", Col: 4, Row: 1, Span: 9, Height: 6}}, avail, "tree")
	if d := got[1]; d.Hidden || d.Row != 7 || d.Col != 1 || d.Span != 9 {
		t.Errorf("Inhalt sollte nach unten ausweichen: %+v", d)
	}
}

func TestRasterStyleAndClass(t *testing.T) {
	l := []rasterBlock{{Key: "tree", Hidden: true}, {Key: "detail", Col: 1, Row: 1, Span: 12, Height: 4}}
	if s := string(rasterStyle(l)); s != "--wt-rows:4;--rb-detail-c:1 / span 12;--rb-detail-r:1 / span 4" {
		t.Errorf("Stil: %q", s)
	}
	if c := rasterClass(l); c != " wt-raster wt-rno-tree" {
		t.Errorf("Klasse: %q", c)
	}
	// sichtbarer Zusatzbaustein: wt-rextra (nur dann stellt das Handy die Seite untereinander)
	l = append(l, rasterBlock{Key: "kennzahlen", Col: 1, Row: 5, Span: 3, Height: 1}, rasterBlock{Key: "schnellstart", Hidden: true})
	if c := rasterClass(l); c != " wt-raster wt-rno-tree wt-rno-schnellstart wt-rextra" {
		t.Errorf("Klasse mit Zusatzbaustein: %q", c)
	}
}

func TestRasterPageKey(t *testing.T) {
	for in, want := range map[string]string{"faults": "faults", "": "", "../x": "", "Faults": "faults", "gibt-es-nicht": "", "1x": ""} {
		if got := rasterPageKey(in); got != want {
			t.Errorf("%q → %q, erwartet %q", in, got, want)
		}
	}
	// Kennung in user_widget_layouts höchstens 40 Zeichen (CHECK der Tabelle): Seite höchstens 33
	if rasterKeyOf(strings.Repeat("a", 33)) == "" || rasterKeyOf(strings.Repeat("a", 34)) != "" {
		t.Error("Länge der Kennung: CHECK der Tabelle beachten")
	}
}

// Ohne eigene Anordnung und ohne Firmenvorgabe bleibt die feste Grundanordnung (kein Raster);
// mit eigener Anordnung Klasse und Lage; Firmenvorgabe als Rückfall; Lesefehler = Grundanordnung.
func TestRasterViewSources(t *testing.T) {
	tv := &treeView{Kind: "faults", Plural: "Störungen", Chips: []workChip{{Key: "open", Label: "Offen", Count: 3}}}
	b := &BaseData{Page: "downtime", Work: nil}
	own, _ := json.Marshal([]rasterBlock{{Key: "detail", Col: 1, Row: 1, Span: 12, Height: 6}, {Key: "tree", Hidden: true}})
	firm, _ := json.Marshal([]rasterBlock{{Key: "kennzahlen", Col: 1, Row: 1, Span: 12, Height: 1}, {Key: "tree", Col: 1, Row: 2, Span: 3, Height: 5}, {Key: "detail", Col: 4, Row: 2, Span: 9, Height: 5}})

	v := buildRasterView(b, tv, "downtime", nil, nil, false)
	if v.On || v.Class != "" || v.Style != "" || !v.Edit || v.Boot.Source != "program" {
		t.Errorf("Grundanordnung: %+v", v)
	}
	if len(v.Extras) != 1 || v.Extras[0].Key != "kennzahlen" {
		t.Errorf("Kennzahlen als weiterer Baustein erwartet: %+v", v.Extras)
	}
	v = buildRasterView(b, tv, "downtime", own, nil, false)
	if !v.On || !v.HasOwn || v.Class != " wt-raster wt-rno-tree wt-rno-kennzahlen" || v.Boot.Source != "own" {
		t.Errorf("eigene Anordnung: %+v", v)
	}
	v = buildRasterView(b, tv, "downtime", nil, firm, true)
	if !v.On || v.HasOwn || !v.HasFirm || v.Boot.Source != "firm" || !strings.Contains(string(v.Style), "--rb-kennzahlen-c:1 / span 12") {
		t.Errorf("Firmenvorgabe: %+v", v)
	}
	v = buildRasterView(b, tv, "downtime", []byte("kaputt"), firm, true)
	if v.Boot.Source != "firm" {
		t.Errorf("kaputte eigene Anordnung: Firmenvorgabe erwartet, %q", v.Boot.Source)
	}
	// ohne Baum oder ohne Platz (Systembenutzer, Kurzsitzung): nichts; Lesefehler: kein Anpassen
	calls := 0
	slot := func(err error) *rasterSlot {
		return &rasterSlot{load: func(string) ([]byte, []byte, error) { calls++; return own, nil, err }}
	}
	bd := BaseData{Page: "downtime", raster: slot(nil)}
	if r := bd.Raster(); r.Edit || calls != 0 {
		t.Errorf("ohne Baum darf nichts kommen: %+v", r)
	}
	bd.Work = &workFrame{Tree: tv}
	if r := bd.Raster(); !r.Edit || !r.On {
		t.Errorf("mit Baum: %+v", r)
	}
	_ = bd.Raster()
	if calls != 1 {
		t.Errorf("Anordnung je Anfrage nur einmal lesen: %d", calls)
	}
	bd.raster = slot(os.ErrDeadlineExceeded)
	if r := bd.Raster(); r.Edit || r.On {
		t.Errorf("Lesefehler: %+v", r)
	}
	bd.raster, bd.IsSystemUser = slot(nil), true
	if r := bd.Raster(); r.Edit {
		t.Error("Systembenutzer darf nicht anordnen")
	}
	bd.IsSystemUser, bd.Page = false, "gibt-es-nicht"
	if r := bd.Raster(); r.Edit {
		t.Error("unbekannte Seite")
	}
}

// pdh-raster.js packt wie rasterPack (gleiche Regeln) und arbeitet mit pdh-edit.js zusammen:
// Schritt, Rückgängig, Inhalt nie ausblendbar, Ein-/Ausblenden, Speichern, Verwerfen.
func TestRasterScriptBehaviour(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht gefunden")
	}
	avail := rasterTestDefs("tree", "detail", "kennzahlen", "schnellstart")
	keys := []string{"tree", "detail", "kennzahlen", "schnellstart"}
	rnd := rand.New(rand.NewSource(7))
	type tc struct {
		List  []rasterBlock `json:"list"`
		First string        `json:"first"`
	}
	var cases []tc
	for i := 0; i < 300; i++ {
		var l []rasterBlock
		for _, k := range keys {
			if rnd.Intn(6) == 0 {
				continue // fehlt
			}
			l = append(l, rasterBlock{Key: k, Col: rnd.Intn(15) - 1, Row: rnd.Intn(15) - 1, Span: rnd.Intn(14), Height: rnd.Intn(14), Hidden: rnd.Intn(4) == 0})
		}
		first := ""
		if rnd.Intn(2) == 0 {
			first = keys[rnd.Intn(len(keys))]
		}
		cases = append(cases, tc{List: l, First: first})
	}
	program := rasterProgram(avail)
	defs := make([]rasterBootDef, 0, len(avail))
	for _, d := range avail {
		defs = append(defs, rasterBootDef{Key: d.Key, Label: d.Label, Icon: d.Icon, MinSpan: d.MinSpan, MinHeight: d.MinHeight, Fixed: d.Fixed})
	}
	in := map[string]any{
		"cases":   cases,
		"dom":     []string{"tree", "detail", "kennzahlen", "schnellstart"},
		"toggles": []string{"tree", "kennzahlen", "schnellstart"},
		"boot": rasterBoot{Page: "faults", Blocks: program, Program: program, Fallback: program, Defs: defs, Source: "program", CanFirm: true,
			SaveURL: "/ui/raster/faults", FirmURL: "/ui/raster/faults/firm"},
	}
	raw, _ := json.Marshal(in)
	f := filepath.Join(t.TempDir(), "faelle.json")
	if err := os.WriteFile(f, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	js := filepath.Join("..", "..", "web", "static", "ui", "pdh-raster.js")
	out, err := exec.Command(node, filepath.Join("testdata", "raster_dom.js"), js, f).CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var res struct {
		Packed [][]rasterBlock `json:"packed"`
		OK     bool            `json:"ok"`
	}
	if err := json.Unmarshal(out, &res); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !res.OK || len(res.Packed) != len(cases) {
		t.Fatalf("Ablauf: %s", out)
	}
	for i, c := range cases {
		want := rasterPack(c.List, avail, c.First)
		got := res.Packed[i]
		if len(got) != len(want) {
			t.Fatalf("Fall %d: Go %+v, JS %+v", i, want, got)
		}
		for j := range want {
			if got[j] != want[j] {
				t.Fatalf("Fall %d (%+v, first %q): Go %+v, JS %+v", i, c.List, c.First, want, got)
			}
		}
	}
}

// Rahmen: ohne eigene Anordnung bleibt .wt wie vorher (nur Datenblock und Skript für das Anordnen);
// mit eigener Anordnung Klasse und Lage am Raster; ohne Platz (Systembenutzer) gar nichts.
func TestFrameRendersRaster(t *testing.T) {
	if rasterPageKey("inventory") == "" {
		t.Fatal("Seite inventory nicht im Register")
	}
	mk := func(slot *rasterSlot) string {
		d := InventoryListData{Total: 1, Rows: []PartListRow{{ID: "p1", Name: "Kugellager", PartNumber: "A-1002", Stock: "3", Unit: "Stk"}}}
		d.Title, d.Page = "Ersatzteillager", "inventory"
		d.Look = d.Brand.DefaultLook()
		d.NewFrame = true
		d.Stock = &stockFrame{Page: "parts", Tree: stockTreeRenderView()}
		d.raster = slot
		return renderFrameForTest(t, "inventory", d)
	}
	plain := mk(nil)
	if !strings.Contains(plain, `<div class="wt" data-wt-kind="lager" data-wt-view="list">`) || strings.Contains(plain, "pdh-raster") {
		t.Error("ohne Platz: Grundanordnung ohne Rastermodus erwartet")
	}
	program := mk(&rasterSlot{load: func(string) ([]byte, []byte, error) { return nil, nil, nil }})
	for _, want := range []string{`<div class="wt" data-wt-kind="lager" data-wt-view="list">`, `id="pdh-raster"`, uiURL("pdh-raster.js"), `"source":"program"`} {
		if !strings.Contains(program, want) {
			t.Errorf("Grundanordnung mit Anpassen ohne %q", want)
		}
	}
	own, _ := json.Marshal([]rasterBlock{{Key: "detail", Col: 1, Row: 1, Span: 12, Height: 6}, {Key: "tree", Hidden: true}})
	arranged := mk(&rasterSlot{load: func(string) ([]byte, []byte, error) { return own, nil, nil }})
	for _, want := range []string{`<div class="wt wt-raster wt-rno-tree" data-wt-kind="lager" data-wt-view="list" style="--wt-rows:6;--rb-kopf-c:1 / span 12;--rb-kopf-r:1 / span 1;--rb-info-c:1 / span 5;--rb-info-r:2 / span 5;--rb-allgemein-c:6 / span 7;--rb-allgemein-r:2 / span 5;--rb-detail-c:1 / span 12;--rb-detail-r:1 / span 6">`,
		`class="wt-main" data-block="detail"`, `"source":"own"`} {
		if !strings.Contains(arranged, want) {
			t.Errorf("eigene Anordnung ohne %q", want)
		}
	}
}

// Menüband: „Ansicht › Anpassen › Seite anordnen“ und die Gruppe „Seite anordnen“; Firmenvorgabe nur mit Recht.
func TestRibbonRasterGroup(t *testing.T) {
	firm, _ := json.Marshal([]rasterBlock{{Key: "detail", Col: 1, Row: 1, Span: 12, Height: 6}})
	mk := func(firmOK bool, sys bool) []ribbonTab {
		b := &BaseData{Page: "faults", NewFrame: true, IsSystemUser: sys, Work: &workFrame{Tree: &treeView{Kind: "fault"}},
			raster: &rasterSlot{firmOK: firmOK, load: func(string) ([]byte, []byte, error) { return nil, firm, nil }}}
		return ribbonFor(b)
	}
	group := func(tabs []ribbonTab) (*ribbonGroup, *ribbonItem) {
		var g *ribbonGroup
		var adjust *ribbonItem
		for i := range tabs {
			if tabs[i].Key != "ansicht" {
				continue
			}
			for j := range tabs[i].Groups {
				gr := &tabs[i].Groups[j]
				if gr.Label == "Seite anordnen" {
					g = gr
				}
				for k := range gr.Items {
					if gr.Items[k].Key == "m-adjust" {
						adjust = &gr.Items[k]
					}
				}
			}
		}
		return g, adjust
	}
	keys := func(items []ribbonItem) map[string]ribbonItem {
		m := map[string]ribbonItem{}
		for _, it := range items {
			m[it.Key] = it
		}
		return m
	}
	g, adjust := group(mk(false, false))
	if g == nil || adjust == nil {
		t.Fatal("Gruppe „Seite anordnen“ bzw. „Anpassen“ fehlt")
	}
	if _, ok := keys(adjust.Menu)["raster-edit"]; !ok {
		t.Error("„Seite anordnen“ fehlt unter Anpassen")
	}
	m := keys(g.Items)
	for _, k := range []string{"raster-start", "raster-blocks", "raster-reset", "raster-save", "raster-cancel", "raster-firm"} {
		if _, ok := m[k]; !ok {
			t.Errorf("Taste %s fehlt", k)
		}
	}
	if m["raster-firm"].Why == "" {
		t.Error("Firmenvorgabe ohne Recht muss grau sein")
	}
	if _, ok := m["raster-firm-reset"]; ok {
		t.Error("Firmenvorgabe entfernen ohne Recht")
	}
	// eigener Zustand (html.pdh-raster-edit), nicht die Bearbeitung von pdh-edit.js – Einstellseiten halten
	// von Anfang an eine offen; Speichern über raster-save, nicht save-edit (träfe die Einstellformulare)
	if m["raster-save"].When != "raster" || m["raster-start"].When != "raster-idle" || m["raster-save"].Action != "raster-save" ||
		m["raster-reset"].When != "raster" || m["raster-cancel"].When != "raster" || m["raster-blocks"].When != "raster" {
		t.Errorf("Zustände der Tasten: %+v", m)
	}
	g, _ = group(mk(true, false))
	m = keys(g.Items)
	if m["raster-firm"].Why != "" {
		t.Error("Firmenvorgabe mit Recht gesperrt")
	}
	if _, ok := m["raster-firm-reset"]; !ok {
		t.Error("Firmenvorgabe entfernen fehlt")
	}
	if g, _ := group(mk(true, true)); g != nil {
		t.Error("Systembenutzer: keine Gruppe")
	}
}
