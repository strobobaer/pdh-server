# Schlusskorrektur Paket 3b (Stand 94edaa16)

Quellen: Codex-Schlussprüfung (scratchpad 580907509115/benutzer/codex-final-out.txt) und Claude-Schlussprüfung (3 Blickwinkel, Gegenprüfung).
Jeden Punkt erst am Code prüfen. Trifft ein Befund nicht zu, mit einem Test widerlegen und das im Bericht begründen. Sonst je Punkt zuerst einen ROT-Test schreiben, dann beheben, dann einzeln committen.

## Wichtig
- B1 (Codex, people_tree.go:267): `?abteilung=` wird gegen alle Abteilungen geprüft. Nur Abteilungen gelten lassen, die der Baum der Person zeigt; eine fremde Kennung wie „unbekannt“ behandeln (keine Übernahme in Links).
- B2 (Codex, people_tree.go:289, people_ribbon.go:41): `open=<uuid>` verrät, ob ein Konto existiert. Eine nicht sichtbare Kennung genau wie eine nicht vorhandene behandeln: gleicher Grund, „Öffnen“ grau, keine Auswahl.
- B3 (Codex, people_tree.go:168): Blätter inaktiver Personen verlieren `inactive=1`. Der Link behält die Filter, die die Zeile sichtbar machen.
- B4 (Codex, people_ribbon.go:182/246): `orgAct` ohne Baum (HTMX-Kurzansicht) gibt pauschal OK. Recht selbst prüfen (canManageUsers bzw. wie die Seite „Abteilungen & Gruppen“), nie pauschal.
- B5 (Codex, handler.go:4456, roles.gohtml:5): Eine gewählte Rolle, die nicht in der Matrix steht, gilt als keine Auswahl. Bei leerer Matrix kein `index .Roles 0` (kein Vorlagenfehler).
- B6 (Codex, users.gohtml:297, orgchart.gohtml:22): Der klassische Rahmen muss Byte für Byte gleich bleiben. Leerzeile und Einrückung im klassischen Zweig entfernen. Die neue CSS-Regel des Organigramms nur im neuen Rahmen ausliefern oder in web/static/ui/ verschieben, wenn sie klassisch nichts ändert. Den Golden-Test so erweitern, dass er die ganze Seite oder zumindest den Stilblock erfasst.
- B7 (Claude, people_ribbon.go:86-94): Die Übersetzungen „Privat“, „Nachweise“, „Zuständigkeiten“ und „Konto & Dienste“ fehlen in en/tr/ro/mk. Eintragen und alle neuen tr()/l()-Texte des Pakets gegenprüfen.

## Klein
- K1 (Codex, people_tree.go:330): `userDepartmentIDs` verschluckt Fehler. Fehler weitergeben; der Filter „Ohne Abteilung“ zeigt bei einem Fehler keine Liste, die falsch wäre, sondern einen allgemeinen Fehlerhinweis.
- K2 (beide, help.gohtml:2127): Die Rollenbaum-Anleitung fehlt in der Kontexthilfe auf „Rollen & Rechte“. Den Abschnitt in das Kapitel mit `roles` verschieben oder `roles` ergänzen, ohne TestHelpChaptersMatch zu brechen.
- K3 (Claude): In CHANGELOG.md fehlt eine Leerzeile vor „## [0.82.121]“.
- K4 (Claude, help_test.go:226): TestHelpPeopleTreeFigure ohne festen 2500-Zeichen-Ausschnitt. Die Skizze rendern.
- K5 (Claude, people_tree.go:161): Ohne „Benutzer verwalten“ zeigt der Baum die Namen übergeordneter Abteilungen. Nur Knoten zeigen, die die Person auch auf der Seite sieht, oder als Ruling begründen.

Danach: go build, go vet (auch -tags integration), go test ./internal/web (CRLF-Panik in TestInfraRecordsWithoutJIT ist auf main behoben – mit main zusammen kommt das später), Integrationstests People|Roles|User|Settings|Ribbon|Area|Verwaltung. Bericht: final-fix-report.md.
