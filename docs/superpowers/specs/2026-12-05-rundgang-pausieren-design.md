# Rundgang und Wartung unterbrechen, woanders weitermachen – Entwurf

Stand: 05.12.2026 · Branch `docs/rundgang-pausieren` (ab `main` 0.82.112) · nur Entwurf, noch kein Code ·
Entscheidungen des Anwenders vom 05.12.2026 eingearbeitet (letzter Abschnitt) · Bauplan Teil 1 und 2:
`docs/superpowers/plans/2026-12-05-rundgang-pausieren-teil1-2.md` · gebaut wird nach dem 12.12.2026

## Worum es geht

Wunsch des Anwenders (25.11.2026): Einen Rundgang oder eine Wartung, „wenn dieses aus mehreren Stationen besteht,
zwischendurch zu pausieren und an einem anderen Terminal, App, Smartphone oder in PDH selbst weiterzumachen bis zum
Ende“.

Entschieden (26.11.2026): **Jeder darf weitermachen**, nicht nur dieselbe Person. Typischer Fall ist der
Schichtwechsel: Frühschicht schafft Station 1 bis 3, die Spätschicht macht 4 und 5 und schließt ab.

Heute geht das nur halb. Was abgehakt ist, bleibt gespeichert. Zeit, Mitwirkende und Kommentar gibt es aber erst
am Ende des Assistenten. Wer mitten in der Checkliste aufhört, schließt das Fenster – und die Zeit ist weg. Die
nächste Person sieht nicht, wer zuletzt dran war, wo er aufgehört hat und was er ihr mitgeben wollte.

## Bestand am Code (05.12.2026, berichtigt gegenüber 25.11.2026)

| Punkt vom 25.11. | Stand heute | Fundstelle |
|---|---|---|
| Rundgang = Plan mit `is_round`, Stationen an `maintenance_plan_checklists.infrastructure_id` und `maintenance_task_steps.station_infra_id` | **stimmt.** Der Auftrag selbst hängt an der Bereichs-Anlage des Plans; der Name der Station steht als Momentaufnahme im Schritt (`station_name`). | `migrations/102_maintenance_rounds.up.sql`, `maintenance/steps.go` `BuildSteps` |
| Punkte, Fotos und Material werden sofort gespeichert; der Assistent springt zum ersten offenen Punkt | **stimmt.** Erst zum ersten offenen Pflichtpunkt, sonst zum ersten offenen. Dazu gibt es inzwischen sichtbaren Fortschritt: im Reiter **Rundgänge** Balken „14/32“ und Knopf **Rundgang fortsetzen**, an der Auftragsseite **Weiter durchführen**. | `completion_wizard.gohtml` (`S.ck.idx`), `maintenance_web.go` (`StepSummaries`), `maintenance.gohtml` |
| Kein Zustand „pausiert“; „Geht noch weiter“ verlangt Kommentar und legt eine Maßnahme an | **stimmt, genauer:** „Geht noch weiter“ gibt es nur im letzten Schritt – nach Material, Zeit und Mitwirkenden. Es verlangt mindestens 3 Zeichen Kommentar und Zeit (oder schon gebuchte eigene Zeit), legt eine **Maßnahme** an und setzt „in Arbeit“. Am Terminal gibt es zusätzlich **Warten**: setzt „wartet“, ohne Kommentar, nur aus „in Arbeit“. | `completion.go` `validateCompletion`, `CompletionWeb`; `terminal_vorgaenge.go` `TerminalVorgaengeWarten` |
| Zeit, Team und Kommentar nur im Browser bis zum Absenden | **stimmt.** Geht das Gerät aus oder läuft die Anmeldung ab, sind sie weg. Die Punkte selbst nicht. | `completion_wizard.gohtml` |
| Terminal findet Rundgänge nur über die Bereichs-Anlage, nicht über die Station | **stimmt.** Kachel „Wartungen“ und Vorgangsleiste suchen `maintenance_tasks.infrastructure_id` im Anlagenbaum des Terminals. Ein Terminal an „Presse 3“ sieht den Rundgang „Halle 2“ nicht. Die Leiste zeigt offene Wartungen außerdem erst ab dem Fälligkeitstag. | `terminal_wartung.go`, `terminal_vorgaenge.go` `vorgLoad` |
| Terminal-Token 5 min, Kartenwechsel verwirft den Assistenten | **teils berichtigt:** Abschluss-Token am Terminal **5 min**, gilt nur, solange dieselbe Kartenperson angemeldet ist, und nur das neueste je Vorgang. Abschluss-Token am **Leitstand 20 min**. „PDH öffnen“ am Terminal: Sitzung **15 min** ohne Verlängerung, endet bei Kartenwechsel und bei jedem Aufruf einer Terminal-Seite. In allen Fällen bleiben die Punkte, Zeit und Kommentar gehen verloren. | `terminal_vorgaenge.go` `terminalCompleteTTL`, `global_dashboard_complete.go`, `terminal_pdh.go` |
| App ohne Stationen und ohne Zeitbuchung | **stimmt, genauer:** Die App kann Punkte speichern (`POST …/steps/{stepID}`) und abschließen. Sie bekommt je Punkt nur Bezeichnung, Art, Wert, Pflicht, Min/Max – **ohne** Station, Checkliste und Reihenfolge. Zeit bucht die App nicht. Ihre Liste zeigt nur „meine offenen Vorgänge“. Der Stand (`base`) wird nur am ganzen Vorgang geprüft, nicht je Punkt. | `app_work.go`, `app_work_actions.go`, `app_work_merge.go` |
| Schritte werden bis zum ersten Wert bei jedem Öffnen neu angelegt | **stimmt und ist schärfer:** Jedes **Ansehen** baut neu – Assistent (`GET /complete/…`), Auftragsseite und App-Einzelansicht rufen `Service.Steps` → `BuildSteps(force=true)`. Das ist `DELETE` + `INSERT` ohne Sperre und ohne eindeutigen Index. Folgen: (1) Ein zweites Gerät tauscht die Kennungen der Punkte aus, das erste meldet beim Speichern „Punkt nicht gefunden“. (2) Öffnen zwei Geräte gleichzeitig, können Punkte **doppelt** entstehen. (3) Am Spiegel versucht schon das Ansehen zu schreiben. | `maintenance/service.go` `Steps`, `steps.go` `BuildSteps` |
| Keine Sperre, letzter Schreiber gewinnt | **stimmt für Punkte.** `SaveStep` überschreibt ohne Prüfung. Der Abschluss (`POST /complete/…`) läuft dagegen unter einer Sperre je Vorgang – aber nur je Server-Prozess (`workMoveLock`). | `steps.go` `SaveStep`, `completion.go` |
| Zeit an drei Stellen (Timer, `work_sessions`, App) | **berichtigt:** Die App bucht keine Zeit. Zeit entsteht heute an fünf Stellen: Uhr im PDH (`time_entries` ohne Ende), „Arbeit beginnen“ am Terminal (`work_sessions`, wird beim Stoppen zum Zeiteintrag), Assistent (stoppt die eigene Uhr **oder** bucht Minuten), Board-Verschieben (1 h), Bearbeiten in der Anwesenheit. Der Assistent stoppt **keine** laufende Terminal-Arbeit (`work_sessions`) – dieselbe Zeit kann so zweimal entstehen. | `timetracking.go`, `terminal_zeit.go`, `completion.go`, `work_move.go`, `attendance.go` |
| *neu* | **Rechte passen nicht zu „jeder darf weitermachen“.** Den Assistenten öffnet nur, wer am Auftrag `maintenance.edit` hat (Abteilung) **oder** beteiligt ist (zugewiesen, verantwortlich, in der Gruppe, oder niemand ist zugewiesen). Wer nur `maintenance.complete` hat und nicht zugewiesen ist, kommt nicht hinein. | `completion.go` `completionKind`, `completionInvolvedErr` |

**Voraussetzung: „Zeit 1“ ist auf `main`** (eine Schreibstelle für Zeitbuchungen, Paket `internal/core/timecheck`;
Auslöser in der Datenbank lehnen Überschneidungen derselben Person ab). Jede Zeit, die dieses Paket bucht – beim
Unterbrechen, bei Fertig und als gelber Eintrag nach dem automatischen Schließen –, geht über diese Schreibstelle, nie
daran vorbei. (Am 05.12.2026 lag „Zeit 1“ noch auf einem eigenen Branch.)

## Wege, die zur Wahl stehen

| Weg | Idee | Dafür | Dagegen |
|---|---|---|---|
| **A Abschnitte (empfohlen)** | Ein Auftrag besteht aus **Abschnitten**: Wer Punkte speichert, hat einen offenen Abschnitt. **Unterbrechen** beendet ihn mit Zeit, optionaler Übergabe-Notiz und Station. Der Auftrag bekommt keinen neuen Status, sondern steht auf „wartet“ mit dem Schild „unterbrochen“. | Beantwortet „wer, wann, wo, was mitgegeben“; Zeit gehört eindeutig zum Abschnitt (nie doppelt); gleich für Web, Terminal, Leitstand, App; kein neuer Status, den Startseite, Leitstand, App und Kennzahlen lernen müssten | Eine neue Tabelle; der Assistent bekommt eine zweite Abschluss-Art |
| B Teilabschluss je Station | Jede Station wird einzeln „fertig“ gemeldet (eigener Datensatz mit Zeit, Person, Notiz). | Sehr klare Übergabe; Zeit je Station auswertbar | Gilt nur für Rundgänge; wer mitten in einer Station aufhört, hat wieder dasselbe Problem; viel mehr Bedienung (jede Station ein kleiner Abschluss); Protokoll und Assistent müssten umgebaut werden |
| C Nur offen lassen | Kein neuer Zustand. Nur die technischen Lücken schließen (stabile Punkte, Prüfung je Punkt, Rundgang an der Station finden), dazu ein Knopf „Unterbrechen“, der nur die Zeit bucht. | Am kleinsten | „Wer hat aufgehört, wo, was ist zu beachten“ bleibt offen; vergessene Zeit bleibt verloren; der Schichtwechsel ist nicht sichtbar |

**Empfehlung: Weg A.** Er schließt die Lücken von C ohnehin mit ein (Teilpaket 1) und legt nur eine kleine Tabelle
dazu. Er hilft auch bei normalen Wartungen mit langer Checkliste, nicht nur bei Rundgängen. B ist eine Verfeinerung,
die später auf A aufsetzen kann (Auswertung „Zeit je Station“ aus den Abschnitten).

## Ziele

1. **Unterbrechen jederzeit**, auch mitten in der Checkliste – bei **jeder Wartung mit Checkliste**, nicht nur bei
   Rundgängen: ein Knopf im Assistenten (jeder Schritt) und im Menüband. Ein kurzes Fenster fragt Zeit (**Pflicht**,
   mit Vorschlag aus den erfassten Punkten), Mitwirkende (optional) und eine Übergabe-Notiz (freiwillig).
2. **Weitermachen überall**: Browser (beide Rahmen), Anlagenterminal mit Karte, Leitstand mit Karte, Smartphone im
   Browser, PDH-App. Der Assistent springt zum ersten offenen Punkt – an einem Terminal zum ersten offenen Punkt
   **seiner Station**.
3. **Jeder darf weitermachen**, der die Wartung in dieser Abteilung durchführen darf (siehe Rechte).
4. **Sichtbar**: „Unterbrochen von Max Muster, 05.12. 10:42, bei Station 3 von 5 (Presse 3) – 14 von 32 Punkten“
   samt Notiz – in der Liste Rundgänge, auf der Auftragsseite, im Assistenten oben, auf dem Board, im Leitstand und am
   Terminal der Station.
5. **Rundgang an der Station finden**: Terminal und App zeigen offene und unterbrochene Rundgänge auch dann, wenn nur
   eine **Station** in ihrem Anlagenbaum liegt.
6. **Vergessene Zeit nicht verlieren**: Geht ein Gerät aus oder unterbricht niemand, entsteht aus den gespeicherten
   Punkten ein Zeitvorschlag, den die Person bestätigt.

## Nicht-Ziele

- Teilabschluss je Station (Weg B) und Auswertung „Zeit je Station“.
- Offline-Arbeit in der App über das hinaus, was die Schnittstelle heute kann (Paket 3 der App gilt weiter).
- Die Schreibstelle für Zeitbuchungen selbst („Zeit 1“) – sie ist Voraussetzung, dieses Paket nutzt sie nur.
- Pausieren von Störungen, Tickets und Aufgaben (dort reicht „Geht noch weiter“ / „Warten“).
- Ein neuer Wert im Status (`open`, `in_progress`, `pending`, `done`, `skipped` bleiben).

## Anti-Ziele (darf nie passieren)

- **Nie verlorene Eingaben beim Gerätewechsel.** Jeder Punkt, jedes Foto, jedes Material ist gespeichert, bevor das
  Gerät „gespeichert“ meldet. Was noch nicht gesendet ist (Zeit, Notiz), wird beim Wechsel aus den Punkten
  vorgeschlagen.
- **Nie doppelt angelegte Punkte.** Ein Punkt der Checkliste gibt es je Auftrag genau einmal, auch wenn zwei Geräte
  gleichzeitig öffnen.
- **Nie still überschriebene Werte.** Hat jemand anderes einen Punkt inzwischen geändert, sieht man das und
  entscheidet selbst.
- **Nie doppelt gebuchte Zeit.** Ein Abschnitt hat höchstens einen eigenen Zeiteintrag; eine laufende Uhr oder
  Terminal-Arbeit derselben Person am selben Auftrag wird gestoppt, nicht daneben gebucht.
- **Nie Schreiben beim bloßen Ansehen** (auch nicht am Spiegel).

## Ablauf

### Durchführen und unterbrechen

1. Max öffnet den Rundgang (Liste Rundgänge, Auftrag, Board, Leitstand, Terminal, App).
2. Er hakt ab. Mit dem **ersten gespeicherten Punkt** beginnt sein Abschnitt (Server legt ihn an, wenn er noch
   keinen offenen hat). Der Zeitpunkt, an dem er den Assistenten geöffnet hat, geht mit (`opened_at`), damit der Weg zur
   ersten Station mitzählt.
3. Schichtende. Max tippt **Unterbrechen** (sichtbar in jedem Schritt, im Menüband unter „Vorgang“).
4. Fenster „Unterbrechen“:
   - **Zeit**: Vorschlag „08:10 – 10:42 (2:32 h)“ = vom Öffnen bzw. ersten Punkt bis jetzt. Läuft seine Uhr oder
     Terminal-Arbeit an diesem Auftrag, steht dort „wird gestoppt“ statt eines Feldes.
   - **Wer war dabei?** wie im Assistenten (gelbe Einträge für die anderen).
   - **Übergabe-Notiz** (optional, ein Satz): „Kran Station 4 gesperrt, Schlüssel bei Schichtführer.“
   - **Station**: vorbelegt mit der Station des zuletzt gespeicherten Punkts.
5. **Speichern** → Abschnitt zu, Zeit gebucht, Auftrag auf „wartet“, Schild „unterbrochen“, Eintrag im Verlauf
   („Unterbrochen bei Station 3 von 5 – 14 von 32 Punkten. Notiz: …“). Keine Maßnahme.
6. Fertig ist der Auftrag erst mit **Fertig** am Ende – wie heute. „Geht noch weiter“ bleibt für Wartungen ohne
   Checkliste bestehen.

### Weitermachen (Schichtwechsel)

1. Eva sieht den Rundgang mit Schild „unterbrochen“ (Board „Wartet“, Leitstand, Terminal an Station 4, App).
2. Sie öffnet ihn. Oben im Assistenten steht ein Kasten: „Unterbrochen von Max Muster, 10:42, Station 3 von 5.
   Notiz: …“ und der Fortschritt je Station (✓ ✓ ✓ ○ ○).
3. Der Assistent springt zum ersten offenen Punkt – am Terminal von Station 4 zu deren erstem offenen Punkt.
4. Mit ihrem ersten Punkt beginnt ihr Abschnitt; der Auftrag geht auf „in Arbeit“.
5. Sie beendet mit **Fertig** (Material, Zeit, Kommentar wie heute) oder unterbricht selbst.

### Zwei Personen gleichzeitig

- Erlaubt (entschieden 05.12.2026): Max macht Station 1–3, Eva gleichzeitig 4–5. Jeder hat seinen eigenen Abschnitt.
- Der Assistent zeigt je Station, wer dort zuletzt in den letzten 15 Minuten gespeichert hat: „Eva gerade bei
  Station 4“. Keine harte Sperre.
- Speichern zwei denselben Punkt, gewinnt nicht still der Letzte: der Zweite bekommt „Inzwischen von Eva erfasst:
  12,4 bar – **Übernehmen** oder **Meinen Wert speichern**“ (Prüfung je Punkt, siehe Daten).
- **Fertig** darf nur, wer als Letzter offenen Abschnitt hat – sonst Hinweis „Eva arbeitet noch (Station 4).
  Trotzdem abschließen?“. Beim Abschluss werden alle anderen offenen Abschnitte ohne Zeit geschlossen und die
  betroffenen Personen bekommen einen Zeitvorschlag (gelber Eintrag).

### Dieselbe Person wechselt das Gerät

Max hakt am Tablet ab, der Akku ist leer, er macht am Terminal weiter. Sein Abschnitt bleibt **derselbe** (höchstens
ein offener Abschnitt je Person und Auftrag). Am Terminal sieht er seine Punkte und unterbricht oder beendet dort.

### Vergessen zu unterbrechen

Ein Abschnitt ohne neuen Punkt seit **2 Stunden** (entschieden 05.12.2026) wird vom PDH geschlossen: Zeit vom Beginn
bis zum letzten Punkt als **gelber Eintrag** für die Person selbst, geschrieben über die Schreibstelle von „Zeit 1“ („Rundgang Halle 2 – bitte bestätigen“, Reiter
„Unbestätigt“ in den Zeitbuchungen). Der Auftrag bekommt das Schild „unterbrochen (automatisch)“.

## Daten

### Neue Tabelle `maintenance_task_sessions` (Abschnitte)

| Spalte | Bedeutung |
|---|---|
| `id` | `pdh_uuid_v7()` |
| `task_id` | Auftrag (`ON DELETE CASCADE`) |
| `user_id` | wer |
| `started_at` | Öffnen des Assistenten bzw. erster Punkt |
| `last_step_at` | letzter gespeicherter Punkt (für Anzeige und Zeitvorschlag) |
| `ended_at`, `end_kind` | `paused`, `finished`, `auto`, `closed_by_other` |
| `station_infra_id`, `station_name` | Station beim Unterbrechen (Momentaufnahme) |
| `note` | Übergabe-Notiz (höchstens 500 Zeichen) |
| `origin_via` | Browser, Terminal (Karte/gewählt), Leitstand, App – wie `record_history.origin_via` |
| `time_entry_id` | der eine eigene Zeiteintrag dieses Abschnitts (oder leer) |

Eindeutiger Teilindex: höchstens **ein offener Abschnitt je Person und Auftrag**
(`UNIQUE (task_id, user_id) WHERE ended_at IS NULL`).

### Punkte stabil machen

- **Aufbauen nur beim Schreiben.** `GET` (Assistent, Auftragsseite, App) liest nur. Fehlen die Punkte noch, zeigt
  das Ansehen die Vorschau aus dem Plan; angelegt werden sie beim ersten Schreibweg (Punkt speichern, Unterbrechen,
  Fertig, App „Beginnen“).
- **Abgleich statt Löschen und Neuanlegen.** Solange nichts erfasst ist, gleicht der Aufbau mit dem Plan ab: fehlende
  Punkte dazu, entfallene unberührte weg, **vorhandene behalten ihre Kennung**.
- **Sperre je Auftrag** in der Datenbank (`pg_advisory_xact_lock` über die Auftragskennung) – gilt für beide Server.
- **Eindeutiger Index** auf `(task_id, plan_checklist_id, template_item_id)` für Punkte aus dem Plan. Die Migration
  räumt vorher vorhandene Doppel auf (behält den Punkt mit Wert, Foto oder ältester Anlage, hängt Fotos um).

### Prüfung je Punkt

- Neue Spalte `maintenance_task_steps.version` (Zähler, +1 bei jedem Speichern).
- Web und App schicken die Version mit, auf der ihr Wert beruht. Weicht sie ab **und** ist der gespeicherte Wert ein
  anderer → `409` mit dem jetzigen Wert, wer und wann. Gleicher Wert → einfach „gespeichert“.
- Ohne Version (alte App) gilt das heutige Verhalten; die Antwort enthält die neue Version.

### Was wann gespeichert wird

| Eingabe | wann | wo |
|---|---|---|
| Punkt, Foto | sofort | `maintenance_task_steps`, `attachments` (wie heute) |
| Material | sofort | Reservierung (wie heute) |
| Beginn des Abschnitts | beim ersten Punkt | `maintenance_task_sessions` |
| Zeit, Mitwirkende, Übergabe-Notiz | beim Unterbrechen | Abschnitt, `time_entries`, Verlauf |
| Zeit, Mitwirkende, Kommentar | bei Fertig | wie heute, Abschnitt `finished` |

## Zeit

- **Jede Person bucht ihren eigenen Abschnitt.** Max' 2:32 h gehören Max, Evas Zeit Eva. Mitwirkende bekommen
  denselben Zeitraum als gelben Eintrag wie heute.
- **Unterbrechen stoppt die Uhr.** Läuft für die Person an diesem Auftrag eine Uhr (`time_entries` ohne Ende) oder
  Terminal-Arbeit (`work_sessions`), wird sie gestoppt und dem Abschnitt zugeordnet. Sonst bucht das Fenster die
  vorgeschlagenen oder geänderten Minuten. Nie beides.
- **Einmal je Abschnitt.** `time_entry_id` am Abschnitt; ein zweites Unterbrechen desselben Abschnitts (Doppelklick,
  zweites Gerät) bucht nichts mehr. Dazu die Einmal-Kennung wie beim Material (`request_once`).
- **Fertig** nutzt denselben Weg für den letzten Abschnitt (heutige Regel „Zeit Pflicht, wenn noch keine eigene
  gebucht“ bleibt).
- **Überschneidung**: Der Zeitvorschlag beginnt nie vor dem Ende des letzten eigenen Eintrags der Person. Überschneidet
  die Eingabe einen eigenen Eintrag, lehnt die Schreibstelle von „Zeit 1“ ab (Satz aus der Datenbank, 409). Der
  gelbe Eintrag nach dem automatischen Schließen wird in die freie Lücke eingepasst, nie abgelehnt.
- **Pause der Person** (Anwesenheit „Pause Beginn“) ist etwas anderes als Unterbrechen des Rundgangs. Sie stoppt die
  Uhr nicht von selbst (wie heute) – nur Hinweis im Fenster, falls die Person gerade in Pause gebucht ist.

## Anzeige

| Ort | Was erscheint |
|---|---|
| Wartung › Rundgänge | Balken wie heute, dazu Schild „unterbrochen“ mit Person, Zeit, Station; Knopf **Rundgang fortsetzen** |
| Auftragsseite | Kasten „Unterbrochen …“ mit Notiz; Reiter Verlauf mit allen Abschnitten (wer, von–bis, Stationen, Zeit) |
| Assistent | Kasten oben (letzte Unterbrechung, Notiz); Fortschritt je Station; „Eva gerade bei Station 4“; Knopf **Unterbrechen** in jedem Schritt |
| Board | Spalte „Wartet“ (entschieden 05.12.2026) mit Schild „unterbrochen · Station 3/5“ |
| Leitstand | Wartungskarte mit Schild und Fortschritt „14/32“; Fertig/Weiter per Karte wie heute |
| Anlagenterminal | Kachel „Wartungen“ und Vorgangsleiste: Rundgänge mit einer Station im Anlagenbaum, Text „Station 4 von 5 hier“; offen erst ab Fälligkeit, unterbrochen immer |
| App | Liste „An dieser Anlage“ über Scan auch für Stationen; Kasten „Unterbrochen“ im Vorgang |
| Protokoll-PDF | je Station die Person(en), die dort erfasst haben (aus `checked_by`), Abschnitte mit Zeiten im Anhang |

Neuer Rahmen: Menüband „Vorgang“ → **Durchführen / Fortsetzen**, **Unterbrechen** (ausgegraut mit Grund ohne Recht
oder ohne eigenen offenen Abschnitt). Klassischer Rahmen: Knöpfe auf der Auftragsseite und in der Liste Rundgänge.
Schild mit `--warn-soft`/`--warn` aus `tokens.css`, in Fiori und Fluent, hell und dunkel. Neu-anlegen- und
Fertigstellen-Assistent bleiben in beiden Rahmen erreichbar (`TestFrameHasWizards`).

## Terminal und Leitstand

- **Finden**: zusätzlich zur Anlage des Auftrags zählen `station_infra_id` der Punkte (und vor dem Aufbau die
  Stationen des Plans). Rechteprüfung weiter je Auftrag (`cardPersonCan` / `vorgCan`).
- **Öffnen an der Station**: Der Assistent bekommt `?station=<Anlage>` und springt zum ersten offenen Punkt dieser
  Station; danach geht es normal weiter.
- **Unterbrechen am Terminal**: im Assistenten wie überall; dazu wird **Warten** in der Leiste für Wartungen mit
  Checkliste zu **Unterbrechen** (dasselbe Fenster, ohne Karte nur mit gewählter Person wie heute).
- **Abgelaufenes Token**: Läuft das 5-Minuten-Token ab, während der Assistent offen ist, fragt er „Karte bitte erneut
  vorhalten“ und holt ein neues Token. Was im Fenster steht (Zeit, Notiz), bleibt dabei im Fenster. Kartenwechsel
  beendet wie heute – vorher bietet der Assistent **Unterbrechen** für die bisherige Person an; tut sie es nicht,
  greift die automatische Schließung (gelber Eintrag).

## App-Schnittstelle (`/api/app/v1`)

Die App selbst ist ein eigenes Repository; hier steht nur, was die Schnittstelle liefern muss.

- `GET /work/maintenance/{id}`: je Punkt zusätzlich `station_id`, `station_name`, `checklist`, `sort`, `version`,
  `checked_by`, `checked_at`; dazu `stations` (Reihenfolge, erfasst/gesamt), `pause` (letzte Unterbrechung: wer, wann,
  Station, Notiz), `sessions_open` (wer arbeitet gerade). Liest nur.
- `POST …/steps/{stepID}`: nimmt `version`; Abweichung → `409 app_conflict` mit dem jetzigen Wert.
- `POST /work/maintenance/{id}/pause` `{minutes | start,end, colleagues, note, station_id}` – Unterbrechen mit Zeit
  (genau einmal über `X-PDH-Once`).
- `POST …/finish` nimmt künftig ebenfalls Zeit an (`minutes`, `start`); ohne Angabe wie heute.
- `GET /scan?code=` einer Station liefert auch die offenen Rundgänge, in denen sie Station ist.
- Spiegel und Wartung: Schreibwege wie alle App-Schreibwege (`AppWrite`, `mirrorGate`).

## Rechte (Vorschlag)

Kein neues Recht. Unterbrechen und Weitermachen sind Teil des **Durchführens**:

| Handlung | Recht (je Abteilung des Auftrags, `hasPermRec`) |
|---|---|
| Rundgang ansehen, Unterbrechungen sehen | `maintenance.view` |
| Punkte erfassen, unterbrechen, weitermachen | `maintenance.complete` **oder** `maintenance.edit` **oder** beteiligt (wie heute); am Leitstand/Terminal die Kartenperson mit denselben Rechten |
| Fertig | wie heute (`maintenance.complete` oder beteiligt) |
| Offenen Abschnitt einer anderen Person schließen | `maintenance.edit` |
| Fremde Übergabe-Notiz ändern | niemand (nur ergänzen per Verlauf) |

Damit wird „jeder darf weitermachen“ umgesetzt: Wer Wartungen dieser Abteilung durchführen darf, darf weitermachen –
auch ohne Zuweisung. Die heutige Prüfung im Assistenten (`completionKind`: nur `maintenance.edit` oder beteiligt)
wird für Wartungen um `maintenance.complete` erweitert. Niemand verliert dadurch etwas; Rollen mit
`maintenance.complete` dürfen etwas mehr. Handbuch „Administration“ und Änderungsprotokoll (`### Sicherheit`) nennen das.

## Spiegel und Wartungsmodus

- **Spiegel (nur lesen)**: Ansehen geht, inklusive Unterbrechungs-Kasten. Weitermachen, Punkte, Unterbrechen →
  Hinweis „Am Spiegel nur lesen – bitte am aktiven Server weitermachen“. Weil `GET` nicht mehr schreibt, gibt es dort
  keine Fehler im Protokoll mehr.
- **Wartungsmodus / Rollentausch mitten im Rundgang**: Gespeicherte Punkte sind gespeichert. Scheitert ein Punkt,
  zeigt der Assistent „nicht gespeichert“ am Punkt und versucht es beim nächsten Tippen erneut. Abschnitte und
  Sperren liegen in der Datenbank, nicht im Prozess – sie gelten nach dem Rollentausch weiter.
- Die automatische Schließung vergessener Abschnitte läuft nur am aktiven Server.

## Schnitt in Teilpakete

Versionen: die jeweils nächste Korrekturversion auf `main`; Migrationen mit der nächsten freien Nummer – beim Bau gegen
`main` prüfen (am 05.12.2026: `main` bei 255, 256 bis 258 auf anderen Branches in Arbeit). Gebaut wird nach dem
12.12.2026; Teil 1 und 2 in einem Bauplan (siehe Kopf), Teil 3 und 4 danach.

1. **Punkte stabil** – nur lesendes Ansehen, Abgleich statt Neuaufbau, Sperre je Auftrag, eindeutiger Index mit
   Aufräumen der Doppel, `version` je Punkt mit 409 in Web und App. Keine sichtbare neue Funktion, behebt aber
   „Punkt nicht gefunden“ und Doppel. (Eine Migration, kein neues Recht.)
2. **Unterbrechen und Abschnitte** – Tabelle, Fenster „Unterbrechen“ im Assistenten, Zeitvorschlag und einmalige
   Buchung, Uhr/Terminal-Arbeit stoppen, Status „wartet“ mit Schild, Anzeige in Rundgänge, Auftrag, Board,
   Leitstand, Verlauf; Rechte-Erweiterung um `maintenance.complete`; automatische Schließung mit gelbem Eintrag.
3. **Terminal und Leitstand** – Rundgang an der Station finden, `?station=`, Unterbrechen statt Warten, Token
   erneuern per Karte ohne Verlust, Angebot „Unterbrechen“ vor dem Kartenwechsel.
4. **App-Schnittstelle** – Stationsfelder, `pause`, Zeit bei `finish`, `version` je Punkt, Scan einer Station.
   Danach baut die App (eigenes Repository) ihre Seite.

## Tests

- Zwei gleichzeitige Aufrufe des Aufbaus (zwei Verbindungen) → jede Checkliste genau einmal, Kennungen unverändert.
- Ansehen (`GET` Assistent, Auftrag, App) schreibt nichts (Zähler der Zeilen und `updated_at` unverändert).
- Migration räumt Doppel auf: Wert und Foto bleiben am verbleibenden Punkt.
- Punkt mit alter Version und anderem Wert → 409 mit jetzigem Wert; gleicher Wert → 200.
- Unterbrechen: Abschnitt zu, genau ein Zeiteintrag; zweites Unterbrechen desselben Abschnitts bucht nichts; laufende
  Uhr und `work_sessions` werden gestoppt und nicht zusätzlich gebucht; Überschneidung mit eigenem Eintrag → abgelehnt.
- Gerätewechsel derselben Person → derselbe Abschnitt.
- Zwei Personen: zwei Abschnitte; Fertig schließt den anderen ohne Zeit und legt den gelben Vorschlag an.
- Automatische Schließung nach Ruhezeit (Zeit gesteuert im Test), nur am aktiven Server.
- Rechte: nur `maintenance.complete` in der Abteilung → darf weitermachen; in anderer Abteilung → 403; Betrachter →
  403; fremden Abschnitt schließen nur mit `maintenance.edit`.
- Terminal: Rundgang erscheint am Terminal einer Station, nicht an einem fremden; `?station=` springt richtig.
- Spiegel: Schreibwege abgewiesen, Ansehen ohne Fehler.
- App: Felder vorhanden, `pause` genau einmal, 409 bei veralteter Version.
- Browser: Assistent mit Unterbrechen-Fenster, Schild in Liste, Board und Leitstand – Fiori/Fluent, hell/dunkel,
  320–1366 px, beide Rahmen; Kopfleiste unverändert.

## Handbuch und Änderungsprotokoll

Handbuch (`help.gohtml`):

- Kapitel Wartung, Kasten „Kontrollrundgang“: Schritt „Unterbrochen?“ ersetzen durch ein eigenes „So geht's“
  **„Rundgang unterbrechen und woanders weitermachen“** (Unterbrechen tippen → Zeit prüfen → Notiz → Speichern;
  Weitermachen an Terminal, Leitstand, Handy, App; Schichtwechsel; zu zweit).
- Kapitel Anlagenterminal: Rundgänge an der Station, Unterbrechen statt Warten, Karte erneut vorhalten.
- Kapitel PDH-App: Stationen und Unterbrechen.
- Kapitel Zeiterfassung: gelber Eintrag nach vergessenem Unterbrechen.
- Kapitel Administration: Weitermachen mit `maintenance.complete`.
- Skizze in `help_figures.gohtml`: Assistent mit Knopf „Unterbrechen“ und Kasten „Unterbrochen von …“.

`CHANGELOG.md` (je Teilpaket):

- Behoben: Öffnen zwei Geräte dieselbe Wartung, entstehen keine doppelten Prüfpunkte mehr und gespeicherte Werte
  gehen nicht mehr verloren.
- Neu: Hat jemand einen Prüfpunkt inzwischen geändert, zeigt das PDH dessen Wert und fragt, welcher gilt.
- Neu: Rundgänge und Wartungen lassen sich jederzeit unterbrechen – mit Zeit und Übergabe-Notiz – und an jedem
  Gerät von jeder berechtigten Person fortsetzen.
- Neu: Unterbrochene Rundgänge zeigen, wer wann bei welcher Station aufgehört hat.
- Neu: Das Anlagenterminal zeigt Rundgänge, deren Station an dieser Anlage liegt, und springt zu ihren Punkten.
- Neu: Vergessen zu unterbrechen? Die Zeit kommt als gelber Eintrag zum Bestätigen in die Zeiterfassung.
- Sicherheit: Wartungen weiterführen darf auch, wer „Wartung abschließen“ in der Abteilung hat, ohne zugewiesen zu sein.

## Entscheidungen des Anwenders, 05.12.2026

Alle sechs Fragen hat der Anwender mit der Empfehlung **A** beantwortet. Dazu gilt weiter die Festlegung vom 26.11.2026:
**Jeder darf weitermachen** (Schichtwechsel). Gebaut wird nach dem 12.12.2026.

1. **Board und Leitstand:** Ein unterbrochener Auftrag steht in **„Wartet“** mit dem Schild „unterbrochen“ – man sieht
   sofort, dass gerade niemand dran ist.
2. **Zeit beim Unterbrechen:** **Pflicht**, mit Vorschlag aus den erfassten Punkten; ein Tipp auf „Speichern“ reicht
   meistens. Läuft eine Uhr oder Terminal-Arbeit an diesem Auftrag, wird sie gestoppt statt nach Minuten gefragt.
3. **Zwei Personen gleichzeitig:** **ja**, jeder an seinen Stationen. Das PDH zeigt, wer wo ist, und fragt nach, wenn
   zwei denselben Punkt speichern.
4. **Übergabe-Notiz:** **freiwillig**; sie erscheint beim Nächsten oben im Assistenten.
5. **Umfang:** **jede Wartung mit Checkliste**, nicht nur Rundgänge.
6. **Vergessen zu unterbrechen:** Nach **2 Stunden** ohne neuen Punkt schließt das PDH den Abschnitt; die Zeit kommt als
   **gelber Eintrag** zum Bestätigen.

Folgen für diesen Entwurf: Die Abschnitte oben sind entsprechend angepasst („Zeit 1“ ist Voraussetzung, Zeit Pflicht,
Umfang jede Wartung mit Checkliste). Was beim Bauplan noch zu entscheiden blieb (z. B. wer beim Abschließen den offenen
Abschnitt einer anderen Person mitschließen darf), steht im Bauplan unter „Offene Fragen an den Anwender“.