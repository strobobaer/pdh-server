# Menüband: Standardtasten – Bauplan (0.82.145 bis 0.82.149)

Entwurf: `docs/superpowers/specs/2026-12-09-menueband-standard-design.md` (Festlegungen F1–F9,
Fragen 1–5). Branch `feature/menueband-standard` im Arbeitsordner `D:/pdh-menueband`.
Keine Migration, kein neues Recht. Vor dem Bau die Antworten auf die Fragen 1–5 einholen; bis dahin
gelten die Empfehlungen des Entwurfs.

Regeln für jede Aufgabe: erst Test (rot), dann Code (grün), gezielte Tests laufen lassen, Handbuch
und `CHANGELOG.md` nachziehen, lokal committen. Prüfbefehle in Git Bash mit Labor-Datenbank
(`PDH_TEST_DSN`), kein voller `go test ./...`; vor dem Merge `go vet ./...` und
`go test ./internal/web -count=1`. Versionsnummer: vor dem ersten Commit `git fetch origin main`,
dann die nächste freie Korrekturversion nehmen (`VERSION`, oberster Eintrag in `CHANGELOG.md` –
`TestChangelogMatchesVersion`).

## Paket 0.82.145 – Baustein, Leiste, Start, Infrastruktur, Lager

### T1 Baustein `standardEditGroup` und `defaultStd`

Dateien: neu `internal/web/ribbon_std.go`, `internal/web/ribbon_std_test.go`; ändern `ribbon.go`
(`ribbonItem` um `Std stdKey`, `Clip string`, `Dirty bool`; `ribbonGroup` um `Std bool`;
`ribbonActions` um `std-new std-save std-copy std-paste std-bulk std-cancel std-cut std-mark`),
`page_actions.go` (`pageActs.Std *stdEdit`).

Signaturen (siehe Entwurf 5.1):
```go
type stdKey string
type stdItem struct{ Label, Tip, Href, Arg, Why string; Menu []ribbonItem; Absent bool }
type stdEdit struct{ Kind, Sel, SelName string; Item map[stdKey]stdItem }
func standardEditGroup(b *BaseData, s *stdEdit) ribbonGroup
func stdBar(b *BaseData, s *stdEdit) []ribbonItem
func defaultStd(b *BaseData, tpl pageTemplate) *stdEdit // F2: Vorlage Liste/Detail/Baum/Einstellungen/Tabelle/Planung = acht graue Tasten; Cockpit = Speichern, Abbrechen; Aktion = Abbrechen; Dienst/Druck/Hilfe = nil
```
`ribbonFor`: Band der offenen Seite = `standardEditGroup` zuerst, dann `pa.Band`; das Band der Seite
wird auch bei Seiten ohne eigene Gruppen angelegt (`tabs` bekommt für die offene Seite ein Band,
wenn `pa.Std != nil`).

Tests (`ribbon_std_test.go`):
- `TestStdGroupOrderAndKeys`: `standardEditGroup` liefert 8 Items mit Keys `std-new, std-save,
  std-copy, std-paste, std-bulk, std-cancel, std-cut, std-mark` in dieser Reihenfolge; `Action` jeweils
  gleich dem Key.
- `TestStdWhyMakesGrey`: `Item[stdMark]{Why:"x"}` -> `ribbonItem.Why=="x"`, kein `Href`/`Action`-Aufruf nötig
  (graue Tasten behalten `Action` für den Tooltip-Fokus, wie `ribbon_why_test.go`).
- `TestStdCockpitOnlySaveCancel` und `TestStdActionOnlyCancel`: `defaultStd` je Vorlage hat genau die
  Tasten aus F2, `Absent` entfernt die übrigen.
- `TestStdGroupOncePerBand`: über alle `pageTemplateOf`-Seiten und `pageExtraUses` (mit Band) baut
  `ribbonFor` (ohne Datenbank, `BaseData` mit `navCan` = alles) ein Seitenband; jede der acht Tasten
  kommt genau einmal im Seitenband vor.
- `TestStdKeysNotInStart`: Start enthält keinen Key mit Präfix `std-`; `pa.Start` enthält keine
  Standardtaste (`save-edit`, `cancel-edit` raus).
- `TestNewAssignOnlyInStart`: außerhalb von Start gibt es kein Item mit `Action=="create"` und keins
  mit Key `assign` oder `rec-assign` (ändert `TestRibbonActionsNew`, `ribbon_why_test.go:162`).

Prüfbefehl: `go test ./internal/web -run 'TestStd|TestNewAssignOnlyInStart|TestRibbon' -count=1`

### T2 Start: „Zuweisen“ mit Auswahl, Dashboard/Cockpit bereinigen

Dateien: `ribbon.go:97-108`, `page_actions.go:47-90`.
- `assign` bekommt `Menu` (Entwurf F4): „Offene Vorgänge ohne Zuweisung“ (Href `/assignments`) und, wenn
  `b.Work != nil` und `workSelID(b.Work) != ""`, „Diesen Vorgang zuweisen“ (`Action rec-focus`, `Arg assign`,
  grau mit `rec.Assign.Why` falls nicht erlaubt). Ohne Vorgangsseite bleibt es das einfache Item.
- Dashboard und Cockpit: Speichern/Abbrechen aus `Band` (Gruppe „Startseite“/„Cockpit“) und aus `Start`
  entfernen; sie kommen aus `standardEditGroup` (Cockpit-Voreinstellung). `dashboard-edit`, `addw`,
  `dash-reset`, `dash-standard` bleiben eigene Gruppen.

Tests: `TestStartAssignMenu` (Menü mit zwei Einträgen auf Vorgangsseite mit gewähltem Vorgang, ohne Auswahl
zweiter Eintrag grau mit „Erst einen Vorgang wählen …“, auf anderer Seite einfacher Link);
`TestDashboardBandNoDuplicateSave` (Start und Band enthalten zusammen genau ein `std-save`);
`TestCockpitBand` (`cockpit_test.go:286`) und `TestStartAreaBands` (`nav_areas_test.go:43`) angepasst.

### T3 Behandler und Zwischenablage (JS)

Dateien: neu `web/static/ui/pdh-std.js`; ändern `web/static/ui/pdh-frame.js` (`ACTIONS`: die acht Namen
rufen `window.pdhStd.<name>(arg, el)`; `save-edit`/`cancel-edit` bleiben als Alias auf `pdhStd.save`/
`pdhStd.cancel`), `web/static/ui/pdh-tree-drag.js` (kleine Öffnung `window.pdhTreeDrop(id, targetId)` –
wiederverwendet Nachfrage, `treeMoveMu`-Route und Rückgängig), `web/templates/frame.gohtml` (Skript
einbinden über `uiURL`; `pdh-boot`-Einträge `"t"`: „Keine Änderung zu speichern“, „kopiert“, „ausgeschnitten“,
„Grund für die Löschvormerkung“, „Änderungen verwerfen?“).
API: `pdhStd.register({save, cancel, dirty, sel, clipKind})`, `pdhStd.sel()`, `pdhStd.clip.get/set/clear`,
`pdhStd.refresh()`. Keine Vorlagen-Syntax (`TestUIFilesNoTemplateSyntax`), keine festen Farben.
Behandler: `std-new` (`show:`/`create:`/Menü), `std-save`/`std-cancel` (register, sonst
`form[data-std-form]`, Nachfrage bei `dirty`), `std-copy`/`std-cut` (`pdh.clip` in `sessionStorage`,
Esc leert, `.std-cut` dämpft), `std-paste` (Kopie: vorhandenes Kopieren-Formular mit Ziel; Ausschneiden:
`pdhTreeDrop`), `std-bulk` (vorhandene Sammelfunktion mit Knoten), `std-mark` (Fenster mit Grund, POST
`/records/state/{module}/{id}` `action=mark`, Fehlertext über `pdhErrText`).

Tests (Node-Skripttests wie `TestStocktakeScriptBehaviour`, `stock_*_test.go`; `ui_script_std_test.go`):
- `TestStdScriptClipboard`: copy -> `sessionStorage['pdh.clip']` enthält nur `mode, kind, id, label, parent`,
  kein weiteres Feld; Esc leert; Paste ohne passende `kind` ist ein No-Op.
- `TestStdScriptPasteCutCallsMove`: Paste nach Cut ruft `pdhTreeDrop(id, target)` genau einmal nach Nachfrage;
  ohne Bestätigung nichts.
- `TestStdScriptMarkNeedsReason`: Vormerken ohne Grund sendet nicht; mit Grund genau ein POST auf
  `/records/state/infrastructure/<id>` mit `action=mark`.
- `TestStdScriptSaveFallsBackToForm`: ohne `register` und ohne `form[data-std-form]` bleibt die Taste grau.
- `TestUIFilesNoTemplateSyntax`, `TestColorLiteralsRatchet` bleiben grün.

Prüfbefehl: `go test ./internal/web -run 'TestStdScript|TestUIFilesNoTemplateSyntax|TestColorLiteralsRatchet' -count=1`
(Node muss installiert sein; sonst überspringen die Skripttests wie bisher).

### T4 Leiste im Formular und Breakpoint

Dateien: neu `web/templates/widgets/form_bar.gohtml` (`{{define "form-bar"}}` mit `range .` über `stdBar`
und `frame-ribbon-item`), `internal/web/frame.go`/`base_data` (`BaseData.StdBar []ribbonItem`, gesetzt in
`ribbonFor`), `web/templates/frame.gohtml` (Vorlage `form-bar` am Anfang der Mitte),
`web/static/ui/frame.css` (Regeln aus Entwurf 5.3), `web/templates/widgets/frame_new.gohtml:90`
(`data-std-group` an der Gruppe, `data-std`/`data-std-clip` an den Items).
Tests (`form_bar_test.go`):
- `TestFormBarMatchesBand`: Keys, Labels und `Why` von `stdBar` gleich der Gruppe.
- `TestStdBreakpointHidesGroup`: `frame.css` enthält `@media (max-width:1180px)` mit
  `.ribbon-group[data-std-group]{display:none}` und `.fbar{display:flex`; außerhalb `.fbar{display:none}`.
- `TestFormBarRenderedOnce`: gerenderte Seite enthält `data-fbar` genau einmal, nicht im eingebetteten
  Rahmen (`pdh-embedded`) und nicht im klassischen Rahmen (`TestClassicTopbarUnchanged`).
Browserprüfung (lokal gerendert, Edge): 320/390/768/1024/1366 px, 100/130/160 %, Fiori/Fluent, hell/dunkel;
Uhr und Benutzerknopf immer ganz sichtbar; Gruppe im Band bis 1180 px weg, Leiste da; darüber umgekehrt;
Tab-Reihenfolge ohne doppelte Tasten.

### T5 Infrastruktur: erstes Band

Dateien: `page_actions.go` (neuer `case "infrastructure"` über `infraPageActs`), neu
`internal/web/infra_ribbon.go`, `web/templates/infrastructure.gohtml` (Knöpfe „Hinzufügen“,
„Sammelanlegen“, Kopieren am Knoten aus dem Inhalt nehmen bzw. nur noch als Zeilenaktion; Zeile setzt
`data-std-sel`, `data-std-kind="infrastructure"`, `data-std-parent`; Skript setzt Markierung bei Klick).
Belegung: `+` „Neuer Eintrag“ bzw. „Neuer Eintrag unter ‚X‘“ (`openNewNode(parent)`; Recht
`hasPermRec(r,"infrastructure.edit","infrastructure",sel)`, ohne Auswahl `h.hasPerm` „überall“),
Kopieren/Einfügen/Ausschneiden/Sammelanlegen/Vormerken wie Entwurf 4.1. Rechte rechnet
`infraActsFor(r, sel)` wie die Routen (`infraMove`, `InfraCopyWeb`, `InfraBulkWeb`, `RecordStateWeb`).
Tests (`infra_ribbon_test.go`): `TestInfraRibbonStd` (Labels, Ziele, Why ohne Recht/ohne Auswahl),
`TestInfraRibbonPasteUsesMoveRoute` (Quelltext enthält keine zweite Verschiebe-Route; Einfügen nach Cut nutzt
`pdhTreeDrop`), `TestInfraRibbonRights` (Rolle nur mit `infrastructure.view` -> alles außer Kopieren grau mit
„Dafür fehlt das Recht …“), `TestClassicInfraRecordsUnchanged` bleibt grün.

### T6 Lager, Ersatzteile, Lagerbewegungen

Dateien: `stock_ribbon.go` (Gruppen „Neu“ 70-86 und `node-copy`/`node-move` entfernen, aus `stdEdit` füllen;
`acts` (`stock_frame.go`) liefert Why), `stock_frame.go` (`buildStockActs` um `Std`-Angaben), Vorlagen
`widgets/stock_*.gohtml` (Markierung `data-std-sel`).
Belegung nach Entwurf 4.1: Ersatzteile + „Neues Ersatzteil“ (`show new-part-form`), Lager + „Neuer
Lagerort/Unterort“, Sammelanlegen Lager, Kopieren Lagerort, Ausschneiden Lagerort, Teile: Kopieren nach
vorhandener Teile-Kopierfunktion (zuerst `Grep` nach der Teil-Kopie; fehlt sie, grau), Vormerken `part`/
`storage`, Lagerbewegungen komplett grau mit Grund.
Tests: `TestStockRibbonStd` (je Seite `part`, `parts`, `storage`, `storage-node`, `moves` die acht Tasten
mit erwarteten `Why`), `TestStockRibbonEveryButtonPresent` und `TestStockRibbonGroups` (angepasst: Gruppe
„Neu“ weg, Standardgruppe da), `TestStockRibbonNodeDeleteGreyWithStock` (Vormerken grau mit Bestand),
`TestStockRibbonTransfer`, `TestStockRibbonLinks`, `TestRibbonActionsStock` (neue Namen), `TestStockRibbonTargetsExist`.

### T7 Handbuch, Änderungsprotokoll, Übersetzung (Paket 0.82.145)

`web/templates/help.gohtml` (Kapitel zum Menüband/Oberfläche: „Die Tasten Bearbeiten – Neu, Speichern,
Kopieren, Einfügen, Sammelanlegen, Abbrechen, Ausschneiden, Zum Löschen vormerken“, „So geht’s“ mit
`.hb-howto`/`.hb-steps`; Kapitel Lager und Infrastruktur verweisen), `widgets/help_figures.gohtml`
(Skizze), `CHANGELOG.md` (`### Geändert`: Tasten Neu und Zuweisen nur unter Start; Standardgruppe und Leiste
am Handy/Tablet), `VERSION`, Übersetzungen en/ro/tr/mk (die Datei mit den `tr`-Texten per `Grep "Erst einen
Vorgang wählen"` finden; neue Texte: Beschriftungen aller Tasten, Gründe, Texte von `pdhT`).
Tests: `TestHelpCoversAllPages`, `TestHelpChaptersMatch`, `TestChangelogMatchesVersion`, i18n-Test des
Repositorys (Vollständigkeit der Sprachen).

## Paket 0.82.146 – Vorgänge

### T8 Vorgangsseiten

Dateien: `work_ribbon.go` (Gruppe „Neu“ 104-118 -> `stdItem{Menu}`; `rec-assign` 299 entfernen; `workNewDefs`
bleibt als Datenquelle; Wartung: Plus mit Menü Einzelauftrag/Plan/Rundgang, Klick = Einzelauftrag),
`work_frame.go` (`b.Work.News` bleibt Quelle der Gründe), `work_brief.go`/`widgets/work_brief.gohtml`
(Kurzansicht tauscht nur „Bearbeiten“/„Vorgang“, die Standardgruppe bleibt), Stillstände/KVP/Projekte:
eigene `…PageActs` mit Neu-Funktion (zuerst belegen: `Grep` nach den Routen `/kvp/new`, `/projects` Neu,
`/downtime` Neu; Rechte aus `navDefs`).
Speichern/Abbrechen: Detailseiten der Vorgänge registrieren `pdhStd.register` mit den Feldern
(`data-rec-field`, `pdhRecSave`); in der Liste (Kurzansicht) grau „Erst auf der Detailseite bearbeiten“.
Tests: `TestWorkRibbonStd` (je Art Plus-Beschriftung, Kopieren/Einfügen/Ausschneiden/Sammelanlegen/Vormerken
grau mit festem Grund), `TestWorkNewMenu` (Wartung: drei Menüeinträge mit Rechten), `TestWorkRibbonNoAssign`
(kein `rec-assign` im Band, Start hat ihn), `TestWorkRibbonEditTabs` (Gruppe „Bearbeiten“ der Vorgänge
heißt in der Anzeige „Vorgang bearbeiten“, damit nicht zwei Gruppen „Bearbeiten“ im Band stehen – Konflikt
auflösen: Standardgruppe heißt „Bearbeiten“, die Vorgangsgruppe „Vorgang“, die Reiter-Gruppe „Reiter“),
`TestClassicWorkContentUnchanged`, `TestWorkBriefRibbon` (angepasst).

## Paket 0.82.147 – Personen, Rollen, Einstellungen, Messmittel, Labor

### T9 Seiten dieser Gruppe

Dateien: `people_ribbon.go:147` (`person-new` -> Plus „Neue Person“), `roles_tree.go:149-150`
(`role-save` -> `std-save`, `role-delete` bleibt eigene Taste „Löschen“), `settings_ribbon.go:56-69`
(`settings-save` und `settings-reset` verschwinden; `pdhSettings.register`), `page_actions.go` (gauges, lab,
lab-plans: eigene Neu-Tasten ersetzen), Abteilungen (`org_units.go`), Verwaltungsseiten je „Neue/r …“.
Alle neuen Beschriftungen in i18n.
Tests: `TestPeopleBandGroups` und `TestRibbonActionsPeople` (angepasst), `TestRolesBandRankRules`,
`TestSettingsBandSave`, `TestSettingsSaveOnlyInBand` (Speichern nur in der Standardgruppe),
`TestRibbonActionsSettings`, `TestGaugesRibbonStd`, `TestLabRibbonStd`, `TestClassicPeopleContentUnchanged`,
`TestClassicAdminContentUnchanged`.

## Paket 0.82.148 – Daten und Anlagen

### T10 Import, Export, Abgleich, Zuordnungen, IT, VPN, ESPPDH, Energie

Dateien: je Seite ein `…PageActs` (neu `internal/web/data_ribbon.go`, `assets_ribbon.go`) mit vorhandener
Neu-Funktion; Zuordnungen: Sammelanlegen = `ImportMappingBulkWeb`/`ExportMappingBulkWeb` (`mapping_bulk.go`),
VPN: `VPNBulkWeb`; die Vorlage „Tabelle/Zuordnung“ meldet Speichern/Abbrechen aus dem Zuordnungsformular.
Tests: `TestDataRibbonStd`, `TestMappingBulkStd` (Sammelanlegen nur mit Verbindung; Recht `import.edit`/
`export.edit` wie die Route), `TestAssetsRibbonStd`, `TestSyncLinksAbsolute` bleibt grün
(Verweise absolut).

## Paket 0.82.149 – Rest und Abschluss

### T11 Wissen, Planung, Beschaffung, Einkäufe, Partner, Verwaltungsrest

Dateien: `procurement_ribbon.go` u. a., Partner: Vormerken `business_partner`; Planung: Kalender, Schichtplan,
Anwesenheit mit „Neuer Termin“/„Neue Schicht“ (zuerst belegen), Gruppen „Heute“/„Tag/Woche/Monat“ bleiben.
Tests: `TestEveryBandPageHasStd` (die Ausnahmeliste aus T1 ist leer), `TestProcurementRibbonStd`,
`TestPlanungRibbonStd`.

### T12 Schlussprüfung und Browser

- `go vet ./...`, `go test ./internal/web -count=1` (Labor-Datenbank), alle Wächter aus Entwurf 5.5.
- Browserprüfung lokal gerendert (Edge) und, nach dem Merge, am Testverbund (Prüfkonto, wie in
  AGENTS.md): alle 9 Bereiche, je eine Seite jeder Vorlage, Fiori/Fluent, hell/dunkel, 320/390/768/1024/
  1366 px, 120–160 %. Zu prüfen: Gruppe im Band bis 1180 px weg, Leiste da, keine doppelten Tasten
  (Tab-Folge), Uhr und Benutzerknopf ganz sichtbar, Neu-anlegen- und Fertigstellen-Assistent öffnen
  (`TestFrameHasWizards`), Kopieren -> Einfügen (Kopieren-Formular mit Ziel), Ausschneiden -> Einfügen
  (Nachfrage, Rückgängig), Vormerken mit Grund, Sammelanlegen mit markiertem Knoten, graue Tasten mit Grund
  per Tab erreichbar.
- Prüfung vor Merge nach AGENTS.md („Prüfung vor jedem Merge“): `git fetch origin main`, mergen, Dopplungen
  (Routen, Aktionsnamen, Vorlagen) prüfen, `VERSION`/`CHANGELOG.md` über `main`.
- Zurückgestellt notieren: Tastenkürzel (Strg+C/X/V), „Als Vorlage kopieren“ für Vorgänge, Vormerkung für
  weitere Arten.
