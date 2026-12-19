package web

// Ausfüllformulare (D9a): Liste der freigegebenen Vorlagen der Dokumentart form.fill mit Eingabefeldern und Bezug.
// Das Ausfüllen selbst (Instanzen, Antworten, Abgabe) kommt mit D9b. Rechte wie bei den Dokumenten:
// forms.view an der Abteilung des Dokuments (formsHas); keine neuen Rechte.

import (
	"context"
	"net/http"
	"strings"

	"pdh/internal/modules/document"
)

// settingFillEnabled: Rückfallschalter „Ausfüllformulare“ (Vorgabe an). Aus = Seiten 404, die Daten bleiben.
const settingFillEnabled = "forms.fill.enabled"

func (h *Handler) fillEnabled(ctx context.Context) bool {
	return h.appSetting(ctx, settingFillEnabled, "1") != "0"
}

type fillRow struct {
	ID, Number, Name, Scope, Dept, StateLabel, StateClass, Refs string
	Rev, Inputs, Required                                       int
	Released                                                    bool
}

type fillListData struct {
	BaseData
	Rows      []fillRow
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
		if !h.formsHas(r, permFormsView, doc) || (d.Q != "" && !strings.Contains(strings.ToLower(doc.Name+" "+doc.Number), d.Q)) {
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
					case document.RefAllowed:
						refs = append(refs, tr(d.Lang, docRefLabels[k]))
					}
				}
				row.Refs = strings.Join(refs, ", ")
			}
		} else {
			row.StateLabel, row.StateClass = tr(d.Lang, "Noch nicht freigegeben"), "badge-warn"
		}
		d.Rows = append(d.Rows, row)
	}
	h.render(w, "forms_fill", d)
}