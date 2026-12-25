package main

// Protokolle der Dienste am Server für „Server-Protokoll ansehen“: eine feste Liste von Quellen
// (journalctl, „docker logs“ bzw. Logdateien), beim Ansehen frisch gelesen. Gefiltert (Zeitraum, Stufe, Suchwort)
// wird vor der Grenze, Geheimnisse werden vor der Ausgabe unkenntlich gemacht.

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	logMaxLines  = 5000
	logMaxMsg    = 2000     // Zeichen je Eintrag
	logTailBytes = 16 << 20 // je Logdatei höchstens das Ende lesen
	logTimeout   = 30 * time.Second
)

type logEntry struct {
	Time  time.Time `json:"t"`
	Level string    `json:"level"`
	Msg   string    `json:"msg"`
}

type logReply struct {
	OK      bool       `json:"ok"`
	Error   string     `json:"error,omitempty"`
	Absent  bool       `json:"absent,omitempty"` // auf diesem Server nicht eingerichtet – kein Fehler
	Entries []logEntry `json:"entries"`
	More    bool       `json:"more"`
}

// logSource: Dienste im Journal und/oder Dateien unter /var/log (Muster, mit der Vorgängerdatei).
// Zusatzdienste (containers gesetzt) laufen als Container oder als Dienst – gelesen wird, was da ist.
type logSource struct {
	units      []string
	files      []string
	parse      func(line string) (logEntry, bool)
	containers []string                // feste Containernamen
	images     []string                // oder Image (Repository ohne Registry-Host und Tag)
	level      func(msg string) string // Stufe aus dem Format des Programms; "" = unbekannt
}

var logSources = map[string]logSource{
	"update-agent": {units: []string{"pdh-update-agent"}},
	"nginx":        {files: []string{"nginx/error.log", "nginx/error.log.1", "nginx/access.log", "nginx/access.log.1"}, parse: logParseNginx},
	"postgresql":   {files: []string{"postgresql/*.log", "postgresql/*.log.1"}, parse: logParsePostgres},
	"cloudflared":  {units: []string{"cloudflared"}},
	"tailscale":    {units: []string{"tailscaled"}},
	"wireguard":    {units: []string{"pdh-wireguard", "wg-quick@*"}},
	"valkey":       {units: []string{"valkey-pdh", "valkey-server"}},
	"ha":           {units: []string{"pdh-ha"}},
	"nextcloud":    {},
	"grafana": {containers: []string{"pdh-grafana"}, images: []string{"grafana/grafana", "grafana/grafana-oss"},
		units: []string{"grafana-server"}, level: logLevelGrafana},
	"n8n":         {containers: []string{"pdh-admin-n8n"}, images: []string{"n8nio/n8n"}, units: []string{"n8n"}},
	"code-server": {containers: []string{"pdh-codeserver"}, images: []string{"codercom/code-server"}, units: []string{"code-server", "code-server@*"}},
	"gitea":       {containers: []string{"gitea"}, images: []string{"gitea/gitea"}, units: []string{"gitea"}, level: logLevelGitea},
}

var (
	logGrafanaLevel = regexp.MustCompile(`\blevel=(debug|info|warn|warning|error|eror|crit)\b`)
	logGiteaLevel   = regexp.MustCompile(`\[([TDIWEFC])\]`)
	logANSI         = regexp.MustCompile(`\x1b\[[0-9;]*m`)
)

func logLevelGrafana(msg string) string {
	m := logGrafanaLevel.FindStringSubmatch(msg)
	if m == nil {
		return ""
	}
	return map[string]string{"debug": "debug", "info": "info", "warn": "warn", "warning": "warn",
		"error": "error", "eror": "error", "crit": "error"}[m[1]]
}

func logLevelGitea(msg string) string {
	m := logGiteaLevel.FindStringSubmatch(msg)
	if m == nil {
		return ""
	}
	return map[string]string{"T": "debug", "D": "debug", "I": "info", "W": "warn", "E": "error", "F": "error", "C": "error"}[m[1]]
}

// logCollect behält die neuesten limit passenden Einträge.
type logCollect struct {
	from, to time.Time
	level    int
	text     string
	limit    int
	entries  []logEntry
	more     bool
}

var logRank = map[string]int{"debug": 1, "info": 2, "warn": 3, "error": 4}

func (c *logCollect) add(e logEntry) {
	if e.Time.Before(c.from) || e.Time.After(c.to) || logRank[e.Level] < c.level {
		return
	}
	e.Msg = logRedact(e.Msg) // vor der Suche: nach einem Geheimnis lässt sich nicht suchen
	if c.text != "" && !strings.Contains(strings.ToLower(e.Msg), c.text) {
		return
	}
	if r := []rune(e.Msg); len(r) > logMaxMsg {
		e.Msg = string(r[:logMaxMsg]) + " …"
	}
	c.entries = append(c.entries, e)
	if len(c.entries) >= 2*c.limit {
		c.trim()
	}
}

// trim: neueste zuerst, auf die Grenze gekürzt.
func (c *logCollect) trim() {
	slices.SortStableFunc(c.entries, func(a, b logEntry) int { return b.Time.Compare(a.Time) })
	if len(c.entries) > c.limit {
		c.entries, c.more = c.entries[:c.limit], true
	}
}

var (
	// „token=…“, „password: …“, „PASSWORD '…'“, „Bearer …“, Kennwort in Adressen (://user:pass@)
	logSecretKV     = regexp.MustCompile(`(?i)((?:password|passwd|kennwort|passwort|secret|token|api[_-]?key|authorization|cookie|auth[_-]?key|encryption[_-]?key)["']?(?:\s*[=:]\s*|\s+')["']?)(?:bearer\s+|basic\s+)?[^\s"'&;,]+`)
	logSecretBearer = regexp.MustCompile(`(?i)\b(bearer|basic)\s+[A-Za-z0-9._~+/=-]{8,}`)
	logSecretURL    = regexp.MustCompile(`(://[^/\s:@]+:)[^/\s@]+@`)
	logSecretJWT    = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9._-]+`)
	logWordError    = regexp.MustCompile(`(?i)\b(ERR|ERROR|FATAL|PANIC)\b`)
	logWordWarn     = regexp.MustCompile(`(?i)\b(WRN|WARN|WARNING)\b`)
)

// logRedact macht Kennwörter, Schlüssel und Token unkenntlich.
func logRedact(s string) string {
	s = logSecretKV.ReplaceAllString(s, "${1}***")
	s = logSecretBearer.ReplaceAllString(s, "${1} ***")
	s = logSecretURL.ReplaceAllString(s, "${1}***@")
	return logSecretJWT.ReplaceAllString(s, "***")
}

// logUnix: Zeitpunkt für die Abfrage (Sekunden seit 1970).
func logUnix(t time.Time) string { return strconv.FormatInt(t.Unix(), 10) }

// logParseJournal: eine Zeile aus „journalctl -o json“.
func logParseJournal(line string) (logEntry, bool) {
	var j struct {
		TS   string          `json:"__REALTIME_TIMESTAMP"`
		Prio string          `json:"PRIORITY"`
		Msg  json.RawMessage `json:"MESSAGE"`
	}
	if json.Unmarshal([]byte(line), &j) != nil {
		return logEntry{}, false
	}
	us, err := strconv.ParseInt(j.TS, 10, 64)
	if err != nil {
		return logEntry{}, false
	}
	var msg string
	if json.Unmarshal(j.Msg, &msg) != nil { // nicht UTF-8: Feld aus einzelnen Bytes
		var b []int
		if json.Unmarshal(j.Msg, &b) != nil {
			return logEntry{}, false
		}
		raw := make([]byte, len(b))
		for i, v := range b {
			raw[i] = byte(v)
		}
		msg = strings.ToValidUTF8(string(raw), "?")
	}
	level := "info"
	switch {
	case j.Prio != "" && j.Prio <= "3", logWordError.MatchString(msg):
		level = "error"
	case j.Prio == "4", logWordWarn.MatchString(msg):
		level = "warn"
	case j.Prio == "7":
		level = "debug"
	}
	return logEntry{time.UnixMicro(us), level, msg}, true
}

var (
	logNginxError  = regexp.MustCompile(`^(\d{4}/\d\d/\d\d \d\d:\d\d:\d\d) \[(\w+)\] (.*)$`)
	logNginxAccess = regexp.MustCompile(`^(\S+) \S+ \S+ \[([^\]]+)\] "([^"]*)" (\d{3}) (.*)$`)
)

func logParseNginx(line string) (logEntry, bool) {
	if m := logNginxError.FindStringSubmatch(line); m != nil {
		t, err := time.ParseInLocation("2006/01/02 15:04:05", m[1], time.Local)
		level := map[string]string{"debug": "debug", "info": "info", "notice": "info", "warn": "warn"}[m[2]]
		if level == "" {
			level = "error"
		}
		return logEntry{t, level, m[3]}, err == nil
	}
	if m := logNginxAccess.FindStringSubmatch(line); m != nil {
		t, err := time.Parse("02/Jan/2006:15:04:05 -0700", m[2])
		level := "info"
		if m[4] >= "500" {
			level = "error"
		} else if m[4] >= "400" {
			level = "warn"
		}
		return logEntry{t, level, m[4] + " " + m[3] + " · " + m[1] + " " + m[5]}, err == nil
	}
	return logEntry{}, false
}

var logPostgres = regexp.MustCompile(`^(\d{4}-\d\d-\d\d \d\d:\d\d:\d\d(?:\.\d+)?) \S+ (.*)$`)

func logParsePostgres(line string) (logEntry, bool) {
	m := logPostgres.FindStringSubmatch(line)
	if m == nil {
		return logEntry{}, false
	}
	t, err := time.ParseInLocation("2006-01-02 15:04:05", m[1], time.Local) // Bruchteile nimmt Parse mit an
	level := "info"
	switch {
	case strings.Contains(m[2], " ERROR:"), strings.Contains(m[2], " FATAL:"), strings.Contains(m[2], " PANIC:"):
		level = "error"
	case strings.Contains(m[2], " WARNING:"):
		level = "warn"
	}
	return logEntry{t, level, m[2]}, err == nil
}

func logParseNextcloud(line string) (logEntry, bool) {
	var j struct {
		Level   int    `json:"level"`
		Time    string `json:"time"`
		App     string `json:"app"`
		Message string `json:"message"`
		User    string `json:"user"`
		URL     string `json:"url"`
	}
	if json.Unmarshal([]byte(line), &j) != nil {
		return logEntry{}, false
	}
	t, err := time.Parse(time.RFC3339, j.Time)
	level := []string{"debug", "info", "warn", "error", "error"}[min(max(j.Level, 0), 4)]
	msg := "[" + j.App + "] " + j.Message
	if j.User != "" && j.User != "--" {
		msg += " · " + j.User
	}
	if j.URL != "" && j.URL != "--" {
		msg += " · " + j.URL
	}
	return logEntry{t, level, msg}, err == nil
}

// logLines liest Zeile für Zeile; überlange Zeilen werden gekürzt statt das Lesen abzubrechen.
func logLines(r io.Reader, fn func(string)) error {
	br := bufio.NewReaderSize(r, 64<<10)
	var line []byte
	for {
		part, prefix, err := br.ReadLine()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		if len(line) < 64<<10 {
			line = append(line, part...)
		}
		if !prefix {
			fn(string(line))
			line = line[:0]
		}
	}
}

// logFile liest das Ende einer Datei; Folgezeilen (ohne Zeitstempel) hängen am Eintrag davor.
func logFile(path string, parse func(string) (logEntry, bool), add func(logEntry)) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	if fi, err := f.Stat(); err == nil && fi.Size() > logTailBytes {
		if _, err := f.Seek(-logTailBytes, io.SeekEnd); err != nil {
			return err
		}
	}
	var cur logEntry
	have := false
	err = logLines(f, func(line string) {
		if e, ok := parse(line); ok {
			if have {
				add(cur)
			}
			cur, have = e, true
		} else if have && len(cur.Msg) < logMaxMsg*4 && (strings.HasPrefix(line, "\t") || strings.HasPrefix(line, " ")) {
			cur.Msg += " " + strings.TrimSpace(line)
		}
	})
	if have {
		add(cur)
	}
	return err
}

func (a *updateAgent) logExec(ctx context.Context, name string, args ...string) (io.ReadCloser, func() error, error) {
	if a.logRun != nil {
		return a.logRun(ctx, name, args...)
	}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = 5 * time.Second
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, nil, err
	}
	return out, cmd.Wait, nil
}

func (a *updateAgent) logStream(ctx context.Context, fn func(string), name string, args ...string) error {
	out, wait, err := a.logExec(ctx, name, args...)
	if err != nil {
		return err
	}
	err = logLines(out, fn)
	_ = out.Close()
	if werr := wait(); err == nil {
		err = werr
	}
	return err
}

const logAbsentMark = "PDH-ABSENT"

// logDockerScript: Container-Protokolle kommen auf beiden Ausgaben; alles Veränderliche als Argument.
const logDockerScript = `exec docker logs --timestamps --since "$1" --until "$2" "$3" 2>&1`

// logParseDocker: eine Zeile aus „docker logs --timestamps“.
func logParseDocker(line string, level func(string) string) (logEntry, bool) {
	ts, msg, _ := strings.Cut(line, " ")
	t, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil {
		return logEntry{}, false
	}
	msg = logANSI.ReplaceAllString(msg, "")
	lv := ""
	if level != nil {
		lv = level(msg)
	}
	switch {
	case lv != "":
	case logWordError.MatchString(msg):
		lv = "error"
	case logWordWarn.MatchString(msg):
		lv = "warn"
	default:
		lv = "info"
	}
	return logEntry{t, lv, msg}, true
}

func (a *updateAgent) logJournal(ctx context.Context, src logSource, from, to string, c *logCollect) error {
	args := []string{"-o", "json", "--no-pager", "-q", "--since", "@" + from, "--until", "@" + to}
	for _, u := range src.units {
		args = append(args, "-u", u)
	}
	return a.logStream(ctx, func(line string) {
		if e, ok := logParseJournal(line); ok {
			if src.level != nil {
				if lv := src.level(e.Msg); lv != "" {
					e.Level = lv
				}
			}
			c.add(e)
		}
	}, "journalctl", args...)
}

// logExtra liest einen Zusatzdienst aus Dienst und/oder Containern. absent: beides gibt es nicht.
func (a *updateAgent) logExtra(ctx context.Context, src logSource, from, to string, c *logCollect) (absent bool, err error) {
	var names []string
	dockerErr := a.logStream(ctx, func(line string) {
		name, image, _ := strings.Cut(line, "\t")
		ref, ok := svcParseImage(image)
		if slices.Contains(src.containers, name) || (ok && slices.Contains(src.images, ref.Repo)) {
			names = append(names, name)
		}
	}, "docker", "ps", "-a", "--format", "{{.Names}}\t{{.Image}}")

	args := []string{"list-unit-files", "--no-legend", "--plain"}
	for _, u := range src.units {
		args = append(args, u+".service")
	}
	unit := false
	// ohne Treffer endet systemctl mit Fehler – es zählt nur, ob etwas genannt wird
	_ = a.logStream(ctx, func(line string) { unit = unit || strings.TrimSpace(line) != "" }, "systemctl", args...)

	if unit {
		err = a.logJournal(ctx, src, from, to, c)
	}
	for _, name := range names {
		derr := a.logStream(ctx, func(line string) {
			if e, ok := logParseDocker(line, src.level); ok {
				c.add(e)
			}
		}, "sh", "-c", logDockerScript, "sh", from, to, name)
		if derr != nil && err == nil {
			err = errors.New("Protokoll des Containers " + name + " nicht lesbar")
		}
	}
	if !unit && len(names) == 0 {
		if dockerErr != nil && !errors.Is(dockerErr, exec.ErrNotFound) {
			return false, errors.New("Docker lässt sich nicht abfragen")
		}
		return true, nil
	}
	return false, err
}

// logNextcloudScript liest die Nextcloud-Protokolldatei als Eigentümer von occ: Der Pfad stammt aus
// der Nextcloud-Einstellung, als root gelesen könnte er auf jede Datei zeigen.
func logNextcloudScript(dir string) string {
	return `set -e
[ -f '` + dir + `/occ' ] || { echo ` + logAbsentMark + `; exit 0; }
cd '` + dir + `'
U="$(stat -c %U occ)"
[ "$U" != root ] || { echo "occ gehört root" >&2; exit 3; }
F="$(runuser -u "$U" -- php occ config:system:get logfile 2>/dev/null || true)"
[ -n "$F" ] || F="$(runuser -u "$U" -- php occ config:system:get datadirectory)/nextcloud.log"
runuser -u "$U" -- test -r "$F"
for f in "$F.1" "$F"; do
  runuser -u "$U" -- tail -c ` + strconv.Itoa(logTailBytes) + ` "$f" 2>/dev/null || true
done
`
}

// logsHandler: GET /v1/logs?source=…&from=…&to=…[&level=&q=&limit=&ncdir=]
func (a *updateAgent) logsHandler(w http.ResponseWriter, r *http.Request) {
	reply := func(code int, v logReply) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	q := r.URL.Query()
	id := q.Get("source")
	src, known := logSources[id]
	from, err1 := strconv.ParseInt(q.Get("from"), 10, 64)
	to, err2 := strconv.ParseInt(q.Get("to"), 10, 64)
	if !known || err1 != nil || err2 != nil {
		reply(http.StatusBadRequest, logReply{Error: "unbekannte Quelle oder kein Zeitraum"})
		return
	}
	if a.mode == "docker" {
		reply(http.StatusOK, logReply{Error: "im Docker-Testsystem nicht verfügbar"})
		return
	}
	c := &logCollect{from: time.Unix(from, 0), to: time.Unix(to+1, 0), level: logRank[q.Get("level")],
		text: strings.ToLower(strings.TrimSpace(q.Get("q"))), limit: logMaxLines}
	if n, err := strconv.Atoi(q.Get("limit")); err == nil && n > 0 && n < logMaxLines {
		c.limit = n
	}
	ctx, cancel := context.WithTimeout(r.Context(), logTimeout)
	defer cancel()

	var err error
	absent := false
	until := strconv.FormatInt(to+1, 10)
	switch {
	case len(src.containers) > 0:
		absent, err = a.logExtra(ctx, src, q.Get("from"), until, c)
	case id == "nextcloud":
		dir := q.Get("ncdir")
		if !ncDirRe.MatchString(dir) || strings.Contains(dir, "..") {
			reply(http.StatusBadRequest, logReply{Error: "ungültiges Nextcloud-Verzeichnis"})
			return
		}
		err = a.logStream(ctx, func(line string) {
			if line == logAbsentMark {
				absent = true
			}
			if e, ok := logParseNextcloud(line); ok {
				c.add(e)
			}
		}, "sh", "-c", logNextcloudScript(dir))
		if err != nil {
			err = errors.New("Nextcloud-Protokoll nicht lesbar (Nextcloud auf diesem Server?)")
		}
	case len(src.units) > 0:
		err = a.logJournal(ctx, src, q.Get("from"), until, c)
	default:
		root := a.logDir
		if root == "" {
			root = "/var/log"
		}
		found, haveDir := false, false
		for _, pattern := range src.files {
			if fi, serr := os.Stat(filepath.Join(root, filepath.Dir(filepath.FromSlash(pattern)))); serr == nil && fi.IsDir() {
				haveDir = true
			}
			paths, _ := filepath.Glob(filepath.Join(root, filepath.FromSlash(pattern)))
			for _, p := range paths {
				found = true
				if ferr := logFile(p, src.parse, c.add); ferr != nil && err == nil {
					err = ferr
				}
			}
		}
		if !found && !haveDir {
			absent = true
		} else if !found {
			err = errors.New("keine Protokolldatei gefunden")
		}
	}
	c.trim()
	res := logReply{OK: true, Entries: c.entries, More: c.more, Absent: absent && err == nil}
	if err != nil {
		res.OK, res.Error = false, err.Error()
		if ctx.Err() != nil {
			res.Error = "Zeitraum zu groß – bitte kürzer wählen"
		}
	}
	reply(http.StatusOK, res)
}
