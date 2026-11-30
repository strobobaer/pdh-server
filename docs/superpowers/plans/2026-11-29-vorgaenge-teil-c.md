# Vorgänge als Liste und Detail (0.90.0 Paket C) – Bauplan

Entwurf: `docs/superpowers/specs/2026-11-25-einheitliche-oberflaeche-design.md`,
Abschnitt 5.3 (gleiche Bausteine) und 13.3/13.4. Paket A (Zuordnen, 0.82.75) und
Paket B (Raster, 0.82.76) sind fertig; C ist das letzte Paket der Reihe.

**Ziel:** Alle Vorgangslisten (Störungen, Tickets, Aufgaben, Wartung, Rüstzeiten)
bekommen den gemeinsamen Baustein aus 5.3: **Anlagenbaum links, der immer mit
Unteranlagen filtert**, **Gruppieren nach Infrastruktur** in der Reihenfolge des
Baums, und am breiten Bildschirm das **Detail rechts** neben der Liste.

**Nicht in diesem Paket:** neue Rechte, neue Endpunkte für das Anlegen, Änderungen
an den Detailseiten selbst (die `record-*`-Bausteine bleiben, wie sie sind),
Ersatzteile/IT-Assets/Benutzer (die folgen demselben Baustein später).

## 1. Was heute gilt

- `WorkBoardPage` → `buildWorkArea` (`internal/web/work_board.go`) füllt
  `workArea{Items []workCard, Chips, Q/Prio/Infra/Project}`; die Liste ist eine
  Tabelle (`wa-items` in `web/templates/widgets/work_board.gohtml`).
- Der Filter „Anlage“ ist ein Auswahlfeld (`name="infra"`), und `passes()` prüft
  **exakt**: `a.Infra == "" || c.InfraID == a.Infra` – eine Halle zeigt keine
  Vorgänge ihrer Maschinen.
- Es gibt keinen Baum in der Liste und keine Gruppierung; das Detail öffnet sich
  immer als eigene Seite (`{{$k.Detail}}{{.ID}}`).
- Der Infrastrukturbaum liegt fertig vor: `infraTreeViews(ctx)`
  (`internal/web/infra_web.go`) mit `InfraNodeView{ID, ParentID, Name, Path,
  Type, TypeLabel, TypeIcon}`.

## 2. C1 – Anlagenbaum links, Filter mit Unteranlagen

- `internal/web/asset_tree_filter.go`:
  - `infraSubtreeIDs(nodes []InfraNodeView, root string) map[string]bool` – die
    gewählte Anlage **und alle Unteranlagen** (Kinder, Enkel …). Leerer `root`
    ergibt `nil` (= kein Filter). Der Baum wird einmal je Anfrage aufgebaut
    (Eltern → Kinder), Tiefensuche mit Besuchs-Schutz gegen Zyklen.
  - `infraTreeRows(nodes []InfraNodeView, counts map[string]int, selected string)` –
    flache Liste `[]infraTreeRow{ID, Name, Path, TypeIcon, Depth, Count, Open,
    Active}` in Baum-Reihenfolge für die Anzeige; `Count` ist die Zahl der
    Vorgänge **an dieser Anlage** (ohne Unteranlagen), `Open` heißt: hat
    Unteranlagen oder Vorgänge, `Active` ist die gewählte Anlage.
  - `infraCounts(items []workCard) map[string]int` – Vorgänge je Anlage.
- `workArea` bekommt `InfraTree []infraTreeRow` und `InfraSet map[string]bool`.
- `passes(c)` prüft künftig `a.InfraSet == nil || a.InfraSet[c.InfraID]` – damit
  filtert jede Auswahl **immer mit Unteranlagen** (Vorgabe aus 5.3). Die
  Auswahlliste `name="infra"` bleibt zusätzlich bestehen (schneller Zugriff,
  alte Links `?infra=` funktionieren weiter).
- Oberfläche: auf dem Reiter „Vorgänge“ links eine schmale Spalte mit dem Baum
  (nur Anlagen, an denen Vorgänge hängen, plus deren Vorfahren; jede Zeile mit
  Anzahl, Einrückung je Tiefe, „Alle Anlagen“ ganz oben). Bis 900 px Breite
  entfällt der Baum, die Auswahlliste bleibt.
- Kein Datenbankzugriff in den neuen Funktionen → Tests ohne DB.

## 3. C2 – Gruppieren nach Infrastruktur

- `internal/web/work_grouping.go`:
  - `groupByInfra(items []workCard, nodes []InfraNodeView) []workGroup` mit
    `workGroup{Key, Label, Path, Depth, Count, Items []workCard}`.
  - Reihenfolge: **Baum-Reihenfolge** (Tiefensuche über die Anlagen), Vorgänge
    ohne Anlage zuletzt in einer Gruppe „Ohne Anlage“.
  - Unteranlagen erscheinen als eigene Gruppe **unter** ihrer Anlage (Depth + 1),
    nicht in der Gruppe der Anlage.
  - Umschalten über `?group=infra`; ohne Angabe bleibt die flache Tabelle.
    `?group=none` ist die ausdrückliche Rückkehr.
- Oberfläche: je Gruppe ein Kopf (Anlagenpfad, Anzahl, aufklappbar per
  `<details>`), darunter dieselben Zeilen wie heute (gemeinsames Teilstück
  `wa-row`, damit Tabelle und Gruppenliste nicht auseinanderlaufen).
- Die Gruppierung gilt für alle fünf Arten, weil sie in `work_board.go` sitzt.

## 4. C3 – Detail rechts neben der Liste

- Neue Route `GET /work/{kind}/{id}/peek` (kind = ticket, fault, task,
  maintenance, setup) liefert **nur den Kopf und die Reiterleiste** des
  Vorgangs als Fragment (kein `<html>`, kein Menüband): Nummer/Art, Titel,
  Schilder (Status, Priorität/Schweregrad), Eckdaten (Anlage mit Pfad,
  Gemeldet, Zuständig, Fällig) und die Links auf die Reiter der Detailseite.
  Damit ist das Detail rechts eine Vorschau; gearbeitet wird auf der
  Detailseite (Aktionen bleiben im Menüband, wie festgelegt).
  Recht: dasselbe wie für die Detailseite (`canSeeRecord`), sonst 404.
- Oberfläche: ab 1200 px zweispaltig (`.wa-split`: Liste links, Vorschau rechts,
  `position:sticky`); Klick auf eine Zeile lädt die Vorschau per htmx in die
  rechte Spalte (`hx-get`, `hx-target`), ohne die Seite zu verlassen. Ein Knopf
  „Öffnen“ in der Vorschau führt auf die Detailseite. Unter 1200 px und ohne
  JavaScript bleibt die Zeile ein normaler Link.
- Kein neues Recht, keine Änderung am Speichern.

## 5. Tests

- `asset_tree_filter_test.go`: Unteranlagen werden gefunden (auch Enkel),
  Zyklen führen nicht zur Endlosschleife, leerer Filter ergibt `nil`,
  `infraTreeRows` sortiert in Baum-Reihenfolge und zählt je Anlage.
- `work_filter_test.go`: `passes` filtert mit `InfraSet` (Halle zeigt Maschine),
  ohne Auswahl bleibt alles sichtbar.
- `work_grouping_test.go`: Reihenfolge folgt dem Baum, Unteranlage ist eigene
  Gruppe unter der Anlage, „Ohne Anlage“ zuletzt, leere Liste ergibt nichts.
- `work_peek_test.go`: Rendert die Vorschau für einen Vorgang (Kopf, Schilder,
  Reiter-Links, „Öffnen“) und liefert 404 bei fremder Art.

## 6. Doku und Version

- `CHANGELOG.md` 0.82.77: „**Vorgänge: Baum, Gruppen, Vorschau** – Anlagenbaum
  filtert mit Unteranlagen, Gruppieren nach Infrastruktur, Detail rechts“.
- `VERSION` 0.82.77.
- Handbuch, Kapitel „Erste Schritte“ → Abschnitt „Vorgänge als Liste“: Baum,
  Gruppieren, Vorschau rechts.

## 7. Abnahme

- `go build ./...`, `go vet ./internal/web`, `go test ./internal/web`.
- Im Browser (beide Stile × hell/dunkel × 320/390/768/1024/1366 px): Baum
  filtert mit Unteranlagen, Gruppen in Baum-Reihenfolge, Vorschau rechts ab
  1200 px, unter 1200 px normale Links.
## 8. Stand 29.11.2026, Version 0.82.77 – umgesetzt

Umgesetzt wie geplant, mit zwei Abweichungen:

1. **C3 ohne Reiter-Links.** Die Vorschau zeigt Kopf, Schilder und Eckdaten und
   führt mit „Öffnen“ auf die Detailseite. Reiter-Links entfallen: die
   Schlüssel der Detailreiter sind je Art verschieden, geraten wäre schlechter
   als weglassen. Wer einen Vorgang bearbeiten will, ist mit einem Klick dort.
2. **Grenze der Vorschau ist 1400 px** statt 1200 px, damit Baum (230 px),
   Tabelle und Vorschau (340 px) nebeneinander lesbar bleiben; darunter ist der
   Titel ein gewöhnlicher Link zum Vorgang.

Dateien:

- `internal/web/asset_tree_filter.go` – Anlagenbaum als Filter
  (`infraFlat`, `infraSubtreeIDs`, `infraCounts`, `infraTreeRows`), ohne DB
  prüfbar; `internal/web/asset_tree_filter_test.go`.
- `internal/web/work_grouping.go` – `groupByInfra` in Baumreihenfolge,
  Unteranlagen als eigene Gruppe, Anlagen außerhalb des Baums alphabetisch,
  „Ohne Anlage“ zuletzt; `internal/web/work_grouping_test.go`.
- `internal/web/work_board.go` – `InfraTree`, `InfraSet`, `Group`, `Groups`,
  `AllURL`, `GroupFlatURL`, `GroupInfraURL`; `passes` filtert über `InfraSet`,
  das Archiv über `r.infrastructure_id::text = ANY($n::text[])`.
- `internal/web/work_peek.go` – `GET /work/{kind}/{id}/peek`, eine Abfrage je
  Vorgang, Abteilungs-Sichtbarkeit wie in der Liste, 404 sonst.
- `web/templates/widgets/work_peek.gohtml` – Baustein `wa-peek`.
- `web/templates/widgets/work_board.gohtml` – Baum links, Umschalter
  „Liste | Infrastruktur“, Vorschauspalte, Titel als Link mit `hx-get`.
- `internal/web/work_list_template_test.go`, `internal/web/work_peek_test.go`.

Abnahme: `go build ./...`, `go vet ./internal/web` und
`go test ./internal/web` grün; die gezielten Tests
(`TestWorkItems*`, `TestWorkPeek*`, `TestGroupByInfra*`, `TestInfra*`) grün.

## 9. Nachtrag 30.11.2026, Version 0.82.78 – Zeile und Gruppen nach dem Entwurf

Beim Abgleich mit 5.3 und 11.10 fehlten drei Punkte; sie sind jetzt umgesetzt:

1. **Zeile** (5.3, 11.10): oben Anlage **mit Pfad** und Priorität, darunter Titel und
   Zeit. Der Pfad kommt aus dem Baum (`applyInfraPaths`, `internal/web/work_infra_path.go`),
   am Handy wird er vorn gekürzt (CSS `direction:rtl` + `unicode-bidi:plaintext`).
   Zuständig, Status und Termin bleiben eigene Spalten. Eine eigene **Nummer** je
   Zeile gibt es nicht: Tickets, Störungen, Aufgaben und Wartungen führen in diesem
   System keine Nummer, nur Rüstzeiten („RZ-0001“, steht im Titel).
2. **Gruppen aufklappbar** (5.3): je Gruppe ein eigenes `<tbody class="wa-grp-set">`,
   der Pfeil im Kopf schaltet `wa-closed` (`waToggleGroup`), die Anzahl bleibt stehen.
3. **Innerhalb einer Anlage nach Priorität** (11.10): `sortByPriority`
   (`internal/web/work_grouping.go`) – überfällig zuerst, dann Rang der Priorität,
   bei Gleichstand die bisherige Reihenfolge (Termin).

Darstellung: `web/templates/widgets/work_board.gohtml` (`wa-row`, `wa-items`),
CSS in `work-style`. Vergleichsbilder der vier Arten neu geschrieben
(`internal/web/testdata/work_render_*.html`).
