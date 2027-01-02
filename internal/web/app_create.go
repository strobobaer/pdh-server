package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/imaging"
	"pdh/internal/core/infrastructure"
	"pdh/internal/core/tooling"
	"pdh/internal/modules/attachments"
	"pdh/internal/modules/inventory"
	"pdh/pkg/database"
)

// Werkzeuge ansehen sowie Werkzeuge, Betriebsmittel und Material in der PDH-App neu anlegen
// (docs/app-startbildschirm-api.md):
//
//	GET  /api/app/v1/tooling             Werkzeuge mit Zustand und Ort
//	GET  /api/app/v1/tooling/{id}        ein Werkzeug mit Stammdaten, Feldsätzen und Dateien
//	GET  /api/app/v1/new/{area}          Auswahlen zum Anlegen (tooling, equipment, parts)
//	POST /api/app/v1/new/{area}          anlegen
//	POST /api/app/v1/new/{area}/{id}/photo?name=   Foto zum Datensatz (Körper = Bilddatei)
//
// Angelegt wird nur grob; die Feinheiten ergänzt jemand im PDH. Bei Werkzeug und Material bekommt deshalb die
// verantwortliche Person des Lagerorts eine Nachricht (storage_keeper.go). Lagerorte entstehen nie in der App, sie
// werden dort nur ausgewählt. Je Bereich gilt das Recht, das auch am PC zum Anlegen nötig ist.

const (
	appCreateBodyMax = 64 << 10
	appPhotoMax      = 12 << 20
	appPhotoTime     = 3 * time.Minute

	appAreaTooling   = "tooling"
	appAreaEquipment = "equipment"
	appAreaParts     = "parts"

	appStepCreated = "created" // app_steps.result_type: result_id = der angelegte Datensatz
)

// appToolingMax: so viele Werkzeuge liefert die Liste höchstens (Variable für den Test).
var appToolingMax = 5000

// appMayCreate: darf die Person in diesem Bereich anlegen? Dieselben Rechte wie am PC.
func (h *Handler) appMayCreate(r *http.Request, area string) bool {
	if !h.appIsPerson(r) {
		return false
	}
	switch area {
	case appAreaTooling:
		return h.toolingMay(r, permToolingEdit)
	case appAreaEquipment:
		return h.canViewEquipment(r) && h.hasPerm(r, permInfraEdit)
	case appAreaParts:
		return h.hasPerm(r, "inventory.create")
	}
	return false
}

// appCreateMe: was die Person neu anlegen darf (GET /me, „create“).
func (h *Handler) appCreateMe(r *http.Request) map[string]bool {
	out := map[string]bool{}
	for _, a := range []string{appAreaTooling, appAreaEquipment, appAreaParts} {
		out[a] = h.appMayCreate(r, a)
	}
	return out
}

// AppAuthPhoto ist AppAuth mit der Größengrenze eines Fotos.
func (h *Handler) AppAuthPhoto(next http.Handler) http.Handler {
	return h.appAuthLimit(next, &appUpload{readTime: appPhotoTime, limit: func(r *http.Request) int {
		if !h.appMayCreate(r, chi.URLParam(r, "area")) { // ohne Recht nichts puffern
			return 0
		}
		return appPhotoMax
	}})
}

// ── Werkzeuge ansehen ───────────────────────────────────────────────────────

func (h *Handler) appToolingView(r *http.Request) bool { return h.toolingMay(r, permToolingView) }

func appToolingItem(lang string, t toolingItem) map[string]any {
	label, class, _ := t.state()
	return map[string]any{"id": t.ID, "number": t.Number, "engraved": t.Engraved, "name": t.Name, "kind": t.Kind,
		"state": t.Status, "state_label": tr(lang, label), "tone": strings.TrimPrefix(class, "b-"), "where": t.Where()}
}

// AppToolingListAPI: GET /api/app/v1/tooling – ohne ausgemusterte.
func (h *Handler) AppToolingListAPI(w http.ResponseWriter, r *http.Request) {
	if !h.appLibraryGate(w, r, h.appToolingView) {
		return
	}
	sight, err := h.toolingSight(r)
	var all []toolingItem
	if err == nil {
		all, err = h.toolingItemsMax(r.Context(), sight, appToolingMax+1, `i.status <> $2`, tooling.Retired)
	}
	if err != nil {
		appUnavailable(w, err, "tooling", "", "werkzeuge: liste")
		return
	}
	truncated := len(all) > appToolingMax
	if truncated {
		all = all[:appToolingMax]
	}
	places, lang := h.toolingPlacesFor(r, sight), h.requestLang(r)
	items := make([]map[string]any, 0, len(all))
	for i := range all {
		places.fill(&all[i])
		items = append(items, appToolingItem(lang, all[i]))
	}
	terminalJSON(w, http.StatusOK, map[string]any{"items": items, "truncated": truncated})
}

// AppToolingDetailAPI: GET /api/app/v1/tooling/{id}.
func (h *Handler) AppToolingDetailAPI(w http.ResponseWriter, r *http.Request) {
	if !h.appLibraryGate(w, r, h.appToolingView) {
		return
	}
	id, ok := appLibraryID(w, r)
	if !ok {
		return
	}
	if !h.toolingCan(r, permToolingView, id) {
		appLibraryNotFound(w)
		return
	}
	ctx, lang := r.Context(), h.requestLang(r)
	fail := func(err error, what string) { appUnavailable(w, err, "tooling", id, "werkzeuge: "+what) }
	t, err := h.loadTooling(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		appLibraryNotFound(w)
		return
	}
	if err != nil {
		fail(err, "laden")
		return
	}
	sight, err := h.toolingSight(r)
	if err != nil {
		fail(err, "abteilungen")
		return
	}
	places := h.toolingPlacesFor(r, sight)
	places.fill(&t)
	sharp := ""
	if t.Sharpenable {
		sharp = fmt.Sprint(t.Sharpenings())
		if t.MaxEff != nil {
			sharp += fmt.Sprintf(" / %d", *t.MaxEff)
		}
	}
	fields := []appField{}
	for _, f := range []appField{{"Art", t.Kind}, {"Gravierte Nummer", t.Engraved}, {"Ort", t.Where()}, {"Eingebaut seit", t.SinceText()},
		{"Stammplatz", t.StoragePath}, {"Abteilung", t.Department}, {"Hersteller", t.Manufacturer}, {"Typ", t.Model}, {"Seriennummer", t.Serial},
		{"Maße", t.Dims}, {"Lieferant", t.Supplier}, {"Schärfungen", sharp}, {"Bemerkung", strings.TrimSpace(t.Notes)}} {
		if f.Value != "" {
			fields = append(fields, f)
		}
	}
	sets, err := h.appFieldSets(ctx, toolingRef, id)
	if err != nil {
		fail(err, "feldsätze")
		return
	}
	files, err := h.appRecordFiles(ctx, toolingRef, id)
	if err != nil {
		fail(err, "dateien")
		return
	}
	out := appToolingItem(lang, t)
	out["fields"], out["field_sets"], out["files"] = fields, sets, files
	terminalJSON(w, http.StatusOK, out)
}

// ── Auswahlen zum Anlegen ───────────────────────────────────────────────────

// appPlaces: die Lagerorte, an denen die Person das Recht hat, als Baum (Elternkennung) und nach Kennung.
func (h *Handler) appPlaces(r *http.Request, perm string) ([]map[string]any, map[string]string, error) {
	sc, err := h.stockScopeFor(r, perm)
	if err != nil {
		return nil, nil, err
	}
	all, err := h.stockNodes(r.Context())
	if err != nil {
		return nil, nil, err
	}
	typ := make(map[string]string, len(all))
	for _, n := range all {
		typ[n.ID] = n.Type
	}
	out, paths := []map[string]any{}, map[string]string{}
	for _, n := range visibleStockNodes(all, sc, deptListHas) {
		out = append(out, map[string]any{"id": n.ID, "parent": n.ParentID, "name": n.Name, "path": n.Path, "type_label": storageNodeLabels[typ[n.ID]]})
		paths[n.ID] = n.Path
	}
	return out, paths, nil
}

// appToolPlaces: wie appPlaces, für ein Werkzeug in diesem Zustand gesperrte Orte tragen „off“.
func (h *Handler) appToolPlaces(r *http.Request) ([]map[string]any, map[string]string, error) {
	out, paths, err := h.appPlaces(r, permToolingEdit)
	if err != nil {
		return nil, nil, err
	}
	all := make([]partnerOption, 0, len(out))
	for id, path := range paths {
		all = append(all, partnerOption{Value: id, Label: path})
	}
	home := map[string]bool{}
	for _, o := range h.toolingHomeStorages(r.Context(), all, tooling.Stock, "") {
		home[o.Value] = true
	}
	for _, p := range out {
		if id, _ := p["id"].(string); !home[id] {
			p["off"] = true
			delete(paths, id)
		}
	}
	return out, paths, nil
}

func appOptions(list []partnerOption) []map[string]string {
	out := make([]map[string]string, 0, len(list))
	for _, o := range list {
		out = append(out, map[string]string{"id": o.Value, "name": o.Label})
	}
	return out
}

// appCreateGate: Bereich aus der Adresse, Gerät und Recht. false = Antwort ist geschrieben.
func (h *Handler) appCreateGate(w http.ResponseWriter, r *http.Request) (string, bool) {
	area := chi.URLParam(r, "area")
	if !slices.Contains([]string{appAreaTooling, appAreaEquipment, appAreaParts}, area) {
		appLibraryNotFound(w)
		return "", false
	}
	return area, h.appLibraryGate(w, r, func(r *http.Request) bool { return h.appMayCreate(r, area) })
}

// AppCreateInfoAPI: GET /api/app/v1/new/{area}.
func (h *Handler) AppCreateInfoAPI(w http.ResponseWriter, r *http.Request) {
	area, ok := h.appCreateGate(w, r)
	if !ok {
		return
	}
	ctx, lang := r.Context(), h.requestLang(r)
	out := map[string]any{"manufacturers": appOptions(h.manufacturerOptions(ctx))}
	var err error
	switch area {
	case appAreaTooling:
		out["kinds"] = appOptions(h.toolingKindOptions(ctx))
		out["places"], _, err = h.appToolPlaces(r)
	case appAreaEquipment:
		types := []map[string]string{}
		for _, t := range equipmentNewTypes() {
			types = append(types, map[string]string{"id": t.Key, "name": tr(lang, t.Label)})
		}
		root, _ := h.scopeHome(r, permInfraEdit)
		out["types"], out["root"] = types, root // root: auch ganz oben, ohne übergeordnetes Element
	case appAreaParts:
		out["units"] = appOptions(h.simpleOptions(ctx, `SELECT unit, unit FROM spare_parts WHERE active AND unit <> '' GROUP BY unit ORDER BY COUNT(*) DESC, unit LIMIT 20`))
		out["categories"] = appOptions(h.simpleOptions(ctx, `SELECT category, category FROM spare_parts WHERE active AND COALESCE(category, '') <> '' GROUP BY category ORDER BY lower(category) LIMIT 300`))
		_, out["book"] = h.appBookArt(r, "in")
		out["places"], _, err = h.appPlaces(r, "inventory.create")
	}
	if err != nil {
		appUnavailable(w, err, area, "", "neu anlegen: auswahlen")
		return
	}
	terminalJSON(w, http.StatusOK, out)
}

// toolingKindOptions: Arten für ein einzelnes Werkzeug (ohne Kleinteile als Menge).
func (h *Handler) toolingKindOptions(ctx context.Context) []partnerOption {
	return h.simpleOptions(ctx, `SELECT id::text, name FROM tooling_kinds WHERE active AND tracking <> 'quantity' ORDER BY sort, lower(name)`)
}

// ── Anlegen ─────────────────────────────────────────────────────────────────

// appCreateInput: die groben Angaben aus der App; je Bereich zählen nur die passenden.
type appCreateInput struct {
	Name         string `json:"name"`
	Number       string `json:"number"` // Werkzeug: gravierte Nummer, Material: Teilenummer
	Kind         string `json:"kind"`   // Art des Werkzeugs bzw. Typ des Betriebsmittels
	Parent       string `json:"parent"` // Betriebsmittel: liegt in
	Place        string `json:"place"`  // Lagerort
	Manufacturer string `json:"manufacturer"`
	Model        string `json:"model"`
	Serial       string `json:"serial"`
	Notes        string `json:"notes"`
	EAN          string `json:"ean"`
	Category     string `json:"category"`
	Unit         string `json:"unit"`
	Qty          string `json:"qty"`   // Material: gleich als Zugang buchen
	Blunt        bool   `json:"blunt"` // Werkzeug wartet auf das Schärfen
}

func (in *appCreateInput) trim() {
	for _, s := range []*string{&in.Name, &in.Number, &in.Kind, &in.Parent, &in.Place, &in.Manufacturer, &in.Model, &in.Serial, &in.Notes, &in.EAN, &in.Category, &in.Unit, &in.Qty} {
		*s = strings.TrimSpace(*s)
	}
}

// check: Längen und Kennungen; was ein Bereich verlangt, prüft er selbst.
func (in *appCreateInput) check() error {
	if in.Name == "" {
		return errors.New("Bitte eine Bezeichnung angeben.")
	}
	for s, most := range map[string]int{in.Name: 200, in.Number: 60, in.Model: 100, in.Serial: 100, in.Category: 100, in.Unit: 20, in.EAN: 20, in.Notes: 4000} {
		if len([]rune(s)) > most {
			return errors.New("Ein Text ist zu lang.")
		}
	}
	for _, id := range []string{in.Parent, in.Place, in.Manufacturer} {
		if id != "" && !bareUUIDRe.MatchString(id) {
			return errors.New("Ungültige Auswahl.")
		}
	}
	return nil
}

// appCreated: Ergebnis eines Anlegens; note ist ein Hinweis, der die App nicht aufhält (z. B. Bestand nicht gebucht).
type appCreated struct{ id, number, note string }

// AppCreateAPI: POST /api/app/v1/new/{area}. 200 {id, number, note}; 422 mit Grund = nichts angelegt.
func (h *Handler) AppCreateAPI(w http.ResponseWriter, r *http.Request) {
	area, ok := h.appCreateGate(w, r)
	if !ok {
		return
	}
	if appIsReplay(r) { // schon angelegt: dieselbe Kennung zurückgeben
		_, id := appStepResult(r)
		terminalJSON(w, http.StatusOK, map[string]any{"id": id, "number": "", "note": ""})
		return
	}
	lang := h.requestLang(r)
	bad := func(msg string) { appJSONErr(w, http.StatusUnprocessableEntity, "app_invalid_input", tr(lang, msg)) }
	var in appCreateInput
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, appCreateBodyMax)).Decode(&in) != nil {
		bad("Ungültige Eingabe.")
		return
	}
	in.trim()
	if err := in.check(); err != nil {
		bad(err.Error())
		return
	}
	// Was begonnen ist, läuft zu Ende, auch wenn das Telefon die Verbindung verliert.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), time.Minute)
	defer cancel()
	r = r.WithContext(ctx)
	var res appCreated
	var err error
	switch area {
	case appAreaTooling:
		res, err = h.appCreateTool(r, in)
	case appAreaEquipment:
		res, err = h.appCreateEquipment(r, in)
	case appAreaParts:
		res, err = h.appCreatePart(r, in)
	}
	if err != nil {
		var refused appRefused
		if !errors.As(err, &refused) {
			appUnavailable(w, err, area, "", "neu anlegen")
			return
		}
		appJSONErr(w, http.StatusUnprocessableEntity, "app_invalid_input", string(refused))
		return
	}
	appKeepOnce(r)
	appSetResult(r, appStepCreated, res.id)
	componentLog("app").Info().Str("art", area).Str("id", res.id).Str("user", getUser(r).ID).Msg("in der app angelegt")
	terminalJSON(w, http.StatusOK, map[string]any{"id": res.id, "number": res.number, "note": res.note})
}

// appRefused: Ablehnung mit einem Satz für die Person (schon übersetzt).
type appRefused string

func (e appRefused) Error() string { return string(e) }

const appCreatedNote = "In der App angelegt"

func (h *Handler) appCreateTool(r *http.Request, in appCreateInput) (appCreated, error) {
	ctx, u, lang := r.Context(), getUser(r), h.requestLang(r)
	if in.Place == "" {
		return appCreated{}, appRefused(tr(lang, "Bitte einen Lagerort wählen."))
	}
	_, paths, err := h.appToolPlaces(r)
	if err != nil {
		return appCreated{}, err
	}
	if paths[in.Place] == "" {
		return appCreated{}, appRefused(tr(lang, "Diesen Lagerort kannst du hier nicht wählen."))
	}
	f := url.Values{"name": {in.Name}, "kind_id": {in.Kind}, "engraved_no": {in.Number}, "manufacturer_id": {in.Manufacturer},
		"model_text": {in.Model}, "serial_no": {in.Serial}, "notes": {in.Notes}, "storage_node_id": {in.Place}, "start_sharpenings": {"0"}}
	if in.Blunt {
		f.Set("zustand", tooling.Waiting)
	}
	// Liegt der Ort in keiner Abteilung, gehört das Werkzeug zur eigenen – sonst dürfte es nur anlegen, wer das Recht überall hat.
	if ok, err := h.toolingTargetOK(r, permToolingEdit, "", "", in.Place); err != nil {
		return appCreated{}, err
	} else if !ok {
		var dept string
		if err := h.db.QueryRow(ctx, `SELECT COALESCE(department_id::text, '') FROM users WHERE id = $1::uuid`, u.ID).Scan(&dept); err != nil {
			return appCreated{}, err
		}
		f.Set("department_id", dept)
	}
	id, _, err := h.toolingCreate(r, f, nil, appCreatedNote)
	if err != nil {
		return appCreated{}, appRefuse(err, toolingErr(lang, err))
	}
	var number string
	if err := h.db.QueryRow(ctx, `SELECT number FROM tooling_items WHERE id = $1::uuid`, id).Scan(&number); err != nil {
		componentLog("app").Warn().Err(err).Msg("nummer des neuen werkzeugs lesen")
	}
	h.intakeNotify(ctx, "Werkzeug", joinSub(number, in.Name), paths[in.Place], in.Place, toolingURL+"/"+id+"?tab=master", permToolingAdmin, u.ID, crewOrName(r))
	return appCreated{id: id, number: number}, nil
}

func (h *Handler) appCreateEquipment(r *http.Request, in appCreateInput) (appCreated, error) {
	ctx, lang := r.Context(), h.requestLang(r)
	if !slices.ContainsFunc(equipmentNewTypes(), func(t infraTypeOption) bool { return t.Key == in.Kind }) {
		return appCreated{}, appRefused(tr(lang, "Bitte einen Typ wählen"))
	}
	if h.infra == nil {
		return appCreated{}, errNoService
	}
	ci := &infrastructure.CreateInput{Name: in.Name, Type: infrastructure.InfraType(in.Kind), SerialNo: in.Serial, Model: in.Model,
		Description: in.Notes, ManufacturerID: optionalID(in.Manufacturer)}
	if in.Parent != "" {
		allowed, err := h.appInfraAllowed(r, []string{in.Parent})
		if err != nil {
			return appCreated{}, err
		}
		if _, err := h.infra.GetByID(ctx, in.Parent); err != nil || !allowed[in.Parent] || h.constructionSight(r).Locked(in.Parent) {
			return appCreated{}, appRefused(tr(lang, "Das übergeordnete Element gibt es nicht (mehr)"))
		}
		ci.ParentID = &in.Parent
	}
	node, err := h.infraCreateLocked(r, ci, in.Parent)
	if err != nil {
		return appCreated{}, appRefuse(err, tr(lang, infraErrText(err)))
	}
	h.addHistory(ctx, "infrastructure", node.ID, "create", "", "", in.Name, appCreatedNote, getUser(r).ID)
	return appCreated{id: node.ID}, nil
}

func (h *Handler) appCreatePart(r *http.Request, in appCreateInput) (appCreated, error) {
	ctx, u, lang := r.Context(), getUser(r), h.requestLang(r)
	if in.Place == "" {
		return appCreated{}, appRefused(tr(lang, "Bitte einen Lagerort wählen."))
	}
	_, paths, err := h.appPlaces(r, "inventory.create")
	if err != nil {
		return appCreated{}, err
	}
	place := paths[in.Place]
	if place == "" {
		return appCreated{}, appRefused(tr(lang, "Diesen Lagerort kannst du hier nicht wählen."))
	}
	qty, err := parseOptFloat(in.Qty)
	if err != nil || (qty != nil && *qty < 0) {
		return appCreated{}, appRefused(tr(lang, "Die Menge ist ungültig."))
	}
	book := qty != nil && *qty > 0
	art, mayBook := h.appBookArt(r, "in")
	if book && !mayBook {
		return appCreated{}, appRefused(tr(lang, "Zum Buchen einer Menge fehlt dir das Recht."))
	}
	desc := in.Notes
	if !book { // einen Ort ohne Bestand kennt das Lager nicht: als Vorschlag in die Beschreibung
		desc = strings.TrimSpace(desc + "\nVorgesehener Lagerort: " + place)
	}
	ci := &inventory.CreatePartInput{PartNumber: in.Number, Name: in.Name, Description: desc, Category: in.Category, ManufacturerID: optionalID(in.Manufacturer),
		ManufacturerPart: in.Model, Unit: in.Unit}
	part, err := h.appPartInsert(ctx, ci, u.ID)
	if err != nil {
		return appCreated{}, appRefuse(err, tr(lang, friendlyPartError(err)))
	}
	out := appCreated{id: part.ID, number: part.PartNumber}
	h.addHistory(ctx, "spare_part", part.ID, "create", "", "", part.PartNumber, appCreatedNote, u.ID)
	h.setPartEAN(ctx, part.ID, in.EAN)
	if book {
		items, _, _, err := h.bookPositions(r, art, appBookPerm(art), bookTarget{}, []bookPos{{part.ID, in.Place, in.Qty}}, "", appCreatedNote, "")
		if err == nil {
			_, err = h.inv.BookBatchWith(ctx, items, u.ID, inventory.BookBatchOpts{})
		}
		if err != nil {
			componentLog("app").Warn().Err(err).Str("teil", part.ID).Msg("bestand des neuen teils buchen")
			out.note = tr(lang, "Angelegt, aber die Menge ist nicht gebucht: %s", friendlyPartError(triggerError(err)))
		}
	}
	h.intakeNotify(ctx, "Material", joinSub(part.PartNumber, in.Name), place, in.Place, "/inventory/"+part.ID+"?tab=master", "inventory.admin", u.ID, crewOrName(r))
	return out, nil
}

// appPartInsert: ohne Teilenummer bekommt das Teil eine vorläufige „NEU-0001“, die im PDH ersetzt wird.
func (h *Handler) appPartInsert(ctx context.Context, in *inventory.CreatePartInput, uid string) (*inventory.SparePart, error) {
	if in.PartNumber != "" {
		return h.inv.Create(ctx, in, uid)
	}
	for try := 0; ; try++ {
		if err := h.db.QueryRow(ctx, `SELECT 'NEU-' || lpad(n::text, greatest(4, length(n::text)), '0') FROM (
				SELECT COALESCE(MAX(substring(part_number FROM '^NEU-([0-9]{1,9})$')::int), 0) + 1 + $1::int AS n FROM spare_parts) x`, try).Scan(&in.PartNumber); err != nil {
			return nil, err
		}
		p, err := h.inv.Create(ctx, in, uid)
		if err == nil || try >= 4 || !strings.Contains(err.Error(), "idx_spare_partno") { // zwei legen zugleich an: nächste Nummer
			return p, err
		}
	}
}

// appRefuse: eine fachliche Ablehnung wird zum Satz für die Person, ein technischer Fehler bleibt einer.
func appRefuse(err error, text string) error {
	if text == "" || (database.Technical(err) && !strings.Contains(err.Error(), "idx_spare_partno")) {
		return err
	}
	return appRefused(text)
}

// crewOrName: wer angelegt hat; am Team-Gerät alle Gewählten.
func crewOrName(r *http.Request) string {
	if c := crewOf(r.Context()); c != nil {
		return strings.Join(crewNames(c.Members), ", ")
	}
	return crewName(getUser(r))
}

// ── Foto ────────────────────────────────────────────────────────────────────

// appPhotoMay: an diesem Datensatz ein Foto ablegen – wer ihn bearbeiten darf oder das Teil selbst angelegt hat.
func (h *Handler) appPhotoMay(r *http.Request, area, id string) (bool, error) {
	switch area {
	case appAreaTooling:
		return h.toolingCan(r, permToolingEdit, id), nil
	case appAreaEquipment:
		return h.hasPermRec(r, permInfraEdit, "infrastructure", id) && !h.constructionSight(r).Locked(id), nil
	}
	if h.canEditPart(r, id) {
		return true, nil
	}
	var mine bool
	err := h.db.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM spare_parts WHERE id = $1::uuid AND created_by = $2::uuid)`, id, getUser(r).ID).Scan(&mine)
	return mine, err
}

// AppCreatePhotoAPI: POST /api/app/v1/new/{area}/{id}/photo.
func (h *Handler) AppCreatePhotoAPI(w http.ResponseWriter, r *http.Request) {
	area, ok := h.appCreateGate(w, r)
	if !ok {
		return
	}
	id, ok := appLibraryID(w, r)
	if !ok {
		return
	}
	if appIsReplay(r) {
		terminalJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	ctx := r.Context()
	table := map[string]string{appAreaTooling: "tooling_items", appAreaEquipment: "infrastructure", appAreaParts: "spare_parts"}[area]
	var exists bool
	err := h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM `+table+` WHERE id = $1::uuid)`, id).Scan(&exists)
	may := false
	if err == nil && exists {
		may, err = h.appPhotoMay(r, area, id)
	}
	if err != nil {
		appUnavailable(w, err, area, id, "foto: recht prüfen")
		return
	}
	if !may {
		appLibraryNotFound(w)
		return
	}
	b, _ := r.Body.(*appBody)
	if b == nil || partImageTypes[http.DetectContentType(b.data)] == "" {
		appJSONErr(w, http.StatusUnprocessableEntity, "app_invalid_input", tr(h.requestLang(r), "Das ist kein lesbares Foto."))
		return
	}
	uid := getUser(r).ID
	if area == appAreaParts { // Teilebild wie am PC
		var desc string
		if err = h.db.QueryRow(ctx, `SELECT COALESCE(description, '') FROM spare_parts WHERE id = $1::uuid`, id).Scan(&desc); err == nil {
			err = h.attachPartImage(ctx, id, desc, "foto"+partImageTypes[http.DetectContentType(b.data)], b.data, uid)
		}
	} else {
		ref := map[string]string{appAreaTooling: toolingRef, appAreaEquipment: "infrastructure"}[area]
		err = h.appStorePhoto(ctx, ref, id, b.data, uid)
	}
	if err != nil {
		appUnavailable(w, err, area, id, "foto: ablegen")
		return
	}
	terminalJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// appStorePhoto: Foto verkleinert ablegen und als Anhang eintragen.
func (h *Handler) appStorePhoto(ctx context.Context, ref, id string, data []byte, uid string) error {
	if small, _, changed, err := imaging.Fit(data, 2000, 4<<20); err == nil && changed {
		data = small
	}
	mt := http.DetectContentType(data)
	rel := filepath.ToSlash(filepath.Join(ref, id, "foto-"+randomHex(8)+partImageTypes[mt]))
	abs := filepath.Join(attachments.UploadDir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(abs, data, 0o644); err != nil {
		return err
	}
	_, err := h.db.Exec(ctx, `INSERT INTO attachments (id, ref_type, ref_id, filename, filepath, mimetype, size_bytes, caption, created_by)
		VALUES (pdh_uuid_v7(), $1, $2::uuid, $3, $4, $5, $6, 'Foto aus der App', $7)`,
		ref, id, "foto-"+time.Now().Format("2006-01-02")+partImageTypes[mt], rel, mt, len(data), nullID(uid))
	if err != nil {
		_ = os.Remove(abs)
	}
	return err
}
