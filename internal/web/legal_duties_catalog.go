package web

// Mitgelieferte Pflichten zu den mitgelieferten Vorschriften (Rechtskataster, Etappe 2). Sie sind
// Vorschläge: Jede wird einzeln übernommen oder verworfen, vorher entsteht weder Pflicht noch Frist.
//
// Belege: Gesetze und Verordnungen am 28. und 29.12.2026 bei gesetze-im-internet.de gelesen (BetrSichV, AwSV, StVZO in
// dem Stand, den legal_catalog.go nennt). DGUV und ASR verbieten das automatische Auslesen: Dort steht nur, was
// der Katalog seit 14.12.2026 führt, mit dem Hinweis legalUnread. Ohne Beleg gibt es keinen Vorschlag (z. B.
// Kennzeichen „U“, Normen). Der Katalog nennt häufige Fälle und ist nicht vollständig.
//
// Months: Höchst- bzw. Richtfrist der Fundstelle; legalOpenTerm = die Frist legt der Betrieb fest.

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

const (
	legalOpenTerm   = -1
	legalDutyRead   = "2026-12-29" // Gesetze und Verordnungen für die Vorschläge gelesen
	legalRequired   = "required"   // vorgeschrieben
	legalGuide      = "guide"      // Richtwert, vom Betrieb festgelegt
	legalZUES       = "Zugelassene Überwachungsstelle (ZÜS)"
	legalBP         = "Zur Prüfung befähigte Person"
	legalBPRecord   = "Aufzeichnung mit Art, Umfang, Ergebnis und Unterschrift; mindestens bis zur nächsten Prüfung aufbewahren (§ 14 Abs. 7)"
	legalZUESRecord = "Prüfbescheinigung oder Aufzeichnung am Betriebsort"
	legalCraneProof = "Aufzeichnung, über die gesamte Verwendungsdauer aufbewahren (Anhang 3 Abschnitt 1 Nr. 3.3)"
	legalGasProof   = "Aufzeichnung, über die gesamte Verwendungsdauer aufbewahren (Anhang 3 Abschnitt 2 Nr. 4.2)"
	legalUnread     = "Hinweis: nicht am amtlichen Original gelesen. Bitte vor dem Übernehmen selbst an der Quelle nachlesen."
	legalStVZOProof = "Untersuchungsbericht und Plakette bzw. Prüfprotokoll"
)

type legalDutyShipped struct {
	Key, Source            string // Schlüssel des Vorschlags und der Vorschrift (legal_catalog.go)
	Title, Paragraph, Link string
	Description            string
	Binding, Kind          string
	Months                 int
	Max                    bool // Höchstfrist: „spätestens alle …“
	MonthEnd               bool // Frist gilt bis zum Ende des Monats
	Inspector, Proof       string
	Company                bool // betriebliche Pflicht ohne Anlage, Nachweis mit Datei
}

// version: Kennung des Inhalts. Eine offene Seite von vor einem Update bestätigt damit nichts Ungesehenes.
func (d legalDutyShipped) version() string {
	s := sha256.Sum256([]byte(fmt.Sprintf("%#v", d)))
	return hex.EncodeToString(s[:6])
}

const (
	legalBetrSichV = legalGII + "/betrsichv_2015"
	legalAwSV      = legalGII + "/awsv"
	legalStVZO     = legalGII + "/stvzo_2012"
)

var legalDutyCatalog = legalDutyList()

func legalDutyList() []legalDutyShipped {
	var out []legalDutyShipped
	// alle Fristen aus Anhang 2 und 3: Fälligkeit nach Monat und Jahr (§ 14 Abs. 5)
	add := func(source, key, title, paragraph, link, description, binding, kind string, months int, monthEnd bool, inspector, proof string) {
		// AwSV und StVZO nennen feste Abstände, alle anderen vorgeschriebenen Fristen sind Höchstfristen
		latest := months > 0 && binding == legalRequired && source != "bm-awsv" && source != "bm-stvzo-29"
		if !strings.HasPrefix(link, legalGII) {
			description += " " + legalUnread
		}
		out = append(out, legalDutyShipped{source + "/" + key, source, title, paragraph, link, description, binding, kind, months, latest, monthEnd, inspector, proof, kind == "instruction"})
	}

	// ── BetrSichV ──
	bs := "bm-betrsichv"
	a2 := legalBetrSichV + "/anhang_2.html"
	add(bs, "arbeitsmittel", "Arbeitsmittel wiederkehrend prüfen", "BetrSichV § 14 Abs. 2, Frist nach § 3 Abs. 6", legalBetrSichV+"/__14.html",
		"Betrifft Arbeitsmittel, die Einflüssen ausgesetzt sind, durch die sie unsicher werden können. Art, Umfang und Frist legt der Betrieb fest.",
		legalRequired, "inspection", legalOpenTerm, false, legalBP, legalBPRecord)
	add(bs, "gbu", "Gefährdungsbeurteilung überprüfen", "BetrSichV § 3 Abs. 7", legalBetrSichV+"/__3.html",
		"Die Gefährdungsbeurteilung ist regelmäßig zu überprüfen, der Stand der Technik ist zu berücksichtigen. Einen Abstand nennt die Verordnung nicht.",
		legalRequired, "risk_assessment", legalOpenTerm, false, "", "Aktualisierte Beurteilung oder Vermerk mit Datum, dass keine Änderung nötig ist")
	add(bs, "aufzug-haupt", "Aufzug: Hauptprüfung", "BetrSichV Anhang 2 Abschnitt 2 Nr. 4.1", a2,
		"Höchstfrist 2 Jahre. Gilt für Aufzugsanlagen, die unter Anhang 2 Abschnitt 2 fallen.",
		legalRequired, "inspection", 24, true, legalZUES, legalZUESRecord)
	add(bs, "aufzug-zwischen", "Aufzug: Zwischenprüfung", "BetrSichV Anhang 2 Abschnitt 2 Nr. 4.3", a2,
		"In der Mitte des Zeitraums zwischen zwei Hauptprüfungen.",
		legalRequired, "inspection", legalOpenTerm, true, legalZUES, legalZUESRecord)
	add(bs, "ex-anlage", "Explosionsgefährdeter Bereich: Anlage prüfen", "BetrSichV Anhang 2 Abschnitt 3 Nr. 5.1", a2,
		"Höchstfrist 6 Jahre für die Prüfung der Anlage auf Explosionssicherheit.",
		legalRequired, "inspection", 72, true, "Zur Prüfung befähigte Person mit besonderen Kenntnissen im Explosionsschutz oder ZÜS", legalZUESRecord)
	add(bs, "ex-geraete", "Explosionsgefährdeter Bereich: Geräte und Schutzsysteme prüfen", "BetrSichV Anhang 2 Abschnitt 3 Nr. 5.2", a2,
		"Höchstfrist 3 Jahre. Kann bei einem geeigneten Instandhaltungskonzept entfallen (Nr. 5.4).",
		legalRequired, "inspection", 36, true, "Zur Prüfung befähigte Person mit Kenntnissen im Explosionsschutz oder ZÜS", legalZUESRecord)
	add(bs, "ex-lueftung", "Explosionsgefährdeter Bereich: Lüftung, Gaswarnung und Inertisierung prüfen", "BetrSichV Anhang 2 Abschnitt 3 Nr. 5.3", a2,
		"Höchstfrist 1 Jahr. Kann bei einem geeigneten Instandhaltungskonzept entfallen (Nr. 5.4).",
		legalRequired, "inspection", 12, true, "Zur Prüfung befähigte Person mit Kenntnissen im Explosionsschutz oder ZÜS", legalZUESRecord)
	add(bs, "druckanlage", "Druckanlage: Prüfung der Anlage", "BetrSichV Anhang 2 Abschnitt 4 Nr. 5.3", a2,
		"Höchstfrist 10 Jahre für die Druckanlage als Ganzes. Für die einzelnen Behälter und Leitungen gelten eigene Fristen.",
		legalRequired, "inspection", 120, true, "ZÜS oder zur Prüfung befähigte Person (Zuständigkeit nach Nr. 6)", legalZUESRecord)
	pressure := "Höchstfrist aus Tabelle 1. Gilt für Anlagenteile, die eine ZÜS prüfen muss; wer zuständig ist, steht in Nr. 6. Darf eine befähigte Person prüfen, sind es höchstens 10 Jahre (Nr. 5.9). Für bestimmte Anlagen, z. B. Kälteanlagen, Hydraulikspeicher oder Heizungen, gelten eigene Fristen (Nr. 7 Tabelle 12)."
	for _, p := range []struct {
		key, title string
		months     int
	}{
		{"behaelter-aussen", "Beheizter Druckbehälter: äußere Prüfung", 24}, {"behaelter-innen", "Druckbehälter: innere Prüfung", 60}, {"behaelter-fest", "Druckbehälter: Festigkeitsprüfung", 120},
		{"einfach-innen", "Einfacher Druckbehälter: innere Prüfung", 60}, {"einfach-fest", "Einfacher Druckbehälter: Festigkeitsprüfung", 120},
		{"kessel-aussen", "Dampfkessel: äußere Prüfung", 12}, {"kessel-innen", "Dampfkessel: innere Prüfung", 36}, {"kessel-fest", "Dampfkessel: Festigkeitsprüfung", 108},
		{"leitung-aussen", "Rohrleitung unter Druck: äußere Prüfung", 60}, {"leitung-fest", "Rohrleitung unter Druck: Festigkeitsprüfung", 60},
	} {
		text := pressure
		if p.key == "behaelter-aussen" {
			text += " Bei Druckbehältern nach Nr. 2.2 Buchstabe a kann die äußere Prüfung entfallen, außer sie sind feuerbeheizt, abgasbeheizt oder elektrisch beheizt (Nr. 5.6)."
		}
		add(bs, p.key, p.title, "BetrSichV Anhang 2 Abschnitt 4 Nr. 5.8 Tabelle 1", a2, text, legalRequired, "inspection", p.months, true, legalZUES, legalZUESRecord)
	}

	// ── BetrSichV Anhang 3 ──
	kr := "bm-betrsichv-krane"
	a3 := legalBetrSichV + "/anhang_3.html"
	add(kr, "kran-jaehrlich", "Kran: jährliche Prüfung", "BetrSichV Anhang 3 Abschnitt 1 Nr. 3.1, Tabelle 1", a3,
		"Mindestens jährlich für kraftbetriebene Krane, z. B. Laufkatzen, Brücken-, Portal-, Schwenkarm- und Lkw-Ladekrane. Fahrbare Turmdrehkrane (Auto-Turmdrehkrane): mindestens halbjährlich.",
		legalRequired, "inspection", 12, true, legalBP, legalCraneProof)
	add(kr, "kran-hand", "Hand- oder teilkraftbetriebener Kran: jährliche Prüfung", "BetrSichV Anhang 3 Abschnitt 1 Nr. 3.2, Tabelle 2", a3,
		"Mindestens jährlich.", legalRequired, "inspection", 12, true, legalBP, legalCraneProof)
	add(kr, "kran-sachverstaendiger", "Kran: Prüfung durch Prüfsachverständige", "BetrSichV Anhang 3 Abschnitt 1 Nr. 3.1, Tabelle 1", a3,
		"Mindestens alle 4 Betriebsjahre für Derrick-, Turmdreh-, Fahrzeug- und Lkw-Anbaukrane sowie Lkw-Ladekrane mit mehr als 300 kNm Lastmoment oder mehr als 15 m Ausleger. Je nach Bauart ab dem 13. bis 16. Betriebsjahr jährlich: Tabelle nachsehen.",
		legalRequired, "inspection", 48, true, "Prüfsachverständige Person (Anhang 3 Abschnitt 1 Nr. 2)", legalCraneProof)
	for _, g := range []struct {
		key, title string
		months     int
	}{
		{"gas-mobil", "Ortsveränderliche Flüssiggasanlage prüfen", 24}, {"gas-fest", "Ortsfeste Flüssiggasanlage prüfen", 48},
		{"gas-erdgleiche", "Flüssiggasanlage mit Verbrauch in Räumen unter Erdgleiche prüfen", 12}, {"gas-fahrzeug", "Flüssiggasanlage in oder an Fahrzeugen prüfen", 24},
		{"gas-fluessig", "Arbeitsgerät mit Gasentnahme aus der Flüssigphase prüfen", 12},
		{"gas-motor", "Fahrzeug mit Flüssiggasmotor (nicht nach StVZO) prüfen", 12},
	} {
		add(kr, g.key, g.title, "BetrSichV Anhang 3 Abschnitt 2, Tabelle 1", a3, "Höchstfrist aus Tabelle 1. Weitere Fälle, z. B. Räucheranlagen und Baumaschinen, stehen dort.", legalRequired, "inspection", g.months, true, legalBP, legalGasProof)
	}

	// ── AwSV ──
	aw := "bm-awsv"
	expert := "Sachverständige nach AwSV § 47"
	report := "Prüfbericht der Sachverständigen"
	add(aw, "eigenkontrolle", "Dichtheit und Sicherheitseinrichtungen selbst kontrollieren", "AwSV § 46 Abs. 1", legalAwSV+"/__46.html",
		"Regelmäßig durch den Betreiber. Einen Abstand nennt die Verordnung nicht.",
		legalRequired, "inspection", legalOpenTerm, false, "Sachkundiges eigenes Personal", "Eintrag mit Datum und Ergebnis")
	for _, x := range []struct {
		key, title, annex string
		months            int
	}{
		{"unterirdisch", "Unterirdische Anlage prüfen lassen (Stufen A bis D)", "5", 60},
		{"oberirdisch", "Oberirdische Anlage prüfen lassen (Stufen C und D)", "5", 60},
		{"abfuellen-b", "Abfüll- oder Umschlaganlage prüfen lassen (Stufe B)", "5", 120},
		{"abfuellen-cd", "Abfüll- oder Umschlaganlage prüfen lassen (Stufen C und D)", "5", 60},
		{"schutz-unterirdisch", "Schutzgebiet: Unterirdische Anlage prüfen lassen (Stufen A bis D)", "6", 30},
		{"schutz-oberirdisch", "Schutzgebiet: Oberirdische Anlage prüfen lassen (Stufen B bis D)", "6", 60},
		{"schutz-abfuellen", "Schutzgebiet: Abfüll- oder Umschlaganlage prüfen lassen (Stufen B bis D)", "6", 60},
	} {
		par, where := "AwSV § 46 Abs. 2 mit Anlage 5", "Außerhalb von Schutz- und Überschwemmungsgebieten."
		if x.annex == "6" {
			par, where = "AwSV § 46 Abs. 3 mit Anlage 6", "In Schutzgebieten und in festgesetzten oder vorläufig gesicherten Überschwemmungsgebieten."
		}
		add(aw, x.key, x.title, par, legalAwSV+"/anlage_"+x.annex+".html",
			where+" Die Gefährdungsstufe steht in § 39. Es genügt, bis zum Ende des Fälligkeitsmonats zu prüfen (Fußnote 5).",
			legalRequired, "inspection", x.months, true, expert, report)
	}

	// ── StVZO § 29 ──
	st := "bm-stvzo-29"
	a8 := legalStVZO + "/anlage_viii.html"
	for _, x := range []struct {
		key, title, text string
		months           int
	}{
		{"hu-pkw", "Hauptuntersuchung Pkw", "Alle 24 Monate, die erste nach 36 Monaten. Taxi, Mietwagen und gewerblich ohne Fahrer vermietete Fahrzeuge: alle 12 Monate, Ausnahmen in Nr. 2.2.", 24},
		{"hu-lkw-leicht", "Hauptuntersuchung Lkw, Arbeits- und Zugmaschine bis 3,5 t oder bis 40 km/h", "Alle 24 Monate.", 24},
		{"hu-lkw", "Hauptuntersuchung Lkw und Zugmaschine über 3,5 t", "Alle 12 Monate; Fahrzeuge bis 40 km/h: 24 Monate.", 12},
		{"hu-anhaenger-leicht", "Hauptuntersuchung Anhänger bis 0,75 t oder ungebremst", "Alle 24 Monate, die erste nach 36 Monaten.", 24},
		{"hu-anhaenger-mittel", "Hauptuntersuchung Anhänger über 0,75 t bis 3,5 t", "Alle 24 Monate; ebenso Anhänger, die für höchstens 40 km/h gekennzeichnet sind.", 24},
		{"hu-anhaenger", "Hauptuntersuchung Anhänger über 3,5 t", "Alle 12 Monate.", 12},
		{"sp", "Sicherheitsprüfung (SP)", "Alle 6 Monate für Kraftfahrzeuge über 7,5 t (bis 12 t ab dem 37. Monat, über 12 t ab dem 25. Monat nach der Erstzulassung) und Anhänger über 10 t (ab dem 25. Monat). Für Busse gelten andere Fristen.", 6},
	} {
		end := "Nr. 2.3"
		if x.key == "sp" {
			end = "Nr. 2.4"
		}
		add(st, x.key, x.title, "StVZO § 29 mit Anlage VIII Nr. 2.1", a8, x.text+" Die Frist endet mit Ablauf des Monats ("+end+").",
			legalRequired, "inspection", x.months, true, "Amtlich anerkannte Prüfstelle; Sicherheitsprüfung auch anerkannte Werkstatt", legalStVZOProof)
	}

	// ── DGUV und ASR: nur die Angaben des Katalogs (nicht abgerufen, bitte an der Quelle nachlesen) ──
	add("bm-dguv-v3", "elektro", "Elektrische Anlagen und Betriebsmittel prüfen", "DGUV Vorschrift 3 § 5", legalBGN+"/dguv/3/5.htm",
		"Vor Inbetriebnahme, nach Änderung und in Zeitabständen. Richtwerte stehen in der Durchführungsanweisung; die Frist legt der Betrieb fest.",
		legalRequired, "inspection", legalOpenTerm, false, "Elektrofachkraft", "Prüfprotokoll")
	add("bm-dguv-v68", "stapler", "Flurförderzeug prüfen", "DGUV Vorschrift 68 § 37", legalBGN+"/dguv/68/37.htm",
		"Mindestens jährlich, auch Anbaugeräte.", legalRequired, "inspection", 12, false, "Sachkundige Person", "Prüfnachweis")
	add("bm-dguv-v70", "fahrzeug", "Fahrzeug auf betriebssicheren Zustand prüfen", "DGUV Vorschrift 70 § 57", legalBGN+"/dguv/70/57.htm",
		"Bei Bedarf, mindestens jährlich.", legalRequired, "inspection", 12, false, "Sachkundige Person", "Ergebnis schriftlich")
	add("bm-dguv-v54", "winde", "Winde, Hub- oder Zuggerät prüfen", "DGUV Vorschrift 54 § 23", legalBGN+"/dguv/54/23.htm",
		"Vor der ersten Inbetriebnahme und mindestens jährlich.", legalRequired, "inspection", 12, false, "Sachkundige Person", "Prüfnachweis")
	add("bm-dguv-r100-500", "hebebuehne", "Hebebühne prüfen", "DGUV Regel 100-500 Kapitel 2.10", legalBGN+"/dguv/100_500/inhalt.htm",
		"Höchstens im Abstand eines Jahres.", legalGuide, "inspection", 12, false, "Sachkundige Person", "Prüfnachweis")
	add("bm-dguv-r112-198", "psa", "Schutzausrüstung gegen Absturz prüfen", "DGUV Regel 112-198 Nr. 10.3",
		"https://publikationen.dguv.de/regelwerk/dguv-regeln/1013/benutzung-von-persoenlichen-schutzausruestungen-gegen-absturz",
		"Nach Bedarf, mindestens alle 12 Monate.", legalGuide, "inspection", 12, false, "Sachkundige Person", "Prüfnachweis")
	add("bm-dguv-i208-016", "leiter", "Leitern und Tritte prüfen", "DGUV Information 208-016 Abschnitt 6", legalBGN+"/dguv/208_016/inhalt.htm",
		"Sicht- und Funktionsprüfung, mindestens jährlich empfohlen.", legalGuide, "inspection", 12, false, legalBP, "Prüfnachweis")
	add("bm-dguv-i208-061", "regal", "Regal prüfen", "DGUV Information 208-061", legalBGN+"/dguv/208_061/inhalt.htm",
		"Die Frist kommt aus der Gefährdungsbeurteilung; Richtwert für Regale ist 1 Jahr.", legalGuide, "inspection", 12, false, legalBP, "Prüfnachweis")
	add("bm-asr-a1-7", "tor", "Kraftbetätigtes Tor oder Tür prüfen", "ASR A1.7 Abschnitt 10.2", "https://www.baua.de/DE/Angebote/Regelwerk/ASR/ASR",
		"Wiederkehrend, sollte mindestens jährlich sein.", legalGuide, "inspection", 12, false, "Sachkundige Person", "Prüfnachweis")
	add("bm-asr-a2-2", "feuerloescher", "Feuerlöscher instand halten", "ASR A2.2 Abschnitt 7.4", "https://www.baua.de/DE/Angebote/Regelwerk/ASR/ASR",
		"Alle 2 Jahre.", legalGuide, "inspection", 24, false, "Sachkundige Person", "Prüfnachweis am Gerät")

	// ── Betriebliche Pflichten ohne Anlage ──
	add(bs, "unterweisung", "Beschäftigte zu Arbeitsmitteln unterweisen", "BetrSichV § 12 Abs. 1", legalBetrSichV+"/__12.html",
		"Vor der ersten Verwendung und danach in regelmäßigen Abständen, mindestens einmal jährlich. Datum und Namen der Unterwiesenen sind schriftlich festzuhalten.",
		legalRequired, "instruction", 12, false, "", "Liste mit Datum und Namen der Unterwiesenen")
	add("bm-awsv", "unterweisung", "Betriebspersonal zu wassergefährdenden Stoffen unterweisen", "AwSV § 44 Abs. 2", legalAwSV+"/__44.html",
		"Vor Aufnahme der Tätigkeit und danach regelmäßig, mindestens einmal jährlich. Ausnahmen für bestimmte Anlagen stehen in Absatz 4, zum Beispiel für die Gefährdungsstufe A; dort genügt ein Merkblatt.",
		legalRequired, "instruction", 12, false, "", "Dokumentation der Unterweisung")
	return out
}
