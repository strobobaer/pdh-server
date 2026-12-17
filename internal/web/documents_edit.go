package web

// Editor für Entwürfe (Dokumenten-Designer D2, Stufe 1): Elemente einer Seite, des Kopfs oder des Fußes als Liste mit
// Eigenschaften bearbeiten. Hinzufügen, Entfernen, Verschieben über die Reihenfolge; Prüfung mit den Regeln der Freigabe.

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/modules/document"
	"pdh/internal/modules/protocol"
)

type docEditRow struct {
	I                         int
	Type, Text, Field, Source string
	X, Y, W, H                string
	Size                      string
	Bold                      bool
	Align                     string
	Spare                     bool // leere Zeile zum Hinzufügen
}

type docEditData struct {
	BaseData
	ID, Number, Name, Rev string
	RevNum                int
	Teil                  string
	Teile                 []docEditPart
	Rows                  []docEditRow
	Types                 []string
	Problems              []string
	Note, Kopf, Edited    string
	Msg, Err              string
}

type docEditPart struct{ Key, Label string }

var docEditParts = []docEditPart{{"kopf", "Kopf"}, {"inhalt", "Inhalt"}, {"fuss", "Fuß"}}

func fmtNum(f float64) string { return strings.TrimRight(strings.TrimRight(strconv.FormatFloat(f, 'f', 2, 64), "0"), ".") }

func parseNum(s string) (float64, bool) {
	s = strings.TrimSpace(strings.ReplaceAll(s, ",", "."))
	if s == "" {
		return 0, true
	}
	f, err := strconv.ParseFloat(s, 64)
	return f, err == nil
}

// docPart: Zeiger auf die Elementliste des gewählten Teils.
func docPart(d *document.Definition, teil string) *[]protocol.Element {
	switch teil {
	case "kopf":
		return &d.Masters[0].Header
	case "fuss":
		return &d.Masters[0].Footer
	}
	return &d.Pages[0].Body
}

// DocumentEdit: GET und POST /documents/{id}/revisions/{rev}/edit
func (h *Handler) DocumentEdit(w http.ResponseWriter, r *http.Request) {
	doc, err := h.docLoad(r)
	if err != nil {
		http.Error(w, h.docMsg(r, err), http.StatusNotFound)
		return
	}
	if ok, why := h.docCan(r, doc, dactEdit); !ok {
		http.Error(w, tr(h.requestLang(r), why), http.StatusForbidden)
		return
	}
	num, _ := strconv.Atoi(chi.URLParam(r, "rev"))
	rev, err := h.docStore().Revision(r.Context(), h.db, doc.ID, num)
	if err != nil {
		http.Error(w, h.docMsg(r, err), http.StatusNotFound)
		return
	}
	if rev.State != document.StateDraft || len(rev.Def.Masters) == 0 || len(rev.Def.Pages) == 0 {
		http.Redirect(w, r, "/documents/"+doc.ID, http.StatusSeeOther)
		return
	}
	teil := r.URL.Query().Get("teil")
	errMsg := ""
	if r.Method == http.MethodPost {
		if err := r.ParseForm(); err != nil {
			http.Error(w, "Ungültige Eingabe", http.StatusBadRequest)
			return
		}
		teil = r.PostFormValue("teil")
		if msg := h.docEditSave(r, doc, rev, teil); msg == "" {
			http.Redirect(w, r, "/documents/"+doc.ID+"/revisions/"+strconv.Itoa(rev.Rev)+"/edit?teil="+url.QueryEscape(teil)+"&ok=1", http.StatusSeeOther)
			return
		} else {
			errMsg = msg
		}
		if again, err := h.docStore().Revision(r.Context(), h.db, doc.ID, num); err == nil {
			rev = again
		}
	}
	if teil != "kopf" && teil != "fuss" {
		teil = "inhalt"
	}
	d := docEditData{BaseData: h.docBase(r, doc.Number+" "+doc.Name), ID: doc.ID, Number: doc.Number, Name: doc.Name, RevNum: rev.Rev,
		Teil: teil, Types: document.AllowedElements(), Note: rev.ChangeNote, Kopf: rev.Def.Header.Style, Err: errMsg}
	if r.URL.Query().Get("ok") == "1" {
		d.Msg = tr(d.Lang, "Gespeichert.")
	}
	if rev.EditedAt != nil {
		d.Edited = rev.EditedAt.Format(time.RFC3339Nano)
	}
	for _, p := range docEditParts {
		d.Teile = append(d.Teile, docEditPart{p.Key, tr(d.Lang, p.Label)})
	}
	els := *docPart(&rev.Def, teil)
	for i, e := range els {
		d.Rows = append(d.Rows, docEditRow{I: i, Type: e.Type, Text: e.Text, Field: e.Field, Source: e.Source, X: fmtNum(e.X), Y: fmtNum(e.Y),
			W: fmtNum(e.W), H: fmtNum(e.H), Size: fmtNum(e.Style.Size), Bold: e.Style.Bold, Align: e.Style.Align})
	}
	for i := 0; i < 3; i++ {
		d.Rows = append(d.Rows, docEditRow{I: len(els) + i, Spare: true, Type: "", W: "60", H: "6"})
	}
	for _, p := range document.Validate(document.Kind(doc.Kind), rev.Def) {
		d.Problems = append(d.Problems, p.Path+": "+p.Text)
	}
	h.render(w, "document_edit", d)
}

// docEditSave übernimmt das Formular in den Entwurf; liefert eine Fehlermeldung oder "".
func (h *Handler) docEditSave(r *http.Request, doc *document.Document, rev *document.Revision, teil string) string {
	lang := h.requestLang(r)
	def := rev.Def
	if teil != "kopf" && teil != "fuss" {
		teil = "inhalt"
	}
	old := *docPart(&def, teil)
	n, _ := strconv.Atoi(r.PostFormValue("n"))
	if n < 0 || n > 400 {
		return tr(lang, "Ungültige Eingabe")
	}
	var out []protocol.Element
	for i := 0; i < n; i++ {
		p := "e" + strconv.Itoa(i) + "_"
		if r.PostFormValue(p+"del") != "" || strings.TrimSpace(r.PostFormValue(p+"type")) == "" {
			continue
		}
		var e protocol.Element
		if i < len(old) {
			e = old[i] // Spalten, Quelle und Stilfelder ohne Eingabefeld bleiben erhalten
		}
		e.Type = strings.TrimSpace(r.PostFormValue(p + "type"))
		e.Text, e.Field = r.PostFormValue(p+"text"), strings.TrimSpace(r.PostFormValue(p+"field"))
		e.Source = strings.TrimSpace(r.PostFormValue(p + "source"))
		var ok [5]bool
		e.X, ok[0] = parseNum(r.PostFormValue(p + "x"))
		e.Y, ok[1] = parseNum(r.PostFormValue(p + "y"))
		e.W, ok[2] = parseNum(r.PostFormValue(p + "w"))
		e.H, ok[3] = parseNum(r.PostFormValue(p + "h"))
		e.Style.Size, ok[4] = parseNum(r.PostFormValue(p + "size"))
		for _, v := range ok {
			if !v {
				return tr(lang, "Zahlenfelder bitte mit Ziffern füllen.")
			}
		}
		e.Style.Bold = r.PostFormValue(p+"bold") != ""
		e.Style.Align = strings.TrimSpace(r.PostFormValue(p + "align"))
		out = append(out, e)
	}
	*docPart(&def, teil) = out
	if s := r.PostFormValue("kopf"); s != "" {
		def.Header.Style = s
	}
	var edited *time.Time
	if s := r.PostFormValue("edited"); s != "" {
		t, err := time.Parse(time.RFC3339Nano, s)
		if err != nil {
			return tr(lang, "Ungültige Eingabe")
		}
		edited = &t
	}
	tx, err := h.db.Begin(r.Context())
	if err != nil {
		return h.docMsg(r, err)
	}
	defer tx.Rollback(r.Context())
	if err := h.docStore().SaveDraft(r.Context(), tx, rev.ID, def, r.PostFormValue("notiz"), edited, docActor(r)); err != nil {
		if errors.Is(err, document.ErrStale) {
			return tr(lang, "Der Entwurf wurde inzwischen von jemand anderem geändert. Bitte neu laden.")
		}
		return h.docMsg(r, err)
	}
	if err := tx.Commit(r.Context()); err != nil {
		return h.docMsg(r, err)
	}
	return ""
}
