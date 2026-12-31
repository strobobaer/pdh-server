package web

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"pdh/internal/core/tooling"
)

// Werkzeugauswertung (Paket 6, Entwurf Abschnitt 13): Seite, CSV und Druckblatt zeigen dieselben Zeilen (toolingStatLine). Gerechnet wird
// in internal/core/tooling/stats.go, geladen in tooling_stats_load.go. Recht: tooling.view. Keine Auswertung nach Personen.

const (
	toolingStatsURL      = "/werkzeuge/auswertung"
	toolingStatsPrintURL = toolingStatsURL + "/druck"
	toolingModelLimit    = 200
)

// Spalten der Seite.
const (
	tsRun     = "run"
	tsChange  = "change"
	tsShare   = "share"
	tsStand   = "stand"
	tsSharp   = "sharp"
	tsTime    = "time"
	tsTurn    = "turn"
	tsCost    = "cost"
	tsLife    = "life"
	tsPer     = "per"
	tsRetired = "retired"
)

var toolingStatGroups = []partnerOption{{"hersteller", "Hersteller"}, {"typ", "Typ"}, {"art", "Art"}, {"anlage", "Anlage"}}

// toolingStatLine: eine Kennzahl einer Zeile, fertig beschriftet.
type toolingStatLine struct {
	Col          string // Spalte der Seite
	Label, Short string // Short: Zusatz in der Zelle, wenn die Überschrift nicht genügt
	Value, Unit  string // Anzeige
	Num          string // Zahl für die CSV-Datei
	N, Missing   int
	Base, Lacks  string // „12 Einsätze“, „1 ohne Wert“
	Note         string
	Few          bool
}

// Text: Wert mit Einheit; ohne Wert nur der Strich.
func (l toolingStatLine) Text() string {
	if l.Value == "–" {
		return l.Value
	}
	return strings.TrimSpace(l.Value + " " + l.Unit)
}

// toolingStatView: eine Zeile (Gruppe, Art, Ausführung).
type toolingStatView struct {
	Group, Kind, Form string
	Lines             []toolingStatLine
	Reasons           []toolingStatReason // außerplanmäßige Wechsel
	Retired           []toolingStatReason
	order             [3]int
}

// Cell: die Kennzahlen einer Spalte.
func (v toolingStatView) Cell(col string) (out []toolingStatLine) {
	for _, l := range v.Lines {
		if l.Col == col {
			out = append(out, l)
		}
	}
	return out
}

func (v toolingStatView) Name() string { return joinSub(v.Kind, v.Form) }

// toolingStatReason: ein Platz der Rangliste. Bei Ausmusterungen In = im Haus, Out = außer Haus.
type toolingStatReason struct {
	Name           string
	N, In, Out     int
	Percent, Place int
}

// toolingStatReport: alles, was Seite, CSV und Druckblatt zeigen.
type toolingStatReport struct {
	Rows      []toolingStatView
	Reasons   []toolingStatReason
	Retired   []toolingStatReason
	Hidden    bool     // Einsätze und Schritte an nicht sichtbaren Anlagen fehlen
	NoLabor   bool     // zu mindestens einem Ergebnis fehlt das Recht für die Arbeitszeit in Euro
	NoPlant   int      // Ergebnisse ohne Anlage, die beim Filter nach Anlage fehlen
	Dropped   []string // Filter aus der Adresse, die es für die Person nicht gibt
	Invalid   []string // unbrauchbare Angaben in der Adresse und was stattdessen gilt, fertige Sätze
	NoCosts   bool     // zu mindestens einem Ergebnis sind die Kosten nicht sichtbar
	Changes   int
	Unplanned int
	Sharp     int
	Gone      int
}

// toolingStatNum: Zahl mit Komma, höchstens digits Nachkommastellen.
func toolingStatNum(v float64, digits int) string {
	p := math.Pow10(digits)
	v = math.Round(v*p) / p
	return toolingNum(&v)
}

// toolingStatLines beschriftet eine Zeile. Was es nicht gibt, fehlt; was unbekannt ist, steht mit Strich und dem Grund da.
func toolingStatLines(r *tooling.StatRow, n toolingStatNames, lang string) []toolingStatLine {
	l := func(s string) string { return tr(lang, s) }
	var out []toolingStatLine
	add := func(x toolingStatLine) {
		if x.Value == "" {
			x.Value, x.Few = "–", false
		}
		out = append(out, x)
	}
	uses := func(k int) string { return countText(lang, k, "Einsatz", "Einsätze") }
	lacks := func(k int) string {
		if k == 0 {
			return ""
		}
		return fmt.Sprintf(l("%d ohne Wert"), k)
	}
	units := func(keys []string) []string {
		slices.SortFunc(keys, func(a, b string) int { return cmp.Compare(n.unitAt[a], n.unitAt[b]) })
		return keys
	}
	few := func(k int) bool { return k < tooling.StatFew }

	for _, u := range units(mapKeys(r.Run)) {
		s, x := r.Run[u], toolingStatLine{Col: tsRun, Label: l("Laufleistung"), Unit: n.Units[u]}
		if tooling.UnitFits("h", "", n.Units[u]) {
			x.Label = l("Laufzeit")
		}
		if x.N, x.Missing, x.Base, x.Lacks = s.N, s.Missing, uses(s.N), lacks(s.Missing); s.N > 0 {
			x.Value, x.Few = toolingStatNum(s.Sum, 3), few(s.N)
		}
		add(x)
	}
	if len(r.Run) == 0 && r.Uses > 0 {
		add(toolingStatLine{Col: tsRun, Label: l("Laufleistung"), N: 0, Missing: r.Uses, Base: uses(r.Uses), Note: l("Die Art hat keine Einheit.")})
	}
	count := func(col, label, short string, k int) {
		if k > 0 {
			add(toolingStatLine{Col: col, Label: l(label), Short: l(short), Value: strconv.Itoa(k), N: k})
		}
	}
	count(tsChange, "Wechsel planmäßig", "planmäßig", r.Planned)
	count(tsChange, "Wechsel außerplanmäßig", "außerplanmäßig", r.Unplanned)
	count(tsChange, "Messer getauscht", "Messer getauscht", r.Swaps)
	if c := r.Changes(); c > 0 {
		add(toolingStatLine{Col: tsShare, Label: l("Anteil außerplanmäßig"), Value: toolingStatNum(r.Share(), 1), Unit: "%", N: c,
			Base: countText(lang, c, "Ausbau", "Ausbauten"), Few: few(c)})
	}

	for _, u := range units(mapKeys(r.Stand)) {
		s := r.Stand[u]
		mean := toolingStatLine{Col: tsStand, Label: l("Standzeit je Schärfung, Durchschnitt"), Short: "Ø", Unit: n.Units[u], N: s.N(), Missing: s.Missing,
			Base: joinSub(countText(lang, s.N(), "Schärfung", "Schärfungen"), uses(s.Uses)), Lacks: lacks(s.Missing)}
		if s.N() == 0 {
			mean.Base = countText(lang, 0, "Schärfung", "Schärfungen")
			add(mean)
			continue
		}
		mean.Few = few(s.N())
		median := mean
		median.Label, median.Short = l("Standzeit je Schärfung, Median"), l("Median")
		mean.Value, median.Value = toolingStatNum(s.Mean(), 2), toolingStatNum(s.Median(), 2)
		add(mean)
		add(median)
	}
	count(tsSharp, "Schärfungen im Haus", "im Haus", r.SharpInt)
	count(tsSharp, "Schärfungen außer Haus", "außer Haus", r.SharpExt)
	count(tsSharp, "Schärfen nicht möglich, im Haus", "nicht möglich, im Haus", r.BluntInt)
	count(tsSharp, "Schärfen nicht möglich, außer Haus", "nicht möglich, außer Haus", r.BluntExt)
	results := func(k int) string { return countText(lang, k, "Ergebnis", "Ergebnisse") }
	if t := r.Time; t.N+t.Missing > 0 {
		x := toolingStatLine{Col: tsTime, Label: l("Schärfzeit"), N: t.N, Missing: t.Missing, Base: results(t.N)}
		if t.Missing > 0 {
			x.Lacks = fmt.Sprintf(l("%d ohne gebuchte Zeit"), t.Missing)
		}
		if t.N > 0 {
			x.Value, x.Num, x.Few = l(entryDurationText(int(t.Sum))), toolingStatNum(t.Sum, 0), few(t.N)
		}
		add(x)
	}
	turn := func(label, short string, s tooling.StatList) {
		if s.N() == 0 {
			return
		}
		add(toolingStatLine{Col: tsTurn, Label: l(label), Short: l(short), Value: toolingStatNum(s.Mean(), 1), Unit: l("Tage"), N: s.N(), Base: results(s.N()),
			Note: l("Median") + " " + toolingStatNum(s.Median(), 1), Few: few(s.N())})
	}
	turn("Durchlaufzeit im Haus, Durchschnitt", "im Haus", r.TurnInt)
	turn("Durchlaufzeit außer Haus, Durchschnitt", "außer Haus", r.TurnExt)
	if c := r.Cost; c.N+c.NoAmount+c.NoRate+c.NoTime > 0 || c.External+c.Labor > 0 {
		miss := c.NoAmount + c.NoRate + c.NoTime
		x := toolingStatLine{Col: tsCost, Label: l("Schärfkosten"), Unit: "€", N: c.N, Missing: miss, Base: results(c.N)}
		var why []string
		for _, w := range []struct {
			n    int
			text string
		}{{c.NoAmount, "%d ohne Betrag"}, {c.NoRate, "Satz fehlt: %d"}, {c.NoTime, "%d im Haus ohne gebuchte Zeit"}, {c.Hidden, "%d nicht sichtbar"}} {
			if w.n > 0 {
				why = append(why, fmt.Sprintf(l(w.text), w.n))
			}
		}
		if x.Lacks = strings.Join(why, " · "); c.N > 0 || c.External+c.Labor > 0 {
			x.Value, x.Few = toolingMoney(c.External+c.Labor), few(c.N)
		}
		add(x)
		if c.External > 0 && c.Labor > 0 {
			add(toolingStatLine{Col: tsCost, Label: l("davon eingetragene Beträge"), Short: l("Beträge"), Value: toolingMoney(c.External), Unit: "€"})
			add(toolingStatLine{Col: tsCost, Label: l("davon Arbeitszeit im Haus"), Short: l("Arbeitszeit"), Value: toolingMoney(c.Labor), Unit: "€"})
		}
	}

	if c := r.Amounts; c != (tooling.StatCost{}) {
		x := toolingStatLine{Col: tsCost, Label: l("Eingetragene Beträge"), Short: l("Beträge"), Unit: "€", N: c.N, Missing: c.NoAmount, Base: results(c.N), Note: l("Arbeitszeit nicht bewertet")}
		if c.NoAmount > 0 {
			x.Lacks = fmt.Sprintf(l("%d ohne Betrag"), c.NoAmount)
		}
		if c.N > 0 {
			x.Value, x.Few = toolingMoney(c.External), few(c.N)
		}
		add(x)
	}

	tools := func(k, u int) string {
		return joinSub(countText(lang, k, "Werkzeug", "Werkzeuge"), uses(u))
	}
	for _, u := range units(mapKeys(r.Life)) {
		s := r.Life[u]
		x := toolingStatLine{Col: tsLife, Label: l("Lebensdauer, Durchschnitt"), Unit: n.Units[u], N: s.N(), Missing: s.Missing, Base: tools(s.N(), s.Uses), Lacks: lacks(s.Missing)}
		if s.N() > 0 {
			x.Value, x.Few = toolingStatNum(s.Mean(), 2), few(s.N())
		}
		add(x)
	}
	if s := r.LifeSharp; s.N() > 0 {
		add(toolingStatLine{Col: tsLife, Label: l("Schärfungen je Werkzeug, Durchschnitt"), Short: l("Schärfungen"), Value: toolingStatNum(s.Mean(), 1), N: s.N(), Base: tools(s.N(), s.Uses), Few: few(s.N())})
	}
	for _, u := range units(mapKeys(r.Per)) {
		s := r.Per[u]
		if s.Tools == 0 && r.Cost == (tooling.StatCost{}) && s.Missing == 0 {
			continue
		}
		x := toolingStatLine{Col: tsPer, Label: l("Kosten je Einheit"), Unit: "€/" + n.Units[u], N: s.Tools, Missing: s.Missing, Base: tools(s.Tools, s.Uses)}
		if s.Missing > 0 {
			x.Lacks = fmt.Sprintf(l("%d unvollständig"), s.Missing)
		}
		if s.Tools > 0 {
			digits := 2
			if s.Per() < 1 {
				digits = 4
			}
			x.Value, x.Few = toolingStatNum(s.Per(), digits), few(s.Tools)
		}
		if s.NoTime > 0 {
			x.Note = fmt.Sprintf(l("Schärfungen im Haus ohne gebuchte Zeit: %d"), s.NoTime)
		}
		add(x)
	}
	if r.NoPrice > 0 {
		add(toolingStatLine{Col: tsPer, Label: l("Kosten je Einheit"), Missing: r.NoPrice, Lacks: fmt.Sprintf(l("%d ohne Kaufpreis"), r.NoPrice)})
	}
	if k := r.PriceHidden + r.PerHidden; k > 0 {
		add(toolingStatLine{Col: tsPer, Label: l("Kosten je Einheit"), Missing: k, Lacks: fmt.Sprintf(l("%d nicht sichtbar"), k)})
	}
	count(tsRetired, "Ausmusterungen im Haus", "im Haus", r.RetireInt)
	count(tsRetired, "Ausmusterungen außer Haus", "außer Haus", r.RetireExt)
	for i := range out {
		if x := &out[i]; x.Num == "" && x.Value != "–" {
			x.Num = x.Value
		}
	}
	return out
}

func mapKeys[T any](m map[string]T) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// toolingStatRank: Rangliste, häufigste zuerst.
func toolingStatRank(m map[string][2]int, names map[string]string, lang string) []toolingStatReason {
	var out []toolingStatReason
	sum := 0
	for id, n := range m {
		name := names[id]
		if name == "" {
			name = tr(lang, "ohne Grund")
		}
		out = append(out, toolingStatReason{Name: name, N: n[0] + n[1], In: n[0], Out: n[1]})
		sum += n[0] + n[1]
	}
	slices.SortFunc(out, func(a, b toolingStatReason) int {
		return cmp.Or(cmp.Compare(b.N, a.N), cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)))
	})
	for i := range out {
		out[i].Percent = int(math.Round(float64(out[i].N) / float64(sum) * 100))
		if out[i].Place = i + 1; i > 0 && out[i].N == out[i-1].N {
			out[i].Place = out[i-1].Place
		}
	}
	return out
}

// toolingStatBuild beschriftet das Ergebnis und sortiert es: Gruppe, Art, Ausführung.
func toolingStatBuild(out tooling.StatsOut, n toolingStatNames, by string, places toolingPlaces, lang string) toolingStatReport {
	d := toolingStatReport{Hidden: out.Hidden, NoPlant: out.NoPlant}
	reasons, retired := map[string][2]int{}, map[string][2]int{}
	for _, r := range out.Rows {
		v := toolingStatView{Kind: n.Kinds[r.Kind], Lines: toolingStatLines(r, n, lang)}
		switch r.Form { // Werkzeug ist der Regelfall und braucht keinen Zusatz
		case tooling.StatParts:
			v.Form = tr(lang, "Kleinteile")
		case tooling.BuildHead, tooling.BuildSet:
			for _, b := range toolingBuilds {
				if b.Value == r.Form {
					v.Form = tr(lang, b.Label)
				}
			}
		}
		last := 0 // unbekannte Gruppen ans Ende
		switch by {
		case "art":
			v.Group = v.Kind
		case "anlage":
			if v.Group = places.infraName(r.Group); v.Group == "" { // nie eingebaut oder eine Schärfung von Kleinteilen
				v.Group, last = tr(lang, "ohne Anlage"), 1
			}
		case "typ":
			maker, _, _ := strings.Cut(r.Group, "|")
			model := n.Models[r.Group]
			if model == "" {
				model, last = tr(lang, "ohne Typ"), 1
			}
			v.Group = joinSub(n.Makers[maker], model)
		default:
			if v.Group = n.Makers[r.Group]; v.Group == "" {
				v.Group, last = tr(lang, "Hersteller unbekannt"), 1
			}
		}
		v.order = [3]int{last, n.kindAt[r.Kind], slices.Index([]string{tooling.BuildTool, tooling.BuildHead, tooling.BuildSet, tooling.StatParts}, r.Form)}
		own := map[string][2]int{}
		for id, k := range r.Reasons {
			own[id] = [2]int{k, 0}
			reasons[id] = [2]int{reasons[id][0] + k, 0}
		}
		for id, k := range r.RetireReasons {
			retired[id] = [2]int{retired[id][0] + k[0], retired[id][1] + k[1]}
		}
		v.Reasons, v.Retired = toolingStatRank(own, n.Reasons, lang), toolingStatRank(r.RetireReasons, n.Reasons, lang)
		d.NoCosts = d.NoCosts || r.Cost.Hidden+r.PriceHidden > 0
		d.NoLabor = d.NoLabor || r.PerHidden > 0 || r.Amounts != (tooling.StatCost{})
		d.Changes, d.Unplanned = d.Changes+r.Changes(), d.Unplanned+r.Unplanned
		d.Sharp, d.Gone = d.Sharp+r.SharpInt+r.SharpExt, d.Gone+r.RetireInt+r.RetireExt
		d.Rows = append(d.Rows, v)
	}
	slices.SortStableFunc(d.Rows, func(a, b toolingStatView) int {
		return cmp.Or(cmp.Compare(a.order[0], b.order[0]), cmp.Compare(strings.ToLower(a.Group), strings.ToLower(b.Group)), cmp.Compare(a.order[1], b.order[1]),
			cmp.Compare(a.order[2], b.order[2]))
	})
	d.Reasons, d.Retired = toolingStatRank(reasons, n.Reasons, lang), toolingStatRank(retired, n.Reasons, lang)
	return d
}

type toolingStatsData struct {
	BaseData
	F                     toolingStatFilter
	From, To              string
	Groups, Kinds, Makers []partnerOption
	Depts, Places         []partnerOption
	InfraLabel            string
	Months                []partnerOption
	Report                toolingStatReport
	Main, Sharpen, End    []toolingStatView // Zeilen je Tabelle, nur solche mit Inhalt
	Filter                []string          // Filter in Worten (Druckblatt)
	Err                   string
	dropped               []string // Namen dieser Filter und unbrauchbaren Angaben in der Adresse
	moved                 bool     // Zeitraum getauscht oder gekürzt
}

func (d toolingStatsData) ByKind() bool { return d.F.By == "art" }

// GroupLabel: Überschrift der ersten Spalte.
func (d toolingStatsData) GroupLabel() string {
	for _, g := range toolingStatGroups {
		if g.Value == d.F.By {
			return g.Label
		}
	}
	return ""
}

// toolingStatsLoad: Filter lesen und auswerten – für Seite, CSV und Druckblatt. costs = false: ohne Kosten und Schärfzeit (Widget).
func (h *Handler) toolingStatsLoad(r *http.Request, lang string, costs bool) (d toolingStatsData, err error) {
	ctx, q := r.Context(), r.URL.Query()
	period, swapped, cut := chamberPeriodCheck(q, time.Now())
	typ := q.Get("typ")
	typOK := utf8.ValidString(typ) && !strings.ContainsRune(typ, 0) // beides nimmt PostgreSQL nicht an
	f := toolingStatFilter{Period: period, By: q.Get("gruppe"), noCosts: !costs,
		Model: strings.TrimSpace(typ)}
	if !slices.ContainsFunc(toolingStatGroups, func(o partnerOption) bool { return o.Value == f.By }) {
		f.By = toolingStatGroups[0].Value
	}
	// Ein unbrauchbarer Wert wird genannt, nie still ersetzt: Sonst hielte man die Zahlen für die gewünschten.
	var bad []string
	check := func(key, label string, ok bool) {
		if q.Get(key) != "" && !ok {
			d.dropped, bad = append(d.dropped, key), append(bad, tr(lang, label))
		}
	}
	_, okFrom := chamberDayOf(q.Get("von"))
	_, okTo := chamberDayOf(q.Get("bis"))
	_, okMonths := chamberMonths(q.Get("monate"))
	check("von", "Von", okFrom)
	check("bis", "Bis", okTo)
	check("monate", "Monate", okMonths)
	check("gruppe", "Gruppieren nach", f.By == q.Get("gruppe"))
	if !typOK || len([]rune(f.Model)) > toolingModelLimit {
		f.Model = ""
		check("typ", "Typ", false)
	}
	if len(bad) > 0 {
		d.Report.Invalid = append(d.Report.Invalid, fmt.Sprintf(tr(lang, "Ungültige Angabe in der Adresse: %s. Dafür gilt die Vorgabe."), strings.Join(bad, ", ")))
	}
	if swapped {
		d.Report.Invalid = append(d.Report.Invalid, tr(lang, "„Von“ lag nach „Bis“. Die beiden Tage sind getauscht."))
	}
	if cut {
		d.Report.Invalid = append(d.Report.Invalid, fmt.Sprintf(tr(lang, "Der Zeitraum umfasst höchstens fünf Jahre und beginnt deshalb am %s."), f.Period.From.Format("02.01.2006")))
	}
	d.moved = swapped || cut
	d.F, d.From, d.To = f, f.Period.From.Format(chamberDay), f.Period.To.Format(chamberDay)
	sight, err := h.toolingSight(r)
	if err != nil {
		return d, err
	}
	places := h.toolingPlacesFor(r, sight)
	if places.err != nil { // sonst fehlten still ganze Anlagen oder alle Kleinteile
		return d, places.err
	}
	places.lang = lang
	load := func(dst *[]partnerOption, sql string, args ...any) {
		if err == nil && h.db != nil {
			*dst, err = h.toolingStatOptions(ctx, sql, args...)
		}
	}
	load(&d.Kinds, `SELECT id::text, name FROM tooling_kinds ORDER BY sort, lower(name), id`)
	parts := mapKeys(places.parts)
	load(&d.Makers, `SELECT id::text, name FROM business_partners WHERE id IN (SELECT i.manufacturer_id FROM tooling_items i WHERE `+toolingVisibleSQL("i", 1)+`)
		OR id IN (SELECT manufacturer_id FROM spare_parts WHERE id = ANY($2::uuid[])) ORDER BY lower(name), id`, sight.Arg(), parts)
	load(&d.Depts, `SELECT id::text, name FROM departments WHERE (id IN (SELECT t.department_id FROM tooling_department t JOIN tooling_items i ON i.id = t.item_id WHERE `+toolingVisibleSQL("i", 1)+`)
		OR id IN (SELECT department_id FROM spare_part_department WHERE part_id = ANY($2::uuid[]))) AND ($1::uuid[] IS NULL OR id = ANY($1::uuid[])) ORDER BY lower(name), id`, sight.Arg(), parts)
	if err != nil {
		return d, err
	}
	d.Makers = append(d.Makers, partnerOption{toolingNoMaker, tr(lang, "Hersteller unbekannt")})
	// Was die Person nicht wählen kann, zählt auch in der Adresse nicht. Das steht dann dabei: Sonst hielte man die Zahlen für gefiltert.
	drop := func(key, label string) {
		d.dropped, d.Report.Dropped = append(d.dropped, key), append(d.Report.Dropped, tr(lang, label))
	}
	pick := func(list []partnerOption, key, label string) string {
		v := q.Get(key)
		for _, o := range list {
			if v != "" && o.Value == v {
				d.Filter = append(d.Filter, tr(lang, label)+": "+o.Label)
				return v
			}
		}
		if v != "" {
			drop(key, label)
		}
		return ""
	}
	d.F.Kind, d.F.Maker = pick(d.Kinds, "art", "Art"), pick(d.Makers, "hersteller", "Hersteller")
	if d.F.Model != "" {
		d.Filter = append(d.Filter, tr(lang, "Typ enthält")+": "+d.F.Model)
	}
	if id := q.Get("anlage"); bareUUIDRe.MatchString(id) && places.sees(id) {
		d.F.Infra, d.InfraLabel, d.F.under = id, places.infraName(id), infraSubtreeIDs(h.infraTreeFor(r), id)
		if d.F.under == nil {
			d.F.under = map[string]bool{}
		}
		d.F.under[id] = true // auch eine stillgelegte, die im Baum fehlt
		d.Filter = append(d.Filter, tr(lang, "Anlage")+": "+d.InfraLabel)
		load(&d.Places, `SELECT id::text, name FROM tooling_places WHERE infrastructure_id = ANY($1::uuid[]) ORDER BY lower(name), id`,
			slices.DeleteFunc(mapKeys(d.F.under), func(id string) bool { return !places.sees(id) }))
		if err != nil {
			return d, err
		}
	} else if id != "" {
		drop("anlage", "Anlage")
	}
	d.F.Place = pick(d.Places, "stelle", "Einsatzstelle")
	if d.F.Dept = pick(d.Depts, "abteilung", "Abteilung"); d.F.Dept != "" {
		if d.F.depts, err = h.deptSubtree(ctx, []string{d.F.Dept}); err != nil {
			return d, err
		}
	}
	out, names, err := h.toolingStatLoad(r, sight, places, d.F)
	if err != nil {
		return d, err
	}
	dropped, invalid := d.Report.Dropped, d.Report.Invalid
	d.Report = toolingStatBuild(out, names, d.F.By, places, lang)
	d.Report.Dropped, d.Report.Invalid = dropped, invalid
	return d, nil
}

// toolingStatOptions: wie simpleOptions, meldet aber Fehler – ein Filter, der still fehlt, zeigte falsche Zahlen.
func (h *Handler) toolingStatOptions(ctx context.Context, sql string, args ...any) ([]partnerOption, error) {
	rows, err := h.db.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []partnerOption
	for rows.Next() {
		var o partnerOption
		if err := rows.Scan(&o.Value, &o.Label); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// ToolingStatsPage: GET /werkzeuge/auswertung, ?export=csv.
func (h *Handler) ToolingStatsPage(w http.ResponseWriter, r *http.Request) {
	lang, q := h.requestLang(r), r.URL.Query()
	if !h.hasPerm(r, permToolingView) {
		http.Error(w, tr(lang, "Keine Berechtigung."), http.StatusForbidden)
		return
	}
	d, err := h.toolingStatsLoad(r, lang, true)
	csv := q.Get("export") == "csv"
	if err == nil && csv && toolingStatsRefuse(w, d, lang) {
		return
	}
	for _, key := range d.dropped { // die Verweise der Seite (CSV, Druckblatt) meinen dieselben Zahlen
		q.Del(key)
	}
	if d.moved {
		q.Set("von", d.From)
		q.Set("bis", d.To)
	}
	status := http.StatusOK
	if err != nil {
		componentLog("werkzeuge").Error().Err(err).Msg("werkzeugauswertung")
		status, d.Err = http.StatusInternalServerError, tr(lang, "Die Auswertung konnte gerade nicht geladen werden.")
		if csv { // nie eine leere Datei statt des Fehlers
			http.Error(w, d.Err, status)
			return
		}
	}
	if csv {
		toolingStatsCSV(w, d, lang)
		return
	}
	d.BaseData = h.baseData(r, "tooling-stats", "Werkzeugauswertung", tr(lang, "Werkzeuge"))
	d.Groups = toolingStatGroups
	for _, m := range []string{"3", "6", "12", "24"} {
		d.Months = append(d.Months, partnerOption{m, listURL(toolingStatsURL, q, map[string]string{"monate": m, "von": "", "bis": "", "msg": ""})})
	}
	has := func(v toolingStatView, cols ...string) bool {
		return slices.ContainsFunc(v.Lines, func(l toolingStatLine) bool { return slices.Contains(cols, l.Col) })
	}
	for _, v := range d.Report.Rows {
		if has(v, tsRun, tsChange, tsShare) {
			d.Main = append(d.Main, v)
		}
		if has(v, tsStand, tsSharp, tsTime, tsTurn, tsCost) {
			d.Sharpen = append(d.Sharpen, v)
		}
		if has(v, tsLife, tsPer, tsRetired) {
			d.End = append(d.End, v)
		}
	}
	export := listURL(toolingStatsURL, q, map[string]string{"export": "csv", "msg": ""})
	band, _ := h.toolingBand(r, &d.BaseData)
	attachAreaBand(&d.BaseData, "tooling", tplListe, areaStd{None: true}, h.toolingStatsBand(r, &d.BaseData, q), band, listBandGroup(&d.BaseData, export))
	h.toolingRenderStatus(w, status, "tooling_stats", d)
}

// toolingStatsRefuse: Eine Datei mit einem Filter, der nicht gilt, gibt es nicht – ihr sieht man das später nicht an.
func toolingStatsRefuse(w http.ResponseWriter, d toolingStatsData, lang string) bool {
	why := toolingStatWrong(d.Report, lang)
	if len(why) == 0 {
		return false
	}
	http.Error(w, strings.Join(why, " ")+" "+tr(lang, "Bitte die Werkzeugauswertung öffnen und neu wählen."), http.StatusBadRequest)
	return true
}

// toolingStatWrong: was an den Angaben in der Adresse nicht gilt.
func toolingStatWrong(p toolingStatReport, lang string) []string {
	out := slices.Clone(p.Invalid)
	if len(p.Dropped) > 0 {
		out = append(out, toolingStatDropped(p.Dropped, lang))
	}
	return out
}

func toolingStatDropped(labels []string, lang string) string {
	return fmt.Sprintf(tr(lang, "Nicht gefiltert nach %s: Diese Auswahl gibt es hier nicht, oder du siehst sie nicht."), strings.Join(labels, ", "))
}

// toolingStatsBand: Druckblatt als PDF, Word und Excel – mit denselben Filtern wie die Seite.
func (h *Handler) toolingStatsBand(r *http.Request, b *BaseData, q url.Values) ribbonGroup {
	l := func(s string) string { return tr(b.Lang, s) }
	act := areaAct(b.Lang, h.formsAny(r, permFormsPrint), h.workPermLabels(r)(permFormsPrint))
	to := func(kind string) string {
		return listURL(toolingStatsPrintURL, q, map[string]string{"export": "", "msg": "", officeParam: kind})
	}
	items := []ribbonItem{areaGate(b.Lang, ribbonItem{Key: "tl-stats-pdf", Label: l("Druckblatt"), Icon: "ti-file-type-pdf", Href: to(""), Tip: l("Die Auswertung mit diesen Filtern als PDF")}, act)}
	for _, x := range officeChoices {
		items = append(items, areaGate(b.Lang, ribbonItem{Key: "tl-stats-" + x.Kind, Label: x.Label, Icon: x.Icon, Href: to(x.Kind), Download: true,
			Tip: l("Die Auswertung als Datei zum Bearbeiten")}, act))
	}
	return ribbonGroup{Label: l("Auswertung"), Items: items}
}

// toolingStatsCSV: je Kennzahl eine Zeile. So stehen nie zwei Einheiten in einer Spalte, und Excel kann filtern.
func toolingStatsCSV(w http.ResponseWriter, d toolingStatsData, lang string) {
	l := func(s string) string { return tr(lang, s) }
	head := []string{l("Von"), l("Bis"), l(d.GroupLabel()), l("Art"), l("Ausführung"), l("Kennzahl"), l("Wert"), l("Einheit"), l("Anzahl"), l("ohne Wert"), l("Hinweis")}
	from, to := d.F.Period.From.Format("02.01.2006"), d.F.Period.To.Format("02.01.2006")
	var rows [][]string
	add := func(v toolingStatView, label, num, unit string, n, missing int, note string) {
		rows = append(rows, []string{from, to, v.Group, v.Kind, v.Form, label, num, unit, strconv.Itoa(n), strconv.Itoa(missing), note})
	}
	for _, v := range d.Report.Rows {
		for _, x := range v.Lines {
			unit, few := x.Unit, ""
			if x.Col == tsTime && x.Num != "" {
				unit = "min"
			}
			if x.Few {
				few = l("wenige Daten")
			}
			add(v, x.Label, x.Num, unit, x.N, x.Missing, joinSub(x.Lacks, x.Note, few))
		}
		for _, x := range v.Reasons {
			add(v, l("Grund außerplanmäßig")+": "+x.Name, strconv.Itoa(x.N), "", x.N, 0, "")
		}
		for _, x := range v.Retired {
			if x.In > 0 {
				add(v, l("Ausgemustert im Haus")+": "+x.Name, strconv.Itoa(x.In), "", x.In, 0, "")
			}
			if x.Out > 0 {
				add(v, l("Ausgemustert außer Haus")+": "+x.Name, strconv.Itoa(x.Out), "", x.Out, 0, "")
			}
		}
	}
	writeListCSV(w, "werkzeugauswertung_"+listToday().Format("2006-01-02")+".csv", head, rows)
}

// loadStatToolingStats: Widget „Werkzeugauswertung“ – die letzten 12 Monate, gleiche Sicht wie die Seite.
func loadStatToolingStats(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	r, err := h.areaRequest(ctx, uid, permToolingView)
	if r == nil || err != nil {
		return statData{}, err
	}
	lang := ctxLang(ctx)
	d, err := h.toolingStatsLoad(r, lang, false)
	if err != nil {
		return statData{}, err
	}
	p := d.Report
	var sub []string
	if p.Changes > 0 {
		sub = append(sub, fmt.Sprintf(tr(lang, "%s %% außerplanmäßig"), toolingStatNum(float64(p.Unplanned)/float64(p.Changes)*100, 0)))
	}
	sub = append(sub, countText(lang, p.Sharp, "Schärfung", "Schärfungen"), countText(lang, p.Gone, "ausgemustert", "ausgemustert"))
	return statData{Value: countText(lang, p.Changes, "Wechsel", "Wechsel"), Sub: strings.Join(sub, " · "), Color: "var(--accent)", URL: toolingStatsURL}, nil
}

// Notes: Hinweise über den Tabellen.
func (d toolingStatsData) Notes() []string { return toolingStatNotes(d.Report, d.Lang) }
