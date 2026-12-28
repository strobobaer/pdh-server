# KI-Zugang: Wartung, Material und Zeiten – Bauplan, 28.12.2026

Entwurf: `docs/superpowers/specs/2026-12-28-ki-zugang-wartung-material-zeiten-design.md` (Abschnitt 14 geht vor).
Version vorläufig 0.82.486, Migrationen 553–555 (556 bleibt Reserve). Je Schritt ein Commit, Tests zuerst.

## Schritte

| Nr. | Inhalt | Dateien |
|---|---|---|
| 1 | **Paket 0:** Reservierungen vor dem Abschluss nennen; ist Material reserviert, schließt nur ein Mensch im PDH ab (`inventory.KeepReserved`) | `mcp_work.go` |
| 2 | **Grundlage:** drei Rechte (Migration 553), Schalter je Bereich (`mcp.area.*`, ab Werk aus), Hinweis am Schalter „Zeiten“, Aufruf bei „aus“ nennt den Schalter, `request_id` je Werkzeug als Pflicht möglich | `mcp_areas.go`, `mcp.go`, `mcp_registry.go`, `mcp_access.gohtml`, `hierarchy.go`, `twofa.go` |
| 3 | **Paket 1 Wartung:** `get_record` mit Checkliste, Reservierungen, Prüfpflicht und `stand`; `maint_create`, `maint_update`, `maint_steps`, `maint_action`, `maint_finish` | `mcp_maint.go`, `maintenance/steps.go` |
| 4 | **Vorschlagsweg:** Arten `time` und `stock` (Migration 554: `token_id`), 24 Stunden, Bestätigungsseite, `POST /ki-vorschlag/{id}/buchen`, Verwerfen, Liste, Benachrichtigung | `mcp_booking.go`, `mcp_booking.gohtml` |
| 5 | **Zeit aus dem Abschluss** als Vorschlag (`work_finish`, `maint_finish`), „war dabei“ | `mcp_time.go`, `completion.go` |
| 6 | **Paket 2:** `time_day`, `time_book`, Herkunft „KI-Zugang“ in der eigenen Zeitliste | `mcp_time.go`, `time_list.go` |
| 7 | **Paket 3:** Prüfung und Folgen von „Material buchen“ in eine gemeinsame Funktion; `stock_find`, `stock_reserve`, `stock_propose` | `material_book.go`, `mcp_stock.go` |
| 8 | Kachel „KI-Zugang“, Handbuch, Übersetzungen, CHANGELOG, VERSION, AGENTS | |
| 9 | Prüfungen, Migration zweimal, Bestätigungsseite im Browser | |

## Festlegungen beim Bau

- **Buchen nur im Browser:** dieselbe Prüfung wie beim Löschantrag (`mcpDeleteSessionBlock`, `foreignOrigin`); kein Kennwort.
- **Genau einmal:** Der Vorschlag wird in der Transaktion der Buchung mit `applied_at IS NULL`, Frist, gültigem Zugang und
  eingeschaltetem Bereich beansprucht. Keine Zeile getroffen = Abbruch der ganzen Transaktion.
- **Bereich am Vorschlag:** `payload.area` sagt, welcher Schalter gilt. Die eigene Zeit aus `work_finish` hat keinen (die gab es
  schon vor den Schaltern); mit Kollegen gilt immer „Zeiten“.
- **Laufende Zeituhr am Vorgang:** Der KI-Abschluss lehnt ab. Er würde sie sonst stoppen und damit Zeit ohne Bestätigung buchen.
- **Reihenfolge beim Abschluss:** Zeit prüfen, abschließen, Vorschlag anlegen. Bleibt der Vorgang offen, entsteht kein Vorschlag.
- **Protokoll:** Antworten und Fehlertexte von Zeit und Material stehen nicht in `mcp_calls` (`NoReplay`, `mcpDetailError`).

## Tests

Doppelklick und zwei gleichzeitige Bestätigungen, verfallen, Schalter aus, Zugang zurückgezogen, Rechte entzogen, fremder
Vorschlag, fremde Abteilung, Stammabteilung, Anlage im Bau, Archiv, Inventur, Bestand reicht nicht, „war dabei“ unbestätigt und
ohne Summe, Prüfpflicht abgelehnt, Checkliste ganz oder gar nicht, kein Klartext im KI-Protokoll.
