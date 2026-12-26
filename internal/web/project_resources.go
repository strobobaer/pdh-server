package web

// Generalüberholung Teil 3: Ressourcen am Projekt (0.82.431, Migration 484, Entwurf
// 2026-12-25-generalueberholung-design.md).
//
// Ein Eintrag plant genau eine Person, Abteilung oder Fremdfirma mit Zeitraum und Stunden. Es wird nichts
// gesperrt: Doppelbelegung (zwei Einträge derselben Person, deren Zeiträume sich überschneiden, nur offene
// Projekte) und Abwesenheit sind Hinweise. Hinweise gibt es nur für ein begrenztes Fenster (Reiter und Widget:
// resourceWeeks Wochen ab heute, Planer: der angezeigte Zeitraum), damit ein langer Eintrag nichts ausforscht. Reiter am Projekt, Reiter „Projekteinsätze“ im Planer und das
// Widget „Ressourcen-Engpässe“ rechnen mit denselben Funktionen.
//
// Gebuchte Stunden: dieselben Ziele und Buchungen wie im Budget (budgetPrepare, budgetTimeFrom). Jede Buchung
// zählt in höchstens einer Zeile: bei der geplanten Person, sonst bei ihrer nächsten geplanten Abteilung,
// sonst bei den übrigen. Die Gesamtsumme sieht, wer das Projekt sieht; Stunden je Zeile nur, wenn die Person
// diese Zeiten auch in /time sehen darf – alles andere steht zusammen in einer Restzeile.
//
// Rechte: ansehen wie das Projekt, pflegen mit „Projekte bearbeiten“ in seiner Abteilung. Fremde Personen und
// Abteilungen nur innerhalb der eigenen Abteilungsgrenze (resourceBound) – außerhalb ohne Namen. Was über
// eine Abwesenheit gesagt wird, entscheidet allein resourceAbsenceText.
//
//	GET  /projects/{id}/resources                Fragment des Reiters
//	POST /projects/{id}/resources                Eintrag anlegen
//	POST /projects/{id}/resources/{entry}        Eintrag ändern
//	POST /projects/{id}/resources/{entry}/remove Eintrag entfernen

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

const (
	resourceHoursMax = 10000000 // 100.000 Stunden in Hundertstel
	resourceWeeks    = 8        // Fenster im Planer und im Widget

	resourcePerson = "u"
	resourceDept   = "d"
	resourceFirm   = "p"
)

// resourceEntry: eine Zeile der Tabelle mit den Namen dazu.
type resourceEntry struct {
	ID, ProjectID, ProjectName, Status string
	ProjectNumber                      int
	Kind, Subject, Name, PersonDept    string // PersonDept: Abteilung der Person
	From, To                           string // ISO
	Hours                              int64  // Hundertstel
	Note, Stand                        string
}

func (e resourceEntry) open() bool { return e.Status != "completed" }

func (e resourceEntry) overlaps(o resourceEntry) bool { return e.From <= o.To && o.From <= e.To }

func (e resourceEntry) period() string {
	if e.From == e.To {
		return isoDay(e.From)
	}
	return isoDay(e.From) + " – " + isoDay(e.To)
}

func (e resourceEntry) projectLabel() string {
	return overhaulLabel(overhaulProject, overhaulRec{Number: e.ProjectNumber, Title: e.ProjectName})
}

type resourceAbsence struct{ User, Type, Status, From, To string }

// resourceWindow: Hinweisfenster ab heute (Reiter und Widget).
func resourceWindow() (from, to string) {
	today := time.Now().In(workLocation)
	return today.Format(dayISO), today.AddDate(0, 0, 7*resourceWeeks-1).Format(dayISO)
}

// resourceLoad: die Einträge offener Projekte im Zeitraum, dazu alle von project (auch wenn erledigt).
func (h *Handler) resourceLoad(ctx context.Context, project, from, to string) ([]resourceEntry, error) {
	var pid *string
	if project != "" {
		pid = &project
	}
	rows, err := h.db.Query(ctx, `SELECT x.id::text, p.id::text, p.name, p.status::text, p.number,
			CASE WHEN x.user_id IS NOT NULL THEN 'u' WHEN x.department_id IS NOT NULL THEN 'd' ELSE 'p' END,
			COALESCE(x.user_id, x.department_id, x.partner_id)::text,
			COALESCE(NULLIF(TRIM(u.first_name || ' ' || u.last_name), ''), u.username, d.name, f.name, ''),
			COALESCE(u.department_id::text, ''), x.from_date::text, x.to_date::text, (x.hours * 100)::bigint, x.note,
			(extract(epoch FROM x.updated_at) * 1000000)::bigint::text
		FROM project_resources x
		JOIN projects p ON p.id = x.project_id
		LEFT JOIN users u ON u.id = x.user_id
		LEFT JOIN departments d ON d.id = x.department_id
		LEFT JOIN business_partners f ON f.id = x.partner_id
		WHERE x.removed_at IS NULL AND (p.id = $1::uuid
			OR (p.status <> 'completed' AND x.from_date <= $3::date AND x.to_date >= $2::date))
		ORDER BY x.from_date, x.to_date, x.created_at, x.id`, pid, from, to)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (e resourceEntry, err error) {
		err = row.Scan(&e.ID, &e.ProjectID, &e.ProjectName, &e.Status, &e.ProjectNumber, &e.Kind, &e.Subject, &e.Name,
			&e.PersonDept, &e.From, &e.To, &e.Hours, &e.Note, &e.Stand)
		return
	})
}

// ── Sicht ──

// resourceBound: die Abteilungsgrenze für Personen und Abteilungen – die Abteilungen, in denen die Person
// Projekte ansehen oder bearbeiten darf (Stammabteilung eines Administrators eingerechnet), innerhalb der
// Grenze ihrer Rolle.
type resourceBound struct {
	me   string
	all  bool
	deps map[string]bool
}

func (b resourceBound) dept(id string) bool { return b.all || (id != "" && b.deps[id]) }

// shows: darf der Name genannt werden? Fremdfirmen haben keine Abteilung.
func (b resourceBound) shows(kind, subject, personDept string) bool {
	switch kind {
	case resourcePerson:
		return subject == b.me || b.dept(personDept)
	case resourceDept:
		return b.dept(subject)
	}
	return true
}

func (h *Handler) resourceBoundFor(r *http.Request, scope *deptScope) (resourceBound, error) {
	b := resourceBound{deps: map[string]bool{}}
	u := getUser(r)
	if u == nil || h.db == nil || h.rbac == nil {
		return b, errors.New("keine Anmeldung")
	}
	b.me = u.ID
	var roots []string
	for _, p := range []string{permProjectsView, "projects.edit"} {
		all, ids := h.scopeHome(r, p)
		b.all = b.all || all
		roots = append(roots, ids...)
	}
	var deps []string
	if !b.all {
		var err error
		if deps, err = h.deptSubtree(r.Context(), roots); err != nil {
			return b, err
		}
	}
	if scope != nil && !scope.All {
		if b.all {
			b.all, deps = false, scope.deptList()
		} else {
			deps = slices.DeleteFunc(deps, func(d string) bool { return !slices.Contains(scope.deptList(), d) })
		}
	}
	for _, d := range deps {
		b.deps[d] = true
	}
	return b, nil
}

// resourceSight: dieselbe Regel wie overhaulSees für Projekte; die Abteilungssicht wird je Anfrage nur
// einmal für alle Projekte geladen, die Antwort je Projekt gemerkt.
func (h *Handler) resourceSight(r *http.Request, scope *deptScope) func(string) bool {
	var inScope *idSight
	loaded := false
	seen := map[string]bool{}
	return func(id string) bool {
		v, ok := seen[id]
		if !ok {
			if !loaded {
				inScope, loaded = h.allowedIDsFor(r.Context(), scope, overhaulSides[overhaulProject].Ref), true
			}
			v = h.canViewRec(r, overhaulSides[overhaulProject].Ref, id) && inScope.OK(id)
			seen[id] = v
		}
		return v
	}
}

// ── Hinweise ──

type resourceHint struct{ Kind, Text string } // Kind: double | away

// resourceAbsenceText: die eine Stelle, die entscheidet, was über eine Abwesenheit gesagt wird. may = die
// Person selbst oder Recht an ihren Abwesenheiten. Ohne das Recht: nichts über offene Anträge, genehmigte
// nur als „abwesend“.
func resourceAbsenceText(lang string, a resourceAbsence, may bool) (string, bool) {
	switch {
	case !may && a.Status != "approved":
		return "", false
	case !may:
		return tr(lang, "abwesend"), true
	case a.Status == "pending":
		return tr(lang, absenceTypeLabels[a.Type]) + " (" + tr(lang, "beantragt") + ")", true
	}
	return tr(lang, absenceTypeLabels[a.Type]), true
}

// resourceHints: Hinweise je Eintrag aus targets (nur Personen, offenes Projekt) für das Fenster from–to.
// Genannt wird immer nur die Überschneidung mit Einsatz und Fenster. Projekte, die die Person nicht sehen
// darf, ergeben je Eintrag einen einzigen Hinweis ohne Zeitraum und Anzahl.
func (h *Handler) resourceHints(r *http.Request, all, targets []resourceEntry, sees func(string) bool, from, to string) (map[string][]resourceHint, error) {
	lang := h.requestLang(r)
	want := []resourceEntry{}
	var users []string
	for _, e := range targets {
		if e.Kind == resourcePerson && e.open() && e.From <= to && e.To >= from {
			want = append(want, e)
			users = append(users, e.Subject)
		}
	}
	out := map[string][]resourceHint{}
	if len(want) == 0 {
		return out, nil
	}
	rows, err := h.db.Query(r.Context(), `SELECT user_id::text, type::text, status::text, start_date::text, end_date::text FROM absences
		WHERE status IN ('approved', 'pending') AND user_id = ANY($1::uuid[]) AND end_date >= $2::date AND start_date <= $3::date
		ORDER BY start_date`, users, from, to)
	if err != nil {
		return nil, err
	}
	away, err := pgx.CollectRows(rows, pgx.RowToStructByPos[resourceAbsence])
	if err != nil {
		return nil, err
	}
	me := getUser(r).ID
	reason := h.absenceReason(r)
	for _, e := range want {
		lo, hi := max(e.From, from), min(e.To, to)
		span := func(a, b string) string { return resourceEntry{From: max(a, lo), To: min(b, hi)}.period() }
		hidden := false
		for _, o := range all {
			if o.ID == e.ID || o.Kind != resourcePerson || o.Subject != e.Subject || !o.open() || o.From > hi || o.To < lo {
				continue
			}
			if !sees(o.ProjectID) {
				hidden = true
				continue
			}
			out[e.ID] = append(out[e.ID], resourceHint{"double", tr(lang, "Doppelbelegung") + " " + span(o.From, o.To) + ": " + o.projectLabel()})
		}
		if hidden {
			out[e.ID] = append(out[e.ID], resourceHint{"double", tr(lang, "auch in einem anderen Projekt eingeplant")})
		}
		for _, a := range away {
			if a.User != e.Subject || a.From > hi || a.To < lo {
				continue
			}
			if text, ok := resourceAbsenceText(lang, a, a.User == me || reason(e.PersonDept)); ok {
				out[e.ID] = append(out[e.ID], resourceHint{"away", text + " " + span(a.From, a.To)})
			}
		}
	}
	return out, nil
}

// ── Reiter am Projekt ──

type resourceRow struct {
	ID, Kind, Name, Period, Note, Stand, Who string
	From, To, Hours, HoursText               string
	Hidden, MayEdit, Open                    bool
	Hints                                    []string
}

type resourceSum struct{ Kind, Name, Planned, Booked string }

// resourceView: Daten des Fragments „resources-box“.
type resourceView struct {
	Lang, ID, Action           string
	Failed, MayEdit            bool
	Saved, Today               string
	HiddenMaint                bool
	Rows                       []resourceRow
	Sums                       []resourceSum
	Minutes                    int
	Planned, Booked, Unplanned string
	People, Depts, Firms       []partnerOption
}

func (v *resourceView) Language() string { return v.Lang }

type resourceBooking struct {
	user, dept string
	min        int
	visible    bool
}

// resourceBookings: die Zeitbuchungen des Projekts wie im Budget, je Person zusammengefasst.
func (h *Handler) resourceBookings(r *http.Request, id string, tf timeFilter) ([]resourceBooking, bool, error) {
	ctx := r.Context()
	calcs, t, err := h.budgetPrepare(r, []string{id})
	if err != nil {
		return nil, false, err
	}
	// wie im Budget: ein Stand der Datenbank, und nur Ziele, die noch so liegen wie bei der Rechteprüfung
	var out []resourceBooking
	err = h.budgetRead(ctx, func(tx pgx.Tx) error {
		t, err := budgetStill(ctx, tx, t, calcs)
		if err != nil {
			return err
		}
		args := []any{t.projects, t.kinds, t.refs, workLocation.String()}
		vis := "TRUE"
		if conds := tf.conds("te", &args, true); len(conds) > 0 {
			vis = "(" + strings.Join(conds, " AND ") + ")"
		}
		rows, err := tx.Query(ctx, `SELECT te.user_id::text, COALESCE(u.department_id::text, ''), sum(te.duration_min)::int,
				bool_and(COALESCE(`+vis+`, false))
			`+budgetTimeFrom()+` GROUP BY 1, 2`, args...)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (b resourceBooking, err error) {
			err = row.Scan(&b.user, &b.dept, &b.min, &b.visible)
			return
		})
		return err
	})
	if err != nil {
		return nil, false, err
	}
	return out, calcs[id].HiddenMaint, nil
}

func (h *Handler) departmentParents(ctx context.Context) (map[string]string, error) {
	rows, err := h.db.Query(ctx, `SELECT id::text, COALESCE(parent_id::text, '') FROM departments`)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	var id, parent string
	_, err = pgx.ForEachRow(rows, []any{&id, &parent}, func() error { out[id] = parent; return nil })
	return out, err
}

func resourceHoursText(centi int64) string { return centsInput(centi) + " h" }

func (h *Handler) resourceViewFor(r *http.Request, id string) *resourceView {
	lang := h.requestLang(r)
	v := &resourceView{Lang: lang, ID: id, Action: "/projects/" + id + "/resources", Today: time.Now().In(workLocation).Format(dayISO)}
	if err := h.resourceFill(r, v); err != nil {
		componentLog("ressourcen").Error().Err(err).Str("projekt", id).Msg("ressourcen laden")
		return &resourceView{Lang: lang, ID: id, Failed: true}
	}
	return v
}

func (h *Handler) resourceFill(r *http.Request, v *resourceView) error {
	ctx := r.Context()
	scope := h.requestScope(r)
	bound, err := h.resourceBoundFor(r, scope)
	if err != nil {
		return err
	}
	from, to := resourceWindow()
	all, err := h.resourceLoad(ctx, v.ID, from, to)
	if err != nil {
		return err
	}
	var own []resourceEntry
	for _, e := range all {
		if e.ProjectID == v.ID {
			own = append(own, e)
		}
	}
	var tf timeFilter
	if err := h.timeScope(r, &tf); err != nil {
		return err
	}
	bookings, hiddenMaint, err := h.resourceBookings(r, v.ID, tf)
	if err != nil {
		return err
	}
	v.HiddenMaint = hiddenMaint
	v.MayEdit = h.resourceMay(r, v.ID)
	// Hinweise nur für Einträge, deren Person genannt werden darf
	var shown []resourceEntry
	for _, e := range own {
		if bound.shows(e.Kind, e.Subject, e.PersonDept) {
			shown = append(shown, e)
		}
	}
	hints, err := h.resourceHints(r, all, shown, h.resourceSight(r, scope), from, to)
	if err != nil {
		return err
	}

	type subject struct {
		kind, name, dept string
		planned          int64
		min, n           int
		visible          bool
	}
	subjects := map[string]*subject{}
	var order []string
	var planned int64
	for _, e := range own {
		planned += e.Hours
		row := resourceRow{ID: e.ID, Kind: e.Kind, Period: e.period(), HoursText: resourceHoursText(e.Hours)}
		if !bound.shows(e.Kind, e.Subject, e.PersonDept) {
			row.Hidden, row.Name = true, tr(v.Lang, "Außerhalb deiner Abteilung")
			v.Rows = append(v.Rows, row)
			continue
		}
		row.Name, row.Note, row.Stand, row.Who = e.Name, e.Note, e.Stand, e.Kind+":"+e.Subject
		row.From, row.To, row.Hours, row.MayEdit = e.From, e.To, centsInput(e.Hours), v.MayEdit
		for _, hint := range hints[e.ID] {
			row.Hints = append(row.Hints, hint.Text)
		}
		v.Rows = append(v.Rows, row)
		key := e.Kind + ":" + e.Subject
		if subjects[key] == nil {
			subjects[key] = &subject{kind: e.Kind, name: e.Name, dept: e.PersonDept, visible: true}
			order = append(order, key)
		}
		subjects[key].planned += e.Hours
	}

	parents, err := h.departmentParents(ctx)
	if err != nil {
		return err
	}
	for _, b := range bookings {
		v.Minutes += b.min
		s := subjects[resourcePerson+":"+b.user]
		for d, i := b.dept, 0; s == nil && d != "" && i < 50; d, i = parents[d], i+1 {
			s = subjects[resourceDept+":"+d]
		}
		if s == nil {
			continue
		}
		s.min += b.min
		s.n++
		s.visible = s.visible && b.visible
	}
	shownMin := 0
	for _, key := range order {
		s := subjects[key]
		row := resourceSum{Kind: s.kind, Name: s.name, Planned: resourceHoursText(s.planned), Booked: "–"}
		if s.kind != resourceFirm { // Fremdfirmen buchen keine Zeiten
			_, id, _ := strings.Cut(key, ":")
			dept := id
			if s.kind == resourcePerson {
				dept = s.dept
			}
			may := tf.viewAll || (dept != "" && slices.Contains(tf.deps, dept))
			if s.kind == resourcePerson {
				may = may || id == tf.uid || slices.Contains(tf.subs, id)
			}
			if s.visible && (may || s.n > 0) {
				row.Booked = budgetHours(s.min)
				shownMin += s.min
			}
		}
		v.Sums = append(v.Sums, row)
	}
	v.Planned, v.Booked = resourceHoursText(planned), budgetHours(v.Minutes)
	if rest := v.Minutes - shownMin; rest > 0 {
		v.Unplanned = budgetHours(rest)
	}
	if v.MayEdit {
		return h.resourceOptions(ctx, bound, v)
	}
	return nil
}

// resourceOptions: Auswahllisten, nur innerhalb der Abteilungsgrenze.
func (h *Handler) resourceOptions(ctx context.Context, b resourceBound, v *resourceView) error {
	deps := []string{}
	for d := range b.deps {
		deps = append(deps, d)
	}
	option := func(dst *[]partnerOption, sql string, args ...any) error {
		rows, err := h.db.Query(ctx, sql, args...)
		if err != nil {
			return err
		}
		*dst, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (o partnerOption, err error) {
			err = row.Scan(&o.Value, &o.Label)
			return
		})
		return err
	}
	if err := option(&v.People, `SELECT 'u:' || id::text, COALESCE(NULLIF(TRIM(first_name || ' ' || last_name), ''), username) FROM users
		WHERE active AND id <> $1::uuid AND ($2 OR id = $3::uuid OR department_id = ANY($4::uuid[]))
		ORDER BY lower(last_name), lower(first_name), id`, pdhSystemUserID, b.all, b.me, deps); err != nil {
		return err
	}
	if err := option(&v.Depts, `SELECT 'd:' || id::text, name FROM departments WHERE active AND ($1 OR id = ANY($2::uuid[]))
		ORDER BY lower(name), id`, b.all, deps); err != nil {
		return err
	}
	return option(&v.Firms, `SELECT 'p:' || id::text, name FROM business_partners WHERE active AND merged_into_id IS NULL
		ORDER BY lower(name), id`)
}

// ── Wege ──

func (h *Handler) resourceMay(r *http.Request, id string) bool {
	return isUUIDString(id) && h.overhaulSees(r, overhaulProject, id) && h.hasPermRec(r, "projects.edit", "project", id)
}

func (h *Handler) resourceRoutes(r chi.Router) {
	r.Get("/projects/{id}/resources", h.resourceFragment)
	r.Post("/projects/{id}/resources", h.resourceWrite(h.resourceSave))
	r.Post("/projects/{id}/resources/{entry}", h.resourceWrite(h.resourceSave))
	r.Post("/projects/{id}/resources/{entry}/remove", h.resourceWrite(h.resourceRemove))
}

func (h *Handler) resourceFragment(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !isUUIDString(id) || !h.overhaulSees(r, overhaulProject, id) {
		http.Error(w, tr(h.requestLang(r), "Keine Berechtigung"), http.StatusForbidden)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	h.renderFragment(w, "resources-box", h.resourceViewFor(r, id))
}

// Testhaken: vor den Sperren und zwischen Sperren und erneuter Rechteprüfung; dazu deren Frist.
var (
	resourceBeforeLock   = func() {}
	resourceBeforeWrite  = func() {}
	resourceRecheckLimit = 3 * time.Second
)

var (
	errResourceStale  = errors.New("eintrag inzwischen geändert")
	errResourceDenied = errors.New("recht inzwischen entfallen")
	errResourceBusy   = errors.New("gerade viel los")
)

const resourceNoRight = "Keine Berechtigung: Zum Ändern braucht es „Projekte bearbeiten“."

const resourceGone = "Eintrag nicht gefunden – bitte die Seite neu laden."

// resourceWrite: gemeinsame Prüfungen; fn liefert die Kennung des Eintrags, der offen bleibt. Die Antwort ist
// das frische Fragment; bei einem Fehler bleiben die Eingaben stehen (Meldung beim Formular).
func (h *Handler) resourceWrite(fn func(r *http.Request, id, uid string) (string, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		lang := h.requestLang(r)
		id, entry := chi.URLParam(r, "id"), chi.URLParam(r, "entry")
		u := getUser(r)
		fail := func(status int, msg string) {
			target := "#resources-msg"
			if isUUIDString(entry) {
				target = "#resources-msg-" + entry
			}
			w.Header().Set("HX-Retarget", target)
			w.Header().Set("HX-Reswap", "innerHTML")
			overhaulFail(w, r, status, tr(lang, msg))
		}
		switch {
		case h.db == nil || u == nil || !isUUIDString(id) || (entry != "" && !isUUIDString(entry)):
			fail(http.StatusNotFound, "Vorgang nicht gefunden.")
			return
		case h.Mirror().On:
			fail(http.StatusConflict, "Dieser Server ist der Spiegel – nur lesen. Änderungen bitte am aktiven Server.")
			return
		case h.MaintLocked():
			fail(http.StatusServiceUnavailable, "Wartung läuft – bitte später erneut versuchen.")
			return
		case !h.resourceMay(r, id):
			fail(http.StatusForbidden, resourceNoRight)
			return
		}
		open, err := fn(r, id, u.ID)
		var bad budgetInput
		switch {
		case errors.Is(err, errResourceDenied):
			fail(http.StatusForbidden, resourceNoRight)
			return
		case errors.Is(err, errResourceBusy) || mcpDeleteBusy(err): // auch Sperrfrist und Verklemmung
			fail(http.StatusServiceUnavailable, "Gerade viel los – nicht gespeichert. Bitte noch einmal speichern.")
			return
		case errors.Is(err, errResourceStale):
			fail(http.StatusConflict, "Der Eintrag wurde inzwischen geändert. Nicht gespeichert, deine Eingaben bleiben stehen. Bitte die Seite neu laden, vergleichen und erneut speichern.")
			return
		case errors.As(err, &bad):
			fail(http.StatusBadRequest, bad.msg)
			return
		case err != nil:
			componentLog("ressourcen").Error().Err(err).Str("projekt", id).Msg("ressource speichern")
			fail(http.StatusInternalServerError, "Nicht gespeichert – bitte später erneut versuchen.")
			return
		}
		v := h.resourceViewFor(r, id)
		v.Saved = tr(lang, "Gespeichert")
		for i := range v.Rows {
			v.Rows[i].Open = v.Rows[i].ID == open
		}
		h.renderFragment(w, "resources-box", v)
	}
}

// resourceLocked: Eintrag des Projekts unter Sperre, Stand verglichen. Einträge außerhalb der Grenze gibt es
// für diese Person nicht.
func resourceLocked(ctx context.Context, tx pgx.Tx, b resourceBound, project, entry, stand string) (kind, subject string, err error) {
	var dept, now string
	err = tx.QueryRow(ctx, `SELECT CASE WHEN x.user_id IS NOT NULL THEN 'u' WHEN x.department_id IS NOT NULL THEN 'd' ELSE 'p' END,
			COALESCE(x.user_id, x.department_id, x.partner_id)::text,
			COALESCE((SELECT u.department_id::text FROM users u WHERE u.id = x.user_id), ''),
			(extract(epoch FROM x.updated_at) * 1000000)::bigint::text
		FROM project_resources x WHERE x.id = $1::uuid AND x.project_id = $2::uuid AND x.removed_at IS NULL FOR UPDATE`,
		entry, project).Scan(&kind, &subject, &dept, &now)
	switch {
	case errors.Is(err, pgx.ErrNoRows), err == nil && !b.shows(kind, subject, dept):
		return "", "", budgetInput{resourceGone}
	case err != nil:
		return "", "", err
	case now != stand:
		return "", "", errResourceStale
	}
	return kind, subject, nil
}

// resourceLock: Sperren in fester Reihenfolge Projekt → Projekt-Advisory → Eintrag, danach Recht und Grenze
// noch einmal prüfen. FOR SHARE hält die Projektzeile (auch ihre Anlage) bis zum Commit fest. Restfenster:
// Ändert jemand gleichzeitig die Abteilung der Anlage oder Gruppe oder die Rechte selbst, greift das erst ab
// dem nächsten Aufruf. Die Prüfung braucht eine zweite Verbindung, deshalb mit Frist.
func (h *Handler) resourceLock(r *http.Request, tx pgx.Tx, project, entry string) (resourceBound, error) {
	ctx := r.Context()
	var none resourceBound
	resourceBeforeLock()
	if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout = '3s'`); err != nil {
		return none, err
	}
	if _, err := tx.Exec(ctx, `SELECT 1 FROM projects WHERE id = $1::uuid FOR SHARE`, project); err != nil {
		return none, err
	}
	// nacheinander je Projekt: ein doppelt abgeschicktes Formular legt nur einen Eintrag an
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('pdh_resources:' || $1, 0))`, project); err != nil {
		return none, err
	}
	if entry != "" {
		if _, err := tx.Exec(ctx, `SELECT 1 FROM project_resources WHERE id = $1::uuid AND project_id = $2::uuid FOR UPDATE`, entry, project); err != nil {
			return none, err
		}
	}
	resourceBeforeWrite()
	actx, cancel := context.WithTimeout(ctx, resourceRecheckLimit)
	defer cancel()
	ar := r.WithContext(actx)
	may := h.resourceMay(ar, project)
	var bound resourceBound
	var err error
	if may {
		bound, err = h.resourceBoundFor(ar, h.requestScope(ar))
	}
	switch {
	case actx.Err() != nil: // abgebrochene Abfragen sagen nichts über die Rechte
		return none, errResourceBusy
	case err != nil:
		return none, err
	case !may:
		return none, errResourceDenied
	}
	return bound, nil
}

// resourceDeptProjects: Projekte mit Einsätzen der Abteilung – für den Verlauf, bevor das Löschen sie mitnimmt.
// Sperrt die Abteilungszeile: bis zum Ende der Transaktion kommt über den Fremdschlüssel kein Einsatz dazu.
func resourceDeptProjects(ctx context.Context, tx pgx.Tx, dept string) ([]string, error) {
	if _, err := tx.Exec(ctx, `SELECT 1 FROM departments WHERE id = $1::uuid FOR UPDATE`, dept); err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, `SELECT DISTINCT project_id::text FROM project_resources WHERE department_id = $1::uuid AND removed_at IS NULL`, dept)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// resourceSubject: wählbar? Unbekannt, stillgelegt und fremd sind nicht unterscheidbar.
func resourceSubject(ctx context.Context, tx pgx.Tx, b resourceBound, kind, id string) (bool, error) {
	var q string
	switch kind {
	case resourcePerson:
		q = `SELECT COALESCE(department_id::text, '') FROM users WHERE id = $1::uuid AND active AND id <> '` + pdhSystemUserID + `'::uuid`
	case resourceDept:
		q = `SELECT id::text FROM departments WHERE id = $1::uuid AND active`
	case resourceFirm:
		q = `SELECT id::text FROM business_partners WHERE id = $1::uuid AND active AND merged_into_id IS NULL`
	}
	var dept string
	err := tx.QueryRow(ctx, q, id).Scan(&dept)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil && b.shows(kind, id, dept), err
}

func (h *Handler) resourceSave(r *http.Request, id, uid string) (string, error) {
	ctx := r.Context()
	entry := chi.URLParam(r, "entry")
	if err := r.ParseForm(); err != nil {
		return "", budgetInput{"Ungültige Eingabe."}
	}
	const pick = "Bitte Person, Abteilung oder Fremdfirma aus der Liste wählen."
	kind, subject, _ := strings.Cut(r.PostForm.Get("who"), ":")
	if (kind != resourcePerson && kind != resourceDept && kind != resourceFirm) || !isUUIDString(subject) {
		return "", budgetInput{pick}
	}
	subject = strings.ToLower(subject)
	from, err1 := time.Parse(dayISO, r.PostForm.Get("from"))
	to, err2 := time.Parse(dayISO, r.PostForm.Get("to"))
	hours, err3 := parseCents(strings.TrimSuffix(strings.TrimSpace(r.PostForm.Get("hours")), "h"))
	note := strings.TrimSpace(r.PostForm.Get("note"))
	switch {
	case err1 != nil || err2 != nil || from.Year() < 2000 || to.Year() > 2100:
		return "", budgetInput{"Bitte Beginn und Ende eingeben."}
	case to.Before(from):
		return "", budgetInput{"Das Ende liegt vor dem Beginn."}
	case to.Sub(from) > 5*366*24*time.Hour:
		return "", budgetInput{"Höchstens fünf Jahre je Eintrag."}
	case err3 != nil || hours == nil || *hours == 0 || *hours > resourceHoursMax:
		return "", budgetInput{"Bitte die geplanten Stunden als Zahl über 0 eingeben, zum Beispiel 12,5."}
	case len([]rune(note)) > 500:
		return "", budgetInput{"Die Notiz ist zu lang (höchstens 500 Zeichen)."}
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	bound, err := h.resourceLock(r, tx, id, entry)
	if err != nil {
		return "", err
	}
	var oldKind, oldSubject string
	if entry != "" {
		if oldKind, oldSubject, err = resourceLocked(ctx, tx, bound, id, entry, r.PostForm.Get("stand")); err != nil {
			return "", err
		}
	}
	if kind != oldKind || subject != oldSubject { // Unverändertes bleibt, auch wenn inzwischen stillgelegt
		ok, err := resourceSubject(ctx, tx, bound, kind, subject)
		if err != nil {
			return "", err
		}
		if !ok {
			return "", budgetInput{pick}
		}
	}
	ids := map[string]*string{kind: &subject}
	args := []any{id, ids[resourcePerson], ids[resourceDept], ids[resourceFirm], from, to, centsDecimal(*hours), note, uid}
	message := "Ressource geplant"
	if entry == "" {
		tag, err := tx.Exec(ctx, `INSERT INTO project_resources (project_id, user_id, department_id, partner_id, from_date, to_date, hours, note, created_by, updated_by)
			SELECT $1::uuid, $2::uuid, $3::uuid, $4::uuid, $5::date, $6::date, $7::text::numeric, $8::text, $9::uuid, $9::uuid
			WHERE NOT EXISTS (SELECT 1 FROM project_resources x WHERE x.project_id = $1::uuid AND x.removed_at IS NULL
				AND x.user_id IS NOT DISTINCT FROM $2::uuid AND x.department_id IS NOT DISTINCT FROM $3::uuid
				AND x.partner_id IS NOT DISTINCT FROM $4::uuid AND x.from_date = $5::date AND x.to_date = $6::date
				AND x.hours = $7::text::numeric AND x.note = $8::text)`, args...)
		if err != nil {
			return "", err
		}
		if tag.RowsAffected() == 0 {
			return "", budgetInput{"Diesen Eintrag gibt es schon."}
		}
	} else {
		message = "Ressource geändert"
		if _, err := tx.Exec(ctx, `UPDATE project_resources SET user_id = $2::uuid, department_id = $3::uuid, partner_id = $4::uuid,
			from_date = $5::date, to_date = $6::date, hours = $7::text::numeric, note = $8::text, updated_by = $9::uuid,
			updated_at = clock_timestamp() WHERE project_id = $1::uuid AND id = $10::uuid`, append(args, entry)...); err != nil {
			return "", err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	// ohne Namen: den Verlauf sehen auch Personen außerhalb der Abteilung
	h.addHistory(ctx, "project", id, "update", "resources", "", "", message, uid)
	return entry, nil
}

func (h *Handler) resourceRemove(r *http.Request, id, uid string) (string, error) {
	ctx := r.Context()
	entry := chi.URLParam(r, "entry")
	if err := r.ParseForm(); err != nil {
		return "", budgetInput{"Ungültige Eingabe."}
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	bound, err := h.resourceLock(r, tx, id, entry)
	if err != nil {
		return "", err
	}
	if _, _, err := resourceLocked(ctx, tx, bound, id, entry, r.PostForm.Get("stand")); err != nil {
		return "", err
	}
	if _, err := tx.Exec(ctx, `UPDATE project_resources SET removed_at = now(), removed_by = $2::uuid WHERE id = $1::uuid`, entry, uid); err != nil {
		return "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	h.addHistory(ctx, "project", id, "update", "resources", "", "", "Ressource entfernt", uid)
	return "", nil
}

// ── Planer ──

type resourcePlanRow struct {
	ProjectID, Project, Name, Period, Hours string
	Hints                                   []string
	Double, Away                            bool
}

type resourcePlan struct {
	Failed                  bool
	NoShifts                bool // ohne „Planer ansehen“ werden keine Personen und Abteilungen gezeigt
	Label, Prev, Next, Week string
	Rows                    []resourcePlanRow
}

// resourceOpen: Einträge offener, sichtbarer Projekte im Zeitraum, deren Name genannt werden darf, mit
// Hinweisen für genau diesen Zeitraum. keep grenzt zusätzlich ein (Planer: Abteilungen mit „Planer ansehen“).
func (h *Handler) resourceOpen(r *http.Request, from, to string, keep func(resourceEntry) bool) ([]resourceEntry, map[string][]resourceHint, error) {
	scope := h.requestScope(r)
	bound, err := h.resourceBoundFor(r, scope)
	if err != nil {
		return nil, nil, err
	}
	all, err := h.resourceLoad(r.Context(), "", from, to)
	if err != nil {
		return nil, nil, err
	}
	sees := h.resourceSight(r, scope)
	var list []resourceEntry
	for _, e := range all {
		if bound.shows(e.Kind, e.Subject, e.PersonDept) && (keep == nil || keep(e)) && sees(e.ProjectID) {
			list = append(list, e)
		}
	}
	hints, err := h.resourceHints(r, all, list, sees, from, to)
	return list, hints, err
}

// resourcePlanFor: Reiter „Projekteinsätze“ im Planer, resourceWeeks Wochen ab week (Montag, sonst heute).
func (h *Handler) resourcePlanFor(r *http.Request, week string) *resourcePlan {
	start := mondayOf(time.Now().In(workLocation))
	if t, err := time.ParseInLocation(dayISO, week, time.Local); err == nil && t.Year() >= 2000 && t.Year() <= 2100 {
		start = mondayOf(t)
	}
	end := start.AddDate(0, 0, 7*resourceWeeks-1)
	p := &resourcePlan{Week: start.Format(dayISO), Label: start.Format("02.01.2006") + " – " + end.Format("02.01.2006"),
		Prev: start.AddDate(0, 0, -7*resourceWeeks).Format(dayISO), Next: start.AddDate(0, 0, 7*resourceWeeks).Format(dayISO)}
	limit := &PlannerData{}
	h.plannerRightsLimit(r, limit)
	p.NoShifts = limit.restrict && len(limit.allowed) == 0
	list, hints, err := h.resourceOpen(r, p.Week, end.Format(dayISO), func(e resourceEntry) bool {
		switch {
		case !limit.restrict || e.Kind == resourceFirm:
			return true
		case e.Kind == resourceDept:
			return limit.allowed[e.Subject]
		}
		return e.Subject == getUser(r).ID || limit.allowed[e.PersonDept]
	})
	if err != nil {
		componentLog("ressourcen").Error().Err(err).Msg("projekteinsaetze im planer")
		p.Failed = true
		return p
	}
	slices.SortStableFunc(list, func(a, b resourceEntry) int {
		return strings.Compare(strings.ToLower(a.Name)+a.Subject, strings.ToLower(b.Name)+b.Subject)
	})
	for _, e := range list {
		row := resourcePlanRow{ProjectID: e.ProjectID, Project: e.projectLabel(), Name: e.Name, Period: e.period(), Hours: resourceHoursText(e.Hours)}
		for _, hint := range hints[e.ID] {
			row.Hints = append(row.Hints, hint.Text)
			row.Double = row.Double || hint.Kind == "double"
			row.Away = row.Away || hint.Kind == "away"
		}
		p.Rows = append(p.Rows, row)
	}
	return p
}

// ── Widget ──

// loadListResources: „Ressourcen-Engpässe“ – Einsätze der nächsten Wochen mit Doppelbelegung oder Abwesenheit.
func loadListResources(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	r, err := h.areaRequest(ctx, uid, permProjectsView)
	if r == nil || err != nil {
		return []listItem(nil), err
	}
	from, to := resourceWindow()
	list, hints, err := h.resourceOpen(r, from, to, nil)
	if err != nil {
		return nil, err
	}
	lang := ctxLang(ctx)
	var out []listItem
	for _, e := range list { // nach Beginn sortiert
		found := hints[e.ID]
		if len(found) == 0 {
			continue
		}
		it := listItem{Icon: "ti-users-group", Title: e.Name, URL: "/projects/" + e.ProjectID + "?tab=resources",
			Sub: joinSub(e.projectLabel(), e.period(), found[0].Text), Badge: tr(lang, "abwesend"), BadgeClass: "b-amber"}
		if slices.ContainsFunc(found, func(x resourceHint) bool { return x.Kind == "double" }) {
			it.Badge, it.BadgeClass = tr(lang, "Doppelbelegung"), "b-red"
		}
		out = append(out, it)
		if len(out) == widgetRows {
			break
		}
	}
	return out, nil
}
