# Kennwort-Tresor, Etappe 3b: Zugang über Cloudflare

Entwurf: `docs/superpowers/specs/2026-12-29-kennwort-tresor-design.md`, Abschnitt 4 (bestätigt). Grundlage: Etappe 1, 2 und 3a.
Regeln: AGENTS Punkt 25 (SSH im Verbund) und 29 (Tresor).

## Ziel

Der Tresor ist auch unterwegs erreichbar, ohne VPN: über den vorhandenen Cloudflare-Tunnel. Ab Werk aus, mit einem Knopf an und
aus. Heimnetz und Tailnet laufen davon unabhängig weiter.

## Grundsätze

- `/admin` und `/api/public` sind auch am Eingang des Tunnels gesperrt. Geprüft wird am Eingang selbst und von außen.
- Der Eingang gehört dem Update-Agenten: ein zusätzlicher `server`-Block in der nginx-Seite des Tresors, nur auf 127.0.0.1, eigener
  Port. Nur er übernimmt den Absender aus `CF-Connecting-IP`; der Eingang auf 443 weist Anfragen über Cloudflare weiter ab.
- Geöffnet wird nur von Hand. Hintergrundläufe schließen nur. Nach einem Rollentausch bleibt der Zugang zu.
- Der Rollentausch wartet nie auf den Tresor.
- Erst schließen, dann speichern. Zuerst der Eingang am Server, dann Ziel im Tunnel, DNS-Name, Sperrregel.
- Bei Cloudflare ändert und löscht das PDH nur, was belegt von ihm stammt; Unklares wird gemeldet.
- „Offen“ heißt es erst, wenn die Prüfung von außen gelungen ist.
- Keine Migration, kein neues Recht: Schalten darf, wer den Tresor verwaltet (`vault.admin`, Server-Einstellungen) **und** Cloudflare
  verwalten darf (`system.cloudflare`), mit Kennwort.

## Schritte

1. **Update-Agent** (`vault_nginx.go`, `vault_tunnel.go`): Tunnel-Block, `POST /v1/vault/tunnel/open|close`, Sperrprüfung am Eingang,
   Zustand nur in `zustand.json` (Port und Amtszeit, nie in der Datenbank), Schließen nach Rollentausch, Zahl der Fehlanmeldungen.
2. **Cloudflare-Client**: Sperrregel (WAF) lesen, anlegen, löschen. Aus dem SSH-Zugang gemeinsame Bausteine herausziehen: Ziel und
   DNS-Name nach Prädikat entfernen und nachsehen.
3. **PDH** (`vault_cf.go`, `vault_cf_run.go`): Stand in `app_settings` (`vault.cf`), Voraussetzungen, Öffnen mit Rücknahme bei jedem
   Fehler, Prüfung von außen, Schließen, Nachsehen je Amtszeit, Wächter. Die allgemeine Tunnelpflege, „Full (strict)“ und der
   MQTT-Weg lassen das Ziel des Tresors in Ruhe.
4. **Oberfläche**: Karte „Kennwort-Tresor“ mit eigenem Abschnitt, Hinweis auf der Seite „Kennwörter“, Zeile im Widget, Meldungen.
5. **Handbuch, Übersetzungen, Änderungsprotokoll, AGENTS, Freigabeliste** (DNS-Abfrage über HTTPS).
6. **Probe** mit echtem Vaultwarden 1.38.0 und nachgestelltem Cloudflare im eigenen Labor, Browser Fiori/Fluent, hell/dunkel, 390/1366.

## Voraussetzungen fürs Einschalten

Tresor läuft und die Sperre ist bestanden; Organisation verbunden, alle vier Richtlinien wirken und nichts hält die Einladungen an;
jeder Hauptverwalter hat einen zweiten Faktor; der Stand ist höchstens 30 Minuten alt; Tunnel-Token und Domain sind eingetragen und
der Name des Tresors liegt in dieser Domain; im Verbund ist dieser Server sicher der aktive. Fällt später eine Voraussetzung der
Personen weg, schließt der Wächter den Zugang und meldet es.

## Vorsichtige Festlegungen (der Anwender kann sie ändern)

- Nach einem Rollentausch öffnet nichts von selbst.
- Der E-Mail-Code zählt als zweiter Faktor, die App wird empfohlen.
- Nach sieben Tagen mit einer veralteten Version schlägt das PDH das Schließen vor; es schließt deshalb nicht von selbst.
- Lässt sich die Sperrregel bei Cloudflare nicht anlegen (Recht fehlt), bleibt es bei einem Hinweis: Die Sperre am Server gilt.
- Gelingt die Prüfung von außen oder der Abgleich der Personen 24 Stunden lang nicht, schließt der Wächter den Zugang und meldet es.
  Scheitert die Sperrprüfung am Server, schließt er gleich.
- Führt ein anderes Ziel im Tunnel unmittelbar zum Tresor, bleibt der Zugang zu. Das fremde Ziel fasst das PDH nicht an.
- Kommt das PDH beim Schließen nicht mehr an Cloudflare heran, gibt es „Von Hand erledigt“; der Eingang am Server muss dafür zu sein.
- Nicht enthalten: Ländersperre und Begrenzung bei Cloudflare, Cloudflare WARP.
