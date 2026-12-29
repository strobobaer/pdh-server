# PDH – Pulse Data Hub

PDH Server ist das Backend und die Web-Oberflaeche fuer den **PDH – Pulse Data Hub**. Das Projekt stellt eine modulare HTTP-API und Web-UI fuer betriebliche Daten bereit, unter anderem fuer Benutzer, Schichten, Lagerorte, Infrastruktur, Tickets, Stoerungen, IT, Checklisten, Anhaenge, Zeiterfassung, Wartung und Inventar.

## Inhalt

- [Funktionsumfang](#funktionsumfang)
- [Technik-Stack](#technik-stack)
- [Projektstruktur](#projektstruktur)
- [Voraussetzungen](#voraussetzungen)
- [Installation](#installation)
- [Konfiguration](#konfiguration)
- [Datenbank einrichten](#datenbank-einrichten)
- [Migration ausfuehren](#migration-ausfuehren)
- [Server starten](#server-starten)
- [API-Endpunkte](#api-endpunkte)
- [Web-UI](#web-ui)
- [Deployment mit systemd](#deployment-mit-systemd)
- [Microsoft-365-Verknüpfung](docs/microsoft-365.md)
- [IP-Adresse des Servers wechseln](docs/ip-wechsel.md)
- [Entwicklung](#entwicklung)
- [Sicherheitshinweise](#sicherheitshinweise)
- [Bekannte Bremskloetze](#bekannte-bremskloetze)
- [Troubleshooting](#troubleshooting)

## Funktionsumfang

Aktuell registrierte Module:

- `users` - Benutzer, Login, Registrierung, Rollen
- `storage` - Lagerorte und Lagerstruktur
- `shifts` - Schichtmodelle und Schichtzuweisungen
- `infrastructure` - Bauwerke, Linien, Anlagen und Geraete
- `tickets` - Tickets und Aufgaben
- `faults` - Stoerungen mit optionalem Copilot
- `time` - Zeiterfassung
- `maintenance` - Wartung
- `it` - IT-Modul
- `inventory` - Inventar
- `attachments` - Anhaenge und Uploads
- `checklists` - Checklisten
- Web-UI unter `/`
- statische Uploads unter `/uploads/`

## Technik-Stack

- Go `1.27`
- PostgreSQL
- `github.com/go-chi/chi/v5` fuer Routing
- `github.com/jackc/pgx/v5` fuer PostgreSQL
- `github.com/golang-jwt/jwt/v5` fuer JWT-Authentifizierung
- `github.com/rs/zerolog` fuer Logging
- `github.com/spf13/viper` fuer Konfiguration
- `golang.org/x/crypto/bcrypt` fuer Passwort-Hashes
- `github.com/anthropics/anthropic-sdk-go` fuer den Copilot (Claude)
- Go HTML Templates fuer die Web-UI

## Projektstruktur

```text
.
├── cmd/server/                 # Einstiegspunkt des HTTP-Servers
├── internal/core/               # Kernmodule: users, shifts, storage, infrastructure
├── internal/modules/            # Fachmodule: faults, inventory, maintenance, tickets, timetracking, it, attachments, checklists
├── internal/web/                # Web-Handler
├── web/templates/               # Go HTML Templates
├── migrations/                  # SQL-Migrationen
├── pkg/config/                  # Konfiguration ueber .env, config.yaml und ENV
├── pkg/database/                # PostgreSQL-Verbindung
├── pkg/logger/                  # Logging
├── pkg/middleware/              # HTTP-Middleware, Auth, CORS
├── pkg/response/                # JSON/Error-Responses
├── .env.example                 # Beispielkonfiguration
├── go.mod
└── Makefile
```

## Voraussetzungen

Auf dem Zielsystem werden benoetigt:

- Linux-Server oder Entwicklungsmaschine
- Go `1.27` oder neuer – ab Go 1.21 laedt `go build` die passende Version selbst nach (`GOTOOLCHAIN=auto`, nutzen auch die Update-Skripte)
- PostgreSQL
- Git
- Make
- Optional: Ollama fuer lokalen Copilot-Betrieb

### Debian/Ubuntu installieren

```bash
sudo apt update
sudo apt install -y git make postgresql postgresql-contrib
```

Go pruefen:

```bash
go version
```

## Installation

**Neuer Server (Ubuntu 24.04 oder neuer, Debian 13) mit einem Befehl** – prüft die
Voraussetzungen, fragt die Einstellungen in Dialogen ab und installiert PDH, Datenbank
und die gewählten Zusatzdienste:

```bash
curl -fsSLO https://raw.githubusercontent.com/strobobaer/pdh-server/main/scripts/pdh-erstinstallation.sh && sudo bash pdh-erstinstallation.sh
```

Danach im Browser `http://<server>:8090/setup` öffnen. Den Einrichtungscode zeigt
`sudo cat /opt/pdh-server/setup-code.txt`. Bis dahin antwortet `/health` absichtlich mit
HTTP 503 und `"status":"setup"`.

Von Hand: Repository klonen:

```bash
git clone https://github.com/strobobaer/pdh-server.git
cd pdh-server
```

Abhaengigkeiten laden:

```bash
go mod tidy
```

Konfiguration vorbereiten – entweder von Hand:

```bash
cp .env.example .env
nano .env
```

**oder per Einrichtungsassistent:** PDH einfach ohne `.env` starten. Fehlt das
JWT-Secret, wird es automatisch erzeugt. Ist keine Datenbank erreichbar oder gibt
es noch keinen Benutzer, öffnet sich unter `http://<server>:8090/setup` der
Einrichtungsassistent:

1. Einrichtungscode eingeben – er steht im Server-Protokoll und in `setup-code.txt`.
2. Datenbank: *Automatisch anlegen* (mit dem PostgreSQL-Administrator, z. B. `postgres`,
   legt PDH einen eigenen Benutzer mit Zufallspasswort und die Datenbank an) oder
   *vorhandene Zugangsdaten* eintragen (eine fehlende Datenbank wird angelegt).
3. Ersten Administrator und öffentliche Adresse angeben – fertig.

In der `.env` (bzw. `PDH_ENV_FILE`) bleiben nur der Datenbank-Zugang und der automatisch
erzeugte Schlüssel `PDH_SETTINGS_KEY`. Alle übrigen Einstellungen liegen in der Datenbank
(Tabelle `server_settings`, Geheimnisse AES-verschlüsselt) und werden unter
**Verwaltung → Server-Einstellungen** gepflegt. Eine bestehende `.env` wird beim Start
automatisch übernommen: Werte, die noch nicht in der Datenbank stehen, werden übertragen und
in der Datei auskommentiert (Sicherungskopie `.env.bak-…`). Von außen gesetzte
Umgebungsvariablen (Docker `.env.docker`, systemd) haben Vorrang und sind dort nur lesbar. In
Docker liegt die Datei unter `/app/config/pdh.env` im Volume `pdh_config`. **Die Datei mit
`PDH_SETTINGS_KEY` gehört in jede Sicherung** – ohne sie sind verschlüsselte Werte nach einer
Wiederherstellung auf einem anderen Server nicht lesbar.

## Konfiguration

Die Konfiguration wird in dieser Reihenfolge geladen:

1. `.env`
2. `config.yaml`, falls vorhanden
3. echte Umgebungsvariablen mit Prefix `PDH_`

Umgebungsvariablen haben die hoechste Prioritaet.

Wichtige Variablen:

```env
PDH_SERVER_HOST=0.0.0.0
PDH_SERVER_PORT=8090
PDH_SERVER_ENV=development

PDH_DATABASE_HOST=localhost
PDH_DATABASE_PORT=5432
PDH_DATABASE_USER=pdh
PDH_DATABASE_PASSWORD=SicheresPasswortAendern
PDH_DATABASE_NAME=pdh
PDH_DATABASE_SSLMODE=disable

PDH_AUTH_JWTSECRET=AENDERN-min32zeichen-openssl-rand-hex-32
PDH_AUTH_TOKENDURATION=24

PDH_COPILOT_BACKEND=ollama
PDH_COPILOT_OLLAMAURL=http://localhost:11434
PDH_COPILOT_MODEL=llama3.2
PDH_COPILOT_ANTHROPICKEY=
```

JWT-Secret erzeugen:

```bash
openssl rand -hex 32
```

Den ausgegebenen Wert in `.env` bei `PDH_AUTH_JWTSECRET` eintragen.

## Datenbank einrichten

PostgreSQL-Benutzer und Datenbank anlegen:

```bash
sudo -u postgres psql
```

In der PostgreSQL-Konsole:

```sql
CREATE USER pdh WITH PASSWORD 'SicheresPasswortAendern';
CREATE DATABASE pdh OWNER pdh;
\q
```

Verbindung testen:

```bash
psql "postgres://pdh:SicheresPasswortAendern@localhost:5432/pdh?sslmode=disable"
```

## Migration ausfuehren

Migrationen liegen im Ordner `migrations/`.

Beispiel fuer die Core-Migration:

```bash
psql "postgres://pdh:SicheresPasswortAendern@localhost:5432/pdh?sslmode=disable" \
  -f migrations/001_core_schema.up.sql
```

Falls weitere Migrationen vorhanden sind, diese in numerischer Reihenfolge ausfuehren.

Hinweis: Ein automatischer Migration-Runner ist derzeit noch nicht enthalten.

## Server starten

Mit Makefile:

```bash
make run
```

Oder direkt:

```bash
go run ./cmd/server/...
```

Standardadresse:

```text
http://localhost:8090
```

Healthcheck:

```bash
curl http://localhost:8090/health
```

Erwartete Antwort:

```json
{
  "service": "pdh",
  "status": "ok",
  "version": "0.8.0"
}
```

## API-Endpunkte

Basis-Pfad:

```text
/api/v1
```

Registrierte Routen:

```text
GET  /health

POST /api/v1/users/login
POST /api/v1/users/register   (nur mit Berechtigung system.manage_users, nur Rollen unter der eigenen)
GET  /api/v1/users/           (nur mit Berechtigung system.manage_users)
GET  /api/v1/users/{id}       (eigenes Konto; andere nur mit system.manage_users)
DEL  /api/v1/users/{id}       (deaktivieren; nur mit system.manage_users, nur niedrigerer Rang)

/api/v1/storage
/api/v1/shifts
/api/v1/infrastructure
/api/v1/tickets
/api/v1/faults
/api/v1/time
/api/v1/maintenance
/api/v1/it
/api/v1/inventory
/api/v1/attachments
/api/v1/checklists
```

Geschuetzte Endpunkte erwarten einen Bearer-Token:

```bash
curl -H "Authorization: Bearer <TOKEN>" http://localhost:8090/api/v1/users/
```

Konten bearbeiten (Rolle, Kartennummer, Vorgesetzter) geht nur in der Oberfläche; die
Kartennummer steht in keiner Antwort.

`/api/v1/inventory` und `/api/v1/storage` lesen nur Benutzer mit einem Lager-Recht
(sonst `403`) und nur, was sie auch auf den Lagerseiten sehen: Teile und Lagerorte
einer anderen Abteilung antworten mit `404`. Beim Ändern eines Teils
(`POST /api/v1/inventory/{id}`) alle Felder mitschicken; was fehlt, wird geleert,
nur die Anlage bleibt ohne Angabe stehen. Einzelheiten im Handbuch, Kapitel „Ersatzteile“.

## Web-UI

Die Web-UI wird unter `/` gemountet.

```text
http://localhost:8090/
```

Vorlagen (`web/templates`), Uebersetzungen (`web/i18n`), Symbole und Skripte (`web/static`) und Migrationen
(`migrations`) sind in das Programm eingebettet (`programfiles.go`, `assets.go`). Der Quellordner daneben spielt im
Betrieb keine Rolle – so startet das PDH auch mitten in einem Update.

Nur fuer die Entwicklung: `PDH_DEV_FILES=.` liest Vorlagen, Uebersetzungen und Migrationen aus dem angegebenen Ordner
(`make run` setzt das). Geaenderte Seiten wirken dann beim naechsten Aufruf, die gemeinsamen Bausteine nach einem Neustart.
Nie im Betrieb setzen: Mit `PDH_SERVER_ENV=production` ignoriert das PDH den Schalter und meldet ihn als Fehler im Protokoll.

Uploads werden lokal im Ordner `uploads/` gespeichert und unter `/uploads/` ausgeliefert.

## Deployment mit systemd

Binary bauen:

```bash
make build
```

Oder direkt:

```bash
go build -o bin/pdh ./cmd/server/...
```

Beispiel-Service erstellen:

```bash
sudo nano /etc/systemd/system/pdh.service
```

Inhalt:

```ini
[Unit]
Description=PDH Server
After=network.target postgresql.service

[Service]
Type=simple
WorkingDirectory=/opt/pdh-server
ExecStart=/opt/pdh-server/bin/pdh
Restart=always
RestartSec=5
EnvironmentFile=/opt/pdh-server/.env
User=pdh
Group=pdh

[Install]
WantedBy=multi-user.target
```

Dienst aktivieren:

```bash
sudo systemctl daemon-reload
sudo systemctl enable pdh
sudo systemctl start pdh
sudo systemctl status pdh --no-pager -l
```

Den Update-Agent einmalig automatisch einrichten (installiert fehlende Git-/Go-/OpenSSL-Pakete, erzeugt das Agent-Token, baut die Binaries und aktiviert den lokalen systemd-Dienst):

```bash
chmod +x install-update-agent.sh
sudo ./install-update-agent.sh
```

Danach können Administratoren Updates unter **Core-Einstellungen** prüfen und installieren. Automatische Prüfungen installieren keine Updates. Der systemd-Agent läuft mit Root-Rechten, ist aber ausschließlich an `127.0.0.1:8091` gebunden und startet nur das feste `install_update.sh`-Skript.

Logs anzeigen:

```bash
journalctl -u pdh -f
```

## Ausfallschutz

Unter **Server-Einstellungen → Ausfallschutz** sichert der Server (systemd-Installation mit
Update-Agent) laufend Datenbank (Grundsicherung + WAL-Archiv), Dateien und Konfiguration von
PDH, Nextcloud und n8n auf ein Netzlaufwerk. `scripts/pdh-restore.sh` baut daraus einen neuen
Server auf, optional auf einen Zeitpunkt (`--time`). Einzelheiten im Handbuch, Kapitel
„Ausfallschutz & Wiederaufbau“.

## Entwicklung

Formatieren:

```bash
gofmt -w .
```

Abhaengigkeiten aufraeumen:

```bash
make tidy
```

Bauen:

```bash
make build
```

Starten:

```bash
make run
```

Aenderungen pushen:

```bash
make push
```

Ende-zu-Ende-Test Kiosk-Terminal (echter Client gegen echte hmi-kiosk-Fernbefehle über TLS, Build-Tag `e2e`): im hmi-kiosk-Repository `PDH_DIR=<dieses Repository> bash test/pdh-e2e/run.sh` (Docker).

## Sicherheitshinweise

Vor produktivem Einsatz pruefen:

1. `PDH_AUTH_JWTSECRET` muss zufaellig und mindestens 32 Zeichen lang sein.
2. `PDH_SERVER_ENV` sollte in Produktion auf `production` gesetzt werden.
3. CORS sollte nicht dauerhaft mit `*` betrieben werden.
4. Die oeffentliche Registrierung sollte fuer interne Installationen eingeschraenkt werden.
5. Datenbankpasswoerter duerfen nicht committed werden.
6. Fuer externe Datenbankverbindungen sollte SSL aktiviert werden.
7. Backups fuer PostgreSQL einrichten.
8. Der Ordner `uploads/` sollte nicht ins Repository committed werden.
9. Branch Protection fuer `main` ist empfohlen.

## Bekannte Bremskloetze

- Noch kein Dockerfile vorhanden.
- Noch keine `docker-compose.yml` vorhanden.
- Noch kein automatischer Migration-Runner vorhanden.
- CORS sollte fuer Produktion konfigurierbar gemacht werden.
- Registrierung ist aktuell als oeffentliche Route dokumentiert und sollte fuer interne Installationen geprueft werden.
- Upload-Speicherung erfolgt lokal im Dateisystem.

## Troubleshooting

### Fehler: Datenbank nicht erreichbar

Pruefen:

```bash
sudo systemctl status postgresql
psql "postgres://pdh:SicheresPasswortAendern@localhost:5432/pdh?sslmode=disable"
```

### Fehler: JWT ungueltig

Pruefen:

- Ist `PDH_AUTH_JWTSECRET` gesetzt?
- Wurde der Server nach Aenderung der `.env` neu gestartet?
- Wird der Header korrekt gesendet?

```text
Authorization: Bearer <TOKEN>
```

### Fehler: Port belegt

```bash
sudo ss -tulpn | grep 8090
```

Anderen Port setzen:

```env
PDH_SERVER_PORT=8091
```

### Fehler: Templates koennen nicht geladen werden

Pruefen, ob die Datei vorhanden ist:

```bash
ls -la web/templates/base.gohtml
```

Wenn der Dienst per systemd laeuft, muss `WorkingDirectory` auf das Repository-Verzeichnis zeigen.

### Fehler: Migration wurde schon ausgefuehrt

Einige Migrationen koennen `CREATE TABLE`-Statements ohne `IF NOT EXISTS` enthalten. Wenn Tabellen bereits existieren, muss die Datenbank bereinigt oder eine Folgemigration erstellt werden.

## Lizenz

PDH steht unter der **GNU Affero General Public License, Version 3 oder später**
(SPDX: `AGPL-3.0-or-later`).

- [LICENSE](LICENSE) – voller Lizenztext
- [COPYING.md](COPYING.md) – Urheberrecht und Kurzfassung
- [LICENSE-EXCEPTION.md](LICENSE-EXCEPTION.md) – Ausgaben, die PDH erzeugt
  (SCL-Bausteine, ESPHome-YAML, Berichte, Exporte, PDF, Etiketten, E-Mails),
  gehören dem Anwender; die AGPL gilt für sie nicht
- [THIRD_PARTY_LICENSES.md](THIRD_PARTY_LICENSES.md) – Lizenzen der
  Fremdbestandteile

Quellcode: <https://github.com/strobobaer/pdh-server>

**Marken:** SAP Fiori, Microsoft Fluent und Windows, Siemens TIA Portal und
SIMATIC, Nextcloud, ESPHome, Home Assistant, Grafana, Tailscale, Cloudflare,
Ubiquiti UniFi, TP-Link Omada, n8n und Anthropic Claude sind Marken ihrer
Inhaber. PDH ist mit ihnen nicht verbunden. Die Namen stehen hier nur, um zu
beschreiben, womit PDH zusammenarbeitet oder woran sich die Oberfläche anlehnt.

**n8n** steht unter der *Sustainable Use License* und ist keine
Open-Source-Software. PDH liefert n8n nicht mit; es leitet nur Anfragen an eine
getrennt installierte n8n-Instanz weiter.

## Added an Ubuntu Docker deployment for PDH:

Dockerfile builds the server into a non-root Ubuntu 24.04 image with a health check.
compose.yaml starts PDH and PostgreSQL, waits for database readiness, and persists database data and uploads.
install-docker.sh installs Docker on Ubuntu, generates database and JWT secrets on first run, then builds and starts the services.
Docker installation guide covers installation, updates, stopping, and data removal.
To install on Ubuntu, run chmod +x install-docker.sh && ./install-docker.sh from the repository directory. Editor diagnostics found no errors; I couldn’t run the Docker build or Compose validation because the available terminal is outside this virtual workspace.

