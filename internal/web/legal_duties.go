package web

// Rechtskataster, Etappe 2 (Migration 561): Pflichten je Vorschrift und mitgelieferte Vorschläge dafür.
//
//	POST /rechtsquellen/pflicht[/{id}]              anlegen bzw. ändern (legal.edit überall)
//	POST /rechtsquellen/pflicht/{id}/bestaetigen    „Vorschrift geändert“ geprüft (stand = gezeigter Stand)
//	POST /rechtsquellen/pflicht/{id}/delete         endgültig löschen (legal.admin)
//	POST /rechtsquellen/pflichtvorschlag/uebernehmen | verwerfen   (vorschlag, fassung)
//
// Eine Pflicht beschreibt nur, was verlangt ist. Fristen stehen an den Prüfpflichten der Anlagen
// (infra_obligations.legal_duty_id); an ihnen ändert hier nichts etwas.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

var legalDutyKinds = []legalChoice{{"inspection", "Prüfpflicht"}, {"replacement", "Wechselfrist"},
	{"risk_assessment", "Gefährdungsbeurteilung"}, {"acceptance", "Abnahme"}}

var legalBindings = []legalChoice{{legalRequired, "vorgeschrieben"}, {legalGuide, "Richtwert, vom Betrieb festgelegt"}}

// legalStateSQL: Stand der Vorschrift s, auf den sich eine Bestätigung bezieht – Ausgabe und Ersatz.
const legalStateSQL = `(s.edition || COALESCE(' → ' || s.replaced_by::text, ''))`

// legalDutyChangedSQL: „Vorschrift geändert – bitte prüfen“ für die Pflicht ld zur Vorschrift s.
const legalDutyChangedSQL = `(ld.confirmed_state <> ` + legalStateSQL + ` OR EXISTS (SELECT 1 FROM legal_proposals lp
	WHERE lp.source_id = s.id AND lp.status = 'open' AND lp.kind IN ('change', 'replaced')))`

type legalDuty struct {
	ID, SourceID, SourceTitle, Key          string
	Title, Paragraph, Link, Description     string
	Binding, Kind                           string
	Months, Remind                          int  // Months: legalOpenTerm = Frist legt der Betrieb fest
	TermMax, MonthEnd                       bool // TermMax: Höchstfrist, „spätestens alle …“
	Inspector, Proof                        string
	ResponsibleID, Responsible              string
	ResponsibleGone                         bool   // Person nicht mehr aktiv
	State, ConfirmedText                    string // Stand der Vorschrift jetzt; „bestätigt am … von …“
	Changed, OpenProposal                   bool
	Linked                                  []obligationView // Prüfpflichten, die die Person sehen darf
	Others                                  bool             // weitere in anderen Abteilungen
	SourceEdition, SourceApplies, SourceCit string
	SourceReplaced                          bool
	MonthsRaw, RemindRaw                    string // Eingabe im Formular, auch wenn sie keine gültige Zahl ist
	companyDuty                                    // nur betriebliche Pflichten (legal_company.go)
	Entered                                 bool   // aus dem Formular: Geleertes bleibt leer
}

func (d legalDuty) BindingLabel() string { return legalLabel(legalBindings, d.Binding) }
func (d legalDuty) KindLabel() string    { return legalDutyKindLabel(d.Kind) }

func legalDutyKindLabel(kind string) string {
	if s := legalLabel(legalDutyKinds, kind); s != "" {
		return s
	}
	return legalLabel(legalCompanyKinds, kind)
}

// Usable: auf Anlagen anwendbar – die Vorschrift gilt (oder ist noch nicht bewertet) und ist nicht ersetzt.
func (d legalDuty) Usable() bool { return !d.Company && d.SourceApplies != "no" && !d.SourceReplaced }

// MonthsText: Wert des Formularfelds.
func (d legalDuty) MonthsText() string {
	if d.Entered {
		return d.MonthsRaw
	}
	if d.Months < 0 {
		return ""
	}
	return strconv.Itoa(d.Months)
}

// Stamp: Stand der Pflicht, den die Vorschau zeigt. „Bestätigen und anlegen“ schickt ihn mit.
func (d legalDuty) Stamp() string {
	return legalDutyStamp(d.Kind, d.Title, d.Paragraph, d.Months, d.TermMax, d.MonthEnd)
}

func legalDutyStamp(kind, title, paragraph string, months int, termMax, monthEnd bool) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%q %q %q %d %t %t", kind, title, paragraph, months, termMax, monthEnd))
	return hex.EncodeToString(sum[:8])
}

func (d legalDuty) RemindText() string {
	if d.Entered {
		return d.RemindRaw
	}
	return strconv.Itoa(d.Remind)
}

func legalTermText(lang string, months int, latest, monthEnd bool) string {
	switch {
	case months < 0:
		return tr(lang, "Frist legt der Betrieb fest")
	case months == 0:
		return tr(lang, "einmalig")
	}
	s := tr(lang, "alle %d Monate", months)
	if latest {
		s = tr(lang, "spätestens alle %d Monate", months)
	}
	if monthEnd {
		s += " · " + tr(lang, "zum Monatsende")
	}
	return s
}

func (d legalDuty) TermText(lang string) string {
	return legalTermText(lang, d.Months, d.TermMax, d.MonthEnd && !d.exactTerm())
}

// NextDue: früheste Frist der sichtbaren Prüfpflichten, bei einer betrieblichen Pflicht ihre eigene (TT.MM.JJJJ).
func (d legalDuty) NextDue() string {
	first := d.DueISO
	for _, o := range d.Linked {
		if o.NextDueISO != "" && (first == "" || o.NextDueISO < first) {
			first = o.NextDueISO
		}
	}
	return isoDay(first)
}

var legalDutySelect = `SELECT ld.id::text, ld.source_id::text, s.title, COALESCE(ld.key, ''), ld.title, ld.paragraph, ld.link, ld.description,
	ld.binding, ld.kind, COALESCE(ld.interval_months, -1), ld.remind_days, ld.month_end, ld.inspector, ld.proof,
	COALESCE(ld.responsible_id::text, ''), COALESCE(TRIM(u.first_name || ' ' || u.last_name), ''),
	` + legalStateSQL + `, ` + legalDutyChangedSQL + `,
	EXISTS (SELECT 1 FROM legal_proposals lp WHERE lp.source_id = s.id AND lp.status = 'open' AND lp.kind IN ('change', 'replaced')),
	ld.confirmed_at, COALESCE(TRIM(c.first_name || ' ' || c.last_name), ''), s.edition, s.applies, s.citation, s.replaced_by IS NOT NULL, ld.term_max, COALESCE(NOT u.active, FALSE)` + companyDutyCols + `
	FROM legal_duties ld JOIN legal_sources s ON s.id = ld.source_id
	LEFT JOIN users u ON u.id = ld.responsible_id LEFT JOIN users c ON c.id = ld.confirmed_by
	LEFT JOIN departments dep ON dep.id = ld.department_id LEFT JOIN users eu ON eu.id = ld.ended_by`

func scanLegalDuty(row pgx.Row) (d legalDuty, err error) {
	var at time.Time
	var by string
	var ended *time.Time
	err = row.Scan(&d.ID, &d.SourceID, &d.SourceTitle, &d.Key, &d.Title, &d.Paragraph, &d.Link, &d.Description,
		&d.Binding, &d.Kind, &d.Months, &d.Remind, &d.MonthEnd, &d.Inspector, &d.Proof, &d.ResponsibleID, &d.Responsible,
		&d.State, &d.Changed, &d.OpenProposal, &at, &by, &d.SourceEdition, &d.SourceApplies, &d.SourceCit, &d.SourceReplaced, &d.TermMax, &d.ResponsibleGone,
		&d.Company, &d.DeptID, &d.Dept, &d.NeedsFile, &d.LastISO, &d.DueISO, &d.WorkDay, &ended, &d.EndedText, &d.EndReason, &d.Rev, &d.Assigned, &d.ProofCount, &d.Gone)
	if ended != nil {
		d.Ended, d.EndedText = true, joinSub(legalDate(*ended), d.EndedText)
	}
	if d.Company {
		d.Responsible, d.ResponsibleGone = d.AssignedNames(), d.Gone != ""
		d.Changed = d.Changed && !d.Ended // eine beendete Pflicht prüft niemand mehr
	}
	d.ConfirmedText = legalDate(at)
	if by != "" {
		d.ConfirmedText += " · " + by
	}
	return d, err
}

// legalDutyByID: eine Pflicht für Anlagen; betriebliche lädt companyDutyByID mit der Sicht der Person.
func (h *Handler) legalDutyByID(ctx context.Context, id string) (legalDuty, error) {
	if !bareUUIDRe.MatchString(id) {
		return legalDuty{}, pgx.ErrNoRows
	}
	return scanLegalDuty(h.db.QueryRow(ctx, legalDutySelect+` WHERE ld.id = $1::uuid AND ld.scope = 'plant'`, id))
}

// legalDutiesOf: Pflichten der Vorschriften samt den Prüfpflichten, die die Person sehen darf; betriebliche nur in ihrer Sicht.
func (h *Handler) legalDutiesOf(r *http.Request, _ string, sources []string) ([]legalDuty, error) {
	if len(sources) == 0 {
		return nil, nil
	}
	ctx := r.Context()
	sight, err := h.companySightFor(r)
	if err != nil {
		return nil, err
	}
	cond, sargs := sight.duties("ld", 2)
	rows, err := h.db.Query(ctx, legalDutySelect+` WHERE ld.source_id = ANY($1::uuid[]) AND `+cond+` ORDER BY s.title, ld.title, ld.id`, append([]any{sources}, sargs...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []legalDuty
	at := map[string]int{}
	var ids []string
	for rows.Next() {
		d, err := scanLegalDuty(rows)
		if err != nil {
			return nil, err
		}
		at[d.ID] = len(out)
		ids = append(ids, d.ID)
		out = append(out, d)
	}
	if err := rows.Err(); err != nil || len(out) == 0 {
		return out, err
	}
	total := map[string]int{}
	counts, err := h.db.Query(ctx, `SELECT o.legal_duty_id::text, count(*) FROM infra_obligations o JOIN infrastructure i ON i.id = o.infrastructure_id
		WHERE o.legal_duty_id = ANY($1::uuid[]) AND i.active AND `+obligationNotSuperseded("o")+` GROUP BY 1`, ids)
	if err != nil {
		return nil, err
	}
	defer counts.Close()
	for counts.Next() {
		var id string
		var n int
		if err := counts.Scan(&id, &n); err != nil {
			return nil, err
		}
		total[id] = n
	}
	if err := counts.Err(); err != nil {
		return nil, err
	}
	if cond, args, ok := h.obligationSight(r, "o", 1); ok && len(total) > 0 {
		for _, o := range h.scanObligations(ctx, `o.legal_duty_id = ANY($1::uuid[]) AND i.active AND `+obligationNotSuperseded("o")+` AND `+cond,
			append([]any{ids}, args...)...) {
			if i, ok := at[o.DutyID]; ok {
				out[i].Linked = append(out[i].Linked, o)
			}
		}
	}
	for i := range out {
		out[i].Others = total[out[i].ID] > len(out[i].Linked)
	}
	return out, nil
}

// parseLegalDuty liest das Formular; die Eingaben stehen auch bei einem Fehler im Ergebnis.
func parseLegalDuty(v url.Values) (legalDuty, error) { return parseLegalDutyAs(v, legalDutyKinds) }

func parseLegalDutyAs(v url.Values, kinds []legalChoice) (legalDuty, error) {
	get := func(k string) string { return strings.TrimSpace(v.Get(k)) }
	d := legalDuty{SourceID: get("source_id"), Title: get("title"), Paragraph: get("paragraph"), Link: get("link"), Description: get("description"),
		Binding: get("binding"), Kind: get("kind"), Months: legalOpenTerm, TermMax: get("term_max") != "", MonthEnd: get("month_end") != "", Inspector: get("inspector"),
		Proof: get("proof"), ResponsibleID: get("responsible_id"), Remind: 30, MonthsRaw: get("interval_months"), RemindRaw: get("remind_days"), Entered: true}
	months, merr := strconv.Atoi(d.MonthsRaw)
	if merr == nil {
		d.Months = months
	}
	remind, rerr := strconv.Atoi(d.RemindRaw)
	if rerr == nil {
		d.Remind = remind
	}
	long := func(s string, n int) bool { return len([]rune(s)) > n }
	switch {
	case long(d.Paragraph, 200) || long(d.Description, 2000) || long(d.Inspector, 200) || long(d.Proof, 300):
		return d, uiError("Ein Text ist zu lang. Bitte kürzen.")
	case !bareUUIDRe.MatchString(d.SourceID):
		return d, inField("source_id", uiError("Bitte eine Vorschrift wählen."))
	case d.Title == "" || len([]rune(d.Title)) > 200:
		return d, inField("title", uiError("Bitte angeben, was zu tun ist (höchstens 200 Zeichen)."))
	case d.Paragraph == "":
		return d, inField("paragraph", uiError("Bitte den Paragrafen oder Abschnitt angeben."))
	case d.Link != "" && !legalLink(d.Link, "http", "https"):
		return d, inField("link", uiError("Der Link muss mit https:// oder http:// beginnen."))
	case legalLabel(legalBindings, d.Binding) == "":
		return d, inField("binding", uiError("Bitte wählen, ob die Pflicht vorgeschrieben oder ein Richtwert ist."))
	case legalLabel(kinds, d.Kind) == "":
		return d, inField("kind", uiError("Bitte eine Art wählen."))
	case d.ResponsibleID != "" && !bareUUIDRe.MatchString(d.ResponsibleID):
		return d, inField("responsible_id", uiError("Bitte eine Person aus der Liste wählen."))
	case d.MonthsRaw != "" && (merr != nil || months < 0 || months > 240):
		return d, inField("interval_months", uiError("Der Turnus ist eine Zahl von 0 bis 240 Monaten (0 = einmalig)."))
	case d.RemindRaw != "" && (rerr != nil || remind < 0 || remind > 365):
		return d, inField("remind_days", uiError("Die Erinnerung ist eine Zahl von 0 bis 365 Tagen."))
	}
	return d, nil
}

func (d legalDuty) monthsArg() any {
	if d.Months < 0 {
		return nil
	}
	return d.Months
}

// LegalDutySaveWeb: POST /rechtsquellen/pflicht[/{id}]
func (h *Handler) LegalDutySaveWeb(w http.ResponseWriter, r *http.Request) {
	id, ok := h.legalWriteID(w, r, permLegalEdit)
	if !ok {
		return
	}
	lang, uid := h.requestLang(r), getUser(r).ID
	d, err := parseLegalDuty(r.PostForm)
	if err != nil {
		d.ID = id
		h.renderLegalPage(w, r, legalView{sel: d.SourceID, duty: &d, status: http.StatusBadRequest, err: tr(lang, err.Error()), field: errField(err)})
		return
	}
	err = pgx.BeginFunc(r.Context(), h.db, func(tx pgx.Tx) error {
		ctx := r.Context()
		// Vorschrift sperren: Der bestätigte Stand gehört zu dem, was gerade gilt.
		var state string
		if err := tx.QueryRow(ctx, `SELECT `+legalStateSQL+` FROM legal_sources s WHERE s.id = $1::uuid FOR UPDATE`, d.SourceID).Scan(&state); err != nil {
			return legalGone(err)
		}
		args := []any{d.SourceID, d.Title, d.Paragraph, d.Link, d.Description, d.Binding, d.Kind, d.monthsArg(), d.Remind, d.MonthEnd,
			d.Inspector, d.Proof, d.ResponsibleID, state, uid, d.TermMax && d.Months > 0}
		msg := "Pflicht angelegt: " + d.Title
		if id == "" {
			err = tx.QueryRow(ctx, `INSERT INTO legal_duties (source_id, title, paragraph, link, description, binding, kind, interval_months, remind_days,
					month_end, inspector, proof, responsible_id, confirmed_state, confirmed_by, created_by, term_max)
				VALUES ($1::uuid, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, NULLIF($13, '')::uuid, $14, NULLIF($15, '')::uuid, NULLIF($15, '')::uuid, $16)
				RETURNING id::text`, args...).Scan(&d.ID)
		} else {
			// Ändern bestätigt keinen neuen Stand; nur der Wechsel zu einer anderen Vorschrift tut das.
			msg = "Pflicht geändert: " + d.Title
			err = tx.QueryRow(ctx, `UPDATE legal_duties SET title = $2, paragraph = $3, link = $4, description = $5, binding = $6, kind = $7,
					interval_months = $8, remind_days = $9, month_end = $10, inspector = $11, proof = $12, responsible_id = NULLIF($13, '')::uuid,
					confirmed_state = CASE WHEN source_id = $1::uuid THEN confirmed_state ELSE $14 END,
					confirmed_by = CASE WHEN source_id = $1::uuid THEN confirmed_by ELSE NULLIF($15, '')::uuid END,
					confirmed_at = CASE WHEN source_id = $1::uuid THEN confirmed_at ELSE now() END,
					source_id = $1::uuid, term_max = $16, updated_at = now()
				WHERE id = $17::uuid AND scope = 'plant' RETURNING id::text`, append(args, id)...).Scan(&d.ID)
		}
		if err != nil {
			return legalGone(err)
		}
		return writeHistory(ctx, tx, legalRefType, d.SourceID, "duty", "Pflicht", "", legalTermText("de", d.Months, d.TermMax, d.MonthEnd), msg, uid)
	})
	if err != nil {
		d.ID = id
		h.renderLegalPage(w, r, legalView{sel: d.SourceID, duty: &d, status: http.StatusConflict, err: tr(lang, plainErr(err)), field: errField(err)})
		return
	}
	http.Redirect(w, r, legalURL+"?id="+d.SourceID+"&ok=saved#pflicht-"+d.ID, http.StatusSeeOther)
}

// LegalDutyConfirmWeb: POST /rechtsquellen/pflicht/{id}/bestaetigen – die Pflicht passt noch zum Stand, der auf der
// Seite stand. Erst nach der Entscheidung über den Vorschlag zur Vorschrift.
func (h *Handler) LegalDutyConfirmWeb(w http.ResponseWriter, r *http.Request) {
	id, ok := h.legalWriteID(w, r, permLegalEdit)
	if !ok {
		return
	}
	source, err := h.legalConfirmDuty(r, id, "plant", "", 0)
	if err != nil {
		h.renderLegalPage(w, r, legalView{sel: source, status: http.StatusConflict, err: tr(h.requestLang(r), plainErr(err)), field: errField(err)})
		return
	}
	http.Redirect(w, r, legalURL+"?id="+source+"&ok=saved#pflicht-"+id, http.StatusSeeOther)
}

// legalConfirmDuty bestätigt eine Pflicht der Art scope; dept = die Abteilung, für die das Recht geprüft ist. Bei einer
// betrieblichen Pflicht muss sie noch laufen und auf dem gezeigten Stand rev sein.
func (h *Handler) legalConfirmDuty(r *http.Request, id, scope, dept string, rev int) (source string, err error) {
	uid := getUser(r).ID
	err = pgx.BeginFunc(r.Context(), h.db, func(tx pgx.Tx) error {
		ctx := r.Context()
		var title, state, edition string
		if err := tx.QueryRow(ctx, `SELECT s.id::text FROM legal_sources s JOIN legal_duties ld ON ld.source_id = s.id WHERE ld.id = $1::uuid AND ld.scope = $2 FOR UPDATE OF s`, id, scope).
			Scan(&source); err != nil {
			return legalGone(err)
		}
		var open, ended bool
		var now int
		if err := tx.QueryRow(ctx, `SELECT ld.rev, ld.ended_at IS NOT NULL, ld.title, `+legalStateSQL+`, s.edition, EXISTS (SELECT 1 FROM legal_proposals lp WHERE lp.source_id = s.id
				AND lp.status = 'open' AND lp.kind IN ('change', 'replaced'))
			FROM legal_duties ld JOIN legal_sources s ON s.id = ld.source_id WHERE ld.id = $1::uuid AND s.id = $2::uuid
				AND ld.scope = $3 AND COALESCE(ld.department_id::text, '') = $4 FOR UPDATE OF ld`, id, source, scope, dept).
			Scan(&now, &ended, &title, &state, &edition, &open); err != nil {
			return legalGone(err)
		}
		switch {
		case scope == "company" && now != rev:
			return errLegalDutyChanged
		case ended:
			return errCompanyEnded
		case open:
			return uiError("Bitte zuerst über den Vorschlag zur Vorschrift entscheiden.")
		case r.PostFormValue("stand") != state:
			return uiError("Die Vorschrift wurde inzwischen geändert. Bitte den neuen Stand prüfen und noch einmal bestätigen.")
		}
		if _, err := tx.Exec(ctx, `UPDATE legal_duties SET confirmed_state = $2, confirmed_by = NULLIF($3, '')::uuid, confirmed_at = now(),
				rev = rev + CASE WHEN scope = 'company' THEN 1 ELSE 0 END WHERE id = $1::uuid`, id, state, uid); err != nil {
			return err
		}
		if scope == "company" { // der Verlauf der Vorschrift ist für alle lesbar: der Titel steht nur an der Pflicht
			return writeHistory(ctx, tx, companyRef, id, "confirmed", "Stand", "", edition, "Nach Änderung der Vorschrift geprüft", uid)
		}
		return writeHistory(ctx, tx, legalRefType, source, "duty_confirmed", "Stand", "", edition, "Pflicht nach Änderung geprüft: "+title, uid)
	})
	return source, err
}

// LegalDutyDeleteWeb: POST /rechtsquellen/pflicht/{id}/delete – die Prüfpflichten an den Anlagen bleiben.
func (h *Handler) LegalDutyDeleteWeb(w http.ResponseWriter, r *http.Request) {
	id, ok := h.legalWriteID(w, r, permLegalAdmin)
	if !ok {
		return
	}
	source, title := "", ""
	err := pgx.BeginFunc(r.Context(), h.db, func(tx pgx.Tx) error {
		if err := tx.QueryRow(r.Context(), `DELETE FROM legal_duties WHERE id = $1::uuid AND scope = 'plant' RETURNING source_id::text, title`, id).Scan(&source, &title); err != nil {
			return legalGone(err)
		}
		return writeHistory(r.Context(), tx, legalRefType, source, "duty_deleted", "Pflicht", "", "", "Pflicht gelöscht: "+title, getUser(r).ID)
	})
	if err != nil {
		h.renderLegalPage(w, r, legalView{status: http.StatusConflict, err: tr(h.requestLang(r), plainErr(err))})
		return
	}
	http.Redirect(w, r, legalURL+"?id="+source+"&ok=deleted", http.StatusSeeOther)
}

// ── Mitgelieferte Vorschläge ────────────────────────────────

// legalDutySuggestion: offener Vorschlag zu einer eingetragenen Vorschrift.
type legalDutySuggestion struct {
	legalDutyShipped
	Version      string
	Stand, Read  string // Stand der Vorschrift, aus der der Vorschlag stammt, und Abrufdatum
	OtherEdition bool   // die eigene Vorschrift hat einen anderen Stand
}

func (s legalDutySuggestion) BindingLabel() string { return legalLabel(legalBindings, s.Binding) }
func (s legalDutySuggestion) KindLabel() string    { return legalDutyKindLabel(s.Kind) }
func (s legalDutySuggestion) TermText(lang string) string {
	return legalTermText(lang, s.Months, s.Max, s.MonthEnd)
}

func (h *Handler) legalDutyEntries() []legalDutyShipped {
	if h.legalDutyShippedList != nil {
		return h.legalDutyShippedList
	}
	return legalDutyCatalog
}

// legalSuggestionsFor: offene Vorschläge zu einer Vorschrift – nicht, wenn sie ersetzt ist oder nicht gilt.
func (h *Handler) legalSuggestionsFor(ctx context.Context, s legalSource) ([]legalDutySuggestion, error) {
	if s.Key == "" || s.Applies == "no" || s.ReplacedBy != "" {
		return nil, nil
	}
	decided, err := h.legalDecidedDuties(ctx)
	if err != nil {
		return nil, err
	}
	var out []legalDutySuggestion
	for _, e := range h.legalDutyEntries() {
		if e.Source != s.Key || decided[e.Key] {
			continue
		}
		stand, read := h.legalShippedState(e)
		out = append(out, legalDutySuggestion{legalDutyShipped: e, Version: e.version(), Stand: stand, Read: isoDay(read), OtherEdition: stand != s.Edition})
	}
	return out, nil
}

// legalShippedState: Stand der Vorschrift, aus der ein Vorschlag stammt, und Tag, an dem der Text gelesen wurde (leer = nicht).
func (h *Handler) legalShippedState(e legalDutyShipped) (stand, read string) {
	for _, s := range h.legalEntries() {
		if s.Key == e.Source {
			stand = s.Edition
		}
	}
	if strings.HasPrefix(e.Link, legalGII) { // alles andere hat das PDH nicht gelesen (legalUnread)
		read = legalDutyRead
	}
	return stand, read
}

func (h *Handler) legalDecidedDuties(ctx context.Context) (map[string]bool, error) {
	rows, err := h.db.Query(ctx, `SELECT key FROM legal_duty_shipped`)
	if err != nil {
		return nil, err
	}
	keys, err := pgx.CollectRows(rows, pgx.RowTo[string])
	out := make(map[string]bool, len(keys))
	for _, k := range keys {
		out[k] = true
	}
	return out, err
}

// legalSuggestionCounts: offene Vorschläge je Vorschrift (Kennung).
func (h *Handler) legalSuggestionCounts(ctx context.Context, sources []legalSource) (map[string]int, error) {
	decided, err := h.legalDecidedDuties(ctx)
	if err != nil {
		return nil, err
	}
	perKey := map[string]int{}
	for _, e := range h.legalDutyEntries() {
		if !decided[e.Key] {
			perKey[e.Source]++
		}
	}
	out := map[string]int{}
	for _, s := range sources {
		if s.Key != "" && s.Applies != "no" && s.ReplacedBy == "" {
			out[s.ID] = perKey[s.Key]
		}
	}
	return out, nil
}

// legalSuggestionWeb übernimmt oder verwirft genau einen Vorschlag; Doppelklick und zweite Person ändern nichts mehr.
func (h *Handler) legalSuggestionWeb(w http.ResponseWriter, r *http.Request, accept bool) {
	if _, ok := h.legalWriteID(w, r, permLegalEdit); !ok {
		return
	}
	lang, uid := h.requestLang(r), getUser(r).ID
	source, duty, company := "", "", false
	err := pgx.BeginFunc(r.Context(), h.db, func(tx pgx.Tx) error {
		ctx := r.Context()
		var e legalDutyShipped
		for _, x := range h.legalDutyEntries() {
			if x.Key == r.PostFormValue("vorschlag") {
				e = x
			}
		}
		if e.Key == "" {
			return errLegalDecided
		}
		var applies string
		var replaced bool
		if err := tx.QueryRow(ctx, `SELECT id::text, applies, replaced_by IS NOT NULL FROM legal_sources WHERE key = $1 FOR UPDATE`, e.Source).
			Scan(&source, &applies, &replaced); err != nil {
			return legalGone(err)
		}
		if e.version() != r.PostFormValue("fassung") {
			return uiError("Der Vorschlag wurde mit einem Update geändert. Bitte noch einmal ansehen und dann entscheiden.")
		}
		if accept && (applies == "no" || replaced) {
			return errLegalNotForUs
		}
		status, verb := "rejected", "Vorschlag verworfen: "
		if accept {
			status, verb = "accepted", "Vorschlag übernommen: "
		}
		tag, err := tx.Exec(ctx, `INSERT INTO legal_duty_shipped (key, status, decided_by) VALUES ($1, $2, NULLIF($3, '')::uuid) ON CONFLICT (key) DO NOTHING`,
			e.Key, status, uid)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return errLegalDecided
		}
		if accept {
			// Bestätigt ist der Stand, aus dem der Vorschlag stammt. Steht bei euch ein anderer, erscheint gleich der Prüfhinweis.
			stand, _ := h.legalShippedState(e)
			d, scope := legalDuty{Months: e.Months}, "plant"
			if e.Company {
				scope, company = "company", true
			}
			if err := tx.QueryRow(ctx, `INSERT INTO legal_duties (source_id, key, title, paragraph, link, description, binding, kind, interval_months,
					month_end, inspector, proof, confirmed_state, confirmed_by, created_by, term_max, scope, needs_file)
				VALUES ($1::uuid, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, NULLIF($14, '')::uuid, NULLIF($14, '')::uuid, $15, $16, $17) RETURNING id::text`,
				source, e.Key, e.Title, e.Paragraph, e.Link, e.Description, e.Binding, e.Kind, d.monthsArg(), e.MonthEnd, e.Inspector, e.Proof, stand, uid, e.Max, scope, e.Company).
				Scan(&duty); err != nil {
				return err
			}
		}
		if company {
			if err := writeHistory(ctx, tx, companyRef, duty, "create", "", "", "", "Aus einem Vorschlag übernommen", uid); err != nil {
				return err
			}
		}
		return writeHistory(ctx, tx, legalRefType, source, "duty_"+status, "Pflicht", "", legalTermText("de", e.Months, e.Max, e.MonthEnd), verb+e.Title, uid)
	})
	if err != nil {
		h.renderLegalPage(w, r, legalView{sel: source, status: http.StatusConflict, err: tr(lang, plainErr(err)), field: errField(err)})
		return
	}
	if company { // gleich ins Formular: Frist und Zuständige fehlen noch
		http.Redirect(w, r, companyURL+"/"+duty+"?ok=accepted&bearbeiten=1", http.StatusSeeOther)
		return
	}
	ok, anchor := "rejected", "#vorschlaege"
	if accept {
		ok, anchor = "accepted", "#pflicht-"+duty
	}
	http.Redirect(w, r, legalURL+"?id="+source+"&ok="+ok+anchor, http.StatusSeeOther)
}

// LegalSuggestionAcceptWeb: POST /rechtsquellen/pflichtvorschlag/uebernehmen
func (h *Handler) LegalSuggestionAcceptWeb(w http.ResponseWriter, r *http.Request) {
	h.legalSuggestionWeb(w, r, true)
}

// LegalSuggestionRejectWeb: POST /rechtsquellen/pflichtvorschlag/verwerfen
func (h *Handler) LegalSuggestionRejectWeb(w http.ResponseWriter, r *http.Request) {
	h.legalSuggestionWeb(w, r, false)
}

// ── Verknüpfung an der Anlage ───────────────────────────────

// legalDutyOption: Auswahl „Pflicht aus dem Rechtskataster“ im Formular einer Prüfpflicht.
type legalDutyOption struct {
	ID, Label, Title, Basis, Inspector, Kind string
	Months                                   string
	MonthEnd                                 bool
}

func (h *Handler) legalDutyOptions(ctx context.Context) []legalDutyOption {
	rows, err := h.db.Query(ctx, legalDutySelect+` WHERE ld.scope = 'plant' AND s.applies <> 'no' AND s.replaced_by IS NULL ORDER BY s.title, ld.title, ld.id`)
	if err != nil {
		componentLog("rechtsquellen").Error().Err(err).Msg("pflichten zur auswahl")
		return nil
	}
	defer rows.Close()
	var out []legalDutyOption
	for rows.Next() {
		d, err := scanLegalDuty(rows)
		if err != nil {
			componentLog("rechtsquellen").Error().Err(err).Msg("pflichten zur auswahl")
			return nil
		}
		out = append(out, legalDutyOption{ID: d.ID, Label: d.Title + " – " + d.Paragraph, Title: d.Title, Basis: legalDutyBasis(d), Inspector: d.Inspector,
			Kind: d.Kind, Months: d.MonthsText(), MonthEnd: d.MonthEnd})
	}
	return out
}

// legalDutyBasis: Text für das Feld „Grundlage“ einer Prüfpflicht (höchstens 200 Zeichen).
func legalDutyBasis(d legalDuty) string {
	r := []rune(d.Paragraph)
	return string(r[:min(len(r), 200)])
}

var (
	errLegalDutyGone    = uiError("Diese Pflicht gibt es im Rechtskataster nicht mehr. Bitte neu wählen.")
	errLegalDutyChanged = uiError("Die Pflicht wurde inzwischen geändert. Bitte die Seite neu öffnen und noch einmal prüfen.")
	errLegalNotForUs    = uiError("Diese Vorschrift gilt nicht für euch oder wurde ersetzt.")
	errLegalDutyKind    = uiError("Die gewählte Pflicht aus dem Rechtskataster hat eine andere Art. Bitte eine passende Pflicht oder „keine“ wählen.")
	errLegalDutyTwice   = uiError("An dieser Anlage gibt es zu dieser Pflicht schon eine Prüfpflicht mit derselben Bezeichnung. Bitte die vorhandene nutzen oder anders benennen.")
)

// lockedDuty: Stand einer Pflicht unter der Sperre.
type lockedDuty struct {
	ID, Kind string
	Stamp    string // siehe legalDuty.Stamp
	Usable   bool   // siehe legalDuty.Usable
}

// lockLegalDuty sperrt Vorschrift und Pflicht. Sperrreihenfolge im ganzen Kataster: Vorschrift → Pflicht →
// Anlage und Prüfpflicht. Wer eine Prüfpflicht verknüpft, ruft dies auf, bevor er sie sperrt.
func lockLegalDuty(ctx context.Context, tx pgx.Tx, id string) (lockedDuty, error) {
	d := lockedDuty{ID: id}
	if !bareUUIDRe.MatchString(id) {
		return d, errLegalDutyGone
	}
	var source string
	err := tx.QueryRow(ctx, `SELECT source_id::text FROM legal_duties WHERE id = $1::uuid AND scope = 'plant'`, id).Scan(&source)
	if err == nil {
		err = tx.QueryRow(ctx, `SELECT applies <> 'no' AND replaced_by IS NULL FROM legal_sources WHERE id = $1::uuid FOR SHARE`, source).Scan(&d.Usable)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return d, errLegalDutyGone
	}
	if err != nil {
		return d, err
	}
	var title, paragraph string
	var months int
	var termMax, monthEnd bool
	err = tx.QueryRow(ctx, `SELECT kind, title, paragraph, COALESCE(interval_months, -1), term_max, month_end FROM legal_duties
		WHERE id = $1::uuid AND source_id = $2::uuid FOR UPDATE`, id, source).Scan(&d.Kind, &title, &paragraph, &months, &termMax, &monthEnd)
	d.Stamp = legalDutyStamp(d.Kind, title, paragraph, months, termMax, monthEnd)
	if errors.Is(err, pgx.ErrNoRows) { // gelöscht oder einer anderen Vorschrift zugeordnet
		err = errLegalDutyChanged
	}
	return d, err
}

// obligationBefore: die Prüfpflicht vor dem Speichern; leer beim Anlegen.
type obligationBefore struct{ Kind, Title, Duty string }

// dutyPick: die Wahl im Formular der Anlage. Set = false: Das Feld fehlt (klassischer Rahmen, ohne Sicht auf das
// Kataster), die Verknüpfung bleibt, solange die Art passt.
type dutyPick struct {
	Set bool
	ID  string // leer = keine
}

func (h *Handler) dutyPick(r *http.Request, kind string) dutyPick {
	if !r.PostForm.Has("legal_duty_id") || !h.canLegalView(r) {
		return dutyPick{}
	}
	if legalLabel(legalDutyKinds, kind) == "" { // Pflichtenheft, Cybersecurity
		return dutyPick{Set: true}
	}
	return dutyPick{Set: true, ID: strings.TrimSpace(r.PostFormValue("legal_duty_id"))}
}

// dutyLink: die gewählte oder ohne Feld die beibehaltene Pflicht, gesperrt.
type dutyLink struct {
	Set  bool
	Duty lockedDuty // ID leer = keine
}

// lock sperrt die Pflicht; oid = die Prüfpflicht, die geändert wird (leer beim Anlegen).
func (p dutyPick) lock(ctx context.Context, tx pgx.Tx, oid string) (dutyLink, error) {
	id := p.ID
	if !p.Set && oid != "" {
		if err := tx.QueryRow(ctx, `SELECT COALESCE(legal_duty_id::text, '') FROM infra_obligations WHERE id = $1::uuid`, oid).Scan(&id); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return dutyLink{}, err
		}
	}
	if id == "" {
		return dutyLink{Set: p.Set}, nil
	}
	d, err := lockLegalDuty(ctx, tx, id)
	return dutyLink{Set: p.Set, Duty: d}, err
}

// write setzt oder löst die Verknüpfung der gespeicherten Prüfpflicht. Eine unveränderte bleibt auch dann, wenn die
// Vorschrift inzwischen nicht mehr gilt. Mehrere Betriebsmittel an einer Anlage dürfen dieselbe Pflicht haben; nur
// dieselbe Bezeichnung zweimal ist doppelt. Eine leere Grundlage bekommt beim
// Verknüpfen den Paragrafen; später geleert bleibt sie leer.
func (l dutyLink) write(ctx context.Context, tx pgx.Tx, oid, kind, title string, old obligationBefore) error {
	if !l.Set && l.Duty.ID != old.Duty { // zwischen Lesen und Sperren verknüpft oder gelöst
		return errLegalDutyChanged
	}
	if l.Duty.ID == "" || !l.Set && kind != old.Kind && l.Duty.Kind != kind {
		_, err := tx.Exec(ctx, `UPDATE infra_obligations SET legal_duty_id = NULL WHERE id = $1::uuid AND legal_duty_id IS NOT NULL`, oid)
		return err
	}
	changed := l.Duty.ID != old.Duty
	switch {
	case changed && !l.Duty.Usable:
		return errLegalNotForUs
	case (changed || kind != old.Kind) && l.Duty.Kind != kind:
		return errLegalDutyKind
	}
	if changed || title != old.Title {
		var twice bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM infra_obligations x JOIN infra_obligations o ON o.infrastructure_id = x.infrastructure_id
			WHERE o.id = $1::uuid AND x.id <> o.id AND x.legal_duty_id = $2::uuid AND lower(btrim(x.title)) = lower(btrim(o.title)) AND `+obligationNotSuperseded("x")+`)`,
			oid, l.Duty.ID).Scan(&twice); err != nil {
			return err
		}
		if twice {
			return errLegalDutyTwice
		}
	}
	_, err := tx.Exec(ctx, `UPDATE infra_obligations o SET legal_duty_id = ld.id, basis = CASE WHEN $3::bool AND o.basis = '' THEN left(ld.paragraph, 200) ELSE o.basis END
		FROM legal_duties ld WHERE o.id = $1::uuid AND ld.id = $2::uuid`, oid, l.Duty.ID, changed)
	return err
}
