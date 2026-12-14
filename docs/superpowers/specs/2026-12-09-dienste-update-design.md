# Updates der Zusatzdienste (Grafana, code-server, n8n, pgAdmin, Ollama und weitere) – Entwurf
> **Stand 09.12.2026 – Umfang verkleinert (Entscheidung des Anwenders: „Jetzt nur melden, Knöpfe nach 12.12.“, dazu „Melden mit kompletten Befehl für die Aktualisierung“).** Mit 0.82.138 **meldet** das PDH nur neue Versionen und zeigt je Dienst den fertigen, kopierbaren Befehl für diesen Server; es führt nichts selbst aus. Alles unten zu Aktualisieren per Knopf, Zurück, Rückfrage mit Einmal-Token, Auftragsspeicher, Sicherung, `systemd-run`, Ollama-Download, Image-Pull/Bau, Automatik und Wartungsfenster ist **Ausblick** (nach dem 12.12.2026, nicht gebaut, aus dem Code entfernt) und gilt nicht für diese Version. Die Befehle baut der Agent (`cmd/update-agent/svc_cmd.go`) mit einfachen Anführungszeichen um jeden erkannten Wert; enthält ein Wert Steuerzeichen, steht „Befehl nicht sicher darstellbar“. Das Recht heißt „Updates der Zusatzdienste sehen“.

Stand 09.12.2026. Vorbild: `docs/superpowers/specs/2026-12-07-cloudflared-update-design.md`
(cloudflared-Update, `cmd/update-agent/cfd_*.go`, `internal/web/cloudflared_update.go`,
`cloudflared_watch.go`).

## Wunsch (wörtlich)

„Baue auch eine Updatefunktion für Grafana, Codeserver, n8n usw ein“ – „dies als nächstes umsetzen“.

Entscheidungen des Anwenders (09.12.2026):
- Auslöser: **Knopf + Automatik** – Knopf „Jetzt aktualisieren“ und je Dienst ein Schalter
  „automatisch im Wartungsfenster“, frühestens 3 Tage nach Erscheinen; Hauptversionssprünge nur
  per Knopf.
- n8n und pgAdmin (eigenes Compose-Projekt des Anwenders): **das PDH aktualisiert über Compose**
  (sichern, neues Image, nur dieser Dienst, prüfen, bei Fehler zurück).
- Umfang: **Grafana, code-server, n8n + pgAdmin, Ollama – „alle und neu dazukommende“.**

## Bestand

- Grafana: Container `pdh-grafana`, Image fest `grafana/grafana-oss:11.2.0`
  (`scripts/install-grafana.sh`, `PDH_GRAFANA_IMAGE`, `compose.yaml`).
- code-server: Container `pdh-codeserver`, gebaut aus `Dockerfile` Stufe `codeserver`
  (`FROM codercom/code-server:4.96.4`), `scripts/install-code-server.sh`.
- n8n, pgAdmin: Container `pdh-admin-n8n`, `pdh-admin-pgadmin` aus dem Compose-Projekt des
  Anwenders (Labels `com.docker.compose.project.working_dir`, `…service`); das PDH kennt sie nur in
  `scripts/configure-pdh-admin-tools.sh` und für die Ausfallsicherung (`cmd/update-agent/dr_apps.go`).
- Ollama: vom PDH nicht verwaltet; auf 10.10.0.202 als Programm mit systemd-Dienst `ollama`
  (offizielles Installationsskript, `/usr/local/bin/ollama`), kann anderswo auch als Container laufen.
- Nextcloud, ESPHome, cloudflared haben eigene Updates – **bleiben unverändert**, erscheinen in der
  neuen Liste nicht doppelt (nur Verweis auf ihre Karte).
- Kein Recht, keine Anzeige der laufenden Version, keine Abfrage neuer Versionen.

## Lösung

### Erkennung („alle und neu dazukommende“)

Der Update-Agent listet bei jeder Statusabfrage (Zwischenspeicher wie `cfdStatCacheTTL`):
1. **Alle Docker-Container** des Rechners (`docker ps -a --format json`, `docker inspect`), außer
   denen, die schon ein eigenes Update haben (cloudflared, ESPHome-Bau, Nextcloud) und außer
   kurzlebigen (ohne Neustart-Regel und nicht laufend).
2. **Ollama als Programm**, wenn `systemctl is-active ollama` bzw. die Einheit existiert.

Je Eintrag eine **Update-Art**:
- `pdh-script` – vom PDH installierte Container (`pdh-grafana`, `pdh-codeserver`): Update über das
  jeweilige Installationsskript mit neuer Version (`PDH_GRAFANA_IMAGE=…`, für code-server Build-Arg
  der Basisversion; Dockerfile so ändern, dass die Basis per `ARG CODESERVER_VERSION` wählbar ist,
  Vorgabe weiter 4.96.4). Die gewählte Version merkt sich die `.env`
  (`PDH_GRAFANA_IMAGE`, `PDH_CODESERVER_VERSION`), damit das PDH-Update sie nicht zurückdreht –
  `install_update.sh` liest sie.
- `compose` – Container mit Compose-Labels: Update nur dieses Dienstes
  (`docker compose -f <Datei> -p <Projekt> pull <dienst>` und `up -d --no-deps <dienst>`). Ist das
  Image mit fester Version eingetragen (z. B. `n8nio/n8n:1.70.0`), wird **genau diese Zeile** in der
  Compose-Datei ersetzt – nur wenn der Image-Text im Block des Dienstes genau einmal vorkommt;
  sonst Art `nur-melden` mit Grund. Die Compose-Datei wird vorher gesichert.
- `binary` – Ollama als Programm: Release von GitHub (`ollama/ollama`, Archiv für die Architektur,
  Prüfsumme aus der Release-Datei), Austausch des Programms wie bei cloudflared, Neustart der Einheit.
- `nur-melden` – alles andere (z. B. per `docker run` angelegte fremde Container): Anzeige der
  laufenden und neuesten Version, kein Knopf (Grund steht dabei).

### Versionen

- Laufende Version: Image-Tag und Digest aus `docker inspect`; zusätzlich, wo bekannt, die Version
  des Programms (Grafana `/api/health` → `version`, Ollama `/api/version`, code-server `--version`).
- Neueste Version: Registry-Abfrage (Docker Hub und jede OCI-Registry v2 mit anonymem Token, z. B.
  ghcr.io): Tags lesen, nur Tags **derselben Art** wie der laufende (gleiche Endung wie `-alpine`,
  nur Versionsnummern, keine `rc/beta/nightly`), höchste Version. Läuft ein beweglicher Tag
  (`latest`, `stable`, `1`), wird der Digest verglichen („neuer Stand von latest“).
- Erscheinungsdatum: Docker Hub `last_updated`, GitHub `published_at`; sonst der Zeitpunkt, an dem
  das PDH die Version zum ersten Mal sah. **Automatik frühestens 3 Tage danach.**
- **Hauptversion:** erste Zahl größer als die laufende → nur per Knopf, Anzeige „Hauptversion –
  Hinweise des Herstellers lesen“.
- Abfrage höchstens alle 6 Stunden je Image (Knopf „Jetzt prüfen“ sofort, mit Mindestabstand wie
  `cfdCheckMin`), ohne Internet still ohne Fehler im Protokoll-Lärm (eine Zeile je Tag).

### Ablauf eines Updates (Agent, als root, wie `cfd_job.go`)

Ein Auftrag zur Zeit je Rechner (Sperre wie `lockTake`/`lockShort`), Schritte mit Text für die
Oberfläche, Abbruch bis vor dem Austausch:
1. Prüfen (Platz auf der Platte, Dienst läuft, Image der Zielversion ziehbar – `docker pull` vorab).
2. **Sichern:** Dienst anhalten, die gemounteten Volumes/Ordner (`docker inspect` Mounts, wie
   `dr_apps.go`) als tar nach `/var/lib/pdh/svc-backup/<dienst>/<Zeit>/` (die letzten 2 behalten),
   Compose-Datei bzw. `.env`-Werte, alte Image-Referenz (Digest). Bei Ollama nur das Programm (die
   Modelle bleiben, keine Sicherung der Modelle – zu groß).
3. Austauschen (je Art, siehe oben), starten.
4. **Prüfen** bis 3 min: Container läuft und bleibt 60 s ohne Neustart; Docker-Healthcheck „healthy“,
   wenn vorhanden; bekannte Gesundheitsadressen (Grafana `/api/health`, code-server `/healthz`,
   n8n `/healthz`, pgAdmin `/misc/ping`, Ollama `/api/version`).
5. Fehler → **automatisch zurück**: anhalten, Volumes aus der Sicherung zurück, alte Image-Referenz
   bzw. Compose-Datei/Programm zurück, starten, prüfen; Version als „gescheitert“ vermerken (Automatik
   versucht sie nicht erneut, Knopf schon).
6. Knopf „Zurück zur vorigen Version“ für das letzte erfolgreiche Update (mit Daten aus der
   Sicherung, Rückfrage mit Warnung, dass seitdem Geändertes verloren geht).

Im **Verbund** (`haCluster`): wie cloudflared vorerst nur Anzeige mit Hinweis „im Verbund kommt das
später“, kein Knopf, keine Automatik (die Dienste laufen heute auf dem Einzelserver).

### Automatik

Je Dienst Schalter „automatisch im Wartungsfenster“ (Vorgabe aus; für `pdh-script` an). Das
vorhandene Wartungsfenster (`cmd/update-agent/window.go`) führt fällige Updates nacheinander aus: nur
Nebenversionen und Korrekturen, frühestens 3 Tage nach Erscheinen, nie eine als gescheitert
vermerkte Version. Neu erkannte Container erscheinen mit Automatik aus.

### Oberfläche

Server-Einstellungen, neue Karte **„Zusatzdienste und Updates“** neben „Cloudflare-Tunnel“ (htmx-
Fragment wie `cloudflared_update.go`): Tabelle Dienst | Art | läuft | neueste | Stand (aktuell, Update
verfügbar, Hauptversion, nur melden, gescheitert) | Schalter Automatik | Knopf. Laufender Auftrag
mit Schritten und Fortschritt; Rückfrage vor dem Start (Token wie bei cloudflared). Am Handy
untereinander. Statusleiste: Warnung bei gescheitertem Update (wie `cloudflared_watch.go`). Auf der
Seite „Dienste“ (`services.go`) neben einem eingebundenen Dienst ein kleines Schild „Update
verfügbar“ nur für Personen mit dem Recht.

### Rechte

Neues Recht **`system.service_update`** („Zusatzdienste aktualisieren“, Kategorie wie
`system.cloudflare`), per Migration **271** an alle Rollen, die `system.cloudflare` haben
(Rollen- und Einzelrechte mit `granted` und Abteilung übernehmen). Ansehen der Karte und Knöpfe
brauchen es (überall, `osEverywhere`-Muster); Gate-Regeln für die neuen Routen. Kein Lesen von
Zugangsdaten aus Compose- oder `.env`-Dateien in Antworten oder Protokoll (Werte nie ausgeben,
nur Image-Zeile ändern).

### Pflichtteile

Handbuch (Kapitel Server/„Versionen & Updates“, So-geht's-Schritte, Skizze in
`help_figures.gohtml`), CHANGELOG, VERSION (nächste Korrekturversion), Übersetzungen, beide Stile,
hell/dunkel, beide Rahmen, AGENTS.md neuer Punkt. Tests: Agent mit Fake-Docker/Fake-Registry wie
`cfd_fake_test.go` (Tag-Auswahl, Hauptversion, beweglicher Tag, Compose-Zeile genau einmal, Rückfall
bei Gesundheitsfehler, Sperre, Automatik 3 Tage, gescheiterte Version), Web (Recht, Rückfrage, Gate).

## Nicht im Umfang

Updates im Verbund; Sicherung der Ollama-Modelle; fremde `docker run`-Container neu anlegen (nur
melden); Nextcloud/ESPHome/cloudflared (haben eigene Updates).
