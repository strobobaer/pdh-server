# Bauplan: Internetzugang, Etappe 1 (0.82.506)

Entwurf: `../specs/2026-12-29-proxy-zertifikat-design.md` (bestätigt 29.12.2026). Nur Einzelserver, nur neuer Rahmen, keine Migration:
Maßgeblich ist der Server; die Datenbank hält in `app_settings` nur das letzte Prüfergebnis und Merker für Warnungen.

## Teile

1. **`internal/inet`** (ohne Datenbank, ohne Web): Zertifikate einlesen und prüfen (`certs.go`), feste Zielliste (`targets.go`),
   Verbindungsprobe mit eigener Einstufung (`probe.go`). Von Agent und Weboberfläche benutzt.
2. **Agent** (`cmd/update-agent/internet.go`, Skript `internet_script.sh` per `go:embed`):
   `GET /v1/internet/status`, `POST /v1/internet/probe`, `/apply`, `/confirm`, `/revert`. Der Agent prüft Zertifikate noch einmal selbst,
   schreibt nur nach `/run/pdh-internet` und startet das Skript als eigene Einheit. Probe in frischem Prozess (`pdh-update-agent internet-probe`),
   weil Go Zertifikate und Proxy je Prozess nur einmal liest.
3. **Skript `pdh-internet`** (`/usr/local/sbin`): `anwenden`, `bestaetigen`, `zurueck`, `aus`, `wecker`, `status`.
   Reihenfolge beim Anwenden: Sperre → Probe vorher → Sicherung → Zustand → **Wecker** → schreiben → Neustarts → Probe nachher → Frist.
   Der Wecker ist eine Einheit auf der Platte (übersteht den Neustart). „Anwenden“ hält eine Dateisperre; ist sie frei und der Zustand
   trotzdem „wird angewendet“, wurde der Lauf abgebrochen → sofort zurück.
4. **Weboberfläche** (`internal/web/internet_access.go`, `widgets/internet_access.gohtml`): Reiter „Internetzugang“ in den Server-Einstellungen,
   Rechte in `gateRules`, eigenes Kennwort beim Anwenden und Entfernen, Freigabeliste als Druckseite, Widget, tägliche Ablaufwarnung 60/30/7 Tage.
5. **Drumherum:** `install-esphome.sh` (Python nimmt die Systemzertifikate), Sperre gegen Updates während der Frist (`lockTake`),
   Handbuch, vier Sprachen, `CHANGELOG`, `VERSION`.
6. **Labor `deploy/lab/proxy/`:** Ubuntu und Debian mit systemd, aufbrechender Proxy, Ablauf als Skript.

## Prüfliste

- Einlesen: PEM, DER, mehrere, privater Schlüssel, Server-Zertifikat, abgelaufen, noch nicht gültig, schwach, kaputt.
- Probe: in Ordnung, unbekannter Aussteller, eigener Aussteller, 407, 403, kein DNS, Proxy tot, falscher Name.
- Labor: Anwenden und Bestätigen, Frist läuft ab, Neustart während des Anwendens und während der Frist, Verschlechterung, Notausgang ohne PDH,
  Docker mit und ohne Häkchen, fremde Datei bleibt, Verbund wird abgelehnt, `/etc` nach „aus“ wie vorher.
- `go vet`, Unit- und Integrationstests, Browser (Fiori/Fluent, hell/dunkel, Breiten).

## Abweichungen beim Bau (29.12.2026)

- Keine Migration: `app_settings` und der Zustand am Server genügen.
- Nach jeder Änderung der Zertifikate gilt das letzte Prüfergebnis nicht mehr (`inetLastProbe.stale`); die Karte bittet um eine neue Prüfung.
- Der Nextcloud-Schritt ist einzeln mit Nextcloud 35 geprobt; im Labor läuft er gegen ein nachgestelltes `occ`.

## Nach der Prüfung (29.12.2026)

- Anwenden und Aufträge, die als Kind des Update-Agenten laufen (Nextcloud-Update, Sicherung, Valkey, `pdh-ha`), schließen einander aus.
  Eine Rücknahme wartet mit dem Neustart auf einen laufenden Auftrag und bricht ihn nie ab. Eine offene Rücknahme sperrt höchstens 24 Stunden.
- Offene Nextcloud-Schritte stehen im Zustand (`nc_open`); der Wecker holt sie ohne Neustart nach, etwa einen Tag lang.
- Ein abgelehnter Auftrag steht in einer eigenen Datei (`hinweis`) und ändert den Zustand nicht. Die Phase `rejected` gibt es nicht mehr.
- Docker startet bei `aus` und bei `zurueck` nach dem Bestätigen nur mit `--docker` neu.
- Für Etappe 2: `set_certs` löscht einen leeren Ordner `/etc/pdh/internet` ganz. Sobald dort mehr liegt, darf es das nicht mehr.
