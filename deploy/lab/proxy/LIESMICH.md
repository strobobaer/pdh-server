# Labor: Internetzugang (aufbrechende Firewall, Proxy)

Nur zum Testen. Zwei Server mit systemd (Ubuntu 24.04 und Debian 13) stehen hinter einer Firewall, die Port 443
aufbricht (mitmproxy, durchsichtig – ohne Proxy-Adresse). Stammzertifikat und Schlüssel der Firewall entstehen beim
ersten Start und liegen nur im Docker-Volume `pdh-lab-proxy_ca`. Kennwörter in `lab-setup.sh` gelten nur hier.
Der Compose-Name ist `pdh-lab-proxy`; andere Behälter werden nicht berührt. Die Server laufen mit `privileged`
(systemd und Docker im Behälter) – nur auf dem Entwicklungsrechner starten.

## Starten

Rechner: Windows-PC, Git Bash, im Hauptordner des Projekts:

    mkdir -p D:/pdh-tmp/proxy-lab
    CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o D:/pdh-tmp/proxy-lab/pdh ./cmd/server
    CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o D:/pdh-tmp/proxy-lab/pdh-update-agent ./cmd/update-agent
    export LABOR_BIN=D:/pdh-tmp/proxy-lab
    docker compose -f deploy/lab/proxy/docker-compose.yml up -d --build

Das PDH des Ubuntu-Servers steht danach unter `http://127.0.0.1:18490`. Die Proben legen ein gesperrtes Konto an, falls noch keines da ist.
Zum Anmelden im Browser vorher einmal öffnen: Dann führt es durch die Einrichtung;
den Einrichtungscode nennt das Protokoll (`docker exec pdh-lab-proxy-ubuntu-1 journalctl -u pdh --no-pager | grep -i code`).

## Proben

    bash deploy/lab/proxy/labor.sh ubuntu
    bash deploy/lab/proxy/labor.sh debian

Beide nacheinander, sie teilen sich die Datenbank. Dauer je etwa zehn Minuten. Geprüft werden: unbrauchbare Zertifikate, Anwenden und Bestätigen, Verschlechterung,
abgelaufene Frist, Stromausfall mitten im Anwenden und während der Frist, ein Dienst, der nicht mehr startet, fremde
Dateien, Verbund, der Notausgang ohne PDH, Agent und Internet sowie Docker mit und ohne Neustart. Am Ende muss `/etc` wie am Anfang sein.
Erwartet: letzte Zeile „… ok, 0 Fehler“.

Proxy-Adresse und Anmeldung (Etappe 2), danach einzeln:

    bash deploy/lab/proxy/labor-proxy.sh ubuntu
    bash deploy/lab/proxy/labor-proxy.sh debian

Der Server verliert dabei seinen direkten Weg ins Internet. Zwei Proxys stehen bereit: `172.31.77.3:3128` ohne und `172.31.77.4:3128` mit
Anmeldung. Geprüft werden Eintragen, Wechseln, alle Rückwege samt Stromausfall, ein ausgefallener Proxy, von Hand Eingetragenes, apt, git, Python,
Docker, ein nachgestelltes Nextcloud, Zertifikat und Proxy zusammen – und dass das Kennwort nirgends auftaucht. Der letzte Abschnitt setzt das
PDH auf eine ältere Fassung zurück; dafür beide Programme der Version davor nach `$LABOR_BIN/alt` bauen (fehlen sie, entfällt er).

Eigenes Zertifikat (Etappe 4): `proxy-cert` (`172.31.77.6`) ist ein Proxy mit `https://`. Port 3128 verlangt ein Zertifikat, 3129 Zertifikat
und Anmeldung, 3130 fragt nach keinem. Alle Zertifikate und Schlüssel erzeugt `ausweis.sh` im Behälter; nichts davon gehört ins Repository:

    bash deploy/lab/proxy/labor-ausweis.sh ubuntu
    bash deploy/lab/proxy/labor-ausweis.sh debian

Geprüft werden: Proxy unbekannt, Zertifikat fehlt, fremd, nicht gefragt, unbrauchbar, Anwenden, Wechseln, alle Rückwege samt Stromausfall, ein Proxy, der
das Zertifikat nicht mehr annimmt, ein beschädigtes Zertifikat (ersetzen, entfernen), der Rückgang auf eine Fassung davor (beide Programme nach
`$LABOR_BIN/alt`, siehe oben) – und dass der Schlüssel nirgends auftaucht. Ein neues Zertifikat zum Probieren im Browser
gibt `docker exec pdh-lab-proxy-proxy-cert-1 bash /ausweis.sh neu name` aus (PEM mit Schlüssel).

Beide Server im Verbund (Etappe 3): zwei eigene Behälter `eins` und `zwei` (Debian 13) mit PostgreSQL und `pdh-ha`. Dafür zusätzlich `pdh-ha`
bauen und nur diese Behälter starten; die Proben richten den Verbund beim ersten Aufruf selbst ein und dauern etwa 45 Minuten:

    CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o D:/pdh-tmp/proxy-lab/pdh-ha ./cmd/pdh-ha
    docker compose -f deploy/lab/proxy/docker-compose.yml --profile verbund up -d --build firewall proxy proxy-login proxy-cert eins zwei
    bash deploy/lab/proxy/labor-verbund.sh

Geprüft werden: Reihenfolge erst passiv, dann aktiv, Bestätigen, Frist und Zurücknehmen an beiden, ein Server, der ablehnt oder ausfällt,
Nachholen, Angleichen, Proxy mit Anmeldung, eigenes Zertifikat, Rollentausch davor, während einer offenen Änderung und während des Anwendens, Neustart von Docker ohne Übernahme, ein
Einzelserver mit Zertifikat, der Verbund wird, und mit „Automatik echt“ der Ausfall des aktiven Servers mitten im Auftrag (beim Anwenden, kurz vor
Fristende, nach der Bestätigung): Der andere muss immer übernehmen. Dazu, dass kein
Verbundverkehr im Protokoll der Proxys steht und das Kennwort nirgends auftaucht. Beim Beenden `--profile verbund` mitgeben.

Mehrere Labore nebeneinander: `LABOR_NAME` setzen (gilt für Compose und Proben). Das Netz 172.31.77.0/24 kann nur eines benutzen.

Ziele vom Aufbrechen ausnehmen (regulärer Ausdruck): `LAB_FREI='github\.com' docker compose … up -d firewall`.

## Beenden

    docker compose -f deploy/lab/proxy/docker-compose.yml down -v
