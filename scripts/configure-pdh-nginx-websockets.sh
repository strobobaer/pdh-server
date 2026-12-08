#!/usr/bin/env bash
set -Eeuo pipefail

# nginx vor dem PDH: WebSockets für Code-Editor, n8n und pgAdmin durchreichen
# (/code/, /n8n/, /pgadmin/). Ohne das laden die Seiten zwar, brechen aber mit
# „WebSocket close with status code 1006“ bzw. „Verbindung verloren“ ab.
#
# Sorgt außerdem dafür, dass nginx Fotos und Dokumente bis 64 MB zum PDH durchlässt (sonst „413 Request
# Entity Too Large“ schon bei 1 MB, bevor das PDH die Datei sieht).
#
# Das Skript arbeitet nur in dem server-Block, dessen „location / {“ per proxy_pass auf den PDH-Port zeigt
# (Vorgabe 8090, wie in PDH_SERVER_PORT der .env; Option --pdh-port). Gibt es keinen oder mehrere solche Blöcke
# in der Site, ändert es nichts, warnt und endet mit Fehlercode 1. Das Ziel der WebSocket-Blöcke kommt aus
# genau diesem proxy_pass. Fremde Blöcke derselben Datei bleiben unangetastet.
#   - Steht in „location /“ oder im server-Block dieses Blocks schon eine client_max_body_size, bleibt sie
#     unverändert; ist sie kleiner als gewünscht, meldet das Skript eine Warnung (Exit 0, aber deutlich).
#   - Steht dort keine, trägt es genau eine Zeile in „location /“ ein. Die Grenze in der location gilt vor jeder
#     Grenze aus „http {“ oder einer eingebundenen Datei – ohne „nginx -T“ auszuwerten, das den Gültigkeits-
#     bereich der Werte nicht verlässlich unterscheiden lässt. Eine größere Grenze auf http-Ebene wird für „/“
#     damit auf den gewünschten Wert gesetzt (das PDH nimmt ohnehin höchstens 64 MB je Anfrage).
#   - Bindet „location /“ eine Datei ein (include) oder steht der Block in einer Zeile, schreibt das Skript
#     nichts und warnt.
#
# Je Pfad (code, n8n, pgadmin) kommt vor „location / {“ ein Block
#   location ^~ /PFAD/ { … Upgrade/Connection, HTTP/1.1, lange Zeitlimits … }
# in diesen server-Block – nur für Pfade, die dort noch keinen eigenen location-Block haben – und die
# map $connection_upgrade wird angelegt, falls es sie noch nicht gibt (eine vorhandene Map-Datei wird nie
# überschrieben: gesichert und nur ergänzt, bei der Rücknahme wiederhergestellt).
#
# Schreiben: Die Site wird nie direkt überschrieben. Zuerst Sicherung nach
# <Sicherungsordner>/<Site>.bak-<Datum>, dann die neue Fassung in eine Hilfsdatei im selben Ordner
# (versteckt, nginx lädt sie nicht). Vor dem Austausch prüft das Skript, dass die neue Fassung nur Zeilen
# hinzufügt (nichts entfernt oder ändert). Dann atomar per „mv“ an die Stelle der Site und „nginx -t“. Schlägt
# irgendetwas fehl (auch awk oder nginx -t), wird die Sicherung zurückgespielt und das Skript endet mit
# einem Fehlercode ungleich 0.
#
# Warum kein „nginx -t -c <Prüfkopie>“ vor dem Austausch: Die Site wird je nach Einrichtung über eine
# Wildcard (include sites-enabled/*), einen Symlink, conf.d oder verschachtelte Includes geladen; „das include,
# das auf die Site zeigt“ lässt sich daraus nicht verlässlich in eine Kopie umschreiben, und eine falsch
# umgebaute Kopie würde die alte Site prüfen und ein Bestehen vortäuschen. Darum bleibt es bei der Prüfung
# „nur Zeilen hinzugefügt“, mv, „nginx -t“ und Rücknahme (das Fenster, in dem ein gleichzeitiger Neustart von
# nginx die neue Fassung läse, ist die Zeit zwischen mv und Rücknahme, wenige Hundertstel Sekunden).

SITE=""
PATHS="code n8n pgadmin"
BODY="64m"
PORT="${PDH_SERVER_PORT:-8090}"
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
  --pdh-port PORT    Port des PDH (Vorgabe: PDH_SERVER_PORT oder 8090); nur der server-Block, dessen
                     „location /“ auf diesen Port zeigt, wird geändert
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
    --pdh-port) PORT="${2:-}"; shift 2 ;;
    --paths) PATHS="${2:-}"; shift 2 ;;
    --max-body) BODY="${2:-}"; shift 2 ;;
    -h|--help) usage; exit 0 ;;
    *) err "Unbekanntes Argument: $1"; usage; exit 2 ;;
  esac
done

[[ "${EUID}" -eq 0 || -n "${PDH_NGINX_TEST:-}" ]] || { err "Bitte mit sudo ausführen."; exit 1; }
[[ "$BODY" =~ ^[0-9]+[kKmMgG]?$ ]] || { err "Ungültige Grenze: $BODY (z. B. 64m)"; exit 2; }
[[ "$PORT" =~ ^[0-9]{1,5}$ ]] || { err "Ungültiger Port: $PORT"; exit 2; }
for p in $PATHS; do [[ "$p" =~ ^[a-z0-9-]+$ ]] || { err "Ungültiger Pfad: $p"; exit 2; }; done
[[ -n "${PDH_NGINX_TEST:-}" ]] || command -v nginx >/dev/null || { err "nginx nicht gefunden – läuft das PDH ohne nginx, ist dieses Skript nicht nötig."; exit 1; }

if [[ -z "$SITE" ]]; then
  for c in /etc/nginx/sites-enabled/pdh /etc/nginx/sites-available/pdh /etc/nginx/sites-enabled/pdh.conf /etc/nginx/sites-available/pdh.conf; do
    [[ -f "$c" ]] && { SITE="$(readlink -f "$c")"; break; }
  done
fi
if [[ -z "$SITE" ]]; then
  SITE="$(grep -RslE "(127\.0\.0\.1|localhost):${PORT}" /etc/nginx/sites-enabled /etc/nginx/conf.d 2>/dev/null | head -n 1 || true)"
  [[ -n "$SITE" ]] && SITE="$(readlink -f "$SITE")"
fi
[[ -n "$SITE" && -f "$SITE" ]] || { err "nginx-Site des PDH nicht gefunden. Mit --pdh-site /etc/nginx/sites-available/… angeben."; exit 1; }
log "PDH-Site: $SITE (PDH-Port $PORT)"

# --- Rücknahme ---------------------------------------------------------------------------------
backup=""          # Sicherung der Site vor der ersten Änderung ("" = noch nichts geändert)
map_created=0
map_backup=""      # Sicherung einer schon vorhandenen Map-Datei
committed=0
restore_site() {
  local rc=0 t
  if [[ -n "$backup" && -f "$backup" ]]; then
    t="$(mktemp "$(dirname "$SITE")/.$(basename "$SITE").restore.XXXXXX")" || return 1
    if cp -p "$backup" "$t" && mv -f "$t" "$SITE"; then :; else rm -f "$t"; rc=1; fi
  fi
  if [[ -n "$map_backup" && -f "$map_backup" ]]; then cp -p "$map_backup" "$MAP_FILE" || rc=1
  elif [[ $map_created -eq 1 ]]; then rm -f "$MAP_FILE"; fi
  return $rc
}
# endet das Skript mit einem Fehler (auch durch „set -e“), nachdem etwas geändert wurde: Sicherung zurück
on_exit() {
  local rc=$?
  if [[ $rc -ne 0 && $committed -eq 0 && ( -n "$backup" || -n "$map_backup" || $map_created -eq 1 ) ]]; then
    err "Abbruch – die Änderungen werden aus der Sicherung zurückgespielt."
    restore_site || err "Zurückspielen fehlgeschlagen – Sicherung: ${backup:-keine}"
    if nginx_test >/dev/null 2>&1; then nginx_reload >/dev/null 2>&1 || true; fi
  fi
  exit $rc
}
trap on_exit EXIT

# Neue Fassung der Site: Ausgabe des Befehls in eine versteckte Hilfsdatei im selben Ordner; nur wenn sie
# ausschließlich Zeilen hinzufügt, geht sie atomar an die Stelle der Site. Sonst bleibt die Site unverändert.
replace_site() {
  local t
  t="$(mktemp "$(dirname "$SITE")/.$(basename "$SITE").new.XXXXXX")" || return 1
  if ! "$@" > "$t" || [[ ! -s "$t" ]]; then rm -f "$t"; return 1; fi
  local d; d="$(diff "$SITE" "$t" || true)"
  if grep -q '^<' <<< "$d"; then err "Die neue Fassung würde Zeilen entfernen oder ändern – verworfen."; rm -f "$t"; return 1; fi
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

# --- Auswertung der Site ------------------------------------------------------------------------
# 64m -> Bytes (0 = unbegrenzt, -1 = nicht lesbar, z. B. eine Variable)
to_bytes() {
  local v="${1,,}"
  [[ "$v" =~ ^([0-9]+)([kmg]?)$ ]] || { echo -1; return; }
  local n="${BASH_REMATCH[1]}" u="${BASH_REMATCH[2]}"
  case "$u" in k) echo $((n * 1024)) ;; m) echo $((n * 1048576)) ;; g) echo $((n * 1073741824)) ;; *) echo "$n" ;; esac
}
# Gemeinsames awk-Programm: nur server-Blöcke, deren „location /“ per proxy_pass auf den PDH-Port zeigt.
#   mode=report: je solchem Block Zeilen  BLOCK | UP <Ziel> | LOC <Wert> | SRV <Wert> | INC | ONELINE | INS | MISSING <Pfad>
#   mode=write : die Datei, mit den fehlenden WebSocket-Blöcken vor „location /“ und – wo INS gemeldet würde –
#                einer Zeile client_max_body_size in „location /“
SITE_AWK='
  function clean(s) { gsub(/"[^"]*"/, "", s); gsub(/\047[^\047]*\047/, "", s); sub(/#.*/, "", s); return s }
  function val(s,  v) { v = s; sub(/^[[:space:]]*client_max_body_size[[:space:]]+/, "", v); sub(/[[:space:]]*;.*/, "", v); return v }
  BEGIN { np = split(paths, want, " "); pre2 = "proxy_pass[[:space:]]+https?://[^;[:space:]]*:" port "(/[^;[:space:]]*)?[[:space:]]*;"; pre ="^[[:space:]]*proxy_pass[[:space:]]+https?://[^;[:space:]]*:" port "(/[^;[:space:]]*)?[[:space:]]*;" }
  {
    code = clean($0)
    if (depth == 0 && code ~ /^[[:space:]]*server[[:space:]]*\{/) { inserver = 1; n = 0; locpos = 0; srvval = ""; locval = ""; locinc = 0; pp = 0; target = ""; oneline = 0; inloc = 0; delete have }
    if (inserver) {
      buf[++n] = $0
      if (depth == 1 && !locpos && code ~ /^[[:space:]]*location[[:space:]]+\/[[:space:]]*\{/) {
        locpos = n; inloc = 1
        if (code !~ /\{[[:space:]]*$/ || code ~ /\}/) {
          oneline = 1
          if (match(code, pre2)) { pp = 1; target = substr(code, RSTART, RLENGTH); sub(/^proxy_pass[[:space:]]+/, "", target); sub(/[[:space:]]*;$/, "", target); sub(/\/$/, "", target) }
        }
      } else if (depth == 1 && code ~ /^[[:space:]]*location[[:space:]]+(\^~[[:space:]]+)?\/[a-z0-9-]+\/?[[:space:]]*\{/) {
        l = code; sub(/^[[:space:]]*location[[:space:]]+(\^~[[:space:]]+)?\//, "", l); sub(/\/?[[:space:]]*\{.*/, "", l); have[l] = 1
      } else if (depth == 1 && code ~ /^[[:space:]]*client_max_body_size[[:space:]]/) srvval = val(code)
      else if (inloc && depth == 2) {
        if (code ~ /^[[:space:]]*client_max_body_size[[:space:]]/) locval = val(code)
        if (code ~ /^[[:space:]]*include[[:space:]]/) locinc = 1
        if (code ~ pre) { pp = 1; target = code; sub(/^[[:space:]]*proxy_pass[[:space:]]+/, "", target); sub(/[[:space:]]*;.*/, "", target); sub(/\/$/, "", target) }
      }
    } else if (mode == "write") print
    o = gsub(/\{/, "{", code); c = gsub(/\}/, "}", code); depth += o - c
    if (inloc && depth == 1 && n > locpos) inloc = 0
    if (inserver && depth == 0) {
      q = (locpos && pp) ? 1 : 0
      st = ""
      if (q && oneline) st = "ONELINE"
      else if (q) {
        if (locval != "") st = "LOC " locval
        else if (locinc) st = "INC"
        else if (srvval != "") st = "SRV " srvval
        else st = "INS"
      }
      if (mode == "report") {
        if (q) {
          print "BLOCK"; print "UP " target
          if (st != "") print st
          if (!oneline) for (i = 1; i <= np; i++) if (!(want[i] in have)) print "MISSING " want[i]
        }
      } else for (i = 1; i <= n; i++) {
        if (i == locpos && q && !oneline) {
          for (k = 1; k <= np; k++) {
            if (want[k] in have) continue
            match(buf[i], /^[[:space:]]*/); ind = substr(buf[i], 1, RLENGTH)
            print ind "# PDH: WebSockets für /" want[k] "/ (scripts/configure-pdh-nginx-websockets.sh)"
            print ind "location ^~ /" want[k] "/ {"
            print ind "    proxy_pass " target ";"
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
site_report() { "$AWK" -v mode=report -v port="$PORT" -v paths="$PATHS" -v body="$BODY" "$SITE_AWK" "$SITE"; }
site_write() { "$AWK" -v mode=write -v port="$PORT" -v paths="$PATHS" -v body="$BODY" "$SITE_AWK" "$SITE"; }

want_bytes="$(to_bytes "$BODY")"
WARN=""
NEED_BODY=0
missing=""
UPSTREAM=""
if ! report="$(site_report)"; then err "Die Site konnte nicht gelesen werden (awk)."; exit 1; fi
blocks="$(grep -c '^BLOCK$' <<< "$report" || true)"
if [[ "$blocks" -ne 1 ]]; then
  if [[ "$blocks" -eq 0 ]]; then
    err "WARNUNG: In $SITE gibt es keinen server-Block, dessen „location /“ per proxy_pass auf Port $PORT zeigt – nichts geändert. Mit --pdh-port den richtigen Port angeben oder von Hand eintragen (Handbuch)."
  else
    err "WARNUNG: In $SITE zeigen $blocks server-Blöcke mit „location /“ auf Port $PORT – nicht eindeutig, nichts geändert. Bitte von Hand eintragen oder eine Site mit nur einem solchen Block angeben."
  fi
  exit 1
fi
while IFS= read -r line; do
  [[ -n "$line" ]] || continue
  kind="${line%% *}"; v="${line#* }"
  case "$kind" in
    UP) UPSTREAM="$v" ;;
    MISSING) missing="$missing $v" ;;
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
[[ -n "$UPSTREAM" ]] || { err "Kein proxy_pass in „location /“ gefunden – nichts geändert."; exit 1; }
for p in $PATHS; do
  case " $missing " in *" $p "*) ;; *) log "/${p}/ hat im PDH-Block schon einen eigenen Block – bleibt unverändert" ;; esac
done

# Abschluss mit Hinweis, wenn eine vorhandene Grenze zu klein oder nicht prüfbar ist
done_note() { [[ -z "$WARN" ]] || err "Mit Warnung beendet: $WARN"; }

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

# map $connection_upgrade, falls es sie noch nicht gibt: eine vorhandene Datei wird nie überschrieben,
# nur gesichert und ergänzt (und bei der Rücknahme wiederhergestellt)
if [[ -n "${missing// }" ]] && ! { grep -RqsE 'map[[:space:]]+\$http_upgrade[[:space:]]+\$connection_upgrade' /etc/nginx 2>/dev/null || grep -qsE 'map[[:space:]]+\$http_upgrade[[:space:]]+\$connection_upgrade' "$MAP_FILE" 2>/dev/null; }; then
  log "map \$connection_upgrade anlegen ($MAP_FILE)"
  map_text="# PDH: WebSocket-Upgrade (scripts/configure-pdh-nginx-websockets.sh)
map \$http_upgrade \$connection_upgrade {
    default upgrade;
    ''      close;
}"
  if [[ -e "$MAP_FILE" ]]; then
    map_backup="$BACKUP_DIR/$(basename "$MAP_FILE").bak-$(date +%Y%m%d-%H%M%S)"
    cp -p "$MAP_FILE" "$map_backup" || { err "Sicherung der Map-Datei nicht möglich – nichts geändert."; exit 1; }
    printf '\n%s\n' "$map_text" >> "$MAP_FILE"
  else
    printf '%s\n' "$map_text" > "$MAP_FILE"
    map_created=1
  fi
fi

if ! replace_site site_write; then err "Die Site konnte nicht angepasst werden – sie wird zurückgespielt."; exit 1; fi
[[ $NEED_BODY -eq 0 ]] || log "client_max_body_size $BODY in „location /“ eingetragen"
[[ -z "${missing// }" ]] || log "WebSocket-Blöcke eingetragen für:$missing (Ziel $UPSTREAM)"

if ! nginx_test; then
  err "nginx -t meldet einen Fehler – Änderung wird zurückgenommen."
  exit 1   # on_exit spielt die Sicherung zurück und lädt nginx nur bei bestandenem Test neu
fi
nginx_reload || { err "nginx konnte nicht neu geladen werden – Änderung wird zurückgenommen."; exit 1; }
committed=1
if [[ -n "$WARN" ]]; then log "Fertig, aber mit Warnung (siehe oben) – große Fotos gehen erst nach Anpassen der Grenze."; done_note
else log "Fertig – Seiten im Browser neu laden (Strg+F5)."; fi
