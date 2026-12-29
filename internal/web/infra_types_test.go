package web

import (
	"strings"
	"testing"

	"pdh"
	"pdh/internal/core/infrastructure"
)

func TestInfraTypeListsCoverEnum(t *testing.T) {
	vals, err := infrastructure.EnumValuesFromMigrations(pdh.Migrations())
	if err != nil {
		t.Fatal(err)
	}
	groups := map[string]bool{"machines": true, "fleet": true, "pressure": true, "building": true}
	known := map[string]bool{}
	labels := infraTypeLabelMap("de")
	for _, v := range vals {
		known[v] = true
		if _, ok := infraTypeOf(v); !ok {
			t.Errorf("%s fehlt in infraTypes", v)
		}
		if iconDefault("infra."+v) == "" {
			t.Errorf("%s hat kein Symbol", v)
		}
		if infraTypeLabel(v) == v {
			t.Errorf("%s hat keine Bezeichnung", v)
		}
		if !groups[infraTypeGroup(v)] {
			t.Errorf("%s hat keine gültige Typgruppe", v)
		}
		if labels[v] == "" {
			t.Errorf("%s fehlt in infraTypeLabelMap", v)
		}
	}
	for _, x := range infraTypes {
		if !known[x.Key] {
			t.Errorf("Typ %s ohne Enum-Wert", x.Key)
		}
	}
}

func TestInfraTypeGroups(t *testing.T) {
	for typ, want := range map[string]string{
		"vehicle": "fleet", "trailer": "fleet", "hose": "pressure", "pressure_device": "pressure",
		"hydraulic_unit": "pressure", "building_system": "building", "building_part": "building",
		"building": "building", "plant": "machines", "group": "machines", "unbekannt": "machines",
	} {
		if got := infraTypeGroup(typ); got != want {
			t.Errorf("infraTypeGroup(%s) = %s, erwartet %s", typ, got, want)
		}
	}
	for typ, want := range map[string]bool{
		"vehicle": false, "trailer": false, "hose": false, "building_part": false, "building_system": false, "group": false,
		"plant": true, "pressure_device": true, "building": true,
	} {
		if got := infraMachineTabs(typ); got != want {
			t.Errorf("infraMachineTabs(%s) = %v", typ, got)
		}
	}
	for typ, want := range map[string]bool{"pressure_device": true, "hydraulic_unit": true, "hose": false, "plant": false} {
		if got := assetLinkSuppliesAllowed(typ); got != want {
			t.Errorf("assetLinkSuppliesAllowed(%s) = %v", typ, got)
		}
	}
}

func TestInfraTypeColorsUseTokens(t *testing.T) {
	for _, k := range []string{"group", "vehicle", "trailer", "pressure_device", "hydraulic_unit", "hose", "building_part", "building_system"} {
		x, ok := infraTypeOf(k)
		if !ok {
			t.Fatalf("%s fehlt", k)
		}
		if !strings.Contains(x.Bg, "var(--") || strings.Contains(x.Bg, "#") || strings.Contains(x.Bg, "rgb(") || strings.Contains(x.Bg, "rgba(") {
			t.Errorf("%s: Farbe %q nicht aus den Tokens", k, x.Bg)
		}
	}
}

func TestWorkTreeKeptEquipment(t *testing.T) {
	for _, k := range []string{"vehicle", "pressure_device", "building_part", "plant", "drying_chamber"} {
		if !workTreeKept(k) {
			t.Errorf("workTreeKept(%s) soll true sein", k)
		}
	}
	for _, k := range []string{"hose", "group", "device"} {
		if workTreeKept(k) {
			t.Errorf("workTreeKept(%s) soll false sein", k)
		}
	}
}
