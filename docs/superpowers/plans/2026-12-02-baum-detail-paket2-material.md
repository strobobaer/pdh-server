# Baum und Detail – Paket 2: Material (0.82.100) – Bauplan

Entwurf: `docs/superpowers/specs/2026-12-02-baum-detail-paket2-material-design.md` (Abschnitte 1–3 und 6, Entscheidungen 1, 2 und 4 aus Abschnitt 7). Bestandsaufnahme: `docs/superpowers/notes/2026-12-02-material-bestandsaufnahme.md`. Vorbild: `docs/superpowers/plans/2026-12-01-baum-detail-paket1.md`.

**Branch** `feature/baum-detail-material`, abgezweigt vom Stand mit 0.82.99. Heute liegt 0.82.99 nur auf `feature/kurzdetail` (`git show origin/main:VERSION` = 0.82.98). Deshalb zuerst 0.82.99 nach `main` mergen und dann von `main` abzweigen. Geht das nicht, von `feature/kurzdetail` abzweigen. **Version 0.82.100** (Vorgabe des Anwenders).

**Migration 241**: auf `origin/main` frei (letzte ist `240_material_terminal.up.sql`). Vor dem Merge noch einmal prüfen. **Kein neues Recht.**

Umbuchen und Inventur als eigene Seiten kommen mit 0.82.101 und sind nicht Teil dieses Plans. Wie ihre Tasten in 0.82.100 aussehen, steht im nächsten Abschnitt.

## Ziel

Im **neuen Rahmen** sind vier Seiten des Materialbereichs gleich aufgebaut wie die Vorgänge:

- **Ersatzteile** `/inventory`
- **Ersatzteil** `/inventory/{id}`
- **Lager** `/storage` und `/storage/{id}`
- **Lagerbewegungen** `/inventory/movements`

So sehen sie aus:

- **Links** steht der Lagerortbaum (Lagerort › Regal › Fach › Platz).
  - Blätter sind die Ersatzteile mit Bestand an diesem Ort. Ein Teil an zwei Orten steht an beiden.
  - Unten steht „Ohne Lagerort“.
  - Auf der Seite Lager zeigt der Baum nur die Orte, ohne Blätter, und lässt sich per Ziehen ordnen.
- **Mitte**:
  - Ersatzteile: die Liste des gewählten Knotens samt Unterknoten. Ein Klick auf eine Zeile klappt die **Kurzansicht** auf (wie 0.82.99), ein Doppelklick oder „Öffnen“ zeigt die Ersatzteil-Seite.
  - Ersatzteil: die Detailseite.
  - Lager: Übersicht bzw. Lagerort-Detail.
  - Lagerbewegungen: die Bewegungen des gewählten Orts samt Unterorten.
- **Menüband „Lager“** mit den Gruppen *Neu*, *Buchen*, *Ersatzteil*, *Reiter*, *Lagerort*, *Ansichten*, *Liste*. Jede Taste ist da; was nicht geht, ist grau und nennt den Grund.
- Keine doppelte `<h1>`. Die Reiter stehen im Band und in der Auswahl „Reiter ▾“.

Dazu bekommen **Lagerorte eine Abteilung**, die nach unten vererbt wird:

- Die Abteilungen eines Teils sind die Abteilungen der Orte, an denen es Bestand oder eine Reservierung hat, dazu die Abteilung seiner Anlage.
- Sicht und Rechte filtern danach überall.
- Gleich nach dem Update hat kein Ort eine Abteilung. Dann ist alles wie heute; niemand wird ausgesperrt.

Der **klassische Rahmen** sieht aus wie bisher. Die Rechte- und Sichtregeln gelten aber in beiden Rahmen, weil es um Datenschutz geht und nicht um Gestaltung. Die einzige bewusste Ausnahme beim Aussehen ist das Feld „Abteilung“ im Lagerort-Formular (Offene Frage 1).

### Entscheidung: Tasten „Umbuchen“ und „Inventur“ in 0.82.100

- **Umbuchen**: grau mit dem Grund „Kommt mit Version 0.82.101.“
  - Es gibt heute keine Oberfläche dafür. „Material buchen“ kennt keine Art „Umlagerung“; die Entnahme verlangt einen Bezug (`bookArts`, material_book.go:45–51).
  - Die Schnittstelle bucht `transfer` nur mit `inventory.correct` (material_book.go:781–782). Der Entwurf verlangt dagegen `inventory.book` in beiden Orten.
  - Ein Notbehelf über „Material buchen“ wäre also eine dritte, abweichende Regel und würde mit 0.82.101 wieder entfernt.
  - Die graue Taste hält das Band zwischen beiden Versionen gleich, so wie Paket 1 Tasten ohne Weg mit Grund zeigt.
- **Inventur**: öffnet das **vorhandene Inventur-Fenster** (`inventory.gohtml:99–291`).
  - Auf Ersatzteile über die neue Aktion `stocktake`, auf den anderen Lager-Seiten als Link `/inventory#inventur`.
  - Grund: Die Funktion gibt es schon. Grau wäre ein Rückschritt gegenüber dem heutigen Knopf.
  - Bestandslücke, die dabei geschlossen wird: Der Knopf prüft heute kein Recht (inventory.gohtml:10), und die Inventur-Schnittstelle prüft keine Abteilung (stocktake.go:442–502).
  - Neu: Die Taste verlangt `inventory.book` wie die Sperre in perm_gate.go:321. Die Schnittstelle prüft über einen Haken die Abteilung jedes betroffenen Orts (Aufgabe B3).
  - 0.82.101 ersetzt das Fenster durch die eigene Seite; der Schlüssel der Taste bleibt.

---

## Architektur (geprüft am Code)

### 1. Baustein trennen: gemeinsamer Baum, zwei Anbieter

Heute ist der Baustein an die Vorgänge gebunden:

- `frame.gohtml` prüft `.Work .Work.Tree` und setzt `data-wt-kind="{{.Work.Kind.Key}}"` (frame.gohtml:11, :35, :61).
- `pageActions` springt bei `b.Work != nil` in `workPageActs` (page_actions.go:19–21).
- `ribbonFor` nimmt für den Ersatz-Reiter `b.Work.Kind.Plural` (ribbon.go:151–152).
- `buildWorkTree` erwartet `[]workCard` und `[]InfraNodeView` (work_tree.go:118–128, :170).

**Plan:**

- Neue Datei `internal/web/tree_frame.go` mit neutralen Typen:
  - `treeNode`, `treeLeaf` und `treeView`.
  - Die alten Namen bleiben als **Typ-Aliase** (`type workTreeNode = treeNode` usw.). Alle Tests von Paket 1 übersetzen damit unverändert.
  - Neue Felder, nur genutzt, wenn gesetzt:
    - `treeLeaf.Note` (zweite Angabe, z. B. „A-1002 · 3 Stk“).
    - `treeNode.ParentID` und `treeNode.Movable` (Markup zum Ziehen).
    - `treeView.Hidden []treeParam` (versteckte Felder des Suchformulars).
    - `treeView.RootLabel`, `RootIcon`, `TreeLabel` (Beschriftungen, Vorgabe in der Vorlage wie bisher „Alle Anlagen“/„Vorgänge“).
    - `treeView.FilterNodes` (Filter auf Knotennamen statt Blätter).
    - `treeView.Multi` (`aria-multiselectable`, ein Teil an mehreren Orten).
    - `treeView.MoveURL` (`data-tree-move`).
    - `treeView.TopDrop` („ganz oben“ als Ziel).
- Der **Kern** heißt `assembleTree(in treeAssembleInput) (nodes []treeNode, none *treeNode, total int)`. Er übernimmt die Schritte aus `buildWorkTree` ab work_tree.go:248:
  - Summen von hinten, „keep“, Verschachteln, `compressWorkChains`, `finishWorkNodes`, Knoten „ohne …“.
  - Neu ist die **Zählung nach verschiedenen Blatt-Kennungen**: Ein Teil an zwei Orten zählt im gemeinsamen Elternknoten einmal. Für Vorgänge ändert sich nichts, ihre Kennungen sind eindeutig.
  - Neu sind auch die Schalter `KeepEmpty` (alle Knoten, Seite Lager), `Compress` (aus auf der Seite Lager) und `HideLeaves` (zählen, aber nicht zeigen).
- `buildWorkTree` bleibt mit gleicher Signatur und gleichem Ergebnis.
  - Es behält „Nur Anlagen“ (Anker), die Umwandlung der Karten in Blätter samt `sortByPriority`, `SelHint` und „fremde Anlage nie hinzufügen“.
  - Danach ruft es den Kern auf.
  - `compressWorkChains` und `finishWorkNodes` behalten ihre Namen.
- **Rahmen-Feld:** `BaseData.Work` bleibt für die Vorgänge. Dazu kommt `BaseData.Stock *stockFrame` für die Lager-Seiten.
  - Neue Methode `func (b BaseData) SideTree() *treeView` gibt `b.Work.Tree` zurück, sonst `b.Stock.Tree`, sonst nil.
  - Sie ist auf dem Wert definiert und wird deshalb auf alle Seiten-Daten übertragen, die `BaseData` einbetten (wie `Language()`, handler.go:142).
- `frame.gohtml`: die drei Stellen auf `{{with .SideTree}}` umstellen; `data-wt-kind="{{.Kind}}"`; Inhalt mit `{{template "content" $}}`.
  - `workTreeView.Kind` ist schon der Schlüssel der Art (work_frame.go:172).
  - Die Lager-Seiten setzen `Kind = "lager"`. Alle vier teilen sich den Zustand im Browser (`pdh_wt_lager_closed`); der Baum ist ja derselbe.
- `page_actions.go:19`: nach dem Haken für `b.Work` folgt `if b.Stock != nil { return stockPageActs(b) }`.
- `ribbon.go:151`: Ersatz-Reiter auch bei `b.Stock`, Beschriftung „Lager“.

### 2. Lager-Anbieter (neue Dateien)

- **`stock_tree.go`** (Daten und Baum):
  - `stockScope` = Abteilungen, in denen die Person **ein Lager-Recht** hat. Das ist die Vereinigung von `inventoryPagePerms` (parts.go:122) über `refPermScope` (stock_movements_list.go:480): `nil` = überall, `[]` = keine, sonst samt Unterabteilungen über `deptSubtree` (list_block.go:215).
  - `h.stockNodes(ctx)` lädt **eine** Abfrage über `storage_nodes` mit `storage_department`: ID, Eltern, Name, Typ, aktiv, eigene und wirksame Abteilung.
  - `visibleStockNodes` (rein) filtert die Orte nach `stockScope`. Ein sichtbarer Ort unter einem fremden Elternknoten hängt am nächsten sichtbaren Vorfahren; der Pfad nennt nur sichtbare Namen.
  - `h.stockTreeRows(ctx, sc, f)` holt in **einer** Abfrage Bestand mal sichtbare, gefilterte Teile, ohne Ortsfilter.
  - `buildStockTree(in stockTreeInput) treeView` (rein) baut den Baum über `assembleTree`.
- **`stock_frame.go`** (Anbindung und Rechte):
  - `h.attachStockTree(r, b, page, sel, lc)` als Gegenstück zu `attachWorkTree` (work_frame.go:79).
  - `buildStockActs(in)` (rein) und `h.stockActsFor(...)` (Datenbank).
  - Prüfungen `canSeePart`, `canSeeStorage`, `bookDeptsFor`, `storageDeptChangeOK`.
- **`stock_ribbon.go`**: `stockPageActs(b)`, `partDetailTabs`, `storageNodeTabs`.
- **`stock_brief.go`** und **`widgets/stock_brief.gohtml`**: Kurzansicht `GET /inventory/{id}/brief`.
  - Das Markup ist **dasselbe wie in 0.82.99**: `div.wa-brief[data-wa-brief-for]` und `template.wa-brief-ribbon`.
  - Damit klappt `pdh-tree.js` die Zeile auf und tauscht die Band-Gruppen **ohne Änderung** (pdh-tree.js:295–315, :347–390).
  - Getauscht werden die Gruppen „Ersatzteil“ und „Reiter“ (gleiche Beschriftung über `tr`).

### 3. Abteilung der Lagerorte (Migration 241)

- `storage_nodes.department_id UUID REFERENCES departments(id) ON DELETE SET NULL` mit Index.
- Sicht `storage_department(storage_node_id, department_id)`, rekursiv bis Tiefe 50, nach dem Muster von `infrastructure_department` (087_department_scope.up.sql).
- Sicht `spare_part_department(part_id, department_id)`, eine Vereinigung (UNION) aus:
  - der Anlage des Teils (`infrastructure_department` über `spare_parts.infrastructure_id`),
  - den Orten mit Bestand (`spare_part_stock.qty <> 0`, 027),
  - den Orten mit Reservierung (Sicht `spare_part_reservations` mit `storage_node_id`, 132_kanban_procurement.up.sql:133).
- `recordDepartments` (perm_gate.go:38) und `recordDepartmentsBatch` (:80) bekommen eigene Zweige:
  - `"storage"`: aus `storage_department`.
  - `"part"`: aus `spare_part_department`.
  - `"part"` fliegt aus `recordDeptSource` (:30), dort wurde nur die Anlage gelesen.
  - `refAlias("storage")` gibt es schon (:117).
- **Folge ohne weitere Änderung:** Die Sperren, die heute schon `"part"`/`"storage"` als Typ nennen, rechnen jetzt die Abteilung mit:
  - Löschvormerkungen über die Schnittstelle (:237–238),
  - Feldsätze eines Teils über die Schnittstelle (:319),
  - Lagerort über die Schnittstelle (:323),
  - Verschieben im Baum (:350),
  - Sperren/Deaktivieren/Löschvormerkung (`RecordStateWeb`, record_state.go:187),
  - endgültig löschen (`isAreaAdmin`, perm_gate.go:152).
- **Niemand wird ausgesperrt:**
  - Nach der Migration ist `storage_department` leer. Damit ist `spare_part_department` genau die heutige Anlagen-Regel, und `recordDepartments("storage")` ist leer.
  - `HasPermissionInDepartment` gibt bei leeren Abteilungen jedem recht, der das Recht irgendwo hat (rbac/scope.go:76–86).
  - Jede Umstellung von `hasPerm` auf `hasPermRec` wirkt also erst, wenn jemand einen Ort zuordnet.
- **`scopeTables` bekommt keinen Eintrag** (anders als in der Bestandsaufnahme angedacht).
  - `scopeCond` setzt `infrastructure_id` voraus (dept_scope.go:67–70), und `storage_nodes` hat keine.
  - Die Abteilungssperre der *Rolle* gilt für Vorgänge.
  - Das Lager nutzt wie Lagerbewegungen und Strg+K die Abteilungsebene der *Rechte* (`rbac.Scope`).

### 4. Seiten im neuen Rahmen

| Seite | Baum | Mitte | `View` am Handy |
|---|---|---|---|
| `/inventory` | Orte mit Teil-Blättern; Kopf: Auswahl nach Status (Alle, Unter Mindestbestand, Kritisch, Leer, Ohne Lieferant, Gesperrt, Deaktiviert) mit Anzahl; „Alle Lagerorte“; Knoten → `?lagerort=<id>`, „Ohne Lagerort“ → `?lagerort=ohne`; Blatt → `?lagerort=<Knoten>&open=<Teil>` (wie `workLeafURL`, work_frame.go:223) | Liste mit Kurzansicht; ohne `rec-head`, Suchfeld und Status-Auswahl (Suche und Status im Baum); Kennzahlen und Kategorie-Reiter bleiben | `tree`; mit `lagerort`/`open` → `list` |
| `/inventory/{id}` | derselbe Baum, alle Blätter des Teils markiert; ohne sichtbares Blatt `SelHint` | Detailseite: `<h2 class="wt-dtitle">`, Kopfknöpfe im Band | `detail` |
| `/storage` | nur Orte (`HideLeaves`, `KeepEmpty`, ohne Kürzen), Anzahl = Teile mit Bestand, **Ziehen im Baum** | Übersicht: Kennzahlen; Karten Neu/Sammelanlegen/Kopieren (über das Band bzw. `?neu=1`, `?bulk=1&open=`, `?kopieren=<id>`); ohne `<h1>` und ohne alten Knotenbaum | `tree`; mit Karte offen → `list` |
| `/storage/{id}` | wie `/storage`, Ort markiert | Lagerort-Detail; neuer Reiter **Bearbeiten** (nur Baum-Modus): Name, Art, Liegt in, Standort/Kapazität, Beschreibung, **Abteilung**, „Unterort anlegen“ | `detail` |
| `/inventory/movements` | derselbe Teile-Baum; Knoten → `?lagerort=`, Blatt → `?lagerort=&teil=` (vorhandene Filter, stock_movements_list.go:122, :231) | Liste ohne `<h1>`-Kopf und ohne Lagerort-Auswahl (versteckt mitgegeben) | `tree`; mit Filter → `list` |
| `/inventory/book` | – (Aktion-Seite, kein Baum) | wie heute; nur die eigene `<h1>` im neuen Rahmen weg (Kleinbefund aus 0.82.97) | – |

Wie das Ziehen im Baum funktioniert:

- Die Seite `/storage` markiert ihren Baum für `pdh-tree-drag.js`:
  - `aside.wt-tree[data-tree-move="/storage/"]`,
  - je Knoten `li[data-tree-node][data-tree-parent][data-tree-name]`,
  - Zeile `.wt-row[data-tree-row]`, Griff `button.tree-grip[data-tree-grip]`,
  - `[data-tree-top]` nur mit `inventory.edit` überall.
- Das Skript lädt in beiden Rahmen (frame_shared.gohtml:366). Der Griff erscheint über pdh.css:817.
- Der alte Knotenbaum mit `data-tree-move` (storage.gohtml:105) bleibt im klassischen Rahmen.
- Rand-Blättern: Das Skript blättert heute nur das Fenster (pdh-tree-drag.js:191). Neu blättert es den nächsten scrollenden Vorfahren der Wurzel (`.wt-tree`), sonst wie bisher das Fenster.

### 5. Leistung

Ersatzteile-Liste mit bis zu 2000 Teilen: höchstens **5 Abfragen** statt einer Unterabfrage je Zeile.

1. **Orte**: `stockNodes`.
2. **Baum-Zeilen**: Teile × Bestand in einer Abfrage, gefiltert nach Abteilung, Kategorie, Suche und Schlagwort, aber nicht nach Status und Ort.
   - Status, Anzahl je Status und Leaf-Limit rechnet Go.
3. **Liste**: die heutige Abfrage (parts.go:220–235).
   - Dazu Abteilungs- und Ortsbedingung.
   - Die Unterabfragen je Zeile (`Locations`, `Reserved`, parts.go:225–227) werden zu vorab summierten CTEs `stock_agg` und `res_agg`.
4. **Kennzahlen** (parts.go:155–162) mit derselben Bedingung.
5. **Kategorie-Reiter** (parts.go:165–167) mit derselben Bedingung.

Die Abteilungsbedingung (`stockPartVisibleSQL(alias, p)`):

- Sie steht als `WITH pdept AS MATERIALIZED (SELECT part_id, department_id FROM spare_part_department)` am Anfang der Abfrage.
- Bedingung: `$p IS NULL OR NOT EXISTS(pdept des Teils) OR EXISTS(pdept des Teils mit department_id = ANY($p))`.
- So werden die rekursiven Sichten einmal je Abfrage gerechnet, nicht je Zeile.

Weitere Regeln:

- **Ortsfilter**: Unterbaum in Go aus den geladenen Orten (`storageSubtree`), dann `= ANY($n::uuid[])`.
- **Detailseiten** laden zusätzlich nur die Abfragen 1 und 2 (wie Paket 1, „Tempo“).
- **Blätter je Knoten**: höchstens `workTreeLeafLimit` = 50 (work_tree.go:13), darunter „weitere N in der Liste“.

### 6. Rechte – wo heute `hasPerm` steht und was 0.82.100 daraus macht

Spalte „Aussperren?“: Ändert sich am Tag des Updates (alle Orte ohne Abteilung) etwas für jemanden mit Recht?

| Stelle | heute | 0.82.100 | Aussperren? |
|---|---|---|---|
| `Inventory` parts.go:142 | `requireInventoryView` (Recht irgendwo), Liste/Kennzahlen/Reiter ungefiltert | zusätzlich `stockPartVisibleSQL` in Liste, Kennzahlen, Reiter, Kontextleiste | nein (= Anlagen-Regel wie Strg+K) |
| `PartDetailPage` parts.go:396 | `requireInventoryView` | + `canSeePart` (sonst Weiterleitung „nicht gefunden“ wie heute :404); `CanEdit` = `hasPermRec(edit, part, id)`; `CanBook` = book/correct am Teil + `systemBookOK`; Bestand an fremden Orten: Menge mit „Lagerort einer anderen Abteilung“, ohne Pfad | nein |
| `PartMasterSaveWeb` parts.go:565 | `canEditParts` = `hasPerm` | `hasPermRec(edit, part, id)`; neue Anlage nur, wenn `inventory.edit` in deren Abteilung (sonst schiebt man das Teil in eine fremde Abteilung) | nein |
| part_documents.go:195/331/444, part_images.go:196/248 | `canEditParts` | mit `{id}`: `hasPermRec(edit, part, id)`; Bildsuche ohne Teil unverändert | nein |
| `StoragePage` handler.go:3370 | `requireInventoryView`, ganzer Baum | Baum nach `stockScope`; `CanEdit` bleibt „irgendwo“, die Tasten je Ort rechnen `stockActs` | nein |
| `StorageDetailPage` storage_detail.go:45 | `hasPerm(view) ∨ hasPerm(edit)` | + `canSeeStorage(id)` (Lager-Recht in der Abteilung des Orts), sonst 404; Unterorte gefiltert | nein |
| `StorageEditWeb` storage_edit.go:24 | `canEditStorage` | `hasPermRec(edit, storage, id)` + `storageDeptChangeOK` (Liegt in, Abteilung) | nein |
| `StorageDeleteWeb` storage_edit.go:87 | `canEditStorage` | `hasPermRec(edit, storage, id)` | nein |
| `storageMove` tree_move.go:166 | `canEditStorage` (+ Sperre mit Typ storage) | + Ziel über `storageDeptChangeOK` | nein |
| `StorageBulkWeb`/`StorageCopyWeb` storage_bulk.go:84/:137 | `canEditStorage` | `hasPermRec(edit, storage, Ziel bzw. Quelle)` + Ziel über `storageDeptChangeOK` | nein |
| `StorageAddChild`/`StorageCreateRoot` handler.go:3410/:3397 | nur Sperre `inventory.create` irgendwo | Unterort: `hasPermRec(create, storage, parent)`; oberster Ort: Feld Abteilung (`mayAssignStorageDept`); ohne Abteilung nur mit `inventory.create` überall, für die anderen ist die eigene Abteilung vorgewählt | nein (eigene Abteilung wählbar) |
| `MaterialBookWeb` material_book.go:677 | `hasPermRec(perm, part, pid)` | `hasPermIn(perm, bookDeptsFor(pid, loc))`: Abteilung **des Orts**; Ort ohne Abteilung → Abteilung der **Anlage** des Teils (Regel von heute, nicht die neue Vereinigung) | nein |
| `MaterialBookPage` material_book.go:238 | alle Orte | nur Orte, an denen gebucht werden darf (`bookScope`, :299) | nein |
| `bookFindParts`/`bookPartVisible` material_book.go:292–343 | nur Anlage | Vereinigung über `pdept`; `Locs` nur buchbare Orte | nein |
| `InventoryBookAllowed` material_book.go:789 | `hasPermRec(perm, part)` | wie `MaterialBookWeb` (Ort) | nein |
| Inventur-Schnittstelle stocktake.go:442–502 | nur Sperre `inventory.book` irgendwo | neuer Haken `StocktakeAllowed(r, nodeIDs)` in `inventory.Handler` (wie `BookAllowed`, main.go:325): `inventory.book` in der Abteilung jedes Orts der Sitzung | nein |
| `paletteParts` palette.go:217 | `inventory.view` + Abteilung der Anlage | `stockScope` (ein Lager-Recht) + Vereinigung; Hinweis nur mit sichtbarem Ort | nein (eher mehr Treffer) |
| `PartLabelsPage` labels.go:161 | `hasPerm(view ∨ edit)` | Teile nach `canSeePart`, Orte nach `stockScope`; Ortsbaum im Formular gefiltert | nein |
| `InventoryMovementsPage` stock_movements_list.go:374 | `inventory.view`, Abteilung der Anlage (:209–214) | sichtbar, wenn die Anlagen-Regel passt **oder** die Abteilung des Orts in `deps` liegt; Bewegungen ohne Anlage an Orten ohne Abteilung wie heute nur mit Recht überall | nein (nur mehr) |
| Historie `part` record_links.go:128 | `historyLogin` (jeder Angemeldete!) | `canSeePart` | nur Personen ohne Lager-Recht (Lücke im Bestand) |
| Historie `storage` record_links.go:146 | `hasPerm(view ∨ edit)` | `canSeeStorage` | nein |
| `canViewRecord` record_links.go:549 (Feldsätze, Verknüpfungen) | Modulrecht | `part`/`storage` → `canSeePart`/`canSeeStorage` | nein |
| `InventoryScanApplyWeb` part_scan_web.go:376 | `canEditParts` | + je Position `hasPermRec(edit, storage, Ort)` (**Annahme:** Positionen tragen den Ort) | nein |
| Startseiten-Widgets `stat_stock`/`list_stock` dashboard_widgets.go:67/:78 | `inventory.view`, alle Teile | `stockPartVisibleSQL` (Kennzahlen zeigen nie mehr als die Liste) | nein |
| `RecordStateWeb`, Sperren aus perm_gate.go, `isAreaAdmin` | `hasPermRec` | unverändert, wirken über die neuen Abteilungen | nein |

**Nicht in 0.82.100**, als Befund in AGENTS.md:

- Lesewege der Schnittstelle `GET /api/v1/inventory…` und `/api/v1/storage…` (inventory.go:688–712; Sperre nur für Schreibwege, perm_gate.go:371) filtern weder nach Recht noch nach Abteilung.
- Kanban (kanban.go:446, :565), Beschaffung (procurement.go:153), Bestellvorschlag (purchase_report.go:590, alle Teile), Copilot-Daten (copilot_data.go:346 ff.) und Etiketten-Designer (label_designer.go:412) nutzen `hasPerm`.

`storageDeptChangeOK(all bool, canIn func(string) bool, oldEff, newOwn, newEff string) (ok bool, why string)` ist rein und testbar:

1. Eine eigene Abteilung lässt sich nur setzen, wenn man `inventory.edit` in ihr hat (Muster von `mayGrantIn`, rbac_guard.go:39).
2. Wird die wirksame Abteilung leer, war vorher aber eine gesetzt, braucht es das Recht **überall**. Sonst ließe sich ein Ort aus der eigenen Abteilung heraus für alle öffnen; ebenso verlangt `infraMove` das Recht überall für die oberste Ebene (tree_move.go:90–94).
3. Eine neue wirksame Abteilung (auch geerbt von einem neuen Elternknoten) verlangt `inventory.edit` dort.

Damit wird niemand ausgesperrt: Ohne Abteilungen ist `oldEff = newEff = ""`, also ok.

---

## Befunde und Risiken

- **Ansichtslücke** ist mit 0.82.99 geschlossen (`requireInventoryView`, parts.go:134; `TestInventoryPagesRequireView`, work_brief_test.go:178). Paket 2 baut darauf auf.
- **Historie eines Ersatzteils** sieht heute jeder Angemeldete (`historyLogin`, record_links.go:128). Mit `canSeePart` schließen; Eintrag unter „Sicherheit“.
- **Inventur** ohne Rechte- und Abteilungsprüfung (inventory.gohtml:10, stocktake.go:442–502). Siehe Entscheidung oben.
- **Lieferschein buchen** bucht Zugänge mit `inventory.edit` statt `inventory.book` (part_scan_web.go:376). 0.82.100 ergänzt nur die Abteilung des Orts; die Wahl des Rechts bleibt Bestand (Befund).
- **„Neues Teil“** zeigt der klassische Rahmen mit `inventory.edit` (inventory.gohtml:15). Anlegen verlangt aber `inventory.create` (perm_gate.go:317). Die Band-Taste prüft `inventory.create`. Das Formular steht im Baum-Modus mit `CanCreate`, klassisch unverändert.
- **Ein Teil an mehreren Orten:**
  - Mehrere Blätter mit derselben `data-wt-leaf`.
  - `markLeaf` (pdh-tree.js:316) markiert alle, gewollt; der Lager-Baum setzt deshalb `aria-multiselectable="true"`.
  - `selected()` (pdh-tree.js:77) öffnet nur den Pfad des ersten Blatts; die anderen Pfade sind ohnehin offen, außer man hat sie zugeklappt.
- **Teil sichtbar, aber alle Orte fremd** (z. B. nur über die Anlage sichtbar): kein Blatt im Baum. Das Teil erscheint unter „Alle Lagerorte“ in der Liste. Seite und Kurzansicht nennen „Lagerort einer anderen Abteilung“ mit Menge, ohne Pfad (Offene Frage 2).
- **Lagerwert** in den Kennzahlen rechnet mit dem Gesamtbestand des Teils (`stock_qty`), auch an fremden Orten. So bleibt die Summe gleich der Teileseite; im Handbuch nennen.
- **Bewegungen**: Der Pfad eines fremden Orts erscheint in einer Bewegung, die man über die Anlage sieht. Vorgabe: Pfad zeigen, die Buchung ist ja sichtbar (Offene Frage 4).
- **Löschen eines Orts** ist grau, wenn die Anzahl am Knoten > 0 ist (Teile mit Bestand im Teilbaum). Der Server prüft weiter selbst (`DeleteNode`, storage_edit.go:94). **Annahme:** Reservierungen ohne Bestand blockieren das Löschen nicht (structure.go:113 nicht im Einzelnen gelesen).
- **`rec-post`** fragt fest „Vorgang endgültig löschen?“ (pdh-frame.js:206). Für „Lagerort löschen“ kommt ein neues Feld `ribbonItem.Confirm` dazu (Attribut `data-ribbon-confirm`); `run` reicht das Element an die Aktion weiter. Ohne `Confirm` bleibt der alte Text, für Paket 1 ändert sich nichts.
- **Suche im Baum** filtert heute nur Blätter (pdh-tree.js:168–194). Auf `/storage` (ohne Blätter) würde das alle Knoten ausblenden. Neu: `data-wt-filter="nodes"` filtert nach dem Knotennamen samt Vorfahren, und Enter schickt nicht ab.
- **Sperren/Ausblenden** steht im Datensatz-Kopf, der per htmx nachlädt (record_meta.gohtml:7–9).
  - Die Taste nutzt `rec-focus state`.
  - Die Markierung `data-rec-field="state"` steht **nur** in `inventory_detail.gohtml` im Baum-Modus als Hülle um den Slot. Der Slot selbst bleibt unverändert, sonst ändern sich die Goldens von Paket 1.
  - In der Liste führt die Taste zur Detailseite.
- **Bestellvorschlag je Teil** gibt es nicht. `/directory/purchase-report` hat keinen Teilfilter und verlangt `directory.view` (purchase_report.go:590).
  - Die Gruppe *Ersatzteil* bekommt deshalb **„Einkauf“** (Reiter Lieferanten & Einkauf).
  - „Bestellvorschlag“ steht unter *Ansichten*.
  - Das ist eine Abweichung vom Entwurf, Abschnitt 2.
- **Sammelanlegen und Kopieren** stehen nicht im Entwurf. Im Baum-Modus verschwinden aber die Knöpfe je Knoten (storage.gohtml:140–151). Damit nichts verloren geht: *Neu* bekommt „Sammelanlegen“, *Lagerort* bekommt „Kopieren“.
- **Material buchen** hat im neuen Rahmen eine zweite `<h1>` (Kleinbefund aus 0.82.97). Nur im neuen Rahmen weglassen.
- **Tests ohne Rechtedienst:** `hasPermIn`/`permLabel` greifen ohne Prüfung auf `h.rbac` zu (rbac_guard.go:53–58). `buildStockActs` bekommt deshalb `can`/`anywhere` über `workPermFuncs` (work_frame.go:262), Bezeichnungen über `workPermLabels`.
- **Texte im Band** mit `tr(b.Lang, "…")` schreiben, damit `TestI18nCatalogsComplete` sie erfasst (Lehre aus Paket 1).
- **Eingebettet** (`?embed=1`): kein Baum, wie Paket 1.
- **Terminal:** `canBookParts`/`canCorrectParts` (part_booking.go:35–40) und `systemBookOK` gelten weiter für Taste und Kurzansicht.

---

## Aufgaben

Abhängigkeiten und Parallelität:

```
B1 ─┬──────────────> B4 ─┐
    ├─> B5 ──────────────┼─> B7 ─> B8 ─┬─> B9 ─┐
    └─> B6 ──────────────┤             └─> B10 ┴─> B11
B2 ─┬─> B3 ──────────────┘
    └──────────────> B4
```

- B1 und B2 laufen **parallel** (getrennte Dateien).
- Danach laufen B3, B4, B5 und B6 **parallel**. Ihre Dateilisten sind disjunkt:
  - B3: Handler-Dateien der Rechte.
  - B4: nur neue Dateien.
  - B5: Band und Rahmen-Skript.
  - B6: Vorlagen, CSS und Baum-Skripte.
  - B4 braucht B1 und B2.
- B7 bindet alles an die Seiten an (braucht B3, B4, B5).
- B8 führt zusammen. B9 und B10 laufen parallel.
- Was mehrere Aufgaben brauchen (Typen, Datenfelder), steht in B1.

---

### B1 – Grundlage: gemeinsamer Baum, Rahmen-Feld, Datenfelder, Wächter

**Dateien:**

- neu `internal/web/tree_frame.go`, neu `internal/web/tree_frame_test.go`
- `internal/web/work_tree.go` (Typ-Aliase, Kern-Aufruf)
- `internal/web/handler.go` (nur Feld `BaseData.Stock` und Methode `SideTree`)
- `web/templates/frame.gohtml`
- `web/templates/widgets/work_tree.gohtml`
- neu `internal/web/stock_types.go` (nur Typen)
- `internal/web/parts.go`, `storage_detail.go`, `handler.go` (`StoragePageData`): nur neue Felder
- neu `internal/web/stock_classic_test.go`, neu `internal/web/testdata/classic_stock_*.golden`

**Zuerst, vor jeder Vorlagen-Änderung:** `TestClassicStockContentUnchanged`.

- Je Vorlage `inventory`, `inventory_detail`, `storage`, `storage_detail`, `inventory_movements`: die Vorlage `content` mit festen Daten ausführen (`NewFrame=false`, `Stock=nil`).
- Goldens mit `PDH_GOLDEN_UPDATE=1` schreiben.
- Normalisieren wie bei `TestClassicWorkContentUnchanged` (Paket 1, A1): `/vendor/<Version>/` und CRLF.

**`tree_frame.go`:**

- Typen `treeLeaf`, `treeNode`, `treeView` mit den Feldern aus Architektur 1, dazu `treeParam{Name, Value string}` und `treeFlat{ID, ParentID, Name, Path, Sub, Icon string}`.
- `treeAssembleInput{Nodes []treeFlat; Leaves map[string][]treeLeaf; None []treeLeaf; NoneID, NoneName, NoneIcon string; Keep, Mark map[string]bool; SelLeaf string; KeepEmpty, Compress, HideLeaves, Movable bool; LeafLimit int; NodeURL func(string) string}`.
  - `Nodes` kommen in Baumreihenfolge, die Eltern schon umgehängt.
  - `Leaves` kommen schon sortiert.
- `func assembleTree(in treeAssembleInput) (nodes []treeNode, none *treeNode, total int)`:
  - Ein Elternknoten muss in der Liste vorher stehen (Zyklus-Schutz wie work_tree.go:217).
  - Zählung über verschiedene Blatt-Kennungen im Teilbaum. `total` = verschiedene Kennungen über alles, `None` eingeschlossen.
  - Ein Blatt über der Grenze bleibt, wenn es `SelLeaf` ist.
  - `Active` an allen Blättern mit `SelLeaf` und an Knoten in `Mark`.
  - `Compress` ruft `compressWorkChains`, danach immer `finishWorkNodes`.
  - `HideLeaves` zählt, liefert aber keine `Leaves` und kein `More`.
  - `Movable` setzt `node.Movable` und `node.ParentID` (echte Eltern, nur ohne Kürzen sinnvoll).

**`work_tree.go`:**

- `type workTreeLeaf = treeLeaf`, `type workTreeNode = treeNode`, `type workTreeView = treeView`.
- `buildWorkTree` rechnet Anker und Eltern wie bisher (:186–220) und baut `treeFlat` und `Leaves` (mit `sortByPriority`, gleiche Felder wie `mkLeaves`, :279–297).
- Dann `assembleTree` mit `Compress=true`, `Keep={selAnchor}`, `Mark={infraAnchor, selAnchor falls markSel}`, `SelLeaf=Sel.ID`.
- Danach `NoInfra`, `SelHint` und `Total` wie bisher. `Total` bleibt `len(in.Cards)`; bei eindeutigen Kennungen ist das gleich.

**`handler.go`:**

- `Stock *stockFrame` mit Kommentar „nur im neuen Rahmen, stock_frame.go“.
- `func (b BaseData) SideTree() *treeView`.

**`stock_types.go`:**

- `stockSel{PartID, NodeID, OpenID string}`.
- `stockActs` mit `workAct`-Feldern: `NewPart, NewNode, Bulk, Book, Transfer, Stocktake, Labels, PartOpen, PartEdit, PartBook, PartBuy, PartState, NodeOpen, NodeEdit, NodeAdd, NodeMove, NodeCopy, NodeLabels, NodeDelete, ViewMoves, ViewOrder`.
- `stockFrame{Page string; Tree *treeView; Sel stockSel; NodeName string; NodeStock int; Acts stockActs; Tabs []workTab; ListQuery url.Values}`.
  - `Page` ist einer von `parts|part|storage|storage-node|moves`.
- `partDetailTabs` und `storageNodeTabs` (in B1, weil B5 und B7 sie brauchen):
  - Teil: `overview, master*, fields, stock, purchasing, kanban*, usage, docs, history` (* nur mit Recht, wie inventory_detail.gohtml:42/:46).
  - Ort: `overview, stock, moves, fields, docs, links, history` + `edit` (nur Baum-Modus).

**Datenfelder:**

- `InventoryListData`: `CanCreate bool`, `Lagerort string`.
- `StoragePageData`: `NewOpen bool`, `CopyNode *StorageNodeView`, `DeptOptions []deptOption`.
- `StorageDetailData`: `CanEdit, CanCreate bool`, `DeptOwn, DeptEff, DeptName string`, `DeptOptions []deptOption`, `ParentOptions []storageTarget`.
- `deptOption{ID, Name string}`.

**`frame.gohtml`:** drei Stellen auf `{{with .SideTree}}…{{end}}` (Inhalt über `$`).

**`widgets/work_tree.gohtml`:**

- Suchformular: `{{if .Hidden}}{{range .Hidden}}<input type="hidden" …>{{end}}{{else}}` die heutigen drei Felder `{{end}}`.
- `data-wt-filter="{{if .FilterNodes}}nodes{{end}}"`.
- Wurzel: `{{or .RootLabel (t "Alle Anlagen")}}` und `aria-label` `{{or .TreeLabel (t "Vorgänge")}}`, dazu `{{if .Multi}} aria-multiselectable="true"{{end}}`.
- Am `aside`: `{{with .MoveURL}} data-tree-move="{{.}}"{{end}}` und `{{if .TopDrop}}<div class="tree-top" data-tree-top>…{{end}}`.
- Knoten mit `Movable`: `data-tree-node`, `data-tree-parent`, `data-tree-name` am `li`, `data-tree-row` an `.wt-row`, Griff `button.tree-grip[data-tree-grip]` vor dem Symbol.
- Blatt: `{{with .Note}}<small class="wt-note">{{.}}</small>{{end}}`.

**Tests (`tree_frame_test.go`, ohne DB):**

- `TestTreeAssembleDistinctCount` – Teil an zwei Fächern desselben Regals: Regal 1, Lagerort 1, `total` 1.
- `TestTreeAssembleKeepEmpty`
- `TestTreeAssembleNoCompress`
- `TestTreeAssembleHideLeavesCounts`
- `TestTreeAssembleLeafLimitKeepsSel`
- `TestTreeAssembleMarksAllLeavesOfSel`
- `TestTreeAssembleMovableParent` – `ParentID` ist der echte Elternknoten.
- `TestTreeAssembleCycleSafe`
- `TestSideTreePrefersWork`
- `TestFrameRendersStockTree` – `data-wt-kind="lager"`, `worktree.css`, `pdh-tree.js`.
- `TestWorkTreeTemplateDefaults` – ohne `Hidden`/`RootLabel` dieselbe Ausgabe wie vorher: `tab=items`, `chip`, `infra`, „Alle Anlagen“.
- `TestWorkTreeMovableMarkup` – nur mit `Movable` gibt es `data-tree-*`.

**Weiter grün:** alle 17 Tests in work_tree_test.go, work_tree_render_test.go (`TestFrameRendersWorkTree`, `TestFrameNoTreeWithoutWork` …), `TestClassicWorkContentUnchanged`.

---

### B2 – Migration 241 und Abteilungs-Kern

**Dateien:**

- neu `migrations/241_storage_department.up.sql`, `migrations/checksums.txt`
- `internal/web/perm_gate.go` (`recordDeptSource`, `recordDepartments`, `recordDepartmentsBatch`)
- neu `internal/web/stock_scope.go`, neu `internal/web/stock_scope_test.go`, neu `internal/web/stock_scope_integration_test.go`
- `internal/core/storage/structure.go` (`StructureInput.DepartmentID *string`, in derselben Transaktion schreiben; **Annahme:** `ChangeStructure` arbeitet in einer Transaktion, structure.go:58)

**Migration** wie Architektur 3: Spalte, Index, zwei Sichten, keine Datenänderung. Danach `PDH_MIGRATIONS_APPEND=1 go test ./pkg/database -run TestMigrationsFrozen`.

**`stock_scope.go`:**

- `type stockScope struct{ All bool; Depts []string }` (`Depts` samt Unterabteilungen).
- `h.stockScopeFor(r, perms ...string) (stockScope, error)`, Vorgabe `inventoryPagePerms`, über `refPermScope` und `deptSubtree`. Ohne Rechtedienst: keine Sicht (fail-closed).
- `stockPartDeptCTE` (Text) und `stockPartVisibleSQL(alias string, p int) string`.
- `stockNodeVisibleSQL(alias string, p int) string` über `storage_department`.
- `func (s stockScope) seesDepts(effDepts []string, inAny func(string, []string) bool) bool` (rein).
- `h.canSeePart(r, id)` und `h.canSeeStorage(r, id)`: Abteilungen über `recordDepartments`, Prüfung mit `hasPermIn` je Lager-Recht.
  - **Fehler beim Laden heißen „nicht sichtbar“** wie `viewDepartments` (view_rights.go:115). Dazu eine eigene Variante mit Fehler `recordDepartmentsErr`; das offene Verhalten von `recordDepartments` ist bekannter Bestand (AGENTS.md).
- `h.bookDeptsFor(ctx, pid, loc) ([]string, error)`.
- `h.mayAssignStorageDept(r, dept) bool` (Muster `mayGrantIn` mit `inventory.edit`).
- `storageDeptChangeOK(...)` (rein, Architektur 6).

**Tests:**

- Ohne DB:
  - `TestStorageDeptChangeOK` (Tabelle: keine Abteilungen → ok; eigene setzen nur mit Recht; leer werden nur mit Recht überall; in fremde Abteilung schieben → Grund).
  - `TestStockPartVisibleSQLPlaceholders`
  - `TestStockScopeNoRBACSeesNothing`
- Integration (`-tags integration`):
  - `TestStorageDepartmentInherit` (erbt, eigene überschreibt, Ort ohne Abteilung fehlt in der Sicht).
  - `TestPartDepartmentsUnion` (Anlage + Ort mit Bestand + Ort mit Reservierung; `qty = 0` zählt nicht).
  - `TestRecordDepartmentsStorageAndPart` (Einzeln und Batch gleich).
  - `TestNoLockoutAfterMigration` (alle Orte ohne Abteilung: `spare_part_department` = Anlagen-Regel, `hasPermRec(edit, storage, x)` wie `hasPerm`).
- Weiter grün: `TestMigrationsFrozen`; die Tests zu `recordDeptSource` (energy_meters_test.go:129, esppdh_test.go:109, setup_pages_test.go:162) bleiben, `part` fragen sie nicht ab.

---

### B3 – Rechte in den Handlern (Tabelle Architektur 6)

**Abhängig von B2.**

**Dateien:**

- `internal/web/parts.go` (nur Rechte- und SQL-Bedingungen, nicht die Baum-Anbindung)
- `storage_detail.go`, `storage_edit.go`, `storage_bulk.go`, `tree_move.go`
- `handler.go` (`StoragePage`-Filter, `StorageCreateRoot`, `StorageAddChild`)
- `material_book.go`, `palette.go`, `labels.go`, `label_designer.go` (nur `storageTree`-Filter)
- `stock_movements_list.go`, `record_links.go`
- `part_documents.go`, `part_images.go`, `part_scan_web.go`, `dashboard_widgets.go`
- `internal/modules/inventory/inventory.go` und `stocktake.go` (Haken `StocktakeAllowed`), `cmd/server/main.go` (Haken setzen)
- neu `internal/web/stock_rights_test.go`, neu `internal/web/stock_rights_integration_test.go`

Je Zeile der Tabelle umsetzen. Einzelheiten:

- **`Inventory`**:
  - Abfragen umstellen auf `WITH pdept AS MATERIALIZED …, stock_agg AS (SELECT part_id, COUNT(*) FILTER (WHERE qty <> 0) n FROM spare_part_stock GROUP BY 1), res_agg AS (…)`.
  - Ortsbedingung bei `?lagerort=` (Unterbaum-IDs als Argument; `ohne` = kein Bestand an einem aktiven Ort). Der Unterbaum kommt in B7 aus den Orten; hier schon als Argument vorsehen: `inventoryWhere(f partFilter, sc stockScope, sub []string)`.
  - `CanCreate = hasPerm(inventory.create)`.
- **`MaterialBookWeb`**: `if !h.bookAllowedAt(r, perm, pid, loc)` mit Meldung „Position %d: Für diesen Lagerort fehlt das Recht zum Buchen.“
- **Inventur-Haken**: `inventory.Handler.StocktakeAllowed func(r *http.Request, nodeIDs []string) (int, string)`.
  - Aufruf in `CreateStocktake` mit `FromNodeID`/`ToNodeID` samt Unterorten (**Annahme:** die Sitzung umfasst den Bereich dazwischen) und in `SubmitStocktakeCounts`, `BookStocktake`, `CancelStocktake` mit den Orten der Sitzung (Orte der Zeilen).
  - Web-Seite: `h.InventoryStocktakeAllowed` = `inventory.book` in der Abteilung jedes Orts.
- **Lagerbewegungen**: in `movesBaseSQL` (stock_movements_list.go:155) `sm.storage_node_id` mitführen.
  - In `where` (:209–214) die Bedingung um `OR EXISTS (SELECT 1 FROM storage_department sd WHERE sd.storage_node_id = m.storage_node_id AND sd.department_id::text = ANY($deps))` erweitern.
- **Lagerort-Formular**: `StorageEditWeb` liest `department_id` (leer = keine eigene), prüft mit `storageDeptChangeOK` und schreibt über `StructureInput.DepartmentID`.
  - Historie: „Abteilung: – → Instandhaltung“.
  - `StorageCreateRoot` nimmt `department_id` an.

**Tests:**

- Ohne DB:
  - `TestStorageHandlersUseRec` – mit `hasPermHook` ohne Recht 403.
  - `TestBookAllowedAtFallsBackToPartInfra`
  - `TestPartHistoryNeedsSight` (`historyModules["part"]` ist nicht mehr `historyLogin`).
  - `TestCanViewRecordStock`
- Integration:
  - `TestStockListDeptScope` (Rolle mit `inventory.view` nur in A: Teil an Ort B fehlt in Liste, Kennzahlen und Reitern; Teil an Ort ohne Abteilung und Teil an A+B sind da).
  - `TestStorageDetailDeptScope` (fremder Ort 404, Unterort fremd fehlt).
  - `TestStorageAssignDeptMayGrant`
  - `TestStorageMoveDeptRule` (in fremde Abteilung 403; nach ganz oben bei eigener Abteilung nur mit Recht überall)
  - `TestMaterialBookLocationDept` (Ort B mit Recht nur in A 403; Ort ohne Abteilung → Anlage des Teils wie bisher; Ortsliste ohne fremde Orte)
  - `TestStocktakeNodeDept`
  - `TestMovementsStorageDept`
  - `TestPalettePartsStorageDept`
  - `TestLabelsDeptScope`
  - `TestDashboardStockDeptScope`
- Weiter grün: `TestInventoryPagesRequireView`, material_book_test.go, material_book_integration_test.go, storage_bulk_test.go, palette_test.go (`TestPalettePartsNeedView` – an „Lager-Recht“ anpassen und begründen), dashboard_stock_test.go, labels_test.go.

---

### B4 – Lager-Baum: Aufbau und Anbindung (nur neue Dateien)

**Abhängig von B1 und B2.**

**Dateien:** neu `internal/web/stock_tree.go`, neu `internal/web/stock_frame.go`, neu `internal/web/stock_tree_test.go`, neu `internal/web/stock_frame_test.go`.

**`stock_tree.go`:**

- `stockNode{ID, ParentID, Name, Type string; Active bool; DeptOwn, DeptEff string}`.
- `h.stockNodes(ctx) ([]stockNode, error)`: aktive und inaktive Orte. Inaktive gelten wie heute als „nicht mehr aktiv“ (parts.go:447); ihre Teile kommen nach „Ohne Lagerort“.
- `visibleStockNodes(all []stockNode, sc stockScope, inAny func(string, []string) bool) []treeFlat`:
  - Reihenfolge wie `storage.GetTree` (Name je Ebene).
  - Fremde Orte fehlen; der Elternknoten wird der nächste sichtbare Vorfahr.
  - Pfad und Symbol: `storageNodeIcons` (storage_detail.go:16) bzw. `storageTypeIcon` (handler.go:3327).
- `storageSubtree(flat []treeFlat, id string) []string`.
- `stockLeafRow{PartID, NodeID, Number, Name, Unit string; Qty, Stock, Min, Crit float64; HasSupplier, Locked bool}`.
- `h.stockTreeRows(ctx, sc, f partFilter) ([]stockLeafRow, error)`: eine Abfrage, Teile ohne Bestand an aktiven Orten mit leerem `NodeID`.
- `stockStatusChip(row) string` (`low|critical|empty|nosupplier|locked`, wie `partStatus`, parts.go:43).
- `buildStockTree(in stockTreeInput) treeView` mit `stockTreeInput{Nodes []treeFlat; Rows []stockLeafRow; Chip string; Sel stockSel; Page string; Base string; Query url.Values; Lang string}`:
  - Blätter nach Name sortiert (Explorer-artig; Entscheidung, im Handbuch nicht nötig).
  - `Note` = „Nummer · Menge Einheit“.
  - Badge nur, wenn der Status nicht „OK“ ist.
  - Leaf-Limit 50.
  - „Ohne Lagerort“ (`NoneID = "ohne"`, Symbol `ti-package-off`).
  - Anzahl je Chip aus allen Zeilen, vor dem Chip-Filter.
  - `Chips` (Typ `workChip`) mit Adressen `/inventory?status=…` unter Beibehaltung von `lagerort`, `cat`, `q`.
  - Seite `storage`/`storage-node`: `HideLeaves`, `KeepEmpty`, ohne `Compress`, `Movable`, `FilterNodes`, `MoveURL "/storage/"`, Knoten-URL `/storage/{id}`.
  - `parts`/`part`: Knoten-URL `/inventory?lagerort=…` mit den Filtern, Blatt `…&open=<Teil>`.
  - `moves`: Knoten `?lagerort=`, Blatt `?lagerort=&teil=` mit den übrigen Bewegungsfiltern.

**`stock_frame.go`:**

- `h.attachStockTree(r *http.Request, b *BaseData, page string, sel stockSel, lc *stockListCtx)`.
  - Ohne `b.NewFrame` sofort zurück; kein Baum bei `?embed=1`.
  - `stockListCtx` trägt schon geladene Orte und Zeilen der Liste, damit nichts doppelt geladen wird.
  - Setzt `b.Stock`, `View`, `BackURL`, `Summary` („%d Teile · Lagerwert %s“ bzw. „%d Lagerorte“), `SelHint` („Nicht im Baum – Lagerort einer anderen Abteilung oder Filter“), `TopDrop` (Recht überall).
  - Danach `b.Stock.Acts = h.stockActsFor(r, b, sel)` und `b.Ribbon = ribbonFor(b)` (wie work_frame.go:126).
- `stockActInput{Page string; Sel stockSel; Lang string; Can, Anywhere func(string) bool; CanNode func(string) bool; Label func(string) string; PartDepts, NodeDepts []string; NodeStock int; NodeHasParent bool; BookOK bool; SeeMoves, SeeOrder bool}`.
- `buildStockActs(in stockActInput) stockActs` (rein). Gründe:
  - über `permWhy` (work_frame.go:300),
  - „Erst ein Ersatzteil wählen – in der Liste oder links im Baum.“,
  - „Erst links einen Lagerort wählen.“,
  - „Hier liegt noch Bestand – erst umlagern oder ausbuchen.“,
  - „Kommt mit Version 0.82.101.“ (Umbuchen),
  - „Am Terminal ist Buchen nicht freigegeben.“
- `h.stockActsFor(r, b, sel)`: Abteilungen von Teil und Ort je **einmal**, Prüffunktionen über `workPermFuncs`.

**Tests:**

- `TestBuildStockTreeTwoPlaces` (Teil an zwei Orten: zwei Blätter, Lagerort zählt 1).
- `TestBuildStockTreeNoLocationLast` (nur an inaktivem Ort bzw. ohne Bestand → „Ohne Lagerort“).
- `TestBuildStockTreeForeignNodesHidden` (fremder Regal-Knoten fehlt, das Fach darunter hängt am Lagerort, der Pfad nennt den fremden Namen nicht).
- `TestBuildStockTreeChipCounts`
- `TestBuildStockTreeLeafLimit`
- `TestBuildStockTreeStoragePage` (alle Knoten, keine Blätter, `Movable`, kein Kürzen).
- `TestBuildStockTreeLeafURLs` (`lagerort`/`open` bzw. `teil` kodiert).
- `TestStorageSubtree`
- `TestBuildStockActs` (ohne Recht Grund mit Rechtname; nur andere Abteilung → Abteilungsname; Terminal; Umbuchen grau mit Text; Löschen grau mit Bestand; ohne Auswahl grau).
- `TestStockActsNoRBACNoPanic`
- `TestAttachStockTreeClassicNoop`
- `TestAttachStockTreeEmbedNoTree`

---

### B5 – Menüband „Lager“ und Rahmen-Aktionen

**Abhängig von B1.**

**Dateien:**

- neu `internal/web/stock_ribbon.go`, neu `internal/web/stock_ribbon_test.go`
- `internal/web/page_actions.go` (Haken :19; den Fall `inventory-movements` :98–103 in `stockPageActs` übernehmen, ohne `Stock` wie bisher)
- `internal/web/ribbon.go` (Feld `Confirm`, neue Aktionen in `ribbonActions` :47–53, Ersatz-Reiter :151)
- `web/templates/widgets/frame_new.gohtml` (`data-ribbon-confirm`)
- `web/static/ui/pdh-frame.js`

**`stockPageActs(b) pageActs`**, Gruppen in dieser Reihenfolge:

- **Neu:**
  - Ersatzteil (`inventory.create`; auf Ersatzteile Aktion `show` mit Arg `new-part-form`, sonst Link `/inventory?neu=1`).
  - Lagerort (`inventory.create`; auf `/storage` `show new-root`, sonst `/storage?neu=1`).
  - Sammelanlegen (`inventory.edit`; `/storage?bulk=1[&open=<Ort>]`).
- **Buchen:**
  - Material buchen (Link `/inventory/book[?teil=…][&loc=…]`).
  - Umbuchen (grau).
  - Inventur (Ersatzteile: Aktion `stocktake`, sonst `/inventory#inventur`; Recht `inventory.book`).
  - Etikett drucken (Teil: `?part=`, Ort: `?node=`, sonst `?list=1&cat&status&q&lagerort`; neues Fenster).
- **Ersatzteil** (Seiten `parts`, `part`):
  - Öffnen (nur Liste).
  - Bearbeiten (`rec-tab master` bzw. Link `?tab=master`).
  - Buchen für dieses Teil.
  - Einkauf (Reiter `purchasing`).
  - Sperren/Ausblenden (`rec-focus state` bzw. Link zur Detailseite).
- **Reiter:**
  - `partDetailTabs` (Teil) bzw. `storageNodeTabs` (Ort) als `rec-tab`.
  - Aus der Liste wie `workListOpenItems` (work_ribbon.go:218): Link `?tab=`.
- **Lagerort:**
  - Öffnen.
  - Bearbeiten (`rec-tab edit` bzw. `/storage/{id}?tab=edit`).
  - Unterort anlegen.
  - Verschieben (Lager-Seiten: Aktion `tree-move` mit Arg ID; sonst `/storage/{id}?verschieben=1`).
  - Kopieren (`/storage?kopieren=<id>`).
  - Etiketten.
  - Löschen (`rec-post`, Arg `/storage/{id}/delete-web`, `Confirm` „„%s“ löschen? Geht nur ohne Bestand.“).
- **Ansichten:**
  - Ersatzteile, Lager, Lagerbewegungen (`inventory.view`), Bestellvorschlag (`directory.view`, `canViewPartners`).
  - `On` an der aktuellen Seite; `lagerort` bleibt erhalten.
- **Liste** (Ersatzteile, Lagerbewegungen): `listBandGroup(b, exportHref)`; Lagerbewegungen zusätzlich `listGroupingGroup`.
- `Start`: Material buchen.

**`pdh-frame.js`:**

- `run(action, arg, el)` reicht das Element durch.
- `recPost(url, question)` nimmt `el.dataset.ribbonConfirm || T('Vorgang endgültig löschen?')`.
- Neue Aktionen:
  - `show` (Element per ID zeigen, hinscrollen, erstes Feld fokussieren),
  - `stocktake` (`window.openStocktakeModal`),
  - `tree-move` (Hilfsknopf mit `data-tree-id` an `window.pdhTreeMoveTo`, pdh-tree-drag.js:140–149).

**Tests:**

- `TestStockRibbonGroups` (je Seite Reihenfolge und Gruppen).
- `TestStockRibbonEveryButtonPresent` (Rolle „alles“/„nichts“: dieselben Schlüssel, ohne Recht `aria-disabled` + `title`).
- `TestStockRibbonTransferComingSoon`
- `TestStockRibbonNodeDeleteGreyWithStock`
- `TestStockRibbonOnlyWithStock` (Material buchen und Lagerbewegungen klassisch wie bisher).
- `TestStockRibbonFallbackTab`
- `TestRibbonConfirmAttr`
- `TestRibbonActionsStock` (neue Namen in `ribbonActions` und `pdh-frame.js`).
- `TestRecPostKeepsDefaultQuestion`
- Weiter grün: `TestRibbonActionsNew`, `TestRibbonForBasics`, `TestWorkRibbonGroups`, work_brief_test.go.

---

### B6 – Inhaltsvorlagen, Baum-Skripte, CSS

**Abhängig von B1.**

**Dateien:**

- `web/templates/inventory.gohtml`, `inventory_detail.gohtml`, `storage.gohtml`, `storage_detail.gohtml`, `inventory_movements.gohtml`, `inventory_book.gohtml`
- `web/static/ui/pdh-tree.js`, `web/static/ui/pdh-tree-drag.js`, `web/static/ui/worktree.css`
- neu `internal/web/stock_content_test.go`

**Grundregel:** Jede Änderung steht in `{{if .Stock}}…{{else}}<alter Text unverändert>{{end}}`. Die Goldens aus B1 bleiben grün. **Ausnahme:** das Feld „Abteilung“ im Lagerort-Formular (Offene Frage 1). Dafür die Goldens bewusst einmal neu schreiben und den Unterschied im Commit nennen.

- **`inventory.gohtml`:**
  - Mit `.Stock`: kein `rec-head` (:3–16); Suchfeld und Status-Auswahl als versteckte Felder samt `lagerort`.
  - `#new-part-form` mit `.CanCreate` statt `.CanEdit`.
  - Zeilen `tr[data-wa-row][data-wa-brief="/inventory/{id}/brief"][data-wa-detail][tabindex=0][aria-expanded=false]` statt `data-rx` (:84), Name als `a.wa-title-link`.
  - `table[data-list-cols="ersatzteile"]` mit `data-col` an Hersteller, Hauptlieferant, Bestand, Status.
  - Skript: `#inventur` öffnet `openStocktakeModal()`, `?neu=1` zeigt das Formular. Wirkt nur mit Anker bzw. Parameter; klassisch sieht man keinen Unterschied, nur der Skripttext ist neu.
- **`inventory_detail.gohtml`:** mit `.Stock` `<h2 class="wt-dtitle">` statt `<h1>`; ohne Zurück-, Etiketten- und Buchen-Knopf (:23, :33–34); Hülle `data-rec-field="state"` um den Meta-Slot.
- **`storage.gohtml`:**
  - Mit `.Stock`: ohne Kopf (:4–22) und ohne alten Knotenbaum (:105–115).
  - Stattdessen Kennzahlen-Karten.
  - `#new-root` offen bei `.NewOpen`.
  - Kopieren-Karte serverseitig vorbelegt bei `.CopyNode`: Aktion, Name, Ziel-Auswahl.
  - Feld **Abteilung** (Auswahl aus `DeptOptions`, „– keine eigene (erbt) –“) in `#new-root` und im Knoten-Formular (:155–182).
- **`storage_detail.gohtml`:**
  - Mit `.Stock`: `<h2>`, Reiter `edit` (Formular wie storage.gohtml:157–181 plus Abteilung, „Unterort anlegen“ wie :185–193).
  - In beiden Rahmen in der Übersicht die Angabe „Abteilung: X (eigene | geerbt)“.
- **`inventory_movements.gohtml`:** mit `.Stock` ohne den Kopf mit `<h1>` (:7) und ohne Lagerort-Auswahl (versteckt).
- **`inventory_book.gohtml`:** `<h1>` nur ohne `.NewFrame`.
- **`pdh-tree.js`:**
  - Bei `data-wt-filter="nodes"` Knotennamen filtern (Knoten sichtbar, wenn er selbst oder ein Nachfahre passt) und Enter nicht abschicken.
  - `?verschieben=1` nach dem Laden `pdhTreeMoveTo` für den gewählten Knoten.
  - Sonst unverändert; Kurzansicht und Tausch der Gruppen gehen ohne Änderung.
- **`pdh-tree-drag.js`:** Rand-Blättern im nächsten scrollenden Vorfahren der Wurzel, sonst im Fenster.
- **`worktree.css`:** `.wt-note` (klein, `--muted`), `.wt-tree .tree-grip` (in der Zeile, 44 px bei Berührung), `.wt-tree .tree-top`. Nur Werte aus `tokens.css`.

**Tests:**

- `TestStockListNewFrameNoHeadNoSearch` (eine `<h1>` = `ft-title`).
- `TestStockDetailSingleH1` (Teil, Ort, Bewegungen, Material buchen).
- `TestStockRowsBriefInTreeMode` (`data-wa-row`, kein `data-rx`; klassisch umgekehrt).
- `TestPartDetailTabsMatchTemplate`, `TestStorageNodeTabsMatchTemplate` (lesen die Vorlagen, wie `TestWorkDetailTabsMatchTemplates`).
- `TestStorageDeptField`
- `TestTreeJSNodeFilter`
- `TestTreeDragScrollsContainer`
- `TestWorktreeCSSTokensOnly` (erweitert)
- Weiter grün: `TestUIFilesNoTemplateSyntax`, `TestColorLiteralsRatchet`, `TestTreeJSKeys`, `TestTreeJSBrief`.

---

### B7 – Anbindung an die Seiten, Kurzansicht, Export

**Abhängig von B3, B4, B5.**

**Dateien:**

- `internal/web/parts.go` (`Inventory`, `PartDetailPage`), `handler.go` (`StoragePage`, Routen), `storage_detail.go`, `stock_movements_list.go`
- neu `internal/web/stock_brief.go`, neu `web/templates/widgets/stock_brief.gohtml`
- neu `internal/web/stock_brief_test.go`, neu `internal/web/stock_frame_integration_test.go`

Je Handler kurz vor `h.render`:

- `Inventory`: `attachStockTree(r, &data.BaseData, "parts", stockSel{NodeID: lagerort, OpenID: open}, lc)`. `lc` kommt aus derselben Ortsabfrage wie der Ortsfilter in B3.
- `PartDetailPage`: `"part"` mit `PartID`.
- `StoragePage`: `"storage"`; `?neu`, `?kopieren`, `?bulk` an `StoragePageData`.
- `StorageDetailPage`: `"storage-node"` mit `NodeID`; dazu Abteilung, Auswahlen und `CanEdit`/`CanCreate` über `hasPermRec`.
- `InventoryMovementsPage`: `"moves"` mit `NodeID = f.storage`.

Kurzansicht und Export:

- **Kurzansicht** `GET /inventory/{id}/brief` (`h.PartBrief`, Route vor `/inventory/{id}`, handler.go:597):
  - Prüfung wie die Detailseite (`requireInventoryView` + `canSeePart`, sonst 404).
  - Inhalt: Bestand je sichtbarem Ort (fremde als „Lagerort einer anderen Abteilung“), Mindest- und Kritischer Bestand, reserviert, Hauptlieferant, die letzten 5 Bewegungen (`partMovements`, part_booking.go:49; Pfad fremder Orte ausgeblendet).
  - Dazu `template.wa-brief-ribbon` mit den Gruppen „Ersatzteil“ und „Reiter“ aus `stockPageActs`.
  - `Cache-Control: no-store`.
- **Export** `?export=csv` auf `/inventory` mit `.Stock` (oder immer; der Link steht nur im Band):
  - `writeListCSV` mit Teilenummer, Name, Kategorie, Hersteller, Hauptlieferant, Bestand, Mindestbestand, Einheit, Status, Lagerorte (sichtbare Pfade).
  - Nach Abteilung und Ort gefiltert.

**Tests:**

- `TestPartBriefTemplate` (`wa-brief`, `data-wa-brief-for`, Gruppen Ersatzteil/Reiter).
- `TestPartBriefNeedsSight` (`hasPermHook` ohne Recht → 404).
- `TestInventoryExportCSV`
- `TestAttachStockTreeRebuildsRibbon`
- Integration:
  - `TestStockTreeDeptScope` (fremder Ort fehlt im Baum, auch mit `?lagerort=<fremd>`; kein fremder Pfad im HTML).
  - `TestPartBriefDeptScope`
  - `TestInventoryTreeLarge` (2000 Teile, 300 Orte, je Teil 2 Orte: Seite < 5 s auf der Labor-DB, Zeit mit `t.Logf`; Grenze 50 je Knoten, „weitere N“).
  - `TestStorageTreeDragMarkup` (Rolle mit `inventory.edit`: `data-tree-move`; ohne: keiner).

---

### B8 – Zusammenführen, Querschnittstests, Übersetzungen

**Abhängig von B6 und B7.**

**Dateien:** neu `internal/web/stock_frame_render_test.go`, `web/i18n/en.json`, `ro.json`, `tr.json`, `mk.json`, dazu Korrekturen in den Dateien der vorigen Aufgaben.

- Übersetzungen für alle neuen `{{t}}`-, `tr()`- und `pdhT`-Texte in vier Sprachen (Platzhalter `%s`/`%d` erhalten), auch Gruppen- und Tastennamen aus `stock_ribbon.go`.
- Ende-zu-Ende ohne DB (`renderFrameForTest`, `withUIScripts`):
  - `TestStockPagesFrameLayout`: vier Seiten, Baum, Band-Gruppen, eine `<h1>`, `rec-tabs` versteckt, Auswahl „Reiter“.
  - `TestStockPagesClassicFrame`: kein `class="wt"`, `rec-head` und `<h1>` da, Band wie vorher.
  - `TestStockPagesEveryButtonPresent`
  - `TestStockPagesHaveWizards`: `pdhCreate` auf allen vier Seiten.
- `go vet ./...`, `go vet -tags integration ./internal/web`, `go test ./...` (Git Bash, `PDH_TEST_DSN`), Integrationstests aus B2, B3 und B7. Die bekannten roten Tests (`TestCategories`, `TestWatchUnknownNoAlarm`, `TestAlarmRecipients` im vollen Lauf) nicht diesem Paket zurechnen.

---

### B9 – Handbuch und Skizzen

**Abhängig von B8.**

**Dateien:** `web/templates/help.gohtml`, `web/templates/widgets/help_figures.gohtml`.

- **Kapitel `inventory`** (help.gohtml:1415):
  - Wie-geht's-Kasten „So findest du ein Ersatzteil im Lagerortbaum“: Ansicht wählen, Ort aufklappen, Teil antippen → Kurzansicht, Doppelklick/„Öffnen“.
  - Wie-geht's-Kasten „So arbeitest du am Ersatzteil im Menüband“: graue Tasten nennen den Grund, Reiter im Band oder unter „Reiter“.
  - Hinweise: „Ohne Lagerort“, ein Teil an mehreren Orten, Lagerwert mit Gesamtbestand, Umbuchen kommt mit 0.82.101, Inventur über das Band.
- **Kapitel `storage`** (:1500):
  - Wie-geht's-Kasten „So ordnest du einem Lagerort eine Abteilung zu“: erbt nach unten, nur Abteilungen mit eigenem Recht „Lager bearbeiten“, ohne Abteilung für alle mit Lager-Recht.
  - „Ziehen im Baum“ an den neuen Rahmen anpassen (:89).
  - Lagerbewegungen: Knoten filtert nach Ort, Blatt nach Teil.
  - Sammelanlegen/Kopieren im Band.
- **Kapitel `start`** (`#neue-oberflaeche`, :96): Material mit Lagerortbaum.
- **Kapitel `admin`** (Rechte): Abteilung der Lagerorte und Teile, wer wo buchen darf.
- **Skizze** `hb-fig-worktree` um eine Lager-Fassung ergänzen (nur Variablen).
- Kein neues Kapitel; `TestHelpCoversAllPages`, `TestHelpChaptersMatch` bleiben grün.

---

### B10 – Änderungsprotokoll, Version, offene Punkte

**Abhängig von B8; parallel zu B9.**

**Dateien:** `CHANGELOG.md`, `VERSION`, `AGENTS.md`.

`VERSION` = `0.82.100`; oben im CHANGELOG `## [0.82.100] – 2026-12-0X`:

- **Neu:**
  - Ersatzteile, Lager und Lagerbewegungen zeigen links den Lagerortbaum (neue Oberfläche); ein Teil an mehreren Orten steht an jedem Ort.
  - Ein Klick auf ein Ersatzteil klappt eine Kurzansicht auf (Bestand je Ort, Mindestbestand, reserviert, Lieferant, letzte Bewegungen).
  - Menüband „Lager“ mit Neu, Buchen, Ersatzteil, Lagerort, Ansichten und Liste; graue Tasten nennen den Grund.
  - Lagerorte bekommen eine Abteilung, die Unterorte erben.
  - Ersatzteilliste exportieren und Spalten wählen.
- **Geändert:**
  - Lagerorte ordnest du in der neuen Oberfläche direkt im Baum per Ziehen.
  - Keine doppelte Überschrift auf den Lagerseiten und bei „Material buchen“.
  - Die klassische Oberfläche sieht aus wie bisher, bis auf das Feld „Abteilung“ am Lagerort.
- **Sicherheit:**
  - Ersatzteile und Lagerorte zeigt das PDH nur noch dort, wo man ein Lager-Recht in ihrer Abteilung hat; gebucht wird mit dem Recht in der Abteilung des Lagerorts.
  - Die Historie eines Ersatzteils sieht nur noch, wer das Teil sehen darf.
  - Die Inventur prüft Recht und Abteilung des Lagerorts.

Weiter:

- `TestChangelogMatchesVersion` grün.
- `AGENTS.md`: Punkt „Baum und Detail Paket 2 Material = 0.82.100“ mit Stand und Befunden (Lesewege der Schnittstelle ohne Abteilung, Kanban/Beschaffung/Bestellvorschlag/Copilot mit `hasPerm`, Lieferschein bucht mit `inventory.edit`); Ausblick auf 0.82.101.

---

### B11 – Browserprüfung lokal, Schlussprüfung

**Abhängig von allem.**

- Lokaler Server gegen die Labor-DB (Docker Desktop), Edge über `playwright-core` aus einem eigenen Ordner im Scratchpad; auf das Laden warten, nicht auf „networkidle“.
- **Testdaten:**
  - Lagerort A (Abteilung Instandhaltung) und B (Abteilung Produktion), ein Fach in B mit eigener Abteilung Instandhaltung.
  - Ein Teil an A und B, ein Teil ohne Lagerort, 60 Teile an einem Fach (Grenze).
  - Rolle mit `inventory.view` nur in Produktion, Rolle mit `inventory.edit` nur in Instandhaltung.
  - Danach alles entfernen.
- **Prüfliste:**
  - Ersatzteile, Ersatzteil, Lager, Lagerort, Lagerbewegungen, Material buchen.
  - Fiori und Fluent, hell und dunkel, bei 320, 390, 768, 1024 und 1366 px, Vergrößerung 100/120/160 %.
  - Kein Überlauf, keine Konsolenfehler, Uhr und Benutzerknopf ganz sichtbar.
  - Baum per Tastatur; Kurzansicht samt Tausch der Band-Gruppen; Doppelklick; Reiter über Band und Auswahl.
  - Ziehen im Baum samt „Rückgängig“; „Verschieben nach …“ über das Band.
  - Abteilung zuordnen (Auswahl nur eigene Abteilungen); Rolle Produktion sieht A nicht und bucht dort nicht.
  - Inventur-Fenster aus dem Band; Etiketten; Strg+K; Export; Handy: Baum → Liste → „Zurück“.
- **Klassischer Rahmen:** dieselben Seiten bei 390 und 1366 px als Stichprobe, Bildvergleich mit `main`.
- **Schlussprüfung** durch Claude und Codex (Diff im Auftrag), Befunde einarbeiten. Danach „Prüfung vor jedem Merge“ aus AGENTS.md: Dauerfreigabe für `main` und den Testverbund, nie 10.10.0.202.

---

## Gegenprüfung gegen Entwurf und Code

**Entwurf, Abschnitt 1 (Seiten):** alle vier Seiten mit Baum.

- Blätter = Teile mit Bestand je Ort, „Ohne Lagerort“ da.
- Knoten öffnet die Liste, Blatt klappt das Teil auf (`?open=`, unverändertes pdh-tree.js).
- Material buchen bleibt Aktion-Seite.
- Gemeinsamer Baustein statt Kopie: `assembleTree` und `SideTree`; Paket 1 behält über Aliase seine Typen und Tests.

**Abschnitt 2 (Band):** Alle Tasten sind da. Abweichungen mit Grund:

- „Einkauf“ statt „Bestellvorschlag“ in *Ersatzteil* (es gibt keinen Vorschlag je Teil).
- „Reiter“ als eigene Gruppe (Tausch durch die Kurzansicht wie 0.82.99).
- Zusätzlich „Sammelanlegen“ und „Kopieren“ (sonst nicht mehr erreichbar).
- Umbuchen grau, Inventur über das vorhandene Fenster (Entscheidung oben).

**Abschnitt 3 (Abteilung):** Migration und Vererbung wie `infrastructure_department`.

- Teil = Orte mit Bestand oder Reservierung ∪ Anlage.
- Sicht in Liste, Baum, Kurzansicht, Detail, Bewegungen, Strg+K und Etiketten.
- Bearbeiten in einer Abteilung des Teils.
- Buchen in der Abteilung des Orts (Ort ohne Abteilung: Anlage wie heute).
- Lagerort in seiner Abteilung, endgültig löschen weiter nur `inventory.admin` (`areaAdminPerm`, perm_gate.go:141).
- Zuordnen nur mit eigenem `inventory.edit` (`mayAssignStorageDept`).
- Bestehende Orte bleiben ohne Abteilung.

Ergänzt gegenüber dem Entwurf: Regeln für Verschieben und für das Entfernen einer Abteilung (`storageDeptChangeOK`); Inventur-Schnittstelle, Historie und Feldsätze nach Abteilung.

**Abschnitt 6 (Versionen):** 0.82.100 wie vorgesehen; Umbuchen und Inventur als Seiten bleiben bei 0.82.101.

**Code:** Die genannten Funktionen und Zeilen sind gelesen:

- frame.gohtml, page_actions.go, ribbon.go, work_tree.go, work_frame.go, work_ribbon.go, work_brief.go, pdh-tree.js, pdh-tree-drag.js, worktree.css
- parts.go, storage_detail.go, storage_edit.go, tree_move.go, handler.go (StoragePage, Routen)
- material_book.go, stock_movements_list.go, palette.go, labels.go:150–200
- perm_gate.go, dept_scope.go, view_rights.go, rbac_guard.go, rbac/scope.go, record_links.go (Historie, `canViewRecord`), record_state.go:181–240
- migrations 021, 027, 087 und 132 (Reservierungen), stocktake.go (Typen, Handler)

**Annahmen (nicht am Code bestätigt):**

1. `storage.ChangeStructure` schreibt in einer Transaktion; die Abteilung lässt sich dort mitschreiben (structure.go:58 nur die Signatur gelesen).
2. `DeleteNode` blockiert nur bei Bestand, nicht bei Reservierungen.
3. Inventur-Sitzung: `FromNodeID`/`ToNodeID` beschreiben einen Bereich, die Zeilen tragen den Ort. Daraus kommen die Orte für den Haken.
4. `InventoryScanApplyWeb` kennt je Position den Lagerort.
5. `loadLabelItems` (labels.go:273) liefert je Etikett Teil und Ort.
6. `recFocus` (pdh-frame.js) kann ein nachgeladenes Element nach `data-rec-field` finden und dorthin scrollen.
7. Die Tests von Paket 1 bauen die Baum-Typen mit benannten Feldern; das gilt für die gelesenen Tests, nicht für alle.
8. `renderFrameForTest` wählt den Rahmen nach `NewFrame`.
9. Die Prüfung der Anhänge `/attachments/part/{id}` ist nicht gelesen. Steht sie nicht über `canViewRecord`, kommt sie als Befund in AGENTS.md.
10. Die Lesewege der Schnittstelle (`GET /api/v1/inventory…`, `/api/v1/storage…`) haben kein Recht: Nur die Routen sind gelesen (inventory.go:688–718), nicht die Einhängung samt Middleware in main.go.

## Offene Fragen an den Anwender

Die Vorgabe steht jeweils dabei; keine Frage blockiert den Bau.

1. **Feld „Abteilung“ auch im klassischen Rahmen?** Der Entwurf sagt „klassisch unverändert“; ohne das Feld könnten Nutzer der klassischen Oberfläche nicht zuordnen. *Vorgabe: ja, in beiden Rahmen, sonst sieht der klassische Rahmen gleich aus.*
2. **Bestand an Orten fremder Abteilungen** auf Teileseite und Kurzansicht: *Vorgabe: Menge mit „Lagerort einer anderen Abteilung“, ohne Pfad* (die Summe stimmt dann mit dem Gesamtbestand). Alternative: ganz weglassen.
3. **Lesewege der Schnittstelle** ohne Recht und Abteilung (Bestand): mit 0.82.101 oder als eigener Punkt schließen? *Vorgabe: eigener Punkt direkt nach 0.82.101.*
4. **Lagerbewegungen:** sichtbar, wenn die Anlage **oder** der Ort in der eigenen Abteilung liegt; der Pfad eines fremden Orts wird dabei gezeigt. *Vorgabe: so.*
5. **Oberster Lagerort ohne Abteilung** nur mit Recht überall; alle anderen wählen eine Abteilung (vorgewählt). *Vorgabe: so.*
6. **Startseiten-Widgets** „Nachbestellen“ und „Bestellliste“ mit Abteilungsfilter mitnehmen? *Vorgabe: ja (B3).*

### Wichtigste Dateien für den Bau

- d:\pdh-server\internal\web\work_tree.go (Kern herauslösen, Aliase) bzw. neu d:\pdh-server\internal\web\tree_frame.go
- d:\pdh-server\internal\web\perm_gate.go (`recordDepartments` für `part`/`storage`)
- d:\pdh-server\internal\web\parts.go (Liste, Detail, Filter, Anbindung)
- d:\pdh-server\web\templates\frame.gohtml und d:\pdh-server\web\templates\widgets\work_tree.gohtml
- d:\pdh-server\internal\web\material_book.go (Buchen in der Abteilung des Orts)
- neu d:\pdh-server\migrations\241_storage_department.up.sql

## Entscheidungen des Anwenders zu den offenen Fragen (02.12.2026)

1. Feld „Abteilung“ im Lagerort-Formular **in beiden Oberflächen**.
2. Bestand an Orten fremder Abteilungen: **Menge mit „Lagerort einer anderen Abteilung“, ohne Pfad**.
3. Lesewege der Schnittstelle: **eigener Punkt direkt nach 0.82.101**.
4. Lagerbewegungen: sichtbar, wenn **Anlage oder Ort** in der eigenen Abteilung liegt; Pfad des fremden Orts wird gezeigt.
5. Oberster Lagerort ohne Abteilung nur mit Recht überall (Vorgabe übernommen).
6. Startseiten-Widgets mit Abteilungsfilter (Vorgabe übernommen).
