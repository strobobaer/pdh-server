# Bäume für alle Seiten und Symbole der Vorgänge – Bestandsaufnahme (07.12.2026)

Auftrag des Anwenders (07.12.2026): „erstelle die Bäume für jedes Fenster und markiere Vorgänge
mit ihren Symbolen wie in den Artefakten zu sehen ist“.

**Stand:** Arbeitsordner `D:\pdh-baeume`, Branch `feature/baum-detail-bereiche`, ab `main` mit 0.82.115.
Höchste Migration ist 256.

**Vorbilder:**
- Artefakt „PDH – Seitenaufbau Baum und Detail“ (Baum, Blätter, Symbole)
- Artefakt „PDH 0.90.0 – klickbare Vorschau“ (Rahmen, Listen, Reiter)
- Entwurf `docs/superpowers/specs/2026-12-01-seitenaufbau-baum-detail-design.md`

**Bauplan:** `docs/superpowers/plans/2026-12-07-baeume-alle-seiten.md`

---

## 1. Der Baustein heute (main, 0.82.115)

### 1.1 Teile

| Teil | Datei | Aufgabe |
|---|---|---|
| Typen und Kern | `internal/web/tree_frame.go` | `treeLeaf`, `treeNode`, `treeView`, `treeFlat`, `treeAssembleInput`, `assembleTree` – ohne Datenbank |
| Anbieter Vorgänge | `work_tree.go` (`buildWorkTree`), `work_frame.go:79` (`attachWorkTree`) | Störungen, Tickets, Aufgaben, Wartung, Rüstzeiten |
| Anbieter Lager | `stock_tree.go` (`buildStockTree`), `stock_frame.go:38` (`attachStockTree`) | Ersatzteile, Lager, Lagerbewegungen |
| Rahmen | `handler.go:169` `BaseData.SideTree()`; `web/templates/frame.gohtml` Zeilen 11, 35, 61 | `worktree.css` laden, Hülle `div.wt` (Baum, Griff, `wt-main`), `pdh-tree.js` laden |
| Vorlage | `web/templates/widgets/work_tree.gohtml` | `work-tree`, `work-tree-node`, `work-tree-leaf` |
| Bedienung | `web/static/ui/pdh-tree.js` | Auf-/Zuklappen (gemerkt in `sessionStorage` `pdh_wt_<kind>_closed`), Tastatur, Filter, Breite 240–480 px, Reiter als Auswahl, Handy ≤ 760 px |
| Ziehen | `web/static/ui/pdh-tree-drag.js` | Knoten umhängen über `data-tree-move` |
| Aussehen | `web/static/ui/worktree.css` | Raster, Zeilen 32 px (Berührung 44 px), Tablet einklappbar, Handy als eigene Seiten |
| Menüband | `page_actions.go:18` `pageActions(b)` → `workPageActs` (`work_ribbon.go`), `stockPageActs` (`stock_ribbon.go`), sonst `switch b.Page` | Gruppen, Tasten, grau mit Grund (`ribbonItem.Why`) |
| Liste | `list_block.go` | `listBandGroup`, `listGroupingGroup`, `groupRowsByInfra`, `writeListCSV`, `listDateRange` |
| Kurzansicht | `work_brief.go` (`/work/{art}/{id}/brief`), `stock_brief.go` (`/inventory/{id}/brief`) | `pdh-tree.js` tauscht die Band-Gruppen aus `template.wa-brief-ribbon` |

### 1.2 So hängt man heute eine Seite an

1. **Anbieter schreiben** (ohne Datenbank, damit er testbar bleibt):
   - die flache Knotenliste `[]treeFlat` in Baumreihenfolge (ID, ParentID, Name, Path, Sub, Icon),
   - die Blätter je Knoten `map[string][]treeLeaf`, dazu `None` für Blätter ohne Knoten.
2. **`assembleTree(treeAssembleInput{…})`** aufrufen. Wichtige Schalter:
   - `KeepEmpty`: alle Knoten zeigen, auch ohne Blätter
   - `HideLeaves`: Blätter nur zählen, nicht zeigen
   - `Movable`: Knoten lassen sich ziehen
   - `Compress`: Ketten ohne Blätter zusammenziehen
   - `LeafLimit`: Vorgabe 50 Blätter je Knoten
   - `NodeURL`: Adresse eines Knotens
   - `Mark` und `SelLeaf`: Knoten bzw. Blatt markieren
3. **`treeView` füllen:** Kind, Base, Plural, ListURL, BackURL, View, Chips, Summary. Bei Bedarf `Hidden`, `RootLabel`, `RootIcon`, `TreeLabel`, `FilterNodes`, `Multi`, `MoveURL`, `TopDrop`.
4. **Ein Feld in `BaseData`** (heute `Work` bzw. `Stock`) und einen Zweig in `SideTree()` anlegen.
5. **Im Handler nach `baseData(…)` anhängen.** Das Muster ist `attachStockTree(r, b, page, sel, lc)`:
   - im eingebetteten Aufruf (`?embed=1`) ohne Baum,
   - ein Fehler beim Laden heißt „nichts sichtbar“,
   - danach `b.Ribbon = ribbonFor(b)` neu bauen.
6. **Inhaltsvorlage anpassen:**
   - `{{if not .Stock}}` (bzw. `.Work`) um die eigene `<h1>`, die eigene Suche und den eigenen Baum,
   - `.rec-tabs` bleiben; `pdh-tree.js` macht daraus die Auswahl „Reiter“.
7. **Menüband:** eigene `…PageActs` in `pageActions` einhängen.
8. **Wächter:**
   - Golden des klassischen Rahmens vor dem Umbau (`TestClassic…ContentUnchanged`, `PDH_GOLDEN_UPDATE=1`),
   - Seitenvorlagen-Register (`page_templates.go`),
   - Handbuch (`TestHelpCoversAllPages`, `TestHelpChaptersMatch`).

### 1.3 Was gegenüber der Vorschau fehlt

| Vorschau (Artefakt „Seitenaufbau Baum und Detail“) | Heute |
|---|---|
| **Blatt zweizeilig**: Symbol, Titel; darunter Kennung, Menge, Status-Pille | einzeilig: Punkt (`act-dot`), Titel, `wt-note` höchstens 40 %, Badge |
| **Prioritätssymbol** vor dem Vorgang: Dreieck (Hoch, Fehlerfarbe), Strich (Mittel, Warnfarbe), Pfeil nach unten (Niedrig, gedämpft), mit unsichtbarem Text „Priorität …“ | farbiger Punkt `act-dot d-red/d-amber/d-blue`, nur `title` |
| **Status-Pille** in drei Tönen: In Arbeit (Akzent), Wartet (Warnung), Erledigt (OK); Offen neutral | `badge b-green/b-blue/b-amber` mit festen Farben aus `pdh.css:347–358` |
| **Teil**: Paket-Symbol, Name; darunter Nummer, „N Stück“ (rot bei zu wenig), „unter Mindest“ | Titel, Notiz „A-1002 · 3 Stk“, Status-Badge |
| **Knotenebenen fett**: Werk, Halle, Bereich, Lager, Gruppe 600; Anlage 500 | alle Knoten gleich |
| **Kopf**: Knöpfe „Alle aufklappen“, „Alle zuklappen“, „Baum einklappen“ | nur „Baum einklappen“ (`data-wt-collapse`) |
| **Zahl am Knoten** abschaltbar (Einstellungen) | immer mit Zahl (kommt mit 3a, siehe 2.) |
| **Symbol am Blatt** (Einstellungen) | gibt es nicht (kommt mit 3a, siehe 2.) |

Die Vorschau 0.90.0 zeigt das Art-Symbol nur an den geöffneten Vorgangs-Reitern (Ticket, Störung). Ihre Listenzeilen haben kein Art-Symbol. Dort stehen Titel und Kennung, Pfad, Prioritäts-Pille und Status-Pille.

---

## 2. Was der Verwaltungs-Strang am Baustein schon ändert

**Strang:** `D:\pdh-verwaltung`, Branch `feature/baum-detail-verwaltung` (Paket 3a Verwaltung, danach 3b Benutzer und Rollen).
- Merge-Basis `aedb1fa4` (main mit 0.82.112), also drei Versionen hinter `main` (0.82.115).
- 23 Commits, dazu Änderungen, die noch nicht committet sind (u. a. `handler.go`, `page_actions.go`, `ribbon.go`, `core_settings.go`, `perm_gate.go`, `settings_*.go`).
- Aufgaben 1–11 von 3a sind fertig, 12–14 offen. Vorläufige Versionen: 3a 0.82.116 (Migration 258), 3b 0.82.117.

**Baustein-Commit `820e30b6`** („Baum-Baustein: ohne Zahlen, Symbol am Blatt, Filter nur im Baum, Einstellungen als dritter Anbieter“). Danach haben zwei weitere Commits (`c69adbc4`, `5ef683fc`) die Baustein-Dateien nicht mehr berührt.

| Datei | Änderung |
|---|---|
| `tree_frame.go` | `treeLeaf.Icon string` (Symbol vor dem Titel); `treeNode.NoCount bool`; `treeView.NoCounts`, `treeView.FilterLocal`; `treeAssembleInput.NoCounts` setzt `NoCount` an allen Knoten und an „ohne …“ |
| `work_tree.gohtml` | Wurzel und Knoten ohne `wt-n`, wenn `NoCounts`/`NoCount`; Blatt: `{{with .Icon}}<i class="ti {{.}}" aria-hidden="true"></i>{{end}}` **vor** dem Punkt; Filter `data-wt-filter="local"` |
| `pdh-tree.js` | `localOnly`: Enter schickt bei `local` nichts ab |
| `worktree.css` | `.wt-leaf > .wt-row > .ti{flex:none;margin-right:var(--sp-1);color:var(--muted)}` |
| `handler.go` | `BaseData.Settings *settingsFrame`; `SideTree()` liefert Work, Stock, Settings; `attachSettingsTree` zentral in `baseData` vor `ribbonFor` |
| `frame.gohtml` | `{{with .Settings}}` lädt `pdh-settings.js` |

**3b (geplant):** `BaseData.People *peopleFrame`. Der Abteilungsbaum mit Personen (Art `people`) und der Rollenbaum (`roles`) hängen zentral nach `attachSettingsTree`.

**Settings-Blätter in 3a:** Sie tragen ein Symbol (`Icon`), haben keine zweite Zeile und keine Priorität. Sie stehen einzeilig mit Symbol, Name und ggf. „ungespeichert“.

### Empfehlung zur Basis

**Teil 1 „Symbole im Baum“ baut ab `main`. Er wartet nicht auf 3a.**

1. Teil 1 übernimmt die **Baustein-Hunks von `820e30b6` wortgleich**, ohne den Einstellungs-Teil:
   - `Icon`, `NoCount`, `NoCounts`, `FilterLocal` in `tree_frame.go`,
   - Zahlen-Schalter und `local`-Filter in der Vorlage,
   - `localOnly` in `pdh-tree.js`.

   Gleiche Änderungen auf beiden Seiten führt Git ohne Konflikt zusammen.
2. Konflikte bleiben nur in zwei Stellen, die Teil 1 bewusst weiter ändert: die **Blattzeile** in `work_tree.gohtml` und die **CSS-Zeile** `.wt-leaf > .wt-row > .ti`.
   - Auflösung beim späteren Merge von 3a: die Fassung aus Teil 1 nehmen.
   - Die Settings-Blätter von 3a fallen dann ins neue Blatt mit Symbol und ohne zweite Zeile; das sieht aus wie heute in 3a.
   - Im Bauplan steht das als Festlegung F3.
3. **Teil 2 (Anlagen)** braucht `NoCounts` und `FilterLocal`. Mit Punkt 1 sind beide schon da, er muss also nicht auf 3a warten.
4. **Planung** (Personenbaum für Zeitbuchungen, Kalender, Planer, Anwesenheit) braucht den Abteilungs- und Personenbaum aus 3b. Sie kommt erst nach dem Merge von 3b.
5. **Neue Anbieter** bekommen kein eigenes Feld in `BaseData` mehr. Es gibt **ein** allgemeines Feld `Side *sideFrame` (Name geprüft: frei; `Tree` geht nicht, weil `InfraPageData.Tree` es überdecken würde). `SideTree()` fragt der Reihe nach Work, Stock, Settings, People, Side.

---

## 3. Alle Seiten der 9 Bereiche

**Spalte „Baum“:**
- **P1/P2**: hat schon einen Baum (Paket 1 Vorgänge bzw. Paket 2 Material)
- **3a/3b**: kommt mit dem Verwaltungs-Strang
- **neu**: bekommt einen Baum in diesem Vorhaben
- **nein**: bleibt ohne Baum (Grund in „Besonderheiten“)

**Spalte „Aufwand“:** S bis 1 Tag, M 2–3 Tage, L 4 Tage und mehr, jeweils mit Tests, Handbuch und Browserprüfung.

**Spalte „Sicht“:** wie die Seite heute filtert. „Abt.“ heißt: mit Abteilungsebene je Datensatz.

### 3.1 Start

| Seite | Route · Handler · Vorlage | Baum | Quelle / Blätter | Sicht | Mitte | Aufwand | Besonderheiten |
|---|---|---|---|---|---|---|---|
| Dashboard | `/` · `Dashboard` · `dashboard.gohtml` | nein | – | Widgets je Recht | Cockpit | – | Raster aus Widgets; ein Baum nähme Platz ohne Nutzen |
| Leitstand | `/leitstand` (klassisch `/global/`) | nein | – | ohne Anmeldung | Cockpit | – | Wandbildschirm, Entwurf 9 |
| Zeitbuchungen | `/time` · `time_list.go:467` · `time_list.gohtml` | neu (Planung) | Abteilungen › Personen (3b) / Buchungen | eigene, „Zeiten aller sehen“ mit Abt. in der Abfrage | Liste (gruppiert heute nach Anlage, `groupRowsByInfra`) | M | steht in Start und Planung; ein Baum für beide |

### 3.2 Vorgänge

| Seite | Route · Handler · Vorlage | Baum | Quelle / Blätter | Sicht | Mitte | Aufwand | Besonderheiten |
|---|---|---|---|---|---|---|---|
| Störungen, Tickets, Aufgaben, Wartung, Rüstzeiten | `/faults`, `/tickets`, `/tasks`, `/maintenance`, `/setup` · `work_*.go` | P1 | Infrastruktur / offene Vorgänge | `hasPermRec` je Vorgang | Liste mit Kurzansicht | Teil 1: Symbole | Zeile 2 ohne Nummer (siehe 4.4) |
| Stillstände | `/downtime` · `downtime_report.go:133` `DowntimePage` · `downtime.gohtml` | neu | Infrastruktur / – (Knoten = Anlagen mit Stillständen im Zeitraum, Zahl = Anzahl) | `setupCan(permDowntimeView/Edit)`, `downtimeSees` je Abteilung | Auswertung, gefiltert über `?infra=` | M | ist eine Auswertung, keine Liste; Blätter wären einzelne Stillstände (zu viele) → nur Knoten mit Zahl |
| KVP | `/kvp` · `kvp.go:825` · `kvp.gohtml` | neu | Infrastruktur + „Ohne Anlage“ / Vorschläge | `viewsAll` / `mayViewAny`, sonst eigene | Liste, Detail `/kvp/{id}` | M | Nummer `KVP-…` → Zeile 2; Druck `/kvp/{id}/print` ohne Baum |
| Projekte | `/projects` · `projects_handler.go:170` · `projects.gohtml` | neu | Infrastruktur + „Ohne Anlage“ / Projekte | `viewsAll`, `viewSplit`, `scopeAllowedIDs`, `categoryFilterIDs`; Detail `canViewRec` | Liste mit Reitern nach Status, Detail `/projects/{id}` | M | Menüsymbol `ti-timeline`, Register `record.project` = `ti-briefcase` (siehe 4.3) |

### 3.3 Anlagen

| Seite | Route · Handler · Vorlage | Baum | Quelle / Blätter | Sicht | Mitte | Aufwand | Besonderheiten |
|---|---|---|---|---|---|---|---|
| Infrastruktur | `/infrastructure` · `infra_web.go:174` `Infrastructure` · `infrastructure.gohtml` | neu (Teil 2) | Infrastruktur / – (Knoten = Anlagen, ziehbar) | `canViewInfra` = Recht in **irgendeiner** Abteilung; Baum zeigt **alle** Anlagen | Kennzahlen, fällige Prüfungen, Kataloge (Meldetexte, Rüsttasten, Stillstandsgründe) | M | eigene `<h1>` „Infrastruktur-Topologie“ (Zeile 12) und eigener Baum `#infra-tree` (Zeile 125) mit `data-tree-move` – im neuen Rahmen weg; Verschieben `POST /infrastructure/{id}/move` (`tree_move.go`, `treeMoveMu`) |
| Anlage (Detail) | `/infrastructure/{id}` · `infra_web.go:351` `InfraDetail` · `infra_detail.gohtml` (820 Zeilen) | neu (Teil 2) | wie Infrastruktur, Anlage markiert | `canViewInfra` (prüft **keine** Abteilung der Anlage) | Detail mit 17 Reitern (`.rec-tabs`) | M | `<h1>` Zeile 54; Reiter „Vorgänge“ = gemischte Liste (Teil 1) |
| Schnellübersicht | `/plant-watch` · `plant_watch.go:333` · `plant_watch.gohtml` | Frage | Übersichten (`watchBoards`) oder Infrastruktur | `canViewInfra` | Cockpit mit Kästen | S | ist ein Cockpit; Baum der Übersichten wäre nützlicher als Anlagen (Frage im Plan) |
| Messstellen | `/energy/meters` · `energy_meters.go:168` `EnergyMetersPage` · `energy_meters.gohtml` | neu (Teil 2) | Infrastruktur + „Ohne Anlage“ / Messstellen | `energyCan(permEnergyView)`, `scopeAllowedIDs(meterRef)` | Tabelle mit Filter `?infra=` (gibt es schon: `MeterFilterView.Infra`) | M | keine eigene Detailseite, nur Fenster „Bearbeiten“, `/energy/meters/{id}/versions`, `…/thresholds`; Reiter „Einstellungen“ (`?tab=`); läuft bei 1024 px waagrecht über (Bestand, AGENTS.md Punkt 50) |
| ESPPDH | `/import/esppdh` · `esppdh.go:417` `EsppdhPage` · `esppdh.gohtml` (69 Zeilen); Detail `/import/esppdh/{id}` (`esppdh_device`) | neu (Teil 2) | Infrastruktur / Geräte | `esppdhCanSee`; Liste: `scopeAllowedIDs(esppdhRef)` und `esppdhCanInfra` je Anlage | Liste, Detail | S | `esppdh_devices.infrastructure_id NOT NULL` → kein „Ohne Anlage“; `Cache-Control: no-store` |
| IT-Assets | `/it` · `handler.go:5364` `ITPage` · `it.gohtml`; Detail `/it/{id}` | neu (Teil 3) | Infrastruktur (Standort) oder Kategorie / Assets | `canViewITPage`, `itVisibleIDs` (`it_perm.go`, Abt. und Beteiligte) | Liste, Detail | M | Netzplan (Uplink) ist Teil B von Punkt 34, nicht dieser Baum |
| VPN Maschinennetz | `/vpn` · `vpn.go:351` | neu (Teil 3) | Standorte/Gateways / Geräte | VPN-Rechte | Liste | S | wenige Einträge; Baum lohnt nur mit Gruppen |

### 3.4 Material

| Seite | Route · Handler · Vorlage | Baum | Quelle / Blätter | Sicht | Mitte | Aufwand | Besonderheiten |
|---|---|---|---|---|---|---|---|
| Ersatzteile, Lager, Lagerbewegungen | `/inventory`, `/storage`, `/inventory/movements` | P2 | Lagerorte / Teile | `hasPermRec`, `stockscope.Sight` | Liste, Detail, Kurzansicht | Teil 1: Symbole | Regal: Register `ti-stack-2`, Lagerort-Seite `ti-layout-rows` (`storage_detail.go:17`) |
| Material buchen, Umbuchen, Inventur | `/inventory/book`, `/inventory/transfer`, `/inventory/stocktake` | nein | – | `inventory.book` u. a. | Aktion | – | Aktion-Seiten, Entwurf 9 |
| Beschaffung & Einkauf | `/procurement` · `procurement.go:142`; Rahmenverträge `/procurement/contracts/{id}` | neu (Teil 8) | Lieferanten / Bedarfe bzw. Verträge | `canProcurement` (nur `hasPerm`, AGENTS.md 44) | Liste | M | Bestandslücke: kein `hasPermRec` |
| Bestellvorgänge | `/purchases` · `purchases.go:345` | neu (Teil 8) | Lieferanten / Bestellungen | `canPurchaseView` | Liste, Detail | M | Nummer `B-…` → Zeile 2 |
| Hersteller & Lieferanten | `/directory` · `partners.go:91` | neu (Teil 8) | Art (Hersteller, Lieferant, Dienstleister) / Firmen | `canViewPartners` | Liste, Detail | S | |

### 3.5 Planung

| Seite | Route · Handler · Vorlage | Baum | Quelle / Blätter | Sicht | Mitte | Aufwand | Besonderheiten |
|---|---|---|---|---|---|---|---|
| Zeitbuchungen | `/time` | neu (Teil 5) | Abteilungen › Personen (3b) | wie 3.1 | Liste | M | gemischte Arten: Art-Symbol (Teil 1) |
| Planer | `/planner` · `planner.go:223` | neu (Teil 5) | Abteilungen › Gruppen › Personen | `canPlannerView` | Planung | M | Ziehen von Terminen bleibt in der Mitte |
| Kalender | `/calendar` · `calendar_board.go:128` `buildCalendar` | neu (Teil 5) | Abteilungen › Gruppen › Personen | Filter dept, group, user | Planung | M | `calKinds` (`calendar_board.go:36`) mit eigenen Symbolen und **festen Hex-Farben** |
| Anwesenheit & Arbeitszeit | `/attendance` · `attendance.go:440` | neu (Teil 5) | Abteilungen › Personen | eigene bzw. Leitung | Liste | S | |
| Jahresplan | Reiter von `/maintenance` | nein | – | – | – | – | keine eigene Route |

### 3.6 Wissen

| Seite | Route · Handler · Vorlage | Baum | Quelle / Blätter | Sicht | Mitte | Aufwand | Besonderheiten |
|---|---|---|---|---|---|---|---|
| Dokumente (und die vier Menüeinträge `?type=`) | `/ms` · `ms.go:283`; Detail `/ms/{id}` | neu (Teil 7) | Arten aus `msTypes` (handbook, process, procedure, instruction, form, policy, other) / Dokumente | `canMSView` = `hasPerm("ms.view")` (ohne Abt.) | Liste, Detail | M | Status draft/review/released/superseded/rejected → Pille; die vier Menüeinträge werden Knoten desselben Baums |
| Vorlagen & Signaturen | `/m365` · `m365_templates.go:101` | neu (Teil 7) | Art (Office-Vorlage, Signatur) / Vorlagen | `templates.*` | Liste | S | |
| Schulungen | `/trainings` · `trainings.go:547` | neu (Teil 7) | Kategorien / Schulungen | `canManageTrainings` | Liste | S | |
| Handbuch | `/help` · `help.go:96` | neu (Teil 9) | Kapitel aus `helpChapterIDs` | alle | Detail | S | heute Inhaltsverzeichnis in der Seite |
| Rechtskataster | – | – | – | `legal.*` | – | – | AGENTS.md 43, noch nicht gebaut; wird gleich als Baum-Seite gebaut |

### 3.7 Daten

| Seite | Route · Handler · Vorlage | Baum | Quelle / Blätter | Sicht | Mitte | Aufwand | Besonderheiten |
|---|---|---|---|---|---|---|---|
| Statistik | `/statistics` · `grafana.go:136` | neu (Teil 6) | Ordner / Dashboards | `canStatistics` | Dienst (Grafana) | S | Mittelrahmen mit Grafana |
| Import | `/import` · `import_export.go:222` | neu (Teil 6) | Verbindungsart › Verbindung / Zuordnungen | `canConnectionRead/Write/Execute("import")` | Tabelle | M | ESPPDH und Berechnete Werte sind eingebaute Verbindungen |
| Export | `/export` · `import_export.go:225` | neu (Teil 6) | wie Import | `canConnectionRead(… "export")` | Tabelle | M | |
| Abgleich | `/sync` · `sync_pages.go:340`; Detail `/sync/{id}` | neu (Teil 6) | Verbindung / Profile | `syncCan(permSyncView, id)` je Profil | Tabelle, Detail | M | viele Fragmente unter `/sync/{id}/…` |
| Berechnete Werte | `/import/calc` · `calc_values.go:228` | neu (Teil 6) | Infrastruktur / berechnete Werte | Import-Rechte | Tabelle | S | |
| Datennetz | `/datanet` · `datanet_pages.go:581` | neu (Teil 6) | Knoten des Datennetzes | `dataNetCan` | Liste | S | |

### 3.8 Verwaltung

22 Einträge: Benutzer, Abteilungen & Gruppen, Organigramm, Rollen & Rechte, Core-Einstellungen, Server-Einstellungen, Netzwerk, Datensicherung, Bereinigung, Drucker, App-Geräte, Kiosk-Terminals, Leitstände, Infobildschirm, Kostenstellen, Kategorien, Feldsätze, Symbole, Gestaltung, Seitenaufbau, Dienste verwalten, KI-Zugang u. a.

**Abgedeckt durch 3a** (Einstellbaum mit allen Einstellseiten als Blättern) **und 3b** (Abteilungen › Personen, Rollen). Hier nichts Eigenes; die eigenen Speichern-Knöpfe dieser Seiten bleiben bis Paket 5 (Festlegung F8 von 3a).

### 3.9 Dienste

| Seite | Route · Handler · Vorlage | Baum | Quelle / Blätter | Sicht | Mitte | Aufwand | Besonderheiten |
|---|---|---|---|---|---|---|---|
| Dienste | `/services` · `services.go:211` | neu (Teil 9) | Gruppen / Dienste | `services.view` | Dienst im Mittelrahmen | S | |
| Nextcloud | externer Link | nein | – | – | – | – | öffnet außerhalb |

### 3.10 Außerhalb der Bereiche

Neu anlegen (`/assignments/new`), Zuweisung, Chat und alle Druck-, Etiketten- und Aktion-Seiten bleiben ohne Baum (Entwurf 9).

---

## 4. Symbole heute

### 4.1 Die eine Quelle gibt es schon – aber nicht alle nutzen sie

- **Register** `icons.go`, Gruppe `record.*`:
  - Vorgänge: ticket `ti-ticket`, fault `ti-alert-triangle`, task `ti-list-check`, maintenance_task `ti-tool`, project `ti-briefcase`, kvp `ti-bulb`, setup `ti-arrows-exchange-2`
  - Stammdaten: infrastructure `ti-building-factory-2`, part `ti-package`, storage `ti-building-warehouse`, business_partner `ti-building-store`
- Die Symbole sind **änderbar unter Verwaltung › Symbole** (`/admin/icons`, `iconClass(key)`).
- **`recordIcon(module)`** (`icons.go:292`) ist die Quelle. Sie wird genutzt in `asset_info`, `categories`, `dashboard_widgets`, `record_links`, `work_board:364` und `work_frame:87`.
- **Neue Schlüssel** kommen von selbst in die eingebettete Symbol-Stildatei (`usedIconNames` in `iconcss.go`). Der Wächter dafür ist `TestIconsUsedListComplete`.

### 4.2 Es fehlt

- **`record.downtime`**: Der Stillstand hat kein Art-Symbol im Register. Das Menü nimmt `ti-player-pause`.
- **Ein Prioritätssymbol** gibt es nirgends. Heute zeigt ein Punkt die Priorität: `priorityDot` in `handler.go`, critical/high → `d-red`, medium → `d-amber`, sonst `d-blue`.
- **Status-Töne aus den Gestaltungswerten**: `statusClass` liefert `b-green/b-blue/b-amber`. Diese Klassen haben feste Farben.

### 4.3 Doppelte Art-Symbole außerhalb von `recordIcon`

| Stelle | Abweichung vom Register |
|---|---|
| `pdh_system.go:31` `recordModules` | Aufgabe **`ti-checkbox`** |
| `terminal_vorgaenge.go:55` | Aufgabe **`ti-checkbox`**, Wartung **`ti-calendar-check`** |
| `infra_history.go:35` | Aufgabe **`ti-checkbox`** |
| `calendar_board.go:36` `calKinds` | Projekt **`ti-timeline`**, dazu feste Hex-Farben |
| `nav.go:70` | Projekte **`ti-timeline`** |
| `quickstart.go:128` `quickNewIcons`, `work_ribbon.go:26` `workNewDefs`, `assignment_new.go:56`, `chat_actions.go:34`, `asset_info.go:73`, `dashboard_widgets.go:893` | gleiche Werte, aber fest geschrieben – eine Änderung unter `/admin/icons` wirkt dort nicht |
| `web/static/ui/pdh-frame.js:381` `OPENED_KINDS` | fest im Skript (Projekt `ti-briefcase`) |
| `infra_records.go:27` | Arten ohne Symbol, nur Text |

Dazu gibt es Symbole, die im Menü doppelt belegt sind:
- `ti-arrows-exchange-2`: Rüstzeit und „Material buchen“
- `ti-list-check`: Aufgabe und „Inventur“
- `ti-shield-lock`: Rollen und VPN

Im Baum stören die Menüsymbole nicht. Steht aber in einer gemischten Liste das Art-Symbol, sollte keine andere Vorgangsart dasselbe Symbol tragen. Das ist erfüllt.

### 4.4 Vorgangsnummern

Nur drei Arten haben eine sichtbare Nummer:
- **Rüstzeit** `RZ-0001`, steht im Titel: `'RZ-0001 · …'`
- **KVP** `KVP-…`
- **Bestellung** `B-…`

**Störungen, Tickets, Aufgaben und Wartung haben keine Nummer** (keine Spalte). Die zweite Zeile der Vorschau („Kennung“) kann dort keine Nummer zeigen.

### 4.5 Prioritäten und Status

- **Priorität** hat 4 Stufen (`severityWord`): low Niedrig, medium Mittel, high Hoch, critical Kritisch. Die Vorschau kennt 3.
- **Rüstzeit** hat keine Priorität (`PrioExpr ''`).
- **Stillstand** hat ebenfalls keine.
- **Statuswerte:**
  - offen: open „Offen“ (Wartung „Anstehend“), detected „Erkannt“
  - in Arbeit: analyzing „Analysiert“, in_progress „In Arbeit“/„In Bearbeitung“, running „Rüsten“
  - wartend: pending „Wartet“
  - fertig: resolved, closed, done, completed

### 4.6 Knotensymbole

- **Anlagen:** Typen building `ti-building-factory`, line `ti-route`, plant `ti-settings`, device `ti-plug`, drying_chamber `ti-temperature`.
  - Die Vorschau zeigt Werk, Halle, Bereich, Anlage, Teil. Das passt nicht 1:1.
  - Die Anlage trägt im PDH ein Zahnrad statt einer Maschine. Admins können das unter `/admin/icons` ändern.
- **Lager:** lagerort `ti-building-warehouse`, regal `ti-stack-2`, fach `ti-box`, platz `ti-map-pin`.
  - Abweichung: `storage_detail.go:17` nimmt für Regale `ti-layout-rows`.

---

## 5. Risiken

1. **Klassischer Rahmen.** Teil 1 ändert die Blattvorlage. Die Blätter gibt es nur im neuen Rahmen; die klassischen Goldens (`classic_work_*`, `classic_stock_*`) bleiben gleich.
   - Wird die Vereinheitlichung der Art-Symbole (4.3) freigegeben, ändern sich im klassischen Rahmen Menü, Anlagen-Historie, Kalender und Terminal.
   - Dann sind `TestClassicTopbarUnchanged` (falls das Menüsymbol im Golden steht) und die Goldens dieser Seiten bewusst neu zu schreiben. Darum ist das eine Frage an den Anwender.
2. **Merge mit 3a.** Konflikt in der Blattzeile und der CSS-Zeile (siehe 2.). Die Auflösung ist festgelegt.
   - 3a liegt drei Versionen hinter `main` und hat Änderungen, die noch nicht committet sind.
   - Wer zuerst auf `main` kommt, ist offen. Die zweite Seite mergt `main` und löst nach F3 auf.
3. **Viele Tests prüfen das heutige Blatt-Markup:**
   - `work_tree_render_test.go:26/114/176/235/242` (`act-dot d-red`, `wt-lt mt-red`, `badge b-blue`, CSS-Zeichenketten `.wt-note…`)
   - `work_tree_test.go:402/415/418` (`l.Dot`, `l.PrioLabel`)
   - `tree_frame_test.go:335/346/356` (`<span class="wt-lt">Kugellager</span><small class="wt-note">A-1002 · 3 Stk</small>`)

   Sie werden in Teil 1 mit dem neuen Markup neu geschrieben, nicht abgeschwächt.
4. **Zeilenhöhe.** Zweizeilige Blätter brauchen rund 40 px statt 32 px. Bei 50 Blättern je Knoten wird der Baum länger. Zweizeilig wird ein Blatt darum nur, wenn es eine zweite Angabe hat.
5. **Farbe allein reicht nicht.** Die Prioritätsstufen unterscheiden sich in der **Form** des Symbols, nicht nur in der Farbe. Jede Stufe hat einen unsichtbaren Text für Bildschirmleser (`.sr-only`, `pdh.css:404`).
6. **Sichtlücken im Bestand**, die ein Baum sichtbarer macht:
   - Der **Infrastruktur-Baum** zeigt alle Anlagen ohne Abteilungsfilter. Die Anlagen-Detailseite prüft die Abteilung nicht.
   - **Beschaffung** prüft nur `hasPerm`.
   - **Dokumente** prüfen nur `hasPerm("ms.view")`.

   Der Baum zeigt, was die Seite heute zeigt; er macht nichts weiter auf. Die Lücken stehen als Fragen im Plan.
7. **Pfade fremder Abteilungen.** Ein Baum, der Knoten mit sichtbaren Blättern samt Vorfahren zeigt, nennt die Namen der Vorfahren auch aus anderen Abteilungen. Das ist Bestand seit Paket 1 (AGENTS.md 49). Messstellen und ESPPDH erben das.
8. **Leistung.**
   - Messstellen und ESPPDH: der ganze Anlagenbaum wird geladen und auf die genutzten Knoten gekürzt (wie Paket 1).
   - Infrastruktur: alle Anlagen mit `KeepEmpty`. Bei 3000 Anlagen sind das rund 3000 Knoten im HTML. Mit `Open` nur bis Ebene 2 bleibt der sichtbare Teil klein; das HTML bleibt groß. Messen, Ziel unter 0,3 s Aufbau.
9. **Festfarben.** `calKinds` (Kalender) und die `b-*`-Badges haben feste Farben. Neue Klassen nur aus `tokens.css` (`TestColorLiteralsRatchet`).
10. **Überlauf im Bestand.**
    - Messstellen laufen bei 1024 px über.
    - Ticket und Rüstzeit laufen neben dem Baum bei 768 px über (AGENTS.md 50).

    Mit Baum wird die Mitte schmaler. Teil 2 muss den Überlauf der Messstellen mit beheben.
