# Menüband: Standardtasten auf jeder Seite (0.82.145 ff.) – Entwurf

Stand 09.12.2026, Branch `feature/menueband-standard` (ab `origin/main` 0.82.142).
Grundlage: Auftrag des Anwenders vom 09.12.2026, `AGENTS.md` (Neuer Rahmen, Kopfleiste,
Rechte, Gestaltungsgrundlage, Alles Buchbare ist im Stamm sichtbar), Entwurf
`2026-11-25-einheitliche-oberflaeche-design.md` (Abschnitt 11 Rahmen, 12 Seitenvorlagen) und
`2026-12-01-seitenaufbau-baum-detail-design.md`. Dieser Entwurf ändert nur das Menüband des
**neuen Rahmens**; der klassische Rahmen bleibt unverändert (`TestClassic*`).

## 1. Auftrag und Verständnis

Auftrag (wörtlich, in zwei Teilen):

1. „Im Menüband gibt es die Tasten Neu und Zuweisen. Diese sollen nur unter Start stehen.
   Außerhalb von Start soll sich das Plus immer auf Neu im Mittelfenster beziehen, also unter
   Infrastruktur einen neuen Eintrag, unter Ersatzteilen ein neues Ersatzteil, unter Lager
   ein neuer Lagerort, Fach usw.“
2. „Es sollen auch immer die Tasten Speichern, Kopieren, Einfügen, Sammelanlegen, Abbrechen,
   Ausschneiden und zum Löschen vormerken rechts neben dem Plus sein. Und nur in der
   Smartphone- und Tablet-Ansicht auch in den Feldern, keine doppelten Tasten im Menüband.“

**Verständnis** (Claude):

- V1: Im Band **Start** stehen die allgemeinen Tasten „Neu“ (Assistent für alles) und
  „Zuweisen“ – und nur dort. In keinem anderen Band gibt es eine Taste „Neu“ im Sinne des
  Assistenten und keine Taste „Zuweisen“.
- V2: In **jedem anderen Band** (Band der offenen Seite) steht ganz links eine feste Gruppe
  **„Bearbeiten“**: `[+ Neu <Art>] [Speichern] [Kopieren] [Einfügen] [Sammelanlegen]
  [Abbrechen] [Ausschneiden] [Zum Löschen vormerken]`. Das Plus bezieht sich auf die Seite in
  der Mitte bzw. den dort markierten Knoten.
- V3: Jede der acht Tasten steht **genau einmal** im Band. Was die Person nicht darf oder was
  auf der Seite nicht geht, steht **ausgegraut mit Grund** (`ribbonItem.Why`, wie bisher).
- V4: Am **Desktop** stehen die Tasten nur im Band, nicht in den Formularfeldern. Am
  **Smartphone und Tablet** stehen sie zusätzlich als **Leiste im Formular** (dort ist das
  Band eingeklappt bzw. knapp) – und das Band zeigt sie dort **nicht doppelt**.

**Prüfung auf Widersprüche:**

- W1 „Zuweisen nur unter Start“ gegen die Taste „Zuweisen“ am einzelnen Vorgang
  (`rec-assign`, `work_ribbon.go:299`) – diese ist eine andere Funktion (Person an *diesen*
  Vorgang). Sie darf nicht im Band der Seite bleiben. Lösung: Festlegung F4 (Zuweisen in
  Start mit Auswahl).
- W2 „Neu nur unter Start“ gegen die heutigen Neu-Gruppen der Seiten (`work_ribbon.go:104`,
  `stock_ribbon.go:70`, Messmittel, Labor, Personen, Inventur). Diese werden das **eine Plus**
  der Standardgruppe; die Taste „Neu“ des Assistenten bleibt nur in Start. Kein Widerspruch.
- W3 „keine doppelten Tasten im Menüband“ gegen das Band **Start**, das Hauptaktionen der Seite
  spiegelt (`pageActs.Start`, z. B. Speichern/Abbrechen des Dashboards). Lösung: Speichern,
  Abbrechen und alle anderen Standardtasten werden **nie** nach Start gespiegelt (F3).
- W4 „Tablet“ ist im Code nicht definiert (nur 760 px und 1180 px, siehe 4.3). Lösung: F6.
- W5 „Sammelanlegen“, „Kopieren“, „Ausschneiden“ gibt es nicht auf jeder Seite. „Immer da“
  heißt dann: Taste da, aber grau mit Grund (V3, F2). Das gilt genauso für „Zum Löschen
  vormerken“, das es nur für vier Stammdatenarten gibt (F5).
- W6 AGENTS.md: „endgültig löschen nur Bereichsadministrator“. „Zum Löschen vormerken“
  ist nicht endgültig (Bereinigungslauf, `record_state.go`) und braucht das Bearbeiten-Recht;
  das ist vereinbar. Die Taste „Löschen“ (endgültig) ist keine Standardtaste und bleibt in
  den Gruppen der Seite (Bereichsadministrator).

Kein Widerspruch bleibt offen, der den Bau blockiert; die Annahmen stehen als Festlegungen und
Fragen (Abschnitt 8).

## 2. Bestandsaufnahme

### 2.1 Wo das Menüband gebaut wird

`ribbonFor` (`internal/web/ribbon.go:80`) baut Start | Bänder des Bereichs | Ansicht |
Einstellungen | Hilfe. Das Band der offenen Seite kommt aus `pageActions` (`page_actions.go:19`)
und besteht aus `pageActs{Band, Start, View}`. Die Vorgangs-, Lager-, Personen- und
Rollenseiten haben eigene Bauteile (`work_ribbon.go`, `stock_ribbon.go`, `people_ribbon.go`,
`roles_tree.go`, `settings_ribbon.go`, `stock_stocktake.go`). Das HTML kommt aus
`widgets/frame_new.gohtml` (`frame-ribbon-group`, Zeile 90), das Verhalten aus
`web/static/ui/pdh-frame.js` (`ACTIONS`, ab Zeile 84), das Aussehen aus
`web/static/ui/frame.css`. Aktionsnamen stehen in `ribbonActions` (`ribbon.go:51`); ein Test
prüft beide Seiten.

### 2.2 Heutiger Stand je Seite (Tasten Neu, Zuweisen, Speichern, Kopieren, Sammelanlegen, Abbrechen, Ausschneiden, Vormerken)

| Seite / Vorlage | Datei, Zeile | Neu | Zuweisen | Speichern / Abbrechen | Kopieren | Sammelanlegen | Ausschneiden | Löschen / Vormerken |
|---|---|---|---|---|---|---|---|---|
| Band **Start** (alle Seiten) | `ribbon.go:97-108` | „Neu“ mit Menü (Assistent) | Link „Zuweisen“ (`/assignments`) | – | – | – | – | – |
| Dashboard (Cockpit) | `page_actions.go:47-60` | Widget hinzufügen | – | Speichern, Abbrechen im Band **und** in Start (Doppelung) | – | – | – | – |
| Cockpit Core-Einstellungen | `page_actions.go:73-90` | Widget hinzufügen | – | Speichern, Abbrechen im Band | – | – | – | – |
| Material buchen / Umbuchen | `page_actions.go:117-138` | – | – | Buchen (auch in Start), Abbrechen | – | – | – | Entfernen (Position) |
| Inventur | `stock_stocktake.go:952-961` | „Neue Inventur“ | – | Speichern, Abbrechen | – | – | – | – |
| Störungen, Tickets, Aufgaben, Wartung, Rüstzeiten | `work_ribbon.go:34-44, 104-118, 297-353` | Gruppe „Neu“ (je Art 1–3 Tasten) | „Zuweisen“ (`rec-assign`) in „Bearbeiten“ | nur „Bearbeiten“ (Formular-Wechsel), kein Speichern/Abbrechen | – | – | – | „Löschen“ (endgültig, nur Wartung, Rüstzeit, Bereichsadministrator) |
| Ersatzteile, Lager, Lagerbewegungen | `stock_ribbon.go:70-86, 197-223` | Gruppe „Neu“: Ersatzteil, Lagerort | – | – | „Kopieren“ (Lagerort, `?kopieren=`) | „Sammelanlegen“ (Lager) | „Verschieben“ (Lagerort, `tree-move`) | „Löschen“ (Lagerort, endgültig) |
| Benutzer / Personen | `people_ribbon.go:147` | „Neu“ (Person) | – | – | – | – | – | – (Deaktivieren) |
| Rollen | `roles_tree.go:149-150` | – (im Baum) | – | „Speichern“ | – | – | – | „Löschen“ |
| Einstellseiten | `settings_ribbon.go:56-69` | – | – | „Speichern“, „Verwerfen“ | – | – | – | – |
| Messmittel, Prüfaufträge, Prüfpläne | `page_actions.go:147-179` | „Neues Messmittel“, „Neuer Prüfauftrag“, „Neuer Prüfplan“ | – | – | – | – | – | – |
| Infrastruktur | **kein Band** (`infrastructure.gohtml:15-29`: Knöpfe „Hinzufügen“, „Sammelanlegen“ im Inhalt, Kopieren am Knoten `:315`) | im Inhalt | – | – | im Inhalt | im Inhalt | per Ziehen (`tree_move.go`) | über `RecordStateWeb` im Datensatz |
| IT, VPN, ESPPDH, Energie, Projekte, KVP, Stillstände, Beschaffung, Einkäufe, Partner, Betriebsmittel, Wissen, Daten (Import/Export/Abgleich), Planung, Verwaltungsseiten | **kein Band** (nur Ansicht, Einstellungen, Hilfe) | im Inhalt der Seite | – | im Inhalt | – | – | – | – |
| Dienst, Druck, Leitstand-Anzeige | `page_actions.go:194-209` | – | – | – | – | – | – | – |

Befund: Die acht Funktionen sind heute auf wenige Seiten verstreut, haben je Seite eigene
Namen und eigene Gruppen, und die meisten Seiten haben im Band keine Taste zum Anlegen.
Vorhandene Funktionen dahinter (alle mit Rechteprüfung am Server):

- Löschvormerkung: `POST /records/state/{module}/{id}` mit `action=mark` für `part`,
  `business_partner`, `infrastructure`, `storage` (`record_state.go:28, 189, 235`; Bearbeiten-
  Recht je Datensatz mit `hasPermRec`, endgültig nur `isAreaAdmin`).
- Verschieben: `POST /infrastructure/{id}/move` und `POST /storage/{id}/move`
  (`tree_move.go:77, 170`, Sperre `treeMoveMu`, Antwort mit altem Elternknoten für Rückgängig).
- Kopieren: `InfraCopyWeb` (`infra_bulk.go:122`), `StorageCopyWeb` (`storage_bulk.go:144`).
- Sammelanlegen: `InfraBulkWeb` (`infra_bulk.go:54`), `StorageBulkWeb` (`storage_bulk.go:84`),
  `ImportMappingBulkWeb`/`ExportMappingBulkWeb` (`mapping_bulk.go:150, 167`), `VPNBulkWeb`
  (`vpn_import.go:57`).
- Speichern/Verwerfen: `pdhEdit` (Dashboard, `pdh-edit.js`), `pdhSettings`, `pdhBook`,
  `pdhStocktake`, Feldspeichern der Detailseiten (`data-rec-field`, `pdhRecSave`).

## 3. Festlegungen

**Festlegung F1: Eine Standardgruppe „Bearbeiten“, ein Baustein.** Alle Seiten mit Band
bekommen die Gruppe über **einen** Baustein `standardEditGroup` (Abschnitt 5). Keine Seite baut
mehr eigene Tasten für Neu/Speichern/Kopieren/Einfügen/Sammelanlegen/Abbrechen/Ausschneiden/
Vormerken. Grund: gleiche Tasten an gleicher Stelle (Entwurf 0.90.0 5.3), ein Test statt 20.

**Festlegung F2: Immer da, grau mit Grund.** Alle acht Tasten stehen auf jeder Seite der
Vorlagen Liste, Detail, Baum, Einstellungen, Tabelle/Zuordnung und Planung. Was dort nicht geht,
ist grau mit einem Satz Grund. Vorlage Cockpit: nur Speichern und Abbrechen (Gruppe „Bearbeiten“
ohne die übrigen sechs, die dort nie etwas bedeuten); Vorlage Aktion: nur Abbrechen (ihre
eigene Hauptaktion „Buchen“ bleibt eigene Gruppe); Dienst, Druck, Hilfe: keine Gruppe. Grund:
„jede Taste vorhanden“ (Entwurf Baum und Detail, Abschnitt 7) ohne Dutzende grauer Tasten auf
Seiten, auf denen sie sinnlos wären.

**Festlegung F3: Reihenfolge und Ort.** Reihenfolge fest: Plus, Speichern, Kopieren, Einfügen,
Sammelanlegen, Abbrechen, Ausschneiden, Zum Löschen vormerken – als **erste Gruppe** im Band der
Seite (ganz links neben Start). Die acht Tasten werden **nie nach Start gespiegelt**
(`pageActs.Start` darf keine Standardtaste enthalten; Dashboard und Cockpit verlieren dort
Speichern/Abbrechen). In Start stehen nur „Neu“ (Assistent) und „Zuweisen“; sie stehen in
**keinem** anderen Band.

**Festlegung F4: Zuweisen nur in Start, mit Auswahl.** Die Taste „Zuweisen“ in Start wird eine
Auswahl: „Offene Vorgänge ohne Zuweisung“ (Seite `/assignments`, wie heute) und – nur wenn auf
einer Vorgangsseite ein Vorgang gewählt ist – „Diesen Vorgang zuweisen“ (springt in das Feld
Zuständig, `rec-focus assign`). `rec-assign` verschwindet aus der Gruppe „Bearbeiten“ der
Vorgangsseiten. Ohne Vorgangsseite bleibt es der einfache Link wie heute.

**Festlegung F5: Bedeutung der Tasten je Seitenart.**

- *Plus (Neu)*: legt in der Mitte an, was die Seite zeigt. Ist ein Knoten markiert (Baum), legt
  es **darunter** an (Unterknoten); ohne Markierung auf oberster Ebene. Beschriftung nach Seite und
  Knoten („Neues Ersatzteil“, „Neuer Unterort in ‚Regal 3‘“). Mit mehreren Arten (z. B. Wartung:
  Einzelauftrag, Plan, Rundgang) ist es eine Taste mit Auswahl; ein Klick auf die Taste selbst
  wählt die häufigste Art. Das Plus öffnet das vorhandene Formular der Seite bzw. den
  vorhandenen Assistenten – kein neues Anlegen, keine neue Route.
- *Speichern*: sendet das Formular der Mitte ab (Reiter „Bearbeiten“, Einstellabschnitt,
  Dashboard-Bearbeitung, Feldänderungen am Datensatz). Grau, solange nichts geändert ist
  („Keine Änderung zu speichern“); das Band zeigt „● n nicht gespeichert“ wie heute.
- *Abbrechen*: verwirft die Änderungen der Mitte, mit Nachfrage, wenn etwas geändert wurde
  (Entwurf 0.90.0 11.12). Grau ohne Änderung.
- *Kopieren*: merkt den gewählten Datensatz in der **Zwischenablage** (F7). Es werden keine Daten
  kopiert, nur Art, Kennung und Anzeigename.
- *Einfügen*: wirkt nach Art der Zwischenablage. Nach „Kopieren“: legt eine Kopie unter dem
  markierten Knoten an – durch das **vorhandene Kopieren-Formular** (Name der Kopie, mit/ohne
  Unteranlagen), vorbelegt mit Ziel = markierter Knoten (Infrastruktur, Lagerorte). Nach
  „Ausschneiden“: **verschiebt** den Datensatz unter den markierten Knoten – über die
  vorhandene Verschiebe-Route mit derselben Nachfrage und demselben „Rückgängig“ wie beim
  Ziehen (`treeMoveMu`). Der Server prüft Recht am Knoten und am Ziel neu; die Ablage ist nur
  ein Merkzettel.
- *Ausschneiden*: wie Kopieren, aber mit Verschieben beim Einfügen. Nur dort, wo es das
  Verschieben schon gibt (Infrastruktur, Lagerorte). Ersatzteile werden nicht „verschoben“, sondern
  umgebucht (grau mit Grund „Teile bucht man um – Umbuchen“); Vorgänge wechseln die Anlage im
  Feld (grau mit Grund). Kein neuer Verschiebeweg in diesem Paket.
- *Sammelanlegen*: öffnet die vorhandene Massenanlage der Seite, mit dem markierten Knoten als
  Übergeordnetem: Infrastruktur, Lagerorte, Zuordnungen (Import/Export), VPN. Wo es keine gibt:
  **grau mit Grund** („Hier gibt es kein Sammelanlegen“). Keine neue Massenfunktion.
- *Zum Löschen vormerken*: nur für Anlagen, Lagerorte, Ersatzteile und Partner
  (`masterModules`), über `POST /records/state/{module}/{id}` mit `action=mark` und einem
  **Grund** im Nachfragefenster (Pflichtfeld in der Oberfläche, der Server verlangt ihn nicht).
  Der Bereinigungslauf löscht oder blendet aus. Für Vorgänge, Personen, Rollen und
  Einstellungen: grau mit Grund („Vorgänge werden erledigt und archiviert, nicht gelöscht“
  bzw. „Löschen geht hier nur über …“). „Löschen“ (endgültig, Bereichsadministrator) bleibt
  eigene Taste in den Gruppen Lagerort/Vorgang (`node-delete`, `rec-delete`) und ist keine
  Standardtaste.

**Festlegung F6: Smartphone und Tablet.** Breakpoints der Oberfläche: 760 px (Handy: untere
Bereichsleiste, Band eingeklappt auf die ersten drei Tasten von Start, `frame.css:164-184`) und
1180 px (Tablet: Bereichsleiste 64 px, rechte Leiste liegt darüber, `frame.css:29`, `pdh.css:762`).
Festlegung: **Tablet = bis 1180 px Breite**. Bis 1180 px steht die Leiste im Formular und die
Gruppe „Bearbeiten“ ist im Band ausgeblendet (`display:none`, also auch nicht per Tab
erreichbar); darüber nur das Band. Keine Erkennung des Geräts, nur Breite (auch ein schmales
Desktop-Fenster bekommt die Leiste).

**Festlegung F7: Zwischenablage im Browser.** `sessionStorage`-Schlüssel `pdh.clip` mit
`{mode:"copy"|"cut", kind, id, label, parent}` – ohne Inhalte. Je Browser-Reiter, geht beim
Schließen verloren, wird nicht mit anderen Benutzern geteilt. Einfügen gilt nur, wenn `kind` zur
Seite passt (`data-std-clip` am Knopf). Esc leert die Ablage; ein ausgeschnittener Knoten wird
gedämpft dargestellt. Der Server vertraut der Ablage nie: Rechte, Schleifen, Stand („from“) prüft
er bei jedem Einfügen neu.

**Festlegung F8: Eine Quelle für Band und Leiste.** Die Gruppe wird einmal in Go gerechnet
(`stdEditView`) und zweimal gezeichnet: als Gruppe im Band und als `widgets/form_bar.gohtml` im
Kopf der Mitte. Beide aus denselben `ribbonItem`s (gleiche Rechte, gleicher Grund). Das CSS blendet
je Breite genau eine aus. Dadurch gibt es keine zwei Logiken und keine zwei Rechteprüfungen. Die
Taste ruft dieselben Namen auf (`std-new`, `std-save`, …) in `pdh-frame.js`.

**Festlegung F9: Rechte.** Das Band zeigt nie mehr, als der Server erlaubt: Neu nach dem
Anlegerecht am markierten Knoten bzw. der Seite (`hasPermRec` je Datensatz, sonst `navCan`),
Speichern/Abbrechen nach dem Bearbeiten-Recht am gewählten Datensatz, Kopieren nach dem
Ansichtsrecht, Einfügen nach dem Recht am Ziel (Kopie: Anlegen, Verschieben: Bearbeiten an Knoten
und Ziel), Vormerken nach `masterEditPerm`. Neue Rechte gibt es **keine** (alle Funktionen sind
vorhanden und geschützt; AGENTS.md „Rechte mitpflegen“ ist damit erfüllt), keine Migration.

## 4. Zieltabelle

Spalten: **+** = was das Plus anlegt (Beschriftung); **Sp./Abbr.** = Speichern und Abbrechen
wirken auf …; **Kop./Ausschn./Einf.** = Zwischenablage; **Sammel** = Sammelanlegen;
**Vorm.** = zum Löschen vormerken. „grau: …“ = Taste da, aber ausgegraut mit dem Grund.
Alle Tasten zusätzlich grau, wenn das Recht fehlt (Grund „Dafür fehlt das Recht ‚…‘“) oder die
Seite ohne Auswahl nichts hat („Erst … wählen“). Fundstellen mit „prüfen“ sind in der Bauaufgabe
zu belegen (Route und Recht der vorhandenen Neu-Funktion).

### 4.1 Baum-Seiten

| Seite (nav-Schlüssel) | + (Beschriftung, Ziel) | Sp. / Abbr. | Kopieren / Einfügen | Ausschneiden | Sammel | Vorm. |
|---|---|---|---|---|---|---|
| Infrastruktur (`infrastructure`) | „Neuer Eintrag“ / „Neuer Eintrag unter ‚X‘“ (`openNewNode(parent)`, Recht `infrastructure.edit` am Knoten, oberste Ebene nur Recht überall) | Formular „Bearbeiten“ des Knotens | Kopie über Kopieren-Formular (`InfraCopyWeb`), Ziel = markierter Knoten | Verschieben (`/infrastructure/{id}/move`) | `openInfraBulk(parent)` | `mark` (`infrastructure`) |
| Lager (`storage`) | „Neuer Lagerort“ / „Neuer Unterort in ‚X‘“ (Ort, Regal, Fach usw.; `new-root` bzw. `…?tab=edit#new-child`) | Formular des Lagerorts | Kopie (`?kopieren=`, `StorageCopyWeb`) | Verschieben (`/storage/{id}/move`) | `StorageBulkWeb` (`?bulk=1&open=`) | `mark` (`storage`), grau mit Bestand („Noch Bestand vorhanden – erst umbuchen“) |
| Ersatzteile (`inventory`) | „Neues Ersatzteil“ (`show new-part-form`, `inventory.create` in der Abteilung) | Reiter „Stammdaten“ des Teils | Kopie des Teils (vorhandene Kopierfunktion des Teils, im Bau belegen), sonst grau „Teile werden nicht kopiert“ | grau: „Teile bucht man um – Umbuchen“ | grau: „Sammelanlegen gibt es für Teile nicht – Import unter Daten“ | `mark` (`part`) |
| Lagerbewegungen (`inventory-movements`) | grau: „Bewegungen entstehen durch Buchen – Taste ‚Material buchen‘“ | grau: „Bewegungen werden nicht bearbeitet – nur Korrektur mit Grund“ | grau (Bewegungen werden nicht kopiert) | grau | grau | grau |
| Organigramm (`orgchart`) | grau: „Abteilungen und Gruppen legt man unter ‚Abteilungen & Gruppen‘ an“ | – (grau) | grau | grau | grau | grau |

### 4.2 Vorgangs- und Listenseiten

| Seite | + | Sp. / Abbr. | Kopieren / Einfügen / Ausschneiden | Sammel | Vorm. |
|---|---|---|---|---|---|
| Störungen | „Störung melden“ (`create fault`) | Reiter „Bearbeiten“ des Vorgangs | grau: „Vorgänge werden nicht kopiert – bitte neu melden“ | grau | grau: „Vorgänge werden erledigt und archiviert“ |
| Tickets | „Ticket anlegen“ (`create ticket`) | wie oben | grau (wie Störungen) | grau | grau |
| Aufgaben | „Aufgabe anlegen“ (`tasks.edit`) | wie oben | grau | grau | grau |
| Wartung | „Neuer Wartungsauftrag“ mit Auswahl Einzelauftrag, Plan, Rundgang (`maintenance.edit`) | wie oben | grau | grau | grau (Löschen endgültig bleibt in „Vorgang“, Bereichsadministrator) |
| Rüstzeiten (`setup`) | „Rüstzeit anlegen“ (`setup.edit`, `/setup/new`) | wie oben | grau | grau | grau (Löschen endgültig bleibt) |
| Stillstände (`downtime`), KVP (`kvp`), Projekte (`projects`) | „Stillstand anlegen“ / „Idee einreichen“ (KVP-Assistent) / „Neues Projekt“ (`projects.edit`) – prüfen | Formular der Detailseite | grau | grau | grau |
| Benutzer (`users`) | „Neue Person“ (`/users?neu=1`, Benutzer verwalten) | Reiter Stammdaten | grau | grau | grau: „Personen werden deaktiviert“ (Taste ‚Deaktivieren‘ in Person) |
| Rollen (`roles`) | „Neue Rolle“ (im Baum, prüfen) | `role-save`-Formular | grau | grau | grau |
| Abteilungen (`orgunits`) | „Neue Abteilung“ / „Neue Gruppe“ (`org_units.go`) | Formular der Seite | grau | grau | grau |
| Messmittel (`gauges`) | „Neues Messmittel“ (`gauges.edit`) | Reiter Stammdaten | grau | grau | grau |
| Prüfaufträge, Prüfpläne (`lab`, `lab-plans`) | „Neuer Prüfauftrag“ / „Neuer Prüfplan“ | Formular | grau | grau | grau |
| Zeitbuchungen (`time`) | „Zeit manuell erfassen“ (öffnet das Fenster; ist keine Zeit-Tasten-Doppelung: die Zeit-Gruppe bleibt wie sie ist, das Plus ruft denselben Namen `time-manual` – **dann entfällt die eigene Taste in der Gruppe Zeit dieser Seite**) | Fenster | grau | grau | grau |

### 4.3 Daten, Anlagen, Planung, Wissen, Verwaltung (je Seite die vorhandene Neu-Funktion verwenden)

| Seite | + | Sammel | Vorm. | Sonstiges |
|---|---|---|---|---|
| IT (`it`) | „Neues IT-Asset“ (prüfen) | prüfen (SNMP-Erkennung ist kein Sammelanlegen) | grau | Kopieren/Einfügen grau |
| VPN (`vpn`) | „Neuer Zugang“ | `VPNBulkWeb` (Import) | grau | |
| ESPPDH (`esppdh`) | „Neues Gerät“ (`esppdh.edit`) | grau | grau | |
| Energie (`energy`) | „Neue Messstelle“ (`energy.edit`) | grau | grau | Speichern: Fassungen-Formular |
| Anlagenüberwachung (`plantwatch`) | Vorlage Cockpit: nur Speichern/Abbrechen | – | – | |
| Beschaffung, Einkäufe, Partner (`procurement`, `purchases`, `directory`) | „Neue Bestellung“ / „Neuer Rahmenvertrag“ / „Neuer Partner“ | grau | Partner: `mark` (`business_partner`), sonst grau | |
| Betriebsmittel (`bm`) | Vorlage Aktion: nur Abbrechen | – | – | |
| Wissen (`ms*`, `m365`, `trainings`) | „Neues Dokument“ / „Neue Schulung“ (prüfen) | grau | grau | |
| Daten: Import, Export, Abgleich (`import`, `export`, `sync`) | „Neue Verbindung“ / „Neues Profil“; Zuordnungen: „Neue Zuordnung“ | **Zuordnungen** (`ImportMappingBulkWeb`, `ExportMappingBulkWeb`) | grau | Speichern: Zuordnungsformular |
| Statistik, Datennetz (`statistics`, `datanet`) | Cockpit bzw. grau | grau | grau | |
| Planung: Kalender, Schichtplan, Anwesenheit (`calendar`, `shifts`, `attendance`) | „Neuer Termin“ / „Neue Schicht“ (prüfen) | grau | grau | Planung: „Heute“, „Tag/Woche/Monat“ bleiben eigene Gruppe |
| Verwaltung: Kostenstellen, Kategorien, Symbole, Drucker, App-Geräte, Kiosk, Leitstände, Folien, Dienste, KI-Zugang | je „Neue/r …“ der Seite | grau | grau | Einstellseiten: Speichern/Abbrechen = `pdhSettings` |
| Einstellseiten (`core`, `serverconfig`, `network`, `tailnet`, `backup`, `cleanup`, `direktlinks`, `ui-catalog`, `saver-device`) | grau („Hier wird nichts angelegt“), bei Netzwerk: „Neues Netz“ / „Neues WLAN“ | grau | grau | **Speichern/Abbrechen aktiv** (ersetzen `settings-save`/`settings-reset`); „Verwerfen“ heißt künftig überall „Abbrechen“ |
| Dashboard, Leitstand (Cockpit) | – | – | – | nur Speichern/Abbrechen in der Gruppe; „Bearbeiten“, „Widget hinzufügen“, „Als Standard“ bleiben eigene Gruppen |

## 5. Technische Lösung

### 5.1 Baustein `standardEditGroup` (Go, `internal/web/ribbon_std.go`)

```go
// stdKey: eine der acht Standardtasten in fester Reihenfolge.
type stdKey string
const (stdNew stdKey = "new"; stdSave = "save"; stdCopy = "copy"; stdPaste = "paste"
       stdBulk = "bulk"; stdCancel = "cancel"; stdCut = "cut"; stdMark = "mark")

// stdItem: Zustand einer Taste. Why != "" = grau mit Grund; Absent = Taste weglassen (nur Cockpit/Aktion).
type stdItem struct{ Label, Tip, Href, Arg, Why string; Menu []ribbonItem; Absent bool }

// stdEdit: was eine Seite meldet (pageActs.Std). Alles ohne Datenbank, die Rechte rechnet die Seite wie bisher (workAct).
type stdEdit struct {
    Kind    string // Art für die Zwischenablage: "infrastructure", "storage", "part", "" = keine
    Sel     string // markierte Kennung (Knoten/Datensatz), "" = keine
    SelName string // Anzeigename für Beschriftung und Rückfrage
    Item    map[stdKey]stdItem
}

func standardEditGroup(b *BaseData, s *stdEdit) ribbonGroup // 8 ribbonItems, Reihenfolge fest, Why -> ribbonItem.Why
func stdBar(b *BaseData, s *stdEdit) []ribbonItem            // dieselben Items für die Formularleiste
```

- `pageActs` bekommt `Std *stdEdit`. `ribbonFor` setzt für das Band der offenen Seite
  `Groups = append([]ribbonGroup{standardEditGroup(b, pa.Std)}, pa.Band...)`; für Seiten ohne
  eigene Angabe liefert `defaultStd(b)` die Vorlagen-Voreinstellung (F2) mit lauter grauen Tasten
  und dem Grund der Vorlage – so haben **alle** Seiten mit Band die Gruppe, ohne dass jede Seite
  etwas melden muss. Seiten ohne Band (heute etwa Infrastruktur, IT, Energie) bekommen ein Band
  mit der Gruppe (Aufgabe T4–T9).
- Neue Felder an `ribbonItem` (nur Daten, kein Verhalten): `Std stdKey` (rendert
  `data-std="save"`), `Clip string` (`data-std-clip="infrastructure"`), `Dirty bool`
  (`data-std-dirty`: JS schaltet nach Änderungsstand). Die Gruppe trägt `data-std-group`.
- `ribbonActions` bekommt die acht Namen `std-new … std-mark`; alte Namen (`settings-save`,
  `settings-reset`, `save-edit`, `cancel-edit`, `st-save`, `st-cancel`, `book-cancel`, `rec-edit`
  für den Wechsel in die Bearbeitung bleibt) werden **Behandler hinter** `std-save`/`std-cancel`
  und verschwinden aus den Bändern.
- Start: `ribbon.go:97-108` bleibt „Neu“ (Assistent) und „Zuweisen“ (F4, mit Menü); in
  `pageActionsByPage` werden Speichern/Abbrechen aus `pageActs.Start` (`page_actions.go:59`)
  entfernt.
- `work_ribbon.go`: `workNewDefs` und die Gruppe „Neu“ (Zeilen 104-118) entfallen als Gruppe; die
  Einträge werden `stdItem{Menu: …}` der Standardgruppe; `rec-assign` (Zeile 299) entfällt (F4).
  `stock_ribbon.go`: Gruppe „Neu“ (70-86) und `node-copy` entfallen, `node-move` bleibt als
  Taste „Verschieben“ der Gruppe „Lagerort“ **nicht** (wird „Ausschneiden“ + „Einfügen“;
  `tree-move` bleibt Behandler von „Einfügen“ nach Ausschneiden) – kein doppeltes Verschieben im Band.
  Entscheidung: „Verschieben“ als Taste entfällt, Ziehen bleibt.

### 5.2 Verhalten (JS, `web/static/ui/pdh-std.js`, neu, von `frame.gohtml` geladen)

Keine Vorlagen-Syntax in `web/static/ui/` (`TestUIFilesNoTemplateSyntax`); Texte über
`pdhT("…")` mit Einträgen im `"t"`-Teil von `pdh-boot` (`base.gohtml`/`frame.gohtml`).

- `window.pdhStd.register({save, cancel, dirty, sel, clipKind})`: Seitenskripte (pdhEdit,
  pdhSettings, pdhBook, pdhStocktake, Detailseiten-Felder) melden Speichern, Abbrechen und
  „geändert?“. Ohne Meldung sucht `std-save` ein `form[data-std-form]` in der Mitte
  (`requestSubmit`, HTML-Prüfung bleibt), `std-cancel` setzt dessen Felder zurück.
- `std-new`: Arg beschreibt das Ziel: `show:<id>` (Formular einblenden, `showEl`), `href:<url>`
  (hier nur über `Href` am Item), `create:<art>` (Assistent `pdhCreate`), mit `Menu` eine Auswahl.
  Das markierte Ziel liefert `pdhStd.sel()`: aus `[data-std-sel]` (vom Baumskript bei Klick
  gesetzt, bei Seiten mit Datensatz vom Server gesetzt).
- `std-copy`/`std-cut`: schreiben `pdh.clip` (F7) und melden in der Statusleiste („‚X‘ kopiert“);
  `std-paste`: liest die Ablage, **fragt nach** (wie beim Ziehen) und ruft für Kopie das
  vorhandene Kopieren-Formular (vorbelegtes Ziel) bzw. für Ausschneiden die Verschiebe-Route
  (`pdhTreeMoveTo`, `pdh-tree-drag.js` – dafür eine kleine Öffnung `pdhTreeDrop(id, target)`).
- `std-bulk`: öffnet das vorhandene Sammelformular mit dem markierten Knoten als Übergeordnetem
  (bestehende Funktionen `openInfraBulk`, Link `?bulk=1&open=`).
- `std-mark`: Nachfragefenster mit Grund (Pflicht, ein Satz), dann `POST /records/state/{module}/{id}`
  mit `action=mark`; Antwort zeigt die Statusleiste; danach Neuladen. Zurücknehmen: `unmark` im
  Datensatz wie heute.
- Zustände (grau, „geändert“, Ablage passt): `pdhStd.refresh()` setzt `aria-disabled`/`.off` und den
  Tooltip aus `data-why-idle`; läuft bei `pdh-edit`-Änderungen, Baumklick und `storage`-freier
  Ablage-Änderung (gleicher Browser-Reiter: direkt nach Kopieren/Ausschneiden).

### 5.3 Leiste im Formular (`widgets/form_bar.gohtml`, `web/static/ui/frame.css`)

- Vorlage `form-bar` zeichnet `stdBar` mit demselben `frame-ribbon-item` (Menüs, Grund, Zähler
  funktionieren ohne eigenen Code). `frame.gohtml` setzt sie einmal an den Anfang der Mitte
  (`<div class="fbar" role="toolbar" aria-label="Bearbeiten" data-fbar>`).
- CSS: `.fbar{display:none}`; `@media (max-width:1180px){ .fbar{display:flex;position:sticky;top:0;z-index:5;…}
  .ribbon-group[data-std-group]{display:none} }`. Aus `tokens.css` kommen Abstände, Farben, Ecken
  (`--sp-*`, `--r-*`, `--bg2`, `--border`); keine festen Werte (`TestColorLiteralsRatchet`).
  Bis 480 px zeigt die Leiste nur Symbole (Tooltip/`aria-label` mit Beschriftung, 44 px Berührfläche,
  wie `.ribbon-item`), davor Symbol und Wort in einer Zeile mit waagerechtem Schieben (`more-l/more-r`).
  Eingebettet (`html.pdh-embedded`) keine Leiste.
- Beide Stile (Fiori/Fluent) und hell/dunkel über Variablen; geprüft bei 320, 390, 768, 1024, 1366 px
  und 120–160 % Größe (AGENTS.md Kopfleiste); die Leiste sitzt nicht in der Kopfzeile und nimmt der
  Uhr und dem Benutzermenü nichts weg.

### 5.4 Rechte, Sicherheit, Prüfungen

- Rechte nach F9, immer aus denselben Berechnungen wie die Schreibwege (`workAct`, `stockActs`,
  `peopleActsFor`); `hasPermRec` je Datensatz, nie `hasPerm` für Datensatzaktionen.
- Die Zwischenablage enthält keine Daten; Einfügen/Vormerken sind POSTs mit CSRF wie heute und
  laufen durch `gateRules`/`mirrorGate` (Spiegel nur lesen, Wartung). Keine neue Route.
- Der klassische Rahmen ändert sich nicht: `standardEditGroup` wird nur in `ribbonFor` benutzt
  (`TestClassicWorkContentUnchanged`, `TestClassicStockContentUnchanged`,
  `TestClassicPeopleContentUnchanged`, `TestClassicTopbarUnchanged`, `TestClassicAdminContentUnchanged`
  bleiben grün).
- i18n: alle Beschriftungen und Gründe über `tr(b.Lang, …)` mit Einträgen en/ro/tr/mk (wie bei den
  bisherigen Bändern); `TestI18nKeysComplete`-Muster des Repositorys gilt.
- Handbuch (`web/templates/help.gohtml`): Kapitel „Oberfläche“/„Menüband“ um „Die Tasten Bearbeiten“
  ergänzen, Skizze in `widgets/help_figures.gohtml` anpassen (Band mit Gruppe Bearbeiten, Leiste am
  Handy); Kapitel für Lager, Infrastruktur und Vorgänge verweisen darauf; `### Geändert` im
  Änderungsprotokoll (Anwendersprache).

### 5.5 Prüfung gegen Doppelungen (Wächter)

- `TestStdGroupOncePerBand`: Für jede Seite, für die `ribbonFor` ein Seitenband liefert, kommt jede
  der acht Tasten in genau einer Gruppe des Seitenbands vor; Reihenfolge fest.
- `TestStdKeysNotInStart`: Im Band Start kommt keine der Standardtasten (außer „Neu“ des Assistenten
  und „Zuweisen“) vor.
- `TestNewAssignOnlyInStart`: Außerhalb von Start gibt es kein `ribbonItem` mit `Action:"create"`
  ohne `Std` und keines mit Key `assign`/`rec-assign`.
- `TestFormBarMatchesBand`: die Leiste (`stdBar`) hat dieselben Keys, Labels, `Why`.
- `TestStdBreakpointHidesGroup`: `frame.css` enthält die Regel mit `max-width:1180px`, die
  `.ribbon-group[data-std-group]` ausblendet und `.fbar` zeigt; Desktop: `.fbar{display:none}`.
- `TestEveryBandPageHasStd`: jede Seite der Vorlagen aus F2 hat `Std` (ausdrücklich oder aus
  `defaultStd`) – eine neue Seite ohne Angabe fällt auf grau zurück, nicht heraus.

## 6. Risiken und Ansätze

**Ansatz A (gewählt): Eine Standardgruppe aus einem Baustein, Leiste aus denselben Items.**
Vorteile: genau eine Stelle, ein Test, gleiche Rechte, kein doppelter Code. Nachteile: Umbau vieler
bestehender Tests (`TestSettingsBandSave`, `TestRibbonActions*`, `TestStockRibbon*`, `TestWorkRibbon*`)
und der Gruppen „Neu“; Behandler hinter `std-save` müssen sauber sein (Risiko: Speichern bei
Seiten mit mehreren Formularen trifft das falsche – Gegenmaßnahme: `register()` je Seite statt
Raten, im Zweifel grau).

**Ansatz B: Nur die Gruppe, ohne Leiste im Formular; am Handy hilft das ausgeklappte Band.**
Einfacher, widerspricht aber dem Auftrag (Tasten in den Feldern am Smartphone/Tablet) und lässt das
Handy ohne Speichern im ersten Blick (Band zeigt dort nur drei Tasten von Start).

**Ansatz C: Leiste mit eigener Logik (JS baut sie aus dem Band, kein Go).** Kein Go-Umbau der Leiste,
aber doppelte Wahrheit, Probleme ohne JS und bei Rechtewechsel zwischen Laden und Klick; verworfen.

Weitere Risiken:

- R1 Umfang: rund 60 Seiten. Gegenmaßnahme: Teilpakete (Abschnitt 7), Voreinstellung `defaultStd` macht
  jede Seite sofort vollständig (grau), echte Funktionen folgen seitenweise.
- R2 Falsche Erwartung an „Einfügen“ (kopiert wirklich?) – das Kopieren-Formular fragt Namen und
  Optionen; kein stilles Anlegen. Ausschneiden ändert nichts, bis Einfügen bestätigt ist.
- R3 Dopplung mit Ziehen im Baum: derselbe Verschiebeweg, gleiche Sperre `treeMoveMu`, gleiche
  Nachfrage und Rückgängig – ein Test (`TestStdPasteUsesMoveRoute`) hält das fest.
- R4 Leiste und Detailseiten mit eigenem Feld-Speichern (`pdhRecSave` je Feld): „Speichern“ ist dort
  grau („Felder speichern beim Verlassen“) bis die Seite `register()` kann; im Bau T10.
- R5 Tablet 761–1180 px verliert die Gruppe im Band (Gewohnheit): bewusst so (V4), Frage 4.
- R6 Tastenzahl am Handy: die Leiste scrollt waagrecht; Beschriftung ab 480 px nur als Symbol.
- R7 Versionen: `main` ist führend; vor Merge `git fetch`, Migrationen gibt es keine (nichts
  umzunummerieren), `VERSION`/`CHANGELOG.md` auf die nächste freie Korrekturversion heben.

## 7. Teilpakete (Zeitplan)

Version je Paket = nächste freie Korrekturversion auf `main` (heute 0.82.142; Plan 0.82.145 ff.).
Alle ohne Migration, ohne neues Recht.

| Paket | Inhalt | Tests (gezielt) |
|---|---|---|
| **0.82.145** | Baustein (`ribbon_std.go`), Leiste (`form_bar`, `pdh-std.js`, CSS), Start-Bereinigung (F3, F4), `defaultStd` für alle Seiten, Seiten **Start (Dashboard/Cockpit)**, **Infrastruktur** (erstes Band), **Lager, Ersatzteile, Lagerbewegungen**; Handbuch, Skizze, i18n, Wächter 5.5 | `TestStd*`, `TestRibbon*`, `TestStock*Ribbon*`, `TestClassic*` |
| **0.82.146** | Vorgänge: Störungen, Tickets, Aufgaben, Wartung, Rüstzeiten (Plus mit Auswahl, `rec-assign` raus, Speichern/Abbrechen mit Feldern), Stillstände, KVP, Projekte | `TestWork*Ribbon*`, `TestWorkNewMenu`, `TestClassicWorkContentUnchanged` |
| **0.82.147** | Personen, Rollen, Abteilungen, alle Einstellseiten (Speichern/Abbrechen statt `settings-save`/`settings-reset`), Messmittel, Labor | `TestPeopleBandGroups`, `TestRolesBandRankRules`, `TestSettingsBandSave` (angepasst) |
| **0.82.148** | Daten und Anlagen: Import, Export, Abgleich, Zuordnungen (Sammelanlegen), IT, VPN, ESPPDH, Energie | je Seite `TestStd<Seite>`, `TestMappingBulkStd` |
| **0.82.149** | Wissen, Planung, Beschaffung, Einkäufe, Partner (Vormerken), Verwaltungsseiten; `TestEveryBandPageHasStd` scharf (vorher Liste mit Ausnahmen, die auf leer sinkt); Schlussprüfung, Browserprüfung | alle Wächter, `go vet ./...` |

Jedes Paket: Entwurf-Abschnitt abhaken, Code, gezielte Tests, Handbuch + `CHANGELOG.md`, lokal
committen; Merge nach AGENTS.md („Prüfung vor jedem Merge“; keine volle `go test ./...`-Pflicht im
Plan, aber vor dem Merge laufen `go vet ./...` und `go test ./internal/web`).

## 8. Fragen an den Anwender (höchstens 5, mit Empfehlung)

**Bestätigt 09.12.2026: alle fünf Fragen ja**

1. **Zuweisen am einzelnen Vorgang:** In Start als Auswahl „Offene Vorgänge ohne Zuweisung“ und
   „Diesen Vorgang zuweisen“ (F4), kein Zuweisen mehr im Band der Seite? *Empfehlung: ja.*
2. **Kopieren/Einfügen bei Vorgängen** (Störung/Ticket/Aufgabe als Vorlage für einen neuen):
   zunächst grau mit Grund? *Empfehlung: ja; später „Als Vorlage kopieren“ als eigenes Paket.*
3. **Zum Löschen vormerken bei Vorgängen, Personen, Rollen:** grau mit Grund (Vorgänge werden
   erledigt und archiviert, Personen deaktiviert)? Oder soll es dafür eine eigene Vormerkung
   geben? *Empfehlung: grau; „Löschen“ für Wartung/Rüstzeit bleibt beim Bereichsadministrator.*
4. **Tablet-Grenze:** Leiste im Formular bis **1180 px** Breite (Band-Gruppe dort ausgeblendet),
   darüber nur Band? *Empfehlung: ja (auch das Tablet im Querformat bekommt die Leiste).*
5. **Sammelanlegen auf Seiten ohne Massenanlage:** grau mit Grund lassen, oder ausblenden?
   *Empfehlung: grau mit Grund (so „immer da“ und überall gleich).*
