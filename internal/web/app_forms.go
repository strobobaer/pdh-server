package web

// D9d Teil 2: Ausfüllformulare in der PDH-App. Wege (Beschreibung für die App: docs/app-formulare-api.md):
//
//	GET  /api/app/v1/forms                                  Vorlagen samt Feldern für den Offline-Speicher
//	PUT  /api/app/v1/forms/instances/{id}                   Entwurf anlegen oder ändern
//	PUT  /api/app/v1/forms/instances/{id}/files/{fileID}    Foto oder Unterschrift
//	POST /api/app/v1/forms/instances/{id}/submit            abgeben
//
// Es gibt keinen zweiten Schreibweg: angelegt, gespeichert, unterschrieben und abgegeben wird mit denselben Funktionen
// wie am PC (formDraftCreate, formInstStore, formSignStore). Für die App kommt hinzu:
//   - {id} und {fileID} vergibt das Telefon. Sie gelten nur zusammen mit der Person bzw. der Instanz, sind nie der
//     Schlüssel des Servers, und Fremdes antwortet wie Unbekanntes (404).
//   - Jeder Weg lässt sich nach einem Verbindungsabbruch wiederholen, ohne doppelt zu wirken.
//   - Zusätzlich zu forms.view gilt das Recht app.forms an der Abteilung der Instanz; unter der Sperre der Instanz
//     werden Schalter, Recht, Bezug (samt Anlage im Bau) und bei der Abgabe der Rückzug der Vorlage geprüft.

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/modules/document"
	"pdh/internal/modules/protocol"
)

const (
	appFormsWritePath   = "/api/app/v1/forms/"
	appFormFileReadTime = 5 * time.Minute
	appFormDocsMax      = 500
	msgFormAppRight     = "Dir fehlt das Recht „Formulare in der App ausfüllen“."
	msgFormAppGone      = "Diesen Entwurf gibt es nicht."
	msgFormAppInput     = "Die Angaben sind nicht lesbar."
	msgFormAppConflict  = "Dieses Formular wurde inzwischen auf einem anderen Gerät geändert."
	msgFormAppClosed    = "Dieses Formular lässt sich nicht mehr ändern."
	msgFormAppWithdrawn = "Die Vorlage wurde zurückgezogen. Der Entwurf bleibt erhalten, kann aber nicht abgegeben werden."
	msgFormAppOff       = "Ausfüllformulare sind ausgeschaltet."
)

var (
	errFormAppDisabled  = errors.New("formular-app: ausgeschaltet")
	errFormAppDenied    = errors.New("formular-app: kein Recht")
	errFormAppWithdrawn = errors.New("formular-app: Vorlage zurückgezogen")
)

// AppAuthFormFile ist AppAuth mit der Größengrenze eines Fotos (nur für den Datei-Weg).
func (h *Handler) AppAuthFormFile(next http.Handler) http.Handler {
	return h.appAuthLimit(next, document.MaxPhotoBytes, appFormFileReadTime)
}

// formAppGuard: die Regeln, die für die App zusätzlich gelten – unter der Sperre der Instanz, unmittelbar vor dem
// Schreiben. Aufgerufen von formInstStore und formSignStore.
func (h *Handler) formAppGuard(ctx context.Context, tx pgx.Tx, r *http.Request, fi *formInst, submit bool) error {
	if !h.fillEnabled(ctx) {
		return errFormAppDisabled
	}
	if !h.hasPermRec(r, permAppForms, formInstRef, fi.ID) {
		return errFormAppDenied
	}
	if fi.RefKind != "" { // Bezug noch sichtbar, Anlage nicht im Bau gesperrt
		if _, ok := h.formRefResolve(r, fi.RefKind, fi.RefArt, fi.RefID); !ok {
			return errFormAppDenied
		}
	}
	if !submit {
		return nil
	}
	var live bool
	if err := tx.QueryRow(ctx, `SELECT archived_at IS NULL AND current_revision_id IS NOT NULL FROM documents WHERE id = $1::uuid FOR SHARE`,
		fi.DocID).Scan(&live); err != nil {
		return err
	}
	if !live {
		return errFormAppWithdrawn
	}
	return nil
}

// ── Antworten ───────────────────────────────────────────────────────────────

func (h *Handler) appFormErr(w http.ResponseWriter, r *http.Request, status int, code, msg string) {
	appJSONErr(w, status, code, tr(h.requestLang(r), msg))
}

// appFormBroken: technischer Fehler – vorübergehend, die App versucht es später noch einmal.
func (h *Handler) appFormBroken(w http.ResponseWriter, r *http.Request, err error) {
	componentLog("app").Error().Err(err).Msg("app: formulare")
	appJSONErr(w, http.StatusServiceUnavailable, "app_unavailable", h.errText(r, err))
}

// appFormStoreErr ordnet die Fehler der Speicherfunktionen den Codes der App zu.
func (h *Handler) appFormStoreErr(w http.ResponseWriter, r *http.Request, fi *formInst, cid string, err error) {
	switch {
	case errors.Is(err, errFormAppDisabled):
		h.appFormErr(w, r, http.StatusNotFound, "app_forms_disabled", msgFormAppOff)
	case errors.Is(err, errFormAppDenied):
		h.appFormErr(w, r, http.StatusForbidden, "app_no_permission", msgFormAppRight)
	case errors.Is(err, errFormAppWithdrawn):
		h.appFormCurrent(w, r, fi.ID, cid, http.StatusConflict, "app_form_withdrawn", msgFormAppWithdrawn, nil)
	default:
		h.appFormBroken(w, r, err)
	}
}

// appFormCurrent: Fehler samt aktuellem Stand (nur für eigene Formulare, die die Person noch sehen darf).
func (h *Handler) appFormCurrent(w http.ResponseWriter, r *http.Request, id, cid string, status int, code, msg string, probs []document.FillProblem) {
	fi, err := formInstLoad(r.Context(), h.db, id, false)
	if err != nil {
		h.appFormBroken(w, r, err)
		return
	}
	if !h.formInstCanView(r, fi) {
		h.appFormErr(w, r, http.StatusForbidden, "app_no_permission", msgFormAppRight)
		return
	}
	state, err := h.appFormState(r.Context(), fi, cid)
	if err != nil {
		h.appFormBroken(w, r, err)
		return
	}
	out := map[string]any{"error": tr(h.requestLang(r), msg), "code": code, "current": state}
	if probs != nil {
		out["problems"] = h.appFormProblems(r, probs)
	}
	terminalJSON(w, status, out)
}

// appFormReply: 200 mit dem aktuellen Stand und den Zusätzen aus extra.
func (h *Handler) appFormReply(w http.ResponseWriter, r *http.Request, id, cid string, extra map[string]any) {
	fi, err := formInstLoad(r.Context(), h.db, id, false)
	if err != nil {
		h.appFormBroken(w, r, err)
		return
	}
	if !h.formInstCanView(r, fi) {
		h.appFormErr(w, r, http.StatusForbidden, "app_no_permission", msgFormAppRight)
		return
	}
	state, err := h.appFormState(r.Context(), fi, cid)
	if err != nil {
		h.appFormBroken(w, r, err)
		return
	}
	for k, v := range extra {
		state[k] = v
	}
	terminalJSON(w, http.StatusOK, state)
}

func (h *Handler) appFormProblems(r *http.Request, probs []document.FillProblem) []map[string]string {
	out := []map[string]string{}
	for _, p := range probs {
		out = append(out, map[string]string{"key": p.Key, "text": tr(h.requestLang(r), p.Text)})
	}
	return out
}

// appFormState: der Stand eines eigenen Formulars, wie die App ihn kennt.
func (h *Handler) appFormState(ctx context.Context, fi *formInst, cid string) (map[string]any, error) {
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
	files := []map[string]any{}
	for _, a := range atts {
		id := a.ClientID
		if id == "" {
			id = a.ID
		}
		files = append(files, map[string]any{"id": id, "server_id": a.ID, "key": a.Key, "kind": a.Kind, "sha256": a.ClientSha, "size": a.Size})
	}
	sigs := []map[string]any{}
	for _, s := range signs {
		x := map[string]any{"key": s.Key, "signer": s.Name, "signed_at": s.At.Format(time.RFC3339)}
		if s.DeviceAt != nil {
			x["device_signed_at"] = s.DeviceAt.Format(time.RFC3339)
		}
		sigs = append(sigs, x)
	}
	var ref any
	if fi.RefKind != "" {
		ref = map[string]string{"kind": fi.RefKind, "art": fi.RefArt, "id": fi.RefID, "label": fi.RefLabel}
	}
	return map[string]any{"instance_id": fi.ID, "client_id": cid, "document_id": fi.DocID, "revision": fi.Rev, "state": fi.State,
		"version": fi.Version, "ref": ref, "answers": answers, "files": files, "signatures": sigs, "updated_at": fi.UpdatedAt.Format(time.RFC3339)}, nil
}

// appFormsGate: Schalter, App-Recht und Ansichtsrecht.
func (h *Handler) appFormsGate(w http.ResponseWriter, r *http.Request) bool {
	switch {
	case appDevice(r) == nil || getUser(r) == nil:
		h.appFormErr(w, r, http.StatusUnauthorized, "app_unauthorized", "Nicht angemeldet")
	case !h.fillEnabled(r.Context()):
		h.appFormErr(w, r, http.StatusNotFound, "app_forms_disabled", msgFormAppOff)
	case !h.hasPerm(r, permAppForms) || !h.formsAny(r, permFormsView):
		h.appFormErr(w, r, http.StatusForbidden, "app_no_permission", msgFormAppRight)
	default:
		return true
	}
	return false
}

// appFormOwn: der eigene Entwurf zur Kennung des Telefons; (nil, nil), wenn es keinen gibt.
func (h *Handler) appFormOwn(ctx context.Context, userID, cid string) (*formInst, error) {
	var id string
	err := h.db.QueryRow(ctx, `SELECT id::text FROM form_instances WHERE created_by = $1::uuid AND app_client_id = $2::uuid`, userID, cid).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	fi, err := formInstLoad(ctx, h.db, id, false)
	if errors.Is(err, pgx.ErrNoRows) { // eben verworfen
		return nil, nil
	}
	return fi, err
}

func appFormID(r *http.Request, name string) (string, bool) {
	id := strings.ToLower(chi.URLParam(r, name))
	return id, isUUIDString(id)
}

// appFormValues übersetzt die Antworten der App in die Eingaben, die auch die Seite am PC schickt. Fotos und
// Unterschriften kommen nur über den Datei-Weg; unbekannte Schlüssel werden genannt und nicht gespeichert.
func appFormValues(schema document.FillSchema, answers map[string]any) (url.Values, []string, error) {
	out := url.Values{}
	known := map[string]bool{}
	for _, in := range schema.Inputs {
		known[in.Key] = true
		if in.Type == protocol.ElInPhoto || in.Type == protocol.ElInSign {
			continue
		}
		name := document.FieldPrefix + in.Key
		var add func(v any) bool
		add = func(v any) bool {
			switch x := v.(type) {
			case nil:
			case string:
				out.Add(name, x)
			case float64:
				out.Add(name, strconv.FormatFloat(x, 'f', -1, 64))
			case bool:
				if x {
					out.Add(name, "1")
				}
			case []any:
				for _, e := range x {
					if s, ok := e.(string); !ok || !add(s) {
						return false
					}
				}
			case map[string]any: // Bezugsfeld {id,label}
				id, ok := x["id"].(string)
				if !ok {
					return false
				}
				out.Add(name, id)
			default:
				return false
			}
			return true
		}
		if !add(answers[in.Key]) {
			return nil, nil, errors.New("antwort nicht lesbar")
		}
	}
	ignored := []string{}
	for k := range answers {
		if !known[k] {
			ignored = append(ignored, k)
		}
	}
	slices.Sort(ignored)
	return out, ignored, nil
}

// appFormRequest: die Anfrage mit den Eingaben als Formular (für die gemeinsamen Funktionen der Seite am PC).
func appFormRequest(r *http.Request, values url.Values) *http.Request {
	rr := r.Clone(r.Context())
	rr.PostForm, rr.Form = values, values
	return rr
}

// appFormStore ruft formInstStore mit der erwarteten Version.
func (h *Handler) appFormStore(r *http.Request, id string, version int, values url.Values, auto, submit bool, photos []fillPhoto) fillStoreResult {
	v := url.Values{}
	for k, x := range values {
		v[k] = x
	}
	v.Set("version", strconv.Itoa(version))
	return h.formInstStore(appFormRequest(r, v), id, auto, submit, photos, nil)
}

// appFormStored: die gespeicherten Antworten als Eingaben (für Datei-Weg und Abgabe).
func (h *Handler) appFormStored(ctx context.Context, fi *formInst) (url.Values, map[string]any, error) {
	answers, err := formInstAnswers(ctx, h.db, fi.ID)
	if err != nil {
		return nil, nil, err
	}
	values, _, err := appFormValues(document.SchemaOf(fi.Def), answers)
	return values, answers, err
}

// appFormSame: ändert dieser Stand etwas? (Wiederholung nach einem Verbindungsabbruch schreibt nicht.)
func (h *Handler) appFormSame(r *http.Request, fi *formInst, values url.Values, remove []string) (bool, []document.FillProblem, error) {
	ctx := r.Context()
	stored, err := formInstAnswers(ctx, h.db, fi.ID)
	if err != nil {
		return false, nil, err
	}
	atts, err := formInstAtts(ctx, h.db, fi.ID)
	if err != nil {
		return false, nil, err
	}
	for _, a := range atts {
		if a.Kind == "photo" && (slices.Contains(remove, a.ID) || (a.ClientID != "" && slices.Contains(remove, a.ClientID))) {
			return false, nil, nil
		}
	}
	answers, probs := h.formReadAnswers(r, document.SchemaOf(fi.Def), values)
	a, err := json.Marshal(answers)
	if err != nil {
		return false, nil, err
	}
	b, err := json.Marshal(stored)
	if err != nil {
		return false, nil, err
	}
	return string(a) == string(b), probs, nil
}

// ── Vorlagen ────────────────────────────────────────────────────────────────

type appFormDoc struct {
	ID           string                `json:"id"`
	Number       string                `json:"number"`
	Name         string                `json:"name"`
	Revision     int                   `json:"revision"`
	BaseRevision int                   `json:"base_revision,omitempty"`
	Fingerprint  string                `json:"fingerprint"`
	Department   string                `json:"department,omitempty"`
	Refs         map[string]string     `json:"refs"`
	Fields       []document.InputEntry `json:"fields"`
}

type appFormOption struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// AppFormsAPI: GET /api/app/v1/forms – freigegebene Ausfüllformulare, die die Person ausfüllen darf, samt Feldern und
// Auswahllisten für den Offline-Speicher.
func (h *Handler) AppFormsAPI(w http.ResponseWriter, r *http.Request) {
	if !h.appFormsGate(w, r) {
		return
	}
	ctx := r.Context()
	store := h.docStore()
	list, err := store.List(ctx, h.db, document.Filter{Kind: string(document.KindFormFill), Limit: appFormDocsMax, NoSlides: true})
	if err != nil {
		h.appFormBroken(w, r, err)
		return
	}
	forms := []appFormDoc{}
	kinds := map[string]bool{}
	for _, doc := range list {
		if doc.CurrentRev <= 0 || !h.formsHas(r, permFormsView, doc) {
			continue
		}
		rev, err := store.Revision(ctx, h.db, doc.ID, doc.CurrentRev)
		if err != nil {
			h.appFormBroken(w, r, err)
			return
		}
		def, err := store.EffectiveDef(ctx, h.db, doc, rev)
		if err != nil {
			h.appFormBroken(w, r, err)
			return
		}
		base, err := store.CurrentBaseRev(ctx, h.db, doc.ID)
		if err != nil {
			h.appFormBroken(w, r, err)
			return
		}
		schema := document.SchemaOf(def)
		forms = append(forms, appFormDoc{ID: doc.ID, Number: doc.Number, Name: doc.Name, Revision: rev.Rev, BaseRevision: base,
			Fingerprint: rev.Fingerprint, Department: doc.DepartmentName, Refs: schema.Refs, Fields: schema.Inputs})
		for k, mode := range schema.Refs {
			if mode != document.RefNone && k != document.RefRecord {
				kinds[k] = true
			}
		}
		for _, in := range schema.Inputs {
			if in.Type == protocol.ElInRef {
				kinds[in.Ref] = true
			}
		}
	}
	options := map[string][]appFormOption{}
	for k := range kinds {
		if k == document.RefAsset {
			opts, err := h.appFormAssets(r)
			if err != nil {
				h.appFormBroken(w, r, err)
				return
			}
			options[k] = opts
			continue
		}
		opts := []appFormOption{}
		for _, o := range h.formRefChoices(r, k) {
			opts = append(opts, appFormOption{o.Value, o.Label})
		}
		options[k] = opts
	}
	terminalJSON(w, http.StatusOK, map[string]any{"forms": forms, "ref_options": options, "server_time": time.Now().Format(time.RFC3339),
		"limits": map[string]int{"max_photos": document.MaxFormPhotos, "max_photo_bytes": document.MaxPhotoBytes,
			"max_form_photo_bytes": document.MaxFormPhotoSize, "max_sign_bytes": document.MaxSignBytes, "max_text": document.MaxAnswerText}})
}

// appFormAssets: Anlagen für den Bezug (Pfad wie bei /assets) nach der zentralen Sichtregel (Abteilung und Bau-Sperre).
// Ob die Auswahl gilt, prüft der Server beim Senden noch einmal (formRefResolve).
func (h *Handler) appFormAssets(r *http.Request) ([]appFormOption, error) {
	out := []appFormOption{}
	if !h.hasPerm(r, "infrastructure.view") {
		return out, nil
	}
	ctx := r.Context()
	u := getUser(r)
	scope, err := h.deptScopeForErr(ctx, u.ID, string(u.Role))
	if err != nil {
		return nil, err
	}
	cond, args := sightInfraCond(scope, "t", 0)
	if cond != "" {
		cond = " WHERE " + cond
	}
	args = append(args, appAssetsMax)
	rows, err := h.db.Query(ctx, `
		WITH RECURSIVE tree AS (
			SELECT id, name::text AS path FROM infrastructure WHERE parent_id IS NULL AND hidden_at IS NULL
			UNION ALL
			SELECT c.id, tree.path || ' › ' || c.name FROM infrastructure c JOIN tree ON c.parent_id = tree.id WHERE c.hidden_at IS NULL
		)
		SELECT t.infrastructure_id::text, t.path FROM (SELECT id AS infrastructure_id, path FROM tree) t`+cond+`
		 ORDER BY t.path, t.infrastructure_id
		 LIMIT $`+strconv.Itoa(len(args)), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var o appFormOption
		if err := rows.Scan(&o.ID, &o.Label); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// ── Entwurf ─────────────────────────────────────────────────────────────────

type appFormBody struct {
	DocumentID   string         `json:"document_id"`
	Revision     int            `json:"revision"`
	BaseRevision int            `json:"base_revision"`
	Version      int            `json:"version"`
	Ref          *appFormRef    `json:"ref"`
	Answers      map[string]any `json:"answers"`
	RemoveFiles  []string       `json:"remove_files"`
}

type appFormRef struct {
	Kind string `json:"kind"`
	Art  string `json:"art"`
	ID   string `json:"id"`
}

// appFormCreate legt den Entwurf zur Kennung cid an; nil: die Antwort ist schon geschrieben.
func (h *Handler) appFormCreate(w http.ResponseWriter, r *http.Request, cid string, in appFormBody) *formInst {
	ctx := r.Context()
	u := getUser(r)
	bad := func(msg string) *formInst {
		h.appFormErr(w, r, http.StatusUnprocessableEntity, "app_invalid_input", msg)
		return nil
	}
	store := h.docStore()
	gone := func() *formInst {
		h.appFormErr(w, r, http.StatusNotFound, "app_not_found", "Dieses Formular gibt es nicht.")
		return nil
	}
	if !isUUIDString(in.DocumentID) {
		return gone()
	}
	doc, err := store.Get(ctx, h.db, in.DocumentID)
	if err != nil || doc.Kind != string(document.KindFormFill) || !h.formsHas(r, permFormsView, doc) {
		return gone()
	}
	// Auch eine inzwischen abgelöste oder zurückgezogene Fassung: offline Begonnenes geht nicht verloren.
	rev, err := store.Revision(ctx, h.db, doc.ID, in.Revision)
	if err != nil || rev.ReleasedAt == nil {
		return bad("Diese Fassung des Formulars gibt es nicht.")
	}
	def, err := store.EffectiveDefAt(ctx, h.db, doc, rev, in.BaseRevision)
	if err != nil {
		return bad("Diese Fassung des Formulars gibt es nicht.")
	}
	if _, _, err := appFormValues(document.SchemaOf(def), in.Answers); err != nil {
		return bad(msgFormAppInput)
	}
	values := url.Values{}
	if x := in.Ref; x != nil && x.Kind != "" {
		switch {
		case x.Kind == document.RefRecord:
			values.Set("ref_record", x.Art+":"+x.ID)
		case slices.Contains(document.FillRefKinds, x.Kind):
			values.Set("ref_"+x.Kind, x.ID)
		default:
			return bad(formStartMsg("refnone", "de"))
		}
	}
	rr := appFormRequest(r, values)
	ref, note := h.formPickRef(rr, def)
	if note != "" {
		return bad(formStartMsg(note, "de"))
	}
	dev := appDevice(r)
	var label string
	if err := h.db.QueryRow(ctx, `SELECT COALESCE(label, '') FROM app_devices WHERE id = $1::uuid`, dev.ID).Scan(&label); err != nil {
		h.appFormBroken(w, r, err)
		return nil
	}
	_, status, msg := h.formDraftCreate(rr, doc, rev, def, ref, &formAppOrigin{ClientID: cid, DeviceID: dev.ID, Label: label})
	switch {
	case status == http.StatusForbidden:
		appJSONErr(w, status, "app_no_permission", msg)
		return nil
	case status != 0:
		appJSONErr(w, http.StatusServiceUnavailable, "app_unavailable", msg)
		return nil
	}
	fi, err := h.appFormOwn(ctx, u.ID, cid)
	if err != nil || fi == nil {
		h.appFormBroken(w, r, errors.Join(errors.New("entwurf nach dem anlegen nicht lesbar"), err))
		return nil
	}
	return fi
}

// AppFormPutAPI: PUT /api/app/v1/forms/instances/{id} – Entwurf anlegen (version 0) oder ändern.
func (h *Handler) AppFormPutAPI(w http.ResponseWriter, r *http.Request) {
	if !h.appFormsGate(w, r) {
		return
	}
	ctx := r.Context()
	cid, ok := appFormID(r, "id")
	var in appFormBody
	if !ok || json.NewDecoder(r.Body).Decode(&in) != nil || in.Version < 0 {
		h.appFormErr(w, r, http.StatusUnprocessableEntity, "app_invalid_input", msgFormAppInput)
		return
	}
	fi, err := h.appFormOwn(ctx, getUser(r).ID, cid)
	if err != nil {
		h.appFormBroken(w, r, err)
		return
	}
	if fi == nil {
		if in.Version != 0 || appIsReplay(r) { // verworfen: ein alter Stand legt nichts neu an
			h.appFormErr(w, r, http.StatusNotFound, "app_not_found", msgFormAppGone)
			return
		}
		if fi = h.appFormCreate(w, r, cid, in); fi == nil {
			return
		}
	}
	appSetResult(r, formInstRef, fi.ID)
	if appIsReplay(r) {
		h.appFormReply(w, r, fi.ID, cid, nil)
		return
	}
	if fi.State != fiDraft {
		h.appFormCurrent(w, r, fi.ID, cid, http.StatusConflict, "app_form_closed", msgFormAppClosed, nil)
		return
	}
	if !h.formInstMayFill(r, fi) || !h.hasPermRec(r, permAppForms, formInstRef, fi.ID) {
		h.appFormErr(w, r, http.StatusForbidden, "app_no_permission", msgFormAppRight)
		return
	}
	if (in.DocumentID != "" && !strings.EqualFold(in.DocumentID, fi.DocID)) || (in.Revision != 0 && in.Revision != fi.Rev) ||
		(in.Ref != nil && (in.Ref.Kind != fi.RefKind || !strings.EqualFold(in.Ref.ID, fi.RefID) || (fi.RefKind == document.RefRecord && in.Ref.Art != fi.RefArt))) {
		h.appFormErr(w, r, http.StatusUnprocessableEntity, "app_invalid_input", "Formular, Fassung und Bezug eines Entwurfs lassen sich nicht ändern.")
		return
	}
	var values url.Values
	ignored := []string{}
	if in.Answers == nil { // nur Fotos entfernen: die Antworten bleiben
		values, _, err = h.appFormStored(ctx, fi)
	} else {
		values, ignored, err = appFormValues(document.SchemaOf(fi.Def), in.Answers)
	}
	if err != nil {
		h.appFormErr(w, r, http.StatusUnprocessableEntity, "app_invalid_input", msgFormAppInput)
		return
	}
	remove := []string{}
	for _, id := range in.RemoveFiles {
		remove = append(remove, strings.ToLower(id))
	}
	reply := func(probs []document.FillProblem, reset []string) {
		if reset == nil {
			reset = []string{}
		}
		h.appFormReply(w, r, fi.ID, cid, map[string]any{"problems": h.appFormProblems(r, probs), "ignored_keys": ignored, "sign_reset": reset})
	}
	same, probs, err := h.appFormSame(r, fi, values, remove)
	if err != nil {
		h.appFormBroken(w, r, err)
		return
	}
	if same {
		reply(probs, nil)
		return
	}
	version := in.Version
	if version == 0 && fi.Version == 1 { // eben angelegt (auch wenn der erste Versuch danach abbrach)
		version = 1
	}
	if len(remove) > 0 {
		atts, err := formInstAtts(ctx, h.db, fi.ID)
		if err != nil {
			h.appFormBroken(w, r, err)
			return
		}
		for _, a := range atts {
			if a.Kind == "photo" && (slices.Contains(remove, a.ID) || (a.ClientID != "" && slices.Contains(remove, a.ClientID))) {
				values.Set("del_"+a.ID, "1")
			}
		}
	}
	res := h.appFormStore(r, fi.ID, version, values, true, false, nil)
	switch {
	case res.Err != nil:
		h.appFormStoreErr(w, r, fi, cid, res.Err)
	case res.Conflict:
		h.appFormConflict(w, r, fi.ID, cid, values, remove, reply)
	default:
		reply(res.Problems, res.Signs)
	}
}

// appFormConflict: der Stand hat sich geändert. Stimmt er schon mit dem Gesendeten überein (gleichzeitige Wiederholung),
// ist das ein Erfolg; sonst 409 mit dem Stand.
func (h *Handler) appFormConflict(w http.ResponseWriter, r *http.Request, id, cid string, values url.Values, remove []string,
	reply func([]document.FillProblem, []string)) {
	fi, err := formInstLoad(r.Context(), h.db, id, false)
	if errors.Is(err, pgx.ErrNoRows) {
		h.appFormErr(w, r, http.StatusNotFound, "app_not_found", msgFormAppGone)
		return
	}
	if err != nil {
		h.appFormBroken(w, r, err)
		return
	}
	if fi.State != fiDraft {
		h.appFormCurrent(w, r, id, cid, http.StatusConflict, "app_form_closed", msgFormAppClosed, nil)
		return
	}
	same, probs, err := h.appFormSame(r, fi, values, remove)
	if err != nil {
		h.appFormBroken(w, r, err)
		return
	}
	if same {
		reply(probs, nil)
		return
	}
	h.appFormCurrent(w, r, id, cid, http.StatusConflict, "app_version_conflict", msgFormAppConflict, nil)
}

// ── Fotos und Unterschrift ──────────────────────────────────────────────────

// appFormFileDone: liegt diese Datei schon? done: die Antwort ist geschrieben (200 Wiederholung oder 409).
func (h *Handler) appFormFileDone(w http.ResponseWriter, r *http.Request, fi *formInst, cid, fid, key, kind, sum string, extra map[string]any) (done bool) {
	atts, err := formInstAtts(r.Context(), h.db, fi.ID)
	if err != nil {
		h.appFormBroken(w, r, err)
		return true
	}
	for _, a := range atts {
		if a.ClientID != fid {
			continue
		}
		if a.Key != key || a.Kind != kind || a.ClientSha != sum {
			h.appFormCurrent(w, r, fi.ID, cid, http.StatusConflict, "app_file_conflict", "Unter dieser Kennung liegt schon eine andere Datei.", nil)
			return true
		}
		h.appFormReply(w, r, fi.ID, cid, extra)
		return true
	}
	return false
}

// AppFormFileAPI: PUT /api/app/v1/forms/instances/{id}/files/{fileID}?key=&kind=photo|sign&version=[&device_time=]
// Der Körper ist die Datei selbst.
func (h *Handler) AppFormFileAPI(w http.ResponseWriter, r *http.Request) {
	if !h.appFormsGate(w, r) {
		return
	}
	ctx := r.Context()
	bad := func(msg string) { h.appFormErr(w, r, http.StatusUnprocessableEntity, "app_invalid_input", msg) }
	cid, ok := appFormID(r, "id")
	fid, ok2 := appFormID(r, "fileID")
	q := r.URL.Query()
	key, kind := q.Get("key"), q.Get("kind")
	version, verr := strconv.Atoi(q.Get("version"))
	if !ok || !ok2 || (kind != "photo" && kind != "sign") || verr != nil || version < 1 {
		bad(msgFormAppInput)
		return
	}
	var deviceAt *time.Time
	if s := q.Get("device_time"); s != "" && kind == "sign" {
		t, err := time.Parse(time.RFC3339, s)
		if err != nil || t.Year() < 2000 || t.Year() > 2200 {
			bad("Die Uhrzeit des Geräts ist nicht lesbar.")
			return
		}
		deviceAt = &t
	}
	fi, err := h.appFormOwn(ctx, getUser(r).ID, cid)
	if err != nil {
		h.appFormBroken(w, r, err)
		return
	}
	if fi == nil {
		h.appFormErr(w, r, http.StatusNotFound, "app_not_found", msgFormAppGone)
		return
	}
	appSetResult(r, formInstRef, fi.ID)
	data, err := io.ReadAll(r.Body)
	if err != nil {
		bad(msgFormAppInput)
		return
	}
	max := document.MaxPhotoBytes
	if kind == "sign" {
		max = document.MaxSignBytes
	}
	if len(data) > max {
		h.appFormErr(w, r, http.StatusRequestEntityTooLarge, "app_too_large", "Die Datei ist zu groß.")
		return
	}
	if appIsReplay(r) {
		h.appFormReply(w, r, fi.ID, cid, map[string]any{"duplicate": true})
		return
	}
	if !h.formInstCanView(r, fi) {
		h.appFormErr(w, r, http.StatusForbidden, "app_no_permission", msgFormAppRight)
		return
	}
	sum := sha256Hex(data)
	duplicate := map[string]any{"duplicate": true}
	if h.appFormFileDone(w, r, fi, cid, fid, key, kind, sum, duplicate) {
		return
	}
	if fi.State != fiDraft {
		h.appFormCurrent(w, r, fi.ID, cid, http.StatusConflict, "app_form_closed", msgFormAppClosed, nil)
		return
	}
	if !h.formInstMayFill(r, fi) || !h.hasPermRec(r, permAppForms, formInstRef, fi.ID) {
		h.appFormErr(w, r, http.StatusForbidden, "app_no_permission", msgFormAppRight)
		return
	}
	if version != fi.Version {
		h.appFormCurrent(w, r, fi.ID, cid, http.StatusConflict, "app_version_conflict", msgFormAppConflict, nil)
		return
	}
	schema := document.SchemaOf(fi.Def)
	want := protocol.ElInPhoto
	if kind == "sign" {
		want = protocol.ElInSign
	}
	i := slices.IndexFunc(schema.Inputs, func(in document.InputEntry) bool { return in.Key == key && in.Type == want })
	if i < 0 {
		bad("Dieses Feld gibt es nicht.")
		return
	}
	field := schema.Inputs[i]
	reject := func(text string) {
		h.appFormCurrent(w, r, fi.ID, cid, http.StatusUnprocessableEntity, "app_file_rejected", text, nil)
	}
	// later: nach einem Fehlschlag kann dieselbe Datei gleichzeitig angekommen sein
	conflicted := func() {
		if !h.appFormFileDone(w, r, fi, cid, fid, key, kind, sum, duplicate) {
			h.appFormCurrent(w, r, fi.ID, cid, http.StatusConflict, "app_version_conflict", msgFormAppConflict, nil)
		}
	}
	if kind == "sign" {
		if http.DetectContentType(data) != "image/png" {
			reject("Die Unterschrift ist nicht lesbar.")
			return
		}
		clean, err := flattenSignature(data)
		if errors.Is(err, errSignTooEmpty) {
			reject("Die Unterschrift ist leer oder fast leer. Bitte unterschreibe im Feld.")
			return
		}
		if err != nil || len(clean) > document.MaxSignBytes {
			reject("Die Unterschrift ist nicht lesbar.")
			return
		}
		_, fail := h.formSignStore(r, fi.ID, key, clean, version, formSignApp{ClientID: fid, ClientSha: sum, DeviceAt: deviceAt})
		switch {
		case fail == nil:
			h.appFormReply(w, r, fi.ID, cid, map[string]any{"duplicate": false})
		case fail.Status == http.StatusBadRequest:
			reject(fail.Msg)
		case fail.Status == http.StatusNotFound:
			h.appFormErr(w, r, http.StatusForbidden, "app_no_permission", msgFormAppRight)
		case fail.Status == http.StatusConflict:
			conflicted()
		default:
			if !h.appFormFileDone(w, r, fi, cid, fid, key, kind, sum, duplicate) {
				h.appFormStoreErr(w, r, fi, cid, fail.Err)
			}
		}
		return
	}
	atts, err := formInstAtts(ctx, h.db, fi.ID)
	if err != nil {
		h.appFormBroken(w, r, err)
		return
	}
	inField, photos, bytes := 0, 0, 0
	for _, a := range atts {
		if a.Kind == "photo" {
			photos++
			bytes += a.Size
			if a.Key == key {
				inField++
			}
		}
	}
	switch {
	case inField >= field.MaxPhotos:
		reject("Mehr Fotos sind nicht erlaubt.")
		return
	case photos >= document.MaxFormPhotos:
		reject("Ein Formular hat höchstens 10 Fotos.")
		return
	}
	clean, ct, text := formPrepPhoto(ctx, data)
	if text != "" {
		reject(text)
		return
	}
	if bytes+len(clean) > document.MaxFormPhotoSize {
		reject("Die Fotos sind zusammen größer als 60 MB.")
		return
	}
	values, _, err := h.appFormStored(ctx, fi)
	if err != nil {
		h.appFormBroken(w, r, err)
		return
	}
	res := h.appFormStore(r, fi.ID, version, values, false, false, []fillPhoto{{Key: key, Label: field.Label,
		Name: photoName("foto", ct), CT: ct, Data: clean, ClientID: fid, ClientSha: sum}})
	switch {
	case res.Err != nil:
		h.appFormStoreErr(w, r, fi, cid, res.Err)
	case res.Conflict:
		conflicted()
	default:
		reset := res.Signs
		if reset == nil {
			reset = []string{}
		}
		if h.appFormFileDone(w, r, fi, cid, fid, key, kind, sum, map[string]any{"duplicate": false, "sign_reset": reset}) {
			return
		}
		reject("Das Foto ließ sich nicht speichern.")
	}
}

// ── Abgeben ─────────────────────────────────────────────────────────────────

// AppFormSubmitAPI: POST /api/app/v1/forms/instances/{id}/submit – genau einmal.
func (h *Handler) AppFormSubmitAPI(w http.ResponseWriter, r *http.Request) {
	if !h.appFormsGate(w, r) {
		return
	}
	ctx := r.Context()
	cid, ok := appFormID(r, "id")
	var in struct {
		Version int `json:"version"`
	}
	if !ok || json.NewDecoder(r.Body).Decode(&in) != nil {
		h.appFormErr(w, r, http.StatusUnprocessableEntity, "app_invalid_input", msgFormAppInput)
		return
	}
	fi, err := h.appFormOwn(ctx, getUser(r).ID, cid)
	if err != nil {
		h.appFormBroken(w, r, err)
		return
	}
	if fi == nil {
		h.appFormErr(w, r, http.StatusNotFound, "app_not_found", msgFormAppGone)
		return
	}
	appSetResult(r, formInstRef, fi.ID)
	if appIsReplay(r) {
		h.appFormReply(w, r, fi.ID, cid, map[string]any{"already": true})
		return
	}
	if fi.State != fiDraft {
		h.appFormReply(w, r, fi.ID, cid, map[string]any{"already": true})
		return
	}
	if !h.formInstMayFill(r, fi) || !h.hasPermRec(r, permAppForms, formInstRef, fi.ID) {
		h.appFormErr(w, r, http.StatusForbidden, "app_no_permission", msgFormAppRight)
		return
	}
	var live bool
	if err := h.db.QueryRow(ctx, `SELECT archived_at IS NULL AND current_revision_id IS NOT NULL FROM documents WHERE id = $1::uuid`, fi.DocID).Scan(&live); err != nil {
		h.appFormBroken(w, r, err)
		return
	}
	if !live {
		h.appFormStoreErr(w, r, fi, cid, errFormAppWithdrawn)
		return
	}
	if in.Version != fi.Version {
		h.appFormCurrent(w, r, fi.ID, cid, http.StatusConflict, "app_version_conflict", msgFormAppConflict, nil)
		return
	}
	values, answers, err := h.appFormStored(ctx, fi)
	if err != nil {
		h.appFormBroken(w, r, err)
		return
	}
	atts, err := formInstAtts(ctx, h.db, fi.ID)
	if err != nil {
		h.appFormBroken(w, r, err)
		return
	}
	signs, err := formInstSigns(ctx, h.db, fi.ID)
	if err != nil {
		h.appFormBroken(w, r, err)
		return
	}
	incomplete := func(probs []document.FillProblem) {
		h.appFormCurrent(w, r, fi.ID, cid, http.StatusUnprocessableEntity, "app_form_incomplete", "Bitte prüfe die markierten Felder.", probs)
	}
	// Unvollständiges gar nicht erst schreiben: die Version bleibt, die App kann gleich ergänzen.
	if probs := document.CheckAnswers(document.SchemaOf(fi.Def), answers, formInstExtra(atts, signs), true); len(probs) > 0 {
		incomplete(probs)
		return
	}
	res := h.appFormStore(r, fi.ID, in.Version, values, true, true, nil)
	switch {
	case res.Err != nil:
		h.appFormStoreErr(w, r, fi, cid, res.Err)
	case res.Conflict:
		cur, err := formInstLoad(ctx, h.db, fi.ID, false)
		switch {
		case err != nil:
			h.appFormBroken(w, r, err)
		case cur.State != fiDraft: // gleichzeitig abgegeben
			h.appFormReply(w, r, fi.ID, cid, map[string]any{"already": true})
		default:
			h.appFormCurrent(w, r, fi.ID, cid, http.StatusConflict, "app_version_conflict", msgFormAppConflict, nil)
		}
	case !res.Submit:
		incomplete(res.Problems)
	default:
		h.appFormReply(w, r, fi.ID, cid, map[string]any{"already": false, "no_copy": res.NoCopy})
	}
}

// loadListFormDrafts: Widget „Meine Formular-Entwürfe“ – dieselbe Sicht wie die Liste auf der Seite „Ausfüllformulare“.
func loadListFormDrafts(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	r, err := h.areaRequest(ctx, uid, permFormsView)
	if r == nil || err != nil || !h.fillEnabled(ctx) {
		return []listItem(nil), err
	}
	lang := ctxLang(ctx)
	var out []listItem
	for _, d := range h.formMyDrafts(r) {
		if len(out) == widgetRows {
			break
		}
		it := listItem{Icon: "ti-forms", Title: d.Number + " · " + d.Name, Sub: joinSub(d.Ref, d.When), URL: "/forms/instances/" + d.ID,
			Badge: tr(lang, "Entwurf"), BadgeClass: "b-gray"}
		if d.App {
			it.Badge = tr(lang, "App")
		}
		out = append(out, it)
	}
	return out, nil
}

