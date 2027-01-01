package web

import (
	"context"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"
)

// Widget „Projekt-Zeitstrahl“ der Startseite (Paket 1 der Meilensteine): ein oder mehrere Projekte als
// waagrechter Zeitstrahl – Projektbalken von Start bis Ende, Meilensteine als Raute in Statusfarbe,
// Linie für heute. Sicht wie die Projektliste (Ansichtsrecht mit Abteilung, Bau-Sperre über
// canViewRec „project“), Recht projects.view. Die Marken sind Knöpfe mit Info-Fenster (pdh-mstl.js);
// für schmale Bildschirme steht darunter dieselbe Liste als Rückfall.
//
// Einstellung je Widget (Config): scope = „mine“ (eigene), leer (alle sichtbaren offenen) oder eine
// Liste von Projektkennungen, getrennt durch Komma; months = 3, 6 oder 12 Monate voraus.

const (
	timelineMaxProjects = 12
	timelineDefMonths   = 6
)

// timelineMonths: zulässige Zeiträume in Monaten.
func timelineMonths(s string) int {
	switch s {
	case "3":
		return 3
	case "12":
		return 12
	}
	return timelineDefMonths
}

// timelineScope: bereinigte Auswahl der Projekte („mine“, Kennungen oder leer).
func timelineScope(s string) string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		p = strings.TrimSpace(p)
		switch {
		case p == "mine" && !slices.Contains(out, p):
			out = append(out, p)
		case bareUUIDRe.MatchString(p) && !slices.Contains(out, p) && len(out) < timelineMaxProjects:
			out = append(out, p)
		}
	}
	return strings.Join(out, ",")
}

type tlTick struct {
	Pct   float64
	Label string
}

type tlMark struct {
	ID, Name, Phase, State, StateLabel string
	Planned, Forecast, Reached, Delta  string
	Responsible                        string
	Tasks                              string // „4 von 6“
	Pct                                float64
	NoLabel                            bool
	Edge                               string // "l" = vor dem Zeitraum, "r" = nach dem Zeitraum (an den Rand geklemmt)
	URL                                string
}

type tlRow struct {
	ID, Nr, Name, URL, Status, Range string // Nr = „PR-0001“
	HasBar                           bool
	BarLeft, BarWidth                float64
	Marks                            []tlMark
	Before, After                    int  // Meilensteine vor bzw. nach dem Zeitraum (als Randmarken geklemmt)
	MissedBefore                     bool // unter den früheren ist ein verpasster
}

// timelineView: Daten des Widgets (Vorlage dw-body, Art project_timeline).
type timelineView struct {
	Lang           string
	From, To       string // 02.01.2006
	TodayPct       float64
	TodayShown     bool
	Ticks          []tlTick
	Rows           []tlRow
	Cut            bool // mehr Projekte, als gezeigt werden
	Months         int
	MarkCount      int
	Height         int
	SelectedScopeN int
}

func (v timelineView) Language() string { return v.Lang }

// timelineWindow: Zeitraum des Strahls – ab dem Monatsersten vor einem Monat, months Monate voraus.
func timelineWindow(today time.Time, months int) (from, to time.Time) {
	from = time.Date(today.Year(), today.Month()-1, 1, 0, 0, 0, 0, time.UTC)
	to = from.AddDate(0, months+1, 0)
	return from, to
}

func timelinePct(d, from, to time.Time) float64 {
	span := to.Sub(from).Hours()
	if span <= 0 {
		return 0
	}
	return math.Round((d.Sub(from).Hours()/span*100)*100) / 100
}

func parseISODay(s string) (time.Time, bool) {
	t, err := time.Parse(msDateLayout, s)
	return t, err == nil
}

// timelineTicks: Monatsanfänge im Zeitraum (bei 12 Monaten jeder zweite Beschriftung bleibt klein genug).
func timelineTicks(from, to time.Time, lang string) []tlTick {
	var out []tlTick
	for d := from; d.Before(to); d = d.AddDate(0, 1, 0) {
		out = append(out, tlTick{Pct: timelinePct(d, from, to), Label: monthLabel(lang, d)})
	}
	return out
}

func monthLabel(lang string, d time.Time) string {
	names := []string{"Jan", "Feb", "Mär", "Apr", "Mai", "Jun", "Jul", "Aug", "Sep", "Okt", "Nov", "Dez"}
	l := tr(lang, names[d.Month()-1])
	if d.Month() == time.January {
		l += " " + d.Format("06")
	}
	return l
}

// loadProjectTimeline: die Daten des Widgets für die Person uid.
func loadProjectTimeline(h *Handler, ctx context.Context, uid string, inst WidgetInstance, _ func(string) bool) (any, error) {
	r, err := h.areaRequest(ctx, uid, permProjectsView)
	lang := ctxLang(ctx)
	view := timelineView{Lang: lang, Months: timelineMonths(inst.Config["months"])}
	if r == nil || err != nil || h.projects == nil {
		return view, err
	}
	set, err := h.projectsShown(r, "")
	if err != nil {
		return nil, err
	}
	scope := timelineScope(inst.Config["scope"])
	picked := map[string]bool{}
	mine := false
	for _, p := range strings.Split(scope, ",") {
		switch {
		case p == "mine":
			mine = true
		case p != "":
			picked[p] = true
		}
	}
	var cand []ProjectView
	for _, p := range set.shown {
		switch {
		case len(picked) > 0 || mine:
			if !(picked[p.ID] || (mine && (p.ResponsibleID == uid || p.AssignedID == uid || h.recordInvolved(ctx, uid, "project", p.ID)))) {
				continue
			}
		case p.Status == "completed":
			continue // ohne ausdrückliche Wahl nur offene Projekte
		}
		cand = append(cand, p)
	}
	// nächster Endtermin zuerst, ohne Termin ans Ende
	slices.SortStableFunc(cand, func(a, b ProjectView) int {
		if (a.EndDateISO == "") != (b.EndDateISO == "") {
			if a.EndDateISO == "" {
				return 1
			}
			return -1
		}
		return strings.Compare(a.EndDateISO, b.EndDateISO)
	})
	// Sichtprüfung (auch Bau-Sperre) erst nach dem Sortieren und nur, bis das 13. sichtbare Projekt gefunden ist
	var projects []ProjectView
	for _, p := range cand {
		if !h.canViewRec(r, "project", p.ID) { // dieselbe Regel wie die Projektseite
			continue
		}
		if len(projects) == timelineMaxProjects {
			view.Cut = true
			break
		}
		projects = append(projects, p)
	}
	ids := make([]string, len(projects))
	for i, p := range projects {
		ids[i] = p.ID
	}
	ms, err := h.milestonesIn(ctx, h.constructionSight(r), ids)
	if err != nil {
		return nil, err
	}
	byProject := map[string][]milestoneView{}
	for _, m := range ms {
		if m.State != msDropped {
			byProject[m.ProjectID] = append(byProject[m.ProjectID], m)
		}
	}

	today := localDate(time.Now().In(workLocation))
	from, to := timelineWindow(today, view.Months)
	view.From, view.To = from.Format("02.01.2006"), to.AddDate(0, 0, -1).Format("02.01.2006")
	view.Ticks = timelineTicks(from, to, lang)
	if today.Before(to) && !today.Before(from) {
		view.TodayPct, view.TodayShown = timelinePct(today, from, to), true
	}
	for _, p := range projects {
		row := tlRow{ID: p.ID, Nr: vorgNr("project", p.Number), Name: p.Name, URL: "/projects/" + p.ID, Status: tr(lang, p.StatusLabel)}
		if p.StartDate != "" || p.EndDate != "" {
			row.Range = strings.TrimSpace(p.StartDate + " – " + p.EndDate)
		}
		s, sok := parseISODay(p.StartDateISO)
		e, eok := parseISODay(p.EndDateISO)
		switch {
		case sok && eok && !e.Before(s):
		case sok && !eok:
			e, eok = to, true
		case !sok && eok:
			s, sok = from, true
		}
		if sok && eok && e.After(from) && s.Before(to) {
			cs, ce := s, e
			if cs.Before(from) {
				cs = from
			}
			if ce.After(to) {
				ce = to
			}
			row.HasBar = true
			row.BarLeft = timelinePct(cs, from, to)
			row.BarWidth = math.Max(timelinePct(ce, from, to)-row.BarLeft, 0.6)
		}
		for _, m := range byProject[p.ID] {
			mk := tlMark{ID: m.ID, Name: m.Name, Phase: m.Phase, State: m.State, StateLabel: tr(lang, m.StateLabel),
				Planned: m.Planned, Forecast: m.Forecast, Reached: m.Reached, Delta: msDelta(m.Delta, lang),
				Responsible: m.ResponsibleName, URL: "/projects/" + p.ID + "?tab=milestones"}
			if m.TaskTotal > 0 {
				mk.Tasks = tr(lang, "%d von %d", m.TaskDone, m.TaskTotal)
			}
			day := m.EffectiveISO
			if m.State == msReached && m.ReachedISO != "" {
				day = m.ReachedISO
			}
			d, ok := parseISODay(day)
			switch {
			case !ok || d.Before(from): // vor dem Zeitraum: an den linken Rand geklemmt, nie unsichtbar
				mk.Edge, mk.NoLabel = "l", true
				mk.Pct = 1 + math.Min(float64(row.Before), 8)*2.5
				row.Before++
				row.MissedBefore = row.MissedBefore || m.State == msMissed
			case !d.Before(to): // nach dem Zeitraum: an den rechten Rand
				mk.Edge, mk.NoLabel = "r", true
				mk.Pct = 99 - math.Min(float64(row.After), 8)*2.5
				row.After++
			default:
				mk.Pct = timelinePct(d, from, to)
			}
			row.Marks = append(row.Marks, mk)
			view.MarkCount++
		}
		slices.SortStableFunc(row.Marks, func(a, b tlMark) int { return int(a.Pct*100) - int(b.Pct*100) })
		lastLabel := -100.0
		for i := range row.Marks { // Beschriftungen nicht übereinander setzen
			if row.Marks[i].Edge != "" {
				continue
			}
			if row.Marks[i].Pct-lastLabel < 11 {
				row.Marks[i].NoLabel = true
			} else {
				lastLabel = row.Marks[i].Pct
			}
		}
		view.Rows = append(view.Rows, row)
	}
	view.Height = 20 + len(view.Rows)*60
	return view, nil
}

// timelineProjectOptions: Auswahl der Projekte in den Einstellungen des Widgets – nur Projekte, die die
// Person auch im Widget sähe (Ansichtsrecht, Bau-Sperre), höchstens 200.
func (h *Handler) timelineProjectOptions(r *http.Request) []UserOption {
	if h.db == nil || h.projects == nil || !h.mayViewAny(r, "project") {
		return nil
	}
	set, err := h.projectsShown(r, "")
	if err != nil {
		return nil
	}
	var out []UserOption
	for _, p := range set.shown {
		if len(out) >= 200 {
			break
		}
		if h.canViewRec(r, "project", p.ID) {
			out = append(out, UserOption{ID: p.ID, Name: p.Name})
		}
	}
	return out
}
