# Antworten des Anwenders vom 01.01.2027 (0.82.543)

Migrationen 780–789. Grundlage: Auswahlfragen zu den Paketen vom 01.01.2027.

## 1. Ruhe am PC: erst Rücksprung, dann Schoner
Heute sperrt bzw. meldet der Bildschirmschoner ab (bei ungespeicherten Eingaben sperrt er), und seine Zeit liegt nie
über der Zeit des Rücksprungs. Ein Rücksprung davor hieße: Sperre später als eingestellt oder ungespeicherte Eingaben
weg. Entschieden 01.01.2027: eigener, kürzerer Rücksprung (`screensaver.jump_minutes`, Vorgabe 0 = aus, kürzer als die
Wartezeit). Gesprungen wird nur ohne nicht gespeicherte Arbeit und nur mit eingestelltem Ziel. Die Ruhezeit läuft über
den Seitenwechsel weiter (Vermerk `pdh-saver-sprung` im sessionStorage des Tabs), damit der Schoner nie später kommt. Ist
sie beim Laden schon um, kommt der Schoner sofort; weniger als 30 s vor Ablauf oder ohne Antwort des Servers wird nicht
gesprungen. Der Vermerk bleibt bis zur ersten echten Bedienung am Ziel (Vollbild, Video, Fokus eines Rahmens und ein ruhender
Zeiger zählen nicht). Der Leitstand hat sonst keinen Schoner: Nach einem Sprung dorthin läuft er auf der Hülle mit den Werten
aus dem Vermerk, sieht Bedienung und Ungespeichertes auch im eingebetteten Rahmen und legt seine Ebene über beides. Im
klassischen Rahmen kein Sprung zum Leitstand (`/global/` lädt `pdh-saver.js` nicht).

## 2. Leitstand ohne Anmeldung
Eigenes Feld `lab_hints` (nur Name der Anlage) mit eigener Abfrage, nur für Gäste. `lab_warnings` bleibt Angemeldeten
vorbehalten. Anlage im Bau, stillgelegte Anlage und gesperrter Gastzugang: nichts. Anzeige ohne Link.

## 3. „Zu jedem Schichtbeginn“ je Abteilung der Anlage
Schichtmodelle kennen keine Abteilung. Deshalb an der Abteilung das Feld „Schichtmodell“ (Migration 780,
`departments.shift_model_id`). Leer = wie die übergeordnete Abteilung; nirgends gesetzt = alle aktiven Schichten wie
bisher. Anlage ohne eigene Abteilung: die der übergeordneten Anlage. Mehrere Abteilungen: Schichtbeginne beider.

## 4. Freier Terminal-Benutzer bei Rundgängen
Eigener enger Zugang (Token nur für „stationen“): Auskunft und Speichern nur für Punkte der Stationen im Baum des
Terminals. Kein Abschluss, kein Unterbrechen, keine Zeit, keine Notizen, keine anderen Stationen.

## 5. Unterbrochene Wartungen sind überfällig
Eine Regel `maintenance.PausedCond` / `sqlMaintDueCounts`: unterbrochen und ohne Wiedervorlage zählt wie offen. Mit
eingetragener Wiedervorlage erst, wenn auch deren Tag vorbei ist. Listen, Leitstand, Widgets, Kalender, Planer, Terminal, Ampel,
Copilot und Berichte fragen dieselbe Regel.

## 6. Abschnitte im Wartungsprotokoll
Schalter „Abschnitte drucken“ an der Vorlage (`Definition.Sessions`), ab Werk aus; die Tabelle wird beim Bilden der
Druckvorlage vor der Unterschrift eingefügt und steht nicht im Katalog. Gebuchte Zeit nur beim Ansehen des Entwurfs nach
den Regeln der Karte „Abschnitte“ (`protoForView`), nie in gespeicherten Daten, im Anhang oder im freigegebenen PDF.

## Nur prüfen
Tresor (niemand macht sich selbst zum Besitzer): fehlende Tests ergänzen.

## Zweite Antworten vom 01.01.2027
- KI am Monatsersten: auch beim Abschließen kein Vorschlag mit Beginn im Vormonat (`timeProposalMonthBad`); dann wird auch
  nicht abgeschlossen. Ein Vorschlag vom Monatsletzten bleibt nach Mitternacht gültig.
- Zeit je Abschnitt im abgelegten PDF: bleibt weg.
- QR-Anmeldung: Widget `list_qr_phones` „Meine verknüpften Handys“ (`qr_login_widget.go`), nur die eigenen.
