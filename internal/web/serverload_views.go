package web

// Serverauslastung: Anzeige der Bereiche „Zwischenspeicher“ und „Nextcloud“ und die zusätzlichen Ampeln des Widgets.

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/sysload"
)

type loadCacheView struct {
	Enabled, Healthy, Local, External bool
	Host, Addr                        string
	Tiles                             []loadTile
	Manage                            bool       // Kachel „Optimierung“ zeigen
	Tune                              loadTuning // Stand laut Update-Agent
	TuneNote                          string     // warum sich nichts einstellen lässt
	CanTune                           bool
	SuggestMB                         int
	WhyMB, SuggestPolicy, WhyPolicy   string
	PolicyLabel, SuggestLabel         string
	Policies                          []struct{ Key, Label string }
	History                           []loadTuneRow
}

type loadTuneRow struct{ At, By, From, To string }

func loadPolicyLabel(p string) string {
	for _, x := range loadCachePolicies {
		if x.Key == p {
			return x.Label
		}
	}
	return p
}

func (h *Handler) loadCacheViewFor(ctx context.Context, lang string, manage, canTune bool) loadCacheView {
	s := h.cacheLoad(ctx)
	v := loadCacheView{Local: s.Mode == cacheModeLocal, External: s.Mode == cacheModeExternal, Addr: s.Addr,
		Manage: manage, CanTune: canTune, Policies: loadCachePolicies}
	v.Host, _ = os.Hostname()
	cctx, cancel := context.WithTimeout(ctx, loadCacheWait)
	st := loadCacheStatusNow(cctx)
	cancel()
	v.Enabled, v.Healthy = st.Enabled, st.Healthy
	if st.Enabled && st.Healthy {
		tile := func(label, icon, value, sub string) {
			v.Tiles = append(v.Tiles, loadTile{Label: label, Icon: icon, Value: value, Sub: sub})
		}
		used := loadSize(st.UsedBytes)
		sub := ""
		if st.MaxBytes > 0 {
			used += " / " + loadSize(st.MaxBytes)
			sub = loadFormat(float64(st.UsedBytes)/float64(st.MaxBytes)*100, "%")
		}
		tile("Belegt", "ti-database", used, sub)
		tile("Einträge", "ti-list", strconv.FormatInt(st.Keys, 10), "")
		hits, hitSub := "–", ""
		if n := st.ServerHits + st.ServerMisses; n > 0 {
			hits = loadFormat(float64(st.ServerHits)/float64(n)*100, "%")
			hitSub = tr(lang, "%d von %d seit dem Start des Dienstes", st.ServerHits, n)
		}
		tile("Treffer", "ti-target", hits, hitSub)
		tile("Verdrängungen", "ti-eraser", strconv.FormatInt(st.Evicted, 10), tr(lang, "seit dem Start des Dienstes"))
		tile("Antwortzeit", "ti-clock", loadDecimal(float64(st.Latency.Microseconds())/1000, 1)+" ms", "")
	}
	if !manage {
		return v
	}
	switch {
	case v.External:
		v.TuneNote = tr(lang, "Einen externen Valkey stellt sein Betreiber ein.")
	case !v.Local:
		v.TuneNote = tr(lang, "Der Zwischenspeicher ist aus – es gibt nichts einzustellen.")
	case inDocker():
		v.TuneNote = tr(lang, "Im Docker-Betrieb lässt sich Valkey nicht einstellen.")
	case !h.driveAgentConfigured():
		v.TuneNote = tr(lang, "Der Update-Agent ist nicht eingerichtet.")
	default:
		actx, cancel := context.WithTimeout(ctx, cacheAgentTimeout)
		err := h.agentJSON(actx, http.MethodGet, "/v1/valkey/tuning", nil, &v.Tune)
		cancel()
		switch {
		case err != nil && agentKindIs(err, agentErrOld):
			v.TuneNote = tr(lang, "Bitte den Update-Agenten aktualisieren – er kann den Zwischenspeicher noch nicht einstellen.")
		case err != nil:
			v.TuneNote = tr(lang, "Der Update-Agent antwortet nicht.")
		case !v.Tune.Installed:
			v.TuneNote = tr(lang, "Auf diesem Server ist kein vom PDH eingerichteter Valkey vorhanden.")
		}
	}
	if v.TuneNote != "" {
		v.Tune = loadTuning{}
		return v
	}
	v.SuggestMB, v.WhyMB, v.SuggestPolicy, v.WhyPolicy = loadSuggestCache(lang, v.Tune, st)
	v.PolicyLabel, v.SuggestLabel = loadPolicyLabel(v.Tune.Policy), loadPolicyLabel(v.SuggestPolicy)
	val := func(x loadTuneValues) string { return strconv.Itoa(x.MaxMB) + " MB, " + x.Policy }
	for i, c := range v.Tune.History {
		if i == 10 {
			break
		}
		v.History = append(v.History, loadTuneRow{c.At.In(workLocation).Format("02.01.2006 15:04"), c.By, val(c.From), val(c.To)})
	}
	return v
}

// ── Nextcloud ────────────────────────────────────────────────

type loadNCItem struct{ Label, Value, Note, Level, Source string } // Source nur bei getrennter Anzeige

type loadNCView struct {
	Connected, Local bool
	Split            bool // Nextcloud auf diesem Server ist nicht nachweislich die angebundene
	Stamp            string
	Items            []loadNCItem
}

func (h *Handler) loadNCViewFor(ctx context.Context, lang string, now time.Time) loadNCView {
	s := h.loadNC(ctx, loadNCFresh)
	var php *sysload.Service
	if self := h.loadSelf(); self != "" && s.Agent.Local {
		if full, ok := h.loadLatest(ctx, self); ok && now.Sub(full.At) <= loadStale {
			for i := range full.Sample.Services {
				if full.Sample.Services[i].Name == "PHP" && full.Sample.Services[i].Container == "" {
					php = &full.Sample.Services[i]
				}
			}
		}
	}
	return loadNCViewOf(lang, s, php, now)
}

// loadNCViewOf: jeder Wert mit Zahl oder mit dem Grund, warum es keine gibt.
func loadNCViewOf(lang string, s loadNCSnapshot, php *sysload.Service, now time.Time) loadNCView {
	v := loadNCView{Connected: s.Connected, Local: s.Agent.Local}
	if !s.Connected {
		return v
	}
	v.Split = s.Agent.Local && !loadNCSame(s)
	source := "" // Herkunft der folgenden Werte, nur bei getrennter Anzeige
	here := func() {
		if v.Split {
			source = "Nextcloud auf diesem Server"
		}
	}
	there := func() {
		if v.Split {
			source = "Angebundene Nextcloud"
		}
	}
	v.Stamp = s.At.In(workLocation).Format("02.01.2006 15:04")
	const na = "nicht verfügbar"
	add := func(label, value, note, level string) {
		if value == "" {
			value, level = na, ""
		} else {
			note = ""
		}
		v.Items = append(v.Items, loadNCItem{label, value, note, level, source})
	}
	// warum es die Werte des Agenten nicht gibt
	why := s.AgentErr
	if why == "" && !s.Agent.Local {
		why = "Nextcloud läuft nicht auf diesem Server; dann gibt es nur die Werte der Schnittstelle"
	}
	if why == "" && s.Agent.Partial {
		why = "Die Nextcloud hat nicht rechtzeitig geantwortet"
	}
	why = tr(lang, why)
	infoWhy := tr(lang, s.InfoErr)

	cpu, mem, phpWhy := "", "", why
	if s.Agent.Local {
		phpWhy = tr(lang, "PHP (php-fpm) wird auf diesem Rechner nicht gemessen")
		if php != nil && php.CPU != nil {
			cpu = loadFormat(*php.CPU, "%")
		}
		if php != nil && php.Mem != nil {
			mem = loadSize(int64(*php.Mem))
		}
	}
	here()
	add("PHP: Prozessor", cpu, phpWhy, "")
	add("PHP: Arbeitsspeicher", mem, phpWhy, "")

	data, dataWhy := "", why
	if s.Agent.Local {
		dataWhy = tr(lang, s.Agent.DataNote)
		if s.Agent.DataBytes > 0 {
			data = tr(lang, "%s (gezählt %s)", loadSize(s.Agent.DataBytes), s.Agent.DataAt.In(workLocation).Format("02.01. 15:04"))
		}
	}
	add("Größe des Datenordners", data, dataWhy, "")

	agentFree := ""
	if s.Agent.FreeBytes != nil {
		agentFree = loadSize(*s.Agent.FreeBytes)
	}
	infoFree := ""
	if s.Info.FreeSpace != nil {
		infoFree = loadSize(*s.Info.FreeSpace)
	}
	if v.Split {
		add("Freier Platz", agentFree, why, "")
		add("Version", s.Agent.Version, why, "")
		there()
		add("Freier Platz", infoFree, infoWhy, "")
		add("Version", s.Info.Version, infoWhy, "")
		here()
	} else {
		free := agentFree
		if free == "" {
			free = infoFree
		}
		add("Freier Platz", free, infoWhy, "")
		version := s.Info.Version
		if version == "" {
			version = s.Agent.Version
		}
		add("Version", version, infoWhy, "")
	}

	cron, cronWhy, level := "", why, ""
	if s.Agent.Local {
		// lief die Abfrage in die Zeitgrenze, ist „kein Lauf“ nicht gesagt
		if !s.Agent.Partial || s.Agent.LastCron > 0 {
			cronWhy = tr(lang, "Noch kein Lauf vermerkt")
		}
		if age, ok := loadNCCronAge(s.Agent, now); ok {
			cron = tr(lang, "vor %s", loadDuration(age*60))
			if s.Agent.CronMode == "cron" {
				level = loadNCCronLevel(age)
			}
		}
	}
	add("Letzter Lauf der Hintergrundaufgaben", cron, cronWhy, level)

	there()
	count := func(label string, n *int64) {
		val := ""
		if n != nil {
			val = strconv.FormatInt(*n, 10)
		}
		add(label, val, infoWhy, "")
	}
	count("Aktive Benutzer (5 Minuten)", s.Info.Active5m)
	count("Aktive Benutzer (letzte Stunde)", s.Info.Active1h)
	count("Aktive Benutzer (24 Stunden)", s.Info.Active24h)
	return v
}

// ── Widget ───────────────────────────────────────────────────

// loadWidgetExtra: Ampeln für Zwischenspeicher (wenn eingeschaltet) und Nextcloud (wenn angebunden). Das Widget fragt
// die Nextcloud nie selbst – es zeigt nur den gemerkten Abruf, solange er frisch ist.
func (h *Handler) loadWidgetExtra(ctx context.Context, node string, rg loadRange, now time.Time, rules []sysload.Rule) ([]loadLight, error) {
	var out []loadLight
	if loadCacheEnabled() {
		hist, err := h.loadHistory(ctx, node, rg, now, []string{"cache.used_pct"}, nil)
		if err != nil {
			return nil, err
		}
		p := hist["cache.used_pct"]
		// der Wert „jetzt“ ist der letzte Messpunkt, nicht das Mittel des letzten Zeitabschnitts
		var used *float64
		var last float64
		switch err := h.db.QueryRow(ctx, `SELECT value FROM server_load_minute WHERE node = $1 AND metric = 'cache.used_pct' AND at >= $2 ORDER BY at DESC LIMIT 1`,
			node, now.Add(-loadStale)).Scan(&last); {
		case err == nil:
			used = &last
		case !errors.Is(err, pgx.ErrNoRows):
			return nil, err
		}
		out = append(out, loadLight{loadTileFor("Zwischenspeicher", "ti-bolt", "", "%", used, rules, ""), loadSpark(p, now)})
	}
	if loadNCConnected() {
		t := loadTile{Label: "Nextcloud", Icon: "ti-cloud", Level: "none", Value: "nicht verfügbar"}
		if s := h.loadNCLast(); s.Connected && now.Sub(s.At) <= loadNCStale {
			if age, ok := loadNCCronAge(s.Agent, now); ok && loadNCSame(s) {
				t.Value, t.Level, t.Sub = loadDuration(age*60), "", "seit dem letzten Lauf der Hintergrundaufgaben"
				if s.Agent.CronMode == "cron" {
					t.Level = loadNCCronLevel(age)
				}
			} else if s.Info.Active1h != nil {
				t.Value, t.Level, t.Sub = strconv.FormatInt(*s.Info.Active1h, 10), "", "Aktive Benutzer (letzte Stunde)"
			}
		}
		out = append(out, loadLight{loadTile: t})
	}
	return out, nil
}

func agentKindIs(err error, kind agentErrKind) bool {
	var ae *agentError
	return errors.As(err, &ae) && ae.Kind == kind
}
