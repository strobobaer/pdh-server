#!/usr/bin/env bash
# PDH – Wiederaufbau aus dem Ausfallschutz (Server-Einstellungen → Ausfallschutz).
#
# Baut auf einem frischen Server (Ubuntu oder Debian 13) bzw. einer frischen VM das System aus dem
# Sicherungsordner auf dem Netzlaufwerk wieder auf: Postgres (inkl. Nextcloud-
# Datenbank), PDH mit Dateien und Konfiguration, Nextcloud, n8n.
#
#   sudo bash pdh-restore.sh --from /mnt/sicherung/PDH-Ausfallschutz/<server>
#   sudo bash pdh-restore.sh --from … --time "2026-10-24 14:30:00"   # Stand von damals
#
# Optionen:
#   --from DIR    Sicherungsordner (enthält base/, wal/, files/)
#   --time ZEIT   Zeitpunkt "JJJJ-MM-TT HH:MM:SS" (Ortszeit); ohne: neuester Stand
#   --base NAME   bestimmte Grundsicherung (Ordnername unter base/)
#   --yes         ohne Rückfrage (die Datenbank dieses Servers wird ersetzt)
#
# Die Freigabe vorher einbinden, z. B.:
#   sudo mount -t cifs //nas/sicherung /mnt/sicherung -o username=…
# Das Skript liegt nach jeder Grundsicherung auch im Sicherungsordner.

if [ -z "${BASH_VERSION:-}" ]; then exec bash "$0" "$@"; fi
set -Eeuo pipefail
export DEBIAN_FRONTEND=noninteractive

FROM="" TIME="" BASE="" YES=0
REPO_URL="https://github.com/strobobaer/pdh-server.git"

ok()   { printf '\033[1;32m✔ %s\033[0m\n' "$*"; }
info() { printf '\033[1;34m==> %s\033[0m\n' "$*"; }
warn() { printf '\033[1;33m! %s\033[0m\n' "$*"; }
fail() { printf '\033[1;31m✘ %s\033[0m\n' "$*" >&2; exit 1; }
usage() { sed -n '2,20p' "$0" | sed 's/^# \{0,1\}//'; }

# Startsperre des Update-Agenten: Solange sie liegt, startet das PDH nicht. Dieses Skript ersetzt Datenbank und Programm,
# deshalb räumt es Sperre und Auftrag ab – erst am Ende. Bricht es vorher ab, bleibt die Sperre, ein neuer Lauf räumt sie ab.
START_LOCK=/var/lib/pdh-dr/pdh-startsperre.json
UPDATE_JOB=/var/lib/pdh-dr/update-job.json
START_DUE=/var/lib/pdh-dr/pdh-start-offen.json
AGENT_STOPPED=0 DB_TOUCHED=0
stop_agent() {
  local was
  was="$(systemctl show -p ActiveState --value pdh-update-agent 2>/dev/null || true)"
  systemctl stop pdh-update-agent >/dev/null 2>&1 || true
  case "$(systemctl show -p ActiveState --value pdh-update-agent 2>/dev/null || true)" in
    inactive | failed) ;;
    *) fail "Der Update-Agent ließ sich nicht stoppen. $UNCHANGED Nächster Schritt: sudo systemctl status pdh-update-agent" ;;
  esac
  if [[ "$was" == active || "$was" == activating ]]; then AGENT_STOPPED=1; fi
}
agent_exit() { # bei Abbruch: ohne Eingriff in die Datenbank läuft der Agent weiter, sonst bleibt er aus
  (( $1 != 0 )) || return 0
  if (( DB_TOUCHED )); then
    warn "Nicht fertig: Die Startsperre bleibt liegen, das PDH startet nicht. Auch der Update-Agent bleibt so lange aus. Nächster Schritt: Ursache beheben und dieses Skript noch einmal starten."
  elif (( AGENT_STOPPED )); then
    systemctl start pdh-update-agent >/dev/null 2>&1 || warn "Update-Agent nicht wieder gestartet: sudo systemctl start pdh-update-agent"
  fi
}
trap 'agent_exit $?' EXIT
# Ein früherer Lauf ist mitten im Ersetzen abgebrochen: Dann ist nichts „unverändert“, auch wenn dieser Lauf früh scheitert.
UNCHANGED="Datenbank und Programm sind unverändert."
if grep -qs '"wartung": true' "$START_LOCK"; then
  DB_TOUCHED=1 UNCHANGED="Eine frühere Wiederherstellung ist noch nicht fertig."
fi
# Vor dem ersten Schritt, der die Datenbank ersetzt: eine Wartungssperre, immer. Sie nennt keine Paare, deshalb gibt der Agent sie
# nie frei und setzt nie etwas ein – auch nach einem Stromausfall. Eine Grundsicherung hat dieselbe Kennung wie die alte Datenbank:
# Mit einer gewöhnlichen Sperre oder dem alten Auftrag spielte er die Sicherung von vor dem Update darüber.
START_UNIT_DIR=/etc/systemd/system/pdh.service.d
LOCK_BEFORE=""
maintenance_begin() {
  local d f="$START_UNIT_DIR/50-pdh-startsperre.conf"
  d="$(dirname "$START_LOCK")"
  { [[ -d "$d" ]] || mkdir -p -m 0700 "$d"; } && mkdir -p "$START_UNIT_DIR" \
    && printf '[Unit]\n# Nicht starten, solange das Zurücksetzen Programm und Datenbank tauscht (Update-Agent)\nAssertPathExists=!%s\n' "$START_LOCK" >"$f.neu" \
    && chmod 0644 "$f.neu" && sync "$f.neu" && mv -f "$f.neu" "$f" && sync "$START_UNIT_DIR" && systemctl daemon-reload \
    || fail "Startsperre für das PDH nicht eingerichtet ($f). $UNCHANGED"
  rm -f "$START_LOCK.vorher" "$UPDATE_JOB.vorher"
  if grep -qs '"wartung": true' "$START_LOCK"; then LOCK_BEFORE=wartung
  elif [[ -e "$START_LOCK" ]]; then LOCK_BEFORE=ja; cp -p "$START_LOCK" "$START_LOCK.vorher" || fail "Vorhandene Startsperre nicht gesichert. $UNCHANGED"
  else LOCK_BEFORE=nein; fi
  (umask 077; printf '{\n  "wartung": true,\n  "hinweis": "%s"\n}\n' \
    "Wiederherstellung nicht fertig, das PDH startet deshalb nicht. Nächster Schritt: das Skript pdh-restore.sh erneut starten. Es räumt diese Sperre am Ende selbst ab." \
    >"$START_LOCK.neu") && sync "$START_LOCK.neu" && mv -f "$START_LOCK.neu" "$START_LOCK" && sync "$d" \
    || fail "Startsperre nicht geschrieben ($START_LOCK). $UNCHANGED"
  DB_TOUCHED=1
  if [[ -e "$UPDATE_JOB" ]]; then mv -f "$UPDATE_JOB" "$UPDATE_JOB.vorher" || { maintenance_undo; fail "Offener Update-Auftrag nicht beiseitegelegt ($UPDATE_JOB). $UNCHANGED"; }; fi
  rm -f "$START_DUE"
  sync
}
maintenance_undo() { # Datenbank nachweislich unberührt: alles wie vorher
  if [[ -e "$UPDATE_JOB.vorher" ]]; then mv -f "$UPDATE_JOB.vorher" "$UPDATE_JOB"; fi
  case "$LOCK_BEFORE" in
    ja) mv -f "$START_LOCK.vorher" "$START_LOCK" ;;
    nein) rm -f "$START_LOCK" ;;
  esac
  sync
  if [[ "$LOCK_BEFORE" != wartung ]]; then DB_TOUCHED=0; fi
}
setup_agent() { # PDH-Ordner (gehört pdh): PDH und Agent bauen und starten
  local script="$1/install-update-agent.sh"
  if grep -q PDH_STARTSPERRE_UEBERNEHMEN "$script"; then
    PDH_STARTSPERRE_UEBERNEHMEN=1 bash "$script"
    return
  fi
  # Älterer Stand, der die Sperre nicht kennt: Ohne Programm kann bis zum Ende seines Baus nichts Falsches starten.
  runuser -u pdh -- rm -f "$1/bin/pdh"
  [[ ! -e "$1/bin/pdh" ]] || fail "$1/bin/pdh ließ sich nicht entfernen – PDH nicht eingerichtet."
  sync
  rm -f "$UPDATE_JOB" "$START_DUE"
  sync # erst dauerhaft ohne Auftrag, dann ohne Sperre
  rm -f "$START_LOCK"
  sync
  bash "$script"
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --from) FROM="${2:-}"; shift 2 ;;
    --time) TIME="${2:-}"; shift 2 ;;
    --base) BASE="${2:-}"; shift 2 ;;
    --yes) YES=1; shift ;;
    -h|--help) usage; exit 0 ;;
    *) usage; fail "Unbekannte Option: $1" ;;
  esac
done

[[ ${EUID} -eq 0 ]] || fail "Bitte mit sudo ausführen: sudo bash $0 --from …"
# shellcheck disable=SC1091
. /etc/os-release
[[ "${ID:-}" == ubuntu || "${ID:-}" == debian ]] || fail "Dieses Skript ist für Ubuntu oder Debian (gefunden: ${PRETTY_NAME:-?})."
# Docker samt compose heißt je nach System anders
DOCKER_PKGS=(docker.io docker-compose-v2)
if [[ "${ID}" == debian ]]; then DOCKER_PKGS=(docker.io docker-cli docker-compose); fi
[[ -n "$FROM" ]] || { usage; fail "--from fehlt"; }
FROM="${FROM%/}"
[[ -d "$FROM/base" && -d "$FROM/wal" ]] || fail "$FROM enthält keine Sicherung (base/ und wal/ fehlen)."
[[ "$FROM" != *"'"* ]] || fail "Der Pfad darf kein ' enthalten."
command -v python3 >/dev/null || { apt-get update -qq; apt-get install -y -qq python3; }

# ── 1. Grundsicherung wählen ─────────────────────────────────────────────
pick=$(python3 - "$FROM/base" "$TIME" "$BASE" <<'PY'
import datetime, glob, json, os, re, struct, sys
d, t, want = sys.argv[1], sys.argv[2], sys.argv[3]
root = os.path.dirname(d.rstrip("/\\"))
def ts(s):
    # Bruchteile bleiben (auf Mikrosekunden, wie Postgres); ältere Python-Versionen brauchen genau 6 Stellen
    s = re.sub(r"\.(\d+)", lambda m: "." + (m.group(1) + "000000")[:6], s).replace("Z", "+00:00")
    return datetime.datetime.fromisoformat(s)
def ready(b):  # ab hier ist die Grundsicherung in sich stimmig
    return ts(b.get("finished") or b["created"])
bases = []
lim = None
for n in sorted(os.listdir(d)):
    p = os.path.join(d, n, "info.json")
    if n.startswith(".") or not os.path.isfile(p):
        continue
    with open(p, encoding="utf-8") as f:
        i = json.load(f)
    i["name"] = n
    bases.append(i)
if not bases:
    print("ERR Keine Grundsicherung gefunden"); sys.exit()
if t:
    try:
        lim = ts(t).astimezone()
    except ValueError:
        print("ERR Zeitpunkt bitte als JJJJ-MM-TT HH:MM:SS angeben"); sys.exit()
if want:
    sel = [b for b in bases if b["name"] == want]
    if not sel:
        print("ERR Grundsicherung " + want + " nicht gefunden"); sys.exit()
    b = sel[0]
elif t:
    cand = [b for b in bases if ready(b) <= lim]
    if not cand:
        oldest = min(bases, key=ready)
        print("ERR Keine Grundsicherung vor " + t + " – älteste ist " + oldest["name"]); sys.exit()
    b = max(cand, key=ready)
else:
    b = max(bases, key=ready)

# Wie weit reicht das Archiv? Von der Grundsicherung an jede WAL-Datei der Reihe nach
# suchen. Fehlt eine, obwohl spätere da sind, endet jede Wiederherstellung davor –
# Postgres meldete dabei Erfolg.
per = (1 << 32) // (b.get("wal_seg_bytes") or 16 << 20)
def pos(n):
    return int(n[:8], 16), int(n[8:16], 16) * per + int(n[16:24], 16)
have = {}
wal = os.path.join(root, "wal")
for n in os.listdir(wal) if os.path.isdir(wal) else []:
    if re.fullmatch(r"[0-9A-F]{24}\.gz", n):
        tl, s = pos(n)
        have.setdefault(s, {})[tl] = n
tl, s = pos(b["start_wal"])
later = [x for x, v in have.items() if x >= s and max(v) >= tl]
chain, last = {}, None
while s in have and max(have[s]) >= tl:
    # gleiche Zeitlinie bevorzugt, sonst die nächste (Rollentausch)
    tl = tl if tl in have[s] else min(x for x in have[s] if x > tl)
    chain[s], last = tl, have[s][tl]
    s += 1
hole = broken = bool(later) and s <= max(later)

# Dazu die vermerkten Lücken (luecken-<Server>.json). Nicht lesbar heißt: Lücke angenommen.
for gf in glob.glob(os.path.join(glob.escape(root), "luecken-*.json")):
    try:
        with open(gf, encoding="utf-8") as f:
            j = json.load(f)
        gaps = j["luecken"]
        # letzte übertragene Datei: liegt sie hinter dem Ende der Kette, fehlt das Ende des Archivs
        lw = j.get("letzte_wal") or ""
        if re.fullmatch(r"[0-9A-F]{24}", lw) and pos(lw)[0] >= tl and pos(lw)[1] >= s and not hole:
            broken = True
            if not t:
                print("! Das Ende des Archivs fehlt: Übertragen war es bis " + lw + ", vorhanden ist es nur bis " +
                      (last[:24] if last else "zur Grundsicherung") + ". Der wiederhergestellte Stand ist älter als der letzte gesicherte.", file=sys.stderr)
        for g in gaps:
            closed = [x for x in bases if x["name"] == g.get("closed_base")]
            after = closed and ts(b["created"]) >= ts(closed[0]["created"])
            if g.get("resumed_wal"):
                after = after or (pos(g["resumed_wal"])[0] == pos(b["start_wal"])[0] and pos(b["start_wal"]) >= pos(g["resumed_wal"]))
            broken = broken or not after
    except (OSError, ValueError, KeyError, AttributeError, TypeError):
        print("! " + os.path.basename(gf) + " ist nicht lesbar – es wird eine Lücke in der Aufzeichnung angenommen.", file=sys.stderr)
        broken = True

# Grenze: nur was sicher ist – das Ende der Grundsicherung, der Beginn einer späteren innerhalb
# der Kette, die Zeit des Inhalts der letzten Datei (gzip-Kopf). Nie die Zeit der Kopie.
def content(n):
    with open(os.path.join(wal, n), "rb") as f:
        h = f.read(8)
    m = struct.unpack("<I", h[4:8])[0] if len(h) == 8 and h[:2] == b"\x1f\x8b" else 0
    return [datetime.datetime.fromtimestamp(m, datetime.timezone.utc)] if m else []
sure = [ready(b)] + (content(last) if last else [])
for x in bases:
    xt, xs = pos(x["start_wal"])
    if chain.get(xs) == xt:
        sure.append(ts(x["created"]))
end = max(sure)
def loc(x):
    return x.astimezone().strftime("%Y-%m-%d %H:%M:%S")
if broken and not (t and lim <= end):
    nxt = [ready(x) for x in bases if ready(x) > (lim or end)]
    span = loc(end) + " bis " + (loc(min(nxt)) if nxt else "zur nächsten Grundsicherung (noch keine)")
    if t:
        print("ERR In dieser Zeit fehlt die Aufzeichnung (" + span + "). Letzter Stand davor: --base " + b["name"] + " ohne --time."); sys.exit()
    print("! Lücke in der Aufzeichnung " + span + ": Wiederhergestellt wird der Stand vor der Lücke, höchstens der Stand der Grundsicherung.", file=sys.stderr)
print("OK", b["name"], b.get("pg_version_num") or 0, b.get("commit") or "-", b.get("repo_dir") or "/opt/pdh-server")
PY
)
read -r status NAME PGNUM COMMIT REPO <<<"$pick"
[[ "$status" == OK ]] || fail "${pick#ERR }"
PGVER=$((PGNUM / 10000))
(( PGVER >= 10 )) || fail "Postgres-Version der Sicherung unbekannt (info.json)."
ok "Grundsicherung $NAME (Postgres $PGVER)${TIME:+, Zielzeitpunkt $TIME}"

# Herkunft der Dateien: files/sources.json (vom Agenten bei jedem Abgleich geschrieben)
SOURCES="$FROM/files/sources.json"
src_path() { # Label → ursprünglicher Pfad
  [[ -f "$SOURCES" ]] || return 0
  python3 - "$SOURCES" "$1" <<'PY'
import json, sys
d = json.load(open(sys.argv[1]))
for s in d.get("sources") or []:
    if s.get("label") == sys.argv[2]:
        print(s.get("path", "")); break
PY
}
if [[ -f "$SOURCES" ]]; then
  r=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1])).get("repo_dir") or "")' "$SOURCES")
  [[ -n "$r" ]] && REPO="$r"
fi

if (( ! YES )); then
  warn "Die Postgres-Datenbank dieses Servers (Version $PGVER) wird durch die Sicherung ersetzt."
  read -r -p "Fortfahren? (ja/nein) " answer
  [[ "$answer" == ja ]] || fail "Abgebrochen."
fi

stop_agent

# ── 2. Postgres in der Version der Sicherung ─────────────────────────────
info "Installiere Postgres $PGVER …"
apt-get update -qq
if ! apt-cache show "postgresql-$PGVER" >/dev/null 2>&1; then
  info "Postgres $PGVER fehlt in den Paketquellen – richte das Paketarchiv apt.postgresql.org ein"
  apt-get install -y -qq curl ca-certificates lsb-release
  install -d /usr/share/postgresql-common/pgdg
  curl -fsSL https://www.postgresql.org/media/keys/ACCC4CF8.asc -o /usr/share/postgresql-common/pgdg/apt.postgresql.org.asc
  echo "deb [signed-by=/usr/share/postgresql-common/pgdg/apt.postgresql.org.asc] https://apt.postgresql.org/pub/repos/apt $(lsb_release -cs)-pgdg main" \
    >/etc/apt/sources.list.d/pgdg.list
  apt-get update -qq
fi
apt-get install -y -qq "postgresql-$PGVER" rsync git make golang-go openssl cifs-utils nfs-common sudo
pg_lsclusters -h | awk '{print $1, $2}' | grep -qx "$PGVER main" || pg_createcluster "$PGVER" main
DATA="/var/lib/postgresql/$PGVER/main"

# ── 3. Datenbank zurückspielen (Grundsicherung + WAL bis zum Zeitpunkt) ──
info "Spiele die Datenbank zurück …"
maintenance_begin
# Das PDH liefe sonst mit dem alten Programm an der zurückgespielten Datenbank weiter; starten kann es jetzt nicht mehr.
systemctl stop pdh >/dev/null 2>&1 || true
if systemctl is-active --quiet pdh; then
  maintenance_undo
  fail "Das PDH ließ sich nicht stoppen. $UNCHANGED Nächster Schritt: sudo systemctl status pdh"
fi
systemctl stop "postgresql@$PGVER-main" || true
find "$DATA" -mindepth 1 -delete
tar -xzf "$FROM/base/$NAME/base.tar.gz" -C "$DATA"
# WAL lokal bereitstellen – postgres darf die Freigabe oft nicht lesen
WAL="/var/lib/postgresql/pdh-restore-wal"
rm -rf "$WAL"; mkdir -p "$WAL"
rsync -rt "$FROM/wal/" "$WAL/"
chown -R postgres:postgres "$DATA" "$WAL"; chmod 700 "$DATA"
# Marke von pdh-ha „Wiederanbindung abgebrochen, Daten unsicher“: gilt dem alten Ordner.
# Der wiederhergestellte Stand ist gut – bliebe sie liegen, würde pdh-ha ihn ablehnen.
rm -f "$DATA.rewind-laeuft"
touch "$DATA/recovery.signal"
{
  echo "# pdh-restore (wird nach der Wiederherstellung entfernt)"
  echo "restore_command = 'gunzip -c $WAL/%f.gz > %p'"
  echo "recovery_target_action = 'promote'"
  if [[ -n "$TIME" ]]; then echo "recovery_target_time = '$TIME'"; fi
} >>"$DATA/postgresql.auto.conf"
chown postgres:postgres "$DATA/recovery.signal" "$DATA/postgresql.auto.conf"
# Nur dieser Cluster zählt: Läuft hier noch ein anderer, darf seine Antwort nie als Erfolg gelten
PORT=$(pg_lsclusters -h "$PGVER" main | awk '{print $3}')
target_state() { runuser -u postgres -- psql -p "$PORT" -XAtF' ' -c "SELECT pg_is_in_recovery(), current_setting('data_directory')" 2>/dev/null || true; }
# ein Fehler hier (Postgres beendet sich gleich wieder) wird unten erklärt
systemctl start "postgresql@$PGVER-main" || true
done_=0
for i in $(seq 1 1800); do
  read -r r dir <<<"$(target_state)"
  if [[ "$r" == f && "$(readlink -f "$dir")" == "$(readlink -f "$DATA")" ]]; then done_=1; break; fi
  # Endet die Aufzeichnung vor dem Zeitpunkt, beendet sich Postgres – nicht 30 Minuten warten
  if (( i > 10 )) && pg_lsclusters -h "$PGVER" main | grep -qw down; then
    fail "Postgres hat die Wiederherstellung beendet.${TIME:+ Vermutlich reicht die Aufzeichnung nicht bis $TIME – letzter Stand dieser Grundsicherung: --base $NAME ohne --time.} Protokoll: journalctl -u postgresql@$PGVER-main und /var/log/postgresql/"
  fi
  (( i % 30 == 0 )) && info "… Datenbank wird noch wiederhergestellt ($((i / 60)) min)"
  sleep 1
done
(( done_ )) || fail "Wiederherstellung nicht abgeschlossen – journalctl -u postgresql@$PGVER-main prüfen."
sed -i -E '/^# pdh-restore/d; /^restore_command = /d; /^recovery_target_(action|time) = /d' "$DATA/postgresql.auto.conf"
runuser -u postgres -- psql -p "$PORT" -XAtqc 'SELECT pg_reload_conf()' >/dev/null
# Zeit der letzten zurückgespielten Änderung; leer, wenn seit der Grundsicherung nichts gebucht wurde
STAND=$(runuser -u postgres -- psql -p "$PORT" -XAtqc "SELECT to_char(pg_last_xact_replay_timestamp(), 'YYYY-MM-DD HH24:MI:SS')" 2>/dev/null || true)
rm -rf "$WAL"
ok "Datenbank wiederhergestellt – letzte Änderung darin: ${STAND:-keine seit der Grundsicherung $NAME}"

# ── 4. PDH ───────────────────────────────────────────────────────────────
info "Richte PDH in $REPO ein …"
id pdh >/dev/null 2>&1 || useradd --system --home-dir "$REPO" --shell /usr/sbin/nologin pdh
if [[ ! -d "$REPO/.git" ]]; then
  git clone -q "$REPO_URL" "$REPO"
fi
gitr() { git -c safe.directory="$REPO" -C "$REPO" "$@"; } # Repo gehört später pdh
gitr fetch -q origin
if [[ "$COMMIT" != "-" ]]; then
  gitr checkout -q -B main "$COMMIT"
  gitr branch -q -u origin/main main || true
fi
restore_dir() { # Label Zielordner [rsync-Filter …]
  [[ -d "$FROM/files/$1" ]] || return 0
  # Kennung der Datei-Spiegelung nie zurück (R63): auf einem neuen Datenträger muss sie fehlen
  mkdir -p "$2"; rsync -rtl --exclude=.pdh-mirror-id "${@:3}" "$FROM/files/$1/" "$2/"
}
restore_dir uploads "$REPO/uploads"
restore_dir chat_files "$REPO/chat_files"
if [[ -f "$FROM/files/env" ]]; then install -m 600 "$FROM/files/env" "$REPO/.env"; fi
chown -R pdh:pdh "$REPO"
if [[ -d "$FROM/files/etc-pdh" ]]; then
  # Schlüssel von pdh-ha (ältere Sicherungen) nie zurückspielen
  restore_dir etc-pdh /etc/pdh --exclude=/ha/
  find /etc/pdh -path /etc/pdh/ha -prune -o -exec chown root:pdh {} + -exec chmod u=rwX,g=rX,o= {} +
fi
if [[ -d "$FROM/files/ssl-pdh" ]]; then
  # Zertifikate des PDH (Let's Encrypt): Besitzer root, Gruppe des nginx-Benutzers (Rechte kommen
  # nicht aus der Sicherung), Schlüssel 0640, Ordner 0750 – wie sie der Update-Agent anlegt
  restore_dir ssl-pdh /etc/ssl/pdh
  ssl_group=root
  for g in nginx www-data; do
    if getent group "$g" >/dev/null 2>&1; then ssl_group="$g"; break; fi
  done
  chown -R "root:$ssl_group" /etc/ssl/pdh
  find /etc/ssl/pdh -type d -exec chmod 0750 {} +
  find /etc/ssl/pdh -type f -name 'privkey.pem' -exec chmod 0640 {} +
  find /etc/ssl/pdh -type f ! -name 'privkey.pem' -exec chmod 0644 {} +
fi
if compgen -G "$FROM/files/systemd/pdh*.service" >/dev/null; then
  for f in "$FROM"/files/systemd/pdh*.service; do
    case "$(basename "$f")" in pdh-ha.service | pdh-tresor.service) continue ;; esac
    cp "$f" /etc/systemd/system/
  done
fi
if [[ -f "$FROM/files/systemd/gitea.service" ]]; then cp "$FROM/files/systemd/gitea.service" /etc/systemd/system/; fi
GITEA_RESTORED=0
if [[ -d "$FROM/files/gitea" ]]; then
  # Gitea: Repositories und Einstellungen zurück; die Datenbank "gitea" kam mit der Grundsicherung.
  # Das Programm (/usr/local/bin/gitea) liegt nicht in der Sicherung.
  id git >/dev/null 2>&1 || useradd --system --home-dir /var/lib/gitea --shell /bin/bash --comment "Git Version Control" git
  restore_dir gitea /var/lib/gitea --exclude=/log/
  mkdir -p /var/lib/gitea/log
  chown -R git:git /var/lib/gitea
  chmod 0750 /var/lib/gitea
  GITEA_RESTORED=1
fi
VAULT_RESTORED=0
if [[ -d "$FROM/files/tresor" ]]; then
  # Kennwort-Tresor: Anhänge zurück; seine Datenbank kam mit der Grundsicherung. Den Schlüssel der Anmeldungen legt er beim
  # ersten Start neu an (er liegt nicht auf dem Laufwerk), deshalb melden sich alle einmal neu an. Er startet erst nach
  # „Tresor wieder einrichten“ – das lädt das geprüfte Programm und schreibt die Einstellungen aus dem PDH neu.
  id pdh_tresor >/dev/null 2>&1 || useradd --system --user-group --no-create-home --home-dir /var/lib/pdh-tresor --shell /usr/sbin/nologin pdh_tresor
  restore_dir tresor /var/lib/pdh-tresor "--exclude=/rsa_key*"
  chown -R pdh_tresor:pdh_tresor /var/lib/pdh-tresor
  chmod -R u=rwX,go= /var/lib/pdh-tresor
  install -d -o root -g root -m 0700 /var/lib/pdh-tresor-meta
  (umask 077; echo "PDH-verwaltet: pdh-tresor" >/var/lib/pdh-tresor-meta/managed)
  VAULT_RESTORED=1
fi
if [[ -f "$FROM/files/wireguard-bin" ]]; then install -m 755 "$FROM/files/wireguard-bin" /usr/local/bin/pdh-wireguard; fi
if [[ ! -f /etc/systemd/system/pdh.service ]]; then
  cat >/etc/systemd/system/pdh.service <<UNIT
[Unit]
Description=PDH Server
After=network.target postgresql.service

[Service]
Type=simple
WorkingDirectory=$REPO
ExecStart=$REPO/bin/pdh
Restart=always
RestartSec=5
EnvironmentFile=$REPO/.env
User=pdh
Group=pdh

[Install]
WantedBy=multi-user.target
UNIT
fi
systemctl daemon-reload
systemctl enable pdh >/dev/null 2>&1
# baut PDH und Update-Agent, startet beide (pdh wird dabei neu gestartet)
setup_agent "$REPO"
DB_TOUCHED=0 AGENT_STOPPED=0
rm -f "$START_LOCK.vorher" "$UPDATE_JOB.vorher"
ok "PDH läuft (systemctl status pdh)"

# ── 5. Nextcloud ─────────────────────────────────────────────────────────
if [[ -d "$FROM/files/nextcloud-app" ]]; then
  info "Stelle Nextcloud wieder her …"
  NCDIR=$(src_path nextcloud-app); NCDIR="${NCDIR:-/var/www/nextcloud}"
  NCDATA=$(src_path nextcloud-data); NCDATA="${NCDATA:-$NCDIR/data}"
  apt-get install -y -qq nginx
  restore_dir nextcloud-app "$NCDIR"
  restore_dir nextcloud-data "$NCDATA"
  # Zertifikate vor nginx – die Seiten verweisen darauf (nginx -t)
  restore_dir ssl-pdh-nextcloud /etc/ssl/pdh-nextcloud
  restore_dir letsencrypt /etc/letsencrypt
  for d in /etc/ssl/pdh-nextcloud /etc/letsencrypt; do [[ -d "$d" ]] && chmod -R go-rwx "$d"; done
  restore_dir nginx /etc/nginx
  bash "$REPO/scripts/install-nextcloud-nginx-postgres.sh" --restore --install-dir "$NCDIR" --data-dir "$NCDATA"
  ok "Nextcloud läuft"
fi

# ── 6. n8n ───────────────────────────────────────────────────────────────
if [[ -f "$SOURCES" ]] && python3 -c 'import json,sys; sys.exit(0 if json.load(open(sys.argv[1])).get("n8n") else 1)' "$SOURCES"; then
  info "Stelle n8n wieder her …"
  apt-get install -y -qq "${DOCKER_PKGS[@]}"
  systemctl enable --now docker >/dev/null 2>&1
  COMPOSE=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["n8n"].get("compose_dir") or "")' "$SOURCES")
  [[ -n "$COMPOSE" ]] && restore_dir n8n-compose "$COMPOSE"
  while read -r vol; do
    [[ -n "$vol" ]] || continue
    docker volume create "$vol" >/dev/null
    mp=$(docker volume inspect -f '{{.Mountpoint}}' "$vol")
    restore_dir "n8n-vol-$vol" "$mp"
    chown -R 1000:1000 "$mp" # n8n läuft im Container als Benutzer node (1000)
  done < <(python3 -c 'import json,sys; [print(v["name"]) for v in json.load(open(sys.argv[1]))["n8n"].get("volumes") or []]' "$SOURCES")
  if [[ -n "$COMPOSE" && -d "$COMPOSE" ]]; then
    (cd "$COMPOSE" && docker compose up -d)
    ok "n8n läuft"
  else
    warn "n8n: Compose-Ordner fehlt – Container von Hand starten."
  fi
fi

systemctl daemon-reload
if (( GITEA_RESTORED )); then
  if [[ -x /usr/local/bin/gitea ]]; then
    systemctl enable --now gitea >/dev/null 2>&1 || warn "Gitea: Dienst ließ sich nicht starten – systemctl status gitea prüfen."
    ok "Gitea zurückgespielt"
  else
    warn "Gitea: Daten sind zurück, aber /usr/local/bin/gitea fehlt. Dieselbe Version wie auf dem alten Server von Hand installieren, dann: systemctl enable --now gitea"
  fi
fi

echo
ok "Wiederaufbau fertig. Noch zu tun:"
echo "  • VPN: Server-Einstellungen → VPN → Installationsskript erneut ausführen"
echo "  • Cloudflare-Tunnel prüfen (Server-Einstellungen → Cloudflare)"
echo "  • Admin-Werkzeuge: sudo bash $REPO/scripts/configure-pdh-admin-tools.sh"
echo "  • Ausfallschutz auf diesem Server wieder einschalten (Server-Einstellungen → Ausfallschutz)"
if (( VAULT_RESTORED )); then
  echo "  • Kennwort-Tresor: Server-Einstellungen → Kennwort-Tresor → „Tresor wieder einrichten“, dann einschalten. Alle Daten sind da; alle Personen melden sich am Tresor einmal neu an."
fi
echo "  • Ausfallschutz mit zwei Servern danach neu einrichten (pdh-ha wird nicht mitgesichert)"
