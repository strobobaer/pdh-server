package web

// Schichtplan als PDF (0.82.205): GET /planner/pdf – sieht aus wie das Raster im Planer (Schichten,
// Sonderdienste, Abwesend), eine Woche je Seite im Querformat. Die Daten kommen aus
// derselben Funktion wie die Planer-Seite (fillShiftWeek), gezeichnet wird in shift_pdf_render.go.
//
// Rechte: shifts.view mit Abteilungsebene; gedruckt werden nur Personen aus erlaubten Abteilungen.
// Abwesenheiten, Entwürfe und Telefonnummern wie im Planer. Notizen der Einteilung werden nicht gedruckt.

import (
	"context"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"pdh/internal/modules/document"
)

const (
	shiftPDFMaxWeeks = 8
	shiftPDFPerm     = "shifts.view"
)

// shiftPDFQuery: geprüfte Angaben der Anfrage.
type shiftPDFQuery struct {
	From, To           time.Time
	Depts              []string // leer = alle erlaubten
	Group, Plan, Model string   // "" = alle
	Resp               []string // Verantwortliche über der Tabelle
	RespText           string   // Freitext dazu (z. B. externe Firma)
	RespSel            bool     // im PDF-Fenster gewählt (auch „niemand“)
	A3                 bool
}

type shiftPDFDay struct {
	Date    time.Time
	Holiday string
	Outside bool // Monatsausdruck: Tag außerhalb des Monats
}

// shiftPDFChip: ein Name in einem Feld.
type shiftPDFChip struct {
	Name           string
	Mobile         string // Nummern nur bei „Telefon anzeigen“ bzw. externen Einträgen
	Landline       string
	Wrap           bool   // Bereitschaft: ganze Feldbreite, langer Name bricht um
	Note           string // „Urlaub“, „abwesend“ …
	Color          string // nur in der Zeile „Abwesend“
	Draft, Pending bool
	External       bool // ohne Benutzerkonto
	Hatch          bool // Urlaub: schraffiert, auch in Schwarzweiß erkennbar
}

type shiftPDFCell struct {
	People []shiftPDFChip
	Under  bool
}

type shiftPDFRow struct {
	Title, Sub, Color string
	MinStaff          int
	Standby           bool // Bereitschaft: doppelt so hoch
	Cells             [7]shiftPDFCell
}

type shiftPDFWeek struct {
	Days           [7]shiftPDFDay
	Shifts, Duties []shiftPDFRow
	Away           *shiftPDFRow // nil = in der Woche niemand abwesend
}

// shiftPDFDoc: alles, was auf dem Ausdruck steht.
type shiftPDFDoc struct {
	Lang                    string
	A3                      bool
	Portrait                bool     // A4 hoch
	Dept                    string   // gewählte Abteilungen (Dateiname)
	Title                   []string // Abteilungen für die Kopfzeile
	Group, Plan, Model      string   // Namen für den Kopf
	Responsible             []string
	Weeks                   []shiftPDFWeek
	HasDraft, HasPending    bool
	HasExternal             bool
	Stamp                   time.Time
	Company, Address, Legal string
	Logo                    string
	By                      string
	Frame                   *shiftFrame // Firmenkopf (nil = Kopf und Fuß wie fest eingebaut)
}

// shiftPDFDepts: Abteilungen, in denen die Person shifts.view hat (all = überall).
func (h *Handler) shiftPDFDepts(ctx context.Context, uid, role string) (all bool, ids []string, err error) {
	all, roots := h.rbac.Scope(uid, role, shiftPDFPerm)
	lim := h.adminHomeDepts(ctx, uid, role) // Stammabteilung eines Administrators (Modus „on“): nur diese Abteilungen
	if all && len(lim) > 0 {
		return false, lim, nil
	}
	if all {
		return true, nil, nil
	}
	ids = []string{}
	if len(roots) == 0 {
		return false, ids, nil
	}
	rows, err := h.db.Query(ctx, `SELECT id::text FROM departments ORDER BY id`)
	if err != nil {
		return false, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return false, nil, err
		}
		if h.rbac.HasPermissionInDepartment(uid, role, shiftPDFPerm, []string{id}) && (len(lim) == 0 || adminHomeMissing(lim, []string{id}) == "") {
			ids = append(ids, id)
		}
	}
	return false, ids, rows.Err()
}

// shiftPDFChoices: Auswahl im Druckfenster des Planers.
type shiftPDFChoices struct {
	All          bool // Recht gilt überall
	Depts, Plans []partnerOption
	People       []partnerOption // wählbare Verantwortliche
	Resp         map[string]bool // vorbelegt für die gewählten Abteilungen
	RespByDept   string          // gemerkte Wahl je Abteilungsauswahl (JSON)
	RespText     string
}

// shiftPDFChoicesFor: nur Abteilungen mit Recht und Pläne mit Einteilungen in diesem Bereich
// (Entwürfe nur für Planende).
func (h *Handler) shiftPDFChoicesFor(r *http.Request) shiftPDFChoices {
	var out shiftPDFChoices
	u := getUser(r)
	if h.db == nil || h.rbac == nil || u == nil {
		return out
	}
	ctx := r.Context()
	all, depts, err := h.shiftPDFDepts(ctx, u.ID, string(u.Role))
	if err != nil {
		componentLog("planer").Warn().Err(err).Msg("abteilungen fuer pdf")
		return out
	}
	if depts == nil {
		depts = []string{}
	}
	out.All = all
	out.Depts = h.simpleOptions(ctx, `SELECT id::text, name FROM departments WHERE active AND ($1::boolean OR id = ANY($2::uuid[])) ORDER BY name`, all, depts)
	out.Plans = h.simpleOptions(ctx, `SELECT p.id::text, p.name || ' (' || to_char(p.start_date, 'DD.MM.') || '–' || to_char(p.end_date, 'DD.MM.YYYY') || ')'
		FROM shift_plans p WHERE (p.status = 'published' OR $3::boolean) AND p.end_date >= CURRENT_DATE - 92
		  AND EXISTS (SELECT 1 FROM shift_assignments sa JOIN users u ON u.id = sa.user_id
		       WHERE sa.plan_id = p.id AND ($1::boolean OR u.department_id = ANY($2::uuid[])))
		ORDER BY p.start_date DESC, lower(p.name) LIMIT 100`, all, depts, h.canShiftPlan(r))
	out.People = h.simpleOptions(ctx, `SELECT id::text, TRIM(first_name || ' ' || last_name) FROM users
		WHERE active AND NOT is_system_user AND NOT is_bot AND id <> $3::uuid AND ($1::boolean OR department_id = ANY($2::uuid[]))
		ORDER BY lower(last_name), lower(first_name)`, all, depts, pdhSystemUserID)
	return out
}

const (
	shiftPDFRespPref = "planner_resp"
	shiftPDFRespMark = "t:" // Freitext in der gemerkten Wahl
	shiftPDFRespMax  = 200
)

// shiftPDFRespSplit: gemerkte Wahl in Personen und Freitext.
func shiftPDFRespSplit(list []string) (ids []string, text string) {
	for _, v := range list {
		if t, ok := strings.CutPrefix(v, shiftPDFRespMark); ok {
			text = t
		} else if bareUUIDRe.MatchString(v) {
			ids = append(ids, v)
		}
	}
	return ids, text
}

// shiftPDFRespKey: eine gemerkte Wahl je Abteilungsauswahl.
func shiftPDFRespKey(depts []string) string {
	k := slices.Clone(depts)
	slices.Sort(k)
	return strings.Join(k, ",")
}

func (h *Handler) shiftPDFRespSaved(ctx context.Context, uid string) map[string][]string {
	out := map[string][]string{}
	if v := h.userPref(ctx, uid, shiftPDFRespPref); v != "" {
		if err := json.Unmarshal([]byte(v), &out); err != nil {
			return map[string][]string{}
		}
	}
	return out
}

// shiftPDFResponsible: Vorbelegung im PDF-Fenster passend zur Abteilungswahl der Seite.
func (h *Handler) shiftPDFResponsible(r *http.Request, d *PlannerData) {
	u := getUser(r)
	if u == nil || h.db == nil {
		return
	}
	saved := h.shiftPDFRespSaved(r.Context(), u.ID)
	d.PDF.Resp = map[string]bool{}
	ids, text := shiftPDFRespSplit(saved[shiftPDFRespKey(d.DeptIDs)])
	for _, id := range ids {
		d.PDF.Resp[id] = true
	}
	d.PDF.RespText = text
	b, err := json.Marshal(saved)
	if err == nil {
		d.PDF.RespByDept = string(b)
	}
}

// shiftPDFRange: Zeitraum aus Beginn und Umfang („1“ … „8“ Wochen ab Montag oder „month“).
func shiftPDFRange(from time.Time, span string) (time.Time, time.Time, bool) {
	if span == "month" {
		first := time.Date(from.Year(), from.Month(), 1, 0, 0, 0, 0, time.Local)
		return first, first.AddDate(0, 1, -1), true
	}
	if span == "" {
		span = "1"
	}
	n, err := strconv.Atoi(span)
	if err != nil || n < 1 || n > shiftPDFMaxWeeks {
		return time.Time{}, time.Time{}, false
	}
	start := mondayOf(from)
	return start, start.AddDate(0, 0, 7*n-1), true
}

func shiftPDFParse(r *http.Request) (q shiftPDFQuery, ok bool) {
	v := r.URL.Query()
	from := time.Now()
	if s := v.Get("from"); s != "" {
		t, err := time.ParseInLocation(dayISO, s, time.Local)
		if err != nil || t.Year() < 2000 || t.Year() > 2100 {
			return q, false
		}
		from = t
	}
	if q.From, q.To, ok = shiftPDFRange(from, v.Get("span")); !ok {
		return q, false
	}
	for _, f := range []struct {
		dst *string
		key string
	}{{&q.Group, "group"}, {&q.Plan, "plan"}, {&q.Model, "model"}} {
		s := strings.ToLower(strings.TrimSpace(v.Get(f.key)))
		if s != "" && !bareUUIDRe.MatchString(s) {
			return q, false
		}
		*f.dst = s
	}
	seen := map[string]bool{}
	for _, s := range v["dept"] {
		s = strings.ToLower(strings.TrimSpace(s))
		if s == "" || seen[s] {
			continue
		}
		if !bareUUIDRe.MatchString(s) || len(q.Depts) >= 200 {
			return q, false
		}
		seen[s] = true
		q.Depts = append(q.Depts, s)
	}
	q.RespSel = v.Get("respsel") != ""
	q.RespText = plannerExtClean(v.Get("resp_text"), shiftPDFRespMax)
	for _, s := range v["resp"] {
		s = strings.ToLower(strings.TrimSpace(s))
		if s == "" || slices.Contains(q.Resp, s) {
			continue
		}
		if !bareUUIDRe.MatchString(s) || len(q.Resp) >= 10 {
			return q, false
		}
		q.Resp = append(q.Resp, s)
	}
	switch v.Get("format") {
	case "", "a4", "a4p":
	case "a3":
		q.A3 = true
	default:
		return q, false
	}
	return q, true
}

// shiftFormat: ausdrücklich gewähltes Format (Schlüssel aus planSizes) geht vor; leer („Wie im Dokument“, Vorgabe des
// Planer-Dialogs) nimmt das Format des Dokuments, ohne Dokument A4 quer.
func shiftFormat(param string, def *document.Definition) string {
	if _, ok := planSizes[param]; ok {
		return param
	}
	if def == nil || def.Plan == nil {
		return "a4"
	}
	return planSizeOf(def.Format)
}

func (d *shiftPDFDoc) setSize(size string) { d.A3, d.Portrait = size == "a3", size == "a4p" }

var (
	errShiftPDFForbidden = errors.New("Für diese Abteilung darfst du den Schichtplan nicht sehen.")
	errShiftPDFNotFound  = errors.New("Abteilung, Plan oder Auswahl nicht gefunden.")
)

// PlannerShiftPDF: GET /planner/pdf?from=&span=&dept=(mehrfach)&group=&plan=&model=&resp=(mehrfach)&format=a4|a3|a4p
func (h *Handler) PlannerShiftPDF(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	u := getUser(r)
	if u == nil || u.ID == "" || h.rbac == nil || !h.canPlannerView(r) {
		http.Error(w, tr(lang, "Keine Berechtigung für den Schichtplan."), http.StatusForbidden)
		return
	}
	kind, ok := h.officeKind(w, r)
	if !ok {
		return
	}
	q, ok := shiftPDFParse(r)
	if !ok {
		http.Error(w, tr(lang, "Zeitraum oder Auswahl ungültig."), http.StatusBadRequest)
		return
	}
	doc, err := h.loadShiftPDF(r, q)
	switch {
	case errors.Is(err, errShiftPDFForbidden):
		http.Error(w, tr(lang, errShiftPDFForbidden.Error()), http.StatusForbidden)
		return
	case errors.Is(err, errShiftPDFNotFound):
		http.Error(w, tr(lang, errShiftPDFNotFound.Error()), http.StatusNotFound)
		return
	}
	var data []byte
	if err == nil {
		var def *document.Definition
		def, err = h.specialDefErr(r.Context(), document.KindScheduleShift)
		tpl, _ := shiftTemplateOf(def)
		doc.setSize(shiftFormat(r.URL.Query().Get("format"), def))
		if err == nil {
			doc.Frame, err = h.shiftFrame(r.Context(), def, !doc.Portrait, getUser(r).ID)
		}
		if err == nil && kind != "" {
			h.writeOffice(w, r, shiftOfficeDoc(doc, tpl), kind, shiftFileName(doc, q))
			return
		}
		if err == nil {
			data, err = renderShiftPDFWith(doc, tpl)
		}
	}
	if err != nil {
		componentLog("planer").Error().Err(err).Msg("schichtplan als pdf")
		http.Error(w, tr(lang, "Das PDF konnte nicht erstellt werden. Bitte später erneut versuchen."), http.StatusInternalServerError)
		return
	}
	format := r.URL.Query().Get("format")
	printChoose(r, printChoice{Param: "format", Label: "Format", Value: format, Options: []KindOption{
		{"", "Wie im Dokument"}, {"a4p", "A4 hoch"}, {"a4", "A4 quer"}, {"a3", "A3 quer (viele Personen)"}}})
	name := shiftFileName(doc, q) + ".pdf"
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-store")
	_, _ = w.Write(data)
}

// shiftFileName: Dateiname ohne Endung.
func shiftFileName(doc *shiftPDFDoc, q shiftPDFQuery) string {
	name := tr(doc.Lang, "Schichtplan")
	if doc.Dept != "" {
		name += " " + doc.Dept
	}
	return safeFileName(name + " " + q.From.Format(dayISO) + " " + q.To.Format(dayISO))
}

// Urlaub wie im Teamkalender des Planers, alle anderen Gründe einheitlich grau („abwesend“).
var shiftPDFAbsenceColor = map[string]string{"vacation": "#10B981", "other": "#94A3B8"}

// loadShiftPDF lädt den Ausdruck im Rahmen der Rechte der angemeldeten Person.
func (h *Handler) loadShiftPDF(r *http.Request, q shiftPDFQuery) (*shiftPDFDoc, error) {
	ctx := r.Context()
	u := getUser(r)
	lang := h.requestLang(r)
	all, depts, err := h.shiftPDFDepts(ctx, u.ID, string(u.Role))
	if err != nil {
		return nil, err
	}
	if !all && len(depts) == 0 {
		return nil, errShiftPDFForbidden
	}
	if depts == nil {
		depts = []string{}
	}
	d := &shiftPDFDoc{Lang: lang, A3: q.A3, Stamp: time.Now()}

	// Auswahl prüfen: fremde Abteilung 403, Unbekanntes 404
	lookup := func(sql string, args ...any) (string, error) {
		rows, err := h.db.Query(ctx, sql, args...)
		if err != nil {
			return "", err
		}
		defer rows.Close()
		var s string
		if !rows.Next() {
			if err := rows.Err(); err != nil {
				return "", err
			}
			return "", errShiftPDFNotFound
		}
		if err := rows.Scan(&s); err != nil {
			return "", err
		}
		return s, rows.Err()
	}
	var deptNames []string
	for _, id := range q.Depts {
		name, err := lookup(`SELECT name FROM departments WHERE id = $1::uuid`, id)
		if err != nil {
			return nil, err
		}
		if !all && adminHomeMissing(depts, []string{id}) != "" { // depts: die Abteilungen mit Recht (und innerhalb der Stammabteilung)
			return nil, errShiftPDFForbidden
		}
		deptNames = append(deptNames, name)
	}
	d.Dept = strings.Join(deptNames, ", ")
	switch {
	case len(q.Depts) > 0:
		d.Title = deptNames
	case all:
		d.Title = []string{tr(lang, "Alle Abteilungen")}
	default:
		for _, o := range h.simpleOptions(ctx, `SELECT id::text, name FROM departments WHERE id = ANY($1::uuid[]) ORDER BY name`, depts) {
			d.Title = append(d.Title, o.Label)
		}
	}
	if q.Group != "" {
		if d.Group, err = lookup(`SELECT name FROM user_groups WHERE id = $1::uuid`, q.Group); err != nil {
			return nil, err
		}
	}
	if q.Model != "" {
		if d.Model, err = lookup(`SELECT name FROM shift_models WHERE id = $1::uuid`, q.Model); err != nil {
			return nil, err
		}
	}
	planner := h.canShiftPlan(r)
	if q.Plan != "" {
		// Der Name eines Plans ohne Einteilung im eigenen Bereich verlässt den Server nicht.
		if d.Plan, err = lookup(`SELECT p.name FROM shift_plans p WHERE p.id = $1::uuid AND (p.status = 'published' OR $4::boolean)
			AND ($2::boolean OR EXISTS (SELECT 1 FROM shift_assignments sa JOIN users u ON u.id = sa.user_id
			     WHERE sa.plan_id = p.id AND u.department_id = ANY($3::uuid[])))`, q.Plan, all, depts, planner); err != nil {
			return nil, err
		}
	}

	restrict, allowed := false, map[string]bool{}
	if len(q.Depts) > 0 {
		restrict = true
		for _, id := range q.Depts {
			allowed[id] = true
		}
	} else if !all {
		restrict = true
		for _, id := range depts {
			allowed[id] = true
		}
	}
	for monday := mondayOf(q.From); !monday.After(q.To); monday = monday.AddDate(0, 0, 7) {
		week, err := h.shiftPDFWeekData(r, q, d, monday, planner, restrict, allowed)
		if err != nil {
			return nil, err
		}
		d.Weeks = append(d.Weeks, week)
	}

	// Verantwortliche: nur Personen, die die angemeldete Person sehen darf
	resp, text := q.Resp, q.RespText
	saved := h.shiftPDFRespSaved(ctx, u.ID)
	key := shiftPDFRespKey(q.Depts)
	if !q.RespSel && len(resp) == 0 && text == "" {
		resp, text = shiftPDFRespSplit(saved[key])
	}
	var kept []string
	if len(resp) > 0 {
		for _, o := range h.simpleOptions(ctx, `SELECT id::text, TRIM(first_name || ' ' || last_name) FROM users
			WHERE id = ANY($1::uuid[]) AND active AND NOT is_system_user AND NOT is_bot AND ($2::boolean OR department_id = ANY($3::uuid[]))
			ORDER BY lower(last_name), lower(first_name)`, resp, all, depts) {
			kept = append(kept, o.Value)
			d.Responsible = append(d.Responsible, o.Label)
		}
	}
	if text != "" {
		d.Responsible = append(d.Responsible, text)
	}
	if q.RespSel {
		if text != "" {
			kept = append(kept, shiftPDFRespMark+text)
		}
		if len(kept) == 0 {
			delete(saved, key)
		} else if _, ok := saved[key]; ok || len(saved) < 50 {
			saved[key] = kept
		}
		if b, err := json.Marshal(saved); err == nil {
			printDone(r, func() { h.setUserPref(ctx, u.ID, shiftPDFRespPref, string(b)) })
		}
	}

	d.Company = h.branding().AppName
	if cp := h.company(ctx); cp.Name != "" {
		d.Company, d.Address, d.Legal = cp.Name, companyAddressLine(cp), companyLegalLine(cp)
	}
	d.Logo = h.exportLogoFile()
	_ = h.db.QueryRow(ctx, `SELECT TRIM(first_name || ' ' || last_name) FROM users WHERE id = $1::uuid`, u.ID).Scan(&d.By)
	return d, nil
}

// shiftPDFWeekData: eine Woche mit den Daten der Planer-Seite.
func (h *Handler) shiftPDFWeekData(r *http.Request, q shiftPDFQuery, d *shiftPDFDoc, monday time.Time, planner, restrict bool, allowed map[string]bool) (shiftPDFWeek, error) {
	var out shiftPDFWeek
	lang := d.Lang
	r2 := r.Clone(r.Context())
	r2.URL.RawQuery = url.Values{"week": {monday.Format(dayISO)}, "group": {q.Group}}.Encode()
	pd := PlannerData{CanPlan: planner, restrict: restrict, allowed: allowed, print: &plannerPrint{Model: q.Model, Plan: q.Plan}}
	h.fillShiftWeek(r2, &pd)
	if pd.Error != "" {
		return out, errors.New(pd.Error)
	}
	if err := r.Context().Err(); err != nil {
		return out, err
	}
	var inside [7]bool
	for i, day := range pd.Days {
		t := monday.AddDate(0, 0, i)
		inside[i] = !t.Before(q.From) && !t.After(q.To)
		out.Days[i] = shiftPDFDay{Date: t, Holiday: day.Holiday, Outside: !inside[i]}
	}
	d.HasDraft = d.HasDraft || pd.DraftCount > 0

	cells := func(row *shiftPDFRow, list []plannerCell) (used bool) {
		for i, c := range list {
			if !inside[i] {
				continue
			}
			row.Cells[i].Under = c.Under
			for _, p := range c.People {
				chip := shiftPDFChip{Name: p.Name, Mobile: p.Mobile, Landline: p.Landline, Wrap: row.Standby, Draft: p.Draft, External: p.External}
				d.HasExternal = d.HasExternal || p.External
				if p.Away != "" {
					chip.Note = tr(lang, p.Away)
					chip.Hatch = p.Away == absenceTypeLabels["vacation"]
				}
				row.Cells[i].People = append(row.Cells[i].People, chip)
				used = true
			}
		}
		return used
	}
	for _, pr := range pd.Rows {
		s := pr.Shift
		sub := s.Short + " · " + s.Time
		if s.MinStaff > 0 {
			sub += " · " + tr(lang, "min.") + " " + strconv.Itoa(s.MinStaff)
		}
		row := shiftPDFRow{Title: s.Name, Sub: sub, Color: s.Color, MinStaff: s.MinStaff}
		// bei „alle Modelle“ nur Schichten, in denen jemand steht
		if cells(&row, pr.Cells) || q.Model != "" {
			out.Shifts = append(out.Shifts, row)
		}
	}
	for _, pr := range pd.DutyRows {
		t := pr.Type
		sub := tr(lang, t.KindLabel())
		if t.MinStaff > 0 {
			sub += " · " + tr(lang, "min.") + " " + strconv.Itoa(t.MinStaff)
		}
		row := shiftPDFRow{Title: t.Name, Sub: sub, Color: t.Color, MinStaff: t.MinStaff, Standby: t.Kind == "standby"}
		cells(&row, pr.Cells)
		out.Duties = append(out.Duties, row)
	}
	for i, list := range pd.Away {
		if !inside[i] {
			continue
		}
		for _, a := range list {
			if out.Away == nil {
				out.Away = &shiftPDFRow{Title: tr(lang, "Abwesend"), Sub: tr(lang, "auch ohne Einteilung"), Color: shiftPDFAbsenceColor["other"]}
			}
			color := shiftPDFAbsenceColor[a.Type]
			if color == "" {
				color = shiftPDFAbsenceColor["other"]
			}
			note := tr(lang, a.Label)
			if a.Half {
				note += " ½"
			}
			d.HasPending = d.HasPending || a.Pending
			out.Away.Cells[i].People = append(out.Away.Cells[i].People, shiftPDFChip{Name: a.Name, Note: note, Color: color, Pending: a.Pending, Hatch: a.Type == "vacation"})
		}
	}
	return out, nil
}
