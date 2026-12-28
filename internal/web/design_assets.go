package web

// Bild-Assets der Dokumente (Tabelle doc_assets, Migration 439; Entwurf Abschnitt 3.1): Hochladen mit design.edit an der
// Abteilung des Dokuments, Ausliefern nur über diese geprüfte Route mit Sicht auf das Dokument. Typ und Größe prüft der Server am
// Inhalt (document.AssetMime), nie am Namen oder an der Angabe des Browsers.

import (
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"pdh/internal/modules/document"
)

// designAssetUpload: POST /design/d/{id}/assets (multipart, Feld „file“) – legt das Bild an und meldet Kennung und Adresse.
func (h *Handler) DesignAssetUpload(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	id := chi.URLParam(r, "id")
	if !isUUIDString(id) {
		http.Error(w, tr(lang, "Das Dokument gibt es nicht."), http.StatusNotFound)
		return
	}
	doc, err := h.docStore().Get(r.Context(), h.db, id)
	if err != nil || !h.designHas(r, permDesignView, doc) {
		http.Error(w, tr(lang, "Das Dokument gibt es nicht."), http.StatusNotFound)
		return
	}
	if !h.designHas(r, permDesignEdit, doc) {
		http.Error(w, tr(lang, "Dir fehlt das Recht „Design: gestalten und speichern“ für dieses Dokument."), http.StatusForbidden)
		return
	}
	if h.protoStandIn(r) {
		http.Error(w, tr(lang, msgProtoStandIn), http.StatusForbidden)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, document.MaxAssetBytes+(64<<10))
	f, hdr, err := r.FormFile("file")
	if err != nil {
		http.Error(w, tr(lang, "Das Bild ist zu groß oder fehlt."), http.StatusRequestEntityTooLarge)
		return
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, document.MaxAssetBytes+1))
	if err != nil {
		http.Error(w, tr(lang, "Das Bild lässt sich nicht lesen."), http.StatusBadRequest)
		return
	}
	a, err := h.docStore().SaveAsset(r.Context(), h.db, id, hdr.Filename, data, formsUserID(r))
	switch {
	case errors.Is(err, document.ErrAssetType):
		http.Error(w, tr(lang, "Erlaubt sind PNG, JPEG, GIF und WebP."), http.StatusUnsupportedMediaType)
		return
	case errors.Is(err, document.ErrAssetSize):
		http.Error(w, tr(lang, "Das Bild ist leer oder größer als 10 MB."), http.StatusRequestEntityTooLarge)
		return
	case err != nil:
		http.Error(w, h.errText(r, err), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(`{"id":"` + a.ID + `","mime":"` + a.Mime + `","size":` + strconv.Itoa(a.Size) + `,"url":"/design/assets/` + a.ID + `"}`))
}

// DesignAssetFile: GET /design/assets/{id} – das Bild, wenn die Person das Dokument sehen darf.
func (h *Handler) DesignAssetFile(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	if name := chi.URLParam(r, "id"); isDesignFontName(name) { // importierte Schrift (design_import.go): für alle, die Vorlagen sehen dürfen
		f, ok := h.designFontFile(r.Context(), name)
		if !ok || !h.hasPerm(r, permDesignView) {
			http.Error(w, tr(lang, "Diese Schrift gibt es nicht."), http.StatusNotFound)
			return
		}
		writeSlideAsset(w, r, f, "private, max-age=3600")
		return
	}
	a, err := h.docStore().GetAsset(r.Context(), h.db, chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, tr(lang, "Das Bild gibt es nicht."), http.StatusNotFound)
		return
	}
	doc, err := h.docStore().Get(r.Context(), h.db, a.DocumentID)
	if err != nil || !h.designSees(r, doc) {
		http.Error(w, tr(lang, "Das Bild gibt es nicht."), http.StatusNotFound) // nicht verraten, ob es existiert
		return
	}
	hd := w.Header()
	hd.Set("Content-Type", a.Mime)
	hd.Set("Content-Length", strconv.Itoa(len(a.Data)))
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	hd.Set("Content-Disposition", "inline")
	hd.Set("Cache-Control", "private, max-age=3600")
	_, _ = w.Write(a.Data)
}
