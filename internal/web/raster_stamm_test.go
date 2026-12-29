package web

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Stammseiten im Rastermodus (0.82.368): Kopf, Info und Allgemein statt „Inhalt“.

// Jede Detailvorlage mit Reiterleiste und Haken (rec-pins) gehört zu einer Seite mit der geteilten
// Anordnung – und umgekehrt kennt jede Seite der Liste eine Vorlage mit rec-pins.
func TestRasterStammPages(t *testing.T) {
	// Vorlage → Seite (BaseData.Page), wie in pageExtraUses
	want := map[string]string{
		"fault_detail": "faults", "ticket_detail": "tickets", "task_detail": "tasks", "project_detail": "projects",
		"kvp_detail": "kvp", "setup_detail": "setup", "infra_detail": "infrastructure", "inventory_detail": "inventory",
		"user_detail": "users", "maintenance_detail": "maintenance", "storage_detail": "storage", "partner_detail": "directory",
		"gauge_detail": "gauges", "lab_detail": "lab", "tooling_detail": "tooling",
	}
	files, err := filepath.Glob(filepath.Join("..", "..", "web", "templates", "*.gohtml"))
	if err != nil || len(files) == 0 {
		t.Fatalf("keine Vorlagen: %v", err)
	}
	found := map[string]bool{}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), `{{template "rec-pins"`) {
			continue
		}
		name := strings.TrimSuffix(filepath.Base(f), ".gohtml")
		page, ok := want[name]
		if !ok {
			t.Errorf("%s hat Reiter mit Haken, steht aber nicht in der Liste der Stammseiten (raster_layout.go, rasterStammPages)", name)
			continue
		}
		found[name] = true
		if !rasterStammPages[page] || rasterPageKey(page) != page {
			t.Errorf("%s: Seite %q fehlt in rasterStammPages oder im Register der Seiten", name, page)
		}
	}
	for name := range want {
		if !found[name] {
			t.Errorf("%s hat keine Reiter mit Haken mehr – Liste der Stammseiten bereinigen", name)
		}
	}
	if len(rasterStammPages) != 15 {
		t.Errorf("rasterStammPages: %d Seiten, erwartet 15", len(rasterStammPages))
	}
}

// Die Grundanordnung einer Stammseite sieht aus wie bisher: Baum links, darüber durchgehend der Kopf,
// links Info, rechts Allgemein – ohne Überlappung.
func TestRasterStammProgram(t *testing.T) {
	got := rasterProgram(rasterStammDefs)
	want := []rasterBlock{
		{Key: "tree", Col: 1, Row: 1, Span: 3, Height: 12},
		{Key: "kopf", Col: 4, Row: 1, Span: 9, Height: 3},
		{Key: "info", Col: 4, Row: 4, Span: 4, Height: 9},
		{Key: "allgemein", Col: 8, Row: 4, Span: 5, Height: 9},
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
	// der Kopf ist der Mindestbaustein
	if d, _ := rasterDefByKey("kopf"); !d.Fixed {
		t.Error("Kopfbereich muss immer sichtbar sein")
	}
	if rasterDefsFor("infrastructure")[1].Key != "kopf" || rasterDefsFor("direktlinks")[1].Key != "detail" {
		t.Error("rasterDefsFor: Stammseite hat Kopf, andere Seiten den Inhalt")
	}
}

// Eine ältere Anordnung mit „Inhalt“ wird im selben Rechteck in Kopf, Info und Allgemein zerlegt;
// danach ist sie stabil (ein zweiter Lauf ändert nichts).
func TestRasterUpgrade(t *testing.T) {
	old := []rasterBlock{{Key: "tree", Col: 1, Row: 1, Span: 3, Height: 6}, {Key: "detail", Col: 4, Row: 1, Span: 9, Height: 6}}
	up := rasterUpgrade(old, rasterStammDefs)
	got := rasterNormalize(up, rasterStammDefs)
	byKey := map[string]rasterBlock{}
	for _, b := range got {
		byKey[b.Key] = b
	}
	if _, ok := byKey["detail"]; ok {
		t.Fatalf("detail bleibt: %+v", got)
	}
	k, i, a := byKey["kopf"], byKey["info"], byKey["allgemein"]
	if k.Row != 1 || k.Col != 4 || k.Span != 9 || k.Height != 1 {
		t.Errorf("Kopf: %+v", k)
	}
	if i.Col != 4 || i.Row != 2 || i.Height != 5 || a.Row != 2 || a.Height != 5 || i.Col+i.Span != a.Col || a.Col+a.Span != 13 {
		t.Errorf("Info %+v, Allgemein %+v", i, a)
	}
	if again := rasterUpgrade(up, rasterStammDefs); len(again) != len(up) {
		t.Errorf("zweiter Lauf: %+v", again)
	}
	// Seiten ohne Aufteilung behalten den Inhalt
	if same := rasterUpgrade(old, rasterDefs); len(same) != 2 || same[1].Key != "detail" {
		t.Errorf("andere Seiten: %+v", same)
	}
	// verborgene Zusatzbausteine bleiben, der Inhalt ist nie versteckt
	o2 := []rasterBlock{{Key: "detail", Col: 1, Row: 1, Span: 12, Height: 2, Hidden: true}}
	for _, b := range rasterNormalize(rasterUpgrade(o2, rasterStammDefs), rasterStammDefs) {
		if b.Key == "kopf" && b.Hidden {
			t.Error("Kopf versteckt")
		}
	}
}

// Rechteck der drei Bausteine als „detail“ für den ungeteilten Inhalt (Liste ohne gewählten Eintrag).
func TestRasterStammStyleUnion(t *testing.T) {
	l := rasterProgram(rasterStammDefs)
	s := string(rasterStyle(l))
	for _, w := range []string{"--wt-rows:12", "--rb-kopf-c:4 / span 9", "--rb-info-r:4 / span 9", "--rb-allgemein-c:8 / span 5", "--rb-detail-c:4 / span 9", "--rb-detail-r:1 / span 12"} {
		if !strings.Contains(s, w) {
			t.Errorf("Stil ohne %q: %s", w, s)
		}
	}
	// Info ausgeblendet: das Rechteck schrumpft nicht unter Kopf und Allgemein
	for i := range l {
		if l[i].Key == "info" {
			l[i].Hidden = true
		}
	}
	if s := string(rasterStyle(l)); !strings.Contains(s, "--rb-detail-c:4 / span 9") || strings.Contains(s, "--rb-info-c") {
		t.Errorf("Info ausgeblendet: %s", s)
	}
	if c := rasterClass(l); c != " wt-raster wt-rno-info wt-rno-kennzahlen wt-rno-schnellstart" {
		t.Errorf("Klasse: %q (Kopf, Info, Allgemein sind keine Zusatzbausteine)", c)
	}
	if _, ok := rasterDetailUnion([]rasterBlock{{Key: "tree", Col: 1, Row: 1, Span: 3, Height: 6}}); ok {
		t.Error("ohne Inhaltsbausteine kein Rechteck")
	}
}

// Speichern: Seite mit geteilter Anordnung verlangt Kopf (oder alten Inhalt); die Bausteine anderer
// Seiten werden nicht übernommen.
func TestRasterSanitizeStamm(t *testing.T) {
	if _, ok := rasterSanitize("faults", []rasterBlock{{Key: "tree", Col: 1, Row: 1, Span: 3, Height: 6}}); ok {
		t.Error("ohne Inhalt ungültig")
	}
	list, ok := rasterSanitize("infrastructure", []rasterBlock{{Key: "kopf", Col: 1, Row: 1, Span: 12, Height: 2}, {Key: "info", Col: 1, Row: 3, Span: 5, Height: 8}, {Key: "allgemein", Col: 6, Row: 3, Span: 7, Height: 8}, {Key: "evil", Col: 1, Row: 1, Span: 1, Height: 1}})
	if !ok {
		t.Fatal("gültige Anordnung abgelehnt")
	}
	keys := []string{}
	for _, b := range list {
		keys = append(keys, b.Key)
	}
	if strings.Join(keys, ",") != "tree,kopf,info,allgemein,kennzahlen,schnellstart" {
		t.Errorf("Bausteine: %v", keys)
	}
	// alter Client sendet „Inhalt“: wird zerlegt
	list, ok = rasterSanitize("tickets", []rasterBlock{{Key: "tree", Col: 1, Row: 1, Span: 3, Height: 6}, {Key: "detail", Col: 4, Row: 1, Span: 9, Height: 6}})
	if !ok || len(list) != 6 {
		t.Fatalf("alter Inhalt: %+v", list)
	}
	// andere Seite: Kopf allein zählt, bekommt aber den Inhalt in der Grundlage
	list, ok = rasterSanitize("direktlinks", []rasterBlock{{Key: "kopf", Col: 1, Row: 1, Span: 12, Height: 2}})
	if !ok {
		t.Fatal("Seite ohne Aufteilung")
	}
	for _, b := range list {
		if b.Key == "kopf" || b.Key == "info" {
			t.Errorf("Baustein %q gehört nicht zur Seite", b.Key)
		}
	}
}

// Eigene Anordnung mit dem alten „Inhalt“ wird auf Stammseiten beim Anzeigen zerlegt (Klasse und Lage am Raster);
// Boot-Daten tragen die drei Bausteine und die Grundanordnung.
func TestRasterViewStammLegacyLayout(t *testing.T) {
	tv := &treeView{Kind: "faults", Plural: "Störungen"}
	b := &BaseData{Page: "faults"}
	own, _ := json.Marshal([]rasterBlock{{Key: "tree", Col: 1, Row: 1, Span: 3, Height: 6}, {Key: "detail", Col: 4, Row: 1, Span: 9, Height: 6}})
	v := buildRasterView(b, tv, "faults", own, nil, false)
	if !v.On || v.Boot.Source != "own" || v.Class != " wt-raster" {
		t.Fatalf("eigene Anordnung: %+v", v)
	}
	for _, w := range []string{"--rb-kopf-c:4 / span 9", "--rb-info-c:", "--rb-allgemein-c:", "--rb-detail-c:4 / span 9", "--rb-detail-r:1 / span 6"} {
		if !strings.Contains(string(v.Style), w) {
			t.Errorf("Stil ohne %q: %s", w, v.Style)
		}
	}
	keys := []string{}
	for _, d := range v.Boot.Defs {
		keys = append(keys, d.Key)
	}
	if strings.Join(keys, ",") != "tree,kopf,info,allgemein" {
		t.Errorf("Bausteine im Datenblock: %v", keys)
	}
	plain := buildRasterView(b, tv, "faults", nil, nil, false)
	if plain.On || plain.Class != "" || plain.Boot.Source != "program" {
		t.Errorf("ohne Anordnung bleibt die Seite wie vorher: %+v", plain)
	}
}

// Die Skripte und Formen, die den Inhalt teilen und die Knöpfe ins Band legen, hängen aneinander:
// Vorlagen markieren die Leiste, das Stil blendet sie im neuen Rahmen aus, pdh-std.js sendet das Formular.
func TestStammMenuBandWiring(t *testing.T) {
	root := filepath.Join("..", "..", "web")
	read := func(p ...string) string {
		b, err := os.ReadFile(filepath.Join(append([]string{root}, p...)...))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	css := read("static", "ui", "pdh.css")
	if !regexp.MustCompile(`html\.frame-ui \.rec-actbar,html\.frame-ui \.rec-actbtn\{display:none\}`).MatchString(css) {
		t.Error("pdh.css blendet .rec-actbar/.rec-actbtn im neuen Rahmen nicht aus")
	}
	for _, f := range []string{"infra_detail", "inventory_detail", "user_detail", "storage_detail"} {
		if !strings.Contains(read("templates", f+".gohtml"), `class="rec-actbar"`) {
			t.Errorf("%s: Leiste mit Speichern/Abbrechen nicht markiert (rec-actbar)", f)
		}
	}
	for _, f := range []string{"fault_detail", "ticket_detail", "task_detail"} {
		if !strings.Contains(read("templates", f+".gohtml"), "rec-actbtn") {
			t.Errorf("%s: Speichern-Knopf nicht markiert (rec-actbtn)", f)
		}
	}
	std := read("static", "ui", "pdh-std.js")
	for _, w := range []string{".rec-actbar", ".rec-actbtn", "recSubmit", "data-rec-dirty"} {
		if !strings.Contains(std, w) {
			t.Errorf("pdh-std.js ohne %q", w)
		}
	}
	frame := read("templates", "frame.gohtml")
	if !strings.Contains(frame, `uiURL "pdh-stamm.js"`) {
		t.Error("frame.gohtml lädt pdh-stamm.js nicht")
	}
	if i, j := strings.Index(frame, `uiURL "pdh-stamm.js"`), strings.Index(frame, `uiURL "pdh-raster.js"`); i < 0 || j < 0 || i > j {
		t.Error("pdh-stamm.js muss vor pdh-raster.js laden")
	}
	pins := read("static", "ui", "pdh-pins.js")
	if !strings.Contains(pins, "rec-pin-col") || !strings.Contains(pins, "relayout") {
		t.Error("pdh-pins.js: Behälter der angehakten Reiter fehlt")
	}
	wcss := read("static", "ui", "worktree.css")
	for _, w := range []string{".wt.wt-split>.wt-main{display:contents}", `.wt-rh[data-rh="kopf"]`, `.wt-rh[data-rh="info"]`, `.wt-rh[data-rh="allgemein"]`} {
		if !strings.Contains(wcss, w) {
			t.Errorf("worktree.css ohne %q", w)
		}
	}
}

// Speichern und Abbrechen für Formulare der Vorgangsseiten stehen im Band („Bearbeiten“) und laufen über die Standardtasten.
func TestRecSaveItems(t *testing.T) {
	b := &BaseData{}
	items := recSaveItems(b)
	if len(items) != 2 || items[0].Action != "std-save" || items[1].Action != "std-cancel" {
		t.Fatalf("%+v", items)
	}
	for _, it := range items {
		if it.Idle == "" { // ohne Änderung grau mit Grund (pdh-std.js)
			t.Errorf("%q ohne Grund für den Ruhezustand", it.Label)
		}
		found := false
		for _, a := range ribbonActions {
			if a == it.Action {
				found = true
			}
		}
		if !found {
			t.Errorf("Aktion %q fehlt in ribbonActions", it.Action)
		}
	}
}
