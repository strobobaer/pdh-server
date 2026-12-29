package web

// Betriebliche Pflichten (legal_company.go): anlegen, ändern, bestätigen, beenden, löschen.
//
//	POST /rechtsquellen/betrieb[/{id}]             legal.edit überall
//	POST /rechtsquellen/betrieb/{id}/bestaetigen   „Vorschrift geändert“ geprüft
//	POST /rechtsquellen/betrieb/{id}/beenden | wieder
//	POST /rechtsquellen/betrieb/{id}/delete        legal.admin überall, nur ohne Nachweis
//
// Sperrreihenfolge: Vorschrift → Pflicht → Nachweis und Anhang. Rechte werden vor der Transaktion am gelesenen Stand
// geprüft; unter der Sperre muss derselbe Stand (rev) noch gelten – Abteilung und Zuständige gehören dazu.

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/assignees"
	"pdh/internal/core/duedate"
)

var (
	errCompanyEnded = uiError("Diese Pflicht ist beendet. Bitte zuerst wieder aufnehmen.")
	errCompanyDept  = uiError("Für diese Abteilung darfst du keine Pflichten eintragen.")
	errCompanyStale = uiError("Das Formular ist veraltet. Bitte noch einmal speichern.")
	errCompanyUsed  = uiError("Dieses Formular ist schon gespeichert, aber mit anderen Angaben. Bitte die Pflicht in der Liste öffnen und dort ändern. Soll es eine weitere Pflicht sein, noch einmal speichern.")
	errCompanyProof = uiError("Zu dieser Pflicht gibt es Nachweise. Sie bleiben erhalten: Bitte die Pflicht beenden statt löschen.")
)

// companyFormRev: der Stand, den die Seite gezeigt hat.
func companyFormRev(r *http.Request) int {
	n, err := strconv.Atoi(r.PostFormValue("rev"))
	if err != nil {
		return -1
	}
	return n
}

// lockCompany sperrt die Pflicht und verlangt den gelesenen Stand.
func lockCompany(ctx context.Context, tx pgx.Tx, id string, rev int) (ended bool, err error) {
	var now int
	err = tx.QueryRow(ctx, `SELECT rev, ended_at IS NOT NULL FROM legal_duties WHERE id = $1::uuid AND scope = 'company' FOR UPDATE`, id).Scan(&now, &ended)
	if err != nil {
		return false, legalGone(err)
	}
	if now != rev {
		return ended, errLegalDutyChanged
	}
	return ended, nil
}

// parseCompanyDuty liest das Formular; die Eingaben stehen auch bei einem Fehler im Ergebnis.
func parseCompanyDuty(v url.Values) (legalDuty, error) {
	d, err := parseLegalDutyAs(v, legalCompanyKinds)
	d.Company, d.DeptID, d.NeedsFile = true, strings.TrimSpace(v.Get("department_id")), v.Get("needs_file") != ""
	d.DueISO, d.Rev = strings.TrimSpace(v.Get("next_due")), 0
	d.Rev, _ = strconv.Atoi(v.Get("rev"))
	if t := v.Get("token"); bareUUIDRe.MatchString(t) {
		d.FormToken = t
	}
	for _, id := range v["assignees"] {
		if bareUUIDRe.MatchString(id) && !d.assignedTo(id) {
			d.Assigned = append(d.Assigned, assignees.Person{ID: id})
		}
	}
	if err != nil {
		return d, err
	}
	if d.DeptID != "" && !bareUUIDRe.MatchString(d.DeptID) {
		return d, inField("department_id", uiError("Bitte eine Abteilung aus der Liste wählen."))
	}
	if _, derr := time.Parse(dayISO, d.DueISO); d.DueISO != "" && derr != nil {
		return d, inField("next_due", uiError("Bitte bei der nächsten Frist ein Datum angeben."))
	}
	return d, nil
}

// companyNames ergänzt die Namen der gewählten Personen (das Formular schickt nur Kennungen).
func (h *Handler) companyNames(ctx context.Context, list []assignees.Person) {
	for i := range list {
		list[i].Name = h.chatUserName(ctx, list[i].ID)
	}
}

func (d companyDuty) assignedIDs() []string {
	ids := make([]string, len(d.Assigned))
	for i, p := range d.Assigned {
		ids[i] = p.ID
	}
	return ids
}

// companyChanges: was sich geändert hat, für den Verlauf (Feld, vorher, nachher).
func companyChanges(old, d legalDuty) [][3]string {
	yes := func(b bool) string {
		if b {
			return "ja"
		}
		return "nein"
	}
	var out [][3]string
	for _, c := range [][3]string{
		{"Bezeichnung", old.Title, d.Title}, {"Paragraf", old.Paragraph, d.Paragraph}, {"Link", old.Link, d.Link}, {"Beschreibung", old.Description, d.Description},
		{"Verbindlichkeit", old.BindingLabel(), d.BindingLabel()}, {"Art", old.KindLabel(), d.KindLabel()}, {"Turnus", old.TermText("de"), d.TermText("de")},
		{"Erinnern (Tage vorher)", strconv.Itoa(old.Remind), strconv.Itoa(d.Remind)}, {"Wer erledigen darf", old.Inspector, d.Inspector},
		{"Art des Nachweises", old.Proof, d.Proof}, {"Datei Pflicht", yes(old.NeedsFile), yes(d.NeedsFile)}, {"Nächste Frist", old.DueText(), d.DueText()},
		{"Abteilung", old.Dept, d.Dept}, {"Vorschrift", old.SourceTitle, d.SourceTitle},
	} {
		if c[1] != c[2] {
			out = append(out, c)
		}
	}
	return out
}

// LegalCompanySaveWeb: POST /rechtsquellen/betrieb[/{id}]
func (h *Handler) LegalCompanySaveWeb(w http.ResponseWriter, r *http.Request) {
	id, ok := h.legalWriteID(w, r, permLegalEdit)
	if !ok {
		return
	}
	ctx, lang, uid := r.Context(), h.requestLang(r), getUser(r).ID
	d, perr := parseCompanyDuty(r.PostForm)
	d.ID = id
	again := func(status int, err error) {
		h.companyNames(ctx, d.Assigned)
		h.renderCompany(w, r, LegalCompanyData{Form: &d, Error: tr(lang, plainErr(err)), refused: err}, status)
	}
	var old legalDuty
	if id != "" {
		if old, ok = h.companyTarget(w, r); !ok {
			return
		}
		if !old.CanEdit {
			http.Error(w, tr(lang, errCompanyDept.Error()), http.StatusForbidden)
			return
		}
		d.Dept = old.Dept
	}
	switch {
	case perr != nil:
		again(http.StatusBadRequest, perr)
		return
	case !h.mayEditCompany(r, d.DeptID):
		again(http.StatusForbidden, inField("department_id", errCompanyDept))
		return
	case id == "" && d.FormToken == "":
		again(http.StatusConflict, errCompanyStale)
		return
	case id != "" && old.Ended:
		again(http.StatusConflict, errCompanyEnded)
		return
	case id != "" && old.Rev != d.Rev:
		again(http.StatusConflict, errLegalDutyChanged)
		return
	}
	day, hand, ok := h.askISO(w, r, duedate.HandInput{RefType: duedate.LegalDuty, ID: id, People: d.assignedIDs(), Deadline: true}, d.DueISO)
	if !ok {
		return
	}
	d.DueISO = day
	var change assignees.Change
	twice := false
	err := pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
		var state string
		if err := tx.QueryRow(ctx, `SELECT `+legalStateSQL+`, s.title FROM legal_sources s WHERE s.id = $1::uuid FOR UPDATE`, d.SourceID).Scan(&state, &d.SourceTitle); err != nil {
			return legalGone(err)
		}
		if id != "" {
			ended, err := lockCompany(ctx, tx, id, old.Rev)
			if err != nil {
				return err
			}
			if ended {
				return errCompanyEnded
			}
		}
		if d.DeptID == "" {
			d.Dept = ""
		} else if d.DeptID != old.DeptID {
			err := tx.QueryRow(ctx, `SELECT name FROM departments WHERE id = $1::uuid AND active FOR KEY SHARE`, d.DeptID).Scan(&d.Dept)
			if errors.Is(err, pgx.ErrNoRows) {
				return inField("department_id", uiError("Bitte eine Abteilung aus der Liste wählen."))
			}
			if err != nil {
				return err
			}
		}
		args := []any{d.SourceID, d.Title, d.Paragraph, d.Link, d.Description, d.Binding, d.Kind, d.monthsArg(), d.Remind, d.MonthEnd,
			d.Inspector, d.Proof, d.DeptID, state, uid, d.TermMax && d.Months > 0, d.NeedsFile, d.DueISO}
		if id == "" {
			sum := formSum(d.SourceID, d.Title, d.Paragraph, d.Link, d.Description, d.Binding, d.Kind, d.Months, d.Remind, d.MonthEnd, d.TermMax,
				d.Inspector, d.Proof, d.DeptID, d.NeedsFile, d.DueISO, strings.Join(d.assignedIDs(), ","))
			err := tx.QueryRow(ctx, `INSERT INTO legal_duties (scope, source_id, title, paragraph, link, description, binding, kind, interval_months, remind_days,
					month_end, inspector, proof, department_id, confirmed_state, confirmed_by, created_by, term_max, needs_file, next_due, form_token, form_sum)
				VALUES ('company', $1::uuid, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, NULLIF($13, '')::uuid, $14, NULLIF($15, '')::uuid, NULLIF($15, '')::uuid, $16, $17, NULLIF($18, '')::date, $19::uuid, $20)
				ON CONFLICT (form_token) DO NOTHING RETURNING id::text`, append(args, d.FormToken, sum)...).Scan(&d.ID)
			if errors.Is(err, pgx.ErrNoRows) { // dasselbe Formular noch einmal: die Pflicht gibt es schon
				var was string
				if err := tx.QueryRow(ctx, `SELECT id::text, form_sum FROM legal_duties WHERE form_token = $1::uuid`, d.FormToken).Scan(&d.ID, &was); err != nil {
					return legalGone(err)
				}
				if was != sum {
					d.ID, d.FormToken = "", ""
					return errCompanyUsed
				}
				twice = true
				return nil
			}
			if err != nil {
				return err
			}
			if err := writeHistory(ctx, tx, companyRef, d.ID, "create", "Nächste Frist", "", d.DueText(), "Pflicht angelegt: "+d.Title, uid); err != nil {
				return err
			}
		} else {
			// Ändern bestätigt keinen neuen Stand; nur der Wechsel zu einer anderen Vorschrift tut das.
			if _, err := tx.Exec(ctx, `UPDATE legal_duties SET title = $2, paragraph = $3, link = $4, description = $5, binding = $6, kind = $7,
					interval_months = $8, remind_days = $9, month_end = $10, inspector = $11, proof = $12, department_id = NULLIF($13, '')::uuid,
					confirmed_state = CASE WHEN source_id = $1::uuid THEN confirmed_state ELSE $14 END,
					confirmed_by = CASE WHEN source_id = $1::uuid THEN confirmed_by ELSE NULLIF($15, '')::uuid END,
					confirmed_at = CASE WHEN source_id = $1::uuid THEN confirmed_at ELSE now() END,
					source_id = $1::uuid, term_max = $16, needs_file = $17, next_due = NULLIF($18, '')::date, `+companyMarkerSet("$18")+`, rev = rev + 1, updated_at = now()
				WHERE id = $19::uuid AND scope = 'company'`, append(args, id)...); err != nil {
				return err
			}
			for _, c := range companyChanges(old, d) {
				if err := writeHistory(ctx, tx, companyRef, id, "update", c[0], c[1], c[2], "Geändert: "+c[0], uid); err != nil {
					return err
				}
			}
		}
		if d.SourceID != old.SourceID { // im Verlauf der Vorschrift ohne Titel: die Pflicht kann einer anderen Abteilung gehören
			if err := writeHistory(ctx, tx, legalRefType, d.SourceID, "duty", "", "", "", "Betriebliche Pflicht eingetragen", uid); err != nil {
				return err
			}
		}
		var err error
		if change, err = assignees.Set(ctx, tx, companyRef, d.ID, d.assignedIDs(), uid); err != nil {
			return err
		}
		return rememberDay(ctx, tx, duedate.LegalDuty, d.ID, hand, uid)
	})
	if err != nil {
		again(http.StatusConflict, err)
		return
	}
	if !twice {
		duedate.Apply(ctx, h.db, duedate.LegalDuty, d.ID, true)
		assignees.Notify(ctx, companyRef, d.ID, change, uid)
	}
	to := companyURL + "/" + d.ID + "?ok=saved"
	if id != "" {
		to += "&bearbeiten=1" // nach dem Speichern an derselben Stelle bleiben
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

// companyMarkerSet: SET-Teil neben „next_due = …“ (param: neue Frist als Text, leer = ohne). Ändert sie sich, fallen die Merker
// der Erinnerung weg – auch wenn sie später auf einen schon einmal erinnerten Tag zurückkehrt.
func companyMarkerSet(param string) string {
	due := `NULLIF(` + param + `, '')::date`
	return `reminded_due = CASE WHEN next_due IS NOT DISTINCT FROM ` + due + ` THEN reminded_due END,
		overdue_reminded_due = CASE WHEN next_due IS NOT DISTINCT FROM ` + due + ` THEN overdue_reminded_due END`
}

// companyFail zeigt die Pflicht mit der Meldung; ist sie inzwischen weg, die Liste.
func (h *Handler) companyFail(w http.ResponseWriter, r *http.Request, id string, done companyDoneForm, status int, err error) {
	v := LegalCompanyData{Error: tr(h.requestLang(r), plainErr(err)), refused: err, Done: done}
	if d, derr := h.companyDutyByID(r, id); derr == nil {
		v.Sel = &d
	}
	h.renderCompany(w, r, v, status)
}

// companyAction: Vorspann der kleinen Aktionen – Recht am Kataster überall, an der Abteilung der Pflicht, Formular.
func (h *Handler) companyAction(w http.ResponseWriter, r *http.Request, perm string) (legalDuty, bool) {
	if _, ok := h.legalWriteID(w, r, perm); !ok {
		return legalDuty{}, false
	}
	d, ok := h.companyTarget(w, r)
	if ok && !h.companyRight(r, perm, d.DeptID) {
		http.Error(w, tr(h.requestLang(r), errCompanyDept.Error()), http.StatusForbidden)
		return d, false
	}
	return d, ok
}

// LegalCompanyConfirmWeb: POST /rechtsquellen/betrieb/{id}/bestaetigen
func (h *Handler) LegalCompanyConfirmWeb(w http.ResponseWriter, r *http.Request) {
	d, ok := h.companyAction(w, r, permLegalEdit)
	if !ok {
		return
	}
	if _, err := h.legalConfirmDuty(r, d.ID, "company", d.DeptID, companyFormRev(r)); err != nil {
		h.companyFail(w, r, d.ID, companyDoneForm{}, http.StatusConflict, err)
		return
	}
	http.Redirect(w, r, companyURL+"/"+d.ID+"?ok=saved", http.StatusSeeOther)
}

// LegalCompanyEndWeb: POST /rechtsquellen/betrieb/{id}/beenden – Nachweise und Verlauf bleiben lesbar.
func (h *Handler) LegalCompanyEndWeb(w http.ResponseWriter, r *http.Request) {
	h.companyEnd(w, r, true)
}

// LegalCompanyResumeWeb: POST /rechtsquellen/betrieb/{id}/wieder
func (h *Handler) LegalCompanyResumeWeb(w http.ResponseWriter, r *http.Request) {
	h.companyEnd(w, r, false)
}

func (h *Handler) companyEnd(w http.ResponseWriter, r *http.Request, end bool) {
	d, ok := h.companyAction(w, r, permLegalEdit)
	if !ok {
		return
	}
	ctx, uid, reason := r.Context(), getUser(r).ID, strings.TrimSpace(r.PostFormValue("grund"))
	err := func() error {
		switch {
		case companyFormRev(r) != d.Rev:
			return errLegalDutyChanged
		case end && reason == "":
			return inField("grund", uiError("Bitte begründen, warum die Pflicht endet."))
		case len([]rune(reason)) > 1000:
			return inField("grund", uiError("Die Begründung ist zu lang (höchstens 1000 Zeichen)."))
		}
		return pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
			ended, err := lockCompany(ctx, tx, d.ID, d.Rev)
			if err != nil {
				return err
			}
			if ended == end {
				return errLegalDutyChanged
			}
			if _, err := tx.Exec(ctx, `UPDATE legal_duties SET ended_at = CASE WHEN $2::bool THEN now() END, ended_by = CASE WHEN $2::bool THEN NULLIF($3, '')::uuid END,
					end_reason = CASE WHEN $2::bool THEN $4 ELSE '' END, reminded_due = CASE WHEN $2::bool THEN reminded_due END,
					overdue_reminded_due = CASE WHEN $2::bool THEN overdue_reminded_due END, rev = rev + 1, updated_at = now() WHERE id = $1::uuid`, d.ID, end, uid, reason); err != nil {
				return err
			}
			action, msg := "ended", "Pflicht beendet: "+reason
			if !end {
				action, msg = "resumed", "Pflicht wieder aufgenommen"
			}
			return writeHistory(ctx, tx, companyRef, d.ID, action, "", "", "", msg, uid)
		})
	}()
	if err != nil {
		h.companyFail(w, r, d.ID, companyDoneForm{}, http.StatusConflict, err)
		return
	}
	duedate.Apply(ctx, h.db, duedate.LegalDuty, d.ID, true)
	http.Redirect(w, r, companyURL+"/"+d.ID+"?ok=saved", http.StatusSeeOther)
}

// LegalCompanyDeleteWeb: POST /rechtsquellen/betrieb/{id}/delete
func (h *Handler) LegalCompanyDeleteWeb(w http.ResponseWriter, r *http.Request) {
	d, ok := h.companyAction(w, r, permLegalAdmin)
	if !ok {
		return
	}
	ctx, uid := r.Context(), getUser(r).ID
	err := func() error {
		if companyFormRev(r) != d.Rev {
			return errLegalDutyChanged
		}
		return pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
			if _, err := lockCompany(ctx, tx, d.ID, d.Rev); err != nil {
				return err
			}
			// eigene Anweisung nach der Sperre: sieht auch einen Nachweis, der eben noch gespeichert wurde
			var proofs bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM legal_duty_log WHERE duty_id = $1::uuid)`, d.ID).Scan(&proofs); err != nil {
				return err
			}
			if proofs {
				return errCompanyProof
			}
			if _, err := tx.Exec(ctx, `DELETE FROM legal_duties WHERE id = $1::uuid AND scope = 'company'`, d.ID); err != nil {
				return err
			}
			if err := writeHistory(ctx, tx, companyRef, d.ID, "delete", "", "", "", "Pflicht gelöscht: "+d.Title, uid); err != nil {
				return err
			}
			return writeHistory(ctx, tx, legalRefType, d.SourceID, "duty_deleted", "", "", "", "Betriebliche Pflicht gelöscht", uid)
		})
	}()
	if err != nil {
		h.companyFail(w, r, d.ID, companyDoneForm{}, http.StatusConflict, err)
		return
	}
	http.Redirect(w, r, companyURL+"?ok=deleted", http.StatusSeeOther)
}

// legalDeleteSource löscht eine Vorschrift samt Pflichten. Nachweise bleiben immer: Gibt es welche, bleibt auch die
// Vorschrift. may: Abteilungen betrieblicher Pflichten, an denen die Person löschen darf (vor der Transaktion geprüft).
func (h *Handler) legalDeleteSource(ctx context.Context, id string, may map[string]bool, uid string) error {
	return pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
		var title string
		if err := tx.QueryRow(ctx, `SELECT title FROM legal_sources WHERE id = $1::uuid FOR UPDATE`, id).Scan(&title); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT DISTINCT dept FROM (SELECT scope, COALESCE(department_id::text, '') AS dept FROM legal_duties
			WHERE source_id = $1::uuid ORDER BY id FOR UPDATE) x WHERE scope = 'company'`, id)
		if err != nil {
			return err
		}
		depts, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		for _, dept := range depts {
			if !may[dept] {
				return uiError("Zu dieser Vorschrift gibt es betriebliche Pflichten anderer Abteilungen, die du nicht löschen darfst.")
			}
		}
		var proofs bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM legal_duty_log l JOIN legal_duties ld ON ld.id = l.duty_id WHERE ld.source_id = $1::uuid)`, id).Scan(&proofs); err != nil {
			return err
		}
		if proofs {
			return uiError("Zu dieser Vorschrift gibt es betriebliche Pflichten mit Nachweisen. Sie bleiben erhalten: Bitte die Pflichten beenden und die Vorschrift auf „gilt nicht für uns“ setzen.")
		}
		if _, err := tx.Exec(ctx, `DELETE FROM legal_sources WHERE id = $1::uuid`, id); err != nil {
			return err
		}
		return writeHistory(ctx, tx, legalRefType, id, "delete", "", "", "", "Gelöscht: "+title, uid)
	})
}

// legalDeleteDepts: Abteilungen der betrieblichen Pflichten einer Vorschrift und ob die Person dort löschen darf.
func (h *Handler) legalDeleteDepts(r *http.Request, source string) (map[string]bool, error) {
	rows, err := h.db.Query(r.Context(), `SELECT DISTINCT COALESCE(department_id::text, '') FROM legal_duties WHERE source_id = $1::uuid AND scope = 'company'`, source)
	if err != nil {
		return nil, err
	}
	depts, err := pgx.CollectRows(rows, pgx.RowTo[string])
	may := map[string]bool{}
	for _, d := range depts {
		may[d] = h.companyRight(r, permLegalAdmin, d)
	}
	return may, err
}
