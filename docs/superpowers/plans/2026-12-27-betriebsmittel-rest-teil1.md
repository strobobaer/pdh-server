# Betriebsmittel Teil 1: Bereich, Baum, Fristenliste, Rechte – Bauplan

> **For agentic workers:** Aufgaben der Reihe nach, je Aufgabe erst der Test (rot sehen), dann der Code, dann lokaler Commit.

**Ziel:** Bereich „Betriebsmittel“ mit den Seiten `/betriebsmittel` und `/betriebsmittel/fristen`.

**Spec:** `docs/superpowers/specs/2026-12-27-betriebsmittel-rest-design.md` (Abschnitte 4, 7, 8, 10 Punkt 1). `AGENTS.md` gilt vollständig.

## Global Constraints

- Version **0.82.456**, Migration **531** (vor dem Commit gegen `origin/main` prüfen), `migrations/checksums.txt` mit `PDH_MIGRATIONS_APPEND=1`.
- Neue Oberfläche **nur im neuen Rahmen** (`newFrameOnly`); klassischer Rahmen unverändert (Goldens bleiben gleich).
- Deutsch, kurze Sätze; Farben nur aus `tokens.css`; keine Inline-Skripte; kein neues `confirm(`.
- Keine zweite Rechte-, Baum-, Listen- oder Kurzansichts-Logik – vorhandene Bausteine nutzen.
- Nicht Teil: Erfassen, erfasste Werte, Terminal, Export (Teil 2 und 3).

## Review Focus

- Person mit `equipment.view` nur in Abteilung A: keine Geräte, Fristen, Standorte oder CSV-Zeilen aus B – auch nicht als Name im Baum, Filter oder Gruppenkopf.
- Anlagen im Bau (Bau-Sperre) und inaktive Anlagen erscheinen nicht.
- Cybersecurity-Einträge nur mit `infrastructure.cyber` (über `obligationSight`).
- Firma mit eigener, gespeicherter Bereichs-Zuordnung (12 Bereiche): der neue Bereich erscheint (hinten), nichts geht verloren.
- Unbekannte oder fremde Filterwerte in der Adresse (Standort, Abteilung, Zweig, Art) ergeben eine leere bzw. ungefilterte Liste, nie einen Serverfehler.

---

### Task 1: Rechte und Bereich

**Files:** Create `migrations/531_equipment_area.up.sql`; Modify `internal/web/nav_areas.go`, `nav.go`, `nav_assignment.go` (`maxNavAreas = 13`), `page_templates.go`, `area_overview.go`, `internal/core/rbac/hierarchy.go`, `web/templates/help.gohtml`, `internal/web/help.go`; Test `internal/web/equipment_test.go`.

**Interfaces (Produces):**
- Konstanten `permEquipmentView = "equipment.view"`, `permEquipmentAdmin = "equipment.admin"` (in `equipment_web.go`).
- Bereich `{"betriebsmittel", "Betriebsmittel", "ti-forklift", []string{"equipment", "equipment-deadlines"}}` direkt nach `anlagen`.
- navDefs: `equipment` → `/betriebsmittel`, „Geräte & Fahrzeuge“; `equipment-deadlines` → `/betriebsmittel/fristen`, „Prüffristen“; beide `newFrameOnly(needs(permEquipmentView))`.
- `page_templates`: `equipment` = `tplBaum`, `equipment-deadlines` = `tplListe`.

- [ ] Test `TestEquipmentArea`: Bereich steht nach „anlagen“, hat genau die zwei Schlüssel; `sanitizeNavAssignment` einer gespeicherten Zuordnung mit den 12 alten Bereichen behält alle und ergänzt „betriebsmittel“. Vorhandene Tests (`TestNavAreasCoverAllDefs`, `TestAreaPermKeys`, `TestPermHierarchyCoversAllPermissions`, `TestHelpCoversAllPages`, `TestEveryPageExactlyOneTemplate`) zunächst rot.
- [ ] Migration: `permissions` `bereich.betriebsmittel` (Kategorie „Bereiche (nur Anzeige)“), `equipment.view`, `equipment.admin` (Kategorie „Infrastruktur & Anlagen“). `role_permissions` und Einzelrechte (`user_permissions`): wer `bereich.anlagen` hat → `bereich.betriebsmittel`; `infrastructure.view` → `equipment.view`; `infrastructure.admin` → `equipment.admin`; jeweils gleiche `department_id`; Einzelverbote auf `infrastructure.view` gelten auch für `equipment.view`; wiederholbar. Vorlage: Migration mit `infrastructure.statistics`.
- [ ] Hierarchie: `equipment.admin` → `equipment.view`; `equipment.view` eigenständig mit Begründung.
- [ ] Übersicht: `"betriebsmittel": {"stat_obligations", "list_obligations", "quickstart"}`.
- [ ] Handbuch-Kapitel `betriebsmittel` (`data-pages="equipment equipment-deadlines"`), „So geht's“ für beide Seiten; Eintrag in `helpChapterIDs`; Abschnitt „Administration“ um die Rechte ergänzen.
- [ ] Migration zweimal nacheinander auf frischer Postgres (Docker, zufälliger Port, danach entfernen). Commit.

### Task 2: Seite „Geräte & Fahrzeuge“ (Baum + Liste)

**Files:** Create `internal/web/equipment_web.go`, `web/templates/equipment.gohtml`; Modify `handler.go` (Route `GET /betriebsmittel`); Test `equipment_integration_test.go`.

**Interfaces:**
- Consumes: `infraTreeFor(r)`, `infraTypeGroup`, `buildAreaTree`, `areaTreeHead`, `attachAreaFrame`, `permScopeOf`, `obligationDeptCond` als Muster für die Abteilungsbedingung.
- Produces: `func (h *Handler) equipmentAssets(r *http.Request) ([]equipmentRow, error)` mit `equipmentRow{ID, Name, Path, Type, TypeLabel, Group, ParentID, SiteName string; NextDue *time.Time; Overdue bool; URL string}` – sichtbar = in `infraTreeFor`, aktiv, Gruppe fleet|pressure|building, Abteilung in der `equipment.view`-Reichweite. `func (h *Handler) EquipmentWeb(w, r)`.

- [ ] Test `TestEquipmentPageSight`: Fahrzeug, Schlauch, Tor, Maschine in Abteilung A und ein Fahrzeug in B. Nur-A-Person sieht Fahrzeug, Schlauch, Tor aus A; nicht die Maschine; nichts aus B (Antworttext enthält den B-Namen nirgends). Ohne `equipment.view` → 403. Mit `?zweig=pressure` nur der Schlauch; `?zweig=quatsch` = alle.
- [ ] Baum: drei Zweige „Fuhrpark“, „Druckluft, Hydraulik, Schläuche“, „Gebäude“ (IDs `fleet`, `pressure`, `building`), darunter die Geräte als Blätter; Zweig-Adresse `/betriebsmittel?zweig=<id>`, Blatt `/infrastructure/{id}`.
- [ ] Liste: Zeilen mit `data-wa-row`, `data-wa-brief="/infrastructure/{id}/brief"`, `data-wa-detail` (Muster `infrastructure.gohtml`): Klick = vorhandene Kurzansicht, Doppelklick = Anlagenseite. Spalten: Name, Art, Standort, nächste Frist. Standortname nur, wenn die Person den Standort sehen darf.
- [ ] Menüband: „Neues Gerät“ → `/infrastructure?new=1`, grau mit Grund ohne `infrastructure.edit`.
- [ ] Commit.

### Task 3: Seite „Prüffristen“

**Files:** Create `internal/web/equipment_deadlines.go`, `web/templates/equipment_deadlines.gohtml`; Modify `handler.go`; Test im selben Integrationstest.

**Interfaces:**
- Consumes: `obligationSight(r, "o", n)`, `obligationDeptCond`, `obligationKindDefs`, `listToolsFor`, `writeListCSV`, `listBandGroup`, `listToday()`.
- Produces: `GET /betriebsmittel/fristen`; Parameter `zweig` (fleet|pressure|building|machines), `standort` (Anlagen-ID), `abteilung`, `art` (Schlüssel aus `obligationKindDefs`), `faellig` (`ueberfaellig`|`30`|`90`), `export=csv`.

- [ ] Test `TestEquipmentDeadlines`: alle Anlagen (auch Maschinen), ohne `superseded` und inaktive; Cyber-Eintrag nur mit Recht; `standort=<Halle>` enthält Einträge der Halle, ihrer Unteranlagen und der Geräte mit `located_at` darauf (oder auf eine Unteranlage); `faellig=ueberfaellig` gegen `listToday()`; CSV enthält dieselben Zeilen; fremde Standort-ID → leer.
- [ ] Spalten: Fällig, Anlage, Standort, Art, Bezeichnung, zuständig; Link auf `/infrastructure/{id}?tab=checks`; Überfälliges markiert (vorhandene Badge-Klassen). Sortiert nach Fälligkeit, ohne Datum zuletzt. Höchstens 1000 Zeilen mit Hinweis; die Grenze gilt nach der Sichtprüfung.
- [ ] Filter abwählbar (= alle), Drucken und CSV wie bei anderen Listen.
- [ ] Commit.

### Task 4: Abschluss

- [ ] `VERSION` 0.82.456, `CHANGELOG.md` (`### Neu`: Bereich, Geräteliste, Prüffristen; `### Sicherheit`: drei Rechte und wer sie bekommt).
- [ ] `AGENTS.md` nicht ändern (macht der Auftraggeber).
- [ ] `go vet ./...`, `go test ./...` und die neuen Integrationstests über `bash D:/pdh-tmp/golauf.sh go …`. Alles grün, lokal committen.
