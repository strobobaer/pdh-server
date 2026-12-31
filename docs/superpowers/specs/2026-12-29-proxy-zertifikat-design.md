# Proxy und Zertifikate für den Internetzugang (Kurzentwurf, 29.12.2026)

**Status: vom Anwender bestätigt am 29.12.2026; Etappe 1 (0.82.507), 2 (0.82.518, samt Anmeldung über den Vermittler), 3 (Verbund, 0.82.526) und 4 (eigenes Zertifikat, 0.82.532; auf Wunsch des Anwenders vor der Auskunft des Betreuers) gebaut.** Stand `main` 0.82.498, am Code gelesen; an keiner
Firewall ausprobiert. Was über fremde Programme nicht belegt ist, steht als „offen“ da.

**Antworten des Anwenders (29.12.2026):**

| Frage | Antwort |
|---|---|
| Woran erkennt die Firewall das PDH? | Noch unbekannt; bekannt ist nur: Es gibt ein Stammzertifikat. Etappe 4 sollte auf den Betreuer warten; am 31.12.2026 wollte der Anwender sie trotzdem gebaut haben. |
| Womit anfangen? | Etappe 1: Stammzertifikat, „Verbindung prüfen“, Freigabeliste, Einzelserver. |
| Darf die Firewall die Ziele des PDH aufbrechen? | Nein. Das Blatt bittet darum, sie auszunehmen. Das Zertifikat bleibt trotzdem eintragbar. |
| Wann startet Docker neu? | Nur mit eigenem Häkchen beim Anwenden. |

## 1. Ziel

Stammzertifikat der Firewall und Proxy-Adresse einmal im PDH eintragen, gültig für den ganzen Server (PDH, Updates, Betriebssystem,
Nextcloud, Zusatzdienste, Docker), im Verbund für beide. Drei Angaben, **jede für sich freiwillig**:

1. **Stammzertifikat** der Firewall (sicher gebraucht, falls sie verschlüsselte Verbindungen aufbricht),
2. **Proxy-Adresse**, wahlweise mit Benutzer und Kennwort,
3. **eigenes Zertifikat des PDH** mit Schlüssel (P12/PFX), mit dem es sich am Proxy ausweist.

Alles ab Werk aus. Ohne Einrichtung wird keine Datei geschrieben, nichts neu gestartet und kein Verkehr umgeleitet.

**Wichtig zum Zweck „PDH darf ins Internet“:** Ein Stammzertifikat weist das PDH **nicht** aus. Es sorgt nur dafür, dass der Server der
Firewall glaubt. Erkennen kann sie das PDH an seiner Adresse, an Benutzer/Kennwort oder an einem eigenen Zertifikat. Welches davon,
muss der Betreuer sagen (Abschnitt 9). Reicht eine Freigabe nach Adresse, genügt Etappe 1.

**„netbox“:** Zu einer Firewall dieses Namens fand sich keine Herstellerdokumentation. Ob ein ähnlich benanntes Produkt (z. B. „Network Box“)
gemeint ist, ist **offen**, ebenso Proxy-Port, Anmeldeart und ob sie ohne eingetragenen Proxy arbeitet. Am 29.12. brach sie an `pipi` nichts auf (AGENTS.md).

## 2. Was heute geht

`pdh-install.sh --proxy` kann schon einen Proxy eintragen: `/etc/pdh/proxy.env` (nur root), Zusatzdateien `40-pdh-proxy.conf` für `pdh`,
`pdh-update-agent` und `docker`, `/etc/apt/apt.conf.d/95pdh-proxy`, Nextcloud über `occ`. **Darauf baut dieses Paket auf**, statt daneben etwas Neues
anzulegen. Lücken: nur bei der Installation; eine vorhandene `proxy.env` wird nicht geändert; kein Zertifikat; keine Prüfung, kein Rückweg.

| Verbraucher | Systemzertifikate? | Proxy? | Danach nötig | Was fehlt |
|---|---|---|---|---|
| PDH, gewöhnliche Aufrufe (Microsoft 365, Telegram, DeepL, Claude, Let's Encrypt, Cloudflare) | ja | ja, aus der Umgebung | Neustart PDH | – |
| PDH, geschützte Aufrufe (`outbound_guard.go`), SSO, Tailscale-Schnittstelle | ja | ja | Neustart PDH | Der Name wird vor dem Proxy selbst aufgelöst: DNS muss Internetnamen kennen |
| Geräte im Haus (UniFi, Kiosk) | eigene Prüfung | nie, gewollt | – | so lassen |
| Update-Agent: `git`, `go`, cloudflared-Dateien | ja | ja | Neustart Agent | – |
| Update-Agent: Versionsprüfung der Zusatzdienste (`svc_registry.go`) | ja | **nein**, geht direkt | – | Proxy wie in `outbound_guard.go` ergänzen |
| Betriebssystem-Updates (apt, `pdh-os-update`) | [ja][apt-https] | [ja][apt-http], eigene Datei | nichts | – |
| ESPHome einrichten (pip) | [ab pip 24.2][pip] | **nein**: der Lauf per `systemd-run` bekommt die Angaben nicht | – | Angaben durchreichen |
| ESPHome bauen (PlatformIO, Python) | [nicht von selbst][requests] | ja | Neustart PDH | `REQUESTS_CA_BUNDLE` setzen (wird schon durchgelassen) |
| Docker, Abbilder laden | ja (Go) | [ja][docker-proxy] | **Neustart Docker**, unterbricht Container | – |
| Docker, Abbild bauen (code-server) | [nur im Abbild selbst][docker-ca] | als Bauangabe | neu bauen | Zertifikat in den Bau geben |
| Container selbst (n8n, Grafana, pgAdmin) | eigener Bestand; Node.js über [`NODE_EXTRA_CA_CERTS`][node] | je Container | Container neu anlegen | Datei einhängen; bei Grafana und pgAdmin im Labor prüfen |
| Nextcloud | [eigenes Bündel][nc-conf], Einfuhr mit [`occ`][nc-occ] | [`proxy`, `proxyuserpwd`, `proxyexclude`][nc-conf] | nichts | Zertifikat, Ausnahmen |
| `pdh-ha`, Zeuge, Spiegelung | eigene Zertifikate | nie | – | so lassen (Abschnitt 6) |
| cloudflared, Tailscale, MQTT, SMTP, NTP | siehe Abschnitt 7 | | | |

- **Neustart:** Go liest Proxy-Angaben je Programmlauf nur einmal, und Änderungen am Zertifikatsbestand
  [wirken in einem laufenden Programm eventuell nicht][x509]. Deshalb PDH, Update-Agent und Docker neu starten.
- **HTTP- oder HTTPS-Proxy:** Fast immer ist die Proxy-Adresse `http://…`; verschlüsselte Ziele laufen dann per CONNECT hindurch. Go, git und
  [apt][apt-http] können auch einen Proxy mit `https://`. Für Nextcloud und die Container ist das offen.
- **Eigenes Zertifikat am Proxy:** git kann es [direkt][git], Go nur mit eigenem Code (dieselbe Einstellung gilt sonst auch für das Ziel). Bei apt,
  Docker und Nextcloud ist kein durchgängiger Weg belegt. Statt je Programm zu basteln: ein kleiner Vermittler (Abschnitt 5).
- **snap** nutzt das PDH nicht. Wer es selbst einsetzt: [`store-certs`][snap]; die Proxy-Option ist dort nur für Ubuntu Core beschrieben.

## 3. Wo die Werte liegen

- **Maßgeblich ist der Server**, nicht die Datenbank: `/etc/pdh/internet/` (root, 0700; Dateien 0600) mit Einstellungen, Zertifikaten und Geheimnissen.
  Grund wie bei den SSH-Schlüsseln (`ssh_orders.go`): Wer nur die Datenbank ändern kann, darf dem Server kein Stammzertifikat unterschieben.
- **In der Datenbank** nur Anzeigewerte: Name, Fingerabdruck, Ablauf, Adresse ohne Benutzer, letztes Prüfergebnis, wer und wann.
- Stammzertifikate zusätzlich als `/usr/local/share/ca-certificates/pdh-internet-<Kurzform>.crt`, je Datei [eines][ca], dann `update-ca-certificates`.
- **Geheimnisse** (Kennwort, Schlüssel, P12-Kennwort) kann man nur setzen oder löschen, nie anzeigen. Das P12-Kennwort wird nach dem Öffnen verworfen.
  Übergabe an den Agenten im Rumpf der Anfrage, an Programme über Datei oder Standardeingabe, nie als Aufrufparameter.
- **Nie in der Umgebung:** systemd [rät ausdrücklich davon ab][systemd], Docker legt Umgebungswerte [im Klartext ab][docker-cli]. Deshalb steht in
  `proxy.env` nur eine Adresse ohne Kennwort; die Anmeldung macht der Vermittler. Eine von `pdh-install.sh` angelegte `proxy.env` mit Kennwort
  wird erkannt, angezeigt (ohne Kennwort) und nur auf Knopfdruck übernommen.
- Protokoll und Fehlertexte: Adresse immer ohne Benutzerteil. Ein Wächtertest sucht ein Testkennwort in Protokoll, Antworten und Prozessliste.
- **Sicherung:** Zertifikate und Adresse dürfen mit; Geheimnisse nur in die verschlüsselte Notfallsicherung, sonst nach einer Wiederherstellung neu eintragen.

## 4. Einrichten, prüfen, zurücknehmen

Seite **Server-Einstellungen → Internetzugang** (nur neuer Rahmen). Ablauf wie bei der festen IP-Adresse (`net.go`, `pdh-static-ip.sh`):

1. **Eingeben** und Datei hochladen. Das PDH zeigt je Zertifikat Inhaber, Aussteller, Gültigkeit und SHA-256-Fingerabdruck.
2. **Fingerabdruck vergleichen:** Die Person bestätigt, dass er mit der Angabe des Betreuers übereinstimmt.
3. **Probe ohne Änderung:** Der Agent prüft die neuen Angaben in einem eigenen Prozess. Der Server bleibt unverändert.
4. **Anwenden** unter der gemeinsamen Sperre des Agenten (kein Update läuft): alten Stand sichern, **zuerst den Wecker stellen**, dann schreiben und neu starten.
   Das läuft per `systemd-run`, damit ein Neustart des Agenten es nicht abbricht. Vorher steht da, was kurz ausfällt (PDH; Docker nur, wenn angekreuzt).
5. **Prüfung danach:** Waren vorher Pflichtziele erreichbar und sind es jetzt nicht mehr, nimmt der Agent **sofort** alles zurück.
6. **Bestätigen** innerhalb von 5 Minuten, sonst stellt der Wecker den alten Stand her – auch nach einem Serverneustart (`--resume`).

Notausgang am Server: `sudo pdh-internet zurueck` (letzter Stand) und `sudo pdh-internet aus` (alles vom PDH Geschriebene entfernen). Beides geht ohne Internet
und ohne laufendes PDH. Entfernt wird nur, was das PDH selbst angelegt hat (Kennzeichen in jeder Datei); fremde Einträge werden gemeldet, nie überschrieben.

**„Verbindung prüfen“** zeigt je Ziel eine Zeile mit Ampel und nächstem Schritt: Name nicht aufgelöst · Proxy nicht erreichbar · Proxy verlangt Anmeldung (407) ·
Proxy lehnt ab (403) · **Verbindung wird aufgebrochen, Aussteller unbekannt** (mit dessen Namen) · aufgebrochen und vertraut · in Ordnung. Ziele stammen
aus einer festen Liste im Programm, abhängig von den eingeschalteten Funktionen, keine freie Eingabe (sonst ließe sich damit das Netz abtasten).

**Regeln für Zertifikate**

- Angenommen werden PEM und DER, auch mehrere in einer Datei (intern je eine). Pflicht: als Zertifizierungsstelle gekennzeichnet (CA), gültig, keine zu
  schwache Verschlüsselung. Ein Server-Zertifikat wird mit Erklärung abgelehnt, ein privater Schlüssel in dieser Datei ebenso.
- Das PDH übernimmt **nie** ein Zertifikat aus einer Verbindung. Es zeigt nur, welcher Aussteller dort steht, damit man danach fragen kann.
- **Wechsel:** Mehrere gelten nebeneinander (altes und neues). Das alte entfernt eine Person, sobald die Prüfung ohne es grün ist.
- **Ablauf:** Warnung 60, 30 und 7 Tage vorher (Widget, Benachrichtigung). Nie automatisch entfernen.
- P12: Schlüssel und Zertifikat müssen zusammenpassen, für Anmeldung am Server zugelassen und gültig sein.
- „Prüfung abschalten“ gibt es nicht.

**Hinweis auf der Seite:** Bricht die Firewall Verbindungen auf, kann sie alles mitlesen und ändern, auch Kennwörter und Zugangsschlüssel für Microsoft 365,
Telegram oder Claude sowie heruntergeladene Updates. Empfehlung an den Betreuer: die Ziele aus Abschnitt 9 **nicht aufbrechen**, nur freigeben.

## 5. Vermittler für Anmeldung und eigenes Zertifikat (nur bei Bedarf)

Verlangt der Proxy Benutzer/Kennwort oder ein Zertifikat, startet ein kleiner Dienst `pdh-internet`. Alle Programme bekommen nur
`http://127.0.0.1:<Port>` als Proxy. Der Dienst hängt die Anmeldung an und verbindet zum echten Proxy.

- **Vorteil:** Das Geheimnis liegt an genau einer Stelle; das eigene Zertifikat gilt für alle Verbraucher gleich; ein Kennwortwechsel braucht keinen Neustart von Docker.
- **Preis:** Ein Dienst mehr; steht er, steht der Internetzugang (Neustart durch systemd, Anzeige in der Serverauslastung).
- Eigener Benutzer ohne Rechte, Geheimnisse über [`LoadCredential`][systemd]. Er bricht selbst nichts auf, erlaubt nur Ports 80 und 443 und nie Ziele im Haus.
  Er lauscht nur am eigenen Rechner und, falls Container ihn brauchen, an der Docker-Adresse, per Firewall auf die Docker-Netze begrenzt.
- Anmeldung nur mit „Basic“. NTLM und Kerberos nicht; verlangt die Firewall das, eigener Entwurf.
- Fragt eine Firewall **ohne** Proxy-Adresse nach einem Zertifikat, hilft der Vermittler nicht. Ob das hier so ist: offen.

## 6. Verbund und Ausnahmen

- Eintragen am aktiven Server; Übertragung an den Partner über `pdh-ha` nach dem Muster der SSH-Schlüssel (nur aktiv → passiv, mit Amtszeit, Versäumtes wird
  nachgeholt). Das PDH schickt nichts über die Datenbank. **Je Server eigene Prüfung**: Der Partner kann hinter einer anderen Firewall stehen.
- **Reihenfolge:** erst der passive Server, prüfen, dann der aktive. Kein Anwenden während eines Updates oder ohne erreichbaren Partner. Docker nie
  an beiden gleichzeitig. **Ohne Wartung des Ausfallschutzes** (geändert 31.12.2026): Der passive Server übernimmt nur, wenn der andere ganz weg ist
  (`passiveDuo`/`passiveTrio` in `internal/ha/step.go`), nicht wenn PDH oder Docker neu starten. Eine selbst eingeschaltete Wartung bliebe dagegen an,
  wenn der aktive Server mitten im Auftrag ausfällt, und verhinderte dann die Übernahme.
- **Ausfall nach der Bestätigung:** Kennen beide Server dieselbe Änderung mit verschiedenem Ausgang, wird sie beim noch wartenden bestätigt. Hat er schon
  wegen Zeitablauf zurückgenommen, bekommt der andere einmal den Stand des aktiven Servers; die Seite bittet, die Änderung neu einzutragen.
- **Rollentausch:** Beide haben die Werte schon, es ist nichts umzustellen. Der Wecker gehört dem jeweiligen Server und läuft weiter. Hat der Partner einen anderen Stand,
  zeigen Seite und Widget „Partner abweichend“. Die Übernahme wird dadurch nie verhindert.
- **Verbundverkehr nie über den Proxy:** `pdh-ha` bekommt keine `proxy.env`, ein Test wacht darüber. Seine Verbindungen prüfen gegen die eigene
  Zertifizierungsstelle des Verbunds; ein Stammzertifikat der Firewall ändert daran nichts.
- **Zeuge:** Der Zeuge selbst braucht kein Internet, sein Helfer lädt aber von GitHub und baut mit Docker. Er liegt auf einem fremden Rechner und wird **nicht**
  ferngesteuert; die Seite nennt die Schritte von Hand.

**Ausnahmen (nie über den Proxy)**, ohne Zutun gesetzt, eigene ergänzbar: `localhost`, `127.0.0.0/8`, `::1`, eigener Name und eigene Adressen, gemeinsame Adresse, Partner,
Zeuge, `host.docker.internal`, `10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`, `100.64.0.0/10` (Tailscale), `fc00::/7`, `.local`, `.ts.net`.

- Die Schreibweise unterscheidet sich je Programm; Nextcloud erwartet [Rechnernamen][nc-conf]. Es gibt **eine** Liste im PDH, daraus je Programm die passende Fassung.
  Adressbereiche greifen nur, wenn das Ziel als Adresse angegeben ist. Interne Ziele mit Namen aus den Einstellungen (Mailserver, Nextcloud, Importe)
  nimmt die Seite deshalb einzeln als Vorschlag auf.
- **Eigene öffentliche Namen** (z. B. Nextcloud über Cloudflare) nur ausnehmen, wenn sie im Haus auf eine interne Adresse zeigen. `pdh-install.sh` nimmt sie heute immer aus;
  gibt es keinen direkten Weg ins Internet, scheitert der Zugriff.
- `ALL_PROXY` wird nie gesetzt: Die MQTT-Bibliothek würde es auswerten.

## 7. Was nicht über einen HTTP-Proxy geht

| Dienst | Belegt | Freigabe an der Firewall |
|---|---|---|
| **cloudflared-Tunnel** | Braucht [Port 7844][cf-fw], TCP und UDP. Der Verbindungsaufbau geht im [Quelltext][cf-dial] direkt; Proxy-Unterstützung ist [gemeldet][cf-1076] und [vorgeschlagen][cf-1514], aber nicht übernommen (29.12.2026) | 7844 TCP+UDP zu `region1`/`region2.v2.argotunnel.com`, **nicht aufbrechen** |
| **Tailscale** | [TCP 443, UDP 3478, UDP ab Port 41641][ts-ports]; Hersteller rät, SSL-Prüfung dafür [abzuschalten oder einzugrenzen][ts-fw]. Der Programmcode kennt Proxy-Angaben für Steuerung und Vermittlungsserver; Direktverbindungen (UDP) gehen nie darüber | wie links, **nicht aufbrechen** |
| **MQTT** nach außen | eigenes Protokoll, kein HTTP | meist 8883 TCP zum Broker |
| **E-Mail (SMTP/IMAP)** | PDH verbindet direkt (`sendRawSMTP`) | 587 oder 465, Abruf 993; mit Microsoft 365 nur HTTPS, geht über den Proxy |
| **Zeit (NTP)** | eigenes Protokoll ([RFC 5905][ntp]) | 123 UDP, oder Zeitserver im Haus |
| **DNS** | eigenes Protokoll | 53 UDP/TCP, oder DNS im Haus, der Internetnamen auflöst |
| **SFTP, SQL, Netzlaufwerke** nach außen | direkte Verbindungen | je Ziel |

Diese Dienste stellt das Paket **nicht** um; die Seite sagt das bei jedem und zeigt die nötige Freigabe.

## 8. Rechte, Widget, Handbuch, Migration

- Sehen, ändern und prüfen: vorhandenes Recht `system.server_config`, nur ohne Abteilungsgrenze. Zum Anwenden und Entfernen zusätzlich das eigene Kennwort (und zweiter
  Faktor, falls eingerichtet): Ein falsches Stammzertifikat trifft den ganzen Server. Kein neues Recht, niemand wird ausgesperrt. Neue Wege in `gateRules`.
- **Der Agent prüft selbst noch einmal** (Zertifikat, Adresse, Ausnahmen). Er schreibt nur feste Pfade und nimmt keine fertigen Dateiinhalte an.
- Widget „Internetzugang“: Stand je Server, letzte Prüfung, nächster Ablauf; gleiches Recht. Ohne Einrichtung nur im Katalog.
- Handbuch: Kapitel „Internetzugang“ mit „So geht's“ und Notausgang; dazu Änderungsprotokoll und vier Sprachen. Jede Änderung steht im Server-Protokoll.
- Migration **595** (Nummer vor dem Merge prüfen): Anzeigewerte und Prüfergebnisse je Server, Merker für Ablaufwarnungen. Keine Geheimnisse.

## 9. Blatt für den Betreuer der Firewall

Knopf „Freigabeliste drucken“ (mit Vorschau): Server und Adresse, Ziele mit Port, Zweck und „bitte nicht aufbrechen“, nur für eingeschaltete Funktionen. Grundstock aus dem Code:

| Zweck | Ziele (443 TCP, wenn nicht anders genannt) |
|---|---|
| PDH-Updates | `github.com`, `api.github.com`, `*.githubusercontent.com`, `proxy.golang.org`, `sum.golang.org`, `storage.googleapis.com` |
| Betriebssystem | eingetragene Paketserver aus apt (80 und 443), `apt.postgresql.org` |
| Docker | `registry-1.docker.io`, `auth.docker.io`, `production.cloudflare.docker.com`, `hub.docker.com` |
| Nextcloud, ESPHome | `download.nextcloud.com`, `apps.nextcloud.com`; `pypi.org`, `files.pythonhosted.org` und Quellen von PlatformIO (im Labor aufzeichnen) |
| Dienste je nach Nutzung | `login.microsoftonline.com`, `graph.microsoft.com`, `api.anthropic.com`, `api.telegram.org`, `api(-free).deepl.com`, `api.cloudflare.com`, `acme-v02.api.letsencrypt.org`, `api.tailscale.com`, `www.gesetze-im-internet.de` |
| Push an Handys | `fcm.googleapis.com`, `web.push.apple.com`, `updates.push.services.mozilla.com`, `*.notify.windows.com` |
| ohne Proxy | Zeilen aus Abschnitt 7 |

**Fragen an ihn** (stehen auf dem Blatt): Woran erkennen Sie den Server: Adresse, Anmeldung oder Zertifikat? Gibt es eine Proxy-Adresse mit Port, mit `http://` oder `https://`? Welche Anmeldeart?
Brechen Sie Verbindungen auf, und lassen sich diese Ziele ausnehmen? Stammzertifikat als Datei und **Fingerabdruck auf getrenntem Weg**; wann läuft es ab?

## 10. Etappen

| Etappe | Inhalt | Nutzen |
|---|---|---|
| **1** | Seite, „Verbindung prüfen“, Freigabeliste, **Stammzertifikat** am Einzelserver (System, Nextcloud, PDH, Agent, Docker, ESPHome) mit Rückweg, Ablaufwarnung, Widget, Notausgang | Deckt den sicheren Bedarf an `pipi`; die Prüfung allein zeigt schon, was die Firewall tut |
| **2** | **Proxy-Adresse** ohne Anmeldung mit Ausnahmen, vorhandene Einrichtung übernehmen, Lücken aus Abschnitt 2, Container der Zusatzdienste | Server ohne direkten Internetweg |
| **3** | **Verbund:** beide Server, Rollentausch, Anleitung für den Zeugen. Bis dahin zeigt die Seite im Verbund nur Prüfung und Freigabeliste | Testverbund |
| **4** | **Vermittler:** Benutzer/Kennwort und eigenes Zertifikat | erst bauen, wenn der Betreuer es bestätigt |

## 11. Prüfung im Labor

`deploy/lab/proxy/` (Docker, abgeschottetes Netz ohne direkten Internetweg): aufbrechender Proxy mit eigener Test-Zertifizierungsstelle in den Spielarten ohne Anmeldung, mit Benutzer/Kennwort,
mit Client-Zertifikat und ohne eingetragenen Proxy (durchgereicht). Dazu ein Ubuntu 24.04 und ein Debian 13 mit systemd. Der Test-Schlüssel entsteht bei jedem Start neu und liegt nie im Repository.

- Je Zeile der Tabelle in Abschnitt 2: ohne Zertifikat scheitert es, mit Zertifikat geht es, nach „aus“ ist alles wie vorher (Dateivergleich von `/etc`).
- Falsches Zertifikat, abgelaufen, keine CA, falscher Fingerabdruck, Proxy fällt nach dem Anwenden aus, Serverneustart während der Frist: Rückweg greift.
- Verbund: Rollentausch vor, während und nach dem Anwenden; kein Paket zwischen den Servern läuft über den Proxy (Mitschnitt).
- Keine Geheimnisse in Protokoll, Prozessliste, `systemctl show`, `docker inspect` und Sicherung.
- Danach Probe an `pipi` nur mit dem Anwender und mit vorheriger Sicherung.

**Offen bis zum Labor:** ob cloudflared bei aufgebrochener Verbindung dem Systembestand glaubt (Annahme: nein, deshalb Ausnahme), Verhalten von Grafana, pgAdmin und PlatformIO, `https://`-Proxy bei Nextcloud.

[apt-https]: https://manpages.debian.org/trixie/apt/apt-transport-https.1.en.html
[apt-http]: https://manpages.debian.org/trixie/apt/apt-transport-http.1.en.html
[ca]: https://manpages.debian.org/trixie/ca-certificates/update-ca-certificates.8.en.html
[x509]: https://pkg.go.dev/crypto/x509#SystemCertPool
[pip]: https://pip.pypa.io/en/stable/topics/https-certificates/
[requests]: https://requests.readthedocs.io/en/latest/user/advanced/#ca-certificates
[docker-proxy]: https://docs.docker.com/engine/daemon/proxy/
[docker-ca]: https://docs.docker.com/engine/network/ca-certs/
[docker-cli]: https://docs.docker.com/engine/cli/proxy/
[node]: https://nodejs.org/api/cli.html#node_extra_ca_certsfile
[nc-conf]: https://docs.nextcloud.com/server/latest/admin_manual/configuration_server/config_sample_php_parameters.html
[nc-occ]: https://docs.nextcloud.com/server/stable/admin_manual/occ_system.html
[git]: https://git-scm.com/docs/git-config#Documentation/git-config.txt-httpproxySSLCert
[snap]: https://snapcraft.io/docs/reference/administration/system-options/
[systemd]: https://www.freedesktop.org/software/systemd/man/latest/systemd.exec.html
[cf-fw]: https://developers.cloudflare.com/cloudflare-one/networks/connectors/cloudflare-tunnel/configure-tunnels/tunnel-with-firewall/
[cf-dial]: https://github.com/cloudflare/cloudflared/blob/master/edgediscovery/dial.go
[cf-1076]: https://github.com/cloudflare/cloudflared/issues/1076
[cf-1514]: https://github.com/cloudflare/cloudflared/pull/1514
[ts-ports]: https://tailscale.com/kb/1082/firewall-ports
[ts-fw]: https://tailscale.com/docs/integrations/firewalls
[ntp]: https://www.rfc-editor.org/rfc/rfc5905
