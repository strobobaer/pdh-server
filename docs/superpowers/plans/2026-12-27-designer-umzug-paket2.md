# Designer-Umzug Paket 2 (Anlegen, Prüfen, Freigeben im Designer) – Bauplan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Neues Dokument, Zur Prüfung, Zurückgeben, Freigeben und Entwurf löschen gehen im Design-Arbeitsplatz, ohne die Seite `/documents`.

**Architecture:** Die vorhandenen Handler in `internal/web/documents.go` bleiben die einzige Stelle für Rechte und Regeln. Sie bekommen `back=design` als Rücksprung (wie `labelBack` aus Paket 1). Der Arbeitsplatz bekommt nur Formulare und Knöpfe.

**Tech Stack:** Go, Go-Vorlagen, Vanilla-JS (`node --test`), PostgreSQL.

**Spec:** `docs/superpowers/specs/2026-12-27-designer-umzug-design.md`

## Global Constraints

- Version **0.82.462**; `VERSION`, `CHANGELOG.md`, Handbuch im selben Paket. Keine Migration, keine neuen Rechte.
- Neue Bedienung nur im neuen Rahmen; klassisch bleibt `/documents`, und dort ändert sich nichts.
- Fiori und Fluent, hell und dunkel; kein neues `confirm(` (`data-pdh-confirm`, `pdhConfirm`); Farben aus `tokens.css`; keine Vorlagen-Syntax in `web/static/ui/`.
- Nur Arten mit `ReleaseRequired` haben den Ablauf (Etiketten und Folien nicht).
- Tests über `bash D:/pdh-tmp/golauf.sh go …`; Integrationstests mit `-tags integration` und `PDH_TEST_DSN`.

## Review Focus

1. Freigeben gilt nur für den Stand, den die Person gesehen hat (`fp`); ist er veraltet, erscheint die Meldung im Arbeitsplatz und nichts wird freigegeben (Aufgabe 1).
2. Vier-Augen-Prinzip und Abteilungsrecht wie auf `/documents`: kein Knopf und POST abgelehnt (Aufgaben 1 und 3).
3. „Zur Prüfung“ auf der Zeichenfläche darf nie einen Stand ohne die letzten Änderungen einreichen (Aufgabe 4).
4. `back=` führt nie auf eine frei gewählte Adresse (Aufgabe 1).
5. „Neues Dokument“ mit fehlender oder fremder Abteilung bleibt im Arbeitsplatz mit Meldung, ohne angelegtes Dokument (Aufgabe 2).

---

### Aufgabe 1: Ablauf-Aktionen kehren in den Arbeitsplatz zurück

**Files:**
- Modify: `internal/web/documents.go` (`revisionAction`)
- Test: `internal/web/design_flow_integration_test.go`

**Interfaces – Produces:** `func designBack(r *http.Request, doc *document.Document) (string, bool)` – nur bei `back=design` → `designLink(doc.Kind, doc.ID)`; Erfolg hängt `msg=`, Ablehnung und Fehler `err=` an (deutscher Text, übersetzt).

- [ ] Test `TestDesignFlowRoundTrip`: submit → return (mit Grund) → submit → release durch eine zweite Person, jeweils `back=design` → 303 auf `/design?…&msg=…`; Zustand in der Datenbank wie erwartet.
- [ ] Test `TestDesignFlowRefusals`: veraltetes `fp`, eigene Freigabe, fehlender Grund, fehlendes Recht → 303 mit `err=`, Zustand unverändert. `back=https://boese.example` → bisheriges Verhalten.
- [ ] Rot, umsetzen, grün, Commit.

### Aufgabe 2: Neues Dokument im Arbeitsplatz

**Files:**
- Modify: `internal/web/documents.go` (`DocumentCreate`, Auswahllisten in eine gemeinsame Funktion), `internal/web/design_workplace.go` (`?neu=1`, `designPageActs`), `web/templates/design.gohtml`
- Test: `internal/web/design_flow_integration_test.go`

**Interfaces – Produces:** `func (h *Handler) docCreateChoices(r) (kinds, depts, companyOK, ok)` – von `DocumentList` und `/design?neu=1` genutzt.

- [ ] Test `TestDesignNewDocument`: mit `back=design` → 303 auf `/design/d/{id}/edit` (gestaltbare Art); ohne Recht in der Abteilung → 303 `/design?neu=1&err=…`, kein Dokument.
- [ ] Test `TestDesignNewButton`: im neuen Rahmen führt „Neues Dokument“ nach `/design?neu=1`; ohne `forms.create` grau mit Grund.
- [ ] Formular mit Name, Art, Geltungsbereich, Abteilung; Etiketten und Folien stehen nicht zur Wahl (dafür ihre eigenen Wege).
- [ ] Grün, Commit.

### Aufgabe 3: Prüfen und Freigeben in der Übersicht des Dokuments

**Files:**
- Modify: `internal/web/documents.go` (Rechte je Revision herauslösen), `internal/web/design_workplace.go`, `web/templates/design.gohtml`
- Test: `internal/web/design_flow_integration_test.go`

**Interfaces – Produces:**
- `func (h *Handler) docRevFlags(r, doc, rev) docRevFlags{CanEdit, CanSubmit, CanDelete, CanReturn, CanRelease bool; WhyRelease string}` – `documentDetail` und der Arbeitsplatz nutzen nur diese.
- `designDocRow.Flow *designFlow{Rev int; State, Fingerprint, PreviewURL, ReturnNote, Why string; docRevFlags}` – nur für die gewählte Vorlage, nur neuer Rahmen.

- [ ] Test `TestDesignFlowPanel`: Entwurf zeigt „Zur Prüfung“ (ab Rev. 2 auch „Entwurf löschen“); in Prüfung „Freigeben“ mit verstecktem `fp`, „Zurückgeben“ mit Grundfeld und „Vorschau“; wer nicht freigeben darf, sieht den Grund statt des Knopfs; der Rückgabegrund steht am Entwurf.
- [ ] Menüband-Gruppe „Freigabe“: dieselben Aktionen als Tasten (Freigeben und Zurückgeben springen zum Formular), ohne Recht grau mit Grund. Der bisherige Knopf „Freigabe“ nach `/documents` bleibt als „Revisionen“.
- [ ] Freigeben und Löschen mit `data-pdh-confirm` (Texte wie in `document_detail.gohtml`).
- [ ] Grün, Commit.

### Aufgabe 4: „Zur Prüfung“ auf der Zeichenfläche

**Files:**
- Modify: `internal/web/design_ribbon.go`, `web/static/ui/pdh-designer-form.js`, `web/static/ui/pdh-designer-special.js`
- Test: `internal/web/design_ribbon_test.go`, die zugehörigen `*.test.mjs`

- [ ] Go-Test: Band der Zeichenfläche enthält `design-submit` nur bei Entwurf einer Art mit `ReleaseRequired`.
- [ ] JS-Test: bei ungespeicherten Änderungen oder laufendem Speichern wird nicht eingereicht, sondern „Bitte zuerst speichern.“ gemeldet.
- [ ] Nach dem Einreichen Rückkehr auf `/design?art=…&doc=…` mit Meldung; Prüfungsfehler der Vorlage erscheinen dort als `err=`.
- [ ] Grün, Commit.

### Aufgabe 5: Widget, Handbuch, Version

**Files:**
- Modify: `internal/web/dashboard_doc_drafts.go`, `web/templates/help.gohtml`, `CHANGELOG.md`, `VERSION`, `AGENTS.md`

- [ ] Test `TestDocDraftsWidgetLinksDesigner`: neuer Rahmen und `design.view` → `/design?…&doc=…`, sonst `/documents/{id}`.
- [ ] Handbuch Kapitel Design: „So geht's“ für Anlegen, Prüfen, Freigeben. Änderungsprotokoll `## [0.82.462]` unter „Neu“.
- [ ] `go vet ./...`, `go test ./...` der berührten Pakete, `node --test web/static/ui/*.test.mjs`. Vollen Lauf, Prüfung (Claude, Codex) und Merge macht die Hauptsitzung.
