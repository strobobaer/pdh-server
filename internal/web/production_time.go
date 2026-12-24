package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"pdh/internal/core/workdays"
)

// Produktionszeit: Für jede Anlage gilt je Tag die Ausnahme, sonst Feiertag/Betriebsruhe (keine Zeit), sonst die
// Wochenzeiten (eigene oder geerbte), ohne jede Eintragung die Vorgabe Mo–Fr (Einstellung production_default).
// Die Regel selbst steht in work_times.go (workPlan); hier kommen freie Tage und Vorgabe dazu.

const productionDefaultKey = "production_default"

// prodDefault: Vorgabe in Minuten seit Mitternacht; BreakStart == BreakEnd heißt ohne Pause.
type prodDefault struct{ Start, End, BreakStart, BreakEnd int }

var builtinProdDefault = prodDefault{7 * 60, 14*60 + 30, 12 * 60, 12*60 + 30}

func parseProdDefault(start, end, breakStart, breakEnd string) (prodDefault, error) {
	var d prodDefault
	var ok, ok2 bool
	d.Start, ok = parseHM(start)
	d.End, ok2 = parseHM(end)
	if !ok || !ok2 {
		return d, errors.New("Bitte Beginn und Ende als Uhrzeit angeben.")
	}
	if err := validateShiftTimes(d.Start, d.End); err != nil {
		return d, err
	}
	if strings.TrimSpace(breakStart) == "" && strings.TrimSpace(breakEnd) == "" {
		return d, nil
	}
	d.BreakStart, ok = parseHM(breakStart)
	d.BreakEnd, ok2 = parseHM(breakEnd)
	if !ok || !ok2 {
		return d, errors.New("Bitte Beginn und Ende der Pause angeben oder beide leer lassen.")
	}
	return d, validateBreak(d.Start, d.End, d.BreakStart, d.BreakEnd)
}

// shifts: die Vorgabe als Schichten Montag bis Freitag.
func (d prodDefault) shifts() []workShift {
	var out []workShift
	for wd := 1; wd <= 5; wd++ {
		s := workShift{Weekday: wd, StartMin: d.Start, EndMin: d.End}
		if d.BreakStart != d.BreakEnd {
			s.Breaks = []workBreak{{StartMin: d.BreakStart, EndMin: d.BreakEnd}}
		}
		out = append(out, s)
	}
	return out
}

// fields: die Werte für das Formular (ohne Pause leer).
func (d prodDefault) fields() []string {
	out := []string{fmtMin(d.Start), fmtMin(d.End), "", ""}
	if d.BreakStart != d.BreakEnd {
		out[2], out[3] = fmtMin(d.BreakStart), fmtMin(d.BreakEnd)
	}
	return out
}

// withCalendar: Kopie des Plans mit freien Tagen; ohne eigene oder geerbte Zeiten gilt die Vorgabe.
func (p *workPlan) withCalendar(free map[string]string, def prodDefault) *workPlan {
	c := *p
	c.Free = free
	if !p.Defined {
		c.Fallback, c.Shifts = true, def.shifts()
	}
	return &c
}

func (h *Handler) productionDefault(ctx context.Context) prodDefault {
	if h.db == nil {
		return builtinProdDefault
	}
	d, err := h.readProductionDefault(ctx)
	if err != nil {
		componentLog("arbeitszeit").Warn().Err(err).Msg("vorgabe der produktionszeit lesen")
	}
	return d
}

// readProductionDefault: ohne oder mit unlesbarem Eintrag die eingebaute Vorgabe; ein Lesefehler kommt zurück.
func (h *Handler) readProductionDefault(ctx context.Context) (prodDefault, error) {
	var v string
	if err := h.db.QueryRow(ctx, `SELECT value FROM app_settings WHERE key = $1`, productionDefaultKey).Scan(&v); err != nil {
		if isNoRows(err) {
			return builtinProdDefault, nil
		}
		return builtinProdDefault, err
	}
	if f := strings.Split(v, "|"); len(f) == 4 {
		if d, err := parseProdDefault(f[0], f[1], f[2], f[3]); err == nil {
			return d, nil
		}
	}
	return builtinProdDefault, nil
}

// applyCalendar ergänzt die geladenen Pläne für den Zeitraum um Feiertage, Betriebsruhe und Vorgabe.
func (h *Handler) applyCalendar(ctx context.Context, plans map[string]*workPlan, from, to time.Time) {
	free := workdays.FreeDays(ctx, h.db, from.AddDate(0, 0, -1), to.AddDate(0, 0, 1))
	def := h.productionDefault(ctx)
	for id, p := range plans {
		plans[id] = p.withCalendar(free, def)
	}
}

// MaintenanceProductionDefaultWeb: POST /maintenance/production-default – Vorgabe der Produktionszeit.
func (h *Handler) MaintenanceProductionDefaultWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canMaintRules(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	back := func(msg string) {
		http.Redirect(w, r, "/maintenance?tab=rules&notice="+url.QueryEscape(msg), http.StatusSeeOther)
	}
	v := []string{r.FormValue("start"), r.FormValue("end"), r.FormValue("break_start"), r.FormValue("break_end")}
	if _, err := parseProdDefault(v[0], v[1], v[2], v[3]); err != nil {
		back(err.Error())
		return
	}
	if err := h.setUpdateSetting(r.Context(), productionDefaultKey, strings.Join(v, "|")); err != nil {
		componentLog("arbeitszeit").Error().Err(err).Msg("vorgabe der produktionszeit speichern")
		back("Die Vorgabe konnte nicht gespeichert werden.")
		return
	}
	back("Vorgabe der Produktionszeit gespeichert")
}
