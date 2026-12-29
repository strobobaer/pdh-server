package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/tooling"
)

// Werkzeugarchiv: Schärfen (/werkzeuge/schaerfen) – was wartet, „geschärft zurück“ für mehrere auf einmal und die
// offenen Vorschläge zum Ausmustern. Schärfauftrag und Versand folgen mit Paket 3.

type toolingSharpenData struct {
	BaseData
	Waiting, Proposed []toolingItem
	Picked            map[string]bool
	Last              map[string]string // letzter Schritt je wartendem Werkzeug
	F                 url.Values
	Storages          []partnerOption
	CanSharpen        bool
	CanRetire         bool
	Now, Once         string
	Msg, Err          string
}

// ToolingSharpenPage: GET /werkzeuge/schaerfen.
func (h *Handler) ToolingSharpenPage(w http.ResponseWriter, r *http.Request) {
	h.toolingSharpenRender(w, r, nil, "", http.StatusOK)
}

func (h *Handler) toolingSharpenRender(w http.ResponseWriter, r *http.Request, form url.Values, msg string, status int) {
	lang := h.requestLang(r)
	if !h.hasPerm(r, permToolingView) {
		http.Error(w, tr(lang, "Keine Berechtigung."), http.StatusForbidden)
		return
	}
	d := toolingSharpenData{BaseData: h.baseData(r, "tooling-sharpen", "Schärfen", tr(lang, "Werkzeuge")), F: form, Err: msg, Msg: r.URL.Query().Get("msg"),
		Picked: map[string]bool{}, CanSharpen: h.toolingMay(r, permToolingSharpen), CanRetire: h.toolingMay(r, permToolingRetire), Now: toolingNow(), Once: newBookOnce()}
	all, places, err := h.toolingAll(r)
	if err != nil {
		componentLog("werkzeuge").Error().Err(err).Msg("schärfen laden")
		d.Err = tr(lang, "Die Werkzeuge konnten gerade nicht geladen werden.")
	}
	for _, t := range all {
		switch t.Status {
		case tooling.Waiting:
			d.Waiting = append(d.Waiting, t)
		case tooling.Proposed:
			d.Proposed = append(d.Proposed, t)
		}
	}
	if d.Last, err = h.toolingLastSteps(r.Context(), d.Waiting); err != nil {
		componentLog("werkzeuge").Error().Err(err).Msg("schärfen laden")
		d.Err = tr(lang, "Die Werkzeuge konnten gerade nicht geladen werden.")
	}
	d.Storages = places.storages
	if d.F == nil {
		d.F = url.Values{}
	}
	for _, id := range d.F["ids"] {
		d.Picked[id] = true
	}
	band, _ := h.toolingBand(r, &d.BaseData)
	attachAreaBand(&d.BaseData, "tooling", tplListe, areaStd{None: true}, band)
	h.toolingRenderStatus(w, status, "tooling_sharpen", d)
}

// toolingLastSteps: letzter Schritt je Werkzeug. Das Formular schickt ihn mit, damit nichts zweimal gebucht wird.
func (h *Handler) toolingLastSteps(ctx context.Context, list []toolingItem) (map[string]string, error) {
	out := map[string]string{}
	ids := make([]string, 0, len(list))
	for _, t := range list {
		ids = append(ids, t.ID)
	}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := h.db.Query(ctx, `SELECT DISTINCT ON (item_id) item_id::text, id::text FROM tooling_events
		WHERE item_id = ANY($1::uuid[]) AND undone_at IS NULL AND action <> 'create' ORDER BY item_id, seq DESC`, ids)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var item, step string
		if err := rows.Scan(&item, &step); err != nil {
			return out, err
		}
		out[item] = step
	}
	return out, rows.Err()
}

// ToolingSharpenWeb: POST /werkzeuge/schaerfen – „geschärft zurück“ für die markierten Werkzeuge, alle oder keines.
func (h *Handler) ToolingSharpenWeb(w http.ResponseWriter, r *http.Request) {
	lang, ctx, uid := h.requestLang(r), r.Context(), getUser(r).ID
	if !h.toolingMay(r, permToolingSharpen) {
		http.Error(w, tr(lang, "Keine Berechtigung."), http.StatusForbidden)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, tr(lang, "Die Eingabe konnte nicht gelesen werden."), http.StatusBadRequest)
		return
	}
	f := r.PostForm
	ids := slices.Clone(f["ids"])
	sort.Strings(ids) // feste Sperrreihenfolge
	ids = slices.Compact(ids)
	node := strings.TrimSpace(f.Get("storage_node_id"))
	at, err := toolingWhen(f.Get("at"), f.Get("at0"))
	switch {
	case err != nil:
	case len(ids) == 0:
		err = errors.New("Bitte mindestens ein Werkzeug ankreuzen.")
	case len(ids) > 500 || slices.ContainsFunc(ids, func(id string) bool { return !bareUUIDRe.MatchString(id) }) || (node != "" && !bareUUIDRe.MatchString(node)):
		err = errors.New("Ungültige Auswahl.")
	case len([]rune(f.Get("note"))) > 2000:
		err = errors.New("Ein Text ist zu lang.")
	}
	var base tooling.SharpenedInput
	if err == nil {
		base, err = toolingSharpenedInput(r, at, node, strings.TrimSpace(f.Get("note")), uid)
	}
	var list []tooling.SharpenedInput
	for _, id := range ids {
		if err != nil {
			break
		}
		in := base
		in.ItemID, in.Expect = id, strings.TrimSpace(f.Get("letzter_"+id))
		if in.Size, err = toolingPosNum(f.Get("size_"+id), "Maß nach dem Schärfen"); err == nil {
			in.Cost, err = toolingPosNum(f.Get("cost_"+id), "Kosten")
		}
		list = append(list, in)
	}
	if err == nil {
		allowed := func() error {
			for _, id := range ids {
				if !h.toolingCan(r, permToolingSharpen, id) {
					return errors.New("Mindestens ein Werkzeug gehört zu einer Abteilung, in der du nicht schärfen darfst.")
				}
			}
			return h.toolingNodeAllowed(r, permToolingSharpen, node)
		}
		err = h.toolingBook(ctx, toolingOnce("tooling-sharpen", toolingSharpenURL, uid, f.Get("once")), toolingBasis{items: ids, nodes: []string{node}}, allowed, func(tx pgx.Tx) error {
			for _, in := range list {
				if err := tooling.Sharpened(ctx, tx, in); err != nil {
					return err
				}
			}
			return nil
		})
	}
	if err != nil && !errors.Is(err, errBookDone) {
		h.toolingSharpenRender(w, r, f, toolingErr(lang, err), http.StatusUnprocessableEntity)
		return
	}
	http.Redirect(w, r, toolingSharpenURL+"?msg="+url.QueryEscape(fmt.Sprintf(tr(lang, "%d Schärfungen gebucht."), len(ids))), http.StatusSeeOther)
}
