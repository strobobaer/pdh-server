#!/bin/bash
# Proben von „Internetzugang“, Karte „Proxy“: eintragen ohne und mit Anmeldung, alle Rückwege, Kennwort nirgends sichtbar.
# Der Server darf dabei nicht direkt ins Internet. Aufruf wie labor.sh: bash labor-proxy.sh ubuntu|debian
LABOR_NUR_FUNKTIONEN=1
source "$(dirname "$0")/labor.sh" "$@"
P=http://172.31.77.3:3128; Q=http://172.31.77.4:3128; PW='Labor#Kenn%wort"9'
APTKEY=$(api status | python -c 'import json,sys; a=json.load(sys.stdin)["apt"]; print(a[0]["key"])' | tr -d '\r')
KEYS="[\"github\",\"go-proxy\",\"$APTKEY\"]"
json() { python -c 'import json,sys; a=sys.argv[1:]; print(json.dumps(dict(zip(a[::2],a[1::2]))))' "$@"; }
check() { # check <url> <benutzer> <kennwort> <ausnahmen>
  local b; b=$(json url "$1" user "$2" password "$3" direct "$4"); api proxy/check "${b%\}*}, \"keys\": $KEYS}"; }
draft() { python -c 'import json,sys; print((json.load(sys.stdin).get("draft") or {}).get("id",""))' | tr -d '\r'; }
use() { change "{\"action\":\"proxy_set\",\"draft\":\"$1\",\"docker\":${2:-false},\"nextcloud\":\"${3:-}\",\"by\":\"Labor\"}"; }
set_proxy() { use "$(check "$1" "$2" "$3" "$4" | draft)" "${5:-false}" "${6:-}"; }
off() { change "{\"action\":\"proxy_off\",\"docker\":${1:-false},\"by\":\"Labor\"}"; }
confirm() { api confirm "{\"id\":\"$(sid)\",\"by\":\"Labor\"}" >/dev/null; }
direct_off() { x 'ip route del default 2>/dev/null; true'; }
cut_power() { power_cut "$@"; for _ in $(seq 30); do x true 2>/dev/null && break; sleep 1; done; x 'systemctl stop lab-route; ip route del default 2>/dev/null; true'; }
relay() { x 'systemctl is-active pdh-internet 2>/dev/null; true'; }
port() { x "sed -n 's/^port=//p' /etc/pdh/internet/proxy/conf"; }
web() { x "set -a; . /etc/pdh/internet/proxy/env; set +a; curl -sS -m 25 -o /dev/null -w '%{http_code}' https://github.com/ 2>&1"; }
pull() { x 'docker rmi -f alpine:3 >/dev/null 2>&1; docker pull -q alpine:3 2>&1 | tail -1'; }
leaks() { # wo das Kennwort (auch kodiert) außer in „login“ steht. Die Muster kommen aus einer Datei, sonst fände die Suche sich selbst
  x 'python3 -c "import sys,base64,urllib.parse as u; p=sys.stdin.read(); print(p); print(p[6:15]); print(base64.b64encode((\"labor:\"+p).encode()).decode()); print(u.quote(p,safe=\"\"))" >/tmp/muster
    f() { grep -qF -f /tmp/muster && echo "$1"; }
    journalctl --no-pager -o export | f Journal
    for p in /proc/[0-9]*; do n=$(cat $p/comm 2>/dev/null); tr "\0" " " <$p/cmdline 2>/dev/null | f "Aufruf $n"; tr "\0" " " <$p/environ 2>/dev/null | f "Umgebung $n"; done
    systemctl show pdh pdh-update-agent docker pdh-internet | f systemctl; docker info 2>/dev/null | f docker
    grep -rlF -f /tmp/muster /etc /run /var/lib /var/log /usr/local /var/www /opt/pdh 2>/dev/null | grep -v -e /var/lib/docker/ -e /var/lib/containerd/; true'; }
allowed='^(/etc/pdh/internet/proxy/login|/var/lib/pdh-internet/alt(\.[a-z]+)?/proxy/login|/run/credentials/pdh-internet.service/login)$'

direct_off; x 'rm -rf /tmp/git-probe'; START=$(etc)
echo "1. Ohne Proxy kein Internet"
is "gesperrt" "$(probe)" '"state":"down"'
is "kein Proxy im Status" "$([[ $(api status) == *'"proxy"'* ]] || echo keiner)" keiner

echo "2. Abgelehnte Angaben"
is "SOCKS" "$(check socks5://172.31.77.3:1080 '' '' '')" "SOCKS"
is "Kennwort in der Adresse" "$(check 'http://a:b@172.31.77.3:3128' '' '' '')" "eigenen Felder"
is "fremder Entwurf" "$(api apply '{"action":"proxy_set","draft":"0123456789abcdef"}')" "gelten nicht mehr"
is "nichts da zum Entfernen" "$(api apply '{"action":"proxy_off"}')" "kein Proxy eingetragen"
is "Proxy verlangt Anmeldung" "$(check $Q '' '' '')" '"state":"proxy_auth"'
is "falsches Kennwort" "$(check $Q labor falsch '')" '"state":"proxy_auth"'
is "toter Proxy" "$(check http://172.31.77.3:3999 '' '' '')" '"state":"proxy_down"'
is "nichts geändert" "$(etc)" "$START"

echo "3. Proxy ohne Anmeldung"
is "Prüfung geht darüber" "$(check $P '' '' '')" '"state":"ok"'
is "Prüfen ändert nichts" "$(etc)" "$START"
is "angenommen" "$(set_proxy $P '' '' .labor.example)" '"ok":true'
is "wartet" "$(until_phase wait)" wait; ready
is "Ziele erreichbar" "$(probe)" '"state":"ok"'
is "ohne Vermittler" "$(x 'ls /etc/systemd/system/pdh-internet.service 2>&1')" "No such file"
is "PDH hat den Proxy" "$(x 'tr "\0" "\n" </proc/$(systemctl show -p MainPID --value pdh)/environ')" "HTTPS_PROXY=$P"
is "apt liest die Datei" "$(x 'apt-config dump 2>&1')" "Acquire::https::Proxy \"$P\""
is "apt lädt" "$(x 'apt-get update 2>&1 | tail -3; echo Ergebnis ${PIPESTATUS[0]}')" "Ergebnis 0"
is "apt ging über den Proxy" "$(docker exec "$N-proxy-1" grep -c "GET http://.*/dists/" /tmp/access.log | sed "s/^[1-9].*/ja/")" ja
is "curl" "$(web)" 200
confirm; is "bestätigt" "$(phase)" confirmed; NOAUTH=$(etc)

echo "4. Wechsel auf den Proxy mit Anmeldung"
is "Prüfung mit Kennwort" "$(check $Q labor "$PW" '')" '"state":"ok"'
set_proxy $Q labor "$PW" .labor.example >/dev/null; is "wartet" "$(until_phase wait)" wait; ready
is "Vermittler läuft" "$(relay)" active
is "Programme kennen nur ihn" "$(x "grep -h PROXY /etc/pdh/internet/proxy/env")" "HTTPS_PROXY=http://127.0.0.1:$(port)"
is "Ziele erreichbar" "$(probe)" '"state":"ok"'; is "curl" "$(web)" 200
is "apt" "$(x 'apt-get update 2>&1 | tail -3; echo Ergebnis ${PIPESTATUS[0]}')" "Ergebnis 0"
is "git" "$(x 'set -a; . /etc/pdh/internet/proxy/env; git ls-remote https://github.com/git/git HEAD 2>&1')" HEAD
is "Python" "$(x 'set -a; . /etc/pdh/internet/proxy/env; python3 -c "import requests; print(requests.get(\"https://pypi.org/simple/pip/\",timeout=20).status_code)" 2>&1 | tail -1')" 200
is "nie ins Haus" "$(x "curl -s -m 10 -o /dev/null -w '%{http_code}' -x http://127.0.0.1:$(port) http://172.31.77.5:80/")" 403
is "nur Port 80 und 443" "$(x "curl -s -m 10 -o /dev/null -w '%{http_connect}' -x http://127.0.0.1:$(port) https://github.com:22/")" 403
is "lauscht nur am eigenen Rechner" "$(x "ss -Hltn 'sport = :$(port)' | awk '{print \$4}'")" "127.0.0.1:$(port)"
is "läuft nicht als root" "$(x '[[ $(stat -c %u /proc/$(systemctl show -p MainPID --value pdh-internet)) -ge 61184 ]] && echo eigen')" eigen
is "Status ohne Kennwort" "$(api status)" '"user":"labor"'
is "Kennwort nirgends sonst" "[$(printf %s "$PW" | leaks | grep -vE "$allowed" | sort -u | tr '\n' ' ')]" "[]"
is "die Suche findet es dort" "$(printf %s "$PW" | leaks)" /etc/pdh/internet/proxy/login
is "Ordner nur für root" "$(x 'stat -c "%a %U" /etc/pdh/internet /etc/pdh/internet/proxy /etc/pdh/internet/proxy/login | tr "\n" " "')" "700 root 700 root 600 root"
is "Auftrag aufgeräumt" "$(x 'ls /run/pdh-internet/neu /run/pdh-internet/auftrag 2>&1 | grep -c "No such"')" 2
x 'chmod 750 /usr/local/bin; systemctl restart pdh-internet'; is "startet auch aus einem gesperrten Ordner" "$(relay)$(web)" active200; x 'chmod 755 /usr/local/bin'
confirm; LOGIN=$(etc)

echo "5. Ändern ohne neues Kennwort, Frist, Zurücknehmen"
is "andere Adresse braucht es neu" "$(check $P labor '' '')" "Bitte das Kennwort eintragen"
is "gleiche Angaben" "$(check $Q labor '' .labor.example)" "schon eingetragen"
OLDPORT=$(port); set_proxy $Q labor '' '.zwei.example' >/dev/null; is "nur Ausnahmen" "$(until_phase wait)" wait; ready
is "gleicher Port" "$(port)" "$OLDPORT"; is "Kennwort gilt weiter" "$(web)" 200
short 3; is "Frist abgelaufen" "$(until_phase restored 90)" restored; ready
is "Stand wie vorher" "$(etc)" "$LOGIN"; is "läuft wieder" "$(web)" 200
off >/dev/null; is "Entfernen macht es schlechter: zurück" "$(until_phase restored)" restored; ready
is "Stand wie vorher" "$(etc)" "$LOGIN"; is "Vermittler läuft" "$(relay)" active
set_proxy $P '' '' '' >/dev/null; until_phase wait >/dev/null; ready; is "ohne Anmeldung: Vermittler aus" "$(relay)" inactive
api revert "{\"id\":\"$(sid)\"}" >/dev/null; is "Zurücknehmen" "$(until_phase restored)" restored; ready
is "Stand wie vorher" "$(etc)" "$LOGIN"; is "Vermittler wieder da" "$(relay)$(web)" active200

echo "6. Strom weg"
x 'for i in $(seq 1200); do grep -q 77.3 /etc/apt/apt.conf.d/96pdh-internet && break; sleep .05; done; systemctl kill -s STOP pdh-internet-anwenden' &
sleep 1; set_proxy $P '' '' '' >/dev/null; wait; is "angehalten" "$(phase)" applying; cut_power
is "zurückgenommen" "$(until_phase restored 90)" restored; ready; is "Stand wie vorher" "$(etc)" "$LOGIN"; is "läuft" "$(relay)$(web)" active200
set_proxy $P '' '' '' >/dev/null; until_phase wait >/dev/null; short 5; cut_power 6
is "während der Frist" "$(until_phase restored 90)" restored; ready; is "Stand wie vorher" "$(etc)" "$LOGIN"

echo "7. Proxy fällt aus und kommt wieder"
docker stop -t 1 "$N-proxy-login-1" >/dev/null; is "Prüfung nennt ihn" "$(probe)" '"state":"proxy_down"'
docker start "$N-proxy-login-1" >/dev/null; sleep 3; is "ohne Zutun wieder da" "$(web)" 200
x 'systemctl kill -s KILL pdh-internet'; sleep 5; is "Vermittler startet selbst neu" "$(relay)$(web)" active200
x 'systemctl stop pdh-internet'; is "Status meldet ihn" "$(api status)" '"relay_up":false'; x 'systemctl start pdh-internet'

echo "8. Von Hand Eingetragenes"
x 'pdh-internet aus >/dev/null'; ready; is "/etc wie am Anfang" "$(etc)" "$START"; is "Vermittler weg" "$(relay)" inactive
x "printf 'HTTPS_PROXY=\"http://hans:Geheim-7@172.31.77.3:3128\"\n' >/etc/pdh/proxy.env"
S1=$(api status); is "gefunden" "$S1" '"where":"/etc/pdh/proxy.env","addr":"172.31.77.3:3128"'; is "ohne Anmeldung gezeigt" "$([[ $S1 == *Geheim-7* ]] || echo ja)" ja
is "abgelehnt" "$(check $P '' '' '')" "von Hand eingetragen"; x 'mv /etc/pdh/proxy.env /tmp/'
D=$(check $P '' '' '' | draft); x "printf 'Acquire::http::Proxy \"http://alt.example:1\";\n' >/etc/apt/apt.conf.d/80alt"
is "auch zwischen Prüfen und Anwenden" "$(use "$D")" "von Hand eingetragen"; x 'mv /etc/apt/apt.conf.d/80alt /tmp/'
D=$(check $P '' '' '' | draft); x "echo '# fremd' >/etc/apt/apt.conf.d/96pdh-internet"; use "$D" >/dev/null
is "fremde Datei mit unserem Namen" "$(until_phase restored)$(x 'cat /etc/apt/apt.conf.d/96pdh-internet')" "restored# fremd"; x 'mv /etc/apt/apt.conf.d/96pdh-internet /tmp/'; ready
is "/etc wie am Anfang" "$(etc)" "$START"

echo "9. Docker mit und ohne Häkchen"
x 'systemctl start docker'; is "Docker kommt nicht hinaus" "$([[ $(pull) == docker.io/* ]] || echo nein)" nein; O=$(pid docker)
set_proxy $Q labor "$PW" '' false >/dev/null; until_phase wait >/dev/null; is "kein Neustart" "$(pid docker)" "$O"; is "Hinweis" "$(warn)" "keine neuen Abbilder"
confirm; ready; set_proxy $Q labor '' .drei.example true >/dev/null; is "mit Häkchen" "$(until_phase wait)" wait
is "Docker lädt über den Proxy" "$(pull)" "docker.io/library/alpine:3"
is "docker info ohne Kennwort" "$(x 'docker info 2>/dev/null | grep -i https.proxy')" "http://127.0.0.1:"
is "Kennwort nirgends sonst" "[$(printf %s "$PW" | leaks | grep -vE "$allowed" | sort -u | tr '\n' ' ')]" "[]"
confirm; ready; is "aus: Hinweis zu Docker" "$(x 'pdh-internet aus')" "Docker übernimmt das erst"
x 'systemctl stop docker docker.socket containerd; rmdir /etc/cni/net.d /etc/cni' 2>/dev/null; ready; is "/etc wie am Anfang" "$(etc)" "$START"

echo "10. Nextcloud (nachgestelltes occ)"
x 'mkdir -p /var/www/nextcloud; cat >/usr/local/bin/php; chmod 755 /usr/local/bin/php; echo >/var/www/nextcloud/occ; echo "{}" >/var/www/nextcloud/c.json; chown -R www-data /var/www/nextcloud' <<'PHP'
#!/usr/bin/python3
import json, sys
a = [x for x in sys.argv[2:] if x != "--no-interaction"]; f = "/var/www/nextcloud/c.json"; c = json.load(open(f))
if a[0] == "security:certificates": print("+-----")
elif a[0] == "config:system:get":
    v = c.get(a[1]); print("\n".join(v) if isinstance(v, list) else v) if v is not None else sys.exit(1)
elif a[0] == "config:system:delete": c.pop(a[1], None)
elif a[0] == "config:import": c.update(json.load(sys.stdin)["system"])
json.dump(c, open(f, "w"))
PHP
NC=/var/www/nextcloud; conf() { x "cat $NC/c.json"; }
set_proxy $Q labor "$PW" .labor.example false $NC >/dev/null; until_phase wait >/dev/null
is "Proxy eingetragen" "$(conf)" '"proxy":"127.0.0.1:'; is "Ausnahmen" "$(conf)" '".labor.example"'; is "ohne Kennwort" "$([[ $(conf) == *Kenn* ]] || echo ja)" ja
confirm; ready; x 'pdh-internet aus >/dev/null'; is "wieder weg" "$(conf)" "{}"; ready
x "echo '{\"proxy\":\"eigener:1\"}' >$NC/c.json"; set_proxy $P '' '' '' false $NC >/dev/null; until_phase wait >/dev/null
is "eigener Proxy bleibt" "$(warn)$(conf)" "schon einen eigenen Proxy"; x 'pdh-internet aus >/dev/null'; is "auch danach" "$(conf)" "eigener:1"; ready
x 'mv /var/www/nextcloud /tmp/nc; mv /usr/local/bin/php /tmp/'

echo "11. Zertifikat und Proxy zusammen: Der Proxy selbst sitzt hinter der aufbrechenden Firewall"
docker exec "$N-proxy-login-1" ip route replace default via 172.31.77.2
set_proxy $Q labor "$PW" '' >/dev/null; is "Proxy allein" "$(until_phase wait)" wait; confirm; ready
is "wird aufgebrochen" "$(probe)" '"state":"broken"'
add "$CA" >/dev/null; is "Zertifikat dazu" "$(until_phase wait)" wait; confirm; ready
is "beides wirkt" "$(probe)" '"state":"broken_ok"'; is "curl" "$(web)" 200; BOTH=$(etc)
Z=$(mk "Zweite CA" -days 20 -addext keyUsage=critical,keyCertSign); add "$Z" >/dev/null; until_phase wait >/dev/null; short 1
is "Zertifikat zurück, Proxy bleibt" "$(until_phase restored 90)$(relay)" restoredactive; ready; is "Stand wie vorher" "$(etc)" "$BOTH"
is "status am Server" "$(x 'pdh-internet status')" "mit Anmeldung"
x 'systemctl stop pdh pdh-update-agent'; is "aus ohne PDH und Agent" "$(x 'pdh-internet aus 2>&1')" "Alle Stammzertifikate und der Proxy"
x 'systemctl start pdh pdh-update-agent'; ready; is "/etc wie am Anfang" "$(etc)" "$START"
docker restart -t 1 "$N-proxy-login-1" >/dev/null
x 'systemctl start lab-route; systemctl restart lab-route'
echo "$S: $ok ok, $bad Fehler"; [[ $bad == 0 ]]
