#!/usr/bin/env bash
# PDH – die IP-Adresse dieses Servers wechseln, mit allem, was daran hängt.
#
#   sudo bash pdh-ip-wechsel.sh
#       fragt nach neuer Adresse, Gateway und DNS (ENTER = Adresse ist schon richtig),
#       zeigt den Plan und fragt noch einmal nach.
#
#   sudo bash pdh-ip-wechsel.sh --neu 192.0.2.21/24 --gw 192.0.2.1 --dns 192.0.2.1
#       dasselbe ohne Fragen nach den Werten.
#
#   sudo bash pdh-ip-wechsel.sh --nur-dienste    Adresse ist schon umgestellt: nur nginx,
#                                                Nextcloud und Firewall nachziehen
#   sudo bash pdh-ip-wechsel.sh --vlans          nur die Firewall: eigenes Netz und alle VLANs
#   sudo bash pdh-ip-wechsel.sh --pruefen        nur prüfen, ändert nichts
#   sudo bash pdh-ip-wechsel.sh --bestaetigen    neue Adresse behalten (innerhalb der Frist)
#   sudo bash pdh-ip-wechsel.sh --zurueck        nginx, Nextcloud und eine noch nicht
#                                                bestätigte Adresse zurücknehmen
#
# Was angepasst wird:
#   Adresse     über pdh-static-ip.sh: ohne --bestaetigen kommt nach 5 Minuten von selbst die
#               alte Adresse zurück. Bis zur Bestätigung gelten in nginx und Nextcloud beide.
#   Firewall    eigenes Netz und alle Netze aus dem PDH (Verwaltung → Netzwerk): Web, PDH und die
#               Ports, die schon für das PDH freigegeben sind. SSH nur aus dem eigenen Netz, aus
#               Tailscale und für gerade offene SSH-Verbindungen. Es kommen nur Regeln dazu; Regeln
#               für Netze, die es nicht mehr gibt, werden einzeln angeboten. Ist ufw aus, bleibt es aus.
#   nginx       alte Adresse in „server_name“
#   Nextcloud   alte Adresse in trusted_domains, overwrite.cli.url und overwritehost
#
# Weitere Optionen:
#   --alt ADRESSE     alte Adresse (sonst: jetzige bzw. aus nginx und Nextcloud erkannt)
#   --netze LISTE     weitere Netze für die Firewall, mit Komma (z. B. 10.1.3.0/24)
#   --ohne LISTE      diese Netze nicht freigeben
#   --gaeste          auch Netze freigeben, deren Name oder Zweck nach Gastnetz klingt
#   --ssh-vlans       SSH auch aus allen VLANs erlauben
#   --if NAME         Netzwerkkarte (sonst: die mit der Standardroute)
#   --sekunden N      Frist bis zum Rückfall (Standard 300, 60 bis 3600)
#   --ja              ohne Rückfrage
#
# Im Ausfallschutz-Verbund (Duo, Trio) ändert das Skript keine Adresse: Dort kennen sich die Server
# über ihre Adressen – bitte Verwaltung → Netzwerk benutzen. --vlans und --pruefen gehen auch dort.

if [ -z "${BASH_VERSION:-}" ]; then exec bash "$0" "$@"; fi
set -uo pipefail
export LC_ALL=C.UTF-8
export PATH="${PATH:-/usr/bin:/bin}:/usr/local/sbin:/usr/sbin:/sbin"

R="${PDH_IP_ROOT:-}" # nur für Tests: alle Dateien unter diesem Ordner
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
STATIC="${PDH_STATIC_IP:-$HERE/pdh-static-ip.sh}"
STATE_DIR="$R/var/lib/pdh-ip-wechsel"
STATE="$STATE_DIR/stand"
NET_STATE="$R/var/lib/pdh-net/state"
NETPLAN_DIR="$R/etc/netplan"
NC_DIR="${PDH_NC_DIR:-$R/var/www/nextcloud}"
PDHHA="${PDHHA:-/usr/local/bin/pdh-ha}"
TAILNET=100.64.0.0/10

ok()   { printf '\033[1;32m✔ %s\033[0m\n' "$*"; }
info() { printf '\033[1;34m==> %s\033[0m\n' "$*"; }
warn() { printf '\033[1;33m! %s\033[0m\n' "$*"; }
fail() { printf '\033[1;31m✘ %s\033[0m\n' "$*" >&2; exit 1; }
usage() { awk 'NR > 1 { if (!/^#/) exit; sub(/^# ?/, ""); print }' "${BASH_SOURCE[0]}"; }
have() { command -v "$1" >/dev/null 2>&1; }
frage() { # Text -> 0 bei ja
  (( JA )) && return 0
  local a=""
  read -r -p "$1 [j/N] " a || true
  [[ "$a" =~ ^[jJyY] ]]
}

# --- Python-Helfer: Netze und Adressen werden nie mit Textvergleichen gerechnet ---------------
PYBIN="${PDH_PYTHON:-$(command -v python3 || true)}"
py() { PYTHONUTF8=1 "$PYBIN" -I -X utf8 -c "$@" | tr -d '\r'; }

netz_von() { py 'import ipaddress,sys; print(ipaddress.ip_interface(sys.argv[1]).network)' "$1" 2>/dev/null; }
im_netz() { # ADRESSE NETZ…: liegt die Adresse in einem der Netze?
  py '
import ipaddress,sys
a=ipaddress.ip_address(sys.argv[1])
ok=any(a.version==n.version and a in n for n in map(lambda s: ipaddress.ip_network(s,strict=False),sys.argv[2:]))
print(1 if ok else 0)' "$@" 2>/dev/null | grep -qx 1
}

# netze_lesen GAESTE OHNE EIGENES: JSON aus net_segments (Eingabe) → „+ Netz Name“ bzw. „- Netz Name (Grund)“
netze_lesen() {
  py '
import ipaddress,json,re,sys
gaeste=sys.argv[1]=="1"
def netz(s):
    return ipaddress.ip_interface(s.strip()).network
ohne=[netz(x) for x in sys.argv[2].split(",") if x.strip()]
seen=set()
if sys.argv[3]: seen.add(netz(sys.argv[3]))
for seg in json.load(sys.stdin):
    name=re.sub(r"[^\w .,/()-]+"," ",str(seg.get("name") or "")).strip() or "ohne Namen"
    if seg.get("vlan"): name+=" (VLAN %d)"%seg["vlan"]
    text=(str(seg.get("name") or "")+" "+str(seg.get("purpose") or "")).lower()
    gast=re.search(r"g(a|ae|ä)st|guest",text) is not None
    subs=[seg.get("subnet") or ""]+list(seg.get("extra") or [])
    if not any(s.strip() for s in subs):
        print("-\t-\t%s: ohne Subnetz im PDH eingetragen"%name); continue
    for s in subs:
        if not s.strip(): continue
        try: n=netz(s)
        except ValueError:
            print("-\t%s\t%s: kein gültiges Netz"%(re.sub(r"\s+"," ",s)[:40],name)); continue
        if n in seen: continue
        seen.add(n)
        eng=8<=n.prefixlen<=31 if n.version==4 else 48<=n.prefixlen<=127
        if any(n.version==o.version and n.overlaps(o) for o in ohne): print("-\t%s\t%s: mit --ohne ausgenommen"%(n,name))
        elif not eng or n.is_loopback or n.is_multicast or n.is_link_local or (n.version==4 and not n.is_private):
            print("-\t%s\t%s: kein eigenes Netz im Haus"%(n,name))
        elif gast and not gaeste: print("-\t%s\t%s: Gastnetz (freigeben mit --gaeste)"%(n,name))
        else: print("+\t%s\t%s"%(n,name))
' "$1" "$2" "$3"
}

# server_name in einer nginx-Datei: ALT durch NEU ersetzen (Modus neu) oder NEU daneben stellen (Modus beide)
nginx_aendern() { # MODUS ALT NEU DATEI
  py '
import os,re,shutil,sys
mode,alt,neu,p=sys.argv[1:5]
s=open(p,encoding="utf-8",errors="surrogateescape",newline="").read()
def f(m):
    names=m.group(2).split()
    if alt not in names: return m.group(0)
    out=[]
    for n in names:
        for x in ([n,neu] if mode=="beide" else [neu]) if n==alt else [n]:
            if x not in out: out.append(x)
    return m.group(1)+" ".join(out)+";"
t=re.sub(r"(?m)^([ \t]*server_name[ \t]+)([^;#]+);",f,s)
if t!=s:
    tmp=p+".pdh-neu" # erst fertig schreiben, dann in einem Schritt ersetzen
    shutil.copy2(p,tmp); st=os.stat(p)
    if hasattr(os,"chown"): os.chown(tmp,st.st_uid,st.st_gid)
    with open(tmp,"w",encoding="utf-8",errors="surrogateescape",newline="") as f: f.write(t); f.flush(); os.fsync(f.fileno())
    os.replace(tmp,p); print("geaendert")
' "$@"
}

# trusted_domains (JSON auf der Eingabe) → Befehle „set INDEX WERT“ / „delete INDEX“
nc_plan() { # MODUS ALT NEU
  py '
import json,sys
mode,alt,neu=sys.argv[1:4]
d=json.load(sys.stdin)
d={int(k):v for k,v in d.items()} if isinstance(d,dict) else dict(enumerate(d or []))
def host(v): return v.rsplit(":",1)[0] if v.count(":")==1 else v
have=set(d.values()); nxt=max(d,default=-1)+1
for i,v in sorted(d.items()):
    if not alt or host(v)!=alt: continue
    w=neu+v[len(alt):]
    if mode=="beide":
        if w not in have: print("set",nxt,w); have.add(w); nxt+=1
    elif w in have: print("delete",i)
    else: print("set",i,w); have.add(w)
if neu not in have: print("set",nxt,neu)
' "$@"
}

# --- Bestand ------------------------------------------------------------------------------------
occ() { timeout 60 runuser -u www-data -- php "$NC_DIR/occ" "$@" 2>/dev/null </dev/null; }
have_nc() { [[ -f "$NC_DIR/occ" ]]; }
nginx_dateien() {
  local f
  find -L "$R/etc/nginx/sites-enabled" "$R/etc/nginx/conf.d" -maxdepth 1 -type f 2>/dev/null |
    while read -r f; do readlink -f "$f"; done | sort -u
}
eigene_ips() { ip -4 -o addr show scope global | awk '{sub(/\/.*/,"",$4); print $4}'; }
stand() { sed -n "s/^$1=//p" "$STATE" 2>/dev/null | head -n 1; }
net_stand() { sed -n "s/^$1=//p" "$NET_STATE" 2>/dev/null | tail -n 1; } # doppelte Schlüssel: der letzte gilt
stand_schreiben() {
  printf 'alt=%s\nneu=%s\nsicherung=%s\nphase=%s\n' "$ALT" "$NEU" "$BK" "$1" >"$STATE.neu" && mv -f "$STATE.neu" "$STATE"
}

eigene_aenderung() { # wartet genau der Wechsel, den dieses Skript ausgelöst hat?
  [[ "$(net_stand state)" == pending && "$(net_stand by)" == pdh-ip-wechsel && "$(net_stand new_ip)" == "$NEU" ]]
}

im_verbund() { # 0 = Verbund (oder nicht feststellbar)
  [[ -f "$R/etc/pdh/ha/node.json" ]] || return 1
  local m
  m="$(timeout 20 "$PDHHA" status 2>/dev/null | sed -n 's/^Betriebsart: \([a-z]*\).*/\1/p')"
  [[ "$m" != einzel ]]
}

# alte Adressen, die nginx oder Nextcloud noch nennen, die der Server aber nicht mehr hat
alte_erkennen() {
  local f
  {
    nginx_dateien | while read -r f; do sed -nE 's/^[[:space:]]*server_name[[:space:]]+([^;#]+);.*/\1/p' "$f"; done | tr ' \t' '\n\n'
    if have_nc; then occ config:system:get trusted_domains; occ config:system:get overwrite.cli.url; fi
  } | grep -oE '(^|[^0-9.])([0-9]{1,3}\.){3}[0-9]{1,3}($|[^0-9.])' | grep -oE '([0-9]{1,3}\.){3}[0-9]{1,3}' |
    grep -v '^127\.' | sort -u | grep -vxFf <(eigene_ips; echo "$NEU") || true
}

ermittle_karte() {
  [[ -n "$IFACE" ]] || IFACE="$(ip -4 route show default | awk '{for(i=1;i<=NF;i++) if($i=="dev"){print $(i+1); exit}}')"
  [[ -n "$IFACE" ]] || fail "Keine Standardroute gefunden – bitte die Netzwerkkarte mit --if angeben."
  # /32 ist die mitwandernde Adresse von pdh-ha, nicht die Adresse des Servers
  CUR="$(ip -4 -o addr show dev "$IFACE" scope global | awk '$4 !~ /\/32$/ {print $4; exit}')"
  CUR_GW="$(ip -4 route show default dev "$IFACE" | awk '{print $3; exit}')"
  [[ -n "$CUR" ]] || fail "Keine IPv4-Adresse auf $IFACE gefunden."
}

pdh_port() {
  local p
  p="$(grep -hE '^PDH_SERVER_PORT=[0-9]+$' "$R/etc/pdh/pdh.env" 2>/dev/null | tail -n 1 | cut -d= -f2)"
  echo "${p:-8090}"
}

# --- Firewall -------------------------------------------------------------------------------------
FW_NETZE=() FW_TEXT=() FW_WEG=() SSH_VON=()
ufw_regeln() { ufw show added 2>/dev/null; }

firewall_planen() { # EIGENES-NETZ
  local eigen="$1" json z net txt p plan
  FW_NETZE=("$eigen") FW_TEXT=("eigenes Netz des Servers") FW_WEG=()
  mapfile -t SSH_PORTS < <(sshd -T 2>/dev/null | awk '$1=="port"{print $2}' | sort -un)
  (( ${#SSH_PORTS[@]} )) || SSH_PORTS=(22)
  # Ports: Web, PDH und was für das PDH schon freigegeben ist (z. B. MQTT)
  mapfile -t PORTS < <({
    printf '80\n443\n%s\n' "$(pdh_port)"
    ufw_regeln | sed -nE "s/^ufw allow from [^ ]+ to any port ([0-9]+) proto tcp comment 'PDH .*/\1/p"
  } | grep -vxFf <(printf '%s\n' "${SSH_PORTS[@]}") | sort -un)
  json="$(cd / && timeout 30 runuser -u postgres -- psql -X -At -d "${PDH_DB:-pdh}" -c \
    "SELECT coalesce(json_agg(json_build_object('name',name,'purpose',purpose,'vlan',vlan_id,'subnet',subnet,'extra',extra_subnets) ORDER BY vlan_id NULLS FIRST,name),'[]') FROM net_segments" 2>/dev/null </dev/null)"
  if [[ -z "$json" ]]; then
    warn "Die VLANs ließen sich nicht aus der Datenbank des PDH lesen – es bleibt beim eigenen Netz und --netze."
    json='[]'
  elif [[ "$json" == '[]' ]]; then
    warn "Im PDH ist kein Netz eingetragen (Verwaltung → Netzwerk). Freigegeben werden nur das eigene Netz und --netze."
  fi
  plan="$(netze_lesen "$GAESTE" "$OHNE" "$eigen" <<<"$json")" || fail "Die Netze aus dem PDH ließen sich nicht auswerten – es wurde nichts geändert."
  while IFS=$'\t' read -r z net txt; do
    case "$z" in
      +) FW_NETZE+=("$net"); FW_TEXT+=("$txt") ;;
      -) FW_WEG+=("$net – $txt") ;;
    esac
  done <<<"$plan"
  for p in ${NETZE//,/ }; do
    net="$(netz_von "$p")"
    [[ " ${FW_NETZE[*]} " == *" $net "* ]] || { FW_NETZE+=("$net"); FW_TEXT+=("mit --netze angegeben"); }
  done
  if ip link show tailscale0 >/dev/null 2>&1; then FW_NETZE+=("$TAILNET"); FW_TEXT+=("Tailscale"); fi
  SSH_VON=("$eigen")
  if (( SSH_VLANS )); then SSH_VON=("${FW_NETZE[@]}"); fi
  if [[ " ${FW_NETZE[*]} " == *" $TAILNET "* && " ${SSH_VON[*]} " != *" $TAILNET "* ]]; then SSH_VON+=("$TAILNET"); fi
  # gerade offene SSH-Verbindungen nie aussperren
  while read -r p; do
    [[ -n "$p" ]] || continue
    im_netz "$p" "${SSH_VON[@]}" || SSH_VON+=("$p")
  done < <(for p in "${SSH_PORTS[@]}"; do ss -tnH state established "( sport = :$p )" 2>/dev/null; done | awk '{print $NF}' |
    sed -E 's/:[0-9]+$//; s/^\[//; s/\]$//; s/^::ffff://; s/%.*//' | sort -u)
}

firewall_zeigen() {
  local i
  echo "  Firewall:"
  for i in "${!FW_NETZE[@]}"; do printf '    frei   %-22s %s\n' "${FW_NETZE[$i]}" "${FW_TEXT[$i]}"; done
  for i in ${FW_WEG[@]+"${FW_WEG[@]}"}; do printf '    nicht  %s\n' "$i"; done
  echo "    Ports: ${PORTS[*]}; SSH (${SSH_PORTS[*]}) nur aus: ${SSH_VON[*]}"
}

firewall_setzen() {
  local n p out
  if ! have ufw; then warn "ufw ist nicht installiert – keine Firewall-Regeln gesetzt."; return 0; fi
  for n in "${FW_NETZE[@]}"; do
    for p in "${PORTS[@]}"; do
      out="$(ufw allow from "$n" to any port "$p" proto tcp comment "PDH $n" 2>&1)" || { warn "Regel $n Port $p nicht gesetzt: $out"; return 1; }
    done
  done
  for n in "${SSH_VON[@]}"; do
    for p in "${SSH_PORTS[@]}"; do
      out="$(ufw allow from "$n" to any port "$p" proto tcp comment "PDH $n" 2>&1)" || { warn "SSH-Regel $n nicht gesetzt: $out"; return 1; }
    done
  done
  ok "Firewall-Regeln für ${#FW_NETZE[@]} Netze gesetzt."
  ufw status 2>/dev/null | grep -q '^Status: active' ||
    warn "Die Firewall (ufw) ist ausgeschaltet – die Regeln wirken erst nach: sudo ufw enable"
  return 0
}

# Regeln des PDH für Netze, die weder eigen noch im PDH eingetragen sind: einzeln anbieten, nie von selbst löschen
firewall_aufraeumen() {
  local n net port
  local -a alle ports
  if ! have ufw || (( JA )); then return 0; fi
  mapfile -t alle < <(ufw_regeln | sed -nE "s/^ufw allow from ([^ ]+) to any port [0-9]+ proto tcp comment 'PDH .*/\1/p" | sort -u)
  for n in ${alle[@]+"${alle[@]}"}; do
    [[ " ${FW_NETZE[*]} ${SSH_VON[*]} " == *" $n "* ]] && continue
    frage "Firewall: $n ist kein Netz aus dem PDH (mehr). Freigabe dafür löschen?" || continue
    mapfile -t ports < <(ufw_regeln | sed -nE "s/^ufw allow from ([^ ]+) to any port ([0-9]+) proto tcp comment 'PDH .*/\1 \2/p" |
      while read -r net port; do [[ "$net" == "$n" ]] && echo "$port"; done)
    for port in ${ports[@]+"${ports[@]}"}; do
      ufw --force delete allow from "$n" to any port "$port" proto tcp >/dev/null 2>&1 </dev/null || warn "Regel $n Port $port ließ sich nicht löschen."
    done
    ok "Freigabe für $n gelöscht."
  done
  return 0
}

# --- Dienste -------------------------------------------------------------------------------------
nginx_zurueck() {
  local i f
  [[ -f "$BK/nginx.liste" ]] || return 0
  while IFS=$'\t' read -r i f; do cp -p "$BK/nginx/$i" "$f"; done <"$BK/nginx.liste"
}

dienste_anpassen() { # MODUS (beide|neu)
  local mode="$1" f i n=0 art idx wert url neuurl alt json plan rc=0
  if [[ ! -f "$BK/nginx.liste" ]]; then
    mkdir -p "$BK/nginx"
    i=0
    while read -r f; do
      [[ -n "$f" ]] || continue
      i=$((i+1))
      cp -p "$f" "$BK/nginx/$i" && printf '%s\t%s\n' "$i" "$f" >>"$BK/nginx.liste" || { warn "Sicherung von $f nicht möglich."; return 1; }
    done < <(nginx_dateien)
  fi
  for alt in ${ALT//,/ }; do
    while read -r f; do
      [[ -z "$f" || -z "$(nginx_aendern "$mode" "$alt" "$NEU" "$f")" ]] || n=$((n+1))
    done < <(nginx_dateien)
  done
  if (( n )); then
    if nginx -t >/dev/null 2>&1; then
      if systemctl reload nginx; then ok "nginx angepasst und neu geladen."; else warn "nginx ließ sich nicht neu laden."; rc=1; fi
    else
      nginx_zurueck
      warn "nginx meldet einen Fehler – alte Dateien zurückgelegt. Bitte 'sudo nginx -t' ansehen."
      rc=1
    fi
  fi
  have_nc || return "$rc"
  local -a alte=()
  read -r -a alte <<<"${ALT//,/ }"
  (( ${#alte[@]} )) || alte=("")
  for alt in "${alte[@]}"; do
    json="$(occ config:system:get trusted_domains --output=json)"
    if [[ "$json" != [\[\{]* ]]; then warn "Nextcloud antwortet nicht – trusted_domains bitte von Hand anpassen."; return 1; fi
    [[ -e "$BK/trusted_domains.json" ]] || printf '%s\n' "$json" >"$BK/trusted_domains.json"
    plan="$(nc_plan "$mode" "$alt" "$NEU" <<<"$json")" || { warn "trusted_domains der Nextcloud ließ sich nicht auswerten – bitte von Hand anpassen."; return 1; }
    while read -r art idx wert; do
      case "$art" in
        set) occ config:system:set trusted_domains "$idx" --value="$wert" >/dev/null || rc=1 ;;
        delete) occ config:system:delete trusted_domains "$idx" >/dev/null || rc=1 ;;
      esac
    done <<<"$plan"
    [[ "$mode" == neu && -n "$alt" ]] || continue
    for wert in overwrite.cli.url overwritehost; do
      url="$(occ config:system:get "$wert")"
      [[ -n "$url" ]] || continue
      neuurl="$(py 'import re,sys; print(re.sub(r"(?<![0-9.])"+re.escape(sys.argv[2])+r"(?![0-9.])",sys.argv[3],sys.argv[1]))' "$url" "$alt" "$NEU")"
      if [[ -n "$neuurl" && "$neuurl" != "$url" ]]; then
        grep -qs "^$wert=" "$BK/nextcloud.liste" || printf '%s=%s\n' "$wert" "$url" >>"$BK/nextcloud.liste"
        occ config:system:set "$wert" --value="$neuurl" >/dev/null || rc=1
      fi
    done
  done
  if (( rc )); then warn "nginx oder Nextcloud ließ sich nicht vollständig anpassen."; else ok "Nextcloud kennt die Adresse $NEU."; fi
  return "$rc"
}

# Adressen aus fremden netplan-Dateien übernehmen: pdh-static-ip.sh ändert nur, wenn keine andere Datei
# dieser Karte IPv4 vorgibt. Der jetzige Stand kommt unverändert in die Datei des PDH; angewendet wird hier nichts.
netplan_uebernehmen() {
  local out dns f
  out="$(py '
import glob,os,re,sys
try: import yaml
except ImportError: print("fehler\tpython3-yaml fehlt (sudo apt install python3-yaml)"); sys.exit()
d,card=sys.argv[1:3]
v4=re.compile(r"^(\d{1,3}\.){3}\d{1,3}(/\d+)?$")
plan=[]
for p in sorted(glob.glob(d+"/*.yaml")):
    if os.path.basename(p)=="90-pdh-static.yaml": continue
    try: y=yaml.safe_load(open(p,encoding="utf-8")) or {}
    except Exception: print("fehler\t%s ist nicht lesbar"%p); sys.exit()
    c=((y.get("network") or {}).get("ethernets") or {}).get(card)
    if not isinstance(c,dict): continue
    ch=False
    if "gateway4" in c: del c["gateway4"]; ch=True
    if isinstance(c.get("addresses"),list):
        r=[a for a in c["addresses"] if not v4.match(str(next(iter(a)) if isinstance(a,dict) else a))]
        if r!=c["addresses"]:
            if len(c["addresses"])-len(r)>1: print("fehler\t%s gibt der Karte mehrere IPv4-Adressen – bitte von Hand einstellen"%p); sys.exit()
            ch=True; c["addresses"]=r
            if not r: del c["addresses"]
    if isinstance(c.get("routes"),list):
        keep=[]
        for r in c["routes"]:
            via=str(r.get("via","")); to=str(r.get("to",""))
            if v4.match(via) or v4.match(to):
                if to not in ("default","0.0.0.0/0"): print("fehler\t%s enthält eine eigene Route nach %s – bitte von Hand einstellen"%(p,to)); sys.exit()
                ch=True
            else: keep.append(r)
        if keep: c["routes"]=keep
        else: del c["routes"]
    ns=c.get("nameservers")
    if isinstance(ns,dict) and isinstance(ns.get("addresses"),list):
        r=[a for a in ns["addresses"] if not v4.match(str(a))]
        if r!=ns["addresses"]:
            ch=True; ns["addresses"]=r
            if not r: del ns["addresses"]
            if not ns: del c["nameservers"]
    if ch: plan.append((p,y))
for p,y in plan:
    fd=os.open(p+".pdh-neu",os.O_WRONLY|os.O_CREAT|os.O_TRUNC,0o600)
    with os.fdopen(fd,"w",encoding="utf-8",newline="\n") as f:
        f.write("# IPv4 dieser Karte steht in 90-pdh-static.yaml (pdh-ip-wechsel.sh)\n"); yaml.safe_dump(y,f,sort_keys=False,allow_unicode=True)
    print("datei\t"+p)
' "$NETPLAN_DIR" "$IFACE")"
  if [[ "$out" == *fehler$'\t'* ]]; then rm -f "$NETPLAN_DIR"/*.pdh-neu; fail "${out##*fehler$'\t'}. Es wurde keine Adresse geändert."; fi
  [[ -n "$out" ]] || return 0
  if [[ -z "$CUR_GW" ]] || ! im_netz "$CUR_GW" "$(netz_von "$CUR")"; then
    rm -f "$NETPLAN_DIR"/*.pdh-neu
    fail "Das jetzige Gateway (${CUR_GW:-keins}) liegt nicht im Netz der jetzigen Adresse $CUR – bitte von Hand einstellen. Es wurde keine Adresse geändert."
  fi
  if [[ -f "$NETPLAN_DIR/90-pdh-static.yaml" ]] && ! grep -qF -- "[$CUR]" "$NETPLAN_DIR/90-pdh-static.yaml"; then
    rm -f "$NETPLAN_DIR"/*.pdh-neu
    fail "$NETPLAN_DIR/90-pdh-static.yaml und eine andere Datei geben der Karte verschiedene Adressen – bitte von Hand bereinigen. Es wurde keine Adresse geändert."
  fi
  mkdir -p "$BK/netplan" && cp -p "$NETPLAN_DIR"/*.yaml "$BK/netplan/" ||
    { rm -f "$NETPLAN_DIR"/*.pdh-neu; fail "Sicherung der Netzwerkdateien nicht möglich – es wurde keine Adresse geändert."; }
  dns="$(resolvectl dns "$IFACE" 2>/dev/null | tr ' ' '\n' | grep -E '^([0-9]{1,3}\.){3}[0-9]{1,3}$' | head -n 3 | paste -sd, -)"
  UEBERNOMMEN=1
  # Reihenfolge: erst steht die jetzige Adresse vollständig in der Datei des PDH, dann entfällt sie in den anderen.
  # Ein Abbruch dazwischen lässt sie höchstens doppelt stehen, nie fehlen.
  f="$NETPLAN_DIR/90-pdh-static.yaml"
  if [[ ! -f "$f" ]]; then
    ( umask 077; source "$STATIC"; static_yaml "$IFACE" "$CUR" "$CUR_GW" "${dns:-$CUR_GW}" >"$f.pdh-neu" )
    if ! grep -qF -- "[$CUR]" "$f.pdh-neu" || ! chmod 600 "$f.pdh-neu" || ! sync "$f.pdh-neu" || ! mv -f "$f.pdh-neu" "$f"; then
      rm -f "$NETPLAN_DIR"/*.pdh-neu
      fail "$f ließ sich nicht schreiben – es wurde keine Adresse geändert."
    fi
  fi
  while IFS=$'\t' read -r _ f; do
    sync "$f.pdh-neu"
    mv -f "$f.pdh-neu" "$f" || { rm -f "$NETPLAN_DIR"/*.pdh-neu; netplan_zurueck; fail "$f ließ sich nicht schreiben – es wurde keine Adresse geändert."; }
  done <<<"$out"
  if ! netplan generate >/dev/null 2>&1 || ! netplan get "ethernets.$IFACE" 2>/dev/null | grep -qF -- "$CUR"; then
    netplan_zurueck
    fail "netplan nimmt die übernommene Einstellung nicht an – alte Dateien zurückgelegt, es wurde keine Adresse geändert."
  fi
}
netplan_zurueck() {
  (( UEBERNOMMEN )) || return 0
  [[ -f "$BK/netplan/90-pdh-static.yaml" ]] || rm -f "$NETPLAN_DIR/90-pdh-static.yaml"
  cp -p "$BK"/netplan/*.yaml "$NETPLAN_DIR/"
  netplan generate >/dev/null 2>&1
  UEBERNOMMEN=0
}

# --- Prüfen ---------------------------------------------------------------------------------------
port_offen() { timeout 5 bash -c "exec 3<>/dev/tcp/$1/$2" 2>/dev/null; }
gut() { printf '  \033[1;32mok\033[0m       %s\n' "$*"; }
schlecht() { printf '  \033[1;31mFEHLER\033[0m   %s\n' "$*"; FEHLER=1; }
hinweis() { printf '  \033[1;33mHinweis\033[0m  %s\n' "$*"; }

pruefen() {
  local p code v h
  FEHLER=0
  echo
  info "Prüfung: $CUR auf $IFACE, Gateway ${CUR_GW:-keins}"
  if [[ -n "$CUR_GW" ]] && ping -c 2 -W 2 "$CUR_GW" >/dev/null 2>&1; then gut "Gateway $CUR_GW antwortet"; else hinweis "Gateway ${CUR_GW:-keins} antwortet nicht auf Ping"; fi
  if timeout 8 getent hosts github.com >/dev/null 2>&1; then gut "Namen werden aufgelöst (DNS)"; else schlecht "DNS löst keine Namen auf"; fi
  if port_offen 1.1.1.1 443; then gut "Internet (Port 443) erreichbar"; else schlecht "Internet auf Port 443 nicht erreichbar"; fi
  if systemctl cat cloudflared.service >/dev/null 2>&1; then
    if [[ "$(systemctl is-active cloudflared 2>/dev/null)" == active ]]; then gut "Cloudflare-Tunnel läuft"
    elif port_offen 198.41.192.7 7844; then schlecht "Cloudflare-Tunnel läuft nicht, Port 7844 ist aber offen: sudo systemctl restart cloudflared"
    else schlecht "Cloudflare-Tunnel läuft nicht: Der Router ${CUR_GW:-} sperrt Port 7844 ins Internet (TCP und UDP freigeben)"; fi
  fi
  p="$(pdh_port)"
  code="$(curl -sS -m 8 -o /dev/null -w '%{http_code}' "http://${CUR%/*}:$p/health" 2>/dev/null)"
  if [[ "$code" == 200 ]]; then gut "PDH antwortet: http://${CUR%/*}:$p"; else schlecht "PDH antwortet nicht unter http://${CUR%/*}:$p"; fi
  if have nginx; then if nginx -t >/dev/null 2>&1; then gut "nginx-Einstellung in Ordnung"; else schlecht "nginx-Einstellung fehlerhaft (sudo nginx -t)"; fi; fi
  if have_nc; then
    if occ config:system:get trusted_domains | grep -qxF "${CUR%/*}"; then gut "Nextcloud kennt ${CUR%/*}"; else hinweis "Nextcloud kennt ${CUR%/*} nicht (trusted_domains)"; fi
  fi
  if have ufw; then
    if ufw status 2>/dev/null | grep -q '^Status: active'; then gut "Firewall (ufw) ist eingeschaltet"; else hinweis "Firewall (ufw) ist ausgeschaltet"; fi
    v="$(journalctl -k --since '-30 min' --no-pager 2>/dev/null | grep 'UFW BLOCK' | grep "DPT=$p " | grep -oE 'SRC=[0-9.]+' | sort | uniq -c | sort -rn | head -n 5 | awk '{sub(/SRC=/,"",$2); printf "%s (%s mal) ",$2,$1}')"
    [[ -z "$v" ]] || hinweis "In den letzten 30 Minuten am PDH abgewiesen: $v– Netz unter Verwaltung → Netzwerk eintragen und --vlans ausführen"
  fi
  v="$(journalctl -u pdh-wireguard --since '-5 min' --no-pager 2>/dev/null | grep -oE '[a-z0-9]+ nicht gestartet: .*' | tail -n 1)"
  [[ -z "$v" ]] || hinweis "VPN-Tunnel $v – dieses Netz im PDH aus dem Tunnel nehmen"
  for h in ${ALT//,/ }; do
    # nur die Namen der Einstellungen, nie deren Werte
    v="$(cd / && timeout 30 runuser -u postgres -- psql -X -At -d "${PDH_DB:-pdh}" -v a="$h" 2>/dev/null <<'SQL'
SELECT string_agg(DISTINCT key, ', ') FROM (SELECT key, value::text v FROM server_settings UNION ALL SELECT key, value::text FROM app_settings) s
 WHERE position(:'a' in v) > 0;
SQL
)"
    [[ -z "$v" ]] || hinweis "Diese Einstellungen des PDH nennen noch $h: $v"
    v="$(grep -lsF -- "$h" "$R/etc/hosts" "$R"/etc/systemd/system/*.service "$R"/etc/mosquitto/*.conf 2>/dev/null | paste -sd' ' -)"
    [[ -z "$v" ]] || hinweis "Diese Dateien nennen noch $h: $v"
  done
  return "$FEHLER"
}

selbst_erledigen() {
  echo
  info "Das geht nur von Hand:"
  echo "  - Router: die Adresse $NEU für diesen Server reservieren (nicht im DHCP-Bereich)."
  echo "  - Router und DNS: Einträge, die noch auf ${ALT:-die alte Adresse} zeigen, auf $NEU ändern."
  echo "  - Geräte, Steuerungen und Terminals, in denen die alte Adresse fest eingetragen ist."
}

# --- Abläufe --------------------------------------------------------------------------------------
sicherung_anlegen() {
  BK="$R/var/backups/pdh-ip/$(date +%Y%m%d-%H%M%S)"
  mkdir -p "$BK" && chmod 700 "$BK" || fail "Sicherungsordner $BK nicht anlegbar – es wurde nichts geändert."
  if have ufw; then ufw_regeln >"$BK/ufw.txt"; fi
}

wechseln() {
  local net a out rc=0
  [[ "$(net_stand state)" != pending ]] || fail "Eine Adressänderung wartet noch auf Bestätigung – erst --bestaetigen oder --zurueck."
  if (( ! NUR_DIENSTE )) && [[ -z "$NEU_CIDR" ]]; then
    (( ! JA )) || fail "Bitte --neu ADRESSE/PRÄFIX oder --nur-dienste angeben."
    echo "Jetzt: $CUR auf $IFACE, Gateway ${CUR_GW:-keins}"
    read -r -p "Neue Adresse mit Präfix, z. B. 192.0.2.21/24 (ENTER = $CUR ist schon richtig): " NEU_CIDR || true
    if [[ -n "$NEU_CIDR" && "$NEU_CIDR" != "$CUR" ]]; then
      [[ -n "$GW" ]] || read -r -p "Gateway: " GW || true
      [[ -n "$DNS" ]] || read -r -p "DNS-Server (ENTER = $GW): " DNS || true
    fi
  fi
  if [[ -z "$NEU_CIDR" ]] || [[ "$NEU_CIDR" == "$CUR" && ( -z "$GW" || "$GW" == "$CUR_GW" ) && -z "$DNS" ]]; then NUR_DIENSTE=1; fi
  (( ! NUR_DIENSTE )) || NEU_CIDR="$CUR"
  [[ "$NEU_CIDR" =~ ^([0-9]{1,3}\.){3}[0-9]{1,3}/[0-9]{1,2}$ ]] || fail "Bitte die Adresse mit Präfix angeben, z. B. 192.0.2.21/24."
  net="$(netz_von "$NEU_CIDR")"
  [[ -n "$net" ]] || fail "Ungültige Adresse: $NEU_CIDR"
  NEU="${NEU_CIDR%/*}"
  if (( ! NUR_DIENSTE )); then
    [[ -n "$GW" ]] || fail "Bitte das Gateway mit --gw angeben."
    im_netz "$GW" "$net" || fail "Das Gateway $GW liegt nicht im Netz $net."
    DNS="${DNS:-$GW}"
    [[ -f "$STATIC" ]] || fail "$STATIC fehlt."
  fi
  if im_verbund; then fail "Dieser Server gehört zu einem Ausfallschutz-Verbund – die Adresse bitte unter Verwaltung → Netzwerk ändern. Es wurde nichts geändert."; fi
  if [[ -z "$ALT" ]]; then
    if (( NUR_DIENSTE )); then ALT="$(alte_erkennen | paste -sd, -)"; elif [[ "${CUR%/*}" != "$NEU" ]]; then ALT="${CUR%/*}"; fi
  fi
  for a in ${ALT//,/ }; do [[ "$a" != */* && -n "$(netz_von "$a")" ]] || fail "Ungültige alte Adresse: $a"; done
  firewall_planen "$net"

  info "Plan"
  if (( NUR_DIENSTE )); then
    echo "  Adresse:  $CUR bleibt"
  else
    echo "  Adresse:  $CUR → $NEU_CIDR auf $IFACE"
    echo "  Gateway:  ${CUR_GW:-keins} → $GW, DNS $DNS"
  fi
  if [[ -n "$ALT" ]]; then echo "  nginx und Nextcloud: ${ALT//,/, } → $NEU"; else echo "  nginx und Nextcloud: keine alte Adresse gefunden"; fi
  firewall_zeigen
  echo
  frage "So ausführen?" || fail "Abgebrochen – nichts geändert."
  sicherung_anlegen
  firewall_setzen || fail "Die Firewall-Regeln ließen sich nicht setzen – die Adresse wurde nicht geändert."
  if (( NUR_DIENSTE )); then
    dienste_anpassen neu || rc=1
    stand_schreiben fertig
    firewall_aufraeumen
    echo "  Sicherung der alten Einstellungen: $BK"
    pruefen || true
    selbst_erledigen
    return "$rc"
  fi
  netplan_uebernehmen
  if ! dienste_anpassen beide; then
    netplan_zurueck
    stand_schreiben fehlgeschlagen
    fail "nginx oder Nextcloud ließ sich nicht anpassen – die Adresse wurde nicht geändert. Zurücknehmen: sudo bash $0 --zurueck"
  fi
  stand_schreiben wartet || { netplan_zurueck; fail "$STATE ließ sich nicht schreiben – die Adresse wurde nicht geändert."; }
  echo
  info "Jetzt wechselt die Adresse. Eine SSH-Verbindung über ${CUR%/*} bricht dabei ab – das ist normal."
  echo "  Danach neu anmelden:  ssh ${SUDO_USER:-BENUTZER}@$NEU"
  echo "  und bestätigen:       sudo bash $HERE/$(basename "$0") --bestaetigen"
  echo "  Ohne Bestätigung kommt nach $SEK Sekunden die alte Adresse von selbst zurück."
  trap '' HUP PIPE INT TERM
  out="$(bash "$STATIC" --auto --change --if "$IFACE" --ip "$NEU_CIDR" --gw "$GW" --dns "$DNS" --rollback "$SEK" --by pdh-ip-wechsel 2>&1 9>&-)"
  rc=$?
  printf '%s\n' "$out" 2>/dev/null || true
  if (( rc )); then
    if [[ "$(net_stand state)" != pending ]]; then netplan_zurueck; fi
    stand_schreiben fehlgeschlagen
    fail "Die Adresse wurde nicht gewechselt. nginx und Nextcloud kennen vorsorglich beide Adressen; zurücknehmen mit --zurueck."
  fi
  ok "Adresse gewechselt. Bitte jetzt mit --bestaetigen behalten."
}

bestaetigen() {
  local id d antwort=0
  local -a args=(--confirm --by pdh-ip-wechsel)
  ALT="$(stand alt)" NEU="$(stand neu)" BK="$(stand sicherung)"
  [[ "$(stand phase)" == wartet ]] || fail "Es wartet kein Wechsel auf Bestätigung."
  if eigene_aenderung; then
    id="$(net_stand id)"
    case "$(net_stand dns_check)" in
      pending|warn)
        for d in $(net_stand dns_list | tr ',' ' '); do port_offen "$d" 53 && antwort=1; done
        if (( ! antwort )) && timeout 8 getent hosts github.com >/dev/null 2>&1; then antwort=1; fi
        if (( antwort )); then
          bash "$STATIC" --dns-result ok --id "$id" >/dev/null 2>&1 9>&-
        else
          bash "$STATIC" --dns-result warn --id "$id" --msg "keine Antwort" >/dev/null 2>&1 9>&-
          frage "Die DNS-Server antworten nicht. Neue Adresse trotzdem behalten?" || fail "Nicht bestätigt – nach Ablauf der Frist kommt die alte Adresse zurück."
          args+=(--accept-dns)
        fi ;;
    esac
    bash "$STATIC" "${args[@]}" --id "$id" 9>&- || fail "Nicht bestätigt – siehe Meldung oben."
    [[ "$(net_stand state)" == confirmed ]] || fail "Die Bestätigung kam nicht an – bitte sofort noch einmal ausführen, sonst kommt die alte Adresse zurück."
  elif [[ "$(net_stand state)" == pending ]]; then
    fail "Es wartet eine andere Adressänderung (Seite „Netzwerk“) – bitte dort bestätigen."
  elif ! eigene_ips | grep -qxF "$NEU"; then
    stand_schreiben zurueckgefallen
    fail "Die Frist war abgelaufen, die alte Adresse gilt wieder. Bitte den Wechsel neu starten."
  fi
  ermittle_karte
  dienste_anpassen neu || warn "Die alte Adresse steht noch in nginx oder Nextcloud – später mit --nur-dienste nachholen."
  stand_schreiben fertig
  firewall_planen "$(netz_von "$CUR")"
  firewall_aufraeumen
  ok "Der Server bleibt unter $NEU. Sicherung der alten Einstellungen: $BK"
  pruefen || true
  selbst_erledigen
}

zurueck() {
  local json w k rc=0
  ALT="$(stand alt)" NEU="$(stand neu)" BK="$(stand sicherung)"
  [[ -n "$BK" && -d "$BK" ]] || fail "Es gibt keinen Wechsel, der sich zurücknehmen lässt."
  frage "nginx und Nextcloud auf den Stand vor dem Wechsel zurücksetzen?" || fail "Abgebrochen – nichts geändert."
  trap '' HUP PIPE INT TERM
  if have nginx && [[ -f "$BK/nginx.liste" ]]; then
    nginx_zurueck
    if nginx -t >/dev/null 2>&1 && systemctl reload nginx; then :; else warn "nginx meldet einen Fehler (sudo nginx -t)."; rc=1; fi
  fi
  if have_nc && [[ -f "$BK/trusted_domains.json" ]]; then
    json="$(cat "$BK/trusted_domains.json")"
    if ! occ config:system:set trusted_domains --type=json --value="$json" >/dev/null; then # ältere Nextcloud: einzeln
      w="$(occ config:system:get trusted_domains --output=json)"
      while IFS=$'\t' read -r k w; do
        if [[ -n "$w" ]]; then occ config:system:set trusted_domains "$k" --value="$w" >/dev/null || rc=1
        else occ config:system:delete trusted_domains "$k" >/dev/null || rc=1; fi
      done < <(py '
import json,sys
f=lambda d: {str(k):v for k,v in (d.items() if isinstance(d,dict) else enumerate(d))}
d=f(json.load(sys.stdin)); jetzt=f(json.loads(sys.argv[1] or "[]"))
for k,v in d.items(): print("%s\t%s"%(k,v))
for k in jetzt:
    if k not in d: print("%s\t"%k)' "$w" <<<"$json")
    fi
    if [[ -f "$BK/nextcloud.liste" ]]; then
      while IFS= read -r w; do occ config:system:set "${w%%=*}" --value="${w#*=}" >/dev/null || rc=1; done <"$BK/nextcloud.liste"
    fi
  fi
  if eigene_aenderung; then bash "$STATIC" --restore 9>&- || rc=1; fi
  stand_schreiben zurueckgenommen
  (( ! rc )) || fail "Nicht alles ließ sich zurücknehmen – Sicherung: $BK"
  ok "nginx und Nextcloud stehen wieder auf dem alten Stand. Die Firewall-Regeln bleiben (vorheriger Stand: $BK/ufw.txt)."
  if eigene_ips | grep -qxF "$NEU"; then warn "Die Adresse $NEU bleibt – sie war schon bestätigt. Eine andere stellst du mit --neu ein."; fi
}

main() {
  local mode=wechseln n
  IFACE="" CUR="" CUR_GW="" NEU_CIDR="" NEU="" GW="" DNS="" ALT="" NETZE="" OHNE="" BK=""
  GAESTE=0 SSH_VLANS=0 SEK=300 JA=0 NUR_DIENSTE=0 UEBERNOMMEN=0 PORTS=() SSH_PORTS=(22) FEHLER=0
  while [[ $# -gt 0 ]]; do
    case "$1" in
      --neu|--gw|--dns|--alt|--netze|--ohne|--if|--sekunden)
        [[ $# -ge 2 && -n "$2" ]] || fail "$1 braucht einen Wert."
        case "$1" in
          --neu) NEU_CIDR="$2" ;; --gw) GW="$2" ;; --dns) DNS="$2" ;; --alt) ALT="$2" ;; --netze) NETZE="$2" ;;
          --ohne) OHNE="$2" ;; --if) IFACE="$2" ;; --sekunden) SEK="$2" ;;
        esac
        shift 2 ;;
      --nur-dienste) NUR_DIENSTE=1; shift ;;
      --vlans|--pruefen|--bestaetigen|--zurueck) mode="${1#--}"; shift ;;
      --gaeste) GAESTE=1; shift ;;
      --ssh-vlans) SSH_VLANS=1; shift ;;
      --ja) JA=1; shift ;;
      -h|--hilfe|--help) usage; exit 0 ;;
      *) usage; fail "Unbekannte Option: $1" ;;
    esac
  done
  if ! [[ "$SEK" =~ ^[1-9][0-9]{1,3}$ ]] || (( SEK < 60 || SEK > 3600 )); then fail "--sekunden: 60 bis 3600."; fi
  if (( NUR_DIENSTE )) && [[ -n "$NEU_CIDR" ]]; then fail "--neu und --nur-dienste nicht zusammen angeben."; fi
  [[ -n "$PYBIN" ]] || fail "python3 fehlt (sudo apt install python3)."
  [[ -n "$R" || $EUID -eq 0 ]] || fail "Bitte mit sudo ausführen: sudo bash $0"
  for n in ${NETZE//,/ } ${OHNE//,/ }; do [[ -n "$(netz_von "$n")" ]] || fail "Ungültiges Netz: $n (Beispiel 10.1.3.0/24)"; done
  mkdir -p "$STATE_DIR" && chmod 700 "$STATE_DIR" || fail "$STATE_DIR ist nicht anlegbar."
  if have flock; then
    exec 9>"$STATE_DIR/sperre"
    flock -n 9 || fail "Das Skript läuft gerade schon in einem anderen Fenster."
  fi
  case "$mode" in
    bestaetigen) bestaetigen ;;
    zurueck) zurueck ;;
    pruefen)
      ermittle_karte
      NEU="${CUR%/*}"
      [[ -n "$ALT" ]] || ALT="$(alte_erkennen | paste -sd, -)"
      pruefen ;;
    vlans)
      ermittle_karte
      firewall_planen "$(netz_von "$CUR")"
      info "Plan"
      firewall_zeigen
      echo
      frage "So freigeben?" || fail "Abgebrochen – nichts geändert."
      sicherung_anlegen
      firewall_setzen || exit 1
      firewall_aufraeumen ;;
    *) ermittle_karte; wechseln ;;
  esac
}

if [[ "${BASH_SOURCE[0]}" == "$0" ]]; then main "$@"; fi
