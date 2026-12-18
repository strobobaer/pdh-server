#!/usr/bin/env bash
# „Update-Agent antwortet mit 401 Unauthorized“ beheben (systemd-Installation):
# PDH und Update-Agent auf dasselbe Token bringen.
#
#   sudo bash scripts/repair-update-agent-token.sh
#
# Maßgeblich ist das Token aus der .env des PDH (<PDH-Verzeichnis>/.env, siehe
# install-update-agent.sh); es wird mit den Rechten des Besitzers der .env geschrieben, nie als
# root hineingeschrieben. Der Agent liest sein Token aus /etc/pdh/update-agent.env (root:root,
# 0600) - dort wird derselbe Wert eingetragen. Das Token gehört nur dorthin: aus
# /etc/pdh/pdh.env wird es entfernt, denn diese Datei wird im Verbund mit
# Ausfallschutz auf den passiven Server gespiegelt und das Token ist je Server
# verschieden. Jede weitere Datei, aus der der Dienst pdh Umgebungsvariablen
# liest, bekommt denselben Wert wie die .env.
# Ein in der Datenbank gespeicherter Wert wird ab Version 0.55.0 ignoriert und
# beim Start entfernt (Migration 131). Das Token wird nicht ausgegeben.
set -Eeuo pipefail

repo_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
agent_env="$repo_dir/.env"
agent_own_env=/etc/pdh/update-agent.env # eigene Datei des Agenten (root:root 0600, nicht gespiegelt)
pdh_env=/etc/pdh/pdh.env # wird im Verbund gespiegelt

log() { printf '\033[1;34m==>\033[0m %s\n' "$*"; }
warn() { printf '\033[1;33mWarnung:\033[0m %s\n' "$*" >&2; }
die() { printf '\033[1;31mFehler:\033[0m %s\n' "$*" >&2; exit 1; }

[[ $EUID -eq 0 ]] || die "Bitte mit sudo ausführen: sudo bash scripts/repair-update-agent-token.sh"
[[ -f "$agent_env" ]] || die "$agent_env fehlt – zuerst sudo ./install-update-agent.sh ausführen."
[[ ! -L "$agent_env" ]] || die "$agent_env ist ein symbolischer Link – Abbruch."

# Schreiben in die .env nur mit den Rechten ihres Besitzers (er kann sie sonst per Link auf eine Systemdatei umbiegen).
repo_uid="$(stat -c '%u' "$repo_dir")"
repo_gid="$(stat -c '%g' "$repo_dir")"
as_checkout_owner() {
  if (( repo_uid != 0 )); then
    setpriv --reuid "$repo_uid" --regid "$repo_gid" --clear-groups -- "$@"
  else
    "$@"
  fi
}
if (( repo_uid != 0 )) && ! command -v setpriv >/dev/null 2>&1; then
  die "setpriv wird benötigt (Paket util-linux)."
fi

get_token() { grep -E '^PDH_UPDATE_AGENT_TOKEN=' "$1" 2>/dev/null | tail -n1 | cut -d= -f2- | sed -e 's/^"//' -e 's/"$//' || true; }
fp() { if [[ -n "$1" ]]; then printf '%s' "$1" | sha256sum | cut -c1-8; else printf '(leer)'; fi; }

# ensure_token: Token aus der .env lesen, fehlt es, dort ein neues eintragen (nur dort).
ensure_token() {
  token="$(get_token "$agent_env")"
  if [[ ${#token} -lt 32 ]]; then
    log "Kein gültiges Token in $agent_env – neues erzeugen"
    token="$(openssl rand -hex 32)"
    as_checkout_owner sed -i '/^PDH_UPDATE_AGENT_TOKEN=/d' "$agent_env"
    as_checkout_owner sh -c 'printf "PDH_UPDATE_AGENT_TOKEN=%s\n" "$2" >> "$1"' _ "$agent_env" "$token"
  fi
}

# sync_own_env: dasselbe Token in die eigene Datei des Agenten (nur wenn sie schon da ist; anlegen tut
# install-update-agent.sh). Kein Link, nur root-eigene Datei; Rechte 0600 bleiben.
sync_own_env() {
  [[ -f "$agent_own_env" ]] || return 0
  [[ ! -L "$agent_own_env" && ! -L "$(dirname "$agent_own_env")" ]] || die "$agent_own_env bzw. /etc/pdh ist ein symbolischer Link – Abbruch."
  local tmp
  tmp="$(mktemp "$(dirname "$agent_own_env")/.update-agent.env.XXXXXX")"
  { grep -v '^PDH_UPDATE_AGENT_TOKEN=' "$agent_own_env" || true; printf 'PDH_UPDATE_AGENT_TOKEN=%s\n' "$token"; } > "$tmp"
  chown root:root "$tmp"
  chmod 0600 "$tmp"
  mv -f "$tmp" "$agent_own_env"
  log "$agent_own_env: Token angeglichen"
}

# fix_env_files: weitere Dateien des Dienstes pdh (Feld files) auf das Token der .env
# bringen. Aus der gespiegelten pdh.env wird es entfernt, sofern der Dienst die .env liest
# (sonst bekommt der passive Server das Token des aktiven, sein Agent antwortet mit 401).
fix_env_files() {
  local f cur
  reads_agent_env=0
  for f in "${files[@]}"; do
    [[ "$(readlink -f "$f")" == "$(readlink -f "$agent_env")" ]] && reads_agent_env=1
  done
  fixed=0
  for f in $(printf '%s\n' "${files[@]}" | sort -u); do
    [[ -f "$f" && "$(readlink -f "$f")" != "$(readlink -f "$agent_env")" ]] || continue
    cur="$(get_token "$f")"
    [[ -z "$cur" ]] && continue
    if [[ $reads_agent_env -eq 1 && "$(readlink -f "$f")" == "$(readlink -f "$pdh_env")" ]]; then
      log "$f: Token entfernt (gehört nur in $agent_env)"
      cp -a "$f" "$f.bak.agenttoken.$(date +%Y%m%d%H%M%S)"
      sed -i '/^PDH_UPDATE_AGENT_TOKEN=/d' "$f"
      fixed=1
    elif [[ "$cur" != "$token" ]]; then
      log "$f: abweichendes Token ($(fp "$cur")) → angeglichen"
      cp -a "$f" "$f.bak.agenttoken.$(date +%Y%m%d%H%M%S)"
      sed -i '/^PDH_UPDATE_AGENT_TOKEN=/d' "$f"
      printf 'PDH_UPDATE_AGENT_TOKEN=%s\n' "$token" >> "$f"
      fixed=1
    else
      log "$f: passt"
    fi
  done
}

ensure_token
log "Token des Agenten: Fingerabdruck $(fp "$token") ($agent_env)"
sync_own_env

# Adresse des Agenten: vor 0.55.2 konnte die Übernahme in die Datenbank die
# Zeile auskommentieren – dann ist das PDH „ohne Update-Agent“.
if ! grep -qE '^PDH_UPDATE_AGENT_URL=.+' "$agent_env"; then
  log "PDH_UPDATE_AGENT_URL fehlt in $agent_env → http://127.0.0.1:8091 eingetragen"
  as_checkout_owner sed -i '/^PDH_UPDATE_AGENT_URL=/d' "$agent_env"
  as_checkout_owner sh -c 'printf "PDH_UPDATE_AGENT_URL=http://127.0.0.1:8091\n" >> "$1"' _ "$agent_env"
fi

# laufender Agent: welches Token hat er geladen?
agent_pid="$(systemctl show -p MainPID --value pdh-update-agent 2>/dev/null || echo 0)"
if [[ "$agent_pid" != "0" && -r "/proc/$agent_pid/environ" ]]; then
  running="$(tr '\0' '\n' < "/proc/$agent_pid/environ" | sed -n 's/^PDH_UPDATE_AGENT_TOKEN=//p' | tail -n1)"
  log "Laufender Agent: Fingerabdruck $(fp "$running")"
fi

# Dateien, aus denen der Dienst pdh liest
mapfile -t files < <(systemctl show -p EnvironmentFiles --value pdh 2>/dev/null | tr ' ' '\n' | sed -n 's/^-\{0,1\}\(\/[^ (]*\).*/\1/p' | sort -u)
[[ -f "$pdh_env" ]] && files+=("$pdh_env")
# Liest der Dienst pdh die .env nicht, bleibt das Token in pdh.env (nur angeglichen).
fix_env_files

log "Agent und PDH neu starten"
systemctl restart pdh-update-agent
systemctl restart pdh
sleep 3
if curl -fsS -H "Authorization: Bearer $token" http://127.0.0.1:8091/v1/status >/dev/null 2>&1; then
  log "Agent nimmt das Token an."
else
  warn "Agent antwortet nicht wie erwartet – journalctl -u pdh-update-agent -n 30"
fi
cat <<EOF

Fertig$( [[ $fixed -eq 1 ]] && printf ' – Dateien angeglichen' ).
Kommt im PDH weiter „401 Unauthorized“, steht noch ein abweichendes Token in der
Datenbank (vor Version 0.55.0). Dann einmal aktualisieren:
  sudo PDH_UPDATE_MODE=systemd bash install_update.sh
Das Update braucht den Agenten nicht; beim Start entfernt Migration 131 den Datenbank-Wert.
EOF
