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
port() { x "sed -n 's/^port=//p' /etc/pdh-internet/conf"; }
web() { x "set -a; . /etc/pdh-internet/env; set +a; curl -sS -m 25 -o /dev/null -w '%{http_code}' https://github.com/ 2>&1"; }
pull() { x 'docker rmi -f alpine:3 >/dev/null 2>&1; docker pull -q alpine:3 2>&1 | tail -1'; }
leaks() { # wo das Kennwort (auch kodiert) außer in „login“ steht. Die Muster kommen aus einer Datei, sonst fände die Suche sich selbst
  x 'python3 -c "import sys,base64,urllib.parse as u; p=sys.stdin.read(); print(p); print(p[6:15]); print(base64.b64encode((\"labor:\"+p).encode()).decode()); print(u.quote(p,safe=\"\"))" >/tmp/muster
    f() { grep -qF -f /tmp/muster && echo "$1"; }
    journalctl --no-pager -o export | f Journal
    for p in /proc/[0-9]*; do n=$(cat $p/comm 2>/dev/null); tr "\0" " " <$p/cmdline 2>/dev/null | f "Aufruf $n"; tr "\0" " " <$p/environ 2>/dev/null | f "Umgebung $n"; done
    systemctl show pdh pdh-update-agent docker pdh-internet | f systemctl; docker info 2>/dev/null | f docker
    grep -rlF -f /tmp/muster /etc /run /var/lib /var/log /usr/local /var/www /opt/pdh 2>/dev/null | grep -v -e /var/lib/docker/ -e /var/lib/containerd/; true'; }
allowed='^(/etc/pdh-internet/login|/var/lib/pdh-internet/alt(\.[a-z]+)?/proxy/login|/run/credentials/pdh-internet.service/login)$'

direct_off; x 'rm -rf /tmp/git-probe; rmdir /etc/cni/net.d /etc/cni 2>/dev/null; true'; START=$(etc)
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
is "Programme kennen nur ihn" "$(x "grep -h PROXY /etc/pdh-internet/env")" "HTTPS_PROXY=http://127.0.0.1:$(port)"
is "Ziele erreichbar" "$(probe)" '"state":"ok"'; is "curl" "$(web)" 200
is "apt" "$(x 'apt-get update 2>&1 | tail -3; echo Ergebnis ${PIPESTATUS[0]}')" "Ergebnis 0"
is "git" "$(x 'set -a; . /etc/pdh-internet/env; git ls-remote https://github.com/git/git HEAD 2>&1')" HEAD
is "Python" "$(x 'set -a; . /etc/pdh-internet/env; python3 -c "import requests; print(requests.get(\"https://pypi.org/simple/pip/\",timeout=20).status_code)" 2>&1 | tail -1')" 200
is "nie ins Haus" "$(x "curl -s -m 10 -o /dev/null -w '%{http_code}' -x http://127.0.0.1:$(port) http://172.31.77.5:80/")" 403
x 'grep -q labor-haus /etc/hosts || echo "172.31.77.5 nas.labor-haus.example" >>/etc/hosts'
via() { x "curl -s -m 15 -o /dev/null -w '%{http_code}%{http_connect}' ${2:-} -x http://127.0.0.1:$(port) $1"; }
for t in http://127.1/ http://0x7f.0.0.1/ http://172.31.19717/ http://nas.labor-haus.example/; do is "nicht ins Haus: $t" "$(via $t)" 403000; done
is "auch nicht mit CONNECT" "$(via https://nas.labor-haus.example/)" 000403
is "unnötige Methode" "$(via http://github.com/ '-X TRACE')" 405000
x 'cp /etc/resolv.conf /tmp/; echo "nameserver 172.31.77.5" >/etc/resolv.conf; systemctl restart pdh-internet'
is "ohne DNS fürs Internet geht es weiter" "$(web)" 200; is "aber nicht ins Haus" "$(via http://nas.labor-haus.example/)" 403000
x 'cat /tmp/resolv.conf >/etc/resolv.conf; sed /labor-haus/d /etc/hosts >/tmp/hosts; cat /tmp/hosts >/etc/hosts; systemctl restart pdh-internet'
is "nur Port 80 und 443" "$(x "curl -s -m 10 -o /dev/null -w '%{http_connect}' -x http://127.0.0.1:$(port) https://github.com:22/")" 403
is "lauscht nur am eigenen Rechner" "$(x "ss -Hltn 'sport = :$(port)' | awk '{print \$4}'")" "127.0.0.1:$(port)"
is "läuft nicht als root" "$(x '[[ $(stat -c %u /proc/$(systemctl show -p MainPID --value pdh-internet)) -ge 61184 ]] && echo eigen')" eigen
is "Status ohne Kennwort" "$(api status)" '"user":"labor"'
is "Kennwort nirgends sonst" "[$(printf %s "$PW" | leaks | grep -vE "$allowed" | sort -u | tr '\n' ' ')]" "[]"
is "die Suche findet es dort" "$(printf %s "$PW" | leaks)" /etc/pdh-internet/login
is "Ordner nur für root" "$(x 'stat -c "%a %U" /etc/pdh-internet /etc/pdh-internet/login | tr "\n" " "')" "700 root 600 root"
is "Auftrag aufgeräumt" "$(x 'ls /run/pdh-internet/neu /run/pdh-internet/auftrag 2>&1 | grep -c "No such"')" 2
x 'chmod 750 /usr/local/bin; systemctl restart pdh-internet'; is "startet auch aus einem gesperrten Ordner" "$(relay)$(web)" active200; x 'chmod 755 /usr/local/bin'
confirm; LOGIN=$(etc)
is "kein altes Kennwort aufgehoben" "$(printf %s "$PW" | leaks | grep -v credentials)" /etc/pdh-internet/login; set_proxy $Q labor '' .vier.example >/dev/null; until_phase wait >/dev/null; confirm; ready
is "auch nach einer weiteren Änderung" "[$(x 'ls -d /var/lib/pdh-internet/alt* 2>/dev/null')]" "[]"
is "zurueck sagt, warum nicht" "$(x 'pdh-internet zurueck 2>&1')" "Ein altes Kennwort oder Zertifikat hebt der Server nach dem Bestätigen nicht auf"
set_proxy $Q labor '' .labor.example >/dev/null; until_phase wait >/dev/null; confirm; ready; LOGIN=$(etc)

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
x 'ip neigh replace 172.31.77.4 lladdr 02:00:00:00:00:99 dev eth0 nud permanent' # Der Rechner schweigt, auch ohne „nicht erreichbar“
is "auch wenn der Rechner nur schweigt" "$(probe)" '"state":"proxy_down"'
is "Update nennt den Proxy" "$(x "curl -s -m 60 -H 'Authorization: Bearer labor-token-0123456789abcdefghijklmnop' -d '{}' http://127.0.0.1:8091/v1/update/job/start")" "Der Proxy 172.31.77.4:3128 antwortet nicht"
x 'ip neigh del 172.31.77.4 dev eth0'
docker start "$N-proxy-login-1" >/dev/null
x 'for _ in $(seq 40); do (: </dev/tcp/172.31.77.4/3128) 2>/dev/null && break; sleep .5; done'; is "ohne Zutun wieder da" "$(web)" 200
x 'systemctl kill -s KILL pdh-internet'; sleep 5; is "Vermittler startet selbst neu" "$(relay)$(web)" active200
x 'systemctl stop pdh-internet'; is "Status meldet ihn" "$(api status)" '"relay_up":false'; x 'systemctl start pdh-internet'

echo "8. Von Hand Eingetragenes"
x 'pdh-internet aus >/dev/null'; ready; is "/etc wie am Anfang" "$(etc)" "$START"; is "Vermittler weg" "$(relay)" inactive
is "Programm des Vermittlers weg" "$(x 'ls /usr/local/lib/pdh-internet 2>&1')" "No such file"
x 'mount --make-rprivate /' # wie in einem LXC-Container: systemd kann Diensten keine Zugangsdateien geben
set_proxy $Q labor "$PW" '' >/dev/null; is "Dienst startet nicht: zurück" "$(until_phase restored)" restored; ready
is "Grund genannt" "$(msg)" "LXC-Container"; is "/etc wie am Anfang" "$(etc)" "$START"; is "Kennwort weg" "[$(printf %s "$PW" | leaks | tr '\n' ' ')]" "[]"
x 'mount --make-rshared /'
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
confirm; ready
set_proxy $Q labor '' .fuenf.example false >/dev/null; until_phase wait >/dev/null; api revert "{\"id\":\"$(sid)\"}" >/dev/null; until_phase restored >/dev/null; ready
is "zurück ohne Docker-Neustart: kein Hinweis" "[$(warn | grep Docker)]" "[]"
set_proxy $Q labor '' .fuenf.example false >/dev/null; until_phase wait >/dev/null; x 'systemctl restart docker'; api revert "{\"id\":\"$(sid)\"}" >/dev/null; until_phase restored >/dev/null; ready
is "Docker startete dazwischen: Hinweis" "$(warn)" "Docker übernimmt das erst"
is "aus: Hinweis zu Docker" "$(x 'pdh-internet aus')" "Docker übernimmt das erst"
x 'systemctl stop docker docker.socket containerd; rmdir /etc/cni/net.d /etc/cni' 2>/dev/null; ready; is "/etc wie am Anfang" "$(etc)" "$START"

echo "10. Nextcloud (nachgestelltes occ)"
x 'mkdir -p /var/www/nextcloud; cat >/usr/local/bin/php; chmod 755 /usr/local/bin/php; echo >/var/www/nextcloud/occ; echo "{}" >/var/www/nextcloud/c.json; chown -R www-data /var/www/nextcloud' <<'PHP'
#!/usr/bin/python3
import json, os, sys
a = [x for x in sys.argv[2:] if x != "--no-interaction"]; f = "/var/www/nextcloud/c.json"; c = json.load(open(f))
if a[0] == "security:certificates": print("+-----")
elif a[0] == "config:system:get":
    if os.path.exists("/var/www/nextcloud/stumm"): print("Wartungsmodus"); sys.exit(1)
    v = c.get(a[1], a[2].split("=", 1)[1] if len(a) > 2 else None); print("\n".join(v) if isinstance(v, list) else v) if v is not None else sys.exit(1)
elif a[0] == "config:system:delete": c.pop(a[1], None)
elif a[0] == "config:import": c.update(json.load(sys.stdin)["system"])
json.dump(c, open(f, "w"))
PHP
NC=/var/www/nextcloud; conf() { x "cat $NC/c.json"; }
set_proxy $Q labor "$PW" .labor.example false $NC >/dev/null; until_phase wait >/dev/null
is "Proxy eingetragen" "$(conf)" '"proxy":"127.0.0.1:'; is "Ausnahmen" "$(conf)" '".labor.example"'; is "ohne Kennwort" "$([[ $(conf) == *Kenn* ]] || echo ja)" ja
confirm; ready; x 'pdh-internet aus >/dev/null'; is "wieder weg" "$(conf)" "{}"; ready
x "cat >$NC/c.json" <<<'{"proxyexclude":["10.9.9.9","selt\"sam\\x"]}'
set_proxy $Q labor "$PW" .labor.example false $NC >/dev/null; until_phase wait >/dev/null; confirm; ready
is "eigene Ausnahmen bleiben" "$(conf)" '["10.9.9.9", "selt\"sam\\x", "localhost"'; is "dazu die des PDH" "$(conf)" '".labor.example"'
x "python3 - <<'E'
import json; f='$NC/c.json'; c=json.load(open(f)); c['proxyexclude'].append('von-hand.example'); json.dump(c,open(f,'w'))
E"
set_proxy $Q labor '' .sechs.example false $NC >/dev/null; until_phase wait >/dev/null; is "später Dazugeschriebenes auch" "$(conf)" '"von-hand.example"'
is "Altes des PDH ist weg" "$([[ $(conf) == *.labor.example* ]] || echo ja)$(conf)" 'ja{'; confirm; ready
x 'pdh-internet aus >/dev/null'; is "nur Eigenes entfernt" "$(conf)" '{"proxyexclude":["10.9.9.9", "selt\"sam\\x", "von-hand.example"]}'; ready
x "echo '{\"proxy\":\"eigener:1\"}' >$NC/c.json"; set_proxy $P '' '' '' false $NC >/dev/null; until_phase wait >/dev/null
is "eigener Proxy bleibt" "$(warn)$(conf)" "schon einen eigenen Proxy"; x 'pdh-internet aus >/dev/null'; is "auch danach" "$(conf)" "eigener:1"; ready
VORHER='{"proxyexclude":["10.9.9.9"]}'; x "echo '$VORHER' >$NC/c.json; touch $NC/stumm"; set_proxy $Q labor "$PW" .labor.example false $NC >/dev/null; until_phase wait >/dev/null
is "Werte nicht lesbar: nichts geschrieben" "$(conf | tr -d ' \n')=" "$VORHER="; is "Hinweis" "$(warn)" "Nextcloud"; confirm; ready
x "rm $NC/stumm"; set_proxy $Q labor '' .sechs.example false $NC >/dev/null; until_phase wait >/dev/null; is "danach nachgeholt" "$(conf)" '"proxy":"127.0.0.1:'; confirm; ready
x 'pdh-internet aus >/dev/null'; is "Eigenes wieder weg" "$(conf | tr -d ' \n')=" "$VORHER="; ready
x 'mv /var/www/nextcloud /tmp/nc; mv /usr/local/bin/php /tmp/'

echo "11. Zertifikat und Proxy zusammen: Der Proxy selbst sitzt hinter der aufbrechenden Firewall"
docker exec "$N-proxy-login-1" ip route replace default via 172.31.77.2
set_proxy $Q labor "$PW" '' >/dev/null; is "Proxy allein" "$(until_phase wait)" wait; confirm; ready
is "wird aufgebrochen" "$(probe)" '"state":"broken"'
add "$CA" >/dev/null; is "Zertifikat dazu" "$(until_phase wait)" wait; confirm; ready
is "beides wirkt" "$(probe)" '"state":"broken_ok"'; is "curl" "$(web)" 200; BOTH=$(etc)
is "Zertifikat auch nach dem Bestätigen zurück" "$(x 'pdh-internet zurueck 2>&1')" "vorige Stand gilt wieder"; ready; is "Proxy bleibt, Kennwort liegt nur dort" "$(relay)$(printf %s "$PW" | leaks | grep -v credentials)" active/etc/pdh-internet/login
add "$CA" >/dev/null; until_phase wait >/dev/null; confirm; ready; is "Stand wie vorher" "$(etc)" "$BOTH"
Z=$(mk "Zweite CA" -days 20 -addext keyUsage=critical,keyCertSign); add "$Z" >/dev/null; until_phase wait >/dev/null; short 1
is "Zertifikat zurück, Proxy bleibt" "$(until_phase restored 90)$(relay)" restoredactive; ready; is "Stand wie vorher" "$(etc)" "$BOTH"
is "status am Server" "$(x 'pdh-internet status')" "mit Anmeldung"
x 'systemctl stop pdh pdh-update-agent'; is "aus ohne PDH und Agent" "$(x 'pdh-internet aus 2>&1')" "Alle Stammzertifikate und der Proxy"
x 'systemctl start pdh pdh-update-agent'; ready; is "/etc wie am Anfang" "$(etc)" "$START"
docker restart -t 1 "$N-proxy-login-1" >/dev/null

echo "12. PDH geht auf die Fassung davor zurück und kommt wieder"
prog() { x "install -m 755 $1/pdh $1/pdh-update-agent /usr/local/bin/ && systemctl restart pdh-update-agent pdh"; ready; }
same() { x "cmp -s $1 $2 && echo gleich"; }
V=/usr/local/lib/pdh-internet
set_proxy $Q labor "$PW" '' >/dev/null; until_phase wait >/dev/null; confirm; ready
if x 'test -x /labor/alt/pdh-update-agent'; then
  prog /labor/alt; is "alter Agent läuft" "$(api status)" '"certs":[]'
  x 'systemctl restart pdh-internet'; is "Vermittler startet weiter" "$(relay)$(web)" active200
  is "alter Agent kommt hinaus" "$(probe)" '"state":"ok"'
  add "$Z" >/dev/null; is "Zertifikat mit der alten Fassung" "$(until_phase wait)" wait; confirm; ready
  change "{\"action\":\"remove\",\"fingerprints\":[\"$(fp <<<"$Z")\"],\"by\":\"Labor\"}" >/dev/null; is "und wieder weg" "$(until_phase wait)" wait; confirm; ready
  is "Proxy bleibt" "$(relay)$(web)" active200
  x 'systemctl restart pdh-internet'; is "auch nach einem Neustart" "$(relay)$(web)" active200
  x 'grep -q keep_script /usr/local/sbin/pdh-internet' || is "altes Skript liegt da" "[$(same /usr/local/sbin/pdh-internet $V/pdh-internet)]" "[]"
  x "cp $V/vermittler /tmp/v && printf x >>/tmp/v && install -m 755 /tmp/v $V/vermittler"; prog /labor
  for _ in $(seq 60); do [[ $(same /usr/local/bin/pdh-update-agent $V/vermittler) == gleich ]] && break; sleep 1; done
  is "neues Programm für den Vermittler" "$(same /usr/local/bin/pdh-update-agent $V/vermittler)$(relay)$(web)" gleichactive200
  is "neues Skript" "$(same /usr/local/sbin/pdh-internet $V/pdh-internet)" gleich
  is "Rest der alten Fassung nimmt den Proxy nicht mit" "$(x 'pdh-internet zurueck 2>&1')$(until_phase restored)$(relay)" restoredactive; ready
fi
is "unbrauchbares Programm: das bisherige bleibt" "$(x 'pdh-internet abgleich /bin/false 2>&1')$(relay)$(web)" "der bisherige läuft weiter.active200"
x "cp -p $V/vermittler $V/vermittler.alt; install -m 755 /bin/false $V/vermittler; systemctl restart pdh-internet; pdh-internet abgleich /usr/local/bin/pdh-update-agent" 2>/dev/null
is "unterbrochener Wechsel wird nachgeholt" "$(same /usr/local/bin/pdh-update-agent $V/vermittler)$(relay)$(web)$(x "ls $V | grep -c 'vermittler[.]'")" gleichactive2000
x "bash $V/pdh-internet aus >/dev/null"; ready; is "Notausgang neben dem Programm" "$(etc)" "$START"; is "nichts bleibt liegen" "$(x "ls $V 2>&1")" "No such file"
x 'systemctl start lab-route; systemctl restart lab-route'
echo "$S: $ok ok, $bad Fehler"; [[ $bad == 0 ]]
