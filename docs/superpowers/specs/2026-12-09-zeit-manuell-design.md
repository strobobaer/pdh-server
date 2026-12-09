# Entwurf: Fenster „Zeit manuell erfassen“ (0.82.142)

Stand 09.12.2026, Branch `feature/zeit-manuell` (ab 0.82.141). Vorlage der Bedienung: die vom Anwender
freigegebene Vorschau `zeitvorschau-seite/index.html` („Das gefällt mir“) mit der Vorgabe „es muss nur der
bewährte infra Baum Picker und in dem Style sein“.

## 1. Zweck

Wer im neuen Rahmen über Band Start → „Manuell erfassen“ Zeit nachträgt, sieht heute nur zwei
`datetime-local`-Felder und einen Freitext; gebucht wird immer „Sonstiges“. Überschneidungen merkt man erst an
der Ablehnung des Servers (409). Das Fenster soll

1. die eigenen Zeiteinträge des gewählten Tages zeigen, damit keine Überschneidung entsteht,
2. eine bequeme Datums- und Uhrzeiteingabe haben,
3. bei „Woran gearbeitet?“ eine Grobauswahl Vorgang / Anlage / Fuhrpark / IT / Sonstiges bieten, danach eine
   Auswahl mit Suche, dazu eine Notiz,
4. freie Zeiträume des Tages anzeigen und zum Übernehmen vorschlagen.

## 2. Ziele und Nicht-Ziele

Ziele
- Bedienung wie in der Vorschau, aber im Aussehen des PDH: nur Variablen aus `tokens.css`, Fiori und Fluent,
  hell und dunkel, 320–1366 px, 120–160 % Größe.
- Anlage und Fuhrpark mit dem vorhandenen Anlagen-Baum-Picker (`infra-tree-picker`, `pdh-app.js`).
- Belegte und freie Zeit nach **derselben Regel** wie die Ablehnung am Server (`timecheck`).
- Buchen auf einen Vorgang nur, wenn die Person ihn sehen darf – die bekannte Lücke (Vorgang ungeprüft) wird
  geschlossen, keine neue entsteht.
- Keine Migration, kein neues Recht.

Nicht-Ziele
- Kein neues Fenster im klassischen Rahmen; die Seite „Zeitbuchungen“ (`timetracking.gohtml`) behält ihr
  eigenes Manuell-Fenster unverändert.
- Kein Nachtragen am Terminal (Systembenutzer sieht das Fenster weiter nicht).
- Keine Buchung über Mitternacht im Fenster, keine Tätigkeit, keine Kostenstelle von Hand (siehe Festlegungen).
- Keine Datums-Bibliothek aus dem Netz (`TestNoExternalAssets`).

## 3. Ansätze

**A – Fenster nur im Browser rechnen, vorhandene Schnittstelle `/api/v1/time?from=&to=` lesen.**
Wenig Server-Code. Aber: Tag nach Zeitzone der DB-Sitzung (`::date`), Buchungen vom Vortag über Mitternacht
fehlen, laufende Terminal-Arbeit fehlt, Lücken würden im Browser anders gerechnet als im Auslöser → das Fenster
zeigt „frei“, wo der Server ablehnt. Verworfen.

**B – schmaler Lese-Endpunkt je Tag, Belegung und Lücken aus `timecheck` (gewählt).**
`GET /time/day?d=JJJJ-MM-TT` liefert eigene Einträge, Belegung und freie Lücken; die Belegung kommt aus einer neu
exportierten Hülle um `readBusy`, also aus genau der Regel von Vorprüfung und Auslöser. Dazu
`GET /time/refs?q=` für die Vorgangssuche. Das Fenster rechnet nur noch die Markierung der gerade gewählten
Zeit gegen die gelieferte Belegung. Mehr Server-Code, aber eine Regel und eine Zeitzone.

**C – das klassische Fenster von `/time` in den Rahmen holen.**
Spart Bau, bringt aber Emojis, feste Farben, eine Vorgangsliste ohne Suche und Sicht und keine Tagesansicht.
Verworfen.

## 4. Bedienung Schritt für Schritt

Fenster `<dialog id="frame-time-manual">` (ein Spaltenaufbau, bis 640 px breit, auf dem Handy volle Breite).

1. **Tag.** Wochenleiste Mo–So der Woche des gewählten Tages, davor/danach ‹ › für die Woche davor/danach.
   Unter dem Datum steht „Heute“ bzw. „Gestern“. Tage nach heute sind ausgegraut (Zukunft lehnt der Server ab).
   Beim Öffnen ist heute gewählt.
   *Festlegung:* „›“ ist in der Woche von heute gesperrt; zurück beliebig weit.
2. **Deine Einträge an diesem Tag.** Zeitstrahl des Tages: eigene Einträge als graue Blöcke, freie Lücken als
   gestrichelte grüne Flächen (`--ok`/`--ok-soft`) mit „frei“, die gewählte Zeit als Rahmen in `--accent`.
   Antippen einer freien Fläche übernimmt sie als Von/Bis. Darunter die Liste der Einträge
   („07:00–09:30 Anlage: Halle A › Presse 3 · Anlage“); jeder Eintrag, der sich mit der gewählten Zeit
   überschneidet, ist rot (`--err`/`--err-soft`) mit „Überschneidung“. Laufende Zeit steht als
   „seit 13:05 (läuft)“, Terminal-Arbeit als „seit 12:40 (Terminal)“. Leer: „Keine Einträge an diesem Tag.“
   Darunter Chips „Frei – antippen zum Übernehmen“ mit „09:30–11:00 · 1 h 30 min“; keine Lücke:
   „Kein freier Zeitraum mehr an diesem Tag.“
   *Festlegung:* Der Zeitstrahl zeigt 06:00–18:00, erweitert auf volle Stunden, wenn Einträge früher beginnen
   oder später enden. Freie Lücken liegen in diesem Fenster, sind mindestens 15 min lang und enden heute
   spätestens „jetzt“ (Serverzeit). Nach Beginn einer laufenden Zeit gibt es keine Lücke (sie belegt bis offen).
   Anwesenheit (Kommen/Gehen) begrenzt die Lücken in diesem Paket nicht.
3. **Zeit.** Zwei große Felder Von und Bis (Ziffern, `inputmode="numeric"`), je mit „−“ und „+“ (15 min).
   Tippen „730“ → 07:30, „1615“ → 16:15, „7“ → 07:00; Pfeil hoch/runter ±15 min; Enter übernimmt; Fokus
   markiert den Inhalt. Rechts daneben die Dauer („1 h 30 min“), bei Bis ≤ Von rot „Bis liegt vor Von“.
   Schnellwahl-Chips: 15 min, 30 min, 1 h, 2 h (setzen Bis = Von + Dauer), „bis jetzt“ (nur heute).
   Beim Öffnen und bei Tageswechsel: erste freie Lücke, höchstens 1 h; ohne Lücke 07:30–08:30.
   **Vorgabe des Anwenders (09.12.2026): „Wenn ich einen freien Bereich wähle, sollte sich die zu buchende
   Zeit daran anpassen.“** Antippen eines freien Bereichs (Fläche im Zeitstrahl oder Chip „Frei …“) setzt Von
   und Bis genau auf den ganzen Bereich (nicht auf 1 h gekürzt; heute endet er bei „jetzt“); Dauer und
   Markierung folgen sofort, der Chip ist als gewählt markiert. Solange ein freier Bereich gewählt ist, bleiben
   die Schnellwahl-Chips (15 min … 2 h) in diesem Bereich (Bis höchstens bis zu seinem Ende). Skripttest dafür
   (Node, wie `TestBookScriptBehaviour`), Satz im Handbuch.
   Überschneidet sich die Zeit, erscheint unter den Feldern eine Warnung („Überschneidet sich mit
   10:00–11:30 „Störung …“. Bitte Zeit anpassen oder einen freien Zeitraum wählen.“), Von/Bis bekommen einen
   roten Rand und **Buchen ist gesperrt** (`aria-disabled`, Grund im `title`).
4. **Woran gearbeitet?** Grobauswahl als Segmentknopf (Radiogruppe): Vorgang | Anlage | Fuhrpark | IT |
   Sonstiges. Vorgabe beim Öffnen: Vorgang.
   - **Vorgang:** Suchfeld „Vorgang suchen (Nummer, Titel)“, darunter die Trefferliste (Art-Symbol aus
     `PDH_BOOT.kinds`, Titel fett, Zeile darunter „Störung · Offen · Halle A › Presse 3“). Ohne Suchtext
     „Meine offenen Vorgänge“.
   - **Anlage:** der bewährte Anlagen-Baum-Picker in der normalen (eingebetteten) Form mit Suche, Umschalter
     Standort/Kostenstelle und Pfad-Beschriftung, faul geladen.
   - **Fuhrpark:** derselbe Picker, eingeschränkt auf die Typgruppe `fleet` (Fahrzeug, Anhänger); Gebäude und
     Ordner darüber bleiben als Pfad sichtbar, sind aber nicht wählbar.
   - **IT:** Suchfeld „IT-Gerät suchen“ über `/time/it-assets`; ohne IT-Recht steht dort
     „Für IT-Geräte fehlt dir das Recht.“ und Buchen bleibt gesperrt.
   - **Sonstiges:** keine Auswahl.
5. **Notiz.** Ein Feld (höchstens 200 Zeichen), Beschriftung „Notiz (optional)“, bei Sonstiges
   „Beschreibung (Pflicht)“.
6. **Buchen.** Fehlt eine Auswahl: Hinweis im Fenster („Bitte einen Eintrag aus der Liste wählen.“ bzw.
   „Bitte beschreiben, woran gearbeitet wurde.“). Nach dem Buchen bleibt das Fenster offen, der Tag wird neu
   geladen, der neue Eintrag erscheint sofort im Zeitstrahl, Von/Bis springen in die nächste freie Lücke,
   die Notiz wird geleert. Im Fenster steht „Gebucht: 09:30–10:30 · 1 h · Presse 3“ und der Knopf
   „Rückgängig“. Lehnt der Server ab, steht sein Satz im Fenster **und** in der Statusleiste.
7. **Schließen** (Abbrechen, Esc, X): Wurde etwas gebucht, lädt die Seite neu (wie heute über
   `pdhRememberNote` mit der Meldung), sonst nicht.

*Festlegung:* „Rückgängig“ löscht die gerade gebuchte eigene Zeile über den vorhandenen Weg
`DELETE /time/{id}/delete-web`; die Kennung liefert `POST /time/manual-web` zusätzlich in der Kopfzeile
`X-PDH-Time-Id` (Status bleibt 204, Tests unverändert). Nur die letzte Buchung, nur solange das Fenster offen ist.

## 5. Datenweg

### 5.1 `GET /time/day?d=JJJJ-MM-TT` (Handler `TimeDayWeb`, `internal/web/time_day.go`)
- Nur angemeldet (Rahmen-Middleware), Systembenutzer → 403, ungültiges Datum → 400, Tag nach heute → 400.
- Liest **nur** `user_id = getUser(r).ID`. Recht wie die Zeiterfassung: eigene Zeiten sieht man immer, also
  kein Recht nötig (wie `/time`).
- Tagesgrenzen in `workLocation`: Beginn `localDayStart(tag)`, Ende `AddDate(0,0,1)` (nie
  `Truncate(24h)`); damit stimmen 23- und 25-Stunden-Tage.
- Einträge: Überlappung `started_at < Ende AND COALESCE(ended_at,'infinity') > Beginn` (auch vom Vortag
  hineinragende), sortiert; leere und negative ausgenommen wie `readBusy`. Beschriftung `DisplayTitle()`;
  Art-Bezeichnung: Vorgangsart, Anlage, Fuhrpark (Anlage mit Typ aus Gruppe `fleet`), IT, Sonstiges.
- Laufende Buchung: `running:true`, Anzeige bis jetzt; Belegung bis offen. Laufende Terminal-Arbeit jünger als
  18 h als eigener Eintrag `terminal:true`.
- Belegung und Lücken aus `timecheck.Busy` und `timecheck.FreeGaps` (neu, siehe 5.3).
- Antwort (JSON, Uhrzeiten als Ortszeit `HH:MM` plus Minuten seit Tagesbeginn für den Zeitstrahl):
  ```json
  {"day":"2026-12-09","today":true,"now":"10:20","now_min":620,"axis":[360,1080],
   "entries":[{"id":"…","from":"07:00","to":"09:30","from_min":420,"to_min":570,"title":"Anlage: Halle A › Presse 3",
               "kind":"Anlage","running":false,"terminal":false,"pending":false}],
   "busy":[[420,570],[785,null]],
   "free":[{"from":"09:30","to":"11:00","from_min":570,"to_min":660,"min":90}]}
  ```
  `busy` mit `null` = offen. Fehler nie mit Datenbanktext (`uiError`/`errText`).

### 5.2 `GET /time/refs?q=` (Handler `TimeRefsWeb`, `internal/web/time_day.go`)
- Arten fault, ticket, task, maintenance (Wartungsauftrag; `ref_type` `maintenance`, Kennung =
  `maintenance_tasks.id`). Nur nicht archivierte.
- Ohne `q`: eigene offene Vorgänge nach `myOpenWorkSQL` (zugewiesen, verantwortlich, Gruppe), höchstens 20.
  Mit `q` (2–80 Zeichen): Titel oder Nummer `ILIKE`, Abteilungsfilter in der Abfrage (`sightSQL`), danach je
  Treffer `hasPermRec(appViewPerm[art]) || recordInvolved` (Muster `paletteRecords`), je Art höchstens 10.
- Antwort `{"data":[{"kind":"fault","id":"…","title":"…","status":"Offen","infra":"Halle A › Presse 3"}]}`;
  Anlagen im Bau über `constructionLabeler` wie `/time/it-assets`. Systembenutzer → 403.

### 5.3 `internal/core/timecheck`
- `type Interval struct{ Start, End time.Time; Open bool; Kind string }` und
  `func Busy(ctx, q Querier, userID string, from, to time.Time) ([]Interval, error)` – dünne Hülle um
  `readBusy` (ohne `excludeID`, ohne `skipRunning`), Kind „entry“, „running“, „terminal“.
- `func FreeGaps(busy []Interval, from, to time.Time, min time.Duration) []Interval` – gemergte Belegung,
  Lücken in `[from, to)` mit Mindestlänge.

### 5.4 Buchen (`POST /time/manual-web`, unverändert im Ablauf)
Das Fenster schickt `started_at`/`ended_at` als `JJJJ-MM-TTTHH:MM` (wie heute, `parseDateTimeLocal`) und je
Zielart:

| Grobauswahl | Felder | Prüfung am Server |
|---|---|---|
| Vorgang | `ref_type` (fault/ticket/task/maintenance), `ref_id`, `ref_title=1`, `description` = Notiz | **neu:** Vorgang muss bestehen und sichtbar sein (`hasPermRec(appViewPerm)` oder `recordInvolved`), sonst 404 „Vorgang nicht gefunden.“; archiviert 423 (Bestand) |
| Anlage | `target_kind=plant`, `infrastructure_id` | aktiv, Recht an der Anlage (`zeitInfraAllowed`), Bau-Sperre (`constructionGuardForm`) |
| Fuhrpark | `target_kind=plant`, `infrastructure_id` = Fahrzeug | wie Anlage |
| IT | `target_kind=it_asset`, `it_asset_id` | Bestand: IT-Recht und Abteilung |
| Sonstiges | `target_kind=other`, `description` Pflicht | Bestand |

*Festlegung:* Die Sichtprüfung des Vorgangs steht in `timeTargetInput` und gilt damit für `/time/manual-web`
**und** `/time/start-web` (auch das klassische Fenster). „Sehen oder beteiligt“ heißt: Ansichtsrecht in der
Abteilung des Vorgangs oder beteiligt. Das ist strenger als manche Detailseite (`TaskDetail` prüft keine Abteilung):
Wer eine Aufgabe einer fremden Abteilung nur per Link öffnet, kann dort nicht mehr „Zeit starten“ (404) – gewollt
(Nachbesserung 0.82.142); der alte Weg `/tasks/{id}/time/start` bleibt Bestand. Ein eigenes Recht „Zeit auf Vorgang buchen“ gibt es nicht – buchen darf, wer sehen
darf (wie am Vorgang selbst). `ref_type=project` und `production` ohne `target_kind` bleiben wie heute (das
Fenster bietet sie nicht an; Bestand, in Abschnitt 8 genannt).
*Festlegung:* Mit `ref_title=1` setzt der Server die Beschreibung selbst aus dem geprüften Titel
(„Störung: <Titel>“ bzw. „… – <Notiz>“), nie aus einem Titel des Browsers; ohne das Feld bleibt alles wie heute.
*Festlegung:* Fuhrpark wird als `target_kind=plant` gebucht (CHECK der Spalte erlaubt nur plant/it_asset/other);
die gespeicherte Beschreibung bleibt „Anlage: <Pfad>“, nur das Fenster nennt die Art „Fuhrpark“.
*Festlegung (Nachbesserung 0.82.142):* Das Anlagen-Ziel (auch Fuhrpark) verlangt eine aktive, nicht ausgeblendete
Anlage und `infrastructure.view` oder `infrastructure.edit` an ihr (`recordPermFor`: Abteilung und Bau-Sperre,
`zeitInfraAllowed`), sonst 404 bzw. 403. Kein neues Recht: alle Rollen haben `infrastructure.view` seit Migration
125; ausgesperrt ist nur, wer das Recht ausdrücklich nur in anderen Abteilungen hat. Der Baum der Schnittstelle
bleibt ohne Abteilungsfilter (Bestand) – eine fremde Anlage ist dort wählbar, das Buchen lehnt sie ab.

**Der Server bleibt letzte Instanz für Überschneidungen**: Vorprüfung `timecheck` (Strict) und Auslöser
`pdh_time_hard_rules`. Die Markierung im Fenster ist Komfort; kommt es zwischen Laden und Buchen zu einer neuen
Buchung (zweites Gerät), lehnt der Server mit seinem Satz ab, das Fenster zeigt ihn und lädt den Tag neu.

## 6. Picker für Anlage und Fuhrpark

- Vorlage `infra-tree-picker` bekommt zwei **optionale** Parameter: `Lazy` (setzt `data-infra-lazy`) und
  `Types` (setzt `data-infra-types="vehicle trailer"`). Ohne Parameter bleibt die Ausgabe Byte für Byte gleich
  (`TestInfraPickerDefaultUnchanged`).
- Die Typliste kommt aus Go: neue Vorlagenfunktion `infraGroupTypes "fleet"` über `infraTypeGroups`
  (eine Stelle Typ → Bereich), nie fest im Skript.
- `pdh-app.js`: `infraView(root)` liefert bei `data-infra-types` einen beschnittenen Baum (Knoten der Typen plus
  Vorfahren mit passenden Nachkommen); Vorfahren tragen `pathOnly` und werden ohne Auswahlknopf gezeichnet
  (`infraPickerFirstHit` findet sie nicht); der Umschalter Kostenstelle ist dort ausgeblendet. Leer:
  „Kein Fahrzeug oder Anhänger angelegt.“
- Beide Picker im Fenster sind faul; der Baum wird beim ersten Wählen von Anlage oder Fuhrpark **einmal**
  geladen und dem zweiten Picker mitgegeben.
- *Festlegung:* Bei „Anlage“ zeigt der Picker den ganzen Baum unverändert (auch Fahrzeuge) – genau der
  bewährte Picker, keine Ausschlüsse.
- *Festlegung:* Kein „+“ zum Anlegen im Picker: Ziele werden hier gewählt, nicht als Stammdaten gepflegt.

## 7. Rahmen, Sprachen, Gestaltung

- **Terminal/Systembenutzer:** wie heute – kein Fenster (`{{if not .IsSystemUser}}`), beide neuen Endpunkte
  antworten 403.
- **Klassischer Rahmen:** unverändert; dort gibt es das Fenster nicht (nur `frame.gohtml` bindet es ein), die
  Seite „Zeitbuchungen“ behält ihr Fenster. Einzige gemeinsame Wirkung: die Sichtprüfung des Vorgangs (5.4).
- **Spiegel:** Lesen geht, Buchen lehnt der Spiegel ab (Bestand) – Satz im Fenster und in der Statusleiste.
- **Texte:** Vorlagentexte über `{{t}}`, Skripttexte über `pdhT` mit Eintrag im `"t"`-Teil von `pdh-boot`;
  alle in `en`, `ro`, `tr`, `mk`. Wochentage und Datum über `Intl.DateTimeFormat(PDH_LOCALE)`.
- **Gestaltung:** Regeln in `web/static/ui/frame.css` unter `.ft-time` (nur Tokens: `--bg2 --bg3 --text --muted
  --border --accent --ok(-soft) --err(-soft) --sp-* --fs-* --r-s --r-m --shadow-float`), Breite
  `min(640px, …)` mit `--ui-scale`; Segmentknöpfe in Fiori kantiger (`--r-s`), in Fluent über dieselben
  Variablen. Keine festen Farben (`TestColorLiteralsRatchet`), keine Emojis, keine Verläufe. Skript in einer
  eigenen Datei `web/static/ui/pdh-time-manual.js`, eingebunden in `frame.gohtml`.
- **Prüfbreiten:** 320, 390, 768, 1024, 1366 px; 100/130/160 %; Fiori/Fluent × hell/dunkel.

## 8. Bekannte Grenzen (Bestand, nicht in diesem Paket)

- `parseDateTimeLocal` rechnet in `time.Local`, der Tag in `workLocation`; in Produktion (systemd,
  Europe/Berlin) gleich, im Docker-Test (UTC) um die Zonenverschiebung versetzt (offener Punkt 12).
- Die festen Start-Wege am Vorgang (`/tickets|faults|tasks/{id}/time/start`) prüfen das Recht am Vorgang weiter
  nicht; `ref_type=project` über `/time/manual-web` ebenfalls nicht.
- Der Infrastruktur-Baum der Schnittstelle hat keinen Abteilungsfilter.

## 9. Festlegungen (Übersicht)

1. Neuer Lese-Endpunkt `GET /time/day` ohne Recht (nur eigene Daten), Systembenutzer 403.
2. Vorgangssuche `GET /time/refs`, ohne Suchtext die eigenen offenen Vorgänge.
3. Sichtprüfung des Vorgangs in `timeTargetInput` (manuell und Start), „sehen oder beteiligt“.
4. Beschreibung bei Vorgang aus dem geprüften Titel (`ref_title=1`).
5. Fuhrpark = `target_kind=plant`, Beschreibung bleibt „Anlage: …“.
6. Anlagen-Ziel ohne neue Abteilungsprüfung (Bestand).
7. Zeitstrahl 06–18 Uhr, erweitert; Lücken ≥ 15 min, heute bis jetzt; ohne Anwesenheit.
8. Keine Buchung über Mitternacht, keine Tätigkeit im Fenster.
9. Fenster bleibt nach dem Buchen offen; „Rückgängig“ über `X-PDH-Time-Id` + vorhandenes Löschen.
10. Fuhrpark-Picker als beschnittener Baum, Typen aus `infraTypeGroups`; Anlage-Picker unverändert.
11. Kein „+“ im Picker.
12. Zukunftstage gesperrt, Woche vor „heute“ nicht wählbar.
