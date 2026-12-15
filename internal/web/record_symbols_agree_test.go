package web

import (
	"context"
	"strings"
	"testing"
)

// TestKindIconsAgree: das Symbol einer Vorgangsart ist überall dasselbe wie recordIcon(art)
// (Register, /admin/icons). Verglichen wird zur Laufzeit an jeder Stelle, die eine Art mit
// Symbol zeigt – mit geänderten Symbolen im Register, damit eine Stelle mit festem Wert
// auffällt, auch wenn ihr Wert zufällig der Vorgabe gleicht.
func TestKindIconsAgree(t *testing.T) {
	iconMu.Lock()
	old := iconOverrides
	iconOverrides = map[string]string{}
	for _, d := range recordKindDefs {
		iconOverrides[d.IconKey] = "ti-test-" + strings.ReplaceAll(d.Module, "_", "-")
	}
	iconMu.Unlock()
	t.Cleanup(func() { iconMu.Lock(); iconOverrides = old; iconMu.Unlock() })

	check := func(site, module, got string) {
		t.Helper()
		if want := recordIcon(module); got != want {
			t.Errorf("%s (%s): Symbol %q, erwartet recordIcon = %q", site, module, got, want)
		}
	}

	// Terminal: Vorgangsarten der Seite „Vorgänge“, Vorgangsleiste und Zeit
	for _, k := range append(append([]vorgKind{}, vorgKinds...), vorgMaintKind) {
		check("terminal_vorgaenge.go vorgKinds", k.Type, k.Icon())
	}
	// Anlagen-Historie
	for _, m := range infraHistoryModules {
		if _, ok := recordKindDefOf(m.Key); ok {
			check("infra_history.go", m.Key, m.Icon())
		}
	}
	// Kalender
	for _, k := range calKinds {
		if _, ok := recordKindDefOf(k.Key); ok {
			check("calendar_board.go", k.Key, k.Icon())
			check("calendar_board.go Chip", k.Key, calChipFor(k).Icon)
		}
	}
	// Menü und Bereichsleiste
	for key, module := range navKindModule {
		d, ok := navDefByKey(key)
		if !ok {
			t.Errorf("nav.go: kein Eintrag %q", key)
			continue
		}
		check("nav.go "+key, module, navItemFor(&BaseData{}, d).Icon)
	}
	// Schnellstart: Neu-Arten
	for _, a := range []string{"fault", "ticket", "task", "maintenance"} {
		check("quickstart.go", a, quickNewIcon(a))
	}
	// Menüband der Vorgangsarten: Taste „Neu“
	for art, defs := range workNewDefs {
		for _, d := range defs {
			if d.Key == "new-"+art && art != "setup" { // Rüstzeit anlegen und Einzelauftrag sind „+“-Aktionen, kein Art-Symbol
				check("work_ribbon.go", art, workNewIcon(art, d))
			}
		}
	}
	// Zuweisung: Kopf je Art
	for _, def := range unassignedKinds {
		if _, ok := recordKindDefOf(def.kind); ok {
			check("assignment_new.go", def.kind, unassignedIcon(def.kind, def.icon))
		}
	}
	// Chat-Karten
	for _, c := range chatLinkTypes {
		if _, ok := recordKindDefOf(c.refType); ok {
			check("chat_actions.go", c.refType, c.Icon())
		}
	}
	// Infoseite der Anlage (Gruppen) und Datensatz-Module
	for _, k := range assetKinds {
		check("asset_info.go", k.Key, assetKindIcon(k.Key))
	}
	for module := range recordModules {
		if _, ok := recordKindDefOf(module); ok {
			check("pdh_system.go recordModules", module, recordModuleIcon(module))
		}
	}
	// Startseiten-Widget „Schnellzugriff“
	acts, err := loadQuickActions(nil, context.Background(), "", WidgetInstance{}, func(string) bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]string{"Störung melden": "fault", "Ticket anlegen": "ticket", "Idee einreichen": "kvp",
		"Rüstzeit erfassen": "setup", "Wartung": "maintenance_task"}
	for _, a := range acts.([]quickAction) {
		if module, ok := byName[a.Name]; ok {
			check("dashboard_widgets.go "+a.Name, module, a.Icon)
		}
	}
}
