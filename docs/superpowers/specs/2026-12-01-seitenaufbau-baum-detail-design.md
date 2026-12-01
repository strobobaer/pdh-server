# Seitenaufbau „Baum und Detail“ für alle Seiten – Entwurf

Stand 01.12.2026. Ersetzt den nicht gemergten Entwurf
`2026-11-26-vorgaenge-liste-detail-design.md` (Branch `feature/vorgaenge-liste`)
und ergänzt Abschnitt 13.3 von `2026-11-25-einheitliche-oberflaeche-design.md`.

Anlass: Rückmeldung des Anwenders nach Paket 1 und 2 von „Vorlagen und Buchung“
(0.82.95, 0.82.96):

> „die listen sind noch nicht im raster modus um die darstellung selbst zu
> gestalten wie vereinbart, die vorgänge sollen immer in der linken leiste
> sortiert werden also nach infrastruktur den baum geöffnet und darunter hängt
> der vorgang. ist der infrastrukturbaum zu gross wird er auf anlagen bzw
> unteranlage gekürzt. in der mitte bleibt der detailsbereich der je nach
> rechten bearbeitet werden kann, in der symbolleiste soll dann unter tickets,
> störung wartung, planung, usw. je die funktionen ausführbar gelegt sein, je
> nach recht ausgegraut oder normal. die symbolleiste soll auch die reiter
> beinhalten bzw. diese als dropdown unter dem vorgang auswählbar sein. es soll
> standardmässig immer die liste geöffnet werden, das dashboard, das board, die
> regeln & einstellungen werden aus der leiste gewählt. – so durch alle vorgänge
> es benötigt auch die überschrift nicht mehr im listenfeld sondern es reicht im
> rahmen wo es eh schon steht. es fehlt auch die globale suchleiste im menüband“
>
> „so sollen alle seiten aufgebaut sein nicht nur vorgänge, nur eben bezogen auf
> das was die seite anzeigen soll, im lager steht eben links nicht die
> infrastruktur sondern der lagerortbaum, unter core die ganzen
> einstellmöglichkeiten, die ganzen kacheln sollen weg, aus wie das artefakt
> 0.90.0 zeigt“

Klickbare Vorschau: Artefakt „PDH – Seitenaufbau Baum und Detail“. Mit
**Vorschlag** markierte Punkte hat Claude festgelegt; sie stehen in Abschnitt 10
zur Bestätigung.

Der Rahmen bleibt wie am 26.11.2026 gebaut (Kopfzeile nur Logo, Titel, Uhr;
Benutzermenü links unten; Bereichsleiste; Menüband Start | Bänder des Bereichs |
Ansicht | Einstellungen | Hilfe; Statusleiste). Der klassische Rahmen
(`base.gohtml`) bleibt unverändert.

## 1. Bestand (Erhebung 01.12.2026)

- Vorgangsseiten (`/faults`, `/tickets`, `/tasks`, `/maintenance`, `/setup`)
  öffnen mit dem **Dashboard** (`workRoute`, `work_board.go:281`); Liste, Board
  und Regeln sind Inhalts-Reiter (`wa-nav`).
- Die Liste ist eine Tabelle; der Anlagenbaum links ist nur ein **Filter mit
  Zahlen** (`infraTreeRows`), die Vorgänge hängen nicht im Baum. Unter 1100 px
  fehlt der Baum. Rechts gibt es ab 1400 px eine Vorschau (`work_peek.go`), die
  nur einen Ausschnitt zeigt – bearbeitet wird auf der Detailseite.
- Jede Seite hat zusätzlich eine eigene `<h1>` im Inhalt (doppelt zum Titel im
  Rahmen); 123 Vorlagen haben eine `<h1>`.
- Das Band der Vorgangsseiten im Menüband ist **leer** (`pageActions` hat keine
  Fälle dafür); alle Knöpfe stehen im Inhalt. Ohne Recht werden Knöpfe
  **versteckt**; `ribbonItem.Disabled` gibt es, wird aber nur für zwei Knöpfe
  genutzt.
- Ein Suchfeld im Menüband gibt es nicht (nur der Knopf „Suchen“ → Strg+K).
- Das Raster (12 Spalten, Ziehen, Größe, Tastatur) gibt es nur auf der
  Startseite (`widget_grid.go`, eine Zusammenstellung je Benutzer).
- Core-Einstellungen bestehen aus Karten mit Knopf-Kacheln
  (`core_settings.gohtml`).
- Anlagentypen: `building`, `line`, `plant`, `device`, `drying_chamber`.

## 2. Ziel

Jede Seite ist gleich aufgebaut, nur der Inhalt passt zur Seite:

| Teil | Inhalt |
|---|---|
| **Baum links** | Der Baum, nach dem die Seite ordnet, mit den Einträgen als Blättern (Vorgänge unter ihrer Anlage, Ersatzteile unter ihrem Lagerort, Einstellungen unter ihrer Gruppe). Darüber Filter (Ansicht-Auswahl mit Anzahl) und „In der Liste suchen“. **Keine Überschrift.** |
| **Mitte** | Das Detail des gewählten Eintrags, bearbeitbar je nach Recht. Ist ein Baumknoten gewählt: die Liste dieses Knotens (Tabelle, Spalten wählbar) oder – im Rastermodus – frei angeordnete Bausteine. |
| **Menüband** | Alle Funktionen der Seite als Tasten; ohne Recht **ausgegraut** mit Grund im Tooltip; die Reiter des gewählten Eintrags als Gruppe; die Ansichten (Liste, Dashboard, Board, Regeln & Einstellungen); rechts das **globale Suchfeld**. |

Standard beim Öffnen ist immer die **Liste** (Baum + Detail). Dashboard, Board
und Regeln & Einstellungen wählt man im Menüband unter *Ansichten*.

## 3. Der Baum

### 3.1 Quelle je Seite

| Seite(n) | Baum | Blätter |
|---|---|---|
| Störungen, Tickets, Aufgaben, Wartung, Rüstzeiten, Stillstände | Infrastruktur | Vorgänge der Art |
| KVP, Projekte | Infrastruktur (Vorschlag; ohne Anlage: Gruppe „ohne Anlage“) | Vorschläge, Projekte |
| Ersatzteile, Lager, Lagerbewegungen | Lagerortbaum | Ersatzteile mit Bestand am Ort |
| Infrastruktur, Schnellübersicht, Messstellen | Infrastruktur | Anlagen selbst (Detail = Anlage) |
| IT-Assets | Netzplan/Standort (Vorschlag) | Geräte |
| Benutzer, Abteilungen, Organigramm | Abteilungsbaum | Personen |
| Dokumente, Vorlagen, Schulungen | Ordner bzw. Kategorien | Dokumente |
| Import, Export, Abgleich | Verbindungen | Profile/Zuordnungen |
| Core- und Server-Einstellungen, Verwaltung | Einstellgruppen (z. B. Allgemein › Firma; Anmeldung › Kennwortregeln; Mail › Versand; Sicherung; Updates; Netzwerk; Copilot) | Einstellseiten; Mitte = Formular. **Keine Kacheln mehr.** |
| Zeitbuchungen, Kalender, Planer | Personen/Teams (Vorschlag) | Buchungen bzw. Termine |

### 3.2 Kürzen

- Gezeigt werden nur Knoten mit sichtbaren Einträgen und ihre Vorfahren (wie
  heute `infraTreeRows`). Knoten ohne sichtbare Einträge fallen weg.
- **Vollständig** ist die Vorgabe (Entscheidung B). **Gekürzt** nur auf Wunsch
  im Menüband *Ansicht › Baum: Anlagen | Vollständig*, je Benutzer gemerkt: Ebenen oberhalb der Anlage (Gebäude, Linie) entfallen; oberste
  Ebene sind die Anlagen (`plant`), Unteranlagen (`plant` unter `plant`)
  eingerückt; ein Vorgang an einem Gerät (`device`) hängt an seiner Anlage. Der
  volle Pfad steht grau als zweite Zeile am Knoten und im Tooltip.
- Ketten mit nur einem Kind werden zusammengezogen („Halle 1 › Linie 2“).
- Reihenfolge wie die Seite Infrastruktur (`sortInfraNodes`); in einem Knoten
  Vorgänge nach Priorität, Fälligkeit, Anlagedatum.

### 3.3 Bedienung

- Klick auf einen Knoten: aufklappen, die Mitte zeigt die Liste des Knotens.
  Klick auf ein Blatt: die Mitte zeigt das Detail.
- Tastatur wie im Explorer: hoch/runter, rechts aufklappen, links zuklappen,
  Enter öffnet; `role="tree"`/`treeitem`, `aria-expanded`.
- Breite per Griff ziehbar (240–480 px), je Benutzer gemerkt.
- Zustand (offene Knoten, Scrollstelle, Filter) bleibt beim Wechsel des
  Eintrags erhalten (im Browser je Seite gemerkt).
- Filter über dem Baum: die heutigen Chips als Auswahl mit Anzahl (Alle offenen,
  Meine, Ohne Zuweisung, je Status, Überfällig, Archiv).

### 3.4 Rechte

Der Baum zeigt nur Einträge, die die Person sehen darf (Abteilungsfilter in der
Abfrage wie heute); Zahlen an Knoten zählen nur diese. Fremde Anlagenpfade
erscheinen nur, wenn die Person dort mindestens einen Eintrag sehen darf.

## 4. Die Mitte

- **Detail eingebettet:** Die Mitte zeigt die **echte Detailseite** ohne eigene
  Seitenüberschrift (Nummer, Titel, Pillen und Eckdaten als Detailkopf). Weg
  (Vorschlag): Ein Klick auf ein Blatt lädt die Seite neu (`/faults/<id>`), der
  Server rendert Baum + Detail; der Baum-Zustand kommt aus dem Browser. So
  laufen alle Skripte der Detailseiten unverändert, und jede Adresse bleibt
  verlinkbar. Später lässt sich auf Nachladen ohne Neuladen umstellen, ohne den
  Aufbau zu ändern.
- **Reiter des Eintrags:** als Gruppe *Vorgang* im Menüband und zusätzlich als
  Auswahl „Reiter: Übersicht ▾“ direkt unter dem Detailkopf. Die
  Inhalts-Reiterleiste (`rec-tabs`) entfällt im neuen Rahmen.
- **Bearbeiten nach Recht:** Ohne Recht sind die Felder schreibgeschützt mit dem
  Hinweis, welches Recht fehlt; mit Recht wie heute.
- **Knoten gewählt:** Liste der Einträge des Knotens samt Unterknoten als
  Tabelle (Spalten wählbar wie bei Lagerbewegungen, Summe, Export).
- **Handy (≤ 700 px):** Baum als ganze Seite, Antippen öffnet das Detail als
  eigene Seite mit „‹ Zurück“. Tablet: Baum einklappbar.
- Die doppelte `<h1>` im Inhalt entfällt im neuen Rahmen (der Titel steht im
  Rahmen); im klassischen Rahmen bleibt sie.

## 5. Rastermodus

Vorgabe 29.11.2026: „Vorlagen und tauschbare Widgets, positionierbar in eine Art
Rastersystem“. Umsetzung für Seiten mit Baum (Vorschlag):

- *Ansicht › Darstellung anpassen* schaltet die Mitte (bei gewähltem Knoten)
  in den Rastermodus: 12 Spalten, Bausteine wie auf der Startseite
  (`widget_grid.go`) – Liste des Knotens, Kennzahlen (offen, überfällig,
  Stillstand heute), Verlauf, Zuletzt gebucht, Kalender, Dokumente.
- Verschieben und Tauschen per Griff oder Pfeiltasten, Breite 3/4/6/12, Höhe
  1–6; *Speichern für mich*, *Als Vorgabe für alle* (Recht
  `system.ui_defaults`, sonst ausgegraut), *Zurücksetzen*.
- Gespeichert **je Seite** (neu: Schlüssel je Seite statt der einen Spalte
  `users.dashboard_widgets`), Rückfall Rolle → Firma → PDH wie heute.
- Baum und Detail selbst bleiben feste Bereiche; einstellbar sind ihre Breite
  und ob der Baum eingeklappt ist.

## 6. Menüband

### 6.1 Gruppen im Band einer Seite

| Gruppe | Inhalt (Beispiel Störungen) |
|---|---|
| Neu | Störung melden (öffnet den Neu-anlegen-Assistenten mit der Art) |
| Bearbeiten | Fertigstellen (`pdhComplete`), Zuweisen, Status, Zeit starten, Material buchen, Drucken, Löschen (nur Bereichsadministrator) |
| Vorgang | Reiter des gewählten Eintrags: Übersicht, Maßnahmen & Ersatzteile, Kommentare, Zeit, Dokumente, Verknüpfungen, Historie |
| Ansichten | Liste (Standard), Dashboard, Board, Regeln & Einstellungen |
| Liste | Exportieren, Drucken, Spalten |

Lager: Neu (Ersatzteil), Buchen (Material buchen, Umbuchen, Inventur, Etikett),
Ersatzteil (Reiter Übersicht, Bestand, Bewegungen, Lieferanten, Dokumente),
Ansichten (Liste, Lagerbewegungen, Bestellliste).
Core-Einstellungen: Speichern, Verwerfen, Rückgängig, Exportieren.

### 6.2 Ausgegraut statt versteckt

- Jede Taste, die es auf der Seite grundsätzlich gibt, ist sichtbar. Fehlt das
  Recht (am Datensatz mit `hasPermRec`) oder ist nichts gewählt, ist sie
  ausgegraut (`disabled` bzw. `aria-disabled` bei Verweisen) mit Tooltip:
  „Dafür fehlt das Recht ‚Störungen bearbeiten‘ in Abteilung Presswerk.“ bzw.
  „Erst einen Vorgang wählen.“
- **Ausnahme (Vorschlag):** Bereiche und Seiten, die jemand gar nicht sehen
  darf, bleiben unsichtbar (Bereichsleiste, Bänder fremder Seiten) – sonst
  wäre das Menü voll mit Dingen, die die Person nie nutzen kann.
- Der Server prüft wie bisher bei jedem Aufruf; Ausgrauen ist nur Anzeige.

### 6.3 Globales Suchfeld

Rechts in der Reiterzeile des Menübands, immer sichtbar: „Suchen (Strg+K)“.
Tippen zeigt die Treffer von `/api/palette` (Seiten, Aktionen, Anlagen,
Vorgänge, neu: Ersatzteile) als Liste unter dem Feld; Enter öffnet den ersten
Treffer. Am Handy ein Lupen-Knopf, der das Feld aufklappt. Der vorhandene, nie
gezeigte Rest `frame-search` wird dafür wiederverwendet.

## 7. Rechte, Daten, Tests

- Kein neues Recht. Neue Tabelle bzw. Spalte für die Raster-Anordnung je Seite
  (Migration im Paket „Rastermodus“).
- Tests: Baum je Seitentyp (nur sichtbare Einträge, Zählung, Kürzen ab
  Schwelle, Geräte an ihrer Anlage), Standardansicht Liste, Detail im Rahmen
  ohne zweite `<h1>`, jede Taste der Seite vorhanden und ohne Recht
  `disabled`, Suchfeld im Band, klassischer Rahmen unverändert
  (`TestClassicTopbarUnchanged`), beide Assistenten vorhanden
  (`TestFrameHasWizards`).
- Browser: jede umgestellte Seite in Fiori/Fluent × hell/dunkel × 320, 390,
  768, 1024, 1366 px, 120–160 %; Tastatur im Baum; Rolle ohne Rechte.

## 8. Pakete (Vorschlag)

Jedes Paket ist eine eigene Korrekturversion mit Handbuch und CHANGELOG.

1. **Baustein und Vorgänge** – Baustein „Baum und Detail“ (Baum, Kürzen,
   eingebettetes Detail, Reiter im Band und als Auswahl), Menüband mit
   ausgegrauten Tasten, globales Suchfeld, Standardansicht Liste, keine doppelte
   Überschrift; umgestellt: Störungen, Tickets, Aufgaben, Wartung, Rüstzeiten.
2. **Material** – Ersatzteile und Lager mit Lagerortbaum, Lagerbewegungen,
   Material buchen aus dem Band.
3. **Verwaltung** – Core- und Server-Einstellungen ohne Kacheln
   (Einstellgruppen-Baum), Benutzer/Abteilungen, Rollen & Rechte.
4. **Rastermodus** – Bausteine in der Mitte je Knoten, Speichern je Seite,
   Vorgaben Rolle/Firma.
5. **Übrige Bereiche** – Planung, Anlagen, Wissen, Daten, KVP, Projekte,
   Stillstände, Bereich für Bereich.

Die offenen Pakete 4–8 aus „Vorlagen und Buchung“ (Aktion-Seiten, Vorlagen,
Korrektur, Zuordnen, Danach) bauen auf diesem Aufbau auf und folgen danach
(Vorschlag, Frage C).

## 9. Nicht dabei

- Terminal, Easy-Modus und Leitstand-Wandbildschirm behalten ihre eigene
  Darstellung.
- Druckseiten und Aktion-Seiten (Material buchen) haben keinen Baum.

## 10. Entscheidungen des Anwenders (01.12.2026)

Nach der Vorschau „PDH – Seitenaufbau Baum und Detail“:

- **A. Raster: „Auch Baum und Detail“.** Im Rastermodus sind **Baum und Detail
  selbst Bausteine** des 12-Spalten-Rasters und lassen sich wie die übrigen
  Bausteine (Liste, Kennzahlen, Verlauf, Zuletzt gebucht …) frei verschieben,
  tauschen und in der Größe ändern. Grundanordnung: Baum 3–4 Spalten links,
  Detail der Rest. Abschnitt 5 gilt mit dieser Erweiterung; die Grundanordnung
  ist ab Paket 1 bereits als Raster gebaut (fest), Anpassen kommt mit Paket 4.
  Am Handy bleibt es bei Baum als Seite und Detail als Seite.
- **B. Kürzen: „Immer vollständig“.** Der Baum zeigt immer alle Ebenen; gekürzt
  (Anlagen/Unteranlagen) wird nur auf Wunsch über *Ansicht › Baum: Anlagen |
  Vollständig*, je Benutzer gemerkt. Keine automatische Schwelle (ersetzt den
  Vorschlag in 3.2).
- **C. Reihenfolge: erst dieser Umbau** (Pakete 1–5), danach die Pakete 4–8 von
  „Vorlagen und Buchung“.
- **D. Ohne Recht:** Funktionen einer Seite ausgegraut mit Grund; Bereiche und
  Seiten ohne Sichtrecht bleiben unsichtbar (wie 6.2).
- **E. Detail per Neuladen** (Abschnitt 4) – technische Festlegung durch Claude,
  dem Anwender genannt.
