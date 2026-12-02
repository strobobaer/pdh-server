# Bestandsaufnahme Materialbereich für „Baum und Detail“ Paket 2 (02.12.2026)

Erhoben auf Branch `feature/baum-detail` (0.82.98), nur gelesen. Grundlage für den Plan
von Paket 2 (Entwurf `docs/superpowers/specs/2026-12-01-seitenaufbau-baum-detail-design.md`,
Abschnitte 3.1 und 6.1).

## Wichtigstes vorweg

- Der Baustein aus Paket 1 ist an die Vorgangsseiten gebunden (`frame.gohtml` nutzt
  `.Work.Kind.Key`, `pageActions` springt bei `b.Work` in `workPageActs`, `buildWorkTree`
  erwartet `InfraNodeView`/`workCard`). Für das Lager: Baustein verallgemeinern
  (Baum-Typ unabhängig von der Quelle) statt kopieren.
- **Teile und Lagerorte haben keine eigene Abteilung.** Ein Teil kennt eine Abteilung nur
  über `spare_parts.infrastructure_id` (`recordDeptSource["part"]`), Lagerorte gar nicht
  (`storage` fehlt in `recordDeptSource` und `scopeTables`).
- **Sicherheitslücke (Bestand):** `Inventory` (parts.go:119), `PartDetailPage`
  (parts.go:370) und `StoragePage` (handler.go:3369) prüfen kein Ansichtsrecht – nur das
  Menü blendet sie aus. `StorageDetailPage`, `PartLabelsPage` und Lagerbewegungen prüfen
  `inventory.view`. Mit Paket 2 schließen.
- Die Ersatzteilliste filtert nicht nach Abteilung (auch die Kennzahlen nicht); nur
  Strg+K (`paletteParts`) und Lagerbewegungen (`rbac.Scope`) tun es.
- Umbuchen und Inventur haben **keine Seite**: Umbuchen (`transfer`) nur über
  `POST /api/v1/inventory/book`; Inventur ist ein Fenster mit eigenem Skript in
  `inventory.gohtml:99-291` (`/api/v1/inventory/stocktake*`). „Bestellliste“ gibt es nur als
  Startseiten-Widget `list_stock`.

## Seiten

| Seite | Route | Handler | Vorlage | Page |
|---|---|---|---|---|
| Ersatzteilliste | GET /inventory | `Inventory` parts.go:119 | inventory.gohtml | `inventory` |
| Ersatzteil | GET /inventory/{id} | `PartDetailPage` parts.go:370 | inventory_detail.gohtml | `inventory` |
| Lager (Baum) | GET /storage | `StoragePage` handler.go:3369 | storage.gohtml | `storage` |
| Lagerort | GET /storage/{id} | `StorageDetailPage` storage_detail.go:45 | storage_detail.gohtml | `storage` |
| Lagerbewegungen | GET /inventory/movements | stock_movements_list.go:374 | inventory_movements.gohtml | `inventory-movements` |
| Material buchen | /inventory/book | material_book.go:206 | inventory_book.gohtml | `inventory-book` (Aktion, kein Baum) |
| Etiketten | /inventory/labels | labels.go:161 | labels.gohtml (ohne Rahmen) | – |

## Daten

- `storage_nodes` (id, parent_id, name, type lagerort/regal/fach/platz, active);
  `spare_part_stock` (part_id, storage_node_id, qty); `spare_parts.stock_qty` = Summe.
- `storagePaths` (parts.go:58) liefert Pfade aller aktiven Orte. `storage.GetTree` nur aktive.
- Teile ohne Lagerort gibt es (neu angelegt, nur an inaktiven Orten) → Knoten
  „Ohne Lagerort“; ein Teil kann an **mehreren Orten** Blatt sein.
- Liste bis 2000 Zeilen mit Unterabfragen je Zeile; Detailseite mit vielen Abfragen.
  Baum braucht eine Abfrage `spare_part_stock × storage_nodes` und eine Blattgrenze.

## Rechte

- Alle Prüfungen mit `hasPerm` ohne Datensatz (`canEditParts`, `canEditStorage`,
  `canBookParts`, `canCorrectParts`); `hasPermRec` nur in Material buchen.
- Löschen Teil: `RecordStateWeb`, `delete_now` nur `inventory.admin`; Lagerort:
  `StorageDeleteWeb` mit `inventory.edit` (verweigert bei Bestand).
- `CanBook` uneinheitlich (`book || correct`); Inventur-Knopf ohne Rechteprüfung.

## Reiter und Knöpfe

- Ersatzteil `.rec-tabs`: overview, master (CanEdit), fields, stock („Lager &
  Bewegungen“), purchasing, kanban (CanKanbanView), usage, docs, history – weicht vom
  Entwurf ab (Bestand und Bewegungen in einem Reiter, Lieferanten = `purchasing`).
- Kopf mit `<h1>`, Knöpfe Etiketten und Buchen; im Inhalt viele weitere (Reservierung
  verbrauchen/zurückgeben, Bestellvorgang, Kanban, Bild-/Dokumentsuche).
- Liste: `<h1>Ersatzteillager`, Knöpfe Bestellvorschlag, Material buchen, Inventur,
  Feldsätze, Etiketten, Scannen, Barcode, Neues Teil; Reiter nach Kategorie.
- Lager: `<h1>Lagerverwaltung`, Sammelanlegen, je Knoten Kopieren/Verschieben/Öffnen/
  Etiketten/Bearbeiten/Löschen; Ziehen mit `pdh-tree-drag.js` (`data-tree-move`).
- Menüband: `pageActions` nur für `inventory-book` und `inventory-movements`.
- Vorlagen-Register: `inventory`/`inventory-movements` = Liste, `storage` = Baum,
  Detailseiten = Detail.

## Tests, die der klassische Rahmen braucht

`TestPartPagesRender` (parts_test.go), detail_tabs_test.go (storage_detail),
log_moves_sort_test.go, part_documents_test.go, procurement_test.go, storage_bulk_test.go,
list_block_test.go, material_book_test.go; Vorbilder für den Baum: work_tree_render_test.go,
work_frame_render_test.go.

## Entscheidungen des Anwenders (02.12.2026)

1. **Lagerorte bekommen eine Abteilung** (vererbt nach unten); Teile gelten dort, wo sie
   liegen. Braucht eine Migration (`storage_nodes.department_id` o. ä., Eintrag in
   `recordDeptSource`/`scopeTables`) und eine Zuordnung der bestehenden Lagerorte –
   im Plan klären, was ohne Zuordnung gilt (Vorschlag: ohne Abteilung = für alle mit
   `inventory.view`, wie heute), und wie ein Teil an mehreren Orten zählt.
2. **Umbuchen und Inventur als eigene Aktion-Seiten** in Paket 2 (Band „Buchen“).
3. **Ansichtslücke sofort mit 0.82.99 schließen** (Ersatzteilliste, Ersatzteil, Lager
   verlangen `inventory.view` bzw. die passenden Rechte; Eintrag unter „Sicherheit“).
