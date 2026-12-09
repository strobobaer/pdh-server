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
  „Ursache und Lösung nur mit Anmeldung oder Karte.“ abgelehnt. Optionales Feld
  „Name“ (höchstens 80 Zeichen); Autor erscheint als „<Name> (am <Gerät>)“ oder
  als Gerätename.
- **Gast ohne Konto** (bloßer Link, auch über die öffentliche Adresse): nie.

Begründung: „ohne Anmeldung“ heißt im Betrieb „am Gerät ohne eigene Anmeldung“;
ein offener Schreibweg für jeden mit Link wäre ein Sicherheitsloch.

## 6. Rechte und Grenzen

Kein neues Recht. Der freie Name wird escaped. Gerätekonten: höchstens 30
Meldungen je Gerät und Minute (je Server, im Speicher), darüber 429.

## Nicht enthalten

Meldungen bearbeiten oder löschen, Anhänge, Rüstzeiten, klassischer Rahmen.

## Mitpflegen

Handbuch samt Skizze, CHANGELOG 0.82.138, AGENTS neuer Punkt 82, Übersetzungen
en/ro/tr/mk. Prüfen in Fiori/Fluent, hell/dunkel, 320–1366 px, 120–160 %, beide
Rahmen.
