# Betriebsmittel Teil 2: Erfassen, erfasste Werte, Terminal, Widget – Bauplan

**Ziel:** Seiten `/betriebsmittel/erfassen` und `/betriebsmittel/werte`, Terminal-Kachel „Erfassen“, Widget „Erfassen“.

**Spec:** `docs/superpowers/specs/2026-12-27-betriebsmittel-rest-design.md` (Abschnitte 4, 5, 8, 10 Punkt 2). Nicht dabei: Export „Fuhrpark“ (Teil 3).

## Festlegungen

- Version 0.82.469, Migration 537 (nur die Schalterspalten `fn_erfassen`, `fn_erfassen_at`; keine neuen Rechte).
- **Ein Schreibweg:** Tanken, Einzelwert und Ungültigsetzen liegen in `readings_capture.go`; der Reiter „Messwerte“, die Seiten und das
  Terminal rufen dieselben Funktionen (`readings.Write` mit denselben Rückfragen). Keine zweite Regel-Fassung.
- **Sicht:** Geräte, Fahrzeuge und Gebäude aus `equipmentSightFor`, dazu `infrastructure.view`; zum Eintragen
  `infrastructure.readings` oder `.edit` am Gerät. Fremdes Gerät per Adresse: 404 ohne Namen. Systembenutzer (Terminal) haben die
  beiden Seiten nicht – für sie gibt es die Kachel mit Schalter.
- **Doppeltes Absenden:** Einmal-Kennung in derselben Transaktion wie der Wert (`pageOnceClaimTx`); ein Fehler gibt sie wieder frei.
- **Ungültigsetzen** nur mit Grund; Person, Wert und Grund stehen im Verlauf des Geräts – in derselben Transaktion.
- **Terminal:** Geräte im Anlagenbaum des Terminals und Geräte, deren Standort darin liegt. Mit Karte zählen Rechte und Name der Person,
  ohne Karte das Recht des Terminals und die Betriebsart „ohne Karte“. Die Rolle „terminal“ bekommt das Recht **nicht** von selbst.

## Schritte (je Test zuerst, dann Code, dann Commit)

1. Migration 537 und Schalter am Terminal-Benutzer.
2. Gemeinsamer Schreibweg samt Verlauf beim Ungültigsetzen; vorhandene Tests des Reiters bleiben grün.
3. Seite „Erfassen“ (Suche, QR, Tanken, Einzelwert, Rückfragen, „+“).
4. Seite „Erfasste Werte“ (Zeitraum, Standort, Zweig, Ungültigsetzen, CSV, Drucken).
5. Terminal-Kachel und Seite `/terminal/erfassen`.
6. Widget `list_equipment_captured`, Bereichsübersicht.
7. Handbuch, Änderungsprotokoll, Version, Übersetzungen, Prüfläufe.
