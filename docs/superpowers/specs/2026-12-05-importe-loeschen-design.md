# Importe eines Fremdsystems löschen – Entwurf, 05.12.2026

Stand: `main` 0.82.112. Nur Entwurf, kein Code. Die Entscheidungen des Anwenders vom 05.12.2026 stehen in
Abschnitt 11 und sind in die Abschnitte 2 bis 10 eingearbeitet. Plan:
`docs/superpowers/plans/2026-12-05-importe-loeschen.md`. Gebaut wird nach dem 12.12.2026.

## 1. Absicht und Warum

Wunsch des Anwenders (04.12.2026): „zentrale löschfunktion um alle importierten Einträge eines fremdsystems zu
löschen“. Anlass: An einem Abgleich-Profil war ein Parameter falsch. Es kamen zu viele fehlerhafte Vorgänge herein.
Klarstellung vom selben Tag: Wer normal angelegte Vorgänge sieht, sieht importierte genauso – keine Sonderregel.

Heute lässt sich ein solcher Fehlimport nicht zurücknehmen:

- Störungen und Tickets haben keine Löschfunktion. Nur Rüstzeiten löscht der Bereichsadministrator einzeln.
- Ein Profil zu löschen löscht nur Profil, Verknüpfungen, Warteliste und Läufe. Die Vorgänge bleiben stehen.
- „Auf alle bisherigen Importe anwenden“ ordnet nur neu ein (Abschnitt 3.3). Was nie hätte hereinkommen dürfen,
  bleibt.

## 2. Ziele, Nicht-Ziele, Anti-Ziele

**Ziele**

1. Alle Vorgänge, die ein Profil angelegt hat, in einem Auftrag endgültig löschen – samt allem, was nur zu ihnen
   gehört (Verlauf, Kategorien, Feldwerte, übernommene Kommentare, abgeleitete Stillstände).
2. Auswahl eingrenzbar: Art, Zeitraum der Übernahme, Zustand, und „nach der jetzigen Einrichtung nicht mehr in der
   Quelle“ (genau der Fall „falscher Parameter“).
3. Vorschau mit Zahlen je Art, bevor etwas geschieht. Die Vorschau läuft durch denselben Code wie die Ausführung und
   rollt zurück (wie beim rückwirkenden Anwenden).
4. Auch Importe eines schon gelöschten Profils lassen sich finden und löschen.
5. Protokoll: wer, wann, welches Profil, wie viele je Art, was stehen blieb und warum – auch nach dem Löschen des
   Profils lesbar (eigene Protokolltabelle, Abschnitt 8).
6. Vor jedem Löschen legt das PDH selbst eine Datensicherung an. Ohne fertige Sicherung wird nichts gelöscht.
7. Danach wählt man, ob die Quelle die gelöschten Meldungen wieder liefern darf (vorbelegt: neu einlesen). Das Profil
   bleibt angehalten, bis es jemand nach einem Trockenlauf wieder scharf schaltet.

**Nicht-Ziele**

- Kein Papierkorb mit Wiederherstellen. Rückweg ist die Pflichtsicherung (Abschnitt 6.5).
- Kein Löschen einzelner Vorgänge außerhalb dieses Auftrags (Störung/Ticket einzeln löschen bleibt ein eigener Wunsch).
- Keine Änderung an Sichtbarkeit oder Rechten importierter Vorgänge im Alltag.
- Kein Werkzeug im KI-Zugang (MCP) und keine Route in `/api/v1`.

**Anti-Ziele (darf nie passieren)**

- Nie einen normal angelegten Vorgang treffen. Ausgewählt wird nur über die Herkunft des Profils (Abschnitt 3.2),
  nie über Titel, Anlage oder Zeitraum allein.
- Nie stillschweigend einen Vorgang löschen, an dem eine Person im PDH gearbeitet hat (Abschnitt 5).
- Nie Material- oder Zeitbuchungen verlieren: Vorgänge mit verbrauchtem Material oder Zeitbuchungen werden nie
  gelöscht, auch nicht angekreuzt.
- Nie einen Vorgang löschen, der zusätzlich mit einem anderen Profil verknüpft ist.
- Nie löschen, ohne dass die Sicherung davor fertig ist.
- Nie ins Fremdsystem schreiben – weder Löschen noch Rückmeldung, noch ausstehende Einträge der Warteliste.
- Nie Hinweise, Mails oder Push-Nachrichten auslösen.
- Nie am Spiegel oder in der Wartungssperre laufen.

## 3. Bestand (am Code geprüft)

### 3.1 Abgleich

- Profile `sync_profiles` (mit `department_id`), Verknüpfungen `sync_links` (Fremdschlüssel ↔ `ref_type`/`ref_id`,
  Arten `ticket`, `fault`, `setup`, `clean`, `downtime` seit Migration 242), Warteliste `sync_outbox`, Läufe
  `sync_runs` (Richtungen `herein`, `hinaus`, `test`, `umstellen`), übernommene Kommentare `sync_comment_imports`.
  Alle hängen mit `ON DELETE CASCADE` am Profil bzw. an der Verknüpfung. Folge: Nach dem Löschen eines Profils gibt
  es weder seine Läufe noch die Kennzeichnung übernommener Kommentare. Das Protokoll dieses Pakets braucht deshalb
  eine eigene Tabelle ohne Fremdschlüssel aufs Profil (Abschnitt 8), und übernommene Kommentare werden zusätzlich
  über den Verlauf erkannt (Abschnitt 5).
- `Store.DeleteProfile` (`internal/modules/extsync/store.go`) löscht nur die Profilzeile; der Rest geht per Kaskade.
  Route `POST /sync/{id}/delete-web`, Recht `sync.admin` am Profil (`gateRules`, `SyncDeleteWeb`). Der Kommentar dort
  sagt ausdrücklich: Vorgänge im PDH und Daten im Fremdsystem bleiben.
- Verknüpfung mit gelöschtem Vorgang: Der nächste Lauf meldet `LinkErrRecordGone` („Datensatz im PDH nicht mehr
  vorhanden“) und legt **nichts neu an** (`processChanged`, `inbound.go`). Ohne Verknüpfung gilt die Zeile beim
  nächsten Lesen als neu.
- Auslöser ins Fremdsystem (`pdh_sync_enqueue`, `trg_pdh_syncback`, Migrationen 158, 231, 253) hängen an INSERT und
  UPDATE, nicht an DELETE. Sie schweigen, wenn die Transaktion `pdh.sync_origin = '1'` setzt. Hinweise schweigen mit
  `pdh.sync_silent = '1'`.

### 3.2 Herkunft eines importierten Vorgangs

- Spalte `origin = 'sync'` an `tickets`, `faults` (Migration 202), `setup_times` (243), `downtimes` (235).
  `origin_label` sagt nicht, welches Profil.
- Das Profil steht im Verlaufseintrag `record_history.action = 'sync_origin'`, Text beginnt mit
  `<Profil-ID>|<Fremdschlüssel>|Aus …`. Er überlebt das Löschen des Profils (Verlauf hat keinen Fremdschlüssel).
  Damit sind auch Importe gelöschter Profile eindeutig einem Profil zuzuordnen.
- Auswahlregel für dieses Paket: Vorgang hat `origin = 'sync'` **und** (Verknüpfung des Profils **oder**
  `sync_origin`-Eintrag mit dessen Kennung). Beides zusammen schließt normal angelegte Vorgänge aus.

### 3.3 „Auf alle bisherigen Importe anwenden“ (seit 0.82.101/0.82.104) – reicht es?

`retro.go`, `retro_archive.go`, `sync_retro.go`: liest alle Zeilen der Quelle neu, wandelt Arten um
(`recmove.Convert`), berichtigt Anlage, Kategorie, Status, Ende, Zuständigkeit, Kommentar-Einordnung. Vorschau =
Ausführung mit Rücknahme, Auftrag im Hintergrund, `Runner.Exclusive`, Fingerabdruck der Einrichtung.

Es **reicht**, wenn der falsche Parameter eine Zuordnung war (Art, Anlage, Status, Beendet am, Kategorie).
Es **reicht nicht**, wenn zu viel hereinkam:

- Zeilen, die die Quelle nach der Berichtigung nicht mehr liefert (Filter, Tabelle, Stichtag, Zeitfenster), zählt es
  als `NotInSource` – „unverändert“. Sie bleiben.
- Falsche Schlüsselspalten erzeugen Dubletten. Retro führt nichts zusammen.
- Es gibt keine Zielart „nicht übernehmen“.

Wiederverwendbar: der Ablauf (Auftrag, Vorschau mit Rücknahme, Fortschrittskarte, Protokoll in `sync_runs`) und die
Menge `NotInSource` als Auswahl „nicht mehr in der Quelle“.

### 3.4 Was an einem Vorgang hängt

Vollständige Liste schon vorhanden: `internal/core/recmove/tables.go` (`fkRefs`, `polyRefs`, `Excluded`), bewacht
von `TestReferenceListComplete` gegen `information_schema`. Für das Löschen wichtig:

| Bezug | heute beim DELETE | Bedeutung fürs Löschen |
|---|---|---|
| `ticket_comments`, `fault_comments`, `ticket_actions`, `fault_actions` | CASCADE | übernommene gehen mit; von Personen = „bearbeitet“ |
| `*_pending_parts` (Reservierungen) | CASCADE, Auslöser bucht zurück (`pdh_reservation_return`), lehnt bei laufender Inventur ab (P0001, Migration 250) | Reservierung = „bearbeitet“ |
| `stock_movements.ticket_id/fault_id` | SET NULL | verbrauchtes Material: **nie löschen** |
| `time_entries`, `work_sessions` | ohne Fremdschlüssel | Zeitbuchung: **nie löschen** |
| `attachments` | ohne Fremdschlüssel, Datei auf Platte | „bearbeitet“ |
| `tasks.linked_ticket_id/linked_fault_id` | SET NULL | Aufgabe einer Person = „bearbeitet“ |
| `tickets.linked_fault_id` ↔ `faults.linked_ticket_id` | SET NULL | beide im selben Auftrag: beide; sonst gesperrt |
| `downtimes.fault_id` | SET NULL | Stillstand mit `origin = 'sync'` derselben Störung geht mit; vom Terminal = gesperrt |
| `setup_times.fault_id` | SET NULL | gesperrt (Störung aus einer Rüstzeit) |
| `energy_threshold_state`, `it_net_alarm_state`, `app_requests` | SET NULL | gesperrt (kommt bei Importen nicht vor) |
| `record_history`, `record_categories`, `record_field_sets/values`, `infrastructure_comments`, `record_external_parties`, `chat_message_links`, `deck_sync_markers`, `microsoft_calendar_links`, `push_alerts`, `global_dashboard_actions`, `terminal_vorgang_people`, `app_id_aliases`, `app_steps`, `deletion_requests`, `record_change_queue` | ohne Fremdschlüssel | mit löschen (sonst Waisen) |
| `record_moved` (Weiterleitung nach Umwandeln) | ohne Fremdschlüssel | Einträge mit `new_id` bzw. `old_id` des Vorgangs löschen |
| `sync_links`, `sync_comment_imports`, `sync_outbox` | – | siehe 6.3 |

Vorbild für das Aufräumen polymorpher Bezüge: `SetupDeleteWeb` (Rüstzeit) und `mover.poly` (`recmove.go`).

### 3.5 Löschwege heute

- Bereichsadministrator löscht einzeln: Rüstzeit (`setup.admin`), Wartungsauftrag (`maintenance.admin`), KVP, …
  (`gateRules` in `perm_gate.go`). Störung, Ticket, Stillstand: kein Weg.
- Löschvormerkung, „Sofort endgültig löschen“, Bereinigungslauf (`record_state.go`, `deletion_requests`) gelten nur für
  **Stammdaten** (Anlagen, Teile, Firmen …), nicht für Vorgänge.
- Archiv (0.82.102): `archived_at`, Zurückholen mit `*.reopen`. Archivierte Vorgänge bleiben an der Anlage sichtbar –
  für Fehlimporte also kein Ersatz.

## 4. Ansätze

### A – Endgültig löschen im Auftrag, mit Vorschau (Empfehlung)

Ein Auftrag je Profil löscht die ausgewählten Importe Vorgang für Vorgang, je Vorgang eine Transaktion. Vorschau
läuft durch denselben Code und rollt zurück. Bearbeitete Vorgänge bleiben und werden gelistet.

- Für: passt zum Bestand (Retro-Muster, Referenzliste von recmove samt Wächtertest). Keine neue Sichtbarkeitsregel.
  Listen, Auswertungen, Leitstand, KI-Zugang müssen nichts lernen. Klein und prüfbar.
- Gegen: endgültig. Rückweg nur über die Datensicherung – deshalb Pflichtsicherung vorher (Entscheidung 5).

### B – Erst ausblenden mit Frist, dann endgültig (Papierkorb)

Neue Spalte „gelöscht am“ an vier Vorgangstabellen. Nach z. B. 30 Tagen löscht der Nachtlauf.

- Für: rückholbar ohne Sicherung.
- Gegen: Jede Liste, Zählung, Auswertung, Startseiten-Kachel, Strg+K, Leitstand, Schnittstelle und der KI-Zugang
  müsste die neue Spalte beachten – Hunderte Abfragen. Ein übersehener Weg zeigt „gelöschte“ Vorgänge weiter. Genau
  diese Art Lücke hat das Projekt mehrfach eingeholt (Abteilungssicht, Archiv). Das Archiv kann die Rolle nicht
  übernehmen, weil es an der Anlage sichtbar bleibt.

### C – „Import zurücknehmen“ je Lauf

Löscht genau, was ein Lauf (`sync_runs`) angelegt hat (Verknüpfungen mit `created_at` im Laufzeitraum).

- Für: sehr gezielt.
- Gegen: Ein falscher Parameter wirkt meist über viele Läufe und die stille Übernahme der Historie. Der Anwender
  müsste Läufe einzeln suchen. Als **Eingrenzung in A** („übernommen zwischen … und …“) bekommt man den Nutzen ohne
  eigenen Weg.

**Empfehlung: A**, mit dem Zeitraum aus C als Filter. Grund: Es ist der einzige Weg, der keine neue Sonderregel für
die Sichtbarkeit braucht (Klarstellung des Anwenders), und er baut auf zwei schon geprüften Bausteinen auf.

## 5. Schutz: Was gilt als „von Hand bearbeitet“?

Ein importierter Vorgang gilt als bearbeitet, wenn eines davon zutrifft (Person = `users.is_bot = false`, wie
`personSQL` in `retro_archive.go`):

1. Verlaufseintrag einer Person (Status, Zuweisung, Feld, Abschluss, Archivieren, Zurückholen, Leitstand-Aktion).
2. Kommentar oder Maßnahme, die **nicht** übernommen ist. Übernommen ist, was in `sync_comment_imports` steht oder
   (für gelöschte Profile) vom Systembenutzer geschrieben wurde bzw. als Maßnahme einen Verlaufseintrag
   `action = 'sync'`, `field = 'action'` mit gleichem Text hat (`addImportedTx`, `target.go`). Übernommene
   Maßnahmen können einen zugeordneten Benutzer als Verfasser haben – sie zählen nicht.
3. Anhang, Reservierung, verknüpfte Aufgabe, externer Beteiligter, Chat-Verweis, Kalendereintrag.
4. Zeitbuchung (`time_entries`, `work_sessions`) oder Lagerbewegung mit Bezug auf den Vorgang, die keine
   Reservierung ist (Typen außer `reserve`/`unreserve`).
5. Verknüpftes Ticket bzw. Störung, Stillstand oder Rüstzeit, die nicht selbst im Auftrag stehen.

Regeln (Entscheidung 2 = b):

- Fälle 1–3 und 5: Standard „bleibt stehen“, Liste mit Grund. Man kann sie in der Vorschau **einzeln ankreuzen** und
  mitlöschen. Angekreuzt wird je Vorgang (Kennung), nicht je Grund; die Ausführung prüft beim Ankreuzen erneut, dass
  kein Fall 4 dazugekommen ist.
- Fall 4: **immer** stehen lassen (Lagerbestand und Arbeitszeit müssen nachvollziehbar bleiben). Kein Ankreuzen.
- Vorgang zusätzlich mit einem anderen Profil verknüpft: **immer** stehen lassen.
- Laufende Inventur am Lagerort einer Reservierung: Vorgang bleibt, Grund aus dem Auslöser.

## 6. Ablauf

### 6.1 Wo

Zentrale Seite **„Importe verwalten“** (`/sync/imports`) im Bereich Daten bei den Abgleich-Profilen (Entscheidung
6 = b). Sie listet je Fremdsystem bzw. Profil die Zahl der Importe je Art (offen / erledigt / archiviert), auch für gelöschte
Profile („Profil gelöscht“, erkannt über den `sync_origin`-Eintrag). Im Cockpit eines Profils verweist eine Karte
„Importe löschen“ dorthin. „Profil löschen“ fragt künftig: „Es gibt noch 2 907 Vorgänge aus diesem Profil. Erst
löschen?“ mit Verweis – gelöscht wird nie im selben Klick.

### 6.2 Schritte in der Oberfläche

1. **Auswahl** (Entscheidung 1 = c): Profil; Arten (Ticket, Störung, Rüstzeit, Ordnung & Sauberkeit, Stillstand);
   Zeitraum der Übernahme (Datum des `sync_origin`-Eintrags, sonst `created_at`); Zustand (offen, erledigt,
   archiviert); Haken „nur, was die Quelle nach der berichtigten Einrichtung nicht mehr liefert“. Für den Haken muss
   die Verbindung erreichbar sein und die Quelle ganz gelesen werden (sonst wie bei Retro „Vorschau unvollständig“,
   kein Ausführen). Gelesen werden nur die Schlüssel, mit Filter, aber ohne das Zeitfenster des Profils, damit ältere
   Zeilen nicht fälschlich als „nicht mehr geliefert“ gelten. Bei gelöschtem Profil gibt es den Haken nicht.
2. **Vorschau** (Auftrag im Hintergrund, Fortschritt in Karte und Statusleiste): Tabelle je Art – „wird gelöscht“,
   „bleibt: von Hand bearbeitet“, „bleibt: Zeit oder Material gebucht“, „bleibt: anderes Profil“, „bleibt: kein
   Recht“, „bleibt: Inventur“. Darunter die bearbeiteten Vorgänge mit Grund, Verweis und **Haken zum Mitlöschen**
   (Entscheidung 2 = b; Vorgänge mit Zeit- oder Materialbuchung ohne Haken), Rest als CSV. Hinweis: Auswertungen
   (Stillstand, Rüstzeiten, Kennzahlen) ändern sich für den betroffenen Zeitraum.
3. **Nachfrage**: Text nennt Profil und Zahl. Wahl „Danach: neu einlesen“ (vorbelegt) oder „gelöscht lassen“
   (Entscheidung 3 = c). Hinweis, dass vorher eine Datensicherung angelegt wird (Entscheidung 5 = a) und das Profil
   danach angehalten bleibt. Bestätigen durch Eintippen der Zahl der zu löschenden Vorgänge, dazu Grund (Pflicht,
   steht im Protokoll).
4. **Ausführung**: zuerst die Datensicherung (Datenbank und Anhänge, Art „Vor Importe löschen“); erst wenn sie fertig
   ist, wird gelöscht – scheitert sie, endet der Auftrag ohne Änderung. Danach nur, wenn sich seit der Vorschau weder
   Einrichtung noch Auswahl geändert hat (Fingerabdruck wie `syncRetroFingerprint`, dazu Menge und letzte Änderung
   der ausgewählten Vorgänge). Fortschritt alle 2 s.
5. **Ergebnis und Protokoll**: eigener Protokolleintrag (Abschnitt 8) mit Person, Grund, Auswahl, Sicherung, Zahlen
   je Art und den Vorgängen samt Ergebnis (als CSV abrufbar); solange das Profil besteht, zusätzlich ein Eintrag in
   `sync_runs` mit neuer Richtung `loeschen`; Server-Protokoll (`componentLog("abgleich")`). Die Seite listet die
   Protokolle aller Profile, auch gelöschter.

### 6.3 Was technisch je Vorgang geschieht

- Auftrag über `Runner.Exclusive` (Verbindung belegt, keine normalen Läufe, Rückmeldungen oder Retro dazwischen).
  Bei gelöschtem Profil gibt es keine Verbindung zu belegen; dann schützt nur die Sperre des Auftrags.
- Reihenfolge: Sicherung → Menge neu bestimmen und Fingerabdruck vergleichen → Profil **angehalten** (Hinweis
  „angehalten: Importe werden gelöscht“), Zeitpunkte von Trockenlauf und Schreibversuch geleert, damit „Scharf
  schalten“ einen neuen Trockenlauf verlangt (`Store.Arm`) → Vorgänge löschen. Das Profil bleibt danach angehalten.
- Je Vorgang eine Transaktion mit `pdh.sync_origin = '1'` und `pdh.sync_silent = '1'` (nichts in Warteliste und
  Hinweise). Vorgang `FOR UPDATE` sperren, Schutz (Abschnitt 5) und Recht prüfen, dann löschen nach einer neuen
  Spalte „beim Löschen“ in der Referenzliste von `recmove/tables.go`. Der Wächtertest verlangt für jede Tabelle auch
  diese Angabe – eine neue Tabelle mit Vorgangsbezug fällt beim Bau auf.
- Ausstehende Einträge der Warteliste dieser Verknüpfungen: erledigt mit Spur „Vorgang im PDH gelöscht – nicht
  gesendet“ (bzw. Kaskade, wenn die Verknüpfung entfällt). Gezählt im Ergebnis.
- Verknüpfung (Entscheidung 3 = c): „neu einlesen“ (vorbelegt) – sie entfällt samt `sync_comment_imports` und
  Warteliste, und die Fortschrittsmarke des Profils geht auf Anfang, damit der nächste Lauf neu einliest;
  „gelöscht lassen“ – sie bleibt als Sperre (`ref_id` bleibt, `last_error` „Vorgang im PDH gelöscht – wird nicht neu
  eingelesen“, neue Konstante neben `LinkErrRecordGone`, endgültig wie dieser, „Erneut versuchen“ lässt sie aus).
- Anhänge (nur bei angekreuzten bearbeiteten Vorgängen): Datei nach dem Festschreiben löschen; scheitert das, bleibt
  eine Datei ohne Zeile und ein Protokolleintrag (wie beim Löschen eines einzelnen Anhangs).
- Ein Fehler in einer Zeile bricht den Auftrag nicht ab: Vorgang bleibt, Grund im Ergebnis.

### 6.4 Spiegel, Wartung, Neustart

- Nur am aktiven Server: Routen hinter `mirrorGate`, Auftrag lehnt in der Wartungssperre ab (`ErrMaintenance`).
- Auftrag im Speicher des Servers wie Retro (höchstens einer je Profil, Zeitgrenze). Bricht der Server ab, ist
  jede fertige Zeile gelöscht, der Rest unberührt. Das Protokoll zeigt „abgebrochen nach n von m“; ein neuer Auftrag
  setzt einfach fort (Auswahl ist wieder dieselbe Menge).
- Die Spiegelung trägt das Löschen wie jede Änderung zum zweiten Server.

### 6.5 Rückweg

Kein Rückgängig im PDH. Rückweg ist die Pflichtsicherung, die der Auftrag vor dem Löschen anlegt (Entscheidung 5 =
a); ihr Name steht im Protokoll. Die Protokoll-CSV hält Nummer, Titel, Anlage und Fremdschlüssel aller gelöschten
Vorgänge fest.

## 7. Rechte (Entscheidung 4 = a)

- Seite sehen: `sync.view` (Importe zählen).
- Vorschau und Löschen: `sync.admin` am Profil (`hasPermRec`, Abteilung des Profils; gelöschtes Profil: `sync.admin`
  überall) **und** je Vorgang der Bereichsadministrator seiner Art in dessen Abteilung:
  `tickets.admin`, `faults.admin`, `setup.admin` (Rüstzeit, Ordnung & Sauberkeit), `downtime.admin`
  (`hasPermRec`). Fehlt es, bleibt der Vorgang („kein Recht“) – wie bei jedem normal angelegten Vorgang.
  `areaAdminPerm` kennt heute keinen Stillstand; das Paket ergänzt die Zuordnung `downtime` → `downtime.admin`.
- Der Auftrag läuft im Hintergrund; er prüft die Rechte der auslösenden Person je Vorgang erneut (Benutzer und
  Rolle, wie `h.hasPermRec`), nicht nur beim Start.
- Kein neues Recht, keine Rolle bekommt etwas dazu. Neue Routen in `gateRules` mit `sync.admin`.
- Handbuch „Administration“ und `### Sicherheit` im Änderungsprotokoll nennen die Regel.

## 8. Daten und Migration

- Eine Migration (nächste freie Nummer, beim Bau gegen `main` prüfen; auf `main` liegt 255, andere Branches nutzen
  256–258):
  - `sync_runs.direction` um `loeschen` erweitern;
  - Protokoll `sync_purges` (Kennung `pdh_uuid_v7()`, Profil-Kennung und -Name **ohne** Fremdschlüssel, Person, Grund,
    Auswahl, Wahl „neu einlesen“, Name der Sicherung, Zustand laufend/fertig/fehlgeschlagen/abgebrochen, Zahlen je
    Art, Zeiten);
  - Vorgänge des Protokolls `sync_purge_items` (Art, Kennung, Nummer, Titel, Anlage, Fremdschlüssel, Ergebnis,
    Grund) – Grundlage der CSV.
- Die Sicherung ist eine normale Zeile in `backup_runs` mit neuer Art `imports` (Spalte ohne Prüfregel).
- Kein neues Recht.
- Keine Änderung an Auslösern: Löschen schreibt nie in die Warteliste (Auslöser nur auf INSERT/UPDATE, plus
  `pdh.sync_origin`).

## 9. Tests

- Auswahl trifft nie einen normal angelegten Vorgang: gleiche Anlage, gleicher Zeitraum, gleicher Titel,
  `origin = 'sync'` aus einem anderen Profil – bleibt.
- Jeder Schutzfall aus Abschnitt 5 einzeln: bleibt, mit dem richtigen Grund. Übernommener Kommentar mit zugeordnetem
  Benutzer zählt **nicht** als Bearbeitung.
- Zeit- und Materialbuchung: bleibt auch bei Ankreuzen. Angekreuzter bearbeiteter Vorgang: wird gelöscht.
- Vorgang zusätzlich mit einem anderen Profil verknüpft: bleibt.
- Sicherung: scheitert sie, ist nichts gelöscht und das Profil unverändert; der Name der Sicherung steht im
  Protokoll.
- Nach dem Löschen ist das Profil angehalten und „Scharf schalten“ verlangt einen neuen Trockenlauf.
- Reservierung an Lagerort mit laufender Inventur: bleibt, Grund aus dem Auslöser, Bestand unverändert.
- Nach dem Löschen: `recmove.Leftovers` meldet für jede gelöschte Kennung nichts mehr (keine Waisen), auch
  `record_moved`.
- Kein Eintrag in `sync_outbox`, `record_change_queue`, keine Mail, kein Push; ausstehende Rückmeldungen erledigt mit
  Spur. Fremdsystem (Labor-SQL-Server) danach unverändert.
- Vorschau und Ausführung liefern dieselben Zahlen; Vorschau ändert nichts; Ausführung bricht ab bei geänderter
  Einrichtung nach der Vorschau.
- Verknüpfung bleibt als Sperre: nächster Lauf legt nichts neu an. Verknüpfung entfällt: nächster Lauf (nach Scharf)
  liest neu ein.
- Gelöschtes Profil: Importe über `sync_origin` gefunden und löschbar; Protokoll bleibt nach dem Löschen des Profils.
- Rechte: ohne `sync.admin` 403; mit `sync.admin`, aber `faults.admin` nur in Abteilung A: Störungen aus B bleiben.
- Spiegel und Wartung: abgewiesen. Gate-Test für jede neue Route.
- Menge: 3 000 Vorgänge (wie auf dem Produktivtest-Server) in Vorschau und Ausführung je unter 60 s.
- `TestReferenceListComplete` erweitert: jede Tabelle hat ein Verhalten „beim Löschen“.
- Browser: Seite und Karte in Fiori/Fluent, hell/dunkel, 320–1366 px, beide Rahmen; Menüband-Eintrag im neuen Rahmen.

## 10. Handbuch und CHANGELOG

Handbuch, Kapitel „Abgleich mit Fremdsystemen“ (`id="abgleich"`), neuer „So geht's“-Kasten „Fehlimport
zurücknehmen“: Einrichtung berichtigen → Importe verwalten → Auswahl → Vorschau ansehen (bearbeitete Vorgänge bei
Bedarf ankreuzen) → „neu einlesen“ oder „gelöscht lassen“ → Zahl eintippen → löschen (das PDH sichert vorher selbst)
→ Trockenlauf → scharf schalten. Satz zu „bleibt stehen“ und zur Sicherung. Kapitel „Administration“: wer löschen darf.
Neue Seite braucht ein Kapitel bzw. `data-pages` (`TestHelpCoversAllPages`).

CHANGELOG (Entwurf):

- `### Neu` – „Importe verwalten“: Vorgänge aus einem Fremdsystem lassen sich nach einer Vorschau gesammelt löschen,
  auch die eines gelöschten Profils.
- `### Neu` – Auswahl „nur, was die Quelle nach der jetzigen Einrichtung nicht mehr liefert“ nimmt einen Fehlimport
  gezielt zurück.
- `### Geändert` – „Profil löschen“ weist auf noch vorhandene Vorgänge aus dem Profil hin.
- `### Sicherheit` – Importierte Vorgänge löscht nur, wer den Abgleich verwaltet und Bereichsadministrator der
  Vorgangsart in dessen Abteilung ist; bearbeitete Vorgänge, Zeit- und Materialbuchungen bleiben immer erhalten.

## 11. Entscheidungen des Anwenders, 05.12.2026

Ansatz A gilt. Zu den sechs Fragen hat der Anwender jeweils die Empfehlung gewählt:

1. **Auswahl: c.** Eingrenzen nach Art, Zeitraum der Übernahme, offen/erledigt/archiviert, dazu „nur, was die Quelle
   nach der berichtigten Einrichtung nicht mehr liefert“ (Abschnitt 6.2 Schritt 1).
2. **Im PDH bearbeitete Importe: b.** Bleiben standardmäßig stehen und werden aufgelistet; man kann sie einzeln
   ankreuzen und mitlöschen. Zeit- und Materialbuchungen bleiben in jedem Fall stehen (Abschnitt 5).
3. **Wieder liefern: c.** Beim Löschen wählen, vorbelegt mit „neu einlesen“. Das Profil bleibt danach angehalten, bis
   es jemand nach einem Trockenlauf wieder scharf schaltet (Abschnitt 6.3).
4. **Recht: a.** `sync.admin` und Bereichsadministrator der Vorgangsart in deren Abteilung (`hasPermRec`,
   `isAreaAdmin`); kein neues Recht (Abschnitt 7).
5. **Sicherung: a.** Pflicht. Das PDH legt vor dem Löschen selbst eine Datensicherung an und löscht erst, wenn sie
   fertig ist (Abschnitt 6.2 Schritt 4, 6.5).
6. **Ort: b.** Zentrale Seite „Importe verwalten“ mit allen Fremdsystemen, auch gelöschten Profilen; im Profil ein
   Verweis (Abschnitt 6.1).

Zeitpunkt: Plan jetzt, gebaut wird nach dem 12.12.2026.

Beim Einarbeiten am Code festgestellt (ändert den Entwurf gegenüber der ersten Fassung):

- Läufe und Kommentar-Kennzeichnung hängen mit Kaskade am Profil → eigene Protokolltabellen (Abschnitt 8),
  übernommene Kommentare zusätzlich über Verlauf bzw. Systembenutzer erkannt (Abschnitt 5).
- `areaAdminPerm` kennt keinen Stillstand → Zuordnung `downtime.admin` wird ergänzt (Abschnitt 7).
- Vorgänge, die zusätzlich mit einem anderen Profil verknüpft sind, bleiben immer stehen (Abschnitt 5).
