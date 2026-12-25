# Entwurf: alle Logs unter „Protokoll ansehen“

Stand 24.12.2026 · **vom Anwender bestätigt** (Weg A, nur angelegte Geräte, 30 Tage / 2 GB)

## Worum es geht

Unter **Server-Einstellungen → Protokoll ansehen** sollen alle Logs mit Filter zu finden sein (Anwender
24.12.2026): das PDH selbst, die Dienste daneben, die Zusatzdienste und die Meldungen der Geräte im Netz.

## Stand heute

- Die Seite zeigt nur das Protokoll des PDH aus eigenen Tagesdateien, mit Filter, Live-Ansicht und Download
  (`internal/web/server_logs.go`).
- Auf `pipi` laufen daneben u. a. Update-Agent, nginx, PostgreSQL, Cloudflare-Tunnel, Tailscale, WireGuard,
  Valkey, Ausfallschutz und Docker-Dienste. Deren Logs sieht man nur an der Konsole.
- Der PDH-Dienst läuft als Benutzer `pdh`; der Update-Agent führt Aufgaben mit mehr Rechten aus.
- Einen Syslog-Empfang gibt es nicht (bisher Listenpunkt 10).

## Ziele

- Eine Seite, ein Filter: Auswahl **Quelle** (mehrere), dazu Zeitraum, Stufe, Suchbegriff wie heute.
- Mehrere Quellen erscheinen zeitlich gemischt, jede Zeile nennt ihre Quelle.
- Herunterladen (CSV/JSON) auch für die neuen Quellen.

## Nicht-Ziele

- Keine Alarme oder Regeln auf Log-Zeilen, keine Diagramme.
- Keine freie Wahl beliebiger Dateien oder Dienste; nur eine feste Liste.
- Logs werden nicht verändert oder gelöscht.

## Wege

| Weg | Dafür | Dagegen |
|---|---|---|
| **A: Dienst-Logs beim Ansehen frisch holen, nur Geräte-Meldungen speichern** | nichts doppelt, wenig Platz, Verlauf wie am Server | so weit zurück, wie der Server selbst aufbewahrt |
| B: alles laufend in PDH-Dateien kopieren | eine Aufbewahrungsfrist für alles, schneller Filter | doppelter Speicher, ständiger Sammeldienst |
| C: eigener Log-Server (Loki/Grafana) | stark bei großen Mengen | weiterer Dienst, Filter nicht in dieser Seite |

**Empfehlung: A.**

## Lösung

### Paket 1: Dienste am Server
Der Update-Agent liefert auf Anfrage die Zeilen einer Quelle für einen Zeitraum (`journalctl` bzw.
`docker logs`). Quellen: Update-Agent, nginx, PostgreSQL, Cloudflare-Tunnel, Tailscale, WireGuard, Valkey,
Ausfallschutz und das Nextcloud-Protokoll (Anwender 25.12.2026: „Nextcloud nicht vergessen“). Höchstens 5000 Zeilen je Abfrage, mit Hinweis, wenn mehr da wären. Ohne Agent (Docker-Testsystem)
sind die Quellen grau mit Grund.

### Paket 2: Zusatzdienste
Grafana, n8n, code-server und Gitea, soweit eingerichtet, auf demselben Weg.

### Paket 3: Geräte im Netz (Syslog)
Das PDH nimmt Syslog an (UDP und TCP, Port 514), speichert es in eigenen Tagesdateien und zeigt es hier und am
IT-Asset. Schutz: Grenze je Absender, lange Zeilen gekürzt, Gesamtgröße begrenzt.

## Rechte und Datenschutz

- Wie heute: nur Administratoren mit „Server-Protokoll ansehen“. Die Meldungen eines Geräts am IT-Asset sieht
  zusätzlich, wer das Gerät sehen darf und ein neues Recht „Geräte-Meldungen ansehen“ hat.
- Kennwörter, Schlüssel und Token werden vor der Anzeige unkenntlich gemacht.
- Datenbank-Logs können Inhalte aus Abfragen enthalten; sie sind deshalb nie Teil der Voreinstellung.

## Entschieden (Anwender 24.12.2026)

1. **Weg A:** Dienst-Logs werden beim Ansehen frisch geholt.
2. **Geräte-Meldungen** nur von Geräten, die als IT-Asset mit Adresse angelegt sind; alle anderen werden verworfen.
3. **Aufbewahrung** der Geräte-Meldungen: 30 Tage und höchstens 2 GB.

## Dem Bau überlassen

Aussehen der Quellenauswahl, Zerlegen der Zeilen in Zeit und Stufe, Aufbau der Schnittstelle zum Agenten.
