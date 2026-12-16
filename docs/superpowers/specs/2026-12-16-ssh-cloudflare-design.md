# SSH-Zugang über Cloudflare – Entwurf

Stand 16.12.2026, Entwurf zur Bestätigung durch den Anwender. Kein Code, keine Migration gebaut.
Ziel: Im Reiter „Cloudflare-Tunnel“ schaltet ein Haken den SSH-Zugang zum Server über den
bestehenden Cloudflare-Tunnel frei. Die Seite zeigt die Verbindungseinstellungen (Hostname,
fertiger `ssh`-Befehl, `~/.ssh/config`-Block), **nicht** Benutzer oder Kennwort.

## 1 Bestand (am Code gelesen)

- Der Tunnel ist **aus der Ferne verwaltet**: Token verschlüsselt in der Datenbank
  (`PDH_CLOUDFLARE_TUNNEL_TOKEN`), `pdh-ha`/Update-Agent installiert `cloudflared` mit dem Token.
  Es gibt keine lokale `config.yml`. Die Ziele (Ingress) liegen bei Cloudflare und werden über die
  API gelesen und geschrieben (`internal/integrations/cloudflare`: `TunnelConfig`, `PutTunnelConfig`;
  `cloudflare_api.go`: `CloudflareTunnelWeb`, `cfSetIngress` hält die Auffangregel am Ende,
  `cfKeepStrict`). Der Dienstentwurf `cfServiceRe` erlaubt schon `ssh://`.
- DNS: `CloudflareTunnelWeb` legt den CNAME auf `<Tunnel>.cfargotunnel.com` (Proxy an) selbst an;
  ein fremder vorhandener Eintrag wird nur mit Haken ersetzt.
- Recht `system.cloudflare` (Kategorie System & Sicherheit), Routen in `perm_gate.go`.
  Karte „cloudflared auf diesem Server“ (`cloudflared_update.go`, Agent `cfd_*.go`), Warnung
  „Tunnel gestört“ in der Statusleiste (`cloudflared_watch.go`, `cfdWarnFor`).
- **Nicht vorhanden:** jeder Bezug zu Cloudflare Access (Zero Trust); der API-Token braucht dafür
  zusätzliche Rechte. Kein sshd-Bezug im Code außer dem Installer (liest nur die SSH-Ports für ufw).

## 2 Wie der Zugang entsteht

1. Hostname wählen, Vorgabe `ssh.<Domain>` (Domain = Zone aus den Cloudflare-Einstellungen).
2. Ingress `ssh.<Domain>` → `ssh://127.0.0.1:22` **vor** der Auffangregel (vorhandener `cfSetIngress`),
   Port aus dem laufenden sshd gelesen (Agent, `sshd -T`), nicht geraten.
3. CNAME `ssh.<Domain>` → Tunnel, Proxy an (wie bisher).
4. Access-Anwendung (siehe 3) für genau diesen Hostnamen anlegen.
5. Ausschalten macht alles in umgekehrter Reihenfolge rückgängig (Ingress, CNAME, Access-App –
   nur was das PDH selbst angelegt hat, erkennbar am Kommentar „PDH: SSH“).

Zuerst wird der Zustand gelesen und nur ergänzt; fremde Einträge bleiben. Läuft kein sshd, gibt es
keinen Haken (Anzeige „sshd läuft nicht“ mit Befehl zum Installieren, das PDH installiert nichts).

## 3 Sicherheit (Kern)

SSH öffentlich hinter einer Cloudflare-Adresse ist das gefährlichste, was dieser Reiter freischalten
kann. Der Anwender nennt Benutzer und Kennwort als bekannt – also Kennwortanmeldung am sshd, das
macht den Zugang anfällig für Dauer-Ausprobieren (Brute Force). Deshalb:

**Empfehlung A (Pflicht): Cloudflare Access davor.** Der Haken schaltet nur frei, wenn für den
Hostnamen eine Access-Anwendung mit Richtlinie existiert. Das PDH legt sie an
(Typ „SSH“ / „self-hosted“, Richtlinie „Allow“ nur für eingetragene E-Mail-Adressen oder eine
Access-Gruppe, Sitzungsdauer 8 h). Ohne Access kann jeder aus dem Internet bis zum sshd und es
bleibt nur der Kennwortschutz – das lassen wir nicht zu.
- Ohne Access-Rechte im API-Token (Berechtigung „Access: Apps and Policies: Edit“ und
  „Account: Zero Trust“) ist der Haken **gesperrt**, die Seite sagt genau, was zu ergänzen ist.
- Wer Access im Dashboard selbst eingerichtet hat, kann den Namen der bestehenden Anwendung
  angeben; das PDH prüft nur, ob sie für den Hostnamen existiert und eine Richtlinie hat
  (nicht „Allow everyone“, nicht „Bypass“); sonst gesperrt.
- Die erlaubten E-Mail-Adressen trägt der Administrator in der Karte ein (keine Vorgabe „alle“).

**Empfehlung B: sshd-Härtung als Hinweis, nicht automatisch.** Das PDH ändert die `sshd_config`
nicht. Die Karte zeigt den Ist-Zustand (liest `sshd -T`): Kennwortanmeldung an/aus, Root-Anmeldung,
Schlüssel. Bei Kennwortanmeldung steht eine Warnung („nur mit Access vertretbar, besser Schlüssel“)
und der fertige Befehl zum Abschalten für den Anwender. `fail2ban` wird erwähnt, nicht installiert.
Damit gilt: Access ist die Tür, das Kennwort der zweite Schlüssel – nicht der einzige.

**Empfehlung C: freigeschaltet nur auf Zeit.** Haken heißt „freischalten für …“ mit Auswahl
1 h / 8 h (Vorgabe) / 24 h / bis ich ausschalte (nur mit zweiter Bestätigung). Danach schaltet das PDH
selbst ab (Tageslauf-Mechanik wie die anderen Fristen, am Spiegel nicht). Fällt das PDH aus, bleibt
der Zugang bis zur Rückkehr offen – deshalb zusätzlich Ablaufzeit in der Access-Sitzung (8 h) und
„aus ist die Vorgabe“ nach einem Neustart des PDH, wenn die Frist abgelaufen ist.

**Sichtbarkeit:** solange offen, Warnung in der Statusleiste beider Rahmen für Berechtigte
(wie „Tunnel gestört“, eigener Text „SSH über Cloudflare offen bis 18:30“), Meldung an alle mit dem
Recht beim Ein- und Ausschalten und bei Ablauf, Eintrag im Verlauf der Server-Einstellungen mit
Person und Zeit. Anmeldungen am sshd protokolliert das System (`journalctl -u ssh`); die Karte
zeigt den Befehl dazu, das PDH wertet sie nicht aus.

Hinweis: Wer Access und dessen Anmeldung (E-Mail-Code, Identitätsanbieter) angreift, ist Sache von
Cloudflare; ein gestohlener Access-Zugang genügt dann nicht, es braucht weiter Kennwort/Schlüssel.

## 4 Rechte

Neues Recht **`system.ssh`** („SSH-Zugang über Cloudflare verwalten“, Kategorie System & Sicherheit),
**nur überall** (keine Abteilungsebene: der Zugang betrifft den ganzen Server). Begründung: Wer
`system.cloudflare` hat, darf DNS und Tunnel ändern, soll aber nicht automatisch den
Server-Zugang öffnen dürfen. Per Migration nur an die Rolle admin (niemand sonst hatte das
bisher). Zusätzlich verlangt der Schreibweg `system.cloudflare` (Ingress/DNS) – beide Rechte.
`system.admin`-artiges Bereichsrecht gibt es für „System“ schon; kein eigenes `.admin` nötig,
Löschen gibt es nicht. Gate-Regeln in `perm_gate.go`, Handbuch „Administration“ und
CHANGELOG `### Sicherheit`.

## 5 Verbund und Einzelserver

- **Einzelserver:** ein Hostname `ssh.<Domain>`, Ingress auf den eigenen sshd.
- **Verbund (zwei Server, ein Tunnel):** Beide Server betreiben **denselben** Tunnel (gleiches
  Token). Cloudflare verteilt Verbindungen auf beide – ein Name `ssh.<Domain>` landet beliebig auf
  `pdh` oder `pdh-server`. Das ist für SSH unbrauchbar. Empfehlung: **ein Name je Server**,
  `ssh-<servername>.<Domain>`; da beide denselben Tunnel nutzen, kann ein Ingress nicht je Server
  gelten. Lösung ohne weiteren Tunnel: nur der **aktive Server** wird freigegeben und der Name
  zeigt auf den Tunnel; erreicht die Verbindung den Spiegel, antwortet dort dessen sshd – das ist
  zufällig. Deshalb Empfehlung: **im Verbund zweiter Tunnel je Server für SSH** (eigenes Token,
  eigener Name), eingerichtet im selben Reiter. Das ist ein größeres Paket (Paket 2).
  **Paket 1 gilt deshalb nur für Einzelserver**; im Verbund zeigt die Karte „kommt mit einer
  späteren Version“ (wie bei der cloudflared-Karte).
- Zeuge (Docker): kein SSH, nie freigeschaltet.
- Spiegel und Wartung: Schalten nur am aktiven Server (nicht am Spiegel, nicht in Wartung, wie die
  anderen Schreibwege); die Prüfung läuft lesend überall.
- 10.10.0.202 wird nie angefasst; Einspielen dort nur durch den Anwender mit Sicherung.

## 6 Oberfläche (Fiori und Fluent, hell/dunkel, 320–1366 px)

Neue Karte „SSH-Zugang über Cloudflare“ im Reiter, sichtbar mit `system.cloudflare`; Schalten nur
mit `system.ssh`. Aufbau:
1. Zustandszeilen mit Symbol und Text: Tunnel läuft, sshd läuft (Port), Access-Anwendung aktiv
   (Richtlinie, erlaubte Adressen), Kennwortanmeldung am sshd (Warnung), erreichbar (Knopf „Prüfen“:
   Namensauflösung, Ingress vorhanden, Access antwortet mit Anmeldeseite, nie eine SSH-Verbindung).
2. Eingabe: Hostname, erlaubte E-Mail-Adressen, Dauer. Haken „SSH-Zugang freischalten“ (gesperrt mit
   Grund, solange Access oder sshd fehlen). Zweite Bestätigung bei „unbegrenzt“.
3. Nach dem Einschalten die **Verbindungseinstellungen** mit „Kopieren“:
   - `ssh <benutzer>@ssh.<Domain>` – bewusst `<benutzer>` als Platzhalter, nichts gespeichert;
   - Block für `~/.ssh/config`:
     `Host ssh.<Domain>` / `  ProxyCommand cloudflared access ssh --hostname %h`
     (`%h`; unter Windows `ProxyCommand "C:\Program Files (x86)\cloudflared\cloudflared.exe" access ssh --hostname %h`).
   - Einrichtung des Clients in drei Schritten je Windows (winget), macOS (brew), Linux (Paket/`.deb`),
     einmal `cloudflared access login https://ssh.<Domain>` für die Access-Anmeldung.
   Keine Benutzer, keine Kennwörter, keine Schlüssel in Anzeige oder Datenbank.
4. Ausschalten-Knopf, Restzeit, Verlauf (wer, wann).
Statusleiste-Warnung und Handbuch-Skizze in beiden Rahmen (`TestHelpCoversAllPages`).

## 7 Datenmodell und Agent

- **Keine Zugangsdaten gespeichert.** Einstellungen (`app_settings`): `ssh.cf.enabled_until`
  (Zeitpunkt), `ssh.cf.host`, `ssh.cf.access_app_id`, `ssh.cf.emails` (nur Adressen für die
  Richtlinie), `ssh.cf.enabled_by`. Der API-Token bleibt wie bisher verschlüsselt.
- **Agent (Update-Agent):** nur lesende Hilfsaufgabe „sshd-Zustand“ (Port, Kennwortanmeldung,
  Dienst aktiv) über den vorhandenen Unix-Socket; es ändert weder sshd noch cloudflared. Weil die
  Ingress-Änderung über die Cloudflare-API läuft, ist **kein Neustart von cloudflared nötig**
  (Remote-Konfiguration lädt sich selbst) – das ist der Rückfall: Schlägt Schritt 2–4 fehl,
  macht das PDH die schon erledigten Schritte rückgängig und meldet den Fehler; Ingress und DNS
  werden vor Access geschrieben, Access zuletzt **geprüft**, erst dann gilt „offen“. Reihenfolge,
  damit nie ein offener Ingress ohne Access bleibt: erst Access-App, dann Ingress, dann DNS.
- Migration (nächste freie Nummer, derzeit nach 346): Recht `system.ssh`, an admin; Prüfsumme in
  `migrations/checksums.txt`.
- Zeitlimit: eigener Lauf im Hintergrund (alle 5 min, nicht am Spiegel/in Wartung), plus Prüfung bei
  jedem Seitenaufruf; schaltet ab, auch wenn niemand eingeloggt ist.
- Tests: Ingress/DNS/Access mit Attrappe der Cloudflare-API (wie `cloudflare_api_test.go`),
  Haken gesperrt ohne Access, Rückfall bei Fehler, Ablauf, Rechte (nur `system.ssh`+`system.cloudflare`),
  Spiegel/Wartung, kein Kennwort in Antworten und Protokoll, Wächter für die Gate-Regel, Handbuch.
- Handbuch: Kapitel „Server“/„Administration“ mit Skizze, `### Neu` und `### Sicherheit` im
  CHANGELOG. Version: nächste Korrekturversion nach 0.82.198, also **0.82.199** (vor dem Merge gegen
  `origin/main` prüfen).

## 8 Pakete

1. **Einzelserver:** Recht, Karte, Access-Anlage (oder Prüfung), Ingress+DNS, Zeitlimit, Warnung,
   Verbindungseinstellungen, Handbuch.
2. **Verbund:** zweiter Tunnel je Server für SSH (Entwurf dazu erst nach Paket 1).
3. Später, nur auf Wunsch: sshd-Härtung per Knopf mit Rückfall, Service-Token für Automatik.

## 9 Offene Fragen an den Anwender

1. **Access Pflicht?** Empfehlung: ja, ohne Access kein Haken. (Alternative nur Kennwort: nicht empfohlen.)
2. **API-Token erweitern?** Er braucht „Access: Apps and Policies: Edit“; Empfehlung: ja, im selben
   Reiter erklärt. Oder Access im Dashboard selbst anlegen und im PDH nur prüfen – dann kein
   erweiterter Token nötig.
3. **Befristung?** Empfehlung: Vorgabe 8 Stunden, „unbegrenzt“ nur mit zweiter Bestätigung.
4. **Neues Recht `system.ssh` nur für admin?** Empfehlung: ja, nur überall.
5. **Verbund:** zuerst nur Einzelserver (Paket 1), Verbund mit zwei Tunneln später? Empfehlung: ja.
6. **Kennwortanmeldung:** Das PDH warnt nur und zeigt den Befehl zum Abschalten; Empfehlung:
   so lassen, auf Schlüssel umstellen sobald möglich.
