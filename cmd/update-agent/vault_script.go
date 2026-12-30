package main

import "pdh/internal/core/vaultnode"

// Kennwort-Tresor (Vaultwarden): Skripte für den Host. Entwurf docs/superpowers/specs/2026-12-29-kennwort-tresor-design.md,
// Abschnitt 4 und 5. Sie laufen wie bei Valkey als eigene systemd-Einheit außerhalb des Agenten und schreiben in eine Datei
// statt in eine Verbindung zu ihm: Ein Neustart des Agenten bricht nichts ab, er liest danach weiter mit (vault_job.go).
// Die letzte Zeile „@ENDE <Code>“ nennt das Ergebnis; fehlt sie, wurde der Lauf abgebrochen. Geheimnisse kommen nur über die Standardeingabe, nie über Umgebung oder Befehlszeile.
//
// systemd ersetzt in den Argumenten von systemd-run geschweifte Klammern und doppelte Dollarzeichen vor bash – deshalb nur
// $NAME (TestNoSystemdExpansionInScripts).

const vaultScriptWrapper = `set -euo pipefail
exec systemd-run --wait --pipe --collect --quiet --unit="$PDH_TRESOR_UNIT" \
    --setenv=PDH_TRESOR_VERSION --setenv=PDH_TRESOR_PORT --setenv=PDH_TRESOR_ARG --setenv=PDH_TRESOR_HA bash -c "$PDH_TRESOR_SCRIPT"
`

// vaultHelpers: Namen, Sperre, Besitznachweis und die Bausteine Prüfen, Sichern, Laden, Zurücknehmen.
//
// Besitznachweis: /var/lib/pdh-tresor-meta (nur root). Ohne ihn wird nichts angefasst, was schon da ist.
// Datenbank: Anmeldung über den Unix-Socket mit dem gleichnamigen Betriebssystem-Benutzer (peer) – kein Kennwort.
const vaultHelpers = `set -euo pipefail
umask 077
cd /
export LC_ALL=C.UTF-8 PGOPTIONS="-c client_min_messages=warning"
fail() { echo "FEHLER: $*" >&2; exit 1; }
trap 'rc=$?; echo "@ENDE $rc"' EXIT
NAME=pdh_tresor
UNIT=/etc/systemd/system/pdh-tresor.service
CONF=/etc/pdh-tresor
ENVF="$CONF/tresor.env"
OPT=/opt/pdh-tresor
VAR=/var/lib/pdh-tresor
META=/var/lib/pdh-tresor-meta
BAK=/var/lib/pdh-tresor-sicherung
MARKER="$META/managed"
GATE="$OPT/startpruefung"
owner_ok() { # root:root, kein Link, für andere nicht schreibbar
    [[ ! -L "$1" ]] || return 1
    local u g m
    read -r u g m <<<"$(stat -c '%u %g %a' -- "$1")" || return 1
    [[ "$u" == 0 && "$g" == 0 ]] || return 1
    (( (8#$m & 8#022) == 0 )) || return 1
}
# Immer nur ein Lauf; die Sperre hält die Einheit selbst (die Startprüfung fasst sie nur einen Augenblick an)
exec 9>/run/pdh-tresor-job.lock
flock -w 5 9 || fail "Es läuft bereits ein Auftrag für den Kennwort-Tresor. Es wurde nichts verändert."
# Nie neben einem PDH-Update: dieselbe Sperre wie install_update.sh und install-update-agent.sh
exec 8>>/run/pdh-install-update.lock
flock -n 8 || fail "Ein PDH-Update läuft gerade – bitte danach erneut versuchen. Es wurde nichts verändert."
for d in "$UNIT" "$CONF" "$ENVF" "$OPT" "$VAR" "$META" "$BAK" "$MARKER"; do
    if [[ -L "$d" ]]; then fail "$d ist ein Link. Es wurde nichts verändert."; fi
done
own=0
if [[ -e "$MARKER" ]]; then
    owner_ok "$META" && owner_ok "$MARKER" || fail "Der Besitznachweis $MARKER gehört nicht root oder ist für andere beschreibbar. Es wurde nichts verändert."
    grep -qx "PDH-verwaltet: pdh-tresor" "$MARKER" && own=1
fi
sql() { runuser -u postgres -- psql -X -q -At -v ON_ERROR_STOP=1 -d postgres -c "$1"; }
db_has() { [[ "$(sql "SELECT count(*) FROM pg_database WHERE datname = '$1'")" == 1 ]]; }
db_drop() { sql "DROP DATABASE IF EXISTS $1 WITH (FORCE)"; }
put_file() { # Ziel Besitzer:Gruppe Rechte, Inhalt von der Standardeingabe; atomar
    local dest="$1" own_="$2" mode="$3" t
    [[ ! -L "$dest" ]] || fail "$dest ist ein Link"
    t="$(mktemp "$(dirname "$dest")/.neu.XXXXXX")"
    cat > "$t"
    chown "$own_" "$t"; chmod "$mode" "$t"
    sync -- "$t"
    mv -f -- "$t" "$dest"
}
older() { # $1 älter als $2?
    [[ "$1" != "$2" && "$(printf '%s\n%s\n' "$1" "$2" | sort -V | head -n1)" == "$1" ]]
}
version_ok() { [[ "$1" =~ ^1\.[0-9]{1,4}\.[0-9]{1,4}$ ]]; }
current() { basename -- "$(readlink -- "$OPT/current" 2>/dev/null || true)"; }
# Der Stand der Tabellen hängt als Kommentar an der Datenbank selbst: Er wandert beim Umbenennen und mit der Replikation mit.
# Die Datei gilt nur, wo der Kommentar noch fehlt.
db_version() {
    local v
    v="$(db_stand "$NAME")" || return 1
    [[ -n "$v" ]] || v="$(cat -- "$META/db-version" 2>/dev/null)" || v=""
    printf '%s\n' "$v"
}
db_stand() { sql "SELECT COALESCE(substring(shobj_description(oid, 'pg_database') from '^pdh-tresor stand=(1[.][0-9]+[.][0-9]+)'), '') FROM pg_database WHERE datname = '$1'"; }
port() { sed -n 's/^ROCKET_PORT="\([0-9]*\)"$/\1/p' "$ENVF" 2>/dev/null | head -n1; }
stop_service() {
    rm -f -- /run/pdh-tresor-start
    systemctl stop pdh-tresor.service 2>/dev/null || true
    ! systemctl is-active --quiet pdh-tresor.service || fail "Der Dienst pdh-tresor lässt sich nicht stoppen."
}
# Was gewollt ist, hängt als Kommentar an der Rolle (internal/core/vaultnode) und gilt so auch am anderen Server des Verbunds.
soll() { sql "SELECT COALESCE(substring(shobj_description(oid, 'pg_authid') from '^pdh-tresor .*soll=([a-z]+)'), '') FROM pg_roles WHERE rolname = '$NAME'" 2>/dev/null || true; }
soll_set() { # an, aus oder entfernt; der Zähler steigt, daran erkennt der Agent die Änderung
    sql "DO 'DECLARE c text; n bigint; BEGIN SELECT shobj_description(oid, ''pg_authid'') INTO c FROM pg_roles WHERE rolname = ''$NAME''; c := COALESCE(c, ''pdh-tresor nr=0 soll=aus''); n := substring(c from '' nr=([0-9]+)'')::bigint + 1; EXECUTE format(''COMMENT ON ROLE $NAME IS %L'', regexp_replace(regexp_replace(c, '' nr=[0-9]+'', '' nr='' || n), '' soll=[a-z]+'', '' soll=$1'')); END'"
}
# Soll der Dienst laufen? Abgeschaltet bleibt er auch nach Update und Rückspielen aus.
want_run() {
    [[ ! -e /run/pdh-tresor-aus ]] || return 1
    case "$(soll)" in
        an) return 0 ;;
        "") systemctl is-enabled --quiet pdh-tresor.service 2>/dev/null ;;
        *) return 1 ;;
    esac
}
# Im Verbund startet ihn nur pdh-ha und nur am aktiven Server; allein startet er mit dem Server.
switch_on() {
    soll_set an || return 1
    rm -f -- /run/pdh-tresor-aus
    if [[ "$PDH_TRESOR_HA" == 1 ]]; then systemctl disable pdh-tresor.service >/dev/null 2>&1 || true; else systemctl enable pdh-tresor.service >/dev/null 2>&1; fi
}
# Immer vor dem Löschen des Vermerks (journal_end): Bricht es dazwischen ab, holt das Aufräumen es nach.
settle() { want_run || { stop_service; echo "### Der Tresor war abgeschaltet und bleibt es."; }; }
start_service() {
    : > /run/pdh-tresor-start # während eines Auftrags startet nur er selbst (Startprüfung)
    systemctl reset-failed pdh-tresor.service >/dev/null 2>&1 || true
    systemctl start --no-block pdh-tresor.service
}
# Läuft der Dienst mit genau dieser Version und antwortet er? (höchstens 90 s, der erste Start legt die Tabellen an)
healthy() {
    local want="$1" p end got pid pid2
    p="$(port)"
    [[ -n "$p" ]] || return 1
    end=$(( SECONDS + 90 ))
    while (( SECONDS < end )); do
        if curl -fsS -o /dev/null --noproxy '*' --max-time 3 "http://127.0.0.1:$p/alive" 2>/dev/null; then
            got="$(curl -fsS --noproxy '*' --max-time 3 "http://127.0.0.1:$p/api/version" 2>/dev/null | tr -d '"\r\n ')" || got=""
            pid="$(systemctl show -P MainPID pdh-tresor.service)"
            sleep 2
            pid2="$(systemctl show -P MainPID pdh-tresor.service)"
            if [[ "$got" == "$want" && "$pid" != 0 && "$pid" == "$pid2" ]] && systemctl is-active --quiet pdh-tresor.service; then return 0; fi
        fi
        sleep 1
    done
    return 1
}
last_log() { journalctl -u pdh-tresor.service -n 20 --no-pager -o cat 2>/dev/null | sed -E 's/((token|password|secret|key)[^ ]*[=:] *)[^ ]+/\1***/Ig' || true; }
use_version() { # aktuelles Programm umstellen (atomar)
    ln -sfn -- "$1" "$OPT/.current.neu"
    mv -fT -- "$OPT/.current.neu" "$OPT/current"
}
# Anhänge, die laut Datenbank da sein müssen, sortiert
anhaenge() { # Datenbank
    local da
    da="$(runuser -u postgres -- psql -X -q -At -v ON_ERROR_STOP=1 -d "$1" -c "SELECT to_regclass('public.attachments') IS NOT NULL")" || return 1
    [[ "$da" == t ]] || return 0 # vor dem ersten Start gibt es noch keine Tabellen
    runuser -u postgres -- psql -X -q -At -v ON_ERROR_STOP=1 -d "$1" -c "SELECT cipher_uuid || '/' || id FROM attachments" | LC_ALL=C sort
}
fehlen_hier() { # Anzahl der Anhänge, zu denen in $VAR die Datei fehlt
    local soll
    soll="$(anhaenge "$NAME")" || return 1
    LC_ALL=C comm -23 <([[ -z "$soll" ]] || printf '%s\n' "$soll") <(find "$VAR/attachments" -mindepth 2 -maxdepth 2 -type f -printf '%P\n' 2>/dev/null | LC_ALL=C sort) | wc -l
}
# Sichern: erst vollständig in einen Zwischenordner, dann umbenennen. Setzt BACKUP. Fehlt zu Anhängen die Datei, steht die Anzahl
# in „fehlend“: Die Karte nennt die Sicherung unvollständig, und sie verdrängt keine vollständige.
BACKUP=""
backup() { # Art (taeglich, hand, update, vorher) [weggestellte Datenbank]
    local art="$1" need free t name db="$NAME" v dir="$VAR" n
    if (( $# > 1 )); then
        db="$2"
        if [[ -d "$VAR.alt" ]]; then dir="$VAR.alt"; fi # die Dateien, die zu dieser Datenbank gehören
        v="$(db_stand "$db")" || return 1
        # Ohne Vermerk das neueste Programm: Eine ältere Version darf nie auf neueren Tabellen starten
        [[ -n "$v" ]] || v="$(find "$OPT" -mindepth 1 -maxdepth 1 -type d -name '1.*' -printf '%f\n' | sort -V | tail -n1)"
    else
        v="$(db_version)" || return 1
    fi
    version_ok "$v" || return 1
    need=$(( $(sql "SELECT pg_database_size('$db')") / 1024 + $(du -sk -- "$dir" | cut -f1) + 102400 ))
    free="$(df -Pk -- "$BAK" | awk 'NR==2 {print $4}')"
    (( free > need )) || { echo "FEHLER: Für die Sicherung ist zu wenig Platz frei ($(( free / 1024 )) MB, gebraucht werden rund $(( need / 1024 )) MB)." >&2; return 1; }
    find "$BAK" -mindepth 1 -maxdepth 1 -name '.neu-*' -exec rm -rf -- {} + || return 1
    t="$(mktemp -d "$BAK/.neu-XXXXXX")" || return 1
    anhaenge "$db" > "$t/.vorher" || return 1
    runuser -u postgres -- pg_dump -Fc -d "$db" > "$t/db.dump" || return 1
    runuser -u postgres -- pg_restore --list < "$t/db.dump" > /dev/null || return 1
    # tar meldet 1, wenn sich eine Datei beim Lesen ändert – das ist hier kein Fehler
    tar -C "$dir" --exclude=./icon_cache --exclude=./tmp --exclude=./.pdh-mirror-id --exclude=.pdh-teil -czvf "$t/daten.tar.gz" . > "$t/.liste" || (( $? == 1 )) || return 1
    printf '%s\n' "$v" > "$t/version"
    # Es fehlt nur, was vor und nach dem Sichern in der Datenbank stand: Inzwischen Gelöschtes oder Neues zählt nicht
    anhaenge "$db" > "$t/.nachher" || return 1
    n="$(LC_ALL=C comm -12 "$t/.vorher" "$t/.nachher" | LC_ALL=C comm -23 - <(sed -n 's#^\./attachments/##p' "$t/.liste" | LC_ALL=C sort) | wc -l)" || return 1
    rm -f -- "$t/.vorher" "$t/.nachher" "$t/.liste"
    if (( n > 0 )); then
        printf '%s\n' "$n" > "$t/fehlend"
        echo "HINWEIS: Die Sicherung ist unvollständig, zu $n Anhängen fehlt die Datei."
    fi
    ( cd "$t" && sha256sum db.dump daten.tar.gz version > SHA256SUMS && { [[ ! -e fehlend ]] || sha256sum fehlend >> SHA256SUMS; } ) || return 1
    sync -f "$t" || return 1
    name="$(date -u +%Y%m%dT%H%M%SZ)-$(cat "$t/version")-$art"
    [[ ! -e "$BAK/$name" ]] || return 1
    mv -T -- "$t" "$BAK/$name" || return 1
    BACKUP="$name"
    echo "### Sicherung $name angelegt"
}
# Aufräumen erst, wenn der Auftrag zu Ende ist. Die eben angelegte und die gewählte Sicherung (KEEP) bleiben immer, auch wenn
# ihr Zeitstempel sie als älteste einordnet (Uhr verstellt).
KEEP=""
prune_all() { # ein Fehler hier macht den gelungenen Auftrag nicht ungültig
    { prune_backups taeglich 14 && prune_backups hand 5 && prune_backups update 3 && prune_backups vorher 3; } || echo "HINWEIS: Alte Sicherungen ließen sich nicht aufräumen."
}
prune_backups() { # Art Anzahl; unvollständige zählen für sich
    local d n="$2" m="$2"
    case "$BACKUP" in *-"$1") if [[ -e "$BAK/$BACKUP/fehlend" ]]; then m=$(( m - 1 )); else n=$(( n - 1 )); fi ;; esac
    find "$BAK" -mindepth 1 -maxdepth 1 -type d -name "[0-9]*-$1" -printf '%f\n' | sort -r | while read -r d; do
        if [[ "$d" == "$BACKUP" || "$d" == "$KEEP" ]]; then continue; fi
        if [[ -e "$BAK/$d/fehlend" ]]; then
            if (( m > 0 )); then m=$(( m - 1 )); continue; fi
        elif (( n > 0 )); then n=$(( n - 1 )); continue; fi
        rm -rf -- "$BAK/$d"
    done
}
backup_ok() { # Ordnername: vollständig und unverändert?
    [[ "$1" =~ ^[0-9]{8}T[0-9]{6}Z-1\.[0-9]+\.[0-9]+-(taeglich|hand|update|vorher)$ ]] || return 1
    owner_ok "$BAK" && owner_ok "$BAK/$1" || return 1
    ( cd "$BAK/$1" && sha256sum --quiet -c SHA256SUMS ) >/dev/null 2>&1
}
db_prepare() { # Sicherung Version, mit der sie laufen wird → Datenbank pdh_tresor_neu (die laufende bleibt unberührt)
    db_drop "$NAME"_neu || return 1
    sql "CREATE DATABASE $NAME"_neu" OWNER $NAME TEMPLATE template0 ENCODING 'UTF8'" || return 1
    sql "REVOKE ALL ON DATABASE $NAME"_neu" FROM PUBLIC" || return 1
    runuser -u postgres -- pg_restore --exit-on-error --no-owner --role="$NAME" -d "$NAME"_neu < "$BAK/$1/db.dump" || return 1
    sql "COMMENT ON DATABASE $NAME"_neu" IS 'pdh-tresor stand=$2'" || return 1
}
end_sessions() { # in pdh_tresor_neu: Geräte abmelden – sonst zeigten sie weiter den Stand von vorher (wie „deauth“ der Verwaltung)
    runuser -u postgres -- psql -X -q -v ON_ERROR_STOP=1 -1 -d "$NAME"_neu -c "DELETE FROM devices" -c "UPDATE users SET security_stamp = gen_random_uuid()::text" || return 1
}
# Die weggestellte Datenbank kann Eingaben enthalten, die es sonst nirgends gibt: Sie geht erst, wenn sie gesichert ist.
ALT_HINWEIS=""
alt_weg() {
    db_has "$NAME"_alt || return 0
    local b="$BACKUP" ok=1
    backup vorher "$NAME"_alt || ok=0
    BACKUP="$b"
    if [[ "$ok" == 0 ]]; then
        echo "HINWEIS: Der weggestellte Stand ließ sich nicht sichern und bleibt als Datenbank $NAME"_"alt liegen."
        return 1
    fi
    [[ -z "$ALT_HINWEIS" ]] || echo "### Ein Rückspielen war beim Wechsel mitten im Tauschen: Es gilt der zurückgespielte Stand. Der Stand davor liegt bei den Sicherungen, „vor dem Zurückspielen“."
    db_drop "$NAME"_alt
}
db_swap() { # von nach: laufende Datenbank wegstellen, vorbereitete einsetzen – beides in einem Schritt
    db_has "$NAME"_"$1" || return 0
    if [[ "$2" == alt ]]; then alt_weg || return 1; fi
    sql "SELECT count(pg_terminate_backend(pid)) FROM pg_stat_activity WHERE datname IN ('$NAME', '$NAME"_"$1')" >/dev/null || return 1
    db_drop "$NAME"_"$2" || return 1
    runuser -u postgres -- psql -X -q -v ON_ERROR_STOP=1 -1 -d postgres -c "ALTER DATABASE $NAME RENAME TO $NAME"_"$2" -c "ALTER DATABASE $NAME"_"$1 RENAME TO $NAME" || return 1
}
set_db_version() {
    sql "COMMENT ON DATABASE $NAME IS 'pdh-tresor stand=$1'" || return 1
    printf '%s\n' "$1" | put_file "$META/db-version" root:root 0600
}
# Die Zeitlinie der Datenbank steigt mit jeder Übernahme: Ein Vermerk gilt nur in der Zeit, in der er entstand.
zeitlinie() { sql "SELECT left(pg_walfile_name(pg_current_wal_lsn()), 8)"; }
journal() {
    local z
    if z="$(zeitlinie)"; then printf '%s\n' "$z" | put_file "$META/zeitlinie" root:root 0600; else [[ -s "$META/zeitlinie" ]] || return 1; fi
    printf '%s\n' "$2" | put_file "$META/$1.pending" root:root 0600; sync -f "$META"
}
journal_end() { sync -f "$META"; rm -f -- "$META/$1.pending"; sync -f "$META"; }
prune_programs() { # nur das laufende und das vorige Programm behalten
    local d
    for d in "$OPT"/1.*; do
        [[ -d "$d" && ! -L "$d" ]] || continue
        case "$(basename -- "$d")" in "$1"|"$2") ;; *) rm -rf -- "$d" ;; esac
    done
}

# ── Update zurücknehmen: Datenbank aus der Sicherung, altes Programm ──
update_rollback() { # von Sicherung
    echo "### Zurück auf Version $1"
    local v
    stop_service
    # Nur einmal tauschen: Trägt die Datenbank schon den alten Stand, ist sie die aus der Sicherung
    v="$(db_version)" || return 1
    if [[ "$v" != "$1" ]]; then db_prepare "$2" "$1" && db_swap neu alt || return 1; fi
    set_db_version "$1" || return 1
    use_version "$1"
    start_service
    healthy "$1" || return 1
    alt_weg || true
    settle
    journal_end update
}
# ── Rückspielen: vorbereitet sind pdh_tresor_neu und $VAR.neu. Phase „tauschen“ geht nur vorwärts, „zurueck“ nur zurück;
#    beide lassen sich nach einem Abbruch wiederholen. ──
restore_swap() {
    stop_service
    db_swap neu alt || return 1
    if [[ -d "$VAR.neu" ]]; then
        [[ ! -d "$VAR" ]] || { rm -rf -- "$VAR.alt"; mv -T -- "$VAR" "$VAR.alt"; }
        mv -T -- "$VAR.neu" "$VAR" || return 1
    fi
    set_db_version "$(current)"
}
mirror_id() { # Die Kennung der Datei-Spiegelung gehört zum Ordner: Der neue ist für den anderen Server derselbe
    rm -f -- "$VAR.neu/.pdh-mirror-id"
    if [[ -f "$VAR/.pdh-mirror-id" ]]; then cp -p -- "$VAR/.pdh-mirror-id" "$VAR.neu/.pdh-mirror-id" || return 1; fi
}
restore_undo() { # Version-der-Sicherung Version-davor
    journal rueckspielen "zurueck $1 $2"
    stop_service
    db_swap alt neu || return 1
    if [[ -d "$VAR.alt" ]]; then rm -rf -- "$VAR"; mv -T -- "$VAR.alt" "$VAR" || return 1; fi
    set_db_version "$2"
    start_service
}
restore_clean() {
    db_drop "$NAME"_neu || true
    db_drop "$NAME"_alt || true
    rm -rf -- "$VAR.neu" "$VAR.alt"
}
pending_weg() { rm -f -- "$META/update.pending" "$META/rueckspielen.pending" "$META/einstellen.pending" "$META/tresor.env.alt" "$META/zeitlinie"; }
# War seit dem Vermerk der andere Server aktiv, gelten Datenbank und Dateien von dort: Ein halber Auftrag wird dann weder zu Ende
# geführt noch zurückgenommen. Anhänge aus seinen Ordnern kommen dazu, überschrieben wird nichts.
recover_stale() {
    local z have d
    compgen -G "$META/*.pending" >/dev/null || return 0
    have="$(cat -- "$META/zeitlinie" 2>/dev/null)" || have=""
    [[ -n "$have" ]] || return 0
    z="$(zeitlinie)" || return 1
    [[ "$z" != "$have" ]] || return 0
    stop_service
    for d in "$VAR.alt" "$VAR.neu"; do
        if [[ ! -d "$VAR" && -d "$d" ]]; then mv -T -- "$d" "$VAR" || return 1; fi
        if [[ -d "$d/attachments" ]]; then
            tar -C "$d" -cf - attachments | tar -C "$VAR" --skip-old-files -xpf - || return 1
        fi
    done
    db_drop "$NAME"_neu || true
    alt_weg || true
    rm -rf -- "$VAR.neu" "$VAR.alt"
    pending_weg
    sync -f "$META"
    if want_run; then start_service; fi
    echo "### Ein unterbrochener Auftrag stammt aus der Zeit vor einem Serverwechsel und wurde verworfen. Es gilt der jetzige Stand."
}
# ── Nach einem Abbruch (Neustart, Stromausfall, Kill) aufräumen ──
recover() {
    local phase a b c
    recover_stale || return 1
    if [[ -f "$META/update.pending" ]]; then
        read -r phase a b c < "$META/update.pending" || return 1   # Phase von nach Sicherung
        version_ok "$a" && version_ok "$b" || return 1
        if [[ "$phase" == sichern ]]; then
            # Bis hier wurde nur gesichert; das alte Programm ist noch eingesetzt
            start_service
            healthy "$a" || return 1
            settle
            journal_end update
            echo "### Ein unterbrochenes Update auf $b wurde vor dem Tausch abgebrochen. Version $a läuft."
        elif [[ "$phase" == tauschen && "$(current)" == "$b" && "$(db_version)" == "$b" ]] && { systemctl is-active --quiet pdh-tresor.service || start_service; healthy "$b"; }; then
            settle
            journal_end update
            echo "### Ein unterbrochenes Update auf $b war schon eingespielt und läuft."
        else
            backup_ok "$c" || return 1
            update_rollback "$a" "$c" || return 1
            echo "### Ein unterbrochenes Update auf $b wurde zurückgenommen. Version $a läuft."
        fi
    fi
    if [[ -f "$META/rueckspielen.pending" ]]; then
        read -r phase a b < "$META/rueckspielen.pending" || return 1   # Phase Version-der-Sicherung Version-davor
        if [[ "$phase" == tauschen ]]; then
            restore_swap || return 1
            start_service
            if healthy "$(current)"; then
                echo "### Ein unterbrochenes Rückspielen wurde zu Ende geführt. Alle Personen melden sich neu an."
            else
                restore_undo "$a" "$b" && healthy "$(current)" || return 1
                echo "### Mit der Sicherung startet der Tresor nicht. Der Stand davor gilt wieder."
            fi
        elif [[ "$phase" == zurueck ]]; then
            restore_undo "$a" "$b" && healthy "$(current)" || return 1
            echo "### Ein unterbrochenes Rückspielen wurde zurückgenommen. Der Stand davor gilt wieder."
        else
            start_service
            healthy "$(current)" || return 1
            echo "### Ein unterbrochenes Rückspielen wurde vor dem Tausch abgebrochen."
        fi
        settle
        journal_end rueckspielen
        restore_clean
    fi
    if [[ -f "$META/einstellen.pending" ]]; then
        if [[ -f "$META/tresor.env.alt" ]]; then
            put_file "$ENVF" root:root 0600 < "$META/tresor.env.alt"
            stop_service
            start_service
        fi
        settings_off || return 1
        settle
        journal_end einstellen
        rm -f -- "$META/tresor.env.alt"
        echo "### Unterbrochenes Ändern der Einstellungen zurückgenommen."
    fi
}
settings_off() { # War der Tresor vor dem Ändern der Einstellungen abgeschaltet, gilt das auch nach dem Zurücknehmen
    if [[ "$(cat -- "$META/einstellen.pending" 2>/dev/null)" == aus ]]; then
        soll_set aus || return 1
        systemctl disable pdh-tresor.service >/dev/null 2>&1 || return 1
    fi
}
recover_first() { recover || fail "Ein unterbrochener Auftrag ließ sich nicht zurücknehmen (journalctl -u pdh-tresor). Die Sicherungen liegen unter $BAK."; }
# Startprüfung: Egal wer startet, der Dienst läuft nur an einer beschreibbaren Datenbank, nur wenn es gewollt ist, und nie mit
# einem anderen Programm als dem, von dem die Tabellen stammen. Vaultwarden selbst verhindert das nicht.
gate_write() {
    put_file "$GATE" root:root 0755 <<'EOF'
#!/bin/bash
# PDH-verwaltet: pdh-tresor
# Rückgabe: 0 = starten, 1 = hier nicht (kein Fehler), 255 = noch nicht, systemd versucht es wieder
export LC_ALL=C.UTF-8 PGCONNECT_TIMEOUT=5
OPT=/opt/pdh-tresor
nein() { echo "Der Tresor startet hier nicht: $*"; exit 1; }
cd /
row="$(timeout 8 runuser -u postgres -- psql -X -q -At -d postgres -c "` + vaultnode.Query + `")" || { echo "Die Datenbank antwortet nicht."; exit 255; }
IFS='|' read -r ro _ _ _ want db <<<"$row"
[[ "$ro" == false ]] || nein "Die Datenbank ist auf diesem Server nur lesbar."
if [[ -e /etc/pdh/ha/node.json ]]; then # nach einem Neustart weiß erst pdh-ha, ob inzwischen der andere Server übernommen hat
    ha="$(timeout 5 /usr/local/bin/pdh-ha status --json 2>/dev/null)"
    [[ "$ha" =~ \"self\":\{[^{}]*\"role\":\"aktiv\" ]] || { echo "Der Ausfallschutz hat noch nicht bestätigt, dass dieser Server der aktive ist."; exit 255; }
fi
if ! flock -n -s /run/pdh-tresor-job.lock true; then
    [[ -e /run/pdh-tresor-start ]] || { echo "Ein Auftrag am Tresor läuft."; exit 255; }
else
    [[ ! -e /run/pdh-tresor-aus ]] || nein "Er ist abgeschaltet."
    [[ ! -e /var/lib/pdh-tresor-meta/rueckspielen.pending ]] || nein "Ein Rückspielen ist noch nicht zu Ende geführt."
    case " $want " in *" soll=an "*|"  ") ;; *) nein "Er ist abgeschaltet." ;; esac
fi
stand="$(sed -n 's/^pdh-tresor stand=\(1\.[0-9]*\.[0-9]*\)$/\1/p' <<<"$db")"
if [[ -n "$stand" && "$(basename -- "$(readlink -- "$OPT/current")")" != "$stand" ]]; then
    p="$OPT/$stand/vaultwarden"
    [[ -x "$p" && ! -L "$p" && "$(stat -c %u:%g -- "$p")" == 0:0 ]] || nein "Die Datenbank ist auf dem Stand von $stand, dieses Programm liegt hier noch nicht bereit."
    ln -sfn -- "$stand" "$OPT/.current.neu" && mv -fT -- "$OPT/.current.neu" "$OPT/current" || nein "Das passende Programm ließ sich nicht einsetzen."
    echo "Programm $stand passend zur Datenbank eingesetzt."
fi
exit 0
EOF
}
unit_write() {
    gate_write
    put_file "$UNIT" root:root 0644 <<EOF
# PDH-verwaltet: pdh-tresor
[Unit]
Description=PDH Kennwort-Tresor (Vaultwarden, nur auf 127.0.0.1)
After=network-online.target postgresql.service
Wants=network-online.target

[Service]
User=$NAME
Group=$NAME
EnvironmentFile=$ENVF
WorkingDirectory=$VAR
ExecCondition=+$GATE
ExecStart=$OPT/current/vaultwarden
Restart=on-failure
RestartSec=10
TimeoutStopSec=8
UMask=0077
LimitNOFILE=65536
NoNewPrivileges=true
CapabilityBoundingSet=
AmbientCapabilities=
ProtectSystem=strict
ReadWritePaths=$VAR
InaccessiblePaths=-$BAK -$META
ProtectHome=true
PrivateTmp=true
PrivateDevices=true
ProtectHostname=true
ProtectClock=true
ProtectKernelTunables=true
ProtectKernelModules=true
ProtectKernelLogs=true
ProtectControlGroups=true
ProtectProc=invisible
ProcSubset=pid
RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6
RestrictNamespaces=true
RestrictRealtime=true
RestrictSUIDSGID=true
RemoveIPC=true
LockPersonality=true
MemoryDenyWriteExecute=true
SystemCallArchitectures=native
SystemCallFilter=@system-service
SystemCallFilter=~@privileged @resources

[Install]
WantedBy=multi-user.target
EOF
}
meta_new() {
    # Ordner und Kennzeichen erscheinen in einem Schritt: Ein Abbruch dazwischen hinterließe sonst einen fremden Ordner
    rm -f -- "$META.neu/managed"; rmdir -- "$META.neu" 2>/dev/null || true
    install -d -o root -g root -m 0700 "$META.neu"
    printf 'PDH-verwaltet: pdh-tresor\n' | put_file "$META.neu/managed" root:root 0600
    mv -T -- "$META.neu" "$META"
    sync -f "$META"
    own=1
}
need_own() { [[ "$own" == 1 && -e "$UNIT" ]] || fail "Der Kennwort-Tresor ist auf diesem Server nicht eingerichtet."; }
`

const vaultRecoverInner = vaultHelpers + `[[ "$own" == 1 ]] || exit 0
recover_first
`

// vaultInstallInner: einrichten oder Einstellungen neu schreiben; mehrfach ausführbar. Standardeingabe = tresor.env ohne
// Datenbank-Adresse. Startet der Dienst mit neuen Einstellungen nicht, kommen die alten zurück.
const vaultInstallInner = vaultHelpers + `V="$PDH_TRESOR_VERSION"
version_ok "$V" || fail "ungültige Version"
NEWENV="$(cat)"
[[ -n "$NEWENV" ]] || fail "Es kamen keine Einstellungen an."
command -v curl >/dev/null || fail "Das Programm curl fehlt."
command -v psql >/dev/null && command -v pg_dump >/dev/null || fail "Auf diesem Server gibt es kein PostgreSQL. Der Tresor braucht die Datenbank des PDH auf demselben Server."
[[ "$(sql "SELECT pg_is_in_recovery()")" == f ]] || fail "Die Datenbank auf diesem Server ist nur lesbar."
if [[ "$own" == 0 && -n "$(soll)" ]]; then
    # Die Datenbank kennt den Tresor schon: übernommener oder wiederaufgebauter Server
    if [[ -e "$UNIT" ]]; then grep -q "PDH-verwaltet" "$UNIT" || fail "$UNIT gehört nicht zum PDH. Es wurde nichts verändert."; fi
    meta_new
elif [[ "$own" == 0 ]]; then
    for d in "$UNIT" "$CONF" "$VAR" "$VAR.neu" "$VAR.alt" "$META" "$BAK"; do
        if [[ "$d" == "$CONF" && -d "$d" && "$(ls -A -- "$d")" == .pdh-mirror-id ]]; then continue; fi # blieb beim Entfernen
        if [[ -e "$d" ]]; then fail "$d existiert und gehört nicht zum PDH. Es wurde nichts verändert."; fi
    done
    if getent passwd "$NAME" >/dev/null; then fail "Der Benutzer $NAME existiert und gehört nicht zum PDH. Es wurde nichts verändert."; fi
    if getent group "$NAME" >/dev/null; then fail "Die Gruppe $NAME existiert und gehört nicht zum PDH. Es wurde nichts verändert."; fi
    if db_has "$NAME" || db_has "$NAME"_neu || db_has "$NAME"_alt || [[ "$(sql "SELECT count(*) FROM pg_roles WHERE rolname = '$NAME'")" != 0 ]]; then
        fail "Datenbank oder Rolle $NAME existieren und gehören nicht zum PDH. Es wurde nichts verändert."
    fi
    meta_new
elif [[ -e "$UNIT" ]]; then
    recover_first
fi
[[ -x "$OPT/$V/vaultwarden" ]] && owner_ok "$OPT" && owner_ok "$OPT/$V" && owner_ok "$OPT/$V/vaultwarden" || fail "Das geprüfte Programm $V liegt nicht bereit."
DBV="$(db_version)" || fail "Die Datenbank antwortet nicht. Es wurde nichts verändert."
if [[ -n "$DBV" ]] && older "$V" "$DBV"; then fail "Die Datenbank ist schon auf dem Stand von $DBV. Eine ältere Version ($V) startet darauf nicht sicher."; fi
if [[ -e "$UNIT" && "$(current)" != "$V" ]]; then fail "Es läuft Version $(current). Für eine andere Version bitte das Update benutzen."; fi
echo "### Benutzer, Ordner und Datenbank"
getent group "$NAME" >/dev/null || groupadd --system "$NAME"
getent passwd "$NAME" >/dev/null || useradd --system --no-create-home --home-dir "$VAR" --shell /usr/sbin/nologin -g "$NAME" "$NAME"
install -d -o "$NAME" -g "$NAME" -m 0700 "$VAR"
install -d -o root -g root -m 0700 "$BAK"
install -d -o root -g root -m 0711 "$CONF" # betretbar, damit „config.json fehlt“ feststellbar ist; tresor.env ist 0600
if [[ "$(sql "SELECT count(*) FROM pg_roles WHERE rolname = '$NAME'")" == 0 ]]; then
    sql "CREATE ROLE $NAME LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOINHERIT"
fi
db_has "$NAME" || sql "CREATE DATABASE $NAME OWNER $NAME TEMPLATE template0 ENCODING 'UTF8'"
sql "REVOKE ALL ON DATABASE $NAME FROM PUBLIC"
DBPORT="$(sql "SHOW port")"
[[ "$DBPORT" =~ ^[0-9]+$ ]] || fail "Der Anschluss der Datenbank ist nicht lesbar."
runuser -u "$NAME" -- psql -X -At -h /run/postgresql -p "$DBPORT" -d "$NAME" -c "SELECT 1" >/dev/null || fail "Der Benutzer $NAME kommt nicht über den lokalen Socket an seine Datenbank. In pg_hba.conf muss für lokale Verbindungen „peer“ gelten (Zeile: local $NAME $NAME peer)."
echo "### Einstellungen schreiben"
fresh=1
if [[ -e "$ENVF" && -e "$UNIT" ]]; then
    fresh=0
    put_file "$META/tresor.env.alt" root:root 0600 < "$ENVF"
    if want_run; then journal einstellen an; else journal einstellen aus; fi
fi
printf '# PDH-verwaltet: pdh-tresor\n%s\nDATABASE_URL="postgresql://%s@/%s?host=/run/postgresql&port=%s"\n' "$NEWENV" "$NAME" "$NAME" "$DBPORT" | put_file "$ENVF" root:root 0600
unset NEWENV
unit_write
use_version "$V"
set_db_version "$V" # vor dem Start: Er kann die Tabellen schon umstellen
systemctl daemon-reload
switch_on
echo "### Dienst starten"
stop_service
start_service
if ! healthy "$V"; then
    last_log
    if [[ "$fresh" == 0 ]]; then
        put_file "$ENVF" root:root 0600 < "$META/tresor.env.alt"
        stop_service; start_service
        if healthy "$V"; then
            settings_off; settle; journal_end einstellen; rm -f -- "$META/tresor.env.alt"
            fail "Mit den neuen Einstellungen startet der Tresor nicht. Die vorherigen gelten wieder."
        fi
        fail "Mit den neuen Einstellungen startet der Tresor nicht, mit den vorherigen auch nicht."
    fi
    systemctl disable --now pdh-tresor.service >/dev/null 2>&1 || true
    soll_set aus || true
    fail "Der Dienst pdh-tresor antwortet nicht."
fi
if [[ "$fresh" == 0 ]]; then journal_end einstellen; fi
rm -f -- "$META/tresor.env.alt"
echo "### fertig: Version $V läuft, nur auf diesem Server erreichbar"
`

// vaultStartInner: für das Einschalten. Abschalten braucht kein Skript (vaultShut): Es muss immer gehen.
const vaultStartInner = vaultHelpers + `need_own
recover_first
unit_write
systemctl daemon-reload
switch_on
systemctl is-active --quiet pdh-tresor.service || start_service
healthy "$(current)" || { last_log; fail "Der Dienst pdh-tresor antwortet nicht."; }
`

// vaultBackupInner: PDH_TRESOR_ARG = Art (taeglich, hand).
const vaultBackupInner = vaultHelpers + `need_own
recover_first
case "$PDH_TRESOR_ARG" in taeglich|hand) ;; *) fail "ungültige Art" ;; esac
backup "$PDH_TRESOR_ARG" || fail "Die Sicherung ist fehlgeschlagen."
prune_all
`

// vaultUpdateInner: PDH_TRESOR_VERSION = Ziel, geprüft abgelegt.
const vaultUpdateInner = vaultHelpers + `need_own
recover_first
TO="$PDH_TRESOR_VERSION"
FROM="$(current)"
version_ok "$TO" && version_ok "$FROM" || fail "ungültige Version"
[[ -x "$OPT/$TO/vaultwarden" ]] && owner_ok "$OPT" && owner_ok "$OPT/$TO" && owner_ok "$OPT/$TO/vaultwarden" || fail "Das geprüfte Programm $TO liegt nicht bereit."
[[ "$TO" != "$FROM" ]] || fail "Version $TO läuft schon."
DBV="$(db_version)" || fail "Die Datenbank antwortet nicht. Es wurde nichts verändert."
if older "$TO" "$FROM" || older "$TO" "$DBV"; then fail "Version $TO ist älter als der Stand der Datenbank ($DBV). Zurück geht es nur über eine Sicherung."; fi
echo "### Update von $FROM auf $TO: anhalten und sichern"
journal update "sichern $FROM $TO -"
stop_service
if ! backup update; then
    start_service
    healthy "$FROM" || fail "Die Sicherung ist fehlgeschlagen und Version $FROM startet nicht."
    settle
    journal_end update
    fail "Die Sicherung ist fehlgeschlagen. Version $FROM läuft weiter."
fi
journal update "tauschen $FROM $TO $BACKUP"
echo "### Programm tauschen"
set_db_version "$TO"
use_version "$TO"
start_service
if healthy "$TO"; then
    settle
    journal_end update
    prune_programs "$TO" "$FROM"
    prune_all
    echo "### fertig: Version $TO ist eingesetzt"
    exit 0
fi
last_log
echo "### Version $TO antwortet nicht"
update_rollback "$FROM" "$BACKUP" || fail "Version $TO startet nicht, und das Zurücknehmen war unvollständig. Die Sicherung liegt unter $BAK/$BACKUP."
prune_all
fail "Version $TO startet nicht. Version $FROM und der Stand vor dem Update sind wieder eingesetzt."
`

// vaultRestoreInner: PDH_TRESOR_ARG = Ordnername der Sicherung.
const vaultRestoreInner = vaultHelpers + `need_own
recover_first
B="$PDH_TRESOR_ARG"
KEEP="$B"
backup_ok "$B" || fail "Die Sicherung ist unvollständig, verändert oder nicht vorhanden. Es wurde nichts verändert."
BV="$(cat -- "$BAK/$B/version")"
CUR="$(current)"
OLDV="$(db_version)" || fail "Die Datenbank antwortet nicht. Es wurde nichts verändert."
version_ok "$BV" && version_ok "$OLDV" || fail "Die Version der Sicherung ist nicht lesbar."
if older "$CUR" "$BV"; then fail "Die Sicherung stammt von Version $BV, es läuft die ältere $CUR. Bitte zuerst aktualisieren."; fi
echo "### Stand davor sichern"
journal rueckspielen "vorbereiten $BV $OLDV"
stop_service
if ! backup vorher; then
    start_service; settle; journal_end rueckspielen
    fail "Der jetzige Stand ließ sich nicht sichern. Es wurde nichts zurückgespielt."
fi
echo "### Sicherung $B vorbereiten"
if ! { db_prepare "$B" "$CUR" && end_sessions && rm -rf -- "$VAR.neu" && install -d -o "$NAME" -g "$NAME" -m 0700 "$VAR.neu" \
    && runuser -u "$NAME" -- tar -C "$VAR.neu" --no-same-owner -xzf - < "$BAK/$B/daten.tar.gz" && mirror_id; }; then
    restore_clean; start_service; settle; journal_end rueckspielen
    fail "Die Sicherung ließ sich nicht laden. Es gilt weiter der bisherige Stand."
fi
sync
journal rueckspielen "tauschen $BV $OLDV"
echo "### Tauschen"
restore_swap || fail "Das Tauschen ist fehlgeschlagen. Beim nächsten Auftrag wird es zu Ende geführt."
start_service
if ! healthy "$CUR"; then
    last_log
    restore_undo "$BV" "$OLDV" && healthy "$CUR" || fail "Der Tresor startet nicht mehr. Der Stand davor liegt unter $BAK/$BACKUP."
    settle; journal_end rueckspielen; restore_clean; prune_all
    fail "Mit der Sicherung startet der Tresor nicht. Der Stand davor gilt wieder."
fi
settle
journal_end rueckspielen
restore_clean
prune_all
echo "### fertig: Der Stand der Sicherung $B ist eingesetzt, alle Personen melden sich neu an. Der Stand davor liegt als $BACKUP bereit."
`

// vaultRemoveInner: Dienst, Programme und Einstellungen weg. Datenbank, Dateien, Sicherungen und Besitznachweis bleiben:
// Ein erneutes Einrichten findet alles wieder. Lässt sich ein halber Auftrag nicht aufräumen (das Programm startet nicht mehr),
// geht es trotzdem: Außer mitten im Tausch beim Rückspielen gehören Datenbank und Dateien zusammen, und beide werden gesichert.
const vaultRemoveInner = vaultHelpers + `if [[ "$own" == 0 ]]; then echo "### Nichts zu entfernen: Es ist kein vom PDH eingerichteter Tresor vorhanden"; exit 0; fi
leave=0
if [[ -e "$UNIT" ]]; then
    grep -q "PDH-verwaltet" "$UNIT" || fail "$UNIT gehört nicht zum PDH. Es wurde nichts entfernt."
    if ! ( recover ); then
        if [[ -f "$META/rueckspielen.pending" ]] && ! grep -q '^vorbereiten ' "$META/rueckspielen.pending"; then
            fail "Ein Rückspielen ist mitten im Tausch stehen geblieben; ohne Datenverlust lässt sich der Dienst so nicht entfernen. Der nächste Schritt: im Protokoll „Kennwort-Tresor“ die Ursache nachsehen und beheben (oft voller Datenträger oder angehaltenes PostgreSQL), dann erneut entfernen. Es wurde nichts entfernt."
        fi
        echo "### Der unterbrochene Auftrag lässt sich nicht aufräumen. Der jetzige Stand wird gesichert und bleibt liegen."
        leave=1
    fi
    stop_service
    if [[ "$leave" == 1 && -f "$META/update.pending" ]]; then read -r phase a b KEEP < "$META/update.pending" || KEEP=""; fi # die Sicherung vor dem Update
    backup hand || fail "Vor dem Entfernen ließ sich keine Sicherung anlegen. Es wurde nichts entfernt. Der nächste Schritt: Platz auf dem Datenträger und PostgreSQL prüfen, dann erneut entfernen."
    prune_all
    if [[ "$leave" == 1 ]]; then
        if [[ -f "$META/rueckspielen.pending" ]]; then restore_clean; fi
        pending_weg
        sync -f "$META"
    fi
    systemctl disable pdh-tresor.service >/dev/null 2>&1 || true
    rm -f -- "$UNIT"
    systemctl daemon-reload
fi
soll_set entfernt || echo "HINWEIS: Das Entfernen ließ sich in der Datenbank nicht vermerken."
rm -f -- "$ENVF" # der leere Ordner bleibt: Seine Kennung braucht die Datei-Spiegelung nach einem neuen Einrichten
[[ -f "$CONF/.pdh-mirror-id" ]] || rmdir -- "$CONF" 2>/dev/null || true
rm -f -- "$OPT/current" "$OPT/.current.neu"
rm -rf -- "$OPT/.sigstore"
rm -f -- "$OPT/.pdh" "$GATE"
prune_programs - -
rmdir -- "$OPT" 2>/dev/null || true
echo "### fertig: Dienst, Programm und Einstellungen sind entfernt. Datenbank $NAME, $VAR und $BAK bleiben erhalten."
`

// ── Im Verbund ────────────────────────────────────────────────────────────

// vaultUnitInner frischt nur die Einheit und die Startprüfung auf; der Dienst läuft weiter.
const vaultUnitInner = vaultHelpers + `need_own
if db_has "$NAME"; then
    v="$(db_version)" || fail "Die Datenbank antwortet nicht."
    if version_ok "$v"; then set_db_version "$v"; fi
fi
unit_write
systemctl daemon-reload
`

// vaultStandbyInner: am passiven Server bereitstellen, mehrfach ausführbar. PDH_TRESOR_VERSION = Stand der Tabellen,
// PDH_TRESOR_ARG = „Benutzernummer:Gruppennummer“ des aktiven Servers. An der Datenbank ändert es nichts.
const vaultStandbyInner = vaultHelpers + `V="$PDH_TRESOR_VERSION"
version_ok "$V" || fail "ungültige Version"
[[ "$PDH_TRESOR_ARG" =~ ^[1-9][0-9]*:[1-9][0-9]*$ ]] || fail "ungültige Nummern"
IFS=: read -r u g <<<"$PDH_TRESOR_ARG"
# Am aktiven nur, wenn hier noch gar nichts eingerichtet ist (Übernahme, bevor alles bereitlag)
[[ "$(sql "SELECT pg_is_in_recovery()")" == t || ! -e "$UNIT" ]] || fail "Dieser Server ist nicht der passive. Es wurde nichts verändert."
[[ -x "$OPT/$V/vaultwarden" ]] && owner_ok "$OPT" && owner_ok "$OPT/$V" && owner_ok "$OPT/$V/vaultwarden" || fail "Das geprüfte Programm $V liegt nicht bereit."
if [[ -e "$UNIT" ]]; then
    grep -q "PDH-verwaltet" "$UNIT" || fail "$UNIT gehört nicht zum PDH. Es wurde nichts verändert."
    systemctl disable pdh-tresor.service >/dev/null 2>&1 || true
    stop_service
fi
have="$(getent group "$NAME" | cut -d: -f3)" || have=""
if [[ -z "$have" ]]; then
    if getent group "$g" >/dev/null; then fail "Die Gruppennummer $g des Tresors ist auf diesem Server schon vergeben ($(getent group "$g" | cut -d: -f1))."; fi
    groupadd --system -g "$g" "$NAME"
elif [[ "$have" != "$g" ]]; then
    fail "Die Gruppe $NAME hat hier die Nummer $have, am aktiven Server $g. Bitte angleichen."
fi
have="$(id -u "$NAME" 2>/dev/null)" || have=""
if [[ -z "$have" ]]; then
    if getent passwd "$u" >/dev/null; then fail "Die Benutzernummer $u des Tresors ist auf diesem Server schon vergeben ($(getent passwd "$u" | cut -d: -f1))."; fi
    useradd --system --no-create-home --home-dir "$VAR" --shell /usr/sbin/nologin -u "$u" -g "$NAME" "$NAME"
elif [[ "$have" != "$u" ]]; then
    fail "Der Benutzer $NAME hat hier die Nummer $have, am aktiven Server $u. Bitte angleichen."
fi
[[ "$own" == 1 ]] || meta_new
install -d -o "$NAME" -g "$NAME" -m 0700 "$VAR"
install -d -o root -g root -m 0700 "$BAK"
install -d -o root -g root -m 0711 "$CONF"
# Halbe Aufträge aus der Zeit als aktiver Server: Die Datenbank folgt jetzt dem anderen
pending_weg
rm -rf -- "$VAR.neu" "$VAR.alt"
sync -f "$META"
unit_write
P="$(current)"
use_version "$V"
if [[ -n "$P" && "$P" != "$V" ]]; then prune_programs "$V" "$P"; fi
printf '%s\n' "$V" | put_file "$META/db-version" root:root 0600
systemctl daemon-reload
echo "### Version $V liegt bereit"
`

// vaultStandbyBackupInner: tägliche Sicherung am passiven Server, gelesen aus der mitlaufenden Kopie der Datenbank.
// Fehlen hier noch Dateien, wartet sie; gibt es seit einem Tag gar keine, entsteht eine als unvollständig gekennzeichnete.
// Hält sie das Einspielen der Datenbank auf, bricht sie ab: Ein Rollentausch darf nie auf sie warten.
const vaultStandbyBackupInner = vaultHelpers + `need_own
n="$(fehlen_hier)" || fail "Die Liste der Anhänge ist nicht lesbar."
if (( n > 0 )) && [[ -n "$(find "$BAK" -mindepth 1 -maxdepth 1 -type d -name '[0-9]*-taeglich' -mmin -1380 -print -quit)" ]]; then
    fail "Zu $n Anhängen fehlt auf diesem Server noch die Datei. Die Sicherung wird nachgeholt."
fi
( trap - EXIT
  while sleep 1; do
    sql "SELECT count(pg_terminate_backend(d.pid)) FROM pg_stat_activity d WHERE d.datname = '$NAME' AND d.application_name = 'pg_dump' AND EXISTS (SELECT 1 FROM pg_stat_activity s WHERE s.backend_type = 'startup' AND (s.wait_event_type IN ('Lock', 'BufferPin') OR s.wait_event LIKE 'RecoveryConflict%'))" || true
  done ) >/dev/null 2>&1 8>&- 9>&- &
wache=$!
ok=1
backup taeglich || ok=0
kill "$wache" 2>/dev/null || true
[[ "$ok" == 1 ]] || fail "Die Sicherung ist fehlgeschlagen."
prune_all
[[ ! -e "$BAK/$BACKUP/fehlend" ]] || fail "Die Sicherung ist unvollständig: Zu $(cat -- "$BAK/$BACKUP/fehlend") Anhängen fehlt auf diesem Server die Datei."
`

// vaultStandbyGoneInner: Am aktiven Server wurde der Dienst entfernt. Dateien und Sicherungen bleiben auch hier.
const vaultStandbyGoneInner = vaultHelpers + `[[ "$own" == 1 ]] || exit 0
if [[ -e "$UNIT" ]]; then
    grep -q "PDH-verwaltet" "$UNIT" || fail "$UNIT gehört nicht zum PDH. Es wurde nichts entfernt."
    systemctl disable pdh-tresor.service >/dev/null 2>&1 || true
    stop_service
    rm -f -- "$UNIT"
    systemctl daemon-reload
fi
rm -f -- "$ENVF" "$OPT/current" "$OPT/.current.neu" "$OPT/.pdh" "$GATE"
[[ -f "$CONF/.pdh-mirror-id" ]] || rmdir -- "$CONF" 2>/dev/null || true
rm -rf -- "$OPT/.sigstore"
prune_programs - -
rmdir -- "$OPT" 2>/dev/null || true
`

// vaultMovedInner: nach einem Wechsel am neuen aktiven Server. Läuft der Dienst, und sind alle Dateien mitgekommen?
const vaultMovedInner = vaultHelpers + `need_own
if want_run; then
    systemctl is-active --quiet pdh-tresor.service || start_service
    V="$(db_version)" || fail "Die Datenbank antwortet nicht."
    healthy "$V" || { last_log; fail "Der Tresor läuft nach dem Wechsel auf diesen Server nicht."; }
fi
# Reste eines Auftrags, der am anderen Server abgebrochen ist
db_drop "$NAME"_neu || true
ALT_HINWEIS=1 alt_weg || true
n="$(fehlen_hier)" || fail "Die Liste der Anhänge ist nicht lesbar."
printf '%s\n' "$n" | put_file "$META/fehlende-dateien" root:root 0600
if (( n > 0 )); then echo "### Zu $n Anhängen fehlt die Datei"; else echo "### Alle Dateien sind da"; fi
`
