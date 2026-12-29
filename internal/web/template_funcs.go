package web

import (
	"fmt"
	"html/template"
	"strings"
	"time"

	"pdh"
)

// TerminalDownloadURL: neueste Ausgabe der Terminal-Software (Pi-Abbild, Windows-Setup).
const TerminalDownloadURL = "https://github.com/strobobaer/hmi-kiosk-pi/releases/latest"

func TemplateFuncs() template.FuncMap {
	m := template.FuncMap{
		"costRateDay": costRateDefaultDay,
		"appVersion": pdh.Version,
		// Farbton für Erledigtes im Seitenkopf (done_tint.go)
		"doneTint": doneTintStyle,
		// Adresse der Symbol-Stildatei mit Version und Kennung (iconcss.go)
		"iconCSSHref": iconCSSHref,
		// Hauptdatei, Nachlade-Skript und Rest-Datei fuer den Seitenkopf (iconcss.go)
		"iconCSSLinks": iconCSSLinks,
		// mitgelieferte Bibliothek: /vendor/<Version>/<Baustein>/<Datei> (vendor.go)
		"vendorURL":    vendorURL,
		"uiURL":        uiURL, // eigene Oberfläche: /vendor/<Version>/ui/<Datei> (ui_assets.go)
		"css":          templateCSS,
		"grafanaColor": grafanaColorCSS,   // Kachelfarbe Statistik (grafana.go)
		"listRows":     listRows,          // Zeilen eines Listen-Widgets (widget_vorgaenge.go)
		"listCounter":  listCounter,       // Zählzeile des Widgets „Aktuelle Störungen“
		"listCols":     listCols,          // Board-Spalten des Widgets
		"wvArt":        widgetArt,         // gewählte Art des Widgets „Aktuelle Störungen“
		"wvCounterOn":  widgetCounterOn,   // Zähler angeschaltet?
		"wvDays":       widgetDays,        // Zeitspanne der Fälligkeit (Tage)
		"dwDevices":    dwDeviceList,     // „Anzeigen auf“ der Startseiten-Kacheln (dashboard_widgets.go)
		"dwBgColors":   dwBgColorList,     // Hintergrund der Startseiten-Kacheln (dashboard_widgets.go)
		"grafanaRanges":    grafanaRangeList,   // Zeitraum des Widgets „Grafana“ (grafana_widget.go)
		"grafanaRefreshes": grafanaRefreshList, // Aktualisierung des Widgets „Grafana“
		"quickAreas":   quickAreaChoices,  // Bereiche für das Widget Schnellstart (quickstart.go)
		"gridCard":     gridTemplateCard,  // leere Kachel für die Rastervorlage (widget_grid.go)
		"obOptions":    obligationOptions, // Auswahllisten der Angaben je Art im Reiter „Prüfungen & Nachweise“
		"dict":         templateDict,
		"askNamed":     askNamed,
		// Typen einer Typgruppe mit Leerzeichen (Anlagen-Picker data-infra-types, infra_type_groups.go)
		"infraGroupTypes": infraGroupTypes,
		"list":            templateList,
		"safeJS":          templateJS,
		"hasPrefix":       strings.HasPrefix,
		// Download-Seite der Terminal-Software (Link auf Terminal-Seiten)
		"terminalDownloadURL": func() string { return TerminalDownloadURL },
		"join":                strings.Join,
		// Serverzeit beim Ausliefern der Seite (Uhr in der Kopfleiste)
		"serverNowMs": func() int64 { return time.Now().UnixMilli() },
		// Symbol zum Schlüssel (icons.go): Vorgabe oder Änderung des Admins
		"icon": iconClass,
		// alle änderbaren Symbole als Map – für Skripte (window.PDH_ICONS)
		"iconMap": iconMapAll,
		// Symbol und Bezeichnung je Vorgangsart – für PDH_BOOT.kinds (record_symbols.go)
		"kindsBoot": kindsBoot,
		// Grenzen für das Verkleinern von Fotos vor dem Hochladen – für PDH_BOOT.upload (upload_limits.go)
		"uploadBoot": uploadBoot,
		// Symbol einer Vorgangsart (Modul) aus dem Register – für Vorlagen (record_symbols.go)
		"kindIcon": recordIcon,
		// Verweis auf einen KVP-Vorschlag mit den Filtern der Liste (kvp_tree.go)
		// Fortlaufende Vorgangsnummer „ST-0012“ (Migration 447): vorgNr "fault" .Number
		"vorgNr":       vorgNr,
		"railLabel":    railLabel, // Trennstelle für lange Bereichsnamen
		"prioWord":     severityWord, // low … critical als Wort, immer mit t: {{t (prioWord .Priority)}}
		"kvpDetailURL": kvpDetailURL,
		"kvpBriefURL":  kvpBriefURL,
	}
	for k, v := range i18nFuncs() { // t, lang, langs (Sprache wird je Ausgabe gebunden)
		m[k] = v
	}
	return m
}

func templateCSS(value interface{}) template.CSS {
	if value == nil {
		return ""
	}
	return template.CSS(fmt.Sprint(value))
}

func templateJS(value interface{}) template.JS {
	if value == nil {
		return ""
	}
	return template.JS(fmt.Sprint(value))
}

func templateDict(values ...interface{}) (map[string]interface{}, error) {
	if len(values)%2 != 0 {
		return nil, fmt.Errorf("dict erwartet key/value-paare")
	}

	result := make(map[string]interface{}, len(values)/2)
	for i := 0; i < len(values); i += 2 {
		key, ok := values[i].(string)
		if !ok {
			return nil, fmt.Errorf("dict key %d ist kein string", i)
		}
		result[key] = values[i+1]
	}
	return result, nil
}

func templateList(values ...interface{}) []interface{} {
	return values
}

// railLabel: Bereichsname in der schmalen Leiste links. „Betriebsmittel“ (am Handy auch „Vorgänge“) passt nicht in eine Zeile und
// bekommt eine weiche Trennstelle; sichtbar wird sie nur beim Umbruch.
func railLabel(s string) string {
	return strings.NewReplacer("Betriebsmittel", "Betriebs\u00admittel", "Vorgänge", "Vor\u00adgänge").Replace(s)
}
