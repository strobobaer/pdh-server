# Der Copilot schlägt Energie-Fassungen vor (vorläufig 0.82.477)

Grundlage: `specs/2026-11-24-energie-fassungen-design.md`, Entscheidung 5 (vom Anwender bestätigt): Der Copilot schlägt
Fassungen nur vor (Änderungsliste, „Übernehmen“), nie eine in der Vergangenheit.

## Schritte (je ein Commit, Tests zuerst)

1. `internal/modules/energie`: `CheckVersion` (prüfen ohne Schreiben, liefert die bisherige Formel und den **Stand**) und
   `VersionInput.Expect` – `SaveVersion` weist in derselben Sperre ab, wenn sich die Messstelle seit dem Vorschlag geändert hat.
2. Migration 545: `copilot_proposals` auch ohne Verbindung (`direction = 'energy'`).
3. `internal/web/energy_copilot.go`: Werkzeuge `energy_meters` und `propose_energy`, Prüfen und Übernehmen; Anbindung an
   `/copilot/ask` und `/copilot/proposals/{id}/apply`.
4. Seitenleiste auf „Messstellen“ (nur neuer Rahmen): Kennung, Hinweise, Gegenüberstellung bisher/neu.
5. Handbuch, Änderungsprotokoll, VERSION, Übersetzungen, AGENTS.md.

## Entscheidungen

- **Nur Fassungen berechneter Messstellen** (neue planen, geplante ändern). Messstellen anlegen, löschen oder Stammangaben
  ändern steht nicht im Entwurf und bleibt Handarbeit; eine geplante Fassung zu löschen nennt der Copilot nur.
- **Frühestens morgen.** „Heute“ rechnet Werte seit 00:00 Uhr neu, ist also rückwirkend.
- **Kein neues Recht:** vorschlagen und übernehmen mit `energy.edit` an der Messstelle, lesen mit `energy.view`.
- **Kein Widget:** Ein Vorschlag gehört einer Person, gilt 24 Stunden und steht nur unter der Antwort in der
  Seitenleiste. Ein Zähler im Dashboard hätte kein Ziel, das er öffnen könnte.
- **Eine Zeile je Messstelle und Vorschlag** (Prüfung 28.12.): Mehrere Fassungen nacheinander, sonst stimmen „bisher“ und
  „gilt bis“ nicht.
- **Übernehmen in einer Transaktion:** Person → Vorschlag → Messstellen sperren, prüfen, speichern, vermerken.
- **Nur Energie-Werkzeuge auf „Messstellen“**, keine allgemeinen (keine Namen aus Vorgängen).
