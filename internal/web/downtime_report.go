package web

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"pdh/internal/modules/stillstand"
)

// Stillstände – Auswertung je Grund (Anzahl und Dauer): Seite /downtime (Recht downtime.view, je Anlage mit der
// Abteilung der Anlage) und Statistikfolie des Infobildschirms (stats_downtime, terminal_stats.go). Beide
// rechnen mit downtimeReasonStats; laufende Stillstände zählen bis jetzt.

// downtimeSince: Beginn des Auswertungszeitraums. 7 Tage = heute und die 6 Tage davor; 30 = die letzten 5
// Kalenderwochen (Montag der laufenden Woche minus 4 Wochen), wie die Statistikfolien (statBuckets).
func downtimeSince(days int, now time.Time) time.Time {
	d := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	switch days {
	case 30:
		wd := (int(d.Weekday()) + 6) % 7 // Montag = 0
		return d.AddDate(0, 0, -wd-28)
	case 90:
		return d.AddDate(0, 0, -89)
	}
	return d.AddDate(0, 0, -6)
}

func downtimeDuration(min float64) string {
	m := int(min + 0.5)
	if m < 60 {
		return fmt.Sprintf("%d Min.", m)
	}
	return fmt.Sprintf("%d Std. %d Min.", m/60, m%60)
}

// singleDuration: Dauer eines einzelnen Stillstands oder Vorgangs; angebrochene erste Minute statt „0 Min.“. Echte 0
// (z. B. keine Produktionszeit) und Summen bleiben 0.
func singleDuration(min float64) string {
	if min > 0 && min < 0.5 {
		return "unter 1 Min."
	}
	return downtimeDuration(min)
}

// downtimeStats: Kennzahlen und Säulendiagramm (Minuten je Grund) einer Statistikfolie.
func (h *Handler) downtimeStats(ctx context.Context, days int, ids []string) (*terminalStats, error) {
	st := &terminalStats{Numbers: []terminalStatNum{}, Labels: []string{}, Series: []terminalStatSeries{}, Unit: "min"}
	ds := h.downtimeStore()
	if ds == nil {
		return st, nil
	}
	if len(ids) == 0 {
		ids = []string{}
	}
	now := time.Now()
	since := downtimeSince(days, now)
	ivs, err := ds.IntervalsSince(ctx, ids, since)
	if err != nil {
		return nil, err
	}
	work, _, err := h.downtimeWork(ctx, ids, since, now)
	if err != nil {
		return nil, err
	}
	// wie die Auswertung: gezählt wird die Produktionszeit, daneben die Dauer nach Uhrzeit
	agg, clock := aggregateDowntime(ivs, work, true), aggregateDowntime(ivs, work, false)
	running, err := ds.RunningCount(ctx, ids)
	if err != nil {
		return nil, err
	}
	period := "7 Tage"
	if days == 30 {
		period = "letzte 5 Wochen"
	}
	var cnt int
	var total float64
	var minutes, counts []float64
	for i, x := range agg.Reasons {
		cnt += x.Count
		total += x.Minutes
		if i < 8 { // das Diagramm zeigt die acht längsten Gründe
			st.Labels = append(st.Labels, fmt.Sprintf("%s (%d×)", x.Name, x.Count))
			minutes = append(minutes, float64(int(x.Minutes+0.5)))
			counts = append(counts, float64(x.Count))
		}
	}
	st.Numbers = append(st.Numbers,
		terminalStatNum{"Laufende Stillstände", fmt.Sprint(running)},
		terminalStatNum{"Stillstände (" + period + ")", fmt.Sprint(cnt)},
		terminalStatNum{"Produktionszeit", downtimeDuration(total)},
		terminalStatNum{"Dauer nach Uhrzeit", downtimeDuration(clock.Minutes)})
	if planned, _ := splitPlanned(ivs); len(planned) > 0 {
		p := aggregateDowntime(planned, work, true)
		st.Numbers = append(st.Numbers, terminalStatNum{"davon geplant", fmt.Sprintf("%d · %s", p.Count, downtimeDuration(p.Minutes))})
	}
	// Das Diagramm zeigt nur die erste Reihe (Einheit min): Minuten je Grund; die Anzahl steht an der Beschriftung.
	st.Series = []terminalStatSeries{{Name: "Minuten je Grund", Values: minutes}, {Name: "Anzahl", Values: counts}}
	return st, nil
}

// downtimeWork: Produktionszeit je Anlage im Zeitraum; noPlan zählt die Anlagen ohne eigene oder geerbte Zeiten.
func (h *Handler) downtimeWork(ctx context.Context, ids []string, since, now time.Time) (work map[string]plantWork, noPlan int, err error) {
	plans, err := h.loadWorkPlans(ctx, ids)
	if err != nil {
		return nil, 0, err
	}
	h.applyCalendar(ctx, plans, since, now)
	work = map[string]plantWork{}
	for _, id := range ids {
		p := plans[id]
		work[id] = plantWork{Has: true, Iv: p.intervals(since, now, workLocation)}
		if !p.Defined {
			noPlan++
		}
	}
	return work, noPlan, nil
}

// ── Seite /downtime ──────────────────────────────────────────────────────

type downtimeRow struct {
	Clock    string // Dauer nach Uhrzeit (nur in der Produktionszeit-Ansicht)
	Name     string
	Count    int
	Duration string
	Avg      string
	Pct      int    // Anteil an der Gesamtdauer (für den Balken)
	Share    string // Anteil an der geplanten Arbeitszeit („–“ ohne Arbeitszeiten)
}

// downtimePlantRow: Stillstand je Anlage und Grund.
type downtimePlantRow struct {
	Plant, Reason string
	Count         int
	Duration      string
	Share         string // Anteil an der geplanten Arbeitszeit der Anlage
	Raw           bool   // Anlage ohne Arbeitszeiten: ganze Zeit gezählt
}

type downtimeChoice struct {
	Value, Label string
	Selected     bool
}

// DowntimePageData: Daten von downtime.gohtml.
type DowntimePageData struct {
	BaseData
	Clock    string // Dauer nach Uhrzeit
	Days     int
	DayOpts  []downtimeChoice
	Infra    string
	Plants   []downtimeChoice
	Rows     []downtimeRow
	Total    int
	Duration string
	Running  int
	Period   string

	PlannedCount, UnplannedCount int    // Stillstände geplant / ungeplant
	PlannedDur, UnplannedDur     string // Dauer je Art (gleiche Zeitbasis)

	WorkTime     bool               // nur Stillstand innerhalb der Arbeitszeit zählen (sonst Rohsummen)
	BasisOpts    []downtimeChoice   // Auswahl „Zeitbasis“
	Planned      string             // geplante Arbeitszeit der gewählten Anlagen im Zeitraum
	Share        string             // Anteil des Stillstands an der geplanten Arbeitszeit
	OutsideCount int                // Stillstände ganz außerhalb der Arbeitszeit (nicht gezählt)
	Outside      string             // Dauer außerhalb der Arbeitszeit (nicht gezählt)
	NoPlan       int                // Anlagen ohne Arbeitszeiten (rechnen mit der Vorgabe)
	PlantRows    []downtimePlantRow // je Anlage und Grund

	// Neuer Rahmen (downtime_tree.go): Liste der Stillstände bzw. Auswertung (?tab=report)
	Entries                                  []downtimeEntry
	Groups                                   []listGroup[downtimeEntry]
	LoadError, NodeText, Status, Q, ResetURL string
	FlatURL, GroupURL                        string // Umschalter Liste | Infrastruktur
	Limited                                  bool

	// Klassischer Rahmen: Stillstände an Anlagen ohne Recht, an denen die Person beteiligt ist
	Own []downtimeEntry
}

// DowntimePage: GET /downtime[?days=7|30|90][&infra=<Anlage>] – klassisch die Auswertung je Grund; im
// neuen Rahmen die Liste der Stillstände, die Auswertung unter ?tab=report.
func (h *Handler) DowntimePage(w http.ResponseWriter, r *http.Request) {
	if !h.seesArea(r, "downtime") {
		setupDenied(w, r)
		return
	}
	d := DowntimePageData{BaseData: h.setupBaseNamed(r, "downtime", "Stillstände", "Stillstände")}
	d.Days, _ = strconv.Atoi(r.URL.Query().Get("days"))
	if d.Days != 30 && d.Days != 90 {
		d.Days = 7
	}
	for _, o := range []struct {
		v int
		l string
	}{{7, "7 Tage"}, {30, "Letzte 5 Wochen"}, {90, "90 Tage"}} {
		d.DayOpts = append(d.DayOpts, downtimeChoice{strconv.Itoa(o.v), o.l, o.v == d.Days})
	}
	d.WorkTime = r.URL.Query().Get("work") != "0"
	d.BasisOpts = []downtimeChoice{{"1", "Nur Arbeitszeit", d.WorkTime}, {"0", "Gesamte Zeit (Rohsummen)", !d.WorkTime}}
	d.Period = d.DayOpts[0].Label
	for _, o := range d.DayOpts {
		if o.Selected {
			d.Period = o.Label
		}
	}
	// neuer Rahmen: Liste mit Baum (downtime_tree.go); ?embed=1 bleibt die Auswertung wie bisher
	framed := d.NewFrame && r.URL.Query().Get("embed") != "1"
	report := !framed || r.URL.Query().Get("tab") == "report"
	if h.db == nil && framed {
		page := "list"
		if report {
			page = "report"
		}
		attachDowntimeFrame(&d.BaseData, h.downtimeFrameFor(r, d.Lang, page, nil))
	}
	if h.db != nil {
		ctx := r.Context()
		gi, err := h.loadGlobalInfra(ctx)
		if err != nil {
			componentLog("stillstand").Error().Err(err).Msg("anlagen laden")
			http.Error(w, "Die Daten konnten nicht geladen werden.", http.StatusInternalServerError)
			return
		}
		u := getUser(r)
		gi.withoutBlocked(h.requestScope(r)) // Anlagen im Bau, die die Person nicht sehen darf, fehlen
		sel := strings.ToLower(r.URL.Query().Get("infra"))
		var roots []string
		if n, ok := gi.nodes[sel]; ok && n.Visible && sel != "" {
			roots, d.Infra = []string{sel}, sel
		}
		set := gi.infraSet(terminalSlide{InfraIDs: roots})
		// Die Liste zeigt auch die Anlagen, an denen die Person nur einzelne Stillstände sieht; die
		// Auswertung bleibt bei den Anlagen mit Recht.
		var own map[string]bool
		if !report {
			own = h.downtimeEntryPlants(ctx, h.requestScope(r))
		} else if !d.NewFrame && h.rbac != nil {
			// der klassische Rahmen hat nur die Auswertung: eigene Stillstände stehen darunter
			var mine []string
			for id := range h.downtimeEntryPlants(ctx, h.requestScope(r)) {
				if set[id] && !h.downtimeSees(u.ID, string(u.Role), gi.depts[id]) {
					mine = append(mine, id)
				}
			}
			entries, err := h.downtimeEntries(ctx, mine, h.requestScope(r), downtimeSince(d.Days, time.Now()), downtimeLimit)
			if err != nil {
				componentLog("stillstand").Error().Err(err).Msg("eigene stillstände laden")
				d.LoadError = "Die Stillstände konnten nicht geladen werden."
			}
			for i := range entries {
				entries[i].InfraPath = gi.path(entries[i].InfraID)
			}
			h.downtimeLinkFaults(r, entries)
			d.Own = entries
		}
		sees := func(id string) bool {
			return h.rbac != nil && (own[id] || h.downtimeSees(u.ID, string(u.Role), gi.depts[id]))
		}
		var ids []string
		for id := range set {
			if sees(id) {
				ids = append(ids, id)
			}
		}
		sort.Strings(ids)
		d.Plants = append(d.Plants, downtimeChoice{"", "Alle Anlagen", sel == ""})
		var pl []downtimeChoice
		for id, n := range gi.nodes {
			if n.Visible && sees(id) {
				pl = append(pl, downtimeChoice{id, gi.path(id), id == sel})
			}
		}
		sort.Slice(pl, func(i, j int) bool { return pl[i].Label < pl[j].Label })
		d.Plants = append(d.Plants, pl...)
		label := gi.path
		if framed {
			var all []string // alle sichtbaren Anlagen: der Baum zeigt sie auch bei gewähltem Knoten
			for _, p := range pl {
				all = append(all, p.Value)
			}
			sort.Strings(all)
			paths, ok := h.downtimeFramed(w, r, &d, all, ids, report)
			if !ok {
				return
			}
			label = func(id string) string { return paths[id] }
		}
		if report { // Anlagen im Bau zählen nicht in die Auswertung über das Werk
			if ids, err = h.kennzahlPlants(ctx, ids, d.Infra); err != nil {
				componentLog("stillstand").Error().Err(err).Msg("anlagen im bau prüfen")
				http.Error(w, "Die Daten konnten nicht geladen werden.", http.StatusInternalServerError)
				return
			}
		}
		if ds := h.downtimeStore(); report && ds != nil && len(ids) > 0 {
			now := time.Now()
			since := downtimeSince(d.Days, now)
			ivs, err := ds.IntervalsSince(ctx, ids, since)
			if err != nil {
				componentLog("stillstand").Error().Err(err).Msg("auswertung")
				http.Error(w, "Die Daten konnten nicht geladen werden.", http.StatusInternalServerError)
				return
			}
			d.Running, _ = ds.RunningCount(ctx, ids)
			// Arbeitszeit je Anlage (wie plantWorkIntervals, mit dem Wissen, ob es überhaupt Zeiten gibt)
			var work map[string]plantWork
			work, d.NoPlan, err = h.downtimeWork(ctx, ids, since, now)
			if err != nil {
				componentLog("stillstand").Error().Err(err).Msg("arbeitszeiten laden")
				http.Error(w, "Die Daten konnten nicht geladen werden.", http.StatusInternalServerError)
				return
			}
			a := aggregateDowntime(ivs, work, d.WorkTime)
			d.Total = a.Count
			planned, unplanned := splitPlanned(ivs)
			ap, au := aggregateDowntime(planned, work, d.WorkTime), aggregateDowntime(unplanned, work, d.WorkTime)
			d.PlannedCount, d.PlannedDur = ap.Count, downtimeDuration(ap.Minutes)
			d.UnplannedCount, d.UnplannedDur = au.Count, downtimeDuration(au.Minutes)
			if d.WorkTime && (a.OutsideCount > 0 || a.OutsideMinutes > 0) {
				d.OutsideCount, d.Outside = a.OutsideCount, downtimeDuration(a.OutsideMinutes)
			}
			d.Duration = downtimeDuration(a.Minutes)
			d.Planned = downtimeDuration(a.Planned)
			if d.WorkTime && a.Planned > 0 {
				d.Share = downtimeShare(a.WorkMinutes, a.Planned)
			}
			clockByReason := map[string]float64{}
			if d.WorkTime {
				c := aggregateDowntime(ivs, work, false)
				d.Clock = downtimeDuration(c.Minutes)
				for _, x := range c.Reasons {
					clockByReason[x.Name] = x.Minutes
				}
			}
			for _, x := range a.Reasons {
				row := downtimeRow{Name: x.Name, Count: x.Count, Duration: downtimeDuration(x.Minutes), Avg: downtimeDuration(x.Minutes / float64(x.Count)), Share: "–"}
				if a.Minutes > 0 {
					row.Pct = int(x.Minutes/a.Minutes*100 + 0.5)
				}
				if d.WorkTime {
					row.Clock = downtimeDuration(clockByReason[x.Name])
				}
				if d.WorkTime && a.Planned > 0 {
					row.Share = downtimeShare(x.WorkMinutes, a.Planned)
				}
				d.Rows = append(d.Rows, row)
			}
			for i, x := range a.Plants {
				if i >= 200 {
					break
				}
				row := downtimePlantRow{Plant: label(x.Infra), Reason: x.Name, Count: x.Count, Duration: downtimeDuration(x.Minutes), Share: "–", Raw: !work[x.Infra].Has}
				if d.WorkTime && !row.Raw {
					row.Share = downtimeShare(x.WorkMinutes, work[x.Infra].Planned())
				}
				d.PlantRows = append(d.PlantRows, row)
			}
		}
	}
	h.render(w, "downtime", d)
}

// downtimeFramed: Baum, Menüband und (in der Liste) die Zeilen des neuen Rahmens. all = alle
// sichtbaren Anlagen, ids = die der gewählten Anlage samt Unteranlagen. paths: Anlagenpfade, wie die
// Person sie lesen darf. ok = false: die Antwort ist geschrieben.
func (h *Handler) downtimeFramed(w http.ResponseWriter, r *http.Request, d *DowntimePageData, all, ids []string, report bool) (paths map[string]string, ok bool) {
	q := r.URL.Query()
	d.Status, d.Q = downtimeStatusParam(q.Get("status")), strings.TrimSpace(q.Get("q"))
	places, perr := h.downtimePlaces(r)
	paths = places.shownPaths(d.Lang)
	node := d.Infra
	if node == "" && q.Get("infra") == labNodeForeign {
		node = labNodeForeign
	}
	export := !report && q.Get("export") == "csv"
	limit := downtimeLimit
	if export {
		limit = downtimeCSVLimit
	}
	entries, lerr := h.downtimeEntries(r.Context(), all, h.requestScope(r), downtimeSince(d.Days, time.Now()), limit+1)
	if lerr != nil {
		componentLog("stillstand").Error().Err(lerr).Msg("liste laden")
		d.LoadError = "Die Stillstände konnten nicht geladen werden."
	}
	over := len(entries) > limit
	if over {
		entries, d.Limited = entries[:limit], true
	}
	for i := range entries {
		entries[i].InfraPath = paths[entries[i].InfraID]
	}
	h.downtimeLinkFaults(r, entries) // vor der Suche: nur sichtbare Titel sind durchsuchbar
	entries = downtimeSearch(entries, d.Q)

	page := "list"
	if report {
		page = "report"
	}
	fr := h.downtimeFrameFor(r, d.Lang, page, nil)
	tree := buildDowntimeTree(downtimeTreeInput{Places: places, Entries: entries, Node: node, SelID: q.Get("open"),
		Status: d.Status, Report: report, Query: q, Lang: d.Lang})
	tree.View = downtimeViewMode(q)
	if lerr != nil || perr != nil {
		labTreeFailed(&tree, d.Lang)
	}
	fr.Tree = &tree

	d.NodeText = ""
	if node != "" {
		d.NodeText = paths[node]
		if node == labNodeForeign {
			d.NodeText = tr(d.Lang, "Anlage ohne Zugang")
		}
	}
	d.ResetURL = labLink("/downtime", q, []string{"days", "work", "gruppe"}, "tab", q.Get("tab"))
	d.FlatURL, d.GroupURL = downtimeLink(q, false, "gruppe", "keine"), downtimeLink(q, false, "gruppe", "")
	if !report {
		in := map[string]bool{}
		for _, id := range ids {
			in[id] = true
		}
		if node == labNodeForeign {
			under := places.under(node, d.Lang)
			in = map[string]bool{}
			for _, e := range entries {
				in[e.InfraID] = under[places.orderNode(e.InfraID)]
			}
		}
		// Gewählte Anlage und mehr Einträge als das Limit: nur für sie neu laden, sonst verdrängen
		// neuere Stillstände anderer Anlagen die passenden.
		if over && node != "" && node != labNodeForeign {
			own, oerr := h.downtimeEntries(r.Context(), ids, h.requestScope(r), downtimeSince(d.Days, time.Now()), limit+1)
			if oerr != nil {
				componentLog("stillstand").Error().Err(oerr).Msg("liste der anlage laden")
				d.LoadError = "Die Stillstände konnten nicht geladen werden."
			}
			if over = len(own) > limit; over {
				own = own[:limit]
			}
			d.Limited = over
			for i := range own {
				own[i].InfraPath = paths[own[i].InfraID]
			}
			h.downtimeLinkFaults(r, own)
			entries = downtimeSearch(own, d.Q)
		}
		shown := []downtimeEntry{}
		for _, e := range entries {
			if in[e.InfraID] && downtimeMatch(e, d.Status) {
				shown = append(shown, e)
			}
		}
		d.Entries = shown
		if export {
			if d.LoadError != "" || perr != nil || over { // nie eine unvollständige Datei
				http.Error(w, "Die Daten konnten nicht vollständig geladen werden.", http.StatusInternalServerError)
				return paths, false
			}
			downtimeCSV(w, shown, d.Lang)
			return paths, false
		}
		h.downtimeLogos(r.Context(), getUser(r).ID, shown)
		if fr.Grouped {
			d.Groups = labGroups(places, shown, func(e downtimeEntry) string { return places.orderNode(e.InfraID) }, d.Lang)
			for i := range d.Groups {
				g := &d.Groups[i]
				if g.Key != "" {
					g.URL = downtimeLink(q, false, "infra", g.Key)
				}
				sum := 0.0
				for _, e := range g.Items {
					sum += e.ProdMin
				}
				g.Sum = downtimeDuration(sum)
			}
		}
	}
	attachDowntimeFrame(&d.BaseData, fr)
	return paths, true
}

// setupBaseNamed: Seitenkopf wie setupBase, mit eigener Seitenkennung; nur in Tests ohne Rechtedienst leer.
func (h *Handler) setupBaseNamed(r *http.Request, page, title, ctxTitle string) BaseData {
	if h.rbac == nil {
		var none BaseData
		return none
	}
	return h.baseData(r, page, title, ctxTitle)
}

// downtimeSees: Anlage mit diesen Abteilungen sichtbar – wie der Zugang zur Seite: downtime.view oder downtime.edit.
func (h *Handler) downtimeSees(uid, role string, depts []string) bool {
	return h.rbac != nil && (h.rbac.HasPermissionInDepartment(uid, role, permDowntimeView, depts) || h.rbac.HasPermissionInDepartment(uid, role, permDowntimeEdit, depts))
}

// ── Auswertung mit Arbeitszeiten ─────────────────────────────────────────

// plantWork: geplante Arbeitszeit einer Anlage im Auswertungszeitraum; Has = es gibt Arbeitszeiten.
type plantWork struct {
	Has bool
	Iv  []workInterval
}

// Planned: geplante Minuten (ohne Pausen).
func (p plantWork) Planned() float64 { return plannedWorkMinutes(p.Iv) }

// downtimeAgg: ausgewertete Stillstände. Minutes zählt in der Arbeitszeit-Auswertung nur Zeit innerhalb der
// Arbeitszeit (ohne Pausen), in der Rohsumme die ganze Dauer; WorkMinutes ist immer der Teil innerhalb der
// Arbeitszeit (Anlagen ohne Arbeitszeiten haben keinen Bezug: 0); Planned die geplante Arbeitszeit.
type downtimeAgg struct {
	Count       int
	Minutes     float64
	WorkMinutes float64
	Planned     float64

	OutsideCount   int              // Arbeitszeit-Modus: Stillstände, die ganz außerhalb der Arbeitszeit lagen (nicht gezählt)
	OutsideMinutes float64          // Arbeitszeit-Modus: Dauer außerhalb der Arbeitszeit (Anlagen mit Arbeitszeiten), nicht gezählt
	Reasons        []downtimeAggRow // je Grund, längste zuerst
	Plants         []downtimeAggRow // je Anlage und Grund, längste zuerst
}

type downtimeAggRow struct {
	Infra, Name string
	Count       int
	Minutes     float64
	WorkMinutes float64
}

// aggregateDowntime rechnet die Stillstände je Grund sowie je Anlage und Grund. Im Arbeitszeit-Modus
// zählt ein Stillstand nur mit der Zeit, die in die Arbeitszeit der Anlage fällt; liegt nichts davon in
// der Arbeitszeit, zählt er nicht. Anlagen ohne Arbeitszeiten zählen mit der ganzen Dauer.
func aggregateDowntime(ivs []stillstand.Interval, work map[string]plantWork, workTime bool) downtimeAgg {
	var a downtimeAgg
	byReason := map[string]*downtimeAggRow{}
	byPlant := map[string]*downtimeAggRow{}
	for _, w := range work {
		if w.Has {
			a.Planned += w.Planned()
		}
	}
	add := func(m map[string]*downtimeAggRow, key string, proto downtimeAggRow, minutes, inWork float64) {
		row := m[key]
		if row == nil {
			row = &proto
			m[key] = row
		}
		row.Count++
		row.Minutes += minutes
		row.WorkMinutes += inWork
	}
	for _, x := range ivs {
		pw := work[x.InfraID]
		full := x.End.Sub(x.Start).Minutes()
		inWork := 0.0
		if pw.Has {
			inWork = workOverlapMinutes(pw.Iv, x.Start, x.End)
		}
		m := full
		if workTime && pw.Has {
			a.OutsideMinutes += full - inWork
			if inWork <= 0 {
				a.OutsideCount++
				continue
			}
			m = inWork
		}
		a.Count++
		a.Minutes += m
		a.WorkMinutes += inWork
		add(byReason, x.Reason, downtimeAggRow{Name: x.Reason}, m, inWork)
		add(byPlant, x.InfraID+"|"+x.Reason, downtimeAggRow{Infra: x.InfraID, Name: x.Reason}, m, inWork)
	}
	collect := func(m map[string]*downtimeAggRow) []downtimeAggRow {
		var out []downtimeAggRow
		for _, r := range m {
			out = append(out, *r)
		}
		sort.Slice(out, func(i, j int) bool {
			if out[i].Minutes != out[j].Minutes {
				return out[i].Minutes > out[j].Minutes
			}
			if out[i].Name != out[j].Name {
				return out[i].Name < out[j].Name
			}
			return out[i].Infra < out[j].Infra
		})
		return out
	}
	a.Reasons, a.Plants = collect(byReason), collect(byPlant)
	return a
}

// splitPlanned trennt geplante und ungeplante Stillstände.
func splitPlanned(ivs []stillstand.Interval) (planned, unplanned []stillstand.Interval) {
	for _, x := range ivs {
		if x.Planned {
			planned = append(planned, x)
		} else {
			unplanned = append(unplanned, x)
		}
	}
	return planned, unplanned
}

// downtimeShare: Anteil in Prozent mit einer Nachkommastelle und Komma, z. B. „2,4 %“.
func downtimeShare(part, whole float64) string {
	if whole <= 0 {
		return "–"
	}
	return strings.Replace(fmt.Sprintf("%.1f", part/whole*100), ".", ",", 1) + " %"
}
