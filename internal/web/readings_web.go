package web

// Anlagenwerte: Verlauf am Anlagenstamm (Reiter „Messwerte“), Handeintrag, Messangaben am Feld und je
// Anlage, automatische Tickets bei Grenzverletzung. Kern: internal/core/readings.

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	recorigin "pdh/internal/core/origin"
	"pdh/internal/core/readings"
	"pdh/internal/modules/maintenance"
	"pdh/internal/modules/tickets"
)

const (
	permReadings           = "infrastructure.readings"
	keyReadingsTicketGroup = readings.SettingTicketGroup
	readingsOriginLabel    = "Anlagenwerte"
	readingsShown          = 30
)

func (h *Handler) mayEnterReadings(r *http.Request, infraID string) bool {
	return h.hasPermRec(r, permReadings, "infrastructure", infraID) || h.hasPermRec(r, "infrastructure.edit", "infrastructure", infraID)
}

func (h *Handler) maySeeReadings(r *http.Request, infraID string) bool {
	return bareUUIDRe.MatchString(infraID) && h.canViewInfra(r) && h.hasPermRec(r, "infrastructure.view", "infrastructure", infraID) &&
		!h.constructionSight(r).Locked(strings.ToLower(infraID)) // auch /maintenance/measure-fields?infra=
}

// prevHidden: Vorwerte verbergen – gesperrte Anlagen (Bau) immer, Stationen eines Rundgangs auch dann,
// wenn die Abteilung der Person sie nicht zeigt.
func (h *Handler) prevHidden(r *http.Request) maintenance.PrevHidden {
	cs, scope := h.constructionSight(r), h.requestScope(r)
	seen := map[string]bool{}
	return func(infraID string, station bool) bool {
		infraID = strings.ToLower(infraID)
		if cs.Locked(infraID) {
			return true
		}
		if !station {
			return false
		}
		if v, ok := seen[infraID]; ok {
			return !v
		}
		cond, args := sightInfraCond(scope, "i", 1)
		visible := cond == ""
		if !visible {
			err := h.db.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM infrastructure i WHERE i.id = $1::uuid AND `+cond+`)`,
				append([]any{infraID}, args...)...).Scan(&visible)
			if err != nil {
				componentLog("anlagenwerte").Error().Err(err).Msg("sicht auf die station")
				visible = false
			}
		}
		seen[infraID] = visible
		return !visible
	}
}

// stepContext: Kontext zum Lesen und Speichern der Prüfpunkte.
func (h *Handler) stepContext(r *http.Request) context.Context {
	return maintenance.WithPrevHidden(r.Context(), h.prevHidden(r))
}

func (h *Handler) mayResetMeter(r *http.Request) func(string) bool {
	return func(infraID string) bool { return h.mayEnterReadings(r, infraID) }
}

// MeasureAccess: dieselben Regeln für die Schnittstelle /api/v1/maintenance.
func (h *Handler) MeasureAccess(r *http.Request) (context.Context, func(string) bool) {
	req, code, _ := h.apiReq(r, apiNoPerm)
	if code != 0 {
		return maintenance.WithPrevHidden(r.Context(), func(string, bool) bool { return true }), nil
	}
	return h.stepContext(req), h.mayResetMeter(req)
}

// infraReadingsTab: Die Anlage hat Messgrößen (Reiter „Messwerte“).
func (h *Handler) infraReadingsTab(r *http.Request, infraID string) bool {
	if !h.maySeeReadings(r, infraID) {
		return false
	}
	cs, err := readings.Configs(r.Context(), h.db, infraID, true)
	if err != nil {
		componentLog("anlagenwerte").Error().Err(err).Msg("messgrößen laden")
		return false
	}
	if len(cs) > 0 {
		return true
	}
	// Ohne Messgröße zeigt der Reiter, wer bearbeiten darf, das Hinzufügen von Messwerten.
	return h.hasPermRec(r, "infrastructure.edit", "infrastructure", infraID)
}

// measureCandidate: ein Feld im Stamm der Anlage, das als Messwert aufgenommen werden kann.
type measureCandidate struct {
	FieldID, Name, SetName, Kind, Unit string
}

// measureCandidates: Felder (Zahl, Auswahl, Ankreuzfeld) der Feldsätze der Anlage, die noch keine
// Messgröße an dieser Anlage sind. fieldID != "" prüft genau dieses Feld (für das Speichern).
func (h *Handler) measureCandidates(ctx context.Context, infraID, fieldID string) []measureCandidate {
	rows, err := h.db.Query(ctx, `SELECT f.id::text, f.name, fs.name, f.field_type, f.unit
		FROM infrastructure i
		JOIN field_sets fs ON fs.module = 'infrastructure' AND fs.active
			AND (fs.auto_match = '*' OR (fs.auto_match <> '' AND lower(fs.auto_match) = lower(i.type::text))
				OR EXISTS (SELECT 1 FROM record_field_sets r WHERE r.field_set_id = fs.id AND r.module = 'infrastructure' AND r.record_id = i.id))
		JOIN field_defs f ON f.field_set_id = fs.id AND f.active AND f.field_type IN ('number', 'select', 'checkbox')
		LEFT JOIN field_measures m ON m.field_id = f.id
		LEFT JOIN infra_measures o ON o.infrastructure_id = i.id AND o.field_id = f.id
		WHERE i.id = $1::uuid AND ($2 = '' OR f.id::text = $2)
			AND (m.field_id IS NULL OR (m.active AND m.opt_in AND NOT COALESCE(o.picked, false)))
		ORDER BY lower(fs.name), f.sort_order, lower(f.name)`, infraID, strings.ToLower(fieldID))
	if err != nil {
		componentLog("anlagenwerte").Error().Err(err).Msg("felder zum aufnehmen laden")
		return nil
	}
	defer rows.Close()
	var out []measureCandidate
	for rows.Next() {
		var c measureCandidate
		var ft string
		if rows.Scan(&c.FieldID, &c.Name, &c.SetName, &ft, &c.Unit) == nil {
			c.Kind = readings.KindMeasure
			if ft != "number" {
				c.Kind = readings.KindState
			}
			out = append(out, c)
		}
	}
	return out
}

// InfraMeasureNewWeb: POST /infrastructure/{id}/measures-new – einen neuen Messwert (Zahl mit Einheit und
// Grenzen oder Ankreuzfeld „in Ordnung“) direkt an dieser Anlage anlegen. Er liegt in einem eigenen Feldsatz
// der Anlage, ist nur dort Messwert und erscheint in der Wartung automatisch als Checklistenpunkt.
// Recht: infrastructure.edit an der Anlage.
func (h *Handler) InfraMeasureNewWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !h.maySeeReadings(r, id) || !h.hasPermRec(r, "infrastructure.edit", "infrastructure", id) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	name := strings.Join(strings.Fields(r.FormValue("name")), " ")
	unit := strings.TrimSpace(r.FormValue("unit"))
	kind, ftype := readings.KindMeasure, "number"
	if r.FormValue("type") == "checkbox" {
		kind, ftype, unit = readings.KindState, "checkbox", ""
	}
	mn, err1 := formNum(r, "min")
	mx, err2 := formNum(r, "max")
	desc, descOK := readings.CleanDescription(r.FormValue("description"))
	switch {
	case name == "" || len([]rune(name)) > 100 || len([]rune(unit)) > 30:
		h.renderInfraReadings(w, r, id, "", "Bitte einen Namen (höchstens 100 Zeichen) und eine Einheit (höchstens 30) angeben.", nil)
		return
	case !descOK:
		h.renderInfraReadings(w, r, id, "", "Die Beschreibung darf höchstens 2000 Zeichen lang sein.", nil)
		return
	case errors.Join(err1, err2) != nil:
		h.renderInfraReadings(w, r, id, "", errors.Join(err1, err2).Error(), nil)
		return
	case ftype == "checkbox" && (mn != nil || mx != nil):
		mn, mx = nil, nil
	case mn != nil && mx != nil && *mn > *mx:
		h.renderInfraReadings(w, r, id, "", "Min darf nicht größer als Max sein.", nil)
		return
	}
	cyc, cunit, ccount, cmsg := formMeasureCycle(r)
	if cmsg != "" {
		h.renderInfraReadings(w, r, id, "", cmsg, nil)
		return
	}
	if cyc == "" {
		cyc = "each"
	}
	if cunit == "" {
		cunit = "month"
	}
	cnt := 1.0
	if ccount != nil {
		cnt = *ccount
	}
	required := r.FormValue("required") == "1"
	plausible := r.FormValue("plausible") == "1" && ftype == "number"
	ppct, pabs, pmsg := formPlausible(r)
	switch {
	case pmsg != "":
		h.renderInfraReadings(w, r, id, "", pmsg, nil)
		return
	case plausible && ppct == nil && pabs == nil && mn == nil && mx == nil:
		h.renderInfraReadings(w, r, id, "", "Plausibilität prüfen: Bitte die zulässige Abweichung zum Vorwert (Prozent oder absolut) oder Min und Max angeben.", nil)
		return
	case !plausible:
		ppct, pabs = nil, nil
	}
	ctx := r.Context()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		h.renderInfraReadings(w, r, id, "", readingErrText(err), nil)
		return
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	var set, field string
	// Ein Feldsatz je Anlage („Messwerte: <Anlage> [Kennung]“), beim ersten Mal angelegt und der Anlage zugewiesen.
	err = tx.QueryRow(ctx, `WITH a AS (SELECT left(name, 60) AS n, left(id::text, 8) AS k FROM infrastructure WHERE id = $1::uuid),
		ins AS (INSERT INTO field_sets (module, name, description, sort_order)
			SELECT 'infrastructure', 'Messwerte: ' || n || ' [' || k || ']', 'Messwerte, die direkt an dieser Anlage angelegt wurden.', 900 FROM a
			ON CONFLICT (module, lower(name)) WHERE active DO NOTHING RETURNING id)
		SELECT COALESCE((SELECT id FROM ins), (SELECT s.id FROM field_sets s, a WHERE s.module = 'infrastructure' AND s.active
			AND lower(s.name) = lower('Messwerte: ' || a.n || ' [' || a.k || ']')))::text`, id).Scan(&set)
	if err == nil {
		_, err = tx.Exec(ctx, `INSERT INTO record_field_sets (module, record_id, field_set_id) VALUES ('infrastructure', $1::uuid, $2::uuid)
			ON CONFLICT DO NOTHING`, id, set)
	}
	if err == nil {
		err = tx.QueryRow(ctx, `INSERT INTO field_defs (field_set_id, name, field_type, unit, sort_order)
			VALUES ($1::uuid, $2, $3, $4, COALESCE((SELECT max(sort_order) + 10 FROM field_defs WHERE field_set_id = $1::uuid), 100)) RETURNING id::text`,
			set, name, ftype, unit).Scan(&field)
	}
	if err == nil {
		_, err = tx.Exec(ctx, `INSERT INTO field_measures (field_id, active, kind, min_value, max_value, opt_in, cycle_type, cycle_unit, cycle_count, required,
				plausible, plausible_pct, plausible_abs)
			VALUES ($1::uuid, true, $2, $3, $4, true, $5, $6, $7, $8, $9, $10, $11)`,
			field, kind, mn, mx, cyc, cunit, cnt, required, plausible, ppct, pabs)
	}
	if err == nil {
		_, err = tx.Exec(ctx, `INSERT INTO infra_measures (infrastructure_id, field_id, active, picked, description) VALUES ($1::uuid, $2::uuid, true, true, $3)`, id, field, desc)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		var pe *pgconn.PgError
		if errors.As(err, &pe) && pe.Code == "23505" {
			h.renderInfraReadings(w, r, id, "", "Einen Messwert mit diesem Namen gibt es an der Anlage schon.", nil)
			return
		}
		h.renderInfraReadings(w, r, id, "", readingErrText(err), nil)
		return
	}
	h.addHistory(ctx, "infrastructure", id, "update", "Messgröße", "", name, "Messwert angelegt", getUser(r).ID)
	h.renderInfraReadings(w, r, id, "„"+name+"“ ist jetzt ein Messwert dieser Anlage und erscheint in der Wartung.", "", nil)
}

// InfraMeasureAddWeb: POST /infrastructure/{id}/measures-add – ein Feld des Anlagenstamms an dieser
// Anlage als Messwert aufnehmen (Reiter „Messwerte“ → Bearbeiten). Recht: infrastructure.edit an der Anlage.
func (h *Handler) InfraMeasureAddWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !h.maySeeReadings(r, id) || !h.hasPermRec(r, "infrastructure.edit", "infrastructure", id) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	field := strings.TrimSpace(r.FormValue("field"))
	if !bareUUIDRe.MatchString(field) {
		h.renderInfraReadings(w, r, id, "", "Bitte ein Feld wählen.", nil)
		return
	}
	ctx := r.Context()
	cands := h.measureCandidates(ctx, id, field)
	if len(cands) != 1 {
		h.renderInfraReadings(w, r, id, "", "Dieses Feld gibt es an der Anlage nicht oder es ist schon ein Messwert.", nil)
		return
	}
	cyc, cunit, ccount, cmsg := formMeasureCycle(r)
	if cmsg != "" {
		h.renderInfraReadings(w, r, id, "", cmsg, nil)
		return
	}
	desc, descOK := readings.CleanDescription(r.FormValue("description"))
	if !descOK {
		h.renderInfraReadings(w, r, id, "", "Die Beschreibung darf höchstens 2000 Zeichen lang sein.", nil)
		return
	}
	var cycArg, unitArg any
	if cyc != "" {
		cycArg = cyc
	}
	if cunit != "" {
		unitArg = cunit
	}
	reqArg := formTri(r, "required")
	var plausArg *bool
	ppct, pabs, pmsg := formPlausible(r)
	if pmsg != "" {
		h.renderInfraReadings(w, r, id, "", pmsg, nil)
		return
	}
	if cands[0].Kind == readings.KindMeasure && r.FormValue("plausible") == "1" {
		t := true
		plausArg = &t
		if ppct == nil && pabs == nil {
			h.renderInfraReadings(w, r, id, "", "Plausibilität prüfen: Bitte die zulässige Abweichung zum Vorwert (Prozent oder absolut) angeben.", nil)
			return
		}
	} else {
		ppct, pabs = nil, nil
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		h.renderInfraReadings(w, r, id, "", readingErrText(err), nil)
		return
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err = tx.Exec(ctx, `INSERT INTO field_measures (field_id, active, kind, opt_in) VALUES ($1::uuid, true, $2, true)
		ON CONFLICT (field_id) DO NOTHING`, field, cands[0].Kind); err == nil {
		_, err = tx.Exec(ctx, `INSERT INTO infra_measures (infrastructure_id, field_id, active, picked, cycle_type, cycle_unit, cycle_count, required,
				plausible, plausible_pct, plausible_abs, description)
			VALUES ($1::uuid, $2::uuid, true, true, $3, $4, $5, $6, $7, $8, $9, $10)
			ON CONFLICT (infrastructure_id, field_id) DO UPDATE SET active = true, picked = true, cycle_type = EXCLUDED.cycle_type,
				cycle_unit = EXCLUDED.cycle_unit, cycle_count = EXCLUDED.cycle_count, required = EXCLUDED.required,
				plausible = EXCLUDED.plausible, plausible_pct = EXCLUDED.plausible_pct, plausible_abs = EXCLUDED.plausible_abs,
				description = CASE WHEN EXCLUDED.description <> '' THEN EXCLUDED.description ELSE infra_measures.description END, updated_at = now()`,
			id, field, cycArg, unitArg, ccount, reqArg, plausArg, ppct, pabs, desc)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		h.renderInfraReadings(w, r, id, "", readingErrText(err), nil)
		return
	}
	h.addHistory(ctx, "infrastructure", id, "update", "Messgröße", "", cands[0].Name, "Feld als Messwert aufgenommen", getUser(r).ID)
	h.renderInfraReadings(w, r, id, "„"+cands[0].Name+"“ ist jetzt ein Messwert dieser Anlage.", "", nil)
}

// ── Ansicht ──────────────────────────────────────────────────

type readingRow struct {
	readings.Reading
	When, Val, Delta string
	Initial, CanVoid bool
	Rate             string // Verbrauch seit der vorigen Tankung (nur Tankmenge, fuel_web.go)
}

type readingChart struct {
	Line       string // Punkte der Linie
	Dots       []chartDot
	MinY, MaxY string // Grenzlinien (leer = keine)
	Low, High  string // Achsenbeschriftung
	From, To   string
}

type chartDot struct {
	X, Y  float64
	Out   bool
	Title string
}

type readingCard struct {
	readings.Config
	Last                *readingRow
	Next                string
	Hold                string // "deferred": kein Plan; "paused": der zuständige Plan ruht
	HoldPlan            string // Name des ruhenden Plans
	Due                 bool
	Rows                []readingRow
	Total               int
	Chart               *readingChart
	MinS, MaxS          string
	Counter             bool
	Override            infraMeasureOverride
	CycleSummary, Limit string
	Source              *sourceView // Quelle aus Import/Export (measure_sources.go)
	Event               bool        // Zyklus „nur bei Ereignis“: wird in der Wartung nicht abgefragt
	Tank                bool        // die Messgröße „Tankmenge“: Spalte und Hinweis zum Verbrauch
	LastRate            string      // Verbrauch der letzten Tankung (leer = keiner)
	Images              []measureImage // Vergleichsbilder zum Messwert (measure_images.go)
}

type infraMeasureOverride struct {
	Active                                                                              bool
	Min, Max, CycleType, CycleUnit, CycleCount, CycleField, Required, Ticket, Grp, Auto string
	Backward                                                                            string
	// Plausibilitätsprüfung: Vorgabe (""), "1" ja, "0" nein; Abweichung zum Vorwert in Prozent bzw. absolut
	Plausible, PlausPct, PlausAbs string
}

type infraReadingsData struct {
	Lang             string
	InfraID          string
	Cards            []readingCard
	CanEnter, CanCfg bool
	Counters         []readings.Config
	Groups           []groupOption
	Today            string
	Message, Error   string
	Confirm          *readingConfirm
	CanSource        bool
	Candidates       []measureCandidate // weitere Felder des Stamms zum Aufnehmen (nur mit Recht zum Bearbeiten)
	Mappings         []sourceOption
	Fuel             *fuelForm    // Formular „Tanken“ (fuel_web.go); nil = Anlage hat keine Tankmenge oder kein Recht
	FuelConfirm      *fuelConfirm // Rückfrage zu einem Zählerstand der Tankung
}

type readingConfirm struct {
	FieldID, Value, At, Note, Text string
	Lower                          bool
	Implausible                    bool // Wert wirkt unplausibel: „Wert stimmt“ nur mit Grund
}

type groupOption struct{ ID, Name string }

func (h *Handler) activeGroups(ctx context.Context) []groupOption {
	rows, err := h.db.Query(ctx, `SELECT id::text, name FROM user_groups WHERE active ORDER BY lower(name)`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []groupOption
	for rows.Next() {
		var g groupOption
		if rows.Scan(&g.ID, &g.Name) == nil {
			out = append(out, g)
		}
	}
	return out
}

func readingValue(r readings.Reading) string {
	v := r.Value
	if r.Num != nil {
		v = readings.Format(*r.Num)
	}
	return strings.TrimSpace(v + " " + r.Unit)
}

func limitText(c readings.Config) string {
	switch {
	case c.Min != nil && c.Max != nil:
		return readings.Format(*c.Min) + " bis " + readings.Format(*c.Max) + " " + c.Unit
	case c.Min != nil:
		return "mindestens " + readings.Format(*c.Min) + " " + c.Unit
	case c.Max != nil:
		return "höchstens " + readings.Format(*c.Max) + " " + c.Unit
	case len(c.Bad) > 0:
		return "auffällig: " + strings.Join(c.Bad, ", ")
	}
	return ""
}

// chartOf: einfaches Liniendiagramm (600 × 160), älteste links.
func chartOf(c readings.Config, rs []readings.Reading) *readingChart {
	var pts []readings.Reading
	for i := len(rs) - 1; i >= 0; i-- {
		if !rs[i].Voided && rs[i].Num != nil {
			pts = append(pts, rs[i])
		}
	}
	if len(pts) < 2 {
		return nil
	}
	lo, hi := *pts[0].Num, *pts[0].Num
	for _, p := range pts {
		lo, hi = min(lo, *p.Num), max(hi, *p.Num)
	}
	for _, v := range []*float64{c.Min, c.Max} {
		if v != nil {
			lo, hi = min(lo, *v), max(hi, *v)
		}
	}
	if hi == lo {
		hi, lo = hi+1, lo-1
	}
	t0, t1 := pts[0].MeasuredAt, pts[len(pts)-1].MeasuredAt
	span := t1.Sub(t0).Seconds()
	y := func(v float64) float64 { return 150 - (v-lo)/(hi-lo)*140 }
	ch := &readingChart{Low: readings.Format(lo), High: readings.Format(hi), From: t0.In(time.Local).Format("02.01.06"), To: t1.In(time.Local).Format("02.01.06")}
	var line []string
	for i, p := range pts {
		x := 8 + 584*float64(i)/float64(len(pts)-1)
		if span > 0 {
			x = 8 + 584*p.MeasuredAt.Sub(t0).Seconds()/span
		}
		line = append(line, fmt.Sprintf("%.1f,%.1f", x, y(*p.Num)))
		title := p.MeasuredAt.In(time.Local).Format("02.01.2006") + ": " + readingValue(p)
		if p.Implausible() { // rot und mit Text, Farbe allein genügt nicht
			title += " – unplausibel: " + p.PlausText
		}
		ch.Dots = append(ch.Dots, chartDot{X: x, Y: y(*p.Num), Out: p.Out() || p.Implausible(), Title: title})
	}
	ch.Line = strings.Join(line, " ")
	if c.Min != nil {
		ch.MinY = fmt.Sprintf("%.1f", y(*c.Min))
	}
	if c.Max != nil {
		ch.MaxY = fmt.Sprintf("%.1f", y(*c.Max))
	}
	return ch
}

func (h *Handler) measureOverride(ctx context.Context, infraID, fieldID string) infraMeasureOverride {
	o := infraMeasureOverride{Active: true}
	var mn, mx, count, ppct, pabs *float64
	var req, tick, auto, back, plaus *bool
	err := h.db.QueryRow(ctx, `SELECT active, min_value, max_value, COALESCE(cycle_type,''), COALESCE(cycle_unit,''), cycle_count,
			COALESCE(cycle_field_id::text,''), required, ticket, COALESCE(ticket_group_id::text,''), auto_task, allow_backward,
			plausible, plausible_pct, plausible_abs
		FROM infra_measures WHERE infrastructure_id = $1::uuid AND field_id = $2::uuid`, infraID, fieldID).
		Scan(&o.Active, &mn, &mx, &o.CycleType, &o.CycleUnit, &count, &o.CycleField, &req, &tick, &o.Grp, &auto, &back, &plaus, &ppct, &pabs)
	if err != nil {
		return infraMeasureOverride{Active: true}
	}
	o.Min, o.Max, o.CycleCount = numInput(mn), numInput(mx), numInput(count)
	o.Required, o.Ticket, o.Auto = triState(req), triState(tick), triState(auto)
	o.Backward = triState(back)
	o.Plausible, o.PlausPct, o.PlausAbs = triState(plaus), numInput(ppct), numInput(pabs)
	return o
}

func numInput(v *float64) string {
	if v == nil {
		return ""
	}
	return readings.Format(*v)
}

func triState(b *bool) string {
	switch {
	case b == nil:
		return ""
	case *b:
		return "1"
	}
	return "0"
}

func (h *Handler) loadInfraReadings(r *http.Request, infraID string) (infraReadingsData, error) {
	ctx := r.Context()
	d := infraReadingsData{Lang: h.requestLang(r), InfraID: infraID, CanEnter: h.mayEnterReadings(r, infraID),
		CanCfg: h.hasPermRec(r, "infrastructure.edit", "infrastructure", infraID), Today: time.Now().Format("2006-01-02T15:04")}
	cfgs, err := readings.Configs(ctx, h.db, infraID, true)
	if err != nil {
		return d, err
	}
	if d.CanCfg {
		d.Groups = h.activeGroups(ctx)
		d.Candidates = h.measureCandidates(ctx, infraID, "")
	}
	uid := getUser(r).ID
	// Titel und Link eines Auftrags nur mit Sicht auf die Wartung
	scope, taskSeen := h.requestScope(r), map[string]bool{}
	mayTask := h.hasPerm(r, "maintenance.view")
	seeTask := func(id string) bool {
		v, ok := taskSeen[id]
		if !ok {
			v = mayTask && h.recordInScope(ctx, scope, "maintenance", id)
			taskSeen[id] = v
		}
		return v
	}
	fs := readings.FuelOf(cfgs)
	if fs.Tankable() && d.CanEnter {
		d.Fuel = &fuelForm{HasKm: fs.Km != nil, HasHours: fs.Hours != nil, KmUnit: "km", HoursUnit: "h", At: d.Today}
		if fs.Km != nil && fs.Km.Unit != "" {
			d.Fuel.KmUnit = fs.Km.Unit
		}
		if fs.Hours != nil && fs.Hours.Unit != "" {
			d.Fuel.HoursUnit = fs.Hours.Unit
		}
	}
	owners, err := readings.LoadPlanOwners(ctx, h.db, infraID)
	if err != nil {
		return d, err
	}
	images := h.loadMeasureImages(r, infraID)
	for _, c := range cfgs {
		if !c.Active && !d.CanCfg {
			continue
		}
		if c.Kind == readings.KindCounter {
			d.Counters = append(d.Counters, c)
		}
		card := readingCard{Config: c, CycleSummary: c.CycleLabel(), Limit: limitText(c), Counter: c.Kind == readings.KindCounter,
			Images: images[strings.ToLower(c.FieldID)]}
		rs, err := readings.History(ctx, h.db, infraID, c.FieldID, 500)
		if err != nil {
			return d, err
		}
		var rates map[string]readings.FuelRate
		if fs.Tank != nil && c.FieldID == fs.Tank.FieldID && c.Active {
			card.Tank = true
			rates = h.fuelRates(ctx, infraID, fs, rs)
		}
		var last *readings.Reading
		for i := range rs {
			x := rs[i]
			row := readingRow{Reading: x, When: x.MeasuredAt.In(time.Local).Format("02.01.2006 15:04"), Val: readingValue(x),
				Initial: x.Source == "initial", CanVoid: !x.Voided && (d.CanCfg || d.CanEnter && x.By == uid)}
			if row.TaskID != "" && !seeTask(row.TaskID) {
				row.TaskID, row.TaskTitle = "", ""
			}
			if x.Diff != nil && (c.Kind == readings.KindCounter || c.Kind == readings.KindMeasure) {
				row.Delta = readings.Format(*x.Diff)
				if *x.Diff > 0 {
					row.Delta = "+" + row.Delta
				}
			}
			if rt, ok := rates[x.ID]; ok && !x.Voided {
				row.Rate = rt.Text()
			}
			if !x.Voided && last == nil {
				last = &rs[i]
				l := row
				card.Last = &l
				card.LastRate = row.Rate
			}
			if len(card.Rows) < readingsShown {
				card.Rows = append(card.Rows, row)
			}
		}
		card.Total = len(rs)
		card.Chart = chartOf(c, rs)
		if c.Active {
			if card.Due, err = readings.Due(ctx, h.db, c, last, time.Now()); err != nil {
				return d, err
			}
			switch o := owners.Of(c.FieldID); {
			case c.CycleType == readings.CycleEvent:
				card.Event = true // nie in der Wartung abgefragt
			case o.Paused:
				card.Hold, card.HoldPlan, card.Due = "paused", o.PlanName, false
			case o.None && !c.Auto:
				card.Hold, card.Due = "deferred", false
			case card.Due:
				card.Next = "jetzt fällig"
			case c.CycleType == readings.CycleTime && last != nil:
				card.Next = readings.NextDay(c, last.MeasuredAt).Format("02.01.2006")
			case c.CycleType == readings.CycleCounter:
				card.Next = c.CycleLabel()
			default:
				card.Next = "bei der nächsten Wartung"
			}
		}
		if d.CanCfg {
			card.Override = h.measureOverride(ctx, infraID, c.FieldID)
		}
		d.Cards = append(d.Cards, card)
	}
	return d, h.loadCardSources(r, &d)
}

func (h *Handler) renderInfraReadings(w http.ResponseWriter, r *http.Request, infraID, msg, errText string, confirm *readingConfirm) {
	d, err := h.loadInfraReadings(r, infraID)
	if err != nil {
		componentLog("anlagenwerte").Error().Err(err).Msg("messwerte laden")
		http.Error(w, "Die Messwerte konnten nicht geladen werden.", http.StatusInternalServerError)
		return
	}
	d.Message, d.Error, d.Confirm = msg, errText, confirm
	w.Header().Set("Cache-Control", "no-store")
	h.renderFragment(w, "infra-readings", d)
}

// InfraReadingsWeb: GET /infrastructure/{id}/readings (htmx-Fragment).
func (h *Handler) InfraReadingsWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !h.maySeeReadings(r, id) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	h.renderInfraReadings(w, r, id, "", "", nil)
}

// InfraReadingsCSV: GET /infrastructure/{id}/readings/csv?field=
func (h *Handler) InfraReadingsCSV(w http.ResponseWriter, r *http.Request) {
	id, field := chi.URLParam(r, "id"), r.URL.Query().Get("field")
	if !h.maySeeReadings(r, id) || !bareUUIDRe.MatchString(field) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	c, err := readings.Get(r.Context(), h.db, id, field)
	if err != nil {
		http.Error(w, "Messgröße nicht gefunden", http.StatusNotFound)
		return
	}
	rs, err := readings.History(r.Context(), h.db, id, field, 100000)
	if err != nil {
		http.Error(w, "Die Messwerte konnten nicht geladen werden.", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape("Messwerte "+c.InfraName+" "+c.Name+".csv"))
	_, _ = w.Write([]byte("\xEF\xBB\xBF"))
	cw := csv.NewWriter(w)
	cw.Comma = ';'
	defer cw.Flush()
	_ = cw.Write([]string{"Zeit", "Wert", "Einheit", "Differenz", "Person", "Quelle", "Vermerk", "Ungültig"})
	source := map[string]string{"initial": "Bestand", "maintenance": "Wartung", "manual": "Hand", "import": "Import"}
	for _, x := range rs {
		val, diff := x.Value, ""
		if x.Num != nil {
			val = readings.Format(*x.Num)
		}
		if x.Diff != nil {
			diff = readings.Format(*x.Diff)
		}
		void := ""
		if x.Voided {
			void = strings.TrimSpace("ja " + x.VoidReason)
		}
		note := x.Note
		if x.Reset {
			note = strings.TrimSpace("Zähler getauscht/zurückgesetzt. " + note)
		}
		cells := csvSafe([]string{val, x.Unit, x.ByName, note, void})
		if x.Num != nil {
			cells[0] = val // Zahlen ohne Formelschutz
		}
		_ = cw.Write([]string{x.MeasuredAt.In(time.Local).Format("02.01.2006 15:04"), cells[0], cells[1], diff,
			cells[2], source[x.Source], cells[3], cells[4]})
	}
}

// readingErrText: Meldung zum Anzeigen; Datenbankfehler ins Protokoll.
func readingErrText(err error) string {
	var ie *readings.InputError
	var le *readings.LowerError
	var re *readings.RiseError
	if errors.As(err, &ie) || errors.As(err, &le) || errors.As(err, &re) {
		return err.Error()
	}
	componentLog("anlagenwerte").Error().Err(err).Msg("messwert speichern")
	return "Speichern fehlgeschlagen."
}

// writeReading speichert einen Wert in eigener Transaktion und stößt Ticket und Zählerpläne an.
func (h *Handler) writeReading(ctx context.Context, e readings.Entry) error {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	id, err := readings.Write(ctx, tx, e)
	if err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	h.afterReading(context.WithoutCancel(ctx), id, e.By)
	return nil
}

// InfraReadingSaveWeb: POST /infrastructure/{id}/readings – Wert von Hand eintragen.
func (h *Handler) InfraReadingSaveWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !h.maySeeReadings(r, id) || !h.mayEnterReadings(r, id) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	field, value := r.FormValue("field"), strings.TrimSpace(r.FormValue("value"))
	if !bareUUIDRe.MatchString(field) || value == "" {
		h.renderInfraReadings(w, r, id, "", "Bitte einen Wert eintragen.", nil)
		return
	}
	at := time.Time{}
	if s := r.FormValue("at"); s != "" {
		t, err := time.ParseInLocation("2006-01-02T15:04", s, time.Local)
		if err != nil || t.After(time.Now().Add(5*time.Minute)) {
			h.renderInfraReadings(w, r, id, "", "Der Zeitpunkt ist ungültig oder liegt in der Zukunft.", nil)
			return
		}
		if time.Since(t) > time.Minute { // „jetzt“ nicht auf die Minute abschneiden
			at = t
		}
	}
	e := readings.Entry{InfraID: id, FieldID: field, Value: value, MeasuredAt: at, By: getUser(r).ID, Source: "manual",
		Note: strings.TrimSpace(r.FormValue("note")), Reset: r.FormValue("reset") == "1", ConfirmRise: r.FormValue("confirm") == "1", ConfirmPlausible: r.FormValue("confirm_plausible") == "1" || r.FormValue("confirm") == "1"}
	if len([]rune(e.Note)) > 500 {
		h.renderInfraReadings(w, r, id, "", "Der Vermerk darf höchstens 500 Zeichen haben.", nil)
		return
	}
	err := h.writeReading(r.Context(), e)
	var le *readings.LowerError
	var re *readings.RiseError
	switch {
	case errors.As(err, &le), errors.As(err, &re):
		h.renderInfraReadings(w, r, id, "", "", &readingConfirm{FieldID: field, Value: value, At: r.FormValue("at"), Note: e.Note,
			Text: err.Error(), Lower: errors.As(err, &le), Implausible: re != nil && re.Implausible})
	case err != nil:
		h.renderInfraReadings(w, r, id, "", readingErrText(err), nil)
	default:
		h.renderInfraReadings(w, r, id, "Wert gespeichert.", "", nil)
	}
}

// InfraReadingVoidWeb: POST /infrastructure/{id}/readings/{rid}/void – Eintrag ungültig setzen.
func (h *Handler) InfraReadingVoidWeb(w http.ResponseWriter, r *http.Request) {
	id, rid := chi.URLParam(r, "id"), chi.URLParam(r, "rid")
	if !h.maySeeReadings(r, id) || !h.mayEnterReadings(r, id) || !bareUUIDRe.MatchString(rid) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	ctx := r.Context()
	x, err := readings.ByID(ctx, h.db, rid)
	if err != nil || x == nil || x.InfraID != strings.ToLower(id) {
		http.Error(w, "Eintrag nicht gefunden", http.StatusNotFound)
		return
	}
	uid := getUser(r).ID
	if x.By != uid && !h.hasPermRec(r, "infrastructure.edit", "infrastructure", id) {
		http.Error(w, "Fremde Werte darf nur setzen, wer die Anlage bearbeiten darf.", http.StatusForbidden)
		return
	}
	reason := strings.TrimSpace(r.FormValue("reason"))
	if reason == "" || len([]rune(reason)) > 300 {
		h.renderInfraReadings(w, r, id, "", "Bitte einen Grund angeben (höchstens 300 Zeichen).", nil)
		return
	}
	if err := h.voidReading(ctx, *x, uid, reason); err != nil {
		h.renderInfraReadings(w, r, id, "", readingErrText(err), nil)
		return
	}
	h.afterReading(context.WithoutCancel(ctx), rid, uid)
	h.renderInfraReadings(w, r, id, "Eintrag ungültig gesetzt.", "", nil)
}

// voidReading setzt einen Eintrag ungültig und leert den zugehörigen Punkt eines offenen Auftrags.
func (h *Handler) voidReading(ctx context.Context, x readings.Reading, uid, reason string) error {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	clear := x.TaskID != "" && x.StepID != ""
	if clear {
		if err := maintenance.LockTask(ctx, tx, x.TaskID); err != nil {
			return err
		}
	}
	if err := readings.Void(ctx, tx, x.ID, uid, reason); err != nil {
		return err
	}
	if clear {
		if err := maintenance.ClearVoidedStepTx(ctx, tx, x.TaskID, x.StepID, uid); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// formNum: leeres Feld = NULL.
func formNum(r *http.Request, key string) (*float64, error) {
	s := strings.TrimSpace(r.FormValue(key))
	if s == "" {
		return nil, nil
	}
	v, ok := readings.ParseNumber(s)
	if !ok {
		return nil, errors.New(readings.NumberError(s))
	}
	return &v, nil
}

// formMeasureCycle liest „Wie oft“ und „Pflicht“ aus dem Formular beim Hinzufügen eines Messwerts.
// Leerer Zyklus = Vorgabe (typ ""). Fehlertext leer, wenn alles in Ordnung ist.
func formMeasureCycle(r *http.Request) (typ, unit string, count *float64, msg string) {
	typ = r.FormValue("cycle_type")
	switch typ {
	case "", "each", "event":
		return typ, "", nil, ""
	case "time":
		c, err := formNum(r, "cycle_count")
		if err != nil {
			return "", "", nil, err.Error()
		}
		if c == nil || *c <= 0 {
			return "", "", nil, "Bitte angeben, in welchem Abstand gemessen wird (größer als 0)."
		}
		unit = r.FormValue("cycle_unit")
		switch unit {
		case "day", "week", "month", "year":
		default:
			return "", "", nil, "Bitte eine Einheit für den Abstand wählen."
		}
		return typ, unit, c, ""
	}
	return "", "", nil, "Unbekannter Zyklus."
}

// formPlausible liest die Grenzen der Plausibilitätsprüfung (Felder plausible_pct, plausible_abs): leer = keine,
// sonst größer als 0. msg leer = in Ordnung.
func formPlausible(r *http.Request) (pct, abs *float64, msg string) {
	pct, err1 := formNum(r, "plausible_pct")
	abs, err2 := formNum(r, "plausible_abs")
	if err := errors.Join(err1, err2); err != nil {
		return nil, nil, err.Error()
	}
	if (pct != nil && *pct <= 0) || (abs != nil && *abs <= 0) {
		return nil, nil, "Die zulässige Abweichung zum Vorwert muss größer als 0 sein."
	}
	return pct, abs, ""
}

func formTri(r *http.Request, key string) *bool {
	switch r.FormValue(key) {
	case "1":
		t := true
		return &t
	case "0":
		f := false
		return &f
	}
	return nil
}

func formUUID(r *http.Request, key string) *string {
	if v := strings.TrimSpace(r.FormValue(key)); bareUUIDRe.MatchString(v) {
		return &v
	}
	return nil
}

// InfraMeasureSaveWeb: POST /infrastructure/{id}/measures/{field} – Abweichungen an dieser Anlage.
func (h *Handler) InfraMeasureSaveWeb(w http.ResponseWriter, r *http.Request) {
	id, field := chi.URLParam(r, "id"), chi.URLParam(r, "field")
	if !h.maySeeReadings(r, id) || !h.hasPermRec(r, "infrastructure.edit", "infrastructure", id) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	ctx := r.Context()
	if _, err := readings.Get(ctx, h.db, id, field); err != nil {
		http.Error(w, "Messgröße nicht gefunden", http.StatusNotFound)
		return
	}
	mn, err1 := formNum(r, "min")
	mx, err2 := formNum(r, "max")
	count, err3 := formNum(r, "cycle_count")
	if err := errors.Join(err1, err2, err3); err != nil {
		h.renderInfraReadings(w, r, id, "", err.Error(), nil)
		return
	}
	var cycleType, cycleUnit *string
	var cycleField *string
	switch v := r.FormValue("cycle_type"); v {
	case readings.CycleEach, readings.CycleTime, readings.CycleCounter, readings.CycleEvent:
		cycleType = &v
		u := r.FormValue("cycle_unit")
		if u != "day" && u != "week" && u != "year" {
			u = "month"
		}
		cycleUnit = &u
		if v == readings.CycleCounter {
			cycleField = formUUID(r, "cycle_field")
			if cycleField == nil || strings.EqualFold(*cycleField, field) || count == nil {
				h.renderInfraReadings(w, r, id, "", "Zyklus nach Zähler: bitte Zähler und Anzahl angeben.", nil)
				return
			}
		}
		if count == nil {
			one := 1.0
			count = &one
		}
		if *count <= 0 {
			h.renderInfraReadings(w, r, id, "", "Die Anzahl im Zyklus muss größer als 0 sein.", nil)
			return
		}
	default:
		count = nil
	}
	if mn != nil && mx != nil && *mn > *mx {
		h.renderInfraReadings(w, r, id, "", "Min darf nicht größer als Max sein.", nil)
		return
	}
	ppct, pabs, pmsg := formPlausible(r)
	if pmsg != "" {
		h.renderInfraReadings(w, r, id, "", pmsg, nil)
		return
	}
	if r.FormValue("plausible") == "1" && ppct == nil && pabs == nil && mn == nil && mx == nil {
		h.renderInfraReadings(w, r, id, "", "Plausibilität prüfen: Bitte die zulässige Abweichung zum Vorwert (Prozent oder absolut) oder Min und Max angeben.", nil)
		return
	}
	desc, descOK := readings.CleanDescription(r.FormValue("description"))
	if !descOK {
		h.renderInfraReadings(w, r, id, "", "Die Beschreibung darf höchstens 2000 Zeichen lang sein.", nil)
		return
	}
	_, err := h.db.Exec(ctx, `INSERT INTO infra_measures (infrastructure_id, field_id, active, min_value, max_value, cycle_type, cycle_unit,
			cycle_count, cycle_field_id, required, ticket, ticket_group_id, auto_task, allow_backward, plausible, plausible_pct, plausible_abs, description)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8, $9::uuid, $10, $11, (SELECT id FROM user_groups WHERE id = $12::uuid), $13, $14, $15, $16, $17, $18)
		ON CONFLICT (infrastructure_id, field_id) DO UPDATE SET active = EXCLUDED.active, min_value = EXCLUDED.min_value,
			max_value = EXCLUDED.max_value, cycle_type = EXCLUDED.cycle_type, cycle_unit = EXCLUDED.cycle_unit,
			cycle_count = EXCLUDED.cycle_count, cycle_field_id = EXCLUDED.cycle_field_id, required = EXCLUDED.required,
			ticket = EXCLUDED.ticket, ticket_group_id = EXCLUDED.ticket_group_id, auto_task = EXCLUDED.auto_task, allow_backward = EXCLUDED.allow_backward,
			plausible = EXCLUDED.plausible, plausible_pct = EXCLUDED.plausible_pct, plausible_abs = EXCLUDED.plausible_abs,
			description = EXCLUDED.description, updated_at = now()`,
		id, field, r.FormValue("active") == "1", mn, mx, cycleType, cycleUnit, count, cycleField,
		formTri(r, "required"), formTri(r, "ticket"), formUUID(r, "group"), formTri(r, "auto_task"), formTri(r, "backward"),
		formTri(r, "plausible"), ppct, pabs, desc)
	if err != nil {
		h.renderInfraReadings(w, r, id, "", readingErrText(err), nil)
		return
	}
	h.addHistory(ctx, "infrastructure", id, "update", "Messgröße", "", "", "Angaben zur Messgröße geändert", getUser(r).ID)
	h.renderInfraReadings(w, r, id, "Angaben gespeichert.", "", nil)
}

// ── Messangaben am Feld (Verwaltung → Feldsätze) ─────────────

type fieldMeasureView struct {
	Active, Required, Ticket, Exists, Auto, Backward bool
	Plausible                                        bool
	PlausPct, PlausAbs                               string
	Kind, Min, Max, Bad, MaxRise, CycleType          string
	CycleUnit, CycleCount, CycleField, TicketGroupID string
}

type measureAdminData struct {
	Fields   map[string]fieldMeasureView
	Counters []groupOption // Zähler-Felder
	Groups   []groupOption
	Default  string
}

func (h *Handler) measureAdmin(ctx context.Context) measureAdminData {
	d := measureAdminData{Fields: map[string]fieldMeasureView{}, Groups: h.activeGroups(ctx), Default: h.appSetting(ctx, keyReadingsTicketGroup, "")}
	rows, err := h.db.Query(ctx, `SELECT m.field_id::text, m.active, m.kind, m.min_value, m.max_value, m.bad_values, m.max_rise_per_day,
			m.cycle_type, m.cycle_unit, m.cycle_count, COALESCE(m.cycle_field_id::text,''), m.required, m.ticket,
			COALESCE(m.ticket_group_id::text,''), m.auto_task, m.allow_backward, f.name, s.name, m.plausible, m.plausible_pct, m.plausible_abs
		FROM field_measures m JOIN field_defs f ON f.id = m.field_id JOIN field_sets s ON s.id = f.field_set_id ORDER BY lower(s.name), lower(f.name)`)
	if err != nil {
		componentLog("anlagenwerte").Error().Err(err).Msg("messangaben laden")
		return d
	}
	defer rows.Close()
	for rows.Next() {
		var id, name, set string
		var mn, mx, rise, ppct, pabs *float64
		var count float64
		v := fieldMeasureView{Exists: true}
		if err := rows.Scan(&id, &v.Active, &v.Kind, &mn, &mx, &v.Bad, &rise, &v.CycleType, &v.CycleUnit, &count, &v.CycleField,
			&v.Required, &v.Ticket, &v.TicketGroupID, &v.Auto, &v.Backward, &name, &set, &v.Plausible, &ppct, &pabs); err != nil {
			componentLog("anlagenwerte").Error().Err(err).Msg("messangaben lesen")
			return d
		}
		v.Min, v.Max, v.MaxRise, v.CycleCount = numInput(mn), numInput(mx), numInput(rise), readings.Format(count)
		v.PlausPct, v.PlausAbs = numInput(ppct), numInput(pabs)
		d.Fields[id] = v
		if v.Active && v.Kind == readings.KindCounter {
			d.Counters = append(d.Counters, groupOption{ID: id, Name: set + " – " + name})
		}
	}
	return d
}

// Measure: Angaben eines Felds für die Vorlage (leer = noch keine Messgröße).
func (d measureAdminData) Measure(fieldID string) fieldMeasureView {
	if v, ok := d.Fields[fieldID]; ok {
		return v
	}
	return fieldMeasureView{Kind: readings.KindMeasure, CycleType: readings.CycleEach, CycleUnit: "month", CycleCount: "1"}
}

// FieldMeasureSaveWeb: POST /core/fieldsets/fields/{fieldId}/measure
func (h *Handler) FieldMeasureSaveWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canManageFieldSets(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	ctx := r.Context()
	id := chi.URLParam(r, "fieldId")
	const module = "infrastructure"
	fail := func(msg string) { fieldAdminRedirect(w, r, module, "", errors.New(msg)) }
	var ftype, mod string
	if !bareUUIDRe.MatchString(id) || h.db.QueryRow(ctx, `SELECT f.field_type, s.module FROM field_defs f JOIN field_sets s ON s.id = f.field_set_id
		WHERE f.id = $1::uuid`, id).Scan(&ftype, &mod) != nil || mod != module {
		fail("Messgrößen gibt es nur an Feldern der Infrastruktur")
		return
	}
	active := r.FormValue("active") == "1"
	kind := r.FormValue("kind")
	switch ftype {
	case "number":
		if kind != readings.KindCounter && kind != readings.KindConsumption {
			kind = readings.KindMeasure
		}
	case "select", "checkbox":
		kind = readings.KindState
	case "text", "date", "textarea", "url":
		kind = readings.KindText
	}
	mn, err1 := formNum(r, "min")
	mx, err2 := formNum(r, "max")
	rise, err3 := formNum(r, "max_rise")
	count, err4 := formNum(r, "cycle_count")
	if err := errors.Join(err1, err2, err3, err4); err != nil {
		fail(err.Error())
		return
	}
	if count == nil {
		one := 1.0
		count = &one
	}
	cycleType := r.FormValue("cycle_type")
	if cycleType != readings.CycleTime && cycleType != readings.CycleCounter && cycleType != readings.CycleEvent {
		cycleType = readings.CycleEach
	}
	cycleUnit := r.FormValue("cycle_unit")
	if cycleUnit != "day" && cycleUnit != "week" && cycleUnit != "year" {
		cycleUnit = "month"
	}
	var cycleField *string
	if cycleType == readings.CycleCounter {
		cycleField = formUUID(r, "cycle_field")
		var counter bool
		if cycleField != nil {
			_ = h.db.QueryRow(ctx, `SELECT kind = 'counter' AND active FROM field_measures WHERE field_id = $1::uuid`, *cycleField).Scan(&counter)
		}
		if !counter || strings.EqualFold(*cycleField, id) {
			fail("Zyklus nach Zähler: bitte einen anderen Zählerstand wählen")
			return
		}
	}
	switch {
	case *count <= 0:
		fail("Die Anzahl im Zyklus muss größer als 0 sein")
		return
	case mn != nil && mx != nil && *mn > *mx:
		fail("Min darf nicht größer als Max sein")
		return
	case rise != nil && *rise <= 0:
		fail("Der größte Anstieg je Tag muss größer als 0 sein")
		return
	}
	// Plausibilität gibt es nur bei Zahlenwerten (Messwert), nicht bei Zählern und Zuständen
	ppct, pabs, pmsg := formPlausible(r)
	if pmsg != "" {
		fail(pmsg)
		return
	}
	plausible := r.FormValue("plausible") == "1" && ftype == "number" && kind != readings.KindCounter
	if !plausible {
		ppct, pabs = nil, nil
	} else if ppct == nil && pabs == nil && mn == nil && mx == nil {
		fail("Plausibilität prüfen: bitte die zulässige Abweichung zum Vorwert (Prozent oder absolut) oder Min und Max angeben")
		return
	}
	tx, err := h.db.Begin(ctx)
	if err == nil {
		defer tx.Rollback(ctx)
		_, err = tx.Exec(ctx, `INSERT INTO field_measures (field_id, active, kind, min_value, max_value, bad_values, max_rise_per_day,
				cycle_type, cycle_unit, cycle_count, cycle_field_id, required, ticket, ticket_group_id, auto_task, allow_backward,
				plausible, plausible_pct, plausible_abs)
			VALUES ($1::uuid, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11::uuid, $12, $13, (SELECT id FROM user_groups WHERE id = $14::uuid), $15, $16, $17, $18, $19)
			ON CONFLICT (field_id) DO UPDATE SET active = EXCLUDED.active, kind = EXCLUDED.kind, min_value = EXCLUDED.min_value,
				max_value = EXCLUDED.max_value, bad_values = EXCLUDED.bad_values, max_rise_per_day = EXCLUDED.max_rise_per_day,
				cycle_type = EXCLUDED.cycle_type, cycle_unit = EXCLUDED.cycle_unit, cycle_count = EXCLUDED.cycle_count,
				cycle_field_id = EXCLUDED.cycle_field_id, required = EXCLUDED.required, ticket = EXCLUDED.ticket,
				ticket_group_id = EXCLUDED.ticket_group_id, auto_task = EXCLUDED.auto_task, allow_backward = EXCLUDED.allow_backward,
				plausible = EXCLUDED.plausible, plausible_pct = EXCLUDED.plausible_pct, plausible_abs = EXCLUDED.plausible_abs,
				updated_at = now()`,
			id, active, kind, mn, mx, strings.ReplaceAll(r.FormValue("bad_values"), "\r", ""), rise, cycleType, cycleUnit, *count,
			cycleField, r.FormValue("required") == "1", r.FormValue("ticket") == "1", formUUID(r, "group"),
			r.FormValue("auto_task") == "1" && cycleType != readings.CycleEach && cycleType != readings.CycleEvent,
			r.FormValue("backward") == "1" && kind == readings.KindCounter, plausible, ppct, pabs)
		if err == nil && active {
			err = readings.Adopt(ctx, tx, id)
		}
		if err == nil {
			err = tx.Commit(ctx)
		}
	}
	if err != nil {
		fail(readingErrText(err))
		return
	}
	fieldAdminRedirect(w, r, module, "Messgröße gespeichert", nil)
}

// ReadingsGroupSaveWeb: POST /core/fieldsets/measure-group – Vorgabe-Gruppe für automatische Tickets.
func (h *Handler) ReadingsGroupSaveWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canManageFieldSets(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	v := ""
	if g := formUUID(r, "group"); g != nil {
		v = *g
	}
	if err := h.setAppSetting(r.Context(), keyReadingsTicketGroup, v); err != nil {
		fieldAdminRedirect(w, r, "infrastructure", "", errors.New(readingErrText(err)))
		return
	}
	fieldAdminRedirect(w, r, "infrastructure", "Gespeichert", nil)
}

// ── Nach einem neuen Wert ────────────────────────────────────

// afterReading: Grenzverletzung → Ticket, Zähler → fällige Wartungspläne.
func (h *Handler) afterReading(ctx context.Context, readingID, actorID string) {
	h.afterReadingTicket(ctx, readingID, actorID, true)
}

// afterReadingTicket: wie afterReading; ticket = false, wenn eine Grenzverletzung nichts Neues ist
// (Werte aus einer Quelle, siehe sourceAlarm).
func (h *Handler) afterReadingTicket(ctx context.Context, readingID, actorID string, ticket bool) {
	x, c, ok := h.afterReadingLoad(ctx, readingID)
	if !ok {
		return
	}
	h.afterReadingTicketPart(ctx, x, c, ticket)
	h.afterReadingPlans(ctx, x, c, actorID)
}

func (h *Handler) afterReadingLoad(ctx context.Context, readingID string) (*readings.Reading, readings.Config, bool) {
	if readingID == "" {
		return nil, readings.Config{}, false
	}
	log := componentLog("anlagenwerte")
	x, err := readings.ByID(ctx, h.db, readingID)
	if err != nil || x == nil {
		if err != nil {
			log.Error().Err(err).Msg("wert lesen")
		}
		return nil, readings.Config{}, false
	}
	c, err := readings.Get(ctx, h.db, x.InfraID, x.FieldID)
	if err != nil {
		log.Error().Err(err).Msg("messgröße lesen")
		return nil, readings.Config{}, false
	}
	return x, c, true
}

// afterReadingTicketPart: Grenzverletzung → Ticket (oder Kommentar am offenen).
func (h *Handler) afterReadingTicketPart(ctx context.Context, x *readings.Reading, c readings.Config, ticket bool) {
	// Nachgelieferte alte Werte aus einer Quelle lösen kein Ticket mehr aus.
	old := x.Source == "import" && time.Since(x.MeasuredAt) > 7*24*time.Hour
	if ticket && !x.Voided && (x.Out() || (x.Implausible() && x.Source != "import")) && c.Ticket && !old { // nur ein bestätigter, von Hand gespeicherter Ausreißer
		if err := h.readingTicket(ctx, c, *x); err != nil {
			componentLog("anlagenwerte").Error().Err(err).Str("anlage", x.InfraID).Msg("ticket zum messwert nicht angelegt")
		}
	}
}

// afterReadingPlans: Zählerpläne und fällige Messung abgleichen.
func (h *Handler) afterReadingPlans(ctx context.Context, x *readings.Reading, c readings.Config, actorID string) {
	log := componentLog("anlagenwerte")
	if c.Numeric() && h.maint != nil {
		if _, err := h.maint.EnsureCounterPlans(ctx, x.InfraID, x.FieldID, actorID); err != nil {
			log.Error().Err(err).Str("anlage", x.InfraID).Msg("zählerpläne nicht abgeglichen")
		}
		if _, err := h.maint.EnsureMeasureTask(ctx, x.InfraID); err != nil {
			log.Error().Err(err).Str("anlage", x.InfraID).Msg("auftrag zur fälligen messung nicht angelegt")
		}
	}
}

// readingTicketGroup: siehe readings.TicketGroup.
func (h *Handler) readingTicketGroup(ctx context.Context, c readings.Config) *string {
	id, err := readings.TicketGroup(ctx, h.db, c)
	if err != nil {
		componentLog("anlagenwerte").Error().Err(err).Msg("ticket-gruppe lesen")
	}
	if id == "" {
		return nil
	}
	return &id
}

// readingTicket: höchstens ein offenes Ticket je Anlage und Messgröße, sonst ein Kommentar daran.
func (h *Handler) readingTicket(ctx context.Context, c readings.Config, x readings.Reading) error {
	if h.tickets == nil {
		return nil
	}
	group := h.readingTicketGroup(ctx, c)
	issue := "außerhalb der Grenzen"
	if !x.Out() {
		issue = "unplausibel"
	}
	text := c.Name + ": " + readingValue(x) + " " + issue
	if l := limitText(c); l != "" && x.Out() {
		text += " (" + strings.TrimSpace(l) + ")"
	}
	text += ", erfasst am " + x.MeasuredAt.In(time.Local).Format("02.01.2006 15:04")
	if x.ByName != "" {
		text += " von " + x.ByName
	}
	text += "."
	if x.Implausible() { // mit Vorwert und erlaubter Abweichung
		text += " Plausibilität: " + x.PlausText + "."
		if n := strings.TrimSpace(x.Note); n != "" {
			text += " " + n + "."
		}
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, "wertticket:"+c.InfraID+":"+c.FieldID); err != nil {
		return err
	}
	var open string
	err = tx.QueryRow(ctx, `SELECT t.id::text FROM asset_reading_tickets a JOIN tickets t ON t.id = a.ticket_id
		WHERE a.infrastructure_id = $1::uuid AND a.field_id = $2::uuid AND t.status::text IN ('open','in_progress','pending')
		  AND t.archived_at IS NULL ORDER BY t.created_at DESC LIMIT 1`, c.InfraID, c.FieldID).Scan(&open)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if open != "" {
		if _, err := h.tickets.AddCommentTx(ctx, tx, open, pdhSystemUserID, "Erneut: "+text); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}
	title := c.InfraName + " – " + c.Name + " " + issue
	if rs := []rune(title); len(rs) > 200 {
		title = string(rs[:200])
	}
	infra := c.InfraID
	tk, err := h.tickets.CreateInTx(ctx, tx, &tickets.CreateInput{
		Title: title, Description: text, Priority: tickets.PriorityMedium, InfrastructureID: &infra, AssignedGroupID: group,
		Tags: []string{}, Origin: recorigin.System, OriginLabel: readingsOriginLabel,
	}, pdhSystemUserID)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO asset_reading_tickets (ticket_id, infrastructure_id, field_id, reading_id)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid)`, tk.ID, c.InfraID, c.FieldID, x.ID); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	h.tickets.AfterCreate(tk)
	h.addHistory(ctx, "infrastructure", c.InfraID, "update", c.Name, "", strconv.Quote(readingValue(x)), "Ticket wegen Grenzverletzung angelegt", pdhSystemUserID)
	return nil
}

// MeasureFieldsAPI: GET /maintenance/measure-fields – Felder, die Checklistenpunkte abfragen können;
// mit ?infra= die Zähler der Anlage (Wartungsplan).
func (h *Handler) MeasureFieldsAPI(w http.ResponseWriter, r *http.Request) {
	if !h.hasPerm(r, "maintenance.edit") && !h.hasPerm(r, "maintenance.admin") {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	type opt struct {
		ID   string `json:"id"`
		Name string `json:"name"`
		Kind string `json:"kind"`
		Unit string `json:"unit"`
		Now  string `json:"now,omitempty"`
	}
	out := []opt{}
	ctx := r.Context()
	if infra := r.URL.Query().Get("infra"); infra != "" {
		if h.maySeeReadings(r, infra) {
			cs, err := readings.Configs(ctx, h.db, infra, false)
			if err != nil {
				http.Error(w, "Laden fehlgeschlagen", http.StatusInternalServerError)
				return
			}
			for _, c := range cs {
				if !c.Numeric() || (c.Kind != readings.KindCounter && c.Kind != readings.KindMeasure) {
					continue
				}
				o := opt{ID: c.FieldID, Name: c.Name, Kind: c.Kind, Unit: c.Unit}
				if last, err := readings.Last(ctx, h.db, infra, c.FieldID, ""); err == nil && last != nil && last.Num != nil {
					o.Now = readings.Format(*last.Num)
				}
				out = append(out, o)
			}
		}
	} else {
		rows, err := h.db.Query(ctx, `SELECT f.id::text, s.name || ' – ' || f.name, m.kind, f.unit FROM field_measures m
			JOIN field_defs f ON f.id = m.field_id JOIN field_sets s ON s.id = f.field_set_id
			WHERE m.active AND f.active AND s.active AND s.module = 'infrastructure' ORDER BY lower(s.name), lower(f.name)`)
		if err != nil {
			http.Error(w, "Laden fehlgeschlagen", http.StatusInternalServerError)
			return
		}
		defer rows.Close()
		for rows.Next() {
			var o opt
			if rows.Scan(&o.ID, &o.Name, &o.Kind, &o.Unit) == nil {
				out = append(out, o)
			}
		}
	}
	completionJSON(w, http.StatusOK, out)
}
