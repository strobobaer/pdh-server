package web

import (
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/tooling"
)

// Werkzeugarchiv: Schärfkosten nachtragen, wenn die Rechnung später kommt (0.82.510, Migration 630). In der Akte je
// Ergebnis, am Schärfauftrag und an der Sendung je Werkzeug oder als Gesamtbetrag. Gebucht wird mit tooling.SetCosts.
// Recht: dasselbe wie zum Sehen der Kosten (toolingCostIDs) – schärfen oder bearbeiten, zusammen mit dem Leserecht.

const toolingCostMaxNote = 200

// toolingCostRow: ein Ergebnis im Formular „Kosten nachtragen“.
type toolingCostRow struct {
	Event, ItemID, Seen string
	Title, Label, At    string // Werkzeug (Auftrag) oder Ergebnis (Akte)
	Cost                string // gespeichert
	Value               string // im Feld; nach einem Fehler die Eingabe
}

type toolingCostForm struct {
	URL, Once   string
	Rows        []toolingCostRow
	Open        bool // nach einem Fehler oder über den Verweis
	Order       bool // Gesamtbetrag möglich
	Total, Note string
}

// toolingCostFormFor: nil, wenn es nichts nachzutragen gibt. Nach einem Fehler stehen die Eingaben wieder da.
func toolingCostFormFor(r *http.Request, target string, order bool, rows []toolingCostRow) *toolingCostForm {
	if len(rows) == 0 {
		return nil
	}
	f := &toolingCostForm{URL: target, Once: newBookOnce(), Rows: rows, Order: order, Open: r.URL.Query().Has("kosten")}
	for i := range f.Rows {
		x := &f.Rows[i]
		x.Value = x.Cost
		if r.Method == http.MethodPost && r.PostForm.Has("cost_"+x.Event) {
			f.Open, x.Value = true, r.PostForm.Get("cost_"+x.Event)
		}
	}
	if f.Open && r.Method == http.MethodPost {
		f.Total, f.Note = r.PostForm.Get("cost_total"), r.PostForm.Get("cost_note")
	}
	return f
}

// toolingCostEntries liest das Formular. Zeilen, die niemand geändert hat (alt_), bleiben weg: So stört eine fremde Änderung
// an einer anderen Zeile nicht. Ein Gesamtbetrag verteilt sich auf die Werkzeuge ohne Betrag.
func toolingCostEntries(rows []toolingCostRow, f url.Values) ([]tooling.CostEntry, error) {
	total, err := toolingPosNum(f.Get("cost_total"), "Rechnungsbetrag gesamt")
	if err != nil {
		return nil, inField("cost_total", err)
	}
	if len([]rune(f.Get("cost_note"))) > toolingCostMaxNote {
		return nil, inField("cost_note", errors.New("Ein Text ist zu lang."))
	}
	var out []tooling.CostEntry
	var empty []int
	for _, x := range rows {
		if !f.Has("cost_" + x.Event) {
			continue
		}
		v := strings.TrimSpace(f.Get("cost_" + x.Event))
		c := tooling.CostEntry{ItemID: x.ItemID, EventID: x.Event, Seen: f.Get("seen_" + x.Event)}
		if v == "" && total != nil {
			empty = append(empty, len(out))
			out = append(out, c)
			continue
		}
		if v == strings.TrimSpace(f.Get("alt_"+x.Event)) {
			continue
		}
		if c.Cost, err = toolingPosNum(v, "Kosten"); err != nil {
			return nil, inField("cost_"+x.Event, err)
		}
		out = append(out, c)
	}
	if total != nil {
		if len(empty) == 0 {
			return nil, inField("cost_total", errors.New("Jedes Werkzeug hat schon einen Betrag. Bitte die Beträge einzeln ändern."))
		}
		for i, c := range tooling.Split(*total, len(empty)) {
			out[empty[i]].Cost = &c
		}
	}
	if len(out) == 0 {
		return nil, inField("cost_"+rows[0].Event, errors.New("Bitte mindestens einen Betrag eintragen oder ändern."))
	}
	return out, nil
}

// toolingSaveCosts trägt nach: alle Beträge oder keinen.
func (h *Handler) toolingSaveCosts(r *http.Request, target string, rows []toolingCostRow) error {
	if len(rows) == 0 {
		return tooling.ErrStale
	}
	f, uid, ctx := r.PostForm, getUser(r).ID, r.Context()
	list, err := toolingCostEntries(rows, f)
	if err != nil {
		return err
	}
	basis := toolingBasis{}
	for _, c := range list {
		if !slices.Contains(basis.items, c.ItemID) {
			basis.items = append(basis.items, c.ItemID)
		}
	}
	allowed := func() error {
		for _, id := range basis.items {
			if !h.toolingCostCan(r, id) {
				return errors.New("Keine Berechtigung.")
			}
		}
		return nil
	}
	err = h.toolingBook(ctx, toolingOnce("tooling-cost", target, uid, f.Get("once")), basis, allowed, func(tx pgx.Tx) error {
		_, err := tooling.SetCosts(ctx, tx, list, strings.TrimSpace(f.Get("cost_note")), uid)
		return err
	})
	if errors.Is(err, errBookDone) {
		return nil
	}
	return err
}

// toolingCostCan: Kosten an diesem Werkzeug eintragen.
func (h *Handler) toolingCostCan(r *http.Request, id string) bool {
	return h.toolingCan(r, permToolingSharpen, id) || h.toolingCan(r, permToolingEdit, id)
}

// toolingItemCostRows: Ergebnisse der Akte, zu denen Kosten gehören.
func toolingItemCostRows(id string, sharp []toolingEventRow) []toolingCostRow {
	var out []toolingCostRow
	for _, e := range sharp {
		out = append(out, toolingCostRow{Event: e.ID, ItemID: id, Seen: e.CostSeen, Label: e.Label, At: e.At, Cost: e.Cost})
	}
	return out
}

// toolingOrderCostRows: Werkzeuge des Auftrags mit Ergebnis, deren Kosten die Person eintragen darf.
func (h *Handler) toolingOrderCostRows(r *http.Request, o toolingOrderRow) []toolingCostRow {
	var out []toolingCostRow
	for _, x := range o.Items {
		booked := x.Result == tooling.ResSharpened || x.Result == tooling.ResBlunt || x.Result == tooling.ResRetired
		if booked && x.Event != "" && h.toolingCostCan(r, x.ID) {
			out = append(out, toolingCostRow{Event: x.Event, ItemID: x.ID, Seen: x.CostSeen, Title: joinSub(x.Number, x.Name), Label: x.Label(), At: x.At, Cost: x.Cost})
		}
	}
	return out
}

// ToolingCostWeb: POST /werkzeuge/{id}/kosten.
func (h *Handler) ToolingCostWeb(w http.ResponseWriter, r *http.Request) {
	id, lang := chi.URLParam(r, "id"), h.requestLang(r)
	if !bareUUIDRe.MatchString(id) || !h.toolingCostCan(r, id) {
		http.Error(w, tr(lang, "Keine Berechtigung."), http.StatusForbidden)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, tr(lang, "Die Eingabe konnte nicht gelesen werden."), http.StatusBadRequest)
		return
	}
	events, err := h.toolingEvents(r.Context(), toolingPlaces{lang: lang}, id)
	if err == nil {
		err = h.toolingSaveCosts(r, toolingURL+"/"+id, toolingItemCostRows(id, toolingResultEvents(events)))
	}
	if err != nil {
		toolingFieldHead(w, lang, err)
		h.toolingRender(w, r, id, nil, err, http.StatusUnprocessableEntity)
		return
	}
	http.Redirect(w, r, toolingURL+"/"+id+"?tab=sharpen&msg="+url.QueryEscape(tr(lang, "Kosten gespeichert.")), http.StatusSeeOther)
}

// ToolingOrderCostWeb: POST /werkzeuge/auftraege/{id}/kosten.
func (h *Handler) ToolingOrderCostWeb(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	if err := r.ParseForm(); err != nil {
		http.Error(w, tr(lang, "Die Eingabe konnte nicht gelesen werden."), http.StatusBadRequest)
		return
	}
	o, _, err := h.toolingOrderFor(r, chi.URLParam(r, "id"))
	if err == nil && o == nil {
		http.Error(w, tr(lang, "Diesen Auftrag gibt es nicht."), http.StatusNotFound)
		return
	}
	if err == nil {
		rows := h.toolingOrderCostRows(r, *o)
		if len(rows) == 0 {
			http.Error(w, tr(lang, "Keine Berechtigung."), http.StatusForbidden)
			return
		}
		err = h.toolingSaveCosts(r, o.URL(), rows)
	}
	if err != nil {
		toolingFieldHead(w, lang, err)
		h.toolingOrderRender(w, r, nil, nil, err, http.StatusUnprocessableEntity)
		return
	}
	http.Redirect(w, r, o.URL()+"?msg="+url.QueryEscape(tr(lang, "Kosten gespeichert.")), http.StatusSeeOther)
}

// toolingResultEvents: gültige Ergebnisse beim Schärfen – Reiter „Schärfungen“ und Kosten.
func toolingResultEvents(list []toolingEventRow) []toolingEventRow {
	var out []toolingEventRow
	for _, e := range list {
		if e.Undone == "" && tooling.CostAction(e.Action, e.External || e.Ordered || e.Cost != "") {
			out = append(out, e)
		}
	}
	return out
}
