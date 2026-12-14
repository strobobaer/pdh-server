# Entwurf: Terminal per Direktlink zum Ausprobieren (14.12.2026)

Vom Anwender am 14.12.2026 bestätigt („Passt“, mit Folienschau).

## Zweck

Ein Terminal-Bildschirm soll sich ohne Wandgerät über einen Direktlink ansehen und bedienen lassen, zum Testen.

## Entschieden vom Anwender

- Jeder Benutzer kann dieses Terminal ansehen und bedienen.
- Die Buchungen sind echt, ausprobiert wird an einer Testanlage.
- Es muss auf allen Terminal-Seiten funktionieren.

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

## Alle Terminal-Seiten

Jede Seite, die es am Wandterminal gibt, läuft auch in der Testansicht, je nach Schaltern des Terminals:
Bildschirmschoner samt Folien, Info mit Vorgangsleiste, Neu, Störung, Ticket, Stillstand, Rüsten, Vorgänge,
Zeiterfassung, Wartungen, Schichtplan, Assistent, Material buchen, Betriebsmittel, HMI und beim globalen Terminal
die Folienschau.

- **HMI** bedient echte Geräte. Erreichbar sind nur die HMIs der Anlage des freigeschalteten Terminals, mit den
  Rechten der Person wie mit Karte.
- **„PDH öffnen“** führt direkt ins PDH, die Person ist ja schon angemeldet.
- Die Anmeldung ersetzt die Karte. Nur was zum Gerät selbst gehört, entfällt: Kartenleser und das Zahnrad zur
  Geräteeinstellung.

## Folienschau

Die Testansicht verhält sich bei der Anzeige wie ein gekoppeltes Gerät: Ist am Terminal „Folienschau als
Bildschirmschoner“ eingeschaltet, läuft sie nach der Ruhezeit und auf der Schonerseite; ein Berühren oder Klicken
führt zurück. Ein globales Terminal zeigt seine Folienschau. Heute läuft beides nur in einer Gerätesitzung – das
muss die Testansicht mit abdecken. Die Schalter werden am Terminal-Benutzer wie gewohnt gesetzt.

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
trägt die Person; Kartenanmeldung am Gerät bleibt bestehen; jede Terminal-Seite öffnet in der Testansicht
(auch HMI und Folienschau), HMI nur für die Anlage des Test-Terminals.

## Ortsprüfung

Entschieden vom Anwender am 14.12.2026 („So lassen“): Die Testansicht prüft keinen Ort. Sie geht von überall, auch
von außen und auch für das HMI. Maßgeblich ist, welche Terminals freigeschaltet werden.
