package web

// „Ableiten“ und der Stand einer Ableitung im Design-Arbeitsplatz (Designer-Umzug Paket 3, 0.82.465). Abgeleitet und geprüft
// wird über die bestehenden Wege unter /documents (mit back=design); Ausnahmen beantragt und genehmigt man weiter dort.

import (
	"net/http"

	"pdh/internal/modules/document"
)

// designDerive: das Formular „Ableiten“ der gewählten Firmenvorlage.
type designDerive struct {
	ID, Name string
	Personal bool // „nur für mich“ (braucht „Formulare erstellen“)
	Depts    []protoOption
}

// designDerived: Stand der gewählten Ableitung.
type designDerived struct {
	Base, Detail, Review string
	Locked               []string
	Check                bool // „Erneut prüfen“ (mit dem Recht, das Dokument zu bearbeiten)
}

// designDeriveFor: nil, wenn die Person hiervon nicht ableiten kann (dieselben Bedingungen wie DocumentDerive).
func (h *Handler) designDeriveFor(r *http.Request, doc *document.Document) *designDerive {
	if doc.BaseID != "" || doc.Scope != document.ScopeCompany || doc.CurrentRev == 0 || !docDerivableKind(document.Kind(doc.Kind)) ||
		h.protoStandIn(r) || !h.formsHas(r, permFormsView, doc) {
		return nil
	}
	d := &designDerive{ID: doc.ID, Name: doc.Name, Personal: h.hasPerm(r, permFormsCreate)}
	_, depts, _, _ := h.docCreateChoices(r)
	for _, dep := range depts {
		if h.hasPermIn(r, permFormsCreate, []string{dep.ID}) {
			d.Depts = append(d.Depts, dep)
		}
	}
	if !d.Personal && len(d.Depts) == 0 {
		return nil
	}
	return d
}

// designDerivedFor: nil ohne Basis und ohne Leserecht am Dokument (der Prüfhinweis nennt Inhalte).
func (h *Handler) designDerivedFor(r *http.Request, lang string, doc *document.Document) *designDerived {
	if doc.BaseID == "" || !h.formsHas(r, permFormsView, doc) {
		return nil
	}
	d := &designDerived{Base: doc.BaseNumber, Detail: "/documents/" + doc.ID}
	li, err := h.docStore().LockInfo(r.Context(), h.db, doc.ID)
	if err != nil {
		componentLog("design").Error().Err(err).Str("dokument", doc.ID).Msg("sperren der ableitung laden")
	}
	if li != nil {
		for _, t := range li.Locked {
			d.Locked = append(d.Locked, tr(lang, document.TokenLabel(t)))
		}
	}
	if doc.BaseReview {
		d.Review = doc.BaseReviewNote
		d.Check = h.docDeny(r, doc, dactEdit) == nil
	}
	return d
}
