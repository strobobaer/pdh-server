#!/bin/bash
# Proben von „Internetzugang“ im Verbund: zwei echte systemd-Server mit pdh-ha und gespiegelter Datenbank. Aufruf auf dem
# Entwicklungsrechner (Git Bash), Aufbau siehe LIESMICH.md: bash labor-verbund.sh
set -u
export MSYS_NO_PATHCONV=1
N=${LABOR_NAME:-pdh-lab-proxy}; F=$N-firewall-1; AUTH='Authorization: Bearer labor-token-0123456789abcdefghijklmnop'
P=http://172.31.77.3:3128; Q=http://172.31.77.4:3128; PW='Labor#Kenn%wort"9'
A=eins; B=zwei # aktiv, passiv; nach einem Rollentausch vertauscht
ok=0; bad=0
x() { docker exec -i "$N-$1-1" bash -c "$2"; }                 # x <server> <befehl>
api() { # api <server> <pfad> [json]
  if [[ $# -gt 2 ]]; then printf '%s' "$3" | docker exec -i "$N-$1-1" curl -s -m 150 -H "$AUTH" -d @- "http://127.0.0.1:8091/v1/internet/$2"
  else x "$1" "curl -s -m 60 -H '$AUTH' http://127.0.0.1:8091/v1/internet/$2"; fi
}
is() { local v=${2//\": /\":}; if [[ $v == *"$3"* ]]; then ok=$((ok + 1)); echo "  ok   $1"; else bad=$((bad + 1)); echo "  FEHLT $1: erwartet „$3“, bekommen: ${v:0:500}"; fi; }
j() { python -c 'import json,sys; print(json.dumps(sys.stdin.buffer.read().decode()))'; }
fp() { openssl x509 -noout -fingerprint -sha256 | sed 's/.*=//; s/://g' | tr 'A-F' 'a-f' | tr -d '\r'; }
st() { x "$1" "sed -n 's/^$2=//p' /var/lib/pdh-internet/state 2>/dev/null"; } # st <server> phase|msg|id
view() { x "$1" 'curl -s -m 10 --unix-socket /run/pdh-ha/api.sock http://pdh-ha/v1/internet'; }
v() { view "$1" | python -c 'import json,sys
try: d=json.load(sys.stdin)
except Exception: d={}
for k in sys.argv[1].split("."): d=(d or {}).get(k)
print("" if d is None else d)' "$2" | tr -d '\r'; } # v <server> job.phase
until_v() { local i r=; for i in $(seq "${4:-240}"); do r=$(v "$1" "$2"); [[ $r == "$3" ]] && break; sleep 1; done; echo "$r"; }
same() { local i a= b=; for i in $(seq "${1:-40}"); do a=$(v "$A" self.key); b=$(v "$A" peer.key); [[ -n $a && $a == "$b" ]] && { echo gleich; return; }; sleep 1; done; echo "abweichend $a $b"; }
role() { x "$1" 'pdh-ha status --json 2>/dev/null' | python -c 'import json,sys
try: d=json.load(sys.stdin)
except Exception: d={}
m=d.get("self") or {}; print(m.get("role"), m.get("pg"), "wartung" if d.get("maint") else "frei", "sync" if m.get("sync") else "-")' | tr -d '\r'; }
until_role() { local i r=; for i in $(seq "${3:-180}"); do r=$(role "$1"); [[ $r == "$2"* ]] && break; sleep 1; done; echo "$r"; }
mirror() { local i a= b=; for i in $(seq 180); do a=$(role "$A"); b=$(role "$B"); [[ $a == "aktiv primary frei sync" && $b == "passiv standby frei"* ]] && { echo bereit; return; }; sleep 1; done; echo "$A: $a, $B: $b"; }
etc() { x "$1" "find /etc/pdh/internet /etc/pdh-internet /usr/local/share/ca-certificates /etc/apt/apt.conf.d /etc/systemd/system -type f ! -name '*wecker*' ! -name conf ! -path '*nextcloud*' 2>/dev/null | sort | xargs sha256sum | sha256sum"; }
change() { api "$A" apply "$1"; }
for i in $(seq 60); do docker exec "$F" test -s /ca/mitmproxy-ca-cert.pem && break; sleep 1; done
CA=$(docker exec "$F" cat /ca/mitmproxy-ca-cert.pem | tr -d '\r')
add() { change "{\"action\":\"add\",\"pem\":$(j <<<"$1"),\"fingerprints\":[\"$(fp <<<"$1")\"],\"docker\":${2:-false},\"by\":\"Labor\"}"; }
json() { python -c 'import json,sys; a=sys.argv[1:]; print(json.dumps(dict(zip(a[::2],a[1::2]))))' "$@"; }
check() { local b; b=$(json url "$1" user "$2" password "$3" direct "$4"); api "$A" proxy/check "${b%\}*}, \"keys\": [\"github\",\"go-proxy\"]}"; }
draft() { python -c 'import json,sys; print((json.load(sys.stdin).get("draft") or {}).get("id",""))' | tr -d '\r'; }
set_proxy() { change "{\"action\":\"proxy_set\",\"draft\":\"$(check "$1" "$2" "$3" "$4" | draft)\",\"docker\":false,\"nextcloud\":\"\",\"by\":\"Labor\"}"; }
confirm() { api "$A" confirm "{\"id\":\"$(st "$A" id)\",\"by\":\"Labor\"}"; }
done_ok() { until_v "$A" job.phase wait >/dev/null; confirm >/dev/null; until_v "$A" job.phase done; }
ready() { local s i; for s in eins zwei; do for i in $(seq 90); do x "$s" "curl -sf -m 3 http://127.0.0.1:8091/health >/dev/null && curl -sf -m 3 http://127.0.0.1:8090/health >/dev/null" && continue 2; sleep 1; done; bad=$((bad + 1)); echo "  FEHLT $s wird nicht bereit"; done; }
link() { local ip=172.31.77.22; [[ $B == eins ]] && ip=172.31.77.21; x "$A" "iptables -$1 INPUT -s $ip -j DROP; iptables -$1 OUTPUT -d $ip -j DROP"; } # link I|D: Leitung zum anderen Server kappen, wiederherstellen
swap() { x "$A" "curl -fsS --unix-socket /run/pdh-ha/api.sock -H 'Content-Type: application/json' -d '{\"cmd\":\"swap\"}' http://pdh-ha/v1/command" >/dev/null; local t=$A; A=$B; B=$t; until_role "$A" "aktiv primary" >/dev/null; }
leaks() { # wie in labor-proxy.sh: wo das Kennwort (auch kodiert) außer in „login“ steht
  printf %s "$PW" | x "$1" 'python3 -c "import sys,base64,json,urllib.parse as u; p=sys.stdin.read(); print(p); print(p[6:15]); print(json.dumps(p)[1:-1]); print(base64.b64encode((\"labor:\"+p).encode()).decode()); print(u.quote(p,safe=\"\"))" >/tmp/muster
    f() { grep -qF -f /tmp/muster && echo "$1"; }
    journalctl --no-pager -o export | f Journal
    for p in /proc/[0-9]*; do n=$(cat $p/comm 2>/dev/null); tr "\0" " " <$p/cmdline 2>/dev/null | f "Aufruf $n"; tr "\0" " " <$p/environ 2>/dev/null | f "Umgebung $n"; done
    grep -rlF -f /tmp/muster /etc /run /var/lib /var/log /opt/pdh 2>/dev/null; true' |
    grep -vE '^(/etc/pdh-internet/login|/var/lib/pdh-internet/alt(\.[a-z]+)?/proxy/login|/run/credentials/pdh-internet.service/login)$' | sort -u | tr '\n' ' '; }
KEY=/tmp/pdh-labor.key; command -v cygpath >/dev/null && KEY=$(cygpath -m "$KEY") # Schlüssel der Testzertifikate, nur hier
mk() { openssl req -x509 -newkey rsa:2048 -nodes -keyout "$KEY" -subj "/CN=$1" -days 20 -addext keyUsage=critical,keyCertSign 2>/dev/null; }

echo "0. Verbund einrichten"
if [[ $(v eins peer_id) != zwei ]]; then
  for i in $(seq 60); do x eins 'runuser -u postgres -- psql -tAc "SELECT 1"' 2>/dev/null | grep -q 1 && break; sleep 1; done
  x eins "runuser -u postgres -- psql -qc \"ALTER USER postgres PASSWORD 'labor'\"; runuser -u postgres -- createdb pdh; systemctl reset-failed pdh; systemctl restart pdh"
  for i in $(seq 180); do x eins "runuser -u postgres -- psql -qtA pdh -c \"INSERT INTO users(username,password_hash,first_name,last_name,role,active) VALUES('labor','!','Labor','Labor','admin',false)\"" 2>/dev/null && break; sleep 1; done
  x eins 'systemctl restart pdh'; for i in $(seq 90); do x eins 'curl -sf -m 3 http://127.0.0.1:8091/health >/dev/null && curl -sf -m 3 http://127.0.0.1:8090/health >/dev/null' && break; sleep 1; done
  is "Einzelserver: Zertifikat angenommen" "$(add "$CA")" '"ok":true'; for i in $(seq 240); do [[ $(st eins phase) == wait ]] && break; sleep 1; done; is "Einzelserver: bestätigt" "$(confirm)$(st eins phase)" confirmed; VORHER=1
  x eins 'pdh-ha setup --id eins --addr 172.31.77.21' || exit 1
  CODE=$(x eins 'pdh-ha join-code 2>/dev/null' | tr -d '\r')
  docker exec -e PDH_HA_JOIN="$CODE" "$N-zwei-1" pdh-ha join --id zwei --addr 172.31.77.22 || exit 1
  sleep 5; x zwei 'pdh-ha replica-init --confirm-host zwei' || exit 1
  x eins 'pdh-ha maintenance off' || exit 1
fi
[[ $(role eins) == aktiv* ]] || { A=zwei; B=eins; }
is "Spiegel läuft" "$(mirror)" bereit; ready
is "Seite kennt den Verbund" "$(api "$A" status)" "\"peer_id\":\"$B\""
if [[ -n ${VORHER:-} ]]; then # das Zertifikat von vorher gehört nur dem ersten Server, bis jemand angleicht
  is "Beitritt bringt keine bloßen Dateien mit" "$(until_v eins peer.key leer 60)$(x zwei 'ls /etc/pdh/internet 2>/dev/null')" leer; is "Seite sieht es" "$(same 3)" abweichend
  is "Angleichen" "$(api eins sync '{"by":"Labor","docker":false}')" '"ok":true'; is "fertig" "$(until_v eins job.phase "done")" "done"; is "gleich" "$(same)" gleich
  is "zwei traut der Firewall" "$(x zwei 'curl -sS -m 20 -o /dev/null -w "%{http_code}" https://github.com/ 2>&1')" 200; ready
fi
x "$A" 'pdh-internet aus >/dev/null 2>&1'; x "$B" 'pdh-internet aus >/dev/null 2>&1'; ready
is "beide ohne Angaben" "$(same)" gleich
START_A=$(etc "$A"); START_B=$(etc "$B")

echo "1. Zertifikat an beiden Servern"
R=$(api "$A" probe '{"keys":["github","go-proxy"]}')
is "Prüfen nennt beide Server" "$R" '"peer":{"id"'; is "Ziel wird aufgebrochen" "$R" '"state":"broken"'
is "am passiven abgelehnt" "$(api "$B" apply "{\"action\":\"add\",\"pem\":$(j <<<"$CA"),\"fingerprints\":[\"$(fp <<<"$CA")\"],\"by\":\"Labor\"}")" '"error"'
is "angenommen" "$(add "$CA")" '"ok":true'
SEEN=; MW=nie; for i in $(seq 240); do [[ $(role "$A") == *wartung* ]] && MW=an; b=$(st "$B" phase); a=$(st "$A" phase); [[ $b == wait && $a != wait ]] && SEEN=ja; [[ $(v "$A" job.phase) == wait ]] && break; sleep .5; done
is "erst der passive, dann der aktive" "$SEEN" ja
is "beide warten" "$(st "$A" phase) $(st "$B" phase)" "wait wait"
is "keine Übernahme" "$(role "$A")" "aktiv primary"
is "Update gesperrt" "$(x "$A" "pdh-ha update start $(printf 'a%.0s' $(seq 40)) --version 0.99.0 2>&1")" "Internetzugang"
ready; is "bestätigt" "$(confirm)" '"ok":true'; is "zieht nach" "$(until_v "$A" job.phase done)" "done"
is "beide bestätigt" "$(st "$A" phase) $(st "$B" phase)" "confirmed confirmed"; is "gleich" "$(same)" gleich
for s in eins zwei; do is "$s traut der Firewall" "$(x "$s" 'curl -sS -m 20 -o /dev/null -w "%{http_code}" https://github.com/ 2>&1')" 200; done
is "Wartung war nie an" "$MW" nie; is "bereit" "$(mirror)" bereit
CERT_A=$(etc "$A"); CERT_B=$(etc "$B")

echo "2. Zurücknehmen von Hand und Frist"
Z=$(mk "Zweite CA"); Y=$(mk "Dritte CA"); add "$Z" >/dev/null; until_v "$A" job.phase wait >/dev/null; ready
is "Zurücknehmen" "$(api "$A" revert "{\"id\":\"$(st "$A" id)\",\"by\":\"Labor\"}")" '"ok":true'
is "Auftrag endet" "$(until_v "$A" job.phase failed)" failed; is "beide zurück" "$(st "$A" phase) $(st "$B" phase)" "restored restored"
ready; is "$A wie vorher" "$(etc "$A")" "$CERT_A"; is "$B wie vorher" "$(etc "$B")" "$CERT_B"; mirror >/dev/null
add "$Z" >/dev/null; until_v "$A" job.phase wait >/dev/null; x "$A" "sed -i \"s/^deadline=.*/deadline=\$((\$(date +%s)+25))/\" /var/lib/pdh-internet/state"
is "Frist abgelaufen" "$(until_v "$A" job.phase failed)" failed; is "beide zurück" "$(st "$A" phase) $(st "$B" phase)" "restored restored"
ready; is "gleich" "$(same)" gleich; is "keine Übernahme" "$(role "$A")" "aktiv primary"; is "bereit" "$(mirror)" bereit

for s in eins zwei; do x "$s" 'systemctl start docker'; done
DA=$(x "$A" 'systemctl show -p InvocationID --value docker'); DB=$(x "$B" 'systemctl show -p InvocationID --value docker'); TERM_A=$(x "$A" 'pdh-ha status --json' | grep -o '"term": *[0-9]*' | head -1)
add "$Z" true >/dev/null; MW=nie; for i in $(seq 240); do [[ $(role "$A") == *wartung* ]] && MW=an; [[ $(v "$A" job.phase) == wait ]] && break; sleep .5; done
is "Docker an beiden neu gestartet" "$([[ $DA != "$(x "$A" 'systemctl show -p InvocationID --value docker')" && $DB != "$(x "$B" 'systemctl show -p InvocationID --value docker')" ]] && echo ja)" ja
is "Docker läuft" "$(x "$A" 'systemctl is-active docker') $(x "$B" 'systemctl is-active docker')" "active active"; ready
api "$A" revert "{\"id\":\"$(st "$A" id)\",\"by\":\"Labor\"}" >/dev/null; is "Auftrag endet" "$(until_v "$A" job.phase failed)" failed; ready
is "Neustart von Docker: keine Übernahme, nie Wartung" "$MW $(role "$A") $(x "$A" 'pdh-ha status --json' | grep -o '"term": *[0-9]*' | head -1)" "nie aktiv primary frei sync $TERM_A"
for s in eins zwei; do x "$s" 'systemctl stop docker.socket docker containerd 2>/dev/null; true'; done; is "gleich" "$(same)" gleich; is "bereit" "$(mirror)" bereit

echo "3. Der andere Server kann nicht"
x "$B" 'mv /usr/sbin/update-ca-certificates /usr/sbin/uca'; add "$Z" >/dev/null
is "Auftrag endet" "$(until_v "$A" job.phase failed)" failed; is "Grund" "$(v "$A" job.msg)" "Am anderen Server nicht angewendet:"
is "hier unberührt" "$(etc "$A")" "$CERT_A"; x "$B" 'mv /usr/sbin/uca /usr/sbin/update-ca-certificates'
sleep 10; link I; for i in $(seq 40); do [[ $(v "$A" peer_seen) == False ]] && break; sleep 1; done
is "Partner weg: kein Eintragen" "$(add "$Z")" '"error"'; is "Prüfen geht weiter" "$(api "$A" probe '{"keys":["github"]}')" '"state":"broken_ok"'
link D; is "wieder da" "$(until_v "$A" peer_seen True 60) $(mirror)" "True bereit"

echo "4. Partner fällt zwischen Anwenden und Bestätigen aus: wird nachgeholt"
is "angenommen" "$(add "$Z")" '"ok":true'; until_v "$A" job.phase wait >/dev/null; ready
docker kill -s KILL "$N-$B-1" >/dev/null; sleep 2; is "Bestätigen geht" "$(confirm)" '"ok":true'; is "hier bestätigt" "$(st "$A" phase)" confirmed
docker start "$N-$B-1" >/dev/null; is "nachgezogen" "$(until_v "$A" job.phase "done" 300)" "done"; is "gleich" "$(same 120)" gleich; is "bereit" "$(mirror)" bereit; ready

echo "5. Abweichung von Hand, Angleichen"
x "$B" 'pdh-internet aus >/dev/null 2>&1'; for i in $(seq 30); do [[ $(v "$A" peer.key) == leer ]] && break; sleep 1; done
is "Seite sieht es" "$(same 3)" abweichend; sleep 20; is "kommt nicht von selbst zurück" "$(v "$A" peer.key)" leer
is "Angleichen" "$(api "$A" sync '{"by":"Labor","docker":false}')" '"ok":true'
is "fertig" "$(until_v "$A" job.phase "done")" "done"; is "gleich" "$(same)" gleich; is "aktiver nicht neu gestartet" "$(role "$A")" "aktiv primary"
is "noch einmal" "$(api "$A" sync '{"by":"Labor","docker":false}')" "schon denselben Stand"; ready

echo "6. Proxy mit Anmeldung"
for s in eins zwei; do x "$s" 'systemctl stop lab-route; ip route del default 2>/dev/null; true'; done
is "falsches Kennwort" "$(check $Q labor falsch '')" '"state":"proxy_auth"'
R=$(check $Q labor "$PW" '.labor.example'); is "beide Server prüfen" "$R" '"peer":{"id"'; is "Prüfung" "$R" '"state":"ok"'
is "angenommen" "$(change "{\"action\":\"proxy_set\",\"draft\":\"$(draft <<<"$R")\",\"docker\":false,\"nextcloud\":\"\",\"by\":\"Labor\"}")" '"ok":true'
is "beide warten" "$(until_v "$A" job.phase wait) $(st "$A" phase) $(st "$B" phase)" "wait wait wait"; ready
is "bestätigt" "$(done_ok)" "done"; is "gleich" "$(same)" gleich
for s in eins zwei; do
  is "$s: Vermittler" "$(x "$s" 'systemctl is-active pdh-internet')" active
  is "$s: Internet geht" "$(x "$s" 'set -a; . /etc/pdh-internet/env; set +a; curl -sS -m 25 -o /dev/null -w "%{http_code}" https://github.com/ 2>&1')" 200
  is "$s: Kennwort nur in login" "[$(leaks $s)]" "[]"
  is "$s: login nur für root" "$(x "$s" 'stat -c "%a %U" /etc/pdh-internet/login')" "600 root"
  is "$s: anderer Server nie über den Proxy" "$(x "$s" 'grep -hi no_proxy /etc/pdh-internet/env')" "172.31.77.$([[ $s == eins ]] && echo 22 || echo 21)"
  is "$s: pdh-ha ohne Proxy" "[$(x "$s" 'tr "\0" "\n" </proc/$(systemctl show -p MainPID --value pdh-ha)/environ | grep -i proxy')]" "[]"
done
is "bereit" "$(mirror)" bereit
set_proxy $Q labor '' '.zwei.example' >/dev/null; is "nur Ausnahmen, Kennwort bleibt" "$(done_ok)" "done"; is "gleich" "$(same)" gleich; ready; mirror >/dev/null
x "$B" "sed -i s/127.0.0.1/192.0.2.9/ /etc/apt/apt.conf.d/96pdh-internet"; is "apt mit altem Proxy: abweichend" "$(until_v "$A" peer.loose True 60)" True
is "Angleichen" "$(api "$A" sync '{"by":"Labor","docker":false}')" '"ok":true'; is "fertig" "$(until_v "$A" job.phase "done")" "done"; ready
is "apt wieder richtig" "$(x "$B" 'cmp /etc/pdh-internet/apt /etc/apt/apt.conf.d/96pdh-internet && echo ja')$(until_v "$A" peer.loose "" 60)" ja; mirror >/dev/null

echo "6b. Eigenes Zertifikat: Der Proxy verlangt TLS und einen Ausweis"
CZ=$N-proxy-cert-1; R=https://172.31.77.6:3128
neu() { docker exec "$CZ" bash /ausweis.sh neu "$@" | tr -d '\r'; }
icheck() { api "$A" proxy/check "$(ID=$2 python -c 'import json,os,sys; i=os.environ["ID"]; d=dict(url=sys.argv[1],user="",password="",direct="",keys=["github","go-proxy"]); d.update({"ident":i} if i else {}); print(json.dumps(d))' "$1" "$2")"; } # Schlüssel nur über stdin an den Server
iset() { change "{\"action\":\"proxy_set\",\"draft\":\"$(icheck "$R" "$1" | draft)\",\"docker\":false,\"nextcloud\":\"\",\"by\":\"Labor\"}"; }
kleaks() { printf '%s\n' "$2" | sed -n '/BEGIN PRIVATE KEY/,/END PRIVATE KEY/p' | sed -n '6,20p' | x "$1" 'cat >/tmp/muster
    f() { grep -qaF -f /tmp/muster && echo "$1"; }
    journalctl --no-pager -o export | f Journal; exec 2>/dev/null # Prozesse enden zwischendurch
    for p in /proc/[0-9]*; do n=$(cat $p/comm 2>/dev/null); tr "\0" "\n" <$p/cmdline 2>/dev/null | f "Aufruf $n"; tr "\0" "\n" <$p/environ 2>/dev/null | f "Umgebung $n"; done
    grep -rlaF -f /tmp/muster /etc /run /var/lib /var/log /opt/pdh 2>/dev/null; true' |
    grep -vE "^(${3:-/etc/pdh-internet/conf|/var/lib/pdh-internet/alt(\.[a-z]+)?/proxy/conf|/run/credentials/pdh-internet.service/conf})\$" | sort -u | tr '\n' ' '; } # kleaks <server> <pem> [erlaubt]
sees() { x "$1" 'set -a; . /etc/pdh-internet/env; set +a; curl -sS -m 25 -o /dev/null -w "%{http_code} " https://github.com/ 2>&1'; docker exec "$CZ" tail -n 1 /tmp/access.log; }
E1=$(neu pdh-eins); E2=$(neu pdh-zwei)
is "Stammzertifikat des Proxys" "$(add "$(docker exec "$CZ" cat /pki/proxy-ca.pem | tr -d '\r')")" '"ok":true'; is "fertig" "$(done_ok)" "done"; ready; mirror >/dev/null
is "ohne Ausweis" "$(icheck $R '')" '"state":"proxy_need"'
IR=$(icheck $R "$E1"); is "beide Server prüfen" "$IR" '"peer":{"id"'; is "Prüfung" "$([[ $IR == *'"state": "proxy_'* || $IR == *'"state":"proxy_'* ]] || echo gut)" gut
is "Prüfen lässt am anderen Server nichts liegen" "[$(kleaks "$B" "$E1" nichts)]" "[]"
is "angenommen" "$(iset "$E1")" '"ok":true'; is "beide warten" "$(until_v "$A" job.phase wait) $(st "$A" phase) $(st "$B" phase)" "wait wait wait"; ready
is "bestätigt" "$(done_ok)" "done"; is "gleich" "$(same)" gleich
for s in eins zwei; do
  is "$s: geht hinaus und weist sich aus" "$(sees "$s")" "CN=pdh-eins"; is "$s: Schlüssel nur in conf" "[$(kleaks $s "$E1")]" "[]"
  is "$s: conf nur für root" "$(x "$s" 'stat -c "%a %U" /etc/pdh-internet/conf')" "600 root"
done
is "bereit" "$(mirror)" bereit; ICERT=$(v "$A" self.key)
iset "$E2" >/dev/null; until_v "$A" job.phase wait >/dev/null; ready; is "anderes Zertifikat gilt als anderer Stand" "$([[ $(v "$A" self.key) != "$ICERT" ]] && echo ja)" ja
api "$A" revert "{\"id\":\"$(st "$A" id)\",\"by\":\"Labor\"}" >/dev/null; is "Zurücknehmen" "$(until_v "$A" job.phase failed)" failed; ready
is "gleich, wie vorher" "$(same)$(v "$A" self.key)" "gleich$ICERT"; for s in eins zwei; do is "$s: neuer Schlüssel weg" "[$(kleaks $s "$E2" nichts)]" "[]"; done; mirror >/dev/null
x "$B" 'pdh-internet aus >/dev/null 2>&1'; for i in $(seq 30); do [[ $(v "$A" peer.key) == leer ]] && break; sleep 1; done; is "dort entfernt" "[$(kleaks "$B" "$E1" nichts)]" "[]"
is "Angleichen bringt das Zertifikat mit" "$(api "$A" sync '{"by":"Labor","docker":false}')" '"ok":true'; is "fertig" "$(until_v "$A" job.phase "done")" "done"; ready; is "gleich" "$(same)" gleich; is "$B weist sich aus" "$(sees "$B")" "CN=pdh-eins"
x "$B" 'head -c 900 /etc/pdh-internet/conf >/root/i; cat /root/i >/etc/pdh-internet/conf; rm /root/i'; is "dort beschädigt: nicht lesbar" "[$(until_v "$A" peer.key "" 30)]" "[]"
is "Angleichen repariert" "$(api "$A" sync '{"by":"Labor","docker":false}')" '"ok":true'; is "fertig" "$(until_v "$A" job.phase "done")" "done"; ready; is "gleich" "$(same)" gleich; is "$B weist sich aus" "$(sees "$B")" "CN=pdh-eins"
x "$A" 'head -c 900 /etc/pdh-internet/conf >/root/i; cat /root/i >/etc/pdh-internet/conf; rm /root/i'; is "hier beschädigt: dieselbe Datei noch einmal" "$(iset "$E1")" '"ok":true'; is "fertig" "$(done_ok)" "done"; ready; is "gleich" "$(same)" gleich; is "$A weist sich aus" "$(sees "$A")" "CN=pdh-eins"; mirror >/dev/null
is "nicht in der Datenbank" "$(x "$A" 'cd /; runuser -u postgres -- pg_dump pdh' | grep -cF "$(sed -n '/BEGIN PRIVATE/,$p' <<<"$E1" | sed -n 8p)")=" "0="
is "bereit" "$(mirror)" bereit
B1=$(json url "$Q" user labor password "$PW" direct ""); B1=$(api "$A" proxy/check "${B1%\}*}, \"no_ident\": true, \"keys\": [\"github\",\"go-proxy\"]}" | draft)
is "zurück zum Proxy mit Anmeldung" "$(change "{\"action\":\"proxy_set\",\"draft\":\"$B1\",\"docker\":false,\"nextcloud\":\"\",\"by\":\"Labor\"}")" '"ok":true'; is "fertig" "$(done_ok)" "done"; ready; is "gleich" "$(same)" gleich
for s in eins zwei; do is "$s: Schlüssel weg" "[$(kleaks $s "$E1" nichts)]" "[]"; done; is "bereit" "$(mirror)" bereit

echo "7. Rollentausch"
swap; is "getauscht" "$(role "$A")" "aktiv primary"; is "bereit" "$(mirror)" bereit; ready
is "gleich geblieben" "$(same)" gleich; is "keine Änderung von selbst" "$(st "$A" phase) $(st "$B" phase)" "confirmed confirmed"
is "neuer aktiver kann ändern" "$(set_proxy $P '' '' '')" '"ok":true'; is "fertig" "$(done_ok)" "done"; is "gleich" "$(same)" gleich; ready; mirror >/dev/null
KEEP=$(v "$A" self.key); set_proxy $Q labor "$PW" '' >/dev/null; until_v "$A" job.phase wait >/dev/null; ready
OLD=$A; swap; is "Tausch trotz offener Änderung" "$(role "$A")" "aktiv primary"
is "Auftrag endet, Grund genannt" "$(sleep 10; x "$OLD" 'cat /var/lib/pdh-ha/internet.json')" '"phase":"failed","msg":"Die Rollen im Verbund haben gewechselt'
for s in eins zwei; do x "$s" "[[ \$(sed -n 's/^phase=//p' /var/lib/pdh-internet/state) != wait ]] || sed -i \"s/^deadline=.*/deadline=\$((\$(date +%s)+3))/\" /var/lib/pdh-internet/state"; done
for i in $(seq 120); do [[ "$(st eins phase) $(st zwei phase)" == "restored restored" ]] && break; sleep 1; done
is "beide nehmen es selbst zurück" "$(st eins phase) $(st zwei phase)" "restored restored"; ready
is "gleich, wie vorher" "$(same)$(v "$A" self.key)" "gleich$KEEP"; is "bereit" "$(mirror)" bereit

echo "8. Übernahme während des Anwendens am passiven Server"
set_proxy $Q labor "$PW" '' >/dev/null; for i in $(seq 200); do [[ $(st "$B" phase) == applying ]] && break; sleep .2; done
is "läuft am passiven" "$(st "$B" phase)" applying; swap; is "Rolle gewechselt" "$(role "$A")" "aktiv primary"
for i in $(seq 90); do [[ $(st "$A" phase) =~ wait|restored ]] && break; sleep 1; done; x "$A" "[[ \$(sed -n 's/^phase=//p' /var/lib/pdh-internet/state) != wait ]] || sed -i \"s/^deadline=.*/deadline=\$((\$(date +%s)+3))/\" /var/lib/pdh-internet/state"
for i in $(seq 90); do [[ $(st "$A" phase) == restored ]] && break; sleep 1; done; ready
is "gleich, wie vorher" "$(same 90)$(v "$A" self.key)" "gleich$KEEP"; is "bereit" "$(mirror)" bereit

echo "9. Kein Verbundverkehr über den Proxy"
for q in proxy proxy-login proxy-cert; do is "$q" "[$(docker exec "$N-$q-1" grep -cE '172\.31\.77\.2[12]:|//172\.31\.77\.2[12]|:7480|:5432' /tmp/access.log)]" "[0]"; done
is "Proxy wurde benutzt" "$(docker exec "$N-proxy-login-1" grep -c github /tmp/access.log | sed 's/^[1-9].*/ja/')" ja

echo "10. Ausfallschutz antwortet nicht"
x "$A" 'pdh-ha maintenance on >/dev/null; systemctl stop pdh-ha'; is "kein Eintragen" "$(add "$Y")" "Ausfallschutz antwortet nicht"
is "Seite lädt" "$(api "$A" status)" '"ha_err"'; is "Prüfen geht" "$(api "$A" probe '{"keys":["github"]}')" '"state"'
x "$A" 'systemctl start pdh-ha; sleep 5; pdh-ha maintenance off >/dev/null'; is "bereit" "$(mirror)" bereit

echo "11. Der aktive Server fällt mitten im Auftrag aus, Automatik echt"
x "$A" "pdh-ha settings '{\"settings\":{\"tick_s\":1,\"fence_s\":5,\"takeover_trio_s\":15,\"takeover_duo_s\":20,\"cooldown_min\":0,\"max_per_day\":20,\"async_after_s\":3,\"lag_limit_mb\":16,\"slot_keep_gb\":20,\"auto_mode\":\"real\"},\"gateway_targets\":[\"172.31.77.1\"]}'"
sleep 5; is "Automatik echt" "$(x "$B" 'pdh-ha status --json')" '"auto_mode":"real"'; is "bereit" "$(mirror)" bereit
crash() { docker kill -s KILL "$N-$A-1" >/dev/null; local t=$A; A=$B; B=$t; is "der andere übernimmt" "$(until_role "$A" "aktiv primary" 120)" "aktiv primary"; }
back() { docker start "$N-$B-1" >/dev/null; is "$B wieder da" "$(mirror)" bereit; ready; }
expire() { x "$1" "[[ \$(sed -n 's/^phase=//p' /var/lib/pdh-internet/state) != wait ]] || sed -i \"s/^deadline=.*/deadline=\$((\$(date +%s)+${2:-3}))/\" /var/lib/pdh-internet/state"; }
phases() { local i; for i in $(seq 120); do [[ "$(st "$A" phase) $(st "$B" phase)" == "$1" ]] && break; sleep 1; done; echo "$(st "$A" phase) $(st "$B" phase)"; }
KEEP=$(v "$A" self.key)
echo " a) in Schritt 2, während der aktive anwendet"
is "angenommen" "$(add "$Y")" '"ok":true'; for i in $(seq 400); do [[ $(st "$A" phase) == applying ]] && break; sleep .2; done; is "läuft hier" "$(st "$A" phase)" applying
crash; expire "$A"; back; is "beide nehmen zurück" "$(phases "restored restored")" "restored restored"; is "gleich, wie vorher" "$(same 120)$(v "$A" self.key)" "gleich$KEEP"; is "bereit" "$(mirror)" bereit
echo " b) kurz vor dem Ende der Frist"
is "angenommen" "$(add "$Y")" '"ok":true'; until_v "$A" job.phase wait >/dev/null; expire "$A" 15; sleep 3
crash; expire "$A"; back; is "beide nehmen zurück" "$(phases "restored restored")" "restored restored"; is "gleich, wie vorher" "$(same 120)$(v "$A" self.key)" "gleich$KEEP"; is "bereit" "$(mirror)" bereit
echo " c) nach der Bestätigung hier, der andere weiß nichts davon und wartet noch"
is "angenommen" "$(add "$Y")" '"ok":true'; until_v "$A" job.phase wait >/dev/null; ready; link I; is "hier bestätigt" "$(confirm)$(st "$A" phase)" confirmed; is "dort offen" "$(st "$B" phase)" wait
crash; back; is "wird dort bestätigt" "$(phases "confirmed confirmed")" "confirmed confirmed"; is "gleich" "$(same 120)" gleich; is "die Änderung gilt" "$([[ $(v "$A" self.key) != "$KEEP" ]] && echo ja)" ja; is "bereit" "$(mirror)" bereit
echo " d) ebenso, aber der andere hat schon zurückgenommen"
KEEP=$(v "$A" self.key); is "angenommen" "$(add "$(mk "Vierte CA")")" '"ok":true'; until_v "$A" job.phase wait >/dev/null; ready; link I; confirm >/dev/null; is "hier bestätigt" "$(st "$A" phase)" confirmed
crash; expire "$A"; for i in $(seq 90); do [[ $(st "$A" phase) == restored ]] && break; sleep 1; done; is "dort zurückgenommen" "$(st "$A" phase)" restored; back
is "von selbst angeglichen" "$(same 180)$(v "$A" self.key)" "gleich$KEEP"; is "Seite sagt es" "$(until_v "$A" job.phase "done" 60)$(v "$A" job.msg)" "Der aktive Server ist während der Änderung ausgefallen"; is "bereit" "$(mirror)" bereit

echo "12. Alles entfernen"
is "Notausgang an beiden" "$(x "$A" 'pdh-internet aus')$(x "$B" 'pdh-internet aus')$(st "$A" phase)$(st "$B" phase)" offoff; ready
is "$A wie am Anfang" "$(etc "$A")" "$START_A"; is "$B wie am Anfang" "$(etc "$B")" "$START_B"
for s in eins zwei; do is "$s: Kennwort weg" "[$(leaks $s)]" "[]"; is "$s: Schlüssel weg" "[$(kleaks $s "$E1" nichts)]" "[]"; x "$s" 'systemctl start lab-route'; done
echo "Verbund: $ok ok, $bad Fehler"; [[ $bad == 0 ]]
