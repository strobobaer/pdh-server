# Entwurf: Abgleich mit Nachschlagetabellen – Störung oder Ticket aus mehreren Tabellen

Stand 26.11.2026 · Wunsch des Anwenders: „Ich habe in einer SQL-Datenbank 4 Tabellen,
die zur Störungsfeststellung sind: eine Tabelle Fault gibt die Fehlermeldung an, eine
gibt die Anlage an verknüpft mit einer Zahl, eine den Anlagenteil verknüpft mit einer
Zahl, eine den Stillstandsgrund wiederum verknüpft mit einer Zahl, eine die Kommentare
verknüpft mit der Störungsnummer. Wie kann ich diese Daten verwenden, um eine Störung
oder ein Ticket auszulösen?“ – Ergänzung: „Störung, wenn Tabellenwert true oder false
ist. Art der Störung (elektrisch, mechanisch, Rüstzeiten, Reinigung …) wird auch per
Tabelle eingelesen, verknüpft als Zahl. Meldender wird als Text in Fault angegeben,
der soll dann als Meldender eingetragen werden.“

Entschieden (26.11.2026): Ziel **je nach Wert**; Anlagen über **Liste mit Vorschlag**;
Stillstandsgrund als **Stillstandsgrund des PDH**; **Kommentare einlesen**. Mit
„Vorschlag“ markierte Punkte hat Claude festgelegt.

## 1. Heute (Abgleich, `internal/modules/extsync`)

- Ein Profil liest **eine** Tabelle (Schlüssel, Änderungsspalte – seit 0.82.70 auch
  `datetimeoffset`) und legt Tickets **oder** Störungen an.
- Zuordenbar: Titel, Beschreibung, Priorität/Schweregrad, Status, Fällig am, Lösung,
  Ursache; je Feld Richtung, fester Wert, Übersetzung fester Werte.
- Die Kommentartabelle wird nur **beschrieben** (Kommentare aus dem PDH hinaus).
- Es fehlen: Zahlen in Texte auflösen, Anlage, Kategorie, Stillstandsgrund,
  Meldender, Ziel je Zeile, Kommentare herein. Sichten (Views) nimmt der Abgleich
  nicht an.

## 2. Beispiel des Anwenders

| Fremdtabelle | Inhalt | Verbindung |
|---|---|---|
| `Fault` (Quelle) | Fehlermeldung, Meldender (Text), Ja/Nein-Spalte „Störung“, Zahlen für Anlage, Anlagenteil, Stillstandsgrund, Art | Schlüssel = Störungsnummer |
| Anlagen | Nummer → Name | `Fault.<Anlage>` |
| Anlagenteile | Nummer → Name | `Fault.<Anlagenteil>` |
| Stillstandsgründe | Nummer → Text | `Fault.<Grund>` |
| Arten | Nummer → Text (elektrisch, mechanisch, Rüstzeiten, Reinigung …) | `Fault.<Art>` |
| Kommentare | Text, Verfasser, Zeit | `Kommentar.<Störungsnummer>` = Schlüssel von `Fault` |

Die echten Spaltennamen liefert der Anwender (Vorlage „Spalten einer Tabelle“).

## 3. Was gebaut wird

### 3.1 Nachschlagetabellen

- Im Schritt **1 Quelle** neu: **„Nachschlagen“** – je Zahlenspalte der Quelle eine
  Nachschlagetabelle: Tabelle, Spalte mit der Nummer, Spalte mit dem Text (Auswahl aus
  der Datenbank, wie bei der Quelle). Höchstens 8 je Profil (*Vorschlag*).
- Beim Einlesen löst das PDH die Zahl auf (eine Abfrage je Nachschlagetabelle und
  Seite, nicht je Zeile). Der Text steht danach wie eine eigene Spalte zur Verfügung,
  z. B. `Anlage.Name` – für Titel, Beschreibung und die Zuordnungslisten.
- Unbekannte Nummer: Feld bleibt leer, die Zeile kommt trotzdem; Hinweis im Lauf.
- Nur lesend; geschrieben wird weiter nur in die Quelle (und Kommentare).

### 3.2 Ziel je Zeile: Störung oder Ticket

- Anwender 26.11.2026: „Störung oder Ticket wird anhand des Grundes und der
  True/False-Markierung erkannt, es sollen Mehrfachauswahlen möglich sein, als
  boolesche Verknüpfung.“
- Im Schritt **2 Ziel** neu: **„Je nach Regel“** – eine **Störungsregel** aus
  Bedingungen; trifft sie zu, wird die Zeile eine **Störung**, sonst ein **Ticket**.
  - Eine Bedingung: Spalte der Quelle oder einer Nachschlagetabelle (z. B. `IstStoerung`,
    `lk.Grund`), Prüfung **ist wahr / ist falsch / ist eins von {…} / ist keins von {…}
    / ist leer / ist nicht leer**. Bei „eins von“ **Mehrfachauswahl** der Werte – aus
    den vorhandenen Werten der Spalte bzw. den Texten der Nachschlagetabelle (z. B.
    alle Stillstandsgründe), Eingabe von Hand möglich.
  - Verknüpfung: Bedingungen einer **Gruppe** mit **UND**, Gruppen untereinander mit
    **ODER** (z. B. „IstStoerung ist wahr UND Grund ist eins von {Ölmangel,
    Werkzeugbruch}“ ODER „Art ist eins von {elektrisch}“). Das deckt jede boolesche
    Verknüpfung ab, ohne Klammern eingeben zu müssen; die Regel steht zusätzlich als
    Satz lesbar darunter.
  - Wahr/falsch versteht 1/0, true/false, ja/nein, wahr/falsch (ohne Groß/Klein).
  - Gespeichert als `target_rule JSONB` am Profil (ersetzt `target_column` und
    `target_fault_value` aus dem ersten Plan).
  - Der Trockenlauf zeigt je Zeile, welche Gruppe zugetroffen hat.
- Ein Profil, zwei Feldsätze: Zuordnungen für Störung und Ticket getrennt, wo die
  Felder abweichen (Schweregrad ↔ Priorität, Status-Werte); gemeinsame Felder einmal.
- **Wechselt** der Wert später (aus Ticket wird Störung): das PDH legt nichts doppelt
  an, sondern meldet es am vorhandenen Vorgang („im Fremdsystem jetzt Störung“) und
  verknüpft auf Wunsch eine neue Störung mit dem Ticket (*Vorschlag, Frage A*).

### 3.3 Anlage und Anlagenteil

- Neues Zielfeld **„Anlage“**. Quelle ist die Anlagennummer (bzw. ihr Text aus 3.1).
- **Zuordnungsliste** (entschieden): Fremd-Nummer → PDH-Anlage, einmal einrichten.
  Das PDH schlägt nach dem Namen vor (gleicher oder ähnlicher Name, Pfad sichtbar),
  der Anwender bestätigt oder wählt. Neue, noch nicht zugeordnete Nummern erscheinen
  als „nicht zugeordnet“ in einer Liste am Profil; die Meldung kommt trotzdem, ohne
  Anlage (*Vorschlag*).
- **Anlagenteil**: zweite Liste Fremd-Nummer → Unteranlage; ist sie zugeordnet,
  hängt die Meldung an der Unteranlage, sonst an der Anlage (*Vorschlag*).
- Rechte: Die Liste pflegt, wer den Abgleich bearbeiten darf (`sync.edit`); als Ziel
  kommen nur Anlagen in Frage, die diese Person bearbeiten darf.

### 3.4 Art der Störung → Kategorie

- Neues Zielfeld **„Kategorie“** (vorhandene Kategorien des PDH, `categories`).
- Zuordnungsliste Fremd-Nummer (Art) → Kategorie, mit Vorschlag nach Namen; fehlt eine
  Kategorie, kann sie dort gleich angelegt werden (Recht der Kategorien-Pflege).
- „Rüstzeiten“ und „Reinigung“ werden so zunächst Kategorien einer Störung bzw.
  eines Tickets. Ob eine Art statt einer Störung eine **Rüstzeit** im PDH anlegen
  soll, ist *Frage B*.

### 3.5 Stillstandsgrund

- Zuordnungsliste Fremd-Nummer → Grund aus dem Katalog des PDH (`downtime_reasons`),
  mit Vorschlag nach Namen.
- Anwender 26.11.2026: „Der Stillstand wird erfasst mit Grund und Zeiten in der
  bisherigen Stillstandserfassung der Anlage.“ – Neue Zielfelder **Stillstand Beginn**
  und **Stillstand Ende** (Zeitspalten der Quelle, auch `datetimeoffset`). Ein Eintrag
  in `downtimes` an der Anlage mit Grund, Beginn und Ende; ändert sich das Ende im
  Fremdsystem, wird derselbe Eintrag nachgeführt (nicht doppelt). Ohne Beginn kein
  Eintrag; ohne Ende bleibt der Stillstand offen.
- Anwender 26.11.2026: „Stillstandsgrund ist auch keine Störung, wird nur erfasst.“ –
  Der Grund entscheidet **nicht** über Störung oder Ticket (das tut allein die
  Ja/Nein-Spalte, 3.2). Er wird nur **erfasst**: als Eintrag in der
  Stillstandserfassung des PDH (`downtimes`) an der Anlage, verknüpft mit der Meldung
  (Lesart von Claude; Alternative wäre nur Text an der Meldung). Ohne zugeordnete
  Anlage kein Stillstandseintrag (`downtimes.infrastructure_id` ist Pflicht), dann
  nur als Text in der Beschreibung.

### 3.6 Meldender

- Neues Zielfeld **„Gemeldet von“** aus der Textspalte in `Fault`.
- Passt der Text zu genau einem PDH-Benutzer (Vor- und Nachname, Benutzername oder
  Personalnummer), wird er als Meldender eingetragen; sonst steht der Text als
  **externer Meldender** am Vorgang („Max Muster (aus cybernetics)“). Dafür
  bekommen Störungen und Tickets das Feld `reporter_name` (Migration) –
  *Vorschlag*. Benachrichtigungen an den Meldenden nur bei erkanntem Benutzer.

### 3.7 Kommentare einlesen

- Die Kommentartabelle (Tabelle, Spalte Störungsnummer, Text, Verfasser, Zeit) wird
  zusätzlich **gelesen**: Anwender 26.11.2026: „Dann schreibe die Kommentare weiterhin
  in die Anlage.“ – Eingelesene Kommentare werden wie heute Kommentare zu Störungen
  als **Kommentar an der Anlage** gespeichert (`infrastructure_comments` mit Verweis
  auf die Störung bzw. das Ticket), mit Verfasser und Zeit aus dem Fremdsystem; jeder
  Kommentar genau einmal (Schlüssel des Kommentars bzw. Prüfwert aus Text und Zeit).
  Ohne zugeordnete Anlage: Kommentar am Vorgang selbst (Ticket-Kommentar) bzw. erst,
  wenn die Anlage zugeordnet ist (Vorschlag).
- Zurückschreiben bleibt wie heute (Schalter „Schreiben erlaubt“). Kommentare, die
  das PDH selbst hinausgeschrieben hat, kommen nicht doppelt herein.

### 3.8 Vorlage

- „**Störmeldung mit Anlage, Anlagenteil, Grund, Art und Kommentaren**“: Beim Anlegen
  des Profils wählbar; sie legt die Nachschlagetabellen, Zielfelder und Listen an,
  der Anwender wählt nur noch Tabellen und Spalten aus.

## 3.9 Tempo (Anwender 26.11.2026: „der Datenimport muss auch schnell durchgehen“)

Regeln:

- **Keine Abfrage je Zeile ins Fremdsystem.** Nachschlagetabellen werden je Lauf
  einmal ganz gelesen, wenn sie klein sind (bis 20 000 Zeilen), sonst je Seite mit
  einer Abfrage für alle Nummern der Seite (`WHERE Nr IN (…)`). Kommentare je Seite
  mit einer Abfrage für alle Störungsnummern der Seite.
- **Zuordnungslisten, Benutzer und Kategorien** liegen je Lauf im Speicher.
- **Im PDH je Seite statt je Zeile:** die Verknüpfungen (`sync_links`) einer Seite mit
  einer Abfrage lesen; Anlegen und Ändern einer Seite in einer Transaktion.
- **Nach dem Erstimport** (Anwender 26.11.2026: „er muss nur immer die neuesten 200
  Zeilen lesen nach dem Erstimport“): Ein Folgelauf liest nur Zeilen nach dem
  gemerkten Stand der Änderungsspalte, **eine Seite mit höchstens 200 Zeilen**; eine
  weitere Seite nur, wenn wirklich mehr geändert wurde (sonst gingen bei mehr als 200
  Änderungen zwischen zwei Läufen Zeilen verloren). Nachschlagen und Kommentare
  gelten dann auch nur für diese Zeilen.
- Gebaut wird der Code von **Codex**, eingesetzt, getestet und geprüft von Claude
  (Anwender 26.11.2026: „Codex schreibt, Claude setzt ein“).
- Über VPN oder Datennetz gilt wie heute eigener Takt und eigene Zeitgrenze.

Ziele (gemessen im Labor mit 10 000 Zeilen in `Fault`, 5 Nachschlagetabellen und
20 000 Kommentaren, Labor-SQL-Server auf demselben Rechner):

- **Erstlauf** 10 000 Zeilen in **unter 60 Sekunden**.
- **Folgelauf** mit 20 geänderten Zeilen in **unter 2 Sekunden**.
- Der **Trockenlauf** einer Seite (200 Zeilen) in unter 3 Sekunden.

Die Messung liegt als Test bei (`-tags perf`, nicht im normalen Lauf) und steht mit
den Werten im Bericht des Pakets.

## 4. Test und Betrieb

- Der vorhandene **Trockenlauf** zeigt je Zeile: Störung/Ticket, aufgelöste Texte,
  Anlage (oder „nicht zugeordnet“), Kategorie, Grund, Meldender, Kommentare.
- Labor: Tabellen nach dem Muster des Anwenders im Labor-SQL-Server
  (`deploy/lab/mssql/seed.sql`), Integrationstests für jeden Schritt.
- Keine neuen Rechte (Abgleich: `sync.view`/`sync.edit`); Migration für die Listen,
  Nachschlagetabellen und `reporter_name`.

## 5. Schnitt (Vorschlag)

1. Nachschlagen + Ziel je Zeile + Meldender (3.1, 3.2, 3.6).
2. Anlage/Anlagenteil, Kategorie, Stillstandsgrund mit Zuordnungslisten (3.3–3.5).
3. Kommentare einlesen und Vorlage (3.7, 3.8).

## 6. Entscheidungen (Anwender 26.11.2026: „Ok der Datenimport muss auch schnell
durchgehen“ – die Vorschläge gelten)

- **A.** Wechselt der Ja/Nein-Wert später: nur am vorhandenen Vorgang melden, nicht
  umwandeln.
- **B.** Die Art (auch „Rüstzeiten“, „Reinigung“) wird eine Kategorie; keine Rüstzeit.
- **C.** Meldender ohne passenden Benutzer: externer Name (`reporter_name`).
- **D.** Reihenfolge der drei Teile wie in 5.
- Dazu Tempo nach 3.9.
- Offen: die echten Spaltennamen der fünf Tabellen (vom Anwender erbeten).
