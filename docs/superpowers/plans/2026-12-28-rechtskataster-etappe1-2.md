# Bauplan Rechtskataster, Etappe 1 und 2 (0.82.489)

Entwurf: `../specs/2026-12-28-rechtskataster-design.md` (bestätigt 28.12.2026). Etappe 0 (Maschinen) ist mit 0.82.483
gebaut. **Etappe 3 (Pflichten ohne Anlage) ist nicht dabei**; dafür kämen später nur Spalten zu `legal_duties` dazu.

## Grundsätze

- Eine Liste: `legal_sources` wird erweitert, Prüfpflichten bleiben `infra_obligations`.
- Das PDH ändert nie Fristen und legt ohne Bestätigung nichts an.
- Neue Oberfläche nur im neuen Rahmen; der klassische behält die bisherige Liste.
- Vorschläge nur aus gelesenen Gesetzestexten (gesetze-im-internet.de, 28.12.2026) oder den Angaben, die der Katalog
  seit 14.12.2026 führt (DGUV, ASR: nicht abgerufen).

## Schritte (je Schritt: Test zuerst, Code, Commit)

1. **Migration 561** (wiederholbar, zweimal gegen eine frische Datenbank): `legal_sources` + `grp`, `applies`,
   `applies_reason/_by/_at`, `summary`, `valid_from/_to`; `legal_duties`; `legal_duty_shipped` (entschiedene
   Vorschläge); `infra_obligations.legal_duty_id` (ON DELETE SET NULL). `legal.edit` zusätzlich für Rollen und Personen
   mit `infrastructure.obligations` überall – ohne die Terminal-Rolle; wem Prüfpflichten persönlich entzogen oder
   begrenzt sind, der bekommt `legal.edit` nicht über die Rolle.
2. **Etappe 1** (`legal_register.go`): Gruppen, Baum, Seite einer Vorschrift, „Gilt für uns“ (Begründung bei „nein“),
   Kurzfassung, gültig von/bis, Pflichtangaben, CSV und Druckseite `/rechtsquellen/druck`. `legalStateFromZip` nimmt
   Aufhebungen mit.
3. **Etappe 2a** (`legal_duties.go`, `legal_duties_catalog.go`): Pflichten anlegen (Assistent), ändern, löschen,
   Vorschläge einzeln übernehmen oder verwerfen, „Vorschrift geändert – bitte prüfen“ bestätigen.
4. **Etappe 2b** (`legal_apply.go`): „Auf Anlagen anwenden“ mit Vorschau. Sperre auf der Pflicht, `INSERT` nur, wenn die
   Anlage die Pflicht noch nicht hat; gleicher Titel wird gezeigt; Recht je Anlage; `askDay`/`rememberDay` für das Datum.
   Vorhandene Prüfpflichten zuordnen ändert nur die Verknüpfung.
5. **An der Anlage:** Auswahl „Pflicht aus dem Rechtskataster“ mit „+“, Hinweis bei geänderter Vorschrift; Nachfolger
   (Schläuche, neue Fassung) nehmen die Verknüpfung mit.
6. **Widget** `list_legal`, Menüband, Handbuch, vier Sprachen, Änderungsprotokoll, AGENTS Punkt 24.
7. Prüfläufe und Browserprüfung (Fiori/Fluent, hell/dunkel, 390/768/1366).

## „Vorschrift geändert“

Stand einer Vorschrift = Feld „Ausgabe / Stand“ und Ersatz durch eine andere Vorschrift. Jede Pflicht merkt sich den
bestätigten Stand. Sie gilt als offen, solange ein Vorschlag „Änderung“ oder „ersetzt“ vorliegt oder der Stand abweicht.
Bestätigen geht erst nach der Entscheidung über den Vorschlag und nur für den Stand, der auf der Seite stand.

## Abweichung vom Entwurf

Zuständig für eine Pflicht ist in Etappe 2 **eine** Person als Vorgabe fürs Anwenden, noch nicht `core/assignees`: Die
Prüfpflicht selbst hat auch nur eine. Mehrere kommen mit den betrieblichen Pflichten (Etappe 3).
