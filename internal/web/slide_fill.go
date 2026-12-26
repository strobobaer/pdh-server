package web

import (
	"bytes"
	"context"
	"fmt"
	"time"
)

// slideFill trägt die Daten der Folienart von s für den Betrachter v in js ein (Vorgänge, Statistik, Planung, Aufgaben, Projekte, Grafana,
// Website) und schreibt ihren Beitrag zur Version in hash. keep = false: die Folie (bzw. das Objekt) entfällt, etwa weil der Schoner keine
// erlaubte Anlage hat. Gemeinsam für ganze Folien und für Live-Objekte einer frei gestalteten Folie (slide_data.go). gi wird bei Bedarf geladen.
func (h *Handler) slideFill(ctx context.Context, v slideViewer, giPtr **globalInfra, s terminalSlide, js *terminalSlideJSON, hash *bytes.Buffer) (keep bool, err error) {
	gi := *giPtr
	defer func() { *giPtr = gi }()
	if s.Kind == slideKindVorgaenge {
		if gi == nil {
			if gi, err = h.loadGlobalInfra(ctx); err != nil {
				return false, err
			}
		}
		set := gi.infraSet(s)
		allowed := 0
		if s.ShowFaults {
			ids := h.terminalPermittedInfra(gi, v, "faults.view", set)
			allowed += len(ids)
			if js.Faults, js.FaultsTotal, err = h.slideItems(ctx, gi, "faults", terminalFaultOpenCond, ids); err != nil {
				return false, err
			}
		}
		if s.ShowTickets {
			ids := h.terminalPermittedInfra(gi, v, "tickets.view", set)
			allowed += len(ids)
			if js.Tickets, js.TicketsTotal, err = h.slideItems(ctx, gi, "tickets", terminalTicketOpenCond, ids); err != nil {
				return false, err
			}
		}
		if v.Saver && allowed == 0 {
			return false, nil // keine erlaubte Anlage: leere Folie entfällt
		}
		for _, it := range js.Faults {
			fmt.Fprintf(hash, "F|%s|%s|%s|%s\n", it.ID, it.StatusLabel, it.Title, it.Path)
		}
		for _, it := range js.Tickets {
			fmt.Fprintf(hash, "T|%s|%s|%s|%s\n", it.ID, it.StatusLabel, it.Title, it.Path)
		}
		fmt.Fprintf(hash, "N|%d|%d\n", js.FaultsTotal, js.TicketsTotal)
	}
	if slideIsStats(s.Kind) {
		if gi == nil {
			if gi, err = h.loadGlobalInfra(ctx); err != nil {
				return false, err
			}
		}
		perm := map[string]string{slideKindStatsFaults: "faults.view", slideKindStatsTickets: "tickets.view", slideKindStatsSetup: "setup.view", slideKindStatsDown: permDowntimeView}[s.Kind]
		ids := h.terminalPermittedInfra(gi, v, perm, gi.infraSet(s))
		if v.Saver && len(ids) == 0 {
			return false, nil
		}
		if js.Stats, err = h.slideStatsCached(ctx, v.UserID, s.Kind, s.StatsDays, ids); err != nil {
			return false, err
		}
		js.Days = s.StatsDays
	}
	if slideIsPlan(s.Kind) {
		// Wie bei den Statistikfolien nicht in der Version: die Folie holt ihre Daten beim Erscheinen neu.
		if js.Plan, err = h.planSlide(ctx, v, s, time.Now()); err != nil {
			return false, err
		}
		if js.Plan == nil {
			return false, nil
		}
	}
	if s.Kind == slideKindTasks {
		if js.Tasks, err = h.tasksSlide(ctx, v, s, time.Now()); err != nil {
			return false, err
		}
		if js.Tasks == nil {
			return false, nil
		}
	}
	if s.Kind == slideKindProjectsYear {
		if js.Year, err = h.projectsYearSlide(ctx, v, s, time.Now()); err != nil {
			return false, err
		}
		if js.Year == nil {
			return false, nil
		}
		js.Duration = js.Year.Seconds
	}
	if s.Kind == slideKindMilestones {
		if js.Milestones, err = h.milestonesSlide(ctx, v, s); err != nil {
			return false, err
		}
		if js.Milestones == nil {
			return false, nil
		}
	}
	if s.Kind == slideKindGrafana {
		// Nie im Schoner (Weg 1): Er läuft ohne Sitzung – /grafana/… führte zum Leitstand –, und Grafana kennt
		// weder Anlagen noch Abteilungen (auch externe Dashboards nicht). Eine alte Freigabe wirkt nicht.
		if v.Saver {
			return false, nil
		}
		js.URL = slideGrafanaSrc(s.URL)
		fmt.Fprintf(hash, "G|%s|%s\n", s.ID, js.URL)
	}
	if s.Kind == slideKindWebsite {
		js.URL, js.Reload = s.URL, s.ReloadMinutes
		fmt.Fprintf(hash, "W|%s|%s|%d\n", s.ID, s.URL, s.ReloadMinutes)
	}
	return true, nil
}

