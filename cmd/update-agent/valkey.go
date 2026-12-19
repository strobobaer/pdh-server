package main

// Zwischenspeicher Valkey einrichten (Entwurf docs/superpowers/specs/2026-12-19-valkey-zwischenspeicher-design.md,
// Abschnitt 4 und 9). Muster wie /v1/ha/install: POST startet im Hintergrund, GET liefert den Stand.
//
//	POST /v1/valkey/install {"password":"…","port":6380,"instance":"…"}  Paket „valkey-server“ des Betriebssystems installieren,
//	                                                      eigenen Dienst „valkey-pdh“ einrichten
//	POST /v1/valkey/remove  {}                            Dienst, Einheit und Einstellungen entfernen (Paket bleibt)
//	GET  /v1/valkey/install                               Stand des letzten Laufs
//
// Der Dienst läuft als systemd-Einheit (Produktion: nie Docker), nur auf 127.0.0.1, mit eigenem Benutzer ohne Anmeldung,
// ACL-Benutzer „pdh“ nur für Schlüssel der eigenen Installation (pdh:v1:<Kennung>:*) mit nur fünf Befehlen (get, set, del, ping, info; kein INCR, FLUSHALL, CONFIG, DEBUG, KEYS), ohne Speichern auf die Festplatte
// (kein RDB, kein AOF), höchstens 64 MB mit Verdrängung. Das Kennwort bleibt im Agenten: Auf den Host geht nur sein
// SHA-256-Wert (ACL-Zeile „#<Hash>“), nie das Kennwort selbst. Fehlt das Paket in den Paketquellen, endet der Lauf mit
// einer klaren Meldung und ändert nichts.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strconv"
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
        --setenv=PDH_VALKEY_HASH --setenv=PDH_VALKEY_PORT --setenv=PDH_VALKEY_INST bash -c "$PDH_VALKEY_SCRIPT"
fi
exec bash -c "$PDH_VALKEY_SCRIPT"
`

// valkeyInstallInner: Installation und Einrichtung; mehrfach ausführbar (richtet neu ein und leert dabei den Speicher).
// Berührt nur die EIGENE Einheit valkey-pdh (eigener Port, eigener Benutzer, eigene Ordner). Den Paketdienst valkey-server
// lässt es unangetastet. Eigene Dateien tragen eine Marke (PDH-verwaltet); fremde Dateien gleichen Namens werden nie
// überschrieben, der Lauf endet mit einer Meldung.
const valkeyInstallInner = `set -euo pipefail
fail() { echo "FEHLER: $*" >&2; exit 1; }
PORT="${PDH_VALKEY_PORT:-}"
HASH="${PDH_VALKEY_HASH:-}"
INST="${PDH_VALKEY_INST:-}"
[[ "$PORT" =~ ^[0-9]{4,5}$ ]] || fail "ungültiger Port"
[[ "$HASH" =~ ^[0-9a-f]{64}$ ]] || fail "ungültiger Kennwort-Wert"
[[ "$INST" =~ ^[0-9a-f]{12,32}$ ]] || fail "ungültige Installationskennung"
BIN=/usr/bin/valkey-server
UNIT=/etc/systemd/system/valkey-pdh.service
CONF=/etc/valkey-pdh
VAR=/var/lib/valkey-pdh
MARK=".pdh-managed"
# Fremde Dateien gleichen Namens nie anfassen
if [[ -e "$UNIT" ]] && ! grep -q "PDH-verwaltet" "$UNIT"; then fail "$UNIT existiert und gehört nicht zum PDH. Es wurde nichts verändert."; fi
if [[ -e "$CONF" && ! -f "$CONF/$MARK" ]]; then fail "$CONF existiert und gehört nicht zum PDH. Es wurde nichts verändert."; fi
if [[ -e "$VAR" && ! -f "$VAR/$MARK" ]]; then fail "$VAR existiert und gehört nicht zum PDH. Es wurde nichts verändert."; fi
if getent passwd valkey-pdh >/dev/null && [[ "$(getent passwd valkey-pdh | cut -d: -f6)" != "$VAR" ]]; then fail "Der Benutzer valkey-pdh existiert und gehört nicht zum PDH. Es wurde nichts verändert."; fi
if ! systemctl is-active --quiet valkey-pdh.service && (exec 3<>"/dev/tcp/127.0.0.1/$PORT") 2>/dev/null; then
    fail "Der Port $PORT ist auf diesem Server schon belegt. Es wurde nichts verändert."
fi
if [[ ! -x "$BIN" ]]; then
    command -v apt-get >/dev/null 2>&1 || fail "Dieses System hat keinen apt-Paketmanager. Valkey bitte von Hand installieren oder einen externen Valkey eintragen."
    export DEBIAN_FRONTEND=noninteractive
    echo "### Paketlisten aktualisieren"
    apt-get update -qq || echo "Hinweis: Die Paketlisten ließen sich nicht ganz aktualisieren – es wird mit dem vorhandenen Stand geprüft."
    cand="$(apt-cache policy valkey-server 2>/dev/null | awk '/Candidate:/ {print $2}')"
    if [[ -z "$cand" || "$cand" == "(none)" ]]; then
        fail "Das Paket „valkey-server“ ist in den Paketquellen dieses Servers nicht vorhanden. Es wurde nichts verändert. Bitte die Paketquellen des Betriebssystems prüfen (apt-cache policy valkey-server) oder einen externen Valkey eintragen."
    fi
    echo "### Paket valkey-server $cand installieren"
    apt-get install -y --no-install-recommends valkey-server
fi
[[ -x "$BIN" ]] || fail "$BIN wurde nicht gefunden"
getent passwd valkey-pdh >/dev/null || useradd --system --no-create-home --home-dir "$VAR" --shell /usr/sbin/nologin valkey-pdh
install -d -o valkey-pdh -g valkey-pdh -m 0750 "$VAR"
install -d -o root -g valkey-pdh -m 0750 "$CONF"
echo "### Einstellungen schreiben (nur 127.0.0.1, ohne Speichern auf die Festplatte)"
umask 027
echo "PDH-verwaltet: valkey-pdh" > "$CONF/$MARK"
echo "PDH-verwaltet: valkey-pdh" > "$VAR/$MARK"
chown valkey-pdh:valkey-pdh "$VAR/$MARK"
cat > "$CONF/users.acl" <<EOF
user default off
user pdh on #$HASH ~pdh:v1:$INST:* resetchannels -@all +get +set +del +ping +info
EOF
cat > "$CONF/valkey-pdh.conf" <<EOF
# PDH-verwaltet: valkey-pdh
bind 127.0.0.1
port $PORT
protected-mode yes
daemonize no
databases 1
save ""
appendonly no
dir $VAR
maxmemory 64mb
maxmemory-policy allkeys-lru
aclfile $CONF/users.acl
logfile ""
EOF
chown root:valkey-pdh "$CONF/users.acl" "$CONF/valkey-pdh.conf" "$CONF/$MARK"
chmod 0640 "$CONF/users.acl" "$CONF/valkey-pdh.conf" "$CONF/$MARK"
cat > "$UNIT" <<EOF
# PDH-verwaltet: valkey-pdh
[Unit]
Description=PDH-Zwischenspeicher (Valkey, nur lokal, ohne Speichern)
After=network.target

[Service]
User=valkey-pdh
Group=valkey-pdh
ExecStart=$BIN $CONF/valkey-pdh.conf
Restart=on-failure
RestartSec=3
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
ReadWritePaths=$VAR
MemoryMax=128M

[Install]
WantedBy=multi-user.target
EOF
echo "### Dienst starten"
systemctl daemon-reload
systemctl enable valkey-pdh.service >/dev/null 2>&1
systemctl restart valkey-pdh.service
ok=0
for _ in $(seq 1 40); do
    if systemctl is-active --quiet valkey-pdh.service && (exec 3<>"/dev/tcp/127.0.0.1/$PORT") 2>/dev/null; then ok=1; break; fi
    sleep 0.25
done
if [[ "$ok" != 1 ]]; then
    journalctl -u valkey-pdh.service -n 15 --no-pager 2>/dev/null || true
    fail "Der Dienst valkey-pdh antwortet nicht auf 127.0.0.1:$PORT"
fi
echo "### fertig: valkey-pdh läuft auf 127.0.0.1:$PORT"
`

// valkeyRemoveInner: nur die eigenen, mit der PDH-Marke versehenen Dateien entfernen; das Paket und der Paketdienst
// valkey-server bleiben unberührt. Fehlt die Marke, endet der Lauf mit einer Meldung und löscht nichts.
const valkeyRemoveInner = `set -euo pipefail
fail() { echo "FEHLER: $*" >&2; exit 1; }
UNIT=/etc/systemd/system/valkey-pdh.service
CONF=/etc/valkey-pdh
VAR=/var/lib/valkey-pdh
MARK=".pdh-managed"
if [[ -e "$UNIT" ]] && ! grep -q "PDH-verwaltet" "$UNIT"; then fail "$UNIT gehört nicht zum PDH. Es wurde nichts gelöscht."; fi
if [[ -e "$CONF" && ! -f "$CONF/$MARK" ]]; then fail "$CONF gehört nicht zum PDH. Es wurde nichts gelöscht."; fi
if [[ -e "$VAR" && ! -f "$VAR/$MARK" ]]; then fail "$VAR gehört nicht zum PDH. Es wurde nichts gelöscht."; fi
echo "### Dienst valkey-pdh stoppen und entfernen"
if [[ -e "$UNIT" ]]; then
    systemctl disable --now valkey-pdh.service >/dev/null 2>&1 || true
    rm -f "$UNIT"
    systemctl daemon-reload
fi
rm -f "$CONF/users.acl" "$CONF/valkey-pdh.conf" "$CONF/$MARK" "$VAR/$MARK"
rmdir "$CONF" "$VAR" 2>/dev/null || true
if getent passwd valkey-pdh >/dev/null && [[ "$(getent passwd valkey-pdh | cut -d: -f6)" == "$VAR" ]]; then userdel valkey-pdh >/dev/null 2>&1 || true; fi
echo "### fertig: Das Betriebssystem-Paket valkey-server und sein Dienst bleiben unberührt"
`
func (a *updateAgent) valkeyRunFn() func(context.Context, string, map[string]string, io.Writer) error {
	if a.valkeyRun != nil {
		return a.valkeyRun
	}
	return func(ctx context.Context, script string, env map[string]string, out io.Writer) error {
		cmd := a.hostCommandEnv(ctx, false, script, env)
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
	j.running, j.done, j.err = true, false, ""
	j.log = nil
	j.mu.Unlock()
	env["PDH_VALKEY_SCRIPT"] = inner
	run := a.valkeyRunFn()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), valkeyJobTimeout)
		defer cancel()
		err := run(ctx, valkeyScriptWrapper, env, j)
		j.mu.Lock()
		j.running, j.done = false, true
		if err != nil {
			j.err = what + " fehlgeschlagen: " + err.Error() + "\n\nDie letzten Zeilen der Ausgabe stehen unter „Ausgabe anzeigen“."
		}
		j.mu.Unlock()
	}()
	writeMountJSON(w, http.StatusAccepted, map[string]any{"ok": true})
}

// valkeyInstallHandler: POST /v1/valkey/install {"password":"…","port":6380} → 202
func (a *updateAgent) valkeyInstallHandler(w http.ResponseWriter, r *http.Request) {
	if !a.drSupported() {
		drRefuse(w, valkeyUnsupportedMsg)
		return
	}
	var req struct {
		Password string `json:"password"`
		Port     int    `json:"port"`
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
	if req.Port < 1024 || req.Port > 65535 {
		writeMountJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "ungültiger Port (1024 bis 65535)"})
		return
	}
	if !valkeyInstanceRe.MatchString(req.Instance) {
		writeMountJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "ungültige Installationskennung"})
		return
	}
	sum := sha256.Sum256([]byte(req.Password))
	a.valkeyStart(w, valkeyInstallInner, map[string]string{
		"PDH_VALKEY_HASH": hex.EncodeToString(sum[:]),
		"PDH_VALKEY_PORT": strconv.Itoa(req.Port),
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
