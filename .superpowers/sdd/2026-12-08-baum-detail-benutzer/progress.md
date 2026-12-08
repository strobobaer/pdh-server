# Ledger Baum und Detail 3b – Benutzer, Abteilungen, Organigramm, Rollen + drei Reiter (Aufgaben 15–22)

Branch feature/baum-detail-benutzer ab main 0.82.121 (8e0295c7). Vorläufige Version 0.82.126.
Tests: Git Bash, Labor-Datenbank `pdh_test_benutzer` (eigene Datenbank im Container pdh-lab-mssql-postgres-1, Port 54330).

## Aufgabe 15 – Wächter klassisch unverändert
- Commit: siehe git log ("Wächter: Benutzer-, Abteilungs-, Organigramm- und Rollenseiten klassisch unverändert")
- Test: TestClassicPeopleContentUnchanged PASS (8 Goldens classic_people_*.golden)

## Aufgabe 16 – Personenbaum
- Neu: people_tree.go (peopleFrame, buildPeopleTree, attachPeopleTree, deptSubtree, peopleSight, Filter ?abteilung= in Users), people_tree_test.go, people_tree_integration_test.go (TestPeopleTreeSightIntegration, TestUsersFilterAbteilung), people_templates_test.go; users.gohtml: <h1> nur klassisch, Zeilen mit data-wa-row/-brief/-detail im neuen Rahmen.
- Tests: PASS (Unit + Integration gegen pdh_test_benutzer).
- Ruling: Blatt-Kennung einer Person ist die reine Benutzerkennung (nicht "u:<id>") — pdh-tree.js vergleicht data-wt-leaf mit data-wa-row; peopleFrame.Sel behält "u:<id>" — Grund: bestehender Mechanismus — Kosten: zwei Schreibweisen.
- Ruling: Die eigene Person steht nicht im Baum (die Liste zeigt sie auch nicht), obwohl der Plan „bzw. man selbst“ nennt — Grund: Sicht nie weiter als die Liste; ein Klick liefe ins Leere — Kosten: kein Sprung zur eigenen Person über den Baum (geht über Benutzermenü).
- Ruling: feste Blätter „Abteilungen & Gruppen“ und „Organigramm“ stehen unter einem Knoten „Struktur“ (Blätter brauchen einen Knoten) — Grund: assembleTree kennt nur Blätter an Knoten — Kosten: ein Knoten mehr.
- Ruling: Knoten-Adresse /users?abteilung=<id>; auf dem Organigramm /admin/orgchart?abteilung=<id>.
- Ruling: Übersetzungen (en, tr, ro, mk) über Hilfsskript im Scratchpad angehängt; icons_used.txt um ti-hierarchy ergänzt.
- Bekannt rot unabhängig von diesem Paket: TestInfraRecordsWithoutJIT (sucht "\n}\n" in infra_records.go – auf dieser Windows-Arbeitskopie mit CRLF Panik, im Repository LF).

## Aufgabe 17 – Kurzansicht, Menüband Personen, Schreibwege (R5)
- Neu: people_ribbon.go (peopleActs/peopleActsFor, peopleBandGroups, peoplePageActs, userDetailTabs, UserBriefWeb), widgets/user_brief.gohtml, Route GET /users/{id}/brief; Tests people_ribbon_test.go (Unit) und people_ribbon_integration_test.go (TestUserBriefSight, TestPeopleActsRank, TestUserWriteRoutesGuarded).
- user_detail.gohtml: im neuen Rahmen `<h2 class="wt-dtitle">` statt `<h1>`; die Reiterleiste bleibt im Dokument (rec-tab-Aktionen des Bands brauchen sie), worktree.css blendet sie aus. users.gohtml: `?neu=1` öffnet „Neuer Benutzer“ (nur neuer Rahmen).
- R5 (Schreibwege): Deaktivieren, Rolle, Kennwortwechsel, Einzelrechte prüfen Recht UND Rang über dem Ziel (outranksRole) – kein Fund, keine Änderung, keine „Sicherheit“-Zeile nötig; als Wächter TestUserWriteRoutesGuarded festgeschrieben.
- Ruling: „Deaktivieren“ im Band führt zum Reiter Übersicht (dort der Knopf), es gibt keine neue Skript-Aktion — Grund: pdh-frame.js und ribbonActions unverändert halten — Kosten: ein Klick mehr.
- Nachtrag: Ausnahme für `ti-briefcase` (Reiter Zuständigkeiten) in testdata/kind_symbol_exceptions.txt (Wächter TestNoFixedKindSymbolsInSources), mit Aufgabe 18 committet.
- Ruling: Die Kurzansicht zeigt dieselbe Sicht wie die Detailseite (userAccess.view), sonst 404 — Grund: nie mehr als die Seite.

## Aufgabe 18 – Organigramm als Ansicht und Blatt
- Neu: peopleViewGroup („Ansichten“: Liste | Organigramm, gewählte Abteilung bleibt), Gruppe „Abteilung“ nur noch „Abteilungen & Gruppen“; orgchart.gohtml und org_units.gohtml ohne `<h1>` im neuen Rahmen; `?abteilung=` hebt den Kasten hervor (orgDeptNode.Sel, markOrgSel, `.od-box.on`); Tests TestPeopleViewGroup, TestOrgChartNewFrame.
- Ruling: Die Kurzansicht tauscht nur „Person“ und „Abteilung“ aus (`[:2]`), „Ansichten“ bleibt der Seite — Grund: Bänder der Seite nicht überschreiben — Kosten: keine.
- Ruling: Das Organigramm ist grau mit Grund, wenn der Baum das Blatt nicht zeigt (Recht Rollen verwalten) — Grund: nie mehr als die Seite.

## Aufgabe 19 – Rollen & Rechte
- Neu: roles_tree.go (buildRolesTree: Rangstufen absteigend, Rollen als Blätter; attachRolesTree nur mit Recht „Rollen verwalten“; rolesBandGroups mit Rolle anlegen, Rang ändern, Abteilung, Löschen, Speichern grau; rolesPageActs), peopleFrame.Role, RolesPageData.Sel (?rolle= → Matrix und Rollentabelle auf eine Spalte), roles.gohtml ohne `<h1>` im neuen Rahmen, ids `rl-new`, `role-dept-<id>` nur im neuen Rahmen; Tests roles_tree_test.go, TestRolesTreeIntegration; Handbuch hb-rolestree; Übersetzungen, icons_used (ti-stairs).
- Ruling: Löschen im Band nutzt rec-post auf `/admin/roles/{id}/delete-web` (Weiterleitung auf /admin/roles) — Grund: kein neuer Skriptweg — Kosten: keine.
- Ruling: Rang ändern und Abteilung führen per Anker zum Feld in der Tabelle; Speichern bleibt grau (Seite speichert beim Ändern) wie im Plan vorgesehen.

## Aufgabe 20 – Handbuch-Skizze
- Neu: `hb-fig-peopletree` (help_figures.gohtml), eingebunden im Howto hb-peopletree; TestHelpPeopleTreeFigure. Die Skizze nutzt die Hilfsklassen der vorhandenen Skizzen (keine festen Farben).

## Aufgabe 21 – Version, Änderungsprotokoll, AGENTS.md
- Commit 3e332a0b: VERSION 0.82.126, CHANGELOG (Neu, Geändert; kein Sicherheit-Punkt, R5 fand keine Lücke), AGENTS.md Punkt 67 mit Frage R2.
- Browserprüfung: nicht ausgeführt (kein Browserlauf in dieser Sitzung; nur automatisch getestet).

## Aufgabe 22 – Verwaltung: drei Reiter
- Neu: verwaltung_tabs.go (verwaltungTabs), ribbon.go nutzt es im Bereich Verwaltung; Gruppe „Oberfläche“ (m-ui) unter Ansicht entfällt; Tests verwaltung_tabs_test.go; nav_areas_test und mcp_proposals_test angepasst; Handbuch, CHANGELOG, Übersetzungen (auch die Band-Texte der Aufgaben 17/19).
- Ruling: Reiter entstehen aus b.Rail.Tabs (nur sichtbare Seiten) — Grund: Sicht dort schon geprüft — Kosten: keine.
- Ruling: Menüeintrag „Oberfläche“ entfällt in allen Bereichen (Gestaltung/Seitenaufbau bleiben über Bereich, Strg+K, Schnellstart) — Grund: Vorgabe Aufgabe 22 — Kosten: ein Klick mehr.
- Ruling: Tests sinngemäß angepasst (Reiter verw-system; MCP-Nav prüft Rail.Tabs).
