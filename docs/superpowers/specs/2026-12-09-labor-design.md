# Labor: Prüfpläne, Prüfaufträge, Werte, Bewertung, Protokoll (0.82.139)

Stand: 09.12.2026. Vom Anwender bestätigt am 09.12.2026 („Labor passt“), mit dem
Tausch „Dienste und Labor tauschen“: Labor = 0.82.139, Dienste-Bereich = 0.82.140.
Migration **273** (270 Betriebsmittelausgabe, 271 Dienste-Update, 272
Lesebereich sind vergeben).

## Ablauf (Anwender)

Das Labor legt einen Prüfauftrag nach einem Prüfplan an. Die Auftragsvorbereitung
oder Produktion bekommt die Anforderung „Stck. von Anlage X bereitstellen“ und
meldet „Probe geliefert“. Danach erfasst oder importiert das Labor die Werte,
bewertet sie (i.O./n.i.O.) und erzeugt das Protokoll. Prüfungen können in beide
Richtungen angestoßen werden; alle Importwege kommen.

Vorhanden und zu nutzen: Formeln der berechneten Werte (`internal/core/formula`),
PDF-Protokoll der Wartung, Netzlaufwerke der Dokumentenablage, Werte aus den
Verbindungen (MQTT, OPC UA, Datenbank), Messmittel (0.82.135, Sperre bei
abgelaufener Kalibrierung) und Tickets, Dokumente-Baum an der Anlage (0.82.134).

## Bereich „Labor“

Eigener Bereich, aufgebaut wie die Vorgänge (Baum und Detail):

```
Labor   Prüfaufträge | Prüfpläne | Anträge        Neu · Beantragen · Probe geliefert · Werte · Import · Bewerten · Protokoll
▾ Linie 2 › Presse 3
   LA-00017  Zugversuch Charge 4711   Probe angefordert bei AV   fällig 11.12.
   LA-00016  Maßprüfung Deckel        in Prüfung  3/5 Stück erfasst
   LA-00012  Härteprüfung             n.i.O. → Ticket T-0815
```

## Prüfplan

- Name, Anlagen, Speicherort der Protokolle (Netzlaufwerk mit Unterordner).
- Prüfmerkmale: Einheit, Sollwert, untere und obere Grenze, Nachkommastellen, Art:
  Messwert; berechneter Wert mit Formel aus anderen Merkmalen (z. B.
  `Festigkeit = Kraft / Fläche`); i.O./n.i.O.; Text.
- Je Merkmal kann ein Messmittel Pflicht sein.
- Ein Merkmal kann seinen Wert aus einer vorhandenen Verbindung übernehmen.

## Prüfauftrag (Nummer LA-…)

- Übernimmt die Merkmale des Plans fest (Kopie), damit Planänderungen alte
  Prüfungen nicht verändern.
- Felder: Anlage, Anzahl der Stücke, Charge oder Auftragsnummer, Fälligkeit.
- **Weg 1:** Das Labor legt den Auftrag an und fordert die Probe bei einer Gruppe
  oder Abteilung an (z. B. AV). Diese bekommt eine Nachricht und meldet „Probe
  geliefert“.
- **Weg 2:** Die Produktion beantragt die Prüfung; das Labor nimmt an oder lehnt ab.

## Werte

- Erfassen von Hand (auch am Tablet), je Stück und Merkmal.
- Import aus CSV oder Excel; die Spaltenzuordnung wird je Plan gespeichert.
- Übernahme aus einer Verbindung per Knopf.
- Das PDH rechnet die Formeln und prüft gegen die Grenzwerte. Das verwendete
  Messmittel wird mit erfasst; ein gesperrtes Messmittel weist das PDH zurück.

## Bewertung und Protokoll

- „Bewerten“ setzt i.O. oder n.i.O.
- Bei n.i.O. schlägt das PDH ein Ticket vor, verknüpft mit Auftrag und Anlage.
- Je Prüfung ein PDF-Protokoll (Plan, alle Werte, Grenzen, Bewertung, Messmittel,
  Prüfer, Datum), am Auftrag abgelegt und auf das Netzlaufwerk des Plans kopiert;
  an der Anlage im Dokumente-Baum sichtbar.

## Weitere Verknüpfungen

Reiter „Prüfungen“ an jeder Anlage; Strg+K findet Prüfaufträge; Einträge in der
Anlagen-Historie.

## Rechte (neu, mit Abteilungsebene)

| Recht | Wofür |
|---|---|
| `lab.view` | ansehen |
| `lab.request` | Prüfung beantragen |
| `lab.test` | Werte erfassen |
| `lab.release` | bewerten und Protokoll erzeugen |
| `lab.edit` | Prüfpläne bearbeiten |
| `lab.admin` | endgültig löschen (Bereichsadministrator) |

Entscheidung des Anwenders (09.12.2026, „Alle außer Betrachter/Terminal“):
`lab.view` und `lab.request` bekommen alle Rollen außer Betrachter, Terminal und
Bildschirmschoner; Prüfen (`lab.test`), Freigeben (`lab.release`), Prüfpläne
bearbeiten (`lab.edit`) und Verwalten (`lab.admin`) bekommen nur Admins (auch
Manager nicht). Aktionen an Datensätzen mit `hasPermRec`.

## Festlegungen des Anwenders (09.12.2026, Fragen zum Labor)

1. **Freigabe – je Prüfplan einstellbar:** Schalter „Vier-Augen-Freigabe“ am
   Plan. Aus: Wer `lab.release` hat, bewertet und erzeugt das Protokoll. An: Der
   Prüfer schlägt die Bewertung vor (Status „zur Freigabe“), eine **andere**
   Person mit `lab.release` gibt frei oder weist zurück (mit Grund); erst dann
   entsteht das Protokoll. Beide Namen und Zeiten stehen im Protokoll.
2. **Auswertung bei mehreren Stücken – alles auswählbar** (am Plan, je Merkmal
   überschreibbar): „jedes Stück i.O.“ (Vorgabe), „Mittelwert gegen Grenzen“,
   „Statistik“ mit Standardabweichung, Cp und Cpk und einstellbarem Mindest-Cpk
   (Vorgabe 1,33). Im Protokoll je Merkmal immer Mittelwert, Min, Max, bei
   Statistik zusätzlich s, Cp, Cpk.
3. **Auslöser – alles möglich und anpassbar** (am Plan, mehrere zugleich): von
   Hand; Antrag der Produktion; Intervall je Anlage (täglich, je Schicht,
   wöchentlich, monatlich, alle N Tage; Uhrzeit); Ereignis an der Anlage (nach
   Rüsten, nach erledigter Wartung, nach erledigter Störung, nach Anlauf aus
   Stillstand). Automatisch entstandene Aufträge fordern die Probe gleich an.
4. **Bei n.i.O. – alle vier:** Ticket vorschlagen (Prüfer bestätigt);
   Warnhinweis an der Anlage in Leitstand und Schnellübersicht, bis eine
   Nachprüfung i.O. ist; Nachprüfung automatisch anlegen (gleicher Plan, Bezug
   zum Ursprungsauftrag); Nachricht und Mail an den Verantwortlichen der Anlage
   und die Laborgruppe des Plans. Jede der vier Folgen ist am Plan abschaltbar
   (Vorgabe: alle an).

Zuordnung: 1 und 2 gehören zu Teil 1. 3 (Intervall, Ereignis) und 4 gehören zu
Teil 2; die Spalten dafür legt Teil 1 schon an.

## Reihenfolge

1. **Teil 1 (vor dem 12.12.):** Pläne, Aufträge, Werte von Hand und per
   CSV/Excel, Bewertung, Protokoll.
2. **Teil 2 (soweit die Zeit reicht):** Antrag und Anforderung mit Nachrichten,
   Übernahme aus Verbindungen, Reiter an der Anlage, Ticket bei n.i.O.

## Nach dem 12.12. (nicht in diesem Paket)

Vorschriften-Katalog unter Wissen je Managementsystem (Gesetze mit Link, Normen
als Verweis, eigene Dateien), zusammen mit dem Rechtskataster (AGENTS-Punkt 43).

## Mitpflegen

Handbuch (neues Kapitel „Labor“ mit Skizze), CHANGELOG 0.82.139, AGENTS neuer
Punkt, Übersetzungen en/ro/tr/mk, beide Rahmen, Fiori/Fluent, hell/dunkel,
320–1366 px; Assistenten „Neu anlegen“ und „Fertigstellen“ dürfen nicht fehlen.
