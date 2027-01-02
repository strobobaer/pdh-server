#!/usr/bin/env bash
# PDH – weiteren Server oder Zeugen dem Ausfallschutz (pdh-ha) hinzufügen.
#
#   sudo bash pdh-ha-join.sh [<Code>]           als zweiter Server beitreten
#   sudo bash pdh-ha-join.sh --witness [<Code>] als Zeuge beitreten
#   sudo bash pdh-ha-join.sh --update <Commit>  pdh-ha auf diesen Stand bringen
#                                               (auch mit --witness: baut nur pdh-ha)
#   … --voll                                    zusätzlich PDH + Datenbank-Spiegel
#                                               (Standby des aktiven Servers)
#
# Den Beitrittscode erzeugt das PDH (Server-Einstellungen → Ausfallschutz) oder
# „pdh-ha join-code [--witness]“ auf dem ersten Server. Das Skript installiert
# git/Go, holt das PDH-Repo auf den Commit aus dem Code nach /opt/pdh-ha-src,
# baut pdh-ha (scripts/install-pdh-ha.sh) und tritt bei. Ohne <Code> kommt er
# aus PDH_HA_JOIN oder wird abgefragt (dann nicht in der Prozessliste sichtbar).
# Mit --voll ersetzt die Kopie des aktiven Servers die Datenbank hier – liegen
# schon Datenbanken vor, werden sie gesichert und der Hostname abgefragt.

if [ -z "${BASH_VERSION:-}" ]; then exec bash "$0" "$@"; fi
set -euo pipefail
export DEBIAN_FRONTEND=noninteractive

REPO_URL="https://github.com/strobobaer/pdh-server.git"
SRC="/opt/pdh-ha-src"
ETC="${PDH_HA_ETC:-/etc/pdh/ha}"

ok()   { printf '\033[1;32m✔ %s\033[0m\n' "$*"; }
info() { printf '\033[1;34m==> %s\033[0m\n' "$*"; }
warn() { printf '\033[1;33m! %s\033[0m\n' "$*"; }
fail() { printf '\033[1;31m✘ %s\033[0m\n' "$*" >&2; exit 1; }
usage() { sed -n '2,17p' "$0" | sed 's/^# \{0,1\}//'; }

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
    warn "Nicht fertig: Die Startsperre bleibt liegen, das PDH startet nicht. Auch der Update-Agent bleibt so lange aus. Nächster Schritt: Ursache beheben und dieses Skript noch einmal starten (nach gelungenem Beitritt: --update <Commit> --voll)."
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
    "Wiederherstellung nicht fertig, das PDH startet deshalb nicht. Nächster Schritt: das Skript pdh-ha-join.sh mit --update <Commit> --voll erneut starten. Es räumt diese Sperre am Ende selbst ab." \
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

WITNESS=0 VOLL=0 UPDATE="" CODE="${PDH_HA_JOIN:-}" GOT_CODE=0
while [[ $# -gt 0 ]]; do
  case "$1" in
    --witness) WITNESS=1; shift ;;
    --voll) VOLL=1; shift ;;
    --update) UPDATE="${2:-}"; [[ -n "$UPDATE" ]] || fail "--update braucht einen Commit"; shift 2 ;;
    -h|--help) usage; exit 0 ;;
    -*) usage; fail "Unbekannte Option: $1" ;;
    *) (( ! GOT_CODE )) || fail "Nur einen Beitrittscode angeben"; CODE="$1"; GOT_CODE=1; shift ;;
  esac
done
(( ! (VOLL && WITNESS) )) || fail "--voll nicht zusammen mit --witness (der Zeuge hat keine Datenbank)"
if [[ -n "$UPDATE" ]]; then
  CODE=""
elif [[ -z "$CODE" ]]; then
  read -r -p "Beitrittscode: " CODE || true
  [[ -n "$CODE" ]] || { usage; fail "Beitrittscode fehlt"; }
fi

# install-pdh-ha.sh erfährt so, dass dies ein Zeuge ist (node.json gibt es noch nicht)
(( ! WITNESS )) || export PDH_HA_WITNESS=1

(( EUID == 0 )) || fail "Bitte als root ausführen: sudo bash $0 …"

# Der Kennwort-Tresor des ersten Servers kommt mit; --voll ersetzt die Datenbanken dieses Servers und damit einen eigenen Tresor.
if [[ -z "$UPDATE" && $WITNESS == 0 && -e "${PDH_TRESOR_UNIT_FILE:-/etc/systemd/system/pdh-tresor.service}" ]]; then
  fail "Auf diesem Server ist der Kennwort-Tresor eingerichtet. Als zweiter Server bekommt er den Tresor des ersten; --voll ersetzt alle Datenbanken hier, auch die des Tresors. Bitte zuerst sichern und den Dienst entfernen (Server-Einstellungen → Kennwort-Tresor). Wer sie noch braucht, kopiert vorher /var/lib/pdh-tresor-sicherung auf einen anderen Rechner. Es wurde nichts verändert."
fi

(( ! VOLL )) || stop_agent

. /etc/os-release
[[ "${ID:-}" == ubuntu ]] || fail "Dieses Skript ist für Ubuntu (gefunden: ${PRETTY_NAME:-?})."
case "$(uname -m)" in x86_64|aarch64) ;; *) warn "Getestet mit amd64/arm64, hier $(uname -m)." ;; esac

info "Pakete installieren"
missing=()
for p in git iputils-ping ufw python3 iproute2 iputils-arping; do
  dpkg -s "$p" >/dev/null 2>&1 || missing+=("$p")
done
command -v go >/dev/null 2>&1 || missing+=(golang-go)
# rsync: Datei-Spiegelung zwischen den Servern; der Zeuge spiegelt nichts.
(( WITNESS )) || { command -v rsync >/dev/null 2>&1 || missing+=(rsync); }
if (( ${#missing[@]} > 0 )); then
  apt-get update -qq
  apt-get install -y -qq "${missing[@]}"
fi
ok "Pakete vorhanden"

# Ordner für Skripte beim Rollenwechsel (pdh-ha führt nur Dateien daraus aus, die root gehören)
install -d -m 0755 -o root -g root /etc/pdh/ha-hooks

# Tunnel (Zugangsweg): cloudflared nur auf vollen Servern; pdh-ha startet/stoppt ihn selbst.
# Wie in internal/web/cloudflare_tunnel.go: offizielles .deb von GitHub (keine Paketquelle nötig).
install_cloudflared() {
  local arch tmp
  if command -v cloudflared >/dev/null 2>&1; then ok "cloudflared vorhanden"; return 0; fi
  case "$(dpkg --print-architecture)" in amd64|arm64) arch="$(dpkg --print-architecture)" ;; *) warn "cloudflared: Architektur $(dpkg --print-architecture) nicht unterstützt – übersprungen"; return 0 ;; esac
  info "Installiere cloudflared"
  apt-get install -y -qq curl ca-certificates
  tmp="$(mktemp -d)"
  if curl -fsSL -o "$tmp/cloudflared.deb" "https://github.com/cloudflare/cloudflared/releases/latest/download/cloudflared-linux-${arch}.deb" \
    && dpkg -i "$tmp/cloudflared.deb" >/dev/null; then
    # pdh-ha steuert den Dienst – nicht von selbst starten
    systemctl disable --now cloudflared >/dev/null 2>&1 || true
    ok "cloudflared installiert"
  else
    # Nicht auf „--update … --voll“ verweisen: das legt die Datenbank-Kopie neu an (full_node).
    warn "cloudflared konnte nicht installiert werden – später von Hand nachholen (ohne „cloudflared service install“, nicht erneut mit --voll):"
    warn "  curl -fsSL -o /tmp/cloudflared.deb https://github.com/cloudflare/cloudflared/releases/latest/download/cloudflared-linux-${arch}.deb && sudo dpkg -i /tmp/cloudflared.deb"
  fi
  rm -rf "$tmp"
}
(( ! VOLL )) || install_cloudflared

# GOTOOLCHAIN=auto (lädt die Go-Version aus go.mod) braucht mindestens Go 1.21
go_minor="$(go env GOVERSION 2>/dev/null | sed -nE 's/^go1\.([0-9]+).*/\1/p')"
if [[ -z "$go_minor" || "$go_minor" -lt 21 ]]; then
  fail "Go ist zu alt (Ubuntu 22.04). Bitte Go 1.21 oder neuer installieren, z. B.: sudo snap install go --classic"
fi

# Commit aus dem Code: base64url ohne Auffüllung → JSON, Feld "c"
code_commit() {
  local b64 pad
  b64="$(printf '%s' "$1" | tr '_-' '/+')"
  pad=$(( (4 - ${#b64} % 4) % 4 ))
  b64="$b64$(printf '%*s' "$pad" '' | tr ' ' '=')"
  printf '%s' "$b64" | base64 -d 2>/dev/null \
    | python3 -c 'import json,sys;print(json.load(sys.stdin)["c"])' 2>/dev/null
}

# Repo nach $SRC auf den Commit bringen
checkout() {
  local commit="$1"
  [[ "$commit" =~ ^[0-9a-f]{7,40}$ ]] || fail "Ungültiger Commit: $commit"
  if [[ -d "$SRC/.git" ]]; then
    git -c safe.directory="$SRC" -C "$SRC" fetch --quiet origin
  else
    rm -rf "$SRC"
    git clone --quiet "$REPO_URL" "$SRC"
  fi
  git -c safe.directory="$SRC" -C "$SRC" -c advice.detachedHead=false checkout --quiet "$commit" \
    || fail "Commit $commit nicht im Repo gefunden (erst auf GitHub hochgeladen?)"
  ok "Quelltext auf Stand $commit ($SRC)"
}

data_id() { # Kennung des Datenordners; leer = nicht feststellbar oder eine Kopie läuft
  [[ -n "$1" && -d "$1" && ! -e "$1.kopie-laeuft" ]] || return 0
  stat -c '%d:%i' "$1" 2>/dev/null || true
}

# Datenbank-Spiegel: PostgreSQL in der Hauptversion des aktiven Servers, PDH
# ohne eigene Datenbank, Erstkopie per replica-init, dann Agent und PDH bauen.
full_node() {
  local commit="$1" major dbs confirm="" data before
  info "Datenbank-Spiegel einrichten"
  systemctl restart pdh-ha
  sleep 3
  major="$(/usr/local/bin/pdh-ha peer-pg-major)" || fail "Aktiver Server nicht erreichbar (siehe oben)."
  [[ "$major" =~ ^[0-9]+$ ]] || fail "Unerwartete PostgreSQL-Version vom aktiven Server: $major"
  if ! dpkg -s "postgresql-$major" >/dev/null 2>&1; then
    info "Installiere PostgreSQL $major (wie auf dem aktiven Server)"
    apt-get update -qq
    if ! apt-cache show "postgresql-$major" >/dev/null 2>&1; then
      info "PostgreSQL $major fehlt in Ubuntu – richte das Paketarchiv apt.postgresql.org ein"
      apt-get install -y -qq curl ca-certificates lsb-release
      install -d /usr/share/postgresql-common/pgdg
      curl -fsSL https://www.postgresql.org/media/keys/ACCC4CF8.asc -o /usr/share/postgresql-common/pgdg/apt.postgresql.org.asc
      echo "deb [signed-by=/usr/share/postgresql-common/pgdg/apt.postgresql.org.asc] https://apt.postgresql.org/pub/repos/apt $(lsb_release -cs)-pgdg main" \
        >/etc/apt/sources.list.d/pgdg.list
      apt-get update -qq
    fi
    apt-get install -y -qq "postgresql-$major"
  fi
  ok "PostgreSQL $major vorhanden"
  bash "$SRC/scripts/install-pdh-program.sh" /opt/pdh-server "$commit"
  dbs="$(runuser -u postgres -- psql -XAtqc "SELECT datname FROM pg_database WHERE datname NOT IN ('postgres','template0','template1')" 2>/dev/null | tr '\n' ' ' || true)"
  if [[ -n "${dbs// /}" ]]; then
    warn "Auf diesem Server liegen schon Datenbanken: $dbs"
    warn "Sie werden gesichert (/var/lib/pdh-ha/vorher) und durch die Kopie des aktiven Servers ersetzt."
    if [[ " $dbs" == *" pdh_tresor "* ]]; then warn "Darunter ist die Datenbank des Kennwort-Tresors (pdh_tresor): Auch sie steht danach nicht mehr zur Verfügung, nur noch in den Sicherungen."; fi
    read -r -p "Zum Bestätigen den Hostnamen dieses Servers ($(hostname)) eintippen: " confirm || true
    [[ "$confirm" == "$(hostname)" ]] || fail "Hostname stimmt nicht – abgebrochen. $UNCHANGED"
  fi
  data="$(pg_lsclusters -h 2>/dev/null | awk -v v="$major" '$1 == v && $2 == "main" {print $6}' || true)"
  before="$(data_id "$data")"
  maintenance_begin
  if ! /usr/local/bin/pdh-ha replica-init --confirm-host "$confirm"; then
    # Scheitert es vor dem Kopieren (oder legt es den alten Ordner zurück), ist es noch derselbe Ordner.
    if [[ -n "$before" && "$(data_id "$data")" == "$before" ]]; then maintenance_undo; fi
    fail "Datenbank-Spiegel nicht eingerichtet (siehe oben)."
  fi
  info "PDH und Update-Agent bauen (dauert ein paar Minuten)"
  setup_agent /opt/pdh-server
  DB_TOUCHED=0 AGENT_STOPPED=0
  rm -f "$START_LOCK.vorher" "$UPDATE_JOB.vorher"
  systemctl restart pdh-ha
  ok "Datenbank-Spiegel läuft – im PDH Rollen tauschen (hin und zurück) testen"
}

if [[ -n "$UPDATE" ]]; then
  info "pdh-ha aktualisieren"
  checkout "$UPDATE"
  bash "$SRC/scripts/install-pdh-ha.sh" "$SRC"
  ok "pdh-ha aktualisiert: $(/usr/local/bin/pdh-ha version)"
  (( VOLL )) && full_node "$UPDATE"
  exit 0
fi

if [[ -x /usr/local/bin/pdh-ha && -f "$ETC/node.json" ]]; then
  fail "Dieser Server ist schon im Ausfallschutz eingerichtet. Zum Neu-Beitreten zuerst beim anderen Server entfernen und hier „pdh-ha reset --yes“ ausführen."
fi

commit="$(code_commit "$CODE" || true)"
[[ -n "$commit" ]] || fail "Beitrittscode nicht lesbar oder ohne Commit – bitte vollständig kopieren (eine Zeile)."

info "Quelltext holen"
checkout "$commit"

info "pdh-ha bauen und installieren"
bash "$SRC/scripts/install-pdh-ha.sh" "$SRC"

info "Beitreten"
args=(join)
(( WITNESS )) && args+=(--witness)
out="$(PDH_HA_JOIN="$CODE" /usr/local/bin/pdh-ha "${args[@]}")" || fail "Beitritt fehlgeschlagen (siehe oben)."
# Dienst lädt die neue Konfiguration
systemctl restart pdh-ha
ok "$out"
(( VOLL )) && full_node "$commit"
exit 0
