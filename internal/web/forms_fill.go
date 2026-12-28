package web

// Ausfüllformulare (D9a): Liste der freigegebenen Vorlagen der Dokumentart form.fill mit Eingabefeldern und Bezug.
// Das Ausfüllen selbst (Instanzen, Antworten, Abgabe) kommt mit D9b. Rechte wie bei den Dokumenten:
// forms.view an der Abteilung des Dokuments (formsHas); keine neuen Rechte.

import (
	"context"
	"net/http"
	"strings"
	"time"

	"pdh/internal/modules/document"
)

// settingFillEnabled: Rückfallschalter „Ausfüllformulare“ (Vorgabe an). Aus = Seiten 404, die Daten bleiben.
const settingFillEnabled = "forms.fill.enabled"

func (h *Handler) fillEnabled(ctx context.Context) bool {
	return h.appSetting(ctx, settingFillEnabled, "1") != "0"
}

// formFillable: darf die Person diese Vorlage ausfüllen? Die eine Bedingung für die Seite, die App, das Terminal, die Regelauswahl und
// jeden direkten Aufruf. Eine unverändert mitgelieferte Vorlage ist nur eine Ausgangsfassung für den Designer; sobald jemand sie
// bearbeitet und freigibt, wird sie angeboten.
func (h *Handler) formFillable(r *http.Request, doc *document.Document) bool {
	return document.IsFill(document.Kind(doc.Kind)) && !doc.AsShipped && h.formsHas(r, permFormsView, doc)
}

type fillRow struct {
	ID, Number, Name, Scope, Dept, StateLabel, StateClass, Refs string
	Rev, Inputs, Required                                       int
	Released, NeedsRef                                          bool
}

type fillListData struct {
	BaseData
	Rows      []fillRow
	Drafts    []fillInstRow
	Q         string
	CanCreate bool
	More      bool
	Err       string
}

// FormFillList: GET /forms – die Vorlagen der Ausfüllformulare.
func (h *Handler) FormFillList(w http.ResponseWriter, r *http.Request) {
	if !h.fillEnabled(r.Context()) {
		http.NotFound(w, r)
		return
	}
	if !h.formsAny(r, permFormsView) {
		http.Error(w, tr(h.requestLang(r), "Dir fehlt das Recht „Formulare lesen und verwenden“."), http.StatusForbidden)
		return
	}
	d := fillListData{BaseData: h.baseData(r, "formfill", "Ausfüllformulare", "Ausfüllformulare"), Q: strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))}
	d.CanCreate = h.hasPerm(r, permFormsCreate)
	list, err := h.docStore().List(r.Context(), h.db, document.Filter{Kind: string(document.KindFormFill), Limit: 500, NoSlides: true})
	if err != nil {
		d.Err = h.docMsg(r, err)
	}
	d.More = len(list) == 500
	for _, doc := range list {
		if !h.formFillable(r, doc) || (d.Q != "" && !strings.Contains(strings.ToLower(doc.Name+" "+doc.Number), d.Q)) {
			continue
		}
		row := fillRow{ID: doc.ID, Number: doc.Number, Name: doc.Name, Scope: tr(d.Lang, docScopeLabel(doc.Scope)), Rev: doc.CurrentRev}
		row.Dept = doc.DepartmentName
		if row.Dept == "" {
			row.Dept = tr(d.Lang, "Alle Abteilungen")
		}
		if doc.CurrentRev > 0 {
			row.Released = true
			row.StateLabel, row.StateClass = tr(d.Lang, "Freigegeben"), "badge-ok"
			if rev, err := h.docStore().Revision(r.Context(), h.db, doc.ID, doc.CurrentRev); err == nil {
				for _, in := range document.FillInputs(rev.Def) {
					row.Inputs++
					if in.Required {
						row.Required++
					}
				}
				var refs []string
				for _, k := range document.FillRefKinds {
					switch rev.Def.Fill.RefMode(k) {
					case document.RefRequired:
						refs = append(refs, tr(d.Lang, docRefLabels[k])+" ("+tr(d.Lang, "Pflicht")+")")
						row.NeedsRef = true
					case document.RefAllowed:
						refs = append(refs, tr(d.Lang, docRefLabels[k]))
						row.NeedsRef = row.NeedsRef || k != document.RefRecord
					}
				}
				row.Refs = strings.Join(refs, ", ")
			}
		} else {
			row.StateLabel, row.StateClass = tr(d.Lang, "Noch nicht freigegeben"), "badge-warn"
		}
		d.Rows = append(d.Rows, row)
	}
	d.Drafts = h.formMyDrafts(r)
	h.render(w, "forms_fill", d)
}
// formMyDrafts: die eigenen Entwürfe, die die Person noch ausfüllen darf (Recht an der Abteilung der Instanz), neueste zuerst.
func (h *Handler) formMyDrafts(r *http.Request) []fillInstRow {
	draftSQL := `SELECT i.id::text, d.doc_number, d.name, i.ref_label, i.updated_at, i.app_device_id IS NOT NULL FROM form_instances i JOIN documents d ON d.id = i.document_id
		WHERE i.created_by = $1::uuid AND i.state = 'draft'`
	draftArgs := []any{getUser(r).ID}
	if !h.formsAll(r, permFormsView) {
		draftSQL += ` AND COALESCE(i.department_id, '` + docNoDept + `'::uuid) = ANY($2::uuid[])`
		draftArgs = append(draftArgs, h.formViewableDepts(r))
	}
	lock, largs := formInstLockCond(h.constructionSight(r), len(draftArgs)+1)
	draftSQL, draftArgs = draftSQL+lock, append(draftArgs, largs...)
	var out []fillInstRow
	rows, err := h.db.Query(r.Context(), draftSQL+` ORDER BY i.updated_at DESC LIMIT 20`, draftArgs...)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var x fillInstRow
		var at time.Time
		if rows.Scan(&x.ID, &x.Number, &x.Name, &x.Ref, &at, &x.App) == nil {
			x.When = at.In(time.Local).Format("02.01.2006 15:04")
			out = append(out, x)
		}
	}
	return out
}
