package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/modules/timetracking"
)

// Zeiten an Anlage, Fuhrpark, IT-Gerät und Vorgang (0.82.143): ein Baustein, ein Abruf
// (GET /time/ziel/{art}/{id}) für alle Ziele einer Zeitbuchung – Anlage (auch Fahrzeug, samt
// Unteranlagen), IT-Gerät, Störung, Ticket, Aufgabe, Wartungsauftrag. Entwurf
// 2026-12-09-zeit-auswertung-design.md.
//
// Wer den Datensatz sehen darf, sieht die Summe (Option A des Anwenders, 09.12.2026). Die
// Einzelbuchungen anderer Personen und die Aufschlüsselung je Person sieht nur, wer sie auch in
// /time sieht (timeScope/timeFilter.conds: „Zeiten aller sehen“ überall oder in der Abteilung der
// Buchung, Zeit-Administration, Vorgesetzte für Unterstellte); eigene Buchungen immer. Summe und
// Zeilen bauen auf derselben Zielbedingung (timeTargetConds) auf; nur die Zeilen und die Personen
// bekommen zusätzlich die Personensicht.

const (
	timeTargetPage     = 100 // Zeilen je Schritt
	timeTargetCSVLimit = timeCSVLimit
)

// timeTarget: wessen Zeit ausgewertet wird.
type timeTarget struct {
	Kind    string // "infra" | "it" | "fault" | "ticket" | "task" | "maintenance"
	ID      string
	Subtree bool // nur bei "infra": Unteranlagen einbeziehen
}

// timeTargetRecKinds: die Vorgangsarten, an denen Zeit hängt (time_entries.ref_type), samt Detailseite.
var timeTargetRecKinds = map[string]struct{ RefType, Detail string }{
	"fault":       {"fault", "/faults/"},
	"ticket":      {"ticket", "/tickets/"},
	"task":        {"task", "/tasks/"},
	"maintenance": {"maintenance", "/maintenance/tasks/"},
}

// parseTimeTarget: Art und Kennung der Adresse prüfen; Unteranlagen standardmäßig an, ausgeschaltet
// mit dem Formular (filtered=1 ohne children=1) oder children=0.
func parseTimeTarget(kind, id string, q url.Values) (timeTarget, bool) {
	t := timeTarget{Kind: kind, ID: id}
	if !bareUUIDRe.MatchString(id) {
		return timeTarget{}, false
	}
	switch kind {
	case "infra":
		t.Subtree = q.Get("children") == "1" || (q.Get("filtered") == "" && q.Get("children") != "0")
	case "it":
	default:
		if _, ok := timeTargetRecKinds[kind]; !ok {
			return timeTarget{}, false
		}
	}
	return t, true
}

// timeTargetRange: Zeitraum der Auswahl in der Ortszeit; from/to nil = ohne Grenze („Alles“).
type timeTargetRange struct {
	Key      string // month, year, all oder leer (frei von/bis)
	From, To *time.Time
	FromStr  string
	ToStr    string
}

// parseTimeTargetRange: ?range=month|year|all, sonst von/bis (JJJJ-MM-TT); Vorgabe „Alles“.
func parseTimeTargetRange(q url.Values, today time.Time) timeTargetRange {
	loc := workLocation
	var out timeTargetRange
	day := func(s string) *time.Time {
		t, err := time.ParseInLocation("2006-01-02", s, loc)
		if err != nil {
			return nil
		}
		return &t
	}
	if q.Get("von") != "" || q.Get("bis") != "" {
		out.From = day(q.Get("von"))
		if b := day(q.Get("bis")); b != nil {
			end := b.AddDate(0, 0, 1)
			out.To = &end
		}
		if out.From != nil {
			out.FromStr = out.From.Format("2006-01-02")
		}
		if out.To != nil {
			out.ToStr = out.To.AddDate(0, 0, -1).Format("2006-01-02")
		}
		return out
	}
	switch q.Get("range") {
	case "month":
		f := time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, loc)
		e := f.AddDate(0, 1, 0)
		out.Key, out.From, out.To = "month", &f, &e
	case "year":
		f := time.Date(today.Year(), 1, 1, 0, 0, 0, 0, loc)
		e := f.AddDate(1, 0, 0)
		out.Key, out.From, out.To = "year", &f, &e
	default:
		out.Key = "all"
	}
	return out
}

// timeTargetKeep: die Auswahl als Adressteil (ohne Seitenmarke) für „Weitere laden“, CSV und Link.
func (rg timeTargetRange) query() url.Values {
	v := url.Values{}
	switch {
	case rg.Key != "" && rg.Key != "all":
		v.Set("range", rg.Key)
	case rg.Key == "":
		if rg.FromStr != "" {
			v.Set("von", rg.FromStr)
		}
		if rg.ToStr != "" {
			v.Set("bis", rg.ToStr)
		}
	}
	return v
}

// timeRecScopeSets: je Art mit Anlage die Auswahl (Art, Kennung) der Vorgänge in der Anlagenliste $p.
// Dieselbe Tabelle wie die Bau-Sperre (timeRefInfra), damit beide Wege nie auseinanderlaufen; ein
// Test hält sie gegen die Arten der Datenbank (TestTimeRefInfraCoversAllKinds).
func timeRecScopeSets(p int) []string { return timeRecLockSets(p) }

// timeVisibleScope: die Anlagen des Teilbaums (root, auf Wunsch samt Unteranlagen), die die Person
// sieht – Abteilungssicht und Bau-Sperre wie „vis“ im Reiter „Vorgänge“ (infraRecordsCTE). Eine
// Summe darf keine fremde oder gesperrte Unteranlage verraten: Sie fehlt einfach, ohne Hinweis.
// Jeder Fehler wird zurückgegeben (nie „alles sichtbar“).
func (h *Handler) timeVisibleScope(ctx context.Context, q timeQuerier, r *http.Request, root string, subtree bool) ([]string, error) {
	if h.db == nil {
		return nil, errors.New("keine Datenbank")
	}
	cond, sargs := sightInfraCond(h.requestScope(r), "x", 2)
	if cond == "" {
		cond = "TRUE"
	}
	if q == nil {
		q = h.db
	}
	rows, err := q.Query(ctx, `WITH RECURSIVE`+infraScopeCTE+`
		SELECT x.infrastructure_id::text FROM (SELECT id AS infrastructure_id FROM scope) x WHERE `+cond,
		append([]any{root, subtree}, sargs...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// timeTargetConds: die Zielbedingung auf Alias „te“ (ohne Personensicht); args läuft weiter.
//   - infra: Buchungen mit eigener Anlage im sichtbaren Teilbaum oder – ohne eigene Anlage – an einem
//     Vorgang, der dort liegt; „Sonstiges“ (Kostenstelle) ist keine Arbeit an der Anlage und zählt nicht.
//   - it: das Gerät selbst (target_kind it_asset).
//   - Vorgangsart: der Vorgang (ref_type, ref_id).
func (h *Handler) timeTargetConds(ctx context.Context, q timeQuerier, r *http.Request, t timeTarget, args *[]any) ([]string, error) {
	add := func(v any) int {
		*args = append(*args, v)
		return len(*args)
	}
	switch t.Kind {
	case "infra":
		ids, err := h.timeVisibleScope(ctx, q, r, t.ID, t.Subtree)
		if err != nil {
			return nil, err
		}
		p := add(ids)
		return []string{fmt.Sprintf(`((te.infrastructure_id = ANY($%[1]d::uuid[]) OR (te.infrastructure_id IS NULL
			AND (te.ref_type::text, te.ref_id) IN (%[2]s))) AND COALESCE(te.target_kind, '') <> 'other')`,
			p, strings.Join(timeRecScopeSets(p), " UNION ALL "))}, nil
	case "it":
		return []string{fmt.Sprintf("(te.it_asset_id = $%d::uuid AND te.target_kind = 'it_asset')", add(t.ID))}, nil
	}
	k, ok := timeTargetRecKinds[t.Kind]
	if !ok {
		return nil, errors.New("unbekannte Art")
	}
	a, b := add(k.RefType), add(t.ID)
	return []string{fmt.Sprintf("(te.ref_type::text = $%d AND te.ref_id = $%d::uuid)", a, b)}, nil
}

// timeTargetDoneSQL: Buchungen, die in die Summe zählen (beendet und bestätigt).
const timeTargetDoneSQL = "te.ended_at IS NOT NULL AND te.duration_min IS NOT NULL AND NOT te.pending"

// timeTargetRangeConds: Zeitraum nach started_at in der Ortszeit (Datumsgrenzen als Zeitpunkte).
func timeTargetRangeConds(rg timeTargetRange, args *[]any) []string {
	var out []string
	if rg.From != nil {
		*args = append(*args, *rg.From)
		out = append(out, fmt.Sprintf("te.started_at >= $%d", len(*args)))
	}
	if rg.To != nil {
		*args = append(*args, *rg.To)
		out = append(out, fmt.Sprintf("te.started_at < $%d", len(*args)))
	}
	return out
}

// timeMonthSum: Minuten je Monat (Ortszeit).
type timeMonthSum struct {
	Label string // „12/2026“
	Min   int
	Text  string
	Pct   int
}

// timeKindSum: Minuten je Ziel-Art (nur bei Anlagen).
type timeKindSum struct {
	Key, Label string
	Min        int
	Text       string
	Pct        int
}

// timeQuerier: Pool oder Transaktion – die Abfragen des Bausteins laufen in einer Transaktion
// (REPEATABLE READ), damit Summe, Monate, Ziele und Personen denselben Stand lesen.
type timeQuerier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// timeTargetJoined: Quelle mit den Verknüpfungen, die die Personensicht (timeFilter.conds) braucht.
const timeTargetJoined = "time_entries te JOIN users u ON u.id = te.user_id LEFT JOIN infrastructure i ON i.id = te.infrastructure_id LEFT JOIN cost_activities a ON a.id = te.activity_id"

// timeTargetSums: Summe und Aufschlüsselung (nur beendete, bestätigte Buchungen; laufende und
// unbestätigte als Zähler).
type timeTargetSums struct {
	Min, Count, People int
	First, Last        *time.Time
	Running, Pending   int
	ByMonth            []timeMonthSum
	ByTarget           []timeKindSum
}

// loadTimeTargetSums: Summe, Zähler, je Monat und – bei Anlagen – je Ziel. Ohne Personensicht.
func (h *Handler) loadTimeTargetSums(ctx context.Context, q timeQuerier, t timeTarget, conds []string, args []any) (timeTargetSums, error) {
	var s timeTargetSums
	where := strings.Join(conds, " AND ")
	from := "time_entries te"
	if t.Kind == "meta" { // Zähler unter der Personensicht
		from = timeTargetJoined
	}
	err := q.QueryRow(ctx, `SELECT COALESCE(SUM(te.duration_min) FILTER (WHERE `+timeTargetDoneSQL+`), 0)::int,
		COUNT(*) FILTER (WHERE `+timeTargetDoneSQL+`)::int,
		COUNT(DISTINCT te.user_id) FILTER (WHERE `+timeTargetDoneSQL+`)::int,
		MIN(te.started_at) FILTER (WHERE `+timeTargetDoneSQL+`), MAX(te.started_at) FILTER (WHERE `+timeTargetDoneSQL+`),
		COUNT(*) FILTER (WHERE te.ended_at IS NULL AND NOT te.pending)::int,
		COUNT(*) FILTER (WHERE te.pending)::int
		FROM `+from+` WHERE `+where, args...).
		Scan(&s.Min, &s.Count, &s.People, &s.First, &s.Last, &s.Running, &s.Pending)
	if err != nil {
		return s, err
	}
	margs := append(append([]any{}, args...), workLocation.String())
	rows, err := q.Query(ctx, `SELECT to_char(te.started_at AT TIME ZONE $`+strconv.Itoa(len(margs))+`::text, 'YYYY-MM') AS m,
		SUM(te.duration_min)::int FROM `+from+` WHERE `+where+` AND `+timeTargetDoneSQL+` GROUP BY m ORDER BY m`, margs...)
	if err != nil {
		return s, err
	}
	defer rows.Close()
	max := 0
	for rows.Next() {
		var key string
		var m timeMonthSum
		if err := rows.Scan(&key, &m.Min); err != nil {
			return s, err
		}
		if len(key) == 7 {
			m.Label = key[5:] + "/" + key[:4]
		}
		m.Text = durationText(m.Min)
		if m.Min > max {
			max = m.Min
		}
		s.ByMonth = append(s.ByMonth, m)
	}
	if err := rows.Err(); err != nil {
		return s, err
	}
	rows.Close()
	for i := range s.ByMonth {
		s.ByMonth[i].Pct = pctOf(s.ByMonth[i].Min, max)
	}
	// neueste Monate zuerst
	for i, j := 0, len(s.ByMonth)-1; i < j; i, j = i+1, j-1 {
		s.ByMonth[i], s.ByMonth[j] = s.ByMonth[j], s.ByMonth[i]
	}
	if t.Kind != "infra" {
		return s, nil
	}
	// nach Ziel: Arbeit an der Anlage | Vorgänge der Anlage | IT-Geräte an der Anlage – die Zeilen
	// ergeben zusammen genau die Summe
	trows, err := q.Query(ctx, `SELECT CASE WHEN te.target_kind = 'it_asset' THEN 'it' WHEN te.target_kind = 'plant' THEN 'plant' ELSE 'rec' END AS k,
		SUM(te.duration_min)::int FROM time_entries te WHERE `+where+` AND `+timeTargetDoneSQL+` GROUP BY k`, args...)
	if err != nil {
		return s, err
	}
	defer trows.Close()
	got := map[string]int{}
	for trows.Next() {
		var k string
		var n int
		if err := trows.Scan(&k, &n); err != nil {
			return s, err
		}
		got[k] = n
	}
	if err := trows.Err(); err != nil {
		return s, err
	}
	max = 0
	for _, k := range []struct{ Key, Label string }{{"plant", "Arbeit an der Anlage"}, {"rec", "Vorgänge der Anlage"}, {"it", "IT-Geräte an der Anlage"}} {
		n := got[k.Key]
		if n > max {
			max = n
		}
		s.ByTarget = append(s.ByTarget, timeKindSum{Key: k.Key, Label: k.Label, Min: n, Text: durationText(n)})
	}
	for i := range s.ByTarget {
		s.ByTarget[i].Pct = pctOf(s.ByTarget[i].Min, max)
	}
	return s, nil
}

func pctOf(n, max int) int {
	if max <= 0 || n <= 0 {
		return 0
	}
	p := n * 100 / max
	if p < 2 {
		p = 2
	}
	return p
}

// timePersonShare: Summe einer sichtbaren Person.
type timePersonShare struct {
	Name, Text string
	Min, Pct   int
	id         string
	Split      *TimeSplitView
}

// loadTimeTargetPeople: Summe je sichtbarer Person (nur mit Einzelrecht – der Aufrufer prüft
// f.others()) und die Restsumme der nicht einsehbaren Personen: Gesamtsumme minus sichtbare.
func (h *Handler) loadTimeTargetPeople(ctx context.Context, q timeQuerier, f timeFilter, t timeTarget, rg timeTargetRange, r *http.Request, total int) ([]timePersonShare, int, error) {
	var args []any
	conds, err := h.timeTargetConds(ctx, q, r, t, &args)
	if err != nil {
		return nil, 0, err
	}
	conds = append(conds, timeTargetRangeConds(rg, &args)...)
	conds = append(conds, f.conds("te", &args, true)...)
	rows, err := q.Query(ctx, `SELECT TRIM(u.first_name || ' ' || u.last_name), COALESCE(SUM(te.duration_min), 0)::int, te.user_id::text
		FROM time_entries te JOIN users u ON u.id = te.user_id LEFT JOIN infrastructure i ON i.id = te.infrastructure_id
		LEFT JOIN cost_activities a ON a.id = te.activity_id
		WHERE `+strings.Join(conds, " AND ")+` AND `+timeTargetDoneSQL+` GROUP BY te.user_id, u.first_name, u.last_name`, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []timePersonShare
	seen, max := 0, 0
	for rows.Next() {
		var p timePersonShare
		if err := rows.Scan(&p.Name, &p.Min, &p.id); err != nil {
			return nil, 0, err
		}
		p.Text = durationText(p.Min)
		seen += p.Min
		if p.Min > max {
			max = p.Min
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Min != out[j].Min {
			return out[i].Min > out[j].Min
		}
		return out[i].Name < out[j].Name
	})
	for i := range out {
		out[i].Pct = pctOf(out[i].Min, max)
	}
	rest := total - seen
	if rest < 0 {
		rest = 0
	}
	return out, rest, nil
}

// timeAfter: Seitenmarke „Beginn|Kennung“ der letzten gezeigten Buchung.
type timeAfter struct {
	At *time.Time
	ID string
}

func (m timeAfter) String() string { return m.At.UTC().Format(time.RFC3339Nano) + "|" + m.ID }

func parseTimeAfter(s string) timeAfter {
	p := strings.Split(s, "|")
	if len(p) != 2 || !bareUUIDRe.MatchString(p[1]) {
		return timeAfter{}
	}
	at, err := time.Parse(time.RFC3339Nano, p[0])
	if err != nil {
		return timeAfter{}
	}
	return timeAfter{At: &at, ID: p[1]}
}

// loadTimeTargetRows: Einzelbuchungen – Zielbedingung, Zeitraum und die Personensicht von /time –,
// neueste zuerst, nach der Seitenmarke; limit+1 = „mehr da?“.
func (h *Handler) loadTimeTargetRows(ctx context.Context, r *http.Request, f timeFilter, t timeTarget, rg timeTargetRange, after timeAfter, limit int) ([]timeListRow, error) {
	var args []any
	where, err := h.timeTargetConds(ctx, nil, r, t, &args)
	if err != nil {
		return nil, err
	}
	where = append(where, timeTargetRangeConds(rg, &args)...)
	where = append(where, f.conds("te", &args, true)...)
	if after.At != nil {
		args = append(args, *after.At, after.ID)
		where = append(where, fmt.Sprintf("(te.started_at, te.id) < ($%d::timestamptz, $%d::uuid)", len(args)-1, len(args)))
	}
	args = append(args, limit)
	sel := strings.Replace(timeListSelect, "COALESCE(TRIM(a.number || ' ' || a.name), '')",
		"COALESCE(TRIM(a.number || ' ' || a.name), ''), false", 1)
	rows, err := h.db.Query(ctx, sel+" WHERE "+strings.Join(where, " AND ")+
		" ORDER BY te.started_at DESC, te.id DESC LIMIT $"+strconv.Itoa(len(args)), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []timeListRow
	for rows.Next() {
		e := &timetracking.TimeEntry{}
		var row timeListRow
		if err := rows.Scan(&e.ID, &e.UserID, &e.RefType, &e.RefID, &e.Description,
			&e.StartedAt, &e.EndedAt, &e.DurationMin, &e.CreatedAt,
			&e.InfrastructureID, &e.InfraName, &e.UserName, &e.Pending, &e.PendingFrom, &e.TargetKind, &e.ITAssetID,
			&row.origin, &row.archived, &row.actID, &row.actName, &row.edit); err != nil {
			return nil, err
		}
		row.e = e
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	h.maskTimeRows(r, out)
	return out, nil
}

// ── Anzeige ──

// timeTargetRow: eine Einzelbuchung im Baustein.
type timeTargetRow struct {
	Date, Span, Dur, Person, Text string
	Kind, TargetURL, Path         string // Ziel der Buchung (bei Anlagen: Vorgang, Gerät, Anlage)
	Running, Pending              bool
	Free                          string // davon produktionsfrei (leer = keine)
}

// TimeTargetView: Daten der Fragmente „time-target-results“ und „time-target-more“.
type TimeTargetView struct {
	Lang   string
	Kind   string
	ID     string
	Failed bool // Laden gescheitert: nur Meldung

	TotalStr    string
	Split       *TimeSplitView // Aufteilung der Summe nach Produktionszeit
	HasData     bool // irgendeine zählende oder sichtbare laufende/unbestätigte Buchung
	Limited     bool // nur Summe, Monats- und Zielwerte; keine Personenzahl, keine Daten, keine Fremdzähler
	Count       int
	People      int
	FirstLast   string
	Running     int
	Pending     int
	Months      []timeMonthSum
	ByTarget    []timeKindSum
	PeopleRows  []timePersonShare
	RestStr     string // „weitere Personen (nicht einsehbar)“: Restsumme, leer = keine
	OwnOnly     bool   // sieht nur eigene Buchungen
	ShowTarget  bool   // Spalte „Ziel“ (bei Anlagen)
	Subtree     bool
	ShowSubtree bool
	Range       string // month, year, all, leer = frei
	From, To    string
	Rows        []timeTargetRow
	Shown       int
	MoreURL     string
	Next        bool   // nur weitere Zeilen
	OpenURL     string // „In Zeitbuchungen öffnen“
	OpenCapped  bool   // Zeitraum auf das laufende Jahr gekürzt
	CSVURL      string
	BaseURL     string // Adresse des Fragments
}

// Language für die Übersetzung im Fragment.
func (v *TimeTargetView) Language() string { return v.Lang }

// timeTargetViewOK: darf die Person dieses Ziel sehen? Anlage wie der Reiter „Vorgänge“, IT-Gerät
// wie die Detailseite, Vorgang wie die Kurzansicht (Abteilung und Ansichtsrecht).
func (h *Handler) timeTargetViewOK(r *http.Request, t timeTarget) bool {
	switch t.Kind {
	case "infra":
		return h.canViewInfra(r) && h.hasPermRec(r, "infrastructure.view", "infrastructure", t.ID)
	case "it":
		return h.canViewITRec(r, t.ID)
	}
	k, ok := workKinds[t.Kind]
	if !ok {
		return false
	}
	if s := h.requestScope(r); s != nil && !h.recordInScope(r.Context(), s, k.Module, t.ID) {
		return false
	}
	return h.canViewRec(r, k.Module, t.ID)
}

// timeTargetPrepare: Adresse lesen, Sicht prüfen, Auswahl und Personensicht bereitstellen.
// ok=false: die Antwort ist schon geschrieben.
func (h *Handler) timeTargetPrepare(w http.ResponseWriter, r *http.Request) (t timeTarget, rg timeTargetRange, f timeFilter, ok bool) {
	t, valid := parseTimeTarget(chi.URLParam(r, "kind"), chi.URLParam(r, "id"), r.URL.Query())
	if !valid || h.db == nil {
		http.NotFound(w, r)
		return
	}
	if !h.timeTargetViewOK(r, t) {
		http.Error(w, "keine berechtigung (Datensatz ansehen)", http.StatusForbidden)
		return
	}
	rg = parseTimeTargetRange(r.URL.Query(), listToday())
	if err := h.timeScope(r, &f); err != nil {
		componentLog("zeit").Error().Err(err).Str("ziel", t.Kind).Msg("sichtbarkeit der zeiten am ziel")
		h.timeTargetFail(w, r, t)
		return
	}
	return t, rg, f, true
}

// timeTargetFail: „Die Zeiten konnten nicht geladen werden“ – nie eine leere Summe.
func (h *Handler) timeTargetFail(w http.ResponseWriter, r *http.Request, t timeTarget) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusInternalServerError)
	h.renderFragment(w, "time-target-results", &TimeTargetView{Lang: h.requestLang(r), Kind: t.Kind, ID: t.ID, Failed: true})
}

// timeTargetBase: Adresse des Fragments.
func timeTargetBase(t timeTarget) string {
	return "/time/ziel/" + url.PathEscape(t.Kind) + "/" + url.PathEscape(t.ID)
}

// timeTargetRows: Zeilen für die Anzeige (Zeit, Person, Ziel mit Link und Pfad).
func (h *Handler) timeTargetRows(r *http.Request, lang string, t timeTarget, rows []timeListRow, splits map[string]timeSplit) []timeTargetRow {
	paths := infraPathByID(h.infraTreeFor(r))
	out := make([]timeTargetRow, 0, len(rows))
	for _, row := range rows {
		e := row.e
		st := e.StartedAt.In(workLocation)
		x := timeTargetRow{Date: st.Format("02.01.2006"), Person: e.UserName, Text: e.DisplayTitle(),
			Running: e.EndedAt == nil && !e.Pending, Pending: e.Pending}
		x.Span = st.Format("15:04")
		if e.EndedAt != nil {
			x.Span += "–" + e.EndedAt.In(workLocation).Format("15:04")
		}
		if e.DurationMin != nil {
			x.Dur = tr(lang, entryDurationText(*e.DurationMin))
		}
		if s := splits[e.ID]; s.FreeMin() > 0 {
			x.Free = durationText(s.FreeMin())
		}
		if t.Kind == "infra" {
			x.Kind = tr(lang, timeEntryTypeLabel(e))
			x.Path = paths[derefStr(e.InfrastructureID)]
			switch {
			case e.TargetKind != nil && *e.TargetKind == "it_asset" && e.ITAssetID != nil:
				x.TargetURL = "/it/" + *e.ITAssetID
			default:
				if k, ok := timeTargetRecKinds[string(e.RefType)]; ok && (e.TargetKind == nil || *e.TargetKind == "") {
					x.TargetURL = k.Detail + e.RefID
				}
			}
		}
		out = append(out, x)
	}
	return out
}

// TimeTargetWeb: GET /time/ziel/{art}/{id} – Fragment (htmx), mit ?after= weitere Zeilen.
func (h *Handler) TimeTargetWeb(w http.ResponseWriter, r *http.Request) {
	t, rg, f, ok := h.timeTargetPrepare(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	q := r.URL.Query()
	after := parseTimeAfter(q.Get("after"))
	v := &TimeTargetView{Lang: h.requestLang(r), Kind: t.Kind, ID: t.ID, BaseURL: timeTargetBase(t),
		Subtree: t.Subtree, ShowSubtree: t.Kind == "infra", ShowTarget: t.Kind == "infra",
		Range: rg.Key, From: rg.FromStr, To: rg.ToStr, OwnOnly: !f.others(), Next: after.At != nil}
	if v.Next {
		v.Shown, _ = strconv.Atoi(q.Get("shown"))
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")

	if !v.Next {
		err := h.timeTargetSummary(ctx, r, f, t, rg, v)
		if err != nil {
			componentLog("zeit").Error().Err(err).Str("ziel", t.Kind).Str("id", t.ID).Msg("zeiten am ziel laden")
			h.timeTargetFail(w, r, t)
			return
		}
	}
	rows, err := h.loadTimeTargetRows(ctx, r, f, t, rg, after, timeTargetPage+1)
	if err != nil {
		componentLog("zeit").Error().Err(err).Str("ziel", t.Kind).Str("id", t.ID).Msg("zeitbuchungen am ziel laden")
		h.timeTargetFail(w, r, t)
		return
	}
	more := len(rows) > timeTargetPage
	if more {
		rows = rows[:timeTargetPage]
	}
	splits, err := h.timeRowSplits(ctx, rows)
	if err != nil {
		componentLog("zeit").Error().Err(err).Str("ziel", t.Kind).Str("id", t.ID).Msg("zeitbuchungen am ziel nach produktionszeit teilen")
		h.timeTargetFail(w, r, t)
		return
	}
	v.Rows = h.timeTargetRows(r, v.Lang, t, rows, splits.ByID)
	v.Shown += len(v.Rows)
	if more {
		last := rows[len(rows)-1].e
		nq := rg.query()
		if !t.Subtree && t.Kind == "infra" {
			nq.Set("filtered", "1")
		} else if t.Kind == "infra" {
			nq.Set("children", "1")
		}
		nq.Set("after", timeAfter{At: &last.StartedAt, ID: last.ID}.String())
		nq.Set("shown", strconv.Itoa(v.Shown))
		v.MoreURL = v.BaseURL + "?" + nq.Encode()
	}
	if !v.Next {
		v.OpenURL, v.OpenCapped = h.timeTargetOpenURL(t, rg)
		cq := rg.query()
		if t.Kind == "infra" && !t.Subtree {
			cq.Set("filtered", "1")
		}
		v.CSVURL = v.BaseURL + "/csv"
		if s := cq.Encode(); s != "" {
			v.CSVURL += "?" + s
		}
	}
	if v.Next {
		h.renderFragment(w, "time-target-more", v)
		return
	}
	h.renderFragment(w, "time-target-results", v)
}

func (v *TimeTargetView) fillSums(s timeTargetSums) {
	v.TotalStr = durationText(s.Min)
	v.Count, v.People, v.Running, v.Pending = s.Count, s.People, s.Running, s.Pending
	v.Months, v.ByTarget = s.ByMonth, s.ByTarget
	if s.First != nil && s.Last != nil {
		a, b := s.First.In(workLocation).Format("02.01.2006"), s.Last.In(workLocation).Format("02.01.2006")
		v.FirstLast = a
		if a != b {
			v.FirstLast = a + " – " + b
		}
	}
}

// timeTargetOpenURL: Adresse in /time mit demselben Ziel und Zeitraum. Ein Zeitraum über 366 Tage
// (oder ohne Grenze) wird auf das laufende Jahr gekürzt – /time lässt nicht mehr zu; capped = gekürzt.
func (h *Handler) timeTargetOpenURL(t timeTarget, rg timeTargetRange) (string, bool) {
	q := url.Values{}
	switch t.Kind {
	case "infra":
		q.Set("anlage", t.ID)
		if !t.Subtree {
			q.Set("ohne_unter", "1")
		}
	case "it":
		q.Set("it", t.ID)
	default:
		q.Set("vorgang", t.Kind+":"+t.ID)
	}
	today := listToday()
	from, to := rg.From, rg.To
	capped := false
	if from == nil || to == nil || to.Sub(*from) > timeMaxDays*24*time.Hour {
		a := time.Date(today.Year(), 1, 1, 0, 0, 0, 0, workLocation)
		e := a.AddDate(1, 0, 0)
		from, to = &a, &e
		capped = rg.Key != "year"
	}
	q.Set("von", from.Format("2006-01-02"))
	q.Set("bis", to.AddDate(0, 0, -1).Format("2006-01-02"))
	return "/time?" + q.Encode(), capped
}

// TimeTargetCSV: GET /time/ziel/{art}/{id}/csv – genau die einsehbaren Zeilen des Bausteins,
// höchstens timeCSVLimit; mehr: Fehlermeldung statt Abschneiden.
func (h *Handler) TimeTargetCSV(w http.ResponseWriter, r *http.Request) {
	t, rg, f, ok := h.timeTargetPrepare(w, r)
	if !ok {
		return
	}
	rows, err := h.loadTimeTargetRows(r.Context(), r, f, t, rg, timeAfter{}, timeTargetCSVLimit+1)
	if err != nil {
		componentLog("zeit").Error().Err(err).Str("ziel", t.Kind).Msg("zeiten am ziel exportieren")
		http.Error(w, "Die Daten konnten nicht geladen werden.", http.StatusInternalServerError)
		return
	}
	if len(rows) > timeTargetCSVLimit {
		http.Error(w, fmt.Sprintf("Mehr als %d Zeitbuchungen – bitte den Zeitraum enger stellen und erneut exportieren.", timeTargetCSVLimit), http.StatusRequestEntityTooLarge)
		return
	}
	paths := infraPathByID(h.infraTreeFor(r))
	splits, err := h.timeRowSplits(r.Context(), rows)
	if err != nil {
		componentLog("zeit").Error().Err(err).Str("ziel", t.Kind).Msg("zeiten am ziel nach produktionszeit teilen")
		http.Error(w, "Die Daten konnten nicht geladen werden.", http.StatusInternalServerError)
		return
	}
	factors := h.timeFactors(r.Context())
	recs := make([][]string, 0, len(rows))
	for _, row := range rows {
		e := row.e
		st := e.StartedAt.In(workLocation)
		end, dur, pend := "", "", ""
		if e.EndedAt != nil {
			end = e.EndedAt.In(workLocation).Format("15:04")
		}
		if e.DurationMin != nil {
			dur = strconv.Itoa(*e.DurationMin)
		}
		if e.Pending {
			pend = "ja"
		}
		infra := paths[derefStr(e.InfrastructureID)]
		if infra == "" {
			infra = "–"
		}
		recs = append(recs, []string{st.Format("2006-01-02"), st.Format("15:04"), end, dur, e.UserName, timeEntryTypeLabel(e), e.DisplayTitle(), infra, pend})
		recs[len(recs)-1] = append(recs[len(recs)-1], timeSplitCSVCells(splits.ByID, e.ID, factors)...)
	}
	writeListCSV(w, fmt.Sprintf("zeitbuchungen_%s_%s.csv", t.Kind, time.Now().In(workLocation).Format("2006-01-02")),
		append([]string{"Datum", "Beginn", "Ende", "Dauer (Min)", "Person", "Art", "Beschreibung", "Anlage", "Unbestätigt"}, timeSplitCSVHead...), recs)
}

// timeTargetCount: Zahl am Reiter „Zeit“ einer Vorgangsseite – beendete, bestätigte Buchungen, nicht
// personenbezogen (gleiche Zielbedingung wie die Summe). Nicht ladbar: -1 (der Reiter zeigt dann keine Zahl).
func (h *Handler) timeTargetCount(r *http.Request, kind, id string) int {
	if h.db == nil {
		return -1
	}
	t, ok := parseTimeTarget(kind, id, nil)
	if !ok {
		return -1
	}
	var args []any
	conds, err := h.timeTargetConds(r.Context(), nil, r, t, &args)
	if err == nil {
		// nur Buchungen, die die Person auch in den Einzelzeilen sieht (ohne Einzelrecht: die EIGENEN Buchungen,
		// die sie immer sieht) – keine Zahl fremder Buchungen
		var f timeFilter
		if err = h.timeScope(r, &f); err == nil {
			conds = append(conds, f.conds("te", &args, true)...)
		}
	}
	if err == nil {
		var n int
		if err = h.db.QueryRow(r.Context(), `SELECT COUNT(*)::int FROM `+timeTargetJoined+` WHERE `+strings.Join(conds, " AND ")+` AND `+timeTargetDoneSQL, args...).Scan(&n); err == nil {
			return n
		}
	}
	componentLog("zeit").Warn().Err(err).Str("ziel", kind).Msg("zeiten am reiter zählen")
	return -1
}

// timeTargetSummary: Summe, Monats- und Zielwerte für jeden mit Sicht auf den Datensatz (Regel A);
// Buchungs- und Personenzahl, Datumsbereich, Statuszähler und die Aufteilung je Person nur mit
// Einzelrecht (f.others()) und dann mit demselben Sichtfilter wie die Einzelzeilen (f.conds). Ohne
// Einzelrecht bleibt es immer bei der Summe – kein Vergleich mit eigenen Zählern. Alles in einer
// Transaktion (REPEATABLE READ).
func (h *Handler) timeTargetSummary(ctx context.Context, r *http.Request, f timeFilter, t timeTarget, rg timeTargetRange, v *TimeTargetView) error {
	tx, err := h.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var args []any
	conds, err := h.timeTargetConds(ctx, tx, r, t, &args)
	if err != nil {
		return err
	}
	conds = append(conds, timeTargetRangeConds(rg, &args)...)
	s, err := h.loadTimeTargetSums(ctx, tx, t, conds, args)
	if err != nil {
		return err
	}
	v.fillSums(s)
	all, err := h.loadTimeSplits(ctx, tx, conds, args)
	if err != nil {
		return err
	}
	factors := h.timeFactors(ctx)
	if s.Min > 0 {
		v.Split = splitView(all.Total, factors)
	}
	v.Limited = !f.others()
	// HasData hängt nie an der ungefilterten Zahl fremder Buchungen: Summe > 0, sonst eigene Zeilen (.Rows)
	v.HasData = s.Min > 0
	if v.Limited {
		v.Count, v.People, v.FirstLast, v.Running, v.Pending = 0, 0, "", 0, 0
		return nil
	}
	// sichtbare Buchungen: dieselbe Personensicht wie die Einzelzeilen
	vargs := append([]any{}, args...)
	vconds := append(append([]string{}, conds...), f.conds("te", &vargs, true)...)
	vs, err := h.loadTimeTargetSums(ctx, tx, timeTarget{Kind: "meta"}, vconds, vargs)
	if err != nil {
		return err
	}
	v.Count, v.People, v.Running, v.Pending = vs.Count, vs.People, vs.Running, vs.Pending
	v.FirstLast = ""
	if vs.First != nil && vs.Last != nil {
		a, b := vs.First.In(workLocation).Format("02.01.2006"), vs.Last.In(workLocation).Format("02.01.2006")
		v.FirstLast = a
		if a != b {
			v.FirstLast = a + " – " + b
		}
	}
	v.HasData = v.HasData || v.Count > 0 || v.Running > 0 || v.Pending > 0
	if s.Count > 0 {
		var rest int
		if v.PeopleRows, rest, err = h.loadTimeTargetPeople(ctx, tx, f, t, rg, r, s.Min); err != nil {
			return err
		}
		if rest > 0 {
			v.RestStr = durationText(rest)
		}
		// je Person mit demselben Sichtfilter wie die Summe je Person
		visArgs := append([]any{}, args...)
		visConds := append(append([]string{}, conds...), f.conds("te", &visArgs, true)...)
		vis, err := h.loadTimeSplits(ctx, tx, visConds, visArgs)
		if err != nil {
			return err
		}
		for i := range v.PeopleRows {
			v.PeopleRows[i].Split = splitView(vis.ByUser[v.PeopleRows[i].id], factors)
		}
	}
	return nil
}
