# Bauplan: IT-Assets samt Vorgängen löschen (0.82.496)

Entwurf: `specs/2026-12-29-it-assets-loeschen-design.md` (bestätigt). Zweig `it-loeschen`, Migrationen ab 570. Je Schritt erst der rote Test, dann der
Code, dann ein Commit.

## Etappe 1 – Grundlage (nichts Sichtbares)

1. Migration 570: `time_entries.gone_label`, `gone_infrastructure_id`, `gone_cost_center_id`; Folge-Auslöser für zusammengeführte Kostenstellen; die
   Statistik-Sichten `stat.time_weekly` und `stat.time_daily` mit demselben Ersatz.
2. Auswertung: `timeRecInfraSQL`, `timeCostCenterSQL`, `timeRecLockSQL`, `timeEntryLocked`, Anlagenfilter und `timeTargetConds` nehmen den Vermerk an der
   Stelle des Vorgangs. Anzeige über `maskTimeEntries`.
3. Lücken: `timecheck.TargetGone` für Ticket und Störung, `attachments.CheckTarget` für Ticket, Störung, Wartung.
4. Kern `internal/core/itdelete`: Vorgänge einordnen (`Records`), ein Vorgang je Transaktion (`Resolve`), Gerät zuletzt (`Finish`).
   `recmove.DeleteRecord`, `tasks` und `maintenance` bekommen je eine Fassung „Zeit behalten“; die bisherigen Wege lehnen weiter ab.

**Tests:** Summen je Person, Monat, Anlage, Kostenstelle, Projekt vorher/nachher; jede Zeile aus Abschnitt 2 je Art; Bestand unverändert; gleichzeitige Buchung.

## Etappe 2 – Einzeln sofort

5. Migration 571: `it_deletions`, `it_deletion_assets`, `it_deletion_items`, `it_net_blocked`.
6. Übersicht (30 Minuten, personengebunden, Fingerabdruck), Kennwort bzw. frische Anmeldung, Start, Protokoll. „Löschen“ am Gerät führt nur noch dorthin.
7. Sperrliste der Netzwerksuche samt „Wieder zulassen“.

## Etappe 3 – Mehrere und alle

8. Auswahl in der Liste, „Alle gefilterten“ (Server löst den Filter auf, Anzahl eintippen), Auftrag im Hintergrund, Sicherung ab zehn Geräten, Anhalten,
   hängende Aufträge nach Neustart auf „abgebrochen“.

## Etappe 4 – Vormerken

9. Migration 572: Fälligkeit, alter Status, Bestätigung, Merker der Benachrichtigungen in eigener Tabelle `it_deletion_marks`.
10. Vormerken und Aufheben; Tageslauf mit Benachrichtigung 7 Tage und 1 Tag vorher, neuer Prüfung und Pflichtsicherung.
11. Widget „IT: Löschungen“, Handbuch, vier Übersetzungen, Änderungsprotokoll, AGENTS Punkt 28.

## Prüfung

`go vet ./...` (auch `-tags integration`), Unit-Tests der berührten Pakete, eigene Integrationstests, Migrationen zweimal auf frischer Datenbank,
Browserprüfung im eigenen Labor (Fiori/Fluent, hell/dunkel, 320–1366 px). Den vollen Lauf macht der Auftraggeber.
