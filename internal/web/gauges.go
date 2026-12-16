package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"pdh/internal/core/stockscope"
)

// Messmittel und Kalibrierung (0.82.135, Entwurf 2026-12-09-messmittel-design): eigener Stamm wie
// das Material. Diese Datei: Rechte, Zustand, Laden und die Liste. Weitere Teile:
//
//	gauges_detail.go  Detailseite, Anlegen, Ändern, Löschen, Art mit „+“, Karte an der Anlage
//	gauges_ops.go     Kalibrierung erfassen, Ausgeben, Zurücknehmen, Versenden, Ticket, Schein
//	gauges_job.go     Fristen-Lauf mit Aufgaben, Startseiten-Widget, Strg+K
//
// Die Abteilung eines Messmittels ist die eigene (department_id), sonst die seiner Anlage
// (Einsatzort) und seines Lagerorts (Sicht gauge_department, Migration 269). Ohne Abteilung
// sieht es jeder mit dem Recht irgendwo. „Gesperrt“ ist kein gespeicherter Zustand: er gilt,
// sobald die Frist (next_due) vor dem heutigen Ortstag liegt.

const (
	gaugeRef            = "gauge"
	refGaugeCalibration = "gauge_calibration" // Anhänge (Kalibrierscheine) einer Kalibrierung – privat, nur über /gauges/{id}/files

	permGaugesView      = "gauges.view"
	permGaugesEdit      = "gauges.edit"
	permGaugesIssue     = "gauges.issue"
	permGaugesCalibrate = "gauges.calibrate"
	permGaugesAdmin     = "gauges.admin"

	gaugeShowLimit = 500
	gaugeCSVLimit  = 20000
)

// gaugeState: Zustand für die Anzeige (Reihenfolge der Wichtigkeit).
const (
	gaugeStRetired   = "retired"
	gaugeStExternal  = "external"
	gaugeStBlocked   = "blocked"
	gaugeStIssued    = "issued"
	gaugeStDue       = "due"
	gaugeStAvailable = "available"
)

// gaugeStateLabels: Beschriftung je Zustand (deutsch, übersetzt über t).
var gaugeStateLabels = map[string]string{
	gaugeStRetired:   "Ausgemustert",
	gaugeStExternal:  "Extern bei Kalibrierstelle",
	gaugeStBlocked:   "Gesperrt (Frist abgelaufen)",
	gaugeStIssued:    "Ausgegeben",
	gaugeStDue:       "Bald fällig",
	gaugeStAvailable: "Verfügbar",
}

// gaugeStateClass: Farbklasse der Marke (b-red, b-amber, b-green, b-gray wie die übrigen Listen).
var gaugeStateClass = map[string]string{
	gaugeStRetired: "b-gray", gaugeStExternal: "b-blue", gaugeStBlocked: "b-red",
	gaugeStIssued: "b-blue", gaugeStDue: "b-amber", gaugeStAvailable: "b-green",
}

// gaugeToday: heutiger Ortstag als Mitternacht UTC (wie DATE-Spalten von pgx).
func gaugeToday() time.Time { return localDate(time.Now().In(workLocation)) }

// gaugeStateOf: Zustand aus gespeichertem Status, Frist und Vorlauf. today = gaugeToday().
// Rückgabe: Zustand und Tage bis zur Frist (negativ = überfällig; 0 ohne Frist).
func gaugeStateOf(status string, next *time.Time, today time.Time, lead int) (string, int) {
	days := 0
	overdue := false
	if next != nil {
		days = int(next.Sub(today).Hours() / 24)
		overdue = next.Before(today)
	}
	switch {
	case status == "retired":
		return gaugeStRetired, days
	case status == "external":
		return gaugeStExternal, days
	case overdue:
		return gaugeStBlocked, days
	case status == "issued":
		return gaugeStIssued, days
	case next != nil && days <= lead:
		return gaugeStDue, days
	}
	return gaugeStAvailable, days
}

// gaugeIssuable: kann das Messmittel ausgegeben werden? Gesperrte, externe, ausgegebene und
// ausgemusterte nicht (der Server prüft es unter Zeilensperre noch einmal).
func gaugeIssuable(status string, next *time.Time, today time.Time) bool {
	return status == "available" && (next == nil || !next.Before(today))
}

// gaugeAddMonths: done + n Monate; der Tag bleibt (31. Januar + 1 Monat = 28./29. Februar).
func gaugeAddMonths(done time.Time, n int) time.Time {
	y, m, d := done.Date()
	first := time.Date(y, m, 1, 0, 0, 0, 0, time.UTC).AddDate(0, n, 0)
	last := first.AddDate(0, 1, -1).Day()
	if d > last {
		d = last
	}
	return time.Date(first.Year(), first.Month(), d, 0, 0, 0, 0, time.UTC)
}

// gaugeRec: ein Messmittel mit den Namen, die Liste und Detail zeigen.
type gaugeRec struct {
	ID, Number, Name                      string
	KindID, Kind, Serial                  string
	ManufacturerID, Manufacturer          string
	Range, Resolution, Accuracy, Notes    string
	InfraID, StorageID, DepartmentID      string
	ResponsibleID, Responsible            string
	CalibPartnerID, CalibPartner          string
	Status, TaskID                        string
	IssuedToID, Holder                    string
	IntervalMonths, LeadDays              int
	NextDue, LastCalibrated               *time.Time
	IssuedAt                              *time.Time
	ExternalSince                         *time.Time
	Active                                bool
	InfraName, InfraPath, StoragePath     string
	State, StateLabel, StateClass, URLSel string
	DaysLeft                              int
	Selected                              bool
	NoResponsible                         bool // Aufgabe ohne Zuständigen: Hinweis in der Liste
	Frame                                 bool // Zeile im neuen Rahmen (klappt die Kurzansicht auf)
	Fixed                                 bool // Aufbewahrung am Einsatzort (fest verbaut)
	DeptName                              string
	CalibDeptID, CalibDept, Officers      string // interne Prüfstelle samt Prüfverantwortlichen
	InfraDepts                            []string
}

func fmtDay(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.Format("02.01.2006")
}
func fmtDayISO(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.Format("2006-01-02")
}

func (g gaugeRec) NextDueText() string  { return fmtDay(g.NextDue) }
func (g gaugeRec) NextDueISO() string   { return fmtDayISO(g.NextDue) }
func (g gaugeRec) LastCalText() string  { return fmtDay(g.LastCalibrated) }
func (g gaugeRec) LastCalISO() string   { return fmtDayISO(g.LastCalibrated) }
func (g gaugeRec) ExternalText() string { return fmtDay(g.ExternalSince) }
func (g gaugeRec) Overdue() bool {
	return g.State == gaugeStBlocked || (g.DaysLeft < 0 && g.NextDue != nil && g.State == gaugeStExternal)
}
func (g gaugeRec) IssuedText() string {
	if g.IssuedAt == nil {
		return ""
	}
	return g.IssuedAt.In(workLocation).Format("02.01.2006 15:04")
}

// DaysText: „in 12 Tagen“, „heute“, „seit 3 Tagen überfällig“.
func (g gaugeRec) DaysText() string {
	if g.NextDue == nil {
		return ""
	}
	switch {
	case g.DaysLeft == 0:
		return "heute"
	case g.DaysLeft > 0:
		return fmt.Sprintf("in %d Tagen", g.DaysLeft)
	}
	return fmt.Sprintf("seit %d Tagen überfällig", -g.DaysLeft)
}

// gaugeSelect: Spalten und Verknüpfungen für Liste, Detail, Widget und Aufgabenlauf.
const gaugeSelect = `SELECT g.id::text, g.number, g.name, COALESCE(g.kind_id::text, ''), COALESCE(k.name, ''), g.serial_no,
		COALESCE(g.manufacturer_id::text, ''), COALESCE(mp.name, ''), g.range_text, g.resolution_text, g.accuracy_text, g.notes,
		COALESCE(g.infrastructure_id::text, ''), COALESCE(g.storage_node_id::text, ''), COALESCE(g.department_id::text, ''),
		COALESCE(g.responsible_to::text, ''), COALESCE(TRIM(ru.first_name || ' ' || ru.last_name), ''),
		COALESCE(g.calib_partner_id::text, ''), COALESCE(cp.name, ''), g.status, COALESCE(g.calib_task_id::text, ''),
		COALESCE(g.issued_to::text, ''), COALESCE(TRIM(hu.first_name || ' ' || hu.last_name), ''),
		g.interval_months, g.lead_days, g.next_due, g.last_calibrated, g.issued_at, g.external_since, g.active,
		g.fixed_in_place, COALESCE(dp.name, ''), COALESCE(g.calib_department_id::text, ''), COALESCE(cd.name, ''),
		COALESCE((SELECT string_agg(TRIM(ou.first_name || ' ' || ou.last_name), ', ' ORDER BY ou.last_name, ou.first_name)
			FROM department_test_officers o JOIN users ou ON ou.id = o.user_id AND ou.active WHERE o.department_id = g.calib_department_id), ''),
		ARRAY(SELECT idp.department_id::text FROM infrastructure_department idp WHERE idp.infrastructure_id = g.infrastructure_id AND idp.department_id IS NOT NULL)
	FROM gauges g
	LEFT JOIN departments dp ON dp.id = g.department_id
	LEFT JOIN departments cd ON cd.id = g.calib_department_id
	LEFT JOIN gauge_kinds k ON k.id = g.kind_id
	LEFT JOIN business_partners mp ON mp.id = g.manufacturer_id
	LEFT JOIN business_partners cp ON cp.id = g.calib_partner_id
	LEFT JOIN users ru ON ru.id = g.responsible_to
	LEFT JOIN users hu ON hu.id = g.issued_to`

type pgxRowScanner interface{ Scan(dest ...any) error }

func scanGauge(row pgxRowScanner, today time.Time) (gaugeRec, error) {
	var g gaugeRec
	err := row.Scan(&g.ID, &g.Number, &g.Name, &g.KindID, &g.Kind, &g.Serial,
		&g.ManufacturerID, &g.Manufacturer, &g.Range, &g.Resolution, &g.Accuracy, &g.Notes,
		&g.InfraID, &g.StorageID, &g.DepartmentID, &g.ResponsibleID, &g.Responsible,
		&g.CalibPartnerID, &g.CalibPartner, &g.Status, &g.TaskID, &g.IssuedToID, &g.Holder,
		&g.IntervalMonths, &g.LeadDays, &g.NextDue, &g.LastCalibrated, &g.IssuedAt, &g.ExternalSince, &g.Active,
		&g.Fixed, &g.DeptName, &g.CalibDeptID, &g.CalibDept, &g.Officers, &g.InfraDepts)
	if err != nil {
		return g, err
	}
	g.State, g.DaysLeft = gaugeStateOf(g.Status, g.NextDue, today, g.LeadDays)
	g.StateLabel, g.StateClass = gaugeStateLabels[g.State], gaugeStateClass[g.State]
	if g.State == gaugeStExternal && g.CalibDeptID != "" {
		g.StateLabel = gaugeStateInternalLabel
	}
	g.NoResponsible = g.ResponsibleID == ""
	return g, nil
}

// gaugeVisibleSQL: Bedingung „Messmittel alias.id ist sichtbar“ für den Platzhalter $p (Wert:
// Sight.Arg()). nil = überall, leer = nichts, sonst Messmittel ohne Abteilung oder mit einer
// Abteilung aus $p.
func gaugeVisibleSQL(alias string, p int) string {
	col, ph := alias+".id", "$"+strconv.Itoa(p)+"::uuid[]"
	return `(` + ph + ` IS NULL OR (cardinality(` + ph + `) > 0 AND (` +
		col + ` NOT IN (SELECT gauge_id FROM gauge_department) OR ` +
		col + ` IN (SELECT gauge_id FROM gauge_department WHERE department_id = ANY(` + ph + `)))))`
}

// gaugeSight: wo die Person Messmittel sieht (gauges.view, samt Bereichsadministrator).
func (h *Handler) gaugeSight(r *http.Request) (stockscope.Sight, error) {
	return h.stockScopeFor(r, permGaugesView)
}

// gaugeFilter: die gelesene Auswahl der Liste.
type gaugeFilter struct {
	tab, q, infra, sel string
	until              *time.Time
	infraIDs           []string
	nodeIDs            []string // gewählter Knoten des Baums (?ort=, nur neuer Rahmen); nil = keiner
	sight              stockscope.Sight
	today              time.Time
}

type gaugeTabDef struct{ Key, Label, Icon, Cond string }

// gaugeTabDefs: Reiter der Liste; $1 = heutiger Tag.
var gaugeTabDefs = []gaugeTabDef{
	{"", "Alle", "ti-list", `g.status <> 'retired'`},
	{"verfuegbar", "Verfügbar", "ti-circle-check", `g.status = 'available' AND COALESCE(g.next_due >= $1::date, true)`},
	{"ausgegeben", "Ausgegeben", "ti-user-check", `g.status = 'issued' AND COALESCE(g.next_due >= $1::date, true)`},
	{"extern", "Extern", "ti-truck-delivery", `g.status = 'external'`},
	{"gesperrt", "Gesperrt", "ti-lock", `g.status IN ('available', 'issued') AND g.next_due < $1::date`},
	{"faellig", "Bald fällig", "ti-alarm", `g.status IN ('available', 'issued') AND g.next_due >= $1::date AND g.next_due - g.lead_days <= $1::date`},
	{"ausgemustert", "Ausgemustert", "ti-archive", `g.status = 'retired'`},
}

func gaugeFilterFrom(q url.Values, nodes []InfraNodeView) gaugeFilter {
	f := gaugeFilter{tab: q.Get("tab"), q: strings.TrimSpace(q.Get("q")), today: gaugeToday()}
	if r := []rune(f.q); len(r) > 100 {
		f.q = string(r[:100])
	}
	known := f.tab == ""
	for _, d := range gaugeTabDefs {
		known = known || d.Key == f.tab
	}
	if !known {
		f.tab = ""
	}
	if v := q.Get("anlage"); isUUIDString(v) {
		f.infra = v
		for id := range infraSubtreeIDs(nodes, v) {
			f.infraIDs = append(f.infraIDs, id)
		}
	}
	if v := q.Get("bis"); v != "" {
		if t, err := time.Parse("2006-01-02", v); err == nil {
			f.until = &t
		}
	}
	if v := q.Get("sel"); isUUIDString(v) {
		f.sel = v
	}
	return f
}

// where: Bedingungen samt Argumenten ($1 = heute, $2 = Sicht); withTab = Reiter mitrechnen.
func (f gaugeFilter) where(withTab bool) (string, []any) {
	args := []any{f.today, f.sight.Arg()}
	conds := []string{"$1::date IS NOT NULL", "g.active", "g.hidden_at IS NULL", gaugeVisibleSQL("g", 2)} // $1 immer benutzt, sonst kennt PostgreSQL seinen Typ nicht
	add := func(c string, v any) {
		args = append(args, v)
		conds = append(conds, strings.ReplaceAll(c, "$?", "$"+strconv.Itoa(len(args))))
	}
	if withTab {
		for _, d := range gaugeTabDefs {
			if d.Key == f.tab {
				conds = append(conds, "("+d.Cond+")")
			}
		}
	}
	if f.q != "" {
		add(`(g.number ILIKE $? OR g.name ILIKE $? OR g.serial_no ILIKE $? OR COALESCE(k.name, '') ILIKE $?
			OR COALESCE(TRIM(hu.first_name || ' ' || hu.last_name), '') ILIKE $?)`, "%"+escapeLike(f.q)+"%")
	}
	if len(f.infraIDs) > 0 {
		add("g.infrastructure_id = ANY($?::uuid[])", f.infraIDs)
	}
	if f.until != nil {
		add("g.next_due <= $?::date", *f.until)
	}
	if f.nodeIDs != nil {
		add("g.id = ANY($?::uuid[])", f.nodeIDs)
	}
	return " WHERE " + strings.Join(conds, " AND "), args
}

// loadGauges: Messmittel der Auswahl, nach Nummer (limit+1 = „mehr da?“).
func (h *Handler) loadGauges(ctx context.Context, f gaugeFilter, limit int) ([]gaugeRec, error) {
	where, args := f.where(true)
	rows, err := h.db.Query(ctx, gaugeSelect+where+` ORDER BY g.number LIMIT `+strconv.Itoa(limit), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []gaugeRec
	for rows.Next() {
		g, err := scanGauge(rows, f.today)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// loadGauge: ein Messmittel (ohne Sichtprüfung – die macht der Aufrufer mit hasPermRec).
func (h *Handler) loadGauge(ctx context.Context, id string) (gaugeRec, error) {
	return scanGauge(h.db.QueryRow(ctx, gaugeSelect+` WHERE g.id = $1::uuid AND g.hidden_at IS NULL`, id), gaugeToday())
}

// gaugeTabs: Reiter mit Anzahl unter derselben Auswahl (ohne den Reiter selbst).
func (h *Handler) gaugeTabs(ctx context.Context, f gaugeFilter, q url.Values) []ListTab {
	where, args := f.where(false)
	parts := make([]string, 0, len(gaugeTabDefs))
	for _, d := range gaugeTabDefs {
		parts = append(parts, "COUNT(*) FILTER (WHERE "+d.Cond+")")
	}
	counts := make([]int, len(parts))
	dest := make([]any, len(parts))
	for i := range counts {
		dest[i] = &counts[i]
	}
	if err := h.db.QueryRow(ctx, `SELECT `+strings.Join(parts, ", ")+` FROM gauges g
		LEFT JOIN gauge_kinds k ON k.id = g.kind_id LEFT JOIN users hu ON hu.id = g.issued_to`+where, args...).Scan(dest...); err != nil {
		componentLog("messmittel").Warn().Err(err).Msg("messmittel zählen")
	}
	clean := url.Values{}
	for k, v := range q {
		if k != "tab" && k != "sel" && k != "export" {
			clean[k] = v
		}
	}
	tabs := make([]ListTab, 0, len(gaugeTabDefs))
	for i, d := range gaugeTabDefs {
		set := map[string]string{"tab": d.Key}
		tabs = append(tabs, ListTab{Key: d.Key, Label: d.Label, Icon: d.Icon, URL: listURL("/gauges", clean, set), Count: counts[i], Active: f.tab == d.Key})
	}
	return tabs
}

// GaugesData: Seite „Messmittel“.
type GaugesData struct {
	BaseData
	Rows                []gaugeRec
	Groups              []listGroup[gaugeRec]
	Grouped             bool
	Tabs                []ListTab
	Search, Infra       string
	InfraLabel, Until   string
	Sel                 *gaugeRec
	SelBrief            *gaugeBrief
	CanEdit             bool
	Shown, Limit        int
	Capped              bool
	ExportURL, ResetURL string
	BaseURL             string
	Error, Msg          string
	Tools               listTools
	Node                string // gewählter Knoten des Baums (?ort=)
}

// gaugeBrief: Kurzansicht (Aside der Liste, /gauges/{id}/brief) mit den erlaubten Aktionen.
type gaugeBrief struct {
	G                                                   gaugeRec
	CanEdit, CanIssue, CanCalibrate                     bool
	MayIssue, MayReturn, MaySend, MayReceive, MayRetire bool
	MayCalibrate                                        bool
	Calibrations                                        []gaugeCalibRow
	TaskTitle                                           string
	OnDetail                                            bool          // auf der Detailseite selbst: ohne "Öffnen"
	Frame                                               bool          // neuer Rahmen: keine Knöpfe, die stehen im Menüband
	Groups                                              []ribbonGroup // Menüband für die aufgeklappte Zeile
	Lang                                                string
}

// GaugesPage: GET /gauges – Liste mit Reitern, Gruppen nach Anlage und Kurzansicht.
func (h *Handler) GaugesPage(w http.ResponseWriter, r *http.Request) {
	if !h.hasPerm(r, permGaugesView) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	if h.db == nil {
		http.Error(w, "Keine Datenbank", http.StatusServiceUnavailable)
		return
	}
	ctx, q := r.Context(), r.URL.Query()
	nodes := h.infraTreeFor(r)
	f := gaugeFilterFrom(q, nodes)
	sight, err := h.gaugeSight(r)
	if err != nil {
		componentLog("messmittel").Error().Err(err).Msg("abteilungen für messmittel")
		http.Error(w, "Die Daten konnten nicht geladen werden.", http.StatusInternalServerError)
		return
	}
	f.sight = sight
	paths := infraPathByID(nodes)
	lang := h.requestLang(r)
	_, storageByID, storageForeign := h.stockVisiblePaths(ctx, sight) // Lagerorte anderer Abteilungen ohne Pfad

	// Neuer Rahmen (gauges_tree.go): Baum links nach Einsatz- bzw. Aufbewahrungsort; Anlagen
	// ohne Zugang erscheinen ohne Namen, auch in Liste, Gruppen und Export.
	bd := h.baseData(r, "gauges", "Messmittel", "Messmittel")
	if id := q.Get("sel"); bd.NewFrame && bareUUIDRe.MatchString(id) && q.Get("open") == "" && q.Get("export") == "" {
		v := r.URL.Query()
		v.Del("sel")
		v.Set("open", id)
		http.Redirect(w, r, "/gauges?"+v.Encode(), http.StatusSeeOther)
		return
	}
	var places gaugePlaces
	var treeRows []gaugeRec
	node := ""
	treeFailed := false
	if bd.NewFrame {
		places = h.gaugePlacesFor(ctx, sight, nodes)
		if treeRows, err = h.gaugeTreeRows(ctx, f); err != nil {
			componentLog("messmittel").Error().Err(err).Msg("messmittel-baum laden")
			treeFailed = true
		}
		if node = gaugeNodeParam(q.Get("ort")); node != "" {
			f.nodeIDs = places.idsUnder(node, treeRows, lang)
		}
		paths = places.shownPaths(lang)
		nodes = places.Infra
	}

	fill := func(g *gaugeRec) {
		g.Frame = bd.NewFrame
		g.InfraPath = paths[g.InfraID]
		g.StoragePath = stockNodePath(lang, g.StorageID, storageByID, storageForeign)
		gaugePlace(g, lang, sight)
		g.InfraName = g.InfraPath
		if i := strings.LastIndex(g.InfraPath, " › "); i >= 0 {
			g.InfraName = g.InfraPath[i+len(" › "):]
		}
	}

	if q.Get("export") == "csv" {
		rows, err := h.loadGauges(ctx, f, gaugeCSVLimit+1)
		if err != nil {
			componentLog("messmittel").Error().Err(err).Msg("messmittel exportieren")
			http.Error(w, "Die Daten konnten nicht geladen werden.", http.StatusInternalServerError)
			return
		}
		if len(rows) > gaugeCSVLimit {
			http.Error(w, fmt.Sprintf("Mehr als %d Messmittel – bitte den Filter enger stellen und erneut exportieren.", gaugeCSVLimit), http.StatusRequestEntityTooLarge)
			return
		}
		recs := make([][]string, 0, len(rows))
		for _, g := range rows {
			fill(&g)
			recs = append(recs, []string{g.Number, g.Name, g.Kind, g.Serial, g.Manufacturer, g.Range, g.Resolution, g.Accuracy,
				g.InfraPath, g.StoragePath, g.StateLabel, g.Holder, g.LastCalText(), g.NextDueText(), g.Responsible})
		}
		writeListCSV(w, "messmittel_"+gaugeToday().Format("2006-01-02")+".csv",
			[]string{"Nummer", "Bezeichnung", "Art", "Seriennummer", "Hersteller", "Messbereich", "Auflösung", "Genauigkeit",
				"Einsatzort", "Aufbewahrungsort", "Zustand", "Ausgegeben an", "Letzte Kalibrierung", "Nächste Frist", "Verantwortlich"}, recs)
		return
	}

	d := GaugesData{
		BaseData: bd, Node: node,
		Grouped: q.Get("gruppe") != "keine",
		Search:  f.q, Infra: f.infra, Limit: gaugeShowLimit, BaseURL: "/gauges", ResetURL: "/gauges",
		CanEdit: h.hasPerm(r, permGaugesEdit), Msg: q.Get("msg"),
	}
	if f.until != nil {
		d.Until = f.until.Format("2006-01-02")
	}
	d.InfraLabel = workInfraLabel(nodes, f.infra, nil)
	d.ExportURL = listURL(d.BaseURL, q, map[string]string{"export": "csv", "sel": ""})
	d.Tabs = h.gaugeTabs(ctx, f, q)
	rows, err := h.loadGauges(ctx, f, gaugeShowLimit+1)
	if err != nil {
		componentLog("messmittel").Error().Err(err).Msg("messmittel laden")
		d.Error = "Die Messmittel konnten nicht geladen werden."
	}
	if treeFailed && node != "" { // ohne Baum ist der Ortsfilter leer: nicht als leere Liste ausgeben
		d.Error = "Die Messmittel konnten nicht geladen werden."
	}
	if len(rows) > gaugeShowLimit {
		rows, d.Capped = rows[:gaugeShowLimit], true
	}
	for i := range rows {
		fill(&rows[i])
		rows[i].URLSel = listURL(d.BaseURL, q, map[string]string{"sel": rows[i].ID}) + "#gl-detail"
		if rows[i].ID == f.sel && !bd.NewFrame {
			rows[i].Selected = true
		}
	}
	d.Rows, d.Shown = rows, len(rows)
	if f.sel != "" && !bd.NewFrame && h.hasPermRec(r, permGaugesView, gaugeRef, f.sel) {
		if g, err := h.loadGauge(ctx, f.sel); err == nil {
			fill(&g)
			d.Sel = &g
			d.SelBrief = h.gaugeBriefFor(r, g)
		}
	}
	info := fmt.Sprintf(tr(d.Lang, "%d Messmittel"), d.Shown)
	if d.Capped {
		info += " · " + fmt.Sprintf(tr(d.Lang, "es werden die ersten %d gezeigt – Filter enger stellen oder exportieren"), gaugeShowLimit)
	}
	d.Tools = listToolsFor(&d.BaseData, d.BaseURL, q, d.Grouped, true, d.ExportURL, info)
	if d.Grouped {
		if bd.NewFrame { // Gruppen wie der Baum: Anlage, Lagerort, extern, ohne Zugang, ohne Ort
			d.Groups = places.groups(rows, d.Lang)
		} else {
			d.Groups = groupRowsByInfra(rows, func(g gaugeRec) (string, string) { return g.InfraID, g.InfraName }, nodes)
		}
		for i := range d.Groups {
			if k := d.Groups[i].Key; k != "" {
				d.Groups[i].URL = listURL(d.BaseURL, q, map[string]string{d.groupParam(): k, "sel": "", "open": ""})
			}
		}
	}
	if d.NewFrame && q.Get("embed") != "1" {
		// aufgeklappte Zeile (?open=): nur eine Zeile der Liste, also sichtbar
		openID := "" // Tasten der Zeile liefert die Kurzansicht, das Band bleibt ohne Auswahl
		if id := q.Get("open"); bareUUIDRe.MatchString(id) {
			for i := range rows {
				if rows[i].ID == id {
					openID = id
				}
			}
		}
		fr := h.gaugeFrameFor(r, d.Lang, "list", nil)
		tq := url.Values{}
		for k, v := range q {
			tq[k] = v
		}
		tq.Set("tab", f.tab)
		tq.Set("q", f.q)
		v := buildGaugeTree(gaugeTreeInput{Places: places, Rows: treeRows, Tab: f.tab, Node: node, SelID: openID, Query: tq, Today: f.today, Lang: d.Lang})
		v.View = "tree"
		for _, k := range []string{"ort", "open", "q", "tab", "anlage", "bis"} {
			if q.Get(k) != "" {
				v.View = "list"
			}
		}
		fr.Tree = &v
		attachGaugeFrame(&d.BaseData, fr)
	} else if d.NewFrame {
		attachGaugeFrame(&d.BaseData, h.gaugeFrameFor(r, d.Lang, "list", nil))
	}
	h.render(w, "gauges", d)
}

// groupParam: Parameter des Gruppenkopfs – im neuen Rahmen der Knoten des Baums.
func (d GaugesData) groupParam() string {
	if d.NewFrame {
		return "ort"
	}
	return "anlage"
}
