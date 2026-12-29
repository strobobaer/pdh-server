package web

// Echte Texte für die Prüfung der mitgelieferten Etiketten: kurz, typisch, lang und lange Wörter ohne Leerzeichen.

import "strings"

var labelTextSets = []string{"kurz", "typisch", "lang", "wort"}

func labelTextItem(kind, set string) labelItem {
	pick := func(v ...string) string {
		for i, s := range labelTextSets {
			if s == set {
				return v[i]
			}
		}
		return ""
	}
	name := pick("O-Ring", "Rillenkugellager 6205-2RSH beidseitig gedichtet",
		"Druckluftwartungseinheit mit automatischem Kondensatablass und Manometer 1/2 Zoll", "Hochtemperaturschmierstoffverteilerleistenbefestigungssatz")
	pn := pick("4711", "4711-6205-2RSH-C3", "HYD-2024-ZYL-0080-0045-0250-A3-LINKS", "A5E00278945601BXKQ7734900012")
	path := pick("Lager-Fach 3", "Halle 1-Regal A-Fach 3-Platz 2",
		"Zentrallager Halle Nord-Regalzeile 14-Regal B-Fachboden 3-Behälter Kugellager-Platz 12", "Ersatzteilzentrallager-Hochregallagerbereich-Kleinteilebehälter")
	const uuid = "019b1f6e-7a10-7c3e-9d55-0f2f6a1c8b77"
	switch kind {
	case "part":
		loc := strings.ReplaceAll(path, "-", " › ")
		if set == "typisch" {
			loc = "Halle 1 › Regal A › Fach 3 › Platz 2"
		}
		parts := strings.Split(loc, " › ")
		return labelItem{PartID: uuid, NodeID: uuid, PartNumber: pn, Name: name, Location: loc, LocationLeaf: parts[len(parts)-1],
			Category: pick("Dichtung", "Wälzlager", "Pneumatik und Druckluftaufbereitung", "Schmierstoffverteilungstechnik"), Unit: pick("St", "Stück", "Meter", "Packung"),
			MinQty: pick("4", "4", "1000", "25"), Manufacturer: pick("SKF", "SKF", "Schaeffler Technologies AG & Co. KG", "Hydraulikkomponentenwerke"),
			URL: "http://10.10.0.15:8090/inventory/" + uuid + "/booking?loc=" + uuid}
	case "asset", "it":
		it := labelItem{PartID: uuid, URL: "http://10.10.0.15:8090/a/" + uuid, Right: "QR scannen",
			PartNumber: pick("817", "SN 2024-00817", "SN-2024-00817-DE-0000453312-B", "S7Q4K12345VGHJ0098812345678901"), Category: strings.ReplaceAll(path, "-", " › ")}
		if kind == "asset" {
			it.LocationLeaf, it.NumKey, it.RightKey = pick("Presse 3", "Presse 3", "Verpackungslinie 4 Nord – Palettierroboter rechts", "Kunststoffspritzgussmaschine"), "Serien-Nr.", "Störung?"
			it.Name = pick("Maschine", "Maschine TSP 400", "Maschine Siemens Energy SIMATIC ET 200SP Safety Integrated", "Fertigungseinrichtungskomponente")
			return assetLabel("asset", it, "")
		}
		it.LocationLeaf, it.NumKey, it.RightKey = pick("SPS 2", "SPS Linie 2", "Schaltschrank Verpackung Nord – Steuerung Palettierer", "Datenerfassungsterminal"), "Serien-Nr.", "Problem?"
		it.Name = pick("PC", "Steuerung Siemens S7-1500", "Steuerung Siemens SIMATIC S7-1500 CPU 1518F-4 PN/DP", "Industriekommunikationsprozessor")
		return assetLabel("it", it, "192.168.110.220")
	}
	if kind == "tool" {
		return toolingLabel(toolingItem{ID: uuid, Number: "WZ-00012", Kind: pick("Sägeband", "Kreissägeblatt", "Zugspindelmesserkopf", "Hochleistungskreissägeblatt"),
			Name: pick("Messer 3", "Kreissägeblatt HM 350 × 3,2 Z84", "Kreissägeblatt Hartmetall mit Spanräumern für nasses Nadelholz 710 × 5,2 × 80 Z36", "Hartmetallkreissägeblattspanräumerausführung"),
			Engraved: pick("7", "A 12", "2024-0817-LINKS", "A5E00278945601"), StoragePath: strings.ReplaceAll(path, "-", " › ")}, "http://10.10.0.15:8090/werkzeuge/"+uuid)
	}
	return labelItem{Kind: "kanban", URL: "http://10.10.0.15:8090/k/" + uuid, Values: map[string]string{
		"no": pick("1/2", "2/3", "12/15", "12/15"), "name": name, "pn": pn, "qty": pick("5 St", "50 Stück", "1000 Meter", "25 Verpackungseinheiten"), "path": path,
		"infra": "Halle 1-Linie 2-Presse 3", "supplier": pick("SKF", "Muster GmbH", "Schaeffler Technologies AG & Co. KG Industrieaftermarket", "Hydraulikkomponentenvertriebsgesellschaft"),
		"contract": pick("RV 4", "RV 2026-004", "Rahmenvertrag 2026-004 Wälzlager und Lineartechnik", "RV2026004WAELZLAGERTECHNIK"), "lead": pick("5 Tage", "5 Tage", "120 Tage", "120 Tage"),
		"notes": pick("eilt", "Nur Originalteile", "Nur Originalteile verwenden. Bei Lieferverzug den Einkauf anrufen, Ersatz nur nach Freigabe durch die Instandhaltung.", "Chargenrückverfolgungspflichtig"),
		"empty": kanbanEmptyHint}}
}
