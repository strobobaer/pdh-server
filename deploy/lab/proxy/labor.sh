#!/bin/bash
# Proben des Rückwegs von „Internetzugang“ gegen einen echten systemd-Server hinter einer aufbrechenden Firewall.
# Aufruf auf dem Entwicklungsrechner (Git Bash), Labor läuft schon: bash labor.sh ubuntu|debian
set -u
export MSYS_NO_PATHCONV=1
S=${1:?ubuntu oder debian}; C=pdh-lab-proxy-$S-1; F=pdh-lab-proxy-firewall-1
ok=0; bad=0
x() { docker exec -i "$C" bash -c "$1"; }
api() { # api <pfad> [json]
  if [[ $# -gt 1 ]]; then printf '%s' "$2" | docker exec -i "$C" curl -s -m 60 -H 'Authorization: Bearer labor-token-0123456789abcdefghijklmnop' -d @- "http://127.0.0.1:8091/v1/internet/$1"
  else x "curl -s -m 60 -H 'Authorization: Bearer labor-token-0123456789abcdefghijklmnop' http://127.0.0.1:8091/v1/internet/$1"; fi
}
is() { local v=${2//\": /\":}; if [[ $v == *"$3"* ]]; then ok=$((ok + 1)); echo "  ok   $1"; else bad=$((bad + 1)); echo "  FEHLT $1: erwartet „$3“, bekommen: ${v:0:400}"; fi; }
phase() { x "sed -n 's/^phase=//p' /var/lib/pdh-internet/state 2>/dev/null"; }
msg() { x "sed -n 's/^msg=//p' /var/lib/pdh-internet/state"; }
until_phase() { local i p; for i in $(seq "${2:-150}"); do p=$(phase); [[ $p == "$1" ]] && break; sleep 1; done; echo "$p"; }
ready() { for _ in $(seq 60); do x "curl -sf -m 3 http://127.0.0.1:8091/health >/dev/null && curl -sf -m 3 http://127.0.0.1:8090/health >/dev/null" && return; sleep 1; done; bad=$((bad + 1)); echo "  FEHLT Server wird nicht bereit"; }
etc() { x "cd /etc && find . \( -type f -o -type l \) ! -path './mtab' ! -name '.updated' | sort | xargs -d '\n' sha256sum 2>/dev/null | sha256sum; find . -type d | sort | sha256sum; find . -type l -printf '%p %l\n' | sort | sha256sum"; }
j() { python -c 'import json,sys; print(json.dumps(sys.stdin.buffer.read().decode()))'; }
fp() { openssl x509 -noout -fingerprint -sha256 | sed 's/.*=//; s/://g' | tr 'A-F' 'a-f' | tr -d '\r'; }
sid() { x "sed -n 's/^id=//p' /var/lib/pdh-internet/state 2>/dev/null"; }
change() { # Auftrag senden; angenommen = warten, bis sein Zustand auf der Platte steht
  local old out; old=$(sid); out=$(api apply "$1"); printf '%s' "$out"
  if [[ $out == *'"ok":'*true* ]]; then for _ in $(seq 60); do [[ $(sid) != "$old" ]] && break; sleep .5; done; fi
}
add() { change "{\"action\":\"add\",\"pem\":$(j <<<"$1"),\"fingerprints\":[\"$(fp <<<"$1")\"],\"docker\":${2:-false},\"by\":\"Labor \$HOME %n\"}"; }
probe() { api probe '{"keys":["github","go-proxy"]}'; }
short() { x "sed -i \"s/^deadline=.*/deadline=\$((\$(date +%s)+${1:-3}))/\" /var/lib/pdh-internet/state"; }
power_cut() { docker kill -s KILL "$C" >/dev/null; sleep "${1:-1}"; docker start "$C" >/dev/null; }
gone() { x "ls /etc/systemd/system/pdh-internet-wecker.* 2>/dev/null | wc -l"; }

CA=$(docker exec "$F" cat /ca/mitmproxy-ca-cert.pem | tr -d '\r')
KEY=/tmp/pdh-labor.key; command -v cygpath >/dev/null && KEY=$(cygpath -m "$KEY") # Schlüssel der Testzertifikate, nur hier
mk() { openssl req -x509 -newkey rsa:2048 -nodes -keyout "$KEY" -subj "/CN=$1" "${@:2}" 2>/dev/null; }
ready; START=$(etc)

echo "1. Vorher"
is "Ziel wird aufgebrochen, Aussteller unbekannt" "$(probe)" '"state":"broken"'
is "Aussteller genannt" "$(probe)" mitmproxy
is "Betriebssystem traut nicht" "$(x 'curl -sS -m 20 https://github.com/ 2>&1 >/dev/null')" "certificate"
is "nur feste Kennungen" "$(api probe '{"keys":["https://10.0.0.1/"]}')" "unbekanntes Ziel"

echo "2. Unbrauchbare Zertifikate"
is "kaputt" "$(add "$(printf -- '-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----')")" "kein lesbares"
is "kein CA" "$(add "$(mk Blatt -days 9 -addext basicConstraints=critical,CA:FALSE)")" "kein Stammzertifikat"
is "abgelaufen" "$(add "$(mk Alt -not_before 20200101000000Z -not_after 20210101000000Z 2>/dev/null || true)")" "abgelaufen"
is "falscher Fingerabdruck" "$(api apply "{\"action\":\"add\",\"pem\":$(j <<<"$CA"),\"fingerprints\":[\"00\"]}")" "Fingerabdruck"
is "nichts geändert" "$(etc)" "$START"

echo "3. Anwenden und bestätigen"
is "angenommen" "$(add "$CA")" '"ok":true'
is "wartet auf Bestätigung" "$(until_phase wait)" wait
ready
is "Name ohne systemd-Ersetzung" "$(x "grep ^by= /var/lib/pdh-internet/state")" "Labor HOME n"
is "Agent traut der Firewall" "$(probe)" '"state":"broken_ok"'
is "Betriebssystem traut" "$(x 'curl -sS -m 20 -o /dev/null -w "%{http_code}" https://github.com/ 2>&1')" "200"
is "Python traut mit dem Drop-in" "$(x 'export $(systemctl show -p Environment --value pdh | tr " " "\n" | grep REQUESTS); python3 -c "import requests; print(requests.get(\"https://pypi.org/simple/pip/\",timeout=20).status_code)" 2>&1 | tail -1')" 200
is "zweite Änderung gesperrt" "$(add "$(mk Zweite -days 9)")" "wartet"
is "falsche Kennung bestätigt nicht" "$(api confirm '{"id":"0123456789abcdef0123","by":"x"}')" "nicht mehr"
is "bestätigt" "$(api confirm "{\"id\":\"$(sid)\",\"by\":\"Labor\"}")" '"ok":true'
is "Phase" "$(phase)" confirmed
is "Wecker weg" "$(gone)" 0
is "Status nennt das Zertifikat" "$(api status)" '"name":"mitmproxy"'
WITH=$(etc)

echo "4. Entfernen macht es schlechter: sofort zurück"
change "{\"action\":\"remove\",\"fingerprints\":[\"$(fp <<<"$CA")\"],\"by\":\"Labor\"}" >/dev/null
is "zurückgenommen" "$(until_phase restored)" restored
is "Grund" "$(msg)" "weniger erreichbar als vorher: "
ready; is "Stand wie vorher" "$(etc)" "$WITH"

echo "5. Frist ohne Bestätigung"
Z=$(mk "Zweite CA" -days 20 -addext keyUsage=critical,keyCertSign)
add "$Z" >/dev/null; is "wartet" "$(until_phase wait)" wait; short 3
is "zurückgenommen" "$(until_phase restored 60)" restored
is "Grund" "$(msg)" "nicht rechtzeitig"
ready; is "Stand wie vorher" "$(etc)" "$WITH"

echo "6. Strom weg mitten im Anwenden"
# anhalten, sobald das neue Zertifikat im System liegt, dann Strom weg
x 'for i in $(seq 1200); do [[ $(ls /usr/local/share/ca-certificates | grep -c "pdh-internet.*crt$") == 2 ]] && break; sleep .05; done; systemctl kill -s STOP pdh-internet-anwenden' &
sleep 1; add "$Z" >/dev/null; wait; is "angehalten" "$(phase)" applying
# schlimmster Fall: Die halbfertige Zertifikatsliste enthält das neue Zertifikat schon
printf '%s\n' "$Z" | x 'cat >>/etc/ssl/certs/ca-certificates.crt.new; sync'
power_cut
is "nach dem Start zurückgenommen" "$(until_phase restored 90)" restored
is "Grund" "$(msg)" "unterbrochen"
ready; is "Stand wie vorher" "$(etc)" "$WITH"; is "Wecker weg" "$(gone)" 0

echo "7. Strom weg während der Frist, Frist läuft dabei ab"
add "$Z" >/dev/null; until_phase wait >/dev/null; short 5; power_cut 6
is "zurückgenommen" "$(until_phase restored 90)" restored
ready; is "Stand wie vorher" "$(etc)" "$WITH"

echo "8. Dienst startet mit dem neuen Zertifikat nicht mehr"
# stürzt in schneller Folge ab, bis systemd aufgibt; nach der Rücknahme muss er ohne Hilfe wieder laufen
x "mkdir -p /run/systemd/system/pdh.service.d && printf '[Service]\nRestartSec=100ms\nExecStartPre=/usr/bin/test ! -e /usr/local/share/ca-certificates/pdh-internet-$(fp <<<"$Z").crt\n' >/run/systemd/system/pdh.service.d/99-labor.conf"
add "$Z" >/dev/null; sleep 15; is "systemd hat aufgegeben" "$(x 'systemctl show -p ActiveState --value pdh')" failed
is "zurückgenommen" "$(until_phase restored 240)" restored
is "Grund" "$(msg)" "antwortet ein Dienst nicht"
ready; is "PDH läuft wieder" "$(x 'systemctl is-active pdh')" active; is "Stand wie vorher" "$(etc)" "$WITH"
x 'mv /run/systemd/system/pdh.service.d/99-labor.conf /run/labor-weg; systemctl daemon-reload'

echo "9. Fremdes bleibt"
E=$(mk "Eigene CA" -days 20); printf '%s\n' "$E" | x 'cat >/usr/local/share/ca-certificates/firma.crt; update-ca-certificates >/dev/null 2>&1'
printf '%s\n' "$Z" | x "cat >/usr/local/share/ca-certificates/pdh-internet-$(fp <<<"$Z").crt"
add "$Z" >/dev/null; is "fremde Datei mit unserem Namen: nicht überschrieben" "$(until_phase restored)" restored
x "mv /usr/local/share/ca-certificates/pdh-internet-$(fp <<<"$Z").crt /tmp/"; ready

echo "10. Verbund"
x 'mkdir -p /etc/pdh/ha && echo "{}" >/etc/pdh/ha/node.json'
is "Eintragen abgelehnt" "$(add "$Z")" "Verbund"
is "Prüfen geht" "$(probe)" '"state":"broken_ok"'
x 'mv /etc/pdh/ha/node.json /tmp/ && rmdir /etc/pdh/ha'

echo "11. Notausgang ohne PDH, Agent und Internet"
x 'systemctl stop pdh pdh-update-agent; ip route del default'
is "aus" "$(x 'pdh-internet aus 2>&1')" "entfernt"
is "Phase" "$(phase)" off
is "eigene Firmen-CA bleibt" "$(x 'awk "/BEGIN/{c=\"\"}{c=c \$0 \"\\n\"}/END CERT/{print c | \"openssl x509 -noout -subject\"; close(\"openssl x509 -noout -subject\")}" /etc/ssl/certs/ca-certificates.crt | grep -c "Eigene CA"')" 1
x 'mv /usr/local/share/ca-certificates/firma.crt /tmp/; update-ca-certificates --fresh >/dev/null 2>&1; systemctl restart lab-route; systemctl start pdh pdh-update-agent'
ready; is "/etc wie am Anfang" "$(etc)" "$START"

echo "12. Docker mit und ohne Häkchen"
pull() { x 'docker rmi -f alpine:3 >/dev/null 2>&1; docker pull -q alpine:3 2>&1 | tail -1'; }
confirm() { api confirm "{\"id\":\"$(sid)\",\"by\":\"Labor\"}" >/dev/null; }
x 'systemctl start docker'
is "Docker traut nicht" "$(pull)" "certificate"
P=$(x 'systemctl show -p MainPID --value docker')
add "$CA" false >/dev/null; until_phase wait >/dev/null; confirm
is "ohne Häkchen kein Neustart" "$(x 'systemctl show -p MainPID --value docker')" "$P"
is "Docker traut noch nicht" "$(pull)" "certificate"
is "Notausgang nennt Docker" "$(x 'pdh-internet aus')" "Docker vertraut ihnen noch"
ready; add "$CA" true >/dev/null; is "mit Häkchen" "$(until_phase wait)" wait
is "Docker lädt über die Firewall" "$(pull)" "docker.io/library/alpine:3"
is "zurück startet Docker wieder neu" "$(x 'pdh-internet zurueck; systemctl is-active docker')" "active"
is "Docker traut nicht mehr" "$(pull)" "certificate"
x 'systemctl stop docker docker.socket containerd' 2>/dev/null

echo "$S: $ok ok, $bad Fehler"; [[ $bad == 0 ]]
