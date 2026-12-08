# Bäume für alle Seiten und Symbole der Vorgänge – Bauplan

**Auftrag des Anwenders (07.12.2026):** „erstelle die Bäume für jedes Fenster und markiere Vorgänge mit ihren Symbolen wie in den Artefakten zu sehen ist“.

**Grundlagen:**
- Entwurf: `docs/superpowers/specs/2026-12-01-seitenaufbau-baum-detail-design.md` (Abschnitte 3–9, Entscheidungen A–E in 10)
- Bestandsaufnahme: `docs/superpowers/notes/2026-12-07-baeume-bestandsaufnahme.md` (Abschnittsnummern dort heißen hier „B 1.2“ usw.)
- Vorbilder:
  - Artefakt „PDH – Seitenaufbau Baum und Detail“ (Blätter, Symbole, Kopf des Baums)
  - Artefakt „PDH 0.90.0 – klickbare Vorschau“ (Rahmen, Listen)
  - Pläne `docs/superpowers/plans/2026-12-01-baum-detail-paket1.md`, `2026-12-02-baum-detail-paket2-material.md`
  - Plan 3a (Arbeitsordner `D:\pdh-verwaltung`): `docs/superpowers/plans/2026-12-05-baum-detail-paket3-verwaltung.md`

**Branch:** `feature/baum-detail-bereiche` (Arbeitsordner `D:\pdh-baeume`), abgezweigt von `main` mit 0.82.115. Jedes Teilpaket bekommt einen eigenen Branch ab dem dann aktuellen `main`, z. B. `feature/baum-symbole`, `feature/baum-anlagen`, und geht **einzeln** auf `main`.

**Versionen:**
- Je Teilpaket die **nächste freie Korrekturversion** beim Merge. Die Nummer bleibt hier offen.
- 3a hat vorläufig 0.82.116 und 3b 0.82.117 vorgemerkt. Wer zuerst merged, nimmt die nächste freie Nummer.

**Migrationen:** keine in Teil 1 und Teil 2. Höchste ist heute 256; 3a plant 258.

**Rechte:** kein neues Recht (Abschnitt „Rechte“).

---

## Ziel

1. **Jede Seite, die Einträge zeigt, hat im neuen Rahmen links einen Baum.**
   - Die Mitte zeigt die Liste (Standard) oder das Detail.
   - Das Menüband hat alle Funktionen; ohne Recht ist eine Taste grau und nennt den Grund.
   - Es gibt keine doppelte Überschrift.
   - Der Kopf des Baums hat eine Suche.
   - Am Handy ist der Baum eine eigene Seite.

   Ausnahmen: Seiten, bei denen ein Baum nichts ordnet (B 3.1, 3.4, 3.9, 3.10).
2. **Vorgänge tragen Symbole wie in der Vorschau:**
   - **Baum mit einer Vorgangsart** (Störungen, Tickets …): vorn das **Prioritätssymbol**.
     - Kritisch: Achteck, Fehlerfarbe
     - Hoch: Dreieck, Fehlerfarbe
     - Mittel: Strich, Warnfarbe
     - Niedrig: Pfeil nach unten, gedämpft
   - **Gemischte Arten** (Reiter „Vorgänge“ an der Anlage, später Kalender, Planer, Projekte): vorn das **Symbol der Vorgangsart**, eingefärbt nach Priorität.
   - **Blätter zweizeilig**, wenn es eine zweite Angabe gibt: Titel; darunter Kennung bzw. Zuständig und Fälligkeit, Menge, Status-Pille in drei Tönen.
3. **Je eine einzige Quelle im Code** für Art-Symbol, Prioritätssymbol und Status-Ton.
4. Der **klassische Rahmen** sieht aus wie bisher. Golden je Seite vor dem Umbau.

---

## Entscheidungen

### Aus dem Entwurf (10)

- **A** Das Raster umfasst Baum und Detail.
- **B** Der Baum ist immer vollständig; gekürzt wird nur auf Wunsch.
- **C** Erst der Umbau, dann die übrigen Pakete von „Vorlagen und Buchung“.
- **D** Ohne Recht ist eine Taste ausgegraut mit Grund; ohne Sichtrecht ist ein Bereich unsichtbar.
- **E** Das Detail kommt per Neuladen.

### Aus dem Auftrag des Auftraggebers

- Die Symbol-Regel wie im Ziel, Punkt 2 (übernommen mit F5–F7).
- Kein neues Recht, wenn es geht.
- Der Baum zeigt, was die Seite heute zeigt. Datensätze werden mit `hasPermRec` geprüft.
- Reihenfolge: Anlagen → Vorgänge-Rest (Stillstände) samt KVP und Projekten → Planung → Daten → Wissen → Material-Rest → Dienste.

---

## Festlegungen beim Planen

| Nr. | Festlegung | Grund |
|---|---|---|
| F1 | Teil 1 baut **ab `main`** und übernimmt die Baustein-Teile von `820e30b6` (3a) **wortgleich**: `treeLeaf.Icon`, `treeNode.NoCount`, `treeView.NoCounts`, `treeView.FilterLocal`, `treeAssembleInput.NoCounts`, die Zahlen-Schalter und `local` in `work_tree.gohtml`, `localOnly` in `pdh-tree.js`. Nicht übernommen werden der Einstellungs-Teil und die CSS-Zeile `.wt-leaf > .wt-row > .ti`. | Gleiche Änderung auf beiden Seiten mergt ohne Konflikt; Teil 2 braucht `NoCounts`/`FilterLocal`; kein Warten auf 3a |
| F2 | Neue Anbieter bekommen **ein allgemeines Feld** `BaseData.Side *sideFrame` und kein eigenes Feld je Seite. `SideTree()` fragt der Reihe nach Work, Stock, (Settings, People mit 3a/3b), Side. Der Anbieter liefert **Baum und Band-Gruppen**; `pageActions` nimmt sie, wenn `b.Side` gesetzt ist. | `switch b.Page` und `BaseData` wachsen sonst mit jeder Seite. Der Name `Tree` ist belegt (`InfraPageData.Tree` würde ihn überdecken), `Side` ist frei (geprüft). |
| F3 | Merge mit 3a: Konflikte in der **Blattzeile** (`work_tree.gohtml`), in `worktree.css` und in `SideTree()`. Auflösung: Blatt und CSS **aus Teil 1**, die CSS-Zeile von 3a entfällt (ersetzt durch `.wt-ic`); `SideTree()` = Vereinigung (Work, Stock, Settings, People, Side). | Die Settings-Blätter von 3a (Symbol, keine zweite Zeile) sehen im neuen Blatt aus wie in 3a |
| F4 | **Baum mit einer Art:** vorn das Prioritätssymbol. Arten **ohne Priorität** (Rüstzeit, Stillstand): vorn das **Art-Symbol, gedämpft**. | Die Zeilen bleiben bündig; kein falscher Prioritätspunkt. Heute bekommt die Rüstzeit über `priorityDot("")` einen blauen Punkt. |
| F5 | **Gemischte Arten:** Art-Symbol mit dem **Ton der Priorität, nur für offene Vorgänge**. Erledigte und archivierte bleiben gedämpft. | Die Priorität eines abgeschlossenen Vorgangs zählt nicht mehr; sonst leuchtet das Archiv rot |
| F6 | **„Geöffnet“ und Zeitbuchungen:** Art-Symbol **ohne** Prioritätston. Das ist ein begründeter Widerspruch zur Vorgabe des Auftraggebers. | „Geöffnet“ ist eine Merkliste im Browser (localStorage) und kennt die Priorität nicht; sie kann sich seit dem Öffnen geändert haben. Eine Zeitbuchung ist Vergangenheit; eine rote Färbung nach heutiger Priorität führt in die Irre. |
| F7 | **Vier Stufen statt drei:** Kritisch bekommt ein eigenes Symbol (`ti-alert-octagon`). Hoch ist das Dreieck der Vorschau (`ti-alert-triangle`), Mittel `ti-minus`, Niedrig `ti-arrow-down`. Die Form unterscheidet die Stufen, nicht nur die Farbe. Für Bildschirmleser steht der Text „Priorität: Hoch“ unsichtbar dabei (`.sr-only`). | Das PDH kennt 4 Stufen (`severityWord`); Barrierefreiheit |
| F8 | **Zweite Zeile eines Vorgangs:** Nummer, wo es eine gibt (Rüstzeit `RZ-…`, später KVP, Bestellung), dann „Zuständig“ bzw. „Ohne Zuweisung“, dann „fällig 12.12.“ bzw. „überfällig seit 03.12.“, sonst „vor 3 Tagen“. Dahinter die Status-Pille. | Störungen, Tickets, Aufgaben und Wartung haben keine Nummer (B 4.4) |
| F9 | Ein Blatt ist **zweizeilig nur mit zweiter Angabe**; sonst einzeilig wie heute (Einstellungen in 3a, Lagerorte ohne Blätter). | Zeilenhöhe 40 px statt 32 px nur wo nötig |
| F10 | **Status-Pille in Tönen aus `tokens.css`:** neutral (Offen, Erkannt, Anstehend), Akzent (In Arbeit, Analysiert, Rüsten), Warnung (Wartet, Niedrig), Fehler (Rüstzeit mit Störung, Leer, Kritisch), OK (Erledigt). Keine `b-*`-Klassen im Baum. | Vorschau: „Offen“ neutral; `b-*` haben feste Farben |
| F11 | **Knotenebenen fett nach Typ:** Gebäude und Linie 600; Anlage und Trockenkammer 500; Gerät normal. Lagerort 600, Regal 500, Fach und Platz normal. Feld `Tier` (1 = 600, 2 = 500, 0 = normal). | Vorschau: Werk/Halle/Bereich/Lager 600, Anlage 500 |
| F12 | Die gemischten Listen bekommen die Symbole **nur im neuen Rahmen** (`NewFrame`). | Klassischer Rahmen unverändert |
| F13 | Die **Symbole** von Priorität und Stillstand stehen im Register (`/admin/icons`, neue Gruppe „Priorität“, neuer Schlüssel `record.downtime`) und sind änderbar. Der **Ton** ist fest im Code. | Wie alle Symbole; die Farbe trägt Bedeutung |
| F14 | Der Filter im Baumkopf findet auch die zweite Zeile und den unsichtbaren Prioritätstext („hoch“ findet hohe Priorität). | `pdh-tree.js` filtert über `li.textContent` – das ergibt sich von selbst, wird aber getestet |
| F15 | **Anlagenbaum (Teil 2):** Vorgabe „bis Ebene 2 offen“, tiefer zu. Was der Benutzer öffnet, merkt `pdh-tree.js` (neu: `pdh_wt_<kind>_open`). | 3000 Anlagen offen sind nicht lesbar |
| F16 | **Messstellen:** Der Baum entsteht aus den sichtbaren Messstellen **vor** dem Anlagenfilter `?infra=`; die Mitte zeigt die gefilterte Tabelle. | Sonst zeigt der Baum nur den gewählten Zweig |
| F17 | Ohne Baum bleiben: Dashboard, Leitstand, Aktion-Seiten (Material buchen, Umbuchen, Inventur, Neu anlegen), Druck- und Etikettenseiten, Zuweisung, Chat, Nextcloud (externer Link). | Entwurf 9; ein Baum ordnet dort nichts |

---

## Architektur

### 1. Eine Quelle für Symbole und Töne (`internal/web/record_symbols.go`, neu)

```go
// recordKindDef: eine Vorgangsart. Module wie recordIcon/workKinds, IconKey im Register.
type recordKindDef struct {
	Module, Label, Plural, IconKey string
	HasPrio                        bool // Rüstzeit, Stillstand: false
}
var recordKindDefs = []recordKindDef{
	{"fault", "Störung", "Störungen", "record.fault", true},
	{"ticket", "Ticket", "Tickets", "record.ticket", true},
	{"task", "Aufgabe", "Aufgaben", "record.task", true},
	{"maintenance_task", "Wartung", "Wartung", "record.maintenance_task", true},
	{"setup", "Rüstzeit", "Rüstzeiten", "record.setup", false},
	{"downtime", "Stillstand", "Stillstände", "record.downtime", false},
	{"project", "Projekt", "Projekte", "record.project", true},
	{"kvp", "KVP-Vorschlag", "KVP", "record.kvp", false},
}

// prioLevel: eine Stufe – Symbol im Register (Gruppe "priority"), Ton fest.
var prioLevels = map[string]struct{ IconKey, Tone, Label string }{
	"critical": {"priority.critical", "err", "Kritisch"},
	"high":     {"priority.high", "err", "Hoch"},
	"medium":   {"priority.medium", "warn", "Mittel"},
	"low":      {"priority.low", "muted", "Niedrig"},
}

// symbol: Symbol vor einem Eintrag – Klasse, Ton, Text für Bildschirmleser.
type symbol struct{ Icon, Tone, Label string }

func prioritySymbol(lang, prio string) symbol                    // "" bzw. unbekannt → leeres symbol
func kindSymbol(lang, module, prio string, open bool) symbol     // F5: Ton nur bei open und HasPrio
func singleKindSymbol(lang, module, prio string) symbol          // F4: Priorität, sonst Art gedämpft
func statusTone(status string) string                            // F10: "", "accent", "warn", "err", "ok"
func nodeTier(group, typ string) int                             // F11: group "infra" bzw. "storage"
```

- `recordIcon(module)` bleibt in `icons.go` und bleibt die eine Quelle des Art-Symbols. `kindSymbol` ruft sie auf.
- `iconGroupsStatic` bekommt:
  - `{"record.downtime", "Stillstand", "ti-player-pause"}` in der Gruppe `record`,
  - eine neue Gruppe `{"priority", "Prioritäten", "Baum und Listen der Vorgänge", …}` mit `ti-alert-octagon`, `ti-alert-triangle`, `ti-minus`, `ti-arrow-down`.

  Alle vier Symbole gibt es in Tabler (`web/static/vendor/tabler-icons/tabler-nodes-outline.json`, geprüft). Sie kommen über `usedIconNames` von selbst in die Symbol-Stildatei.
- Die Texte („Priorität: Hoch“, „Störung, Priorität: Hoch“) laufen über `tr(lang, …)` und stehen in den Übersetzungsdateien.

### 2. Das neue Blatt (`tree_frame.go`, `work_tree.gohtml`, `worktree.css`)

```go
type treeLeaf struct {
	ID, Title, URL string
	Icon      string // Symbol vor dem Titel (F1, wortgleich zu 3a)
	IconTone  string // "", "err", "warn", "muted", "ok", "accent"
	IconLabel string // unsichtbarer Text (.sr-only), z. B. „Priorität: Hoch“
	Note      string // zweite Zeile vorn: Nummer, Zuständig, Fälligkeit
	Qty       string // zweite Zeile: Menge, z. B. „3 Stk“
	QtyLow    bool   // Menge in Fehlerfarbe
	StatusLabel, StatusTone string
	Overdue, Active bool
}
```

Entfallen: `Dot`, `PrioLabel` und `StatusClass`. Alle Erzeuger sind `work_tree.go` (`mkLeaves`) und `stock_tree.go` (`stockLeaf`, Lagerseite `treeLeaf{ID: …}`). `treeFlat` und `treeNode` bekommen `Tier int`.

Blatt-Vorlage (ersetzt die Zeile 60 von `work_tree.gohtml`):

```gohtml
{{define "work-tree-leaf"}}{{$two := or .Note .Qty .StatusLabel}}
<li role="treeitem" class="wt-leaf{{if .Active}} on{{end}}" aria-selected="{{if .Active}}true{{else}}false{{end}}" data-wt-leaf="{{.ID}}" tabindex="-1">
  <a class="wt-row{{if $two}} wt-two{{end}}" href="{{.URL}}" tabindex="-1" title="{{.Title}}">{{with .Icon}}<i class="ti {{.}} wt-ic{{with $.IconTone}} tone-{{.}}{{end}}" aria-hidden="true"></i>{{end}}{{with .IconLabel}}<span class="sr-only">{{.}}</span>{{end}}<span class="wt-lc"><span class="wt-lt{{if .Overdue}} wt-late{{end}}">{{.Title}}</span>{{if $two}}<span class="wt-l2">{{with .Note}}<small class="wt-note">{{.}}</small>{{end}}{{with .Qty}}<small class="wt-qty{{if $.QtyLow}} low{{end}}">{{.}}</small>{{end}}{{if .StatusLabel}}<span class="wt-pill{{with .StatusTone}} tone-{{.}}{{end}}">{{.StatusLabel}}</span>{{end}}</span>{{end}}</span></a>
</li>
{{end}}
```

CSS (nur Werte aus `tokens.css`, ersetzt `.wt-leaf .act-dot`, `.wt-leaf .badge` und `.wt-note` aus Paket 2):

```css
.wt-row.wt-two{min-height:40px;padding-top:var(--sp-1);padding-bottom:var(--sp-1)}
.wt-ic{flex:none;color:var(--muted)}
.wt-ic.tone-err{color:var(--err)}.wt-ic.tone-warn{color:var(--warn)}.wt-ic.tone-ok{color:var(--ok)}.wt-ic.tone-accent{color:var(--accent)}
.wt-lc{flex:1;min-width:0;display:flex;flex-direction:column}
.wt-lt.wt-late{color:var(--err)}
.wt-l2{display:flex;align-items:center;gap:var(--sp-2);min-width:0}
.wt-note{flex:0 1 auto;min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;font-size:var(--fs-xs);color:var(--muted);font-variant-numeric:tabular-nums}
.wt-qty{flex:none;font-size:var(--fs-xs);color:var(--muted);font-variant-numeric:tabular-nums}.wt-qty.low{color:var(--err);font-weight:600}
.wt-pill{flex:none;margin-left:auto;padding:0 var(--sp-2);border-radius:var(--r-m);font-size:var(--fs-xs);line-height:18px;background:var(--bg2);color:var(--text)}
.wt-pill.tone-accent{background:var(--info-soft);color:var(--accent)}.wt-pill.tone-warn{background:var(--warn-soft);color:var(--warn)}
.wt-pill.tone-err{background:var(--err-soft);color:var(--err)}.wt-pill.tone-ok{background:var(--ok-soft);color:var(--ok)}
.wt-node.wt-t1 > .wt-row .wt-name > span{font-weight:600}.wt-node.wt-t2 > .wt-row .wt-name > span{font-weight:500}
@media (pointer:coarse){.wt-row.wt-two{min-height:48px}}
```

Alle genutzten Werte gibt es in `tokens.css` (geprüft: `--r-s`, `--r-m`, `--info-soft`, `--warn-soft`, `--err-soft`, `--ok-soft`). Ein ausgewähltes Blatt (`aria-selected`) behält seinen Hintergrund; die Pille behält ihren Ton.

### 3. Allgemeines Seitenfeld (ab Teil 2, `handler.go`, `side_frame.go` neu)

```go
// sideFrame: Baum links für Seiten ohne eigenes Rahmen-Feld (F2).
type sideFrame struct {
	Tree *treeView
	Acts *pageActs // Menüband der Seite ("" = wie bisher über pageActions)
}
// attachSide hängt Baum und Band an – nur im neuen Rahmen, nie bei ?embed=1, nie am
// Terminal des Systembenutzers; danach b.Ribbon = ribbonFor(b).
func (h *Handler) attachSide(r *http.Request, b *BaseData, tv *treeView, acts *pageActs)
```

- `SideTree()` liefert nach Work und Stock `b.Side.Tree`.
- `pageActions(b)` gibt zuerst `*b.Side.Acts` zurück, wenn gesetzt.
- Inhaltsvorlagen fragen `{{if not .Side}}` um die eigene `<h1>`, die eigene Suche und den eigenen Baum.

### 4. Muster je neuer Baum-Seite (gilt für Teil 2 bis 9)

1. **Golden zuerst:** Inhalt der Seite im klassischen Rahmen festhalten.
   - Test `TestClassic<Bereich>ContentUnchanged`, Muster `stock_classic_test.go:116`.
   - Goldens unter `internal/web/testdata/classic_<bereich>_<seite>.golden`, je Seite mehrere Fälle (leer, mit Daten, mit Filter, je Reiter).
   - **Eigener Commit vor jeder Änderung.**
2. **Anbieter `<bereich>_tree.go`** ohne Datenbank: `build<Bereich>Tree(in) *treeView` über `assembleTree`; Tests mit festen Daten (Sicht, „ohne …“, Markierung, Grenze, Symbole, Zeile 2).
3. **Laden im Handler:** dieselbe Sichtregel wie die Liste (wörtlich dieselbe Funktion, kein zweiter Filter). Ein Fehler beim Laden heißt „nichts sichtbar“, nie „alles“.
4. **Anbinden:** `h.attachSide(r, &data.BaseData, tv, acts)` nach `baseData`; in der Vorlage `{{if not .Side}}` um `<h1>`, Suche und den alten Baum.
5. **Menüband `<bereich>_ribbon.go`:**
   - Gruppen *Neu*, *<Eintrag>*, *Reiter*, *Ansichten*, *Liste* (`listBandGroup` wo es eine Liste gibt).
   - Jede Taste prüft wie der Server (`hasPermRec` am Datensatz); ohne Recht `Disabled` mit `Why`.
   - Test `Test<Bereich>RibbonTargetsExist` (jede `Href` ist eine Route, jede `Action` hat ein Ziel im Markup).
6. **Register** `page_templates.go`: prüfen, dass Seite und Detailroute eingetragen sind (`TestEveryPageExactlyOneTemplate`, `TestDetailPrintRoutesRegistered`); fehlende Detailrouten ergänzen.
7. **Handbuch** `web/templates/help.gohtml`, Kapitel des Bereichs: „So geht's“ mit dem Baum; Skizze in `widgets/help_figures.gohtml` nachziehen.
8. **`CHANGELOG.md`/`VERSION`**, offene Punkte in `AGENTS.md`.
9. **Prüfen:**
   - `go vet ./...` und `go test ./...` in Git Bash mit der Labor-Datenbank.
   - Browser lokal: beide Rahmen, Fiori/Fluent, hell/dunkel, 320/390/768/1024/1366 px, 130/160 %; Uhr und Benutzerknopf ganz sichtbar; kein Überlauf; keine Konsolenfehler.
   - Neu-anlegen- und Fertigstellen-Assistent öffnen (`TestFrameHasWizards`).

---

## Rechte

Kein neues Recht. Der Baum zeigt nur, was die Liste der Seite zeigt, mit derselben Funktion.

| Seite | Sicht (wie heute) | Tasten |
|---|---|---|
| Vorgänge, Lager | unverändert (Paket 1/2) | unverändert |
| Infrastruktur, Anlage | `canViewInfra` (Recht in irgendeiner Abteilung, alle Anlagen – Bestand, Frage 6) | Ziehen und Bearbeiten `hasPermRec("infrastructure.edit", "infrastructure", id)`; oberste Ebene nur mit Recht überall (`infraParentAllowed`); Löschen `h.isAreaAdmin` |
| Messstellen | `energyCan(permEnergyView)` und `scopeAllowedIDs(meterRef)` | `MeterRow.CanEdit`, `CanDelete` (schon je Zeile) |
| ESPPDH | `esppdhCanSee`, `scopeAllowedIDs(esppdhRef)`, `esppdhCanInfra` je Anlage | `esppdhCan(permESPEdit, …)`, `esppdh.ota` |
| übrige Teile | Spalte „Sicht“ der Bestandsaufnahme | wie die Seite heute |

Die Vorfahren eines sichtbaren Knotens stehen mit Namen im Baum, auch wenn sie zu einer anderen Abteilung gehören. Das ist Bestand seit Paket 1 (B 5 Punkt 7). Es bleibt so und steht im Handbuch.

---

## Teilpakete im Überblick

| Teil | Inhalt | Seiten | Abhängig von | Aufwand |
|---|---|---|---|---|
| **1** | Symbole im Baum | Baum der Vorgänge und des Lagers, Reiter „Vorgänge“ an der Anlage, „Geöffnet“, Zeitbuchungen (Art-Symbol); optional Vereinheitlichung (1.9) | `main` | M (4 Tage) |
| **2** | Anlagen | Infrastruktur, Anlage, Messstellen, ESPPDH | Teil 1 | L (5 Tage) |
| 3 | Anlagen-Rest | IT-Assets, VPN, Schnellübersicht (nach Frage 5) | Teil 2 | M |
| 4 | Vorgänge-Rest | Stillstände, KVP, Projekte | Teil 2 (`Side`) | M |
| 5 | Planung | Zeitbuchungen, Planer, Kalender, Anwesenheit | 3b (Personenbaum) | L |
| 6 | Daten | Import, Export, Abgleich, Berechnete Werte, Datennetz, Statistik | Teil 2 | L |
| 7 | Wissen | Dokumente (mit den vier `?type=`-Einträgen), Vorlagen & Signaturen, Schulungen | Teil 2 | M |
| 8 | Material-Rest | Beschaffung & Einkauf (mit Rahmenverträgen), Bestellvorgänge, Hersteller & Lieferanten | Teil 2 | M |
| 9 | Dienste und Handbuch | Dienste, Handbuch (Kapitelbaum) | Teil 2 | S |

Ist 3b noch nicht auf `main`, wenn Teil 4 fertig ist, kommen Teil 6 bis 9 vor Teil 5.

---

## Teil 1 – Symbole im Baum

**Ziel:**
- Die Bäume der Vorgänge (Paket 1) und des Lagers (Paket 2) zeigen die Blätter wie die Vorschau: Symbol vorn, Titel, zweite Zeile mit Kennung bzw. Zuständig/Fälligkeit, Menge, Status-Pille.
- Die Knoten sind nach Ebene fett; der Kopf hat „Alle aufklappen“ und „Alle zuklappen“.
- Der Reiter „Vorgänge“ an der Anlage, „Geöffnet“ und die Zeitbuchungen zeigen das Art-Symbol.

Keine Migration, kein neues Recht. Der klassische Rahmen ist unverändert (bis auf Aufgabe 1.9, nur nach Freigabe).

### Aufgabe 1.1: Baustein-Teile aus 3a übernehmen (F1)

**Dateien:** `internal/web/tree_frame.go`, `web/templates/widgets/work_tree.gohtml`, `web/static/ui/pdh-tree.js`, `internal/web/tree_frame_test.go`.

**Schritte:**
1. Tests zuerst, rot:
   - `TestAssembleTreeNoCounts`: mit `NoCounts` tragen alle Knoten und „ohne …“ `NoCount`.
   - `TestTreeTemplateNoCounts`: gerendert ohne `class="wt-n"` an Wurzel und Knoten; ohne `NoCounts` mit.
   - `TestTreeFilterLocal`: `FilterLocal` ergibt `data-wt-filter="local"`; `pdh-tree.js` enthält `localOnly`, und Enter schickt bei `local` nichts ab (Zeichenkettenprüfung wie `TestTreeJSNodeFilter`).
2. Die Hunks aus `git -C D:/pdh-verwaltung show 820e30b6 -- internal/web/tree_frame.go web/templates/widgets/work_tree.gohtml web/static/ui/pdh-tree.js` **wortgleich** einspielen, auch die Blattzeile mit `{{with .Icon}}`. Aufgabe 1.4 ersetzt sie.
3. Nicht übernehmen: `handler.go`, `settings_*`, `frame.gohtml`, `stock_content_test.go` und die CSS-Zeile.

**Abnahme:** Die drei Tests sind grün, `go test ./internal/web` ist grün, die Goldens sind unverändert.

**Commit:** „Baum-Baustein: Symbol am Blatt, ohne Zahlen, Filter nur im Baum (wie Paket 3a)“

### Aufgabe 1.2: Eine Quelle für Art, Priorität und Status

**Dateien:**
- neu: `internal/web/record_symbols.go`, `internal/web/record_symbols_test.go`
- geändert: `internal/web/icons.go` (Register)

**Schritte:**
1. Tests zuerst, rot:
   - `TestPrioritySymbolsDistinct`: vier Stufen, vier verschiedene Symbole, jede mit Text und Ton aus {err, warn, muted}; `""` und unbekannte Werte ergeben ein leeres Symbol.
   - `TestRecordKindDefsComplete`: jede Art aus `workKinds`, `infraRecordKinds` und `OPENED_KINDS` (Regex über `pdh-frame.js`) hat einen Eintrag; jeder `IconKey` steht im Register; `kindSymbol(m, "", true).Icon == recordIcon(m)`.
   - `TestKindSymbolTone` (F5): offene Störung „high“ → Ton err; erledigte → muted; Rüstzeit mit beliebiger Priorität → muted.
   - `TestSingleKindSymbol` (F4): Störung „critical“ → `ti-alert-octagon`/err; Rüstzeit → `recordIcon("setup")`/muted.
   - `TestStatusToneCoversWorkStatuses`: jeder Status, den `workKinds` liefern kann (open, detected, analyzing, in_progress, pending, running, fault, resolved, closed, done, completed), hat den Ton aus F10.
   - `TestNodeTier`: building/line → 1, plant/drying_chamber → 2, device → 0; lagerort → 1, regal → 2, fach/platz → 0.
2. Bauen wie Architektur 1. `record.downtime` und die Gruppe `priority` ins Register.
3. `TestIconsUsedListComplete` muss grün bleiben (die Symbole kommen über das Register in die Stildatei).

**Abnahme:** neue Tests grün; `/admin/icons` zeigt die Gruppe „Prioritäten“ und „Stillstand“ (Render-Test der Seite: die Schlüssel kommen vor).

**Commit:** „Symbole: eine Quelle für Vorgangsart, Priorität und Status-Ton“

### Aufgabe 1.3: Felder des Blatts und der Knoten

**Dateien:** `internal/web/tree_frame.go`, `internal/web/tree_frame_test.go`.

**Schritte:**
1. Test zuerst, rot: `TestAssembleTreeCopiesTier` (`treeFlat.Tier` → `treeNode.Tier`, auch bei `Compress`: der verbleibende Knoten behält seinen eigenen Wert).
2. `treeLeaf` wie Architektur 2: `Dot`, `PrioLabel` und `StatusClass` raus, `IconTone`, `IconLabel`, `Qty`, `QtyLow`, `StatusTone` rein. `Tier` an `treeFlat` und `treeNode`.
3. Die Erzeuger vorerst nur so anpassen, dass sie übersetzen (die Inhalte kommen in 1.5/1.6).

**Abnahme:** Das Paket übersetzt. Rot sind nur die Tests, die 1.4 bis 1.6 neu schreiben (Liste in Aufgabe 1.4).

**Commit:** „Baum: Felder für Symbol, Ton, zweite Zeile und Ebene“

### Aufgabe 1.4: Blatt-Vorlage, Knotenebenen und CSS

**Dateien:** `web/templates/widgets/work_tree.gohtml`, `web/static/ui/worktree.css`, `internal/web/work_tree_render_test.go`, `internal/web/tree_frame_test.go`.

**Schritte:**
1. Tests neu schreiben, nicht abschwächen:
   - In `work_tree_render_test.go` (Zeilen 26, 114, 176, 235, 242) statt `act-dot d-red` → `wt-ic tone-err` samt `<span class="sr-only">Priorität: Hoch</span>`; statt `wt-lt mt-red` → `wt-lt wt-late`; statt `badge b-blue` → `wt-pill tone-accent`. Die CSS-Zeichenketten `.wt-note…` auf die neuen Regeln umstellen.
   - In `tree_frame_test.go` (Zeilen 335, 346, 356) gilt die erwartete Zeichenkette `<span class="wt-lt">Kugellager</span><span class="wt-l2"><small class="wt-note">A-1002</small><small class="wt-qty">3 Stk</small>…`.
   - Neu: `TestTreeLeafOneLineWithoutSecond` (F9: kein `wt-two`, kein `wt-l2`); `TestTreeNodeTierClass` (`wt-t1`/`wt-t2` an `li.wt-node`); `TestTreeCSSOnlyTokens` (keine Farbwerte in `worktree.css`; ergänzt `TestColorLiteralsRatchet`).
2. Vorlage wie Architektur 2. In `work-tree-node` die Klasse ergänzen: `class="wt-node{{if .Active}} on{{end}}{{with .Tier}} wt-t{{.}}{{end}}"`.
3. CSS wie Architektur 2; alte Regeln `.wt-leaf .act-dot`, `.wt-leaf .badge` und `.wt-row:has(> .wt-note) > .wt-lt` entfernen.
   - `.wt-note` aus Paket 2 (max. 40 % in derselben Zeile) gilt nicht mehr, weil die Notiz jetzt in Zeile 2 steht.
   - `.wt-late` ersetzt `mt-red` im Baum.

**Abnahme:** Render-Tests grün; ein Blatt ohne zweite Angabe ist byte-gleich zu einem Blatt mit Symbol aus 3a (bis auf `wt-ic`).

**Commit:** „Baum: zweizeilige Blätter mit Symbol und Status-Pille, Ebenen fett“

### Aufgabe 1.5: Vorgänge-Anbieter

**Dateien:** `internal/web/work_tree.go`, `internal/web/work_tree_test.go`.

**Schritte:**
1. Tests zuerst, rot:
   - `TestWorkLeafSymbols`: Störung „critical“ → `ti-alert-octagon`, Ton err, Text „Priorität: Kritisch“; Ticket „low“ → `ti-arrow-down`/muted; Rüstzeit → Art-Symbol gedämpft, Text „Rüstzeit“.
   - `TestWorkLeafLine2` (F8):
     - zugewiesen und fällig → „Anna Berg · fällig 12.12.“
     - ohne Zuweisung → „Ohne Zuweisung · …“
     - überfällig → „überfällig seit 03.12.“, `Overdue`
     - ohne Fälligkeit → `CreatedAgo`
   - `TestWorkLeafSetupNumber`: Titel „RZ-0012 · Werkzeugwechsel“ → Title „Werkzeugwechsel“, Note beginnt mit „RZ-0012“. Ein Titel ohne Muster bleibt ganz.
   - `TestWorkLeafStatusTone`: `in_progress` → accent, `pending` → warn, `open` → "".
   - `work_tree_test.go` Zeilen 402, 415, 418 auf `Icon`, `IconTone`, `IconLabel` umstellen.
   - `TestWorkTreeNodeTier`: Knoten aus Anlagen bekommen `nodeTier("infra", typ)`.
2. In `mkLeaves`:
   - `Icon`, `IconTone`, `IconLabel` aus `singleKindSymbol(lang, kind, c.Priority)`.
   - `Note` aus der neuen Funktion `workLeafLine2(lang, c)`.
   - `StatusTone = statusTone(c.Status)`.
   - Die Rüstzeit-Nummer per `^(RZ-\d+) · (.+)$` aus dem Titel lösen.
3. Bei den Knoten `Tier` aus dem Anlagentyp setzen (die flache Liste kennt den Typ über `InfraNodeView.Type`).
4. `workCard.PriorityDot` bleibt für Board und Karten; der Baum nutzt es nicht mehr.

**Abnahme:**
- Tests grün.
- Die Goldens `classic_work_*` sind unverändert (der Baum gehört nur zum neuen Rahmen).
- Lokal im Browser: `/faults?tab=items` zeigt Achteck, Dreieck, Strich und Pfeil; „hoch“ im Filter findet nur hohe.

**Commit:** „Vorgangsbaum: Prioritätssymbol, Zuständig und Fälligkeit in der zweiten Zeile“

### Aufgabe 1.6: Lager-Anbieter

**Dateien:** `internal/web/stock_tree.go`, `internal/web/stock_tree_test.go`, `internal/web/tree_frame_test.go`.

**Schritte:**
1. Tests zuerst, rot:
   - `TestStockLeafSymbols`: Symbol `recordIcon("part")` gedämpft; Note = Nummer; `Qty` = „3 Stk“; `QtyLow` bei Status empty, critical und low; Pille „Niedrig“ warn, „Kritisch“ und „Leer“ err, „Gesperrt“ neutral.
   - `TestStockNodeTier`.
2. `stockLeaf`: Felder wie im Test. `stockStatusBadges` wird `stockStatusPills` mit Ton statt `b-*`-Klasse; die Liste in der Mitte nutzt ihre eigenen Badges weiter (prüfen: `grep -n stockStatusBadges`, nur der Baum darf umgestellt werden).
3. Lagerseite (`HideLeaves`): unverändert ohne Blätter.

**Abnahme:** Tests grün; `classic_stock_*` unverändert.

**Commit:** „Lagerbaum: Teil mit Nummer, Menge und Status-Pille in der zweiten Zeile“

### Aufgabe 1.7: Kopf des Baums – alle auf- und zuklappen

**Dateien:** `web/templates/widgets/work_tree.gohtml`, `web/static/ui/pdh-tree.js`, `web/templates/widgets/frame_shared.gohtml` (Texte in `pdh-boot`, `"t"`-Teil), `internal/web/work_tree_render_test.go`, Übersetzungen.

**Schritte:**
1. Tests zuerst, rot:
   - `TestTreeHeadExpandCollapse`: zwei Knöpfe `data-wt-expand="all"` und `data-wt-expand="none"`, nur Symbol (`ti-chevrons-down`, `ti-chevrons-up`), `title` und `aria-label` „Alle aufklappen“/„Alle zuklappen“; nicht da, wenn der Baum keine Knoten mit Kindern hat.
   - `TestTreeJSExpandAll`: Skripttest mit Node wie `TestStocktakeScriptBehaviour`. „Alle zuklappen“ schreibt alle Knoten in `pdh_wt_<kind>_closed`, „Alle aufklappen“ leert die Liste; der Fokus bleibt im Baum.
   - `TestTreeFilterFindsLine2` (F14).
2. Knöpfe in `wt-headrow` vor `wt-fold`. In `pdh-tree.js` eine Funktion `setAll(open)`, die `aria-expanded` setzt und den Speicher schreibt.
3. Die Texte über `pdhT("…")` mit Eintrag im `pdh-boot`-Block; keine Vorlagen-Syntax in `web/static/ui/` (`TestUIFilesNoTemplateSyntax`).

**Abnahme:** Tests grün; Tastatur: Tab erreicht beide Knöpfe, Enter wirkt.

**Commit:** „Baum: alle auf- und zuklappen“

### Aufgabe 1.8: Gemischte Listen mit Art-Symbol (F5, F6, F12)

**Dateien:** `internal/web/infra_records.go`, `web/templates/widgets/infra_records.gohtml`, `web/static/ui/pdh-frame.js`, `web/templates/widgets/frame_shared.gohtml`, `internal/web/time_list.go`, `web/templates/time_list.gohtml`, Tests dazu.

**Schritte:**
1. **Reiter „Vorgänge“ an der Anlage** (`GET /infrastructure/{id}/records`):
   - Test zuerst `TestInfraRecordsKindSymbol`: im neuen Rahmen hat jede Zeile in der Spalte „Art“ `<i class="ti … wt-ic tone-…">` vor dem Text; offene mit Prioritätston, erledigte und archivierte gedämpft; im klassischen Rahmen ist das Fragment byte-gleich (Golden `classic_infra_records.golden`, **vorher** anlegen).
   - Die Abfrage liefert je Art die Priorität mit; der Ausdruck ist derselbe wie `workKinds[…].PrioExpr`, für Rüstzeit und Stillstand `''`.
   - Das Ergebnis bekommt ein Feld `Symbols bool`, das der Handler aus `NewFrame` setzt (wie `baseData`, ohne die ganze `BaseData` zu bauen).
2. **„Geöffnet“** (`pdh-frame.js:381`):
   - Test zuerst `TestOpenedKindsFromBoot`: `OPENED_KINDS` enthält keine Symbolnamen mehr; `pdh-boot` enthält `kinds` mit Symbol und Bezeichnung je Art aus `recordKindDefs`.
   - Das Skript nimmt Symbol und Text aus `PDH_BOOT.kinds`; die Adressmuster bleiben im Skript. Kein Prioritätston (F6).
3. **Zeitbuchungen** (`/time`):
   - Test zuerst `TestTimeListKindSymbol`: im neuen Rahmen steht vor dem Vorgangstitel das Art-Symbol gedämpft; Buchungen ohne Vorgang haben kein Symbol; der klassische Rahmen ist unverändert (Golden `classic_time_list.golden` vorher anlegen).
   - Welches Feld der Zeile die Art trägt, am Code von `time_list.go` nachsehen. Fehlt es, die Art aus der Abfrage mitliefern (die Abfrage kennt den Bezug schon für den Verweis).

**Abnahme:** Tests grün; im Browser Reiter „Vorgänge“ bei 390 und 1366 px ohne Überlauf (die Spalte „Art“ wird nicht breiter als heute plus 24 px).

**Commit:** „Art-Symbol in gemischten Listen: Vorgänge an der Anlage, Geöffnet, Zeitbuchungen“

### Aufgabe 1.9: Art-Symbole überall gleich (nur nach Freigabe, Frage 1)

**Dateien:**
- `internal/web/pdh_system.go:31`, `terminal_vorgaenge.go:55`, `infra_history.go:35`, `calendar_board.go:36` (nur Symbole, Farben erst Teil 5)
- `nav.go:70` (Projekte)
- `quickstart.go:128`, `work_ribbon.go:26`, `assignment_new.go:56`, `chat_actions.go:34`, `asset_info.go:73`, `dashboard_widgets.go:893`
- neu: `internal/web/record_symbols_agree_test.go`

**Schritte:**
1. Test zuerst, rot: `TestKindIconsAgree`. Er vergleicht **zur Laufzeit** das Symbol jeder Art an jeder dieser Stellen mit `recordIcon(module)` und schlägt fehl, sobald eine Stelle ein eigenes Symbol hat. Gegen eine Liste der Stellen wird nicht per Text gesucht.
2. Die festen Werte durch `recordIcon(…)` bzw. `iconClass("record.…")` ersetzen.
   - Folge: Aufgabe überall `ti-list-check` (vorher teils `ti-checkbox`), Wartung am Terminal `ti-tool` (vorher `ti-calendar-check`), Projekt im Menü und Kalender `ti-briefcase` (vorher `ti-timeline`).
   - Eine Änderung unter `/admin/icons` wirkt danach überall.
3. Betroffene Goldens bewusst neu schreiben (`PDH_GOLDEN_UPDATE=1`) und den Unterschied im Commit nennen; `TestClassicTopbarUnchanged` prüfen.

**Abnahme:** Tests grün; im Unterschied der Goldens stehen nur Symbolnamen.

**Commit:** „Ein Symbol je Vorgangsart in allen Ansichten“

### Aufgabe 1.10: Handbuch, Änderungsprotokoll, Version

**Dateien:** `web/templates/help.gohtml` (Kapitel der Vorgänge und des Lagers: Abschnitt „Der Baum links“), `web/templates/widgets/help_figures.gohtml` (Skizze des Baums), `CHANGELOG.md`, `VERSION`, `AGENTS.md` (offene Punkte), Übersetzungsdateien.

**Schritte:**
1. Im Handbuch kurz „So erkennst du die Priorität“ (vier Symbole mit Wort), „zweite Zeile“, „Alle auf-/zuklappen“.
2. In `CHANGELOG.md` unter `### Neu` bzw. `### Geändert`, ein Satz je Punkt.
3. `TestHelpChaptersMatch`, `TestChangelogMatchesVersion`.

**Commit:** „Handbuch und Änderungsprotokoll: Symbole im Baum (0.82.x)“

### Aufgabe 1.11: Prüfung und Merge

1. **Browser lokal:**
   - Vorgänge (alle fünf Arten), Ersatzteile, Lager, Lagerbewegungen, Anlage mit Reiter „Vorgänge“, Zeitbuchungen, „Geöffnet“.
   - Fiori/Fluent, hell/dunkel, 320/390/768/1024/1366 px, 130/160 %.
   - Kontrastmodus, Bildschirmleser-Text in der Zugänglichkeitsansicht, Druck (Baum aus).
2. **Schlussprüfung** durch Claude und Codex (Diff im Auftrag), Befunde beheben.
3. **Prüfung vor dem Merge** nach AGENTS.md; besonders: Ist 3a inzwischen auf `main`? Dann F3 anwenden.
4. **Merge** mit Dauerfreigabe, dann den Testverbund aktualisieren und dort im Browser prüfen.

---

## Teil 2 – Anlagen

**Ziel:** Im neuen Rahmen haben vier Seiten links den Anlagenbaum:
- **Infrastruktur** `/infrastructure`
- **Anlage** `/infrastructure/{id}`
- **Messstellen** `/energy/meters`
- **ESPPDH** `/import/esppdh` und `/import/esppdh/{id}`

Keine Migration, kein neues Recht.

| Seite | Knoten | Blätter | Mitte | Band |
|---|---|---|---|---|
| Infrastruktur | alle Anlagen (`KeepEmpty`, `NoCounts`), ziehbar | keine (die Anlage ist der Eintrag, Klick öffnet sie) | Kennzahlen, fällige Prüfungen, Kataloge | „Anlage“ ohne Auswahl |
| Anlage | wie Infrastruktur, die Anlage markiert und aufgeklappt | keine | Detail mit Reitern | „Anlage“ |
| Messstellen | Anlagen mit sichtbaren Messstellen samt Vorfahren, „Ohne Anlage“ | Messstellen | Tabelle des gewählten Knotens samt Unterknoten | „Messstelle“, *Liste* |
| ESPPDH | Anlagen mit sichtbaren Geräten samt Vorfahren | Geräte | Liste bzw. Gerät | „ESPPDH“ |

### Aufgabe 2.1: Goldens vor dem Umbau

**Dateien:** neu `internal/web/asset_classic_test.go`; neu `internal/web/testdata/classic_asset_infrastructure.golden`, `classic_asset_infra_detail.golden`, `classic_asset_energy_meters.golden`, `classic_asset_esppdh.golden`, `classic_asset_esppdh_device.golden`.

**Schritte:**
1. `TestClassicAssetContentUnchanged` nach dem Muster von `stock_classic_test.go:116`.
2. Fälle:
   - Infrastruktur: leer; mit Baum aus drei Ebenen; mit Bearbeiten-Recht (Ziehen an); mit Katalogen.
   - Anlage: Reiter overview, master, records.
   - Messstellen: mit Zeilen; mit Filter `infra`; Reiter Einstellungen.
   - ESPPDH: Liste mit zwei Geräten; Gerät.
3. Goldens mit `PDH_GOLDEN_UPDATE=1` erzeugen und **sofort committen**.

**Commit:** „Anlagen: Goldens des klassischen Rahmens vor dem Baum“

### Aufgabe 2.2: Allgemeines Seitenfeld `Side` (F2)

**Dateien:** neu `internal/web/side_frame.go`, `side_frame_test.go`; geändert `internal/web/handler.go` (`BaseData.Side`, `SideTree()`), `internal/web/page_actions.go`.

**Schritte:**
1. Tests zuerst, rot:
   - `TestSideTreeOrder`: Work vor Stock vor Side.
   - `TestAttachSideSkips`: kein Baum bei `?embed=1`, im klassischen Rahmen und am Terminal des Systembenutzers.
   - `TestAttachSideRibbon`: nach `attachSide` kommt `b.Ribbon` aus `Acts`.
   - `TestPageActionsPrefersSide`.
2. Bauen wie Architektur 3.

**Commit:** „Rahmen: allgemeiner Baum für weitere Seiten“

### Aufgabe 2.3: Anlagenbaum (`asset_tree.go`, neu)

**Dateien:** neu `internal/web/asset_tree.go`, `asset_tree_test.go`; geändert `web/static/ui/pdh-tree.js` (F15), `web/templates/widgets/work_tree.gohtml`.

**Schritte:**
1. Tests zuerst, rot:
   - `TestInfraTreeAllNodes`: alle Anlagen da, auch leere; `NoCounts`; Symbol aus `TypeIcon`; `Tier` nach Typ; `NodeURL` = `/infrastructure/{id}`.
   - `TestInfraTreeMovable`: mit `CanMove` tragen die Knoten `Movable` und `ParentID`, `MoveURL` ist `/infrastructure/`; `TopDrop` nur mit Recht überall; ohne `CanMove` ist nichts ziehbar.
   - `TestInfraTreeOpenDepth` (F15): Ebenen 1–2 offen, tiefere zu, der Pfad zur gewählten Anlage offen.
   - `TestInfraTreeSelected`: die gewählte Anlage ist `Active`.
   - `TestInfraTreeFilterNodes`: `FilterNodes` an.
   - `TestTreeJSRemembersOpened`: Skripttest; ein vorgabemäßig zugeklappter Knoten, den der Benutzer öffnet, bleibt nach Neuladen offen (`pdh_wt_<kind>_open`).
2. **Eingabe:** `[]InfraNodeView` aus `h.infraTreeViews(ctx)` (schon sortiert), dazu `Sel`, `CanMove`, `MayTop`. Keine Datenbank im Aufbau.
   - Der Kategorienfilter der Seite (`pruneInfraTree` mit `categoryFilterIDs`) gilt auch für den Baum. Es ist dieselbe Liste, die die Seite heute zeichnet.
3. **Zugeklappte Knoten:** neues Feld `treeNode.Shut bool` → `aria-expanded="false"`. `pdh-tree.js` merkt Geöffnetes zusätzlich zu Geschlossenem.

**Commit:** „Anlagenbaum: alle Anlagen, ziehbar, Ebenen 1 und 2 offen“

### Aufgabe 2.4: Infrastruktur und Anlage anbinden

**Dateien:** `internal/web/infra_web.go` (`Infrastructure`, `InfraDetail`), `web/templates/infrastructure.gohtml`, `web/templates/infra_detail.gohtml`, neu `internal/web/asset_content_test.go`.

**Schritte:**
1. Tests zuerst, rot:
   - `TestInfraNewFrameNoHeadNoTree`: im neuen Rahmen kein `<h1>` „Infrastruktur-Topologie“ und kein `#infra-tree`.
   - `TestInfraDetailSingleH1`: genau eine Überschrift, die des Rahmens.
   - `TestInfraDetailTabsMatchTemplate`: die Reiter in der Vorlage stimmen mit der Reiterliste des Bands überein (wie `TestStorageNodeTabsMatchTemplate`).
   - Golden aus 2.1 unverändert.
2. Nach `baseData` `h.attachSide(r, &data.BaseData, buildInfraTree(…), assetActs(…))`. `CanMove` = `canEditInfra`; das Ziel prüft der Server beim Ziehen ohnehin (`tree_move.go`, `treeMoveMu`). `MayTop` aus `rbac.Scope(…, "infrastructure.edit")` wie `infraParentAllowed`.
3. In den Vorlagen `{{if not .Side}}` um die `<h1>` (`infrastructure.gohtml:12`, `infra_detail.gohtml:54`) und um die Karte `#infra-tree` (`infrastructure.gohtml:125–…`). Die `.rec-tabs` bleiben; `pdh-tree.js` macht daraus die Auswahl.
4. Eingebettete Aufrufe und Fragmente unter `/infrastructure/{id}/…` bleiben ohne Baum.

**Abnahme:** Tests grün; Goldens unverändert.

**Commit:** „Infrastruktur und Anlage im neuen Rahmen mit Anlagenbaum“

### Aufgabe 2.5: Menüband „Anlage“

**Dateien:** neu `internal/web/asset_ribbon.go`, `asset_ribbon_test.go`.

**Gruppen:**
- **Neu:**
  - „Anlage“: legt unter der gewählten an bzw. auf der Übersicht oben. Grau ohne `infraParentAllowed`, Grund dessen Text.
  - „Störung“, „Ticket“, „Aufgabe“, „Wartung“ an dieser Anlage über den Neu-anlegen-Assistenten. Die Anlage wird vorbelegt, wenn der Assistent das kann (am Code von `assignment_new.go` prüfen); sonst ohne Vorbelegung. Grau ohne das jeweilige Anlege-Recht in der Abteilung der Anlage.
- **Anlage** (nur mit Auswahl):
  - Bearbeiten (`?tab=master`), Übergeordnet ändern (`?tab=master#parent`): `hasPermRec("infrastructure.edit", "infrastructure", id)`.
  - QR-Etikett (`/a/labels?ids=<id>`), Info-Seite (`/a/{id}`).
  - Löschen: nur `isAreaAdmin`, Grund „Endgültig löschen darf nur der Bereichsadministrator“.
- **Reiter:** die Reiter der Detailseite.
- **Ansichten:** Infrastruktur, Schnellübersicht, Messstellen, ESPPDH (je nur mit Sichtrecht, sonst unsichtbar – Entscheidung D).

**Tests zuerst:**
- `TestAssetRibbonTargetsExist` (Muster `TestStockRibbonTargetsExist`)
- `TestAssetRibbonGreyWithReason` (ohne Recht: `Disabled` und `Why`)
- `TestAssetRibbonNoDeleteWithoutAdmin`

**Commit:** „Menüband Anlage: Neu, Bearbeiten, Etikett, Ansichten mit Rechten“

### Aufgabe 2.6: Messstellen

**Dateien:** neu `internal/web/energy_tree.go`, `energy_tree_test.go`, `energy_ribbon.go`; geändert `internal/web/energy_meters.go`, `web/templates/energy_meters.gohtml`, `web/static/ui/` (nur wenn die Zeile markiert werden muss; sonst CSS).

**Schritte:**
1. Tests zuerst, rot:
   - `TestMeterTreeLeaves`:
     - Blatt = Messstelle; Symbol `ti-gauge` (berechnet: `ti-math-function`) gedämpft.
     - Note = Kennung · letzter Wert (`LastText`).
     - Pille „veraltet“ (warn) bei `Stale`, „Alarm“ (err) bei `ThrAlarms > 0`.
     - URL = `/energy/meters?infra=<Knoten>&open=<id>`.
   - `TestMeterTreeBeforeInfraFilter` (F16): der Baum zeigt alle sichtbaren Messstellen, auch wenn `?infra=` gesetzt ist; die Tabelle nur den Zweig.
   - `TestMeterTreeNoInfra`: Messstellen ohne Anlage unter „Ohne Anlage“.
   - `TestMeterTreeSight`: eine Messstelle außerhalb von `scopeAllowedIDs` fehlt im Baum.
   - `TestMeterOpenRowMarked`: `open=<id>` markiert die Zeile (`aria-current="true"`) und scrollt sie in Sicht.
   - `TestEnergyRibbonTargetsExist`.
2. **Im Handler:** die sichtbaren Zeilen **vor** dem Anlagenfilter festhalten. Am besten die Filterung in zwei Schritte teilen: erst Sicht, dann Filter. Der Baum bekommt den ersten Schritt. Kein zweiter Weg zur Sicht.
3. **Band „Messstelle“:**
   - Neu (`CanCreate`)
   - Bearbeiten (öffnet das vorhandene Fenster mit `EditJSON`; grau ohne `CanEdit`)
   - Fassungen (`/energy/meters/{id}/versions`), Schwellwerte (`…/thresholds`)
   - Löschen (`CanDelete`)
   - Reiter (Messstellen, Einstellungen), *Liste* (`listBandGroup`)
4. **Überlauf bei 1024 px** (Bestand, AGENTS.md 50) mit beheben. Mit Baum ist die Mitte noch schmaler; Spalten über `data-list-cols` wählbar machen wie bei den Ersatzteilen.
5. `<h1>Messstellen</h1>` (`energy_meters.gohtml:8`) und die eigene Infra-Auswahl im Filter unter `{{if not .Side}}`.

**Commit:** „Messstellen im neuen Rahmen mit Anlagenbaum“

### Aufgabe 2.7: ESPPDH

**Dateien:** neu `internal/web/esppdh_tree.go`, `esppdh_tree_test.go`, `esppdh_ribbon.go`; geändert `internal/web/esppdh.go` (`esppdhRenderList`, `EsppdhDevicePage`), `web/templates/esppdh.gohtml`, `web/templates/esppdh_device.gohtml`.

**Schritte:**
1. Tests zuerst, rot:
   - `TestEsppdhTreeLeaves`:
     - Blatt = Gerät; Symbol `ti-cpu`, Ton nach Zustand am Broker: verbunden ok, getrennt muted, Fehler err; Text „verbunden“/„getrennt“.
     - Note = `BoardLabel` · `NetLabel`.
     - Pille „Firmware veraltet“ (warn) bzw. „wird aufgespielt“ (accent) aus `OTAPending`/`OTARun`.
     - URL `/import/esppdh/{id}`.
   - `TestEsppdhTreeOnlyVisible`: der Baum nimmt genau `visible` aus `esppdhRenderList` (gleiche Sicht).
   - `TestEsppdhDeviceSelected`: auf der Geräteseite ist das Blatt `Active`.
   - `TestEsppdhRibbonTargetsExist`.
2. **Band „ESPPDH“:**
   - Neu (`CanCreate`)
   - Gerät: Bearbeiten, Firmware herunterladen, Firmware aufspielen (`esppdh.ota` am Gerät)
   - Sammelaktion „Alle veralteten aktualisieren“ (Recht überall)
   - Ansichten
3. **Register:** `/import/esppdh/{id}` in `pageExtraUses` eintragen, falls nicht da (heute fehlt es dort, geprüft). Gilt dann `TestDetailPrintRoutesRegistered`.
4. `<h1>` (`esppdh.gohtml:10`) unter `{{if not .Side}}`. `Cache-Control: no-store` bleibt.

**Commit:** „ESPPDH im neuen Rahmen mit Anlagenbaum“

### Aufgabe 2.8: Handbuch, Änderungsprotokoll, Version

- **Handbuch:** Kapitel Infrastruktur, Energiedaten, ESPPDH.
  - „So verschiebst du eine Anlage im Baum“
  - „So findest du eine Messstelle“
- **Skizzen** anpassen.
- `CHANGELOG.md`, `VERSION`, `AGENTS.md`.

**Commit:** „Handbuch und Änderungsprotokoll: Anlagen mit Baum (0.82.x)“

### Aufgabe 2.9: Prüfung und Merge

Wie 1.11. Zusätzlich:
- **Aufbauzeit messen:** `/infrastructure` mit 3000 Anlagen in der Prüfdatenbank, Ziel unter 0,3 s im Server; HTML-Größe notieren.
- **Ziehen im Baum:** Nachfrage, Rückgängig, ohne Recht nicht ziehbar.

---

## Teil 3 – Anlagen-Rest (IT-Assets, VPN, Schnellübersicht)

**IT-Assets** `/it`, Detail `/it/{id}` (`handler.go:5364` `ITPage`, `it.gohtml`):
- **Anbieter** `it_tree.go`: Knoten = Anlagen (Standort `infrastructure_id`, Migration 043) samt Vorfahren, „Ohne Standort“.
- **Blätter:** Assets.
  - Symbol aus der Kategorie (`it.*` im Register), gedämpft.
  - Note = Hostname bzw. IP · Kategorie.
  - Pille aus dem Zustand (erreichbar ok, nicht erreichbar err, unbekannt neutral), wenn die Seite ihn heute zeigt.
- **Kopf:** Auswahl der Kategorie (Chips) nach Frage 7.
- **Sicht:** genau `itVisibleIDs` (Abteilung und Beteiligte).
- **Band „IT-Asset“:** Neu, Bearbeiten, Löschen (`it.admin`), Reiter, Ansichten.
- **Goldens:** `classic_it_it`, `classic_it_detail`.
- Der Netzplan mit Uplink (AGENTS.md 34 Teil B) ist **nicht** dieser Baum.

**VPN Maschinennetz** `/vpn` (`vpn.go:351`): Knoten = Standorte/Gateways, Blätter = Geräte; Note = Adresse; Pille verbunden/getrennt. Wenig Einträge; Baum trotzdem, damit der Bereich gleich aussieht. Aufwand S.

**Schnellübersicht** `/plant-watch` (`plant_watch.go:333`), nach Frage 5:
- **Empfohlen:** Baum der Übersichten (`watchBoards`), Blätter = Übersichten, Mitte = Cockpit der gewählten.
- **Sonst:** Anlagenbaum, der die Kästen filtert.
- Vorlage bleibt Cockpit.

**Aufgaben je Seite:** wie Architektur 4. **Commits:** „IT-Assets mit Baum“, „VPN mit Baum“, „Schnellübersicht mit Baum“, dann Handbuch/Version.

## Teil 4 – Vorgänge-Rest (Stillstände, KVP, Projekte)

**Stillstände** `/downtime` (`downtime_report.go:133` `DowntimePage`, `downtime.gohtml`):
- **Baum:** Anlagen mit Stillständen im gewählten Zeitraum samt Vorfahren; Zahl = Anzahl. **Keine Blätter** (`HideLeaves`): Einzelne Stillstände wären zu viele, und die Seite ist eine Auswertung.
- Klick auf einen Knoten setzt `?infra=` (gibt es schon); die Mitte bleibt die Auswertung des Zweigs.
- Zeitraum und Arbeitszeit-Schalter wandern ins Band (Gruppe *Zeitraum*, Muster `listDateRange`).
- **Sicht:** `downtimeSees` je Abteilung.
- **Band:** Neu (Stillstand erfassen, `permDowntimeEdit`), Zeitraum, Export.
- **Golden** `classic_dt_downtime`.

**KVP** `/kvp`, Detail `/kvp/{id}` (`kvp.go:825`):
- **Anbieter** `kvp_tree.go`: Infrastruktur samt „Ohne Anlage“; Blätter = Vorschläge.
- **Symbol:** `recordIcon("kvp")` gedämpft (keine Priorität, F4).
- **Note:** `KVP-…` · Einreicher · Datum. **Pille:** Status nach `statusTone` (neue Werte von KVP dort eintragen: eingereicht neutral, in Prüfung accent, umgesetzt ok, abgelehnt muted).
- **Sicht:** `viewsAll`/`mayViewAny`, sonst eigene.
- **Band „KVP“:** Neu („Idee einreichen“), Bearbeiten, Drucken (`/kvp/{id}/print`, ohne Baum), Reiter (Do/Check/Act), Ansichten (Meine Vorschläge, Regeln & Vorlagen).
- **Goldens:** `classic_kvp_list`, `classic_kvp_detail`.

**Projekte** `/projects`, Detail `/projects/{id}` (`projects_handler.go:170`):
- **Baum:** Infrastruktur samt „Ohne Anlage“; Blätter = Projekte.
- **Symbol:** Priorität (F4); hat ein Projekt keine Priorität, dann das Art-Symbol gedämpft.
- **Note:** Verantwortlich · Ende. **Pille:** Status.
- Die Reiter nach Status werden Chips im Baumkopf.
- **Sicht:** `viewSplit`, `scopeAllowedIDs`, `categoryFilterIDs`; Detail `canViewRec`; Bearbeiten `hasPermRec("projects.edit")`.
- **Gemischte Arten** in der Detailseite (verknüpfte Vorgänge): Art-Symbol mit Ton (F5) über `kindSymbol`.
- **Goldens:** `classic_prj_list`, `classic_prj_detail`.
- Aufwand M je Seite außer Stillstände (S–M).

## Teil 5 – Planung (nach 3b)

- **Grundlage:** der Abteilungs- und Personenbaum aus 3b (`peopleFrame`). Teil 5 nutzt dessen Aufbau **ohne** eigene Kopie: Knoten = Abteilungen › Gruppen › Personen.
- **Sicht:** nur Personen, deren Daten die Seite heute zeigt.
- **Zeitbuchungen** `/time`:
  - Blätter = keine (Personen sind die Einträge); Klick filtert die Liste nach Person bzw. Abteilung.
  - Die heutige Gruppierung nach Anlage bleibt in der Mitte (*Gruppieren* im Band).
  - Steht in Start und Planung, ein Baum für beide.
- **Planer** `/planner`: Knoten wie oben; Klick zeigt die Zeilen dieser Personen. Ziehen der Termine bleibt in der Mitte.
- **Kalender** `/calendar`:
  - Knoten wie oben; Filter dept, group, user werden der Baum.
  - Einträge zeigen das Art-Symbol mit Ton (F5) aus `kindSymbol`.
  - `calKinds` verliert die festen Hex-Farben (auf `--ok`/`--warn`/`--err`/`--info`). Damit sinkt `TestColorLiteralsRatchet` für `calendar_board.go`; Baseline senken.
- **Anwesenheit** `/attendance`: Knoten wie oben, Mitte die Liste der gewählten Person bzw. Abteilung.
- **Goldens** je Seite; Aufwand M je Seite.

## Teil 6 – Daten

- **Import, Export** (`/import`, `/export`, `import_export.go:222/225`):
  - Knoten = Verbindungsart › Verbindung; Blätter keine (die Verbindung ist der Eintrag).
  - Mitte: Zuordnungen der gewählten Verbindung.
  - **Sicht:** `canConnectionRead(direction)`.
  - Eingebaute Verbindungen (ESPPDH, Berechnete Werte) stehen als eigene Knoten oben.
- **Abgleich** `/sync`, Detail `/sync/{id}`:
  - Knoten = Verbindung; Blätter = Profile.
  - Symbol `ti-arrows-exchange`, Ton nach Zustand: scharf ok, Entwurf muted, Fehler im letzten Lauf err.
  - Note = Zielart · letzter Lauf. Pille = Zustand.
  - **Sicht:** `syncCan(permSyncView, id)` je Profil.
  - Die vielen Fragmente unter `/sync/{id}/…` bleiben ohne Baum.
- **Berechnete Werte** `/import/calc`: Infrastruktur samt „Ohne Anlage“; Blätter = berechnete Werte (Note = Formel gekürzt).
- **Datennetz** `/datanet`: Knoten des Datennetzes als Baum, wenn er hierarchisch ist; sonst Liste der Knoten.
- **Statistik** `/statistics`: Ordner › Dashboards aus Grafana; Mitte Dienst.
- **Goldens** je Seite; Aufwand M (Import/Export/Abgleich), S (übrige).

## Teil 7 – Wissen

- **Dokumente** `/ms`, Detail `/ms/{id}`:
  - Knoten = Arten aus `msTypes` (handbook, process, procedure, instruction, form, policy, other) mit ihren Symbolen.
  - Blätter = Dokumente. Note = Nummer bzw. Fassung · Gültig ab. Pille = Status (Entwurf neutral, Prüfung accent, freigegeben ok, ersetzt muted, abgelehnt err).
  - Die vier Menüeinträge `?type=…` öffnen denselben Baum mit markiertem Knoten.
  - **Sicht:** `canMSView` wie heute (Frage 8).
- **Vorlagen & Signaturen** `/m365`: Knoten = Office-Vorlagen, Signaturen; Blätter = Einträge.
- **Schulungen** `/trainings`: Knoten = Kategorien; Blätter = Schulungen; Note = nächster Termin.
- **Rechtskataster** (AGENTS.md 43) wird beim Bau gleich mit `Side` gebaut.

## Teil 8 – Material-Rest

- **Beschaffung & Einkauf** `/procurement`, Rahmenverträge `/procurement/contracts/{id}`:
  - Knoten = Lieferanten; Blätter = Bedarfe bzw. Verträge (Reiter als Chips).
  - **Sicht:** `canProcurement`. Mit Frage 9 auf `hasPermRec` je Teil (bekannter Befund AGENTS.md 44).
- **Bestellvorgänge** `/purchases`: Knoten = Lieferanten; Blätter = Bestellungen; Note = `B-…` · Datum; Pille = Status.
- **Hersteller & Lieferanten** `/directory`: Knoten = Art (Hersteller, Lieferant, Dienstleister); Blätter = Firmen; Symbol `record.business_partner`.

## Teil 9 – Dienste und Handbuch

- **Dienste** `/services`: Knoten = Gruppen; Blätter = Dienste; Mitte = Dienst im Mittelrahmen.
- **Handbuch** `/help`: Knoten = Kapitel aus `helpChapterIDs`, Blätter = Abschnitte (`.hb-ch` mit `id`); `FilterLocal`. Das Inhaltsverzeichnis in der Seite nur klassisch.
- **Nextcloud** bleibt externer Link ohne Baum.

---

## Fragen an den Anwender

1. **Ein Symbol je Vorgangsart überall?** Heute hat die Aufgabe an drei Stellen `ti-checkbox` statt `ti-list-check`, die Wartung am Terminal `ti-calendar-check` statt `ti-tool` und das Projekt im Menü und Kalender `ti-timeline` statt `ti-briefcase`. Das ändert auch den klassischen Rahmen.
   **Empfehlung: ja** (Aufgabe 1.9); danach wirkt `/admin/icons` überall.
2. **Zweite Zeile ohne Nummer:** Störungen, Tickets, Aufgaben und Wartung haben keine Nummer. Reichen „Zuständig · fällig …“?
   **Empfehlung: ja.** Laufende Nummern (z. B. `ST-0001`) wären ein eigenes Paket mit Migration.
3. **Kritisch mit eigenem Symbol** (Achteck), Hoch das Dreieck der Vorschau?
   **Empfehlung: ja**, so bleiben vier Stufen unterscheidbar.
4. **„Geöffnet“ und Zeitbuchungen ohne Prioritätsfarbe** (F6)?
   **Empfehlung: ja**, weil die Priorität dort nicht feststeht bzw. nicht zählt.
5. **Schnellübersicht:** Baum der Übersichten oder Anlagenbaum?
   **Empfehlung: Übersichten**, weil die Seite nach Übersichten gegliedert ist.
6. **Anlagen nach Abteilung:** Der Infrastruktur-Baum und die Anlagenseite zeigen heute jedem mit Ansichtsrecht in irgendeiner Abteilung **alle** Anlagen.
   **Empfehlung:** Teil 2 lässt das so (der Baum zeigt, was die Seite zeigt). Danach ein kleines Paket, das Anlagen fremder Abteilungen nur noch als Pfad ohne Verweis zeigt.
7. **IT-Assets:** Baum nach Standort (Anlage) oder nach Kategorie?
   **Empfehlung:** nach Standort, Kategorie als Auswahl im Kopf.
8. **Dokumente:** Sie haben keine Abteilung; Sicht bleibt „Recht `ms.view`“?
   **Empfehlung: ja.**
9. **Beschaffung:** Mit Teil 8 die Sicht auf `hasPermRec` je Teil umstellen (bekannter Befund)?
   **Empfehlung: ja**, im selben Teil.
10. **Anlagenbaum bis Ebene 2 offen** (F15)?
    **Empfehlung: ja.**

Bis zur Antwort hängt nur Aufgabe 1.9 (Frage 1) wirklich an einer Freigabe. Alles andere baut mit der Empfehlung und lässt sich ohne Umbau ändern.

---

## Selbstprüfung

| Vorgabe | Wo erfüllt |
|---|---|
| Bäume für jedes Fenster | Teile 2–9, Liste aller Seiten in B 3; Ausnahmen mit Grund F17 |
| Vorgänge mit Symbolen wie in den Artefakten | Teil 1: Prioritätssymbol, zweizeiliges Blatt, Status-Pille in drei Tönen, Ebenen fett, alle auf-/zuklappen (B 1.3 Tabelle vollständig abgedeckt) |
| Eine Art → Prioritätssymbol; gemischt → Art-Symbol nach Priorität | F4, F5; Widerspruch nur für „Geöffnet“ und Zeitbuchungen mit Grund (F6) |
| Je eine Quelle für Art und Priorität | Architektur 1 (`record_symbols.go`, `recordIcon`, Register); Wächter `TestRecordKindDefsComplete`, `TestKindIconsAgree` |
| Teilpakete einzeln auf `main`, nächste freie Version, Handbuch/CHANGELOG/Tests | Überblick; je Teil eigene Aufgabe Handbuch/Version und Prüfung |
| Teil 1 und 2 voll, Rest ohne Rückfrage baubar | Teil 1 Aufgaben 1.1–1.11, Teil 2 Aufgaben 2.1–2.9; Teile 3–9 mit Quelle, Blättern, Sicht, Band, Goldens und Muster Architektur 4 |
| Kein neues Recht; `hasPermRec` an Datensätzen | Abschnitt Rechte; Sicht über dieselbe Funktion wie die Liste |
| Neuer Rahmen: Baum links, Liste Standard, keine doppelte Überschrift, Band grau mit Grund, Suche, Handy eigene Seite | Architektur 3 und 4; Tests „SingleH1“/„NoHead“, „RibbonGreyWithReason“; `pdh-tree.js` unverändert für Handy |
| Klassischer Rahmen Byte für Byte | Golden je Seite **vor** dem Umbau (2.1, 1.8, Muster Schritt 1); einzige bewusste Ausnahme 1.9 nach Freigabe |
| Register der Seitenvorlagen | Muster Schritt 6; ESPPDH-Detail fehlt heute dort (2.7) |
| Basis und Verwaltungs-Strang | F1, F3; B 2 mit Empfehlung |
| Farben nur aus Tokens | Architektur 2; `TestTreeCSSOnlyTokens`; Kalender-Hex in Teil 5 |
| Barrierefreiheit | F7 (Form + Text), Knöpfe mit `aria-label`, Tastatur in 1.7 |
| Gefahr „Blatt-Tests abschwächen“ | 1.4 schreibt sie auf das neue Markup um, nennt Datei und Zeile |

**Bekannte Lücken dieses Plans:**
- Das Feld der Zeitbuchung mit der Vorgangsart (1.8) und die Vorbelegung der Anlage im Neu-anlegen-Assistenten (2.5) sind nicht im Code nachgesehen. Beide Aufgaben sagen, was zu tun ist, wenn es sie nicht gibt.
