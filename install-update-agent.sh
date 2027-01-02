#!/usr/bin/env bash
set -Eeuo pipefail

if (( EUID != 0 )); then
    echo "Run this setup as root: sudo ./install-update-agent.sh" >&2
    exit 1
fi

repo_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
env_file="$repo_dir/.env"
if [[ ! -f "$env_file" || ! -d "$repo_dir/.git" ]]; then
    echo "A configured PDH Git checkout with .env is required." >&2
    exit 1
fi
if [[ -L "$env_file" ]]; then
    echo "$env_file ist ein symbolischer Link - Abbruch." >&2
    exit 1
fi

# Der Update-Agent laeuft als root. Alles, was der PDH-Dienstbenutzer aendern kann (Checkout samt .env), ist fuer root
# nicht vertrauenswuerdig: root schreibt dort nie selbst (nur mit den Rechten des Besitzers), baut dort nicht und
# uebernimmt daraus keine Umgebung der root-Einheit. Die Einstellungen des Agenten stehen in /etc/pdh/update-agent.env
# (root:root, 0600).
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
    echo "setpriv wird benoetigt (Paket util-linux)." >&2
    exit 1
fi

# git als Besitzer des Ordners lesen, nie als root: Die Konfiguration des Repositorys (core.fsmonitor, Hooks, ersetzte Objekte)
# gehoert dem Dienstbenutzer und darf nicht als root laufen.
git_owner() {
    if (( repo_uid != 0 )); then
        local owner_home
        owner_home="$(getent passwd "$repo_uid" 2>/dev/null | cut -d: -f6 || true)"
        [[ -d "$owner_home" ]] || owner_home="$repo_dir"
        setpriv --reuid "$repo_uid" --regid "$repo_gid" --clear-groups -- \
            env HOME="$owner_home" XDG_CONFIG_HOME="$owner_home/.config" GIT_NO_REPLACE_OBJECTS=1 \
            git -c safe.directory="$repo_dir" -C "$repo_dir" -c core.fsmonitor=false -c core.hooksPath=/dev/null -c core.attributesFile=/dev/null "$@"
    else
        GIT_NO_REPLACE_OBJECTS=1 git -c safe.directory="$repo_dir" -C "$repo_dir" -c core.fsmonitor=false -c core.hooksPath=/dev/null -c core.attributesFile=/dev/null "$@"
    fi
}

# Vor jeder Aenderung: Der Besitzer muss den Ordner, bin/ und die .env selbst schreiben koennen (aeltere Skripte haben bin/
# als root angelegt). Sonst "nichts geaendert" und Abbruch - nicht erst nach dem Schreiben der ersten Dateien.
preflight_fail=""
preflight_path=""
if ! as_checkout_owner test -w "$repo_dir"; then
    preflight_fail="$repo_dir"; preflight_path="$repo_dir"
elif [[ -e "$repo_dir/bin" || -L "$repo_dir/bin" ]] && { [[ -L "$repo_dir/bin" ]] || ! as_checkout_owner test -d "$repo_dir/bin" || ! as_checkout_owner test -w "$repo_dir/bin"; }; then
    preflight_fail="$repo_dir/bin"; preflight_path="$repo_dir/bin"
elif ! as_checkout_owner test -w "$env_file"; then
    preflight_fail="$env_file"; preflight_path="$env_file"
fi
if [[ -n "$preflight_fail" ]]; then
    echo "Abbruch, nichts geaendert: $preflight_fail ist fuer den Besitzer des PDH-Ordners nicht beschreibbar (aeltere Skripte haben es als root angelegt). Einmalig: sudo chown -R $repo_uid:$repo_gid \"$preflight_path\" - danach dieses Skript wiederholen." >&2
    exit 1
fi

# Nicht neben einem Update: Dieses Skript ersetzt bin/pdh und startet das PDH neu. Dieselbe Sperre und dieselbe Frage nach
# einem laufenden Auftrag wie install_update.sh. Laeuft der Agent nicht, bleibt der Aufruf als Rettung moeglich.
if command -v flock >/dev/null 2>&1; then
    (umask 077; : >> /run/pdh-install-update.lock)
    chmod 0600 /run/pdh-install-update.lock
    exec 9>/run/pdh-install-update.lock
    if ! flock -n 9; then
        echo "Abbruch, nichts geaendert: Ein anderes Update laeuft gerade." >&2
        exit 1
    fi
fi
job_phase="$(grep -o '"Phase": *"[^"]*"' /var/lib/pdh-dr/update-job.json 2>/dev/null | head -n 1 | cut -d'"' -f4 || true)"
case "$job_phase" in
    ""|fertig|abgebrochen) ;;
    *)
        case "$(systemctl show -p ActiveState --value pdh-update-agent 2>/dev/null || true)" in
            active|activating|reloading)
                echo "Abbruch, nichts geaendert: Das PDH fuehrt gerade selbst ein Update aus (Schritt $job_phase). Bitte abwarten oder es im PDH abbrechen." >&2
                exit 1
                ;;
        esac
        ;;
esac

# Startsperre (cmd/update-agent/start_lock.go): Programm und Datenbank passen gerade nicht nachweislich zusammen. Dieses Skript
# ersetzt nur das Programm - das darf es dann nicht. Ausnahme: pdh-restore.sh und pdh-ha-join.sh --voll haben auch die
# Datenbank ersetzt und den Agenten gestoppt; fuer sie raeumt es die Sperre am Ende ab.
start_lock=/var/lib/pdh-dr/pdh-startsperre.json
update_job=/var/lib/pdh-dr/update-job.json
if [[ "${PDH_STARTSPERRE_UEBERNEHMEN:-}" != 1 && ( -e "$start_lock" || -L "$start_lock" ) ]]; then
    if grep -qs '"wartung": true' "$start_lock"; then
        echo "Abbruch, nichts geaendert: Eine Wiederherstellung dieses Servers ist nicht fertig (Startsperre $start_lock). Zuerst das Skript pdh-restore.sh oder pdh-ha-join.sh (mit --voll) noch einmal starten." >&2
        exit 1
    fi
    echo "Abbruch, nichts geaendert: Das PDH ist angehalten (Startsperre $start_lock), ein Zuruecksetzen ist noch nicht fertig. Zuerst 'sudo systemctl restart pdh-update-agent', dann 'sudo journalctl -u pdh-update-agent -n 50' - weiter im Handbuch, Kapitel Versionen & Updates." >&2
    exit 1
fi

missing_packages=()
command -v git >/dev/null 2>&1 || missing_packages+=(git)
command -v go >/dev/null 2>&1 || missing_packages+=(golang-go)
command -v openssl >/dev/null 2>&1 || missing_packages+=(openssl)
# Netzlaufwerke (Core-Einstellungen -> Netzlaufwerke)
command -v mount.cifs >/dev/null 2>&1 || missing_packages+=(cifs-utils)
command -v mount.nfs >/dev/null 2>&1 || missing_packages+=(nfs-common)
# Ausfallschutz (Server-Einstellungen -> Ausfallschutz): Dateiabgleich
command -v rsync >/dev/null 2>&1 || missing_packages+=(rsync)
if (( ${#missing_packages[@]} > 0 )); then
    apt-get update
    apt-get install -y "${missing_packages[@]}"
fi

# Eine Zeile unveraendert (nur ein fuehrendes "export " entfernt, Anfuehrungszeichen bleiben - systemd liest sie selbst).
env_line() {
    local file="$1" key="$2" line
    line="$(grep -E "^[[:space:]]*(export[[:space:]]+)?${key}=" "$file" 2>/dev/null | tail -n 1 || true)"
    line="${line#"${line%%[![:space:]]*}"}"
    line="${line#export}"
    line="${line#"${line%%[![:space:]]*}"}"
    printf '%s' "$line"
}

# Wert eines Schluessels aus einer Datei (der letzte Eintrag gilt), mit "export " und Anfuehrungszeichen bereinigt.
env_value() {
    local file="$1" key="$2" line
    line="$(grep -E "^[[:space:]]*(export[[:space:]]+)?${key}=" "$file" 2>/dev/null | tail -n 1 || true)"
    line="${line#*=}"
    line="${line%\"}"; line="${line#\"}"
    line="${line%\'}"; line="${line#\'}"
    printf '%s' "$line"
}

set_env_value() {
    local key="$1"
    local value="$2"
    if grep -q "^${key}=" "$env_file"; then
        as_checkout_owner sed -i "s|^${key}=.*|${key}=${value}|" "$env_file"
    else
        as_checkout_owner sh -c 'printf "\n%s=%s\n" "$2" "$3" >> "$1"' _ "$env_file" "$key" "$value"
    fi
}

token="$(env_value "$env_file" PDH_UPDATE_AGENT_TOKEN)"
if [[ ${#token} -lt 32 ]]; then
    token="$(openssl rand -hex 32)"
fi
# Das PDH (Web) liest das Token aus seiner .env, der Agent aus /etc/pdh/update-agent.env - beide muessen dasselbe haben.
set_env_value PDH_UPDATE_AGENT_TOKEN "$token"
set_env_value PDH_UPDATE_AGENT_URL "http://127.0.0.1:8091"

# --- /etc/pdh/update-agent.env (root:root, 0600) -----------------------------------------------------------------
# Nur die Werte, die der Agent braucht. Beim ersten Mal aus der bisherigen .env uebernommen (die Werte werden nie
# ausgegeben). Bei jedem Lauf dieses Skripts werden Token, Datenbank-Zugangsdaten und Netzlaufwerk-Vorgaben aus der .env
# aufgefrischt (sie ist maßgeblich); Werte, die nur in der Agent-Datei stehen, bleiben erhalten.
agent_env=/etc/pdh/update-agent.env
agent_keys=(PDH_DATABASE_NAME PDH_DATABASE_HOST PDH_DATABASE_PORT PDH_DATABASE_USER PDH_DATABASE_PASSWORD PDH_DATABASE_SSLMODE
    PDH_COMPOSE_PROJECT_NAME PDH_MOUNT_UID PDH_MOUNT_GID PDH_MOUNT_ROOT)
if [[ -L /etc/pdh || -L "$agent_env" ]]; then
    echo "/etc/pdh bzw. $agent_env ist ein symbolischer Link - Abbruch." >&2
    exit 1
fi
[[ -d /etc/pdh ]] || install -d -m 0755 -o root -g root /etc/pdh
umask 077
new_env="$(mktemp /etc/pdh/.update-agent.env.XXXXXX)"
trap 'rm -f "${new_env:-}"; rm -rf "${build_tmp:-}"' EXIT
{
    printf '# PDH Update-Agent: Umgebung der root-Einheit pdh-update-agent (root:root, 0600).\n'
    printf '# Wird von install-update-agent.sh angelegt; das Token muss dem in der .env des PDH gleichen.\n'
    printf 'PDH_UPDATE_AGENT_TOKEN=%s\n' "$token"
    for key in "${agent_keys[@]}"; do
        # Die .env des PDH ist maßgeblich (dort aendert der Anwender die Datenbank-Zugangsdaten); fehlt der Wert dort,
        # bleibt ein bisher in der Agent-Datei stehender Wert erhalten.
        value="$(env_value "$env_file" "$key")"
        if [[ -n "$value" ]]; then
            printf '%s\n' "$(env_line "$env_file" "$key")"
        elif [[ -f "$agent_env" ]] && grep -qE "^${key}=" "$agent_env"; then
            grep -E "^${key}=" "$agent_env" | tail -n 1
        fi
    done
} > "$new_env"
chown root:root "$new_env"
chmod 0600 "$new_env"
mv -f "$new_env" "$agent_env"
new_env=""
umask 022

# Go: Das Projekt braucht die Go-Version aus go.mod (derzeit 1.27, wegen tailscale.com und des
# Anthropic-SDK). Aeltere Installationen ab Go 1.21 (z. B. Ubuntu 24.04 mit 1.22)
# laden die passende Version beim Bauen selbst nach (GOTOOLCHAIN=auto).
unset GONOSUMDB GONOSUMCHECK GONOPROXY GOPRIVATE GOINSECURE GOROOT GOWORK GOEXPERIMENT GODEBUG CGO_ENABLED CGO_CFLAGS CGO_LDFLAGS LD_PRELOAD LD_LIBRARY_PATH
export HOME=/root GOENV=off GOFLAGS= GOPROXY=https://proxy.golang.org,direct GOSUMDB=sum.golang.org GOTOOLCHAIN=auto
go_minor="$(go env GOVERSION 2>/dev/null | sed -nE 's/^go1\.([0-9]+).*/\1/p')"
if [[ -z "$go_minor" || "$go_minor" -lt 21 ]]; then
    echo "Go $(go env GOVERSION 2>/dev/null || echo '?') ist zu alt: noetig ist mindestens Go 1.21 (laedt dann Go 1.27 selbst nach). Bitte Go aktualisieren." >&2
    exit 1
fi

# root baut nie im Arbeitsordner des Dienstbenutzers: Der Quelltext des aktuellen Stands kommt per "git archive" in einen
# Ordner, der nur root gehoert; gebaut wird dort. bin/pdh und bin/update-agent schreibt der Besitzer selbst.
build_commit="$(git_owner rev-parse HEAD)"
install -d -m 0750 /var/cache/pdh-updater /var/cache/pdh-updater/go
build_tmp="$(mktemp -d /tmp/pdh-agent-bau.XXXXXX)"
mkdir "$build_tmp/src" "$build_tmp/out"
git_owner archive --format=tar "$build_commit" | tar -x --no-same-owner --no-same-permissions -C "$build_tmp/src"
(cd "$build_tmp/src" && go build -buildvcs=false -trimpath -ldflags="-s -w -X main.buildCommit=$build_commit" -o "$build_tmp/out/pdh" ./cmd/server)
(cd "$build_tmp/src" && go build -buildvcs=false -trimpath -ldflags="-s -w" -o "$build_tmp/out/update-agent" ./cmd/update-agent)
as_checkout_owner mkdir -p "$repo_dir/bin"
# Nie an Ort und Stelle schreiben: Die Dateien in bin/ koennen root gehoeren (aelteres Update) und pdh laeuft gerade daraus
# (ETXTBSY). Als Besitzer unter neuem Namen schreiben und umbenennen - das ersetzt auch eine root-eigene Datei.
for f in pdh update-agent; do
    as_checkout_owner rm -f "$repo_dir/bin/$f.neu"
    as_checkout_owner sh -c 'umask 022 && cat > "$1" && chmod 0755 "$1"' _ "$repo_dir/bin/$f.neu" < "$build_tmp/out/$f"
    as_checkout_owner mv -f "$repo_dir/bin/$f.neu" "$repo_dir/bin/$f"
done
# Welcher Stand in bin/pdh liegt, liest install_update.sh und der Agent in der Ablage nach.
if [[ ! -L /var/lib/pdh-build && ! -L /var/lib/pdh-build/stage ]]; then
    install -d -m 0755 -o root -g root /var/lib/pdh-build /var/lib/pdh-build/stage
    printf '%s %s\n' "$build_commit" "$(sha256sum < "$build_tmp/out/pdh" | cut -d' ' -f1)" > /var/lib/pdh-build/stage/.eingesetzt.tmp
    mv -f /var/lib/pdh-build/stage/.eingesetzt.tmp /var/lib/pdh-build/stage/.eingesetzt
fi
install -m 0755 "$build_tmp/out/update-agent" /usr/local/bin/pdh-update-agent

cat > /etc/systemd/system/pdh-update-agent.service <<EOF
[Unit]
Description=PDH Update Agent
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
EnvironmentFile=-$agent_env
Environment=PDH_UPDATE_AGENT_ENV=$agent_env
Environment=PDH_UPDATE_LISTEN=127.0.0.1:8091
Environment=PDH_UPDATE_MODE=systemd
Environment=PDH_UPDATE_REPO_DIR=$repo_dir
Environment=GOCACHE=/var/cache/pdh-updater/go-build
Environment=GOMODCACHE=/var/cache/pdh-updater/go-mod
Environment=GOPATH=/var/cache/pdh-updater/go
ExecStart=/usr/local/bin/pdh-update-agent
Restart=on-failure
RestartSec=5
NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=full
ReadWritePaths=$repo_dir /var/cache/pdh-updater /usr/local/bin /run

[Install]
WantedBy=multi-user.target
EOF

# Port 514 für Geräte-Meldungen (Syslog): nur dieses eine Recht für den Dienst pdh, als Zusatzdatei. Fester Inhalt
# statt eines Skripts aus dem Checkout (den der Dienstbenutzer ändern kann); wie scripts/pdh-syslog-port.sh.
if [[ -f /etc/systemd/system/pdh.service ]]; then
    install -d -m 0755 /etc/systemd/system/pdh.service.d
    printf '[Service]\n# Geräte-Meldungen (Syslog) auf Port 514 empfangen\nAmbientCapabilities=CAP_NET_BIND_SERVICE\n' \
        >/etc/systemd/system/pdh.service.d/40-pdh-syslog.conf
fi
systemctl daemon-reload
systemctl enable pdh-update-agent
# Datenbank und Programm sind neu und gehoeren zusammen: Sperre und alter Auftrag fallen, bevor Agent und PDH starten - der
# Agent setzte sonst das alte Zuruecksetzen fort.
if [[ "${PDH_STARTSPERRE_UEBERNEHMEN:-}" == 1 ]]; then
    rm -f "$update_job" /var/lib/pdh-dr/pdh-start-offen.json
    sync # erst dauerhaft ohne Auftrag, dann ohne Sperre - auch bei Stromausfall dazwischen
    rm -f "$start_lock"
    sync
fi
# neu starten (nicht nur "--now"): Datei und Unit haben sich geaendert
systemctl restart pdh-update-agent
# Im Datenbank-Spiegel läuft pdh am aktiven Server und am passiven als Spiegel
# (nur lesend). pdh-ha entscheidet: Exit 1 = passiver Server ohne laufenden
# Datenbank-Spiegel, nicht starten; ältere pdh-ha ohne den Befehl = wie bisher.
pdh_should_run() {
    [[ -x /usr/local/bin/pdh-ha ]] || return 0
    local rc=0
    /usr/local/bin/pdh-ha should-run-pdh >/dev/null 2>&1 || rc=$?
    [[ $rc -ne 1 ]]
}
if pdh_should_run; then
    systemctl restart pdh
else
    echo "pdh bleibt aus (passiver Server, Datenbank-Spiegel läuft nicht)."
fi
echo "PDH Update Agent installed and enabled (Umgebung: $agent_env, root:root 0600)."
