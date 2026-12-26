package web

// Seite „Serverauslastung“ (Verwaltung, /admin/auslastung) und Widget. Seite, Speichern und Widget prüfen
// dieselben Rechte (system.load_view bzw. system.load_manage, nur überall). Die Verläufe sind Liniendiagramme
// als SVG vom Server: Mittel durchgezogen, Höchstwert gestrichelt, dazu Zahlen als Text.

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/sysload"
	"pdh/internal/core/users"
)

const loadPath = "/admin/auslastung"

func (h *Handler) serverLoadRoutes(r chi.Router) {
	r.Get(loadPath, h.ServerLoadPage)
	r.Get(loadPath+"/dienste", h.ServerLoadPage)
	r.Get(loadPath+"/datenbank", h.ServerLoadPage)
	r.Get(loadPath+"/zwischenspeicher", h.ServerLoadPage)
	r.Get(loadPath+"/nextcloud", h.ServerLoadPage)
	r.Get(loadPath+"/warnungen", h.ServerLoadPage)
	r.Post(loadPath+"/warnungen", h.ServerLoadRulesSave)
	r.Post(loadPath+"/zwischenspeicher", h.ServerLoadCacheTune)
}

func (h *Handler) canViewLoad(r *http.Request) bool {
	return coreOpen(r) && h.hasPermEverywhere(r, permLoadView)
}

func (h *Handler) canManageLoad(r *http.Request) bool {
	return h.canViewLoad(r) && h.hasPermEverywhere(r, permLoadManage)
}

// ── Zeiträume und Diagramme ──────────────────────────────────

type loadRange struct {
	Key, Label   string
	Span, Bucket time.Duration
	Hourly       bool // aus den Stundenwerten
	Layout       string
}

var loadRanges = []loadRange{
	{"1h", "Stunde", time.Hour, time.Minute, false, "15:04"},
	{"24h", "Tag", 24 * time.Hour, 5 * time.Minute, false, "15:04"},
	{"7d", "Woche", 7 * 24 * time.Hour, time.Hour, true, "02.01."},
	{"30d", "Monat", 30 * 24 * time.Hour, 4 * time.Hour, true, "02.01."},
	{"1j", "Jahr", 365 * 24 * time.Hour, 24 * time.Hour, true, "01.2006"},
}

// loadRangeFor: unbekannt = ein Tag.
func loadRangeFor(key string) loadRange {
	for _, r := range loadRanges {
		if r.Key == key {
			return r
		}
	}
	return loadRanges[1]
}

type loadPoint struct {
	At       time.Time
	Avg, Max float64
}

type loadSeries struct {
	Name           string
	Points         []loadPoint
	UseMax, Dashed bool
}

type loadLine struct {
	Points string
	Dashed bool
}

type loadLimit struct {
	Y     string
	Class string
}

type loadChartView struct {
	Title         string
	Lines         []loadLine
	Legend        []loadSeries
	Limits        []loadLimit
	Top, Half     string
	From, Mid, To string
	Last, Peak    string
	LimitText     string
	Empty         bool
	scale         float64
}

// Zeichenfläche (SVG-Einheiten).
const loadW, loadH = 600.0, 160.0

func loadY(v, top float64) float64 { return loadH - 2 - min(max(v/top, 0), 1)*(loadH-4) }

// Zahlen stehen auf den Seiten der Serverauslastung mit Komma.
func loadSize(n int64) string { return strings.Replace(humanSize(n), ".", ",", 1) }

func loadDecimal(v float64, places int) string {
	return strings.Replace(strconv.FormatFloat(v, 'f', places, 64), ".", ",", 1)
}

// loadFormat: Wert mit Einheit; "B" und "B/s" werden lesbar gekürzt.
func loadFormat(v float64, unit string) string {
	switch unit {
	case "B":
		return loadSize(int64(v))
	case "B/s":
		return loadSize(int64(v)) + "/s"
	}
	return fmt.Sprintf("%.0f %s", v, unit)
}

// loadChart: top = 0 richtet die Höhe nach den Werten. Lücken in der Messung bleiben Lücken.
func loadChart(title, unit string, top float64, rg loadRange, to time.Time, series ...loadSeries) loadChartView {
	from := to.Add(-rg.Span)
	c := loadChartView{Title: title, Empty: true}
	var peak, last float64
	var lastAt time.Time
	for _, s := range series {
		for _, p := range s.Points {
			v := p.Avg
			if s.UseMax {
				v = p.Max
			}
			c.Empty = false
			peak = max(peak, p.Max, v)
			if !s.UseMax && !p.At.Before(lastAt) {
				last, lastAt = v, p.At
			}
		}
	}
	if c.Empty {
		return c
	}
	if top <= 0 {
		top = max(peak*1.1, 1)
	}
	c.scale = top
	for _, s := range series {
		var pts []string
		var prev time.Time
		flush := func() {
			if len(pts) == 1 { // ein einzelner Wert: kurzer Strich
				x, y, _ := strings.Cut(pts[0], ",")
				f, _ := strconv.ParseFloat(x, 64)
				pts = append(pts, fmt.Sprintf("%.1f,%s", f+2, y))
			}
			if len(pts) > 0 {
				c.Lines = append(c.Lines, loadLine{Points: strings.Join(pts, " "), Dashed: s.Dashed})
			}
			pts = nil
		}
		for _, p := range s.Points {
			if !prev.IsZero() && p.At.Sub(prev) > rg.Bucket*3/2 {
				flush()
			}
			prev = p.At
			v := p.Avg
			if s.UseMax {
				v = p.Max
			}
			x := min(max(float64(p.At.Sub(from))/float64(rg.Span), 0), 1) * loadW
			pts = append(pts, fmt.Sprintf("%.1f,%.1f", x, loadY(v, top)))
		}
		flush()
		if len(series) > 1 {
			c.Legend = append(c.Legend, s)
		}
	}
	local := func(t time.Time) string { return t.In(workLocation).Format(rg.Layout) }
	c.From, c.Mid, c.To = local(from), local(from.Add(rg.Span/2)), local(to)
	c.Top, c.Half = loadFormat(top, unit), loadFormat(top/2, unit)
	c.Last, c.Peak = loadFormat(last, unit), loadFormat(peak, unit)
	return c
}

// limit zeichnet die Warngrenzen ein (auch als Text, nicht nur farbig).
func (c *loadChartView) limit(r sysload.Rule, unit, lang string) {
	if c.Empty || !r.On {
		return
	}
	c.Limits = []loadLimit{{fmt.Sprintf("%.1f", loadY(r.Warn, c.scale)), "warn"}, {fmt.Sprintf("%.1f", loadY(r.Crit, c.scale)), "crit"}}
	c.LimitText = tr(lang, "Gelb ab %s, Rot ab %s", loadFormat(r.Warn, unit), loadFormat(r.Crit, unit))
}

// loadHistory: Verlauf eines Servers je Wert, auf die Schritte des Zeitraums zusammengefasst.
func (h *Handler) loadHistory(ctx context.Context, node string, rg loadRange, to time.Time, keys, prefixes []string) (map[string][]loadPoint, error) {
	var sql string
	like := []string{}
	for _, p := range prefixes {
		like = append(like, p+"%")
	}
	args := []any{node, to.Add(-rg.Span), append([]string{}, keys...), like} // nur die gezeigten Werte
	switch {
	case !rg.Hourly:
		sql = `SELECT metric, date_bin($5::interval, at, TIMESTAMPTZ '2000-01-01 00:00+00') AS b, avg(value), max(value)
			FROM server_load_minute WHERE node = $1 AND at >= $2 AND (metric = ANY($3::text[]) OR metric LIKE ANY($4::text[])) GROUP BY 1, 2 ORDER BY 1, 2`
		args = append(args, rg.Bucket)
	case rg.Bucket >= 24*time.Hour: // Tage in Ortszeit, auch über die Zeitumstellung
		sql = `SELECT metric, date_trunc('day', at, 'Europe/Berlin') AS b, sum(avg * n) / sum(n), max(max)
			FROM server_load_hour WHERE node = $1 AND at >= $2 AND (metric = ANY($3::text[]) OR metric LIKE ANY($4::text[])) GROUP BY 1, 2 ORDER BY 1, 2`
	default:
		sql = `SELECT metric, date_bin($5::interval, at, TIMESTAMPTZ '2000-01-01 00:00+00') AS b, sum(avg * n) / sum(n), max(max)
			FROM server_load_hour WHERE node = $1 AND at >= $2 AND (metric = ANY($3::text[]) OR metric LIKE ANY($4::text[])) GROUP BY 1, 2 ORDER BY 1, 2`
		args = append(args, rg.Bucket)
	}
	rows, err := h.db.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]loadPoint{}
	for rows.Next() {
		var k string
		var p loadPoint
		if err := rows.Scan(&k, &p.At, &p.Avg, &p.Max); err != nil {
			return nil, err
		}
		out[k] = append(out[k], p)
	}
	return out, rows.Err()
}

// loadWeeks: Schätzung „voll in etwa … Wochen“ aus den Stundenwerten der letzten 60 Tage.
func (h *Handler) loadWeeks(ctx context.Context, node, metric string, limit float64) (int, bool) {
	rows, err := h.db.Query(ctx, `SELECT at, avg FROM server_load_hour WHERE node = $1 AND metric = $2 AND at >= now() - interval '60 days' ORDER BY at`, node, metric)
	if err != nil {
		return 0, false
	}
	defer rows.Close()
	var p []sysload.Point
	for rows.Next() {
		var v sysload.Point
		if rows.Scan(&v.At, &v.Value) != nil {
			return 0, false
		}
		p = append(p, v)
	}
	w, ok := sysload.WeeksToFull(p, limit)
	return int(w + 0.5), ok
}

// ── Jetzt-Werte ──────────────────────────────────────────────

type loadTile struct {
	Label, Value, Level, Sub, Icon string
}

// loadTileFor: v = nil heißt „nicht verfügbar“, nie 0.
func loadTileFor(label, icon, key, unit string, v *float64, rules []sysload.Rule, sub string) loadTile {
	t := loadTile{Label: label, Icon: icon, Sub: sub, Level: "none", Value: "nicht verfügbar"}
	if v == nil {
		return t
	}
	t.Value, t.Level = loadFormat(*v, unit), ""
	if r, ok := loadRule(rules, key); ok {
		t.Level = r.Level(*v)
	}
	return t
}

type loadDisk struct {
	Mount, FS, Used, Total, Pct, Level, Read, Write string
	Stalled                                         bool
	Weeks                                           int
	HasWeeks                                        bool
}

type loadNet struct{ Name, Rx, Tx string }

type loadService struct{ Name, CPU, Mem string }

type loadRuleRow struct {
	sysload.Rule
	Label, Unit string
}

type loadAlertRow struct{ Where, Label, Since string }

type loadNodeChoice struct {
	Label, URL string
	Active     bool
}

type ServerLoadData struct {
	BaseData
	Section        string // server | dienste | datenbank | zwischenspeicher | nextcloud | warnungen
	Cache          loadCacheView
	NC             loadNCView
	Advice         *loadDBAdvice // Kachel „Optimierung“ der Datenbank, nil ohne Recht
	TuneErr        string
	Tuned          string // tuned | unchecked
	Path, Self     string
	Refresh        string
	Range          loadRange
	Ranges         []loadNodeChoice
	Nodes          []loadNodeChoice
	Host, Stamp    string
	Fresh          bool
	Tiles          []loadTile
	Disks          []loadDisk
	Nets           []loadNet
	Services       []loadService
	NoContainers   bool
	Passive        bool // Werte des anderen Servers: ohne Container
	MoreDisks      bool
	Charts         []loadChartView
	DB             loadDBInfo
	DBWeeks        int
	DBHasWeeks     bool
	DBDisk         string
	Rules          []loadRuleRow
	Alerts         []loadAlertRow
	CanManage      bool
	Saved, Invalid bool
}

func loadOpt(v *float64, unit string) string {
	if v == nil {
		return "nicht verfügbar"
	}
	return loadFormat(*v, unit)
}

func loadBytes(v *uint64) string {
	if v == nil {
		return "nicht verfügbar"
	}
	return loadSize(int64(*v))
}

// loadNodes: Server mit Werten in den letzten 14 Tagen; der eigene zuerst.
func (h *Handler) loadNodes(ctx context.Context) []loadNodeRow {
	rows, err := h.db.Query(ctx, `SELECT node, host, at FROM server_load_node WHERE node <> $1 AND at >= $2 ORDER BY at DESC`,
		loadDBNode, time.Now().Add(-loadKeepMinute))
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []loadNodeRow
	for rows.Next() {
		var n loadNodeRow
		if rows.Scan(&n.Node, &n.Host, &n.At) == nil {
			out = append(out, n)
		}
	}
	self := h.loadSelf()
	slices.SortStableFunc(out, func(a, b loadNodeRow) int {
		switch {
		case a.Node == self:
			return -1
		case b.Node == self:
			return 1
		}
		return 0
	})
	return out
}

func loadNodeName(n loadNodeRow) string {
	if n.Host != "" {
		return n.Host
	}
	return n.Node
}

// loadSections: Unterseiten.
var loadSections = []string{"dienste", "datenbank", "zwischenspeicher", "nextcloud", "warnungen"}

// ServerLoadPage: GET /admin/auslastung[/dienste|/datenbank|/zwischenspeicher|/nextcloud|/warnungen].
func (h *Handler) ServerLoadPage(w http.ResponseWriter, r *http.Request) {
	h.serverLoadRender(w, r, "")
}

func (h *Handler) serverLoadRender(w http.ResponseWriter, r *http.Request, tuneErr string) {
	if !h.canViewLoad(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	ctx := r.Context()
	q := r.URL.Query()
	d := ServerLoadData{BaseData: h.baseData(r, "server-load", "Serverauslastung", "Serverauslastung"),
		Section: "server", Path: loadPath, Range: loadRangeFor(q.Get("zeit")), CanManage: h.canManageLoad(r),
		Saved: q.Get("msg") == "saved", Invalid: q.Get("msg") == "invalid"}
	if tuneErr != "" {
		d.TuneErr = tr(d.Lang, tuneErr)
	}
	if s := strings.Trim(strings.TrimPrefix(r.URL.Path, loadPath), "/"); slices.Contains(loadSections, s) {
		d.Section, d.Path = s, loadPath+"/"+s
	}
	if m := q.Get("msg"); m == "tuned" || m == "unchecked" {
		d.Tuned = m
	}
	now := time.Now()
	rules := h.loadRules(ctx)

	nodes := h.loadNodes(ctx)
	var node loadNodeRow
	if len(nodes) > 0 {
		node = nodes[0]
		for _, n := range nodes {
			if n.Node == q.Get("server") {
				node = n
			}
		}
	}
	link := func(zeit, server string) string {
		v := url.Values{"zeit": {zeit}}
		if server != "" {
			v.Set("server", server)
		}
		return d.Path + "?" + v.Encode()
	}
	d.Refresh = link(d.Range.Key, node.Node)
	for _, rg := range loadRanges {
		d.Ranges = append(d.Ranges, loadNodeChoice{rg.Label, link(rg.Key, node.Node), rg.Key == d.Range.Key})
	}
	if len(nodes) > 1 {
		for _, n := range nodes {
			d.Nodes = append(d.Nodes, loadNodeChoice{loadNodeName(n), link(d.Range.Key, n.Node), n.Node == node.Node})
		}
	}
	var stored loadStored
	if node.Node != "" {
		d.Host, d.Stamp = loadNodeName(node), node.At.In(workLocation).Format("02.01.2006 15:04")
		if full, ok := h.loadLatest(ctx, node.Node); ok && now.Sub(full.At) <= loadStale {
			stored, d.Fresh = full.Sample, true
		}
	}

	var history map[string][]loadPoint
	if node.Node != "" && (d.Section == "server" || d.Section == "dienste") {
		var err error
		keys, prefixes := []string{"cpu", "mem.pct", "swap.pct", "temp"}, []string{"disk.pct:", "net.rx:", "net.tx:"}
		if d.Section == "dienste" {
			keys, prefixes = nil, []string{"svc."}
		}
		history, err = h.loadHistory(ctx, node.Node, d.Range, now, keys, prefixes)
		h.loadWarn(err, "verlauf nicht lesbar")
	}
	chart := func(title, unit string, top float64, key, ruleKey string) {
		c := loadChart(title, unit, top, d.Range, now,
			loadSeries{Name: "Mittel", Points: history[key]}, loadSeries{Name: "Höchstwert", Points: history[key], UseMax: true, Dashed: true})
		if rule, ok := loadRule(rules, ruleKey); ok {
			c.limit(rule, unit, d.Lang)
		}
		d.Charts = append(d.Charts, c)
	}

	switch d.Section {
	case "server":
		s := stored.Sample
		memSub, swapSub, loadSub := "", "", ""
		if s.MemTotal != nil && s.MemAvail != nil {
			memSub = tr(d.Lang, "%s von %s verfügbar", loadBytes(s.MemAvail), loadBytes(s.MemTotal))
		}
		if s.SwapTotal != nil {
			swapSub = tr(d.Lang, "von %s", loadBytes(s.SwapTotal))
		}
		if s.Load1 != nil && s.Load5 != nil && s.Load15 != nil {
			loadSub = tr(d.Lang, "Last %s · %s · %s bei %d Kernen", loadDecimal(*s.Load1, 2), loadDecimal(*s.Load5, 2), loadDecimal(*s.Load15, 2), s.Cores)
		}
		up := loadTile{Label: "Laufzeit seit Neustart", Icon: "ti-clock", Level: "none", Value: "nicht verfügbar"}
		if s.Uptime != nil {
			up.Value, up.Level = loadDuration(*s.Uptime), ""
		}
		wait := ""
		if s.IOWait != nil {
			wait = tr(d.Lang, "Warten auf Festplatten: %s", loadFormat(*s.IOWait, "%"))
		}
		d.Tiles = []loadTile{
			loadTileFor("Prozessor", "ti-cpu", "cpu", "%", s.CPU, rules, strings.Trim(loadSub+" · "+wait, " ·")),
			loadTileFor("Arbeitsspeicher", "ti-database", "mem", "%", s.MemUsedPct(), rules, memSub),
			loadTileFor("Swap", "ti-arrows-exchange", "", "%", s.SwapUsedPct(), rules, swapSub),
			loadTileFor("Temperatur", "ti-temperature", "temp", "°C", s.Temp, rules, ""),
			up,
		}
		d.MoreDisks = s.MoreDisks
		diskRule, _ := loadRule(rules, "disk")
		for _, v := range s.Disks {
			row := loadDisk{Mount: v.Mount, FS: v.FSType, Stalled: v.Stalled, Level: "none", Pct: "nicht verfügbar",
				Read: loadOpt(v.Read, "B/s"), Write: loadOpt(v.Write, "B/s")}
			if p := v.UsedPct(); p != nil {
				row.Pct, row.Level = loadFormat(*p, "%"), diskRule.Level(*p)
				row.Used, row.Total = loadSize(int64(v.Used)), loadSize(int64(v.Total))
				row.Weeks, row.HasWeeks = h.loadWeeks(ctx, node.Node, "disk.used:"+v.Mount, float64(v.Used+v.Avail))
			}
			d.Disks = append(d.Disks, row)
		}
		for _, v := range s.Nets {
			d.Nets = append(d.Nets, loadNet{v.Name, loadOpt(v.Rx, "B/s"), loadOpt(v.Tx, "B/s")})
		}
		chart("Prozessor", "%", 100, "cpu", "cpu")
		chart("Arbeitsspeicher", "%", 100, "mem.pct", "mem")
		chart("Swap", "%", 100, "swap.pct", "")
		if len(history["temp"]) > 0 {
			chart("Temperatur", "°C", 0, "temp", "temp")
		}
		for _, k := range loadKeys(history, "disk.pct:") {
			chart(tr(d.Lang, "Laufwerk")+" "+strings.TrimPrefix(k, "disk.pct:"), "%", 100, k, "disk")
		}
		for _, k := range loadKeys(history, "net.rx:") {
			name := strings.TrimPrefix(k, "net.rx:")
			d.Charts = append(d.Charts, loadChart(tr(d.Lang, "Netzwerk")+" "+name, "B/s", 0, d.Range, now,
				loadSeries{Name: "Empfang", Points: history[k]}, loadSeries{Name: "Senden", Points: history["net.tx:"+name], Dashed: true}))
		}
	case "dienste":
		d.NoContainers = stored.NoContainers
		d.Passive = node.Node != "" && h.loadSelf() != "" && node.Node != h.loadSelf()
		for _, v := range stored.Services {
			name := v.Name
			if v.Container != "" {
				name += " (Container)"
			}
			d.Services = append(d.Services, loadService{name, loadOpt(v.CPU, "%"), loadBytes(v.Mem)})
		}
		for _, k := range loadKeys(history, "svc.mem:") {
			id := strings.TrimPrefix(k, "svc.mem:")
			name, container := strings.CutPrefix(id, "container:")
			if container {
				name += " (Container)"
			}
			chart(name+": "+tr(d.Lang, "Arbeitsspeicher"), "B", 0, k, "")
			if cpu := "svc.cpu:" + id; len(history[cpu]) > 0 {
				chart(name+": "+tr(d.Lang, "Prozessor"), "%", 0, cpu, "")
			}
		}
	case "datenbank":
		d.DB = h.loadDBInfo(ctx)
		hist, err := h.loadHistory(ctx, loadDBNode, d.Range, now, []string{"db.conn_pct", "db.size", "db.cache_hit", "db.blocked"}, nil)
		h.loadWarn(err, "verlauf der datenbank nicht lesbar")
		history = hist
		chart("Verbindungen (Anteil der Grenze)", "%", 100, "db.conn_pct", "db")
		chart("Größe", "B", 0, "db.size", "")
		chart("Trefferquote des Datenbankspeichers", "%", 100, "db.cache_hit", "")
		chart("Blockierte Abfragen", "", 0, "db.blocked", "")
		if d.CanManage {
			var own sysload.Sample
			if full, ok := h.loadLatest(ctx, h.loadSelf()); ok && now.Sub(full.At) <= loadStale {
				own = full.Sample.Sample
			}
			a := h.loadDBOptimize(ctx, d.Lang, own)
			d.Advice = &a
		}
		if disk, ok := h.loadDBDisk(ctx, stored, node.Node); ok && d.DB.Bytes > 0 {
			d.DBDisk = disk.Mount
			d.DBWeeks, d.DBHasWeeks = h.loadWeeks(ctx, loadDBNode, "db.size", float64(d.DB.Bytes)+float64(disk.Avail))
		}
	case "zwischenspeicher":
		d.Nodes = nil // gemessen und eingestellt wird immer dieser Server
		d.Cache = h.loadCacheViewFor(ctx, d.Lang, d.CanManage, h.canTuneCache(r))
		if self := h.loadSelf(); d.Cache.Enabled && self != "" {
			hist, err := h.loadHistory(ctx, self, d.Range, now, []string{"cache.used_pct", "cache.keys", "cache.hit_pct", "cache.evicted", "cache.latency"}, nil)
			h.loadWarn(err, "verlauf des zwischenspeichers nicht lesbar")
			history = hist
			chart("Belegt (Anteil der Grenze)", "%", 100, "cache.used_pct", "")
			chart("Einträge", "", 0, "cache.keys", "")
			chart("Trefferquote", "%", 100, "cache.hit_pct", "")
			chart("Verdrängungen je Minute", "", 0, "cache.evicted", "")
			chart("Antwortzeit", "ms", 0, "cache.latency", "")
		}
	case "nextcloud":
		d.Nodes = nil
		d.NC = h.loadNCViewFor(ctx, d.Lang, now)
		if d.NC.Connected {
			rg := d.Range
			rg.Bucket = max(rg.Bucket, loadNCEvery) // gemessen wird alle fünf Minuten
			hist, err := h.loadHistory(ctx, loadNCNode(), rg, now, []string{"nc.data", "nc.free", "nc.active", "nc.cron_age"}, nil)
			h.loadWarn(err, "verlauf der nextcloud nicht lesbar")
			one := func(title, unit, key string) {
				d.Charts = append(d.Charts, loadChart(title, unit, 0, rg, now, loadSeries{Name: "Mittel", Points: hist[key]}))
			}
			one("Größe des Datenordners", "B", "nc.data")
			one("Freier Platz", "B", "nc.free")
			one("Aktive Benutzer (letzte Stunde)", "", "nc.active")
			one("Minuten seit dem letzten Lauf der Hintergrundaufgaben", "", "nc.cron_age")
			if self := h.loadSelf(); d.NC.Local && !d.NC.Split && self != "" {
				php, err := h.loadHistory(ctx, self, d.Range, now, []string{"svc.cpu:PHP", "svc.mem:PHP"}, nil)
				h.loadWarn(err, "verlauf von php nicht lesbar")
				history = php
				chart("PHP: Prozessor", "%", 0, "svc.cpu:PHP", "")
				chart("PHP: Arbeitsspeicher", "B", 0, "svc.mem:PHP", "")
			}
		}
	case "warnungen":
		for _, rule := range rules {
			info := loadRuleInfo[rule.Key]
			d.Rules = append(d.Rules, loadRuleRow{rule, info.Label, info.Unit})
		}
		d.Alerts = h.loadActiveAlerts(ctx, nodes)
	}
	w.Header().Set("Cache-Control", "no-store")
	h.render(w, "server_load", d)
}

func loadKeys(m map[string][]loadPoint, prefix string) []string {
	var out []string
	for k := range m {
		if strings.HasPrefix(k, prefix) {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

// loadDBDisk: Laufwerk der Datenbankdateien. Nur wenn die Datenbank auf diesem Rechner läuft und das
// PDH den Datenordner lesen darf – sonst keine Vorschau.
func (h *Handler) loadDBDisk(ctx context.Context, s loadStored, node string) (sysload.Disk, bool) {
	if node != h.loadSelf() && h.loadSelf() != "" {
		return sysload.Disk{}, false // die Datenbank liegt am eigenen (aktiven) Server
	}
	var addr, dir string
	if h.db.QueryRow(ctx, `SELECT COALESCE(host(inet_server_addr()), ''), current_setting('data_directory')`).Scan(&addr, &dir) != nil {
		return sysload.Disk{}, false
	}
	return loadDiskOf(dir, loadLocalAddr(addr), s.Disks)
}

func (h *Handler) loadActiveAlerts(ctx context.Context, nodes []loadNodeRow) []loadAlertRow {
	rows, err := h.db.Query(ctx, `SELECT node, key, COALESCE(red_since, last_seen) FROM server_load_alert WHERE active ORDER BY node, key`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []loadAlertRow
	for rows.Next() {
		var node, key string
		var since time.Time
		if rows.Scan(&node, &key, &since) != nil {
			continue
		}
		a := loadAlertRow{Where: node, Since: since.In(workLocation).Format("02.01. 15:04")}
		for _, n := range nodes {
			if n.Node == node {
				a.Where = loadNodeName(n)
			}
		}
		kind, item, _ := strings.Cut(key, ":")
		a.Label = strings.TrimSpace(loadRuleInfo[kind].Label + " " + item)
		if node == loadDBNode {
			a.Where = "Datenbank"
		}
		out = append(out, a)
	}
	return out
}

// ServerLoadRulesSave: POST /admin/auslastung/warnungen.
func (h *Handler) ServerLoadRulesSave(w http.ResponseWriter, r *http.Request) {
	if !h.canManageLoad(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	rules := h.loadRules(r.Context())
	msg := "saved"
	for i := range rules {
		x := &rules[i]
		x.On = r.PostFormValue(x.Key+"_on") == "1"
		ok := true
		num := func(name string, old float64) float64 {
			s := strings.TrimSpace(r.PostFormValue(x.Key + "_" + name))
			if s == "" {
				return old
			}
			v, err := strconv.ParseFloat(strings.ReplaceAll(s, ",", "."), 64)
			if err != nil {
				ok = false
			}
			return v
		}
		x.Warn, x.Crit = num("warn", x.Warn), num("crit", x.Crit)
		x.Margin = num("margin", x.Margin)
		minutes := num("minutes", float64(x.Minutes))
		x.Minutes = int(minutes)
		if !ok || !(x.Warn > 0 && x.Crit > x.Warn && x.Crit <= loadRuleInfo[x.Key].Max) ||
			!(minutes >= 0 && minutes <= 1440) || !(x.Margin >= 0 && x.Margin < x.Crit) {
			msg = "invalid"
		}
	}
	if msg == "saved" {
		if err := h.loadSaveRules(r.Context(), rules); err != nil {
			h.loadWarn(err, "grenzen nicht gespeichert")
			http.Error(w, "nicht gespeichert", http.StatusInternalServerError)
			return
		}
		componentLog("auslastung").Info().Str("benutzer", getUser(r).ID).Msg("warngrenzen geändert")
	}
	http.Redirect(w, r, loadPath+"/warnungen?msg="+msg, http.StatusSeeOther)
}

// ── Widget ───────────────────────────────────────────────────

type loadLight struct {
	loadTile
	Spark string
}

type loadWidgetData struct {
	Lights []loadLight
	URL    string
}

// loadSpark: kleiner Verlauf der letzten 24 Stunden (viewBox 100×24, 0–100 %).
func loadSpark(p []loadPoint, to time.Time) string {
	var out []string
	for _, v := range p {
		x := min(max(float64(v.At.Sub(to.Add(-24*time.Hour)))/float64(24*time.Hour), 0), 1) * 100
		out = append(out, fmt.Sprintf("%.1f,%.1f", x, 23-min(max(v.Avg, 0), 100)*0.22))
	}
	return strings.Join(out, " ")
}

// loadServerLoadWidget: vier Ampeln des aktiven Servers – dieselben Rechte wie die Seite.
func loadServerLoadWidget(h *Handler, ctx context.Context, uid string, _ WidgetInstance, can func(string) bool) (any, error) {
	u, ok := ctx.Value("user").(*users.User)
	if !ok || u == nil || u.ID != uid {
		return loadWidgetData{}, nil
	}
	// can kennt die Anfrage (Kurzsitzung am Leitstand wie auf der Seite, canFn)
	if (can != nil && !can(permLoadView)) || !h.canViewLoad((&http.Request{}).WithContext(ctx)) {
		return loadWidgetData{}, nil
	}
	now := time.Now()
	rules := h.loadRules(ctx)
	rg := loadRange{Span: 24 * time.Hour, Bucket: 30 * time.Minute}
	var stored loadStored
	var node string
	if nodes := h.loadNodes(ctx); len(nodes) > 0 {
		node = nodes[0].Node
		if full, ok := h.loadLatest(ctx, node); ok && now.Sub(full.At) <= loadStale {
			stored = full.Sample
		}
	}
	// vollstes Laufwerk
	var full *float64
	mount := ""
	for _, d := range stored.Disks {
		if p := d.UsedPct(); p != nil && (full == nil || *p > *full) {
			full, mount = p, d.Mount
		}
	}
	diskKey := "disk.pct:" + mount
	hist, err := h.loadHistory(ctx, node, rg, now, []string{"cpu", "mem.pct", diskKey}, nil)
	if err != nil {
		return nil, err
	}
	db, err := h.loadHistory(ctx, loadDBNode, rg, now, []string{"db.conn_pct"}, nil)
	if err != nil {
		return nil, err
	}
	var conn *float64
	if p := db["db.conn_pct"]; len(p) > 0 && now.Sub(p[len(p)-1].At) <= rg.Bucket+loadStale {
		if s, err := h.loadDBState(ctx); err == nil {
			v := s.connPct()
			conn = &v
		}
	}
	light := func(t loadTile, p []loadPoint) loadLight { return loadLight{t, loadSpark(p, now)} }
	lights := []loadLight{
		light(loadTileFor("Prozessor", "ti-cpu", "cpu", "%", stored.CPU, rules, ""), hist["cpu"]),
		light(loadTileFor("Speicher", "ti-database", "mem", "%", stored.MemUsedPct(), rules, ""), hist["mem.pct"]),
		light(loadTileFor("Vollstes Laufwerk", "ti-device-floppy", "disk", "%", full, rules, mount), hist[diskKey]),
		light(loadTileFor("Datenbank", "ti-server", "db", "%", conn, rules, "Verbindungen"), db["db.conn_pct"]),
	}
	extra, err := h.loadWidgetExtra(ctx, node, rg, now, rules)
	if err != nil {
		return nil, err
	}
	return loadWidgetData{URL: loadPath, Lights: append(lights, extra...)}, nil
}
