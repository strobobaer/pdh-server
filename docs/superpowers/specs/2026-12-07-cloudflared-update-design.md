# cloudflared aktuell halten – Entwurf

Stand: 07.12.2026 · Branch `feature/cloudflared-update` (ab `main` 0.82.115) · Version: nächste freie Korrekturversion beim Merge · Bau: Claude, Prüfung: Claude + Codex.

## Anlass

Anwender, 07.12.2026: „baue noch eine claudflared update funktion mit ein“. Das PDH richtet den Cloudflare-Tunnel heute nur ein (Skript `pdh-cloudflared.sh` aus dem Reiter „Cloudflare-Tunnel“, `internal/web/cloudflare_tunnel.go:172-259`). Danach bleibt `cloudflared` auf dem Stand der Einrichtung. Niemand sieht die Version, niemand spielt eine neue ein. Cloudflare unterstützt nur Versionen, die höchstens ein Jahr älter sind als die neueste; ältere können ohne Vorwarnung nicht mehr funktionieren. Dann ist das PDH von außen nicht mehr erreichbar.

## Entscheidungen des Anwenders (07.12.2026)

1. **Auslösung „B“:** Knopf **„Jetzt aktualisieren“** (mit Rückfrage wegen der kurzen Unterbrechung des Tunnels) **und** Schalter **„automatisch aktuell halten“**. Mit Schalter spielt das PDH eine neue Version von selbst im Wartungsfenster ein, **frühestens drei Tage nach ihrem Erscheinen**.

Ebenfalls dem Anwender genannt und nicht widersprochen (unten als „Festlegung von Claude“ geführt): Karte im Reiter „Cloudflare-Tunnel“, vorhandenes Recht `system.cloudflare`, Einzelserver **und** Verbund, Weg über das `.deb` von GitHub mit Rückfall.

## Befund an den Servern (07.12.2026, nur gelesen)

| Server | Installiert | Art | Dienst |
|---|---|---|---|
| 10.10.0.14 (Testverbund, passiv) | 2026.10.6 | Paket (`.deb`), **keine** Paketquelle | gestoppt, Autostart aus |
| 10.10.0.17 (Testverbund, aktiv) | 2026.10.6 | Paket (`.deb`), **keine** Paketquelle | läuft, Autostart aus |
| 10.10.0.202 (Einzelserver) | 2026.12.0 | Paket (`.deb`) **mit Paketquelle von Cloudflare** (`/etc/apt/sources.list.d/cloudflared.list`) | läuft, Autostart an, 4 Verbindungen |

- Überall liegt das Programm unter `/usr/bin/cloudflared` mit dem Verweis `/usr/local/bin/cloudflared`; Architektur `amd64`.
- `cloudflared --version` gibt `cloudflared version 2026.12.0 (built 2026-12-03-14:52 UTC)` aus – die Annahme unten stimmt.
- Die **laufende** Version steht unabhängig davon in `http://127.0.0.1:2024x/metrics` (`build_info{…,version="2026.12.0"}`).
- Auf 202 hat das Betriebssystem-Update cloudflared am 04.12.2026 von 2026.11.2 auf 2026.12.0 gehoben. Das Paket startet den Dienst dabei **nicht** neu: Der Tunnel läuft mit dem alten Programm weiter, bis er neu gestartet wird (dort zufällig durch einen Neustart am 07.12.).
- Folge: Mit der Regel „Paketquelle = nur Anzeige“ täte die neue Funktion auf 202, dem einzigen Server mit echtem Tunnel nach außen, nichts. Deshalb Weg B (Antwort 4 des Anwenders).

## Ziele

- Im Reiter „Cloudflare-Tunnel“ steht je Server: installierte Version, neueste Version mit Erscheinungsdatum, Art der Installation, Stand des Tunnels, letzter Lauf.
- Knopf „Jetzt aktualisieren“ und Schalter „automatisch aktuell halten“.
- Jedes Update wird geprüft (Dienst läuft, Tunnel hat Verbindungen). Klappt es nicht, stellt das PDH **von selbst** die vorige Version wieder her.
- Der Auftrag übersteht einen Neustart des Update-Agenten und den Verlust der Verbindung des Bedieners (der Tunnel ist ja kurz weg).
- Einzelserver (z. B. 10.10.0.202) und Verbund mit denselben Regeln.

## Nicht-Ziele

- cloudflared auf einem Windows-Rechner (Skript `pdh-cloudflared.ps1`): keine Anzeige, kein Update.
- Docker-Betrieb (`PDH_UPDATE_MODE=docker`): die Karte zeigt „im Docker-Betrieb nicht verfügbar“. Der Tunnel läuft dort auf dem Host, das PDH kommt nicht an ihn heran.
- Installation per `.rpm` (Rückfallweg des Skripts für Nicht-Debian-Systeme): Karte zeigt „nicht unterstützt – bitte von Hand aktualisieren“.
- Einrichten des Tunnels, Ändern von Token oder Zielen – bleibt wie heute.
- Der Zeuge (Docker-Container auf dem Windows-Rechner) – hat keinen Tunnel.

## Darf auf keinen Fall passieren

- Der Zugang von außen bleibt nach einem Update weg, ohne dass das PDH zurückstellt und laut meldet.
- Der Tunnel startet am passiven Server. Dann verteilt Cloudflare Anfragen auch an den Spiegel (nur lesen) – genau das verhindert pdh-ha heute (`cmd/pdh-ha/pgactor.go:715-735`).
- Ein Update läuft während eines Rollentauschs, eines Verbund-Updates, einer Wartung oder gleichzeitig mit PDH-Update, Betriebssystem-Update, ESPHome-Einrichtung oder Netz-Änderung (dpkg-Sperre, Dienst-Neustarts).
- Eine Datei wird eingespielt, deren Prüfsumme nicht stimmt oder die nicht von `github.com/cloudflare/cloudflared` stammt.
- Eine Version, die einmal gescheitert ist, wird automatisch wieder und wieder versucht.

## Ansätze

| | Ansatz | Bewertung |
|---|---|---|
| **1** | Paketquelle `pkg.cloudflare.com` eintragen, Update dem Betriebssystem-Update überlassen | Pakete sind dort signiert (Vorteil). Aber: kein Rückfall, kein gesteuerter Zeitpunkt (kommt mit dem nächsten Betriebssystem-Lauf), keine Prüfung des Tunnels, keine Karenz; im Verbund gibt es das Betriebssystem-Update noch gar nicht (Teil B nicht gebaut). Verworfen. |
| **2 (gewählt)** | Der Update-Agent lädt das `.deb` der gewählten Version von GitHub, prüft es, spielt es über eine eigene `systemd-run`-Einheit ein (wie das Betriebssystem-Update), hebt das vorige `.deb` für den Rückfall auf, prüft danach den Tunnel und stellt bei einem Fehlschlag selbst zurück | Passt zur heutigen Installation (`.deb` von GitHub, `dpkg -i`), gesteuerter Zeitpunkt, Rückfall, Prüfung, gleiche Bauteile wie das Betriebssystem-Update (Sperre, Einheit, Zustandsdatei). |
| **3** | Programm neben dem alten ablegen, Zeiger `active`/`previous` wie bei ESPHome | Passt nicht zum `.deb` unter `/usr/bin`: zwei Programme auf dem Server, Dienstdatei müsste umgeschrieben werden, dpkg wüsste nichts davon. Verworfen. |

## Bauweise

### Woher die Version kommt und wie die Datei geprüft wird

Nachgelesen am 07.12.2026 (Quellen am Ende):

- **Versionen** heißen `JJJJ.M.P` (z. B. `2026.12.0`, `2026.11.2`). Der Agent nimmt nur Namen, die genau `^20[0-9]{2}\.(1[0-2]|[1-9])\.[0-9]{1,3}$` entsprechen, und vergleicht sie als Zahlen.
- **Neueste Version:** `GET https://api.github.com/repos/cloudflare/cloudflared/releases?per_page=10` (ohne Anmeldung; Grenze 60 Anfragen je Stunde – eine Prüfung am Tag je Server reicht). Gezählt werden nur Einträge mit `draft=false`, `prerelease=false`, gültigem `tag_name` und einer Datei für die eigene Architektur. Das Erscheinungsdatum ist `published_at`.
- **Datei:** `cloudflared-linux-<arch>.deb`, `<arch>` aus `dpkg --print-architecture` (`amd64`, `arm64`, `armhf`, `i386`→`386`). Geladen wird nur von `https://github.com/cloudflare/cloudflared/releases/download/<Version>/<Datei>` (Weiterleitung zu GitHubs Ablage erlaubt), höchstens 100 MB.
- **Prüfsummen:** GitHub nennt je Datei ein Feld `digest` (`sha256:…`), Cloudflare schreibt zusätzlich in den Text jeder Veröffentlichung einen Block „SHA256 Checksums“ (`Datei: Prüfsumme`). Der Agent rechnet SHA-256 der geladenen Datei und verlangt: stimmt mit `digest` **und** mit der Zeile im Text überein. Fehlt eine der beiden Angaben, genügt die andere; fehlen beide, wird nichts eingespielt.
- **Signaturen** gibt es zu den Dateien auf GitHub nicht (keine `.sig`/`.asc`). Die Prüfsummen schützen vor kaputten Downloads und vertauschten Dateien, nicht vor einem übernommenen GitHub-Konto von Cloudflare. Gegen dieses Restrisiko hilft die Karenz von drei Tagen (eine untergeschobene Version fällt in der Regel vorher auf).
- **Inhalt des Pakets:** vor dem Einspielen `dpkg-deb -f <datei> Package Version Architecture` → muss `cloudflared`, die gewählte Version und die eigene Architektur sein.
- **Was das Paket beim Einspielen tut** (Skripte im Repository von cloudflared): `postinst` legt den Verweis `/usr/local/bin/cloudflared → /usr/bin/cloudflared` an und eine Merkdatei „vom Paketmanager installiert“ (schaltet die Selbst-Aktualisierung von cloudflared ab). Es **startet und aktiviert den Dienst nicht**. `postrm` räumt nur beim Entfernen auf, nicht beim Update. Ein laufendes cloudflared läuft während `dpkg -i` mit dem alten Programm weiter; erst der Neustart des Dienstes nimmt das neue.

### Arten der Installation (Erkennung bei jeder Prüfung)

| Art | Erkennung | Weg |
|---|---|---|
| **Paket von GitHub** (Normalfall, Skript des PDH, `pdh-ha-join.sh --voll`) | `dpkg-query -W cloudflared` liefert eine Version, keine Paketquelle für cloudflared in apt | `.deb`, wie unten beschrieben |
| **Programmdatei unter `/usr/local/bin`** (Rückfallweg des Skripts ohne dpkg/rpm) | kein Paket, `/usr/local/bin/cloudflared` ist eine echte Datei | **Festlegung von Claude: unterstützt.** Gleicher Ablauf mit der Datei `cloudflared-linux-<arch>` (eigene Prüfsumme). Der Agent darf `/usr/local/bin` beschreiben (`ReadWritePaths`): neue Datei daneben ablegen, `chmod 0755`, umbenennen (ein Schritt); die alte wird zur Rückfalldatei. Kostet wenig Code, dieselben Prüfungen. |
| **Paketquelle von Cloudflare** (`pkg.cloudflare.com` eingetragen – so auf 10.10.0.202) | `apt-cache policy cloudflared` nennt eine Quelle | **Entschieden (Anwender 07.12.2026): Weg B** – derselbe Ablauf mit dem `.deb` von GitHub wie im Normalfall. Die Paketquelle bleibt; spielt das Betriebssystem-Update dieselbe oder eine neuere Version ein, ist das kein Schaden. Nach einem **Rückfall** hält der Agent das Paket fest (`apt-mark hold cloudflared`), damit das Betriebssystem-Update die gescheiterte Version nicht wieder einspielt (das Skript `pdh-os-update` zählt festgehaltene Pakete seit 0.82.60 getrennt und lässt sie aus); vor **jedem** eigenen Einspielen gibt er es in derselben Einheit wieder frei (`apt-mark unhold cloudflared`, sonst verweigert `dpkg -i` das festgehaltene Paket) und hält es nur nach einem Rückfall erneut fest. Der Vermerk „gescheitert“ des PDH ist davon getrennt – hebt jemand das Festhalten von Hand auf, bleibt die Version in der Karte gescheitert. |
| `.rpm`, nicht gefunden | – | „nicht unterstützt“ bzw. „cloudflared ist nicht installiert – Einrichtung siehe Anleitung unten“ |

Die installierte Version liest der Agent mit `cloudflared --version` (Programm aus der Dienstdatei bzw. `/usr/bin/cloudflared`). Das prüft zugleich, dass das Programm startet. Die Ausgabe lautet `cloudflared version 2026.12.0 (built …)` (an den Servern gelesen); der Agent sucht die erste Zeichenfolge im Versionsmuster.

**Laufende Version (Festlegung von Claude):** Der Agent liest zusätzlich `build_info` aus `/metrics` des laufenden Tunnels (dieselben Ports wie `/ready`). Weicht sie von der installierten ab – etwa weil das Betriebssystem-Update das Paket getauscht, den Tunnel aber nicht neu gestartet hat –, zeigt die Karte „läuft noch mit 2026.11.2 – Tunnel neu starten, damit 2026.12.0 läuft“ und bietet den Knopf **„Tunnel neu starten“** (Rückfrage wie beim Update, `try-restart`, dieselbe Prüfung auf Verbindungen, gleiches Recht). Im Verbund nur am aktiven Server.

**Welcher Port gehört zum Dienst (aus der Prüfung des Entwurfs):** Die Dienstdatei nennt keinen `--metrics`-Port (`cmd/pdh-ha/tunnel_setup.go:119-120`); „Tunnel prüfen“ im Web nimmt heute den ersten der Ports 20241–20245, der antwortet (`internal/web/cloudflare_tunnel.go:352-372`). Läuft ein zweites cloudflared auf dem Server, kann das der falsche sein. Der Agent bekommt deshalb eine eigene Prüfung (der Code des Web-Handlers läuft im PDH, nicht im Agenten): Er liest die Prozessnummer des Dienstes (`systemctl show -p MainPID cloudflared`) und nimmt den Port, den genau dieser Prozess offen hält; antwortet nur ein Port, nimmt er den. Ist es nicht eindeutig, zeigt die Karte „Tunnel-Stand nicht eindeutig“, und die Prüfung nach einem Update zählt **nicht** als Erfolg über die Verbindungen, sondern nur als „Dienst läuft“ – wie bei einem Tunnel ohne Verbindung vorher (Rückfrage beim Knopf, Automatik lässt aus).

**Erkennung und Vergleich (aus der Prüfung des Entwurfs):** „Paketquelle“ heißt: `apt-cache policy cloudflared` nennt für den Kandidaten eine andere Quelle als `/var/lib/dpkg/status`; ohne apt gilt „nicht unterstützt“. Versionen vergleicht der Agent mit `dpkg --compare-versions` (eine Paketquelle kann ein Revisionssuffix anhängen); das Muster `JJJJ.M.P` gilt für die Namen bei GitHub und die Anzeige.

Einen Wechsel der Art (z. B. von `/usr/local/bin` auf das `.deb`) nimmt der Agent nie von selbst vor: Im Verbund steht der Pfad des Programms in der Dienst-Ergänzung von pdh-ha (`cmd/pdh-ha/tunnel_setup.go:120-125`), ein anderer Pfad würde sie ungültig machen.

### Ausführung durch den Update-Agenten

Der Agent läuft als root mit `ProtectSystem=full` (`install-update-agent.sh:85-86`); `/usr/bin` ist für ihn nur lesbar. Deshalb wie beim Betriebssystem-Update (`cmd/update-agent/os_update.go:295-361`):

- `dpkg -i` läuft **immer** über `systemd-run --wait --collect --quiet --unit=pdh-cfd-install-<zeit>-<n>`, Ausgabe in eine Datei unter `/run/pdh-cfd/`, nie über eine Pipe. So überlebt das Einspielen einen Neustart des Agenten; der Name der Einheit steht im Zustand, damit der Agent nach einem Neustart auf sie wartet statt ein zweites dpkg zu starten.
- **Festlegung von Claude: kein neues Hilfsskript.** Der Agent ruft feste Programme mit festen Argumenten (`dpkg -i <datei>`, `install -m 0755 … /usr/bin/cloudflared` für den Notfall-Rückfall). Pfade nur aus seinem eigenen Ordner `/var/cache/pdh-updater/cloudflared/` (Name nach Muster geprüft). Ein Skript unter `/usr/local/sbin` käme – wie `pdh-os-update` bei 0.82.59 – erst mit dem übernächsten PDH-Update auf den Server.
- Ist die dpkg-Sperre belegt (z. B. `unattended-upgrades`), versucht der Agent alle 10 s neu, höchstens 5 Minuten; danach „Paketverwaltung belegt – später erneut“.
- Den Dienst steuert der Agent mit `systemctl try-restart cloudflared`: **startet nur neu, wenn er läuft; startet nie einen gestoppten Dienst.** Damit kann der Agent am passiven Server den Tunnel gar nicht einschalten, und auf einem Einzelserver mit absichtlich gestopptem Tunnel bleibt er aus.
- Gemeinsame Sperre des Agenten (`lockAcquire`/`lockTryExclusive`, `os_update.go:116-209`) mit neuem Besitzer `lockCloudflared = "cloudflared-Update"`. Er zählt zu den **kurzen** Besitzern (in `lockShort`, `os_update.go:205-208`, eintragen – sonst gilt er als langer Besitzer): PDH-Update und Wartungsfenster warten auf ihn (bis 20 s bzw. 15 min). Damit das stimmt, hält der Auftrag die Sperre nur für Einspielen, Neustart und Prüfung (höchstens rund 3 Minuten) – Herunterladen und Prüfen der Datei laufen vorher ohne Sperre.
- `apt-mark hold/unhold` läuft in derselben `systemd-run`-Einheit wie `dpkg -i`, damit ein Neustart des Agenten nichts halb lässt.
- **Kein Datenbankfeld in Teil 1:** Den Stand für die Karte liefert der Agent (`GET /v1/cloudflared/status`); das PDH reicht ihn nur durch. Erst Teil 2 und 3 schreiben `app_settings`.
- Dateien: `/var/cache/pdh-updater/cloudflared/` (0700, root) mit der Datei der Zielversion und der **Rückfalldatei** der vorigen Version. Ältere werden aufgeräumt. Zustand in `<drStateDir>/cloudflared-job.json` und `<drStateDir>/cloudflared-state.json` (0600, wie `os-job.json`).

### Ablauf Einzelserver

Ein Auftrag mit Schritten (Muster `os_steps.go`); `advance` führt höchstens einen Schritt aus und speichert vor jedem Schritt, der etwas am System ändert.

1. **Prüfen vorher:** Art der Installation unterstützt; installierte Version lesbar; kein anderer Auftrag; nicht Docker; Einzelserver oder (Teil 3) Verbund-Regeln erfüllt. Stand des Tunnels merken: `/ready` auf `127.0.0.1:20241–20245` (wie „Tunnel prüfen“, `cloudflare_tunnel.go:352-372`) → Zahl der Verbindungen.
   - Ist der Tunnel schon **vor** dem Update ohne Verbindung, startet die Automatik nicht („Tunnel ist nicht verbunden – Update ausgelassen“). Der Knopf fragt nach („Der Tunnel hat jetzt keine Verbindung. Trotzdem aktualisieren? Geprüft wird dann nur, ob der Dienst läuft.“).
   - Läuft der Dienst gar nicht, wird nur das Programm getauscht und mit `--version` geprüft; kein Start.
2. **Herunterladen und prüfen** (ohne Sperre): Zieldatei, Prüfsummen, `dpkg-deb -f`. Fehlt die Rückfalldatei der **installierten** Version, lädt der Agent auch sie von GitHub und prüft sie gleich. Gibt es sie dort nicht mehr, kopiert er das jetzige Programm als Notfall-Rückfall. Ohne beides: kein Update („kein Rückweg“).
3. **Sperre** nehmen (exklusiv, `lockCloudflared`).
4. **Einspielen:** `dpkg -i` in eigener Einheit (bzw. Datei tauschen bei `/usr/local/bin`). Danach `cloudflared --version` = Zielversion, sonst Rückfall.
5. **Neustart:** `systemctl try-restart cloudflared`. Ab hier ist der Tunnel ein paar Sekunden weg; die Antwort an den Browser kann verloren gehen.
6. **Prüfung** (Frist 2 Minuten, alle 5 s): Dienst `active` und nicht neu gestartet (`NRestarts` gleich), `/ready` mit HTTP 200 und mindestens einer Verbindung. War der Tunnel vorher nicht verbunden (Rückfrage bestätigt): nur „Dienst läuft 60 s ohne Neustart“.
7. **Erfolg:** Ergebnis „cloudflared 2026.11.2 → 2026.12.0, Tunnel verbunden (4 Verbindungen)“, Sperre frei, vorige Datei bleibt als Rückfall.
8. **Fehlschlag → Rückfall:** vorige Datei einspielen (`dpkg -i` erlaubt den Schritt zurück; bei `/usr/local/bin` Datei zurück tauschen), `try-restart`, dieselbe Prüfung. Die Zielversion wird als **gescheitert** vermerkt, mit Grund und den letzten Zeilen von `journalctl -u cloudflared`.
9. **Rückfall auch gescheitert:** Zustand „Tunnel gestört“. Meldung an alle mit `system.cloudflare` überall und an die Administratoren, dauerhafte Warnung in der Statusleiste, Server-Protokoll mit Fehlerstufe. Der Zugang von außen ist dann weg – das Handbuch nennt den Befehl für jemanden im Haus: `sudo dpkg -i /var/cache/pdh-updater/cloudflared/<vorige>.deb && sudo systemctl restart cloudflared`.

**Wiederaufnahme:** Startet der Agent während des Auftrags neu, liest er `cloudflared-job.json`, nimmt die Sperre wieder und macht im gespeicherten Schritt weiter: läuft die Einheit von `dpkg` noch → warten; Schritt „Neustart“ → `try-restart` erneut (schadet nicht); Schritt „Prüfung“ → Frist läuft weiter. **Abbrechen** geht nur bis vor Schritt 4.

**Bediener verliert die Verbindung:** Die Karte fragt den Zustand beim Agenten ab (htmx alle 5 s, wie die Karte „Betriebssystem“). Nach dem Neuladen steht dort der laufende Schritt bzw. das Ergebnis. Der Knopf antwortet sofort mit „gestartet“, bevor der Tunnel neu startet.

**Zurück zur vorigen Version** (**Festlegung von Claude: ja**): eigener Knopf, solange eine Rückfalldatei da ist. Derselbe Ablauf ab Schritt 3 mit der vorigen Datei, ohne Karenz. Danach gilt die zurückgenommene Version als gescheitert (die Automatik nimmt sie nicht wieder). Nutzen: Ein Problem zeigt sich erst nach Stunden (z. B. einzelne Ziele im Tunnel), die Prüfung in Schritt 6 sieht es nicht.

### Ablauf im Verbund (Teil 3)

Grundsatz: **Jeder Server aktualisiert nur sein eigenes Programm über seinen eigenen Agenten.** pdh-ha bleibt für den Ablauf unverändert; es startet und stoppt den Tunnel weiter nach der Rolle (`reconcile`), Autostart bleibt aus (`keepAutostartOff`).

**Reihenfolge – Entscheidung des Anwenders (07.12.2026): erst der Spiegel, dann der aktive Server.** Der Tunnel nach außen bleibt ungestört, solange am Spiegel eingespielt wird. Was das bedeutet (Festlegungen von Claude, vor dem Bau von Teil 3 noch einmal vorzulegen): Am Spiegel läuft kein Tunnel; dort lässt sich nur prüfen, ob das Programm startet – ob der Tunnel mit der neuen Version verbindet, zeigt sich erst am aktiven Server. Damit der Spiegel nie lange eine ungeprüfte Version trägt, gehören beide Schritte zu **einem** Lauf.

1. **Spiegel:** Sein Agent lädt und prüft die Datei, spielt ein und prüft `cloudflared --version` (`try-restart` tut dort nichts). Scheitert das: Rückfall am Spiegel, Version gilt als gescheitert, der aktive Server bleibt unberührt.
2. **Meldung an den aktiven Server:** Der Spiegel kann nicht in die Datenbank schreiben (nur lesen). Er meldet „Version x eingespielt und gestartet“ über den Austausch von pdh-ha (je Knoten installierte cloudflared-Version und Ergebnis des letzten Laufs, Muster `net`/`maint_seq` aus 0.82.4, `cmd/pdh-ha/observe.go:261,373`). Diese Meldung ist damit nicht mehr nur Anzeige, sondern Voraussetzung für Schritt 3.
3. **Aktiver Server:** Erst wenn der Spiegel die Version meldet, läuft dort der Ablauf wie am Einzelserver (Unterbrechung ein paar Sekunden, Prüfung auf Verbindungen). Bei Erfolg schreibt sein PDH die Version als **geprüft** in `app_settings` (`cloudflared.released`). Bei Fehlschlag: Rückfall am aktiven Server, Version in `cloudflared.failed` – der Spiegel liest das (die Datenbank wird gespiegelt) und stellt ebenfalls auf die vorige Version zurück, damit er bei einer Übernahme nicht mit der gescheiterten Version startet.
4. **Frist:** Folgt der aktive Server nicht binnen 30 Minuten (Auftrag abgebrochen, Rollentausch, Wartung), stellt der Spiegel von selbst zurück und zeigt es in seiner Karte. Übernimmt der Spiegel in dieser Zeit die Rolle, läuft der Tunnel mit der neuen Version; der Agent prüft dann dort die Verbindungen und stellt bei Fehlschlag zurück (Restgefahr: bis zu 2 Minuten ohne Tunnel nach einer Übernahme mit einer schlechten Version).
5. **Knopf:** „Jetzt aktualisieren“ am aktiven Server stößt den ganzen Lauf an (erst Spiegel, dann selbst). Am Spiegel gibt es „Zurück zur vorigen Version“. Ist der Spiegel nicht erreichbar, fragt der Knopf nach, ob nur der aktive Server aktualisiert werden soll.

**Nie während** (der Agent fragt pdh-ha, `haCluster` in `window.go:475-492`): Verbund-Update oder Rollentausch läuft (`Update.Active`), Rolle nicht eindeutig „aktiv“ bzw. „passiv“, Wartung, pdh-ha nicht erreichbar, der andere Server nicht gesehen (nur aktiver Server). Wechselt die Rolle mitten im Auftrag, bricht der aktive Teil die Tunnel-Prüfung ab („Rolle gewechselt – nur Programm geprüft“) und vermerkt die Version **nicht** als gescheitert.

**Zusammenspiel mit dem Verbund-Update:** Der Spiegel holt die Datei vorher ohne Sperre und hält die Sperre nur Sekunden. Kommt genau dann ein Verbund-Update, wartet der Agent dort bis 20 s auf kurze Besitzer (`main.go:282-296`); das reicht. Im Wartungsfenster läuft der cloudflared-Schritt am aktiven Server **vor** der Übergabe an pdh-ha.

**Anzeige des anderen Servers:** Der Agent weiß nichts vom anderen Server. Damit die Karte am aktiven Server „Spiegel: 2026.11.2 (folgt)“ zeigen kann, meldet pdh-ha je Knoten die installierte cloudflared-Version und das Ergebnis des letzten Laufs in seinem Austausch mit dem anderen Server (Muster `net`/`maint_seq` aus 0.82.4, `cmd/pdh-ha/observe.go:261,373`). Das ist die einzige Änderung an pdh-ha, nur Anzeige. Ohne sie zeigt die Karte „Spiegel: Stand siehe dort“.

**Am Spiegel** zeigt die Karte den eigenen Stand. Erlaubt sind dort „Prüfen“, „Auf den Stand des aktiven Servers bringen“ und „Zurück“ (in `mirrorAllowedWrite`, wie bei ESPHome, `internal/web/mirror.go:42-51`). Der Schalter lässt sich am Spiegel nicht ändern (Datenbank nur lesbar); die Karte sagt das.

Bis Teil 3 gebaut ist, zeigt die Karte im Verbund die Versionen und den Hinweis „Im Verbund kommt das Update mit einer späteren Version“ (wie `osClusterMsg`).

### Automatik (Teil 2)

- **Schalter** `cloudflared.autoupdate` in `app_settings` (Datenbank – gilt im Verbund für beide Server). Das PDH gibt ihn beim Speichern und alle 5 Minuten an seinen Agenten (`POST /v1/cloudflared/config`) zusammen mit `released` und `failed`; der Agent merkt sich alles in `cloudflared-state.json`. So wirkt die Automatik auch, wenn das PDH gerade nicht läuft. Vorgabe: **aus** (Antwort 1).
- **Tägliche Prüfung** im Agenten (unabhängig vom Schalter): erste 10 Minuten nach dem Start, dann alle 24 h; „Jetzt prüfen“ in der Karte. Nur Abfrage bei GitHub, nichts wird geladen.
- **Kandidat der Automatik:** die neueste Version, die **mindestens 72 Stunden** veröffentlicht, neuer als die installierte und nicht als gescheitert vermerkt ist. Ist die neueste noch in der Karenz, kann eine ältere neue Version Kandidat sein.
- **Wann:** im Wartungsfenster (`cmd/update-agent/window.go`). Heute steht das Fenster ab Werk auf **aus** (`ha.DefaultWindow()`, `internal/ha/window.go:38-43`); eingestellt wird es in den Core-Einstellungen (täglich oder wöchentlich, Uhrzeit bzw. nach der Sicherung, „spätestens beginnen bis“). Ist das Fenster fällig (`ha.WindowDue`), führt der Agent den cloudflared-Schritt **als Erstes** aus – vor PDH-Update bzw. Betriebssystem-Update und vor der Übergabe an pdh-ha. Ein Fehlschlag hält das PDH-Update nicht auf. Das Ergebnis kommt mit in „Letztes Wartungsfenster“.
- **Ohne eingestelltes Fenster (Entscheidung des Anwenders, Antwort 2): eigene Uhrzeit.** Einstellung `cloudflared.autoupdate_time` in `app_settings` (Uhrzeit des Servers, Vorgabe 03:00; Festlegung von Claude), in der Karte neben dem Schalter. Sie gilt **nur**, solange kein Wartungsfenster eingestellt ist; mit Wartungsfenster läuft cloudflared wie beschrieben dort als Erstes, und die Karte sagt, welche der beiden Zeiten gerade gilt. Zur eigenen Uhrzeit läuft nur der cloudflared-Schritt (kein PDH-, kein Betriebssystem-Update), höchstens einmal am Tag, mit denselben Sperren.
- **Gescheiterte Versionen** (`cloudflared.failed`, mit Grund und Datum) versucht die Automatik nie wieder. Der Knopf darf sie mit Rückfrage erneut versuchen. Sobald eine neuere Version erfolgreich läuft, werden ältere Vermerke gelöscht.
- **Meldungen:** Fehlschlag (mit Rückfall) → Nachricht einmal je Version an alle mit `system.cloudflare` überall, Warnung in der Statusleiste, Server-Protokoll. Erfolg → nur Server-Protokoll und Karte.
- **Hinweis ohne Schalter:** Ist die installierte Version älter als 10 Monate, zeigt die Karte gelb „wird bald nicht mehr von Cloudflare unterstützt“, ab 12 Monaten rot (Festlegung von Claude; keine Mail).

### Oberfläche

Karte **„cloudflared auf diesem Server“** im Reiter „Cloudflare-Tunnel“ (`web/templates/server_config.gohtml`, Block `sc-cloudflare`), ganz oben vor „DNS, Proxy und Tunnel-Ziele“:

```
cloudflared auf diesem Server
Installiert: 2026.11.2 (Paket von GitHub)            Tunnel: verbunden, 4 Verbindungen
Neueste:     2026.12.0 vom 03.12.2026 – automatisch ab 06.12.2026
Spiegel (pdh): 2026.11.2 – folgt nach dem aktiven Server        ← nur im Verbund
Letzter Lauf: 06.12.2026 02:04 – 2026.11.1 → 2026.11.2, Tunnel verbunden
Vorige Version: 2026.11.1 (Rückfall vorhanden)
[Jetzt prüfen]  [Jetzt aktualisieren]  [Zurück zu 2026.11.1]
☑ automatisch aktuell halten (im Wartungsfenster, frühestens 3 Tage nach Erscheinen)
```

Zustände (eine Zeile oben, Farbe nur mit Bedeutung):

| Zustand | Anzeige | Knöpfe |
|---|---|---|
| aktuell | grün „aktuell“ | Prüfen, Zurück |
| neue Version da | „2026.12.0 verfügbar“ | Prüfen, Jetzt aktualisieren, Zurück |
| Karenz läuft | „automatisch ab 06.12.2026“ | wie oben (Knopf zeigt „erst seit 1 Tag veröffentlicht“) |
| Lauf läuft | Schritt in Klartext („Einspielen“, „Tunnel startet neu“, „Prüfe Verbindungen 0:40“) | Abbrechen bis vor dem Einspielen |
| gescheitert | rot „2026.12.0 gescheitert: Tunnel ohne Verbindung nach 2 min – zurück auf 2026.11.2“, aufklappbar die letzten Zeilen des Protokolls | Prüfen, erneut versuchen (Rückfrage) |
| Tunnel gestört (Rückfall gescheitert) | rot, Befehl für die Konsole | Prüfen, Zurück |
| nicht installiert | „cloudflared ist nicht installiert – Einrichtung siehe Anleitung unten“ | – |
| Paketquelle von Cloudflare / rpm | Hinweis aus der Tabelle oben | Prüfen |
| Agent zu alt (404) | „Der Update-Agent ist zu alt – zuerst das PDH aktualisieren.“ | – |
| Docker | „im Docker-Betrieb nicht verfügbar“ | – |
| ohne Recht | Anzeige wie oben, Hinweis „Das darf, wer das Recht ‚Cloudflare verwalten (DNS, Proxy, Tunnel)‘ hat.“ | keine |

- **Rückfrage beim Knopf:** „cloudflared auf 2026.12.0 aktualisieren? Der Tunnel ist dabei einige Sekunden unterbrochen. Wer das PDH gerade über das Internet nutzt, verliert kurz die Verbindung – auch du, wenn du über den Tunnel angemeldet bist. Klappt es nicht, stellt das PDH die vorige Version selbst wieder her.“ – „Aktualisieren“ / „Abbrechen“. Am Spiegel entfällt der Satz zur Unterbrechung.
- **Knopf und Karenz** (Festlegung von Claude): Der Knopf darf auch eine Version unter drei Tagen einspielen; die Rückfrage nennt dann „erst seit N Tagen veröffentlicht“.
- Fortschritt: Karte lädt sich alle 5 s nach, solange ein Lauf läuft. Ergebnis zusätzlich in der Statusleiste des neuen Rahmens.
- **Neuer Rahmen:** Die Knöpfe stehen in der Karte wie die übrigen Karten des Reiters. Der Umbau „Speichern und Aktionen nur im Menüband“ läuft getrennt; die Karte zieht dort mit, wenn der Reiter umgebaut wird.
- Fiori und Fluent, hell und dunkel, 320–1366 px; Farben nur aus `tokens.css` (`--ok`, `--warn`, `--err`), keine festen Werte.

### Rechte

- **Kein neues Recht** (Festlegung von Claude, dem Anwender genannt): vorhandenes `system.cloudflare` („Cloudflare verwalten (DNS, Proxy, Tunnel)“).
- Am Code geprüft: Der Reiter gehört zur Seite „Server-Einstellungen“, die ganz mit `canServerConfig` geschützt ist (Rolle Administrator **und** `system.server_config`, `internal/web/server_config.go:141`, `ServerConfigPage` Zeile 207). Wer den Reiter nicht öffnen darf, sieht die Karte also nie. Umgekehrt kann jemand den Reiter öffnen, ohne `system.cloudflare` zu haben – heute zeigen die Cloudflare-Karten dann den Hinweis „Das darf, wer das Recht … hat“ (`CanAPI`).
- **Regel:** Anzeige = wer den Reiter öffnen darf (`canServerConfig`). Jede Aktion (prüfen, aktualisieren, zurück, Schalter) = `canServerConfig` **und** `system.cloudflare` **überall**. Ein nur in einer Abteilung vergebenes `system.cloudflare` zählt nicht – das Programm wirkt auf den ganzen Server (Muster `osEverywhere`, `internal/web/os_updates.go:160-173`). Gate-Regeln in `perm_gate.go` für die neuen Routen (`gateEverywhere`), der Handler prüft zusätzlich.
- Abbrechen eines laufenden Auftrags wie beim Betriebssystem-Update: Recht „Automatische Wartung abbrechen“ (überall).
- Wer bisher `system.cloudflare` hat, darf damit künftig auch das Programm aktualisieren – das sind heute die Rollen, die den Tunnel per API verwalten. Niemand verliert ein Recht.

### Schnittstellen

Agent (Bearer-Token wie bisher, 404 = Agent zu alt):

- `GET /v1/cloudflared/status` – Art, installierte Version, Tunnel-Stand, neueste Versionen mit Datum, Kandidat, Auftrag, letzter Lauf, Rückfalldatei, Schalter, gescheiterte Versionen.
- `POST /v1/cloudflared/check` – GitHub jetzt fragen.
- `POST /v1/cloudflared/job/start {version, force}` – Auftrag (force nur nach Rückfrage, Einmal-Token wie beim Betriebssystem-Update).
- `POST /v1/cloudflared/job/abort`, `POST /v1/cloudflared/rollback`.
- `POST /v1/cloudflared/config {auto, released, failed}` – vom PDH.

PDH: `POST /admin/server-config/cloudflared/{check,install,rollback,auto}` und `GET …/cloudflared/card` (Karte zum Nachladen).

### Handbuch und Änderungsprotokoll

- `web/templates/help.gohtml`, Kapitel `#server` (Kasten Cloudflare-Tunnel, Zeilen um 2675): neuer Kasten „So hältst du cloudflared aktuell“ (Knopf, Schalter, Wartungsfenster, was die Karte zeigt, was bei „gescheitert“ zu tun ist, Befehl für die Konsole). Kapitel `#versions`: ein Satz mit Verweis. Kapitel `#admin`: `system.cloudflare` erlaubt jetzt auch das Programm-Update. Im Verbund (Teil 3) in `#hb-verbund-update` die Reihenfolge.
- Skizze `hb-fig-*` des Reiters, falls vorhanden, um die Karte ergänzen.
- `CHANGELOG.md`: `### Neu` (Karte, Knopf, Schalter, Rückfall), `### Sicherheit` (Prüfsummen, Recht überall).

## Tests

- **Agent (Schrittmaschine mit gestellten Befehlen):** Erfolg; Prüfsumme falsch (eine bzw. beide Angaben); falsches Paket in `dpkg-deb -f`; dpkg-Sperre belegt → Wiederholung; Tunnel ohne Verbindung nach dem Neustart → Rückfall → Version gescheitert; Rückfall scheitert → „Tunnel gestört“; Dienst gestoppt → kein Start, nur Programm; Neustart des Agenten in jedem Schritt (Einheit läuft noch, Prüfung läuft weiter); gemeinsame Sperre mit PDH-Update, Betriebssystem-Update, ESPHome, Netz-Änderung; Docker gesperrt; Programmdatei unter `/usr/local/bin`; Paketquelle von Cloudflare → nur Anzeige; GitHub-Antwort mit Entwurf, Vorab-Version, ungültigem Namen, fehlender Architektur.
- **Kandidat und Karenz:** reine Funktion mit Uhr (72 h, gescheiterte Versionen, ältere neue Version in der Karenz der neuesten).
- **Wartungsfenster:** cloudflared-Schritt zuerst, Fehlschlag hält PDH-Update nicht auf, Fenster aus → nichts.
- **Verbund (Teil 3):** Spiegel spielt nur `released` ein; `try-restart` am Spiegel startet nie; kein Lauf bei `Update.Active`, Wartung, unklarer Rolle; Rollenwechsel mitten im Auftrag → nicht gescheitert. pdh-ha: neues Feld im Austausch, alte Gegenstelle ohne Feld.
- **Web:** Karte in allen Zuständen; ohne `system.cloudflare` keine Knöpfe; nur in einer Abteilung → keine Aktion (Handler und Gate); Spiegel erlaubt nur die drei Routen; Handbuch-Tests (`TestHelpChaptersMatch`).
- Labor: GitHub-Antwort und Dateien aus einer gestellten Quelle (Adresse für Tests ersetzbar wie `esppdhPyPIURL`), nie echtes GitHub in Tests.

## Abnahme

- **Testverbund:** Erst nur lesend prüfen, ob dort cloudflared installiert ist und wie (`systemctl list-unit-files cloudflared.service`, `dpkg-query -W cloudflared`, `cloudflared --version` auf 10.10.0.14 und .17) – `pdh-ha-join.sh` installiert es nur mit `--voll`. Ohne Tunnel-Token lässt sich die Verbindung nicht prüfen; für eine echte Abnahme bräuchte es einen eigenen Test-Tunnel im Cloudflare-Konto des Anwenders (nur er kann ihn anlegen). Ohne ihn: Karte, Prüfen, Einspielen am Spiegel (Programmtausch) und Zurück.
- **10.10.0.202** (Einzelserver, echter Tunnel): nur durch den Anwender, mit Sicherung vorher. Vorher nur lesend klären: Art der Installation (`dpkg-query -W cloudflared`), Version. Ablauf: Karte ansehen, „Jetzt aktualisieren“, Tunnel von außen prüfen, „Zurück“, wieder vor.

## Schnitt in Teilpakete

1. **Teil 1 – Einzelserver:** Agent (installierte und laufende Version lesen, GitHub prüfen, Auftrag mit Herunterladen, Prüfen, Einspielen, Neustart, Prüfung, Rückfall, Zurück, Wiederaufnahme), Karte mit Knopf und Rückfrage, „Tunnel neu starten“, Rechte, Handbuch. Im Verbund nur Anzeige und Hinweis. Auf 10.10.0.202 arbeitet er nach Weg B (Antwort 4).
2. **Teil 2 – Automatik:** Schalter, tägliche Prüfung, Karenz, Wartungsfenster oder eigene Uhrzeit, gescheiterte Versionen, Meldungen, Altershinweis.
3. **Teil 3 – Verbund:** Spiegel zuerst, Meldung über pdh-ha, dann der aktive Server, Rückfall beider, Sperren gegen Rollentausch/Verbund-Update/Wartung, Anzeige des anderen Servers über pdh-ha.

**Bis zur Vorstellung am 12.12.2026 realistisch:** Teil 1 samt Schlussprüfung und Testverbund. Teil 2 nur, wenn Teil 1 bis Mittwoch gemergt ist. Teil 3 danach.

## Festlegungen von Claude (dem Anwender am 07.12.2026 vorgelegt)

- Karte im Reiter „Cloudflare-Tunnel“, tägliche Prüfung; Recht `system.cloudflare` überall plus Zugang zu den Server-Einstellungen; kein neues Recht, keine Migration.
- Weg 2 (`.deb` von GitHub, Rückfall, Prüfung); kein neues Hilfsskript, feste Befehle über `systemd-run`.
- Prüfsummen von GitHub (`digest`) und aus dem Text der Veröffentlichung; ohne beide kein Einspielen.
- `systemctl try-restart` statt `restart`/`start` – startet nie einen gestoppten Tunnel.
- Programmdatei unter `/usr/local/bin` wird unterstützt; `.rpm` nur Anzeige; Paketquelle von Cloudflare: Weg B (Antwort 4).
- Die Karte zeigt auch die laufende Version und bietet „Tunnel neu starten“, wenn sie von der installierten abweicht.
- Knopf „Zurück zur vorigen Version“; zurückgenommene Version gilt als gescheitert.
- Knopf ohne Karenz (mit Hinweis); Automatik mit 72 h.
- Im Verbund Spiegel zuerst (Antwort 3, Entscheidung des Anwenders); Ablauf als ein Lauf mit Frist und Rückfall beider Server – Festlegungen von Claude, vor Teil 3 vorzulegen.
- Altershinweis ab 10 bzw. 12 Monaten, ohne Mail.

## Antworten des Anwenders (07.12.2026, je Frage einzeln beantwortet)

1. **Schalter „automatisch aktuell halten“: Vorgabe aus** (wie empfohlen). Die Karte warnt, wenn die Version alt wird.
2. **Ohne eingestelltes Wartungsfenster: eigene Uhrzeit für cloudflared** (abweichend von der Empfehlung „nichts einspielen“). Folge für Teil 2: siehe „Automatik“.
3. **Im Verbund: Spiegel zuerst, dann der aktive Server** (abweichend von der Empfehlung „aktiv zuerst“). Folge für Teil 3: siehe „Ablauf im Verbund“ – der Abschnitt ist neu gefasst und wird vor dem Bau von Teil 3 noch einmal vorgelegt.
4. **Paketquelle von Cloudflare (10.10.0.202): Weg B** (wie empfohlen). Knopf und Automatik arbeiten dort wie überall (Datei von GitHub, Prüfung, Rückfall); nach einem Rückfall hält das PDH das Paket fest (`apt-mark hold`), bis eine neuere Version klappt; vor jedem eigenen Einspielen gibt es das Paket wieder frei.

Hinweis: Ein erstes „passt“ des Anwenders vom selben Tag hatte Claude als Zustimmung zu allen vier Empfehlungen gelesen; der Anwender hat die Fragen danach einzeln beantwortet – es gelten die Antworten oben. Teil 1 (Einzelserver) hängt nur von Antwort 4 ab und wird zuerst gebaut.

### Nachtrag vom 07.12.2026 (Fragen aus der Planprüfung von Teil 1, Antwort „Passt alles“)

5. **Von Hand mit `apt-mark hold` festgehaltenes cloudflared:** Das PDH hebt das Festhalten nicht ungefragt auf. Die Karte zeigt „festgehalten“ und fragt vor dem Einspielen nach. (Ergänzt Antwort 4: Ein Festhalten, das das PDH selbst nach einem Rückfall gesetzt hat, gibt es weiter ohne Nachfrage frei.)
6. **Aktiver `cloudflared-update.timer` (Art „Programmdatei“):** Das PDH lehnt das Update ab, solange der Zeitgeber aktiv ist, und sagt, wie man ihn abschaltet.
7. **„Tunnel neu starten“ scheitert:** Das PDH spielt die bisher laufende Version wieder ein und hält sie fest, wie beim Update.
8. **Dauerhafte Warnung „Tunnel gestört“ in der Statusleiste** gehört zu Teil 1 (Ablauf Einzelserver, Schritt 9).
9. **Texte der Karte „cloudflared auf diesem Server“** bleiben nur deutsch, wie der ganze Reiter „Cloudflare-Tunnel“.

## Nicht geklärt / Annahmen

- Ob alle Dienstdateien `--no-autoupdate` tragen. Die von pdh-ha geschriebene trägt es (`cmd/pdh-ha/tunnel_setup.go:119-120`); offen bleibt die vom Einrichtungsskript am Einzelserver. Bei der Programmdatei unter `/usr/local/bin` ohne diesen Schalter könnte sich cloudflared selbst aktualisieren; die Karte soll das erkennen und darauf hinweisen (beim Bau klären).
- Verhalten von pdh-ha, wenn der Agent bei einem Verbund-Update nach 20 s mit 423 antwortet (Teil 3, am Code prüfen).
- Am Testverbund läuft ein Tunnel am aktiven Server (Dienst `active`); ob er Verbindungen hat, ist nicht gelesen – vor der Abnahme `/ready` dort ansehen.
- Es gibt keine Signatur für die Dateien auf GitHub; die Restgefahr steht oben.

## Quellen (nachgelesen 07.12.2026)

- GitHub-Schnittstelle der Veröffentlichungen: `https://api.github.com/repos/cloudflare/cloudflared/releases` (2026.12.0 vom 03.12.2026; Feld `digest`; Block „SHA256 Checksums“ im Text; keine Signaturdateien).
- Paketskripte: `https://github.com/cloudflare/cloudflared/blob/master/postinst.sh`, `postrm.sh`.
- Unterstützung „innerhalb eines Jahres nach der neuesten Version“: `https://developers.cloudflare.com/cloudflare-one/networks/connectors/cloudflare-tunnel/downloads/`.
