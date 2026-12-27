# Designer-Umzug Paket 1 (Fehler und kleine Lücken) – Bauplan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Die Fehler und kleinen Lücken schließen, damit Ausfüllformulare, Protokolle, Scheine, Folien und Etiketten ohne alten Editor bearbeitbar sind (Sperren, Ableitungen, mehrere Seitengestaltungen folgen in Paket 3).

**Architecture:** Nur Ergänzungen an den vorhandenen Designer-Wegen (`internal/web/design_*.go`, `web/static/ui/pdh-designer-*.js`). Keine Migration, keine neuen Rechte, kein neues Datenformat.

**Tech Stack:** Go, Go-Vorlagen, Vanilla-JS (Logiktests mit `node --test`), PostgreSQL.

**Spec:** `docs/superpowers/specs/2026-12-27-designer-umzug-design.md`

## Global Constraints

- Version **0.82.460** (vor dem Merge gegen `origin/main` prüfen); `VERSION`, `CHANGELOG.md`, Handbuch (`web/templates/help.gohtml`) im selben Paket.
- Rechte bleiben unverändert (altes Recht **und** `design.edit`).
- Neue Oberfläche nur im neuen Rahmen; der klassische Rahmen bleibt unverändert. Fiori und Fluent, hell und dunkel.
- Kein neues `confirm(`; keine Vorlagen-Syntax in `web/static/ui/`; Farben nur aus `tokens.css`; Texte in JS über `pdhT`/`T` mit Übersetzungseintrag.
- Die alten Editoren bleiben vollständig erhalten.
- Gespeicherte Revisionen ändern sich nicht (einzige Ausnahme: leere Entwürfe, Aufgabe 1).
- Tests über `bash D:/pdh-tmp/golauf.sh go …` mit `GOCACHE` auf D:; Integrationstests mit `-tags integration` und `PDH_TEST_DSN`.

## Review Focus

1. Ein Entwurf mit eigener, absichtlich leerer Seite darf nicht „repariert“ werden – nur Definitionen **ohne Seitengestaltung** (Aufgabe 1).
2. Seite kopieren im Ausfüllformular darf keine doppelten Schlüsselkennungen erzeugen; freigegebene Schlüssel bleiben am Original (Aufgabe 4).
3. Speichern eines Formulars ohne `doc_header` in der Anfrage (alte offene Seite im Browser) lässt den Dokumentenkopf unverändert (Aufgabe 3).
4. Wer nur `forms.view` hat, bekommt im Arbeitsplatz keine Etiketten-Aktionen, und der POST bleibt 403 (Aufgabe 6).
5. `back=` darf nie zu einer frei gewählten Adresse umleiten (Aufgabe 6).

---

### Aufgabe 1: Neue und leere Protokoll-/Scheinvorlagen starten mit der mitgelieferten Gestaltung

**Files:**
- Modify: `internal/modules/document/ensure_special.go` (neue Funktionen), `internal/web/documents.go:276-279`, die Aufrufstelle von `EnsureSpecialDocuments` (mit Grep finden)
- Test: `internal/modules/document/start_test.go`, `internal/modules/document/start_integration_test.go`

**Interfaces – Produces:**
- `func StartDefinition(k Kind) (Definition, bool)` – wie `DefaultDefinition`, zusätzlich Protokollarten: `FromProtocolTemplate(protocol.Builtin(info.Protocol))`, Scheinarten: `FromProtocolTemplate(info.Builtin())`.
- `func RepairEmptyDrafts(ctx context.Context, s Store) (int, error)` – Revisionen mit `state='draft'`, Dokument ohne `base_document_id`, Definition mit `len(Masters)==0`: ersetzt durch `StartDefinition(kind)` samt neuem `fingerprint`; alles andere bleibt. Wiederholbar.

Abweichung vom Entwurf: ergänzt wird beim Serverstart statt beim Öffnen – ein Weg statt vier.

- [ ] Test `TestStartDefinitionEveryKind`: für `KindProtocolMaintenance, KindProtocolTime, KindFormIssue, KindFormWork, KindFormInspection, KindFormFill, KindScheduleShift, KindMailGeneral` gilt `ok`, `len(def.Masters) > 0`, `len(Validate(k, def)) == 0`.
- [ ] Integrationstest `TestRepairEmptyDraftsOnce`: leeren Entwurf (`{Format A4, Pages [{}]}`) und einen Entwurf mit Master und leerer Seite anlegen → erster Lauf 1, der zweite unverändert, zweiter Lauf 0.
- [ ] Beide rot laufen lassen, dann umsetzen; `DocumentCreate` nimmt `StartDefinition`, der Start ruft `RepairEmptyDrafts` (Fehler nur ins Protokoll).
- [ ] `go test ./internal/modules/document ./internal/web -run "StartDefinition|RepairEmpty|DocumentCreate"` grün.
- [ ] Commit „Designer: neue Protokoll- und Scheinvorlagen sind bearbeitbar“.

### Aufgabe 2: Arbeitsplatz – Folien bearbeiten, kein „Alter Editor“ bei ausgeblendeten Editoren

**Files:**
- Modify: `internal/web/design_workplace.go` (`designRow`, `attachDesignEditFrame` ~Zeile 281, Menüband-Tipps in `designPageActs`)
- Test: `internal/web/design_ribbon_test.go`

**Interfaces – Produces:** `designRow` setzt für `document.KindSlide` bei `row.CanEdit` `row.Edit = "/design/d/{id}/edit"` (Daten- und Textfolien leitet `DesignSlideEdit` selbst nach `/terminal-slides/{id}` weiter).

- [ ] Test `TestDesignRowSlideHasEdit`: Folie mit Recht → `Edit` gesetzt; ohne `design.edit` → leer.
- [ ] Test `TestDesignTreeNoOldEditorWhenHidden`: bei „Alte Editoren ausblenden“ enthält weder der Baum des Arbeitsplatzes noch der der Zeichenfläche `AltTitle == "Alter Editor"`.
- [ ] Umsetzen: alle Zeilen in `attachDesignEditFrame` mit `h.oldEditorsHidden(ctx)` bauen. Die Tipps „Alter Editor: Etikettenvorlagen“ und „Alter Editor: Folien“ an den Knöpfen zu Listen heißen „Vorlagen verwalten“ und „Folien verwalten“.
- [ ] Tests grün, Commit.

### Aufgabe 3: Ausfüllformular und Protokoll/Schein – fehlende Eigenschaften und Objekte

**Files:**
- Modify: `internal/web/design_form.go` (`formSaveIn`, `mergeFormDefinition`, `DesignFormEdit`-boot), `web/static/ui/pdh-designer-form.js` (`docToolButtons`, `toolButtons`, `docProps`, Seiteneigenschaften, Speichern)
- Test: `internal/web/design_form_test.go`, `web/static/ui/pdh-designer-form.test.mjs`

**Interfaces – Produces:**
- `formSaveIn.DocHeader *string json:"doc_header"`; erlaubt `document.HeaderOff|HeaderISO|HeaderCompact`, sonst Fehler; fehlt = unverändert. Boot-Schlüssel `docHeader`, `docHeaders` wie bei Protokollen (`design_doc.go:533-543`; gemeinsame Hilfsfunktion daraus ziehen).
- JS: `function extraTools(profile, part, hasFields)` → Liste der zusätzlichen Objektarten; `function condProps(profile, type)` → Liste aus `'when','hide_empty'`. Beide im Testexport.

- [ ] Go-Test `TestMergeFormDocHeader`: `"iso"` wird gesetzt, fehlend bleibt, `"x"` → Fehler.
- [ ] JS-Tests: `extraTools('fill','body',true)` = `['kpi','history','docheader','pagenumber','date']`; `extraTools('doc','body',true)` = `['pagenumber','date']`; `condProps('fill','text')` und `condProps('fill','table')` = `['when','hide_empty']`; `condProps('fill','in.text')` = `[]`.
- [ ] Rot, dann umsetzen. Die Bedingungsliste nutzt `whenOptions()` (im Formular nur „Überschrift“ aus dem Katalog). Seiten mit `pagenumber`/`date` im Inhalt müssen `document.Validate` ohne Meldung bestehen (Go-Test `TestValidatePageNumberInBody` für Protokoll und Formular; schlägt er fehl, die Art in diesem Teil nicht anbieten und im Bericht nennen).
- [ ] `go test ./internal/web -run "MergeForm|PageNumber"` und `node --test web/static/ui/pdh-designer-form.test.mjs` grün, Commit.

### Aufgabe 4: Seite samt Inhalt kopieren

**Files:**
- Modify: `web/static/ui/pdh-designer-form.js` (`pageTabs`)
- Test: `web/static/ui/pdh-designer-form.test.mjs`

**Interfaces – Produces:** `function copyPage(state, i, taken, labels)` mit `state = {pages, ext, when}`; liefert neuen Zustand mit der Kopie **hinter** Seite `i`: Objekte ohne `id`, jedes `input` mit neuem Schlüssel über `newKey`, `ext` und `when` mitkopiert.

- [ ] Test: Seite mit Text und `in.text` (Schlüssel `text`), `taken={text:true}` → Kopie hinter dem Original, Schlüssel `text_2`, keine `id`, Original unverändert; `allPages` wie bei „Seite hinzufügen“ (`allPagesAfterAdd`).
- [ ] Rot, umsetzen; Knopf „Seite kopieren“ (`ti-copy`) neben „Seite hinzufügen“, gesperrt außerhalb einer Seite; Höchstzahl wie beim Hinzufügen.
- [ ] Tests grün, Commit.

### Aufgabe 5: Etiketten – A4-Bögen wählbar, Pfeiltasten in 0,1 mm

**Files:**
- Modify: `internal/web/design_label.go:177`, `web/static/ui/pdh-designer-label.js:308`
- Test: `internal/web/design_label_test.go`, `web/static/ui/pdh-designer-label.test.mjs`

- [ ] Go-Test `TestDesignLabelSizesContainSheets`: die Größenliste der Zeichenfläche enthält `a4-70x37`, `a4-105x42`, `a4-70x42` (Liste dafür in `designLabelSizes() []map[string]any` auslagern).
- [ ] Integrationstest: Speichern mit `size=a4-70x37` → Vorlage behält den Schlüssel; erneutes Öffnen zeigt ihn gewählt.
- [ ] Umsetzen: `if s.Sheet { continue }` entfällt; `step: 0.1` statt `0.5` (Raster beim Ziehen bleibt, wie es ist).
- [ ] Tests grün, Commit.

### Aufgabe 6: Etiketten-Aktionen im Arbeitsplatz

**Files:**
- Modify: `internal/web/label_templates_web.go` (Umleitung), `internal/web/design_workplace.go` (Daten der gewählten Vorlage), `web/templates/design.gohtml` (`{{with .Sel}}`)
- Test: `internal/web/label_templates_web_integration_test.go`

**Interfaces – Produces:**
- `func labelBack(r *http.Request, kind, id string) (string, bool)`: nur bei `back=design` → `designLink("label."+kind, id)`; jeder andere Wert → `false` (bisheriges Ziel).
- `designDocRow.Label *designLabelActs{Kind, ID, Name string; IsDefault, SizeDefault, CanCreate, CanDelete bool}`.

- [ ] Test `TestLabelActionsReturnToDesign`: Umbenennen, Standard, Vorgabe aufheben, Löschen mit `back=design` → 303 auf `/design?…`; mit `back=https://boese.example` → altes Ziel. Anlegen/Kopieren mit `back=design` → `/design/d/{neu}/edit`.
- [ ] Test `TestDesignLabelActionsNeedRight`: Übersicht ohne `forms.labels` enthält kein Formular nach `/labels/designer/…`; POST bleibt 403.
- [ ] Umsetzen: in der Übersicht der gewählten Etikettenvorlage „Kopieren“, „Umbenennen“, „Als Standard“/„Standard aufheben“, „Vorgabe aufheben“, „Löschen“ (`data-pdh-confirm`); bei gewählter Art ohne Vorlage „Neue Vorlage“ mit Name und Größe wie auf `/labels/designer`. Nur neuer Rahmen.
- [ ] Tests grün, Commit.

### Aufgabe 7: Handbuch, Version, Abschluss

- [ ] Handbuch-Kapitel Design/Etiketten: Seite kopieren, Dokumentenkopf und Bedingung im Ausfüllformular, A4-Bögen, Etiketten im Arbeitsplatz verwalten; Skizze anpassen, falls sie die Knöpfe zeigt.
- [ ] `CHANGELOG.md` `## [0.82.460] – <Datum>`: unter „Behoben“ die drei Fehler, unter „Neu“ die Lücken, je ein Satz in Anwendersprache; `VERSION`.
- [ ] Widget: keines (nichts Neues mit eigenen Daten; „Vorlagen in Arbeit“ gibt es schon).
- [ ] AGENTS.md Punkt 19 mit Stand und offener Browserprüfung.
- [ ] `go vet ./...`, `go test ./...`, Integrationstests, `node --test web/static/ui/*.test.mjs`; Prüfung Claude und Codex; Browserprüfung am lokalen Stand (neuer Rahmen, je Aufgabe einmal).
- [ ] Merge nach AGENTS.md („Prüfung vor jedem Merge“).
