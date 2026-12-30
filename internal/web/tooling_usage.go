package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/readings"
	"pdh/internal/core/tooling"
)

// Werkzeugarchiv: Laufleistung und Wechselintervalle (Paket 2, internal/core/tooling/usage.go). Eingetragen wird von
// Hand beim Ausbau; der Zähler der Anlage liefert nur einen Vorschlag, der erst mit „Übernehmen“ zählt. Bis dahin steht er
// getrennt als „laut Zähler voraussichtlich“. Geschätzt wird nie: Fehlt ein Wert, steht das da.

// toolingUnitView: eine Einheit eines Werkzeugs oder laufenden Einsatzes.
type toolingUnitView struct {
	UnitID, Name, Short string
	Value               string // eingetragener Zwischenstand
	ValueAt             string
	Suggest             string // Vorschlag für das Feld
	Hint                string // Text dazu: Betrag, „mindestens“, Zeitpunkte der Stände
	FromMeter           bool   // Vorschlag stammt vom Zähler der Anlage
	Meter               string // „laut Zähler mindestens 210 von 200 h“; leer = kein Vorschlag des Zählers
	Text                string // „142 von 200 h“, nur aus eingetragenen Werten
	Old                 bool   // wird bei der Art nicht mehr gezählt
	Life, Own, Start    string // Gesamtleistung; eigenes Intervall und Stand vor dem PDH (Stammdaten)
	Percent             int    // -1 = kein Intervall oder kein Stand
}

// toolingDue: Stand eines laufenden Einsatzes gegen seine Intervalle.
type toolingDue struct {
	Level   string // tooling.LevelDue …
	Missing bool   // seit Tagen kein Stand
	Likely  string // laut Zähler schon erreicht, aber nicht eingetragen: „laut Zähler mindestens 210 von 200 h“
	Percent float64
	Units   []toolingUnitView
	DueOn   string // spätestens an diesem Arbeitstag (Intervall in Tagen)
	Limits  bool   // es gibt ein Intervall
	Of      string // gehört nicht zum Kopf selbst, sondern zu seinen Messern
}

const toolingLikely = "laut Zähler voraussichtlich fällig"

// Labels: Hinweise nach Dringlichkeit. Der Vorschlag des Zählers steht für sich und verdrängt „Stand fehlt“ nicht.
func (d toolingDue) Labels() (out []string) {
	if d.Level == tooling.LevelDue {
		out = append(out, "Wechsel fällig")
	}
	if d.Likely != "" {
		out = append(out, toolingLikely)
	}
	if d.Level == tooling.LevelSoon {
		out = append(out, "bald fällig")
	}
	if d.Missing {
		out = append(out, "Stand fehlt")
	}
	return out
}

// Summary: alle Hinweise in einer Zeile.
func (d toolingDue) Summary(lang string) string {
	list := d.Labels()
	for i := range list {
		list[i] = tr(lang, list[i])
	}
	return joinSub(list...)
}

func (d toolingDue) Class() string {
	if d.Level == tooling.LevelDue {
		return "b-red"
	}
	return "b-amber"
}

// Open: gehört in die Liste der fälligen Wechsel.
func (d toolingDue) Open() bool { return len(d.Labels()) > 0 }

// Text: Hauptangabe in einer Zeile.
func (d toolingDue) Text() string {
	s := ""
	for _, u := range d.Units {
		if u.Text != "" {
			s = u.Text
			break
		}
	}
	if s = joinSub(s, d.Likely, d.DueOn); d.Of != "" && s != "" {
		s = d.Of + ": " + s
	}
	return s
}

// toolingAmount: „142 von 200 h“; atLeast = es fehlen Werte früherer Einsätze.
func toolingAmount(lang string, v float64, known, atLeast bool, every *float64, short string) string {
	if !known {
		if every == nil {
			return ""
		}
		return fmt.Sprintf(tr(lang, "Stand unbekannt, Wechsel nach %s"), toolingNum(every)+" "+short)
	}
	n := toolingNum(&v)
	if atLeast {
		n = fmt.Sprintf(tr(lang, "mindestens %s"), n)
	}
	if every == nil {
		return n + " " + short
	}
	return fmt.Sprintf(tr(lang, "%s von %s"), n, toolingNum(every)+" "+short)
}

func toolingDueOf(lang string, s tooling.UseState, now time.Time) toolingDue {
	d := toolingDue{Missing: s.Missing(now)}
	d.Level, d.Percent = s.Level(listToday())
	likely := s.LikelyDue(listToday())
	if s.EveryDays != nil && s.DueOn != nil {
		d.Limits, d.DueOn = true, fmt.Sprintf(tr(lang, "spätestens am %s"), s.DueOn.Format("02.01.2006"))
	}
	for _, u := range s.Units {
		v := toolingUnitView{UnitID: u.UnitID, Name: u.Name, Short: u.Short, Value: toolingNum(u.Hand), ValueAt: toolingAt(u.HandAt), Percent: -1}
		if c := u.Suggest(); c != nil {
			atLeast := !u.MeterExact
			v.Suggest, v.FromMeter = toolingNum(c), true
			v.Hint = fmt.Sprintf(tr(lang, "Vorschlag laut Zähler: %s (Stände vom %s und %s)"), toolingAmount(lang, *c, true, atLeast, nil, u.Short), toolingAt(u.MeterStartAt), toolingAt(u.MeterEndAt))
			sum, _ := u.Likely()
			v.Meter = fmt.Sprintf(tr(lang, "laut Zähler %s"), toolingAmount(lang, sum, true, atLeast || u.PriorMissing > 0, u.Every, u.Short))
			if likely && d.Likely == "" && u.Every != nil && sum >= *u.Every {
				d.Likely = v.Meter
			}
		} else if u.Hand != nil {
			v.Suggest = v.Value
			v.Hint = fmt.Sprintf(tr(lang, "Letzter Zwischenstand: %s (%s)"), v.Value+" "+u.Short, v.ValueAt)
		}
		total, known := u.Total()
		v.Text = toolingAmount(lang, total, known, u.PriorMissing > 0 || u.Hand == nil, u.Every, u.Short)
		if u.Every != nil {
			d.Limits = true
			if known {
				v.Percent = int(total / *u.Every * 100)
			}
		}
		d.Units = append(d.Units, v)
	}
	return d
}

// toolingDues: Stand laufender Einsätze nach Einsatz, der Zähler zählt bis to; cond wie tooling.OpenStates (Platzhalter ab $2).
func (h *Handler) toolingDues(ctx context.Context, lang string, to time.Time, cond string, args ...any) (map[string]toolingDue, error) {
	now := time.Now()
	list, err := tooling.OpenStates(ctx, h.db, to, cond, args...)
	out := make(map[string]toolingDue, len(list))
	for _, s := range list {
		for i := range s.Units { // ein Zwischenstand nach to sagt nichts über den Stand zu diesem Zeitpunkt
			if u := &s.Units[i]; u.HandAt != nil && tooling.Later(*u.HandAt, to) {
				u.Hand, u.HandAt, u.Meter = nil, nil, nil
			}
		}
		out[s.UseID] = toolingDueOf(lang, s, now)
	}
	return out, err
}

// toolingPlaceDues ergänzt die Einsatzstellen um den Stand ihres Werkzeugs – nicht bei einem Werkzeug einer anderen
// Abteilung (ItemID leer) und ohne Fälligkeit an einer stillgelegten Anlage.
// Bei einem Kopf gehört der Stand seiner Messer dazu; ist er dringender, gilt er für die Einsatzstelle (OwnDue bleibt der des Kopfs).
func (h *Handler) toolingPlaceDues(ctx context.Context, places toolingPlaces, list []toolingPlaceRow) error {
	var ids, heads []string
	for _, p := range list {
		if p.UseID != "" && (p.ItemID != "" || p.PartID != "") {
			ids = append(ids, p.UseID)
			if p.ItemID != "" {
				heads = append(heads, p.ItemID)
			}
		}
	}
	if len(ids) == 0 {
		return nil
	}
	inside, err := h.toolingInsides(ctx, places, heads)
	if err != nil {
		return err
	}
	for _, x := range inside {
		if x.UseID != "" && !x.Foreign() {
			ids = append(ids, x.UseID)
		}
	}
	lang := places.lang
	dues, err := h.toolingDues(ctx, lang, time.Now(), `u.id = ANY($2::uuid[])`, ids)
	for i := range list {
		calm := func(d toolingDue) toolingDue {
			if list[i].Gone {
				d.Level, d.Likely, d.Missing, d.DueOn = tooling.LevelNone, "", false, ""
			}
			return d
		}
		list[i].Due = calm(dues[list[i].UseID])
		list[i].OwnDue = list[i].Due
		if x := inside[list[i].ItemID]; x != nil {
			x.Due = calm(dues[x.UseID])
			if list[i].Inside = x; toolingDueLess(x.Due, list[i].Due) {
				list[i].Due = x.Due
				list[i].Due.Of = tr(lang, "Messer")
			}
		}
	}
	return err
}

// toolingUseValues ergänzt die Einsätze um ihre Laufleistung.
func (h *Handler) toolingUseValues(ctx context.Context, lang string, uses []toolingUseRow) error {
	at := map[string]int{}
	ids := make([]string, 0, len(uses))
	for i, u := range uses {
		if u.Hidden || u.foreign {
			continue
		}
		at[u.ID] = i
		ids = append(ids, u.ID)
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := h.db.Query(ctx, `SELECT v.use_id::text, n.short, v.value::float8, v.source, v.noted_at IS DISTINCT FROM u.ended_at, v.noted_at,
			v.source = 'meter' AND (v.end_reading_id IS NULL OR EXISTS (SELECT 1 FROM asset_readings a WHERE a.id IN (v.start_reading_id, v.end_reading_id) AND a.voided_at IS NOT NULL))
		FROM tooling_use_values v JOIN tooling_uses u ON u.id = v.use_id JOIN tooling_units n ON n.id = v.unit_id
		WHERE v.use_id = ANY($1::uuid[]) ORDER BY n.sort, lower(n.name)`, ids)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var use, short, source string
		var value float64
		var interim, check bool
		var noted time.Time
		if err := rows.Scan(&use, &short, &value, &source, &interim, &noted, &check); err != nil {
			return err
		}
		x := toolingUseValue{Text: toolingNum(&value) + " " + short, Check: check}
		switch {
		case interim:
			x.Note = fmt.Sprintf(tr(lang, "Zwischenstand vom %s"), toolingAt(&noted))
		case source == "meter":
			x.Note = tr(lang, "laut Zähler der Anlage")
		}
		u := &uses[at[use]]
		u.Values = append(u.Values, x)
	}
	return rows.Err()
}

// toolingUseValue: Laufleistung eines Einsatzes; Check = der zugrunde liegende Zählerstand gilt nicht mehr.
type toolingUseValue struct {
	Text, Note string
	Check      bool
}

// toolingItemUnits: Laufleistung eines Werkzeugs je Einheit, samt laufendem Einsatz. Läuft er an einer Anlage, die die Person
// nicht sieht (places.fill hat PlaceID geleert), fehlen Zwischenstand, Zähler und Frist – die Summen heißen dann „mindestens“.
func (h *Handler) toolingItemUnits(ctx context.Context, lang string, t toolingItem) ([]toolingUnitView, toolingDue, error) {
	totals, err := tooling.ItemTotals(ctx, h.db, t.ID)
	if err != nil {
		return nil, toolingDue{}, err
	}
	var due toolingDue
	open := map[string]tooling.UnitState{}
	if t.UseID != "" && t.PlaceID != "" {
		now := time.Now()
		list, err := tooling.OpenStates(ctx, h.db, now, `u.id = $2::uuid`, t.UseID)
		if err != nil {
			return nil, due, err
		}
		for _, s := range list {
			due = toolingDueOf(lang, s, now)
			for _, u := range s.Units {
				open[u.UnitID] = u
			}
		}
	}
	before, err := h.toolingUsedBefore(ctx, t)
	if err != nil {
		return nil, due, err
	}
	var out []toolingUnitView
	for _, u := range totals {
		if t.Status == tooling.Retired && u.SharpKnown == 0 {
			u.Every = nil // kein „Wechsel nach …“ mehr
		}
		v := toolingUnitView{UnitID: u.UnitID, Name: u.Name, Short: u.Short, Own: toolingNum(u.Own), Start: toolingNum(u.Start), Old: u.Old, Percent: -1}
		sharp, all, running := u.SinceSharp, u.All, t.UseID != "" && !u.Old // running: Der laufende Einsatz hat noch keinen Stand
		// Im Lager und nie eingebaut oder seit dem Schärfen nirgends: Das ist 0, nicht „unbekannt“. Wartendes ist stumpf,
		// Ausgemustertes zählt nicht mehr, und bei Altbestand fehlt die Zeit vor dem PDH – dort bleibt es offen.
		stock := t.Status == tooling.Stock && t.UseID == "" && !u.Old
		unused := stock && u.Known == 0 && u.NoData == 0 && !before
		fresh := stock && u.SharpMissing == 0 && (t.SharpSince != nil || unused && (u.Start == nil || *u.Start == 0))
		sharpKnown, allKnown := u.SharpKnown > 0 || fresh, u.Known > 0 || u.Start != nil || unused
		if c := open[u.UnitID].Hand; c != nil {
			sharp, all, running, sharpKnown, allKnown = sharp+*c, all+*c, false, true, true
		}
		v.Text = toolingAmount(lang, sharp, sharpKnown, u.SharpMissing > 0 || running, u.Every, u.Short)
		v.Life = toolingAmount(lang, all, allKnown, u.NoData > 0 || running, nil, u.Short)
		for _, x := range due.Units {
			if x.UnitID == u.UnitID {
				v.Meter = x.Meter
			}
		}
		out = append(out, v)
	}
	return out, due, nil
}

// toolingUsedBefore: Altbestand – vor dem Anlegen im PDH schon geschärft, an einer Anlage oder deutlich früher gekauft.
func (h *Handler) toolingUsedBefore(ctx context.Context, t toolingItem) (bool, error) {
	if t.StartSharpenings > 0 || t.LastInfraID != "" {
		return true, nil
	}
	var old bool
	err := h.db.QueryRow(ctx, `SELECT COALESCE(purchased_on < created_at::date - 90, false) FROM tooling_items WHERE id = $1::uuid`, t.ID).Scan(&old)
	return old, err
}

// toolingValues liest die Felder w_<Einheit>. keepEmpty: leere Felder löschen den Wert (Nachtrag); beim Ausbau bleibt
// ein leeres Feld „unbekannt“ und ein vorhandener Zwischenstand stehen.
// pre: toolingInsidePre für die Messer im Kopf, sonst leer.
func toolingValues(f url.Values, pre string, keepEmpty bool) (tooling.Values, error) {
	out := tooling.Values{}
	for k := range f {
		id, ok := strings.CutPrefix(k, "w_"+pre)
		if !ok || (pre == "" && strings.HasPrefix(id, toolingInsidePre)) {
			continue
		}
		if !bareUUIDRe.MatchString(id) || len(out) > 50 {
			return nil, errors.New("Ungültige Auswahl.")
		}
		v, err := toolingPosNum(f.Get(k), "Laufleistung")
		if err != nil {
			return nil, err
		}
		if v != nil || keepEmpty {
			out[id] = v
		}
	}
	return out, nil
}

// toolingTaken: Einheiten, deren Vorschlag ausdrücklich übernommen wurde (u_<Einheit>=1, setzt „Übernehmen“).
func toolingTaken(f url.Values, pre string) tooling.Taken {
	out := tooling.Taken{}
	for k := range f {
		if id, ok := strings.CutPrefix(k, "u_"+pre); ok && bareUUIDRe.MatchString(id) && f.Get(k) == "1" {
			out[id] = true
		}
	}
	return out
}

// ToolingValuesWeb: POST /werkzeuge/einsaetze/{id}/werte – Zwischenstand oder Nachtrag eines Einsatzes.
func (h *Handler) ToolingValuesWeb(w http.ResponseWriter, r *http.Request) {
	id, lang, ctx := chi.URLParam(r, "id"), h.requestLang(r), r.Context()
	if !bareUUIDRe.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, tr(lang, "Die Eingabe konnte nicht gelesen werden."), http.StatusBadRequest)
		return
	}
	var item, part, infra, place string
	var child bool // Messer im Kopf
	err := h.db.QueryRow(ctx, `SELECT COALESCE(item_id::text, ''), COALESCE(part_id::text, ''), infrastructure_id::text, place_id::text, parent_use_id IS NOT NULL FROM tooling_uses WHERE id = $1::uuid`, id).Scan(&item, &part, &infra, &place, &child)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		componentLog("werkzeuge").Error().Err(err).Msg("einsatz laden")
		http.Error(w, tr(lang, "Das Werkzeug konnte gerade nicht geladen werden."), http.StatusInternalServerError)
		return
	}
	may := func() bool {
		if child {
			return h.toolingInsideMay(r, item, part)
		}
		return (item != "" && h.toolingCan(r, permToolingChange, item)) || (part != "" && h.canSeePart(r, part))
	}
	if err != nil || !may() || !h.toolingAtInfra(r, permToolingChange, infra) {
		http.Error(w, tr(lang, "Keine Berechtigung."), http.StatusForbidden)
		return
	}
	in := tooling.NoteInput{UseID: id, Stamp: r.PostForm.Get("stand"), By: getUser(r).ID, Taken: toolingTaken(r.PostForm, "")}
	in.Values, err = toolingValues(r.PostForm, "", true)
	if err == nil {
		allowed := func() error {
			if !may() || !h.toolingAtInfra(r, permToolingChange, infra) {
				return errors.New("Keine Berechtigung.")
			}
			return nil
		}
		basis := toolingBasis{places: []string{place}, infras: []string{infra}}
		if item != "" {
			basis.items = []string{item}
		}
		err = h.toolingBook(ctx, nil, basis, allowed,
			func(tx pgx.Tx) error { return tooling.NoteValues(ctx, tx, in) })
	}
	q := url.Values{"tab": {"uses"}, "einsatz": {id}, "msg": {joinSub(tr(lang, "Gespeichert."), h.toolingTooLong(ctx, lang, id, in.Values))}}
	if err != nil {
		q.Del("msg")
		q.Set("fehler", toolingErr(lang, err))
	}
	http.Redirect(w, r, toolingItemURL(item, part)+"?"+q.Encode()+"#werte", http.StatusSeeOther)
}

// toolingTooLong: Hinweis (kein Verbot), wenn eine Laufleistung in Stunden höher ist als die Zeit seit dem Einbau.
func (h *Handler) toolingTooLong(ctx context.Context, lang, use string, values tooling.Values) string {
	var start time.Time
	var end *time.Time
	if err := h.db.QueryRow(ctx, `SELECT started_at, ended_at FROM tooling_uses WHERE id = $1::uuid`, use).Scan(&start, &end); err != nil {
		return ""
	}
	till := time.Now()
	if end != nil {
		till = *end
	}
	most := till.Sub(start).Hours()
	for unit, v := range values {
		var short string
		if v == nil || *v <= most+1 || h.db.QueryRow(ctx, `SELECT short FROM tooling_units WHERE id = $1::uuid`, unit).Scan(&short) != nil || strings.TrimSpace(short) != "h" {
			continue // eine Stunde Spielraum: Der Einbau wird oft gerundet eingetragen
		}
		return fmt.Sprintf(tr(lang, "Bitte prüfen: %s h sind mehr, als seit dem Einbau vergangen sind (%d h)."), toolingNum(v), int(max(most, 0)))
	}
	return ""
}

// toolingNoteUnits: Felder für „Laufleistung eintragen“ an einem Einsatz des Werkzeugs, mit den gespeicherten Werten.
func (h *Handler) toolingNoteUnits(ctx context.Context, lang, use string, open bool) ([]toolingUnitView, error) {
	rows, err := h.db.Query(ctx, `SELECT n.id::text, n.name, n.short, v.value::float8 FROM tooling_uses u LEFT JOIN tooling_items i ON i.id = u.item_id
		LEFT JOIN tooling_parts tp ON tp.part_id = u.part_id JOIN tooling_kind_units ku ON ku.kind_id = COALESCE(i.kind_id, tp.kind_id) JOIN tooling_units n ON n.id = ku.unit_id
		LEFT JOIN tooling_use_values v ON v.use_id = u.id AND v.unit_id = n.id WHERE u.id = $1::uuid ORDER BY ku.main DESC, n.sort, lower(n.name)`, use)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []toolingUnitView
	for rows.Next() {
		var u toolingUnitView
		var v *float64
		if err := rows.Scan(&u.UnitID, &u.Name, &u.Short, &v); err != nil {
			return nil, err
		}
		u.Value = toolingNum(v)
		out = append(out, u)
	}
	if err := rows.Err(); err != nil || !open {
		return out, err
	}
	dues, err := h.toolingDues(ctx, lang, time.Now(), `u.id = $2::uuid`, use)
	for _, d := range dues[use].Units {
		for i := range out {
			if out[i].UnitID == d.UnitID && d.FromMeter {
				out[i].Suggest, out[i].Hint, out[i].FromMeter = d.Suggest, d.Hint, true
			}
		}
	}
	return out, err
}

// ── Intervalle je Werkzeug (Stammdaten) ──

// toolingSaveUnits speichert eigenes Intervall und Stand vor dem PDH je Einheit (every_<Einheit>, start_<Einheit>) und
// das Intervall in Tagen. Eine neue Angabe zu einer Einheit, die nicht (mehr) zur Art gehört, wird abgelehnt.
func toolingSaveUnits(ctx context.Context, tx pgx.Tx, id string, f url.Values, uid string) error {
	totals, err := tooling.ItemTotals(ctx, tx, id)
	if err != nil {
		return err
	}
	if err := toolingUnitsFit(ctx, tx, id, totals, f); err != nil {
		return err
	}
	hist := func(field, old, now string) error {
		if old == now {
			return nil
		}
		return writeHistory(ctx, tx, toolingRef, id, "update", field, old, now, field+" geändert", uid)
	}
	for _, u := range totals {
		if u.Old || (!f.Has("every_"+u.UnitID) && !f.Has("start_"+u.UnitID)) {
			continue
		}
		every, err := toolingPosNum(f.Get("every_"+u.UnitID), "Wechsel nach")
		if err != nil {
			return err
		}
		if every != nil && *every == 0 {
			every = nil
		}
		start, err := toolingPosNum(f.Get("start_"+u.UnitID), "Bisherige Laufleistung")
		if err != nil {
			return err
		}
		if every == nil && start == nil {
			_, err = tx.Exec(ctx, `DELETE FROM tooling_item_units WHERE item_id = $1::uuid AND unit_id = $2::uuid`, id, u.UnitID)
		} else {
			_, err = tx.Exec(ctx, `INSERT INTO tooling_item_units (item_id, unit_id, every, start_value) VALUES ($1::uuid, $2::uuid, $3, $4)
				ON CONFLICT (item_id, unit_id) DO UPDATE SET every = excluded.every, start_value = excluded.start_value`, id, u.UnitID, every, start)
		}
		if err == nil {
			err = hist("Wechsel nach ("+u.Short+")", toolingNum(u.Own), toolingNum(every))
		}
		if err == nil {
			err = hist("Bisherige Laufleistung ("+u.Short+")", toolingNum(u.Start), toolingNum(start))
		}
		if err != nil {
			return err
		}
	}
	if f.Has("every_days") {
		n, err := toolingDays(f.Get("every_days"))
		if err != nil {
			return err
		}
		var old *int
		if err := tx.QueryRow(ctx, `SELECT every_days FROM tooling_items WHERE id = $1::uuid`, id).Scan(&old); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE tooling_items SET every_days = $2 WHERE id = $1::uuid`, id, n); err != nil {
			return err
		}
		if err := hist("Wechsel nach (Tage)", toolingInt(old), toolingInt(n)); err != nil {
			return err
		}
	}
	return tooling.RefreshDue(ctx, tx, `u.item_id = $1::uuid`, id)
}

// toolingUnitsFit: Steht im Formular ein geänderter Wert zu einer Einheit, die die Art nicht zählt? Unveränderte Angaben
// schaden nicht – sie bleiben gespeichert und zählen wieder, wenn die Einheit zurückkommt.
func toolingUnitsFit(ctx context.Context, tx pgx.Tx, id string, totals []tooling.UnitTotal, f url.Values) error {
	fits := map[string]bool{}
	for _, u := range totals {
		fits[u.UnitID] = !u.Old
	}
	for k := range f {
		unit, every := strings.CutPrefix(k, "every_")
		if !every {
			unit = strings.TrimPrefix(k, "start_")
		}
		if unit == k || !bareUUIDRe.MatchString(unit) || fits[unit] {
			continue
		}
		v, err := toolingPosNum(f.Get(k), "Laufleistung")
		if err != nil {
			return err
		}
		if v == nil {
			continue
		}
		var same bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM tooling_item_units WHERE item_id = $1::uuid AND unit_id = $2::uuid
			AND CASE WHEN $3 THEN every ELSE start_value END = $4::float8::numeric)`, id, unit, every, *v).Scan(&same); err != nil {
			return err
		}
		if !same {
			return errors.New("Eine Einheit wird bei dieser Art nicht gezählt. Es wurde nichts gespeichert – bitte die Seite neu laden.")
		}
	}
	return nil
}

func toolingInt(n *int) string {
	if n == nil {
		return ""
	}
	return strconv.Itoa(*n)
}

// toolingDays: Intervall in Tagen; leer oder 0 = keines.
func toolingDays(v string) (*int, error) {
	n, err := toolingCount(v, "Wechsel nach Tagen")
	if n != nil && *n == 0 {
		n = nil
	}
	return n, err
}

// ── Zähler der Anlage je Einsatzstelle ──

// toolingSource: Zähler einer Einsatzstelle für eine Einheit; Meters = die Zähler der Anlage, die in dieser Einheit zählen.
type toolingSource struct {
	UnitID, Name, Short, FieldID string
	Meters                       []partnerOption
	Wrong                        bool // gespeicherter Zähler passt nicht (mehr) und liefert keinen Vorschlag
}

// toolingSources: Einheiten der Art mit dem gewählten Zähler und den Zählern zur Auswahl. Umgerechnet wird nicht: Ein
// Stückzähler steht nicht für Stunden zur Wahl. Zähler, die rückwärts laufen dürfen, taugen nicht als Vorschlag.
func toolingSources(ctx context.Context, q tooling.Querier, place, kind, infra, lang string) ([]toolingSource, error) {
	rows, err := q.Query(ctx, `SELECT n.id::text, n.name, n.short, COALESCE(s.field_id::text, '') FROM tooling_kind_units ku JOIN tooling_units n ON n.id = ku.unit_id
		LEFT JOIN tooling_place_sources s ON s.unit_id = n.id AND s.place_id = $1::uuid WHERE ku.kind_id = $2::uuid ORDER BY ku.main DESC, n.sort, lower(n.name)`, place, kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []toolingSource
	for rows.Next() {
		var s toolingSource
		if err := rows.Scan(&s.UnitID, &s.Name, &s.Short, &s.FieldID); err != nil {
			return nil, err
		}
		list = append(list, s)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	configs, err := readings.Configs(ctx, q, infra, true)
	if err != nil {
		return nil, err
	}
	for i := range list {
		s := &list[i]
		s.Wrong = s.FieldID != ""
		stored := tr(lang, "Zähler nicht mehr vorhanden")
		for _, c := range configs {
			name := c.Name
			if c.Unit != "" {
				name += " (" + c.Unit + ")"
			}
			if ((c.Kind == "counter" && !c.Backward) || c.Kind == "consumption") && tooling.UnitFits(c.Unit, s.Name, s.Short) {
				s.Meters = append(s.Meters, partnerOption{c.FieldID, name})
				s.Wrong = s.Wrong && c.FieldID != s.FieldID
			} else if c.FieldID == s.FieldID {
				stored = name
			}
		}
		if s.Wrong {
			s.Meters = append(s.Meters, partnerOption{s.FieldID, stored + " – " + tr(lang, "passt nicht zur Einheit")})
		}
	}
	return list, nil
}

// toolingSaveSources speichert die Zähler (src_<Einheit>); erlaubt sind nur passende Messgrößen dieser Anlage.
func toolingSaveSources(ctx context.Context, tx pgx.Tx, place, kind, infra string, f url.Values) error {
	list, err := toolingSources(ctx, tx, place, kind, infra, "de")
	if err != nil {
		return err
	}
	for _, s := range list {
		if !f.Has("src_" + s.UnitID) {
			continue
		}
		field := strings.TrimSpace(f.Get("src_" + s.UnitID))
		if field == s.FieldID {
			continue
		}
		if field == "" {
			_, err = tx.Exec(ctx, `DELETE FROM tooling_place_sources WHERE place_id = $1::uuid AND unit_id = $2::uuid`, place, s.UnitID)
		} else if !toolingStorageHas(s.Meters, field) {
			return errors.New("Diesen Zähler gibt es an der Anlage nicht, oder er zählt in einer anderen Einheit.")
		} else {
			_, err = tx.Exec(ctx, `INSERT INTO tooling_place_sources (place_id, unit_id, field_id) VALUES ($1::uuid, $2::uuid, $3::uuid)
				ON CONFLICT (place_id, unit_id) DO UPDATE SET field_id = excluded.field_id`, place, s.UnitID, field)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// ── Einheiten und Intervalle je Art (Einstellungen) ──

// toolingUnitRow: eine Einheit der Einstellungen; bei einer Art zusätzlich Auswahl und Intervall.
type toolingUnitRow struct {
	ID, Name, Short string
	Active          bool
	Sort            int
	Used, Main      bool
	Every           string
}

func (h *Handler) toolingUnits(ctx context.Context) ([]toolingUnitRow, error) {
	rows, err := h.db.Query(ctx, `SELECT id::text, name, short, active, sort FROM tooling_units ORDER BY active DESC, sort, lower(name)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []toolingUnitRow
	for rows.Next() {
		var u toolingUnitRow
		if err := rows.Scan(&u.ID, &u.Name, &u.Short, &u.Active, &u.Sort); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// toolingKindUnits: für jede Art alle auswählbaren Einheiten mit ihrer Einstellung.
func (h *Handler) toolingKindUnits(ctx context.Context, units []toolingUnitRow, kinds []toolingKindRow) error {
	type key struct{ kind, unit string }
	rows, err := h.db.Query(ctx, `SELECT kind_id::text, unit_id::text, main, every::float8 FROM tooling_kind_units`)
	if err != nil {
		return err
	}
	defer rows.Close()
	set := map[key]toolingUnitRow{}
	for rows.Next() {
		var k key
		var u toolingUnitRow
		var every *float64
		if err := rows.Scan(&k.kind, &k.unit, &u.Main, &every); err != nil {
			return err
		}
		u.Every = toolingNum(every)
		set[k] = u
	}
	for i := range kinds {
		for _, u := range units {
			x, used := set[key{kinds[i].ID, u.ID}]
			if !used && !u.Active {
				continue
			}
			u.Used, u.Main, u.Every = used, x.Main, x.Every
			kinds[i].Units = append(kinds[i].Units, u)
		}
	}
	return rows.Err()
}

// toolingKindDue: Intervalle, Warnschwelle, Aufgabe und Zuständige einer Art aus dem Formular.
type toolingKindDue struct {
	units       []tooling.KindUnit
	days        *int
	warn        int
	task        bool
	resp, group string
	auto        *int // Schärfauftrag ab n wartenden Werkzeugen
	ready       bool // Kleinteile: warnen, wenn weniger als readyMin einsatzbereit sind
	readyMin    *float64
}

func toolingKindDueForm(f url.Values) (d toolingKindDue, err error) {
	main := f.Get("unit_main")
	seen := map[string]bool{}
	for _, id := range f["unit"] {
		if !bareUUIDRe.MatchString(id) {
			return d, errors.New("Ungültige Auswahl.")
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		every, err := toolingPosNum(f.Get("every_"+id), "Wechsel nach")
		if err != nil {
			return d, inField("every_"+id, err)
		}
		if every != nil && *every == 0 {
			every = nil
		}
		d.units = append(d.units, tooling.KindUnit{UnitID: id, Main: id == main, Every: every})
	}
	if !seen[main] && len(d.units) > 0 { // ohne gültige Wahl gilt die erste
		d.units[0].Main = true
	}
	if d.days, err = toolingDays(f.Get("every_days")); err != nil {
		return d, inField("every_days", err)
	}
	d.warn = 90
	if n, err := toolingCount(f.Get("warn_percent"), "Vorwarnung"); err != nil || (n != nil && (*n < 1 || *n > 100)) {
		return d, inField("warn_percent", errors.New("Die Vorwarnung muss zwischen 1 und 100 Prozent liegen."))
	} else if n != nil {
		d.warn = *n
	}
	if d.auto, err = toolingCount(f.Get("auto_order_from"), "Schärfauftrag von selbst"); err != nil || (d.auto != nil && *d.auto > 500) {
		return d, inField("auto_order_from", errors.New("Der Schärfauftrag von selbst braucht eine Zahl zwischen 1 und 500."))
	}
	if d.auto != nil && *d.auto == 0 {
		d.auto = nil
	}
	d.ready = f.Get("ready_warn") == "1"
	if d.readyMin, err = toolingStockQty(f.Get("ready_min"), "Mindestens einsatzbereit"); err != nil {
		return d, inField("ready_min", err)
	}
	if d.readyMin != nil && *d.readyMin == 0 {
		d.readyMin = nil
	}
	if d.ready && d.readyMin == nil {
		return d, inField("ready_min", errors.New("Für die Warnung „zu wenig einsatzbereit“ fehlt die Mindestzahl."))
	}
	d.task, d.resp, d.group = f.Get("make_task") == "1", strings.TrimSpace(f.Get("responsible_to")), strings.TrimSpace(f.Get("responsible_group_id"))
	for _, id := range []string{d.resp, d.group} {
		if id != "" && !bareUUIDRe.MatchString(id) {
			return d, errors.New("Ungültige Auswahl.")
		}
	}
	return d, nil
}

func (d toolingKindDue) save(ctx context.Context, tx pgx.Tx, kind string) error {
	if _, err := tx.Exec(ctx, `UPDATE tooling_kinds SET every_days = $2, warn_percent = $3, make_task = $4, responsible_to = NULLIF($5, '')::uuid,
			responsible_group_id = NULLIF($6, '')::uuid, auto_order_from = $7, ready_warn = $8, ready_min = $9::numeric WHERE id = $1::uuid`,
		kind, d.days, d.warn, d.task, d.resp, d.group, d.auto, d.ready, d.readyMin); err != nil {
		return err
	}
	if err := tooling.SetKindUnits(ctx, tx, kind, d.units); err != nil {
		return err
	}
	return tooling.RefreshDue(ctx, tx, `k.id = $1::uuid`, kind)
}

// toolingFirstUnit: Eine neue Art ohne eigene Angabe zählt in der ersten Einheit der Liste.
const toolingFirstUnit = `INSERT INTO tooling_kind_units (kind_id, unit_id, main)
	SELECT $1::uuid, id, true FROM tooling_units WHERE active ORDER BY sort, lower(name) LIMIT 1`

// ToolingUnitWeb: POST /werkzeuge/einheiten und /werkzeuge/einheiten/{id}.
func (h *Handler) ToolingUnitWeb(w http.ResponseWriter, r *http.Request) {
	id, ok := h.toolingListGate(w, r)
	if !ok {
		return
	}
	f, ctx := r.PostForm, r.Context()
	name, err := toolingListName(f.Get("name"))
	short := strings.TrimSpace(f.Get("short"))
	if short == "" {
		short = name
	}
	if err == nil && (len([]rune(name)) > 60 || len([]rune(short)) > 12) {
		err = inField("short", errors.New("Bitte ein Kürzel mit höchstens 12 Zeichen angeben."))
	}
	var order int
	if err == nil {
		order, err = toolingSort(f.Get("sort"))
	}
	if err == nil && id == "" {
		err = toolingListErr(h.db.QueryRow(ctx, `INSERT INTO tooling_units (name, short, sort) VALUES ($1, $2, $3) RETURNING id::text`, name, short, order).Scan(&id))
	} else if err == nil {
		tag, xerr := h.db.Exec(ctx, `UPDATE tooling_units SET name = $2, short = $3, sort = $4, active = $5 WHERE id = $1::uuid`, id, name, short, order, f.Get("active") != "0")
		if err = toolingListErr(xerr); err == nil && tag.RowsAffected() == 0 {
			err = errors.New("Diese Einheit gibt es nicht mehr.")
		}
	}
	h.toolingListDone(w, r, id, name, "einheiten", err)
}

// toolingDropSources: Wechselt eine unbenutzte Einsatzstelle Anlage oder Art, passen ihre Zähler nicht mehr.
const toolingDropSources = `DELETE FROM tooling_place_sources WHERE place_id = $1::uuid`
