# Alles im neuen Designer – Entwurf

Stand 27.12.2026, gegen 0.82.459. Status: **bestätigt 27.12.2026** (Richtung über die Standardvorlage).

## Ziel

Alles, was heute nur der alte Editor kann, geht im neuen Designer. Danach wird kein alter Editor mehr gebraucht
und sie werden entfernt. Jede Vorlagenart hat mindestens eine Vorlage im Hochformat und eine im Querformat,
bearbeitbar im neuen Designer.

Anlass (Anwender): „Die zentralen Kopf- und Fußzeilen kann ich nicht bearbeiten“, „alles, was mit dem alten zum
Bearbeiten ging, umziehen“, „es soll kein alter Designer mehr benötigt werden“.

**Nicht Ziel:** neue Gestaltungsfunktionen, die auch der alte Editor nicht hat; Umbau der Seite `/documents`
(sie bleibt Verwaltung und Verlauf); die Einstellungen der Daten- und Textfolien unter `/terminal-slides` (kein
Editor für die Gestaltung).

**Wäre ein Misserfolg:** ein bestehendes Dokument druckt nach dem Umzug anders; eine Sperre der Firmenvorlage
geht verloren; jemand, der heute gestalten darf, darf es danach nicht mehr.

## Wege

1. **Lücken im neuen Designer in fünf Paketen schließen, zuletzt abschalten (gewählt).** Jedes Paket ist für sich
   nutzbar; die alten Editoren bleiben bis zum Schluss als Rückweg.
2. Erst Querformat und Vorlagen. Vorlagen wären früher da, aber Querformat ist das größte Stück und die alten
   Editoren blieben länger.
3. Gleich abschalten und Ableitungen, Sperren und mehrere Seitengestaltungen aufgeben. Verworfen: Der Anwender
   will alles umgezogen haben.

## Ausgangsstand

- Alte Editoren: Etiketten (`/labels/designer/{id}?alt=1`), Tabellen (`/documents/…/edit?alt=1`: Protokolle,
  Scheine, Ausfüllformular), Spezial (Schichtplan, Mails). Am Spezial-Editor fehlt im neuen Designer nichts.
- Beide Wege speichern dieselbe Definition (`document.Definition`). Ein Umzug der Daten ist nicht nötig.
- Aus dem Code gelesen, nicht am laufenden System nachgestellt. Jedes Paket stellt seine Funde zuerst mit einem
  Test nach.

## Pakete

Jedes Paket: eigene Version, Handbuch und Änderungsprotokoll, nur neuer Rahmen, Fiori und Fluent, hell und dunkel.
Der klassische Rahmen bleibt unverändert.

### Paket 1 – Fehler und kleine Lücken

Fehler:
- „Neues Dokument“ für Protokolle und Scheine legt eine Vorlage ohne Seitengestaltung an, die sich nirgends
  bearbeiten lässt. Künftig startet sie mit der mitgelieferten Gestaltung. Schon so angelegte leere Entwürfe werden
  beim Öffnen damit ergänzt.
- Eigene Folien haben im Arbeitsplatz kein „Bearbeiten“.
- „Alter Editor“ steht im Baum, auch wenn die alten Editoren ausgeblendet sind.

Kleine Lücken:
- Ausfüllformular: Dokumentenkopf wählen; „Bedingung“ und „Ausblenden, wenn leer“ bei Texten und Tabellen; die
  Objektarten, die die Werkzeugleiste nicht anbietet (Kennzahl, Bild, Fotoreihe, Historie, Dokumentenkopf,
  Wiederholbereich, Seitenzahl/Datum).
- Protokolle und Scheine: Seitenzahl und Datum auch im Inhalt.
- Eine Seite samt Inhalt kopieren.
- Etiketten: A4-Bogen in den drei Größen wählbar; Pfeiltasten in 0,1-mm-Schritten; Anlegen, Kopieren, Umbenennen,
  Löschen und Standard aus dem Arbeitsplatz erreichbar.

### Paket 2 – Anlegen, Prüfen, Freigeben im Designer

- Im Designer: neues Dokument anlegen, zur Prüfung geben, mit Grund zurückgeben, freigeben, Entwurf löschen –
  im Menüband, mit denselben Rechten und Regeln wie auf `/documents`.
- Das vorhandene Widget „Vorlagen in Arbeit“ führt in den Designer.

### Paket 3 – Sperren, Ableitungen, mehrere Seitengestaltungen

- Firmenvorlage: Teile (Format, Ausgaben, Dokumentenkopf, Seitengestaltungen, Seiten) und einzelne Objekte sperren.
- Ableitungen bearbeiten: Gesperrtes ist sichtbar, ausgegraut und nicht veränderbar; Abgleich mit neuem Stand der
  Basis wie heute. „Ableiten“ aus dem Designer. Ausnahmen beantragen und genehmigen bleibt auf `/documents`, der
  Designer verlinkt dorthin.
- Seitengestaltungen: je Seite wählen, kopieren, entfernen, „Firmenkopf übernehmen“; Kopf und Fuß jeder
  Gestaltung auf der Fläche bearbeiten.
- Danach öffnet der Designer jede bestehende Vorlage; es gibt keinen Fall „nicht darstellbar“ mehr.

### Paket 4 – Hoch- und Querformat, mitgelieferte Vorlagen

- Wartungs- und Zeitprotokoll, Ausgabe-, Arbeits- und Prüfschein, Ausfüllformular: zusätzlich A4 quer.
  Schichtplan: zusätzlich A4 hoch.
- Format im Designer wählbar. Breiten im Druck richten sich nach dem Format (heute fest 210 mm), quer mit dem
  Firmenkopf im Querformat.
- Schichtplan hoch: dieselbe Wochentabelle mit schmaleren Spalten; im Druckfenster zusätzlich „A4 hoch“ neben
  „Wie im Dokument“, A4 und A3.
- Je Art eine Vorlage hoch und eine quer. Angelegt wird nur, was fehlt; vorhandene Vorlagen und Standards bleiben
  unverändert. Die neuen sind freigegeben, aber **nicht** Standard.
- So wird die Richtung gewählt: Ausfüllformular – man füllt das gewünschte Formular aus; Schichtplan – im
  Druckfenster oder am Firmendokument; Protokolle und Scheine – die gewünschte Vorlage als Standard setzen (in
  Abteilungen nach den heutigen Regeln für verbindliche Firmenvorlagen). Keine Formatwahl beim Drucken dieser Arten.
- Format einer bestehenden Vorlage umstellen: Lage und Breite der Objekte werden auf die neue Seitenbreite
  umgerechnet, Höhen bleiben; es geht kein Objekt verloren.
- Ausnahmen: Mails (kein Seitenformat), Folien nur quer (keine Bildschirme hochkant).
- Etiketten: je Art eine Vorlage hoch und eine quer. Hochkant ist die gängige Größe mit vertauschten Seiten als
  eigene Größe (die Seite ist wirklich hochkant, nichts wird gedreht gedruckt); ob der Rollendrucker sie annimmt,
  hängt am eingelegten Band.

### Paket 5 – Alte Editoren abschalten

- Alle Verweise führen in den neuen Designer (auch „Bearbeiten“ auf `/documents` und der Link aus dem KI-Zugang).
- Die Rechte bleiben, wie sie sind (altes Gestaltungsrecht **und** `design.edit`; Freigeben wie auf `/documents`).
  Migration 438 hat die alten Rechte schon auf `design.edit` abgebildet. Vor dem Entfernen wird dem Anwender
  gezeigt, wer ein altes Recht ohne `design.edit` hat und damit das Gestalten verlöre; er entscheidet.
- Gemeinsam genutzter Code aus den alten Dateien wird herausgelöst; alte Seiten, Routen und Rückfall-Schalter
  werden entfernt. `label_templates` erst eine Version später.
- **Entfernt wird erst nach dem OK des Anwenders** mit Prüfliste und Browserprüfung (wie am 25.12.2026
  festgelegt).

## Vorgaben für den Bau

- Gespeicherte Revisionen bleiben unverändert; bestehende Dokumente drucken Seite für Seite wie bisher
  (Vergleichstest über die mitgelieferten und die Testvorlagen).
- Keine Migration ändern; Rechte nach AGENTS.md („Rechte mitpflegen“).
- Klassischer Rahmen: Zeichenfläche und Eigenschaften (auch Sperren und Seitengestaltungen) gehen dort wie
  bisher; neue Befehle des Ablaufs stehen nur im Menüband, klassisch bleibt dafür `/documents`.
- Aufbau der Oberfläche (wo ein Knopf oder Feld sitzt) entscheidet der Bauende nach den Mustern des Designers.
