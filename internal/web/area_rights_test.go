package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Bereichsrechte (0.82.184): ein Recht je Bereich blendet ihn aus. Start braucht keins.

func areaOffBase(off ...string) *BaseData {
	b := &BaseData{navCan: func(string) bool { return true }, CanViewInfra: true, CanManageUsers: true,
		CanManageRoles: true, CanCoreSettings: true, CanPlanner: true, CanProcurement: true, CanMS: true,
		CanServices: true, HasServices: true, CanServicesAdmin: true, CanStatistics: true}
	m := map[string]bool{}
	for _, k := range off {
		m[k] = true
	}
	applyHiddenAreas(b, defaultNavAssignment(), m)
	return b
}

func hiddenAreaList(v areaView) string {
	var out []string
	for _, a := range v.Areas {
		out = append(out, a.Key)
	}
	return " " + strings.Join(out, " ") + " "
}

func hiddenNavSet(g []navGroup) map[string]bool {
	out := map[string]bool{}
	for _, x := range g {
		for _, it := range x.Items {
			out[it.Key] = true
		}
	}
	return out
}

func TestAreaPermKeys(t *testing.T) {
	if areaPerm("start") != "" {
		t.Errorf("Start braucht kein Recht, bekam %q", areaPerm("start"))
	}
	keys := areaPermKeys()
	if len(keys) != len(navAreaDefs)-1 {
		t.Fatalf("Rechte: %v", keys)
	}
	// Das Recht eines Bereichs kann aus jeder Migration kommen (neue Bereiche
	// bringen ihre eigene mit).
	files, err := filepath.Glob(filepath.Join("..", "..", "migrations", "*.up.sql"))
	if err != nil || len(files) == 0 {
		t.Fatalf("Migrationen nicht gefunden: %v", err)
	}
	var raw []byte
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		raw = append(raw, b...)
	}
	for _, a := range navAreaDefs {
		if a.Key == "start" {
			continue
		}
		if !strings.Contains(string(raw), "'bereich."+a.Key+"'") {
			t.Errorf("Bereich %q hat kein Recht in der Migration", a.Key)
		}
	}
	if strings.Contains(string(raw), "'bereich.start'") {
		t.Error("für Start darf kein Recht angelegt werden")
	}
}

func TestHiddenNavKeys(t *testing.T) {
	off := hiddenNavKeys(defaultNavAssignment(), map[string]bool{"material": true, "planung": true})
	for _, k := range []string{"inventory", "storage", "purchases", "shifts", "calendar"} {
		if !off[k] {
			t.Errorf("%s sollte ausgeblendet sein", k)
		}
	}
	// Zeiterfassung steht auch in Start, Dashboard gehört zu Start, Hilfe zu keinem Bereich.
	for _, k := range []string{"time", "dashboard", "leitstand", "help", "chat", "faults"} {
		if off[k] {
			t.Errorf("%s darf nicht ausgeblendet sein", k)
		}
	}
	// Die Zuordnung der Firma gilt: ein Eintrag folgt dem Bereich, in dem er steht.
	moved := sanitizeNavAssignment(navAssignment{Areas: []navAssignedArea{{Key: "vorgaenge", Items: []string{"inventory", "faults"}}}})
	off = hiddenNavKeys(moved, map[string]bool{"material": true})
	if off["inventory"] {
		t.Error("nach Vorgänge verschobene Ersatzteile folgen Vorgänge")
	}
	if !off["storage"] {
		t.Error("Lager steht weiter in Material")
	}
}

func TestBuildAreasHidesAreas(t *testing.T) {
	b := areaOffBase("material", "vorgaenge")
	b.Page = "dashboard"
	prefs := uiAreaPrefs{Favorites: []string{"inventory", "faults", "infrastructure", "time"}}
	v := buildAreas(b, prefs)
	keys := hiddenAreaList(v)
	for _, k := range []string{"material", "vorgaenge"} {
		if strings.Contains(keys, " "+k+" ") {
			t.Errorf("Bereich %s sichtbar: %s", k, keys)
		}
	}
	for _, k := range []string{"start", "anlagen", "planung", "verwaltung"} {
		if !strings.Contains(keys, " "+k+" ") {
			t.Errorf("Bereich %s fehlt: %s", k, keys)
		}
	}
	var favs []string
	for _, f := range v.Favorites {
		favs = append(favs, f.Key)
	}
	if got := strings.Join(favs, " "); got != "infrastructure time" {
		t.Errorf("Favoriten: %q", got)
	}
	if v.HiddenPage {
		t.Error("Dashboard gehört zu Start")
	}
	// Seite eines ausgeblendeten Bereichs: keine Reiter, aber gemerkt (Band der Seite bleibt).
	b.Page = "inventory"
	v = buildAreas(b, uiAreaPrefs{})
	if v.Current != "" || len(v.Tabs) != 0 || !v.HiddenPage {
		t.Errorf("Current=%q Tabs=%d HiddenPage=%v", v.Current, len(v.Tabs), v.HiddenPage)
	}
}

func TestBuildNavHidesAreas(t *testing.T) {
	all := hiddenNavSet(buildNav(areaOffBase(), nil))
	none := areaOffBase()
	none.areaOff, none.navOff = nil, nil
	if len(all) != len(hiddenNavSet(buildNav(none, nil))) {
		t.Fatal("ohne ausgeblendeten Bereich muss das Menü gleich bleiben")
	}
	got := hiddenNavSet(buildNav(areaOffBase("vorgaenge"), nil))
	for _, k := range []string{"faults", "tickets", "tasks", "maintenance", "kvp", "projects", "setup", "downtime"} {
		if got[k] {
			t.Errorf("klassisches Menü zeigt %s", k)
		}
	}
	for _, k := range []string{"dashboard", "leitstand", "time", "inventory", "help"} {
		if !got[k] {
			t.Errorf("klassisches Menü ohne %s", k)
		}
	}
	// eigene Anordnung: ausgeblendete Einträge fehlen auch dort
	own := []navLayoutGroup{{Key: "g1", Label: "Meins", Items: []string{"faults", "inventory"}}}
	got = hiddenNavSet(buildNav(areaOffBase("vorgaenge"), own))
	if got["faults"] || !got["inventory"] {
		t.Errorf("eigene Anordnung: %v", got)
	}
}

func TestQuickItemHiddenArea(t *testing.T) {
	b := areaOffBase("vorgaenge")
	if _, ok := quickItem(b, "page:faults"); ok {
		t.Error("Seitenziel eines ausgeblendeten Bereichs angeboten")
	}
	if _, ok := quickItem(b, "new:fault"); !ok {
		t.Error("Neu anlegen bleibt an seinem eigenen Recht")
	}
	if _, ok := quickItem(b, "page:inventory"); !ok {
		t.Error("sichtbarer Bereich fehlt")
	}
}

// Die Firmenvorgabe gilt für alle: Wer selbst einen Bereich ausgeblendet hat,
// kann dessen Seiten dort trotzdem auswählen.
func TestQuickstartFirmOffersHiddenArea(t *testing.T) {
	d := QuickstartData{BaseData: *areaOffBase("vorgaenge")}
	has := func() bool {
		for _, o := range quickOptions(d.optionBase(), "vorgaenge", nil) {
			if o.Key == "page:faults" {
				return true
			}
		}
		return false
	}
	if has() {
		t.Error("eigene Auswahl: Seite eines ausgeblendeten Bereichs angeboten")
	}
	d.Firm = true
	if !has() {
		t.Error("Firmenvorgabe: Seite des Bereichs fehlt")
	}
	if !d.navOff["faults"] {
		t.Error("das Ausblenden der übrigen Seite darf sich nicht ändern")
	}
}

func TestRibbonKeepsPageBandOfHiddenArea(t *testing.T) {
	b := areaOffBase("verwaltung")
	b.Page = "ui-layout"
	b.Rail = buildAreas(b, uiAreaPrefs{})
	var page *ribbonTab
	tabs := ribbonFor(b)
	for i := range tabs {
		if tabs[i].Page {
			page = &tabs[i]
		}
	}
	if page == nil || len(page.Groups) == 0 {
		t.Fatal("Band der Seite fehlt")
	}
	for _, tab := range tabs {
		if tab.Key == "users" || tab.Key == "roles" || tab.Key == verwTabRoles || tab.Key == verwTabSystem {
			t.Errorf("Reiter %s eines ausgeblendeten Bereichs", tab.Key)
		}
		for _, g := range tab.Groups {
			for _, it := range g.Items {
				if it.Key == "fav" {
					t.Error("ausgeblendete Seite nicht als Favorit anbieten")
				}
			}
		}
	}
}

func TestPermCategoryAreas(t *testing.T) {
	for _, c := range permCategoryOrder {
		if c == areaPermCategory {
			return
		}
	}
	t.Error("Kategorie fehlt in permCategoryOrder")
}
