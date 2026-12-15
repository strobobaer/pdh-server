# Bauplan: Prüfpflicht erzeugt Wartungsauftrag und Schlauchliste (Betriebsmittel Teil 2, 0.82.176)

Grundlage: `docs/superpowers/specs/2026-12-08-betriebsmittel-design.md`, Abschnitte 8, 9, 13, 15.

## Datenmodell (Migration 300)

- `infra_obligations`: `create_task` (Schalter, Vorgabe aus), `month_end` (Fälligkeit zum
  Monatsende), `task_due` (Fälligkeit, für die schon ein Auftrag entstand – ein gelöschter oder
  übersprungener Auftrag kommt für denselben Termin nicht wieder); neue Art `replacement`.
- `maintenance_tasks.obligation_id` (ON DELETE SET NULL), eindeutiger Teilindex über offene Aufträge.
- `infra_obligation_log.task_id`: Nachweis verweist auf den Auftrag.
- Kein neues Recht.

## Schritte (jeweils Test zuerst)

1. Kern in `internal/modules/maintenance/obligation.go`: nächste Fälligkeit (mit Monatsende),
   Nachweis in einer Transaktion (ohne `http.Request`), Auftrag anlegen.
2. Erzeuger im Prüfpflicht-Lauf (`StartObligationReminders`, damit nicht am Spiegel und nicht in der
   Wartung), vor den Erinnerungen; Anlagen im Bau übersprungen; Auftragsmeldung ersetzt die
   Vorlauf-Erinnerung.
3. Fertigstellen: Auftrag aus einer Prüfpflicht verlangt „in Ordnung / Mängel“; Auftrag und
   Nachweis in einer Transaktion. Assistent mit Ergebnis, Notiz, Anhang, danach „Ticket anlegen“
   bzw. „Neuer Schlauch eingebaut?“.
4. Direktes „Erledigt“ schließt den offenen Auftrag („erledigt durch Nachweis“); mit offenem
   Material bleibt er offen.
5. Oberfläche der Pflicht: Art „Wechsel“, Schalter, Monatsende, Verweis auf den offenen Auftrag.
6. Schlauchliste (`internal/web/hoses.go`): Liste im Reiter „Verknüpfungen“, Seite „Schläuche
   erfassen“ (eine Transaktion, Einmal-Kennung, Rechte je Anlage), Etiketten, Nachfolger.
7. Handbuch, Änderungsprotokoll, Version, Übersetzungen.

## Festlegungen beim Bau

- Zuständig und zugewiesen am Auftrag ist die verantwortliche Person der Pflicht; `created_by` ist
  der Anleger der Pflicht, ersatzweise die verantwortliche Person, ersatzweise ein Administrator.
- Wer den Auftrag fertigstellen darf, erfasst damit auch den Nachweis.
- Schalter vorbelegt an für neue Pflichten an Anlagen außerhalb der Typgruppe „Maschinen“.
- Materialdaten des Schlauchs bleiben im Lagerstamm (Verknüpfung „verwendet Teil“).
