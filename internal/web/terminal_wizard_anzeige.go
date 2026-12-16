package web

// HMI-Auswahl und Schichtplan im Rahmen des Terminal-Assistenten (0.82.199). Beides liest nur: das HMI öffnet weiter als
// eigener Vollbildschirm (terminal_hmi.go, dort gelten die Rechte und Schalter je HMI), der Schichtplan zeigt dieselben
// Daten wie die Altseite /terminal/schichtplan (terminalPlanBuild: shifts.view des Terminal-Benutzers je Abteilung,
// Abwesenheit nur als „abwesend“).

import (
	"pdh/internal/core/users"
	"net/http"
)

// terminalHMIWizard: Schritt 1 „Welches HMI?“ (entfällt bei genau einem), Schritt 2 „Ansehen oder Bedienen?“ (entfällt, wenn
// nur Ansehen erlaubt ist). Bei genau einem HMI ohne Bedienen leitet die Seite gleich in den Viewer.
func terminalHMIWizard() terminalWizardDef {
	return terminalWizardDef{
		Fn: "hmi", Switch: "hmi", Title: "HMI",
		Actor: func(h *Handler, r *http.Request, uid, infra string) setupActor { return h.terminalExtActor(r, uid, infra) },
		Ext: func(h *Handler, r *http.Request, p terminalPage, uid string) (any, string, error) {
			person, _ := h.terminalHMIPerson(r, uid)
			items := h.terminalHMIList(r, uid, person, h.terminalPlantTree(r, p.InfraID, p.Name))
			out := []map[string]any{}
			for _, it := range items {
				out = append(out, map[string]any{"id": it.ID, "name": it.Name, "path": it.Path, "control": it.Control,
					"view": terminalHMIURL(it, ""), "ctl": terminalHMIURL(it, "control")})
			}
			if len(items) == 1 && !items[0].Control {
				return nil, terminalHMIURL(items[0], ""), nil
			}
			return map[string]any{"items": out}, "", nil
		},
	}
}

// terminalHMIPerson: Kartenperson am Terminalbildschirm (nil ohne Anmeldung) – wie terminalHMIGate.
func (h *Handler) terminalHMIPerson(r *http.Request, uid string) (*users.User, error) {
	if h.db == nil || !h.terminalScreen(r) {
		return nil, nil
	}
	return h.screenPerson(r, uid)
}

// terminalPlanWizard: Anzeige des Schichtplans im Assistentenrahmen (Reiter Abteilung, Plan, Woche ohne Seitenwechsel).
func terminalPlanWizard() terminalWizardDef {
	return terminalWizardDef{
		Fn: "schichtplan", Switch: "schichtplan", Title: "Schichtplan", View: true,
		Actor: func(h *Handler, r *http.Request, uid, infra string) setupActor { return h.terminalExtActor(r, uid, infra) },
		Ext: func(h *Handler, r *http.Request, p terminalPage, uid string) (any, string, error) {
			pl, forbidden, err := h.terminalPlanBuild(r, uid)
			if err != nil {
				return nil, "", err
			}
			if forbidden {
				return map[string]any{"forbidden": true}, "", nil
			}
			return terminalPlanJSON(pl), "", nil
		},
	}
}

// terminalPlanJSON: der Plan als Daten für das Skript (Zellen je Tag, 7 Stück je Zeile).
func terminalPlanJSON(pl terminalPlan) map[string]any {
	depts := []map[string]any{}
	for _, d := range pl.Depts {
		depts = append(depts, map[string]any{"id": d.ID, "name": d.Name, "sel": d.Sel})
	}
	plans := []map[string]any{}
	for _, x := range pl.Plans {
		plans = append(plans, map[string]any{"id": x.ID, "name": x.Name, "sel": x.Sel})
	}
	days := []map[string]any{}
	for _, d := range pl.Days {
		days = append(days, map[string]any{"label": d.Label, "short": d.Short, "holiday": d.Holiday, "today": d.Today, "weekend": d.Weekend})
	}
	rows := []map[string]any{}
	for _, rw := range pl.Rows {
		cells := []map[string]any{}
		for _, c := range rw.Cells {
			duties := c.Duties
			if duties == nil {
				duties = []string{}
			}
			cells = append(cells, map[string]any{"absent": c.Absent, "shift": c.Shift, "time": c.Time, "duties": duties})
		}
		rows = append(rows, map[string]any{"name": rw.Name, "cells": cells})
	}
	today := []map[string]any{}
	for _, g := range pl.Today {
		today = append(today, map[string]any{"title": g.Title, "time": g.Time, "names": g.Names, "absent": g.Absent, "duty": g.Duty})
	}
	return map[string]any{"denied": pl.Denied, "depts": depts, "dept": pl.Dept, "deptName": pl.DeptName, "plans": plans,
		"plan": pl.PlanSel, "planName": pl.PlanName, "next": pl.Next, "week": pl.WeekLabel, "days": days, "rows": rows,
		"today": today, "showToday": pl.ShowToday}
}
