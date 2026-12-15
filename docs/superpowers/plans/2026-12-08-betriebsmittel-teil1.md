# Betriebsmittel Teil 1 – Typen und Verknüpfung – Bauplan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Fahrzeuge, Druckgeräte, Hydraulik, Schläuche, Gebäudeteile/-technik und Ordner sind im Infrastrukturbaum als Typ wählbar und überall gelistet; ein eigenes Feld „Standort und Zugehörigkeit“ verbindet ein Gerät mit Halle oder Maschine, die Gegenseite sieht es im Reiter „Verknüpfungen“.

**Architecture:** Weg A des Entwurfs: neue Werte im Enum `infra_type` (eigene Migration), alle Typlisten aus **einer** Go-Liste (`infraTypes`) plus Typgruppe in `infraTypeGroups`; neue allgemeine Tabelle `asset_links` (Art und Kennung beider Enden, Rollen `located_at`/`part_of`/`supplies`) mit Löschauslöser. Speichern über eine eigene Route in einer Transaktion mit Sperre am Gerät, Sicht je Ende über `syncMayViewAsset` (`hasPermRec` mit Abteilung und Bau-Sperre), Historie an beiden Enden mit Kennungen statt Namen – die Namen setzt erst die Anzeige je Betrachter ein.

**Tech Stack:** Go, chi, pgx, PostgreSQL, html/template, htmx (nur vorhandene Bausteine: Infra-Picker, Reiter „Verknüpfungen“, Historie).

**Spec:** `docs/superpowers/specs/2026-12-08-betriebsmittel-design.md` (nur Abschnitt 14 Punkt 1 und 16 a; Abschnitte 5.1, 5.2, 5.3 (nur Feldsatz), 7, 12, 13 soweit Teil 1).

## Global Constraints

- Arbeitsordner `D:/pdh-betriebsmittel`, Branch `feature/betriebsmittel`; Tests in **Git Bash** (`go test ./...`, Integration mit `PDH_TEST_DSN` und `-tags integration`).
- Migrationsnummern: **NNN = nächste freie Nummer gegen `origin/main`** (Stand Planung: letzte 262 → NNN ≥ 263), Teil 1 braucht **NNN** (Enum) und **NNN+1** (Tabelle, Feldsätze). Vor dem Bau `git fetch origin main && git ls-tree --name-only origin/main migrations/` prüfen. Neue Migrationen eintragen mit `PDH_MIGRATIONS_APPEND=1 go test ./pkg/database -run TestMigrationsFrozen`.
- Enum-Werte in **eigener** Migration vor jeder Nutzung (`ALTER TYPE infra_type ADD VALUE IF NOT EXISTS …`, Muster `migrations/118_drying_chamber.up.sql:10`); nicht rückbaubar.
- Neue Typen genau: `group`, `vehicle`, `trailer`, `pressure_device`, `hydraulic_unit`, `hose`, `building_part`, `building_system`. `building` bleibt unverändert.
- Typgruppen (Entwurf 5.1): `machines` (Vorgabe, auch `group`), `fleet` (`vehicle`, `trailer`), `pressure` (`pressure_device`, `hydraulic_unit`, `hose`), `building` (`building`, `building_part`, `building_system`).
- `VERSION` = **nächste freie Korrekturversion über `origin/main`** (Stand Planung: `origin/main` hat 0.82.128 → voraussichtlich 0.82.129 oder höher; nie eine Nebenversion). Neuer Eintrag `## [x.y.z] – 2026-12-08` (bzw. Tag des Baus) ganz oben in `CHANGELOG.md`.
- Kein neues Recht in Teil 1: Rechte an der Anlage bleiben `infrastructure.*` (Entwurf 11 und 16 b). `fleet.*`, `buildings.*`, `obligations.*` kommen mit Teil 3.
- Am Datensatz immer `hasPermRec` (Abteilung und Bau-Sperre), nie nur `hasPerm`. Jede neue POST-Route: Regel in `gateRules` (`internal/web/perm_gate.go`), `mirrorGate` läuft über `authMiddleware` (`internal/web/handler.go:3133`), Spiegel und Wartungssperre wie die übrigen Infrastruktur-Formulare.
- Farben nur aus `web/static/ui/tokens.css` (`var(--…)`, `color-mix(…var(--…)…)`), keine `#…`/`rgb…` in Vorlagen (`TestColorLiteralsRatchet`); kein Inline-Skript in `base.gohtml`.
- Neue Oberfläche in **Fiori und Fluent, hell und dunkel**, beide Rahmen (klassisch und neu), 320/390/768/1024/1366 px und 120–160 % prüfen.
- Texte für Anwender deutsch, kurze Sätze; jeder neue `{{t "…"}}`-Text und jede neue Typbezeichnung in `web/i18n/en.json`, `mk.json`, `ro.json`, `tr.json` (`TestI18nCatalogsComplete`).
- Fremdes Ende, das die Person nicht sehen darf: Text genau **„Anlage einer anderen Abteilung“** (Anzeige) bzw. **„Anlage einer anderen Abteilung – bleibt erhalten“** (Bearbeiten-Block); nie Name, Pfad oder Kennung – auch nicht in der Historie.
- Nicht in Teil 1: Bereiche in der Leiste, Rechte `fleet.*`, Prüfpflicht → Auftrag, Art `replacement`, Schlauchliste/Sammelanlage, Handeingabe, Ausblenden im Baum.
- Jedes Feld, das eine Anlage nennt, steht in `constructionWriteFields` (`internal/web/construction_guard.go:205`), jedes nur danach klingende mit Grund in `constructionWriteFieldsIgnore` – die Bau-Sperre greift dann schon in der Middleware, nicht erst im Handler.
- Kopieren einer Anlage (`InfraCopyWeb`, `infra_bulk.go:122`) übernimmt **keine** Verknüpfungen (kein Standort, kein „Gehört zu“, kein „Versorgt“) – eine Kopie steht nirgends, bis man sie zuordnet.

**Bekannte Grenzen (bewusst, nicht in Teil 1):**
- Im Pfad einer sichtbaren Anlage (`h.infraPath`) stehen die Namen ihrer Vorfahren auch aus fremden Abteilungen (Bestand, AGENTS.md Punkt 49).
- Texte, die in Go entstehen (`Sub` der Zeilen im Reiter „Verknüpfungen“, Historientexte, Fehlermeldungen von `saveAssetLinks`): Fehlermeldungen von `saveAssetLinks` entstehen mit `uiError("…")` (`i18n.go:102`; der i18n-Test sammelt sie, `assetLinkError.Msg` trägt diesen Text, übersetzt beim Ausgeben); `Sub`-Texte und Historientexte über `tr(h.requestLang(r), …)` (`i18n.go:83`), `assetLinkHistoryText` bekommt dazu eine Übersetzungsfunktion. Diese `tr`-Texte erfasst `TestI18nCatalogsComplete` nicht – sie werden von Hand in die vier Kataloge eingetragen; was ohne Anfrage entsteht, bleibt deutsch.
- Ein gesperrtes Ziel (`locked_at`) darf als Standort/„Gehört zu“ gewählt werden und bekommt die Historienzeile an der Gegenseite: Sperren verhindert Änderungen **am** Datensatz, eine Verknüpfung gehört dem Gerät. Ein gesperrtes **Gerät** lehnt schon die Middleware ab (`pdh_system.go:272`, 423).

## Nachtrag: „+“ an Auswahlfeldern (Anwender 08.12.2026)

Wortlaut: „Setzte neben den auswahlfeldern ein + um einen neuen Eintrag anzulegen wie du es bei allen auswahlfeldern machen sollst. Dazu benötigt man eine Berechtigung“.

- Teil 1 baut das „+“ für alle Auswahlfelder aus Feldsätzen (Feldtyp `select`, Werte in `field_options`), also auch Fahrzeugart, Antrieb, Geräteart, Medium, Anschluss-Bauform und Winkel. Kleiner Baustein (eigene Aufgabe 2a, nach Task 2): Knopf „+“ rechts neben dem `<select>` (nur Symbol, `title`/`aria-label` „Neuen Eintrag anlegen“), öffnet ein kleines Fenster mit einem Namensfeld; `POST /fieldsets/fields/{fieldID}/options` legt den Wert an (doppelte Namen ohne Groß-/Kleinschreibung abgelehnt, ≤ 100 Zeichen, `mirrorGate`, `gateRules`), wählt ihn sofort im Feld aus und ergänzt alle anderen offenen Felder derselben Definition auf der Seite. Historie: Eintrag im Feldsatz-Verlauf, wer und wann.
- Neues Recht `fieldsets.options` („Auswahlwerte ergänzen“, Kategorie wie `fieldsets.manage`, ohne Abteilungsebene, weil Auswahlwerte für alle gelten); Migration gibt es allen Rollen mit `fieldsets.manage`. Ohne Recht wird das „+“ nicht angezeigt, und der Server antwortet 403. `fieldsets.manage` allein reicht nicht für den Knopf (getrennt vergebbar); Bereichsadministrator `system.admin` hat es über die Migration.
- Baustein so bauen, dass andere Auswahlfelder ihn später nutzen (`widgets/select_add.gohtml`, `web/static/ui/pdh-select-add.js` mit `data-add-url`, `data-add-perm`); das Umstellen aller übrigen Auswahlfelder (Kategorien, Lieferanten, Kostenstellen …) ist ein eigenes Paket nach dem 12.12. (Checkliste „Auswahlfelder erweitern“).
- Tests: `TestSelectAddOption` (ohne Recht kein Knopf und 403; Doppelname abgelehnt; Spiegel 409/423 wie üblich; neuer Wert in `field_options`), Handbuch-Absatz in Kapitel `fieldsets` als So-geht's, Recht im Kapitel Administration, CHANGELOG `### Neu` und `### Sicherheit`.

## Review Focus

1. **Ende in fremder Abteilung oder gesperrter Anlage im Bau:** Am Gerät steht „Anlage einer anderen Abteilung – bleibt erhalten“ ohne Auswahl; Speichern anderer Felder lässt diese Verknüpfung unverändert; an der Gegenseite und in der Historie erscheint nie der Name. → Task 5 (`TestAssetLinksForeignKept`), Task 7 (`TestAssetLinksHistoryMaskedIntegration`).
2. **Zwei Personen bearbeiten gleichzeitig dasselbe Gerät:** Wer mit veraltetem Standort speichert, bekommt „Inzwischen geändert …“ (409) statt still zu überschreiben; neu hinzugekommene „Gehört zu“-Zeilen der anderen Person werden nicht gelöscht. → Task 5 (`TestAssetLinksStale`).
3. **Ziel inaktiv, zum Löschen vorgemerkt oder gelöscht:** Auswahl wird abgelehnt; bestehende „Gehört zu“-/„Versorgt“-Verknüpfung dorthin wird nicht angezeigt und beim Speichern nicht berührt; ein **Standort** auf ein inaktives Ziel wird als „Standort: Anlage nicht mehr aktiv“ gezeigt und lässt sich ersetzen oder leeren (sonst wäre das Gerät dauerhaft gesperrt); endgültiges Löschen entfernt die Verknüpfungen beider Richtungen und hinterlässt an der Gegenseite eine Historienzeile. → Task 4 (`TestAssetLinksMigrationIntegration`), Task 5 (`TestAssetLinksInactiveTarget`).
4. **Kreis über „Gehört zu“ und Selbstbezug:** A gehört zu B, dann B gehört zu A – abgelehnt, auch wenn beide gleichzeitig speichern; ein Gerät kann nicht an sich selbst hängen. → Task 5 (`TestAssetLinksCycle`).
5. **Typwechsel und alte Lesezeichen:** Ein Fahrzeug mit `?tab=setup` öffnet den ersten Reiter; wird aus „Fahrzeug“ eine „Anlage“, erscheinen die Maschinen-Reiter wieder, Verknüpfungen bleiben. → Task 3 (`TestInfraDetailMachineTabs`).
6. **Erfundene Link-Kennungen:** Positionen, Entfernen und Behalten wirken nur auf Verknüpfungen dieses Geräts mit passender Rolle; eine fremde Link-ID im Formular ändert nichts. → Task 5 (`TestAssetLinksForeignLinkID`).

---

## Dateien (Überblick)

| Datei | Aufgabe |
|---|---|
| `migrations/NNN_infra_types_equipment.up.sql` | neu: acht Enum-Werte |
| `migrations/NNN+1_asset_links.up.sql` | neu: Tabelle `asset_links`, Indizes, Auslöser, vier Feldsätze |
| `migrations/checksums.txt` | beide eintragen |
| `internal/core/infrastructure/infrastructure.go`, `bulk.go` | Konstanten, `validInfraType` |
| `internal/core/infrastructure/types_enum_test.go` | neu: Enum-Vollständigkeit (Kern) |
| `internal/web/infra_type_groups.go` | neu: `infraTypeGroups` und Hilfsfunktionen (einzige Stelle Typ → Gruppe) |
| `internal/web/infra_web.go` | `infraTypes` erweitert, `infraTypeLabel`, `?new=`-Vorbelegung, `InfraDetailData`-Felder |
| `internal/web/partners.go`, `asset_info.go`, `chamber_test.go` | `infraTypeLabels` entfällt → `infraTypeLabel` |
| `internal/web/icons.go`, `record_symbols.go`, `work_tree.go` | Symbole, Schriftstärke, „Nur Anlagen“ |
| `internal/web/icons_used.txt` | fünf neue Symbolnamen (`TestIconsUsedListComplete`) |
| `web/static/ui/pdh-app.js`, `web/templates/widgets/frame_shared.gohtml` (Block `pdh-boot`) | Typbezeichnungen des Anlagen-Pickers aus `pdh-boot` statt fester Liste |
| `internal/web/construction_guard.go` | neue Anlagen-Felder ins Schreibnetz der Bau-Sperre |
| `internal/web/infra_bulk.go` | (nur Test) Kopie übernimmt keine Verknüpfungen |
| `internal/web/infra_types_test.go` | neu: Listen-Vollständigkeit, Gruppen, Farben |
| `internal/web/asset_links.go` | neu: Laden, Regeln, Speichern in einer Transaktion |
| `internal/web/asset_links_web.go` | neu: Route, Verknüpfungs-Gruppen, Historie-Texte |
| `internal/web/asset_links_test.go`, `asset_links_integration_test.go` | neu |
| `web/templates/widgets/asset_links_edit.gohtml` | neu: Block „Standort und Zugehörigkeit“ |
| `web/templates/infra_detail.gohtml`, `infrastructure.gohtml` | Block einbinden, Reiter je Typgruppe, Zahl am Reiter, Legende, Vorbelegung |
| `internal/web/handler.go`, `perm_gate.go`, `record_links.go` | Route, Gate-Regel, Gruppen und Historie |
| `web/templates/help.gohtml`, `widgets/help_figures.gohtml` | Handbuch, Skizze |
| `web/i18n/*.json`, `internal/web/i18n_test.go` | Übersetzungen, Typbezeichnungen in `i18nKeys` |
| `CHANGELOG.md`, `VERSION`, `AGENTS.md` | Version, offene Punkte |

---

### Task 1: Enum-Werte und Kern-Typliste

**Files:**
- Create: `migrations/NNN_infra_types_equipment.up.sql`
- Modify: `internal/core/infrastructure/infrastructure.go:19-26`, `internal/core/infrastructure/bulk.go:30-36`, `migrations/checksums.txt`
- Test: `internal/core/infrastructure/types_enum_test.go`

**Interfaces:**
- Produces: Konstanten `TypeGroup`, `TypeVehicle`, `TypeTrailer`, `TypePressureDevice`, `TypeHydraulicUnit`, `TypeHose`, `TypeBuildingPart`, `TypeBuildingSystem` (`InfraType`); `func EnumValuesFromMigrations(dir string) ([]string, error)` in `internal/core/infrastructure/enum.go` (liest `CREATE TYPE infra_type AS ENUM (…)` und alle `ALTER TYPE infra_type ADD VALUE IF NOT EXISTS '…'` aus `*.up.sql`, Reihenfolge nach Dateiname, ohne Doppelte) – Task 2 nutzt sie im Web-Test.

- [ ] **Step 1: Failing test** `TestValidInfraTypeCoversEnum` in `types_enum_test.go`:

```go
vals, err := EnumValuesFromMigrations("../../../migrations")
// err == nil; len(vals) == 13
// vals enthält "building","line","plant","device","drying_chamber","group","vehicle","trailer",
//   "pressure_device","hydraulic_unit","hose","building_part","building_system"
for _, v := range vals { if !validInfraType(InfraType(v)) { t.Errorf("%s fehlt in validInfraType", v) } }
if validInfraType("halle") { t.Error("unbekannter Typ gilt als gültig") }
```

- [ ] **Step 2: Lauf – schlägt fehl** – `go test ./internal/core/infrastructure -run TestValidInfraTypeCoversEnum` → FAIL (`EnumValuesFromMigrations` undefiniert).
- [ ] **Step 3: Migration schreiben** – `NNN_infra_types_equipment.up.sql`: Kopfkommentar (Zweck, „Werte nicht rückbaubar“, „in dieser Migration nicht benutzt“), dann acht Zeilen `ALTER TYPE infra_type ADD VALUE IF NOT EXISTS '<wert>';` in der Reihenfolge der Global Constraints. Nichts sonst in dieser Datei.
- [ ] **Step 4: Kern anpassen** – acht Konstanten in `infrastructure.go` (je Kommentar mit deutscher Bedeutung), `validInfraType` um alle acht erweitert, `EnumValuesFromMigrations` in neuer Datei `enum.go` (Regex auf `(?is)CREATE TYPE infra_type AS ENUM \(([^)]*)\)` und `(?i)ALTER TYPE infra_type ADD VALUE IF NOT EXISTS '([a-z_]+)'`).
- [ ] **Step 5: Lauf – grün** – derselbe Befehl → PASS.
- [ ] **Step 6: Prüfsumme** – `PDH_MIGRATIONS_APPEND=1 go test ./pkg/database -run TestMigrationsFrozen`, danach ohne Variable → PASS.
- [ ] **Step 7: Integration** – `PDH_TEST_DSN=… go test -tags integration ./pkg/database -run TestUUIDv7Policy` und Migrationslauf gegen die Labor-DB → keine neuen Fehler (bekannte Ausnahmen laut AGENTS.md Punkt 14).
- [ ] **Step 8: Commit** – `git add migrations/NNN_infra_types_equipment.up.sql migrations/checksums.txt internal/core/infrastructure/` · `git commit -m "Anlagentypen: Fahrzeug, Anhänger, Druckgerät, Hydraulik, Schlauch, Gebäudeteil/-technik, Ordner (Enum)"`

---

### Task 2: Alle Typlisten der Oberfläche, Typgruppen, Symbole, Farben, Übersetzungen

**Files:**
- Create: `internal/web/infra_type_groups.go`, `internal/web/infra_types_test.go`
- Modify: `internal/web/infra_web.go:88-108`, `internal/web/partners.go:412,491`, `internal/web/asset_info.go:223,428`, `internal/web/chamber_test.go:13-14`, `internal/web/icons.go:53-59`, `internal/web/record_symbols.go:107-115`, `internal/web/record_symbols_test.go:148`, `internal/web/work_tree.go:119-120`, `internal/web/i18n_test.go:104` (vor `return keys`), `web/templates/infrastructure.gohtml:40,44,100-101,117-123`, `web/templates/infra_detail.gohtml:111,176`, `web/i18n/{en,mk,ro,tr}.json`, `internal/web/testdata/color_literals.txt`, `internal/web/icons_used.txt`, `web/static/ui/pdh-app.js:418`, `web/templates/widgets/frame_shared.gohtml:4-20` (Block `pdh-boot`)

**Interfaces:**
- Consumes: `infrastructure.EnumValuesFromMigrations` (Task 1).
- Produces (in `infra_type_groups.go`):
  - `var infraTypeGroups = map[string]string{…}` – Typ → `"machines"|"fleet"|"pressure"|"building"`; fehlender Typ = `"machines"`.
  - `func infraTypeGroup(typ string) string`
  - `func infraTypeGroupLabel(group string) string` – `machines` „Maschinen“, `fleet` „Fuhrpark“, `pressure` „Druckgeräte & Hydraulik“, `building` „Gebäude“.
  - `func infraMachineTabs(typ string) bool` – false für `vehicle`, `trailer`, `hose`, `building_part`, `building_system`; sonst true.
  - `func assetLinkSuppliesAllowed(typ string) bool` – true nur für `pressure_device`, `hydraulic_unit`.
- Produces (in `infra_web.go`): `func infraTypeLabel(typ string) string` (Bezeichnung aus `infraTypes`, unbekannt → `typ`). `infraTypeLabels` wird gelöscht.

Neue Einträge in `infraTypes` (Reihenfolge = Rangfolge im Baum und Auswahlliste; vorhandene fünf bleiben mit unveränderter Bezeichnung und Farbe):

| Key | Label | Bg (nur Tokens) | Symbol `infra.<key>` | `nodeTier` | `workTreeKept` |
|---|---|---|---|---|---|
| `building` (bleibt) | Gebäude | wie bisher | wie bisher | 1 | nein |
| `group` (nach `building`) | Ordner | `color-mix(in srgb,var(--muted) 20%,transparent)` | `ti-folder` | 1 | nein |
| `drying_chamber`, `line`, `plant`, `device` (bleiben) | | | | | |
| `building_part` | Gebäudeteil | `var(--ok-soft)` | `ti-door` | 0 | ja |
| `building_system` | Gebäudetechnik | `var(--info-soft)` | `ti-building-cog` | 2 | ja |
| `vehicle` | Fahrzeug | `color-mix(in srgb,var(--accent) 20%,transparent)` | `ti-forklift` | 2 | ja |
| `trailer` | Anhänger | `color-mix(in srgb,var(--accent) 12%,transparent)` | `ti-truck-loading` | 2 | ja |
| `pressure_device` | Druckgerät | `var(--warn-soft)` | `ti-gauge` | 2 | ja |
| `hydraulic_unit` | Hydraulikaggregat | `color-mix(in srgb,var(--accent2) 20%,transparent)` | `ti-droplet` | 2 | ja |
| `hose` | Schlauchleitung | `color-mix(in srgb,var(--accent2) 12%,transparent)` | `ti-spiral` | 0 | nein |

(Alle Symbole sind in `web/static/vendor/tabler-icons/tabler-nodes-outline.json` vorhanden – geprüft. In `internal/web/icons_used.txt` fehlen `ti-building-cog`, `ti-door`, `ti-forklift`, `ti-spiral`, `ti-truck-loading` – sortiert eintragen, sonst wird `TestIconsUsedListComplete` rot; `ti-folder`, `ti-gauge`, `ti-droplet`, `ti-lock` stehen schon drin.)

Farben, bewusst festgelegt: Die fünf **alten** Typen behalten ihre heutigen Farben (`rgba(…)` mit 20 %, unverändert in `infraTypes`); die Legende zeigt künftig genau diese `.Bg` – sie wird also nur für die neuen Typen „aus den Tokens“. `vehicle`/`trailer` liegen auf `--accent` und wechseln damit bewusst mit dem Farbschema (Fuhrpark = „eigene Farbe der Firma“); alle anderen neuen Typen nutzen feste Bedeutungs-Tokens (`--ok/--info/--warn-soft`, `--accent2`, `--muted`).

- [ ] **Step 1: Failing tests** in `infra_types_test.go`:

```go
func TestInfraTypeListsCoverEnum(t *testing.T) {
	vals, err := infrastructure.EnumValuesFromMigrations("../../migrations")
	// für jeden Wert v:
	//   _, ok := infraTypeOf(v); ok
	//   iconDefault("infra."+v) != ""
	//   infraTypeLabel(v) != v
	//   infraTypeGroup(v) ∈ {"machines","fleet","pressure","building"}
	// und umgekehrt: jeder Key in infraTypes steht in vals (keine Typen ohne Enum-Wert)
}
func TestInfraTypeGroups(t *testing.T) {
	// infraTypeGroup("vehicle")=="fleet", ("trailer")=="fleet", ("hose")=="pressure",
	// ("pressure_device")=="pressure", ("building_system")=="building", ("building")=="building",
	// ("plant")=="machines", ("group")=="machines", ("unbekannt")=="machines"
	// infraMachineTabs: false für vehicle, trailer, hose, building_part, building_system; true für plant, pressure_device, group
	// assetLinkSuppliesAllowed: true nur pressure_device, hydraulic_unit
}
func TestInfraTypeColorsUseTokens(t *testing.T) {
	// für jeden der acht neuen Keys: Bg enthält "var(--", enthält weder "#" noch "rgb"
}
```

Dazu in `record_symbols_test.go:148` die Tabelle um `{"infra","group",1}`, `{"infra","vehicle",2}`, `{"infra","hose",0}`, `{"infra","building_part",0}`, `{"infra","building_system",2}` ergänzen und einen Test `TestWorkTreeKeptEquipment` (`workTreeKept("vehicle")`, `("pressure_device")`, `("building_part")` true; `("hose")`, `("group")`, `("device")` false).

- [ ] **Step 2: Lauf – schlägt fehl** – `go test ./internal/web -run 'TestInfraType|TestWorkTreeKeptEquipment|TestNodeTier'` → FAIL.
- [ ] **Step 3: Listen ergänzen** – `infraTypes` laut Tabelle; `infraTypeLabel` neben `infraTypeOf`; alle Aufrufer von `infraTypeLabels[typ]` (`partners.go:491`, `asset_info.go:223,428`) auf `infraTypeLabel(typ)` umstellen, die Variable in `partners.go:412` löschen, `chamber_test.go:13` auf `infraTypeLabel("drying_chamber")`; Symbole in `icons.go` Gruppe `infra`; `nodeTier` und `workTreeKept` laut Tabelle (Kommentar von `workTreePlant` sinngemäß ergänzen: „Betriebsmittel wie Anlagen, Schläuche zur Maschine darüber“); neue Datei `infra_type_groups.go` mit Kopfkommentar „einzige Stelle Typ → Bereich; Schritt B ersetzt sie durch eine Tabelle (Entwurf 4)“.
- [ ] **Step 4: Übersetzung und Legende** – In `i18nKeys` (`i18n_test.go`) `for _, ty := range infraTypes { add(ty.Label, "infraTypes") }` und für die vier Gruppenbezeichnungen; Auswahllisten `infrastructure.gohtml:101`, `infra_detail.gohtml:111,176` und **beide** Listen des Sammelanlegens `infrastructure.gohtml:40` (Ebene 1) und `:44` (Ebene 2) zeigen `{{t .Label}}`. Die feste Legende `infrastructure.gohtml:117-123` (vier `#…`-Farben) wird zur Schleife `{{range .Types}}` mit `background:{{css .Bg}}` und `{{t .Label}}`. Alle neuen Bezeichnungen und Gruppennamen in die vier Kataloge.
- [ ] **Step 4a: Picker-Bezeichnungen** – Die feste Liste `INFRA_TYPE_LABEL` in `web/static/ui/pdh-app.js:418` (kennt heute nur vier Typen, schon `drying_chamber` fehlt; `title`/`aria-label` im Anlagen-Picker zeigten sonst z. B. „vehicle“) entfällt. Stattdessen im Block `pdh-boot` (`widgets/frame_shared.gohtml`) ein Eintrag `"infraTypes"` mit `{Key → übersetzte Bezeichnung}` aus `infraTypes` (Hilfsfunktion `infraTypeLabelMap(lang)` in `infra_type_groups.go`, als Vorlagenfunktion registriert); `pdh-app.js` liest `(window.PDH_BOOT||{}).infraTypes` und fällt auf den Schlüssel zurück (Seiten ohne `pdh-boot`, z. B. Leitstand). Keine Vorlagen-Syntax in `web/static/ui/` (`TestUIFilesNoTemplateSyntax`). Test: `TestInfraTypeListsCoverEnum` prüft zusätzlich `infraTypeLabelMap("de")` enthält jeden Enum-Wert, und `bootValue(t, seite, "infraTypes")` liefert ein Objekt mit `vehicle`.
- [ ] **Step 4b: Symbol-Liste** – die fünf Namen sortiert in `internal/web/icons_used.txt`.
- [ ] **Step 5: Farbbasis senken** – `PDH_COLOR_BASELINE_UPDATE=1 go test ./internal/web -run TestColorLiteralsRatchet`, dann ohne Variable → PASS (`infrastructure.gohtml` sinkt um 4).
- [ ] **Step 6: Lauf – grün** – `go test ./internal/web -run 'TestInfraType|TestWorkTreeKept|TestNodeTier|TestI18nCatalogsComplete|TestChamber|TestIcons|TestColorLiterals|TestInfraDetailRender|TestPlantWatch|TestUIFilesNoTemplateSyntax|TestBaseInlineBudget'` → PASS (`TestIcons…` schließt `TestIconsUsedListComplete` ein).
- [ ] **Step 7: Commit** – `git commit -m "Anlagentypen in allen Listen: Bezeichnung, Symbol, Farbe, Typgruppe, Übersetzung"` (betroffene Dateien einzeln hinzufügen).

---

### Task 3: Reiter je Typgruppe und Anlegen mit vorbelegtem Typ

**Files:**
- Modify: `internal/web/infra_web.go:23-42,202-234,404-455,457-585`, `web/templates/infra_detail.gohtml:84-86,286,308,314`, `web/templates/infrastructure.gohtml:97-113,274-282`
- Test: `internal/web/infra_web_test.go`

**Interfaces:**
- Consumes: `infraMachineTabs` (Task 2), `infraTypeOf`.
- Produces: `InfraDetailData.HideMachineTabs bool` (Nullwert false = Reiter sichtbar, damit alle bestehenden Render-Tests, die `InfraDetailData{…}` ohne das Feld bauen – u. a. `setup_catalog_test.go:433`, `easy_texts_test.go:121`, `easy_mode_test.go:172`, `setup_easy_test.go:394`, `infra_history_view_test.go:201`, `part_scan_test.go:127`, `log_*_sort_test.go`, `company_web_test.go:62`, `chamber_test.go:72`, `downtime*` –, unverändert grün bleiben); `InfraPageData.NewType string`, `InfraPageData.NewParent string`.

Regeln: `HideMachineTabs = !infraMachineTabs(node.Type)`. Mit `HideMachineTabs` fehlen Reiter **und** Fenster `easy`, `setup`, `downtime` (die Daten bleiben; `recTab` in `pdh-viewer.js:140` fällt bei fehlendem Fenster auf den ersten Reiter zurück). `?new=<typ>` öffnet auf `/infrastructure` das vorhandene Formular „Infrastruktur hinzufügen“ mit diesem Typ; `&parent=<id>` belegt „Übergeordnet“ vor. Unbekannter Typ → wie heute (kein Öffnen); `parent` muss eine UUID sein **und** im sichtbaren Baum der Seite stehen (`data.AllNodes`, schon nach Sicht und Bau-Sperre gefiltert), sonst leer – sonst bliebe `nn-parent-id` mit einer unsichtbaren Kennung ohne Pfad gesetzt; geöffnet wird nur mit `CanEditInfra`. Kein neuer Weg, kein Assistent „Neu anlegen“.

- [ ] **Step 1: Failing tests** in `infra_web_test.go`:

```go
func TestInfraDetailMachineTabs(t *testing.T) {
	// d.Node.Type="vehicle", d.HideMachineTabs=true, d.CanEditInfra=true → out enthält NICHT
	//   `data-tab="easy"`, `data-tab="setup"`, `data-tab="downtime"`, `data-pane="setup"`
	// d.Node.Type="plant" ohne HideMachineTabs (Nullwert) → alle drei data-tab vorhanden
	// Handler-Ebene: infraDetailHideTabs("vehicle")==true, ("plant")==false, ("")==false
}
func TestInfrastructureNewPrefill(t *testing.T) {
	// InfraPageData{Types: infraTypes, NewType: "vehicle", NewParent: "11111111-1111-1111-1111-111111111111", BaseData: BaseData{CanEditInfra: true}}
	// out enthält `<option value="vehicle" selected>` und `openNewNode("11111111-1111-1111-1111-111111111111")`
	// mit NewType "" : kein `selected>` in der Typauswahl des Formulars, kein openNewNode-Aufruf beim Laden
}
func TestInfraNewQuery(t *testing.T) {
	// infraNewFromQuery(url.Values{"new":{"vehicle"},"parent":{"kein-uuid"}}) == ("vehicle", "")
	// infraNewFromQuery(url.Values{"new":{"halle"}}) == ("", "")
	// parent ist UUID, steht aber nicht in den sichtbaren Knoten → parent ""; steht drin → übernommen
}
```

- [ ] **Step 2: Lauf – schlägt fehl** – `go test ./internal/web -run 'TestInfraDetailMachineTabs|TestInfrastructureNewPrefill|TestInfraNewQuery'` → FAIL.
- [ ] **Step 3: Umsetzen** – `func infraNewFromQuery(q url.Values, visible func(id string) bool) (typ, parent string)` in `infra_web.go` (`visible` prüft gegen `data.AllNodes`); `Infrastructure` setzt `NewType/NewParent` nur mit `data.CanEditInfra`; Vorlage: Option `selected` bei `eq .Key $.NewType`, am Ende des vorhandenen Skripts `{{if .NewType}}document.addEventListener('DOMContentLoaded',function(){openNewNode({{.NewParent}})});{{end}}`. `InfraDetail` setzt `HideMachineTabs = infraDetailHideTabs(node.Type)` (= `!infraMachineTabs`); `infra_detail.gohtml` umschließt die drei Reiter (`:84-86`) und ihre Fenster (`:286`, `:308`, `:314`) mit `{{if not .HideMachineTabs}}`. Bestehende Render-Tests bleiben unverändert (Nullwert zeigt die Reiter).
- [ ] **Step 4: Lauf – grün** – `go test ./internal/web` (ganzes Paket, weil viele Render-Tests die Detailseite bauen) → PASS.
- [ ] **Step 5: Commit** – `git commit -m "Anlagen-Detail: Maschinen-Reiter je Typgruppe, Anlegen mit vorbelegtem Typ (?new=)"`

---

### Task 4: Tabelle `asset_links`, Löschauslöser, mitgelieferte Feldsätze

**Files:**
- Create: `migrations/NNN+1_asset_links.up.sql`, `internal/web/asset_links_integration_test.go` (Build-Tag `integration`)
- Modify: `migrations/checksums.txt`

**Interfaces:**
- Produces: Tabelle `asset_links` (Spalten genau wie Entwurf 5.2), Index-Namen `idx_asset_links_from`, `idx_asset_links_to`, `idx_asset_links_located_once`; Funktion `pdh_asset_links_on_infra_delete()` und Auslöser `trg_asset_links_infra_delete`; Feldsätze (Modul `infrastructure`) „Fahrzeug“ (`auto_match='vehicle'`), „Druckgerät“ (`'pressure_device'`), „Schlauchleitung“ (`'hose'`), „Brandmeldeanlage“ (`auto_match=''`, von Hand zuordnen).
- Test-Umgebung: `type assetLinkEnv struct{ *atEnv; h *Handler; router chi.Router }`, `func newAssetLinkEnv(t *testing.T) *assetLinkEnv`, `func (e *assetLinkEnv) asset(name, typ, dept, parent string) string` (wie `atEnv.infra`, mit Typ; Aufräumen löscht Anlagen samt Verknüpfungen) – Tasks 5–7 erweitern den Router.

Migration im Einzelnen:
- `CREATE TABLE IF NOT EXISTS asset_links` mit `id UUID PRIMARY KEY DEFAULT pdh_uuid_v7()`, `from_kind/to_kind TEXT NOT NULL`, `from_id/to_id UUID NOT NULL`, `role TEXT NOT NULL CHECK (role IN ('located_at','part_of','supplies'))`, `note TEXT NOT NULL DEFAULT ''` (≤ 500 im Programm), `position TEXT NOT NULL DEFAULT ''` (≤ 200), `created_at/updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()`, `created_by/updated_by UUID REFERENCES users(id) ON DELETE SET NULL`, `UNIQUE (from_kind, from_id, role, to_kind, to_id)`, `CHECK ((from_kind, from_id) <> (to_kind, to_id))`. **Keine** Fremdschlüssel auf `infrastructure` und kein CHECK auf die Art (Schritt B fügt eine Art ohne Umbau hinzu; die Art prüft das Programm).
- `idx_asset_links_from (from_kind, from_id, role)`, `idx_asset_links_to (to_kind, to_id, role)`, Teil-Unique `idx_asset_links_located_once ON asset_links (from_kind, from_id) WHERE role = 'located_at'`.
- Auslöser `AFTER DELETE ON infrastructure FOR EACH ROW` (Entscheidung zu Entwurf 7 „Historie an beiden Enden“: auch beim endgültigen Löschen): zuerst für jede Verknüpfung, deren **anderes** Ende eine Anlage ist und nicht `OLD.id`, eine Zeile in `record_history` an diesem anderen Ende (`ref_type 'infrastructure'`, `action 'update'`, `message ''`, `created_by NULL`): Gegenseite eines gelöschten Geräts `field_name 'linked_<rolle>'`, `old_value OLD.id`, `new_value ''` („gelöschte Anlage steht nicht mehr hier“); Gerät eines gelöschten Ziels `field_name 'link_<rolle>'`, `old_value OLD.id`, `new_value ''` („Standort: gelöschte Anlage → –“). Nur Kennungen, die Anzeige setzt „gelöschte Anlage“ ein (Task 7). Danach `DELETE FROM asset_links WHERE (from_kind='infrastructure' AND from_id=OLD.id) OR (to_kind='infrastructure' AND to_id=OLD.id)`. Löscht ein Teilbaum beide Enden, bekommt das zuerst gelöschte Ende noch eine Zeile an einer Anlage, die gleich darauf selbst gelöscht wird – harmlos, `record_history` hat keinen Fremdschlüssel auf `infrastructure`.
- Feldsätze je nur, wenn es keinen aktiven Feldsatz gleichen Namens im Modul `infrastructure` gibt – verglichen mit `lower(name) = lower('<Name>')` wie der Index `idx_field_sets_module_name`; dann ganz auslassen, keine Felder anhängen. Je Feldsatz ein `DO $$ … $$`-Block (oder `INSERT … SELECT … WHERE NOT EXISTS` mit `RETURNING id` in einer CTE), damit Felder und Auswahlwerte nur am neu angelegten Satz hängen. Felder (`field_defs`: name, field_type, unit, sort_order; Auswahlwerte in `field_options`):
  - Fahrzeug: Fahrzeugart (select: Stapler elektro, Stapler diesel, Stapler Gas, Radlader, Pkw, Lkw, Transporter, Sonstiges), Kennzeichen (text), Antrieb (select: Diesel, Benzin, Elektro, Gas, Hybrid), Tankinhalt (number, l), Akkukapazität (number, kWh), Baujahr (number).
  - Druckgerät: Geräteart (select: Kompressor, Druckbehälter, Trockner, Sonstiges), Max. Betriebsdruck (number, bar), Volumen (number, l), Baujahr (number).
  - Schlauchleitung: Nennweite (text, DN), Länge (number, mm), Betriebsdruck (number, bar), Medium (select: Hydrauliköl, Druckluft, Wasser, Kühlmittel, Sonstiges), Herstelldatum (date), Einbaudatum (date), Hersteller-/Chargennummer (text), Wechselturnus (number, Monate).
  - Brandmeldeanlage: Errichter (text), Anzahl Melder (number), Meldergruppen (number), Aufschaltung Feuerwehr (checkbox), Wartungsfirma (text).

**Nachtrag Materialverwaltung (Anwender 08.12.2026: „4. muss mit materialverwaltung koalieren, Rest passt“) – gilt für Tasks 4–8 und geht den Zeilen oben vor:**
- Materialangaben stehen nur im Lagerstamm (`spare_parts`), nie doppelt im Feldsatz. Die Feldsätze behalten nur Angaben des einzelnen Geräts:
  - Schlauchleitung: Herstelldatum (date), Einbaudatum (date), Hersteller-/Chargennummer (text), Wechselturnus (number, Monate). Nennweite, Länge, Betriebsdruck und Medium entfallen – sie gehören zum Lagerartikel.
    Anschlüsse (Anwender 08.12.2026: „Bei den Schläuchen müssen auch die Anschlüsse erfasst werden“) – je Ende A und B: Anschluss A/B Bauform (select: DKOL, DKOS, CEL, CES, BSP, NPT, JIC, ORFS, SAE-Flansch, Steckkupplung, Sonstiges), Anschluss A/B Größe/Gewinde (text, z. B. „M22x1,5 / 15L“), Anschluss A/B Winkel (select: gerade, 45°, 90°), Anschluss A/B Anschlussstelle (text, wo an der Maschine, z. B. „Zylinder Hubgerüst unten“). Sind Armaturen eigene Lagerartikel, werden sie zusätzlich als Ersatzteil (`uses_part`) mit Einbauort „Anschluss A“ bzw. „Anschluss B“ eingetragen. Test: Feldsatz Schlauchleitung hat 4 + 8 Felder; Bauform-Auswahl mit 11 Werten.
  - Fahrzeug, Druckgerät, Brandmeldeanlage wie oben (dort steht kein Material).
- Neue Rolle `uses_part` in `asset_links` (CHECK der Rollen um `'uses_part'` erweitern): `from_kind='infrastructure'`, `to_kind='spare_part'`, `to_id = spare_parts.id`, dazu Spalte `qty NUMERIC(14,3)` (NULL bei den übrigen Rollen, bei `uses_part` Pflicht > 0) und `position` als Einbauort („vorne links“). Bedeutung: „dieses Gerät braucht dieses Teil in dieser Menge“ – z. B. Schlauch → Lagerartikel „Hydraulikschlauch DN12 1,5 m“ × 1, Stapler → „Getriebeöl 80W-90“ × 5 l, Filter × 2. Grundlage für Teil 2 (Materialliste am Wartungsauftrag, Bestandsprüfung, Bestellvorgang).
  - Unabhängig von `spare_parts.infrastructure_id` („Teil gehört zur Anlage“, 1:n) – ein Lagerartikel kann an vielen Geräten stehen; vorhandene Wege dazu bleiben unverändert.
  - Löschauslöser: zusätzlich `AFTER DELETE ON spare_parts` entfernt `uses_part`-Zeilen mit Historie am Gerät (`field_name 'link_uses_part'`, `old_value` = Teil-Kennung); ausgeblendete Teile (`hidden_at`) werden in der Anzeige ausgefiltert wie inaktive Anlagen.
- Sicht und Rechte: Lesen und Anzeigen der Teilezeile nur mit Lagersicht auf das Teil (`stockscope.Sight` wie 0.82.106, sonst „Ersatzteil einer anderen Abteilung“ ohne Namen und ohne Bestand); Hinzufügen/Ändern/Entfernen mit `infrastructure.edit` am Gerät (`hasPermRec`) **und** Lagersicht auf das Teil; fremde Zeilen bleiben beim Speichern erhalten (Muster Regeln 8/9 in Task 5, Bindung an `from_id`, Rolle und sichtbares Ziel).
- Oberfläche (Task 6): im Block „Standort und Zugehörigkeit“ Abschnitt „Ersatzteile / Material“ mit Teile-Auswahl wie beim Material am Vorgang (`record_material.go`, `pdh-material.js` – vorhandene Suche wiederverwenden, nicht neu bauen), Menge mit Einheit des Teils, Einbauort; je Zeile Lagerbestand verfügbar (Bestand minus Reservierungen, nur mit Sicht) mit Hinweis „unter Mindestbestand“. Klick auf das Teil öffnet die Teileseite.
- Rückrichtung (Task 7): Teileseite (`PartDetailPage`) bekommt den Abschnitt „Verwendet in“ mit den Geräten (nur sichtbare, sonst Anzahl „und N in anderen Abteilungen“).
- Tests: `TestAssetLinksUsesPart` (Menge Pflicht > 0, unsichtbares Teil bleibt beim Speichern, fremde Link-ID abgelehnt, Teil ohne Sicht → 403, Löschen des Teils schreibt Historie); Wächter, dass die Schlauchleitung keine Felder Nennweite/Länge/Betriebsdruck/Medium mitbringt.
- Handbuch (Task 8): im Kapitel Infrastruktur „Ersatzteile am Gerät“ als So-geht's; im Kapitel Lager „Verwendet in“. CHANGELOG `### Neu` ein Satz dazu.

- [ ] **Step 1: Failing test** `TestAssetLinksMigrationIntegration`:

```go
// enum: SELECT array_agg(v::text) FROM unnest(enum_range(NULL::infra_type)) v  → enthält alle acht neuen Werte
// a := e.asset("AL Stapler ", "vehicle", "", root); h1, h2 := e.asset("AL Halle1 ","building",...), e.asset("AL Halle2 ",...)
// INSERT located_at a→h1 ok; zweites located_at a→h2 → Fehler (Unique 23505)
// INSERT a→a part_of → Fehler (Check 23514); role 'xyz' → Fehler (23514)
// part_of a→h1 und a→h2 gleichzeitig erlaubt (2 Zeilen)
// DELETE FROM infrastructure WHERE id=h1 → SELECT count(*) FROM asset_links WHERE to_id=h1 OR from_id=h1 == 0
//   und record_history an a: field_name 'link_located_at' bzw. 'link_part_of', old_value h1, new_value '', message ''
// DELETE a → keine Zeile mit from_id=a; record_history an h2: 'linked_part_of', old_value a
// Feldsätze: SELECT auto_match FROM field_sets WHERE module='infrastructure' AND name IN (…) AND active → 'vehicle','pressure_device','hose',''
// Schlauchleitung hat 8 field_defs, Medium 5 field_options
// Doppel-Schutz: in einer Transaktion Feldsatz „Fahrzeug“ deaktivieren, aktiven Feldsatz „fahrzeug“ (klein)
//   mit 0 Feldern anlegen, den Teil „Feldsätze“ der Migration (aus der Datei gelesen, Abschnitt zwischen
//   den Markierungen `-- feldsaetze:begin` / `-- feldsaetze:end`) noch einmal ausführen → kein neuer
//   Feldsatz, „fahrzeug“ hat weiter 0 Felder, die übrigen drei bekommen keine zweiten Felder; Rollback.
//   (Ein zweiter RunMigrations-Lauf prüft das nicht – angewendete Migrationen laufen nie wieder.)
```

- [ ] **Step 2: Lauf – schlägt fehl** – `PDH_TEST_DSN=… go test -tags integration ./internal/web -run TestAssetLinksMigrationIntegration` → FAIL (Tabelle fehlt).
- [ ] **Step 3: Migration schreiben** wie oben; Kopfkommentar mit Verweis auf Entwurf 5.2 und „Art ohne CHECK, Schritt B“; Feldsatz-Teil zwischen `-- feldsaetze:begin` und `-- feldsaetze:end` (für den Doppel-Schutz-Test, wiederholbar ausführbar).
- [ ] **Step 4: Prüfsumme** – `PDH_MIGRATIONS_APPEND=1 go test ./pkg/database -run TestMigrationsFrozen`, dann ohne Variable → PASS.
- [ ] **Step 5: Lauf – grün** – Integrationstest und `go test -tags integration ./pkg/database -run TestUUIDv7Policy` → PASS (bzw. nur bekannte Ausnahmen).
- [ ] **Step 6: Commit** – `git commit -m "asset_links: Verknüpfungstabelle mit Rollen, Löschauslöser, Feldsätze Fahrzeug/Druckgerät/Schlauch/BMA"`

---

### Task 5: Verknüpfungen laden und speichern (Regeln, Sicht, Abteilung)

**Files:**
- Create: `internal/web/asset_links.go`
- Test: `internal/web/asset_links_test.go`, `internal/web/asset_links_integration_test.go`

**Interfaces:**
- Consumes: `h.syncMayViewAsset(r, id)` (`sync_mapentries.go:236`, Sicht „ansehen oder bearbeiten“ je Abteilung samt Bau-Sperre über `hasPermRec`), `h.hasPermRec`, `assetLinkSuppliesAllowed` (Task 2), `infraTypeIcon`, `infraTypeLabel`, `infraTypeGroupLabel`, `h.infraPath`.
- Produces:

```go
const (
	assetKindInfra     = "infrastructure"
	roleLocatedAt      = "located_at"
	rolePartOf         = "part_of"
	roleSupplies       = "supplies"
	assetLinkForeign   = movesForeign        // „Anlage einer anderen Abteilung“
	assetLinkForeignKept = syncMapForeignLabel // „… – bleibt erhalten“
)
type assetLinkEnd struct {
	ID, Name, Path, Type, TypeLabel, TypeIcon, Group string // leer außer ID, wenn !Visible
	Visible bool
	Inactive bool   // nur beim Standort möglich: Ziel active=false oder hidden_at gesetzt
	NextDue string  // nächste Fälligkeit (TT.MM.JJJJ) der Arten inspection/risk_assessment, nicht superseded;
	                // ebenfalls leer, wenn !Visible oder Inactive
}
type assetLink struct {
	ID, Role, Position, Note string
	Other assetLinkEnd // das jeweils andere Ende
}
type assetLinkSet struct {
	LocatedAt *assetLink   // höchstens einer
	PartOf    []assetLink
	Supplies  []assetLink
	Incoming  []assetLink  // Gegenrichtung: Links mit to_id = diese Anlage (Other = das Gerät)
}
func (s assetLinkSet) Count() int
func (h *Handler) loadAssetLinks(r *http.Request, infraID string) (assetLinkSet, error)

type assetLinkInput struct {
	LocatedAt, LocatedAtFrom    string
	PartOfShown, PartOfKeep     []string          // Link-IDs
	PartOfPos                   map[string]string // Link-ID → Position
	PartOfAdd, PartOfAddPos     string
	SuppliesShown, SuppliesKeep []string
	SuppliesAdd                 string
}
func parseAssetLinkForm(r *http.Request) assetLinkInput   // Felder siehe Task 6
type assetLinkError struct{ Status int; Msg string }      // implements error
func (h *Handler) saveAssetLinks(r *http.Request, infraID string, in assetLinkInput) (msg string, err error)
```

Regeln (`saveAssetLinks`, in dieser Reihenfolge; Meldungen genau so):
1. `hasPermRec(r, "infrastructure.edit", "infrastructure", infraID)` sonst 403 „Keine Berechtigung, diese Anlage zu bearbeiten“ (vor der Transaktion).
2. Transaktion; `SELECT type FROM infrastructure WHERE id=$1 FOR UPDATE` (nicht gefunden → 404 „Anlage nicht gefunden“). Bei jedem Zugang über `part_of`: `pg_advisory_xact_lock(hashtext('pdh_asset_links_part_of'))` vor der Kreisprüfung.
3. Aktueller Standort – **ungefiltert** gelesen (`SELECT id, to_id FROM asset_links WHERE from_kind='infrastructure' AND from_id=$1 AND role='located_at' FOR UPDATE`, auch bei inaktivem oder vorgemerktem Ziel) – ≠ `LocatedAtFrom` → 409 „Inzwischen geändert – jemand hat die Verknüpfungen schon geändert. Bitte die Seite neu laden.“
4. Ist der aktuelle Standort für die Person nicht sichtbar (`syncMayViewAsset` false) und `LocatedAt ≠ LocatedAtFrom` → 403 „Der Standort liegt in einer anderen Abteilung und bleibt erhalten.“ Ein **inaktiver, aber sichtbarer** Standort darf ersetzt oder geleert werden.
4a. Standortwechsel (`LocatedAt ≠ LocatedAtFrom`): alte Zeile per `DELETE … WHERE id=<gelesene Link-ID>`, dann (wenn `LocatedAt` nicht leer) INSERT der neuen – nie über `ON CONFLICT` am Teil-Unique-Index vorbei.
5. Jedes neue Ziel (Standort, `PartOfAdd`, `SuppliesAdd`): gültige UUID, ≠ `infraID` (400 „Eine Anlage kann nicht mit sich selbst verknüpft werden.“), existiert mit `active AND hidden_at IS NULL` (400 „Ziel nicht gefunden oder nicht aktiv“), `syncMayViewAsset` (403 „Keine Berechtigung für das Ziel“).
6. `SuppliesAdd` nur mit `assetLinkSuppliesAllowed(type)` → sonst 400 „„Versorgt“ gibt es nur bei Druckgeräten und Hydraulikaggregaten.“
7. Kreis: rekursiv über `part_of` ab dem Ziel (Tiefe ≤ 50); erreicht `infraID` → 400 „„Gehört zu“ würde einen Kreis bilden.“
8. Entfernen nur aus `…Shown − …Keep`, per `DELETE … WHERE id=$1 AND from_kind='infrastructure' AND from_id=$infraID AND role=$rolle`, und nur, wenn das Ziel für die Person sichtbar ist (unsichtbare bleiben immer, auch wenn ihre ID in `…Shown` ohne `…Keep` steht). Nicht angezeigte (neu hinzugekommene, inaktive Ziele) werden nie berührt. Link-IDs, die nicht zu diesem Gerät gehören, werden still übergangen.
9. Positionen nur für IDs in `PartOfShown ∩ PartOfKeep` mit sichtbarem Ziel (≤ 200 Zeichen, gekürzt), per `UPDATE asset_links SET position=$2, updated_by=$u, updated_at=NOW() WHERE id=$1 AND from_kind='infrastructure' AND from_id=$infraID AND role='part_of'` – eine erfundene Link-ID eines anderen Geräts ändert nichts.
10. Neue `part_of`-/`supplies`-Zeile per `ON CONFLICT (from_kind, from_id, role, to_kind, to_id) DO NOTHING` (mit Ziel, damit der Teil-Unique-Index des Standorts nie still geschluckt wird); schon vorhanden → Meldung „… ist schon verknüpft“, kein Fehler. Der Standort-INSERT (Regel 4a) hat kein `ON CONFLICT`; eine Unique-Verletzung dort (gleichzeitiger zweiter Standort trotz `FOR UPDATE` am Gerät, z. B. über einen anderen Weg) → 409 wie Regel 3.
11. Historie in derselben Transaktion (Task 7, `assetLinkHistoryTx`); ohne Änderung Meldung „Keine Änderung“.
12. Erfolg: Meldung „Standort und Zugehörigkeit gespeichert“.

`loadAssetLinks`: eine Abfrage je Richtung, für `part_of`, `supplies` und `Incoming` nur Zeilen, deren anderes Ende `active AND hidden_at IS NULL` ist; der **Standort** wird immer geladen (sonst schickte das Formular `located_at_from=""` und Regel 3 sperrte das Gerät dauerhaft) – bei inaktivem Ziel `Inactive=true`, Anzeige „Standort: Anlage nicht mehr aktiv“, ersetzbar. Je anderes Ende `syncMayViewAsset` einmal (Ergebnis je Kennung merken); unsichtbar → nur `ID` und `Visible=false` (Sicht geht vor „inaktiv“: eine unsichtbare inaktive Anlage heißt weiter „Anlage einer anderen Abteilung – bleibt erhalten“). Reihenfolge: Rolle, dann Name.

- [ ] **Step 1: Failing unit test** `TestAssetLinkFormParse` (`asset_links_test.go`): Formular mit `located_at`, `located_at_from`, zwei `part_of_shown`, ein `part_of_keep`, `part_of_pos_<id>`, `part_of_add`, `part_of_add_pos` → `assetLinkInput` mit genau diesen Werten; Leerzeichen getrimmt; Position über 200 Zeichen auf 200 gekürzt.
- [ ] **Step 2: Failing integration tests** (`asset_links_integration_test.go`, Router mit `POST /infrastructure/{id}/links` → Task 6; bis dahin direkt `e.h.saveAssetLinks(withUser(req,u), id, in)` aufrufen):

```go
TestAssetLinksSaveRights   // Abteilung A: Stapler, Halle A; Abteilung B: Halle B.
                           // Benutzer mit infrastructure.edit nur in A: Standort Halle A → ok;
                           // Standort Halle B → 403 „Keine Berechtigung für das Ziel“; ohne edit am Stapler → 403
TestAssetLinksForeignKept  // Admin setzt Standort Halle B, part_of Maschine B und supplies Maschine B
                           // (Gerät = Druckgerät in A) sowie part_of Halle A; Benutzer A lädt:
                           // LocatedAt.Other.Visible==false, Name=="" ; speichert part_of_add Maschine A
                           // mit located_at_from=located_at=<id Halle B> → ok, Standort Halle B unverändert
                           // (a) gefälscht: located_at=<Halle A>, located_at_from=<Halle B> → 403 (Regel 4),
                           //     Standort bleibt Halle B
                           // (b) part_of_shown=<Link Maschine B> ohne part_of_keep → Zeile bleibt (Regel 8)
                           // (c) supplies_shown=<Link Maschine B> ohne supplies_keep → Zeile bleibt
TestAssetLinksForeignLinkID // Gerät X (A) und Gerät Y (B, mit part_of-Link L zu Maschine B, Position "alt");
                           // Benutzer A speichert an X mit part_of_shown=L, part_of_keep=L, part_of_pos_L="neu"
                           // und einmal part_of_shown=L ohne keep → L unverändert ("alt"), nicht gelöscht
TestAssetLinksStale        // located_at_from veraltet → 409, keine Änderung; part_of, das nach dem Laden
                           // ein anderer hinzugefügt hat (nicht in part_of_shown), bleibt beim Speichern
TestAssetLinksInactiveTarget // Ziel active=false → 400; bestehender part_of-Link, Ziel danach hidden_at gesetzt:
                           // loadAssetLinks zeigt ihn nicht, Speichern lässt ihn in der Tabelle;
                           // Standort Halle 1, Halle 1 danach active=false: loadAssetLinks liefert LocatedAt
                           // mit Inactive=true; Speichern mit located_at_from=<Halle 1>, located_at=<Halle 2>
                           // → ok, genau ein Standort (Halle 2); ebenso located_at="" → kein Standort
TestAssetLinksLocked       // Gerät locked_at gesetzt: POST über den Router → 423 (Middleware, pdh_system.go:272),
                           // keine Zeile; gesperrtes Ziel als Standort → ok (Grenze laut Global Constraints)
TestAssetLinksCycle        // A part_of B ok; B part_of A → 400; Selbstbezug → 400;
                           // zwei Goroutinen gleichzeitig (A→C und C→A): danach höchstens eine Zeile
TestAssetLinksSuppliesOnlyPressure // vehicle supplies → 400; pressure_device supplies Maschine → ok
```

- [ ] **Step 3: Lauf – schlägt fehl** – `go test ./internal/web -run TestAssetLinkFormParse` und `PDH_TEST_DSN=… go test -tags integration ./internal/web -run TestAssetLinks` → FAIL.
- [ ] **Step 4: Umsetzen** in `asset_links.go` laut Interfaces und Regeln. Fehler aus der Datenbank nie im Wortlaut an die Oberfläche (`database.UserError` bzw. `h.errText`); Unique-Verletzung beim Standort-INSERT (Regel 4a/10) → 409 wie Regel 3. Meldungen der Regeln 1–12 mit `uiError("…")` (Text = Übersetzungsschlüssel, in die vier Kataloge). `TestAssetLinksLocked` braucht den Router aus Task 6 – bis dahin `t.Skip` mit Verweis, in Task 6 scharf.
- [ ] **Step 5: Lauf – grün** – beide Befehle → PASS; dazu `go vet ./internal/web`.
- [ ] **Step 6: Commit** – `git commit -m "Verknüpfungen: Laden und Speichern mit Sicht je Ende, Abteilung, Sperre und Kreisprüfung"`

---

### Task 6: Block „Standort und Zugehörigkeit“ und Route

**Files:**
- Create: `internal/web/asset_links_web.go`, `web/templates/widgets/asset_links_edit.gohtml`
- Modify: `internal/web/handler.go:813-824` (Route neben `/infrastructure/{id}/edit`), `internal/web/perm_gate.go:659-661` (Regel neben `/move`), `internal/web/construction_guard.go:205-212` (Schreibnetz), `internal/web/infra_web.go` (`InfraDetailData.Links assetLinkSet`, `LinkSupplies bool`, `LinkErr error`), `web/templates/infra_detail.gohtml:222` (unter dem Stammdaten-Formular, vor `construction-card`)
- Test: `internal/web/asset_links_test.go`, `internal/web/asset_links_integration_test.go`

**Interfaces:**
- Consumes: `loadAssetLinks`, `saveAssetLinks`, `parseAssetLinkForm`, `assetLinkError` (Task 5); Vorlage `infra-tree-picker` (`widgets/infra_tree_picker.gohtml:26`, Felder `TargetID`, `SelectedLabelID`, `Label`, `Name`, `Value`, `SelectedLabel`; setzt `data-initial`); `infraRedirect` (`infra_web.go:237`).
- Produces: `func (h *Handler) InfraLinksWeb(w http.ResponseWriter, r *http.Request)` – `POST /infrastructure/{id}/links`; Vorlage `{{define "asset-links-edit"}}` mit Daten `dict "D" $` (InfraDetailData).

Formular (eigenes `<form method="post" action="/infrastructure/{id}/links">`, Abschnitt `rec-sec` „Standort und Zugehörigkeit“, nur im Fenster `master`, also nur mit `CanEditInfra`):
- **Standort**: Hülle `<div class="form-group" id="al-located-pick">` (der Picker selbst hat keine Hülle mit ID – Muster `infra_detail.gohtml:179`, `#infra-parent-pick`) um den `infra-tree-picker` mit `TargetID "al-located-id"`, `Name "located_at"`, `Value` = Kennung, `SelectedLabel` = Pfad; inaktiver, sichtbarer Standort → zusätzlich Hinweis „Standort: Anlage nicht mehr aktiv“ über dem Picker (Picker vorbelegt, damit „Speichern“ ihn leert oder ersetzt); unsichtbar → Text „Anlage einer anderen Abteilung – bleibt erhalten“ und `<input type="hidden" name="located_at" value="<id>">`, kein Picker. Immer `<input type="hidden" name="located_at_from" value="<aktuelle id>">` (auch bei inaktivem Ziel, siehe Task 5). Die Anlage selbst im Picker ausgeblendet (`<style>#al-located-pick [data-infra-node="<id>"]{display:none}</style>`, Muster `infra_detail.gohtml:181`).
- **Gehört zu**: je bestehender Zeile `part_of_shown=<linkID>`; sichtbar → Pfad, Eingabe `part_of_pos_<linkID>` (Position, `maxlength=200`), Haken `part_of_keep=<linkID>` (vorgehakt, Beschriftung „behalten“); unsichtbar → „… – bleibt erhalten“ ohne Haken (Server behält sie ohnehin). Darunter **ein** Picker in eigener Hülle `<div class="form-group" id="al-partof-pick">` mit `TargetID "al-partof-id"`, `Name "part_of_add"` plus Eingabe `part_of_add_pos` – „Hinzufügen“ ohne Skript-Zeilen; die Anlage selbst auch hier ausgeblendet (`#al-partof-pick [data-infra-node="<id>"]`).
- **Versorgt**: Abschnitt erscheint, wenn `LinkSupplies` **oder** schon Zeilen in `Links.Supplies` da sind (nach einem Typwechsel weg vom Druckgerät bleiben die Zeilen und müssen entfernbar sein). Zeilen wie „Gehört zu“ ohne Position (`supplies_shown`, `supplies_keep`); den Picker `supplies_add` (Hülle `#al-supplies-pick`) nur mit `LinkSupplies`, sonst Hinweis „„Versorgt“ gibt es nur bei Druckgeräten und Hydraulikaggregaten – bestehende Einträge lassen sich hier entfernen.“
- Knopf „Speichern“ (`btn btn-primary`), Hinweis `rec-sub`: „Leser sehen die Verknüpfung im Reiter „Verknüpfungen“.“ Zweiter Satz im `rec-sub`: „Speichert nur diesen Abschnitt – Änderungen in den Stammdaten darüber vorher speichern.“
- Zwei Formulare im Reiter Stammdaten: Der Block ist ein **eigenes** Formular **ohne** `data-edit-keep` – `pdh-edit.js:123-133` lässt Formulare in `[data-edit-keep]` ohne Nachfrage durch, ohne das Attribut fragt es bei offenen Bearbeitungsschritten vor dem Absenden nach. „Speichern“ hier lädt die Seite neu und verwirft ungespeicherte Eingaben im Stammdaten-Formular darüber; der Hinweissatz im `rec-sub` sagt das in beiden Rahmen. Im Browser (Task 8) prüfen, ob im neuen Rahmen nach einer Stammdaten-Eingabe die Nachfrage erscheint; erscheint sie nicht (Stammdaten-Eingaben sind dort keine Schritte), bleibt es beim Hinweis – kein Umbau von `pdh-edit.js` in Teil 1. Im Handbuch festhalten (Task 8).

Route: `InfraLinksWeb` → `parseAssetLinkForm` → `withTreeLock(func() (string, error) { return h.saveAssetLinks(...) })` (gleiche Prozess-Sperre wie Verschieben und Bearbeiten, `tree_move.go:37`) → `infraRedirect(w, r, "/infrastructure/"+id+"?tab=master", msg, err)`; `assetLinkError` liefert Text, Status über `infraRedirect` als `err=`. Gate: `gr(wPost, "infrastructure.edit", "infrastructure", false, `^/infrastructure`+gID+`/links$`)`.

Schreibnetz der Bau-Sperre (`construction_guard.go`): `located_at`, `part_of_add`, `supplies_add` in `constructionWriteFields` (nennen eine Anlage); in `constructionWriteFieldsIgnore` mit Grund: `located_at_from` („Standort beim Öffnen – nur Vergleich, ob inzwischen geändert, ordnet nichts zu“, wie `parent_from`), `part_of_shown`, `part_of_keep`, `supplies_shown`, `supplies_keep` („Kennungen von Verknüpfungen, keine Anlage“), `part_of_add_pos` („Text“). Die `part_of_pos_<linkID>`-Felder fängt das Netz nicht als Anlage (Präfix prüfen; sonst als Muster in die Ignorierliste).

- [ ] **Step 1: Failing tests** (`asset_links_test.go`):

```go
func TestAssetLinksRouteGated(t *testing.T) {
	_, perm, ref, _, hit := matchGate("POST", "/infrastructure/11111111-1111-1111-1111-111111111111/links")
	// hit && perm=="infrastructure.edit" && ref=="infrastructure"
}
func TestAssetLinksEditRender(t *testing.T) {
	// InfraDetailData{Node:{ID:"n1",Type:"vehicle"}, HideMachineTabs:true, CanEditInfra:true,
	//   Links: assetLinkSet{LocatedAt:&assetLink{ID:"l1",Role:"located_at",Other:assetLinkEnd{ID:"h9",Visible:false}},
	//   PartOf: []assetLink{{ID:"l2",Position:"Zylinder links",Other:assetLinkEnd{ID:"m1",Visible:true,Path:"Halle A › Presse 3"}}}}}
	// out enthält: `action="/infrastructure/n1/links"`, "Anlage einer anderen Abteilung – bleibt erhalten",
	//   `name="located_at" value="h9"`, `name="located_at_from" value="h9"`, `name="part_of_shown" value="l2"`,
	//   `name="part_of_pos_l2" value="Zylinder links"`, `id="al-partof-id" name="part_of_add"`
	// out enthält NICHT: `id="al-located-id"` (kein Picker bei fremdem Standort), "h9" als sichtbarer Text, `name="supplies_add"`
	// mit LinkSupplies=true: `name="supplies_add"` vorhanden; mit CanEditInfra=false: kein `/links"`
	// LinkSupplies=false, aber Supplies mit einer sichtbaren Zeile l3: `name="supplies_shown" value="l3"` und
	//   `name="supplies_keep"` vorhanden, `name="supplies_add"` fehlt
	// LocatedAt sichtbar und Inactive: "Standort: Anlage nicht mehr aktiv", `id="al-located-pick"`,
	//   `name="located_at_from" value="<id>"`; `#al-located-pick [data-infra-node="n1"]` und `#al-partof-pick [data-infra-node="n1"]`
}
func TestAssetLinksConstructionFields(t *testing.T) {
	// "located_at","part_of_add","supplies_add" ∈ constructionWriteFields;
	// "located_at_from","part_of_shown","part_of_keep","supplies_shown","supplies_keep" ∈ constructionWriteFieldsIgnore
}
```

- [ ] **Step 2: Failing integration test** `TestAssetLinksRouteIntegration`: Router aus `newAssetLinkEnv` mit `r.Post("/infrastructure/{id}/links", e.h.InfraLinksWeb)`; Admin setzt Standort per Formular → 303 ohne `err=`, Zeile vorhanden; Benutzer ohne Recht in der Abteilung → 303 mit `err=` und keine Zeile; veraltetes `located_at_from` → `err=` mit „Inzwischen geändert“. Bau-Sperre: Ziel `under_construction` in einem Teilbaum, für den der Benutzer nicht Mitglied ist → Ablehnung schon durch die Middleware (Router mit dem Bau-Wächter wie in den vorhandenen `construction_*_integration_test.go`; der Handler wird nicht erreicht, keine Zeile). Kopieren: Gerät mit Standort und `part_of` über `POST /infrastructure/{id}/copy` kopieren → die Kopie hat keine Zeile in `asset_links`. `TestAssetLinksLocked` (Task 5) hier scharf schalten.
- [ ] **Step 3: Lauf – schlägt fehl** – `go test ./internal/web -run 'TestAssetLinksRouteGated|TestAssetLinksEditRender|TestAssetLinksConstructionFields'` und Integration `-run TestAssetLinksRouteIntegration` → FAIL.
- [ ] **Step 4: Umsetzen** – Route, Gate-Regel, Vorlage, `InfraDetail` lädt `Links` (Fehler → `LinkErr`, Block zeigt „Verknüpfungen konnten nicht geladen werden.“ und kein Formular), `LinkSupplies = assetLinkSuppliesAllowed(node.Type)`. Nur Klassen und Token-Variablen (`rec-sec`, `rec-row`, `rec-sub`, `form-group`, `form-input`), keine festen Farben.
- [ ] **Step 5: Lauf – grün** – `go test ./internal/web -run 'TestAssetLinks|TestInfraDetailRender|TestColorLiterals|TestAPIV1WritesAreGuarded|TestConstruction'` und Integration `-run 'TestAssetLinks|TestConstruction|TestInfraCopy'` → PASS (die vorhandenen Wächter des Schreibnetzes finden neue Anlagen-Felder ohne Eintrag).
- [ ] **Step 6: Commit** – `git commit -m "Anlagen-Stammdaten: Block Standort und Zugehörigkeit mit Infra-Picker"`

---

### Task 7: Rückrichtung im Reiter „Verknüpfungen“, Zahl am Reiter, Historie ohne fremde Namen

**Files:**
- Modify: `internal/web/record_links.go:198-205` (Feldbezeichnungen), `:285-288` (Historie), `:348-350` (Gruppen), `internal/web/infra_web.go` (`InfraDetailData.LinkCount int`), `web/templates/infra_detail.gohtml:95` (Zahl am Reiter), `internal/web/asset_links_web.go`, `internal/web/asset_links.go`
- Test: `internal/web/asset_links_test.go`, `internal/web/asset_links_integration_test.go`

**Interfaces:**
- Consumes: `loadAssetLinks` (Task 5).
- Produces:

```go
func (h *Handler) linkAssetGroups(r *http.Request, infraID string) []linkGroup
// zwei Gruppen: „Standort und Zugehörigkeit“ (ausgehend: Standort, Gehört zu, Versorgt)
// und „Zugeordnete Betriebsmittel“ (eingehend); je Zeile linkItem{Label: Name oder assetLinkForeign,
// Sub: "<Rolle> · <Typ> · <Bereich>[ · <Position>][ · nächste Prüfung TT.MM.JJJJ]" (unsichtbar: nur Rolle),
// URL "/infrastructure/<id>" nur wenn sichtbar, Icon infraTypeIcon(typ) bzw. "ti-lock"}; leere Gruppen fehlen.

func assetLinkHistoryTx(ctx context.Context, tx pgx.Tx, field, refID, oldID, newID, userID string) error
// INSERT INTO record_history (ref_type 'infrastructure', action 'update', field_name field,
//   old_value oldID, new_value newID, message '') – Kennungen, nie Namen

func assetLinkHistoryText(field, oldV, newV string, label func(id string) string, tr func(string) string) string
// reine Funktion; label liefert Name, assetLinkForeign oder „gelöschte Anlage“ (bereits übersetzt);
// tr übersetzt die Satzbausteine (im Handler `lang := h.requestLang(r); func(s string) string { return tr(lang, s) }`, im Test Identität).
// Zeilen aus dem Löschauslöser (Task 4: new_value '', old_value = gelöschte Kennung) ergeben
// „gelöschte Anlage steht nicht mehr hier“ bzw. „Standort: gelöschte Anlage → –“.
func (h *Handler) maskAssetLinkHistory(r *http.Request, rows []HistoryView)
// setzt Message und Old/NewValue der Link-Zeilen auf Texte je Betrachter (eine Namensabfrage für alle Kennungen)
```

Historienfelder (Gerät = Quelle, Ziel = Gegenseite) und Texte von `assetLinkHistoryText`:

| Feld | Seite | Text bei neu / entfernt / geändert |
|---|---|---|
| `link_located_at` | Gerät | „Standort: {alt oder –} → {neu oder –}“ |
| `link_part_of` | Gerät | „Gehört zu: {neu} hinzugefügt“ / „Gehört zu: {alt} entfernt“ |
| `link_supplies` | Gerät | „Versorgt: {neu} hinzugefügt“ / „Versorgt: {alt} entfernt“ |
| `link_position` | Gerät | „Position: {alt} → {neu}“ (Werte sind Text, keine Kennung) |
| `linked_located_at` | Ziel | „{Gerät} steht jetzt hier“ / „{Gerät} steht nicht mehr hier“ |
| `linked_part_of` | Ziel | „{Gerät} gehört jetzt hierzu“ / „{Gerät} gehört nicht mehr hierzu“ |
| `linked_supplies` | Ziel | „Wird jetzt von {Gerät} versorgt“ / „Wird nicht mehr von {Gerät} versorgt“ |

Feldbezeichnungen in `historyFieldLabels`: `link_located_at` „Standort“, `link_part_of` „Gehört zu“, `link_supplies` „Versorgt“, `link_position` „Position“, `linked_located_at` „Betriebsmittel am Standort“, `linked_part_of` „Zugehöriges Betriebsmittel“, `linked_supplies` „Versorgt von“. Standortwechsel schreibt am alten **und** am neuen Ziel je eine Zeile.

- [ ] **Step 1: Failing unit tests**:

```go
func TestAssetLinkHistoryText(t *testing.T) {
	lbl := func(id string) string { return map[string]string{"h3": "Halle 3", "h5": "Halle 5", "s1": "Stapler 2", "x": assetLinkForeign}[id] }
	// ("link_located_at","h3","h5") == "Standort: Halle 3 → Halle 5"
	// ("link_located_at","","h5")   == "Standort: – → Halle 5"
	// ("linked_located_at","","s1") == "Stapler 2 steht jetzt hier"
	// ("linked_part_of","x","")     == "Anlage einer anderen Abteilung gehört nicht mehr hierzu"
	// ("link_position","Zyl. A","Zyl. B") == "Position: Zyl. A → Zyl. B"
	// ("linked_located_at","gone","") mit label(gone)=="gelöschte Anlage" == "gelöschte Anlage steht nicht mehr hier"
	// kein Ergebnis enthält "h3"/"s1"/"x" als Kennung
	// mit tr = Katalog "en": Satzbausteine englisch (Stichprobe "steht jetzt hier")
}
func TestAssetLinkGroupsRender(t *testing.T) {
	// linkGroups aus einem assetLinkSet mit einer sichtbaren und einer unsichtbaren eingehenden Zeile
	// (Hilfsfunktion assetLinkGroupsFrom(set assetLinkSet) []linkGroup, rein):
	// Gruppe „Zugeordnete Betriebsmittel“ mit 2 Items; unsichtbares Item: Label assetLinkForeign, URL "", Sub "Standort"
}
```

- [ ] **Step 2: Failing integration test** `TestAssetLinksHistoryMaskedIntegration`: Admin setzt Standort von Stapler (Abteilung B) auf Halle A; Benutzer nur in A ruft `GET /records/history/infrastructure/<Halle A>` und `GET /records/links/infrastructure/<Halle A>` → Antwort enthält „Anlage einer anderen Abteilung“, enthält weder Namen noch Kennung des Staplers; Admin sieht „Stapler … steht jetzt hier“. Anschließend löscht der Admin den Stapler endgültig → Historie an Halle A zeigt „gelöschte Anlage steht nicht mehr hier“ (Zeile aus dem Löschauslöser), ohne Kennung.
- [ ] **Step 3: Lauf – schlägt fehl** – `go test ./internal/web -run 'TestAssetLinkHistoryText|TestAssetLinkGroupsRender'` und Integration `-run TestAssetLinksHistoryMasked` → FAIL.
- [ ] **Step 4: Umsetzen** – `saveAssetLinks` (Task 5, Regel 11) ruft `assetLinkHistoryTx` für beide Enden; `RecordHistoryWeb` ruft direkt nach `recordHistoryAll` bei `m.RefType == "infrastructure"` `h.maskAssetLinkHistory(r, rows)` (wie `hideAccountIDs`, `record_links.go:286-288`); `RecordLinksWeb` hängt bei `m.Key == "infrastructure"` die Gruppen aus `linkAssetGroups` an; `InfraDetail` setzt `LinkCount = data.Links.Count()`, Reiter `links` zeigt ` <b>{{.LinkCount}}</b>` wenn > 0 (Muster `infra_detail.gohtml:84`). `Sub` der Zeilen in `linkAssetGroups` und die Gruppentitel über `tr(h.requestLang(r), …)` (Rollen, Typ, Bereich, „nächste Prüfung“); die reine `assetLinkGroupsFrom` bekommt dafür ebenfalls eine `tr`-Funktion. Neue Texte in die vier Kataloge.
- [ ] **Step 5: Lauf – grün** – `go test ./internal/web -run 'TestAssetLink|TestHistory|TestRecordLinks|TestI18nCatalogsComplete'` und Integration `-run 'TestAssetLinks|TestInfraParent|TestTreeMove'` → PASS.
- [ ] **Step 6: Commit** – `git commit -m "Verknüpfungen in beide Richtungen: Reiter Verknüpfungen, Zahl am Reiter, Historie ohne fremde Namen"`

---

### Task 8: Handbuch, Skizze, Änderungsprotokoll, Version, Gesamtprüfung

**Files:**
- Modify: `web/templates/help.gohtml:924-1000` (Kapitel `infrastructure`), `:2391` (Kapitel `fieldsets`), `web/templates/widgets/help_figures.gohtml` (neue Skizze), `CHANGELOG.md`, `VERSION`, `AGENTS.md` (Liste „Offene Punkte“), `web/i18n/*.json` falls Handbuchtexte übersetzt werden (wie Bestand)

**Interfaces:**
- Consumes: alles aus Task 1–7. Produces: `{{define "hb-fig-standort"}}` (schematisches SVG: links Baum mit „Fuhrpark › Stapler 2“, rechts Halle 3; Feld „Standort: Halle 3“ und Gegenseite „Zugeordnete Betriebsmittel“ – nur Klassen der vorhandenen Skizzen wie `bg3`, `acl`, `t-c`, `t-m`).

Inhalt Handbuch (Kapitel `infrastructure`, Anwendersprache, „So geht's“):
- Absatz „Betriebsmittel im Anlagenbaum“: neue Typen (Ordner, Fahrzeug, Anhänger, Druckgerät, Hydraulikaggregat, Schlauchleitung, Gebäudeteil, Gebäudetechnik) mit Beispielen; Feinheiten über Feldsätze; sie bleiben im Baum sichtbar.
- `.hb-howto` „So legst du ein Fahrzeug an und ordnest es einer Halle zu“ (`.hb-steps`): Ordner „Fuhrpark“ anlegen (Typ Ordner, Abteilung in den Stammdaten) → darunter „Hinzufügen“, Typ Fahrzeug (Hinweis: Adresse `/infrastructure?new=vehicle` öffnet das Formular schon mit dem Typ) → Reiter Stammdaten → „Standort und Zugehörigkeit“: Standort wählen, Speichern → an der Halle im Reiter „Verknüpfungen“ unter „Zugeordnete Betriebsmittel“.
- Kasten „Was PDH bei Verknüpfungen prüft“: Bearbeiten-Recht am Gerät, Ansehen-Recht am Ziel (je Abteilung); fremde Abteilung = „Anlage einer anderen Abteilung“, bleibt erhalten; ein Standort je Gerät, „Gehört zu“ mehrfach, kein Kreis; „Versorgt“ nur bei Druckgeräten und Hydraulik; inaktive Ziele nicht wählbar (ein Standort, der inzwischen inaktiv ist, steht als „Anlage nicht mehr aktiv“ da und lässt sich ersetzen); Löschen einer Anlage entfernt ihre Verknüpfungen und vermerkt das in der Historie der Gegenseite; eine Kopie übernimmt keine Verknüpfungen.
- Hinweis: „Speichern“ im Abschnitt „Standort und Zugehörigkeit“ speichert nur diesen Abschnitt – Änderungen in den Stammdaten darüber vorher speichern.
- Satz: Bei Fahrzeugen, Anhängern, Schläuchen, Gebäudeteilen und Gebäudetechnik fehlen die Reiter Meldetexte, Rüsttasten und Stillstandsgründe.
- Kapitel `fieldsets`: vier mitgelieferte Feldsätze; „Brandmeldeanlage“ von Hand zuordnen; vorhandene gleichnamige Feldsätze bleiben unberührt.
- Skizze `{{template "hb-fig-standort"}}` im Kapitel `infrastructure`.

CHANGELOG `## [x.y.z] – <Datum>`:
- `### Neu`: neue Anlagentypen samt Ordner im Baum und in allen Auswahllisten; Block „Standort und Zugehörigkeit“ (Standort, Gehört zu mit Position, Versorgt); Gegenrichtung im Reiter „Verknüpfungen“ mit Zahl; vier mitgelieferte Feldsätze; Anlegen mit vorbelegtem Typ über `?new=`.
- `### Geändert`: Maschinen-Reiter bei Fahrzeugen, Anhängern, Schläuchen, Gebäudeteilen und Gebäudetechnik ausgeblendet; die Legende der Anlagentypen zeigt alle Typen in denselben Farben wie der Baum; der Anlagen-Picker nennt die Typbezeichnung in der gewählten Sprache.
- `### Sicherheit`: Verknüpfungen nur mit Bearbeiten-Recht am Gerät und Sicht auf das Ziel in dessen Abteilung; Namen fremder Abteilungen erscheinen weder in der Anzeige noch in der Historie.

- [ ] **Step 1: Handbuch und Skizze schreiben** (Inhalt oben).
- [ ] **Step 2: Version** – `git fetch origin main && git show origin/main:VERSION`; `VERSION` = nächste Korrekturversion darüber; CHANGELOG-Eintrag ganz oben.
- [ ] **Step 3: AGENTS.md** – Punkt „Betriebsmittel Teil 1“ in der Liste „Offene Punkte“ eintragen (Branch, Migrationen NNN/NNN+1, kein neues Recht, Stand; Teil 2–4 und Schritt B offen); Kopfzeile „Stand …“ anpassen.
- [ ] **Step 4: Tests** – `go test ./internal/web -run 'TestHelpCoversAllPages|TestHelpChaptersMatch|TestChangelogMatchesVersion|TestI18nCatalogsComplete|TestColorLiteralsRatchet|TestClassicTopbarUnchanged|TestClassicWorkContentUnchanged|TestFrameHasWizards|TestEveryPageExactlyOneTemplate|TestBaseInlineBudget|TestUIFilesNoTemplateSyntax'` → PASS; danach `go vet ./...`, `go test ./...` und `PDH_TEST_DSN=… go test -tags integration ./internal/web ./pkg/database` → nur die bekannten roten (AGENTS.md).
- [ ] **Step 5: Browser** – lokal gerendert (Labor-DB, Edge über `playwright-core`): Anlagenbaum mit allen neuen Typen und Legende, Detailseite Fahrzeug (ohne Maschinen-Reiter) und Druckgerät (mit „Versorgt“), Block „Standort und Zugehörigkeit“ samt Picker (Tooltip zeigt die Typbezeichnung, nicht den Schlüssel; Anlage selbst nicht wählbar), Nachfrage bzw. Hinweis bei ungespeicherten Stammdaten (Task 6), Reiter „Verknüpfungen“ an der Halle, Historie; klassischer und neuer Rahmen, Fiori/Fluent, hell/dunkel, 320/390/768/1024/1366 px, 120–160 %: kein Überlauf, keine Konsolenfehler, Uhr und Benutzermenü ganz sichtbar; Assistenten „Neu anlegen“ und „Fertigstellen“ öffnen. Testdaten danach entfernen.
- [ ] **Step 6: Commit** – `git commit -m "Handbuch, Änderungsprotokoll und Version: Betriebsmittel Teil 1 (x.y.z)"`

---

## Selbstprüfung (erledigt)

- **Abdeckung (Entwurf 14.1 / 16 a):** Enum samt `group` → T1; Typgruppen, alle acht Typlisten (`infrastructure.go`, `bulk.go`, `infra_web.go`, `partners.go` zusammengeführt, `icons.go`, `record_symbols.go`, `work_tree.go`, `pdh-app.js` → `pdh-boot`) mit Vollständigkeits-Test → T1/T2; Farben über Tokens, Übersetzungen → T2; Reiter je Typgruppe, Anlegen mit vorbelegtem Typ → T3; Feldsätze, `asset_links`, Löschauslöser → T4; Sicht/Abteilung, Kreise, Standort einmal, inaktive Ziele, `hasPermRec` → T5; Block mit Infra-Picker, Route, `gateRules`, `mirrorGate` (über `authMiddleware`), Spiegel/Wartung wie Bestand → T6; Rückrichtung, Zahl am Reiter, Historie ohne fremde Namen → T7; Handbuch, CHANGELOG/VERSION → T8. Ausgelassen laut Auftrag: Bereiche, `fleet.*`, Prüfpflicht → Auftrag, `replacement`, Schlauchliste, Handeingabe, Ausblenden.
- **Typen/Signaturen:** `infraTypeLabel`, `infraTypeGroup`, `infraMachineTabs`, `assetLinkSuppliesAllowed`, `loadAssetLinks`, `saveAssetLinks`, `assetLinkInput`, `assetLinkSet`, `assetLinkHistoryTx`, `assetLinkHistoryText`, `maskAssetLinkHistory`, `linkAssetGroups`, `InfraLinksWeb` durchgängig gleich benannt.
- **Geprüfte Fundstellen im Code:** `perm_gate.go:182` (`hasPermRec`), `:457` (`gateRules`), `:660` (Muster `/move`); `mirror.go:423` + `handler.go:3133`; `tree_move.go:37` (`withTreeLock`); `sync_mapentries.go:232,236`; `movement_ref.go:82`; `record_links.go:198,238,285-288,314-356`; `infra_tree_picker.gohtml:26-45`; `infra_detail.gohtml:84-86,95,169-225`; `infrastructure.gohtml:97-123,274-282`; `pdh-viewer.js:137-141`; `migrations/069_field_sets.up.sql:13-67`; `migrations/118_drying_chamber.up.sql:10`; `anlagenterminal_authz_integration_test.go:28-114` (`atEnv`); `datanet_check_test.go:471` (`matchGate`); nach der Prüfung zusätzlich: `construction_guard.go:194-212`, `pdh-app.js:418`, `frame_shared.gohtml:4-20,241`, `pdh-edit.js:111-133` (`data-edit-keep` lässt ohne Nachfrage durch), `infra_bulk.go:122` (`InfraCopyWeb`), `i18n.go:83` (`tr(lang, …)`), `icons_used.txt`, `infrastructure.gohtml:40,44`, `migrations/042_…:23` (`record_history` ohne Fremdschlüssel auf die Anlage).

## Prüfung: eingearbeitet

Prüfung vom 08.12.2026 (0 kritisch, 6 wichtig, 12 klein) – alle wichtigen und alle kleinen eingearbeitet:

- W1 Standort auf inaktives Ziel: Task 5 Regeln 3, 4, 4a, 10, `loadAssetLinks`, `assetLinkEnd.Inactive`, Test `TestAssetLinksInactiveTarget`; Task 6 Anzeige „Standort: Anlage nicht mehr aktiv“; `ON CONFLICT` mit Ziel.
- W2 fremde Link-IDs: Regeln 8 und 9 an `from_id`/Rolle gebunden, Test `TestAssetLinksForeignLinkID`, Review Focus 6.
- W3 Angriffsfälle in `TestAssetLinksForeignKept` (a), (b), (c).
- W4 `icons_used.txt` in Task 2.
- W5 `HideMachineTabs` statt `MachineTabs` (Nullwert zeigt die Reiter), Task 3.
- W6 Schreibnetz `construction_guard.go` in Task 6 samt Tests.
- K7 Picker-Bezeichnungen über `pdh-boot` (Task 2 Step 4a).
- K8 Hüllen `#al-located-pick`, `#al-partof-pick`, `#al-supplies-pick`, Anlage selbst ausgeblendet, `Value`/`SelectedLabel` richtiggestellt.
- K9 „Versorgt“ nach Typwechsel entfernbar.
- K10 `lower(name)`; Doppel-Schutz-Test führt den Feldsatz-Teil erneut in einer Transaktion aus.
- K11 Historie beim endgültigen Löschen über den Auslöser (Kennungen, Anzeige „gelöschte Anlage“).
- K12 `NextDue` leer bei !Visible/Inactive; `infraPath`-Grenze in den Global Constraints.
- K13 beide Listen des Sammelanlegens; Farbentscheidung (alte Typen unverändert, Fuhrpark bewusst auf `--accent`); CHANGELOG-Satz angepasst.
- K14 gesperrtes Gerät → 423 getestet; gesperrtes Ziel bewusst erlaubt (Global Constraints).
- K15 `parent` nur aus dem sichtbaren Baum.
- K16 zwei Formulare: Hinweis im Block und im Handbuch, Browserprüfung.
- K17 Fehlermeldungen als `uiError` (vom i18n-Test erfasst, beim Ausgeben übersetzt), übrige Go-Texte über `tr(h.requestLang(r), …)`, Rest als bekannte Grenze.
- K18 Kopie übernimmt keine Verknüpfungen (Global Constraints, Test in Task 6).

## Prüfung: verworfen

- K16, Teilvorschlag „Block mit `data-edit-keep` abgrenzen“: verworfen. `pdh-edit.js:126` lässt Formulare in `[data-edit-keep]` **ohne** Nachfrage absenden – das Attribut würde die gewünschte Nachfrage gerade abschalten. Stattdessen Hinweis und Browserprüfung.
