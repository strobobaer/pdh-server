package web

import "testing"

// „Protokolle“ im Menüband führt für Personen mit dem Recht zum Server-Protokoll;
// „Protokollierung“ bleibt für die Wartungs- und Zeitprotokolle.
func TestRibbonProtocolsTabOpensServerLog(t *testing.T) {
	area := []navItem{{Key: "protocols", Href: "/protocols", Label: "Protokolle", Page: "protocols"}}
	cases := []struct {
		name string
		tabs []navItem
	}{
		{"im Bereich", area},
		{"eigener Reiter der Seite", nil},
	}
	all := func(string) bool { return true }
	for _, c := range cases {
		for _, canLogs := range []bool{true, false} {
			b := &BaseData{NewFrame: true, Page: "protocols", Title: "Protokolle", Lang: "de", UserName: "A",
				CanLogs: canLogs, navCan: all, Rail: areaView{Current: "daten", Tabs: c.tabs}}
			var found, keep int
			for _, tab := range ribbonFor(b) {
				switch tab.Label {
				case "Protokollierung":
					keep++
					if !tab.Selected || tab.Href != "/protocols?bereich=daten" {
						t.Errorf("%s (Recht %v): Protokollierung = %q, gewählt %v", c.name, canLogs, tab.Href, tab.Selected)
					}
				case "Protokolle":
					found++
					if toLog := tab.Href == "/admin/server-config/logs"; toLog != canLogs {
						t.Errorf("%s (Recht %v): Protokolle führt zu %q", c.name, canLogs, tab.Href)
					}
					// als Verweis gezeichnet (kein Seitenband), sonst öffnet der Klick nur das Band
					if canLogs && (tab.Page || tab.Selected || !tab.Band) {
						t.Errorf("%s: Protokolle ist kein Verweis: %+v", c.name, tab)
					}
				}
			}
			if keep != 1 {
				t.Errorf("%s (Recht %v): %d Reiter Protokollierung", c.name, canLogs, keep)
			}
			if c.tabs != nil && found != 1 {
				t.Errorf("%s (Recht %v): %d Reiter Protokolle", c.name, canLogs, found)
			}
		}
	}
}

// Ohne Eintrag „Protokolle“ im Band bekommt niemand einen zusätzlichen Reiter.
func TestRibbonNoExtraLogTab(t *testing.T) {
	b := &BaseData{NewFrame: true, Page: "dashboard", Lang: "de", UserName: "A", CanLogs: true,
		Rail: areaView{Current: "daten", Tabs: []navItem{{Key: "statistics", Href: "/statistics", Label: "Statistik", Page: "statistics"}}}}
	for _, tab := range ribbonFor(b) {
		if tab.Href == "/admin/server-config/logs" {
			t.Errorf("unerwarteter Reiter: %+v", tab)
		}
	}
}
