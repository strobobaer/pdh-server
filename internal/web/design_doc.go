package web

// Profil Protokoll, Schein, Mail, Plan des gemeinsamen Designers (Paket 5, 0.82.356; Entwurf docs/superpowers/specs/2026-12-22-folien-designer-design.md,
// Abschnitte 1.4, 2.3, 4 und 4a). Die Seite /design/d/{id}/edit gestaltet den Entwurf einer Revision:
//
//   - Protokolle (protocol.maintenance, protocol.time) und Scheine (form.issue, form.work, form.inspection) auf der Zeichenfläche des Kerns
//     (Text, Feld, Tabelle, Kennzahl, Bild, Fotos, Linie, Kasten, Unterschriftslinien, Dokumentenkopf, Historie, Seitenzahl, Datum; Kopf und
//     Fuß des Masters; Seitenumbruch zeigt die Fläche als gestrichelte Linien). Der PDF-Zeichner setzt Tabellen und Elemente weiter in der
//     Reihenfolge der Definition untereinander (Wiederholbereiche = Tabellen), die Zeichenfläche zeigt, wo sie stehen.
//   - Schichtplan (schedule.shift): das Sonderobjekt „Planraster“ als Skizze mit den Schaltern der PlanSpec (Überschrift, Logo, Firma,
//     Anschrift, Stand, Auswahl, Verantwortliche, Pflichtangaben, Seitenzahl, Legende, Format A4/A3).
//   - Mails (mail.*): Betreff und Text mit Variablen, Fußzeile und Absendername samt Vorschau mit Beispielwerten. Die Ausgabe bleibt die
//     HTML-Mail des PDH (document.RenderMail); feste Farben dürfen dort bleiben.
//
// Freigabe, Archiv und Versand bleiben unverändert (forms.release, Protokoll-Aufträge, Regeln, Mailversand): Gespeichert wird in den Entwurf
// der Revision (SaveDraft, Stand gegen gleichzeitiges Speichern, Änderungsvermerk ab Revision 2) – wie im alten Editor. Der alte Editor
// (/documents/{id}/revisions/{rev}/edit?alt=1) bleibt erreichbar; mit dem Rückfall-Schalter „forms.fallback.protocol_editor“ führen alle
// Links wieder dorthin.
//
// Gleichheit: Der Designer ändert an einer Definition nur, was die Person ändert. Unveränderte Objekte bekommen lediglich eine Kennung
// (e<Seite>_<Nr>, h<Nr>, f<Nr>); Schriftgrößen werden für die Fläche von Punkt in Millimeter umgerechnet und zurück (Test TestDocMergeIdentity,
// PDF-Vergleich TestDocPDFEqual). Plan und Mail speichern genau die Felder, die der alte Editor kannte.
//
// Rechte: wie bei den Formularen – das bisherige Recht der Dokumente (forms.create am Dokument) UND design.edit am Dokument.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/modules/document"
	"pdh/internal/modules/protocol"
)

const (
	settingDocEditorFallback = "forms.fallback.protocol_editor"
	designDocPage            = "design-doc"
	designSpecialPage        = "design-special"
	designDocMaxBody         = 2 << 20
)

// docEditorLegacy: true = Protokolle, Scheine, Schichtplan und Mails im alten Editor gestalten.
func (h *Handler) docEditorLegacy(ctx context.Context) bool {
	return h.appSetting(ctx, settingDocEditorFallback, "0") == "1"
}

// docEditorLegacyFor: wie docEditorLegacy; den Firmenkopf gibt es nur im neuen Designer.
func (h *Handler) docEditorLegacyFor(ctx context.Context, kind string) bool {
	return !document.IsLetterhead(document.Kind(kind)) && h.docEditorLegacy(ctx)
}

// docDesignable: kann der neue Editor diese Definition verlustfrei bearbeiten? Leer = ja, sonst der Grund (deutsch). Eine Ableitung der
// Firmenvorlage und Seiten mit verschiedenen Mastern (Kopf und Fuß je Seitenart) bearbeitest du im bisherigen Editor. Eine Firmenvorlage mit
// gesperrten Teilen geht nur, solange keine Ableitung darauf aufbaut (docLockGuard, braucht die Datenbank).
func docDesignable(doc *document.Document, def document.Definition) string {
	cls := document.DesignKind(document.Kind(doc.Kind))
	if cls == "" {
		return "Dieses Dokument gestaltest du nicht im Designer."
	}
	if doc.BaseID != "" {
		return "Eine Ableitung der Firmenvorlage bearbeitest du im bisherigen Editor."
	}
	switch cls {
	case document.DesignCanvas:
		if len(def.Pages) == 0 || len(def.Masters) == 0 {
			return "Dieses Dokument hat keine Seiten oder keinen Master; es lässt sich nur im bisherigen Editor bearbeiten."
		}
		if designMasterIdx(def) < 0 {
			return "Dieses Dokument hat mehrere Master (Kopf und Fuß); es lässt sich nur im bisherigen Editor bearbeiten."
		}
	case document.DesignPlan:
		if def.Plan == nil {
			return "Dieser Schichtplan hat keine Einstellungen; er lässt sich nur im bisherigen Editor bearbeiten."
		}
	case document.DesignMail:
		if def.Mail == nil {
			return "Diese Mail-Vorlage hat keinen Text; sie lässt sich nur im bisherigen Editor bearbeiten."
		}
	}
	return ""
}

// docHasLocks: trägt die Definition gesperrte Teile (Sperrliste oder gesperrte Objekte)?
func docHasLocks(def document.Definition) bool {
	if len(def.Locked) > 0 {
		return true
	}
	for _, pg := range def.Pages {
		for _, e := range pg.Body {
			if e.Lock {
				return true
			}
		}
	}
	return false
}

// docLockGuard: eine Firmenvorlage mit gesperrten Teilen ändert der Designer nur, solange keine Ableitung darauf aufbaut. Sonst
// bekämen die Ableitungen mit neuen Kennungen an den gesperrten Objekten „Basis geändert – bitte prüfen“. Leer = erlaubt.
func docLockGuard(ctx context.Context, q document.Q, doc *document.Document, def document.Definition) string {
	if doc.BaseID != "" || !docHasLocks(def) {
		return ""
	}
	var n int
	if err := q.QueryRow(ctx, `SELECT count(*) FROM documents WHERE base_document_id = $1::uuid`, doc.ID).Scan(&n); err != nil || n > 0 {
		return "Diese Firmenvorlage hat gesperrte Teile und es bauen Ableitungen darauf auf; sie lässt sich nur im bisherigen Editor bearbeiten."
	}
	return ""
}

// docDesignableFor: docDesignable samt Prüfung der gesperrten Teile gegen die Ableitungen.
func (h *Handler) docDesignableFor(ctx context.Context, q document.Q, doc *document.Document, def document.Definition) string {
	if why := docDesignable(doc, def); why != "" {
		return why
	}
	return docLockGuard(ctx, q, doc, def)
}

// docEditHref: wohin „Bearbeiten“ eines Entwurfs führt – auf die Seite des Designers, im Rückfall, ohne das Recht dort oder bei einer
// Definition, die der neue Editor nicht kennt, in den alten Editor.
func (h *Handler) docEditHref(r *http.Request, doc *document.Document, def *document.Definition) string {
	old := "/documents/" + doc.ID + "/revisions/" + strconv.Itoa(max(formDraftRev(doc), 1)) + "/edit?alt=1"
	if document.DesignKind(document.Kind(doc.Kind)) == "" || h.docEditorLegacyFor(r.Context(), doc.Kind) || formDraftRev(doc) == 0 {
		return old
	}
	if ok, _ := h.docCan(r, doc, dactEdit); !ok || !h.designHas(r, permDesignEdit, doc) {
		return old
	}
	if def != nil && h.docDesignableFor(r.Context(), h.db, doc, *def) != "" {
		return old
	}
	return "/design/d/" + doc.ID + "/edit"
}

// designDocDoc: Dokument und Entwurf, wenn die Person sie gestalten darf; sonst Fehlerantwort.
func (h *Handler) designDocDoc(w http.ResponseWriter, r *http.Request, asJSON bool) (*document.Document, *document.Revision, bool) {
	lang := h.requestLang(r)
	fail := func(status int, msg string) (*document.Document, *document.Revision, bool) {
		if asJSON {
			writeJSON(w, status, map[string]any{"error": tr(lang, msg)})
		} else {
			http.Error(w, tr(lang, msg), status)
		}
		return nil, nil, false
	}
	id := chi.URLParam(r, "id")
	if !isUUIDString(id) {
		return fail(http.StatusNotFound, "Das Dokument gibt es nicht.")
	}
	doc, err := h.docStore().Get(r.Context(), h.db, id)
	if err != nil || document.DesignKind(document.Kind(doc.Kind)) == "" || !h.designHas(r, permDesignView, doc) || !h.formsHas(r, permFormsView, doc) {
		return fail(http.StatusNotFound, "Das Dokument gibt es nicht.")
	}
	if ok, why := h.docCan(r, doc, dactEdit); !ok {
		return fail(http.StatusForbidden, why)
	}
	if !h.designHas(r, permDesignEdit, doc) {
		return fail(http.StatusForbidden, "Dir fehlt das Recht „Design: gestalten und speichern“.")
	}
	n := formDraftRev(doc)
	if n == 0 {
		return fail(http.StatusConflict, "Es gibt keinen Entwurf. Lege auf der Seite des Dokuments eine neue Revision an.")
	}
	rev, err := h.docStore().Revision(r.Context(), h.db, doc.ID, n)
	if err != nil || rev.State != document.StateDraft {
		return fail(http.StatusConflict, "Die Revision ist kein Entwurf mehr. Bitte neu laden.")
	}
	return doc, rev, true
}

// ---------- Speichern ----------

// docSaveIn: Anfrage von POST /design/d/{id}/doc-save. Zeichenfläche (Protokoll, Schein) wie beim Formular, dazu Dokumentenkopf; Plan
// und Mail tragen ihre Einstellungen.
type docSaveIn struct {
	formSaveIn
	DocHeader *string            `json:"doc_header"`
	Plan      *document.PlanSpec `json:"plan"`
	Size      string             `json:"size"` // a4 oder a3 (Schichtplan)
	Mail      *document.MailSpec `json:"mail"`
	AllPages  *bool              `json:"all_pages"` // alle Seiten drucken (fehlt = unverändert)
}

// mergeDocCanvas setzt die Objekte der Zeichenfläche in den Entwurf (Seiten, Kopf, Fuß, Maße des Masters, Dokumentenkopf) und lässt alles
// andere der Definition unberührt.
func mergeDocCanvas(old document.Definition, in docSaveIn) (document.Definition, error) {
	raw, err := document.Canonical(old)
	if err != nil {
		return old, err
	}
	def, err := document.Decode(raw)
	if err != nil {
		return old, err
	}
	mi := designMasterIdx(def)
	if mi < 0 {
		return old, errors.New("Dieses Dokument hat mehrere Master (Kopf und Fuß); es lässt sich nur im bisherigen Editor bearbeiten.")
	}
	if len(in.Pages) < 1 || len(in.Pages) > designFormMaxPages {
		return old, errors.New("Die Seitenzahl ist ungültig.")
	}
	conv := func(els []protocol.Element) []protocol.Element {
		out := make([]protocol.Element, 0, len(els))
		for _, e := range els {
			out = append(out, formFromKern(e))
		}
		return out
	}
	m := &def.Masters[mi]
	pages := make([]document.Page, 0, len(in.Pages))
	for i, pg := range in.Pages {
		body := conv(pg.Body)
		if in.Reflow {
			reflowByPosition(body)
		}
		master := m.Key
		if i < len(old.Pages) {
			master = old.Pages[i].Master
		}
		when := ""
		switch {
		case i == 0: // die erste Seite wird immer gedruckt
		case pg.When != nil:
			when = *pg.When
		case i < len(old.Pages):
			when = old.Pages[i].When
		}
		pages = append(pages, document.Page{Master: master, Body: nzEls(body), When: when})
	}
	def.Pages = pages
	if in.AllPages != nil {
		def.AllPages = *in.AllPages
	}
	if err := setFrameModes(&def, in.formSaveIn); err != nil {
		return old, err
	}
	m.Header, m.Footer = nzEls(conv(in.Header)), nzEls(conv(in.Footer))
	if in.Margin != nil {
		m.Margin = fround(*in.Margin, 2)
	}
	if in.HeaderH != nil {
		m.HeaderH = fround(*in.HeaderH, 2)
	}
	if in.FooterH != nil {
		m.FooterH = fround(*in.FooterH, 2)
	}
	if in.DocHeader != nil {
		if !slices.Contains([]string{document.HeaderOff, document.HeaderISO, document.HeaderCompact}, *in.DocHeader) {
			return old, errors.New("Unbekannter Dokumentenkopf.")
		}
		def.Header.Style = *in.DocHeader
	}
	return def, nil
}

// mergeDocPlan: Einstellungen und Format des Schichtplans (wie der alte Editor: Legende in fester Reihenfolge).
func mergeDocPlan(old document.Definition, in docSaveIn) (document.Definition, error) {
	if in.Plan == nil {
		return old, errors.New("Die Eingabe ist ungültig.")
	}
	raw, err := document.Canonical(old)
	if err != nil {
		return old, err
	}
	def, err := document.Decode(raw)
	if err != nil {
		return old, err
	}
	p := *in.Plan
	p.Title = strings.TrimSpace(p.Title)
	if len([]rune(p.Title)) > 80 || strings.ContainsAny(p.Title, "\x00\r\n") {
		return old, errors.New("Die Überschrift ist zu lang.")
	}
	var legend []string
	for _, k := range document.LegendKeys {
		if slices.Contains(p.Legend, k) {
			legend = append(legend, k)
		}
	}
	p.Legend = legend
	def.Plan = &p
	if err := setFrameModes(&def, in.formSaveIn); err != nil {
		return old, err
	}
	switch in.Size {
	case "a3":
		def.Format = document.FormatA3Landscape
	case "a4":
		def.Format = document.FormatA4Landscape
	case "":
	default:
		return old, errors.New("Die Eingabe ist ungültig.")
	}
	return def, nil
}

// mergeDocMail: Betreff, Text und Schalter einer Mail (wie der alte Editor: ein Absatz je nicht leerer Zeile).
func mergeDocMail(old document.Definition, kind document.Kind, in docSaveIn) (document.Definition, error) {
	if in.Mail == nil {
		return old, errors.New("Die Eingabe ist ungültig.")
	}
	raw, err := document.Canonical(old)
	if err != nil {
		return old, err
	}
	def, err := document.Decode(raw)
	if err != nil {
		return old, err
	}
	m := document.MailSpec{Footer: in.Mail.Footer, Sender: in.Mail.Sender}
	if document.IsMailText(kind) {
		m.Subject = strings.TrimSpace(in.Mail.Subject)
		for _, l := range in.Mail.Paragraphs {
			for _, part := range strings.Split(strings.ReplaceAll(l, "\r", ""), "\n") {
				if t := strings.TrimSpace(part); t != "" {
					m.Paragraphs = append(m.Paragraphs, t)
				}
			}
		}
	}
	def.Mail = &m
	return def, nil
}

// docProblems: die Prüfung der Freigabe (document.Validate) mit der Kennung des betroffenen Objekts.
func docProblems(lang string, kind document.Kind, def document.Definition) []formProblem {
	var out []formProblem
	for _, p := range document.Validate(kind, def) {
		fp := formProblem{Path: p.Path, Text: tr(lang, p.Text)}
		var pi, ei int
		var rest string
		if n, _ := fmt.Sscanf(p.Path, "pages[%d].body[%d]%s", &pi, &ei, &rest); n >= 2 && pi >= 0 && pi < len(def.Pages) && ei >= 0 && ei < len(def.Pages[pi].Body) {
			fp.ID = def.Pages[pi].Body[ei].ID
		}
		out = append(out, fp)
	}
	return out
}

// DesignDocSave: POST /design/d/{id}/doc-save – Entwurf speichern (SaveDraft). Die Prüfung der Freigabe läuft mit und meldet offene Angaben;
// gespeichert wird trotzdem, wie im alten Editor – eingereicht wird erst, wenn nichts mehr offen ist.
func (h *Handler) DesignDocSave(w http.ResponseWriter, r *http.Request) {
	doc, rev, ok := h.designDocDoc(w, r, true)
	if !ok {
		return
	}
	lang := h.requestLang(r)
	if h.protoStandIn(r) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": tr(lang, msgProtoStandIn)})
		return
	}
	if why := h.docDesignableFor(r.Context(), h.db, doc, rev.Def); why != "" {
		writeJSON(w, http.StatusConflict, map[string]any{"error": tr(lang, why)})
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, designDocMaxBody))
	var in docSaveIn
	if err == nil {
		err = json.Unmarshal(raw, &in)
	}
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": tr(lang, "Die Eingabe ist ungültig.")})
		return
	}
	var edited *time.Time
	if in.Edited != "" {
		t, err := time.Parse(time.RFC3339Nano, in.Edited)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": tr(lang, "Die Eingabe ist ungültig.")})
			return
		}
		edited = &t
	}
	kind := document.Kind(doc.Kind)
	var def document.Definition
	switch document.DesignKind(kind) {
	case document.DesignCanvas:
		def, err = mergeDocCanvas(rev.Def, in)
	case document.DesignPlan:
		def, err = mergeDocPlan(rev.Def, in)
	default:
		def, err = mergeDocMail(rev.Def, kind, in)
	}
	if err != nil {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": tr(lang, err.Error())})
		return
	}
	tx, err := h.db.Begin(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": tr(lang, h.docMsg(r, err))})
		return
	}
	defer tx.Rollback(r.Context()) //nolint:errcheck // nach Commit wirkungslos
	if err := h.docStore().SaveDraft(r.Context(), tx, rev.ID, def, in.Note, edited, docActor(r)); err != nil {
		status := http.StatusUnprocessableEntity
		body := map[string]any{"error": tr(lang, h.docMsg(r, err))}
		switch {
		case errors.Is(err, document.ErrStale):
			status, body["conflict"] = http.StatusConflict, true
		case errors.Is(err, document.ErrNoteNeeded):
			body["needNote"] = true
		}
		writeJSON(w, status, body)
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": tr(lang, h.docMsg(r, err))})
		return
	}
	again, err := h.docStore().Revision(r.Context(), h.db, doc.ID, rev.Rev)
	newEdited := ""
	if err == nil && again.EditedAt != nil {
		newEdited = again.EditedAt.Format(time.RFC3339Nano)
	}
	componentLog("formulare").Info().Str("dokument", doc.ID).Str("art", doc.Kind).Int("revision", rev.Rev).Str("von", getUser(r).ID).Msg("dokument im designer gespeichert")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "edited": newEdited, "problems": docProblems(lang, kind, def)})
}

// ---------- Seiten ----------

type designDocData struct {
	BaseData
	Boot   map[string]any
	Name   string
	Number string
	Rev    int
	Alt    string
	Detail string
	Title  string // „Protokoll gestalten“ usw.
	Kind   string
	Plan   bool
	Mail   bool
}

// docKindTitle: Überschrift der Seite je Gestaltungsweise.
func docKindTitle(k document.Kind) string {
	if document.IsLetterhead(k) {
		return "Firmenkopf gestalten"
	}
	switch document.DesignKind(k) {
	case document.DesignPlan:
		return "Schichtplan gestalten"
	case document.DesignMail:
		return "Mail gestalten"
	}
	if document.IsForm(k) {
		return "Schein gestalten"
	}
	return "Protokoll gestalten"
}

var sampleTagRe = regexp.MustCompile(`<[^>]*>`)

// DesignDocEdit: GET /design/d/{id}/edit für Protokolle, Scheine, Schichtplan und Mails.
func (h *Handler) DesignDocEdit(w http.ResponseWriter, r *http.Request) {
	doc, rev, ok := h.designDocDoc(w, r, false)
	if !ok {
		return
	}
	lang := h.requestLang(r)
	old := "/documents/" + doc.ID + "/revisions/" + strconv.Itoa(rev.Rev) + "/edit?alt=1"
	if h.docEditorLegacyFor(r.Context(), doc.Kind) || h.docDesignableFor(r.Context(), h.db, doc, rev.Def) != "" {
		http.Redirect(w, r, old, http.StatusSeeOther)
		return
	}
	kind := document.Kind(doc.Kind)
	info, _ := document.Info(kind)
	def := rev.Def
	edited := ""
	if rev.EditedAt != nil {
		edited = rev.EditedAt.Format(time.RFC3339Nano)
	}
	base := "/design/d/" + doc.ID
	urls := map[string]string{"save": base + "/doc-save", "preview": "/documents/" + doc.ID + "/revisions/" + strconv.Itoa(rev.Rev) + "/preview.pdf",
		"old": old, "detail": "/documents/" + doc.ID}
	boot := map[string]any{"doc": doc.ID, "kind": doc.Kind, "rev": rev.Rev, "name": doc.Name, "number": doc.Number, "edited": edited, "note": rev.ChangeNote,
		"needNote": rev.Rev > 1, "problems": docProblems(lang, kind, def), "urls": urls}
	if h.oldEditorsHidden(r.Context()) {
		old = "" // Schalter „Alte Editoren ausblenden“ (design_migrate.go)
		urls["old"] = ""
	}
	page := designDocPage
	if cls := document.DesignKind(kind); cls == document.DesignPlan || cls == document.DesignMail {
		page = designSpecialPage
	}
	d := designDocData{BaseData: h.baseData(r, page, docKindTitle(kind), "Design"), Boot: boot, Name: doc.Name, Number: doc.Number, Rev: rev.Rev,
		Alt: old, Detail: "/documents/" + doc.ID, Title: tr(lang, docKindTitle(kind)), Kind: doc.Kind}
	tmpl := "design_form"
	switch document.DesignKind(kind) {
	case document.DesignCanvas:
		pages, header, footer := formBody(def)
		var fields, tables, images, photos []map[string]string
		for _, k := range sortedKeys(info.Catalog.Fields) {
			fields = append(fields, map[string]string{"key": k, "label": tr(lang, info.Catalog.Fields[k])})
		}
		for t, cols := range info.Catalog.Tables {
			tables = append(tables, map[string]string{"key": t, "cols": strings.Join(cols, ","), "sums": strings.Join(document.SummableColumns(t), ",")})
		}
		sort.Slice(tables, func(i, j int) bool { return tables[i]["key"] < tables[j]["key"] })
		for _, k := range sortedKeys(info.Catalog.Images) {
			images = append(images, map[string]string{"key": k, "label": tr(lang, info.Catalog.Images[k])})
		}
		for _, k := range sortedKeys(info.Catalog.Photos) {
			photos = append(photos, map[string]string{"key": k, "label": tr(lang, info.Catalog.Photos[k])})
		}
		mst := designMasterOf(def)
		h.letterheadBoot(r.Context(), boot, doc, def)
		boot["profile"] = "doc"
		boot["insert"] = h.designInsertBoot(lang, doc)
		boot["format"] = map[string]float64{"w": def.Format.W, "h": def.Format.H}
		boot["margin"], boot["headerH"], boot["footerH"] = mst.Margin, mst.HeaderH, mst.FooterH
		boot["pages"], boot["header"], boot["footer"] = pages, header, footer
		boot["refs"], boot["refKinds"], boot["refModes"], boot["refTargets"], boot["locked"], boot["palette"] = map[string]string{}, []string{}, []string{}, []string{}, []string{}, []string{}
		boot["fields"], boot["tables"], boot["images"], boot["photos"] = fields, tables, images, photos
		boot["elements"] = document.ElementsFor(kind)
		boot["allPages"], boot["pageChoice"] = def.AllPages, document.PagesChoice(kind)
		pageWhen := make([]string, len(def.Pages))
		for i, pg := range def.Pages {
			pageWhen[i] = pg.When
		}
		boot["pageWhen"] = pageWhen
		boot["docHeader"] = def.Header.Style
		if boot["docHeader"] == "" {
			boot["docHeader"] = document.HeaderOff
		}
		boot["docHeaders"] = []map[string]string{
			{"key": document.HeaderOff, "label": tr(lang, "Kein Dokumentenkopf")},
			{"key": document.HeaderISO, "label": tr(lang, "ISO-Kopf")},
			{"key": document.HeaderCompact, "label": tr(lang, "Kompakter Kopf")},
		}
		if document.IsLetterhead(kind) {
			delete(boot, "docHeaders")
		}
		h.attachDesignEditFrame(r, &d.BaseData, page, doc, designEditKindFor(kind, ""))
	case document.DesignPlan:
		tmpl = "design_special"
		d.Plan = true
		boot["plan"] = def.Plan
		boot["headMode"], boot["footMode"], boot["letterheadModes"] = def.HeadMode, def.FootMode, true
		boot["size"] = map[bool]string{true: "a3", false: "a4"}[def.Format.Size == "A3"]
		var leg []map[string]string
		for _, k := range document.LegendKeys {
			leg = append(leg, map[string]string{"key": k, "label": tr(lang, shiftLegendLabels[k])})
		}
		boot["legend"] = leg
		h.attachDesignEditFrame(r, &d.BaseData, page, doc, designEditKindFor(kind, ""))
	default:
		tmpl = "design_special"
		d.Mail = true
		boot["mail"] = def.Mail
		boot["text"] = document.IsMailText(kind)
		boot["general"] = kind == document.KindMailGeneral
		var vars []map[string]string
		vm := document.MailVars(kind)
		keys := make([]string, 0, len(vm))
		for k := range vm {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		samples := map[string]string{}
		sv := h.mailPreviewVars(r, kind)
		for _, k := range keys {
			vars = append(vars, map[string]string{"key": k, "label": tr(lang, vm[k])})
			if v, ok := sv[k]; ok {
				samples[k] = strings.TrimSpace(sampleTagRe.ReplaceAllString(v, ""))
			}
		}
		boot["vars"], boot["samples"] = vars, samples
		h.attachDesignEditFrame(r, &d.BaseData, page, doc, designEditKindFor(kind, ""))
	}
	h.render(w, tmpl, d)
}

func sortedKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// docMigrated: wie viele Dokumente der Arten dieses Pakets liegen schon im neuen Format (Zähler des Arbeitsplatzes)? Protokolle und Scheine
// zählen, wenn ihre aktuelle Revision Felder des Designers trägt; Schichtplan und Mail haben kein anderes Format (die Definition ist
// dieselbe), sie zählen alle.
func (h *Handler) docMigrated(ctx context.Context, docs []*document.Document) map[string]int {
	out := map[string]int{}
	for _, d := range docs {
		switch document.DesignKind(document.Kind(d.Kind)) {
		case "":
			continue
		case document.DesignPlan, document.DesignMail:
			out[d.Kind]++
			continue
		}
		num := d.CurrentRev
		if d.OpenRev > 0 {
			num = d.OpenRev
		}
		rev, err := h.docStore().Revision(ctx, h.db, d.ID, num)
		if err == nil && designFormatDone(rev.Def) {
			out[d.Kind]++
		}
	}
	return out
}
