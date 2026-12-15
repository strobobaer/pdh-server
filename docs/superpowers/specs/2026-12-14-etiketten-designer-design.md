# Entwurf: Zentraler Etiketten-Designer (14.12.2026)

Vom Anwender am 14.12.2026 bestätigt („Das passt“). Nachtrag vom selben Tag: Kanban-Karten werden auch im
Designer gestaltet und auf A4 **und Zebra** gedruckt. Zweiter Nachtrag: Kanban auch auf DYMO, Zebra und DYMO
direkt oder über den Browser, Inhalte je Vorlage mit Haken wählbar, dazu die Zugehörigkeit zur Infrastruktur.

## Zweck

Jedes Etikett soll an **einer Stelle** gestaltet, kopiert und verwaltet werden. Heute lässt sich nur das
Lagerplatz-Etikett gestalten, genau ein Layout je Etikettengröße, ohne Namen und ohne Kopieren.

## Ziele

- Eine Seite „Etiketten-Designer“, erreichbar über das Menüband bei Lager, Anlagen, IT und Verwaltung.
- Liste aller Vorlagen, geordnet nach Art: Lagerplatz (Ersatzteil), Anlage, IT, Kanban-Karte.
- Vorlage anlegen, kopieren, umbenennen, löschen. Jede hat Name und Größe.
- Je Art eine Standardvorlage; beim Drucken lässt sich eine andere wählen.
- Je Art die passenden Felder (z. B. Lagerpfad beim Lager, Anlagenpfad bei der Anlage).
- Eigene Größen in Millimetern zusätzlich zu den festen Formaten.
- Ohne Änderung sieht jedes Etikett aus wie heute; gespeicherte Lagerplatz-Layouts werden zu Vorlagen.

## Nicht-Ziele

- Berichte, KVP-Druck, Inventur-Unterlagen und andere Formulare: eigener **Formular-Designer mit automatischen
  Berichten** als nächster Schritt danach (Wunsch des Anwenders, noch kein Entwurf). Hier keine
  Verallgemeinerung „auf Vorrat“ dafür.
- Keine Änderung daran, wer drucken darf, und keine neuen Druckerarten.
- Keine eigenen A4-Bogenmaße (Ränder, Spalten); eigene Größen gelten für Einzeletiketten.

## Ansätze

| Ansatz | Bewertung |
|---|---|
| **A: Vorlagen-Tabelle, Feldmodell des heutigen Designers weiterverwenden** | Gewählt. Bei Lagerplatz-Etiketten mit gespeichertem Layout zeichnen alle vier Druckwege schon dieses Modell; für Anlage, IT und Kanban kommt das neu. |
| B: allgemeiner Formular-/Berichtsdesigner für alles | Verworfen für jetzt: viel größer, eigener nächster Schritt. |
| C: Vorlagen aus Herstellerprogrammen (DYMO, ZebraDesigner) übernehmen | Verworfen: je Druckerart eigenes Format, Felder nicht gemeinsam. |

## Aufbau

### Vorlage

Art, Name (je Art eindeutig), Größe (festes Format oder Breite × Höhe in mm, 20–210 × 10–297), Elemente im
heutigen Format (`labelElement`: Position, Größe, Schrift, Ausrichtung, Zeilen, Präfix, Freitext, sichtbar),
Kennzeichen „Standard“ (höchstens eine je Art), wer und wann zuletzt geändert.

**Mitgeliefert** heißt: der heutige feste Code druckt wie bisher (kein Layout). Diese Vorlagen stehen je Art
einmal in der Liste (die Größe wird beim Drucken gewählt), sind nicht änderbar und nicht löschbar. Eine Kopie
davon ist eine Nachbildung im Designer und kann in Einzelheiten abweichen; das steht beim Kopieren dabei.

Vorgabe beim Drucken in zwei Stufen: Vorgabe je Art **und Größe** (aus übernommenen Layouts), darüber die
Standardvorlage der Art. Ist eine Standardvorlage gesetzt, öffnet die Druckansicht mit ihr; eine ausdrücklich
gewählte Größe bleibt möglich.

Kopieren geht innerhalb einer Art; bei anderer Größe werden die Elemente maßstäblich umgerechnet, die Schrift
mit dem kleineren Faktor (4–40 pt). Unbekannte oder gelöschte Vorlagen fallen auf die Vorgabe zurück.

### Felder je Art

Jedes Feld der Art hat in der Vorlage einen **Haken** (anzeigen oder nicht); Freitext kommt dazu.

**Anlage (Zugehörigkeit)** gibt es neu bei Lagerplatz und Kanban-Karte: die im Teilestamm eingetragene Anlage
mit ganzem Pfad, „-“ getrennt. Ohne Eintrag bleibt das Feld leer. Lange Pfade werden wie der Lagerpfad
kleiner gesetzt. Mitgelieferte Vorlagen bleiben ohne dieses Feld.

- **Lagerplatz:** wie heute (`labelFields`).
- **Anlage:** QR-Code, Logo, Name, Anlagenpfad („-“ getrennt), Serien-Nr., Hinweistext, Freitext.
- **IT:** QR-Code, Logo, Bezeichnung, Typ/Hersteller/Modell, Anlagenpfad bzw. Standort, Inventar-/Serien-Nr.,
  IP-Adresse, Hinweistext, Freitext.
- **Kanban-Karte:** QR-Code, Logo, Kartennummer „n/N“, Bezeichnung, Teilenummer, Menge je Behälter,
  Lagerpfad, Lieferant, Rahmenvertrag, Lieferzeit, Hinweis des Regelkreises, Text „Behälter leer? …“,
  Freitext. Jedes Feld mit seiner Beschriftung wie heute, keine Tabellen oder Rahmenelemente.

Anlage und IT zeigen auch Typ/Modell und die Beschriftungen („Serien-Nr.“, „Host“, „Störung?“) wie heute.
Der Pfad mit „-“ gilt nur in eigenen Vorlagen; die mitgelieferten bleiben unverändert. Ein Druckauftrag mit
Anlagen und IT zugleich bekommt je vorkommender Art eine eigene Vorlagenwahl.

### Seiten

- Designer-Start: Liste je Art mit Größe, Standard-Kennzeichen und den Aktionen (Neu, Kopieren, Umbenennen,
  Als Standard, Löschen).
- Bearbeiten: der heutige Designer, um Name, Art und Größe ergänzt; Vorschau mit Beispielwerten der Art.
- Druckansichten (Lager, Anlage, IT, Kanban): Auswahl „Vorlage“ statt nur Größe; Link „Vorlage bearbeiten“
  für alle mit dem Recht.
- Die alte Adresse `/inventory/labels/designer` leitet weiter.

### Druckwege

Eigene Vorlagen für Lagerplatz, Anlage und IT zeichnen Browser, PDF (Netzwerkdrucker), Zebra (ZPL) und DYMO;
bei anderem Druckermaß wie heute maßstäblich. A4-Startfeld folgt der Größe der Vorlage. „Kategorie ausblenden“
gibt es nur bei mitgelieferten Vorlagen. Wie heute gibt es das
Logo nur im Browser-Druck. Ein langer Lagerpfad wird kleiner gesetzt (bis 3,5 pt) und erst dann gekürzt (0.82.173).

**Kanban-Karten** drucken auf drei Wegen:

- **A4** aus dem Browser wie heute; es kommen so viele Karten auf das Blatt, wie bei der Größe der Vorlage
  passen.
- **Zebra** direkt vom Server oder über den Browser, eine Karte je Etikett. Ohne Logo beim Direktdruck.
- **DYMO** direkt (über DYMO Connect am PC) oder über den Browser, eine Karte je Etikett. Ohne Logo beim
  Direktdruck.

Drucker und Anzahl werden wie bei den anderen Etiketten gewählt (Direktdruck: Recht `printers.use`); das gilt
auch für die mitgelieferte Karte. Ist das Etikett des Druckers kleiner als die Karte, wird maßstäblich
verkleinert und die Druckansicht warnt vorher. Das direkte Senden an Netzwerkdrucker gibt es für
Kanban-Karten nicht (Festlegung des Bauenden, vom Anwender änderbar).

### Rechte

- Neu `labels.design` (Vorlagen ansehen, anlegen, ändern, Standard setzen). Es bekommt, wer heute gestalten
  darf (`inventory.edit` oder `printers.manage`). Vorlagen gelten für das ganze Unternehmen, das Recht wirkt
  daher nur „überall“. Wer heute nur in einer Abteilung gestalten kann, weil `canLabelDesign` das zulässt,
  bekommt das Recht ebenfalls, damit niemand ausgesperrt wird.
- Löschen: Bereichsadministrator der Art (`inventory.admin` für Lagerplatz und Kanban, `infrastructure.admin`
  für Anlage, `it.admin` für IT), wie für Vorlagen allgemein festgelegt.
- Drucken: unverändert.

### Übernahme des Bestands

Jedes gespeicherte Layout (`app_settings` `label_layout:<Größe>`) wird eine Lagerplatz-Vorlage „Eigene
<Größe>“. Damit sich der Druck nicht ändert, gilt sie beim Drucken in dieser Größe weiter als Vorgabe
(Standard je Art **und Größe**, solange keine Standardvorlage für die ganze Art gesetzt ist).

### Regeln

Beide Rahmen, Fiori/Fluent hell und dunkel, Handbuchkapitel, Änderungsprotokoll, Übersetzungen, Migration
oberhalb der für die Inventur reservierten Nummern (ab 284, beim Merge prüfen).

## Dem Bauenden überlassen

Tabellenaufbau, Aufteilung der Dateien, Gestaltung der Liste im Rahmen der Seitenvorlagen.

## Reihenfolge

Eigenes Paket, unabhängig von der Inventur; danach der Formular-Designer mit automatischen Berichten.
