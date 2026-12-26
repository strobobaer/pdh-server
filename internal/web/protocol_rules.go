package web

// Einstellungen der Protokollierung: Automatik, Zeitplan und Trigger. Alles nur mit
// protocols.admin – in der Abteilung, die die Regel betrifft, sonst überall. Eine
// Regel läuft mit den Rechten der Person, die sie zuletzt gespeichert hat.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/mail"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"pdh/internal/modules/docdelivery"
	"pdh/internal/modules/document"
	"pdh/internal/modules/protocol"
)

func protoRecipientKeys(k protocol.Kind) (users, emails string) {
	return "protocols.recipients." + string(k) + ".users", "protocols.recipients." + string(k) + ".emails"
}

func splitList(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ';' || r == ' ' || r == '\n' || r == '\r' || r == '\t' })
}

// protoDefaults: vorausgewählte Empfänger je Protokollart.
func (h *Handler) protoDefaults(ctx context.Context, k protocol.Kind) (users, emails []string) {
	uk, ek := protoRecipientKeys(k)
	return splitList(h.appSetting(ctx, uk, "")), splitList(h.appSetting(ctx, ek, ""))
}

// protoParseAddresses prüft frei eingegebene Adressen.
func protoParseAddresses(s string) ([]string, error) {
	var out []string
	for _, v := range splitList(s) {
		a, err := mail.ParseAddress(v)
		if err != nil || !strings.Contains(a.Address, "@") {
			return nil, protoRefusal("Ungültige E-Mail-Adresse.")
		}
		out = append(out, a.Address)
	}
	if len(out) > protoMaxRecipients {
		return nil, protoRefusal("Zu viele Empfänger.")
	}
	return out, nil
}

func protoIDs(list []string) []string {
	out := []string{}
	for _, v := range list {
		if isUUIDString(v) && !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}

type protoRule struct {
	ID, Name, Summary, Owner, LastRun, LastResult, LastError string
	Problems                                                 string // Zustellungen im Fehler/unklar/abgelehnt (Trigger)
	Active                                                   bool

	// Zeitplan
	SubjectType, SubjectID, Frequency, Clock, Period string
	Weekday, Monthday                                int
	// Trigger (Kind auch: Art der Zeitplan-Regel)
	Event, Kind, InfraID, DeptID string
	Types                        []string // Zeitplan für Berichte: Vorgangsarten
	DocID, DocNumber             string   // nur Formularregeln: bestimmte Vorlage
	DocKeep                      bool     // Speichern: Vorlagenfeld fehlte, gespeicherten Wert behalten
	Users, Emails                []string

	// Zeitfenster (Zeitplan und Trigger): Tage als JJJJ-MM-TT, Wochentage 1 = Montag … 7 = Sonntag, leer = alle
	ValidFrom, ValidTo string
	WDays              []int
	// Ziele des Triggers (neben den Empfängern): Anhang, Netzlaufwerk mit Pfadmuster, Drucker mit Menge
	TAttach                    bool
	TDrive, TPattern, TPrinter string
	TCopies                    int
}

type protoRulesData struct {
	BaseData
	Mode                                string // automatik, zeitplan, trigger
	Msg, Err                            string
	AutoMaint                           bool
	MaintUsers, TimeUsers               []protoOption
	MaintEmails, TimeEmails             string
	WeekUsers, PlanUsers                []protoOption
	ProjectUsers                        []protoOption
	ProjectEmails                       string
	Projects, Sections                  []protoOption
	WeekEmails, PlanEmails              string
	WeekTypes, PlanTypes                []protoOption // Vorgangsarten der Berichte
	Rules                               []protoRule
	Edit                                protoRule
	Persons, Groups, Departments, Users []protoOption
	Infras                              []protoOption
	Weekdays, Monthdays                 []protoOption
	WinDays                             []protoOption // Wochentage des Zeitfensters
	Drives, Printers                    []protoOption
	FormDocs                            []protoOption // Vorlagen der Ausfüllformulare (Regel „Formular abgegeben“)
	Emails                              string
}

// protoRulesPage prüft das Recht und füllt den Rahmen; false = schon beantwortet.
func (h *Handler) protoRulesPage(w http.ResponseWriter, r *http.Request, mode string) (protoRulesData, bool) {
	d := protoRulesData{BaseData: h.protoBase(r, &protoFrame{View: mode}), Mode: mode}
	allowed := h.hasPerm(r, permFormsAdmin)
	if mode == "automatik" { // gilt für den ganzen Betrieb
		allowed = allowed && h.stockPermAll(r, permFormsAdmin)
	}
	if !allowed {
		w.WriteHeader(http.StatusForbidden)
		d.Err = tr(d.Lang, whyAdmin)
		d.Mode = ""
		h.render(w, "protocol_rules", d)
		return d, false
	}
	d.Msg = protoOKText(d.Lang, r.URL.Query().Get("ok"))
	return d, true
}

func (h *Handler) protoRulesRedirect(w http.ResponseWriter, r *http.Request, mode, ok string) {
	http.Redirect(w, r, "/protocols/"+mode+"?ok="+ok, http.StatusSeeOther)
}

// ── Automatik ────────────────────────────────────────────────

func (h *Handler) ProtocolAutomatik(w http.ResponseWriter, r *http.Request) {
	h.protocolAutomatik(w, r, "")
}

func (h *Handler) protocolAutomatik(w http.ResponseWriter, r *http.Request, errMsg string) {
	d, ok := h.protoRulesPage(w, r, "automatik")
	if !ok {
		return
	}
	ctx := r.Context()
	d.Err, d.AutoMaint = errMsg, h.protoAutoMaint(ctx)
	mu, me := h.protoDefaults(ctx, protocol.KindMaintenance)
	tu, te := h.protoDefaults(ctx, protocol.KindTime)
	d.MaintUsers, d.MaintEmails = h.protoUsers(ctx, mu), strings.Join(me, ", ")
	d.TimeUsers, d.TimeEmails = h.protoUsers(ctx, tu), strings.Join(te, ", ")
	wu, we := h.protoDefaults(ctx, protocol.KindWeek)
	pu, pe := h.protoDefaults(ctx, protocol.KindPlanning)
	d.WeekUsers, d.WeekEmails = h.protoUsers(ctx, wu), strings.Join(we, ", ")
	d.PlanUsers, d.PlanEmails = h.protoUsers(ctx, pu), strings.Join(pe, ", ")
	ju, je := h.protoDefaults(ctx, protocol.KindProject)
	d.ProjectUsers, d.ProjectEmails = h.protoUsers(ctx, ju), strings.Join(je, ", ")
	h.render(w, "protocol_rules", d)
}

func (h *Handler) ProtocolAutomatikSave(w http.ResponseWriter, r *http.Request) {
	if !h.hasPerm(r, permFormsAdmin) || !h.stockPermAll(r, permFormsAdmin) {
		h.protocolAutomatik(w, r, "")
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Ungültige Eingabe", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	auto := "0"
	if r.PostFormValue("auto_maintenance") != "" {
		auto = "1"
	}
	values := map[string]string{settingProtoAutoMaint: auto}
	for _, k := range protocol.Kinds {
		if !r.PostForm.Has("emails_" + string(k)) {
			continue // Feld nicht im Formular: gespeicherte Empfänger bleiben
		}
		emails, err := protoParseAddresses(r.PostFormValue("emails_" + string(k)))
		if err != nil {
			h.protocolAutomatik(w, r, h.protoMessage(r, err))
			return
		}
		uk, ek := protoRecipientKeys(k)
		values[uk], values[ek] = strings.Join(protoIDs(r.PostForm["users_"+string(k)]), ","), strings.Join(emails, ",")
	}
	for key, value := range values {
		if err := h.setAppSetting(ctx, key, value); err != nil {
			h.protocolAutomatik(w, r, h.protoMessage(r, err))
			return
		}
	}
	h.protoRulesRedirect(w, r, "automatik", "saved")
}

// ── Zeitplan ─────────────────────────────────────────────────

// protoSubjectDepts: Abteilungen, die eine Zeitplan-Regel betrifft.
func (h *Handler) protoSubjectDepts(ctx context.Context, subjectType, id string) ([]string, error) {
	sql := map[string]string{
		"person": `SELECT DISTINCT department_id::text FROM users WHERE id = $1::uuid AND department_id IS NOT NULL`,
		"group": `SELECT DISTINCT u.department_id::text FROM user_group_members m JOIN users u ON u.id = m.user_id
			WHERE m.group_id = $1::uuid AND u.department_id IS NOT NULL`,
		"department": `SELECT id::text FROM departments WHERE id = $1::uuid`,
	}[subjectType]
	switch {
	case subjectType == scopeCompany:
		return nil, nil // ganzes Unternehmen: nur mit dem Recht überall (mayRuleDepts)
	case subjectType == scopeInfra && isUUIDString(id):
		return h.recordDepartmentsErr(ctx, "infrastructure", id)
	case subjectType == scopeProject && isUUIDString(id):
		return h.recordDepartmentsErr(ctx, "project", id)
	}
	if sql == "" || !isUUIDString(id) {
		return nil, protoRefusal("Bitte Person, Gruppe oder Abteilung wählen.")
	}
	rows, err := h.db.Query(ctx, sql, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// mayRuleDepts: Verwalten in allen betroffenen Abteilungen; ohne Abteilung nur überall.
func (h *Handler) mayRuleDepts(r *http.Request, depts []string) bool {
	if h.stockPermAll(r, permFormsAdmin) {
		return true
	}
	if len(depts) == 0 {
		return false
	}
	for _, d := range depts {
		if !h.hasPermIn(r, permFormsAdmin, []string{d}) {
			return false
		}
	}
	return true
}

// scheduleSubjectSeen: Regeln über eine Anlage nur für Personen, die sie sehen dürfen.
func (h *Handler) scheduleSubjectSeen(r *http.Request, subjectType, id string) bool {
	if subjectType == scopeProject {
		exists, err := h.projectExists(r.Context(), id)
		return err == nil && (!exists || h.canViewRec(r, "project", id)) // gelöscht: Regel bleibt verwaltbar
	}
	return subjectType != scopeInfra || !h.constructionSight(r).Locked(id) && h.canViewRec(r, "infrastructure", id)
}

var protoPeriodNames = map[string]string{protocol.PeriodDay: "Vortag", protocol.PeriodWeek: "Vorwoche", protocol.PeriodMonth: "Vormonat",
	protocol.PeriodNextWeek: "nächste Woche", protocol.PeriodNext2Weeks: "nächste zwei Wochen", protocol.PeriodNextMonth: "nächster Monat"}

// schedulePeriodOK: welche Zeiträume eine Art über den Zeitplan kennt.
func schedulePeriodOK(k protocol.Kind, period string) bool {
	switch k {
	case protocol.KindProject:
		return period == protocol.PeriodWeek || period == protocol.PeriodMonth
	case protocol.KindWeek:
		return period == protocol.PeriodWeek
	case protocol.KindPlanning:
		return period == protocol.PeriodNextWeek || period == protocol.PeriodNext2Weeks || period == protocol.PeriodNextMonth
	}
	return period == protocol.PeriodDay || period == protocol.PeriodWeek || period == protocol.PeriodMonth
}

var protoWeekdayNames = []string{"Montag", "Dienstag", "Mittwoch", "Donnerstag", "Freitag", "Samstag", "Sonntag"}

func protoScheduleSummary(lang string, x protoRule, subject string) string {
	when := tr(lang, "täglich")
	switch x.Frequency {
	case protocol.FreqWeekly:
		if x.Weekday >= 1 && x.Weekday <= 7 {
			when = tr(lang, "wöchentlich") + ", " + tr(lang, protoWeekdayNames[x.Weekday-1])
		}
	case protocol.FreqMonthly:
		when = tr(lang, "monatlich am Tag") + " " + strconv.Itoa(x.Monthday)
	}
	period := protoPeriodNames[x.Period]
	if k := protocol.Kind(x.Kind); k.Report() || k == protocol.KindProject {
		subject = tr(lang, k.Label()) + " · " + subject
	}
	return when + " " + x.Clock + " · " + tr(lang, period) + " · " + subject
}

func (h *Handler) ProtocolSchedules(w http.ResponseWriter, r *http.Request) {
	h.protocolSchedules(w, r, protoRule{}, "")
}

func (h *Handler) protocolSchedules(w http.ResponseWriter, r *http.Request, edit protoRule, errMsg string) {
	d, ok := h.protoRulesPage(w, r, "zeitplan")
	if !ok {
		return
	}
	ctx := r.Context()
	d.Err = errMsg
	rows, err := h.db.Query(ctx, `SELECT s.id::text, s.name, s.active, s.frequency, s.weekday, s.monthday, s.at_time, s.period,
			s.subject_type, COALESCE(s.subject_id::text, ''), COALESCE(TRIM(u.first_name || ' ' || u.last_name), ''),
			s.last_run_at, s.last_result, s.last_error, s.valid_from, s.valid_to, s.weekdays,
			s.kind, s.record_types
		FROM doc_schedules s LEFT JOIN users u ON u.id = s.created_by ORDER BY s.name, s.created_at`)
	if err != nil {
		d.Err = h.errText(r, err)
		h.render(w, "protocol_rules", d)
		return
	}
	var all []protoRule
	for rows.Next() {
		var x protoRule
		var run, vf, vt *time.Time
		var wd []int32
		if err := rows.Scan(&x.ID, &x.Name, &x.Active, &x.Frequency, &x.Weekday, &x.Monthday, &x.Clock, &x.Period,
			&x.SubjectType, &x.SubjectID, &x.Owner, &run, &x.LastResult, &x.LastError, &vf, &vt, &wd, &x.Kind, &x.Types); err != nil {
			d.Err = h.errText(r, err)
			break
		}
		x.ValidFrom, x.ValidTo, x.WDays = dayText(vf), dayText(vt), intsOf(wd)
		if run != nil {
			x.LastRun = run.In(time.Local).Format("02.01.2006 15:04")
		}
		all = append(all, x)
	}
	rows.Close()
	for _, x := range all {
		depts, err := h.protoSubjectDepts(ctx, x.SubjectType, x.SubjectID)
		if err != nil || !h.mayRuleDepts(r, depts) || !h.scheduleSubjectSeen(r, x.SubjectType, x.SubjectID) {
			continue
		}
		var subject string
		switch x.SubjectType {
		case scopeCompany:
			subject = tr(d.Lang, "Ganzes Unternehmen")
		case scopeInfra:
			err = h.db.QueryRow(ctx, `SELECT name FROM infrastructure WHERE id = $1::uuid`, x.SubjectID).Scan(&subject)
		case scopeProject:
			err = h.db.QueryRow(ctx, `SELECT name FROM projects WHERE id = $1::uuid`, x.SubjectID).Scan(&subject)
		default:
			err = h.db.QueryRow(ctx, timeSubjects[x.SubjectType], x.SubjectID).Scan(&subject)
		}
		if err != nil {
			subject = tr(d.Lang, "gelöscht")
		}
		x.Summary = protoScheduleSummary(d.Lang, x, subject) + windowSummary(d.Lang, x)
		if x.LastError != "" {
			x.LastError = tr(d.Lang, x.LastError)
		}
		d.Rules = append(d.Rules, x)
		if edit.ID == "" && errMsg == "" && x.ID == r.URL.Query().Get("edit") {
			edit = x
		}
	}
	if edit.ID == "" && errMsg == "" {
		edit = protoRule{Active: true, Kind: string(protocol.KindTime), SubjectType: "department", Frequency: protocol.FreqWeekly, Weekday: 1, Monthday: 1, Clock: "06:00", Period: protocol.PeriodWeek}
	}
	d.Edit = edit
	pick := func(t string) string {
		if edit.SubjectType == t {
			return edit.SubjectID
		}
		return ""
	}
	d.WinDays = windowOptions(d.Lang, edit.WDays)
	d.WeekTypes, d.PlanTypes = typeOptions(d.Lang, weekTypes, edit.Types), typeOptions(d.Lang, planTypes, edit.Types)
	d.Sections = typeOptions(d.Lang, projectSections, edit.Types)
	if d.NewFrame || edit.Kind == string(protocol.KindProject) {
		d.Projects = h.protoProjects(r, pick(scopeProject))
	}
	for id, path := range infraPathByID(h.infraTreeFor(r)) {
		d.Infras = append(d.Infras, protoOption{ID: id, Name: path, Selected: id == pick(scopeInfra)})
	}
	slices.SortFunc(d.Infras, func(a, b protoOption) int { return strings.Compare(a.Name, b.Name) })
	d.Persons = h.protoUsers(ctx, []string{pick("person")})
	d.Groups = h.protoNamed(ctx, `SELECT id::text, name FROM user_groups WHERE active ORDER BY name`, pick("group"))
	d.Departments = h.protoNamed(ctx, `SELECT id::text, name FROM departments ORDER BY name`, pick("department"))
	for i, name := range protoWeekdayNames {
		d.Weekdays = append(d.Weekdays, protoOption{ID: strconv.Itoa(i + 1), Name: tr(d.Lang, name), Selected: edit.Weekday == i+1})
	}
	for i := 1; i <= 31; i++ {
		d.Monthdays = append(d.Monthdays, protoOption{ID: strconv.Itoa(i), Name: strconv.Itoa(i), Selected: edit.Monthday == i})
	}
	h.render(w, "protocol_rules", d)
}

func (h *Handler) ProtocolScheduleSave(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Ungültige Eingabe", http.StatusBadRequest)
		return
	}
	v := r.PostFormValue
	x := protoRule{ID: v("id"), Name: strings.TrimSpace(v("name")), Active: v("active") != "", SubjectType: v("subject"),
		Frequency: v("frequency"), Clock: v("at_time"), Period: v("period"), Kind: v("art")}
	if x.Kind == "" {
		x.Kind = string(protocol.KindTime)
	}
	x.Weekday, _ = strconv.Atoi(v("weekday"))
	x.Monthday, _ = strconv.Atoi(v("monthday"))
	x.ValidFrom, x.ValidTo, x.WDays = strings.TrimSpace(v("valid_from")), strings.TrimSpace(v("valid_to")), parseWDays(r.PostForm["win_day"])
	x.SubjectID = v(map[string]string{"person": "person", "group": "group", "department": "department", scopeInfra: "infra", scopeProject: "project"}[x.SubjectType])
	switch protocol.Kind(x.Kind) {
	case protocol.KindWeek:
		x.Types = r.PostForm["week_type"]
	case protocol.KindPlanning:
		x.Types = r.PostForm["plan_type"]
	case protocol.KindProject:
		x.Types = r.PostForm["project_type"]
	}
	if err := h.saveProtocolSchedule(r, x); err != nil {
		h.protocolSchedules(w, r, x, h.protoMessage(r, err))
		return
	}
	h.protoRulesRedirect(w, r, "zeitplan", "saved")
}

const errProtoRuleChanged = protoRefusal("Die Regel wurde inzwischen geändert oder gelöscht. Bitte neu laden.")

// mayScheduleRule: Recht auf die vorhandene Regel. Liefert die geprüfte Auswahl;
// Speichern und Löschen gelten nur, solange die Regel sie noch hat.
func (h *Handler) mayScheduleRule(r *http.Request, id string) (subjectType, subjectID string, err error) {
	if !isUUIDString(id) {
		return "", "", protoRefusal("Regel nicht gefunden.")
	}
	if err := h.db.QueryRow(r.Context(), `SELECT subject_type, COALESCE(subject_id::text, '') FROM doc_schedules WHERE id = $1::uuid`, id).
		Scan(&subjectType, &subjectID); err != nil {
		return "", "", protoRefusal("Regel nicht gefunden.")
	}
	depts, err := h.protoSubjectDepts(r.Context(), subjectType, subjectID)
	if err != nil {
		return "", "", err
	}
	if !h.mayRuleDepts(r, depts) || !h.scheduleSubjectSeen(r, subjectType, subjectID) {
		return "", "", protoRefusal("Für diese Regel fehlt dir das Recht in der Abteilung.")
	}
	return subjectType, subjectID, nil
}

func (h *Handler) saveProtocolSchedule(r *http.Request, x protoRule) error {
	ctx := r.Context()
	if !h.hasPerm(r, permFormsAdmin) || !h.hasPerm(r, permFormsCreate) || h.protoStandIn(r) {
		return protoRefusal("Dir fehlt das Recht, Zeitplan-Regeln zu speichern.")
	}
	var oldType, oldID string
	if x.ID != "" {
		var err error
		if oldType, oldID, err = h.mayScheduleRule(r, x.ID); err != nil {
			return err
		}
	}
	if x.Name == "" || len([]rune(x.Name)) > 100 {
		return protoRefusal("Bitte einen Namen mit höchstens 100 Zeichen eingeben.")
	}
	if x.Frequency != protocol.FreqDaily && x.Frequency != protocol.FreqWeekly && x.Frequency != protocol.FreqMonthly {
		return protoRefusal("Bitte die Häufigkeit wählen.")
	}
	kind := protocol.Kind(x.Kind)
	if kind != protocol.KindTime && kind != protocol.KindProject && !kind.Report() {
		return protoRefusal("Bitte die Protokollart wählen.")
	}
	if !schedulePeriodOK(kind, x.Period) {
		return protoRefusal("Bitte den passenden Zeitraum wählen: Wochenbericht „Vorwoche“, Planung „nächste …“, Zeitprotokoll „Vor…“.")
	}
	types := []string{}
	switch {
	case kind == protocol.KindProject:
		if x.SubjectType != scopeProject || !isUUIDString(x.SubjectID) || !h.canViewRec(r, "project", x.SubjectID) {
			return msgPickProject
		}
		types = pickSections(x.Types)
	case !kind.Report():
		if _, ok := timeSubjects[x.SubjectType]; !ok {
			return protoRefusal("Bitte Person, Gruppe oder Abteilung wählen.")
		}
	case x.SubjectType == scopeCompany:
		x.SubjectID = ""
		if !h.stockPermAll(r, permFormsCreate) {
			return protoRefusal("Für das ganze Unternehmen brauchst du das Recht in allen Abteilungen.")
		}
		types = typeKeys(pickTypes(kind, x.Types))
	default:
		if _, err := h.reportSubject(r, x.SubjectType, x.SubjectID); err != nil {
			return err
		}
		types = typeKeys(pickTypes(kind, x.Types))
	}
	if _, err := time.Parse("15:04", x.Clock); err != nil {
		return protoRefusal("Bitte eine Uhrzeit angeben.")
	}
	x.Weekday, x.Monthday = min(max(x.Weekday, 1), 7), min(max(x.Monthday, 1), 31)
	if err := checkWindow(x); err != nil {
		return err
	}
	depts, err := h.protoSubjectDepts(ctx, x.SubjectType, x.SubjectID)
	if err != nil {
		return err
	}
	if !h.mayRuleDepts(r, depts) {
		return protoRefusal("Für diese Regel fehlt dir das Recht in der Abteilung.")
	}
	args := []any{x.Name, x.Active, x.Frequency, x.Weekday, x.Monthday, x.Clock, x.Period, x.SubjectType, x.SubjectID, getUser(r).ID,
		x.ValidFrom, x.ValidTo, int32s(x.WDays), x.Kind, types}
	// last_slot = now(): kein Nachholen vergangener Termine nach dem Anlegen oder Ändern
	if x.ID == "" {
		_, err = h.db.Exec(ctx, `INSERT INTO doc_schedules (name, active, frequency, weekday, monthday, at_time, period,
				subject_type, subject_id, created_by, valid_from, valid_to, weekdays, kind, record_types)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, NULLIF($9,'')::uuid, $10::uuid, NULLIF($11,'')::date, NULLIF($12,'')::date, $13::int[], $14, $15::text[])`, args...)
		return err
	}
	tag, err := h.db.Exec(ctx, `UPDATE doc_schedules SET name = $1, active = $2, frequency = $3, weekday = $4, monthday = $5,
			at_time = $6, period = $7, subject_type = $8, subject_id = NULLIF($9,'')::uuid, created_by = $10::uuid,
			valid_from = NULLIF($11,'')::date, valid_to = NULLIF($12,'')::date, weekdays = $13::int[], kind = $14, record_types = $15::text[],
			last_slot = now(), last_error = '' WHERE id = $16::uuid AND subject_type = $17 AND subject_id IS NOT DISTINCT FROM NULLIF($18,'')::uuid`,
		append(args, x.ID, oldType, oldID)...)
	if err == nil && tag.RowsAffected() == 0 {
		return errProtoRuleChanged
	}
	return err
}

func (h *Handler) ProtocolScheduleDelete(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	err := error(protoRefusal("Dir fehlt das Recht, Zeitplan-Regeln zu speichern."))
	if h.hasPerm(r, permFormsAdmin) {
		var oldType, oldID string
		if oldType, oldID, err = h.mayScheduleRule(r, id); err == nil {
			var tag pgconn.CommandTag
			tag, err = h.db.Exec(r.Context(), `DELETE FROM doc_schedules WHERE id = $1::uuid AND subject_type = $2 AND subject_id IS NOT DISTINCT FROM NULLIF($3,'')::uuid`,
				id, oldType, oldID)
			if err == nil && tag.RowsAffected() == 0 {
				err = errProtoRuleChanged
			}
		}
	}
	if err != nil {
		h.protocolSchedules(w, r, protoRule{}, h.protoMessage(r, err))
		return
	}
	h.protoRulesRedirect(w, r, "zeitplan", "saved")
}

// ── Trigger ──────────────────────────────────────────────────

// mayTriggerScope: Verwalten für Abteilung bzw. Anlage der Regel; ohne beides überall.
func (h *Handler) mayTriggerScope(r *http.Request, deptID, infraID string) bool {
	u := getUser(r)
	// Anlage im Bau: auch „überall“ hilft nur, wer sie sehen darf
	if infraID != "" && h.recordLocked(r.Context(), u.ID, string(u.Role), "infrastructure", infraID) {
		return false
	}
	switch {
	case h.stockPermAll(r, permFormsAdmin):
		return true
	case deptID != "":
		return h.hasPermIn(r, permFormsAdmin, []string{deptID})
	case infraID != "":
		// eine Anlage ohne Abteilung nur mit dem Recht überall (oben)
		check, depts, err := h.recordPermCheck(r.Context(), u.ID, string(u.Role), "infrastructure", infraID)
		return err == nil && len(depts) > 0 && check(permFormsAdmin)
	}
	return false
}

// mayTriggerBoth: Sind Anlage und Abteilung gesetzt, muss beides verwaltet werden dürfen.
func (h *Handler) mayTriggerBoth(r *http.Request, deptID, infraID string) bool {
	return h.mayTriggerScope(r, deptID, infraID) && (infraID == "" || h.mayTriggerScope(r, "", infraID))
}

func (h *Handler) ProtocolTriggers(w http.ResponseWriter, r *http.Request) {
	h.protocolTriggers(w, r, protoRule{}, "")
}

func (h *Handler) protocolTriggers(w http.ResponseWriter, r *http.Request, edit protoRule, errMsg string) {
	d, ok := h.protoRulesPage(w, r, "trigger")
	if !ok {
		return
	}
	ctx := r.Context()
	d.Err = errMsg
	rows, err := h.db.Query(ctx, `SELECT t.id::text, t.name, t.active, t.event, t.kind, COALESCE(t.infrastructure_id::text, ''),
			COALESCE(t.department_id::text, ''), COALESCE(d.name, ''), COALESCE(TRIM(u.first_name || ' ' || u.last_name), ''),
			t.recipient_users::text[], t.recipient_emails, t.last_run_at, t.last_error, t.targets::text,
			t.valid_from, t.valid_to, t.weekdays, COALESCE(t.document_id::text, ''), COALESCE(dc.doc_number, '')
		FROM doc_triggers t LEFT JOIN users u ON u.id = t.created_by LEFT JOIN departments d ON d.id = t.department_id
			LEFT JOIN documents dc ON dc.id = t.document_id
		ORDER BY t.name, t.created_at`)
	if err != nil {
		d.Err = h.errText(r, err)
		h.render(w, "protocol_rules", d)
		return
	}
	paths := infraPathByID(h.infraTreeFor(r))
	var all []protoRule
	var deptNames []string
	for rows.Next() {
		var x protoRule
		var run, vf, vt *time.Time
		var deptName, targets string
		var wd []int32
		if err := rows.Scan(&x.ID, &x.Name, &x.Active, &x.Event, &x.Kind, &x.InfraID, &x.DeptID, &deptName, &x.Owner,
			&x.Users, &x.Emails, &run, &x.LastError, &targets, &vf, &vt, &wd, &x.DocID, &x.DocNumber); err != nil {
			d.Err = h.errText(r, err)
			break
		}
		x.ValidFrom, x.ValidTo, x.WDays = dayText(vf), dayText(vt), intsOf(wd)
		fillTargetFields(&x, targets)
		if run != nil {
			x.LastRun = run.In(time.Local).Format("02.01.2006 15:04")
		}
		all, deptNames = append(all, x), append(deptNames, deptName)
	}
	rows.Close()
	problems := h.deliveryProblems(ctx, d.Lang)
	for i, x := range all {
		if !h.mayTriggerBoth(r, x.DeptID, x.InfraID) {
			continue
		}
		x.Problems = problems[x.ID]
		parts := []string{tr(d.Lang, "Wartung abgeschlossen → Freigeber benachrichtigen")}
		if x.Event == eventReleased {
			parts[0] = tr(d.Lang, "Protokoll freigegeben → per E-Mail senden")
		}
		if x.Event == eventFormSubmitted {
			parts[0] = tr(d.Lang, "Formular abgegeben → ablegen oder senden")
			if x.DocNumber != "" {
				parts = append(parts, x.DocNumber)
			}
		}
		if x.Kind != "" {
			parts = append(parts, tr(d.Lang, protocol.Kind(x.Kind).Label()))
		}
		if x.InfraID != "" {
			parts = append(parts, paths[x.InfraID])
		}
		if deptNames[i] != "" {
			parts = append(parts, deptNames[i])
		}
		parts = append(parts, targetSummary(d.Lang, x)...)
		x.Summary = strings.Join(parts, " · ") + windowSummary(d.Lang, x)
		if x.LastError != "" {
			x.LastError = tr(d.Lang, x.LastError)
		}
		d.Rules = append(d.Rules, x)
		if edit.ID == "" && errMsg == "" && x.ID == r.URL.Query().Get("edit") {
			edit = x
		}
	}
	if edit.ID == "" && errMsg == "" {
		edit = protoRule{Active: true, Event: eventMaintDone}
	}
	d.Edit = edit
	d.Emails = strings.Join(edit.Emails, ", ")
	d.WinDays = windowOptions(d.Lang, edit.WDays)
	d.Drives, d.Printers = h.docTargetOptions(r, d.Lang, edit)
	d.Users = h.protoUsers(ctx, edit.Users)
	d.Departments = h.protoNamed(ctx, `SELECT id::text, name FROM departments ORDER BY name`, edit.DeptID)
	d.FormDocs = h.formRuleDocs(r, edit.DocID)
	for id, path := range paths {
		d.Infras = append(d.Infras, protoOption{ID: id, Name: path, Selected: id == edit.InfraID})
	}
	slices.SortFunc(d.Infras, func(a, b protoOption) int { return strings.Compare(a.Name, b.Name) })
	h.render(w, "protocol_rules", d)
}

func (h *Handler) ProtocolTriggerSave(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Ungültige Eingabe", http.StatusBadRequest)
		return
	}
	v := r.PostFormValue
	x := protoRule{ID: v("id"), Name: strings.TrimSpace(v("name")), Active: v("active") != "", Event: v("event"),
		Kind: v("kind"), InfraID: v("infrastructure_id"), DeptID: v("department_id"), DocID: v("document_id"), Users: protoIDs(r.PostForm["user"]),
		Emails: splitList(v("addresses"))}
	// Vorlagenfeld: „__all__“ = ausdrücklich alle; fehlt das Feld ganz, bleibt die gespeicherte Einschränkung bestehen.
	switch {
	case !r.PostForm.Has("document_id"):
		x.DocKeep, x.DocID = true, ""
	case x.DocID == "__all__":
		x.DocID = ""
	}
	x.ValidFrom, x.ValidTo, x.WDays = strings.TrimSpace(v("valid_from")), strings.TrimSpace(v("valid_to")), parseWDays(r.PostForm["win_day"])
	x.TAttach, x.TDrive, x.TPattern, x.TPrinter = v("t_attachment") != "", v("t_drive"), strings.TrimSpace(v("t_pattern")), v("t_printer")
	x.TCopies, _ = strconv.Atoi(v("t_copies"))
	if err := h.saveProtocolTrigger(r, x); err != nil {
		h.protocolTriggers(w, r, x, h.protoMessage(r, err))
		return
	}
	h.protoRulesRedirect(w, r, "trigger", "saved")
}

// mayTriggerRule: Recht auf die vorhandene Regel. Liefert den geprüften Geltungsbereich;
// Speichern und Löschen gelten nur, solange die Regel ihn noch hat.
func (h *Handler) mayTriggerRule(r *http.Request, id string) (deptID, infraID string, err error) {
	if !isUUIDString(id) {
		return "", "", protoRefusal("Regel nicht gefunden.")
	}
	if err := h.db.QueryRow(r.Context(), `SELECT COALESCE(department_id::text, ''), COALESCE(infrastructure_id::text, '')
		FROM doc_triggers WHERE id = $1::uuid`, id).Scan(&deptID, &infraID); err != nil {
		return "", "", protoRefusal("Regel nicht gefunden.")
	}
	if !h.mayTriggerBoth(r, deptID, infraID) {
		return "", "", protoRefusal("Für diese Regel fehlt dir das Recht in der Abteilung.")
	}
	return deptID, infraID, nil
}

func (h *Handler) saveProtocolTrigger(r *http.Request, x protoRule) error {
	ctx := r.Context()
	if !h.hasPerm(r, permFormsAdmin) || h.protoStandIn(r) {
		return protoRefusal("Dir fehlt das Recht, Trigger zu speichern.")
	}
	var oldDept, oldInfra string
	if x.ID != "" {
		var err error
		if oldDept, oldInfra, err = h.mayTriggerRule(r, x.ID); err != nil {
			return err
		}
	}
	if x.Name == "" || len([]rune(x.Name)) > 100 {
		return protoRefusal("Bitte einen Namen mit höchstens 100 Zeichen eingeben.")
	}
	action := actionNotify
	var targets []docdelivery.Target
	if err := checkWindow(x); err != nil {
		return err
	}
	switch x.Event {
	case eventMaintDone:
		x.Kind, x.Users, x.Emails = "", []string{}, []string{}
	case eventReleased:
		action = actionSend
		if !h.hasPerm(r, "forms.create") {
			return protoRefusal("Für einen Versand-Trigger brauchst du das Recht, Protokolle zu versenden.")
		}
		if x.Kind != "" && !protocol.Kind(x.Kind).Valid() {
			return protoRefusal("Bitte die Protokollart wählen.")
		}
		emails, err := protoParseAddresses(strings.Join(x.Emails, ","))
		if err != nil {
			return err
		}
		x.Emails = append([]string{}, emails...)
		if len(x.Emails) > 0 && !h.hasPerm(r, permFormsRelease) {
			return protoRefusal("Für Empfänger außerhalb der Benutzerliste fehlt dir das Recht „Formulare freigeben“.")
		}
		var terr error
		if targets, terr = h.buildTargets(r, x); terr != nil {
			return terr
		}
		if len(x.Users) == 0 && len(x.Emails) == 0 && len(targets) == 0 {
			return protoRefusal("Bitte mindestens ein Ziel angeben: Empfänger, Anhang, Netzlaufwerk oder Drucker.")
		}
		if len(targets) > 0 {
			action = actionDeliver
		}
	case eventFormSubmitted:
		// Ablage und Versand abgegebener Ausfüllformulare: Laufwerk, Mail, Drucker (der Anhang am Bezug entsteht beim Abgeben)
		action, x.Kind, x.TAttach = actionDeliver, "", false
		if x.DocKeep && x.ID != "" {
			// Feld nicht übermittelt: bisherige Einschränkung bleibt
			_ = h.db.QueryRow(ctx, `SELECT COALESCE(document_id::text, '') FROM doc_triggers WHERE id = $1::uuid`, x.ID).Scan(&x.DocID)
		} else if x.DocID != "" {
			if !isUUIDString(x.DocID) {
				return protoRefusal("Ungültige Auswahl.")
			}
			// Die schon gespeicherte Vorlage bleibt erhalten, auch wenn die speichernde Person sie nicht mehr sieht
			stored := ""
			if x.ID != "" {
				_ = h.db.QueryRow(ctx, `SELECT COALESCE(document_id::text, '') FROM doc_triggers WHERE id = $1::uuid`, x.ID).Scan(&stored)
			}
			if x.DocID != stored {
				doc, derr := h.docStore().Get(ctx, h.db, x.DocID)
				if derr != nil || doc.Kind != string(document.KindFormFill) || !h.formsHas(r, permFormsView, doc) {
					return protoRefusal("Diese Formularvorlage gibt es nicht oder du darfst sie nicht verwenden.")
				}
			}
		}
		emails, err := protoParseAddresses(strings.Join(x.Emails, ","))
		if err != nil {
			return err
		}
		x.Emails = append([]string{}, emails...)
		if len(x.Emails) > 0 && !h.hasPerm(r, permFormsRelease) {
			return protoRefusal("Für Empfänger außerhalb der Benutzerliste fehlt dir das Recht „Formulare freigeben“.")
		}
		var terr error
		if targets, terr = h.buildTargets(r, x); terr != nil {
			return terr
		}
		if len(targets) == 0 && (len(x.Users) > 0 || len(x.Emails) > 0) {
			targets = []docdelivery.Target{{Kind: docdelivery.KindMail, Users: x.Users, Emails: x.Emails}}
			if err := docdelivery.ValidateAll(targets); err != nil {
				return protoRefusal(err.Error())
			}
		}
		if len(targets) == 0 {
			return protoRefusal("Bitte mindestens ein Ziel angeben: Empfänger, Netzlaufwerk oder Drucker.")
		}
	default:
		return protoRefusal("Bitte das Ereignis wählen.")
	}
	if x.Event != eventFormSubmitted {
		x.DocID = ""
	}
	if (x.InfraID != "" && !isUUIDString(x.InfraID)) || (x.DeptID != "" && !isUUIDString(x.DeptID)) {
		return protoRefusal("Ungültige Auswahl.")
	}
	if !h.mayTriggerBoth(r, x.DeptID, x.InfraID) {
		return protoRefusal("Für diese Regel fehlt dir das Recht in der Abteilung.")
	}
	docKind := "protocol"
	if x.Event == eventFormSubmitted {
		docKind = formDocKind
	}
	rawTargets := []byte("[]")
	if action == actionDeliver {
		rawTargets, _ = json.Marshal(targets)
	}
	args := []any{x.Name, x.Active, x.Event, action, x.Kind, x.InfraID, x.DeptID, x.Users, x.Emails, getUser(r).ID,
		string(rawTargets), x.ValidFrom, x.ValidTo, int32s(x.WDays), docKind, x.DocID}
	if x.ID == "" {
		_, err := h.db.Exec(ctx, `INSERT INTO doc_triggers (name, active, event, action, kind, infrastructure_id,
				department_id, recipient_users, recipient_emails, created_by, targets, valid_from, valid_to, weekdays,
				document_kind, document_id)
			VALUES ($1, $2, $3, $4, $5, NULLIF($6, '')::uuid, NULLIF($7, '')::uuid, $8::uuid[], $9, $10::uuid,
				$11::jsonb, NULLIF($12,'')::date, NULLIF($13,'')::date, $14::int[], $15, NULLIF($16, '')::uuid)`, args...)
		return err
	}
	tag, err := h.db.Exec(ctx, `UPDATE doc_triggers SET name = $1, active = $2, event = $3, action = $4, kind = $5,
			infrastructure_id = NULLIF($6, '')::uuid, department_id = NULLIF($7, '')::uuid, recipient_users = $8::uuid[],
			recipient_emails = $9, created_by = $10::uuid, targets = $11::jsonb, valid_from = NULLIF($12,'')::date,
			valid_to = NULLIF($13,'')::date, weekdays = $14::int[], document_kind = $15, document_id = NULLIF($16, '')::uuid,
			last_error = '' WHERE id = $17::uuid
			AND COALESCE(department_id::text, '') = $18 AND COALESCE(infrastructure_id::text, '') = $19`,
		append(args, x.ID, oldDept, oldInfra)...)
	if err == nil && tag.RowsAffected() == 0 {
		return errProtoRuleChanged
	}
	if err == nil {
		// geänderte Regeln sollen offene Ereignisse nicht durch eine alte Wartezeit aufhalten
		_, err = h.db.Exec(ctx, `UPDATE doc_events SET retry_at = NULL WHERE done_at IS NULL AND retry_at IS NOT NULL`)
	}
	return err
}

func (h *Handler) ProtocolTriggerDelete(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	err := error(protoRefusal("Dir fehlt das Recht, Trigger zu speichern."))
	if h.hasPerm(r, permFormsAdmin) {
		var dept, infra string
		if dept, infra, err = h.mayTriggerRule(r, id); err == nil {
			var tag pgconn.CommandTag
			tag, err = h.db.Exec(r.Context(), `DELETE FROM doc_triggers WHERE id = $1::uuid
				AND COALESCE(department_id::text, '') = $2 AND COALESCE(infrastructure_id::text, '') = $3`, id, dept, infra)
			if err == nil && tag.RowsAffected() == 0 {
				err = errProtoRuleChanged
			}
		}
	}
	if err != nil {
		h.protocolTriggers(w, r, protoRule{}, h.protoMessage(r, err))
		return
	}
	h.protoRulesRedirect(w, r, "trigger", "saved")
}

// typeOptions: Vorgangsarten als Haken; ohne Wahl sind alle gesetzt.
func typeOptions(lang string, all []reportType, chosen []string) []protoOption {
	some := slices.ContainsFunc(all, func(t reportType) bool { return slices.Contains(chosen, t.Key) })
	out := make([]protoOption, len(all))
	for i, t := range all {
		out[i] = protoOption{ID: t.Key, Name: tr(lang, t.Label), Selected: !some || slices.Contains(chosen, t.Key)}
	}
	return out
}
