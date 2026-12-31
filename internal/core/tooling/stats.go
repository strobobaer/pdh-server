package tooling

import (
	"cmp"
	"maps"
	"math"
	"math/big"
	"slices"
	"strconv"
	"time"
)

// Auswertungen (Paket 6, Entwurf Abschnitt 13). Reine Rechnung ohne Datenbank: Der Aufrufer lädt, was die Person sehen darf, und
// beschriftet das Ergebnis. Grundregeln:
//   - Ein Einsatz zählt in dem Zeitraum, in dem er endete. Schärfungen, Schärfzeit und Ausmusterungen zählen am Tag des Ergebnisses.
//   - Es zählen nur Endstände. Was fehlt, wird gezählt und genannt, nie geschätzt.
//   - Jede Zeile gilt für eine Art in einer Ausführung: Kopf, Satz und Messer werden nie zusammengezählt, Einheiten ebenso wenig.

// StatFew: Unter so vielen Einsätzen, Schärfungen oder Werkzeugen steht „wenige Daten“.
const StatFew = 5

// StatParts: Ausführung „Kleinteile als Menge“ (neben build der Werkzeuge).
const StatParts = "parts"

// StatItem: ein Werkzeug oder Kleinteil.
type StatItem struct {
	ID, Kind, Form   string // Form: build des Werkzeugs oder StatParts
	Price            *float64
	StartSharpenings int
	Start            map[string]float64 // Anfangsstand je Einheit
	CostSeen         bool               // Die Person darf eingetragene Beträge und den Kaufpreis sehen
	LaborSeen        bool               // zusammen mit CostSeen: auch die Arbeitszeit in Euro und alles, was sie enthält
	Maker, Model     string             // für GroupOf
}

// StatUse: ein Einsatz; End leer = läuft noch.
type StatUse struct {
	Item, Infra, Place string
	Inside             bool // Messer im Kopf: eigener Einsatz, aber kein eigener Wechsel
	Start              time.Time
	End                *time.Time
	Unplanned          bool
	Reason             string
	Values             map[string]float64 // nur Endstände
	Hidden             bool               // an einer Anlage, die die Person nicht sieht
}

// StatEvent: Ergebnis beim Schärfen, Ausmusterung, Messertausch oder ein anderer Schritt mit Kosten.
type StatEvent struct {
	Item, Action string // sharpened, back_blunt, retire, knives, sonst nur Kosten
	At           time.Time
	External     bool
	Reason       string
	Cost         *float64
	Swap         bool   // knives: alte Messer heraus und neue hinein
	Infra, Place string // nur Kleinteile; bei Werkzeugen zählt der letzte Einsatz davor

	Order   bool     // Ergebnis eines Schärfauftrags oder einer Sendung
	Days    *int     // Kalendertage vom Versand bzw. Anlegen bis zum Ergebnis
	Timed   bool     // Auf den Auftrag ist Zeit gebucht
	Minutes int      // Anteil dieses Werkzeugs
	Labor   *big.Rat // Euro, genau (nil = 0): Gerundet wird erst die Summe
	Unrated int      // Minuten des Auftrags ohne Stundensatz
}

// StatsIn: Uses und Events enthalten alles zu den Werkzeugen, nicht nur den Zeitraum – Standzeit und Lebensdauer brauchen den ganzen Verlauf.
type StatsIn struct {
	From, To time.Time // To gehört nicht mehr dazu
	Items    []StatItem
	Uses     []StatUse
	Events   []StatEvent
	Units    map[string][]string                    // Einheiten je Art
	GroupOf  func(it StatItem, infra string) string // Gruppe; infra ist bei verborgenen Anlagen StatHidden
	Match    func(infra, place string) bool         // Filter nach Anlage oder Einsatzstelle; nil = alle
}

// StatHidden: Anlage, die die Person nicht sieht.
const StatHidden = "-"

// StatSum: Summe mit Grundlage.
type StatSum struct {
	Sum        float64
	N, Missing int
}

// StatList: einzelne Werte für Durchschnitt und Median.
type StatList struct {
	Values  []float64
	Missing int
	Uses    int // Einsätze hinter den Werten
}

func (l StatList) N() int { return len(l.Values) }

func (l StatList) Mean() float64 {
	if len(l.Values) == 0 {
		return 0
	}
	s := 0.0
	for _, v := range l.Values {
		s += v
	}
	return s / float64(len(l.Values))
}

func (l StatList) Median() float64 {
	n := len(l.Values)
	if n == 0 {
		return 0
	}
	v := slices.Sorted(slices.Values(l.Values))
	if n%2 == 1 {
		return v[n/2]
	}
	return (v[n/2-1] + v[n/2]) / 2
}

// StatRatio: Kosten je Einheit = Summe der Kosten geteilt durch Summe der Laufleistung.
type StatRatio struct {
	Cost, Run   float64
	Tools, Uses int
	Missing     int // Werkzeuge mit Preis, bei denen etwas anderes fehlt
	NoTime      int // Schärfungen im Haus ohne gebuchte Zeit: mit 0 gerechnet
}

func (r StatRatio) Per() float64 {
	if r.Run <= 0 {
		return 0
	}
	return r.Cost / r.Run
}

// StatCost: Schärfkosten.
type StatCost struct {
	External, Labor float64 // auf Cent; Labor erst nach der genauen Summe gerundet
	N               int     // Ergebnisse, deren Kosten vollständig bekannt sind
	NoAmount        int     // auswärts geschärft, Betrag fehlt
	NoRate          int     // im Haus geschärft, Stundensatz fehlt
	NoTime          int     // im Haus geschärft, keine Zeit gebucht: kostet laut PDH nichts
	Hidden          int     // Kosten darf die Person nicht sehen
	Unvalued        int     // nur in Amounts: im Haus geschärft mit gebuchter Zeit, die hier keinen Wert bekommt
}

// StatRow: eine Art in einer Ausführung innerhalb einer Gruppe.
type StatRow struct {
	Group, Kind, Form string

	Uses               int // beendete Einsätze
	Run                map[string]*StatSum
	Planned, Unplanned int
	Swaps              int            // Messertausche am Kopf
	Reasons            map[string]int // Gründe außerplanmäßiger Wechsel

	Stand                                  map[string]*StatList // Standzeit je Schärfung
	SharpInt, SharpExt, BluntInt, BluntExt int
	Time                                   StatSum // Minuten; Missing = Ergebnisse im Haus ohne gebuchte Zeit
	TurnInt, TurnExt                       StatList
	Cost                                   StatCost
	Amounts                                StatCost // Werkzeuge ohne LaborSeen: nur eingetragene Beträge, nie Arbeitszeit oder ein Hinweis auf den Satz

	RetireInt, RetireExt int
	RetireReasons        map[string][2]int // intern, extern
	Life                 map[string]*StatList
	LifeSharp            StatList
	Per                  map[string]*StatRatio
	NoPrice              int // ausgemusterte ohne Kaufpreis
	PriceHidden          int // ausgemusterte, deren Kosten die Person nicht sehen darf; ob ein Preis da ist, bleibt offen
	PerHidden            int // ausgemusterte ohne LaborSeen: Kosten je Einheit enthalten Arbeitszeit
}

// Changes: Ausbauten im Zeitraum.
func (r StatRow) Changes() int { return r.Planned + r.Unplanned }

// Share: Anteil außerplanmäßig in Prozent.
func (r StatRow) Share() float64 {
	if r.Changes() == 0 {
		return 0
	}
	return float64(r.Unplanned) / float64(r.Changes()) * 100
}

// StatsOut: Hidden = mindestens ein Einsatz oder Schritt zählt nicht mit, weil die Person seine Anlage nicht sieht (gleich in welchem
// Zeitraum). NoPlant = Ergebnisse im Zeitraum, die zu keiner Anlage gehören und deshalb beim Filter nach Anlage fehlen.
type StatsOut struct {
	Rows    []*StatRow
	Hidden  bool
	NoPlant int
}

func (r *StatRow) empty() bool {
	return r.Uses == 0 && r.Changes() == 0 && r.Swaps == 0 && len(r.Stand) == 0 && r.SharpInt+r.SharpExt+r.BluntInt+r.BluntExt == 0 &&
		r.RetireInt+r.RetireExt == 0 && r.Cost == StatCost{} && r.Amounts == StatCost{} && r.Time.N == 0
}

// Stats rechnet die Kennzahlen des Abschnitts 13.
func Stats(in StatsIn) StatsOut {
	s := &statsRun{StatsIn: in, rows: map[[3]string]*StatRow{}, items: map[string]StatItem{}, uses: map[string][]StatUse{}, events: map[string][]StatEvent{}, exact: map[any]*big.Rat{}}
	for _, it := range in.Items {
		s.items[it.ID] = it
	}
	for _, u := range in.Uses {
		if u.Hidden {
			u.Infra, u.Place, s.out.Hidden = StatHidden, "", true
		}
		s.uses[u.Item] = append(s.uses[u.Item], u)
	}
	for _, e := range in.Events {
		s.out.Hidden = s.out.Hidden || e.Infra == StatHidden
		s.events[e.Item] = append(s.events[e.Item], e)
	}
	for _, it := range in.Items {
		slices.SortStableFunc(s.uses[it.ID], func(a, b StatUse) int { return a.Start.Compare(b.Start) })
		slices.SortStableFunc(s.events[it.ID], func(a, b StatEvent) int { return a.At.Compare(b.At) })
		s.useRows(it)
		s.eventRows(it)
		if it.Form != StatParts { // ein einzelnes Stück gibt es bei Mengen nicht
			s.standRows(it)
			s.lifeRows(it)
		}
	}
	for _, r := range s.rows {
		if !r.empty() {
			s.out.Rows = append(s.out.Rows, r)
		}
	}
	slices.SortFunc(s.out.Rows, func(a, b *StatRow) int {
		return cmp.Or(cmp.Compare(a.Group, b.Group), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Form, b.Form))
	})
	return s.out
}

type statsRun struct {
	StatsIn
	rows   map[[3]string]*StatRow
	items  map[string]StatItem
	uses   map[string][]StatUse
	events map[string][]StatEvent
	out    StatsOut
	exact  map[any]*big.Rat // genaue Summen zu *StatCost (Arbeitszeit) und *StatRatio (Kosten)
}

func (s *statsRun) in(t time.Time) bool { return !t.Before(s.From) && t.Before(s.To) }

// row: die Zeile zu Werkzeug und Ort; nil = der Filter schließt den Ort aus.
func (s *statsRun) row(it StatItem, infra, place string) *StatRow {
	if s.Match != nil && !s.Match(infra, place) {
		return nil
	}
	key := [3]string{s.GroupOf(it, infra), it.Kind, it.Form}
	r := s.rows[key]
	if r == nil {
		r = &StatRow{Group: key[0], Kind: key[1], Form: key[2], Run: map[string]*StatSum{}, Reasons: map[string]int{}, Stand: map[string]*StatList{},
			RetireReasons: map[string][2]int{}, Life: map[string]*StatList{}, Per: map[string]*StatRatio{}}
		s.rows[key] = r
	}
	return r
}

// unitsOf: Einheiten der Art und jede, zu der es hier einen Wert gibt (sie kann der Art inzwischen fehlen).
func (s *statsRun) unitsOf(kind string, more ...map[string]float64) []string {
	set := map[string]bool{}
	for _, u := range s.Units[kind] {
		set[u] = true
	}
	for _, m := range more {
		for u := range m {
			set[u] = true
		}
	}
	return slices.Sorted(maps.Keys(set))
}

func statEntry[T any](m map[string]*T, k string) *T {
	v := m[k]
	if v == nil {
		v = new(T)
		m[k] = v
	}
	return v
}

func (s *statsRun) useRows(it StatItem) {
	for _, u := range s.uses[it.ID] {
		if u.Hidden || u.End == nil || !s.in(*u.End) {
			continue
		}
		r := s.row(it, u.Infra, u.Place)
		if r == nil {
			continue
		}
		r.Uses++
		for _, unit := range s.unitsOf(it.Kind, u.Values) {
			sum := statEntry(r.Run, unit)
			if v, ok := u.Values[unit]; ok {
				sum.Sum, sum.N = round3(sum.Sum+v), sum.N+1
			} else {
				sum.Missing++
			}
		}
		switch {
		case u.Inside:
		case u.Unplanned:
			r.Unplanned++
			r.Reasons[u.Reason]++
		default:
			r.Planned++
		}
	}
}

// at: wo das Werkzeug zu diesem Zeitpunkt zuletzt im Einsatz war.
func (s *statsRun) at(item string, t time.Time) (infra, place string) {
	for _, u := range s.uses[item] {
		if u.Start.After(t) {
			break
		}
		infra, place = u.Infra, u.Place
	}
	return infra, place
}

func (s *statsRun) eventAt(it StatItem, e StatEvent) (infra, place string) {
	if it.Form == StatParts {
		return e.Infra, e.Place
	}
	return s.at(it.ID, e.At)
}

// eventRow: nil auch bei einer Anlage, die die Person nicht sieht – wie bei Einsätzen zählt dort nichts.
func (s *statsRun) eventRow(it StatItem, e StatEvent) *StatRow {
	infra, place := s.eventAt(it, e)
	if infra == StatHidden {
		return nil
	}
	return s.row(it, infra, place)
}

// missingAmount: auswärts geschärft (oder als Ergebnis eines Schärfauftrags ausgemustert), aber kein Betrag.
func (e StatEvent) missingAmount() bool { return e.External && e.Cost == nil && e.result() }

// result: Ergebnis beim Schärfen. Nur dessen Beträge sind Schärfkosten, der Preis neuer Messer oder einer Entsorgung nicht. Ein Ausmustern
// zählt deshalb nur als Ergebnis eines Schärfauftrags; „auswärts“ allein sagt nicht, wofür der Betrag war.
func (e StatEvent) result() bool {
	return SharpCost(e.Action, e.Order)
}

func (s *statsRun) eventRows(it StatItem) {
	for _, e := range s.events[it.ID] {
		if !s.in(e.At) {
			continue
		}
		r := s.eventRow(it, e)
		if r == nil {
			if infra, _ := s.eventAt(it, e); infra == "" && (e.result() || e.Action == "retire") {
				s.out.NoPlant++
			}
			continue
		}
		switch e.Action {
		case "sharpened":
			if e.External {
				r.SharpExt++
			} else {
				r.SharpInt++
			}
		case "back_blunt":
			if e.External {
				r.BluntExt++
			} else {
				r.BluntInt++
			}
		case "retire":
			n := r.RetireReasons[e.Reason]
			if e.External {
				r.RetireExt++
				n[1]++
			} else {
				r.RetireInt++
				n[0]++
			}
			r.RetireReasons[e.Reason] = n
		case "knives":
			if e.Swap {
				r.Swaps++
			}
		}
		if e.Order && e.result() {
			if e.Days != nil {
				l := &r.TurnInt
				if e.External {
					l = &r.TurnExt
				}
				l.Values = append(l.Values, float64(*e.Days))
			}
			if !e.External {
				if e.Timed {
					r.Time.Sum, r.Time.N = r.Time.Sum+float64(e.Minutes), r.Time.N+1
				} else {
					r.Time.Missing++
				}
			}
		}
		if it.CostSeen && !it.LaborSeen {
			r.Amounts.addAmount(e)
		} else {
			s.addCost(&r.Cost, it, e)
		}
	}
}

func (s *statsRun) addCost(c *StatCost, it StatItem, e StatEvent) {
	if !e.result() {
		return
	}
	if !it.CostSeen {
		c.Hidden++
		return
	}
	if e.Cost != nil {
		c.External = statCents(c.External + *e.Cost)
	}
	if e.Labor != nil {
		c.Labor, _ = strconv.ParseFloat(s.add(c, e.Labor).FloatString(2), 64)
	}
	switch {
	case e.missingAmount():
		c.NoAmount++
	case e.Unrated > 0:
		c.NoRate++
	case !e.External && !e.Timed && e.Cost == nil:
		c.NoTime++
	default:
		c.N++
	}
}

// addAmount: wie addCost, aber ohne Arbeitszeit. „Satz fehlt“ gehört auch nicht hierher.
func (c *StatCost) addAmount(e StatEvent) {
	if !e.result() {
		return
	}
	if e.Cost != nil {
		c.External = statCents(c.External + *e.Cost)
		c.N++
	}
	switch {
	case e.missingAmount():
		c.NoAmount++
	case e.Timed:
		c.Unvalued++
	case !e.External && e.Cost == nil:
		c.NoTime++
	}
}

func statCents(v float64) float64 { return math.Round(v*100) / 100 }

// statRat: der Betrag, wie er dasteht (12.5 = 25/2), ohne die Reste der Gleitkommazahl.
func statRat(v float64) *big.Rat {
	r, ok := new(big.Rat).SetString(strconv.FormatFloat(v, 'f', -1, 64))
	if !ok {
		return new(big.Rat)
	}
	return r
}

// add zählt genau zur Summe von to dazu.
func (s *statsRun) add(to any, vals ...*big.Rat) *big.Rat {
	sum := s.exact[to]
	if sum == nil {
		sum = new(big.Rat)
		s.exact[to] = sum
	}
	for _, v := range vals {
		sum.Add(sum, v)
	}
	return sum
}

// statTotal: Laufleistung der Einsätze in einer Einheit; ok = false, sobald ein Wert fehlt oder ein Einsatz noch läuft.
func statTotal(uses []StatUse, unit string) (sum float64, ok bool) {
	for _, u := range uses {
		v, has := u.Values[unit]
		if !has || u.End == nil {
			return 0, false
		}
		sum += v
	}
	return round3(sum), true
}

func unitValues(uses []StatUse) []map[string]float64 {
	out := make([]map[string]float64, len(uses))
	for i, u := range uses {
		out[i] = u.Values
	}
	return out
}

// standRows: Laufleistung zwischen zwei gebuchten Schärfungen. Ein Einsatz gehört zu der Schärfung, nach der er begann (wie sinceSharp).
func (s *statsRun) standRows(it StatItem) {
	var prev *StatEvent
	for i, e := range s.events[it.ID] {
		if e.Action != "sharpened" {
			continue
		}
		last := prev
		prev = &s.events[it.ID][i]
		if last == nil || !s.in(e.At) {
			continue
		}
		var uses []StatUse
		for _, u := range s.uses[it.ID] {
			if !u.Start.Before(last.At) && u.Start.Before(e.At) {
				uses = append(uses, u)
			}
		}
		r := s.eventRow(it, e)
		if r == nil || len(uses) == 0 { // ohne Einsatz dazwischen gibt es keine Standzeit
			continue
		}
		for _, unit := range s.unitsOf(it.Kind, unitValues(uses)...) {
			l := statEntry(r.Stand, unit)
			if v, ok := statTotal(uses, unit); ok {
				l.Values, l.Uses = append(l.Values, v), l.Uses+len(uses)
			} else {
				l.Missing++
			}
		}
	}
}

// lifeRows: Lebensdauer und Kosten je Einheit; nur Werkzeuge, die im Zeitraum ausgemustert wurden und je im Einsatz waren.
func (s *statsRun) lifeRows(it StatItem) {
	events := s.events[it.ID]
	i := slices.IndexFunc(events, func(e StatEvent) bool { return e.Action == "retire" })
	if i < 0 || !s.in(events[i].At) {
		return
	}
	uses := s.uses[it.ID]
	if len(uses) == 0 && len(it.Start) == 0 {
		return
	}
	r := s.eventRow(it, events[i])
	if r == nil {
		return
	}
	sharp, cost := it.StartSharpenings, StatCost{}
	for _, e := range events {
		if e.Action == "sharpened" {
			sharp++
		}
		s.addCost(&cost, it, e)
	}
	r.LifeSharp.Values, r.LifeSharp.Uses = append(r.LifeSharp.Values, float64(sharp)), r.LifeSharp.Uses+len(uses)
	switch {
	case !it.CostSeen:
		r.PriceHidden++
	case !it.LaborSeen:
		r.PerHidden++
	case it.Price == nil:
		r.NoPrice++
	}
	// Schärfungen vor dem Archiv haben hier keine Kosten: Der Preis je Einheit wäre zu niedrig. Eine Schärfung im Haus ohne gebuchte Zeit
	// kostet laut PDH nichts (Abschnitt 13: gebuchte Zeit mal Satz); sie wird genannt.
	known := it.StartSharpenings == 0 && cost.NoAmount == 0 && cost.NoRate == 0
	for _, unit := range s.unitsOf(it.Kind, append(unitValues(uses), it.Start)...) {
		l := statEntry(r.Life, unit)
		start, has := it.Start[unit]
		run, ok := statTotal(uses, unit)
		if ok = ok && (has || it.StartSharpenings == 0); ok {
			run = round3(run + start)
			l.Values, l.Uses = append(l.Values, run), l.Uses+len(uses)
		} else {
			l.Missing++
		}
		if !it.CostSeen || !it.LaborSeen || it.Price == nil {
			continue
		}
		p := statEntry(r.Per, unit)
		if ok && known && run > 0 {
			p.Cost, _ = s.add(p, statRat(*it.Price), statRat(cost.External), s.add(&cost)).Float64()
			p.Run, p.Tools, p.Uses = round3(p.Run+run), p.Tools+1, p.Uses+len(uses)
			p.NoTime += cost.NoTime
		} else {
			p.Missing++
		}
	}
}
