# Entwurf: Inventur Paket A – Nachweis (0.82.142, Migration 275)

Stand: 09.12.2026 · Branch `feature/inventur-nachweis` · Grundlage: Prüfbericht „Inventur im PDH:
Prüfung auf Prüfertauglichkeit und Rechtskonformität“ vom 09.12.2026 (Berichtszeilen 4–9, 15, 16,
19, 21, 23–25). Dieser Entwurf ist keine Rechtsberatung; die Inventurrichtlinie stimmt der Betrieb
mit Steuerberater und Abschlussprüfer ab.

Paket B (Inventurplan, rollierende Inventur, Abdeckung) und Paket C (Wertgrenze, Blindzählung,
Zweitzählung, Prüferexport, Preisverlauf) sind **nicht** Teil dieses Pakets. Den Beginn des
Geschäftsjahrs braucht Paket A schon für die Inventurnummer – er ist deshalb hier enthalten.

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

Rechtlich verlangt sind Unveränderbarkeit (§239 Abs. 3 HGB, §146 Abs. 4 AO), ein Inventar mit Art,
Menge und Wert (§240 HGB), ein belegter Zähltag (§241 Abs. 2 HGB, H 5.3 EStH) und Aufbewahrung über
10 Jahre (§257 HGB, §147 AO). Paket A macht die vorhandene Inventur **prüfertauglich**; Paket B baut
darauf die rollierende Inventur auf.

## 2. Ziele und Nicht-Ziele

**Ziele (Paket A)**

| # | Ziel | Berichtszeile |
|---|---|---|
| Z1 | Jede Zählung ist ein eigener Eintrag; nichts wird überschrieben – auch nicht im klassischen Fenster und an der Schnittstelle | 4 |
| Z2 | Festschreibung in der Datenbank: Bewegungen nur hinzufügen; gebuchte, abgebrochene und stornierte Inventuren samt Zählungen, Bestätigungen und Protokoll unveränderbar | 5 |
| Z3 | Kein Weg des PDH ändert eine bestehende Buchung; Verbrauch einer Reservierung wird eine Folgebuchung | 6 |
| Z4 | Stückpreis und Wert an jeder Bewegung und Zählzeile; Inventar zum Stichtag (Menge × Preis, Summen je Lager, Wert der Differenzen) | 7 |
| Z5 | Zählliste und Inventurprotokoll drucken; elektronische Bestätigung je zählender Person; Protokoll als PDF festgeschrieben | 8 |
| Z6 | Bewegungen fest mit ihrer Inventur verknüpft; Zählung ohne Abweichung hinterlässt einen Vermerk im Lagerbuch; „zuletzt gezählt“ an Teil, Lagerort und Kurzansicht | 9 |
| Z7 | Storno als Gegenbuchung mit Pflichtverweis und Pflichtgrund; gebuchte Inventur nur als Ganzes stornierbar | 15 |
| Z8 | Buchungsart „Inventur“ nur aus einer gebuchten Zählung | 16 |
| Z9 | Lückenlose Inventurnummer je Geschäftsjahr, Liste aller Inventuren (offen, gebucht, abgebrochen, storniert), Abbruch nur mit Grund | 19 |
| Z10 | Geschäftsjahr-Beginn in den Firmenstammdaten | (2, Vorbedingung) |
| Z11 | Sperre am ganzen Bereich der Inventur, auch für leere Oberorte, neue und verschobene Unterorte – in der Datenbank | 21 |
| Z12 | Löschsperre: Bewegungen, Inventuren und Protokolle frühestens 10 Jahre nach Ende des Geschäftsjahrs löschbar (im PDH gar nicht) | 23 |
| Z13 | Handbuchkapitel „Inventur – Verfahrensdokumentation“; Inventurrichtlinie als freigegebenes Dokument | 24 |
| Z14 | Rechtsquellen mit Fundstelle, Link, Stand und Kennzeichen G/V/S/U in Wissen und Handbuch | 25 |

**Nicht-Ziele**

- Inventurplan, Intervall, Monatsvorschlag, Abdeckung, Abschlussbericht „vollständig“ (Paket B).
- Wertgrenze, „schwundanfällig“, Blindzählung, Zweitzählung, Vier-Augen-Pflicht beim Buchen,
  Prüferexport nach Beschreibungsstandard, Preisverlauf mit „gültig ab“ (Paket C).
- Stichtagsfeld und verlegte Inventur (Berichtszeile 14) – kommt mit Paket B.
- Bewertungsverfahren für die Bilanz (FIFO, Durchschnitt, Niederstwert): bleibt bei der
  Buchhaltung. Das PDH speichert den Preis, den es zum Buchungszeitpunkt kennt.
- Ein Löschlauf nach Ablauf der Frist.

## 3. Bestand (mit Belegen)

Alle Pfade relativ zum Repository, Stand `origin/main` 0.82.136 (`4e38aff4`).

### 3.1 Lagerbewegungen

- Tabelle `stock_movements` ohne Preis, ohne Inventurbezug: `migrations/007_inventory.up.sql:41-52`;
  Arten `in, out, transfer, correction` (`007:4`), `inventory` (`027_inventory_per_location_stock.up.sql:26`),
  `reserve, unreserve` (`090_part_reservations.up.sql:6-7`), `reservation_id` (`090:9`),
  `transfer_id` (`249_stock_transfer_id.up.sql:11`).
- Verweise auf Vorgänge und Anlage mit **ON DELETE SET NULL** – das Löschen eines Vorgangs ändert
  also still die Bewegung: `maintenance_task_id` (`032:26`, `035:28`), `ticket_id` (`034:26`),
  `fault_id` (`036:26`), `task_id` (`038:71`), `infrastructure_id` (`132_kanban_procurement.up.sql:118`).
  `part_id` (`007:43`) und `storage_node_id` (`027:29`) ohne Löschregel (blockieren).
  `bm_issues.movement_id … ON DELETE CASCADE` (`270_bm_ausgabe.up.sql:66`).
- Einziger Auslöser auf der Tabelle: `trg_pdh_block_locked_stock` **nur BEFORE INSERT**
  (`073_stock_lock.up.sql:26-27`). Gegen UPDATE und DELETE schützt nichts.
- Buchungskern `bookTx` (`internal/modules/inventory/inventory.go:412-493`): Korrektur und Inventur
  übergeben die Zielmenge und speichern als `qty` die Differenz (`inventory.go:438-440`); das INSERT
  (`inventory.go:478-483`) enthält keinen Preis. Der Stammpreis liegt nur am Teil
  (`spare_parts.price NUMERIC(10,2)`, `007:25`); der Lagerwert wird mit dem heutigen Preis gerechnet
  (`inventory.go:551`, `internal/web/parts.go:326`, `internal/web/storage_detail.go:177`).
  Vorbild für einen gespeicherten Preis: `bm_issues.unit_price` (`270:74`, gesetzt in
  `internal/modules/inventory/bm_issue.go:186`).
- Anfangsbestände aus Migration 027 entstanden ohne Bewegung (`027:67`).

### 3.2 Reservierungsverbrauch schreibt Buchungen um

- `ConsumeReservations` ändert vorhandene Bewegungen: Art `reserve → out`, `unreserve → in` und hängt
  „aus Reservierung“ an die Notiz (`internal/modules/inventory/reservations.go:188-190`); ebenso
  `ConsumeReservation` (`reservations.go:224-226`). Aufrufer: `faults/service_handler.go:334`,
  `tickets/resolve.go:389`, `tasks/resolve.go:476`, `maintenance/service.go:312`,
  `internal/web/part_booking.go:229`.
- Rückbuchung per Auslöser `pdh_reservation_return` (zuletzt `250_reservation_return_stocktake.up.sql:16-85`)
  – fügt nur hinzu, prüft aber die Inventursperre nur über die **Zeilen** (`250:40-46`).

### 3.3 Inventur

- Tabellen `inventory_sessions` (`028_inventory_stocktake.up.sql:13-22`: von/bis, Status
  `open|booked|cancelled` `028:10`, keine Nummer, kein Grund) und `inventory_session_items`
  (`028:26-35`, **ON DELETE CASCADE** an der Sitzung `028:28`; eine Zählung je Zeile in
  `counted_qty/_by/_at`).
- Zählen überschreibt Menge, Person und Zeit: `UPDATE inventory_session_items SET … counted_qty=$2,
  counted_by=$3, counted_at=NOW()` (`internal/modules/inventory/stocktake.go:600-601`). Der Schutz
  „gesehene Menge“ greift nur, wenn der Absender sie mitschickt (`stocktake.go:71-82`, `656-676`).
- Klassisches Inventurfenster in `web/templates/inventory.gohtml:102-304`: schickt alle Zeilen ohne
  gesehene Werte (`inventory.gohtml:257-272`) und bucht direkt danach (`inventory.gohtml:276`).
  Das Handbuch warnt davor (`web/templates/help.gohtml:1846`).
- Anlegen ohne Nummer (`stocktake.go:365-371`); Liste nur offener Inventuren (`stocktake.go:442-450`,
  Seite `internal/web/stock_stocktake.go:298-372`).
- Buchen (`stocktake.go:761-828`): nur Zeilen mit Abweichung erzeugen eine Bewegung
  (`stocktake.go:797-803`, `differs` `stocktake.go:1038-1040`), Bezug nur als Text
  `"Inventur " + sessionID[:8]` (`stocktake.go:801`). Zählungen ohne Abweichung hinterlassen nichts.
- Abbrechen ohne Grund, `booked_by/booked_at` dienen auch als „abgebrochen von“
  (`stocktake.go:830-835`, Kommentar `stocktake.go:44`). Abbrechen darf, wer zählen darf
  (`internal/web/stock_stocktake.go:931-944` über `stocktakeWrite` `stock_stocktake.go:781`;
  Grundregel `inventory.book` `internal/web/stock_rights.go:285-316`). Buchen zusätzlich
  `inventory.correct` (`stock_rights.go:333-361`).
- Kein Verlauf: Anlegen, Buchen, Abbrechen nur im Server-Protokoll (`stock_stocktake.go:412, 927, 941`).
- Kein Druck, kein Protokoll, keine Bestätigung.

### 3.4 Sperre

- Buchungen prüfen den **einzelnen Ort** gegen offene Zeilen (`lockedTx`,
  `internal/modules/inventory/book_batch.go:152-164`). Ein leerer Ort mit Unterorten bekommt keine
  Zeile (`stocktake.go:343-351`) und ist daher nicht gesperrt.
- Ausblenden/Löschen von Orten prüft den Teilbaum (`storage.GuardStocktake`,
  `internal/core/storage/stocktake.go:29-46`; genutzt in `storage.go:164`, `structure.go:192`,
  `record_state.go:111, 436, 463`). **Verschieben und Bearbeiten** eines Orts
  (`internal/core/storage/structure.go:120-124`), **Anlegen** eines Unterorts (`storage.go:78`) und
  Sammelanlegen (`bulk.go:27`) prüfen keine Inventur.
- Die Sperre wirkt nur im Programm; in der Datenbank prüft nur der Rückbuchungs-Auslöser (`250:40-46`).

### 3.5 Buchungsart „Inventur“ ohne Zählung

`POST /api/v1/inventory/book` erlaubt die Art `inventory` mit `inventory.correct`
(`internal/web/material_book.go:1002-1009`), der Kern nimmt sie an (`book_batch.go:106`).

### 3.6 Löschwege

- Stammdaten: Vormerken → Bereinigung; löschen nur, wenn nichts verweist (`checkDeletable`,
  `internal/web/record_state.go:321-379`; `cleanupOne` `record_state.go:447-493`; „sofort endgültig
  löschen“ für den Bereichsadministrator `record_state.go:241-251`). Teile und Orte mit Buchungen
  werden ausgeblendet. Lagerort löschen fällt bei Fremdschlüsselfehler auf Ausblenden zurück
  (`internal/core/storage/structure.go:191-205`).
- Vorgänge: Wartungsauftrag löschen (`internal/modules/maintenance/repo_tasks.go:319-333`), offene
  Aufträge beim Ruhen eines Plans (`maintenance/repo_plans.go:392-395`), Aufgabe löschen
  (`internal/modules/tasks/model.go:249-252`), Umwandeln Ticket ↔ Störung löscht den alten Vorgang
  (`internal/core/recmove/recmove.go:778`) nach dem Umhängen der Bewegungen (`recmove.go:807`).
  Jeder dieser Wege ändert über `ON DELETE SET NULL` oder direkt eine Bewegung.

### 3.7 Firmenstammdaten, Wissen, Handbuch, Druck

- `company_profile` (`migrations/193_company_profile.up.sql:5-29`) hat **kein** Geschäftsjahr; Recht
  `company.edit` (`193:37-39`), Seite `internal/web/company_web.go`.
- Bereich Wissen: Dokumente (Managementsysteme), M365-Vorlagen, Schulungen
  (`internal/web/nav_areas.go:33`). **Ein Rechtskataster gibt es nicht** (AGENTS.md Punkt 43: geplant,
  nicht begonnen, Rechte `legal.view/.edit/.admin` entschieden). Dokumente mit Fassungen, Freigabe und
  Lesebestätigung: `internal/web/ms.go:220-241`.
- Handbuch: Kapitel `inventory` (`web/templates/help.gohtml:1740`), Abschnitt „Inventur“
  (`help.gohtml:1831-1846`), Kapitelliste `helpChapterIDs` (`internal/web/help.go:50`). Keine
  Rechtsgrundlage genannt.
- PDF: `go-pdf/fpdf` ist eingebunden; Vorbild Wartungsprotokoll – erzeugen
  (`internal/web/maintenance_protocol.go:344`), als Anhang mit `doc_kind` speichern
  (`maintenance_protocol.go:59-93`, `migrations/268_attachment_protocol_kind.up.sql`).
- Datensicherung hält höchstens 365 Sicherungen (`internal/web/backup.go:1318`) – das deckt keine
  10 Jahre ab.

### 3.8 Rechte

`inventory.view/.edit` (`045:71-72`), `inventory.book/.correct` (`132:17-18`), `inventory.admin`
(`147_department_permissions.up.sql:21`, Bereichsadministrator `internal/web/perm_gate.go:407`),
`inventory.create` (`148:10`). Inventur-Routen: Sperre `inventory.book`, Rest im Handler
(`perm_gate.go:623-626`).

### 3.9 Migrationen

Höchste Nummer auf `origin/main`: 270. 271 liegt auf `feature/dienste-update`, 271–274 sind
reserviert; **275 ist frei** (geprüft gegen alle Branches am 09.12.2026). Jede Migration läuft in
einer Transaktion (`pkg/database/migrations.go:212-221`): Neue Werte eines ENUM dürfen in derselben
Migration nicht benutzt werden (nur in PL/pgSQL-Funktionen, die erst später laufen).

---

## 4. Bausteine

Die Bausteine sind so geschnitten, dass jeder einzeln testbar ist. Reihenfolge der Abhängigkeit:
B1 → B2 → B3 → (B4, B5, B6, B7, B8) → B9 → B10.

### B1 Geschäftsjahr in den Firmenstammdaten (Z10)

**Was der Anwender sieht:** Im Reiter „Firma“ (oberster Knoten der Infrastruktur) ein neues Feld
**„Geschäftsjahr beginnt am“** mit Tag und Monat (Vorgabe 01.01.). Darunter der Hinweis „Gilt für
Inventurnummern und – ab Paket B – für die Prüfung ‚einmal je Geschäftsjahr gezählt‘.“

**Datenmodell (Migration 275):**
`company_profile.fiscal_start_month SMALLINT NOT NULL DEFAULT 1 CHECK (1..12)`,
`fiscal_start_day SMALLINT NOT NULL DEFAULT 1 CHECK (1..28)` (bis 28, damit jedes Jahr gültig ist).
Funktion `pdh_fiscal_year(ts timestamptz) RETURNS text` – Kennzeichen „2026“ bei Beginn 01.01.,
sonst „2026/27“ (Jahr des Beginns / Folgejahr), dazu `pdh_fiscal_year_end(label) RETURNS date`.
Zeitzone wie die Tagesgrenzen des PDH (Ortszeit, `localDate`).

**Rechte:** `company.edit` (wie alle Firmenfelder). Eine Änderung schreibt einen Eintrag in den
Verlauf der Firmenstammdaten (alt → neu, Person, Zeit). Schon vergebene Inventurnummern behalten ihr
Geschäftsjahr (es steht an der Inventur, siehe B5) – eine Änderung wirkt nur auf neue Inventuren.

**Altdaten:** Vorgabe 01.01. für alle Bestände.

### B2 Festschreibung in der Datenbank (Z2, Z3, Z12)

**Was der Anwender sieht:** Nichts Neues im Alltag. Versucht ein Weg, eine Buchung zu ändern oder zu
löschen, lehnt die Datenbank ab: „Lagerbuchungen sind festgeschrieben – Korrekturen bitte als Storno
oder Korrektur buchen.“ Vorgänge und Anlagen mit Lagerbuchungen lassen sich nicht mehr löschen (nur
noch archivieren bzw. ausblenden); die Meldung nennt den Grund.

**Datenmodell (Migration 275):**

1. Auslöser `trg_stock_movements_append_only` BEFORE UPDATE OR DELETE ON `stock_movements`:
   - DELETE: immer abgelehnt, außer die Aufbewahrungsfrist ist abgelaufen
     (`created_at` nach Ende des Geschäftsjahrs + 10 Jahre, `pdh_fiscal_year_end`) – das PDH bietet
     dafür keinen Weg an.
   - UPDATE: abgelehnt, mit **einer** Ausnahme: Umhängen beim Umwandeln Ticket ↔ Störung
     (`recmove.go:807`). Erlaubt nur, wenn `current_setting('pdh.movement_relink', true) = 'on'` und
     sich ausschließlich `fault_id`/`ticket_id` ändern; jede solche Änderung schreibt eine Zeile in
     die neue, ebenfalls nur fortschreibbare Tabelle `stock_movement_relinks` (Bewegung, alt, neu,
     Person, Zeit). `recmove` setzt die Einstellung mit `SET LOCAL` nur für diese eine Anweisung.
2. Fremdschlüssel der Bewegungen auf Vorgänge und Anlage von `ON DELETE SET NULL` auf
   **`ON DELETE RESTRICT`** umstellen (`fault_id`, `ticket_id`, `task_id`, `maintenance_task_id`,
   `infrastructure_id`). Damit scheitert das Löschen eines Vorgangs mit Bewegungen sauber mit 23503
   statt mit dem Auslöser. Die Löschwege bekommen vorher eine Prüfung mit verständlicher Meldung (siehe
   Risiken R4–R7).
3. Inventur-Tabellen: Auslöser `trg_inventory_sessions_frozen` – UPDATE nur, solange `status = 'open'`
   (und für den Übergang open → booked/cancelled sowie booked → reversed mit Pflichtfeldern); DELETE
   immer abgelehnt (Frist wie oben). Zeilen `inventory_session_items`: UPDATE/INSERT nur bei offener
   Sitzung, DELETE nie. `ON DELETE CASCADE` an `inventory_session_items.session_id` (`028:28`) auf
   `RESTRICT` umstellen. Neue Tabellen aus B3–B6 (`inventory_count_entries`,
   `inventory_confirmations`, `inventory_session_nodes`, `inventory_number_counters` ausgenommen) sind
   nur fortschreibbar.
4. Protokoll-PDF: Anhänge mit `doc_kind = 'stocktake_protocol'` – Auslöser verbietet DELETE und
   UPDATE von `filepath`, `size_bytes`, `sha256`; die Datei selbst prüft eine Prüfsumme (B6).
5. **Tagessiegel** (Prüfsummenkette, siehe Abschnitt 6, Ansatz C): Tabelle `ledger_seals`
   (`day date PK`, `rows int`, `hash bytea`, `prev_hash bytea`, `sealed_at`). Ein Nachtlauf (02:40,
   nicht am Spiegelserver, `mirrorGate`) bildet für den Vortag einen SHA-256 über alle Bewegungen,
   Zählungen, Bestätigungen, Inventur-Statuswechsel und Umhängungen des Tages (feste Spaltenliste,
   ohne `fault_id`/`ticket_id`, die das Umhängen ändern darf – dafür sind die Umhängungen selbst
   versiegelt) und kettet ihn an das Siegel des Vortags. Eine Seite **Material → Lagerbuch prüfen**
   (Recht `inventory.audit`, B7) rechnet alle Siegel nach und meldet „unverändert seit …“ oder den
   ersten abweichenden Tag. Ein INSERT mit `created_at` in einem schon versiegelten Tag wird abgelehnt
   (nur bei Transaktionen über Mitternacht + 2 h 40 min denkbar).

**Rechte:** Es kommt kein Löschrecht dazu. **Gar nicht mehr gelöscht werden können** (auch nicht vom
Bereichsadministrator `inventory.admin`): Lagerbewegungen, Inventuren (jeder Status), Zählliste,
Zähleinträge, Bestätigungen, Inventurprotokolle, Siegel, Umhängungen; dazu Vorgänge und Anlagen,
an denen Lagerbewegungen hängen (Archivieren und Ausblenden bleiben). „Sofort endgültig löschen“
(`record_state.go:241`) und die Bereinigung blenden Teile und Orte mit Buchungen wie bisher nur aus.

**Altdaten:** Bestehende Bewegungen werden **vor** dem Einschalten der Auslöser in derselben Migration
nachgetragen (B4/B6: `stocktake_id`), danach sind sie festgeschrieben. Siegel beginnen mit dem Tag des
Updates; ein „Ur-Siegel“ fasst alle Bewegungen vor dem Update in einem Wert zusammen (vermerkt als
„Altbestand bis 0.82.141, nachträglich versiegelt“).

### B3 Reservierungsverbrauch als Folgebuchung (Z3)

**Was der Anwender sieht:** In den Lagerbewegungen bleibt die Reservierung als „Reservierung“ stehen.
Beim Abschluss des Vorgangs kommt eine neue Zeile **„Verbrauch aus Reservierung“** dazu (Menge,
Bezug auf die Reservierung, Bestand vorher = nachher, weil das Material schon abgebucht war). Bei
Material am Vorgang, im Wartungsprotokoll, in der Anlagen-Historie und an der Teileseite zählen die
Verbräuche wie bisher.

**Datenmodell:** Neue Art `consume` (ENUM-Wert in Migration 275, benutzt nur aus Go und PL/pgSQL).
`ConsumeReservations`/`ConsumeReservation` (`reservations.go:188, 224`) fügen je Reservierung eine
Bewegung `consume` mit `qty` = reservierte Menge minus zurückgebuchte Menge, `reservation_id`, Bezug
des Vorgangs und `qty_before = qty_after` (aktueller Bestand am Ort) ein – statt UPDATE.
Für Auswertungen eine Sicht `stock_consumption` (Vorgang, Teil, Menge netto = `out` − `in` +
`consume`), die alle Verbrauchsabfragen nutzen (Liste in R2).

**Rechte:** unverändert (Verbrauch folgt dem Abschluss des Vorgangs).

**Altdaten:** Bis 0.82.141 umgeschriebene Buchungen sind erkennbar an `type = 'out' AND reservation_id
IS NOT NULL` bzw. `type = 'in' AND reservation_id IS NOT NULL` mit Notiz „aus Reservierung“. Sie
bleiben, wie sie sind (die ursprüngliche Art lässt sich nicht sicher zurückgewinnen); die
Lagerbewegungen zeigen dazu den Hinweis „vor 0.82.142 aus einer Reservierung umgeschrieben“. Die Sicht
`stock_consumption` zählt sie als Verbrauch wie bisher – keine Zahl ändert sich.

### B4 Wert je Bewegung und Zählzeile, Inventar zum Stichtag (Z4)

**Was der Anwender sieht:**
- Lagerbewegungen: neue Spalten **Stückpreis** und **Wertänderung** (ausblendbar über „Spalten“),
  Summe der Wertänderung im Filter.
- Zählliste und Protokoll: Wert je Zeile (Ist × Preis) und Wert der Differenz, Summen je Lagerort.
- Neue Seite **Material → Inventar zum Stichtag**: Datum wählen, Lagerort (samt Unterorten) wählen →
  je Teil und Ort Menge, Stückpreis, Wert; Summen je Lager und Kategorie; Positionen ohne Preis
  gesondert („ohne Preis: 12 Positionen“). Drucken und CSV.

**Datenmodell:**
- `stock_movements.unit_price NUMERIC(12,4)` (NULL = unbekannt), `price_source TEXT`
  (`master` = Stammpreis beim Buchen, `issue` = Preis der Ausgabe, `none` = Teil ohne Preis),
  `value_delta NUMERIC(14,2) GENERATED ALWAYS AS (round((qty_after - qty_before) * unit_price, 2)) STORED`.
  `bookTx` liest den Preis nach `lockPart` (`inventory.go:420`) aus `spare_parts.price`; der
  Rückbuchungs-Auslöser (`250`) ebenso. Ein Preis 0 gilt als „ohne Preis“.
- `inventory_session_items.unit_price` – beim Buchen der Inventur gesetzt (Wert der Zeile).
- Funktion `pdh_stock_at(stichtag timestamptz, node_ids uuid[])`: je (Teil, Ort) die letzte Bewegung
  bis zum Stichtag (`qty_after`) und der letzte bekannte Stückpreis des Teils bis zum Stichtag.
  Index `(part_id, storage_node_id, created_at DESC)`.

**Rechte:** Inventar zum Stichtag: neues Recht `inventory.audit` (B7) in der Abteilung des Orts.
Preise in den Lagerbewegungen sieht, wer die Bewegung sieht (wie den Stammpreis heute).

**Altdaten:** Bewegungen vor dem Update bleiben ohne Preis (`unit_price` NULL, `price_source` NULL)
– nichts wird geraten, die Spalten sind festgeschrieben. Das Inventar zum Stichtag zeigt für einen
Stichtag vor dem Update den Hinweis „Preis zum Buchungszeitpunkt unbekannt“ und bietet auf Wunsch
„mit heutigem Stammpreis bewerten (gekennzeichnet)“ an. Anfangsbestände aus Migration 027 haben keine
Bewegung (`027:67`): sie erscheinen ab ihrer ersten Bewegung; davor zählt der Bericht sie als
„Bestand ohne Buchungsnachweis“.

### B5 Inventurnummer, Liste aller Inventuren, Abbruch mit Grund, Verlauf (Z9)

**Was der Anwender sieht:**
- Jede Inventur hat eine Nummer **„INV-2026-0007“** (Geschäftsjahr, laufende Nummer, lückenlos – auch
  abgebrochene behalten ihre Nummer). Sie steht in der Zählliste, in den Lagerbewegungen, im Druck.
- Die Seite **Inventur** zeigt **alle** Inventuren: Reiter *Offen*, *Gebucht*, *Abgebrochen*,
  *Storniert*, *Alle*; Filter Geschäftsjahr und Lagerort; Spalten Nummer, Bereich, angelegt,
  gezählt (x/y), Abschluss (Person, Zeit, Grund), Wert der Differenzen, Protokoll. Offene Inventuren
  älter als 14 Tage sind gelb markiert („seit 16 Tagen offen“).
- **Abbrechen** fragt nach einem Grund (Pflicht, mindestens 10 Zeichen).
- Jede Inventur hat einen **Verlauf**: angelegt, gezählt (je Person zusammengefasst), Teil ergänzt,
  bestätigt, gebucht, abgebrochen, storniert, Protokoll erzeugt.

**Datenmodell:**
- `inventory_sessions`: `fiscal_year TEXT`, `seq INT`, `number TEXT GENERATED ALWAYS AS (...)`,
  `UNIQUE (fiscal_year, seq)`, `cancelled_by`, `cancelled_at`, `cancel_reason`, `root_node_id`
  (gewählter Ort), `reversed_by/_at/_reason` (B8), `protocol_attachment_id` (B6). Status-ENUM bekommt
  `reversed`.
- `inventory_number_counters (fiscal_year TEXT PK, last INT)` – beim Anlegen in derselben Transaktion
  `UPDATE … SET last = last + 1 RETURNING last` (Zeilensperre, dadurch lückenlos; scheitert das
  Anlegen, rollt der Zähler mit zurück).
- Verlauf über `record_history` mit `ref_type = 'stocktake'`.

**Rechte:** Liste sehen: wie heute `inventory.book` in der Abteilung **jedes** Orts der Inventur –
zusätzlich `inventory.audit`. Abbrechen: **`inventory.correct`** an mindestens einem Ort + Grund
(heute genügt `inventory.book`; siehe Frage F3). Inventuren anderer Abteilungen erscheinen in der
Liste nicht – die Nummernlücke ist dann für diese Person sichtbar, deshalb zeigt die Liste unten
„x Inventuren anderer Abteilungen nicht angezeigt“ (Anzahl, keine Angaben).

**Altdaten:** Migration 275 nummeriert alle vorhandenen Inventuren nach `created_at` je Geschäftsjahr
(Vorgabe 01.01.) und vermerkt im Verlauf „nachträglich nummeriert (0.82.142)“. Abgebrochene bis
0.82.141 bekommen `cancelled_by/_at` aus `booked_by/_at` (bis 0.82.102 leer → „unbekannt“) und als
Grund „vor 0.82.142 ohne Grund abgebrochen“. `root_node_id` = `from_node_id`, wenn von = bis, sonst
leer (Bereich „von – bis“ der alten Fenster-Inventuren).

### B6 Zählverlauf, Bestätigung, Druck, Protokoll-PDF, Verknüpfung (Z1, Z5, Z6, Z8)

**Was der Anwender sieht:**
- Zählliste: Jede Speicherung ist ein Eintrag. Unter einer Zeile klappt **„Verlauf (3)“** auf:
  „3 – Anna Muster, 03.12. 14:05 · 4 – Ben Beispiel, 03.12. 15:20 (Nachzählung)“. Gilt immer der
  jüngste Eintrag; eine abweichende Nachzählung ist farbig markiert.
- Klassisches Fenster: zählt nicht mehr selbst. Die Taste „Inventur“ öffnet die neue Seite
  (siehe Frage F1).
- Menüband der Zählliste, Gruppe *Drucken*: **Zählliste drucken** (PDF: Inventurnummer, Blatt x von y,
  Lagerorte in Baumreihenfolge, je Zeile Teil, Einheit, Feld für die Menge, wahlweise ohne Soll,
  Unterschriftsfeld je Blatt) und **Protokoll ansehen** (vor dem Buchen als Entwurf, Wasserzeichen
  „Entwurf“).
- **Bestätigen:** Wer gezählt hat, bestätigt mit einem Klick „Ich habe die von mir eingetragenen
  Mengen selbst gezählt.“ (Text mit Fassungsnummer gespeichert). Die Zählliste zeigt „Bestätigt: 2
  von 3 Zählenden“. Buchen geht erst, wenn alle Zählenden bestätigt haben – Ausnahme siehe F2.
- **Protokoll-PDF** entsteht beim Buchen und beim Abbrechen: Firmenkopf (Firmenstammdaten), Nummer,
  Bereich, Geschäftsjahr, angelegt/gebucht (Person, Zeit), Zähltage, Zählende mit Bestätigung, je
  Position Soll, Ist, Differenz, Stückpreis, Wert der Differenz, Nachzählungen, Summen, Abbruchgrund,
  Prüfsumme (SHA-256) und Seitenzahlen; Unterschriftsfelder für den Ausdruck. Es hängt an der Inventur
  und ist nicht löschbar.
- Lagerbewegungen: Bezug „Inventur INV-2026-0007“ als Verweis auf die Zählliste; Filter „Inventur“.
  Jede **gezählte Zeile ohne Abweichung** erscheint als Bewegung **„Zählung ohne Abweichung“** (Menge 0,
  Bestand vorher = nachher).
- **Zuletzt gezählt:** Spalte in der Teileliste, im Lagerortbaum (Kurzansicht des Orts) und in der
  Kurzansicht des Teils: „03.12.2026 (INV-2026-0007)“, „noch nie gezählt“.

**Datenmodell:**
- `inventory_count_entries` (`id uuid v7`, `session_id`, `item_id`, `part_id`, `counted_qty`,
  `counted_by`, `counted_at`, `source` – `page|window|api`, `seen_qty` – was der Absender sah,
  `note`). Nur fortschreibbar. `SubmitCounts` (`stocktake.go:569-609`) schreibt einen Eintrag und
  setzt die Zeile auf den jüngsten Stand (die Spalten `counted_*` bleiben als Spiegel für die
  bestehenden Abfragen). Die Schnittstelle ohne gesehene Werte verliert damit nichts mehr.
- `inventory_confirmations` (`session_id`, `user_id`, `confirmed_at`, `text_version`, `UNIQUE`).
- `stock_movements.stocktake_id uuid REFERENCES inventory_sessions ON DELETE RESTRICT`; neue Art
  `count` (Zählung ohne Abweichung). `BookStocktakeSessionChecked` (`stocktake.go:761`) bucht je
  gezählter Zeile mit Teil entweder `inventory` (Abweichung) oder `count` (keine) mit
  `stocktake_id`; Referenztext „Inventur INV-…“.
- Auslöser auf `stock_movements` BEFORE INSERT: `type IN ('inventory','count')` verlangt
  `stocktake_id` einer Sitzung, die in derselben Transaktion gebucht wird (Status noch `open`, Zeile
  gesperrt) – Z8 in der Datenbank. `InventoryBookAllowed` (`material_book.go:1005`) und `checkMove`
  (`book_batch.go:106`) lehnen `inventory` ab („Inventurbuchungen nur über die Zählliste“). Eine
  `correction` verlangt eine Notiz (Grund) – auch in der Datenbank.
- `spare_part_stock.last_counted_at`, `last_counted_session_id` (beim Buchen gesetzt; bei Storno der
  Inventur auf die vorige Zählung zurück). Für die Teileliste: jüngstes Datum über alle Orte.
- Protokoll: `attachments` mit `ref_type = 'stocktake'`, `doc_kind = 'stocktake_protocol'`,
  `sha256`; erzeugt **nach** dem Commit wie das Wartungsprotokoll; scheitert es, bleibt
  `protocol_pending = true` und ein Nachlauf (stündlich, nicht am Spiegel) holt es nach. Das PDF
  rechnet nur aus festgeschriebenen Daten – es ist reproduzierbar.

**Rechte:** Zählen und bestätigen: `inventory.book` (wie Zählen). Drucken der Zählliste: wer die
Inventur sieht. Protokoll ansehen: `inventory.book` an allen Orten oder `inventory.audit`.

**Altdaten:** Für jede schon gezählte Zeile entsteht ein Eintrag aus den vorhandenen Spalten mit
`source = 'legacy'` und Hinweis „übernommen – frühere Zählungen unbekannt“. Alte Inventur-Bewegungen
bekommen `stocktake_id`, wenn Teil, Ort und Referenz „Inventur <8 Zeichen>“ eindeutig zu genau einer
Sitzung passen (sonst bleibt es leer und der Text gilt). `count`-Bewegungen gibt es für alte
Inventuren nicht; „zuletzt gezählt“ wird aus den gebuchten alten Zeilen (`booked_at`) befüllt.
Alte Inventuren bekommen auf Knopfdruck ein Protokoll mit Vermerk „nachträglich erstellt am …, Wert
und Bestätigung unbekannt“ (siehe F5).

### B7 Recht „Inventurnachweise ansehen“ (für Buchhaltung und Prüfer)

Neues Recht **`inventory.audit`** – „Lager: Inventuren, Protokolle, Inventar zum Stichtag und
Lagerbuch-Prüfung ansehen“, Kategorie Lager, mit Abteilungsebene (gilt für Orte der Abteilung samt
Unterabteilungen). Nur lesend. Migration 275 gibt es allen Rollen mit `inventory.correct` oder
`inventory.admin` (in deren Abteilung) – niemand verliert etwas, Neues sehen zunächst die, die heute
Inventuren buchen. `inventory.admin` umfasst es (Bereichsadministrator).

### B8 Storno als Gegenbuchung (Z7)

**Was der Anwender sieht:**
- In den Lagerbewegungen an einer Zeile (Art Zugang, Abgang, Korrektur, Umlagerung, Verbrauch aus
  Reservierung): **„Stornieren …“** → Grund (Pflicht) → es entsteht eine Zeile **„Storno“** mit
  umgekehrter Wirkung und Verweis „storniert: Buchung vom 03.12. 14:05“; die Ursprungszeile zeigt
  „storniert am … von … (Grund)“. Eine Umlagerung wird mit beiden Seiten storniert.
- Eine gebuchte Inventur: in der Zählliste **„Inventur stornieren …“** → Grund → alle
  Inventurbuchungen der Inventur werden gegengebucht, Status „storniert“, Protokoll erhält einen
  Storno-Nachtrag (neues PDF, das alte bleibt). Einzelne Inventurbuchungen sind nicht stornierbar.
- Ein Storno lässt sich nicht stornieren; eine falsche Stornierung korrigiert man mit einer neuen
  Buchung.

**Datenmodell:** Art `storno`; `stock_movements.cancels_id uuid REFERENCES stock_movements`,
`UNIQUE (cancels_id)` (nur einmal stornierbar), Notiz = Grund (Pflicht, Auslöser). Wirkung:
`qty_after = aktueller Bestand − (qty_after_orig − qty_before_orig)`. Kann den Bestand ins Minus
bringen → Nachfrage „Bestand am Ort wird −2 – trotzdem stornieren?“. Nicht stornierbar: `reserve`,
`unreserve` (gehen über den Vorgang), `count`, `inventory` (nur ganze Inventur), `storno`.
Inventur-Storno in einer Transaktion unter der Inventursperre wie das Buchen; geht nicht, solange am
Bereich eine andere Inventur offen ist.

**Rechte:** Einzelne Buchung: `inventory.correct` am Ort der Buchung (Entscheidung AGENTS Punkt 41:
„Storno `inventory.correct`“). Ganze Inventur: **`inventory.admin`** an allen Orten der Inventur
(Bereichsadministrator; siehe F4).

**Altdaten:** Alte Buchungen sind stornierbar (der Storno trägt den Preis von heute, die alte Zeile
bleibt ohne Preis). Alte Inventuren sind als Ganzes stornierbar, wenn ihre Bewegungen über
`stocktake_id` zugeordnet sind (B6); sonst nicht (Meldung).

### B9 Sperre am ganzen Bereich (Z11)

**Was der Anwender sieht:** Solange eine Inventur offen ist, ist **jeder** Ort im gewählten Bereich
gesperrt – auch ein leerer Ort mit Unterorten und auch ein Ort, der während der Inventur darunter
angelegt würde. Anlegen eines Unterorts, Verschieben in den Bereich hinein oder aus ihm heraus und
Sammelanlegen darunter lehnt das PDH ab: „Am Lagerort „Regal 3“ läuft die Inventur INV-2026-0007 –
bitte erst buchen oder abbrechen.“

**Datenmodell:** `inventory_session_nodes (session_id, node_id, PRIMARY KEY)` – alle Orte des
Bereichs beim Anlegen, auch ohne Zeilen. Funktion `pdh_open_stocktake_for(node uuid) RETURNS uuid`:
offene Inventur, deren Bereich den Ort selbst **oder einen Vorfahren** enthält (rekursiv über
`parent_id`, Tiefe wie `storage_department` begrenzt). Nutzer: `lockedTx` (`book_batch.go:152`),
`GuardStocktake` (`storage/stocktake.go:29`), Rückbuchungs-Auslöser (`250:40`), neu Anlegen
(`storage.go:78`, `bulk.go:27`) und Bearbeiten/Verschieben (`structure.go:120`, alter und neuer
Elternort). Zusätzlich Auslöser BEFORE INSERT auf `stock_movements`: Ort in offenem Bereich und
`stocktake_id` ≠ diese Inventur → Ablehnung (Sperre gilt damit für jeden Weg, auch künftige). Die
geteilte Inventursperre (`pg_advisory_xact_lock_shared`, `book_batch.go:145`) nimmt der Auslöser
selbst, wie heute der Rückbuchungs-Auslöser.

**Rechte:** unverändert.

**Altdaten:** Offene Inventuren beim Update bekommen ihre Orte aus `from/to` neu berechnet
(`resolveRange`) – ein Unterort, der seit dem Anlegen dazukam, ist ab dann gesperrt. Liegen in einem
solchen Ort schon Buchungen nach dem Anlegen, vermerkt die Migration das im Verlauf der Inventur.

### B10 Verfahrensdokumentation, Inventurrichtlinie, Rechtsquellen (Z13, Z14)

**Was der Anwender sieht:**
- Neues Handbuchkapitel **„Inventur – Verfahrensdokumentation“** (`id="inventur-verfahren"`,
  `data-pages="inventory-stocktake inventory-movements"`): Ablauf (Anlegen → Zählen → Bestätigen →
  Buchen/Abbrechen → Protokoll), was festgeschrieben ist und wie, Nummernkreis, Bewertung (Preis zum
  Buchungszeitpunkt, Bilanzbewertung bei der Buchhaltung), Storno, Sperre, Aufbewahrung (10 Jahre,
  Datensicherung allein deckt das nicht – Hinweis auf Auslagerung bzw. Archiv), Lagerbuch prüfen,
  Rollen und Rechte, Grenzen (kein Inventurplan bis Paket B). Jede Rechtsaussage mit Quelle und
  Kennzeichen; [S]/[U] als „Praxisempfehlung“ formuliert. „So geht's“-Kästen für Zählen, Bestätigen,
  Stornieren, Inventar zum Stichtag. Neues Kapitel in `helpChapterIDs` (`help.go:50`), Skizzen in
  `widgets/help_figures.gohtml` (Zählliste mit Verlauf, Liste aller Inventuren).
- **Inventurrichtlinie:** als Dokument im Bereich Wissen (Managementsysteme, Art „Arbeitsanweisung“,
  `ms.go`) mit Fassungen, Freigabe und Lesebestätigung – das PDH legt beim Update einen **Entwurf**
  „Inventurrichtlinie (Muster)“ an, den der Betrieb ausfüllt und freigibt (keine neue Funktion, die
  Dokumente können Fassungen und Freigabe schon). Siehe F6.
- **Rechtsquellen im Bereich Wissen:** siehe Abschnitt 5 und F7.

---

## 5. Rechtsquellen

Alle Links abgerufen am 09.12.2026 (Stand der Quelle). Kennzeichen aus dem Prüfbericht:
**[G]** Gesetzestext gelesen · **[V]** Verwaltungsanweisung (über Wiedergabe) · **[S]** Fachquelle ·
**[U]** unsicher, Original nicht gelesen.

| Quelle | Fundstelle | Link | Kz. | Wofür in Paket A | Handbuch (Abschnitt) | Wissen (Eintrag) |
|---|---|---|---|---|---|---|
| HGB §239 | Abs. 2 (vollständig, richtig, zeitgerecht, geordnet), Abs. 3 (keine Veränderung, die den ursprünglichen Inhalt nicht erkennen lässt), Abs. 4 (Datenträger) | https://www.gesetze-im-internet.de/hgb/__239.html | G | Zählverlauf, Festschreibung, Storno, lückenlose Nummer | Verfahren › Festschreibung; Storno; Nummern | „HGB §239 – Führung der Handelsbücher“ |
| HGB §240 | Abs. 1, 2 (Inventar, Geschäftsjahr), Abs. 4 (Gruppenbewertung) | https://www.gesetze-im-internet.de/hgb/__240.html | G | Wert je Position, Inventar zum Stichtag, Geschäftsjahr | Bewertung; Geschäftsjahr | „HGB §240 – Inventar“ |
| HGB §241 | Abs. 2 (permanente Inventur, Zähltag im Lagerbuch) | https://www.gesetze-im-internet.de/hgb/__241.html | G | Inventur nur aus Zählung, „zuletzt gezählt“, Zählung ohne Abweichung | Zählen; Zuletzt gezählt | „HGB §241 – Inventurvereinfachungsverfahren“ |
| HGB §257 | Abs. 1 Nr. 1, Abs. 4 (10 Jahre Inventare, Lagerbuch, Verfahrensdokumentation; 8 Jahre Belege) | https://www.gesetze-im-internet.de/hgb/__257.html | G | Löschsperre, Aufbewahrung Protokolle | Aufbewahrung | „HGB §257 – Aufbewahrung“ |
| AO §146 | Abs. 1 (vollständig, zeitgerecht, geordnet), Abs. 4 (Unveränderbarkeit) | https://www.gesetze-im-internet.de/ao_1977/__146.html | G | Festschreibung, Storno, lückenlose Nummer | Festschreibung | „AO §146 – Ordnungsvorschriften“ |
| AO §147 | Abs. 1, 3 (Aufbewahrung, Fristen) | https://www.gesetze-im-internet.de/ao_1977/__147.html | G | Löschsperre | Aufbewahrung | „AO §147 – Aufbewahrung“ |
| EStR 2025 R 5.3 | Abs. 1 (Stichtagsinventur, Sperre in der Praxis) | https://www.steuerschroeder.de/steuergesetze/estr/5.3 | V | Sperre des Bereichs | Sperre | „R 5.3 EStR – Bestandsaufnahme des Vorratsvermögens“ |
| EStH 2025 H 5.3 | „Permanente Inventur“ (Protokoll, von den Zählenden unterzeichnet; Zähltag im Lagerbuch) | https://www.steuerschroeder.de/steuergesetze/esth/5.3 | V | Protokoll, Bestätigung je Person, Zähltag | Protokoll; Bestätigen | „H 5.3 EStH – Permanente Inventur“ |
| GoBD Rz. 107–110 | Unveränderbarkeit, Protokollierung von Änderungen (BMF 28.11.2019, geändert 11.03.2024 und 14.07.2025) | https://www.haufe.de/id/norm/grundsaetze-zur-ordnungsmaessigen-fuehrung-und-aufbewahrung-8-unveraenderbarkeit-protokollierung-von-aenderungen-HI16886309_p8.html | S | Festschreibung, Siegel, Storno | Festschreibung (als Praxisempfehlung formuliert) | „GoBD – Unveränderbarkeit“ |
| GoBD Rz. 151 ff. | Verfahrensdokumentation | https://www.ihk.de/wiesbaden/recht/rechtsberatung/steuern/gobd-was-ist-zu-tun--5277818 | S | Handbuchkapitel, Inventurrichtlinie | Kapitelanfang | „GoBD – Verfahrensdokumentation“ |
| Muster-Inventuranweisung (IWW) | Sperre, Zählliste, Protokoll, Unterschriften | https://www.iww.de/bbp/archiv/muster-fuer-eine-inventuranweisung-inventuranweisung-fuer-die-stichtagsinventur-des-vorratsvermoegens-f24147 | S | Zählliste, Abbruch mit Grund, Sperre | Zählliste drucken (Praxisempfehlung) | „Muster-Inventuranweisung“ |

**Vor der Übernahme im Original prüfen** (Bericht Abschnitt 5): GoBD-Volltext (Rz. 107–110, 151 ff.);
ob eine elektronische Bestätigung die Unterschrift nach H 5.3 EStH ersetzt – bis dahin formuliert das
Handbuch: „Die elektronische Bestätigung ist im Gesetz nicht ausdrücklich geregelt; drucken Sie das
Protokoll aus, lassen Sie es unterschreiben und legen Sie den Scan an der Inventur ab.“ (Upload eines
unterschriebenen Scans als zusätzlicher Anhang, ebenfalls nicht löschbar.)

**Wo es erscheint:** Im Handbuch steht am Ende des Kapitels „Inventur – Verfahrensdokumentation“ der
Abschnitt **„Rechtsgrundlagen“** mit dieser Tabelle (ohne Spalte „Wissen“); jede Aussage im Text
verweist mit Kennzeichen darauf. Im Bereich Wissen je Quelle ein Eintrag mit Titel, Fundstelle,
Link, „abgerufen am“, Kennzeichen und Art (Gesetz / Verwaltung / Praxisempfehlung) – Form siehe F7.

---

## 6. Ansätze für die Festschreibung

| | A: nur Auslöser | B: nur Prüfsummenkette | **C: Auslöser + Tagessiegel (Empfehlung)** |
|---|---|---|---|
| Wie | BEFORE UPDATE/DELETE lehnt ab, FK auf RESTRICT | Jede Zeile trägt Hash der Vorgängerzeile, Prüfseite | Auslöser wie A; nachts ein Siegel je Tag, verkettet; Prüfseite |
| Schützt vor | Fehlern im Programm, Fremdprogrammen mit normalem Datenbankkonto | – (erkennt nur) | beides |
| Erkennt Eingriffe mit Administratorrechten (Auslöser abgeschaltet, `session_replication_role`) | nein | ja | ja |
| Tempo | ohne Einbuße | Kette je Zeile zwingt alle Buchungen in eine Reihe (Sperre auf den letzten Hash) – bremst parallele Buchungen und Inventuren | Buchung ohne Einbuße; Siegel nachts, rund 1 s je 10 000 Zeilen |
| Aufwand | klein | mittel; Umhängen (recmove) bricht die Kette | mittel; Umhängungen eigene versiegelte Tabelle |
| Nachweis für den Prüfer | „Datenbank lässt es nicht zu“ – schwer zu zeigen | Prüfseite | Prüfseite + Auslöser |

**Empfehlung C.** Die Auslöser machen Änderungen im Alltag unmöglich, das Siegel macht einen Eingriff
mit Administratorrechten **erkennbar** – genau das verlangen GoBD Rz. 107–110 [S] („nicht ohne
Kenntlichmachung“). Eine Kette je Zeile (B) ist für ein Lager mit Terminals und Sammelbuchungen zu
teuer. Optional später: das Tagessiegel per Mail an eine feste Adresse oder in die Datensicherung
schreiben, damit es außerhalb der Datenbank liegt.

**Weitere Abwägung Reservierungsverbrauch (B3):** (a) Folgebuchung `consume` bestandsneutral
(Empfehlung: Reservierung bleibt sichtbar, Bestandslogik unverändert); (b) Reservierung als eigene
Tabelle außerhalb des Lagerbuchs und erst beim Verbrauch `out` buchen – würde den Bestand am Ort
während der Reservierung falsch zeigen und das Verhalten seit 0.82.97 umwerfen; verworfen.

---

## 7. Risiken

### R1 Wege, die heute UPDATE oder DELETE auf `stock_movements` machen (vollständig)

| # | Stelle | Was | Umgang |
|---|---|---|---|
| 1 | `internal/modules/inventory/reservations.go:188-190` | `ConsumeReservations`: Art und Notiz ändern | B3: Folgebuchung `consume` |
| 2 | `internal/modules/inventory/reservations.go:224-226` | `ConsumeReservation`: dasselbe für eine Reservierung | B3 |
| 3 | `internal/core/recmove/recmove.go:807` | Umwandeln: `fault_id`/`ticket_id` umhängen | B2: einzige erlaubte Änderung, mit `SET LOCAL pdh.movement_relink`, Protokoll in `stock_movement_relinks` |
| 4 | `internal/core/recmove/recmove.go:778` | löscht danach den alten Vorgang (FK SET NULL wäre UPDATE) | nach 3 keine Bewegung mehr am alten Vorgang – unkritisch; RESTRICT fängt Fehler |
| 5 | FK `ON DELETE SET NULL` `032:26`, `035:28` (`maintenance_task_id`) | Wartungsauftrag löschen: `maintenance/repo_tasks.go:329`; Plan ruhen lassen: `maintenance/repo_plans.go:392-395` | vorher prüfen „Material gebucht“ → Meldung; `repo_plans.go:392` um `NOT EXISTS (stock_movements …)` ergänzen |
| 6 | FK `ON DELETE SET NULL` `038:71` (`task_id`) | Aufgabe löschen: `tasks/model.go:250` | Prüfung + Meldung „Aufgabe mit Lagerbuchungen – bitte archivieren“ |
| 7 | FK `ON DELETE SET NULL` `034:26`, `036:26` (`ticket_id`, `fault_id`) | kein Löschweg in der Oberfläche (AGENTS Punkt 42), nur recmove (4) | RESTRICT |
| 8 | FK `ON DELETE SET NULL` `132:118` (`infrastructure_id`) | Anlage löschen über `record_state.go:479` – heute schon durch `checkDeletable` (`record_state.go:321-379`) verhindert, die Datenbank erzwingt es aber nicht | RESTRICT |
| 9 | `bm_issues.movement_id ON DELETE CASCADE` (`270:66`) | nur Folge eines Löschens | entfällt mit B2 |
| 10 | Testaufräumen: 55 Stellen in 29 Testdateien löschen/ändern `stock_movements` bzw. Inventuren (u. a. `internal/web/material_book_integration_test.go`, `stocktake_rights_integration_test.go`, `modules/*/resolve_parts_atomic_integration_test.go`) | Labor-Datenbanken `pdh_test*` | Auslöser erlaubt DELETE nur, wenn `current_database() LIKE 'pdh\_test%'` **und** `current_setting('pdh.test_purge', true) = 'on'`; Testhelfer setzt das. Produktion heißt `pdh` – bitte bei der Prüfung bestätigen |
| 11 | `deploy/lab/last -cleanup` (Lasttest) | räumt Labor-Daten | wie 10 |

Auf `inventory_session_items` und `inventory_sessions`: `stocktake.go:600-601` (Zählen),
`stocktake.go:735` (Teil ergänzen), `stocktake.go:820` (buchen), `stocktake.go:832` (abbrechen) – alle
an offenen Sitzungen, bleiben erlaubt; CASCADE `028:28` wird RESTRICT. Kein Codeweg löscht Inventuren.

### R2 Auswertungen, die den umgeschriebenen Verbrauch voraussetzen

Zählen heute `out` (aus `reserve` umgeschrieben) als Verbrauch und müssen `consume` mitzählen (Sicht
`stock_consumption`): `internal/modules/faults/actions.go:96`, `internal/modules/tickets/resolve.go:167`,
`internal/modules/tasks/resolve.go:170-172`, `internal/modules/maintenance/repo_tasks.go:426-427`,
`internal/web/parts.go:847-849`, `internal/web/maintenance_protocol.go:255-258`,
`internal/web/record_links.go:500-503`, `internal/web/infra_history.go:248`,
`internal/web/copilot_suggest.go:407-408` (zählt `reserve` schon als Verbrauch – dann doppelt!),
Filter `internal/web/stock_movements_list.go:41-43`. Ein Wächtertest sucht künftig `type = 'out'` in
Verbrauchsabfragen außerhalb der Sicht.

### R3 Leistung

Bewegung `count` für jede gezählte Zeile ohne Abweichung: eine Inventur über 5 000 Plätze erzeugt
5 000 Bewegungen in einer Transaktion (heute nur die Abweichungen). Mit Sammel-INSERT vertretbar
(< 2 s); im Lasttest prüfen. Die Bereichsprüfung über Vorfahren (B9) läuft bei jeder Buchung – mit
Index auf `inventory_session_nodes(node_id)` und nur bei offenen Inventuren.

### R4 ENUM-Werte in einer Migration

`consume`, `count`, `storno`, `reversed` kommen per `ALTER TYPE … ADD VALUE` in 275; sie dürfen dort
nicht in CHECK-Bedingungen oder Datenänderungen benutzt werden (`pkg/database/migrations.go:212-221`,
eine Transaktion je Migration). Prüfungen deshalb in PL/pgSQL-Auslösern; wenn der Bau einen
Wert schon in der Migration braucht, eine zweite Migration 276 (dann bei der Merge-Prüfung gegen
reservierte Nummern abgleichen).

### R5 Restore und Spiegel

`pg_dump` legt Auslöser nach den Daten an – eine Wiederherstellung scheitert nicht. Das Tagessiegel
darf nur am aktiven Server laufen. Nach einer Wiederherstellung aus einer älteren Sicherung fehlen
Siegel der späteren Tage; die Prüfseite zeigt das als „Lücke nach Wiederherstellung am …“ statt als
Manipulation (Wiederherstellung steht im Server-Protokoll).

### R6 Löschbarkeit verschärft sich für Anwender

Wartungsaufträge und Aufgaben mit Lagerbuchungen ließen sich bisher löschen; künftig nicht mehr.
Handbuch „Sperren, Deaktivieren & Löschen“ (`help.gohtml:2517`) und Änderungsprotokoll
(`### Geändert`) nennen das.

### R7 Aufbewahrung über die Datensicherung hinaus

Bis 365 Sicherungen (`backup.go:1318`) decken keine 10 Jahre. Da das PDH selbst nichts löscht, liegen
die Daten in der Datenbank 10 Jahre; die Datensicherung sichert den jeweils jüngsten Stand. Das
Handbuch sagt das ausdrücklich und empfiehlt eine jährliche Archivsicherung nach dem Jahresabschluss.

---

## 8. Offene Fragen an den Anwender

Nur Fragen, deren Antwort das Gebaute ändert – je mit Empfehlung.

**F1 Klassisches Inventurfenster:** Soll das Fenster in der klassischen Oberfläche weiter zählen
können (dann mit Zählverlauf und Schutz vor Überschreiben wie die neue Seite) oder nur noch auf die
neue Seite „Inventur“ weiterleiten?
*Empfehlung:* nur weiterleiten. Das Fenster kennt keine Bestätigung, keinen Druck und kein
Protokoll; zwei Wege doppelt zu pflegen bringt Prüfern nichts.

**F2 Bestätigung der Zählenden:** Muss vor dem Buchen jede Person bestätigt haben, die gezählt hat?
Was gilt, wenn jemand nicht mehr erreichbar ist (Urlaub, ausgeschieden)?
*Empfehlung:* Pflicht. Ausnahme: Wer bucht, darf mit Pflichtgrund „ohne Bestätigung von …“ buchen;
das steht deutlich im Protokoll, und der unterschriebene Ausdruck kann als Scan nachgereicht werden.

**F3 Abbrechen einer Inventur:** Heute darf jeder abbrechen, der zählen darf. Künftig nur mit
Korrekturrecht und Grund (Bericht Zeile 19)?
*Empfehlung:* ja, `inventory.correct` + Grund. Ausnahme: Wer die Inventur angelegt hat, darf sie mit
Grund abbrechen, solange noch nichts gezählt ist (Fehlgriff beim Anlegen).

**F4 Wer darf eine gebuchte Inventur stornieren?**
*Empfehlung:* nur der Bereichsadministrator `inventory.admin` an allen Orten der Inventur – kein neues
Recht. Einzelne Buchungen weiter mit `inventory.correct` (wie am 30.11.2026 entschieden).

**F5 Alte Inventuren (vor dem Update):** Sollen sie ein nachträgliches Protokoll bekommen (gekennzeichnet
„nachträglich erstellt, ohne Wert und Bestätigung“)?
*Empfehlung:* ja, aber nur auf Knopfdruck je Inventur, nicht automatisch – dann entsteht kein Papier,
das niemand braucht.

**F6 Inventurrichtlinie:** Reicht ein freigegebenes Dokument im Bereich Wissen (Managementsysteme, mit
Fassungen, Freigabe und Lesebestätigung), das das PDH als Muster-Entwurf anlegt – oder soll es ein
eigenes Formular mit festen Feldern (Stichtag, Verantwortliche, Wertgrenze …) geben?
*Empfehlung:* Dokument im Bereich Wissen jetzt; feste Felder erst mit Paket B/C, wenn Plan und
Wertgrenze im PDH stehen.

**F7 Rechtsquellen im Bereich Wissen:** Das Rechtskataster (Punkt 43) ist noch nicht gebaut. Soll
Paket A (a) eine **kleine Liste „Rechtsquellen“** im Bereich Wissen bauen (Tabelle mit Titel,
Fundstelle, Link, abgerufen am, Kennzeichen G/V/S/U, Art; Rechte `legal.view`, `legal.edit`,
`legal.admin` wie für Punkt 43 entschieden; Startbestand: die 11 Quellen aus Abschnitt 5), die das
Rechtskataster später erweitert – oder (b) die Quellen als Dokument „Rechtsgrundlagen Inventur“ in den
Managementsystemen ablegen?
*Empfehlung:* (a). Sie ist der Grundstein des Rechtskatasters, das Handbuch kann je Quelle
verlinken, und Ihr Auftrag „immer in die Wissensdatenbank“ wird dauerhaft erfüllbar. Erinnerungen,
Verantwortliche und Prüfzyklen bleiben beim Rechtskataster (Paket 5).

**F8 Preis „0“:** Viele Teile haben den Stammpreis 0 (Vorgabe aus `007:25`). Sollen Zählliste und
Protokoll solche Positionen als „ohne Preis“ ausweisen und beim Buchen der Inventur warnen („12
Positionen ohne Preis – Wert der Differenzen unvollständig“), oder das Buchen dann sperren?
*Empfehlung:* ausweisen und warnen, nicht sperren – sonst bleibt der Bereich wegen fehlender
Stammdaten gesperrt.

---

## 9. Bauaufgaben (grob)

1. **Migration 275 Schema:** Geschäftsjahr (B1), Spalten an `stock_movements` (Preis, `stocktake_id`,
   `cancels_id`), ENUM-Werte, neue Tabellen (`inventory_count_entries`, `inventory_confirmations`,
   `inventory_session_nodes`, `inventory_number_counters`, `stock_movement_relinks`, `ledger_seals`),
   Spalten an `inventory_sessions`/`_items`/`spare_part_stock`, Recht `inventory.audit` (B7) samt
   Vergabe, ggf. `legal.*` (F7). Eintrag in `migrations/checksums.txt`.
2. **Migration 275 Altdaten:** Nummern nachtragen, Abbruchdaten, Zähleinträge `legacy`,
   `stocktake_id` zuordnen, „zuletzt gezählt“, Bereichsorte offener Inventuren – **dann** FKs auf
   RESTRICT und Auslöser einschalten, Ur-Siegel.
3. **Kern Lager:** Preis in `bookTx` und im Rückbuchungs-Auslöser; `consume` statt UPDATE (B3) und
   Sicht `stock_consumption` samt aller Auswertungen (R2); Storno (B8); `inventory` nur aus Zählung,
   Pflichtgrund Korrektur (B6/Z8); Bereichssperre (B9) in Kern, Auslösern und Lagerort-Wegen.
4. **Kern Inventur:** Nummer beim Anlegen, Zähleinträge, Bestätigung, Buchen mit `count`/`inventory`
   und `stocktake_id`, Abbrechen mit Grund, Inventur-Storno, Verlauf.
5. **Löschwege:** Prüfungen mit Meldung in `repo_tasks.go:319`, `repo_plans.go:392`, `tasks/model.go:249`;
   `recmove` mit Umhäng-Freigabe; Testhelfer zum Aufräumen (R1 Zeilen 10–11).
6. **Seiten:** Liste aller Inventuren, Zählliste mit Verlauf/Bestätigung/Drucken, Lagerbewegungen
   (Preis, Wert, Storno, Verweis), Inventar zum Stichtag, Lagerbuch prüfen, „zuletzt gezählt“ in
   Teileliste/Baum/Kurzansicht, Feld Geschäftsjahr; klassisches Fenster nach F1. Beide Stile, hell
   und dunkel, 320–1366 px; Menüband (`stocktakeActs`, `stock_stocktake.go:947`).
7. **PDF:** Zählliste und Protokoll mit fpdf nach Vorbild `maintenance_protocol.go`; Nachlauf für
   ausstehende Protokolle; Tagessiegel-Nachtlauf (nicht am Spiegel).
8. **Rechtsquellen und Handbuch:** Kapitel „Inventur – Verfahrensdokumentation“, Anpassungen
   „Inventur“, „Lagerbewegungen“, „Sperren, Deaktivieren & Löschen“, „Firmenstammdaten“,
   „Administration“ (neue Rechte); Rechtsquellen nach F7; Muster-Inventurrichtlinie nach F6;
   `CHANGELOG.md` 0.82.142 (`### Neu`, `### Geändert`, `### Sicherheit`), `VERSION`.
9. **Tests:** Auslöser (UPDATE/DELETE abgelehnt, Umhängen erlaubt, Frist), Nummern lückenlos unter
   Last, Zählverlauf über alle drei Wege, Bereichssperre mit neuem/verschobenem Unterort, Storno
   (einzeln, Umlagerung beidseitig, ganze Inventur), Wertspalten, Inventar zum Stichtag, Siegel und
   Prüfseite (Eingriff mit abgeschaltetem Auslöser wird erkannt), Wächter gegen `UPDATE
   stock_movements` und Verbrauchsabfragen ohne Sicht; Browserprüfung.
