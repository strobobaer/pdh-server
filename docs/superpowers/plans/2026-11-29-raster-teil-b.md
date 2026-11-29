# Raster mit tauschbaren Widgets (0.90.0 Paket B) – Bauplan

Entwurf: `docs/superpowers/specs/2026-11-25-einheitliche-oberflaeche-design.md`,
Abschnitt 13.1 (Rastersystem) und 13.4 (Reihenfolge). Paket A (Zuordnen) ist mit
0.82.75 fertig; nach B folgt C (Vorgänge als Liste und Detail).

**Ziel:** Jede Cockpit-Seite ist ein **Raster aus 12 Spalten** mit Zeilen à 88 px.
Ein Widget belegt Spalte, Zeile, Breite (1–12) und Höhe (1–6 Zeilen). Es gibt
keine freien Pixel, keine Überlappung, keine Lücken: was man ablegt, rastet ein.
Positionieren am Griff (Maus und Finger), Tauschen durch Ablegen auf einer
anderen Kachel, Größe an der Ecke oder im Menü, alles auch mit der Tastatur.

**Nicht in diesem Paket:** neue Widget-Typen (der Katalog bleibt, 25 Arten),
Vorgänge als Liste/Detail (Paket C), der Leitstand als Ganzes (er folgt der
Rastervorlage, seine Sonderbausteine bleiben, wie sie sind).

## 1. Was heute gilt

- `WidgetInstance{ID, Type, Size 1–4, Config}` (`internal/web/dashboard_widgets.go`),
  gespeichert als JSON in `users.dashboard_widgets`; NULL = Firmenstandard
  (`companyWidgets`) oder `defaultWidgets()`.
- Das Dashboard ist ein 4-Spalten-Raster (`web/templates/dashboard.gohtml`,
  Klasse `dw-grid`); die Breite ist `Size` (1–4), die Höhe ergibt sich aus dem
  Inhalt. Ein Inhalt kommt per htmx (`GET /dashboard/w/{id}`), jedes Widget
  aktualisiert sich selbst.
- „Dashboard anpassen“ verschiebt Kacheln per Maus (Klasse `dw-edit`), Breite
  über Knöpfe; gespeichert wird die ganze Liste per
  `POST /dashboard/widgets` (JSON).
- Firmenstandard: `defaults.dashboard_widgets` (`user_defaults.go`).

## 2. Datenmodell (rückwärtskompatibel)

`WidgetInstance` bekommt vier Felder, alle optional:

```go
Col    int `json:"col,omitempty"`    // 1–12, 0 = automatisch
Row    int `json:"row,omitempty"`    // 1–40, 0 = automatisch
Span   int `json:"span,omitempty"`   // Breite 1–12, 0 = aus Size
Height int `json:"height,omitempty"` // Höhe 1–6 Zeilen, 0 = aus Size
```

- `Size` (1–4) bleibt und wird weiter gespeichert: alte Stände, alte Sicherungen
  und der Firmenstandard bleiben gültig. Fehlt `Span`, gilt `Size * 3`
  (1→3, 2→6, 3→9, 4→12 Spalten), fehlt `Height`, gilt 2 Zeilen (die Tabelle 4).
- Ein Stand ohne `Col`/`Row` wird beim Lesen **gepackt** (Abschnitt 3) – niemand
  verliert seine Anordnung, sie wird nur zum ersten Mal eingerastet.

## 3. Packen (eine Stelle, gut geprüft)

`internal/web/widget_grid.go`:

- `layoutWidgets(list []WidgetInstance) []WidgetInstance` – setzt `Col`, `Row`,
  `Span`, `Height` für alle, die noch keine gültige Lage haben, und schiebt
  überlappende Kacheln nach unten. Reihenfolge bleibt die der Liste.
- Regeln: `Span` 1–12, `Height` 1–6, `Col` 1–12, `Row` 1–40; eine Kachel passt
  nie über den rechten Rand (`Col+Span-1 <= 12`) und nie unter Zeile 40.
- `swapWidgets(a, b)` – zwei Plätze tauschen: die beiden bekommen die Lage des
  anderen; passt die Breite nicht (unterschiedliche Spannweite), rastet die
  breitere Kachel an der schmaleren aus und die schmalere rückt nach (kein
  Überlappen).
- Grenzen: höchstens **40** Widgets je Seite (`maxWidgets` 30 → 40), 12 Spalten
  × 40 Zeilen.

## 4. Speichern

- `sanitizeWidgets` prüft zusätzlich `Col`/`Row`/`Span`/`Height` (Bereiche,
  ganzzahlig, sonst 0 = automatisch) und packt danach mit `layoutWidgets`.
- `POST /dashboard/widgets` nimmt je Kachel die neue Lage an (dieselbe Route,
  keine neue Schnittstelle); ein Feld `reset` setzt wie bisher auf NULL.
- Firmenvorlage für den Bereich **Start**: die gibt es bereits – Core-Einstellungen
  → Standards für alle → Dashboard übernimmt die eigene Zusammenstellung als
  Firmenstandard (`defaults.dashboard_widgets`, `user_defaults.go`). Sie nimmt
  die Rasterlage jetzt mit, weil `saveJSONDefault` die geprüfte Liste
  serialisiert. Ein eigener Schlüssel je Bereich kommt mit den Seiten der
  übrigen Bereiche in Paket C; solange es nur die Startseite gibt, wäre ein
  zweiter Schlüssel eine zweite Wahrheit.
- Der Benutzer weicht ab, indem er speichert; „Auf Vorgabe zurücksetzen“ setzt
  sein Dashboard auf NULL (wie heute).

## 5. Oberfläche

- CSS: `dw-grid{display:grid;grid-template-columns:repeat(12,1fr);
  grid-auto-rows:88px;gap:var(--sp-3)}`; jede Kachel bekommt
  `grid-column: Col / span Span; grid-row: Row / span Height` als Inline-Stil
  (Zahlen aus Go, keine Benutzereingabe ⇒ kein `ZgotmplZ`).
- Bis 900 px Breite: eine Spalte, `Height` entfällt (jede Kachel so hoch wie ihr
  Inhalt); Ziehen ordnet dann nur die Reihenfolge.
- Griff: `<button class="dw-grip" aria-label="Verschieben">` oben links in der
  Kachel; Ziehen am Griff mit Maus und Finger (Pointer Events), Vorschau zeigt
  das Zielfeld (gestrichelter Rahmen), Ablegen rastet ein.
- Tauschen: Ablegen auf einer anderen Kachel tauscht die beiden Plätze.
- Größe: Ecke unten rechts ziehen, oder im Einstellungsmenü „Breite … / Höhe …“
  in Rasterstufen.
- Tastatur: Kachel mit Tab anwählen (der Griff ist der Fokuspunkt), Pfeiltasten
  verschieben, Strg+Pfeile ändern die Größe, Enter öffnet die Einstellungen.
  Jede Bewegung meldet die Statusleiste („Widget „Offene Tickets“ an Platz 3, 4
  Spalten“) – vorhandene Funktion `pdhStatus` (dashboard.gohtml).

## 6. Grenzen und Ladezeit

- Höchstens 40 Widgets, 12 Spalten, 40 Zeilen (Server prüft, Browser hält sich
  daran).
- Jede Kachel lädt weiterhin einzeln per htmx; eine langsame Kachel hält die
  Seite nicht auf (unverändert).

## 7. Tests

- `widget_grid_test.go`
  - `TestLayoutWidgetsPacks`: ohne Lage wird gepackt, keine Überlappung, keine
    Kachel über den Rand; `Size 4` = 12 Spalten.
  - `TestLayoutWidgetsKeepsGiven`: gültige Lagen bleiben unverändert.
  - `TestLayoutWidgetsOverlap`: zwei Kacheln auf demselben Platz – die zweite
    rutscht nach unten, nichts überlappt.
  - `TestSwapWidgets`: gleiche und unterschiedliche Breite.
  - `TestSanitizeWidgetsGrid`: unsinnige Werte (0, negativ, 99) werden auf
    automatisch gesetzt; 41 Widgets werden abgelehnt; `Size` bleibt gültig.
  - `TestWidgetsOldFormatStaysValid`: ein alter Stand ohne `col`/`row` wird
    gepackt und bleibt vollständig.
- `widget_grid_template_test.go`: die Dashboard-Vorlage rendert
  `grid-column`/`grid-row` je Kachel und den Griff.

## 8. Doku und Version

- `CHANGELOG.md` 0.82.76: „**Dashboard: Raster mit 12 Spalten** – Kacheln
  einrasten, tauschen per Ziehen, Größe in Rasterstufen, alles auch mit der
  Tastatur; Firmenvorlage je Bereich.“
- `VERSION` 0.82.76.
- Handbuch, Kapitel „Erste Schritte“ → „Dein Dashboard mit Widgets“: Abschnitt
  „Kacheln einrasten, tauschen und in der Größe ändern“.

## 9. Abnahme

- `go build ./...`, `go vet ./internal/web`, `go test ./internal/web`.
- Im Browser: Kachel ziehen (Maus und Finger), auf eine andere Kachel ziehen
  (Tausch), Größe an der Ecke und im Menü, mit der Tastatur verschieben, Seite
  neu laden (Lage bleibt), „Standard“ (Vorgabe zurück).

## 10. Stand 29.11.2026, Version 0.82.76 – umgesetzt

Umgesetzt wie beschrieben, mit vier Abweichungen, die beim Bauen nötig wurden:

- **SortableJS bleibt nur für den Katalog.** Das alte 4-Spalten-Raster zog seine
  Kacheln per Sortable. Für ein zweidimensionales Raster mit Einrasten taugt das
  nicht; das Ziehen im Raster läuft jetzt über Pointer Events am Griff
  (`startDrag`, `swap`, `placeAt`), Sortable wird nur noch gebraucht, um ein
  Widget aus dem Katalog ins Raster zu ziehen.
- **Die Lage entsteht auf dem Server.** `layoutWidgets` setzt und prüft `col`,
  `row`, `span`, `height` bei jedem Lesen; das JS spiegelt dieselben Regeln nur
  für die Vorschau. Ein alter Stand ohne Lage rastet dadurch beim ersten
  Anzeigen von selbst ein, ohne Migration.
- **Eigener Schlüssel je Bereich entfällt vorerst** (siehe Abschnitt 4): die
  Firmenvorlage für den Bereich Start ist „Standards für alle → Dashboard“ und
  nimmt die Rasterlage mit.
- **Zwei feste Farben weniger:** die neuen Markierungen (Zielfeld, Griff) nutzen
  `color-mix(… var(--accent) …)` statt `rgba(var(--accent-rgb), …)`, damit
  `TestColorLiteralsRatchet` nicht steigt.

Neu in diesem Paket: `internal/web/widget_grid.go` (Raster, Packen, Tausch,
Stil), `widget_grid_test.go`, `widget_grid_template_test.go`. Geändert:
`dashboard_widgets.go` (Felder, Grenze 40, Packen beim Lesen und Speichern),
`template_funcs.go` (`gridCard`), `dashboard_widgets.gohtml` (CSS, Griff, Ecke,
Tastatur), `help.gohtml` (Kasten „Kacheln einrasten“), `icons_used.txt`
(`ti-arrows-diagonal`), `web/i18n/{en,ro,tr,mk}.json` (drei Texte), `VERSION`,
`CHANGELOG.md`.
