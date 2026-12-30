package web

// Bereich „Design“ – Arbeitsplatz des gemeinsamen Designers (Entwurf docs/superpowers/specs/2026-12-22-folien-designer-design.md,
// Abschnitt 0b, 4a; Paket 0, 0.82.333). Links der Baum der Bibliothek (Dokumentart → Dokument), Mitte der Arbeitsplatz mit den
// Zählern „im neuen Format“ je Art, rechts die Eigenschaften des gewählten Dokuments, im Menüband die Aktionen. Noch keine Art ist
// umgestellt: gestaltet wird in den alten Editoren, bis das jeweilige Profil (Pakete 1 bis 5) gleichwertig ist. Die Prüfseite
// (/design/check) zeigt den Kern mit einem Beispieldokument.
//
// Rechte: design.view (lesen), design.edit, design.release, design.delete, design.admin (Bereichsadministrator),
// design.dashboards_global. Jedes mit Abteilungsebene; Aktionen an einem Dokument prüfen die Abteilung des Dokuments.

import (
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"

	"pdh/internal/modules/document"
)

// Rechte des Bereichs Design (Migration 438).
const (
	permDesignView       = "design.view"
	permDesignEdit       = "design.edit"
	permDesignRelease    = "design.release"
	permDesignDelete     = "design.delete"
	permDesignAdmin      = "design.admin"
	permDesignDashGlobal = "design.dashboards_global"
	designCheckPage      = "design-check"
	designTreeLimit      = 500
	msgDesignNeedView    = "Dir fehlt das Recht „Design: Vorlagen und Dokumente lesen“."
)

// designAll: Recht in allen Abteilungen (Firmendokument, Einstellungen).
func (h *Handler) designAll(r *http.Request, perm string) bool { return h.hasPermEverywhere(r, perm) }

// designHas: das Recht für dieses Dokument. Firmendokumente (ohne Abteilung): lesen mit dem Recht irgendwo, alles andere nur mit
// dem Recht überall. Persönliche Dokumente: nur die Eigentümerin mit dem Recht, sonst der Design-Administrator überall.
func (h *Handler) designHas(r *http.Request, perm string, d *document.Document) bool {
	if d == nil {
		return false
	}
	if document.IsLetterhead(document.Kind(d.Kind)) {
		// Der Firmenkopf hat sein eigenes Recht statt „Design: gestalten“; freigegeben wird mit „Formulare freigeben“.
		switch perm {
		case permDesignView:
			return h.hasPerm(r, perm) || h.formsAll(r, permFormsLetterhead)
		case permDesignEdit:
			return h.formsAll(r, permFormsLetterhead)
		case permDesignRelease:
			return h.formsAll(r, permFormsRelease)
		}
		return false
	}
	if d.Scope == document.ScopePersonal {
		if d.OwnerID != "" && d.OwnerID == formsUserID(r) {
			return h.hasPerm(r, perm)
		}
		return h.designAll(r, permDesignAdmin)
	}
	if d.DepartmentID == "" {
		if perm == permDesignView {
			return h.hasPerm(r, perm)
		}
		return h.designAll(r, perm)
	}
	return h.hasPermIn(r, perm, []string{d.DepartmentID})
}

// designSees: sieht die Person das Dokument im Arbeitsplatz? Folien-Dokumente enthalten die Einstellungen der Live-Objekte und
// bleiben denen vorbehalten, die gestalten dürfen (wie im alten Editor: forms.slides überall).
func (h *Handler) designSees(r *http.Request, d *document.Document) bool {
	if d.Kind == string(document.KindSlide) {
		return h.designHas(r, permDesignEdit, d)
	}
	return h.designHas(r, permDesignView, d)
}

// designKindRow: eine Zeile des Zählers „migriert x von y“ (Entwurf 4b).
type designKindRow struct {
	Key, Label, Unit, Old, OldLabel string
	Total, Migrated                 int
	Active                          bool
}

// designDocRow: ein Dokument des Arbeitsplatzes.
type designDocRow struct {
	ID, Number, Name, KindLabel, Dept, State, Old string
	Edit                                          string // Zeichenfläche des Designers (leer: noch keine für diese Art oder kein Recht)
	Rev                                           int
	CanEdit, CanRelease, CanDelete                bool
	NewDraft                                      bool             // „Bearbeiten“ legt zuerst eine Revision an (design_draft.go)
	Revisions                                     string           // Seite mit Revisionen, Prüfen und Freigeben
	Label                                         *designLabelActs // Aktionen der gewählten Etikettenvorlage (neuer Rahmen)
	Flow                                          *designFlow      // Prüfen und Freigeben der offenen Revision (gewählte Vorlage, neuer Rahmen)
}

// designFlow: die offene Revision der gewählten Vorlage. Why: Grund (übersetzt), warum die nächste Aktion nicht geht.
type designFlow struct {
	Rev                                             int
	State, Fingerprint, PreviewURL, ReturnNote, Why string
	Stamp                                           string      // Entwurf: Stand für „Freigeben“ (DraftStamp)
	CanDirect                                       bool        // Entwurf: einreichen und freigeben in einem Schritt
	WhyDirect                                       string      // sonst der Grund (übersetzt)
	Settings                                        bool        // nur das Vier-Augen-Prinzip sperrt, und die Person darf es umstellen
	Delete                                          *ribbonItem // Entwurf der ersten Revision: das ganze Dokument löschen (ab Revision 2 „Entwurf löschen“)
	docRevFlags
}

// designFlowFor: nil ohne offene Revision und bei Arten ohne Prüfung (Etiketten, Folien).
func (h *Handler) designFlowFor(r *http.Request, doc *document.Document) *designFlow {
	kind := document.Kind(doc.Kind)
	info, ok := document.Info(kind)
	if !ok || !info.ReleaseRequired || document.IsLabel(kind) || kind == document.KindSlide || doc.OpenRev == 0 {
		return nil
	}
	rev, err := h.docStore().Revision(r.Context(), h.db, doc.ID, doc.OpenRev)
	if err != nil {
		componentLog("design").Error().Err(err).Str("dokument", doc.ID).Msg("offene revision laden")
		return nil
	}
	lang := h.requestLang(r)
	f := &designFlow{Rev: rev.Rev, State: rev.State, Fingerprint: rev.Fingerprint}
	// Die Aktionen laufen über /documents: ohne Leserecht dort gibt es das Dokument nicht.
	if !h.formsHas(r, permFormsView, doc) {
		f.Why = tr(lang, "Dir fehlt das Recht „Formulare lesen und verwenden“.")
		f.WhyDirect = f.Why
		return f
	}
	f.ReturnNote = rev.ReturnNote // Freitext: nur mit Leserecht
	f.docRevFlags = h.docRevFlags(r, doc, rev)
	f.PreviewURL = "/documents/" + doc.ID + "/revisions/" + strconv.Itoa(rev.Rev) + "/preview.pdf"
	if rev.State == document.StateDraft {
		if rev.Rev == 1 {
			it := h.docDeleteItem(r, doc, "?back=design")
			f.Delete = &it
		}
		f.Stamp = h.draftStamp(r.Context(), h.db, rev)
		why := h.draftReleaseDenied(r, doc, rev)
		f.CanDirect, f.WhyDirect, f.Settings = why == "", tr(lang, why), h.fourEyesLink(r, why)
	} else {
		f.Settings = h.fourEyesLink(r, f.WhyRelease)
	}
	switch {
	case rev.State == document.StateDraft && !f.CanSubmit:
		_, why := h.docCan(r, doc, dactEdit)
		f.Why = tr(lang, why)
	case rev.State == document.StateReview && !f.CanRelease:
		f.Why = tr(lang, f.WhyRelease)
	}
	return f
}

// designLabelActs: was die Person im Arbeitsplatz mit Etikettenvorlagen tun darf (Aktionen der Liste /labels/designer).
type designLabelActs struct {
	Kind, ID, Name         string
	IsDefault, SizeDefault bool
	CanCreate, CanDelete   bool
}

// designLabelActions: die Aktionen zur Art (doc nil: nur „Neue Vorlage“) oder zur gewählten Vorlage; nil ohne „Etiketten
// gestalten“ und „Design: gestalten“ oder im Rückfall auf die alte Tabelle.
func (h *Handler) designLabelActions(r *http.Request, kind document.Kind, doc *document.Document) *designLabelActs {
	if !document.IsLabel(kind) || !h.canLabelDesign(r) || h.labelsLegacy(r.Context()) {
		return nil
	}
	a := &designLabelActs{Kind: document.LabelKindOf(kind), CanCreate: true}
	if doc == nil {
		if !h.hasPermEverywhere(r, permDesignEdit) {
			return nil
		}
		return a
	}
	if !h.designHas(r, permDesignEdit, doc) {
		return nil
	}
	t, err := h.getLabelTemplate(r.Context(), doc.ID)
	if err != nil {
		componentLog("design").Warn().Err(err).Msg("etikettenvorlage laden")
		return nil
	}
	a.ID, a.Name, a.IsDefault, a.SizeDefault = t.ID, t.Name, t.IsDefault, t.SizeDefault
	a.CanDelete = h.canLabelDelete(r, t.Kind)
	return a
}

type designPageData struct {
	BaseData
	Kinds                       []designKindRow
	Rows                        []designDocRow
	Sel                         *designDocRow
	Kind                        string
	More                        bool
	CanEdit, CanRelease         bool
	CanDelete, CanAdmin         bool
	CanImport                   bool // Import-Seite (design_import.go)
	CanDashGlobal, ExtraProfile bool
	Mig                         *designMigView   // Bestandsmigration und Schalter (nur mit design.edit überall)
	HideOld                     bool             // Alte Editoren ausgeblendet (design_migrate.go)
	NewLabel                    *designLabelActs // gewählte Etikettenart ohne gewählte Vorlage: „Neue Vorlage“
	NewDoc                      *designNewDoc    // ?neu=1: „Neues Dokument“ (nur neuer Rahmen)
	LabelSizes                  []labelSize
	Message, Error              string // Ergebnis einer Etiketten-Aktion
	Derive                      *designDerive  // „Ableiten“ der gewählten Firmenvorlage (neuer Rahmen)
	Derived                     *designDerived // Stand der gewählten Ableitung (neuer Rahmen)
	Restore                     []designRestoreRow // fehlende mitgelieferte Vorlagen (design_restore.go)
	RestoreOpen, CanRestore     bool
	Manage                      bool   // Verwaltung in der Mitte: Karte „Alte Vorlagen übernehmen“ (Menüband, Rückkehr nach dem Übernehmen)
}

// designNewDoc: das Formular „Neues Dokument“ (Ziel POST /documents wie auf der Seite „Formulare“).
type designNewDoc struct {
	Kinds         []docKindOpt
	Depts         []protoOption
	CompanyOK, OK bool
	Art           string // vorgewählte Art
}

// designOldEditor: Adresse des alten Editors einer Dokumentart (bleibt bis zur Abschaltung, Entscheidung 3).
func designOldEditor(kind, id string) (href, label string) {
	switch {
	case kind == string(document.KindSlide):
		return "/terminal-slides", "Infobildschirm"
	case document.IsLabel(document.Kind(kind)):
		return "/labels/designer/" + id + "?alt=1", "Etiketten-Designer"
	}
	return "/documents/" + id, "Formulare"
}

// designKindOld: Adresse der Liste des alten Editors je Art.
func designKindOld(kind string) (href, label string) {
	switch {
	case kind == string(document.KindSlide):
		return "/terminal-slides", "Infobildschirm"
	case document.IsLabel(document.Kind(kind)):
		return "/labels/designer", "Etiketten-Designer"
	}
	return "/documents?art=" + url.QueryEscape(kind), "Formulare"
}

func designLink(kind, doc string) string {
	q := url.Values{}
	if kind != "" {
		q.Set("art", kind)
	}
	if doc != "" {
		q.Set("doc", doc)
	}
	if s := q.Encode(); s != "" {
		return "/design?" + s
	}
	return "/design"
}

// DesignWorkplace: GET /design – Arbeitsplatz.
func (h *Handler) DesignWorkplace(w http.ResponseWriter, r *http.Request) {
	if !h.hasPerm(r, permDesignView) {
		http.Error(w, tr(h.requestLang(r), msgDesignNeedView), http.StatusForbidden)
		return
	}
	q := r.URL.Query()
	d := designPageData{BaseData: h.baseData(r, "design", "Design-Arbeitsplatz", "Design")}
	d.Kind = q.Get("art")
	if !slices.ContainsFunc(document.Profiles(), func(p document.Profile) bool { return string(p.Kind) == d.Kind }) {
		d.Kind = ""
	}
	selID := q.Get("doc")
	d.CanEdit, d.CanRelease = h.hasPerm(r, permDesignEdit), h.hasPerm(r, permDesignRelease)
	d.CanDelete, d.CanAdmin = h.hasPerm(r, permDesignDelete), h.hasPerm(r, permDesignAdmin)
	d.CanDashGlobal = h.designAll(r, permDesignDashGlobal)
	slideImp, libImp := h.designImportRights(r)
	d.CanImport = slideImp || libImp

	list, err := h.docStore().List(r.Context(), h.db, document.Filter{Limit: designTreeLimit})
	if err != nil {
		componentLog("design").Error().Err(err).Msg("bibliothek laden")
	}
	d.More = len(list) == designTreeLimit
	counts := map[string]int{}
	var visible []*document.Document
	for _, doc := range list {
		if !h.designSees(r, doc) {
			continue
		}
		counts[doc.Kind]++
		visible = append(visible, doc)
	}
	migrated := h.docMigrated(r.Context(), visible)
	migrated[string(document.KindFormFill)] = h.formMigrated(r.Context(), visible)
	for _, p := range document.Profiles() {
		// Etiketten und Folien sind schon Dokumente (Übernahme aus label_templates und terminal_slides in design_migrate.go): gleiches Format
		if document.IsLabel(p.Kind) || p.Kind == document.KindSlide {
			migrated[string(p.Kind)] = counts[string(p.Kind)]
		}
	}
	d.HideOld = h.oldEditorsHidden(r.Context())
	d.Mig = h.designMigViewFor(r, d.Lang)
	for _, p := range document.Profiles() {
		href, label := designKindOld(string(p.Kind))
		d.Kinds = append(d.Kinds, designKindRow{Key: string(p.Kind), Label: tr(d.Lang, p.Label), Unit: p.Unit,
			Old: href, OldLabel: tr(d.Lang, label), Total: counts[string(p.Kind)], Migrated: migrated[string(p.Kind)], Active: p.EditorActive})
	}
	rowsByID := map[string]designDocRow{}
	for _, doc := range visible {
		row := h.designRow(r, d.Lang, doc, d.HideOld)
		rowsByID[doc.ID] = row
		if d.Kind != "" && doc.Kind != d.Kind {
			continue
		}
		d.Rows = append(d.Rows, row)
		if doc.ID == selID {
			c := row
			if c.Edit == "" {
				c.NewDraft = h.designDraftPossible(r, doc)
			}
			if !document.IsLabel(document.Kind(doc.Kind)) && doc.Kind != string(document.KindSlide) {
				c.Revisions = "/documents/" + doc.ID // Revisionen, Prüfen und Freigeben
			}
			if c.Revisions != "" { // freigegeben wird mit „Formulare freigeben“, nicht mit „Design: freigeben“
				c.CanRelease, _ = h.docCan(r, doc, dactRelease)
			}
			if d.NewFrame {
				c.Flow = h.designFlowFor(r, doc)
				c.Label = h.designLabelActions(r, document.Kind(doc.Kind), doc)
				d.Derive = h.designDeriveFor(r, doc)
				d.Derived = h.designDerivedFor(r, d.Lang, doc)
			}
			d.Sel = &c
		}
	}
	d.LabelSizes, d.Message, d.Error = allLabelSizes(), q.Get("msg"), q.Get("err")
	if d.NewFrame && d.Sel == nil && q.Get("neu") == "1" {
		n := &designNewDoc{Art: d.Kind}
		n.Kinds, n.Depts, n.CompanyOK, n.OK = h.docCreateChoices(r)
		d.NewDoc = n
	}
	if d.NewFrame && d.Sel == nil && d.NewDoc == nil {
		d.NewLabel = h.designLabelActions(r, document.Kind(d.Kind), nil)
	}
	sort.SliceStable(d.Rows, func(i, j int) bool { return d.Rows[i].Number < d.Rows[j].Number })
	d.CanRestore = h.designAll(r, permDesignEdit)
	if d.RestoreOpen = d.CanRestore && q.Get("wiederherstellen") == "1"; d.RestoreOpen {
		if d.Restore, err = h.designRestoreRows(r, d.Lang); err != nil {
			componentLog("design").Error().Err(err).Msg("fehlende vorlagen suchen")
			d.RestoreOpen, d.Error = false, tr(d.Lang, "Die mitgelieferten Vorlagen konnten nicht gelesen werden.")
		}
	}
	d.Manage = d.Mig != nil && (q.Get("verwalten") == "1" || q.Has("mig_ok") || q.Has("mig_skip") || q.Has("mig_flash") || q.Has("mig_err"))
	h.attachDesignFrame(r, &d.BaseData, &d, visible, rowsByID, selID)
	h.render(w, "design", d)
}

// designRow: die Zeile eines Dokuments (Zustand, Rechte, Adresse der Zeichenfläche und des alten Editors).
func (h *Handler) designRow(r *http.Request, lang string, doc *document.Document, hideOld bool) designDocRow {
	state, rev := document.StateReleased, doc.CurrentRev
	if doc.OpenRev > 0 {
		state, rev = doc.OpenState, doc.OpenRev
	}
	label, _ := docStateLabel(state)
	kl := doc.Kind
	if info, ok := document.Info(document.Kind(doc.Kind)); ok {
		kl = info.Label
	}
	dept := doc.DepartmentName
	if dept == "" {
		dept = "Alle Abteilungen"
	}
	oldHref, _ := designOldEditor(doc.Kind, doc.ID)
	if (document.IsFill(document.Kind(doc.Kind)) || document.DesignKind(document.Kind(doc.Kind)) != "") && formDraftRev(doc) > 0 {
		oldHref = "/documents/" + doc.ID + "/revisions/" + strconv.Itoa(formDraftRev(doc)) + "/edit?alt=1" // ohne ?alt=1 führt „Bearbeiten“ in den neuen Editor
	}
	if hideOld {
		oldHref = ""
	}
	row := designDocRow{ID: doc.ID, Number: doc.Number, Name: doc.Name, KindLabel: tr(lang, kl), Dept: tr(lang, dept),
		State: tr(lang, label), Old: oldHref, Rev: rev,
		CanEdit: h.designHas(r, permDesignEdit, doc), CanRelease: h.designHas(r, permDesignRelease, doc), CanDelete: h.designHas(r, permDesignDelete, doc)}
	if document.IsLabel(document.Kind(doc.Kind)) && row.CanEdit && h.canLabelDesign(r) && !h.labelEditorLegacy(r.Context()) {
		row.Edit = "/design/d/" + doc.ID + "/edit"
	}
	if doc.Kind == string(document.KindSlide) && row.CanEdit {
		row.Edit = "/design/d/" + doc.ID + "/edit" // Daten- und Textfolien leitet DesignSlideEdit zum Infobildschirm weiter
	}
	if document.IsFill(document.Kind(doc.Kind)) && row.CanEdit && formDraftRev(doc) > 0 && !h.formEditorLegacy(r.Context()) && h.formEditHref(r, doc) == "/design/d/"+doc.ID+"/edit" {
		row.Edit = "/design/d/" + doc.ID + "/edit" // nur mit offenem Entwurf; sonst legt man auf der Seite des Dokuments eine Revision an
	}
	if document.DesignKind(document.Kind(doc.Kind)) != "" && row.CanEdit && formDraftRev(doc) > 0 && !h.docEditorLegacyFor(r.Context(), doc.Kind) && h.docEditHref(r, doc) == "/design/d/"+doc.ID+"/edit" {
		row.Edit = "/design/d/" + doc.ID + "/edit" // Protokolle, Scheine, Plan, Mail: nur mit offenem Entwurf
	}
	return row
}

// designVisibleDocs: die Dokumente, die die Person im Arbeitsplatz sieht (für den Baum der Zeichenflächen).
func (h *Handler) designVisibleDocs(r *http.Request) []*document.Document {
	list, err := h.docStore().List(r.Context(), h.db, document.Filter{Limit: designTreeLimit})
	if err != nil {
		componentLog("design").Error().Err(err).Msg("bibliothek laden")
	}
	var visible []*document.Document
	for _, doc := range list {
		if h.designSees(r, doc) {
			visible = append(visible, doc)
		}
	}
	return visible
}

// attachDesignEditFrame: der Baum bleibt auch in der Zeichenfläche stehen; das Gestaltungswerkzeug sitzt in der Mitte, seine Leisten im
// Menüband (design_ribbon.go). Im klassischen Rahmen bleibt alles im Inhalt. kind: Dokumentart des Dokuments.
func (h *Handler) attachDesignEditFrame(r *http.Request, b *BaseData, page string, doc *document.Document, kind designEditKind) {
	if b == nil || !b.NewFrame || doc == nil {
		return
	}
	visible := h.designVisibleDocs(r)
	hideOld := h.oldEditorsHidden(r.Context())
	rows := map[string]designDocRow{}
	for _, x := range visible {
		rows[x.ID] = h.designRow(r, b.Lang, x, hideOld)
	}
	own := h.designRow(r, b.Lang, doc, hideOld)
	own.Flow = h.designFlowFor(r, doc)
	f := &areaFrame{Key: page, Acts: designEditActs(b, kind, own)}
	if areaTreeWanted(r, b) {
		v := buildDesignTree(b.Lang, visible, doc.Kind, doc.ID, rows)
		areaTreeHead(&v, "design", "/design", tr(b.Lang, "Bibliothek"), tr(b.Lang, "Alle Dokumentarten"), "ti-palette", designLink("", ""), "detail")
		v.BackURL = designLink(doc.Kind, "")
		f.Tree = &v
	}
	attachAreaFrame(b, f)
}

// attachDesignFrame: Baum und Menüband (nur neuer Rahmen; der klassische Rahmen zeigt dieselbe Seite ohne Baum).
func (h *Handler) attachDesignFrame(r *http.Request, b *BaseData, d *designPageData, docs []*document.Document, rows map[string]designDocRow, sel string) {
	if b == nil || !b.NewFrame {
		return
	}
	f := &areaFrame{Key: "design", Acts: designPageActs(b, d, sel != "")}
	if areaTreeWanted(r, b) {
		view := "list"
		if sel != "" || d.NewDoc != nil {
			view = "detail"
		} else if d.Kind == "" {
			view = "tree"
		}
		v := buildDesignTree(b.Lang, docs, d.Kind, sel, rows)
		areaTreeHead(&v, "design", "/design", tr(b.Lang, "Bibliothek"), tr(b.Lang, "Alle Dokumentarten"), "ti-palette", designLink("", ""), view)
		v.BackURL = designLink(d.Kind, "")
		f.Tree = &v
	}
	attachAreaFrame(b, f)
}

// buildDesignTree: Dokumentart → Dokument (nur Arten mit sichtbaren Dokumenten; die Zähler stehen im Arbeitsplatz). Ein Eintrag
// öffnet die Übersicht des Dokuments (0.82.415), die Zeichenfläche erst der Stift; „Alter Editor“ sitzt am Eintrag (solange die alten Editoren nicht ausgeblendet sind).
func buildDesignTree(lang string, docs []*document.Document, kind, sel string, rows map[string]designDocRow) treeView {
	byKind := map[string][]*document.Document{}
	for _, doc := range docs {
		byKind[doc.Kind] = append(byKind[doc.Kind], doc)
	}
	var groups []areaGroup
	for _, p := range document.Profiles() {
		list := byKind[string(p.Kind)]
		if len(list) == 0 {
			continue
		}
		g := areaGroup{ID: "k:" + string(p.Kind), Name: tr(lang, p.Label), Icon: "ti-palette", URL: designLink(string(p.Kind), "")}
		for _, doc := range list {
			l := treeLeaf{ID: doc.ID, Title: doc.Number + " " + doc.Name, URL: designLink(string(p.Kind), doc.ID), Icon: "ti-file", IconTone: "muted", Active: doc.ID == sel}
			if row, ok := rows[doc.ID]; ok { // der Klick öffnet immer die Übersicht; bearbeitet wird über den Stift
				if row.Old != "" {
					l.Alt, l.AltTitle = row.Old, tr(lang, "Alter Editor")
				}
			}
			if doc.OpenRev > 0 {
				lab, _ := docStateLabel(doc.OpenState)
				l.StatusLabel, l.StatusTone = tr(lang, lab), "accent"
			}
			g.Leaves = append(g.Leaves, l)
		}
		groups = append(groups, g)
	}
	selNode := ""
	if kind != "" {
		selNode = "k:" + kind
	}
	return buildAreaTree(areaTreeInput{Groups: groups, SelNode: selNode, SelLeaf: sel, LeafLimit: 200})
}

// designPageActs: Menüband des Arbeitsplatzes. Tasten ohne Recht sind grau mit Grund (Seitenaufbau Baum + Detail).
func designPageActs(b *BaseData, d *designPageData, detail bool) pageActs {
	l := func(s string) string { return tr(b.Lang, s) }
	acts := pageActs{Std: defaultStd(b, tplBaum)}
	if b.navCan == nil || b.navCan(permFormsCreate) {
		acts.Std.Item[stdNew] = stdItem{Label: l("Neues Dokument"), Href: "/design?neu=1", Tip: l("Protokoll, Schein, Formular, Plan oder Mail anlegen")}
	} else {
		acts.Std.Item[stdNew] = stdItem{Label: l("Neues Dokument"), Why: permWhy(b.Lang, l("Formulare erstellen"), false, nil)}
	}
	acts.Std.Item[stdSave] = stdItem{Why: l("Gestaltet und gespeichert wird im Editor der Dokumentart.")}
	acts.Std.Item[stdCancel] = stdItem{Why: l("Gestaltet und gespeichert wird im Editor der Dokumentart.")}
	check := ribbonItem{Key: "design-check", Label: l("Prüfseite"), Icon: "ti-ruler-2", Href: "/design/check", Tip: l("Der Kern des Designers mit einem Beispieldokument")}
	forms := ribbonItem{Key: "design-forms", Label: l("Formulare"), Icon: "ti-forms", Href: "/documents", Tip: l("Alter Editor: Protokolle, Scheine, Mails, Formulare")}
	if !needs(permFormsView, permFormsCreate)(b) {
		forms = areaGate(b.Lang, ribbonItem{Key: "design-forms", Label: l("Formulare"), Icon: "ti-forms"}, workAct{Why: permWhy(b.Lang, l("Formulare lesen und verwenden"), false, nil)})
	}
	labels := ribbonItem{Key: "design-labels", Label: l("Etiketten"), Icon: "ti-layout-board-split", Href: "/labels/designer", Tip: l("Vorlagen verwalten")}
	if !(b.navCan == nil || b.labelDesign) {
		labels = areaGate(b.Lang, ribbonItem{Key: "design-labels", Label: l("Etiketten"), Icon: "ti-layout-board-split"}, workAct{Why: permWhy(b.Lang, l("Etiketten gestalten"), false, nil)})
	}
	slides := ribbonItem{Key: "design-slides", Label: l("Infobildschirm"), Icon: "ti-slideshow", Href: "/terminal-slides", Tip: l("Folien verwalten")}
	if !(b.navCan == nil || b.slidesAll) {
		slides = areaGate(b.Lang, ribbonItem{Key: "design-slides", Label: l("Infobildschirm"), Icon: "ti-slideshow"}, workAct{Why: permWhy(b.Lang, l("Folien des Infobildschirms gestalten"), false, nil)})
	}
	acts.Band = []ribbonGroup{{Label: l("Design"), Items: []ribbonItem{check}}}
	acts.Band = append(acts.Band, ribbonGroup{Label: l("Firmenweiter Kopf und Fuß"), Items: []ribbonItem{
		{Key: "design-letterhead-a4", Label: l("Hochformat"), Icon: "ti-file", Href: "/design?art=" + string(document.KindLetterheadPortrait), Tip: l("Kopf und Fuß für alle Ausdrucke im Hochformat")},
		{Key: "design-letterhead-quer", Label: l("Querformat"), Icon: "ti-file-text", Href: "/design?art=" + string(document.KindLetterheadLandscape), Tip: l("Kopf und Fuß für Ausdrucke im Querformat, zum Beispiel den Schichtplan")},
	}})
	if d != nil && d.Sel != nil { // das gewählte Dokument: Stift „Bearbeiten“ (Zeichenfläche, nur mit Recht) oder bisheriger Editor
		var doc []ribbonItem
		if d.Sel.Edit != "" {
			doc = append(doc, ribbonItem{Key: "design-open", Label: l("Bearbeiten"), Icon: "ti-edit", Href: d.Sel.Edit, Primary: true})
		} else if d.Sel.NewDraft {
			doc = append(doc, ribbonItem{Key: "design-open", Label: l("Bearbeiten"), Icon: "ti-edit", Post: "/design/d/" + d.Sel.ID + "/draft", Primary: true,
				Tip: l("Legt eine neue Revision an und öffnet sie im Designer")})
		}
		if d.Derive != nil {
			doc = append(doc, ribbonItem{Key: "design-derive", Label: l("Ableiten"), Icon: "ti-git-fork", Href: "#dw-derive",
				Tip: l("Eigene Fassung dieser Firmenvorlage für eine Abteilung oder für dich")})
		}
		if d.Derived != nil && d.Derived.Check {
			doc = append(doc, ribbonItem{Key: "design-base-check", Label: l("Erneut prüfen"), Icon: "ti-refresh", Post: "/documents/" + d.Sel.ID + "/base-check?back=design"})
		}
		if d.Sel.Old != "" {
			doc = append(doc, ribbonItem{Key: "design-old", Label: l("Alter Editor"), Icon: "ti-table", Href: d.Sel.Old, Tip: l("Dieses Dokument im bisherigen Editor öffnen")})
		}
		if len(doc) > 0 {
			acts.Band = append(acts.Band, ribbonGroup{Label: l("Dokument"), Items: doc})
		}
		if d.Sel.Revisions != "" {
			acts.Band = append(acts.Band, ribbonGroup{Label: l("Freigabe"), Items: designFlowItems(b, d.Sel)})
		}
	}
	imp := ribbonItem{Key: "design-import", Label: l("Import"), Icon: "ti-file-import", Href: "/design/import", Tip: l("Folien, Bausteine, Formatvorlagen und Schriften aus einer Datei übernehmen")}
	if d == nil || !d.CanImport {
		imp = areaGate(b.Lang, ribbonItem{Key: "design-import", Label: l("Import"), Icon: "ti-file-import"}, workAct{Why: permWhy(b.Lang, l("Design: gestalten und speichern"), true, nil)})
	}
	restore := ribbonItem{Key: "design-restore", Label: l("Mitgelieferte Vorlagen wiederherstellen"), Icon: "ti-restore", Href: "/design?wiederherstellen=1#dw-restore",
		Tip: l("Gelöschte Vorlagen, die mit dem PDH kommen, wieder anlegen"), On: d != nil && d.RestoreOpen}
	if d == nil || !d.CanRestore {
		restore = areaGate(b.Lang, ribbonItem{Key: "design-restore", Label: l("Mitgelieferte Vorlagen wiederherstellen"), Icon: "ti-restore"}, workAct{Why: permWhy(b.Lang, l("Design: gestalten und speichern"), true, nil)})
	}
	acts.Band = append(acts.Band, ribbonGroup{Label: l("Austausch"), Items: []ribbonItem{imp, restore}})
	if d != nil && d.Mig != nil { // Bestandsübernahme und Schalter „Alte Editoren ausblenden“ (Karte in der Mitte)
		acts.Band = append(acts.Band, ribbonGroup{Label: l("Verwaltung"), Items: []ribbonItem{{Key: "design-manage", Label: l("Alte Vorlagen übernehmen"), Icon: "ti-arrow-merge",
			Href: "/design?verwalten=1#migrate", On: d.Manage, Tip: l("Bestehende Vorlagen ins neue Format übernehmen und die alten Editoren ausblenden")}}})
	}
	acts.Band = append(acts.Band, ribbonGroup{Label: l("Alte Editoren"), Items: []ribbonItem{forms, labels, slides}})
	return acts
}

// designFlowItems: die Tasten der Gruppe „Freigabe“. Freigeben und Zurückgeben lösen das Formular in der Mitte aus (es trägt
// Stand und Rückfrage bzw. den Grund; ohne Grund springt der Browser ins leere Feld); ohne Recht sind sie grau mit Grund.
func designFlowItems(b *BaseData, sel *designDocRow) []ribbonItem {
	l := func(s string) string { return tr(b.Lang, s) }
	var out []ribbonItem
	if f := sel.Flow; f != nil {
		post := "/documents/" + sel.ID + "/revisions/" + strconv.Itoa(f.Rev) + "/"
		item := func(can bool, it ribbonItem, why string) {
			if !can {
				it = ribbonItem{Key: it.Key, Label: it.Label, Icon: it.Icon, Why: why}
			}
			out = append(out, it)
		}
		switch f.State {
		case document.StateDraft:
			item(f.CanSubmit, ribbonItem{Key: "design-submit", Label: l("Zur Prüfung"), Icon: "ti-send", Post: post + "submit?back=design"}, f.Why)
			item(f.CanDirect, ribbonItem{Key: "design-release", Label: l("Freigeben"), Icon: "ti-check", Action: "form-submit", Arg: "dw-release",
				Tip: l("Reicht den gespeicherten Entwurf ein und gibt ihn gleich frei")}, f.WhyDirect)
			if f.Rev > 1 {
				item(f.CanDelete, ribbonItem{Key: "design-delete-draft", Label: l("Entwurf löschen"), Icon: "ti-trash", Post: post + "delete?back=design",
					Confirm: l("Diesen Entwurf wirklich löschen?")}, f.Why)
			} else if f.Delete != nil {
				out = append(out, *f.Delete)
			}
		case document.StateReview:
			item(f.CanRelease, ribbonItem{Key: "design-release", Label: l("Freigeben"), Icon: "ti-check", Action: "form-submit", Arg: "dw-release"}, f.Why)
			item(f.CanReturn, ribbonItem{Key: "design-return", Label: l("Zurückgeben"), Icon: "ti-arrow-back-up", Action: "form-submit", Arg: "dw-return",
				Tip: l("Zuerst in der Mitte den Grund eintragen")}, f.Why)
		}
	}
	return append(out, ribbonItem{Key: "design-revisions", Label: l("Revisionen"), Icon: "ti-versions", Href: sel.Revisions, Tip: l("Revisionen, Prüfen und Freigeben")})
}

// designSample: das Beispieldokument der Prüfseite – eine Folie mit Text (Absätze, Farben, Schrift), Kasten und Linie. Es
// liegt nur im Programm; die Prüfseite legt nichts in der Datenbank an.
func designSample() (document.Definition, document.ScreenDoc) {
	def := document.DesignSample()
	vars := map[string]string{"company_line": "Beispiel GmbH", "today": "22.12.2026", "date": "22.12.2026", "title": "Prüfseite", "doc_name": "Beispieldokument"}
	return def, document.RenderScreen(def, vars)
}

type designCheckData struct {
	BaseData
	Profile                          document.Profile
	DefJSON, ScreenJSON, ProfileJSON string
	Problems                         []string
	CanEdit                          bool
}

// DesignCheck: GET /design/check – Prüfseite des Kerns mit dem Beispieldokument.
func (h *Handler) DesignCheck(w http.ResponseWriter, r *http.Request) {
	if !h.hasPerm(r, permDesignView) {
		http.Error(w, tr(h.requestLang(r), msgDesignNeedView), http.StatusForbidden)
		return
	}
	d := designCheckData{BaseData: h.baseData(r, designCheckPage, "Design: Prüfseite", "Design")}
	def, screen := designSample()
	d.Profile, _ = document.ProfileFor(document.KindSlide)
	for _, p := range document.Validate(document.KindSlide, def) {
		d.Problems = append(d.Problems, p.Error())
	}
	db, _ := json.Marshal(def)
	sb, _ := json.Marshal(screen)
	pb, _ := json.Marshal(struct {
		Kind     string   `json:"kind"`
		Unit     string   `json:"unit"`
		Elements []string `json:"elements"`
		Props    []string `json:"props"`
		Rotation []int    `json:"rotation"`
	}{string(d.Profile.Kind), d.Profile.Unit, d.Profile.Elements, d.Profile.Props, d.Profile.Rotation})
	d.DefJSON, d.ScreenJSON, d.ProfileJSON = string(db), string(sb), string(pb)
	d.CanEdit = h.hasPerm(r, permDesignEdit)
	h.attachDesignCheckFrame(r, &d.BaseData)
	h.render(w, "design_check", d)
}

// attachDesignCheckFrame: Menüband der Prüfseite (kein Baum).
func (h *Handler) attachDesignCheckFrame(r *http.Request, b *BaseData) {
	if b == nil || !b.NewFrame {
		return
	}
	l := func(s string) string { return tr(b.Lang, s) }
	acts := pageActs{Std: defaultStd(b, tplDetail)}
	acts.Std.Item[stdNew] = stdItem{Why: l("Die Prüfseite legt nichts an.")}
	acts.Std.Item[stdSave] = stdItem{Why: l("Die Prüfseite speichert nichts.")}
	acts.Std.Item[stdCancel] = stdItem{Why: l("Die Prüfseite speichert nichts.")}
	acts.Band = []ribbonGroup{{Label: l("Design"), Items: []ribbonItem{{Key: "design-back", Label: l("Arbeitsplatz"), Icon: "ti-palette", Href: "/design"}}}}
	attachAreaFrame(b, &areaFrame{Key: designCheckPage, Acts: acts})
}
