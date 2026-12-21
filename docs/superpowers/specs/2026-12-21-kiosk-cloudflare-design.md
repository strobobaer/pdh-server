# Kiosk-Terminals: Kopplung über Cloudflare (0.82.311)

Stand 21.12.2026. Neuer Entwurf, ersetzt nichts, wird aus AGENTS.md verlinkt. Wortlaut des Anwenders: „es soll auch ein kopplung über cloudflare zugang möglich sein“; Antworten: „1 Access mit Token, 2 Anleitung im Handbuch“.
Cloudflare bleibt eine Zusatzfunktion (PDH läuft ohne). Code: internal/web/kiosk_terminals.go, kiosk-Client (newKioskClient), Seite web/templates/kiosk_terminals.gohtml, Tabelle kiosk_terminals (Migration 169).

## Verhalten
- Im Terminal-Eintrag neue Auswahl **Kopplung: direkt (wie heute) | über Cloudflare**.
- **Über Cloudflare:** Adresse `https://…` (Pflicht, kein http), **Cloudflare-Access-Service-Token** (Client-ID und Client-Secret), die das PDH als `CF-Access-Client-Id` / `CF-Access-Client-Secret` mitsendet. Beide verschlüsselt gespeichert wie der bisherige Schlüssel (nie im Klartext angezeigt oder protokolliert; Secret wird nur überschrieben, nie angezeigt).
- **Kein Fingerabdruck-Pinning** (Cloudflare liefert sein eigenes Zertifikat); stattdessen normale Prüfung der Zertifikatskette, https verpflichtend. Der Zugangsschlüssel des Terminals bleibt zusätzlich bestehen (zwei Stufen).
- Änderung von Adresse, Kopplungsart oder Token entfernt (wie heute bei Adressänderung) alte Schlüssel/Token, die nicht neu eingegeben wurden.
- „Verbindung prüfen“ unterscheidet Cloudflare-Meldungen (Access verweigert 403, Tunnel offline/1033, Zeitüberschreitung) von Fehlern des Terminals und zeigt sie in Klartext.
- Schutz vor Server-seitiger Anfragefälschung (SSRF): gleiche Adressprüfung wie heute; bei Cloudflare nur öffentliche Hostnamen, keine Loopback-/Privatadressen.

## Technik
- Migration: Spalten `link_mode` (`direct`|`cloudflare`, Vorgabe `direct`), `cf_client_id_enc`, `cf_client_secret_enc` an `kiosk_terminals` (Nummer gegen origin/main prüfen, Prüfsumme, nie bestehende Migrationen ändern, zweimal gegen frische Docker-Postgres).
- Schreibende Wege bleiben unter dem Recht „HMI einrichten ohne Abteilungsbegrenzung“ (canManageKiosk) mit gateRules; Fehlertexte über database.UserError.
- Tests: Kopfzeilen werden gesendet, kein Pinning im Cloudflare-Modus, http abgelehnt, Secret nie in Antwort/Protokoll, Meldungsunterscheidung, Direktmodus unverändert.

## Handbuch
- Schritt-für-Schritt-Anleitung: Cloudflare-Tunnel auf dem Terminal (`cloudflared`), Hostname, Access-Anwendung mit Richtlinie „Service Auth“, Service-Token anlegen, Werte im PDH eintragen, „Verbindung prüfen“. Hinweis: Der Zugang ist Zusatzfunktion.
- CHANGELOG (### Neu/Sicherheit).
