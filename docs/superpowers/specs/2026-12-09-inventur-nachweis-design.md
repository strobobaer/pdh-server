# Entwurf: Inventur Paket A – Nachweis (Migration 275)

Stand: 09.12.2026, überarbeitet nach drei Prüfungen (Bauender, Code, Recht) · Branch
`feature/inventur-nachweis` · Grundlage: Prüfbericht „Inventur im PDH: Prüfung auf
Prüfertauglichkeit und Rechtskonformität“ vom 09.12.2026 (Berichtszeilen 4–9, 15, 16, 19, 21,
23–25). Dieser Entwurf ist keine Rechtsberatung; die Inventurrichtlinie stimmt der Betrieb mit
Steuerberater und Abschlussprüfer ab.

**Version:** Die Versionsnummer wird erst beim Merge festgelegt (nächste Korrekturversion über
`main`, AGENTS „Versionierung“). Im Text steht dafür **`<V>`**, für „Stand vor dem Update“
**„vor `<V>`“**.

Paket B (Inventurplan, rollierende Inventur, Abdeckung, verlegte Inventur) und Paket C (Wertgrenze,
Blindzählung, Zweitzählung, Prüferexport, Preisverlauf) sind **nicht** Teil dieses Pakets. Den
Beginn des Geschäftsjahrs braucht Paket A schon für die Inventurnummer – er ist deshalb hier
enthalten.

Entscheidungen, die beim Überarbeiten getroffen wurden, stehen im Text als **„Festlegung beim
Entwurf (FE-n)“** und gesammelt in Abschnitt 8. Fragen an den Anwender stehen in Abschnitt 9.

---

## 1. Zweck und Warum

Der Zählvorgang im PDH ist solide: Man zählt einen Lagerort samt Unterorten, der Bereich ist
gesperrt, die Differenzen werden in einem Schritt gebucht. Für einen Wirtschaftsprüfer fehlt aber
der **Nachweis um das Zählen herum**:

- Eine neue Zählung überschreibt die vorige, das klassische Fenster sogar ohne Schutz.
- Gebuchte Bewegungen lassen sich in der Datenbank noch ändern; das PDH selbst schreibt beim
  Verbrauch einer Reservierung vorhandene Buchungen um.
- Bewegungen und Zählungen haben keinen Wert, es gibt kein Inventar zum Stichtag.
- Es gibt kein Inventurprotokoll, keine Zählliste zum Drucken, keine Bestätigung der Zählenden.
- Es gibt keine Liste aller Inventuren mit fortlaufender Nummer, Abbrüche haben keinen Grund.
- Die Sperre hängt an den gezählten Zeilen, nicht am ganzen Bereich.

Rechtlich verlangt sind (Fundstellen und Kennzeichen in Abschnitt 5):

- Unveränderbarkeit: keine Veränderung, die den ursprünglichen Inhalt nicht mehr erkennen lässt
  (§239 Abs. 3 HGB [G], §146 Abs. 4 AO [G]).
- Ein Inventar, das die Vermögensgegenstände genau verzeichnet und den Wert der einzelnen
  Gegenstände angibt (§240 Abs. 1 HGB [G]).
- Bei permanenter Inventur statt Stichtagszählung ein anderes, den GoB entsprechendes Verfahren
  (§241 Abs. 2 HGB [G]); die Einzelpflichten (Zu- und Abgänge einzeln nach Tag, Art und Menge mit
  Beleg, Zähltag im Lagerbuch, Protokoll von den Aufnehmenden unterzeichnet) stehen in H 5.3 EStH [V].
- Aufbewahrung über 10 Jahre ab Schluss des Kalenderjahrs (§257 Abs. 4, 5 HGB [G], §147 Abs. 3, 4
  AO [G]).

Paket A macht die vorhandene Inventur **prüfertauglich**; Paket B baut darauf die rollierende
Inventur auf.

**Wann das gilt:** Die Pflichten treffen das PDH-Lager nur, wenn es Teil der Buchführung ist
(Nebenbuch des Vorratsvermögens). Werden Ersatzteile sofort als Aufwand gebucht, ist es das nicht.
Das Handbuch empfiehlt, das mit dem Steuerberater zu klären und, wenn ja, den Lagerwert je
Stichtag mit dem Bestandskonto der Finanzbuchhaltung abzustimmen (Praxisempfehlung [S/U]).

## 2. Ziele und Nicht-Ziele

**Ziele (Paket A)**

| # | Ziel | Berichtszeile |
|---|---|---|
| Z1 | Jede Zählung ist ein eigener Eintrag; nichts wird überschrieben – auch nicht im klassischen Fenster und an der Schnittstelle | 4 |
| Z2 | Festschreibung in der Datenbank: Bewegungen nur hinzufügen; gebuchte, abgebrochene und stornierte Inventuren samt Zählungen, Bestätigungen, Ereignissen und Protokoll unveränderbar | 5 |
| Z3 | Kein Weg des PDH ändert eine bestehende Buchung; Verbrauch einer Reservierung wird eine Folgebuchung | 6 |
| Z4 | Stückpreis und Wert an jeder Bewegung und Zählzeile; Inventar zum Stichtag (Menge × Preis, Summen je Lager, Wert der Differenzen) | 7 |
| Z5 | Zählliste und Inventurprotokoll drucken; elektronische Bestätigung je zählender Person; Protokoll als PDF festgeschrieben; unterschriebener Scan als Anhang | 8 |
| Z6 | Bewegungen fest mit ihrer Inventur verknüpft; Zählung ohne Abweichung hinterlässt einen Vermerk im Lagerbuch; „zuletzt gezählt“ an Teil, Lagerort und Kurzansicht | 9 |
| Z7 | Storno als Gegenbuchung mit Pflichtverweis und Pflichtgrund; gebuchte Inventur nur als Ganzes stornierbar | 15 |
| Z8 | Buchungsart „Inventur“ nur aus einer gebuchten Zählung | 16 |
| Z9 | Lückenlose Inventurnummer je Geschäftsjahr, Liste aller Inventuren (offen, gebucht, abgebrochen, storniert), Abbruch nur mit Grund | 19 |
| Z10 | Geschäftsjahr-Beginn in den Firmenstammdaten | (2, Vorbedingung) |
| Z11 | Sperre am ganzen Bereich der Inventur, auch für leere Oberorte, neue, kopierte und verschobene Unterorte – in der Datenbank | 21 |
| Z12 | Löschsperre: Bewegungen, Inventuren und Protokolle sind in Paket A **gar nicht** löschbar (auch nicht nach 10 Jahren); ein späterer, protokollierter Löschlauf beachtet Fristbeginn und Ablaufhemmung (§257 Abs. 5 HGB, §147 Abs. 3, 4 AO) | 23 |
| Z13 | Handbuchkapitel „Inventur – Verfahrensdokumentation“; Inventurrichtlinie als freigegebenes Dokument | 24 |
| Z14 | Rechtsquellen mit Fundstelle, Link, Stand und Kennzeichen G/V/S/U in Wissen und Handbuch | 25 |

**Nicht-Ziele**

- Inventurplan, Intervall, Monatsvorschlag, Abdeckung, Abschlussbericht „vollständig“ (Paket B).
- Stichtagsfeld und vor- oder nachverlegte Inventur (§241 Abs. 3 HGB, R 5.3 Abs. 1 und 2 EStR;
  Berichtszeile 14) – Paket B.
- Wertgrenze, „schwundanfällig“ (Grenze der permanenten Inventur nach R 5.3 Abs. 3 EStR),
  Blindzählung, Zweitzählung, Vier-Augen-Pflicht beim Buchen, Preisverlauf mit „gültig ab“ (Paket C).
- **Prüferexport:** Die maschinelle Auswertbarkeit und der Datenzugriff der Finanzverwaltung
  (§147 Abs. 2 AO [G], Abs. 6 [U]) sind bis Paket C **nur über die CSV-Exporte** der Lagerbewegungen,
  der Inventurliste und des Inventars zum Stichtag erfüllt. Das Handbuch nennt diese Lücke.
- Bewertungsverfahren für die Bilanz (FIFO, Durchschnitt, Niederstwert, Festwert nach §240 Abs. 3
  HGB, Gruppenbewertung nach §240 Abs. 4 HGB): bleibt bei der Buchhaltung. Das PDH speichert den
  Preis, den es zum Buchungszeitpunkt kennt.
- Ein Löschlauf nach Ablauf der Frist.

## 3. Bestand (mit Belegen)

Alle Pfade relativ zum Repository, Stand `origin/main` 0.82.136 (`4e38aff4`).

### 3.1 Lagerbewegungen

- Tabelle `stock_movements` ohne Preis, ohne Inventurbezug: `migrations/007_inventory.up.sql:41-52`;
  Arten `in, out, transfer, correction` (`007:4`), `inventory` (`027_inventory_per_location_stock.up.sql:26`),
  `reserve, unreserve` (`090_part_reservations.up.sql:6-7`), `reservation_id` ohne Fremdschlüssel
  (`090:9`), `transfer_id` (`249_stock_transfer_id.up.sql:11`). `stock_movement_type` und
  `stocktake_status` sind ENUMs.
- Verweise auf Vorgänge und Anlage mit **ON DELETE SET NULL** – das Löschen eines Vorgangs ändert
  also still die Bewegung: `maintenance_task_id` (`032:26` **und** `035:28`, möglicherweise zwei
  Fremdschlüssel), `ticket_id` (`034:26`), `fault_id` (`036:26`), `task_id` (`038:71`),
  `infrastructure_id` (`132_kanban_procurement.up.sql:118`). `part_id` (`007:43`),
  `storage_node_id` (`027:29`) und `created_by` (`007:50`) ohne Löschregel (blockieren).
  `bm_issues.movement_id … ON DELETE CASCADE` (`270_bm_ausgabe.up.sql:66`).
- Einziger Auslöser auf der Tabelle: `trg_pdh_block_locked_stock` **nur BEFORE INSERT**
  (`073_stock_lock.up.sql:7-27`): lehnt jede Bewegung an gesperrtem Teil oder Lagerplatz ab. Gegen
  UPDATE, DELETE und TRUNCATE schützt nichts.
- Buchungskern `bookTx` (`internal/modules/inventory/inventory.go:412-493`): Korrektur und Inventur
  übergeben die Zielmenge und speichern als `qty` die Differenz (`inventory.go:438-440`); das INSERT
  (`inventory.go:478-483`) ist der **einzige** INSERT-Weg in Go und enthält keinen Preis. Der
  Stammpreis liegt nur am Teil (`spare_parts.price NUMERIC(10,2)`, `007:25`); der Lagerwert wird mit
  dem heutigen Preis gerechnet (`inventory.go:551`, `internal/web/parts.go:326`,
  `internal/web/storage_detail.go:177`). Vorbild für einen gespeicherten Preis:
  `bm_issues.unit_price` (`270:74`); `BMBook` ruft **erst** `bookTx` auf und rechnet den Preis danach
  (`internal/modules/inventory/bm_issue.go:183-191`), bei einer Rückgabe zum Preis der
  zurückgenommenen Ausgaben.
- Der Grund einer Korrektur aus „Material buchen“ steht in `reference` („Korrektur: …“,
  `internal/web/material_book.go:916-918`), nicht in `notes`; `checkMove`
  (`book_batch.go:106-109`) verlangt keine Notiz.
- Anfangsbestände aus Migration 027 entstanden ohne Bewegung (`027:67`).
- Die Datensicherung lässt erzeugte Spalten weg (`backup.go:309`, `is_generated='NEVER'`).

### 3.2 Reservierungsverbrauch schreibt Buchungen um

- `ConsumeReservations` ändert vorhandene Bewegungen: Art `reserve → out`, `unreserve → in` und hängt
  „aus Reservierung“ an die Notiz (`internal/modules/inventory/reservations.go:188-190`); ebenso
  `ConsumeReservation` (`reservations.go:224-226`). Aufrufer: `faults/service_handler.go:334`,
  `tickets/resolve.go:389`, `tasks/resolve.go:476`, `maintenance/service.go:312`,
  `internal/web/part_booking.go:229`. Außer diesen beiden und `recmove.go:807` gibt es im Programm
  (auch Copilot, KI-Zugang, Abgleich, `/api/v1`) kein UPDATE oder DELETE auf `stock_movements`.
- Rückbuchung per Auslöser `pdh_reservation_return` (zuletzt `250_reservation_return_stocktake.up.sql:16-85`)
  – fügt nur hinzu (mit `gen_random_uuid()`, `250:71-76`), prüft die Inventursperre nur über die
  **Zeilen** (`250:40-46`). Er feuert, wenn reservierte Zeilen gelöscht werden – auch über den
  Auslöser 091 beim Statuswechsel auf erledigt/verworfen/archiviert
  (`091_reservation_release_on_close.up.sql:12-15`), also auch beim Abgleich-Schritt „Beendet am“
  (`internal/modules/extsync/target.go:627-634`). Das Handbuch verspricht: „Vorgänge normal
  abschließen kannst du weiter“ (`help.gohtml:1844`, `:1862`).
- Die Materiallisten am Vorgang filtern **nicht** auf `out`, sondern listen alle Bewegungen des
  Vorgangs mit `CASE WHEN type IN ('in','unreserve') THEN -qty ELSE qty`
  (`faults/actions.go:96-102`, `tickets/resolve.go:167`, `tasks/resolve.go:170`,
  `maintenance/repo_tasks.go:425`). `reserve` zählt dort schon positiv.

### 3.3 Inventur

- Tabellen `inventory_sessions` (`028_inventory_stocktake.up.sql:13-22`: von/bis, Status
  `open|booked|cancelled` `028:10`, keine Nummer, kein Grund) und `inventory_session_items`
  (`028:26-35`, **ON DELETE CASCADE** an der Sitzung `028:28`; eine Zählung je Zeile in
  `counted_qty/_by/_at`; `part_id` ist für leere Plätze NULL, Bewegungen verlangen aber
  `part_id NOT NULL`, `007:43`).
- Zählen überschreibt Menge, Person und Zeit: `UPDATE inventory_session_items SET … counted_qty=$2,
  counted_by=$3, counted_at=NOW()` (`internal/modules/inventory/stocktake.go:600-601`). Der Schutz
  „gesehene Menge“ greift nur, wenn der Absender sie mitschickt (`stocktake.go:71-82`, `656-676`).
- Klassisches Inventurfenster in `web/templates/inventory.gohtml:102-304`: schickt alle Zeilen ohne
  gesehene Werte (`inventory.gohtml:257-272`), bucht direkt danach (`inventory.gohtml:276`) und bricht
  über die Schnittstelle ab (`inventory.gohtml:294`). Das Handbuch warnt davor (`help.gohtml:1846`).
- Anlegen ohne Nummer (`stocktake.go:365-371`, Kennung `pdh_uuid_v7()` `stocktake.go:368`); Liste
  nur offener Inventuren (`stocktake.go:442-450`, Seite `internal/web/stock_stocktake.go:298-372`).
- Buchen (`stocktake.go:761-828`): nur Zeilen mit Abweichung erzeugen eine Bewegung
  (`stocktake.go:797-803`, `differs` `stocktake.go:1038-1040`), Bezug nur als Text
  `"Inventur " + sessionID[:8]` (`stocktake.go:801`) – bei UUIDv7 der Zeitstempel, kurz nacheinander
  angelegte Inventuren teilen ihn. Bewegungen und `booked_at` entstehen in derselben Transaktion
  (`stocktake.go:816-820`, gleiches `NOW()`). Zählungen ohne Abweichung hinterlassen nichts.
- Abbrechen ohne Grund, `booked_by/booked_at` dienen auch als „abgebrochen von“
  (`stocktake.go:830-835`, Kommentar `stocktake.go:44`). Abbrechen darf, wer zählen darf – auf zwei
  Wegen: Seite (`internal/web/stock_stocktake.go:931-944` über `stocktakeWrite`
  `stock_stocktake.go:781`) und **Schnittstelle** `POST /api/v1/inventory/stocktake/{id}/cancel`
  (`stocktake.go:1233-1243`, Sperre nur `inventory.book`, `perm_gate.go:625`). Grundregel
  `inventory.book` (`internal/web/stock_rights.go:285-316`); Buchen zusätzlich `inventory.correct`
  (`stock_rights.go:333-361`).
- Kein Verlauf: Anlegen, Buchen, Abbrechen nur im Server-Protokoll (`stock_stocktake.go:412, 927, 941`).
- Kein Druck, kein Protokoll, keine Bestätigung.

### 3.4 Sperre

- Buchungen prüfen den **einzelnen Ort** gegen offene Zeilen (`lockedTx`,
  `internal/modules/inventory/book_batch.go:152-164`). Ein leerer Ort mit Unterorten bekommt keine
  Zeile (`stocktake.go:343-351`) und ist daher nicht gesperrt.
- Ausblenden/Löschen von Orten prüft den Teilbaum (`storage.GuardStocktake`,
  `internal/core/storage/stocktake.go:29-46`; genutzt in `storage.go:164`, `structure.go:192`,
  `record_state.go:111, 436, 463`). **Keine** Inventurprüfung haben: Verschieben und Bearbeiten
  (`internal/core/storage/structure.go:120-124`), Anlegen eines Unterorts (`storage.go:78-80`),
  Sammelanlegen (`bulk.go:27`), `ensureChild` (`bulk.go:78-95`, INSERT `:89`) und **Kopieren mit
  Unterorten** (`Copy`/`copyNode`, `bulk.go:97-165`, INSERT `:149`).
- Die Sperre wirkt nur im Programm; in der Datenbank prüft nur der Rückbuchungs-Auslöser (`250:40-46`).

### 3.5 Buchungsart „Inventur“ ohne Zählung

`POST /api/v1/inventory/book` erlaubt die Art `inventory` mit `inventory.correct`
(`internal/web/material_book.go:1002-1009`), der Kern nimmt sie an (`book_batch.go:106`).

### 3.6 Löschwege

- Stammdaten: Vormerken → Bereinigung; löschen nur, wenn nichts verweist (`checkDeletable`,
  `internal/web/record_state.go:321-379`, erfasst `stock_movements` über den allgemeinen
  Fremdschlüssel-Weg `:328-371`; `cleanupOne` `record_state.go:447-493`; „sofort endgültig
  löschen“ `record_state.go:241-251`). Teile und Orte mit Buchungen werden ausgeblendet. Lagerort
  löschen fällt bei Fremdschlüsselfehler auf Ausblenden zurück (`structure.go:191-205`).
- Vorgänge: Wartungsauftrag löschen (`internal/modules/maintenance/repo_tasks.go:319-333`), offene
  Aufträge beim Ruhen eines Plans (`maintenance/repo_plans.go:392-395`), Aufgabe löschen
  (`internal/modules/tasks/model.go:249-252`), Umwandeln Ticket ↔ Störung löscht den alten Vorgang
  (`internal/core/recmove/recmove.go:778`) nach dem Umhängen der Bewegungen (`recmove.go:807`);
  vorher setzt `recmove` Reservierungen auf `reserved = false`, damit nichts zurückgebucht wird
  (`recmove.go:814-815`). `recmove.Convert` läuft in der Transaktion des Aufrufers
  (`extsync/retro.go:748`).
- Anhänge: Löschwege über `internal/modules/attachments/attachments.go`; die Datei liegt außerhalb
  der Datenbank (Ordner `uploads`, Kopie aufs Netzlaufwerk, `drive_copied_at` aus 105).
- Datensicherung/Wiederherstellung (`internal/web/backup.go`): CSV je Tabelle, **kein** `pg_dump`.
  Die Wiederherstellung entfernt alle Fremdschlüssel (`:574-578`), schaltet die Auslöser ab
  (`:580-584`), leert mit `TRUNCATE` (`:590`), lädt, schaltet die Auslöser **vor**
  `reapplyMigrations` wieder ein (`:617-621`, `:624-629`) und legt erst danach die Fremdschlüssel neu
  an (`:633`).

### 3.7 Testaufräumen und Lasttest

- Integrationstests löschen Vorgänge, Anlagen, Teile, Bewegungen und Inventuren in rund 180
  Testdateien (375 `DELETE FROM`-Treffer auf diese Tabellen; welche davon Bewegungen berühren,
  ermittelt Bauaufgabe 10). Viele laufen mit `_, _ =`, Fehler bleiben unbemerkt.
- Tests ändern Bewegungen und Inventuren direkt: `UPDATE stock_movements SET transfer_id`
  (`internal/web/baustein_liste_integration_test.go:108`), `UPDATE inventory_sessions SET
  status='cancelled'` ohne Grund (`inventory/transfer_test.go:329`,
  `web/stock_review_integration_test.go:119`), `DELETE FROM inventory_sessions` im Vertrauen auf die
  Kaskade (u. a. `extsync/stocktake_integration_test.go:36`,
  `*/resolve_parts_atomic_integration_test.go`, `inventory/stocktake_lock_integration_test.go:63`,
  `inventory/stocktake_test.go:36,818`, `web/material_book_integration_test.go:447`,
  `web/stock_stocktake_integration_test.go:82`, `web/stocktake_rights_integration_test.go:102,533`).
  Tests fügen Bewegungen mit altem `created_at` ein (`baustein_liste_integration_test.go:58,70`,
  `log_moves_sort_test.go:24`).
- Lasttest `deploy/lab/last` läuft auch gegen den Testverbund (`dbname=pdh`,
  `deploy/lab/last/main_test.go:132,162,204`; Datenbankname frei wählbar, `compose.yaml:8`). Sein
  Aufräumen (`setup.go:411-445`) löscht Reservierungen (`:430-433`) – das löst Rückbuchungen mit
  Vorgangsbezug aus – und danach Störungen, Tickets, Wartungsaufträge und Anlagen (`:436-442`),
  ohne `stock_movements` zu erwähnen.

### 3.8 Firmenstammdaten, Wissen, Handbuch, Druck

- `company_profile` (`migrations/193_company_profile.up.sql:5-29`, genau eine Zeile `193:6`) hat
  **kein** Geschäftsjahr; Recht `company.edit` (`193:37-39`), Seite `internal/web/company_web.go` –
  **ohne Verlauf** (kein `record_history`).
- Bereich Wissen: Dokumente (Managementsysteme), M365-Vorlagen, Schulungen
  (`internal/web/nav_areas.go:33`). **Ein Rechtskataster gibt es nicht** (AGENTS.md Punkt 43: geplant,
  nicht begonnen, Rechte `legal.view/.edit/.admin` entschieden). Dokumente mit Fassungen, Freigabe und
  Lesebestätigung: `internal/web/ms.go:220-241`.
- Handbuch: Kapitel `inventory` (`web/templates/help.gohtml:1740`), Abschnitt „Inventur“
  (`help.gohtml:1831-1846`), Kapitelliste `helpChapterIDs` (`internal/web/help.go:50`); Seiten
  `inventory-stocktake` und `inventory-movements` (`nav.go:85`, `:87`). Keine Rechtsgrundlage genannt.
- PDF: `go-pdf/fpdf` ist eingebunden; Vorbild Wartungsprotokoll – erzeugen
  (`internal/web/maintenance_protocol.go:344`), als Anhang speichern (`maintenance_protocol.go:59-93`).
  `attachments.doc_kind VARCHAR(20)` stammt aus `093_part_documents.up.sql:4`; `268` füllt nur den
  Wert `protocol` nach. `attachments` hat **keine** Spalte `sha256`, nur `source_sha256`
  (`093:6`) und `size_bytes` (`008_attachments.up.sql:6-17`).
- `record_history` (`042:23`) ist frei änderbar und löschbar (z. B. `record_state.go:476`).
- Teile-Verlauf schreibt bereits in `record_history` (`internal/web/parts.go:1139`).
- Datensicherung hält höchstens 365 Sicherungen (`internal/web/backup.go:1318`) – das deckt keine
  10 Jahre ab.
- Tagesgrenzen in Go über `localDate`/`localDayStart` (`internal/web/localday.go:9-19`, Ortszeit
  des Servers); die Zeitzone der Datenbanksitzung ist nicht festgelegt (AGENTS Punkt 12: Docker UTC,
  Produktion Europe/Berlin).

### 3.9 Rechte

`inventory.view/.edit` (`045:71-72`), `inventory.book/.correct` (`132:17-18`), `inventory.admin`
(`147_department_permissions.up.sql:21`, Bereichsadministrator `internal/web/perm_gate.go:407`),
`inventory.create` (`148:10`). Inventur-Routen: Sperre `inventory.book`, Rest im Handler
(`perm_gate.go:623-626`). Rechte gibt es an Rollen (`role_permissions`) und als Einzelrecht
(`user_permissions`, beide mit `department_id`; Muster `193_company_profile.up.sql:67`).

### 3.10 Migrationen

Höchste Nummer auf `origin/main`: 270. 271 liegt auf `feature/dienste-update`, 271–274 sind
reserviert; **275 ist frei** (geprüft gegen alle Branches am 09.12.2026). Jede Migration läuft in
einer Transaktion (`pkg/database/migrations.go:212-221`): Neue Werte eines ENUM dürfen in derselben
Migration nicht benutzt werden (nur in PL/pgSQL-Funktionen, die erst später laufen). Bei der
Wiederherstellung einer älteren Sicherung laufen neuere Migrationen erneut (`backup.go:703-733`) –
sie müssen wiederholbar sein.

---

## 4. Bausteine

Die Bausteine sind so geschnitten, dass jeder einzeln testbar ist. Reihenfolge der Abhängigkeit:
B1 → B2 → B3 → (B4, B5, B6, B7, B8) → B9 → B10.

### B1 Geschäftsjahr in den Firmenstammdaten (Z10)

**Was der Anwender sieht:** Im Reiter „Firma“ (oberster Knoten der Infrastruktur) ein neues Feld
**„Geschäftsjahr beginnt am“** mit Tag und Monat (Vorgabe 01.01.). Darunter: „Gilt für
Inventurnummern und – ab Paket B – für die Prüfung ‚einmal je Geschäftsjahr gezählt‘.“ Beim Ändern
fragt das PDH nach **„gilt ab“** (Beginn eines künftigen Geschäftsjahrs, nie rückwirkend) und weist
hin: „Ein Geschäftsjahr dauert höchstens 12 Monate (§240 Abs. 2 HGB). Steuerlich ist die Umstellung
auf ein abweichendes Wirtschaftsjahr nur im Einvernehmen mit dem Finanzamt wirksam (§4a Abs. 1
Satz 2 Nr. 2 EStG).“ Die Zeit bis zum neuen Beginn ist ein Rumpfgeschäftsjahr.

**Datenmodell (Migration 275):**
- **FE-1:** Statt zweier Spalten am Firmenprofil eine Tabelle `company_fiscal_calendar (valid_from
  date PRIMARY KEY, start_month SMALLINT CHECK 1..12, start_day SMALLINT CHECK 1..28)`, erste Zeile
  `0001-01-01, 1, 1`. So verschiebt eine spätere Änderung kein vergangenes Jahr.
- **FE-2:** Kennzeichen: `2026` bei Beginn 01.01., `2026-27` bei abweichendem Jahr (kein Schrägstrich
  – stört in Dateinamen und Adressen), `2026R` für ein Rumpfjahr. Inventurnummer `INV-2026-0007`,
  `INV-2026-27-0007`, `INV-2026R-0001`.
- Funktionen `pdh_local_tz()` (liefert `'Europe/Berlin'`), `pdh_fiscal_year(ts timestamptz) RETURNS
  text` und `pdh_fiscal_period(ts) RETURNS (label text, start_date date, end_date date)`, gerechnet
  mit `ts AT TIME ZONE pdh_local_tz()`. **FE-3:** Die Go-Seite ruft dieselben Funktionen auf und
  rechnet nicht selbst; die Zeitzone steht an genau einer Stelle (`pdh_local_tz()`).
- Die Inventur speichert Kennzeichen und Ende ihres Geschäftsjahrs (B5); eine spätere Änderung des
  Kalenders verschiebt nichts.

**Rechte:** `company.edit` (wie alle Firmenfelder). **FE-4:** Den Verlauf der Firmenstammdaten gibt
es noch nicht; neu ist ein Eintrag in `record_history` mit `ref_type = 'company'`, nur für das
Geschäftsjahr (alt → neu, gilt ab, Person, Zeit).

**Altdaten:** Vorgabe 01.01. für alle Bestände.

### B2 Festschreibung in der Datenbank (Z2, Z3, Z12)

**Was der Anwender sieht:** Nichts Neues im Alltag. Versucht ein Weg, eine Buchung zu ändern oder zu
löschen, lehnt die Datenbank ab: „Lagerbuchungen sind festgeschrieben – Korrekturen bitte als Storno
oder Korrektur buchen.“ Vorgänge und Anlagen mit Lagerbuchungen lassen sich nicht mehr löschen (nur
noch archivieren bzw. ausblenden); die Meldung nennt den Grund.

**Datenmodell (Migration 275):**

1. Auslöser `trg_pdh_frozen_stock_movements` BEFORE UPDATE OR DELETE ON `stock_movements`:
   - DELETE: **immer** abgelehnt. **FE-5:** Keine zeitliche Ausnahme im Auslöser – die Frist
     beginnt erst mit dem Schluss des Kalenderjahrs der letzten Eintragung (§257 Abs. 5 HGB, §147
     Abs. 4 AO) und läuft nicht ab, solange Steuerfestsetzungen offen sind (§147 Abs. 3 AO). Das kann
     nur ein späterer, protokollierter Löschlauf mit Bestätigung der Buchhaltung entscheiden.
   - UPDATE: abgelehnt, mit **einer** Ausnahme: Umhängen beim Umwandeln Ticket ↔ Störung
     (`recmove.go:807`). **FE-6:** `recmove` setzt unmittelbar vorher
     `set_config('pdh.movement_relink', 'on', true)` und `set_config('pdh.actor', <Person>, true)` und
     sofort danach `set_config('pdh.movement_relink', 'off', true)` (eine `SET LOCAL`-Einstellung
     gälte bis zum Ende der ganzen Transaktion, `recmove.Convert` läuft in der Transaktion des
     Aufrufers). Der Auslöser erlaubt nur den Wechsel `fault_id` alt (nicht NULL) → NULL mit
     `ticket_id` NULL → neu bzw. umgekehrt, alle übrigen Spalten gleich, und **schreibt selbst** die
     Zeile in die nur fortschreibbare Tabelle `stock_movement_relinks` (Bewegung, alt, neu, Person,
     Zeit) – so kann kein Weg das Protokoll vergessen.
   - **FE-7:** Zusätzlich ein Anweisungs-Auslöser BEFORE TRUNCATE auf allen festgeschriebenen
     Tabellen (zeilenbezogene Auslöser greifen bei TRUNCATE nicht). Die Wiederherstellung schaltet
     ihn mit `DISABLE TRIGGER USER` ab (`backup.go:581`) – das ist die bewusst dokumentierte Grenze;
     das Tagessiegel (Nr. 6) macht sie sichtbar.
2. Fremdschlüssel der Bewegungen auf Vorgänge und Anlage von `ON DELETE SET NULL` auf
   **`ON DELETE RESTRICT`** (`fault_id`, `ticket_id`, `task_id`, `maintenance_task_id`,
   `infrastructure_id`); dazu `bm_issues.movement_id` von CASCADE auf RESTRICT. **FE-8:** Die Migration
   sucht die Fremdschlüssel über `pg_constraint` (Tabelle + Spalte) und stellt **alle** passenden um
   (`maintenance_task_id` hat zwei Quellen), mit `DROP CONSTRAINT IF EXISTS` – fehlt einer (z. B.
   während der Wiederherstellung), ist das kein Fehler. Die Löschwege bekommen vorher eine Prüfung mit
   verständlicher Meldung (R1).
3. Inventur-Tabellen:
   - `inventory_sessions`: Auslöser `trg_pdh_frozen_inventory_sessions` – UPDATE nur bei
     `status = 'open'` sowie für die Übergänge open → booked, open → cancelled, booked → reversed mit
     ihren Pflichtfeldern; danach unveränderbar. DELETE immer abgelehnt.
   - `inventory_session_items`: UPDATE/INSERT nur bei offener Sitzung, DELETE nie. `ON DELETE CASCADE`
     (`028:28`) wird `RESTRICT`.
   - **FE-9:** Das Protokoll ist **keine** Spalte an der Inventur (das wäre ein UPDATE an einer
     gebuchten Sitzung). Es hängt nur als Anhang an der Inventur (Nr. 4). „Protokoll ausstehend“ heißt:
     Status ≠ open und kein Anhang der passenden Art.
   - **FE-10:** Statuswechsel und Verlauf stehen in einer nur fortschreibbaren Tabelle
     `inventory_session_events` (Inventur, Ereignis, Person, Zeit, Grund, Angaben als JSON). Sie ist
     Quelle für den Verlauf (B5) und das Siegel. Die Spalten `cancelled_*`/`reversed_*` an der Inventur
     sind nur ihr Spiegel. `record_history` wird für Inventuren **nicht** verwendet.
   - Nur fortschreibbar (Auslöser lehnt UPDATE und DELETE ab): `inventory_count_entries`,
     `inventory_confirmations`, `inventory_session_nodes`, `inventory_session_events`,
     `stock_movement_relinks`, `ledger_seals`. Ausgenommen: `inventory_number_counters` (Zähler).
4. Protokolle und Scans als Anhänge: neue Spalte **`attachments.sha256`** (Migration 275). **FE-11:**
   Arten (passen in `VARCHAR(20)`): `stocktake_protocol` (Protokoll beim Buchen/Abbrechen),
   `stocktake_reversal` (Storno-Nachtrag), `stocktake_signed` (unterschriebener Scan). Ein Auslöser
   auf `attachments` verbietet für `doc_kind LIKE 'stocktake\_%'` DELETE und UPDATE von `filepath`,
   `size_bytes`, `sha256`, `ref_type`, `ref_id`, `doc_kind`. **Der Lösch-Handler für Anhänge**
   (`attachments.go`) lehnt diese Arten schon vorher mit Meldung ab – sonst bliebe eine verwaiste
   Datei oder ein Fehler 500. Die Prüfsumme der Datei geht ins Tagessiegel.
5. **Freigabe für Tests ohne Hintertür:** **FE-12:** Die Auslöser haben **keinen** Abschaltweg über
   Datenbanknamen oder Einstellungen. Testaufräumen läuft über einen Testhelfer (Bauaufgabe 10), der
   in seiner Transaktion `SET LOCAL session_replication_role = replica` nutzt (schaltet Auslöser und
   Fremdschlüsselprüfung für diese Transaktion ab; braucht Superuser bzw. ab PostgreSQL 15
   `GRANT SET ON PARAMETER`). Das gibt es nur im Testcode. Kann das Laborkonto das nicht, darf der
   Helfer ersatzweise `ALTER TABLE … DISABLE TRIGGER` in seiner Transaktion nutzen (Tabelleneigentümer).
   Im Betrieb erkennt das Tagessiegel jeden solchen Eingriff; die Verfahrensdokumentation beschreibt
   das offen.
6. **Tagessiegel** (Prüfsummenkette, Abschnitt 6, Ansatz C): Tabelle `ledger_seals (day date PK,
   algo_version int, rows int, hash bytea, prev_hash bytea, sealed_at)`.
   - **FE-13 Feste Schreibweise:** Eine SQL-Funktion `pdh_ledger_row_text(...)` legt die Textform
     jeder Zeile fest: Zeiten als Mikrosekunden seit 1970 (`extract(epoch …)`), Zahlen mit fester
     Stellenzahl (`::numeric(18,4)::text`), NULL als `\N`, Trennzeichen `\x1f`; Zeilen sortiert nach
     (Tabelle, `created_at`, `id`). `algo_version` im Siegel erlaubt eine spätere neue Schreibweise.
     So ist das Ergebnis unabhängig von Zeitzone und Sitzung.
   - Inhalt eines Tags: alle Bewegungen (feste Spaltenliste **ohne** `fault_id`/`ticket_id`, die das
     Umhängen ändern darf – dafür sind die Umhängungen selbst versiegelt), Zähleinträge,
     Bestätigungen, Inventur-Ereignisse, Umhängungen und die `sha256` der Inventur-Anhänge.
   - **FE-14 Tag = Ortstag** (`pdh_local_tz()`), gebildet mit derselben Funktion wie die Ablehnung
     unten.
   - **FE-15 Nachlauf:** Der Lauf versiegelt **alle** Tage seit dem letzten Siegel bis gestern, in
     Reihenfolge, unter `pg_advisory_xact_lock`, nicht am Spiegelserver (`mirrorGate`). Er läuft um
     02:40 und beim Start des Servers. Verpasste Tage (Server aus, Rollentausch) werden so nachgeholt
     und sind keine Lücke.
   - Ein INSERT, dessen Ortstag (aus `created_at` = Beginn der Transaktion) schon versiegelt ist, wird
     abgelehnt (praktisch nur bei Transaktionen über Mitternacht + 2 h 40 min denkbar).
   - Eine Seite **Material → Lagerbuch prüfen** (Recht `inventory.audit` **überall**, B7) rechnet alle
     Siegel nach und meldet „unverändert seit …“ oder „Tag X abweichend“ – ohne einzelne Zeilen.
   - **FE-16 Wiederherstellung:** Die Wiederherstellung schreibt danach ein Ereignis „Sicherung vom …
     wiederhergestellt, Siegel bis … übernommen“ in eine nur fortschreibbare Tabelle
     `ledger_seal_events`; die Prüfseite zeigt es. Siegel der Tage zwischen Sicherung und
     Wiederherstellung fehlen dann – die Seite nennt das „Lücke nach Wiederherstellung am …“ statt
     „verändert“.

**Rechte:** Es kommt kein Löschrecht dazu. **Gar nicht mehr gelöscht werden können** (auch nicht vom
Bereichsadministrator `inventory.admin`): Lagerbewegungen, Inventuren (jeder Status), Zählliste,
Zähleinträge, Bestätigungen, Inventur-Ereignisse, Inventurprotokolle und Scans, Siegel, Umhängungen;
dazu Vorgänge und Anlagen, an denen Lagerbewegungen hängen (Archivieren und Ausblenden bleiben).
„Sofort endgültig löschen“ (`record_state.go:241`) und die Bereinigung blenden Teile und Orte mit
Buchungen wie bisher nur aus.

**Wiederholbarkeit (FE-17):** Migration 275 ist wiederholbar geschrieben (`ADD VALUE IF NOT EXISTS`,
`ADD COLUMN IF NOT EXISTS`, `CREATE … IF NOT EXISTS`, `DROP CONSTRAINT IF EXISTS`, Altdaten nur
`WHERE … IS NULL`). `restoreDatabase` schaltet die Festschreibungs-Auslöser (Namen `trg_pdh_frozen_*`)
erst **nach** `reapplyMigrations` wieder ein; alle anderen Auslöser wie bisher. Test: „Sicherung von
Schema 274 wiederherstellen“.

**Altdaten:** Bestehende Daten werden **vor** dem Einschalten der Auslöser in derselben Migration
nachgetragen (B4–B6, B9), danach sind sie festgeschrieben. Siegel beginnen mit dem Tag des Updates;
ein „Ur-Siegel“ fasst alle Zeilen vor dem Update in einem Wert zusammen (vermerkt als „Altbestand vor
`<V>`, nachträglich versiegelt“).

### B3 Reservierungsverbrauch als Folgebuchung (Z3)

**Was der Anwender sieht:** In den Lagerbewegungen bleibt die Reservierung als „Reservierung“ stehen.
Beim Abschluss des Vorgangs kommt eine neue Zeile **„Verbrauch aus Reservierung“** dazu (Menge,
Bezug auf die Reservierung, Bestand vorher = nachher, weil das Material schon abgebucht war). Bei
Material am Vorgang, im Wartungsprotokoll, in der Anlagen-Historie und an der Teileseite stehen die
gleichen Zahlen wie bisher.

**Datenmodell:**
- Neue Art `consume` (ENUM-Wert in Migration 275, benutzt nur aus Go und PL/pgSQL).
  `ConsumeReservations`/`ConsumeReservation` (`reservations.go:188, 224`) fügen je Reservierung eine
  Bewegung `consume` mit `qty` = reservierte Menge minus zurückgebuchte Menge, `reservation_id`, Bezug
  des Vorgangs und `qty_before = qty_after` (aktueller Bestand am Ort) ein – statt UPDATE.
- **FE-18:** `consume` ist bestandsneutral und deshalb **ausgenommen** von der Teile-/Platzsperre
  (`073`, Auslöser wird angepasst), von der Bereichssperre (B9) und von der Pflichtgrund-Prüfung. So
  bleibt das Versprechen „Vorgänge normal abschließen geht weiter“ (`help.gohtml:1844`, `:1862`)
  während einer Inventur und bei gesperrten Teilen. Test: „Vorgang mit Reservierung abschließen,
  während am Ort eine Inventur läuft“ und „… bei gesperrtem Teil“.
- **FE-19 Sicht `stock_consumption`** je (Vorgang, Teil) mit zwei Größen:
  - `stock_effect` = Σ(`qty_before − qty_after`) über alle Bewegungen mit diesem Vorgangsbezug –
    entspricht genau dem, was die Materiallisten am Vorgang heute zeigen (offene Reservierungen
    eingeschlossen); `consume` und `count` sind darin automatisch 0, ein Storno wirkt mit seinem
    Vorzeichen.
  - `consumed` = Bestandswirkung von `out`, `in`, `storno` + Menge der `consume`-Zeilen (offene
    Reservierungen nicht).
  Jede Abfrage aus R2 wird im Plan einer der beiden Größen zugeordnet. Die vier Materiallisten
  rechnen künftig zeilenweise mit `qty_before − qty_after` statt mit `CASE WHEN type IN
  ('in','unreserve')` und zeigen `consume` als Vermerk ohne Menge – sonst zählte jeder Verbrauch
  doppelt.

**Rechte:** unverändert (Verbrauch folgt dem Abschluss des Vorgangs).

**Altdaten:** Vor `<V>` umgeschriebene Buchungen sind erkennbar an `type IN ('out','in') AND
reservation_id IS NOT NULL` mit Notiz „aus Reservierung“. Sie bleiben, wie sie sind (die ursprüngliche
Art lässt sich nicht sicher zurückgewinnen); die Lagerbewegungen zeigen den Hinweis „vor `<V>` aus
einer Reservierung umgeschrieben“. Die Sicht zählt sie wie bisher – keine Zahl ändert sich.

### B4 Wert je Bewegung und Zählzeile, Inventar zum Stichtag (Z4)

**Was der Anwender sieht:**
- Lagerbewegungen: neue Spalten **Stückpreis** und **Wertänderung** (ausblendbar über „Spalten“),
  Summe der Wertänderung im Filter.
- Zählliste und Protokoll: Wert je Zeile (Ist × Preis) und Wert der Differenz, Summen je Lagerort.
  Positionen mit Stammpreis 0 oder ohne Preis stehen als **„ohne Preis“**; beim Buchen warnt das PDH
  („12 Positionen ohne Preis – Wert der Differenzen unvollständig“), sperrt aber nicht (**FE-20**,
  bisher Frage F8: sonst bliebe der Bereich wegen fehlender Stammdaten gesperrt).
- Neue Seite **Material → Inventar zum Stichtag**: Datum wählen, Lagerort (samt Unterorten) wählen →
  je Teil und Ort Menge, Stückpreis, Wert; Summen je Lager und Kategorie; Positionen ohne Preis
  gesondert. Drucken und CSV.
- **FE-21:** Ändert jemand den Stammpreis eines Teils, steht das im Verlauf des Teils (alt → neu,
  Person, Zeit). Der Teile-Verlauf existiert (`parts.go:1139`); der Bau prüft, ob `price` dabei
  schon erfasst wird, sonst ergänzen. Der Preisverlauf mit „gültig ab“ bleibt Paket C.

**Datenmodell:**
- `stock_movements.unit_price NUMERIC(12,4)` (NULL = unbekannt), `price_source TEXT`
  (`master` = Stammpreis beim Buchen, `issue` = Preis der Ausgabe/Rückgabe, `origin` = Preis der
  stornierten Zeile, `none` = Teil ohne Preis), `value_delta NUMERIC(14,2) GENERATED ALWAYS AS
  (round((qty_after - qty_before) * unit_price, 2)) STORED`.
- **FE-22:** `StockMovement` bekommt die Felder `UnitPrice`/`PriceSource`. `bookTx` nimmt einen
  vorgegebenen Preis, sonst liest es nach `lockPart` (`inventory.go:420`) `spare_parts.price`.
  `BMBook` berechnet den Preis (Ausgabe bzw. Preis der zurückgenommenen Ausgaben) **vor** `bookTx`
  und gibt ihn mit. Ein Preis 0 gilt als „ohne Preis“.
- **FE-23:** Der Rückbuchungs-Auslöser `pdh_reservation_return` wird neu geschrieben: Kennung mit
  `pdh_uuid_v7()` statt `gen_random_uuid()`, `unit_price`/`price_source` aus dem Stammpreis,
  Bereichssperre über `pdh_open_stocktake_for` (B9).
- `inventory_session_items.unit_price` – beim Buchen der Inventur gesetzt (Wert der Zeile).
- Funktion `pdh_stock_at(stichtag timestamptz, node_ids uuid[])`: je (Teil, Ort) `qty_after` der
  letzten Bewegung bis zum Stichtag und der letzte bekannte Stückpreis des Teils bis zum Stichtag.
  **FE-24:** Liegt der Stichtag vor der ersten Bewegung eines (Teil, Ort), gilt `qty_before` dieser
  ersten Bewegung; gibt es gar keine Bewegung, der heutige Bestand – beides ausgewiesen als
  **„Bestand ohne Buchungsnachweis“**. Index `(part_id, storage_node_id, created_at DESC)`.

**Rechte:** Inventar zum Stichtag: neues Recht `inventory.audit` (B7) in der Abteilung des Orts.
Preise in den Lagerbewegungen sieht, wer die Bewegung sieht (wie den Stammpreis heute).

**Altdaten:** Bewegungen vor dem Update bleiben ohne Preis (`unit_price` NULL, `price_source` NULL)
– nichts wird geraten, die Spalten sind festgeschrieben. Das Inventar zum Stichtag zeigt für einen
Stichtag vor dem Update „Preis zum Buchungszeitpunkt unbekannt“ und bietet „mit heutigem Stammpreis
bewerten (gekennzeichnet)“ an. **FE-25:** Für Anfangsbestände aus Migration 027 (ohne Bewegung) legt
das PDH **keine** nachgetragene Eröffnungsbuchung an. Die Seite listet sie als „Bestand ohne
Buchungsnachweis“, und das Handbuch empfiehlt eine Erstzählung dieser Orte (H 5.3 EStH verlangt jeden
Zu- und Abgang mit Beleg [V]); die Zählung erzeugt dann `count`- bzw. `inventory`-Bewegungen als
Nachweis.

### B5 Inventurnummer, Liste aller Inventuren, Abbruch mit Grund, Verlauf (Z9)

**Was der Anwender sieht:**
- Jede Inventur hat eine Nummer **„INV-2026-0007“** (Geschäftsjahr, laufende Nummer, lückenlos – auch
  abgebrochene behalten ihre Nummer; Formate FE-2). Sie steht in der Zählliste, in den
  Lagerbewegungen, im Druck.
- Die Seite **Inventur** zeigt **alle** Inventuren: Reiter *Offen*, *Gebucht*, *Abgebrochen*,
  *Storniert*, *Alle*; Filter Geschäftsjahr und Lagerort; Spalten Nummer, Bereich, angelegt,
  gezählt (x/y), Abschluss (Person, Zeit, Grund), Wert der Differenzen, Protokoll (vorhanden /
  ausstehend). Offene Inventuren älter als 14 Tage sind gelb markiert („seit 16 Tagen offen“).
- **Abbrechen** fragt nach einem Grund (Pflicht, mindestens 10 Zeichen) – auf der Seite **und** an der
  Schnittstelle `POST /api/v1/inventory/stocktake/{id}/cancel` (Feld `reason`, sonst 400).
- Jede Inventur hat einen **Verlauf** aus `inventory_session_events`: angelegt, gezählt (je Person
  zusammengefasst), Teil ergänzt, bestätigt, gebucht, abgebrochen, storniert, Protokoll erzeugt.

**Datenmodell:**
- `inventory_sessions`: `fiscal_year TEXT`, `fiscal_year_end DATE`, `seq INT`,
  `number TEXT GENERATED ALWAYS AS ('INV-' || fiscal_year || '-' || lpad(seq::text, 4, '0')) STORED`,
  `UNIQUE (fiscal_year, seq)`, `cancelled_by`, `cancelled_at`, `cancel_reason`, `root_node_id`
  (gewählter Ort), `reversed_by/_at/_reason` (B8). Status-ENUM bekommt `reversed`.
- `inventory_number_counters (fiscal_year TEXT PK, last INT)` – beim Anlegen in derselben Transaktion
  **FE-26:** `INSERT … VALUES (fy, 1) ON CONFLICT (fiscal_year) DO UPDATE SET last =
  inventory_number_counters.last + 1 RETURNING last` (Zeilensperre, lückenlos, auch für ein neues
  Jahr; scheitert das Anlegen, rollt der Zähler mit zurück).

**Rechte:**
- **FE-27 Liste sehen:** eine Inventur ist sichtbar, wenn die Person (`inventory.book` an **allen**
  Orten der Inventur) **oder** (`inventory.audit` an **allen** Orten) hat. Der Hinweis „x Inventuren
  anderer Abteilungen nicht angezeigt“ erscheint nur mit `inventory.audit` überall oder
  `inventory.admin` – sonst verrät schon die Zahl etwas.
- Abbrechen: siehe Frage F2 (Empfehlung `inventory.correct` + Grund).

**Altdaten:** Migration 275 nummeriert alle vorhandenen Inventuren nach `created_at` je Geschäftsjahr
(Vorgabe 01.01.) und schreibt das Ereignis „nachträglich nummeriert (`<V>`)“. Abgebrochene bekommen
`cancelled_by/_at` aus `booked_by/_at` (bis 0.82.102 leer → „unbekannt“) und als Grund „vor `<V>`
ohne Grund abgebrochen“. `root_node_id` = `from_node_id`, wenn von = bis, sonst leer (Bereich „von –
bis“ der alten Fenster-Inventuren).

### B6 Zählverlauf, Bestätigung, Druck, Protokoll-PDF, Verknüpfung (Z1, Z5, Z6, Z8)

**Was der Anwender sieht:**
- Zählliste: Jede Speicherung ist ein Eintrag. Unter einer Zeile klappt **„Verlauf (3)“** auf:
  „3 – Anna Muster, 03.12. 14:05 · 4 – Ben Beispiel, 03.12. 15:20 (Nachzählung)“. Gilt immer der
  jüngste Eintrag; eine abweichende Nachzählung ist farbig markiert.
- Klassisches Fenster: siehe Frage F1.
- Menüband der Zählliste, Gruppe *Drucken*: **Zählliste drucken** (PDF: Inventurnummer, Blatt x von y,
  Lagerorte in Baumreihenfolge, je Zeile Teil, Einheit, Feld für die Menge, wahlweise ohne Soll,
  Unterschriftsfeld je Blatt) und **Protokoll ansehen** (vor dem Buchen als Entwurf, Wasserzeichen
  „Entwurf“).
- **Bestätigen:** Wer gezählt hat, bestätigt mit einem Klick „Ich habe die von mir eingetragenen
  Mengen selbst gezählt.“ (Text mit Fassungsnummer gespeichert). Die Zählliste zeigt „Bestätigt: 2
  von 3 Zählenden“. Ob Buchen ohne alle Bestätigungen geht: Frage F3.
- **FE-28 Bestätigung und Nachzählung:** Eine Bestätigung deckt die Einträge der Person bis
  `confirmed_at`. Zählt sie danach noch einmal, gilt ihre Bestätigung als offen, bis sie erneut
  bestätigt; die jüngste Bestätigung zählt (kein UNIQUE). Als „Zählende“ gelten alle Personen mit
  Einträgen aus Seite, Fenster oder Schnittstelle (`source` `page|window|api`; an der Schnittstelle
  die Person des Tokens). Personen, die nur Altdaten (`source = 'legacy'`) oder gar nicht namentlich
  (`counted_by` NULL) gezählt haben, sind ausgenommen; das Protokoll nennt das.
- **Unterschriebener Scan:** Upload als Anhang `stocktake_signed` an der Inventur, nicht löschbar.
- **Protokoll-PDF** entsteht beim Buchen und beim Abbrechen: Firmenkopf (Firmenstammdaten), Nummer,
  Bereich, Geschäftsjahr, angelegt/gebucht (Person, Zeit), Zähltage, Zählende mit Bestätigung, je
  Position Soll, Ist, Differenz, Stückpreis, Wert der Differenz, Nachzählungen, Summen, Abbruchgrund,
  Prüfsumme (SHA-256) und Seitenzahlen; Unterschriftsfelder für den Ausdruck. Es hängt an der Inventur
  und ist nicht löschbar.
- Lagerbewegungen: Bezug „Inventur INV-2026-0007“ als Verweis auf die Zählliste; Filter „Inventur“.
  Jede **gezählte Zeile ohne Abweichung mit Teil** erscheint als Bewegung **„Zählung ohne Abweichung“**
  (Menge 0, Bestand vorher = nachher).
- **Zuletzt gezählt:** Spalte in der Teileliste, im Lagerortbaum (Kurzansicht des Orts) und in der
  Kurzansicht des Teils: „03.12.2026 (INV-2026-0007)“, „noch nie gezählt“.

**Datenmodell:**
- `inventory_count_entries` (`id uuid v7`, `session_id`, `item_id`, `part_id`, `counted_qty`,
  `counted_by`, `counted_at`, `source` – `page|window|api|legacy`, `seen_qty` – was der Absender sah,
  `note`). Nur fortschreibbar. `SubmitCounts` (`stocktake.go:569-609`) schreibt einen Eintrag und
  setzt die Zeile auf den jüngsten Stand (die Spalten `counted_*` bleiben als Spiegel für die
  bestehenden Abfragen). Die Schnittstelle ohne gesehene Werte verliert damit nichts mehr.
- `inventory_confirmations` (`id`, `session_id`, `user_id`, `confirmed_at`, `text_version`) – ohne
  UNIQUE (FE-28).
- `stock_movements.stocktake_id uuid REFERENCES inventory_sessions ON DELETE RESTRICT`; neue Art
  `count` (Zählung ohne Abweichung). `BookStocktakeSessionChecked` (`stocktake.go:761`) bucht je
  gezählter Zeile mit Teil entweder `inventory` (Abweichung) oder `count` (keine) mit
  `stocktake_id`; Referenztext „Inventur INV-…“.
- **Z8 in der Datenbank (FE-29):** `BookStocktakeSessionChecked` setzt
  `set_config('pdh.stocktake_booking', <Inventur-ID>, true)`. Ein Auslöser BEFORE INSERT auf
  `stock_movements` lässt `type IN ('inventory','count')` nur zu, wenn `stocktake_id` gleich dieser
  Einstellung ist und die Inventur noch `open` ist (ein Auslöser allein kann nicht feststellen, wer
  die Sitzung bucht). `InventoryBookAllowed` (`material_book.go:1005`) und `checkMove`
  (`book_batch.go:106`) lehnen `inventory` vorher ab („Inventurbuchungen nur über die Zählliste“).
- **FE-30 `count` und Sperren:** `count` ist bestandsneutral und von `073` ausgenommen. Eine
  `inventory`-Buchung an einem gesperrten Teil oder Platz bleibt abgelehnt; das Buchen der Inventur
  prüft das vorher und nennt die Positionen („Teil X ist gesperrt – entsperren oder Zeile ohne
  Abweichung“) statt mit der rohen Auslöser-Meldung abzubrechen.
- **FE-31 Grund einer Korrektur:** neue Spalte `stock_movements.reason TEXT`. Ein Auslöser verlangt
  sie für `correction` und `storno`. „Material buchen“ schreibt den Grund dorthin (`reference` bleibt
  „Korrektur: …“ zur Anzeige). `POST /api/v1/inventory/book` nimmt `reason`, ersatzweise `notes`;
  ohne beides bei `correct` Fehler 400 (Änderungsprotokoll `### Geändert`, Schnittstellenbeschreibung).
- **FE-32 Zuletzt gezählt:** `spare_part_stock.last_counted_at`, `last_counted_session_id` – beim
  Buchen gesetzt; bei Storno der Inventur aus der jüngsten nicht stornierten gebuchten Inventur neu
  berechnet (kein Merken „voriger“ Werte). Für Lagerorte wird „zuletzt gezählt“ aus
  `inventory_session_nodes` der gebuchten, nicht stornierten Inventuren berechnet (keine Spalte) –
  so zählen auch leere Plätze ohne Teil. Teileliste: jüngstes Datum über alle Orte.
- Protokoll: Anhang `ref_type = 'stocktake'`, `doc_kind = 'stocktake_protocol'`, `sha256`; erzeugt
  **nach** dem Commit wie das Wartungsprotokoll; fehlt es (FE-9), holt ein Nachlauf (stündlich, nicht
  am Spiegel) es nach. Das PDF rechnet nur aus festgeschriebenen Daten – es ist reproduzierbar.

**Rechte:** Zählen und bestätigen: `inventory.book` (wie Zählen). Drucken der Zählliste: wer die
Inventur sieht. Protokoll ansehen: `inventory.book` an allen Orten oder `inventory.audit`.

**Altdaten:**
- Für jede schon gezählte Zeile entsteht ein Eintrag aus den vorhandenen Spalten mit
  `source = 'legacy'` und Hinweis „übernommen – frühere Zählungen unbekannt“.
- **FE-33:** Alte Inventur-Bewegungen bekommen `stocktake_id`, wenn Referenz „Inventur <8 Zeichen>“,
  `created_at = booked_at` der Sitzung **und** (Teil, Ort) einer Zeile dieser Sitzung zusammen genau
  eine Sitzung ergeben; sonst bleibt es leer und der Text gilt.
- `count`-Bewegungen gibt es für alte Inventuren nicht; „zuletzt gezählt“ wird aus den gebuchten
  alten Zeilen (`booked_at`) befüllt.
- **FE-34** (bisher Frage F5): Alte Inventuren bekommen ein Protokoll **nur auf Knopfdruck** je
  Inventur, mit Vermerk „nachträglich erstellt am …, Wert und Bestätigung unbekannt“ – ein Anhang, also
  kein UPDATE an der Sitzung.

### B7 Recht „Inventurnachweise ansehen“ (für Buchhaltung und Prüfer)

Neues Recht **`inventory.audit`** – „Lager: Inventuren, Protokolle, Inventar zum Stichtag und
Lagerbuch-Prüfung ansehen“, Kategorie Lager, mit Abteilungsebene. Nur lesend.

- Inventurliste, Protokolle, Inventar zum Stichtag: je Abteilung (Orte der Abteilung samt
  Unterabteilungen).
- **FE-35:** „Lagerbuch prüfen“ verlangt `inventory.audit` **überall** (`gateEverywhere`), weil die
  Siegel alle Bewegungen des Hauses umfassen; die Seite zeigt nur „unverändert“ oder „Tag X
  abweichend“, ohne Zeilen.
- **FE-36:** Migration 275 gibt das Recht allen Rollen **und Einzelrechten** (`user_permissions`) mit
  `inventory.correct` oder `inventory.admin`, jeweils mit derselben Abteilungsebene – niemand verliert
  etwas. `inventory.admin` umfasst es (Bereichsadministrator).

### B8 Storno als Gegenbuchung (Z7)

**Was der Anwender sieht:**
- In den Lagerbewegungen an einer Zeile (Art Zugang, Abgang, Korrektur, Umlagerung): **„Stornieren
  …“** → Grund (Pflicht) → es entsteht eine Zeile **„Storno“** mit umgekehrter Wirkung und Verweis
  „storniert: Buchung vom 03.12. 14:05“; die Ursprungszeile zeigt „storniert am … von … (Grund)“.
  Eine Umlagerung wird mit beiden Seiten storniert.
- Eine gebuchte Inventur: in der Zählliste **„Inventur stornieren …“** → Grund → alle
  Inventurbuchungen der Inventur werden gegengebucht, Status „storniert“, das Protokoll erhält einen
  Storno-Nachtrag (eigenes PDF `stocktake_reversal`, das alte bleibt). Einzelne Inventurbuchungen sind
  nicht stornierbar.
- Ein Storno lässt sich nicht stornieren; eine falsche Stornierung korrigiert man mit einer neuen
  Buchung.

**Datenmodell:** Art `storno`; `stock_movements.cancels_id uuid REFERENCES stock_movements ON DELETE
RESTRICT`, `UNIQUE (cancels_id)` (nur einmal stornierbar), Grund in `reason` (Pflicht, FE-31).
Wirkung: `qty_after = aktueller Bestand − (qty_after_orig − qty_before_orig)`. Kann den Bestand ins
Minus bringen → Nachfrage „Bestand am Ort wird −2 – trotzdem stornieren?“.
- **FE-37:** Die Storno-Zeile **erbt den Vorgangs- und Anlagenbezug** der Ursprungszeile (`fault_id`,
  `ticket_id`, `task_id`, `maintenance_task_id`, `infrastructure_id`), damit der Verbrauch am Vorgang
  sinkt bzw. steigt (Sicht `stock_consumption`, FE-19; Test dazu).
- **FE-38:** Der Storno übernimmt den Stückpreis der Ursprungszeile (`price_source = 'origin'`), damit
  sich die Werte genau aufheben; hat die Ursprungszeile keinen Preis (Altbestand), bleibt auch der
  Storno ohne Preis.
- **FE-39 Nicht stornierbar:** `reserve`, `unreserve` (gehen über den Vorgang), **`consume`** (bewegt
  keinen Bestand – Material kommt über „Material buchen › Rückgabe“ zurück, bis 90 Tage nach
  Abschluss), `count`, `inventory` (nur ganze Inventur), `storno`.
- Inventur-Storno in einer Transaktion unter der Inventursperre wie das Buchen; geht nicht, solange am
  Bereich eine andere Inventur offen ist.

**Rechte:** Einzelne Buchung: `inventory.correct` am Ort der Buchung (Entscheidung AGENTS Punkt 41:
„Storno `inventory.correct`“). Ganze Inventur: siehe Frage F2.

**Altdaten:** Alte Buchungen sind stornierbar (FE-38: Storno ohne Preis). Alte Inventuren sind als
Ganzes stornierbar, wenn ihre Bewegungen über `stocktake_id` zugeordnet sind (FE-33); sonst nicht
(Meldung).

### B9 Sperre am ganzen Bereich (Z11)

**Was der Anwender sieht:** Solange eine Inventur offen ist, ist **jeder** Ort im gewählten Bereich
gesperrt – auch ein leerer Ort mit Unterorten und auch ein Ort, der während der Inventur darunter
angelegt würde. Anlegen eines Unterorts, Kopieren in den Bereich, Verschieben in den Bereich hinein
oder aus ihm heraus und Sammelanlegen darunter lehnt das PDH ab: „Am Lagerort „Regal 3“ läuft die
Inventur INV-2026-0007 – bitte erst buchen oder abbrechen.“

**Datenmodell:**
- `inventory_session_nodes (session_id, node_id, PRIMARY KEY)` – alle Orte des Bereichs beim Anlegen,
  auch ohne Zeilen; Index auf `node_id`.
- Funktion `pdh_open_stocktake_for(node uuid) RETURNS uuid`: offene Inventur, deren Bereich den Ort
  selbst **oder einen Vorfahren** enthält (rekursiv über `parent_id`, Tiefe wie `storage_department`
  begrenzt).
- Nutzer im Programm (für verständliche Meldungen): `lockedTx` (`book_batch.go:152`),
  `GuardStocktake` (`storage/stocktake.go:29`), Anlegen (`storage.go:78`), Sammelanlegen
  (`bulk.go:27`), `ensureChild` (`bulk.go:78`), **Kopieren** (`bulk.go:97`, Zielort),
  Bearbeiten/Verschieben (`structure.go:120`, alter und neuer Elternort).
- **FE-40 in der Datenbank für jeden Weg:**
  - Auslöser BEFORE INSERT OR UPDATE OF `parent_id` auf `storage_nodes`: neuer bzw. alter und neuer
    Elternort in offenem Bereich → Ablehnung.
  - Auslöser BEFORE INSERT auf `stock_movements`: Ort in offenem Bereich und `stocktake_id` ≠ diese
    Inventur → Ablehnung; **ausgenommen `consume` und `count`** (FE-18, FE-30). Die geteilte
    Inventursperre (`pg_advisory_xact_lock_shared`, `book_batch.go:145`) nimmt der Auslöser selbst,
    wie heute der Rückbuchungs-Auslöser.
- **Folge für Rückbuchungen (FE-41):** Die Rückbuchung `unreserve` (Vorgang ohne Verbrauch schließen,
  verwerfen, archivieren; Auslöser 091; Abgleich „Beendet am“) ist künftig im **ganzen** Bereich
  gesperrt statt nur an gezählten Zeilen – auch an leeren Oberorten und neuen Unterorten. Das Handbuch
  nennt das; der Abgleich behandelt die Ablehnung wie heute als „beim nächsten Lauf nachholen“
  (`help.gohtml:1862`), mit Test.

**Rechte:** unverändert.

**Altdaten:** Offene Inventuren beim Update bekommen ihre Orte aus `from/to` neu berechnet
(`resolveRange`) – ein Unterort, der seit dem Anlegen dazukam, ist ab dann gesperrt. Liegen in einem
solchen Ort schon Buchungen nach dem Anlegen, schreibt die Migration ein Ereignis in den Verlauf der
Inventur.

### B10 Verfahrensdokumentation, Inventurrichtlinie, Rechtsquellen (Z13, Z14)

**Was der Anwender sieht:**
- Neues Handbuchkapitel **„Inventur – Verfahrensdokumentation“** (`id="inventur-verfahren"`,
  `data-pages` mit allen Inventurseiten, FE-43): Ablauf (Anlegen → Zählen → Bestätigen →
  Buchen/Abbrechen → Protokoll), was festgeschrieben ist und wie (samt Grenzen: TRUNCATE und
  Abschalten der Auslöser nur mit Administratorrechten, erkennbar am Siegel), Nummernkreis, Bewertung
  (Preis zum Buchungszeitpunkt, Bilanzbewertung bei der Buchhaltung), Storno, Sperre, Aufbewahrung
  (frühestens 10 Jahre nach Schluss des Kalenderjahrs, nicht solange Steuerfestsetzungen offen sind –
  §257 Abs. 5 HGB, §147 Abs. 3, 4 AO [G]; Datensicherung allein deckt das nicht – Hinweis auf
  jährliche Archivsicherung), Auswertbarkeit (bis Paket C nur CSV), Buchführungsrelevanz klären (Abschnitt
  1), Lagerbuch prüfen, Rollen und Rechte, Grenzen (kein Inventurplan bis Paket B; R 5.3 Abs. 3 EStR:
  permanente Inventur unzulässig bei unkontrollierbarem Schwund und besonders wertvollen Gütern).
  Jede Rechtsaussage mit Quelle und Kennzeichen; [S]/[U] als „Praxisempfehlung“ formuliert.
  „So geht's“-Kästen für Zählen, Bestätigen, Stornieren, Inventar zum Stichtag. Neues Kapitel in
  `helpChapterIDs` (`help.go:50`), Skizzen in `widgets/help_figures.gohtml` (Zählliste mit Verlauf,
  Liste aller Inventuren).
- **Inventurrichtlinie (FE-42, bisher Frage F6):** als Dokument im Bereich Wissen (Managementsysteme,
  Art „Arbeitsanweisung“, `ms.go`) mit Fassungen, Freigabe und Lesebestätigung – das PDH legt beim
  Update einen **Entwurf** „Inventurrichtlinie (Muster)“ an, den der Betrieb ausfüllt und freigibt.
  Feste Felder (Stichtag, Wertgrenze …) erst mit Paket B/C. Beleg: §257 Abs. 1 Nr. 1 HGB nennt
  „Arbeitsanweisungen und sonstige Organisationsunterlagen“ ausdrücklich.
- **Rechtsquellen im Bereich Wissen:** siehe Abschnitt 5 und Frage F4.
- **FE-43 Seitenkennungen:** Neue Seiten bekommen eigene Kennungen in `pageTemplateDefs` und
  `data-pages`, sonst schlägt `TestHelpCoversAllPages` an: `inventory-stock-at` (Inventar zum
  Stichtag), `inventory-ledger-audit` (Lagerbuch prüfen); die Liste aller Inventuren bleibt
  `inventory-stocktake` (`nav.go:85`), Lagerbewegungen `inventory-movements` (`nav.go:87`). Der Plan
  trägt das je Seite ein.

---

## 5. Rechtsquellen

Alle Links abgerufen am 09.12.2026 (Stand der Quelle). Kennzeichen:
**[G]** Gesetzestext gelesen · **[V]** Verwaltungsanweisung (auch über Wiedergabe gelesen) ·
**[S]** Fachquelle · **[U]** unsicher, Original nicht gelesen.

| Quelle | Fundstelle | Link | Kz. | Wofür in Paket A | Handbuch (Abschnitt) | Wissen (Eintrag) |
|---|---|---|---|---|---|---|
| HGB §239 | Abs. 2 (vollständig, richtig, zeitgerecht, geordnet), Abs. 3 (keine Veränderung, die den ursprünglichen Inhalt nicht erkennen lässt), Abs. 4 (Datenträger, Lesbarkeit) | https://www.gesetze-im-internet.de/hgb/__239.html | G | Zählverlauf, Festschreibung, Storno, lückenlose Nummer | Verfahren › Festschreibung; Storno; Nummern | „HGB §239 – Führung der Handelsbücher“ |
| HGB §240 | Abs. 1 (genaues Verzeichnis, Wert der einzelnen Gegenstände), Abs. 2 (Inventar je Geschäftsjahr, höchstens 12 Monate); Hinweis Abs. 3 (Festwert, i. d. R. alle drei Jahre körperliche Aufnahme) | https://www.gesetze-im-internet.de/hgb/__240.html | G | Wert je Position, Inventar zum Stichtag, Geschäftsjahr | Bewertung; Geschäftsjahr | „HGB §240 – Inventar“ |
| HGB §241 | Abs. 2 (anderes, den GoB entsprechendes Verfahren statt körperlicher Aufnahme zum Stichtag); Verweis Abs. 3 (vor-/nachverlegte Inventur, Paket B) | https://www.gesetze-im-internet.de/hgb/__241.html | G | Grundlage der permanenten Inventur | Zählen | „HGB §241 – Inventurvereinfachungsverfahren“ |
| HGB §257 | Abs. 1 Nr. 1 (Inventare, Handelsbücher, Arbeitsanweisungen und Organisationsunterlagen), Abs. 3 (Datenträger), Abs. 4 (10 Jahre; Belege 8 Jahre), Abs. 5 (Fristbeginn: Schluss des Kalenderjahrs) | https://www.gesetze-im-internet.de/hgb/__257.html | G | Löschsperre, Aufbewahrung Protokolle, Inventurrichtlinie | Aufbewahrung | „HGB §257 – Aufbewahrung“ |
| AO §146 | Abs. 1 (vollständig, zeitgerecht, geordnet), Abs. 4 (Unveränderbarkeit) | https://www.gesetze-im-internet.de/ao_1977/__146.html | G | Festschreibung, Storno, lückenlose Nummer | Festschreibung | „AO §146 – Ordnungsvorschriften“ |
| AO §147 | Abs. 1 (Aufbewahrung), Abs. 2 (verfügbar, lesbar, maschinell auswertbar), Abs. 3 (Fristen, Ablaufhemmung), Abs. 4 (Fristbeginn); Abs. 6 (Datenzugriff) [U] | https://www.gesetze-im-internet.de/ao_1977/__147.html | G | Löschsperre, Grenze Prüferexport | Aufbewahrung; Auswertbarkeit | „AO §147 – Aufbewahrung“ |
| EStG §4a | Abs. 1 Satz 2 Nr. 2 (Umstellung des Wirtschaftsjahrs nur im Einvernehmen mit dem Finanzamt) | https://www.gesetze-im-internet.de/estg/__4a.html | G | Hinweis beim Ändern des Geschäftsjahrs | Geschäftsjahr | „EStG §4a – Wirtschaftsjahr“ |
| EStR 2025 R 5.3 | Abs. 1 (zeitnahe Inventur, i. d. R. 10 Tage vor/nach dem Stichtag – Paket B), Abs. 3 (permanente Inventur unzulässig bei unkontrollierbarem Schwund und besonders wertvollen Gütern), Abs. 4 (wesentliche Mängel → Buchführung nicht ordnungsmäßig) | https://www.steuerschroeder.de/steuergesetze/estr/5.3 | V | Grenzen, „Warum“ | Warum; Grenzen | „R 5.3 EStR – Bestandsaufnahme des Vorratsvermögens“ |
| EStH 2025 H 5.3 | „Permanente Inventur“ (Zu- und Abgänge einzeln nach Tag, Art, Menge mit Beleg; Zähltag im Lagerbuch; Protokoll mit Zeitpunkt der Aufnahme, von den Aufnehmenden unterzeichnet; 10 Jahre) | https://www.steuerschroeder.de/steuergesetze/esth/5.3 | V | Zählung ohne Abweichung, „zuletzt gezählt“, Protokoll, Bestätigung, Bestand ohne Buchungsnachweis | Protokoll; Bestätigen; Zuletzt gezählt | „H 5.3 EStH – Permanente Inventur“ |
| GoBD Rz. 107–110 | Rz. 107 (entspricht §146 Abs. 4 AO), Rz. 108 (keine Änderung ohne Kenntlichmachung), Rz. 109 (u. a. Vorerfassungen und Stapel – stützt den Zählverlauf), Rz. 110 (Unveränderbarkeit durch Sperren, Protokollierung, Berechtigungskonzept). BMF 28.11.2019; Änderungsdaten 2024/2025 [U] | https://www.haufe.de/id/norm/grundsaetze-zur-ordnungsmaessigen-fuehrung-und-aufbewahrung-8-unveraenderbarkeit-protokollierung-von-aenderungen-HI16886309_p8.html | V | Festschreibung, Zählverlauf, Siegel, Storno | Festschreibung | „GoBD – Unveränderbarkeit“ |
| GoBD Rz. 151 ff. | Verfahrensdokumentation | https://www.ihk.de/wiesbaden/recht/rechtsberatung/steuern/gobd-was-ist-zu-tun--5277818 | V | Handbuchkapitel, Inventurrichtlinie | Kapitelanfang | „GoBD – Verfahrensdokumentation“ |
| Muster-Inventuranweisung (IWW) | Sperre des Bereichs, Zählliste, Protokoll, Unterschriften | https://www.iww.de/bbp/archiv/muster-fuer-eine-inventuranweisung-inventuranweisung-fuer-die-stichtagsinventur-des-vorratsvermoegens-f24147 | S | Sperre des Bereichs, Zählliste, Abbruch mit Grund | Sperre; Zählliste drucken (Praxisempfehlung) | „Muster-Inventuranweisung“ |

**Vor der Übernahme im Original prüfen** (nicht als Regel zitieren):
- GoBD-Volltext beim BMF (Rz. 107–110, 151 ff.) samt Datum der Änderungen.
- §147 Abs. 6 AO (Datenzugriff) im Gesetzestext.
- IDW PS 301 (Prüfung der Vorratsinventur) und IDW RS FAIT 1 (Ordnungsmäßigkeit IT-gestützter
  Buchführung) [U] – danach arbeiten Abschlussprüfer.
- Ob eine elektronische Bestätigung die Unterschrift ersetzt. Bis dahin formuliert das Handbuch:
  „Die Finanzverwaltung verlangt, dass die aufnehmenden Personen das Protokoll unterzeichnen
  (H 5.3 EStH) [V]. Ob eine elektronische Bestätigung genügt, ist dort nicht geregelt.
  Praxisempfehlung: Protokoll drucken, unterschreiben lassen und den Scan an der Inventur ablegen.“

**Wo es erscheint:** Im Handbuch steht am Ende des Kapitels „Inventur – Verfahrensdokumentation“ der
Abschnitt **„Rechtsgrundlagen“** mit dieser Tabelle (ohne Spalte „Wissen“); jede Aussage im Text
verweist mit Kennzeichen darauf. Im Bereich Wissen je Quelle ein Eintrag mit Titel, Fundstelle,
Link, „abgerufen am“, Kennzeichen und Art (Gesetz / Verwaltung / Praxisempfehlung) – Form siehe F4.

---

## 6. Ansätze für die Festschreibung

| | A: nur Auslöser | B: nur Prüfsummenkette | **C: Auslöser + Tagessiegel (Empfehlung)** |
|---|---|---|---|
| Wie | BEFORE UPDATE/DELETE/TRUNCATE lehnt ab, FK auf RESTRICT | Jede Zeile trägt Hash der Vorgängerzeile, Prüfseite | Auslöser wie A; nachts ein Siegel je Tag, verkettet; Prüfseite |
| Schützt vor | Fehlern im Programm, Fremdprogrammen mit normalem Datenbankkonto | – (erkennt nur) | beides |
| Erkennt Eingriffe mit Administratorrechten (Auslöser abgeschaltet, `session_replication_role`) | nein | ja | ja |
| Tempo | ohne Einbuße | Kette je Zeile zwingt alle Buchungen in eine Reihe (Sperre auf den letzten Hash) – bremst parallele Buchungen und Inventuren | Buchung ohne Einbuße; Siegel nachts, rund 1 s je 10 000 Zeilen |
| Aufwand | klein | mittel; Umhängen (recmove) bricht die Kette | mittel; Umhängungen eigene versiegelte Tabelle |
| Nachweis für den Prüfer | „Datenbank lässt es nicht zu“ – schwer zu zeigen | Prüfseite | Prüfseite + Auslöser |

**Empfehlung C.** Die Auslöser machen Änderungen im Alltag unmöglich, das Siegel macht einen Eingriff
mit Administratorrechten **erkennbar** – genau das verlangen GoBD Rz. 108 und 110 [V] („nicht ohne
Kenntlichmachung“; Sperren und Protokollierung). Eine Kette je Zeile (B) ist für ein Lager mit
Terminals und Sammelbuchungen zu teuer. Optional später: das Tagessiegel per Mail an eine feste
Adresse oder in die Datensicherung schreiben, damit es außerhalb der Datenbank liegt.

**Weitere Abwägung Reservierungsverbrauch (B3):** (a) Folgebuchung `consume` bestandsneutral
(Empfehlung: Reservierung bleibt sichtbar, Bestandslogik unverändert); (b) Reservierung als eigene
Tabelle außerhalb des Lagerbuchs und erst beim Verbrauch `out` buchen – würde den Bestand am Ort
während der Reservierung falsch zeigen und das Verhalten seit 0.82.97 umwerfen; verworfen.

---

## 7. Risiken

### R1 Wege, die heute UPDATE oder DELETE auf `stock_movements` machen oder auslösen

| # | Stelle | Was | Umgang |
|---|---|---|---|
| 1 | `internal/modules/inventory/reservations.go:188-190` | `ConsumeReservations`: Art und Notiz ändern | B3: Folgebuchung `consume` |
| 2 | `internal/modules/inventory/reservations.go:224-226` | `ConsumeReservation`: dasselbe für eine Reservierung | B3 |
| 3 | `internal/core/recmove/recmove.go:807` | Umwandeln: `fault_id`/`ticket_id` umhängen | B2 Nr. 1 (FE-6): einzige erlaubte Änderung, Freigabe an/aus mit `set_config(…, true)`, Protokoll schreibt der Auslöser |
| 4 | `internal/core/recmove/recmove.go:778` | löscht danach den alten Vorgang (FK SET NULL wäre UPDATE) | nach 3 keine Bewegung mehr am alten Vorgang – unkritisch; RESTRICT fängt Fehler |
| 5 | FK `ON DELETE SET NULL` `032:26`, `035:28` (`maintenance_task_id`) | Wartungsauftrag löschen: `maintenance/repo_tasks.go:329`; Plan ruhen lassen: `maintenance/repo_plans.go:392-395` | vorher prüfen „Material gebucht“ → Meldung; ein Auftrag, der je reserviert hatte, hat Bewegungen und ist nie mehr löschbar – Umgang Frage F5 |
| 6 | FK `ON DELETE SET NULL` `038:71` (`task_id`) | Aufgabe löschen: `tasks/model.go:250` | wie 5 (Frage F5) |
| 7 | FK `ON DELETE SET NULL` `034:26`, `036:26` (`ticket_id`, `fault_id`) | kein Löschweg in der Oberfläche (AGENTS Punkt 42), nur recmove (4) | RESTRICT |
| 8 | FK `ON DELETE SET NULL` `132:118` (`infrastructure_id`) | Anlage löschen über `record_state.go:479` – heute schon durch `checkDeletable` (`record_state.go:321-379`) verhindert, die Datenbank erzwingt es aber nicht | RESTRICT |
| 9 | `bm_issues.movement_id ON DELETE CASCADE` (`270:66`) | nur Folge eines Löschens | auf RESTRICT (FE-8) |
| 10 | Wiederherstellung `backup.go:574-629` | TRUNCATE, Auslöser vor `reapplyMigrations` wieder an | FE-7, FE-17: Festschreibungs-Auslöser erst danach an, 275 wiederholbar, Test |
| 11 | Testaufräumen (Abschnitt 3.7) | DELETE/UPDATE auf Bewegungen, Inventuren, Vorgängen mit Bewegungen | FE-12: Testhelfer `testdb.PurgeStock`, eigene Bauaufgabe 10 |
| 12 | Lasttest `deploy/lab/last` gegen den Testverbund | Aufräumen löst Rückbuchungen aus, dann scheitert das Löschen der Vorgänge an RESTRICT | FE-44 |

Auf `inventory_session_items` und `inventory_sessions`: `stocktake.go:600-601` (Zählen),
`stocktake.go:735` (Teil ergänzen), `stocktake.go:820` (buchen), `stocktake.go:832` (abbrechen) – alle
an offenen Sitzungen bzw. als erlaubte Übergänge, bleiben erlaubt; CASCADE `028:28` wird RESTRICT.
Kein Codeweg löscht Inventuren.

**FE-44 Lasttest:** Der Lasttest reserviert und bucht gegen den Testverbund (Datenbank `pdh`) **kein
Material** mehr (Schalter in `deploy/lab/last`, Vorgabe aus, wenn `PDH_LAST_PRODUCTION` gesetzt ist).
Materiallast läuft nur im Labor, dort räumt `PurgeStock` auf. Damit bleiben am Testverbund keine
Lagerreste, und niemand braucht dort einen Abschaltweg.

### R2 Auswertungen, die den umgeschriebenen Verbrauch voraussetzen

Die Materiallisten am Vorgang zählen nach Vorzeichen, nicht nach Art (Abschnitt 3.2):
`internal/modules/faults/actions.go:96-102`, `internal/modules/tickets/resolve.go:167-169`,
`internal/modules/tasks/resolve.go:170-172`, `internal/modules/maintenance/repo_tasks.go:425-427`.
Eine zusätzliche `consume`-Zeile käme dort positiv dazu – **jeder Verbrauch doppelt**; `storno`- und
`count`-Zeilen mit Vorgangsbezug fielen in den ELSE-Zweig mit falschem Vorzeichen. Umgang (FE-19):
zeilenweise `qty_before − qty_after`, `consume` als Vermerk ohne Menge.

Weitere Verbrauchsabfragen, je einer Größe der Sicht `stock_consumption` zuzuordnen:
`internal/web/parts.go:847-849`, `internal/web/maintenance_protocol.go:255-258`,
`internal/web/record_links.go:500-503`, `internal/web/infra_history.go:248`,
`internal/web/copilot_suggest.go:407-408` (zählt `reserve` schon als Verbrauch), Filter
`internal/web/stock_movements_list.go:41-43`. Ein Wächtertest sucht künftig Verbrauchsabfragen mit
festen Arten außerhalb der Sicht.

### R3 Leistung

Bewegung `count` für jede gezählte Zeile ohne Abweichung: eine Inventur über 5 000 Plätze erzeugt
5 000 Bewegungen in einer Transaktion (heute nur die Abweichungen). Mit Sammel-INSERT vertretbar
(< 2 s); im Lasttest (Labor) prüfen. Die Bereichsprüfung über Vorfahren (B9) läuft bei jeder Buchung
und jedem Anlegen eines Lagerorts – mit Index auf `inventory_session_nodes(node_id)` und nur bei
offenen Inventuren.

### R4 ENUM-Werte in einer Migration

`consume`, `count`, `storno`, `reversed` kommen per `ALTER TYPE … ADD VALUE IF NOT EXISTS` in 275; sie
dürfen dort nicht in CHECK-Bedingungen oder Datenänderungen benutzt werden
(`pkg/database/migrations.go:212-221`, eine Transaktion je Migration). Prüfungen deshalb in
PL/pgSQL-Auslösern; wenn der Bau einen Wert schon in der Migration braucht, eine zweite Migration 276
(dann bei der Merge-Prüfung gegen reservierte Nummern abgleichen).

### R5 Wiederherstellung und Spiegel

Die Datensicherung des PDH arbeitet mit CSV und TRUNCATE, nicht mit `pg_dump` (Abschnitt 3.6).
Umgang: FE-7, FE-16, FE-17. Das Tagessiegel läuft nur am aktiven Server.

### R6 Löschbarkeit verschärft sich für Anwender

Wartungsaufträge und Aufgaben mit Lagerbuchungen (auch nur einer früheren Reservierung) ließen sich
bisher löschen; künftig nicht mehr. Umgang Frage F5. Handbuch „Sperren, Deaktivieren & Löschen“
(`help.gohtml:2517`) und Änderungsprotokoll (`### Geändert`) nennen das.

### R7 Aufbewahrung über die Datensicherung hinaus

Bis 365 Sicherungen (`backup.go:1318`) decken keine 10 Jahre. Da das PDH selbst nichts löscht, liegen
die Daten in der Datenbank; die Datensicherung sichert den jeweils jüngsten Stand. Das Handbuch sagt
das ausdrücklich und empfiehlt eine jährliche Archivsicherung nach dem Jahresabschluss.

### R8 Tests und versiegelte Tage

Tests fügen Bewegungen mit altem `created_at` ein (Abschnitt 3.7). **FE-45:** Der Siegel-Nachtlauf
startet im Labor nicht von selbst (nur am Server, und nur am aktiven). Tests, die siegeln, siegeln
einen eigenen Tag weit in der Vergangenheit (z. B. 2001-01-01) nur über ihre eigenen Zeilen und
räumen das Siegel mit `PurgeStock` weg.

---

## 8. Festlegungen beim Entwurf

| Nr. | Festlegung |
|---|---|
| FE-1 | Geschäftsjahr als Tabelle `company_fiscal_calendar` mit „gilt ab“, nie rückwirkend; Hinweis auf §240 Abs. 2 HGB und §4a EStG. |
| FE-2 | Kennzeichen `2026`, `2026-27`, Rumpfjahr `2026R`; Nummer `INV-2026-27-0007` (kein Schrägstrich). |
| FE-3 | Geschäftsjahr und Ortstag nur in SQL (`pdh_local_tz()` = Europe/Berlin), Go ruft die Funktionen. |
| FE-4 | Verlauf der Firmenstammdaten neu über `record_history` (`ref_type='company'`), nur Geschäftsjahr. |
| FE-5 | Kein DELETE auf Bewegungen, auch nicht nach 10 Jahren; Frist kommt mit späterem Löschlauf. |
| FE-6 | Umhängen nur mit `set_config('pdh.movement_relink', …, true)` an/aus direkt um das UPDATE; Auslöser schreibt `stock_movement_relinks` selbst. |
| FE-7 | BEFORE-TRUNCATE-Auslöser auf allen festgeschriebenen Tabellen; Grenze im Handbuch. |
| FE-8 | Fremdschlüssel per `pg_constraint` suchen, alle passenden auf RESTRICT, auch `bm_issues.movement_id`; `IF EXISTS`. |
| FE-9 | Protokoll nur als Anhang, keine Spalte an der Inventur; „ausstehend“ = kein Anhang. |
| FE-10 | Statuswechsel und Verlauf in nur fortschreibbarer `inventory_session_events`, nicht in `record_history`. |
| FE-11 | Neue Spalte `attachments.sha256`; Arten `stocktake_protocol`, `stocktake_reversal`, `stocktake_signed`; Lösch-Handler lehnt vorher ab. |
| FE-12 | Keine Testausnahme im Auslöser; Testhelfer mit `session_replication_role = replica` (ersatzweise `DISABLE TRIGGER`). |
| FE-13 | Siegel-Textform fest in `pdh_ledger_row_text()` mit `algo_version`. |
| FE-14 | Siegeltag = Ortstag (Europe/Berlin), dieselbe Funktion wie die Ablehnung später Einfügungen. |
| FE-15 | Nachlauf siegelt alle fehlenden Tage bis gestern, unter Sperre, 02:40 und beim Start, nicht am Spiegel. |
| FE-16 | Wiederherstellung schreibt ein Ereignis in `ledger_seal_events`; Prüfseite zeigt „Lücke nach Wiederherstellung“. |
| FE-17 | Migration 275 wiederholbar; Festschreibungs-Auslöser erst nach `reapplyMigrations` an; Test mit Sicherung von Schema 274. |
| FE-18 | `consume` von Teile-/Platzsperre, Bereichssperre und Grundpflicht ausgenommen – Abschließen geht während der Inventur weiter. |
| FE-19 | Sicht `stock_consumption` mit `stock_effect` und `consumed`; Materiallisten rechnen mit `qty_before − qty_after`. |
| FE-20 | Stammpreis 0: „ohne Preis“ ausweisen und beim Buchen warnen, nicht sperren (bisher F8). |
| FE-21 | Preisänderung am Teil im Teile-Verlauf schon in Paket A. |
| FE-22 | `StockMovement.UnitPrice/PriceSource`; `BMBook` rechnet den Preis vor `bookTx`. |
| FE-23 | Rückbuchungs-Auslöser neu: `pdh_uuid_v7()`, Preis, Bereichssperre. |
| FE-24 | Stichtag vor der ersten Bewegung: `qty_before` der ersten Bewegung bzw. heutiger Bestand, als „ohne Buchungsnachweis“. |
| FE-25 | Keine nachgetragene Eröffnungsbuchung; Handbuch empfiehlt Erstzählung. |
| FE-26 | Nummernzähler mit `INSERT … ON CONFLICT DO UPDATE … RETURNING`. |
| FE-27 | Inventur sichtbar mit `inventory.book` oder `inventory.audit` an allen Orten; Zahl verborgener nur mit `audit` überall oder `admin`. |
| FE-28 | Bestätigung deckt Einträge bis `confirmed_at`; Nachzählung verlangt neue Bestätigung; Altdaten-Zählende ausgenommen; API-Zählende zählen. |
| FE-29 | Z8 in der Datenbank über `set_config('pdh.stocktake_booking', id, true)`. |
| FE-30 | `count` von der Teile-/Platzsperre ausgenommen; gesperrte Teile mit Abweichung werden vor dem Buchen gemeldet. |
| FE-31 | Neue Spalte `stock_movements.reason`, Pflicht bei `correction` und `storno`; API nimmt `reason` oder `notes`. |
| FE-32 | „Zuletzt gezählt“: Teil in `spare_part_stock`, bei Storno neu berechnet; Ort aus `inventory_session_nodes` berechnet. |
| FE-33 | Alte Inventurbewegungen über Referenz + `created_at = booked_at` + (Teil, Ort) zuordnen. |
| FE-34 | Nachträgliches Protokoll alter Inventuren nur auf Knopfdruck (bisher F5). |
| FE-35 | „Lagerbuch prüfen“ nur mit `inventory.audit` überall, ohne Zeilen. |
| FE-36 | `inventory.audit` an Rollen und Einzelrechte mit `inventory.correct`/`.admin`, gleiche Abteilungsebene. |
| FE-37 | Storno erbt Vorgangs- und Anlagenbezug der Ursprungszeile. |
| FE-38 | Storno übernimmt den Preis der Ursprungszeile (`origin`), Altbestand ohne Preis. |
| FE-39 | `consume` nicht stornierbar; Rückgabe über „Material buchen“. |
| FE-40 | Bereichssperre als Auslöser auf `storage_nodes` (INSERT, `parent_id`) und `stock_movements`. |
| FE-41 | Rückbuchungen im ganzen Bereich gesperrt; Abgleich holt beim nächsten Lauf nach; Handbuch und Test. |
| FE-42 | Inventurrichtlinie als Dokument im Bereich Wissen mit Muster-Entwurf (bisher F6). |
| FE-43 | Seitenkennungen `inventory-stock-at`, `inventory-ledger-audit`; Liste bleibt `inventory-stocktake`. |
| FE-44 | Lasttest bucht gegen den Testverbund kein Material; Materiallast nur im Labor. |
| FE-45 | Siegel-Nachtlauf nicht im Labor; Siegel-Tests auf eigenem Tag in der Vergangenheit. |

---

## 9. Offene Fragen an den Anwender

Nur Fragen, deren Antwort das Gebaute ändert – wichtigste zuerst, je mit Empfehlung.

**F1 Klassisches Inventurfenster:** Soll das Fenster in der klassischen Oberfläche weiter zählen
können (dann mit Zählverlauf, Schutz vor Überschreiben und Pflichtgrund beim Abbrechen wie die neue
Seite) oder nur noch auf die neue Seite „Inventur“ weiterleiten?
*Empfehlung:* nur weiterleiten. Das Fenster kennt keine Bestätigung, keinen Druck und kein Protokoll
und schreibt heute ohne Schutz über; zwei Wege doppelt zu pflegen bringt Prüfern nichts. (Die
Schnittstelle bekommt Zählverlauf und Pflichtgrund in jedem Fall.)

**F2 Rechte für Abbrechen und Stornieren einer Inventur:**
(a) Abbrechen: heute darf jeder abbrechen, der zählen darf – künftig nur mit Korrekturrecht
`inventory.correct` und Grund (auf Seite und Schnittstelle)?
(b) Eine gebuchte Inventur als Ganzes stornieren: wer?
*Empfehlung:* (a) ja, `inventory.correct` + Grund; Ausnahme: Wer die Inventur angelegt hat, darf sie
mit Grund abbrechen, solange noch nichts gezählt ist (Fehlgriff beim Anlegen). (b) nur der
Bereichsadministrator `inventory.admin` an allen Orten der Inventur – kein neues Recht. Einzelne
Buchungen weiter mit `inventory.correct` (wie am 30.11.2026 entschieden).

**F3 Bestätigung der Zählenden vor dem Buchen:** Muss jede Person, die gezählt hat, bestätigt haben,
bevor gebucht werden kann? Was gilt, wenn jemand nicht mehr erreichbar ist (Urlaub, ausgeschieden)?
*Empfehlung:* Pflicht. Ausnahme: Wer bucht, darf mit Pflichtgrund „ohne Bestätigung von …“ buchen.
Das ist eine **Abweichung** von H 5.3 EStH (Protokoll von den Aufnehmenden zu unterzeichnen) und kein
gleichwertiger Weg: Das Protokoll weist sie deutlich aus, die Inventurliste zeigt „Unterschrift
fehlt“, bis ein unterschriebener Scan an der Inventur liegt.

**F4 Rechtsquellen im Bereich Wissen:** Das Rechtskataster (Punkt 43) ist noch nicht gebaut. Soll
Paket A (a) eine **kleine Liste „Rechtsquellen“** im Bereich Wissen bauen (Titel, Fundstelle, Link,
abgerufen am, Kennzeichen G/V/S/U, Art; Rechte `legal.view`, `legal.edit`, `legal.admin` wie für
Punkt 43 entschieden; Startbestand: die Quellen aus Abschnitt 5), die das Rechtskataster später
erweitert – oder (b) die Quellen als Dokument „Rechtsgrundlagen Inventur“ in den Managementsystemen
ablegen?
*Empfehlung:* (a). Sie ist der Grundstein des Rechtskatasters, das Handbuch kann je Quelle verlinken,
und Ihr Auftrag „immer in die Wissensdatenbank“ wird dauerhaft erfüllbar. Erinnerungen,
Verantwortliche und Prüfzyklen bleiben beim Rechtskataster.

**F5 Wartungsaufträge und Aufgaben mit Lagerbuchungen löschen:** Ein Auftrag oder eine Aufgabe, an
der je Material reserviert oder gebucht wurde, ist künftig nicht mehr löschbar (die Buchungen müssen
auf den Vorgang verweisen). Was soll stattdessen passieren – beim Knopf „Löschen“ und beim „Plan ruhen
lassen“, das heute offene Aufträge löscht?
*Empfehlung:* Statt Löschen **verwerfen und archivieren**: Der Vorgang verschwindet aus den Listen,
bleibt an der Anlage im Archiv sichtbar, offene Reservierungen bucht der vorhandene Auslöser zurück.
„Plan ruhen lassen“ löscht Aufträge ohne Lagerbuchungen wie bisher und verwirft die übrigen. Die
Meldung sagt: „Auftrag hat Lagerbuchungen – wurde verworfen und archiviert statt gelöscht.“

---

## 9a. Entscheidungen des Anwenders (09.12.2026)

Die Fragen F1 bis F5 sind beantwortet; die Empfehlungen gelten mit diesen Festlegungen.
Migrationen: nicht 275, sondern ab **277** (271–276 sind auf anderen Branches reserviert).

- **F1 „Nur weiterleiten“:** Das klassische Inventurfenster zählt nicht mehr, es leitet auf die neue
  Seite „Inventur“ weiter. Die Schnittstelle bekommt Zählverlauf und Pflichtgrund.
- **F2 „Wie empfohlen“:** Abbrechen nur mit `inventory.correct` und Grund (Seite und Schnittstelle);
  Ausnahme: Wer die Inventur angelegt hat, darf mit Grund abbrechen, solange nichts gezählt ist.
  Eine gebuchte Inventur als Ganzes stornieren nur mit `inventory.admin` an allen Orten der Inventur.
  Einzelbuchungen weiter mit `inventory.correct`.
- **F3 „Pflicht, mit Ausnahme“:** Alle Zählenden bestätigen vor dem Buchen; wer bucht, darf mit
  Pflichtgrund „ohne Bestätigung von …“ buchen; Protokoll und Inventurliste weisen das deutlich aus
  („Unterschrift fehlt“), bis ein unterschriebener Scan angehängt ist.
- **F4 „Wie empfohlen“:** Kleine Liste „Rechtsquellen“ im Bereich Wissen (Titel, Fundstelle, Link,
  abgerufen am, Kennzeichen G/V/S/U, Art); Rechte `legal.view`, `legal.edit`, `legal.admin` per
  Migration an Rollen, die heute Wissen verwalten bzw. sehen (niemand ausgesperrt); Startbestand =
  Quellen aus Abschnitt 5; das Handbuch verlinkt je Quelle. Grundstein des Rechtskatasters
  (AGENTS Punkt 43). [S]/[U]-Quellen sind als Praxisempfehlung gekennzeichnet.
- **F5 „Wie empfohlen“:** Wartungsaufträge und Aufgaben mit Lagerbuchungen werden statt gelöscht
  verworfen und archiviert (an der Anlage im Archiv sichtbar, Reservierungen bucht der Auslöser
  zurück); „Plan ruhen lassen“ löscht nur Aufträge ohne Lagerbuchungen und verwirft die übrigen.
  Meldung: „Auftrag hat Lagerbuchungen – wurde verworfen und archiviert statt gelöscht.“
- **Original und Kopie (14.12.2026, „ja so bauen“):** Von Protokoll und Storno-Nachtrag ist nur der
  erste Ausdruck nach dem Abschluss das Original (je Dokument einmal; wer und wann steht im Verlauf
  als `printed` und auf der Seite), jeder weitere trägt auf jeder Seite „Kopie“. Immer „Kopie“:
  Protokoll einer Inventur von vor der Festschreibung (es gibt kein Original), jeder
  unterschriebene Scan (Original ist das Papier) und alles vom nur lesenden Spiegel. Offene
  Inventur: „Entwurf“. Automatisches Erzeugen zählt nicht als Ausdruck. Erstellen und ansehen darf
  das Protokoll, wer die Unterlagen der Inventur sehen darf (`inventory.book` oder
  `inventory.audit` an allen Orten). Gespeicherte Datei und Prüfsumme bleiben unverändert.

---

## 10. Bauaufgaben (grob)

1. **Migration 275 Schema:** Geschäftsjahr-Kalender (B1), Spalten an `stock_movements` (Preis,
   `stocktake_id`, `cancels_id`, `reason`), `attachments.sha256`, ENUM-Werte, neue Tabellen
   (`inventory_count_entries`, `inventory_confirmations`, `inventory_session_nodes`,
   `inventory_session_events`, `inventory_number_counters`, `stock_movement_relinks`, `ledger_seals`,
   `ledger_seal_events`, `company_fiscal_calendar`), Spalten an `inventory_sessions`/`_items`/
   `spare_part_stock`, Recht `inventory.audit` (B7) samt Vergabe an Rollen und Einzelrechte, ggf.
   `legal.*` (F4). Wiederholbar (FE-17). Eintrag in `migrations/checksums.txt`.
2. **Migration 275 Altdaten:** Nummern, Abbruchdaten, Zähleinträge `legacy`, `stocktake_id` (FE-33),
   „zuletzt gezählt“, Bereichsorte offener Inventuren, Ereignisse – **dann** FKs auf RESTRICT und
   Auslöser einschalten, Ur-Siegel.
3. **Kern Lager:** Preis in `bookTx`/`BMBook` und im neuen Rückbuchungs-Auslöser; `consume` statt
   UPDATE samt Ausnahmen (FE-18) und Sicht `stock_consumption` mit allen Auswertungen (R2); Storno
   (B8); `inventory` nur aus Zählung (FE-29); Grund in `reason` (FE-31); Bereichssperre (B9) in Kern,
   Auslösern und allen Lagerort-Wegen inkl. Kopieren.
4. **Kern Inventur:** Nummer beim Anlegen, Zähleinträge, Bestätigung, Buchen mit `count`/`inventory`
   und `stocktake_id`, Abbrechen mit Grund (Seite und Schnittstelle), Inventur-Storno, Ereignisse.
5. **Löschwege:** Prüfungen mit Meldung bzw. Verwerfen nach F5 in `repo_tasks.go:319`,
   `repo_plans.go:392`, `tasks/model.go:249`; `recmove` mit Umhäng-Freigabe; Anhang-Löschung für
   Inventur-Arten sperren.
6. **Wiederherstellung:** Auslöser-Reihenfolge in `restoreDatabase`, Ereignis in
   `ledger_seal_events`, Test „Sicherung von Schema 274 wiederherstellen“.
7. **Seiten:** Liste aller Inventuren, Zählliste mit Verlauf/Bestätigung/Drucken/Scan,
   Lagerbewegungen (Preis, Wert, Storno, Verweis), Inventar zum Stichtag, Lagerbuch prüfen, „zuletzt
   gezählt“ in Teileliste/Baum/Kurzansicht, Feld Geschäftsjahr mit „gilt ab“; klassisches Fenster nach
   F1. Seitenkennungen (FE-43). Beide Stile, hell und dunkel, 320–1366 px; Menüband (`stocktakeActs`,
   `stock_stocktake.go:947`).
8. **PDF und Nachläufe:** Zählliste und Protokoll mit fpdf nach Vorbild `maintenance_protocol.go`;
   Nachlauf für fehlende Protokolle; Tagessiegel-Nachlauf (FE-15, nicht am Spiegel).
9. **Rechtsquellen und Handbuch:** Kapitel „Inventur – Verfahrensdokumentation“, Anpassungen
   „Inventur“, „Lagerbewegungen“, „Sperren, Deaktivieren & Löschen“, „Firmenstammdaten“,
   „Administration“ (neue Rechte); Rechtsquellen nach F4; Muster-Inventurrichtlinie (FE-42);
   `CHANGELOG.md` `<V>` (`### Neu`, `### Geändert`, `### Sicherheit`), `VERSION`.
10. **Tests umstellen:** gemeinsamer Helfer `testdb.PurgeStock(ctx, ids…)` – löscht in fester
    Reihenfolge `bm_issues`, Umhängungen, Bewegungen, Zähleinträge, Bestätigungen, Ereignisse,
    Bereichsorte, Positionen, Inventuren, Siegel, dann die Vorgänge (FE-12). Umfang mit `grep`
    ermitteln (Abschnitt 3.7); Tests mit `UPDATE stock_movements`/`UPDATE inventory_sessions` auf
    echte Buchungswege umstellen. Wächtertest gegen `DELETE FROM inventory_sessions` und
    `DELETE FROM stock_movements` außerhalb des Helfers. Lasttest ohne Material am Testverbund (FE-44).
11. **Neue Tests:** Auslöser (UPDATE/DELETE/TRUNCATE abgelehnt, Umhängen erlaubt und protokolliert,
    Freigabe danach wieder aus), Nummern lückenlos unter Last, Zählverlauf über alle drei Wege,
    Bestätigung nach Nachzählung, Bereichssperre mit neuem/kopiertem/verschobenem Unterort, Abschließen
    mit Reservierung während Inventur und bei gesperrtem Teil, Abgleich „Beendet am“ im gesperrten
    Bereich, Storno (einzeln, Umlagerung beidseitig, am Vorgang, ganze Inventur), Wertspalten,
    Inventar zum Stichtag, Siegel (gleiches Ergebnis in UTC- und Berlin-Sitzung; Eingriff mit
    abgeschaltetem Auslöser wird erkannt; verpasste Tage), Wiederherstellung, Wächter gegen
    `UPDATE stock_movements` und Verbrauchsabfragen ohne Sicht; Browserprüfung.
