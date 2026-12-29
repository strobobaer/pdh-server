package web

// Ausfüllformulare D9b: Ausfüllseite, Abgabe, Liste und Detail der ausgefüllten Formulare.
// Routen (alle am Schalter forms.fill.enabled):
//   GET  /forms/{id}/new                  Bezug wählen
//   POST /forms/{id}/start                Entwurf anlegen (forms.view an der Abteilung des Bezugs)
//   GET  /forms/instances                 Liste (meine / alle ausgefüllten)
//   GET  /forms/instances/{id}            Ausfüllseite (eigener Entwurf) oder Ansicht (abgegeben, storniert)
//   POST /forms/instances/{id}/save       Antworten und Fotos speichern, mit act=submit abgeben
//   POST /forms/instances/{id}/sign       Unterschrift (frisch gezeichnet) übernehmen oder entfernen
//   POST /forms/instances/{id}/discard    Entwurf verwerfen
//   POST /forms/instances/{id}/void       Stornieren (forms.admin, mit Grund)
//   GET  /forms/instances/{id}/pdf        PDF der abgegebenen Instanz
//   GET  /forms/instances/{id}/att/{att}  Foto oder Unterschrift
// Die Schemata der freigegebenen Revision gelten allein auf dem Server: Feldschlüssel, Bedingungen und Pflicht prüft er
// selbst. Eine abgegebene Instanz ändert nichts mehr (Auslöser der Migration 423); Berichtigen = Stornieren + neu.

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/users"
	"pdh/internal/modules/attachments"
	"pdh/internal/modules/document"
	"pdh/internal/modules/protocol"
	"pdh/pkg/database"
)

const (
	formMaxBody   = document.MaxFormPhotoSize + 4<<20
	formMaxVoid   = 500
	formListLimit = 200
	formSignMaxW  = 1600
	formSignMaxH  = 800
)

// formNotes: feste Kennzeichen für Hinweise nach dem Weiterleiten (kein freier Text in der Adresse).
var formNotes = map[string]string{
	"saved":     "Gespeichert.",
	"submitted": "Das Formular ist abgegeben. Das PDF liegt bereit.",
	"submittednocopy": "Das Formular ist abgegeben. Das PDF liegt bereit. Eine Kopie am Bezug wurde nicht abgelegt, weil dir dort das Recht dafür fehlt.",
	"signreset":       "Gespeichert. Die Angaben haben sich nach dem Unterschreiben geändert – bitte unterschreibe neu.",
	"voided":    "Das Formular ist storniert.",
	"discarded": "Der Entwurf ist verworfen.",
	"noreason":  "Bitte gib einen Grund für das Stornieren an.",
}

type fillOpt struct {
	Value, Label string
	Chosen       bool
}

// fillFieldView: ein Eingabefeld für die Seiten (Ausfüllen und Ansehen).
type fillFieldView struct {
	Key, Name, Type, Label, Help, Unit string
	Value, Display                     string
	Required, Multiline, Multi         bool
	Checked, Hidden                    bool
	Min, Max                           string
	Options                            []fillOpt
	Photos                             []fiAtt
	MaxPhotos                          int
	Sign                               *fiSign
	ShowKey, ShowOp, ShowValue         string
	RefKind, RefLabel                  string
	Err                                string
}

type fillPageData struct {
	BaseData
	Inst           *formInst
	Fields         []fillFieldView
	Problems       []document.FillProblem
	Msg, Note      string
	Done, Total    int
	Editable       bool
	CanVoid        bool
	CanPDF         bool
	PhotosLeft     int
	CameraHint     bool
	StateLabel     string
	StateClass     string
	SubmittedStamp string
	History        []fillEvent // Verlauf eines in der App begonnenen Formulars
}

// fillEvent: ein Schritt im Verlauf. When ist die Serverzeit, DeviceTime die Uhrzeit laut Telefon.
type fillEvent struct {
	Text, Who, When, Device, DeviceTime string
}

// formHistory: Verlauf für ein Formular aus der App (Anlegen, Unterschriften, Abgabe, Storno), nach Serverzeit.
func formHistory(fi *formInst, signs []fiSign) []fillEvent {
	stamp := func(t time.Time) string { return t.In(time.Local).Format("02.01.2006 15:04") }
	type at struct {
		t time.Time
		e fillEvent
	}
	list := []at{{fi.CreatedAt, fillEvent{Text: "Angelegt in der App", Who: fi.CreatedName, Device: fi.AppDevice}}}
	schema := document.SchemaOf(fi.Def)
	for _, s := range signs {
		ev := fillEvent{Text: "Unterschrieben", Who: s.Name + " · " + formInputLabel(schema, s.Key)}
		if s.DeviceAt != nil {
			ev.DeviceTime = stamp(*s.DeviceAt)
		}
		list = append(list, at{s.At, ev})
	}
	if fi.SubmittedAt != nil {
		list = append(list, at{*fi.SubmittedAt, fillEvent{Text: "Abgegeben", Who: fi.SubmittedName}})
	}
	if fi.VoidAt != nil {
		list = append(list, at{*fi.VoidAt, fillEvent{Text: "Storniert", Who: fi.VoidName}})
	}
	slices.SortStableFunc(list, func(a, b at) int { return a.t.Compare(b.t) })
	out := make([]fillEvent, len(list))
	for i, x := range list {
		out[i] = x.e
		out[i].When = stamp(x.t)
	}
	return out
}

func (h *Handler) formsGuard(w http.ResponseWriter, r *http.Request) bool {
	if !h.fillEnabled(r.Context()) {
		http.NotFound(w, r)
		return false
	}
	if !h.formsAny(r, permFormsView) {
		http.Error(w, tr(h.requestLang(r), "Dir fehlt das Recht „Formulare lesen und verwenden“."), http.StatusForbidden)
		return false
	}
	return true
}

// formInstFor lädt die Instanz aus dem Pfad und prüft die Sicht (unbekannt und nicht sichtbar: gleich 404).
func (h *Handler) formInstFor(w http.ResponseWriter, r *http.Request, edit bool) (*formInst, bool) {
	if !h.formsGuard(w, r) {
		return nil, false
	}
	id := chi.URLParam(r, "id")
	if !isUUIDString(id) {
		http.NotFound(w, r)
		return nil, false
	}
	fi, err := formInstLoad(r.Context(), h.db, id, false)
	if errors.Is(err, pgx.ErrNoRows) {
		http.NotFound(w, r)
		return nil, false
	}
	if err != nil {
		componentLog("formulare").Warn().Err(err).Msg("ausgefülltes formular lesen")
		http.Error(w, tr(h.requestLang(r), "Das Formular konnte gerade nicht gelesen werden."), http.StatusInternalServerError)
		return nil, false
	}
	if !h.formInstCanView(r, fi) {
		http.NotFound(w, r)
		return nil, false
	}
	if edit && !h.formInstEditable(r, fi) {
		http.Error(w, tr(h.requestLang(r), "Dieses Formular lässt sich nicht mehr ändern."), http.StatusConflict)
		return nil, false
	}
	return fi, true
}

// ── Bezug wählen und starten ─────────────────────────────────────────────────

type fillNewData struct {
	BaseData
	DocID, DocNumber, DocName string
	Kinds                     []fillNewKind
	Err                       string
	AnyRequired               bool
}

type fillNewKind struct {
	Kind, Label string
	Required    bool
	Options     []fillOpt
	Picker      bool
}

// formLoadFillDoc: das Dokument samt freigegebener Revision und wirksamer Definition; Sicht wie in der Liste.
func (h *Handler) formLoadFillDoc(r *http.Request) (*document.Document, *document.Revision, document.Definition, int) {
	return h.formFillDoc(r, chi.URLParam(r, "id"))
}

func (h *Handler) formFillDoc(r *http.Request, id string) (*document.Document, *document.Revision, document.Definition, int) {
	if !isUUIDString(id) {
		return nil, nil, document.Definition{}, http.StatusNotFound
	}
	doc, err := h.docStore().Get(r.Context(), h.db, id)
	if err != nil || !h.formFillable(r, doc) {
		return nil, nil, document.Definition{}, http.StatusNotFound
	}
	if doc.CurrentRev <= 0 {
		return nil, nil, document.Definition{}, http.StatusConflict
	}
	rev, err := h.docStore().Revision(r.Context(), h.db, doc.ID, doc.CurrentRev)
	if err != nil {
		return nil, nil, document.Definition{}, http.StatusInternalServerError
	}
	def, err := h.docStore().EffectiveDef(r.Context(), h.db, doc, rev)
	if err != nil {
		return nil, nil, document.Definition{}, http.StatusInternalServerError
	}
	return doc, rev, def, 0
}

func (h *Handler) formDocStatus(w http.ResponseWriter, r *http.Request, st int) {
	switch st {
	case http.StatusConflict:
		http.Error(w, tr(h.requestLang(r), "Dieses Formular ist noch nicht freigegeben."), st)
	case http.StatusInternalServerError:
		http.Error(w, tr(h.requestLang(r), "Das Formular konnte gerade nicht gelesen werden."), st)
	default:
		http.NotFound(w, r)
	}
}

// FormFillNew: GET /forms/{id}/new – Bezug wählen (ohne Bezug-Einstellung startet das Formular gleich).
func (h *Handler) FormFillNew(w http.ResponseWriter, r *http.Request) {
	if !h.formsGuard(w, r) {
		return
	}
	doc, _, def, st := h.formLoadFillDoc(r)
	if st != 0 {
		h.formDocStatus(w, r, st)
		return
	}
	d := fillNewData{BaseData: h.baseData(r, "formfill", "Formular ausfüllen", "Formular ausfüllen"), DocID: doc.ID, DocNumber: doc.Number, DocName: doc.Name}
	d.Err = formStartMsg(r.URL.Query().Get("note"), d.Lang)
	for _, k := range document.FillRefKinds {
		mode := def.Fill.RefMode(k)
		if mode == document.RefNone || k == document.RefRecord {
			continue
		}
		fk := fillNewKind{Kind: k, Label: tr(d.Lang, docRefLabels[k]), Required: mode == document.RefRequired}
		if mode == document.RefRequired {
			d.AnyRequired = true
		}
		if k == document.RefAsset {
			fk.Picker = true
		} else {
			fk.Options = h.formRefChoices(r, k)
		}
		d.Kinds = append(d.Kinds, fk)
	}
	if def.Fill.RefMode(document.RefRecord) == document.RefRequired {
		d.AnyRequired = true
	}
	h.render(w, "forms_new", d)
}

func formStartMsg(note, lang string) string {
	switch note {
	case "refneeded":
		return tr(lang, "Bitte wähle den Bezug des Formulars.")
	case "refbad":
		return tr(lang, "Diesen Bezug gibt es nicht oder du darfst ihn nicht verwenden.")
	case "refmany":
		return tr(lang, "Bitte wähle nur einen Bezug.")
	case "refnone":
		return tr(lang, "Dieses Formular hat keinen Bezug dieser Art.")
	}
	return ""
}

// formPickRef liest den gewählten Bezug aus der Anfrage. note != "": Fehlerkennzeichen.
func (h *Handler) formPickRef(r *http.Request, def document.Definition) (formRef, string) {
	var chosen []formRef
	for _, k := range []string{document.RefAsset, document.RefGauge, document.RefPerson, document.RefStorage} {
		if v := strings.TrimSpace(r.FormValue("ref_" + k)); v != "" {
			chosen = append(chosen, formRef{Kind: k, ID: v})
		}
	}
	if v := strings.TrimSpace(r.FormValue("ref_record")); v != "" {
		art, id, ok := strings.Cut(v, ":")
		if !ok {
			return formRef{}, "refbad"
		}
		chosen = append(chosen, formRef{Kind: document.RefRecord, Art: art, ID: id})
	}
	if len(chosen) > 1 {
		return formRef{}, "refmany"
	}
	if len(chosen) == 0 {
		for _, k := range document.FillRefKinds {
			if def.Fill.RefMode(k) == document.RefRequired {
				return formRef{}, "refneeded"
			}
		}
		return formRef{}, ""
	}
	c := chosen[0]
	if def.Fill.RefMode(c.Kind) == document.RefNone {
		return formRef{}, "refnone"
	}
	ref, ok := h.formRefResolve(r, c.Kind, c.Art, c.ID)
	if !ok {
		return formRef{}, "refbad"
	}
	return ref, ""
}

// FormFillStart: POST /forms/{id}/start – legt den Entwurf an. Bindung an die jetzt freigegebene Revision.
func (h *Handler) FormFillStart(w http.ResponseWriter, r *http.Request) {
	if !h.formsGuard(w, r) {
		return
	}
	doc, rev, def, st := h.formLoadFillDoc(r)
	if st != 0 {
		h.formDocStatus(w, r, st)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, tr(h.requestLang(r), "Die Anfrage war nicht lesbar."), http.StatusBadRequest)
		return
	}
	ref, note := h.formPickRef(r, def)
	if note != "" {
		http.Redirect(w, r, "/forms/"+doc.ID+"/new?note="+note, http.StatusSeeOther)
		return
	}
	id, status, msg := h.formDraftCreate(r, doc, rev, def, ref, nil)
	if status != 0 {
		http.Error(w, msg, status)
		return
	}
	http.Redirect(w, r, "/forms/instances/"+id, http.StatusSeeOther)
}

// formAppOrigin: Herkunft eines Entwurfs aus der App. ClientID hat das Telefon vergeben.
type formAppOrigin struct {
	ClientID, DeviceID, Label string
	BaseRev                   int // am Gerät geladene Fassung der Firmenvorlage (0 = aktuelle)
}

// formDraftCreate legt den Entwurf der angemeldeten Person an (Seite am PC, Terminal und App). status != 0: Fehler mit
// Text. Mit app gilt zusätzlich „Formulare in der App ausfüllen“, und dieselbe Kennung des Telefons legt nie zweimal an:
// dann kommt die Kennung des vorhandenen Entwurfs zurück.
func (h *Handler) formDraftCreate(r *http.Request, doc *document.Document, rev *document.Revision, def document.Definition, ref formRef, app *formAppOrigin) (string, int, string) {
	u := getUser(r)
	ctx := r.Context()
	dept := h.formInstDept(ctx, ref, u.ID)
	// Das Recht gilt an der Abteilung der künftigen Instanz: vor dem Anlegen prüfen, damit nie ein Entwurf ohne Recht entsteht.
	if !h.hasPermDept(r, permFormsView, dept) {
		return "", http.StatusForbidden, tr(h.requestLang(r), "Dir fehlt das Recht „Formulare lesen und verwenden“.")
	}
	var origin formAppOrigin
	if app != nil {
		if !h.hasPermDept(r, permAppForms, dept) {
			return "", http.StatusForbidden, tr(h.requestLang(r), msgFormAppRight)
		}
		origin = *app
	}
	// Abgeleitete Vorlage: die wirksame Definition hängt auch an der Fassung der Firmenvorlage – der gespeicherte
	// Fingerabdruck richtet sich nach ihr (unverändert = der der Revision), die Basisfassung steht dabei.
	failed := func(err error) (string, int, string) {
		componentLog("formulare").Warn().Err(err).Msg("formular anlegen")
		return "", http.StatusInternalServerError, h.errText(r, err)
	}
	var err error
	fp, baseRev := rev.Fingerprint, 0
	if doc.BaseID != "" {
		// Basisfassung einmal bestimmen: Definition, Nummer und Fingerabdruck gehören zusammen
		if baseRev = origin.BaseRev; baseRev <= 0 {
			if baseRev, err = h.docStore().CurrentBaseRev(ctx, h.db, doc.ID); err == nil {
				def, err = h.docStore().EffectiveDefAt(ctx, h.db, doc, rev, baseRev)
			}
			if err != nil {
				return failed(err)
			}
		}
		if fp, err = document.RevFingerprint(def, rev.Overlay); err != nil {
			return failed(err)
		}
	}
	defJSON, err := json.Marshal(def)
	if err != nil {
		return "", http.StatusInternalServerError, tr(h.requestLang(r), "Das Formular konnte nicht angelegt werden.")
	}
	if app != nil {
		rr, done, err := h.appTx(r)
		if err != nil {
			return failed(err)
		}
		defer done()
		r, ctx = rr, rr.Context()
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return failed(err)
	}
	defer tx.Rollback(ctx)
	var id string
	err = tx.QueryRow(ctx, `INSERT INTO form_instances (document_id, revision, doc_fingerprint, definition, created_by, created_name, department_id,
		ref_kind, ref_art, ref_id, ref_label, app_client_id, app_device_id, app_device_label, base_revision)
		VALUES ($1::uuid, $2, $3, $4::jsonb, $5::uuid, $6, NULLIF($7,'')::uuid, NULLIF($8,''), NULLIF($9,''), NULLIF($10,'')::uuid, $11,
		NULLIF($12,'')::uuid, NULLIF($13,'')::uuid, NULLIF($14,''), NULLIF($15, 0))
		ON CONFLICT (created_by, app_client_id) WHERE app_client_id IS NOT NULL DO NOTHING RETURNING id::text`,
		doc.ID, rev.Rev, fp, string(defJSON), u.ID, userFullName(r), dept, ref.Kind, ref.Art, ref.ID, ref.Label,
		origin.ClientID, origin.DeviceID, origin.Label, baseRev).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) && origin.ClientID != "" { // gleichzeitig oder schon früher angelegt
		err = tx.QueryRow(ctx, `SELECT id::text FROM form_instances WHERE created_by = $1::uuid AND app_client_id = $2::uuid`, u.ID, origin.ClientID).Scan(&id)
	}
	if err != nil {
		return failed(err)
	}
	if ref.Kind == "record" { // der Vorgang kann inzwischen gelöscht sein; beim Einfügen hat die Buchung darauf gewartet
		if err := attachments.CheckTarget(ctx, tx, ref.Art, ref.ID); database.IsRefusal(err) {
			return "", http.StatusConflict, h.errText(r, err)
		} else if err != nil {
			return failed(err)
		}
	}
	if app != nil { // die Anlage kann seit der Bezugsprüfung in den Bauzustand gewechselt sein
		err = h.formAppSiteCheck(ctx, tx, r, ref.Kind, ref.Art, ref.ID, nil)
		if errors.Is(err, errFormAppDenied) {
			return "", http.StatusForbidden, tr(h.requestLang(r), msgFormAppRight)
		}
		if err != nil {
			return failed(err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return failed(err)
	}
	return id, 0, ""
}

// formRefChoices: Auswahlliste für gauge, person, storage, part – nur Einträge, die die Person sehen darf (höchstens 100).
func (h *Handler) formRefChoices(r *http.Request, kind string) []fillOpt {
	ctx := r.Context()
	var out []fillOpt
	add := func(sql string, ok func(id string) bool) {
		rows, err := h.db.Query(ctx, sql)
		if err != nil {
			return
		}
		defer rows.Close()
		for rows.Next() {
			var id, label string
			if rows.Scan(&id, &label) != nil {
				continue
			}
			if ok == nil || ok(id) {
				out = append(out, fillOpt{Value: id, Label: label})
			}
		}
	}
	switch kind {
	case document.RefGauge:
		add(`SELECT id::text, number || ' ' || name FROM gauges WHERE hidden_at IS NULL ORDER BY number LIMIT 100`,
			func(id string) bool { return h.gaugeCan(r, permGaugesView, id) })
	case document.RefStorage:
		add(`SELECT id::text, name FROM storage_nodes WHERE active ORDER BY name LIMIT 100`,
			func(id string) bool { return h.hasPermRec(r, "inventory.view", "storage", id) })
	case "part":
		add(`SELECT id::text, name FROM spare_parts WHERE hidden_at IS NULL ORDER BY name LIMIT 100`,
			func(id string) bool { return h.hasPermRec(r, "inventory.view", "part", id) })
	case document.RefPerson:
		all, ids := h.peopleSight(r)
		u := getUser(r)
		add(`SELECT id::text, TRIM(first_name || ' ' || last_name) FROM users WHERE active ORDER BY last_name, first_name LIMIT 300`,
			func(id string) bool { return all || ids[id] || (u != nil && id == u.ID) })
	}
	return out
}

// ── Seiten ───────────────────────────────────────────────────────────────────

// formFieldViews baut die Felder aus Schema, Antworten, Fotos und Unterschriften.
func (h *Handler) formFieldViews(r *http.Request, fi *formInst, answers map[string]any, atts []fiAtt, signs []fiSign, lang string) []fillFieldView {
	schema := document.SchemaOf(fi.Def)
	extra := formInstExtra(atts, signs)
	vis := document.Visible(schema, answers, extra)
	var out []fillFieldView
	for _, in := range schema.Inputs {
		v := fillFieldView{Key: in.Key, Name: document.FieldPrefix + in.Key, Type: in.Type, Label: in.Label, Help: in.Help, Unit: in.Unit,
			Required: in.Required, Multiline: in.Multiline, Multi: in.Multi, MaxPhotos: in.MaxPhotos, Hidden: !vis[in.Key]}
		if c := in.ShowIf; c != nil {
			v.ShowKey, v.ShowOp, v.ShowValue = document.FieldPrefix+c.Key, c.Op, c.Value
		}
		if in.Min != nil {
			v.Min = strconv.FormatFloat(*in.Min, 'f', -1, 64)
		}
		if in.Max != nil {
			v.Max = strconv.FormatFloat(*in.Max, 'f', -1, 64)
		}
		a := answers[in.Key]
		switch in.Type {
		case protocol.ElInText:
			v.Value = document.AnswerString(a)
			v.Display = v.Value
		case protocol.ElInNumber:
			if f, ok := a.(float64); ok {
				v.Value = strconv.FormatFloat(f, 'f', -1, 64)
				v.Display = strings.ReplaceAll(v.Value, ".", ",")
				if in.Unit != "" {
					v.Display += " " + in.Unit
				}
			}
		case protocol.ElInDate:
			v.Value = document.AnswerString(a)
			v.Display = v.Value
			if d, err := time.Parse("2006-01-02", v.Value); err == nil {
				v.Display = d.Format("02.01.2006")
			}
		case protocol.ElInChoice:
			chosen := map[string]bool{}
			switch x := a.(type) {
			case string:
				chosen[x] = true
			case []any:
				for _, e := range x {
					chosen[document.AnswerString(e)] = true
				}
			}
			var shown []string
			for _, o := range in.Options {
				v.Options = append(v.Options, fillOpt{Value: o, Label: o, Chosen: chosen[o]})
				if chosen[o] {
					shown = append(shown, o)
				}
			}
			v.Display = strings.Join(shown, ", ")
		case protocol.ElInCheck:
			v.Checked = a == true
			if v.Checked {
				v.Display = tr(lang, "Ja")
			} else {
				v.Display = tr(lang, "Nein")
			}
		case protocol.ElInRef:
			v.RefKind = in.Ref
			if m, ok := a.(map[string]any); ok {
				v.Value, _ = m["id"].(string)
				v.RefLabel, _ = m["label"].(string)
				v.Display = v.RefLabel
			}
			if in.Ref != document.RefAsset {
				v.Options = h.formRefChoices(r, in.Ref)
				for i := range v.Options {
					v.Options[i].Chosen = v.Options[i].Value == v.Value
				}
			}
		case protocol.ElInPhoto:
			for _, at := range atts {
				if at.Kind == "photo" && at.Key == in.Key {
					v.Photos = append(v.Photos, at)
				}
			}
			v.Display = strconv.Itoa(len(v.Photos))
		case protocol.ElInSign:
			for i := range signs {
				if signs[i].Key == in.Key {
					v.Sign = &signs[i]
				}
			}
		}
		out = append(out, v)
	}
	return out
}

func (h *Handler) formPageData(r *http.Request, fi *formInst, probs []document.FillProblem, msg string) (fillPageData, error) {
	ctx := r.Context()
	answers, err := formInstAnswers(ctx, h.db, fi.ID)
	if err != nil {
		return fillPageData{}, err
	}
	atts, err := formInstAtts(ctx, h.db, fi.ID)
	if err != nil {
		return fillPageData{}, err
	}
	signs, err := formInstSigns(ctx, h.db, fi.ID)
	if err != nil {
		return fillPageData{}, err
	}
	d := fillPageData{BaseData: h.baseData(r, "formfill", "Ausgefülltes Formular", "Ausgefülltes Formular"), Inst: fi, Problems: probs, Msg: msg}
	d.Fields = h.formFieldViews(r, fi, answers, atts, signs, d.Lang)
	d.Editable = h.formInstEditable(r, fi)
	d.Done, d.Total = document.Progress(document.SchemaOf(fi.Def), answers, formInstExtra(atts, signs))
	d.Note = formNotes[r.URL.Query().Get("note")]
	if d.Note != "" {
		d.Note = tr(d.Lang, d.Note)
	}
	for i := range d.Fields {
		for _, p := range probs {
			if p.Key == d.Fields[i].Key && d.Fields[i].Err == "" {
				d.Fields[i].Err = p.Text
			}
		}
	}
	switch fi.State {
	case fiDraft:
		d.StateLabel, d.StateClass = tr(d.Lang, "Entwurf"), "badge-warn"
	case fiSubmitted:
		d.StateLabel, d.StateClass = tr(d.Lang, "Abgegeben"), "badge-ok"
	default:
		d.StateLabel, d.StateClass = tr(d.Lang, "Storniert"), "badge-error"
	}
	if fi.SubmittedAt != nil {
		d.SubmittedStamp = fi.SubmittedAt.In(time.Local).Format("02.01.2006 15:04")
	}
	if fi.FromApp {
		d.History = formHistory(fi, signs)
	}
	d.CanVoid = fi.State == fiSubmitted && h.hasPermRec(r, permFormsAdmin, formInstRef, fi.ID)
	d.CanPDF = fi.State != fiDraft && (formInstOwner(r, fi) || h.hasPermRec(r, permFormsPrint, formInstRef, fi.ID))
	return d, nil
}

func formInstOwner(r *http.Request, fi *formInst) bool {
	u := getUser(r)
	return u != nil && u.ID == fi.CreatedBy
}

// FormInstPage: GET /forms/instances/{id}.
func (h *Handler) FormInstPage(w http.ResponseWriter, r *http.Request) {
	fi, ok := h.formInstFor(w, r, false)
	if !ok {
		return
	}
	d, err := h.formPageData(r, fi, nil, "")
	if err != nil {
		componentLog("formulare").Warn().Err(err).Msg("formularseite lesen")
		http.Error(w, tr(h.requestLang(r), "Das Formular konnte gerade nicht gelesen werden."), http.StatusInternalServerError)
		return
	}
	d.CameraHint = true
	h.render(w, "forms_instance", d)
}

// ── Liste ────────────────────────────────────────────────────────────────────

type fillInstRow struct {
	ID, Number, Name, State, StateLabel, StateClass, Person, Dept, Ref, When string
	App                                                                       bool // in der PDH-App begonnen
}

type fillInstList struct {
	BaseData
	Rows   []fillInstRow
	View   string
	Q      string
	State  string
	More   bool
	Err    string
	CanAll bool
}

// FormInstList: GET /forms/instances – meine Formulare (auch Entwürfe) oder alle abgegebenen, die die Person sehen darf.
func (h *Handler) FormInstList(w http.ResponseWriter, r *http.Request) {
	if !h.formsGuard(w, r) {
		return
	}
	d := fillInstList{BaseData: h.baseData(r, "formfill", "Ausgefüllte Formulare", "Ausgefüllte Formulare"),
		View: r.URL.Query().Get("v"), Q: strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q"))), State: r.URL.Query().Get("state")}
	if d.View != "all" {
		d.View = "mine"
	}
	d.CanAll = true
	sql, args := h.formInstListQuery(r, d.View, d.State, d.Q)
	rows, err := h.db.Query(r.Context(), sql, args...)
	if err != nil {
		componentLog("formulare").Warn().Err(err).Msg("formularliste")
		d.Err = h.errText(r, err)
		h.render(w, "forms_instances", d)
		return
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var row fillInstRow
		var at time.Time
		var by string
		if err := rows.Scan(&row.ID, &row.Number, &row.Name, &row.State, &row.Person, &row.Dept, &row.Ref, &at, &by, &row.App); err != nil {
			d.Err = h.errText(r, err)
			break
		}
		if n++; n > formListLimit {
			d.More = true
			break
		}
		row.When = at.In(time.Local).Format("02.01.2006 15:04")
		switch row.State {
		case fiDraft:
			row.StateLabel, row.StateClass = tr(d.Lang, "Entwurf"), "badge-warn"
		case fiSubmitted:
			row.StateLabel, row.StateClass = tr(d.Lang, "Abgegeben"), "badge-ok"
		default:
			row.StateLabel, row.StateClass = tr(d.Lang, "Storniert"), "badge-error"
		}
		if row.Dept == "" {
			row.Dept = tr(d.Lang, "Alle Abteilungen")
		}
		d.Rows = append(d.Rows, row)
	}
	h.render(w, "forms_instances", d)
}

// ── Speichern und Abgeben ────────────────────────────────────────────────────

// fillStoreResult: Ergebnis von formInstStore.
type fillStoreResult struct {
	Problems []document.FillProblem
	Conflict bool
	Submit   bool // abgegeben
	Err      error
	Version  int      // neuer Stand, in derselben Transaktion erzeugt
	Signs    []string // Felder, deren Unterschrift ungültig wurde (Antworten oder Fotos haben sich geändert)
	NoCopy   bool     // die Kopie am Bezug wurde nicht abgelegt (kein Recht dort)
}

// formRefAnswer prüft die Auswahl eines Bezugsfeldes und liefert die Antwort {id,label}.
func (h *Handler) formRefAnswer(r *http.Request, kind, id string) (map[string]any, bool) {
	if kind == "part" {
		if !isUUIDString(id) || !h.hasPermRec(r, "inventory.view", "part", id) {
			return nil, false
		}
		var label string
		err := h.db.QueryRow(r.Context(), `SELECT name FROM spare_parts WHERE id = $1::uuid`, id).Scan(&label)
		formDBNote(r.Context(), err)
		if err != nil || label == "" {
			return nil, false
		}
		return map[string]any{"id": id, "label": label}, true
	}
	ref, ok := h.formRefResolve(r, kind, "", id)
	if !ok {
		return nil, false
	}
	return map[string]any{"id": ref.ID, "label": ref.Label}, true
}

// formReadAnswers liest die Eingaben nach dem Schema und prüft die Auswahl der Bezugsfelder (Recht und Vorhandensein).
func (h *Handler) formReadAnswers(r *http.Request, schema document.FillSchema, values url.Values) (map[string]any, []document.FillProblem) {
	answers, probs := document.ParseForm(schema, func(n string) []string { return values[n] })
	for _, in := range schema.Inputs {
		if in.Type != protocol.ElInRef {
			continue
		}
		raw, has := answers[in.Key].(string)
		if !has {
			continue
		}
		if a, ok := h.formRefAnswer(r, in.Ref, raw); ok {
			answers[in.Key] = a
		} else {
			delete(answers, in.Key)
			probs = append(probs, document.FillProblem{Key: in.Key, Text: "„" + in.Label + "“: Diesen Eintrag gibt es nicht oder du darfst ihn nicht verwenden."})
		}
	}
	return answers, probs
}

// FormInstSave: POST /forms/instances/{id}/save.
func (h *Handler) FormInstSave(w http.ResponseWriter, r *http.Request) {
	fi, ok := h.formInstFor(w, r, true)
	if !ok {
		return
	}
	auto := r.Header.Get("X-PDH-Auto") != ""
	r.Body = http.MaxBytesReader(w, r.Body, formMaxBody)
	if err := r.ParseMultipartForm(32 << 20); err != nil && !errors.Is(err, http.ErrNotMultipart) {
		http.Error(w, tr(h.requestLang(r), "Die Eingaben oder Fotos sind zu groß."), http.StatusRequestEntityTooLarge)
		return
	}
	if r.MultipartForm != nil {
		defer r.MultipartForm.RemoveAll()
	}
	// Fotos zuerst aufbereiten (ohne Transaktion und ohne Sperre), dann speichern
	var photos []fillPhoto
	var prepProbs []document.FillProblem
	if !auto {
		photos, prepProbs = h.formPrepPhotos(r.Context(), r, document.SchemaOf(fi.Def))
	}
	res := h.formInstStore(r, fi.ID, auto, !auto && r.PostFormValue("act") == "submit", photos, prepProbs)
	lang := h.requestLang(r)
	if auto {
		if res.Err != nil || res.Conflict {
			code, msg := http.StatusConflict, tr(lang, "Dieses Formular wurde inzwischen auf einem anderen Gerät geändert. Bitte lade die Seite neu.")
			if res.Err != nil {
				code, msg = http.StatusInternalServerError, h.errText(r, res.Err)
			}
			http.Error(w, msg, code)
			return
		}
		out := map[string]any{"ok": len(res.Problems) == 0, "version": res.Version}
		if len(res.Signs) > 0 {
			out["signReset"] = res.Signs
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		if len(res.Problems) > 0 {
			// Beanstandungen als solche melden (der Entwurf ist mit den gültigen Angaben gespeichert, die Version steht)
			var texts []string
			for _, p := range res.Problems {
				texts = append(texts, tr(lang, p.Text))
			}
			out["problems"] = texts
			w.WriteHeader(http.StatusUnprocessableEntity)
		}
		_ = json.NewEncoder(w).Encode(out)
		return
	}
	if res.Err == nil && !res.Conflict && len(res.Problems) == 0 {
		note := "saved"
		switch {
		case res.Submit && res.NoCopy:
			note = "submittednocopy"
		case res.Submit:
			note = "submitted"
		case len(res.Signs) > 0:
			note = "signreset"
		}
		http.Redirect(w, r, "/forms/instances/"+fi.ID+"?note="+note, http.StatusSeeOther)
		return
	}
	// Fehler: die Seite noch einmal zeigen, mit dem, was gespeichert ist
	fresh, err := formInstLoad(r.Context(), h.db, fi.ID, false)
	if err != nil {
		http.Error(w, h.errText(r, err), http.StatusInternalServerError)
		return
	}
	msg := ""
	status := http.StatusUnprocessableEntity
	switch {
	case res.Conflict:
		msg, status = tr(lang, "Dieses Formular wurde inzwischen auf einem anderen Gerät geändert. Die Seite zeigt den gespeicherten Stand."), http.StatusConflict
	case res.Err != nil:
		msg, status = h.errText(r, res.Err), http.StatusInternalServerError
	case len(res.Problems) > 0 && fresh.State == fiDraft:
		msg = tr(lang, "Bitte prüfe die markierten Felder.")
	}
	d, err := h.formPageData(r, fresh, res.Problems, msg)
	if err != nil {
		http.Error(w, h.errText(r, err), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(status)
	h.render(w, "forms_instance", d)
}

// formInstStore speichert Antworten, Fotos und – mit submit – gibt das Formular ab. Alles in einer Transaktion über der
// gesperrten Zeile; bei Beanstandungen der Abgabe bleibt das Gespeicherte (Entwurf), nur die Abgabe unterbleibt.
func (h *Handler) formInstStore(r *http.Request, id string, auto, submit bool, photos []fillPhoto, prepProbs []document.FillProblem) (res fillStoreResult) {
	ctx := r.Context()
	u := getUser(r)
	if appDevice(r) != nil {
		rr, done, err := h.appTx(r)
		if err != nil {
			res.Err = err
			return res
		}
		defer done()
		r, ctx = rr, rr.Context()
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		res.Err = err
		return res
	}
	defer tx.Rollback(ctx)
	fi, err := formInstLoad(ctx, tx, id, true)
	if err != nil {
		res.Err = err
		return res
	}
	if fi.State != fiDraft || fi.CreatedBy != u.ID || !h.formInstMayFill(r, fi) {
		res.Conflict = true
		return res
	}
	if v, _ := strconv.Atoi(r.PostFormValue("version")); v != fi.Version {
		res.Conflict = true
		return res
	}
	if appDevice(r) != nil {
		if err := h.formAppGuard(ctx, tx, r, fi, submit); err != nil {
			res.Err = err
			return res
		}
	}
	schema := document.SchemaOf(fi.Def)
	var probs []document.FillProblem
	// keep_answers (nur App): Fotos ergänzen, entfernen und abgeben lassen die gespeicherten Antworten unberührt.
	if appDevice(r) == nil || r.PostFormValue("keep_answers") != "1" {
		var answers map[string]any
		answers, probs = h.formReadAnswers(r, schema, r.PostForm)
		if err := formDBErr(r.Context()); err != nil {
			res.Err = err
			return res
		}
		if _, err := tx.Exec(ctx, `DELETE FROM form_answers WHERE instance_id = $1::uuid`, id); err != nil {
			res.Err = err
			return res
		}
		for k, v := range answers {
			raw, err := json.Marshal(v)
			if err != nil {
				res.Err = err
				return res
			}
			if _, err := tx.Exec(ctx, `INSERT INTO form_answers (instance_id, key, value) VALUES ($1::uuid, $2, $3::jsonb)`, id, k, string(raw)); err != nil {
				res.Err = err
				return res
			}
		}
	}
	// Fotos entfernen
	for name, vals := range r.PostForm {
		if !strings.HasPrefix(name, "del_") || len(vals) == 0 || !isUUIDString(strings.TrimPrefix(name, "del_")) {
			continue
		}
		if _, err := tx.Exec(ctx, `DELETE FROM form_attachments WHERE id = $1::uuid AND instance_id = $2::uuid AND kind = 'photo'`, strings.TrimPrefix(name, "del_"), id); err != nil {
			res.Err = err
			return res
		}
	}
	// Fotos hinzufügen (nicht beim Zwischenspeichern)
	if !auto {
		probs = append(probs, prepProbs...)
		probs = append(probs, h.formAddPhotos(ctx, tx, r, fi, schema, photos)...)
	}
	// Unterschriften gelten nur für den Stand, den sie bestätigt haben: haben sich Antworten oder Fotos geändert, entfallen sie
	reset, err := h.formSignSync(ctx, tx, fi, schema)
	if err != nil {
		res.Err = err
		return res
	}
	res.Signs = reset
	if submit {
		for _, k := range reset {
			probs = append(probs, document.FillProblem{Key: k, Text: "„" + formInputLabel(schema, k) + "“: Die Angaben haben sich nach dem Unterschreiben geändert. Bitte unterschreibe neu."})
		}
	}
	if err := tx.QueryRow(ctx, `UPDATE form_instances SET version = version + 1, updated_at = now() WHERE id = $1::uuid RETURNING version`, id).Scan(&res.Version); err != nil {
		res.Err = err
		return res
	}
	if submit && len(probs) == 0 {
		// Nur ein vollständig und fehlerfrei gelesenes Formular wird abgegeben (sonst bleibt der Entwurf mit den Hinweisen)
		sp, err := h.formInstSubmit(ctx, tx, r, fi, schema)
		if err != nil {
			res.Err = err
			return res
		}
		if len(sp.probs) > 0 {
			probs = append(probs, sp.probs...)
		} else {
			res.Submit, res.NoCopy = true, sp.noCopy
		}
		// erst jetzt: die PDF-Erzeugung läuft nicht unter der Bau-Sperre
		if appDevice(r) != nil {
			if err := h.formAppSiteCheck(ctx, tx, r, fi.RefKind, fi.RefArt, fi.RefID, fi); err != nil {
				sp.cleanup()
				res.Err, res.Submit = err, false
				return res
			}
		}
		if err := tx.Commit(ctx); err != nil {
			sp.cleanup()
			res.Err, res.Submit = err, false
			return res
		}
		if res.Submit {
			h.protoKick()
		}
		res.Problems = probs
		return res
	}
	if appDevice(r) != nil {
		if err := h.formAppSiteCheck(ctx, tx, r, fi.RefKind, fi.RefArt, fi.RefID, fi); err != nil {
			res.Err = err
			return res
		}
	}
	if err := tx.Commit(ctx); err != nil {
		res.Err = err
		return res
	}
	res.Problems = probs
	return res
}

// formPhotoTotalCap: Gesamtvolumen der aufbereiteten Fotos eines Speichervorgangs (Variable nur für den Test).
var formPhotoTotalCap = document.MaxFormPhotoSize

// fillPhoto: ein vorbereitetes (geprüftes, neu kodiertes) Foto, das noch gespeichert werden muss.
type fillPhoto struct {
	Key, Label, Name, CT string
	Data                 []byte
	ClientID, ClientSha  string // Kennung und Prüfsumme des Telefons ("" = am PC oder Terminal)
}

// formPrepPhoto prüft ein Foto (Größe, Inhaltstyp am Inhalt, Abmessungen) und kodiert es neu; text != "": abgelehnt.
func formPrepPhoto(ctx context.Context, data []byte) (clean []byte, ct, text string) {
	if len(data) == 0 || len(data) > document.MaxPhotoBytes {
		return nil, "", "Das Foto ließ sich nicht lesen."
	}
	in := http.DetectContentType(data)
	if in != "image/jpeg" && in != "image/png" {
		return nil, "", "Es sind nur Fotos als JPEG oder PNG erlaubt."
	}
	clean, ct, err := formSanitizePhoto(ctx, data, in, document.MaxPhotoBytes)
	switch {
	case errors.Is(err, errPhotoDims):
		return nil, "", "Das Foto ist zu groß (höchstens 12000 Pixel je Seite und 24 Megapixel)."
	case errors.Is(err, errPhotoTooBig):
		return nil, "", "Ein Foto ist größer als 20 MB."
	case err != nil:
		return nil, "", "Das Foto ist beschädigt."
	}
	return clean, ct, ""
}

// formPrepPhotos bereitet die hochgeladenen Fotos VOR der Schreibtransaktion auf: lesen, Inhaltstyp, Abmessungen,
// vollständig dekodieren, drehen, neu kodieren. So hält die Transaktion (und die Sperre der Instanz) nie die Rechenzeit
// und den Speicher der Bildverarbeitung. Zählung, Version und Rechte prüft danach die Transaktion.
// Es werden höchstens so viele Dateien bearbeitet, wie ein Formular Fotos haben darf.
func (h *Handler) formPrepPhotos(ctx context.Context, r *http.Request, schema document.FillSchema) ([]fillPhoto, []document.FillProblem) {
	var out []fillPhoto
	var probs []document.FillProblem
	if r.MultipartForm == nil {
		return nil, nil
	}
	budget := document.MaxFormPhotos
	sum := 0
	for _, in := range schema.Inputs {
		if in.Type != protocol.ElInPhoto {
			continue
		}
		files := r.MultipartForm.File["p_"+in.Key]
		for i, fh := range files {
			fail := func(text string) {
				probs = append(probs, document.FillProblem{Key: in.Key, Text: "„" + in.Label + "“: " + text})
			}
			if budget <= 0 || i >= in.MaxPhotos {
				fail("Mehr Fotos sind nicht erlaubt.")
				continue
			}
			// Jeder Versuch zählt – auch ein beschädigtes oder zu großes Foto. Sonst ließe sich mit vielen
			// unbrauchbaren Dateien beliebig oft die teure Aufbereitung auslösen.
			budget--
			if fh.Size > document.MaxPhotoBytes {
				fail("Ein Foto ist größer als 20 MB.")
				continue
			}
			f, err := fh.Open()
			if err != nil {
				fail("Das Foto ließ sich nicht lesen.")
				continue
			}
			data, err := io.ReadAll(io.LimitReader(f, document.MaxPhotoBytes+1))
			f.Close()
			if err != nil {
				fail("Das Foto ließ sich nicht lesen.")
				continue
			}
			clean, cct, text := formPrepPhoto(ctx, data)
			if text != "" {
				fail(text)
				continue
			}
			// Gesamtvolumen der aufbereiteten Bilder schon hier begrenzen (nicht erst beim Speichern)
			if sum+len(clean) > formPhotoTotalCap {
				fail("Die Fotos sind zusammen größer als 60 MB.")
				continue
			}
			sum += len(clean)
			out = append(out, fillPhoto{Key: in.Key, Label: in.Label, Name: photoName(fh.Filename, cct), CT: cct, Data: clean})
		}
	}
	return out, probs
}

// formAddPhotos legt die vorbereiteten Fotos in der Transaktion ab: je Feld höchstens max_photos, je Formular
// höchstens 10 Fotos und 60 MB. Beanstandungen kommen als Hinweis zurück.
func (h *Handler) formAddPhotos(ctx context.Context, tx pgx.Tx, r *http.Request, fi *formInst, schema document.FillSchema, photos []fillPhoto) []document.FillProblem {
	var probs []document.FillProblem
	var total, bytesAll int
	_ = tx.QueryRow(ctx, `SELECT count(*), COALESCE(sum(size_bytes), 0) FROM form_attachments WHERE instance_id = $1::uuid AND kind = 'photo'`, fi.ID).Scan(&total, &bytesAll)
	have := map[string]int{}
	maxOf := map[string]int{}
	for _, in := range schema.Inputs {
		if in.Type == protocol.ElInPhoto {
			var n int
			_ = tx.QueryRow(ctx, `SELECT count(*) FROM form_attachments WHERE instance_id = $1::uuid AND key = $2 AND kind = 'photo'`, fi.ID, in.Key).Scan(&n)
			have[in.Key], maxOf[in.Key] = n, in.MaxPhotos
		}
	}
	for _, p := range photos {
		fail := func(text string) {
			probs = append(probs, document.FillProblem{Key: p.Key, Text: "„" + p.Label + "“: " + text})
		}
		switch {
		case have[p.Key] >= maxOf[p.Key]:
			fail("Mehr Fotos sind nicht erlaubt.")
			continue
		case total >= document.MaxFormPhotos:
			fail("Ein Formular hat höchstens 10 Fotos.")
			continue
		case bytesAll+len(p.Data) > document.MaxFormPhotoSize:
			fail("Die Fotos sind zusammen größer als 60 MB.")
			continue
		}
		if _, err := tx.Exec(ctx, `INSERT INTO form_attachments (instance_id, key, kind, filename, content_type, size_bytes, sha256, data, position, created_by, client_id, client_sha256)
			VALUES ($1::uuid, $2, 'photo', $3, $4, $5, $6, $7, $8, $9::uuid, NULLIF($10,'')::uuid, NULLIF($11,''))`,
			fi.ID, p.Key, p.Name, p.CT, len(p.Data), sha256Hex(p.Data), p.Data, have[p.Key], getUser(r).ID, p.ClientID, p.ClientSha); err != nil {
			componentLog("formulare").Warn().Err(err).Msg("foto speichern")
			fail("Das Foto ließ sich nicht speichern.")
			continue
		}
		have[p.Key]++
		total++
		bytesAll += len(p.Data)
	}
	return probs
}

func photoName(orig, ct string) string {
	base := strings.TrimSpace(orig)
	if i := strings.LastIndexAny(base, `/\`); i >= 0 {
		base = base[i+1:]
	}
	if i := strings.LastIndex(base, "."); i > 0 {
		base = base[:i]
	}
	base = safeFileName(base)
	if utf8.RuneCountInString(base) > 80 {
		base = string([]rune(base)[:80])
	}
	if ct == "image/png" {
		return base + ".png"
	}
	return base + ".jpg"
}

// formSubmitOut: Ergebnis der Abgabe-Stufe.
type formSubmitOut struct {
	probs   []document.FillProblem
	cleanup func()
	noCopy  bool // Kopie am Bezug nicht abgelegt (kein Recht dort)
}

// formInputLabel: Bezeichnung eines Eingabefeldes (für Hinweise).
func formInputLabel(s document.FillSchema, key string) string {
	for _, in := range s.Inputs {
		if in.Key == key {
			return in.Label
		}
	}
	return key
}

// formContentFP: der Inhaltsstand, den eine Unterschrift bestätigt – sichtbare Antworten und Fotos (ohne Unterschriften).
func formContentFP(fi *formInst, schema document.FillSchema, answers map[string]any, atts []fiAtt) (string, error) {
	extra := formInstExtra(atts, nil)
	vis := document.Visible(schema, answers, extra)
	var refs []document.AttachmentRef
	for _, a := range atts {
		if a.Kind == "photo" && vis[a.Key] {
			refs = append(refs, document.AttachmentRef{Key: a.Key, Kind: "photo", SHA256: a.Sha})
		}
	}
	return document.AnswersFingerprint(fi.Fingerprint, document.VisibleOnly(schema, answers, extra), refs)
}

// formInstContentFP liest den Stand aus der Datenbank (in der Transaktion) und bildet den Inhaltsstand.
func formInstContentFP(ctx context.Context, q document.Q, fi *formInst, schema document.FillSchema) (string, error) {
	answers, err := formInstAnswers(ctx, q, fi.ID)
	if err != nil {
		return "", err
	}
	atts, err := formInstAtts(ctx, q, fi.ID)
	if err != nil {
		return "", err
	}
	return formContentFP(fi, schema, answers, atts)
}

// formSignSync entfernt Unterschriften, deren bestätigter Inhaltsstand nicht mehr stimmt (Antworten oder Fotos wurden
// danach geändert); die Person muss neu zeichnen. Gibt die betroffenen Felder zurück.
func (h *Handler) formSignSync(ctx context.Context, tx pgx.Tx, fi *formInst, schema document.FillSchema) ([]string, error) {
	signs, err := formInstSigns(ctx, tx, fi.ID)
	if err != nil || len(signs) == 0 {
		return nil, err
	}
	fp, err := formInstContentFP(ctx, tx, fi, schema)
	if err != nil {
		return nil, err
	}
	var reset []string
	for _, s := range signs {
		if s.ContentFP == fp {
			continue
		}
		if _, err := tx.Exec(ctx, `DELETE FROM form_attachments WHERE id = $1::uuid AND instance_id = $2::uuid AND kind = 'sign'`, s.AttID, fi.ID); err != nil {
			return nil, err
		}
		reset = append(reset, s.Key)
	}
	return reset, nil
}

// formInstSubmit prüft die Pflicht, verwirft Antworten versteckter Felder, bildet den Fingerabdruck, zeichnet das PDF,
// legt die Kopie am Bezug ab und setzt die Instanz auf „abgegeben“ – alles in der Transaktion des Aufrufers.
func (h *Handler) formInstSubmit(ctx context.Context, tx pgx.Tx, r *http.Request, fi *formInst, schema document.FillSchema) (formSubmitOut, error) {
	out := formSubmitOut{cleanup: func() {}}
	answers, err := formInstAnswers(ctx, tx, fi.ID)
	if err != nil {
		return out, err
	}
	atts, err := formInstAtts(ctx, tx, fi.ID)
	if err != nil {
		return out, err
	}
	signs, err := formInstSigns(ctx, tx, fi.ID)
	if err != nil {
		return out, err
	}
	extra := formInstExtra(atts, signs)
	if probs := document.CheckAnswers(schema, answers, extra, true); len(probs) > 0 {
		out.probs = probs
		return out, nil
	}
	for _, k := range document.FillRefKinds {
		if fi.Def.Fill.RefMode(k) == document.RefRequired && fi.RefKind == "" {
			out.probs = []document.FillProblem{{Text: "Dem Formular fehlt sein Bezug."}}
			return out, nil
		}
	}
	// Versteckte Felder fallen weg
	vis := document.Visible(schema, answers, extra)
	for _, in := range schema.Inputs {
		if vis[in.Key] {
			continue
		}
		switch in.Type {
		case protocol.ElInPhoto, protocol.ElInSign:
			_, err = tx.Exec(ctx, `DELETE FROM form_attachments WHERE instance_id = $1::uuid AND key = $2`, fi.ID, in.Key)
		default:
			_, err = tx.Exec(ctx, `DELETE FROM form_answers WHERE instance_id = $1::uuid AND key = $2`, fi.ID, in.Key)
		}
		if err != nil {
			return out, err
		}
	}
	answers = document.VisibleOnly(schema, answers, extra)
	if atts, err = formInstAtts(ctx, tx, fi.ID); err != nil {
		return out, err
	}
	if signs, err = formInstSigns(ctx, tx, fi.ID); err != nil {
		return out, err
	}
	var refs []document.AttachmentRef
	for _, a := range atts {
		if a.Kind == "photo" {
			refs = append(refs, document.AttachmentRef{Key: a.Key, Kind: "photo", SHA256: a.Sha})
		}
	}
	for _, s := range signs {
		refs = append(refs, document.AttachmentRef{Key: s.Key, Kind: "sign", SHA256: s.ImageSha, Signer: s.Name})
	}
	fp, err := document.AnswersFingerprint(fi.Fingerprint, answers, refs)
	if err != nil {
		return out, err
	}
	at := time.Now()
	u := getUser(r)
	pdf, err := h.formInstPDF(ctx, tx, fi, answers, atts, signs, at, userFullName(r))
	if err != nil {
		return out, err
	}
	// Die Kopie am Bezug nur, wer dort Dateien ablegen darf (sonst bleibt das PDF am Formular, mit Hinweis)
	mayFile := h.formMayFile(r, formRef{Kind: fi.RefKind, Art: fi.RefArt, ID: fi.RefID})
	attID, abs, skipped, err := h.formInstFile(ctx, tx, fi, pdf, u.ID, at, mayFile)
	if err != nil {
		return out, err
	}
	out.noCopy = skipped
	out.cleanup = func() { removeFileQuiet(abs) }
	tag, err := tx.Exec(ctx, `UPDATE form_instances SET state = 'submitted', answers_fp = $2, submitted_at = $3, submitted_by = $4::uuid, submitted_name = $5,
		pdf_sha256 = $6, pdf_data = $7, pdf_attachment_id = NULLIF($8, '')::uuid, version = version + 1, updated_at = $3
		WHERE id = $1::uuid AND state = 'draft'`, fi.ID, fp, at, u.ID, userFullName(r), sha256Hex(pdf), pdf, attID)
	if err != nil {
		out.cleanup()
		return out, err
	}
	if tag.RowsAffected() != 1 {
		out.cleanup()
		return out, errors.New("Das Formular ist schon abgegeben.")
	}
	if err := h.docStore().RecordUse(ctx, tx, document.Use{DocumentID: fi.DocID, Revision: fi.Rev, Output: "pdf", By: docActor(r), Count: 1}); err != nil {
		out.cleanup()
		return out, err
	}
	// Ablage und Versand durch Regeln (D4): Ereignis in derselben Transaktion, ausgeführt vom Hintergrundlauf
	if err := formEventInsert(ctx, tx, fi.ID); err != nil {
		out.cleanup()
		return out, err
	}
	return out, nil
}

// ── Unterschrift ─────────────────────────────────────────────────────────────

// FormInstSign: POST /forms/instances/{id}/sign – key, png (Daten-URL) oder delete=1. Die Unterschrift gehört nur zu
// dieser Abgabe: Person und Zeit setzt der Server, das Bild wird nie wiederverwendet.
func (h *Handler) FormInstSign(w http.ResponseWriter, r *http.Request) {
	fi, ok := h.formInstFor(w, r, true)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, document.MaxSignBytes*2)
	if err := r.ParseForm(); err != nil {
		http.Error(w, tr(h.requestLang(r), "Die Unterschrift ist zu groß."), http.StatusRequestEntityTooLarge)
		return
	}
	key := r.PostFormValue("key")
	var in *protocol.Input
	for _, e := range document.SchemaOf(fi.Def).Inputs {
		if e.Key == key && e.Type == protocol.ElInSign {
			x := e.Input
			in = &x
		}
	}
	if in == nil {
		http.Error(w, tr(h.requestLang(r), "Dieses Feld gibt es nicht."), http.StatusBadRequest)
		return
	}
	var data []byte
	del := r.PostFormValue("delete") == "1"
	if !del {
		raw := r.PostFormValue("png")
		const pfx = "data:image/png;base64,"
		if !strings.HasPrefix(raw, pfx) {
			http.Error(w, tr(h.requestLang(r), "Die Unterschrift ist nicht lesbar."), http.StatusBadRequest)
			return
		}
		b, err := base64.StdEncoding.DecodeString(raw[len(pfx):])
		if err != nil || len(b) > document.MaxSignBytes {
			http.Error(w, tr(h.requestLang(r), "Die Unterschrift ist nicht lesbar oder zu groß."), http.StatusBadRequest)
			return
		}
		data, err = flattenSignature(b)
		if errors.Is(err, errSignTooEmpty) {
			http.Error(w, tr(h.requestLang(r), "Die Unterschrift ist leer oder fast leer. Bitte unterschreibe im Feld."), http.StatusBadRequest)
			return
		}
		if err != nil {
			http.Error(w, tr(h.requestLang(r), "Die Unterschrift ist nicht lesbar."), http.StatusBadRequest)
			return
		}
	}
	version, _ := strconv.Atoi(r.PostFormValue("version"))
	out, fail := h.formSignStore(r, fi.ID, key, data, version, formSignApp{})
	if fail != nil {
		switch {
		case fail.Err != nil:
			http.Error(w, h.errText(r, fail.Err), http.StatusInternalServerError)
		case fail.Status == http.StatusNotFound:
			http.NotFound(w, r)
		default:
			http.Error(w, tr(h.requestLang(r), fail.Msg), fail.Status)
		}
		return
	}
	res := map[string]any{"ok": true, "version": out.Version}
	if !del {
		res["att"], res["name"], res["at"] = out.AttID, userFullName(r), out.At.In(time.Local).Format("02.01.2006 15:04")
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(res)
}

// formSignOut: Ergebnis von formSignStore.
type formSignOut struct {
	AttID   string
	At      time.Time
	Version int
}

// formSignApp: die Angaben, die nur aus der App kommen (sonst leer).
type formSignApp struct {
	ClientID, ClientSha string
	DeviceAt            *time.Time
	// Seen: passt der Stand, den die Person beim Unterschreiben gesehen hat, noch zum gespeicherten?
	Seen func(context.Context, pgx.Tx, *formInst) (bool, error)
	// Signer: am Team-Gerät die Person, die unterschreibt (sonst die der Anfrage)
	Signer *users.User
}

// formSignFail: Ablehnung (Status und Text) oder technischer Fehler (Err).
type formSignFail struct {
	Status int
	Msg    string
	Err    error
	Stale  bool // die Person hat einen anderen Inhalt gesehen: neu unterschreiben
}

// formSignStore legt eine geprüfte Unterschrift ab oder entfernt sie (data = nil) – der einzige Schreibweg dafür (Seite,
// Terminal, App). Recht, Version und Wiederverwendung werden unter der Sperre der Instanz geprüft; Person und Zeit setzt
// der Server.
func (h *Handler) formSignStore(r *http.Request, id, key string, data []byte, version int, app formSignApp) (formSignOut, *formSignFail) {
	var out formSignOut
	broken := func(err error) (formSignOut, *formSignFail) {
		return out, &formSignFail{Status: http.StatusInternalServerError, Err: err}
	}
	deny := func(status int, msg string) (formSignOut, *formSignFail) {
		return out, &formSignFail{Status: status, Msg: msg}
	}
	ctx := r.Context()
	del := data == nil
	if appDevice(r) != nil {
		rr, done, err := h.appTx(r)
		if err != nil {
			return broken(err)
		}
		defer done()
		r, ctx = rr, rr.Context()
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return broken(err)
	}
	defer tx.Rollback(ctx)
	cur, err := formInstLoad(ctx, tx, id, true)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return broken(err)
	}
	if err != nil || cur.State != fiDraft || cur.CreatedBy != getUser(r).ID {
		return deny(http.StatusConflict, "Dieses Formular lässt sich nicht mehr ändern.")
	}
	// Das Recht gilt auch jetzt, unter der Sperre (wie beim Speichern)
	if !h.formInstMayFill(r, cur) {
		return deny(http.StatusNotFound, "")
	}
	// Die Unterschrift ist Teil der Versionsprüfung (gleich nach der Rechteprüfung, vor der Bildprüfung): eine veraltete
	// Seite überschreibt oder entfernt sie nicht
	if version != cur.Version {
		return deny(http.StatusConflict, "Dieses Formular wurde inzwischen auf einem anderen Gerät geändert. Bitte lade die Seite neu.")
	}
	if appDevice(r) != nil {
		if err := h.formAppGuard(ctx, tx, r, cur, false); err != nil {
			return broken(err)
		}
	}
	if app.Seen != nil {
		ok, err := app.Seen(ctx, tx, cur)
		if err != nil {
			return broken(err)
		}
		if !ok {
			return out, &formSignFail{Status: http.StatusConflict, Stale: true}
		}
	}
	// Ein schon einmal abgegebenes Bild wird nie wiederverwendet (jede Unterschrift wird frisch gezeichnet). Die Prüfung
	// läuft unter einer Sperre auf dem Bild-Hash in dieser Transaktion: zwei Formulare können dasselbe Bild nicht
	// gleichzeitig annehmen.
	if !del {
		sum := sha256Hex(data)
		var used bool
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "form-sign:"+sum); err != nil {
			return broken(err)
		}
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM form_signatures s JOIN form_instances i ON i.id = s.instance_id WHERE s.image_sha256 = $1 AND (s.instance_id <> $2::uuid OR s.key <> $3))`,
			sum, id, key).Scan(&used); err != nil {
			return broken(err)
		}
		if used {
			return deny(http.StatusBadRequest, "Diese Unterschrift wurde schon einmal verwendet. Bitte zeichne sie neu.")
		}
	}
	if _, err := tx.Exec(ctx, `DELETE FROM form_attachments WHERE instance_id = $1::uuid AND key = $2 AND kind = 'sign'`, id, key); err != nil {
		return broken(err)
	}
	if !del {
		u, name := getUser(r), userFullName(r)
		if app.Signer != nil {
			u, name = app.Signer, crewName(app.Signer)
		}
		out.At = time.Now()
		// Inhaltsstand, den die Unterschrift bestätigt (ändern sich Antworten oder Fotos, entfällt sie)
		cfp, err := formInstContentFP(ctx, tx, cur, document.SchemaOf(cur.Def))
		if err != nil {
			return broken(err)
		}
		if err := tx.QueryRow(ctx, `INSERT INTO form_attachments (instance_id, key, kind, filename, content_type, size_bytes, sha256, data, created_by, client_id, client_sha256)
			VALUES ($1::uuid, $2, 'sign', 'unterschrift.png', 'image/png', $3, $4, $5, $6::uuid, NULLIF($7,'')::uuid, NULLIF($8,'')) RETURNING id::text`,
			id, key, len(data), sha256Hex(data), data, u.ID, app.ClientID, app.ClientSha).Scan(&out.AttID); err != nil {
			return broken(err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO form_signatures (instance_id, key, signer_user_id, signer_name, signed_at, image_sha256, attachment_id, content_fp, device_signed_at)
			VALUES ($1::uuid, $2, $3::uuid, $4, $5, $6, $7::uuid, $8, $9)`, id, key, u.ID, name, out.At, sha256Hex(data), out.AttID, cfp, app.DeviceAt); err != nil {
			return broken(err)
		}
	}
	if err := tx.QueryRow(ctx, `UPDATE form_instances SET version = version + 1, updated_at = now() WHERE id = $1::uuid RETURNING version`, id).Scan(&out.Version); err != nil {
		return broken(err)
	}
	if appDevice(r) != nil {
		if err := h.formAppSiteCheck(ctx, tx, r, cur.RefKind, cur.RefArt, cur.RefID, cur); err != nil {
			return broken(err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return broken(err)
	}
	return out, nil
}

// flattenSignature liest ein PNG (begrenzte Größe), legt es auf weißen Grund und schreibt ein neues PNG – so steht nie
// fremder Inhalt oder Transparenz im Dokument.
func flattenSignature(b []byte) ([]byte, error) {
	cfg, err := png.DecodeConfig(bytes.NewReader(b))
	if err != nil || cfg.Width < 10 || cfg.Height < 10 || cfg.Width > formSignMaxW || cfg.Height > formSignMaxH {
		return nil, errors.New("unterschrift: maße")
	}
	img, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	dst := image.NewRGBA(img.Bounds())
	draw.Draw(dst, dst.Bounds(), &image.Uniform{C: color.White}, image.Point{}, draw.Src)
	draw.Draw(dst, dst.Bounds(), img, img.Bounds().Min, draw.Over)
	if signatureInk(dst) < formSignMinInk { // leeres oder fast leeres Bild
		return nil, errSignTooEmpty
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, dst); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ── Verwerfen, Stornieren, Dateien ───────────────────────────────────────────

// FormInstDiscard: POST /forms/instances/{id}/discard – Entwurf löschen (nur die Person selbst).
func (h *Handler) FormInstDiscard(w http.ResponseWriter, r *http.Request) {
	fi, ok := h.formInstFor(w, r, true)
	if !ok {
		return
	}
	tag, err := h.db.Exec(r.Context(), `DELETE FROM form_instances WHERE id = $1::uuid AND state = 'draft' AND created_by = $2::uuid`, fi.ID, getUser(r).ID)
	if err != nil {
		http.Error(w, h.errText(r, err), http.StatusInternalServerError)
		return
	}
	if tag.RowsAffected() != 1 { // gleichzeitig abgegeben (oder schon weg): nicht „verworfen“ melden
		http.Error(w, tr(h.requestLang(r), "Dieses Formular lässt sich nicht mehr verwerfen, es wurde inzwischen abgegeben oder geändert."), http.StatusConflict)
		return
	}
	http.Redirect(w, r, "/forms/instances?note=discarded", http.StatusSeeOther)
}

// FormInstVoid: POST /forms/instances/{id}/void – Stornieren (nur forms.admin an der Abteilung), Grund Pflicht.
func (h *Handler) FormInstVoid(w http.ResponseWriter, r *http.Request) {
	fi, ok := h.formInstFor(w, r, false)
	if !ok {
		return
	}
	if !h.hasPermRec(r, permFormsAdmin, formInstRef, fi.ID) {
		http.Error(w, tr(h.requestLang(r), "Stornieren dürfen nur Formular-Administratoren."), http.StatusForbidden)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, tr(h.requestLang(r), "Die Anfrage war nicht lesbar."), http.StatusBadRequest)
		return
	}
	reason := strings.TrimSpace(strings.Join(strings.Fields(r.PostFormValue("reason")), " "))
	if reason == "" || utf8.RuneCountInString(reason) > formMaxVoid {
		http.Redirect(w, r, "/forms/instances/"+fi.ID+"?note=noreason", http.StatusSeeOther)
		return
	}
	u := getUser(r)
	tag, err := h.db.Exec(r.Context(), `UPDATE form_instances SET state = 'void', void_reason = $2, void_by = $3::uuid, void_name = $4, void_at = now(),
		version = version + 1, updated_at = now() WHERE id = $1::uuid AND state = 'submitted'`, fi.ID, reason, u.ID, userFullName(r))
	if err != nil {
		http.Error(w, h.errText(r, err), http.StatusInternalServerError)
		return
	}
	if tag.RowsAffected() != 1 {
		http.Error(w, tr(h.requestLang(r), "Dieses Formular lässt sich nicht mehr stornieren."), http.StatusConflict)
		return
	}
	http.Redirect(w, r, "/forms/instances/"+fi.ID+"?note=voided", http.StatusSeeOther)
}

// FormInstPDFFile: GET /forms/instances/{id}/pdf.
func (h *Handler) FormInstPDFFile(w http.ResponseWriter, r *http.Request) {
	fi, ok := h.formInstFor(w, r, false)
	if !ok {
		return
	}
	if fi.State == fiDraft || !(formInstOwner(r, fi) || h.hasPermRec(r, permFormsPrint, formInstRef, fi.ID)) {
		http.NotFound(w, r)
		return
	}
	if kind, ok := h.officeKind(w, r); !ok {
		return
	} else if kind != "" {
		h.formInstOffice(w, r, fi, kind)
		return
	}
	var pdf []byte
	if err := h.db.QueryRow(r.Context(), `SELECT pdf_data FROM form_instances WHERE id = $1::uuid`, fi.ID).Scan(&pdf); err != nil || len(pdf) == 0 {
		http.Error(w, tr(h.requestLang(r), "Das PDF konnte gerade nicht gelesen werden."), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", `inline; filename="`+url.PathEscape(fi.DocNumber)+`-`+fi.ID[:8]+`.pdf"`)
	w.Header().Set("Cache-Control", "private, no-store")
	_, _ = w.Write(pdf)
}

// FormInstAttFile: GET /forms/instances/{id}/att/{att} – Foto oder Unterschrift, nur wer die Instanz sehen darf.
func (h *Handler) FormInstAttFile(w http.ResponseWriter, r *http.Request) {
	fi, ok := h.formInstFor(w, r, false)
	if !ok {
		return
	}
	att := chi.URLParam(r, "att")
	if !isUUIDString(att) {
		http.NotFound(w, r)
		return
	}
	var data []byte
	var ct string
	err := h.db.QueryRow(r.Context(), `SELECT data, content_type FROM form_attachments WHERE id = $1::uuid AND instance_id = $2::uuid`, att, fi.ID).Scan(&data, &ct)
	if errors.Is(err, pgx.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, tr(h.requestLang(r), "Das Bild konnte gerade nicht gelesen werden."), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(data)
}


// formInstListQuery baut die Abfrage der Liste samt Abteilungssicht und Begrenzung (formListLimit+1 Zeilen).
func (h *Handler) formInstListQuery(r *http.Request, view, state, q string) (string, []any) {
	u := getUser(r)
	sql := `SELECT i.id::text, d.doc_number, d.name, i.state, i.created_name, COALESCE(dp.name, ''), i.ref_label,
		COALESCE(i.submitted_at, i.updated_at), i.created_by::text, i.app_device_id IS NOT NULL
		FROM form_instances i JOIN documents d ON d.id = i.document_id LEFT JOIN departments dp ON dp.id = i.department_id WHERE `
	args := []any{}
	// Die Abteilungssicht steht in der Abfrage (nicht erst nach dem Begrenzen), damit Fremdes die Treffer nicht verdrängt.
	deptSight := `COALESCE(i.department_id, '` + docNoDept + `'::uuid) = ANY($2::uuid[])`
	everywhere := h.formsAll(r, permFormsView)
	if view == "mine" {
		// eigene Formulare: abgegebene und stornierte immer, Entwürfe nur, wer an der Abteilung noch ausfüllen darf
		args = append(args, u.ID)
		sql += `i.created_by = $1::uuid`
		if !everywhere {
			args = append(args, h.formViewableDepts(r))
			sql += ` AND (i.state <> 'draft' OR ` + deptSight + `)`
		}
	} else {
		sql += `i.state <> 'draft'`
		if !everywhere {
			args = append(args, u.ID, h.formViewableDepts(r))
			sql += ` AND (i.created_by = $1::uuid OR ` + deptSight + `)`
		}
	}
	lock, largs := formInstLockCond(h.constructionSight(r), len(args)+1)
	sql, args = sql+lock, append(args, largs...)
	if state == fiDraft || state == fiSubmitted || state == fiVoid {
		args = append(args, state)
		sql += ` AND i.state = $` + strconv.Itoa(len(args))
	}
	if q != "" {
		args = append(args, "%"+strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(q)+"%")
		sql += ` AND lower(d.doc_number || ' ' || d.name || ' ' || i.ref_label || ' ' || i.created_name) LIKE $` + strconv.Itoa(len(args))
	}
	args = append(args, formListLimit+1)
	sql += ` ORDER BY COALESCE(i.submitted_at, i.updated_at) DESC LIMIT $` + strconv.Itoa(len(args))
	return sql, args
}