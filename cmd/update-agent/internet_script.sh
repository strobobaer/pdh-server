#!/usr/bin/env bash
# pdh-internet – Stammzertifikate und Proxy für den Internetzugang dieses Servers (PDH).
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
# Zertifikate und Proxy sind ein gemeinsamer Stand: $ETC/certs und $PROXY. Die Dateien in $PROXY erzeugt der Agent
# (internal/inet/proxy.go), hier werden sie nur verteilt. „login“ enthält das Kennwort, „conf“ mit
# der Zeile „ident=“ das eigene Zertifikat samt Schlüssel: nie ausgeben, nie als Argument.
# $PROXY liegt neben /etc/pdh, denn das wird gesichert und gespiegelt; außerdem kennen ältere Fassungen dieses Skripts den Proxy
# nicht und räumen $ETC ganz ab. In Sicherung und Auftrag heißt der Ordner „proxy“: leer = kein Proxy, fehlt er, stammt der
# Stand von einer solchen Fassung, und der Proxy bleibt, wie er ist.
# Im Verbund läuft es an jedem Server für sich, mit eigener Prüfung und eigenem Wecker; die Reihenfolge führt pdh-ha
# (cmd/pdh-ha/inet_job.go). Am passiven Server bleiben PDH und Nextcloud unberührt: Ihre Dateien und Daten kommen vom aktiven.
# „nextcloud“ gleicht Nextcloud nach einer Übernahme ab.
# Gelöscht wird nur mit festem Pfad oder ${NAME:?} – eine leere Variable bricht ab, statt etwas anderes zu treffen.
set -uo pipefail
export LC_ALL=C.UTF-8 PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
umask 077

ETC=/etc/pdh/internet
PROXY=/etc/pdh-internet
LIB=/usr/local/lib/pdh-internet
VAR=/var/lib/pdh-internet
JOB=/run/pdh-internet
SYS=/usr/local/share/ca-certificates
BUNDLE=/etc/ssl/certs/ca-certificates.crt
SELF=/usr/local/sbin/pdh-internet
UNITS=/etc/systemd/system
WATCH=pdh-internet-wecker
RELAY=pdh-internet
APT=/etc/apt/apt.conf.d/96pdh-internet
PROXYCONF=46-pdh-internet-proxy.conf
NODE=/etc/pdh/ha/node.json
MARK="# PDH-Internetzugang: vom PDH angelegt, nicht von Hand aendern" # nur ASCII: Die Zeile landet auch im Zertifikatsbestand des Systems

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
note() { # Meldung für die Seite, ohne den Zustand zu berühren (ihn schreibt nur, wer die Sperre hält)
  mkdir -p "$VAR" && printf 'at=%s\nmsg=%s\n' "$(date +%s)" "$(one "$1")" >"$VAR/hinweis.neu.$$" && mv -f "$VAR/hinweis.neu.$$" "$VAR/hinweis"
}
reject() { note "$1"; die "$1"; }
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
secret_in() { [[ -f $1/login ]] || grep -qs '^ident=' "$1/conf"; }
same_proxy() { # Angaben, Kennwort und eigenes Zertifikat unverändert?
  local f
  for f in conf login; do
    [[ -f $VAR/alt/proxy/$f || -f $PROXY/$f ]] || continue
    cmp -s "$VAR/alt/proxy/$f" "$PROXY/$f" || return 1
  done
}
forget_login() { # nach dem Abschluss: kein altes Kennwort und keinen alten Schlüssel aufheben. Ein geänderter Proxy lässt sich dann nicht mehr zurücknehmen.
  if secret_in "$VAR/alt/proxy"; then
    if same_proxy; then
      rm -rf /var/lib/pdh-internet/alt/proxy # nur Zertifikate geändert: Beim Zurücknehmen bleibt der Proxy, wie er ist
    else
      rm -rf /var/lib/pdh-internet/alt
    fi
  fi
  if secret_in "$VAR/alt.vor/proxy" || secret_in "$VAR/alt.neu/proxy"; then
    rm -rf /var/lib/pdh-internet/alt.vor /var/lib/pdh-internet/alt.neu
  fi
  if [[ ! -f $PROXY/conf && ! -f $VAR/alt/proxy/conf ]]; then
    rm -rf /usr/local/lib/pdh-internet
  elif ! grep -qs "^ExecStart=$LIB/ausweis " "$PROXY/unit" "$VAR/alt/proxy/unit"; then
    rm -f /usr/local/lib/pdh-internet/ausweis*
  fi
}
watch_done() { [[ ${S[nc_open]:-0} == 1 ]] || watch_off; } # für Nextcloud läuft er weiter (nc_later)

# ── Eintragen: alles so herstellen, wie es in $ETC/certs steht ───────────────
ours() { [[ -f $1 && ! -L $1 ]] && grep -qxF "$MARK" "$1"; }
key() { sed -n '/-----BEGIN CERTIFICATE-----/,/-----END CERTIFICATE-----/p' "$1" | tr -d '\r\n'; }
in_bundle() { tr -d '\r\n' <"$BUNDLE" | grep -F -- "$1" >/dev/null; }

nc_dir() { # beim Anwenden gemerktes Verzeichnis, sonst der übliche Ort, wenn dort eins liegt
  local d=/var/www/nextcloud
  if [[ -f $VAR/nextcloud ]]; then head -n1 "$VAR/nextcloud"; elif [[ -f $d/occ ]]; then printf '%s' "$d"; fi
}
db_role() { # aktiv, passiv oder unklar. Die Datenbank sagt es auch, wenn pdh-ha gerade nicht antwortet
  [[ -e $NODE ]] || { echo aktiv; return; }
  case $( (cd / && timeout 15 runuser -u postgres -- psql -XqAt -d postgres -c "SELECT pg_is_in_recovery()") 2>/dev/null 9>&- </dev/null) in
    f) echo aktiv ;;
    t) echo passiv ;;
    *) echo unklar ;;
  esac
}
nc_place() { # Merker neben Nextcloud: Im Verbund liegen sie unter /etc/pdh und werden wie dessen Einstellungen gespiegelt
  local other=/etc/pdh/internet-nextcloud f
  ncv=$VAR
  if [[ -e $NODE ]]; then ncv=$other other=$VAR; fi
  for f in nc-proxy nc-proxyexclude; do
    [[ -f $other/$f ]] || continue
    if [[ ! -f $ncv/$f ]]; then mkdir -p "$ncv" && chmod 700 "$ncv" && cp "$other/$f" "$ncv/$f.neu" && mv -f "$ncv/$f.neu" "$ncv/$f" || return 1; fi
    rm -f "${other:?}/nc-proxy.neu" "${other:?}/nc-proxyexclude.neu"
    [[ $f != nc-proxy ]] || rm -f "${other:?}/nc-proxy"
    [[ $f != nc-proxyexclude ]] || rm -f "${other:?}/nc-proxyexclude"
  done
}
WARN="" NC_OPEN=0 NC_WARN="" UNDO=0 WHY=""
declare -A J=() # Auftrag (cmd_anwenden)
nc_trusts() { # Soll ein Zertifikat weg? Dann heißt ein Fehler: Nextcloud vertraut ihm noch.
  [[ ${S[end]:-} == off ]] && return 0
  if ((UNDO)); then [[ ${S[action]:-} != remove ]]; else [[ ${S[action]:-} == remove ]]; fi
}
nc_fail() {
  NC_OPEN=1
  if [[ ${S[action]:-} == proxy_* && ${S[end]:-} != off ]]; then
    if ((UNDO)); then NC_WARN=" Nextcloud benutzt noch die bisherige Einstellung für den Proxy."; else NC_WARN=" Nextcloud antwortet nicht: Dort ist die Änderung nicht eingetragen."; fi
    return 0
  fi
  if nc_trusts; then NC_WARN=" Nextcloud vertraut dem Zertifikat noch."; else NC_WARN=" Nextcloud antwortet nicht: Dort ist die Änderung nicht eingetragen."; fi
}
sync_nextcloud() { # Nextcloud hat ein eigenes Zertifikatsbündel. Was hier offen bleibt, holt der Wecker nach (nc_later).
  local d u have f n changed=0
  NC_OPEN=0 NC_WARN=""
  d=$(nc_dir); [[ -n $d ]] || return 0
  case $(db_role) in
    passiv) return 0 ;; # Datenbank und Dateien von Nextcloud kommen vom aktiven Server
    unklar) nc_fail; return 0 ;;
  esac
  if [[ ! -f $d/occ ]]; then nc_fail; return 0; fi
  u=$(stat -c %U "$d/occ")
  if [[ $u == root || $(readlink -f "$d/occ") != "$d/occ" ]]; then
    NC_WARN=" Nextcloud: Das Verzeichnis gehört root oder ist eine Verknüpfung, dort ändert das PDH nichts."
    return 0
  fi
  if [[ $(stat -c %U "$(dirname "$d")") != root ]]; then # bei der üblichen Installation ist das /var/www
    NC_WARN=" Nextcloud: Der Ordner über dem Verzeichnis gehört nicht root, dort ändert das PDH nichts."
    return 0
  fi
  occ() { (cd "$d" && timeout 60 runuser -u "$u" -- php occ --no-interaction "$@") 9>&- </dev/null; }
  # occ endet auch dann mit 0, wenn es nur eine Fehlermeldung ausgibt: Es zählt nur eine Liste (Rahmen der Tabelle).
  nc_list() { have=$(occ security:certificates 2>/dev/null) && grep -q '^+-' <<<"$have"; }
  nc_list || { nc_fail; return 0; }
  for n in $(grep -oE 'pdh-internet-[0-9a-f]{64}\.crt' <<<"$have" | sort -u); do
    [[ -f $ETC/certs/$n ]] || { changed=1; occ security:certificates:remove "$n" >/dev/null 2>&1; }
  done
  for f in "$ETC"/certs/*.crt; do
    [[ -f $f ]] || continue
    n=$(basename "$f")
    grep -qF "$n" <<<"$have" || { changed=1; occ security:certificates:import "$SYS/$n" >/dev/null 2>&1; }
  done
  # Was wirklich gilt, sagt nur die Liste danach
  if ((!changed)); then nc_proxy; return 0; fi
  nc_list || { nc_fail; return 0; }
  for n in $(grep -oE 'pdh-internet-[0-9a-f]{64}\.crt' <<<"$have"); do
    [[ -f $ETC/certs/$n ]] || nc_fail
  done
  for f in "$ETC"/certs/*.crt; do
    [[ -f $f ]] || continue
    grep -qF "$(basename "$f")" <<<"$have" || { NC_OPEN=1; [[ $NC_WARN == *angenommen* ]] || NC_WARN+=" Nextcloud: Das Zertifikat wurde nicht angenommen."; }
  done
  nc_proxy
}
nc_get() { # nc_get <Schlüssel>: Wert in $GOT, nicht gesetzt = leer. 1 = nicht lesbar; auch eine Meldung statt des Werts zählt so
  GOT=$(occ config:system:get "$1" --default-value=-nicht-gesetzt- 2>/dev/null) || return 1
  [[ $GOT != -nicht-gesetzt- ]] || GOT=""
  [[ $GOT != *[" "$'\t'"<"]* ]]
}
nc_proxy() { # Proxy und Ausnahmen in Nextcloud. Eigenes steht in nc-proxy und nc-proxyexclude (nc_place), je Zeile ein Wert.
  local want="" have ex old="" e list="" new GOT=""
  local ncv=$VAR
  local -a keep=() add=()
  nc_place || { nc_fail; return 0; }
  [[ ! -f $PROXY/nc ]] || want=$(head -n1 "$PROXY/nc")
  [[ -n $want || -f $ncv/nc-proxy ]] || return 0
  mkdir -p "$ncv" && chmod 700 "$ncv" || { nc_fail; return 0; }
  nc_get proxy || { nc_fail; return 0; } # nie schreiben, ohne den jetzigen Stand zu kennen
  have=$GOT
  if [[ -n $have ]] && ! grep -qxF -- "$have" "$ncv/nc-proxy" 2>/dev/null; then
    rm -f "${ncv:?}/nc-proxy" "${ncv:?}/nc-proxyexclude"
    [[ -z $want ]] || NC_WARN+=" Nextcloud hat schon einen eigenen Proxy eingetragen, dort ändert das PDH nichts."
    return 0
  fi
  nc_get proxyexclude || { nc_fail; return 0; }
  ex=$GOT
  # Ausnahmen von Hand bleiben stehen; verwaltet wird nur, was das PDH selbst dazugeschrieben hat
  while IFS= read -r e; do
    [[ -z $e ]] || grep -qxF -- "$e" "$ncv/nc-proxyexclude" 2>/dev/null || keep+=("$e")
  done <<<"$ex"
  if [[ -n $want ]]; then
    while IFS= read -r e; do
      [[ -z $e ]] || printf '%s\n' "${keep[@]}" | grep -qxF -- "$e" || add+=("$e")
    done < <(tail -n +2 "$PROXY/nc")
  fi
  new=$(printf '%s\n' "${keep[@]}" "${add[@]}" | sed '/^$/d')
  if [[ $have != "$want" || $(sort -u <<<"$ex") != "$(sort -u <<<"$new")" ]]; then
    # erst merken, dann schreiben: Bricht der Lauf hier ab, gilt das Geschriebene trotzdem als eigenes
    [[ -z $have ]] || old=$have
    { [[ ! -f $ncv/nc-proxyexclude ]] || cat "$ncv/nc-proxyexclude"; printf '%s\n' "${add[@]}"; } | sed '/^$/d' | sort -u >"$ncv/nc-proxyexclude.neu" &&
      mv -f "$ncv/nc-proxyexclude.neu" "$ncv/nc-proxyexclude" && printf '%s\n' $want $old >"$ncv/nc-proxy.neu" && mv -f "$ncv/nc-proxy.neu" "$ncv/nc-proxy" || { nc_fail; return 0; }
    while IFS= read -r e; do
      [[ -n $e ]] || continue
      e=${e//\\/\\\\}
      list+="${list:+,}\"${e//\"/\\\"}\""
    done <<<"$new"
    [[ -n $want || -z $have ]] || occ config:system:delete proxy >/dev/null 2>&1
    if [[ -n $list ]]; then
      (cd "$d" && printf '{"system":{%s"proxyexclude":[%s]}}' "${want:+\"proxy\":\"$want\",}" "$list" | timeout 60 runuser -u "$u" -- php occ --no-interaction config:import) >/dev/null 2>&1 9>&-
    elif [[ -n $ex ]]; then
      occ config:system:delete proxyexclude >/dev/null 2>&1
    fi
    nc_list && nc_get proxy && [[ $GOT == "$want" ]] && nc_get proxyexclude && [[ $(sort -u <<<"$GOT") == "$(sort -u <<<"$new")" ]] || { nc_fail; return 0; }
  fi
  if [[ -n $want ]]; then
    printf '%s\n' "$want" >"$ncv/nc-proxy.neu" && mv -f "$ncv/nc-proxy.neu" "$ncv/nc-proxy"
    printf '%s\n' "${add[@]}" >"$ncv/nc-proxyexclude.neu" && mv -f "$ncv/nc-proxyexclude.neu" "$ncv/nc-proxyexclude"
    return 0
  fi
  rm -f "${ncv:?}/nc-proxy" "${ncv:?}/nc-proxyexclude"
}
nc_later() { # vom Wecker: einen Tag lang nachholen, anfangs jede Minute, dann alle 15 Minuten. Ohne Neustart.
  local now tries; now=$(date +%s)
  ((now >= ${S[nc_next]:-0} || now + 900 < ${S[nc_next]:-0})) || return 0
  tries=$((${S[nc_tries]:-0} + 1))
  [[ ${S[phase]:-} == restored || ${S[phase]:-} == off ]] && UNDO=1
  sync_nextcloud
  if ((NC_OPEN)) && ((tries >= 100)); then NC_OPEN=0; fi
  save nc_open "$NC_OPEN" nc_warn "$NC_WARN" nc_tries "$tries" nc_next "$((now + (tries < 15 ? 60 : 900)))"
  watch_done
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
    if [[ -e $d/45-pdh-internet.conf || -L $d/45-pdh-internet.conf ]] && ! ours "$d/45-pdh-internet.conf"; then
      WARN+=" Die Datei 45-pdh-internet.conf stammt nicht vom PDH und bleibt unverändert."
    elif compgen -G "$ETC/certs/*.crt" >/dev/null && systemctl cat "$u.service" >/dev/null 2>&1; then
      (umask 022; mkdir -p "$d" && printf '%s\n[Service]\nEnvironment=REQUESTS_CA_BUNDLE=%s\n' "$MARK" "$BUNDLE" >"$d/45-pdh-internet.conf") || return 1
    elif ours "$d/45-pdh-internet.conf"; then
      rm -f "${d:?}/45-pdh-internet.conf"
      rmdir "${d:?}" 2>/dev/null
    fi
  done
  sync_proxy || return 1
  sync_nextcloud
}

put() { # put <Quelle> <Ziel>: eigene Datei anlegen oder ersetzen; ohne Quelle entfernen
  local from=$1 to=$2 d; d=$(dirname "$2")
  if [[ -e $to || -L $to ]] && ! ours "$to"; then
    [[ ! -f $from ]] || { echo "$to gehört nicht dem PDH" >&2; return 1; }
    return 0
  fi
  if [[ -f $from ]]; then
    (umask 022; mkdir -p "$d" && cat "$from" >"$to.pdh-neu") && chmod 644 "$to.pdh-neu" && mv -f "$to.pdh-neu" "$to" || return 1
  else
    rm -f "${to:?}" "${to:?}.pdh-neu" || return 1
    [[ $d != "$UNITS"/*.service.d ]] || rmdir "${d:?}" 2>/dev/null
  fi
  return 0
}

# Der Vermittler läuft aus einer eigenen Kopie des Programms, also auch, wenn das PDH auf eine ältere Fassung zurückgeht.
# Welche Kopie, sagt der Dienst: mit eigenem Zertifikat „ausweis“, sonst „vermittler“. Fassungen vor 0.82.532 kennen und ersetzen nur
# „vermittler“; ihr Programm wiese sich nicht aus.
# „….alt“ ist die zuletzt gestartete Fassung und liegt nur da, solange ein Wechsel nicht abgeschlossen ist.
EXE=$LIB/vermittler
which_program() { EXE=$LIB/vermittler; ! grep -qs "^ExecStart=$LIB/ausweis " "$PROXY/unit" || EXE=$LIB/ausweis; }
program_back() { [[ ! -f $EXE.alt ]] || mv -f "$EXE.alt" "$EXE"; }
program() { # program <Quelle>: bereitlegen; ein unterbrochener Wechsel wird vorher zurückgenommen
  program_back || return 1
  if [[ ! -x $1 ]]; then [[ -x $EXE ]]; return; fi
  cmp -s "$1" "$EXE" && return 0
  (umask 022; mkdir -p "$LIB") && install -m 755 "$1" "$EXE.neu" || return 1
  if [[ -x $EXE ]]; then
    install -m 755 "$EXE" "$EXE.alt.neu" && sync && mv -f "$EXE.alt.neu" "$EXE.alt" || return 1
  fi
  sync && mv -f "$EXE.neu" "$EXE"
}
relay_start() { # relay_start <Programm>: mit dem neuen Programm starten; geht das nicht, mit dem bisherigen. 0 = einer läuft
  which_program
  program "$1" || return 1
  if relay_up; then
    rm -f /usr/local/lib/pdh-internet/vermittler.alt /usr/local/lib/pdh-internet/ausweis.alt
    [[ -x $LIB/vermittler ]] || install -m 755 "$EXE" "$LIB/vermittler" # ältere Fassungen starten beim Zurücknehmen nur, wenn es das gibt
    return 0
  fi
  [[ -f $EXE.alt ]] || return 1
  program_back && relay_up
}
keep_script() { # Notausgang auch dann, wenn eine ältere Fassung des PDH $SELF ersetzt: Sie kennt den Proxy nicht und ließe ihn stehen
  cmp -s "$0" "$LIB/pdh-internet" && return 0
  (umask 022; mkdir -p "$LIB") && install -m 755 "$0" "$LIB/pdh-internet.neu" && mv -f "$LIB/pdh-internet.neu" "$LIB/pdh-internet"
}
relay_up() { # Type=notify: „restart“ kehrt erst zurück, wenn er lauscht
  systemctl reset-failed "$RELAY.service" 2>/dev/null
  timeout 60 systemctl restart "$RELAY.service" 9>&- && systemctl is-active --quiet "$RELAY.service"
}
sync_proxy() { # verteilen, was in $PROXY steht. Der Vermittler endet erst nach dem Neustart der Dienste (relay_off).
  local u src=""
  [[ ! -f $PROXY/conf ]] || keep_script || return 1
  put "$PROXY/apt" "$APT" || return 1
  if [[ -f $PROXY/env ]]; then
    src=$JOB/zusatz
    mkdir -p "$JOB" && chmod 700 "$JOB" && printf '%s\n[Service]\nEnvironmentFile=-%s\n' "$MARK" "$PROXY/env" >"$src" || return 1
  fi
  for u in pdh pdh-update-agent docker; do
    if [[ -n $src ]] && ! systemctl cat "$u.service" >/dev/null 2>&1; then continue; fi
    put "$src" "$UNITS/$u.service.d/$PROXYCONF" || return 1
  done
  rm -f /run/pdh-internet/zusatz
  [[ ! -f $PROXY/unit ]] || put "$PROXY/unit" "$UNITS/$RELAY.service" || return 1
  systemctl daemon-reload || return 1
  [[ -f $PROXY/unit ]] || return 0
  systemctl enable --quiet "$RELAY.service" && relay_start "${J[agent]:-}" || {
    # Lief sie schon vor der Änderung nicht, ist der vorige Stand damit wiederhergestellt; systemd versucht es weiter
    if ((UNDO)) && [[ ${S[relay_down]:-0} == 1 ]]; then WARN+=" Die Verbindung zum Proxy läuft nicht, wie schon vor der Änderung."; return 0; fi
    WHY="Die Verbindung zum Proxy startet auf diesem Server nicht (z. B. in einem LXC-Container)."
    return 1
  }
}
relay_off() { # nur wenn ihn der jetzige Stand nicht mehr braucht
  [[ ! -f $PROXY/unit ]] && ours "$UNITS/$RELAY.service" || return 0
  systemctl disable --quiet --now "$RELAY.service" 2>/dev/null
  rm -f /etc/systemd/system/pdh-internet.service
  systemctl daemon-reload
}

restart_unit() { # Von Hand Angehaltenes bleibt aus. Abgestürztes startet wieder: „try-restart“ ließe es liegen, die Startsperre von systemd hielte es fest
  case $(systemctl show -p ActiveState --value "$1" 2>/dev/null) in
    inactive | "") return 0 ;;
  esac
  systemctl reset-failed "$1" 2>/dev/null
  systemctl restart "$1" 9>&-
}
restart_pdh() { # Im Verbund startet und beendet pdh-ha das PDH: neu gestartet wird es nur, wenn es läuft
  [[ -e $NODE ]] || { restart_unit pdh.service; return; }
  [[ $(systemctl show -p ActiveState --value pdh.service 2>/dev/null) =~ ^(active|activating|reloading)$ ]] || return 0
  systemctl try-restart pdh.service 9>&-
}
agent_busy() { # Läuft im Update-Agenten etwas, das sein Neustart abbräche (Update, Sicherung …)? systemd-run wartet nur auf eine eigene Einheit.
  local main cg p
  main=$(systemctl show -p MainPID --value pdh-update-agent.service 2>/dev/null)
  cg=$(systemctl show -p ControlGroup --value pdh-update-agent.service 2>/dev/null)
  [[ -n $cg && ${main:-0} != 0 ]] || return 1
  while read -r p; do
    [[ $p == "$main" || $(cat "/proc/$p/comm" 2>/dev/null || echo systemd-run) == systemd-run ]] || return 0
  done < <(cat "/sys/fs/cgroup$cg/cgroup.procs" 2>/dev/null)
  return 1
}
wait_agent() { # wait_agent <Grund>: höchstens eine Stunde, dann 1. Die Zertifikate sind da schon zurück, nur der Neustart wartet.
  local i
  for ((i = 0; i < 720; i++)); do
    agent_busy || return 0
    ((i != 2)) || save msg "$1 Der Server wartet mit dem Neustart, bis ein laufender Auftrag fertig ist."
    sleep 5
  done
  return 1
}
restart_services() {
  local bad=0
  restart_unit pdh-update-agent.service || bad=1
  restart_pdh || bad=1
  ((bad == 0)) || WARN+=" Ein Dienst ist nicht neu gestartet." # nur ein Hinweis: systemd versucht es selbst weiter
  relay_off
}
restart_docker() { restart_unit docker.service; }
docker_later() {
  systemctl is-active --quiet docker.service || return 0
  WARN+=" Docker übernimmt das erst mit seinem nächsten Neustart."
  [[ ${S[action]:-} != proxy_* ]] || WARN+=" Bis dahin lädt es womöglich keine neuen Abbilder."
}

PROXYFILES="conf env apt nc login unit" # wie inet.ProxyFiles
copy_certs() { local f; for f in "$1"/*.crt; do [[ -f $f ]] && { cp "$f" "$2/" || return 1; }; done; return 0; }
copy_proxy() { # copy_proxy <von> <nach>: Den Zielordner gibt es danach immer
  local f
  mkdir -p "$2" && chmod 700 "$2" || return 1
  for f in $PROXYFILES; do [[ -f $1/$f ]] && { cp "$1/$f" "$2/" || return 1; }; done
  return 0
}
set_state() { # Ordner $1 als neuer Stand; gibt es ihn nicht, bleibt nichts eingetragen
  rm -rf /etc/pdh/internet/neu /etc/pdh-internet.neu
  mkdir -p "$ETC/neu/certs" && chmod 700 "$ETC" "$ETC/neu" && copy_certs "$1" "$ETC/neu/certs" || return 1
  [[ ! -d $1/proxy ]] || copy_proxy "$1/proxy" "$PROXY.neu" || return 1
  sync
  rm -rf /etc/pdh/internet/certs
  if compgen -G "$ETC/neu/certs/*.crt" >/dev/null; then mv "$ETC/neu/certs" "$ETC/certs" || return 1; fi
  if [[ -d $1/proxy || ! -d $1 ]]; then
    rm -rf /etc/pdh-internet
  fi
  if [[ -f $PROXY.neu/conf ]]; then mv "$PROXY.neu" "$PROXY" || return 1; fi
  rm -rf /etc/pdh/internet/neu /etc/pdh-internet.neu
  sync
  rmdir /etc/pdh/internet 2>/dev/null # leer: keine Spur in /etc. Fremdes darin bleibt liegen
  return 0
}

docker_run() { systemctl show -p InvocationID --value docker.service 2>/dev/null; } # wechselt mit jedem Start
retries() { # Holt der Wecker genau diese Rücknahme nach? Das entscheidet der gespeicherte Zustand, nicht der im Speicher.
  systemctl is-active --quiet "$WATCH.timer" && grep -qxE 'phase=(applying|wait|restore_failed)' "$VAR/state" 2>/dev/null &&
    { [[ ${S[end]:-} != off ]] || grep -qx 'end=off' "$VAR/state"; }
}
fail_restore() { # fail_restore <Grund> <Satz>: noch nicht fertig, mit dem nächsten Schritt
  local MSG="$1 $2"
  if retries; then MSG+=" Der Server versucht es weiter."
  elif [[ ${S[end]:-} == off ]]; then MSG+=" Bitte am Server noch einmal aufrufen: sudo pdh-internet aus"
  else MSG+=" Bitte am Server noch einmal aufrufen: sudo pdh-internet zurueck"; fi
  if (($(date +%s) - ${S[undo_at]:-0} > 86400)); then # so lange sperrt auch der Agent (inetPending)
    MSG+=" Seit über 24 Stunden gelingt das nicht. Updates und Sicherungen starten wieder; bitte am Server nachsehen."
  fi
  save msg "$MSG" || true
  [[ $c == wecker ]] || echo "$MSG" >&2
  return 1
}

restore() { # restore <Grund>
  local from=$VAR/alt k
  [[ ${S[end]:-} != off ]] || from=$VAR/leer # gibt es nicht: nichts bleibt eingetragen
  UNDO=1
  job_gone
  # Noch nicht bestätigt: Docker hat die Änderung nur übernommen, wenn es seither neu gestartet ist
  if [[ ${S[phase]:-} == applying || ${S[phase]:-} == wait ]] && [[ ${S[end]:-} != off ]]; then
    k=$(docker_run)
    if [[ -n $k && -n ${S[docker_run]+x} && $k != "${S[docker_run]}" ]]; then S[docker_hint]=1; else S[docker_hint]=0; fi
  fi
  # Bis alles zurück ist, gilt „restore_failed“: Bricht auch die Rücknahme ab, macht der Wecker weiter.
  [[ ${S[phase]:-} == restore_failed && -n ${S[undo_at]:-} ]] || S[undo_at]=$(date +%s)
  save phase restore_failed msg "$1 Die Rücknahme läuft." || true
  if ! set_state "$from" || ! sync_system; then
    fail_restore "$1" "Der vorige Stand ließ sich noch nicht herstellen."
    return 1
  fi
  # Neu gestartet wird je Rücknahme nur einmal, auch wenn der Wecker sie wiederholt
  if [[ $(cat "$JOB/zurueck-fertig" 2>/dev/null) != "fertig ${S[id]:-}" ]]; then
    # Ein laufender Auftrag wird nie abgebrochen: Dann bleibt die Rücknahme offen, und der Wecker wartet weiter
    wait_agent "$1" || { fail_restore "$1" "Der Neustart steht noch aus, ein Auftrag läuft."; return 1; }
    restart_services
    if [[ ${S[docker_done]:-0} == 1 ]]; then restart_docker || WARN+=" Docker ist nicht neu gestartet."
    elif [[ ${S[docker_hint]:-0} == 1 ]]; then docker_later; fi
    mkdir -p "$JOB" && chmod 700 "$JOB" && echo "fertig ${S[id]:-}" >"$JOB/zurueck-fertig"
  fi
  if ! save phase "${S[end]:-restored}" msg "$1" warn "$WARN" deadline "" changed "$(date +%s)" \
    nc_open "$NC_OPEN" nc_warn "$NC_WARN" nc_tries 0 nc_next 0; then
    S[phase]=restore_failed # der Wecker bleibt an
    fail_restore "$1" "Der Zustand ließ sich nicht speichern (Datenträger voll?)."
    return 1
  fi
  rm -f /run/pdh-internet/zurueck-fertig
  if [[ ${S[end]:-} == off ]]; then
    rm -rf /var/lib/pdh-internet/alt
  fi
  forget_login
  watch_done
  if [[ ${S[end]:-} == off ]]; then echo "$1$WARN$NC_WARN"; else echo "$1 Der vorige Stand gilt wieder.$WARN$NC_WARN"; fi
}

# ── Befehle ───────────────────────────────────────────────────────────────
pending() { [[ ${S[phase]:-} == applying || ${S[phase]:-} == wait || ${S[phase]:-} == restore_failed ]]; }

check_new() { # Dateien im Auftrag noch einmal prüfen: Zertifikate mit openssl, den Proxy samt eigenem Zertifikat wie der Vermittler beim Start
  local f n fp
  [[ -d $JOB/neu/proxy ]] || return 1
  if [[ -n $(ls -A "$JOB/neu/proxy") ]]; then
    for f in "$JOB"/neu/proxy/*; do [[ -f $f && ! -L $f && " $PROXYFILES " == *" $(basename "$f") "* ]] || return 1; done
    for n in conf env apt nc; do [[ -s $JOB/neu/proxy/$n ]] || return 1; done
    "${J[agent]}" internet-angaben "$JOB/neu/proxy" >/dev/null 2>&1 || return 1
  fi
  for f in "$JOB"/neu/*; do
    [[ -e $f && $f != "$JOB/neu/proxy" ]] || continue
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

job_gone() {
  rm -rf /run/pdh-internet/neu /run/pdh-internet/auftrag /var/lib/pdh-internet/alt.neu
}

cmd_anwenden() {
  local k v agent bad
  trap job_gone EXIT # auch nach einer Ablehnung bleiben Kennwort und Schlüssel nicht liegen
  while IFS='=' read -r k v; do [[ $k =~ ^[a-z_]+$ ]] && J[$k]=$v; done <"$JOB/auftrag" || reject "Der Auftrag ist unvollständig. Es wurde nichts geändert."
  lock 60 || reject "Es läuft schon eine Änderung am Internetzugang. Es wurde nichts geändert."
  load
  pending && reject "Eine Änderung wartet noch auf Bestätigung. Es wurde nichts geändert."
  [[ -e $NODE && ${J[verbund]:-} != 1 ]] && reject "Der Verbund wurde gerade erst eingerichtet. Bitte noch einmal versuchen. Es wurde nichts geändert."
  [[ ${J[id]:-} =~ ^[0-9a-f]{16,64}$ && ${J[frist]:-} =~ ^[0-9]{1,4}$ ]] || reject "Der Auftrag ist unvollständig. Es wurde nichts geändert."
  agent=${J[agent]:-}
  [[ -x $agent ]] || reject "Der Update-Agent wurde nicht gefunden. Es wurde nichts geändert."
  command -v update-ca-certificates >/dev/null && command -v openssl >/dev/null ||
    reject "Auf dem Server fehlt das Paket „ca-certificates“. Es wurde nichts geändert."
  check_new || reject "Ein Zertifikat oder eine Angabe zum Proxy ist unbrauchbar. Es wurde nichts geändert."

  mkdir -p "$VAR" && chmod 700 "$VAR"
  "$agent" internet-probe vorher >"$VAR/vorher.json" 2>/dev/null || reject "Die Prüfung vor dem Anwenden ist gescheitert. Es wurde nichts geändert."

  # Sicherung und Rückweg, bevor irgendetwas geändert wird
  rm -rf /var/lib/pdh-internet/alt.neu
  mkdir -p "$VAR/alt.neu" || reject "Kein Platz für die Sicherung. Es wurde nichts geändert."
  copy_certs "$ETC/certs" "$VAR/alt.neu" && copy_proxy "$PROXY" "$VAR/alt.neu/proxy" || reject "Die Sicherung ist gescheitert. Es wurde nichts geändert."
  rm -f /var/lib/pdh-internet/nextcloud
  [[ -z ${J[nextcloud]:-} || ! -f ${J[nextcloud]}/occ ]] || printf '%s\n' "${J[nextcloud]}" >"$VAR/nextcloud"
  if [[ $(readlink -f "$0") != "$SELF" ]]; then
    install -m 755 "$0" "$SELF.neu" && mv -f "$SELF.neu" "$SELF" || reject "$SELF ist nicht beschreibbar. Es wurde nichts geändert."
  fi
  # Zwischen Auftrag und hier vergeht bis zu einer Minute: Hat dieser Server inzwischen die Rolle gewechselt, gilt der Auftrag nicht mehr
  case "${J[rolle]:-}:$(db_role)" in
    passiv:aktiv | aktiv:passiv) reject "Die Rollen im Verbund haben gewechselt. Es wurde nichts geändert." ;;
  esac
  # Wecker vor dem Zustand: Solange dieser Lauf die Sperre hält, tut er nichts; bricht er hier ab, schaltet sich der Wecker selbst aus.
  if ! watch_on; then
    watch_done
    reject "Der Wecker für den Rückweg ließ sich nicht stellen. Es wurde nichts geändert."
  fi
  rm -rf /var/lib/pdh-internet/alt.vor /run/pdh-internet/zurueck-fertig
  [[ ! -d $VAR/alt ]] || mv "$VAR/alt" "$VAR/alt.vor" || reject "Die Sicherung ist gescheitert. Es wurde nichts geändert."
  local down=0
  [[ ! -f $PROXY/unit ]] || systemctl is-active --quiet "$RELAY.service" || down=1
  k=0 # Hinweis zu Docker nicht beim Eintragen eines Zertifikats: Dort steht er schon am Häkchen
  [[ ${J[action]:-} != add && ${J[docker]:-0} != 1 ]] && k=1
  if ! mv "$VAR/alt.neu" "$VAR/alt" || ! sync || ! save id "${J[id]}" phase applying by "${J[by]:-}" action "${J[action]:-}" docker "${J[docker]:-0}" \
    docker_done 0 docker_hint "$k" docker_run "$(docker_run)" relay_down "$down" end "" undo_at "" started "$(date +%s)" deadline "" msg "" warn "" nc_open 0 nc_warn "" confirmed_by "" changed "$(date +%s)"; then
    load # der alte Zustand gilt weiter, samt seiner Sicherung
    if [[ -d $VAR/alt.vor ]]; then
      rm -rf /var/lib/pdh-internet/alt
      mv "$VAR/alt.vor" "$VAR/alt"
    fi
    watch_done
    reject "Der Zustand ließ sich nicht speichern. Es wurde nichts geändert."
  fi
  rm -rf /var/lib/pdh-internet/alt.vor /var/lib/pdh-internet/hinweis

  if ! set_state "$JOB/neu" || ! sync_system; then restore "${WHY:-Das Eintragen ist gescheitert.}"; exit 1; fi
  restart_services
  if [[ ${J[docker]:-0} == 1 ]]; then
    save docker_done 1 || { restore "Der Zustand ließ sich nicht speichern."; exit 1; }
    restart_docker || { restore "Docker ist nach der Änderung nicht mehr gestartet."; exit 1; }
  elif [[ ${S[docker_hint]} == 1 ]]; then
    docker_later
  fi
  for k in "${J[health_agent]:-}" "${J[health_pdh]:-}"; do
    [[ -z $k ]] || "$agent" internet-health "$k" 120 || { restore "Nach dem Neustart antwortet ein Dienst nicht."; exit 1; }
  done
  if ! bad=$("$agent" internet-probe vergleich "$VAR/vorher.json" 2>/dev/null); then
    restore "Nach der Änderung war weniger erreichbar als vorher: $(one "${bad:-Prüfung gescheitert}")."; exit 1
  fi
  v=$(date +%s)
  save phase wait started "$v" deadline "$((v + J[frist]))" warn "$WARN" msg "" nc_open "$NC_OPEN" nc_warn "$NC_WARN" nc_tries 0 nc_next 0 ||
    { restore "Der Zustand ließ sich nicht speichern."; exit 1; }
  echo "Angewendet. Bitte innerhalb von $((J[frist] / 60)) Minuten bestätigen."
}

cmd_bestaetigen() { # bestaetigen <id> <wer>
  lock 20 || die "Die Änderung wird gerade angewendet oder zurückgenommen. Bitte gleich noch einmal."
  load
  [[ ${S[phase]:-} == wait && ${S[id]:-} == "${1:-}" ]] || die "Diese Änderung wartet nicht mehr auf Bestätigung."
  (($(date +%s) < ${S[deadline]:-0})) || die "Die Frist ist abgelaufen, die Änderung wird zurückgenommen."
  save phase confirmed confirmed_by "${2:-}" deadline "" changed "$(date +%s)" || die "Der Zustand ließ sich nicht speichern."
  forget_login
  job_gone
  watch_done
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
    *)
      [[ -z ${S[phase]:-} ]] || forget_login # ein abgebrochenes Bestätigen
      if [[ ${S[nc_open]:-0} == 1 ]]; then nc_later; else watch_off; fi ;;
  esac
}

cmd_zurueck() { # zurueck [--docker] [--id <Kennung>]; mit Kennung (von der Seite) nur genau diese Änderung
  local docker=0 id="" again=0
  while (($#)); do
    case $1 in
      --docker) docker=1 ;;
      --id) id=${2:-}; shift ;;
      *) die "Aufruf: pdh-internet zurueck [--docker]" ;;
    esac
    (($# == 0)) || shift
  done
  lock 180 || reject "Es läuft schon eine Änderung am Internetzugang. Bitte gleich noch einmal."
  load
  if [[ -n $id ]]; then
    [[ ${S[id]:-} == "$id" ]] || reject "Diese Änderung wartet nicht mehr auf Bestätigung."
    pending || { echo "Schon zurückgenommen oder bestätigt."; exit 0; }
  fi
  if pending; then
    # Dieselbe Rücknahme noch einmal: Was schon neu gestartet ist, startet nicht wieder
    [[ ${S[phase]} == restore_failed && ($docker == 0 || ${S[docker_done]:-0} == 1) ]] && again=1
    [[ $docker == 1 ]] && S[docker_done]=1
  else
    [[ ${S[phase]:-} != confirmed || -d $VAR/alt ]] ||
      die "Die letzte Änderung lässt sich nicht mehr zurücknehmen: Ein altes Kennwort oder Zertifikat hebt der Server nach dem Bestätigen nicht auf. Alles entfernen: sudo pdh-internet aus"
    [[ ${S[phase]:-} == confirmed ]] || die "Es gibt keine Änderung zum Zurücknehmen. Alles entfernen: sudo pdh-internet aus"
    # Das Häkchen von damals gilt nicht mehr: Docker startet nur mit --docker neu
    S[docker_done]=$docker S[docker_hint]=1 S[end]=""
    watch_on || true # Der Rückweg gilt auch hier: bricht er ab, macht der Wecker weiter.
    # Erst den Auftrag speichern, dann ändern: Sonst wüsste der Wecker nach einem Abbruch nichts davon
    if ! save phase restore_failed undo_at "$(date +%s)" msg "Die Rücknahme läuft."; then
      load
      watch_done
      die "Der Zustand ließ sich nicht speichern (Datenträger voll?). Es wurde nichts geändert. Bitte Platz schaffen und noch einmal aufrufen."
    fi
  fi
  ((again)) || rm -f /run/pdh-internet/zurueck-fertig
  restore "Die Änderung wurde von Hand zurückgenommen."
}

cmd_aus() {
  lock 180 || die "Es läuft noch eine Änderung. Bitte gleich noch einmal."
  load
  [[ ${S[phase]:-} == restore_failed && ${S[end]:-} == off && (${1:-} != --docker || ${S[docker_done]:-0} == 1) ]] || rm -f /run/pdh-internet/zurueck-fertig
  [[ $(readlink -f "$0") != "$LIB/pdh-internet" ]] || install -m 755 "$0" "$SELF" # der Wecker ruft $SELF
  S[docker_done]=0 S[docker_hint]=1 S[end]=off S[id]=${S[id]:-$(openssl rand -hex 16)}
  [[ ${1:-} == --docker ]] && S[docker_done]=1
  watch_on || true
  restore "Alle Stammzertifikate und der Proxy des PDH wurden entfernt."
}

cmd_abgleich() { # abgleich <Programm>: nach einem Update den Vermittler auf das neue Programm bringen; klappt das nicht, bleibt der alte
  lock 0 || die "Es läuft schon eine Änderung am Internetzugang."
  load
  pending && die "Eine Änderung wartet noch auf Bestätigung."
  [[ -f $PROXY/conf ]] || return 0
  if ! cmp -s "$0" "$SELF"; then
    install -m 755 "$0" "$SELF.neu" && mv -f "$SELF.neu" "$SELF" || die "$SELF ist nicht beschreibbar."
  fi
  keep_script || die "$LIB ist nicht beschreibbar."
  [[ -f $PROXY/unit && -x ${1:-} ]] || return 0
  which_program
  if [[ ! -f $EXE.alt ]] && cmp -s "$1" "$EXE" && systemctl is-active --quiet "$RELAY.service"; then return 0; fi
  relay_start "$1" || die "Der Vermittler startet weder mit dem neuen noch mit dem bisherigen Programm. Der Server versucht es weiter." # Restart=always
  cmp -s "$1" "$EXE" || die "Der Vermittler startet mit dem neuen Programm nicht, der bisherige läuft weiter."
  echo "Vermittler abgeglichen."
}

cmd_nextcloud() { # nach einer Übernahme: Nextcloud hat noch die Einstellungen des anderen Servers (eigener Port des Vermittlers, eigene Adressen)
  lock 0 || die "Es läuft schon eine Änderung am Internetzugang."
  load
  pending && die "Eine Änderung wartet noch auf Bestätigung."
  # Auch ohne eigene Änderung an diesem Server: Der andere hat vielleicht seinen Proxy hinterlassen
  [[ -n ${S[phase]:-} || -f /etc/pdh/internet-nextcloud/nc-proxy ]] || return 0
  [[ $(db_role) == aktiv ]] || die "Dieser Server ist nicht der aktive."
  if ! cmp -s "$0" "$SELF"; then
    install -m 755 "$0" "$SELF.neu" && mv -f "$SELF.neu" "$SELF" || die "$SELF ist nicht beschreibbar."
  fi
  [[ ${S[phase]:-} == restored || ${S[phase]:-} == off ]] && UNDO=1
  sync_nextcloud
  save nc_open "$NC_OPEN" nc_warn "$NC_WARN" nc_tries 0 nc_next 0 || die "Der Zustand ließ sich nicht speichern."
  if ((NC_OPEN)); then watch_on; else watch_off; fi # der Wecker holt es nach
  echo "Nextcloud abgeglichen.$NC_WARN"
}

cmd_status() {
  load
  local f n=0
  echo "Stand: ${S[phase]:-nichts eingetragen}"
  [[ -n ${S[msg]:-} ]] && echo "Meldung: ${S[msg]}"
  [[ -n ${S[warn]:-}${S[nc_warn]:-} ]] && echo "Hinweis:${S[warn]:-}${S[nc_warn]:-}"
  [[ ${S[phase]:-} == wait ]] && echo "Rücknahme ohne Bestätigung: $(date -d "@${S[deadline]}" '+%d.%m.%Y %H:%M:%S')"
  for f in "$ETC"/certs/*.crt; do
    [[ -f $f ]] || continue
    n=$((n + 1))
    openssl x509 -in "$f" -noout -subject -enddate -fingerprint -sha256
  done
  echo "Stammzertifikate vom PDH: $n"
  if [[ -f $PROXY/conf ]]; then
    f="ohne Anmeldung"
    [[ -f $PROXY/login ]] && f="mit Anmeldung"
    grep -q '^ident=' "$PROXY/conf" && f+=", mit eigenem Zertifikat"
    echo "Proxy vom PDH: $(sed -n 's/^url=//p' "$PROXY/conf") ($f)"
    [[ $f != *Zertifikat* ]] || sed -n 's/^ident=//p' "$PROXY/conf" | tr '|' '\n' | openssl x509 -noout -subject -enddate -fingerprint -sha256
    [[ ! -f $PROXY/unit ]] || echo "Verbindung zum Proxy ($RELAY.service): $(systemctl is-active "$RELAY.service")"
  else echo "Proxy vom PDH: keiner"; fi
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
  abgleich) cmd_abgleich "$@" ;; # vom Update-Agenten
  nextcloud) cmd_nextcloud ;;    # ebenso
  *) die "Aufruf: pdh-internet status | zurueck [--docker] | aus [--docker]" ;;
esac
