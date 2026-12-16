# Lesebereich „Meldungen des Vorgangs“ Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Ein gemeinsamer Baustein „Meldungen des Vorgangs“ (Maßnahmen, Ursache und Lösung, Kommentare, Chat, Verknüpfungen, Verlauf) mit Feld „Meldung ergänzen“, eingesetzt als Lesebereich der Vorgangsliste, im Board, an der Anlage und in den Kacheln von Startseite und Leitstand.

**Architecture:** Ein Server-Fragment `GET/POST /work/{kind}/{id}/feed` (`work_feed.go`, `widgets/work_feed.gohtml`) setzt die vorhandenen Bausteine wieder ein (`loadBlockRows`, `recordHistoryAll`, `linkChat`, `linkRecordsScoped`, Maßnahmen-/Kommentar-Dienste) statt neue Abfragen zu erfinden. Ein Browser-Skript `web/static/ui/pdh-feed.js` lädt das Fragment in einen Wirt (`data-feed-host`) und wird von `pdh-tree.js` (Liste), `pdh-board.js` (Board), der Anlagen-Vorgangsliste und den Listen-Widgets benutzt.

**Tech Stack:** Go, chi, pgx, html/template, htmx, Vanilla-JS (`web/static/ui/`), PostgreSQL.

**Spec:** `docs/superpowers/specs/2026-12-08-vorgang-lesebereich-design.md`

## Global Constraints

- Sprache: Oberfläche, Handbuch, CHANGELOG, Commit-Texte auf Deutsch; Commit-Nachricht über Datei mit `git commit -F`, keine Attribution-Zeilen.
- Version: keine Zahl im Plan festlegen; beim Merge die **nächste Korrekturversion** nach `git show origin/main:VERSION` nehmen (`VERSION` und oberster Eintrag in `CHANGELOG.md` gleichzeitig, `TestChangelogMatchesVersion`). Einträge unter `### Neu`.
- Migration: nur Aufgabe 1; Nummer = **nächste freie Nummer, zur Zeit nach `ls migrations | tail`** (bei Plan-Stand 262 belegt), erst beim Merge endgültig; danach in `migrations/checksums.txt` mit `PDH_MIGRATIONS_APPEND=1 go test ./pkg/database -run TestMigrationsFrozen`.
- Recht: **kein neues Recht**. Lesen wie Detailseite (`recordInScope`, `canViewRec`, `workKindViewOK`), Schreiben wie die vorhandenen Wege (`canWriteAction` = `hasPermRec(recordPerms[key][0], …)` oder `recordInvolved`); Datensatzbezogen immer `hasPermRec`, nie `hasPerm`. Graue Tasten mit Grund (`title`/`aria-label`).
- Schreibwege: `mirrorGate` (Spiegel, Wartung), archivierte Vorgänge 423 (wie `record_actions.go`), Fehlertexte nur über `database.UserError`/`errText`/`response.Fail`.
- Gestaltung: Farben/Abstände nur aus `web/static/ui/tokens.css` (`--ok/--warn/--err/--info/--muted`, `--sp-*`, `--r-*`); neues Token für Chat ebenda; Fiori und Fluent, hell und dunkel (Fluent: nur CSS über `html[data-style=…]`); neue Regeln nach `web/static/ui/` (nicht inline in `base.gohtml`, `TestBaseInlineBudget`); **keine Vorlagen-Syntax** in `web/static/ui/` (`TestUIFilesNoTemplateSyntax`), Texte über `pdhT("…")` mit Eintrag im `"t"`-Teil von `pdh-boot` in `base.gohtml`; `TestColorLiteralsRatchet` darf nicht steigen.
- Rahmen: Der klassische Rahmen bleibt unverändert (`TestClassicWorkContentUnchanged`, Goldens `testdata/classic_work_*.golden` dürfen sich nicht ändern); der neue Rahmen (`frame.gohtml`) muss weiter Neu-anlegen- und Fertigstellen-Assistent enthalten (`TestFrameHasWizards`, `id="crw"`, `id="cw"`, `pdhComplete`). Keine neuen Knöpfe in der Kopfzeile.
- Übersetzungen: jeder neue sichtbare Text in `t`-Vorlagen und Katalogen en/ro/tr/mk (`TestI18nCatalogsComplete`).
- Handbuch: `web/templates/help.gohtml` (Kapitel Vorgänge, Board, Startseite, Anlagen) und passende Skizze in `web/templates/widgets/help_figures.gohtml`; `TestHelpCoversAllPages`, `TestHelpChaptersMatch` grün.
- Seiten/Routen: neue Routen ins Register der Seitenvorlagen (`TestEveryPageExactlyOneTemplate`, `TestDetailPrintRoutesRegistered`) – das Fragment ist eine Aktion zu `Vorgang`, nicht eine Seite; falls der Test es verlangt, in `pageExtraUses` eintragen.
- Tests: `go vet ./...`, `go test ./...` in Git Bash mit Labor-Datenbank; Integrationstests mit `-tags integration`. Vor dem Merge `git fetch origin main`, mergen, Dopplungen/Migrationsnummern/Version prüfen (AGENTS.md „Prüfung vor jedem Merge“).

## Festlegungen beim Planen (Empfehlung des Entwurfs)

- Ursache und Lösung gibt es nur bei Störung, Ticket, Aufgabe (nur dort die Spalten `root_cause`, `resolution`). Bei Wartung entfallen Abschnitt „Ursache und Lösung“ und die Arten Ursache/Lösung im Feld; Rüstzeiten haben keinen Baustein.
- Wartung heißt im Modul `maintenance_task` (`workKinds["maintenance"].Module`), Tabellen `maintenance_task_comments` (FK `task_id`) und `task_comments` (FK `task_id`).
- „Weitere laden“ je Abschnitt über `?sec=<abschnitt>&n=<anzahl>` (20, 40, …), kein Cursor.
- Umschaltpunkt Lesebereich/Aufklappen: `window.matchMedia('(min-width:1200px)')`, bei Wechsel Neuaufbau.
- Leitstand als Gast: kein Lesebereich und nie „Meldung ergänzen“, weil `/work/…/feed` Anmeldung verlangt (heute hat der Gast keine Sicht auf Vorgangsdetails); mit Kurzsitzung (Karte) wie ein angemeldeter Mensch.
- Die Frage „Vorgang jetzt beenden?“ ist ein kleiner Dialog im Baustein (Ja/Nein), nicht serverseitig; Ja ruft `pdhComplete(kind, id, onDone, {pre: …})` auf.

## Review Focus

- Vorgang einer fremden Abteilung / ohne Ansichtsrecht: `GET feed` liefert 404 (nicht 403, kein Inhaltsleck) – Test in Aufgabe 2.
- Chat-Nachricht aus Unterhaltung, in der die Person nicht Mitglied ist, erscheint nie – Test in Aufgabe 2.
- Verknüpfter Vorgang aus fremder Abteilung fehlt im Abschnitt – Test in Aufgabe 2.
- Meldung mit nur Leerzeichen, > 4000 Zeichen, doppeltes Absenden (zweimal „Hinzufügen“) legt nicht doppelt an (`request_once`/Sperre des Knopfs) – Test in Aufgabe 4.
- Ursache/Lösung gleichzeitig von zwei Personen ergänzt: beide Texte bleiben (Anhängen in einer SQL-Anweisung, kein Lesen-Ändern-Schreiben) – Test in Aufgabe 4.
- Archivierter oder erledigter Vorgang: kein Feld bzw. 423; Frage „beenden?“ entfällt – Test in Aufgabe 4/8.
- Klick auf eine andere Zeile, während das Fragment lädt: nur die zuletzt gewählte Antwort wird eingesetzt – Skripttest in Aufgabe 5.
- Text mit HTML/`<script>` in Kommentar, Chat, Verlauf wird escaped – Test in Aufgabe 3.

---

### Task 1: Kommentare für Aufgaben und Wartung

**Files:**
- Create: `migrations/<nächste freie Nummer>_work_comments.up.sql` (und `.down.sql`, falls das Verzeichnis sie sonst hat)
- Modify: `internal/web/record_comments.go` (`commentModules`, `commentModule`), `migrations/checksums.txt`
- Test: `internal/web/record_comments_work_test.go`, `pkg/database` (`TestMigrationsFrozen`)

**Interfaces:**
- Produces: Module `"task"` (`tasks`/`task_comments`/`task_id`) und `"maintenance_task"` (`maintenance_tasks`/`maintenance_task_comments`/`task_id`) in `commentModules`; neues Feld `commentModule.Write func(h *Handler, r *http.Request, id string) bool` (nil = wie bisher ohne Recht, Ticket/KVP/Störung); für die beiden neuen: `h.canWriteAction(r, key, id)`.

- [ ] **Step 1: Failing test** `TestCommentModulesTaskAndMaintenance`: POST `/records/comments/task/{id}` mit Person ohne `tasks.edit` und nicht beteiligt → 403; mit Recht → 200 und Eintrag in `task_comments`; GET zeigt ihn; dasselbe für `maintenance_task`. Archivierter Vorgang → 423 (wie `record_actions.go`).
- [ ] **Step 2:** `go test ./internal/web -run TestCommentModulesTaskAndMaintenance -tags integration` – FAIL (Modul unbekannt).
- [ ] **Step 3:** Migration: beide Tabellen gleich gebaut wie `fault_comments` (Migration 231: `id uuid PK DEFAULT pdh_uuid_v7()`, FK mit `ON DELETE CASCADE`, `user_id`, `text`, `created_at`, Index `(fk, created_at)`); Tabellen- und Spaltennamen genau wie oben. Kein Abgleich-Auslöser.
- [ ] **Step 4:** `commentModules` erweitern; `RecordCommentsAddWeb` ruft `cm.Write` (falls gesetzt) vor dem Eintragen und weist mit 403 „Dafür fehlt die Berechtigung.“ ab; Archivprüfung über die vorhandene Funktion von `blockRecord`/`archive`-Schreibschutz (wie `RecordActionsAddWeb`).
- [ ] **Step 5:** Test grün; `PDH_MIGRATIONS_APPEND=1 go test ./pkg/database -run TestMigrationsFrozen`; `go test ./pkg/database -run TestMigrationsFrozen` grün.
- [ ] **Step 6:** Commit „Kommentare für Aufgaben und Wartung“.

### Task 2: Datenmodell des Bausteins (`work_feed.go`)

**Files:**
- Create: `internal/web/work_feed.go`, `internal/web/work_feed_test.go`, `internal/web/work_feed_integration_test.go`

**Interfaces:**
- Produces:
  - `type feedEntry struct{ Kind, Text, When, Who, URL string; At time.Time }` (Kind ∈ `action|cause|comment|chat|link|history`).
  - `type feedSection struct{ Key, Title string; Total int; Entries []feedEntry; MoreURL string }`.
  - `type workFeedData struct{ workPeekData; Lang string; Sections []feedSection; CanWrite bool; Kinds []feedWriteKind; CanComplete bool; Archived bool }` mit `Language() string`.
  - `func (h *Handler) loadWorkFeed(r *http.Request, k workKind, id string, n map[string]int) (workFeedData, error)` – prüft Sicht wie `WorkBrief` (`recordInScope`, `canViewRec`, `workKindViewOK`) und gibt `errFeedNotFound` zurück, wenn nicht sichtbar.
  - `const feedStep = 20`.
- Consumes: `workActionTables`, `commentModules` (Task 1), `h.recordHistoryAll`, `h.linkChat`, `h.linkRecordsScoped`, `workPeekRow`.

- [ ] **Step 1: Failing tests** (Integration): `TestLoadWorkFeedSections` – Störung mit 25 Maßnahmen, 2 Kommentaren, Ursache „A“ → Abschnitt Maßnahmen `Total 25`, 20 Einträge, `MoreURL` gesetzt, neueste zuerst; `TestLoadWorkFeedHidden` – Vorgang in fremder Abteilung → `errFeedNotFound`; `TestLoadWorkFeedChatMembersOnly` – Nachricht aus fremder Unterhaltung fehlt; `TestLoadWorkFeedLinksScoped` – verknüpfter Vorgang fremder Abteilung fehlt.
- [ ] **Step 2:** Tests laufen und scheitern (`loadWorkFeed` fehlt).
- [ ] **Step 3:** Implementiere `loadWorkFeed`: je Abschnitt eine Abfrage mit `LIMIT n+1`-Technik für `MoreURL` (`…/feed?sec=<key>&n=<n+feedStep>`); Ursache/Lösung aus `root_cause`/`resolution` als je ein Eintrag (Zeilen mit „Datum Name:“ werden in Einträge zerlegt, Trennzeile siehe Aufgabe 4); Chat über `linkChat`, Verknüpfungen über `linkRecordsScoped`, Verlauf über `recordHistoryAll` und `historyLabel`. Wartung: kein Abschnitt „Ursache und Lösung“.
- [ ] **Step 4:** Tests grün, `go vet ./internal/web`.
- [ ] **Step 5:** Commit „Baustein Meldungen: Datenmodell“.

### Task 3: Fragment, Vorlage, Tokens, Route

**Files:**
- Create: `web/templates/widgets/work_feed.gohtml`, `web/static/ui/pdh-feed.css`-Regeln (oder Abschnitt in `pdh.css`, je nach Bestand, jedenfalls unter `web/static/ui/`)
- Modify: `internal/web/work_feed.go` (`WorkFeed`), `internal/web/handler.go` (neben Zeile `r.Get("/work/{kind}/{id}/brief", …)`), `web/static/ui/tokens.css` (Token `--chat` bzw. vorhandenes Token nehmen, wenn eines passt), Seitenvorlagen-Register
- Test: `internal/web/work_feed_render_test.go`

**Interfaces:**
- Produces: `func (h *Handler) WorkFeed(w http.ResponseWriter, r *http.Request)` für `GET /work/{kind}/{id}/feed[?sec=&n=]`; Vorlage `wa-feed` (Wurzelelement `<div class="wa-feed" data-wa-feed-for="{{id}}" data-wa-feed-kind="{{kind}}">`), Schilder `.wa-tag.t-action|cause|comment|chat|link|history`.
- Consumes: `loadWorkFeed`, `renderFragment`, `h.movedWorkRedirect(w, r, k.Module, id, "feed")`.

- [ ] **Step 1: Failing tests:** `TestWorkFeedRender` (Kopf mit Status/Priorität/Anlage/Zuständig/Termin/Beschreibung; Abschnitte untereinander in Reihenfolge Maßnahmen, Ursache und Lösung, Kommentare, Chat, Verknüpfungen, Verlauf; leere Abschnitte „keine“; „Weitere laden“ bei `MoreURL`); `TestWorkFeedEscapes` (`<script>` in Kommentar erscheint als `&lt;script&gt;`); `TestWorkFeedTokensOnly` (CSS der Schilder enthält nur `var(--…)`, keine `#`-Farben); Route 404 für unbekannte Art/ungültige UUID und für unsichtbaren Vorgang.
- [ ] **Step 2:** Tests scheitern.
- [ ] **Step 3:** Handler wie `WorkBrief` aufbauen (404-Muster, `Cache-Control: no-store`); `?sec=` liefert nur den einen Abschnitt (Fragment `wa-feed-section`), damit „Weitere laden“ per htmx `hx-swap="outerHTML"` ersetzt. Texte mit `{{t "…"}}`. Schilderfarben: Maßnahme `--ok`, Ursache/Lösung `--warn`, Kommentar `--info`, Störmeldung/Verknüpfung `--err`, Verlauf `--muted`, Chat neues Token in `tokens.css` mit Werten für Fiori/Fluent hell/dunkel.
- [ ] **Step 4:** Tests grün; `go test ./internal/web -run 'TestColorLiteralsRatchet|TestUIFilesNoTemplateSyntax|TestBaseInlineBudget|TestEveryPageExactlyOneTemplate|TestI18nCatalogsComplete'` grün (Kataloge en/ro/tr/mk ergänzen).
- [ ] **Step 5:** Commit „Baustein Meldungen: Fragment und Gestaltung“.

### Task 4: „Meldung ergänzen“ (POST)

**Files:**
- Create: `internal/web/work_feed_write.go`, `internal/web/work_feed_write_integration_test.go`
- Modify: `internal/web/handler.go` (`r.Post("/work/{kind}/{id}/feed", h.WorkFeedAdd)`), `internal/web/perm_gate.go` falls `gateRules` die Route kennen muss, `web/templates/widgets/work_feed.gohtml` (Eingabezeile)

**Interfaces:**
- Produces: `func (h *Handler) WorkFeedAdd(w, r)`; Formularfelder `art` (`comment|action|cause|solution`) und `text`; `func appendFeedText(ctx context.Context, q pgxQuerier, table, col, id, userName, text string, now time.Time) error` – SQL `UPDATE <table> SET <col> = CASE WHEN COALESCE(<col>,'')='' THEN $1 ELSE <col> || E'\n' || $1 END` mit `$1 = "TT.MM.JJJJ HH:MM Name: Text"`; Verlaufszeile in `record_history` (`action='update'`, `field_name='root_cause'|'resolution'`, `message`).
- Consumes: `commentModules[...].Add`, `actionModules[...].Add`, `blockText`, `refuseBlock`, `canWriteAction`, `mirrorGate`, Aufgabe 2 (`loadWorkFeed`).

- [ ] **Step 1: Failing tests** (Integration): Kommentar und Maßnahme legen je einen Eintrag an und die Antwort zeigt ihn oben; Ursache zweimal von zwei Personen → beide Zeilen in `root_cause`, zwei Verlaufszeilen; Lösung wie Ursache; leerer Text und 4001 Zeichen → 400/422-Meldung ohne Eintrag; Person ohne Recht und nicht beteiligt → 403; archivierter Vorgang → 423; Spiegel (`mirrorGate`) → abgewiesen; Wartung mit `art=cause` → 409; doppeltes Absenden mit gleicher Einmal-Kennung (`X-PDH-Once` bzw. Formularfeld wie bei `inventory.OnceContext`) → nur ein Eintrag; Rüstzeit → 404.
- [ ] **Step 2:** Tests scheitern.
- [ ] **Step 3:** Implementiere `WorkFeedAdd` (Prüfreihenfolge: `mirrorGate`, Sicht, Archiv 423, Recht, Art/Text, Schreiben, Antwort = neu gerendertes `wa-feed`). Kommentar/Maßnahme über die vorhandenen `Add`-Funktionen (Nebenwirkungen und Benachrichtigungen bleiben wie auf der Detailseite).
- [ ] **Step 4:** Tests grün.
- [ ] **Step 5:** Commit „Meldung ergänzen im Baustein“.

### Task 5: Browser-Baustein `pdh-feed.js` und Lesebereich der Vorgangsliste

**Files:**
- Create: `web/static/ui/pdh-feed.js`, `internal/web/testdata/feed_dom.js` (Skripttest, Muster wie `material_dom.js`/`TestBookScriptBehaviour`), `internal/web/work_feed_script_test.go`
- Modify: `web/static/ui/pdh-tree.js` (Zeilen-Klick: bei `matchMedia('(min-width:1200px)')` in den Lesebereich statt `tr.wa-brief-row`), `web/templates/widgets/work_tree.gohtml` bzw. die Listenvorlage des neuen Rahmens (Wirt `<aside class="wa-reader" data-feed-host>`), `web/static/ui/pdh.css`/`worktree.css` (Zwei-Spalten-Raster, ab 1200 px), `web/templates/base.gohtml` und `frame.gohtml` (Skript einbinden, `pdhT`-Texte im `"t"`-Teil von `pdh-boot`)

**Interfaces:**
- Produces: `window.pdhFeed = { open(host, kind, id), close(host) }`; `open` lädt `/work/<kind>/<id>/feed` in `host`, verwirft veraltete Antworten (Zähler), behält Eingabe nicht bei Wechsel; das Band-Austauschen von `pdh-tree.js` bleibt unverändert (Menüband gilt für die gewählte Zeile; Doppelklick/„Öffnen“ öffnet die Detailseite).
- Consumes: Route aus Aufgabe 3, Formular aus Aufgabe 4 (htmx im Fragment).

- [ ] **Step 1: Failing Skripttest** (Node): `pdhFeed.open` zweimal schnell (A dann B), Antwort A kommt nach B → Host zeigt B; `close` leert; Klick-Verhalten unter/über 1200 px (Mock von `matchMedia`).
- [ ] **Step 2:** Test scheitert.
- [ ] **Step 3:** `pdh-feed.js` und Anbindung in `pdh-tree.js`; unter 1200 px bleibt das Aufklappen unter der Zeile, darin jetzt ebenfalls das Fragment `wa-feed` statt der bisherigen Maßnahmenliste (`work_brief.gohtml` ruft `pdhFeed.open` bzw. enthält `wa-feed`; Eckdaten bleiben).
- [ ] **Step 4:** Tests grün, inkl. `TestClassicWorkContentUnchanged`, `TestFrameHasWizards`, `TestWorkBrief*`.
- [ ] **Step 5:** Browserprüfung lokal (Prüfdatenbank): Fiori/Fluent, hell/dunkel, 320/390/768/1024/1199/1200/1366 px, 100–160 %; kein Überlauf, keine Konsolenfehler, Uhr und Benutzerknopf sichtbar.
- [ ] **Step 6:** Commit „Lesebereich in der Vorgangsliste“.

### Task 6: Board

**Files:**
- Modify: `web/static/ui/pdh-board.js` (Auswahl `.wa-card.wa-selected`), `web/templates/widgets/work_board.gohtml` (Bereich `<section class="wa-board-reader" data-feed-host>` unter dem Board), `web/static/ui/pdh.css`
- Test: `internal/web/work_board_reader_test.go`, Erweiterung `feed_dom.js`

**Interfaces:** Consumes `window.pdhFeed.open/close`. Eine gewählte Karte → `open(host, kind, id)`; Mehrfachauswahl (`selected().length > 1`) → Text „N Vorgänge gewählt“ (`pdhT`), kein Baustein; keine Auswahl → Bereich ausgeblendet.

- [ ] **Step 1: Failing Tests:** Vorlagentest (Wirt vorhanden, nur im neuen Rahmen/Board mit Auswahlmodus; Goldens der klassischen Seiten unverändert); Skripttest (eine Auswahl öffnet, zwei Auswahlen zeigen die Zahl, Abwahl schließt; Ziehen bleibt funktionsfähig).
- [ ] **Step 2:** scheitern; **Step 3:** umsetzen; **Step 4:** grün (`TestBoard*`, `work_board_move_ui_test.go` weiter grün).
- [ ] **Step 5:** Browserprüfung wie Aufgabe 5 (Board an Handy-Breite: Bereich unten, scrollt nicht hinaus).
- [ ] **Step 6:** Commit „Board: Meldungen der gewählten Karte“.

### Task 7: Anlage (Cockpit und Reiter „Vorgänge“)

**Files:**
- Modify: `web/templates/widgets/infra_records.gohtml` (Zeilen mit `data-feed-kind`/`data-feed-id`, Wirt unter der Liste), `internal/web/infra_records.go` (`InfraRecordRow` um `Kind`/`ID` für Störung, Ticket, Aufgabe, Wartung; Rüstzeit/Stillstand ohne Baustein), `web/templates/widgets/cockpit_widgets.gohtml`, `web/static/ui/pdh-feed.js` (Delegation `[data-feed-kind]`)
- Test: `internal/web/infra_records_feed_test.go`

**Interfaces:** Consumes `pdhFeed.open`. Klick auf Zeile = Baustein unten (wie Board), Link auf den Titel öffnet weiterhin die Detailseite; Sicht kommt allein aus dem Fragment (404 → Meldung „nicht sichtbar“).

- [ ] **Step 1: Failing Tests:** gerenderte Zeile trägt `data-feed-kind="fault"` und ID; Rüstzeit-Zeile nicht; archivierte Zeile öffnet Baustein ohne Eingabefeld.
- [ ] **Step 2–4:** scheitern, umsetzen, grün (`TestInfraRecords*`, Goldens).
- [ ] **Step 5:** Browserprüfung (Anlage mit offenen und archivierten Vorgängen).
- [ ] **Step 6:** Commit „Anlage: Meldungen im Cockpit und im Reiter Vorgänge“.

### Task 8: Kacheln auf Startseite und Leitstand

**Files:**
- Modify: `web/templates/widgets/dashboard_widgets.gohtml` (Zeile 588 `list_mine|list_faults|list_maintenance`: `data-feed-kind`/`data-feed-id` an `a.dw-li`, Wirt unter `.dw-list`), `internal/web/dashboard_widgets.go` (Listenzeilen liefern `Kind` und `ID`), `web/templates/global_dashboard.gohtml` (Leitstand-Listen) und das Leitstand-Skript, `web/static/ui/pdh-feed.js`
- Test: `internal/web/dashboard_widgets_feed_test.go`

**Interfaces:** Klick auf `a.dw-li` mit `data-feed-*` öffnet den Baustein unten im Widget (`preventDefault`), Strg/Mittelklick/Doppelklick öffnen weiter die Seite. Leitstand als Gast: keine `data-feed-*`-Attribute (Festlegung oben); mit Kurzsitzung (`Authorization`-Kopf wie bei `pdhComplete`) wird der Baustein mit diesem Kopf geladen.

- [ ] **Step 1: Failing Tests:** Widget-Zeilen tragen Kind/ID; Gast-Leitstand ohne Attribute; Kurzsitzungs-Leitstand mit; `dashboard_grid.golden` aktualisieren nur, wenn die Änderung dort gewollt ist (Diff im Commit erklären).
- [ ] **Step 2–4:** scheitern, umsetzen, grün.
- [ ] **Step 5:** Browserprüfung Startseite und Leitstand (Gast, angemeldet), alle Breiten.
- [ ] **Step 6:** Commit „Kacheln: Meldungen des gewählten Vorgangs“.

### Task 9: Lösung eintragen → „Vorgang jetzt beenden?“

**Files:**
- Modify: `web/static/ui/pdh-feed.js`, `web/templates/widgets/work_feed.gohtml` (Dialog `<dialog class="wa-feed-ask">`), `web/static/ui/pdh-app.js` (`pdhComplete`, nur falls die Vorbelegung der Lösung noch fehlt – vor dem Ändern `window.pdhComplete = async function` und `opts.pre` lesen)
- Test: `internal/web/testdata/feed_dom.js`, `internal/web/work_feed_ask_test.go`

**Interfaces:** Nach erfolgreichem POST mit `art=solution` und `data-can-complete="1"` (vom Server gesetzt = `completionInvolved` ∨ `EditPerm` wie `workRecActs`, Vorgang offen, nicht archiviert) zeigt das Skript die Frage. **Ja** → `pdhComplete(kind, id, onDone, {pre: <Lösung>})` (Assistent prüft Recht, Material, Zeit selbst), `onDone` lädt den Baustein neu. **Nein** → Dialog zu, nichts weiter. Ohne `data-can-complete` oder bei erledigtem Vorgang kein Dialog.

- [ ] **Step 1: Failing Tests:** Skripttest (Ja ruft `pdhComplete` mit Art, ID und Lösung; Nein ruft nichts; Esc = Nein); Servertest (`data-can-complete` fehlt ohne Recht, bei Status erledigt und bei Archiv).
- [ ] **Step 2–4:** scheitern, umsetzen, grün (`completion_test.go`, `completion_wizard_stale_test.go` unverändert grün).
- [ ] **Step 5:** Browserprüfung: Lösung eintragen → Ja → Assistent öffnet mit Lösung vorbelegt; Nein → Vorgang bleibt offen.
- [ ] **Step 6:** Commit „Lösung eintragen fragt nach dem Beenden“.

### Task 10: Handbuch, Änderungsprotokoll, Version, Schlussprüfung

**Files:**
- Modify: `web/templates/help.gohtml` (Kapitel Vorgänge, Board, Startseite/Leitstand, Anlagen – „So geht's“-Schritte `.hb-howto`/`.hb-steps`: Meldungen lesen, Meldung ergänzen, Lösung eintragen und beenden), `web/templates/widgets/help_figures.gohtml` (Skizze Lesebereich), `internal/web/help.go` (nur bei neuem Kapitel `helpChapterIDs`), `CHANGELOG.md`, `VERSION`, `AGENTS.md` (Punkt „Lesebereich“, Stand und Festlegungen)
- Test: vorhandene Hilfe- und Versionstests

- [ ] **Step 1:** `git fetch origin main`, mergen, Dopplungen suchen (`grep` nach `work_feed`, `/feed`, Migrationsnummer, Version); Migration umnummerieren und `checksums.txt` neu eintragen, falls belegt; `VERSION` = nächste Korrekturversion und oberster Eintrag `## [x.y.z] – JJJJ-MM-TT` mit `### Neu` (Lesebereich, Meldung ergänzen, Kommentare für Aufgaben und Wartung, Lösung → beenden).
- [ ] **Step 2:** `go vet ./...`, `go test ./...`, `go test -tags integration ./internal/web ./pkg/database` (bekannte rote Tests nicht verschlechtern).
- [ ] **Step 3:** Browserprüfung gesamt: Fiori/Fluent × hell/dunkel × 320–1366 px × 100–160 %, beide Rahmen; klassischer Rahmen pixelgleich (Goldens); Neu-anlegen- und Fertigstellen-Assistent öffnen.
- [ ] **Step 4:** Commit „Handbuch, Änderungsprotokoll und Version: Lesebereich“; Schlussprüfung (Claude und Codex) nach Ablauf in AGENTS.md; Push/Merge nur nach Dauerfreigabe-Bedingungen.
