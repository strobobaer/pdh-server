package web

// Rechtskataster, Etappe 3 (Migration 562): betriebliche Pflichten ohne Anlage – Unterweisung, Meldung,
// Gefährdungsbeurteilung, Organisation – mit eigener Frist, Zuständigen, Abteilung und Nachweisen.
//
//	GET  /rechtsquellen/betrieb                    Liste (?filter=ueberfaellig|bald|ohne|meine|beendet, ?abt=)
//	GET  /rechtsquellen/betrieb/neu?vorschrift=    anlegen
//	GET  /rechtsquellen/betrieb/{id}               Pflicht mit Nachweisen; ?bearbeiten=1
//	POST …                                         legal_company_write.go, legal_company_done.go
//
// Rechte: lesen mit legal.view oder legal.edit in der Abteilung der Pflicht oder als Zuständige(r); anlegen, ändern
// und beenden mit legal.edit überall; erledigen mit legal.edit in der Abteilung (ohne Abteilung: überall) oder als
// Zuständige(r); löschen mit legal.admin überall. Die Stammabteilung eines Administrators schneidet alles.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/assignees"
)

const (
	companyURL    = legalURL + "/betrieb"
	companyRef    = assignees.LegalDuty // record_history, record_assignees, due_shifts
	refCompanyLog = "legal_duty_log"    // Anhänge an einem Nachweis: nur über /rechtsquellen/betrieb/{id}/datei/{aid}
)

var legalCompanyKinds = []legalChoice{{"instruction", "Unterweisung"}, {"report", "Meldung oder Bericht"},
	{"risk_assessment", "Gefährdungsbeurteilung"}, {"organization", "Organisatorische Pflicht"}}

var companyResults = []legalChoice{{"done", "vollständig erledigt"}, {"partial", "teilweise erledigt"}}

// companyDuty: was nur eine betriebliche Pflicht hat.
type companyDuty struct {
	Company                      bool
	DeptID, Dept                 string // leer = ganzer Betrieb
	NeedsFile                    bool   // „vollständig erledigt“ nur mit Datei
	LastISO, DueISO, WorkDay     string // WorkDay: Arbeitstag vor der Frist (TT.MM.JJJJ)
	Ended                        bool
	EndedText, EndReason         string
	Rev                          int // Stand: Ändern, Erledigen und Beenden verlangen den gezeigten
	Assigned                     []assignees.Person
	ProofCount                   int
	Gone                         string // gesperrte Zuständige, mit Namen
	FormToken                    string // Kennung des Anlegeformulars
	SourceSeen                   bool   // die Person darf das Kataster öffnen
	CanEdit, CanDone, CanConfirm bool
}

// companyDutyCols: Spalten dazu in legalDutySelect (Alias ld, dep = Abteilung, eu = wer beendet hat).
var companyDutyCols = `, ld.scope = 'company', COALESCE(ld.department_id::text, ''), COALESCE(dep.name, ''), ld.needs_file,
	COALESCE(to_char(ld.last_done, 'YYYY-MM-DD'), ''), COALESCE(to_char(ld.next_due, 'YYYY-MM-DD'), ''),
	COALESCE((SELECT to_char(ds.set_day, 'DD.MM.YYYY') FROM due_shifts ds WHERE ds.ref_type = 'legal_duty' AND ds.ref_id = ld.id
		AND ds.planned_day = ld.next_due AND ds.set_day <> ds.planned_day), ''),
	ld.ended_at, COALESCE(TRIM(eu.first_name || ' ' || eu.last_name), ''), ld.end_reason, ld.rev, ` + assignees.JSON(assignees.LegalDuty, "ld") + `,
	(SELECT count(*) FROM legal_duty_log dl WHERE dl.duty_id = ld.id), ` + assignees.GoneNames(assignees.LegalDuty, "ld")

func (d companyDuty) AssignedNames() string {
	names := make([]string, len(d.Assigned))
	for i, p := range d.Assigned {
		names[i] = p.Name
	}
	return strings.Join(names, ", ")
}

func (d companyDuty) assignedTo(uid string) bool {
	return slices.ContainsFunc(d.Assigned, func(p assignees.Person) bool { return p.ID == uid })
}

// BasisStamp: Vorschrift und Fundstelle, wie die Seite sie zeigt. „Erledigt“ schickt ihn mit; der Nachweis hält sie fest.
func (d legalDuty) BasisStamp() string {
	return formSum(d.SourceTitle, d.Paragraph, d.SourceEdition, d.State)[:16]
}

// formSum: Prüfsumme über Angaben eines Formulars, in dieser Reihenfolge.
func formSum(parts ...any) string {
	s := sha256.New()
	for _, p := range parts {
		fmt.Fprintf(s, "%q\n", fmt.Sprint(p))
	}
	return hex.EncodeToString(s.Sum(nil))
}

func (d companyDuty) LastText() string { return isoDay(d.LastISO) }
func (d companyDuty) DueText() string  { return isoDay(d.DueISO) }

// exactTerm: Höchstfrist einer betrieblichen Pflicht – es zählt der Tag der Erledigung, weder der verlegte Termin noch das
// Monatsende verlängern sie.
func (d legalDuty) exactTerm() bool { return d.Company && d.TermMax && d.Months > 0 }

// DueState: ended, once (einmalig erledigt), open (ohne Frist – fällt sonst niemandem auf), overdue, soon, ok.
func (d legalDuty) DueState() string {
	s, _ := d.dueState()
	return s
}

func (d legalDuty) dueState() (string, int) {
	switch {
	case d.Ended:
		return "ended", 0
	case d.DueISO == "" && d.Months == 0 && d.LastISO != "":
		return "once", 0
	case d.DueISO == "":
		return "open", 0
	}
	due, err := time.Parse(dayISO, d.DueISO)
	if err != nil {
		return "open", 0
	}
	return obligationState(&due, d.Remind, listToday())
}

func (d legalDuty) DueLabel(lang string) string {
	s, days := d.dueState()
	switch s {
	case "ended":
		return tr(lang, "beendet")
	case "once":
		return tr(lang, "einmalig erledigt")
	case "open":
		return tr(lang, "ohne Frist")
	case "overdue":
		return tr(lang, "seit %d Tagen überfällig", -days)
	case "soon":
		if days == 0 {
			return tr(lang, "heute fällig")
		}
		return tr(lang, "in %d Tagen fällig", days)
	}
	return tr(lang, "im Plan")
}

func (d legalDuty) DueClass() string {
	switch d.DueState() {
	case "ended":
		return "b-gray"
	case "open", "soon":
		return "b-amber"
	case "overdue":
		return "b-red"
	}
	return "b-green"
}

// ── Sicht und Rechte ────────────────────────────────────────

// companySight: welche betrieblichen Pflichten eine Person sieht.
type companySight struct {
	uid   string
	right bool     // legal.view oder legal.edit, irgendwo
	all   bool     // … überall
	deps  []string // … sonst in diesen Abteilungen
	limit []string // Stammabteilung eines Administrators samt Freigaben; leer = keine Grenze
}

func (h *Handler) companySightFor(r *http.Request) (companySight, error) {
	u := getUser(r)
	if u == nil || u.ID == "" || h.db == nil {
		return companySight{}, nil
	}
	s := companySight{uid: u.ID, limit: h.adminHomeLimit(r)}
	var err error
	s.all, s.deps, s.right, err = h.permScopeOf(r.Context(), u, permLegalView, permLegalEdit)
	return s, err
}

// company: SQL-Bedingung „die Person sieht die betriebliche Pflicht <alias>“; Platzhalter ab $n.
func (s companySight) company(alias string, n int) (string, []any) {
	var args []any
	arg := func(v any) string { args = append(args, v); return "$" + strconv.Itoa(n+len(args)-1) }
	in := func(list []string) string {
		return `(` + alias + `.department_id IS NULL OR ` + alias + `.department_id = ANY(` + arg(list) + `::uuid[]))`
	}
	right := "FALSE"
	switch {
	case s.right && s.all:
		right = "TRUE"
	case s.right:
		right = in(s.deps)
	}
	own := "FALSE"
	if bareUUIDRe.MatchString(s.uid) {
		own = assignees.Cond(assignees.LegalDuty, alias, arg(s.uid)+"::uuid")
	}
	cond := `(` + right + ` OR ` + own + `)`
	if len(s.limit) > 0 {
		cond = `(` + cond + ` AND ` + in(s.limit) + `)`
	}
	return `(` + alias + `.scope = 'company' AND ` + cond + `)`, args
}

// duties: dasselbe samt den Pflichten für Anlagen, die mit dem Kataster lesbar sind.
func (s companySight) duties(alias string, n int) (string, []any) {
	cond, args := s.company(alias, n)
	return `(` + alias + `.scope = 'plant' OR ` + cond + `)`, args
}

// mayEditCompany: anlegen, ändern, beenden – das Recht überall wie im übrigen Kataster, die Abteilung innerhalb der
// Stammabteilung eines Administrators.
func (h *Handler) mayEditCompany(r *http.Request, dept string) bool {
	return h.companyRight(r, permLegalEdit, dept)
}

func (h *Handler) companyRight(r *http.Request, perm, dept string) bool {
	return h.hasPermEverywhere(r, perm) && (dept == "" || h.hasPermIn(r, perm, []string{dept}))
}

// mayDoneCompany: erledigen und Dateien nachreichen. d ist mit der Sicht der Person geladen: Wer zuständig ist, liegt
// damit auch in der Grenze eines Administrators.
func (h *Handler) mayDoneCompany(r *http.Request, d legalDuty) bool {
	if d.assignedTo(getUser(r).ID) {
		return true
	}
	if d.DeptID == "" {
		return h.hasPermEverywhere(r, permLegalEdit)
	}
	return h.hasPerm(r, permLegalEdit) && h.hasPermIn(r, permLegalEdit, []string{d.DeptID})
}

// companyDutyByID: die Pflicht, wenn die Person sie sehen darf; sonst pgx.ErrNoRows.
func (h *Handler) companyDutyByID(r *http.Request, id string) (legalDuty, error) {
	if !bareUUIDRe.MatchString(id) {
		return legalDuty{}, pgx.ErrNoRows
	}
	sight, err := h.companySightFor(r)
	if err != nil {
		return legalDuty{}, err
	}
	cond, args := sight.company("ld", 2)
	d, err := scanLegalDuty(h.db.QueryRow(r.Context(), legalDutySelect+` WHERE ld.id = $1::uuid AND `+cond, append([]any{id}, args...)...))
	if err != nil {
		return d, err
	}
	d.SourceSeen, d.CanEdit, d.CanDone = h.canLegalView(r), h.mayEditCompany(r, d.DeptID), h.mayDoneCompany(r, d)
	return d, nil
}

// companyDuties: alle sichtbaren betrieblichen Pflichten, die dringendsten zuerst. more ist eine zusätzliche Bedingung.
func (h *Handler) companyDuties(r *http.Request, more string) ([]legalDuty, error) {
	sight, err := h.companySightFor(r)
	if err != nil {
		return nil, err
	}
	cond, args := sight.company("ld", 1)
	rows, err := h.db.Query(r.Context(), legalDutySelect+` WHERE `+cond+more+` ORDER BY ld.ended_at IS NOT NULL, ld.next_due NULLS FIRST, ld.title, ld.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []legalDuty
	for rows.Next() {
		d, err := scanLegalDuty(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// ── Seiten ──────────────────────────────────────────────────

type companyFile struct{ ID, Name string }

// companyProof: ein Nachweis. Er bleibt, wie er war – auch wenn Pflicht, Vorschrift oder Konto sich ändern.
type companyProof struct {
	ID, DoneOn, ResultLabel, Note, By, At, Title, Basis string
	DueBefore, DueAfter                                 string
	Partial                                             bool
	Files                                               []companyFile
}

// companyDoneForm: Eingaben von „Erledigt“.
type companyDoneForm struct{ Day, Result, Note, Token string }

// LegalCompanyData: Seite „Betriebliche Pflichten“.
type LegalCompanyData struct {
	BaseData
	Message, Error            string
	Rows                      []legalDuty
	Filter, Dept              string
	Counts                    map[string]int
	Others                    bool // es gibt weitere in anderen Abteilungen
	Sel, Form                 *legalDuty
	Done                      companyDoneForm
	Proofs                    []companyProof
	History                   []legalHistoryRow
	Sources, Depts            []legalChoice
	Kinds, Bindings, Results  []legalChoice
	Users                     []UserOption
	Today                     string
	CanCreate, CanDelete, All bool
	refused                   error // Grund der Ablehnung, nennt das Feld
}

var companyFilters = []legalChoice{{"ueberfaellig", "überfällig"}, {"bald", "bald fällig"}, {"ohne", "ohne Frist"}, {"meine", "meine"}, {"beendet", "beendet"}}

func (d legalDuty) companyMatch(filter, uid string) bool {
	switch filter {
	case "ueberfaellig":
		return d.DueState() == "overdue"
	case "bald":
		return d.DueState() == "soon"
	case "ohne":
		return d.DueState() == "open"
	case "meine":
		return !d.Ended && d.assignedTo(uid)
	case "beendet":
		return d.Ended
	}
	return !d.Ended
}

// renderCompany lädt Liste, Baum und Menüband und zeigt die Seite; status 0 = 200.
func (h *Handler) renderCompany(w http.ResponseWriter, r *http.Request, d LegalCompanyData, status int) {
	d.BaseData = h.baseData(r, "legal", "Betriebliche Pflichten", "Wissen")
	d.Today, d.Kinds, d.Bindings, d.Results = listToday().Format(dayISO), legalCompanyKinds, legalBindings, companyResults
	d.CanCreate, d.All = h.hasPermEverywhere(r, permLegalEdit), h.canLegalView(r)
	if d.Error != "" {
		if d.ErrField = errField(d.refused); d.ErrField != "" {
			w.Header().Set("X-PDH-Field", d.ErrField)
		}
		setErrHead(w, d.Error) // das Formular sendet per fetch: der Grund steht in der Statusleiste
	}
	fail := func(err error, what string) {
		componentLog("rechtsquellen").Error().Err(err).Msg(what)
		if d.Error == "" {
			d.Error = tr(d.Lang, "Das Rechtskataster konnte nicht vollständig gelesen werden. Bitte später erneut versuchen.")
		}
	}
	all, err := h.companyDuties(r, "")
	if err != nil {
		fail(err, "betriebliche pflichten lesen")
	}
	uid, q := getUser(r).ID, r.URL.Query()
	d.Counts = map[string]int{}
	for _, f := range companyFilters {
		for _, x := range all {
			if x.companyMatch(f.Key, uid) {
				d.Counts[f.Key]++
			}
		}
	}
	if d.Sel == nil && d.Form == nil {
		if v := q.Get("filter"); legalLabel(companyFilters, v) != "" {
			d.Filter = v
		}
		d.Dept = q.Get("abt")
		for _, x := range all {
			if x.companyMatch(d.Filter, uid) && (d.Dept == "" || d.Dept == x.DeptID || d.Dept == "-" && x.DeptID == "") {
				d.Rows = append(d.Rows, x)
			}
		}
		if d.All {
			var n int
			if err := h.db.QueryRow(r.Context(), `SELECT count(*) FROM legal_duties WHERE scope = 'company'`).Scan(&n); err != nil {
				fail(err, "betriebliche pflichten zählen")
			}
			d.Others = err == nil && n > len(all)
		}
	}
	if d.Form != nil {
		if d.Form.ID == "" && d.Form.FormToken == "" {
			d.Form.FormToken = uuid.NewString()
		}
		if err := h.fillCompanyForm(r, &d); err != nil {
			fail(err, "formular der pflicht")
		}
	}
	if d.Sel != nil {
		d.CanDelete = d.Sel.ProofCount == 0 && h.companyRight(r, permLegalAdmin, d.Sel.DeptID)
		if d.Done == (companyDoneForm{}) {
			d.Done = companyDoneForm{Day: d.Today, Result: "done"}
		}
		if d.Done.Token == "" {
			d.Done.Token = uuid.NewString()
		}
		if d.Proofs, err = h.companyProofs(r.Context(), d.Sel.ID); err != nil {
			fail(err, "nachweise lesen")
		}
		if d.History, err = h.legalHistoryOf(r.Context(), companyRef, d.Sel.ID); err != nil {
			fail(err, "verlauf lesen")
		}
	}
	h.attachCompanyFrame(r, &d, all)
	if status != 0 && status != http.StatusOK {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(status)
	}
	h.render(w, "legal_company", d)
}

// fillCompanyForm: Auswahllisten. Abteilungen nur, für die die Person eintragen darf.
func (h *Handler) fillCompanyForm(r *http.Request, d *LegalCompanyData) error {
	rows, err := h.db.Query(r.Context(), `SELECT id::text, title FROM legal_sources ORDER BY title, id`)
	if err != nil {
		return err
	}
	if d.Sources, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (c legalChoice, err error) {
		return c, row.Scan(&c.Key, &c.Label)
	}); err != nil {
		return err
	}
	found := d.Form.DeptID == ""
	for _, x := range h.loadDepartments(r.Context()) {
		if h.mayEditCompany(r, x.ID) {
			d.Depts = append(d.Depts, legalChoice{x.ID, x.Name})
			found = found || x.ID == d.Form.DeptID
		}
	}
	if !found { // inzwischen ausgeblendet: bleibt eingetragen
		d.Depts = append(d.Depts, legalChoice{d.Form.DeptID, d.Form.Dept})
	}
	d.Users = h.assigneeOptions(r.Context())
	return nil
}

func (h *Handler) companyProofs(ctx context.Context, duty string) ([]companyProof, error) {
	rows, err := h.db.Query(ctx, `SELECT l.id::text, to_char(l.done_on, 'DD.MM.YYYY'), l.result, l.note, l.done_by_name, l.created_at, l.duty_title, l.duty_basis,
			COALESCE(to_char(l.due_before, 'DD.MM.YYYY'), ''), COALESCE(to_char(l.due_after, 'DD.MM.YYYY'), ''),
			COALESCE((SELECT array_agg(a.id::text ORDER BY a.created_at, a.id) FROM attachments a WHERE a.ref_type = 'legal_duty_log' AND a.ref_id = l.id), '{}'),
			COALESCE((SELECT array_agg(a.filename ORDER BY a.created_at, a.id) FROM attachments a WHERE a.ref_type = 'legal_duty_log' AND a.ref_id = l.id), '{}')
		FROM legal_duty_log l WHERE l.duty_id = $1::uuid ORDER BY l.done_on DESC, l.created_at DESC, l.id DESC`, duty)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (p companyProof, err error) {
		var result string
		var at time.Time
		var ids, names []string
		if err := row.Scan(&p.ID, &p.DoneOn, &result, &p.Note, &p.By, &at, &p.Title, &p.Basis, &p.DueBefore, &p.DueAfter, &ids, &names); err != nil {
			return p, err
		}
		p.ResultLabel, p.Partial, p.At = legalLabel(companyResults, result), result == "partial", at.In(workLocation).Format("02.01.2006 15:04")
		for i := range ids {
			p.Files = append(p.Files, companyFile{ids[i], names[i]})
		}
		return p, nil
	})
}

// companyGate: gezeigt wird die Seite mit einem Recht am Kataster oder wer für eine Pflicht zuständig ist.
func (h *Handler) companyGate(w http.ResponseWriter, r *http.Request) bool {
	if h.canLegalView(r) {
		return true
	}
	if own, err := h.companyDuties(r, ""); err == nil && len(own) > 0 {
		return true
	}
	http.Error(w, tr(h.requestLang(r), legalNoView), http.StatusForbidden)
	return false
}

// LegalCompanyListPage: GET /rechtsquellen/betrieb
func (h *Handler) LegalCompanyListPage(w http.ResponseWriter, r *http.Request) {
	if h.companyGate(w, r) {
		h.renderCompany(w, r, LegalCompanyData{Message: h.companyMessage(r)}, 0)
	}
}

func (h *Handler) companyMessage(r *http.Request) string {
	lang := h.requestLang(r)
	switch r.URL.Query().Get("ok") {
	case "saved":
		return tr(lang, "Gespeichert.")
	case "accepted":
		return tr(lang, "Pflicht übernommen. Bitte Frist und Zuständige eintragen.")
	case "deleted":
		return tr(lang, "Gelöscht.")
	case "done":
		return tr(lang, "Nachweis gespeichert.")
	case "done-kept":
		return tr(lang, "Nachweis gespeichert. Die Frist bleibt stehen: Vom Tag der Erledigung aus gerechnet läge sie früher.")
	case "file":
		return tr(lang, "Datei gespeichert.")
	}
	return ""
}

// LegalCompanyNewPage: GET /rechtsquellen/betrieb/neu
func (h *Handler) LegalCompanyNewPage(w http.ResponseWriter, r *http.Request) {
	if !h.mayEditCompany(r, "") {
		http.Error(w, tr(h.requestLang(r), legalNoEdit), http.StatusForbidden)
		return
	}
	d := legalDuty{Binding: legalRequired, Kind: "instruction", Months: 12, Remind: 30}
	d.Company, d.NeedsFile = true, true
	if id := r.URL.Query().Get("vorschrift"); bareUUIDRe.MatchString(id) {
		d.SourceID = id
	}
	h.renderCompany(w, r, LegalCompanyData{Form: &d}, 0)
}

// companyTarget: die Pflicht aus der Adresse; false = schon beantwortet. Fremdes und Unbekanntes ist beides 404.
func (h *Handler) companyTarget(w http.ResponseWriter, r *http.Request) (legalDuty, bool) {
	d, err := h.companyDutyByID(r, chi.URLParam(r, "id"))
	if errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, tr(h.requestLang(r), "Diese Pflicht gibt es nicht oder du darfst sie nicht sehen."), http.StatusNotFound)
		return d, false
	}
	if err != nil {
		componentLog("rechtsquellen").Error().Err(err).Msg("betriebliche pflicht lesen")
		http.Error(w, tr(h.requestLang(r), "Die Rechtsquellen konnten nicht gelesen werden. Bitte später erneut versuchen."), http.StatusInternalServerError)
		return d, false
	}
	return d, true
}

// LegalCompanyPage: GET /rechtsquellen/betrieb/{id}
func (h *Handler) LegalCompanyPage(w http.ResponseWriter, r *http.Request) {
	d, ok := h.companyTarget(w, r)
	if !ok {
		return
	}
	v := LegalCompanyData{Sel: &d, Message: h.companyMessage(r)}
	if r.URL.Query().Get("bearbeiten") == "1" && d.CanEdit && !d.Ended {
		v.Sel, v.Form = nil, &d
	}
	h.renderCompany(w, r, v, 0)
}

// attachCompanyFrame: Baum (ganzer Betrieb, dann je Abteilung) und Menüband.
func (h *Handler) attachCompanyFrame(r *http.Request, d *LegalCompanyData, all []legalDuty) {
	b := &d.BaseData
	l := func(s string) string { return tr(b.Lang, s) }
	edit := areaAct(b.Lang, d.CanCreate, "Rechtskataster: anlegen und bearbeiten")
	neu := areaGate(b.Lang, ribbonItem{Key: "company-new", Label: l("Neue betriebliche Pflicht"), Icon: "ti-plus", Href: companyURL + "/neu", Primary: true}, edit)
	items := []ribbonItem{neu}
	if d.Sel != nil {
		done := ribbonItem{Key: "company-done", Label: l("Erledigt"), Icon: "ti-check", Href: companyURL + "/" + d.Sel.ID + "#erledigen"}
		change := ribbonItem{Key: "company-edit", Label: l("Bearbeiten"), Icon: "ti-edit", Href: companyURL + "/" + d.Sel.ID + "?bearbeiten=1"}
		if d.Sel.Ended {
			done.Href, done.Why = "", l("Diese Pflicht ist beendet.")
			change.Href, change.Why = "", done.Why
		} else {
			if !d.Sel.CanDone {
				done.Href, done.Why = "", l("Erledigen dürfen die Zuständigen und wer das Rechtskataster in dieser Abteilung bearbeitet.")
			}
			change = areaGate(b.Lang, change, areaAct(b.Lang, d.Sel.CanEdit, "Rechtskataster: anlegen und bearbeiten"))
		}
		items = append(items, done, change)
	}
	if d.All {
		back := ribbonItem{Key: "legal-back", Label: l("Rechtskataster"), Icon: "ti-scale", Href: legalURL}
		if x := d.Sel; x != nil {
			back.Label, back.Href = l("Zur Vorschrift"), legalURL+"?id="+x.SourceID
		}
		items = append(items, back)
	}
	f := &areaFrame{Key: "legal", Acts: pageActs{Band: []ribbonGroup{{Label: l("Kataster"), Items: items}}, Start: []ribbonItem{neu}}}
	if areaTreeWanted(r, b) {
		groups := []areaGroup{{ID: "-", Name: l("Ganzer Betrieb"), Icon: "ti-building", URL: companyURL + "?abt=-"}}
		at := map[string]int{"": 0}
		sorted := slices.Clone(all)
		slices.SortStableFunc(sorted, func(a, b legalDuty) int { return strings.Compare(strings.ToLower(a.Dept), strings.ToLower(b.Dept)) })
		for _, x := range sorted {
			if x.Ended && (d.Sel == nil || d.Sel.ID != x.ID) {
				continue
			}
			i, ok := at[x.DeptID]
			if !ok {
				i = len(groups)
				at[x.DeptID] = i
				groups = append(groups, areaGroup{ID: x.DeptID, Name: x.Dept, Icon: "ti-sitemap", URL: companyURL + "?abt=" + url.QueryEscape(x.DeptID)})
			}
			leaf := treeLeaf{ID: x.ID, Title: x.Title, URL: companyURL + "/" + x.ID, Direct: true, Note: x.DueText()}
			switch x.DueState() {
			case "overdue":
				leaf.StatusLabel, leaf.StatusTone, leaf.Overdue = l("überfällig"), "err", true
			case "soon":
				leaf.StatusLabel, leaf.StatusTone = l("bald fällig"), "warn"
			case "open":
				leaf.StatusLabel, leaf.StatusTone = l("ohne Frist"), "warn"
			case "ended":
				leaf.StatusLabel, leaf.StatusTone = l("beendet"), "muted"
			}
			groups[i].Leaves = append(groups[i].Leaves, leaf)
		}
		sel, view := "", "tree"
		if d.Sel != nil {
			sel = d.Sel.ID
		} else if d.Form != nil {
			sel = d.Form.ID
		}
		if d.Sel != nil || d.Form != nil {
			view = "detail"
		} else if len(r.URL.Query()) > 0 {
			view = "list"
		}
		v := buildAreaTree(areaTreeInput{Groups: groups, SelNode: d.Dept, SelLeaf: sel})
		areaTreeHead(&v, "legal-company", companyURL, l("Betriebliche Pflichten"), l("Alle betrieblichen Pflichten"), "ti-building", companyURL+"?liste=1", view)
		v.BackURL = companyURL
		f.Tree = &v
	}
	attachAreaFrame(b, f)
}

// companyDue: Bedingung „fällig, bald fällig oder ohne Frist“ für Übersichten (Ortstag; companyMatch rechnet ebenso).
func companyDue() string {
	return ` AND ld.ended_at IS NULL AND (ld.next_due - ld.remind_days <= '` + listToday().Format(dayISO) + `'::date
		OR (ld.next_due IS NULL AND NOT (COALESCE(ld.interval_months, -1) = 0 AND ld.last_done IS NOT NULL)))`
}

// dueListItem: Zeile einer Übersicht mit ihrer Frist (JJJJ-MM-TT, leer = ohne).
type dueListItem struct {
	listItem
	Due string
}

// mergeDue mischt Zeilen nach Frist, ohne Frist zuletzt.
func mergeDue(lists ...[]dueListItem) []listItem {
	all := slices.Concat(lists...)
	slices.SortStableFunc(all, func(a, b dueListItem) int {
		if (a.Due == "") != (b.Due == "") {
			return strings.Compare(b.Due, a.Due)
		}
		return strings.Compare(a.Due, b.Due)
	})
	out := make([]listItem, len(all))
	for i, it := range all {
		out[i] = it.listItem
	}
	return out
}

// companyDueItems: Zeilen für die Übersichten.
func (h *Handler) companyDueItems(r *http.Request, lang string) ([]dueListItem, error) {
	rows, err := h.companyDuties(r, companyDue())
	if err != nil {
		return nil, err
	}
	var out []dueListItem
	for _, d := range rows {
		it := listItem{Icon: "ti-building", Title: d.Title, Sub: joinSub(d.Dept, d.Responsible), URL: companyURL + "/" + d.ID, Badge: d.DueText(), BadgeClass: d.DueClass()}
		if d.DueISO == "" {
			it.Badge = tr(lang, "ohne Frist")
		}
		out = append(out, dueListItem{it, d.DueISO})
	}
	return out, nil
}

// loadListLegalCompany: Widget „Betriebliche Pflichten“ – auch für Zuständige ohne Recht am Kataster.
func loadListLegalCompany(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	r, err := h.areaRequest(ctx, uid, "")
	if r == nil || err != nil {
		return []listItem(nil), err
	}
	rows, err := h.companyDueItems(r, ctxLang(ctx))
	out := mergeDue(rows)
	return out[:min(len(out), widgetRows)], err
}
