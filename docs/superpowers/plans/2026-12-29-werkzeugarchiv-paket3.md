# Werkzeugarchiv, Paket 3: Schärfauftrag, Versand, Lieferschein, Kosten

Grundlage: `docs/superpowers/specs/2026-12-28-werkzeugarchiv-design.md` (bestätigt), Abschnitte 5, 8, 11, 12.
Nicht dabei: Terminal, Scan, Etiketten (Paket 4), Mengen und Sätze (Paket 5), Auswertungen (Paket 6).

## Festlegungen

- **Ein Auftrag, zwei Arten:** `tooling_orders` ist entweder ein Schärfauftrag (intern, mit Aufgabe) oder eine Sendung
  (extern, mit Schärfdienst). `tooling_order_items` hält je Werkzeug das Ergebnis. Ein Werkzeug steckt höchstens in einem offenen
  Auftrag (eindeutiger Index).
- **Ein Weg für alles:** `internal/core/tooling` schließt den Posten in `step()`, sobald das Werkzeug „beim Schärfen“ verlässt –
  egal über welche Seite. Zurücknehmen öffnet ihn wieder.
- **Sperrreihenfolge:** Anlagen, Lagerorte, Einsatzstellen, **Aufgaben**, Werkzeuge, Einsätze, Gravurnummern. Die Aufgabe kommt vor
  den Werkzeugen, weil `tasks.DeleteIn` zuerst die Aufgabe sperrt und dann die Werkzeuge freigibt.
- **Aufgabe gelöscht** (auch: verworfen und archiviert wegen Lagerbuchung): offene Werkzeuge zurück auf „wartet“, eigener Schritt im
  Verlauf. **Anders geschlossen:** Werkzeuge bleiben „beim Schärfen“, Liste „Ergebnis fehlt“.
- **Automatik „ab n“** je Art, Vorgabe aus, im 15-Minuten-Lauf. Werkzeuge, die jemand bewusst zurückgelegt hat, zählen nicht mit.
- **Kosten** sieht nur, wer am Werkzeug schärfen oder pflegen darf (`tooling.sharpen`, `tooling.edit`); ein eigenes Kostenrecht
  gibt es im PDH nicht.
- **Lieferschein:** neue Dokumentart `form.delivery`, hoch und quer über `document.EnsureShipped`; Druck nur, wenn alle Werkzeuge der
  Sendung sichtbar sind.
- **Titel und Text der Aufgabe** nennen weder Anlage noch Werkzeug, nur Nummer, Anzahl und Art.

## Schritte

1. Migration 551, Kern `orders.go` mit Tests (auch gleichzeitig: doppelter Auftrag, Löschen gegen Ergebnis, Zurücknehmen gegen Rückkehr).
2. Haken in `tasks.DeleteIn`, Grundlage und Sperren (`toolingBasis`) samt Aufgaben.
3. Fälligkeit „Rückkehr“ (`duedate`, Art `tooling_return`), Automatik und Meldung „Rückkehr überfällig“.
4. Seiten: Schärfen mit vier Reitern, Auftrag, Versand, Ergebnis; Akte mit Reiter „Buchungen“; Anlage, Partner, Arten; Kosten-Sicht.
5. Abschluss-Assistent: Ergebnis je Werkzeug.
6. Lieferschein.
7. Widget, Menüband, Suche, Handbuch, Übersetzungen, Änderungsprotokoll, `AGENTS.md`.
8. Prüfungen und Browserprüfung.
