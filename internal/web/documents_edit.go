package web

// Editor für Entwürfe (Dokumenten-Designer D2): freie Fläche und Liste für die Elemente von Kopf, Inhalt und Fuß,
// mehrere Seitenarten und Master, Tabellenspalten, Bedingungen, Variablen-Einfügehilfe. Geprüft wird mit den Regeln der Freigabe.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sort"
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
	When                      string
	HideEmpty                 bool
	Columns                   string // je Zeile: Schlüssel|Titel|Breite|Ausrichtung
	Spare                     bool   // leere Zeile zum Hinzufügen
	Lock                      bool   // von der Firmenvorlage gesperrtes Objekt (Firmenvorlage: Haken „sperren“)
	Fixed                     bool   // in einer Ableitung gesperrt: Änderungen werden nicht übernommen
	In                        *docEditInput
}

// docEditInput: die Angaben eines Eingabeobjekts (Ausfüllformular) als Formularwerte.
type docEditInput struct {
	Key, Label, Help, Unit, Min, Max, Options, Ref, MaxPhotos string
	ShowKey, ShowOp, ShowValue                                 string
	Required, Multiline, Multi, Counter                        bool
	KeyLocked                                                  bool // steht schon in einer freigegebenen Revision: bleibt
	Kind                                                       string
}

// docEditPalette: ein Knopf der Palette „Eingabefelder“.
type docEditPalette struct{ Type, Label, Icon string }

// docEditRefMode: Bezug des Formulars je Art mit dem gewählten Modus.
type docEditRefMode struct{ Key, Label, Mode string }

var docInputPalette = []docEditPalette{
	{protocol.ElInText, "Text", "ti-forms"}, {protocol.ElInNumber, "Zahl", "ti-hash"}, {protocol.ElInDate, "Datum", "ti-calendar"},
	{protocol.ElInChoice, "Auswahl", "ti-list-check"}, {protocol.ElInCheck, "Haken", "ti-square-check"}, {protocol.ElInPhoto, "Foto", "ti-camera"},
	{protocol.ElInSign, "Unterschrift", "ti-signature"}, {protocol.ElInRef, "Bezug", "ti-link"},
}

var docRefLabels = map[string]string{document.RefAsset: "Anlage", document.RefGauge: "Messmittel", document.RefPerson: "Person",
	document.RefStorage: "Lagerort", document.RefRecord: "Vorgang"}

var docRefModeLabels = map[string]string{document.RefNone: "kein Bezug", document.RefAllowed: "Bezug erlaubt", document.RefRequired: "Bezug Pflicht"}

// docInputRefTargets: Ziele eines Eingabeobjekts „Bezug“ mit Beschriftung.
var docInputRefTargets = [][2]string{{"asset", "Anlage"}, {"gauge", "Messmittel"}, {"part", "Teil"}, {"person", "Person"}, {"storage", "Lagerort"}}

// docInputHeights: Vorgabehöhe eines neuen Eingabefelds in Millimetern.
func docInputHeight(t string, in protocol.Input) float64 {
	switch t {
	case protocol.ElInText:
		if in.Multiline {
			return 22
		}
		return 11
	case protocol.ElInCheck:
		return 8
	case protocol.ElInChoice:
		return 7 + 5*float64(max(len(in.Options), 1))
	case protocol.ElInPhoto:
		return 32
	case protocol.ElInSign:
		return 24
	}
	return 11
}

func fmtPtr(f *float64) string {
	if f == nil {
		return ""
	}
	return fmtNum(*f)
}

func parsePtr(s string) (*float64, bool) {
	if strings.TrimSpace(s) == "" {
		return nil, true
	}
	f, ok := parseNum(s)
	if !ok {
		return nil, false
	}
	return &f, true
}

type docEditVar struct{ Key, Label string }

type docEditData struct {
	BaseData
	PageChoice, AllPages bool // „Alle Seiten drucken“
	ID, Number, Name string
	RevNum           int
	Teil             string
	Seite            int
	Teile            []docEditPart
	Pages            []docEditPage
	Masters          []string
	MasterKey        string
	Margin, HeaderH  string
	FooterH          string
	PageW, PageH     string
	BaseRev          int // Revision der Firmenvorlage beim Öffnen: ändert sie sich, wird das Speichern abgelehnt
	Rows             []docEditRow
	Types            []string
	Vars             []docEditVar
	Tables           []string
	Problems         []string
	Note, Kopf       string
	HeadMode         string // Firmenkopf: "company", "own", "none"
	FootMode         string
	Edited           string
	Msg, Err         string
	CanDropMaster    bool
	CanvasW, CanvasH string // Fläche des gewählten Teils in Millimetern

	// Vererbung (D3)
	Company, Derived bool
	LockToks         []docEditLockTok // Firmenvorlage: welche Teile gesperrt sind
	FixedMasters     bool             // Ableitung: Kopf, Fuß und Ränder gesperrt
	FixedHeader      bool
	FixedPages       bool
	LockedNote       bool

	// Ausfüllformular (D9a)
	IsFill     bool
	InDesigner bool // Protokoll oder Schein: gibt es den Weg in den Designer?
	Palette    []docEditPalette
	RefModes   []docEditRefMode
	ModeOpts   []docEditPalette // Modi mit Beschriftung (Type = Schlüssel)
	RefTargets [][2]string
	ShowOps    [][2]string
	HasInputs  bool
}

type docEditLockTok struct {
	Key, Label string
	On         bool
}

// docEditLocks sagt, was an dieser Revision gesperrt ist: bei einer Firmenvorlage die eigene Sperrliste, bei einer
// Ableitung die der Basis ohne Ausnahmen.
type docEditLocks struct {
	Company, Derived                  bool
	Format                            bool
	Masters, Header, Pages, ObjectsOK bool // ObjectsOK: gesperrte Objekte sind durch Ausnahme frei
	Any                               bool
}

func (h *Handler) docEditLockState(r *http.Request, doc *document.Document) (docEditLocks, error) {
	var l docEditLocks
	l.Company = doc.Scope == document.ScopeCompany
	if doc.BaseID == "" {
		return l, nil
	}
	l.Derived = true
	li, err := h.docStore().LockInfo(r.Context(), h.db, doc.ID)
	if err != nil {
		return l, err
	}
	for _, t := range li.Locked {
		switch t {
		case document.LockMasters:
			l.Masters = true
		case document.LockHeader:
			l.Header = true
		case document.LockPages:
			l.Pages = true
		case document.LockFormat:
			l.Format = true
		}
		l.Any = true
	}
	l.ObjectsOK = li.ObjectsOpen
	return l, nil
}

type docEditPart struct{ Key, Label string }
type docEditPage struct {
	I      int
	Label  string
	Master string
	On     bool
}

var docEditParts = []docEditPart{{"kopf", "Kopf"}, {"inhalt", "Inhalt"}, {"fuss", "Fuß"}}

func fmtNum(f float64) string {
	return strings.TrimRight(strings.TrimRight(strconv.FormatFloat(f, 'f', 2, 64), "0"), ".")
}

func parseNum(s string) (float64, bool) {
	s = strings.TrimSpace(strings.ReplaceAll(s, ",", "."))
	if s == "" {
		return 0, true
	}
	f, err := strconv.ParseFloat(s, 64)
	return f, err == nil
}

func hasMaster(d *document.Definition, key string) bool {
	for _, m := range d.Masters {
		if m.Key == key {
			return true
		}
	}
	return false
}

func docMasterIndex(d *document.Definition, key string) int {
	for i, m := range d.Masters {
		if m.Key == key {
			return i
		}
	}
	return 0
}

// docPart: Zeiger auf die Elementliste des gewählten Teils der Seite (Kopf und Fuß gehören dem Master der Seite).
func docPart(d *document.Definition, seite int, teil string) *[]protocol.Element {
	pg := &d.Pages[seite]
	switch teil {
	case "kopf":
		return &d.Masters[docMasterIndex(d, pg.Master)].Header
	case "fuss":
		return &d.Masters[docMasterIndex(d, pg.Master)].Footer
	}
	return &pg.Body
}

func columnsText(cols []protocol.Column) string {
	var b strings.Builder
	for _, c := range cols {
		fmt.Fprintf(&b, "%s|%s|%s|%s\n", c.Key, c.Title, fmtNum(c.W), c.Align)
	}
	return strings.TrimRight(b.String(), "\n")
}

func parseColumns(s string) ([]protocol.Column, bool) {
	var out []protocol.Column
	for _, line := range strings.Split(strings.ReplaceAll(s, "\r", ""), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		p := strings.Split(line, "|")
		for len(p) < 4 {
			p = append(p, "")
		}
		w, ok := parseNum(p[2])
		if !ok || strings.TrimSpace(p[0]) == "" {
			return nil, false
		}
		out = append(out, protocol.Column{Key: strings.TrimSpace(p[0]), Title: strings.TrimSpace(p[1]), W: w, Align: strings.TrimSpace(p[3])})
	}
	return out, true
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
	h.docEditEffective(r.Context(), doc, rev)
	if q := r.URL.Query(); r.Method == http.MethodGet && document.DesignKind(document.Kind(doc.Kind)) != "" && rev.Rev == formDraftRev(doc) &&
		(q.Get("alt") == "" || h.oldEditorsHidden(r.Context())) && q.Get("teil") == "" && q.Get("seite") == "" && q.Get("ok") == "" {
		// Protokolle, Scheine, Schichtplan und Mails gestaltet der Designer (Paket 5); ?alt=1 öffnet den bisherigen Editor
		// (nicht bei „Alte Editoren ausblenden“, design_migrate.go)
		if href := h.docEditHref(r, doc); href == "/design/d/"+doc.ID+"/edit" {
			http.Redirect(w, r, href, http.StatusSeeOther)
			return
		}
	}
	if kinfo, kok := document.Info(document.Kind(doc.Kind)); kok && document.IsSpecial(document.Kind(doc.Kind)) && rev.State == document.StateDraft {
		h.docSpecialEdit(w, r, doc, rev, kinfo)
		return
	}
	if rev.State != document.StateDraft || len(rev.Def.Masters) == 0 || len(rev.Def.Pages) == 0 {
		http.Redirect(w, r, "/documents/"+doc.ID, http.StatusSeeOther)
		return
	}
	if q := r.URL.Query(); r.Method == http.MethodGet && document.IsFill(document.Kind(doc.Kind)) && rev.Rev == formDraftRev(doc) &&
		(q.Get("alt") == "" || h.oldEditorsHidden(r.Context())) && q.Get("teil") == "" && q.Get("seite") == "" && q.Get("ok") == "" {
		// Ausfüllformulare gestaltet der Designer (Paket 4); ?alt=1 öffnet den bisherigen Editor (nicht bei „Alte Editoren ausblenden“)
		if href := h.formEditHref(r, doc); href == "/design/d/"+doc.ID+"/edit" {
			http.Redirect(w, r, href, http.StatusSeeOther)
			return
		}
	}
	teil := r.URL.Query().Get("teil")
	seite, _ := strconv.Atoi(r.URL.Query().Get("seite"))
	errMsg := ""
	if r.Method == http.MethodPost {
		r.Body = http.MaxBytesReader(w, r.Body, 2<<20)
		if err := r.ParseForm(); err != nil {
			http.Error(w, "Ungültige Eingabe", http.StatusBadRequest)
			return
		}
		teil = r.PostFormValue("teil")
		seite, _ = strconv.Atoi(r.PostFormValue("seite"))
		next, msg := 0, ""
		if cur, _ := h.docStore().CurrentBaseRev(r.Context(), h.db, doc.ID); cur != 0 && r.PostFormValue("basrev") != strconv.Itoa(cur) {
			msg = tr(h.requestLang(r), "Die Firmenvorlage hat sich geändert. Bitte neu laden.")
		} else {
			next, msg = h.docEditSave(r, doc, rev, seite, teil)
		}
		if msg == "" {
			http.Redirect(w, r, "/documents/"+doc.ID+"/revisions/"+strconv.Itoa(rev.Rev)+"/edit?teil="+url.QueryEscape(teil)+"&seite="+strconv.Itoa(next)+"&ok=1", http.StatusSeeOther)
			return
		}
		errMsg = msg
		if again, err := h.docStore().Revision(r.Context(), h.db, doc.ID, num); err == nil {
			rev = again
			h.docEditEffective(r.Context(), doc, rev)
		}
	}
	if teil != "kopf" && teil != "fuss" {
		teil = "inhalt"
	}
	if seite < 0 || seite >= len(rev.Def.Pages) {
		seite = 0
	}
	info, _ := document.Info(document.Kind(doc.Kind))
	pg := rev.Def.Pages[seite]
	mi := docMasterIndex(&rev.Def, pg.Master)
	m := rev.Def.Masters[mi]
	d := docEditData{BaseData: h.docBase(r, doc.Number+" "+doc.Name), ID: doc.ID, Number: doc.Number, Name: doc.Name, RevNum: rev.Rev,
		Teil: teil, Seite: seite, Types: document.ElementsFor(document.Kind(doc.Kind)), Note: rev.ChangeNote, Kopf: rev.Def.Header.Style, Err: errMsg,
		HeadMode: firstNonEmpty(rev.Def.HeadMode, "company"), FootMode: firstNonEmpty(rev.Def.FootMode, "company"),
		MasterKey: m.Key, Margin: fmtNum(m.Margin), HeaderH: fmtNum(m.HeaderH), FooterH: fmtNum(m.FooterH),
		PageW: fmtNum(rev.Def.Format.W), PageH: fmtNum(rev.Def.Format.H)}
	cwid := rev.Def.Format.W - 2*m.Margin
	chei := rev.Def.Format.H - 2*m.Margin - m.HeaderH - m.FooterH
	switch teil {
	case "kopf":
		chei = m.HeaderH
	case "fuss":
		chei = m.FooterH
	}
	if chei < 10 {
		chei = 10
	}
	d.CanvasW, d.CanvasH = fmtNum(cwid), fmtNum(chei)
	if r.URL.Query().Get("ok") == "1" {
		d.Msg = tr(d.Lang, "Gespeichert.")
	}
	if rev.EditedAt != nil {
		d.Edited = rev.EditedAt.Format(time.RFC3339Nano)
	}
	d.InDesigner = document.DesignKind(document.Kind(doc.Kind)) == document.DesignCanvas && !h.docEditorLegacyFor(r.Context(), doc.Kind) && formDraftRev(doc) == rev.Rev
	for _, p := range docEditParts {
		d.Teile = append(d.Teile, docEditPart{p.Key, tr(d.Lang, p.Label)})
	}
	for i, p := range rev.Def.Pages {
		d.Pages = append(d.Pages, docEditPage{I: i, Label: fmt.Sprintf("%s %d", tr(d.Lang, "Seitenart"), i+1), Master: p.Master, On: i == seite})
	}
	for _, mm := range rev.Def.Masters {
		d.Masters = append(d.Masters, mm.Key)
	}
	d.CanDropMaster = len(rev.Def.Masters) > 1
	d.PageChoice, d.AllPages = len(rev.Def.Pages) > 1 && document.PagesChoice(document.Kind(doc.Kind)), rev.Def.AllPages
	for k, v := range info.Catalog.Fields {
		d.Vars = append(d.Vars, docEditVar{k, v})
	}
	sort.Slice(d.Vars, func(i, j int) bool { return d.Vars[i].Key < d.Vars[j].Key })
	for t := range info.Catalog.Tables {
		d.Tables = append(d.Tables, t)
	}
	sort.Strings(d.Tables)
	lk, lerr := h.docEditLockState(r, doc)
	if lerr != nil {
		d.Err = h.docMsg(r, lerr)
	}
	d.Company, d.Derived = lk.Company, lk.Derived
	d.BaseRev, _ = h.docStore().CurrentBaseRev(r.Context(), h.db, doc.ID)
	d.FixedMasters, d.FixedHeader, d.FixedPages = lk.Masters, lk.Header, lk.Pages
	if lk.Company {
		for _, t := range document.LockTokens {
			d.LockToks = append(d.LockToks, docEditLockTok{Key: t, Label: tr(d.Lang, document.TokenLabel(t)), On: slices.Contains(rev.Def.Locked, t)})
		}
	}
	els := *docPart(&rev.Def, seite, teil)
	var lockedKeys map[string]bool
	if d.IsFill = document.IsFill(document.Kind(doc.Kind)); d.IsFill {
		lockedKeys = h.docReleasedKeys(r.Context(), doc)
		d.Palette = docInputPalette
		d.RefTargets, d.ShowOps = docInputRefTargets, [][2]string{{"eq", "ist gleich"}, {"ne", "ist nicht gleich"}, {"set", "ist ausgefüllt"}, {"unset", "ist leer"}}
		for _, k := range document.FillRefKinds {
			d.RefModes = append(d.RefModes, docEditRefMode{Key: k, Label: docRefLabels[k], Mode: rev.Def.Fill.RefMode(k)})
		}
		for _, m := range document.FillRefModes {
			d.ModeOpts = append(d.ModeOpts, docEditPalette{Type: m, Label: docRefModeLabels[m]})
		}
	}
	for i, e := range els {
		row := docEditRow{I: i, Type: e.Type, Text: e.Text, Field: e.Field, Source: e.Source, X: fmtNum(e.X), Y: fmtNum(e.Y),
			W: fmtNum(e.W), H: fmtNum(e.H), Size: fmtNum(e.Style.Size), Bold: e.Style.Bold, Align: e.Style.Align,
			When: e.When, HideEmpty: e.HideEmpty, Columns: columnsText(e.Columns), Lock: e.Lock,
			Fixed: lk.Derived && ((teil == "inhalt" && e.Lock && !lk.ObjectsOK) || (teil != "inhalt" && lk.Masters))}
		if in := e.Input; in != nil && d.IsFill && teil == "inhalt" {
			ei := &docEditInput{Key: in.Key, Label: in.Label, Help: in.Help, Unit: in.Unit, Min: fmtPtr(in.Min), Max: fmtPtr(in.Max),
				Options: strings.Join(in.Options, "\n"), Ref: in.Ref, Required: in.Required, Multiline: in.Multiline, Multi: in.Multi,
				Counter: in.Counter, KeyLocked: lockedKeys[in.Key], Kind: e.Type}
			if in.MaxPhotos > 0 {
				ei.MaxPhotos = strconv.Itoa(in.MaxPhotos)
			}
			if s := in.ShowIf; s != nil {
				ei.ShowKey, ei.ShowOp, ei.ShowValue = s.Key, s.Op, s.Value
			}
			row.In = ei
			d.HasInputs = true
		}
		d.Rows = append(d.Rows, row)
		if lk.Derived && d.Rows[len(d.Rows)-1].Fixed {
			d.LockedNote = true
		}
	}
	for i := 0; i < 3; i++ {
		d.Rows = append(d.Rows, docEditRow{I: len(els) + i, Spare: true, W: "60", H: "6"})
	}
	for _, p := range document.Validate(document.Kind(doc.Kind), rev.Def) {
		d.Problems = append(d.Problems, p.Path+": "+p.Text)
	}
	h.render(w, "document_edit", d)
}

// docEditEffective: eine Ableitung wird auf der wirksamen Fassung bearbeitet (gesperrte Teile der aktuellen Firmenvorlage
// samt eigenen Abweichungen), nicht auf dem gespeicherten Stand – sonst ließe sich nach einer Änderung der Basis nicht mehr speichern.
func (h *Handler) docEditEffective(ctx context.Context, doc *document.Document, rev *document.Revision) {
	if doc.BaseID == "" || rev.State != document.StateDraft {
		return
	}
	if def, err := h.docStore().EffectiveDef(ctx, h.db, doc, rev); err == nil {
		rev.Def = def
	}
}

// docEditSave übernimmt das Formular in den Entwurf; liefert die danach zu zeigende Seitenart und eine Fehlermeldung oder "".
func (h *Handler) docEditSave(r *http.Request, doc *document.Document, rev *document.Revision, seite int, teil string) (int, string) {
	lang := h.requestLang(r)
	def := rev.Def
	bad := func(s string) (int, string) { return seite, tr(lang, s) }
	if teil != "kopf" && teil != "fuss" {
		teil = "inhalt"
	}
	if seite < 0 || seite >= len(def.Pages) {
		return bad("Ungültige Eingabe")
	}
	old := *docPart(&def, seite, teil)
	lk, lerr := h.docEditLockState(r, doc)
	if lerr != nil {
		return seite, h.docMsg(r, lerr)
	}
	n, _ := strconv.Atoi(r.PostFormValue("n"))
	if n < 0 || n > 400 {
		return bad("Ungültige Eingabe")
	}
	var lockedKeys map[string]bool
	if document.IsFill(document.Kind(doc.Kind)) {
		lockedKeys = h.docReleasedKeys(r.Context(), doc)
	}
	var out []protocol.Element
	for i := 0; i < n; i++ {
		p := "e" + strconv.Itoa(i) + "_"
		if r.PostFormValue(p+"del") != "" || strings.TrimSpace(r.PostFormValue(p+"type")) == "" {
			continue
		}
		var e protocol.Element
		if i < len(old) {
			e = old[i] // Stilfelder ohne Eingabefeld bleiben erhalten
			// Gesperrte Objekte einer Ableitung bleiben, wie die Firmenvorlage sie vorgibt.
			if lk.Derived && ((teil == "inhalt" && e.Lock && !lk.ObjectsOK) || (teil != "inhalt" && lk.Masters)) {
				out = append(out, e)
				continue
			}
		}
		e.Type = strings.TrimSpace(r.PostFormValue(p + "type"))
		e.Text, e.Field = r.PostFormValue(p+"text"), strings.TrimSpace(r.PostFormValue(p+"field"))
		if src := strings.TrimSpace(r.PostFormValue(p + "source")); src != e.Source {
			e.Source, e.GroupBy, e.GroupSum = src, "", "" // Gruppierung gilt nur für die alte Quelle
		}
		e.When = strings.TrimSpace(r.PostFormValue(p + "when"))
		e.HideEmpty = r.PostFormValue(p+"hide") != ""
		var ok [5]bool
		e.X, ok[0] = parseNum(r.PostFormValue(p + "x"))
		e.Y, ok[1] = parseNum(r.PostFormValue(p + "y"))
		e.W, ok[2] = parseNum(r.PostFormValue(p + "w"))
		e.H, ok[3] = parseNum(r.PostFormValue(p + "h"))
		e.Style.Size, ok[4] = parseNum(r.PostFormValue(p + "size"))
		for _, v := range ok {
			if !v {
				return bad("Zahlenfelder bitte mit Ziffern füllen.")
			}
		}
		if cols, okc := parseColumns(r.PostFormValue(p + "cols")); okc {
			e.Columns = cols
		} else {
			return bad("Die Spalten brauchen je Zeile: Schlüssel|Titel|Breite|Ausrichtung.")
		}
		e.Style.Bold = r.PostFormValue(p+"bold") != ""
		e.Style.Align = strings.TrimSpace(r.PostFormValue(p + "align"))
		if protocol.IsInput(e.Type) {
			in, msg := docEditInputFrom(r, p, e.Input, e.Type, lockedKeys)
			if msg != "" {
				return bad(msg)
			}
			e.Input = in
		} else {
			e.Input = nil
		}
		// Sperren setzt nur die Firmenvorlage, und nur für Objekte im Inhalt.
		if lk.Company {
			e.Lock = teil == "inhalt" && r.PostFormValue(p+"lock") != ""
		} // sonst bleibt die Sperre erhalten (auch bei der Ausnahme „Objekte“)
		out = append(out, e)
	}
	*docPart(&def, seite, teil) = out
	if document.IsFill(document.Kind(doc.Kind)) {
		if r.PostFormValue("fill_form") != "" {
			refs := map[string]string{}
			for _, k := range document.FillRefKinds {
				if m := r.PostFormValue("ref_" + k); m != document.RefNone && slices.Contains(document.FillRefModes, m) {
					refs[k] = m
				}
			}
			def.Fill = &document.FillSpec{Refs: refs}
		}
		docFillKeys(&def)
		if act := r.PostFormValue("aktion"); strings.HasPrefix(act, "eingabe:") {
			t := strings.TrimPrefix(act, "eingabe:")
			if !protocol.IsInput(t) {
				return bad("Ungültige Eingabe")
			}
			if teil != "inhalt" {
				return bad("Eingabefelder gehören in den Inhalt.")
			}
			docAddInput(&def, seite, t)
		}
	}
	if lk.Company && r.PostFormValue("lock_form") != "" {
		var toks []string
		for _, t := range r.PostForm["lock_tok"] {
			if slices.Contains(document.LockTokens, t) && !slices.Contains(toks, t) {
				toks = append(toks, t)
			}
		}
		def.Locked = toks
	}
	if s := r.PostFormValue("kopf"); s != "" && !lk.Header {
		def.Header.Style = s
	}
	// Firmenkopf, eigener oder ohne (gesperrt zusammen mit den Mastern)
	if !lk.Masters {
		modes := map[string]string{"company": protocol.FrameCompany, "own": protocol.FrameOwn, "none": protocol.FrameNone}
		for field, dst := range map[string]*string{"head_mode": &def.HeadMode, "foot_mode": &def.FootMode} {
			if v := r.PostFormValue(field); v != "" {
				m, ok := modes[v]
				if !ok {
					return bad("Unbekannte Wahl für Kopf oder Fuß.")
				}
				*dst = m
			}
		}
	}
	// „Alle Seiten drucken“ (nur sichtbar bei mehreren Seitenarten)
	if r.PostFormValue("alle_seiten_form") != "" && !lk.Pages {
		def.AllPages = r.PostFormValue("alle_seiten") != ""
	}
	// Master der Seitenart: Maße
	pg := &def.Pages[seite]
	if mk := strings.TrimSpace(r.PostFormValue("master")); mk != "" && !lk.Pages && !lk.Masters {
		pg.Master = mk
	}
	mi := docMasterIndex(&def, pg.Master)
	if !lk.Masters {
		var ok [3]bool
		def.Masters[mi].Margin, ok[0] = parseNum(r.PostFormValue("margin"))
		def.Masters[mi].HeaderH, ok[1] = parseNum(r.PostFormValue("header_h"))
		def.Masters[mi].FooterH, ok[2] = parseNum(r.PostFormValue("footer_h"))
		if !ok[0] || !ok[1] || !ok[2] {
			return bad("Zahlenfelder bitte mit Ziffern füllen.")
		}
	}
	if act := r.PostFormValue("aktion"); lk.Derived && ((lk.Pages && (act == "seite_neu" || act == "seite_weg")) || (lk.Masters && (act == "master_neu" || act == "master_weg" || act == "master_firmenkopf"))) {
		return bad("Dieser Teil ist von der Firmenvorlage gesperrt.")
	}
	// Aktionen für Seitenarten und Master
	next := seite
	switch r.PostFormValue("aktion") {
	case "seite_neu":
		cp := document.Page{Master: pg.Master, Body: append([]protocol.Element(nil), pg.Body...)}
		if lk.Derived {
			for i := range cp.Body {
				cp.Body[i].Lock = false // Kopien gehören der Ableitung; eigene Objekte lassen sich nicht sperren
			}
		}
		def.Pages = append(def.Pages, cp)
		next = len(def.Pages) - 1
	case "seite_weg":
		if len(def.Pages) < 2 {
			return bad("Die letzte Seitenart bleibt.")
		}
		def.Pages = append(def.Pages[:seite], def.Pages[seite+1:]...)
		def.Pages[0].When = "" // die erste Seite wird immer gedruckt
		next = 0
	case "master_neu":
		src := def.Masters[mi]
		src.Key = fmt.Sprintf("master-%d", len(def.Masters)+1)
		for hasMaster(&def, src.Key) {
			src.Key += "x"
		}
		src.Header = append([]protocol.Element(nil), src.Header...)
		src.Footer = append([]protocol.Element(nil), src.Footer...)
		def.Masters = append(def.Masters, src)
		def.Pages[seite].Master = src.Key
	case "master_firmenkopf":
		// Briefkopf der Firma (Logo, Anschrift, Pflichtangaben aus den Firmenstammdaten) als weiterer Master
		fk := document.FirmenkopfMaster()
		if !hasMaster(&def, fk.Key) {
			def.Masters = append(def.Masters, fk)
		}
		def.Pages[seite].Master = fk.Key
		// Gedruckt wird der freigegebene Firmenkopf; der Master ist die Kopie, die bei „eigener“ gilt.
		def.HeadMode, def.FootMode = protocol.FrameCompany, protocol.FrameCompany
	case "master_weg":
		if len(def.Masters) < 2 {
			return bad("Der letzte Master bleibt.")
		}
		key := pg.Master
		rest := def.Masters[:0:0]
		for _, m := range def.Masters {
			if m.Key != key {
				rest = append(rest, m)
			}
		}
		def.Masters = rest
		for i := range def.Pages {
			if def.Pages[i].Master == key {
				def.Pages[i].Master = def.Masters[0].Key
			}
		}
	}
	var edited *time.Time
	if s := r.PostFormValue("edited"); s != "" {
		t, err := time.Parse(time.RFC3339Nano, s)
		if err != nil {
			return bad("Ungültige Eingabe")
		}
		edited = &t
	}
	tx, err := h.db.Begin(r.Context())
	if err != nil {
		return seite, h.docMsg(r, err)
	}
	defer tx.Rollback(r.Context())
	if err := h.docStore().SaveDraft(r.Context(), tx, rev.ID, def, r.PostFormValue("notiz"), edited, docActor(r)); err != nil {
		if errors.Is(err, document.ErrStale) {
			return bad("Der Entwurf wurde inzwischen von jemand anderem geändert. Bitte neu laden.")
		}
		return seite, h.docMsg(r, err)
	}
	if err := tx.Commit(r.Context()); err != nil {
		return seite, h.docMsg(r, err)
	}
	return next, ""
}

// docReleasedKeys: die Schlüsselkennungen der Eingabefelder der aktuell freigegebenen Revision. Sie bleiben in jeder
// späteren Revision, weil die Antworten bereits ausgefüllter Formulare an ihnen hängen.
func (h *Handler) docReleasedKeys(ctx context.Context, doc *document.Document) map[string]bool {
	out := map[string]bool{}
	if doc.CurrentRev <= 0 {
		return out
	}
	rev, err := h.docStore().Revision(ctx, h.db, doc.ID, doc.CurrentRev)
	if err != nil {
		return out
	}
	for _, in := range document.FillInputs(rev.Def) {
		out[in.Key] = true
	}
	return out
}

// docEditInputFrom liest die Angaben eines Eingabeobjekts aus dem Formular (Felder e<i>_in_*). Ohne Formularwerte
// (neue Zeile, Art gewechselt) bleibt der alte Stand bzw. kommt eine Vorgabe mit leerer Schlüsselkennung, die
// docFillKeys nach dem Einlesen eindeutig vergibt.
func docEditInputFrom(r *http.Request, p string, old *protocol.Input, t string, locked map[string]bool) (*protocol.Input, string) {
	fresh := func() *protocol.Input {
		n := document.NewInput(t, nil)
		n.Key = ""
		if old != nil {
			n.Key, n.Label, n.Help, n.Required = old.Key, old.Label, old.Help, old.Required
		}
		return &n
	}
	if r.PostFormValue(p+"in") == "" {
		if old != nil {
			c := *old
			return &c, ""
		}
		return fresh(), ""
	}
	if r.PostFormValue(p+"in_kind") != t {
		return fresh(), "" // die Art wurde gewechselt: die alten Einstellungen passen nicht mehr
	}
	in := protocol.Input{Key: strings.TrimSpace(r.PostFormValue(p + "in_key")), Label: strings.TrimSpace(r.PostFormValue(p + "in_label")),
		Help: strings.TrimSpace(r.PostFormValue(p + "in_help")), Required: r.PostFormValue(p+"in_req") != ""}
	if old != nil && locked[old.Key] && in.Key != old.Key {
		return nil, "Die Schlüsselkennung „" + old.Key + "“ steht schon in einer freigegebenen Revision und bleibt."
	}
	switch t {
	case protocol.ElInText:
		in.Multiline = r.PostFormValue(p+"in_ml") != ""
	case protocol.ElInNumber:
		in.Unit = strings.TrimSpace(r.PostFormValue(p + "in_unit"))
		var ok [2]bool
		in.Min, ok[0] = parsePtr(r.PostFormValue(p + "in_min"))
		in.Max, ok[1] = parsePtr(r.PostFormValue(p + "in_max"))
		if !ok[0] || !ok[1] {
			return nil, "Zahlenfelder bitte mit Ziffern füllen."
		}
	case protocol.ElInChoice:
		in.Multi = r.PostFormValue(p+"in_multi") != ""
		for _, l := range strings.Split(strings.ReplaceAll(r.PostFormValue(p+"in_opts"), "\r", ""), "\n") {
			if l = strings.TrimSpace(l); l != "" {
				in.Options = append(in.Options, l)
			}
		}
	case protocol.ElInPhoto:
		in.MaxPhotos, _ = strconv.Atoi(strings.TrimSpace(r.PostFormValue(p + "in_maxph")))
	case protocol.ElInSign:
		in.Counter = r.PostFormValue(p+"in_counter") != ""
	case protocol.ElInRef:
		in.Ref = strings.TrimSpace(r.PostFormValue(p + "in_ref"))
	}
	if k := strings.TrimSpace(r.PostFormValue(p + "in_showkey")); k != "" {
		in.ShowIf = &protocol.ShowIf{Key: k, Op: strings.TrimSpace(r.PostFormValue(p + "in_showop")), Value: strings.TrimSpace(r.PostFormValue(p + "in_showval"))}
	}
	return &in, ""
}

// docFillKeys vergibt jedem Eingabefeld ohne Schlüsselkennung eine eindeutige (text, text_2 …).
func docFillKeys(d *document.Definition) {
	taken := map[string]bool{}
	for _, pg := range d.Pages {
		for _, e := range pg.Body {
			if e.Input != nil && e.Input.Key != "" {
				taken[e.Input.Key] = true
			}
		}
	}
	for i := range d.Pages {
		for j := range d.Pages[i].Body {
			e := &d.Pages[i].Body[j]
			if protocol.IsInput(e.Type) && e.Input != nil && e.Input.Key == "" {
				e.Input.Key = document.NewInput(e.Type, taken).Key
				taken[e.Input.Key] = true
			}
		}
	}
}

// docAddInput hängt ein neues Eingabefeld unten an den Inhalt der Seitenart.
func docAddInput(d *document.Definition, seite int, t string) {
	taken := map[string]bool{}
	for _, pg := range d.Pages {
		for _, e := range pg.Body {
			if e.Input != nil {
				taken[e.Input.Key] = true
			}
		}
	}
	pg := &d.Pages[seite]
	y := 0.0
	for _, e := range pg.Body {
		y = max(y, e.Y+e.H)
	}
	if len(pg.Body) > 0 {
		y += 3
	}
	margin := 15.0
	for _, m := range d.Masters {
		if m.Key == pg.Master {
			margin = m.Margin
		}
	}
	in := document.NewInput(t, taken)
	pg.Body = append(pg.Body, protocol.Element{Type: t, X: 0, Y: y, W: d.Format.W - 2*margin, H: docInputHeight(t, in), Input: &in})
}