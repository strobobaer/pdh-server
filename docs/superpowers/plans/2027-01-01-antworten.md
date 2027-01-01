# Antworten des Anwenders vom 01.01.2027 (0.82.543)

Migrationen 780–789. Grundlage: Auswahlfragen zu den Paketen vom 01.01.2027.

## 1. Ruhe am PC: erst Rücksprung, dann Schoner – nicht gebaut
Heute sperrt bzw. meldet der Bildschirmschoner ab (bei ungespeicherten Eingaben sperrt er), und seine Zeit liegt nie
über der Zeit des Rücksprungs. Ein Rücksprung davor hieße: Sperre später als eingestellt oder ungespeicherte Eingaben
weg. Deshalb bleibt es, wie es ist; die Frage geht zurück an den Anwender.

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
eingetragener Wiedervorlage gilt weiter deren Termin. Listen, Leitstand, Widgets, Kalender, Planer, Terminal, Ampel,
Copilot und Berichte fragen dieselbe Regel.

## 6. Abschnitte im Wartungsprotokoll
Schalter „Abschnitte drucken“ an der Vorlage (`Definition.Sessions`), ab Werk aus; die Tabelle wird beim Bilden der
Druckvorlage vor der Unterschrift eingefügt und steht nicht im Katalog. Gebuchte Zeit nur beim Ansehen des Entwurfs nach
den Regeln der Karte „Abschnitte“ (`protoForView`), nie in gespeicherten Daten, im Anhang oder im freigegebenen PDF.

## Nur prüfen
Tresor (niemand macht sich selbst zum Besitzer) und KI-Zeitvorschlag am Monatsersten: fehlende Tests ergänzen.
