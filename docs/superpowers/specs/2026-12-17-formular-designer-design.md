# Entwurf: Dokumenten-Designer für alle Ausgaben (17.12.2026, überarbeitet)

Stand: **vom Anwender bestätigt am 17.12.2026 („Passt, alle Empfehlungen übernehmen“, gilt für alle Fragen 1–20)**.
Bauplan für D1: `docs/superpowers/plans/2026-12-17-dokumenten-designer-d1.md`. Ersetzt die erste Fassung vom selben Tag („Formular-Designer mit automatischen Berichten“, die den
Designer nur als Stufe 2 der Protokollierung sah). Migrations- und Versionsnummern werden erst beim Bau vergeben
(beim Merge gegen `main` prüfen). Der Begriff „Formular-Designer“ bleibt als Arbeitsname; im Programm heißt die
Seite „Dokumenten-Designer“.

## 1. Ziel

**Ein** Dokumentenmodell und **ein** Designer im PowerPoint-Stil für alles, was das PDH ausgibt: Folien des
Infobildschirms, Etiketten (ZPL, DYMO, Brother, A4-Bogen), Protokolle und Berichte, Schichtpläne, Briefkopf und
Mailtexte, Kanban-Karten, Scheine. Jedes Dokument hat einen **ISO-konformen Kopf** (Nummer, Revision, Status,
Ersteller, Prüfer, Freigeber, Datum, Seite x von y, Änderungshistorie), eine **Freigabe** und **Versionen**. Das
Management veröffentlicht **Standardvorlagen mit Verbindlichkeit** für Abteilungen und Benutzer. Zu **jeder**
Dokumentart gibt es Zeitplan und Trigger.

## 2. Entschieden (Anwender, 17.12.2026)

1. **Umfang = alles, was gedruckt, versendet, präsentiert oder weitergegeben wird.**
2. **Automatik für jede Dokumentart:** ein gemeinsames Zeitplanungs- und Trigger-Modul, nicht nur für Protokolle.
3. **Ein Designer im PowerPoint-Stil** für Folien, Etiketten, Protokolle, Schichtpläne und weitere Ausgaben, mit
   sämtlichen Variablen und Kombinationsmöglichkeiten; Standardformate und freie Formate; Vorschau und Freigabe.
4. **Firmenvorgabe wirkt verbindlich** auf Abteilungen und Benutzer: Wird im Management eine Standardvorlage
   veröffentlicht, ist das zu beachten (Vorrang, Ausnahmen, Rechte: Abschnitt 8).
5. **ISO-konforme Darstellung** mit Ersteller, Versionierung, Datum usw. integriert; bei Etiketten nicht sichtbar,
   aber hinterlegt.

Damit entfallen die Empfehlungen der ersten Fassung „getrenntes Layoutmodell“ und „nur Stufe 2 der
Protokollierung“.

## 3. Bestand (am Code gelesen) und ehrliche Einordnung

| Baustein | Wo | Umfang heute | Verhältnis zum neuen Modell |
|---|---|---|---|
| Protokoll-Vorlage | `internal/modules/protocol/template.go`, `render.go`, `builtin.go` | `Template` (Rand, Kopf, Inhalt, Fuß in mm), neun Elementtypen (`text, field, table, kpi, image, photos, line, box, signature`), wachsende Tabellen, Seitenumbruch, Wasserzeichen „Entwurf“, rund 600 Zeilen Renderer. Vorlagen als Daten (`protocol_templates`), Berichte unveränderlich in `protocols` (Migration 330), Versand mit Zuständen `sending/sent/error/unclear`. | **Beste Grundlage für das Kernmodell** (mm, Bereiche Kopf/Inhalt/Fuß, Tabellen, Bedingungen `When`/`HideEmpty`). Wird erweitert, nicht ersetzt. |
| Etiketten-Layout | `internal/web/label_designer.go` (`labelElement`: Position, Schrift, Zeilen, Präfix, Freitext, sichtbar), `label_templates*.go`, Migration 320, `labels.gohtml`, Zeichenwege PDF/ZPL/DYMO (`drawLayoutPDF`, `zplLayoutLabel`, `dymoLayoutLabel`) | Feste Feldliste je Art (`part, asset, it, kanban`), keine Tabellen; Größen aus `labelSizes`. Rund 2000 Zeilen Go. | Wird zu einer **Ausgabeart-Untermenge** des Kernmodells (Text, Feld, QR/Barcode, Linie, Logo). ZPL- und DYMO-Zeichner bleiben als Ausgabeschichten. Vorlagen werden migriert. |
| Folien Infobildschirm | `internal/web/terminal_slides.go` (791 Z.), `terminal_slides_store.go` (556), `slide_viewer.go`, `web/static/pdh-slides.js` (757), Tabelle `terminal_slides` (Migration 188 ff.) | **Kein freies Layout.** 14 feste Folienarten mit Parametern (Bild, Text, Vorgänge, Statistik Störungen/Tickets/Rüstzeiten/Stillstände, Grafana, Website, Schichtplan, Abwesenheiten, Dienste, Wartungsplanung, Aufgaben, Projekte im Jahresband), Dauer, Reihenfolge, Aktiv; Recht `terminal.slides.edit`. | Folie = Dokument 16:9 mit **Live-Objekten** (die 14 Arten werden Objekte mit denselben Parametern, ohne Funktionsverlust) plus frei platzierten Text-/Bild-/Formobjekten. Die Wiedergabeliste (Reihenfolge, Dauer, aktiv) bleibt eine eigene Sache der Anzeige. |
| Schichtplan-PDF | `internal/web/shift_pdf.go`, `shift_pdf_render.go` (fpdf, Raster mit Chips, Legende, A4/A3, Briefkopf) | Komplexes Spezialraster in Code. | Bleibt als **Sonderobjekt „Planraster Schicht“** (der Rasterzeichner bleibt Code); Format, Kopf, Fuß, Legende, Briefkopf kommen aus der Vorlage. |
| Briefkopf, Firmendaten | `protoLetterhead`, Firmenstammdaten (0.82.21) | Wird in Schichtplan, Protokollen, Mails gebraucht. | Wird Master-Objekt „Firmenkopf“. |
| Weitere feste PDFs | `lab_protocol.go`, `stocktake_pdf.go`, `maintenance_protocol.go`, Kanban-Karten (`kanban_labels.go`) | Je eigener fpdf-Code. | Später je Dokument umstellen. |
| Mail-Signaturen | `m365_signatures.go` (Platzhalter `%%Company%%`, `{Firma}`) | Signatur wird in Exchange hinterlegt. | **Bleibt außerhalb** (Abschnitt 15); nur Mailtext und Briefkopf-Block werden Vorlagen. |
| Zeitplan und Trigger | `protocol_schedules`, `protocol_triggers`, `protocol_events`, `protocol_jobs.go` | Täglich/wöchentlich/monatlich, Ereignisse, Pause am Spiegel und in der Wartung, je Anlass einmal. | Wird zum **gemeinsamen Auslöser-Modul** (Abschnitt 9). |
| Ablage und Versand | `protoAttach` (Anhang an Auftrag und Anlage, Dokumente-Baum `doc_kind='protocol'`), `sendProtocol`, `labCopyToDrive` (Netzlaufwerk, nur Labor), `printer_network.go` | Mail, Anhang, Laufwerk, Netzwerkdruck. | Zielschicht, gemeinsam (Abschnitt 9). |
| Firmenvorgaben | Muster `defaults.*`/`ui_defaults` mit Recht `system.ui_defaults`; Auflösung eigene → Rolle → Firma → Code (`dashboard_roles.go`, `quickstart.go`) | Bewährtes Vererbungsmuster. | Vorbild für Abschnitt 8. |
| Feldsätze | Migration 069 (`field_sets`, `field_defs`, `record_field_values`) | Zusatzfelder an Anlage, Person, Teil. | Als Datenquelle wählbar (Variablen). |

**Ehrliche Aufwandseinschätzung.** Das ist das größte Paket des PDH, größer als Etiketten-Designer (rund 2000
Zeilen) und Folien (rund 2400 Zeilen Go und JS) zusammen. Der Kern (Modell, Renderer, Kopf, Versionen) ist
überschaubar, weil das Protokollmodell trägt. **Das Risiko liegt in drei Dingen:**
(a) dem Designer-Editor im Browser (Objekte ziehen, skalieren, Ebenen, Master, Tabellen, Tastatur, Touch) – das
ist neue, große Frontend-Arbeit ohne Vorbild im Repository;
(b) den **Live-Objekten der Folien** und dem Schichtplan-Raster, die nicht statisch sind;
(c) der **verlustfreien Migration** von vier Bestandssystemen, die alle in Betrieb sind.
Realistisch sind neun aufeinander aufbauende Pakete (Abschnitt 16), über mehrere Monate; nutzbar ist nach den
ersten vier Paketen nur der Protokollteil. Nichts davon gilt als „fertig“, solange eine Ausgabeart noch auf dem
alten Weg läuft.

## 4. Begriffe

- **Dokumentart**: Art der Ausgabe mit eigenen Datenquellen (Wartungsprotokoll, Etikett Lagerplatz, Folie,
  Schichtplan, Arbeitsschein, Briefkopf …). Arten sind Programmcode.
- **Dokument (Vorlage)**: gestaltete Vorlage einer Art. Hat Nummer und Revisionen, gehört zu einer Ebene (Firma,
  Abteilung, Person).
- **Revision**: unveränderlich gespeicherte Fassung eines Dokuments (Entwurf → In Prüfung → Freigegeben →
  Ersetzt).
- **Ausgabe/Bericht**: ein aus Dokument und Daten erzeugtes Ergebnis. Berichte mit Archivpflicht sind
  `protocols`-Zeilen (nummeriert, unveränderlich); Etikettendruck und Folienanzeige erzeugen nur einen
  Verwendungsvermerk.
- **Objekt**: Element auf einer Seite (Text, Feld, Tabelle, Bild, Linie, Form, QR/Barcode, Unterschrift,
  Kennzahl, Foto, Live-Objekt).
- **Master**: wiederverwendbares Seitenlayout (Kopf, Fuß, Hintergrund, feste Objekte), wie der Folienmaster.
- **Variable**: Platzhalter aus der Datenquelle der Art (`{Anlage.Name}`).
- **Ausgabeart** (Renderer): Bildschirm/Folie, PDF, ZPL, DYMO, Druck, Mail.
- **Verbindlich/gesperrt**: Eigenschaft einer Firmenvorlage bzw. eines Objekts (Abschnitt 8).

## 5. Dokumentenmodell

### 5.1 Aufbau

Ein Dokument besteht aus: Kennung der Art, Seitenformat, **Master** (mindestens „Standard“; bis zu mehrere
Layouts wie „Titel“, „Tabelle“, „Foto“), **Seiten** (Reihenfolge, Master je Seite) und **Objekten** je Seite und
Master. Gespeichert wird als JSON-Definition einer Revision (Abschnitt 10). Das Protokoll-`Template` ist der
Spezialfall mit einem Master (Kopf/Fuß), einer Inhaltsseite und wachsendem Inhalt; sein JSON wird abwärts
gelesen (Abschnitt 14).

### 5.2 Seitenformate

Maße immer in **Millimetern**, auch für Folien (Bezugsgröße 16:9 = 320 × 180 mm, skaliert vektorbasiert auf den
Bildschirm; 4:3 = 240 × 180 mm).

| Gruppe | Formate |
|---|---|
| Papier | A3, A4, A5; Hoch oder Quer |
| Etiketten | alle Größen aus `labelSizes` (Brother, DYMO, Thermo, A4-Bögen) und freie Größe 20–210 × 10–297 mm (wie 0.82.188) |
| Folie | 16:9, 4:3 |
| Frei | Breite 20–420 mm, Höhe 10–594 mm (jede Art kann enger begrenzen, z. B. Etikett) |

Jede Dokumentart erlaubt eine Auswahl der Formate und Ausgabearten (Abschnitt 5.6); der Designer lässt anderes
nicht zu.

### 5.3 Objekttypen

`text` (mit Variablen), `field` (Bezeichnung + Wert), `table` (Quelle, Spalten, Sortierung, Filter, Summenzeile),
`repeat` (Wiederholbereich: eine Gruppe von Objekten je Datensatz, z. B. Kartenreihe, Chip-Liste), `kpi`, `image`
(Logo, Anhang), `photos`, `line`, `box`, `shape` (Rechteck, Ellipse, Pfeil), `qr`, `barcode`, `signature`,
`pagenumber` (Seite x von y), `date`, `docheader` (Dokumentenkopf, Abschnitt 6), `history` (Änderungshistorie),
`live` (Live-Objekt mit Parametern: die 14 Folienarten, Planraster Schicht). Alle Objekte haben Position, Größe,
Ebene (Z-Reihenfolge), Drehung (nur wo die Ausgabeart es kann), Stil (Schrift, Größe, Farbe aus Tokens oder
Vorlagenfarben, Rahmen, Hintergrund) und Bedingungen.

### 5.4 Variablen und Datenquellen

- Jede Dokumentart hat ein **Quellenverzeichnis** (Positivliste im Code): Baum aus Variablen mit Typ (Text, Zahl,
  Datum, Wahrheitswert, Bild, Tabelle), Beschriftung, Format und einer Sichtprüfung (welche Rechte nötig sind).
  Beispiele: Auftrag, Anlage mit Pfad, Person, Firma (Firmenstammdaten), Feldsatz-Werte der Anlage, Zeitbuchungen
  einer Person im Zeitraum, Materialbuchungen, Ausgabe, Messmittel, Kalibrierung.
- **Schreibweise** `{Quelle.Feld}` in Text, mit Formatangabe `{Auftrag.Beginn:TT.MM.JJJJ HH:mm}`,
  `{Menge:0,00}`, `{Text:max40}`. Der Designer bietet die Variablen zum Einfügen an (Baum), kein Tippen nötig.
- **Funktionen nur aus einer Positivliste**: Summe, Anzahl, Minimum, Maximum, Mittelwert, Runden, Datum
  formatieren, Text verketten, Standardwert („wenn leer“). Keine frei schreibbaren Ausdrücke, kein SQL, kein
  Code.
- **Kombinationen:** mehrere Variablen in einem Text, Variablen in Kopf/Fuß/Master, Variablen als Bedingung,
  Tabellenspalten mit Formeln aus derselben Positivliste (z. B. Dauer = Ende − Beginn).

### 5.5 Wiederholbereiche, Bedingungen, Umbruch

- **Tabelle** wächst nach unten, schiebt Folgeobjekte weiter, läuft mit wiederholter Kopfzeile auf Folgeseiten
  weiter (wie heute). **Wiederholbereich** wiederholt eine Objektgruppe je Datensatz (waagerecht/senkrecht,
  Spaltenzahl, bei Etiketten Karten je Blatt).
- **Gruppieren und Zwischensummen** nach einer Spalte der Quelle (z. B. je Anlage, je Person).
- **Bedingungen** je Objekt und je Seite: `wenn Feld leer / nicht leer / = / ≠ / > / < Wert`, `UND/ODER` über
  höchstens drei Teile; „ohne Inhalt entfällt samt Höhe“ (`HideEmpty`). Seitenregeln: Seitenumbruch vor,
  zusammenhalten mit nächstem, Seite nur wenn Tabelle Zeilen hat.
- **Rechtebezogene Auslassung:** fehlt der erzeugenden Person die Sicht auf eine Quelle, steht das Objekt leer
  mit Vermerk „Auszug“ (wie Zeitprotokoll), nie mit Daten.

### 5.6 Ausgabearten und ihre Fähigkeiten

| Ausgabeart | Objekte | Bemerkung |
|---|---|---|
| **PDF** (fpdf, vorhanden) | alle außer `live` mit Browser-Inhalt | Papier, Etiketten-PDF, Kanban A4, Schichtplan; Planraster als Sonderobjekt |
| **ZPL** (Zebra) | Text, Feld, QR, Barcode, Linie, Box, Logo-Bitmap; keine Tabellen, Drehung 0/90/180/270 | Designer meldet beim Gestalten, was ein gewähltes Gerät nicht kann |
| **DYMO** | wie ZPL, Zeilen/Schrift wie heute (`dymoLayoutLabel`) | direkt über DYMO Connect oder Browser |
| **Bildschirm/Folie** (HTML/SVG im Browser) | alle, dazu `live` | skaliert auf Bildschirm; keine Pixelmaße im Dokument |
| **Mail** | `text`, `field`, `image`, `table` einfach | HTML- und Textfassung, Betreff als Variablentext, Anhang PDF optional |
| **Druck** | PDF an Netzwerkdrucker | wie `printer_network.go` |

Eine Vorlage hat eine **Pflichtausgabeart** (z. B. Etikett: ZPL oder DYMO oder PDF) und optional weitere. Der
Designer prüft bei jeder Änderung, ob das Dokument auf allen gewählten Ausgabearten darstellbar ist, und sagt
das vorher („Tabelle auf Zebra nicht möglich“).

### 5.7 Vorschau

Vorschau mit **Beispieldaten** der Art (immer) und mit **echten Daten** eines gewählten Datensatzes (nur einer,
den die betrachtende Person sehen darf). Vorschau zeigt je Ausgabeart; Wasserzeichen „Entwurf/In Prüfung“.

## 6. ISO-konformer Dokumentenkopf

Der **Dokumentenkopf** ist ein Standardobjekt (Master, im Designer einfügbar, in der Firmenvorlage sperrbar).
Felder (jedes ein- und ausblendbar, Reihenfolge fest):

| Feld | Quelle |
|---|---|
| Titel | Name des Dokuments bzw. des Berichts |
| Dokumentennummer | Nummer der Vorlage (z. B. `FB-0012`; Nummernkreis `FB-0001` global fortlaufend, Frage 5) |
| Version/Revision | Revisionsnummer der freigegebenen Fassung (z. B. `Rev. 3`) |
| Status | Entwurf, In Prüfung, Freigegeben, Ersetzt (Wasserzeichen bei Entwurf und Ersetzt) |
| Ersteller | Person, die die Revision angelegt hat, mit Datum |
| Prüfer | Person, die geprüft hat, mit Datum |
| Freigeber | Person, die freigegeben hat, mit Datum; Vermerk „selbst freigegeben“ wie in der Protokollierung |
| Datum | Ausgabedatum des Berichts; Gültig ab der Revision |
| Berichtsnummer | Nummer der Ausgabe (z. B. `WP-2027-0001`, vorhanden) |
| Abteilung/Geltungsbereich | Abteilung der Vorlage bzw. des Datensatzes |
| Seite x von y | `pagenumber` |
| Änderungshistorie | Objekt `history`: Revision, Datum, Autor, Änderungsvermerk; im Fuß der letzten Seite oder eigenes Blatt |

Zwei Darstellungen: **ISO-Tabellenkopf** (Rahmentabelle: Logo | Titel | Nummer/Rev./Datum, Zeile mit
Ersteller/Prüfer/Freigeber) und **kompakt** (eine Zeile). Das Dokument ist das **Formblatt**, der Bericht seine
**Ausgabe**; der Kopf nennt beides („Formblatt FB-0012 Rev. 3 · Bericht WP-2027-0001“).

**Bei Etiketten ist der Kopf nicht sichtbar, aber hinterlegt:** die Revision (Nummer, Rev., Freigeber, Datum)
steht in der Vorlage, im **Verwendungsvermerk** jedes Druckauftrags (Wer, wann, welche Vorlage in welcher
Revision, wie oft) und im Druckverlauf. Optional kann eine Etikettenvorlage die Revision als kleinen Klartext
oder in einem QR-Feld einbetten (Haken je Vorlage, Vorgabe aus). Bei **Folien** ist der Kopf ausgeblendet, Revision
und Verwendung hinterlegt wie bei Etiketten.

## 7. Lebenszyklus, Versionen, Freigabe

**Stand einer Revision:** Entwurf → In Prüfung → Freigegeben → Ersetzt.

1. **Entwurf:** frei änderbar (nur Ersteller und `forms.create`); Zwischenspeicher alle 30 s.
2. **In Prüfung:** eingefroren; Prüfer (Recht `forms.release` am Dokument) gibt zurück (mit Grund) oder weiter.
3. **Freigegeben:** unveränderlich (Datenbankauslöser wie bei `protocols`), Fingerabdruck SHA-256 über die
   kanonische JSON-Definition, Freigeber, Datum. Ab jetzt gilt sie für neue Ausgaben; die frühere Revision wird
   **Ersetzt** und bleibt lesbar (Revisionsliste, Vergleich zweier Revisionen im Designer).
4. **Änderung** = neue Revision aus der freigegebenen als Entwurf, mit Pflicht-Änderungsvermerk; sie füllt die
   Änderungshistorie.

**Vier-Augen:** Für Firmenvorlagen (verbindlich) und Dokumente mit Archivpflicht (Protokolle, Scheine) muss der
Freigeber ≠ Ersteller sein; Ausnahme wie in der Protokollierung: wer das Recht hat, darf auch eigene Arbeit
freigeben, wenn kein anderer Freigeber erreichbar ist, mit sichtbarem Vermerk „selbst freigegeben“ und
Benachrichtigung der Verantwortlichen. Für Etiketten und Folien ist die Freigabe je Art einstellbar
(Vorgabe: Etiketten und Folien **optional**, Protokolle/Scheine **Pflicht**; Frage 6).

**Berichte** (erzeugte Ausgaben) erinnern sich an `document_id` und `revision`; **eine spätere Änderung der
Vorlage wirkt nie zurück**. Fehlerhafte Berichte werden wie in der Protokollierung durch eine neue Fassung
berichtigt.

## 8. Firmenvorgabe, Vererbung, Vorrang, Rechte

### 8.1 Ebenen

1. **Mitgeliefert** (Programm, `builtin`): nur kopierbar, nie änderbar.
2. **Firma** (Management veröffentlicht): gilt für alle.
3. **Abteilung** (einschließlich Unterabteilungen): abgeleitet von der Firmenvorlage oder eigenständig.
4. **Eigene Kopie** (Person): nur für sie selbst (Entwürfe, Spezialfälle, Vorlagen für eigene Etiketten).

### 8.2 Vorrang (entschieden, Frage 3)

Beim Erzeugen gilt die **engste freigegebene Ebene, die nicht gegen eine verbindliche Firmenvorlage verstößt**:
eigene Kopie → Abteilung → Firma → mitgeliefert. Existiert für die Art eine **verbindliche Firmenvorlage**, gilt
sie für alle als Standard; Abteilungen und Personen dürfen nur ihre **freien Bereiche** abwandeln und müssen
sonst auf die Firmenvorlage zurückfallen. Wer eine **abweichende** Vorlage braucht, beantragt eine **Ausnahme**
(8.4).

### 8.3 Gesperrte Teile

Jede Firmenvorlage markiert Objekte und Eigenschaften als **gesperrt**:

- typisch gesperrt: Dokumentenkopf, Fußzeile mit Seitenzahl, Logo, Firmenfarben und Schriften, Seitenformat,
  Ausgabearten, Pflichtfelder;
- **frei** (Standard): Inhalt der Mitte, zusätzliche Tabellen/Felder, Texte, Anordnung innerhalb freier Bereiche.

**Technik (kein Kopieren):** Eine abgeleitete Vorlage speichert nur ihre **Abweichungen** (Overlay) und verweist
auf `base_document_id`. Beim Erzeugen wird die Basisrevision gelesen, gesperrte Teile kommen **immer aus der
aktuellen Basis**, freie Teile aus dem Overlay. Damit wirkt eine neue Firmenrevision sofort auf alle neuen
Ausgaben, ohne dass Abteilungen nachziehen müssen. Passt ein Overlay nicht mehr (z. B. ein gelöschtes
Basisobjekt), wird die Ableitung markiert „Basis geändert – bitte prüfen“ und fällt bis zur Prüfung auf die Basis
zurück; die Abteilungsleitung wird benachrichtigt.

### 8.4 Ausnahmen

- Je Dokument (und Objekt) kann die Firma `Abteilung darf abweichen` setzen (Haken).
- Eine **Ausnahme für eine Abteilung** (befristet, mit Grund) setzt nur das Management (`forms.admin` überall);
  sie ist an der Vorlage sichtbar und läuft ab.
- Nicht ausnehmbar: Dokumentenkopf-Pflichtfelder (Nummer, Revision, Status, Freigeber), Fingerabdruck,
  Pflicht-Freigabe bei Archivarten.

### 8.5 Rechte: ein Modell für alle Dokumentarten (ersetzt alle früheren Vorschläge)

Es gibt **fünf Rechte**: vier auf Wunsch des Anwenders (17.12.2026) und `forms.release` (Frage 17, entschieden). Kategorie
„Formulare“, alle mit **Abteilungsebene** (`role_permissions.department_id`, `user_permissions.department_id`,
`internal/core/rbac/scope.go`); an einem Dokument immer `h.hasPermRec(r, recht, "document", id)`, an einem
Bericht zusätzlich die Datenrechte der Quelle (Abschnitt 11). Sie gelten für **alle** Dokumentarten (Protokolle,
Etiketten, Folien, Schichtplan, Scheine …); die frühere Aufteilung `protocols.*`, `labels.design`,
`terminal.slides.edit`, `documents.*` und `forms.fill/view/admin` entfällt.

| Recht | Bedeutung | Abteilungsebene |
|---|---|---|
| `forms.admin` **Formular-Administrator** | alles; Standardvorlagen **veröffentlichen** (verbindlich, gesperrt, Ausnahmen), **Fremdes löschen**, Nummernkreise und ISO-Kopf einstellen, Regeln aller verwalten, Aufbewahrung. Ist das Bereichsadministrator-Recht (`h.isAreaAdmin`): **als Einziger endgültig löschen** | Mit Abteilung: alles innerhalb der Abteilung (Fremdes löschen, abteilungseigene Vorlagen freigeben/verwalten). **Veröffentlichen von Firmenvorlagen, Nummernkreise, ISO-Kopf: nur „überall“** |
| `forms.create` **Formulare erstellen** | Vorlagen und Entwürfe gestalten, kopieren, zur Prüfung geben; Berichte aus Vorlagen erzeugen und Ausfüllformulare **verwenden**; eigene Regeln (Zeitplan, Trigger) anlegen, soweit die Ziele erlaubt sind | Abteilung des Dokuments; eigene Kopien (Ebene Person) überall |
| `forms.view` **Formulare lesen** | Formulare der **eigenen Abteilung** (und die verbindlichen Firmenvorlagen) lesen, Vorschau, **verwenden** (Bericht aus sichtbaren Daten als Entwurf erzeugen, Ausfüllformular ausfüllen), PDF am Bildschirm ansehen; **nicht gestalten**; freigegebene Berichte nur der Abteilung und der eigenen Daten sehen | Abteilung des Dokuments |
| `forms.print` **Formular drucken** (getrennt, „papierloses Büro“) | alles, was Papier hervorbringt (Festlegung unten). Ohne dieses Recht bleiben Ansehen, Verwenden, Ablage und Versand je Regel möglich | Abteilung des Dokuments |
| `forms.release` **Formular freigeben** (entschieden, Frage 17) | prüfen und freigeben (Vier-Augen nach Abschnitt 7) | Abteilung des Dokuments |

Allgemeine Regeln: `forms.create` schließt `forms.view` ein, `forms.admin` schließt alle anderen ein (wie bei
`<bereich>.admin`), außer ein ausdrücklich verbotenes Einzelrecht. **Rechte nur weitergeben, die man selbst hat**
(`mayGrant`/`mayGrantIn`), jede neue Route in `gateRules`, Löschrouten prüfen `h.isAreaAdmin`. Das Anzeigerecht
des Bereichs der Seitenleiste bleibt `bereich.*` (blendet nur aus).

**Rechtetabelle (Tätigkeit × Recht)** – „✓“ genügt, „und“ = zusätzlich nötig, „–“ nicht erlaubt.

| Tätigkeit | `view` | `create` | `print` | `release` | `admin` |
|---|---|---|---|---|---|
| Vorlage lesen, Vorschau, Revisionen sehen | ✓ | ✓ | – | ✓ | ✓ |
| Bericht aus Vorlage erzeugen (Entwurf), Ausfüllformular ausfüllen | ✓ | ✓ | – | ✓ | ✓ |
| Vorlage gestalten, kopieren, Entwurf speichern, zur Prüfung geben | – | ✓ | – | – | ✓ |
| Eigene Kopie (Ebene Person) anlegen | – | ✓ | – | – | ✓ |
| Prüfen und Freigeben (Revision, Bericht) | – | – | – | ✓ | ✓ |
| Freigabe auch als benannte verantwortliche Person (ohne Recht, wie Protokollierung) | – | – | – | – | – (Mechanismus, kein Recht) |
| Bericht per Hand senden an Benutzer | – | ✓ | – | – | ✓ |
| Bericht per Hand senden an externe Adressen | – | – | – | ✓ | ✓ |
| Regel (Zeitplan, Trigger) anlegen für Ziele Anhang/Mail/Laufwerk/Bildschirm | – | ✓ | – | – | ✓ |
| Regel mit Aktion „Drucken“ anlegen | – | ✓ und | ✓ | – | ✓ |
| Herunterladen als PDF (Festlegung unten) | ✓ | ✓ | – | ✓ | ✓ |
| Drucken (Browser, Drucker, Etikett) | – | – | ✓ | – | ✓ |
| Firmenvorlage veröffentlichen, verbindlich/gesperrt, Ausnahme erteilen | – | – | – | – | ✓ überall |
| Nummernkreise, ISO-Kopf (Dokumentenkopf-Vorgaben) einstellen | – | – | – | – | ✓ überall |
| Fremde Vorlagen/Entwürfe löschen, unbenutzte | – | – | – | – | ✓ |
| Endgültig löschen (Bericht-Ablauf nach Aufbewahrung) | – | – | – | – | ✓ |
| Rechte vergeben | nur, was man selbst hat | | | | |

**Was zählt als „Drucken“ (entschieden, Frage 18).** Als **Drucken** zählt, was das PDH **zu Papier oder auf einen
Etikettendrucker bringt oder dafür aufbereitet anbietet**, ausgelöst von einer Person:

| Weg | Zählt als Drucken? | Begründung |
|---|---|---|
| Druckansicht im Browser („Drucken“-Knopf, `?print=1`) und Browser-Strg+P auf PDH-Druckseiten | **ja** | Die Seite bietet Papier an; ohne Recht wird der Knopf grau mit Grund und die Druckansicht verweigert |
| Ausgabe an Netzwerkdrucker (PDF an Drucker) | **ja** | Papier |
| Etikettendruck: Zebra/DYMO direkt, Brother/A4-Bogen, Druck über den Browser | **ja** (und bei Direktdruck wie heute `printers.use`) | Papier/Etikett; `printers.use` bleibt die technische Erlaubnis, den Drucker zu nutzen, `forms.print` die inhaltliche |
| Regel mit Aktion „Drucken“ (Zeitplan/Trigger) | **ja**, geprüft bei der **Regel-Person** | Läuft mit den Rechten der Person der Regel; verliert sie das Recht, ruht die Regel |
| PDF am Bildschirm ansehen | **nein** | papierloses Büro: das ist der gewünschte Weg |
| **Herunterladen als PDF** | **nein** (entschieden) | Ablage und Weitergabe digital gehören zum papierlosen Büro; Entwürfe tragen das Wasserzeichen „Entwurf“. Das PDH kann das Drucken einer heruntergeladenen Datei nicht verhindern (ehrliche Grenze) |
| Ablage am Vorgang/an der Anlage, Netzlaufwerk, Mail-Anhang | **nein** | Versand bzw. Ablage, nicht Papier |
| Folie am Bildschirm | **nein** | Anzeige |

Am **Terminal und Leitstand** gilt die Person der Karte, nicht der Systembenutzer. Wo ohne Karte gedruckt wird
(Gerätekonto), bekommt das Gerätekonto `forms.print` nur, wenn der Administrator es ausdrücklich einstellt.

**Einführung (Migration, niemand wird ausgesperrt).** Beim Einspielen jedes Pakets bekommen die bisherigen
Inhaber die entsprechenden neuen Rechte mit **derselben Abteilungsebene** (Rolle und Einzelrechte, Verbote bleiben
Verbote):

| Alt | Neu | Bemerkung |
|---|---|---|
| `protocols.view` | `forms.view` | gleiche Abteilungsebene |
| `protocols.create` | `forms.create` | |
| `protocols.release` (Admin, Manager, Anlagenverantwortliche/r, Meister) | `forms.release` | verhindert, dass Meister/Manager Administratorrechte bekommen |
| `protocols.send` | `forms.create` (intern) und `forms.release` (extern) | bisherige Inhaber Admin/Manager erhalten beides |
| `protocols.admin` | `forms.admin` | gleiche Abteilungsebene; „überall“ nur, wenn bisher überall |
| `labels.design` (kam aus `inventory.edit`/`inventory.admin`/`printers.manage`) | `forms.create` | gilt ab Umstellung der Etiketten (D5); bis dahin bleibt `labels.design` für Etiketten wirksam. Folge: Etiketten-Gestalter können auch andere Arten als **Entwurf** gestalten, nicht freigeben und nicht an Daten, die sie nicht sehen dürfen |
| `terminal.slides.edit` | `forms.create` | ab Umstellung der Folien (D6); `forms.admin` nur, wer schon `protocols.admin` hatte |
| `printers.use` und alle Rollen, die bisher Protokolle, Etiketten, Kanban-Karten oder Schichtpläne drucken konnten | `forms.print` | Vorgabe: **alle, die `forms.view` bekommen, bekommen auch `forms.print`**, damit sich zunächst nichts ändert; der Betrieb nimmt es danach je Rolle zurück |
| `inventory.admin`, `infrastructure.admin`, `it.admin` usw. | – | bekommen **kein** `forms.admin` (Formular-Administrator ist ein eigener Bereich); Admin-Rolle bekommt alle |
| `printers.manage` | bleibt | Drucker einrichten, nicht Dokumente |
| `screensaver.release`, `screensaver.assign`, `screensaver.windows` | bleiben | Verwendung bzw. Gerätezuordnung der Folien, nicht Gestaltung |
| `templates.admin` (Office/Signaturen), `system.ui_defaults` | bleiben | andere Vorlagenarten |

Die alten Rechte werden **nach** der Umstellung der jeweiligen Art aus Rollen, Rechteliste, Handbuch und Tests
bereinigt (Rolle `bildschirmschoner` und Gerätekonten ausgenommen). Die Migration nutzt dieselbe Technik wie
Migration 320 und 331 (Rolle, dann Einzelrechte nachrechnen, nur Abweichungen eintragen) und ist wiederholbar.
Ein Wächtertest stellt sicher, dass jede Art genau diese Rechte prüft (`TestDocumentRightsPerKind`).
### 8.6 Was ein Benutzer sieht

Liste „Vorlagen“ mit Art, Ebene (Firma/Abteilung/eigene), Stand, Revision, „verbindlich“-Marke und
Abweichungs-Hinweis. Bearbeiten einer abgeleiteten Vorlage zeigt gesperrte Teile grau mit Schloss und Grund.

## 9. Auslöser und Ziele für jede Dokumentart (gemeinsames Modul)

Das Protokoll-Modul (`protocol_schedules`, `protocol_triggers`, `protocol_events`, `protocol_jobs.go`) wird zu
einem **Auslöser-Modul für alle Dokumentarten**: Regel = Dokumentart + Vorlage + Auslöser + Aktion + Ziele.

**Auslöser (je Art, soweit sinnvoll):**
- **Zeitplan:** täglich/wöchentlich/monatlich zu einer Uhrzeit, Zeitraum Vortag/Vorwoche/Vormonat (vorhanden);
  neu: **Gültigkeitsfenster** (von–bis, Wochentage), vor allem für Folien.
- **Ereignis:** Abschluss eines Vorgangs, Ausgabe/Rückgabe, Kalibrierung, Prüfpflicht erledigt, Inventur
  abgeschlossen, Anlage angelegt, Bericht freigegeben, Vorlage veröffentlicht (vorhanden bzw. ergänzt).
- **Von Hand.**

**Aktionen** (je Art begrenzt): *Erzeugen*, *Freigeben* (nur Arten ohne Pflicht-Freigabe), *Zustellen*,
*Anzeigen* (Folie in die Wiedergabeliste aufnehmen/ausblenden nach Zeitfenster oder Ereignis), *Drucken* (Etikett
in eine Druckwarteschlange legen, **nie ohne feste Druckerzuordnung und nie ohne Menge**; die Regel-Person braucht `forms.print`).

**Ziele:** Anhang an Anlage/Vorgang (Dokumente-Baum), Netzlaufwerk (Muster `{Art}/{Jahr}/{Anlage}/{Nummer}.pdf`,
Platzhalter nur aus festem Katalog, Pfadteile bereinigt, aus `labCopyToDrive` zum gemeinsamen Dienst gehoben),
Mail, Netzwerkdruck, Bildschirm (Wiedergabeliste). Nextcloud über das eingebundene Netzlaufwerk.

**Fehlerverhalten (unverändert aus der Protokollierung):** Zustellung steht vor dem Versuch auf `sending`;
**`sending` und `unclear` werden nie von selbst wiederholt** (Knopf „Erneut senden“ für Berechtigte).
Eindeutiger Fehler: Wiederholung nach 15 min, 1 h, 6 h, 24 h, dann Schluss, Grund in der Regelliste. Ein Bericht je
Anlass und Regel höchstens einmal (Schlüssel), eine Zustellung höchstens einmal je Ziel und Bericht. Kein Lauf am
Spiegel und in der Wartung. Ein Fehler bei einem Ziel hält andere nicht auf. Fällt die Person der Regel weg oder
verliert das Recht, ruht die Regel und meldet es.

## 10. Datenmodell (Skizze)

Alle neuen Tabellen mit `id UUID PRIMARY KEY DEFAULT pdh_uuid_v7()`.

- **`documents`**: `kind` (Dokumentart), `name`, `doc_number` (Nummernkreis), `scope` (`builtin`/`company`/
  `department`/`personal`), `department_id`, `owner_id`, `base_document_id` (Ableitung), `binding` (verbindlich),
  `allow_override`, `is_default`, `current_revision_id`. Eindeutig je Art, Ebene und Name.
- **`document_revisions`**: `document_id`, `rev` (ganzzahlig, je Dokument), `state`
  (`draft/review/released/superseded`), `definition jsonb` (Format, Master, Seiten, Objekte, Ausgabearten,
  gesperrte Teile), `overlay jsonb` (nur bei Ableitung), `fingerprint` (SHA-256), `change_note`, `created_by/at`,
  `reviewed_by/at`, `released_by/at`, `self_released`. Auslöser: freigegebene und ersetzte Revisionen sind
  unveränderlich; Löschen nur Entwürfe.
- **`document_uses`**: `document_id`, `revision`, `output` (pdf/zpl/dymo/screen/mail/print), `by_user`, `at`,
  `count`, `ref`. **Nur Anhängen**. Das ist die „Hinterlegung“ bei Etiketten und Folien.
- **`protocols`** (vorhanden): bekommt `document_id`, `document_revision`, `pdf_sha256`; sonst unverändert.
- **`doc_schedules`, `doc_triggers`, `doc_events`**: aus den Protokoll-Regeln verallgemeinert; die alten Tabellen
  werden migriert (Spalten `document_kind`, `document_id`, `action`, `targets jsonb`, `valid_from/to`,
  `weekdays`), Verhalten alter Regeln bleibt.
- **`report_deliveries`**: Zustellungen mit `target`, `state`, `attempts`, `error`, `next_try_at`; Mail bleibt in
  `protocol_sends` (gleiche Sperre `protoClaimSend`).
- **Nummernkreise:** `doc_numbers` für Formblatt-Nummern (Frage 5); Berichtsnummern bleiben `protocol_numbers`.
- **Aufbewahrung:** freigegebene Revisionen und Berichte werden nie automatisch gelöscht; Frist (Vorgabe 10
  Jahre) nur als Warnliste; Löschen vor Ablauf nie, danach nur `forms.admin` mit Nachfrage.

## 11. Sicherheit

- **Datenquellen sind eine Positivliste im Code** (Dokumentart → Variablen, Tabellen, Funktionen). Vorlagen
  nennen nur Schlüssel daraus; **nie SQL, Ausdrücke, Dateipfade oder Skripte**. Unbekannte `{Platzhalter}` bleiben
  wörtlich stehen. Live-Objekte nehmen nur die vorhandenen, geprüften Parameter (Grafana-/Website-URLs wie heute
  über `validateGrafanaSlideURL`/`validateWebsiteSlideURL`).
- **Rechte der Daten = Rechte der erzeugenden Person** (bei Zeitplan und Trigger die Person, die die Regel zuletzt
  gespeichert hat). Abteilungssicht, Anlagen im Bau (`constructionSees`), Feldsatz-Rechte gelten je Quelle;
  Gestalten gibt keine Leserechte. Die Vorschau mit echten Daten prüft die Sicht der betrachtenden Person.
- **Infobildschirm ohne Anmeldung:** Folien zeigen wie heute nur, was für den Bildschirm freigegeben ist (kein
  Rechtegewinn durch Variablen; Grafana-Folien bleiben aus dem Bildschirmschoner ausgeschlossen).
- **Unveränderlich:** freigegebene Revisionen (Auslöser in der Datenbank), Fingerabdruck von Definition und PDF,
  Revisionsvermerk im Bericht, `document_uses` nur anhängen.
- **Injektion:** Text läuft durch `clean` und Zeichensatzprüfung; CSV-Auszüge schützen Textzellen gegen
  Formeln; HTML-Ausgabe für Folie und Mail nur über geprüfte Ersetzung (Escape), nie rohes HTML aus Vorlagen;
  Bilder/Logo nur aus Anhängen und Firmenstammdaten mit Sichtprüfung, Dateityp und Größe wie Anhänge.
- **Netzlaufwerk-Pfade:** feste Platzhalter, bereinigte Komponenten, kein `..`, kein absoluter Pfad.
- **Unklarer Versand wird nie wiederholt** (Abschnitt 9). **Doppelversand** verhindert die Sperre.
- **Druckwarteschlange:** nie automatisch Mengen über einer Obergrenze je Regel (Vorgabe 200), nie an einen
  anderen als den festgelegten Drucker.
- **Gesperrte Teile** sind serverseitig erzwungen (Overlay wird beim Speichern gegen die Sperrliste geprüft),
  nicht nur im Designer ausgegraut.
- Jede neue Route in `gateRules`, jede schreibende Route mit Rolle/Rang- und Abteilungsprüfung, Löschen nur
  Bereichsadministrator.

## 12. Oberfläche

- **Seiten:** Vorlagenliste (Seitenvorlage *Liste*), Dokument-Detail mit Revisionen, Verwendungen und Regeln
  (*Detail*), Designer (*Druck* wie der Etikettenvorlagen-Editor), Regeln/Zeitpläne/Trigger (*Liste*),
  Zustellungen als Reiter am Bericht; alle in `pageTemplateDefs` eintragen
  (`TestEveryPageExactlyOneTemplate`, `TestDetailPrintRoutesRegistered`).
- **Designer im PowerPoint-Stil im Mittelfeld:** links Seiten (Miniaturen, hinzufügen, verdoppeln, ziehen), in der
  Mitte die Seite in Druckgröße mit Zoom und Hilfslinien, rechts Eigenschaften des Objekts/der Seite/des Masters;
  **alle Knöpfe im Menüband** (Reiter *Start, Einfügen, Entwurf, Anordnen, Ansicht, Prüfen*): Einfügen (Text,
  Variable, Tabelle, Wiederholbereich, Bild, Form, QR/Barcode, Unterschrift, Dokumentenkopf, Seitenzahl,
  Live-Objekt), Anordnen (ausrichten, verteilen, Reihenfolge, gruppieren, sperren, einrasten), Entwurf (Master,
  Layouts, Farben, Schriften, Format), Ansicht (Zoom, Raster, Ausgabeart-Vorschau), Prüfen (Verträglichkeit mit
  Ausgabearten, Prüfung der Variablen, Vergleich mit voriger Revision, an Prüfung geben, Freigeben).
  Rückgängig/Wiederholen, Kopieren/Einfügen, Pfeiltasten, Maus und Finger. Im klassischen Rahmen dieselben Knöpfe
  als Leiste über der Seite (klassischer Rahmen sonst unverändert).
- **Technik:** Skript in `web/static/ui/pdh-doc-designer*.js`, Stil in `web/static/ui/` mit Tokens (keine festen
  Farben, `TestColorLiteralsRatchet`), keine Vorlagen-Syntax in den Dateien, Texte über `pdhT`, Werte über
  `pdh-boot`. Der Editor arbeitet auf dem JSON-Modell im Browser; der Server prüft alles beim Speichern.
- Beide Rahmen, Fiori/Fluent, hell/dunkel, 320/390/768/1024/1366 px, 120–160 %. Am Handy **nur Vorschau und
  Prüfen/Freigeben**, Gestalten ab 1024 px.
- **Handbuch:** neues Kapitel „Dokumente gestalten“ mit „So geht's“-Schritten (Vorlage kopieren, Variable
  einfügen, Vorschau, zur Prüfung geben, freigeben, Firmenvorlage veröffentlichen, Ausnahme beantragen, Regel
  anlegen), Skizze in `help_figures.gohtml`; die bestehenden Kapitel (Etiketten, Protokollierung, Infobildschirm,
  Schichtplan) verweisen darauf. Änderungsprotokoll `### Neu`/`### Sicherheit`, Übersetzungen en/ro/tr/mk.

## 13. Tempo-Ziele

- Designer öffnet bei 5 Seiten und 100 Objekten in unter 1,5 s, Objekte ziehen ohne Serveraufruf, Speichern auf
  Knopfdruck und Zwischenspeicher alle 30 s.
- Vorschau mit Beispieldaten unter 1 s, mit echten Daten unter 3 s.
- Bericht mit einer Seite unter 2 s, Zeitprotokoll mit 2000 Buchungen unter 10 s (Tabellen mit einer Abfrage
  je Quelle, nicht je Zeile).
- Etikettendruck: 100 Etiketten (ZPL) in unter 5 s erzeugt; DYMO/Zebra-Druckwege nicht langsamer als heute.
- Folienwechsel am Infobildschirm nicht langsamer als heute (Vorlagen werden zwischengespeichert, Revision als
  Schlüssel).
- Zeitplan-Lauf mit 100 Berichten unter 5 min, Fehler bei einem bricht nie den Lauf ab.

## 14. Migration des Bestands (schrittweise, ohne Funktionsverlust)

Grundregel: **Je Dokumentart wird erst umgestellt, wenn die neue Ausgabe nachweislich dasselbe zeichnet.** Der
alte Weg bleibt bis dahin und danach **eine Nebenversion lang** als Rückfall (Schalter in den Core-Einstellungen).

| Art | Weg | Gleichheitsnachweis |
|---|---|---|
| Protokolle (Wartung, Zeit) | `protocol_templates.definition` wird gelesen und als Revision 1 „Übernommen“ (freigegeben, Freigeber „System“) angelegt; neue Felder (Dokumentenkopf) erst in Revision 2 | Vergleichsbilder (PDF → Bild) alt/neu in Tests |
| Etiketten | `label_templates` (Migration 320) → `documents` der Arten Lagerplatz, Anlage, IT, Kanban; `labelElement` → `text/field/qr`-Objekte; ZPL/DYMO weiter über die vorhandenen Zeichner; „Eigene <Größe>“ bleibt Standard je Größe | Test: gleicher ZPL-Text, gleiche DYMO-XML, gleiches PDF wie heute |
| Folien | 14 Folienarten → Live-Objekte; jede `terminal_slides`-Zeile → Dokument 16:9 mit einem Vollflächen-Live-Objekt; Wiedergabeliste bleibt (Reihenfolge, Dauer, aktiv) | Anzeige-Test je Art, kein sichtbarer Unterschied |
| Schichtplan-PDF | Sonderobjekt „Planraster“, Vorlage steuert Format/Kopf/Fuß/Legende; Rasterzeichner bleibt | PDF-Vergleich je Format (A4/A3, 1–8 Wochen) |
| Briefkopf, Mailtext | Master „Firmenkopf“ und Mail-Vorlage | Mailtexte unverändert |
| Kanban-Karten, Labor, Inventur, Scheine | später je einzeln | je Art Nachweis wie oben |

Alte Rechte, alte Seiten und alte Einstellungen werden **nach** der Umstellung der jeweiligen Art bereinigt
(AGENTS.md: Entfallenes entfernen), Handbuch und Skizzen im selben Schritt.

## 15. Nicht dabei

- Keine qualifizierte elektronische Unterschrift (nur Name, Datum, Uhrzeit und optional ein einfaches
  Unterschriftsbild in den Ausfüllformularen).
- Keine frei programmierbaren Vorlagen (keine Ausdrücke, Schleifen, Skripte, Abfragen durch Anwender).
- Keine neuen Datenquellen durch Anwender; neue Quellen bringt das Programm mit.
- Keine Animationen/Übergänge/Vorführansicht der Folien in dieser Linie („Folien wie PowerPoint“ mit Überblenden
  war ohnehin als eigenes Paket nach 0.90.x vorgesehen); das Dokumentenmodell lässt Platz dafür.
- Keine M365-Signatur (bleibt in Exchange), kein E-Mail-Eingang, kein Nextcloud-/SFTP-Ziel eigens.
- Keine Rückwirkung auf freigegebene Berichte und keine nachträgliche Änderung gedruckter Etiketten.
- Keine Mehrsprachigkeit je Vorlage (eine Sprache je Vorlage, Standard Deutsch); Sprachvarianten später.
- Keine Umstellung aller Altdokumente in einem Schritt.

## 16. Teilpakete und Reihenfolge

Jedes Paket wird für sich gebaut, von Claude und Codex geprüft, gemergt und auf den Testverbund gebracht.
Migrationsnummern und Versionen beim Bau.

1. **D1 Kernmodell und Dokumentenkopf:** `documents`, `document_revisions`, `document_uses`, JSON-Modell
   (Objekte, Master, Formate, Variablen/Quellenverzeichnis mit Rechteprüfung), Renderer PDF auf Basis `protocol`,
   Dokumentenkopf (ISO) und `history`, Fingerabdruck, Revisionslogik. Protokolle (Wartung, Zeit) werden als
   Revision 1 übernommen und rendern über das neue Modell. **Noch kein freier Designer** (einfache
   Eigenschaftenliste), aber Versionen, Prüfung und Freigabe funktionieren. Die Rechte `forms.*` samt
   Migrationsabbildung (Abschnitt 8.5) kommen schon mit D1, weil die Protokolle umgestellt werden. Der Bauplan
   teilt D1 in **D1a** (Modell, Migration, Rechte, Revisionen, Kopf-Daten) und **D1b** (Ausgabe mit Kopf,
   Umstellung der Protokolle, Gleichheitsnachweis), je mit eigener Version.
2. **D2 Designer-Editor:** PowerPoint-Stil im Mittelfeld, Menüband, Objekte, Master, Tabellen,
   Wiederholbereiche, Bedingungen, Vorschau, Prüfen. Das größte Frontend-Paket und das Hauptrisiko.
3. **D3 Firmenvorlagen und Vererbung:** Ebenen, Overlay, gesperrte Teile, Vorrang, Ausnahmen, die
   Firmen-Teile der Rechte `forms.*` (Veröffentlichen, Ausnahmen; Abschnitt 8.5), Seite „Vorlagen“ mit
   Verbindlich-Marke, Benachrichtigungen.
4. **D4 Gemeinsames Auslöser-Modul:** `doc_schedules/triggers/events`, Ziele (Anhang, Netzlaufwerk-Dienst, Mail,
   Druck), `report_deliveries`, Regelseiten für jede Art, Zeitfenster; Migration der Protokoll-Regeln.
5. **D5 Etiketten migrieren:** Objekt-Teilmenge, ZPL/DYMO/PDF über die vorhandenen Zeichner, Verwendungsvermerk,
   Etikettenvorlagen werden Dokumente, altes Recht `labels.design` abgelöst (Abbildung 8.5).
6. **D6 Folien migrieren:** Live-Objekte, Screen-Renderer, frei gestaltbare Folien, Wiedergabeliste als Playlist,
   Zeitplan/Trigger für Folien; `terminal.slides.edit` abgelöst (Abbildung 8.5); Aktion „Drucken“ prüft `forms.print`.
7. **D7 Schichtplan, Briefkopf, Mailtexte:** Sonderobjekt Planraster, Master Firmenkopf, Mail-Ausgabeart.
8. **D8 Weitere Arten:** Arbeitsschein, Ausgabe-/Übergabeschein (BM, Messmittel), Prüfprotokoll, Kanban-Karten,
   Inventur, Labor; danach Rückfall-Wege entfernen.
9. **D9 Ausfüllformulare (Handy/Terminal):** Eingabefelder im Modell, Antworten (`form_entries`), Foto und
   Unterschrift, Offline-Zwischenspeicher nach App-Muster, dasselbe Rechtemodell `forms.*`, kein neues Recht; eigener kurzer Zusatzentwurf.

Nutzbar nach D1–D4: Protokolle mit Vorlagen, Versionen, Firmenvorlage und Automatik. Etiketten und Folien bleiben
bis D5/D6 auf dem alten Weg. **Ehrlich:** D2, D5 und D6 sind die aufwendigsten; D6 wegen der Live-Objekte, D5 wegen
der vier Druckwege.

## 17. Tests und Abnahme

- **Modell:** JSON-Roundtrip aller Objekttypen, Abwärtslesen des Protokoll-`Template`, Vergleichstests alt/neu
  je migrierter Art (PDF-Bild, ZPL-Text, DYMO-XML, Folien-Ansicht), unveränderliche Revisionen (Datenbank-
  Auslöser), Fingerabdruck stabil, Revisionsvermerk im Bericht. **Gleichheitsnachweis (Entscheidung 17.12.2026):**
  fpdf ist nicht deterministisch (Schriftobjekte nach Map-Reihenfolge), deshalb gilt kein Byte-Vergleich, sondern der
  Strukturvergleich (Vorlage der Revision 1 == mitgelieferte Vorlage, `reflect.DeepEqual`) plus Seitenzahl und
  PDF-Länge innerhalb einer Toleranz; Referenz-PDFs und ein Vergleichswerkzeug entfallen.
- **Variablen:** Positivliste (unbekannte Funktion/Quelle abgelehnt), Format- und Bedingungstests, Ausgabe-
  verträglichkeit (Tabelle auf ZPL abgelehnt).
- **Rechte/Sicherheit:** je Art „zeigt nur, was die Person sehen darf“ (Abteilung, Anlage im Bau), Wächter wie
  `TestSightSQLEverywhere`; Vererbung: gesperrte Teile nicht überschreibbar (auch über die API), Ausnahme läuft ab,
  Basisänderung wirkt auf Ableitung; Vier-Augen; Selbstfreigabe mit Vermerk; Löschen nur Bereichsadministrator.
- **Auslöser:** Zustandsautomat der Zustellung, nie Wiederholung bei `sending/unclear`, genau einmal je Ziel
  (zwei parallele Läufe), Spiegel und Wartung, Pfadbereinigung, Folienfenster.
- **Migration:** je Art einmal und zweimal ausführbar (`TestMigrationsFrozen`, Checksummen), Rückfallschalter.
- **Browser** (Testverbund, Prüfkonto): Designer in beiden Rahmen, Fiori/Fluent, hell/dunkel, 390–1366 px, 130–160 %;
  Vorlage kopieren, Variable und Tabelle einfügen, Vorschau, prüfen, freigeben, Firmenvorlage veröffentlichen,
  Abteilungsableitung zeigt Schloss; Bericht erzeugen und am Dokumente-Baum sehen; Konsole fehlerfrei.
- **Abnahme am echten System** (Anwender): Zebra und DYMO, Netzlaufwerk, Mail, Infobildschirm im Betrieb,
  Schichtplan-PDF.

## 18. Risiken

- **Umfang und Dauer:** größtes Paket des PDH; Gegenmittel: neun Pakete, jede Art erst nach Gleichheitsnachweis,
  Rückfallweg.
- **Designer-Editor** (D2): ohne Vorbild im Code; Gegenmittel: zuerst Eigenschaftenliste (D1), Editor
  inkrementell (zuerst Text/Feld/Tabelle/Bild), Tastatur und Touch früh testen.
- **Live-Objekte und Planraster** sind nicht statisch; sie bleiben bewusst Parameterobjekte mit festem Code.
- **ZPL/DYMO-Grenzen:** nicht jedes Objekt ist druckbar; Gegenmittel: Verträglichkeitsprüfung beim Gestalten.
- **Vererbung** ist schwer nachvollziehbar; Gegenmittel: Overlay statt Kopie, gesperrte Teile sichtbar, „Basis
  geändert“-Hinweis, Revisionsvergleich.
- **Rechteausweitung** über Quellen: nur Positivliste, Sicht der erzeugenden Person, Wächter je Art.
- **Datenschutz:** Zeitprotokolle und Ausgabescheine sind personenbezogen (Betriebsrat-Hinweis bleibt).
- **Spiegel/Verbund:** Dokumente und Berichte sind Daten (replizieren); Netzlaufwerk, Druck, Zeitpläne nur am
  aktiven Server.
- **Doppelpflege** während der Migration: Rückfall nur eine Nebenversion, dann entfernen.
- **Leistung** der Folien am Terminal (Raspberry Pi): Vorlagen vorberechnen, Revision als Cache-Schlüssel.

## 19. Entschieden (Umfang)

Siehe Abschnitt 2 (Umfang alle Ausgaben, Automatik für jede Art, ein Designer im PowerPoint-Stil mit Standard-
und freien Formaten, Vorschau und Freigabe, verbindliche Firmenvorgabe, ISO-Kopf mit Hinterlegung bei Etiketten).
Die früheren Fragen 1 bis 3 sind damit beantwortet, Frage 4 („ein Designer statt zwei“) ebenfalls.

## 20. Entschieden (Anwender, 17.12.2026: „Passt, alle Empfehlungen übernehmen“)

Offene Fragen gibt es nicht mehr. Gewählt ist jeweils die Empfehlung:

1. **Reihenfolge:** Protokolle (D1–D4) → Etiketten (D5) → Folien (D6) → Schichtplan/Briefkopf/Mail (D7) → weitere Arten (D8) → Ausfüllformulare (D9).
2. **Alte Vorlagen:** bei der Umstellung der Art automatisch als freigegebene Revision 1 „Übernommen“ (Freigeber „System“); alter Weg eine Nebenversion lang als Rückfall.
3. **Vorrang:** eigene Kopie → Abteilung → Firma → mitgeliefert; eine verbindliche Firmenvorlage geht vor; abgeleitete Vorlagen ändern nur freie Bereiche; Ausnahmen nur durch das Management, befristet, mit Grund.
4. **ISO-Kopf:** Orientierung an ISO 9001 Abschnitt 7.5, Felder wie Abschnitt 6, keine Zertifizierungsaussage.
5. **Nummernkreis:** Formblatt-Nummer `FB-0001` global fortlaufend, Revision ganzzahlig je Dokument; Berichtsnummern unverändert; Muster einstellbar.
6. **Freigabepflicht:** Pflicht (Vier-Augen) für Firmenvorlagen, Protokolle, Scheine; optional für Etiketten und Folien.
7. **Rechte:** ein Modell `forms.*` nach Abschnitt 8.5 mit Abteilungsebene; Migration nach der Abbildungstabelle; alte Rechte nach Umstellung je Art bereinigt.
8. **Aufbewahrung:** freigegebene Revisionen und Berichte nie automatisch löschen, Frist 10 Jahre nur als Warnliste, Löschen danach nur `forms.admin` mit Nachfrage.
9. **Netzlaufwerk-Muster:** `{Art}/{Jahr}/{Anlage}/{Nummer}.pdf`, je Regel einstellbar.
10. **Handy:** Designer nur Vorschau, Prüfen, Freigeben; Gestalten ab 1024 px.
11. **Unterschrift am Bildschirm** (D9): ja, als Bild am Bericht, nicht Teil der Freigabe.
12. **Etiketten-Revision:** immer im Verwendungsvermerk; Klartext/QR nur mit Haken je Vorlage (Vorgabe aus).
13. **Folien:** Live-Objekte bleiben Parameterobjekte mit festem Code; frei gestaltet werden Text, Bild, Formen, Kopf/Fuß; Überblenden später.
14. **Druckwarteschlange per Auslöser:** nur mit fester Druckerzuordnung, höchstens 200 je Lauf, Bestätigung bei der ersten Aktivierung.
15. **Altseiten:** nach der Umstellung einer Art verschwinden ihre alten Seiten und Rechte nach einer Nebenversion.
16. **M365-Signaturen:** bleiben außerhalb; nur Mailtext und Firmenkopf-Block werden Vorlagen.
17. **`forms.release`:** fünftes Recht „Formular freigeben“ wird angelegt (Abteilungsebene); benannte verantwortliche Personen dürfen auch ohne das Recht freigeben.
18. **„Drucken“:** Browser-Druckansicht und Strg+P auf PDH-Druckseiten, Netzwerkdrucker, jeder Etikettendruck und Regeln mit Aktion „Drucken“ zählen; PDF ansehen/herunterladen, Ablage, Laufwerk und Mail nicht.
19. **`forms.print` zum Start:** alle, die `forms.view` bekommen, bekommen auch `forms.print`; der Betrieb nimmt es danach je Rolle zurück.
20. **Verwenden mit `forms.view`:** Leser dürfen Berichte aus ihren sichtbaren Daten als Entwurf erzeugen und Ausfüllformulare ausfüllen; Freigeben und Senden nach außen bleiben getrennt.