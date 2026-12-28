package web

// Tanken am Fahrzeug (Fuhrpark): ein Formular im Reiter „Messwerte“ der Anlage trägt getankte Liter
// und – wenn gewünscht – Kilometerstand und Betriebsstunden in EINER Transaktion ein. Es nutzt dieselben
// Regeln wie die Handeingabe (readings.Write: Zähler nicht rückwärts, Anstieg über dem Höchstwert fragt
// nach). Der Verbrauch seit der letzten Tankung ist nur eine Anzeige. Rechenkern: internal/core/readings/fuel.go.

import (
	"context"
	"net/http"
	"sort"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/readings"
)

// fuelForm: das Tank-Formular im Reiter (nur an Anlagen mit der Messgröße Tankmenge, nur mit Recht zum Eintragen).
type fuelForm struct {
	HasKm, HasHours       bool
	KmUnit, HoursUnit     string
	Liters, Km, Hours, At string // Vorbelegung nach einem Fehler
	Note                  string
	Open                  bool
}

// fuelConfirm: Rückfrage zu einem Zählerstand der Tankung (kleiner als der letzte bzw. ungewöhnlich hoher Anstieg).
type fuelConfirm struct {
	Liters, Km, Hours, At, Note, Text string
	ResetNoteKm, ResetNoteHours       string // Grund des Zählertauschs je Zähler
	Lower                             bool
	ResetKm, ResetHours               bool
	ConfirmKm, ConfirmHours           bool   // schon bestätigt (je Zähler getrennt)
	Which                             string // "km" oder "hours": welcher Zähler zurückfragt
}

// fuelDraft: Eingaben des Formulars (nach einem Fehler wieder anzeigen).
type fuelDraft struct{ Liters, Km, Hours, At, Note string }

// fuelRates: Verbrauch je Tankung (Kennung des Eintrags → Verbrauch). Fehlende Zähler ergeben nichts.
func (h *Handler) fuelRates(ctx context.Context, infraID string, fs readings.FuelSet, tank []readings.Reading) map[string]readings.FuelRate {
	var times []time.Time
	for _, x := range tank {
		if !x.Voided && x.Num != nil {
			times = append(times, x.MeasuredAt)
		}
	}
	if len(times) == 0 {
		return nil
	}
	sort.Slice(times, func(i, j int) bool { return times[i].Before(times[j]) })
	// Zählerstände gezielt zu den Tankzeitpunkten (nicht nur die letzten Einträge) und die
	// Rücksetzungen (Zählertausch) zwischen der ersten und der letzten Tankung.
	level := func(c *readings.Config) (map[int64]float64, []time.Time) {
		m := map[int64]float64{}
		var resets []time.Time
		if c == nil {
			return m, nil
		}
		rows, err := h.db.Query(ctx, `SELECT DISTINCT ON (measured_at) measured_at, value_num FROM asset_readings
			WHERE infrastructure_id = $1::uuid AND field_id = $2::uuid AND voided_at IS NULL AND value_num IS NOT NULL
			  AND measured_at = ANY($3::timestamptz[]) ORDER BY measured_at, entered_at DESC`, infraID, c.FieldID, times)
		if err != nil {
			componentLog("anlagenwerte").Error().Err(err).Msg("tanken: zählerstände laden")
			return m, nil
		}
		for rows.Next() {
			var at time.Time
			var v float64
			if err := rows.Scan(&at, &v); err != nil {
				componentLog("anlagenwerte").Error().Err(err).Msg("tanken: zählerstände lesen")
				rows.Close()
				return map[int64]float64{}, nil
			}
			m[at.UnixMicro()] = v
		}
		rows.Close()
		rr, err := h.db.Query(ctx, `SELECT measured_at FROM asset_readings
			WHERE infrastructure_id = $1::uuid AND field_id = $2::uuid AND voided_at IS NULL AND meter_reset
			  AND measured_at > $3 AND measured_at <= $4`, infraID, c.FieldID, times[0], times[len(times)-1])
		if err != nil {
			componentLog("anlagenwerte").Error().Err(err).Msg("tanken: rücksetzungen laden")
			return map[int64]float64{}, nil // ohne Wissen über Tausch lieber keinen Verbrauch zeigen
		}
		for rr.Next() {
			var at time.Time
			if err := rr.Scan(&at); err != nil {
				rr.Close()
				return map[int64]float64{}, nil
			}
			resets = append(resets, at)
		}
		rr.Close()
		return m, resets
	}
	km, kmResets := level(fs.Km)
	hours, hourResets := level(fs.Hours)
	pick := func(m map[int64]float64, t time.Time) *float64 {
		if v, ok := m[t.UnixMicro()]; ok {
			return &v
		}
		return nil
	}
	resetBetween := func(rs []time.Time, from, to time.Time) bool {
		for _, t := range rs {
			if t.After(from) && !t.After(to) {
				return true
			}
		}
		return false
	}
	var pts []readings.FuelPoint
	for _, x := range tank {
		if x.Voided || x.Num == nil {
			continue
		}
		pts = append(pts, readings.FuelPoint{Key: x.ID, At: x.MeasuredAt, Liters: *x.Num, Km: pick(km, x.MeasuredAt), Hours: pick(hours, x.MeasuredAt)})
	}
	sort.SliceStable(pts, func(i, j int) bool { return pts[i].At.Before(pts[j].At) })
	for i := 1; i < len(pts); i++ {
		pts[i].KmReset = resetBetween(kmResets, pts[i-1].At, pts[i].At)
		pts[i].HoursReset = resetBetween(hourResets, pts[i-1].At, pts[i].At)
	}
	return readings.FuelRates(pts)
}

// renderInfraReadingsFuel: wie renderInfraReadings, dazu Rückfrage und Eingaben des Tank-Formulars.
func (h *Handler) renderInfraReadingsFuel(w http.ResponseWriter, r *http.Request, infraID, msg, errText string, confirm *fuelConfirm, draft *fuelDraft) {
	d, err := h.loadInfraReadings(r, infraID)
	if err != nil {
		componentLog("anlagenwerte").Error().Err(err).Msg("messwerte laden")
		http.Error(w, "Die Messwerte konnten nicht geladen werden.", http.StatusInternalServerError)
		return
	}
	d.Message, d.Error, d.FuelConfirm = msg, errText, confirm
	if draft != nil {
		d.Fuel.fill(*draft)
	}
	w.Header().Set("Cache-Control", "no-store")
	h.renderFragment(w, "infra-readings", d)
}

// InfraFuelSaveWeb: POST /infrastructure/{id}/fuel – eine Tankung eintragen.
func (h *Handler) InfraFuelSaveWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !h.maySeeReadings(r, id) || !h.mayEnterReadings(r, id) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	in := fuelInputOf(r)
	liters, ask, err := h.saveFuel(r.Context(), id, getUser(r).ID, in, nil)
	switch {
	case ask != nil:
		h.renderInfraReadingsFuel(w, r, id, "", "", ask, &in.fuelDraft)
	case err != nil:
		h.renderInfraReadingsFuel(w, r, id, "", readingErrText(err), nil, &in.fuelDraft)
	default:
		h.renderInfraReadingsFuel(w, r, id, "Tankung gespeichert: "+readings.Format(liters)+" l.", "", nil, nil)
	}
}
