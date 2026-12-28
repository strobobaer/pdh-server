package web

// „Bearbeiten“ für freigegebene Vorlagen ohne Entwurf: der Design-Arbeitsplatz legt die neue Revision selbst an und
// öffnet die Zeichenfläche. Ohne diesen Weg führte das Ändern nur über die Seite des Dokuments im alten Editor –
// den Firmenkopf konnte man so im Designer gar nicht bearbeiten.

import (
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"pdh/internal/modules/document"
)

// designDraftPossible: freigegebene Vorlage ohne offene Revision, die die Zeichenfläche gestaltet und die die Person
// ändern darf. Etiketten und Folien haben eigene Speicherwege.
func (h *Handler) designDraftPossible(r *http.Request, doc *document.Document) bool {
	kind := document.Kind(doc.Kind)
	fill := document.IsFill(kind)
	if document.IsLabel(kind) || doc.Kind == string(document.KindSlide) || (!fill && document.DesignKind(kind) == "") {
		return false
	}
	if doc.OpenRev > 0 || doc.CurrentRev == 0 {
		return false
	}
	if ok, _ := h.docCan(r, doc, dactEdit); !ok || !h.designHas(r, permDesignEdit, doc) {
		return false
	}
	if fill && h.formEditorLegacy(r.Context()) || !fill && h.docEditorLegacyFor(r.Context(), doc.Kind) {
		return false
	}
	return true
}

// DesignDraftNew: POST /design/d/{id}/draft – Entwurf anlegen (oder den vorhandenen nehmen) und zur Zeichenfläche.
func (h *Handler) DesignDraftNew(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	id := strings.ToLower(chi.URLParam(r, "id"))
	if !isUUIDString(id) {
		http.Error(w, tr(lang, "Das Dokument gibt es nicht."), http.StatusNotFound)
		return
	}
	doc, err := h.docStore().Get(r.Context(), h.db, id)
	if err != nil || !h.designHas(r, permDesignView, doc) || !h.formsHas(r, permFormsView, doc) {
		http.Error(w, tr(lang, "Das Dokument gibt es nicht."), http.StatusNotFound)
		return
	}
	if ok, why := h.docCan(r, doc, dactEdit); !ok {
		http.Error(w, tr(lang, why), http.StatusForbidden)
		return
	}
	edit := "/design/d/" + doc.ID + "/edit"
	if formDraftRev(doc) > 0 {
		http.Redirect(w, r, edit, http.StatusSeeOther)
		return
	}
	if !h.designDraftPossible(r, doc) {
		http.Error(w, tr(lang, "Diese Vorlage lässt sich gerade nicht im Designer bearbeiten."), http.StatusConflict)
		return
	}
	fail := func(err error) {
		// Zwei Klicks gleichzeitig: der andere hat den Entwurf schon angelegt.
		if again, e := h.docStore().Get(r.Context(), h.db, doc.ID); e == nil && formDraftRev(again) > 0 {
			http.Redirect(w, r, edit, http.StatusSeeOther)
			return
		}
		componentLog("design").Error().Err(err).Str("dokument", doc.ID).Msg("entwurf anlegen")
		http.Error(w, h.docMsg(r, err), http.StatusConflict)
	}
	tx, err := h.db.Begin(r.Context())
	if err != nil {
		fail(err)
		return
	}
	defer tx.Rollback(r.Context()) //nolint:errcheck // nach Commit wirkungslos
	_, err = h.docStore().NewRevision(r.Context(), tx, doc.ID, tr(lang, "Im Designer bearbeitet"), docActor(r))
	if err != nil {
		tx.Rollback(r.Context()) //nolint:errcheck // vor dem erneuten Lesen
		fail(err)
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		fail(err)
		return
	}
	http.Redirect(w, r, edit, http.StatusSeeOther)
}
