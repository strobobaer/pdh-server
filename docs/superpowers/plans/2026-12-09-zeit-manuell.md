# Bauplan: Fenster „Zeit manuell erfassen“ (0.82.142)

Entwurf: `docs/superpowers/specs/2026-12-09-zeit-manuell-design.md`. Arbeitsordner `D:/pdh-zeitmanuell`,
Branch `feature/zeit-manuell`. **Keine Migration, kein neues Recht** (begründet im Entwurf 5.1/5.4: der
Lese-Endpunkt liest nur eigene Zeiten wie `/time`; Vorgänge prüfen das vorhandene Ansichtsrecht am Datensatz).

Prüfbefehle (Git Bash über PowerShell, nie PowerShell direkt):

```
& 'C:\Program Files\Git\bin\bash.exe' -lc 'cd /d/pdh-zeitmanuell && export GOCACHE=/d/go-cache && go vet ./... && go test ./internal/core/timecheck/ ./internal/web/ -count=1 -run "TestTime|TestZeit|TestFree|TestBusy|TestInfraPicker|TestI18n|TestColorLiterals|TestUIFiles|TestBase|TestFrame|TestNoFixedKind|TestHelp|TestChangelog|TestEveryPage|TestDetailPrint|TestNoExternal|TestClassic|TestNoUTCDayTruncate|TestRibbon"'
docker exec pdh-lab-mssql-postgres-1 psql -U pdh -d postgres -c "CREATE DATABASE pdh_test_zeit142"   # einmalig
& 'C:\Program Files\Git\bin\bash.exe' -lc "cd /d/pdh-zeitmanuell && export GOCACHE=/d/go-cache PDH_TEST_DSN='postgres://pdh:lab-pdh-test@127.0.0.1:54330/pdh_test_zeit142?sslmode=disable' && go vet -tags integration ./internal/web && go test -tags integration ./internal/web/ ./internal/core/timecheck/ -count=1 -run 'TestTime|TestZeit|TestBusy|TestArchive'"
```

Vor dem Merge: `git fetch origin main`, `git show origin/main:VERSION` – ist 0.82.142 dort schon vergeben, die
nächste Korrekturversion nehmen.

---

## Aufgabe 1 – Belegung und Lücken aus `timecheck` exportieren

Datei `internal/core/timecheck/busy.go` (Hülle), neu `internal/core/timecheck/free.go`, Tests
`internal/core/timecheck/free_test.go`, `internal/core/timecheck/busy_integration_test.go`.

```go
// Interval: eine belegte oder freie Strecke [Start, End); Open = bis offen (laufend).
type Interval struct {
	Start, End time.Time
	Open       bool
	Kind       string // "entry", "running", "terminal"; bei Lücken ""
}

// Busy: belegte Strecken der Person in [from, to) nach genau der Regel des Auslösers (readBusy ohne
// excludeID und ohne skipRunning).
func Busy(ctx context.Context, q Querier, userID string, from, to time.Time) ([]Interval, error)

// FreeGaps: Lücken in [from, to) zwischen den (gemergten) belegten Strecken, jede mindestens min lang.
// Eine offene Strecke belegt bis to.
func FreeGaps(busy []Interval, from, to time.Time, min time.Duration) []Interval
```

Tests (rein, `free_test.go`):
- `TestFreeGapsEmptyDay`: keine Belegung, 06–18, min 15 → genau eine Lücke 06:00–18:00.
- `TestFreeGapsMergesOverlaps`: 07–09 und 08:30–10 → Lücken 06–07, 10–18 (keine bei 09–08:30).
- `TestFreeGapsMinLength`: 07:00–07:50 und 08:00–09:00 → Lücke 07:50–08:00 fehlt (10 min < 15).
- `TestFreeGapsOpenBlocksRest`: offene Strecke ab 13:05 → letzte Lücke endet 13:05, keine danach.
- `TestFreeGapsClipsToWindow`: Belegung 05:00–06:30 (vor dem Fenster begonnen) → erste Lücke ab 06:30.

Integration (`busy_integration_test.go`, Tag `integration`):
- `TestBusyMatchesTrigger`: Buchung 08–09, laufende Zeit ab 13:00, Terminal-Arbeit (`work_sessions`, jünger
  18 h), leere Zeile 10:00–10:00 → `Busy` liefert 3 Strecken (Kinds entry/running/terminal, die leere fehlt);
  Zusatz: ein `Writer.Check` in jeder gemeldeten Strecke ergibt `*database.Refusal`, in jeder `FreeGaps`-Lücke
  `nil`.

## Aufgabe 2 – Vorgang am Server prüfen, Beschreibung aus dem Titel

Datei `internal/web/handler.go` (`timeTargetInput`), neu `internal/web/time_refs.go`.

```go
// timeRefKinds: Vorgangsarten, die das Fenster und die Prüfung kennen (Schlüssel = ref_type).
var timeRefKinds = []string{"fault", "ticket", "task", "maintenance"}

// timeRefVisible: Titel des Vorgangs, wenn er besteht, nicht archiviert ist und die Person ihn sehen darf
// (hasPermRec(appViewPerm[kind], myWorkKind[kind].scopeRef, id) || recordInvolved). ok=false → 404.
func (h *Handler) timeRefVisible(r *http.Request, kind, id string) (title string, ok bool)
```

In `timeTargetInput` im Zweig ohne `target_kind`: ist `in.RefType` eine der `timeRefKinds`, dann
`timeRefVisible`; sonst (project, production) wie bisher. Nicht sichtbar oder nicht vorhanden →
`http.Error(w, uiError(lang, "Vorgang nicht gefunden."), 404)`. Archiviert bleibt 423 über `SetRecordGuard`
(die Prüfung hier schließt archivierte nicht aus, damit der Satz 423 bleibt). Ist `r.FormValue("ref_title") == "1"`:
`in.Description = timeRefLabel(kind) + ": " + title` plus `" – " + Notiz` (Notiz = bisherige `description`,
`zeitText`-Regeln: Leerraum zusammengezogen, Gesamtlänge ≤ 200, sonst 400 mit dem vorhandenen Satz).
`timeRefLabel` übersetzt dabei auch `task` → „Aufgabe“ (heute Rohwert).

Tests anpassen: alle Aufrufe von `/time/start-web` und `/time/manual-web` mit `ref_id: newRefUUID()`
(`grep -n 'newRefUUID()' internal/web/*_integration_test.go`, u. a. `TestTimeStartWebStopsRunning`,
`TestTimeStartWebStaleRegular`, `TestTimeStartWebTwice`, `TestTimeManualWebOverlap`,
`TestTimeRefusalNeverDatabaseText`, `TestTimeStartWebActivityAfterCommit`, `zeit_ziele_integration_test.go`,
`zeit_nacharbeit_test.go`) bekommen einen echten Vorgang über neue Hilfe `w.ticketFor(u)` (Ticket mit
`created_by = u`, damit `recordInvolved` greift). Die festen Wege `/tickets/{id}/time/start` usw. bleiben
unverändert (Bestand).

Neue Tests (`time_refs_integration_test.go`):
- `TestTimeManualRefMustBeVisible`: Ticket einer fremden Abteilung, Person mit `tickets.view` nur in eigener
  Abteilung → 404 „Vorgang nicht gefunden.“, keine Zeile; erfundene Kennung → 404; eigenes Ticket → 204.
- `TestTimeStartWebRefMustBeVisible`: dasselbe für `/time/start-web`.
- `TestTimeManualRefTitleFromServer`: `ref_title=1`, `description=Ölwechsel` → gespeichert
  „Ticket: <Titel> – Ölwechsel“; ohne Notiz „Ticket: <Titel>“; ein mitgeschickter fremder Titel kommt nie vor.
- `TestTimeManualRefArchived423`: archiviertes Ticket → 423 (wie `archive_guard_test.go:352`).
- Rein (`time_refs_test.go`): `TestTimeRefLabelTask` → `timeRefLabel("task") == "Aufgabe"`.

## Aufgabe 3 – Kennung der neuen Buchung in der Antwort

Datei `internal/web/handler.go` (`TimeManualWeb`): nach `StartWith` bei `e != nil`
`w.Header().Set("X-PDH-Time-Id", e.ID)` vor `WriteHeader(204)`. Status bleibt 204.

Test (Integration, `time_refs_integration_test.go`): `TestTimeManualReturnsID` – Kopfzeile ist eine UUID, die
Zeile mit dieser Kennung gehört der Person; `DELETE /time/{id}/delete-web` damit → Zeile weg.

## Aufgabe 4 – `GET /time/day`

Neu `internal/web/time_day.go`, Route in `handler.go` neben `r.Get("/time/it-assets", …)`:
`r.Get("/time/day", h.TimeDayWeb)`. Name endet auf `Web`, Pfad ohne print/labels/report/booking
(`TestDetailPrintRoutesRegistered`), kein `baseData(r, "<seite>")`.

```go
type timeDayEntry struct {
	ID       string `json:"id"`
	From     string `json:"from"`
	To       string `json:"to"`
	FromMin  int    `json:"from_min"`
	ToMin    int    `json:"to_min"`
	Title    string `json:"title"`
	Kind     string `json:"kind"`
	Running  bool   `json:"running"`
	Terminal bool   `json:"terminal"`
	Pending  bool   `json:"pending"`
}
type timeDayGap struct{ From, To string; FromMin, ToMin, Min int } // JSON from,to,from_min,to_min,min
type timeDayResp struct {
	Day     string         `json:"day"`
	Today   bool           `json:"today"`
	Now     string         `json:"now"`
	NowMin  int            `json:"now_min"`
	Axis    [2]int         `json:"axis"`
	Entries []timeDayEntry `json:"entries"`
	Busy    [][2]*int      `json:"busy"` // [von, bis|null] in Minuten ab Tagesbeginn
	Free    []timeDayGap   `json:"free"`
}

func (h *Handler) TimeDayWeb(w http.ResponseWriter, r *http.Request)
// timeDayBounds: Beginn/Ende des Ortstags d in workLocation (localDayStart, AddDate(0,0,1)).
func timeDayBounds(d time.Time) (start, end time.Time)
// timeDayAxis: 06:00–18:00 in Minuten, erweitert auf volle Stunden um die Einträge.
func timeDayAxis(entries []timeDayEntry) [2]int
```

Ablauf: Systembenutzer → 403 `uiError("Nicht für das Terminal.")`; `d` fehlt → heute; ungültig oder nach heute
→ 400. Einträge der Person mit Überlappung des Tages (SQL wie `readBusy`, dazu `description`, `target_kind`,
`ref_type`, `pending`, Typ der Anlage über `LEFT JOIN infrastructure`), Beschriftung über
`TimeEntry.DisplayTitle()`, Art über neue `timeDayKind(refType, targetKind, infraType)` (Vorgangsart,
„Anlage“, „Fuhrpark“ wenn `infraTypeGroup(typ)=="fleet"`, „IT“, „Sonstiges“, übersetzt mit `tr`). Laufende
Terminal-Arbeit (`work_sessions`, jünger `timecheck.StaleAfter`) als Eintrag `terminal:true` mit `title`.
Minuten werden auf den Tag geklemmt (Vortag → 0, offen → jetzt bzw. Tagesende). `Busy`/`Free` aus
`timecheck.Busy` und `timecheck.FreeGaps(…, axisStart, min(axisEnd, jetzt falls heute), 15*time.Minute)`.
Fehler: `uiError`-Satz, nie Datenbanktext.

Tests:
- Rein (`time_day_test.go`): `TestTimeDayBoundsDST` (29.03.2026 → 23 h, 25.10.2026 → 25 h),
  `TestTimeDayAxis` (leer → [360,1080]; Eintrag 05:10–19:20 → [300,1200]), `TestTimeDayKindFleet`
  (`plant` + `vehicle` → „Fuhrpark“, `plant` + `line` → „Anlage“), `TestTimeDayRouteRegistered` (Router hat
  `GET /time/day`).
- Integration (`time_day_integration_test.go`): `TestTimeDayOwnOnly` (fremde Buchung am selben Tag fehlt),
  `TestTimeDayCrossMidnight` (Buchung 22:00 Vortag – 02:00 erscheint mit `from_min=0`, `to_min=120`),
  `TestTimeDayRunningAndTerminal` (laufende Zeit `running:true`, keine Lücke nach ihrem Beginn; Terminal-Arbeit
  `terminal:true`), `TestTimeDayFreeMatchesCheck` (jede gemeldete Lücke lässt sich mit `POST /time/manual-web`
  buchen → 204; eine Minute in einer Belegung → 409), `TestTimeDaySystemUser403`, `TestTimeDayFuture400`,
  `TestTimeDayNoDatabaseText` (kaputte Abfrage über Hook → Text ohne „SQLSTATE“, „ERROR:“, „FEHLER:“).

## Aufgabe 5 – `GET /time/refs`

Datei `internal/web/time_refs.go`, Route `r.Get("/time/refs", h.TimeRefsWeb)`.

```go
type timeRefOption struct {
	Kind   string `json:"kind"`
	ID     string `json:"id"`
	Title  string `json:"title"`
	Status string `json:"status"`
	Infra  string `json:"infra,omitempty"`
}
func (h *Handler) TimeRefsWeb(w http.ResponseWriter, r *http.Request)
```

Ohne `q`: `myOpenWorkSQL` je Art (ohne setup), höchstens 20 gesamt, neueste zuerst. Mit `q` (2–80 Zeichen,
länger → 400): je Art `sightSQL(scope, myWorkKind[k].scopeRef, "r", n)`, Titel oder Nummer `ILIKE`,
`archived_at IS NULL`, `LIMIT 30`, danach je Kandidat `hasPermRec(appViewPerm[k]) || recordInvolved`, höchstens
10 je Art. Pfad der Anlage über `infraPath` mit `constructionLabeler` (gesperrte Bau-Anlage → nur „Im Bau“).
Systembenutzer 403. Antwort `{"data":[…]}`.

Tests (Integration, `time_refs_integration_test.go`): `TestTimeRefsSight` (fremde Abteilung fehlt, beteiligt
ohne Recht erscheint), `TestTimeRefsNoArchived`, `TestTimeRefsMine` (ohne q nur eigene offene),
`TestTimeRefsMatchesBooking` (jeder Treffer lässt sich buchen → 204), `TestTimeRefsSystemUser403`.
Rein: `TestTimeRefsQueryTooLong` (81 Zeichen → 400 ohne Datenbank).

## Aufgabe 6 – Anlagen-Baum-Picker: faul und Typfilter

Dateien `web/templates/widgets/infra_tree_picker.gohtml`, `web/static/ui/pdh-app.js`, `web/static/ui/pdh.css`,
`internal/web/infra_type_groups.go`, `internal/web/template_funcs.go`.

- Vorlage: in der normalen Form (Z. 32–35) `{{if .Lazy}} data-infra-lazy{{end}}{{with .Types}} data-infra-types="{{.}}"{{end}}`;
  Kopfkommentar um `Lazy`, `Types` ergänzen. Ohne die Parameter gleiche Ausgabe.
- Go: `func infraGroupTypes(group string) string` (sortiert, mit Leerzeichen, aus `infraTypeGroups`), als
  Vorlagenfunktion `infraGroupTypes` registrieren.
- JS (`pdh-app.js`): `buildInfraTypeView(tree, types)` – Knoten der Typen samt Vorfahren mit passenden
  Nachkommen, Vorfahren mit `pathOnly:true`; `infraView(root)` nimmt bei `root.dataset.infraTypes` diese Ansicht
  (zwischengespeichert in `root.__infraTypeView`, in `loadInfraPicker` zurückgesetzt); `renderInfraNodes`
  zeichnet `pathOnly` als `<span class="infra-picker-path">` mit Symbol und Name, ohne `onclick`, ohne
  `data-infra-hit`. Leere Ansicht: Text aus `root.dataset.emptyTree` (sonst wie bisher).
- CSS (`pdh.css`): `[data-infra-types] .infra-picker-mode{display:none}`,
  `.infra-picker-path{color:var(--muted)}` (nur Variablen; Zähler in `color_literals.txt` darf nicht steigen).

Tests (`internal/web/work_filter_anlage_test.go` bzw. neu `infra_picker_types_test.go`):
- `TestInfraPickerDefaultUnchanged` bleibt grün (unverändert).
- `TestInfraPickerLazyParam`: mit `"Lazy" true` steht `data-infra-lazy`, ohne nicht.
- `TestInfraPickerTypesParam`: mit `"Types" (infraGroupTypes "fleet")` steht `data-infra-types="trailer vehicle"`.
- `TestInfraGroupTypesFleet`: `infraGroupTypes("fleet") == "trailer vehicle"`, unbekannt → "".
- `TestInfraPickerTypeViewScript` (Node wie `TestStocktakeScriptBehaviour`): Baum Werk › Halle › Stapler
  (vehicle) + Presse (plant) → Ansicht enthält Werk und Halle als `pathOnly`, Stapler wählbar, Presse fehlt;
  `infraPickerFirstHit` liefert den Stapler; Suche „presse“ → leer.
- `TestInfraPickerCompactScript` bleibt grün.

## Aufgabe 7 – Vorlage des Fensters und Gestaltung

Dateien `web/templates/widgets/frame_new.gohtml` (`frame-time-manual`), `web/static/ui/frame.css`.

Aufbau (ein `<form method="dialog" data-time-manual>`, **kein** inneres `<dialog>`, `data-edit-keep` bleibt):
Kopf mit `<h2>` und Schließen-X; `section` Tag (`.ft-days`, Knöpfe ‹ › und sieben Tage, gerendert vom Skript),
`section` Einträge (`.ft-track`, `.ft-axis`, `.ft-rows`, `.ft-free`), `section` Zeit (`.ft-times` mit zwei
`.ft-tf`, Eingaben `#ftm-from`, `#ftm-to`, Knöpfe `data-ftm-step`, `.ft-dur`, Hinweis, Schnellwahl
`data-ftm-quick`, Warnung `role="alert"`), versteckte Felder `name="started_at"`, `name="ended_at"`,
`name="target_kind"`, `name="ref_type"`, `name="ref_id"`, `name="it_asset_id"`, `name="ref_title"`;
`section` Woran (Radiogruppe `.ft-seg` mit fünf Knöpfen `data-ftm-kind="ref|plant|fleet|it|other"`, Symbole:
Vorgang `ti-stack-2` (kein Art-Symbol aus `recordKindDefs`), Anlage `ti-building-factory-2`, Fuhrpark `ti-forklift`,
IT `ti-device-desktop`, Sonstiges `ti-dots`; Vorgang/IT: Suchfeld + Liste `.ft-list`; Anlage:
`{{template "infra-tree-picker" (dict "TargetID" "ftm-plant-id" "SelectedLabelID" "ftm-plant-label" "Label" (t "Anlage") "Name" "ftm_plant" "Required" true "PathLabel" true "Lazy" true)}}`;
Fuhrpark: dasselbe mit `ftm-fleet-*`, `"Types" (infraGroupTypes "fleet")`, `EmptyLabel (t "Kein Fahrzeug gewählt")`),
Notiz `name="description"` maxlength 200; Meldezeile `aria-live="polite"`; Fußleiste `.frame-dialog-bar` mit
Rückgängig (verborgen), Abbrechen, Buchen.
Prüfen, dass `dict` die Parameter `Lazy`/`Types` durchreicht; Symbole nicht aus `recordKindDefs`
(`TestNoFixedKindSymbolsInSources`).

CSS (`frame.css`, nur Tokens, 0 feste Farben): `.ft-time{width:min(640px, calc((100vw - 2*var(--sp-3)) / var(--ui-scale,1)))}`;
`.ft-days` Raster `auto repeat(7,minmax(0,1fr)) auto`, gewählter Tag `background:var(--accent)` mit
`color:var(--bg2)`; Zeitstrahl `.ft-track` (`--bg3`, `--border`, `--r-s`), Blöcke `.ft-blk`
(`--fill-hover`), `.ft-blk.is-bad`/`.ft-row.is-bad`/`.ft-warn` (`--err`, `--err-soft`), freie Flächen und Chips
`.ft-free-btn`/`.ft-chip.is-free` (gestrichelt `--ok`, `--ok-soft`), Auswahl `.ft-sel` (Rahmen `--accent`,
`color-mix` mit `--accent` wie vorhanden), große Felder `.ft-tb` (`--fs-xl`, `font-variant-numeric:tabular-nums`),
Segment `.ft-seg` (`--bg3`, gewählt `--bg2` + `--shadow-card`); `html[data-style="fiori"] .ft-time` Ecken `--r-s`,
Fluent `--r-m`; `@media (max-width:480px)`: Tagesleiste ohne ‹ ›, `.ft-tb` kleiner; `prefers-reduced-motion`.

Tests (`internal/web/frame_time_test.go`):
- `TestTimeManualFormFields` bleibt grün (Namen `started_at`, `ended_at`, `description`; `data-edit-keep`).
- `TestTimeNotForSystemUser` bleibt grün.
- Neu `TestTimeManualDialogParts`: gerendertes Fenster enthält `data-ftm-kind="ref"`, `"plant"`, `"fleet"`,
  `"it"`, `"other"`, `id="ftm-plant-id"`, `id="ftm-fleet-id"`, `data-infra-lazy`, `data-infra-types="trailer vehicle"`,
  `name="ref_title"` und genau ein `</dialog>`.
- Neu `TestTimeManualNoAutoLoad`: im Fenster kein `[data-infra-picker]` ohne `data-infra-lazy`.
- `TestColorLiteralsRatchet`, `TestUIFilesNoTemplateSyntax`, `TestNoFixedKindSymbolsInSources` grün.

## Aufgabe 8 – Skript `pdh-time-manual.js`

Neu `web/static/ui/pdh-time-manual.js`, eingebunden in `web/templates/frame.gohtml` mit
`<script src="{{uiURL "pdh-time-manual.js"}}"></script>` (`TestBaseScriptsExternal`). In
`web/static/ui/pdh-frame.js`: `ACTIONS['time-manual']` ruft `window.pdhTimeManual.open()`; der alte
Submit-Handler für `[data-time-manual]` entfällt (die Aktion `time-manual` bleibt im Skript, `ribbonActions`-Test).

Öffentlich: `window.pdhTimeManual = { open: function () {}, parseTime: parseTime, gaps: …, overlaps: overlaps }`.
Innen:
- `parseTime(s)` → Minuten oder `null` („730“→450, „7“→420, „1615“→975, „7:5“→425, „2460“→null).
- `fmt(min)`, `durText(min)` („1 h 30 min“, Texte über `T`).
- `loadDay(iso)` → `fetch('/time/day?d='+iso, {pdhQuiet:true})`; Fehler → Meldezeile + `setGlobalStatus`.
- `overlaps(busy, from, to)` mit halboffenen Strecken, `null` = offen.
- Woche aus dem Datum (Montag zuerst), Bezeichnungen über `Intl.DateTimeFormat(PDH_LOCALE,{weekday:'short'})`,
  „Heute“/„Gestern“ über `T`; Zukunftstage `disabled`.
- Von/Bis: Fokus markiert, Pfeile ±15, Enter übernimmt, Blur parst; −/+; Schnellwahl; „bis jetzt“ nur heute.
- Grobauswahl: Vorgang → `/time/refs?q=` (Entprellung 250 ms, ohne q beim Wechsel), IT → `/time/it-assets?q=`
  (403 → `T('Für IT-Geräte fehlt dir das Recht.')`), Anlage/Fuhrpark → Picker laden: erster Aufruf
  `loadInfraPicker(root)`, danach `other.__infraTree = root.__infraTree; infraPickerReset(other)`.
  Auswahl aus dem Picker über `change` am versteckten Feld.
- Buchen gesperrt bei Überschneidung, Bis ≤ Von oder fehlender Auswahl (`aria-disabled`, `title` = Grund);
  Absenden baut die Felder je Zielart (Entwurf 5.4), setzt `started_at`/`ended_at` als `JJJJ-MM-TTTHH:MM`,
  `POST /time/manual-web` über `window.pdhFrame` `formPost` (Statusleiste bei Fehler) **ohne** Neuladen;
  Erfolg → Meldung „Gebucht: …“, `X-PDH-Time-Id` merken, `loadDay` neu, nächste Lücke, Notiz leeren,
  Rückgängig zeigen. Ablehnung → Satz des Servers in der Meldezeile, `loadDay` neu.
- Rückgängig → `fetch('/time/'+id+'/delete-web',{method:'DELETE'})`, dann `loadDay`.
- Schließen (X, Abbrechen, Esc-`close`-Ereignis): nach mindestens einer Buchung `pdhRememberNote` + `location.reload()`.
- `pdh-frame.js` exportiert dazu `formPost` in `window.pdhFrame` (bisher nur `timePost`); `formPost` liefert
  die Antwort (für die Kopfzeile).

Texte (`pdh-boot` `"t"` in `web/templates/widgets/frame_shared.gohtml`, Form `"Text" (t "Text")`): „Heute“,
„Gestern“, „Vorige Woche“, „Nächste Woche“, „frei“, „Frei – antippen zum Übernehmen“, „Kein freier Zeitraum mehr
an diesem Tag.“, „Keine Einträge an diesem Tag.“, „Überschneidung“, „Überschneidet sich mit %s. Bitte Zeit
anpassen oder einen freien Zeitraum wählen.“, „Bis liegt vor Von“, „bis jetzt“, „läuft“, „Terminal“,
„Vorgang suchen (Nummer, Titel)“, „IT-Gerät suchen“, „Meine offenen Vorgänge“, „Kein Treffer – oben anders
suchen oder „Sonstiges“ wählen.“, „Für IT-Geräte fehlt dir das Recht.“, „Bitte einen Eintrag aus der Liste
wählen.“, „Bitte beschreiben, woran gearbeitet wurde.“, „Notiz (optional)“, „Beschreibung (Pflicht)“,
„Gebucht: %s“, „Buchung zurückgenommen.“, „%d h“, „%d min“. Vorhandene wiederverwenden („Abbrechen“,
„Rückgängig“, „Lädt …“, „Gebucht.“).

Tests:
- `TestTimeManualScriptBehaviour` (Node, wie `TestBookScriptBehaviour`): `parseTime` für die Fälle oben;
  `overlaps([[420,570],[785,null]], 560, 600) === true`, `(570,600) === false`, `(800,810) === true`;
  `durText(90) === '1 h 30 min'`.
- `TestTimeManualBootTexts`: jeder `T('…')`/`pdhT("…")`-Text aus `pdh-time-manual.js` steht als
  `"<k>" (t "<k>")` im `pdh-boot` (Muster `settings_script_test.go:55`).
- `TestTimeManualScriptNoReloadOnBook`: im Buchen-Zweig kein `location.reload` (nur im Schließen-Zweig);
  `TestTimeManualScriptEndpoints`: Skript nennt `/time/day?d=`, `/time/refs?q=`, `/time/it-assets?q=`,
  `/time/manual-web`, `X-PDH-Time-Id`.
- `TestUIFilesNoTemplateSyntax`, `TestBaseScriptsExternal`, `TestFrameHasWizards` grün.

## Aufgabe 9 – Übersetzungen

`web/i18n/en.json`, `ro.json`, `tr.json`, `mk.json`: alle neuen `{{t}}`-Texte der Vorlage, alle
Skripttexte aus Aufgabe 8, die Server-Sätze „Vorgang nicht gefunden.“, „Nicht für das Terminal.“,
„Kein Fahrzeug oder Anhänger angelegt.“, „Kein Fahrzeug gewählt“, Art-Namen („Anlage“, „Fuhrpark“, „IT“,
„Sonstiges“, „Aufgabe“ – vorhandene wiederverwenden, keine doppelten Schlüssel). Platzhalter gleich viele.
Test: `TestI18nCatalogsComplete` grün; `TestTimeManualBootTexts` prüft zusätzlich, dass jeder Skripttext in allen
vier Katalogen steht (die `(t "…")`-Einträge erfasst der Sammler nicht).

## Aufgabe 10 – Handbuch und Skizze

`web/templates/help.gohtml`, Kapitel `id="time"` (Z. 2125–2202):
- Absatz „Keine Überschneidungen“ (Z. 2132): Das Fenster zeigt deine Einträge des Tages und die freien Zeiten.
- Neue `.hb-howto` „So trägst du Zeit im Fenster nach“ mit `.hb-steps`: Band Start → „Manuell erfassen“; Tag in
  der Wochenleiste wählen; freie Zeit antippen oder Von/Bis eintippen („730“ = 07:30, ±15 min, Schnellwahl);
  rote Markierung = Überschneidung, Buchen ist dann gesperrt; Grobauswahl Vorgang/Anlage/Fuhrpark/IT/Sonstiges,
  dann wählen; Notiz (bei Sonstiges Pflicht); Buchen – der Eintrag erscheint sofort, „Rückgängig“ nimmt ihn
  zurück.
- Hinweis: Vorgänge erscheinen nur, wenn du sie sehen darfst; Fuhrpark zeigt nur Fahrzeuge und Anhänger;
  über Mitternacht und mit Tätigkeit auf der Seite „Zeitbuchungen“.
- Satz Z. 2168 und Start-Kapitel Z. 104 anpassen („Manuell erfassen zeigt deinen Tag und trägt Zeit nach“).
- Abschnitt „Sicherheit“: Zeit auf einen Vorgang buchen nur noch, wenn man ihn sehen darf (auch „Zeit starten“
  ohne Vorgangsseite).

`web/templates/widgets/help_figures.gohtml`: neue Skizze `{{define "hb-fig-zeitmanuell"}}` (SVG wie
`hb-fig-style`: Wochenleiste, Zeitstrahl mit grauem Block, grüner gestrichelter Lücke, roter Überschneidung,
zwei große Uhrzeitfelder, Segmentknopf), im Kapitel `time` eingebunden.
Tests: `TestHelpCoversAllPages`, `TestHelpChaptersMatch` grün (kein neues Kapitel); neu
`TestHelpTimeManualFigure` (Kapitel `time` bindet `hb-fig-zeitmanuell` ein, Text nennt „Fuhrpark“ und
„Rückgängig“).

## Aufgabe 11 – Version und Änderungsprotokoll

`VERSION` → `0.82.142`; `CHANGELOG.md` oben:

```
## [0.82.142] – 2026-12-09

### Neu
- „Manuell erfassen“ zeigt deine Einträge des gewählten Tages als Zeitstrahl und schlägt freie Zeiträume zum Antippen vor.
- Von und Bis lassen sich groß eintippen („730“ wird 07:30), mit −/+ um 15 Minuten verschieben oder per Schnellwahl setzen.
- Bei „Woran gearbeitet?“ wählst du Vorgang, Anlage, Fuhrpark, IT oder Sonstiges und suchst den Eintrag direkt im Fenster.
- Nach dem Buchen bleibt das Fenster offen, der Eintrag erscheint sofort und lässt sich mit „Rückgängig“ zurücknehmen.

### Geändert
- Überschneidet sich die gewählte Zeit mit einer eigenen Buchung, ist „Buchen“ gesperrt und die Buchung rot markiert.

### Sicherheit
- Zeit auf einen Vorgang buchen geht nur noch, wenn du den Vorgang sehen darfst (auch bei „Zeit starten“ ohne Vorgangsseite).
```

Test: `TestChangelogMatchesVersion` grün.

## Aufgabe 12 – Schlussprüfung

1. `go vet ./...`, `go vet -tags integration ./internal/web`, `go test ./...` (Git Bash), Integrationstests
   gegen `pdh_test_zeit142`.
2. `PDH_COLOR_BASELINE_UPDATE=1 go test ./internal/web -run TestColorLiteralsRatchet` nur, wenn ein Zähler
   gesunken ist.
3. Browser (lokal gerendert oder Testverbund nach Freigabe): Fenster in Fiori/Fluent × hell/dunkel bei 320,
   390, 768, 1024, 1366 px und 130/160 %; Tag wechseln, freie Lücke antippen, Überschneidung erzwingen (Buchen
   gesperrt), je Zielart einmal buchen und zurücknehmen, Anlage- und Fuhrpark-Picker (Suche, Enter wählt ersten
   Treffer, Esc schließt das Fenster), IT ohne Recht, Spiegel-Ablehnung in Meldezeile und Statusleiste; kein
   Überlauf, keine Konsolenfehler; Seiten ohne Öffnen des Fensters laden den Baum **nicht** zusätzlich
   (Netzwerkliste). Assistenten Neu anlegen und Fertigstellen öffnen weiter (`TestFrameHasWizards`).
4. Schlussprüfung Claude + Codex, Befunde beheben, AGENTS.md-Liste der offenen Punkte nachziehen, lokal
   committen. Kein Push, kein Merge ohne Freigabe.
