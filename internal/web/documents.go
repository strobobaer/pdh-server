package web

// Formulare und Dokumente (Dokumenten-Designer D1a): Liste, Anlegen, Dokumentseite mit
// Revisionen und Freigabe (Entwurf → Prüfung → freigegeben), Einstellungen (Nummernkreis).
// Den Inhalt der Revisionen bearbeitet ab D2 der Designer; hier entstehen, laufen und
// archivieren sie. Rechte: forms_rights.go.

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/modules/document"
)

func (h *Handler) docStore() document.Store { return document.Store{DB: h.db} }

func docActor(r *http.Request) document.Actor {
	return document.Actor{ID: getUser(r).ID, Name: userFullName(r)}
}

type docRow struct {
	ID, Number, Name, KindLabel, ScopeLabel, Dept, StateLabel, StateClass string
	Rev                                                                   int
	Binding, Default, Review                                              bool
	BaseNumber                                                            string
}

type docListData struct {
	BaseData
	Rows                     []docRow
	Kinds                    []docKindOpt
	KindsFilter              []docKindOpt // Filter: auch die Art Folie
	CreateKinds              []docKindOpt // ohne Etikettenarten: die entstehen nur im Etiketten-Designer
	Kind, Scope, State, Q    string
	Msg, Err                 string
	CanCreate, CanSettings   bool
	Depts                    []protoOption
	More                     bool
	NumberPattern            string
	CompanyOK, DepartmentsOK bool
}

type docKindOpt struct{ Key, Label string }

type docRevRow struct {
	Rev                           int
	State, StateLabel, StateClass string
	Note, Return                  string
	By, At                        string
	Fingerprint                   string
	Self                          bool
	CanSubmit, CanReturn          bool
	CanReview, CanRelease         bool
	CanDelete, CanEdit            bool
	WhyRelease                    string
	Open                          bool
	Fields, Pages, Objects        int
}

type docDetailData struct {
	BaseData
	ID, Number, Name, KindLabel, ScopeLabel, Dept string
	Binding, Default                              bool
	Revs                                          []docRevRow
	CanNew, CanDelete                             bool
	HasOpen, IsLabel                              bool // IsLabel: Vorschau und Bearbeiten nur im Etiketten-Designer
	Uses                                          int
	Msg, Err                                      string
	Pending                                       *docPending // Revision in Prüfung: Hinweis über der Tabelle

	// Vererbung (D3)
	Company, Derived, Standalone bool
	BaseID, BaseNumber           string
	Override, BaseReview         bool
	BaseReviewNote               string
	CanPublish, CanDerive        bool
	CanDefault, CanExceptReq     bool
	CanExceptDecide              bool
	LockedTokens, OpenTokens     []string
	DerivedList                  []docDerivedRow
	Depts                        []protoOption
	TokenOpts                    []docTokenOpt
	Exceptions                   []docExcRow
}

// docPending: die Revision, die auf Freigabe wartet. Why: warum die Person sie nicht freigeben kann (übersetzt).
type docPending struct {
	Rev, Current int
	Why          string
	Settings     bool // die Person darf das Vier-Augen-Prinzip umstellen, und nur daran liegt es
}

type docSettingsData struct {
	BaseData
	Pattern, Example, Msg, Err string
	Fallback, FallbackLabels   bool
	FallbackLabelEditor        bool
	FallbackFormEditor         bool
	FallbackDocEditor          bool
	FallbackSlides             bool
	FallbackSpecial            bool
	FillEnabled                bool
	FormFallbacks              []formFallbackOpt // Rückfall je Scheinart (D8)
	CanSlides                  bool
	FourEyes                   bool   // Vier-Augen-Prinzip bei der Freigabe
	FourEyesLast               string // letzte Änderung daran
}

func docStateLabel(s string) (label, class string) {
	switch s {
	case document.StateDraft:
		return "Entwurf", "badge-warn"
	case document.StateReview:
		return "In Prüfung", "badge-info"
	case document.StateReleased:
		return "Freigegeben", "badge-ok"
	}
	return "Ersetzt", "badge-muted"
}

func docScopeLabel(s string) string {
	switch s {
	case document.ScopeBuiltin:
		return "Mitgeliefert"
	case document.ScopeCompany:
		return "Firma"
	case document.ScopeDepartment:
		return "Abteilung"
	}
	return "Persönlich"
}

func (h *Handler) docBase(r *http.Request, title string) BaseData {
	return h.baseData(r, "documents", title, title)
}

func (h *Handler) docMsg(r *http.Request, err error) string {
	var limit document.LimitError
	switch {
	case errors.As(err, &limit):
		return limit.Text
	case errors.Is(err, document.ErrFirstRevision):
		return "Die erste Revision lässt sich nur mit dem ganzen Dokument löschen."
	case errors.Is(err, document.ErrNotFound):
		return "Das Dokument gibt es nicht."
	case errors.Is(err, document.ErrOpenRevision):
		return "Es gibt schon eine Revision in Arbeit."
	case errors.Is(err, document.ErrNotDraft):
		return "Die Revision ist kein Entwurf mehr. Bitte neu laden."
	case errors.Is(err, document.ErrNotReview):
		return "Die Revision ist nicht mehr in Prüfung. Bitte neu laden."
	case errors.Is(err, document.ErrNoteNeeded):
		return "Bitte einen Änderungsvermerk eintragen."
	case errors.Is(err, document.ErrStale):
		return "Der Entwurf wurde inzwischen geändert. Bitte neu laden."
	case errors.Is(err, document.ErrNotBase):
		return "Abgeleitet wird nur von einer freigegebenen Firmenvorlage."
	case errors.Is(err, document.ErrBadScope):
		return "Eine Ableitung gilt für eine Abteilung oder eine Person."
	case errors.Is(err, document.ErrCompanyOnly):
		return "Schichtplan-PDF und Mailtexte gibt es nur für die ganze Firma, nicht für eine Abteilung."
	case errors.Is(err, document.ErrBadException):
		return "Der Ausnahmeantrag ist nicht zulässig: Teile, Begründung und Dauer (1 bis 365 Tage) prüfen."
	case errors.Is(err, document.ErrExceptionOpen):
		return "Es gibt schon drei offene Anträge. Bitte erst deren Entscheidung abwarten."
	}
	if le, ok := isLockedErr(err); ok {
		return docLockedText(h.requestLang(r), le)
	}
	return h.errText(r, err)
}

// DocumentList: GET /documents
func (h *Handler) DocumentList(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	d := docListData{BaseData: h.docBase(r, "Formulare"),
		Kind: q.Get("art"), Scope: q.Get("bereich"), State: q.Get("stand"), Q: q.Get("q")}
	d.Msg = map[string]string{"created": "Dokument angelegt.", "deleted": "Dokument gelöscht."}[q.Get("ok")]
	d.Msg = tr(d.Lang, d.Msg)
	if !h.formsAny(r, permFormsView) {
		http.Error(w, "Dir fehlt das Recht „Formulare lesen und verwenden“.", http.StatusForbidden)
		return
	}
	d.CanSettings = h.formsAll(r, permFormsAdmin)
	d.CreateKinds, d.Depts, d.CompanyOK, d.CanCreate = h.docCreateChoices(r)
	for _, k := range document.Kinds() {
		if info, ok := document.Info(k); ok {
			d.Kinds = append(d.Kinds, docKindOpt{Key: string(k), Label: tr(d.Lang, info.Label)})
		}
	}
	d.KindsFilter = append(append([]docKindOpt(nil), d.Kinds...), docKindOpt{Key: string(document.KindSlide), Label: tr(d.Lang, "Folie")})
	slidesOK := h.formsAll(r, permFormsSlides) && d.Kind == string(document.KindSlide)
	f := document.Filter{Kind: d.Kind, Scope: d.Scope, State: d.State, Limit: 500, NoSlides: !slidesOK}
	list, err := h.docStore().List(r.Context(), h.db, f)
	if err != nil {
		d.Err = h.docMsg(r, err)
	}
	for _, doc := range list {
		if (doc.Kind != string(document.KindSlide) && !h.formsHas(r, permFormsView, doc)) || (d.Q != "" && !strings.Contains(strings.ToLower(doc.Name+" "+doc.Number), strings.ToLower(d.Q))) {
			continue
		}
		state := document.StateReleased
		rev := doc.CurrentRev
		if doc.OpenRev > 0 {
			state, rev = doc.OpenState, doc.OpenRev
		}
		label, class := docStateLabel(state)
		kl := doc.Kind
		if info, ok := document.Info(document.Kind(doc.Kind)); ok {
			kl = info.Label
		}
		dept := doc.DepartmentName
		if dept == "" {
			dept = "Alle Abteilungen"
		}
		d.Rows = append(d.Rows, docRow{ID: doc.ID, Number: doc.Number, Name: doc.Name, KindLabel: tr(d.Lang, kl),
			ScopeLabel: tr(d.Lang, docScopeLabel(doc.Scope)), Dept: tr(d.Lang, dept),
			StateLabel: tr(d.Lang, label), StateClass: class, Rev: rev,
			Binding: doc.Binding, Default: doc.IsDefault, Review: doc.BaseReview, BaseNumber: doc.BaseNumber})
	}
	d.More = len(list) == 500
	h.render(w, "documents", d)
}

// docCreateChoices: was „Neues Dokument“ zur Wahl stellt (Liste „Formulare“ und Design-Arbeitsplatz). Etiketten, Folien
// und der Firmenkopf entstehen auf ihren eigenen Wegen; ok: die Person darf überhaupt anlegen.
func (h *Handler) docCreateChoices(r *http.Request) (kinds []docKindOpt, depts []protoOption, companyOK, ok bool) {
	lang := h.requestLang(r)
	companyOK = h.formsAll(r, permFormsCreate)
	ok = companyOK || h.hasPerm(r, permFormsCreate)
	for _, k := range document.Kinds() {
		if info, found := document.Info(k); found && !document.IsLabel(k) && !document.IsLetterhead(k) && (!document.IsFill(k) || h.fillEnabled(r.Context())) {
			kinds = append(kinds, docKindOpt{Key: string(k), Label: tr(lang, info.Label)})
		}
	}
	for _, dep := range h.loadDepartments(r.Context()) {
		depts = append(depts, protoOption{ID: dep.ID, Name: dep.Indent() + dep.Name})
	}
	return kinds, depts, companyOK, ok
}

// DocumentCreate: POST /documents. Mit back=design (Design-Arbeitsplatz) kehren Ablehnungen mit Meldung dorthin zurück, und
// nach dem Anlegen geht es auf die Zeichenfläche bzw. zur Übersicht des Dokuments.
func (h *Handler) DocumentCreate(w http.ResponseWriter, r *http.Request) {
	fromDesign := r.FormValue("back") == "design"
	fail := func(status int, msg string) {
		if fromDesign {
			http.Redirect(w, r, "/design?"+url.Values{"neu": {"1"}, "err": {tr(h.requestLang(r), msg)}}.Encode(), http.StatusSeeOther)
			return
		}
		http.Error(w, tr(h.requestLang(r), msg), status)
	}
	if h.protoStandIn(r) {
		if fromDesign {
			fail(http.StatusForbidden, msgProtoStandIn)
			return
		}
		http.Redirect(w, r, "/documents?err=standin", http.StatusSeeOther)
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	kind := document.Kind(r.FormValue("art"))
	scope := r.FormValue("bereich")
	dept := r.FormValue("abteilung")
	if kind == document.KindSlide {
		fail(http.StatusBadRequest, "Folien legst du im Infobildschirm an.")
		return
	}
	info, ok := document.Info(kind)
	if document.IsLetterhead(kind) {
		fail(http.StatusBadRequest, msgLetterheadOnce)
		return
	}
	if ok && document.IsLabel(kind) {
		fail(http.StatusBadRequest, msgLabelDesigner)
		return
	}
	if !ok || name == "" || len([]rune(name)) > 120 || (scope != document.ScopeCompany && scope != document.ScopeDepartment) {
		fail(http.StatusBadRequest, "Bitte Name, Art und Geltungsbereich angeben.")
		return
	}
	if scope == document.ScopeDepartment && document.IsSpecial(kind) {
		// Schichtplan-PDF und Mailtexte gelten für die ganze Firma; es gibt keine Abteilungsfassung.
		fail(http.StatusBadRequest, "Schichtplan-PDF und Mailtexte gibt es nur für die ganze Firma, nicht für eine Abteilung.")
		return
	}
	doc := &document.Document{Kind: string(kind), Name: name, Scope: scope, OwnerID: getUser(r).ID, Binding: info.ArchiveRequired && scope == document.ScopeCompany}
	if scope == document.ScopeDepartment {
		if !isUUIDString(dept) || !h.hasPermIn(r, permFormsCreate, []string{dept}) {
			fail(http.StatusForbidden, "Dir fehlt das Recht „Formulare erstellen“ in dieser Abteilung.")
			return
		}
		doc.DepartmentID = dept
	} else if !h.formsAll(r, permFormsCreate) {
		fail(http.StatusForbidden, "Firmendokumente braucht es das Recht „Formulare erstellen“ in allen Abteilungen.")
		return
	}
	def := document.Definition{Format: document.A4Portrait, Pages: []document.Page{{}}}
	if sd, ok := document.StartDefinition(kind); ok {
		def = sd // mit der mitgelieferten Fassung, sonst ließe sich die Vorlage nicht bearbeiten
	}
	tx, err := h.db.Begin(r.Context())
	if err != nil {
		fail(http.StatusInternalServerError, h.docMsg(r, err))
		return
	}
	defer tx.Rollback(r.Context())
	if err := h.docStore().Create(r.Context(), tx, doc, def, docActor(r)); err != nil {
		fail(http.StatusConflict, h.docMsg(r, err))
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		fail(http.StatusInternalServerError, h.docMsg(r, err))
		return
	}
	if !fromDesign {
		http.Redirect(w, r, "/documents/"+doc.ID+"?ok=created", http.StatusSeeOther)
		return
	}
	if fresh, err := h.docStore().Get(r.Context(), h.db, doc.ID); err == nil {
		if edit := h.designRow(r, h.requestLang(r), fresh, true).Edit; edit != "" {
			http.Redirect(w, r, edit, http.StatusSeeOther)
			return
		}
	}
	http.Redirect(w, r, designLink(doc.Kind, doc.ID)+"&"+url.Values{"msg": {tr(h.requestLang(r), docOKText["created"])}}.Encode(), http.StatusSeeOther)
}

func (h *Handler) docLoad(r *http.Request) (*document.Document, error) {
	id := chi.URLParam(r, "id")
	if !isUUIDString(id) {
		return nil, document.ErrNotFound
	}
	doc, err := h.docStore().Get(r.Context(), h.db, id)
	if err != nil {
		return nil, err
	}
	if doc.Kind == string(document.KindSlide) {
		// Folien-Dokumente: nur mit dem Recht „Folien gestalten“ (docCan), nicht mit forms.view
		if ok, _ := h.docCan(r, doc, dactView); !ok {
			return nil, document.ErrNotFound
		}
		return doc, nil
	}
	if !h.formsHas(r, permFormsView, doc) {
		return nil, document.ErrNotFound
	}
	return doc, nil
}

// DocumentDetail: GET /documents/{id}
func (h *Handler) DocumentDetail(w http.ResponseWriter, r *http.Request) {
	doc, err := h.docLoad(r)
	if err != nil {
		http.Error(w, h.docMsg(r, err), http.StatusNotFound)
		return
	}
	h.documentDetail(w, r, doc, "")
}

func (h *Handler) documentDetail(w http.ResponseWriter, r *http.Request, doc *document.Document, errMsg string) {
	ctx := r.Context()
	d := docDetailData{BaseData: h.docBase(r, doc.Number+" "+doc.Name), ID: doc.ID, Number: doc.Number, Name: doc.Name,
		ScopeLabel: tr(h.requestLang(r), docScopeLabel(doc.Scope)), Dept: doc.DepartmentName, Binding: doc.Binding, Default: doc.IsDefault, Err: errMsg,
		IsLabel: document.IsLabel(document.Kind(doc.Kind))}
	if info, ok := document.Info(document.Kind(doc.Kind)); ok {
		d.KindLabel = tr(d.Lang, info.Label)
	}
	if d.Dept == "" {
		d.Dept = tr(d.Lang, "Alle Abteilungen")
	}
	okCode := r.URL.Query().Get("ok")
	d.Msg = tr(d.Lang, docOKText[okCode])
	if okCode == "published" || okCode == "default" { // beides gibt keine Revision frei
		d.Msg += docValidText(d.Lang, doc)
	}
	revs, err := h.docStore().Revisions(ctx, h.db, doc.ID)
	if err != nil {
		d.Err = h.docMsg(r, err)
	}
	d.CanNew, _ = h.docCan(r, doc, dactEdit)
	d.CanDelete, _ = h.docCan(r, doc, dactDelete)
	for _, rev := range revs {
		if rev.State == document.StateDraft || rev.State == document.StateReview {
			d.HasOpen = true
		}
	}
	d.CanNew = d.CanNew && !d.HasOpen
	for i := len(revs) - 1; i >= 0; i-- {
		rev := revs[i]
		label, class := docStateLabel(rev.State)
		by, at := rev.CreatedName, rev.CreatedAt
		switch {
		case rev.ReleasedAt != nil:
			by, at = rev.ReleasedName, *rev.ReleasedAt
		case rev.SubmittedAt != nil:
			by, at = rev.SubmittedName, *rev.SubmittedAt
		case rev.EditedAt != nil:
			by, at = rev.EditedName, *rev.EditedAt
		}
		row := docRevRow{Rev: rev.Rev, State: rev.State, StateLabel: tr(d.Lang, label), StateClass: class, Note: rev.ChangeNote,
			Return: rev.ReturnNote, By: by, At: at.In(time.Local).Format("02.01.2006 15:04"), Fingerprint: rev.Fingerprint, Self: rev.SelfReleased,
			Open: rev.State == document.StateDraft || rev.State == document.StateReview, Pages: len(rev.Def.Pages)}
		for _, p := range rev.Def.Pages {
			row.Objects += len(p.Body)
		}
		f := h.docRevFlags(r, doc, rev)
		row.CanEdit, row.CanSubmit, row.CanDelete, row.CanReturn, row.CanRelease = f.CanEdit, f.CanSubmit, f.CanDelete, f.CanReturn, f.CanRelease
		if f.WhyRelease != "" {
			row.WhyRelease = tr(d.Lang, f.WhyRelease)
		}
		if rev.State == document.StateReview {
			d.Pending = &docPending{Rev: rev.Rev, Current: doc.CurrentRev, Why: row.WhyRelease, Settings: h.fourEyesLink(r, f.WhyRelease)}
		}
		d.Revs = append(d.Revs, row)
	}
	var n int
	if err := h.db.QueryRow(ctx, `SELECT count(*) FROM document_uses WHERE document_id = $1::uuid`, doc.ID).Scan(&n); err == nil {
		d.Uses = n
	}
	h.docInheritDetail(r, doc, &d)
	if d.NewFrame { // im klassischen Rahmen steht „Löschen“ im Kopf der Seite
		d.DocBand = []ribbonItem{h.docDeleteItem(r, doc, "")}
		d.Ribbon = ribbonFor(&d.BaseData)
	}
	h.render(w, "document_detail", d)
}

const msgDocDeleteUsed = "Dieses Dokument kann nicht gelöscht werden, weil es freigegeben war oder verwendet wurde."

// docDeleteItem: „Dokument löschen“ im Menüband (Dokumentseite und Design-Arbeitsplatz, back = "?back=design"); sonst grau mit Grund.
func (h *Handler) docDeleteItem(r *http.Request, doc *document.Document, back string) ribbonItem {
	lang := h.requestLang(r)
	it := ribbonItem{Key: "doc-delete", Label: tr(lang, "Dokument löschen"), Icon: "ti-trash"}
	ok, why := h.docCan(r, doc, dactDelete)
	switch {
	case !ok:
		it.Why = tr(lang, why)
	case doc.Kind == string(document.KindSlide):
		it.Why = tr(lang, "Eine Folie löschst du im Infobildschirm.")
	case doc.CurrentRev > 0:
		it.Why = tr(lang, msgDocDeleteUsed)
	default:
		it.Post, it.Confirm = "/documents/"+doc.ID+"/delete"+back, askNamed(tr(lang, "Dieses Dokument wirklich löschen?"), doc.Name)
	}
	return it
}

// docValidText: welche Revision gilt und welche noch auf Freigabe wartet ("" ohne offene Revision).
func docValidText(lang string, doc *document.Document) string {
	if doc.OpenRev == 0 {
		return ""
	}
	out := " " + tr(lang, "Es ist noch keine Revision freigegeben.")
	if doc.CurrentRev > 0 {
		out = " " + tr(lang, "Es gilt Revision %d.", doc.CurrentRev)
	}
	if doc.OpenState == document.StateReview {
		return out + " " + tr(lang, "Revision %d wartet noch auf Freigabe.", doc.OpenRev)
	}
	return out + " " + tr(lang, "Revision %d ist noch ein Entwurf und nicht freigegeben.", doc.OpenRev)
}

// docRevFlags: was die Person mit dieser Revision tun darf; WhyRelease: warum nicht freigeben (deutsch, nur in Prüfung).
type docRevFlags struct {
	CanEdit, CanSubmit, CanDelete, CanReturn, CanRelease bool
	WhyRelease                                           string
}

// docRevFlags: die eine Stelle für die Knöpfe einer Revision (Seite des Dokuments und Design-Arbeitsplatz).
func (h *Handler) docRevFlags(r *http.Request, doc *document.Document, rev *document.Revision) (f docRevFlags) {
	switch rev.State {
	case document.StateDraft:
		ok, _ := h.docCan(r, doc, dactEdit)
		f.CanEdit, f.CanSubmit, f.CanDelete = ok, ok, ok && rev.Rev > 1
	case document.StateReview:
		f.CanReturn, _ = h.docCan(r, doc, dactRelease)
		f.WhyRelease, _ = h.releaseDenied(r, doc, rev)
		f.CanRelease = f.WhyRelease == ""
	}
	return f
}

// docOKText: Meldung nach einer Aktion an einem Dokument (Parameter „ok“ bzw. im Design-Arbeitsplatz „msg“).
var docOKText = map[string]string{"created": "Dokument angelegt.", "rev": "Neue Revision angelegt.",
	"submitted": "Zur Prüfung eingereicht.", "returned": "Zurück an den Entwurf gegeben.", "reviewed": "Als geprüft vermerkt.",
	"released": "Freigegeben.", "derived": "Ableitung angelegt. Sie beginnt mit dem Inhalt der Firmenvorlage.",
	"published": "Gespeichert.", "default": "Standardvorlage gesetzt.", "excreq": "Ausnahme beantragt.",
	"excgranted": "Ausnahme genehmigt.", "excdenied": "Antrag abgelehnt.", "excrevoked": "Ausnahme zurückgenommen.",
	"basechecked": "Die Ableitung passt zur Firmenvorlage.", "deleted": "Entwurf gelöscht."}

// designBack: wohin eine Aktion aus dem Design-Arbeitsplatz (back=design) zurückführt. Jeder andere Wert gilt nicht,
// die Adresse baut immer das PDH.
func designBack(r *http.Request, doc *document.Document) (string, bool) {
	if r.FormValue("back") != "design" {
		return "", false
	}
	return designLink(doc.Kind, doc.ID), true
}

// revisionAction: gemeinsamer Rahmen der Revisions-Aktionen (Dokument laden, Revision lesen, Transaktion).
func (h *Handler) revisionAction(w http.ResponseWriter, r *http.Request, okCode string,
	run func(tx pgx.Tx, doc *document.Document, rev *document.Revision) error, after ...func(doc *document.Document, rev *document.Revision)) {
	doc, err := h.docLoad(r)
	if err != nil {
		http.Error(w, h.docMsg(r, err), http.StatusNotFound)
		return
	}
	num, _ := strconv.Atoi(chi.URLParam(r, "rev"))
	rev, err := h.docStore().Revision(r.Context(), h.db, doc.ID, num)
	if err != nil {
		http.Error(w, h.docMsg(r, err), http.StatusNotFound)
		return
	}
	tx, err := h.db.Begin(r.Context())
	if err != nil {
		http.Error(w, h.docMsg(r, err), http.StatusInternalServerError)
		return
	}
	defer tx.Rollback(r.Context())
	back, fromDesign := designBack(r, doc)
	fail := func(msg string) {
		if fromDesign {
			http.Redirect(w, r, back+"&"+url.Values{"err": {tr(h.requestLang(r), msg)}}.Encode(), http.StatusSeeOther)
			return
		}
		h.documentDetail(w, r, doc, msg)
	}
	if err := run(tx, doc, rev); err != nil {
		var refusal protoRefusal
		if errors.As(err, &refusal) {
			fail(tr(h.requestLang(r), string(refusal)))
			return
		}
		fail(h.docMsg(r, err))
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		fail(h.docMsg(r, err))
		return
	}
	for _, f := range after {
		f(doc, rev)
	}
	to := "/documents/" + doc.ID + "?ok=" + url.QueryEscape(okCode)
	if fromDesign {
		to = back + "&" + url.Values{"msg": {tr(h.requestLang(r), docOKText[okCode])}}.Encode()
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

func (h *Handler) docDeny(r *http.Request, doc *document.Document, action string) error {
	if ok, why := h.docCan(r, doc, action); !ok {
		return protoRefusal(why)
	}
	return nil
}

// DocumentNewRevision: POST /documents/{id}/revisions
func (h *Handler) DocumentNewRevision(w http.ResponseWriter, r *http.Request) {
	doc, err := h.docLoad(r)
	if err != nil {
		http.Error(w, h.docMsg(r, err), http.StatusNotFound)
		return
	}
	if err := h.docDeny(r, doc, dactEdit); err != nil {
		h.documentDetail(w, r, doc, tr(h.requestLang(r), string(err.(protoRefusal))))
		return
	}
	if doc.Current != nil {
		if _, live := doc.Current.Def.IsLiveSlide(); live && doc.Kind == string(document.KindSlide) {
			h.documentDetail(w, r, doc, tr(h.requestLang(r), "Die Einstellungen dieser Folie änderst du im Infobildschirm."))
			return
		}
	}
	tx, err := h.db.Begin(r.Context())
	if err != nil {
		h.documentDetail(w, r, doc, h.docMsg(r, err))
		return
	}
	defer tx.Rollback(r.Context())
	if _, err := h.docStore().NewRevision(r.Context(), tx, doc.ID, strings.TrimSpace(r.FormValue("vermerk")), docActor(r)); err != nil {
		h.documentDetail(w, r, doc, h.docMsg(r, err))
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		h.documentDetail(w, r, doc, h.docMsg(r, err))
		return
	}
	http.Redirect(w, r, "/documents/"+doc.ID+"?ok=rev", http.StatusSeeOther)
}

// DocumentSubmit: POST /documents/{id}/revisions/{rev}/submit
func (h *Handler) DocumentSubmit(w http.ResponseWriter, r *http.Request) {
	h.revisionAction(w, r, "submitted", func(tx pgx.Tx, doc *document.Document, rev *document.Revision) error {
		if err := h.docDeny(r, doc, dactSubmit); err != nil {
			return err
		}
		problems, err := h.docStore().Submit(r.Context(), tx, rev.ID, docActor(r))
		if err != nil {
			return err
		}
		if len(problems) > 0 {
			return protoRefusal("Die Revision hat Fehler: " + problems[0].Error())
		}
		return nil
	})
}

// DocumentReturn: POST /documents/{id}/revisions/{rev}/return
func (h *Handler) DocumentReturn(w http.ResponseWriter, r *http.Request) {
	h.revisionAction(w, r, "returned", func(tx pgx.Tx, doc *document.Document, rev *document.Revision) error {
		if err := h.docDeny(r, doc, dactRelease); err != nil {
			return err
		}
		note := strings.TrimSpace(r.FormValue("grund"))
		if note == "" {
			return protoRefusal("Bitte einen Grund eintragen.")
		}
		return h.docStore().Return(r.Context(), tx, rev.ID, note, docActor(r))
	})
}

// DocumentRelease: POST /documents/{id}/revisions/{rev}/release
func (h *Handler) DocumentRelease(w http.ResponseWriter, r *http.Request) {
	fu := &releaseFollowUp{h: h, r: r}
	h.revisionAction(w, r, "released", func(tx pgx.Tx, doc *document.Document, rev *document.Revision) error {
		err := h.docStore().ReleaseChecked(r.Context(), tx, rev.ID, docActor(r), r.PostFormValue("fp"), time.Now(), fu.decide(doc))
		if errors.Is(err, document.ErrStale) {
			return protoRefusal("Die Revision hat sich seit dem Öffnen der Seite geändert. Bitte neu laden und erneut prüfen.")
		}
		if err != nil {
			return err
		}
		return fu.inTx(tx, doc)
	}, fu.after)
}

// DocumentSubmitRelease: POST /documents/{id}/revisions/{rev}/submit-release – reicht den gespeicherten Entwurf ein und gibt ihn
// in derselben Transaktion frei („Freigeben“ im Designer). „stand“ ist der Stand, den die Person gesehen hat (DraftStamp). Bei
// jedem Grund dagegen bleibt der Entwurf unverändert ein Entwurf.
func (h *Handler) DocumentSubmitRelease(w http.ResponseWriter, r *http.Request) {
	fu := &releaseFollowUp{h: h, r: r}
	h.revisionAction(w, r, "released", func(tx pgx.Tx, doc *document.Document, rev *document.Revision) error {
		if err := h.docDeny(r, doc, dactSubmit); err != nil {
			return err
		}
		if err := h.docDeny(r, doc, dactRelease); err != nil {
			return err
		}
		problems, err := h.docStore().SubmitRelease(r.Context(), tx, rev.ID, docActor(r), r.PostFormValue("stand"), time.Now(), fu.decide(doc))
		if errors.Is(err, document.ErrStale) {
			return protoRefusal("Der Entwurf hat sich seit dem Öffnen der Seite geändert. Bitte neu laden und erneut prüfen.")
		}
		if err != nil {
			return err
		}
		if len(problems) > 0 {
			return protoRefusal("Die Revision hat Fehler: " + problems[0].Error())
		}
		return fu.inTx(tx, doc)
	}, fu.after)
}

// releaseFollowUp: was jede Freigabe nach sich zieht – für DocumentRelease und DocumentSubmitRelease gleich.
type releaseFollowUp struct {
	h            *Handler
	r            *http.Request
	self, sole   bool // Selbstfreigabe; sole: weil sonst niemand freigeben darf (sonst: Vier-Augen-Prinzip ausgeschaltet)
	revokedSlide string
}

// decide wertet Recht und Vier-Augen-Prinzip mit der gesperrt gelesenen Revision aus.
func (f *releaseFollowUp) decide(doc *document.Document) func(*document.Revision) (bool, error) {
	return func(locked *document.Revision) (bool, error) {
		why, self := f.h.releaseDenied(f.r, doc, locked)
		if why != "" {
			return false, protoRefusal(why)
		}
		f.self, f.sole = self, self && f.h.formsFourEyes(f.r.Context())
		return self, nil
	}
}

func (f *releaseFollowUp) inTx(tx pgx.Tx, doc *document.Document) error {
	// Folie: Wer die Freigabe für den Bildschirmschoner nicht hat, behält sie bei einer geänderten Folie nicht
	// (wie beim Speichern im Infobildschirm); die Änderung steht im Verlauf der Folie.
	// Der Stand der Folie (updated_at) ändert sich bei jeder Freigabe: ein „Freigeben“ mit dem alten Stand wird abgelehnt.
	if doc.Kind != string(document.KindSlide) {
		return nil
	}
	var sid string
	var revoked bool
	err := tx.QueryRow(f.r.Context(), `
		UPDATE terminal_slides t SET screensaver_release = t.screensaver_release AND $2::boolean, updated_at = NOW()
		FROM (SELECT id, screensaver_release AS was FROM terminal_slides WHERE document_id = $1::uuid FOR UPDATE) prev
		WHERE t.id = prev.id
		RETURNING t.id::text, prev.was AND NOT $2::boolean`, doc.ID, f.h.mayReleaseSaver(f.r)).Scan(&sid, &revoked)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if revoked {
		f.revokedSlide = sid
	}
	return nil
}

// after läuft nach dem Commit: Meldungen, Verlauf der Folie, Bildschirme.
func (f *releaseFollowUp) after(doc *document.Document, rev *document.Revision) {
	h, r := f.h, f.r
	if f.self {
		h.notifyFormsAdmins(r.Context(), doc.Number+" Revision "+strconv.Itoa(rev.Rev), userFullName(r), f.sole)
	}
	if f.revokedSlide != "" {
		h.addHistory(r.Context(), "terminal_slide", f.revokedSlide, "update", "screensaver_release", slideReleaseText(true), slideReleaseText(false),
			"Freigabe zurückgenommen: geändert ohne das Recht zur Freigabe", getUser(r).ID)
	}
	if doc.Scope == document.ScopeCompany {
		h.notifyBaseChanged(r.Context(), doc, rev.Rev)
	}
	if doc.Kind == string(document.KindSlide) {
		h.notifySlideTerminals() // eine frei gestaltete Folie ist freigegeben: Bildschirme neu laden
	}
}

// notifyFormsAdmins meldet eine Selbstfreigabe (Ausnahme vom Vier-Augen-Prinzip) allen, die Formulare verwalten.
// sole: niemand sonst darf freigeben; sonst ist das Vier-Augen-Prinzip ausgeschaltet.
func (h *Handler) notifyFormsAdmins(ctx context.Context, what, who string, sole bool) {
	why := ". Das Vier-Augen-Prinzip ist ausgeschaltet."
	if sole {
		why = ", weil niemand sonst freigeben darf."
	}
	h.notifyFormsAdminsText(ctx, "Selbstfreigabe: "+who+" hat "+what+" freigegeben"+why)
}

// notifyFormsAdminsText schickt einen Text an alle, die Formulare in allen Abteilungen verwalten.
func (h *Handler) notifyFormsAdminsText(ctx context.Context, text string) {
	if h.db == nil {
		return
	}
	rows, err := h.db.Query(ctx, `SELECT id::text, role FROM users WHERE active AND NOT is_bot AND NOT is_system_user`)
	if err != nil {
		return
	}
	var ids []string
	for rows.Next() {
		var id, role string
		if rows.Scan(&id, &role) == nil {
			if all, _ := h.rbac.Scope(id, role, permFormsAdmin); all {
				ids = append(ids, id)
			}
		}
	}
	rows.Close()
	h.systemNotify(ctx, ids, text)
}

// DocumentDeleteRevision: POST /documents/{id}/revisions/{rev}/delete (nur Entwürfe)
func (h *Handler) DocumentDeleteRevision(w http.ResponseWriter, r *http.Request) {
	h.revisionAction(w, r, "deleted", func(tx pgx.Tx, doc *document.Document, rev *document.Revision) error {
		if err := h.docDeny(r, doc, dactEdit); err != nil {
			return err
		}
		return h.docStore().DeleteDraft(r.Context(), tx, rev.ID)
	})
}

// DocumentDelete: POST /documents/{id}/delete (nur ein Dokument ohne freigegebene Revision)
func (h *Handler) DocumentDelete(w http.ResponseWriter, r *http.Request) {
	doc, err := h.docLoad(r)
	if err != nil {
		http.Error(w, h.docMsg(r, err), http.StatusNotFound)
		return
	}
	back, fromDesign := designBack(r, doc)
	fail := func(msg string) {
		msg = tr(h.requestLang(r), msg)
		if fromDesign {
			http.Redirect(w, r, back+"&"+url.Values{"err": {msg}}.Encode(), http.StatusSeeOther)
			return
		}
		h.documentDetail(w, r, doc, msg)
	}
	if err := h.docDeny(r, doc, dactDelete); err != nil {
		fail(string(err.(protoRefusal)))
		return
	}
	if doc.Kind == string(document.KindSlide) {
		fail("Eine Folie löschst du im Infobildschirm.")
		return
	}
	tx, err := h.db.Begin(r.Context())
	if err != nil {
		fail(h.docMsg(r, err))
		return
	}
	defer tx.Rollback(r.Context())
	if err := h.docStore().DeleteDocument(r.Context(), tx, doc.ID); err != nil {
		fail(msgDocDeleteUsed)
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		fail(h.docMsg(r, err))
		return
	}
	if fromDesign {
		http.Redirect(w, r, designLink(doc.Kind, "")+"&"+url.Values{"msg": {tr(h.requestLang(r), "Dokument gelöscht.")}}.Encode(), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/documents?ok=deleted", http.StatusSeeOther)
}

// DocumentSettings: GET/POST /documents/settings – Nummernkreis
func (h *Handler) DocumentSettings(w http.ResponseWriter, r *http.Request) {
	if ok, why := h.docCan(r, nil, dactSettings); !ok {
		http.Error(w, why, http.StatusForbidden)
		return
	}
	d := docSettingsData{BaseData: h.docBase(r, "Formulare: Einstellungen")}
	if r.Method == http.MethodPost {
		p := strings.TrimSpace(r.FormValue("muster"))
		if !document.ValidPattern(p) {
			d.Err = tr(d.Lang, "Das Muster braucht genau eine Zahlengruppe in geschweiften Klammern, zum Beispiel FB-{0000}.")
		} else if _, err := h.db.Exec(r.Context(), `INSERT INTO app_settings (key, value) VALUES ('forms.number_pattern', $1)
			ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, p); err != nil {
			d.Err = h.docMsg(r, err)
		} else {
			d.Msg = tr(d.Lang, "Gespeichert. Das Muster gilt für neue Dokumente.")
		}
		for _, ff := range formFallbackKeys {
			v := "0"
			if r.FormValue(ff.FieldName) == "1" {
				v = "1"
			}
			if _, err := h.db.Exec(r.Context(), `INSERT INTO app_settings (key, value) VALUES ($1, $2)
				ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, ff.Setting, v); err != nil {
				d.Err = h.docMsg(r, err)
			}
		}
		fb := "0"
		if r.FormValue("rueckfall") == "1" {
			fb = "1"
		}
		if _, err := h.db.Exec(r.Context(), `INSERT INTO app_settings (key, value) VALUES ($1, $2)
			ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, settingFormsFallback, fb); err != nil {
			d.Err = h.docMsg(r, err)
		}
		fsp := "0"
		if r.FormValue("rueckfall_spezial") == "1" {
			fsp = "1"
		}
		if _, err := h.db.Exec(r.Context(), `INSERT INTO app_settings (key, value) VALUES ($1, $2)
			ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, settingFormsFallbackSpecial, fsp); err != nil {
			d.Err = h.docMsg(r, err)
		}
		if h.formsAll(r, permFormsSlides) {
			fs := "0"
			if r.FormValue("rueckfall_folien") == "1" {
				fs = "1"
			}
			if _, err := h.db.Exec(r.Context(), `INSERT INTO app_settings (key, value) VALUES ($1, $2)
				ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, settingFormsFallbackSlides, fs); err != nil {
				d.Err = h.docMsg(r, err)
			} else {
				h.notifySlideTerminals()
			}
		}
		// four_eyes_form: der angezeigte Stand. Nur was die Person umgestellt hat, wird gespeichert – eine alte Seite macht die
		// Änderung einer anderen Person nicht rückgängig; ein Formular ohne den Schalter ändert ihn nie.
		if was, on := r.FormValue("four_eyes_form"), r.FormValue("four_eyes") == "1"; was == "an" && !on || was == "aus" && on {
			if err := h.saveFourEyes(r.Context(), on, getUser(r).ID); err != nil {
				d.Err = h.docMsg(r, err)
			}
		}
		if r.FormValue("fill_form") == "1" {
			fe := "0"
			if r.FormValue("fill_enabled") == "1" {
				fe = "1"
			}
			if err := h.setAppSetting(r.Context(), settingFillEnabled, fe); err != nil {
				d.Err = h.docMsg(r, err)
			}
		}
		if _, err := h.db.Exec(r.Context(), `INSERT INTO app_settings (key, value) VALUES ($1, $2)
			ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, settingLabelEditorFallback, map[bool]string{true: "1", false: "0"}[r.FormValue("rueckfall_etikett_editor") == "1"]); err != nil {
			d.Err = h.docMsg(r, err)
		}
		if _, err := h.db.Exec(r.Context(), `INSERT INTO app_settings (key, value) VALUES ($1, $2)
			ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, settingFormEditorFallback, map[bool]string{true: "1", false: "0"}[r.FormValue("rueckfall_formular_editor") == "1"]); err != nil {
			d.Err = h.docMsg(r, err)
		}
		if _, err := h.db.Exec(r.Context(), `INSERT INTO app_settings (key, value) VALUES ($1, $2)
			ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, settingDocEditorFallback, map[bool]string{true: "1", false: "0"}[r.FormValue("rueckfall_protokoll_editor") == "1"]); err != nil {
			d.Err = h.docMsg(r, err)
		}
		fbl := "0"
		if r.FormValue("rueckfall_etiketten") == "1" {
			fbl = "1"
		}
		if _, err := h.db.Exec(r.Context(), `INSERT INTO app_settings (key, value) VALUES ($1, $2)
			ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, settingLabelsFallback, fbl); err != nil {
			d.Err = h.docMsg(r, err)
		}
	}
	d.FourEyes, d.FourEyesLast = h.formsFourEyes(r.Context()), h.fourEyesLast(r)
	d.FillEnabled = h.fillEnabled(r.Context())
	d.Fallback = h.appSetting(r.Context(), settingFormsFallback, "0") == "1"
	d.FallbackSpecial = h.appSetting(r.Context(), settingFormsFallbackSpecial, "0") == "1"
	d.CanSlides = h.formsAll(r, permFormsSlides)
	d.FallbackSlides = h.appSetting(r.Context(), settingFormsFallbackSlides, "0") == "1"
	d.FallbackLabels = h.appSetting(r.Context(), settingLabelsFallback, "0") == "1"
	d.FallbackLabelEditor = h.appSetting(r.Context(), settingLabelEditorFallback, "0") == "1"
	d.FallbackFormEditor = h.formEditorLegacy(r.Context())
	d.FallbackDocEditor = h.docEditorLegacy(r.Context())
	for _, ff := range formFallbackKeys {
		d.FormFallbacks = append(d.FormFallbacks, formFallbackOpt{Field: ff.FieldName, Label: ff.Label, On: h.appSetting(r.Context(), ff.Setting, "0") == "1"})
	}
	d.Pattern = document.NumberPattern(r.Context(), h.db)
	d.Example, _ = document.FormatNumber(d.Pattern, 1)
	h.render(w, "document_settings", d)
}

// StartDocuments: legt je Protokollart das mitgelieferte Firmendokument an (einmalig, wiederholbar). Nur am aktiven Server.
func (h *Handler) StartDocuments(ctx context.Context) {
	// Die Etikettenvorlagen hängen nicht an den Protokolldokumenten: jeder Schritt läuft für sich, ein Fehler
	// wird protokolliert und hält die anderen nicht auf (der Designer weist auf eine fehlende Übernahme hin).
	if err := document.EnsureProtocolDocuments(ctx, h.docStore(), time.Now()); err != nil {
		componentLog("formulare").Error().Err(err).Msg("mitgelieferte dokumente anlegen")
	} else if err := document.EnsureISOHeaderDrafts(ctx, h.docStore()); err != nil {
		componentLog("formulare").Error().Err(err).Msg("iso-entwurf anlegen")
	}
	if err := document.EnsureFormDocuments(ctx, h.docStore(), time.Now()); err != nil {
		componentLog("formulare").Error().Err(err).Msg("mitgelieferte scheinvorlagen anlegen")
	}
	if err := document.EnsureSpecialDocuments(ctx, h.docStore(), time.Now()); err != nil {
		componentLog("formulare").Error().Err(err).Msg("schichtplan- und mail-dokumente anlegen")
	}
	if err := document.EnsureLetterheadDocuments(ctx, h.docStore(), time.Now()); err != nil {
		componentLog("formulare").Error().Err(err).Msg("firmenkopf anlegen")
	}
	if err := h.EnsureSlideDocuments(ctx); err != nil {
		componentLog("formulare").Error().Err(err).Msg("folien-dokumente anlegen")
	}
	if err := h.EnsureLabelDocuments(ctx); err != nil {
		componentLog("formulare").Error().Err(err).Msg("etikettenvorlagen übernehmen")
	}
	// zuletzt, damit übernommene Vorlagen als vorhanden zählen
	if err := document.EnsureShipped(ctx, h.docStore(), append(document.ShippedTemplates(), h.shippedLabels(ctx)...), time.Now()); err != nil {
		componentLog("formulare").Error().Err(err).Msg("mitgelieferte vorlagen in hoch- und querformat anlegen")
	}
	if _, err := document.RepairEmptyDrafts(ctx, h.docStore()); err != nil {
		componentLog("formulare").Error().Err(err).Msg("leere entwürfe ergänzen")
	}
}
