# Entwurf: Terminal per Direktlink zum Ausprobieren (14.12.2026)

## Zweck

Ein Terminal-Bildschirm soll sich ohne Wandgerät über einen Direktlink ansehen und bedienen lassen, zum Testen.

## Entschieden vom Anwender

- Jeder Benutzer kann dieses Terminal ansehen und bedienen.
- Die Buchungen sind echt, ausprobiert wird an einer Testanlage.

## Ansätze

| Ansatz | Bewertung |
|---|---|
| **Link öffnet den Terminal-Bildschirm in der eigenen Anmeldung** | Gewählt (Bauender): Buchungen stehen auf der Person, das Wandgerät bleibt unberührt. |
| Link meldet als Terminal-Benutzer an | Verworfen: Buchungen nicht auf der Person, die eigene Anmeldung ginge verloren. |
| Testmodus, der nichts speichert | Verworfen vom Anwender zugunsten echter Buchungen. |

## Ablauf

1. Auf der Seite des Terminal-Benutzers gibt es die Karte **Testzugriff**: Schalter „Per Direktlink ausprobieren“
   (Vorgabe aus), darunter Link und QR-Code. Ändern darf, wer dort auch Geräte koppeln darf.
2. Wer den Link öffnet und nicht angemeldet ist, meldet sich an und landet danach am Terminal-Bildschirm.
3. Oben steht dauerhaft **„Testansicht – Buchungen sind echt“** mit „Testansicht beenden“.

## Regeln

- Nur Terminals mit eingeschaltetem Schalter sind so erreichbar. Alle anderen nicht, auch nicht mit geändertem Link.
- Neues Recht `terminal.test` („Terminal zum Testen öffnen“), zunächst für alle Rollen. Es gilt nur „überall“.
- Die angemeldete Person gilt wie eine Person mit Karte am Wandterminal: ihre eigenen Rechte, ihr Name an jeder
  Buchung. Was an diesem Terminal ausgeschaltet ist, bleibt auch in der Testansicht ausgeschaltet.
- Die Testansicht berührt die Kartenanmeldung am echten Gerät nicht: keine Abmeldung, keine Übernahme. Mehrere
  Personen können gleichzeitig testen.
- Sie endet mit „beenden“, mit dem Abmelden, nach 8 Stunden oder sobald der Schalter ausgeschaltet wird.
- Nicht enthalten, weil an das Gerät gebunden: Kartenleser, Bildschirmschoner, Zahnrad zur Geräteeinstellung,
  globales Terminal (Folienschau), „PDH öffnen“.
- **HMI bleibt in der Testansicht ausgeblendet** (Festlegung des Bauenden): Darüber ließe sich eine echte
  Maschine bedienen.

## Einrichten der Testanlage

Keine Automatik: eine Anlage „Testanlage“ anlegen, einen Terminal-Benutzer mit diesem Standort, dort den Schalter
einschalten.

## Technik (kurz)

Alle Terminal-Seiten bestimmen ihr Terminal über eine Stelle (`terminalUserID`). Ein signiertes, an die Person
gebundenes Cookie benennt dort das Test-Terminal. Die Person der Testansicht kommt aus der Anmeldung, nicht aus
`terminal_card_sessions`. Migration (nächste freie Nummer beim Merge) für Schalter und Recht. Handbuch,
Änderungsprotokoll, Übersetzungen, Version wie üblich.

## Prüfen

Tests: ohne Recht und bei ausgeschaltetem Schalter kein Zugang; fremde oder veränderte Kennung abgewiesen; Buchung
trägt die Person; Kartenanmeldung am Gerät bleibt bestehen; HMI-Adressen gesperrt.
