package web

// Profil Formular des gemeinsamen Designers (Paket 4, 0.82.355; Entwurf docs/superpowers/specs/2026-12-22-folien-designer-design.md,
// Abschnitte 1.3, 3.1 und 4a). Ausfüllformulare (Art form.fill, Definition.Fill) sind Dokumente mit Revisionen: Entwurf, Prüfung,
// Freigabe (forms.release) bleiben unverändert. Die Seite /design/d/{id}/edit gestaltet den Entwurf auf der Zeichenfläche des Kerns:
// Eingabeobjekte (in.text, in.number, in.date, in.choice, in.check, in.photo, in.sign, in.ref) liegen als Objekte auf der Fläche,
// dazu Text, Feld, Linie, Kasten, Unterschriftslinien, Seitenarten (Seiten) sowie Kopf und Fuß des Masters. Gespeichert wird in den
// Entwurf der Revision (SaveDraft, Stand gegen gleichzeitiges Speichern, Änderungsvermerk ab Revision 2) – wie im alten Editor.
// Die Ausfüllseite, Antworten, Abgabe, PDF, Ablage/Versand und das Terminal (D9d) lesen weiter dieselbe Definition und bleiben
// unverändert. Der alte Editor (/documents/{id}/revisions/{rev}/edit?alt=1) bleibt erreichbar; mit dem Rückfall-Schalter
// „forms.fallback.form_editor“ führen alle Links wieder dorthin.
//
// Gleichheit: Der Designer ändert an einer Definition nur, was die Person auf der Fläche ändert. Unveränderte Objekte bekommen
// lediglich eine Kennung (aus Teil und Inhalt, formHashID); Schriftgrößen werden für die Fläche von Punkt in Millimeter umgerechnet und
// beim Speichern zurück (mergeFormDefinition, formToKern, formFromKern; Test TestFormMergeIdentity).
//
// Rechte: Gestalten und Speichern verlangen das bisherige Recht der Formulare (forms.create am Dokument) UND design.edit am
// Dokument (die Migration 438 hat beides den bisherigen Inhabern gegeben, niemand wird ausgesperrt, niemand bekommt mehr).

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/modules/designpack"
	"pdh/internal/modules/document"
	"pdh/internal/modules/protocol"
)

const (
	settingFormEditorFallback = "forms.fallback.form_editor"
	designFormPage            = "design-form"
	designFormMaxBody         = 2 << 20
	designFormMaxPages        = 50
	formPT                    = 25.4 / 72 // 1 pt in mm
)

// formEditorLegacy: true = Ausfüllformulare im alten Editor gestalten.
func (h *Handler) formEditorLegacy(ctx context.Context) bool {
	return h.appSetting(ctx, settingFormEditorFallback, "0") == "1"
}

// designMasterIdx: der Master, den die Zeichenfläche bearbeitet. Bei einem Master der einzige; bei mehreren der, den alle
// Seiten nutzen (die anderen bleiben unberührt). -1 = Seiten nutzen verschiedene Master oder die Zuordnung stimmt nicht.
func designMasterIdx(def document.Definition) int {
	switch {
	case len(def.Masters) == 0 || len(def.Pages) == 0:
		return -1
	case len(def.Masters) == 1:
		return 0
	}
	key := def.Pages[0].Master
	for _, p := range def.Pages {
		if p.Master != key {
			return -1
		}
	}
	idx := -1
	for i, m := range def.Masters {
		if m.Key == key {
			if idx >= 0 {
				return -1
			}
			idx = i
		}
	}
	return idx
}

// designMasterOf: der Master der Zeichenfläche (bei unklarer Zuordnung der erste).
func designMasterOf(def document.Definition) document.Master {
	return def.Masters[max(designMasterIdx(def), 0)]
}

// formDraftRev: die offene Revision im Entwurf (0 = keine).
func formDraftRev(doc *document.Document) int {
	if doc.OpenRev > 0 && doc.OpenState == document.StateDraft {
		return doc.OpenRev
	}
	return 0
}

// formEditHref: wohin „Bearbeiten“ eines Formular-Entwurfs führt – auf die Zeichenfläche, im Rückfall, ohne das Recht dort oder bei
// einer Definition, die der neue Editor nicht kennt, in den alten Editor.
func (h *Handler) formEditHref(r *http.Request, doc *document.Document) string {
	old := "/documents/" + doc.ID + "/revisions/" + strconv.Itoa(max(formDraftRev(doc), 1)) + "/edit?alt=1"
	if !document.IsFill(document.Kind(doc.Kind)) || h.formEditorLegacy(r.Context()) || formDraftRev(doc) == 0 {
		return old
	}
	if ok, _ := h.docCan(r, doc, dactEdit); !ok || !h.designHas(r, permDesignEdit, doc) {
		return old
	}
	return "/design/d/" + doc.ID + "/edit"
}

// designFormDoc: Dokument und Entwurf, wenn die Person sie gestalten darf; sonst Fehlerantwort.
func (h *Handler) designFormDoc(w http.ResponseWriter, r *http.Request, asJSON bool) (*document.Document, *document.Revision, bool) {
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
	if err != nil || !document.IsFill(document.Kind(doc.Kind)) || !h.designHas(r, permDesignView, doc) || !h.formsHas(r, permFormsView, doc) {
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
	h.designOpenDef(r.Context(), doc, rev)
	return doc, rev, true
}

// ---------- Umrechnung Definition <-> Zeichenfläche ----------

func fround(v float64, n int) float64 {
	p := math.Pow(10, float64(n))
	return math.Round(v*p) / p
}

// formHashID: Kennung eines Objekts, das keine eigene (oder eine doppelte) hat: Teil und Prüfsumme seines Inhalts. Sie hängt nicht an
// Seite und Nummer: Die Fläche behält ihre Kennungen nach dem Speichern, auch wenn davor etwas gelöscht oder umsortiert wurde.
// part: "e" Inhalt, "h" Kopf, "f" Fuß.
func formHashID(part string, e protocol.Element) string {
	raw, err := json.Marshal(e)
	if err != nil { // Zahlen ohne JSON-Darstellung kommen in gespeicherten Definitionen nicht vor
		raw = []byte(fmt.Sprintf("%+v", e))
	}
	sum := sha256.Sum256(raw)
	return part + hex.EncodeToString(sum[:8])
}

// formToKern: ein Objekt für die Zeichenfläche (Kennung gesetzt, Schriftgröße in mm statt pt).
func formToKern(e protocol.Element, id string) protocol.Element {
	e.ID = id
	if e.Style.Size > 0 {
		e.Style.Size = fround(e.Style.Size*formPT, 3)
	}
	return e
}

// formFromKern: das Objekt der Zeichenfläche zurück in die Definition (Schriftgröße wieder in pt, nichts, was das Profil nicht kennt).
func formFromKern(e protocol.Element) protocol.Element {
	if e.Style.Size > 0 {
		e.Style.Size = fround(e.Style.Size/formPT, 2)
	}
	e.Rot, e.Hidden = 0, false
	if e.Type != protocol.ElRepeat {
		e.Cols, e.Gap = 0, 0
	}
	if e.Type != protocol.ElRepeat && e.Type != protocol.ElTable {
		e.GroupBy, e.GroupSum = "", ""
	}
	if !protocol.IsInput(e.Type) {
		e.Input = nil
	}
	return e
}

// kernMaster: Kopf und Fuß einer Seitengestaltung für die Zeichenfläche.
type kernMaster struct{ header, footer []protocol.Element }

// formKern: die Seiten und je Seitengestaltung (Reihenfolge wie def.Masters) Kopf und Fuß für die Zeichenfläche. Kennungen sind im
// ganzen Dokument eindeutig: Wer eine eigene, einmalige hat, behält sie; alle anderen bekommen eine aus ihrem Inhalt (formHashID),
// gleiche Objekte mit Nummer (_2, _3 …).
func formKern(def document.Definition) (pages [][]protocol.Element, masters []kernMaster) {
	own := map[string]int{}
	count := func(els []protocol.Element) {
		for _, e := range els {
			if e.ID != "" {
				own[e.ID]++
			}
		}
	}
	for _, m := range def.Masters {
		count(m.Header)
		count(m.Footer)
	}
	for _, pg := range def.Pages {
		count(pg.Body)
	}
	used := map[string]bool{}
	list := func(part string, els []protocol.Element) []protocol.Element {
		out := make([]protocol.Element, 0, len(els))
		for _, e := range els {
			id := e.ID
			if own[id] != 1 { // keine eigene oder eine doppelte (kopierter Master des alten Editors)
				base := formHashID(part, e)
				id = base
				for n := 2; own[id] > 0 || used[id]; n++ {
					id = base + "_" + strconv.Itoa(n)
				}
			}
			used[id] = true
			out = append(out, formToKern(e, id))
		}
		return out
	}
	for _, pg := range def.Pages {
		pages = append(pages, list("e", pg.Body))
	}
	masters = make([]kernMaster, len(def.Masters))
	for i, m := range def.Masters {
		masters[i] = kernMaster{header: list("h", m.Header), footer: list("f", m.Footer)}
	}
	return pages, masters
}

// formBody: Seiten, Kopf und Fuß der ersten Ansicht.
func formBody(def document.Definition) (pages [][]protocol.Element, header, footer []protocol.Element) {
	pages, masters := formKern(def)
	if len(masters) > 0 {
		m := masters[max(designMasterIdx(def), 0)]
		header, footer = m.header, m.footer
	}
	return pages, header, footer
}

// formMatch ordnet den Kennungen der Anfrage die gespeicherten Objekte zu – erst genau, dann über die Prüfsumme des Inhalts. Das
// zweite braucht es, wenn die Fläche seit dem Öffnen schon gespeichert hat: Von gleichen Objekten kann eines fehlen, eine
// doppelte eigene Kennung kann inzwischen einmalig sein.
func formMatch(def document.Definition, ids []string) map[string]protocol.Element {
	pages, masters := formKern(def)
	exact, spare := map[string]protocol.Element{}, map[string][]string{}
	add := func(part string, kern, orig []protocol.Element) {
		for i := range kern {
			exact[kern[i].ID] = orig[i]
			base := formHashID(part, orig[i])
			spare[base] = append(spare[base], kern[i].ID)
		}
	}
	for pi := range pages {
		add("e", pages[pi], def.Pages[pi].Body)
	}
	for i, m := range masters {
		add("h", m.header, def.Masters[i].Header)
		add("f", m.footer, def.Masters[i].Footer)
	}
	out, taken := map[string]protocol.Element{}, map[string]bool{}
	for _, id := range ids {
		if o, ok := exact[id]; ok && id != "" {
			out[id], taken[id] = o, true
		}
	}
	for _, id := range ids {
		if _, ok := out[id]; ok {
			continue
		}
		base, _, _ := strings.Cut(id, "_")
		for _, k := range spare[base] {
			if !taken[k] {
				out[id], taken[k] = exact[k], true
				break
			}
		}
	}
	return out
}

// formDefIDs: die Kennungen aller Objekte einer Definition in fester Reihenfolge.
func formDefIDs(def document.Definition) []string {
	var out []string
	add := func(els []protocol.Element) {
		for _, e := range els {
			out = append(out, e.ID)
		}
	}
	for _, p := range def.Pages {
		add(p.Body)
	}
	for _, m := range def.Masters {
		add(m.Header)
		add(m.Footer)
	}
	return out
}

// formSaveIn: Anfrage von POST /design/d/{id}/form-save.
type formSaveIn struct {
	Edited  string             `json:"edited"`
	Note    string             `json:"note"`
	Reflow  bool               `json:"reflow"` // Reihenfolge der Objekte nach ihrer Lage auf der Fläche (von oben nach unten, links vor rechts)
	Margin  *float64           `json:"margin"`
	HeaderH *float64           `json:"header_h"`
	FooterH *float64           `json:"footer_h"`
	Refs    map[string]string  `json:"refs"`
	Pages   []formPageIn       `json:"pages"`
	Header  []protocol.Element `json:"header"`
	Footer  []protocol.Element `json:"footer"`
	// Wahl je Dokument: "" = Firmenkopf, "own", "none"; fehlt = unverändert.
	HeadMode *string `json:"head_mode"`
	FootMode *string `json:"foot_mode"`
	// Dokumentenkopf: off, iso oder compact; fehlt = unverändert.
	DocHeader *string `json:"doc_header"`
	// Seitengestaltungen (fehlt = eine für alle Seiten, dann gelten header, footer und die Maße oben).
	Masters []formMasterIn `json:"masters"`
	// Gesperrte Teile – nur an der Firmenvorlage wirksam; fehlt = unverändert.
	Locks *[]string `json:"locks"`
	// Seitenformat (document.FormatKey); leer = unverändert.
	Format string `json:"format"`
	// Ableitung: Revision der Firmenvorlage beim Öffnen.
	BaseRev int `json:"base_rev"`
}

// formPageIn: eine Seite der Anfrage.
type formPageIn struct {
	Body   []protocol.Element `json:"body"`
	When   *string            `json:"when"`   // nur Protokolle und Scheine: „Seite nur wenn“ (fehlt = unverändert)
	Master *string            `json:"master"` // Seitengestaltung der Seite (fehlt = unverändert)

	unlocked []string // Kennungen der Objekte, deren Sperre die Anfrage ausdrücklich aufhebt ("lock": false)
}

// UnmarshalJSON merkt sich zusätzlich, wo "lock": false steht. Ein fehlendes Feld ist keine Aufhebung.
func (p *formPageIn) UnmarshalJSON(raw []byte) error {
	type plain formPageIn
	var v plain
	if err := json.Unmarshal(raw, &v); err != nil {
		return err
	}
	var marks struct {
		Body []struct {
			ID   string `json:"id"`
			Lock *bool  `json:"lock"`
		} `json:"body"`
	}
	if err := json.Unmarshal(raw, &marks); err != nil {
		return err
	}
	for _, m := range marks.Body {
		if m.Lock != nil && !*m.Lock {
			v.unlocked = append(v.unlocked, m.ID)
		}
	}
	*p = formPageIn(v)
	return nil
}

// formMasterIn: eine Seitengestaltung der Anfrage. From: die Gestaltung, von der sie kopiert wurde.
type formMasterIn struct {
	Key     string             `json:"key"`
	From    string             `json:"from"`
	Margin  *float64           `json:"margin"`
	HeaderH *float64           `json:"header_h"`
	FooterH *float64           `json:"footer_h"`
	Header  []protocol.Element `json:"header"`
	Footer  []protocol.Element `json:"footer"`
}

// setDocHeader: die Wahl des Dokumentenkopfs übernehmen (Formular, Protokoll, Schein).
func setDocHeader(def *document.Definition, style *string) error {
	if style == nil {
		return nil
	}
	if !slices.Contains([]string{document.HeaderOff, document.HeaderISO, document.HeaderCompact}, *style) {
		return errors.New("Unbekannter Dokumentenkopf.")
	}
	if *style == document.HeaderOff && def.Header.Style == "" {
		return nil // „kein Kopf“ war es schon: nichts ändern (sonst gälte das an gesperrten Vorlagen als Änderung)
	}
	def.Header.Style = *style
	return nil
}

// docHeaderBoot: die Auswahl „Dokumentenkopf“ der Zeichenfläche.
func docHeaderBoot(lang string, boot map[string]any, def document.Definition) {
	boot["docHeader"] = def.Header.Style
	if def.Header.Style == "" {
		boot["docHeader"] = document.HeaderOff
	}
	boot["docHeaders"] = []map[string]string{
		{"key": document.HeaderOff, "label": tr(lang, "Kein Dokumentenkopf")},
		{"key": document.HeaderISO, "label": tr(lang, "ISO-Kopf")},
		{"key": document.HeaderCompact, "label": tr(lang, "Kompakter Kopf")},
	}
}

func nzEls(e []protocol.Element) []protocol.Element {
	if e == nil {
		return []protocol.Element{}
	}
	return e
}

// reflowByPosition: stabile Reihenfolge nach der Lage (Zeilen von 2 mm, dann von links nach rechts). Die Ausfüllseite zeigt die
// Eingabefelder in der Reihenfolge der Definition; so folgt sie dem, was auf der Fläche steht.
func reflowByPosition(els []protocol.Element) {
	sort.SliceStable(els, func(i, j int) bool {
		a, b := math.Floor(els[i].Y/2), math.Floor(els[j].Y/2)
		if a != b {
			return a < b
		}
		return els[i].X < els[j].X
	})
}

// mergeFormDefinition setzt die Objekte der Zeichenfläche in den Entwurf (Seiten, Kopf, Fuß, Bezug, Maße des Masters) und lässt
// alles andere der Definition unberührt. locked: Schlüsselkennungen der freigegebenen Revision – sie bleiben an ihrem Objekt.
func mergeFormDefinition(old document.Definition, in formSaveIn, locked map[string]bool) (document.Definition, error) {
	raw, err := document.Canonical(old)
	if err != nil {
		return old, err
	}
	def, err := document.Decode(raw)
	if err != nil {
		return old, err
	}
	if len(in.Pages) < 1 || len(in.Pages) > designFormMaxPages {
		return old, errors.New("Die Seitenzahl ist ungültig.")
	}
	all := append([]formPageIn(nil), in.Pages...)
	for _, m := range in.Masters {
		all = append(all, formPageIn{Body: m.Header}, formPageIn{Body: m.Footer})
	}
	var ids []string
	for _, pg := range all {
		for _, e := range pg.Body {
			ids = append(ids, e.ID)
		}
	}
	oldEls := formMatch(old, ids)
	check := func(els []protocol.Element) (string, bool) {
		for _, e := range els {
			if e.Input == nil {
				continue
			}
			if o, ok := oldEls[e.ID]; ok && o.Input != nil && locked[o.Input.Key] && e.Input.Key != o.Input.Key {
				return o.Input.Key, false
			}
		}
		return "", true
	}
	conv := func(els []protocol.Element) []protocol.Element {
		out := make([]protocol.Element, 0, len(els))
		for _, e := range els {
			e = formFromKern(e)
			if protocol.IsInput(e.Type) && e.Input == nil {
				n := document.NewInput(e.Type, nil)
				n.Key = ""
				e.Input = &n
			}
			out = append(out, e)
		}
		return out
	}
	bodies := make([][]protocol.Element, 0, len(in.Pages))
	for _, pg := range all {
		if k, ok := check(pg.Body); !ok {
			return old, fmt.Errorf("Die Schlüsselkennung „%s“ steht schon in einer freigegebenen Revision und bleibt.", k)
		}
	}
	for _, pg := range in.Pages {
		body := conv(pg.Body)
		if in.Reflow {
			reflowByPosition(body)
		}
		bodies = append(bodies, body)
	}
	pages, err := mergeFrames(&def, old, in, bodies, conv)
	if err != nil {
		return old, err
	}
	def.Pages = pages
	if err := setFrameModes(&def, in); err != nil {
		return old, err
	}
	if err := setDocHeader(&def, in.DocHeader); err != nil {
		return old, err
	}
	if in.Refs != nil {
		refs := map[string]string{}
		for _, k := range document.FillRefKinds {
			if md := in.Refs[k]; md != document.RefNone && slices.Contains(document.FillRefModes, md) {
				refs[k] = md
			}
		}
		def.Fill = &document.FillSpec{Refs: refs}
	}
	docFillKeys(&def)
	return def, nil
}

// formProblem: eine offene Angabe der Prüfung für die Anzeige (Pfad, Objektkennung, Text).
type formProblem struct {
	Path string `json:"path"`
	ID   string `json:"id,omitempty"`
	Text string `json:"text"`
}

// formProblems: die Prüfung der Freigabe (document.Validate) mit der Kennung des betroffenen Objekts.
func formProblems(lang string, def document.Definition) []formProblem {
	var out []formProblem
	for _, p := range document.Validate(document.KindFormFill, def) {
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

// ---------- Seiten ----------

type designFormData struct {
	BaseData
	Boot   map[string]any
	Name   string
	Number string
	Rev    int
	Alt    string
	Detail string
	Title  string // Überschrift (übersetzt)
}

// formPalette: die Knöpfe für Eingabeobjekte (wie im alten Editor).
func formPalette(lang string) []map[string]string {
	var out []map[string]string
	for _, p := range docInputPalette {
		out = append(out, map[string]string{"type": p.Type, "label": tr(lang, p.Label), "icon": p.Icon})
	}
	return out
}

// DesignFormEdit: GET /design/d/{id}/edit für Ausfüllformulare – die Zeichenfläche.
func (h *Handler) DesignFormEdit(w http.ResponseWriter, r *http.Request) {
	doc, rev, ok := h.designFormDoc(w, r, false)
	if !ok {
		return
	}
	lang := h.requestLang(r)
	old := "/documents/" + doc.ID + "/revisions/" + strconv.Itoa(rev.Rev) + "/edit?alt=1"
	if h.formEditorLegacy(r.Context()) {
		http.Redirect(w, r, old, http.StatusSeeOther)
		return
	}
	def := rev.Def
	pages, header, footer := formBody(def)
	info, _ := document.Info(document.KindFormFill)
	var fields, tables []map[string]string
	keys := make([]string, 0, len(info.Catalog.Fields))
	for k := range info.Catalog.Fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fields = append(fields, map[string]string{"key": k, "label": tr(lang, info.Catalog.Fields[k])})
	}
	for t, cols := range info.Catalog.Tables {
		tables = append(tables, map[string]string{"key": t, "cols": strings.Join(cols, ",")})
	}
	sort.Slice(tables, func(i, j int) bool { return tables[i]["key"] < tables[j]["key"] })
	var refKinds []map[string]string
	refs := map[string]string{}
	for _, k := range document.FillRefKinds {
		refKinds = append(refKinds, map[string]string{"key": k, "label": tr(lang, docRefLabels[k])})
		refs[k] = def.Fill.RefMode(k)
	}
	var modes []map[string]string
	for _, m := range document.FillRefModes {
		modes = append(modes, map[string]string{"key": m, "label": tr(lang, docRefModeLabels[m])})
	}
	var refTargets []map[string]string
	for _, t := range docInputRefTargets {
		refTargets = append(refTargets, map[string]string{"key": t[0], "label": tr(lang, t[1])})
	}
	mst := designMasterOf(def)
	edited := ""
	if rev.EditedAt != nil {
		edited = rev.EditedAt.Format(time.RFC3339Nano)
	}
	var lockedKeys []string
	for k := range h.docReleasedKeys(r.Context(), doc) {
		lockedKeys = append(lockedKeys, k)
	}
	sort.Strings(lockedKeys)
	base := "/design/d/" + doc.ID
	boot := map[string]any{
		"doc": doc.ID, "rev": rev.Rev, "name": doc.Name, "number": doc.Number, "edited": edited, "stamp": rev.Stamp, "note": rev.ChangeNote, "needNote": rev.Rev > 1,
		"format": map[string]float64{"w": def.Format.W, "h": def.Format.H},
		"fonts":  h.designFonts(r.Context(), lang, designpack.DefinitionFonts(def)),
		"margin": mst.Margin, "headerH": mst.HeaderH, "footerH": mst.FooterH,
		"pages": pages, "header": header, "footer": footer, "refs": refs, "refKinds": refKinds, "refModes": modes, "refTargets": refTargets,
		"locked": lockedKeys, "insert": h.designInsertBoot(lang, doc), "fields": fields, "tables": tables, "palette": formPalette(lang), "problems": formProblems(lang, def),
		"urls": map[string]string{"save": base + "/form-save", "preview": "/documents/" + doc.ID + "/revisions/" + strconv.Itoa(rev.Rev) + "/preview.pdf",
			"old": old, "detail": "/documents/" + doc.ID},
	}
	if h.oldEditorsHidden(r.Context()) {
		old = "" // Schalter „Alte Editoren ausblenden“ (design_migrate.go): keine Verweise in den alten Editor
		boot["urls"].(map[string]string)["old"] = ""
	}
	h.letterheadBoot(r.Context(), boot, doc, def)
	docHeaderBoot(lang, boot, def)
	h.designFrameBoot(r, boot, doc, def, rev.BaseRev)
	d := designFormData{BaseData: h.baseData(r, designFormPage, "Formular gestalten", "Design"), Boot: boot, Name: doc.Name, Number: doc.Number, Rev: rev.Rev, Alt: old, Detail: "/documents/" + doc.ID, Title: tr(lang, "Formular gestalten")}
	h.attachDesignEditFrame(r, &d.BaseData, designFormPage, doc, designEditKindFor(document.Kind(doc.Kind), ""))
	h.render(w, "design_form", d)
}

// DesignFormSave: POST /design/d/{id}/form-save – Entwurf speichern (SaveDraft). Die Prüfung der Freigabe läuft mit und meldet
// offene Angaben (Beschriftung, Auswahlwerte, Schlüsselkennung …); gespeichert wird trotzdem, wie im alten Editor – eingereicht
// wird erst, wenn nichts mehr offen ist.
func (h *Handler) DesignFormSave(w http.ResponseWriter, r *http.Request) {
	doc, rev, ok := h.designFormDoc(w, r, true)
	if !ok {
		return
	}
	lang := h.requestLang(r)
	if h.protoStandIn(r) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": tr(lang, msgProtoStandIn)})
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, designFormMaxBody))
	var in formSaveIn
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
	if in.BaseRev != rev.BaseRev {
		writeJSON(w, http.StatusConflict, map[string]any{"error": tr(lang, msgBaseMoved), "conflict": true})
		return
	}
	def, err := mergeFormDefinition(rev.Def, in, h.docReleasedKeys(r.Context(), doc))
	if err == nil {
		err = designApplyRules(doc, rev.Def, &def, in)
	}
	if err != nil {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": tr(lang, err.Error())})
		return
	}
	if msg := h.designFontProblem(r, designpack.DefinitionFonts(rev.Def), designpack.DefinitionFonts(def)); msg != "" {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": msg})
		return
	}
	tx, err := h.db.Begin(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": tr(lang, h.docMsg(r, err))})
		return
	}
	defer tx.Rollback(r.Context()) //nolint:errcheck // nach Commit wirkungslos
	if err := h.docStore().LockBase(r.Context(), tx, doc.ID); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": tr(lang, h.docMsg(r, err))})
		return
	}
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
	if h.designBaseMoved(r.Context(), tx, doc, rev.BaseRev) { // Freigabe der Firmenvorlage während des Speicherns
		writeJSON(w, http.StatusConflict, map[string]any{"error": tr(lang, msgBaseMoved), "conflict": true})
		return
	}
	newEdited, stamp, err := h.draftSaved(r.Context(), tx, rev.ID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": tr(lang, h.docMsg(r, err))})
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": tr(lang, h.docMsg(r, err))})
		return
	}
	componentLog("formulare").Info().Str("dokument", doc.ID).Int("revision", rev.Rev).Str("von", getUser(r).ID).Msg("formular im designer gespeichert")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "edited": newEdited, "stamp": stamp, "problems": formProblems(lang, def)})
}

// formMigrated: wie viele Ausfüllformulare liegen schon im neuen Format (Zähler des Arbeitsplatzes)? Ein Formular zählt, wenn seine
// aktuelle Revision Felder des Designers trägt (Kennung der Objekte, Entwurf des Designers).
func (h *Handler) formMigrated(ctx context.Context, docs []*document.Document) int {
	n := 0
	for _, d := range docs {
		if d.Kind != string(document.KindFormFill) {
			continue
		}
		num := d.CurrentRev
		if d.OpenRev > 0 {
			num = d.OpenRev
		}
		rev, err := h.docStore().Revision(ctx, h.db, d.ID, num)
		if err == nil && designFormatDone(rev.Def) {
			n++
		}
	}
	return n
}
