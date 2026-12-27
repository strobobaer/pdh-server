# Betriebsmittel, Rest: Bereich, Fristenliste, Erfassen und Fuhrpark-CSV (Kurzentwurf, 27.12.2026)

Ergänzt `2026-12-08-betriebsmittel-design.md` und ersetzt dort die Abschnitte 6, 10 und 11.
Stand: `main` 0.82.455. Versions- und Migrationsnummern werden beim Bau vergeben.

## 1. Was schon da ist

Neue Anlagentypen, Verknüpfung „Standort / gehört zu / versorgt“, Schlauchliste mit Sammelerfassung,
Wartungsauftrag aus Prüfpflicht, Reiter „Messwerte“ mit „Tanken“ und Datei-Import, Wartung nach
Betriebsstunden oder Kilometern.

Es fehlen: ein Platz in der Leiste, eine Liste aller Fristen, das schnelle Erfassen ohne Umweg über
die Anlage (auch am Terminal) und die tägliche Datei für das Energiemanagement.

## 2. Entschieden (Anwender 27.12.2026)

- **Ein** gemeinsamer Bereich „Betriebsmittel“ statt Fuhrpark, Gebäude und Prüfpflichtiges einzeln.
- Fuhrpark-Erfassung und CSV bauen auf den vorhandenen Messwerten auf.

## 3. Ansätze

**Erfassung.** (a) Vorhandene Messwerte nutzen – eine Eingabe, ein Verlauf, die Zählerregeln und die
Wartung nach Zähler gelten sofort. (b) Eigene Handeingabe mit Messstellen wie am 08.12. geplant –
passt direkt in den Energie-Export, führt aber jeden Stand doppelt. **Gewählt: (a).**

**Fristenliste.** (a) Eigene Liste über die Prüfpflichten aller Anlagen. (b) Die Seite „Fälligkeiten“
erweitern – sie dient dem Verschieben auf Arbeitstage und hat einen anderen Zweck.
**Vorschlag: (a).**

## 4. Bereich „Betriebsmittel“

Neuer Bereich nach „Anlagen“, nur im neuen Rahmen. Die Leiste ist mit 12 Bereichen voll; die Grenze
steigt auf **13**.

| Seite | Inhalt |
|---|---|
| Betriebsmittel | Baum mit den Zweigen Fuhrpark, Druckluft/Hydraulik/Schläuche, Gebäude; Klick zeigt die Kurzansicht, Doppelklick die vorhandene Anlagenseite |
| Fristen | alle Prüfpflichten aller Anlagen (auch Maschinen), filterbar nach Zweig, Standort, Abteilung, Art und Fälligkeit; CSV und Drucken |
| Erfassen | Fahrzeug oder Gerät wählen (Suche oder QR), Tanken oder Zählerstand eintragen |
| Erfasste Werte | Liste über alle Geräte nach Zeitraum und Standort, ungültig setzen mit Grund, CSV und Drucken |

Neue Geräte entstehen weiter über das vorhandene Anlegeformular. Der Infrastrukturbaum bleibt
unverändert.

## 5. Erfassen

Es gelten dieselben Regeln wie im Reiter „Messwerte“ (Zähler nicht rückwärts, Rückfrage bei
ungewöhnlichem Anstieg, Zählertausch mit Grund). Gespeichert wird über denselben Weg
(`readings.Write`), das Recht ist das vorhandene zum Eintragen von Messwerten.

**Terminal:** eigene Kachel „Erfassen“, je Terminal einschaltbar. Mit Karte zählt die Person; ohne
Karte gilt dieselbe Regel wie beim Materialbuchen.

## 6. Tägliche Datei für das Energiemanagement

- Eigene Export-Verbindung „Fuhrpark“ neben den vorhandenen, mit denselben Zielen (Abholen,
  Netzlaufwerk, SFTP) und demselben Zeilenformat (`Zeit;Kennung;Wert`).
- Eine Datei je Tag, eine Zeile je Gerät und Größe.
- Betriebsstunden und Kilometer: der letzte bekannte Stand am Ende des Tages, auch wenn an dem Tag
  nichts eingetragen wurde.
- Tankmenge: Summe der Liter des Tages; ohne Tankung keine Zeile.
- Kennung je Gerät und Größe: Vorschlag aus dem Gerätenamen mit `-BH`, `-KM`, `-TANK`, änderbar und
  eindeutig.
- Wird ein Wert nachgetragen oder ungültig gesetzt, wird die Datei des betroffenen Tages neu erzeugt
  und erneut zugestellt (bis 31 Tage zurück).
- Einrichten darf, wer Energie-Exporte einrichten darf.

## 7. Rechte

Statt der neun Rechte vom 08.12. genügen:

- `bereich.betriebsmittel` – Bereich in der Leiste,
- `equipment.view` – die Seiten des Bereichs,
- `equipment.admin` – Bereichsadministrator.

Am einzelnen Gerät gelten weiter `infrastructure.*` und das Recht für Messwerte, immer mit
Abteilung. Die Migration gibt `.view` allen Rollen mit `infrastructure.view`, `.admin` allen mit
`infrastructure.admin`, jeweils mit derselben Abteilung.

## 8. Widgets, Handbuch, Tests

- Widget „Erfassen“ (Sprung zur Erfassung, zuletzt eingetragene Werte). Für die Fristen gibt es das
  Widget „Fällige Prüfpflichten“ schon.
- Handbuch-Kapitel „Betriebsmittel“, Änderungsprotokoll.
- Tests: Sicht und Abteilungsgrenze je Seite und im Export, gleiche Zählerregeln wie im Reiter,
  Tageswerte der Datei (Stand, Summe, Nachtrag, Storno), Migration zweimal auf leerer Datenbank.

## 9. Nicht dabei

Flutter-App (eigenes Paket), eigenes Verzeichnis und Ausblenden im Infrastrukturbaum (Schritt B),
weitere Intervall-Einheiten, Fahrtenbuch.

## 10. Reihenfolge

1. Bereich, Baum, Fristenliste, Rechte.
2. Erfassen, Liste, Terminal, Widget.
3. Export „Fuhrpark“.
