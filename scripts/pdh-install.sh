#!/usr/bin/env bash
# PDH - Server pruefen und Fehlendes nachinstallieren (Debian 13, Ubuntu 24.04 und neuer).
#
#   sudo bash scripts/pdh-install.sh                    nur pruefen (aendert nichts)
#   sudo bash scripts/pdh-install.sh --installieren     Plan zeigen, einmal fragen, Fehlendes einrichten
#   sudo bash scripts/pdh-install.sh --installieren --ja    ohne Rueckfrage
#
# Bestandteile (fuer --nur und --ohne, mit Komma getrennt):
#   system, firewall, pdh (PostgreSQL, Go, Dienst, Update-Agent), nginx, docker,
#   grafana, nextcloud, n8n, pgadmin, code-server, esphome
#
# Optionen:
#   --pruefen                  nur lesen (Standard)
#   --installieren             Fehlendes installieren
#   --ja                       ohne Rueckfrage
#   --nur LISTE                nur diese Bestandteile (noetige Voraussetzungen kommen dazu)
#   --ohne LISTE               diese Bestandteile auslassen
#   --pdh-domain NAME          nginx-Seite fuer das PDH unter diesem Namen (Port 80)
#   --pdh-url URL              Adresse des PDH fuer n8n (Standard http://<IP>:8090)
#   --nextcloud-domain NAME    Name oder IP der Nextcloud (Standard: IP dieses Servers)
#   --nextcloud-data DIR       Datenordner der Nextcloud (Standard /var/ncdata)
#   --nextcloud-apps LISTE     Apps einer neuen Nextcloud, mit Komma getrennt
#                              (Standard: calendar,contacts,deck)
#   --pgadmin-email ADRESSE    Anmeldename fuer pgAdmin (Standard admin@example.com)
#   --ziel DIR                 PDH-Ordner (Standard: der des Dienstes, sonst /opt/pdh-server)
#   --mqtt-ports "P P"         MQTT-Ports in der Firewall (Standard "1883 8883")
#   --zeitzone TZ              Zeitzone setzen (sonst nur, wenn der Server auf UTC steht: Europe/Berlin)
#   --proxy URL                Proxy (sonst HTTP_PROXY/HTTPS_PROXY; Achtung: sudo -E)
#   --log DATEI                Protokoll (Standard /var/log/pdh-install.log)
#   -h, --hilfe                Hilfe
#
# Rueckgabewert: 0 = alles in Ordnung, 1 = etwas fehlt, ging schief oder liess sich nicht
# pruefen (ohne root), 2 = Aufruf oder Betriebssystem passt nicht.

if [ -z "${BASH_VERSION:-}" ]; then exec bash "$0" "$@"; fi
set -uo pipefail
export DEBIAN_FRONTEND=noninteractive
export PYTHONDONTWRITEBYTECODE=1
export LC_ALL=C.UTF-8
# nach "su" (ohne "-") fehlen die sbin-Ordner: sonst sind ufw, nginx, sshd, useradd nicht da
export PATH="${PATH:-/usr/bin:/bin}:/usr/local/sbin:/usr/sbin:/sbin"

MODE=pruefen YES=0 ONLY="" SKIP=""
PDH_DOMAIN="" PDH_URL="" NC_DOMAIN="" NC_DATA="/var/ncdata" NC_APPS="" PGA_EMAIL="admin@example.com"
TARGET="" MQTT_PORTS="1883 8883" TZ_WANT="" PROXY="" LOG="/var/log/pdh-install.log"

# Festgelegte Images (bei Bedarf per Umgebungsvariable ueberschreibbar)
N8N_IMAGE="${PDH_N8N_IMAGE:-n8nio/n8n:3.5.5}"
PGADMIN_IMAGE="${PDH_PGADMIN_IMAGE:-dpage/pgadmin4:9.19.0}"
ADMIN_DIR="${PDH_ADMIN_DIR:-/opt/pdh-admin}"
PDH_ENV="/etc/pdh/pdh.env"
SECRETS="/etc/pdh/install-geheim.env"
NC_DIR="/var/www/nextcloud"

SCRIPT_REPO="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

ALL_COMPONENTS="system firewall pdh nginx docker grafana nextcloud n8n pgadmin code-server esphome"

usage() { sed -n '2,38p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'; }
die() { printf '\033[1;31mFehler:\033[0m %s\n' "$*" >&2; exit "${2:-2}"; }
log() { printf '\033[1;34m==>\033[0m %s\n' "$*"; }
warn() { printf '\033[1;33mWarnung:\033[0m %s\n' "$*" >&2; }

need_arg() { [[ $2 -ge 2 ]] || die "$1 braucht einen Wert."; }
while [[ $# -gt 0 ]]; do
  case "$1" in
    --pruefen) MODE=pruefen; shift ;;
    --installieren) MODE=installieren; shift ;;
    --ja) YES=1; shift ;;
    --nur) need_arg "$1" $#; ONLY="$ONLY ${2//,/ }"; shift 2 ;;
    --ohne) need_arg "$1" $#; SKIP="$SKIP ${2//,/ }"; shift 2 ;;
    --pdh-domain) need_arg "$1" $#; PDH_DOMAIN="$2"; shift 2 ;;
    --pdh-url) need_arg "$1" $#; PDH_URL="${2%/}"; shift 2 ;;
    --nextcloud-domain) need_arg "$1" $#; NC_DOMAIN="$2"; shift 2 ;;
    --nextcloud-data) need_arg "$1" $#; NC_DATA="$2"; shift 2 ;;
    --nextcloud-apps) need_arg "$1" $#; NC_APPS="${2//,/ }"; shift 2 ;;
    --pgadmin-email) need_arg "$1" $#; PGA_EMAIL="$2"; shift 2 ;;
    --ziel) need_arg "$1" $#; TARGET="${2%/}"; shift 2 ;;
    --mqtt-ports) need_arg "$1" $#; MQTT_PORTS="${2//,/ }"; shift 2 ;;
    --zeitzone) need_arg "$1" $#; TZ_WANT="$2"; shift 2 ;;
    --proxy) need_arg "$1" $#; PROXY="$2"; shift 2 ;;
    --log) need_arg "$1" $#; LOG="$2"; shift 2 ;;
    -h|--hilfe|--help) usage; exit 0 ;;
    *) usage; die "Unbekannte Option: $1" ;;
  esac
done

for c in $ONLY $SKIP; do
  [[ " $ALL_COMPONENTS " == *" $c "* ]] || die "Unbekannter Bestandteil: $c (moeglich: $ALL_COMPONENTS)"
done
for p in $NC_APPS; do [[ "$p" =~ ^[a-z0-9_]+$ ]] || die "Ungueltige Nextcloud-App: $p"; done
for p in $MQTT_PORTS; do [[ "$p" =~ ^[0-9]{1,5}$ ]] || die "Ungueltiger MQTT-Port: $p"; done
[[ -z "$PDH_DOMAIN" || "$PDH_DOMAIN" =~ ^[A-Za-z0-9.-]+$ ]] || die "Ungueltiger Name: $PDH_DOMAIN"
[[ -z "$NC_DOMAIN" || "$NC_DOMAIN" =~ ^[A-Za-z0-9.-]+$ ]] || die "Ungueltiger Name: $NC_DOMAIN"
[[ -z "$PDH_URL" || "$PDH_URL" =~ ^https?://[A-Za-z0-9.:-]+(/[A-Za-z0-9._~/-]*)?$ ]] || die "Ungueltige Adresse: $PDH_URL"
[[ "$PGA_EMAIL" =~ ^[A-Za-z0-9._+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}$ ]] || die "Ungueltige E-Mail-Adresse: $PGA_EMAIL"
[[ "$NC_DATA" == /* && "$NC_DATA" != *[[:space:]\'\"]* ]] || die "--nextcloud-data braucht einen absoluten Pfad ohne Leerzeichen."
[[ -z "$TARGET" || ( "$TARGET" == /* && "$TARGET" != *[[:space:]\'\"]* ) ]] || die "--ziel braucht einen absoluten Pfad ohne Leerzeichen."

# ── Proxy ────────────────────────────────────────────────────────────────
# Steht auf der Seite „Internetzugang“ ein Proxy, gilt nur er: Dieses Skript richtet dann keinen zweiten ein.
PDH_INET_ENV="/etc/pdh/internet/proxy/env" PDH_INET_PROXY=0
if [[ -r "$PDH_INET_ENV" ]]; then
  PDH_INET_PROXY=1 PROXY=""
  HTTPS_PROXY="$(sed -n 's/^HTTPS_PROXY=//p' "$PDH_INET_ENV")" NO_PROXY="$(sed -n 's/^NO_PROXY=//p' "$PDH_INET_ENV")"
  HTTP_PROXY="$HTTPS_PROXY"
  export NO_PROXY no_proxy="$NO_PROXY"
fi
if [[ -n "$PROXY" ]]; then
  HTTP_PROXY="$PROXY" HTTPS_PROXY="$PROXY"
fi
HTTP_PROXY="${HTTP_PROXY:-${http_proxy:-}}"
HTTPS_PROXY="${HTTPS_PROXY:-${https_proxy:-$HTTP_PROXY}}"
NO_PROXY="${NO_PROXY:-${no_proxy:-}}"
if [[ -n "$HTTP_PROXY$HTTPS_PROXY" ]]; then
  HTTP_PROXY="${HTTP_PROXY:-$HTTPS_PROXY}"
  export HTTP_PROXY HTTPS_PROXY
  export http_proxy="$HTTP_PROXY" https_proxy="$HTTPS_PROXY"
fi
proxy_shown() { sed -E 's#(://)[^/@]*@#\1***@#' <<<"$HTTPS_PROXY"; }

# ── Betriebssystem ───────────────────────────────────────────────────────
OS_RELEASE="${PDH_OS_RELEASE:-/etc/os-release}"
[[ -r "$OS_RELEASE" ]] || die "$OS_RELEASE fehlt - Betriebssystem unbekannt."
# shellcheck disable=SC1090
. "$OS_RELEASE"
OS_ID="${ID:-}" OS_VER="${VERSION_ID:-}" OS_NAME="${PRETTY_NAME:-unbekannt}"
ver_ge() { [[ "$(printf '%s\n%s\n' "$2" "$1" | sort -V | head -n 1)" == "$2" ]]; }
case "$OS_ID" in
  debian) ver_ge "${OS_VER:-0}" 13 || die "Debian $OS_VER wird nicht unterstuetzt (mindestens Debian 13)." ;;
  ubuntu) ver_ge "${OS_VER:-0}" 24.04 || die "Ubuntu $OS_VER wird nicht unterstuetzt (mindestens 24.04)." ;;
  *) die "Nur Debian 13 und Ubuntu 24.04 oder neuer (gefunden: $OS_NAME)." ;;
esac

IS_ROOT=0
[[ ${EUID} -eq 0 ]] && IS_ROOT=1
[[ "$MODE" == pruefen || $IS_ROOT -eq 1 ]] || die "--installieren braucht root: sudo bash $0 --installieren"

# ── Kleine Helfer (nur lesend) ───────────────────────────────────────────
have() { command -v "$1" >/dev/null 2>&1; }
pkg_installed() { [[ "$(dpkg-query -W -f='${db:Status-Abbrev}' "$1" 2>/dev/null)" == ii* ]]; }
svc_active() { have systemctl && systemctl is-active --quiet "$1" 2>/dev/null; }
unit_exists() { have systemctl && [[ -n "$(systemctl list-unit-files --no-legend "$1" 2>/dev/null)" ]]; }
primary_ip() { local a; a="$(hostname -I 2>/dev/null)"; a="${a%% *}"; printf '%s' "${a:-127.0.0.1}"; }
# letzter Wert eines Schluessels aus den Dateien
env_get() {
  local key="$1" value="" line f
  shift
  for f in "$@"; do
    [[ -r "$f" ]] || continue
    line="$(grep -E "^(export )?${key}=" "$f" 2>/dev/null | tail -n 1)"
    [[ -n "$line" ]] && value="${line#*=}"
  done
  value="${value%\"}"; value="${value#\"}"; value="${value%\'}"; value="${value#\'}"
  printf '%s' "$value"
}
port_listen() { have ss || return 1; [[ -n "$(ss -ltnH "( sport = :$1 )" 2>/dev/null)" ]]; }
port_proc() { ss -ltnpH "( sport = :$1 )" 2>/dev/null | sed -nE 's/.*users:\(\("([^"]+)".*/\1/p' | head -n 1; }
http_ok() { have curl && curl -fsS --noproxy '*' --max-time 6 "$@" >/dev/null 2>&1; }
# >>> pdh-zustand
# Zustand des PDH laut /health - die einzige Stelle, die die Antwort bewertet:
#   ok        laeuft, eingerichtet
#   setup     laeuft, wartet im Browser unter /setup auf den ersten Administrator (absichtlich
#             HTTP 503) und niemand hat die Seite geoeffnet
#   setup-offen  wie setup, aber die Seite wurde geoeffnet (oder ein aelterer Stand sagt es nicht)
#   setup-db, setup-db-offen  ebenso, aber der Assistent erreicht keine Datenbank
#   fehler    jede andere Fehlerantwort;  aus = keine Antwort
pdh_state() {
  local out code state
  have curl || { echo aus; return 0; }
  out="$(curl -sS --noproxy '*' --max-time 6 -w '\n%{http_code}' "http://127.0.0.1:$PDH_PORT/health" 2>/dev/null)" || { echo aus; return 0; }
  code="${out##*$'\n'}"; out="${out%$'\n'*}"
  if [[ "$code" =~ ^2 ]]; then echo ok
  elif [[ "$code" == 503 && "$out" == *'"status":"setup"'* ]]; then
    if [[ "$out" == *'"needdb":true'* ]]; then state=setup-db
    elif [[ "$out" == *'"needdb":false'* ]]; then state=setup
    else echo fehler; return 0; fi
    [[ "$out" == *'"opened":false'* ]] || state="$state-offen"
    echo "$state"
  else echo fehler; fi
}
pdh_in_setup() { [[ "$(pdh_state)" == setup* ]]; }
pdh_up() { [[ "$(pdh_state)" =~ ^(ok|setup|setup-offen)$ ]]; }
# <<< pdh-zustand
docker_ok() { have docker && docker info >/dev/null 2>&1; }
container_state() { docker_ok && docker inspect -f '{{.State.Status}}' "$1" 2>/dev/null || true; }
container_port() {
  docker_ok || return 0
  docker port "$1" "$2" 2>/dev/null | sed -nE 's/^(127\.0\.0\.1|0\.0\.0\.0):([0-9]+).*/\2/p' | head -n 1
}
container_env() { docker inspect -f '{{range .Config.Env}}{{println .}}{{end}}' "$1" 2>/dev/null | sed -n "s/^$2=//p" | head -n 1; }
url_port() { sed -nE 's#^https?://[^/:]+:([0-9]+).*#\1#p' <<<"$1"; }

# ── PDH-Ordner ───────────────────────────────────────────────────────────
PDH_UNIT_DIR=""
if unit_exists pdh.service; then PDH_UNIT_DIR="$(systemctl show -p WorkingDirectory --value pdh 2>/dev/null)"; fi
if [[ -z "$TARGET" ]]; then TARGET="${PDH_UNIT_DIR:-/opt/pdh-server}"; fi
PDH_PORT="$(env_get PDH_SERVER_PORT "$TARGET/.env" "$PDH_ENV")"; PDH_PORT="${PDH_PORT:-8090}"
[[ "$PDH_PORT" =~ ^[0-9]+$ ]] || PDH_PORT=8090
DB_PORT="$(env_get PDH_DATABASE_PORT "$TARGET/.env" "$PDH_ENV")"; DB_PORT="${DB_PORT:-5432}"
PDH_URL_GIVEN="$PDH_URL" NC_DOMAIN_GIVEN="$NC_DOMAIN"
[[ -n "$PDH_URL" ]] || PDH_URL="$(env_get PDH_PUBLIC_URL "$TARGET/.env" "$PDH_ENV")"
if [[ -z "$PDH_URL" ]]; then
  if [[ -n "$PDH_DOMAIN" ]]; then PDH_URL="http://$PDH_DOMAIN"; else PDH_URL="http://$(primary_ip):$PDH_PORT"; fi
fi
PDH_URL="${PDH_URL%/}"
[[ -n "$NC_DOMAIN" ]] || NC_DOMAIN="$(primary_ip)"
IN_CLUSTER=0
[[ -f /etc/pdh/ha/node.json ]] && IN_CLUSTER=1

# Am Proxy vorbei: immer der eigene Rechner mit allen Adressen und Namen. Ohne eigene
# NO_PROXY-Vorgabe zusaetzlich die internen Netze.
no_proxy_add() {
  local e
  for e in "$@"; do
    [[ -n "$e" ]] || continue
    [[ ",${NO_PROXY// /}," == *",$e,"* ]] || NO_PROXY="${NO_PROXY:+$NO_PROXY,}$e"
  done
}
url_host() { sed -E 's#^[a-z]+://##; s#[/:].*##' <<<"$1"; }
if [[ -n "$HTTP_PROXY$HTTPS_PROXY" ]]; then
  [[ -n "$NO_PROXY" ]] || NO_PROXY=".local,10.0.0.0/8,172.16.0.0/12,192.168.0.0/16"
  # shellcheck disable=SC2046
  no_proxy_add localhost 127.0.0.1 ::1 host.docker.internal $(hostname -I 2>/dev/null) "$(hostname 2>/dev/null)" \
    "$(url_host "$PDH_URL")" "$PDH_DOMAIN" "$NC_DOMAIN"
  export NO_PROXY no_proxy="$NO_PROXY"
fi

selected() {
  [[ " $SKIP " != *" $1 "* ]] || return 1
  [[ -z "${ONLY// }" || " $ONLY " == *" $1 "* || " ${DEPS:-} " == *" $1 "* ]]
}

# ── Bericht ──────────────────────────────────────────────────────────────
R_COMP=() R_NAME=() R_STATE=() R_DETAIL=()
# add BESTANDTEIL NAME STATUS ERKLAERUNG   (STATUS: OK FEHLT ALT STOPP OFFEN HINWEIS INFO)
add() { R_COMP+=("$1"); R_NAME+=("$2"); R_STATE+=("$3"); R_DETAIL+=("${4:-}"); }
comp_bad() {
  local i
  for i in "${!R_COMP[@]}"; do
    [[ "${R_COMP[$i]}" == "$1" ]] || continue
    case "${R_STATE[$i]}" in FEHLT|ALT|STOPP) return 0 ;; esac
  done
  return 1
}
any_bad() {
  local i
  for i in "${!R_STATE[@]}"; do
    case "${R_STATE[$i]}" in FEHLT|ALT|STOPP) return 0 ;; esac
  done
  return 1
}
any_open() { [[ " ${R_STATE[*]} " == *" OFFEN "* ]]; }
print_report() {
  local i state color text
  echo
  printf '%-12s %-34s %-12s %s\n' "Bestandteil" "Anforderung" "Stand" "Einzelheiten"
  printf '%s\n' "--------------------------------------------------------------------------------------------"
  for i in "${!R_COMP[@]}"; do
    state="${R_STATE[$i]}"
    case "$state" in
      OK) color=32 text="OK" ;;
      FEHLT) color=31 text="fehlt" ;;
      ALT) color=31 text="zu alt" ;;
      STOPP) color=31 text="laeuft nicht" ;;
      OFFEN) color=33 text="ungeprueft" ;;
      HINWEIS) color=33 text="Hinweis" ;;
      *) color=0 text="-" ;;
    esac
    if [[ -t 1 ]]; then
      printf '%-12s %-34s \033[%sm%-12s\033[0m %s\n' "${R_COMP[$i]}" "${R_NAME[$i]}" "$color" "$text" "${R_DETAIL[$i]}"
    else
      printf '%-12s %-34s %-12s %s\n' "${R_COMP[$i]}" "${R_NAME[$i]}" "$text" "${R_DETAIL[$i]}"
    fi
  done
  echo
}

# ── Pruefungen ───────────────────────────────────────────────────────────
check_machine() {
  add rechner "Betriebssystem" OK "$OS_NAME"
  if (( IS_ROOT )); then add rechner "Rechte" OK "root"
  else add rechner "Rechte" OFFEN "ohne root - Docker, Datenbank, Firewall nur eingeschraenkt pruefbar (sudo)"; fi
  local cpu ram disk virt
  cpu="$(nproc 2>/dev/null || echo 0)"
  if (( cpu >= 2 )); then add rechner "Prozessorkerne" OK "$cpu"; else add rechner "Prozessorkerne" HINWEIS "$cpu (empfohlen: 2 oder mehr)"; fi
  ram="$(awk '/^MemTotal/{printf "%d", $2/1024}' /proc/meminfo 2>/dev/null)"
  if (( ${ram:-0} >= 3800 )); then add rechner "Arbeitsspeicher" OK "${ram} MB"; else add rechner "Arbeitsspeicher" HINWEIS "${ram:-?} MB (empfohlen: mindestens 4 GB, mit allen Diensten 8 GB)"; fi
  disk="$(df -Pm / 2>/dev/null | awk 'NR==2 {printf "%d", $4/1024}')"
  if (( ${disk:-0} >= 20 )); then add rechner "Freier Platz auf /" OK "${disk} GB"; else add rechner "Freier Platz auf /" HINWEIS "${disk:-?} GB (empfohlen: mindestens 20 GB, mit Nextcloud-Daten mehr)"; fi
  virt="$(systemd-detect-virt 2>/dev/null)"
  add rechner "Virtualisierung" INFO "${virt:-none}"
  if [[ -d /run/systemd/system ]]; then add rechner "systemd" OK "laeuft"; else add rechner "systemd" HINWEIS "laeuft nicht - Dienste lassen sich nicht einrichten"; fi
  if [[ -n "$HTTPS_PROXY" ]]; then add rechner "Proxy" INFO "$(proxy_shown)"; else add rechner "Proxy" INFO "keiner (HTTP_PROXY/HTTPS_PROXY bzw. --proxy)"; fi
  (( IN_CLUSTER )) && add rechner "Verbund (pdh-ha)" HINWEIS "Server gehoert zu einem Verbund - hier wird nur geprueft"
}

BASE_PACKAGES="sudo curl ca-certificates openssl git rsync iproute2 python3 tzdata"
current_tz() {
  local t=""
  [[ -L /etc/localtime ]] && t="$(readlink -f /etc/localtime 2>/dev/null)" && t="${t#*zoneinfo/}"
  [[ -n "$t" ]] || t="$(cat /etc/timezone 2>/dev/null)"
  printf '%s' "${t:-UTC}"
}
check_system() {
  local p missing=""
  for p in $BASE_PACKAGES; do pkg_installed "$p" || missing="$missing $p"; done
  if [[ -z "$missing" ]]; then add system "Grundpakete" OK "$BASE_PACKAGES"
  else add system "Grundpakete" FEHLT "${missing# }"; fi
  local tz; tz="$(current_tz)"
  if [[ -n "$TZ_WANT" && "$tz" != "$TZ_WANT" ]]; then add system "Zeitzone" FEHLT "$tz -> $TZ_WANT"
  elif [[ -z "$TZ_WANT" && "$tz" =~ ^(Etc/)?(UTC|UCT|Universal|Zulu)$ ]]; then add system "Zeitzone" FEHLT "$tz -> Europe/Berlin (Schichten und Fristen)"
  else add system "Zeitzone" OK "$tz"; fi
}

ssh_ports() {
  local p=""
  if (( IS_ROOT )) && have sshd; then p="$(sshd -T 2>/dev/null | awk '$1=="port"{print $2}')"; fi
  [[ -n "$p" ]] || p="$(ss -ltnpH 2>/dev/null | awk '/"sshd"/{n=split($4,a,":"); print a[n]}')"
  [[ -n "$p" ]] || p=22
  printf '%s\n' "$p" | sort -un | tr '\n' ' '
}
fw_ports() { printf '%s' "$(ssh_ports) 80 443 $PDH_PORT $MQTT_PORTS" | tr ' ' '\n' | grep . | sort -un | tr '\n' ' '; }
# Zustand eines TCP-Ports in den ufw-Regeln ("ufw show added"):
# offen = fuer alle freigegeben, beschraenkt = nur fuer Teilnetz/Schnittstelle oder gesperrt,
# leer = keine Regel.
fw_state() { # Port Regeln
  awk -v p="$1" '
    function hit(spec,   n, a, i, r) {
      gsub(/\047/, "", spec)
      if (spec == "OpenSSH") return p == 22
      if (spec == "Nginx Full" || spec == "WWW Full") return p == 80 || p == 443
      if (spec == "Nginx HTTP" || spec == "WWW") return p == 80
      if (spec == "Nginx HTTPS" || spec == "WWW Secure") return p == 443
      if (spec ~ /\/udp$/) return 0
      sub(/\/tcp$/, "", spec)
      n = split(spec, a, ",")
      for (i = 1; i <= n; i++) {
        if (split(a[i], r, ":") == 2) { if (p+0 >= r[1]+0 && p+0 <= r[2]+0) return 1 }
        else if (a[i] == p) return 1
      }
      return 0
    }
    $1 != "ufw" { next }
    {
      line = $0; sub(/ comment .*/, "", line); n = split(line, t, " "); act = t[2]
      if (act != "allow" && act != "limit" && act != "deny" && act != "reject") next
      i = 3
      if (t[i] == "out") next
      if (t[i] == "in") i++
      if (t[i] == "log" || t[i] == "log-all") i++
      spec = ""; from = 0; iface = 0; udp = 0
      if (t[i] == "from" || t[i] == "to" || t[i] == "on" || t[i] == "proto") {
        for (j = i; j <= n; j++) {
          if (t[j] == "from" && t[j+1] != "any") from = 1
          if (t[j] == "on") iface = 1
          if (t[j] == "proto" && t[j+1] == "udp") udp = 1
          if (t[j] == "to" && (t[j+2] == "port" || t[j+2] == "app")) {
            spec = t[j+3]
            if (t[j+2] == "app") for (k = j + 4; k <= n && t[k] != "proto"; k++) spec = spec " " t[k]
          }
        }
      } else {
        spec = t[i]
        for (j = i + 1; j <= n; j++) spec = spec " " t[j]
      }
      if (udp) next
      # ohne Port: "alles aus diesem Teilnetz" zaehlt als Einschraenkung, eine reine Schnittstellen-Regel nicht
      if (spec == "") { if (from) limited = 1; next }
      if (!hit(spec)) next
      if ((act == "allow" || act == "limit") && !from && !iface) open = 1; else limited = 1
    }
    END { if (open) print "offen"; else if (limited) print "beschraenkt" }
  ' <<<"$2"
}
fw_rules() { ufw show added 2>/dev/null; }
fw_active() { have ufw && ufw status 2>/dev/null | grep -q '^Status: active'; }
# Ports, die jetzt von aussen erreichbar lauschen und nach dem Einschalten von ufw gesperrt sind
fw_blocked() {
  local rules="" want p out=""
  have ss || return 0
  have ufw && rules="$(fw_rules)"
  want=" $(fw_ports)"
  for p in $( { ss -ltnH 2>/dev/null | awk '{print $4 "/tcp"}'; ss -lunH 2>/dev/null | awk '{print $4 "/udp"}'; } |
    grep -Ev '^(127\.|\[::1\])|%lo:' | sed -E 's#^.*:([0-9]+)/(tcp|udp)$#\1/\2#' | sort -t/ -k1,1n -u); do
    case "$p" in
      68/udp|546/udp) continue ;;
      */tcp) [[ "$want" == *" ${p%/*} "* || -n "$(fw_state "${p%/*}" "$rules")" ]] && continue ;;
    esac
    out="$out $p"
  done
  printf '%s' "${out# }"
}
check_firewall() {
  if ! pkg_installed ufw; then
    if have firewall-cmd; then add firewall "Firewall" HINWEIS "firewalld vorhanden - Ports selbst freigeben: $(fw_ports)"
    else add firewall "Firewall (ufw)" FEHLT "nicht installiert (Ports: $(fw_ports))"; fi
    add firewall "MQTT-Ports ($MQTT_PORTS)" INFO "ohne ufw nicht gesperrt"
    return
  fi
  if (( ! IS_ROOT )); then add firewall "Firewall (ufw)" OFFEN "installiert - Regeln nur als root lesbar"; return; fi
  if ! fw_active; then
    add firewall "Firewall (ufw)" STOPP "ausgeschaltet (--ohne firewall, wenn das so bleiben soll)"
    return
  fi
  add firewall "Firewall (ufw)" OK "eingeschaltet"
  local rules p state missing="" mq="" limited=""
  rules="$(fw_rules)"
  for p in $(fw_ports); do
    state="$(fw_state "$p" "$rules")"
    if [[ "$state" == beschraenkt ]]; then limited="$limited $p"
    elif [[ -z "$state" ]]; then
      if [[ " $MQTT_PORTS " == *" $p "* ]]; then mq="$mq $p"; else missing="$missing $p"; fi
    fi
  done
  if [[ -z "$missing" ]]; then add firewall "Freigaben SSH/HTTP/HTTPS/PDH" OK ""
  else add firewall "Freigaben SSH/HTTP/HTTPS/PDH" FEHLT "Port(e)$missing"; fi
  if [[ -z "$mq" ]]; then add firewall "MQTT-Ports ($MQTT_PORTS)" OK "freigegeben"
  else add firewall "MQTT-Ports ($MQTT_PORTS)" FEHLT "gesperrt:$mq"; fi
  [[ -z "$limited" ]] || add firewall "Eingeschraenkte Freigaben" HINWEIS "Port(e)$limited nur eingeschraenkt oder gesperrt - bleibt so"
}

pg_major() {
  local v=""
  if have pg_lsclusters; then v="$(pg_lsclusters -h 2>/dev/null | awk '{print $1}' | sort -n | tail -n 1)"; fi
  [[ -n "$v" ]] || v="$(find /usr/lib/postgresql -mindepth 1 -maxdepth 1 -printf '%f\n' 2>/dev/null | sort -n | tail -n 1)"
  printf '%s' "$v"
}
psql_q() { (( IS_ROOT )) && have psql && id postgres >/dev/null 2>&1 && (cd / && runuser -u postgres -- psql -p "$DB_PORT" -XAtqc "$1" 2>/dev/null); }
db_local() { case "$(env_get PDH_DATABASE_HOST "$TARGET/.env" "$PDH_ENV")" in ""|localhost|127.0.0.1|::1) return 0 ;; *) return 1 ;; esac; }
go_version() {
  local g
  for g in "$(command -v go 2>/dev/null)" /usr/local/go/bin/go; do
    [[ -n "$g" && -x "$g" ]] || continue
    (cd / && HOME="${HOME:-/root}" GOTOOLCHAIN=local "$g" env GOVERSION 2>/dev/null) | sed 's/^go//'
    return
  done
}
# Der Einrichtungsassistent startet nur ohne Benutzer. Migration 261 legt aber den
# Bildschirmschoner-Benutzer als normalen Benutzer an: dann gibt es nichts zum Anmelden.
SAVER_ONLY=0
check_first_admin() {
  local db q counts all real
  db="$(env_get PDH_DATABASE_NAME "$TARGET/.env" "$PDH_ENV")"
  q="SELECT count(*) || ' ' || count(*) FILTER (WHERE email NOT LIKE '%@schoner.invalid') FROM users WHERE NOT is_bot"
  (( IS_ROOT )) && have psql && id postgres >/dev/null 2>&1 || return 0
  counts="$(cd / && runuser -u postgres -- psql -p "$DB_PORT" -d "${db:-pdh}" -XAtqc "$q" 2>/dev/null)" || return 0
  all="${counts%% *}"; real="${counts##* }"
  SAVER_ONLY=0
  if [[ "$all" == 0 ]]; then add pdh "Erster Administrator" INFO "noch keiner - im Browser unter /setup anlegen"
  elif [[ "$real" == 0 ]]; then
    SAVER_ONLY=1
    add pdh "Erster Administrator" HINWEIS "keiner, und /setup startet nicht - Befehle siehe unten"
  fi
}
env_dropin_ok() { [[ " $(systemctl show -p EnvironmentFiles --value pdh 2>/dev/null | tr '\n' ' ') " == *" $PDH_ENV "* ]]; }
check_pdh() {
  local v g state
  state="$(pdh_state)"
  # PostgreSQL
  if ! db_local; then add pdh "PostgreSQL" INFO "Datenbank auf einem anderen Rechner"
  else
    v="$(pg_major)"
    if [[ -z "$v" ]]; then add pdh "PostgreSQL" FEHLT "nicht installiert"
    elif ! ver_ge "$v" 14; then add pdh "PostgreSQL" ALT "Version $v (mindestens 14) - Umstellung von Hand"
    elif have pg_isready && ! pg_isready -q -h 127.0.0.1 -p "$DB_PORT"; then add pdh "PostgreSQL" STOPP "Version $v antwortet nicht auf Port $DB_PORT"
    else add pdh "PostgreSQL" OK "Version $v"; fi
  fi
  g="$(go_version)"
  if [[ -z "$g" ]]; then add pdh "Go" FEHLT "nicht installiert"
  elif ! ver_ge "$g" 1.21; then add pdh "Go" ALT "$g (mindestens 1.21, laedt dann selbst nach)"
  else add pdh "Go" OK "$g"; fi

  if ! unit_exists pdh.service; then add pdh "PDH-Dienst" FEHLT "pdh.service fehlt (Ziel: $TARGET)"
  elif [[ ! -x "$TARGET/bin/pdh" ]]; then add pdh "PDH-Dienst" FEHLT "$TARGET/bin/pdh fehlt"
  elif ! svc_active pdh; then add pdh "PDH-Dienst" STOPP "systemctl status pdh"
  elif [[ "$state" == aus ]]; then add pdh "PDH-Dienst" STOPP "antwortet nicht auf Port $PDH_PORT"
  elif [[ "$state" == setup-db* ]]; then add pdh "PDH-Dienst" STOPP "erreicht seine Datenbank nicht - PostgreSQL und Zugang in $TARGET/.env pruefen (journalctl -u pdh -n 50)"
  elif [[ "$state" == setup* ]]; then
    add pdh "PDH-Dienst" OK "Port $PDH_PORT, wartet auf die Einrichtung im Browser (/setup), $TARGET"
    add pdh "Erster Administrator" INFO "noch keiner - im Browser unter /setup anlegen"
  elif [[ "$state" != ok ]]; then add pdh "PDH-Dienst" STOPP "/health meldet einen Fehler (journalctl -u pdh -n 50)"
  else
    local h
    h="$(curl -sS --noproxy '*' --max-time 6 "http://127.0.0.1:$PDH_PORT/health" 2>/dev/null | sed -nE 's/.*"version":"([^"]*)".*/\1/p')"
    add pdh "PDH-Dienst" OK "Port $PDH_PORT${h:+, Version $h}, $TARGET"
    if db_local; then check_first_admin; fi
  fi
  if [[ -e "$PDH_ENV" ]] && unit_exists pdh.service && ! env_dropin_ok; then
    add pdh "Dienst liest $PDH_ENV" FEHLT "systemd-Ergaenzung fehlt"
  elif unit_exists pdh.service && env_dropin_ok; then
    add pdh "Dienst liest $PDH_ENV" OK ""
  else
    add pdh "Dienst liest $PDH_ENV" FEHLT "wird mit eingerichtet"
  fi

  if ! unit_exists pdh-update-agent.service; then add pdh "Update-Agent" FEHLT "pdh-update-agent.service fehlt"
  elif ! svc_active pdh-update-agent; then add pdh "Update-Agent" STOPP "systemctl status pdh-update-agent"
  else add pdh "Update-Agent" OK "laeuft"; fi

  if [[ -n "$(env_get PDH_NEUSTART_OFFEN "$SECRETS")" ]]; then
    if [[ "$state" == setup* ]]; then
      add pdh "Neustart nach Einbindung" HINWEIS "nach der Einrichtung im Browser denselben Aufruf wiederholen"
    else add pdh "Neustart nach Einbindung" FEHLT "steht noch aus"; fi
  fi

  if [[ -x "$TARGET/bin/pdh" ]]; then :
  elif [[ -e "$SCRIPT_REPO/.git" ]]; then add pdh "Quelltext" OK "$SCRIPT_REPO"
  else add pdh "Quelltext" HINWEIS "$SCRIPT_REPO ist kein Git-Ordner - bitte den ganzen Ordner samt .git kopieren"; fi
}

nginx_pdh_taken() {
  local f
  for f in /etc/nginx/sites-available/pdh /etc/nginx/sites-enabled/pdh; do
    [[ ! -e "$f" && ! -L "$f" ]] || return 0
  done
  return 1
}
check_nginx() {
  if ! pkg_installed nginx && ! have nginx; then add nginx "nginx" FEHLT "nicht installiert"
  elif ! svc_active nginx; then add nginx "nginx" STOPP "systemctl status nginx"
  else add nginx "nginx" OK "$(nginx -v 2>&1 | sed 's/.*nginx\///')"; fi
  if [[ -n "$PDH_DOMAIN" ]]; then
    if grep -RqsE "server_name[^;]*[[:space:]]${PDH_DOMAIN//./\\.}([[:space:];]|$)" /etc/nginx/sites-enabled /etc/nginx/conf.d 2>/dev/null; then
      add nginx "Seite fuer $PDH_DOMAIN" OK ""
    elif nginx_pdh_taken; then add nginx "Seite fuer $PDH_DOMAIN" FEHLT "sites-*/pdh gibt es schon - Namen dort von Hand eintragen"
    else add nginx "Seite fuer $PDH_DOMAIN" FEHLT "Weiterleitung auf Port $PDH_PORT"; fi
  fi
}

check_docker() {
  if ! have docker; then add docker "Docker" FEHLT "nicht installiert"; return; fi
  if (( ! IS_ROOT )) && ! docker info >/dev/null 2>&1; then add docker "Docker" OFFEN "installiert - Zustand nur als root pruefbar"; return; fi
  if ! docker_ok; then add docker "Docker" STOPP "systemctl status docker"; return; fi
  add docker "Docker" OK "$(docker version --format '{{.Server.Version}}' 2>/dev/null)"
  if docker compose version >/dev/null 2>&1; then add docker "docker compose" OK "$(docker compose version --short 2>/dev/null)"
  else add docker "docker compose" FEHLT "Erweiterung fehlt"; fi
  if docker_needs_proxy; then add docker "Docker-Proxy" FEHLT "Docker ist ohne Proxy eingerichtet - Images laden nicht"; fi
}
docker_needs_proxy() {
  (( ! PDH_INET_PROXY )) || return 1 # Docker übernimmt ihn mit dem Häkchen auf der Seite „Internetzugang“
  [[ -n "$HTTPS_PROXY" && ! -e /etc/systemd/system/docker.service.d/40-pdh-proxy.conf ]] || return 1
  ! systemctl show -p Environment --value docker 2>/dev/null | grep -qi 'proxy=' && ! grep -qs '"proxies"' /etc/docker/daemon.json
}

# pdh.env bzw. .env zeigt auf den Dienst?
linked() {
  local v
  v="$(env_get "$1" "$TARGET/.env" "$PDH_ENV")"
  [[ -n "$v" ]]
}
check_link() { # Bestandteil Schluessel
  if (( ! IS_ROOT )) && [[ -e "$PDH_ENV" && ! -r "$PDH_ENV" ]]; then add "$1" "im PDH eingebunden" OFFEN "$PDH_ENV nur als root lesbar"
  elif linked "$2"; then add "$1" "im PDH eingebunden" OK "$2"
  else add "$1" "im PDH eingebunden" FEHLT "$2 in $PDH_ENV"; fi
}

grafana_port() {
  local p
  p="$(env_get GF_SERVER_HTTP_PORT /etc/pdh/grafana.env)"
  [[ -n "$p" ]] || p="$(url_port "$(env_get PDH_GRAFANA_INTERNAL_URL "$TARGET/.env" "$PDH_ENV")")"
  printf '%s' "${p:-3000}"
}
local_url() { [[ "$1" =~ ^https?://(127\.0\.0\.1|localhost|\[::1\])([:/]|$) ]]; }
check_grafana() {
  local st p; p="$(grafana_port)"; st="$(container_state pdh-grafana)"
  if [[ "$st" == running ]] && http_ok "http://127.0.0.1:$p/grafana/api/health"; then add grafana "Grafana" OK "Container pdh-grafana, Port $p"
  elif [[ -n "$st" ]]; then add grafana "Grafana" STOPP "Container pdh-grafana: $st, Port $p"
  elif unit_exists grafana-server.service; then
    if ! svc_active grafana-server; then add grafana "Grafana" STOPP "Paket grafana-server"
    elif linked PDH_GRAFANA_INTERNAL_URL; then add grafana "Grafana" OK "Paket grafana-server"
    else add grafana "Grafana" HINWEIS "Paket grafana-server bleibt - PDH_GRAFANA_INTERNAL_URL von Hand in $PDH_ENV eintragen"; fi
    return
  elif ! docker_ok && (( ! IS_ROOT )) && have docker; then add grafana "Grafana" OFFEN "nur als root pruefbar"; return
  else
    local url; url="$(env_get PDH_GRAFANA_INTERNAL_URL "$TARGET/.env" "$PDH_ENV")"
    if [[ -n "$url" ]] && ! local_url "$url"; then add grafana "Grafana" HINWEIS "auf einem anderen Rechner ($url) - bleibt"
    else add grafana "Grafana" FEHLT "Container pdh-grafana"; fi
    return
  fi
  check_link grafana PDH_GRAFANA_INTERNAL_URL
}

nc_installed() { [[ -f "$NC_DIR/config/config.php" ]] && grep -Eq "'installed'[[:space:]]*=>[[:space:]]*true" "$NC_DIR/config/config.php"; }
php_fpm_unit() {
  local d v=""
  for d in /etc/php/*/fpm; do [[ -d "$d" ]] && v="$(basename "$(dirname "$d")")"; done
  [[ -n "$v" ]] && printf 'php%s-fpm' "$v"
}
check_nextcloud() {
  local fpm phpv
  if (( ! IS_ROOT )) && [[ -d "$NC_DIR/config" && ! -r "$NC_DIR/config/config.php" ]]; then add nextcloud "Nextcloud" OFFEN "nur als root pruefbar"; return; fi
  fpm="$(php_fpm_unit)"
  # "begonnen": eine Einrichtung durch dieses Skript wurde abgebrochen und wird fortgesetzt
  if [[ "$(env_get PDH_NEXTCLOUD_STAND "$SECRETS")" == begonnen ]]; then
    add nextcloud "Nextcloud" FEHLT "Einrichtung abgebrochen - wird mit --installieren fortgesetzt"; return
  fi
  if [[ -f "$NC_DIR/config/config.php" ]] && ! nc_installed; then
    add nextcloud "Nextcloud" STOPP "unvollstaendige Einrichtung in $NC_DIR - bitte von Hand ansehen"; return
  fi
  if ! nc_installed; then
    add nextcloud "Nextcloud" FEHLT "nicht installiert ($NC_DIR)"
    [[ -n "$fpm" ]] || add nextcloud "PHP-FPM" FEHLT "nicht installiert"
    pkg_installed redis-server || add nextcloud "Redis" FEHLT "nicht installiert"
    return
  fi
  if [[ -n "$NC_DOMAIN_GIVEN" ]] && ! grep -Fq "'$NC_DOMAIN_GIVEN'" "$NC_DIR/config/config.php"; then
    add nextcloud "Name $NC_DOMAIN_GIVEN" HINWEIS "nicht in trusted_domains - bleibt so (siehe 'Von Hand bleibt')"
  fi
  add nextcloud "Nextcloud" OK "$(sed -nE "s/.*'version'[[:space:]]*=>[[:space:]]*'([^']*)'.*/Version \1/p" "$NC_DIR/config/config.php" | head -n 1)"
  if [[ -z "$fpm" ]]; then add nextcloud "PHP-FPM" FEHLT "nicht installiert"
  else
    phpv="${fpm#php}"; phpv="${phpv%-fpm}"
    if ! ver_ge "$phpv" 8.2; then add nextcloud "PHP-FPM" ALT "$phpv (mindestens 8.2) - Umstellung von Hand"
    elif ! svc_active "$fpm"; then add nextcloud "PHP-FPM" STOPP "$fpm"
    else add nextcloud "PHP-FPM" OK "$phpv"; fi
  fi
  if ! pkg_installed redis-server; then add nextcloud "Redis" HINWEIS "nicht installiert"
  elif ! svc_active redis-server; then add nextcloud "Redis" STOPP "redis-server"
  else add nextcloud "Redis" OK "laeuft"; fi
  [[ -f /etc/cron.d/nextcloud ]] || add nextcloud "Hintergrundauftrag" HINWEIS "/etc/cron.d/nextcloud fehlt"
}

# Adresse eines Verwaltungsdienstes: veroeffentlichter Port, Eintrag im PDH, sonst Container-Einstellung
admin_port() { # Container innerer-Port Env-Schluessel Container-Variable Standard
  local p
  p="$(container_port "$1" "$2")"
  [[ -n "$p" ]] || p="$(container_env "$1" "$4")"
  [[ -n "$p" ]] || p="$(url_port "$(env_get "$3" "$TARGET/.env" "$PDH_ENV")")"
  [[ -n "$p" ]] || p="$(env_get "$4" "$ADMIN_DIR/.env")"
  printf '%s' "${p:-$5}"
}
check_admin_tool() { # Bestandteil Container innen Env Variable Standard Pfad
  local comp="$1" name="$2" st p
  if (( ! IS_ROOT )) && have docker && ! docker info >/dev/null 2>&1; then add "$comp" "$comp" OFFEN "nur als root pruefbar"; return; fi
  st="$(container_state "$name")"
  if [[ -z "$st" ]]; then add "$comp" "$comp" FEHLT "Container $name"; return; fi
  p="$(admin_port "$name" "$3" "$4" "$5" "$6")"
  if [[ "$st" == running ]] && http_ok "http://127.0.0.1:$p$7"; then add "$comp" "$comp" OK "Container $name, Port $p"
  else add "$comp" "$comp" STOPP "Container $name: $st, Port $p"; fi
  check_link "$comp" "$4"
}
check_n8n() {
  check_admin_tool n8n pdh-admin-n8n 5678 PDH_N8N_INTERNAL_URL N8N_PORT 5678 /healthz
  local u; u="$(env_get PDH_URL "$ADMIN_DIR/.env")"
  if [[ -n "$PDH_URL_GIVEN" && -n "$u" && "$u" != "$PDH_URL_GIVEN" ]]; then
    add n8n "Adresse $PDH_URL_GIVEN" HINWEIS "n8n nutzt noch $u - bleibt so (siehe 'Von Hand bleibt')"
  fi
}
check_pgadmin() { check_admin_tool pgadmin pdh-admin-pgadmin 80 PDH_PGADMIN_INTERNAL_URL PGADMIN_LISTEN_PORT 8444 /misc/ping; }

# schon vorhandener code-server (alter Stack oder eigener Dienst) auf den ueblichen Ports
foreign_codeserver_port() {
  local p
  for p in 8443 8444 8080 8081; do
    if port_listen "$p" && curl -fsS --noproxy '*' --max-time 3 "http://127.0.0.1:$p/healthz" 2>/dev/null | grep -q '"status"'; then
      printf '%s' "$p"; return 0
    fi
  done
  return 1
}
check_code_server() {
  local st p url
  st="$(container_state pdh-codeserver)"
  url="$(env_get PDH_CODESERVER_INTERNAL_URL "$TARGET/.env" "$PDH_ENV")"
  p="$(url_port "$url")"
  if [[ -n "$url" ]] && http_ok "${url}/healthz"; then add code-server "code-server" OK "$url"
  elif [[ -n "$st" ]]; then
    if [[ "$st" == running && -z "$url" ]]; then add code-server "code-server" FEHLT "Container pdh-codeserver laeuft, aber nicht im PDH eingebunden"
    else add code-server "code-server" STOPP "Container pdh-codeserver: $st${p:+, Port $p}"; fi
  elif (( ! IS_ROOT )) && have docker && ! docker info >/dev/null 2>&1; then add code-server "code-server" OFFEN "nur als root pruefbar"
  elif [[ -n "$url" ]] && { ! local_url "$url" || { [[ -n "$p" ]] && port_listen "$p"; }; }; then
    add code-server "code-server" HINWEIS "$url ist eingetragen und antwortet nicht - Eintrag bleibt, bitte ansehen"
  elif p="$(foreign_codeserver_port)"; then add code-server "code-server" FEHLT "laeuft auf Port $p, aber nicht im PDH eingebunden"
  else add code-server "code-server" FEHLT "Container pdh-codeserver"; fi
}

esphome_wanted() { tr -d '[:space:]' < "$SCRIPT_REPO/scripts/esphome.version" 2>/dev/null; }
check_esphome() {
  local want have_v
  want="$(esphome_wanted)"
  if [[ ! -x /opt/pdh-esphome/bin/esphome ]]; then add esphome "ESPHome" FEHLT "Python-Umgebung /opt/pdh-esphome (Version $want)"; return; fi
  have_v="$(/opt/pdh-esphome/bin/esphome version 2>/dev/null | sed -n 's/^Version: *//p' | tail -n 1)"
  if [[ -z "$have_v" ]]; then add esphome "ESPHome" STOPP "esphome startet nicht"
  elif ! ver_ge "$have_v" "$want"; then add esphome "ESPHome" ALT "$have_v (mindestens $want)"
  else add esphome "ESPHome" OK "$have_v"; fi
}

check_ports() {
  local p proc
  have ss || { add ports "Belegte Ports" INFO "ss fehlt (iproute2)"; return; }
  for p in 80 443 "$PDH_PORT" 8091 "$DB_PORT" 3000 5678 8443 8444 6379 $MQTT_PORTS; do
    port_listen "$p" || continue
    proc="$(port_proc "$p")"
    add ports "Port $p belegt" INFO "${proc:-Programm nur als root sichtbar}"
  done
  if port_listen 80 && ! svc_active nginx && selected nginx; then
    proc="$(port_proc 80)"
    add ports "Port 80" HINWEIS "belegt von ${proc:-?} - nginx braucht Port 80"
  fi
}

check_not_included() {
  local s
  for s in Elasticsearch Gitea Ollama Samba Tailscale cloudflared; do
    add offen "$s" INFO "nicht Teil dieses Skripts (noch offen)"
  done
}

# ── Quellen im Internet ──────────────────────────────────────────────────
apt_mirror() {
  local u
  u="$(sed -nE 's/^URIs:[[:space:]]*([^[:space:]]+).*/\1/p' /etc/apt/sources.list.d/*.sources 2>/dev/null | head -n 1)"
  [[ -n "$u" ]] || u="$(sed -nE 's/^deb[[:space:]]+(\[[^]]*\][[:space:]]+)?(https?:[^[:space:]]+).*/\2/p' /etc/apt/sources.list /etc/apt/sources.list.d/*.list 2>/dev/null | head -n 1)"
  if [[ -z "$u" || "$u" != http* ]]; then
    if [[ "$OS_ID" == ubuntu ]]; then u="http://archive.ubuntu.com/ubuntu/"; else u="http://deb.debian.org/debian/"; fi
  fi
  printf '%s' "$u"
}
# ohne curl (leeres System): Verbindung bzw. Proxy-CONNECT ueber /dev/tcp
tcp_reach() {
  local url="$1" proxy="$2" hostport host port ph pp auth=""
  hostport="${url#*://}"; hostport="${hostport%%/*}"
  host="${hostport%%:*}"
  if [[ "$hostport" == *:* ]]; then port="${hostport##*:}"; elif [[ "$url" == https:* ]]; then port=443; else port=80; fi
  if [[ -z "$proxy" ]]; then
    # shellcheck disable=SC2016
    timeout 8 bash -c 'exec 3<>"/dev/tcp/$1/$2"' _ "$host" "$port" 2>/dev/null
    return
  fi
  proxy="${proxy#*://}"; proxy="${proxy%/}"
  if [[ "$proxy" == *@* ]]; then auth="$(printf '%s' "${proxy%@*}" | base64 | tr -d '\n')"; proxy="${proxy##*@}"; fi
  ph="${proxy%%:*}"; pp="${proxy##*:}"; [[ "$proxy" == *:* ]] || pp=80
  # shellcheck disable=SC2016
  PDH_AUTH="$auth" timeout 10 bash -c '
    exec 3<>"/dev/tcp/$1/$2" || exit 1
    printf "CONNECT %s:%s HTTP/1.1\r\nHost: %s:%s\r\n" "$3" "$4" "$3" "$4" >&3
    [ -z "$PDH_AUTH" ] || printf "Proxy-Authorization: Basic %s\r\n" "$PDH_AUTH" >&3
    printf "\r\n" >&3
    IFS= read -r line <&3
    case "$line" in *" 200"*) exit 0 ;; *) exit 1 ;; esac' _ "$ph" "$pp" "$host" "$port" 2>/dev/null
}
reach() {
  local url="$1" proxy=""
  [[ "$url" == https:* ]] && proxy="$HTTPS_PROXY"
  [[ "$url" == http:* ]] && proxy="$HTTP_PROXY"
  if ! have curl; then tcp_reach "$url" "$proxy"; return; fi
  local code
  code="$(curl -sS -o /dev/null -w '%{http_code}' --max-time 10 "$url" 2>/dev/null)" || return 1
  # 407: der Proxy verlangt eine Anmeldung; bei http (apt) heisst 403/50x, dass er ablehnt
  [[ "$code" != 000 && "$code" != 407 ]] || return 1
  [[ "$url" != http:* || ! "$code" =~ ^(403|502|503|504)$ ]]
}
check_sources() {
  local entry url users u needed
  local -a list=(
    "$(apt_mirror)|system firewall pdh nginx docker nextcloud esphome"
    "https://proxy.golang.org/|pdh"
    "https://sum.golang.org/|pdh"
    "https://registry-1.docker.io/v2/|grafana n8n pgadmin code-server"
    "https://auth.docker.io/|grafana n8n pgadmin code-server"
    "https://production.cloudflare.docker.com/|grafana n8n pgadmin code-server"
    "https://download.nextcloud.com/|nextcloud"
    "https://apps.nextcloud.com/|nextcloud"
    "https://pypi.org/simple/esphome/|esphome"
    "https://files.pythonhosted.org/|esphome"
    "https://github.com/|updates"
  )
  for entry in "${list[@]}"; do
    url="${entry%%|*}"; users="${entry#*|}"
    needed=0
    local any_selected=0
    for u in $users; do
      [[ "$u" == updates ]] && { any_selected=1; continue; }
      selected "$u" || continue
      any_selected=1
      comp_bad "$u" && needed=1
    done
    (( any_selected )) || continue
    local probe="$url"
    # manche Spiegel liefern fuer den Ordner selbst 403: die Release-Datei abfragen
    [[ "$url" != "$(apt_mirror)" || -z "${VERSION_CODENAME:-}" ]] || probe="${url%/}/dists/$VERSION_CODENAME/Release"
    if reach "$probe"; then add quellen "$url" OK "fuer: $users"
    elif (( needed )); then add quellen "$url" FEHLT "nicht erreichbar (gebraucht fuer: $users) - Netz oder Proxy pruefen"
    else add quellen "$url" HINWEIS "nicht erreichbar (zurzeit nicht noetig; fuer: $users)"; fi
  done
}

run_checks() {
  R_COMP=() R_NAME=() R_STATE=() R_DETAIL=()
  check_machine
  local c
  for c in $ALL_COMPONENTS; do
    selected "$c" || continue
    "check_${c//-/_}"
  done
  check_ports
  check_sources
  check_not_included
}

# Voraussetzungen, die bei --nur fehlen, dazunehmen
DEPS=""
add_deps() {
  [[ -n "${ONLY// }" ]] || return 0
  local c d wanted
  for c in $ONLY; do
    case "$c" in
      grafana|n8n|pgadmin|code-server) wanted="system pdh docker" ;;
      esphome) wanted="system pdh" ;;
      nextcloud) wanted="system nginx" ;;
      pdh|nginx|docker|firewall) wanted="system" ;;
      *) wanted="" ;;
    esac
    for d in $wanted; do
      [[ " $ONLY " == *" $d "* || " $SKIP " == *" $d "* ]] || DEPS="$DEPS $d"
    done
  done
}

plan_components() {
  local c
  for c in $ALL_COMPONENTS; do
    selected "$c" || continue
    comp_bad "$c" && printf '%s ' "$c"
  done
}
firewall_plan() {
  local rules="" p add_list="" blocked
  have ufw && rules="$(fw_rules)"
  for p in $(fw_ports); do [[ -n "$(fw_state "$p" "$rules")" ]] || add_list="$add_list $p"; done
  echo "ufw installieren/einschalten, neu freigegeben:${add_list:- nichts} (vorhandene Regeln bleiben)"
  fw_active && return 0
  blocked="$(fw_blocked)"
  [[ -z "$blocked" ]] || echo "                 ACHTUNG: nach dem Einschalten von aussen gesperrt (lauschen jetzt): $blocked (sonst --ohne firewall)"
}
plan_text() {
  case "$1" in
    system) echo "Grundpakete nachinstallieren, Zeitzone setzen" ;;
    firewall) firewall_plan ;;
    pdh) echo "PostgreSQL, Go, PDH nach $TARGET, Dienst pdh und Update-Agent (nur Fehlendes)" ;;
    nginx) echo "nginx installieren/starten${PDH_DOMAIN:+, Seite fuer $PDH_DOMAIN anlegen}" ;;
    docker)
      if have docker && docker_needs_proxy; then echo "Proxy fuer Docker eintragen und Docker neu starten (laufende Container kurz unterbrochen)"
      else echo "Docker samt compose installieren/starten"; fi ;;
    grafana) echo "Grafana (Container pdh-grafana) einrichten und im PDH eintragen" ;;
    nextcloud)
      echo "Nextcloud unter $NC_DOMAIN (Daten: $NC_DATA) mit PHP, Redis, nginx bzw. Dienste starten"
      nc_installed || echo "                 passt die php.ini der benutzten PHP-Version an (Kopie bleibt daneben); nur die unveraenderte nginx-Standardseite wird abgeschaltet" ;;
    n8n) echo "n8n (Container pdh-admin-n8n, $N8N_IMAGE) unter $PDH_URL/n8n/" ;;
    pgadmin) echo "pgAdmin (Container pdh-admin-pgadmin, $PGADMIN_IMAGE) unter $PDH_URL/pgadmin/" ;;
    code-server) echo "code-server (Container pdh-codeserver, wird gebaut) unter $PDH_URL/code/" ;;
    esphome) echo "ESPHome $(esphome_wanted) in /opt/pdh-esphome" ;;
  esac
}

# ══ Installation ═════════════════════════════════════════════════════════
random_secret() { openssl rand -hex 24; }
apt_get() { apt-get -o DPkg::Lock::Timeout=600 "$@"; }
APT_UPDATED_FILE=""
apt_install() {
  local p missing=()
  for p in "$@"; do pkg_installed "$p" || missing+=("$p"); done
  (( ${#missing[@]} )) || return 0
  if [[ ! -e "$APT_UPDATED_FILE" ]]; then apt_get update -qq; : >"$APT_UPDATED_FILE"; fi
  apt_get install -y -qq "${missing[@]}"
}
set_kv() { # Datei Schluessel Wert
  mkdir -p "$(dirname "$1")"
  [[ -e "$1" ]] || (umask 077; : >"$1")
  sed -i "/^$2=/d" "$1"
  printf '%s=%s\n' "$2" "$3" >>"$1"
  chmod 600 "$1"
}
# Geheimnis aus der Datei lesen oder neu erzeugen (nie ausgeben)
secret() { # Schluessel
  local v
  v="$(env_get "$1" "$SECRETS")"
  if [[ -z "$v" ]]; then
    v="$(random_secret)"
    set_kv "$SECRETS" "$1" "$v"
  fi
  printf '%s' "$v"
}
wait_for() { # Sekunden Befehl...
  local n="$1" i; shift
  for ((i = 0; i < n; i += 2)); do
    "$@" && return 0
    sleep 2
  done
  return 1
}

setup_proxy() {
  [[ -n "$HTTPS_PROXY" ]] && (( ! PDH_INET_PROXY )) || return 0
  if [[ -z "$(apt-config dump Acquire::http::Proxy Acquire::https::Proxy 2>/dev/null | sed -n 's/.*"\(..*\)";/\1/p')" ]]; then
    log "Proxy fuer apt eintragen (/etc/apt/apt.conf.d/95pdh-proxy)"
    (umask 077; printf 'Acquire::http::Proxy "%s";\nAcquire::https::Proxy "%s";\n' "$HTTP_PROXY" "$HTTPS_PROXY" >/etc/apt/apt.conf.d/95pdh-proxy)
  fi
}
# Die Adresse (ggf. mit Kennwort) steht in einer Datei nur fuer root: Environment= in der
# Unit koennte jeder Benutzer mit "systemctl show" lesen, und "%" waere dort ein Platzhalter.
PROXY_ENV="/etc/pdh/proxy.env"
env_quote() { local v="${1//\\/\\\\}"; printf '%s' "${v//\"/\\\"}"; }
proxy_dropin() { # Dienst
  [[ -n "$HTTPS_PROXY" ]] || return 0
  if (( PDH_INET_PROXY )); then # dieselbe Datei, die pdh-internet anlegt: „Proxy entfernen“ nimmt sie wieder mit
    local own="/etc/systemd/system/$1.service.d/46-pdh-internet-proxy.conf"
    [[ ! -e "$own" ]] || return 0
    mkdir -p "$(dirname "$own")"
    printf '%s\n[Service]\nEnvironmentFile=-%s\n' "$(head -n1 "$PDH_INET_ENV")" "$PDH_INET_ENV" >"$own"
    systemctl daemon-reload
    return 0
  fi
  local f="/etc/systemd/system/$1.service.d/40-pdh-proxy.conf"
  [[ -e "$f" ]] && return 0
  mkdir -p "$(dirname "$f")" "$(dirname "$PROXY_ENV")"
  [[ -e "$PROXY_ENV" ]] || (umask 077; printf 'HTTP_PROXY="%s"\nHTTPS_PROXY="%s"\nNO_PROXY="%s"\n' \
    "$(env_quote "$HTTP_PROXY")" "$(env_quote "$HTTPS_PROXY")" "$(env_quote "$NO_PROXY")" >"$PROXY_ENV")
  printf '[Service]\nEnvironmentFile=-%s\n' "$PROXY_ENV" >"$f"
  systemctl daemon-reload
}
# PDH muss neue Eintraege noch lesen: bleibt vermerkt, bis der Neustart gelungen ist
mark_restart() { set_kv "$SECRETS" PDH_NEUSTART_OFFEN 1; }
# >>> unterskripte
# Skript, das am Ende das PDH neu startet: Waehrend der Einrichtung im Browser wird der
# Neustart nur vermerkt (finish_restart entscheidet am Schluss).
run_linking() { # Skript [Argumente]
  if pdh_in_setup; then
    mark_restart
    PDH_OHNE_NEUSTART=1 bash "$@"
  else bash "$@"; fi
}
# <<< unterskripte

inst_system() {
  # shellcheck disable=SC2086
  apt_install $BASE_PACKAGES
  local tz want
  tz="$(current_tz)"; want="$TZ_WANT"
  [[ -z "$want" && "$tz" =~ ^(Etc/)?(UTC|UCT|Universal|Zulu)$ ]] && want="Europe/Berlin"
  if [[ -n "$want" && "$want" != "$tz" ]]; then
    [[ -f "/usr/share/zoneinfo/$want" ]] || { warn "Zeitzone $want unbekannt."; return 1; }
    log "Zeitzone $want"
    timedatectl set-timezone "$want" 2>/dev/null || { ln -sfn "/usr/share/zoneinfo/$want" /etc/localtime; echo "$want" >/etc/timezone; }
  fi
}

inst_firewall() {
  apt_install ufw iproute2
  local p rules added=""
  rules="$(fw_rules)"
  for p in $(fw_ports); do
    [[ -z "$(fw_state "$p" "$rules")" ]] || continue
    ufw allow "$p/tcp" >/dev/null
    added="$added $p"
  done
  ufw --force enable >/dev/null
  log "Firewall eingeschaltet, neu freigegeben:${added:- nichts}"
}

ensure_repo() {
  if [[ -e "$TARGET/.git" ]]; then return 0; fi
  [[ -e "$SCRIPT_REPO/.git" ]] || { warn "$SCRIPT_REPO ist kein Git-Ordner - den PDH-Ordner samt .git kopieren."; return 1; }
  if [[ -e "$TARGET" && -n "$(ls -A "$TARGET" 2>/dev/null)" ]]; then
    warn "$TARGET existiert und ist kein PDH-Git-Ordner - nichts geaendert (--ziel angeben)."
    return 1
  fi
  log "PDH-Quelltext von $SCRIPT_REPO nach $TARGET kopieren"
  # der Quellordner gehoert meist einem anderen Benutzer: nur fuer diesen Aufruf erlauben
  # (git liest safe.directory fuer die Quelle nur aus einer Einstellungsdatei)
  local gitcfg rc=0
  gitcfg="$(mktemp)"
  printf '[safe]\n\tdirectory = *\n' >"$gitcfg"
  GIT_CONFIG_GLOBAL="$gitcfg" git -c core.autocrlf=false clone -q --no-hardlinks "$SCRIPT_REPO" "$TARGET" || rc=$?
  rm -f "$gitcfg"
  (( rc == 0 )) || return 1
  git -c safe.directory="$TARGET" -C "$TARGET" checkout -q -B main
  # Updates kommen spaeter von GitHub (install_update.sh prueft diese Adresse)
  git -c safe.directory="$TARGET" -C "$TARGET" remote set-url origin https://github.com/strobobaer/pdh-server.git
}

inst_pdh() {
  apt_install openssl git rsync iproute2 curl
  export GOTOOLCHAIN=auto
  local new=0
  { unit_exists pdh.service && [[ -f "$TARGET/.env" ]]; } || new=1
  if (( new )); then
    ensure_repo || return 1
    if [[ ! -f "$TARGET/.env" ]] && db_local && have psql; then
      pg_isready -q -h 127.0.0.1 -p "$DB_PORT" || systemctl start postgresql || return 1
      if [[ "$(psql_q "SELECT 1 FROM pg_roles WHERE rolname='pdh' UNION SELECT 1 FROM pg_database WHERE datname='pdh' LIMIT 1")" == 1 ]]; then
        warn "Datenbank oder Datenbankbenutzer 'pdh' gibt es schon, aber keine $TARGET/.env. Damit nichts ueberschrieben wird, bitte die .env des alten Servers nach $TARGET/.env legen (Rechte 600)."
        return 1
      fi
    fi
  fi
  proxy_dropin pdh
  proxy_dropin pdh-update-agent
  mkdir -p /etc/pdh
  [[ -e "$PDH_ENV" ]] || (umask 077; : >"$PDH_ENV")
  if ! { unit_exists pdh.service && env_dropin_ok; }; then
    mkdir -p /etc/systemd/system/pdh.service.d
    printf '[Service]\nEnvironmentFile=-%s\n' "$PDH_ENV" >/etc/systemd/system/pdh.service.d/30-pdh-env.conf
    systemctl daemon-reload
  fi
  if (( new )); then
    bash "$TARGET/scripts/pdh-vm-prepare.sh" --neu --nur-pdh --repo "$TARGET" --yes || return 1
  else
    # vorhandene Installation: nur Fehlendes, Eigentuemer und .env bleiben
    db_local && apt_install_pg
    if [[ ! -x "$TARGET/bin/pdh" ]] || ! unit_exists pdh-update-agent.service; then
      [[ -n "$(go_version)" ]] || apt_install golang-go
      bash "$TARGET/install-update-agent.sh" || return 1
    fi
  fi
  if db_local && have pg_isready && ! pg_isready -q -h 127.0.0.1 -p "$DB_PORT"; then systemctl enable --now postgresql || return 1; fi
  unit_exists pdh-update-agent.service && systemctl enable --now pdh-update-agent >/dev/null 2>&1
  systemctl enable pdh >/dev/null 2>&1
  systemctl is-active --quiet pdh || systemctl start pdh
  wait_for 120 pdh_up && return 0
  if [[ "$(pdh_state)" == setup-db* ]]; then
    warn "Das PDH laeuft, erreicht aber seine Datenbank nicht. PostgreSQL (systemctl status postgresql) und die Zugangsdaten in $TARGET/.env pruefen, dann denselben Aufruf wiederholen."
  else warn "PDH antwortet nicht: journalctl -u pdh -n 50"; fi
  return 1
}
apt_install_pg() { [[ -n "$(pg_major)" ]] || apt_install postgresql postgresql-contrib; }

inst_nginx() {
  apt_install nginx
  systemctl enable --now nginx >/dev/null 2>&1 || return 1
  if [[ -n "$PDH_DOMAIN" ]] && ! grep -RqsE "server_name[^;]*[[:space:]]${PDH_DOMAIN//./\\.}([[:space:];]|$)" /etc/nginx/sites-enabled /etc/nginx/conf.d; then
    local site=/etc/nginx/sites-available/pdh
    nginx_pdh_taken && { warn "sites-available/pdh bzw. sites-enabled/pdh gibt es schon (anderer Name) - nichts geaendert."; return 1; }
    log "nginx-Seite $site fuer $PDH_DOMAIN"
    cat >"$site" <<NGINX
server {
    listen 80;
    listen [::]:80;
    server_name ${PDH_DOMAIN};

    location / {
        proxy_pass http://127.0.0.1:${PDH_PORT};
        proxy_set_header Host \$host;
        proxy_set_header X-Real-IP \$remote_addr;
        proxy_set_header X-Forwarded-For \$proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto \$scheme;
    }
}
NGINX
    ln -sfn "$site" /etc/nginx/sites-enabled/pdh
    if ! nginx -t; then rm -f /etc/nginx/sites-enabled/pdh "$site"; return 1; fi
    systemctl reload nginx
    PDH_NGINX_BACKUP_DIR=/etc/nginx/pdh-backups bash "$SCRIPT_REPO/scripts/configure-pdh-nginx-websockets.sh" --pdh-site "$site" --pdh-port "$PDH_PORT" \
      || warn "WebSockets in nginx bitte pruefen (scripts/configure-pdh-nginx-websockets.sh)."
  fi
}

inst_docker() {
  if ! have docker; then
    # Docker-Netze klein halten (Kollisionen mit VPN-Netzen vermeiden); vorhandene Datei bleibt
    if [[ ! -e /etc/docker/daemon.json ]]; then
      mkdir -p /etc/docker
      printf '{\n  "bip": "172.31.255.1/24",\n  "default-address-pools": [{"base": "172.31.128.0/18", "size": 24}]\n}\n' >/etc/docker/daemon.json
    fi
    proxy_dropin docker
    if [[ "$OS_ID" == debian ]]; then apt_install docker.io docker-cli docker-compose
    else apt_install docker.io docker-compose-v2; fi
  else
    if docker_needs_proxy; then
      proxy_dropin docker
      log "Docker mit Proxy neu starten"
      systemctl restart docker || return 1
    fi
    if ! docker compose version >/dev/null 2>&1; then
      if [[ "$OS_ID" == debian ]]; then apt_install docker-compose; else apt_install docker-compose-v2; fi
    fi
  fi
  systemctl enable --now docker >/dev/null 2>&1 || return 1
  wait_for 60 docker_ok
}

# vorhandenen Container nur starten und im PDH eintragen - nie neu anlegen
link_grafana() {
  local p pw
  [[ "$(container_state pdh-grafana)" == running ]] || docker start pdh-grafana >/dev/null || return 1
  p="$(container_env pdh-grafana GF_SERVER_HTTP_PORT)"
  [[ -n "$p" ]] || p="$(container_port pdh-grafana 3000)"
  [[ -n "$p" ]] || p="$(grafana_port)"
  wait_for 120 http_ok "http://127.0.0.1:$p/grafana/api/health" || {
    warn "Der vorhandene Container pdh-grafana antwortet nicht unter /grafana/ (Port $p). Er bleibt unveraendert (docker logs pdh-grafana; neu einrichten: scripts/install-grafana.sh)."
    return 1
  }
  linked PDH_GRAFANA_INTERNAL_URL && return 0
  set_kv "$PDH_ENV" PDH_GRAFANA_INTERNAL_URL "http://127.0.0.1:$p"
  pw="$(container_env pdh-grafana PDH_GRAFANA_DB_PASSWORD)"
  [[ -n "$pw" ]] || pw="$(env_get PDH_GRAFANA_DB_PASSWORD /etc/pdh/grafana.env)"
  [[ -z "$pw" ]] || linked PDH_GRAFANA_DB_PASSWORD || set_kv "$PDH_ENV" PDH_GRAFANA_DB_PASSWORD "$pw"
  mark_restart
}
inst_grafana() {
  if [[ -n "$(container_state pdh-grafana)" ]]; then link_grafana; return; fi
  if unit_exists grafana-server.service; then systemctl enable --now grafana-server >/dev/null 2>&1; return; fi
  apt_install sudo openssl curl
  local p
  p="$(grafana_port)"
  while port_listen "$p"; do p=$((p + 1)); done
  export PDH_GRAFANA_PORT="$p"
  run_linking "$TARGET/scripts/install-grafana.sh"
}

# Was ein abgebrochener Lauf dieses Skripts hinterlassen hat, zur Seite legen (nichts loeschen)
nc_set_aside() {
  local ts tables; ts="$(date +%Y%m%d%H%M%S)"
  if [[ -f "$NC_DIR/config/config.php" ]]; then
    mv "$NC_DIR/config/config.php" "$NC_DIR/config/config.php.pdh-abbruch-$ts" || return 1
  fi
  if [[ -d "$NC_DATA" && -n "$(ls -A "$NC_DATA" 2>/dev/null)" ]]; then
    log "Angefangenen Datenordner nach $NC_DATA.pdh-abbruch-$ts legen"
    mv "$NC_DATA" "$NC_DATA.pdh-abbruch-$ts" || return 1
  fi
  [[ "$(psql_q "SELECT 1 FROM pg_database WHERE datname='nextcloud'")" == 1 ]] || return 0
  tables="$(cd / && runuser -u postgres -- psql -p "$DB_PORT" -d nextcloud -XAtqc "SELECT count(*) FROM pg_tables WHERE schemaname='public'")" || return 1
  if [[ "$tables" != 0 ]]; then
    log "Angefangene Datenbank in nextcloud_abbruch_$ts umbenennen"
    psql_q "ALTER DATABASE nextcloud RENAME TO nextcloud_abbruch_$ts" >/dev/null || return 1
  fi
}
nc_script() { # weitere Argumente fuer install-nextcloud-nginx-postgres.sh
  local admin db
  admin="$(secret PDH_NEXTCLOUD_ADMIN_PASSWORD)"
  db="$(secret PDH_NEXTCLOUD_DB_PASSWORD)"
  PDH_NC_ADMIN_PASS="$admin" PDH_NC_DB_PASS="$db" bash "$SCRIPT_REPO/scripts/install-nextcloud-nginx-postgres.sh" \
    --domain "$NC_DOMAIN" --admin-user admin --data-dir "$NC_DATA" --install-dir "$NC_DIR" \
    ${NC_APPS:+--apps "$NC_APPS"} "$@"
}
inst_nextcloud() {
  local stand u
  stand="$(env_get PDH_NEXTCLOUD_STAND "$SECRETS")"
  if nc_installed; then
    if [[ "$stand" == begonnen ]]; then
      nc_script --finish || return 1
      set_kv "$SECRETS" PDH_NEXTCLOUD_STAND fertig
    fi
    for u in "$(php_fpm_unit)" redis-server nginx; do
      [[ -n "$u" ]] || continue
      systemctl enable --now "$u" >/dev/null 2>&1 || return 1
    done
    return 0
  fi
  apt_install sudo openssl curl
  if [[ "$stand" == begonnen ]]; then
    nc_set_aside || return 1
  else
    if [[ -f "$NC_DIR/config/config.php" ]]; then
      warn "$NC_DIR/config/config.php gibt es schon (unvollstaendig) - bitte von Hand ansehen, nichts geaendert."
      return 1
    fi
    if [[ -e "$NC_DATA" && -n "$(ls -A "$NC_DATA" 2>/dev/null)" ]]; then
      warn "Datenordner $NC_DATA ist nicht leer - Nextcloud wird nicht eingerichtet (--nextcloud-data)."
      return 1
    fi
    if [[ "$(psql_q "SELECT 1 FROM pg_database WHERE datname='nextcloud' UNION SELECT 1 FROM pg_roles WHERE rolname='nextcloud' LIMIT 1")" == 1 ]]; then
      warn "Datenbank oder Datenbankbenutzer 'nextcloud' gibt es schon - Nextcloud wird nicht neu eingerichtet."
      return 1
    fi
    set_kv "$SECRETS" PDH_NEXTCLOUD_STAND begonnen
  fi
  nc_script || return 1
  set_kv "$SECRETS" PDH_NEXTCLOUD_STAND fertig
  systemctl enable --now redis-server >/dev/null 2>&1
}

compose_admin() { (cd "$ADMIN_DIR" && docker compose "$@"); }
write_admin_compose() {
  local f="$ADMIN_DIR/docker-compose.yml"
  [[ -e "$f" ]] && return 0
  mkdir -p "$ADMIN_DIR"
  log "$f anlegen"
  cat >"$f" <<YAML
# pdh-admin: n8n und pgAdmin zum PDH (angelegt von scripts/pdh-install.sh).
# Beide lauschen nur auf 127.0.0.1; das PDH reicht sie unter /n8n/ und /pgadmin/ durch.
# Kennwoerter stehen in .env (nur root). Containernamen nicht aendern: die Datensicherung
# (Ausfallschutz) und pdh-restore.sh suchen sie so.
name: pdh-admin

services:
  n8n:
    image: ${N8N_IMAGE}
    container_name: pdh-admin-n8n
    restart: unless-stopped
    network_mode: host
    extra_hosts:
      - "host.docker.internal:127.0.0.1"
    environment:
      DB_TYPE: postgresdb
      DB_POSTGRESDB_HOST: 127.0.0.1
      DB_POSTGRESDB_PORT: "${DB_PORT}"
      DB_POSTGRESDB_DATABASE: n8n
      DB_POSTGRESDB_USER: n8n
      DB_POSTGRESDB_PASSWORD: \${N8N_DB_PASSWORD}
      N8N_ENCRYPTION_KEY: \${N8N_ENCRYPTION_KEY}
      N8N_USER_MANAGEMENT_JWT_SECRET: \${N8N_JWT_SECRET}
      N8N_LISTEN_ADDRESS: 127.0.0.1
      N8N_PORT: \${N8N_PORT}
      N8N_PROTOCOL: http
      N8N_PATH: /n8n/
      N8N_EDITOR_BASE_URL: \${PDH_URL}/n8n/
      WEBHOOK_URL: \${PDH_URL}/n8n/
      N8N_PROXY_HOPS: "1"
      N8N_SECURE_COOKIE: \${N8N_SECURE_COOKIE}
      N8N_DIAGNOSTICS_ENABLED: "false"
      EXECUTIONS_DATA_PRUNE: "true"
      EXECUTIONS_DATA_MAX_AGE: "168"
      GENERIC_TIMEZONE: \${TZ}
      TZ: \${TZ}
      HTTP_PROXY: \${HTTP_PROXY:-}
      HTTPS_PROXY: \${HTTPS_PROXY:-}
      NO_PROXY: \${NO_PROXY:-localhost,127.0.0.1,host.docker.internal}
    volumes:
      - n8n-data:/home/node/.n8n

  pgadmin:
    image: ${PGADMIN_IMAGE}
    container_name: pdh-admin-pgadmin
    restart: unless-stopped
    network_mode: host
    extra_hosts:
      - "host.docker.internal:127.0.0.1"
    environment:
      PGADMIN_DEFAULT_EMAIL: \${PGADMIN_EMAIL}
      PGADMIN_DEFAULT_PASSWORD: \${PGADMIN_PASSWORD}
      PGADMIN_CONFIG_SERVER_MODE: "True"
      PGADMIN_LISTEN_ADDRESS: 127.0.0.1
      PGADMIN_LISTEN_PORT: \${PGADMIN_LISTEN_PORT}
    volumes:
      - pgadmin-data:/var/lib/pgadmin

volumes:
  n8n-data:
  pgadmin-data:
YAML
}
free_port() { local p="$1"; while port_listen "$p"; do p=$((p + 1)); done; printf '%s' "$p"; }
write_admin_env() {
  local f="$ADMIN_DIR/.env" secure=true
  [[ -e "$f" ]] && return 0
  mkdir -p "$ADMIN_DIR"
  [[ "$PDH_URL" == https:* ]] || secure=false
  local n8np pgap
  n8np="$(free_port 5678)"; pgap="$(free_port 8444)"
  # Die Verbindung zum Proxy auf diesem Rechner (pdh-internet) erreicht ein Container nicht
  local http="$HTTP_PROXY" https="$HTTPS_PROXY" none="$NO_PROXY"
  if (( PDH_INET_PROXY )) && [[ "$https" == http://127.0.0.1:* ]]; then http="" https="" none=""; fi
  (umask 077; cat >"$f" <<ENV
PDH_URL=${PDH_URL}
TZ=$(current_tz)
N8N_PORT=${n8np}
N8N_SECURE_COOKIE=${secure}
N8N_DB_PASSWORD=$(random_secret)
N8N_ENCRYPTION_KEY=$(random_secret)
N8N_JWT_SECRET=$(random_secret)
PGADMIN_LISTEN_PORT=${pgap}
PGADMIN_EMAIL=${PGA_EMAIL}
PGADMIN_PASSWORD=$(random_secret)
HTTP_PROXY='${http}'
HTTPS_PROXY='${https}'
NO_PROXY='${none}'
ENV
  )
}

inst_admin_tool() { # n8n|pgadmin Container Innenport Env Variable Standard Pfad
  local svc="$1" name="$2" p st
  st="$(container_state "$name")"
  if [[ -z "$st" ]]; then
    apt_install openssl curl iproute2
    if [[ -e "$ADMIN_DIR/docker-compose.yml" ]] && ! grep -q "container_name: *$name" "$ADMIN_DIR/docker-compose.yml"; then
      warn "$ADMIN_DIR/docker-compose.yml gibt es schon ohne $name - nicht ueberschrieben."
      return 1
    fi
    write_admin_env
    write_admin_compose
    if [[ "$svc" == n8n ]]; then
      create_n8n_db || return 1
    fi
    log "$svc starten (laedt beim ersten Mal das Image)"
    compose_admin up -d --quiet-pull "$svc" || return 1
  elif [[ "$st" != running ]]; then
    docker start "$name" >/dev/null || return 1
  fi
  p="$(admin_port "$name" "$3" "$4" "$5" "$6")"
  wait_for 300 http_ok "http://127.0.0.1:$p$7" || { docker logs --tail 30 "$name" 2>&1 | sed -E 's/(password|secret|key)([^ ]*)[=:].*/\1\2=***/I'; warn "$svc antwortet nicht (docker logs $name)."; return 1; }
  if ! linked "$4"; then
    set_kv "$PDH_ENV" "$4" "http://127.0.0.1:$p"
    mark_restart
  fi
}
create_n8n_db() {
  local pw
  pw="$(env_get N8N_DB_PASSWORD "$ADMIN_DIR/.env")"
  [[ "$pw" =~ ^[A-Za-z0-9]+$ ]] || { warn "N8N_DB_PASSWORD fehlt in $ADMIN_DIR/.env."; return 1; }
  psql_q "SELECT 1" >/dev/null || { warn "PostgreSQL ist nicht erreichbar (n8n braucht eine eigene Datenbank)."; return 1; }
  if [[ "$(psql_q "SELECT 1 FROM pg_roles WHERE rolname='n8n'")" != 1 ]]; then
    printf "CREATE ROLE n8n LOGIN PASSWORD '%s';\n" "$pw" | (cd / && runuser -u postgres -- psql -p "$DB_PORT" -Xq -v ON_ERROR_STOP=1 >/dev/null) || return 1
  fi
  if [[ "$(psql_q "SELECT 1 FROM pg_database WHERE datname='n8n'")" != 1 ]]; then
    (cd / && runuser -u postgres -- createdb -p "$DB_PORT" -O n8n n8n) || return 1
  fi
}
inst_n8n() { inst_admin_tool n8n pdh-admin-n8n 5678 PDH_N8N_INTERNAL_URL N8N_PORT 5678 /healthz; }
inst_pgadmin() { inst_admin_tool pgadmin pdh-admin-pgadmin 80 PDH_PGADMIN_INTERNAL_URL PGADMIN_LISTEN_PORT 8444 /misc/ping; }

# nach n8n/pgAdmin: Eintraege pruefen lassen, WebSockets, PDH neu starten
finish_admin_tools() {
  local args=(--public-url "$PDH_URL") url
  url="$(env_get PDH_N8N_INTERNAL_URL "$PDH_ENV")"
  if [[ -n "$url" ]]; then args+=(--n8n "$url"); else args+=(--no-n8n); fi
  url="$(env_get PDH_PGADMIN_INTERNAL_URL "$PDH_ENV")"
  if [[ -n "$url" ]]; then args+=(--pgadmin "$url"); else args+=(--no-pgadmin); fi
  # ohne eigenen Neustart: der folgt in finish_restart
  PDH_OHNE_NEUSTART=1 bash "$TARGET/scripts/configure-pdh-admin-tools.sh" "${args[@]}"
}

# >>> neustart-am-schluss
pdh_restart() {
  unit_exists pdh.service || return 0
  # sonst antwortet der alte Prozess weiter und der Neustart gaelte als gelungen
  systemctl restart pdh || return 1
  wait_for 120 pdh_up
}
# Neue Eintraege wirksam machen. Hat schon jemand die Einrichtungsseite geoeffnet, bleibt das PDH
# in Ruhe: der Neustart bleibt vermerkt, der Bericht nennt den naechsten Schritt.
RESTART_LATER=0
finish_restart() {
  local linked_ok=1
  [[ -n "$(env_get PDH_NEUSTART_OFFEN "$SECRETS")" ]] || return 0
  log "Neue Eintraege im PDH bekannt machen"
  if [[ -n "$(env_get PDH_N8N_INTERNAL_URL "$PDH_ENV")$(env_get PDH_PGADMIN_INTERNAL_URL "$PDH_ENV")" ]]; then
    finish_admin_tools || { FAILED="$FAILED einbindung"; linked_ok=0; }
  fi
  if [[ "$(pdh_state)" == setup*-offen ]]; then
    RESTART_LATER=1
    log "Die Einrichtung im Browser hat schon begonnen - das PDH wird jetzt nicht neu gestartet."
    return 0
  fi
  if ! pdh_restart; then FAILED="$FAILED pdh-neustart"
  elif (( linked_ok )) && unit_exists pdh.service; then sed -i '/^PDH_NEUSTART_OFFEN=/d' "$SECRETS"; fi
}
# <<< neustart-am-schluss

inst_code_server() {
  local st p url
  st="$(container_state pdh-codeserver)"
  url="$(env_get PDH_CODESERVER_INTERNAL_URL "$TARGET/.env" "$PDH_ENV")"
  if [[ -n "$st" ]]; then # vorhandenen Container nur starten und eintragen
    [[ "$st" == running ]] || docker start pdh-codeserver >/dev/null || return 1
    if [[ -n "$url" ]]; then wait_for 90 http_ok "$url/healthz"; return; fi
    p="$(docker inspect -f '{{join .Args " "}}' pdh-codeserver 2>/dev/null | sed -nE 's/.*--bind-addr[ =][^ ]*:([0-9]+).*/\1/p')"
    [[ -n "$p" ]] || p="$(container_port pdh-codeserver 8080)"
    [[ -n "$p" ]] && wait_for 90 http_ok "http://127.0.0.1:$p/healthz" || {
      warn "Der vorhandene Container pdh-codeserver antwortet nicht. Er bleibt unveraendert (docker logs pdh-codeserver)."
      return 1
    }
    set_kv "$PDH_ENV" PDH_CODESERVER_INTERNAL_URL "http://127.0.0.1:$p"
    mark_restart
    return 0
  fi
  [[ -f "$TARGET/scripts/install-code-server.sh" ]] || { warn "$TARGET fehlt - zuerst das PDH installieren."; return 1; }
  apt_install curl iproute2
  if p="$(foreign_codeserver_port)"; then
    run_linking "$TARGET/scripts/install-code-server.sh" --existing "$p"
  else
    run_linking "$TARGET/scripts/install-code-server.sh"
  fi
}

inst_esphome() {
  apt_install python3 python3-venv
  bash "$TARGET/scripts/install-esphome.sh"
}

admin_help() {
  local db; db="$(env_get PDH_DATABASE_NAME "$TARGET/.env" "$PDH_ENV")"; db="${db:-pdh}"
  cat <<EOF
  * PDH - ERSTEN ADMINISTRATOR ANLEGEN (Fehler dieser PDH-Version: der Assistent startet
    wegen des Bildschirmschoner-Benutzers nicht von selbst):
      sudo -u postgres psql -p ${DB_PORT} -d ${db} -c "UPDATE users SET is_bot=true WHERE email LIKE '%@schoner.invalid'"
      sudo systemctl restart pdh
    dann ${PDH_URL}/setup durchlaufen (Code in ${TARGET}/setup-code.txt) und danach:
      sudo -u postgres psql -p ${DB_PORT} -d ${db} -c "UPDATE users SET is_bot=false WHERE email LIKE '%@schoner.invalid'"
    Wird stattdessen eine Sicherung zurueckgespielt, entfaellt das.
EOF
}

manual_list() {
  cat <<EOF

Von Hand bleibt:
EOF
  if (( SAVER_ONLY )); then
    admin_help
  else
    cat <<EOF
  * PDH: ${PDH_URL} oeffnen und den Einrichtungsassistenten (/setup) durchlaufen; der
    Einrichtungscode steht in ${TARGET}/setup-code.txt (nur auf einem neuen Server).
EOF
  fi
  cat <<EOF
  * Namen im DNS eintragen und Zertifikate (HTTPS) einrichten; bis dahin laeuft alles ueber HTTP.
  * Nextcloud: Anmeldung "admin", Kennwort in ${SECRETS} (PDH_NEXTCLOUD_ADMIN_PASSWORD).
    Das PDH verbindet sich innerhalb von 15 Minuten selbst mit der Nextcloud auf diesem Server.
  * pgAdmin: Anmeldung und Kennwort in ${ADMIN_DIR}/.env (PGADMIN_EMAIL, PGADMIN_PASSWORD).
  * n8n: beim ersten Aufruf unter /n8n/ das Besitzerkonto anlegen.
  * Nach dem Wechsel auf HTTPS oder einen anderen Namen: in ${ADMIN_DIR}/.env PDH_URL (und bei
    https N8N_SECURE_COOKIE=true) aendern, dann: cd ${ADMIN_DIR} && docker compose up -d n8n
    Nextcloud den neuen Namen erlauben (1 = naechster freier Platz der Liste):
      sudo -u www-data php ${NC_DIR}/occ config:system:set trusted_domains 1 --value=NAME
  * Grafana: Anmeldung ueber das PDH; Notfall-Kennwort in /etc/pdh/grafana.env.
  * E-Mail, Microsoft 365, VPN, Cloudflare-Tunnel, Ausfallschutz und Datensicherung in den
    Server-Einstellungen des PDH einrichten.
  * Nicht Teil dieses Skripts (noch offen): Elasticsearch, Gitea, Ollama, Samba, Tailscale, cloudflared.
EOF
}

# ══ Ablauf ═══════════════════════════════════════════════════════════════
add_deps
log "PDH-Server pruefen ($OS_NAME)"
run_checks
print_report
if (( SAVER_ONLY )); then admin_help; fi

if [[ "$MODE" == pruefen ]]; then
  if any_bad; then
    echo "Es fehlt etwas. Installieren: sudo bash $0 --installieren"
    exit 1
  fi
  if any_open; then
    echo "Nicht alles liess sich pruefen (siehe 'ungeprueft') - bitte als root wiederholen: sudo bash $0"
    exit 1
  fi
  echo "Alles in Ordnung."
  exit 0
fi

(( IN_CLUSTER )) && die "Server gehoert zu einem Verbund (pdh-ha): --installieren ist dafuer nicht gedacht." 1
PLAN="$(plan_components)"
PENDING="$(env_get PDH_NEUSTART_OFFEN "$SECRETS")"
if [[ -z "${PLAN// }" && -z "$PENDING" ]]; then
  if any_bad; then echo "Nichts zu installieren, aber es gibt offene Punkte (siehe Bericht)."; exit 1; fi
  echo "Nichts zu tun: alles Ausgewaehlte ist vorhanden und laeuft."
  exit 0
fi
echo "Plan (nur Fehlendes; vorhandene Daten, Datenbanken, Einstellungen und Container bleiben):"
for c in $PLAN; do printf '  - %-12s %s\n' "$c" "$(plan_text "$c")"; done
[[ -z "$PENDING" ]] || echo "  - PDH neu starten (Einbindung steht noch aus)"
# Quellen, die fehlen, vor jeder Aenderung melden
if comp_bad quellen; then die "Nicht alle benoetigten Quellen sind erreichbar (siehe Bericht) - nichts geaendert." 1; fi
[[ -d /run/systemd/system ]] || die "systemd laeuft nicht - hier kann nichts eingerichtet werden." 1
if (( ! YES )); then
  [[ -t 0 ]] || die "Ohne Eingabemoeglichkeit bitte --ja angeben." 2
  read -r -p "Jetzt installieren? (ja/nein) " answer
  [[ "$answer" == ja ]] || die "Abgebrochen - nichts geaendert." 1
fi

mkdir -p "$(dirname "$LOG")"
[[ -e "$LOG" ]] || (umask 077; : >"$LOG")
chmod 600 "$LOG"
exec > >(tee -a "$LOG") 2>&1
log "Beginn $(date '+%F %T'), Plan: $PLAN (Protokoll: $LOG)"
APT_UPDATED_FILE="$(mktemp -u /run/pdh-install-apt.XXXXXX)"
trap 'rm -f "$APT_UPDATED_FILE"' EXIT
setup_proxy

FAILED=""
# worauf ein Bestandteil aufbaut: schlaegt das fehl, wird er uebersprungen
needs() {
  case "$1" in
    grafana|code-server|n8n) echo "pdh docker" ;;
    pgadmin) echo "pdh docker" ;;
    esphome) echo "pdh" ;;
  esac
}
for c in $PLAN; do
  log "── $c"
  blocked=""
  for d in $(needs "$c"); do [[ " $FAILED " != *" $d "* ]] || blocked="$d"; done
  if [[ -n "$blocked" ]]; then
    warn "$c uebersprungen, weil $blocked fehlgeschlagen ist."
    FAILED="$FAILED $c"
    continue
  fi
  # eigene Subshell mit set -e: ein Fehler stoppt nur diesen Bestandteil
  (
    set -Eeuo pipefail
    "inst_${c//-/_}"
  )
  rc=$?
  if (( rc != 0 )); then
    warn "$c ist fehlgeschlagen (Meldung oben)."
    FAILED="$FAILED $c"
  fi
done

finish_restart

log "Selbstpruefung"
run_checks
print_report
if (( SAVER_ONLY )); then admin_help; fi
manual_list
echo
if [[ -n "$FAILED" ]]; then
  echo "Fehlgeschlagen:$FAILED - Ursache beheben und denselben Aufruf wiederholen (Protokoll: $LOG)."
  exit 1
fi
if any_bad || any_open; then echo "Fertig, aber es gibt noch offene Punkte (siehe Bericht)."; exit 1; fi
echo "Fertig: alles Ausgewaehlte ist vorhanden und laeuft."
if (( RESTART_LATER )); then
  echo "Noch ein Schritt: die Einrichtung im Browser abschliessen und danach denselben Aufruf wiederholen - erst dann zeigt das PDH die neuen Zusatzdienste an."
fi
exit 0
