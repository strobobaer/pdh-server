package web

// Bildauswahl der Designer (0.82.371): vorhandene Bilder aussuchen statt jedes Mal hochzuladen. Drei Quellen:
//
//   - brand: Firmenlogos und Anmelde-Hintergrund aus dem Erscheinungsbild (Server-Einstellungen), wie bisher „Bild aus dem PDH“
//   - asset: Bilder, die schon in Dokumenten des Designers liegen (doc_assets) – nur aus Dokumenten, die die Person sehen darf
//     (designSees, dieselbe Regel wie die Auslieferung unter /design/assets/{id})
//   - file:  Bilder der Anhänge an Anlagen, Vorgängen, Teilen usw. – nur, was die Person dort sehen darf (AttachmentRefVisible,
//     dieselbe Regel wie für /uploads und die Anhangliste der Schnittstelle)
//
// Nach außen gehen nur Kennungen („brand:app“, „asset:<id>“, „file:<id>“), Namen und die geprüfte Bildadresse
// /design/d/{id}/image?ref=…; nie ein Dateipfad. „Übernehmen“ kopiert das Bild als Bild des Dokuments (wie ein Hochladen), danach
// liefert es allein /design/assets/{id} aus. Listen kommen seitenweise (24 je Anfrage); je Anfrage werden höchstens 300 Zeilen geprüft.

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"pdh/internal/modules/attachments"
	"pdh/internal/modules/document"
)

const (
	imagePageSize = 24
	imageScanMax  = 300
	imageScanStep = 60
)

// imageItem: ein Bild in der Auswahl.
type imageItem struct {
	Ref    string `json:"ref"`
	Label  string `json:"label"`
	Source string `json:"source"`
	Sub    string `json:"sub,omitempty"`
	Thumb  string `json:"thumb"`
}

var imageMimes = []string{"image/png", "image/jpeg", "image/gif", "image/webp"}

// imageRef: Art und Kennung einer Angabe „art:kennung“.
func imageRef(ref string) (kind, id string) {
	k, v, ok := strings.Cut(ref, ":")
	if !ok || v == "" || len(v) > 64 {
		return "", ""
	}
	switch k {
	case "brand":
		if v == "app" || v == "print" || v == "export" || v == "login_bg" {
			return k, v
		}
	case "asset", "file":
		if isUUIDString(v) {
			return k, strings.ToLower(v)
		}
	}
	return "", ""
}

// imageDocFor: das Dokument der Anfrage; needEdit: Gestalten-Recht, sonst Ansehen. Antwortet selbst bei einem Fehler.
func (h *Handler) imageDocFor(w http.ResponseWriter, r *http.Request, needEdit bool) *document.Document {
	lang := h.requestLang(r)
	fail := func(status int, msg string) { writeJSON(w, status, map[string]any{"error": tr(lang, msg)}) }
	id := chi.URLParam(r, "id")
	if !isUUIDString(id) || h.db == nil {
		fail(http.StatusNotFound, "Das Dokument gibt es nicht.")
		return nil
	}
	doc, err := h.docStore().Get(r.Context(), h.db, id)
	if err != nil || !h.designHas(r, permDesignView, doc) {
		fail(http.StatusNotFound, "Das Dokument gibt es nicht.")
		return nil
	}
	if needEdit {
		if !h.designHas(r, permDesignEdit, doc) {
			fail(http.StatusForbidden, "Dir fehlt das Recht „Design: gestalten und speichern“ für dieses Dokument.")
			return nil
		}
		if h.protoStandIn(r) {
			fail(http.StatusForbidden, msgProtoStandIn)
			return nil
		}
	}
	return doc
}

func imageThumbURL(docID, ref string) string {
	return "/design/d/" + docID + "/image?ref=" + url.QueryEscape(ref)
}

// DesignImages: GET /design/d/{id}/images?src=all|brand|asset|file&q=&next= – die Bilder, die die Person nehmen darf.
func (h *Handler) DesignImages(w http.ResponseWriter, r *http.Request) {
	doc := h.imageDocFor(w, r, false)
	if doc == nil {
		return
	}
	lang := h.requestLang(r)
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if len([]rune(q)) > 60 {
		q = string([]rune(q)[:60])
	}
	src := r.URL.Query().Get("src")
	next, _ := strconv.Atoi(r.URL.Query().Get("next"))
	if next < 0 || next > 1_000_000 {
		next = 0
	}
	ctx := r.Context()
	out := struct {
		Items []imageItem `json:"items"`
		More  bool        `json:"more"`
		Next  int         `json:"next"`
	}{Items: []imageItem{}}
	add := func(list []imageItem) { out.Items = append(out.Items, list...) }
	switch src {
	case "brand":
		add(h.imageBrandItems(doc.ID, lang, q))
	case "asset":
		items, nx, more := h.imageAssetItems(r, ctx, doc.ID, q, next, imagePageSize)
		add(items)
		out.Next, out.More = nx, more
	case "file":
		items, nx, more := h.imageFileItems(r, ctx, doc.ID, q, next, imagePageSize)
		add(items)
		out.Next, out.More = nx, more
	default: // Überblick: je Quelle die ersten Treffer
		add(h.imageBrandItems(doc.ID, lang, q))
		items, _, _ := h.imageAssetItems(r, ctx, doc.ID, q, 0, 12)
		add(items)
		items, _, _ = h.imageFileItems(r, ctx, doc.ID, q, 0, 12)
		add(items)
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *Handler) imageBrandItems(docID, lang, q string) []imageItem {
	var out []imageItem
	for _, s := range h.insertBrandSources(lang) {
		if q != "" && !strings.Contains(strings.ToLower(s["label"]), strings.ToLower(q)) {
			continue
		}
		ref := "brand:" + s["key"]
		out = append(out, imageItem{Ref: ref, Label: s["label"], Source: "brand", Thumb: imageThumbURL(docID, ref)})
	}
	return out
}

// imageAssetItems: Bilder aus Dokumenten, die die Person sehen darf; die der eigenen Vorlage zuerst. Gibt die nächste Startposition
// (der Rohzeilen) und ob es weitere gibt zurück.
func (h *Handler) imageAssetItems(r *http.Request, ctx context.Context, docID, q string, offset, want int) ([]imageItem, int, bool) {
	seen := map[string]bool{}
	var out []imageItem
	scanned := 0
	for len(out) < want && scanned < imageScanMax {
		rows, err := h.db.Query(ctx, `
			SELECT id::text, document_id::text, name
			FROM doc_assets
			WHERE ($1 = '' OR name ILIKE '%' || $1 || '%')
			ORDER BY (document_id = $2::uuid) DESC, created_at DESC, id
			LIMIT $3 OFFSET $4`, escapeLike(q), docID, imageScanStep, offset+scanned)
		if err != nil {
			componentLog("design").Warn().Err(err).Msg("bildauswahl: bilder lesen")
			return out, offset + scanned, false
		}
		type row struct{ id, doc, name string }
		var batch []row
		for rows.Next() {
			var x row
			if err := rows.Scan(&x.id, &x.doc, &x.name); err == nil {
				batch = append(batch, x)
			}
		}
		rows.Close()
		for i, x := range batch {
			if len(out) >= want {
				return out, offset + scanned + i, true
			}
			vis, known := seen[x.doc]
			if !known {
				d, err := h.docStore().Get(ctx, h.db, x.doc)
				vis = err == nil && h.designSees(r, d)
				seen[x.doc] = vis
			}
			if vis {
				ref := "asset:" + x.id
				label := x.name
				if label == "" {
					label = "–"
				}
				sub := ""
				if x.doc != docID {
					sub = "↗"
				}
				out = append(out, imageItem{Ref: ref, Label: label, Source: "asset", Sub: sub, Thumb: imageThumbURL(docID, ref)})
			}
		}
		scanned += len(batch)
		if len(batch) < imageScanStep {
			return out, offset + scanned, false
		}
	}
	return out, offset + scanned, len(out) >= want || scanned >= imageScanMax
}

// imageFileItems: Bilder der Anhänge, deren Datensatz die Person sehen darf.
func (h *Handler) imageFileItems(r *http.Request, ctx context.Context, docID, q string, offset, want int) ([]imageItem, int, bool) {
	seen := map[string]bool{}
	var out []imageItem
	scanned := 0
	for len(out) < want && scanned < imageScanMax {
		rows, err := h.db.Query(ctx, `
			SELECT id::text, ref_type, ref_id::text, filename, COALESCE(doc_kind, ''), filepath
			FROM attachments
			WHERE mimetype = ANY($1) AND ($2 = '' OR filename ILIKE '%' || $2 || '%')
			ORDER BY created_at DESC, id
			LIMIT $3 OFFSET $4`, imageMimes, escapeLike(q), imageScanStep, offset+scanned)
		if err != nil {
			componentLog("design").Warn().Err(err).Msg("bildauswahl: anhänge lesen")
			return out, offset + scanned, false
		}
		type row struct{ id, refType, refID, name, kind, path string }
		var batch []row
		for rows.Next() {
			var x row
			if err := rows.Scan(&x.id, &x.refType, &x.refID, &x.name, &x.kind, &x.path); err == nil {
				batch = append(batch, x)
			}
		}
		rows.Close()
		for i, x := range batch {
			if len(out) >= want {
				return out, offset + scanned + i, true
			}
			if attachmentRefPrivate(x.refType) {
				continue
			}
			key := x.refType + "|" + x.refID + "|" + x.kind
			vis, known := seen[key]
			if !known {
				v, gone, err := h.AttachmentRefVisible(r, x.refType, x.refID, x.kind, uploadsRelStored(x.path))
				vis = err == nil && v && !gone
				seen[key] = vis
			}
			if vis {
				ref := "file:" + x.id
				out = append(out, imageItem{Ref: ref, Label: x.name, Source: "file", Thumb: imageThumbURL(docID, ref)})
			}
		}
		scanned += len(batch)
		if len(batch) < imageScanStep {
			return out, offset + scanned, false
		}
	}
	return out, offset + scanned, len(out) >= want || scanned >= imageScanMax
}

// imageData liest das Bild hinter einer Angabe samt Namen – nur, wenn die Person es sehen darf. status 0 = in Ordnung.
func (h *Handler) imageData(r *http.Request, ref string) (name string, data []byte, status int, msg string) {
	ctx := r.Context()
	lang := h.requestLang(r)
	kind, id := imageRef(ref)
	switch kind {
	case "brand":
		burl := ""
		for _, s := range h.insertBrandSources(lang) {
			if s["key"] == id {
				burl = s["url"]
			}
		}
		n := brandImageName(burl)
		if n == "" {
			return "", nil, http.StatusNotFound, "Dieses Bild gibt es nicht."
		}
		f, err := os.Open(brandFile(burl))
		if err != nil {
			return "", nil, http.StatusNotFound, "Dieses Bild gibt es nicht."
		}
		defer f.Close()
		b, err := io.ReadAll(io.LimitReader(f, document.MaxAssetBytes+1))
		if err != nil {
			return "", nil, http.StatusInternalServerError, "Das Bild lässt sich nicht lesen."
		}
		return n, b, 0, ""
	case "asset":
		a, err := h.docStore().GetAsset(ctx, h.db, id)
		if err != nil {
			return "", nil, http.StatusNotFound, "Dieses Bild gibt es nicht."
		}
		d, err := h.docStore().Get(ctx, h.db, a.DocumentID)
		if err != nil || !h.designSees(r, d) {
			return "", nil, http.StatusNotFound, "Dieses Bild gibt es nicht." // nicht verraten, ob es existiert
		}
		return a.Name, a.Data, 0, ""
	case "file":
		var refType, refID, fname, fkind, fpath string
		if err := h.db.QueryRow(ctx, `SELECT ref_type, ref_id::text, filename, COALESCE(doc_kind, ''), filepath FROM attachments WHERE id = $1::uuid AND mimetype = ANY($2)`,
			id, imageMimes).Scan(&refType, &refID, &fname, &fkind, &fpath); err != nil || attachmentRefPrivate(refType) {
			return "", nil, http.StatusNotFound, "Dieses Bild gibt es nicht."
		}
		rel := uploadsRelStored(fpath)
		if rel == "" || uploadsPathTricky("/"+rel) {
			return "", nil, http.StatusNotFound, "Dieses Bild gibt es nicht."
		}
		if v, gone, err := h.AttachmentRefVisible(r, refType, refID, fkind, rel); err != nil || !v || gone {
			return "", nil, http.StatusNotFound, "Dieses Bild gibt es nicht."
		}
		full := filepath.Join(attachments.UploadDir, filepath.FromSlash(rel))
		if fi, err := os.Lstat(full); err != nil || !fi.Mode().IsRegular() {
			return "", nil, http.StatusNotFound, "Dieses Bild gibt es nicht."
		}
		f, err := os.Open(full)
		if err != nil {
			return "", nil, http.StatusNotFound, "Dieses Bild gibt es nicht."
		}
		defer f.Close()
		b, err := io.ReadAll(io.LimitReader(f, document.MaxAssetBytes+1))
		if err != nil {
			return "", nil, http.StatusInternalServerError, "Das Bild lässt sich nicht lesen."
		}
		return fname, b, 0, ""
	}
	return "", nil, http.StatusNotFound, "Dieses Bild gibt es nicht."
}

// DesignImageFile: GET /design/d/{id}/image?ref= – die Vorschau eines Bildes der Auswahl (Typ am Inhalt geprüft).
func (h *Handler) DesignImageFile(w http.ResponseWriter, r *http.Request) {
	doc := h.imageDocFor(w, r, false)
	if doc == nil {
		return
	}
	_, data, status, msg := h.imageData(r, r.URL.Query().Get("ref"))
	if status != 0 {
		http.Error(w, tr(h.requestLang(r), msg), status)
		return
	}
	mt, err := document.AssetMime(data)
	if err != nil {
		http.Error(w, tr(h.requestLang(r), "Dieses Bild gibt es nicht."), http.StatusNotFound)
		return
	}
	hd := w.Header()
	hd.Set("Content-Type", mt)
	hd.Set("Content-Length", strconv.Itoa(len(data)))
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	hd.Set("Content-Disposition", "inline")
	hd.Set("Cache-Control", "private, max-age=600")
	_, _ = w.Write(data)
}

// DesignImageUse: POST /design/d/{id}/image-use {"ref": "…"} – übernimmt das Bild als Bild dieses Dokuments (wie ein Hochladen).
func (h *Handler) DesignImageUse(w http.ResponseWriter, r *http.Request) {
	doc := h.imageDocFor(w, r, true)
	if doc == nil {
		return
	}
	lang := h.requestLang(r)
	fail := func(status int, msg string) { writeJSON(w, status, map[string]any{"error": tr(lang, msg)}) }
	var in struct {
		Ref string `json:"ref"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<10)).Decode(&in); err != nil {
		fail(http.StatusBadRequest, "Die Eingabe ist ungültig.")
		return
	}
	name, data, status, msg := h.imageData(r, in.Ref)
	if status != 0 {
		fail(status, msg)
		return
	}
	a, err := h.docStore().SaveAsset(r.Context(), h.db, doc.ID, name, data, formsUserID(r))
	switch {
	case errors.Is(err, document.ErrAssetType):
		fail(http.StatusUnsupportedMediaType, "Erlaubt sind PNG, JPEG, GIF und WebP.")
		return
	case errors.Is(err, document.ErrAssetSize):
		fail(http.StatusRequestEntityTooLarge, "Das Bild ist leer oder größer als 10 MB.")
		return
	case err != nil:
		fail(http.StatusInternalServerError, h.errText(r, err))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": a.ID, "mime": a.Mime, "size": a.Size, "url": "/design/assets/" + a.ID})
}
