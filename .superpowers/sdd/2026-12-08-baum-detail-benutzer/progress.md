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
