#!/usr/bin/env bash
# pgAdmin (Container pdh-admin-pgadmin, angelegt von scripts/pdh-install.sh) wieder zugaenglich machen:
#
#   1. Anmeldekonto (Standard: PGADMIN_EMAIL aus /opt/pdh-admin/.env) auf ein neues Kennwort setzen,
#      aktiv schalten und als Administrator sicherstellen (fehlt es, wird es angelegt).
#   2. Alle gesperrten pgAdmin-Benutzer entsperren und die Fehlversuchszaehler auf 0 setzen.
#   3. Die Datenbankverbindung zum PDH-Server neu eintragen (Name "PDH", ohne gespeichertes Kennwort).
#
# Aufruf (auf dem PDH-Server, als root):
#   sudo ./scripts/reset-pdh-pgadmin.sh                     # fragt das neue Kennwort ab
#   sudo ./scripts/reset-pdh-pgadmin.sh --generate          # erzeugt ein Kennwort und zeigt es einmal an
#   sudo ./scripts/reset-pdh-pgadmin.sh --email a@b.de --db-user pdh --db-name pdh
#   sudo ./scripts/reset-pdh-pgadmin.sh --dry-run           # zeigt nur, was passieren wuerde
#
# Sicherheit:
#   * Vor jeder Aenderung wird die pgAdmin-Datenbank gesichert (/var/lib/pgadmin/pgadmin4.db.vor-reset-<Zeit>).
#   * Das Kennwort der PDH-Datenbank wird NICHT gespeichert; pgAdmin fragt beim Verbinden danach.
#   * Das neue pgAdmin-Kennwort steht nie im Protokoll; mit --update-env wird es zusaetzlich in
#     /opt/pdh-admin/.env (nur root lesbar) nachgezogen.
#   * Weitere Verbindungen und Benutzer bleiben unveraendert; nur eine Verbindung mit demselben Namen
#     ("PDH") wird ersetzt.
set -euo pipefail

CONTAINER="${PDH_PGADMIN_CONTAINER:-pdh-admin-pgadmin}"
ADMIN_DIR="${PDH_ADMIN_DIR:-/opt/pdh-admin}"
PDH_ENV="/etc/pdh/pdh.env"
EMAIL=""
DB_HOST="127.0.0.1"
DB_PORT=""
DB_NAME="pdh"
DB_USER="pdh"
CONN_NAME="PDH"
GENERATE=0
DRY=0
UPDATE_ENV=0
PGA_PASS=""

log()  { printf '%s\n' "$*"; }
warn() { printf 'Hinweis: %s\n' "$*" >&2; }
die()  { printf 'Fehler: %s\n' "$*" >&2; exit 1; }

usage() {
  sed -n '2,24p' "$0" | sed 's/^# \{0,1\}//'
  cat <<'TXT'

Optionen:
  --email ADRESSE       Anmeldename in pgAdmin (Standard: PGADMIN_EMAIL aus .env)
  --generate            Kennwort erzeugen und einmal anzeigen
  --update-env          neues Kennwort auch in <ADMIN_DIR>/.env eintragen
  --db-host HOST        Standard 127.0.0.1 (pgAdmin laeuft im Host-Netz)
  --db-port PORT        Standard: PDH_DATABASE_PORT aus /etc/pdh/pdh.env, sonst 5432
  --db-name NAME        Standard pdh
  --db-user NAME        Standard pdh
  --name NAME           Anzeigename der Verbindung, Standard PDH
  --container NAME      Standard pdh-admin-pgadmin
  --dry-run             nichts aendern
TXT
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --email) EMAIL="${2:-}"; shift 2 ;;
    --generate) GENERATE=1; shift ;;
    --update-env) UPDATE_ENV=1; shift ;;
    --db-host) DB_HOST="${2:-}"; shift 2 ;;
    --db-port) DB_PORT="${2:-}"; shift 2 ;;
    --db-name) DB_NAME="${2:-}"; shift 2 ;;
    --db-user) DB_USER="${2:-}"; shift 2 ;;
    --name) CONN_NAME="${2:-}"; shift 2 ;;
    --container) CONTAINER="${2:-}"; shift 2 ;;
    --dry-run) DRY=1; shift ;;
    -h|--help) usage; exit 0 ;;
    *) die "unbekannte Option: $1 (siehe --help)" ;;
  esac
done

[[ $EUID -eq 0 ]] || die "bitte als root starten (sudo $0 ...)"
command -v docker >/dev/null 2>&1 || die "docker nicht gefunden"
[[ "$(docker inspect -f '{{.State.Running}}' "$CONTAINER" 2>/dev/null || true)" == "true" ]] \
  || die "Container $CONTAINER laeuft nicht (docker ps -a | grep pgadmin; ggf. docker start $CONTAINER)"

# nur einzelne Schluessel lesen, nie die ganze Datei ausgeben
env_val() { # Schluessel Datei
  [[ -r "$2" ]] || return 0
  grep -m1 -E "^$1=" "$2" 2>/dev/null | cut -d= -f2- | sed -e "s/^['\"]//" -e "s/['\"]\$//" || true
}
[[ -n "$EMAIL" ]] || EMAIL="$(env_val PGADMIN_EMAIL "$ADMIN_DIR/.env")"
[[ -n "$EMAIL" ]] || die "Anmeldename unbekannt: --email ADRESSE angeben"
if [[ -z "$DB_PORT" ]]; then
  DB_PORT="$(env_val PDH_DATABASE_PORT "$PDH_ENV")"; DB_PORT="${DB_PORT:-5432}"
fi
[[ "$DB_PORT" =~ ^[0-9]+$ ]] || die "Port ist keine Zahl: $DB_PORT"
[[ "$EMAIL" == *@* ]] || die "Anmeldename muss eine E-Mail-Adresse sein: $EMAIL"

# ── Kennwort ───────────────────────────────────────────────
if [[ $DRY -eq 0 ]]; then
  if [[ $GENERATE -eq 0 ]]; then
    [[ -t 0 ]] || die "keine Tastatureingabe moeglich: --generate verwenden"
    read -r -s -p "Neues pgAdmin-Kennwort fuer $EMAIL (mind. 8 Zeichen, nur Enter = erzeugen lassen): " PGA_PASS; echo
    if [[ -z "$PGA_PASS" ]]; then
      GENERATE=1
    else
      read -r -s -p "Kennwort wiederholen: " p2; echo
      [[ "$PGA_PASS" == "$p2" ]] || die "Kennwoerter stimmen nicht ueberein"
    fi
  fi
  if [[ $GENERATE -eq 1 ]]; then
    command -v openssl >/dev/null 2>&1 || die "openssl fehlt (fuer erzeugte Kennwoerter)"
    PGA_PASS="$(openssl rand -base64 18 | tr -d '/+=' | cut -c1-20)A1"
  fi
  [[ ${#PGA_PASS} -ge 8 ]] || die "Kennwort zu kurz (mind. 8 Zeichen)"
fi

PY=/venv/bin/python3
docker exec "$CONTAINER" test -x "$PY" || PY=python3
SETUP=/pgadmin4/setup.py
docker exec "$CONTAINER" test -f "$SETUP" || die "$SETUP im Container nicht gefunden (andere pgAdmin-Version?)"
DB=/var/lib/pgadmin/pgadmin4.db
docker exec "$CONTAINER" test -f "$DB" || die "$DB im Container nicht gefunden"

log "pgAdmin-Container : $CONTAINER"
log "Konto             : $EMAIL"
log "Verbindung        : $CONN_NAME -> $DB_HOST:$DB_PORT / $DB_NAME als $DB_USER (Kennwort wird nicht gespeichert)"
if [[ $DRY -eq 1 ]]; then
  log "Probelauf: es wurde nichts geaendert."
  docker exec -i "$CONTAINER" "$PY" - "$DB" <<'PYEOF'
import sqlite3, sys
c = sqlite3.connect("file:%s?mode=ro" % sys.argv[1], uri=True)
cols = [r[1] for r in c.execute("PRAGMA table_info(user)")]
sel = "id, email, active" + (", locked, login_attempts" if "locked" in cols else "")
for r in c.execute("SELECT %s FROM user" % sel):
    print("  Benutzer:", r)
for r in c.execute("SELECT id, user_id, name, host, port FROM server"):
    print("  Verbindung:", r)
PYEOF
  exit 0
fi

# ── 0. Sicherung ───────────────────────────────────────────
STAMP="$(date +%Y%m%d-%H%M%S)"
docker exec -i "$CONTAINER" "$PY" - "$DB" "$DB.vor-reset-$STAMP" <<'PYEOF'
import sqlite3, sys
src = sqlite3.connect(sys.argv[1]); dst = sqlite3.connect(sys.argv[2])
with dst: src.backup(dst)
dst.close(); src.close()
PYEOF
log "Sicherung         : $DB.vor-reset-$STAMP (im Container, Volume pgadmin-data)"

# ── 1. Konto: Kennwort, aktiv, Administrator ───────────────
exists="$(docker exec -i "$CONTAINER" "$PY" - "$DB" "$EMAIL" <<'PYEOF'
import sqlite3, sys
c = sqlite3.connect(sys.argv[1])
r = c.execute("SELECT count(*) FROM user WHERE lower(email)=lower(?)", (sys.argv[2],)).fetchone()
print(r[0])
PYEOF
)"
if [[ "$exists" -ge 1 ]]; then
  docker exec "$CONTAINER" "$PY" "$SETUP" update-user "$EMAIL" --password "$PGA_PASS" --active >/dev/null \
    || die "Kennwort konnte nicht gesetzt werden (setup.py update-user)"
  log "Konto             : Kennwort gesetzt, aktiv"
else
  docker exec "$CONTAINER" "$PY" "$SETUP" add-user "$EMAIL" "$PGA_PASS" --admin >/dev/null \
    || die "Konto konnte nicht angelegt werden (setup.py add-user)"
  log "Konto             : neu angelegt (Administrator)"
fi

# ── 2. Sperren zuruecksetzen, Administratorrolle sicherstellen ─
docker exec -i "$CONTAINER" "$PY" - "$DB" "$EMAIL" <<'PYEOF'
import sqlite3, sys
c = sqlite3.connect(sys.argv[1])
cols = [r[1] for r in c.execute("PRAGMA table_info(user)")]
n_locked = 0
if "locked" in cols:
    n_locked = c.execute("SELECT count(*) FROM user WHERE locked").fetchone()[0]
    c.execute("UPDATE user SET locked=0")
if "login_attempts" in cols:
    c.execute("UPDATE user SET login_attempts=0")
# Administratorrolle (Rolle 1 = Administrator) fuer das Konto sicherstellen
uid = c.execute("SELECT id FROM user WHERE lower(email)=lower(?)", (sys.argv[2],)).fetchone()
if uid and "roles_users" in [r[0] for r in c.execute("SELECT name FROM sqlite_master WHERE type='table'")]:
    has = c.execute("SELECT count(*) FROM roles_users WHERE user_id=? AND role_id=1", (uid[0],)).fetchone()[0]
    if not has:
        c.execute("INSERT INTO roles_users (user_id, role_id) VALUES (?, 1)", (uid[0],))
c.commit()
print("Sperren           : %d gesperrte Benutzer entsperrt, Fehlversuche auf 0" % n_locked)
PYEOF

# ── 3. Verbindung zum PDH-Server ───────────────────────────
TMPJ="$(mktemp)"; trap 'rm -f "$TMPJ"' EXIT
docker exec -i "$CONTAINER" "$PY" - "$DB" "$EMAIL" "$CONN_NAME" <<'PYEOF'
import sqlite3, sys
c = sqlite3.connect(sys.argv[1])
u = c.execute("SELECT id FROM user WHERE lower(email)=lower(?)", (sys.argv[2],)).fetchone()
ids = [r[0] for r in c.execute("SELECT id FROM server WHERE user_id=? AND name=?", (u[0], sys.argv[3]))]
tabs = [r[0] for r in c.execute("SELECT name FROM sqlite_master WHERE type='table'")]
for i in ids:
    if "sharedserver" in tabs:
        c.execute("DELETE FROM sharedserver WHERE osid=?", (i,))
    c.execute("DELETE FROM server WHERE id=?", (i,))
c.commit()
print("Verbindung        : %d alte Eintraege %r entfernt" % (len(ids), sys.argv[3]))
PYEOF
cat >"$TMPJ" <<JSON
{"Servers": {"1": {
  "Name": "${CONN_NAME}",
  "Group": "Servers",
  "Host": "${DB_HOST}",
  "Port": ${DB_PORT},
  "MaintenanceDB": "${DB_NAME}",
  "Username": "${DB_USER}",
  "SSLMode": "prefer",
  "Comment": "Vom Skript reset-pdh-pgadmin.sh eingetragen; Kennwort wird beim Verbinden abgefragt."
}}}
JSON
# mktemp legt die Datei mit Modus 600 an und docker cp behaelt Besitzer root: der pgAdmin-Benutzer im
# Container konnte sie nicht lesen. Deshalb lesbar machen; die Ausgabe von load-servers bei Fehlern zeigen.
chmod 0644 "$TMPJ"
docker cp "$TMPJ" "$CONTAINER:/tmp/pdh-server.json" >/dev/null
docker exec -u 0 "$CONTAINER" chmod 0644 /tmp/pdh-server.json || true
if ! LOADOUT="$(docker exec "$CONTAINER" "$PY" "$SETUP" load-servers /tmp/pdh-server.json --user "$EMAIL" 2>&1)"; then
  docker exec -u 0 "$CONTAINER" rm -f /tmp/pdh-server.json || true
  printf '%s\n' "$LOADOUT" | tail -n 15 >&2
  die "Verbindung konnte nicht geladen werden (setup.py load-servers)"
fi
# docker cp legt die Datei als root an; /tmp hat das Sticky-Bit, der pgAdmin-Benutzer darf sie nicht
# loeschen. Aufraeumen als root und nie als Fehler werten (sonst bricht das Skript vor der Anzeige ab).
docker exec -u 0 "$CONTAINER" rm -f /tmp/pdh-server.json || true
log "Verbindung        : $CONN_NAME eingetragen"

# ── 4. .env nachziehen (optional) ──────────────────────────
if [[ $UPDATE_ENV -eq 1 ]]; then
  ENVF="$ADMIN_DIR/.env"
  if [[ -w "$ENVF" ]] && grep -q '^PGADMIN_PASSWORD=' "$ENVF"; then
    NEWPW="$PGA_PASS" awk '/^PGADMIN_PASSWORD=/{print "PGADMIN_PASSWORD=" ENVIRON["NEWPW"]; next} {print}' "$ENVF" >"$ENVF.neu"
    chmod 600 "$ENVF.neu"; mv "$ENVF.neu" "$ENVF"
    log ".env             : PGADMIN_PASSWORD nachgezogen"
  else
    warn "$ENVF nicht beschreibbar oder ohne PGADMIN_PASSWORD - nicht geaendert"
  fi
fi

log ""
log "Fertig. Anmeldung: https://<PDH-Adresse>/pgadmin/ mit $EMAIL"
if [[ $GENERATE -eq 1 ]]; then
  log "Neues Kennwort (nur jetzt sichtbar, bitte notieren): $PGA_PASS"
fi
log "Beim ersten Verbinden mit \"$CONN_NAME\" das Kennwort des Datenbankbenutzers $DB_USER eingeben."
