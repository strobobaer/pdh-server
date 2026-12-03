# Lager-Schnittstelle schützen, Materialauswahl am Vorgang (0.82.104) – Bauplan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Lagerdaten liest über die Schnittstelle nur, wer sie sehen darf; wer einen Vorgang bearbeitet, nimmt dort weiter Material, ohne das Lager lesen zu dürfen.

**Architecture:** Eine Regel „Material am Vorgang“ (`record_material.go`) entscheidet über Auswahl, Reservieren und Entfernen; die vier Vorgangsmodule rufen sie über Prüffunktionen aus dem Web (ohne Verdrahtung wird abgelehnt, wie `InventoryBookAllowed`). Die Lesewege von `inventory` und `storage` bekommen Prüf- und Filterfunktionen auf derselben Grundlage wie die Lagerseiten (`stock_scope.go`). Ein gemeinsames Skript ersetzt die vier Materialfenster.

**Tech Stack:** Go, PostgreSQL (pgx), chi, html/template + htmx, Skripte in `web/static/ui/`, Skripttests mit Node.

**Spec:** `docs/superpowers/specs/2026-12-03-material-sicht-design.md` (vom Anwender am 03.12.2026 bestätigt). Nummern wie „Entwurf 3“ meinen seine Abschnitte.

## Global Constraints

- Version **0.82.104**; keine Migration, kein neues Recht.
- **Auswahl und Reservieren am Vorgang** erlaubt, wenn (Bearbeiten-Recht der Art in der Abteilung des Vorgangs **oder** beteiligt nach `recordInvolved` **oder** `completionInvolved` **oder** gültiges Token `board-complete` für genau diesen Vorgang) **und** die Person kein Betrachter (`viewer`) ist **und** sie den Vorgang sehen darf **und** er offen ist. Entfernen: dieselbe Regel, auch an erledigten, nicht an archivierten Vorgängen. Bei einem Token zählt die Person im Token, nie das Gerät.
- **Orte der Auswahl:** Bestand > 0 und (Ort ohne wirksame Abteilung – immer; **oder** wirksame Abteilung des Orts in D; **oder** `bookAllowedAt(r, "inventory.book", teil, ort)`). D = Abteilungen des Vorgangs (`recordDepartmentsErr`) und `users.department_id` der Person, jeweils mit allen Unter- **und** allen übergeordneten Abteilungen, keine Nachbarn. Ein Vorgang ohne Abteilung und eine Person ohne Abteilung tragen nichts zu D bei. Diese Regel gilt nur hier.
- **Felder der Auswahl:** `id`, `number`, `name`, `unit`, `locs[] {id, path, qty}` – sonst nichts (keine Preise). Suche ab 2 Zeichen in Nummer, Name, EAN, Herstellernummer; höchstens 20 Treffer.
- **Lesewege** `/api/v1/inventory…`, `/api/v1/storage…` (GET, außer Inventur): eines aus `inventoryPagePerms`, sonst 403; Abteilungen wie auf den Seiten (`stockScopeFor`, `stockPartVisibleSQL`, `stockNodeVisibleSQL`); fremd oder unbekannt → 404, gleicher Text. Feldnamen der Antworten bleiben.
- Ladefehler bei Rechten, Abteilungen oder Personen heißen nie „erlaubt“ und nie „alles“ (500 bzw. nichts); Angemeldete an der Schnittstelle über `stockAPIReq`.
- Texte wörtlich: „Aus diesem Lagerort darfst du für diesen Vorgang kein Material nehmen.“ · „Der Vorgang ist schon erledigt. Zum Nachtragen von Material bitte wieder öffnen.“ · „Kein Teil mit Bestand gefunden, das du hier nehmen darfst.“ · „Lagerort einer anderen Abteilung“.
- Namen, Pfade und Kennungen von Lagerorten, Teilen und Titel von Vorgängen, die die Person nicht sehen darf, erscheinen nirgends (HTML, data-Attribute, JSON, Meldungen, Export, Suche als Trefferhinweis).
- Oberfläche: Farben, Abstände, Ecken nur aus `tokens.css`; keine Vorlagen-Syntax in `web/static/ui/`; Skripttexte über `pdhT` mit Eintrag in `pdh-boot`; neue Texte in `web/i18n/{en,ro,tr,mk}.json`. Fremde Texte im Skript nur über `textContent`.
- Klassischer Rahmen bleibt bis auf das Materialfenster unverändert; Goldens `classic_work_*` nur dafür neu, mit Begründung im Commit.
- Handbuch und `CHANGELOG.md` mitpflegen (AGENTS.md).

## Review Focus

1. **Rolle ohne Lager-Recht** (Manager, Techniker, Werker) nimmt Material an jeder der vier Arten, im Assistenten, am Leitstand mit Karte und mit gewählter Person und am Anlagenterminal und schließt ab – Tests in Aufgaben 1 und 2.
2. **Herrenloser Vorgang** und **Bearbeiten-Recht nur in einer anderen Abteilung**: Wer den Assistenten öffnen darf, scheitert nicht mehr beim Reservieren – Test in Aufgabe 1.
3. **Abteilungsbaum:** „Elektro“ unter „Instandhaltung“ nimmt aus dem Lager „Instandhaltung“, nicht aus „Schlosserei“ – Test in Aufgabe 1.
4. **Token eines Vorgangs** liest weder die ganzen Listen noch die Auswahl eines anderen Vorgangs und entfernt dort nichts – Tests in Aufgaben 1 und 3.
5. **Alte Bewegungen** mit roher Kennung oder Titel im Text: Der Titel eines fremden Vorgangs erscheint nirgends, der eines eigenen ist aufgelöst – Test in Aufgabe 4.

---

### Task 1: Regel „Material am Vorgang“ am Server

**Files:**
- Create: `internal/web/record_material.go`
- Modify: `internal/modules/faults/pending_parts.go`, `internal/modules/tickets/resolve.go`, `internal/modules/tasks/resolve.go` + `service_handler.go`, `internal/modules/maintenance/{api.go,repo_tasks.go,service.go}`, `internal/web/perm_gate.go`, `internal/web/reservations.go`, `pkg/middleware/middleware.go`, `cmd/server/main.go`
- Test: `internal/web/record_material_integration_test.go`, `internal/web/global_dashboard_complete_test.go`, Tests der Module

**Interfaces:**
- Consumes: `completionKinds`, `completionInvolved`, `recordInvolved`, `recordInScopeErr`, `recordDepartmentsErr`, `bookAllowedAt`, `stockAPIReq`, `bookOwnQR`, `bookingRefKinds[].Open`.
- Produces:
  - `type MaterialAction int` mit `MaterialPick`, `MaterialReserve`, `MaterialRemove`
  - `func (h *Handler) materialAccess(r *http.Request, typ, id string, act MaterialAction) (req *http.Request, code int, msg string)` – `typ` wie in `completionKinds` (`ticket`, `fault`, `task`, `maintenance`); `code` 0 = erlaubt
  - `func (h *Handler) MaterialAllowed(typ string) func(r *http.Request, id, partID, nodeID string) (int, string)` – für die Module beim Reservieren (mit Teil und Ort) und Entfernen (beide leer)
  - Route `GET /api/v1/material/{type}/{id}?q=…|code=…|part=…` → `{"success":true,"data":[{id,number,name,unit,locs:[{id,path,qty}],loc?}]}` (`loc` = Lagerort aus dem Etikett, nur wenn er in `locs` steht)
  - Feld `PendingPartAllowed func(r *http.Request, id, partID, nodeID string) (int, string)` an den vier Handlern; nil → 503
  - `DeletePendingPart(ctx, recordID, itemID)` in allen vier Modulen

- [ ] **Step 1: Tests schreiben** (Integration über die echte Kette aus Gate, `APIDepartmentScope`, `middleware.Auth`):
  - `TestMaterialPickWithoutStockRight`: Techniker ohne Lager-Recht, vier Arten: Auswahl 200 mit genau den Feldern aus den Vorgaben, Reservieren 201, Entfernen 200.
  - `TestMaterialDepartments`: Baum Instandhaltung › (Elektro, Schlosserei), Produktion › Montage. Person Elektro, Vorgang an Anlage in Montage: Orte ohne Abteilung, Instandhaltung, Elektro, Produktion, Montage ja; Schlosserei nein (Auswahl und Reservieren mit Kennung → 403 mit Text). Ort ohne Abteilung mit Teil einer Schlosserei-Anlage ja. Person mit `inventory.book` in Schlosserei: ja.
  - `TestMaterialActors`: herrenloser Vorgang ohne Bearbeiten-Recht ja; Bearbeiten-Recht nur in anderer Abteilung, aber zugewiesen ja; Betrachter als Melder nein (403); Unbeteiligter ohne Recht nein; nicht sichtbarer Vorgang nein, gleiche Antwort wie unbekannter.
  - `TestMaterialState`: erledigt → Auswahl und Reservieren 409 mit Text, Entfernen geht; archiviert → alles gesperrt (423 wie heute).
  - `TestMaterialToken`: Token Karte und Namensauswahl am Leitstand, Token vom Terminal: Auswahl, Reservieren, Entfernen am eigenen Vorgang ja (auch ohne Rollenrecht der Person), an einem anderen nein.
  - `TestPendingPartForeignRecord`: `DELETE …/{eigener}/pending-parts/{Eintrag eines anderen}` → 404 in allen vier Modulen, Eintrag und Bestand unverändert.
  - `TestMaterialFailClosed`: Prüffunktion nicht verdrahtet → 503; Abteilungen nicht ladbar → 500, nichts reserviert.
- [ ] **Step 2: Tests laufen lassen** – rot.
- [ ] **Step 3: Regel und Auswahl bauen** (`record_material.go`): Abteilungen einmal je Anfrage mit einer rekursiven Abfrage (auf und ab, Tiefe 50 wie `deptScopeFor`); Teile und Orte in höchstens zwei Abfragen, Pfade nur aus sichtbaren Namen (eine Ausprägung von `loadStockPaths` für diese Ortsmenge, kein zweiter Pfadbau).
- [ ] **Step 4: Module und Sperre umstellen**: Die Gate-Regeln (`perm_gate.go` ~333, 338, 349, 352) geben `pending-parts` frei und überlassen es der Prüffunktion; der Wächter, der Schreibwege ohne Gate-Regel meldet, bekommt einen begründeten Eintrag. `ScopedTokenAllows` erlaubt zusätzlich `GET /api/v1/material/<typ>/<id>` des eigenen Vorgangs (die ganzen Listen fallen erst in Aufgabe 3 weg). `ReservationReturnWeb` an Vorgängen nutzt `materialAccess(…, MaterialRemove)`, an Anlagen wie bisher.
- [ ] **Step 5: Tests grün, `go vet ./...`**, Commit „Material am Vorgang 0.82.104: eine Regel für Auswahl, Reservieren, Entfernen“.

### Task 2: Ein Materialfenster für alle Stellen

**Files:**
- Create: `web/static/ui/pdh-material.js`, `internal/web/testdata/material_dom.js`
- Modify: `web/templates/widgets/work_board.gohtml` (`work-part-dialog`), `web/templates/{fault,ticket,task}_detail.gohtml`, `web/templates/widgets/completion_wizard.gohtml`, `web/templates/widgets/frame_shared.gohtml` (`pdh-boot`, Einbindung), `web/static/ui/pdh.css`, `web/i18n/*.json`, `web/templates/help.gohtml`, Goldens `classic_work_*`
- Test: `internal/web/material_script_test.go` (Node-Muster wie `TestStocktakeScriptBehaviour`), vorhandene Rendertests

**Interfaces:**
- Consumes: `GET /api/v1/material/{type}/{id}` und `…/pending-parts` aus Aufgabe 1.
- Produces: `window.pdhMaterial(root, {type, id, fetch, onDone})` – bindet ein Suchfeld, Trefferliste, Auswahl „Lagerort“, Menge und Meldung unter `root` (Elemente über `data-mat="q|hits|loc|qty|msg|sel"`); `fetch` = Anfragefunktion des Aufrufers (Token des Assistenten).

- [ ] **Step 1: Skripttests schreiben** (`TestMaterialScriptBehaviour`): Suche erst ab zwei Zeichen und entprellt, veraltete Antwort überschreibt neuere nicht; ein Ort → vorgewählt, mehrere → Auswahl mit Menge; Etikett mit Ort wählt ihn; kein Treffer → Text aus den Vorgaben; Ablehnung beim Reservieren zeigt den Servertext und behält die Eingaben; Doppelklick reserviert einmal; Dezimalmenge mit Komma und Punkt; Teilename mit `<img onerror>` bleibt Text; anderer Vorgang im Assistenten leert die Auswahl.
- [ ] **Step 2: Tests laufen lassen** – rot.
- [ ] **Step 3: Skript bauen und die vier Fassungen ersetzen**: `loadFaultPartsCache`, `loadStorageFlatOptions` und ihre Gegenstücke in Ticket, Aufgabe und Assistent entfallen; keine Seite außer dem klassischen Inventur-Fenster ruft noch `/api/v1/inventory/` oder `/api/v1/storage/` auf (Wächter `TestNoPartListInRecordPages`). Der Knopf „Ersatzteil reservieren“ fehlt an erledigten Vorgängen. Wartung: gleiche Stelle im Assistenten, sonst wie heute.
- [ ] **Step 4: Handbuch**: Abschnitte zu Material an Störung, Ticket, Aufgabe, Wartung und im Assistenten: welche Teile und Lagerorte erscheinen, was bei erledigten Vorgängen gilt.
- [ ] **Step 5: Tests grün, im Browser ansehen** (Detailseiten, Assistent, Leitstand mit Namensauswahl, Anlagenterminal; beide Rahmen, Fiori/Fluent, hell/dunkel, 390/1366 px), Commit „Material am Vorgang 0.82.104: ein Fenster für alle Stellen“.

### Task 3: Lesewege der Schnittstelle

**Files:**
- Create: `internal/web/stock_api_read.go`
- Modify: `internal/modules/inventory/{inventory.go,field_sets.go,field_set_multi.go}`, `internal/core/storage/storage.go`, `pkg/middleware/middleware.go`, `cmd/server/main.go`, `web/templates/help.gohtml`
- Test: `internal/web/stock_api_read_integration_test.go`, `internal/web/global_dashboard_complete_test.go`

**Interfaces:**
- Produces: an `inventory.Handler` und `storage.Handler` je ein Feld `Sight`, das je Anfrage eine Sicht liefert: `Sight func(r *http.Request) (Sight, int, string)` mit `type Sight struct { All bool; Depts []string }` im jeweiligen Paket; die Abfragen filtern in SQL (kein Filtern der fertigen JSON-Liste). nil → 503.
- `AssetAllowed func(r *http.Request, partID, oldInfra, newInfra string) (int, string)` an `inventory.Handler` für Anlegen und Ändern.

- [ ] **Step 1: Tests schreiben** (über die echte Kette):
  - Betrachter und Techniker ohne Lager-Recht: alle GET-Wege beider Module 403 (Tabelle aller Routen aus `Routes()`, damit neue Routen auffallen; Inventur-Wege ausgenommen).
  - Recht nur in Abteilung A: Liste, `low`, `stats`, Baum, Unterbaum, Kennzahlen nur Sichtbares; fremdes Teil, fremder Ort und unbekannte Kennung 404 mit gleichem Text, auch `/{id}/stock`, `/{id}/stock/{nodeID}`, `/{id}/movements`, Feldwerte.
  - Sichtbares Teil mit Bestand an fremdem Ort: Menge da, Name „Lagerort einer anderen Abteilung“, `storage_node_id` leer; ebenso in Bewegungen.
  - Sichtbarer Ort unter fremdem: `parent_id` = nächster sichtbarer Vorfahr oder leer, Ort hängt im Baum dort.
  - Feldnamen der Antworten für eine Person mit Recht überall unverändert (Vergleich der JSON-Schlüssel mit dem Stand vorher, als Golden).
  - Token `board-complete`: `/api/v1/inventory/` und `/api/v1/storage/` 403 (bestehende Testzeilen umdrehen).
  - `POST /api/v1/inventory` und `/{id}`: Anlage einer fremden Abteilung 403; fehlendes Feld lässt die Anlage; ausdrückliches Leeren nur mit Recht überall.
- [ ] **Step 2: Tests laufen lassen** – rot.
- [ ] **Step 3: Bauen.** Das klassische Inventur-Fenster und die klassische Ersatzteilliste arbeiten weiter (Integrationstest der Aufrufe mit `inventory.book` in einer Abteilung).
- [ ] **Step 4: Handbuch**: Absatz zur Schnittstelle (welches Recht, welche Abteilung, 403/404).
- [ ] **Step 5: Tests grün, `go vet ./...`**, Commit „Lager-Schnittstelle 0.82.104: Lesen nur mit Lager-Recht und in der eigenen Abteilung“.

### Task 4: Vorgänge in Bewegungen nur mit Sicht

**Files:**
- Create: `internal/web/movement_ref.go`
- Modify: `internal/web/stock_movements_list.go`, `internal/web/part_booking.go`, `internal/web/parts.go`, `internal/web/stock_brief.go`, `internal/web/storage_detail.go`, `internal/modules/inventory/inventory.go` (`GetMovements`), Vorlagen der Bewegungen
- Test: `internal/web/movement_ref_test.go`, `internal/web/movement_ref_integration_test.go`

**Interfaces:**
- Produces: `func movementRefText(reference, kindLabel, title string, visible bool) string` – ein Ort für die Anzeige: Vorgang sichtbar → „Reservierung · Störung: Titel“ statt roher Kennung, sonst nur die Art („Reservierung · Störung“); Text ohne Vorgangsbezug unverändert. Dazu die Regel `ref_ok` aus `stock_movements_list.go` als gemeinsamer SQL-Baustein `movesRefOKSQL`.

- [ ] **Step 1: Tests schreiben**: Tabelle der heute erzeugten Texte („Reservierung Störung <uuid>“, „Entnahme · Störung: Titel“, „Rückgabe · …“, „Störung <uuid>“ aus dem Abschluss, freier Text, „Rückbuchung Reservierung“) je sichtbar/nicht sichtbar, mit und ohne noch vorhandenen Vorgang, Bezug Anlage. Integration: Person ohne Sicht auf eine Störung sieht auf Lagerbewegungen, im CSV, auf Teileseite (Bewegungen, Reservierungen, Verwendung), Kurzansicht, Lagerort-Detail und an `/api/v1/inventory/{id}/movements` weder Titel noch Verweis; die Suche nach dem Titel findet die Zeile nicht; Person mit Sicht sieht den Titel.
- [ ] **Step 2: rot sehen, bauen, grün.** Keine Änderung gespeicherter Daten; neue Buchungen schreiben weiter den Text wie heute.
- [ ] **Step 3: Commit** „Lagerbewegungen 0.82.104: Vorgänge nur mit Sicht, Bezug mit Titel“.

### Task 5: Kleine Befunde aus 0.82.103

**Files:**
- Modify: `web/static/ui/frame.css`, `web/static/ui/pdh-frame.js` (Menüband), `internal/web/storage_edit.go`, `web/static/ui/pdh-app.js` (Statusleiste), Lagerseiten mit Kernmeldungen (`material_book.go`, `stock_transfer.go`, `stock_stocktake.go`)
- Test: vorhandene Rahmentests, `TestStatusErrorText` (Node-Muster), Tests der Lagerseiten

- [ ] **Step 1: Menüband**: Bänder und Suchfeld überdecken sich nicht; reicht der Platz nicht, schieben sich die Bänder im eigenen Bereich und das gewählte Band ist sichtbar. Messen im Browser an allen neun Bereichen bei 1024, 1180, 1280 und 1366 px mit 100, 120 und 130 % Größe (kein Band unter dem Suchfeld, Beschriftung des gewählten Bands ganz lesbar).
- [ ] **Step 2: Ablehnung als Text**: Lagerort löschen/deaktivieren/verschieben antwortet auf fetch und htmx so, dass die Statusleiste den Satz zeigt, nie HTML. Test über Accept/HX-Request.
- [ ] **Step 3: Statusleiste**: Bei einer Ablehnung (4xx mit JSON `error` oder Text) steht der Grund, der Balken ist nicht „100 %“ grün; ohne verwertbaren Text „Nicht ausgeführt (Fehler 409)“. Beide Rahmen; HTML-Antworten nie roh.
- [ ] **Step 4: Kernmeldungen** beginnen auf Lagerseiten groß (ein Helfer für die Anzeige, die Texte im Kern bleiben).
- [ ] **Step 5: Tests grün, Commit** „Kleine Befunde 0.82.104: Menüband, Statusleiste, Meldungen“.

### Task 6: Version, Änderungsprotokoll, Abschluss

**Files:**
- Modify: `VERSION`, `CHANGELOG.md`, `AGENTS.md`, `web/templates/help.gohtml` (Durchsicht), `README.md` (Abschnitte zu `/api/v1/inventory` und `/api/v1/storage`, ~279–290)

- [ ] **Step 1: `VERSION` 0.82.104** und Eintrag `## [0.82.104] – 2026-12-03`: `### Sicherheit` (Lesen der Lager-Schnittstelle nur mit Recht und Abteilung; Reservierungen fremder Vorgänge nicht mehr entfernbar; Material nur aus erlaubten Lagerorten; Vorgangstitel in Bewegungen; Anlage eines Teils über die Schnittstelle), `### Geändert` (Materialauswahl am Vorgang zeigt nur Teile mit Bestand und deren Orte; Betrachter reservieren nicht; erledigter Vorgang erst wieder öffnen; Fremdprogramme brauchen ein Lager-Recht), `### Behoben` (Assistent öffnen, aber nicht reservieren können; die kleinen Befunde).
- [ ] **Step 2: AGENTS.md**: Punkt 48 „0.82.104“, Punkte 44 und 47 bereinigen (Lesewege, `POST /api/v1/inventory/{id}`, kleine Befunde erledigt).
- [ ] **Step 3: Gesamtlauf**: `go vet ./...`, `go test ./...`, `go test -tags integration ./internal/web ./internal/modules/... ./internal/core/... ./pkg/...`; jeder rote Test zugeordnet.
- [ ] **Step 4: Commit** „Material-Sicht 0.82.104: Handbuch, Änderungsprotokoll, Version“.
