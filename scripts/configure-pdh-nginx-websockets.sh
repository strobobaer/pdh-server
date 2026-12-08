#!/usr/bin/env bash
set -Eeuo pipefail

# nginx vor dem PDH: WebSockets für Code-Editor, n8n und pgAdmin durchreichen
# (/code/, /n8n/, /pgadmin/). Ohne das laden die Seiten zwar, brechen aber mit
# „WebSocket close with status code 1006“ bzw. „Verbindung verloren“ ab.
#
# Sorgt außerdem dafür, dass nginx Fotos und Dokumente bis 64 MB zum PDH durchlässt (sonst „413 Request
# Entity Too Large“ schon bei 1 MB, bevor das PDH die Datei sieht). Das Skript arbeitet nur im server-Block
# der PDH-Site und nur in dessen „location / {“:
#   - Steht dort (oder im server-Block der Site) schon eine Grenze, bleibt sie unverändert; ist sie kleiner
#     als gewünscht, meldet das Skript eine Warnung (Exit 0, aber deutlich).
#   - Steht keine Grenze in der Site, trägt es genau eine Zeile in „location / {“ ein. Die Grenze in der
#     location gilt vor jeder Grenze aus „http {“ oder aus einer eingebundenen Datei des server-Blocks – ohne
#     „nginx -T“ auszuwerten, das den Gültigkeitsbereich der Werte nicht verlässlich unterscheiden lässt.
#     Eine Grenze auf http-Ebene, die größer ist, wird für „/“ damit auf den gewünschten Wert gesetzt (das PDH
#     nimmt ohnehin höchstens 64 MB je Anfrage).
#   - Bindet „location / {“ eine Datei ein (include) oder steht der Block in einer Zeile, schreibt das Skript
#     nichts und warnt.
#
# Trägt in die nginx-Site des PDH vor „location / {“ je Pfad einen Block
#   location ^~ /PFAD/ { … Upgrade/Connection, HTTP/1.1, lange Zeitlimits … }
# ein (gleiches proxy_pass-Ziel wie die Site) – nur für Pfade, die noch keinen
# eigenen location-Block haben – und legt die map $connection_upgrade an, falls
# es sie noch nicht gibt.
#
# Schreiben: Die Site wird nie direkt überschrieben. Zuerst Sicherung nach
# <Sicherungsordner>/<Site>.bak-<Datum>, dann die neue Fassung in eine Hilfsdatei im selben Ordner
# (versteckt, nginx lädt sie nicht), atomar per „mv“ an die Stelle der Site, danach „nginx -t“. Schlägt
# irgendetwas fehl (auch awk oder nginx -t), wird die Sicherung zurückgespielt und das Skript endet mit
# einem Fehlercode ungleich 0.

SITE=""
PATHS="code n8n pgadmin"
BODY="64m"
MAP_FILE="${PDH_NGINX_MAP_FILE:-/etc/nginx/conf.d/pdh-websocket-map.conf}"
BACKUP_DIR="${PDH_NGINX_BACKUP_DIR:-/etc/nginx/pdh-backups}"
AWK="${PDH_NGINX_AWK:-awk}"
# PDH_NGINX_TEST=1: ohne root, ohne nginx -t und ohne Neuladen (Test der Textänderung);
# PDH_NGINX_TEST_FAIL=1 lässt dabei „nginx -t“ fehlschlagen (Test der Rücknahme)
nginx_test() {
  if [[ -n "${PDH_NGINX_TEST:-}" ]]; then [[ -z "${PDH_NGINX_TEST_FAIL:-}" ]]; return; fi
  nginx -t
}
nginx_reload() { [[ -n "${PDH_NGINX_TEST:-}" ]] && return 0; systemctl reload nginx; }

log() { printf '\n==> %s\n' "$*"; }
err() { printf '\nFEHLER: %s\n' "$*" >&2; }

usage() {
  cat <<'USAGE'
nginx: WebSockets für /code/, /n8n/ und /pgadmin/ des PDH durchreichen und Uploads bis 64 MB zulassen.

Optionen:
  --pdh-site DATEI   nginx-Site des PDH (sonst automatisch gesucht)
  --paths "a b"      Pfade (Standard: "code n8n pgadmin")
  --max-body 64m     client_max_body_size für „location /“ (Standard 64m; Fotos und Dokumente)
  -h, --help         Hilfe

Beispiel:
  sudo bash scripts/configure-pdh-nginx-websockets.sh
USAGE
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --pdh-site) SITE="${2:-}"; shift 2 ;;
    --paths) PATHS="${2:-}"; shift 2 ;;
    --max-body) BODY="${2:-}"; shift 2 ;;
    -h|--help) usage; exit 0 ;;
    *) err "Unbekanntes Argument: $1"; usage; exit 2 ;;
  esac
done

[[ "${EUID}" -eq 0 || -n "${PDH_NGINX_TEST:-}" ]] || { err "Bitte mit sudo ausführen."; exit 1; }
[[ "$BODY" =~ ^[0-9]+[kKmMgG]?$ ]] || { err "Ungültige Grenze: $BODY (z. B. 64m)"; exit 2; }
[[ -n "${PDH_NGINX_TEST:-}" ]] || command -v nginx >/dev/null || { err "nginx nicht gefunden – läuft das PDH ohne nginx, ist dieses Skript nicht nötig."; exit 1; }

if [[ -z "$SITE" ]]; then
  for c in /etc/nginx/sites-enabled/pdh /etc/nginx/sites-available/pdh /etc/nginx/sites-enabled/pdh.conf /etc/nginx/sites-available/pdh.conf; do
    [[ -f "$c" ]] && { SITE="$(readlink -f "$c")"; break; }
  done
fi
if [[ -z "$SITE" ]]; then
  SITE="$(grep -RslE '127\.0\.0\.1:8090|localhost:8090' /etc/nginx/sites-enabled /etc/nginx/conf.d 2>/dev/null | head -n 1 || true)"
  [[ -n "$SITE" ]] && SITE="$(readlink -f "$SITE")"
fi
[[ -n "$SITE" && -f "$SITE" ]] || { err "nginx-Site des PDH nicht gefunden. Mit --pdh-site /etc/nginx/sites-available/… angeben."; exit 1; }
log "PDH-Site: $SITE"

UPSTREAM="$(grep -oE 'proxy_pass[[:space:]]+http://[^;[:space:]]+' "$SITE" | head -n 1 | awk '{print $2}')"
UPSTREAM="${UPSTREAM%/}"
[[ -n "$UPSTREAM" ]] || { err "Kein proxy_pass in $SITE gefunden."; exit 1; }
grep -qE '^[[:space:]]*location[[:space:]]+/[[:space:]]*\{' "$SITE" || { err "Kein „location / {“ in $SITE – Blöcke bitte von Hand eintragen (Handbuch)."; exit 1; }

# --- Rücknahme ---------------------------------------------------------------------------------
backup=""          # Sicherung der Site vor der ersten Änderung ("" = noch nichts geändert)
map_created=0
committed=0
restore_site() {
  [[ -n "$backup" && -f "$backup" ]] || return 0
  local t
  t="$(mktemp "$(dirname "$SITE")/.$(basename "$SITE").restore.XXXXXX")" || return 1
  cp -p "$backup" "$t" && mv -f "$t" "$SITE" || { rm -f "$t"; return 1; }
  [[ $map_created -eq 1 ]] && rm -f "$MAP_FILE"
  return 0
}
# endet das Skript mit einem Fehler (auch durch „set -e“), nachdem die Site geändert wurde: Sicherung zurück
on_exit() {
  local rc=$?
  if [[ $rc -ne 0 && $committed -eq 0 && -n "$backup" ]]; then
    err "Abbruch – die Site wird aus der Sicherung zurückgespielt."
    restore_site || err "Zurückspielen fehlgeschlagen – Sicherung: $backup"
    nginx_test >/dev/null 2>&1 && nginx_reload >/dev/null 2>&1 || true
  fi
  exit $rc
}
trap on_exit EXIT

# Neue Fassung der Site: Ausgabe des Befehls in eine versteckte Hilfsdatei im selben Ordner, dann atomar
# an die Stelle der Site. Fehlschlag (oder leere Ausgabe) lässt die Site unverändert.
replace_site() {
  local t
  t="$(mktemp "$(dirname "$SITE")/.$(basename "$SITE").new.XXXXXX")" || return 1
  if ! "$@" > "$t" || [[ ! -s "$t" ]]; then rm -f "$t"; return 1; fi
  chmod --reference="$SITE" "$t" 2>/dev/null || true
  chown --reference="$SITE" "$t" 2>/dev/null || true
  mv -f "$t" "$SITE" || { rm -f "$t"; return 1; }
}
make_backup() {
  [[ -z "$backup" ]] || return 0
  mkdir -p "$BACKUP_DIR"
  local b="$BACKUP_DIR/$(basename "$SITE").bak-$(date +%Y%m%d-%H%M%S)"
  cp -p "$SITE" "$b" || return 1
  backup="$b"
}

# --- Grenze für große Uploads -------------------------------------------------------------------
# 64m -> Bytes (0 = unbegrenzt, -1 = nicht lesbar, z. B. eine Variable)
to_bytes() {
  local v="${1,,}"
  [[ "$v" =~ ^([0-9]+)([kmg]?)$ ]] || { echo -1; return; }
  local n="${BASH_REMATCH[1]}" u="${BASH_REMATCH[2]}"
  case "$u" in k) echo $((n * 1024)) ;; m) echo $((n * 1048576)) ;; g) echo $((n * 1073741824)) ;; *) echo "$n" ;; esac
}
# Gemeinsames awk-Programm: nur server-Blöcke mit „location /“ samt proxy_pass (die PDH-Site).
#   mode=report: je solchem Block eine Zeile LOC <Wert> | INC | ONELINE | SRV <Wert> | INS
#   mode=write : die Datei, mit einer Zeile in „location /“ dort, wo INS gemeldet würde
BODY_AWK='
  function clean(s) { gsub(/"[^"]*"/, "", s); gsub(/\047[^\047]*\047/, "", s); sub(/#.*/, "", s); return s }
  function val(s,  v) { v = s; sub(/^[[:space:]]*client_max_body_size[[:space:]]+/, "", v); sub(/[[:space:]]*;.*/, "", v); return v }
  {
    code = clean($0)
    if (depth == 0 && code ~ /^[[:space:]]*server[[:space:]]*\{/) { inserver = 1; n = 0; locpos = 0; srvval = ""; locval = ""; locinc = 0; pp = 0; oneline = 0; inloc = 0 }
    if (inserver) {
      buf[++n] = $0
      if (depth == 1 && !locpos && code ~ /^[[:space:]]*location[[:space:]]+\/[[:space:]]*\{/) {
        locpos = n; inloc = 1
        if (code !~ /\{[[:space:]]*$/ || code ~ /\}/) oneline = 1
      } else if (depth == 1 && code ~ /^[[:space:]]*client_max_body_size[[:space:]]/) srvval = val(code)
      else if (inloc && depth == 2) {
        if (code ~ /^[[:space:]]*client_max_body_size[[:space:]]/) locval = val(code)
        if (code ~ /^[[:space:]]*include[[:space:]]/) locinc = 1
        if (code ~ /^[[:space:]]*proxy_pass[[:space:]]/) pp = 1
      }
    } else if (mode == "write") print
    o = gsub(/\{/, "{", code); c = gsub(/\}/, "}", code); depth += o - c
    if (inloc && depth == 1 && n > locpos) inloc = 0
    if (inserver && depth == 0) {
      st = ""
      if (locpos && oneline) st = "ONELINE"
      else if (locpos && pp) {
        if (locval != "") st = "LOC " locval
        else if (locinc) st = "INC"
        else if (srvval != "") st = "SRV " srvval
        else st = "INS"
      }
      if (mode == "report") { if (st != "") print st }
      else for (i = 1; i <= n; i++) {
        print buf[i]
        if (i == locpos && st == "INS") {
          match(buf[i], /^[[:space:]]*/); ind = substr(buf[i], 1, RLENGTH)
          print ind "    # PDH: große Fotos und Dokumente hochladen (scripts/configure-pdh-nginx-websockets.sh)"
          print ind "    client_max_body_size " body ";"
        }
      }
      inserver = 0
    }
  }
  END { if (inserver && mode == "write") for (i = 1; i <= n; i++) print buf[i] }'
body_report() { "$AWK" -v mode=report -v body="$BODY" "$BODY_AWK" "$SITE"; }
body_write() { "$AWK" -v mode=write -v body="$BODY" "$BODY_AWK" "$SITE"; }

want_bytes="$(to_bytes "$BODY")"
WARN=""
NEED_BODY=0
if ! report="$(body_report)"; then err "Die Site konnte nicht gelesen werden (awk)."; exit 1; fi
if [[ -z "$report" ]]; then
  WARN="In $SITE gibt es keinen server-Block mit „location /“ und proxy_pass – client_max_body_size bitte von Hand eintragen."
  err "WARNUNG: $WARN"
fi
while IFS= read -r line; do
  [[ -n "$line" ]] || continue
  kind="${line%% *}"; v="${line#* }"
  case "$kind" in
    INS) NEED_BODY=1 ;;
    INC) WARN="„location /“ bindet eine Datei ein (include) – das Skript schreibt dort nichts. Bitte prüfen, dass client_max_body_size mindestens $BODY ist."; err "WARNUNG: $WARN" ;;
    ONELINE) WARN="„location /“ steht in $SITE in einer Zeile – das Skript schreibt dort nichts. Bitte von Hand client_max_body_size $BODY eintragen."; err "WARNUNG: $WARN" ;;
    LOC|SRV)
      b="$(to_bytes "$v")"
      if [[ "$b" -eq -1 ]]; then
        WARN="client_max_body_size „$v“ in $SITE ist nicht lesbar (Variable?) – bitte prüfen, dass mindestens $BODY gilt."; err "WARNUNG: $WARN"
      elif [[ "$b" -gt 0 && "$b" -lt "$want_bytes" ]]; then
        WARN="client_max_body_size ist in $SITE nur $v (kleiner als $BODY) – nginx lehnt größere Anfragen mit „413 Request Entity Too Large“ ab. Das Skript ändert vorhandene Werte nicht: bitte von Hand auf mindestens $BODY erhöhen."; err "WARNUNG: $WARN"
      else
        log "client_max_body_size: in der Site schon $v wirksam – bleibt unverändert"
      fi ;;
  esac
done <<< "$report"

# Abschluss mit Hinweis, wenn eine vorhandene Grenze zu klein oder nicht prüfbar ist
done_note() { [[ -z "$WARN" ]] || err "Mit Warnung beendet: $WARN"; }

# Pfade ohne eigenen location-Block (auch von Hand eingetragene zählen)
missing=""
for p in $PATHS; do
  [[ "$p" =~ ^[a-z0-9-]+$ ]] || { err "Ungültiger Pfad: $p"; exit 2; }
  if grep -qE "^[[:space:]]*location[[:space:]]+(\^~[[:space:]]+)?/${p}/?[[:space:]]*\{" "$SITE"; then
    log "/${p}/ hat schon einen eigenen Block – bleibt unverändert"
  else
    missing="$missing $p"
  fi
done

if [[ $NEED_BODY -eq 0 && -z "${missing// }" ]]; then
  log "Nichts zu ändern."
  if nginx_test; then nginx_reload || { err "nginx konnte nicht neu geladen werden."; exit 1; }
  else err "nginx -t meldet einen Fehler (nicht durch dieses Skript verursacht) – nichts geändert."; exit 1; fi
  committed=1
  done_note
  exit 0
fi

make_backup || { err "Sicherung nicht möglich – nichts geändert."; exit 1; }
log "Sicherung: $backup"

if [[ $NEED_BODY -eq 1 ]]; then
  replace_site body_write || { err "Die Grenze konnte nicht eingetragen werden – Site unverändert."; exit 1; }
  log "client_max_body_size $BODY in „location /“ eingetragen"
fi

if [[ -n "${missing// }" ]]; then
  log "Ziel: $UPSTREAM – neue Blöcke für:$missing"
  if ! grep -RqsE 'map[[:space:]]+\$http_upgrade[[:space:]]+\$connection_upgrade' /etc/nginx 2>/dev/null; then
    log "map \$connection_upgrade anlegen ($MAP_FILE)"
    cat > "$MAP_FILE" <<'EOF'
# PDH: WebSocket-Upgrade (scripts/configure-pdh-nginx-websockets.sh)
map $http_upgrade $connection_upgrade {
    default upgrade;
    ''      close;
}
EOF
    map_created=1
  fi
  ws_write() {
    "$AWK" -v up="$UPSTREAM" -v paths="$missing" '
      /^[[:space:]]*location[[:space:]]+\/[[:space:]]*\{/ {
        match($0, /^[[:space:]]*/); ind = substr($0, 1, RLENGTH)
        n = split(paths, ps, " ")
        for (i = 1; i <= n; i++) {
          if (ps[i] == "") continue
          print ind "# PDH: WebSockets für /" ps[i] "/ (scripts/configure-pdh-nginx-websockets.sh)"
          print ind "location ^~ /" ps[i] "/ {"
          print ind "    proxy_pass " up ";"
          print ind "    proxy_http_version 1.1;"
          print ind "    proxy_set_header Upgrade $http_upgrade;"
          print ind "    proxy_set_header Connection $connection_upgrade;"
          print ind "    proxy_set_header Host $host;"
          print ind "    proxy_set_header X-Real-IP $remote_addr;"
          print ind "    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;"
          print ind "    proxy_set_header X-Forwarded-Proto $scheme;"
          print ind "    proxy_read_timeout 1d;"
          print ind "    proxy_send_timeout 1d;"
          print ind "    proxy_buffering off;"
          print ind "    client_max_body_size 200m;"
          print ind "}"
        }
      }
      { print }' "$SITE"
  }
  replace_site ws_write || { err "Die WebSocket-Blöcke konnten nicht eingetragen werden – Site wird zurückgespielt."; exit 1; }
fi

if ! nginx_test; then
  err "nginx -t meldet einen Fehler – Änderung wird zurückgenommen."
  exit 1   # on_exit spielt die Sicherung zurück und lädt nginx nur bei bestandenem Test neu
fi
nginx_reload || { err "nginx konnte nicht neu geladen werden – Änderung wird zurückgenommen."; exit 1; }
committed=1
if [[ -n "$WARN" ]]; then log "Fertig, aber mit Warnung (siehe oben) – große Fotos gehen erst nach Anpassen der Grenze."; done_note
else log "Fertig – Seiten im Browser neu laden (Strg+F5)."; fi
