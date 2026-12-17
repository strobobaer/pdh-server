package web

// Tanken am Fahrzeug (Fuhrpark): ein Formular im Reiter „Messwerte“ der Anlage trägt getankte Liter
// und – wenn gewünscht – Kilometerstand und Betriebsstunden in EINER Transaktion ein. Es nutzt dieselben
// Regeln wie die Handeingabe (readings.Write: Zähler nicht rückwärts, Anstieg über dem Höchstwert fragt
// nach). Der Verbrauch seit der letzten Tankung ist nur eine Anzeige. Rechenkern: internal/core/readings/fuel.go.

import (
	"context"
	"errors"
	"net/http"
	"strings"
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
	Lower                             bool
	ResetKm, ResetHours               bool
	Which                             string // "km" oder "hours": welcher Zähler zurückfragt
}

// fuelDraft: Eingaben des Formulars (nach einem Fehler wieder anzeigen).
type fuelDraft struct{ Liters, Km, Hours, At, Note string }

// fuelRates: Verbrauch je Tankung (Kennung des Eintrags → Verbrauch). Fehlende Zähler ergeben nichts.
func (h *Handler) fuelRates(ctx context.Context, infraID string, fs readings.FuelSet, tank []readings.Reading) map[string]readings.FuelRate {
	level := func(c *readings.Config) map[int64]float64 {
		m := map[int64]float64{}
		if c == nil {
			return m
		}
		rs, err := readings.History(ctx, h.db, infraID, c.FieldID, 500)
		if err != nil {
			componentLog("anlagenwerte").Error().Err(err).Msg("tanken: zählerstände laden")
			return m
		}
		for _, x := range rs {
			if !x.Voided && x.Num != nil {
				if _, ok := m[x.MeasuredAt.UnixMicro()]; !ok { // der jüngste Eintrag zu diesem Zeitpunkt
					m[x.MeasuredAt.UnixMicro()] = *x.Num
				}
			}
		}
		return m
	}
	km, hours := level(fs.Km), level(fs.Hours)
	pick := func(m map[int64]float64, t time.Time) *float64 {
		if v, ok := m[t.UnixMicro()]; ok {
			return &v
		}
		return nil
	}
	var pts []readings.FuelPoint
	for _, x := range tank {
		if x.Voided || x.Num == nil {
			continue
		}
		pts = append(pts, readings.FuelPoint{Key: x.ID, At: x.MeasuredAt, Liters: *x.Num, Km: pick(km, x.MeasuredAt), Hours: pick(hours, x.MeasuredAt)})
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
	if d.Fuel != nil && draft != nil {
		d.Fuel.Liters, d.Fuel.Km, d.Fuel.Hours, d.Fuel.At, d.Fuel.Note = draft.Liters, draft.Km, draft.Hours, draft.At, draft.Note
		d.Fuel.Open = true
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
	ctx := r.Context()
	draft := &fuelDraft{Liters: strings.TrimSpace(r.FormValue("liters")), Km: strings.TrimSpace(r.FormValue("km")),
		Hours: strings.TrimSpace(r.FormValue("hours")), At: r.FormValue("at"), Note: strings.TrimSpace(r.FormValue("note"))}
	fail := func(text string) { h.renderInfraReadingsFuel(w, r, id, "", text, nil, draft) }

	cfgs, err := readings.Configs(ctx, h.db, id, false)
	if err != nil {
		componentLog("anlagenwerte").Error().Err(err).Msg("tanken: messgrößen laden")
		fail("Speichern fehlgeschlagen.")
		return
	}
	fs := readings.FuelOf(cfgs)
	if !fs.Tankable() {
		fail("Diese Anlage hat keine Messgröße „" + readings.FuelFieldTank + "“.")
		return
	}
	liters, ok := readings.ParseNumber(draft.Liters)
	if draft.Liters == "" || !ok || liters <= 0 {
		fail("Bitte die getankten Liter eintragen (größer als 0).")
		return
	}
	if len([]rune(draft.Note)) > 500 {
		fail("Der Vermerk darf höchstens 500 Zeichen haben.")
		return
	}
	at := time.Now()
	if draft.At != "" {
		t, err := time.ParseInLocation("2006-01-02T15:04", draft.At, time.Local)
		if err != nil || t.After(time.Now().Add(5*time.Minute)) {
			fail("Der Zeitpunkt ist ungültig oder liegt in der Zukunft.")
			return
		}
		if time.Since(t) > time.Minute { // „jetzt“ nicht auf die Minute abschneiden
			at = t
		}
	}
	by := getUser(r).ID
	confirmRise := r.FormValue("confirm") == "1"
	resetKm, resetHours := r.FormValue("reset_km") == "1", r.FormValue("reset_hours") == "1"

	type part struct {
		cfg   *readings.Config
		value string
		reset bool
		label string // für die Rückfrage: welcher Zähler
	}
	var parts []part
	for _, p := range []struct {
		cfg    *readings.Config
		value  string
		reset  bool
		absent string
	}{{fs.Km, draft.Km, resetKm, readings.FuelFieldKm}, {fs.Hours, draft.Hours, resetHours, readings.FuelFieldHours}} {
		if p.value == "" {
			continue
		}
		if p.cfg == nil {
			fail("Diese Anlage hat keine Messgröße „" + p.absent + "“.")
			return
		}
		parts = append(parts, part{cfg: p.cfg, value: p.value, reset: p.reset, label: p.absent})
	}
	parts = append(parts, part{cfg: fs.Tank, value: draft.Liters})

	tx, err := h.db.Begin(ctx)
	if err != nil {
		componentLog("anlagenwerte").Error().Err(err).Msg("tanken: transaktion")
		fail("Speichern fehlgeschlagen.")
		return
	}
	defer tx.Rollback(ctx)
	var ids []string
	for _, p := range parts {
		cfg := *p.cfg
		rid, err := readings.Write(ctx, tx, readings.Entry{InfraID: id, FieldID: cfg.FieldID, Value: p.value, MeasuredAt: at, By: by,
			Source: "manual", Note: draft.Note, Reset: p.reset, ConfirmRise: confirmRise, Config: &cfg})
		var le *readings.LowerError
		var re *readings.RiseError
		switch {
		case errors.As(err, &le), errors.As(err, &re):
			// alles verwerfen (Transaktion wird zurückgerollt) und nachfragen
			c := &fuelConfirm{Liters: draft.Liters, Km: draft.Km, Hours: draft.Hours, At: draft.At, Note: draft.Note, Text: err.Error(),
				Lower: errors.As(err, &le), ResetKm: resetKm, ResetHours: resetHours}
			if p.cfg == fs.Hours { // welcher Zähler zurückfragt
				c.Which = "hours"
			} else {
				c.Which = "km"
			}
			h.renderInfraReadingsFuel(w, r, id, "", "", c, draft)
			return
		case err != nil:
			fail(readingErrText(err))
			return
		}
		if rid != "" {
			ids = append(ids, rid)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		componentLog("anlagenwerte").Error().Err(err).Msg("tanken: speichern")
		fail("Speichern fehlgeschlagen.")
		return
	}
	bg := context.WithoutCancel(ctx)
	for _, rid := range ids {
		h.afterReading(bg, rid, by)
	}
	h.renderInfraReadingsFuel(w, r, id, "Tankung gespeichert: "+readings.Format(liters)+" l.", "", nil, nil)
}
