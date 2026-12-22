# Entwurf: Detail als Aufklappelement in Liste, Kachel und Board

Stand 22.12.2026 · Entwurf, kein Code · Branch `entwurf-aufklapp` · Version ab 0.82.325.
Auftrag des Anwenders (22.12.2026, wörtlich): „baue die Detailansicht um, nicht als
breite Seitenleiste, sondern als Aufklappelement in Liste, Kachel und Board Ansicht“.
Mit „Empfehlung“ markierte Punkte hat Claude vorgeschlagen; entscheidet der Anwender.

## 0. Entscheidungen des Anwenders (22.12.2026)

Alle sechs Empfehlungen aus Abschnitt 5 gelten: 1 Schalter im Menüband „Ansicht“ (Standard Aufklappen, Seitenleiste
bleibt vorerst), 3 volle Kartenreihe in der Liste, 4 vorhandene Kacheln, 5 Zustand nur in der Browser-Sitzung,
6 nur neuer Rahmen. **Abweichung bei Frage 2 (wörtlich: „es ist immer nur eine offen“):** in **allen** Ansichten
(Liste, Kachel, Board) ist genau ein Element gleichzeitig offen; öffnet man ein anderes, klappt das offene zu. Ein
Knopf „Alle zuklappen“ ist deshalb nicht nötig, `?open=` trägt den einen offenen Eintrag vollständig.

Weitere Vorgaben:
- Jede zweite Zeile der Listen, des Dashboards und der Terminalseiten ist farblich abgesetzt (Token `--row-alt`).
- Reiter ohne Recht bleiben sichtbar, aber ausgegraut (Tooltip „Dafür fehlt dir das Recht“, nichts wird geladen).
- Kein Knopf „Ansehen“: ein Klick auf die Zeile klappt auf; „Bearbeiten“ steht im Menüband; „Fertigstellen“ bleibt
  in der obersten Zeile des Eintrags; bei nicht zugewiesenen Einträgen erscheint „Zuweisen“, wenn das Recht besteht.
- Büroklammer im Menüband („Dokument/Bild hinzufügen“) und **Querschnittsanforderung für alle drei Ansichten:**
  Dateien lassen sich immer per Drag-and-drop auf Listeneintrag, Kachel oder Boardkarte ziehen (auch zugeklappt);
  nur Datei-Drags lösen den Upload aus, das Ziehen der Karten im Board bleibt unberührt (gemeinsamer Baustein
  `pdh-drop.js`, `data-drop-ref`).

Stand Umsetzung: Paket 1 (0.82.325) – Zebra, Büroklammer, Drop auf Listenzeile, Kachel und Boardkarte.
Paket 1 Rest (0.82.332): Reiter in der aufgeklappten Listenzeile (aus `workDetailTabs`, ausgegraut ohne Recht,
Pins nur lesend), Fertigstellen und Zuweisen in der obersten Zeile (ausgegraut ohne Recht, Rechte je Liste gebündelt
über `recordPermBatch`). **Nicht gebaut: der Schalter „Aufklappen | Seitenleiste“** – in der neuen Oberfläche ist die
Seitenleiste (`wa-peek`) ausgeblendet, der Schalter hätte nichts zu schalten. Offen: Kachel-/Board-Aufklappen
(Pakete 2 und 3), Anheften der Reiter direkt in der Zeile, Reiter „Ersatzteile“ als vollwertiger Inhalt (heute Hinweis
und Link zur Detailseite).
## 1. Bestandsaufnahme: Wo und wie öffnet sich das Detail heute?

Es gibt heute **drei verschiedene Wege**, ein Detail neben oder unter einer Liste zu
zeigen. Sie sind nicht einheitlich.

| Weg | Wo | Wie breit | Schmale Geräte |
|---|---|---|---|
| **A. Zeile klappt auf** (Kurzansicht, 0.82.99, `work_brief.go`, `pdh-tree.js`) | Vorgangsliste der Störungen, Tickets, Aufgaben, Wartung, Rüstzeiten im **Baum-Modus** (`wa-row`, `data-wa-brief`); KVP und Projekte ebenso (`kvp-row`, `project-row`) | volle Listenbreite, direkt unter der Zeile | gleiche Aufklappzeile; die Ordnerleiste links entfällt unter 1100 px |
| **B. Vorschau rechts** (`wa-peek`, `work_peek.go`, Vorlage `work_peek.gohtml`) | flache Liste ohne Baum (`wa-split`), Klick auf den Titel | feste Spalte 340 px, **nur ab 1400 px**, klebt oben (sticky) | unter 1400 px unsichtbar; Klick auf den Titel öffnet die Detailseite |
| **C. Lesebereich** `wa-feed` (`work_feed.go`, `feed_docs.go`, `feed_more.go`, `pdh-feed.js`, `pdh-feed.css`) | Reiter „Vorgänge“ der Anlage (`infra_detail`), Kacheln der Startseite (`dw-li`), Leitstand-Fenster, Aufklappzeilen von A; für Rüstzeit, Stillstand, KVP, Projekt über `feed_more.go` | drei Spalten **Infos \| Meldungen/Chat \| Dokumente** (Gäste: Verlauf); Spalten ab 760 px Containerbreite, sonst untereinander | eine Spalte, „…“ lädt die ganze Spalte nach |

Die Ansichten im Einzelnen:

- **Liste** (Vorgänge, `work_tree.gohtml`, `wa-row`): Im Baum-Modus klappt die Zeile
  schon auf (Weg A) – gezeigt werden Eckdaten, Beschreibung, letzte Maßnahmen. Das
  Menüband tauscht seine Gruppen „Bearbeiten“ und „Vorgang“ für diesen Vorgang aus.
  Die drei Spalten des Lesebereichs (Weg C) stehen nur dort, wo `pdh-feed.js` einen
  Wirt `data-feed-host` findet. In der flachen Liste ohne Baum gibt es keine
  Aufklappzeile, sondern die Vorschau rechts (Weg B).
- **Kachel:** Eine eigene Kachelansicht der Vorgänge gibt es nicht. Kacheln sind die
  Kacheln der Startseite (`dw-li`, Klick zeigt den Lesebereich im Wirt der Kachel
  oder öffnet mit Strg/Doppelklick die Seite) und die Kartenfläche `mt-cards`
  anderer Seiten. Die Kartenreihe aus 0.82.321 (`rec_side_tabs.gohtml`,
  `pdh-side.js`) steht **auf der Detailseite** selbst, nicht in der Liste.
- **Board** (`work_board.gohtml`, `wa-board`): Die Karte (`kvp-card wa-card`) ist ein
  Verweis auf die Detailseite; ziehen verschiebt den Status. Ein Aufklappen gibt
  es nicht. Das Skript markiert Karten nur mit „Neu“ (`/work/unseen`).
- **Neuer Rahmen** (`frame.gohtml`, `ribbon.go`, `page_actions.go`, `work_ribbon.go`):
  Ansichtsschalter im Band „Ansichten“: **Liste, Dashboard, Board**, Zusatzreiter,
  Regeln. Unter Ansicht steht „Baum: Vollständig | Nur Anlagen“. Einen Schalter für
  die Detaildarstellung gibt es nicht.

**Befund:** Nur der Baum-Modus der Liste klappt auf. Wer die flache Liste oder das
Board nutzt, bekommt entweder die breite Seitenleiste (ab 1400 px) oder einen
Seitenwechsel. Der Anwender will das Aufklappen **überall** und die Seitenleiste
nicht mehr.

## 2. Zielbild

Das Detail öffnet **an Ort und Stelle** als Aufklappelement. Es hat überall denselben
Inhalt, die Kartenreihe aus 0.82.321: oben Kurzinfo und Knöpfe, darunter die Reiter
**Infos | Maßnahmen | Meldungen | Kommentare | Dokumente | Ursachen** (je nach Art), ein
Reiter ist offen. Der Inhalt wird beim ersten Aufklappen nachgeladen (htmx
`hx-trigger="intersect once"`, wie `rec-side-load`) und bleibt danach geladen.

### 2.1 Liste

```
 [v] Halle 1 > Linie 2 > Auslaufband     kritisch   Müller    offen   fällig 24.12.
 +------------------------------------------------------------------------------+
 | Infos | Maßnahmen 3 | Meldungen 5 | Kommentare 1 | Dokumente 2                |
 | Status offen · Zuständig Müller · Gemeldet 21.12.   [Stammdaten][Bearbeiten]  |
 | Beschreibung ...                                    [Fertigstellen]          |
 +------------------------------------------------------------------------------+
 [>] Halle 1 > Linie 1 > Presse           mittel     niemand   neu     fällig –
```

- Die Zeile klappt **nach unten** auf, der Rest der Liste rutscht nach. Pfeil links
  (Chevron) zeigt den Zustand. Tabelle bleibt Tabelle: die Aufklappzeile ist eine
  Zeile mit einer Zelle über alle Spalten (wie `tr.wa-brief-row`).
- Das ist heute schon Weg A. Neu: gilt auch in der flachen Liste, und der Inhalt ist
  die Kartenreihe statt der Kurzansicht.

### 2.2 Kachel

```
 +----------+ +----------+ +----------+
 | Störung  | | Ticket   | | Aufgabe  |
 | Presse 1 | | Druck..  | | Prüfen   |
 +----------+ +----------+ +----------+
 +----------------------------------------------+   <- Aufklappfeld über die ganze
 | Infos | Maßnahmen | Meldungen | Dokumente    |      Rasterbreite, direkt unter der
 | ...                                          |      Zeile der angeklickten Kachel
 +----------------------------------------------+
 +----------+ +----------+ +----------+
```

- Die angeklickte Kachel bekommt einen Rahmen und einen kleinen Pfeil; das Feld
  öffnet **unter der Rasterzeile** der Kachel und spannt alle Spalten
  (`grid-column: 1 / -1`, per Skript hinter die letzte Kachel der Zeile gesetzt).
  Das Raster ändert seine Spaltenzahl mit der Breite – das Skript setzt das Feld
  bei Größenänderung neu.
- Auf dem Handy (eine Spalte) steht das Feld direkt unter der Kachel.
- Die heutigen Kachel-Aktionen der Startseite (Klick = Lesebereich, Strg/Doppelklick =
  Seite) bleiben.

### 2.3 Board

```
 | Neu            | In Arbeit        | Wartet          | Erledigt (7 Tage) |
 | [Karte A]      | [Karte C v]      |                 | [Karte E]         |
 | [Karte B]      | +--------------+ |                 |                   |
 |                | |Infos|Maßn.|.. | |                 |                   |
 |                | +--------------+ |                 |                   |
 |                | [Karte D]        |                 |                   |
```

- **Empfehlung:** Die Karte klappt **in der Spalte** auf (Zeile unter der Karte,
  Spaltenbreite). Die Reiter stehen als Kurzform: Infos | Meldungen | Dokumente,
  gestapelt; „Alle Reiter“ öffnet die Detailseite. Spalten sind schmal (ca. 260–320 px),
  deshalb nur ein Feld, keine drei Spalten nebeneinander.
- Die Karte bleibt **ziehbar**; im aufgeklappten Zustand ist nur der Kartenkopf der
  Griff, damit Tippen und Schreiben im Feld nicht verschieben. Beim Ziehen klappt
  die Karte zu.
- Alternative (nicht empfohlen): Karte öffnet als „schwebende Aufklapp-Karte“ über dem
  Board. Sie verdeckt die Nachbarspalten und ist am Handy nicht besser.

### 2.4 Gemeinsame Regeln (Empfehlungen)

| Frage | Empfehlung | Alternative |
|---|---|---|
| **Eines oder mehrere offen?** | **Entschieden (22.12.2026): in allen Ansichten immer nur eines offen** (Akkordeon); ein anderes zu öffnen klappt das offene zu | – |
| **Tastatur** | Pfeil-Aufklappen per Enter/Leertaste am Zeilenkopf (`aria-expanded`, `aria-controls`); Pfeil hoch/runter wechselt die Zeile, Esc schließt, Reiter mit Pfeil links/rechts wie `pdh-side.js` | – |
| **Mobil** | volle Breite, ein Reiter sichtbar, Zeilenhöhe mindestens 44 px (`pointer:coarse`), Aufklappen scrollt die Zeile an den Rand | – |
| **Zustand merken** | geöffnete Zeilen und gewählter Reiter je Benutzer im Browser (sessionStorage, wie `pdh-tree.js` und `pdh-side.js`); nicht serverseitig | je Benutzer dauerhaft in der Datenbank |
| **Adresse** | `?open=<id>` bleibt (gibt es seit 0.82.99) und öffnet beim Laden **die eine** Zeile; Teilen und Zurück-Taste führen so zum selben Zustand. Mehrere offene Zeilen stehen nicht in der Adresse | `?open=<id1>,<id2>` |
| **Doppelklick / „Öffnen“** | öffnet wie bisher die volle Detailseite; Zurück führt mit `?back=` zur Liste | – |
| **Menüband** | Beim Aufklappen zeigt das Band die Aktionen **dieses** Vorgangs (wie `wa-brief-ribbon`); bei mehreren offenen gilt die zuletzt bedienten | – |

### 2.5 Was passiert mit der Seitenleiste (`wa-peek`, Vorschau rechts)?

Auswahl:

- **A. Ersatzlos entfernen** (Anwender-Aussage „nicht als breite Seitenleiste“): Einfach,
  eine Darstellung weniger, weniger Prüfaufwand.
- **B. Schalter „Aufklappen | Seitenleiste“** im Band *Ansicht*, Standard Aufklappen:
  wer die breite Leiste mag, behält sie. Mehr Code und mehr Tests, zwei Wege zu pflegen.

**Empfehlung: A, aber in zwei Schritten.** Erst Aufklappen bauen und zum Standard
machen (Paket 1–3), die Seitenleiste bleibt bis dahin hinter einem Schalter, dann
im Aufräumpaket (Paket 4) entfernen, wenn der Anwender nach Probezeit zustimmt.

## 3. Technik

### 3.1 Betroffene Dateien

| Bereich | Dateien |
|---|---|
| Liste, Aufklappzeile | `web/templates/widgets/work_board.gohtml` (`wa-row`, `wa-split`), `work_tree.gohtml`, `internal/web/work_brief.go`, `work_frame.go` (`?open=`), `web/static/ui/pdh-tree.js`, `worktree.css` |
| Inhalt des Feldes | `web/templates/widgets/rec_side_tabs.gohtml`, `web/static/ui/pdh-side.js`, `internal/web/work_feed.go` (`view=side`, `feedSideFill`), `feed_docs.go`, `feed_more.go` (Rüstzeit, Stillstand, KVP, Projekt) |
| Kachel | `dashboard_widgets.gohtml`, `global_dashboard.gohtml`, `infra_detail.gohtml` (Wirt `data-feed-host`), `pdh-feed.js` |
| Board | `work_board.gohtml` (`wa-card`), `work_board.go`, `pdh-board`-Skript (Ziehen, `waBoard…`) |
| Seitenleiste | `work_peek.gohtml`, `work_peek.go`, Route `/work/{kind}/{id}/peek`, CSS `wa-peek` in `work_board.gohtml` |
| Band | `ribbon.go`, `page_actions.go`, `work_ribbon.go` (Eintrag „Alle zuklappen“; bei Schalter B zusätzlich Ansichtsschalter) |
| Rest | `help.gohtml` (Kapitel zu Vorgängen, „So nutzt du die Vorschau rechts“, `hb-fig-lesebereich`), `help_figures.gohtml`, `CHANGELOG.md`, `VERSION` |

### 3.2 Wiederverwendbare Bausteine

- Inhalt: **`rec-side-tabs`** samt `/work/{kind}/{id}/feed?view=side` und `pdh-side.js`.
  Er ist heute auf Detailseiten festverdrahtet (`data-side`-Wurzel, ID-Muster
  `rec-side-tab-…-<ID>`); die IDs hängen schon an der Vorgangs-ID, mehrere Wurzeln
  auf einer Seite sind damit möglich. Zu prüfen: `initPins`, der Reiter-Speicher je
  Art (`pdh.side.<kind>`) und der gemeinsame Zähler bei mehreren offenen Zeilen.
- Laden: htmx **Lazy-Load** (`hx-trigger="intersect once"`); die Kurzansicht
  (`/work/{kind}/{id}/brief`) wird durch dieselbe Quelle ersetzt, damit Liste und
  Detailseite nicht zwei Texte pflegen.
- Aufklappen: `pdh-tree.js` hat Zustand, Tastatur und `data-wa-brief-for`-Absicherung;
  er wird zu einem allgemeinen **Aufklapp-Baustein** (`pdh-expand.js`, neu) für
  Zeile, Kachel und Karte ausgebaut. Keine Vorlagen-Syntax im Skript, Texte über
  `pdhT` (Regel „Gestaltungsgrundlage“).
- Kein neuer Datenweg: Sicht und Zähler kommen vom bestehenden Feed-Aufruf.

### 3.3 Rechte

**Nichts Neues.** Das Aufklappen zeigt, was die Detailseite und der Feed heute schon
zeigen: gleiche Sicht (`hasPermRec`, Abteilung, Ansichtsrecht, `workKindViewOK`), gleiche
Knöpfe mit denselben Rechten. Der Feed-Aufruf entscheidet allein über die Sicht
(404 → Hinweis), das Aufklappelement fragt nichts selbst ab. Keine Migration.

### 3.4 Tests und Prüfung

- **Klassischer Rahmen bleibt unverändert** (`TestClassicTopbarUnchanged`, Goldens der
  klassischen Seiten, `work_classic_test.go`): Das Aufklappen gilt zuerst nur im
  neuen Rahmen; im klassischen Rahmen bleibt die Vorschau rechts (Schalter B im
  klassischen Rahmen nicht nötig).
- Anpassen: `work_tree_test.go`, `work_tree_render_test.go`, `work_board_test.go`,
  `work_content_test.go`, `work_list_template_test.go`, `work_peek_test.go`,
  `work_feed_render_test.go`, `work_feed_script_test.go`, `work_ribbon_test.go`,
  `work_frame_test.go` (`?open=`, Zeilenanzahl, Band).
- Neu: Render-Test je Ansicht (Zeile, Kachel, Karte tragen `aria-expanded`/`aria-controls`
  und den Lazy-Wirt); Skript-Test (mehrere offen, Esc, Zustand merken); Rechte-Test
  (fremde Abteilung: Aufklappen zeigt Hinweis statt Inhalt, Zähler nicht verraten);
  `TestFrameHasWizards` und `TestEveryPageExactlyOneTemplate` bleiben grün.
- `TestBaseInlineBudget` (höchstens 16 KB inline): Skript und Stil nach
  `web/static/ui/`, **nicht** in `work_board.gohtml`; die vielen CSS-Zeilen dort
  dabei auslagern. `TestColorLiteralsRatchet`: nur Variablen, keine festen Farben.
- Browser (Testverbund, Prüfkonto): fünf Arten + KVP + Projekt, Liste/Kachel/Board,
  Fiori und Fluent, hell und dunkel, 320/390/768/1024/1366 px, 120–160 %, Tastatur
  und Bildschirmleser, Ziehen im Board mit offener Karte.

### 3.5 Handbuch, Texte, Version

- Handbuch: Kapitel zu Vorgängen und „Neue Oberfläche“; „So nutzt du die Vorschau
  rechts“ wird durch „So klappst du Details auf“ ersetzt (`.hb-howto`/`.hb-steps`),
  Skizze `hb-fig-lesebereich` in `help_figures.gohtml` anpassen. `TestHelpChaptersMatch`.
- Neue Texte laufen über `t`/`pdhT`; Einträge im `"t"`-Teil des Datenblocks
  `pdh-boot`. Änderungsprotokoll `### Geändert` je Paket.
- Version: Paket 1 = **0.82.325**, Paket 2 = 0.82.326, Paket 3 = 0.82.327, Paket 4 =
  0.82.328 (nächste Korrekturversionen; vor dem Merge gegen `origin/main` prüfen,
  0.82.323/324 sind anderen Sitzungen vorbehalten).

## 4. Teilpakete, Reihenfolge, Aufwand

| Paket | Inhalt | Aufwand | Risiko |
|---|---|---|---|
| **1 Liste** (0.82.325) | `pdh-expand.js`; Kartenreihe in der Aufklappzeile statt Kurzansicht; auch in der flachen Liste (ohne Baum); mehrere offen, Zustand merken, `?open=`, Tastatur, Band „Alle zuklappen“; Seitenleiste dahinter als Schalter | groß (ca. 2–3 Tage) | `pdh-side.js` mit mehreren Wurzeln; Menüband bei mehreren offenen Zeilen; Tabelle (`colspan`) in Gruppen |
| **2 Kachel** (0.82.326) | Aufklappfeld unter der Rasterzeile; Startseite, Anlage-Reiter „Vorgänge“, Leitstand; Neusetzen bei Größenänderung | mittel (1–2 Tage) | Raster ändert Spaltenzahl; Leitstand ohne Anmeldung (Gäste: Verlauf statt Kommentare) |
| **3 Board** (0.82.327) | Karte klappt in der Spalte auf; Ziehen und Mehrfachauswahl (`wa-sel`) bleiben; Kurzform der Reiter | mittel bis groß (2 Tage) | Ziehen (Sortable) gegen Tippen/Schreiben, Verschieben mit Assistent (`data-move="wizard"`), Spaltenzähler |
| **4 Aufräumen** (0.82.328) | Seitenleiste `wa-peek` samt Route und Test entfernen (nach Zustimmung), alte Kurzansicht entfernen, Handbuch, tote CSS | klein (0,5–1 Tag) | Route `/work/{kind}/{id}/peek` weg: Verweise, `TestDetailPrintRoutesRegistered` |

Reihenfolge: 1, 2, 3, danach 4. Jedes Paket wird einzeln geprüft (Schlussprüfung,
Codex-Prüfung, `go vet`, `go test`, Integrationstests), einzeln gemergt und zeigt
nach dem Merge seine Änderung im Protokoll. KVP, Projekte, Rüstzeit und Stillstand
laufen über `feed_more.go` und ziehen in Paket 1 mit, weil ihr Inhalt derselbe
Feed ist; ihre eigenen Listen (`kvp.gohtml`, `projects.gohtml`) bekommen die
gleiche Aufklappzeile.

## 5. Offene Fragen an den Anwender (mit Empfehlung)

1. **Seitenleiste:** ersatzlos entfernen oder per Schalter im Band *Ansicht* behalten?
   *Empfehlung:* erst Schalter (Standard Aufklappen), nach Probezeit entfernen.
2. **Mehrere gleichzeitig offen** in Liste und Board? *Empfehlung:* ja, mit „Alle
   zuklappen“; in der Kachelansicht nur eines.
3. **Inhalt im Aufklappelement:** volle Kartenreihe (Maßnahmen, Meldungen, Kommentare,
   Dokumente, Ursachen) wie auf der Detailseite oder die heutige Kurzansicht
   (Eckdaten, Beschreibung, drei Maßnahmen)? *Empfehlung:* die Kartenreihe, im Board
   die Kurzform mit „Alle Reiter“.
4. **Kachel:** Gemeint sind die Kacheln der Startseite und der Anlage – oder soll es
   eine neue Kachelansicht der Vorgangslisten geben (Band *Ansichten*: Liste |
   Kacheln | Board)? *Empfehlung:* zuerst nur die vorhandenen Kacheln; eine neue
   Kachelansicht als eigenes Paket, wenn gewünscht.
5. **Merken:** Zustand nur für die Sitzung im Browser (Empfehlung) oder dauerhaft je
   Benutzer, auch geöffnete Zeilen nach der Anmeldung?
6. **Klassischer Rahmen:** auch dort Aufklappen oder nur im neuen Rahmen
   (klassisch bleibt unverändert)? *Empfehlung:* nur neuer Rahmen.

## Zusammenfassung

- Heute gibt es drei Detailwege: aufklappende Zeile (nur Baum-Modus der Liste), Vorschau
  rechts (flache Liste, ab 1400 px, 340 px breit) und den Lesebereich `wa-feed` (Kacheln
  der Startseite, Anlage-Reiter, Leitstand). Das Board öffnet nur die Detailseite.
- Ziel: überall dasselbe Aufklappelement mit der Kartenreihe aus 0.82.321
  (Infos, Maßnahmen, Meldungen, Kommentare, Dokumente, Ursachen), nachgeladen per htmx.
- Liste: Zeile klappt nach unten, mehrere offen, `?open=` bleibt. Kachel: Feld unter der
  Rasterzeile über die ganze Breite. Board: Karte klappt in der Spalte auf, bleibt ziehbar.
- Seitenleiste: erst Schalter mit Standard „Aufklappen“, dann entfernen (Paket 4).
- Keine neuen Rechte, keine Migration; Sicht bleibt wie bisher. Klassischer Rahmen bleibt.
- Vier Pakete: Liste (0.82.325), Kachel (326), Board (327), Aufräumen (328).
- Sechs offene Fragen, jeweils mit Empfehlung (Abschnitt 5).
