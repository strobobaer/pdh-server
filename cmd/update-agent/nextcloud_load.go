package main

// GET /v1/nextcloud/load: Werte der Nextcloud auf diesem Server für „Serverauslastung“ im PDH. Nur lesend.
// Das Verzeichnis kommt nie aus der Anfrage (PDH_NEXTCLOUD_DIR des Agenten bzw. die üblichen Orte). occ, df und du
// laufen als Eigentümer von occ, nie als root. Den Datenordner zählt der Agent nur nachts, mit niedriger Priorität
// und Zeitgrenze; ein Zählergebnis gilt höchstens 48 Stunden.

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
occ() { timeout 20 runuser -u "$U" -- php occ "$@" 2>/dev/null; }
DATA="$(occ config:system:get datadirectory || true)"
# Woran die Zählung gebunden ist: Verzeichnis, Datenordner und Kennung der Installation
echo "DIR=$D"
echo "DATADIR=$DATA"
echo "ID=$(occ config:system:get instanceid || true)"
`

const ncLoadScript = ncFind + `occ config:system:get trusted_domains | sed 's/^/HOST=/' || true
echo "VERSION=$(occ config:system:get version || true)"
echo "LASTCRON=$(occ config:app:get core lastcron || true)"
echo "MODE=$(occ config:app:get core backgroundjobs_mode || true)"
if [[ "$DATA" == /?* ]]; then
    timeout 20 runuser -u "$U" -- df -Pk -- "$DATA" 2>/dev/null | awk 'NR==2 {print "FREEKB="$4}' || true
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
	cmd.WaitDelay = 5 * time.Second // ein Kindprozess, der die Ausgabe offen hält, blockiert nicht endlos
	return cmd.Output()
}

func (a *updateAgent) ncCountFile() string {
	return pathOr(a.ncStatePath, filepath.Join(drStateDir(), "nextcloud-load.json"))
}

// ncCountState liefert den Stand der Zählung und stößt nachts eine neue an.
func (a *updateAgent) ncCountState(now time.Time, key string) ncCount {
	s := &a.ncLoad
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.loaded {
		s.loaded = true
		ncReadState(a.ncCountFile(), &s.count)
	}
	if s.count.Key != key { // andere Installation oder anderer Datenordner: die alte Zahl gilt nicht
		s.count = ncCount{Key: key}
	}
	if h := now.Hour(); h >= ncCountFrom && h < ncCountUntil && !s.running && now.Sub(s.count.Tried) >= ncCountPause {
		s.running, s.count.Tried = true, now
		go a.ncCountRun(now)
	}
	return s.count
}

func (a *updateAgent) ncCountRun(started time.Time) {
	ctx, cancel := context.WithTimeout(context.Background(), 70*time.Minute)
	defer cancel()
	out, err := a.ncLoadExec(ctx, ncCountScript)
	kb, perr := strconv.ParseInt(ncFields(out)["DATAKB"], 10, 64)
	s := &a.ncLoad
	s.mu.Lock()
	defer s.mu.Unlock()
	s.running = false
	if key := ncKey(ncFields(out)); key != s.count.Key {
		return // während der Zählung umgezogen: verwerfen
	}
	s.count.Failed = err != nil || perr != nil
	if !s.count.Failed {
		s.count.Bytes, s.count.At = kb*1024, started
	}
	_ = writeStateJSON(a.ncCountFile(), s.count)
}

func ncKey(f map[string]string) string { return f["DIR"] + "|" + f["DATADIR"] + "|" + f["ID"] }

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
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	out, err := a.ncLoadExec(ctx, ncLoadScript)
	switch {
	case err != nil: // Ausgaben von occ werden nicht durchgereicht
		drJSON(w, ncLoadReply{Error: "Nextcloud ließ sich nicht abfragen"})
		return
	case strings.TrimSpace(string(out)) == "MISSING":
		drJSON(w, ncLoadReply{OK: true})
		return
	case strings.TrimSpace(string(out)) == "ROOTOCC":
		drJSON(w, ncLoadReply{Error: "occ gehört root – so fragt das PDH die Nextcloud nicht ab"})
		return
	}
	f := ncFields(out)
	v := ncLoadReply{OK: true, Local: true, Version: f["VERSION"], CronMode: f["MODE"]}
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
	now := time.Now()
	if a.clock != nil {
		now = a.clock()
	}
	c := a.ncCountState(now, ncKey(f))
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
