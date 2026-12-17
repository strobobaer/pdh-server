package web

import (
	"strings"
	"testing"
)

// Jeder Bereich außer Start und Verwaltung hat eine Übersicht; ihre Vorgabe nutzt nur Widgets,
// die es gibt und die auf der Übersicht laufen (nicht Tabelle/Zeitstrahl der Startseite).
func TestAreaOverviewDefaults(t *testing.T) {
	for _, a := range navAreaDefs {
		known := areaOverviewKnown(a.Key)
		if known == (a.Key == "start" || a.Key == "verwaltung") {
			t.Errorf("%s: Übersicht %v", a.Key, known)
		}
		if !known {
			continue
		}
		types := overviewDefaultTypes[a.Key]
		if len(types) == 0 {
			t.Errorf("%s: keine Vorgabe", a.Key)
		}
		def := overviewDefault(a.Key)
		if len(def) != len(types) {
			t.Errorf("%s: unbekannte Widgets in der Vorgabe %v", a.Key, types)
		}
		wb := overviewBoard(a.Key)
		for _, w := range def {
			if _, ok := wb.def(w.Type); !ok {
				t.Errorf("%s: %s nicht im Katalog der Übersicht", a.Key, w.Type)
			}
			if w.Type == "quickstart" && w.Config["area"] != a.Key {
				t.Errorf("%s: Schnellstart zeigt %q", a.Key, w.Config["area"])
			}
		}
		if got := layoutWidgets(def); len(got) != len(def) {
			t.Errorf("%s: Raster verliert Widgets", a.Key)
		}
	}
	for _, d := range overviewDefs {
		if d.Type == "vg_table" || d.Type == "vg_timeline" {
			t.Errorf("%s im Katalog der Übersicht", d.Type)
		}
	}
	if areaOverviewKnown("") || areaOverviewKnown("../x") {
		t.Error("unbekannter Bereich mit Übersicht")
	}
}

// Menüband: Reiter „Übersicht“ vorn in jedem Bereich mit Übersicht, auf der Übersicht mit dem Band
// Bearbeiten, Widget hinzufügen, Zurücksetzen und – nur mit Recht – „Als Standard für alle“.
func TestAreaOverviewRibbon(t *testing.T) {
	b := &BaseData{NewFrame: true, Page: "uebersicht", Lang: "de", UserName: "Anna", Rail: areaView{Current: "material"}, Overview: &overviewBand{Area: "material", Firm: true}}
	tabs := ribbonFor(b)
	var ov *ribbonTab
	for i := range tabs {
		if tabs[i].Key == "uebersicht" {
			ov = &tabs[i]
		}
	}
	if ov == nil || ov.Href != "/uebersicht/material" || !ov.Selected {
		t.Fatalf("Reiter „Übersicht“: %+v", ov)
	}
	pa := pageActions(b)
	for _, a := range []string{"grid-edit", "addw", "dash-reset", "area-standard"} {
		if !hasAction(pa.Band, a) {
			t.Errorf("Aktion %s fehlt", a)
		}
	}
	if pa.Std == nil {
		t.Error("ohne Speichern/Abbrechen")
	}
	b.Overview.Firm = false
	if hasAction(pageActions(b).Band, "area-standard") {
		t.Error("„Als Standard für alle“ ohne Recht")
	}
	// K5: am Terminal des Systembenutzers, in der Kurzsitzung vom Leitstand und ohne Anmeldung
	// kein Reiter „Übersicht“ (wie overviewUserOK)
	for _, nb := range []BaseData{
		{NewFrame: true, Page: "faults", Lang: "de", UserName: "Terminal", IsSystemUser: true, Rail: areaView{Current: "material"}},
		{NewFrame: true, Page: "faults", Lang: "de", UserName: "Anna", IsBoardVisit: true, Rail: areaView{Current: "material"}},
		{NewFrame: true, Page: "faults", Lang: "de", Rail: areaView{Current: "material"}},
	} {
		for _, tb := range ribbonFor(&nb) {
			if tb.Key == "uebersicht" {
				t.Errorf("Reiter „Übersicht“ für %+v", nb.UserName)
			}
		}
	}
	// Verwaltung und Start: kein Reiter „Übersicht“
	for _, cur := range []string{"start", "verwaltung"} {
		for _, tb := range ribbonFor(&BaseData{NewFrame: true, Page: "dashboard", Lang: "de", Rail: areaView{Current: cur}}) {
			if tb.Key == "uebersicht" {
				t.Errorf("%s mit Reiter „Übersicht“", cur)
			}
		}
	}
	found := false
	for _, k := range ribbonActions {
		found = found || k == "area-standard"
	}
	js := uiFile(t, "pdh-frame.js")
	if !found || !strings.Contains(js, "'area-standard': function") || !strings.Contains(js, "/uebersicht/") {
		t.Error("area-standard nicht verdrahtet")
	}
}

// Die Seite „Übersicht“ hat eine Seitenvorlage (Cockpit).
func TestAreaOverviewPageTemplate(t *testing.T) {
	for _, u := range pageExtraUses {
		if u.Page == "uebersicht" {
			if u.Tpl != tplCockpit {
				t.Errorf("Vorlage %s", u.Tpl)
			}
			return
		}
	}
	t.Error("Übersicht fehlt im Register der Seitenvorlagen")
}
