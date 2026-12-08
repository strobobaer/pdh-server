# Übergabe: Seite „Tailnet“ (Teil B) – Start in neuer Sitzung

Stand 08.12.2026. Anwender: „Unter Netzwerk muss noch die tailnet Seite eingebaut werden“;
Rückfragen beantwortet: „Bündeln, Datennetz bleibt“, „Ja, nur lesen“.

## Was gebaut wird

Entwurf: `docs/superpowers/specs/2026-12-08-verwaltung-reiter-tailnet-design.md`, Abschnitt
„Teil B“ (vom Anwender festgelegt, kein weiterer Entwurf nötig). Kurz: neue Seite
`/admin/network/tailnet`, Blatt „Tailnet“ nach „Netzwerk“ im Einstellbaum; bündelt Zustand dieses
Servers (nur lesend `tailscale status --json` / `tailscale serve status --json`), Tailnet-Namen der
Server (aus Core-Einstellungen › Anlagenterminal, dort Verweis), Schalter „Karten nur über das
Tailnet“ (von der Seite Netzwerk, dort Verweis), Terminals mit Weg LAN/Tailnet und 3-Tage-Hinweis,
Verweis auf Datennetz. Kein neues Recht: Ansehen `system.network`, Ändern wie bisher am alten Ort.

## Stand

- Arbeitsordner `D:/pdh-tailnet`, Branch `feature/tailnet-seite` ab `main` 0.82.126 (`df7e3b75`),
  noch kein Commit.
- Bestandsaufnahme: `docs/superpowers/notes/2026-12-08-tailnet-seite-bestand.md` (von einem
  Lese-Agenten geschrieben; erst gegen den Code prüfen).
- Version beim Merge: nächste Korrekturversion über `main` (heute wäre es 0.82.127).

## Erster Schritt in der neuen Sitzung

1. AGENTS.md (Arbeitsweise, Dauerfreigabe) und diese Übergabe lesen, Bestand prüfen.
2. Bauplan mit `superpowers:writing-plans` nach `docs/superpowers/plans/2026-12-08-tailnet-seite.md`.
3. Bauen (subagent-gesteuert, günstige Modelle), Handbuch-Kapitel „Tailnet“ mit Skizze,
   CHANGELOG/VERSION, AGENTS-Punkt 72, beide Rahmen und Stile prüfen.
4. Schlussprüfung Claude + Codex, voller Testlauf (frische Labor-DB erst mit einem Paket migrieren,
   dann `-p 1`), Merge, Testverbund, Browserabnahme.

## Offen beim Anwender (nicht Teil dieses Pakets)

- „passt“ zum Entwurf Lesebereich wie Outlook (`D:/pdh-lesebereich`, Commit `e659e0df`).
- Freigabe Push `feat/term3-tailscale` in `D:/hmi-kiosk-pi`.
- Tailscale-Schlüssel für 10.10.0.14/.17; 0.82.126 auf 10.10.0.202 (mit Sicherung).
- Kleinbefunde 3b (AGENTS 70: K1–K4) als eigenes kleines Paket.

## Aus der Bestandsaufnahme zu klären (vor dem Plan)

- Kein Code ruft heute `tailscale` auf. Der Dienst läuft als Benutzer `pdh`. Ob dieser Benutzer
  `tailscale status --json` und `tailscale serve status --json` ohne root aufrufen darf, steht
  nirgends. Am Testverbund nur lesend prüfen. Danach entscheiden: Aufruf direkt im Web oder neue
  Route im Update-Agenten (läuft als root), im Muster von `/v1/net/status` mit `netAgentCall`.
- Die Terminal-Liste (`loadPDHTerminals`) prüft selbst kein Recht. Die Kiosk-Seite verlangt
  `hmi.manage`, der Entwurf für die Tailnet-Seite nur `system.network`. Festlegen, ob die Liste dort
  `hmi.manage` zusätzlich verlangt; ohne dieses Recht stattdessen nur ein Verweis.
- Die Routen für den Kartenschalter und die Tailnet-Namen bleiben bestehen, samt ihrer Rechte. Nur
  die Formulare ziehen auf die neue Seite um, und das Rückleitungsziel wird angepasst.