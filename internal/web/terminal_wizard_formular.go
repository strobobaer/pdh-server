package web

// Ausfüllformulare im Terminal-Assistenten (D9d, Teil 1). Ausgefüllt wird nur mit angemeldeter Person (Karte oder
// Anmeldung); es zählen deren Rechte, nie die des Terminal-Benutzers. Gespeichert, unterschrieben und abgegeben wird über
// dieselben Funktionen wie auf der Seite am PC (formDraftCreate, formInstStore, FormInstSign).
//
//	GET  /terminal/assistent/formular                    Seite
//	GET  /terminal/assistent/formular/liste              Vorlagen und eigene Entwürfe
//	GET  /terminal/assistent/formular/vorlage?id=        Bezug wählen
//	GET  /terminal/assistent/formular/entwurf?id=        Felder des eigenen Entwurfs
//	POST /terminal/formular/start|speichern|unterschrift|abgeben

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/users"
	"pdh/internal/modules/document"
	"pdh/internal/modules/protocol"
)

const (
	formTermSwitch  = "formular"
	formTermGoneMsg = "Diesen Entwurf gibt es nicht (mehr)."
	formTermNoDoc   = "Dieses Formular steht nicht zur Verfügung."
	formTermChanged = "Dieses Formular wurde inzwischen auf einem anderen Gerät geändert. Bitte prüfe den Stand und sende noch einmal."
)

type formTermItem struct {
	ID     string `json:"id"`
	Number string `json:"number"`
	Name   string `json:"name"`
	Asset  bool   `json:"asset"` // nimmt eine Anlage als Bezug
}

type formTermDraftItem struct {
	ID     string `json:"id"`
	Number string `json:"number"`
	Name   string `json:"name"`
	Ref    string `json:"ref"`
	When   string `json:"when"`
}

type formTermList struct {
	NeedCard bool                `json:"needCard"`
	Forms    []formTermItem      `json:"forms"`
	Drafts   []formTermDraftItem `json:"drafts"`
}

type formTermOpt struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Chosen bool   `json:"chosen,omitempty"`
}

type formTermPhoto struct {
	ID string `json:"id"`
}

type formTermField struct {
	Key       string          `json:"key"`
	Type      string          `json:"type"`
	Label     string          `json:"label"`
	Help      string          `json:"help,omitempty"`
	Unit      string          `json:"unit,omitempty"`
	Required  bool            `json:"required"`
	Multiline bool            `json:"multiline,omitempty"`
	Multi     bool            `json:"multi,omitempty"`
	MaxPhotos int             `json:"maxPhotos,omitempty"`
	Hidden    bool            `json:"hidden"`
	Value     string          `json:"value"`
	Options   []formTermOpt   `json:"options,omitempty"`
	Photos    []formTermPhoto `json:"photos,omitempty"`
	Signed    bool            `json:"signed,omitempty"`
	Asset     bool            `json:"asset,omitempty"` // die Auswahl nennt Anlagen (Lageplan)
}

type formTermReply struct {
	terminalWizReply
	ID       string          `json:"id,omitempty"`
	Name     string          `json:"name,omitempty"`
	Version  int             `json:"version,omitempty"`
	Fields   []formTermField `json:"fields,omitempty"`
	Problems []string        `json:"problems,omitempty"`
}

type formTermRefKind struct {
	Kind     string        `json:"kind"`
	Label    string        `json:"label"`
	Required bool          `json:"required"`
	Options  []formTermOpt `json:"options"`
}

type formTermRefs struct {
	ID    string            `json:"id"`
	Name  string            `json:"name"`
	Pick  string            `json:"pick"` // Anlage des Terminals, wenn sie zur Auswahl steht
	Refs  []formTermRefKind `json:"refs"`
	Error string            `json:"error,omitempty"`
}

func terminalFormularWizard() terminalWizardDef {
	return terminalWizardDef{
		Fn: "formular", Switch: formTermSwitch, Title: "Formular", Pick: true,
		Actor: func(h *Handler, r *http.Request, uid, infra string) setupActor {
			return h.terminalExtActor(r, uid, infra)
		},
		Ext: func(h *Handler, r *http.Request, p terminalPage, uid string) (any, string, error) {
			list, err := h.formTermListFor(r, uid)
			return list, "", err
		},
		ExtRead: map[string]func(h *Handler, r *http.Request, p terminalPage, uid string) (any, error){
			"vorlage": (*Handler).formTermRefsFor,
			"entwurf": (*Handler).formTermDraftFor,
		},
	}
}

// formTermPerson: die Anfrage mit der angemeldeten Person als handelnder (nil = keine Person). Wie jeder Kartenweg ohne
// Freigabe des Administrators (adminWayCard).
func (h *Handler) formTermPerson(r *http.Request, termID string) (*http.Request, *users.User, error) {
	u, err := h.screenPerson(r, termID)
	if err != nil || u == nil {
		return r, nil, err
	}
	ctx := context.WithValue(r.Context(), "user", u)
	ctx = context.WithValue(ctx, terminalSightKey{}, u) // die Sicht auf Anlagen im Bau bleibt die der Person
	ctx = withAdminActorWay(ctx, u.ID, "", adminWayCard, "")
	return r.WithContext(ctx), u, nil
}

func (h *Handler) formTermListFor(r *http.Request, uid string) (formTermList, error) {
	out := formTermList{Forms: []formTermItem{}, Drafts: []formTermDraftItem{}}
	pr, person, err := h.formTermPerson(r, uid)
	if err != nil {
		return out, err
	}
	if person == nil {
		out.NeedCard = true
		return out, nil
	}
	ctx := pr.Context()
	if !h.fillEnabled(ctx) || !h.formsAny(pr, permFormsView) {
		return out, nil
	}
	list, err := h.docStore().List(ctx, h.db, document.Filter{Kind: string(document.KindFormFill), Limit: 500, NoSlides: true})
	if err != nil {
		return out, err
	}
	for _, doc := range list {
		if doc.CurrentRev <= 0 || !h.formFillable(pr, doc) {
			continue
		}
		rev, err := h.docStore().Revision(ctx, h.db, doc.ID, doc.CurrentRev)
		if err != nil || rev.Def.Fill.RefMode(document.RefRecord) == document.RefRequired {
			continue // ein Vorgang lässt sich am Terminal nicht wählen
		}
		out.Forms = append(out.Forms, formTermItem{ID: doc.ID, Number: doc.Number, Name: doc.Name,
			Asset: rev.Def.Fill.RefMode(document.RefAsset) != document.RefNone})
	}
	for _, d := range h.formMyDrafts(pr) {
		out.Drafts = append(out.Drafts, formTermDraftItem{ID: d.ID, Number: d.Number, Name: d.Name, Ref: d.Ref, When: d.When})
	}
	return out, nil
}

// formTermAssets: die Anlagen dieses Terminals, die die Person sehen darf (Name mit Pfad unterhalb des Terminals).
func (h *Handler) formTermAssets(r *http.Request, p terminalPage, chosen string) []formTermOpt {
	out := []formTermOpt{}
	path := map[string]string{}
	for _, n := range terminalWizNodes(h.terminalPlantTree(r, p.InfraID, p.Name)) {
		label := n.Name
		if up := path[n.Parent]; up != "" {
			label = up + " › " + n.Name
		}
		if n.Parent != "" {
			path[n.ID] = label
		}
		if h.hasPermRec(r, "infrastructure.view", "infrastructure", n.ID) {
			out = append(out, formTermOpt{ID: n.ID, Label: label, Chosen: n.ID == chosen})
		}
	}
	return out
}

func (h *Handler) formTermRefsFor(r *http.Request, p terminalPage, uid string) (any, error) {
	out := formTermRefs{Refs: []formTermRefKind{}}
	pr, person, err := h.formTermPerson(r, uid)
	if err != nil {
		return out, err
	}
	if person == nil || !h.fillEnabled(pr.Context()) {
		out.Error = terminalWizPersonGone
		return out, nil
	}
	doc, _, def, st := h.formFillDoc(pr, pr.URL.Query().Get("id"))
	if st != 0 {
		out.Error = formTermNoDoc
		return out, nil
	}
	out.ID, out.Name = doc.ID, doc.Name
	for _, k := range document.FillRefKinds {
		mode := def.Fill.RefMode(k)
		if mode == document.RefNone || k == document.RefRecord {
			continue
		}
		ref := formTermRefKind{Kind: k, Label: docRefLabels[k], Required: mode == document.RefRequired, Options: []formTermOpt{}}
		if k == document.RefAsset {
			ref.Options = h.formTermAssets(pr, p, "")
			for _, o := range ref.Options {
				if o.ID == p.InfraID {
					out.Pick = o.ID
				}
			}
		} else {
			for _, o := range h.formRefChoices(pr, k) {
				ref.Options = append(ref.Options, formTermOpt{ID: o.Value, Label: o.Label})
			}
		}
		out.Refs = append(out.Refs, ref)
	}
	return out, nil
}

// formTermFields: die Felder des Entwurfs, wie sie der Assistent braucht.
func (h *Handler) formTermFields(r *http.Request, p terminalPage, fi *formInst) ([]formTermField, error) {
	ctx := r.Context()
	answers, err := formInstAnswers(ctx, h.db, fi.ID)
	if err != nil {
		return nil, err
	}
	atts, err := formInstAtts(ctx, h.db, fi.ID)
	if err != nil {
		return nil, err
	}
	signs, err := formInstSigns(ctx, h.db, fi.ID)
	if err != nil {
		return nil, err
	}
	out := []formTermField{}
	for _, v := range h.formFieldViews(r, fi, answers, atts, signs, "de") {
		f := formTermField{Key: v.Key, Type: v.Type, Label: v.Label, Help: v.Help, Unit: v.Unit, Required: v.Required,
			Multiline: v.Multiline, Multi: v.Multi, MaxPhotos: v.MaxPhotos, Hidden: v.Hidden, Value: v.Value, Signed: v.Sign != nil}
		for _, o := range v.Options {
			f.Options = append(f.Options, formTermOpt{ID: o.Value, Label: o.Label, Chosen: o.Chosen})
		}
		for _, a := range v.Photos {
			f.Photos = append(f.Photos, formTermPhoto{ID: a.ID})
		}
		switch {
		case v.Type == protocol.ElInNumber:
			f.Value = strings.ReplaceAll(v.Value, ".", ",")
		case v.Type == protocol.ElInCheck && v.Checked:
			f.Value = "1"
		case v.Type == protocol.ElInRef && v.RefKind == document.RefAsset:
			f.Asset = true
			f.Options = h.formTermAssets(r, p, v.Value)
		}
		out = append(out, f)
	}
	return out, nil
}

// formTermLoad: der eigene, noch änderbare Entwurf der angemeldeten Person (nil = gibt es für sie nicht).
func (h *Handler) formTermLoad(r *http.Request, id string) (*formInst, error) {
	if !isUUIDString(id) {
		return nil, nil
	}
	fi, err := formInstLoad(r.Context(), h.db, id, false)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil || !h.formInstEditable(r, fi) {
		return nil, err
	}
	return fi, nil
}

func (h *Handler) formTermState(r *http.Request, p terminalPage, id string) (formTermReply, error) {
	out := formTermReply{}
	fi, err := h.formTermLoad(r, id)
	if err != nil || fi == nil {
		out.Error = formTermGoneMsg
		return out, err
	}
	out.OK, out.ID, out.Version = true, fi.ID, fi.Version
	_ = h.db.QueryRow(r.Context(), `SELECT d.name FROM documents d JOIN form_instances i ON i.document_id = d.id WHERE i.id = $1::uuid`, fi.ID).Scan(&out.Name)
	out.Fields, err = h.formTermFields(r, p, fi)
	return out, err
}

func (h *Handler) formTermDraftFor(r *http.Request, p terminalPage, uid string) (any, error) {
	pr, person, err := h.formTermPerson(r, uid)
	if err != nil {
		return nil, err
	}
	if person == nil || !h.fillEnabled(pr.Context()) {
		return formTermReply{terminalWizReply: terminalWizReply{Relogin: true, Error: terminalWizPersonGone}}, nil
	}
	return h.formTermState(pr, p, pr.URL.Query().Get("id"))
}

// formTermWrite ist das Tor der Schreibwege: nur das Terminal selbst, nur mit angemeldeter Person, und zwar mit der, die
// der Bildschirm zeigt (tw_person). Liest das Formular (auch multipart mit Fotos).
func (h *Handler) formTermWrite(w http.ResponseWriter, r *http.Request) (*http.Request, terminalPage, string, bool) {
	if terminalForeignPost(w, r) {
		return nil, terminalPage{}, "", false
	}
	p, uid, ok := h.terminalSetupGate(w, r, "assistent")
	if !ok {
		return nil, p, "", false
	}
	if !h.terminalScreen(r) {
		http.Error(w, "Formulare füllt nur das Terminal selbst aus.", http.StatusForbidden)
		return nil, p, "", false
	}
	if !h.fillEnabled(r.Context()) {
		http.NotFound(w, r)
		return nil, p, "", false
	}
	r.Body = http.MaxBytesReader(w, r.Body, formMaxBody)
	if err := r.ParseMultipartForm(32 << 20); err != nil && !errors.Is(err, http.ErrNotMultipart) {
		terminalWizSend(w, http.StatusRequestEntityTooLarge, terminalWizReply{Error: terminalPhotosTooBig})
		return nil, p, "", false
	}
	pr, person, err := h.formTermPerson(r, uid)
	if err != nil {
		componentLog("terminal").Error().Err(err).Msg("kartensitzung lesen")
		terminalWizSend(w, http.StatusInternalServerError, terminalWizReply{Error: "Daten nicht verfügbar"})
		return nil, p, "", false
	}
	actor := setupActor{Card: person != nil}
	if person != nil {
		actor.Name = strings.TrimSpace(person.FirstName + " " + person.LastName)
	}
	// ohne Person nie (terminalWizPersonOK ließe eine leere Anzeige ohne Karte gelten)
	if person == nil || !h.terminalWizPersonOK(pr, actor) {
		status, rep := terminalWizPersonRefusal(actor)
		terminalWizSend(w, status, rep)
		return nil, p, "", false
	}
	if !h.formsAny(pr, permFormsView) {
		terminalWizSend(w, http.StatusForbidden, terminalWizReply{Error: "Dir fehlt das Recht „Formulare lesen und verwenden“."})
		return nil, p, "", false
	}
	return pr, p, uid, true
}

func formTermSend(w http.ResponseWriter, status int, rep formTermReply) {
	w.Header().Set("Cache-Control", "no-store")
	terminalJSON(w, status, rep)
}

func formTermCleanup(r *http.Request) {
	if r.MultipartForm != nil {
		_ = r.MultipartForm.RemoveAll()
	}
}

// TerminalFormularStart: POST /terminal/formular/start (doc, ref_…)
func (h *Handler) TerminalFormularStart(w http.ResponseWriter, r *http.Request) {
	pr, p, _, ok := h.formTermWrite(w, r)
	if !ok {
		return
	}
	defer formTermCleanup(pr)
	doc, rev, def, st := h.formFillDoc(pr, pr.PostFormValue("doc"))
	if st != 0 {
		terminalWizSend(w, http.StatusNotFound, terminalWizReply{Error: formTermNoDoc})
		return
	}
	ref, note := h.formPickRef(pr, def)
	if note != "" {
		terminalWizSend(w, http.StatusUnprocessableEntity, terminalWizReply{Error: formStartMsg(note, "de")})
		return
	}
	id, status, msg := h.formDraftCreate(pr, doc, rev, def, ref, nil)
	if status != 0 {
		terminalWizSend(w, status, terminalWizReply{Error: msg})
		return
	}
	rep, err := h.formTermState(pr, p, id)
	if err != nil {
		terminalWizSend(w, http.StatusInternalServerError, terminalWizReply{Error: h.errText(pr, err)})
		return
	}
	formTermSend(w, http.StatusOK, rep)
}

// TerminalFormularSave: POST /terminal/formular/speichern (id, version, f_…, p_…, del_…) – nach jedem Schritt.
func (h *Handler) TerminalFormularSave(w http.ResponseWriter, r *http.Request) {
	pr, p, _, ok := h.formTermWrite(w, r)
	if !ok {
		return
	}
	defer formTermCleanup(pr)
	id := pr.PostFormValue("id")
	fi, err := h.formTermLoad(pr, id)
	if err != nil || fi == nil {
		terminalWizSend(w, http.StatusNotFound, terminalWizReply{Error: formTermGoneMsg})
		return
	}
	photos, probs := h.formPrepPhotos(pr.Context(), pr, document.SchemaOf(fi.Def))
	res := h.formInstStore(pr, id, false, false, photos, probs)
	if res.Err != nil {
		terminalWizSend(w, http.StatusInternalServerError, terminalWizReply{Error: h.errText(pr, res.Err)})
		return
	}
	if res.Conflict {
		terminalWizSend(w, http.StatusConflict, terminalWizReply{Reload: true, Error: formTermChanged})
		return
	}
	rep, err := h.formTermState(pr, p, id)
	if err != nil {
		terminalWizSend(w, http.StatusInternalServerError, terminalWizReply{Error: h.errText(pr, err)})
		return
	}
	for _, x := range res.Problems {
		rep.Problems = append(rep.Problems, x.Text)
	}
	formTermSend(w, http.StatusOK, rep)
}

// TerminalFormularSign: POST /terminal/formular/unterschrift (id, version, key, png) – wie am PC (FormInstSign).
func (h *Handler) TerminalFormularSign(w http.ResponseWriter, r *http.Request) {
	pr, _, _, ok := h.formTermWrite(w, r)
	if !ok {
		return
	}
	defer formTermCleanup(pr)
	rc := chi.RouteContext(pr.Context())
	if rc == nil {
		http.NotFound(w, r)
		return
	}
	rc.URLParams.Add("id", pr.PostFormValue("id"))
	h.FormInstSign(w, pr)
}

// TerminalFormularSubmit: POST /terminal/formular/abgeben (id, version, f_…, once) – genau einmal je Kennung.
func (h *Handler) TerminalFormularSubmit(w http.ResponseWriter, r *http.Request) {
	pr, _, uid, ok := h.formTermWrite(w, r)
	if !ok {
		return
	}
	defer formTermCleanup(pr)
	id := pr.PostFormValue("id")
	h.terminalWizOnce(w, pr, uid, id, "Schon abgegeben.", func(run *terminalOnceRun) (int, terminalWizReply) {
		terminalOnceWriting(pr.Context())
		res := h.formInstStore(pr, id, false, true, nil, nil)
		switch {
		case res.Err != nil:
			return http.StatusInternalServerError, terminalWizReply{Step: "pruefen", Error: h.errText(pr, res.Err)}
		case res.Conflict:
			return http.StatusConflict, terminalWizReply{Step: "pruefen", Reload: true, Error: formTermChanged}
		case !res.Submit:
			texts := make([]string, 0, len(res.Problems))
			for _, x := range res.Problems {
				texts = append(texts, x.Text)
			}
			return http.StatusUnprocessableEntity, terminalWizReply{Step: "pruefen", Reload: true, Error: strings.Join(texts, " ")}
		}
		msg := "Formular abgegeben – danke."
		if res.NoCopy {
			msg = "Formular abgegeben. Die Kopie am Bezug wurde nicht abgelegt."
		}
		return http.StatusOK, terminalWizReply{OK: true, Message: msg}
	})
}
