package web

// Serverauslastung, Kachel „Optimierung“: je Wert jetzt, Vorschlag, Begründung.
//
// Zwischenspeicher (nur der eigene Valkey auf diesem Server): Speichergrenze und Verfahren ändert der Update-Agent per
// Knopf, nur der Zwischenspeicher startet neu. Verlauf und Zurücksetzen liegen beim Agenten (je Server). Die Haltezeit
// der Einträge (cache.MaxTTL) ist eine Sicherheitsregel und nicht einstellbar.
// Datenbank: nur Vorschlag mit Befehl zum Kopieren – das PDH ändert an der Datenbank nichts.

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"pdh/internal/core/sysload"
)

// loadCachePolicies: Verfahren bei vollem Speicher (dieselbe Liste wie im Update-Agenten).
var loadCachePolicies = []struct{ Key, Label string }{
	{"allkeys-lru", "Am längsten ungenutzte Einträge entfernen (empfohlen)"},
	{"allkeys-lfu", "Am seltensten genutzte Einträge entfernen"},
	{"volatile-lru", "Nur Einträge mit Ablaufzeit, am längsten ungenutzte zuerst"},
	{"volatile-ttl", "Nur Einträge mit Ablaufzeit, die bald ablaufenden zuerst"},
	{"noeviction", "Nichts entfernen – neue Einträge werden abgelehnt"},
}

func loadPolicyKnown(p string) bool {
	return slices.ContainsFunc(loadCachePolicies, func(x struct{ Key, Label string }) bool { return x.Key == p })
}

type loadTuneValues struct {
	MaxMB  int    `json:"maxmemory_mb"`
	Policy string `json:"policy"`
}

type loadTuneChange struct {
	At   time.Time      `json:"at"`
	By   string         `json:"by"`
	From loadTuneValues `json:"from"`
	To   loadTuneValues `json:"to"`
}

// loadTuning: Antwort von /v1/valkey/tuning.
type loadTuning struct {
	Installed bool             `json:"installed"`
	MaxMB     int              `json:"maxmemory_mb"`
	Policy    string           `json:"policy"`
	ServiceMB int              `json:"service_max_mb"`
	MinMB     int              `json:"min_mb"`
	LimitMB   int              `json:"limit_mb"`
	Revert    *loadTuneValues  `json:"revert"`
	Blocked   *loadTuneValues  `json:"revert_blocked"` // vorheriger Stand außerhalb der heutigen Grenzen
	History   []loadTuneChange `json:"history"`
}

// loadSuggestCache: Vorschlag für Speichergrenze und Verfahren mit Begründung.
func loadSuggestCache(lang string, t loadTuning, st loadCacheStatus) (mb int, why, policy, whyPolicy string) {
	mb = t.MaxMB
	full := st.Healthy && st.MaxBytes > 0 && st.UsedBytes*10 > st.MaxBytes*9
	switch {
	case t.LimitMB > 0 && t.MaxMB > t.LimitMB:
		mb, why = t.LimitMB, tr(lang, "Die Grenze ist höher als ein Achtel des Arbeitsspeichers.")
	case full && st.Evicted > 0 && t.MaxMB*2 <= t.LimitMB:
		mb, why = t.MaxMB*2, tr(lang, "Der Speicher ist fast voll und Einträge wurden verdrängt.")
	case full && st.Evicted > 0:
		mb, why = max(t.LimitMB, t.MaxMB), tr(lang, "Der Speicher ist fast voll; mehr als ein Achtel des Arbeitsspeichers wird nicht vorgeschlagen.")
	default:
		why = tr(lang, "Der Speicher reicht. Solange das PDH dort nichts ablegt, bringt eine größere Grenze nichts.")
	}
	return mb, why, "allkeys-lru", tr(lang, "Ist der Speicher voll, fällt das am längsten Ungenutzte weg; das Ablegen scheitert nie.")
}

// ── Datenbank ────────────────────────────────────────────────

type loadDBHint struct {
	Name, Now, Suggest, Why string
	Fits                    bool
}

type loadDBAdvice struct {
	Note          string // warum es keinen Vorschlag gibt
	Basis         string // womit gerechnet wurde
	Rows          []loadDBHint
	Command, Undo string
	Restart       bool
	Host          string // Server, für dessen Datenbank der Vorschlag gilt
}

type loadDBSettings struct{ Shared, Cache, Work int64 } // Bytes

const loadDBMinRest = 512 // MB; darunter gibt es keinen Befehl

// loadDBOps: so viele Speicherblöcke der Größe work_mem kann eine Verbindung gleichzeitig belegen (zwei Sortier- oder
// Hash-Schritte je Abfrage, je paralleler Prozess, Hash-Tabellen mit hash_mem_multiplier).
func loadDBOps(parallel int, hashMult float64) int {
	return int(math.Ceil(float64(2*(1+max(parallel, 0))) * max(hashMult, 1)))
}

// loadDBSuggest: Arbeitsspeicher abzüglich der anderen Dienste und einer Reserve fürs Betriebssystem, begrenzt durch die
// Grenze des Datenbankdienstes. Werte in MB; work = 0, wenn nicht einmal 1 MB je Block bleibt. shared_buffers und alle
// work_mem zusammen bleiben unter rest.
func loadDBSuggest(totalMB, otherMB, limitMB int64, maxConn, ops int) (shared, cacheMB, work, rest int64) {
	reserve := min(max(totalMB/10, 512), 2048)
	rest = max(totalMB-otherMB-reserve, 0)
	if limitMB > 0 {
		rest = min(rest, limitMB-limitMB/8)
	}
	step := func(v int64) int64 { return v / 64 * 64 }
	shared = step(min(max(rest/4, 128), 8192))
	cacheMB = step(max(rest*3/4, shared))
	work = min(max(rest-shared, 0)/2/int64(max(maxConn, 1)*max(ops, 1)), 64)
	return
}

func loadMB(b int64) string { return strconv.FormatInt(b>>20, 10) + " MB" }

// loadUnitRe: nur ein solcher Dienstname kommt in einen Befehl zum Kopieren.
var loadUnitRe = regexp.MustCompile(`^postgresql[A-Za-z0-9@._-]*\.service$`)

var loadClusterRe = regexp.MustCompile(`^([0-9]{1,3})/([A-Za-z0-9_-]{1,40})$`)

// loadDBOrigin: woher ein Wert kommt (pg_settings). Davon hängt ab, wie man ihn zurücknimmt.
type loadDBOrigin struct {
	Source, File string
	Pending      bool // eine geänderte Einstellung wartet auf den Neustart
}

// loadDBInput: alles, woraus der Vorschlag gerechnet wird.
type loadDBInput struct {
	Total, Others, Limit    uint64 // Arbeitsspeicher, andere Dienste, Grenze der Datenbank-Dienste (0 = keine)
	OthersKnown             bool
	LimitUnknown            bool // die Grenze des verbundenen Datenbankdienstes ist nicht eindeutig
	MaxConn, Parallel, Port int
	HashMult                float64
	Cluster                 string // „17/main“ unter Debian
	Unit                    string // Dienst, in dem der Serverprozess nachweislich läuft; "" = unbekannt
	Cur                     loadDBSettings
	Origin                  map[string]loadDBOrigin
}

// loadDBLocked: an dieser Stelle festgelegte Werte ändert ALTER SYSTEM nicht wirksam.
func loadDBLocked(o loadDBOrigin) bool {
	switch o.Source {
	case "command line", "environment variable", "override", "database", "user", "client", "session":
		return true
	}
	return false
}

// loadDBAdviceFor: Vorschläge zu den drei Werten; nur abweichende (mehr als ein Viertel) kommen in den Befehl. Geprüft
// wird der Stand, der danach wirklich gilt (auch die unveränderten Werte): shared_buffers und alle work_mem zusammen
// bleiben unter dem Rest, sonst gibt es eine wirksame Senkung oder nur einen Hinweis. Ohne sichere Rechengrundlage
// gibt es keinen Befehl.
func loadDBAdviceFor(lang string, in loadDBInput) loadDBAdvice {
	var a loadDBAdvice
	note := func(msg string) loadDBAdvice {
		a.Note = tr(lang, msg)
		return a
	}
	if in.Total == 0 {
		return note("Der Arbeitsspeicher dieses Rechners ist nicht bekannt – ohne ihn gibt es keinen Vorschlag.")
	}
	if !in.OthersKnown {
		return note("Es gibt gerade keine aktuelle Messung der anderen Dienste – ohne sie gibt es keinen Vorschlag.")
	}
	if in.LimitUnknown || in.Unit == "" {
		return note("Welche Speichergrenze für den Datenbankdienst gilt, lässt sich nicht eindeutig feststellen – deshalb gibt es keinen Befehl.")
	}
	for _, o := range in.Origin {
		if o.Pending {
			return note("Eine frühere Änderung an der Datenbank wartet noch auf den Neustart. Danach gibt es wieder einen Vorschlag.")
		}
	}
	shared, cacheMB, work, rest := loadDBSuggest(int64(in.Total>>20), int64(in.Others>>20), int64(in.Limit>>20), in.MaxConn, loadDBOps(in.Parallel, in.HashMult))
	if rest < loadDBMinRest {
		return note("Neben den anderen Diensten bleibt zu wenig Arbeitsspeicher für einen Vorschlag. Nicht erhöhen.")
	}
	a.Basis = tr(lang, "Gerechnet mit %s Arbeitsspeicher, %s für andere Dienste, einer Reserve fürs Betriebssystem, höchstens %d Verbindungen und je Verbindung bis zu %d Sortierungen und Hash-Tabellen gleichzeitig.",
		loadSize(int64(in.Total)), loadSize(int64(in.Others)), in.MaxConn, loadDBOps(in.Parallel, in.HashMult))
	if in.Limit > 0 {
		a.Basis += " " + tr(lang, "Der Dienst der Datenbank ist auf %s begrenzt.", loadSize(int64(in.Limit)))
	}
	psql := "sudo -u postgres psql"
	if in.Port > 0 {
		psql += " -p " + strconv.Itoa(in.Port)
	}
	var cmds, undo []string
	var workCmd, workUndo []string // eigene Gruppe: ihre Reihenfolge zum Neustart zählt
	near := func(now, mb int64) bool { return now*4 >= (mb<<20)*3 && now*4 <= (mb<<20)*5 }
	sharedWhy := tr(lang, "Eigener Speicher der Datenbank: etwa ein Viertel dessen, was ihr bleibt. Wirkt erst nach einem Neustart der Datenbank.")
	cacheWhy := tr(lang, "Schätzung für den Planer, wie viel zum Zwischenspeichern da ist. Belegt selbst nichts.")
	workWhy := tr(lang, "Gilt je Sortierung und Hash-Tabelle; alle zusammen dürfen den freien Speicher nicht übersteigen.")

	// Stand danach, in MB (aufgerundet)
	blocks := int64(max(in.MaxConn, 1) * loadDBOps(in.Parallel, in.HashMult))
	up := func(b int64) int64 { return (b + 1<<20 - 1) >> 20 }
	endShared, endWork := up(in.Cur.Shared), up(in.Cur.Work)
	// work_mem gilt je Sortierung, nicht je Verbindung: nie unter die Vorgabe erhöhen und nie über das Budget
	keepWork := work < 1 || (work < 4 && in.Cur.Work <= 4<<20)
	newWork := !keepWork && !loadDBLocked(in.Origin["work_mem"]) && !near(in.Cur.Work, work)
	if newWork {
		endWork = work
	}
	// shared_buffers höchstens so groß, wie neben allen work_mem bleibt
	target := min(shared, max(rest-endWork*blocks, 0)/64*64)
	tooMuch := endShared+endWork*blocks > rest
	newShared := !loadDBLocked(in.Origin["shared_buffers"]) && target >= 128 && (!near(in.Cur.Shared, target) || (tooMuch && endShared > target))
	if newShared {
		endShared = target
	}
	if endShared+endWork*blocks > rest {
		keep := func(name string, now int64, why string) loadDBHint {
			return loadDBHint{Name: name, Now: loadMB(now), Suggest: loadMB(now), Why: why}
		}
		a.Rows = []loadDBHint{keep("shared_buffers", in.Cur.Shared, sharedWhy), keep("work_mem", in.Cur.Work, workWhy)}
		// die Schätzung belegt selbst nichts und bleibt sichtbar; die beiden anderen ohne Vorschlag
		a.Rows[0].Suggest, a.Rows[1].Suggest = "–", "–"
		cache := loadDBHint{Name: "effective_cache_size", Now: loadMB(in.Cur.Cache), Suggest: loadMB(cacheMB << 20), Why: cacheWhy, Fits: near(in.Cur.Cache, cacheMB)}
		a.Rows = append(a.Rows, cache)
		return note("Mit diesen Werten können alle Verbindungen zusammen mehr Arbeitsspeicher belegen, als frei ist. Ein sicherer Befehl lässt sich nicht berechnen – weniger Verbindungen (max_connections) oder mehr Arbeitsspeicher helfen.")
	}

	add := func(name string, now, mb int64, why string, restart, change, fits bool) {
		h := loadDBHint{Name: name, Now: loadMB(now), Suggest: loadMB(mb << 20), Why: why, Fits: fits}
		o := in.Origin[name]
		if loadDBLocked(o) {
			if !h.Fits {
				h.Why += " " + tr(lang, "Der Wert ist an anderer Stelle festgelegt; ein Befehl würde nicht wirken.")
			}
			a.Rows = append(a.Rows, h)
			return
		}
		a.Rows = append(a.Rows, h)
		if !change {
			return
		}
		into, back := &cmds, &undo
		if name == "work_mem" {
			into, back = &workCmd, &workUndo
		}
		*into = append(*into, fmt.Sprintf(`%s -c "ALTER SYSTEM SET %s = '%dMB'"`, psql, name, mb))
		// Zurücknehmen stellt den alten Wert her: stand er nicht in postgresql.auto.conf, genügt RESET. Ist die Herkunft
		// nicht lesbar, wird der alte Wert gesetzt – das stimmt immer.
		if o.Source == "default" || (o.File != "" && !strings.HasSuffix(o.File, "postgresql.auto.conf")) {
			*back = append(*back, fmt.Sprintf(`%s -c "ALTER SYSTEM RESET %s"`, psql, name))
		} else {
			*back = append(*back, fmt.Sprintf(`%s -c "ALTER SYSTEM SET %s = '%dkB'"`, psql, name, now>>10))
		}
		a.Restart = a.Restart || restart
	}
	switch {
	case loadDBLocked(in.Origin["shared_buffers"]):
		add("shared_buffers", in.Cur.Shared, shared, sharedWhy, true, false, near(in.Cur.Shared, shared))
	default:
		if target < shared {
			sharedWhy += " " + tr(lang, "Mehr passt neben den möglichen work_mem aller Verbindungen nicht.")
		}
		show := target
		if !newShared {
			show = in.Cur.Shared >> 20
		}
		add("shared_buffers", in.Cur.Shared, show, sharedWhy, true, newShared, !newShared)
	}
	fits := near(in.Cur.Cache, cacheMB)
	add("effective_cache_size", in.Cur.Cache, cacheMB, cacheWhy, false, !fits, fits)
	switch {
	case keepWork:
		a.Rows = append(a.Rows, loadDBHint{Name: "work_mem", Now: loadMB(in.Cur.Work), Suggest: loadMB(in.Cur.Work), Fits: true,
			Why: tr(lang, "Bei so vielen möglichen Verbindungen nicht erhöhen.")})
	default:
		add("work_mem", in.Cur.Work, work, workWhy, false, newWork, near(in.Cur.Work, work))
	}
	if len(cmds)+len(workCmd) > 0 {
		reload := psql + ` -c "SELECT pg_reload_conf()"`
		apply := reload
		if a.Restart {
			apply = "sudo systemctl restart " + in.Unit // genau die Instanz, nie der Sammeldienst
		}
		// Ein höheres work_mem gilt schon beim Neuladen, ein neues shared_buffers erst nach dem Neustart: deshalb
		// erhöht work_mem erst danach – sonst läge ein Zwischenstand über dem Budget.
		// mit && verkettet: scheitert ein Schritt, etwa der Neustart, läuft nichts mehr
		script := func(first, work []string, up bool) string {
			lines := slices.Clone(first)
			if a.Restart && up && len(work) > 0 {
				lines = append(append(append(lines, apply), work...), reload)
			} else {
				lines = append(append(lines, work...), apply)
			}
			return strings.Join(lines, " && \\\n")
		}
		a.Command = script(cmds, workCmd, work<<20 > in.Cur.Work)
		a.Undo = script(undo, workUndo, in.Cur.Work > work<<20)
	}
	return a
}

// loadDBLimit: kleinste Speichergrenze (memory.max) des Dienstes, in dem der Serverprozess der eigenen Verbindung läuft,
// samt seiner Eltern (0 = keine), und der Name dieses Dienstes. ok = false, wenn kein lokaler Dienst den Prozess enthält
// (entfernte Datenbank, auch hinter einem Tunnel, oder ohne Dienst gestartet) oder eine Grenze nicht lesbar ist. Nachweis:
// die PID (pg_backend_pid) steht in cgroup.procs, und der lokale Prozess startete zur selben Zeit wie die Verbindung
// (backend_start) – eine zufällig gleiche PID auf einem anderen Rechner reicht so nicht. Der Clustername allein beweist
// nichts; nennt er einen Debian-Cluster, muss der Dienst dazu passen.
func loadDBLimit(root, cluster string, pid int, started float64) (low uint64, name string, ok bool) {
	top := filepath.Join(root, "sys", "fs", "cgroup")
	system := filepath.Join(top, "system.slice")
	unit := ""
	for _, pat := range []string{"system-postgresql.slice/postgresql*.service", "postgresql*.service"} {
		found, _ := filepath.Glob(filepath.Join(system, filepath.FromSlash(pat)))
		for _, dir := range found {
			procs, err := os.ReadFile(filepath.Join(dir, "cgroup.procs"))
			if err == nil && slices.Contains(strings.Fields(string(procs)), strconv.Itoa(pid)) {
				unit = dir
			}
		}
	}
	name = filepath.Base(unit)
	if m := loadClusterRe.FindStringSubmatch(cluster); unit == "" || !loadUnitRe.MatchString(name) ||
		(m != nil && name != "postgresql@"+m[1]+"-"+m[2]+".service") {
		return 0, "", false
	}
	if local, known := loadProcStarted(root, pid); !known || math.Abs(local-started) > 5 {
		return 0, "", false
	}
	for dir := unit; dir != top && dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		b, err := os.ReadFile(filepath.Join(dir, "memory.max"))
		if errors.Is(err, os.ErrNotExist) {
			continue // ohne Speicher-Regler an dieser Stelle
		}
		if err != nil {
			return 0, "", false
		}
		v := strings.TrimSpace(string(b))
		if v == "max" {
			continue
		}
		n, err := strconv.ParseUint(v, 10, 64)
		if err != nil {
			return 0, "", false
		}
		if low == 0 || n < low {
			low = n
		}
	}
	return low, name, true
}

// loadProcStarted: Startzeit eines lokalen Prozesses (Sekunden seit 1970) aus /proc; die Ticks dort zählen 100 je Sekunde.
func loadProcStarted(root string, pid int) (float64, bool) {
	stat, err := os.ReadFile(filepath.Join(root, "proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return 0, false
	}
	// der Name in Klammern kann Leerzeichen enthalten; Feld 22 ist das zwanzigste dahinter
	f := strings.Fields(string(stat[strings.LastIndexByte(string(stat), ')')+1:]))
	if len(f) < 20 {
		return 0, false
	}
	ticks, err := strconv.ParseFloat(f[19], 64)
	if err != nil {
		return 0, false
	}
	sys, err := os.ReadFile(filepath.Join(root, "proc", "stat"))
	if err != nil {
		return 0, false
	}
	for _, line := range strings.Split(string(sys), "\n") {
		if v, found := strings.CutPrefix(line, "btime "); found {
			boot, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
			return boot + ticks/100, err == nil
		}
	}
	return 0, false
}

// loadDBServices: Speicher der anderen Dienste. Bekannt nur, wenn mindestens das PDH selbst gemessen ist.
func loadDBServices(list []sysload.Service) (others uint64, known bool) {
	for _, v := range list {
		if v.Mem == nil || v.Name == "PostgreSQL" {
			continue
		}
		others += *v.Mem
		known = known || v.Name == "PDH"
	}
	return others, known
}

// loadDBOptimize: Werte lesen und vorschlagen; nur lesend.
func (h *Handler) loadDBOptimize(ctx context.Context, lang string, s sysload.Sample) loadDBAdvice {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	in := loadDBInput{Origin: map[string]loadDBOrigin{}}
	var addr string
	var pid int
	var started float64
	fail := func(err error) loadDBAdvice {
		h.loadWarn(err, "einstellungen der datenbank nicht lesbar")
		return loadDBAdvice{Note: tr(lang, "Die Einstellungen der Datenbank sind gerade nicht lesbar.")}
	}
	if err := h.db.QueryRow(ctx, `SELECT pg_size_bytes(current_setting('shared_buffers')), pg_size_bytes(current_setting('effective_cache_size')),
		pg_size_bytes(current_setting('work_mem')), current_setting('max_connections')::int, current_setting('max_parallel_workers_per_gather')::int,
		COALESCE(current_setting('hash_mem_multiplier', true), '1')::float8, current_setting('port')::int, current_setting('cluster_name'),
		COALESCE(host(inet_server_addr()), ''), pg_backend_pid(),
		COALESCE((SELECT extract(epoch FROM backend_start) FROM pg_stat_activity WHERE pid = pg_backend_pid()), 0)::float8`).
		Scan(&in.Cur.Shared, &in.Cur.Cache, &in.Cur.Work, &in.MaxConn, &in.Parallel, &in.HashMult, &in.Port, &in.Cluster, &addr, &pid, &started); err != nil {
		return fail(err)
	}
	if !loadLocalAddr(addr) {
		return loadDBAdvice{Note: tr(lang, "Die Datenbank läuft auf einem anderen Rechner – seinen Arbeitsspeicher kennt das PDH nicht.")}
	}
	rows, err := h.db.Query(ctx, `SELECT name, source, COALESCE(sourcefile, ''), pending_restart FROM pg_settings
		WHERE name IN ('shared_buffers', 'effective_cache_size', 'work_mem')`)
	if err != nil {
		return fail(err)
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		var o loadDBOrigin
		if err := rows.Scan(&name, &o.Source, &o.File, &o.Pending); err != nil {
			return fail(err)
		}
		in.Origin[name] = o
	}
	if err := rows.Err(); err != nil {
		return fail(err)
	}
	if s.MemTotal != nil {
		in.Total = *s.MemTotal
	}
	in.Others, in.OthersKnown = loadDBServices(s.Services)
	limit, unit, ok := loadDBLimit("/", in.Cluster, pid, started)
	in.Limit, in.Unit, in.LimitUnknown = limit, unit, !ok
	a := loadDBAdviceFor(lang, in)
	a.Host, _ = os.Hostname()
	return a
}

// ── Zwischenspeicher ändern ─────────────────────────────────

func (h *Handler) canTuneCache(r *http.Request) bool {
	return h.canManageLoad(r) && h.canServerConfig(r)
}

// ServerLoadCacheTune: POST /admin/auslastung/zwischenspeicher (maxmemory_mb, policy bzw. revert=1). Wirkt nur auf den
// Valkey dieses Servers, deshalb auch am Spiegelserver erlaubt.
func (h *Handler) ServerLoadCacheTune(w http.ResponseWriter, r *http.Request) {
	if !h.canTuneCache(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	ctx := r.Context()
	u := getUser(r)
	body := map[string]any{"by": strings.TrimSpace(u.FirstName + " " + u.LastName)}
	revert := r.PostFormValue("revert") == "1"
	var err error
	stored := h.cacheLoad(ctx)
	mb, perr := strconv.Atoi(strings.TrimSpace(r.PostFormValue("maxmemory_mb")))
	policy := r.PostFormValue("policy")
	switch {
	case inDocker():
		err = errCacheDocker
	case stored.Mode != cacheModeLocal:
		err = errors.New("Einstellen lässt sich nur der eigene Zwischenspeicher dieses Servers, solange er eingeschaltet ist")
	case revert:
		body["revert"] = true
	case perr != nil || mb < 16 || mb > 1<<22 || !loadPolicyKnown(policy):
		err = errors.New("Bitte eine Speichergrenze in MB (mindestens 16) und ein Verfahren wählen")
	default:
		body["maxmemory_mb"], body["policy"] = mb, policy
	}
	var res loadTuning
	if err == nil {
		// Der Agent prüft damit, ob der Dienst die neuen Werte wirklich geladen hat (nie angezeigt oder protokolliert)
		body["password"] = stored.Password
		// läuft zu Ende, auch wenn der Browser die Seite verlässt
		actx, cancel := context.WithTimeout(context.WithoutCancel(ctx), loadTuneWait)
		err = h.agentJSON(actx, http.MethodPost, "/v1/valkey/tuning", body, &res)
		cancel()
	}
	lg := componentLog("auslastung")
	if err != nil {
		var ae *agentError
		if errors.As(err, &ae) && ae.Kind == agentErrOld {
			err = errors.New("Bitte den Update-Agenten aktualisieren – er kann den Zwischenspeicher noch nicht einstellen")
		}
		lg.Warn().Str("benutzer", u.ID).Str("fehler", err.Error()).Msg("zwischenspeicher nicht geändert")
		h.serverLoadRender(w, r, plainErr(err))
		return
	}
	lg.Info().Str("benutzer", u.ID).Int("maxmemory_mb", res.MaxMB).Str("verfahren", res.Policy).Bool("zurueckgesetzt", revert).Msg("zwischenspeicher eingestellt")
	// der Dienst ist neu: Verbindung neu aufbauen und prüfen, ob die neue Grenze gilt
	cacheApplied.Lock()
	cacheApplied.key = ""
	cacheApplied.Unlock()
	h.cacheReload(context.WithoutCancel(ctx))
	msg := "tuned"
	cctx, cancel := context.WithTimeout(ctx, cacheTestTimeout)
	st := loadCacheStatusNow(cctx)
	cancel()
	if !st.Healthy || (st.MaxBytes > 0 && st.MaxBytes != int64(res.MaxMB)<<20) {
		msg = "unchecked"
	}
	http.Redirect(w, r, loadPath+"/zwischenspeicher?msg="+msg, http.StatusSeeOther)
}
