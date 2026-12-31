package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"pdh/internal/core/feedtext"
	"pdh/internal/core/office"
	"pdh/internal/core/timecheck"
)

// Statistik Trockenkammern (/trockenkammern, 0.82.438): Ausfälle je Bauteil (nOK-Meldungen mit
// Ticket, infra_nok_tickets), Störungen und Tickets je Kammer samt Unteranlagen, Dauer bis zur
// Behebung, Ursachen und Wechsel. Kein Vergleich nach Personen.
//
// Recht infrastructure.statistics (Migration 494) zusammen mit dem Ansehen der Anlage, beides in
// deren Abteilung. Störungen und Tickets zählen nur, wenn die Person sie auf deren Seiten sieht;
// ein Bauteil-Ausfall ist sein Ticket. Verworfenes ist kein Ausfall.

const (
	permChamberStats  = "infrastructure.statistics"
	chamberStatsURL   = "/trockenkammern"
	chamberNotGiven   = "nicht angegeben"
	chamberRecurrence = 2 // ab so vielen Ausfällen im Zeitraum „immer wieder“
	chamberDay        = "2006-01-02"
)

const (
	chKindFailure = "Bauteil-Ausfall"
	chKindFault   = "Störung"
	chKindTicket  = "Ticket"
)

// chamberEvent: ein Ausfall, eine Störung oder ein Ticket an einer Kammer.
type chamberEvent struct {
	Kind, ID, Chamber, Title string
	Part                     string // Bauteilart (chamberKinds), "" = keins
	Pos                      int
	Created                  time.Time
	Done                     *time.Time // behoben; nil = offen oder unbekannt
	Running, Discarded       bool
	Cause, Outcome           string
	resolution               string
	archived                 bool
}

// chamberDiscarded: verworfen ist ein erledigter Vorgang, dessen LETZTER Lösungseintrag „Verworfen: …“
// heißt. Bei einer Meldung am Bauteil gilt ihr Ergebnis (Migration 493): „repariert/getauscht“ zählt
// immer; „verworfen“ bleibt, außer ein späterer Eintrag löst den zuvor verworfenen Vorgang.
func chamberDiscarded(done bool, outcome, resolution string) bool {
	if !done || outcome == "repaired" || outcome == "replaced" {
		return false
	}
	dropped := func(entry string) bool { return strings.HasPrefix(feedtext.Body(entry), "Verworfen:") }
	entries := feedtext.Entries(resolution)
	if len(entries) > 0 && dropped(entries[len(entries)-1]) {
		return true
	}
	return outcome == "discarded" && !slices.ContainsFunc(entries, dropped)
}

func (e chamberEvent) hours() (float64, bool) {
	if e.Done == nil || e.Done.Before(e.Created) {
		return 0, false
	}
	return e.Done.Sub(e.Created).Hours(), true
}

type chamberData struct {
	Chambers []plantUnit // sichtbare Kammern (nur Kennung, Name, Pfad)
	Events   []chamberEvent
	First    *time.Time // erster erfasster Bauteil-Ausfall (alle Zeiten)
	NOK      map[string]int
	Changes  []chamberChange
	Tickets  bool // die Person sieht Tickets (sonst fehlen die Ausfälle)
	Faults   bool
}

type chamberChange struct {
	Chamber, ChamberID, Place, Date string
}

// chamberPeriod: Zeitraum in Ortszeit; Vorgabe die letzten 12 Monate samt dem laufenden.
type chamberPeriod struct{ From, To time.Time } // To: letzter Tag (einschließlich)

func chamberPeriodOf(q url.Values, now time.Time) chamberPeriod {
	p, _, _ := chamberPeriodCheck(q, now)
	return p
}

// chamberMonths, chamberDayOf: brauchbare Angaben für „monate“ und einen Tag.
func chamberMonths(s string) (int, bool) {
	n, err := strconv.Atoi(s)
	return n, err == nil && n >= 1 && n <= 60
}

func chamberDayOf(s string) (time.Time, bool) {
	t, err := time.ParseInLocation(chamberDay, s, timecheck.Location)
	return t, err == nil && t.Year() >= 2000
}

// chamberPeriodCheck: dazu, ob Von und Bis getauscht wurden und ob der Zeitraum gekürzt ist.
func chamberPeriodCheck(q url.Values, now time.Time) (p chamberPeriod, swapped, cut bool) {
	now = now.In(timecheck.Location)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, timecheck.Location)
	months := 12
	if n, ok := chamberMonths(q.Get("monate")); ok {
		months = n
	}
	p = chamberPeriod{From: time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, timecheck.Location).AddDate(0, 1-months, 0), To: today}
	if t, ok := chamberDayOf(q.Get("von")); ok {
		p.From = t
	}
	if t, ok := chamberDayOf(q.Get("bis")); ok {
		p.To = t
	}
	if p.To.Before(p.From) {
		p.From, p.To, swapped = p.To, p.From, true
	}
	if first := p.To.AddDate(-5, 0, 0); p.From.Before(first) { // höchstens fünf Jahre
		p.From, cut = first, true
	}
	return p, swapped, cut
}

func (p chamberPeriod) end() time.Time { return p.To.AddDate(0, 0, 1) }

// chamberLoad: alles, was die Person zu den Kammern sehen darf, im Zeitraum.
func (h *Handler) chamberLoad(r *http.Request, p chamberPeriod) (chamberData, error) {
	d := chamberData{NOK: map[string]int{}}
	if h.db == nil || !h.hasPerm(r, permChamberStats) || !h.canViewInfra(r) {
		return d, nil
	}
	ctx := r.Context()
	// nur Kammern sind „Anlagen“: ihre Unteranlagen zählen zu ihnen
	s, err := h.plantSightFor(r, func(typ string, _ bool) bool { return typ == chamberType }, permChamberStats)
	if err != nil {
		return d, err
	}
	var nodes, chambers []string
	for _, id := range s.ids() {
		u := s.unit[id]
		if u == "" {
			continue
		}
		nodes = append(nodes, id)
		if u == id {
			chambers = append(chambers, id)
			n := s.nodes[id]
			d.Chambers = append(d.Chambers, plantUnit{ID: id, Name: n.Name, Path: s.path[id]})
		}
	}
	d.Tickets = h.hasAnyPerm(r, plantSources["ticket"].perms...)
	d.Faults = h.hasAnyPerm(r, plantSources["fault"].perms...)
	if len(chambers) == 0 {
		return d, nil
	}
	sc := h.requestScope(r)
	var failures, faults, ticketEvents []chamberEvent
	const nokSelect = `SELECT t.id::text, n.infrastructure_id::text, t.title, n.kind, n.position, n.created_at,
			COALESCE(n.done_at, t.resolved_at), t.status::text, t.archived_at IS NOT NULL, COALESCE(t.resolution, ''),
			COALESCE(NULLIF(n.cause, ''), NULLIF(CASE WHEN t.status::text IN ('open','in_progress','pending') THEN c.cause END, ''), t.root_cause, ''),
			n.outcome
		FROM infra_nok_tickets n JOIN tickets t ON t.id = n.ticket_id
		LEFT JOIN infra_components c ON c.infrastructure_id = n.infrastructure_id AND c.kind = n.kind AND c.position = n.position
		WHERE n.kind <> '' AND n.infrastructure_id = ANY($1::uuid[])`
	if d.Tickets {
		cond, a := sightSQL(sc, "ticket", "t", 3)
		failures, err = h.chamberQuery(ctx, nokSelect+` AND n.created_at >= $2 AND n.created_at < $3`+cond+`
			ORDER BY n.created_at, t.id`, chKindFailure, append([]any{chambers, p.From, p.end()}, a...))
		if err != nil {
			return d, err
		}
	}
	for _, src := range []struct {
		ok   bool
		kind string
		ref  string
		from string
		out  *[]chamberEvent
	}{{d.Faults, chKindFault, "fault", `COALESCE(x.root_cause, ''), '' FROM faults x`, &faults},
		{d.Tickets, chKindTicket, "ticket", `COALESCE(x.root_cause, ''), COALESCE(n.outcome, '') FROM tickets x
			LEFT JOIN infra_nok_tickets n ON n.ticket_id = x.id AND n.kind <> ''`, &ticketEvents}} {
		if !src.ok {
			continue
		}
		cond, a := sightSQL(sc, src.ref, "x", 3)
		*src.out, err = h.chamberQuery(ctx, `SELECT x.id::text, x.infrastructure_id::text, x.title, '', 0, x.created_at, x.resolved_at,
				x.status::text, x.archived_at IS NOT NULL, COALESCE(x.resolution, ''), `+src.from+`
			WHERE x.infrastructure_id = ANY($1::uuid[]) AND x.created_at >= $2 AND x.created_at < $3`+cond+`
			ORDER BY x.created_at, x.id`, src.kind, append([]any{nodes, p.From, p.end()}, a...))
		if err != nil {
			return d, err
		}
	}
	// Tickets der Ausfälle und der Ticketliste: das Recht je Ticket nur einmal prüfen
	var ticketIDs []string
	for _, e := range slices.Concat(failures, ticketEvents) {
		ticketIDs = append(ticketIDs, e.ID)
	}
	may := h.recordRights(r, "ticket", ticketIDs, plantSources["ticket"].perms...)
	denied := func(e chamberEvent) bool { return !may[e.ID] }
	failures, ticketEvents = slices.DeleteFunc(failures, denied), slices.DeleteFunc(ticketEvents, denied)
	// ein Ticket mit Ausfall an derselben Kammer ist im Export kein zweites Ereignis
	failed := map[string]string{}
	for _, e := range failures {
		failed[e.ID] = e.Chamber
		d.Events = append(d.Events, e)
	}
	for _, e := range h.chamberAllowed(r, faults, "fault", plantSources["fault"].perms) {
		e.Chamber = s.unit[e.Chamber]
		d.Events = append(d.Events, e)
	}
	for _, e := range ticketEvents {
		e.Chamber = s.unit[e.Chamber]
		if failed[e.ID] == e.Chamber {
			e.Part = "nok"
		}
		d.Events = append(d.Events, e)
	}
	if d.Tickets {
		if d.First, err = h.chamberFirst(r, sc, nokSelect, chambers); err != nil {
			return d, err
		}
	}
	rows, err := h.db.Query(ctx, `SELECT c.infrastructure_id::text, c.kind, c.position, c.nok, c.last_change
		FROM infra_components c WHERE c.infrastructure_id = ANY($1::uuid[]) ORDER BY c.last_change DESC NULLS LAST, c.infrastructure_id, c.kind, c.position`, chambers)
	if err != nil {
		return d, err
	}
	defer rows.Close()
	names := chamberNames(d.Chambers)
	for rows.Next() {
		var id, kind string
		var pos int
		var nok bool
		var last *time.Time
		if err := rows.Scan(&id, &kind, &pos, &nok, &last); err != nil {
			return d, err
		}
		if nok {
			d.NOK[id]++
		}
		if last != nil && len(d.Changes) < 15 {
			d.Changes = append(d.Changes, chamberChange{Chamber: names[id], ChamberID: id,
				Place: chamberPlace(kind, pos, ctxLang(ctx)), Date: last.Format("02.01.2006")})
		}
	}
	return d, rows.Err()
}

func (h *Handler) chamberQuery(ctx context.Context, q, kind string, args []any) ([]chamberEvent, error) {
	rows, err := h.db.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []chamberEvent
	for rows.Next() {
		e := chamberEvent{Kind: kind}
		var status string
		if err := rows.Scan(&e.ID, &e.Chamber, &e.Title, &e.Part, &e.Pos, &e.Created, &e.Done, &status, &e.archived, &e.resolution, &e.Cause, &e.Outcome); err != nil {
			return nil, err
		}
		done := status == "resolved" || status == "closed"
		e.Discarded = chamberDiscarded(done, e.Outcome, e.resolution)
		if !done {
			e.Done, e.Running = nil, !e.archived
		}
		e.Cause = strings.TrimSpace(e.Cause)
		out = append(out, e)
	}
	return out, rows.Err()
}

// chamberFirst: der älteste erfasste (nicht verworfene) Bauteil-Ausfall, den die Person sieht –
// getrennt vom Zeitraum, in Stapeln ab dem ältesten.
func (h *Handler) chamberFirst(r *http.Request, sc *deptScope, nokSelect string, chambers []string) (*time.Time, error) {
	const batch = 200
	cond, a := sightSQL(sc, "ticket", "t", 1)
	for offset := 0; ; offset += batch {
		events, err := h.chamberQuery(r.Context(), nokSelect+cond+`
			ORDER BY n.created_at, t.id LIMIT `+strconv.Itoa(batch)+` OFFSET `+strconv.Itoa(offset), chKindFailure, append([]any{chambers}, a...))
		if err != nil {
			return nil, err
		}
		for _, e := range h.chamberAllowed(r, slices.Clone(events), "ticket", plantSources["ticket"].perms) {
			if !e.Discarded {
				return &e.Created, nil
			}
		}
		if len(events) < batch {
			return nil, nil
		}
	}
}

// chamberAllowed: nur Vorgänge, an denen die Person das Recht hat – gesammelt geprüft.
func (h *Handler) chamberAllowed(r *http.Request, in []chamberEvent, ref string, perms []string) []chamberEvent {
	ids := make([]string, len(in))
	for i, e := range in {
		ids[i] = e.ID
	}
	may := h.recordRights(r, ref, ids, perms...)
	return slices.DeleteFunc(in, func(e chamberEvent) bool { return !may[e.ID] })
}

func chamberNames(list []plantUnit) map[string]string {
	out := map[string]string{}
	for _, c := range list {
		out[c.ID] = c.Name
	}
	return out
}

func chamberPlace(kind string, pos int, lang string) string {
	if k, ok := chamberKindOf(kind); ok {
		return tr(lang, k.One) + " " + strconv.Itoa(pos)
	}
	return kind + " " + strconv.Itoa(pos)
}

// ── Auswertung ──

type chamberRow struct {
	ID, Name, Path                                string
	Failures, Running, Faults, Tickets, NOK, Pct int
	Mean                                          string
}

type chamberCount struct {
	Label, Sub, URL string
	N, Running, Pct int
}

type chamberMonth struct {
	Label, Note                             string
	Failures, Faults, Tickets               int
	PFail, PFault, PTick                    int
	NoParts                                 bool // vor der ersten Meldung: Ausfälle nicht erfasst
	NoRight                                 bool // ohne Ticketrecht: keine Ausfälle und Tickets
}

type chamberDuration struct {
	Label        string
	Done, Running int
	Mean, Median string
}

type chamberReport struct {
	Failures, Running, Faults, Tickets, Discarded int
	Repaired, Replaced, NoOutcome, NoCause        int
	Chambers                                      []chamberRow
	Motors, Groups, Causes, FaultCauses, Repeat   []chamberCount
	Months                                        []chamberMonth
	Durations                                     []chamberDuration
}

func meanMedian(v []float64) (mean, median float64) {
	if len(v) == 0 {
		return 0, 0
	}
	s := slices.Clone(v)
	slices.Sort(s)
	for _, x := range s {
		mean += x
	}
	mean /= float64(len(s))
	median = s[len(s)/2]
	if len(s)%2 == 0 {
		median = (s[len(s)/2-1] + s[len(s)/2]) / 2
	}
	return mean, median
}

// chamberDurText: „5,5 h“ bis zwei Tage, darüber in Tagen.
func chamberDurText(hours float64, lang string) string {
	unit, v := "%s h", hours
	if hours >= 48 {
		unit, v = "%s Tage", hours/24
	}
	return tr(lang, unit, strings.Replace(strconv.FormatFloat(v, 'f', 1, 64), ".", ",", 1))
}

func chPct(n, top int) int {
	if top <= 0 {
		return 0
	}
	return n * 100 / top
}

// chamberTop: Zählungen absteigend, bei Gleichstand nach Namen; Balken im Verhältnis zur größten.
func chamberTop(m map[string]*chamberCount, limit, min int) []chamberCount {
	var out []chamberCount
	for _, c := range m {
		if c.N >= min {
			out = append(out, *c)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].N != out[j].N {
			return out[i].N > out[j].N
		}
		return out[i].Label+out[i].Sub < out[j].Label+out[j].Sub
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	for i := range out {
		out[i].Pct = chPct(out[i].N, out[0].N)
	}
	return out
}

func countUp(m map[string]*chamberCount, key string, c chamberCount, running bool) {
	x := m[key]
	if x == nil {
		x = &c
		m[key] = x
	}
	x.N++
	if running {
		x.Running++
	}
}

func chamberEvaluate(d chamberData, p chamberPeriod, now time.Time, lang string) chamberReport {
	var rep chamberReport
	names := chamberNames(d.Chambers)
	rows := map[string]*chamberRow{}
	for _, c := range d.Chambers {
		rows[c.ID] = &chamberRow{ID: c.ID, Name: c.Name, Path: c.Path, NOK: d.NOK[c.ID]}
	}
	motors, groups, causes, faultCauses, repeat := map[string]*chamberCount{}, map[string]*chamberCount{}, map[string]*chamberCount{}, map[string]*chamberCount{}, map[string]*chamberCount{}
	dur := map[string][]float64{}
	running := map[string]int{}
	perChamber := map[string][]float64{}

	months := map[string]*chamberMonth{}
	var order []string
	now = now.In(timecheck.Location)
	for m := time.Date(p.From.Year(), p.From.Month(), 1, 0, 0, 0, 0, timecheck.Location); !m.After(p.To); m = m.AddDate(0, 1, 0) {
		next := m.AddDate(0, 1, 0)
		x := &chamberMonth{Label: m.Format("01.2006")}
		var notes []string
		switch {
		case !d.Tickets:
			x.NoRight = true
		case d.First == nil || !next.After(*d.First):
			x.NoParts = true
		case d.First.After(m) && d.First.In(timecheck.Location).Day() > 1:
			notes = append(notes, tr(lang, "Ausfälle erst ab %s erfasst", d.First.In(timecheck.Location).Format("02.01.")))
		}
		if p.From.After(m) || p.end().Before(next) && p.To.Before(time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, timecheck.Location)) {
			notes = append(notes, tr(lang, "nur teilweise im Zeitraum"))
		}
		if now.Before(next) && !now.Before(m) {
			notes = append(notes, tr(lang, "läuft noch"))
		}
		x.Note = strings.Join(notes, " · ")
		months[x.Label] = x
		order = append(order, x.Label)
	}

	for _, e := range d.Events {
		row := rows[e.Chamber]
		if row == nil {
			continue
		}
		if e.Discarded {
			// verworfen zählt einmal: die Meldung am Bauteil und ihr Ticket sind dasselbe
			if !(e.Kind == chKindTicket && e.Part == "nok") {
				rep.Discarded++
			}
			continue
		}
		month := months[e.Created.In(timecheck.Location).Format("01.2006")]
		if h, ok := e.hours(); ok {
			dur[e.Kind] = append(dur[e.Kind], h)
			if e.Kind == chKindFailure {
				perChamber[e.Chamber] = append(perChamber[e.Chamber], h)
			}
		}
		if e.Running {
			running[e.Kind]++
		}
		switch e.Kind {
		case chKindFault:
			rep.Faults++
			row.Faults++
			if month != nil {
				month.Faults++
			}
			if e.Cause != "" {
				countUp(faultCauses, strings.ToLower(e.Cause), chamberCount{Label: e.Cause}, e.Running)
			}
		case chKindTicket:
			rep.Tickets++
			row.Tickets++
			if month != nil {
				month.Tickets++
			}
		case chKindFailure:
			rep.Failures++
			row.Failures++
			if e.Running {
				rep.Running++
				row.Running++
			}
			if month != nil {
				month.Failures++
			}
			k, _ := chamberKindOf(e.Part)
			countUp(groups, e.Part, chamberCount{Label: tr(lang, k.Label)}, e.Running)
			key := e.Chamber + "|" + e.Part + "|" + strconv.Itoa(e.Pos)
			c := chamberCount{Label: chamberPlace(e.Part, e.Pos, lang), Sub: names[e.Chamber], URL: "/infrastructure/" + e.Chamber + "?tab=chamber"}
			countUp(repeat, key, c, e.Running)
			if e.Part == "motor" || e.Part == "flap_motor" {
				countUp(motors, key, c, e.Running)
			}
			if e.Cause == "" {
				rep.NoCause++
			} else {
				countUp(causes, strings.ToLower(e.Cause), chamberCount{Label: e.Cause}, e.Running)
			}
			switch e.Outcome {
			case "repaired":
				rep.Repaired++
			case "replaced":
				rep.Replaced++
			default:
				if !e.Running {
					rep.NoOutcome++
				}
			}
		}
	}

	top := 0
	for _, c := range d.Chambers {
		row := rows[c.ID]
		if m, _ := meanMedian(perChamber[c.ID]); len(perChamber[c.ID]) > 0 {
			row.Mean = chamberDurText(m, lang)
		}
		top = max(top, row.Failures)
		rep.Chambers = append(rep.Chambers, *row)
	}
	for i := range rep.Chambers {
		rep.Chambers[i].Pct = chPct(rep.Chambers[i].Failures, top)
	}
	sort.SliceStable(rep.Chambers, func(i, j int) bool { return rep.Chambers[i].Failures > rep.Chambers[j].Failures })

	mmax := 0
	for _, k := range order {
		m := months[k]
		mmax = max(mmax, m.Failures, m.Faults, m.Tickets)
	}
	for _, k := range order {
		m := months[k]
		m.PFail, m.PFault, m.PTick = chPct(m.Failures, mmax), chPct(m.Faults, mmax), chPct(m.Tickets, mmax)
		rep.Months = append(rep.Months, *m)
	}
	for _, k := range []struct{ kind, label string }{{chKindFailure, "Bauteil-Ausfälle"}, {chKindFault, "Störungen"}, {chKindTicket, "Tickets"}} {
		x := chamberDuration{Label: tr(lang, k.label), Done: len(dur[k.kind]), Running: running[k.kind], Mean: "–", Median: "–"}
		if x.Done > 0 {
			mean, median := meanMedian(dur[k.kind])
			x.Mean, x.Median = chamberDurText(mean, lang), chamberDurText(median, lang)
		}
		rep.Durations = append(rep.Durations, x)
	}
	rep.Motors, rep.Groups = chamberTop(motors, 30, 1), chamberTop(groups, 0, 1)
	rep.Causes, rep.FaultCauses = chamberTop(causes, 10, 1), chamberTop(faultCauses, 10, 1)
	rep.Repeat = chamberTop(repeat, 30, chamberRecurrence)
	return rep
}

// ── Seite und Export ──

// ChamberStatsData: Seite „Statistik Trockenkammern“ (Vorlage chamber_stats).
type ChamberStatsData struct {
	BaseData
	From, To, First      string
	Query                string // Zeitraum für den Export
	Report               chamberReport
	Changes              []chamberChange
	Count                int // sichtbare Kammern
	NoTickets, NoFaults  bool
	Error                string
}

// ChamberStatsWeb: GET /trockenkammern (?monate= oder ?von=&bis=, ?datei=csv|excel).
func (h *Handler) ChamberStatsWeb(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	if !h.canViewInfra(r) || !h.hasPerm(r, permChamberStats) {
		http.Error(w, tr(lang, "Keine Berechtigung."), http.StatusForbidden)
		return
	}
	now := time.Now()
	p := chamberPeriodOf(r.URL.Query(), now)
	data, err := h.chamberLoad(r, p)
	if err != nil {
		componentLog("trockenkammer").Error().Err(err).Msg("statistik laden")
	}
	query := "von=" + p.From.Format(chamberDay) + "&bis=" + p.To.Format(chamberDay)
	if kind := r.URL.Query().Get("datei"); kind != "" {
		if err != nil {
			http.Error(w, tr(lang, "Die Datei konnte gerade nicht erzeugt werden."), http.StatusInternalServerError)
			return
		}
		head, rows := chamberExportRows(data, lang)
		switch kind {
		case "csv":
			writeListCSV(w, "trockenkammern.csv", head, rows)
		case officeExcel:
			h.writeOffice(w, r, chamberDoc(tr(lang, "Trockenkammern"), p, head, rows), officeExcel, "trockenkammern")
		default:
			http.Error(w, tr(lang, "Dieses Dateiformat gibt es nicht."), http.StatusBadRequest)
		}
		return
	}
	d := ChamberStatsData{BaseData: h.baseData(r, "chamber-stats", "Statistik Trockenkammern", "")}
	d.From, d.To, d.Query = p.From.Format(chamberDay), p.To.Format(chamberDay), query
	d.Count, d.Changes = len(data.Chambers), data.Changes
	d.NoTickets, d.NoFaults = !data.Tickets, !data.Faults
	if data.First != nil {
		d.First = data.First.In(timecheck.Location).Format("02.01.2006")
	}
	if err != nil {
		d.Error = tr(d.Lang, "Die Zahlen konnten gerade nicht geladen werden.")
	}
	d.Report = chamberEvaluate(data, p, now, d.Lang)
	l := func(s string) string { return tr(d.Lang, s) }
	attachAreaBand(&d.BaseData, "chamber-stats", tplCockpit, areaStd{None: true}, ribbonGroup{Label: l("Export"), Items: []ribbonItem{
		{Key: "ch-csv", Label: l("CSV"), Icon: "ti-file-type-csv", Href: chamberStatsURL + "?" + query + "&datei=csv"},
		{Key: "ch-xlsx", Label: l("Excel"), Icon: "ti-file-type-xls", Href: chamberStatsURL + "?" + query + "&datei=excel"},
	}})
	h.render(w, "chamber_stats", d)
}

// chamberExportRows: je Ereignis eine Zeile; das Ticket eines Bauteil-Ausfalls steht nur als Ausfall da.
func chamberExportRows(d chamberData, lang string) ([]string, [][]string) {
	head := []string{tr(lang, "Trockenkammer"), tr(lang, "Art"), tr(lang, "Bauteil"), tr(lang, "Titel"), tr(lang, "Gemeldet"),
		tr(lang, "Behoben"), tr(lang, "Dauer (Stunden)"), tr(lang, "Stand"), tr(lang, "Ursache"), tr(lang, "Repariert/Getauscht")}
	names := chamberNames(d.Chambers)
	events := slices.Clone(d.Events)
	sort.SliceStable(events, func(i, j int) bool { return events[i].Created.Before(events[j].Created) })
	var out [][]string
	for _, e := range events {
		if e.Kind == chKindTicket && e.Part == "nok" {
			continue
		}
		part, done, hours, state, cause, outcome := "", "", "", "", e.Cause, ""
		if e.Kind == chKindFailure {
			part = chamberPlace(e.Part, e.Pos, lang)
			switch e.Outcome {
			case "repaired":
				outcome = tr(lang, "repariert")
			case "replaced":
				outcome = tr(lang, "getauscht")
			default:
				outcome = tr(lang, chamberNotGiven)
			}
		}
		if e.Done != nil {
			done = e.Done.In(timecheck.Location).Format("02.01.2006 15:04")
		}
		if h, ok := e.hours(); ok {
			hours = strings.Replace(strconv.FormatFloat(h, 'f', 1, 64), ".", ",", 1)
		}
		switch {
		case e.Discarded:
			state = tr(lang, "verworfen")
		case e.Running:
			state = tr(lang, "offen")
		case e.Done == nil && e.archived:
			state = tr(lang, "archiviert")
		default:
			state = tr(lang, "erledigt")
		}
		if cause == "" {
			cause = tr(lang, chamberNotGiven)
		}
		out = append(out, []string{names[e.Chamber], tr(lang, e.Kind), part, e.Title,
			e.Created.In(timecheck.Location).Format("02.01.2006 15:04"), done, hours, state, cause, outcome})
	}
	return head, out
}

func chamberDoc(title string, p chamberPeriod, head []string, rows [][]string) *office.Doc {
	table := &office.Table{Widths: []float64{35, 25, 25, 55, 28, 28, 18, 18, 45, 25}, Grid: true}
	add := func(vals []string, isHead bool) {
		row := office.Row{Head: isHead}
		for i, v := range vals {
			c := office.T(v)
			c.Paras[0].Bold = isHead
			// Gemeldet, Behoben (Datum) und Dauer (Zahl) kommen in Excel als Werte an, nicht als Text.
			c.Typed = !isHead && i >= 4 && i <= 6
			row.Cells = append(row.Cells, c)
		}
		table.Rows = append(table.Rows, row)
	}
	add(head, true)
	for _, r := range rows {
		add(r, false)
	}
	return &office.Doc{Title: title, Landscape: true, A3: true, Body: []office.Block{
		office.P(office.Para{Text: fmt.Sprintf("%s %s – %s", title, p.From.Format("02.01.2006"), p.To.Format("02.01.2006")), Bold: true, Size: 14}),
		{Table: table},
	}}
}

// loadListChamberFailures: Ausfälle je Kammer in den letzten 12 Monaten.
func loadListChamberFailures(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	r, err := h.areaRequest(ctx, uid, permChamberStats)
	if r == nil || err != nil {
		return []listItem(nil), err
	}
	now := time.Now()
	p := chamberPeriodOf(url.Values{}, now)
	data, err := h.chamberLoad(r, p)
	if err != nil {
		return nil, err
	}
	lang := ctxLang(ctx)
	rep := chamberEvaluate(data, p, now, lang)
	var out []listItem
	for _, c := range rep.Chambers {
		if c.Failures == 0 || len(out) >= widgetRows {
			continue
		}
		it := listItem{Icon: "ti-temperature", Title: c.Name, Sub: chamberFailSub(lang, c.Failures), URL: chamberStatsURL,
			Badge: strconv.Itoa(c.Failures), BadgeClass: "b-gray"}
		if c.Running > 0 {
			it.Sub = joinSub(it.Sub, tr(lang, "%d laufen noch", c.Running))
			it.BadgeClass = "b-red"
		}
		out = append(out, it)
	}
	return out, nil
}

func chamberFailSub(lang string, n int) string {
	if n == 1 {
		return tr(lang, "1 Ausfall in 12 Monaten")
	}
	return tr(lang, "%d Ausfälle in 12 Monaten", n)
}
