#!/bin/bash
# Proben des Rückwegs von „Internetzugang“ gegen einen echten systemd-Server hinter einer aufbrechenden Firewall.
# Aufruf auf dem Entwicklungsrechner (Git Bash), Labor läuft schon: bash labor.sh ubuntu|debian
set -u
export MSYS_NO_PATHCONV=1
S=${1:?ubuntu oder debian}; N=${LABOR_NAME:-pdh-lab-proxy}; C=$N-$S-1; F=$N-firewall-1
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
hint() { x "sed -n 's/^msg=//p' /var/lib/pdh-internet/hinweis 2>/dev/null"; } # abgelehnter Auftrag
warn() { x "grep -h '^\(nc_\)\?warn=' /var/lib/pdh-internet/state"; }
pid() { x "systemctl show -p MainPID --value $1"; }
nobody_waits() { local i; for i in $(seq "${1:-60}"); do [[ $(gone) == 0 ]] && break; sleep 1; done; gone; }
change() { # Auftrag senden; angenommen = warten, bis sein Zustand auf der Platte steht
  local old out; old=$(sid); out=$(api apply "$1"); printf '%s' "$out"
  if [[ $out == *'"ok":'*true* ]]; then for _ in $(seq 60); do [[ $(sid) != "$old" || -n $(hint) ]] && break; sleep .5; done; fi
}
add() { change "{\"action\":\"add\",\"pem\":$(j <<<"$1"),\"fingerprints\":[\"$(fp <<<"$1")\"],\"docker\":${2:-false},\"by\":\"Labor \$HOME %n\"}"; }
up() { x "curl -s -m 20 -H 'Authorization: Bearer labor-token-0123456789abcdefghijklmnop' -d '{\"dir\":\"/var/www/nextcloud\",\"what\":\"apps\"}' http://127.0.0.1:8091/v1/nextcloud/update"; }
probe() { api probe '{"keys":["github","go-proxy"]}'; }
short() { x "sed -i \"s/^deadline=.*/deadline=\$((\$(date +%s)+${1:-3}))/\" /var/lib/pdh-internet/state"; }
power_cut() { docker kill -s KILL "$C" >/dev/null; sleep "${1:-1}"; docker start "$C" >/dev/null; }
gone() { x "ls /etc/systemd/system/pdh-internet-wecker.* 2>/dev/null | wc -l"; }

CA=$(docker exec "$F" cat /ca/mitmproxy-ca-cert.pem | tr -d '\r')
KEY=/tmp/pdh-labor.key; command -v cygpath >/dev/null && KEY=$(cygpath -m "$KEY") # Schlüssel der Testzertifikate, nur hier
mk() { openssl req -x509 -newkey rsa:2048 -nodes -keyout "$KEY" -subj "/CN=$1" "${@:2}" 2>/dev/null; }
# Ohne Benutzer bleibt das PDH im Einrichtungsassistenten und meldet sich nie gesund: ein gesperrtes Konto genügt
sql() { docker exec "$N-db-1" psql -U postgres pdh -tAc "$1" 2>/dev/null | tr -d '\r'; }
for _ in $(seq 60); do [[ -n $(sql 'SELECT 1 FROM users WHERE NOT is_bot AND NOT is_system_user LIMIT 1') ]] && break
  [[ -z $(sql "INSERT INTO users(username,password_hash,first_name,last_name,role,active) VALUES('labor','!','Labor','Labor','admin',false) RETURNING 1") ]] || break
  sleep 1; done
x 'curl -sf -m 3 http://127.0.0.1:8090/health >/dev/null || systemctl restart pdh'
ready; START=$(etc)
[[ -z ${LABOR_NUR_FUNKTIONEN:-} ]] || return 0 # labor-proxy.sh nimmt nur die Helfer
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
is "Bestand des Systems bleibt reines ASCII" "[$(x "LC_ALL=C grep -c '[^ -~]' /etc/ssl/certs/ca-certificates.crt")]" "[0]"
is "Agent traut der Firewall" "$(probe)" '"state":"broken_ok"'
is "Betriebssystem traut" "$(x 'curl -sS -m 20 -o /dev/null -w "%{http_code}" https://github.com/ 2>&1')" "200"
is "Python traut mit dem Drop-in" "$(x 'export $(systemctl show -p Environment --value pdh | tr " " "\n" | grep REQUESTS); python3 -c "import requests; print(requests.get(\"https://pypi.org/simple/pip/\",timeout=20).status_code)" 2>&1 | tail -1')" 200
is "zweite Änderung gesperrt" "$(add "$(mk Zweite -days 9)")" "wartet"
is "falsche Kennung bestätigt nicht" "$(api confirm '{"id":"0123456789abcdef0123","by":"x"}')" "nicht mehr"
is "falsche Kennung nimmt nichts zurück" "$(api revert '{"id":"0123456789abcdef0123","by":"x"}')" "nicht mehr"
is "Nextcloud-Update startet jetzt nicht" "$(up)" "Internetzugang ist noch nicht abgeschlossen"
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

echo "10. Verbund, dessen Ausfallschutz nicht antwortet (beide Server: labor-verbund.sh)"
x 'mkdir -p /etc/pdh/ha && echo "{}" >/etc/pdh/ha/node.json'
is "Eintragen abgelehnt" "$(add "$Z")" "Ausfallschutz antwortet nicht"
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
is "Notausgang nennt Docker" "$(x 'pdh-internet aus')" "Docker übernimmt das erst"
ready; add "$CA" true >/dev/null; is "mit Häkchen" "$(until_phase wait)" wait
is "Docker lädt über die Firewall" "$(pull)" "docker.io/library/alpine:3"
is "zurück startet Docker wieder neu" "$(x 'pdh-internet zurueck; systemctl is-active docker')" "active"
is "Docker traut nicht mehr" "$(pull)" "certificate"
ready; add "$CA" true >/dev/null; until_phase wait >/dev/null; confirm; ready; P=$(pid docker)
is "zurueck nach dem Bestätigen: nur Hinweis" "$(x 'pdh-internet zurueck')" "Docker übernimmt das erst"
is "Docker nicht neu gestartet" "$(pid docker)" "$P"
ready; add "$CA" true >/dev/null; until_phase wait >/dev/null; confirm; ready; P=$(pid docker)
is "aus: nur Hinweis" "$(x 'pdh-internet aus')" "Docker übernimmt das erst"
is "Docker nicht neu gestartet" "$(pid docker)" "$P"
ready; add "$CA" false >/dev/null; until_phase wait >/dev/null; confirm; ready
add "$Z" false >/dev/null; until_phase wait >/dev/null; confirm; ready
change "{\"action\":\"remove\",\"fingerprints\":[\"$(fp <<<"$Z")\"],\"by\":\"Labor\"}" >/dev/null; until_phase wait >/dev/null
is "Entfernen ohne Häkchen nennt Docker" "$(warn)" "Docker übernimmt das erst"
confirm; ready
x 'systemctl stop docker docker.socket containerd' 2>/dev/null

echo "13. Rücknahme wartet auf einen laufenden Auftrag des Agenten"
add "$Z" >/dev/null; until_phase wait >/dev/null; ready; P=$(pid pdh-update-agent)
x 'bash -c "echo \$\$ >/sys/fs/cgroup$(systemctl show -p ControlGroup --value pdh-update-agent)/cgroup.procs; exec sleep 80"' &
sleep 2; short 1; sleep 40
is "Agent läuft weiter" "$(pid pdh-update-agent)" "$P"
is "Meldung" "$(msg)" "wartet mit dem Neustart"
is "Zertifikat ist schon weg" "$(x "ls /usr/local/share/ca-certificates | grep -c $(fp <<<"$Z")")" 0
is "kein anderer Auftrag startet" "$(up)" "Internetzugang ist noch nicht abgeschlossen"
wait; is "danach fertig" "$(until_phase restored 90)" restored; ready
is "Agent danach neu" "$([[ $(pid pdh-update-agent) != "$P" ]] && echo ja)" ja
# Der Auftrag dauert länger, als die Rücknahme wartet (720 auf 4 Durchläufe gekürzt)
job() { x 'bash -c "echo \$\$ >/sys/fs/cgroup$(systemctl show -p ControlGroup --value pdh-update-agent)/cgroup.procs; exec sleep '"$1"'; "'; }
wait_less() { x "sed -i 's/i < 720/i < 4/' /usr/local/sbin/pdh-internet"; }
add "$Z" >/dev/null; until_phase wait >/dev/null; confirm; ready; wait_less; P=$(pid pdh-update-agent)
job 75 & sleep 2; is "von Hand: kein Erfolg gemeldet" "$(x 'pdh-internet zurueck 2>&1; echo "Ergebnis $?"' | tr '\n' ' ')" "Der Neustart steht noch aus, ein Auftrag läuft. Der Server versucht es weiter. Ergebnis 1"
is "Auftrag nicht abgebrochen" "$(pid pdh-update-agent) $(phase)" "$P restore_failed"
is "Zertifikat ist schon weg" "$(x "ls /usr/local/share/ca-certificates | grep -c $(fp <<<"$Z")")" 0
wait; is "Wecker holt den Neustart nach" "$(until_phase restored 90)" restored; ready
is "Agent danach neu" "$([[ $(pid pdh-update-agent) != "$P" ]] && echo ja)" ja

echo "14. Nextcloud antwortet bei der Rücknahme nicht (nachgestelltes occ)"
x 'mkdir -p /var/www/nextcloud/certs; cat >/usr/local/bin/php; chmod 755 /usr/local/bin/php; echo >/var/www/nextcloud/occ; chown -R www-data /var/www/nextcloud' <<'PHP'
#!/bin/bash
cd /var/www/nextcloud || exit 1
[[ -e aus ]] && { echo "Cannot write into config directory!"; exit; } # wie das echte occ: Fehlertext, aber Ergebnis 0
case $* in
  *certificates:import* | *certificates:remove*) [[ ! -e stumm ]] || { echo "Fehler"; exit; } ;;& # auch hier Ergebnis 0
  *certificates:import*) cp "${!#}" certs/ ;;
  *certificates:remove*) mv "certs/${!#}" "$(mktemp -d)/" ;;
  *) echo +-----; ls certs ;;
esac
PHP
nc() { x "ls /var/www/nextcloud/certs | grep -c $(fp <<<"$Z")"; }
add "$Z" >/dev/null; until_phase wait >/dev/null; is "eingetragen" "$(nc)" 1
x 'touch /var/www/nextcloud/aus'; short 1; is "zurückgenommen" "$(until_phase restored)" restored; ready; P=$(pid pdh)
is "Hinweis" "$(warn)" "Nextcloud vertraut dem Zertifikat noch"; is "Seite nennt es" "$(api status)" "noch etwa einen Tag"
is "Wecker bleibt" "$(gone)" 2
x 'mv /var/www/nextcloud/aus /tmp/'; is "Wecker fertig" "$(nobody_waits 120)" 0
is "nachgeholt" "$(nc)" 0; is "Hinweis weg" "[$(warn | tr -d '\n')]" "[nc_warn=warn=]"; is "ohne neuen Neustart" "$(pid pdh)" "$P"
add "$Z" >/dev/null; until_phase wait >/dev/null; confirm; ready; x 'touch /var/www/nextcloud/stumm'
is "Entfernen wirkt nicht: kein Erfolg" "$(x 'pdh-internet zurueck')$(nc)" "Nextcloud vertraut dem Zertifikat noch"; ready
x 'mv /var/www/nextcloud/stumm /tmp/'; is "nachgeholt" "$(nobody_waits 120)$(nc)" 00
x 'touch /var/www/nextcloud/stumm'; add "$Z" >/dev/null; until_phase wait >/dev/null; is "Eintragen wirkt nicht: Hinweis" "$(warn)" "nicht angenommen"
x 'mv /var/www/nextcloud/stumm /tmp/; pdh-internet zurueck >/dev/null'; ready
x 'chown www-data /var/www'; add "$Z" >/dev/null; until_phase wait >/dev/null; is "Ordner darüber gehört nicht root" "$(warn)$(nc)" "gehört nicht root"; x 'pdh-internet zurueck >/dev/null; chown root /var/www'; ready
x 'chown root /var/www/nextcloud/occ'; add "$Z" >/dev/null; until_phase wait >/dev/null; is "occ gehört root" "$(warn)$(nc)" "gehört root"; x 'pdh-internet zurueck >/dev/null'; ready
x 'chown www-data /var/www/nextcloud/occ; mv /var/www/nextcloud /var/www/nc; ln -s nc /var/www/nextcloud'
add "$Z" >/dev/null; until_phase wait >/dev/null; is "Verknüpfung" "$(warn)" "ist eine Verknüpfung"; x 'pdh-internet zurueck >/dev/null'; ready
x 'mv /var/www/nextcloud /var/www/nc /usr/local/bin/php /tmp/'

echo "15. Zustand lässt sich nicht speichern"
add "$Z" >/dev/null; until_phase wait >/dev/null; ready; x 'mkdir /var/lib/pdh-internet/state.neu'; P=$(pid pdh); short 1; sleep 40
is "Phase bleibt" "$(phase)" wait; is "Wecker bleibt" "$(gone)" 2; ready; Q=$(pid pdh); is "einmal neu gestartet" "$([[ $Q != "$P" ]] && echo ja)" ja
sleep 40; is "aber nicht immer wieder" "$(pid pdh)" "$Q"
x 'rmdir /var/lib/pdh-internet/state.neu'; is "holt es nach" "$(until_phase restored 60)" restored; is "Wecker weg" "$(nobody_waits)" 0; ready
there() { x "ls /usr/local/share/ca-certificates | grep -c $(fp <<<"$Z")"; }
end() { x "$1 2>&1; echo \"Ergebnis \$?\"" | tr '\n' ' '; }
add "$Z" >/dev/null; until_phase wait >/dev/null; confirm; ready; x 'mkdir /var/lib/pdh-internet/state.neu'
is "zurueck ändert ohne Zustand nichts" "$(end 'pdh-internet zurueck')$(there)" "Es wurde nichts geändert. Bitte Platz schaffen und noch einmal aufrufen. Ergebnis 1 1"
is "aus nennt den Befehl" "$(end 'pdh-internet aus')" "noch einmal aufrufen: sudo pdh-internet aus Ergebnis 1"; is "entfernt trotzdem" "$(there)" 0
x 'rmdir /var/lib/pdh-internet/state.neu'; ready; is "zweites aus" "$(end 'pdh-internet aus')$(phase)" "Ergebnis 0 off"; ready

echo "15b. Rücknahme scheitert dauerhaft"
uca() { x "mv /usr/sbin/update-ca-certificates /usr/sbin/uca; printf '#!/bin/sh\nexit 1\n' >/usr/sbin/update-ca-certificates; chmod 755 /usr/sbin/update-ca-certificates"; }
uca_ok() { x 'mv -f /usr/sbin/uca /usr/sbin/update-ca-certificates'; }
add "$Z" >/dev/null; until_phase wait >/dev/null; confirm; ready; uca
is "aus sagt es" "$(end 'pdh-internet aus')" "ließ sich noch nicht herstellen. Der Server versucht es weiter. Ergebnis 1"
is "andere Aufträge gesperrt" "$(up)" "Internetzugang ist noch nicht abgeschlossen"
is "eigener Satz" "$(add "$Z")" "Rücknahme am Internetzugang ist noch nicht fertig"
x 'systemctl stop pdh-internet-wecker.timer; sleep 3; sed -i "s/^undo_at=.*/undo_at=$(($(date +%s) - 90000))/" /var/lib/pdh-internet/state; systemctl start pdh-internet-wecker.timer'; sleep 25
is "nach einem Tag" "$(msg)" "Seit über 24 Stunden gelingt das nicht."; is "dann nicht mehr gesperrt" "$([[ $(up) != *Internetzugang* ]] && echo frei)" frei
uca_ok; is "holt es nach" "$(until_phase off 60)" off; is "Wecker weg" "$(nobody_waits)" 0; ready
add "$Z" >/dev/null; until_phase wait >/dev/null; confirm; ready; uca; x 'mkdir /etc/systemd/system/pdh-internet-wecker.timer'
is "ohne Wecker: Befehl" "$(end 'pdh-internet zurueck')" "noch einmal aufrufen: sudo pdh-internet zurueck Ergebnis 1"
uca_ok; x 'rmdir /etc/systemd/system/pdh-internet-wecker.timer'; is "zweites zurueck" "$(end 'pdh-internet zurueck')" "Der vorige Stand gilt wieder. Ergebnis 0"; ready
add "$Z" >/dev/null; until_phase wait >/dev/null; confirm; ready
x "mkdir -p /run/systemd/system/pdh.service.d && printf '[Service]\nExecStartPre=/bin/false\n' >/run/systemd/system/pdh.service.d/99-labor.conf"
is "Dienst startet nicht: Hinweis" "$(x 'pdh-internet zurueck 2>/dev/null')$(phase)" "Ein Dienst ist nicht neu gestartet."
is "trotzdem abgeschlossen" "$(phase)" restored
x 'mv /run/systemd/system/pdh.service.d/99-labor.conf /run/labor-weg; systemctl daemon-reload; systemctl reset-failed pdh; systemctl restart pdh'; ready

echo "16. Abgelehnte Aufträge ändern den Stand nicht"
add "$Z" >/dev/null; until_phase wait >/dev/null; confirm; ready
Y=$(mk "Dritte CA" -days 20)
x 'mv /usr/sbin/update-ca-certificates /usr/sbin/uca'; add "$Y" >/dev/null; x 'mv /usr/sbin/uca /usr/sbin/update-ca-certificates'
is "Meldung" "$(hint)" "fehlt das Paket"; is "Phase" "$(phase)" confirmed; is "Seite nennt es" "$(api status)" '"note":"Auf dem Server fehlt'
sleep 10 # der Agent gibt seine Sperre erst frei, wenn er das Ende des abgelehnten Auftrags gesehen hat
x 'flock /run/pdh-internet.lock sleep 70' & sleep 1; x 'mv /var/lib/pdh-internet/hinweis /tmp/'
api apply "{\"action\":\"add\",\"pem\":$(j <<<"$Y"),\"fingerprints\":[\"$(fp <<<"$Y")\"]}" >"$KEY.antwort"; wait; sleep 3
is "angenommen" "$(cat "$KEY.antwort")" '"ok":true'
is "Sperre belegt" "$(hint)" "läuft schon eine Änderung"
is "zurueck geht noch" "$(x 'pdh-internet zurueck')" "vorige Stand gilt wieder"; is "Phase" "$(phase)" restored; ready

echo "17. Fremde Zusatzdatei"
x 'pdh-internet aus >/dev/null'; ready
x 'mkdir -p /etc/systemd/system/pdh.service.d && printf "[Service]\nEnvironment=FIRMA=1\n" >/etc/systemd/system/pdh.service.d/45-pdh-internet.conf'
add "$Z" >/dev/null; until_phase wait >/dev/null
is "Hinweis" "$(warn)" "stammt nicht vom PDH"; is "unverändert" "$(x 'cat /etc/systemd/system/pdh.service.d/45-pdh-internet.conf')" "FIRMA=1"
x 'pdh-internet aus >/dev/null'; is "bleibt auch danach" "$(x 'cat /etc/systemd/system/pdh.service.d/45-pdh-internet.conf')" "FIRMA=1"
x 'mv /etc/systemd/system/pdh.service.d/45-pdh-internet.conf /tmp/; rmdir /etc/systemd/system/pdh.service.d 2>/dev/null; systemctl daemon-reload'

echo "$S: $ok ok, $bad Fehler"; [[ $bad == 0 ]]
