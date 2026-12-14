package web

import (
	"sort"
	"strings"
)

// Typgruppen der Anlagentypen: einzige Stelle „Typ → Bereich“. Schritt B
// ersetzt sie durch eine Tabelle (Entwurf Betriebsmittel, Abschnitt 4).
// Ein Typ ohne Eintrag gehört zu den Maschinen.
var infraTypeGroups = map[string]string{
	"vehicle":         "fleet",
	"trailer":         "fleet",
	"pressure_device": "pressure",
	"hydraulic_unit":  "pressure",
	"hose":            "pressure",
	"building":        "building",
	"building_part":   "building",
	"building_system": "building",
}

// infraTypeGroup: Typgruppe (machines, fleet, pressure, building) eines Typs.
func infraTypeGroup(typ string) string {
	if g, ok := infraTypeGroups[typ]; ok {
		return g
	}
	return "machines"
}

// infraGroupTypes: alle Typen einer Typgruppe, sortiert und mit Leerzeichen getrennt (Anlagen-Picker
// data-infra-types); unbekannte Gruppe oder „machines“ (ohne Einträge) → "".
func infraGroupTypes(group string) string {
	var out []string
	for typ, g := range infraTypeGroups {
		if g == group {
			out = append(out, typ)
		}
	}
	sort.Strings(out)
	return strings.Join(out, " ")
}

// infraTypeGroupLabel: Bezeichnung einer Typgruppe (deutsch, wird mit tr übersetzt).
func infraTypeGroupLabel(group string) string {
	switch group {
	case "fleet":
		return "Fuhrpark"
	case "pressure":
		return "Druckgeräte & Hydraulik"
	case "building":
		return "Gebäude"
	}
	return "Maschinen"
}

// infraMachineTabs: false für Typen ohne die Maschinen-Reiter (Rüsten, Einrichten,
// Stillstand): Ordner (group), Fahrzeuge, Anhänger, Schläuche und Gebäudeteile/-technik.
func infraMachineTabs(typ string) bool {
	switch typ {
	case "group", "vehicle", "trailer", "hose", "building_part", "building_system":
		return false
	}
	return true
}

// assetLinkSuppliesAllowed: nur Druckgeräte und Hydraulikaggregate dürfen
// Leitungen/Schläuche „versorgen“.
func assetLinkSuppliesAllowed(typ string) bool {
	return typ == "pressure_device" || typ == "hydraulic_unit"
}

// infraTypeLabelMap: Schlüssel → übersetzte Bezeichnung aller Anlagentypen
// (Datenblock pdh-boot, Anlagen-Picker).
func infraTypeLabelMap(lang string) map[string]string {
	out := make(map[string]string, len(infraTypes))
	for _, t := range infraTypes {
		out[t.Key] = tr(lang, t.Label)
	}
	return out
}
