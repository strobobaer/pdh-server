# Bauplan: Zeiten an Anlage, Fuhrpark, IT und Vorgang (0.82.143)

Entwurf: `docs/superpowers/specs/2026-12-09-zeit-auswertung-design.md`.
Arbeitsordner `D:/pdh-zeitwerte`, Branch `feature/zeit-auswertung`, Basis
0.82.142. Keine Migration, kein neues Recht. Tests: `go vet ./...`,
`go test ./internal/web` in Git Bash mit Labor-Datenbank; Integrationstests mit
`-tags integration`.

Neue Dateien: `internal/web/time_target.go` (Logik, Handler),
`internal/web/time_target_test.go`, `internal/web/time_target_integration_test.go`,
`web/templates/widgets/time_target.gohtml`.

## Aufgabe 1 – Ziele und Bedingungen (`time_target.go`)

```go
// timeTarget: wessen Zeit ausgewertet wird.
type timeTarget struct {
    Kind    string // "infra" | "it" | "fault" | "ticket" | "task" | "maintenance"
    ID      string
    Subtree bool   // nur bei "infra": Unteranlagen einbeziehen
}
var timeTargetKinds = map[string]struct{ RefType, ViewPerm string }{ ... } // Vorgangsarten
func parseTimeTarget(kind, id string, q url.Values) (timeTarget, bool)

// timeTargetConds: Bedingungen auf Alias "te" (ohne Personensicht); args läuft weiter.
func (h *Handler) timeTargetConds(ctx context.Context, r *http.Request, t timeTarget, args *[]any) ([]string, error)
// timeRecScopeSets: je Art aus timeRefInfra die Auswahl „Buchungen ohne eigene Anlage, deren Vorgang in $n liegt“
func timeRecScopeSets(p int) []string
// timeVisibleScope: Anlagen des Teilbaums, die die Person sieht (Abteilung + Bau-Sperre, wie vis in infraRecordsCTE)
func (h *Handler) timeVisibleScope(ctx context.Context, r *http.Request, root string, subtree bool) ([]string, error)
```

- `infraRecordsCTE` bekommt einen herausgezogenen Teil (`infraVisSetCTE(s)`),
  den auch `timeVisibleScope` nutzt; Verhalten von `infraRecordsCTE` bleibt
  gleich (bestehende Tests `infra_records_test.go` laufen unverändert).
- `timeTargetConds`: `infra` → `(te.infrastructure_id = ANY($n::uuid[]) OR te.id IN (<UNION über timeRecScopeSets>))`
  und `COALESCE(te.target_kind,'') <> 'other'`; `it` → `te.it_asset_id = $n AND te.target_kind = 'it_asset'`;
  Vorgangsart → `te.ref_type = '<art>' AND te.ref_id = $n`.
- Zeitzone und Zeitraum: `localDate`; „Alles“ = keine Grenze; kein
  `date_trunc` auf UTC (`TestNoUTCDayTruncate`).

Tests (`time_target_test.go`, ohne Datenbank):
- `TestTimeTargetParse`: unbekannte Art → `ok=false`; Nicht-UUID → `ok=false`;
  `children=0` → `Subtree=false`; Vorgabe `Subtree=true` nur für `infra`.
- `TestTimeRecScopeSetsCoverRefInfra`: Anzahl und Arten der Mengen = die Arten
  in `timeRefInfra` mit `table != ""` oder `self`; jede enthält `$n`.
- `TestTimeTargetCondsExcludeOther`: SQL für `infra` enthält `<> 'other'`.

## Aufgabe 2 – Summe, Aufschlüsselung, Einzelzeilen

```go
type timeTargetSums struct {
    Min, Count, People       int       // beendet + bestätigt
    First, Last              *time.Time
    Running, Pending         int
    ByMonth                  []timeMonthSum  // Monat (Ortszeit), Minuten
    ByTarget                 []timeKindSum   // nur "infra": Anlage | Vorgänge | IT-Geräte
}
func (h *Handler) loadTimeTargetSums(ctx context.Context, f timeFilter, t timeTarget, conds []string, args []any) (timeTargetSums, error)
func (h *Handler) loadTimeTargetPeople(ctx context.Context, f timeFilter, t timeTarget) ([]TimePersonSum, restMin int, err error) // nur mit f.others()
func (h *Handler) loadTimeTargetRows(ctx context.Context, f timeFilter, t timeTarget, after timeAfter, limit int) ([]timeListRow, error)
```

- Summe: nur `timeTargetConds` und Zeitraum, **keine** Personensicht.
- Einzelzeilen und Personen: zusätzlich `f.conds("te", &args, true)` aus
  `time_list.go` (`timeScope` füllt `f` wie in `/time`), dazu `timeListSelect`
  und `editExpr` = false (Reiter ändert nicht).
- Rest „weitere Personen“ = `Summe.Min − Σ sichtbare Personen`.
- Seitenmarke `(started_at, id)`, 100 je Schritt, `Limit+1`.
- „nach Ziel“: `CASE WHEN te.target_kind = 'it_asset' THEN 'it'
  WHEN te.target_kind = 'plant' THEN 'plant' ELSE 'rec' END`.

Tests (Integration, `time_target_integration_test.go`, Muster
`time_list_sight_integration_test.go`):
- `TestTimeTargetSumsRecordWithoutOwnInfra`: Störung an Anlage A, Buchung
  ohne `infrastructure_id` 30 min → Summe Anlage A = 30; `/time?anlage=A`
  zeigt die Zeile ebenfalls (Aufgabe 6).
- `TestTimeTargetSumsITNotDoubled`: IT-Gerät G an Anlage A, 20 min →
  Summe A = 20 + …, `ByTarget` „IT-Geräte“ = 20, Summe der Teilzeilen = Summe;
  Summe an G = 20.
- `TestTimeTargetOtherNotCounted`: Buchung `target_kind='other'` mit
  Kostenstelle A zählt nicht in Summe A.
- `TestTimeTargetSubtree`: Unteranlage B von A, 60 min; `Subtree=true` → A = 60,
  `false` → 0.
- `TestTimeTargetRunningPendingNotInSum`: laufende und `pending` Buchung →
  `Min` unverändert, `Running=1`, `Pending=1`.
- `TestTimeTargetSumEqualsRowsPlusRest`: A (view_all in Abteilung X) sieht
  Zeilen von X; Summe der Zeilen + Rest = Gesamtsumme.

## Aufgabe 3 – Rechte und Handler

Routen in `handler.go` (neben `/infrastructure/{id}/records`):

```go
r.Get("/time/ziel/{kind}/{id}", h.TimeTargetWeb)        // Fragment (htmx), ?after= lädt weiter
r.Get("/time/ziel/{kind}/{id}/csv", h.TimeTargetCSV)    // höchstens 50 000 Zeilen
```

`TimeTargetWeb`/`TimeTargetCSV`:
1. `parseTimeTarget`; unbekannt → 404.
2. Sichtprüfung des Datensatzes: `infra` →
   `h.canViewInfra(r) && h.hasPermRec(r, "infrastructure.view", "infrastructure", id)`;
   `it` → `h.canViewITRec(r, id)`; Vorgangsart → Ansichtsrecht und dieselbe
   Sicht wie die Detailseite (Funktion aus `work_brief.go` wiederverwenden;
   Name im Bau nachsehen, keine neue Kopie). Sonst 403 (Text wie
   `infraForbidden`).
3. `timeScope(r, &f)`; Fehler → 500 mit `plainErr`, Protokoll `componentLog("zeit")`.
4. Rendern über `h.renderFragment(w, "time-target-results", data)`; Seitenmarke-
   Antwort `time-target-more`.

Route in die Registerliste (`pageTemplateDefs`/`pageTemplateOf`):
Fragmente wie `/infrastructure/{id}/records` prüfen (Bau-Schritt: wenn
`TestEveryPageExactlyOneTemplate` die Route verlangt, Vorlage „Detail“ eintragen,
`TestDetailPrintRoutesRegistered` beachten).

Tests (Integration):
- `TestTimeTargetForbiddenWithoutView`: Benutzer ohne `infrastructure.view` →
  403; IT ohne `canViewITRec` → 403; Vorgang ohne Sicht → 403.
- `TestTimeTargetPrivacyNoOthers`: Benutzer P ohne `view_all` an Anlage A,
  eigene Buchung 1 h, Fremde (Q) 2 h → Summe „3:00“; Zeilen nur die eigene; HTML
  enthält weder Namen von Q noch einen Personenblock noch „weitere Personen“.
- `TestTimeTargetViewAllDepartment`: `view_all` nur in Abteilung X; Fremd-
  buchung an Anlage in Abteilung Y fehlt unter den Zeilen, zählt in der Summe;
  „weitere Personen (nicht einsehbar)“ = Restsumme.
- `TestTimeTargetSuperiorSeesSubordinates`: Vorgesetzter sieht Buchung des
  Unterstellten, nicht die eines Dritten.
- `TestTimeTargetAdminSeesAll`: `timetracking.admin` sieht alle Zeilen
  (schließt `view_all` ein).
- `TestTimeTargetConstructionLock`: Unteranlage im Bau, Nutzer kein
  Projektmitglied → weder Summe noch Zeile noch Hinweis darauf; Mitglied sieht sie.
- `TestTimeTargetDBErrorFailsClosed`: scheiternde Sicht → 500, nie eine leere Summe.
- `TestTimeTargetCSVOnlyVisible`: CSV enthält genau die Zeilen des Reiters, bei
  mehr als 50 000 Zeilen Fehlermeldung statt Abschneiden.

## Aufgabe 4 – Vorlage und Stil

- `web/templates/widgets/time_target.gohtml`: `time-target-results`
  (Kopfzeile, Filter, Monate, „nach Ziel“, Personen, Tabelle) und
  `time-target-more` (Zeilen + Knopf). Hilfsfunktionen: `durationText` (vorhanden).
- Einbau:
  - `infra_detail.gohtml`: `rec-tab` `data-tab="timebook"` „Zeitbuchungen“ nach
    „Vorgänge“, Pane mit `hx-get="/time/ziel/infra/{{.Node.ID}}" hx-trigger="load, change, submit"`.
  - `maintenance_detail.gohtml`: neuer Reiter „Zeit“ mit Pane (`data-tab="time"`).
  - `fault_detail.gohtml`, `ticket_detail.gohtml`, `task_detail.gohtml`: unter
    „Zeit erfassen“ die Liste `{{range .TimeEntries}}` durch das Fragment
    ersetzen; Zähler im Reiter = Anzahl aus `loadTimeTargetSums` (neues Feld
    `TimeCount`, nicht mehr `len .TimeEntries`). Die Zeile „läuft seit …“ bleibt.
  - `it_detail.gohtml`: Karte „Gebuchte Zeit“ in der Seitenspalte, lädt nach.
- CSS in `web/static/ui/pdh.css` (Klassen `tt-head`, `tt-sum`, `tt-bars`,
  `tt-table`, `tt-card`), nur Tokens; Mobil (`@container`/Medienabfrage der
  vorhandenen Listen) Tabelle → Karten.

Tests:
- `TestTimeTargetFragmentRenders`: Vorlage rendert mit Beispieldaten in
  Deutsch und Englisch (`TestBaseRendersInLanguage`-Muster).
- `TestTimeTargetNoColorLiterals`: `go test ./internal/web -run TestColorLiteralsRatchet`
  grün ohne Baseline-Erhöhung; `TestUIFilesNoTemplateSyntax` grün.
- `TestTimeTabCountsFollowsSums`: Zähler im Reiter = `Count + Running + Pending`
  oder Summenzahl; im Test festlegen (Festlegung: nur beendete und bestätigte
  Buchungen).

## Aufgabe 5 – Wartungsauftrag und Vorgangsseiten anpassen

- Handler der Detailseiten (`handler.go:3361`, `:3539`, `tasks_handler.go:143`)
  laden die Liste `TimeEntries` nicht mehr aus `ListByRef`; `RunningTime` bleibt.
  Stellen mit Tests `detail_edit_test.go` anpassen (Feld bleibt als leere Liste,
  falls andere Vorlagen es noch lesen; Suche mit `Grep TimeEntries`).
- Wartungsauftrag: Reiter laut `maintenance_detail.gohtml:23-26`; Tab-Liste und
  Kurzansicht unverändert sonst.
- `TestClassicWorkContentUnchanged`-Goldens (`testdata/classic_work_*.golden`)
  bewusst neu schreiben, Diff im Commit begründen: nur neuer Reiter und
  Fragment-Platzhalter.

## Aufgabe 6 – `/time` angleichen (`time_list.go`)

- `timeFilter.conds`: Anlagenfilter für `entries == true` = Teilbaum-Menge
  (`infraIDs`) per `timeTargetConds`-Logik, also auch Vorgangsbuchungen ohne
  eigene Anlage; für `entries == false` (Arbeitszeiten) unverändert.
- Neue Filter `it=<uuid>` (→ `te.it_asset_id`), `vorgang=<art>:<uuid>`,
  `typgruppe=fleet` (Anlagen mit Typ der Gruppe `fleet`; Typenliste aus
  `infra_type_groups.go`, falls kein Helfer existiert: `infraTypesOfGroup(group string) []string`
  dort ergänzen und testen).
- Link „In Zeitbuchungen öffnen“ im Fragment baut `listURL("/time", …)`.

Tests:
- `TestTimeListInfraFilterIncludesRecordTimes` (siehe Aufgabe 2).
- `TestTimeListFilterIT`, `TestTimeListFilterRecord`,
  `TestTimeListFilterFleetGroup`: je nur die erwarteten Buchungen.
- Bestehende Tests `time_list_sight_integration_test.go` bleiben grün
  (`TestTimeRefInfraCoversAllKinds`).

## Aufgabe 7 – Handbuch, Protokoll, Übersetzungen, Version

- `VERSION`: `0.82.143`.
- `CHANGELOG.md` oben:

```
## [0.82.143] – 2026-12-09

### Neu
- Anlagen, Fahrzeuge, IT-Geräte, Störungen, Tickets, Aufgaben und Wartungsaufträge zeigen die gebuchte Zeit als Summe, nach Monat und als Einzelbuchungen.
- Die Zeit eines Fahrzeugs oder einer Anlage lässt sich samt Unteranlagen auswerten und als CSV herunterladen.

### Geändert
- Die Zeitbuchungen finden jetzt auch Zeiten, die an einem Vorgang der Anlage gebucht wurden.
- Zeitbuchungen lassen sich nach IT-Gerät, Vorgang und Fahrzeuggruppe filtern.

### Sicherheit
- Einzelbuchungen anderer Personen sehen nur noch Personen mit dem Recht „Zeiten aller sehen“, Vorgesetzte für ihre Unterstellten und Administratoren; die Summe sieht jeder, der den Datensatz sehen darf.
```

- `web/templates/help.gohtml`: Kapitel Zeiterfassung (Abschnitt „Zeit an
  Anlage, Fahrzeug, IT-Gerät oder Vorgang ansehen“ mit `.hb-howto`/`.hb-steps`,
  Satz zu Sichtbarkeit und zu „Sonstiges zählt nicht“), Kapitel Anlagen
  (Reiter „Zeitbuchungen“), Kapitel Administration (Wirkung von
  `timetracking.view_all`). `TestHelpChaptersMatch` und `TestHelpCoversAllPages`
  bleiben grün.
- Übersetzungen: alle neuen `{{t "…"}}`-Texte in `web/i18n/en.json`, `ro.json`,
  `tr.json`, `mk.json` (`TestI18nCatalogsComplete`). Texte: „Zeitbuchungen“,
  „Summe gesamt“, „laufend“, „unbestätigt (nicht in der Summe)“, „Dieser
  Monat“, „Dieses Jahr“, „Alles“, „Unteranlagen einbeziehen“ (vorhanden),
  „Arbeit an der Anlage“, „Vorgänge der Anlage“, „IT-Geräte an der Anlage“,
  „weitere Personen (nicht einsehbar)“, „Du siehst nur deine eigenen
  Buchungen; die Summe zählt alle.“, „In Zeitbuchungen öffnen“, „Noch keine Zeit
  gebucht.“, „Die Zeiten konnten nicht geladen werden.“, „Gebuchte Zeit“.
- Farbwächter: `go test ./internal/web -run 'TestColorLiteralsRatchet|TestUIFilesNoTemplateSyntax|TestBaseInlineBudget'`.

## Aufgabe 8 – Prüfung

```
go vet ./... && go vet -tags integration ./internal/web
go test ./internal/web -run 'TimeTarget|TimeList|TestHelp|TestI18n|TestChangelog|TestColorLiterals|TestUIFiles|TestClassic|TestEveryPageExactlyOneTemplate|TestTimeRefInfra' 
go test -tags integration ./internal/web -run 'TimeTarget|TimeList|TimeRefInfra'
go test ./...
```

Vor dem Merge laut AGENTS.md: `git fetch origin main`, Migrationsnummern
(keine neue), `VERSION` über `main` (sonst nächste Korrekturversion),
Dopplungen (`grep -r "time/ziel\|timeTarget"`).

Browser (Testverbund, Prüfkonto `abnahme-abgleich`): Anlage mit Unteranlage und
Fahrzeug, IT-Gerät, Störung/Ticket/Aufgabe/Wartung mit Buchungen; Rolle ohne
`view_all` (nur Summe) und mit; neuer und klassischer Rahmen; Fiori/Fluent,
hell/dunkel; 320, 390, 768, 1024, 1366 px, 130/160 %: kein waagrechter
Überlauf, keine Konsolenfehler, Menüband zeigt die Reiter-Taste „Zeitbuchungen“.
Testdaten danach entfernen, Prüfkonto wieder sperren.

## Reihenfolge und Zeit

1 → 2 → 3 (Logik und Rechte zuerst, Tests grün) → 4 → 5 → 6 → 7 → 8.
Aufgabe 6 kann nach 2 parallel laufen. Codex-Prüfung vor dem Merge
(Diff in den Auftrag legen).

## Bekannte Grenzen (Vorab)

- `GET /api/v1/time/ref/…` bleibt offen (Entwurf Abschnitt 10).
- Summe bei einer Person = deren Einzelzeit (gewollt, Option A).
- Teilbaum mit vielen tausend Anlagen: Abfrage über `idx_time_infra`; falls
  über 300 ms, Summe in einer Tabelle vorberechnen (nicht jetzt).
