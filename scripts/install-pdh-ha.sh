#!/usr/bin/env bash
# PDH – Ausfallschutz-Dienst pdh-ha bauen und als systemd-Dienst einrichten.
#
#   sudo bash scripts/install-pdh-ha.sh <repo_dir> [--build-only | --install-built]
#
# --build-only    nur bauen, nach <repo_dir>/bin/pdh-ha.neu; sonst wird nichts
#                 angefasst (kein Dienst, keine Unit, kein Binary in /usr/local/bin).
#                 So baut der Verbund-Update vorab, ohne Neustart.
# --install-built die mit --build-only gebaute Datei bin/pdh-ha.neu einsetzen
#                 und den Dienst neu starten (ohne erneuten Bau).
#
# Aufgerufen vom Update-Agenten („Ausfallschutz einrichten“), von
# install_update.sh (bei jedem PDH-Update, wenn pdh-ha installiert ist) und von
# pdh-ha-join.sh. Mehrfach ausführbar: läuft der Dienst schon, wird er neu
# gestartet. Die ufw-Regeln für Port 7480 setzt pdh-ha selbst.
#
# Agent und install_update.sh starten es per systemd-run außerhalb der
# Agent-Sandbox. Läuft es doch mit schreibgeschütztem /etc und muss dort etwas
# geändert werden, bricht es ab, bevor das Binary getauscht wird.

set -euo pipefail

if (( EUID != 0 )); then
    echo "Bitte als root ausführen: sudo bash scripts/install-pdh-ha.sh <repo_dir>" >&2
    exit 1
fi
repo_dir="${1:-}"
if [[ -z "$repo_dir" || ! -f "$repo_dir/go.mod" || ! -d "$repo_dir/cmd/pdh-ha" ]]; then
    echo "Aufruf: install-pdh-ha.sh <repo_dir> (PDH-Repo mit cmd/pdh-ha)" >&2
    exit 1
fi
repo_dir="$(cd "$repo_dir" && pwd)"
repo_uid="$(stat -c '%u' "$repo_dir")"
repo_gid="$(stat -c '%g' "$repo_dir")"
# git als Besitzer des Ordners lesen, nie als root: Konfiguration, Hooks und ersetzte Objekte des Repositorys gehoeren dem
# Dienstbenutzer und duerfen nicht als root laufen.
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
build_only=0
install_built=0
case "${2:-}" in
    "") ;;
    --build-only) build_only=1 ;;
    --install-built) install_built=1 ;;
    *)
        echo "Aufruf: install-pdh-ha.sh <repo_dir> [--build-only | --install-built]" >&2
        exit 1
        ;;
esac
# Vorab gebaute Datei: in der Ablage, die nur root gehoert (nie im Arbeitsordner des Dienstbenutzers - dort koennte er
# die Datei zwischen Bau und Einsetzen austauschen, und root setzte sie als Dienst ein).
# Das Skript laeuft nur als root: der Ort ist fest und nie aus der Umgebung waehlbar.
stage_dir=/var/lib/pdh-build/stage
if [[ -L /var/lib/pdh-build || -L "$stage_dir" ]]; then
    echo "FEHLER: $stage_dir liegt hinter einem symbolischen Link - Abbruch." >&2
    exit 1
fi
install -d -m 0755 -o root -g root "$(dirname "$stage_dir")" "$stage_dir"
prebuilt="$stage_dir/pdh-ha.neu"

# Zu bauender Commit: PDH_BUILD_COMMIT (vom Update, der geprüfte Ziel-Commit), sonst der Stand des Arbeitsordners.
target_commit() {
    if [[ "${PDH_BUILD_COMMIT:-}" =~ ^[0-9a-f]{40}$ ]]; then
        printf '%s' "$PDH_BUILD_COMMIT"
    else
        git_owner rev-parse HEAD
    fi
}

src_tmp=""
trap 'rm -rf "${src_tmp:-}"' EXIT

# pdh-ha bauen nach $1. systemd-run setzt weder HOME noch Go-Caches.
build_pdh_ha() {
    # Feste Go-Umgebung (nichts aus Umgebung oder Benutzerdateien darf den Bau als root beeinflussen).
    unset GONOSUMDB GONOSUMCHECK GONOPROXY GOPRIVATE GOINSECURE GOROOT GOWORK GOEXPERIMENT GODEBUG CGO_ENABLED CGO_CFLAGS CGO_LDFLAGS LD_PRELOAD LD_LIBRARY_PATH
    export HOME=/root GOENV=off GOFLAGS= GOPROXY=https://proxy.golang.org,direct GOSUMDB=sum.golang.org
    export GOCACHE="${GOCACHE:-/var/cache/pdh-ha/go-build}"
    export GOMODCACHE="${GOMODCACHE:-/var/cache/pdh-ha/go-mod}"
    export GOPATH="${GOPATH:-/var/cache/pdh-ha/go}"
    mkdir -p "$GOPATH" 2>/dev/null || true
    # Go: Das Projekt braucht die Go-Version aus go.mod (derzeit 1.27). Ab Go 1.21
    # lädt go die passende Version beim Bauen selbst nach (GOTOOLCHAIN=auto).
    export GOTOOLCHAIN=auto
    local go_minor
    go_minor="$(go env GOVERSION 2>/dev/null | sed -nE 's/^go1\.([0-9]+).*/\1/p')"
    if [[ -z "$go_minor" || "$go_minor" -lt 21 ]]; then
        echo "Go $(go env GOVERSION 2>/dev/null || echo '?') ist zu alt: nötig ist mindestens Go 1.21 (lädt dann Go 1.27 selbst nach). Bitte Go aktualisieren." >&2
        exit 1
    fi
    # root liest ggf. das Repo des PDH-Benutzers – git verlangt dafür safe.directory
    build_commit="$(target_commit)"
    # Gebaut wird aus "git archive <commit>" in einem Ordner nur fuer root, nicht im Arbeitsordner des Dienstbenutzers.
    src_tmp="$(mktemp -d /tmp/pdh-ha-bau.XXXXXX)"
    git_owner archive --format=tar "$build_commit" | tar -x --no-same-owner --no-same-permissions -C "$src_tmp"
    build_version="$(tr -d '[:space:]' < "$src_tmp/VERSION")"
    local ldflags="-s -w -X main.version=$build_version -X main.commit=$build_commit"
    if ! (cd "$src_tmp" && go build -buildvcs=false -trimpath -ldflags "$ldflags" -o "$1" ./cmd/pdh-ha); then
        rm -rf "$src_tmp"
        return 1
    fi
    rm -rf "$src_tmp"
}

if (( build_only )); then
    build_pdh_ha "$prebuilt.tmp"
    install -m 0755 "$prebuilt.tmp" "$prebuilt"
    rm -f "$prebuilt.tmp"
    echo "pdh-ha $build_version ($build_commit) gebaut: $prebuilt (nichts installiert, kein Neustart)."
    exit 0
fi

unit_file=/etc/systemd/system/pdh-ha.service
unit="$(cat <<'EOF'
[Unit]
Description=PDH Ausfallschutz (pdh-ha)
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=/usr/local/bin/pdh-ha run
Restart=always
RestartSec=2
RuntimeDirectory=pdh-ha
RuntimeDirectoryMode=0750
RuntimeDirectoryPreserve=yes
StateDirectory=pdh-ha

[Install]
WantedBy=multi-user.target
EOF
)"
unit_changed=0
[[ -f "$unit_file" && "$(cat "$unit_file")" == "$unit" ]] || unit_changed=1
etc_changes=$unit_changed
[[ -d /etc/pdh/ha ]] || etc_changes=1
getent group pdh >/dev/null || etc_changes=1
# Benutzer des PDH-Dienstes braucht die Gruppe pdh für den Socket
pdh_user="$(systemctl show -p User --value pdh 2>/dev/null || true)"
add_user=0
if [[ -n "$pdh_user" && "$pdh_user" != root ]] && id "$pdh_user" >/dev/null 2>&1 && [[ " $(id -nG "$pdh_user" 2>/dev/null) " != *" pdh "* ]]; then
    add_user=1 etc_changes=1
fi
first_install=0
[[ -x /usr/local/bin/pdh-ha ]] || first_install=1
if (( etc_changes )) && [[ ! -w /etc/systemd/system ]]; then
    echo "/etc ist nicht beschreibbar (Update-Agent-Sandbox?) – pdh-ha bleibt unverändert." >&2
    echo "Bitte auf dem Server ausführen: sudo bash $repo_dir/scripts/install-pdh-ha.sh $repo_dir" >&2
    exit 1
fi

missing_packages=()
command -v git >/dev/null 2>&1 || missing_packages+=(git)
command -v go >/dev/null 2>&1 || missing_packages+=(golang-go)
command -v ping >/dev/null 2>&1 || missing_packages+=(iputils-ping)
if (( ${#missing_packages[@]} > 0 )); then
    export DEBIAN_FRONTEND=noninteractive
    apt-get update
    apt-get install -y "${missing_packages[@]}"
fi

# Mitwandernde Adresse: ip und arping (auch am ersten Server, damit
# „pdh-ha vip test“ nach einem Update ohne Handarbeit geht). Nach dem Paket
# fragen, nicht nach dem Programm – das Ubuntu-Paket „arping“ (Habets) hat
# andere Schalter. Ein Fehler hier bricht das Update von pdh-ha nicht ab:
# ohne die Pakete fehlt nur die mitwandernde Adresse.
vip_packages=()
command -v ip >/dev/null 2>&1 || vip_packages+=(iproute2)
dpkg -s iputils-arping >/dev/null 2>&1 || vip_packages+=(iputils-arping)
if (( ${#vip_packages[@]} > 0 )); then
    export DEBIAN_FRONTEND=noninteractive
    { apt-get update && apt-get install -y "${vip_packages[@]}"; } \
        || echo "WARNUNG: ${vip_packages[*]} nicht installiert – für die mitwandernde Adresse: sudo apt-get install iputils-arping iproute2" >&2
fi

# Datei-Spiegelung: rsync auf beiden Servern, nicht auf dem Zeugen (er spiegelt
# nichts). Fehler hier brechen das Update nicht ab: ohne rsync bleibt nur die
# Datei-Spiegelung aus.
is_witness=0
[[ "${PDH_HA_WITNESS:-}" == 1 ]] && is_witness=1
grep -Eq '"kind"[[:space:]]*:[[:space:]]*"witness"' /etc/pdh/ha/node.json 2>/dev/null && is_witness=1
if (( ! is_witness )) && ! command -v rsync >/dev/null 2>&1; then
    export DEBIAN_FRONTEND=noninteractive
    { apt-get update && apt-get install -y rsync; } \
        || echo "WARNUNG: rsync nicht installiert – für die Datei-Spiegelung: sudo apt-get install rsync" >&2
fi

if (( install_built )); then
    if [[ ! -x "$prebuilt" ]]; then
        echo "Gebaute Datei $prebuilt fehlt – erst mit --build-only bauen." >&2
        exit 1
    fi
    build_commit="$(target_commit)"
    build_version="$(git_owner show "$build_commit:VERSION" | tr -d '[:space:]')"
    built_bin="$prebuilt"
else
    build_dir="$(mktemp -d)"
    trap 'rm -rf "${src_tmp:-}" "$build_dir"' EXIT
    build_pdh_ha "$build_dir/pdh-ha"
    built_bin="$build_dir/pdh-ha"
fi

# zuerst Gruppe, Ablage und Unit, dann das Binary atomar tauschen.
# Gruppe pdh: Zugriff des PDH auf den Socket /run/pdh-ha/api.sock
getent group pdh >/dev/null || groupadd --system pdh
[[ -d /etc/pdh/ha ]] || install -d -m 0700 /etc/pdh/ha
if (( add_user )); then
    usermod -aG pdh "$pdh_user"
    echo "Benutzer $pdh_user zur Gruppe pdh hinzugefügt – PDH muss neu gestartet werden, damit es pdh-ha erreicht."
fi
if (( unit_changed )); then
    printf '%s\n' "$unit" > "$unit_file"
    systemctl daemon-reload
fi
# >>> einsetzen
install -m 0755 "$built_bin" /usr/local/bin/pdh-ha.new
# Verbund-Update: Pakete, Bau und Kopie haben gedauert - unmittelbar vor Tausch und Neustart noch einmal fragen
# (Rueckgabe 3 = nicht einsetzen; den Wortlaut wertet pdh-ha aus). Ohne pdh-ha wird im Auftrag nicht eingesetzt;
# die Erstinstallation laeuft ohne Auftrag.
if [[ -n "${PDH_UPDATE_GUARD_JOB:-}" ]]; then
    guard_reason="pdh-ha fehlt"
    if [[ ! -x /usr/local/bin/pdh-ha ]] || ! guard_reason="$(/usr/local/bin/pdh-ha update guard --job "$PDH_UPDATE_GUARD_JOB" --term "${PDH_UPDATE_GUARD_TERM:-0}" --op "${PDH_UPDATE_GUARD_OP:-}" --restart 2>&1)"; then
        rm -f /usr/local/bin/pdh-ha.new
        echo "Abbruch: Auftrag nicht mehr gueltig: ${guard_reason}" >&2
        exit 3
    fi
fi
mv -f /usr/local/bin/pdh-ha.new /usr/local/bin/pdh-ha
if systemctl is-active --quiet pdh-ha; then
    systemctl restart pdh-ha
    echo "pdh-ha $build_version ($build_commit) installiert, Dienst neu gestartet."
else
    systemctl enable --now pdh-ha
    echo "pdh-ha $build_version ($build_commit) installiert und gestartet."
fi
(( ! install_built )) || rm -f "$prebuilt"
# <<< einsetzen
# Neue Gruppe wirkt erst nach Neustart – nur beim Erst-Install, Updates lassen PDH laufen
if (( first_install )) && (( add_user )); then
    systemctl try-restart pdh
    echo "PDH neu gestartet."
elif (( add_user )); then
    echo "Bitte PDH neu starten: sudo systemctl restart pdh"
fi
