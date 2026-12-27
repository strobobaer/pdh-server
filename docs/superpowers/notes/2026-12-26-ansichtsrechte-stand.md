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

## Mit 0.82.441 gebaut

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
- Leitstand: für angemeldete Personen gilt die Regel wie überall; nur die Aktionen am Leitstand
  (Zuweisen, Fertigmeldung dort) und die Summen im Projektbudget prüfen allein Rollen-Abteilung und
  Bau-Sperre. Die öffentliche Tafel ohne Anmeldung, Terminal und Bildschirmschoner sind unverändert
  (`TestViewScopeBoardsUnchanged`).
- Zeit auf den Vorgang anderer buchen geht nur mit Sicht.
- Projektmitglieder sehen die Vorgänge ihrer Anlagen im Bau wie Beteiligte, auch ohne Ansichtsrecht
  (Projektmodus-Entwurf 4.2; `viewCond`). **Entschieden vom Anwender am 26.12.2026.**
- Broker sehen zusätzlich die offenen, nicht zugewiesenen Vorgänge ihrer Arten. **Fachregel, gewollt:**
  Verteilen setzt Sehen voraus; dafür braucht der Broker kein Ansichtsrecht (Verbot an der Person und
  Abteilung der Rolle gelten). „Ohne Zuständigen“ heißt überall dasselbe: keine Person, keine Gruppe,
  keine weiteren Zuständigen (`record_assignees`).
- Vorgänge ohne Zuständigen (**entschieden 26.12.2026**, vorher „W4“): Schalter
  `rights.unassigned_open` unter Verwaltung → Security, Vorgabe aus. Aus: sehen, abschließen, bebuchen
  nur mit Ansichtsrecht, als Beteiligter oder Broker. An: jede angemeldete Person; Abteilung der
  Rolle, Stammabteilung, Verbot an der Person und Bau-Sperre gelten weiter. Wirkung allein in
  `viewCond`; `completionInvolved` fragt dafür `canViewRec`. Zwischenspeicher 10 Sekunden.
- Nach der Prüfung: Ladefehler der Rollen-Abteilung sperrt statt zu öffnen; Beteiligte ohne Recht
  sehen ihre Vorgänge an der Anlage; Alarm-Empfänger sehen Alarmtext und Stand und können immer annehmen (sonst bliebe ein Alarm liegen),
  der Verweis auf den Vorgang und seine Anhänge nur mit Sicht; Nichtempfänger brauchen die Sicht;
  Anhänge, Checklisten und App wie `canViewRec`; Administrator mit Stammabteilung in Liste und Detail
  gleich (auch als Beteiligter begrenzt); ähnliche Störungen nur sichtbare; Titel der
  Kalibrieraufgabe nur mit Sicht.
- Zweite Nachprüfung: Analysetext nur, wenn alle ähnlichen Quellen sichtbar und vorhanden sind, sonst
  Hinweis; nicht ladbare oder gelöschte Person sieht nichts, auch ohne Ausnahmen; ein gelöschter Vorgang
  (Anhänge, Alarm, Zeiten) braucht das Ansichtsrecht ohne Abteilungsgrenze oder den Bereichsadministrator;
  Zeit, Strg+K, Chat, Zeiten der Schnittstelle und jedes Schreiben an einem Vorgang folgen derselben Regel
  wie seine Seite; an der Anlage zählt für Beteiligte nur, was an ihr oder darunter liegt. Ein beteiligter
  Vorgang ist damit auch als Bezug eines Anlagen-Kommentars wählbar (er steht in der Historie).
- Nach dem Einführen von 0.82.440: Anlagen-Übersicht und Trockenkammer-Statistik zählen über dieselbe
  Sicht wie die Listen (`recordRights`); die Statistik Trockenkammern zählt Tickets bzw. Störungen
  weiterhin nur, wenn die Person die Art irgendwo ansehen darf (mit Hinweis auf der Seite). Projektressourcen,
  KI-Zugang und die Formular-Schnittstelle gehen schon über die zentrale Sicht; die Auswahl eines
  Vorgangs als Formular-Bezug verlangt weiter das Ansichtsrecht (enger als die Liste).
- Zeitmessung mit 50 000 Störungen, 2 000 Anlagen, 20 Abteilungen: Liste 5 ms, alle sichtbaren
  Kennungen 23 ms. Mit „NOT EXISTS“ je Zeile wären es 4,2 s gewesen; deshalb „NOT IN“.
- Testaufbauten, deren Personen kein Ansichtsrecht hatten, bekommen es jetzt ausdrücklich
  (`grantViewsRole`, `grantViews`, `matEnv.allView`).
- Keine Migration, kein neues Recht (Entscheidung Frage 5).

## Folgepaket (gebaut 26.12.2026)

- Rüstzeiten und Stillstände stehen in `workViewPerms` (Ansicht oder Bearbeiten in der Abteilung der
  Anlage, sonst beteiligt); bei Stillständen sehen auch die (geerbten) Anlagenverantwortlichen
  (`scopeView`, nur Sicht). Rüstzeiten haben keine Gruppe – dort war nichts zu ergänzen.
  Die Stillstands-Auswertung rechnet weiter nur über Anlagen mit Recht.
- Titel fremder Vorgänge: `time_titles.go` (Zeitliste, Export, Baum, Ziel, Tagesleiste, Anwesenheit,
  Protokoll, Projektbudget).
- Lagerbewegungen: je Art die Bedingung aus `sightCond` mit Kennungen als Literalen (`movement_ref.go`).
- Kategorie-Zahlen über dieselbe Sicht; die Partner-Zahlen und -Auswahlen gingen schon über `sightCond`.
- Menü, Kacheln, Widgets, App, Messenger, KI-Zugang-Sichtbarkeit und Copilot: `view_menu.go`
  (`seesKind`). Rechte zum Anlegen und Ändern sind unverändert.
- Abteilung der Rolle als `IN`/`NOT IN` statt `EXISTS` je Zeile: 50 000 Störungen, 2 000 Anlagen,
  20 Abteilungen: 1 228 ms → 17 ms. Menüprüfung für eine Person ohne Recht und Beteiligung: 8 ms je Art.
- Sicht je lesender Anfrage zwischengespeichert (`scope_cache.go`, höchstens 5 s).

Offen: Browserprüfung. Textvorschläge (`suggest.go`) stammen weiter aus allen Störungen und Tickets
(der Index fasst Wendungen ohne Kennungen zusammen; Filtern je Anfrage wäre zu teuer).

## Vor dem Einspielen (Pflicht)

Wer verliert Sicht? Nur lesend auf der Zieldatenbank; abweichend vom Entwurf zählen genau die Rechte,
die die Regel kennt (auch eine Rolle mit nur „wieder öffnen“ oder „geplant“ erscheint):

```sql
WITH arten(art, keys) AS (VALUES
  ('faults', ARRAY['faults.view','faults.edit','faults.resolve','faults.admin']),
  ('tickets', ARRAY['tickets.view','tickets.edit','tickets.resolve','tickets.admin']),
  ('tasks', ARRAY['tasks.view','tasks.edit','tasks.admin']),
  ('maintenance', ARRAY['maintenance.view','maintenance.edit','maintenance.complete','maintenance.admin']),
  ('setup', ARRAY['setup.view','setup.edit']),
  ('downtime', ARRAY['downtime.view','downtime.edit']))
SELECT r.key AS rolle, a.art,
       (SELECT count(*) FROM users u WHERE u.role::text = r.key AND u.active) AS aktive_benutzer
  FROM roles r CROSS JOIN arten a
 WHERE NOT EXISTS (SELECT 1 FROM role_permissions rp JOIN permissions p ON p.id = rp.permission_id
                    WHERE rp.role_id = r.id AND p.key = ANY(a.keys))
 ORDER BY 3 DESC, 1, 2;
```

Dazu die Abfrage (2) aus Abschnitt 5 des Entwurfs (Ansichtsrechte nur in Abteilungen). Auch Konten für
Anzeigetafeln mit Anmeldung prüfen.

**Lauf auf `pipi` am 26.12.2026:** betroffen sind nur `bildschirmschoner` (technische Konten,
2 aktiv; Aufgaben, Störungen, Tickets, Wartung) sowie `eka` und `ekv` (Aufgaben, 0 aktive Benutzer).
