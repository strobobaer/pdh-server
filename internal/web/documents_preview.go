package web

// Vorschau einer Dokument-Revision als PDF mit Beispieldaten (Dokumenten-Designer).

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/modules/document"
	"pdh/internal/modules/protocol"
)

// DocumentPreview: GET /documents/{id}/revisions/{rev}/preview.pdf – Entwürfe und Stände mit „VORSCHAU“-Hinweis über den Entwurfsstempel.
func (h *Handler) DocumentPreview(w http.ResponseWriter, r *http.Request) {
	doc, err := h.docLoad(r)
	if err != nil {
		http.Error(w, h.docMsg(r, err), http.StatusNotFound)
		return
	}
	if ok, why := h.docCan(r, doc, dactPrint); !ok {
		http.Error(w, tr(h.requestLang(r), why), http.StatusForbidden)
		return
	}
	num, _ := strconv.Atoi(chi.URLParam(r, "rev"))
	rev, err := h.docStore().Revision(r.Context(), h.db, doc.ID, num)
	if err != nil {
		http.Error(w, h.docMsg(r, err), http.StatusNotFound)
		return
	}
	info, ok := document.Info(document.Kind(doc.Kind))
	if !ok {
		http.Error(w, "Unbekannte Dokumentart", http.StatusNotFound)
		return
	}
	tpl, err := rev.Def.ProtocolTemplate("doc-"+doc.Number, info.Protocol, doc.Name)
	if err != nil {
		http.Error(w, h.docMsg(r, err), http.StatusUnprocessableEntity)
		return
	}
	st := protocol.Stamp{Draft: rev.State != "released" && rev.State != "superseded", Number: doc.Number, Version: rev.Rev,
		Doc: &protocol.DocStamp{Number: doc.Number, Name: doc.Name, Revision: rev.Rev, State: rev.State, CreatedBy: rev.CreatedName,
			ReviewedBy: rev.ReviewedName, ReleasedBy: rev.ReleasedName}}
	if rev.ValidFrom != nil {
		st.Doc.ValidFrom = *rev.ValidFrom
	}
	if rev.ReleasedAt != nil {
		st.Doc.ReleasedAt = *rev.ReleasedAt
	}
	if hist, err := h.docStore().History(r.Context(), h.db, doc.ID, rev.Rev); err == nil {
		for _, e := range hist {
			st.Doc.History = append(st.Doc.History, protocol.HistoryRow{Rev: e.Rev, At: e.At, Author: e.Author, Note: e.Note})
		}
	}
	data, err := protocol.RenderWith(tpl, protocol.SampleData(info.Protocol, 12), st, protocol.RenderOptions{CreationDate: time.Now()})
	if err != nil {
		http.Error(w, h.docMsg(r, err), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", `inline; filename="`+strings.ReplaceAll(doc.Number, `"`, "")+`-Vorschau.pdf"`)
	w.Header().Set("Cache-Control", "private, no-store")
	_, _ = w.Write(data)
}
