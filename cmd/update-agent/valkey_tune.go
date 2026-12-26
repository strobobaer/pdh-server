package main

// Zwischenspeicher Valkey einstellen (Entwurf docs/superpowers/specs/2026-12-26-serverauslastung-design.md, Stufe 2).
//
//	GET  /v1/valkey/tuning                                    Speichergrenze, Verfahren, zulässiger Bereich, Verlauf
//	POST /v1/valkey/tuning {"maxmemory_mb":n,"policy":"…","by":"…"}  ändern, nur der Zwischenspeicher startet neu
//	POST /v1/valkey/tuning {"revert":true,"by":"…"}           letzte Änderung zurücknehmen
//
// Aus der Anfrage kommen nur eine Zahl im Bereich 16 MB bis ein Achtel des Arbeitsspeichers und ein Verfahren aus
// fester Liste – nie Pfade, Dienstnamen oder Befehle. Das Skript ersetzt die Dateien atomar und holt bei einem Fehler
// den alten Stand zurück. Die Haltezeit der Einträge ist eine Sicherheitsregel des PDH und hier nicht einstellbar.
// Der Verlauf liegt beim Agenten, weil er je Server gilt und auch der passive Server ihn schreiben können muss.

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const (
	valkeyMinMB      = 16
	valkeyHistoryMax = 20
	// Zeitgrenzen, von innen nach außen: die Unit darf 30 s ändern und hat danach 25 s für den Rückweg (RuntimeMaxSec,
	// TimeoutStopSec im Wrapper). Erst danach geben Agent (70 s) und PDH (80 s) auf.
	valkeyTuneTimeout  = 70 * time.Second
	valkeyTuneResponse = 90 * time.Second // Schreibfrist der Antwort (der Server des Agenten hat sonst 60 s)
)

// valkeyPolicies: die wählbaren Verfahren bei vollem Speicher (dieselbe Liste wie im Skript).
var valkeyPolicies = []string{"allkeys-lru", "allkeys-lfu", "volatile-lru", "volatile-ttl", "noeviction"}

var (
	valkeyMaxRe     = regexp.MustCompile(`(?m)^maxmemory ([0-9]{1,7})mb$`)
	valkeyPolicyRe  = regexp.MustCompile(`(?m)^maxmemory-policy ([a-z-]{1,30})$`)
	valkeyServiceRe = regexp.MustCompile(`(?m)^MemoryMax=([0-9]{1,7})M$`)
)

type valkeyValues struct {
	MaxMB  int    `json:"maxmemory_mb"`
	Policy string `json:"policy"`
}

type valkeyChange struct {
	At   time.Time    `json:"at"`
	By   string       `json:"by,omitempty"`
	From valkeyValues `json:"from"`
	To   valkeyValues `json:"to"`
}

type valkeyTuning struct {
	OK        bool           `json:"ok"`
	Error     string         `json:"error,omitempty"`
	Installed bool           `json:"installed"`
	MaxMB     int            `json:"maxmemory_mb"`
	Policy    string         `json:"policy"`
	ServiceMB int            `json:"service_max_mb"`
	MinMB     int            `json:"min_mb"`
	LimitMB   int            `json:"limit_mb"` // ein Achtel des Arbeitsspeichers, 0 = unbekannt
	Revert    *valkeyValues  `json:"revert,omitempty"`
	History   []valkeyChange `json:"history,omitempty"` // neueste zuerst
}

const valkeyTuneWrapper = `set -euo pipefail
if command -v systemd-run >/dev/null 2>&1; then
    # Kennwort nur über die Standardeingabe: Umgebung und Befehlszeile einer Unit kann jeder lokale Benutzer lesen
    printf '%s\n' "$PDH_VALKEY_PASS" | systemd-run --wait --pipe --collect --quiet --unit="pdh-valkey-tune-$(date +%s)" \
        -p RuntimeMaxSec=30 -p TimeoutStopSec=25 \
        --setenv=PDH_VALKEY_MB --setenv=PDH_VALKEY_POLICY bash -c "$PDH_VALKEY_SCRIPT"
    exit
fi
printf '%s\n' "$PDH_VALKEY_PASS" | bash -c "$PDH_VALKEY_SCRIPT"
`

// valkeyTuneInner: nur die eigene Einheit valkey-pdh; vorher Besitz und Rechte prüfen, Sicherung im root-eigenen Ordner,
// atomar ersetzen, Dienst neu starten. „Fertig“ und „wiederhergestellt“ gibt es erst, wenn der laufende Dienst per INFO
// genau diese Werte meldet. Schlägt etwas fehl (auch Zeitgrenze), wird der alte Stand zurückgeholt; gelingt das nicht
// vollständig, bleiben die Sicherungen liegen.
const valkeyTuneInner = valkeyHelpers + `MB="$PDH_VALKEY_MB"
POL="$PDH_VALKEY_POLICY"
VKPASS=""
read -r VKPASS || true
[[ "$MB" =~ ^[1-9][0-9]{1,6}$ ]] || fail "ungültige Speichergrenze"
case "$POL" in allkeys-lru|allkeys-lfu|volatile-lru|volatile-ttl|noeviction) ;; *) fail "ungültiges Verfahren" ;; esac
[[ "$VKPASS" =~ ^[A-Za-z0-9]{24,128}$ ]] || fail "Das Kennwort des Zwischenspeichers fehlt. Es wurde nichts verändert."
total_kb="$(awk '/^MemTotal:/ {print $2}' /proc/meminfo)"
[[ "$total_kb" =~ ^[0-9]+$ ]] || fail "Der Arbeitsspeicher ließ sich nicht bestimmen. Es wurde nichts verändert."
(( MB >= 16 && MB <= total_kb / 8192 )) || fail "Die Speichergrenze liegt außerhalb von 16 MB bis einem Achtel des Arbeitsspeichers. Es wurde nichts verändert."
[[ "$own" == 1 ]] || fail "Es ist kein vom PDH eingerichteter Valkey vorhanden. Es wurde nichts verändert."
FILE="$CONF/valkey-pdh.conf"
SOCK="$RUN/valkey.sock"
root_ok "$CONF" || fail "$CONF gehört nicht root oder ist für andere beschreibbar. Es wurde nichts verändert."
for f in "$FILE" "$UNIT"; do
    [[ -f "$f" && ! -L "$f" ]] && root_ok "$f" && grep -q "PDH-verwaltet" "$f" || fail "$f gehört nicht zum PDH. Es wurde nichts verändert."
done
[[ "$(grep -c '^maxmemory [0-9]*mb$' "$FILE")" == 1 && "$(grep -c '^maxmemory-policy ' "$FILE")" == 1 && "$(grep -c '^MemoryMax=' "$UNIT")" == 1 ]] \
    || fail "Die Einstellungen von Valkey wurden von Hand verändert. Es wurde nichts verändert – „Valkey installieren“ richtet sie neu ein."
info() {
    REDISCLI_AUTH="$VKPASS" timeout 3 valkey-cli -s "$SOCK" --user pdh --no-auth-warning info memory 2>/dev/null | tr -d '\r'
}
loaded() { # MB Verfahren: meldet der laufende Dienst genau diese Werte?
    local i
    i="$(info)" || return 1
    grep -qx "maxmemory:$(( $1 * 1048576 ))" <<<"$i" && grep -qx "maxmemory_policy:$2" <<<"$i"
}
grep -q '^maxmemory:' <<<"$(info)" || fail "Der Zwischenspeicher läuft gerade nicht oder nimmt das Kennwort nicht an. Es wurde nichts verändert."
OMB="$(sed -n 's/^maxmemory \([0-9]*\)mb$/\1/p' "$FILE")"
OPOL="$(sed -n 's/^maxmemory-policy \([a-z-]*\)$/\1/p' "$FILE")"
MAX=$(( MB * 2 ))
(( MAX >= 128 )) || MAX=128
MEM="$MB"mb
MEMMAX="$MAX"M
bak_conf="$(mktemp "$META/.conf.XXXXXX")"
bak_unit="$(mktemp "$META/.unit.XXXXXX")"
cp -p -- "$FILE" "$bak_conf"
cp -p -- "$UNIT" "$bak_unit"
changed=0
put_copy() { # Quelle Ziel: atomar über eine temporäre Datei im Zielordner
    local t
    t="$(mktemp "$(dirname "$2")/.neu.XXXXXX")" && cp -p -- "$1" "$t" && mv -f -- "$t" "$2"
}
healthy() { # MB Verfahren
    local i
    for i in $(seq 1 20); do
        if systemctl is-active --quiet valkey-pdh.service && [[ -S "$SOCK" ]]; then
            sleep 1
            systemctl is-active --quiet valkey-pdh.service && loaded "$1" "$2" && return 0
        fi
        sleep 0.25
    done
    return 1
}
restart() {
    systemctl reset-failed valkey-pdh.service >/dev/null 2>&1
    timeout 8 systemctl restart valkey-pdh.service
}
on_exit() {
    local rc=$? ok=1
    trap - EXIT
    trap '' TERM INT HUP
    set +e
    if [[ "$changed" == 1 ]]; then
        put_copy "$bak_conf" "$FILE" || ok=0
        put_copy "$bak_unit" "$UNIT" || ok=0
        systemctl daemon-reload || ok=0
        restart || ok=0
        healthy "$OMB" "$OPOL" || ok=0
        rc=1
        if [[ "$ok" == 1 ]]; then
            rm -f -- "$bak_conf" "$bak_unit"
            echo "FEHLER: Mit den neuen Werten lief der Zwischenspeicher nicht. Der alte Stand ist wiederhergestellt." >&2
        else
            echo "FEHLER: Mit den neuen Werten lief der Zwischenspeicher nicht, und der alte Stand ließ sich nicht vollständig wiederherstellen. Sicherungen: $bak_conf und $bak_unit (systemctl status valkey-pdh)." >&2
        fi
    else
        rm -f -- "$bak_conf" "$bak_unit"
    fi
    exit "$rc"
}
trap on_exit EXIT
trap 'exit 143' TERM INT HUP
new_conf="$(mktemp "$CONF/.neu.XXXXXX")"
cp -p -- "$FILE" "$new_conf"
sed -i -e "s/^maxmemory [0-9]*mb\$/maxmemory $MEM/" -e "s/^maxmemory-policy .*\$/maxmemory-policy $POL/" "$new_conf"
changed=1
mv -f -- "$new_conf" "$FILE"
new_unit="$(mktemp "$(dirname "$UNIT")/.neu.XXXXXX")"
cp -p -- "$UNIT" "$new_unit"
sed -i -e "s/^MemoryMax=.*\$/MemoryMax=$MEMMAX/" "$new_unit"
mv -f -- "$new_unit" "$UNIT"
systemctl daemon-reload
restart || true
healthy "$MB" "$POL" || exit 1
changed=0
echo "### fertig: maxmemory $MEM, $POL, Dienstgrenze $MEMMAX"
`

func pathOr(p, fallback string) string {
	if p != "" {
		return p
	}
	return fallback
}

func (a *updateAgent) valkeyHistoryFile() string {
	return pathOr(a.valkeyHistPath, filepath.Join(drStateDir(), "valkey-tuning.json"))
}

func readSmall(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	b, _ := io.ReadAll(io.LimitReader(f, 64<<10))
	return string(b)
}

func firstNum(re *regexp.Regexp, s string) int {
	if m := re.FindStringSubmatch(s); m != nil {
		n, _ := strconv.Atoi(m[1])
		return n
	}
	return 0
}

// valkeyTuningState liest den Stand aus den Dateien des eigenen Dienstes.
func (a *updateAgent) valkeyTuningState() valkeyTuning {
	v := valkeyTuning{OK: true, MinMB: valkeyMinMB}
	for _, line := range strings.Split(readSmall(pathOr(a.meminfoPath, "/proc/meminfo")), "\n") {
		if f := strings.Fields(line); len(f) >= 2 && f[0] == "MemTotal:" {
			kb, _ := strconv.Atoi(f[1])
			v.LimitMB = kb / 8192
		}
	}
	conf := readSmall(pathOr(a.valkeyConfPath, "/etc/valkey-pdh/valkey-pdh.conf"))
	v.MaxMB = firstNum(valkeyMaxRe, conf)
	if m := valkeyPolicyRe.FindStringSubmatch(conf); m != nil {
		v.Policy = m[1]
	}
	v.Installed = v.MaxMB > 0 && v.Policy != ""
	v.ServiceMB = firstNum(valkeyServiceRe, readSmall(pathOr(a.valkeyUnitPath, "/etc/systemd/system/valkey-pdh.service")))
	var hist []valkeyChange
	if json.Unmarshal([]byte(readSmall(a.valkeyHistoryFile())), &hist) == nil {
		slices.Reverse(hist)
		v.History = hist
		// zurücknehmen nur, solange der Stand noch der der letzten Änderung ist
		if len(hist) > 0 && v.Installed && hist[0].To == (valkeyValues{v.MaxMB, v.Policy}) && hist[0].From != hist[0].To {
			from := hist[0].From
			v.Revert = &from
		}
	}
	return v
}

// valkeyTuningHandler: GET /v1/valkey/tuning
func (a *updateAgent) valkeyTuningHandler(w http.ResponseWriter, _ *http.Request) {
	if !a.drSupported() {
		drRefuse(w, valkeyUnsupportedMsg)
		return
	}
	drJSON(w, a.valkeyTuningState())
}

// valkeyByName: Name für den Verlauf – nur Anzeige, ohne Steuerzeichen, begrenzt.
func valkeyByName(s string) string {
	s = strings.Join(strings.FieldsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || !unicode.IsPrint(r) }), " ")
	if r := []rune(s); len(r) > 80 {
		s = string(r[:80])
	}
	return s
}

// valkeyTuneHandler: POST /v1/valkey/tuning. Läuft bis zum Ende (wenige Sekunden) und teilt sich die Sperre mit
// Installieren und Entfernen.
func (a *updateAgent) valkeyTuneHandler(w http.ResponseWriter, r *http.Request) {
	if !a.drSupported() {
		drRefuse(w, valkeyUnsupportedMsg)
		return
	}
	var req struct {
		valkeyValues
		By       string `json:"by"`
		Revert   bool   `json:"revert"`
		Password string `json:"password"` // nur zum Prüfen der geladenen Werte (INFO)
	}
	bad := func(msg string) {
		writeMountJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": msg})
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		bad("ungültige Anfrage")
		return
	}
	j := &a.valkey
	j.mu.Lock()
	if j.running {
		j.mu.Unlock()
		writeMountJSON(w, http.StatusConflict, map[string]any{"ok": false, "error": "Es läuft bereits ein Auftrag für Valkey"})
		return
	}
	j.running = true // done/err bleiben: sie gehören zur Einrichtung
	j.mu.Unlock()
	defer func() {
		j.mu.Lock()
		j.running = false
		j.mu.Unlock()
	}()

	cur := a.valkeyTuningState()
	want := req.valkeyValues
	switch {
	case !cur.Installed:
		bad("Es ist kein vom PDH eingerichteter Valkey vorhanden")
		return
	case req.Revert:
		if cur.Revert == nil {
			bad("Es gibt nichts zurückzusetzen")
			return
		}
		want = *cur.Revert
	}
	if want.MaxMB < valkeyMinMB || want.MaxMB > cur.LimitMB {
		bad("Die Speichergrenze muss zwischen " + strconv.Itoa(valkeyMinMB) + " MB und " + strconv.Itoa(cur.LimitMB) + " MB (ein Achtel des Arbeitsspeichers) liegen")
		return
	}
	if !slices.Contains(valkeyPolicies, want.Policy) {
		bad("Unbekanntes Verfahren bei vollem Speicher")
		return
	}
	if !valkeyPasswordRe.MatchString(req.Password) {
		bad("Das Kennwort des Zwischenspeichers fehlt")
		return
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(valkeyTuneResponse))
	now := time.Now
	if a.clock != nil {
		now = a.clock
	}
	ctx, cancel := context.WithTimeout(context.Background(), valkeyTuneTimeout)
	defer cancel()
	out := &limitedBuffer{}
	env := map[string]string{"PDH_VALKEY_SCRIPT": valkeyTuneInner, "PDH_VALKEY_MB": strconv.Itoa(want.MaxMB), "PDH_VALKEY_POLICY": want.Policy, "PDH_VALKEY_PASS": req.Password}
	if err := a.valkeyRunFn()(ctx, valkeyTuneWrapper, env, out); err != nil {
		msg := lastLine(out.String())
		if msg == "" {
			msg = err.Error()
		}
		res := a.valkeyTuningState()
		res.OK, res.Error = false, strings.TrimPrefix(msg, "FEHLER: ")
		drJSON(w, res)
		return
	}
	var hist []valkeyChange
	_ = json.Unmarshal([]byte(readSmall(a.valkeyHistoryFile())), &hist)
	hist = append(hist, valkeyChange{At: now(), By: valkeyByName(req.By), From: valkeyValues{cur.MaxMB, cur.Policy}, To: want})
	if len(hist) > valkeyHistoryMax {
		hist = hist[len(hist)-valkeyHistoryMax:]
	}
	if err := writeStateJSON(a.valkeyHistoryFile(), hist); err != nil {
		res := a.valkeyTuningState()
		res.OK, res.Error = false, "Die Werte sind geändert, der Verlauf ließ sich aber nicht speichern"
		drJSON(w, res)
		return
	}
	drJSON(w, a.valkeyTuningState())
}
