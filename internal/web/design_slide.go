package web

// Profil Folie des gemeinsamen Designers (Paket 1, 0.82.344; Entwurf docs/superpowers/specs/2026-12-22-folien-designer-design.md).
// „Eigene Folie“ wird auf der Zeichenfläche gestaltet: Text mit Schrift, Farbe und Hintergrund, Bild, Form, Uhr/Datum. Die Seite
// lädt die Definition der freigegebenen Revision, speichert als neue Revision (Folien sind Firmendokumente und sofort
// freigegeben), legt neue Folien aus Vorlagen an, dupliziert und wandelt die Folienart „Text“ um. Die Wiedergabe am Terminal und im
// Bildschirmschoner liefert dasselbe Dokument (document.RenderScreen) – die Bilder über die Wege /terminal/slides/{id}/asset/{bild}
// und /schoner/slides/{id}/asset/{bild}.
//
// Rechte: Gestalten und Speichern design.edit an der Abteilung des Dokuments (Firmendokument: überall); neue Folien, Kopien und
// die Umwandlung legen eine Zeile des Infobildschirms an und brauchen wie dort forms.slides überall (slidesAllowed).

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/modules/designpack"
	"pdh/internal/modules/document"
)

const (
	designSlidePage    = "design-slide"
	designSlideListMax = 60              // Folien in der Übersicht
	designSlideMaxBody = 2 << 20         // größte Definition beim Speichern
	slideDesignNote    = "Im Designer geändert"
	slideCopyNote      = "Kopie aus dem Designer"
	slideConvertNote   = "Aus der Textfolie umgewandelt"
	slideAssetCacheAge = "private, max-age=300"
)

// designSlideRow: eine Folie der Übersicht (Vorschau als ScreenDoc, gezeichnet vom Player-Code im Browser).
type designSlideRow struct {
	DocID   string          `json:"doc"`
	SlideID string          `json:"slide"`
	Title   string          `json:"title"`
	Active  bool            `json:"active"`
	Current bool            `json:"current"`
	Screen  json.RawMessage `json:"screen,omitempty"`
}

type designSlideData struct {
	BaseData
	Boot      map[string]any
	Name      string
	CanCreate bool
}

// slideByDocument: die Zeile des Infobildschirms zu einem Dokument.
func (h *Handler) slideByDocument(ctx context.Context, docID string) (terminalSlide, error) {
	if h.db == nil || !isUUIDString(docID) {
		return terminalSlide{}, pgx.ErrNoRows
	}
	var id string
	if err := h.db.QueryRow(ctx, `SELECT id::text FROM terminal_slides WHERE document_id = $1::uuid`, docID).Scan(&id); err != nil {
		return terminalSlide{}, err
	}
	return h.getTerminalSlide(ctx, id)
}

// designSlideDoc: das Dokument einer Folie, wenn die Person es gestalten darf; sonst Fehlermeldung samt Status.
func (h *Handler) designSlideDoc(w http.ResponseWriter, r *http.Request) (*document.Document, bool) {
	lang := h.requestLang(r)
	id := chi.URLParam(r, "id")
	if !isUUIDString(id) {
		http.Error(w, tr(lang, "Das Dokument gibt es nicht."), http.StatusNotFound)
		return nil, false
	}
	doc, err := h.docStore().Get(r.Context(), h.db, id)
	if err != nil || doc.Kind != string(document.KindSlide) || !h.designHas(r, permDesignView, doc) {
		http.Error(w, tr(lang, "Das Dokument gibt es nicht."), http.StatusNotFound)
		return nil, false
	}
	if !h.designHas(r, permDesignEdit, doc) {
		http.Error(w, tr(lang, "Dir fehlt das Recht „Design: gestalten und speichern“ für dieses Dokument."), http.StatusForbidden)
		return nil, false
	}
	return doc, true
}

// slideSampleVars: die Beispielwerte der Platzhalter auf der Zeichenfläche (wie am Bildschirm: Firmenzeile, Datum, Titel).
func (h *Handler) slideSampleVars(ctx context.Context, title string) map[string]string {
	v := h.slideScreenVars(ctx, time.Now())
	v["title"], v["doc_name"] = title, title
	return v
}

// DesignSlideEdit: GET /design/d/{id}/edit – die Zeichenfläche der Folie.
func (h *Handler) DesignSlideEdit(w http.ResponseWriter, r *http.Request) {
	doc, ok := h.designSlideDoc(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	lang := h.requestLang(r)
	slide, err := h.slideByDocument(ctx, doc.ID)
	if err != nil {
		http.Redirect(w, r, "/design?art=slide&doc="+doc.ID, http.StatusSeeOther)
		return
	}
	def, rev, err := h.docStore().ReadDefinition(ctx, h.db, doc.ID)
	if err != nil {
		http.Error(w, tr(lang, "Die Folie lässt sich nicht lesen."), http.StatusInternalServerError)
		return
	}
	if _, live := def.IsLiveSlide(); live || slide.Kind != slideKindDokument {
		// Folien mit Daten und Textfolien gestaltet man nicht auf der Fläche: zurück zur Zeile im Infobildschirm.
		http.Redirect(w, r, "/terminal-slides/"+slide.ID, http.StatusSeeOther)
		return
	}
	raw, err := document.Canonical(def)
	if err != nil {
		http.Error(w, tr(lang, "Die Folie lässt sich nicht lesen."), http.StatusInternalServerError)
		return
	}
	d := designSlideData{BaseData: h.baseData(r, "design-slide", "Folie gestalten", "Design"), Name: slide.Title}
	d.CanCreate = h.hasPermEverywhere(r, permTerminalSlides)

	slides, _ := h.listTerminalSlides(ctx, false)
	var ids []string
	for _, s := range slides {
		if s.Kind == slideKindDokument && s.DocumentID != "" {
			ids = append(ids, s.DocumentID)
		}
	}
	docs, _ := h.loadSlideDocs(ctx, ids)
	var rows []designSlideRow
	for _, s := range slides {
		if s.Kind != slideKindDokument || s.DocumentID == "" || len(rows) >= designSlideListMax {
			continue
		}
		row := designSlideRow{DocID: s.DocumentID, SlideID: s.ID, Title: s.Title, Active: s.Active, Current: s.DocumentID == doc.ID}
		if sd, have := docs.def[s.DocumentID]; have {
			row.Screen = screenJSON(document.RenderScreen(sd, h.slideSampleVars(ctx, s.Title)))
		}
		rows = append(rows, row)
	}
	var catalog, templates []map[string]string
	if info, ok := document.Info(document.KindSlide); ok {
		keys := make([]string, 0, len(info.Catalog.Fields))
		for k := range info.Catalog.Fields {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			catalog = append(catalog, map[string]string{"key": k, "label": tr(lang, info.Catalog.Fields[k])})
		}
	}
	for _, t := range document.SlideTemplates {
		templates = append(templates, map[string]string{"key": t.Key, "label": tr(lang, t.Label)})
	}
	blocks, styles := h.designLibraryBoot(ctx)
	base := "/design/d/" + doc.ID
	d.Boot = map[string]any{
		"doc": doc.ID, "slide": slide.ID, "name": slide.Title, "rev": rev, "def": json.RawMessage(raw),
		"insert": h.designInsertBoot(lang, doc), "vars": h.slideSampleVars(ctx, slide.Title), "catalog": catalog, "templates": templates, "fonts": h.designFonts(ctx, lang, designpack.DefinitionFonts(def)),
		"blocks": blocks, "styles": styles,
		"clocks": document.ClockFormats, "slides": rows, "canCreate": d.CanCreate, "active": slide.Active,
		"liveKinds": designSlideLiveKinds(lang), "valueSources": designSlideValueSources(lang), "maxData": document.MaxDataObjects,
		"canRelease": h.mayReleaseSaver(r), "saverOn": slide.SaverRelease,
		"urls": map[string]string{"save": base + "/save", "assets": base + "/assets", "duplicate": base + "/duplicate", "block": base + "/block", "export": base + "/export",
			"pick": base + "/pick", "preview": base + "/preview", "new": "/design/slides/new", "list": "/terminal-slides", "old": "/documents/" + doc.ID, "edit": "/design/d/"},
	}
	hideOld := h.oldEditorsHidden(ctx)
	if hideOld {
		d.Boot["urls"].(map[string]string)["old"] = "" // Schalter „Alte Editoren ausblenden“ (design_migrate.go)
	}
	h.attachDesignEditFrame(r, &d.BaseData, designSlidePage, doc, designEditKindFor(document.KindSlide, ""))
	h.render(w, "design_slide", d)
}

// slideEditorURL: die Zeichenfläche der Folie, sonst (ohne Recht zum Gestalten) der Editor der Dokumente.
func (h *Handler) slideEditorURL(r *http.Request, docID string) string {
	if h.hasPermEverywhere(r, permDesignEdit) {
		return designSlideRedirectURL(docID, "")
	}
	return "/documents/" + docID
}

// designSlideSaveBody: Anfrage von POST /design/d/{id}/save.
type designSlideSaveBody struct {
	Rev   int             `json:"rev"`
	Force bool            `json:"force"`
	Def   json.RawMessage `json:"def"`
}

func slideJSON(w http.ResponseWriter, status int, v map[string]any) {
	writeJSON(w, status, v)
}

// DesignSlideSave: POST /design/d/{id}/save – die Folie als neue Revision speichern (sofort freigegeben). Stimmt die Nummer
// der Revision, die die Seite geladen hat, nicht mehr mit der freigegebenen überein, kommt 409; „force“ speichert trotzdem.
func (h *Handler) DesignSlideSave(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	doc, ok := h.designSlideDoc(w, r)
	if !ok {
		return
	}
	if h.protoStandIn(r) {
		slideJSON(w, http.StatusForbidden, map[string]any{"error": tr(lang, msgProtoStandIn)})
		return
	}
	ctx := r.Context()
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, designSlideMaxBody))
	var body designSlideSaveBody
	if err == nil {
		err = json.Unmarshal(raw, &body)
	}
	if err != nil || len(body.Def) == 0 {
		slideJSON(w, http.StatusBadRequest, map[string]any{"error": tr(lang, "Die Folie ist zu groß oder nicht lesbar.")})
		return
	}
	def, err := document.Decode(body.Def)
	if err != nil {
		slideJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": tr(lang, "Die Folie ist nicht lesbar.")})
		return
	}
	if _, live := def.IsLiveSlide(); live {
		slideJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": tr(lang, "Eine Folie mit Daten wird im Infobildschirm eingestellt, nicht auf der Zeichenfläche.")})
		return
	}
	if ps := document.Validate(document.KindSlide, def); len(ps) > 0 {
		slideJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": tr(lang, "Die Folie ist nicht gültig: ") + ps[0].Text, "path": ps[0].Path})
		return
	}
	prev, _, err := h.docStore().ReadDefinition(ctx, h.db, doc.ID)
	if err != nil {
		slideJSON(w, http.StatusInternalServerError, map[string]any{"error": h.errText(r, err)})
		return
	}
	if msg := h.designFontProblem(r, designpack.DefinitionFonts(prev), designpack.DefinitionFonts(def)); msg != "" {
		slideJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": msg})
		return
	}
	msg, err := h.designSlideCheckData(r, prev, def)
	if err != nil {
		slideJSON(w, http.StatusInternalServerError, map[string]any{"error": h.errText(r, err)})
		return
	}
	if msg != "" {
		slideJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": msg})
		return
	}
	own, err := h.docStore().AssetsOwned(ctx, h.db, doc.ID, def.AssetIDs())
	if err != nil {
		slideJSON(w, http.StatusInternalServerError, map[string]any{"error": h.errText(r, err)})
		return
	}
	if !own {
		slideJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": tr(lang, "Ein Bild gehört nicht zu dieser Folie.")})
		return
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		slideJSON(w, http.StatusInternalServerError, map[string]any{"error": h.errText(r, err)})
		return
	}
	defer tx.Rollback(ctx) //nolint:errcheck // nach Commit wirkungslos
	var cur int
	if err := tx.QueryRow(ctx, `SELECT r.rev FROM documents d JOIN document_revisions r ON r.id = d.current_revision_id
		WHERE d.id = $1::uuid FOR UPDATE OF d`, doc.ID).Scan(&cur); err != nil {
		slideJSON(w, http.StatusNotFound, map[string]any{"error": tr(lang, "Das Dokument gibt es nicht.")})
		return
	}
	if cur != body.Rev && !body.Force {
		slideJSON(w, http.StatusConflict, map[string]any{"error": tr(lang, "Ein anderer hat die Folie inzwischen gespeichert."), "rev": cur, "conflict": true})
		return
	}
	changed, err := h.docStore().PublishSlide(ctx, tx, doc.ID, "", def, slideDesignNote)
	switch {
	case errors.Is(err, document.ErrSlideInReview):
		slideJSON(w, http.StatusConflict, map[string]any{"error": tr(lang, "Das Dokument der Folie ist in Prüfung.")})
		return
	case err != nil:
		slideJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": h.errText(r, err)})
		return
	}
	if changed {
		// Der Stand der Folie im Infobildschirm ändert sich mit: Terminals und Schoner laden neu.
		if _, err := tx.Exec(ctx, `UPDATE terminal_slides SET updated_at = NOW() WHERE document_id = $1::uuid`, doc.ID); err != nil {
			slideJSON(w, http.StatusInternalServerError, map[string]any{"error": h.errText(r, err)})
			return
		}
	}
	// Datenobjekte ändern, ohne die Schoner-Freigabe erteilen zu dürfen: die Freigabe fällt (im Zweifel verschließen).
	revoked := false
	if key := slideDataKey(def); key != "" && key != slideDataKey(prev) && !h.mayReleaseSaver(r) {
		tag, err := tx.Exec(ctx, `UPDATE terminal_slides SET screensaver_release = false, updated_at = NOW() WHERE document_id = $1::uuid AND screensaver_release`, doc.ID)
		if err != nil {
			slideJSON(w, http.StatusInternalServerError, map[string]any{"error": h.errText(r, err)})
			return
		}
		revoked = tag.RowsAffected() > 0
	}
	if err := tx.QueryRow(ctx, `SELECT r.rev FROM documents d JOIN document_revisions r ON r.id = d.current_revision_id WHERE d.id = $1::uuid`, doc.ID).Scan(&cur); err != nil {
		slideJSON(w, http.StatusInternalServerError, map[string]any{"error": h.errText(r, err)})
		return
	}
	if err := tx.Commit(ctx); err != nil {
		slideJSON(w, http.StatusInternalServerError, map[string]any{"error": h.errText(r, err)})
		return
	}
	if changed || revoked {
		h.notifySlideTerminals()
	}
	slideJSON(w, http.StatusOK, map[string]any{"ok": true, "rev": cur, "changed": changed, "saverRevoked": revoked})
}

// slideTitleFromForm: Titel aus einem Formularfeld (gekürzt, ohne Steuerzeichen).
func slideTitleFromForm(r *http.Request, dflt string) string {
	t := strings.Map(func(c rune) rune {
		if c < 32 || c == 127 {
			return -1
		}
		return c
	}, strings.TrimSpace(r.FormValue("title")))
	if rs := []rune(t); len(rs) > slideMaxTitle {
		t = string(rs[:slideMaxTitle])
	}
	if t == "" {
		return dflt
	}
	return t
}

// publishSlideDefinition legt die Definition als Revision der Folie ab (nach dem Anlegen: Revision 2, damit die Folie erscheint).
func (h *Handler) publishSlideDefinition(ctx context.Context, docID, name string, def document.Definition, note string) error {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // nach Commit wirkungslos
	if _, err := h.docStore().PublishSlide(ctx, tx, docID, name, def, note); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE terminal_slides SET updated_at = NOW() WHERE document_id = $1::uuid`, docID); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	h.notifySlideTerminals()
	return nil
}

func designSlideRedirectURL(docID, note string) string {
	u := "/design/d/" + docID + "/edit"
	if note != "" {
		u += "?note=" + note
	}
	return u
}

// DesignSlideNew: POST /design/slides/new (title, template) – neue eigene Folie aus einer Vorlage (ausgeschaltet), danach auf die Zeichenfläche.
func (h *Handler) DesignSlideNew(w http.ResponseWriter, r *http.Request) {
	if !h.slidesAllowed(w, r) {
		return
	}
	lang := h.requestLang(r)
	if err := r.ParseForm(); err != nil {
		http.Error(w, tr(lang, "Die Eingabe ist ungültig."), http.StatusBadRequest)
		return
	}
	tpl := r.FormValue("template")
	if tpl == "" {
		tpl = "blank"
	}
	if !document.ValidSlideTemplate(tpl) {
		http.Error(w, tr(lang, "Diese Vorlage gibt es nicht."), http.StatusBadRequest)
		return
	}
	title := slideTitleFromForm(r, tr(lang, "Neue Folie"))
	s := terminalSlide{Kind: slideKindDokument, Title: title, DurationSeconds: slideDefaultSeconds} // ausgeschaltet, bis jemand sie einschaltet: leer oder halb fertig gehört sie auf keinen Bildschirm
	if err := h.saveTerminalSlide(r.Context(), &s); err != nil {
		componentLog("terminal").Error().Err(err).Msg("neue folie aus vorlage")
		http.Error(w, h.errText(r, err), http.StatusInternalServerError)
		return
	}
	if err := h.publishSlideDefinition(r.Context(), s.DocumentID, "", document.SlideTemplateDefinition(tpl, title), slideDesignNote); err != nil {
		componentLog("terminal").Error().Err(err).Msg("vorlage der neuen folie")
		// Die Folie besteht (leer, am Bildschirm unsichtbar); die Zeichenfläche öffnet sie trotzdem.
	}
	http.Redirect(w, r, designSlideRedirectURL(s.DocumentID, "neu"), http.StatusSeeOther)
}

// DesignSlideDuplicate: POST /design/d/{id}/duplicate – Kopie der Folie (samt Bildern), ausgeschaltet bis jemand sie einschaltet.
func (h *Handler) DesignSlideDuplicate(w http.ResponseWriter, r *http.Request) {
	doc, ok := h.designSlideDoc(w, r)
	if !ok {
		return
	}
	if !h.slidesAllowed(w, r) {
		return
	}
	ctx := r.Context()
	lang := h.requestLang(r)
	src, err := h.slideByDocument(ctx, doc.ID)
	if err != nil || src.Kind != slideKindDokument {
		http.Error(w, tr(lang, "Nur eine eigene Folie lässt sich kopieren."), http.StatusUnprocessableEntity)
		return
	}
	def, _, err := h.docStore().ReadDefinition(ctx, h.db, doc.ID)
	if err != nil {
		http.Error(w, tr(lang, "Die Folie lässt sich nicht lesen."), http.StatusInternalServerError)
		return
	}
	// Die Kopie zeigt dieselben Daten: Was die Person nicht sehen darf, darf sie nicht vervielfältigen (wie beim Einlesen).
	for _, o := range def.AllDataObjects() {
		msg, err := h.slideDataProblem(r, o, nil)
		if err != nil {
			componentLog("terminal").Error().Err(err).Msg("folie kopieren: datenbezüge")
			http.Error(w, h.errText(r, err), http.StatusInternalServerError)
			return
		}
		if msg != "" {
			http.Error(w, tr(lang, "Diese Folie lässt sich nicht duplizieren: Sie zeigt Daten, die du nicht sehen darfst oder die es nicht mehr gibt."), http.StatusUnprocessableEntity)
			return
		}
	}
	title := src.Title + " " + tr(lang, "(Kopie)")
	if rs := []rune(title); len(rs) > slideMaxTitle {
		title = string(rs[:slideMaxTitle])
	}
	cp := terminalSlide{Kind: slideKindDokument, Title: title, DurationSeconds: src.DurationSeconds, Active: false}
	if err := h.saveTerminalSlide(ctx, &cp); err != nil {
		componentLog("terminal").Error().Err(err).Msg("folie kopieren")
		http.Error(w, h.errText(r, err), http.StatusInternalServerError)
		return
	}
	nd, err := document.CloneDefinition(def)
	if err == nil {
		var m map[string]string
		if m, err = h.docStore().CopyAssets(ctx, h.db, doc.ID, cp.DocumentID, nd.AssetIDs()); err == nil {
			nd.RemapAssets(m)
			err = h.publishSlideDefinition(ctx, cp.DocumentID, "", nd, slideCopyNote)
		}
	}
	if err != nil {
		componentLog("terminal").Error().Err(err).Msg("folie kopieren: inhalt")
		http.Error(w, tr(lang, "Die Kopie wurde angelegt, ihr Inhalt konnte aber nicht übernommen werden."), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, designSlideRedirectURL(cp.DocumentID, "kopie"), http.StatusSeeOther)
}

// TerminalSlideConvertWeb: POST /terminal-slides/{id}/convert – eine Textfolie wird eine frei gestaltete Folie (einmalig):
// Titel und Text werden Objekte, Hintergrund, Schriftfarbe und Schrift kommen in den Master. Aussehen am Bildschirm bleibt gleich.
func (h *Handler) TerminalSlideConvertWeb(w http.ResponseWriter, r *http.Request) {
	if !h.slidesAllowed(w, r) {
		return
	}
	ctx := r.Context()
	lang := h.requestLang(r)
	s, err := h.getTerminalSlide(ctx, chi.URLParam(r, "id"))
	if errors.Is(err, pgx.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, h.errText(r, err), http.StatusInternalServerError)
		return
	}
	if s.Kind != slideKindText {
		http.Error(w, tr(lang, "Nur eine Textfolie lässt sich umwandeln."), http.StatusUnprocessableEntity)
		return
	}
	def := document.SlideFromText(s.Title, s.Body, s.EffBG(), s.EffFG(), s.EffFont())
	tx, err := h.db.Begin(ctx)
	if err != nil {
		http.Error(w, h.errText(r, err), http.StatusInternalServerError)
		return
	}
	defer tx.Rollback(ctx) //nolint:errcheck // nach Commit wirkungslos
	var docID string
	if err := tx.QueryRow(ctx, `SELECT COALESCE(document_id::text, '') FROM terminal_slides WHERE id = $1::uuid AND kind = $2 FOR UPDATE`,
		s.ID, slideKindText).Scan(&docID); err != nil {
		http.Error(w, tr(lang, "Nur eine Textfolie lässt sich umwandeln."), http.StatusConflict)
		return
	}
	st := h.docStore()
	name := slideDocName(&s)
	if docID == "" {
		if docID, err = st.CreateReleasedSlide(ctx, tx, name, document.SlideLiveDefinition(liveOf(s)), document.SlideImportNote); err != nil {
			http.Error(w, h.errText(r, err), http.StatusInternalServerError)
			return
		}
	}
	if _, err = st.PublishSlide(ctx, tx, docID, name, def, slideConvertNote); err == nil {
		_, err = tx.Exec(ctx, `UPDATE terminal_slides SET kind = $2, document_id = $3::uuid, updated_at = NOW() WHERE id = $1::uuid`, s.ID, slideKindDokument, docID)
	}
	if err != nil {
		componentLog("terminal").Error().Err(err).Msg("textfolie umwandeln")
		http.Error(w, h.errText(r, err), http.StatusInternalServerError)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		http.Error(w, h.errText(r, err), http.StatusInternalServerError)
		return
	}
	h.notifySlideTerminals()
	http.Redirect(w, r, designSlideRedirectURL(docID, "umgewandelt"), http.StatusSeeOther)
}

// slideViewerAsset: das Bild einer frei gestalteten Folie für Terminal oder Schoner. Die Folie muss aktiv sein (beim Schoner auch
// freigegeben), das Bild muss in der freigegebenen Fassung stehen und zum Dokument der Folie gehören. Nichts von alledem verrät,
// ob es das Bild sonst gibt (immer nur 404).
func (h *Handler) slideViewerAsset(ctx context.Context, slideID, assetID string, saver bool) (*document.Asset, error) {
	isFont := isDesignFontName(assetID)
	if h.db == nil || !slideUUIDRe.MatchString(slideID) || !(isFont || document.ValidAssetID(assetID)) {
		return nil, pgx.ErrNoRows
	}
	q := `SELECT document_id::text FROM terminal_slides WHERE id = $1::uuid AND kind = $2 AND active AND document_id IS NOT NULL`
	if saver {
		q += ` AND screensaver_release`
	}
	var docID string
	if err := h.db.QueryRow(ctx, q, slideID, slideKindDokument).Scan(&docID); err != nil {
		return nil, err
	}
	def, rev, err := h.docStore().ReadDefinition(ctx, h.db, docID)
	if isFont && err == nil && rev >= 2 { // Schriften nur, wenn die Folie sie nutzt
		if slices.Contains(designpack.DefinitionFonts(def), strings.TrimSuffix(assetID, "-b")) {
			if f, ok := h.designFontFile(ctx, assetID); ok {
				return f, nil
			}
		}
		return nil, pgx.ErrNoRows
	}
	if err != nil || rev < 2 || !slices.Contains(def.AssetIDs(), assetID) {
		return nil, pgx.ErrNoRows
	}
	a, err := h.docStore().GetAsset(ctx, h.db, assetID)
	if err != nil || a.DocumentID != docID {
		return nil, pgx.ErrNoRows
	}
	return a, nil
}

// writeSlideAsset: Bild mit ETag, ohne Ausführung (sandbox), nie als anderer Typ gedeutet.
func writeSlideAsset(w http.ResponseWriter, r *http.Request, a *document.Asset, cache string) {
	sum := sha256.Sum256(a.Data)
	etag := `"` + hex.EncodeToString(sum[:8]) + `"`
	hd := w.Header()
	hd.Set("ETag", etag)
	hd.Set("Cache-Control", cache)
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	hd.Set("Content-Type", a.Mime)
	hd.Set("Content-Length", strconv.Itoa(len(a.Data)))
	_, _ = w.Write(a.Data)
}

// TerminalSlideAsset: GET /terminal/slides/{id}/asset/{bild} – nur mit der Anmeldung des Terminals.
func (h *Handler) TerminalSlideAsset(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.globalTerminal(w, r); !ok {
		return
	}
	a, err := h.slideViewerAsset(r.Context(), chi.URLParam(r, "id"), chi.URLParam(r, "aid"), false)
	if errors.Is(err, pgx.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		componentLog("terminal").Error().Err(err).Msg("folienbild lesen")
		http.Error(w, "Das Bild konnte nicht gelesen werden", http.StatusInternalServerError)
		return
	}
	writeSlideAsset(w, r, a, slideAssetCacheAge)
}

// SaverSlideAsset: GET /schoner/slides/{id}/asset/{bild} – nur Bilder aktiver, für den Schoner freigegebener Folien, nur mit
// Ausweis (sonst 401); die Prüfung steht wie bei den Bildfolien (SaverSlideImage) in jedem Abruf.
func (h *Handler) SaverSlideAsset(w http.ResponseWriter, r *http.Request) {
	pass, ok, perr := h.saverPassFrom(r)
	if perr != nil {
		componentLog("schoner").Error().Err(perr).Msg("folienbild: ausweis nicht prüfbar")
		saverFail(w, http.StatusServiceUnavailable, "Die Folien sind gerade nicht erreichbar.")
		return
	}
	ctx := r.Context()
	if ok && strings.HasPrefix(pass.Device, saverPCDevicePrefix) {
		_, active, err := h.saverPassProfile(ctx, pass)
		if err != nil {
			saverFail(w, http.StatusServiceUnavailable, "Die Folien sind gerade nicht erreichbar.")
			return
		}
		ok = active
	}
	if !ok {
		saverFail(w, http.StatusUnauthorized, "Kein gültiger Ausweis des Bildschirmschoners.")
		return
	}
	if !h.saverBrowserOn(ctx, pass) {
		http.NotFound(w, r)
		return
	}
	a, err := h.slideViewerAsset(ctx, chi.URLParam(r, "id"), chi.URLParam(r, "aid"), true)
	if errors.Is(err, pgx.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		componentLog("schoner").Error().Err(err).Msg("folienbild lesen")
		saverFail(w, http.StatusInternalServerError, "Das Bild konnte nicht gelesen werden.")
		return
	}
	writeSlideAsset(w, r, a, "private, no-cache")
}

