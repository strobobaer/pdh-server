# Entwurf: Gemeinsamer Designer für Folien, Etiketten, Formulare und Protokolle (22.12.2026)

**Status: bestätigt, bereit zum Bau von Paket 0 (Entscheidungen des Anwenders vom 22.12.2026, Abschnitt 0a; keine Frage offen).**
Stand: reiner Entwurf, kein Code. Branch `entwurf-folien-designer`, Stand von `main`: 0.82.329.
Auftrag des Anwenders (22.12.2026, wörtlich): „Fährst du anschließend mit dem Folien Designer im PowerPoint oder
Word Style fort“ und ergänzend „Kannst du dazu den Formular Designer mit integrieren, ein Designer für alles:
Folien, Etiketten, Formulare, Protokolle …“.

Der Dateiname bleibt (`folien-designer`), der Entwurf gilt für **einen** gemeinsamen Designer.

## 0. Kurzfassung

- Der Bestand ist besser als gedacht: Es gibt schon **ein gemeinsames Dokumentenmodell** (Paket
  `internal/modules/document`, Tabellen `documents` und Revisionen, Freigabe, Rechte `forms.*`). Folien (Art
  `slide`), Etiketten (`label.*`), Protokolle, Schichtplan, Mails und Ausfüllformulare (`form.fill`) sind
  **schon Dokumente**. Was fehlt, ist **ein gemeinsamer Editor**: Heute gibt es drei verschiedene
  Bearbeitungsflächen, und die „Eigene Folie“ wird nur in einer einfachen Tabelle mit kleiner Ziehfläche
  bearbeitet.
- Empfehlung: **Ein Kern, je Dokumentart ein Profil.** Zeichenfläche im PowerPoint-Stil (Variante A), Word-Funktionen
  nur innerhalb eines Textobjekts. Kein Big Bang: Folie zuerst, dann Etikett, Formular, Protokoll.
- Das Datenmodell wird **erweitert, nicht ersetzt**. Alte Folien, Etiketten und Protokolle bleiben lesbar.

## 0a. Entscheidungen des Anwenders (22.12.2026, bestätigt)

Diese Entscheidungen **gelten vor allen Empfehlungen weiter unten**. Wo ein Abschnitt etwas anderes empfiehlt (Abschnitt 5
Frage 4 und 10, Abschnitt 5a „Empfehlung Y“, Abschnitt 5b Freigabeliste, Abschnitt 5c Signaturen), gilt diese Liste.

| Nr. | Frage | Entscheidung |
|---|---|---|
| 1 | Kern oder angleichen? | **Ein Kern** (nicht nur angleichen). |
| 2 | Reihenfolge | **Alle Dokumentarten**; die Pakete **bauen aufeinander auf**, Reihenfolge wie im Entwurf (Kern, Folie, Folie-Daten, Etikett, Formular, Protokoll, Aufräumen). |
| 3 | Alte Editoren abschalten | **Sobald die neuen aktiv sind UND die bisherigen Vorlagen, Formulare usw. migriert sind.** Beides wird im Arbeitsplatz als Zähler angezeigt (Abschnitt 4a). |
| 4 | Rechte | **Eigene Rechte: Designer admin, lesen, bearbeiten, freigeben, löschen** (Abschnitt 0b). |
| 5 | Word-Funktionen im Textobjekt | **Etwa 10 Grundfunktionen**, **erweiterbar durch Import unter Einstellungen** (Abschnitt 0c). |
| 6 | Schriften | **Beides: mitgelieferte Schriften und Systemschriften.** |
| 7 | Gemeinsame Vorlagen- und Bausteinbibliothek | **Ja.** |
| 8 | Live-Objekte in freien Folien im Schoner | **Ja** (innerhalb der Abteilungsgrenze des Schoners, Abschnitt 0c). |
| 9 | Messwert-Objekt: Quellen | Antwort: **Bei Wissen sind die Quellen der Vorschriften anzugeben (Pflicht).** Das gilt als bestätigt für Wissensseiten (Abschnitt 5c). Die Wahl der **Messwert-Quellen** selbst bleibt offen (Empfehlung unverändert: Messwerte der Anlagen und Energiedaten). |
| 10 | Eigener Bereich oder Aufruf | **Eigener Bereich „Design“ mit Ansichtsrecht** (`bereich.design` und `design.admin`). |
| G | Grafana-Dashboards | **Dashboards der Abteilungen sind immer frei.** **Globale Dashboards** gibt das neue Recht **„Globale Dashboards freigeben“** frei (Abschnitt 0b). |
| 12 | Wissen W1 | **Beides behalten:** alte Textfassungen bleiben unverändert, Neues bekommt eine **neue Revisionsnummer**. |
| S | Signaturen | **Gebaut werden E-Mail-Signaturen und handschriftliche Unterschriften** ((b) und (a)); die **digitale Signatur (c) nur als Freigabevermerk** mit Prüfsumme. |

**Nachtrag 22.12.2026: K1 bis K9 sind bestätigt** (jeweils wie empfohlen, Abschnitt 5d.5; K2 gilt mit **`design.admin`**
statt `forms.admin`). Damit gelten verbindlich: Quelle als Pflichtfeld je Dokument plus automatisch System und Bezug; Pflichtzeile
der Fußzeile (Nr., Revision, gedruckt von, Druckzeit, Seite x von y, kurze Quellzeile); Folien ohne Fußzeile am Wandbildschirm;
Ausgabeprotokoll für jede Ausgabe (Testdruck ja, Vorschau nein, Etiketten: Protokoll ohne Aufdruck); Renderer-Fehler warnt nur und
bricht das Update nie ab; Imagekopie im Ausfallschutz; Renderer als Docker-Zusatzdienst wie Grafana; im Verbund auf beiden
Servern vorgehalten, nur der aktive rendert.

**Signaturen (Nachtrag, Antwort „a d und c“, gelesen als a, b und c):** **Alle drei sind gewollt:** (a) handschriftliche
Unterschrift, (b) E-Mail-Signatur, (c) digitale Signatur. Bei (c) ist der **Umfang offen**: Einstieg ist der Freigabevermerk mit
Prüfsumme; ob eine **echte kryptografische Signatur** (PAdES mit Firmenzertifikat und Zeitstempel) dazukommt, steht als Frage S2
in Abschnitt 5c (Empfehlung dort). Falls „d“ etwas anderes meinte, bitte bestätigen.

**Nachtrag 22.12.2026 (letzte Antworten, alles bestätigt):**

| Frage | Entscheidung |
|---|---|
| S2 | Wie empfohlen: **zuerst nur Freigabevermerk mit Prüfsumme**; die kryptografische Signatur (PAdES) später als **eigenes Paket mit eigenem Entwurf**. |
| G1 | Wie empfohlen: **Grafana-Image-Renderer als Zusatzdienst** (eigene Diagramme S später nur als Zusatz). |
| G3 bis G5 | Wie empfohlen (Protokoll darf mit Platzhalter und Vermerk abgeschlossen werden, Schalter „nur mit Bild“ je Objekt; Zeitbereiche wie vorgeschlagen; Folien mit Intervall-Auffrischung 5 Minuten), **mit einer Änderung: im Schoner werden Folien mit Grafana-Bild stündlich aufgefrischt, der Wert ist einstellbar** (statt „im Schoner nie“). Normale Folien (Terminal, Wandbildschirm) bleiben bei 5 Minuten. Die Abteilungsgrenze des Schoners gilt weiter. |
| W2 | **Abteilungsebene im Wissen als Sortiermöglichkeit**, **nicht** als Sichtgrenze (Sicht im Wissen bleibt firmenweit wie heute). |
| W3 | **Alle Wissensseiten-Arten** von Anfang an (Betriebsanweisung, Arbeitsanweisung, Anleitung mit Bildern, Checkliste, Notfallplan, weitere des Managementsystems). |
| 9 | **Messwert-Quellen: alle** (Messwerte der Anlagen, Energiedaten, Explorer-Werte und weitere). |

**Offene Fragen: keine.** Der Entwurf ist **bestätigt und bereit zum Bau von Paket 0** (Kern und Modell, Bereich „Design“ mit Rechten,
Arbeitsplatz-Rahmen). Annahmen, die beim Bau noch bestätigt werden dürfen (keine Blocker): Auslegung „erweiterbar durch Import“ als
Datenpakete (Abschnitt 0c) und „a d und c“ als Unterschrift, E-Mail-Signatur und digitale Signatur.

### 0b. Rechte des neuen Bereichs „Design“ (Vorschlag zur Umsetzung der Entscheidung 4 und G)

Neuer Bereich nach AGENTS.md: Anzeigerecht **`bereich.design`** (`area_rights.go`, blendet nur aus) und Bereichsadministrator
**`design.admin`** (hat alle Rechte des Bereichs, darf als Einziger **endgültig** löschen, Löschrouten in `gateRules`).

| Recht | Bedeutung | Einordnung in `hierarchy.go` |
|---|---|---|
| `design.view` | Vorlagen und Dokumente der Bibliothek lesen, Vorschau | Leserecht des Bereichs (Wurzel) |
| `design.edit` | gestalten, speichern (Entwurf), Bausteine, Import | ⇒ `design.view` |
| `design.release` | prüfen und freigeben (wie `forms.release`) | ⇒ `design.view` |
| `design.delete` | löschen in den Papierkorb, archivieren (nicht endgültig) | ⇒ `design.edit` |
| `design.admin` | alles im Bereich, endgültig löschen, globale Kopf-/Fußvorlage ändern, Einstellungen | ⇒ alle `design.*` |
| `design.dashboards_global` | „Globale Dashboards freigeben“ | ⇒ `design.view` (und setzt `statistics.view` überall voraus) |

Jedes Recht hat die **Abteilungsebene** (überall oder Abteilung samt Unterabteilungen); Aktionen an einem Dokument prüfen
`hasPermRec` auf die Abteilung des Dokuments. `TestPermHierarchyCoversAllPermissions` muss grün bleiben. Neue Schreibwege in
`gateRules`, Datensatzpfade in `adminHomeRecordRe`/`adminHomeRefType`.

**Abbildung der bisherigen Rechte (niemand wird ausgesperrt).** Wie bei Migration 416 (`terminal.slides.edit` → `forms.slides`)
kopiert **eine Migration** Rollen- und Einzelrechte **1:1 mit derselben Abteilungsebene, denselben Erlaubnissen und Verboten**:

| Heute | Bekommt zusätzlich |
|---|---|
| `forms.create`, `forms.slides`, das Recht des Etiketten-Designers | `design.edit` und `design.view` |
| `forms.release` | `design.release` und `design.view` |
| `forms.admin` | `design.admin` und `design.delete` |
| Rolle Administrator | alle `design.*` (Administratoren mit Stammabteilung nur dort) |

**`forms.view` (Formulare ausfüllen und verwenden) wird nicht abgebildet:** Wer ausfüllt, ist kein Gestalter und sieht den
Bereich nicht. `forms.print` und die Rechte `ms.*` (Wissen: ablegen, prüfen, freigeben) bleiben **unverändert** und eigenständig.
**Übergang:** Solange ein alter Editor noch aktiv ist, prüft sein Weg **das alte oder das neue Recht** (beides erlaubt). Erst mit
Abschaltung des Editors (Paket 6) entfallen die alten Rechte für die Gestaltung; `forms.view`, `forms.print` bleiben. Rechte nur
weitergeben, die man selbst hat (`mayGrant`/`mayGrantIn`). Handbuch „Administration“ und `### Sicherheit` im Änderungsprotokoll.

**Grafana-Freigabe:** In `grafana_dashboards` bekommt ein Dashboard eine **Abteilungszuordnung** (neue Spalte, Migration). Ein Dashboard
**mit Abteilung** ist für Dokumente dieser Abteilung (samt Unterabteilungen) **immer frei**; ein Dashboard **ohne Abteilung**
(global) ist erst nach **„Globale Dashboards freigeben“** (`design.dashboards_global`) für Bilder frei. Das Recht
`statistics.render` aus Abschnitt 5b entfällt. Hinweis: Grafana selbst trennt weiter nicht nach Abteilungen; die Zuordnung
muss gepflegt werden und ist die Grenze.

### 0c. Folgen für Textobjekt, Schriften, Schoner

- **Zehn Grundfunktionen des Textobjekts** (Vorschlag): Überschrift (zwei Stufen), Absatz, Aufzählung, Nummerierung, fett,
  kursiv, unterstrichen, Schriftgröße, Schriftfarbe, Hervorhebung (Markierung); Ausrichtung gehört zum Absatz. Das ist ein fester
  Satz, nie HTML. **Erweiterbar durch Import** unter Einstellungen des Designers (`design.admin`): importiert werden **Daten**,
  keine Skripte: Formatvorlagen (Absatz- und Zeichenstile), weitere Schriften (Dateien, Lizenz wird angezeigt), Bausteine und Vorlagen.
  Jede Datei läuft durch die Prüfung (feste Werte, Größen, Farben `#rrggbb`). (Annahme zur Auslegung von „erweiterbar“; bitte bei
  Gelegenheit bestätigen.)
- **Schriften beides:** Systemschriften (Liste aus 0.82.331) **und mitgelieferte, lizenzfreie Schriften** (z. B. OFL), die das PDH
  selbst ausliefert (kein CDN, offline). Mitgelieferte Schriften werden auch in die PDF-Ausgabe (`fpdf`) eingebettet, damit
  Bildschirm und PDF gleich aussehen. Größe und Lizenzvermerk im Handbuch; Aufwand in Paket 1.
- **Live-Objekte im Schoner:** erlaubt, aber **mit der bestehenden Abteilungsgrenze** des Schoners (`slideViewer.deptOK`,
  `DeptLimit`): ein Gerät von außen zeigt weiterhin nur Folien ohne Daten. Eine Folie mit Live-Objekt zählt als Datenfolie
  (`slideIsData`). **Grafana-Rahmen und Grafana-Bilder** bleiben im Schoner offen (Folgefrage, siehe Schoner-Entwurf 08.12.2026).

## 1. Bestandsaufnahme

### 1.1 Folien (Infobildschirm, Terminal, Wandbildschirm, Bildschirmschoner)

**Verwaltung:** Seite `/terminal-slides` (`internal/web/terminal_slides.go`, `terminal_slides_store.go`,
Vorlagen `terminal_slides.gohtml`, `terminal_slide_form.gohtml`). Tabelle `terminal_slides` (Migration 188 ff.,
Spalten je Folienart, Bild als `bytea` bis 5 MB, Dauer, Reihenfolge, aktiv, Freigabe für den Schoner).

**Folienarten (feste Liste, `slideKindLabels`):** Bild, Text, Vorgänge, Statistik Störungen / Tickets /
Rüstzeiten / Stillstände, Grafana-Dashboard, Website, Schichtplan, Abwesenheiten, Dienste und Bereitschaft,
Wartungsplanung, Aufgaben, Projekte im Jahresband und **„Eigene Folie“ (`dokument`)**.

**Zwei Wege seit D6 (Migrationen 415 bis 417, `slide_doc.go`):**

1. Jede Folie hat ein Dokument der Art `slide`. Die festen Folienarten sind ein Dokument mit **genau einem
   Live-Objekt über die ganze Fläche** (`protocol.Live`, `document.SlideLiveDefinition`).
2. „Eigene Folie“ ist ein frei gestaltetes Dokument. Es wird im **Dokumenten-Designer** bearbeitet
   (Link „Folie gestalten“ führt auf `/documents/{id}`).

**Wiedergabe:** Der Server wandelt die erste Seite in eine `ScreenDoc` (`document/screen.go`, `RenderScreen`):
Objekte in **Prozent** der Folie, Schriftgröße in Prozent der Breite. Der Player (`web/static/ui/pdh-slides.js`,
783 Zeilen, gemeinsam für Terminal und Schoner, Funktion `drawDoc`) zeichnet sie mit `cqw`-Einheiten und
`aspect-ratio`. Nur `textContent` und DOM-Methoden, nie HTML aus Daten. Die Folienliste hat einen
Zwischenspeicher für Terminal und Schoner (Offline).

**Grenzen des Bestands:**

- `drawDoc` zeichnet nur **Text, Linie und Kasten**. Bilder fehlen („Bilder aus Dokumenten folgen später“),
  ebenso Live-Objekte innerhalb einer freien Folie (`slideElements` erlaubt `live`, `RenderScreen` verwirft es).
- Text hat nur Größe, fett, kursiv, Ausrichtung und „Grau“. Keine Schriftfarbe, keine Hintergrundfarbe, keine Schriftart,
  kein Zeilenabstand, keine Aufzählung.
- Katalog der Platzhalter: nur Firmenzeile, Datum, Titel, Dokumentname (`slideCatalog`). Keine Messwerte.
- Der Editor (`document_edit.gohtml` 155 Zeilen, `pdh-docedit.js` 118 Zeilen, `documents_edit.go` 772 Zeilen) ist eine
  **Tabelle mit Zeilen je Objekt** und einer Ziehfläche in Millimetern. Kein Ebenen-Menü, kein Rückgängig, keine
  Mehrfachauswahl, keine Ausrichtungshilfen außer Einrasten (1,2 mm), keine Folienübersicht (nur eine Seite je Folie).

**Rechte:** Seit Migration 416 gilt **`forms.slides`** („Folien des Infobildschirms gestalten“, Kategorie Formulare,
mit Abteilungsebene) statt `terminal.slides.edit`. Das Recht `terminal.slides.edit` steht noch in `AGENTS.md`
und in den Testnamen. Schreibrouten stehen in `gateRules` (`perm_gate.go`, Zeile 624 ff.). Schoner-Freigabe:
`screensaver.release` und zusätzlich `forms.slides` überall (`mayReleaseSaver`). Sicht: Terminal mit den Rechten des
Terminal-Benutzers, Schoner nur freigegebene Folien und von außen nur Folien ohne Daten (`slide_viewer.go`,
`slideIsData`). Anzeigezeiten je Folie über `doc_show_rules` (`slide_rules.go`).

**Parallel in Arbeit (0.82.331, Worktree `D:\pdh-folien`, nur gelesen):** Die Textfolie bekommt Hintergrundfarbe,
Schriftfarbe und Schriftart. Migration 437 (`text_bg`, `text_fg`, `text_font` an `terminal_slides`, Farben nur
`#rrggbb`, Schriftart nur aus fester Liste `system, arial, verdana, serif, mono`), Formular mit Farbfeld,
Farbfeldern aus einer festen Liste, Vorschau und **Kontrastwarnung unter 3 : 1**; Standard Hellgrau auf Schwarz mit
Systemschrift. **Darauf baut dieser Entwurf auf:** dieselbe Schriftliste, dieselbe Farbregel (nur `#rrggbb`),
dieselbe Kontrastprüfung. Im neuen Designer werden daraus Eigenschaften jedes Textobjekts (Abschnitt 3.2). Die
Spalten bleiben für die feste Art „Text“ bestehen; sie werden nicht angefasst.

### 1.2 Etiketten

Etiketten-Designer (`internal/web/label_designer.go` 563 Zeilen, `label_designer.gohtml` 241 Zeilen mit eigenem
Skript in der Seite, `labels.go`, `label_print.go`, `label_fields.go`, `label_docs.go`). Seit D5 sind die Vorlagen
Dokumente der Arten `label.part`, `label.asset`, `label.it`, `label.kanban`; jedes Speichern ist eine neue, sofort
freigegebene Revision. Die alte Tabelle `label_templates` (Migration 320) bleibt als Rückfall
(`forms.fallback.labels`). Eigene Größe in Millimetern (20 bis 210 × 10 bis 297). Objekte: Text, Feld, QR-Code,
Logo. Ausgaben: Browser, PDF (Netzwerkdrucker), **Zebra (ZPL)**, **DYMO**, A4-Kanban. Die Zeichner für ZPL, DYMO und
PDF sind eigener Code; das Dokument liefert nur die Objekte. Rechte: eigenes Recht des Etiketten-Designers; Änderungen
nur dort, nicht in der allgemeinen Formularverwaltung (Änderungsprotokoll 604 bis 614).

### 1.3 Formulare (Ausfüllformulare D9)

Art `form.fill` mit `Definition.Fill` (`document/fill.go`, `fill_answers.go`, `forms.go`), Eingabeobjekte
`in.text`, `in.number`, `in.date`, `in.choice`, `in.check`, `in.photo`, `in.sign`, `in.ref` (`protocol/template.go`).
Bearbeitung heute: die Dokumenten-Tabelle mit dem zusätzlichen Block „docEditFill“ in `document_edit.gohtml`.
Ausfüllen: `forms_fill_pages.go` (1438 Zeilen), `pdh-formfill.js` (307 Zeilen), Seiten `/forms`, `/forms/instances`.
Antworten in eigenen Tabellen, Abgabe mit `request_once`, Foto und Unterschrift, PDF (`forms_fill_pdf.go`),
Ablage und Versand über das Ereignis `form_submitted` (`forms_deliver.go`). **D9d** (Terminal-Darstellung, Offline
der App) steht aus. Rechte: `forms.view` (ausfüllen), `forms.create`, `forms.release`, `forms.admin`, `forms.print`.

### 1.4 Protokolle, Scheine, Berichte, Mails

Protokoll-Vorlagen: Paket `internal/modules/protocol` (`template.go` 227 Zeilen, `render.go` 759 Zeilen, PDF-Zeichner,
Elemente Text, Feld, Tabelle, KPI, Bild, Fotos, Linie, Kasten, Unterschrift, Dokumentenkopf, Historie,
Seitenzahl, Datum). Seiten und Auslöser in `protocol_*.go` (rund 3 600 Zeilen: Aufträge, Regeln, Versand, Mail).
Dokumentarten `protocol.maintenance` und `protocol.time` (Freigabe und Archiv Pflicht, PDF), `schedule.shift`
(Schichtplan mit Sonderobjekt Planraster), `mail.*` (fünf Mailvorlagen), Scheine (`forms_scheine.go`).
Bearbeitung: **dieselbe Dokumenten-Tabelle** `document_edit.gohtml` und `document_special.gohtml` (Sonderarten).
Daneben gibt es feste Druckblätter ohne Designer (`kanban_print.gohtml`, `purchase_report.gohtml`,
`setup_report.gohtml`, `inventory_campaign_print.gohtml`). Die bleiben außerhalb dieses Entwurfs.

### 1.5 Tabelle: Überschneidungen und Unterschiede

| | Folie | Etikett | Formular (Ausfüllen) | Protokoll / Mail / Plan |
|---|---|---|---|---|
| Modell | `document.Definition`, Art `slide` | `Definition`, Arten `label.*` | `Definition` + `Fill`, Art `form.fill` | `Definition`, Arten `protocol.*`, `mail.*`, `schedule.shift` |
| Einheit | Prozent der Folie (Quelle mm, 320 × 180) | mm, frei 20 bis 210 | mm, A4 | mm, A4 (A3 quer beim Plan) |
| Editor | Dokumenten-Tabelle + Ziehfläche | eigene Seite mit eigenem Skript | Dokumenten-Tabelle + Block | Dokumenten-Tabelle |
| Ausgabe | Bildschirm (`ScreenDoc`, `drawDoc`) | Browser, PDF, ZPL, DYMO | Ausfüllseite, PDF | PDF, Mail |
| Datenfelder | Firma, Datum, Titel | Felder der Etikettenart | Bezug (Anlage, Teil …) | Katalog der Art, Tabellen |
| Besonderes | Live-Objekte, Zeitregeln, Schoner | Druckerauflösung, Rotation | Eingabe, Unterschrift, Foto, Offline | Kopf, Seitenumbruch, Wiederholung |
| Freigabe | sofort (Firmendokument) | sofort | wie Protokoll | Prüfen und Freigeben, Archiv |
| Recht | `forms.slides` | eigenes Recht | `forms.create`, `forms.release` … | `forms.create`, `forms.release` … |

**Gemeinsam:** Modell, Tabellen, Revisionen, Validierung (`document.Validate`), Katalog je Art, Freigabe,
Vererbung, Auslöser. **Verschieden:** Bearbeitungsfläche (drei Stück), Einheit der Wiedergabe, Ausgabezeichner
(vier), Eingabeobjekte. Der Kern liegt also im **Editor und in den Ausgabezeichnern**, nicht im Modell.

## 2. Zielbild

### 2.1 Auswahl

**A: PowerPoint-Stil (Zeichenfläche).** Frei platzierbare und skalierbare Objekte auf einer Seite im Seitenverhältnis
der Art. Folienübersicht (bei Mehrseitigem), Eigenschaften-Leiste, Ebenen, Raster und Ausrichten, Vorschau,
Duplizieren, Vorlagen.

**B: Word-Stil (Fließtext).** Ein Text fließt von oben nach unten mit Überschrift, Absatz, Liste, Fett, Farbe, Bild.

**Empfehlung: A als Kern, Word-Funktionen nur innerhalb des Textobjekts.** Begründung:

- Das bestehende Modell ist schon positionsbasiert (X, Y, B, H). A ist die Fortsetzung, B wäre ein zweites Modell.
- Folien und Etiketten brauchen feste Positionen (Wandbildschirm, Etikett 50 × 30 mm). Nur Protokolle und Formulare
  fließen teilweise; dafür gibt es schon Tabellen, Wiederholbereiche und Seitenumbruch.
- Der Anwender denkt in Folien (PowerPoint). Ein Textobjekt mit Überschrift, Absatz, Aufzählung, Fett und Farbe deckt
  den Word-Wunsch ab, ohne das Modell zu verdoppeln.

### 2.2 Gemeinsamer Kern

Ein Skript `web/static/ui/pdh-designer.js` (mit `pdh-designer.css`) für alle Arten:

- Zeichenfläche mit Objekten: ziehen, Größe an Griffen, Drehen nur wo das Profil es erlaubt (Etikett).
- Mehrfachauswahl (Rahmen aufziehen, Umschalt + Klick), Gruppieren, Ausrichten (links, Mitte, rechts, oben, Mitte,
  unten), gleichmäßig verteilen, gleiche Größe.
- Raster und Einrasten, Hilfslinien an Rändern und Nachbarobjekten, Zoom und Anpassen.
- Ebenen (nach vorn, nach hinten, Liste mit Namen, ausblenden, sperren).
- **Rückgängig und Wiederholen** (Strg+Z, Strg+Y), mindestens 50 Schritte.
- Eigenschaften-Leiste rechts je Objekt (Abschnitt 3.2), Seitenleiste links mit Seiten bzw. Folien und Objektliste.
- Einfügebereich für **Datenfelder und Platzhalter** aus dem Katalog der Art (nur Positivliste, wie `Catalog`).
- Vorschau mit Beispieldaten (Etikett, Protokoll: wie heute; Folie: Wiedergabe mit dem Player).
- Tastatur: Pfeile verschieben (Umschalt: größere Schritte), Entf, Tab durch Objekte, Strg+D duplizieren, Strg+C und V.
- Berührung: ziehen und vergrößern mit dem Finger, große Griffe (mindestens 24 px), kein Hover nötig.
- Barrierefreiheit: jedes Objekt ist ein fokussierbares Element mit Rolle und Beschriftung (wie `de-box`); jede
  Aktion auch per Tastatur; die Objektliste ist die Alternative zur Fläche.
- Speichern: Entwurf wird beim Bearbeiten lokal gehalten (Zwischenspeicher im Browser) und beim Speichern als neue
  Revision geschrieben. Verlassen mit offenen Änderungen fragt nach. Keine Änderung geht bei Verbindungsabbruch verloren.

Der Kern kennt **kein** Wissen über Zebra, PDF oder Bildschirm. Er arbeitet auf der Definition (JSON) und ruft das
Profil der Art.

### 2.3 Profile je Dokumentart

Ein Profil legt fest: Seitengröße und Einheit, erlaubte Objekttypen, erlaubte Eigenschaften, Katalog, Ausgabezeichner.

| Profil | Seite und Einheit | Objekte | Ausgabe |
|---|---|---|---|
| Folie | 16:9 (4:3), Prozent der Folie, Schrift in Prozent der Breite | Text, Bild, Form (Kasten, Linie, Ellipse), Uhr/Datum, Kennzahl/Messwert, Grafana-Feld, Vorgangsliste, Statistik, Schichtplan u. a. (Live-Objekte), QR-Code | `ScreenDoc` und Player (Terminal, Wandbildschirm, Schoner) |
| Etikett | mm, frei, Drucker-Auflösung (203/300 dpi), Drehung 0/90 | Text, Feld, QR, Barcode, Logo, Linie, Kasten | Browser, PDF, ZPL, DYMO |
| Formular | A4/A5 mm, mehrere Seiten, Kopf und Fuß | Text, Feld, Tabelle, Eingabefelder (`in.*`), Unterschrift, Foto, Linie, Kasten | Ausfüllseite (Handy, Terminal), PDF |
| Protokoll / Schein / Mail / Plan | A4 mm (Plan A3), Master, Wiederholbereiche, Seitenumbruch | wie heute | PDF, Mail |

Neue Arten (Messwert, Uhr, QR in Folien) brauchen **einen Eintrag im Profil** und **einen Zeichner**, sonst nichts.

### 2.4 Anforderungen (gelten für alle Pakete)

- Bedienbar mit Maus, Touch und Tastatur. Getestet bei 1024 und 1366 px sowie auf einem Tablet; Handy nur Vorschau
  und kleine Änderungen (Text, Bild tauschen), nicht die volle Gestaltung.
- Speichern ohne Datenverlust (s. o.); Revisionen bleiben, Rückfall auf die vorige Revision ist möglich.
- **Wiedergabe pixelgleich zur Vorschau:** Die Vorschau im Editor benutzt **denselben** Zeichencode wie der Player
  (gemeinsame Funktion, kein zweiter Zeichner). Skalierung nach Seitenverhältnis über `aspect-ratio` und `cqw`;
  mehrere Auflösungen (1280 × 720, 1920 × 1080, 3840 × 2160, Hochformat-Wandbildschirm als Zusatzprofil später).
  Prüfung mit Bild-Snapshots bei drei Größen.
- **Abwärtskompatibel:** Alte Folien (Live-Objekt über die ganze Fläche), alte Etiketten, Protokolle laufen unverändert
  (`Decode` liest Schema 1, neue Felder sind optional). Neue Revisionen schreiben Schema 1 mit zusätzlichen,
  optionalen Feldern; Schema 2 nur, wenn ein Bruch unvermeidbar ist. Rückfallschalter `forms.fallback.*` bleiben bis
  zum Aufräumpaket.
- **Offline-Fähigkeit des Terminals:** Die Folienliste samt Bildern liegt im Zwischenspeicher des Players. Neue
  Objekte (Bilder) müssen **mit der Folie** geliefert werden, nicht nachgeladen von fremden Adressen. Keine Schriften
  und Skripte von außen (kein CDN, keine Schriftdienste); nur die Systemschriften der Liste aus 0.82.331 und ggf.
  eine mitgelieferte, lizenzfreie Schrift im Programm.
- **Sicherheit:** Keine freie HTML- oder CSS-Eingabe. Jeder Wert ist eine Zahl, ein Wert aus fester Liste, ein
  `#rrggbb`-Wert oder ein Text, der nur über `textContent` ausgegeben wird. Platzhalter nur aus dem Katalog der Art.
  Bilder: Typ und Inhalt am Server prüfen (`http.DetectContentType`, wie heute), Größenbegrenzung, Auslieferung nur
  über geprüfte Route mit Sicht-Prüfung. Live-Objekte prüfen bei jedem Anzeigen die Rechte des **Betrachters**, wie
  bisher (Folie mit Daten zählt für den Schoner von außen als Datenfolie).
- **Rechte:** Bearbeiten wie heute je Art (`forms.slides` für Folien, Etikett-Recht, `forms.create`/`forms.admin` für
  Formulare und Protokolle, Freigabe `forms.release`). Sicht der Folien wie bisher. Der Designer ist **kein neues Recht**
  (Frage 4).
- **Oberfläche:** Editor in Fiori und Fluent, hell und dunkel, nur Variablen aus `tokens.css`; die **Folie selbst ist
  Nutzdaten** und folgt dem Stil nicht (eigene Farben). Handbuch (Kapitel „Infobildschirm“, „Etiketten“, „Formulare“,
  „Protokolle“, neues Kapitel „Designer“), Hilfefiguren, Texte über `pdhT` und `t`.
- Menüband im neuen Rahmen: Aktionen des Designers (Speichern, Rückgängig, Ausrichten, Vorschau, Prüfen) als Seitenaktionen
  (`page_actions.go`), nichts in der Kopfzeile.

## 3. Technik

### 3.1 Datenmodell (Erweiterung von `document.Definition` und `protocol.Element`)

Heute: `Pages[].Body []Element` mit Typ, X, Y, W, H, Text, Style (Größe, fett, kursiv, Ausrichtung, Grau), `Live`.
Neu (alles optional, Schema bleibt 1):

- `id` (Kurzkennung je Objekt, stabil über Revisionen, für Auswahl, Ebenenliste und Vergleiche),
- `z` (Ebene; Reihenfolge im Feld bleibt Standard), `locked`, `hidden`, `name`,
- `rot` (Drehung in Grad, nur Etikett 0/90/180/270),
- `Style` erweitert: `fg`, `bg` (`#rrggbb`), `font` (Schlüssel aus fester Liste), `line` (Zeilenabstand), `valign`,
  `border` (Breite, Farbe), `radius`, `opacity` (0 bis 100),
- Textobjekt: Absätze als **kurze Liste von Läufen** (`runs`: Text, fett, kursiv, Farbe) und Absatzart
  (`p`, `h1`, `h2`, `li`); **kein HTML**, die Wiedergabe baut DOM-Knoten selbst,
- Objekt `image`: Verweis auf ein **Bild-Asset** (`asset` = Kennung), Anpassung (`fit`: einpassen, füllen, strecken),
  Alternativtext,
- Objekt `qr`: Quelle (Feld oder fester Text),
- Live-Objekte in freien Folien: wie `protocol.Live`, aber mit beliebiger Größe und Position (nicht nur über die
  ganze Fläche); neue Arten **Kennzahl/Messwert** (ein Messwert, Einheit, Schwellfarbe) und **Uhr/Datum** (Format aus
  Liste, Zeitzone des Servers),
- Seitenvorlage (`Master`) bekommt Hintergrund (`bg`, Bild) und Standardschrift; so setzt eine Folie „schwarz mit
  Hellgrau“ **einmal** für alle Objekte.

`Validate` wird je Profil erweitert (Anzahl, Bereiche, erlaubte Typen, Katalog, Farben, Schriftliste, Asset-Besitz).
Obergrenzen bleiben (`maxObjects` 500, Textlänge).

**Bild-Assets:** neue Tabelle `doc_assets` (Kennung, Dokument, Typ, Größe, Inhalt als `bytea`, Prüfsumme, Besitz über
das Dokument). Upload über die vorhandene Bildverkleinerung (`pdh-image.js`; für Folien mit Wahl „volle Auflösung“, wie
heute im Formular der Bildfolie, siehe `noShrinkInputs`) und prüfende Route; Auslieferung wie `/terminal-slides/{id}/image`
mit Sichtprüfung. Beim Löschen eines Objekts bleibt das Asset bis zum Aufräumen (Revisionen verweisen darauf). Das
**Anhangssystem** (Dokumente an Datensätzen) bleibt Quelle für Dateien, die schon an einer Anlage hängen: „Bild aus
Anlage“ legt beim Einfügen eine Kopie als Asset an (nie ein Verweis auf eine Datei, deren Rechte sich ändern).

### 3.2 Eigenschaften je Objekttyp (Auszug)

- **Text:** Schriftart (Liste), Größe, fett, kursiv, Farbe, Hintergrund, Ausrichtung (links, Mitte, rechts), senkrecht,
  Zeilenabstand, Absatzart (Überschrift, Absatz, Aufzählung), Kontrastwarnung unter 3 : 1 (wie 0.82.331).
- **Bild:** Anpassung, Rahmen, Ecken, Alternativtext, „Bild ersetzen“.
- **Form:** Füllung, Rand, Ecken, Transparenz, Linienstärke.
- **Live-Objekt:** die Einstellungen der bisherigen Folienart (Anlagen, Zeitraum, Abteilungen, Schichtplan, URL usw.)
  im selben Aufbau wie das Formular heute; Messwert: Quelle, Einheit, Nachkommastellen, Schwellen und Farben.
- **Alle:** Position und Größe (Zahlenfelder in Prozent bzw. mm), Ebene, sperren, ausblenden.

### 3.3 Skripte und Dateien

- Neu: `web/static/ui/pdh-designer.js` (Kern), `pdh-designer.css`, je Profil ein kleines Skript
  `pdh-designer-slide.js`, `-label.js`, `-form.js`, `-protocol.js` (Objektliste, Eigenschaften, Einfügen).
  **Nichts inline in `base.gohtml`** (`TestBaseInlineBudget`), **keine Vorlagen-Syntax** in `web/static/ui/`
  (`TestUIFilesNoTemplateSyntax`). Werte kommen über `pdh-boot` (`PDH_BOOT`), Texte über `pdhT("…")`.
- Die Zeichenfunktion der Folie wird aus `pdh-slides.js` in ein eigenes, vom Player **und** Editor geladenes Skript
  (`pdh-slide-draw.js`) gezogen. Das ist die Zusage „pixelgleich“.
- Server: Profile als Go-Struktur im Paket `document` (neben `KindInfo`: erlaubte Eigenschaften, Katalog); Handler in
  `internal/web/designer_*.go` (Laden, Speichern als Revision, Asset-Upload); `documents_edit.go` bleibt, bis die
  Profile gleichwertig sind.
- Farben und Schriften des Editors nur aus `tokens.css`; feste Farbwerte nur in den Nutzdaten (`TestColorLiteralsRatchet`
  darf nicht steigen: Standardfarben der Folie kommen aus dem Server).

### 3.4 Wiederverwendung

Bildverkleinerung und Upload (`pdh-image.js`, Prüfung am Server wie `slideMaxImageBytes`); Live-Objekte und ihre
Rechteprüfung (`slide_doc.go`, `slide_viewer.go`); Grafana-Einbettung (`grafanaFrameUrl` im Player); Etikettenzeichner
(`label_designer.go`, ZPL/DYMO/PDF) und PDF-Zeichner (`protocol/render.go`); Revisionen, Freigabe, Vererbung
(`document`); Einrasten und Ziehen (`pdh-docedit.js`, `pdh-raster.js` als Vorbild für Berührung und Tastatur);
Farbwahl und Kontrastprüfung aus 0.82.331.

### 3.5 Speicher- und Versionsstrategie

Jedes Speichern = neue Revision (Fingerabdruck; unveränderte Definition erzeugt keine neue). Folien und Etiketten sind
Firmendokumente und sofort freigegeben; Protokolle und Formulare behalten Prüfen und Freigeben (`forms.release`).
Gleichzeitiges Bearbeiten: Revisionsnummer wird beim Speichern geprüft; bei Abweichung Meldung „Ein anderer hat
gespeichert“ mit Wahl (neu laden oder trotzdem speichern als weitere Revision). Zwischenstand im Browser (nicht auf
dem Server), damit Entwürfe keine Revisionen füllen.

### 3.6 Tests

- Unit: Modell, Validierung (Typen, Bereiche, Farben, Schriften, Platzhalter), Dekodierung alter Definitionen (Goldens),
  Umwandlung Folie-Alt → Folie-Neu (Prozent, Schriftgröße).
- Strukturtests: kein Inline-Block, keine Vorlagen-Syntax in `web/static/ui/`, jede Art hat ein Profil, jedes Profil hat
  einen Zeichner (Wächter wie `TestEveryPageExactlyOneTemplate`), `TestHelpChaptersMatch`, Rechte-Hierarchie
  unverändert.
- Wiedergabe: Schnappschüsse der `ScreenDoc` und des Players mit Browserprüfung bei drei Auflösungen; ZPL-Goldens
  (Text-Ausgabe, Zeichen für Zeichen) und PDF-Vergleich der Etiketten und Protokolle **vor und nach** der Umstellung
  (Gleichheitsnachweis wie `render_equal_test.go`).
- Integration: Speichern, Revision, Freigabe, Sicht im Schoner (von außen nur ohne Daten), Asset-Auslieferung mit und
  ohne Recht.
- Browser: Editor mit Maus, Tastatur und Berührung; Fiori und Fluent, hell und dunkel; Breiten 1024 und 1366 px.

### 3.7 Risiken

- **ZPL/DYMO-Genauigkeit:** Der Kern darf die Umrechnung nicht verändern. Gegenmaßnahme: Zeichner bleiben, Goldens vor
  Umstellung, Etikett erst im zweiten Paket, Rückfallschalter bleibt.
- **Datenmodellwechsel:** zusätzliche optionale Felder statt neues Schema; `DisallowUnknownFields` in `Decode` heißt:
  **ein älterer Server liest neue Revisionen nicht**. Im Verbund (zwei Server, Zeuge) deshalb erst Server und Zeuge
  auf die neue Version, dann neue Revisionen schreiben (Versionsschranke beim Speichern).
- **Formular im Terminal und Offline (D9d):** Der Kern ändert nur die Gestaltung, nicht die Ausfüllseite. Offline-Entwurf
  nutzt die Revision, die beim Start galt; Revisionswechsel während eines offenen Entwurfs braucht eine Regel
  (Entwurf bleibt auf seiner Revision).
- **Freigabe-Workflow:** Folien und Etiketten sind sofort freigegeben, Formulare und Protokolle nicht. Der Kern hat
  deshalb **keinen** eigenen Freigabe-Weg, sondern ruft den der Art. `forms.release` bleibt unberührt.
- **Aufwand und Größe des Editors:** Das Hauptrisiko des Dokumenten-Designers (D2) war schon so benannt. Gegenmaßnahme:
  klein beginnen (Folie), Funktionen nur, wenn ein Profil sie braucht, Kern ohne Fremdbibliothek.
- **Live-Objekte in freien Folien:** Datenfolie-Regel für den Schoner (Folie mit mindestens einem Live-Objekt ist
  Datenfolie), Last (jedes Objekt fragt Daten), Rechte des Betrachters je Objekt.
- **Textfolie 0.82.331:** Zwei Wege für Hintergrund und Farbe (Spalten der Art „Text“ und Eigenschaften im Designer).
  Gegenmaßnahme: Die Art „Text“ bleibt als einfacher Einstieg; im Designer kann man sie **in eine Eigene Folie umwandeln**
  (einmalig, mit Hinweis).
- **Rechte-Abbildung:** Zwei Namen im Umlauf (`terminal.slides.edit` in `AGENTS.md`, `forms.slides` im Code). Die
  Handbuch- und Doku-Texte werden im Paket 1 bereinigt.

## 4. Pakete, Reihenfolge, Aufwand

Versionen ab 0.82.333; jede ein eigenes Paket mit Entwurfsabgleich, Prüfung (auch Codex), Tests, Browserabnahme,
Handbuch und Änderungsprotokoll. Versionsnummern gelten, soweit sie bei Merge frei sind; **0.90.0 vergibt nur der
Anwender.** Migrationsnummern nach 437 beim Bau gegen `origin/main` prüfen. Aufwand in Arbeitstagen, grob.

| Nr. | Paket | Inhalt | Aufwand | Version |
|---|---|---|---|---|
| 0 | Kern und Modell | `pdh-designer.js` mit Fläche, Auswahl, Ausrichten, Ebenen, Rückgängig, Tastatur, Berührung; Modellfelder (Abschnitt 3.1), Profilstruktur, `doc_assets`, gemeinsame Zeichenfunktion der Folie; noch keine Art umgestellt (Prüfseite) | 6 bis 8 | 0.82.333 |
| 1 | Profil Folie | „Eigene Folie“ im neuen Editor: Text (mit Farbe, Schrift, Hintergrund), Bild, Form, Uhr/Datum; Player zeichnet Bilder; Folienübersicht, Vorlagen („Titel“, „Titel und Bild“, „Zwei Spalten“), Duplizieren; Umwandlung der Art „Text“ | 7 bis 9 | 0.82.334 |
| 2 | Folie: Datenobjekte | Live-Objekte in freier Fläche (Vorgangsliste, Statistik, Grafana, Plan …), neue Objekte Kennzahl/Messwert und QR; Datenfolie-Regel im Schoner; Vorlagenbibliothek | 6 bis 8 | 0.82.335 |
| 3 | Profil Etikett | Etiketten-Designer auf den Kern; Drehung, Barcode, Druckerauflösung, Vorschau je Drucker; ZPL/DYMO/PDF-Goldens vor und nach | 6 bis 8 | 0.82.336 |
| 4 | Profil Formular | Eingabeobjekte im Kern (`in.*`), Seiten, Pflichtfelder, Unterschrift und Foto; D9d bleibt eigenes Paket | 5 bis 7 | 0.82.337 |
| 5 | Profil Protokoll, Schein, Mail, Plan | Master, Tabellen, Wiederholbereiche, Seitenumbruch, Sonderobjekte; Gleichheitsnachweis PDF | 8 bis 10 | 0.82.338 und 0.82.339 |
| 6 | Aufräumen | alte Tabellen-Editoren, Rückfallschalter, `label_templates`-Pfad und Doppelungen entfernen (nur wenn Profile gleichwertig und Abnahme erfolgt); Handbuch-Bereinigung | 3 bis 4 | 0.82.340 |

Gesamt etwa 41 bis 54 Arbeitstage. Pakete 1 und 2 liefern dem Anwender den Wunsch aus dem Auftrag (Folien wie
PowerPoint); 3 bis 5 sind die Ausweitung auf „einen Designer für alles“ und können jederzeit angehalten werden, ohne dass
etwas halb fertig bleibt (je Art läuft der alte Editor weiter, bis das Profil gleichwertig ist).

**Empfohlene Reihenfolge:** Folie, Etikett, Formular, Protokoll. Gründe: kleinstes Risiko zuerst (kein ZPL, kein
Archiv); der Anwender merkt den Gewinn sofort; Etikett folgt, weil dort die Genauigkeit am empfindlichsten ist und
der Kern dann schon erprobt ist; Formular und Protokoll zuletzt, weil Freigabe und Archiv und D9d daran hängen.

**Migrationspfad:** Bestehende Folien, Etiketten, Formulare und Protokolle bleiben lesbar; je Dokumentart wird erst
umgestellt, wenn deren Profil die heutigen Funktionen abdeckt (Abnahmeliste je Art: alle Objekttypen, alle Ausgaben,
Goldens grün). Alte Editoren bleiben bis Paket 6 erreichbar (Link „Alter Editor“), dann entfallen sie. Kein Zwang zur
Umwandlung vorhandener Dokumente: sie werden beim ersten Speichern im neuen Editor (wenn nötig) umgewandelt.

### 4a. Pakete nach den Entscheidungen (gilt vor der Tabelle oben)

Reihenfolge bleibt, die Pakete bauen aufeinander auf. Änderungen durch die Entscheidungen:

| Paket | Änderung | Aufwand neu |
|---|---|---|
| 0 Kern und Modell | zusätzlich **Bereich „Design“** (Navigation, `bereich.design`, fünf `design.*`-Rechte und `design.dashboards_global`, Einordnung in `hierarchy.go`, Migration mit 1:1-Abbildung der bisherigen Rechte, Handbuch „Administration“, Rollenvorgabe) und Arbeitsplatz-Rahmen (Baum, Menüband, Eigenschaften); Alt-Seiten verweisen darauf, alte Rechte gelten im Übergang mit | 12 bis 15 Tage |
| 1 Profil Folie | zehn Grundfunktionen im Textobjekt, **mitgelieferte Schrift** samt PDF-Einbettung, Import-Seite unter Einstellungen (Formatvorlagen, Schriften, Bausteine) | 9 bis 12 Tage |
| 2 Folie: Datenobjekte | Live-Objekte auch im **Schoner** innerhalb der Abteilungsgrenze (Datenfolie-Regel bleibt); Vorlagen-/Bausteinbibliothek gemeinsam (Entscheidung 7) | 6 bis 8 Tage |
| 3, 4, 5 Etikett, Formular, Protokoll | je mit **Bestandsmigration**: Werkzeug und Zähler „X von Y Vorlagen im neuen Format“, Gleichheitsnachweis | wie Tabelle |
| 6 Aufräumen | alte Editoren, Rückfallschalter und die alten Rechte für die Gestaltung erst, wenn **(neue Editoren aktiv) UND (Zähler im Arbeitsplatz zeigt: alle Vorlagen, Formulare usw. migriert)**; vorher nur Hinweis „Alter Editor“ | 3 bis 4 Tage |
| G1 bis G3 | Freigabe nach **Abteilungszuordnung und `design.dashboards_global`** statt `statistics.render` | wie 5b |
| W1 bis W3 | Wissensfassungen: **alte Textfassungen bleiben**, neue gestaltete Fassungen bekommen **neue Revisionsnummer**; **Quellen der Vorschriften Pflicht** (Objekt Rechtsquelle); Signaturen: **Unterschrift und E-Mail-Signatur bauen**, digitale Signatur nur als Freigabevermerk | wie 5c |
| K1 | unbestätigt (Empfehlung), Rechte der globalen Vorlage nun `design.admin` statt `forms.admin` | wie 5d |

Gesamtaufwand ungefähr 93 bis 120 Arbeitstage; jedes Paket einzeln prüf- und merge-fähig. Versionen ab 0.82.333 nach Reihenfolge der
Merges; **0.90.0 vergibt nur der Anwender.**

### 4b. Migration des Bestands und Abschaltung

Jedes Profilpaket (1, 3, 4, 5) liefert ein **Migrationswerkzeug** (wiederholbar, je Dokument eine Transaktion, Gleichheitsnachweis:
neu gezeichnetes Ergebnis gleich altem). Der Arbeitsplatz zeigt je Art „migriert x von y“ und „neuer Editor aktiv: ja/nein“. Ein
Dokument, das nicht migrierbar ist, bleibt im alten Weg und blockiert die Abschaltung dieser Art mit Namen in der Liste.

## 5. Fragen an den Anwender (beantwortet am 22.12.2026, siehe Abschnitt 0a; Wortlaut der Fragen zur Nachvollziehbarkeit)

Alle zehn Hauptfragen sind beantwortet (Frage 9 nur zur Pflicht der Quellen bei Wissen; Messwert-Quellen offen). Die Empfehlungen
unter den Fragen 4 und 10 sind durch die Entscheidungen **ersetzt** (eigene Rechte, eigener Bereich).

1. **Ein Kern oder Editoren nur angleichen?** Empfehlung: **ein Kern** mit Profilen. Angleichen führt zu vier Editoren,
   die auseinanderlaufen.
2. **Reihenfolge?** Empfehlung: Folie, Etikett, Formular, Protokoll (Abschnitt 4).
3. **Wann alte Editoren abschalten?** Empfehlung: erst nach Abnahme **jeder** Art und wenigstens einem Monat Betrieb;
   bis dahin Link „Alter Editor“ und Rückfallschalter.
4. **Ein Recht „Designer“ oder die Rechte je Dokumentart behalten?** Empfehlung: **behalten** (`forms.slides`,
   Etikett-Recht, `forms.create`/`forms.admin`), weil Abteilungsebene und Hierarchie je Art schon stimmen und niemand
   ausgesperrt wird. Das Recht in `AGENTS.md` wird auf `forms.slides` berichtigt.
5. **Word-Funktionen im Textobjekt:** Welcher Umfang? Empfehlung: Überschrift, Absatz, Aufzählung, fett, kursiv, Farbe,
   Ausrichtung; keine Tabellen im Text und keine Zahlenaufzählung (Tabellen gibt es als eigenes Objekt).
6. **Schriften:** Nur Systemschriften der Liste (Systemschrift, Arial, Verdana, Serif, Mono) oder eine mitgelieferte
   freie Schrift (z. B. eine serifenlose Schrift für den Wandbildschirm)? Empfehlung: **zunächst nur die Liste aus
   0.82.331**; eine mitgelieferte Schrift erst, wenn der Wandbildschirm sie braucht (Lizenz und Größe prüfen).
7. **Gemeinsame Vorlagenbibliothek und Bausteine** (Titelzeile, Firmenfuß, Kontaktblock) für alle Arten? Empfehlung:
   **ja, ab Paket 2**: Bausteine als Gruppen von Objekten, je Art gefiltert; Firmenvorlagen bleiben Sache der
   Vererbung (D3).
8. **Live-Objekte in freien Folien und Schoner:** Eine Folie mit Daten-Objekt gilt für den Schoner von außen als
   Datenfolie (wird dort nicht gezeigt). Recht so? Empfehlung: **ja**.
9. **Messwert-Objekt:** Welche Quellen zuerst (Energiedaten, Messwerte aus der Anlage, Explorer-Werte)? Empfehlung:
   Messwerte der Anlagen und Energiedaten; Explorer-Werte später. Anzeige mit Einheit, Schwellfarbe, Zeitstempel
   („Stand“), bei veraltetem Wert ausgegraut.
10. **Eigener Bereich „Design-Arbeitsplatz“ oder Aufruf aus den vorhandenen Seiten?** Empfehlung: **ein Arbeitsplatz als
    Verwaltungsseite unter dem vorhandenen Bereich der Formulare, kein eigener Bereich der Seitenleiste** (Abschnitt 5a).
    (Folien bleiben **eine Seite** ohne Animationen und Übergänge; die Wiedergabeliste ordnet die Folien.)

## 5a. Präzisierung des Anwenders: „Quasi Druck Design Workplace“ (Design-Arbeitsplatz)

**Entschieden (22.12.2026): Variante X, eigener Bereich „Design“** mit `bereich.design` und `design.admin` (Abschnitt 0a, 0b). Die
Empfehlung „Y“ am Ende dieses Abschnitts ist überholt; `/documents` und die Seiten der alten Editoren bleiben bis zur
Abschaltung (Entscheidung 3) erreichbar und verweisen auf den Bereich.

Wunsch (wörtlich): „Quasi Druck Design Workplace“. Gemeint ist **ein zentraler Platz im PDH**, an dem man alle
Vorlagen **verwaltet, gestaltet und druckt** (Arbeitstitel: Druck- und Design-Arbeitsplatz, englisch Design-Workplace).

### Bestand dazu

Es gibt schon eine zentrale Liste: `/documents` (`DocumentList`, „Formularverwaltung“, `documents.gohtml`) mit allen
Dokumentarten, Nummern, Revisionen, Freigabe, Vererbung und Regeln. Daneben stehen die eigenen Seiten
`/terminal-slides` (Folien), der Etiketten-Designer und die Formulare `/forms`. Der Arbeitsplatz ist also kein
Neubau der Verwaltung, sondern die **Verbindung** dieser Teile mit dem gemeinsamen Editor.

### Aufbau (wie „Seitenaufbau Baum + Detail“ und neuer Rahmen)

- **Links Bibliothek als Baum:** nach Dokumentart (Folien, Etiketten, Formulare, Protokolle, Scheine, Mails, Pläne,
  Druckblätter, Dokumentvorlagen), darunter Ordner und Vorlagen; Suche, Filter Status (Entwurf, freigegeben, veraltet),
  „nur meine Abteilung“. Der Baum ist der vorhandene Baum-Baustein (Ziehen, Auf- und Zuklappen).
- **Mitte Zeichenfläche** des gemeinsamen Kerns; ohne Auswahl die Liste/Karten der Vorlagen mit Vorschaubild.
- **Rechts Eigenschaften** (Objekt, Seite, Dokument, Verlauf); ausgegraut, was die Person je Profil nicht darf.
- **Menüband oben** (Vorgabe neuer Rahmen: alle Funktionen im Menüband, nichts in der Kopfzeile): Start (Neu, Neu aus
  Vorlage, Speichern, Rückgängig), Einfügen (Objekte, Bausteine, Datenfeld), Anordnen (Ausrichten, Ebenen), Ansicht
  (Vorschau mit echten Beispieldaten, Zoom, Raster), Ausgabe (Drucken/PDF, Testdruck auf Drucker, Terminal-Vorschau),
  Dokument (Prüfen, Freigeben, Versionen/Verlauf, Importieren/Exportieren). Seitenaktionen in `page_actions.go`,
  Menüband in `ribbon.go`; Assistenten „Neu anlegen“ und „Fertigstellen“ bleiben (`TestFrameHasWizards`).

### Gemeinsame Druckausgabe

Ein Weg für alle Arten: Auswahl des Ziels (Etikettendrucker **Zebra** oder **DYMO**, A4-Laser/Netzwerkdrucker, PDF,
Terminal-/Bildschirm-Wiedergabe) über die vorhandene Druckerverwaltung (`printers.gohtml`, `label_print.go`,
Recht `forms.print`). Der Arbeitsplatz fragt das Profil, welche Ziele passen (Etikett 50 × 30 mm nicht auf A3).
**Testdruck** druckt eine Seite mit Beispieldaten und der Kennzeichnung „Test“ und legt keine Buchung an.

### Datenbindung und Vorschau an echten Beispieldaten

Platzhalter aus Anlage, Teil, Vorgang, Person, Messwert, Lagerort usw. kommen nur aus dem **Katalog der Art**
(Positivliste, `Catalog`). Die Vorschau nimmt auf Wunsch einen **echten Datensatz** (Auswahl „Vorschau mit …“), aber nur
einen, den die Person sehen darf (`hasPermRec`, Abteilungsregel). Ohne Auswahl: feste Beispieldaten wie heute.
Messwert-Platzhalter zeigen den letzten Wert mit Stand.

### Gemeinsame Bausteinbibliothek

Logo, Kopf- und Fußzeile, Firmenblock, QR-Code, Barcode, Unterschriftsfeld, Seitenzahl, Dokumentenkopf (ISO) als
**Bausteine** (Gruppen von Objekten) je Art gefiltert. Firmenbausteine pflegt, wer Firmenvorlagen pflegen darf (D3);
Abteilungen können eigene ableiten (Vererbung bleibt wie heute).

### Rechte

**Vorhandene Rechte bleiben je Dokumentart** (Frage 4). Der Arbeitsplatz zeigt je Profil, was erlaubt ist:
Bearbeiten, Freigeben, Drucken sind sichtbar, aber ausgegraut ohne Recht. Sicht der Folien und Dokumente wie bisher.

### Neuer Bereich oder nur Aufruf (Auswahl mit Empfehlung)

**X: Neuer Bereich in der Navigation** („Design“). Folgt aus AGENTS.md: Anzeigerecht `bereich.design`
(`area_rights.go`, per Migration, blendet nur aus und sperrt nichts), Bereichsadministrator `design.admin` (hat alle
Rechte des Bereichs und darf als Einziger endgültig löschen, Löschrouten in `gateRules`), Einordnung jedes neuen
Rechts in `internal/core/rbac/hierarchy.go` (`TestPermHierarchyCoversAllPermissions`), Rollen bekommen die Rechte
per Migration, die sie bisher stillschweigend hatten, Handbuch-Kapitel „Administration“ und neues Kapitel, Einträge
im Änderungsprotokoll (`### Sicherheit`), Stammabteilung des Administrators in `adminHomeRecordRe`. Vorteil: ein
Platz, leicht zu finden. Nachteil: neuer Bereich, doppeltes Recht neben `forms.*`, Pflege an zwei Stellen.

**Y: Kein neuer Bereich, Aufruf aus den vorhandenen Seiten** (Etiketten, Formulare, Terminal-Folien, Protokolle)
im selben Editor. Vorteil: kein neues Recht, keine Navigation ändern, jeder landet im Editor dort, wo er die Vorlage
braucht. Nachteil: kein zentraler Überblick.

**Empfehlung: Y als erster Schritt, dazu ein Arbeitsplatz als Verwaltungsseite im bestehenden Bereich der Formulare
(`/documents` wird zum Arbeitsplatz ausgebaut: Baum links, Editor Mitte, Eigenschaften rechts).** Das gibt den
zentralen Platz, ohne einen neuen Bereich und ohne neues Recht. Ein eigener Bereich `design` (X) lässt sich später
ergänzen, wenn mehr Personen als Formularverwalter damit arbeiten sollen; die Seite ist dann nur ein neuer Eintrag
der Navigation mit `bereich.design`.

### Folge für die Pakete

Paket 0 liefert Kern und Modell **und** den Rahmen des Arbeitsplatzes (Baum, Menüband, Eigenschaften-Leiste) auf
`/documents` für die Art Folie. Die Seiten Etiketten, `/terminal-slides` und Formulare führen mit „Gestalten“ in
diesen Arbeitsplatz. Einzelne Aufwände: Paket 0 etwa +3 Tage (gesamt 9 bis 11), Paket 6 etwa +1 Tag; **Datenbindung mit
Echtdaten-Vorschau und Testdruck** gehören zu Paket 3 (Etikett) und 5 (Protokoll), die **Bausteinbibliothek** zu
Paket 2. Gesamt dann rund 45 bis 58 Arbeitstage.

## 5b. Ergänzung des Anwenders: Grafana-Bild, bei jedem Druck neu erzeugt

Wunsch (wörtlich, „Deich“ gemeint als Druck): „Lass uns auch Grafana Dashboard Snapshots einfügen als Bild, bei jedem
Druck neu erzeugt“. Neues Objekt **„Grafana-Bild“** im gemeinsamen Kern.

### Bestand (am Code und an den Skripten gelesen)

- Grafana läuft als **Docker-Container `pdh-grafana`**, nur lokal (`127.0.0.1`), unter dem Unterpfad `/grafana/`, mit
  **Auth-Proxy** (Kopf `X-WEBAUTH-USER`; `scripts/install-grafana.sh`). Das PDH reicht Anfragen über `grafana_proxy.go` durch
  und verlangt dafür `statistics.view`. Die interne Adresse steht in `PDH_GRAFANA_INTERNAL_URL`.
- Verzeichnis der Dashboards: Tabelle `grafana_dashboards` (Migration 120, `grafana.go`, Auswahl im Folienformular über
  `grafanaDiscover`). Nur-Lese-Datenbankbenutzer für Grafana: `internal/core/grafanadb` (sperrt Spalten und Tabellen mit
  Geheimnissen).
- Die Grafana-Folie zeigt das Dashboard als **Rahmen** (`grafanaFrameUrl` im Player). Der Schoner zeigt sie bewusst **nie**
  (Entwurf `2026-12-08-schoner-grafana-folie-design.md`: Grafana kennt keine Anlagen und Abteilungen, ein Betrachter dürfte
  alle Datenquellen abfragen; der dort empfohlene Weg „öffentliches Dashboard“ ist die Alternative für Rahmen, nicht für
  Bilder). Für Bilder nennt der Entwurf den „Grafana-Renderer“ als „spätere Ausbaustufe“.
- **Kein Bildrenderer vorhanden:** Weder `grafana-image-renderer` noch ein Headless-Browser sind im Code oder in den
  Installationsskripten (`pdh-install.sh`, `install-grafana.sh`) zu finden. PDF zeichnet `go-pdf/fpdf` (kein Browser).
- Zusatzdienste lassen sich vom PDH aus aktualisieren (Karte unter Server-Einstellungen, Update-Agent). Ein Renderer wäre
  ein weiterer solcher Dienst.
- Jede Stelle, die selbst eine Anfrage ins Netz sendet, steht im Wächter `outbound_guard_test.go` mit Begründung.

### Auswahl: Wie entsteht das Bild?

**R: Grafana-Image-Renderer** (Container `grafana/grafana-image-renderer`, nur `127.0.0.1`, Verbindung Grafana zu
Renderer mit gemeinsamem Token). Das PDH ruft `/render/d-solo/<uid>/<name>?panelId=…&from=…&to=…&width=…&height=…&var-…`
**in Grafana** ab und bekommt ein PNG. Vorteil: genau das Bild, das der Anwender in Grafana sieht (Farben, Schwellen,
Legende). Nachteil: ein weiterer Dienst mit Chromium (etwa 400 bis 600 MB Speicher je Lauf), Betrieb und Updates,
im Verbund auf zwei Servern.

**H: Headless-Browser (Chromium) im PDH selbst.** Nachteil: große Angriffsfläche im Hauptprogramm, schwerer Betrieb, eigener
Sandbox-Aufwand. **Nicht empfohlen.**

**S: PDH zeichnet das Diagramm selbst** aus den Daten des Panels (Abfrage über die Grafana-Schnittstelle oder die
Nur-Lese-Datenbank, Zeichnen als SVG oder PNG mit `go-pdf/fpdf`/eigenem Zeichner). Vorteil: kein Zusatzdienst, ohne
Grafana nutzbar, pixelgenau im PDF und für ZPL-Vorstufen. Nachteil: bildet Grafana-Einstellungen nicht ab, nur einfache
Liniendiagramme/Balken/Kennzahl; jedes Panel einzeln nachbauen.

**Empfehlung: R als optionaler Zusatzdienst** („Integrationen sind optional“, PDH muss ohne laufen); wo R fehlt oder
ausfällt, gilt der Fallback: **Platzhalterbild mit Hinweis** (Abschnitt „Fehlerfall“). **S** als spätere zweite Stufe für
einfache Kennzahlen und Verläufe, wenn jemand ohne Renderer drucken muss. Entscheidung offen (Frage G1).

### Das Objekt „Grafana-Bild“

- Eigenschaften: **Dashboard** (aus der Freigabeliste, nie Freitext), **Panel** (Nummer oder „ganzes Dashboard“),
  Breite und Höhe (aus Objektgröße, begrenzt, Auflösung nach Ausgabe: Schirm 1×, Druck 2×), Alternativtext,
  Beschriftung („Verlauf Temperatur, 7 Tage“ automatisch), Rahmen.
- **Zeitbereich**, immer **relativ zum Zeitpunkt des Erzeugens** (Druckzeitpunkt): letzte 1 h, 8 h, 24 h, 7 Tage, 30 Tage,
  „aktuelle Schicht“ und „letzte Schicht“ (aus dem Schichtplan), heute, gestern, diese Woche, dieser Monat; oder fest von
  bis; bei Protokollen zusätzlich „Zeitraum des Protokolls“ (Ausführungszeitraum bzw. Berichtszeitraum). Zeitzone des
  Servers, Grenzen als Zeitstempel in der Anfrage.
- **Variablen aus dem Dokumentkontext:** Eine feste Abbildung `var-<name>` zu Kontextwert (Anlage, Anlagen-Kennung,
  Messstelle, Abteilung, Person, Schicht). Die Werte stammen aus dem Datensatz des Dokuments, nie aus Eingabe; sie werden
  kodiert angehängt. Nicht belegte Variablen bleiben auf dem Standard des Dashboards.
- **Profile:** Protokoll, Schein, Bericht/Druckblatt: ja. Formular: ja (Bild wird beim Abgeben erzeugt und mit der
  Instanz festgehalten, nicht beim Ansehen). Mail/geplanter Bericht: ja (erzeugt zum Versandzeitpunkt). Folie: ja, aber
  mit **Auffrischung im Intervall** statt „bei jedem Druck“ (s. u.). **Etikett: nein** (zu klein, Drucker).

### Wann wird gerendert

Beim **Erzeugen** der Ausgabe: PDF, Ausdruck, Testdruck, Vorschau (nur auf Wunsch, mit Hinweis „Vorschau, nicht archiviert“),
Protokoll-Abschluss, geplanter Bericht, Formular-Abgabe. **Nie zwischengespeichert alt:** Jeder Erzeugungsvorgang ruft
Grafana neu ab. Ausnahme Folie: Der Server hält ein Bild je Dashboard, Panel, Zeitbereich und Größe und frischt es im
Intervall auf (Vorgabe 5 min, mindestens 60 s). So fragen viele Bildschirme nicht je Anzeige. Der Zwischenspeicher
enthält **nur Bilddaten**; ob jemand das Bild sehen darf, wird **bei jeder Auslieferung** neu geprüft (Dauerregel: nie
Berechtigungsentscheidungen im Cache).

**Ablauf (nicht im Anfragepfad):** Der Weg „Drucken/Erzeugen“ legt einen Auftrag an; ein Hintergrundlauf
(Auftragsschlange wie die Protokollaufträge, `protocol_jobs.go`) rendert die Bilder, setzt sie ein und erzeugt erst dann das
PDF. Der Anwender sieht „Bild wird erzeugt“. Gleichzeitige Renderings **begrenzt** (Vorgabe 2, einstellbar), Wartende
reihen sich ein, Zeitlimit **je Bild 20 s**, Gesamtlimit je Dokument (z. B. 6 Bilder, 60 s).

### Sicherheit

- **Zugang nur über ein Dienstkonto mit Nur-Lese-Rolle** (Grafana-Rolle „Viewer“, Dienstkonto-Token). Das Token steht in der
  **verschlüsselten Einstellungsablage** des PDH (wie andere Zugangsdaten, Datenschlüssel), nie im Dokument, nie im Chat, nie
  in Protokoll- oder Fehlertexten, nie im Klartext in der Oberfläche (nur „gesetzt“ und „neu setzen“).
- **Nur freigegebene Dashboards:** Der Administrator wählt im Verzeichnis `grafana_dashboards` je Dashboard „für Bilder
  freigeben“ (neue Spalten, Migration beim Bau; Nummer nach `origin/main`), optional mit Abteilungsliste und erlaubten
  Panels. Nicht freigegebenes lässt sich im Designer nicht einfügen und wird beim Erzeugen abgelehnt.
- **Rechteprüfung:** Wer ein Grafana-Bild **einfügt**, braucht das Gestaltungsrecht der Art und sieht nur freigegebene
  Dashboards. Wer **druckt oder erzeugt**, bekommt das Bild nur, wenn das Dashboard für die Abteilung des Bezugs freigegeben ist
  und die Person die Ausgabe selbst darf (`hasPermRec`, z. B. Protokoll abschließen, `forms.print`). **Ehrliche Grenze:**
  Grafana trennt die Daten nicht nach Abteilungen; die Freigabeliste ist die Grenze, nicht die Grafana-Rolle. Ein neues
  Recht (Vorschlag `statistics.render`, ordnet sich in `hierarchy.go` unter `statistics.view`) steuert, wer Dashboards für
  Bilder freigeben darf (`bereich`-Anzeigerechte bleiben unverändert).
- **Kein Freitext, kein SSRF:** Das PDH baut die Adresse selbst aus der **einen konfigurierten internen Grafana-Adresse**
  (`PDH_GRAFANA_INTERNAL_URL`), der `uid` aus der Freigabeliste, ganzen Zahlen und kodierten Werten. Weiterleitungen werden
  nicht verfolgt, Antworttyp nur `image/png`, Bildinhalt wird geprüft (Typ, Größe, Maße), Antwortgröße höchstens 5 MB. Die
  neue Stelle kommt mit Begründung in `outbound_guard_test.go`.
- **Grenzen:** Zeitlimit, Größenlimit, Zahl gleichzeitiger Läufe, Zahl Bilder je Dokument, Mindestintervall der Folie.
- **Nachweisbarkeit:** Das Bild wird **mit dem Dokument archiviert** (Protokolle: im PDF und als Asset der Revision mit
  Prüfsumme), damit es später unveränderlich bleibt. Vermerk im Dokument: „Bild erzeugt am TT.MM.JJJJ HH:MM Uhr, Zeitbereich von
  bis, Dashboard und Panel“ (kleine Zeile unter dem Bild, im Protokoll nicht abschaltbar).
- **Fehlerfall:** Grafana oder Renderer nicht erreichbar, Zeitlimit, ungültige Antwort: **Platzhalterbild** mit Hinweis
  („Grafana-Bild nicht verfügbar, erzeugt am …, Grund …“) und gleicher Vermerk im Dokument; **der Druck wird nicht blockiert**
  und das Ereignis kommt ins Server-Protokoll. Optional je Objekt „Abschluss nur mit Bild“ (Frage G3). **Terminal offline:**
  Folien zeigen das **letzte erzeugte** Bild des Zwischenspeichers mit sichtbarem Alter („Stand vor 12 min“, grau, nach einer
  Stunde „veraltet“); Formulare erzeugen das Bild erst bei der Abgabe, nie auf dem Gerät.
- **Last:** Hintergrundauftrag, Warteschlange, Begrenzung, Wiederverwendung gleicher Anfragen innerhalb weniger Sekunden
  (ein Lauf, mehrere Wartende, nur Bilddaten). Im Verbund rendert der **aktive** Server.

### Pakete (Ergänzung zu Abschnitt 4)

| Nr. | Paket | Inhalt | Aufwand | Version |
|---|---|---|---|---|
| G1 | Renderdienst und Freigabe | Installationsskript für den Renderer (eigener Container, nur lokal, Token), Eintrag unter Zusatzdiensten mit Aktualisieren, Dienstkonto-Token in der verschlüsselten Ablage, Freigabeliste der Dashboards (Migration), Recht `statistics.render`, Verbindungsprüfung („Testbild erzeugen“), `/health`-Feld, Wächter, Handbuch | 5 bis 6 | 0.82.341 |
| G2 | Objekt „Grafana-Bild“ in Dokumenten | Objekt im Kern (Eigenschaften, Zeitbereiche, Variablen), Erzeugung im Hintergrundauftrag, Platzhalter und Vermerk, Archiv mit Protokoll-PDF, Testdruck, Gleichheits- und Fehlerfalltests; nach Paket 5 (Protokoll) oder für Berichte vorab | 5 bis 7 | 0.82.342 |
| G3 | Grafana-Bild in Folien | Intervall-Auffrischung, Zwischenspeicher mit Alter, Datenfolie-Regel (Schoner nie), Offline-Anzeige | 3 bis 4 | 0.82.343 |

G1 hängt nur an Paket 0 (Kern) und kann vorgezogen werden. Versionsnummern gelten nach der Reihenfolge der Merges
(Entwurf nennt sie vorläufig). Gesamt dann rund 58 bis 75 Arbeitstage.

### Fragen an den Anwender zum Grafana-Bild (mit Empfehlung)

- **G1.** Renderer als Zusatzdienst (R) oder zuerst PDH-eigene Diagramme (S)? Empfehlung: **R**, S später für einfache
  Kennzahlen.
- **G2.** Wer gibt Dashboards für Bilder frei, und darf die Freigabe an Abteilungen gebunden werden? Empfehlung: neues Recht
  `statistics.render`, Freigabe mit Abteilungsliste (Grafana selbst trennt nicht).
- **G3.** Soll ein Protokoll **ohne** Bild abschließbar sein, wenn Grafana ausfällt? Empfehlung: **ja** mit Platzhalter und
  Vermerk; je Objekt schaltbar „nur mit Bild“ für strenge Prüfprotokolle.
- **G4.** Zeitbereiche: reichen die Vorgaben (Stunden, Tage, Schicht, Tag/Woche/Monat, fest, Protokollzeitraum)? Empfehlung: ja.
- **G5.** Folie: Auffrischung alle 5 Minuten, im Schoner nie. Recht so? Empfehlung: ja.

## 5c. Ergänzung des Anwenders: Wissensdatenbank, Vorlagen und Signaturen

Wunsch (wörtlich): „Es soll auch die Wissensdatenbank damit befüllt werden können, Vorlagen und Signaturen“.

### Bestand der Wissensdatenbank (am Code gelesen)

Der Bereich **Wissen** (`nav_areas.go`) enthält: Managementsystem `ms` mit Handbuch, Prozess, Anweisung, Formblatt
(`ms-handbook`, `ms-process`, `ms-instruction`, `ms-form`), **Rechtsquellen** (`legal`), Microsoft 365 und Schulungen.

- **Managementsystem-Dokumente** (Migration 134, `internal/web/ms.go`, `ms_tree.go`, `ms_doc.gohtml`): Tabellen `ms_systems`,
  `ms_documents` (mit Nummer), `ms_document_versions` (Fassung, Status `draft`, `review`, `released`, `superseded`,
  `rejected`, **Inhalt als Text**), `ms_document_relations` (Beziehungen), `ms_read_receipts` (Lesebestätigung). Genau eine
  offene Fassung, die freigegebene ist `released_version_id`. Rechte `ms.view`, `ms.edit`, `ms.approve`, `ms.manage`.
- **Rechtsquellen** (Migration 283, `legal.go`, `legal_updates.go`): Liste mit Gesetz, Fundstelle, Link, Abrufdatum,
  Kennzeichen; Rechte `legal.view`, `legal.edit`, `legal.admin`; ändern nur „überall“. Abruf nur von `gesetze-im-internet.de`.
- `knowledge_entries` (Migration 002, Störungs-Wissen) ist eine kleine Lösungssammlung der Störungen, kein Redaktionssystem.
- Der Inhalt der Fassungen ist **Text ohne Gestaltung**: keine Bilder an festen Stellen, keine Seitenvorlage, keine
  Unterschriftsfelder. Hier liegt der Gewinn des Designers.

### Wie der Arbeitsplatz die Wissensdatenbank befüllt

**Empfehlung: Verweis statt Umwandlung.** Eine Fassung eines Wissensdokuments kann statt Text eine **gestaltete Seite**
sein: sie verweist auf ein Dokument des Arbeitsplatzes (Art `knowledge.page`, Revision fest). Der Weg:

1. Im Arbeitsplatz „Neu aus Vorlage“ (Anleitung mit Bildern, Arbeitsanweisung, Betriebsanweisung, Checkliste, Notfallplan).
2. Gestalten (Text, Bilder, Tabellen, Unterschriftsfeld, Grafana-Bild, Bausteine, Rechtsquelle).
3. „In Wissen ablegen“: wählt Managementsystem, Art und Nummer; legt die Fassung als **Entwurf** an
   (`ms_document_versions`, Verweis auf Revision).
4. Prüfen und Freigeben **im Wissen** wie bisher (`ms.approve`); die freigegebene Fassung friert die Revision ein (neue
   Änderung = neue Revision = neue Fassung, die Lesebestätigung gilt je Fassung). Beim Freigeben entsteht das **PDF** als
   Anhang der Fassung mit Prüfsumme (unveränderlich, wie abgeschlossene Protokolle).
5. Anzeige im Wissen: Seite (HTML aus dem Bildschirm-Renderer) und PDF. Suche über den Text der Objekte.

**Verknüpfung** mit Anlagen, Teilen, Vorgängen und Personen über `ms_document_relations` und die Dokumentverwendung
(`document_uses`): „gilt für Anlage X“ erscheint im Stamm (Reiter „Dokumente“ der Anlage, wie bei den Anhängen).
Vor dem Bau prüfen, welche Zieltypen `ms_document_relations` heute kennt.

**Rechtsvorschriften:** Enthält eine Wissensseite eine Rechtsvorschrift, ist **die Quelle Pflicht**: Gesetz, §, Link, Stand.
Dafür ein Objekt **„Rechtsquelle“** (Auswahl aus der Liste unter Wissen › Rechtsquellen, Anzeige „Gesetz § Absatz, Link, Stand
JJJJ-MM-TT“); eine Seite mit Rechtsaussage ohne Quelle lässt sich nicht freigeben (Prüfung). **Kein automatisches Abrufen**
von Vorschriften außer dem vorhandenen Weg zu `gesetze-im-internet.de` (andere Stellen verbieten das Auslesen).

**Rechte:** Gestalten braucht das Gestaltungsrecht der Art (`forms.create`/`forms.admin`); **Ablegen als Entwurf** `ms.edit`;
Prüfen und Freigeben `ms.approve`; Verwalten `ms.manage`; Lesen `ms.view`. Der Designer erzeugt keinen Umweg um die
Wissensfreigabe: Eine Seite im Arbeitsplatz gilt nie allein als „im Wissen veröffentlicht“. **Abteilungsebene:** das
Managementsystem gilt heute firmenweit; ob Fassungen je Abteilung sichtbar sein sollen, ist offen (Frage W2). Neue Wege
tragen sich in `gateRules` ein, neue Aktionen prüfen `hasPermRec` auf den Bezug.

**Betroffene Dateien (Bestand):** `internal/web/ms.go`, `ms_tree.go`, `web/templates/ms_doc.gohtml`, `legal.go`,
`legal.gohtml`, `internal/core/rbac/hierarchy.go` (kein neues Recht, nur die Zuordnung der neuen Aktionen), Migration
(Spalte `design_doc_id` und `design_revision` an `ms_document_versions`, Anhang-Typ), `internal/modules/document`
(Art `knowledge.page`, Profil „Seite A4“ mit Fließbereich), Handbuch-Kapitel „Wissen“, `nav_areas.go` nur unverändert.

### Vorlagen: eine Bibliothek für alles

Die **Vorlagenbibliothek** des Arbeitsplatzes ist die einzige Quelle für Vorlagen von Wissensdatenbank, Dokumentenmodul
(Protokolle, Scheine, Mails, Pläne, `document_edit`, `document_special`), Etiketten, Formularen und Folien.

- **Vorlage** ist ein Dokument mit Kennzeichen „Vorlage“ (Spalte oder Eintrag in der Definition), Ordner, Status (Entwurf,
  freigegeben, veraltet) und Art; Firmenvorlagen und Abteilungsableitungen wie in D3 (Vererbung bleibt).
- **Aus Vorlage erzeugen:** Vorlage wählen, Dokument entsteht als **Kopie** (neue Nummer, Revision 1, Entwurf, Verweis auf die
  Vorlagenrevision), dann ablegen in Wissen, in die Dokumente an einem Datensatz (Anhang) oder zum Versenden. Spätere
  Änderung der Vorlage ändert erzeugte Dokumente nie.
- **Export und Import:** Vorlage als Datei (JSON mit Definition, Bild-Assets als Prüfsummen-Anlage, Schema, Prüfsumme der
  Datei). Import läuft durch `document.Validate` und die Katalogprüfung; fremde Dateien werden nie als Code oder HTML
  ausgeführt; Import legt immer einen **Entwurf** an und braucht das Gestaltungsrecht der Art. Nützlich für Vorlagenpakete
  zwischen Standorten und für die Sicherung.
- Filter und Suche in der Bibliothek nach Art, Status, Ordner und Text.

### Signaturen: drei verschiedene Dinge (Auswahl mit Empfehlung)

Ich habe im Repository keinen Arbeitsordner und keinen Quelltext mit dem Namen „signatur-editor“ gefunden; die Bearbeitung
von Unterschriften und Signaturen steckt im Bestand wie folgt.

**(a) Handschriftliche Unterschrift** (Formular, Protokoll, Schein): Objekt `signature` (Unterschriftslinien mit
Beschriftung, `protocol/template.go`) und Eingabeobjekt `in.sign` im Ausfüllformular (frisch gezeichnet bei jedem Formular,
nie gespeichert oder wiederverwendet, gilt nur für den bestätigten Stand, mit Name und Uhrzeit; Terminal, Handy, Touch).
**Empfehlung: ja, als Objekt des Kerns** (Zeichnen mit Maus, Finger oder Stift, Löschen, Neu, Pflichtfeld, Gegenzeichnung durch
eine zweite Person optional, wie in D9 entschieden). Der Designer legt die Felder fest, das Ausfüllen bleibt Sache der
Ausfüllseite.

**(b) E-Mail-Signaturen** (Textbausteine mit Logo): Heute: Dokumentart `mail.general` („Absendername und Fußzeile aller
Mails“, `MailSpec` mit `Footer`, `Sender`) und die **M365-Signaturen** (Werte wie Firma, Anschrift, Telefon werden nach Microsoft
365 übertragen, Handbuch). **Empfehlung: ja, als Profil „Mail-Signatur“**: Bausteinbibliothek (Absender, Firmenblock, Logo,
Pflichtangaben), Vorschau, Ablage als `mail.general`; Übertragen nach M365 bleibt wie bisher. Bilder in Mails nur als
eingebettete, geprüfte Assets (nie externe Adressen).

**(c) Digitale Dokumentsignatur** (nachweisbare Unterzeichnung eines PDF): Heute gibt es den **Freigabevermerk**
(`release_line`: „Freigegeben von … am …“), die **PDF-Prüfsumme** abgegebener Formulare und archivierter Protokolle und die
Signatur der **App-Anfragen** (technisch, keine Dokumentsignatur). Eine echte digitale Signatur (PAdES mit Zertifikat) gibt es
nicht; die vorhandene **Code-Signatur des Bildschirmschoner-Programms** (`osslsigncode`) ist etwas anderes. **Empfehlung:
nicht jetzt.** Zuerst den Freigabevermerk mit Name, Zeit, Revision und Prüfsumme als Objekt „Freigabevermerk/Stempel“ in jedem
Profil; PAdES (Firmenzertifikat, Zeitstempel) nur nach ausdrücklichem Wunsch und eigenem Entwurf (Zertifikatsverwaltung,
Aufbewahrung, Recht).

**Archivierung:** Abgeschlossene Protokolle und abgegebene Formulare bleiben **unveränderlich**; der Designer ändert nur
Vorlagen und Entwürfe, nie ein abgeschlossenes Dokument. Unterschriftsbild, Bild-Assets (auch Grafana-Bilder) und PDF werden mit
dem Dokument archiviert, die Prüfsumme steht im Dokument.

### Pakete (Ergänzung)

| Nr. | Paket | Inhalt | Aufwand | Version |
|---|---|---|---|---|
| W1 | Vorlagenbibliothek | Vorlagenkennzeichen, Ordner, Status, „Aus Vorlage erzeugen“, Export/Import, Suche | 4 bis 5 | nach Paket 2 |
| W2 | Wissensseiten | Art `knowledge.page`, „In Wissen ablegen“, Fassung-Verweis, PDF bei Freigabe, Objekt Rechtsquelle, Verknüpfungen | 5 bis 6 | nach W1 |
| W3 | Signaturen | (a) Unterschriftsobjekt im Kern für alle Profile, (b) Profil Mail-Signatur, Freigabevermerk-Objekt | 3 bis 4 | mit Paket 4 und 5 |

Versionen vergibt die Reihenfolge der Merges (ab 0.82.344, vorläufig). Gesamt mit G1 bis G3 und W1 bis W3 rund 73 bis 95
Arbeitstage; jedes Paket einzeln nutzbar.

### Fragen an den Anwender (mit Empfehlung)

- **W1.** Wissensseiten als Verweis auf gestaltete Dokumente (Empfehlung) oder zusätzlich den alten Textinhalt umwandeln?
  Empfehlung: **nur neue Fassungen** gestalten; alte Textfassungen bleiben unverändert.
- **W2.** Sollen Fassungen im Wissen künftig je Abteilung sichtbar sein (Abteilungsebene)? Empfehlung: erst nach
  Entscheidung zum Managementsystem; bis dahin firmenweit wie heute.
- **W3.** Welche Seiten sind zuerst gewünscht (Betriebsanweisung, Arbeitsanweisung, Anleitung mit Bildern, Checkliste)?
  Empfehlung: Arbeitsanweisung und Betriebsanweisung als erste Vorlagen.
- **S2 (neu, 22.12.2026).** Soll zur digitalen Signatur (c) über den Freigabevermerk mit Prüfsumme hinaus eine **echte
  kryptografische Signatur** (PAdES, Firmenzertifikat, Zeitstempel) gebaut werden? Empfehlung: **zuerst nur Freigabevermerk
  mit Prüfsumme (Paket W3)**, die kryptografische Signatur als **eigenes Paket danach** mit eigenem Entwurf (Zertifikatsverwaltung
  in den Core-Einstellungen, Schlüsselablage verschlüsselt, Zeitstempeldienst, Prüfung beim Öffnen, Aufbewahrung, Recht
  `design.release` plus eigene Freigabe). Betroffen wären Protokolle, Scheine und abgegebene Formulare; nicht Folien und Etiketten.
- **S1 (beantwortet 22.12.2026: alle drei gewollt, (c) mit offenem Umfang, siehe S2).** Was war mit „Signaturen“ gemeint: (a) handschriftliche Unterschrift, (b) E-Mail-Signatur, (c) digitale
  Dokumentsignatur? Empfehlung: **(a) und (b) bauen, (c) zunächst nur als Freigabevermerk mit Prüfsumme.**

## 5d. Ergänzung des Anwenders: globale Kopf-/Fußvorlage, Pflichtangaben, Renderer-Installation

Drei Wünsche des Anwenders (22.12.2026, sinngemäß): (1) Es soll eine **globale Vorlage für Kopf und Fuß** geben, die allem
außer Etiketten zugrunde liegt und die bearbeitet werden kann. (2) Jede Vorlage, jedes Formular und jedes Druckerzeugnis braucht
**zwingend** Quellenangabe, Druckzeit, Revision und den Benutzer, der erstellt bzw. gedruckt hat, mindestens in den Metadaten, teils
in der Fußzeile. (3) Der **Renderer** muss beim Update automatisch mit seinen Voraussetzungen installiert und vollständig
eingebunden werden.

### 5d.1 Globale Kopf-/Fußvorlage

**Bestand:** Jede Definition hat `Masters` mit Kopf, Fuß und Rand (`document.Master`); dazu den ISO-Dokumentenkopf
(`HeaderSpec`, Objekt `docheader`) und die Liste `Locked` (gesperrte Teile) mit Vererbung Firma, Abteilung, Person (D3,
`inherit*.go`). Das Zeichnen kennt `DocStamp` (Nummer, Name, Revision, Stand, erstellt/geprüft/freigegeben von, gültig ab,
Historie). Was fehlt: **ein** firmenweiter Master, den alle Arten benutzen, statt je Art einen eigenen Kopf.

**Zielbild:**

- Neue Dokumentart **„Globaler Kopf und Fuß“** (Firmendokument, Ableitung je Abteilung möglich, Revisionen, Freigabe). Sie hat genau
  einen Master `global` mit Kopf, Fuß und Rand für A4 hoch, A4 quer, A3 quer und Folie 16:9; je Seitenformat ein Layout.
- Jede Art außer Etiketten **verweist** auf diesen Master (`master_ref: "global"`) statt eine Kopie zu tragen. Die Art darf nur
  **freigegebene (nicht gesperrte) Teile überschreiben**: z. B. Seitenrand, Logo austauschen, Zusatzzeile. Gesperrt ist im Fuß
  die **Pflichtzeile** (5d.2), im Kopf Firmenname und Dokumentennummer. Das nutzt die vorhandene Technik `Locked`.
- Die Vorlage ist im Arbeitsplatz **bearbeitbar** (eigener Eintrag in der Bibliothek „Grundlagen“), mit Fassungen, Vorschau je
  Seitenformat und Vorschau mit Beispieldokument.
- **Wirkung einer Änderung:** Die Vorlage hat Revisionen. Ein neu erzeugtes Dokument nimmt die **jeweils gültige** Revision;
  archivierte PDFs (abgeschlossene Protokolle, abgegebene Formulare) ändern sich **nie**. Im Ausgabeprotokoll (5d.2) steht die
  verwendete Revision der globalen Vorlage, damit eine Ausgabe jederzeit **identisch** neu erzeugt werden kann (Fingerabdruck
  über aufgelöstes Dokument inklusive Master).
- **Rechte:** Bearbeiten nur mit `forms.admin` **überall** (Firmenvorlage). Eine Abteilung darf eine **Ableitung** nur mit
  `forms.admin` an der Abteilung und nur in den nicht gesperrten Teilen anlegen (Vorrang wie in D3). Sehen und Verwenden: alle, die
  Dokumente der Art sehen. Kein neues Recht (Frage K2). Schreibwege tragen sich in `gateRules` ein.
- **Etiketten sind ausgenommen** (Platz, eigene Zeichner, Drucker): Profil „Etikett“ hat `UsesGlobalMaster: false`. Etikett-Pflichten
  siehe 5d.2.
- **Folien:** Der Master liefert Hintergrund, Logo und optional einen **schmalen Fuß** (Firma, Stand). Die Fußzeile mit
  Pflichtangaben erscheint auf dem Wandbildschirm **nicht** (die Anzeige ist kein Ausdruck), die Metadaten und das
  Ausgabeprotokoll gelten trotzdem (Frage K4).
- **Betroffene Dateien (Bestand):** `internal/modules/document/model.go`, `inherit*.go`, `validate.go`, `internal/modules/protocol/
  render.go` und `render_doc.go` (DocStamp, Kopf), `internal/web/documents_edit.go`, `documents_inherit.go`, Migration für die
  neue Art und den Verweis, Handbuch („Dokumente“, „Designer“).

### 5d.2 Pflichtangaben jeder Ausgabe

**Begriffe:** *Quelle* = woher der Inhalt kommt: (a) bei **Vorlagen** die Herkunft (Eigenerstellung, Norm, Gesetz mit Rechtsquelle
aus der Liste, Hersteller, Import mit Dateiname) und (b) bei **Ausgaben** die Datenquelle (System „PDH <Name> <Version>“, Bezug wie
Anlage oder Vorgang, bei Grafana-Bildern Dashboard und Zeitbereich). *Druckzeit* = Zeitpunkt des Erzeugens (Server, Zeitzone des
Servers, auch als UTC in den Metadaten). *Revision* = Nummer der Dokumentenrevision (und der globalen Vorlage). *Benutzer* =
Person, die das **Dokument erstellt** hat (Revision), und Person, die es **erzeugt oder gedruckt** hat (kann abweichen).

| Art | Pflicht in den Metadaten | Pflicht in der Fußzeile | Anmerkung |
|---|---|---|---|
| Protokoll, Schein, Bericht, Druckblatt (PDF) | Quelle, Dokument-Nr., Revision, Titel, erstellt von, gedruckt von, Druckzeit, Prüfsumme, verwendete Revision der globalen Vorlage | Dokument-Nr., Revision, gedruckt von, Druckzeit, Seite x von y; Quelle als kurze Zeile | Archiv: Metadaten zusätzlich im Ausgabeprotokoll |
| Formular (abgegeben) | wie Protokoll, dazu ausgefüllt von, Abgabezeit, Instanz-Kennung | wie Protokoll, dazu „ausgefüllt von … am …“ | Unterschriften mit Name und Zeit stehen im Dokument |
| Mail-Vorlage und Mail | Vorlagen-Nr., Revision, Quelle der Daten, Versandzeit, auslösende Person oder Regel | Absenderfußzeile wie bisher; Vorlagen-Nr. und Revision nur in den Kopfzeilen der Mail (`X-PDH-…`) | keine Pflichtzeile im Text |
| Wissensseite | Quelle, Nr., Fassung, erstellt von, freigegeben von, Druckzeit; bei Rechtsaussage Rechtsquelle (Gesetz, §, Link, Stand) | Nr., Fassung, Stand, Seite | Rechtsquelle ist hier Pflicht |
| Folie | Quelle, Nr., Revision, erstellt von (Anzeige hat keine Druckzeit) | keine (Wandbildschirm) | Druckt jemand eine Folie, gilt die Zeile „Protokoll“ |
| Plan (Schichtplan) | wie Protokoll | wie Protokoll | A3 quer |
| **Etikett** | **ausgenommen** | **ausgenommen** | Ausgabeprotokoll (wer druckte wann welche Vorlage) bleibt Pflicht, ohne Aufdruck |

**Wo die Metadaten stehen:**

- **PDF-Metadaten:** `go-pdf/fpdf` setzt Titel, Autor, Thema, Stichwörter, Ersteller und Erstellzeit (heute nur
  `SetCreationDate`). Belegung: Titel = „Nr. Name, Revision“; Autor = **erstellt von**; Ersteller = „PDH <Version>“; Thema =
  Quelle; Stichwörter = feste Schlüssel `rev=…; printed_by=…; printed_at=…; template_rev=…; sha=…`. Eigene XMP-Felder kann
  `fpdf` nicht; die vollständigen Angaben liegen deshalb **zusätzlich** im Archiv (nächster Punkt).
- **Ausgabeprotokoll** (neue Tabelle `doc_outputs`, Migration beim Bau; nur anhängend, unveränderlich): Dokument, Revision,
  Revision der globalen Vorlage, Ausgabeart (PDF, Druck, Mail, Bildschirm, Testdruck), Ziel (Drucker), Person, Zeit, Prüfsumme der
  Datei, Quelle, Bezug (Datensatz). Jede Ausgabe schreibt genau eine Zeile (Wächter unten). Das ist der **Nachweis**; die
  PDF-Metadaten sind die Lesehilfe außerhalb des PDH.
- **Fußzeile:** feste Felder des gesperrten Teils der globalen Vorlage (`doc_number`, `doc_rev`, `printed_by`, `printed_at`,
  `page`, `pages`, `source_line`). `printed_by` und `printed_at` kommen beim Zeichnen von **Server und Anmeldung**, nie aus der
  Eingabe.

**Wie Speichern ohne Pflichtangaben verhindert wird:**

1. **Quelle ist ein Pflichtfeld der Dokumentdaten** (Anlegen und Speichern verlangen es; Vorgabe je Art, bei Vorlagen aus
   Vorlagenpaketen „Import: <Datei>“). Server-Prüfung in `document.Validate`; ohne Quelle gibt es **keine** Revision, keine
   Freigabe, keine Ausgabe. Die Oberfläche markiert das Feld und erklärt es.
2. **Fußzeile und Metadaten hängen nicht am Design:** Der Ausgabezeichner setzt Metadaten **immer**, auch wenn ein Dokument ohne
   Fußobjekte gestaltet wurde. Die Pflichtzeile der Fußzeile liegt im **gesperrten Teil** des globalen Masters und lässt sich
   in der Art weder löschen noch verdecken (`Validate` prüft Ebene und Überdeckung).
3. **Eine einzige Ausgabefunktion:** Jede PDF-, Druck- und Mailausgabe läuft durch `document.Output` (neu). Sie verlangt Person,
   Quelle und Revision (Pflichtparameter, kein Zero-Wert) und schreibt `doc_outputs`. Wer anders erzeugt, schlägt im Wächter an.
4. **Anmeldung:** Ausgaben ohne Anwender (geplante Berichte) tragen die auslösende Regel und als Person den **Systemnamen der
   Regel** („Regel: Wochenbericht, angelegt von …“), nie leer.

**Wächter und Tests:**

- `TestEveryKindHasStampProfile`: jede Dokumentart aus `document.Kinds()` außer `label.*` steht im Profil mit
  `Stamped: true`, nennt ihre Pflichtfelder und verweist auf den globalen Master (Struktur; neue Art ohne Eintrag macht den Test rot).
- `TestOutputsSingleWriter` (wie `TestTimeEntriesSingleWriter`): `fpdf.New`, PDF- und Mail-Erzeugung nur in `document.Output`
  und im Zeichner selbst; `doc_outputs` wird nur dort beschrieben.
- `TestRenderedPDFHasMetadata`: je Art ein Beispiel, PDF lesen, Titel, Autor, Thema, Stichwörter und Fußzeilentext prüfen
  (Druckzeit fest über `RenderOptions.CreationDate`, wie in `render_equal_test.go`).
- `TestValidateRejectsMissingSource`, `TestFooterLineLocked`, `TestGlobalMasterChangeKeepsArchive` (archivierte PDF-Prüfsumme bleibt),
  `TestLabelsExempt` (Etiketten haben keine Pflichtzeile, aber ein Ausgabeprotokoll).
- Integration: Ausgabe ohne Quelle wird abgelehnt; Protokollabschluss schreibt Zeile mit Person, Zeit, Revision, Prüfsumme.

**Rechte und Archiv:** Das Ausgabeprotokoll sehen Personen mit Sicht auf das Dokument an der Abteilung des Bezugs
(`hasPermRec`); Löschen gibt es nicht (nur `forms.admin` überall im Rahmen der Aufbewahrung, später). Abgeschlossene Protokolle bleiben
unveränderlich.

### 5d.3 Renderer wird beim Update automatisch installiert und eingebunden

**Ziel:** Kein manueller Schritt. Das gilt für **jeden** Weg: Erstinstallation (`pdh-install.sh`, `install-grafana.sh`), PDH-Update
(Core-Einstellungen, Update-Agent), Verbund-Update (`pdh-ha update start`) und Rücksicherung (`pdh-restore.sh`).

**Voraussetzungen („Requirements“) des Renderers** (bei Wahl R, Grafana-Image-Renderer): Docker (läuft bei Grafana schon),
freier Speicher (mindestens 1,5 GB für das Image, mindestens 1 GB RAM frei), freier Port nur auf `127.0.0.1`, eine feste Imageversion
(Tag mit Prüfsumme, in einer Versionsdatei im Repository, nie `latest`), Verbindung zum Image-Quellserver, gemeinsames Token
zwischen Grafana und Renderer, passende Grafana-Version, Schriften für Umlaute (im Image). Für Wahl S (PDH zeichnet selbst) gibt es
**keinen** Zusatzdienst; für H ein Browser (nicht empfohlen). Der Entwurf legt die Rückfallfähigkeit zuerst fest: **PDH läuft ohne
Renderer vollständig** (Platzhalter), ein Fehler beim Renderer bricht das PDH-Update **nie** ab.

**Vorbilder im Bestand (zu übernehmen):**

- **Valkey (0.82.290 bis 0.82.293):** `cmd/update-agent/valkey.go` (Installation als Hintergrundauftrag mit eigenem cgroup via
  `systemd-run`, `POST /v1/valkey/install`, `GET` Stand, Idempotenz, klare Meldung bei fehlendem Paket, Kennwort bleibt im
  Agenten), Seite `internal/web/cache_valkey.go` (Reiter, Stand, Aktivierung), Feld `valkey` in `/health` (ein Wort), Leeren nach
  Wiederherstellung.
- **Zusatzdienste selbst aktualisieren (0.82.296):** `internal/web/service_update.go`, `service_update_watch.go`,
  `cmd/update-agent/svc_job.go` (Daten sichern, Image tauschen, prüfen, bei Fehler zurück; Ziel bestimmt allein der Agent; Knopf
  und Haken „beim PDH-Update mit aktualisieren“; Recht `system.service_update_run`, Migration 426).
- **Grafana-Installer** `scripts/install-grafana.sh` (Container `pdh-grafana`, nur `127.0.0.1`, Unterpfad, Auth-Proxy).

**Ablauf beim PDH-Update (Vorschlag):**

1. Die neue Programmversion bringt eine Datei `deploy/renderer/versions.txt` (Image mit Prüfsumme, Mindestgrafana, Port) und das
   Installationsskript mit. Der Update-Agent liest sie aus dem **geprüften** Stand (`git HEAD`, wie bei den Zusatzdiensten).
2. Nach dem Neustart des PDH und erfolgreicher Prüfung des PDH selbst führt der Agent den Schritt **„Renderer sicherstellen“**
   aus (`POST /v1/services/renderer/ensure`, idempotent, Hintergrundauftrag): Voraussetzungen prüfen (Docker, Speicher, Port),
   Image holen, **neuen Container neben dem alten** starten, `GF_RENDERING_*` an Grafana setzen (Token aus der verschlüsselten
   Ablage des PDH, nie im Befehl sichtbar), Grafana neu starten, **Testbild erzeugen** (PNG mit Magic-Bytes, Größe, Maße).
3. Erst bei bestandenem Test wird der alte Container entfernt; sonst **Rückfall**: neuer Container weg, alter bleibt (oder keiner),
   `render.status = fehler` mit Grund, Meldung im Server-Protokoll und rote Zeile in der Karte „Zusatzdienste und Updates“. Das PDH
   zeigt Platzhalter statt Bild (5b) und der Update-Lauf bleibt **grün mit Warnung**.
4. **Prüfung im Betrieb:** `/health` bekommt ein Feld `renderer` mit **einem Wort** (`ok`, `aus`, `fehler`, `veraltet`; wie
   `valkey`), Tageslauf „Testbild“ (leise) und Eintrag im Handbuch-Kapitel „Versionen & Updates“. „Veraltet“ meldet, wenn die
   Imageversion von `versions.txt` abweicht (z. B. nach manuellem Eingriff).
5. **Sicherung und Ausfallschutz:** Der Renderer hat **keine Daten**. Gesichert wird, was ihn beschreibt: Einstellungen und Token
   in der verschlüsselten Einstellungsablage (sind in der Datenbanksicherung), Skript und `versions.txt` im Programmstand. Nach
   `pdh-restore.sh` oder einem Umzug (VM-Export und -Import) prüft der Start „Renderer sicherstellen“ erneut und baut ihn aus der
   Einstellung auf (wie Valkey nach der Wiederherstellung). Für Rechner **ohne Internet** hält der Agent beim ersten Erfolg eine
   Imagekopie (`docker save`) im Ausfallschutz-Verzeichnis, damit ein Wiederaufbau offline gelingt (Frage K7).
6. **Verbund (beide Server):** Der Verbund-Update-Lauf (`pdh-ha update start`) führt den Schritt auf **jedem** Server aus, erst
   passiv, dann aktiv. Rendern darf nur der **aktive** Server; der passive hält den Dienst bereit und meldet seinen Stand. Heute
   zeigt die Zusatzdienste-Karte im Verbund nur an (kein Knopf); dieser Entwurf braucht dafür einen **Verbund-Weg** im
   Update-Lauf (zusätzlicher Aufwand, Paket G1). Der Zeuge braucht keinen Renderer.
7. **Keine manuellen Schritte:** Die Erstinstallation ruft denselben Schritt; wer Grafana noch nicht hat, bekommt Grafana und
   Renderer zusammen. Der Knopf „Jetzt installieren/prüfen“ in der Karte und der Haken „beim PDH-Update mit aktualisieren“ (Vorgabe
   **an** für den Renderer, weil das PDH ohne ihn Bilder nicht liefert) sind die einzigen Schalter; beide hinter
   `system.service_update_run`.
8. **Sicherheit:** Renderer nur auf `127.0.0.1`, Token zufällig, kein Zugriff von außen, kein Docker-Sockel im Container,
   Speicher- und CPU-Grenze, Rechte nur Lesen; die Image-Prüfsumme ist fest (kein beweglicher Tag, vgl. Folgepunkt „Zielversion bei
   beweglichen Tags“ aus der Codex-Prüfung 0.82.296).

**Tests:** Skripttests in Git Bash (Voraussetzungen fehlen, Image fehlt, Port belegt, Neustart des Agenten mitten im Lauf);
Agent-Tests mit einem **Attrappen-Renderer** (HTTP-Server, der ein PNG liefert oder nicht); Integrationstest „Update lässt
PDH grün, Renderer rot“; Strukturtest, dass `versions.txt`, Skript und Karte zusammenpassen (wie
`TestDockerfileCopiesAllPdhHaPackages`); `/health`-Feld.

### 5d.4 Pakete (Ergänzung und Verschiebung)

| Nr. | Paket | Inhalt | Aufwand |
|---|---|---|---|
| K1 | Globale Kopf-/Fußvorlage und Pflichtangaben | Art „Globaler Kopf und Fuß“, Master-Verweis, `doc_outputs`, `document.Output`, PDF-Metadaten, Pflichtfeld Quelle, Wächter; Etiketten ausgenommen | 7 bis 9 Tage |
| G1 (erweitert) | Renderdienst, Freigabe **und automatische Installation** | wie 5b, dazu Schritt „Renderer sicherstellen“ im Update-Agenten, `versions.txt`, `/health`, Verbund-Weg, Ausfallschutz | 9 bis 11 Tage (statt 5 bis 6) |

K1 gehört **direkt hinter Paket 0** (der Kern braucht den Master), vor die Profile; die Versionen der folgenden Pakete rücken
um eins (vorläufig, nach der Reihenfolge der Merges). Gesamtaufwand dann rund 87 bis 113 Arbeitstage.

### 5d.5 Neue Fragen an den Anwender (mit Empfehlung)

- **K1.** Reicht als „Quelle“ ein Pflichtfeld je Dokument (Herkunft) plus automatisch „System und Bezug“ bei jeder Ausgabe?
  Empfehlung: **ja**.
- **K2.** Wer darf die globale Kopf-/Fußvorlage ändern? Empfehlung: nur `forms.admin` überall; Abteilungen leiten nur ab, ohne die
  gesperrten Pflichtteile; kein neues Recht.
- **K3.** Ist die Pflichtzeile der Fußzeile richtig: Dokument-Nr., Revision, gedruckt von, Druckzeit, Seite x von y, kurze
  Quellzeile? Empfehlung: **ja**; „erstellt von“ steht im Kopf bzw. in den Metadaten.
- **K4.** Folien: keine Fußzeile am Wandbildschirm, nur Metadaten und Ausgabeprotokoll? Empfehlung: **ja**.
- **K5.** Ausgabeprotokoll für **jede** Ausgabe, auch Testdruck (markiert) und Vorschau? Empfehlung: Testdruck **ja**, Vorschau
  **nein**; Etiketten: Protokoll ja, kein Aufdruck.
- **K6.** Darf ein Renderer-Fehler das PDH-Update nur **warnen** lassen, nie abbrechen? Empfehlung: **ja** (PDH läuft mit
  Platzhalter weiter).
- **K7.** Rechner ohne Internet: Imagekopie im Ausfallschutz-Verzeichnis ablegen? Empfehlung: **ja**.
- **K8.** Renderer wie Grafana als Docker-Zusatzdienst, obwohl „Produktion immer systemd“ gilt (Zusatzdienste laufen heute schon in
  Docker)? Empfehlung: **Docker wie Grafana** (ein Aufbau), eine systemd-Variante nur, wenn Docker auf einem Server nicht erlaubt ist.
- **K9.** Im Verbund den Renderer auf beiden Servern vorhalten und nur am aktiven rendern lassen? Empfehlung: **ja**.

## 6. Zusammenfassung

1. Modell, Freigabe und Rechte sind schon gemeinsam (`document`, `forms.*`); es fehlt der gemeinsame **Editor**.
2. Folien-Player zeichnet bisher nur Text, Linie, Kasten; Bilder und Live-Objekte in freier Fläche fehlen.
3. Drei Bearbeitungsflächen (Dokumenten-Tabelle, Etiketten-Designer, Formular-Block) werden zu einem Kern mit Profilen.
4. Empfehlung: PowerPoint-Stil (A) als Kern, Word-Funktionen nur im Textobjekt.
5. Modell wird optional erweitert (Schema 1), Bilder als `doc_assets`; keine freie HTML- oder CSS-Eingabe.
6. Vorschau und Wiedergabe nutzen dieselbe Zeichenfunktion (pixelgleich); Offline-Zwischenspeicher bleibt.
7. 0.82.331 (Hintergrund, Schriftfarbe, Schriftart der Textfolie) ist Vorarbeit; Farbregel, Schriftliste, Kontrastprüfung werden übernommen.
8. Pakete 0 bis 6 ab 0.82.333 (Kern, Folie, Folie-Daten, Etikett, Formular, Protokoll, Aufräumen), etwa 41 bis 54 Tage.
9. Neues Objekt „Grafana-Bild“ (frisch je Druck, Renderer als optionaler Zusatzdienst, Platzhalter bei Ausfall, Archiv mit Protokoll; Pakete G1 bis G3, Abschnitt 5b). Alte Editoren bleiben, bis das Profil gleichwertig ist; 0.90.0 vergibt nur der Anwender.
10. Globale Kopf-/Fußvorlage für alles außer Etiketten, Pflichtangaben (Quelle, Revision, Druckzeit, erstellt/gedruckt von) in PDF-Metadaten, Ausgabeprotokoll und Fußzeile mit Wächtern, Renderer wird beim Update vom Update-Agenten automatisch installiert und geprüft (5d, Pakete K1 und G1). Wissen und Signaturen (5c): Wissensseiten als Verweis auf gestaltete Dokumente (Freigabe bleibt in Wissen, PDF mit Prüfsumme, Rechtsquelle Pflicht), eine Vorlagenbibliothek für alles, Signaturen: Unterschrift und Mail-Signatur ja, digitale Signatur nur als Freigabevermerk. Design-Arbeitsplatz: Empfehlung ist ein Ausbau von `/documents` (Baum, Zeichenfläche, Eigenschaften, Menüband) ohne
    neuen Bereich und ohne neues Recht; ein eigener Bereich `design` bleibt Option (Abschnitt 5a). Zehn Fragen in Abschnitt 5.
