# Labor: Internetzugang (aufbrechende Firewall)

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

Das PDH des Ubuntu-Servers steht danach unter `http://127.0.0.1:18490`. Beim ersten Öffnen führt es durch die Einrichtung;
den Einrichtungscode nennt das Protokoll (`docker exec pdh-lab-proxy-ubuntu-1 journalctl -u pdh --no-pager | grep -i code`).

## Proben

    bash deploy/lab/proxy/labor.sh ubuntu
    bash deploy/lab/proxy/labor.sh debian

Beide nacheinander, sie teilen sich die Datenbank. Dauer je etwa zehn Minuten. Geprüft werden: unbrauchbare Zertifikate, Anwenden und Bestätigen, Verschlechterung,
abgelaufene Frist, Stromausfall mitten im Anwenden und während der Frist, ein Dienst, der nicht mehr startet, fremde
Dateien, Verbund, der Notausgang ohne PDH, Agent und Internet sowie Docker mit und ohne Neustart. Am Ende muss `/etc` wie am Anfang sein.
Erwartet: letzte Zeile „… ok, 0 Fehler“.

Ziele vom Aufbrechen ausnehmen (regulärer Ausdruck): `LAB_FREI='github\.com' docker compose … up -d firewall`.

## Beenden

    docker compose -f deploy/lab/proxy/docker-compose.yml down -v
