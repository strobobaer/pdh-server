package main

// GET /v1/nextcloud/load: Werte der Nextcloud auf diesem Server für „Serverauslastung“ im PDH. Nur lesend.
// Das Verzeichnis kommt nie aus der Anfrage (PDH_NEXTCLOUD_DIR des Agenten bzw. die üblichen Orte). occ, df und du
// laufen als Eigentümer von occ, nie als root. Den Datenordner zählt der Agent nur nachts, mit niedriger Priorität
// und Zeitgrenze; ein Zählergebnis gilt höchstens 48 Stunden. Der Abruf hat ein gemeinsames Zeitbudget unter der Frist
// des PDH (20 s) und liefert, was er bis dahin hat; die Zählung läuft unabhängig davon.

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	ncCountFrom   = 1 // Uhrzeit (Ortszeit), ab der gezählt wird
	ncCountUntil  = 5
	ncCountPause  = 20 * time.Hour
	ncCountMaxAge = 48 * time.Hour
	// Frist des ganzen Abrufs (samt ncLoadWaitDelay unter den 20 s des PDH); im Skript gilt dafür ein Budget von 12 s
	ncLoadTimeout   = 15 * time.Second
	ncLoadWaitDelay = 2 * time.Second
)

// ncFind: Verzeichnis und Eigentümer bestimmen.
const ncFind = `set -e
D=''
for d in "${PDH_NC_DIR:-}" /var/www/nextcloud /var/www/html/nextcloud /srv/nextcloud /opt/nextcloud; do
    if [[ -n "$d" && -f "$d/occ" ]]; then D="$d"; break; fi
done
if [[ -z "$D" ]]; then echo MISSING; exit 0; fi
cd "$D"
U="$(stat -c %U occ)"
if [[ "$U" == root || "$U" == UNKNOWN ]]; then echo ROOTOCC; exit 0; fi
echo "DIR=$D"
# alle Abfragen zusammen höchstens 12 s, jede höchstens 8 s
end=$(( SECONDS + 12 ))
step() { local s=$(( end - SECONDS )); (( s > 0 )) || return 124; (( s < 8 )) || s=8; timeout -k 1 "$s" "$@"; }
occ() { step runuser -u "$U" -- php occ "$@" 2>/dev/null; }
DATA="$(occ config:system:get datadirectory || true)"
# Woran die Zählung gebunden ist: Verzeichnis, Datenordner und Kennung der Installation
echo "DATADIR=$DATA"
echo "ID=$(occ config:system:get instanceid || true)"
`

const ncLoadScript = ncFind + `echo "VERSION=$(occ config:system:get version || true)"
echo "LASTCRON=$(occ config:app:get core lastcron || true)"
echo "MODE=$(occ config:app:get core backgroundjobs_mode || true)"
occ config:system:get trusted_domains | sed 's/^/HOST=/' || true
if [[ "$DATA" == /?* ]]; then
    step runuser -u "$U" -- df -Pk -- "$DATA" 2>/dev/null | awk 'NR==2 {print "FREEKB="$4}' || true
fi
`

const ncCountScript = ncFind + `[[ "$DATA" == /?* ]] || { echo "kein Datenordner"; exit 1; }
slow=(nice -n 19)
if command -v ionice >/dev/null 2>&1; then slow+=(ionice -c 3); fi
# nur ein vollständiger Lauf zählt: meldet du Lesefehler oder greift die Zeitgrenze, ist die Teilsumme wertlos
out="$("${slow[@]}" timeout 3600 runuser -u "$U" -- du -skx -- "$DATA" 2>/dev/null)" || { echo "Zählung nicht fertig"; exit 1; }
kb="${out%%[!0-9]*}"
[[ "$kb" =~ ^[0-9]+$ ]] || { echo "Zählung nicht fertig"; exit 1; }
echo "DATAKB=$kb"
`

// ncLoadState: letzte Zählung des Datenordners (auf der Platte, überlebt Neustarts).
type ncLoadState struct {
	mu      sync.Mutex
	loaded  bool
	running bool
	count   ncCount
}

type ncCount struct {
	Bytes  int64     `json:"bytes"`
	At     time.Time `json:"at"`
	Tried  time.Time `json:"tried"`
	Failed bool      `json:"failed"`
	Key    string    `json:"key"` // Verzeichnis, Datenordner und Kennung, zu denen die Zahl gehört
}

type ncLoadReply struct {
	OK        bool      `json:"ok"`
	Error     string    `json:"error,omitempty"`
	Local     bool      `json:"local"` // Nextcloud liegt auf diesem Server
	Version   string    `json:"version,omitempty"`
	LastCron  int64     `json:"lastcron,omitempty"` // Unix-Zeit
	CronMode  string    `json:"cron_mode,omitempty"`
	FreeBytes *int64    `json:"free_bytes,omitempty"` // nil = nicht ermittelt; 0 = voll
	Hosts     []string  `json:"hosts,omitempty"`      // trusted_domains: zum Abgleich mit der angebundenen Nextcloud
	DataBytes int64     `json:"data_bytes,omitempty"`
	DataAt    time.Time `json:"data_at,omitzero"`
	DataNote  string    `json:"data_note,omitempty"` // warum es keine Größe gibt
	Partial   bool      `json:"partial,omitempty"`   // nicht alles rechtzeitig abgefragt
}

// ncEnvDir: Verzeichnis aus der Umgebung des Agenten, nur geprüft.
func ncEnvDir() string {
	d := strings.TrimSpace(os.Getenv("PDH_NEXTCLOUD_DIR"))
	if !ncDirRe.MatchString(d) || strings.Contains(d, "..") {
		return ""
	}
	return d
}

func (a *updateAgent) ncLoadExec(ctx context.Context, script string) ([]byte, error) {
	env := map[string]string{"PDH_NC_DIR": ncEnvDir()}
	if a.ncLoadRun != nil {
		return a.ncLoadRun(ctx, script, env)
	}
	cmd := a.hostCommandEnv(ctx, false, script, env)
	cmd.WaitDelay = ncLoadWaitDelay // ein Kindprozess, der die Ausgabe offen hält, blockiert nicht endlos
	return cmd.Output()
}

func (a *updateAgent) ncCountFile() string {
	return pathOr(a.ncStatePath, filepath.Join(drStateDir(), "nextcloud-load.json"))
}

// ncCountSchedule stößt nachts eine Zählung an – unabhängig davon, ob der Abruf gelingt.
func (a *updateAgent) ncCountSchedule(now time.Time) {
	s := &a.ncLoad
	s.mu.Lock()
	defer s.mu.Unlock()
	a.ncCountLoad()
	if h := now.Hour(); h >= ncCountFrom && h < ncCountUntil && !s.running && now.Sub(s.count.Tried) >= ncCountPause {
		s.running, s.count.Tried = true, now
		go a.ncCountRun(now)
	}
}

// ncCountLoad: gespeicherten Stand einmal lesen (Sperre hält der Aufrufer).
func (a *updateAgent) ncCountLoad() {
	if s := &a.ncLoad; !s.loaded {
		s.loaded = true
		ncReadState(a.ncCountFile(), &s.count)
	}
}

// ncCountFor: die Zählung, falls sie zu dieser Installation und diesem Datenordner gehört.
func (a *updateAgent) ncCountFor(key string) ncCount {
	s := &a.ncLoad
	s.mu.Lock()
	defer s.mu.Unlock()
	a.ncCountLoad()
	switch {
	case key != "" && s.count.Key == key:
		return s.count
	case s.count.Key == "": // noch nie vollständig gezählt
		return ncCount{Failed: s.count.Failed}
	}
	return ncCount{}
}

func (a *updateAgent) ncCountRun(started time.Time) {
	ctx, cancel := context.WithTimeout(context.Background(), 70*time.Minute)
	defer cancel()
	out, err := a.ncLoadExec(ctx, ncCountScript)
	f := ncFields(out)
	kb, perr := strconv.ParseInt(f["DATAKB"], 10, 64)
	s := &a.ncLoad
	s.mu.Lock()
	defer s.mu.Unlock()
	s.running = false
	if t := strings.TrimSpace(string(out)); t == "MISSING" || t == "ROOTOCC" {
		return
	}
	key := ncKey(f)
	switch {
	case err == nil && perr == nil && key != "":
		s.count = ncCount{Bytes: kb * 1024, At: started, Tried: started, Key: key}
	case key != "" && key != s.count.Key: // die alte Zahl gehört zu etwas anderem
		s.count = ncCount{Tried: started, Failed: true, Key: key}
	default:
		s.count.Failed = true
	}
	_ = writeStateJSON(a.ncCountFile(), s.count)
}

// ncKey: "" solange Datenordner oder Kennung fehlen.
func ncKey(f map[string]string) string {
	if f["DIR"] == "" || f["DATADIR"] == "" || f["ID"] == "" {
		return ""
	}
	return f["DIR"] + "|" + f["DATADIR"] + "|" + f["ID"]
}

func ncFields(out []byte) map[string]string {
	m := map[string]string{}
	for _, line := range strings.Split(string(out), "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
			m[k] = v
		}
	}
	return m
}

// ncLoadHandler: GET /v1/nextcloud/load
func (a *updateAgent) ncLoadHandler(w http.ResponseWriter, r *http.Request) {
	if !a.drSupported() {
		drJSON(w, ncLoadReply{Error: "Diese Werte gibt es nur bei systemd-Installationen"})
		return
	}
	now := time.Now()
	if a.clock != nil {
		now = a.clock()
	}
	a.ncCountSchedule(now)
	ctx, cancel := context.WithTimeout(r.Context(), ncLoadTimeout)
	defer cancel()
	out, err := a.ncLoadExec(ctx, ncLoadScript)
	f := ncFields(out)
	switch {
	case strings.TrimSpace(string(out)) == "MISSING":
		drJSON(w, ncLoadReply{OK: true})
		return
	case strings.TrimSpace(string(out)) == "ROOTOCC":
		drJSON(w, ncLoadReply{Error: "occ gehört root – so fragt das PDH die Nextcloud nicht ab"})
		return
	case err != nil && f["DIR"] == "": // Ausgaben von occ werden nicht durchgereicht
		drJSON(w, ncLoadReply{Error: "Nextcloud ließ sich nicht abfragen"})
		return
	}
	v := ncLoadReply{OK: true, Local: true, Version: f["VERSION"], CronMode: f["MODE"], Partial: err != nil || f["VERSION"] == ""}
	v.LastCron, _ = strconv.ParseInt(f["LASTCRON"], 10, 64)
	if kb, err := strconv.ParseInt(f["FREEKB"], 10, 64); err == nil {
		free := kb * 1024
		v.FreeBytes = &free
	}
	for _, line := range strings.Split(string(out), "\n") {
		if h, ok := strings.CutPrefix(strings.TrimSpace(line), "HOST="); ok && h != "" && len(v.Hosts) < 30 {
			v.Hosts = append(v.Hosts, h)
		}
	}
	c := a.ncCountFor(ncKey(f))
	switch {
	case !c.At.IsZero() && now.Sub(c.At) <= ncCountMaxAge:
		v.DataBytes, v.DataAt = c.Bytes, c.At
	case c.Failed:
		v.DataNote = "Die letzte Zählung in der Nacht ist nicht fertig geworden"
	default:
		v.DataNote = "Der Datenordner wird nachts gezählt"
	}
	drJSON(w, v)
}

// ncReadState: fehlt die Datei oder ist sie kaputt, gilt „noch nie gezählt“.
func ncReadState(path string, c *ncCount) {
	var v ncCount
	if json.Unmarshal([]byte(readSmall(path)), &v) == nil {
		*c = v
	}
}
