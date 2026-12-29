package web

import (
	"errors"
	"net/http"
)

// AppShiftsAPI: GET /api/app/v1/shifts?week=JJJJ-MM-TT&model= – der Schichtplan einer Woche, nur lesend, mit denselben
// Regeln wie im Planer (Abteilungen, veröffentlichte Pläne). Gründe von Abwesenheiten stehen nie darin, nur „Urlaub“
// oder „abwesend“ wie in der Zeile des Planers. Aufbau: docs/app-arbeiten-api.md.
func (h *Handler) AppShiftsAPI(w http.ResponseWriter, r *http.Request) {
	if !h.appLibraryGate(w, r, h.canPlannerView) {
		return
	}
	pd := PlannerData{CanViewAll: h.canAbsenceViewAll(r)}
	h.plannerRightsLimit(r, &pd)
	h.fillShiftWeek(r, &pd)
	if pd.Error != "" {
		appUnavailable(w, errors.New(pd.Error), "shifts", "", "app: schichtplan")
		return
	}
	me, crew := getUser(r).ID, crewOf(r.Context())
	cells := func(list []plannerCell, phone bool) []map[string]any {
		out := make([]map[string]any, len(list))
		for i, c := range list {
			people := make([]map[string]any, len(c.People))
			for j, p := range c.People {
				m := map[string]any{"name": p.Name}
				if p.ID != "" && (p.ID == me || crew.has(p.ID)) && !p.External {
					m["me"] = true
				}
				if p.External {
					m["external"] = true
				}
				if p.Away != "" {
					m["away"] = p.Away
				}
				if phone && p.Phone != "" {
					m["phone"] = p.Phone
				}
				people[j] = m
			}
			out[i] = map[string]any{"people": people, "under": c.Under}
		}
		return out
	}
	days := make([]map[string]any, len(pd.Days))
	for i, d := range pd.Days {
		days[i] = map[string]any{"date": d.Date, "short": d.Short, "label": d.Label, "holiday": d.Holiday, "weekend": d.Weekend, "today": d.Today}
	}
	models := make([]map[string]any, len(pd.Models))
	for i, m := range pd.Models {
		models[i] = map[string]any{"id": m.ID, "name": m.Name}
	}
	rows := make([]map[string]any, len(pd.Rows))
	for i, x := range pd.Rows {
		rows[i] = map[string]any{"name": x.Shift.Name, "short": x.Shift.Short, "color": x.Shift.Color, "time": x.Shift.Time, "min": x.Shift.MinStaff,
			"cells": cells(x.Cells, false)}
	}
	duties := make([]map[string]any, len(pd.DutyRows))
	for i, x := range pd.DutyRows {
		duties[i] = map[string]any{"name": x.Type.Name, "short": x.Type.Short, "color": x.Type.Color, "kind": x.Type.KindLabel(), "min": x.Type.MinStaff,
			"cells": cells(x.Cells, true)}
	}
	away := make([][]map[string]any, len(pd.Days))
	for i := range away {
		away[i] = []map[string]any{}
		if i < len(pd.Away) {
			for _, a := range pd.Away[i] {
				away[i] = append(away[i], map[string]any{"name": a.Name, "label": a.Label, "half": a.Half, "pending": a.Pending})
			}
		}
	}
	terminalJSON(w, http.StatusOK, map[string]any{"week": pd.Week, "prev": pd.PrevWeek, "next": pd.NextWeek, "this": pd.ThisWeek, "label": pd.WeekLabel,
		"model": pd.ModelID, "models": models, "days": days, "rows": rows, "duties": duties, "away": away})
}
