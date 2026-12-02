# Baum und Detail – Paket 1: Baustein und Vorgänge (0.82.98) – Bauplan

Entwurf: `docs/superpowers/specs/2026-12-01-seitenaufbau-baum-detail-design.md`
(Abschnitte 2–7, Paket 1 aus Abschnitt 8, Entscheidungen A–E aus Abschnitt 10).
Branch `feature/baum-detail` ab `main` 0.82.97. Version **0.82.98**
(`git show origin/main:VERSION` = 0.82.97 = `VERSION` → nächste Korrekturversion).

## Ziel

Im **neuen Rahmen** (`frame.gohtml`) sind Störungen, Tickets, Aufgaben, Wartung und
Rüstzeiten gleich aufgebaut:

- **links** der Infrastrukturbaum mit den Vorgängen der Art als Blättern, darüber
  die Ansicht-Auswahl (Chips mit Anzahl) und „In der Liste suchen“;
- **Mitte**: ohne gewählten Vorgang die Liste des gewählten Knotens (Tabelle
  `wa-table`), mit gewähltem Vorgang die normale Detailseite (Neuladen, Entscheidung E);
- **Menüband**: Gruppen *Neu*, *Bearbeiten* (ausgegraut mit Grund), *Vorgang*
  (Reiter), *Ansichten* (Liste, Dashboard, Board, Zusatzreiter, Regeln &
  Einstellungen), *Liste*; rechts in der Reiterzeile das **globale Suchfeld**;
- Standard beim Öffnen ist die **Liste**; keine doppelte Überschrift im Inhalt.

Der **klassische Rahmen** (`base.gohtml`) bleibt in Aussehen und Verhalten gleich –
jede Änderung an gemeinsamen Vorlagen hängt an `.Work`/`.Work.Tree` bzw.
`.TreeMode`, die nur im neuen Rahmen gesetzt werden. Kein neues Recht, keine
Migration.

## Architektur (geprüft am Code, präzisiert)

1. **Datenfeld:** `BaseData.Work *workFrame` (nicht nur `WorkTree`), weil das Band
   *Ansichten* auch auf Dashboard, Board und Regeln gebraucht wird, der Baum aber
   nur auf Liste und Detail:
   ```
   workFrame{ Kind workKind; Tab, Chip, ExtraActive string; Extra []workLink;
              News []workAct; Rec *workRecActs; Tabs []workTab; Tree *workTreeView }
   ```
   Gesetzt von `h.attachWorkTree(r, b, kind, sel workSel, a *workArea)` (Liste: `a`
   gesetzt, `sel` leer; Detail: `a == nil`, `sel` = Vorgang). Nur wenn
   `b.NewFrame`. **Stolperstein:** `h.baseData` baut das Menüband schon
   (`handler.go:1668`, `b.Ribbon = ribbonFor(&b)`); `attachWorkTree` muss am Ende
   `b.Ribbon = ribbonFor(b)` neu bauen.
2. **Seitenaufbau:** `frame.gohtml` legt bei `.Work.Tree` um `{{template "content" .}}`
   ein Raster `div.wt` (Spalten `var(--wt-w) 6px minmax(0,1fr)`, Bereiche
   `tree grip main`, Kinder mit `data-block="tree|detail"` für Paket 4). `.main`
   scrollt dann nicht selbst (`.main:has(> .wt){overflow:hidden;padding:0}`), Baum
   und Mitte scrollen je für sich.
3. **Baum:** reine Go-Funktion `buildWorkTree` (ohne DB) aus denselben Karten wie die
   Liste (`workOpenCards`, also mit Abteilungs- und Kategoriefilter), gefiltert nach
   Chip, Suche, Priorität, Projekt – **nicht** nach Anlage (die Anlage markiert den
   Knoten und filtert die Mitte). Vollständig ist Vorgabe; *Ansicht › Baum: Nur
   Anlagen | Vollständig* wird **je Benutzer** gemerkt (Entscheidung B) – im
   vorhandenen JSON `users.ui_areas` unter dem Schlüssel `tree` (`full|plant`, keine
   Migration), gespeichert über `POST /account/ui-areas {"tree":"plant"}`
   (`UIAreasSaveWeb`), gelesen über `h.ownAreaPrefs` (Zeile kommt aus dem
   Zwischenspeicher `userRowFrom`). **Kein Cookie** – das wäre je Browser, nicht je
   Benutzer. Am Terminal (`IsSystemUser`, `UIAreasSaveWeb` lehnt ab) gilt immer
   `full`, die Menüpunkte sind dort ausgegraut („Am Terminal gilt die Vorgabe.“).
   Ein `?infra=` einer Anlage, die im Baum nicht vorkommt (keine sichtbaren Vorgänge),
   fügt **keinen** Knoten hinzu (anders als `infraTreeRows`, das die gewählte Anlage
   immer zeigt) – sonst stünde ein fremder Anlagenpfad im Baum (Entwurf 3.4).
4. **Detail:** Klick auf ein Blatt navigiert zu `/faults/<id>?chip=…&q=…` (Filter des
   Baums als Abfrage, die Detailseiten ignorieren sie; `recTab` behält sie). Der
   Server rendert Baum + echte Detailseite, alle Skripte laufen unverändert. Offene
   und geschlossene Knoten und die Scrollstelle kommen aus `sessionStorage`.
5. **Reiter:** `rec-tabs` im Baum-Modus per CSS ausgeblendet; Gruppe *Vorgang* im
   Band (Aktion `rec-tab`, Arg = `data-tab`) aus einer festen Liste je Art
   (`workDetailTabs` in `work_tree.go`, **A1** – A3 und A4 brauchen sie beide; Test
   gegen die Vorlagen); Auswahl „Reiter ▾“ unter dem
   Detailkopf erzeugt `pdh-tree.js` aus `.rec-tabs > .rec-tab[data-tab]`. `recTab`
   meldet jeden Wechsel als Ereignis `pdh:rectab` (Band und Auswahl folgen).
6. **Ausgegraut:** neues Feld `ribbonItem.Why` (Grund). Mit `Why` rendert jede
   Variante (Aktion, Link, Formular, Menü) `aria-disabled="true"`, Tooltip = Grund,
   ohne `href`/`action` und **fokussierbar** (Grund per Tastatur lesbar); Klicks
   sperrt `pdh-frame.js`. Das alte `Disabled` (echtes `disabled`, z. B. Rückgängig,
   das `pdh-edit.js` umschaltet) bleibt unverändert.
7. **Suche:** neues Feld rechts in der Reiterzeile (`.ribbon-search`, Attribut
   `data-frame-search`, **nicht** `data-palette-open` – das verbieten
   `TestFramePaletteHooks` und `TestFrameTopNew`). Das Feld steht **neben**, nicht in
   `div.ribbon-tabs` (das hat `role="tablist"`; darin dürfen nur Reiter stehen):
   neue Hülle `<div class="ribbon-head">` um `.ribbon-tabs` und `.ribbon-search`
   (`.ribbon-tabs{flex:1;min-width:0}`, Suche `flex:none`). Treffer von
   `/api/palette` als Liste mit `position:fixed` unter dem Feld. Strg+K und „Suchen“
   im Band Start fokussieren das Feld; ohne sichtbares Feld öffnet weiter die
   Befehlszeile. Treffer neu auch **Ersatzteile** (Entwurf 6.3, Aufgabe A11).
8. **Handy/Tablet:** Schwelle **760 px** wie der übrige neue Rahmen (Entwurf sagt
   700 px – 760 vermeidet eine Zwischenzone, in der die Bereichsleiste schon unten
   liegt). `div.wt[data-wt-view="tree|list|detail"]`: am Handy zeigt `tree` nur den
   Baum, `list`/`detail` nur die Mitte mit Leiste „‹ Zurück“. 761–1100 px: Baum
   einklappbar (Knopf im Baumkopf, `localStorage` `pdh_wt_collapsed`).

### Befunde aus der Prüfung (gehören in den Plan, nicht alle werden behoben)

- **Keine Nummern** an Tickets, Störungen, Aufgaben, Wartung (`workCard` hat keine);
  Blätter zeigen Priorität, Titel, Status. Rüstzeiten haben die Nummer im Titel
  (`RZ-0001 · …`).
- **Zeit starten** gibt es nur für Störung, Ticket, Aufgabe
  (`POST /<art>/{id}/time/start`). Wartung erfasst Zeit im Assistenten, Rüstzeit
  nicht – dort fehlt die Taste. (Bestand: diese Wege und `/time/start-web` prüfen
  kein Recht am Vorgang – eigener Punkt für später.)
- **Material buchen:** Bezugsart der Wartung ist `maintenance_task`, nicht
  `maintenance` (`bookingRefKinds`); Rüstzeiten haben keinen Bezug → keine Taste.
- **Löschen** gibt es im Web nur für Wartung (`/maintenance/tasks/{id}/delete-web`,
  `maintenance.admin`) und Rüstzeit (`/setup/{id}/delete-web`, `setup.admin`). Der
  Papierkorb in `ticket_detail.gohtml:13` (`hx-delete="/tickets/{id}"`) zeigt auf
  **keine Route** (toter Knopf, Bestand) – nicht ins Band übernehmen, dem Anwender
  melden.
- **Beteiligte** dürfen viele Schreibwege ohne Recht (`gateRule.involved`, z. B.
  Zuweisen, Status). Ausgrauen muss dieselbe Regel rechnen wie der Server, sonst
  wird Erlaubtes grau oder Verbotenes bunt. **Zwei verschiedene Regeln:**
  - Zuweisen/Status (Gate, `perm_gate.go:405`): `hasPermRec(edit) ∨
    recordInvolved(uid, k.Module, id)` – `recordInvolved` kennt nur die Schlüssel
    aus `scopeTables` und **übersetzt nicht** (`maintenance` → kein Treffer); immer
    `k.Module` (`maintenance_task`) übergeben. Beteiligt sind dort auch Ersteller.
  - Fertigstellen (Assistent, `completion.go:155`): öffnen mit
    `hasPermRec(k.EditPerm) ∨ completionInvolved`, abschließen mit `canFinish`.
    `completionInvolved` ≠ `recordInvolved`: Ersteller zählt **nicht**, dafür darf
    bei einem Vorgang ohne Zuweisung (keine Person, keine Gruppe) jeder außer
    Betrachtern. Die Taste nutzt deshalb **`completionInvolved`** und den Schlüssel
    aus `completionKinds` (`maintenance` für Wartung), nicht `recordInvolved`.
- **Rechte in Unit-Tests:** `hasPermIn` und `permLabel` greifen ohne Prüfung auf
  `h.rbac` zu (nil in Tests mit `hasPermHook` → Panik). `workRecActs` bekommt deshalb
  eine Prüffunktion `can(perm) bool` (mit `hasPermHook`: der Hook; sonst
  `hasPerm && hasPermIn(depts)`), `permLabel` nur mit `h.rbac != nil`, sonst der
  Schlüssel. Die Regeln selbst liegen in einer reinen Funktion
  `buildWorkRecActs(in workRecInput) workRecActs` (ohne DB, voll testbar).
- **Grund-Text:** fehlt das Recht überall → „Dafür fehlt das Recht ‚%s‘.“; ist es
  irgendwo da, aber nicht in der Abteilung des Vorgangs → „… in Abteilung %s.“
  (mehrere Abteilungen mit „, “ verbunden). Am Terminal ohne Buchen-Schalter
  (`systemBookOK`) bei Material: „Am Terminal ist Buchen nicht freigegeben.“
- **Status-Auswahl** gibt es nur am Ticket (`ticket_detail.gohtml:71`,
  `/tickets/{id}/status-web`). Störung und Aufgabe haben keine – dort Taste „Status“
  mit `Why` „Den Status ändert hier der Fertigstellen-Assistent oder das Board.“
  (vom Server, nicht erst im Browser).
- **Zeit starten:** `POST /<art>/{id}/time/start` antwortet auch bei Fehlern mit 200
  und HTML (`FaultStartTime`) – `formPost` hielte das für Erfolg. Die Taste nutzt
  deshalb `POST /time/start-web` mit `ref_type`/`ref_id` (`fault|ticket|task`,
  `timetracking.Ref*`), das Fehler mit Status meldet.
- **Planmäßige Wartung** (`Upcoming`) steht in `workOpenCards`, aber nicht im Chip
  „Alle offenen“ (`chipMatch`). Öffnet man so einen Auftrag (oder einen Vorgang, der
  nicht zum gewählten Chip passt), gibt es kein Blatt – wie beim geschlossenen
  Vorgang Knoten markieren; Hinweis „Nicht in der gewählten Ansicht“ statt
  „Abgeschlossener Vorgang …“ (`ClosedSel` → `SelHint string`).
- **Menüband ohne Reiter der Seite:** `ribbonFor` hängt `pa.Band` nur an den Reiter
  der Bereichsleiste mit `Page == b.Page`. Wer einen Vorgang ohne Menüeintrag sehen
  darf (z. B. nur beteiligt, ohne `faults.view`), bekäme kein Band – dann ist auch
  die Reiterleiste (per CSS weg) nur noch über „Reiter ▾“ erreichbar. Mit `b.Work`
  und ohne passenden Reiter hängt `ribbonFor` einen eigenen Seitenreiter an
  (`Key "seite"`, Label = Art im Plural, `Page: true`, `Selected: true`).
- **Eingebettet** (`?embed=1` bzw. `window.name === 'pdh-embed'`,
  `frame_shared.gohtml:167`): Detailseiten im iframe bekommen keinen Baum – der
  Server lässt `Tree` bei `embed=1` weg, `worktree.css` blendet ihn zusätzlich bei
  `html.pdh-embedded` aus.
- `setup_detail.gohtml` dient auch **„Rüstzeit anlegen“** (`SetupNewPage`, eigene
  `<h1>`) – Aktion-Seite, **kein** Baum (Entwurf 9); nur `SetupDetailPage` ruft
  `attachWorkTree`. Der Reiter `edit` steht dort nur mit `.CanEdit` (Test beachten).
- **Anlagen-Auswahl im Filter** (`infra-tree-picker` in `wa-filter`) doppelt im
  Baum-Modus den Baum – dort weglassen (Anlage kommt aus dem Baum, `infra` als hidden).
- **Wartung und Rüstzeiten:** Detail und Liste haben dieselbe `Page`
  (`maintenance`, `setup`), Wartungspläne auch → im Band immer an `b.Work != nil`
  festmachen, nie nur an `b.Page`.
- `setupBase` liefert in Tests ohne Rechtedienst eine leere `BaseData` →
  `attachWorkTree` ist ohne `NewFrame` ein No-op.
- `wa-row` öffnet die Vorschau per `hx-get` auf `#wa-peek`; im Baum-Modus gibt es
  die Vorschau nicht → Link ohne `hx-*`, sonst passiert beim Klick nichts.
- `wa-nav` enthält auch die Meldung `.Notice` – beim Entfernen der Reiter muss die
  Meldung bleiben.
- `.rec-tab[data-tab]` steht auch an Verweisen im Inhalt („Bearbeiten“ in der Karte
  Details) – die Auswahl „Reiter ▾“ nur aus `.rec-tabs > .rec-tab` bauen.
- Geschlossene Vorgänge stehen nicht in `workOpenCards` → auf ihrer Detailseite ist
  kein Blatt markiert; der Knoten ihrer Anlage wird aufgeklappt und markiert, im
  Baumkopf steht „Abgeschlossener Vorgang – nicht in der Liste der offenen“.
- Archiv (Chip „Archiv“, auch Wartungsarchiv): der Baum zeigt die offenen Vorgänge
  (Chip „Alle offenen“), ein Knoten filtert das Archiv nach Anlage (Festlegung
  Claude, im Handbuch genannt).
- Tempo: Detailseiten laden zusätzlich `workOpenCards` + `infraTreeViews`. Blätter
  je Knoten höchstens `workTreeLeafLimit = 50`, darunter „weitere N in der Liste“.
- `l("…")` im Menüband wird von `TestI18nCatalogsComplete` nicht erfasst – neue
  Texte mit `tr(b.Lang, "…")` schreiben (Platzhalter `%s` erlaubt), damit der
  Katalogtest sie prüft.
- **Spalten und Export der Vorgangsliste** (Entwurf 4 und 6.1, „wie
  Lagerbewegungen“) kommen **in Paket 1** – der Baustein ist da: Gruppe *Liste* über
  `listBandGroup(b, exportHref)` (Tasten aus `pageTemplateDefs`), Spalten über
  `pdh-list.js` (`data-list-cols` am `table.wa-table`, `data-col` an `th`/`td`, nur
  im Baum-Modus), Export `?export=csv` über `writeListCSV` aus denselben Karten wie
  die Liste (Abteilungsfilter gilt). Im Archiv: Export mit `Why` „Im Archiv gibt es
  noch keinen Export.“
- Nicht in Paket 1 (Lücken): Felder ohne Recht schreibgeschützt mit Hinweis
  (Entwurf 4), Nachladen ohne Neuladen, 12-Spalten-Raster zum Anpassen (Paket 4;
  Paket 1 baut die feste Grundanordnung als CSS-Raster mit benannten Bereichen und
  `data-block`, Entscheidung A). Vorschlag: mit Paket 4.
- Bestand, nur melden: Filter-Beschriftung `workInfraLabel` nennt den Pfad jeder
  Anlage aus `?infra=` ohne Sichtprüfung (auch klassisch) – im Baum-Modus wird
  `InfraLabel` nicht gezeigt; die Zeitwege prüfen kein Recht am Vorgang.

---

## Aufgaben

Abhängigkeiten und Parallelität:

```
A1 ─┬─> A3 ──┐
    ├─> A5 ──┤
    ├─> A6 ──┼─> A7 ─┬─> A8 ─┐
A2 ─┼─> A4 ──┤       └─> A9 ─┴─> A10
    └─> A11 ─┘
```

A1 und A2 laufen **parallel** (getrennte Dateien). Nach A1+A2 laufen A3, A4, A5, A6,
A11 **parallel** – die Dateilisten unten sind disjunkt (geprüft in der Gegenprüfung;
`workDetailTabs` liegt deshalb in A1, nicht in A4). Tests einer Aufgabe dürfen nur
Code aus A1, A2 und der eigenen Aufgabe brauchen; was mehrere braucht, steht in A7.
A8 und A9 parallel nach A7.

---

### A1 – Grundlage: Datentypen, Baum-Aufbau, Wächter „klassisch unverändert“

**Dateien:** neu `internal/web/work_tree.go`, neu `internal/web/work_tree_test.go`,
neu `internal/web/work_classic_test.go`, neu `internal/web/testdata/classic_work_*.golden`,
`internal/web/handler.go` (nur Feld in `BaseData`), `internal/web/work_board.go`
(nur Felder in `workArea`).

**Zuerst (vor jeder Änderung an Vorlagen):** `TestClassicWorkContentUnchanged`
schreiben und die Goldens erzeugen (`PDH_GOLDEN_UPDATE=1`): je Vorlage
`work_board` (Reiter dashboard, items, items+archive, board, rules), `maintenance`
(area/items, year), `fault_detail`, `ticket_detail`, `task_detail`,
`maintenance_detail`, `setup_detail` mit festen Testdaten die Vorlage **`content`**
direkt ausführen (Klon von `loadTestTemplates`, Seitendatei dazuparsen wie
`renderFrameForTest`, `ExecuteTemplate(&buf, "content", data)`, `NewFrame=false`,
`Work=nil`). Vergleich nach Normalisieren von `/vendor/<Version>/` und CRLF. So
bleibt der Inhalt des klassischen Rahmens Byte für Byte gleich.

**Typen (`work_tree.go`):**
- `workSel{ID, InfraID string; Open bool}` – gewählter Vorgang.
- `workAct{OK bool; Why, Arg string}` – eine Funktion mit Grund, warum nicht.
- `workRecActs{Ref string; Complete, Finish, Assign, Status, Time, Material, Print,
  Delete, Edit workAct; DoneLabel, DoneIcon string}`.
- `workTab{Key, Label, Icon string}`.
- `workTreeLeaf{ID, Title, URL, Dot, PrioLabel, StatusLabel, StatusClass string;
  Overdue, Active bool}`.
- `workTreeNode{ID, Name, Sub, Path, Icon, URL string; Level, Count int; Open,
  Active bool; Children []workTreeNode; Leaves []workTreeLeaf; More int; MoreURL string}`.
- `workTreeView{Kind, Base, Plural, Mode, View, Chip, Q, Infra, Selected,
  ListURL, BackURL, Summary, SelHint string; Chips []workChip; Nodes []workTreeNode;
  NoInfra *workTreeNode; Total int}` (`SelHint`: „Abgeschlossener Vorgang – nicht in
  der Liste der offenen“ bzw. „Nicht in der gewählten Ansicht“, leer = Blatt da).
- `workDetailTabs map[string][]workTab` – genau die `data-tab` in `.rec-tabs` der
  fünf Detailvorlagen (Liste siehe A4; hier, weil A3 und A4 sie brauchen).
- `workFrame` wie oben (Architektur 1).
- `BaseData.Work *workFrame` (in `handler.go`, Kommentar „nur im neuen Rahmen,
  work_frame.go“); `workArea.TreeMode bool` und unexportiert `open []workCard`,
  `nodes []InfraNodeView` (zum Wiederverwenden in A3, kein zweiter DB-Zugriff).

**Funktionen (rein, ohne DB):**
- `buildWorkTree(in workTreeInput) workTreeView` mit `workTreeInput{Cards
  []workCard; Nodes []InfraNodeView; Mode string; Sel workSel; Infra string;
  NodeURL, LeafURL func(id string) string; LeafLimit int}`. Ablauf: `infraFlat` →
  Blätter je `InfraID` → Summen von hinten wie `infraTreeRows` → nur Knoten mit
  Blättern und ihre Vorfahren (plus Anlage des gewählten Vorgangs) → Verschachteln
  in Baum-Reihenfolge (`sortInfraNodes` gilt schon über `infraTreeViews`) →
  Blätter je Knoten mit `sortByPriority` (überfällig, Priorität, dann Reihenfolge
  der Abfrage = Termin, Anlagedatum) → Karten mit unbekannter oder leerer Anlage in
  `NoInfra` („ohne Anlage“, am Ende) → `Open` = Standard aufgeklappt (der Browser
  merkt sich die **zugeklappten**, neue Knoten kommen offen dazu) → `Active` am
  gewählten Knoten/Blatt.
- `workTreePlant(flat []InfraNodeView) (anchor map[string]string)` für den Modus
  `plant`: Typen `plant` und `drying_chamber` bleiben Knoten, `plant` unter `plant`
  eingerückt; `device` hängt an der nächsten Anlage darüber; `building`/`line`
  entfallen; ein Vorgang an Gebäude oder Linie ohne Anlage darüber behält seinen
  Knoten als oberste Ebene. `Sub` = voller Pfad (grau, zweite Zeile, Tooltip).
  `Infra` (aus `?infra=`) und die Anlage des gewählten Vorgangs werden nur markiert;
  eine Anlage ohne sichtbare Blätter kommt **nur** dazu, wenn sie die Anlage des
  gewählten (also sichtbaren) Vorgangs ist – nie aus `?infra=` allein.
- `compressWorkChains(nodes)`: Knoten ohne eigene Blätter mit genau einem Kind
  werden mit dem Kind zusammengezogen („Halle 1 › Linie 2“) – Entwurf 3.2, in beiden
  Modi (dem Anwender im Handbuch nennen).
- Leerer Baum: `Nodes == nil`, Mitte zeigt den Leerzustand der Liste.

**Tests (`work_tree_test.go`, ohne DB):** `TestWorkTreeOnlyNodesWithLeaves`,
`TestWorkTreeCountsSubtree`, `TestWorkTreeNoInfraLast`, `TestWorkTreeOrderLikeInfra`,
`TestWorkTreeLeafOrder` (überfällig vor kritisch vor Termin), `TestWorkTreePlantMode`
(Gerät an Anlage, Unteranlage eingerückt, Gebäude/Linie weg, `Sub` gesetzt),
`TestWorkTreeChainCompress`, `TestWorkTreeSelectedPathOpen` (auch geschlossener
Vorgang: nur Anlage markiert), `TestWorkTreeLeafLimit`, `TestWorkTreeCycleSafe`
(Zyklus und doppelte IDs wie `infraFlat`), `TestWorkTreeSetupNoPrio` (Rüstzeiten
ohne Punkt, Reihenfolge der Abfrage), **neu:** `TestWorkTreeForeignInfraHidden`
(`Infra` = Anlage ohne sichtbare Vorgänge → kein Knoten, kein Pfad im Ergebnis),
`TestWorkTreeSelHint` (geschlossen bzw. nicht im Chip → Knoten markiert, `SelHint`
gesetzt), `TestWorkTreeCountBeforeLimit` (Anzahl am Knoten zählt alle sichtbaren,
nicht nur die 50 gezeigten), `TestWorkDetailTabsMatchTemplates` (liest die fünf
Detailvorlagen, vergleicht `data-tab` in `.rec-tabs` mit `workDetailTabs`; `edit`
der Rüstzeit steht in `{{if .CanEdit}}` und zählt mit).

---

### A2 – Menüband-Bausteine: ausgegraut mit Grund, markiert, Suchfeld, Aktionen

**Dateien:** `internal/web/ribbon.go`, `internal/web/page_actions.go` (nur Feld
`View` in `pageActs`), `web/templates/widgets/frame_new.gohtml`,
`web/templates/widgets/frame_shared.gohtml`, `web/static/ui/frame.css`,
`web/static/ui/pdh-frame.js`, neu `internal/web/ribbon_why_test.go`.

- `ribbonItem`: neue Felder `Why string` (ausgegraut mit Grund) und `On bool`
  (gewählt: `aria-current="page"` bei Links, `aria-pressed="true"` bei Knöpfen,
  Klasse `on`). `pageActs.View []ribbonItem`; `ribbonFor` hängt `pa.View` an die
  Gruppe *Ansicht* (für „Baum: Nur Anlagen | Vollständig“ aus A4).
- `frame-ribbon-item` (`frame_new.gohtml`): bei `.Why` für alle vier Varianten
  `<button type="button" class="ribbon-item off" aria-disabled="true"
  title="{{.Why}}" aria-label="{{.Label}} – {{.Why}}">` (Menü: Knopf ohne
  `data-ribbon-menu`, Link: kein `href`, Formular: kein `<form>`). `On` wie oben.
  Bestehendes `Disabled` unverändert.
- Suchfeld in `frame-ribbon`, **neben** `.ribbon-tabs` (nicht im `role="tablist"`):
  `<div class="ribbon-head"><div class="ribbon-tabs" …>…</div>` +
  `<div class="ribbon-search" role="search"><button type="button" class="rs-toggle"
  data-frame-search-toggle aria-label="{{t "Suchen"}}"><i class="ti ti-search"></i></button>
  <input type="search" data-frame-search role="combobox" aria-expanded="false"
  aria-controls="rs-list" placeholder="{{t "Suchen (Strg+K)"}}" aria-label="{{t "Suchen"}}">
  </div></div>` und `<ul id="rs-list" class="rs-list" role="listbox" hidden>` hinter der
  `section.ribbon` (nicht im scrollenden Teil). `pdh-frame.js` sucht Reiter weiter
  über `[data-ribbon-tab]`/`.ribbon-tabs` (keine Kind-Selektoren `.ribbon >
  .ribbon-tabs` in `frame.css` – geprüft).
- `frame_shared.gohtml`: den toten Rest `{{if .NewFrame}}<label class="frame-search">…`
  in `ui-topbar` entfernen (nur im klassischen Rahmen eingebunden, dort nie sichtbar
  → Golden der Kopfleiste bleibt gleich; prüfen mit `TestClassicTopbarUnchanged`).
  Neue Texte im `"t"`-Teil von `pdh-boot`: „Suchen (Strg+K)“, „Keine Treffer“,
  „Reiter“, „Diesen Reiter gibt es hier nicht.“, „Diese Funktion gibt es hier
  nicht.“, „Baum einklappen“, „Baum aufklappen“, „Breite des Baums ändern“,
  „Vorgang endgültig löschen?“, „Gelöscht.“, „Zurück zur Liste“, „Zeit läuft.“
  (vorhanden), „Nicht gespeichert“ (vorhanden) (A5 nutzt nur diese). Diese Texte
  stehen auch im klassischen Rahmen im Datenblock `pdh-boot` – unsichtbar, kein
  Unterschied in der Darstellung.
- `frame.css`: `.ribbon-item.off,.ribbon-item[aria-disabled="true"]` wie
  `[disabled]` (opacity .45, kein Hover, `cursor:not-allowed`), `.ribbon-item.on`
  (Unterstrich `inset 0 -2px 0 var(--accent)`), `.ribbon-head{display:flex;
  align-items:center}`, `.ribbon-head .ribbon-tabs{flex:1;min-width:0}`,
  `.ribbon-search` (`flex:none`, Breite `clamp(160px,24vw,320px)`, Werte aus
  `tokens.css`), `.rs-list` (`position:fixed`,
  Stil wie `.fp-list`/`.fp-item`), am Handy (≤ 760 px) nur `.rs-toggle`, aufgeklappt
  `.ribbon-search.open` über die volle Breite. Die Regel `.frame-search{…}` **nicht
  ändern** (`TestFrameCSSRound2` prüft ihren Text).
- `pdh-frame.js`:
  - Suchlogik aus `palQuery/palRender/palKey` in `searchCtl(input, list)` heben, für
    Befehlszeile und Bandfeld gemeinsam (Folgezähler, Laden, Pfeile, Enter = erster
    bzw. markierter Treffer, Esc, `pdhEdit.guard`, `#create:`). Liste per
    `getBoundingClientRect` unter das Feld setzen (wie `menuToggle`).
  - Strg+K (`e.key === 'k'` bleibt wörtlich) und Aktion `search`: sichtbares Bandfeld
    fokussieren, sonst `palOpen()`.
  - Klicks: `[aria-disabled="true"]` an `data-ribbon-action`/`.ribbon-item` sperren
    (kein `run`, kein Folgen).
  - Neue Aktionen (auch in `ribbonActions` in `ribbon.go`): `rec-tab` (→
    `window.recTab(arg)`), `rec-focus` (Arg = Feldname: Reiter des Elements
    `[data-rec-field="<arg>"]` öffnen, Feld fokussieren), `rec-edit`
    (`window.mdToggleEdit` sonst `recTab('edit')`), `complete` (Arg `art:id` →
    `pdhComplete(art,id)`), `rec-post` (Arg = Adresse, `confirmPost` mit
    „Vorgang endgültig löschen?“, danach zur Liste über `data-ribbon-back`),
    `rec-time` (Arg = `<ref_type>:<id>` → `timePost('/time/start-web', {ref_type,
    ref_id}, T('Zeit läuft.'))` – nicht `/<art>/{id}/time/start`, das Fehler mit 200
    meldet), `tree-mode` (Arg `full|plant` → `save('/account/ui-areas', {tree: arg})`
    wie `fav`, mit `withGuard`, danach neu laden; **kein Cookie**).
  - Ereignis `pdh:rectab` (aus A6): Knöpfe `[data-ribbon-action="rec-tab"]` mit
    `aria-pressed` markieren. Beim Laden: Knöpfe `rec-tab`/`rec-focus` ohne
    passenden Reiter bzw. ohne Feld auf der Seite → `aria-disabled` + Tooltip
    „Diesen Reiter gibt es hier nicht.“ bzw. „Diese Funktion gibt es hier nicht.“

**Tests (`ribbon_why_test.go`):** `TestRibbonWhyRendersAllVariants` (Aktion, Href,
Post, Menü: `aria-disabled`, Tooltip, kein `href`, kein `<form`),
`TestRibbonOnMarked`, `TestRibbonSearchField` (im neuen Rahmen
`data-frame-search`, `rs-list`; nie `data-palette-open`; **nicht innerhalb** von
`role="tablist"`; nicht im klassischen Rahmen), `TestRibbonActionsNew` (alle neuen
Namen in `ribbonActions` und in `pdh-frame.js`), `TestFrameJSBlocksAriaDisabled`,
`TestTreeModeSavesPerUserJS` (`tree-mode` schickt an `/account/ui-areas`, kein
`document.cookie`), `TestRecTimeUsesStartWeb`, `TestRibbonWhyFocusable` (graue
Taste ohne `disabled`-Attribut, also per Tab erreichbar).
Weiter grün: `TestFramePaletteHooks`, `TestFrameTopNew`, `TestClassicTopbarUnchanged`,
`TestRibbonForBasics`, `TestFrameCSSRound2`, `TestUIFilesNoTemplateSyntax`,
`TestColorLiteralsRatchet`.

---

### A3 – Server-Anbindung: Liste als Standard, Baum und Rechte je Vorgang

**Abhängig von A1.** **Dateien:** neu `internal/web/work_frame.go`, neu
`internal/web/work_frame_test.go`, `internal/web/work_board.go`,
`internal/web/maintenance_web.go`, `internal/web/handler.go` (`FaultDetail`,
`TicketDetail`), `internal/web/tasks_handler.go` (`TaskDetail`),
`internal/web/setup_pages.go` (`SetupDetailPage`), `internal/web/nav_areas.go`
(Schlüssel `tree` in `uiAreaPrefs`/`areaPrefsRequest`/`setOwnAreaPrefs`).

- `workRouteFrame(q url.Values, newFrame bool) (tab, chip string)`: wie `workRoute`;
  im neuen Rahmen wird ein leerer Reiter zu `items` (Chip `open`), das Dashboard nur
  über `?tab=dashboard`. `workRoute` bleibt unverändert (klassisch).
- `buildWorkArea(r, k, tab string, newFrame bool)`: nutzt `workRouteFrame`; merkt
  `a.open` und (Reiter items) `a.nodes`. Aufrufer `WorkBoardPage`
  (`d.BaseData.NewFrame` übergeben) und `MaintenancePage` anpassen.
- `WorkBoardPage` und `MaintenancePage`: nach `buildWorkArea`
  `h.attachWorkTree(r, &d.BaseData, k.Key, workSel{}, &d.Area)`. Wartung: nur bei
  `view == "area"` und `view == "archive"` mit Baum; Jahresplan, Pläne, Rundgänge,
  Checklisten bekommen `Work` ohne `Tree` (Band *Ansichten*, volle Breite).
- `attachWorkTree` (`work_frame.go`):
  1. Ohne `b.NewFrame` sofort zurück.
  2. `b.Work = &workFrame{Kind, Tab, Chip, Extra, ExtraActive}`; `Extra` wie heute
     (Aufgaben: Projekte; Wartung: Jahresplan, Pläne, Rundgänge, Checklisten;
     Rüstzeiten neu: Auswertung `/setup/report`).
  3. `News`: Anlegen mit Recht (`paletteActions`-Rechte; Aufgabe `tasks.edit`,
     Wartung `maintenance.edit` auch für „Neuer Plan“/„Neuer Rundgang“, Rüstzeit
     `setup.edit` über `setupCan`), sonst `Why`.
  4. Baum nur bei Liste (`Tab == "items"`) oder Detail: Karten = `a.open` bzw.
     `h.workOpenCards(r, k)`; Chips über `a.buildChips` (Detail: neue `workArea`
     aus der Abfrage); Filter Chip/q/prio/project wie `filterItems`, aber ohne
     `InfraSet`; bei Chip `archive` die Karten von `open`. `Mode = h.workTreeMode(r)`
     (`ownAreaPrefs(uid).Tree`, nur `plant` gilt, sonst `full`; Systembenutzer immer
     `full`). Kein Baum bei `?embed=1`. `NodeURL = a.infraURL`,
     `LeafURL = Detail + id + "?" + chip/q/prio/project`. `View` = `detail` (mit
     Vorgang), `list` (Anlage gewählt), sonst `tree`; `BackURL` = Liste mit Chip.
     `a.TreeMode = true`.
  5. Mit Vorgang: `b.Work.Rec = h.workRecActs(r, k, sel)`, `b.Work.Tabs =
     workDetailTabs[k.Key]` (Rüstzeit `edit` mit `Why`, wenn `setup.edit` am
     Datensatz fehlt).
  6. `b.Ribbon = ribbonFor(b)`.
- `workRecActs(r, k, sel)` sammelt die Eingaben, `buildWorkRecActs(in)` (rein, ohne
  DB) rechnet: Abteilungen **einmal** über `h.recordDepartments(ctx, k.Module, id)`,
  Prüffunktion `can(p)` = `hasPermHook` bzw. `h.hasPerm(r,p) && h.hasPermIn(r, p,
  depts)` (identisch zu `hasPermRec`, nur ohne zweite Abfrage), `anywhere(p)` =
  `h.hasPerm(r,p)` (für den Grund-Text). Beteiligt (Gate) einmal über
  `h.recordInvolved(ctx, uid, k.Module, id)` – **`k.Module`**, nicht `k.Key`;
  beteiligt (Assistent) einmal über `h.completionInvolved(r, completionKinds[k.Key],
  id)`. Grund über `permWhy(lang, label, deptNames)` = `tr(lang, "Dafür fehlt das
  Recht ‚%s‘ in Abteilung %s.", …)` bzw. `tr(lang, "Dafür fehlt das Recht ‚%s‘.",
  …)` (siehe Befunde); Namen aus `h.loadDepartments(ctx)`, Bezeichnung aus
  `h.permLabel` nur mit `h.rbac != nil`. Je Art:

  | Funktion | Störung | Ticket | Aufgabe | Wartung | Rüstzeit |
  |---|---|---|---|---|---|
  | Fertigstellen (`complete`) | `faults.edit` ∨ Assistent-beteiligt | `tickets.edit` ∨ A.-bet. | `tasks.edit` ∨ A.-bet. | `maintenance.edit` ∨ A.-bet. | – |
  | Beenden (`DoURL`, POST) | – | – | – | – | `setup.edit` (nicht beteiligt), nur `running` |
  | Zuweisen (`rec-focus assign`) | `faults.edit` ∨ Gate-beteiligt | `tickets.edit` ∨ G.-bet. | `tasks.edit` ∨ G.-bet. | `maintenance.edit` ∨ G.-bet. | – |
  | Status (`rec-focus status`) | `Why`: Assistent/Board | `tickets.edit` ∨ G.-bet. | `Why`: Assistent/Board | – | – |
  | Zeit starten (`rec-time`, `/time/start-web`) | ja | ja | ja | – (im Assistenten) | – |
  | Material buchen (Href `/inventory/book?ref=…`) | `inventory.book` am Vorgang + `systemBookOK`, Ref `fault:` | `ticket:` | `task:` | `maintenance_task:` | – |

  Fertigstellen prüft wie `completionKind` (`completion.go:155`) das **Öffnen** des
  Assistenten (`EditPerm` ∨ `completionInvolved`); ob am Ende „fertig“ erlaubt ist
  (`canFinish`), entscheidet weiter der Assistent selbst.
  | Drucken | `list-print` | `list-print` | `list-print` | Protokoll-PDF (`ProtocolURL`), sonst `list-print` | `list-print` |
  | Löschen (`rec-post`) | – | – | – | `isAreaAdmin(maintenance_task)` | `setup.admin` |

  Abgeschlossen (`!sel.Open`): Fertigstellen/Beenden/Zuweisen/Status/Zeit mit
  `Why` „Der Vorgang ist abgeschlossen.“. Läuft schon eine Zeit
  (`b.TimeRunning`): Zeit starten mit `Why` „Es läuft schon eine Zeit – erst
  stoppen.“.
- Detail-Handler: direkt vor `h.render` `h.attachWorkTree(r, &data.BaseData,
  "<art>", workSel{ID, InfraID, Open}, nil)` – Störung (`status` ∉
  resolved/closed), Ticket (dito), Aufgabe (`taskView` Status offen), Wartung
  (`v.IsOpen`), Rüstzeit (`e.Status == running`, nach `d.BaseData = h.setupBase…`;
  **nicht** in `SetupNewPage`).
- **Tree-Modus speichern** (`nav_areas.go`): Feld `uiAreaPrefs.Tree` (JSON
  `tree`, omitempty), `areaPrefsRequest.Tree`; `UIAreasSaveWeb` nimmt nur
  `full|plant` (sonst 400, Systembenutzer 403 wie bisher); `setOwnAreaPrefs` behält
  `tree` wie `quick` (`|| jsonb_build_object('quick', …, 'tree', ui_areas->'tree')`
  nur, wenn die Anfrage `tree` nicht selbst setzt) und zählt `Tree` beim Leer-Test
  mit; `reset` löscht ihn.
- **Export** (`work_board.go`, `maintenance_web.go`): bei `tab=items` und
  `export=csv` vor dem Rendern `writeListCSV` mit den Spalten der Tabelle (Titel,
  Anlage mit Pfad, Zuständig, Status, Priorität, Termin) aus `a.Items` – also nach
  Abteilungs-, Kategorie- und Anlagenfilter; Archiv: kein Export.

**Tests (`work_frame_test.go`):** `TestWorkRouteFrame` (leer → items/open im neuen,
dashboard im klassischen Rahmen; alte Adressen wie `TestWorkRoute`),
`TestWorkTreeModePerUser` (`UIAreasSaveWeb {"tree":"plant"}` ohne DB über
`setUpdateSetting`; ungültig → 400; Favorit speichern behält `tree`; Systembenutzer
→ `full`), `TestAttachWorkTreeClassicNoop`, `TestAttachWorkTreeEmbedNoTree`,
`TestBuildWorkRecActs` (rein: ohne Recht `Why` mit Rechtname; nur andere Abteilung →
Abteilungsname; abgeschlossen; laufende Zeit; Status nur Ticket; Wartung: Material
`maintenance_task:`, Fertigstellen `maintenance`), `TestWorkRecActsNoRBACNoPanic`
(`hasPermHook`, `h.rbac == nil`), `TestWorkExportCSV` (Spalten, Formelschutz aus
`writeListCSV`, Archiv ohne Export). Integration (`-tags integration`, Labor-DB):
`TestWorkTreeDeptScope` (Vorgang einer fremden Abteilung fehlt im Baum, fremder
Anlagenpfad fehlt, auch mit `?infra=<fremde Anlage>`), `TestWorkRecActsDept` (Recht
nur in Abteilung A → Vorgang in B ausgegraut mit Abteilungsname),
`TestWorkRecActsInvolved` (Ersteller: Zuweisen ja, Fertigstellen nein; Vorgang ohne
Zuweisung: Fertigstellen ja für Mitarbeitende, nein für Betrachter; Wartung über
`maintenance_task`), `TestWorkExportDeptScope` (CSV ohne fremde Vorgänge).
`TestAttachWorkTreeRebuildsRibbon` braucht A4 → steht in A7.

---

### A4 – Menüband der fünf Vorgangsseiten

**Abhängig von A1, A2.** **Dateien:** neu `internal/web/work_ribbon.go`, neu
`internal/web/work_ribbon_test.go`, `internal/web/page_actions.go` (nur der Haken am
Anfang von `pageActions`: `if b.Work != nil { return workPageActs(b) }`),
`internal/web/page_templates.go` (Zweck-Text von `tplListe`/`tplDetail`),
`internal/web/ribbon.go` (nur der Rückfall-Seitenreiter, siehe Befunde; A2 ist
vorher fertig, sonst fasst keine Aufgabe `ribbon.go` an).

- `workDetailTabs` (aus A1) – Inhalt:
  Störung `overview, edit, work, comments, time, copilot, fields, docs, links,
  history`; Ticket `overview, edit, work, time, comments, fields, docs, links,
  history`; Aufgabe `overview, edit, work, time, fields, docs, links, history`;
  Wartung `overview, fields, links, history`; Rüstzeit `overview, edit, fields,
  docs, links, history`.
- `workPageActs(b) pageActs` – Gruppen in dieser Reihenfolge:
  - **Neu:** Störung melden / Ticket anlegen / Aufgabe anlegen (`create`, Arg Art);
    Wartung: Einzelauftrag, Neuer Plan, Neuer Rundgang (Href); Rüstzeit: Rüstzeit
    anlegen (`/setup/new`). Ohne Recht `Why`.
  - **Bearbeiten:** aus `b.Work.Rec`; ohne gewählten Vorgang alle Tasten mit `Why`
    „Erst links einen Vorgang wählen.“. Fertigstellen mit `DoLabel`/`DoIcon` der
    Art (Störung „Beheben“, Ticket „Abschließen“, Aufgabe „Erledigen“, Wartung
    „Durchführen“) und `Primary`; Rüstzeit „Beenden“ als `Post` auf `k.DoURL(id)`.
  - **Vorgang:** je `workTab` eine Taste (`rec-tab`, Arg Key); ohne Vorgang alle mit
    `Why` „Erst links einen Vorgang wählen.“; der aktive Reiter wird im Browser
    markiert (A2).
  - **Ansichten:** Liste (`Base?tab=items`), Dashboard, Board, Zusatzreiter
    (`Extra`), Regeln & Einstellungen; `On` am aktuellen (`Tab`/`ExtraActive`; auf
    Detailseiten „Liste“).
  - **Liste** (nur Reiter items): `listBandGroup(b, exportHref)` – Exportieren
    (`Base?…&export=csv` mit den Filtern der Seite; Archiv: `Why`), Drucken
    (`list-print`), Spalten (`list-cols`). Auf Detailseiten fehlt die Gruppe (dort
    gibt es keine Liste).
  - `Start`: auf Detailseiten Fertigstellen bzw. Beenden (wie Dashboard
    „Bearbeiten“).
  - `View` (Gruppe *Ansicht*): Menü „Baum“ mit „Vollständig“ und „Nur Anlagen“
    (`tree-mode`, Arg `full|plant`, `On` am aktuellen; Systembenutzer: `Why` „Am
    Terminal gilt die Vorgabe.“) – nur mit `b.Work.Tree`.
- `ribbonFor` (Rückfall): hat `b.Work != nil` und kein Bereichsreiter `Page`, wird
  ein Seitenreiter `{Key: "seite", Label: tr(Plural), Page: true, Selected: true,
  Groups: pa.Band}` hinter den Bänden angehängt.
- Texte mit `tr(b.Lang, "…")`; Beschriftungen aus `workKind` (`DoLabel`, `Plural`,
  `Items`) sind Variablen → in A7 von Hand in die Kataloge.
- `page_templates.go`: Zweck von `tplListe` ergänzen um „im neuen Rahmen mit dem
  Baum links“; Register selbst bleibt (Seiten bleiben „Liste“/„Detail“,
  `TestEveryPageExactlyOneTemplate` unverändert).

**Tests (`work_ribbon_test.go`):** `TestWorkRibbonGroups` (alle fünf Arten:
Reihenfolge Neu, Bearbeiten, Vorgang, Ansichten), `TestWorkRibbonDisabledWithoutSelection`
(jede Taste vorhanden, `Why` gesetzt), `TestWorkRibbonWhyFromRec`,
`TestWorkRibbonViewsOn`, `TestWorkRibbonSetup` (keine Zeit, kein Material, Beenden
als Post, Auswertung in *Ansichten*), `TestWorkRibbonMaintenanceExtras`,
`TestWorkRibbonTreeModeMenu`, `TestWorkRibbonListGroup` (Exportieren, Drucken,
Spalten in der Liste; Archiv: Export grau; Detail: keine Gruppe *Liste*),
`TestWorkRibbonFallbackTab` (ohne passenden Bereichsreiter trotzdem Band mit
*Bearbeiten*), `TestWorkRibbonOnlyWithWork` (Wartungsplan-Seite mit `Page
"maintenance"` ohne `Work` → altes Verhalten). (`TestWorkDetailTabsMatchTemplates`
steht jetzt in A1.)

---

### A5 – Rahmen-Layout und Baum-Oberfläche

**Abhängig von A1 (Feldnamen), Texte aus A2.** **Dateien:**
`web/templates/frame.gohtml`, neu `web/templates/widgets/work_tree.gohtml`, neu
`web/static/ui/worktree.css`, neu `web/static/ui/pdh-tree.js`, neu
`internal/web/work_tree_render_test.go`.

- `frame.gohtml`: `<link rel="stylesheet" href="{{uiURL "worktree.css"}}">` nach
  `frame.css`; in `<main>`:
  `{{if and .Work .Work.Tree}}<div class="wt" data-wt-kind="{{.Work.Kind.Key}}"
  data-wt-view="{{.Work.Tree.View}}">{{template "work-tree" .Work.Tree}}<div
  class="wt-grip" data-wt-grip role="separator" aria-orientation="vertical"
  tabindex="0" aria-label="…"></div><div class="wt-main" data-block="detail">{{if ne
  .Work.Tree.View "tree"}}<a class="wt-back" href="{{.Work.Tree.BackURL}}">‹ …</a>{{end}}{{template
  "content" .}}</div></div>{{else}}{{template "content" .}}{{end}}`;
  `<script src="{{uiURL "pdh-tree.js"}}">` nach `pdh-frame.js`.
- `widgets/work_tree.gohtml`:
  - `work-tree`: `<aside class="wt-tree" data-block="tree" aria-label="…">` mit Kopf
    (Ansicht-Auswahl `<select class="form-input wt-chip" data-wt-chip>` – Optionen
    „Alle offenen (12)“ …, Wert = Chip-Adresse; Zusammenfassung `Summary`;
    Knopf `data-wt-collapse` für 761–1100 px), Suchformular
    `<form class="wt-search" method="get" action="{{.Base}}">` (hidden `tab=items`,
    `chip`, `infra`; `<input type="search" name="q" data-wt-filter
    placeholder="{{t "In der Liste suchen"}}">`), Hinweis `SelHint`, dann
    `<ul class="wt-root" role="tree" aria-label="…">` mit „Alle Anlagen“
    (`ListURL`, Anzahl `Total`), `{{range .Nodes}}{{template "work-tree-node" .}}`,
    `NoInfra` am Ende.
  - `work-tree-node` (rekursiv): `<li role="treeitem" aria-level aria-expanded
    data-wt-node="{{.ID}}" tabindex="-1">` mit `.wt-row` (Pfeil, Symbol, Name,
    `small` = `Sub`, `b.wt-n` = Anzahl, Link `URL` → Liste des Knotens, Tooltip
    `Path`), `<ul role="group">` mit Kindern und Blättern
    `<li role="treeitem" class="wt-leaf" aria-selected data-wt-leaf>` (Punkt
    `act-dot {{.Dot}}` nur mit Priorität, Titel, Status-Badge, `mt-red` bei
    überfällig, Link `URL`), danach „weitere N in der Liste“.
  - Keine Farben in der Vorlage, nur Klassen.
- `worktree.css` (nur Werte aus `tokens.css`, keine festen Farben):
  `.frame-main .main:has(> .wt){overflow:hidden;padding:0}` (mit `.frame-main`,
  damit die Regel `.frame-main .main{overflow:auto}` aus `frame.css` sicher
  unterliegt); `html.pdh-embedded .wt-tree,html.pdh-embedded .wt-grip{display:none}`
  und `html.pdh-embedded .wt{display:block}`; `.wt{height:100%;display:grid;
  grid-template-columns:var(--wt-w,300px) 6px minmax(0,1fr);grid-template-areas:"tree
  grip main"}`; `--wt-w` zwischen 240 und 480 px; `.wt-tree`, `.wt-main`
  je `overflow:auto`; `.wt-main` mit dem Innenabstand von `.main`; Zeilen 32 px,
  Berührung 44 px (`html[data-density]`/Dichte wie Menüband); Markierung
  `.on`/`[aria-selected="true"]` mit `--accent`; Fokus-Ring. Baum-Modus im Inhalt:
  `.wt-main .rec-tabs{display:none}`, `.wt .wa-split{display:block}`,
  `.wt .wa-tree,.wt .wa-peek,.wt .kvp-chips{display:none}`, `.wt-tabsel` (Auswahl
  „Reiter ▾“). 761–1100 px: `.wt.wt-collapsed` → Baum 0 px, Knopf zum Aufklappen.
  ≤ 760 px: eine Spalte; `[data-wt-view="tree"] .wt-main`, `[data-wt-view="list"]
  .wt-tree`, `[data-wt-view="detail"] .wt-tree`, `.wt-grip` aus; `.wt-back` nur
  hier. `@media print{.wt-tree,.wt-grip,.wt-back{display:none}.wt{display:block}}`.
  Fiori- und Fluent-Variante nur über Variablen (`--r-*`, `--shadow-card`).
- `pdh-tree.js` (keine Vorlagen-Syntax, Texte über `pdhT`):
  - Tastatur wie Explorer: ↑/↓ nächste sichtbare Zeile, → aufklappen bzw. erstes
    Kind, ← zuklappen bzw. Eltern, Pos1/Ende, Enter/Leertaste öffnet den Link;
    eine Zeile mit `tabindex="0"` (aktiv oder erste).
  - Auf-/Zuklappen per Pfeil und Klick auf den Pfeil; Zustand je Art in
    `sessionStorage` `pdh_wt_<art>_closed` (Liste der zugeklappten IDs) und
    `pdh_wt_<art>_scroll`; beim Laden anwenden, Pfad zum gewählten Eintrag immer
    offen, gewählten Eintrag in den sichtbaren Bereich scrollen.
  - `data-wt-chip` → `location.href = value` (mit `pdhEdit.guard`).
  - `data-wt-filter`: beim Tippen Blätter und Knoten ohne passende Blätter
    ausblenden (nur Anzeige), Enter schickt das Formular ab.
  - Griff: Ziehen und ←/→ ändern `--wt-w` (240–480 px), `localStorage`
    `pdh_wt_w`; Einklappen `pdh_wt_collapsed`. Alles in `try/catch`.
  - Reiter-Auswahl: auf Detailseiten nach `.wt-main .rec-tabs` ein
    `<label class="wt-tabsel">` mit `<select>` aus `.rec-tabs > .rec-tab[data-tab]`
    (Text samt Zahl), `change` → `recTab(value)`; folgt `pdh:rectab`.

**Tests (`work_tree_render_test.go`):** `TestFrameRendersWorkTree` (neuer Rahmen,
`fault_detail` mit `Work.Tree`: `role="tree"`, `data-wt-view="detail"`, Blatt
`aria-selected="true"`, `worktree.css`, `pdh-tree.js`), `TestFrameNoTreeWithoutWork`
(z. B. `server_config` unverändert ohne `class="wt"`), `TestWorkTreeTemplateAria`
(treeitem, `aria-expanded`, `aria-level`, Gruppe), `TestTreeJSKeys` (Text von
`pdh-tree.js` enthält ArrowUp/Down/Left/Right, Home/End, `sessionStorage`,
`pdh_wt_w`, `pdh:rectab`), `TestWorktreeCSSTokensOnly` (keine Farbwerte, alle
Breakpoints 760/1100, Regel für `pdh-embedded`), `TestWorkTreeNoHeading` (Baum ohne
`<h1>`–`<h3>`, Entwurf 2 „Keine Überschrift“), `TestWorkTreeLeafLinksEscaped` (`q` mit
`&`/`"` im Blatt-Link korrekt kodiert). Weiter grün: `TestUIFilesNoTemplateSyntax`,
`TestColorLiteralsRatchet`, `TestNoExternalAssets`, `TestFrameHasWizards`.

---

### A6 – Inhaltsvorlagen im Baum-Modus

**Abhängig von A1 (Feldnamen).** **Dateien:** `web/templates/work_board.gohtml`,
`web/templates/widgets/work_board.gohtml`, `web/templates/maintenance.gohtml`,
`web/templates/fault_detail.gohtml`, `ticket_detail.gohtml`, `task_detail.gohtml`,
`maintenance_detail.gohtml`, `setup_detail.gohtml`, `web/static/ui/pdh-viewer.js`,
neu `internal/web/work_content_test.go`.

Grundregel: jede Änderung in `{{if .Work}}…{{else}}<alter Text unverändert>{{end}}`
bzw. `$.Work`, `.TreeMode` – die Goldens aus A1 müssen grün bleiben.

- `work_board.gohtml`: `mt-head` (mit `<h1>`, Zahlen, „Neu“, „Auswertung“) und
  `{{template "wa-nav" $a}}` nur ohne `.Work`; mit `.Work` nur
  `{{template "wa-notice" $a}}` (neuer Teil, die bisherige Meldungszeile aus
  `wa-nav` herausgelöst – `wa-nav` ruft ihn selbst auf, klassisch gleich).
- `maintenance.gohtml`: dasselbe für `mt-head` und `wa-nav`; die Knöpfe der Ansichten
  Pläne/Jahresplan (Jahresplan erzeugen, Fehlende Aufträge) bleiben im Inhalt.
- `widgets/work_board.gohtml`:
  - `wa-items`: mit `.TreeMode` ohne alte `wa-tree`-Spalte und ohne `wa-peek`,
    ohne Chips (`wa-chips` nicht aufrufen), im Filter ohne Suchfeld (q als
    hidden) und ohne Anlagen-Auswahl `infra-tree-picker` (infra als hidden);
    Priorität, Projekt, Kategorien, Gruppieren bleiben; `waToggleGroup` bleibt.
    Tabelle mit `.TreeMode`: `data-list-cols="work-<art>"`, `data-col` an `th`/`td`
    der abwählbaren Spalten (Zuständig, Status, Priorität, Termin; die Spalte
    Vorgang bleibt immer).
  - `wa-row`: neues Feld `T` im dict (`"T" $a.TreeMode`); mit `T` Titel-Link ohne
    `hx-get`/`hx-target` (sonst lädt der Klick in die versteckte Vorschau).
  - `wa-pane`: bei `TreeMode` und Chip „Archiv“ Archiv wie bisher.
- Detailvorlagen (alle fünf):
  - Detailkopf: mit `$.Work` `<h2 class="wt-dtitle">` statt `<h1 …>` (gleicher
    Text), Zurück-Knopf (`icon-button` back) nur ohne `$.Work` (am Handy
    übernimmt `.wt-back` aus A5).
  - Wartung: Knöpfe Bearbeiten/Löschen im `md-head` nur ohne `$.Work` (stehen im
    Band); Rüstzeit: Karte „Löschen“ und „Störmeldung ansehen“ bleiben im Inhalt.
  - Markierungen für `rec-focus`: `data-rec-field="assign"` am Feld „Zuständig“
    (Störung, Ticket, Aufgabe im Reiter Bearbeiten; Wartung im Formular
    `md-people`), `data-rec-field="status"` an der Status-Auswahl – die gibt es
    nur am Ticket (`ticket_detail.gohtml:71`). Nur Attribute – klassisch optisch gleich,
    die Goldens aus A1 dafür einmal bewusst neu schreiben und den Unterschied
    (nur diese Attribute) im Commit festhalten.
  - `work-do`-Karte (Fertigstellen/Assistent) bleibt – Assistent nie weglassen.
- `pdh-viewer.js`: `recTab` schickt nach dem Umschalten
  `document.dispatchEvent(new CustomEvent('pdh:rectab', {detail:{tab}}))`.

**Tests (`work_content_test.go`):** `TestWorkListNewFrameNoHeadNoNav` (neuer Rahmen,
Reiter items: kein `mt-head`, kein `wa-nav`, Meldung bleibt, keine zweite `<h1>` –
`<h1` genau einmal = `ft-title`), `TestWorkDetailNewFrameSingleH1` (alle fünf
Detailseiten), `TestWorkRowNoPeekInTreeMode`, `TestWorkRecFieldsMarked`,
`TestWorkListTreeModeColumns` (`data-list-cols`, `data-col`, kein
`infra-tree-picker`; klassisch ohne), `TestSetupNewKeepsHeading` (`setup_detail` mit
`IsNew` behält seine `<h1>`, kein Baum),
`TestRecTabEvent` (Text von `pdh-viewer.js`), `TestClassicWorkContentUnchanged`
(aus A1, grün). Weiter grün: `TestWorkBoardRenders`, `TestMaintenanceWorkArea`.

---

### A11 – Ersatzteile im Suchfeld (Entwurf 6.3)

**Abhängig von A1, A2 (nur zeitlich). Parallel zu A3–A6.** **Dateien:**
`internal/web/palette.go`, `internal/web/palette_test.go`.

- `paletteParts(r, q)`: Ersatzteile nach Name, Teilenummer, Hersteller-Nummer
  (höchstens `paletteAssetMax` = 10, wie die Anlagen), nur mit `inventory.view`;
  je Treffer `h.hasPermRec(r, "inventory.view", "part", id)` (Abteilung über die
  Anlage, `recordDeptSource["part"]`). Treffer-Art `part`, `href` `/inventory/<id>`,
  Hinweis = Lagerort bzw. Bestand. In `PaletteWeb` nach `paletteItems(…)` anhängen
  (Grenze `paletteMax` beachten); `paletteItems` selbst (variadisch, in Tests
  aufgerufen) bleibt unverändert.
- Tests: `TestPalettePartsNeedView` (ohne Recht keine Treffer), Integration
  `TestPalettePartsDeptScope` (Teil einer fremden Abteilung fehlt).

---

### A7 – Zusammenführen, Querschnittstests, alle Tests

**Abhängig von A3–A6, A11.** **Dateien:** neu `internal/web/work_frame_render_test.go`,
`web/i18n/en.json`, `ro.json`, `tr.json`, `mk.json` (aus A9 hierher gezogen – sonst
ist `TestI18nCatalogsComplete` beim Lauf aller Tests in A7 rot); Korrekturen in den
Dateien der vorigen Aufgaben.

- Übersetzungen für alle neuen `{{t "…"}}`, `tr(…, "…")` und `pdhT`-Texte in vier
  Sprachen (Platzhalter `%s` erhalten), dazu die Variablen-Texte aus `workKind`, die
  jetzt über `tr` laufen (`DoLabel` „Beheben“, „Abschließen“, „Erledigen“,
  „Durchführen“, „Beenden“; `Plural`, `Items`).
- `TestAttachWorkTreeRebuildsRibbon` (aus A3, braucht A4): nach `attachWorkTree` hat
  das Band der Seite die Gruppen *Neu*, *Bearbeiten*, *Vorgang*, *Ansichten*.

- Ende-zu-Ende-Render (ohne DB, Daten von Hand, über `renderFrameForTest` und
  `withUIScripts`): `TestWorkPagesFrameLayout` – je Art Liste und Detail im neuen
  Rahmen: Baum, Suchfeld im Band, Gruppen Neu/Bearbeiten/Vorgang/Ansichten, ohne
  Recht `aria-disabled` mit Grund, eine `<h1>`; `TestWorkPagesHaveWizards`
  (`id="crw"`, `id="cw"`, `window.pdhCreate`, `window.pdhComplete` auch auf den fünf
  Detailseiten); `TestWorkPagesClassicFrame` (klassisch: kein `class="wt"`, kein
  `worktree.css`, `rec-tabs` und `mt-head` da, Menüband leer wie vorher);
  `TestWorkPagesEveryButtonPresent` (je Art und Rolle „alles“ / „nichts“: dieselben
  Tasten-Schlüssel in *Neu* und *Bearbeiten*, ohne Recht alle mit
  `aria-disabled="true"` und `title` = Grund – Entwurf 7 „jede Taste vorhanden“).
- `go vet ./...`, `go vet -tags integration ./internal/web`, `go test ./...` (Git
  Bash, Labor-DB `PDH_TEST_DSN`), Integrationstests aus A3 mit `-tags integration`.
  Bekannte rote Tests laut AGENTS.md nicht diesem Paket zurechnen.

---

### A8 – Handbuch und Skizzen

**Abhängig von A7 (Texte fest).** **Dateien:** `web/templates/help.gohtml`,
`web/templates/widgets/help_figures.gohtml`.

- Kapitel `faults`, `tickets`, `tasks`, `ruestzeiten`, `maintenance`: je ein
  `.hb-howto` „So findest du einen Vorgang im Baum“ (Ansicht wählen, Knoten
  aufklappen, Vorgang antippen, Reiter oben im Band oder „Reiter ▾“) und „So
  arbeitest du am Vorgang“ (Bearbeiten im Band, graue Tasten: Tooltip nennt das
  fehlende Recht). Hinweise: Liste ist Standard, Dashboard/Board/Regeln unter
  *Ansichten*; Rüstzeiten ohne Zeit und Material; Wartung: Zeit im Assistenten,
  Jahresplan/Pläne/Rundgänge unter *Ansichten*; Archiv: Baum zeigt die offenen;
  Liste: Spalten wählen und Export im Band *Liste*; Status nur am Ticket.
- Kapitel `start`, Abschnitt `#neue-oberflaeche`: Suchfeld rechts im Menüband
  (Strg+K), Baum links auf den Vorgangsseiten, *Ansicht › Baum: Nur Anlagen |
  Vollständig*, Breite ziehen, Baum am Tablet einklappen, am Handy Baum und Detail
  als eigene Seiten. Klassische Oberfläche: unverändert.
- Kapitel `records` („Arbeiten mit Datensätzen“): Satz zu ausgegrauten Tasten.
- `help_figures.gohtml`: `hb-fig-frame` um Suchfeld in der Reiterzeile ergänzen;
  neue Skizze `hb-fig-worktree` (Baum | Detail, Band mit Gruppen) für die
  Vorgangskapitel, schematisch, Farben über Variablen.
- Kein neues Kapitel → `helpChapterIDs` unverändert; `TestHelpCoversAllPages`,
  `TestHelpChaptersMatch` grün.

---

### A9 – Änderungsprotokoll, Version, Übersetzungen, offene Punkte

**Abhängig von A7. Parallel zu A8.** **Dateien:** `CHANGELOG.md`, `VERSION`,
`AGENTS.md` (Liste der offenen Punkte). (Übersetzungen jetzt in A7.)

- `VERSION` → `0.82.98`; `CHANGELOG.md` oben `## [0.82.98] – 2026-12-0X`:
  - `### Neu`: Vorgänge links im Anlagenbaum (Störungen, Tickets, Aufgaben, Wartung,
    Rüstzeiten, neue Oberfläche); Suchfeld im Menüband; Funktionen des Vorgangs im
    Menüband, graue Tasten nennen das fehlende Recht; Reiter im Menüband und als
    Auswahl; *Ansicht › Baum: Nur Anlagen | Vollständig*.
  - `### Geändert`: Vorgangsseiten öffnen in der neuen Oberfläche mit der Liste;
    Dashboard, Board und Regeln stehen unter *Ansichten*; keine doppelte Überschrift.
  - Klassische Oberfläche ausdrücklich unverändert.
- `### Neu` zusätzlich: Spalten wählen und Export der Vorgangsliste; Ersatzteile im
  Suchfeld; die Wahl *Baum: Nur Anlagen | Vollständig* merkt sich das PDH je Benutzer.
- `TestChangelogMatchesVersion` grün.
- `AGENTS.md`: Punkt „Baum und Detail Paket 1 = 0.82.98“ mit Stand, Befunden
  (toter Lösch-Knopf am Ticket, Zeit ohne Recht am Vorgang) und Lücken (Schreibschutz
  der Felder, Spalten/Export) eintragen.

---

### A10 – Browserprüfung lokal, Schlussprüfung

**Abhängig von allem.**

- Lokaler Server gegen die Labor-Datenbank (Docker Desktop muss laufen), Edge über
  `playwright-core` (`channel: 'msedge'`) aus einem eigenen Ordner im Scratchpad;
  auf das Laden warten, nicht auf „networkidle“. Testdaten: je Art 3–5 Vorgänge an
  Gebäude/Linie/Anlage/Gerät und einer ohne Anlage; danach entfernen.
- Prüfliste je Seite (5 Listen, 5 Detailseiten, Wartung-Jahresplan): Fiori/Fluent ×
  hell/dunkel × 320, 390, 768, 1024, 1366 px × 100/120/160 %. Kein Seitenüberlauf,
  keine Konsolenfehler; Uhr und Benutzerknopf ganz sichtbar; Suchfeld (Tippen,
  Pfeile, Enter, Esc, Strg+K, Handy-Lupe); Baum per Tastatur; Breite ziehen und
  gemerkt; Tablet einklappen; Handy Baum → Liste/Detail → „‹ Zurück“; Reiter über
  Band und Auswahl, `?tab=` bleibt; graue Tasten mit Tooltip auch per Tab-Taste;
  Rolle ohne Bearbeiten-Recht (Tasten grau, Server lehnt weiter ab);
  Neu-anlegen- und Fertigstellen-Assistent öffnen; „Baum: Nur Anlagen“ (nach
  Abmelden/Anmelden in einem anderen Browser noch gesetzt); Druck; Spalten wählen und
  Export der Liste; Ersatzteil im Suchfeld finden; Detailseite eingebettet
  (`?embed=1`) ohne Baum; Rolle mit Recht nur in einer Abteilung (Tooltip nennt die
  Abteilung); beteiligte Person ohne Recht (Zuweisen bunt) und Vorgang ohne
  Zuweisung (Fertigstellen bunt).
- Klassischer Rahmen: dieselben Seiten bei 390/1366 px als Stichprobe – Aussehen
  wie vorher (Bildvergleich mit `main`).
- Schlussprüfung (Claude + Codex mit Diff im Auftrag), Befunde einarbeiten; danach
  Ablauf „Prüfung vor jedem Merge“ aus AGENTS.md (Dauerfreigabe für `main` und
  Testverbund, nie 10.10.0.202).

---

## Gegenprüfung (01.12.2026, unabhängig gegen Entwurf und Code)

Geprüft gegen den Entwurf (Abschnitte 2–10) und den Code (nur gelesen:
`work_board.go`, `perm_gate.go`, `dept_scope.go`, `completion.go`, `ribbon.go`,
`page_actions.go`, `list_block.go`, `nav_areas.go`, `palette.go`, `part_booking.go`,
`material_book.go`, `setup_pages.go`, `infra_web.go`, `asset_tree_filter.go`,
`handler.go`, `frame.gohtml`, `frame_new.gohtml`, `frame_shared.gohtml`,
`widgets/work_board.gohtml`, die fünf Detailvorlagen, `pdh-frame.js`,
`pdh-viewer.js`, `frame.css`, Tests). Die Funktions- und Dateinamen des Plans gibt es
so (u. a. `baseData` mit `b.Ribbon = ribbonFor(&b)` in `handler.go:1668`,
`workRoute`, `buildWorkArea`, `workOpenCards`, `infraFlat`, `sortByPriority`,
`recordDepartments`, `hasPermIn`, `recordInvolved`, `permLabel`, `loadDepartments`,
`isAreaAdmin`, `setupCan`/`setupBase`, `paletteActions`, `renderFrameForTest`,
`renderPage`, `PDH_GOLDEN_UPDATE`, `recTab`, `pdhComplete`, `mdToggleEdit`). Der
Ticket-Papierkorb (`hx-delete="/tickets/{id}"`) hat tatsächlich keine Route.

Änderungen am Plan:

1. **Baum-Modus je Benutzer statt Cookie** (Entscheidung B: „je Benutzer gemerkt“) –
   in `users.ui_areas` Schlüssel `tree`, Weg `/account/ui-areas`, keine Migration;
   Terminal immer vollständig. `nav_areas.go` kommt zu A3.
2. **Fremde Anlagenpfade:** `?infra=` einer Anlage ohne sichtbare Vorgänge fügt
   keinen Knoten hinzu (sonst Pfad-Leck wie bei `infraTreeRows`/`workInfraLabel`,
   Entwurf 3.4); Test `TestWorkTreeForeignInfraHidden`, Integration mit `?infra=`.
3. **Rechte-Regeln wie der Server:** Fertigstellen = `EditPerm ∨ completionInvolved`
   (wie `completionKind`), nicht `resolve ∨ recordInvolved` – die beiden
   „beteiligt“-Regeln unterscheiden sich (Ersteller; Vorgang ohne Zuweisung).
   `recordInvolved` immer mit `k.Module` (sonst trifft Wartung nie). Tests dazu.
4. **Testbarkeit:** `hasPermIn`/`permLabel` brauchen `h.rbac` (Panik mit
   `hasPermHook`) → reine Funktion `buildWorkRecActs` + Prüffunktion `can`.
5. **Status** gibt es nur am Ticket; Störung/Aufgabe zeigen die Taste grau mit Grund
   vom Server.
6. **Zeit starten** über `/time/start-web` (meldet Fehler mit Status) statt
   `/<art>/{id}/time/start` (antwortet immer 200).
7. **Suchfeld außerhalb von `role="tablist"`** (Hülle `.ribbon-head`), dadurch auch
   kein `sticky` nötig; Ersatzteile in der Suche als neue Aufgabe **A11** (Entwurf 6.3).
8. **Liste: Spalten und Export in Paket 1** (Entwurf 4 und 6.1; Baustein
   `listBandGroup`, `pdh-list.js`, `writeListCSV` vorhanden) statt Lücke.
9. **Menüband-Rückfall:** ohne passenden Bereichsreiter (z. B. nur beteiligt) eigener
   Seitenreiter, sonst kein Band und – wegen der ausgeblendeten Reiterleiste – kaum
   Bedienung.
10. **Weitere Befunde eingearbeitet:** planmäßige Wartung bzw. Vorgang außerhalb des
    Chips (`SelHint`), eingebettete Seiten ohne Baum, „Rüstzeit anlegen“ ohne Baum,
    Anlagen-Auswahl im Filter im Baum-Modus weg, Material auch mit `systemBookOK`,
    CSS-Regel mit `.frame-main` für sichere Reihenfolge.
11. **Parallelität korrigiert:** `workDetailTabs` und
    `TestWorkDetailTabsMatchTemplates` von A4 nach A1 (A3 brauchte sie, lief aber
    parallel zu A4); `TestAttachWorkTreeRebuildsRibbon` von A3 nach A7 (braucht A4);
    Übersetzungen von A9 nach A7 (sonst ist `go test ./...` in A7 rot);
    `ribbon.go` zusätzlich in A4 (nach A2, sonst fasst es keine parallele Aufgabe an).
12. **Fehlende Tests ergänzt:** fremde Anlage, `SelHint`, Zählung vor der
    50er-Grenze, Rechte ohne `rbac`, beteiligt (Ersteller/ohne Zuweisung/Betrachter),
    Export samt Abteilungsfilter, Baum-Modus je Benutzer, eingebettet, Rückfall-Reiter,
    Taste per Tab erreichbar, Suchfeld nicht in der Reiterliste, „jede Taste
    vorhanden“ je Rolle, keine Überschrift im Baum, kodierte Blatt-Links,
    `setup_detail` mit `IsNew`, Ersatzteile in der Suche.

Bewusst so gelassen (dem Anwender genannt): Handy-Schwelle 760 px statt 700 px (wie
der übrige neue Rahmen); feste Grundanordnung als CSS-Raster mit Bereichen und
`data-block` statt 12-Spalten-Raster (Anpassen kommt mit Paket 4, Entscheidung A);
Wartung ohne „Zeit starten“ (Zeit im Assistenten, sonst doppelt).

Offene Fragen an den Anwender (blockieren Paket 1 nicht, Vorgabe in Klammern):

- Toter Papierkorb am Ticket: entfernen oder echtes Löschen für den
  Bereichsadministrator `tickets.admin` bauen? (Vorgabe: im Band nicht anbieten,
  klassisch unverändert lassen, Entscheidung abwarten.)
- Löschen bei Störung, Ticket, Aufgabe gibt es im Web nicht (nur Archivieren): Taste
  grau mit Grund zeigen oder weglassen? (Vorgabe: weglassen.)
