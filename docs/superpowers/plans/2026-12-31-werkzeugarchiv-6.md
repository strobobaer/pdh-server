# Werkzeugarchiv Paket 6: Auswertungen (0.82.527)

Grundlage: Entwurf `2026-12-28-werkzeugarchiv-design.md`, Abschnitt 13, mit den Festlegungen aus 17 bis 22. Keine Migration: Alles
steht schon in den Tabellen der Pakete 1 bis 5.

## Aufbau
1. **Rechnen** in `internal/core/tooling/stats.go`: reine Funktion `Stats(StatsIn) StatsOut` ohne Datenbank. Sie bekommt Werkzeuge, Einsätze und
   Ergebnisse und liefert je Gruppe, Art und Ausführung eine Zeile. Jede Kennzahl hat einen Test mit Zahlenbeispiel (`stats_test.go`).
2. **Laden und Sicht** in `internal/web/tooling_stats_load.go`: Werkzeuge über `toolingVisibleSQL`, Kleinteile über `toolingPartsSeen`, Kosten über
   `toolingCostSQL`/`toolingPartCan`, Stundensatz über `budgetRateSQL` und `timeCostCenterSQL`.
3. **Seite, CSV, Druckblatt** in `tooling_stats.go`, `tooling_stats_print.go`: Alle drei zeigen dieselben Einträge (`toolingStatLine`), deshalb können
   sie nicht auseinanderlaufen. `GET /werkzeuge/auswertung` (`?export=csv`), `h.printRoute("/werkzeuge/auswertung/druck")`.
4. **Dokumentart** `form.tooling` „Werkzeugauswertung“ über `document.EnsureShipped`, hoch und quer; Word und Excel über `?datei=`.
5. **Rahmen:** Menüeintrag „Auswertung“, Tasten im Menüband (CSV, Druckblatt, Word, Excel), Widget „Werkzeugauswertung (12 Monate)“, Handbuch, i18n.

## Festlegungen beim Rechnen
- Ein Einsatz zählt im Zeitraum, in dem er endete (Ortstag). Zeitraum ohne Angabe: die letzten 12 Monate, höchstens fünf Jahre.
- **Nur Endstände** zählen. Ein Zwischenstand gilt als „ohne Wert“; nichts wird geschätzt. Der Filter „Geschätzte Werte“ entfällt damit (Abschnitt 17).
- **Zeilen je Art und Ausführung** (Werkzeug, Kopf, Messersatz, Kleinteile). Es gibt keine Summe über Arten.
- **Wechsel** sind Ausbauten an der Einsatzstelle. Messer, die im Kopf mitgehen, haben einen Einsatz, aber keinen Wechsel; Messertausche
  stehen eigens am Kopf (Zählweise `toolingKnifeCount`).
- **Standzeit je Schärfung** nur zwischen zwei gebuchten Schärfungen. Fehlt ein Wert dazwischen, fehlt die ganze Standzeit.
- **Anlage:** Schärfen und Ausmustern zählen dort, wo das Werkzeug zuletzt davor im Einsatz war (wie die Schärfkosten an der Anlage).
- **Schärfzeit** zählt am Tag des Ergebnisses, je Werkzeug mit dem Anteil aus `toolingOrderRow.share`.
- **Kosten je Einheit** nur, wenn alles bekannt ist: Preis, jede Laufleistung, jeder Betrag, jeder Stundensatz und keine Schärfung vor dem Archiv.
- **Kleinteile:** ein Schritt zählt als eine Position; ohne Standzeit, Lebensdauer und Kosten je Einheit (kein einzelnes Stück).
- **„wenige Daten“** unter 5, gezählt an dem, worüber gemittelt wird (Einsätze, Schärfungen, Werkzeuge).

## Sicht
- Recht `tooling.view`, kein neues. Druck zusätzlich „Formulare drucken“ wie beim Lieferschein.
- Einsätze an Anlagen, die die Person nicht sieht, zählen im Zeitraum nicht mit; ein Satz sagt das. Lebensdauer und Standzeit sind Summen über das
  Werkzeug und enthalten sie (Abschnitt 18), ohne die Anlage zu nennen.
- Kosten nur für Werkzeuge, deren Kosten die Person sieht; fehlen welche, steht das dabei.

## Prüfen
Kern-Tests; Integrationstests (Sicht je Abteilung, Kosten, Kopf und Satz, CSV gleich Seite, Druck samt Word/Excel); Wächter; Browser in Fiori und Fluent,
hell und dunkel, 390, 768 und 1366 px.
