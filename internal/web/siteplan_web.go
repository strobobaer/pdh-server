package web

// Lageplan-Auswahl: Sicht und Auslieferung. Sehen wie im Auswahlbaum daneben (aktive Anlagen, ohne im Bau
// gesperrte), dazu die Stammabteilung eines Administrators. Was die Person nicht sieht, kommt in keiner Antwort
// vor – weder als Fläche noch als Plan; das Bild antwortet 404.

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

// sitePlanTree: der für die Person sichtbare Anlagenbaum, flach.
type sitePlanTree struct {
	visible map[string]bool
	parent  map[string]string
}

// under: liegt id (beliebig tief) unter node? node "" = Gelände, darunter liegt alles.
func (t sitePlanTree) under(id, node string) bool {
	if node == "" {
		return true
	}
	for i := 0; i < 50; i++ {
		id = t.parent[id]
		if id == node {
			return true
		}
		if id == "" {
			break
		}
	}
	return false
}

func (h *Handler) sitePlanTree(r *http.Request) (sitePlanTree, error) {
	t := sitePlanTree{visible: map[string]bool{}, parent: map[string]string{}}
	nodes, err := h.infraTreeForErr(r)
	if err != nil {
		return t, err
	}
	var ids []string
	var walk func([]InfraNodeView, string)
	walk = func(ns []InfraNodeView, parent string) {
		for _, n := range ns {
			t.parent[n.ID] = parent
			if !n.Locked {
				t.visible[n.ID] = true
				ids = append(ids, n.ID)
			}
			walk(n.Children, n.ID)
		}
	}
	walk(nodes, "")
	if h.adminHomeRestricted(r) {
		u := getUser(r)
		depts, ok := h.recordDepartmentsBatch(r.Context(), "infrastructure", ids)
		if !ok {
			return sitePlanTree{}, errors.New(msgAdminHomeDeptErr)
		}
		blocks := h.adminHomeBatchBlocks(r.Context(), u.ID, string(u.Role))
		for _, id := range ids {
			// ohne Zeile = ohne Abteilung (die Sammelabfrage lief), nie gesperrt
			if blocks(depts[id], true) {
				delete(t.visible, id)
			}
		}
	}
	return t, nil
}

// sitePlanVisible: Kennungen der Anlagen, die die Person auf einem Lageplan sehen darf.
func (h *Handler) sitePlanVisible(r *http.Request) (map[string]bool, error) {
	t, err := h.sitePlanTree(r)
	return t.visible, err
}

type sitePlanOut struct {
	Node  string         `json:"node"`
	Image string         `json:"image"`
	W     int            `json:"w"`
	H     int            `json:"h"`
	Areas []sitePlanArea `json:"areas"`
}

func sitePlanImageURL(id string, rev int) string {
	return "/lageplan/bild/" + id + "?v=" + strconv.Itoa(rev)
}

// SitePlanData: GET /lageplan/daten – alle sichtbaren Pläne und Flächen.
func (h *Handler) SitePlanData(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if getUser(r).ID == "" {
		http.Error(w, tr(h.requestLang(r), "Bitte anmelden."), http.StatusUnauthorized)
		return
	}
	if u := getUser(r); u.IsSystemUser { // Terminal: dieselbe Menge wie im Assistenten (terminal_siteplan.go)
		set, err := h.terminalSitePlansNow(r, u.ID)
		if err != nil {
			http.Error(w, h.errText(r, err), http.StatusInternalServerError)
			return
		}
		if set == nil {
			set = &terminalSitePlans{Plans: []sitePlanOut{}}
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(set)
		return
	}
	out := []sitePlanOut{}
	plans, err := h.loadSitePlans(r.Context())
	if err != nil {
		http.Error(w, h.errText(r, err), http.StatusInternalServerError)
		return
	}
	if len(plans) > 0 { // ohne Pläne kein Baum: die Auswahl fragt bei jedem Öffnen
		t, err := h.sitePlanTree(r)
		if err != nil {
			http.Error(w, h.errText(r, err), http.StatusInternalServerError)
			return
		}
		for _, p := range plans {
			if p.Node != "" && !t.visible[p.Node] {
				continue
			}
			o := sitePlanOut{Node: p.Node, Image: sitePlanImageURL(p.ID, p.Rev), W: p.Width, H: p.Height, Areas: []sitePlanArea{}}
			for _, a := range p.Areas {
				if t.visible[a.Target] && t.under(a.Target, p.Node) {
					o.Areas = append(o.Areas, a)
				}
			}
			out = append(out, o)
		}
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{"plans": out})
}

// SitePlanImage: GET /lageplan/bild/{id} – das Bild eines Plans, wenn die Person dessen Anlage sieht.
func (h *Handler) SitePlanImage(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	if getUser(r).ID == "" {
		http.Error(w, tr(lang, "Bitte anmelden."), http.StatusUnauthorized)
		return
	}
	id := chi.URLParam(r, "id")
	if u := getUser(r); u.IsSystemUser {
		h.terminalSitePlanImage(w, r, u.ID, id)
		return
	}
	h.sitePlanSendImage(w, r, id, func(node string) (bool, error) {
		visible, err := h.sitePlanVisible(r)
		return visible[node], err
	})
}

// sitePlanSendImage liefert das Bild eines Plans; sees entscheidet über den Plan einer Anlage (der Geländeplan hat keine).
func (h *Handler) sitePlanSendImage(w http.ResponseWriter, r *http.Request, id string, sees func(node string) (bool, error)) {
	notFound := func() { http.Error(w, tr(h.requestLang(r), "Das Bild gibt es nicht."), http.StatusNotFound) }
	if !isUUIDString(id) {
		notFound()
		return
	}
	var node, mime string
	var rev int
	var data []byte
	err := h.db.QueryRow(r.Context(), `SELECT COALESCE(infrastructure_id::text, ''), rev, mime, image FROM infra_plans WHERE id = $1::uuid`, id).Scan(&node, &rev, &mime, &data)
	if errors.Is(err, pgx.ErrNoRows) {
		notFound()
		return
	}
	if err != nil {
		http.Error(w, h.errText(r, err), http.StatusInternalServerError)
		return
	}
	if node != "" {
		ok, err := sees(node)
		if err != nil {
			http.Error(w, h.errText(r, err), http.StatusInternalServerError)
			return
		}
		if !ok {
			notFound()
			return
		}
	}
	hd := w.Header()
	// jedes Mal nachfragen: wer die Sicht verliert, bekommt das Bild auch nicht mehr aus dem Zwischenspeicher
	etag := `"` + strconv.Itoa(rev) + `"`
	hd.Set("ETag", etag)
	hd.Set("Cache-Control", "private, no-cache")
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	hd.Set("Content-Type", mime)
	hd.Set("Content-Length", strconv.Itoa(len(data)))
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	hd.Set("Content-Disposition", "inline")
	_, _ = w.Write(data)
}
