# Labor: Zurücksetzen eines gescheiterten Updates (Einzelserver)

Probe in einer **Wegwerf-VM**: frisches Ubuntu, PDH als Einzelserver (systemd, PostgreSQL), danach löschen. Nie am
Testverbund, nie an 10.10.0.202, nie an `pipi`. Entwurf: `docs/superpowers/specs/2027-01-02-update-rueckweg-design.md`.

Alle Befehle laufen **in der VM**, im PDH-Ordner (`cd /opt/pdh-server`). Vorher:

1. Diesen Stand (ab 0.82.550) einrichten, das PDH läuft, `curl -s http://127.0.0.1:8090/health` meldet „ok“.
2. Im Ausgangsstand eine Aufgabe „Probe vorher“ anlegen. Sie muss nach jedem Zurücksetzen noch da sein.
3. Einen neueren Commit auf dem Update-Zweig bereitstellen (eigener Zweig, `PDH_UPDATE_BRANCH` in `/etc/pdh/update-agent.env`).
4. Abbild der VM anlegen. **Vor jedem Fall dorthin zurück.**

Hilfsbefehle:

    stand() {
      echo "PDH: $(systemctl is-active pdh)"; sudo ls /var/lib/pdh-dr/pdh-startsperre.json
      sudo sha256sum bin/pdh
      sudo -u postgres psql -XAtc "SELECT datname, oid FROM pg_database WHERE datname LIKE 'pdh%'"
      sudo journalctl -u pdh-update-agent -n 20 --no-pager
    }
    scheitern() { sudo iptables -I INPUT -i lo -p tcp --dport 8090 -j REJECT; }   # neue Version „antwortet nicht“
    heilen()    { sudo iptables -D INPUT -i lo -p tcp --dport 8090 -j REJECT; }
    warten()    { until sudo grep -q '"Phase": *"zuruecksetzen"' /var/lib/pdh-dr/update-job.json; do sleep 0.2; done; }

Update jeweils über Core-Einstellungen → „Update installieren“ starten. `scheitern` nach dem Countdown ausführen, wenn das
Protokoll des Agenten den Lauf `--finish` zeigt. Das Zurücksetzen beginnt nach der Prüffrist (10 Minuten).

Für die Fälle 4 und 5 muss der Tausch lange genug dauern. Dafür vorher eine Bremse einsetzen und danach wieder entfernen:

    sudo tee /usr/local/sbin/runuser >/dev/null <<'B'
    #!/bin/bash
    [ -e /var/lib/pdh-dr/pdh-startsperre.json ] && [ ! -e /root/weiter ] && sleep 60
    exec /usr/sbin/runuser "$@"
    B
    sudo chmod 755 /usr/local/sbin/runuser
    # entfernen: sudo rm /usr/local/sbin/runuser

**Richtig ist immer:** Läuft das PDH, gehören Prüfsumme und OID zum selben Stand. Liegt die Sperre, läuft das PDH nicht.

## 1. Absichtlich misslungenes Update

    scheitern; warten; heilen; sleep 120; stand

Erwartet: PDH `active` in der bisherigen Version, keine Sperre, Datenbank `pdh` mit **neuer** OID, daneben
`pdh_fehlgeschlagen_…` mit der früheren. Protokoll: „Startsperre entfernt – Programm und Datenbank passen zusammen (old)“.
„Probe vorher“ ist da.

## 2. PDH lässt sich nicht stoppen

    sudo mkdir -p /etc/systemd/system/pdh.service.d
    printf '[Unit]\nRefuseManualStop=yes\n' | sudo tee /etc/systemd/system/pdh.service.d/95-probe.conf

Erst **nach** `--finish` mit `sudo systemctl daemon-reload` wirksam machen (sonst bricht schon das Update ab), dann:

    scheitern; warten; heilen; sleep 60; stand

Erwartet: neue Version läuft weiter, OID unverändert, keine Sperre, keine zweite Datenbank. Meldung: „Nicht zurückgesetzt: PDH
ließ sich nicht stoppen … Die neue Version … und ihre Datenbank bleiben unverändert“.

## 3. Platte voll beim Einspielen

Die Datenbank muss größer sein als der freie Rest. Nach `--finish`:

    frei=$(df --output=avail -k /var/lib/postgresql | tail -1)
    sudo fallocate -l $((frei - 20000))K /var/lib/postgresql/fuellung
    scheitern; warten; heilen; sleep 120; sudo rm /var/lib/postgresql/fuellung; stand

Erwartet: neue Version läuft, OID unverändert, `pdh_rueckweg` ist wieder entfernt, keine Sperre. Meldung: „Sicherung nicht
eingespielt“ oder „Datenbank für den Rückweg nicht angelegt“.

## 3a. Start und Stromausfall während des Einspielens

Mit großer Datenbank: `scheitern; warten; heilen`, und sobald das Protokoll „Sicherung … wird in eine zweite Datenbank eingespielt“ zeigt:
`sudo systemctl start pdh` (muss abgelehnt werden), dann die VM hart ausschalten und einschalten, `stand`.

Erwartet: PDH bleibt `inactive`, Sperre da, das Einspielen beginnt von vorn; am Ende läuft die bisherige Version ohne Sperre.

## 4. Stromausfall zwischen Programm- und Datenbanktausch

Bremse einsetzen, dann:

    scheitern; warten; heilen
    until sudo test -e /var/lib/pdh-dr/pdh-startsperre.json && sudo grep -q . /var/lib/pdh-build/stage/.vorwaerts; do sleep 0.2; done
    stand

Erwartet: PDH `inactive`, Sperre da, Prüfsumme wie `old`, OID wie `new`. Jetzt die VM **hart ausschalten** (nicht
herunterfahren), einschalten und gleich `stand`:

Erwartet: PDH `inactive`, `journalctl -u pdh -b` zeigt „Assertion failed“. Nach `sudo touch /root/weiter` und höchstens zwei
Minuten: PDH `active` in der bisherigen Version, neue OID, keine Sperre.

Dasselbe noch einmal, vor dem Einschalten des Agenten aber ohne Auftrag: nach dem Hochfahren
`sudo systemctl stop pdh-update-agent; sudo rm /var/lib/pdh-dr/update-job.json; sudo touch /root/weiter; sudo systemctl start pdh-update-agent`.
Erwartet: Das **neue** Programm kommt zurück, die Datenbank bleibt, PDH `active`.

## 5. Datenbankdienst beim Hochfahren nicht verfügbar

Wie Fall 4, vor dem harten Ausschalten `sudo systemctl disable postgresql` (Ubuntu: dazu `sudo systemctl mask postgresql@<Version>-main`).
Nach dem Einschalten fünf Minuten warten, dann `stand`.

Erwartet: Sperre bleibt Byte für Byte, PDH `inactive`, Protokoll „Datenbank nicht erreichbar“ etwa alle 30 Sekunden. Dann
`sudo systemctl unmask postgresql@<Version>-main; sudo systemctl enable --now postgresql; sudo touch /root/weiter`: Nach höchstens zwei Minuten läuft das PDH.

## 6. Zusatzdatei durch eine spätere überschrieben

    printf '[Unit]\nAssertPathExists=\n' | sudo tee /etc/systemd/system/pdh.service.d/90-spaet.conf; sudo systemctl daemon-reload
    scheitern; warten; heilen; sleep 120; stand

Erwartet: neue Version läuft, OID unverändert, keine Sperre. Meldung: „der Dienst pdh beachtet die Startsperre nicht“.

## 7. Wiederherstellen bei stehender Sperre

Wie Fall 4 bis zur stehenden Sperre (Bremse bleibt ohne `/root/weiter`). Dann:

    sudo PDH_UPDATE_MODE=systemd ./install_update.sh; echo "Ende: $?"
    sudo ./install-update-agent.sh; echo "Ende: $?"

Erwartet: beide „Abbruch, nichts geaendert“, Ende 1, `stand` unverändert. Dann die Bremse entfernen und:

    sudo bash scripts/pdh-restore.sh --from <Sicherungsordner>     # einmal mitten im Einspielen mit Strg+C abbrechen: Sperre bleibt
    sudo bash scripts/pdh-restore.sh --from <Sicherungsordner>     # ganz durchlaufen lassen

Erwartet: Nach dem Abbruch liegt die Sperre noch, PDH und Update-Agent sind aus. Nach dem zweiten Lauf: PDH `active`, weder Sperre
noch `update-job.json`.

## Schon in Containern geprüft (02.01.2027)

Ubuntu 24.04 (systemd 255, PostgreSQL 16) und 26.04 (systemd 259, PostgreSQL 18) mit dem echten Agenten, dem echten
`install_update.sh` und einem kleinen Ersatzprogramm statt des PDH: Tausch, Abbruch wegen nicht eingesetztem Programm und wegen unbrauchbarer Sicherung, Fall 2, Fall 4 und 5 zusammen
(`docker kill`), Fall 4 ohne Auftrag, Fall 6 und die Ablehnungen aus Fall 7. Offen bleiben dort: das echte PDH samt `--rollback` mit
Bau, Fall 3, das Wiederherstellen und ein echter Stromausfall (`docker kill` verliert keine ungeschriebenen Daten).

## Wiederherstellung bricht ab

Mit einer Grundsicherung auf einem Laufwerk `pdh-restore.sh` starten und die VM **hart ausschalten**, sobald „Spiele die Datenbank
zurück“ erscheint. Einschalten, zwei Minuten warten, `stand`.

Erwartet: PDH `inactive`, in `pdh-startsperre.json` steht `"wartung": true`, das Protokoll des Agenten nennt „Wiederherstellung nicht
fertig“, sonst ändert er nichts. Skript noch einmal starten: Das PDH läuft, Sperre und Auftrag sind fort.

## Auftrag eines älteren Agenten

Im Ausgangsstand eine Version vor 0.82.550 einrichten und auf diesen Stand aktualisieren. Scheitert das, setzt noch der alte Agent
zurück. VM hart ausschalten, sobald im Auftrag `"rb_step": "restore"` steht, dann den neuen Agenten einsetzen und starten.

Erwartet: Das PDH wird gestoppt und gesperrt, die Sicherung eingespielt, getauscht, danach läuft die bisherige Version.
