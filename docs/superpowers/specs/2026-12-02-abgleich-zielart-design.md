# Abgleich: Zielart je Zeile, rückwirkend umstellen, Beendigung aus dem Fremdsystem, Zuständigkeit nach Kategorie (Entwurf, 02.12.2026)

Version **0.82.101** (Anwender 02.12.2026: „Direkt nach 0.82.100“; danach 0.82.102 Archiv
und Zurückholen, 0.82.103 Umbuchen und Inventur). Bestand:
`docs/superpowers/notes/2026-12-02-abgleich-zielart-bestand.md`. Ersetzt die offenen Fragen
A (Wechsel Ticket↔Störung) und B (Rüstzeit als Ziel) aus
`docs/superpowers/specs/2026-11-26-abgleich-nachschlagen-design.md`.

## Ausgangslage (Anwender)

„Beim Import muss eine Logik einbaubar sein … wenn ein oder/und zwei + xx
Tabelleneinträge ein gewisses Etwas anzeigen, ist es eine Störung, andernfalls ein
Ticket bzw. eine Rüstzeit oder … Das muss rückwirkend auf alle importierten dieses Typs
wirken, ohne deren Status zu ändern, nur die Art. Auch muss die Beendigung eines
Vorgangs aus dem Fremdsystem erfasst werden, z. B. durch ein Datum … das setzt den
Status fertig, ohne Materialbuchung, Zeit wird nicht erfasst. Gilt rückwirkend.“ –
„Es kommt aus dem Fremdsystem auch eine Zuordnung zu Elektro oder Mechanisch als
Kategorie; das soll die richtige Gruppe, Abteilung, Person informieren bzw. als
Verantwortlichen setzen.“ – „Momentan kann ich rückwirkend keine Anpassung mehr
vornehmen; einmal importierte Daten bleiben und neue werden nur einem Ticket
zugewiesen.“

Heute: nur Ticket/Störung, eine Ja/Nein-Regel; „Ziel je Zeile“ gesperrt, sobald ein
Profil Verknüpfungen hat; verknüpfte Vorgänge behalten ihre Art; Beendigung nur über den
Status mit Abschlusszeit „jetzt“; Kategorie setzt keine Zuständigkeit.

## Entscheidungen des Anwenders (02.12.2026)

1. **Zielarten:** Störung, Ticket, **Rüstzeit**, **Stillstand** und **Ordnung &
   Sauberkeit** – letztere „wie eine Rüstzeit zu behandeln, doch separat auszuwerten“.
2. **Regeln:** Regel-Liste, **die erste passende gilt**, sonst die Vorgabe-Art.
3. **Rückwirkend umstellen:** umwandeln und alles mitnehmen (neuer Vorgang der neuen
   Art, Inhalte ziehen mit, Status sinngemäß gleich, alte Adresse leitet weiter, Vorschau
   vor dem Start, still ohne Benachrichtigungen).
4. **Zuständigkeit nach Kategorie:** **beides** – an der Kategorie selbst (gilt für alle
   Wege) und in der Zuordnungsliste des Abgleich-Profils (gilt für diesen Import).

## 1. Regel-Liste im Reiter „Ziel“

- „Ziel je Zeile“ wird zu einer **Liste von Regeln**: je Regel Bedingungen wie heute
  (Gruppen mit UND, untereinander ODER; Prüfungen wahr, falsch, eins von, keins von,
  leer, nicht leer; Spalten auch aus Nachschlagetabellen) und **eine Zielart**. Die erste
  passende Regel gilt; passt keine, gilt die **Vorgabe-Art** des Profils (z. B. Ticket).
  Reihenfolge per Ziehen und Pfeiltasten. Vorschau „Diese Zeile wäre …“ mit Beispielwerten
  aus der Quelle (vorhandenes `/sync/{id}/rule-values`).
- Die alte Ja/Nein-Regel wird beim Update zu einer Liste mit einer Regel „→ Störung“ und
  Vorgabe „Ticket“ – kein Verhalten ändert sich.
- **Sperre fällt:** „Ziel je Zeile“ lässt sich auch mit bestehenden Verknüpfungen
  einschalten und ändern; was das für die alten Vorgänge bedeutet, regelt Abschnitt 3.
- Zielarten und Pflichtangaben:
  - **Störung, Ticket:** wie heute.
  - **Rüstzeit:** Anlage (Zuordnungsliste), **Rüstgrund** (neue Zuordnungsliste auf den
    Katalog `setup_reasons`), **Beginn**, optional Ende/Dauer. Fehlt etwas, wird die
    Zeile nicht angelegt, sondern mit Grund vermerkt (wie beim Stillstand 0.82.81).
    Läuft an der Anlage schon eine Rüstzeit: Vermerk, nachgeholt beim nächsten Lauf.
  - **Ordnung & Sauberkeit:** wie Rüstzeit (Anlage, Beginn, Ende), aber als **eigene
    Art** im Datensatz (`kind`), mit eigener Auswertung und eigenem Filter; zählt nicht in
    die Rüstzeit-Auswertung und löst keine „Störung durch Rüsten“ aus. (Vorschlag:
    gleiche Tabelle `setup_times` mit Spalte `kind` `setup|clean`; Rüstgrund optional.)
  - **Stillstand:** Anlage, Beginn, optional Ende/Grund (Zuordnungsliste
    Stillstandsgrund aus 0.82.74) als eigener Eintrag in `downtimes` (Herkunft „sync“),
    ohne Störung.
- Datenbank: `sync_links.ref_type` um `setup`, `downtime` erweitern (Rüstzeit und Ordnung &
  Sauberkeit teilen `setup` mit `kind`), Auslöser und Warteliste entsprechend; Herkunft
  `origin` an Rüstzeiten um „sync“ erweitern.

## 2. Beendigung aus dem Fremdsystem

- Neues Zielfeld **„Beendet am“** (Datum/Uhrzeit aus einer Spalte des Fremdsystems) für
  alle Zielarten.
- Ist es gesetzt: Vorgang wird **fertig** (Störung/Ticket: erledigt; Rüstzeit, Ordnung &
  Sauberkeit, Stillstand: Ende = dieses Datum), **Abschlusszeit = das Datum aus dem
  Fremdsystem** (nicht „jetzt“), **ohne Materialbuchung, ohne Zeitbuchung, ohne
  Pflichtprüfung**, Lösungstext „Im Fremdsystem erledigt“ (wenn leer). Reservierte Teile
  werden nicht verbraucht, sondern freigegeben (Vorschlag – siehe Frage 1).
- Wird das Datum im Fremdsystem wieder leer oder geändert: **Vorschlag:** geändertes Datum
  wird übernommen; leer wird nur vermerkt, der Vorgang bleibt fertig (Wiederöffnen erst mit
  0.82.102 über „Zurückholen“) – siehe Frage 2.
- Der bisherige Weg über den Status bleibt; gibt es beides, gewinnt „Beendet am“ für die
  Zeit.

## 3. Rückwirkend anwenden

- Im Reiter „Ziel“ und „Felder“ die Taste **„Auf alle bisherigen Importe anwenden“**
  (Recht `sync.run` in der Abteilung des Profils). Zuerst eine **Vorschau**: „X werden zu
  Störungen, Y zu Rüstzeiten, Z bleiben; W bekommen ein Beendigungsdatum; V bekommen eine
  neue Zuständigkeit“ – mit Liste zum Aufklappen.
- Ausführen: alle Zeilen des Profils werden neu gelesen (Änderungsmarken geleert, Muster
  Zeitzonenwechsel), **still** (`pdh.sync_silent`: keine „Neu für dich“, keine
  Änderungshinweise), als Lauf mit Fortschritt in der Statusleiste und Ergebnis im
  Protokoll des Profils. Gilt nur für Zeilen, die die Quelle noch liefert (außerhalb des
  Zeitfensters: Hinweis „nicht mehr in der Quelle – unverändert“).
- **Umwandeln einer Art** (z. B. Ticket → Störung):
  - neuer Vorgang der neuen Art (neue Nummer) in einer Transaktion; übernommen werden
    Titel, Beschreibung, Anlage, Kategorien, Feldwerte (gleiche Feldsätze; sonst als
    Kommentar „Feldwerte aus Ticket …“), Kommentare, Historie (mit Eintrag „aus Ticket
    T-1234 umgestellt“), Anhänge, Zeiten, Maßnahmen, Teile/Reservierungen, Verknüpfungen,
    abgeleitete Einträge (Stillstand, Rüstzeit, verknüpftes Ticket);
  - **Status sinngemäß gleich** (offen ↔ erkannt, in Arbeit, wartet, erledigt);
    Zuständigkeit, Termin, Ersteller bleiben;
  - der alte Vorgang wird entfernt, seine Adresse leitet auf den neuen weiter (Tabelle
    `record_moved(old_type, old_id, new_type, new_id)`), Suche und Lesezeichen finden ihn;
  - in Arten ohne passende Felder (Ticket → Rüstzeit): nur, wenn die Pflichtangaben aus
    der Quelle vorliegen; sonst bleibt der Vorgang und wird im Ergebnis gelistet.
- Danach läuft der normale Abgleich mit der neuen Art weiter.

## 4. Zuständigkeit nach Kategorie

- **An der Kategorie** (Seite Kategorien): neu je Kategorie optional *zugewiesene Gruppe*,
  *zugewiesene Person*, *Verantwortliche*. Gilt beim Anlegen auf jedem Weg (PDH, App,
  Terminal, Abgleich), wenn der Vorgang diese Kategorie bekommt und die Felder noch leer
  sind. Recht: wer Kategorien verwaltet; Personen/Gruppen nur aus Abteilungen, in denen
  man das Bearbeiten-Recht der Art hat.
- **In der Zuordnungsliste „Kategorie“ des Abgleich-Profils:** je Eintrag zusätzlich
  Gruppe/Person/Verantwortliche; **überschreibt** die Vorgabe der Kategorie für diesen
  Import.
- Reihenfolge: ausdrücklich im Fremdsystem gesetzte Person (falls zugeordnet) → Zuordnungs-
  liste des Profils → Kategorie → Anlagenverantwortlicher (wie heute) → Broker der Art.
- Benachrichtigung wie bei normalem Anlegen („Neu für dich“ an Gruppe/Person); beim
  rückwirkenden Anwenden still.

## 5. Rechte, Daten, Tests

- Kein neues Recht nötig (Abgleich: `sync.edit` einrichten, `sync.run` anwenden;
  Kategorien: bestehendes Recht der Kategorienverwaltung) – im Plan prüfen.
- Migration: Regel-Liste (`row_target_rules jsonb` + Vorgabe-Art), `sync_links.ref_type`
  erweitert, `setup_times.kind`, `setup_times.origin` + „sync“, Zielfeld „Beendet am“,
  Zuordnungsliste Rüstgrund, Zuständigkeit an `categories` und `sync_map_entries`,
  `record_moved`.
- Tests: Regel-Liste (erste passt, Vorgabe, alte Regel umgewandelt), jede Zielart mit
  fehlenden Pflichtangaben, Beendigung mit Fremddatum ohne Material/Zeit, rückwirkendes
  Umwandeln mit allen mitgezogenen Teilen und Weiterleitung, Vorschau = Ausführung,
  Stille, Zuständigkeit in der Reihenfolge, Abteilungsrechte, Spiegel (kein Lauf).
- Handbuch (Kapitel Abgleich), CHANGELOG, Übersetzungen.

## 6. Entscheidungen zu den offenen Fragen (Anwender 02.12.2026)

1. Reservierte Teile beim Beenden aus dem Fremdsystem: **freigeben**, nichts als
   verbraucht buchen.
2. „Beendet am“ wird im Fremdsystem wieder leer: **wieder öffnen** – der Vorgang geht auf
   den vorigen offenen Status zurück (Historie: „im Fremdsystem wieder geöffnet“; Rüstzeit,
   Ordnung & Sauberkeit, Stillstand: Ende wird geleert, nur wenn es aus dem Abgleich kam).
   Abschnitt 2 gilt mit dieser Änderung.
3. Ordnung & Sauberkeit: **nur Auswertung**, keine Höchstdauer, keine Störung.
4. Umwandeln: alter Vorgang wird **entfernt mit Weiterleitung**.

## 7. Kommentare aus der zweiten Tabelle: Kommentar, Maßnahme oder Ursache (Anwender 02.12.2026)

Wunsch: „Beim Abgleich sollen auch Kommentare in Maßnahmen und Ursache eingetragen werden;
diese befinden sich in einer zweiten Tabelle, die per Fault-ID verknüpft ist, mit Angabe
des Benutzers und des Zeitpunkts des Kommentars.“ Entschieden: **eine Regel je Spalte**
(zuerst „Kommentar + Maßnahme“ gewählt, vom Anwender berichtigt: „sorry falsch, eine Regel“).

- Im Reiter „Kommentare“ des Profils eine **Regel-Liste** auf Spalten der Kommentartabelle
  (gleicher Baustein wie die Zielart, Abschnitt 1: Bedingungen mit UND/ODER, erste passende
  Regel gilt), Ziel je Regel: **Maßnahme**, **Ursache** oder **Kommentar**; passt keine,
  gilt die Vorgabe **Kommentar**. Beispiel: Spalte „Art“ = „M“ → Maßnahme, „U“ → Ursache.
- **Maßnahme:** Eintrag in den Maßnahmen des Vorgangs (Störung `fault_actions`, Ticket
  `ticket_actions`) mit Verfasser (Name aus dem Fremdsystem bzw. zugeordneter Benutzer)
  und Zeitpunkt aus dem Fremdsystem.
- **Ursache:** Text wird in das Feld „Ursache“ des Vorgangs übernommen; mehrere
  Ursache-Kommentare werden in zeitlicher Reihenfolge mit Verfasser und Zeit
  untereinander gesetzt; eine von Hand im PDH geschriebene Ursache bleibt davor stehen.
- **Kommentar:** wie heute (0.82.74, `sync_comment_imports`).
- Genau einmal je Kommentarzeile (Einmal-Kennung der Kommentar-Übernahme gilt für alle
  drei Ziele); geänderter Text im Fremdsystem ändert den Eintrag mit (Vermerk in der
  Historie); ein im Fremdsystem gelöschter Kommentar bleibt im PDH. Ändert die Regel das
  Ziel einer schon übernommenen Zeile, wird der Eintrag beim rückwirkenden Anwenden
  verschoben (z. B. Kommentar → Maßnahme).
- Arten ohne Maßnahmen/Ursache (Rüstzeit, Ordnung & Sauberkeit, Stillstand): alles als
  Kommentar. Beim Umwandeln einer Art (Abschnitt 3) ziehen Maßnahmen und Ursache mit.
- Rückwirkend: „Auf alle bisherigen Importe anwenden“ ordnet schon übernommene
  Kommentare nach der Regel neu zu (still).

Der Entwurf ist damit vollständig entschieden; nächster Schritt: Bauplan (nach dem Merge
von 0.82.100).
