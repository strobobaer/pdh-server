package web

import (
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
		Picked: map[string]bool{}, CanSharpen: h.hasPerm(r, permToolingSharpen), CanRetire: h.hasPerm(r, permToolingRetire), Now: toolingNow(), Once: newBookOnce()}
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

// ToolingSharpenWeb: POST /werkzeuge/schaerfen – „geschärft zurück“ für die markierten Werkzeuge, alle oder keines.
func (h *Handler) ToolingSharpenWeb(w http.ResponseWriter, r *http.Request) {
	lang, ctx, uid := h.requestLang(r), r.Context(), getUser(r).ID
	if !h.hasPerm(r, permToolingSharpen) {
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
	if err == nil && node != "" {
		var ok bool
		if ok, _, err = h.toolingStorageOK(r, permToolingSharpen, node); err == nil && !ok {
			err = errors.New("Für diesen Lagerort fehlt dir das Recht.")
		}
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
		if !h.toolingCan(r, permToolingSharpen, id) {
			err = errors.New("Mindestens ein Werkzeug gehört zu einer Abteilung, in der du nicht schärfen darfst.")
			break
		}
		in := base
		in.ItemID = id
		if in.Size, err = toolingPosNum(f.Get("size_"+id), "Maß nach dem Schärfen"); err == nil {
			in.Cost, err = toolingPosNum(f.Get("cost_"+id), "Kosten")
		}
		list = append(list, in)
	}
	if err == nil {
		err = h.toolingTx(ctx, toolingOnce("tooling-sharpen", toolingSharpenURL, uid, f.Get("once")), func(tx pgx.Tx) error {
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
