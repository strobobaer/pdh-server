package web

import (
	"strings"
	"testing"
)

func verwItems(keys ...string) []navItem {
	pages := map[string]string{"users": "users", "orgunits": "org_units", "orgchart": "orgchart", "roles": "roles", "core": "core-settings", "network": "network", "backup": "backup"}
	hrefs := map[string]string{"users": "/users", "orgunits": "/admin/org-units", "orgchart": "/admin/orgchart", "roles": "/admin/roles", "core": "/core/settings", "network": "/admin/network", "backup": "/admin/backup"}
	var out []navItem
	for _, k := range keys {
		out = append(out, navItem{Key: k, Label: k, Href: hrefs[k], Page: pages[k]})
	}
	return out
}

func verwBase(page string, keys ...string) *BaseData {
	b := &BaseData{Lang: "de", NewFrame: true, Page: page}
	b.Rail.Current = "verwaltung"
	b.Rail.Tabs = verwItems(keys...)
	return b
}

func verwTabKeys(ts []ribbonTab) string {
	var k []string
	for _, t := range ts {
		k = append(k, t.Key)
	}
	return strings.Join(k, ",")
}

func tabByKey(ts []ribbonTab, k string) *ribbonTab {
	for i := range ts {
		if ts[i].Key == k {
			return &ts[i]
		}
	}
	return nil
}

func TestVerwaltungThreeTabs(t *testing.T) {
	all := []string{"users", "orgunits", "orgchart", "roles", "core", "network", "backup"}
	pa := pageActs{Band: []ribbonGroup{{Label: "Seite", Items: []ribbonItem{{Key: "x"}}}}}
	tabs, carried := verwaltungTabs(verwBase("users", all...), pa)
	if verwTabKeys(tabs) != "verw-system,verw-people,verw-roles" || !carried {
		t.Fatalf("Reiter %q carried=%v", verwTabKeys(tabs), carried)
	}
	if tabs[0].Label != "Systemeinstellungen" || tabs[0].Href != "/core/settings" || tabs[1].Href != "/users" || tabs[2].Href != "/admin/roles" {
		t.Errorf("Beschriftung/Ziele: %+v", tabs)
	}
	// aktiv: Benutzerliste, Abteilungen, Organigramm → „Benutzer & Abteilungen“; Rollen → Rollen; andere Seiten → System
	for page, want := range map[string]string{"users": verwTabPeople, "org_units": verwTabPeople, "orgchart": verwTabPeople,
		"roles": verwTabRoles, "network": verwTabSystem, "backup": verwTabSystem, "core-settings": verwTabSystem} {
		ts, _ := verwaltungTabs(verwBase(page, all...), pa)
		for _, tb := range ts {
			if (tb.Key == want) != tb.Selected || (tb.Key == want) != tb.Page || (tb.Key == want) != (len(tb.Groups) > 0) {
				t.Errorf("Seite %s: Reiter %s Selected=%v Page=%v Gruppen=%d (erwartet aktiv: %s)", page, tb.Key, tb.Selected, tb.Page, len(tb.Groups), want)
			}
		}
	}
	// Einstellbaum: aktiv auch auf einer Seite ohne Eintrag unter den Reitern
	b := verwBase("irgendwas", all...)
	b.Settings = &settingsFrame{}
	if ts, _ := verwaltungTabs(b, pa); !tabByKey(ts, verwTabSystem).Selected {
		t.Error("Einstellbaum: Reiter Systemeinstellungen nicht aktiv")
	}
	// Person (Kind people) → Benutzer & Abteilungen, Rollenbaum → Rollen
	b = verwBase("users", all...)
	b.People = &peopleFrame{Kind: "people"}
	if ts, _ := verwaltungTabs(b, pa); !tabByKey(ts, verwTabPeople).Selected {
		t.Error("Personenbaum: falscher Reiter")
	}
	b.People = &peopleFrame{Kind: "roles"}
	if ts, _ := verwaltungTabs(b, pa); !tabByKey(ts, verwTabRoles).Selected {
		t.Error("Rollenbaum: falscher Reiter")
	}
}

// Ein Reiter nur, wenn seine Seiten sichtbar sind.
func TestVerwaltungTabsOnlyVisible(t *testing.T) {
	pa := pageActs{}
	ts, _ := verwaltungTabs(verwBase("users", "users"), pa)
	if verwTabKeys(ts) != "verw-people" {
		t.Errorf("nur Benutzer: %q", verwTabKeys(ts))
	}
	ts, _ = verwaltungTabs(verwBase("network", "network", "backup"), pa)
	if verwTabKeys(ts) != "verw-system" || ts[0].Href != "/admin/network" {
		t.Errorf("nur Einstellungsseiten: %q %+v", verwTabKeys(ts), ts)
	}
	ts, _ = verwaltungTabs(verwBase("roles", "roles"), pa)
	if verwTabKeys(ts) != "verw-roles" {
		t.Errorf("nur Rollen: %q", verwTabKeys(ts))
	}
}

// ribbonFor: in der Verwaltung genau drei Bereichsreiter; andere Bereiche behalten ihre Reiter.
func TestRibbonVerwaltungTabs(t *testing.T) {
	b := verwBase("network", "users", "roles", "core", "network", "backup")
	b.Rail.Areas = []navArea{{Key: "verwaltung", Label: "Verwaltung"}}
	count := 0
	var seiten int
	for _, tb := range ribbonFor(b) {
		if tb.Band {
			count++
		}
		if tb.Key == "seite" {
			seiten++
		}
	}
	if count != 3 || seiten != 0 {
		t.Errorf("Bereichsreiter %d, Rückfall-Reiter %d", count, seiten)
	}
	b2 := verwBase("tickets", "users", "roles", "core")
	b2.Rail.Current = "vorgaenge"
	b2.UserName = "Anna" // angemeldet: die Übersicht des Bereichs steht vorn
	n, overview := 0, 0
	for _, tb := range ribbonFor(b2) {
		if tb.Band {
			n++
		}
		if tb.Key == "uebersicht" {
			overview++
		}
	}
	// außerhalb der Verwaltung bleibt jede Unterseite ein Reiter, dazu vorn die Übersicht des Bereichs
	if n != 4 || overview != 1 {
		t.Errorf("anderer Bereich: %d Reiter, Übersicht %d", n, overview)
	}
	// die Gruppe „Oberfläche“ unter Ansicht entfällt (Gestaltung und Seitenaufbau stehen im Einstellbaum)
	for _, tb := range ribbonFor(b) {
		for _, g := range tb.Groups {
			for _, it := range g.Items {
				if it.Key == "m-ui" || it.Key == "ui-catalog" && tb.Key == "ansicht" {
					t.Errorf("Oberfläche noch im Band %s", tb.Key)
				}
			}
		}
	}
}
