package sysload

import (
	"math"
	"time"
)

// Rule: Warngrenze eines Werts.
type Rule struct {
	Key     string  `json:"key"` // cpu | mem | disk | db | temp
	Warn    float64 `json:"warn"`
	Crit    float64 `json:"crit"`
	Minutes int     `json:"minutes"` // so lange muss Rot anhalten
	Margin  float64 `json:"margin"`  // so weit unter Rot gilt Entwarnung
	On      bool    `json:"on"`
}

// DefaultRules: Vorgaben laut Entwurf 26.12.2026.
func DefaultRules() []Rule {
	return []Rule{
		{Key: "disk", Warn: 80, Crit: 90, Minutes: 0, Margin: 2, On: true},
		{Key: "mem", Warn: 85, Crit: 95, Minutes: 10, Margin: 5, On: true},
		{Key: "cpu", Warn: 80, Crit: 95, Minutes: 15, Margin: 5, On: true},
		{Key: "db", Warn: 70, Crit: 90, Minutes: 0, Margin: 5, On: true},
		{Key: "temp", Warn: 75, Crit: 85, Minutes: 5, Margin: 5, On: true},
	}
}

// Level: ok | warn | crit (Ampel der Jetzt-Werte, ohne Mindestdauer).
func (r Rule) Level(v float64) string {
	switch {
	case v >= r.Crit:
		return "crit"
	case v >= r.Warn:
		return "warn"
	}
	return "ok"
}

// AlertState: Stand einer Warnung über Läufe und Neustarts hinweg.
type AlertState struct {
	RedSince time.Time // seit wann ununterbrochen Rot
	OkSince  time.Time // seit wann ruhig (nur solange gemeldet)
	LastSeen time.Time
	Active   bool // gemeldet, Entwarnung steht aus
}

// AlertEvent: was zu melden ist.
type AlertEvent int

const (
	AlertNone AlertEvent = iota
	AlertRaise
	AlertClear
)

const (
	alertGap   = 5 * time.Minute // längere Messlücke: Dauer beginnt neu
	alertClear = 5 * time.Minute // so lange ruhig bis zur Entwarnung
)

// StepAlert: ein Messwert. Gemeldet wird einmal bei Rot und einmal bei Entwarnung.
func StepAlert(st AlertState, r Rule, v float64, now time.Time) (AlertState, AlertEvent) {
	if !st.LastSeen.IsZero() && now.Sub(st.LastSeen) > alertGap {
		st.RedSince, st.OkSince = time.Time{}, time.Time{}
	}
	st.LastSeen = now
	if !st.Active {
		if v < r.Crit {
			st.RedSince = time.Time{}
			return st, AlertNone
		}
		if st.RedSince.IsZero() {
			st.RedSince = now
		}
		if now.Sub(st.RedSince) < time.Duration(r.Minutes)*time.Minute {
			return st, AlertNone
		}
		st.Active, st.OkSince = true, time.Time{}
		return st, AlertRaise
	}
	if v >= r.Crit-r.Margin {
		st.OkSince = time.Time{}
		return st, AlertNone
	}
	if st.OkSince.IsZero() {
		st.OkSince = now
	}
	if now.Sub(st.OkSince) < alertClear {
		return st, AlertNone
	}
	return AlertState{LastSeen: now}, AlertClear
}

// Point: ein Verlaufswert.
type Point struct {
	At    time.Time
	Value float64
}

// WeeksToFull: in wie vielen Wochen erreicht die Reihe limit? Nur bei mindestens 14 Tagen
// Verlauf und klarem, gleichmäßigem Anstieg; nicht weiter als zwei Jahre voraus.
func WeeksToFull(p []Point, limit float64) (float64, bool) {
	if len(p) < 48 || p[len(p)-1].At.Sub(p[0].At) < 14*24*time.Hour {
		return 0, false
	}
	var mx, my float64
	x := func(i int) float64 { return p[i].At.Sub(p[0].At).Hours() / (7 * 24) }
	for i := range p {
		mx += x(i)
		my += p[i].Value
	}
	mx, my = mx/float64(len(p)), my/float64(len(p))
	var sxy, sxx, syy float64
	for i := range p {
		dx, dy := x(i)-mx, p[i].Value-my
		sxy, sxx, syy = sxy+dx*dy, sxx+dx*dx, syy+dy*dy
	}
	if sxx == 0 || syy == 0 || sxy <= 0 || sxy*sxy/(sxx*syy) < 0.6 {
		return 0, false
	}
	w := (limit - p[len(p)-1].Value) / (sxy / sxx)
	if w < 0 || w > 104 || math.IsNaN(w) {
		return 0, false
	}
	return w, true
}
