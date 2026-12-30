# Werkzeugarchiv, Paket 4: Terminal, Scan, Etikett, Kosten nachtragen

Entwurf: `docs/superpowers/specs/2026-12-28-werkzeugarchiv-design.md` (Abschnitte 6, 10, 15, 17 bis 19). Vorläufige Version 0.82.510,
Migrationen 630 und 631. Keine zweite Buchungslogik: gebucht wird nur über `internal/core/tooling`, aus der Oberfläche nur über `toolingBook`.

## Schritt 1: Schärfkosten nachtragen

- Migration 630: neue Aktion `cost` in `tooling_events`, Spalte `cost_for` (Verweis auf das Ergebnis, zu dem die Kosten gehören).
- `tooling.SetCosts`: schreibt den neuen Betrag an das Ergebnis und einen Schritt „Kosten nachgetragen“ (wer, wann, vorher, nachher).
  So stimmen alle vorhandenen Summen weiter; der Schritt `cost` selbst zählt nie mit.
- Der Nachtrag ändert den Zustand nicht. Er ist deshalb nie „letzter Schritt“: Er macht kein offenes Formular ungültig und sperrt kein
  Zurücknehmen. Wird das Ergebnis zurückgenommen, gelten auch seine Nachträge als zurückgenommen.
- Gesehener Stand je Ergebnis: Kennung des letzten Nachtrags (leer = noch keiner).
- Oberfläche: Akte, Reiter „Schärfungen“ (ein Ergebnis) und Auftrag oder Sendung (je Werkzeug oder Gesamtbetrag, gleichmäßig verteilt).
- Recht: wie die Anzeige der Kosten – schärfen oder pflegen, zusammen mit dem Leserecht. Kein neues Recht.

## Schritt 2: Scan

- `/scan` versteht den Verweis `/werkzeuge/<Kennung>`, die Nummer `WZ-…` und die eingravierte Nummer (nur sichtbare Werkzeuge; mehrere
  Treffer: Liste mit Suche). Teile, Anlagen und Lagerplätze behalten Vorrang.
- Im Assistenten „Werkzeugwechsel“ wählt der Scan (Handscanner oder Kamera) das Werkzeug aus, auch mit dem QR-Code des Etiketts.

## Schritt 3: Etikett „Werkzeug“

- Neue Etikettenart `tool` im Designer mit mitgelieferten Vorlagen, gedruckt über die gemeinsame Druckvorschau
  (`/werkzeuge/etiketten`). Menüband „Etikett“ an der Akte.

## Schritt 4: Terminal

- Migration 631: Schalter `fn_werkzeug` je Terminal, Vorgabe aus.
- `/terminal/werkzeug`: nur mit Karte, Einsatzstellen im Baum des Terminals, Schritte Raus, Wann, Laufleistung, Rein, Prüfen auf großen
  Tasten. Formular, Prüfung und Buchung sind dieselben wie am PC (`toolingChangeInput`, `toolingChangeAllowed`, `tooling.Change`).
- Wechselt die Anmeldung, wird nichts gebucht (Feld `person`).

## Schritt 5: Abschluss

- Handbuch, Skizze, Änderungsprotokoll, Übersetzungen, Widget, AGENTS Punkt 23, Entwurf Abschnitt 20.
- Gezielte Tests, Browserprüfung lokal (Fiori, Fluent, hell, dunkel, Terminal, Handy).
