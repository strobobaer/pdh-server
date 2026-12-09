# Lesebereich in drei Spalten, neue Meldung als Fenster (0.82.138)

Stand: 09.12.2026. Baut auf dem Lesebereich von 0.82.130 auf
(`2026-12-08-vorgang-lesebereich-design.md`).

## Wunsch des Anwenders (09.12.2026, wörtlich)

„Kannst du die Anzeige der Meldungen und Infos unterhalb der listeneinträge oder
Kacheln in Spalten aufteilen links die infos und die Buttons mittig die Meldungen
und rechts den Verlauf je maximal x einstellbar Zeilen mit drei Punkte Button für
mehr dabei Sprung in Stammdaten mit rücksprung zur vor Ansicht. Neue Meldung als
Popup ausführen mit dropdown zur Auswahl des Typs. Mit Benutzer ist nur Lösung und
Ursache möglich der Rest geht ohne Anmeldung“ – „Das bitte sofort umsetzen“.

## 1. Ein Baustein, drei Spalten

Unter der Listenzeile, dem Blatt im Baum, der Board-Karte und der Kachel klappt
derselbe Baustein auf:

- **Links „Infos“:** Eckdaten (wie die Kurzansicht heute) und die Knöpfe für den
  Vorgang nach Recht; ohne Recht ausgegraut mit Grund im Tooltip.
- **Mitte „Meldungen“:** Maßnahmen, Ursache/Lösung, Kommentare und Chat, neueste
  zuerst, darüber der Knopf „Neue Meldung“.
- **Rechts „Verlauf“:** Historie des Vorgangs, neueste zuerst.

Ab 900 px Breite nebeneinander, darunter untereinander; bei 320 px kein Überlauf.
Der bisherige rechte Lesebereich (ab 1200 px) entfällt. Board, Reiter „Vorgänge“
an der Anlage, Kacheln und Leitstand nutzen denselben Baustein. Der klassische
Rahmen bleibt unverändert (Goldens).

## 2. Höchstens x Zeilen je Spalte

Vorgabe 5, Auswahl 3, 5, 10 oder 20. Einstellbar je Benutzer unter
Ansicht › Darstellung („Zeilen im Lesebereich“), gespeichert in `users.ui_areas`
(JSON, keine Migration). Firmenvorgabe mit `system.ui_defaults` unter Gestaltung.
Reihenfolge: eigene → Firma → 5. Gerätekonten nutzen die Firmenvorgabe.

## 3. Knopf „…“

Erscheint, wenn eine Spalte mehr als x Einträge hat (Symbol `ti-dots`, `title` und
`aria-label` „Alle Meldungen“ bzw. „Ganzer Verlauf“). Er öffnet die Detailseite
des Vorgangs („Stammdaten“) im passenden Reiter mit `?back=<vorige Adresse>`; die
Detailseite zeigt dann „Zurück“. `back` wird geprüft: genau ein führendes `/`, kein
`//`, kein Schema, kein Backslash, höchstens 2000 Zeichen; sonst ignoriert. Beim
Zurückkehren ist der Vorgang wieder aufgeklappt (`open=<id>`). Am Leitstand und am
Terminal (Gerätekonten) lädt „…“ stattdessen die ganze Spalte nach.

## 4. „Neue Meldung“ als Fenster

Bestehendes Dialogmuster (Esc schließt, Fokus im Text, am Handy volle Breite).
Auswahlfeld „Art“: Maßnahme, Kommentar, Ursache, Lösung – nur die erlaubten;
Vorgabe Kommentar. Gesendet wird an das vorhandene `POST /work/{kind}/{id}/feed`
mit denselben Prüfungen (Sicht, Archiv 423, Spiegel/Wartung, `X-PDH-Once`). Bei
Erfolg schließt das Fenster und die mittlere Spalte lädt neu; bei Fehler bleibt es
offen mit dem Grund. Bei „Lösung“ folgt die Frage „Vorgang jetzt beenden?“. Das
Eingabefeld direkt im Lesebereich entfällt.

## 5. Wer schreiben darf

- **Persönlich angemeldet oder mit Karte/Kurzsitzung:** alle Arten nach den
  heutigen Rechten (`canWriteAction`; Wartung ohne Ursache/Lösung).
- **Festes Gerätekonto ohne Person** (Leitstand, Systembenutzer des
  Anlagenterminals): nur Maßnahme und Kommentar, und nur wenn das Gerätekonto
  schreiben darf (`canWriteAction`). Ursache und Lösung werden mit 403 und
  „Ursache und Lösung nur mit Anmeldung oder Karte.“ abgelehnt. **Als Autor
  eingetragen wird die zugewiesene Person des Vorgangs, ist niemand zugewiesen,
  die verantwortliche Person** (Anwender 09.12.2026). Ist der Vorgang einer Gruppe
  zugewiesen, zählt die Gruppe nicht als Person – dann die verantwortliche Person.
  Gibt es weder noch, steht das Gerätekonto als Autor. In der Anzeige und in der
  Historie steht zusätzlich „(am <Gerät>)“, damit erkennbar bleibt, dass die
  Meldung am Gerät eingetragen wurde. Kein freies Namensfeld.
- **Gast mit Link ohne Konto** (Anwender 09.12.2026: „Wer den link hat darf auch
  schreiben allerdings mit Kennzeichnung“): darf wie das Gerätekonto nur Maßnahme
  und Kommentar eintragen, und nur an Vorgängen, die er über den Link ohnehin
  sieht (Gastansicht des Leitstands). Autor ist **immer „Gast“** (Anwender
  09.12.2026: „Immer dann Gast“) – nie eine Person. Jede solche Meldung trägt sichtbar das Kennzeichen
  „über Link, ohne Anmeldung“ – in der Meldung, in der Historie und in der
  Statistik/Export (Feld `origin` = `guest_link`), farblich als Warnhinweis
  (`--warn-soft`). Ursache und Lösung: 403 wie am Gerät.

Schutz (Festlegung Claude, weil der Link auch über die öffentliche Adresse
erreichbar ist): Schalter „Meldungen über Link ohne Anmeldung erlauben“ in der
Firmenvorgabe (Gestaltung, `system.ui_defaults`), Vorgabe **an**; höchstens
10 Meldungen je Absenderadresse und Minute und 200 je Stunde für alle Gäste
zusammen (je Server, im Speicher), darüber 429; Text höchstens 2000 Zeichen;
Spiegel/Wartung, Archiv und `X-PDH-Once` wie überall. Die Absenderadresse wird
nur im Server-Protokoll vermerkt, nicht in der Meldung.

## 6. Rechte und Grenzen

Kein neues Recht. Gerätekonten: höchstens 30
Meldungen je Gerät und Minute (je Server, im Speicher), darüber 429.

## 7. Neu eingetroffene Meldungen in der Kachelansicht hervorheben

Anwender 09.12.2026: „Neu eingetroffene Meldungen sollen in der kachelansicht
eine Hintergrund Änderung haben“.

- Eine Kachel (Board-Karte, Kachel der Vorgangsübersicht, Kachel am Leitstand)
  bekommt einen anderen Hintergrund, wenn seit dem letzten Öffnen durch diese
  Person **eine neue Meldung** (Maßnahme, Kommentar, Ursache, Lösung, Chat) am
  Vorgang eingegangen ist **oder der Vorgang selbst neu** ist. Ausgenommen sind
  eigene Meldungen.
- Farbe: `--info-soft` mit einer kleinen Marke „Neu“ (Text, nicht nur Farbe –
  barrierefrei), in Fiori/Fluent und hell/dunkel über die Variablen.
- Zurückgesetzt wird die Hervorhebung, sobald die Person den Lesebereich der
  Kachel aufklappt oder die Detailseite öffnet.
- Gespeichert je Person am Server (gilt auf allen Geräten). Gibt es schon einen
  Speicher für „gelesen/gesehen“, wird er genutzt; sonst neue Tabelle
  `record_seen (user_id, kind, record_id, seen_at)` mit **Migration 272**
  (UUIDv7-Regel beachten, Eintrag in `migrations/checksums.txt`).
- Erstes Öffnen nach dem Update: alles älter als 24 Stunden gilt als gesehen,
  damit nicht alle Kacheln aufleuchten.
- Gerätekonten und Gäste (Leitstand, Terminal): „neu“ = Meldung oder Vorgang
  jünger als 30 Minuten; kein Speichern.
- Die Hervorhebung aktualisiert sich mit dem vorhandenen Nachladen/Live-Weg der
  Ansicht, nicht durch eigenes Abfragen im Sekundentakt.

## Nicht enthalten

Meldungen bearbeiten oder löschen, Anhänge, Rüstzeiten, klassischer Rahmen.

## Mitpflegen

Handbuch samt Skizze, CHANGELOG 0.82.138, AGENTS neuer Punkt 82, Übersetzungen
en/ro/tr/mk. Prüfen in Fiori/Fluent, hell/dunkel, 320–1366 px, 120–160 %, beide
Rahmen.
