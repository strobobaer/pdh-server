package web

// Widget „Geräte mit Fehlermeldungen heute“: je IT-Asset die Zahl der Fehlermeldungen seit Mitternacht.
// Sicht wie am Asset (mayDeviceLog). Die Ablage wird höchstens einmal je Minute durchsucht; das Ergebnis
// ist für alle gleich, gefiltert wird je Person.

import (
	"cmp"
	"context"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"pdh/internal/core/syslog"
)

type deviceErrorGroup struct {
	ids  []string
	n    int
	last time.Time
}

type deviceErrorsCache struct {
	mu     sync.Mutex
	at     time.Time
	groups []deviceErrorGroup
	// partial: nicht alle Meldungen von heute durchsucht, die Zahlen sind Mindestwerte
	partial bool
}

var (
	deviceErrorsMaxAge  = time.Minute
	deviceErrorsMaxScan int64 // 0 = Vorgabe der Ablage; Tests setzen weniger
	deviceErrorsTimeout = 10 * time.Second
)

func (h *Handler) deviceErrors(ctx context.Context, store *syslog.Store) ([]deviceErrorGroup, bool) {
	c := &h.devErrCache
	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Since(c.at) < deviceErrorsMaxAge {
		return c.groups, c.partial
	}
	now := time.Now().In(workLocation)
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	byKey := map[string]*deviceErrorGroup{}
	// gezählt wird im Vorbeigehen, nichts aufgehoben
	// die Zählung gilt für alle, deshalb unabhängig von dieser Anfrage – aber mit eigener Frist
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), deviceErrorsTimeout)
	defer cancel()
	_, partial := store.Query(ctx, syslog.Filter{From: midnight, MinLevel: "error", Limit: 1, MaxScan: deviceErrorsMaxScan,
		Match: func(r syslog.Record) bool {
			k := strings.Join(r.Assets, ",")
			g := byKey[k]
			if g == nil {
				g = &deviceErrorGroup{ids: r.Assets}
				byKey[k] = g
			}
			g.n++
			if r.Time.After(g.last) {
				g.last = r.Time
			}
			return false
		}})
	c.groups = c.groups[:0:0]
	for _, g := range byKey {
		c.groups = append(c.groups, *g)
	}
	c.at, c.partial = time.Now(), partial || ctx.Err() != nil
	return c.groups, c.partial
}

func loadListDeviceErrors(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	r, err := h.areaRequest(ctx, uid, permITMessages)
	store := h.syslogStore()
	if r == nil || err != nil || store == nil {
		return []listItem(nil), err
	}
	groups, partial := h.deviceErrors(ctx, store)
	may := deviceAllow(func(id string) bool { return h.mayDeviceLog(r, id) })
	sum := map[string]*deviceErrorGroup{}
	for _, g := range groups {
		if !may(g.ids) {
			continue
		}
		for _, id := range g.ids {
			s := sum[id]
			if s == nil {
				s = &deviceErrorGroup{ids: []string{id}}
				sum[id] = s
			}
			s.n += g.n
			if g.last.After(s.last) {
				s.last = g.last
			}
		}
	}
	names := h.syslogNames(ctx)
	var list []*deviceErrorGroup
	for id, g := range sum {
		if names[id] != "" { // gelöschte Geräte nicht mehr
			list = append(list, g)
		}
	}
	slices.SortFunc(list, func(a, b *deviceErrorGroup) int {
		return cmp.Or(b.n-a.n, b.last.Compare(a.last), strings.Compare(a.ids[0], b.ids[0]))
	})
	lang := ctxLang(ctx)
	var out []listItem
	if !h.syslogConfig(ctx).Enabled {
		out = append(out, listItem{Icon: "ti-plug-off", Title: tr(lang, "Der Syslog-Empfang ist ausgeschaltet"), URL: "/it"})
	}
	if partial && len(list) == 0 {
		out = append(out, listItem{Icon: "ti-alert-circle", Title: tr(lang, "Nicht alle Meldungen von heute durchsucht"), URL: "/it"})
	}
	for _, g := range list[:min(len(list), widgetRows)] {
		id := g.ids[0]
		badge := strconv.Itoa(g.n)
		if partial {
			badge = tr(lang, "mindestens %d", g.n)
		}
		out = append(out, listItem{Icon: "ti-alert-circle", Title: names[id], Sub: tr(lang, "zuletzt") + " " + g.last.In(workLocation).Format("15:04"),
			Badge: badge, BadgeClass: "b-red", URL: deviceTabURL(id, url.Values{"level": {"error"}})})
	}
	return out, nil
}
