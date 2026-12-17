# Entwurf: Terminal zum Linux-Host (unter „Dienste“)

Stand 17.12.2026 · Entwurf, noch nicht bestätigt · Anwender-Auftrag 17.12.2026:
„ein Terminalfenster, um auf das Terminal des Linux-Hosts zuzugreifen“;
Entscheidung: „Als michael mit sudo“, „Administratorrechte“, „in Dienste“.

## 1. Ziel

Im PDH öffnet ein Administrator ein Terminalfenster mit einer echten Shell auf dem
Linux-Host des Servers, auf dem er gerade angemeldet ist. Damit lassen sich die
Update-Befehle der Zusatzdienste (Karte „Zusatzdienste und Updates“) und alles
Übrige im Betrieb ohne eigenen SSH-Client ausführen.

Nicht Ziel: ein Terminal in einem Container, ein Terminal auf einem anderen Server
(dafür öffnet man die Seite des anderen Servers), Dateiübertragung, Mitlesen durch
Dritte, Aufzeichnen der getippten Befehle.

## 2. Was das bedeutet (Sicherheit)

Eine Shell mit freier Eingabe ist gleichwertig mit einer SSH-Anmeldung als `michael`.
**Das Recht entspricht root auf diesem Server, unabhängig von sudo** (Nachtrag nach der
Sicherheitsprüfung): Der Dienstbenutzer liest `.env` samt Schlüssel des Update-Agenten,
und der Agent läuft als root. Wer das Recht hat, kann Daten, `.env` und Datenbank
des Servers lesen und löschen. Das Recht kennt deshalb **keine Abteilungsebene**.
Es gibt nur „überall“.

Schutzmaßnahmen, jede einzeln getestet:

| Maßnahme | Wirkung |
|---|---|
| Eigenes Recht `services.terminal`, nur überall | Niemand bekommt es still. Per Migration nur die Rolle Administrator. |
| Kennwort bei **jedem** Öffnen (Bremse wie bei der Anmeldung); bei „Nur SSO“ eine SSO-Neuanmeldung mit `prompt=login`, `max_age=0` über die vorhandene Bindung, einmal gültig (Nachtrag: keine Abkürzung über eine frische Sitzung) | Ein offener, unbeaufsichtigter Browser öffnet keine Shell. |
| Shell läuft als `michael`, nicht als root | `sudo` fragt, wo es heute fragt (202: Kennwort; Testverbund: ohne). Die vorhandenen Sperren bleiben. |
| Shell startet der **Update-Agent**, nicht das Webprogramm | Das Webprogramm bekommt nie die Fähigkeit, Prozesse als anderer Benutzer zu starten. |
| Nicht am Spiegel, nicht in der Wartung, nicht am Terminal-/Leitstand-Systembenutzer | Schreibende Wege sind dort gesperrt; die Shell ist die schreibendste von allen. |
| Zeitlimit: 15 min ohne Eingabe, höchstens 8 h je Sitzung, höchstens 4 gleichzeitig (1 je Person), `TasksMax=1024` je Sitzung | Vergessene Sitzungen enden; mit der Einheit endet alles darin (auch `nohup`/`tmux`). |
| Sitzungsprotokoll: Person, Start, Ende, Grund des Endes, Absenderadresse; zusätzlich Person (Kennung, Name) im Journal des Agenten; `HISTFILE=/dev/null` | Nachvollziehbar, wer wann eine Shell hatte. **Keine Tastenanschläge** und kein Befehlsverlauf, damit keine Kennwörter im Protokoll stehen. |
| Abmelden und Rückzug der Sitzung (`session_revocations`) beenden offene Shells | Ein zurückgezogenes Token gilt auch für eine laufende Verbindung. |
| Nur Herkunft innerhalb oder über https (`authOrigin`, wie `/mcp`) | Kein Klartext über fremde Netze. |
| `Origin` ist Pflicht und muss genau zu Host, `X-Forwarded-Host` oder `PDH_PUBLIC_URL` passen (kein Loopback-Durchlass) | Kein Mitnutzen der Anmeldung durch fremde Webseiten (WebSocket-Hijacking). |
| Öffentliche Wege fremder Werkzeuge (n8n-Webhooks/-Formulare) mit `Content-Security-Policy: sandbox …` ohne `allow-same-origin` | Eine dort ausgelieferte Seite läuft nicht mit dem Ursprung des PDH und kann das Terminal nicht öffnen. |

Offene Grenze, bewusst hingenommen: Wer das Recht hat und das Kennwort kennt, ist
Administrator des Hosts. Das ist gewollt und im Handbuch so benannt.

## 3. Aufbau

```
Browser (xterm.js)  ──WebSocket──►  PDH-Web (Prüfung, Protokoll, Brücke)
                                          │  TCP 127.0.0.1:8091 mit Bearer-Schlüssel
                                          ▼
                                    Update-Agent (root)
                                          │  systemd-run --pty (eigene Einheit)
                                          ▼
                                 /bin/bash --login  als Dienstbenutzer
```

Nachtrag (gebaut): Der Agent ist wie bei allen anderen Aufträgen über TCP an
`127.0.0.1` mit dem Schlüssel `PDH_UPDATE_AGENT_TOKEN` erreichbar, nicht über einen
Unix-Socket. Die Shell startet über `systemd-run --pty` als eigene Einheit
(`User=`, `RuntimeMaxSec`, `TasksMax=1024`, `SendSIGHUP=yes`, `HISTFILE=/dev/null`),
nicht per `setuid`; die Pseudo-Konsole zum Agenten stellt `creack/pty`.

- **Web (`internal/web/host_terminal.go`):** `GET /services/terminal` (Seite),
  `GET /services/terminal/ws` (WebSocket, `gorilla/websocket`, schon im Projekt).
  Prüft Anmeldung, Recht (`hasPerm` überall), frische Kennwort-Bestätigung,
  Herkunft, `Origin`, Spiegel/Wartung. Danach reicht es Ein- und Ausgabe an den
  Agenten durch. Größenänderung des Fensters ist eine eigene Nachricht.
- **Agent (`cmd/update-agent/term_*.go`):** `POST /v1/terminal/open` liefert eine
  Sitzungskennung; ein zweiter Weg (Datenstrom) hängt die Pseudo-Konsole an. Er
  startet `bash -l` mit `setuid` auf den Dienstbenutzer des PDH-Hosts
  (aus `systemctl show pdh -p User`, nie root, nie aus Formularwerten). Ohne
  Benutzer oder bei root lehnt der Agent ab. Umgebung wird neu aufgebaut
  (`HOME`, `USER`, `TERM=xterm-256color`, `LANG`), nichts aus dem Agenten erbt.
- **Pseudo-Konsole:** Go-Bibliothek `creack/pty` (aktuelle Version, Linux).
  Auf Windows und im Docker-Testsystem fehlt die Funktion: die Seite sagt dann
  „nur auf einem Linux-Host mit Update-Agent“. Im Docker-Testsystem ist der Host
  ohnehin der Container, dort zeigen wir nichts an.
- **Oberfläche:** `xterm.js` mit Fit-Addon, **mitgeliefert** unter
  `web/static/vendor/` (wie htmx; Wächter `TestNoExternalAssets`). Nur Token-Farben,
  Schriftgröße aus `tokens.css`, dunkles und helles Farbschema der Konsole je
  Darstellung. Am Handy: Hinweis und Bildschirmtastatur; Fenster nimmt die ganze
  Seite, keine seitliche Rolle.
- **Verbund:** Die Shell gehört immer dem Server, dessen Seite man geöffnet hat.
  Die Seite nennt den Servernamen („Terminal auf pdh-server“). Am Spiegel sind
  die Tasten ausgegraut, mit Grund.

## 4. Wo in der Oberfläche („Dienste“)

- Neuer Eintrag **Terminal** im Bereich Dienste (Register
  `pageTemplateDefs`/`pageTemplateOf`, Vorlage „Dienst“), im neuen Rahmen ein
  Blatt im Baum der Dienste, im Menüband Gruppe „Start“ die Taste „Terminal
  öffnen“ (grau ohne Recht, mit Grund).
- Karte **Zusatzdienste und Updates** (Reiter Cloudflare-Tunnel) und das Schild
  auf der Seite „Dienste“: neben dem Befehl der Knopf **„Im Terminal öffnen“**.
  Er öffnet das Terminalfenster und schreibt den fertigen Befehl **vorausgefüllt
  ohne Enter** in die Eingabezeile. Die Person sieht ihn und bestätigt selbst.
  Nachtrag: Zwischen den Tabs wandert nur die Kennung (Dienst, Schritt); den Text
  holt die Terminal-Seite über `GET /services/terminal/cmd` vom Server und setzt ihn
  erst auf „Befehl einsetzen“ ein (`term.paste`). Das Terminal öffnet sich nicht von
  selbst.
  Das PDH führt weiterhin nie selbst einen Updatebefehl aus.
- Klassischer Rahmen: Menüeintrag unter „Dienste“, gleiche Seite.
- Handbuch: neues Kapitel „Terminal zum Host“ mit „So geht’s“, Kapitel
  „Administration“ (Recht) und „Versionen & Updates“ (Befehl im Terminal
  öffnen), Skizze `hb-fig-hostterm`. Änderungsprotokoll: `### Neu` und
  `### Sicherheit`.

## 5. Daten, Rechte, Migration

- Migration (nächste freie Nummer): Recht `services.terminal`, Kategorie
  „Dienste“, Beschreibung „Terminal zum Linux-Host öffnen (Administrator)“;
  nur der Rolle Administrator und nur „überall“; Tabelle `host_terminal_sessions`
  (Kennung UUIDv7, `user_id`, `server`, `started_at`, `ended_at`, `end_reason`,
  `remote_addr`). Aufbewahrung 365 Tage, Aufräumen im Tageslauf.
- `perm_gate.go`: Regeln für Seite und WebSocket; `apiV1OpenWrites` bekommt nichts.
- Bereichsadministrator `services.admin` hat das Recht **nicht** automatisch
  (Ausnahme zu „Bereichsadministrator hat alle Rechte des Bereichs“, im Handbuch
  und im Rechtetext genannt), weil es Hostzugriff ist.
- Protokollansicht: Tabelle auf der Terminal-Seite („Letzte Sitzungen“), nur mit
  dem Recht sichtbar.

## 6. Fehlerfälle

| Fall | Verhalten |
|---|---|
| Agent nicht erreichbar | „Der Update-Agent antwortet nicht.“ mit Hinweis, kein Wiederholen in Schleife. |
| Agent zu alt (kein `/v1/terminal`) | „Der Update-Agent kennt das Terminal noch nicht – Update ausführen.“ |
| Kennwort-Bestätigung abgelaufen | Rückfrage im Fenster, danach weiter. |
| Verbindung bricht ab | Shell läuft **nicht** weiter: Agent beendet die Sitzung (SIGHUP) nach 10 s. Kein „Wiederverbinden zur laufenden Shell“ in Teil 1. |
| Server startet neu / Update läuft | Sitzung endet, Fenster sagt es; kein stilles Wegbrechen. |
| Zu viele Sitzungen | „Es sind schon 4 Terminals offen.“ |

## 7. Tests

- Web: Rechte (ohne Recht 403, mit Recht in Abteilung 403, Spiegel/Wartung/
  Systembenutzer abgewiesen, fremder `Origin` abgewiesen, ohne Kennwort-
  Bestätigung abgewiesen), Protokolleintrag, Beenden bei Abmelden.
- Agent: Start nur als der Dienstbenutzer (nie root), Umgebung wird neu
  aufgebaut, Zeitlimits, Begrenzung der Sitzungen, Aufräumen, Ausgabe-Grenzen,
  Größenänderung. Läuft mit `-race` im Linux-Container.
- Wächter: kein zweiter Weg, der Prozesse als anderer Benutzer startet;
  Vorlage lädt `xterm.js` nur aus `/vendor/`; alle Texte in `pdh-boot` und den
  Katalogen.
- Browser (Edge, lokal mit Linux-Container, danach Testverbund): Fiori/Fluent,
  hell/dunkel, 320–1366 px, 130–160 %; Eingabe, Pfeiltasten, Strg+C, `vim`,
  Größe ändern, Einfügen; „Im Terminal öffnen“ aus der Dienste-Karte.

## 8. Zuschnitt

Ein Paket, drei Aufgaben nacheinander:

1. Agent: Pseudo-Konsole, Sitzungen, Grenzen (Tests im Linux-Container).
2. Web: Recht, Migration, Seite, WebSocket-Brücke, Protokoll, Rahmen
   (klassisch und neu), Menüband.
3. Dienste-Karte: „Im Terminal öffnen“, Handbuch, Änderungsprotokoll.

Version: nächste Korrekturversion nach dem Stand von `main`. Kein Einspielen auf
10.10.0.202 durch Claude. Der Agent auf 202 muss vom Anwender neu eingespielt
werden, bevor dort ein Terminal öffnet.

## 9. Entscheidungen, die ich als gesetzt annehme (bitte berichtigen)

1. Eine Shell je Person, höchstens 4 gleichzeitig am Server.
2. 15 min Leerlauf, 8 h Höchstdauer.
3. Keine Aufzeichnung der Tastenanschläge, nur Start und Ende.
4. `services.admin` bekommt das Recht **nicht** von selbst.
5. Kein Wiederverbinden zu einer laufenden Shell.
6. Kein Terminal im Docker-Testsystem.

## 10. Offene Fragen

- Soll `sudo` am Testverbund wie heute ohne Kennwort laufen (so ist es dort
  eingerichtet), oder soll die Shell immer ein Kennwort verlangen?
- Soll das Terminal auch im **Verbund** den anderen Server öffnen können
  (Weg über den Agenten des anderen Servers)? Vorschlag: nein, jeder Server
  öffnet nur seine eigene Shell.
