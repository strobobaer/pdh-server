# Vorlagen und Buchen (ab 0.82.95) – Entwurf

Stand 30.11.2026. Wunsch des Anwenders: „Vorlagenliste und Buchungsseite – alles
zusammen.“ Dazu: „Die Funktion und Optik sollte sich an das PDH 0.90.0 Artefakt
halten.“ Den Schnitt in acht Teilpakete hat der Anwender mit „Passt“ bestätigt.

Grundlage: Bestandsaufnahme vom 30.11.2026 (Seitenvorlagen, Material, Zeit,
Inhaltsvorlagen, Buchungssystem). Nichts davon berührt `mcp_*.go` oder
`sync_*.go` (0.82.94 läuft parallel).

## 1. Ziel

„Alles zusammen“ heißt vier Themen in einem Zug:

1. **Seitenaufbau:** Die Seitenvorlagen werden sichtbar, steuern das Menüband
   und werden von der Firma zugeordnet.
2. **Ressourcen buchen und Lizenzen:** bisher AGENTS.md Punkt 15, zurückgestellt.
   Hier als schlanker Vorschlag, **zu entscheiden**.
3. **Material buchen:** eine Buchungsseite für alle Wege, ein Verlauf über alle
   Lagerbewegungen, dazu die Liste der Wartungs- und Checklisten-Vorlagen.
4. **Zeitbuchungen:** eine Liste mit allen Filtern, eine Korrektur mit Grund,
   dazu die Sammelliste der Vorlagen (heute „Vorlagen & Signaturen“).

Optik und Bedienung folgen der klickbaren Vorschau 0.90.0: Bereichsleiste,
Menüband mit Gruppen, Liste mit Filter-Reitern und Ordnern, Gruppen nach
Infrastruktur, Detail daneben, Pillen für Zustände, am Handy eigene Seite. Der
gebaute Rahmen bleibt wie am 26.11. festgelegt: Kopfzeile nur Logo, Titel, Uhr;
Benutzermenü links unten; Unterseiten sind Bänder des Menübands.

## 2. Begriffe

| Wort in der Oberfläche | Bedeutung | Heute im Code |
|---|---|---|
| **Seitenaufbau** | Die zehn Seitenvorlagen (Cockpit, Liste, Detail, Einstellungen, Planung, Baum, Dienst, Aktion, Druck, Tabelle) | `page_templates.go` |
| **Vorlagen** | Inhaltsvorlagen: Office, Signaturen, Formblätter, Checklisten, Export | sieben eigene Tabellen |
| **Buchen** | Material ein-, aus- und umbuchen; Zeit erfassen | `inventory`, `time_entries` |
| **Ressourcen buchen** | Räume, Fahrzeuge, Geräte und Messmittel für einen Zeitraum reservieren | gibt es nicht |
| **Lizenzen** | Software-Lizenzen an IT-Assets und Personen | gibt es nicht |

„Vorlage“ allein meint in Texten immer den Inhalt, nie den Seitenaufbau.

## 3. Regeln für alle Teilpakete

- Jede neue Seite, Aktion und Schnittstelle prüft ein Recht, an einem Datensatz
  mit `hasPermRec`. Endgültiges Löschen nur mit dem `.admin`-Recht des Bereichs.
- Neu-anlegen- und Fertigstellen-Assistent fehlen nie (`TestFrameHasWizards`).
- Farben, Abstände und Ecken nur aus `tokens.css`; beide Stile, hell und dunkel,
  320 bis 1366 px.
- Jede Liste nutzt **einen** Baustein „Liste“: Filter-Reiter (`list_tabs.go`),
  Sortierung (`list_sort.go`), Gruppen nach Infrastruktur, Anlagen-Picker mit
  Unteranlagen, Abteilungsfilter in der Abfrage, Export der gefilterten Zeilen,
  Mehrfachauswahl.
- Jede Buchung nutzt **einen** Baustein „Aktion“: Kopf mit dem Objekt, wenige
  große Felder, Tasten Buchen, Abbrechen, Nachtragen; Rückmeldung in der
  Statusleiste; am Terminal mit großen Flächen.
- Ändern einer Buchung nur mit Grund und Verlauf.
- Handbuch, `data-pages`, CHANGELOG und Skizze im selben Schritt.

## 4. Teilpakete

Versionen gelten, wenn `main` bis dahin nicht weiterzählt; sonst rückt jedes
Paket auf die nächste Korrekturversion.

### 4.1 Paket 1 – Seitenaufbau-Liste (0.82.95)

**Umfang**
- `pageTemplate` wird eine Struktur mit Name, Zweck, Symbol und Standardtasten.
  Die Tabelle 12.1 des Oberflächen-Entwurfs steht danach nur noch im Code.
- Detail-, Druck- und Seiten ohne Bereich (Zuweisen, Chat, Hilfe) kommen ins
  Register. Detail, Aktion und Druck bekommen ihre ersten Seiten.
- Toter Weg `/inventory/book-web` entfällt.

**Seite:** „Seitenaufbau“, `GET /admin/gestaltung/seitenaufbau` (neben den
vorhandenen Wegen unter `/admin/gestaltung`), Band im Bereich Verwaltung,
zusätzlich im Menüband unter Ansicht › Oberfläche. Liste der zehn Vorlagen;
Detail daneben zeigt Zweck, Tasten und alle Seiten, die sie nutzen, mit
Bereich.

**Menüband:** Gruppe *Seitenaufbau*: Öffnen, Seiten anzeigen; Gruppe
*Ansichten*: Detail daneben, Nur Liste.

**Rechte:** `system.ui_defaults` (vorhanden). Keine Migration.

**Tests:** `TestEveryPageExactlyOneTemplate` ersetzt den bisherigen Test: alle
`navDefs`, Detail- und Druckseiten, ohne stillen Rückfall auf Liste; Detail,
Aktion und Druck haben mindestens eine Seite. `TestNoBookWebRoute`.

**Handbuch:** Kapitel „Gestaltung“ um „Seitenaufbau“ ergänzen.

### 4.2 Paket 2 – Baustein Liste, Lagerbewegungen, Zeitbuchungen (0.82.96)

**Umfang**
- Baustein „Liste“ einmal allgemein (Abschnitt 3), bisher nur bei den Vorgängen.
- Das Menüband nimmt die Standardtasten aus dem Seitenaufbau.

**Seite „Lagerbewegungen“**, `GET /inventory/movements`, Bereich Material.
- Verlauf über alle `stock_movements`.
- Filter-Reiter nach Art: Alle, Zugang, Abgang, Umlagerung, Korrektur, Inventur,
  Reservierung.
- Filter: Teil, Lagerort mit Unterorten, Anlage mit Unteranlagen, Vorgang,
  Person, Zeitraum von–bis.
- Gruppen nach Infrastruktur, Detail daneben mit Ursprung und Vorgang.
- Menüband: Gruppe *Buchen*: Material buchen, Umbuchen (ab Paket 6); Gruppe
  *Liste*: Exportieren, Drucken, Spalten; Gruppe *Ansichten*: Gruppieren
  Infrastruktur / keine.
- Recht `inventory.view`, Abteilung über Anlage oder Vorgang. Offen: wer
  Bewegungen ohne Anlage und ohne Vorgang sieht (Zugang, Umlagerung, Inventur),
  siehe Frage 10.

**Seite „Zeitbuchungen“**, `GET /time` wird umgebaut.
- Freier Zeitraum statt nur heute/Woche/Monat.
- Filter: Person oder Team, Abteilung, Anlage mit Unteranlagen, Ziel,
  Kostenstelle, Tätigkeit, Herkunft (PDH, Terminal, App).
- Filter-Reiter: Alle, Läuft, Unbestätigt, Vergessen. Vergessene Arbeit vom
  Terminal (`work_sessions.forgotten`) ist hier sichtbar.
- Summen je Gruppe und Person.
- Export der gefilterten Liste als CSV.
- Menüband: Gruppe *Zeit*: Zeit starten, Zeit stoppen, Manuell erfassen;
  Gruppe *Liste*: Exportieren, Drucken, Spalten. Die Gruppe *Auswahl*
  (Tätigkeit setzen, Kostenstelle setzen) kommt erst mit Paket 6, weil jede
  Änderung Grund und Verlauf braucht (Abschnitt 3).
- Der Menüeintrag „Zeiterfassung“ heißt danach „Zeitbuchungen“ (CHANGELOG
  unter „Geändert“, Handbuch).
- **Behoben:** Mit `timetracking.view_all` nur in einer Abteilung zeigt die Liste
  nur noch diese Abteilung (`rbac.Scope` in `ListAll`). Eigene Zeiten sieht jeder.

**Rechte:** vorhanden. Keine Migration.

**Tests:** Abteilungsfilter beider Listen, freier Zeitraum, Export entspricht
dem Filter, vergessene Arbeit erscheint, Tasten kommen aus dem Seitenaufbau.

**Handbuch:** Kapitel „Lager“ (Lagerbewegungen) und „Zeiterfassung“ neu
schreiben, mit „So geht's“-Schritten.

### 4.3 Paket 3 – Baustein Aktion, Material buchen (0.82.97)

**Seite „Material buchen“**, `GET/POST /inventory/book`, Seitenaufbau Aktion.
- Kopf: Scan oder Suche nach Teil.
- Positionsliste: mehrere Teile auf einmal (`BookMany`), je Zeile Menge,
  Lagerort und Bestand.
- Art: Entnahme, Zugang, Reservierung, Rückgabe; Bezug auf Vorgang oder Anlage
  (wie heute `BookingRefsWeb`). Rückgabe ist ein Zugang mit Bezug (nicht
  verbrauchtes Teil aus einem Vorgang). Umbuchen kommt mit Paket 6 als fünfte
  Art dazu; die Vorschau zeigt schon den Endstand.
- Unten groß: Buchen, Abbrechen (mit Nachfrage), Nachtragen (Zeitpunkt und
  Grund Pflicht; Recht und Frist siehe Frage 11).
- Wird ein Lagerort leer, warnt die Seite vor dem Buchen.

**Ein Weg:** QR-Code der Etiketten, Kanban-Karte, Dialog der Ersatzteilliste und
Reiter „Bestand“ der Detailseite öffnen nur noch diese Seite (mit vorbelegtem
Teil). `/inventory/{id}/booking` leitet um. Assistent und Board behalten ihren
Ablauf und nutzen denselben Baustein (`BookInTx`).

**Menüband:** Gruppe *Buchen*: Buchen, Abbrechen, Nachtragen; Gruppe *Position*:
Hinzufügen, Scannen, Entfernen; Gruppe *Verlauf*: Lagerbewegungen. Dazu
„Material buchen“ im Schnellstart und im Band Start des Bereichs Material.

**Terminal:** gleiche Seite mit großen Flächen; die Terminal-Rolle bekommt
`inventory.book` nur auf Entscheidung (Frage 2).

**Rechte:** `inventory.book`, Korrektur `inventory.correct` (vorhanden). Keine
Migration.

**Tests:** jeder alte Weg landet auf der Seite, mehrere Positionen in einer
Transaktion, Abteilung je Teil und Ziel, Terminal-Ansicht, Assistenten da.

**Handbuch:** Kapitel „Lager“, Abschnitt „Material buchen“ neu, Skizze.

**Festlegungen zum Bau (Anwender 01.12.2026)**
- Nachtragen entfällt vorerst (keine Spalte für einen zurückliegenden Zeitpunkt);
  Tasten Buchen und Abbrechen.
- Terminal: Recht des Terminals (Rolle `terminal` bekommt `inventory.book`), als
  Buchender steht die Person mit der Karte (sonst das Terminal; in der Betriebsart
  „nur mit Karte“ nur mit Karte). Kachel „Material buchen“ am Anlagenterminal mit
  eigenem Schalter je Terminal, Grundwert aus. Migration 240.
- Ein Weg: Dialog der Ersatzteilliste und Formular im Reiter Bestand entfallen, sie
  öffnen die Seite. Die Schnittstelle `POST /api/v1/inventory/book` bleibt für
  Fremdsysteme, verlangt für Korrektur, Inventur und Umlagerung `inventory.correct`,
  prüft die Abteilung je Teil und Bezug und lehnt Minusbestand bei Entnahme ab.
- Rückgabe: Bezug auf offene oder in den letzten 90 Tagen abgeschlossene Vorgänge
  sowie Anlagen.
- Buchen verlangt `inventory.book` (bisher reichte auch `inventory.edit`),
  Korrektur `inventory.correct`; beides am Teil und am Bezug (Abteilung).

### 4.4 Paket 4 – Weitere Aktion-Seiten (0.82.98)

- **Zeit eintragen** (`/time/new`), **Rüstzeit melden** (`/setup/report`),
  **Störung melden** (`/faults/report`), **Scannen** (`/scan`) auf den Baustein
  Aktion.
- Terminal, Easy-Modus und PDH zeigen dieselbe Seite; nur Größe und Tasten
  passen sich an. Doppelte Eigenbauten entfallen.
- Rechte vorhanden (`timetracking`, `setup.*`, `faults.create`). Keine Migration.
- Tests: gleiche Tasten und Fehlertexte überall; Terminal ohne Tastatur bedienbar.
- Handbuch: Kapitel „Terminal“, „Rüstzeiten“, „Störungen“ angleichen.

### 4.5 Paket 5 – Vorlagen (0.82.99)

**Seite „Vorlagen“**, `GET /templates`, Bereich Wissen, Seitenaufbau Liste.
- Sammelansicht über Office-Vorlagen, Signaturen, Formblätter, Wartungs- und
  Checklisten-Vorlagen und Export-Vorlagen. Keine neue Tabelle: jede Zeile kommt
  aus ihrer Tabelle und wird mit dem Recht ihrer Art gefiltert.
- Filter-Reiter nach Art mit Anzahl; Spalten Name, Art, Kategorie, aktiv,
  Abteilung, „in N Plänen benutzt“, zuletzt geändert von/am.
- Öffnen führt zur heutigen Fachseite. „Vorlagen & Signaturen“ (`/m365`) wird
  ein Band der Seite; der Menüeintrag heißt danach „Vorlagen“.
- Abgleich- und Verbindungsvorlagen (`sync_templates`, `connection_templates`)
  kommen erst dazu, wenn 0.82.94 auf `main` ist, mit dem Recht ihrer Fachseite.
  Die Vorschau zeigt sie schon als Art „Abgleich“.
- **Wartungsvorlagen:** Suche, Nutzungszähler (`plan_count`), Duplizieren,
  Archivieren; Ersatzteile in der Vorlage vorbelegen (der Auftrag reserviert
  dann von selbst).
- Menüband: Gruppe *Vorlage*: Neu (Auswahl der Art), Öffnen, Duplizieren,
  Archivieren; Gruppe *Liste*: Exportieren, Spalten; Gruppe *Ansichten*: nach
  Art, nach Kategorie.

**Entfällt:** altes Checklisten-Modul `internal/modules/checklists`,
`/api/v1/checklists`, Seite `/checklists` (kein Menü, toter Link). Vorher
Datenprüfung; Daten werden in die Wartungsvorlagen übernommen (Frage 3).

**Rechte (neu):** Kategorie „Vorlagen“.
- `templates.view` „Vorlagen ansehen“ – an alle Rollen, denn das Menü
  „Vorlagen & Signaturen“ war bisher für alle sichtbar.
- `templates.admin` „Vorlagen endgültig löschen“ – an Rollen mit
  `m365.templates.manage` oder `system.manage_roles`.
- Fachrechte bleiben: Anlegen und Ändern je Art (`m365.templates.manage`,
  `maintenance.edit`, `export.write`).
- Offen (Frage 9): Wer löscht eine Wartungsvorlage endgültig – `templates.admin`
  oder wie bisher der Bereichsadministrator Wartung (`maintenance.admin`)? Wer
  bisher löschen durfte, behält es per Migration.

**Datenbank:** Migration für die Rechte, `archived_at` an den Wartungsvorlagen,
Tabelle für vorbelegte Ersatzteile, Entfernen der alten Checklisten-Tabellen.

**Tests:** jede Art nur mit ihrem Recht, Abteilungsfilter, Duplizieren mit
Punkten und Teilen, archivierte Vorlage nicht mehr in neuen Plänen.

**Handbuch:** Kapitel „Vorlagen“ neu; „Wartung“ ergänzen.

### 4.6 Paket 6 – Korrektur einheitlich (0.82.100)

- **Zeit:** `/time/{id}/edit-web`, `delete-web` und `/attendance/work/…` nutzen
  eine Funktion. Grund ist Pflicht, Verlauf in `attendance_history` (erweitert um
  Art „Zeit“). Der Verlauf erscheint im Detail der Zeitbuchung.
- **Material:**
  - **Umbuchen** bucht in einer Transaktion am Quellort ab und am Zielort zu,
    mit gemeinsamer Kennung.
  - **Storno** einer Fehlbuchung ist eine Gegenbuchung mit Verweis auf das
    Original. Nichts wird gelöscht.
- Menüband in Lagerbewegungen: Gruppe *Buchen*: Umbuchen, Stornieren.
- Menüband in Zeitbuchungen: Gruppe *Auswahl*: Korrigieren, Tätigkeit setzen,
  Kostenstelle setzen (auch für mehrere Zeilen), jeweils mit Grund.
- Storno einer Umlagerung nimmt beide Bewegungen zurück; eine Reservierung wird
  nicht storniert, sondern aufgehoben (`unreserve`).
- **Rechte:** Umbuchen `inventory.book`, Storno `inventory.correct` (Frage 4).
- **Datenbank:** Migration: `stock_movements.transfer_id`, `reversal_of`,
  `attendance_history` um die Art „Zeit“.
- **Tests:** Umbuchen atomar, Storno nur einmal je Buchung, Bestand stimmt danach,
  Grund Pflicht, Verlauf vollständig.
- **Handbuch:** „Fehlbuchung zurücknehmen“, „Zeit korrigieren“.

### 4.7 Paket 7 – Zuordnen und „wer und wann“ (0.82.101)

**Seite „Zuordnen“**, `GET /admin/gestaltung/zuordnen` (die vorhandenen Wege
`POST /admin/gestaltung/zuordnen` und `…/reset` werden erweitert, keine zweiten
Wege), Band im Bereich Verwaltung und unter Ansicht › Oberfläche, Recht
`system.ui_defaults`. Die Karte „Menü zuordnen“ auf der Gestaltungsseite
verweist danach hierher. Ein Fenster wie „Menüband anpassen“:
- Links alles, was es gibt: Seiten und Funktionen. Funktionen sind die
  Schnellstart-Tasten je Bereich; gespeichert wird in der vorhandenen
  Firmenvorgabe `defaults.quickstart` (0.82.83), nicht ein zweites Mal.
- Rechts die Bereiche mit ihren Bändern; je Seite die Spalte „Seitenaufbau“
  (Auswahl).
- Ziehen oder Pfeile, Tastatur; umbenennen, ordnen.
- Zurücksetzen je Eintrag, je Bereich oder alles.
- Die Bereichsreihenfolge der Firma zieht hierher; `/admin/gestaltung/areas`
  leitet um (Doppelung weg).
- Menüband: Gruppe *Zuordnen*: Hinzufügen, Entfernen, Nach oben, Nach unten,
  Umbenennen; Gruppe *Firmenvorgabe*: Speichern, Verwerfen, Zurücksetzen.

**Wer und wann:** ein Helfer für alle Firmenvorgaben (Zuordnung, Seitenaufbau,
Schnellstart, Startseite je Rolle, Bereichsreihenfolge, Dashboard, Leitstand).
Er merkt Benutzer-ID und Zeit; der Name wird beim Anzeigen gelesen. Jede Karte
zeigt „zuletzt geändert von … am …“.

**Rechte:** vorhanden. Keine Migration (`app_settings`, Schlüssel
`defaults.page_templates` neben `defaults.nav_assignment`). Rechte gehen vor:
eine Zuordnung gibt niemandem Zugriff.

**Tests:** Zuordnung wirkt in Bereichsleiste, Strg+K und Menüband; Zurücksetzen
je Ebene; wer/wann bei allen Vorgaben; Umbenennen eines Benutzers ändert die
Anzeige.

**Handbuch:** Kapitel „Gestaltung“, Skizze des Fensters.

### 4.8 Paket 8 – Danach (ab 0.82.102)

Jeweils eigene Korrekturversion, in dieser Reihenfolge:
- **Ressourcen buchen** und **Lizenzen** (Abschnitt 5, zu entscheiden).
- **Freigabe und Sperre der Zeiten:** neue Rechte `timetracking.approve` (je
  Abteilung) und `timetracking.admin`, an admin und manager; Migration (Frage 5).
- **Inventur** als Aktion-Seite; das Gate prüft dann `inventory.correct` statt
  `.book`. Wer bisher `.book` hatte, bekommt `.correct` per Migration.
- **Seitenaufbau Druck:** Etiketten, Kanban, Wartungsprotokoll.
- **Textbausteine:** Tabelle `text_snippets`, Recht `templates.edit`, Einfügen
  in Kommentar, Maßnahme, Mail.
- Später: Buchen in der App; eine laufende Zeit statt `time_entries` und
  `work_sessions`.

## 5. Thema 2: Ressourcen buchen und Lizenzen – zu entscheiden

Im Bestand gibt es nichts davon. `part_reservations` reserviert nur Ersatzteile.
`it_assets` kennt nur Garantie, Kaufdatum und Person. Der folgende Vorschlag ist
schlank und **wartet auf die Entscheidung des Anwenders** (Fragen 7 und 8).

### 5.1 Ressourcen buchen

**Was:** Räume, Fahrzeuge, Geräte und Messmittel für einen Zeitraum reservieren.
- Eine Ressource ist ein eigener Eintrag mit Art, Name, Abteilung und optional
  einem Verweis auf einen Infrastruktur-Knoten oder ein IT-Asset.
- Messmittel tragen das nächste Prüfdatum. Nach dem Datum lässt es sich nicht
  mehr buchen.

**Seite „Ressourcen buchen“**, `GET /resources`, Bereich Planung, Seitenaufbau
Planung.
- Links die Ressourcen nach Art, rechts der Kalender (Tag/Woche/Monat).
- Freie Zeit ziehen → Buchung mit Zweck und optional Vorgang.
- Konfliktprüfung: zwei Buchungen derselben Ressource dürfen sich nicht
  überschneiden. Geprüft wird in der Datenbank (Ausschluss-Bedingung über den
  Zeitraum, nur für nicht stornierte Buchungen; braucht die Erweiterung
  `btree_gist` – vorher auf allen Servern prüfen), nicht nur im Browser.
- Rückgabe mit Vermerk, z. B. „Schaden“ oder „Tank leer“.
- Menüband: Gruppe *Kalender*: Heute, Tag, Woche, Monat; Gruppe *Buchung*:
  Neu, Verschieben, Stornieren, Zurückgeben; Gruppe *Ressource*: Neu, Bearbeiten.
- Neu-anlegen-Assistent bekommt die Art „Ressource buchen“.

**Rechte (neu)**, Kategorie „Ressourcen“, je Abteilung:
- `resources.view` „Ressourcen und Buchungen ansehen“ – alle Rollen.
- `resources.book` „Ressourcen buchen“ – alle Rollen außer Gast und Terminal.
- `resources.edit` „Ressourcen anlegen und ändern“ – admin, manager.
- `resources.admin` „Bereichsadministrator Ressourcen“ (endgültig löschen) – admin.

**Datenbank:** Migration mit `resources` und `resource_bookings` (Zeitraum,
Person, Zweck, Zustand, `pdh_uuid_v7()`).

**Handbuch und Tests:** Kapitel „Ressourcen buchen“ (in `helpChapterIDs`),
Tests für Überschneidung in der Datenbank, gesperrte Messmittel, Rechte je
Abteilung.

**Später:** Abgleich mit M365-Kalender (Tabellen `microsoft_calendar_*` gibt es).

### 5.2 Lizenzen

**Was:** Software-Lizenzen an IT-Assets und Personen. Ein PDH-Lizenzschlüssel
ist **nicht** gemeint (dazu Frage 8).

**Seite „Lizenzen“**, `GET /it/licenses`, Bereich Anlagen (IT), Seitenaufbau
Liste.
- Je Lizenz: Produkt, Hersteller (aus dem Herstellerstamm), Art (je Gerät, je
  Person, Firma), Plätze, gültig von–bis, Kosten, Kostenstelle, Abteilung (für
  `hasPermRec`), Schlüssel.
- Der Schlüssel wird verschlüsselt gespeichert und nur mit Bearbeiten-Recht
  angezeigt.
- Zuweisen an IT-Assets oder Personen. Pille „5/5 belegt“; bei Überbelegung rot.
- Filter-Reiter: Alle, Läuft bald ab, Abgelaufen, Überbelegt.
- Erinnerung 60, 30 und 7 Tage vor Ablauf an die Empfänger der IT-Alarme.
- Detail daneben: Zuweisungen, Verlauf, Dokumente. Am IT-Asset ein Reiter
  „Lizenzen“.
- Menüband: Gruppe *Lizenz*: Neu, Öffnen, Verlängern; Gruppe *Zuweisung*:
  Zuweisen, Entziehen; Gruppe *Liste*: Exportieren, Spalten.

**Rechte (neu)**, Kategorie „IT“:
- `it.licenses.view` – Rollen mit `it.view`.
- `it.licenses.edit` – Rollen mit `it.edit`.
- Endgültig löschen: `it.admin` (vorhanden).

**Datenbank:** Migration mit `software_licenses` und
`software_license_assignments`.

**Handbuch und Tests:** Kapitel „Lizenzen“ (in `helpChapterIDs`), Neu-anlegen-
Assistent mit Art „Lizenz“; Tests für Überbelegung, Schlüssel nur mit
`it.licenses.edit`, Erinnerungen.

## 6. Fragen an den Anwender

1. **Ersetzt „Material buchen“ alle heutigen Wege** (Dialog der Liste, Reiter
   Bestand, QR-Seite)? *Empfehlung:* ja, ein Weg. Assistent und Board behalten
   ihren Ablauf und nutzen denselben Baustein.
2. **Nutzt das Terminal dieselben Aktion-Seiten** mit großen Flächen, und bekommt
   die Terminal-Rolle `inventory.book`? *Empfehlung:* ja zu beidem.
3. **Darf das alte Checklisten-Modul** (`/checklists`, `maintenance_checklists`)
   nach einer Datenprüfung entfallen? *Empfehlung:* ja, Daten vorher übernehmen.
4. **Eigenes Recht für Umbuchen oder Storno?** *Empfehlung:* Umbuchen mit
   `inventory.book`, Storno nur mit `inventory.correct`. Kein neues Recht.
5. **Freigabe der Zeiten jetzt oder später?** Wer gibt frei, gibt es einen
   Monatsabschluss, darf Freigegebenes noch geändert werden? *Empfehlung:*
   später (Paket 8). Jetzt nur Liste und Korrektur mit Grund.
6. **Wie weit geht das Zuordnen?** Dürfen Bänder und Funktionen frei verschoben
   werden, und soll ein Verlauf der Firmenvorgaben gespeichert werden?
   *Empfehlung:* jetzt Menüeinträge, Bänder, der Seitenaufbau je Seite und die
   Schnellstart-Tasten je Bereich (vorhandene Vorgabe, so zeigt es die
   Vorschau). Einzelne Tasten des Menübands frei verschieben: später. „Wer und
   wann“ überall, ohne Verlauf.
7. **Ressourcen buchen:** Welche Arten sind buchbar (Räume, Fahrzeuge, Geräte,
   Messmittel)? Braucht eine Buchung eine Freigabe? *Empfehlung:* die vier Arten,
   ohne Freigabe; Konflikte prüft das PDH.
8. **Lizenzen:** Software-Lizenzen an IT-Assets, oder ein Lizenzschlüssel für das
   PDH selbst (Zusatzfunktionen, „Buy Me a Coffee“)? *Empfehlung:*
   Software-Lizenzen. Eine PDH-Lizenz ließe sich unter AGPL nicht durchsetzen und
   wäre höchstens eine Anerkennung für Unterstützer, als eigenes Paket.
9. **Wer löscht Vorlagen endgültig?** `templates.admin` für alle Arten oder der
   Bereichsadministrator der Fachseite (z. B. `maintenance.admin` für
   Wartungsvorlagen)? *Empfehlung:* der Bereichsadministrator der Fachseite;
   `templates.admin` nur für Arten ohne eigenen Bereich (Office, Signaturen).
10. **Lagerbewegungen ohne Anlage und Vorgang** (Zugang, Umlagerung, Inventur):
    wer sieht sie? *Empfehlung:* jeder mit `inventory.view` überall; mit dem
    Recht nur in einer Abteilung nur Bewegungen mit Bezug in dieser Abteilung.
11. **Nachtragen beim Material:** welches Recht, wie weit zurück?
    *Empfehlung:* mit `inventory.book` bis 7 Tage zurück, älter nur mit
    `inventory.correct`; Grund immer Pflicht.

## 7. Vorschau

Die klickbare Vorschau 0.90.0 bekommt diese neuen Seiten, im Stil der Vorschau
(Fiori/Fluent, hell/dunkel, Handy):

| Seite in der Vorschau | Bereich / Ort | Seitenaufbau | Paket |
|---|---|---|---|
| **Material buchen** | Material | Aktion | 3 |
| **Lagerbewegungen** | Material | Liste | 2, 6 |
| **Zeitbuchungen** | Planung (Band auch in Start) | Liste | 2, 6 |
| **Vorlagen** | Wissen | Liste | 5 |
| **Seitenaufbau** | Verwaltung, dazu Ansicht › Oberfläche | Liste | 1 |
| **Zuordnen** | Verwaltung, dazu Ansicht › Oberfläche | Tabelle/Zuordnung | 7 |
| **Ressourcen buchen** | Planung | Planung | 8 (zu entscheiden) |
| **Lizenzen** | Anlagen (IT) | Liste | 8 (zu entscheiden) |

Die beiden Seiten aus Thema 2 tragen in der Vorschau einen Hinweis „Vorschlag –
noch zu entscheiden“. Nach der Bestätigung entsteht je Paket ein Bauplan unter
`docs/superpowers/plans/`.
