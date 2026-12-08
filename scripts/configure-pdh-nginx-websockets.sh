#!/usr/bin/env bash
set -Eeuo pipefail

# nginx vor dem PDH: WebSockets für Code-Editor, n8n und pgAdmin durchreichen
# (/code/, /n8n/, /pgadmin/). Ohne das laden die Seiten zwar, brechen aber mit
# „WebSocket close with status code 1006“ bzw. „Verbindung verloren“ ab.
#
# Setzt außerdem client_max_body_size (Standard 64m) auf Serverebene vor „location / {“,
# wenn die Site dort noch keine Grenze hat – sonst lehnt nginx jedes Foto über 1 MB mit
# „413 Request Entity Too Large“ ab, bevor das PDH es sieht. Eine vorhandene Grenze bleibt.
#
# Trägt in die nginx-Site des PDH vor „location / {“ je Pfad einen Block
#   location ^~ /PFAD/ { … Upgrade/Connection, HTTP/1.1, lange Zeitlimits … }
# ein (gleiches proxy_pass-Ziel wie die Site) – nur für Pfade, die noch keinen
# eigenen location-Block haben – und legt die map $connection_upgrade an, falls
# es sie noch nicht gibt. Sicherung der Site wird angelegt; bei Fehler in
# „nginx -t“ wird sie zurückgespielt.

SITE=""
PATHS="code n8n pgadmin"
BODY="64m"
MAP_FILE="${PDH_NGINX_MAP_FILE:-/etc/nginx/conf.d/pdh-websocket-map.conf}"
BACKUP_DIR="${PDH_NGINX_BACKUP_DIR:-/etc/nginx/pdh-backups}"
# PDH_NGINX_TEST=1: ohne root, ohne nginx -t und ohne Neuladen (Test der Textänderung)
nginx_test() { [[ -n "${PDH_NGINX_TEST:-}" ]] && return 0; nginx -t; }
nginx_reload() { [[ -n "${PDH_NGINX_TEST:-}" ]] && return 0; systemctl reload nginx; }

log() { printf '\n==> %s\n' "$*"; }
err() { printf '\nFEHLER: %s\n' "$*" >&2; }

usage() {
  cat <<'USAGE'
nginx: WebSockets für /code/, /n8n/ und /pgadmin/ des PDH durchreichen.

Optionen:
  --pdh-site DATEI   nginx-Site des PDH (sonst automatisch gesucht)
  --paths "a b"      Pfade (Standard: "code n8n pgadmin")
  --max-body 64m     client_max_body_size der Site (Standard 64m; Fotos und Dokumente)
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

# --- Wirksame Grenze erkennen -------------------------------------------------------------------
# 64m -> Bytes (0 = unbegrenzt, -1 = nicht lesbar, z. B. eine Variable)
to_bytes() {
  local v="${1,,}"
  [[ "$v" =~ ^([0-9]+)([kmg]?)$ ]] || { echo -1; return; }
  local n="${BASH_REMATCH[1]}" u="${BASH_REMATCH[2]}"
  case "$u" in k) echo $((n * 1024)) ;; m) echo $((n * 1048576)) ;; g) echo $((n * 1073741824)) ;; *) echo "$n" ;; esac
}
# Werte von client_max_body_size auf Serverebene der Site (nicht in location-Blöcken)
site_values() {
  awk '
    { code = $0; gsub(/"[^"]*"/, "", code); gsub(/\047[^\047]*\047/, "", code); sub(/#.*/, "", code)
      if (depth == 0 && code ~ /^[[:space:]]*server[[:space:]]*\{/) inserver = 1
      if (inserver && depth == 1 && code ~ /^[[:space:]]*client_max_body_size[[:space:]]/) {
        v = code; sub(/^[[:space:]]*client_max_body_size[[:space:]]+/, "", v); sub(/[[:space:]]*;.*/, "", v); print v }
      o = gsub(/\{/, "{", code); c = gsub(/\}/, "}", code); depth += o - c
      if (inserver && depth == 0) inserver = 0 }' "$1"
}
# Ausgabe von „nginx -T“ (PDH_NGINX_DUMP_FILE ersetzt sie im Test; im Testlauf ohne Datei: leer)
nginx_dump() {
  if [[ -n "${PDH_NGINX_DUMP_FILE:-}" ]]; then cat "$PDH_NGINX_DUMP_FILE"
  elif [[ -n "${PDH_NGINX_TEST:-}" ]]; then :
  else nginx -T 2>/dev/null || true; fi
}
# letzter Wert von client_max_body_size auf http-Ebene (nginx.conf in „http {“, alle eingebundenen Dateien
# oberhalb jedes Blocks) – auch aus per include geladenen Dateien
http_value() {
  nginx_dump | awk '
    /^# configuration file / { f = $4; sub(/:$/, "", f); depth = 0; main = (f ~ /nginx\.conf$/); next }
    { code = $0; gsub(/"[^"]*"/, "", code); gsub(/\047[^\047]*\047/, "", code); sub(/#.*/, "", code)
      if (code ~ /\{/) { w = code; sub(/^[[:space:]]+/, "", w); sub(/[[:space:]{].*/, "", w); blk[depth] = w }
      if (code ~ /^[[:space:]]*client_max_body_size[[:space:]]/ && ((main && depth == 1 && blk[0] == "http") || (!main && depth == 0))) {
        v = code; sub(/^[[:space:]]*client_max_body_size[[:space:]]+/, "", v); sub(/[[:space:]]*;.*/, "", v); last = v }
      o = gsub(/\{/, "{", code); c = gsub(/\}/, "}", code); depth += o - c }
    END { if (last != "") print last }'
}

want_bytes="$(to_bytes "$BODY")"
WARN=""
SKIP_BODY=0
site_vals="$(site_values "$SITE" | tr '\n' ' ')"
if [[ -n "${site_vals// }" ]]; then
  for v in $site_vals; do
    b="$(to_bytes "$v")"
    if [[ "$b" -gt 0 && "$b" -lt "$want_bytes" ]]; then
      WARN="client_max_body_size ist in $SITE nur $v (kleiner als $BODY) – nginx lehnt größere Anfragen mit „413 Request Entity Too Large“ ab. Das Skript ändert vorhandene Werte nicht: bitte von Hand auf mindestens $BODY erhöhen."
      err "WARNUNG: $WARN"
    fi
  done
  [[ -z "$WARN" ]] && log "client_max_body_size: in der Site schon $site_vals wirksam – bleibt unverändert"
else
  hv="$(http_value || true)"
  if [[ -n "$hv" ]]; then
    hb="$(to_bytes "$hv")"
    if [[ "$hb" -eq 0 || "$hb" -ge "$want_bytes" ]]; then
      SKIP_BODY=1
      log "client_max_body_size: auf http-Ebene schon $hv wirksam – nichts einzutragen"
    elif [[ "$hb" -gt 0 ]]; then
      log "client_max_body_size: auf http-Ebene nur $hv – die Site bekommt eine eigene Grenze von $BODY"
    fi
  fi
fi

# Grenze für große Uploads: je server-Block vor „location / {“, wenn dort noch keine steht
if [[ "$SKIP_BODY" -eq 0 ]]; then
mkdir -p "$BACKUP_DIR"
body_backup="$BACKUP_DIR/$(basename "$SITE").body.$(date +%Y%m%d%H%M%S)"
cp "$SITE" "$body_backup"
awk -v body="$BODY" '
  {
    code = $0; gsub(/"[^"]*"/, "", code); gsub(/\047[^\047]*\047/, "", code); sub(/#.*/, "", code)
    if (depth == 0 && code ~ /^[[:space:]]*server[[:space:]]*\{/) { inserver = 1; n = 0; has = 0; locpos = 0 }
    if (inserver) {
      buf[++n] = $0
      if (depth == 1 && code ~ /^[[:space:]]*client_max_body_size[[:space:]]/) has = 1
      if (depth == 1 && !locpos && code ~ /^[[:space:]]*location[[:space:]]+\/[[:space:]]*\{/) locpos = n
    } else print
    o = gsub(/\{/, "{", code); c = gsub(/\}/, "}", code); depth += o - c
    if (inserver && depth == 0) {
      for (i = 1; i <= n; i++) {
        if (i == locpos && !has) {
          match(buf[i], /^[[:space:]]*/); ind = substr(buf[i], 1, RLENGTH)
          print ind "# PDH: große Fotos und Dokumente hochladen (scripts/configure-pdh-nginx-websockets.sh)"
          print ind "client_max_body_size " body ";"
        }
        print buf[i]
      }
      inserver = 0
    }
  }
  END { if (inserver) for (i = 1; i <= n; i++) print buf[i] }' "$body_backup" > "$SITE"
if cmp -s "$body_backup" "$SITE"; then
  log "client_max_body_size: schon gesetzt – bleibt unverändert"
  rm -f "$body_backup"
elif nginx_test; then
  log "client_max_body_size $BODY eingetragen"
else
  err "nginx -t meldet einen Fehler – Änderung wird zurückgenommen."
  cp "$body_backup" "$SITE"
  exit 1
fi
fi

# Abschluss mit Hinweis, wenn eine vorhandene Grenze zu klein ist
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
if [[ -z "${missing// }" ]]; then
  log "Nichts zu tun."
  nginx_test && nginx_reload
  done_note
  exit 0
fi
log "Ziel: $UPSTREAM – neue Blöcke für:$missing"

# Sicherung außerhalb von sites-enabled – nginx lädt dort jede Datei mit
mkdir -p "$BACKUP_DIR"
backup="$BACKUP_DIR/$(basename "$SITE").ws.$(date +%Y%m%d%H%M%S)"
cp "$SITE" "$backup"
map_created=0
if ! grep -RqsE 'map[[:space:]]+\$http_upgrade[[:space:]]+\$connection_upgrade' /etc/nginx; then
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

awk -v up="$UPSTREAM" -v paths="$missing" '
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
  { print }' "$backup" > "$SITE"

if nginx_test; then
  nginx_reload
  if [[ -n "$WARN" ]]; then log "Fertig, aber mit Warnung (siehe oben) – große Fotos gehen erst nach Anpassen der Grenze."; done_note
  else log "Fertig – Seiten im Browser neu laden (Strg+F5)."; fi
else
  err "nginx -t meldet einen Fehler – Änderung wird zurückgenommen."
  cp "$backup" "$SITE"
  [[ $map_created -eq 1 ]] && rm -f "$MAP_FILE"
  nginx_test && nginx_reload || true
  exit 1
fi
