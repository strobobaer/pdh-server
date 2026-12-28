package web

// Mit PDH-Updates gelieferte Vorschriften für prüfpflichtige Betriebsmittel. Sie erscheinen unter
// Wissen › Rechtsquellen nur als Vorschlag (legal_updates.go). Grundlage und Abrufdatum:
// docs/superpowers/notes/2026-12-14-rechtsquellen-betriebsmittel.md. Keine Normtexte, keine
// Rechtsberatung; Kurzfassungen sind eigene Worte.
//
// Ändert sich ein Eintrag (neue Ausgabe, neuer Link), Rev hochzählen: Dann wird er erneut
// vorgeschlagen. Ersetzt eine neue Vorschrift eine alte, bekommt sie einen eigenen Schlüssel und
// Replaces = Schlüssel der alten.

import "net/url"

type legalShipped struct {
	Key, Replaces                  string
	Rev                            int
	Title, Citation, URL           string
	Edition, Retrieved, Mark, Kind string
	Auto                           bool // prüfbar bei gesetze-im-internet.de
	// Seen: Nennt die Quelle keinen Stand, der Inhaltsstand am Abrufdatum, wie ihn legalStateFromZip
	// bildet. Der Betrieb sieht daran auch Änderungen, die vor seinem ersten Abruf lagen.
	Seen string
}

// form: der Eintrag als Formular (dieselben Prüfungen wie bei Handeingabe).
func (e legalShipped) form() url.Values {
	mode := "manual"
	if e.Auto {
		mode = "auto"
	}
	return url.Values{"title": {e.Title}, "citation": {e.Citation}, "url": {e.URL}, "edition": {e.Edition},
		"retrieved_on": {e.Retrieved}, "mark": {e.Mark}, "kind": {e.Kind}, "check_mode": {mode}}
}

const (
	legalRetrieved = "2026-12-14"
	legalGII       = "https://www.gesetze-im-internet.de"
	legalBGN       = "https://vorschriften.bgn-branchenwissen.de/daten"
)

// gii: Gesetz oder Verordnung bei gesetze-im-internet.de; edition ist die dortige Standangabe.
func legalLaw(key, title, citation, path, edition string) legalShipped {
	return legalShipped{Key: key, Rev: 1, Title: title, Citation: citation, URL: legalGII + path,
		Edition: edition, Retrieved: legalRetrieved, Mark: "G", Kind: "gesetz", Auto: true}
}

// read setzt ein eigenes Abrufdatum statt legalRetrieved.
func (e legalShipped) read(day string) legalShipped {
	e.Retrieved = day
	return e
}

// seen: Inhaltsstand einer Quelle ohne Standangabe (siehe Seen).
func (e legalShipped) seen(state string) legalShipped {
	e.Seen = state
	return e
}

// legalRef: alles andere – nur verlinkt, von Hand geprüft.
func legalRef(key, title, citation, link, edition, mark, kind string) legalShipped {
	return legalShipped{Key: key, Rev: 1, Title: title, Citation: citation, URL: link,
		Edition: edition, Retrieved: legalRetrieved, Mark: mark, Kind: kind}
}

const (
	legalStandBetrSichV = "Zuletzt geändert durch Art. 27 G v. 18.12.2025 I Nr. 347"
	legalStandAwSV      = "Geändert durch Art. 256 V v. 19.6.2020 I 1328"
	legalStandStVZO     = "Zuletzt geändert durch Art. 1 V v. 10.6.2024 I Nr. 191"
)

var legalCatalog = []legalShipped{
	legalLaw("bm-betrsichv", "BetrSichV – Betriebssicherheitsverordnung",
		"BetrSichV §3 Abs. 6 (Art, Umfang und Fristen der Prüfungen festlegen), §14 (Prüfung von Arbeitsmitteln durch befähigte Personen, Aufzeichnung), §§15–16 und Anhang 2 (überwachungsbedürftige Anlagen, u. a. Druckanlagen)",
		"/betrsichv_2015/", legalStandBetrSichV),
	legalLaw("bm-betrsichv-krane", "BetrSichV Anhang 3 – Prüfung von Kranen und Flüssiggasanlagen",
		"BetrSichV Anhang 3 Abschnitt 1 (Krane: in der Regel jährlich durch befähigte Person, je nach Bauart Prüfsachverständige), Abschnitt 2 (Flüssiggasanlagen)",
		"/betrsichv_2015/anhang_3.html", legalStandBetrSichV),
	legalLaw("bm-awsv", "AwSV – Anlagen zum Umgang mit wassergefährdenden Stoffen",
		"AwSV §46 (Eigenüberwachung und Prüfung durch Sachverständige), §47, §39 (Gefährdungsstufen), Anlagen 5 und 6 (Prüfzeitpunkte), z. B. Eigenverbrauchstankstellen",
		"/awsv/", legalStandAwSV),
	legalLaw("bm-stvzo-29", "StVZO §29 und Anlage VIII – Hauptuntersuchung und Sicherheitsprüfung",
		"StVZO §29 mit Anlage VIII (Fristen der Hauptuntersuchung je Fahrzeugart, Sicherheitsprüfung für schwere Nutzfahrzeuge und Anhänger)",
		"/stvzo_2012/__29.html", legalStandStVZO),

	legalRef("bm-dguv-v3", "DGUV Vorschrift 3 – Elektrische Anlagen und Betriebsmittel",
		"DGUV Vorschrift 3 §5 (Prüfung vor Inbetriebnahme, nach Änderung und in Zeitabständen; Richtwerte in der Durchführungsanweisung)",
		legalBGN+"/dguv/3/5.htm", "Fassung Januar 2005", "S", "gesetz"),
	legalRef("bm-dguv-v68", "DGUV Vorschrift 68 – Flurförderzeuge",
		"DGUV Vorschrift 68 §37 (mindestens jährliche Prüfung durch Sachkundige, auch Anbaugeräte)",
		legalBGN+"/dguv/68/37.htm", "Fassung 1997, Durchführungsanweisung 2002", "S", "gesetz"),
	legalRef("bm-dguv-v70", "DGUV Vorschrift 70 – Fahrzeuge",
		"DGUV Vorschrift 70 §57 (bei Bedarf, mindestens jährlich auf betriebssicheren Zustand prüfen; Ergebnis schriftlich)",
		legalBGN+"/dguv/70/57.htm", "Fassung 1997, aktualisiert 2007", "S", "gesetz"),
	legalRef("bm-dguv-v54", "DGUV Vorschrift 54 – Winden, Hub- und Zuggeräte",
		"DGUV Vorschrift 54 §23 (Prüfung vor erster Inbetriebnahme und mindestens jährlich durch Sachkundige)",
		legalBGN+"/dguv/54/23.htm", "Fassung 1997", "S", "gesetz"),
	legalRef("bm-dguv-r100-500", "DGUV Regel 100-500 – Betreiben von Arbeitsmitteln (Hebebühnen)",
		"DGUV Regel 100-500 Kapitel 2.10 (Hebebühnen höchstens im Abstand eines Jahres durch Sachkundige prüfen)",
		legalBGN+"/dguv/100_500/inhalt.htm", "November 2024", "S", "praxis"),
	legalRef("bm-dguv-r113-020", "DGUV Regel 113-020 – Hydraulik-Schlauchleitungen",
		"DGUV Regel 113-020, Abschnitt 4.5.1 (Auswechselfristen als Richtwert); Prüffristen 12 bzw. 6 Monate nur aus Sekundärquelle, Original nachsehen",
		"https://publikationen.dguv.de/widgets/pdf/download/article/3431", "Oktober 2017", "U", "praxis"),
	legalRef("bm-dguv-r112-198", "DGUV Regel 112-198 – Schutzausrüstung gegen Absturz",
		"DGUV Regel 112-198 Nr. 10.3 (nach Bedarf, mindestens alle 12 Monate durch sachkundige Person)",
		"https://publikationen.dguv.de/regelwerk/dguv-regeln/1013/benutzung-von-persoenlichen-schutzausruestungen-gegen-absturz", "September 2019", "S", "praxis"),
	legalRef("bm-dguv-i208-016", "DGUV Information 208-016 – Leitern und Tritte",
		"DGUV Information 208-016 Abschnitt 6 (wiederkehrende Sicht- und Funktionsprüfung, mindestens jährlich empfohlen)",
		legalBGN+"/dguv/208_016/inhalt.htm", "August 2022", "S", "praxis"),
	legalRef("bm-dguv-i208-061", "DGUV Information 208-061 – Lagereinrichtungen und Ladungsträger",
		"DGUV Information 208-061 (Prüffrist aus der Gefährdungsbeurteilung; Richtwert für Regale 1 Jahr aus TRBS 1201)",
		legalBGN+"/dguv/208_061/inhalt.htm", "Juli 2024", "S", "praxis"),
	legalRef("bm-dguv-i203-071", "DGUV Information 203-071 – Wiederkehrende Prüfungen elektrischer Betriebsmittel",
		"DGUV Information 203-071 (Fristen aus der Gefährdungsbeurteilung festlegen, Anforderungen an die Prüfperson)",
		legalBGN+"/dguv/203_071/inhalt.htm", "Januar 2020", "S", "praxis"),
	legalRef("bm-asr-a1-7", "ASR A1.7 – Türen und Tore",
		"ASR A1.7 Abschnitt 10.2 (kraftbetätigte Tore und Türen wiederkehrend prüfen, sollte mindestens jährlich)",
		"https://www.baua.de/DE/Angebote/Regelwerk/ASR/ASR", "November 2009, zuletzt geändert GMBl 18.03.2022", "S", "verwaltung"),
	legalRef("bm-asr-a2-2", "ASR A2.2 – Maßnahmen gegen Brände",
		"ASR A2.2 Abschnitt 7.4 (Feuerlöscher alle 2 Jahre instand halten; Brandmelde- und Löschanlagen nach Herstellerangaben)",
		"https://www.baua.de/DE/Angebote/Regelwerk/ASR/ASR", "Mai 2018, zuletzt geändert GMBl 23.05.2025", "S", "verwaltung"),
	legalRef("bm-trbs-1201", "TRBS 1201 – Prüfungen von Arbeitsmitteln",
		"TRBS 1201 (erläutert Prüfungen nach BetrSichV §14 ff.; Anhang 4 mit bewährten Fristen)",
		"https://www.baua.de/DE/Angebote/Regelwerk/TRBS/TRBS", "März 2019, zuletzt geändert GMBl 05.11.2025", "S", "verwaltung"),
	legalRef("bm-spruefv", "SPrüfV Bayern – sicherheitstechnische Anlagen in Sonderbauten",
		"SPrüfV (Brandmelde- und Alarmierungsanlagen in Sonderbauten und großen Garagen, alle 3 Jahre; befristet bis 31.12.2028)",
		"https://www.gesetze-bayern.de/Content/Document/BaySPruefV/true", "zuletzt geändert 07.08.2018", "U", "gesetz"),
	legalRef("bm-en-50699", "DIN EN 50699 (VDE 0702) – Wiederholungsprüfung elektrischer Geräte",
		"DIN EN 50699 (VDE 0702), Verweis und eigene Kurzfassung: regelt die wiederkehrende Prüfung elektrischer Geräte. Kein Normtext; Fristen aus DGUV Vorschrift 3",
		"https://www.dinmedia.de/de/norm/din-en-50699/337368479", "2021-06", "S", "praxis"),
	legalRef("bm-en-50678", "DIN EN 50678 (VDE 0701) – Prüfung elektrischer Geräte nach Reparatur",
		"DIN EN 50678 (VDE 0701), Verweis und eigene Kurzfassung: Prüfung der Schutzmaßnahmen nach einer Reparatur. Kein Normtext",
		"https://www.dinmedia.de/de/norm/din-en-50678/331987182", "2021-02", "S", "praxis"),

	// Maschinen: alte und neue Fassung stehen nebeneinander, bewusst ohne Replaces – für Altmaschinen
	// bleibt die Richtlinie maßgeblich. Die 9. ProdSV hat keinen eigenen Eintrag: Sie tritt mit Ablauf
	// des 19.01.2027 außer Kraft und wäre danach nicht mehr prüfbar.
	// Links ohne Fassungsdatum, sonst zeigte die Wiedervorlage keine spätere Änderung; die gelesene
	// Fassung steht unter Stand.
	legalRef("bm-masch-vo", "Maschinenverordnung (EU) 2023/1230 – Maschinen ab 20.01.2027",
		"VO (EU) 2023/1230 Art. 54 (gilt ab 20.01.2027), Art. 52 (Übergang für Produkte, die vorher entsprechend der Richtlinie 2006/42/EG in Verkehr gebracht wurden), Art. 3 Nr. 16 und Art. 18 (wer ab dem 20.01.2027 eine Maschine wesentlich verändert, gilt dafür als Hersteller; ausgenommen nichtprofessionelle Nutzer an der eigenen Maschine für den Eigengebrauch), Art. 10 Abs. 7 (Betriebsanleitung, auch digital), Anhang III (Sicherheitsanforderungen). Konsolidierte Fassungen dienen nur zur Information, verbindlich ist das Amtsblatt. Eine weitere Änderung zur Digitalisierung (Verfahren 2025/0134/COD, unterzeichnet 16.12.2026) lässt den Geltungsbeginn unverändert",
		"https://eur-lex.europa.eu/legal-content/DE/ALL/?uri=CELEX:32023R1230",
		"Konsolidierte Fassung 27.07.2026, zuletzt geändert durch VO (EU) 2026/1744", "G", "gesetz").read("2026-12-28"),
	legalRef("bm-masch-rl", "Maschinenrichtlinie 2006/42/EG – Maschinen bis 19.01.2027",
		"Für Maschinen, die vor dem 20.01.2027 entsprechend dieser Richtlinie in Verkehr gebracht wurden: Sie dürfen weiter auf dem Markt bereitgestellt werden (VO (EU) 2023/1230 Art. 52 Abs. 1). Entsprach eine Maschine der Richtlinie nicht, gilt dieser Übergang nicht. Für die Marktüberwachung gilt bei diesen Maschinen seit 19.07.2023 Kapitel VI der Verordnung statt Art. 11 der Richtlinie. Aufgehoben zum 20.01.2027 (Art. 51 Abs. 2 der Verordnung). In Deutschland umgesetzt durch die 9. ProdSV (außer Kraft mit Ablauf des 19.01.2027, dort § 10). Wesentliche Veränderungen ab dem 20.01.2027: Art. 18 der Verordnung",
		"https://eur-lex.europa.eu/legal-content/DE/ALL/?uri=CELEX:32006L0042",
		"Konsolidierte Fassung 30.05.2026", "G", "gesetz").read("2026-12-28"),
	legalLaw("bm-masch-dg", "MaschinenDG – Durchführungsgesetz zur Maschinenverordnung",
		"MaschinenDG § 2 (Anleitung und Konformitätserklärung in deutscher Sprache), §§ 9–10 (Bußgeld, Strafe), § 11 (Übergang nur für Maschinen, die die Anforderungen der 9. ProdSV erfüllen und vor dem 20.01.2027 in Verkehr gebracht werden), § 12 (§§ 1, 2, 4 und 8–11 ab 20.01.2027 anzuwenden)",
		"/maschinendg/", "Ausfertigung 02.12.2025, BGBl. 2025 I Nr. 302").read("2026-12-28").seen("ohne Standangabe (Inhalt 12557bc1b874)"),
}
