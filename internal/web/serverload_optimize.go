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
	"net/http"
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
}

type loadDBSettings struct{ Shared, Cache, Work int64 } // Bytes

// loadDBSuggest: Arbeitsspeicher abzüglich der anderen Dienste und einer Reserve fürs Betriebssystem. Werte in MB.
func loadDBSuggest(totalMB, otherMB int64, maxConn int) (shared, cacheMB, work, rest int64) {
	reserve := min(max(totalMB/10, 512), 2048)
	rest = max(totalMB-otherMB-reserve, totalMB/4)
	step := func(v int64) int64 { return v / 64 * 64 }
	shared = step(min(max(rest/4, 128), 8192))
	cacheMB = step(max(rest*3/4, shared))
	work = min(max((rest-shared)/int64(max(maxConn, 1)*4), 4), 64)
	return
}

func loadMB(b int64) string { return strconv.FormatInt(b>>20, 10) + " MB" }

// loadDBAdviceFor: Vorschläge zu den drei Werten; nur abweichende (mehr als ein Viertel) kommen in den Befehl.
func loadDBAdviceFor(lang string, total, others uint64, maxConn int, cur loadDBSettings) loadDBAdvice {
	var a loadDBAdvice
	if total == 0 {
		a.Note = tr(lang, "Der Arbeitsspeicher dieses Rechners ist nicht bekannt – ohne ihn gibt es keinen Vorschlag.")
		return a
	}
	shared, cacheMB, work, _ := loadDBSuggest(int64(total>>20), int64(others>>20), maxConn)
	a.Basis = tr(lang, "Gerechnet mit %s Arbeitsspeicher, %s für andere Dienste, einer Reserve fürs Betriebssystem und höchstens %d Verbindungen.",
		humanSize(int64(total)), humanSize(int64(others)), maxConn)
	var cmds, undo []string
	add := func(name string, now, mb int64, why string, restart bool) {
		want := mb << 20
		h := loadDBHint{Name: name, Now: loadMB(now), Suggest: loadMB(want), Why: why, Fits: now*4 >= want*3 && now*4 <= want*5}
		a.Rows = append(a.Rows, h)
		if h.Fits {
			return
		}
		cmds = append(cmds, fmt.Sprintf(`sudo -u postgres psql -c "ALTER SYSTEM SET %s = '%dMB'"`, name, mb))
		undo = append(undo, fmt.Sprintf(`sudo -u postgres psql -c "ALTER SYSTEM RESET %s"`, name))
		a.Restart = a.Restart || restart
	}
	add("shared_buffers", cur.Shared, shared, tr(lang, "Eigener Speicher der Datenbank: etwa ein Viertel dessen, was ihr bleibt. Wirkt erst nach einem Neustart der Datenbank."), true)
	add("effective_cache_size", cur.Cache, cacheMB, tr(lang, "Schätzung für den Planer, wie viel zum Zwischenspeichern da ist. Belegt selbst nichts."), false)
	add("work_mem", cur.Work, work, tr(lang, "Je Sortierung und Verbindung; bei vielen Verbindungen klein halten."), false)
	if len(cmds) > 0 {
		apply := `sudo -u postgres psql -c "SELECT pg_reload_conf()"`
		if a.Restart {
			apply = "sudo systemctl restart postgresql"
		}
		a.Command = strings.Join(append(cmds, apply), "\n")
		a.Undo = strings.Join(append(undo, apply), "\n")
	}
	return a
}

// loadDBOptimize: Werte lesen und vorschlagen; nur lesend.
func (h *Handler) loadDBOptimize(ctx context.Context, lang string, s sysload.Sample) loadDBAdvice {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var cur loadDBSettings
	var maxConn int
	var addr string
	if err := h.db.QueryRow(ctx, `SELECT pg_size_bytes(current_setting('shared_buffers')), pg_size_bytes(current_setting('effective_cache_size')),
		pg_size_bytes(current_setting('work_mem')), current_setting('max_connections')::int, COALESCE(host(inet_server_addr()), '')`).
		Scan(&cur.Shared, &cur.Cache, &cur.Work, &maxConn, &addr); err != nil {
		h.loadWarn(err, "einstellungen der datenbank nicht lesbar")
		return loadDBAdvice{Note: tr(lang, "Die Einstellungen der Datenbank sind gerade nicht lesbar.")}
	}
	if !loadLocalAddr(addr) {
		return loadDBAdvice{Note: tr(lang, "Die Datenbank läuft auf einem anderen Rechner – seinen Arbeitsspeicher kennt das PDH nicht.")}
	}
	var total, others uint64
	if s.MemTotal != nil {
		total = *s.MemTotal
	}
	for _, v := range s.Services {
		if v.Mem != nil && v.Name != "PostgreSQL" {
			others += *v.Mem
		}
	}
	return loadDBAdviceFor(lang, total, others, maxConn, cur)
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
