package web

// Vorschau einer Dokument-Revision als PDF mit Beispieldaten (Dokumenten-Designer).

import (
	"context"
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
	if ok, why := h.docCan(r, doc, dactView); !ok {
		http.Error(w, tr(h.requestLang(r), why), http.StatusForbidden)
		return
	}
	if doc.Kind == string(document.KindSlide) {
		http.Error(w, tr(h.requestLang(r), "Folien haben keine PDF-Vorschau; sie laufen auf dem Bildschirm."), http.StatusNotFound)
		return
	}
	if document.IsLabel(document.Kind(doc.Kind)) {
		// Die Vorschau zeichnet Protokolle; Etiketten zeigt der Etiketten-Designer.
		http.Redirect(w, r, "/labels/designer/"+doc.ID, http.StatusSeeOther)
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
	// Eine Ableitung zeigt die wirksame Definition: gesperrte Teile aus der aktuellen Basis, freie aus ihrem Overlay.
	def, err := h.docStore().EffectiveDef(r.Context(), h.db, doc, rev)
	if err != nil {
		http.Error(w, h.docMsg(r, err), http.StatusInternalServerError)
		return
	}
	if probs := document.Validate(document.Kind(doc.Kind), def); len(probs) > 0 {
		http.Error(w, tr(h.requestLang(r), "Das Dokument hat noch offene Punkte: ")+probs[0].Path+": "+probs[0].Text, http.StatusUnprocessableEntity)
		return
	}
	if document.IsSpecial(document.Kind(doc.Kind)) {
		h.docSpecialPreview(w, r, doc, def, info)
		return
	}
	pk := info.Protocol // Scheinarten (D8) haben keine Protokollart: Vorlagenart ist die Dokumentart selbst
	if pk == "" {
		pk = protocol.Kind(doc.Kind)
	}
	tpl, err := def.ProtocolTemplate("doc-"+doc.Number, pk, doc.Name)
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
		st.ReleasedBy, st.ReleasedAt = rev.ReleasedName, *rev.ReleasedAt
	}
	if hist, err := h.docStore().History(r.Context(), h.db, doc.ID, rev.Rev); err == nil {
		for _, e := range hist {
			st.Doc.History = append(st.Doc.History, protocol.HistoryRow{Rev: e.Rev, At: e.At, Author: e.Author, Note: e.Note})
		}
	}
	sample := protocol.SampleData(info.Protocol, 12)
	if info.Sample != nil {
		sample = info.Sample(12)
	}
	if document.IsLetterhead(document.Kind(doc.Kind)) {
		// Vorschau des Firmenkopfs selbst: sein Entwurf, mit Beispielangaben aus den Firmenstammdaten
		sample = h.frameData(r.Context(), sample, formsUserID(r), "Titel des Dokuments")
		tpl.HeadMode, tpl.FootMode = protocol.FrameOwn, protocol.FrameOwn
	}
	if document.PrintsSessions(tpl) {
		sample.Tables[document.SessionsSource] = document.SampleSessions()
	}
	protocol.SampleRepeats(tpl, &sample, 3)
	data, err := h.renderPrint(r.Context(), h.db, tpl, sample, st, protocol.RenderOptions{CreationDate: time.Now()}, formsUserID(r))
	if err != nil {
		http.Error(w, h.docMsg(r, err), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", `inline; filename="`+strings.ReplaceAll(doc.Number, `"`, "")+`-Vorschau.pdf"`)
	w.Header().Set("Cache-Control", "private, no-store")
	_, _ = w.Write(data)
}

// docStampFor lädt die Angaben des Dokuments für Kopf und Historie (Revision rev eines Dokuments).
func (h *Handler) docStampFor(ctx context.Context, docID string, revNum int) (*protocol.DocStamp, error) {
	if docID == "" || revNum <= 0 || h.db == nil {
		return nil, nil
	}
	doc, err := h.docStore().Get(ctx, h.db, docID)
	if err != nil {
		return nil, err
	}
	rev, err := h.docStore().Revision(ctx, h.db, docID, revNum)
	if err != nil {
		return nil, err
	}
	ds := &protocol.DocStamp{Number: doc.Number, Name: doc.Name, Revision: rev.Rev, State: rev.State, CreatedBy: rev.CreatedName,
		ReviewedBy: rev.ReviewedName, ReleasedBy: rev.ReleasedName}
	if rev.ValidFrom != nil {
		ds.ValidFrom = *rev.ValidFrom
	}
	if rev.ReleasedAt != nil {
		ds.ReleasedAt = *rev.ReleasedAt
	}
	hist, err := h.docStore().History(ctx, h.db, docID, rev.Rev)
	if err != nil {
		return nil, err
	}
	for _, e := range hist {
		ds.History = append(ds.History, protocol.HistoryRow{Rev: e.Rev, At: e.At, Author: e.Author, Note: e.Note})
	}
	return ds, nil
}

// protoStamp: Stempel eines Protokolls samt den Angaben seines Dokuments (Dok.-Nr., Revision, Historie).
func (h *Handler) protoStamp(ctx context.Context, p *protocol.Protocol) (protocol.Stamp, error) {
	s := p.Stamp()
	var err error
	s.Doc, err = h.docStampFor(ctx, p.DocumentID, p.DocumentRevision)
	return s, err
}
