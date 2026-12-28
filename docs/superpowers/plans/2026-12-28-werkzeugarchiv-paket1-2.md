# Werkzeugarchiv, Paket 1 und 2 – Bauplan

Entwurf: `docs/superpowers/specs/2026-12-28-werkzeugarchiv-design.md` (Abschnitt 17 geht vor).
Migrationen 548–550 (551, 552 Reserve). Versionen vorläufig 0.82.484 (Paket 1) und 0.82.485 (Paket 2).

## Aufbau

- `internal/core/tooling`: Zustände, Buchungen, Laufzeit. Nur SQL und Regeln, kein Web. Jede Buchung läuft in der
  Transaktion des Aufrufers.
- `internal/web/tooling*.go`, `web/templates/tooling*.gohtml`, `web/static/ui/pdh-tooling.js`.
- Bezugsart in Anhängen, Verlauf und Rechten: `tooling`.

## Regeln

1. **Sperrreihenfolge:** Einsatzstelle, dann Werkzeuge in der Reihenfolge ihrer Kennung. Dazu zwei eindeutige Indizes:
   je Einsatzstelle und je Werkzeug höchstens ein offener Einsatz.
2. Der Assistent schickt den Einsatz mit, den die Person gesehen hat. Weicht er ab, wird nichts gebucht und der neue
   Stand gezeigt. Doppeltes Absenden: Einmal-Kennung (`pageOnceClaimTx`).
3. Jeder Schritt schreibt ein Ereignis mit dem Zustand davor. Zurücknehmen stellt genau diesen wieder her; nur der letzte
   Schritt, mit Grund, die Ausmusterung nur mit `tooling.admin`.
4. Datum: nicht in der Zukunft, nicht vor dem vorherigen Schritt. Das Anlegen begrenzt nicht (Übernahme vom Papier).
5. Laufzeit: Handeingabe ist der Regelfall. Der Zähler der Anlage ist nur ein Vorschlag, es wird nicht geschätzt.
   Fehlt ein Wert, bleibt er leer, nie 0.

## Schritte Paket 1

1. Migration 548 (Tabellen, Sicht `tooling_department`, Vorgaben) und 549 (Rechte).
2. `internal/core/tooling` mit Tests: Anlegen, Wechsel, Rückkehr, Ausmustern, Vorschlag, Zurücknehmen, Löschen,
   gleichzeitige Wechsel.
3. Rechte einordnen (`hierarchy.go`, `twofa.go`, `directory.go`, `extra.go`, `perm_gate.go`, `admin_home_gate.go`).
4. Bereich, Startseite, Liste mit Baum, Akte.
5. Einzeln anlegen, Reihenerfassung, Einstellungen (Arten, Gründe).
6. Einsatzstellen, Assistent „Werkzeugwechsel“, Seite „Schärfen“ (wartet, geschärft zurück, offene Vorschläge).
7. Reiter „Werkzeuge“ an der Anlage, Hersteller und Lagerort, Suche.
8. Widgets, Handbuch, Übersetzungen, Änderungsprotokoll.

## Schritte Paket 2

1. Migration 550: Einheiten, Einheiten je Art, Quellen je Einsatzstelle, Werte je Einsatz, Intervalle, Meldungen.
2. Rechnen: Zählervorschlag samt Zählertausch, Standzeit seit dem letzten Schärfen, Rest bis zum Wechsel.
3. Assistent Schritt „Stand“, Nachtragen in der Akte, Einstellungen je Art und Einsatzstelle.
4. Einsatzstellen nach Fälligkeit, Meldungen, Aufgabe je Art (Vorgabe aus), Intervall in Tagen an Arbeitstagen.
5. Widget „Fällige Wechsel“, Handbuch, Übersetzungen, Änderungsprotokoll.

## Platz für Paket 3 bis 6

- Zustände „beim Schärfen intern/extern“ und Partner am Ereignis sind da; ein Schärfauftrag hängt sich an das Ereignis.
- `tooling_uses.part_id` und `qty` für Kleinteile, `parent_use_id` und `tooling_items.parent_id` für Messer im Kopf.
- Kosten und Maß stehen am Ereignis.
