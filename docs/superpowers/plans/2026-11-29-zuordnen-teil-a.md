# Zuordnen der Firma (0.90.0 Paket A) – Bauplan

Entwurf: `docs/superpowers/specs/2026-11-25-einheitliche-oberflaeche-design.md`,
Abschnitte 12.3 und 13.2. Danach folgen B (Raster, 13.1) und C (Vorgänge, 13.3).

**Ziel:** Die Firma legt fest, welche Seite in welchem Bereich steht, wie der
Bereich heißt und in welcher Reihenfolge die Einträge stehen – an einer Stelle
in der Oberfläche, mit Zurücksetzen auf die Vorgabe des PDH. Rechte gehen vor:
eine Zuordnung kann niemandem Zugriff geben.

**Nicht in diesem Paket:** neue Seiten, Ziehen am Finger (die Bedienung ist ein
Formular mit Feldern und Auswahlfeldern, damit sie ohne JavaScript und mit
Tastatur geht), das Raster, die Vorgangslisten.

## 1. Was heute gilt

- `navAreaDefs` (`internal/web/nav_areas.go`) ist fest im Code: neun Bereiche,
  ihnen zugeordnete Menüschlüssel aus `navDefs`, `navSharedItems` erlaubt
  „Zeiterfassung“ in Start und Planung, `navOutsideAreas` nimmt Einträge ohne
  Bereich auf.
- `buildAreasIn` baut daraus die Bereichsleiste; sichtbar wird ein Eintrag nur
  über `navDef.show(b)`.
- Die Firma stellt bisher nur die **Reihenfolge der Bereiche**
  (`defaults.ui_areas`, `system.ui_defaults`). Die Gestaltungsseite
  `/admin/gestaltung` (Recht dasselbe) zeigt den Rahmen-Schalter.

## 2. Datenhaltung

Neuer Schlüssel `defaults.nav_assignment` in `app_settings`, JSON:

```json
{"areas":[{"key":"start","label":"Start","items":["time","dashboard","leitstand"]},
          {"key":"vorgaenge","label":"Vorgänge","items":["faults","tickets"]}],
 "outside":["assign","chat","help"]}
```

- Gespeichert wird die **ganze** Zuordnung, nicht ein Unterschied – so ist der
  gespeicherte Stand lesbar und prüfbar.
- Fehlt der Schlüssel oder ist er unlesbar, gilt `navAreaDefs` (wie heute).

## 3. Regeln beim Lesen und Speichern (eine Stelle, gut geprüft)

`internal/web/nav_assignment.go`:

- `type navAssignment struct{ Areas []navAssignedArea; Outside []string }`,
  `navAssignedArea{Key, Label string; Items []string}`.
- `defaultNavAssignment() navAssignment` – aus `navAreaDefs` und
  `navOutsideAreas`.
- `sanitizeNavAssignment(a)`:
  - nur bekannte Bereichsschlüssel und nur bekannte Menüschlüssel aus `navDefs`,
  - **jeder Menüschlüssel genau einmal**, ausgenommen `navSharedItems` (darf in
    mehreren Bereichen stehen),
  - fehlende Schlüssel kommen in ihren Standardbereich (aus `navAreaDefs`),
  - Bereiche ohne Eintrag entfallen, unbekannte Bereiche ebenso,
  - Bereichsname getrimmt, höchstens 40 Zeichen, leer = Standardname,
  - Reihenfolge der Bereiche und der Einträge bleibt, höchstens 12 Bereiche.
- `h.firmNavAssignment(ctx)` liest den Schlüssel über den vorhandenen
  Einstellungs-Zwischenspeicher (Muster `firmAreaPrefs`,
  `internal/web/nav_areas.go`), sonst die Vorgabe.
- `h.navAssignment(ctx)` = Firmen-Zuordnung (ein Benutzer ändert sie nicht).

## 4. Wirkung

- `buildAreasIn` bekommt die Zuordnung als Parameter statt `navAreaDefs` zu
  lesen; Aufrufer `internal/web/handler.go` (Bereichsleiste) und
  `internal/web/palette.go` (Strg+K) geben `h.navAssignment(ctx)` mit.
- Symbole der Bereiche bleiben aus der Vorgabe (`navAreaDefs`), damit ein
  umbenannter Bereich sein Symbol behält.
- `?bereich=` (Start/Planung bei „Zeiterfassung“) gilt unverändert.

## 5. Oberfläche

Karte **„Menü zuordnen“** auf `/admin/gestaltung` (nur `system.ui_defaults`):

- je Bereich ein Feld **Name** und darunter seine Einträge in Reihenfolge, jeder
  Eintrag mit **Position** (Zahl) und **Bereich** (Auswahl aller Bereiche plus
  „außerhalb der Bereiche“),
- Knopf **Zuordnung speichern**, Knopf **Zurücksetzen auf die Vorgabe**,
- Hinweis: „Rechte gehen vor – ein Eintrag erscheint nur bei denen, die ihn
  sehen dürfen.“
- Nach dem Speichern: „Zuordnung gespeichert“ und die Namen der Bereiche in der
  eigenen Leiste ändern sich sofort.

Formularfelder (stabil, auch für Tests): `area.<bereich>` = Name,
`item.<schlüssel>.area` = Bereichsschlüssel oder `outside`,
`item.<schlüssel>.pos` = Position.

## 6. Wege

- `POST /admin/gestaltung/zuordnen` – Formular speichern (Recht
  `system.ui_defaults`), Weiterleitung auf `/admin/gestaltung?saved=map`.
- `POST /admin/gestaltung/zuordnen/reset` – zurücksetzen.
- Beide in `perm_gate.go` wie die vorhandenen Gestaltungswege eintragen.

## 7. Tests

- `nav_assignment_test.go`
  - `TestNavAssignmentDefaults`: Vorgabe deckt jeden Schlüssel aus `navDefs`
    genau einmal ab (Ausnahme `navSharedItems`).
  - `TestSanitizeNavAssignment`: unbekannter Schlüssel/Bereich fällt weg,
    fehlender Schlüssel kommt in seinen Standardbereich, Doppel nur bei
    `navSharedItems`, Name auf 40 Zeichen gekürzt, leerer Bereich entfällt.
  - `TestNavAssignmentMovesEntry`: „Störungen“ nach „Material“ verschoben →
    `buildAreasIn` zeigt es dort und nicht mehr unter „Vorgänge“; ohne Recht
    (`navCan` false) erscheint es nirgends.
  - `TestNavAssignmentRenamesArea`: Name „Werkstatt“ steht in der Leiste.
  - `TestNavAssignmentSaveWeb`: ohne Recht 403, mit Recht gespeichert,
    `reset` löscht den Schlüssel; ungültige Eingaben werden bereinigt
    gespeichert, nie roh.
- Bestehende Tests bleiben grün: `TestNavAreasCoverAllDefs`,
  `TestBuildAreasPermissions`, `TestFrameRail`, `TestPaletteSearch`.

## 8. Doku und Version

- `CHANGELOG.md` 0.82.75: „Abgleich … “ nein – „**Oberfläche: Menü zuordnen** –
  Die Firma legt unter Verwaltung → Gestaltung fest, in welchem Bereich eine
  Seite steht, wie der Bereich heißt und in welcher Reihenfolge die Einträge
  stehen; Zurücksetzen auf die Vorgabe.“
- `VERSION` 0.82.75.
- Handbuch, Kapitel „Gestaltung“: Abschnitt „Menü zuordnen“ mit den Schritten
  und dem Hinweis, dass Rechte vorgehen.

## 9. Abnahme

- `go build ./...`, `go vet ./...`, `go test ./internal/web ./pkg/database`.
- Im Browser: Zuordnung ändern, speichern, eigene Leiste prüfen, zurücksetzen.
  Prüfen mit einem Konto ohne `system.ui_defaults`: Karte fehlt, Wege 403.

**Stand 29.11.2026, Version 0.82.75 – umgesetzt.** `go build ./...` und
`go vet ./internal/web` sind sauber, `go test ./internal/web` grün. Die Vorlage
rendert (`TestUICatalogMenueZuordnenRendert`): je Bereich ein Namensfeld, je
Eintrag Bereich und Position, ein Block „Ohne Bereich“, dazu Speichern und
Zurücksetzen. Die Prüfung im Browser mit einem Konto ohne `system.ui_defaults`
steht noch aus (`TestUICatalogPerm` deckt die 403-Antwort ab).
