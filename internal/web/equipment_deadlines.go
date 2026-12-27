package web

import (
	"errors"
	"net/http"
	"slices"
	"sort"
	"strings"
)

// Betriebsmittel › Prüffristen (/betriebsmittel/fristen, 0.82.458): die Einträge „Prüfungen & Nachweise“
// aller Anlagen, auch der Maschinen. Sicht: Anlage in der Reichweite von equipment.view (equipmentSightFor)
// und Eintrag nach der Regel der Prüfpflichten (obligationSight, Cybersecurity nur mit Recht).

const equipmentDeadlineLimit = 1000

// equipmentDueFilters: Filter „Fälligkeit“ (Wert, Bezeichnung, Tage ab heute; -1 = davor).
var equipmentDueFilters = []struct {
	Key, Label string
	Days       int
}{{"ueberfaellig", "überfällig", -1}, {equipmentDueSoon, "in den nächsten 30 Tagen (ohne überfällige)", equipmentSoonDays},
	{"30", "bis 30 Tage (mit überfälligen)", 30}, {"90", "bis 90 Tage (mit überfälligen)", 90}}

type equipmentDeadline struct {
	obligationView
	Site string
}

type equipmentOption struct {
	Value, Label string
}

type equipmentDeadlinesData struct {
	BaseData
	Rows                               []equipmentDeadline
	Zweig, Standort, Abteilung         string
	Art, Faellig                       string
	Branches, Sites, Depts, Kinds, Due []equipmentOption
	More                               bool
	Filtered                           bool
	Tools                              listTools
	Error                              string
}

// equipmentSiteSet: die Anlage, ihre Unteranlagen und die Geräte, deren Standort darauf liegt.
func equipmentSiteSet(s equipmentSight, site string) map[string]bool {
	in := map[string]bool{site: true}
	for _, n := range s.flat { // Baumreihenfolge: die Elternanlage steht vorher
		if in[n.ParentID] {
			in[n.ID] = true
		}
	}
	var located []string
	for from, to := range s.locatedAt {
		if in[to] {
			located = append(located, from)
		}
	}
	for _, id := range located {
		in[id] = true
	}
	return in
}

// equipmentSiteOptions: sichtbare Anlagen, unter denen oder auf denen etwas liegt.
func equipmentSiteOptions(s equipmentSight) []equipmentOption {
	has := map[string]bool{}
	for id, n := range s.nodes {
		has[n.ParentID] = true
		has[s.locatedAt[id]] = true
	}
	var out []equipmentOption
	for _, n := range s.flat {
		if _, ok := s.nodes[n.ID]; ok && has[n.ID] {
			out = append(out, equipmentOption{n.ID, s.path(n.ID)})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return strings.ToLower(out[i].Label) < strings.ToLower(out[j].Label) })
	return out
}

// equipmentDeptOptions: die Abteilungen der sichtbaren Anlagen (nur solche in der Reichweite) und
// die wirksame Abteilung je Anlage.
func (h *Handler) equipmentDeptOptions(r *http.Request, s equipmentSight) ([]equipmentOption, map[string][]string, error) {
	var nodes, ids []string
	for id := range s.nodes {
		nodes = append(nodes, id)
	}
	of, ok := h.recordDepartmentsBatch(r.Context(), "infrastructure", nodes)
	if !ok {
		return nil, nil, errors.New("abteilungen der anlagen nicht lesbar")
	}
	for _, d := range of {
		ids = append(ids, d...)
	}
	rows, err := h.db.Query(r.Context(), `SELECT id::text, name FROM departments WHERE id = ANY($1::uuid[]) ORDER BY lower(name)`, ids)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var out []equipmentOption
	for rows.Next() {
		var o equipmentOption
		if err := rows.Scan(&o.Value, &o.Label); err != nil {
			return nil, nil, err
		}
		out = append(out, o)
	}
	return out, of, rows.Err()
}

func equipmentHasOption(list []equipmentOption, v string) bool {
	return slices.ContainsFunc(list, func(o equipmentOption) bool { return o.Value == v })
}

// equipmentDeadlines füllt Filter und Zeilen (ohne Zeilengrenze).
func (h *Handler) equipmentDeadlines(r *http.Request, d *equipmentDeadlinesData) error {
	s, err := h.equipmentSightFor(r)
	if err != nil {
		return err
	}
	l := func(x string) string { return tr(d.Lang, x) }
	for _, b := range equipmentBranches {
		d.Branches = append(d.Branches, equipmentOption{b.Key, l(b.Label)})
	}
	d.Branches = append(d.Branches, equipmentOption{"machines", l("Maschinen")},
		equipmentOption{equipmentAllDevices, l("Alle Geräte (ohne Maschinen)")})
	for _, k := range obligationKindDefs {
		d.Kinds = append(d.Kinds, equipmentOption{k.Key, l(k.Label)})
	}
	for _, f := range equipmentDueFilters {
		d.Due = append(d.Due, equipmentOption{f.Key, l(f.Label)})
	}
	d.Sites = equipmentSiteOptions(s)
	var deptOf map[string][]string
	if d.Depts, deptOf, err = h.equipmentDeptOptions(r, s); err != nil {
		return err
	}
	// unbekannte Werte bei Zweig, Art und Fälligkeit filtern nicht
	q := r.URL.Query()
	if v := q.Get("zweig"); equipmentHasOption(d.Branches, v) {
		d.Zweig = v
	}
	if v := q.Get("art"); equipmentHasOption(d.Kinds, v) {
		d.Art = v
	}
	if v := q.Get("faellig"); equipmentHasOption(d.Due, v) {
		d.Faellig = v
	}
	// unbekannte oder fremde Standorte und Abteilungen ergeben eine leere Liste
	d.Standort, d.Abteilung = q.Get("standort"), q.Get("abteilung")
	d.Filtered = d.Zweig != "" || d.Art != "" || d.Faellig != "" || d.Standort != "" || d.Abteilung != ""
	var site map[string]bool
	if d.Standort != "" {
		if _, ok := s.nodes[d.Standort]; !ok {
			return nil
		}
		site = equipmentSiteSet(s, d.Standort)
	}
	var depts []string
	if d.Abteilung != "" {
		if !equipmentHasOption(d.Depts, d.Abteilung) {
			return nil
		}
		if depts, err = h.deptSubtree(r.Context(), []string{d.Abteilung}); err != nil {
			return err
		}
	}
	var ids []string
	for id, n := range s.nodes {
		group := infraTypeGroup(n.Type)
		inBranch := d.Zweig == "" || group == d.Zweig || d.Zweig == equipmentAllDevices && equipmentBranch(group)
		if inBranch && (site == nil || site[id]) &&
			(d.Abteilung == "" || slices.ContainsFunc(deptOf[id], func(x string) bool { return slices.Contains(depts, x) })) {
			ids = append(ids, id)
		}
	}
	cond, args, ok := h.obligationSight(r, "o", 1)
	if !ok || len(ids) == 0 {
		return nil
	}
	where := `o.infrastructure_id = ANY($1::uuid[]) AND ` + obligationNotSuperseded("o") + ` AND ` + cond
	args = append([]any{ids}, args...)
	if d.Art != "" {
		args = append(args, d.Art)
		where += ` AND o.kind = $` + itoa(len(args))
	}
	for _, f := range equipmentDueFilters {
		switch {
		case f.Key != d.Faellig:
		case f.Days < 0:
			where += ` AND o.next_due < ` + sqlLocalToday()
		case f.Key == equipmentDueSoon:
			where += ` AND o.next_due BETWEEN ` + sqlLocalToday() + ` AND ` + sqlLocalToday() + ` + ` + itoa(f.Days)
		default:
			where += ` AND o.next_due <= ` + sqlLocalToday() + ` + ` + itoa(f.Days)
		}
	}
	for _, o := range h.scanObligations(r.Context(), where, args...) {
		_, name := s.site(o.InfraID)
		d.Rows = append(d.Rows, equipmentDeadline{obligationView: o, Site: name})
	}
	return nil
}

// Overdue: Frist vor dem heutigen Ortstag.
func (e equipmentDeadline) Overdue() bool {
	return e.NextDueISO != "" && e.NextDueISO < listToday().Format("2006-01-02")
}

// EquipmentDeadlinesWeb: GET /betriebsmittel/fristen (?export=csv).
func (h *Handler) EquipmentDeadlinesWeb(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	if !h.canViewEquipment(r) {
		http.Error(w, tr(lang, "Keine Berechtigung."), http.StatusForbidden)
		return
	}
	csv := r.URL.Query().Get("export") == "csv"
	d := equipmentDeadlinesData{BaseData: h.baseData(r, "equipment-deadlines", "Prüffristen", "")}
	l := func(s string) string { return tr(d.Lang, s) }
	if err := h.equipmentDeadlines(r, &d); err != nil {
		componentLog("betriebsmittel").Error().Err(err).Msg("prüffristen laden")
		if csv {
			http.Error(w, l("Die Datei konnte gerade nicht erzeugt werden."), http.StatusInternalServerError)
			return
		}
		d.Error = l("Die Prüffristen konnten gerade nicht geladen werden.")
	}
	if csv {
		head := []string{l("Fällig"), l("Anlage"), l("Standort"), l("Art"), l("Bezeichnung"), l("Zuständig")}
		rows := make([][]string, 0, len(d.Rows))
		for _, x := range d.Rows {
			rows = append(rows, []string{x.NextDue, x.InfraName, x.Site, l(x.KindLabel), x.Title, x.ResponsibleName})
		}
		writeListCSV(w, "prueffristen.csv", head, rows)
		return
	}
	if len(d.Rows) > equipmentDeadlineLimit {
		d.Rows, d.More = d.Rows[:equipmentDeadlineLimit], true
	}
	q := r.URL.Query()
	export := listURL(equipmentDeadlinesURL, q, map[string]string{"export": "csv"})
	d.Tools = listToolsFor(&d.BaseData, equipmentDeadlinesURL, q, false, false, export, "")
	attachAreaBand(&d.BaseData, "equipment-deadlines", tplListe, areaStd{None: true}, listBandGroup(&d.BaseData, export))
	h.render(w, "equipment_deadlines", d)
}
