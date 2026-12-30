package web

import (
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Werkzeugarchiv: Etiketten (Paket 4). GET /werkzeuge/etiketten?werkzeug=<id> (mehrfach), ?reihe=<id> (alle zusammen mit diesem
// Werkzeug angelegten) oder ?liste=1 mit dem Filter der Liste
// zeigt die gemeinsame Druckvorschau der Etiketten (labels.go), POST …/print druckt genau diese (label_send.go). Vorlagen der Art
// „Werkzeug“ kommen aus dem Etiketten-Designer. Es erscheinen nur Werkzeuge, die die Person sehen darf.

const toolingLabelsURL = toolingURL + "/etiketten"

func (h *Handler) toolingLabelItems(r *http.Request, q url.Values) ([]labelItem, error) {
	ids := map[string]bool{}
	for _, id := range q["werkzeug"] {
		if bareUUIDRe.MatchString(id) {
			ids[strings.ToLower(id)] = true
		}
	}
	if id := q.Get("reihe"); len(ids) == 0 && bareUUIDRe.MatchString(id) {
		row, err := h.toolingRowIDs(r, id)
		if err != nil {
			componentLog("werkzeuge").Error().Err(err).Msg("reihe für etiketten laden")
			return nil, errors.New("Die Werkzeuge konnten gerade nicht geladen werden.")
		}
		for _, x := range row {
			ids[x] = true
		}
	}
	if len(ids) == 0 && q.Get("liste") != "1" {
		return nil, nil
	}
	all, places, err := h.toolingAll(r)
	if err != nil {
		componentLog("werkzeuge").Error().Err(err).Msg("etiketten laden")
		return nil, errors.New("Die Werkzeuge konnten gerade nicht geladen werden.")
	}
	d := toolingListData{Rows: all}
	if len(ids) == 0 {
		d = toolingListIn(q)
		h.toolingPick(r, &d, all, places)
	}
	base := h.publicBaseURL(r)
	var items []labelItem
	for _, t := range d.Rows {
		if len(ids) > 0 && !ids[t.ID] {
			continue
		}
		if len(items) == maxLabels {
			return nil, errors.New("Das sind mehr als 1000 Etiketten. Bitte die Liste vorher filtern.")
		}
		items = append(items, toolingLabel(t, base))
	}
	return items, nil
}

func (h *Handler) toolingRowIDs(r *http.Request, id string) ([]string, error) {
	rows, err := h.db.Query(r.Context(), `SELECT i.id::text FROM tooling_items i WHERE `+toolingRowSame(1), id)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// toolingLabel: ein Etikett. Die eingravierte Nummer steht unten rechts – mit ihr findet man das Werkzeug auch ohne Etikett.
func toolingLabel(t toolingItem, base string) labelItem {
	it := labelItem{PartID: t.ID, LocationLeaf: t.Name, Name: strings.Join(strings.Fields(t.Kind+" "+t.Model+" "+t.Dims), " "), Category: t.StoragePath,
		PartNumber: t.Number, NumKey: "Werkzeug-Nr.", URL: base + t.URL()}
	if t.Engraved != "" {
		it.RightKey, it.Right = "Gravur", t.Engraved
	}
	it = assetLabel("tool", it, "")
	it.Values["dims"], it.Values["maker"] = t.Dims, t.Manufacturer
	return it
}

// ToolingLabelsPage: GET /werkzeuge/etiketten.
func (h *Handler) ToolingLabelsPage(w http.ResponseWriter, r *http.Request) {
	if !h.hasPerm(r, permToolingView) {
		http.Error(w, tr(h.requestLang(r), "Keine Berechtigung."), http.StatusForbidden)
		return
	}
	q := r.URL.Query()
	data := LabelsPageData{
		Size: labelSizeByKey(q.Get("size")), Sizes: labelSizes,
		Copies: clampInt(q.Get("copies"), 1, 1, 50), Start: clampInt(q.Get("start"), 0, 0, 40),
		ShowCat: q.Get("cat_line") != "0",
		Title:   "Werkzeug-Etiketten",
		Logo:    h.labelLogo(),
		Action:  toolingLabelsURL, PrintURL: toolingLabelsURL + "/print", Assets: true, DesignKind: "tool",
	}
	for _, k := range []string{"werkzeug", "reihe", "liste", "zustand", "q", "art", "hersteller", "nach", "anlage"} {
		for _, v := range q[k] {
			data.Params = append(data.Params, struct{ Key, Value string }{k, v})
		}
	}
	items, err := h.toolingLabelItems(r, q)
	if err != nil {
		data.Error = tr(h.requestLang(r), err.Error())
	}
	h.renderLabelsPage(w, r, data, items)
}

// ToolingLabelsPrintWeb: POST /werkzeuge/etiketten/print – bestätigter Druck.
func (h *Handler) ToolingLabelsPrintWeb(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	if !h.hasPerm(r, permToolingView) {
		writeGlobalBoardError(w, http.StatusForbidden, tr(lang, "Keine Berechtigung."))
		return
	}
	_ = r.ParseForm()
	items, err := h.toolingLabelItems(r, r.Form)
	if err != nil {
		writeGlobalBoardError(w, http.StatusBadRequest, tr(lang, err.Error()))
		return
	}
	if len(items) == 0 {
		if !h.labelHandGone(w, r, "tool", false) {
			writeGlobalBoardError(w, http.StatusBadRequest, tr(lang, "Keine Etiketten für diese Auswahl"))
		}
		return
	}
	h.printLabelItems(w, r, items)
}
