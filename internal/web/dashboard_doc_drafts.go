package web

// Startseiten-Widget „Vorlagen in Arbeit“: Dokumente des Designers mit offenem Entwurf oder in Prüfung, an denen die Person
// selbst etwas tun darf (gestalten bzw. freigeben). Sicht wie die Liste „Formulare“ (formsHas, Abteilung des Dokuments).

import (
	"context"

	"pdh/internal/modules/document"
)

func loadListDocDrafts(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	r, err := h.areaRequest(ctx, uid, permFormsView)
	if err != nil || r == nil {
		return []listItem(nil), err
	}
	list, err := h.docStore().List(ctx, h.db, document.Filter{State: "open", NoSlides: true})
	if err != nil {
		return nil, err
	}
	lang := ctxLang(ctx)
	var out []listItem
	newFrame := h.newFrameFor(r) // nur dort gibt es den Ablauf im Design-Arbeitsplatz
	for _, d := range list {
		if len(out) == widgetRows {
			break
		}
		action := dactEdit
		if d.OpenState == document.StateReview {
			action = dactRelease
		}
		if !h.formsHas(r, permFormsView, d) {
			continue
		}
		if ok, _ := h.docCan(r, d, action); !ok {
			continue
		}
		// In Prüfung zählt auch das Vier-Augen-Prinzip: wer selbst bearbeitet hat, kann nicht freigeben.
		if d.OpenState == document.StateReview {
			rev, err := h.docStore().Revision(ctx, h.db, d.ID, d.OpenRev)
			if err != nil {
				return nil, err
			}
			if why, _ := h.releaseDenied(r, d, rev); why != "" {
				continue
			}
		}
		kind := d.Kind
		if info, ok := document.Info(document.Kind(d.Kind)); ok {
			kind = info.Label
		}
		label, class := docStateLabel(d.OpenState)
		href := "/documents/" + d.ID
		if newFrame && !document.IsLabel(document.Kind(d.Kind)) && h.designSees(r, d) {
			href = designLink(d.Kind, d.ID)
		}
		out = append(out, listItem{Icon: "ti-edit", Title: d.Number + " · " + d.Name, Sub: joinSub(tr(lang, kind), d.DepartmentName),
			URL: href, Badge: tr(lang, label), BadgeClass: class})
	}
	return out, nil
}
