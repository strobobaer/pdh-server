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
#   - Steht irgendwo im server-Block (auf jeder Tiefe, auch in einer anderen location) ein „include“ oder auf
#     server-Ebene eine client_max_body_size, schreibt das Skript gar nichts (auch keine WebSocket-Blöcke), nennt den Wert und endet mit Fehlercode 1.
#   - Steht in „location /“ schon eine client_max_body_size, bleibt sie
#     unverändert; ist sie kleiner als gewünscht, meldet das Skript eine Warnung (Exit 0, aber deutlich).
#   - Ist die Site ein Symlink (sites-enabled → sites-available), wird die Zieldatei geändert, der Link bleibt;
#     die Sicherung und die Rücknahme betreffen ebenfalls die Zieldatei.
#   - Die Map wird nur in nginx.conf, conf.d/*.conf, sites-enabled/* und der Map-Datei gesucht (nie in Sicherungen).
#   - Steht dort keine, trägt es genau eine Zeile in „location /“ ein. Die Grenze in der location gilt vor jeder
#     Grenze aus „http {“ oder einer eingebundenen Datei – ohne „nginx -T“ auszuwerten, das den Gültigkeits-
#     bereich der Werte nicht verlässlich unterscheiden lässt. Eine größere Grenze auf http-Ebene wird für „/“
#     damit auf den gewünschten Wert gesetzt (das PDH nimmt ohnehin höchstens 64 MB je Anfrage).
#   - Bindet „location /“ eine Datei ein (include), schreibt das Skript gar nichts (auch keine WebSocket-Blöcke
#     und keine Map), warnt und endet mit Fehlercode 1. Steht der Block in einer Zeile, schreibt es nichts und warnt.
#   - Ruling: Eine größere Grenze auf http-Ebene wird für „/“ auf den gewünschten Wert (64m) gesetzt; das ist
#     hingenommen, weil das PDH ohnehin höchstens 60 MiB je Anfrage annimmt.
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
NGINX_DIR="${PDH_NGINX_DIR:-/etc/nginx}"
MAP_FILE="${PDH_NGINX_MAP_FILE:-$NGINX_DIR/conf.d/pdh-websocket-map.conf}"
BACKUP_DIR="${PDH_NGINX_BACKUP_DIR:-$NGINX_DIR/pdh-backups}"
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
  for c in "$NGINX_DIR/sites-enabled/pdh" "$NGINX_DIR/sites-available/pdh" "$NGINX_DIR/sites-enabled/pdh.conf" "$NGINX_DIR/sites-available/pdh.conf"; do
    [[ -f "$c" ]] && { SITE="$(readlink -f "$c")"; break; }
  done
fi
if [[ -z "$SITE" ]]; then
  SITE="$(grep -RslE "(127\.0\.0\.1|localhost):${PORT}" "$NGINX_DIR/sites-enabled" "$NGINX_DIR/conf.d" 2>/dev/null | head -n 1 || true)"
  [[ -n "$SITE" ]] && SITE="$(readlink -f "$SITE")"
fi
[[ -n "$SITE" && -f "$SITE" ]] || { err "nginx-Site des PDH nicht gefunden. Mit --pdh-site /etc/nginx/sites-available/… angeben."; exit 1; }
# Ist die Site ein Symlink (sites-enabled → sites-available), wird die Zieldatei geändert; der Link bleibt bestehen
SITE="$(readlink -f "$SITE")"
[[ -f "$SITE" ]] || { err "nginx-Site des PDH nicht lesbar: $SITE"; exit 1; }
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
  # include als Direktive an beliebiger Stelle der Zeile (Zeilenanfang, nach „;“, „{“ oder „}“), nicht in Namen oder Werten;
  # fremde, in einer Zeile geschlossene Blöcke ({ … }) und alles ab einer offenen „{“ zählen nicht zu dieser Ebene
  function hasinc(s) { return s ~ /(^|[;{}])[[:space:]]*include[[:space:]]/ }
  # Zerlegt den Text in Anweisungen (Trenner ; { }) und merkt, wenn irgendeine – gleich auf welcher Tiefe und auch mit dem
  # Pfad erst in der nächsten Zeile – mit dem Wort include beginnt (Kommentare und Text in Anführungszeichen sind vorher weg)
  function scan(s,  c, w) {
    while (length(s)) {
      c = substr(s, 1, 1)
      if (c ~ /[;{}]/) { st = 1; s = substr(s, 2); continue }
      if (c ~ /[[:space:]]/) { s = substr(s, 2); continue }
      match(s, /^[^;{}[:space:]]+/); w = substr(s, 1, RLENGTH); s = substr(s, RLENGTH + 1)
      if (st && w == "include") anyinc = 1
      st = 0
    }
  }
  BEGIN { np = split(paths, want, " "); pre2 = "proxy_pass[[:space:]]+https?://[^;[:space:]]*:" port "(/[^;[:space:]]*)?[[:space:]]*;"; pre ="^[[:space:]]*proxy_pass[[:space:]]+https?://[^;[:space:]]*:" port "(/[^;[:space:]]*)?[[:space:]]*;" }
  {
    code = clean($0)
    if (depth == 0 && code ~ /^[[:space:]]*server[[:space:]]*\{/) { inserver = 1; n = 0; locpos = 0; srvval = ""; srvinc = 0; locval = ""; locinc = 0; pp = 0; target = ""; oneline = 0; inloc = 0; delete have; anyinc = 0; st = 1 }
    if (inserver) {
      buf[++n] = $0
      qi = $0; gsub(/"include"|\047include\047/, "include", qi) # Direktivenname in Anführungszeichen ist für nginx gültig
      scan(clean(qi))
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
        if (hasinc(code)) locinc = 1
        if (code ~ pre) { pp = 1; target = code; sub(/^[[:space:]]*proxy_pass[[:space:]]+/, "", target); sub(/[[:space:]]*;.*/, "", target); sub(/\/$/, "", target) }
      }
    } else if (mode == "write") print
    o = gsub(/\{/, "{", code); c = gsub(/\}/, "}", code); depth += o - c
    if (inloc && depth == 1 && n > locpos) inloc = 0
    if (inserver && depth == 0) {
      if (anyinc && !locinc) srvinc = 1 # ein include irgendwo im Block (nicht schon als include in „location /“ gemeldet)
      q =(locpos && pp) ? 1 : 0
      # ein include oder eine client_max_body_size auf server-Ebene: der Block bleibt ganz unverändert
      mod = (q && !srvinc && srvval == "") ? 1 : 0
      st = ""
      if (q && oneline) st = "ONELINE"
      else if (q) {
        if (locinc) st = "INC"
        else if (locval != "") st = "LOC " locval
        else st = "INS"
      }
      if (mode == "report") {
        if (q) {
          print "BLOCK"; print "UP " target
          if (srvinc) print "SRVINC"
          if (srvval != "") print "SRVBODY " srvval
          if (mod) {
            if (st != "") print st
            if (!oneline) for (i = 1; i <= np; i++) if (!(want[i] in have)) print "MISSING " want[i]
          }
        }
      } else for (i = 1; i <= n; i++) {
        if (i == locpos && mod && !oneline) {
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
STOP=0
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
    INC) STOP=1; err "WARNUNG: „location /“ in $SITE bindet eine Datei ein (include) – sie kann eine eigene client_max_body_size oder Weiterleitungen enthalten. Nichts geändert (auch keine WebSocket-Blöcke und keine Map). Bitte von Hand client_max_body_size $BODY und die WebSocket-Blöcke eintragen (Handbuch)." ;;
    ONELINE) WARN="„location /“ steht in $SITE in einer Zeile – das Skript schreibt dort nichts. Bitte von Hand client_max_body_size $BODY eintragen."; err "WARNUNG: $WARN" ;;
    SRVINC) STOP=1; err "WARNUNG: Im PDH-Server-Block von $SITE steht ein „include“ (auf server-Ebene oder in einer anderen location) – es kann eigene location- oder Grenzen-Einträge enthalten. Nichts geändert. Bitte von Hand client_max_body_size $BODY und die WebSocket-Blöcke eintragen (Handbuch)." ;;
    SRVBODY) STOP=1; err "WARNUNG: Im PDH-Server-Block von $SITE steht auf server-Ebene client_max_body_size $v – das Skript ändert das nicht und trägt auch sonst nichts ein. Bitte von Hand auf mindestens $BODY setzen bzw. die WebSocket-Blöcke eintragen (Handbuch)." ;;
    LOC)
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
[[ $STOP -eq 0 ]] || exit 1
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
# Gesucht wird nur dort, wo nginx wirklich lädt (nginx.conf, conf.d/*.conf, sites-enabled/*) und in der Map-Datei –
# nie in Sicherungen oder anderen Ordnern
map_present() {
  local f
  for f in "$NGINX_DIR/nginx.conf" "$NGINX_DIR"/conf.d/*.conf "$NGINX_DIR"/sites-enabled/* "$MAP_FILE"; do
    [[ -f "$f" ]] || continue
    if sed 's/#.*//' "$f" 2>/dev/null | grep -qE 'map[[:space:]]+\$http_upgrade[[:space:]]+\$connection_upgrade'; then return 0; fi
  done
  return 1
}
if [[ -n "${missing// }" ]] && ! map_present; then
  log "map \$connection_upgrade anlegen ($MAP_FILE)"
  map_text="# PDH: WebSocket-Upgrade (scripts/configure-pdh-nginx-websockets.sh)
map \$http_upgrade \$connection_upgrade {
    default upgrade;
    ''      close;
}"
  mkdir -p "$(dirname "$MAP_FILE")" "$BACKUP_DIR"
  map_tmp="$(mktemp "$(dirname "$MAP_FILE")/.$(basename "$MAP_FILE").new.XXXXXX")" || { err "Hilfsdatei für die Map nicht möglich – nichts geändert."; exit 1; }
  if [[ -e "$MAP_FILE" ]]; then
    map_backup="$BACKUP_DIR/$(basename "$MAP_FILE").bak-$(date +%Y%m%d-%H%M%S)"
    if ! cp -p "$MAP_FILE" "$map_backup" || ! cp -p "$MAP_FILE" "$map_tmp"; then rm -f "$map_tmp"; err "Sicherung der Map-Datei nicht möglich – nichts geändert."; exit 1; fi
    printf '\n%s\n' "$map_text" >> "$map_tmp"
  else
    printf '%s\n' "$map_text" > "$map_tmp"
    chmod 644 "$map_tmp" 2>/dev/null || true
    map_created=1 # schon vor dem Austausch gesetzt: bricht danach etwas ab, entfernt die Rücknahme die Datei sicher
  fi
  mv -f "$map_tmp" "$MAP_FILE" || { rm -f "$map_tmp"; err "Map-Datei konnte nicht geschrieben werden."; exit 1; }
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
