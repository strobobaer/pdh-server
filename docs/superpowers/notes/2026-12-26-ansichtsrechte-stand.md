# Ansichtsrechte mit Abteilungsebene – Stand am Code (26.12.2026)

Entwurf: `docs/superpowers/specs/2026-12-05-ansichtsrechte-abteilung-design.md` (bestätigt).

## Vor diesem Paket (main 0.82.431)

Teilpaket 1 war nur als Bauplan vorhanden (`plans/2026-12-08-ansichtsrechte-teil1.md`), nicht gebaut:
`viewRights` kannte nur Projekt und KVP (`internal/web/view_rights.go:29`), `canViewRec` ließ Störung,
Ticket, Aufgabe und Wartung bis auf die Bau-Sperre immer durch.

Schon vorhanden (auch aus anderen Paketen):

| Was | Beleg |
|---|---|
| Ansichtsrecht Projekte/KVP (0.82.3) | `view_rights.go:25–32` |
| Abteilung der Rolle und Bau-Sperre zentral | `dept_scope.go` (`sightCond`, `deptScopeForErr`) |
| Verknüpfungen mit Abteilungssicht | `record_links.go:359` (`linkRecordsScoped`), `:439` |
| Lagerbewegungen: Ansichtsrecht je Art in der Abteilung | `movement_ref.go:212–246` |
| Anhänge und Zeiten über die Schnittstelle nur mit Sicht | `api_read_guard.go:198`, `:256` |
| Anlagen-Historie/Reiter „Vorgänge“: Ansichtsrecht „irgendwo“ | `infra_records.go` (`infraRecordKindsVisible`) |
| Rüstzeit-Detail und Stillstands-Auswertung mit Recht in der Abteilung | `setup_pages.go:173`, `downtime_report.go:460` |

## Mit 0.82.434 gebaut

Eine zentrale Regel (`internal/web/view_scope.go`) als Teil von `deptScope`; sie wirkt überall, wo die
Abteilungssicht wirkt (`sightCond`, `allowedIDsFor`, `recordInScope`) und in `canViewRec`:

- Störung, Ticket, Aufgabe, Wartungsplan und -auftrag: Ansichtsrecht in der Abteilung des Vorgangs
  (Anlage oder zuständige Gruppe) oder beteiligt; Bearbeiten/Abschließen/Bereichsadmin zählen; Verbot
  des Ansichtsrechts an der Person geht vor; Abteilung der Rolle zusätzlich.
- Damit aus Teilpaket 1 (Liste, Baum, Board, Kurzansicht, Detail, Druck, CSV, Anhänge, `/api/v1`),
  Teilpaket 2 (Kalender, Widgets, Leitstand mit Anmeldung, Planer, Reiter „Vorgänge“, Anlagen-Historie,
  Verknüpfungen) und aus Teilpaket 3 (Copilot, KI-Zugang, App, Suche, Messenger, Alarmseite,
  Chat-Verweise, „wurde umgewandelt“).
- Zuweisen an eine Person ohne Ansichtsrecht bleibt möglich (`roleScopeForErr`, `boardAssigneeOK`).
- Unverändert bleiben: Leitstand samt Fertigmeldung dort und die Summen im Projektbudget (nur
  Rollen-Abteilung und Bau-Sperre).
- Projektmitglieder sehen die Vorgänge ihrer Anlagen im Bau wie Beteiligte, auch ohne Ansichtsrecht
  (Projektmodus-Entwurf 4.2; `viewCond`).
- Zeitmessung mit 50 000 Störungen, 2 000 Anlagen, 20 Abteilungen: Liste 5 ms, alle sichtbaren
  Kennungen 23 ms. Mit „NOT EXISTS“ je Zeile wären es 4,2 s gewesen; deshalb „NOT IN“.
- Testaufbauten, deren Personen kein Ansichtsrecht hatten, bekommen es jetzt ausdrücklich
  (`grantViewsRole`, `grantViews`, `matEnv.allView`).
- Keine Migration, kein neues Recht (Entscheidung Frage 5).

## Offen (Folgepaket)

1. Rüstzeiten und Stillstände: Liste wie Detailseite, „beteiligt“ angleichen (Gruppe bei Rüstzeiten,
   Verantwortliche bei Stillständen).
2. Titel des Vorgangs in Zeitbuchungen (`time_list.go`).
3. Lagerbewegungen (`movement_ref.go`): eigene Abfrage – kennt „Wartung abschließen“ und das Verbot an
   der Person nicht, Aufgaben noch ohne `tasks.view` (`appViewPerm["task"] = ""`).
4. Zahlen bei Kategorien und Partner-Auswahl (`categories.go`, `partners.go`).
5. Stellen, die zusätzlich das Recht „irgendwo“ verlangen (Menü, Kacheln, Suche, App-Liste,
   Copilot): wer nur beteiligt ist oder nur bearbeiten darf, sieht dort weniger als in den Listen.
6. Browserprüfung.
7. Die Abteilungsbedingung der Rolle (`sightCondTable`) nutzt noch „NOT EXISTS“ je Zeile (schon
   vorher so) – bei sehr vielen Vorgängen für Rollen mit Abteilung prüfen.
8. Schon auf main rot: `TestConstructionSightCoverage` (Zähler „Wartung fällig“).

## Vor dem Einspielen (Pflicht)

Wer verliert Sicht? Nur lesend auf der Zieldatenbank; abweichend vom Entwurf zählen genau die Rechte,
die die Regel kennt (auch eine Rolle mit nur „wieder öffnen“ oder „geplant“ erscheint):

```sql
WITH arten(art, keys) AS (VALUES
  ('faults', ARRAY['faults.view','faults.edit','faults.resolve','faults.admin']),
  ('tickets', ARRAY['tickets.view','tickets.edit','tickets.resolve','tickets.admin']),
  ('tasks', ARRAY['tasks.view','tasks.edit','tasks.admin']),
  ('maintenance', ARRAY['maintenance.view','maintenance.edit','maintenance.complete','maintenance.admin']))
SELECT r.key AS rolle, a.art,
       (SELECT count(*) FROM users u WHERE u.role::text = r.key AND u.active) AS aktive_benutzer
  FROM roles r CROSS JOIN arten a
 WHERE NOT EXISTS (SELECT 1 FROM role_permissions rp JOIN permissions p ON p.id = rp.permission_id
                    WHERE rp.role_id = r.id AND p.key = ANY(a.keys))
 ORDER BY 3 DESC, 1, 2;
```

Dazu die Abfrage (2) aus Abschnitt 5 des Entwurfs (Ansichtsrechte nur in Abteilungen). Auch Konten für
Anzeigetafeln mit Anmeldung prüfen.
