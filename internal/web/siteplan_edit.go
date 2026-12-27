package web

// Lageplan-Editor: je Anlage /infrastructure/{id}/lageplan (Bearbeiten-Recht in ihrer Abteilung), Geländeplan
// /lageplan/gelaende (Bearbeiten-Recht ohne Abteilungsbeschränkung). Jeder Schreibweg nennt den gelesenen Stand
// (rev); ist er veraltet, wird nichts überschrieben. Flächen, deren Ziel die Person nicht sieht (gesperrt,
// stillgelegt, fremde Abteilung), werden nicht genannt und beim Speichern behalten.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	_ "golang.org/x/image/webp"

	"pdh/internal/modules/document"
)

const (
	sitePlanMaxBytes = 10 << 20
	sitePlanMaxAreas = 200
	sitePlanMinPts   = 3
	sitePlanMaxPts   = 100

	permSitePlanEdit = "infrastructure.edit"

	msgSitePlanStale = "Der Plan wurde inzwischen geändert. Bitte neu laden – deine Änderung wurde nicht gespeichert."
	msgSitePlanGone  = "Die Anlage gibt es nicht."
)

// sitePlanRoutes: die Wege des Editors.
func (h *Handler) sitePlanRoutes(r chi.Router) {
	r.Get("/infrastructure/{id}/lageplan", h.SitePlanEditor)
	r.Get("/lageplan/gelaende", h.SitePlanEditor)
	for _, base := range []string{"/infrastructure/{id}/lageplan", "/lageplan/gelaende"} {
		r.Post(base+"/bild", h.SitePlanImageSave)
		r.Post(base+"/flaechen", h.SitePlanAreasSave)
		r.Post(base+"/entfernen", h.SitePlanRemove)
	}
}

type sitePlanStateArea struct {
	Target string       `json:"target"`
	Name   string       `json:"name"`
	Points [][2]float64 `json:"points"`
	Moved  bool         `json:"moved,omitempty"` // liegt nicht mehr unter dem Plan
}

// sitePlanState: Stand eines Plans für den Editor. Rev 0 = noch kein Plan.
type sitePlanState struct {
	Rev   int                 `json:"rev"`
	Image string              `json:"image"`
	Areas []sitePlanStateArea `json:"areas"`
}

type SitePlanEditData struct {
	BaseData
	Node      string // "" = Geländeplan
	Name      string
	Base      string
	StateJSON string
}

// sitePlanCtx: geprüfter Aufruf des Editors.
type sitePlanCtx struct {
	node, base string
	tree       sitePlanTree
}

// sitePlanAccess prüft Anmeldung, Anlage und Recht; bei false ist geantwortet.
func (h *Handler) sitePlanAccess(w http.ResponseWriter, r *http.Request) (sitePlanCtx, bool) {
	c := sitePlanCtx{node: strings.ToLower(chi.URLParam(r, "id")), base: "/lageplan/gelaende"}
	if getUser(r).ID == "" {
		h.sitePlanFail(w, r, http.StatusUnauthorized, "Bitte anmelden.")
		return c, false
	}
	tree, err := h.sitePlanTree(r)
	if err != nil {
		h.sitePlanFail(w, r, http.StatusInternalServerError, h.errText(r, err))
		return c, false
	}
	c.tree = tree
	if c.node == "" {
		if !h.hasPermEverywhere(r, permSitePlanEdit) {
			h.sitePlanFail(w, r, http.StatusForbidden, "Den Geländeplan pflegt nur, wer Anlagen ohne Abteilungsbeschränkung bearbeiten darf.")
			return c, false
		}
		return c, true
	}
	c.base = "/infrastructure/" + c.node + "/lageplan"
	if !isUUIDString(c.node) {
		h.sitePlanFail(w, r, http.StatusNotFound, msgSitePlanGone)
		return c, false
	}
	if !h.hasPermRec(r, permSitePlanEdit, "infrastructure", c.node) {
		h.sitePlanFail(w, r, http.StatusForbidden, "Dafür fehlt das Recht an diesem Eintrag.")
		return c, false
	}
	if !tree.visible[c.node] { // stillgelegt, gesperrt oder unbekannt
		h.sitePlanFail(w, r, http.StatusNotFound, msgSitePlanGone)
		return c, false
	}
	return c, true
}

// sitePlanFail: Ablehnung als Text, dazu X-PDH-Error für die Statusleiste.
func (h *Handler) sitePlanFail(w http.ResponseWriter, r *http.Request, status int, msg string) {
	msg = tr(h.requestLang(r), msg)
	setErrHead(w, msg)
	http.Error(w, msg, status)
}

// sitePlanNames: Pfad je sichtbarer Anlage.
func (h *Handler) sitePlanNames(r *http.Request) map[string]string {
	out := map[string]string{}
	for _, n := range flattenNodes(h.infraTreeFor(r), "", "") {
		out[n.ID] = n.Path
	}
	return out
}

func (h *Handler) sitePlanStateOf(r *http.Request, c sitePlanCtx) (sitePlanState, error) {
	st := sitePlanState{Areas: []sitePlanStateArea{}}
	plans, err := h.loadSitePlans(r.Context())
	if err != nil {
		return st, err
	}
	names := h.sitePlanNames(r)
	for _, p := range plans {
		if p.Node != c.node {
			continue
		}
		st.Rev, st.Image = p.Rev, sitePlanImageURL(p.ID, p.Rev)
		for _, a := range p.Areas {
			if c.tree.visible[a.Target] {
				st.Areas = append(st.Areas, sitePlanStateArea{Target: a.Target, Name: names[a.Target], Points: a.Points, Moved: !c.tree.under(a.Target, c.node)})
			}
		}
	}
	return st, nil
}

func (h *Handler) sitePlanSendState(w http.ResponseWriter, r *http.Request, c sitePlanCtx) {
	st, err := h.sitePlanStateOf(r, c)
	if err != nil {
		h.sitePlanFail(w, r, http.StatusInternalServerError, h.errText(r, err))
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(st)
}

// SitePlanEditor: GET – die Seite; ?teil=1 nur der Editor (Reiter der Anlage), ?teil=json nur der Stand.
func (h *Handler) SitePlanEditor(w http.ResponseWriter, r *http.Request) {
	c, ok := h.sitePlanAccess(w, r)
	if !ok {
		return
	}
	teil := r.URL.Query().Get("teil")
	if teil == "json" {
		h.sitePlanSendState(w, r, c)
		return
	}
	st, err := h.sitePlanStateOf(r, c)
	if err != nil {
		h.sitePlanFail(w, r, http.StatusInternalServerError, h.errText(r, err))
		return
	}
	raw, err := json.Marshal(st)
	if err != nil {
		h.sitePlanFail(w, r, http.StatusInternalServerError, h.errText(r, err))
		return
	}
	lang := h.requestLang(r)
	name := tr(lang, "Gelände")
	if c.node != "" {
		name = h.sitePlanNames(r)[c.node]
	}
	data := SitePlanEditData{Node: c.node, Name: name, Base: c.base, StateJSON: string(raw)}
	t, err := h.tmpl.Clone()
	if err != nil {
		h.sitePlanFail(w, r, http.StatusInternalServerError, h.errText(r, err))
		return
	}
	t = bindLang(t, lang)
	if _, err := t.ParseFiles("web/templates/siteplan_edit.gohtml"); err != nil {
		h.sitePlanFail(w, r, http.StatusInternalServerError, h.errText(r, err))
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if teil != "" {
		err = t.ExecuteTemplate(w, "siteplan-editor", data)
	} else {
		data.BaseData = h.baseData(r, "infrastructure", tr(lang, "Lageplan")+" – "+name, "")
		err = t.ExecuteTemplate(w, frameTemplateName(data), data)
	}
	if err != nil {
		componentLog("infrastruktur").Error().Err(err).Msg("lageplan-editor")
	}
}

// sitePlanImageCheck: PNG, JPEG oder WebP am Inhalt erkannt, mit lesbaren Maßen.
func sitePlanImageCheck(data []byte) (mime string, width, height, status int) {
	if len(data) > sitePlanMaxBytes {
		return "", 0, 0, http.StatusRequestEntityTooLarge
	}
	mime, err := document.AssetMime(data)
	if errors.Is(err, document.ErrAssetSize) {
		return "", 0, 0, http.StatusRequestEntityTooLarge
	}
	if err != nil || mime == "image/gif" {
		return "", 0, 0, http.StatusUnsupportedMediaType
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return "", 0, 0, http.StatusUnsupportedMediaType
	}
	return mime, cfg.Width, cfg.Height, http.StatusOK
}

// SitePlanImageSave: POST …/bild (multipart „file“, „stand“) – Plan anlegen oder Bild ersetzen; Flächen bleiben.
func (h *Handler) SitePlanImageSave(w http.ResponseWriter, r *http.Request) {
	c, ok := h.sitePlanAccess(w, r)
	if !ok {
		return
	}
	const tooBig = "Das Bild ist größer als 10 MB oder fehlt."
	r.Body = http.MaxBytesReader(w, r.Body, sitePlanMaxBytes+(64<<10))
	f, _, err := r.FormFile("file")
	if err != nil {
		h.sitePlanFail(w, r, http.StatusRequestEntityTooLarge, tooBig)
		return
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, sitePlanMaxBytes+1))
	if err != nil {
		h.sitePlanFail(w, r, http.StatusBadRequest, "Das Bild lässt sich nicht lesen.")
		return
	}
	mime, width, height, status := sitePlanImageCheck(data)
	switch status {
	case http.StatusRequestEntityTooLarge:
		h.sitePlanFail(w, r, status, tooBig)
		return
	case http.StatusUnsupportedMediaType:
		h.sitePlanFail(w, r, status, "Erlaubt sind Bilder als PNG, JPEG oder WebP.")
		return
	}
	stand, err := strconv.Atoi(r.FormValue("stand"))
	if err != nil {
		h.sitePlanFail(w, r, http.StatusBadRequest, msgSitePlanStale)
		return
	}
	var sql string
	if stand == 0 {
		sql = `INSERT INTO infra_plans (infrastructure_id, image, mime, width, height, updated_by)
			VALUES (NULLIF($1,'')::uuid, $2, $3, $4, $5, $6::uuid) ON CONFLICT DO NOTHING`
	} else {
		sql = `UPDATE infra_plans SET image = $2, mime = $3, width = $4, height = $5, updated_by = $6::uuid, updated_at = NOW(), rev = nextval('infra_plans_rev')
			WHERE COALESCE(infrastructure_id::text, '') = $1 AND rev = $7`
	}
	args := []any{c.node, data, mime, width, height, getUser(r).ID}
	if stand != 0 {
		args = append(args, stand)
	}
	tag, err := h.db.Exec(r.Context(), sql, args...)
	if err != nil {
		h.sitePlanFail(w, r, http.StatusInternalServerError, h.errText(r, err))
		return
	}
	if tag.RowsAffected() == 0 {
		h.sitePlanFail(w, r, http.StatusConflict, msgSitePlanStale)
		return
	}
	h.sitePlanSendState(w, r, c)
}

func sitePlanPointsOK(pts [][2]float64) bool {
	if len(pts) < sitePlanMinPts || len(pts) > sitePlanMaxPts {
		return false
	}
	for _, p := range pts {
		for _, v := range p {
			if math.IsNaN(v) || v < 0 || v > 1 {
				return false
			}
		}
	}
	return true
}

var (
	errSitePlanStale  = errors.New(msgSitePlanStale)
	errSitePlanTarget = errors.New("Ein Ziel liegt nicht unter diesem Plan oder ist nicht wählbar.")
	errSitePlanMany   = errors.New("Ein Plan hat höchstens 200 Flächen.")
)

// SitePlanAreasSave: POST …/flaechen (JSON {stand, areas}) – ersetzt alle sichtbaren Flächen.
func (h *Handler) SitePlanAreasSave(w http.ResponseWriter, r *http.Request) {
	c, ok := h.sitePlanAccess(w, r)
	if !ok {
		return
	}
	var in struct {
		Stand int            `json:"stand"`
		Areas []sitePlanArea `json:"areas"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(&in); err != nil {
		h.sitePlanFail(w, r, http.StatusBadRequest, "Die Flächen lassen sich nicht lesen.")
		return
	}
	for i := range in.Areas {
		in.Areas[i].Target = strings.ToLower(in.Areas[i].Target)
		if !sitePlanPointsOK(in.Areas[i].Points) {
			h.sitePlanFail(w, r, http.StatusBadRequest, "Eine Fläche braucht 3 bis 100 Ecken innerhalb des Bildes.")
			return
		}
	}
	err := h.sitePlanWriteAreas(r.Context(), c, getUser(r).ID, in.Stand, in.Areas)
	switch {
	case errors.Is(err, errSitePlanStale):
		h.sitePlanFail(w, r, http.StatusConflict, err.Error())
	case errors.Is(err, errSitePlanTarget), errors.Is(err, errSitePlanMany):
		h.sitePlanFail(w, r, http.StatusBadRequest, err.Error())
	case err != nil:
		h.sitePlanFail(w, r, http.StatusInternalServerError, h.errText(r, err))
	default:
		h.sitePlanSendState(w, r, c)
	}
}

func (h *Handler) sitePlanWriteAreas(ctx context.Context, c sitePlanCtx, userID string, stand int, areas []sitePlanArea) error {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var plan string
	// der Stand wird in derselben Anweisung geprüft und weitergezählt (zugleich Sperre des Plans)
	err = tx.QueryRow(ctx, `UPDATE infra_plans SET rev = nextval('infra_plans_rev'), updated_by = $3::uuid, updated_at = NOW()
		WHERE COALESCE(infrastructure_id::text, '') = $1 AND rev = $2 RETURNING id::text`, c.node, stand, userID).Scan(&plan)
	if errors.Is(err, pgx.ErrNoRows) {
		return errSitePlanStale
	}
	if err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `SELECT target_id::text, points FROM infra_plan_areas WHERE plan_id = $1::uuid ORDER BY position, id`, plan)
	if err != nil {
		return err
	}
	var hidden []sitePlanArea
	kept := map[string]int{} // gespeicherte Flächen je Ziel und Form
	for rows.Next() {
		var a sitePlanArea
		var raw []byte
		if err := rows.Scan(&a.Target, &raw); err != nil {
			rows.Close()
			return err
		}
		if err := json.Unmarshal(raw, &a.Points); err != nil {
			rows.Close()
			return err
		}
		kept[sitePlanAreaKey(a)]++
		if !c.tree.visible[a.Target] {
			hidden = append(hidden, a)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, a := range areas {
		if !c.tree.visible[a.Target] {
			return errSitePlanTarget
		}
		if a.Target != c.node && c.tree.under(a.Target, c.node) {
			continue
		}
		// liegt nicht (mehr) darunter: nur unverändert stehen lassen, nicht ändern oder vervielfachen
		k := sitePlanAreaKey(a)
		if kept[k] == 0 {
			return errSitePlanTarget
		}
		kept[k]--
	}
	if len(areas)+len(hidden) > sitePlanMaxAreas {
		return errSitePlanMany
	}
	if _, err := tx.Exec(ctx, `DELETE FROM infra_plan_areas WHERE plan_id = $1::uuid`, plan); err != nil {
		return err
	}
	for i, a := range append(areas, hidden...) {
		raw, err := json.Marshal(a.Points)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO infra_plan_areas (plan_id, target_id, points, position) VALUES ($1::uuid, $2::uuid, $3::jsonb, $4)`,
			plan, a.Target, string(raw), i); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// sitePlanAreaKey: Ziel und Ecken einer Fläche.
func sitePlanAreaKey(a sitePlanArea) string {
	raw, _ := json.Marshal(a.Points)
	return a.Target + string(raw)
}

// SitePlanRemove: POST …/entfernen („stand“) – Plan samt Bild und Flächen löschen.
func (h *Handler) SitePlanRemove(w http.ResponseWriter, r *http.Request) {
	c, ok := h.sitePlanAccess(w, r)
	if !ok {
		return
	}
	stand, err := strconv.Atoi(r.FormValue("stand"))
	if err != nil {
		h.sitePlanFail(w, r, http.StatusBadRequest, msgSitePlanStale)
		return
	}
	tag, err := h.db.Exec(r.Context(), `DELETE FROM infra_plans WHERE COALESCE(infrastructure_id::text, '') = $1 AND rev = $2`, c.node, stand)
	if err != nil {
		h.sitePlanFail(w, r, http.StatusInternalServerError, h.errText(r, err))
		return
	}
	if tag.RowsAffected() == 0 {
		h.sitePlanFail(w, r, http.StatusConflict, msgSitePlanStale)
		return
	}
	h.sitePlanSendState(w, r, c)
}
