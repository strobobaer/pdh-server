package web

// Firmenvorlagen und Vererbung (Dokumenten-Designer D3, Entwurf Abschnitt 8): Ableiten, Veröffentlichen
// (verbindlich, Abteilung darf abweichen, Standard der Art), Standardvorlage einer Abteilung oder Person,
// befristete Ausnahmen beantragen, genehmigen und zurücknehmen, Ableitung gegen die Basis prüfen und die
// Benachrichtigungen, wenn sich die Basis ändert.
//
// Rechte (kein neues Recht, nur die Rechte „Formulare“ nach Entwurf 8.5):
//   - Ableiten: forms.create in der Abteilung (persönlich: forms.create irgendwo), Lesen der Basis
//   - Veröffentlichen (verbindlich, abweichen, Standard der Firma): forms.admin überall
//   - Standard einer Abteilung: forms.admin in der Abteilung; einer Person: die Person selbst
//   - Ausnahme beantragen: forms.create am Dokument; genehmigen, ablehnen, zurücknehmen: forms.admin überall

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/modules/document"
)

const msgDocStandIn = "Als Stellvertretung am Terminal kann hier nichts geändert werden."

type docDerivedRow struct {
	ID, Number, Name, Dept, Note string
	Review                       bool
}

type docExcRow struct {
	ID, State, StateLabel, StateClass, Tokens, Reason, By, At, Decision, Until string
	Active, CanDecide, CanRevoke                                               bool
}

type docTokenOpt struct{ Key, Label string }

// docExcStateLabel: Beschriftung und Farbe eines Antragsstands.
func docExcStateLabel(e document.Exception) (string, string) {
	switch {
	case e.State == "requested":
		return "Beantragt", "badge-info"
	case e.Active:
		return "Genehmigt", "badge-ok"
	case e.State == "granted":
		return "Abgelaufen", "badge-muted"
	case e.State == "denied":
		return "Abgelehnt", "badge-warn"
	}
	return "Zurückgenommen", "badge-muted"
}

func docTokenText(lang string, tokens []string) string {
	var out []string
	for _, t := range tokens {
		out = append(out, tr(lang, document.TokenLabel(t)))
	}
	return strings.Join(out, ", ")
}

// docInheritDetail füllt die Karten der Vererbung im Dokumentdetail.
func (h *Handler) docInheritDetail(r *http.Request, doc *document.Document, d *docDetailData) {
	ctx := r.Context()
	var released *document.Revision
	if doc.CurrentRev > 0 {
		released, _ = h.docStore().Revision(ctx, h.db, doc.ID, doc.CurrentRev)
	}
	lang := d.Lang
	d.Company = doc.Scope == document.ScopeCompany
	d.Derived = doc.BaseID != ""
	d.BaseID, d.BaseNumber = doc.BaseID, doc.BaseNumber
	d.Override = doc.AllowOverride
	d.BaseReview, d.BaseReviewNote = doc.BaseReview, doc.BaseReviewNote
	d.Standalone = doc.Scope != document.ScopeCompany && doc.Scope != document.ScopeBuiltin && doc.BaseID == ""
	if d.Company {
		d.CanPublish = h.formsAll(r, permFormsAdmin) && !h.protoStandIn(r)
		// Schichtplan und Mails haben keine Abteilungs- oder Personenfassung
		d.CanDerive = doc.CurrentRev > 0 && (h.hasPerm(r, permFormsCreate)) && !h.protoStandIn(r) && !document.IsSpecial(document.Kind(doc.Kind))
		if released != nil {
			for _, t := range released.Def.Locked {
				d.LockedTokens = append(d.LockedTokens, tr(lang, document.TokenLabel(t)))
			}
		}
		if rows, err := h.docStore().Derived(ctx, h.db, doc.ID); err == nil {
			for _, x := range rows {
				if x.Scope == document.ScopePersonal && !h.formsHas(r, permFormsView, x) {
					continue // persönliche Ableitungen sehen nur ihre Eigentümer und die Formular-Administratoren
				}
				dept := x.DepartmentName
				if dept == "" {
					dept = tr(lang, "Persönlich")
				}
				d.DerivedList = append(d.DerivedList, docDerivedRow{ID: x.ID, Number: x.Number, Name: x.Name, Dept: dept, Review: x.BaseReview, Note: x.BaseReviewNote})
			}
		}
		for _, dep := range h.loadDepartments(ctx) {
			if h.hasPermIn(r, permFormsCreate, []string{dep.ID}) {
				d.Depts = append(d.Depts, protoOption{ID: dep.ID, Name: dep.Indent() + dep.Name})
			}
		}
	}
	if doc.Scope == document.ScopeDepartment || doc.Scope == document.ScopePersonal {
		if doc.Scope == document.ScopeDepartment {
			d.CanDefault = h.hasPermIn(r, permFormsAdmin, []string{doc.DepartmentID})
		} else {
			d.CanDefault = doc.OwnerID == getUser(r).ID
		}
		d.CanDefault = d.CanDefault && doc.CurrentRev > 0 && !h.protoStandIn(r)
		okEdit, _ := h.docCan(r, doc, dactEdit)
		d.CanExceptReq = okEdit
		if d.Derived {
			if li, err := h.docStore().LockInfo(ctx, h.db, doc.ID); err == nil && li != nil {
				for _, t := range li.Locked {
					d.LockedTokens = append(d.LockedTokens, tr(lang, document.TokenLabel(t)))
				}
				for _, t := range li.Open {
					d.OpenTokens = append(d.OpenTokens, tr(lang, document.TokenLabel(t)))
				}
			}
			for _, t := range append(append([]string(nil), document.LockTokens...), document.ExceptionObjects) {
				d.TokenOpts = append(d.TokenOpts, docTokenOpt{Key: t, Label: tr(lang, document.TokenLabel(t))})
			}
		} else {
			d.TokenOpts = []docTokenOpt{{Key: document.ExceptionStandalone, Label: tr(lang, document.TokenLabel(document.ExceptionStandalone))}}
		}
		d.CanExceptDecide = h.formsAll(r, permFormsAdmin)
		if exc, err := h.docStore().Exceptions(ctx, h.db, doc.ID); err == nil {
			for _, e := range exc {
				label, class := docExcStateLabel(e)
				row := docExcRow{ID: e.ID, State: e.State, StateLabel: tr(lang, label), StateClass: class, Tokens: docTokenText(lang, e.Tokens),
					Reason: e.Reason, By: e.RequestedName, At: e.RequestedAt.In(time.Local).Format("02.01.2006"), Decision: e.DecisionNote, Active: e.Active,
					CanDecide: e.State == "requested" && d.CanExceptDecide, CanRevoke: e.State == "granted" && e.Active && d.CanExceptDecide}
				if e.ValidUntil != nil {
					row.Until = e.ValidUntil.Format("02.01.2006")
				}
				d.Exceptions = append(d.Exceptions, row)
			}
		}
	}
}

// DocumentDerive: POST /documents/{id}/derive – legt eine Ableitung der Firmenvorlage an.
func (h *Handler) DocumentDerive(w http.ResponseWriter, r *http.Request) {
	base, err := h.docLoad(r)
	if err != nil {
		http.Error(w, h.docMsg(r, err), http.StatusNotFound)
		return
	}
	// Mit back=design (Design-Arbeitsplatz) kommen Ablehnung und Erfolg dorthin zurück.
	back, _ := designBack(r, base)
	fail := func(msg string) {
		if back != "" {
			http.Redirect(w, r, back+"&"+url.Values{"err": {msg}}.Encode(), http.StatusSeeOther)
			return
		}
		h.documentDetail(w, r, base, msg)
	}
	if h.protoStandIn(r) {
		fail(tr(h.requestLang(r), msgDocStandIn))
		return
	}
	if document.IsLetterhead(document.Kind(base.Kind)) {
		fail(tr(h.requestLang(r), msgLetterheadOnce))
		return
	}
	if base.Kind == string(document.KindSlide) {
		fail(tr(h.requestLang(r), "Folien des Infobildschirms lassen sich nicht ableiten."))
		return
	}
	if document.IsLabel(document.Kind(base.Kind)) {
		fail(tr(h.requestLang(r), msgLabelDesigner))
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	scope := r.FormValue("bereich")
	if base.Scope != document.ScopeCompany || base.CurrentRev == 0 || name == "" || len([]rune(name)) > 120 ||
		(scope != document.ScopeDepartment && scope != document.ScopePersonal) {
		fail(tr(h.requestLang(r), "Bitte einen Namen und den Geltungsbereich angeben. Abgeleitet wird nur von einer freigegebenen Firmenvorlage."))
		return
	}
	nd := &document.Document{Name: name, Scope: scope, OwnerID: getUser(r).ID}
	if scope == document.ScopeDepartment {
		dept := r.FormValue("abteilung")
		if !isUUIDString(dept) || !h.hasPermIn(r, permFormsCreate, []string{dept}) {
			fail(tr(h.requestLang(r), "Dir fehlt das Recht „Formulare erstellen“ in dieser Abteilung."))
			return
		}
		nd.DepartmentID = dept
	} else if !h.hasPerm(r, permFormsCreate) {
		fail(tr(h.requestLang(r), "Dir fehlt das Recht „Formulare erstellen“."))
		return
	}
	tx, err := h.db.Begin(r.Context())
	if err != nil {
		fail(h.docMsg(r, err))
		return
	}
	defer tx.Rollback(r.Context())
	if err := h.docStore().Derive(r.Context(), tx, base.ID, nd, docActor(r)); err != nil {
		fail(h.docMsg(r, err))
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		fail(h.docMsg(r, err))
		return
	}
	if back != "" {
		http.Redirect(w, r, designLink(base.Kind, nd.ID)+"&"+url.Values{"msg": {tr(h.requestLang(r), "Ableitung angelegt.")}}.Encode(), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/documents/"+nd.ID+"?ok=derived", http.StatusSeeOther)
}

// DocumentPublish: POST /documents/{id}/publish – verbindlich, Abteilung darf abweichen, Standard der Art (nur Firmenvorlagen).
func (h *Handler) DocumentPublish(w http.ResponseWriter, r *http.Request) {
	doc, err := h.docLoad(r)
	if err != nil {
		http.Error(w, h.docMsg(r, err), http.StatusNotFound)
		return
	}
	if document.IsLetterhead(document.Kind(doc.Kind)) {
		h.documentDetail(w, r, doc, tr(h.requestLang(r), msgLetterheadOnce))
		return
	}
	if doc.Kind == string(document.KindSlide) {
		h.documentDetail(w, r, doc, tr(h.requestLang(r), "Folien lassen sich nicht als Vorlage veröffentlichen."))
		return
	}
	if document.IsLabel(document.Kind(doc.Kind)) {
		h.documentDetail(w, r, doc, tr(h.requestLang(r), msgLabelDesigner))
		return
	}
	if doc.Scope != document.ScopeCompany || !h.formsAll(r, permFormsAdmin) || h.protoStandIn(r) {
		h.documentDetail(w, r, doc, tr(h.requestLang(r), "Firmenvorlagen veröffentlicht nur der Formular-Administrator."))
		return
	}
	binding, override, isDefault := r.FormValue("verbindlich") == "1", r.FormValue("abweichen") == "1", r.FormValue("standard") == "1"
	if binding && !isDefault {
		h.documentDetail(w, r, doc, tr(h.requestLang(r), "Verbindlich kann nur die Standardvorlage der Art sein."))
		return
	}
	tx, err := h.db.Begin(r.Context())
	if err != nil {
		h.documentDetail(w, r, doc, h.docMsg(r, err))
		return
	}
	defer tx.Rollback(r.Context())
	if err := h.docStore().Publish(r.Context(), tx, doc.ID, binding, override, isDefault); err != nil {
		h.documentDetail(w, r, doc, h.docMsg(r, err))
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		h.documentDetail(w, r, doc, h.docMsg(r, err))
		return
	}
	http.Redirect(w, r, "/documents/"+doc.ID+"?ok=published", http.StatusSeeOther)
}

// DocumentDefault: POST /documents/{id}/default – Standardvorlage der Art für die Abteilung bzw. die Person.
func (h *Handler) DocumentDefault(w http.ResponseWriter, r *http.Request) {
	doc, err := h.docLoad(r)
	if err != nil {
		http.Error(w, h.docMsg(r, err), http.StatusNotFound)
		return
	}
	if document.IsLetterhead(document.Kind(doc.Kind)) {
		h.documentDetail(w, r, doc, tr(h.requestLang(r), msgLetterheadOnce))
		return
	}
	if document.IsLabel(document.Kind(doc.Kind)) {
		h.documentDetail(w, r, doc, tr(h.requestLang(r), msgLabelDesigner))
		return
	}
	allowed := false
	switch doc.Scope {
	case document.ScopeDepartment:
		allowed = h.hasPermIn(r, permFormsAdmin, []string{doc.DepartmentID})
	case document.ScopePersonal:
		allowed = doc.OwnerID == getUser(r).ID
	}
	if !allowed || h.protoStandIn(r) {
		h.documentDetail(w, r, doc, tr(h.requestLang(r), "Die Standardvorlage einer Abteilung setzt der Formular-Administrator der Abteilung, die einer Person sie selbst."))
		return
	}
	tx, err := h.db.Begin(r.Context())
	if err != nil {
		h.documentDetail(w, r, doc, h.docMsg(r, err))
		return
	}
	defer tx.Rollback(r.Context())
	if err := h.docStore().SetDefault(r.Context(), tx, doc.ID, r.FormValue("an") == "1"); err != nil {
		h.documentDetail(w, r, doc, h.docMsg(r, err))
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		h.documentDetail(w, r, doc, h.docMsg(r, err))
		return
	}
	http.Redirect(w, r, "/documents/"+doc.ID+"?ok=default", http.StatusSeeOther)
}

// DocumentExceptionRequest: POST /documents/{id}/exceptions
func (h *Handler) DocumentExceptionRequest(w http.ResponseWriter, r *http.Request) {
	doc, err := h.docLoad(r)
	if err != nil {
		http.Error(w, h.docMsg(r, err), http.StatusNotFound)
		return
	}
	if err := h.docDeny(r, doc, dactEdit); err != nil {
		h.documentDetail(w, r, doc, tr(h.requestLang(r), string(err.(protoRefusal))))
		return
	}
	days, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("tage")))
	tx, err := h.db.Begin(r.Context())
	if err != nil {
		h.documentDetail(w, r, doc, h.docMsg(r, err))
		return
	}
	defer tx.Rollback(r.Context())
	r.ParseForm()
	if _, err := h.docStore().RequestException(r.Context(), tx, doc.ID, r.Form["teil"], r.FormValue("grund"), days, docActor(r)); err != nil {
		h.documentDetail(w, r, doc, h.docMsg(r, err))
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		h.documentDetail(w, r, doc, h.docMsg(r, err))
		return
	}
	h.notifyFormsAdminsText(r.Context(), "Ausnahmeantrag: "+userFullName(r)+" beantragt für "+doc.Number+" "+doc.Name+" eine befristete Ausnahme von der Firmenvorlage. Bitte unter Formulare entscheiden.")
	http.Redirect(w, r, "/documents/"+doc.ID+"?ok=excreq", http.StatusSeeOther)
}

// excAction: gemeinsamer Rahmen für Entscheidung und Rücknahme (Recht: Formular-Administrator überall).
func (h *Handler) excAction(w http.ResponseWriter, r *http.Request, okCode string, run func(tx pgx.Tx, eid string) (string, error), notify func(ctx context.Context, doc *document.Document, byName string)) {
	doc, err := h.docLoad(r)
	if err != nil {
		http.Error(w, h.docMsg(r, err), http.StatusNotFound)
		return
	}
	eid := chi.URLParam(r, "eid")
	if !isUUIDString(eid) {
		http.Error(w, h.docMsg(r, document.ErrNotFound), http.StatusNotFound)
		return
	}
	if !h.formsAll(r, permFormsAdmin) || h.protoStandIn(r) {
		h.documentDetail(w, r, doc, tr(h.requestLang(r), "Ausnahmen genehmigt nur der Formular-Administrator in allen Abteilungen."))
		return
	}
	exc, err := h.docStore().GetException(r.Context(), h.db, eid)
	if err != nil || exc.DocumentID != doc.ID {
		http.Error(w, h.docMsg(r, document.ErrNotFound), http.StatusNotFound)
		return
	}
	tx, err := h.db.Begin(r.Context())
	if err != nil {
		h.documentDetail(w, r, doc, h.docMsg(r, err))
		return
	}
	defer tx.Rollback(r.Context())
	if _, err := run(tx, eid); err != nil {
		h.documentDetail(w, r, doc, h.docMsg(r, err))
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		h.documentDetail(w, r, doc, h.docMsg(r, err))
		return
	}
	notify(r.Context(), doc, userFullName(r))
	http.Redirect(w, r, "/documents/"+doc.ID+"?ok="+url.QueryEscape(okCode), http.StatusSeeOther)
}

// DocumentExceptionDecide: POST /documents/{id}/exceptions/{eid}/decide
func (h *Handler) DocumentExceptionDecide(w http.ResponseWriter, r *http.Request) {
	grant := r.FormValue("entscheidung") == "genehmigen"
	code := "excdenied"
	if grant {
		code = "excgranted"
	}
	days, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("tage")))
	h.excAction(w, r, code, func(tx pgx.Tx, eid string) (string, error) {
		return h.docStore().DecideException(r.Context(), tx, eid, grant, days, r.FormValue("vermerk"), docActor(r))
	}, func(ctx context.Context, doc *document.Document, by string) {
		text := "Der Ausnahmeantrag für " + doc.Number + " " + doc.Name + " wurde "
		if grant {
			text += "genehmigt (" + by + "). Die Ausnahme ist befristet."
			var self bool
			if err := h.db.QueryRow(ctx, `SELECT COALESCE(requested_by::text, '') = $2 FROM document_exceptions WHERE id = $1::uuid`, chi.URLParam(r, "eid"), formsUserID(r)).Scan(&self); err == nil && self {
				h.notifyFormsAdminsText(ctx, userFullName(r)+" hat die Ausnahme für "+doc.Number+" "+doc.Name+" selbst beantragt und selbst genehmigt.")
			}
		} else {
			text += "abgelehnt (" + by + ")."
		}
		h.notifyDocPeople(ctx, doc, text)
	})
}

// DocumentExceptionRevoke: POST /documents/{id}/exceptions/{eid}/revoke
func (h *Handler) DocumentExceptionRevoke(w http.ResponseWriter, r *http.Request) {
	h.excAction(w, r, "excrevoked", func(tx pgx.Tx, eid string) (string, error) {
		return h.docStore().RevokeException(r.Context(), tx, eid, docActor(r))
	}, func(ctx context.Context, doc *document.Document, by string) {
		h.notifyDocPeople(ctx, doc, "Die Ausnahme für "+doc.Number+" "+doc.Name+" wurde von "+by+" zurückgenommen. Gesperrte Teile kommen wieder aus der Firmenvorlage.")
	})
}

// DocumentBaseCheck: POST /documents/{id}/base-check – prüft eine Ableitung erneut gegen die aktuelle Basis.
func (h *Handler) DocumentBaseCheck(w http.ResponseWriter, r *http.Request) {
	doc, err := h.docLoad(r)
	if err != nil {
		http.Error(w, h.docMsg(r, err), http.StatusNotFound)
		return
	}
	// Mit back=design (Design-Arbeitsplatz) kommen Ablehnung und Erfolg dorthin zurück.
	back, _ := designBack(r, doc)
	fail := func(msg string) {
		if back != "" {
			http.Redirect(w, r, back+"&"+url.Values{"err": {msg}}.Encode(), http.StatusSeeOther)
			return
		}
		h.documentDetail(w, r, doc, msg)
	}
	if err := h.docDeny(r, doc, dactEdit); err != nil {
		fail(tr(h.requestLang(r), string(err.(protoRefusal))))
		return
	}
	tx, err := h.db.Begin(r.Context())
	if err != nil {
		fail(h.docMsg(r, err))
		return
	}
	defer tx.Rollback(r.Context())
	probs, err := h.docStore().Recheck(r.Context(), tx, doc.ID)
	if err != nil {
		fail(h.docMsg(r, err))
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		fail(h.docMsg(r, err))
		return
	}
	if len(probs) > 0 {
		doc.BaseReview, doc.BaseReviewNote = true, probs[0].Error()
		fail(tr(h.requestLang(r), "Die Ableitung passt noch nicht zur Firmenvorlage: ")+probs[0].Error())
		return
	}
	if back != "" {
		http.Redirect(w, r, back+"&"+url.Values{"msg": {tr(h.requestLang(r), "Die Ableitung passt zur Firmenvorlage.")}}.Encode(), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/documents/"+doc.ID+"?ok=basechecked", http.StatusSeeOther)
}

// notifyDocPeople meldet etwas an die Personen hinter einer Ableitung: den Eigentümer und die Leitung der Abteilung.
func (h *Handler) notifyDocPeople(ctx context.Context, doc *document.Document, text string) {
	if h.db == nil {
		return
	}
	var ids []string
	add := func(id string) {
		if isUUIDString(id) && !containsStr(ids, id) {
			ids = append(ids, id)
		}
	}
	add(doc.OwnerID)
	if doc.DepartmentID != "" {
		var mgr *string
		if err := h.db.QueryRow(ctx, `SELECT manager_id::text FROM departments WHERE id = $1::uuid`, doc.DepartmentID).Scan(&mgr); err == nil && mgr != nil {
			add(*mgr)
		}
	}
	if len(ids) > 0 {
		h.systemNotify(ctx, ids, text)
	}
}

// notifyBaseChanged: nach einer neuen Revision einer Firmenvorlage die Leitungen der Ableitungen benachrichtigen.
// Was nicht mehr passt, steht dann auf „bitte prüfen“ und fällt auf die Basis zurück.
func (h *Handler) notifyBaseChanged(ctx context.Context, base *document.Document, rev int) {
	rows, err := h.docStore().Derived(ctx, h.db, base.ID)
	if err != nil {
		componentLog("formulare").Warn().Err(err).Msg("ableitungen für die meldung nicht lesbar")
		return
	}
	for _, d := range rows {
		text := "Die Firmenvorlage " + base.Number + " " + base.Name + " hat die Revision " + strconv.Itoa(rev) + " bekommen. Gesperrte Teile gelten für " + d.Number + " " + d.Name + " ab sofort in der neuen Fassung."
		if d.BaseReview {
			text = "Die Firmenvorlage " + base.Number + " " + base.Name + " hat sich geändert (Revision " + strconv.Itoa(rev) + "): " + d.Number + " " + d.Name +
				" passt nicht mehr dazu – bitte prüfen. Bis dahin gilt die Firmenvorlage. (" + d.BaseReviewNote + ")"
		}
		h.notifyDocPeople(ctx, d, text)
	}
}

// docLockedText: Meldung zu einer abgelehnten Änderung gesperrter Teile.
func docLockedText(lang string, le document.LockedError) string {
	var parts []string
	for i, p := range le.Problems {
		if i == 3 {
			parts = append(parts, "…")
			break
		}
		parts = append(parts, tr(lang, p.Text))
	}
	return tr(lang, "Nicht gespeichert: gesperrte Teile der Firmenvorlage dürfen nicht geändert werden.") + " " + strings.Join(parts, " ")
}

func isLockedErr(err error) (document.LockedError, bool) {
	var le document.LockedError
	return le, errors.As(err, &le)
}
