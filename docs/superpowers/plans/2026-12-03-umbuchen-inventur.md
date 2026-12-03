# Umbuchen und Inventur (0.82.103) – Bauplan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Umbuchen und Inventur werden eigene Aktion-Seiten im Band „Buchen“ des Bereichs Material; Umbuchen bucht echt von Ort zu Ort, die Inventur bucht ihre Differenzen in einer Transaktion.

**Architecture:** Neuer Buchungskern `inventory.Service.Transfer` (beide Seiten in einer Transaktion, gemeinsame `transfer_id`), Seite `/inventory/transfer` nach dem Muster von „Material buchen“ (`material_book.go`). Inventur-Kern in `stocktake.go` gehärtet (Buchen in einer Transaktion mit Rechteprüfung über die gesperrten Zeilen), Seiten `/inventory/stocktake` und `/inventory/stocktake/{id}` über denselben Kern. Klassischer Rahmen bleibt unverändert (Inventur-Fenster der Ersatzteilliste bleibt dort).

**Tech Stack:** Go, PostgreSQL (pgx), html/template + htmx, Skripte in `web/static/ui/`.

**Spec:** `docs/superpowers/specs/2026-12-02-baum-detail-paket2-material-design.md` Abschnitte 4, 5 und 7 (vom Anwender am 02.12.2026 bestätigt); für die gemeinsame Kennung der Umbuchung `docs/superpowers/specs/2026-11-30-vorlagen-buchung-design.md` Abschnitt 4.6 (`stock_movements.transfer_id`). Bestand: `docs/superpowers/notes/2026-12-02-material-bestandsaufnahme.md`.

## Global Constraints

- Version **0.82.103** (`VERSION` + oberster Eintrag `## [0.82.103] – 2026-12-03` in `CHANGELOG.md`); Migration **249** `249_stock_transfer_id` samt Eintrag in `migrations/checksums.txt` (`PDH_MIGRATIONS_APPEND=1 go test ./pkg/database -run TestMigrationsFrozen`).
- **Kein neues Recht.** Umbuchen: `inventory.book` in der Abteilung **beider** Orte (`bookAllowedAt` je Ort und Teil). Inventur anlegen/zählen/abbrechen: `inventory.book` in der Abteilung jedes Orts der Inventur (wie heute `InventoryStocktakeAllowed`). Inventur **buchen**: zusätzlich `inventory.correct`, je Zeile mit Differenz in der Abteilung des Orts (`bookAllowedAt(r, "inventory.correct", teil, ort)` **und** `bookAllowedAt(r, "inventory.book", …)`). Keine Migration der Rechte (Entscheidung 7.3 des Anwenders; wer `inventory.edit` hat, hat `inventory.correct` schon seit Migration 132).
- Am Anlagenterminal: Umbuchen wie „Material buchen“ (Schalter `fn_material`, `systemBookOK`, Buchender = Person mit Karte, Betriebsart „nur mit Karte“). Inventur gibt es am Terminal nicht.
- Einmal-Kennung gegen doppeltes Absenden wie „Material buchen“ (`request_once`, `bookOnceClaimTx`); höchstens `bookMaxPositions` (100) Positionen; Mengen über `checkQty`.
- Jede neue Seite: Eintrag in `pageTemplateOf` (Vorlage **Aktion**) bzw. `pageExtraUses`, Kapitel-Zuordnung über `data-pages` in `web/templates/help.gohtml` (`TestHelpCoversAllPages`), Menüeintrag in `nav.go` (Umbuchen und Inventur im Bereich Material nach „Material buchen“, `needs("inventory.book")`), Band „Buchen“ in `stock_ribbon.go`.
- Oberfläche: Farben, Abstände, Ecken nur aus `tokens.css`; keine Vorlagen-Syntax in `web/static/ui/`; Texte im Skript über `pdhT` mit Eintrag im `pdh-boot`-Block; jeder neue `tr(…)`-Text in `web/i18n/{en,ro,tr,mk}.json` (`TestI18nCatalogsComplete`). Prüfen in Fiori und Fluent, hell und dunkel, 390 und 1366 px.
- Klassischer Rahmen unverändert (`TestClassicTopbarUnchanged`; Inventur-Fenster in `inventory.gohtml` bleibt und nutzt weiter die Schnittstelle).
- Handbuch „So geht's“ (`.hb-howto`/`.hb-steps`) für Umbuchen und Inventur; `CHANGELOG.md` je sichtbarer Änderung ein Satz (`### Neu`, `### Geändert`, `### Behoben`, `### Sicherheit`).
- Tests: `go vet ./...`, `go test ./...` in Git Bash mit Labor-Datenbank; Integrationstests mit `-tags integration`.

## Review Focus

1. **Umbuchen mit sich kreuzenden Positionen** (A→B und B→A desselben Teils in einer Buchung, oder zwei gleichzeitige Umbuchungen in Gegenrichtung): keine Verklemmung, Bestände stimmen danach – Test in Aufgabe 1.
2. **Umbuchen mehr als vorhanden** in einer von mehreren Positionen: nichts wird gebucht, Meldung nennt das Teil – Test in Aufgabe 1.
3. **Inventur doppelt buchen** (Doppelklick, zwei Personen gleichzeitig): genau eine Buchung je Differenz, Sitzung einmal „gebucht“ – Test in Aufgabe 3.
4. **Zählen nach Buchen oder Abbrechen** über Seite oder Schnittstelle: abgelehnt, nichts geändert – Test in Aufgabe 3.
5. **Person mit `inventory.book`, ohne `inventory.correct`**: darf zählen, „Buchen“ ist ausgegraut mit Grund, der Server lehnt mit 403 ab – Tests in Aufgaben 3 und 4.

---

### Task 1: Kern Umbuchen

**Files:**
- Create: `migrations/249_stock_transfer_id.up.sql` (Down-Datei nur, wenn die Nachbarn eine haben), `internal/modules/inventory/transfer.go`
- Modify: `migrations/checksums.txt`; `internal/modules/inventory/inventory.go` (Feld `TransferID` in `StockMovement`, Spalte beim Einfügen und Lesen; Handler `Book` für Art `transfer`); `internal/web/material_book.go` `InventoryBookAllowed` (Art `transfer`); `internal/web/stock_movements_list.go` (Filter „Umlagerung“)
- Test: `internal/modules/inventory/transfer_test.go` (Integration), Schnittstellentest neben `material_book_integration_test.go`

**Interfaces:**
- Produces:
  - `type TransferItem struct { PartID, FromNodeID, ToNodeID string; Qty float64 }`
  - `type TransferOpts struct { Reference, Notes string; Claim func(ctx context.Context, tx pgx.Tx) error }` (Claim = Einmal-Kennung wie bei `BookBatchWith`)
  - `func (s *Service) Transfer(ctx context.Context, items []TransferItem, userID string, opts TransferOpts) (transferID string, moves []*StockMovement, err error)`
  - `StockMovement.TransferID string` (`json:"transfer_id,omitempty"`)

- [ ] **Step 1: Migration** `249_stock_transfer_id`: `ALTER TABLE stock_movements ADD COLUMN IF NOT EXISTS transfer_id uuid;` und Index auf `transfer_id` (nur Zeilen mit Wert). Checksumme eintragen.
- [ ] **Step 2: Tests schreiben** (`-tags integration`, Labor-Datenbank):
  - `TestTransferBooksBothSides`: 5 an A, Umbuchen 3 A→B → A 2, B 3; zwei Bewegungen mit derselben `transfer_id`, Quelle Art `transfer` (Menge 3, vorher 5, nachher 2), Ziel Art `in` (Menge 3).
  - `TestTransferAllOrNothing`: zwei Positionen, die zweite mit mehr als vorhanden → Fehler mit Teilenummer, kein Bestand geändert, keine Bewegung.
  - `TestTransferCrossNoDeadlock`: parallele Umbuchungen desselben Teils A→B und B→A (je 50 Durchläufe in Goroutinen) → kein „deadlock detected“, Summe des Teils unverändert.
  - `TestTransferRejects`: gleicher Quell- und Zielort; Ort in offener Inventur (Quelle oder Ziel); Menge ≤ 0; mehr als 100 Positionen.
  - `TestTransferOnce`: zweiter Aufruf mit derselben Claim-Kennung bucht nichts.
- [ ] **Step 3: Tests laufen lassen** – rot (Funktion fehlt).
- [ ] **Step 4: `Service.Transfer` bauen**: eine Transaktion; Claim zuerst; Inventursperre geteilt (`lockStocktakeShared`) und Prüfung „Ort in offener Inventur“ für **alle** Quell- und Zielorte; Positionen in Schritte zerlegen (Abgang an der Quelle mit `NoNegative`, Zugang am Ziel), **alle Schritte nach (Teil, Ort) sortiert** buchen (gleiche Sperrreihenfolge wie `BookBatch`); eine `transfer_id` (`pdh_uuid_v7()`) für alle Schritte der Buchung.
- [ ] **Step 5: Schnittstelle**: `POST /api/v1/inventory/book` mit `type: "transfer"` verlangt `to_storage_node_id` (sonst 400 „Umbuchen braucht einen Ziel-Lagerort“) und bucht über `Transfer`. `InventoryBookAllowed`: Art `transfer` braucht `inventory.book` in der Abteilung von Quelle **und** Ziel (bisher `inventory.correct` nur an der Quelle). Tests: ohne Ziel 400; Recht nur an der Quelle 403; Recht an beiden 201 und beide Bestände stimmen.
- [ ] **Step 6: Lagerbewegungen**: Filter „Umlagerung“ zeigt Zeilen mit `type = 'transfer' OR transfer_id IS NOT NULL`; die Zielseite heißt in der Spalte Art „Umlagerung (Zugang)“. Vorhandenen Listentest ergänzen.
- [ ] **Step 7: Tests grün, `go vet ./...`**, Commit „Umbuchen 0.82.103: Buchungskern mit beiden Seiten“.

### Task 2: Seite Umbuchen

**Files:**
- Create: `internal/web/stock_transfer.go`, Vorlage nach dem Muster von „Material buchen“, Skript `web/static/ui/pdh-transfer.js` (oder Erweiterung von `pdh-book.js`, wenn das weniger doppelt ist – im Bericht begründen)
- Modify: `internal/web/handler.go` (Routen), `internal/web/perm_gate.go`, `internal/web/nav.go`, `internal/web/nav_areas.go`, `internal/web/page_templates.go`, `internal/web/page_actions.go`, `internal/web/stock_ribbon.go` (Taste „Umbuchen“ mit `Href` `/inventory/transfer?teil=…&loc=…`), `internal/web/stock_rights.go`/`stock_types.go` (`acts.Transfer`), `web/templates/help.gohtml`, `web/i18n/*.json`
- Test: `internal/web/stock_transfer_test.go`, `internal/web/stock_transfer_integration_test.go`

**Interfaces:**
- Consumes: `inventory.Service.Transfer`, `TransferItem`, `TransferOpts` (Aufgabe 1); aus `material_book.go`: `bookTerminalFor`, `systemBookOK`, `newBookOnce`, `bookOnceClaimTx`, `MaterialBookPartWeb` (Teilesuche mit Bestand je Ort), `bookOwnQR`, `bookAllowedAt`.
- Produces: `GET /inventory/transfer` (Vorbelegung `?teil=…&loc=…`), `POST /inventory/transfer`; Seitenkennung `inventory-transfer`.

- [ ] **Step 1: Tests schreiben**:
  - Seite rendert im neuen und klassischen Rahmen (Vorlage Aktion, keine doppelte Überschrift); Vorbelegung aus `?teil=&loc=` erscheint als Position mit Quellort.
  - `POST` mit zwei Positionen bucht (Bestände stimmen, eine `transfer_id`), Rückmeldung nennt die Zahl der Positionen.
  - Ohne `inventory.book` am Ziel (Abteilung) → Ablehnung mit Meldung, nichts gebucht.
  - Doppelt abgesendet (gleiche Einmal-Kennung) → „Diese Buchung wurde schon ausgeführt.“
  - Terminal: mit Schalter „Material buchen“ und Karte erlaubt, Buchender = Person der Karte; ohne Schalter abgelehnt.
  - Taste „Umbuchen“ im Band „Buchen“ führt auf `/inventory/transfer` mit `teil`/`loc` der Auswahl; ohne Recht ausgegraut mit Grund.
- [ ] **Step 2: Tests laufen lassen** – rot.
- [ ] **Step 3: Seite bauen**: oben „Von Lagerort“ und „Nach Lagerort“ (Auswahl mit Pfad, nur Orte, an denen gebucht werden darf), darunter Positionen (Scan oder Suche; je Zeile Teil, verfügbarer Bestand am Quellort, Menge); Knopf „Umbuchen“; Menüband Gruppe „Aktion“ mit Umbuchen/Abbrechen wie bei `inventory-book` (`page_actions.go`). Ein Etiketten-QR setzt Teil und – wenn leer – den Quellort.
- [ ] **Step 4: Handbuch**: Kapitel „Ersatzteile“ (`id="inventory"`) bekommt „So geht's: Umbuchen“, `data-pages` um `inventory-transfer` ergänzen.
- [ ] **Step 5: Tests grün, `go vet ./...`**, Commit „Umbuchen 0.82.103: Seite Umbuchen“.

### Task 3: Inventur-Kern härten

**Files:**
- Modify: `internal/modules/inventory/stocktake.go`, `internal/web/stock_rights.go` (`InventoryStocktakeBookAllowed`), `cmd/server/main.go` (nur falls sich die Verdrahtung ändert), `internal/web/perm_gate.go` (Lesewege der Schnittstelle)
- Test: `internal/modules/inventory/stocktake_test.go` (Integration), `internal/web/stock_rights_integration_test.go`

**Interfaces:**
- Produces:
  - `func (r *Repository) BookStocktakeSessionChecked(ctx context.Context, sessionID, userID string, check func([]PartAtNode) error) error` – eine Transaktion: Sitzung `FOR UPDATE`, Status offen, alle Zeilen gezählt, Zeilen gesperrt gelesen, `check` mit den Paaren der Zeilen mit Differenz, dann alle Inventurbuchungen (nach Teil und Ort sortiert) und Status `booked` – ganz oder gar nicht.
  - `func (r *Repository) AddStocktakeItem(ctx context.Context, sessionID, storageNodeID, partID string) (*StocktakeItem, error)` – Teil an einem Ort der Inventur ergänzen (Soll 0); nur bei offener Sitzung, Ort gehört zur Sitzung, Teil an diesem Ort noch nicht in der Liste.
  - `var ErrStocktakeClosed`; `SubmitCounts` lehnt damit ab, wenn die Sitzung nicht offen ist, und prüft jede Menge mit `checkQty` und ≥ 0.
  - `Service`-Gegenstücke `BookStocktakeChecked`, `AddStocktakeItem`.

- [ ] **Step 1: Tests schreiben**:
  - `TestStocktakeBookOnce`: zwei gleichzeitige Buchungen derselben Sitzung → eine erfolgreich, die andere „inventur ist nicht mehr offen“; je Differenz genau eine Bewegung.
  - `TestStocktakeBookAllOrNothing`: `check` liefert Fehler → keine Bewegung, Sitzung bleibt offen.
  - `TestStocktakeCountClosed`: Zählen nach Buchen und nach Abbrechen → `ErrStocktakeClosed`, Zeilen unverändert; negative Menge abgelehnt.
  - `TestStocktakeAddItem`: Teil an einem Ort der Sitzung ergänzen → Zeile mit Soll 0; fremder Ort, geschlossene Sitzung, doppeltes Teil am Ort → abgelehnt.
  - Rechte (Web, Integration): `InventoryStocktakeBookAllowed` verlangt `inventory.correct` **und** `inventory.book` je Zeile mit Differenz in der Abteilung des Orts; Person mit nur `inventory.book` → 403; `GET /api/v1/inventory/stocktake/{id}` und die Liste offener Inventuren zeigen nur Sitzungen, für deren Orte die Person `inventory.book` hat (fremde → 404 bzw. nicht in der Liste).
- [ ] **Step 2: Tests laufen lassen** – rot.
- [ ] **Step 3: Kern umbauen**: `BookStocktakeSessionChecked` wie oben; die Buchungen laufen über die Buchungsfunktion innerhalb der Transaktion (nicht `BookMovement` mit eigener Transaktion). `Handler.BookStocktake` ruft die geprüfte Fassung mit `StocktakeBookAllowed` als `check` (Fehler → 403 mit Text); die Prüfung vor dem Buchen ohne Sperre entfällt. `GetStocktake` prüft wie `sessionAllowed`; `ListOpenStocktakes` filtert je Sitzung mit derselben Regel. Neue Schnittstelle `POST /api/v1/inventory/stocktake/{id}/items` (Teil ergänzen, Regel wie Zählen).
- [ ] **Step 4: Tests grün, `go vet ./...`**, Commit „Inventur 0.82.103: Buchen in einer Transaktion, Zählen nur offen, Rechte“.

### Task 4: Seite Inventur

**Files:**
- Create: `internal/web/stock_stocktake.go`, Vorlage der Seiten, `web/static/ui/pdh-stocktake.js`
- Modify: `internal/web/handler.go`, `internal/web/perm_gate.go`, `internal/web/nav.go`, `internal/web/nav_areas.go`, `internal/web/page_templates.go`, `internal/web/page_actions.go`, `internal/web/stock_ribbon.go` (Taste „Inventur“ im neuen Rahmen → `/inventory/stocktake`, klassisch bleibt das Fenster), `web/templates/help.gohtml`, `web/i18n/*.json`
- Test: `internal/web/stock_stocktake_test.go`, `internal/web/stock_stocktake_integration_test.go`

**Interfaces:**
- Consumes: Aufgabe 3 (`BookStocktakeChecked`, `AddStocktakeItem`, `SubmitCounts`, `CreateStocktake`, `CancelStocktake`), `InventoryStocktakeAllowed`, `InventoryStocktakeBookAllowed`.
- Produces: `GET /inventory/stocktake` (offene Inventuren, die man sehen darf, + „Neue Inventur“), `POST /inventory/stocktake` (anlegen: ein Lagerort samt Unterorten, `from = to = Ort`), `GET /inventory/stocktake/{id}` (Zählliste), `POST /inventory/stocktake/{id}/counts` (Zwischenstand), `POST /inventory/stocktake/{id}/items` (Teil ergänzen), `POST /inventory/stocktake/{id}/book`, `POST /inventory/stocktake/{id}/cancel`; Seitenkennung `inventory-stocktake`.

- [ ] **Step 1: Tests schreiben**:
  - Übersicht zeigt nur erlaubte offene Inventuren; „Neue Inventur“ mit einem Lagerort legt die Sitzung an und leitet auf die Zählliste.
  - Zählliste: Zeilen nach Lagerort (Pfad) gruppiert, Spalten Teil, Soll, Ist (Eingabe), Differenz; Zwischenstand speichern und neu laden zeigt die Werte (eine zweite Person sieht sie, „gezählt von“).
  - „Buchen“: ohne `inventory.correct` ausgegraut mit Grund und Server 403; mit Recht und allen Zeilen gezählt → Differenzen gebucht, Sitzung „gebucht“, Rückmeldung mit Zahl der Korrekturen; nicht alle gezählt → Meldung, nichts gebucht.
  - „Abbrechen“ (mit Nachfrage) gibt die Orte frei.
  - Menüband: im neuen Rahmen führt „Inventur“ auf `/inventory/stocktake`; klassischer Rahmen unverändert (vorhandene Tests der Ersatzteilliste).
- [ ] **Step 2: Tests laufen lassen** – rot.
- [ ] **Step 3: Seiten bauen**: Zählliste mit Scanfeld oben (Scan eines Teils springt auf dessen Zeile am gewählten Ort bzw. bietet „Teil ergänzen“, wenn es dort fehlt), Differenz farbig über `--ok`/`--warn`/`--err`, Fortschritt „x von y gezählt“; Speichern ohne Seitenwechsel; Buchen und Abbrechen im Menüband Gruppe „Aktion“ (`page_actions.go`). Am Handy (390 px) Zeilen untereinander statt breiter Tabelle.
- [ ] **Step 4: Handbuch**: dort, wo heute die Inventur beschrieben ist, „So geht's: Inventur“ (anlegen, zählen, zweite Person, buchen mit Recht Bestandskorrektur, abbrechen); `data-pages` um `inventory-stocktake` ergänzen; den Text zum Inventur-Fenster auf den klassischen Rahmen beschränken.
- [ ] **Step 5: Tests grün, `go vet ./...`**, Commit „Inventur 0.82.103: Seiten Inventur“.

### Task 5: Kleinkram, Version, Abschluss

**Files:**
- Modify: `web/templates/widgets/infra_records.gohtml` (bzw. dessen CSS in `web/static/ui/`), `web/templates/help.gohtml` (Abschnitt `id="archiv"`), `VERSION`, `CHANGELOG.md`, `AGENTS.md`

- [ ] **Step 1: Reiter „Vorgänge“ an der Anlage bei 390 px**: Zeilen untereinander (wie andere Listen am Handy), nichts abgeschnitten; vorhandenen Render-Test um die Regel für schmale Breite ergänzen.
- [ ] **Step 2: Handbuch Archiv**: den Satz „Sofort archivieren geht mit der Taste Archivieren, …“ berichtigen – die Taste „Archivieren“ gibt es seit 01.10.2026 in keinem Rahmen mehr (es gab sie ab 20.05.2026; die Route `/records/{art}/{id}/archive` ist geblieben); sofort archiviert wird beim Verwerfen im Leitstand und beim Verwerfen einer Aufgabe. Die Taste kommt nicht zurück (Anwender 03.12.2026: „Lassen wir so“) – nur den Text berichtigen.
- [ ] **Step 3: Version und Änderungsprotokoll**: `VERSION` 0.82.103; Eintrag mit `### Neu` (Seite Umbuchen; Seite Inventur), `### Geändert` (Umbuchen über die Schnittstelle bucht am Ziel zu und verlangt einen Ziel-Lagerort; Inventur buchen verlangt das Recht Bestandskorrektur), `### Behoben` (Umlagerung über die Schnittstelle buchte nur ab; Inventur konnte doppelt oder halb gebucht und nach dem Buchen weiter gezählt werden; Reiter „Vorgänge“ am Handy; Handbuchsatz zum Archivieren), `### Sicherheit` (Inventuren anderer Abteilungen nicht mehr über die Schnittstelle lesbar).
- [ ] **Step 4: Gesamtlauf**: `go vet ./...`, `go test ./...`, `go test -tags integration ./internal/web ./internal/modules/inventory ./pkg/database`; `TestChangelogMatchesVersion`, `TestHelp*`, `TestI18nCatalogsComplete`, `TestEveryPageExactlyOneTemplate`, `TestDetailPrintRoutesRegistered` grün.
- [ ] **Step 5: AGENTS.md**: neuer offener Punkt 47 „0.82.103 Umbuchen und Inventur“ mit Stand und offenen Prüfungen. Commit „Umbuchen/Inventur 0.82.103: Handbuch, Änderungsprotokoll, Version“.
