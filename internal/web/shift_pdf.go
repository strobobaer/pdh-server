package web

// Schichtplan als PDF (0.82.205): GET /planner/pdf – Personen untereinander, Tage nebeneinander,
// mit Schichten, Sonderdiensten und Abwesenheiten. Daten und Rechte stehen hier, gezeichnet wird in
// shift_pdf_render.go.
//
// Rechte: shifts.view. Anders als die Planer-Seite hält das PDF die Abteilungsebene des Rechts ein:
// gedruckt werden nur Personen aus Abteilungen, in denen die Person das Recht hat (ohne Abteilung nur,
// wenn es überall gilt). Abwesenheiten wie im Planer: Urlaub heißt für alle „Urlaub“, andere Gründe nur
// mit „Abwesenheitsgrund aller sehen“ bzw. „genehmigen“ (in der Abteilung der betroffenen Person) und
// für sich selbst, sonst „abwesend“.
// Entwürfe wie im Planer nur für Planende. Notizen der Einteilung werden nicht gedruckt.

import (
	"context"
	"errors"
	"mime"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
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
	A3                 bool
}

type shiftPDFDay struct {
	Date    time.Time
	Holiday string
}

type shiftPDFKind int

const (
	shiftPDFShift shiftPDFKind = iota
	shiftPDFDuty
	shiftPDFAbsence
)

// shiftPDFEntry: ein Eintrag in einem Tagesfeld.
type shiftPDFEntry struct {
	Kind           shiftPDFKind
	Code, Time     string // Kürzel und Uhrzeit („06–14“)
	Color          string
	Full           string // ausgeschriebene Bezeichnung, wenn die Spalte breit genug ist
	Draft, Pending bool
	Hatch          bool // Urlaub: schraffiert, auch in Schwarzweiß erkennbar
}

type shiftPDFRow struct {
	Name  string
	Cells map[string][]shiftPDFEntry // Tag (ISO) → Einträge
}

type shiftPDFGroup struct {
	Title string // Abteilung; leer = keine Zwischenzeile
	Rows  []shiftPDFRow
}

type shiftPDFLegend struct{ Code, Text, Color string }

type shiftPDFPhone struct{ Duty, Name, Phone string }

// shiftPDFDoc: alles, was auf dem Ausdruck steht.
type shiftPDFDoc struct {
	Lang                     string
	A3                       bool
	Dept, Group, Plan, Model string // Namen für den Kopf
	Days                     []shiftPDFDay
	Groups                   []shiftPDFGroup
	Shifts, Duties, Absences []shiftPDFLegend
	Phones                   []shiftPDFPhone
	HasDraft, HasPending     bool
	Stamp                    time.Time
	Company, Address, Legal  string
	Logo                     string
	By                       string
}

// shiftPDFDepts: Abteilungen, in denen die Person shifts.view hat (all = überall).
func (h *Handler) shiftPDFDepts(ctx context.Context, uid, role string) (all bool, ids []string, err error) {
	all, roots := h.rbac.Scope(uid, role, shiftPDFPerm)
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
		if h.rbac.HasPermissionInDepartment(uid, role, shiftPDFPerm, []string{id}) {
			ids = append(ids, id)
		}
	}
	return false, ids, rows.Err()
}

// shiftPDFChoices: Auswahl im Druckfenster des Planers.
type shiftPDFChoices struct {
	All          bool // Recht gilt überall
	Depts, Plans []partnerOption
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
	return out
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
	switch v.Get("format") {
	case "", "a4":
	case "a3":
		q.A3 = true
	default:
		return q, false
	}
	return q, true
}

var (
	errShiftPDFForbidden = errors.New("Für diese Abteilung darfst du den Schichtplan nicht sehen.")
	errShiftPDFNotFound  = errors.New("Abteilung, Plan oder Auswahl nicht gefunden.")
)

// PlannerShiftPDF: GET /planner/pdf?from=&span=&dept=(mehrfach)&group=&plan=&model=&format=a4|a3
func (h *Handler) PlannerShiftPDF(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	u := getUser(r)
	if u == nil || u.ID == "" || h.rbac == nil || !h.canPlannerView(r) {
		http.Error(w, tr(lang, "Keine Berechtigung für den Schichtplan."), http.StatusForbidden)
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
		data, err = renderShiftPDF(doc)
	}
	if err != nil {
		componentLog("planer").Error().Err(err).Msg("schichtplan als pdf")
		http.Error(w, tr(lang, "Das PDF konnte nicht erstellt werden. Bitte später erneut versuchen."), http.StatusInternalServerError)
		return
	}
	name := tr(lang, "Schichtplan")
	if doc.Dept != "" {
		name += " " + doc.Dept
	}
	name = safeFileName(name+" "+q.From.Format(dayISO)+" "+q.To.Format(dayISO)) + ".pdf"
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-store")
	_, _ = w.Write(data)
}

// shiftPDFPerson: eine Person mit ihren Einträgen (Sortierung: Abteilung, Nachname, Vorname).
type shiftPDFPerson struct {
	id, name, dept, deptName, sort string
	planned                        bool // hat eine Einteilung, die zum Filter passt
	row                            shiftPDFRow
}

var shiftPDFAbsenceCode = map[string]string{"vacation": "Url", "sick": "Kr", "training": "Schul", "other": "Sonst"}

// Farben wie im Teamkalender des Planers; „other“ auch für Gründe, die nicht sichtbar sind.
var shiftPDFAbsenceColor = map[string]string{"vacation": "#10B981", "sick": "#EF4444", "training": "#6366F1", "other": "#94A3B8"}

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
		if !all && !h.rbac.HasPermissionInDepartment(u.ID, string(u.Role), shiftPDFPerm, []string{id}) {
			return nil, errShiftPDFForbidden
		}
		deptNames = append(deptNames, name)
	}
	d.Dept = strings.Join(deptNames, ", ")
	wanted := q.Depts
	if wanted == nil {
		wanted = []string{}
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

	free := h.freeDays(ctx, q.From, q.To)
	for t := q.From; !t.After(q.To); t = t.AddDate(0, 0, 1) {
		d.Days = append(d.Days, shiftPDFDay{Date: t, Holiday: free[t.Format(dayISO)]})
	}

	// Personen im Bereich (Rechte, Abteilung, Gruppe)
	people := map[string]*shiftPDFPerson{}
	rows, err := h.db.Query(ctx, `SELECT u.id::text, TRIM(u.first_name || ' ' || u.last_name),
			COALESCE(u.department_id::text, ''), COALESCE(dp.name, ''), lower(u.last_name || ' ' || u.first_name)
		FROM users u LEFT JOIN departments dp ON dp.id = u.department_id
		WHERE u.id <> $1::uuid AND NOT u.is_system_user AND NOT u.is_bot
		  AND ($2::boolean OR u.department_id = ANY($3::uuid[]))
		  AND (cardinality($4::uuid[]) = 0 OR u.department_id = ANY($4::uuid[]))
		  AND ($5::text = '' OR EXISTS (SELECT 1 FROM user_group_members gm WHERE gm.user_id = u.id AND gm.group_id = NULLIF($5::text, '')::uuid))`,
		pdhSystemUserID, all, depts, wanted, q.Group)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		p := &shiftPDFPerson{row: shiftPDFRow{Cells: map[string][]shiftPDFEntry{}}}
		if err := rows.Scan(&p.id, &p.name, &p.dept, &p.deptName, &p.sort); err != nil {
			rows.Close()
			return nil, err
		}
		p.row.Name = p.name
		people[p.id] = p
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(people))
	for id := range people {
		ids = append(ids, id)
	}

	used := map[string]bool{}
	legend := func(list *[]shiftPDFLegend, l shiftPDFLegend) {
		k := l.Code + "\x00" + l.Text + "\x00" + l.Color
		if !used[k] {
			used[k] = true
			*list = append(*list, l)
		}
	}

	// Schichten
	rows, err = h.db.Query(ctx, `SELECT sa.user_id::text, sa.date::text, sd.name, sd.short_name, sd.color,
			to_char(sd.start_time, 'HH24:MI'), to_char(sd.end_time, 'HH24:MI'), COALESCE(sp.status = 'draft', false)
		FROM shift_assignments sa
		JOIN shift_definitions sd ON sd.id = sa.shift_id
		LEFT JOIN shift_plans sp ON sp.id = sa.plan_id
		WHERE sa.date BETWEEN $1::date AND $2::date AND sa.user_id = ANY($3::uuid[])
		  AND ($4::boolean OR sa.plan_id IS NULL OR sp.status = 'published')
		  AND ($5::text = '' OR sa.plan_id = NULLIF($5::text, '')::uuid)
		  AND ($6::text = '' OR sd.model_id = NULLIF($6::text, '')::uuid)
		ORDER BY sd.sort_order, sd.start_time, sd.name`, q.From, q.To, ids, planner, q.Plan, q.Model)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var uid, day, name, short, color, from, to string
		var draft bool
		if err := rows.Scan(&uid, &day, &name, &short, &color, &from, &to, &draft); err != nil {
			rows.Close()
			return nil, err
		}
		p := people[uid]
		if p == nil {
			continue
		}
		p.planned = true
		d.HasDraft = d.HasDraft || draft
		p.row.Cells[day] = append(p.row.Cells[day], shiftPDFEntry{Kind: shiftPDFShift, Code: short,
			Time: strings.TrimSuffix(from, ":00") + "–" + strings.TrimSuffix(to, ":00"), Color: color, Draft: draft})
		legend(&d.Shifts, shiftPDFLegend{Code: short, Text: name + " " + from + "–" + to, Color: color})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Mit Plan oder Schichtmodell: nur Personen, die dort eingeteilt sind – und wer im Zeitraum
	// Urlaub hat und gar nicht eingeteilt ist (sonst fehlte der Urlaub auf dem Ausdruck).
	if q.Plan != "" || q.Model != "" {
		rows, err = h.db.Query(ctx, `SELECT DISTINCT a.user_id::text FROM absences a
			WHERE a.type = 'vacation' AND a.status IN ('approved', 'pending') AND a.start_date <= $2::date AND a.end_date >= $1::date
			  AND a.user_id = ANY($3::uuid[])
			  AND NOT EXISTS (SELECT 1 FROM shift_assignments sa LEFT JOIN shift_plans sp ON sp.id = sa.plan_id
			       WHERE sa.user_id = a.user_id AND sa.date BETWEEN $1::date AND $2::date
			         AND ($4::boolean OR sa.plan_id IS NULL OR sp.status = 'published'))`, q.From, q.To, ids, planner)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var uid string
			if err := rows.Scan(&uid); err != nil {
				rows.Close()
				return nil, err
			}
			if p := people[uid]; p != nil {
				p.planned = true
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
		ids = ids[:0]
		for id, p := range people {
			if !p.planned {
				delete(people, id)
				continue
			}
			ids = append(ids, id)
		}
	}

	// Sonderdienste
	rows, err = h.db.Query(ctx, `SELECT a.user_id::text, a.date::text, t.name, t.short_name, t.color,
			CASE WHEN t.show_phone THEN `+userPhoneSQL+` ELSE '' END
		FROM duty_assignments a JOIN duty_types t ON t.id = a.duty_type_id JOIN users u ON u.id = a.user_id
		WHERE t.active AND a.date BETWEEN $1::date AND $2::date AND a.user_id = ANY($3::uuid[])
		ORDER BY t.sort_order, lower(t.name), lower(u.last_name), lower(u.first_name)`, q.From, q.To, ids)
	if err != nil {
		return nil, err
	}
	phones := map[shiftPDFPhone]bool{}
	for rows.Next() {
		var uid, day, name, short, color, phone string
		if err := rows.Scan(&uid, &day, &name, &short, &color, &phone); err != nil {
			rows.Close()
			return nil, err
		}
		p := people[uid]
		if p == nil {
			continue
		}
		if short = strings.TrimSpace(short); short == "" {
			short = string([]rune(name)[:min(3, len([]rune(name)))])
		}
		if !hexColorRe.MatchString(color) {
			color = "#F59E0B"
		}
		p.row.Cells[day] = append(p.row.Cells[day], shiftPDFEntry{Kind: shiftPDFDuty, Code: short, Color: color})
		legend(&d.Duties, shiftPDFLegend{Code: short, Text: name, Color: color})
		if ph := (shiftPDFPhone{Duty: name, Name: p.name, Phone: phone}); phone != "" && !phones[ph] {
			phones[ph] = true
			d.Phones = append(d.Phones, ph)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Abwesenheiten
	allowed := h.absenceReason(r)
	rows, err = h.db.Query(ctx, `SELECT user_id::text, type::text, status::text, start_date::text, end_date::text, half_start, half_end FROM absences
		WHERE status IN ('approved', 'pending') AND start_date <= $2::date AND end_date >= $1::date AND user_id = ANY($3::uuid[])
		ORDER BY start_date, id`, q.From, q.To, ids)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var uid, typ, status, a, b string
		var halfStart, halfEnd bool
		if err := rows.Scan(&uid, &typ, &status, &a, &b, &halfStart, &halfEnd); err != nil {
			rows.Close()
			return nil, err
		}
		p := people[uid]
		if p == nil {
			continue
		}
		code, text, color, hatch := tr(lang, "abw"), tr(lang, "abwesend"), shiftPDFAbsenceColor["other"], false
		if typ == "vacation" || uid == u.ID || allowed(p.dept) {
			if c, ok := shiftPDFAbsenceCode[typ]; ok {
				code, text, color, hatch = tr(lang, c), tr(lang, absenceTypeLabels[typ]), shiftPDFAbsenceColor[typ], typ == "vacation"
			}
		}
		pending := status == "pending"
		d.HasPending = d.HasPending || pending
		legend(&d.Absences, shiftPDFLegend{Code: code, Text: text, Color: color})
		for _, day := range d.Days {
			if k := day.Date.Format(dayISO); k >= a && k <= b {
				e := shiftPDFEntry{Kind: shiftPDFAbsence, Code: code, Full: text, Color: color, Hatch: hatch, Pending: pending}
				if (halfStart && k == a) || (halfEnd && k == b) {
					e.Code, e.Full = e.Code+" ½", e.Full+" ½"
				}
				p.row.Cells[k] = append(p.row.Cells[k], e)
			}
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Zeilen: nur Personen mit Einträgen, je Abteilung (bei einer gewählten Abteilung ohne Zwischenzeile)
	var list []*shiftPDFPerson
	for _, p := range people {
		if len(p.row.Cells) > 0 {
			list = append(list, p)
		}
	}
	noDept := tr(lang, "Ohne Abteilung")
	sort.Slice(list, func(i, j int) bool {
		a, b := list[i], list[j]
		if (a.dept == "") != (b.dept == "") {
			return b.dept == ""
		}
		if x, y := strings.ToLower(a.deptName), strings.ToLower(b.deptName); x != y {
			return x < y
		}
		if a.dept != b.dept {
			return a.dept < b.dept
		}
		if a.sort != b.sort {
			return a.sort < b.sort
		}
		return a.id < b.id
	})
	last := "\x00"
	for _, p := range list {
		if p.dept != last {
			last = p.dept
			g := shiftPDFGroup{}
			if len(q.Depts) != 1 {
				if g.Title = p.deptName; g.Title == "" {
					g.Title = noDept
				}
			}
			d.Groups = append(d.Groups, g)
		}
		g := &d.Groups[len(d.Groups)-1]
		g.Rows = append(g.Rows, p.row)
	}
	d.Company = h.branding().AppName
	if cp := h.company(ctx); cp.Name != "" {
		d.Company, d.Address, d.Legal = cp.Name, companyAddressLine(cp), companyLegalLine(cp)
	}
	d.Logo = h.exportLogoFile()
	_ = h.db.QueryRow(ctx, `SELECT TRIM(first_name || ' ' || last_name) FROM users WHERE id = $1::uuid`, u.ID).Scan(&d.By)
	return d, nil
}
