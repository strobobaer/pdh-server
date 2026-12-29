package main

// Zwischenspeicher Valkey einrichten (Entwurf docs/superpowers/specs/2026-12-19-valkey-zwischenspeicher-design.md,
// Abschnitt 4 und 9). Muster wie /v1/ha/install: POST startet im Hintergrund, GET liefert den Stand.
//
//	POST /v1/valkey/install {"password":"…","instance":"…"}  Paket „valkey-server“ des Betriebssystems installieren,
//	                                                      eigenen Dienst „valkey-pdh“ einrichten
//	POST /v1/valkey/remove  {}                            Dienst, Einheit und Einstellungen entfernen (Paket bleibt)
//	GET  /v1/valkey/install                               Stand des letzten Laufs
//
// Der Dienst läuft als systemd-Einheit (Produktion: nie Docker), nur auf einem Unix-Socket (Gruppe pdh-valkey), mit eigenem Benutzer ohne Anmeldung,
// ACL-Benutzer „pdh“ nur für Schlüssel der eigenen Installation (pdh:v1:<Kennung>:*) mit nur fünf Befehlen (get, set, del, ping, info; kein INCR, FLUSHALL, CONFIG, DEBUG, KEYS), ohne Speichern auf die Festplatte
// (kein RDB, kein AOF), anfangs höchstens 64 MB mit Verdrängung (einstellbar: valkey_tune.go). Das Kennwort bleibt im Agenten: Auf den Host geht nur sein
// SHA-256-Wert (ACL-Zeile „#<Hash>“), nie das Kennwort selbst. Fehlt das Paket in den Paketquellen, endet der Lauf mit
// einer klaren Meldung und ändert nichts.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
)

const (
	valkeyUnsupportedMsg = "Valkey gibt es nur bei systemd-Installationen (Docker ist das Testsystem)"
	valkeyJobTimeout     = 20 * time.Minute
)

var valkeyInstanceRe = regexp.MustCompile(`^[0-9a-f]{12,32}$`)

var valkeyPasswordRe = regexp.MustCompile(`^[A-Za-z0-9]{24,128}$`)

// valkeyScriptWrapper läuft per systemd-run außerhalb des Agenten (eigener cgroup, /etc und /usr beschreibbar): Ein Neustart
// des Agenten bricht die Einrichtung nicht ab. Werte nur über Umgebungsvariablen.
const valkeyScriptWrapper = `set -euo pipefail
if command -v systemd-run >/dev/null 2>&1; then
    exec systemd-run --wait --pipe --collect --quiet --unit="pdh-valkey-job-$(date +%s)" \
        --setenv=PDH_VALKEY_HASH --setenv=PDH_VALKEY_INST bash -c "$PDH_VALKEY_SCRIPT"
fi
exec bash -c "$PDH_VALKEY_SCRIPT"
`

// Die Skripte stehen als Argument von systemd-run in der Befehlszeile: systemd ersetzt dort ${NAME} (unbekannt = leer) und
// macht aus $$ ein $, noch bevor bash läuft. Deshalb nur $NAME, nie geschweifte Klammern (TestNoSystemdExpansionInScripts).
//
// valkeyHelpers: gemeinsame Prüfungen der Skripte. Alles, was als root geschrieben wird, liegt in Ordnern, die nur root
// beschreiben kann; der Besitznachweis wird vor jeder Änderung auf Besitzer, Rechte und Links geprüft.
const valkeyHelpers = `set -euo pipefail
fail() { echo "FEHLER: $*" >&2; exit 1; }
# root:root, kein Link, für Gruppe und Andere nicht schreibbar
owner_ok() {
    [[ ! -L "$1" ]] || return 1
    local u g m
    read -r u g m <<<"$(stat -c '%u %g %a' -- "$1")" || return 1
    [[ "$u" == 0 && "$g" == 0 ]] || return 1
    (( (8#$m & 8#022) == 0 )) || return 1
}
# root-eigen (Gruppe frei), kein Link, nur für root schreibbar
root_ok() {
    [[ ! -L "$1" ]] || return 1
    local u g m
    read -r u g m <<<"$(stat -c '%u %g %a' -- "$1")" || return 1
    [[ "$u" == 0 ]] || return 1
    (( (8#$m & 8#022) == 0 )) || return 1
}
UNIT=/etc/systemd/system/valkey-pdh.service
CONF=/etc/valkey-pdh
VAR=/var/lib/valkey-pdh
META=/var/lib/pdh-valkey-meta
MARKER="$META/managed"
RUN=/run/pdh-valkey
# Immer nur ein Lauf: Die Sperre hält die Unit selbst, sie gilt also auch nach Zeitablauf oder Neustart des Agenten
exec 9>/run/pdh-valkey-job.lock
flock -n 9 || fail "Es läuft bereits ein Auftrag für Valkey. Es wurde nichts verändert."
for d in "$UNIT" "$CONF" "$VAR" "$META" "$MARKER" "$RUN"; do
    if [[ -L "$d" ]]; then fail "$d ist ein Link. Es wurde nichts verändert."; fi
done
own=0
if [[ -e "$MARKER" ]]; then
    # Besitznachweis nur gelten lassen, wenn er root gehört und niemand sonst schreiben kann
    owner_ok "$META" && owner_ok "$MARKER" || fail "Der Besitznachweis $MARKER gehört nicht root oder ist für andere beschreibbar. Es wurde nichts verändert."
    [[ -f "$MARKER" ]] && grep -q "^PDH-verwaltet: valkey-pdh$" "$MARKER" && own=1
fi
user_uid=""; group_gid=""
if [[ "$own" == 1 ]]; then
    user_uid="$(sed -n 's/^user_uid=//p' "$MARKER" | head -n1)"
    group_gid="$(sed -n 's/^group_gid=//p' "$MARKER" | head -n1)"
fi
`

// valkeyJournal: Vor dem ersten Austausch liegen Kopien beider Dateien und der alte Stand in $META (root-eigen). Bleibt
// „tune.pending“ liegen (Neustart des Rechners, Kill, unvollständiger Rückweg), holt der nächste Auftrag bzw. der Start des
// Agenten unter derselben Sperre den alten Stand zurück. Alle Wartezeiten zählen gegen eine gemeinsame Frist (within).
const valkeyJournal = `VKPASS="" # setzt nur der Umstell-Auftrag
SOCK="$RUN/valkey.sock"
within() { # Ende(SECONDS) Höchstdauer Befehl…
    local s=$(( $1 - SECONDS )) max="$2"
    shift 2
    (( s > 0 )) || return 124
    (( s < max )) || s="$max"
    timeout -k 1 "$s" "$@"
}
info() {
    REDISCLI_AUTH="$VKPASS" timeout -k 1 2 valkey-cli -s "$SOCK" --user pdh --no-auth-warning info memory 2>/dev/null | tr -d '\r'
}
loaded() { # MB Verfahren: meldet der laufende Dienst genau diese Werte?
    local i
    i="$(info)" || return 1
    grep -qx "maxmemory:$(( $1 * 1048576 ))" <<<"$i" && grep -qx "maxmemory_policy:$2" <<<"$i"
}
running() { within "$1" 2 systemctl is-active --quiet valkey-pdh.service && [[ -S "$SOCK" ]]; }
healthy() { # Ende MB Verfahren – ohne Kennwort (Start des Agenten) zählt nur, dass der Dienst läuft
    while (( SECONDS < $1 )); do
        if running "$1"; then
            sleep 1
            if running "$1"; then
                [[ -z "$VKPASS" ]] && return 0
                loaded "$2" "$3" && return 0
            fi
        fi
        sleep 0.25
    done
    return 1
}
restart() { # Ende
    within "$1" 2 systemctl reset-failed valkey-pdh.service >/dev/null 2>&1
    within "$1" 8 systemctl restart valkey-pdh.service
}
put_copy() { # Quelle Ziel: atomar über eine temporäre Datei im Zielordner
    local t
    t="$(mktemp "$(dirname "$2")/.neu.XXXXXX")" && cp -p -- "$1" "$t" && mv -f -- "$t" "$2"
}
journal_begin() { # alte-MB altes-Verfahren
    cp -p -- "$CONF/valkey-pdh.conf" "$META/tune.conf"
    cp -p -- "$UNIT" "$META/tune.unit"
    printf '%s %s\n' "$1" "$2" > "$META/tune.pending.neu"
    sync
    mv -f -- "$META/tune.pending.neu" "$META/tune.pending"
    sync
}
# Marke und Kopien verfallen erst, wenn Dateien und Ordner auf der Platte sind (sync -- meldet Fehler).
# Zuerst die Marke: ohne sie gelten die Kopien als verbraucht.
journal_end() {
    local p
    for p in "$CONF/valkey-pdh.conf" "$UNIT" "$CONF" "$(dirname "$UNIT")"; do
        [[ ! -e "$p" ]] || sync -- "$p" || return 1
    done
    rm -f -- "$META/tune.pending" "$META/tune.pending.neu"
    sync -- "$META" || return 1
    rm -f -- "$META/tune.conf" "$META/tune.unit"
}
# Rückweg in höchstens 18 s (die Unit wird 25 s nach dem Abbruch hart beendet). 0 = läuft mit dem alten Stand,
# 1 = Dateien zurück, Dienst nicht bestätigt, 2 = Dateien nicht zurückgeholt.
journal_restore() {
    local end=$(( SECONDS + 18 )) ok=0 omb="" opol=""
    read -r omb opol < "$META/tune.pending" || return 2
    [[ "$omb" =~ ^[0-9]+$ && -n "$opol" && -f "$META/tune.conf" && ! -L "$META/tune.conf" && -f "$META/tune.unit" && ! -L "$META/tune.unit" ]] || return 2
    put_copy "$META/tune.conf" "$CONF/valkey-pdh.conf" || return 2
    put_copy "$META/tune.unit" "$UNIT" || return 2
    within "$end" 5 systemctl daemon-reload || ok=1
    restart "$end" || ok=1
    healthy "$end" "$omb" "$opol" || ok=1
    return "$ok"
}
journal_recover() {
    [[ -f "$META/tune.pending" && ! -L "$META/tune.pending" ]] || return 0
    local rc=0
    journal_restore || rc=$?
    (( rc == 0 )) || return "$rc"
    journal_end || return 2
    echo "### Ein unterbrochenes Umstellen wurde zurückgenommen: Die vorherigen Einstellungen sind wieder eingetragen."
}
`

// valkeyRecoverInner: beim Start des Agenten ein unterbrochenes Umstellen zurücknehmen.
const valkeyRecoverInner = valkeyHelpers + valkeyJournal + `read -r VKPASS || true
[[ "$own" == 1 ]] || exit 0
journal_recover || fail "Ein unterbrochenes Umstellen ließ sich nicht vollständig zurücknehmen (systemctl status valkey-pdh). Sicherungen: $META/tune.conf und $META/tune.unit."
`

// valkeyInstallInner: Installation und Einrichtung; mehrfach ausführbar (richtet neu ein und leert dabei den Speicher).
// Berührt nur die EIGENE Einheit valkey-pdh (eigener Benutzer, eigene Gruppe pdh-valkey, eigene Ordner, Unix-Socket statt
// TCP-Port). Den Paketdienst valkey-server lässt es unangetastet. Der Besitznachweis (Marke) liegt in einem Ordner, den nur
// root beschreiben kann (/var/lib/pdh-valkey-meta) – nie im Arbeitsordner des Dienstkontos. Als root wird nichts per Pfad in
// Ordnern angefasst, die das Dienstkonto beschreiben kann (/var/lib/valkey-pdh); Links werden vorher ausgeschlossen.
// Dateien werden nur atomar ersetzt (temporäre Datei im root-eigenen Ordner, dann mv).
// Hinweis: systemd übernimmt das RuntimeDirectory /run/pdh-valkey, ändert dessen Besitzer rekursiv und löscht es beim Stoppen.
// Deshalb bricht die Erstinstallation ab, wenn es schon existiert und nicht zu unserer Einheit gehört.
const valkeyInstallInner = valkeyHelpers + valkeyJournal + `HASH="$PDH_VALKEY_HASH"
INST="$PDH_VALKEY_INST"
[[ "$HASH" =~ ^[0-9a-f]{64}$ ]] || fail "ungültiger Kennwort-Wert"
[[ "$INST" =~ ^[0-9a-f]{12,32}$ ]] || fail "ungültige Installationskennung"
BIN=/usr/bin/valkey-server
SOCK=/run/pdh-valkey/valkey.sock
if [[ "$own" == 0 ]]; then
    for d in "$UNIT" "$CONF" "$VAR" "$META"; do
        if [[ -e "$d" ]]; then fail "$d existiert und gehört nicht zum PDH. Es wurde nichts verändert."; fi
    done
    if getent passwd valkey-pdh >/dev/null; then fail "Der Benutzer valkey-pdh existiert und gehört nicht zum PDH. Es wurde nichts verändert."; fi
    if getent group pdh-valkey >/dev/null; then fail "Die Gruppe pdh-valkey existiert und gehört nicht zum PDH. Es wurde nichts verändert."; fi
    if [[ -e "$RUN" ]]; then
        fail "$RUN existiert schon und gehört nicht zum PDH. Beim Start übernimmt systemd dieses Verzeichnis (Besitzer rekursiv geändert, beim Stoppen gelöscht). Es wurde nichts verändert."
    fi
else
    if [[ -e "$UNIT" ]] && ! grep -q "PDH-verwaltet" "$UNIT"; then fail "$UNIT gehört nicht zum PDH. Es wurde nichts verändert."; fi
    if [[ -e "$CONF" ]]; then root_ok "$CONF" || fail "$CONF gehört nicht root oder ist für andere beschreibbar. Es wurde nichts verändert."; fi
    if [[ -e "$RUN" && "$(stat -c '%U %G' -- "$RUN")" != "valkey-pdh pdh-valkey" ]]; then
        fail "$RUN gehört nicht zu unserem Dienst. Es wurde nichts verändert."
    fi
fi
# Ein unterbrochenes Umstellen zuerst zurücknehmen; startet der Dienst nicht, richtet dieser Lauf ihn ohnehin neu ein
if [[ "$own" == 1 ]]; then
    rc=0
    journal_recover || rc=$?
    if (( rc == 1 )); then journal_end || fail "Die Einstellungen ließen sich nicht sicher schreiben. Es wurde nichts weiter verändert."; elif (( rc != 0 )); then fail "Ein unterbrochenes Umstellen ließ sich nicht zurücknehmen. Sicherungen: $META/tune.conf und $META/tune.unit."; fi
fi
if [[ ! -x "$BIN" ]]; then
    command -v apt-get >/dev/null 2>&1 || fail "Dieses System hat keinen apt-Paketmanager. Valkey bitte von Hand installieren oder einen externen Valkey eintragen."
    export DEBIAN_FRONTEND=noninteractive
    echo "### Paketlisten aktualisieren"
    apt-get update -qq || echo "Hinweis: Die Paketlisten ließen sich nicht ganz aktualisieren – es wird mit dem vorhandenen Stand geprüft."
    cand="$(LC_ALL=C apt-cache policy valkey-server 2>/dev/null | awk '/Candidate:/ {print $2}')"
    if [[ -z "$cand" || "$cand" == "(none)" ]]; then
        fail "Das Paket „valkey-server“ ist in den Paketquellen dieses Servers nicht vorhanden. Es wurde nichts verändert. Bitte die Paketquellen des Betriebssystems prüfen (apt-cache policy valkey-server) oder einen externen Valkey eintragen."
    fi
    echo "### Paket valkey-server $cand installieren"
    apt-get install -y --no-install-recommends valkey-server
fi
[[ -x "$BIN" ]] || fail "$BIN wurde nicht gefunden"
if ! getent group pdh-valkey >/dev/null; then
    groupadd --system pdh-valkey
    group_gid="$(getent group pdh-valkey | cut -d: -f3)"
fi
if ! getent passwd valkey-pdh >/dev/null; then
    useradd --system --no-create-home --home-dir "$VAR" --shell /usr/sbin/nologin -g pdh-valkey valkey-pdh
    user_uid="$(id -u valkey-pdh)"
fi
# Besitznachweis: nur root kann ihn schreiben; UID und GID werden festgehalten, damit nur das eigene Konto gelöscht wird
install -d -o root -g root -m 0755 "$META"
owner_ok "$META" || fail "$META gehört nicht root oder ist für andere beschreibbar."
tmp="$(mktemp "$META/.managed.XXXXXX")"
printf 'PDH-verwaltet: valkey-pdh\nuser_uid=%s\ngroup_gid=%s\n' "$user_uid" "$group_gid" > "$tmp"
chown root:root "$tmp"; chmod 0644 "$tmp"
mv -f -- "$tmp" "$MARKER"
install -d -o root -g pdh-valkey -m 0750 "$CONF"
install -d -o valkey-pdh -g pdh-valkey -m 0750 "$VAR"
# Ersetzt eine Datei atomar: temporäre Datei im (root-eigenen) Zielordner, Ziel vorher als Nicht-Link geprüft, dann mv.
put_file() { # Ziel Besitzer:Gruppe Rechte  (Inhalt von der Standardeingabe)
    local dest="$1" own_="$2" mode="$3" t
    [[ ! -L "$dest" ]] || fail "$dest ist ein Link"
    t="$(mktemp "$(dirname "$dest")/.neu.XXXXXX")"
    cat > "$t"
    chown "$own_" "$t"; chmod "$mode" "$t"
    mv -f -- "$t" "$dest"
}
# Eingestellte Speichergrenze und Verfahren (valkey_tune.go) überleben ein erneutes Einrichten
MB=64
POL=allkeys-lru
if [[ "$own" == 1 && -f "$CONF/valkey-pdh.conf" && ! -L "$CONF/valkey-pdh.conf" ]]; then
    v="$(sed -n 's/^maxmemory \([1-9][0-9]\{1,6\}\)mb$/\1/p' "$CONF/valkey-pdh.conf" | head -n1)"
    if [[ -n "$v" ]]; then MB="$v"; fi
    v="$(sed -n 's/^maxmemory-policy \([a-z-]*\)$/\1/p' "$CONF/valkey-pdh.conf" | head -n1)"
    case "$v" in allkeys-lru|allkeys-lfu|volatile-lru|volatile-ttl|noeviction) POL="$v" ;; esac
fi
MAX=$(( MB * 2 ))
(( MAX >= 128 )) || MAX=128
MEM="$MB"mb
MEMMAX="$MAX"M
echo "### Einstellungen schreiben (nur Unix-Socket, ohne Speichern auf die Festplatte)"
put_file "$CONF/users.acl" root:pdh-valkey 0640 <<EOF
user default off
user pdh on #$HASH ~pdh:v1:$INST:* resetchannels -@all +get +set +del +ping +info
EOF
put_file "$CONF/valkey-pdh.conf" root:pdh-valkey 0640 <<EOF
# PDH-verwaltet: valkey-pdh
port 0
unixsocket $SOCK
unixsocketperm 660
protected-mode yes
daemonize no
databases 1
save ""
appendonly no
dir $VAR
maxmemory $MEM
maxmemory-policy $POL
aclfile $CONF/users.acl
logfile ""
EOF
put_file "$UNIT" root:root 0644 <<EOF
# PDH-verwaltet: valkey-pdh
[Unit]
Description=PDH-Zwischenspeicher (Valkey, nur lokal per Unix-Socket, ohne Speichern)
After=network.target

[Service]
User=valkey-pdh
Group=pdh-valkey
RuntimeDirectory=pdh-valkey
RuntimeDirectoryMode=0750
ExecStart=$BIN $CONF/valkey-pdh.conf
Restart=on-failure
RestartSec=3
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
ReadWritePaths=$VAR
MemoryMax=$MEMMAX

[Install]
WantedBy=multi-user.target
EOF
# Das PDH-Dienstkonto braucht Zugriff auf den Socket (Gruppe pdh-valkey); wirksam nach dem nächsten Start des PDH-Dienstes
restart_hint=0
if getent passwd pdh >/dev/null; then
    if ! id -nG pdh | tr ' ' '\n' | grep -qx pdh-valkey; then usermod -aG pdh-valkey pdh; restart_hint=1; fi
else
    echo "Hinweis: Der Benutzer pdh wurde nicht gefunden. Das Konto, unter dem das PDH läuft, muss in die Gruppe pdh-valkey aufgenommen werden (usermod -aG pdh-valkey <Konto>)."
fi
echo "### Dienst starten"
systemctl daemon-reload
systemctl enable valkey-pdh.service >/dev/null 2>&1
systemctl restart valkey-pdh.service
ok=0
for _ in $(seq 1 40); do
    if systemctl is-active --quiet valkey-pdh.service && [[ -S "$SOCK" ]]; then ok=1; break; fi
    sleep 0.25
done
if [[ "$ok" != 1 ]]; then
    journalctl -u valkey-pdh.service -n 15 --no-pager 2>/dev/null || true
    fail "Der Dienst valkey-pdh hat den Socket $SOCK nicht angelegt"
fi
echo "### fertig: valkey-pdh läuft auf $SOCK"
if [[ "$restart_hint" == 1 ]]; then
    echo "WICHTIG: Das PDH-Dienstkonto wurde neu in die Gruppe pdh-valkey aufgenommen. Das gilt erst nach einem Neustart des PDH-Dienstes (beim nächsten Update automatisch, sonst: systemctl restart pdh)."
fi
`

// valkeyRemoveInner: nur die eigenen Dateien entfernen, die durch die root-eigene Marke ausgewiesen sind; das Paket und der
// Paketdienst valkey-server bleiben unberührt. Fehlt die Marke, endet der Lauf mit einer Meldung und löscht nichts.
// Benutzer und Gruppe werden nur gelöscht, wenn UID/GID heute noch denen entsprechen, die beim Anlegen festgehalten wurden.
// Schlägt etwas fehl, bleibt die Marke erhalten.
const valkeyRemoveInner = valkeyHelpers + valkeyJournal + `if [[ "$own" == 0 ]]; then
    for d in "$UNIT" "$CONF" "$VAR"; do
        if [[ -e "$d" ]]; then fail "$d gehört nicht zum PDH. Es wurde nichts gelöscht."; fi
    done
    echo "### Nichts zu entfernen: Es ist kein vom PDH eingerichteter Valkey vorhanden"
    exit 0
fi
if [[ -e "$UNIT" ]] && ! grep -q "PDH-verwaltet" "$UNIT"; then fail "$UNIT gehört nicht zum PDH. Es wurde nichts gelöscht."; fi
if [[ -e "$CONF" ]]; then root_ok "$CONF" || fail "$CONF gehört nicht root oder ist für andere beschreibbar. Es wurde nichts gelöscht."; fi
failed=0
echo "### Dienst valkey-pdh stoppen und entfernen"
if [[ -e "$UNIT" ]]; then
    systemctl disable --now valkey-pdh.service >/dev/null 2>&1 || true
    rm -f -- "$UNIT"
    systemctl daemon-reload
fi
rm -f -- "$CONF/users.acl" "$CONF/valkey-pdh.conf"
rmdir -- "$CONF" 2>/dev/null || echo "Hinweis: $CONF enthält weitere Dateien und bleibt bestehen"
rmdir -- "$VAR" 2>/dev/null || echo "Hinweis: $VAR ist nicht leer und bleibt bestehen"
if [[ -n "$user_uid" ]] && getent passwd valkey-pdh >/dev/null; then
    if [[ "$(id -u valkey-pdh)" == "$user_uid" && "$(getent passwd valkey-pdh | cut -d: -f6)" == "$VAR" ]]; then
        userdel valkey-pdh >/dev/null 2>&1 || { echo "FEHLER: Der Benutzer valkey-pdh ließ sich nicht löschen" >&2; failed=1; }
    else
        echo "Hinweis: Der Benutzer valkey-pdh stimmt nicht mehr mit dem angelegten überein und bleibt bestehen"
    fi
fi
if [[ -n "$group_gid" ]] && getent group pdh-valkey >/dev/null; then
    if [[ "$(getent group pdh-valkey | cut -d: -f3)" == "$group_gid" ]]; then
        if getent passwd pdh >/dev/null; then gpasswd -d pdh pdh-valkey >/dev/null 2>&1 || true; fi
        groupdel pdh-valkey >/dev/null 2>&1 || { echo "FEHLER: Die Gruppe pdh-valkey ließ sich nicht löschen" >&2; failed=1; }
    else
        echo "Hinweis: Die Gruppe pdh-valkey stimmt nicht mehr mit der angelegten überein und bleibt bestehen"
    fi
fi
if [[ "$failed" != 0 ]]; then
    fail "Das Entfernen war nicht vollständig. Der Besitznachweis bleibt erhalten; bitte erneut versuchen."
fi
journal_end || fail "Das Entfernen ließ sich nicht sicher schreiben. Der Besitznachweis bleibt erhalten; bitte erneut versuchen."
rm -f -- "$MARKER"
rmdir -- "$META" 2>/dev/null || true
echo "### fertig: Das Betriebssystem-Paket valkey-server und sein Dienst bleiben unberührt"
`

// valkeyRunFn: stdin trägt das Kennwort – nie Umgebung oder Befehlszeile.
func (a *updateAgent) valkeyRunFn() func(context.Context, string, map[string]string, string, io.Writer) error {
	if a.valkeyRun != nil {
		return a.valkeyRun
	}
	return func(ctx context.Context, script string, env map[string]string, stdin string, out io.Writer) error {
		cmd := a.hostCommandEnv(ctx, false, script, env)
		cmd.Stdin = strings.NewReader(stdin)
		cmd.WaitDelay = 5 * time.Second
		cmd.Stdout, cmd.Stderr = out, out
		return cmd.Run()
	}
}

// valkeyStart startet den Lauf im Hintergrund; immer nur einer.
func (a *updateAgent) valkeyStart(w http.ResponseWriter, inner string, env map[string]string, what string) {
	j := &a.valkey
	j.mu.Lock()
	if j.running {
		j.mu.Unlock()
		writeMountJSON(w, http.StatusConflict, map[string]any{"ok": false, "error": "Es läuft bereits ein Auftrag für Valkey"})
		return
	}
	j.running = true
	j.mu.Unlock()
	if msg := a.inetBlocks(); msg != "" {
		j.mu.Lock()
		j.running = false
		j.mu.Unlock()
		writeMountJSON(w, http.StatusLocked, map[string]any{"ok": false, "error": msg})
		return
	}
	j.mu.Lock()
	j.done, j.err = false, ""
	j.log = nil
	j.mu.Unlock()
	env["PDH_VALKEY_SCRIPT"] = inner
	run := a.valkeyRunFn()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), valkeyJobTimeout)
		defer cancel()
		err := run(ctx, valkeyScriptWrapper, env, "", j)
		j.mu.Lock()
		j.running, j.done = false, true
		if err != nil {
			j.err = what + " fehlgeschlagen: " + err.Error() + "\n\nDie letzten Zeilen der Ausgabe stehen unter „Ausgabe anzeigen“."
		}
		j.mu.Unlock()
	}()
	writeMountJSON(w, http.StatusAccepted, map[string]any{"ok": true})
}

// valkeyPending: liegt ein Umstellen halb da (Neustart des Rechners, Kill, unvollständiger Rückweg)?
func (a *updateAgent) valkeyPending() bool {
	_, err := os.Stat(pathOr(a.valkeyPendingPath, "/var/lib/pdh-valkey-meta/tune.pending"))
	return err == nil
}

// valkeyRunRecover holt den alten Stand zurück (der Aufrufer hält j.running). stdin = Kennwort, wenn bekannt: dann werden
// auch die geladenen Werte geprüft.
func (a *updateAgent) valkeyRunRecover(stdin string, out io.Writer) error {
	ctx, cancel := context.WithTimeout(context.Background(), valkeyTuneTimeout)
	defer cancel()
	return a.valkeyRunFn()(ctx, valkeyScriptWrapper, map[string]string{"PDH_VALKEY_SCRIPT": valkeyRecoverInner}, stdin, out)
}

// valkeyRecover: beim Start des Agenten, unter derselben Sperre wie jeder Auftrag.
func (a *updateAgent) valkeyRecover() {
	if !a.drSupported() || !a.valkeyPending() {
		return
	}
	j := &a.valkey
	j.mu.Lock()
	if j.running {
		j.mu.Unlock()
		return
	}
	j.running = true
	j.mu.Unlock()
	out := &limitedBuffer{}
	err := a.valkeyRunRecover("", out)
	j.mu.Lock()
	j.running = false
	j.mu.Unlock()
	if err != nil {
		log.Printf("valkey: unterbrochenes Umstellen nicht zurückgenommen: %s", lastLine(out.String()))
		return
	}
	log.Printf("valkey: unterbrochenes Umstellen zurückgenommen")
}

// valkeyInstallHandler: POST /v1/valkey/install {"password":"…","instance":"…"} → 202
func (a *updateAgent) valkeyInstallHandler(w http.ResponseWriter, r *http.Request) {
	if !a.drSupported() {
		drRefuse(w, valkeyUnsupportedMsg)
		return
	}
	var req struct {
		Password string `json:"password"`
		Instance string `json:"instance"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil {
		writeMountJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "ungültige Anfrage"})
		return
	}
	if !valkeyPasswordRe.MatchString(req.Password) {
		writeMountJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "ungültiges Kennwort (24 bis 128 Buchstaben oder Ziffern)"})
		return
	}
	if !valkeyInstanceRe.MatchString(req.Instance) {
		writeMountJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "ungültige Installationskennung"})
		return
	}
	sum := sha256.Sum256([]byte(req.Password))
	a.valkeyStart(w, valkeyInstallInner, map[string]string{
		"PDH_VALKEY_HASH": hex.EncodeToString(sum[:]),
		"PDH_VALKEY_INST": req.Instance,
	}, "Installation")
}

// valkeyRemoveHandler: POST /v1/valkey/remove → 202
func (a *updateAgent) valkeyRemoveHandler(w http.ResponseWriter, _ *http.Request) {
	if !a.drSupported() {
		drRefuse(w, valkeyUnsupportedMsg)
		return
	}
	a.valkeyStart(w, valkeyRemoveInner, map[string]string{}, "Entfernen")
}

// valkeyStatusHandler: GET /v1/valkey/install
func (a *updateAgent) valkeyStatusHandler(w http.ResponseWriter, _ *http.Request) {
	if !a.drSupported() {
		drRefuse(w, valkeyUnsupportedMsg)
		return
	}
	drJSON(w, a.valkey.status())
}
