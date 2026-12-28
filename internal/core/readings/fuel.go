package readings

// Tanken am Fahrzeug: Namen der mitgelieferten Messgrößen und die Verbrauchsrechnung.
// Der Verbrauch ist nur eine Anzeige (kein Alarm) und gilt unter der Annahme, dass bei jeder
// Tankung vollgetankt wurde.

import (
	"sort"
	"strings"
	"time"
)

// Namen der Messgrößen im Feldsatz „Fahrzeug“ (Migration 358).
const (
	FuelFieldTank  = "Tankmenge"
	FuelFieldKm    = "Kilometerstand"
	FuelFieldHours = "Betriebsstunden"
)

// FuelSet: die Messgrößen einer Anlage, die zum Tanken gehören (nil = gibt es dort nicht oder abgeschaltet).
type FuelSet struct {
	Tank, Km, Hours *Config
}

// FuelOf sucht Tankmenge, Kilometerstand und Betriebsstunden unter den Messgrößen einer Anlage.
// Es zählen nur aktive Zahlenfelder mit der passenden Art: Tankmenge als „Verbrauch“, Kilometerstand und
// Betriebsstunden als „Zähler“ (ein Füllstand „Tankmenge“ der Art Messwert wird nie zum Tanken).
// Gibt es mehrere gleichnamige Felder, gilt für Kilometerstand und Betriebsstunden das aus dem Feldsatz
// der Tankmenge; bleiben danach mehrere, das mit der kleinsten Kennung (stabil, nie vom Zufall abhängig).
func FuelOf(cfgs []Config) FuelSet {
	if s := CountersOf(cfgs); s.Tank != nil {
		return s
	}
	return FuelSet{}
}

// CountersOf wie FuelOf, aber auch an Geräten ohne Tankmenge (Betriebsstunden und Kilometer im Export „Fuhrpark“).
func CountersOf(cfgs []Config) FuelSet {
	pick := func(name, kind, set string) *Config {
		var best *Config
		for i := range cfgs {
			c := &cfgs[i]
			if !c.Active || !c.Numeric() || c.Kind != kind || !strings.EqualFold(c.Name, name) {
				continue
			}
			if set != "" && c.SetName != set {
				continue
			}
			if best == nil || c.FieldID < best.FieldID {
				best = c
			}
		}
		return best
	}
	var s FuelSet
	s.Tank = pick(FuelFieldTank, KindConsumption, "")
	sets := []string{""}
	if s.Tank != nil { // erst derselbe Feldsatz, dann überall
		sets = []string{s.Tank.SetName, ""}
	}
	for _, set := range sets {
		if s.Km == nil {
			s.Km = pick(FuelFieldKm, KindCounter, set)
		}
		if s.Hours == nil {
			s.Hours = pick(FuelFieldHours, KindCounter, set)
		}
	}
	return s
}

// Tankable: Die Anlage kann getankt werden (hat die Messgröße Tankmenge).
func (s FuelSet) Tankable() bool { return s.Tank != nil }

// FuelPoint: eine Tankung mit den Zählerständen, die zur selben Zeit eingetragen wurden (nil = keiner).
type FuelPoint struct {
	Key       string // beliebige Kennung der Tankung (zum Zuordnen des Ergebnisses)
	At        time.Time
	Liters    float64
	Km, Hours *float64
	// KmReset/HoursReset: Zwischen der vorigen und dieser Tankung wurde der Zähler getauscht oder
	// zurückgesetzt – dann sind die Stände nicht vergleichbar und es gibt keinen Verbrauch.
	KmReset, HoursReset bool
}

// Mindeststrecke, ab der ein Verbrauch angezeigt wird (kürzere Wege ergeben sinnlose Werte).
const (
	minFuelKm    = 1.0
	minFuelHours = 0.1
)

// FuelRate: Verbrauch seit der vorigen Tankung.
type FuelRate struct {
	Per100Km, PerHour float64
	HasKm, HasHours   bool
}

// Any: mindestens ein Verbrauchswert vorhanden.
func (r FuelRate) Any() bool { return r.HasKm || r.HasHours }

// Rate: Liter je Einheit der Zählerdifferenz. ok = false, wenn ein Stand fehlt, die Differenz nicht
// größer als null ist oder die Menge nicht größer als null ist.
func Rate(liters float64, prev, cur *float64) (float64, bool) {
	if prev == nil || cur == nil || liters <= 0 {
		return 0, false
	}
	d := *cur - *prev
	if d <= 0 {
		return 0, false
	}
	return liters / d, true
}

// FuelRates rechnet den Verbrauch je Tankung: Liter dieser Tankung durch den Zuwachs der Zähler seit
// der unmittelbar vorigen Tankung (nur wenn dort ein Stand eingetragen ist – sonst fehlt eine Tankung
// dazwischen und die Rechnung wäre falsch). Die Eingabe darf in beliebiger Reihenfolge sein; das
// Ergebnis steht unter der Kennung der Tankung.
func FuelRates(points []FuelPoint) map[string]FuelRate {
	ps := append([]FuelPoint(nil), points...)
	sort.SliceStable(ps, func(i, j int) bool { return ps[i].At.Before(ps[j].At) })
	out := map[string]FuelRate{}
	for i := 1; i < len(ps); i++ {
		var r FuelRate
		if v, ok := Rate(ps[i].Liters, ps[i-1].Km, ps[i].Km); ok && !ps[i].KmReset && *ps[i].Km-*ps[i-1].Km >= minFuelKm {
			r.Per100Km, r.HasKm = v*100, true
		}
		if v, ok := Rate(ps[i].Liters, ps[i-1].Hours, ps[i].Hours); ok && !ps[i].HoursReset && *ps[i].Hours-*ps[i-1].Hours >= minFuelHours {
			r.PerHour, r.HasHours = v, true
		}
		if r.Any() {
			out[ps[i].Key] = r
		}
	}
	return out
}

// Text: „8,4 l/100 km“, „3,2 l/h“ oder beides, leer ohne Wert.
func (r FuelRate) Text() string {
	var parts []string
	if r.HasKm {
		parts = append(parts, Format(round1(r.Per100Km))+" l/100 km")
	}
	if r.HasHours {
		parts = append(parts, Format(round1(r.PerHour))+" l/h")
	}
	return strings.Join(parts, " · ")
}

func round1(v float64) float64 {
	return float64(int64(v*10+0.5)) / 10
}
