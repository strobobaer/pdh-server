#!/usr/bin/env bash
# pdh-internet – Stammzertifikate für den Internetzugang dieses Servers (PDH, Einzelserver).
# Vom Update-Agenten nach /usr/local/sbin/pdh-internet gelegt und aufgerufen (cmd/update-agent/internet.go).
#
# Von Hand am Server, auch ohne Internet und ohne laufendes PDH:
#   sudo pdh-internet status     Stand anzeigen
#   sudo pdh-internet zurueck    letzte Änderung zurücknehmen
#   sudo pdh-internet aus        alles entfernen, was das PDH hier eingetragen hat
# Mit „--docker“ hinter „zurueck“ oder „aus“ startet auch Docker neu (Zusatzdienste sind dann kurz weg).
#
# Reihenfolge beim Anwenden: Sperre, Prüfung vorher, Sicherung, Zustand, Wecker, dann erst schreiben. Der Wecker ist eine
# Einheit auf der Platte und übersteht einen Neustart. Wer anwendet, hält die Sperre; ist sie frei und der Zustand
# trotzdem „applying“, wurde der Lauf abgebrochen – der Wecker nimmt ihn dann sofort zurück.
# Angefasst wird nur Eigenes: Dateien mit der Zeile $MARK. Fremde Dateien bleiben immer liegen.
# Gelöscht wird nur mit festem Pfad oder ${NAME:?} – eine leere Variable bricht ab, statt etwas anderes zu treffen.
set -uo pipefail
export LC_ALL=C.UTF-8 PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
umask 077

ETC=/etc/pdh/internet
VAR=/var/lib/pdh-internet
JOB=/run/pdh-internet
SYS=/usr/local/share/ca-certificates
BUNDLE=/etc/ssl/certs/ca-certificates.crt
SELF=/usr/local/sbin/pdh-internet
UNITS=/etc/systemd/system
WATCH=pdh-internet-wecker
MARK="# PDH-Internetzugang: vom PDH angelegt, nicht von Hand ändern"

die() { echo "$*" >&2; exit 1; }
one() { printf '%s' "$*" | tr -d '\000-\037=' | cut -c1-400; }

# ── Zustand ───────────────────────────────────────────────────────────────
declare -A S=()
load() {
  S=()
  local k v
  [[ -f $VAR/state ]] || return 0
  while IFS='=' read -r k v; do [[ $k =~ ^[a-z_]+$ ]] && S[$k]=$v; done <"$VAR/state"
}
save() { # save schlüssel wert …
  while (($# > 1)); do S[$1]=$(one "$2"); shift 2; done
  mkdir -p "$VAR" && chmod 700 "$VAR" || return 1
  local k
  for k in "${!S[@]}"; do printf '%s=%s\n' "$k" "${S[$k]}"; done | sort >"$VAR/state.neu" || return 1
  sync "$VAR/state.neu" && mv -f "$VAR/state.neu" "$VAR/state" && sync "$VAR"
}
lock() { # lock <Sekunden>
  exec 9>/run/pdh-internet.lock || return 1
  if [[ $1 == 0 ]]; then flock -n 9; else flock -w "$1" 9; fi
}

# ── Wecker ────────────────────────────────────────────────────────────────
watch_on() {
  cat >"$UNITS/$WATCH.service" <<UNIT || return 1
$MARK
[Unit]
Description=PDH: unbestätigte Änderung am Internetzugang zurücknehmen

[Service]
Type=oneshot
ExecStart=$SELF wecker
UNIT
  cat >"$UNITS/$WATCH.timer" <<UNIT || return 1
$MARK
[Unit]
Description=PDH: Wecker für den Internetzugang

[Timer]
OnActiveSec=15s
OnBootSec=15s
OnUnitInactiveSec=15s
AccuracySec=1s

[Install]
WantedBy=timers.target
UNIT
  chmod 644 "$UNITS/$WATCH.service" "$UNITS/$WATCH.timer"
  systemctl daemon-reload && systemctl enable --quiet "$WATCH.timer" && systemctl restart "$WATCH.timer" &&
    systemctl is-active --quiet "$WATCH.timer" && sync
}
watch_off() {
  systemctl disable --quiet --now "$WATCH.timer" 2>/dev/null
  rm -f /etc/systemd/system/pdh-internet-wecker.service /etc/systemd/system/pdh-internet-wecker.timer
  systemctl daemon-reload
}

# ── Eintragen: alles so herstellen, wie es in $ETC/certs steht ───────────────
ours() { [[ -f $1 && ! -L $1 ]] && grep -qxF "$MARK" "$1"; }
key() { sed -n '/-----BEGIN CERTIFICATE-----/,/-----END CERTIFICATE-----/p' "$1" | tr -d '\r\n'; }
in_bundle() { tr -d '\r\n' <"$BUNDLE" | grep -F -- "$1" >/dev/null; }

nc_dir() {
  local d=/var/www/nextcloud
  [[ -f $VAR/nextcloud ]] && d=$(head -n1 "$VAR/nextcloud")
  [[ -f $d/occ ]] && printf '%s' "$d"
}
WARN=""
sync_nextcloud() { # Nextcloud hat ein eigenes Zertifikatsbündel. Fehler hier sind nur ein Hinweis.
  local d u have f n
  d=$(nc_dir); [[ -n $d ]] || return 0
  u=$(stat -c %U "$d/occ")
  occ() { (cd "$d" && timeout 60 runuser -u "$u" -- php occ --no-interaction "$@") 9>&-; }
  if ! have=$(occ security:certificates 2>/dev/null); then
    WARN+=" Nextcloud antwortet nicht: Dort ist die Änderung nicht eingetragen."
    return 0
  fi
  for n in $(grep -oE 'pdh-internet-[0-9a-f]{64}\.crt' <<<"$have" | sort -u); do
    [[ -f $ETC/certs/$n ]] || occ security:certificates:remove "$n" >/dev/null 2>&1 || WARN+=" Nextcloud: Ein altes Zertifikat ließ sich nicht entfernen."
  done
  for f in "$ETC"/certs/*.crt; do
    [[ -f $f ]] || continue
    n=$(basename "$f")
    grep -qF "$n" <<<"$have" || occ security:certificates:import "$SYS/$n" >/dev/null 2>&1 || WARN+=" Nextcloud: Das Zertifikat wurde nicht angenommen."
  done
}

tidy_links() { # tote Verknüpfungen auf unsere Zertifikate; ohne neues Anlegen fände OpenSSL ein gleichnamiges Nachfolgezertifikat nicht
  local l t n=0
  for l in /etc/ssl/certs/*; do
    [[ -L $l && ! -e $l ]] || continue
    t=$(readlink "$l")
    [[ $(basename "$l") == pdh-internet-*.pem || $(basename "$t") == pdh-internet-*.pem ]] || continue
    rm -f "${l:?}" || return 1
    n=1
  done
  ((n == 0)) || (umask 022; timeout 120 openssl rehash /etc/ssl/certs) >/dev/null 2>&1 9>&-
  return 0
}

sync_system() {
  WARN=""
  local f n gone=() u d
  mkdir -p "$SYS" && chmod 755 "$SYS" || return 1
  for f in "$ETC"/certs/*.crt; do
    [[ -f $f ]] || continue
    n=$SYS/$(basename "$f")
    if [[ -e $n || -L $n ]] && ! ours "$n"; then echo "$n gehört nicht dem PDH" >&2; return 1; fi
    { echo "$MARK"; cat "$f"; } >"$n.neu" && chmod 644 "$n.neu" && mv -f "$n.neu" "$n" || return 1
  done
  rm -f /usr/local/share/ca-certificates/pdh-internet-*.crt.neu
  for f in "$SYS"/pdh-internet-*.crt; do
    ours "$f" || continue
    [[ -f $ETC/certs/$(basename "$f") ]] && continue
    n=$(key "$f")
    rm -f "${f:?}" || return 1
    gone+=("$n")
  done
  # Rest eines unterbrochenen Laufs: update-ca-certificates hängt sonst daran an, und Entferntes gälte weiter
  rm -f /etc/ssl/certs/ca-certificates.crt.new
  (umask 022; timeout 120 update-ca-certificates) >/dev/null 2>&1 9>&- || return 1
  tidy_links || return 1
  for f in "$ETC"/certs/*.crt; do
    [[ -f $f ]] || continue
    in_bundle "$(key "$f")" || { echo "Das Zertifikat steht nicht im Bestand des Systems" >&2; return 1; }
  done
  for f in "${gone[@]}"; do
    in_bundle "$f" && WARN+=" Ein entferntes Zertifikat gilt weiter, weil es am Server noch an anderer Stelle eingetragen ist."
  done
  # Python (ESPHome, PlatformIO) nimmt den Bestand des Systems nur mit diesem Hinweis
  for u in pdh pdh-update-agent; do
    d=$UNITS/$u.service.d
    if compgen -G "$ETC/certs/*.crt" >/dev/null && systemctl cat "$u.service" >/dev/null 2>&1; then
      (umask 022; mkdir -p "$d" && printf '%s\n[Service]\nEnvironment=REQUESTS_CA_BUNDLE=%s\n' "$MARK" "$BUNDLE" >"$d/45-pdh-internet.conf") || return 1
    elif ours "$d/45-pdh-internet.conf"; then
      rm -f "${d:?}/45-pdh-internet.conf"
      rmdir "${d:?}" 2>/dev/null
    fi
  done
  sync_nextcloud
  systemctl daemon-reload
}

restart_unit() { # Von Hand Angehaltenes bleibt aus. Abgestürztes startet wieder: „try-restart“ ließe es liegen, die Startsperre von systemd hielte es fest
  case $(systemctl show -p ActiveState --value "$1" 2>/dev/null) in
    inactive | "") return 0 ;;
  esac
  systemctl reset-failed "$1" 2>/dev/null
  systemctl restart "$1" 9>&-
}
restart_services() {
  restart_unit pdh-update-agent.service
  restart_unit pdh.service
}
restart_docker() { restart_unit docker.service; }

set_certs() { # Ordner $1 (darf leer sein) als neuer Stand
  rm -rf /etc/pdh/internet/certs.neu
  mkdir -p "$ETC/certs.neu" && chmod 700 "$ETC" "$ETC/certs.neu" || return 1
  local f
  for f in "$1"/*.crt; do [[ -f $f ]] && { cp "$f" "$ETC/certs.neu/" || return 1; }; done
  rm -rf /etc/pdh/internet/certs
  mv "$ETC/certs.neu" "$ETC/certs" && sync || return 1
  compgen -G "$ETC/certs/*.crt" >/dev/null || rm -rf /etc/pdh/internet # leer: keine Spur in /etc
  return 0
}

restore() { # restore <Grund>
  # Bis alles zurück ist, gilt „restore_failed“: Bricht auch die Rücknahme ab, macht der Wecker weiter.
  save phase restore_failed msg "$1 Die Rücknahme läuft." || true
  if ! set_certs "$VAR/alt" || ! sync_system; then
    save msg "$1 Der vorige Stand ließ sich noch nicht herstellen; der Server versucht es weiter."
    return 1
  fi
  restart_services
  if [[ ${S[docker_done]:-0} == 1 ]]; then restart_docker || WARN+=" Docker ist nicht neu gestartet."; fi
  save phase restored msg "$1" warn "$WARN" deadline "" changed "$(date +%s)"
  watch_off
  echo "$1 Der vorige Stand gilt wieder.$WARN"
}

# ── Befehle ───────────────────────────────────────────────────────────────
pending() { [[ ${S[phase]:-} == applying || ${S[phase]:-} == wait || ${S[phase]:-} == restore_failed ]]; }

reject() { # vor jeder Änderung: nur Meldung
  save id "${J[id]:-}" phase rejected msg "$1" warn "" by "${J[by]:-}" changed "$(date +%s)" deadline ""
  die "$1"
}

check_new() { # Dateien im Auftrag noch einmal mit openssl prüfen
  local f n fp
  for f in "$JOB"/neu/*; do
    [[ -e $f ]] || continue
    n=$(basename "$f")
    [[ $n =~ ^pdh-internet-([0-9a-f]{64})\.crt$ && ! -L $f ]] || return 1
    fp=$(openssl x509 -in "$f" -noout -fingerprint -sha256 2>/dev/null | sed 's/.*=//; s/://g' | tr 'A-F' 'a-f')
    [[ $n == "pdh-internet-$fp.crt" ]] || return 1
    openssl x509 -in "$f" -noout -text 2>/dev/null | grep 'CA:TRUE' >/dev/null || return 1
    # ein schon eingetragenes, inzwischen abgelaufenes Zertifikat darf das Hinzufügen eines neuen nicht verhindern
    [[ -f $ETC/certs/$n ]] || openssl x509 -in "$f" -noout -checkend 0 >/dev/null 2>&1 || return 1
    [[ $(grep -c -- '-----BEGIN ' "$f") == 1 ]] || return 1
  done
}

declare -A J=()
cmd_anwenden() {
  local k v agent bad
  while IFS='=' read -r k v; do [[ $k =~ ^[a-z_]+$ ]] && J[$k]=$v; done <"$JOB/auftrag" || die "Kein Auftrag"
  lock 60 || die "Es läuft schon eine Änderung am Internetzugang."
  load
  pending && die "Eine Änderung wartet noch auf Bestätigung."
  [[ -e /etc/pdh/ha/node.json ]] && reject "Dieser Server gehört zu einem Verbund. Stammzertifikate lassen sich dort noch nicht eintragen. Es wurde nichts geändert."
  [[ ${J[id]:-} =~ ^[0-9a-f]{16,64}$ && ${J[frist]:-} =~ ^[0-9]{1,4}$ ]] || reject "Der Auftrag ist unvollständig. Es wurde nichts geändert."
  agent=${J[agent]:-}
  [[ -x $agent ]] || reject "Der Update-Agent wurde nicht gefunden. Es wurde nichts geändert."
  command -v update-ca-certificates >/dev/null && command -v openssl >/dev/null ||
    reject "Auf dem Server fehlt das Paket „ca-certificates“. Es wurde nichts geändert."
  check_new || reject "Ein Zertifikat ist unbrauchbar. Es wurde nichts geändert."

  mkdir -p "$VAR" && chmod 700 "$VAR"
  "$agent" internet-probe vorher >"$VAR/vorher.json" 2>/dev/null || reject "Die Prüfung vor dem Anwenden ist gescheitert. Es wurde nichts geändert."

  # Sicherung und Rückweg, bevor irgendetwas geändert wird
  rm -rf /var/lib/pdh-internet/alt.neu
  mkdir -p "$VAR/alt.neu" || reject "Kein Platz für die Sicherung. Es wurde nichts geändert."
  for k in "$ETC"/certs/*.crt; do [[ -f $k ]] && { cp "$k" "$VAR/alt.neu/" || reject "Die Sicherung ist gescheitert. Es wurde nichts geändert."; }; done
  rm -rf /var/lib/pdh-internet/alt
  mv "$VAR/alt.neu" "$VAR/alt" || reject "Die Sicherung ist gescheitert. Es wurde nichts geändert."
  if [[ -n ${J[nextcloud]:-} ]]; then printf '%s\n' "${J[nextcloud]}" >"$VAR/nextcloud"; fi
  if [[ $(readlink -f "$0") != "$SELF" ]]; then
    install -m 755 "$0" "$SELF.neu" && mv -f "$SELF.neu" "$SELF" || reject "$SELF ist nicht beschreibbar. Es wurde nichts geändert."
  fi
  save id "${J[id]}" phase applying by "${J[by]:-}" action "${J[action]:-}" docker "${J[docker]:-0}" docker_done 0 \
    started "$(date +%s)" deadline "" msg "" warn "" confirmed_by "" changed "$(date +%s)" ||
    die "Der Zustand ließ sich nicht speichern. Es wurde nichts geändert."
  if ! watch_on; then
    watch_off
    save phase rejected msg "Der Wecker für den Rückweg ließ sich nicht stellen. Es wurde nichts geändert."
    die "${S[msg]}"
  fi

  if ! set_certs "$JOB/neu" || ! sync_system; then restore "Das Eintragen ist gescheitert."; exit 1; fi
  restart_services
  if [[ ${J[docker]:-0} == 1 ]]; then
    save docker_done 1
    restart_docker || { restore "Docker ist nach der Änderung nicht mehr gestartet."; exit 1; }
  fi
  for k in "${J[health_agent]:-}" "${J[health_pdh]:-}"; do
    [[ -z $k ]] || "$agent" internet-health "$k" 120 || { restore "Nach dem Neustart antwortet ein Dienst nicht."; exit 1; }
  done
  if ! bad=$("$agent" internet-probe vergleich "$VAR/vorher.json" 2>/dev/null); then
    restore "Nach der Änderung war weniger erreichbar als vorher: $(one "${bad:-Prüfung gescheitert}")."; exit 1
  fi
  v=$(date +%s)
  save phase wait started "$v" deadline "$((v + J[frist]))" warn "$WARN" msg "" ||
    { restore "Der Zustand ließ sich nicht speichern."; exit 1; }
  rm -rf /run/pdh-internet/neu /run/pdh-internet/auftrag
  echo "Angewendet. Bitte innerhalb von $((J[frist] / 60)) Minuten bestätigen."
}

cmd_bestaetigen() { # bestaetigen <id> <wer>
  lock 20 || die "Die Änderung wird gerade angewendet oder zurückgenommen. Bitte gleich noch einmal."
  load
  [[ ${S[phase]:-} == wait && ${S[id]:-} == "${1:-}" ]] || die "Diese Änderung wartet nicht mehr auf Bestätigung."
  (($(date +%s) < ${S[deadline]:-0})) || die "Die Frist ist abgelaufen, die Änderung wird zurückgenommen."
  save phase confirmed confirmed_by "${2:-}" deadline "" changed "$(date +%s)" || die "Der Zustand ließ sich nicht speichern."
  watch_off
  echo "Bestätigt."
}

cmd_wecker() {
  lock 0 || exit 0 # es wird gerade angewendet oder zurückgenommen
  load
  local now; now=$(date +%s)
  case ${S[phase]:-} in
    applying) restore "Das Anwenden wurde unterbrochen (z. B. durch einen Neustart des Servers)." ;;
    restore_failed) restore "Die Änderung wurde zurückgenommen." ;;
    wait)
      if ((now >= ${S[deadline]:-0})); then restore "Die Änderung wurde nicht rechtzeitig bestätigt."
      elif ((now + 120 < ${S[started]:-0})); then restore "Die Uhr des Servers wurde zurückgestellt."; fi ;;
    *) watch_off ;;
  esac
}

cmd_zurueck() {
  lock 180 || die "Es läuft noch eine Änderung. Bitte gleich noch einmal."
  load
  [[ ${1:-} == --docker ]] && S[docker_done]=1
  if ! pending; then
    [[ ${S[phase]:-} == confirmed && -d $VAR/alt ]] || die "Es gibt keine Änderung zum Zurücknehmen. Alles entfernen: sudo pdh-internet aus"
    # Der Rückweg gilt auch hier: bricht er ab, macht der Wecker weiter.
    watch_on || true
  fi
  restore "Die Änderung wurde von Hand zurückgenommen."
}

cmd_aus() {
  lock 180 || die "Es läuft noch eine Änderung. Bitte gleich noch einmal."
  load
  rm -rf /var/lib/pdh-internet/alt
  mkdir -p "$VAR/alt" || die "$VAR ist nicht beschreibbar."
  [[ ${1:-} == --docker ]] && S[docker_done]=1
  watch_on || true
  restore "Alle Stammzertifikate des PDH wurden entfernt." || exit 1
  save phase off
  if [[ ${1:-} != --docker ]] && systemctl is-active --quiet docker.service; then
    echo "Docker vertraut ihnen noch bis zu seinem nächsten Neustart. Gleich neu starten: sudo systemctl restart docker"
  fi
}

cmd_status() {
  load
  local f n=0
  echo "Stand: ${S[phase]:-nichts eingetragen}"
  [[ -n ${S[msg]:-} ]] && echo "Meldung: ${S[msg]}"
  [[ ${S[phase]:-} == wait ]] && echo "Rücknahme ohne Bestätigung: $(date -d "@${S[deadline]}" '+%d.%m.%Y %H:%M:%S')"
  for f in "$ETC"/certs/*.crt; do
    [[ -f $f ]] || continue
    n=$((n + 1))
    openssl x509 -in "$f" -noout -subject -enddate -fingerprint -sha256
  done
  echo "Stammzertifikate vom PDH: $n"
}

[[ $EUID == 0 ]] || die "Bitte mit sudo aufrufen."
c=${1:-status}; shift || true
case $c in
  anwenden) cmd_anwenden ;;
  bestaetigen) cmd_bestaetigen "$@" ;;
  wecker) cmd_wecker ;;
  zurueck) cmd_zurueck "$@" ;;
  aus) cmd_aus "$@" ;;
  status) cmd_status ;;
  *) die "Aufruf: pdh-internet status | zurueck [--docker] | aus [--docker]" ;;
esac
