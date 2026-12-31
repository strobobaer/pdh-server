#!/bin/bash
# Proben von „Internetzugang“, Karte „Proxy“, eigenes Zertifikat: Der Proxy verlangt TLS und ein Zertifikat des Servers.
# Der Schlüssel darf nirgends auftauchen. Aufruf wie labor.sh: bash labor-ausweis.sh ubuntu|debian
LABOR_NUR_FUNKTIONEN=1
source "$(dirname "$0")/labor.sh" "$@"
Z=$N-proxy-cert-1; R=https://172.31.77.6:3128; RL=https://172.31.77.6:3129; RF=https://172.31.77.6:3130; PW='Labor#Kenn%wort"9'
KEYS='["github","go-proxy"]'
neu() { docker exec "$Z" bash /ausweis.sh neu "$@" | tr -d '\r'; } # neu <name> [ca] [tage] [zweck]
# Zertifikat und Schlüssel gehen über stdin, nie als Argument
body() { ID=$5 python -c 'import json,os,sys; a=sys.argv[1:]; d=dict(url=a[0],user=a[1],password=a[2],direct=a[3],keys=json.loads(a[4])); i=os.environ["ID"]; d.update({"no_ident":True} if i=="weg" else {"ident":i} if i else {}); print(json.dumps(d))' "$1" "$2" "$3" "$4" "$KEYS"; }
check() { api proxy/check "$(body "$1" "$2" "$3" "$4" "${5:-}")"; } # check <url> <benutzer> <kennwort> <ausnahmen> [pem|weg]
draft() { python -c 'import json,sys; print((json.load(sys.stdin).get("draft") or {}).get("id",""))' | tr -d '\r'; }
use() { change "{\"action\":\"proxy_set\",\"draft\":\"$1\",\"docker\":false,\"nextcloud\":\"\",\"by\":\"Labor\"}"; }
set_proxy() { use "$(check "$@" | draft)"; }
confirm() { api confirm "{\"id\":\"$(sid)\",\"by\":\"Labor\"}" >/dev/null; }
cut_power() { power_cut "$@"; for _ in $(seq 30); do x true 2>/dev/null && break; sleep 1; done; x 'systemctl stop lab-route; ip route del default 2>/dev/null; true'; }
relay() { x 'systemctl is-active pdh-internet 2>/dev/null; true'; }
web() { x "set -a; . /etc/pdh-internet/env; set +a; curl -sS -m 25 -o /dev/null -w '%{http_code}' https://github.com/ 2>&1"; }
seen() { docker exec "$Z" tail -n "${1:-1}" /tmp/access.log; } # was der Proxy zuletzt gesehen hat
prog() { x "install -m 755 $1/pdh $1/pdh-update-agent /usr/local/bin/ && systemctl restart pdh-update-agent pdh"; ready; }
pfp() { fp <<<"$1"; }
leaks() { # leaks <pem>: wo der Schlüssel steht. Muster: Zeilen aus seiner Mitte, dazu ohne Umbruch und als Rohdaten kodiert
  printf '%s\n' "$1" | sed -n '/BEGIN PRIVATE KEY/,/END PRIVATE KEY/p' | sed -n '6,20p' | x 'cat >/tmp/muster
    f() { grep -qaF -f /tmp/muster && echo "$1"; }
    journalctl --no-pager -o export | f Journal
    for p in /proc/[0-9]*; do n=$(cat $p/comm 2>/dev/null); tr "\0" "\n" <$p/cmdline 2>/dev/null | f "Aufruf $n"; tr "\0" "\n" <$p/environ 2>/dev/null | f "Umgebung $n"; done
    systemctl show pdh pdh-update-agent pdh-internet | f systemctl
    grep -rlaF -f /tmp/muster /etc /run /var/lib /var/log /var/tmp /usr/local /opt/pdh 2>/dev/null; true'; }
allowed='^(/etc/pdh-internet/conf|/var/lib/pdh-internet/alt(\.[a-z]+)?/proxy/conf|/run/credentials/pdh-internet.service/conf)$'
only() { leaks "$1" | grep -vE "$allowed" | sort -u | tr '\n' ' '; }
db() { docker exec "$N-db-1" pg_dump -U postgres pdh; }

x 'systemctl stop lab-route; ip route del default 2>/dev/null; true'; START=$(etc)
for _ in $(seq 60); do docker exec "$Z" test -s /pki/proxy.pem && break; sleep 1; done
CA6=$(docker exec "$Z" cat /pki/proxy-ca.pem | tr -d '\r')
EINS=$(neu pdh-eins); ZWEI=$(neu pdh-zwei); ANDERE=$(mk "Andere CA" -days 20 -addext keyUsage=critical,keyCertSign); FREMD=$(neu pdh-fremd fremd)

echo "1. Der Server kennt das Zertifikat des Proxys nicht"
is "genannt" "$(check $R '' '' '' "$EINS")" '"state":"proxy_trust"'
is "nichts geändert" "$(etc)" "$START"
is "Stammzertifikat eingetragen" "$(add "$CA6")" '"ok":true'; is "wartet" "$(until_phase wait)" wait; confirm; ready; VOR=$(etc)

echo "2. Prüfen: fehlt, fremd, nicht gefragt, unbrauchbar"
is "ohne Zertifikat" "$(check $R '' '' '')" '"state":"proxy_need"'
is "fremdes Zertifikat" "$(check $R '' '' '' "$FREMD")" '"state":"proxy_cert"'
is "richtiges Zertifikat" "$(check $R '' '' '' "$EINS")" '"state":"ok"'
is "Proxy sieht es" "$(seen)" "CN=pdh-eins"
is "nicht gefragt" "$(check $RF '' '' '' "$EINS")" '"unasked":true'
is "nur mit https://" "$(check http://172.31.77.3:3128 '' '' '' "$EINS")" "nur mit einem Proxy, dessen Adresse mit https:// beginnt"
is "Zertifikat für einen Webserver" "$(check $R '' '' '' "$(neu pdh-web kunden 20 serverAuth)")" "nicht für eine Anmeldung zugelassen"
is "ohne Schlüssel" "$(check $R '' '' '' "$(sed '/BEGIN PRIVATE/,$d' <<<"$EINS")")" "Der Schlüssel fehlt"
is "falscher Schlüssel" "$(check $R '' '' '' "$(sed '/BEGIN PRIVATE/,$d' <<<"$EINS"; sed -n '/BEGIN PRIVATE/,$p' <<<"$ZWEI")")" "gehören nicht zusammen"
is "Prüfen ändert nichts" "$(etc)" "$VOR"; is "und lässt keinen Schlüssel liegen" "[$(leaks "$EINS" | tr '\n' ' ')$(leaks "$FREMD" | tr '\n' ' ')]" "[]"

echo "3. Anwenden"
is "angenommen" "$(set_proxy $R '' '' .labor.example "$EINS")" '"ok":true'; is "wartet" "$(until_phase wait)" wait; ready
is "Vermittler läuft" "$(relay)" active; is "Programme kennen nur ihn" "$(x 'grep -h HTTPS_PROXY /etc/pdh-internet/env')" "http://127.0.0.1:"
is "Ziele erreichbar" "$(api probe "{\"keys\":$KEYS}")" '"state":"ok"'; is "curl" "$(web)" 200; is "Proxy sieht es" "$(seen)" "CN=pdh-eins"
is "apt" "$(x 'apt-get update 2>&1 | tail -3; echo Ergebnis ${PIPESTATUS[0]}')" "Ergebnis 0"
S1=$(api status); is "Status nennt es" "$S1" "$(pfp "$EINS")"; is "ohne Schlüssel" "$([[ $S1 == *PRIVATE* ]] || echo ja)" ja
is "Datei nur für root" "$(x 'stat -c "%a %U" /etc/pdh-internet/conf')" "600 root"
is "Schlüssel nirgends sonst" "[$(only "$EINS")]" "[]"; is "die Suche findet ihn dort" "$(leaks "$EINS")" /etc/pdh-internet/conf
is "auch nicht in der Datenbank" "$(db | grep -cF "$(sed -n '/BEGIN PRIVATE/,$p' <<<"$EINS" | sed -n 8p)")=" "0="
is "Auftrag aufgeräumt" "$(x 'ls /run/pdh-internet/neu /run/pdh-internet/auftrag 2>&1 | grep -c "No such"')" 2
is "status am Server" "$(x 'pdh-internet status')" "mit eigenem Zertifikat"; is "ohne Schlüssel" "$(x 'pdh-internet status' | grep -c PRIVATE)=" "0="
confirm; ready; is "bestätigt" "$(phase)" confirmed; EINER=$(etc)
is "das Ziel hinter dem Vermittler bekommt es nie" "$(x "set -a; . /etc/pdh-internet/env; curl -sv -m 20 https://github.com/ 2>&1 | grep -c 'Request CERT'")=" "0="

echo "4. Wechseln, Zurücknehmen, Frist, Strom weg"
is "gleiche Angaben" "$(check $R '' '' .labor.example)" "schon eingetragen"
is "andere Adresse braucht die Datei neu" "$(check $RL labor "$PW" '')" "gilt nur für die bisherige Adresse"
set_proxy $R '' '' .labor.example "$ZWEI" >/dev/null; is "neues Zertifikat" "$(until_phase wait)" wait; ready; web >/dev/null
is "Proxy sieht das neue" "$(seen)" "CN=pdh-zwei"
api revert "{\"id\":\"$(sid)\"}" >/dev/null; is "Zurücknehmen" "$(until_phase restored)" restored; ready
is "Stand wie vorher" "$(etc)" "$EINER"; is "läuft" "$(relay)$(web)" active200; is "wieder das alte" "$(seen)" "CN=pdh-eins"
is "der neue Schlüssel ist weg" "[$(leaks "$ZWEI" | tr '\n' ' ')]" "[]"
set_proxy $R '' '' .zwei.example >/dev/null; is "nur Ausnahmen, Zertifikat bleibt" "$(until_phase wait)" wait; ready; is "läuft" "$(web)" 200
short 3; is "Frist abgelaufen" "$(until_phase restored 90)" restored; ready; is "Stand wie vorher" "$(etc)" "$EINER"
set_proxy $R '' '' .labor.example "$ZWEI" >/dev/null; until_phase wait >/dev/null; short 5; cut_power 6
is "Strom weg während der Frist" "$(until_phase restored 90)" restored; ready; is "Stand wie vorher" "$(etc)" "$EINER"; is "läuft" "$(relay)$(web)" active200
is "das eigene Zertifikat entfernen: zurück" "$(set_proxy $R '' '' .labor.example weg >/dev/null; until_phase restored)" restored; ready; is "Stand wie vorher" "$(etc)" "$EINER"
is "fremdes Zertifikat: zurück" "$(set_proxy $R '' '' .labor.example "$FREMD" >/dev/null; until_phase restored)" restored; ready; is "Stand wie vorher" "$(etc)" "$EINER"
set_proxy $R '' '' .labor.example "$ZWEI" >/dev/null; until_phase wait >/dev/null; confirm; ready; web >/dev/null; is "Wechsel bestätigt" "$(seen)" "CN=pdh-zwei"
is "der alte Schlüssel ist weg" "[$(leaks "$EINS" | tr '\n' ' ')]" "[]"
is "zurueck sagt, warum nicht" "$(x 'pdh-internet zurueck 2>&1')" "Ein altes Kennwort oder Zertifikat"

echo "5. Zertifikat und Anmeldung zusammen"
is "falsches Kennwort" "$(check $RL labor falsch '' "$ZWEI")" '"state":"proxy_auth"'
set_proxy $RL labor "$PW" '' "$ZWEI" >/dev/null; is "wartet" "$(until_phase wait)" wait; confirm; ready
is "curl" "$(web)" 200; is "Proxy sieht beides" "$(seen)" "[labor] [/CN=pdh-zwei]"
is "Status nennt beides" "$(x 'pdh-internet status')" "mit Anmeldung, mit eigenem Zertifikat"

echo "6. Proxy sperrt das Zertifikat, Vermittler ohne Datei"
docker exec "$Z" bash -c 'cp /pki/kunden-ca.pem /pki/gut; cp /pki/fremd-ca.pem /pki/kunden-ca.pem'; docker restart -t 1 "$Z" >/dev/null
for _ in $(seq 40); do R1=$(api probe "{\"keys\":$KEYS}"); [[ $R1 != *proxy_down* ]] && break; sleep 1; done
is "Prüfung nennt es" "$R1" '"state":"proxy_cert"'
is "Update nennt es" "$(x "curl -s -m 60 -H 'Authorization: Bearer labor-token-0123456789abcdefghijklmnop' -d '{}' http://127.0.0.1:8091/v1/update/job/start")" "nimmt das eigene Zertifikat offenbar nicht an"
docker exec "$Z" cp /pki/gut /pki/kunden-ca.pem; docker restart -t 1 "$Z" >/dev/null
for _ in $(seq 40); do [[ $(web) == 200 ]] && break; sleep 1; done; is "ohne Zutun wieder da" "$(web)" 200
x 'cp -p /etc/pdh-internet/conf /root/i; head -c 900 /root/i >/etc/pdh-internet/conf; systemctl restart pdh-internet 2>/dev/null; sleep 3'
is "beschädigte Datei: kein Weg ohne Ausweis" "$(web)" "000"; is "Protokoll nennt den Grund" "$(x 'journalctl -u pdh-internet --no-pager -n 20')" "eigene Zertifikat fehlt oder ist unbrauchbar"
is "Stammzertifikate gehen erst danach" "$(add "$ANDERE")" "Datei noch einmal wählen"
set_proxy $RL labor "$PW" '' "$ZWEI" >/dev/null; is "dieselbe Datei noch einmal gewählt" "$(until_phase wait)" wait; confirm; ready; is "läuft wieder" "$(relay)$(web)" active200; is "mit Zertifikat" "$(seen)" "CN=pdh-zwei"
x 'rm /root/i; mkdir -p /run/pdh-internet/neu/proxy /var/lib/pdh-internet/alt.neu/proxy; cp /etc/pdh-internet/conf /run/pdh-internet/neu/proxy; cp /etc/pdh-internet/conf /var/lib/pdh-internet/alt.neu/proxy; systemctl restart pdh-update-agent'; ready; sleep 2
is "Rest eines abgebrochenen Auftrags weg" "$(x 'ls -d /run/pdh-internet/neu /var/lib/pdh-internet/alt.neu 2>&1 | grep -c "No such"')" 2

echo "7. Zurück auf eine Fassung ohne eigenes Zertifikat"
if x 'test -x /labor/alt/pdh-update-agent'; then
  prog /labor/alt; is "alter Agent läuft" "$([[ $(api status) == *own* ]] || echo ja)" ja
  who() { web; seen; }
  x 'systemctl restart pdh-internet'; is "Vermittler startet weiter" "$(relay)" active; is "weist sich aus" "$(who)" "CN=pdh-zwei"
  add "$ANDERE" >/dev/null; is "Stammzertifikat mit der alten Fassung" "$(until_phase wait)" wait; confirm; ready; is "Ausweis bleibt" "$(who)" "CN=pdh-zwei"
  change "{\"action\":\"remove\",\"fingerprints\":[\"$(fp <<<"$ANDERE")\"],\"by\":\"Labor\"}" >/dev/null; is "wieder entfernen" "$(until_phase wait)" wait; ready
  api revert "{\"id\":\"$(sid)\"}" >/dev/null; is "Zurücknehmen gelingt" "$(until_phase restored)" restored; ready; is "Ausweis bleibt" "$(who)" "CN=pdh-zwei"
  x 'systemctl restart pdh-internet'; is "auch nach einem Neustart" "$(relay)$(who)" "CN=pdh-zwei"
  set_proxy $RL labor "$PW" .drei.example >/dev/null; is "Proxy mit der alten Fassung geändert: ohne Zertifikat geht es nicht, zurück" "$(until_phase restored)" restored; ready; is "Ausweis bleibt" "$(relay)$(who)" "CN=pdh-zwei"
  is "Schlüssel nirgends sonst" "[$(only "$ZWEI")]" "[]"
  prog /labor; sleep 3; is "wieder die neue Fassung" "$(api status)" "$(pfp "$ZWEI")"; is "Ausweis bleibt" "$(relay)$(who)" "CN=pdh-zwei"
  change "{\"action\":\"remove\",\"fingerprints\":[\"$(fp <<<"$ANDERE")\"],\"by\":\"Labor\"}" >/dev/null; is "neue Fassung ändert wieder" "$(until_phase wait)" wait; confirm; ready
  is "kein alter Schlüssel aufgehoben" "$(x 'ls -d /var/lib/pdh-internet/alt* 2>/dev/null | wc -l')$(leaks "$ZWEI" | grep -c /alt)" 00
else echo "  --   entfällt: keine ältere Fassung in \$LABOR_BIN/alt"; fi

echo "8. Entfernen, auch mit beschädigtem Zertifikat"
x 'head -c 900 /etc/pdh-internet/conf >/root/i; cat /root/i >/etc/pdh-internet/conf; rm /root/i; systemctl restart pdh-internet 2>/dev/null; sleep 3'
OFF='{"action":"proxy_off","docker":false,"nextcloud":"","by":"Labor"}'
is "angenommen" "$(change "$OFF")" '"ok":true'; is "wartet" "$(until_phase wait)" wait; ready
api revert "{\"id\":\"$(sid)\"}" >/dev/null; is "Zurücknehmen endet" "$(until_phase restored)" restored; is "mit Hinweis" "$(warn)" "läuft nicht, wie schon vor der Änderung"; ready
change "$OFF" >/dev/null; is "noch einmal" "$(until_phase wait)" wait; confirm; ready; is "Proxy weg" "$(x 'ls /etc/pdh-internet/conf 2>&1')" "No such"
x 'pdh-internet aus >/dev/null'; ready; is "Schlüssel weg" "[$(leaks "$ZWEI" | tr '\n' ' ')$(leaks "$EINS" | tr '\n' ' ')]" "[]"
is "/etc wie am Anfang" "$(etc)" "$START"
x 'systemctl start lab-route; systemctl restart lab-route'
echo "$S: $ok ok, $bad Fehler"; [[ $bad == 0 ]]
