# Zuständige Paket 3 – jeder Zuständige sieht den Vorgang überall

Basis: Paket 2 (0.82.479), Entwurf `specs/2026-12-16-zustaendige-design.md`. Vorläufig 0.82.481, Migration 547.

## Schon da (am Code geprüft)

Kalender für Aufträge, Tickets, Störungen, Aufgaben; „Meine Vorgänge“ in PDH und App; Leitstand-Kacheln „Anna +2“;
Listen am Terminal; Mitwirkende beim Fertigstellen.

## Schritte (Tests zuerst, je Schritt ein Commit)

1. **Geplante Wartungstermine:** eigene Liste (`record_assignees`, Art `maintenance_visit`), weil jeder Termin einzeln
   besetzt werden kann. Migration 547: Übernahme (Hauptperson; bei nicht von Hand besetzten Terminen auch die weiteren
   des Plans), Auslöser wie in 544. Neue und neu gerechnete Termine folgen dem Plan, der Auftrag übernimmt die Liste des Termins.
2. **Planer und Kalender:** Besetzen ersetzt nur die Hauptperson (`assignees.SetMain`), die weiteren bleiben und stehen im
   Fenster; „niemand“ entfernt ausdrücklich alle. Warnung für jede Person. Kalender: Termin in jeder Zeile, Zähler je
   Vorgang einmal. Minuten im Planer bleiben je Vorgang einmal.
3. **Leitstand, Teams, Outlook, Widget Kalender, E-Mail-Antwort, Protokolle:** alle Zuständigen.
4. **App:** `assignees` in Liste und Einzelansicht, `POST …/join` und `…/leave`, Übernehmen über `assignees`; `docs/app-vorgaenge-api.md`.
5. **Terminal „Weitermachen“:** wer übernimmt, wird zusätzlich zuständig; Zuweisung durch den Broker über `assignees`.
6. **Abschluss:** Wächter gekürzt, Handbuch, vier Sprachen, CHANGELOG, VERSION, AGENTS-Regel.

## Vorsichtig entschieden (im Bericht genannt)

- Start einer Wartung am Terminal macht die Person weiter hauptzuständig (unverändert).
- Beteiligte ändern Zuständige einer Rüstzeit nicht.
- Fälligkeiten geplanter Termine rechnen weiter nur mit der Hauptperson.
- App: Annehmen eines schon vergebenen Vorgangs trägt niemanden zusätzlich ein; dafür gibt es „dazunehmen“.
- Auswertung „Stunden je Person“ der Vorgangsplanung: jede Person sieht den Vorgang in ihrer Zeile, Summen zählen ihn einmal.
