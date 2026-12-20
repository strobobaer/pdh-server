#!/usr/bin/env bash
# PDH - Firewall (ufw) einrichten, mit Sicherung gegen Aussperren.
#
#   sudo bash scripts/pdh-firewall.sh                  nur anzeigen, was gesetzt wuerde (aendert nichts)
#   sudo bash scripts/pdh-firewall.sh --anwenden       Regeln setzen und ufw einschalten.
#                                                      Wird nicht innerhalb von 120 s bestaetigt, schaltet sich
#                                                      die Firewall von selbst wieder AUS (Schutz vor Aussperren).
#   sudo bash scripts/pdh-firewall.sh --bestaetigen    Firewall dauerhaft lassen (stoppt die automatische Rueckname)
#   sudo bash scripts/pdh-firewall.sh --aus            Firewall ausschalten
#   sudo bash scripts/pdh-firewall.sh --status         aktuelle Regeln zeigen
#
# Was erreichbar sein soll (nur aus den erlaubten Netzen, wenn nichts anderes steht):
#   SSH, 80 und 443 (nginx, Nextcloud), 8090 (PDH). Alles andere von aussen: gesperrt.
#   Intern bleiben unerreichbar (lauschen nur auf 127.0.0.1): Datenbank 5432, Update-Agent 8091,
#   Grafana 3000, n8n 5678, pgAdmin 8444, code-server 8443, Valkey 6379.
#
# Optionen:
#   --lan NETZ[,NETZ]        Netze, aus denen alles erreichbar ist (Standard 10.10.0.0/24)
#   --tailnet                zusaetzlich das Tailscale-Netz 100.64.0.0/10 erlauben
#   --mqtt                   MQTT (1883, 8883) aus den erlaubten Netzen
#   --zusaetzlich PORTS      weitere TCP-Ports aus den erlaubten Netzen, mit Komma (z. B. 445,7480)
#   --oeffentlich PORTS      TCP-Ports, die aus ALLEN Netzen offen sind (z. B. 80,443); Standard: keine
#   --ssh-port N             SSH-Port (Standard: aus der sshd-Einstellung, sonst 22)
#   --pdh-port N             Port des PDH (Standard 8090)
#   --sekunden N             Frist fuer die Bestaetigung (Standard 120)
#   -h, --hilfe              Hilfe
#
# Hinweis Docker: Container, die einen Port auf 0.0.0.0 veroeffentlichen, umgehen ufw. Das Skript warnt
# davor; die Container des PDH lauschen nur auf 127.0.0.1.

if [ -z "${BASH_VERSION:-}" ]; then exec bash "$0" "$@"; fi
set -uo pipefail
export LC_ALL=C.UTF-8
export PATH="${PATH:-/usr/bin:/bin}:/usr/local/sbin:/usr/sbin:/sbin"

MODE=anzeigen
LAN="10.10.0.0/24"
TAILNET=0 MQTT=0
EXTRA="" PUBLIC="" SSH_PORT="" PDH_PORT="8090" WAIT=120
TIMER="pdh-firewall-zurueck"

usage() { sed -n '2,33p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'; }
die()  { printf '\033[1;31mFehler:\033[0m %s\n' "$*" >&2; exit 1; }
info() { printf '\033[1;34m==>\033[0m %s\n' "$*"; }
ok()   { printf '\033[1;32m OK\033[0m %s\n' "$*"; }
warn() { printf '\033[1;33mWarnung:\033[0m %s\n' "$*" >&2; }
need_arg() { [[ $2 -ge 2 ]] || die "$1 braucht einen Wert."; }

while [[ $# -gt 0 ]]; do
  case "$1" in
    --anwenden) MODE=anwenden; shift ;;
    --bestaetigen) MODE=bestaetigen; shift ;;
    --aus) MODE=aus; shift ;;
    --status) MODE=status; shift ;;
    --lan) need_arg "$1" $#; LAN="$2"; shift 2 ;;
    --tailnet) TAILNET=1; shift ;;
    --mqtt) MQTT=1; shift ;;
    --zusaetzlich) need_arg "$1" $#; EXTRA="$2"; shift 2 ;;
    --oeffentlich) need_arg "$1" $#; PUBLIC="$2"; shift 2 ;;
    --ssh-port) need_arg "$1" $#; SSH_PORT="$2"; shift 2 ;;
    --pdh-port) need_arg "$1" $#; PDH_PORT="$2"; shift 2 ;;
    --sekunden) need_arg "$1" $#; WAIT="$2"; shift 2 ;;
    -h|--hilfe|--help) usage; exit 0 ;;
    *) usage; die "Unbekannte Option: $1" ;;
  esac
done

[[ ${EUID} -eq 0 ]] || die "Bitte mit sudo ausfuehren: sudo bash $0 ..."
[[ "$WAIT" =~ ^[0-9]{1,4}$ ]] || die "--sekunden: Zahl erwartet."

valid_port() { [[ "$1" =~ ^[0-9]{1,5}$ ]] && (( $1 >= 1 && $1 <= 65535 )); }
valid_cidr() {
  python3 - "$1" <<'PY' 2>/dev/null
import ipaddress, sys
ipaddress.ip_network(sys.argv[1], strict=False)
PY
}
in_cidrs() { # IP Netzliste(kommagetrennt) -> 0 wenn enthalten
  python3 - "$1" "$2" <<'PY' 2>/dev/null
import ipaddress, sys
ip = ipaddress.ip_address(sys.argv[1])
for n in sys.argv[2].split(","):
    if n and ip in ipaddress.ip_network(n, strict=False):
        sys.exit(0)
sys.exit(1)
PY
}

command -v python3 >/dev/null || die "python3 fehlt (apt-get install -y python3)."

# --- Netze und Ports pruefen ---------------------------------------------------------
NETS="$LAN"
(( TAILNET )) && NETS="$NETS,100.64.0.0/10"
NETS="${NETS#,}"
IFS=',' read -r -a NET_ARR <<<"$NETS"
for n in "${NET_ARR[@]}"; do
  [[ -n "$n" ]] || continue
  valid_cidr "$n" || die "Ungueltiges Netz: $n (Beispiel 10.10.0.0/24)"
done
valid_port "$PDH_PORT" || die "Ungueltiger PDH-Port: $PDH_PORT"

if [[ -z "$SSH_PORT" ]]; then
  SSH_PORT="$(sshd -T 2>/dev/null | awk '$1=="port"{print $2; exit}')"
  SSH_PORT="${SSH_PORT:-22}"
fi
valid_port "$SSH_PORT" || die "Ungueltiger SSH-Port: $SSH_PORT"

LAN_PORTS=("$SSH_PORT" 80 443 "$PDH_PORT")
if (( MQTT )); then LAN_PORTS+=(1883 8883); fi
if [[ -n "$EXTRA" ]]; then
  IFS=',' read -r -a ex <<<"$EXTRA"
  for p in "${ex[@]}"; do valid_port "$p" || die "Ungueltiger Port in --zusaetzlich: $p"; LAN_PORTS+=("$p"); done
fi
PUB_PORTS=()
if [[ -n "$PUBLIC" ]]; then
  IFS=',' read -r -a pu <<<"$PUBLIC"
  for p in "${pu[@]}"; do valid_port "$p" || die "Ungueltiger Port in --oeffentlich: $p"; PUB_PORTS+=("$p"); done
fi

# Doppelte Ports entfernen
mapfile -t LAN_PORTS < <(printf '%s\n' "${LAN_PORTS[@]}" | sort -un)

# --- Wer bin ich per SSH? (gegen Aussperren) -----------------------------------------
MY_IP=""
if [[ -n "${SSH_CLIENT:-}" ]]; then MY_IP="${SSH_CLIENT%% *}"; fi
ADD_MY_IP=0
if [[ -n "$MY_IP" && "$MY_IP" != *:* ]] && ! in_cidrs "$MY_IP" "$NETS"; then ADD_MY_IP=1; fi

show_plan() {
  echo "Standard: eingehend GESPERRT, ausgehend erlaubt."
  echo "Erlaubte Netze: $NETS"
  echo "Aus diesen Netzen offen (TCP): ${LAN_PORTS[*]}"
  if (( ${#PUB_PORTS[@]} )); then echo "Aus ALLEN Netzen offen (TCP): ${PUB_PORTS[*]}"; else echo "Aus allen Netzen offen: nichts"; fi
  if (( ADD_MY_IP )); then echo "Deine jetzige Verbindung ($MY_IP) liegt ausserhalb der Netze; SSH von dieser Adresse wird zusaetzlich erlaubt."; fi
  echo "Nicht freigegeben (bleiben von aussen zu): Datenbank 5432, Update-Agent 8091, Grafana 3000, n8n 5678, pgAdmin 8444, code-server 8443, Valkey 6379"
}

warn_docker() {
  command -v docker >/dev/null 2>&1 || return 0
  local l
  l="$(docker ps --format '{{.Names}} {{.Ports}}' 2>/dev/null | grep -E '(^| )0\.0\.0\.0:|:::' || true)"
  if [[ -n "$l" ]]; then
    warn "Diese Container veroeffentlichen Ports auf allen Adressen und umgehen die Firewall:"
    printf '   %s\n' "$l" >&2
  fi
}

rollback_pending() { systemctl is-active --quiet "$TIMER.timer" 2>/dev/null; }

case "$MODE" in
  status)
    command -v ufw >/dev/null || die "ufw ist nicht installiert."
    ufw status verbose
    rollback_pending && warn "Automatische Rueckname laeuft noch - mit --bestaetigen die Firewall behalten."
    exit 0 ;;
  aus)
    command -v ufw >/dev/null || die "ufw ist nicht installiert."
    systemctl stop "$TIMER.timer" 2>/dev/null || true
    ufw --force disable
    ok "Firewall ausgeschaltet."
    exit 0 ;;
  bestaetigen)
    command -v ufw >/dev/null || die "ufw ist nicht installiert."
    ufw status | grep -q '^Status: active' || die "Die Firewall ist nicht eingeschaltet (vielleicht lief die Frist ab). Neu mit --anwenden."
    if rollback_pending; then systemctl stop "$TIMER.timer"; ok "Automatische Rueckname gestoppt."; else ok "Keine Rueckname offen."; fi
    ok "Firewall bleibt eingeschaltet."
    ufw status | head -20
    exit 0 ;;
  anzeigen)
    info "Plan (es wird nichts geaendert)"
    show_plan
    warn_docker
    echo
    echo "Anwenden mit:  sudo bash $0 --anwenden --lan $LAN"
    exit 0 ;;
esac

# --- anwenden --------------------------------------------------------------------------
info "Plan"
show_plan
warn_docker
echo

if ! command -v ufw >/dev/null; then
  info "ufw installieren"
  DEBIAN_FRONTEND=noninteractive apt-get install -y -qq ufw >/dev/null || die "ufw liess sich nicht installieren."
fi

BK="/root/ufw-sicherung-$(date +%Y%m%d-%H%M%S)"
cp -a /etc/ufw "$BK" && ok "Alte Regeln gesichert in $BK"

systemctl stop "$TIMER.timer" 2>/dev/null || true
systemctl reset-failed "$TIMER.service" 2>/dev/null || true

info "Regeln setzen"
ufw --force reset >/dev/null
ufw default deny incoming >/dev/null
ufw default allow outgoing >/dev/null
for n in "${NET_ARR[@]}"; do
  [[ -n "$n" ]] || continue
  for p in "${LAN_PORTS[@]}"; do
    ufw allow from "$n" to any port "$p" proto tcp comment "PDH $n" >/dev/null
  done
done
for p in "${PUB_PORTS[@]}"; do
  ufw allow "$p/tcp" comment "PDH oeffentlich" >/dev/null
done
if (( ADD_MY_IP )); then
  ufw allow from "$MY_IP" to any port "$SSH_PORT" proto tcp comment "PDH deine SSH-Adresse" >/dev/null
fi

# Vor dem Einschalten die Rueckname planen: bleibt die Bestaetigung aus, geht die Firewall wieder aus.
systemd-run --quiet --unit="$TIMER" --on-active="${WAIT}s" /usr/sbin/ufw --force disable \
  || die "Die automatische Rueckname liess sich nicht planen - Firewall bleibt AUS (nichts eingeschaltet)."
ufw --force enable >/dev/null
ok "Firewall eingeschaltet."
echo
ufw status numbered | head -40
echo
warn "Pruefe JETZT in einem zweiten Fenster, dass du dich noch per SSH anmelden und das PDH (http://<Adresse>:$PDH_PORT) oeffnen kannst."
echo "   Alles in Ordnung:   sudo bash $0 --bestaetigen    (innerhalb von ${WAIT} Sekunden)"
echo "   Sonst nichts tun:   die Firewall schaltet sich nach ${WAIT} Sekunden selbst wieder aus."
