# Bauplan: Cloudflare WARP, Etappe 1 – Geräte über den vorhandenen Tunnel

Entwurf: `docs/superpowers/specs/2026-12-30-cloudflare-warp-design.md` (Abschnitte 4, 5.1–5.3, 8–12). Zweig `cloudflare-warp`, 0.82.519,
Migrationen 650–659. Kein echtes Cloudflare-Konto: geprüft wird gegen ein nachgestelltes.

## Festlegungen beim Bau

1. **Reihenfolge strenger als im Entwurf:** Geräteprüfung → Regel → Anwendung (von Anfang an mit Regel) → DNS-Name → **Probe von außen** → Ziel im Tunnel →
   zweite Probe → Eingang im PDH auf. Bis zur ersten bestandenen Probe führt der Name ins Leere.
2. **Zwei Tore.** Bei Cloudflare die Zugriffsregel, im PDH der eigene Eingang (`WarpMiddleware`). Der Eingang ist nur bei „offen“ auf und schließt sofort,
   wenn ausgeschaltet wird. Er lässt nur Anfragen mit gültigem Nachweis durch, deren E-Mail-Adresse im PDH auf der Liste steht.
3. **Eigenes** trägt eine zufällige Marke, die vor dem Anlegen gespeichert wird („PDH: WARP <Name> · <Marke>“). Gelöscht wird nur, was Marke oder
   gespeicherte Kennung **und** Kennzeichen trägt, beim Ziel im Tunnel Name und AUD. Alles andere wird nur gemeldet.
4. **Regel gelockert** (andere Entscheidung, andere Personenart, Geräteprüfung fehlt, weiterer Name oder Pfad): Zugang wird geschlossen und gemeldet. Nur
   die Personenliste geändert: bleibt offen, wird gemeldet; wer im PDH nicht auf der Liste steht, kommt trotzdem nicht hinein.
5. **Regel länger als 2 Stunden nicht nachlesbar:** Eingang ruht, bis sie wieder gelesen ist. Schlüssel von Cloudflare: Nachladen nach 1 Stunde, spätestens
   nach 24 Stunden ohne Erfolg geschlossen; unbekannter Schlüssel lädt nach, höchstens alle 30 Sekunden.
6. **Personen** sind PDH-Konten. Gemerkt wird die Adresse zum Zeitpunkt der Freigabe; ändert sie sich oder ist das Konto gesperrt, zählt die Person nicht.
7. **Rollentausch:** Der Stand liegt in der Datenbank und gilt für beide Server. Nichts wartet auf Cloudflare. Ein angefangenes Einschalten baut der neue
   aktive Server ab. Hintergrundläufe öffnen nie.
8. **Passkeys** gelten am internen Namen ohne weitere Einstellung, sobald der Nachweis stimmt; jede Person legt dort einen eigenen an.

9. **Anmeldung bleibt stehen** (nach der Codex-Prüfung): Ausschalten und Abbau entfernen nur Ziel und DNS-Name. Anwendung, Regel und Geräteprüfung schützen
   den reservierten Namen weiter, werden beim Wiedereinschalten benutzt und gehen erst mit „Namen freigeben“ (Kennwort). Ob noch ein anderer Weg zum
   Server führt, kann das PDH nicht sicher sehen; das sieht der Mensch bei Cloudflare nach. Passende Platzhalter (Tunnel-Ziel, DNS-Eintrag A, AAAA oder CNAME) und frühere Tunnel samt Domain prüft es beim Freigeben. Es liest erst alles, nimmt der Anwendung dann ihre Regeln (sie lässt niemanden mehr herein), löscht Regel und Geräteprüfung und zuletzt die Anwendung.

## Schritte (je ein Commit)

1. `internal/integrations/cloudflare`: Geräteprüfungen, wiederverwendbare Regeln, Anwendung mit Regel, Anmeldeverfahren, Prüflisten-Daten.
2. `internal/core/cfaccess`: Nachweis prüfen, Schlüssel-Zwischenspeicher.
3. `warp_gate.go`: Eingang, Herkunft „Cloudflare-Gerät“ (nie innen, Tailnet, Kartennetz), Passkeys.
4. Migrationen 650 (Recht `system.warp`) und 651 (`warp_people`), Einordnung, Schutz der allgemeinen Tunnel-Pflege.
5. `warp.go`, `warp_run.go`, `warp_outside.go`, `warp_checks.go`: Ein- und Ausschalten, Lauf, Probe, Prüfliste, Meldungen.
6. Seite „Netzwerk → Cloudflare-Geräte“ (neuer Rahmen), Menüband, Widget, Freigabeliste.
7. Handbuch, vier Übersetzungen, Änderungsprotokoll, `VERSION`, `AGENTS.md`.
8. Browserprobe, Schlussprüfung.
