#!/usr/bin/env bash
set -Eeuo pipefail

repo_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
mode="${PDH_UPDATE_MODE:-}"
project_name="${PDH_COMPOSE_PROJECT_NAME:-$(basename "$repo_dir")}"

if [[ "$mode" != "docker" && "$mode" != "systemd" ]]; then
    echo "PDH_UPDATE_MODE must be docker or systemd." >&2
    exit 1
fi

# Schalter (Update im Verbund, vom Update-Agenten aus pdh-ha heraus):
#   --commit <sha>    genau diesen Stand einspielen (muss im Update-Zweig liegen)
#   --rollback <sha>  auf diesen Stand zurueckdrehen (hartes Zuruecksetzen), dann bauen
#   --no-restart      nur bauen und bereitlegen, keine Programme oder Dienste ersetzen
#                     (mit --rollback: der alte Stand steht danach wieder in bin/)
#   --finish          vorher gebaute Dateien einsetzen (kein Bau): pdh einsetzen und gemaess
#                     should-run-pdh neu starten, pdh-ha einsetzen, Agent ersetzen
#   --program-back <sha>  Rueckweg des Einzelservers: ein aufgehobenes Programm wieder einsetzen, das verdraengte
#                     bleibt dafuer liegen (kein Bau, kein Neustart, Quelltext bleibt; als Einziges bei Startsperre)
# Ohne Schalter: aktueller Stand des Update-Zweigs, bauen und neu starten.
want_commit=""
want_rollback=""
no_restart=0
finish=0
program_back=""
while (( $# > 0 )); do
    case "$1" in
        --commit|--rollback|--program-back)
            flag="$1"
            [[ $# -ge 2 && "$2" =~ ^[0-9a-f]{7,40}$ ]] || { echo "$flag braucht einen Commit (7 bis 40 Hex-Zeichen)." >&2; exit 1; }
            case "$flag" in
                --commit) want_commit="$2" ;;
                --rollback) want_rollback="$2" ;;
                *) program_back="$2" ;;
            esac
            shift 2
            ;;
        --no-restart) no_restart=1; shift ;;
        --finish) finish=1; shift ;;
        *) echo "Unbekannter Schalter: $1" >&2; exit 1 ;;
    esac
done
if [[ -n "$want_commit" && -n "$want_rollback" ]]; then
    echo "--commit und --rollback schliessen sich aus." >&2
    exit 1
fi
if (( finish )) && [[ -n "$want_commit$want_rollback" || $no_restart -eq 1 ]]; then
    echo "--finish gilt nur allein." >&2
    exit 1
fi
if [[ -n "$program_back" ]] && [[ -n "$want_commit$want_rollback" || $no_restart -eq 1 || $finish -eq 1 ]]; then
    echo "--program-back gilt nur allein." >&2
    exit 1
fi
if [[ "$mode" == "docker" ]] && (( finish || no_restart )) || [[ "$mode" == "docker" && -n "$want_commit$want_rollback$program_back" ]]; then
    echo "Gezielte Updates gibt es nur bei systemd-Installationen." >&2
    exit 1
fi
branch="${PDH_UPDATE_BRANCH:-main}"
if [[ ! "$branch" =~ ^[A-Za-z0-9._/-]+$ || "$branch" == -* || "$branch" == *..* ]]; then
    echo "Ungueltiger Update-Zweig: $branch" >&2
    exit 1
fi
repo_uid="$(stat -c '%u' "$repo_dir")"
repo_gid="$(stat -c '%g' "$repo_dir")"

# Persoenlicher Ordner des Checkout-Besitzers: git liest dort seine Einstellungen. Mit dem
# geerbten HOME=/root meldet git als Nicht-root "konnte nicht auf /root/.config/git/... zugreifen".
owner_home=""
if (( EUID == 0 && repo_uid != 0 )); then
    owner_home="$(getent passwd "$repo_uid" 2>/dev/null | cut -d: -f6 || true)"
    [[ -d "$owner_home" ]] || owner_home="$repo_dir"
fi

# Dateinummer 9 ist die Sperre gegen zweite Laeufe (unten): git und go bekommen sie nicht mit. Ein Hintergrundprozess von
# ihnen (Aufraeumen des Archivs) hielte sie sonst ueber das Ende des Skripts hinaus.
go() { command go "$@" 9>&-; }
git_as_checkout_owner() {
    if (( EUID == 0 && repo_uid != 0 )); then
        setpriv --reuid "$repo_uid" --regid "$repo_gid" --clear-groups -- \
            env HOME="$owner_home" XDG_CONFIG_HOME="$owner_home/.config" GIT_NO_REPLACE_OBJECTS=1 \
            git -C "$repo_dir" -c core.fsmonitor=false -c core.hooksPath=/dev/null -c gc.auto=0 -c maintenance.auto=false "$@" 9>&-
    else
        GIT_NO_REPLACE_OBJECTS=1 git -C "$repo_dir" -c core.fsmonitor=false -c core.hooksPath=/dev/null -c gc.auto=0 -c maintenance.auto=false "$@" 9>&-
    fi
}

# Befehl mit den Rechten des Checkout-Besitzers (als root nur, wenn der Checkout root gehoert). Fuer jedes Schreiben
# des Updates in den Checkout (bin/): Der Besitzer kann dort Dateien durch symbolische Links ersetzen - schriebe root
# hinein, koennte so jede Datei des Systems ueberschrieben werden; mit seinen eigenen Rechten trifft es nur ihn selbst.
as_checkout_owner() {
    if (( EUID == 0 && repo_uid != 0 )); then
        setpriv --reuid "$repo_uid" --regid "$repo_gid" --clear-groups -- "$@"
    else
        "$@"
    fi
}

# Quelltext des Ziel-Commits per "git archive" in einen Ordner entpacken (mit den Rechten des Checkout-Besitzers gelesen).
# Attribute aus Einstellungen des Benutzers werden nicht beachtet (core.attributesFile); die Datei .git/info/attributes
# und .gitattributes im Commit kann git nicht abschalten (export-ignore/export-subst): das bleibt ein bekannter Rest.
archive_target() {
    local dest="$1"
    shift
    git_as_checkout_owner -c core.attributesFile=/dev/null archive --format=tar "$target" "$@" \
        | tar -x --no-same-owner --no-same-permissions -C "$dest"
}

# Als root laeuft der Bau mit einer festen Go-Umgebung: nichts aus der Umgebung des Aufrufers oder aus Konfigurationsdateien
# des Benutzers (GOFLAGS, GOENV, GOPROXY, GOSUMDB, GOPRIVATE ...) darf Bau und Pruefsummen beeinflussen. GOCACHE, GOMODCACHE
# und GOPATH setzt die root-eigene Einheit des Agenten.
reset_root_go_env() {
    unset GONOSUMDB GONOSUMCHECK GONOPROXY GOPRIVATE GOINSECURE GOROOT GOWORK GOEXPERIMENT GODEBUG CGO_ENABLED CGO_CFLAGS CGO_LDFLAGS LD_PRELOAD LD_LIBRARY_PATH
    export HOME=/root GOENV=off GOFLAGS= GOPROXY=https://proxy.golang.org,direct GOSUMDB=sum.golang.org GOTOOLCHAIN=auto
}

# Hat die laufende Einheit des Update-Agenten ihre eigene Umgebungsdatei (PDH_UPDATE_AGENT_ENV)? Dateiexistenz allein sagt
# das nicht: Eine alte Einheit liest weiter die .env des PDH.
agent_unit_has_own_env() {
    systemctl show -p Environment pdh-update-agent 2>/dev/null | grep -q 'PDH_UPDATE_AGENT_ENV='
}

# Bildschirmschoner fuer Windows: gebauten Stand festhalten (SHA-256, Commit, Pfad). Das PDH signiert nur einen Bau,
# der hier steht; Datei und Ordner gehoeren root und sind nur fuer root beschreibbar - der PDH-Dienst kann sie nicht
# aendern. Den Pfad liest das PDH fest aus /var/lib/pdh-build. PDH_SCHONER_RECORD gilt nur ohne root (Tests): als
# root schreibt das Update nie an einen Pfad aus der Umgebung.
if (( EUID == 0 )); then
    schoner_record_file=/var/lib/pdh-build/bildschirmschoner.txt
else
    schoner_record_file="${PDH_SCHONER_RECORD:-/var/lib/pdh-build/bildschirmschoner.txt}"
fi
schoner_record() {
    local sha="$1" commit="$2" file="$3" dir
    dir="$(dirname "$schoner_record_file")"
    if (( EUID == 0 )); then
        if [[ -L "$dir" ]]; then
            echo "WARNUNG: $dir ist ein symbolischer Link - der Bildschirmschoner wird nicht festgehalten." >&2
            return 0
        fi
        install -d -m 0755 -o root -g root "$dir"
    elif [[ -n "${PDH_SCHONER_RECORD:-}" ]]; then
        mkdir -p "$dir"
    else
        echo "WARNUNG: Das Update laeuft nicht als root - der Bildschirmschoner wird nicht festgehalten und vom PDH nicht signiert." >&2
        return 0
    fi
    printf 'sha256=%s\ncommit=%s\ndatei=%s\n' "$sha" "$commit" "$file" > "$schoner_record_file.neu"
    chmod 0644 "$schoner_record_file.neu"
    if (( EUID == 0 )); then chown root:root "$schoner_record_file.neu"; fi
    mv -f "$schoner_record_file.neu" "$schoner_record_file"
}

# Einspielschutz (Update im Verbund): Gehoert der Lauf zu einem Auftrag, fragt er vor jedem Tausch der Programmdateien
# und vor jedem Neustart bei pdh-ha nach, ob Auftrag und Amtszeit noch gelten (etwa keine Uebernahme waehrend des Baus).
# Ohne Zusage - auch wenn pdh-ha nicht antwortet - wird nicht eingespielt. Den Wortlaut "Auftrag nicht mehr gueltig"
# wertet pdh-ha aus.
guard_reason=""
ha_prebuilt=0
install_guard() { # [--restart]: zusaetzlich die Uebernahme fuer den folgenden Neustart kurz anhalten
    [[ -n "${PDH_UPDATE_GUARD_JOB:-}" ]] || return 0
    local bin="${PDH_HA_BIN:-/usr/local/bin/pdh-ha}"
    guard_reason="pdh-ha fehlt"
    [[ -x "$bin" ]] || return 1
    local rc=0
    guard_reason="$("$bin" update guard --job "$PDH_UPDATE_GUARD_JOB" --term "${PDH_UPDATE_GUARD_TERM:-0}" --op "${PDH_UPDATE_GUARD_OP:-}" "$@" 2>&1)" || rc=$?
    (( rc != 0 )) || return 0
    # 2 = Aufruf unbekannt: pdh-ha auf diesem Server kennt den Einspielschutz noch nicht.
    if (( rc == 2 )); then
        guard_reason="pdh-ha auf diesem Server ist zu alt fuer den Einspielschutz - einmal 'sudo bash scripts/install-pdh-ha.sh <PDH-Ordner>' ausfuehren."
    fi
    guard_reason="$(printf '%s' "$guard_reason" | tr '\n' ' ')"
    return 1
}
install_release() {
    [[ -n "${PDH_UPDATE_GUARD_JOB:-}" ]] || return 0
    "${PDH_HA_BIN:-/usr/local/bin/pdh-ha}" update guard --release >/dev/null 2>&1 || true
}
guard_refuse() {
    echo "Abbruch, nichts geaendert: Auftrag nicht mehr gueltig: ${guard_reason}" >&2
    exit 1
}

if (( EUID == 0 && repo_uid != 0 )) && ! command -v setpriv >/dev/null 2>&1; then
    echo "setpriv is required to update Git as the checkout owner." >&2
    exit 1
fi

remote_url="$(git_as_checkout_owner config --get remote.origin.url || true)"
remote_url="${remote_url%.git}"
remote_url="${remote_url%/}"
case "$remote_url" in
    https://github.com/strobobaer/pdh-server) ;;
    git@github.com:strobobaer/pdh-server|ssh://git@github.com/strobobaer/pdh-server)
        git_as_checkout_owner remote set-url origin https://github.com/strobobaer/pdh-server.git
        ;;
    *)
        echo "origin must point to https://github.com/strobobaer/pdh-server." >&2
        exit 1
        ;;
esac
if [[ -n "$(git_as_checkout_owner diff --name-only)" || -n "$(git_as_checkout_owner diff --cached --name-only)" ]]; then
    echo "The checkout has local changes; refusing to update." >&2
    exit 1
fi

# Vor jeder Aenderung (fetch/merge): Der Checkout-Besitzer muss bin/ und .env selbst schreiben koennen. Aeltere Skripte haben
# bin/ als root angelegt; scheitert das Schreiben erst nach dem Zusammenfuehren, bliebe ein halb eingespielter Stand.
# Auch der Ordner selbst muss dem Besitzer gehoeren/beschreibbar sein (bin/ anlegen). Systemd-Betrieb, auch ohne root.
if [[ "$mode" == "systemd" ]]; then
    preflight_fail=""
    preflight_path=""
    if [[ -e "$repo_dir/bin" || -L "$repo_dir/bin" ]]; then
        if [[ -L "$repo_dir/bin" ]] || ! as_checkout_owner test -d "$repo_dir/bin" || ! as_checkout_owner test -w "$repo_dir/bin"; then
            preflight_fail="$repo_dir/bin"; preflight_path="$repo_dir/bin"
        fi
    elif ! as_checkout_owner test -w "$repo_dir"; then
        preflight_fail="$repo_dir (bin/ kann nicht angelegt werden)"; preflight_path="$repo_dir"
    fi
    if [[ -z "$preflight_fail" && -f "$repo_dir/.env" ]] && { [[ -L "$repo_dir/.env" ]] || ! as_checkout_owner test -w "$repo_dir/.env"; }; then
        preflight_fail="$repo_dir/.env"; preflight_path="$repo_dir/.env"
    fi
    if [[ -n "$preflight_fail" ]]; then
        echo "Abbruch, nichts geaendert: $preflight_fail ist fuer den Besitzer des PDH-Ordners nicht beschreibbar (aeltere Skripte haben es als root angelegt). Einmalig auf dem Server: sudo chown -R $repo_uid:$repo_gid \"${preflight_path}\" - danach das Update wiederholen." >&2
        exit 1
    fi
fi

# Nie zwei Laeufe gleichzeitig (Agent und Aufruf von Hand): beide schrieben dieselben Dateien. Die Sperre endet mit dem
# Prozess, auch bei Abbruch oder Stromausfall. install-update-agent.sh nimmt dieselbe.
if [[ "$mode" == "systemd" ]]; then
    if (( EUID != 0 )) && [[ -z "${PDH_STAGE_DIR:-}" && -d /var/lib/pdh-build/stage ]]; then
        echo "Abbruch, nichts geaendert: Updates laufen auf diesem Server als root - bitte mit sudo aufrufen." >&2
        exit 1
    fi
    if command -v flock >/dev/null 2>&1; then
        lock_file=/run/pdh-install-update.lock
        if (( EUID != 0 )); then
            lock_file="$repo_dir/bin/.update.lock"
            mkdir -p "$repo_dir/bin"
        fi
        # 0600: Zum Sperren genuegt Leserecht - der Dienstbenutzer koennte sonst jedes Update blockieren.
        (umask 077; : >> "$lock_file")
        chmod 0600 "$lock_file"
        exec 9>"$lock_file"
        if ! flock -n 9; then
            echo "Abbruch, nichts geaendert: Ein anderes Update laeuft gerade." >&2
            exit 1
        fi
    fi
    # Startsperre (cmd/update-agent/start_lock.go): Das Zuruecksetzen tauscht gerade Programm und Datenbank. Nur sein eigener
    # Aufruf darf bin/pdh jetzt aendern.
    start_lock=/var/lib/pdh-dr/pdh-startsperre.json
    (( EUID == 0 )) || start_lock="${PDH_START_LOCK_FILE:-$start_lock}"
    if [[ -z "$program_back" && ( -e "$start_lock" || -L "$start_lock" ) ]]; then
        if grep -qs '"wartung": true' "$start_lock"; then
            echo "Abbruch, nichts geaendert: Eine Wiederherstellung dieses Servers ist nicht fertig (Startsperre $start_lock). Zuerst das Skript pdh-restore.sh oder pdh-ha-join.sh (mit --voll) noch einmal starten." >&2
            exit 1
        fi
        echo "Abbruch, nichts geaendert: Das PDH ist angehalten (Startsperre $start_lock), ein Zuruecksetzen ist noch nicht fertig. Zuerst 'sudo systemctl restart pdh-update-agent', dann 'sudo journalctl -u pdh-update-agent -n 50' - weiter im Handbuch, Kapitel Versionen & Updates." >&2
        exit 1
    fi
    # Die Sperre gilt je Aufruf, ein Auftrag des Agenten besteht aus mehreren. Dazwischen darf niemand von Hand die
    # Ablage ersetzen. Laeuft der Agent nicht, bleibt der Aufruf von Hand als Rettung moeglich.
    job_file=/var/lib/pdh-dr/update-job.json
    (( EUID == 0 )) || job_file="${PDH_JOB_FILE:-$job_file}"
    job_phase="$(grep -o '"Phase": *"[^"]*"' "$job_file" 2>/dev/null | head -n 1 | cut -d'"' -f4 || true)"
    case "$job_phase" in
        ""|fertig|abgebrochen) ;;
        *)
            agent_value() { systemctl show -p "$1" --value pdh-update-agent 2>/dev/null || true; }
            if [[ -z "${PDH_UPDATE_AGENT_PROTO:-}" && "$(agent_value MainPID)" != "$PPID" ]]; then
                case "$(agent_value ActiveState)" in
                    active|activating|reloading)
                        echo "Abbruch, nichts geaendert: Das PDH fuehrt gerade selbst ein Update aus (Schritt $job_phase). Bitte abwarten oder es im PDH abbrechen." >&2
                        exit 1
                        ;;
                esac
            elif [[ -z "${PDH_UPDATE_AGENT_PROTO:-}${PDH_UPDATE_GUARD_JOB:-}$want_rollback" ]] && (( no_restart )); then
                # Ein aelterer Agent wuerde nach einem Stromausfall vor dem Einsetzen eine ueberholte Rueckfallkopie
                # zurueckspielen: Er weiss nicht, dass bis dahin das bisherige PDH weiterlief.
                echo "Abbruch, nichts geaendert: Der laufende Update-Agent ist aelter als dieses Skript. Einmalig auf dem Server: 'sudo systemctl restart pdh-update-agent', hilft das nicht 'sudo ./install-update-agent.sh' im PDH-Ordner - danach das Update wiederholen." >&2
                exit 1
            fi
            ;;
    esac
fi
rollback_hint() {
    [[ -n "$want_rollback" && -z "${PDH_UPDATE_AGENT_PROTO:-}${PDH_UPDATE_GUARD_JOB:-}" ]] || return 0
    echo "ACHTUNG: --rollback dreht nur das Programm zurueck, NICHT die Datenbank. Hat die neuere Version die Datenbank schon geaendert, passt das alte Programm evtl. nicht dazu - dann zusaetzlich die Datenbank aus einer Sicherung von vor dem Update zurueckspielen." >&2
}
rollback_hint

# Beim Abschluss (--finish) prueft erst der Schritt unmittelbar vor Einsetzen und Neustart.
(( finish )) || install_guard || guard_refuse
previous="$(git_as_checkout_owner rev-parse HEAD)"

if [[ -n "$want_rollback" ]]; then
    # Zurueckdrehen: der Stand muss lokal vorhanden sein, sonst Abbruch vor jeder Aenderung.
    if ! target="$(git_as_checkout_owner rev-parse --verify --quiet "$want_rollback^{commit}")"         || ! git_as_checkout_owner cat-file -e "$target^{commit}"; then
        echo "Der Stand $want_rollback ist nicht vorhanden; Zurueckdrehen abgebrochen." >&2
        exit 1
    fi
    git_as_checkout_owner reset --hard "$target"
    echo "Zurueckgedreht auf $target."
elif (( finish )) || [[ -n "$program_back" ]]; then
    # Einsetzen der vorher gebauten Dateien: Quelltext bleibt, wie er ist.
    target="$(git_as_checkout_owner rev-parse HEAD)"
    # Der Agent gibt den Commit des vorherigen --no-restart-Laufs mit (PDH_FINISH_COMMIT): abgeschlossen wird nur genau dieser
    # Stand. Ein aelterer Agent (erstes Update nach dem Wechsel) kennt die Variable nicht - dann gilt nur die Pruefung unten.
    if [[ -n "${PDH_FINISH_COMMIT:-}" ]]; then
        if [[ ! "$PDH_FINISH_COMMIT" =~ ^[0-9a-f]{7,40}$ ]] \
            || ! expect_full="$(git_as_checkout_owner rev-parse --verify --quiet "$PDH_FINISH_COMMIT^{commit}")" \
            || [[ "$expect_full" != "$target" ]]; then
            echo "Abbruch, nichts geaendert: Abschluss nicht moeglich: der Quelltext steht auf $target, erwartet wurde der vorab gebaute Stand ${PDH_FINISH_COMMIT}." >&2
            exit 1
        fi
    fi
else
    current="$(git_as_checkout_owner rev-parse HEAD)"
    target=""
    # Bau nach einer Unterbrechung wiederholt: Der Quelltext steht schon auf dem Ziel, das Netz braucht es dafuer nicht.
    if [[ -n "$want_commit" && "$(git_as_checkout_owner rev-parse --verify --quiet "$want_commit^{commit}" || true)" == "$current" ]]; then
        target="$current"
    else
        git_as_checkout_owner fetch --prune origin "$branch"
        target="$(git_as_checkout_owner rev-parse "FETCH_HEAD^{commit}")"
        # Immer pruefen, auch wenn der Quelltext schon auf der Spitze steht: nie still einen anderen Stand als den verlangten.
        if [[ -n "$want_commit" ]]; then
            # Ziel muss im Update-Zweig liegen (Pruefung vor jeder Aenderung).
            if ! want_full="$(git_as_checkout_owner rev-parse --verify --quiet "$want_commit^{commit}")"             || ! git_as_checkout_owner merge-base --is-ancestor "$want_full" FETCH_HEAD; then
                echo "Ziel nicht im Update-Zweig ($branch): $want_commit; nichts geaendert." >&2
                exit 1
            fi
            target="$want_full"
            # Nur vorwärts: der installierte Stand muss Vorfahre des Ziels sein –
            # sonst endete das Vorspulen still ohne Änderung (älteres Ziel).
            if [[ "$current" != "$target" ]] && ! git_as_checkout_owner merge-base --is-ancestor "$current" "$target"; then
                echo "Ziel $want_commit ist nicht neuer als der installierte Stand $current; nichts geaendert." >&2
                exit 1
            fi
        fi
    fi
    if [[ "$current" == "$target" ]]; then
        echo "Source is already at $target; verifying/rebuilding the runtime."
    else
        if ! git_as_checkout_owner merge --ff-only "$target"; then
            echo "The local branch cannot be fast-forwarded; refusing to overwrite it." >&2
            exit 1
        fi
    fi
fi

if [[ "$mode" == "docker" ]]; then
    env_file="$repo_dir/.env.docker"
    # Grafana (Statistik, ab 0.50): fehlende Passwoerter einmalig erzeugen
    for grafana_key in PDH_GRAFANA_ADMIN_PASSWORD PDH_GRAFANA_DB_PASSWORD; do
        if [[ -f "$env_file" ]] && ! grep -q "^${grafana_key}=." "$env_file"; then
            grafana_value="$(head -c 24 /dev/urandom | od -An -tx1 | tr -d ' \n')"
            sed -i "/^${grafana_key}=/d" "$env_file"
            printf '\n%s=%s\n' "$grafana_key" "$grafana_value" >> "$env_file"
            echo "Generated ${grafana_key} in .env.docker."
        fi
    done
    compose=(docker compose --project-name "$project_name" --env-file "$env_file" --project-directory "$repo_dir" -f "$repo_dir/compose.yaml")
    "${compose[@]}" build --build-arg "PDH_BUILD_COMMIT=$target" app updater
    # Docker-Netz (ab 0.72.1 fest, PDH_DOCKER_SUBNET): liegt das vorhandene Netz
    # woanders, alle Dienste herunterfahren, damit Compose es neu anlegt, und die
    # Datenbank zuerst wieder starten (--no-deps unten startet sie nicht).
    # Laeuft im Container pdh-update-job, nicht im Projektnetz.
    want_subnet="$(grep '^PDH_DOCKER_SUBNET=' "$env_file" 2>/dev/null | tail -n 1 | cut -d= -f2- || true)"
    want_subnet="${want_subnet:-172.31.254.0/24}"
    network_id="$(docker network ls -q --filter "label=com.docker.compose.project=$project_name" --filter "label=com.docker.compose.network=default" | head -n 1)"
    if [[ -n "$network_id" ]]; then
        have_subnet="$(docker network inspect "$network_id" --format '{{range .IPAM.Config}}{{.Subnet}} {{end}}')"
        if [[ " $have_subnet " != *" $want_subnet "* ]]; then
            echo "Docker-Netz wird von ${have_subnet% } auf $want_subnet umgestellt (Dienste starten neu)."
            "${compose[@]}" down
            "${compose[@]}" up -d db
        fi
    fi
    "${compose[@]}" up -d --no-deps app updater
    # Grafana separat: ein Fehler (z. B. Image nicht ladbar) darf das Update nicht abbrechen
    "${compose[@]}" up -d --no-deps grafana || echo "Grafana konnte nicht gestartet werden (Statistik) - Update trotzdem fertig." >&2
    # code-server (/code/) ebenso separat
    { "${compose[@]}" build codeserver && "${compose[@]}" up -d --no-deps codeserver; } || echo "code-server konnte nicht gestartet werden (/code/) - Update trotzdem fertig." >&2
else
    # Pfade (fuer Tests ueberschreibbar)
    pdh_ha_bin="${PDH_HA_BIN:-/usr/local/bin/pdh-ha}"
    agent_bin="${PDH_AGENT_BIN:-/usr/local/bin/pdh-update-agent}"
    bin_dir="$repo_dir/bin"
    # Als root gehoert bin/ dem Checkout-Besitzer: dort schreibt root nie selbst (Symlink-Angriff).
    as_checkout_owner mkdir -p "$bin_dir"
    # Ablage der Dateien, die root selbst einsetzt (Update-Agent, pdh-ha) und des Bau-Stands: als root ein Ordner, in dem nur
    # root schreiben kann (/var/lib/pdh-build/stage) - der Dienstbenutzer kann dort nichts austauschen. Ohne root (Tests,
    # Entwicklung) ist es bin/ wie frueher; PDH_STAGE_DIR gilt nur ohne root.
    if (( EUID == 0 )); then
        stage_dir=/var/lib/pdh-build/stage
        if [[ -L /var/lib/pdh-build || -L "$stage_dir" ]]; then
            echo "FEHLER: /var/lib/pdh-build ist ein symbolischer Link - Abbruch." >&2
            exit 1
        fi
        install -d -m 0755 -o root -g root /var/lib/pdh-build "$stage_dir"
        reset_root_go_env
    else
        stage_dir="${PDH_STAGE_DIR:-$bin_dir}"
        mkdir -p "$stage_dir"
    fi
    # Was laeuft, was liegt bereit? Alles in der Ablage, massgeblich sind Pruefsummen, nicht Dateinamen:
    #   programm.neu       das gebaute Programm; bin/pdh.neu ist nur die Kopie zum Umbenennen
    #   programm.rueckweg  das bisherige Programm (Einzelserver), dazu .rueckweg "<commit> <sha256>"
    #   programm.vorwaerts das beim Zuruecksetzen verdraengte neue Programm, dazu .vorwaerts (wie .rueckweg)
    #   .bereit            fertig gebaut, noch nicht (ganz) eingesetzt; faellt erst am Ende des Abschlusses
    #   .eingesetzt        "<commit> <sha256>" von bin/pdh: das Programm ist eingesetzt
    #   .built-commit      Stand vollstaendig eingesetzt, samt Neustart der Dienste (auch von aelteren Skripten geschrieben)
    # Diese Dateien liest auch der Update-Agent (cmd/update-agent/stage.go).
    # Auf den Datentraeger schreiben. Als root zaehlt ein Fehler; ohne root (Tests, Entwicklung) bleibt es beim Versuch.
    durable() { sync "$@" 2>/dev/null || (( EUID != 0 )); }
    durable_owner() { as_checkout_owner sync "$@" 2>/dev/null || (( EUID != 0 )); }
    file_sum() { if [[ -f "$1" ]]; then sha256sum < "$1" | cut -d' ' -f1; fi; }
    # Dateien in bin/ oeffnet nur der Checkout-Besitzer, nie root: Er koennte sie gegen einen Link oder eine Pipe tauschen.
    owner_read() { as_checkout_owner timeout 300 sh -c '[ -f "$1" ] && exec cat < "$1"' _ "$1"; }
    prog_sum() { if [[ -f "$bin_dir/$1" ]]; then owner_read "$bin_dir/$1" 2>/dev/null | sha256sum | cut -d' ' -f1 || true; fi; }
    ready_value() { sed -n "s/^$1=//p" "$stage_dir/.bereit" 2>/dev/null | head -n 1 || true; }
    write_stage() { # atomar und dauerhaft: nach einem Stromausfall gilt der alte oder der neue Vermerk
        printf '%s\n' "$2" > "$stage_dir/$1.tmp" && durable "$stage_dir/$1.tmp" \
            && mv -f "$stage_dir/$1.tmp" "$stage_dir/$1" && durable "$stage_dir"
    }
    # Commit, zu dem bin/pdh gehoert; leer = unbekannt.
    installed_commit() {
        local sum commit="" known=""
        sum="$(prog_sum pdh)"
        [[ -n "$sum" ]] || return 0
        read -r commit known < <(cat "$stage_dir/.eingesetzt" 2>/dev/null) || true
        if [[ "$known" == "$sum" ]]; then
            printf '%s' "$commit"
        elif [[ "$(ready_value pdh_neu)" == "$sum" ]]; then
            ready_value commit
        fi
    }
    # Geschuetzte Kopie $1 mit Pruefsumme $2 nach bin/pdh.neu legen (als Besitzer) und nachpruefen.
    put_program() {
        as_checkout_owner rm -f "$bin_dir/pdh.neu" \
            && as_checkout_owner sh -c 'umask 022 && cat > "$1" && chmod 0755 "$1"' _ "$bin_dir/pdh.neu" < "$1" \
            && durable_owner "$bin_dir/pdh.neu" && [[ "$(prog_sum pdh.neu)" == "$2" ]]
    }
    use_program() { # bin/pdh.neu wird bin/pdh
        as_checkout_owner mv -f "$bin_dir/pdh.neu" "$bin_dir/pdh" || return 1
        durable_owner "$bin_dir" || echo "WARNUNG: $bin_dir liess sich nicht auf den Datentraeger schreiben." >&2
    }
    # bin/pdh (Commit $1) in die Ablage: fuer den Rueckweg, mit $2=vorwaerts das beim Zuruecksetzen verdraengte.
    keep_running() {
        local sum kept known slot="${2:-rueckweg}"
        sum="$(prog_sum pdh)"
        read -r kept known < <(cat "$stage_dir/.$slot" 2>/dev/null) || true
        [[ "${kept:-}" != "$1" || "${known:-}" != "$sum" || "$(file_sum "$stage_dir/programm.$slot")" != "$sum" ]] || return 0
        rm -f "$stage_dir/.$slot"
        owner_read "$bin_dir/pdh" > "$stage_dir/programm.$slot" && durable "$stage_dir/programm.$slot" \
            && [[ -n "$sum" && "$(file_sum "$stage_dir/programm.$slot")" == "$sum" ]] && write_stage ".$slot" "$1 $sum"
    }
    # Aufgehobenes Programm in Ablage $1, unveraendert: gibt "<commit> <sha256>" aus.
    kept_in() {
        local commit="" sum=""
        read -r commit sum < <(cat "$stage_dir/.$1" 2>/dev/null) || true
        if [[ -n "$commit" && -n "$sum" && "$(file_sum "$stage_dir/programm.$1")" == "$sum" ]]; then printf '%s %s' "$commit" "$sum"; fi
    }
    # Bereitgelegtes verwerfen; bin/pdh bleibt, wie es ist.
    discard_staged() {
        rm -f "$stage_dir/.bereit" "$stage_dir/programm.neu" "$stage_dir/update-agent.neu" "$stage_dir/pdh-ha.neu"
        as_checkout_owner rm -f "$bin_dir/pdh.neu" "$bin_dir/update-agent.neu" "$bin_dir/pdh-data-client-linux-amd64.neu" \
            "$bin_dir/pdh-data-client-windows-amd64.exe.neu" "$bin_dir/pdh-bildschirmschoner.scr.neu"
    }
    # Zweiter Name fuer bin/pdh (braucht keinen Platz); kann das Dateisystem das nicht, eine Kopie.
    keep_program() {
        as_checkout_owner rm -f "$bin_dir/$1" \
            && { as_checkout_owner ln "$bin_dir/pdh" "$bin_dir/$1" 2>/dev/null || as_checkout_owner cp -p "$bin_dir/pdh" "$bin_dir/$1"; }
    }
    # bin/pdh.neu fuer das Einsetzen bereitstellen (vor der letzten Nachfrage, damit danach nur noch umbenannt wird).
    place_program() {
        local neu
        neu="$(ready_value pdh_neu)"
        [[ -n "$neu" ]] || return 1
        [[ "$(prog_sum pdh)" != "$neu" && "$(prog_sum pdh.neu)" != "$neu" ]] || return 0
        put_program "$stage_dir/programm.neu" "$neu"
    }
    # Bereitgelegtes einsetzen, bin/pdh zuerst. 1 = bin/pdh ist noch das bisherige Programm. Laeuft in if/||: set -e
    # wirkt hier nicht. Ein zweiter Aufruf nach einem Abbruch setzt den Rest ein.
    swap_in() {
        local neu running f
        neu="$(ready_value pdh_neu)"
        place_program || return 1
        if [[ -f "$stage_dir/update-agent.neu" ]]; then mv -f "$stage_dir/update-agent.neu" "$stage_dir/update-agent" || return 1; fi
        if [[ "$(prog_sum pdh)" != "$neu" ]]; then
            running="$(installed_commit)"
            if [[ -n "${PDH_UPDATE_GUARD_JOB:-}" ]]; then
                # Im Verbund: bisheriges Programm und Stand merken - scheitert der Neustart, kommt beides zurueck. Eine
                # vorhandene Sicherung bleibt (sie ist das wirklich gelaufene Programm). Beim Zurueckdrehen ohne Neustart ist
                # bin/pdh die verworfene Version: nichts sichern.
                if (( ${keep_backup:-1} )) && [[ -n "$running" && "$running" != "$target" && ! -s "$stage_dir/.previous-commit" ]]; then
                    { keep_program pdh.vorher && write_stage .previous-sum "$running $(prog_sum pdh.vorher)" && write_stage .previous-commit "$running"; } || {
                        echo "Sicherung des bisherigen Programms nicht moeglich." >&2
                        return 1
                    }
                fi
            elif (( finish )) && [[ -n "$running" && "$running" != "$target" ]]; then
                keep_running "$running" || {
                    echo "Das bisherige Programm liess sich nicht fuer den Rueckweg aufheben." >&2
                    return 1
                }
            fi
            use_program || return 1
        fi
        write_stage .eingesetzt "$target $neu" || true
        for f in pdh.neu:- update-agent.neu:update-agent pdh-data-client-linux-amd64.neu:pdh-data-client-linux-amd64 \
            pdh-data-client-windows-amd64.exe.neu:pdh-data-client-windows-amd64.exe; do
            [[ -f "$bin_dir/${f%%:*}" ]] || continue
            if [[ "${f##*:}" == "-" ]]; then
                as_checkout_owner rm -f "$bin_dir/${f%%:*}" || true
            else
                as_checkout_owner mv -f "$bin_dir/${f%%:*}" "$bin_dir/${f##*:}" \
                    || echo "WARNUNG: ${f##*:} konnte nicht eingesetzt werden - bleibt auf dem bisherigen Stand." >&2
            fi
        done
        schoner_sha="$(ready_value schoner)"
        if [[ -n "$schoner_sha" && ! -f "$bin_dir/pdh-bildschirmschoner.scr.neu" && "$(prog_sum pdh-bildschirmschoner.scr)" == "$schoner_sha" ]]; then
            # Unterbrochen zwischen Umbenennen und Festhalten: nachholen.
            schoner_record "$schoner_sha" "$target" "$(cd "$bin_dir" && pwd -P)/pdh-bildschirmschoner.scr"
        elif [[ -n "$schoner_sha" && -f "$bin_dir/pdh-bildschirmschoner.scr.neu" ]]; then
            if as_checkout_owner mv -f "$bin_dir/pdh-bildschirmschoner.scr.neu" "$bin_dir/pdh-bildschirmschoner.scr"; then
                schoner_record "$schoner_sha" "$target" "$(cd "$bin_dir" && pwd -P)/pdh-bildschirmschoner.scr"
            else
                echo "WARNUNG: Der Bildschirmschoner fuer Windows konnte nicht eingesetzt werden - er bleibt auf dem bisherigen Stand." >&2
            fi
        fi
        return 0
    }
    # Alles eingesetzt, Dienste neu gestartet: erst jetzt gilt der Stand als vollstaendig.
    mark_installed() {
        rm -f "$stage_dir/.bereit" "$stage_dir/programm.neu" || true
        write_stage .built-commit "$target" || echo "WARNUNG: Der Stand $target konnte nicht vermerkt werden (Datentraeger voll?)." >&2
        # Anzeige fuer den Dienstbenutzer (maßgeblich ist die Datei in $stage_dir)
        if [[ "$stage_dir" != "$bin_dir" ]]; then
            as_checkout_owner sh -c 'printf "%s\n" "$2" > "$1"' _ "$bin_dir/.built-commit" "$target" || true
        fi
    }
    if [[ -n "$program_back" ]]; then
        # Der Agent ruft das unter der Startsperre auf, unmittelbar vor dem Tausch der Datenbanken - und noch einmal mit dem
        # anderen Stand, wenn der Tausch nicht gelingt.
        back_slot="" back_commit="" back_sum="" running_kept=0
        running_sum="$(prog_sum pdh)"
        for slot in rueckweg vorwaerts; do
            read -r kept_commit kept_sum < <(kept_in "$slot"; echo) || true
            [[ -n "${kept_sum:-}" ]] || continue
            if [[ -z "$back_slot" && "$kept_commit" == "$program_back" ]]; then back_slot="$slot" back_commit="$kept_commit" back_sum="$kept_sum"; fi
            if [[ "$kept_sum" == "$running_sum" ]]; then running_kept=1; fi
        done
        if [[ -z "$back_slot" ]]; then
            echo "Abbruch, nichts geaendert: Das Programm zu $program_back ist nicht (unveraendert) aufgehoben." >&2
            exit 1
        fi
        if [[ "$running_sum" != "$back_sum" ]]; then
            # Erst das verdraengte Programm aufheben: Nur so geht es auch wieder vorwaerts.
            if [[ -n "$running_sum" ]] && (( ! running_kept )); then
                running_slot=vorwaerts
                [[ "$back_slot" == rueckweg ]] || running_slot=rueckweg
                running_commit="$(installed_commit)"
                if [[ -z "$running_commit" ]] || ! keep_running "$running_commit" "$running_slot"; then
                    echo "Abbruch, nichts geaendert: Das jetzige Programm in $bin_dir liess sich nicht aufheben (unbekannter Stand oder Datentraeger voll)." >&2
                    exit 1
                fi
            fi
            put_program "$stage_dir/programm.$back_slot" "$back_sum" && use_program || {
                echo "Abbruch, nichts geaendert: Das aufgehobene Programm liess sich nicht einsetzen." >&2
                exit 1
            }
        fi
        # .built-commit faellt: Erst der volle Lauf (--rollback) stellt den alten Stand ganz her.
        rm -f "$stage_dir/.bereit" "$stage_dir/.built-commit"
        write_stage .eingesetzt "$back_commit $back_sum"
        echo "Programm eingesetzt: $back_commit."
        exit 0
    fi
    build_tmp=""
    schoner_tmp=""
    building=0
    # Abgebrochener Bau: halbe Dateien weg (Platz), das laufende Programm ist unberuehrt.
    trap 'rm -rf "${build_tmp:-}" "${schoner_tmp:-}"; (( ! building )) || discard_staged' EXIT
    # Skripte, die root ausfuehrt (pdh-ha, ESPHome, pdh-os-update): als root aus dem Ziel-Commit in einen Ordner, der nur root
    # gehoert - nicht aus dem Arbeitsordner des Dienstbenutzers. Ohne root (Tests, Entwicklung) bleibt es der Arbeitsordner.
    scripts_dir="$repo_dir/scripts"
    if (( EUID == 0 )); then
        trust_dir=/var/lib/pdh-build/trusted
        if [[ -L "$trust_dir" ]]; then
            echo "FEHLER: $trust_dir ist ein symbolischer Link - Abbruch." >&2
            exit 1
        fi
        rm -rf "$trust_dir"
        install -d -m 0755 -o root -g root "$trust_dir"
        archive_target "$trust_dir" scripts
        scripts_dir="$trust_dir/scripts"
    fi
    # Bereitgelegtes verwerfen und den Quelltext auf den Stand des laufenden Programms stellen. 1 = Quelltext nicht umgestellt.
    drop_staged() {
        local back="$previous"
        (( ! finish )) || back="$(ready_value vorher)"
        discard_staged
        [[ -n "$back" ]] || return 1
        [[ "$back" != "$target" ]] || return 0
        git_as_checkout_owner reset --hard "$back" && return 0
        echo "WARNUNG: Quelltext nicht auf $back zurueckgestellt." >&2
        return 1
    }
    staged=0
    ha_done=0
    if (( finish )) && [[ "$(cat "$stage_dir/.built-commit" 2>/dev/null || true)" != "$target" && "$(ready_value commit)" == "$target" ]]; then
        staged=1
    fi
    if (( finish )); then
        # Uebergang: Wurde mit dem alten Skript gebaut (--no-restart; es kennt die root-eigene Ablage nicht und hat nur nach
        # bin/ gebaut), fehlt hier der Bau-Stand. Der Update-Agent (und pdh-ha) wird dann einmal aus dem Ziel-Commit nach
        # $stage_dir gebaut; pdh selbst laeuft als Dienstbenutzer und wird weiter aus bin/ genommen.
        if (( ! staged )) && [[ "$stage_dir" != "$bin_dir" && "$(cat "$stage_dir/.built-commit" 2>/dev/null || true)" != "$target" \
            && "$(cat "$bin_dir/.built-commit" 2>/dev/null || true)" == "$target" && -x "$bin_dir/pdh" ]]; then
            echo "Uebergang: Bau des alten Skripts erkannt - Update-Agent wird einmal aus $target in die root-eigene Ablage gebaut."
            rm -f "$stage_dir/.built-commit" "$stage_dir/pdh-ha.neu" "$stage_dir/update-agent.neu"
            export GOTOOLCHAIN=auto
            if [[ -z "${GOPATH:-}" ]]; then export GOPATH=/var/cache/pdh-updater/go; fi
            mkdir -p "$GOPATH" 2>/dev/null || true
            build_tmp="$(mktemp -d /tmp/pdh-bau.XXXXXX)"
            mkdir "$build_tmp/src"
            archive_target "$build_tmp/src"
            (cd "$build_tmp/src" && go build -buildvcs=false -trimpath -ldflags="-s -w" -o "$build_tmp/update-agent" ./cmd/update-agent)
            install -m 0755 "$build_tmp/update-agent" "$stage_dir/update-agent.neu"
            mv -f "$stage_dir/update-agent.neu" "$stage_dir/update-agent"
            rm -rf "$build_tmp"
            build_tmp=""
            if [[ -x "$pdh_ha_bin" ]]; then
                PDH_BUILD_COMMIT="$target" bash "$scripts_dir/install-pdh-ha.sh" "$repo_dir" --build-only 9>&-
            fi
            printf '%s\n' "$target" > "$stage_dir/.built-commit"
        fi
        # Vorab gebaute Dateien pruefen, bevor irgendein Dienst angefasst wird.
        if (( staged )); then
            staged_sum="$(ready_value pdh_neu)"
            if [[ -z "$staged_sum" ]] || [[ "$(file_sum "$stage_dir/programm.neu")" != "$staged_sum" && "$(prog_sum pdh)" != "$staged_sum" ]]; then
                echo "Abbruch, nichts geaendert: Abschluss nicht moeglich: das bereitgelegte Programm fehlt oder ist beschaedigt (erneut mit --no-restart bauen)." >&2
                exit 1
            fi
            if [[ ! -x "$stage_dir/update-agent.neu" && ! -x "$stage_dir/update-agent" ]]; then
                echo "Abbruch, nichts geaendert: Abschluss nicht moeglich: der gebaute Update-Agent fehlt (erneut mit --no-restart bauen)." >&2
                exit 1
            fi
        elif [[ ! -x "$bin_dir/pdh" || ! -x "$stage_dir/update-agent" ]]; then
            echo "Abbruch, nichts geaendert: Abschluss nicht moeglich: bin/pdh oder der gebaute Update-Agent fehlt (erst mit --no-restart bauen)." >&2
            exit 1
        fi
        if (( staged )) && [[ -x "$pdh_ha_bin" && ! -e "$stage_dir/pdh-ha.neu" && "$(prog_sum pdh)" == "$staged_sum" ]]; then
            # Wiederholter Abschluss: pdh-ha ist schon eingesetzt (die Datei faellt dabei weg).
            ha_done=1
        elif [[ -x "$pdh_ha_bin" && ! -x "$stage_dir/pdh-ha.neu" ]]; then
            echo "Abbruch, nichts geaendert: Abschluss nicht moeglich: pdh-ha.neu fehlt (erst mit --no-restart bauen)." >&2
            exit 1
        fi
        built_commit="$(cat "$stage_dir/.built-commit" 2>/dev/null || true)"
        (( ! staged )) || built_commit="$target"
        if [[ "$built_commit" != "$target" ]]; then
            echo "Abbruch, nichts geaendert: Abschluss nicht moeglich: gebaut wurde ${built_commit:-unbekannt}, der Quelltext steht auf $target." >&2
            exit 1
        fi
    elif [[ -n "$want_rollback" ]] && (( no_restart )) && [[ "$(installed_commit)" == "$target" ]]; then
        # Zurueck auf den Stand, der noch in bin/ liegt (Abbruch vor dem Einsetzen): nichts zu bauen.
        # Der Vermerk kann fehlen (abgebrochen zwischen Umbenennen und Vermerk), dann steht der Stand nur in .bereit.
        write_stage .eingesetzt "$target $(prog_sum pdh)"
        discard_staged
        rm -f "$stage_dir/.built-commit" "$stage_dir/.previous-commit" "$stage_dir/.previous-sum" "$stage_dir/.rueckweg" "$stage_dir/programm.rueckweg" \
            "$stage_dir/.vorwaerts" "$stage_dir/programm.vorwaerts"
        as_checkout_owner rm -f "$bin_dir/.built-commit" "$bin_dir/pdh.vorher"
        echo "Bereitgelegte Dateien verworfen; das Programm ist unveraendert."
        echo "Updated to $target."
        exit 0
    else
        # Go: Das Projekt braucht die Go-Version aus go.mod (derzeit 1.27, wegen tailscale.com und des
        # Anthropic-SDK). Aeltere Installationen ab Go 1.21 (z. B. Ubuntu 24.04 mit 1.22)
        # laden die passende Version beim Bauen selbst nach (GOTOOLCHAIN=auto).
        export GOTOOLCHAIN=auto
        # Der Update-Agent (systemd) laeuft ohne HOME und GOPATH; ohne sie scheitert das
        # Nachladen der Toolchain ("missing $GOPATH: HOME is not set").
        if [[ -z "${HOME:-}" ]]; then
            HOME="$(getent passwd "$(id -un)" 2>/dev/null | cut -d: -f6 || true)"
            [[ -n "$HOME" ]] || HOME=/root
            export HOME
        fi
        if [[ -z "${GOPATH:-}" ]]; then
            export GOPATH=/var/cache/pdh-updater/go
        fi
        mkdir -p "$GOPATH" 2>/dev/null || true
        # Auch fuer den Update-Agenten selbst (wirkt nach dessen naechstem Neustart).
        # Nie als root in die .env schreiben (der Dienstbenutzer koennte sie durch einen Link ersetzen): nur mit seinen
        # Rechten, und nicht, wenn der Agent schon seine eigene Datei /etc/pdh/update-agent.env hat (mit GOPATH in der Unit).
        if [[ -f "$repo_dir/.env" && ! -L "$repo_dir/.env" ]] && ! agent_unit_has_own_env && ! grep -qE '^[[:space:]]*GOPATH=' "$repo_dir/.env"; then
            as_checkout_owner sh -c '{ [ -z "$(tail -c1 "$1")" ] || echo; echo "GOPATH=/var/cache/pdh-updater/go"; } >> "$1"' _ "$repo_dir/.env" 2>/dev/null || true
        fi
        go_err=""
        if ! go_ver="$(go env GOVERSION 2>&1)"; then
            go_err="$go_ver"; go_ver=""
        fi
        go_minor="$(printf '%s\n' "$go_ver" | sed -nE 's/^go1\.([0-9]+).*/\1/p')"
        if [[ -z "$go_minor" || "$go_minor" -lt 21 ]]; then
            if [[ -n "$go_err" ]]; then
                echo "Go-Pruefung fehlgeschlagen (go env GOVERSION), Meldung von Go:" >&2
                printf '%s\n' "$go_err" | tail -n 5 >&2
            fi
            echo "Go ${go_ver:-?} ist zu alt oder nicht nutzbar: noetig ist mindestens Go 1.21 (laedt dann Go 1.27 selbst nach). Bitte Go pruefen bzw. aktualisieren." >&2
            exit 1
        fi
        # Welches Programm laeuft? Solange es noch nicht vermerkt ist, gilt der Quelltext vor diesem Lauf. Nach einem
        # abgebrochenen Bau steht der Quelltext schon neu - dann zaehlt nur der Vermerk.
        running_commit="$(installed_commit)"
        if [[ -z "$running_commit" && "$previous" != "$target" && -f "$bin_dir/pdh" ]]; then
            running_commit="$previous"
            write_stage .eingesetzt "$previous $(prog_sum pdh)"
        fi
        # Alles unter .neu-Namen bauen und erst unmittelbar vor dem Neustart umbenennen (swap_in): scheitert ein Bau oder
        # startet das PDH vorher neu, laeuft die bisherige Version.
        building=1
        as_checkout_owner rm -f "$bin_dir/.built-commit" "$bin_dir/pdh.neu" "$bin_dir/update-agent.neu" \
            "$bin_dir/pdh-data-client-linux-amd64.neu" "$bin_dir/pdh-data-client-windows-amd64.exe.neu" \
            "$bin_dir/pdh-bildschirmschoner.scr.neu"
        rm -f "$stage_dir/.bereit" "$stage_dir/programm.neu" "$stage_dir/.rueckweg" "$stage_dir/programm.rueckweg" "$stage_dir/.vorwaerts" "$stage_dir/programm.vorwaerts" \
            "$stage_dir/.built-commit" "$stage_dir/pdh-ha.neu" "$stage_dir/update-agent.neu"
        # Gleicher Stand noch einmal: eine vorhandene Sicherung bleibt (das ist das wirklich laufende Programm).
        # Zurueckdrehen nur gebaut: bin/pdh ist die verworfene Version - nichts sichern, alte Sicherung verwerfen.
        keep_backup=1
        [[ -z "$want_rollback" ]] || (( ! no_restart )) || keep_backup=0
        if [[ "$previous" != "$target" ]] || (( ! keep_backup )); then
            rm -f "$stage_dir/.previous-commit" "$stage_dir/.previous-sum"
            as_checkout_owner rm -f "$bin_dir/pdh.vorher"
        fi
        # Gebaut wird NIE im Arbeitsordner (den der Dienstbenutzer aendern kann, solange root baut), sondern aus
        # "git archive <commit>" in einem Ordner, der nur dem Update gehoert (mktemp -d, 0700). Ergebnisse fuer root
        # (Update-Agent) bleiben in $stage_dir; was der Dienstbenutzer braucht (pdh, Daten-Clients), schreibt er selbst
        # (as_checkout_owner), nie root in bin/.
        build_tmp="$(mktemp -d /tmp/pdh-bau.XXXXXX)"
        mkdir "$build_tmp/src" "$build_tmp/out"
        archive_target "$build_tmp/src"
        (cd "$build_tmp/src" && go build -buildvcs=false -trimpath -ldflags="-s -w -X main.buildCommit=$target" -o "$build_tmp/out/pdh" ./cmd/server)
        (cd "$build_tmp/src" && go build -buildvcs=false -trimpath -ldflags="-s -w" -o "$build_tmp/out/update-agent" ./cmd/update-agent)
        # Daten-Client fuer Kunden (Linux und Windows), mit Versionsnummer aus VERSION
        ver="$(tr -d '[:space:]' < "$build_tmp/src/VERSION")"
        # Ein Fehler hier darf das PDH-Update nicht stoppen: dann gibt es nur keinen neuen Daten-Client.
        clients_ok=1
        {
            (cd "$build_tmp/src" && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -buildvcs=false -trimpath -ldflags="-s -w -X main.version=$ver" -o "$build_tmp/out/pdh-data-client-linux-amd64" ./cmd/pdh-data-client) &&
            (cd "$build_tmp/src" && CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -buildvcs=false -trimpath -ldflags="-s -w -X main.version=$ver" -o "$build_tmp/out/pdh-data-client-windows-amd64.exe" ./cmd/pdh-data-client)
        } || { clients_ok=0; echo "WARNUNG: Der Daten-Client konnte nicht gebaut werden (Go-Bau fehlgeschlagen) - das PDH wird trotzdem aktualisiert, der Daten-Client bleibt auf dem bisherigen Stand." >&2; }
        # Ergebnisse an ihren Platz: der Update-Agent (laeuft als root) bleibt in root-eigener Ablage, der Rest geht mit den
        # Rechten des Checkout-Besitzers nach bin/.
        install -m 0755 "$build_tmp/out/update-agent" "$stage_dir/update-agent.neu"
        install -m 0755 "$build_tmp/out/pdh" "$stage_dir/programm.neu"
        put_program "$stage_dir/programm.neu" "$(file_sum "$stage_dir/programm.neu")"
        if [[ "$stage_dir" != "$bin_dir" ]]; then
            as_checkout_owner sh -c 'umask 022 && cat > "$1" && chmod 0755 "$1"' _ "$bin_dir/update-agent.neu" < "$build_tmp/out/update-agent"
        fi
        if (( clients_ok )); then
            as_checkout_owner sh -c 'umask 022 && cat > "$1" && chmod 0755 "$1"' _ "$bin_dir/pdh-data-client-linux-amd64.neu" < "$build_tmp/out/pdh-data-client-linux-amd64"
            as_checkout_owner sh -c 'umask 022 && cat > "$1" && chmod 0755 "$1"' _ "$bin_dir/pdh-data-client-windows-amd64.exe.neu" < "$build_tmp/out/pdh-data-client-windows-amd64.exe"
        fi
        rm -rf "$build_tmp"
        # Bildschirmschoner fuer Windows (.scr): eigener Schalter, damit ein Fehler hier den Daten-Client nicht verwirft.
        # Ausgeliefert wird nur der Bau ohne Laborschalter. Signiert wird spaeter vom PDH selbst (Code-Signatur) - aber
        # nur genau dieser Bau: Der Quelltext kommt per git archive genau aus dem Commit $target (nicht aus dem
        # Arbeitsordner, den der Dienstbenutzer aendern kann) in einen Ordner, der nur dem Update gehoert (fester Ort
        # unter /tmp mit Sticky-Bit, nicht $TMPDIR); dort wird gebaut und der SHA-256 bestimmt. In bin/ schreibt nur
        # der Checkout-Besitzer (as_checkout_owner). Nach dem Einsetzen wird alles mit Commit und Pfad festgehalten.
        schoner_ok=1
        schoner_sha=""
        schoner_tmp="$(mktemp -d /tmp/pdh-schoner-bau.XXXXXX)"
        if mkdir "$schoner_tmp/src" \
            && archive_target "$schoner_tmp/src" \
            && (cd "$schoner_tmp/src" && CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -buildvcs=false -trimpath -ldflags="-s -w -H windowsgui" -o "$schoner_tmp/pdh-bildschirmschoner.scr" ./cmd/pdh-schoner) \
            && schoner_sha="$(sha256sum "$schoner_tmp/pdh-bildschirmschoner.scr" | cut -d' ' -f1)" \
            && as_checkout_owner rm -f "$bin_dir/pdh-bildschirmschoner.scr.neu" \
            && as_checkout_owner sh -c 'umask 022 && cat > "$1"' _ "$bin_dir/pdh-bildschirmschoner.scr.neu" < "$schoner_tmp/pdh-bildschirmschoner.scr"; then
            :
        else
            schoner_ok=0; echo "WARNUNG: Der Bildschirmschoner fuer Windows konnte nicht gebaut werden (Go-Bau fehlgeschlagen) - das PDH wird trotzdem aktualisiert, der Bildschirmschoner bleibt auf dem bisherigen Stand." >&2
        fi
        rm -rf "$schoner_tmp"
        # pdh-ha mit bauen (nach bin/pdh-ha.neu), solange noch nichts neu gestartet wird
        if (( no_restart )) && [[ -x "$pdh_ha_bin" ]]; then
            PDH_BUILD_COMMIT="$target" bash "$scripts_dir/install-pdh-ha.sh" "$repo_dir" --build-only 9>&-
        fi
        # Im Verbund auch pdh-ha vorab bauen: zwischen Nachfrage und Neustart soll kein langer Bau liegen.
        if (( ! no_restart )) && [[ -n "${PDH_UPDATE_GUARD_JOB:-}" && -x "$pdh_ha_bin" ]]; then
            if PDH_BUILD_COMMIT="$target" bash "$scripts_dir/install-pdh-ha.sh" "$repo_dir" --build-only 9>&-; then
                ha_prebuilt=1
            else
                echo "WARNING: pdh-ha konnte nicht vorab gebaut werden – siehe Ausgabe oben" >&2
            fi
        fi
        # Der Bau hat gedauert: unmittelbar vor dem Einsetzen noch einmal fragen. Sonst zurueck auf den bisherigen Stand.
        if ! install_guard; then
            drop_staged || true
            building=0
            guard_refuse
        fi
        # Bereit: erst die Dateien auf den Datentraeger, dann der Vermerk. Ab hier uebersteht der Bau auch einen Stromausfall.
        (( schoner_ok )) || { schoner_sha=""; as_checkout_owner rm -f "$bin_dir/pdh-bildschirmschoner.scr.neu"; }
        durable "$stage_dir/programm.neu" "$stage_dir/update-agent.neu" "$stage_dir"
        durable_owner "$bin_dir"
        # Das bisherige Programm schon jetzt aufheben: Reicht der Platz nicht, scheitert das Update vor der Sperre.
        if (( no_restart )) && [[ -z "${PDH_UPDATE_GUARD_JOB:-}$want_rollback" && -n "$running_commit" && "$running_commit" != "$target" ]]; then
            keep_running "$running_commit" || {
                echo "Das bisherige Programm liess sich nicht fuer den Rueckweg aufheben (Datentraeger voll?)." >&2
                exit 1
            }
        fi
        write_stage .bereit "commit=$target
vorher=$running_commit
pdh_alt=$(prog_sum pdh)
pdh_neu=$(file_sum "$stage_dir/programm.neu")
schoner=$schoner_sha"
        building=0
    fi
    if (( no_restart )); then
        if [[ -n "$want_rollback" ]]; then
            # Zurueckdrehen: in bin/ liegt die verworfene Version - den alten Stand gleich einsetzen.
            swap_in || { echo "Abbruch: Der alte Stand $target konnte nicht eingesetzt werden." >&2; exit 1; }
            mark_installed
        fi
        # Nur gebaut: pdh, pdh-ha und Agent bleiben unberuehrt (spaeter --finish).
        echo "Gebaut, keine Dienste neu gestartet."
        echo "Updated to $target."
        exit 0
    fi
    # Neustart abgelehnt oder gescheitert: bisheriges Programm und Quelltext zurueck. 1 = keine Sicherung vorhanden,
    # 2 = Zurueckspielen gescheitert (die Sicherung bleibt). Laeuft in if/||, set -e wirkt hier nicht.
    restore_previous() {
        [[ -n "${PDH_UPDATE_GUARD_JOB:-}" && -s "$stage_dir/.previous-commit" && -f "$bin_dir/pdh.vorher" ]] || return 1
        local back kept=""
        back="$(cat "$stage_dir/.previous-commit")" || return 2
        # Nur das wirklich gesicherte Programm (aeltere Skripte haben keine Pruefsumme vermerkt).
        kept="$(cat "$stage_dir/.previous-sum" 2>/dev/null)" || true
        [[ "${kept%% *}" != "$back" || "${kept##* }" == "$(prog_sum pdh.vorher)" ]] || return 2
        # Kopieren statt verschieben: scheitert ein spaeterer Schritt, ist die Sicherung noch da.
        { as_checkout_owner cp -p "$bin_dir/pdh.vorher" "$bin_dir/pdh.neu" \
            && as_checkout_owner mv -f "$bin_dir/pdh.neu" "$bin_dir/pdh" \
            && git_as_checkout_owner reset --hard "$back" \
            && write_stage .eingesetzt "$back $(prog_sum pdh)" \
            && discard_staged \
            && rm -f "$stage_dir/.built-commit" \
            && as_checkout_owner rm -f "$bin_dir/.built-commit"; } || return 2
        # Die Sicherung faellt nur zusammen mit ihrer Merkdatei.
        if rm -f "$stage_dir/.previous-commit" "$stage_dir/.previous-sum"; then
            as_checkout_owner rm -f "$bin_dir/pdh.vorher" || true
        fi
    }
    restore_failed() {
        echo "ACHTUNG: Zurueckspielen gescheitert. Die Sicherung liegt in $bin_dir/pdh.vorher, ihr Stand in $stage_dir/.previous-commit." >&2
        echo "Naechster Schritt: Programm und Quelltext auf diesem Server pruefen, bevor pdh neu gestartet wird." >&2
    }
    # Zuerst die Anwendung neu starten: ein nicht ersetzbares Agent-Binary
    # (z.B. aeltere systemd-Unit ohne /usr/local/bin in ReadWritePaths oder
    # schreibgeschuetztes Dateisystem) darf das Update nicht halb fertig
    # abbrechen. Im Datenbank-Spiegel läuft pdh am aktiven Server und am
    # passiven als Spiegel (nur lesend) – pdh-ha should-run-pdh: Exit 1 =
    # passiver Server ohne laufenden Datenbank-Spiegel, nicht starten; ältere
    # pdh-ha ohne den Befehl = wie bisher starten.
    # Port 514 für Geräte-Meldungen (Syslog): Zusatzdatei zum Dienst pdh, vor dessen Neustart. Außerhalb der
    # Agent-Sandbox (ProtectSystem=full). Ein Fehler ist nur eine Warnung – dann geht nur ein Port ab 1024.
    unit_dir="${PDH_SYSTEMD_DIR:-/etc/systemd/system}"
    if [[ -f "$unit_dir/pdh.service" && -f "$scripts_dir/pdh-syslog-port.sh" ]]; then
        if command -v systemd-run >/dev/null 2>&1; then
            systemd-run --wait --pipe --collect --quiet --unit=pdh-syslog-port-$(date +%s) bash "$scripts_dir/pdh-syslog-port.sh" "$unit_dir" \
                || echo "WARNING: Port 514 (Geräte-Meldungen) konnte nicht freigegeben werden – Update trotzdem fertig." >&2
        else
            bash "$scripts_dir/pdh-syslog-port.sh" "$unit_dir" \
                || echo "WARNING: Port 514 (Geräte-Meldungen) konnte nicht freigegeben werden – Update trotzdem fertig." >&2
        fi
    fi
    should_rc=0
    if [[ -x "$pdh_ha_bin" ]]; then
        "$pdh_ha_bin" should-run-pdh >/dev/null 2>&1 || should_rc=$?
    fi
    # Unmittelbar vor dem Neustart erneut fragen; pdh-ha haelt die Uebernahme an, bis er durch ist. Zwischen dieser
    # Freigabe und dem Neustart steht nur das Einsetzen (Umbenennen; die Freigabe gilt hoechstens eine Minute).
    (( finish )) || staged=1
    # Gelingt die Kopie nicht (Datentraeger voll), hier abbrechen: die Freigabe soll nicht mit Kopieren vergehen.
    swap_refused() {
        echo "Abbruch: Die neue Version konnte nicht eingesetzt werden; es laeuft weiter das bisherige Programm." >&2
        # Der Agent des Einzelservers raeumt selbst auf (er sieht an .bereit, dass nichts eingesetzt ist).
        if [[ -n "${PDH_UPDATE_GUARD_JOB:-}" ]] || (( ! finish )); then drop_staged || true; fi
        exit 1
    }
    (( ! staged )) || place_program || swap_refused
    if ! install_guard --restart; then
        # Eine Sicherung gibt es nur, wenn die neue Version schon in bin/ liegt (vom alten Skript getauscht oder
        # abgebrochener Lauf). Sonst ist noch nichts eingesetzt.
        if (( staged )) && [[ ! -s "$stage_dir/.previous-commit" && "$(prog_sum pdh)" != "$(ready_value pdh_neu)" ]]; then
            if drop_staged; then guard_refuse; fi
            echo "Abbruch vor dem Neustart: Auftrag nicht mehr gueltig: ${guard_reason}" >&2
            echo "Das Programm ist das bisherige; der Quelltext in $repo_dir steht noch auf $target." >&2
            exit 1
        fi
        # --finish: $previous ist schon der neue Stand, dort zaehlt nur die Sicherung aus dem Vorbauen.
        restore_rc=0
        restore_previous || restore_rc=$?
        if (( restore_rc == 0 )) || { (( restore_rc == 1 && ! finish )) && [[ "$previous" == "$target" ]]; }; then
            guard_refuse
        fi
        if (( restore_rc == 2 )); then
            restore_failed
            echo "Abbruch vor dem Neustart: Auftrag nicht mehr gueltig: ${guard_reason}" >&2
            exit 1
        fi
        echo "Abbruch vor dem Neustart: Auftrag nicht mehr gueltig: ${guard_reason}" >&2
        echo "ACHTUNG: Die neue Version liegt in $bin_dir und startet beim naechsten Neustart von pdh." >&2
        exit 1
    fi
    if (( staged )) && ! swap_in; then
        install_release
        swap_refused
    fi
    if [[ $should_rc -ne 1 ]]; then
        if systemctl restart pdh
        then
            install_release
        else
            restore_rc=0
            restore_previous || restore_rc=$?
            if (( restore_rc == 0 )); then
                echo "Abbruch: pdh liess sich mit der neuen Version nicht starten; der bisherige Stand ist wieder eingesetzt." >&2
                # Zurueckspielen immer, neu starten nur mit frischer Freigabe.
                if install_guard --restart; then
                    systemctl restart pdh || echo "WARNUNG: pdh startet auch mit dem bisherigen Stand nicht." >&2
                else
                    echo "pdh wurde nicht neu gestartet (${guard_reason}). Naechster Schritt: mit 'pdh-ha status' die Rolle pruefen, dann auf diesem Server 'sudo systemctl restart pdh'." >&2
                fi
            elif (( restore_rc == 2 )); then
                restore_failed
            else
                echo "Abbruch: pdh liess sich nicht neu starten." >&2
            fi
            install_release
            exit 1
        fi
    else
        install_release
        echo "pdh bleibt aus (passiver Server, Datenbank-Spiegel läuft nicht)."
    fi
    as_checkout_owner rm -f "$bin_dir/pdh.vorher"
    rm -f "$stage_dir/.previous-commit" "$stage_dir/.previous-sum"
    # Vom alten Skript schon getauscht: den Stand jetzt vermerken.
    (( staged )) || write_stage .eingesetzt "$target $(prog_sum pdh)" || true
    # Zwischenspeicher Valkey (optional, nur im Speicher): nach jedem Update leeren – ein Neustart des Dienstes genügt.
    # Das PDH entwertet beim Start ohnehin alle Bereiche; ein Fehler hier ist nur eine Warnung.
    if systemctl cat valkey-pdh.service >/dev/null 2>&1; then
        if install_guard --restart; then
            systemctl restart valkey-pdh.service || echo "Warnung: valkey-pdh ließ sich nicht neu starten."
            install_release
        else
            echo "Warnung: valkey-pdh nicht neu gestartet (${guard_reason})."
        fi
    fi
    # Betriebssystem-Updates (Karte in den Core-Einstellungen): Hilfsskript pdh-os-update nach
    # /usr/local/sbin, per systemd-run außerhalb der Agent-Sandbox (ProtectSystem=full). Ein
    # Fehler ist nur eine Warnung, das PDH-Update bleibt erfolgreich.
    os_bin="${PDH_OS_UPDATE_BIN:-/usr/local/sbin/pdh-os-update}"
    os_install() {
        if command -v systemd-run >/dev/null 2>&1; then
            systemd-run --wait --pipe --collect --quiet --unit=pdh-os-script-$(date +%s) install -D -m 0755 -o root -g root "$scripts_dir/pdh-os-update" "$os_bin"
        else
            install -D -m 0755 -o root -g root "$scripts_dir/pdh-os-update" "$os_bin"
        fi
    }
    if [[ ! -f "$scripts_dir/pdh-os-update" ]] || ! os_install; then
        echo "WARNING: pdh-os-update konnte nicht installiert werden – siehe Ausgabe oben" >&2
    fi
    # nginx für die Zertifikate (Let's Encrypt, Karte "Zertifikate"): nur wenn unter /etc/ssl/pdh
    # schon ein Zertifikat liegt. Fehlt nginx, wird es eingerichtet; ist es da, aber nicht
    # eingeschaltet oder nicht gestartet, wird es eingeschaltet und gestartet. Auf jedem Server,
    # gleich in welcher Rolle: pdh-ha steuert nginx nicht, und nginx auf beiden Servern schadet
    # nicht (die mitwandernde Adresse entscheidet, wer erreicht wird). Ohne Zertifikate (der
    # Normalfall) bleibt nginx unberührt. Jeder Fehler (z. B. kein apt) ist nur eine Warnung.
    ssl_dir="${PDH_SSL_DIR:-/etc/ssl/pdh}"
    nginx_bin="${PDH_NGINX_BIN:-nginx}"
    if [[ -d "$ssl_dir" && -n "$(find "$ssl_dir" -mindepth 1 -maxdepth 1 -type d -print -quit 2>/dev/null)" ]]; then
        # apt außerhalb von Agent-cgroup und -Sandbox (schreibt nach /usr und /var)
        nginx_apt() {
            if command -v systemd-run >/dev/null 2>&1; then
                systemd-run --wait --pipe --collect --quiet --unit=pdh-nginx-apt-$(date +%s) env DEBIAN_FRONTEND=noninteractive apt-get -o DPkg::Lock::Timeout=120 "$@"
            else
                DEBIAN_FRONTEND=noninteractive apt-get -o DPkg::Lock::Timeout=120 "$@"
            fi
        }
        if ! command -v "$nginx_bin" >/dev/null 2>&1; then
            echo "Zertifikate unter $ssl_dir vorhanden, aber nginx fehlt - nginx wird eingerichtet."
            nginx_apt update || echo "WARNING: apt update ist fehlgeschlagen - die Installation wird trotzdem versucht" >&2
            nginx_apt install -y nginx || echo "WARNING: nginx konnte nicht eingerichtet werden (apt) - Update trotzdem fertig. Von Hand: sudo apt-get install -y nginx" >&2
        fi
        if command -v "$nginx_bin" >/dev/null 2>&1             && ! { systemctl is-enabled --quiet nginx 2>/dev/null && systemctl is-active --quiet nginx 2>/dev/null; }; then
            systemctl enable --now nginx || echo "WARNING: nginx konnte nicht gestartet werden - siehe 'systemctl status nginx'" >&2
        fi
    fi
    # Ausfallschutz (pdh-ha): nur wenn eingerichtet. Vor dem Agent-Neustart und
    # per systemd-run außerhalb von Agent-cgroup und -Sandbox (/etc beschreibbar);
    # ein Fehler bricht das normale Update nicht ab, den Abschluss (--finish) schon.
    # Vor dem Neustart von pdh-ha und Agent erneut fragen: Nach einer Uebernahme ist dieser Server womoeglich aktiv.
    # pdh-ha bleibt dann alt und meldet weiter den alten Commit - so laesst sich der Server spaeter nachziehen.
    if [[ -x "$pdh_ha_bin" ]] && ! install_guard --restart; then
        echo "Abbruch: Auftrag nicht mehr gueltig (pdh-ha und Update-Agent bleiben auf dem bisherigen Stand): ${guard_reason}" >&2
        echo "Das PDH selbst ist schon neu. Der Server meldet weiter den alten Stand und laesst sich mit 'Partner nachziehen' angleichen." >&2
        exit 1
    fi
    ha_install=0
    [[ ! -x "$pdh_ha_bin" ]] || ha_install=1
    if (( ha_done )); then
        ha_install=0
        install_release
    fi
    # Im Verbund wird nach der Freigabe nicht gebaut: ohne Vorab-Bau bleibt pdh-ha alt.
    if (( ha_install && ! finish && ! ha_prebuilt )) && [[ -n "${PDH_UPDATE_GUARD_JOB:-}" ]]; then
        ha_install=0
        echo "WARNING: pdh-ha bleibt auf dem bisherigen Stand (Vorab-Bau fehlt) - spaeter mit 'Partner nachziehen' angleichen." >&2
        install_release
    fi
    if (( ha_install )); then
        # nach --finish: die vorab gebaute Datei einsetzen; sonst bauen und einsetzen
        ha_args=()
        (( ! finish && ! ha_prebuilt )) || ha_args=(--install-built)
        ha_rc=0
        # install-pdh-ha.sh fragt nach Paketen und Bau, unmittelbar vor dem Tausch, selbst noch einmal nach.
        ha_env=(PDH_BUILD_COMMIT="$target")
        if [[ -n "${PDH_UPDATE_GUARD_JOB:-}" ]]; then
            ha_env+=(PDH_UPDATE_GUARD_JOB="$PDH_UPDATE_GUARD_JOB" PDH_UPDATE_GUARD_TERM="${PDH_UPDATE_GUARD_TERM:-0}" PDH_UPDATE_GUARD_OP="${PDH_UPDATE_GUARD_OP:-}")
        fi
        if command -v systemd-run >/dev/null 2>&1; then
            systemd-run --wait --pipe --collect --quiet --unit=pdh-ha-update-$(date +%s) env "${ha_env[@]}" bash "$scripts_dir/install-pdh-ha.sh" "$repo_dir" ${ha_args[@]+"${ha_args[@]}"} || ha_rc=$?
        else
            env "${ha_env[@]}" bash "$scripts_dir/install-pdh-ha.sh" "$repo_dir" ${ha_args[@]+"${ha_args[@]}"} || ha_rc=$?
        fi
        install_release
        if (( ha_rc == 3 )) && [[ -n "${PDH_UPDATE_GUARD_JOB:-}" ]]; then
            echo "Abbruch: Auftrag nicht mehr gueltig (pdh-ha und Update-Agent bleiben auf dem bisherigen Stand) - siehe Ausgabe oben." >&2
            exit 1
        fi
        if (( ha_rc != 0 )); then
            if (( finish )); then
                echo "pdh-ha konnte nicht eingesetzt werden (Abschluss fehlgeschlagen) – siehe Ausgabe oben" >&2
                exit 1
            fi
            echo "WARNING: pdh-ha-Update fehlgeschlagen – siehe Ausgabe oben" >&2
        fi
    fi
    # ESPPDH (ESPHome): nur wenn eingerichtet (scripts/install-esphome.sh) – bringt die Umgebung auf die
    # Version aus scripts/esphome.version. Vor dem Agent-Neustart und per systemd-run außerhalb von
    # Agent-cgroup und -Sandbox (pip kann Minuten dauern). Ein Fehler ist nur eine Warnung.
    if [[ -x /opt/pdh-esphome/bin/esphome ]]; then
        if command -v systemd-run >/dev/null 2>&1; then
            systemd-run --wait --pipe --collect --quiet --unit=pdh-esphome-update-$(date +%s) bash "$scripts_dir/install-esphome.sh" \
                || echo "WARNING: ESPHome konnte nicht aktualisiert werden – Update trotzdem fertig." >&2
        else
            bash "$scripts_dir/install-esphome.sh" \
                || echo "WARNING: ESPHome konnte nicht aktualisiert werden – Update trotzdem fertig." >&2
        fi
    fi
    # Der Agent kommt aus der Ablage, die nur root gehoert - nie aus bin/ (dort koennte der Dienstbenutzer die Datei
    # zwischen Bau und Einsetzen austauschen und so Code als root ausfuehren).
    if install -m 0755 "$stage_dir/update-agent" "$agent_bin"; then
        # Hat der Agent noch nicht seine eigene Umgebungsdatei (aeltere Einrichtung), liest er weiter die .env des PDH.
        if ! agent_unit_has_own_env; then
            echo "HINWEIS: Der Update-Agent liest noch die .env des PDH (seine Einheit kennt /etc/pdh/update-agent.env nicht). Einmalig auf dem Server: 'sudo ./install-update-agent.sh' im PDH-Ordner (legt die Datei an)." >&2
        fi
        # Alles eingesetzt: ab hier wiederholt der Agent den Abschluss nicht mehr.
        mark_installed
        systemd-run --quiet --unit=pdh-update-agent-restart --on-active=5s systemctl restart pdh-update-agent
    else
        mark_installed
        echo "WARNING: $agent_bin konnte nicht ersetzt werden; der Update-Agent bleibt auf der alten Version." >&2
        echo "         Auf dem Server 'sudo ./install-update-agent.sh' im Repo-Verzeichnis ausfuehren (aktualisiert die systemd-Unit inkl. ReadWritePaths)." >&2
    fi
    # code-server (/code/): nur wenn eingerichtet (scripts/install-code-server.sh); Fehler bricht das Update nicht ab
    if command -v docker >/dev/null 2>&1 && docker ps -a --format '{{.Names}}' 2>/dev/null | grep -qx pdh-codeserver; then
        cs_port="$(sed -nE 's#^PDH_CODESERVER_INTERNAL_URL=http://127\.0\.0\.1:([0-9]+).*#\1#p' /etc/pdh/pdh.env 2>/dev/null | tail -n 1)"
        PDH_CODESERVER_PORT="${cs_port:-8443}" bash "$repo_dir/scripts/install-code-server.sh" >/dev/null \
            || echo "code-server konnte nicht neu gebaut werden (/code/) - Update trotzdem fertig." >&2
    fi
fi

rollback_hint
echo "Updated to $target."