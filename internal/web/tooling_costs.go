package web

import (
	"errors"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/tooling"
)

// Werkzeugarchiv: Schärfkosten nachtragen, wenn die Rechnung später kommt (0.82.511, Migration 630). In der Akte je
// Ergebnis, am Schärfauftrag und an der Sendung je Werkzeug oder als Gesamtbetrag. Gebucht wird mit tooling.SetCosts.
// Recht: dasselbe wie zum Sehen der Kosten (toolingCostIDs) – schärfen oder bearbeiten, zusammen mit dem Leserecht.

const toolingCostMaxNote = 200

// toolingCostRow: ein Ergebnis im Formular „Kosten nachtragen“.
type toolingCostRow struct {
	Event, ItemID, Seen string
	Title, Label, At    string // Werkzeug (Auftrag) oder Ergebnis (Akte)
	Cost                string // gespeichert
	Value               string // im Feld; nach einem Fehler die Eingabe
	Rejected            string // abgewiesene Eingabe: Inzwischen hat jemand anderes diesen Betrag geändert
}

type toolingCostForm struct {
	URL, Once   string
	Rows        []toolingCostRow
	Open        bool // nach einem Fehler oder über den Verweis
	Order       bool // Auftrag: je Zeile ein Werkzeug
	Away        int  // Werkzeuge des Auftrags noch ohne Ergebnis
	Whole       bool // Gesamtbetrag möglich: Die Person darf an jedem Werkzeug des Auftrags Kosten eintragen
	Total, Note string
}

// toolingCostFormFor: nil, wenn es nichts nachzutragen gibt. Nach einem Fehler stehen die Eingaben wieder da – außer in Zeilen,
// die inzwischen jemand anderes geändert hat: Dort steht der neue Betrag im Feld und die eigene Eingabe daneben. Wer sie
// trotzdem will, trägt sie ein zweites Mal ein; so überschreibt niemand eine Änderung, die er nicht gesehen hat.
func toolingCostFormFor(r *http.Request, target string, order bool, rows []toolingCostRow) *toolingCostForm {
	if len(rows) == 0 {
		return nil
	}
	f := &toolingCostForm{URL: target, Once: newBookOnce(), Rows: rows, Order: order, Open: r.URL.Query().Has("kosten")}
	for i := range f.Rows {
		x := &f.Rows[i]
		x.Value = x.Cost
		if r.Method != http.MethodPost || !r.PostForm.Has("cost_"+x.Event) {
			continue
		}
		f.Open = true
		mine, before := strings.TrimSpace(r.PostForm.Get("cost_"+x.Event)), strings.TrimSpace(r.PostForm.Get("alt_"+x.Event))
		switch {
		case r.PostForm.Get("seen_"+x.Event) == x.Seen:
			x.Value = mine
		case mine != before && mine != x.Cost:
			if x.Rejected = mine; mine == "" {
				x.Rejected = "–"
			}
		}
	}
	if f.Open && r.Method == http.MethodPost {
		f.Total, f.Note = r.PostForm.Get("cost_total"), r.PostForm.Get("cost_note")
	}
	return f
}

// toolingCostEntries liest das Formular. Zeilen, die niemand geändert hat (alt_), bleiben weg: So stört eine fremde Änderung
// an einer anderen Zeile nicht. Der Gesamtbetrag ist die ganze Rechnung: Was schon an einem Werkzeug steht, wird abgezogen, der
// Rest verteilt sich auf die Werkzeuge ohne Betrag. Dann gehen alle Zeilen samt gesehenem Stand mit – so prüft die Buchung unter
// der Sperre auch die Beträge, mit denen hier gerechnet wurde.
func toolingCostEntries(rows []toolingCostRow, f url.Values) ([]tooling.CostEntry, error) {
	total, err := toolingEuro(f.Get("cost_total"), "Rechnungsbetrag gesamt")
	if err != nil {
		return nil, inField("cost_total", err)
	}
	if len([]rune(f.Get("cost_note"))) > toolingCostMaxNote {
		return nil, inField("cost_note", errors.New("Ein Text ist zu lang."))
	}
	for k := range f { // gezeigtes Ergebnis inzwischen zurückgenommen: nicht still auslassen
		ev, ok := strings.CutPrefix(k, "seen_") // steht in jeder gezeigten Zeile
		if ok && !slices.ContainsFunc(rows, func(x toolingCostRow) bool { return x.Event == ev }) &&
			(total != nil || strings.TrimSpace(f.Get("cost_"+ev)) != strings.TrimSpace(f.Get("alt_"+ev))) {
			return nil, tooling.ErrStale
		}
	}
	var out []tooling.CostEntry
	var empty []int
	var booked int64 // Cent
	for _, x := range rows {
		if !f.Has("cost_" + x.Event) {
			if total != nil { // eben erst zurückgekommen
				return nil, tooling.ErrStale
			}
			continue
		}
		v := strings.TrimSpace(f.Get("cost_" + x.Event))
		c := tooling.CostEntry{ItemID: x.ItemID, EventID: x.Event, Seen: f.Get("seen_" + x.Event)}
		if v == "" && total != nil {
			empty = append(empty, len(out))
			out = append(out, c)
			continue
		}
		if total == nil && v == strings.TrimSpace(f.Get("alt_"+x.Event)) {
			continue
		}
		if c.Cost, err = toolingEuro(v, "Kosten"); err != nil {
			return nil, inField("cost_"+x.Event, err)
		}
		if c.Cost != nil {
			booked += toolingCents(*c.Cost)
		}
		out = append(out, c)
	}
	if total != nil {
		rest := toolingCents(*total) - booked
		switch {
		case len(empty) == 0:
			return nil, inField("cost_total", errors.New("Jedes Werkzeug hat schon einen Betrag. Bitte die Beträge einzeln ändern."))
		case rest < 0:
			return nil, inField("cost_total", trErrorf("Bei den Werkzeugen stehen schon %s €, das ist mehr als der Rechnungsbetrag. Bitte die Beträge einzeln prüfen.", toolingMoney(float64(booked)/100)))
		case rest == 0 && booked > 0:
			return nil, inField("cost_total", errors.New("Die Rechnung ist schon ganz verteilt. Bitte die fehlenden Beträge einzeln eintragen (0 heißt kostenlos)."))
		case rest < int64(len(empty)):
			return nil, inField("cost_total", errors.New(toolingCostTooSmall))
		}
		for i, c := range tooling.Split(float64(rest)/100, len(empty)) {
			out[empty[i]].Cost = &c
		}
	}
	if len(out) == 0 {
		return nil, inField("cost_"+rows[0].Event, errors.New("Bitte mindestens einen Betrag eintragen oder ändern."))
	}
	return out, nil
}

// toolingCostTooSmall: Ein Werkzeug bekäme 0,00, und das hieße „kostenlos“.
const toolingCostTooSmall = "Der Betrag reicht nicht für jedes Werkzeug. Bitte die Beträge einzeln eintragen (0 heißt kostenlos)."

func toolingCents(v float64) int64 { return int64(math.Round(v * 100)) }

// toolingSaveCosts trägt nach: alle Beträge oder keinen. order = Auftrag, dessen Rechnungsbetrag verteilt werden darf ("" = keiner).
func (h *Handler) toolingSaveCosts(r *http.Request, target, order string, rows []toolingCostRow) error {
	if len(rows) == 0 {
		return tooling.ErrStale
	}
	f, uid, ctx := r.PostForm, getUser(r).ID, r.Context()
	whole := strings.TrimSpace(f.Get("cost_total")) != ""
	if whole && order == "" {
		return inField("cost_total", errors.New(toolingCostPartly))
	}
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
		if _, err := tooling.SetCosts(ctx, tx, list, strings.TrimSpace(f.Get("cost_note")), uid); err != nil || !whole {
			return err
		}
		return tooling.CostsComplete(ctx, tx, order, list)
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

// toolingCostPartly verrät weder Namen noch Beträge der anderen Werkzeuge.
const toolingCostPartly = "Den Gesamtbetrag kannst du hier nicht verteilen: Zum Auftrag gehören Werkzeuge, bei denen du keine Kosten eintragen darfst. Bitte die Beträge einzeln eintragen."

// toolingCostWhole: Darf die Person an jedem Werkzeug des Auftrags Kosten eintragen?
func (h *Handler) toolingCostWhole(r *http.Request, o toolingOrderRow) bool {
	return o.Others == 0 && !slices.ContainsFunc(o.Items, func(x toolingOrderItem) bool {
		return x.Result != tooling.ResUndone && !h.toolingCostCan(r, x.ID)
	})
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

func toolingCostStatus(err error) int {
	if errors.Is(err, tooling.ErrStale) {
		return http.StatusConflict
	}
	return http.StatusUnprocessableEntity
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
		err = h.toolingSaveCosts(r, toolingURL+"/"+id, "", toolingItemCostRows(id, toolingResultEvents(events)))
	}
	if err != nil {
		toolingFieldHead(w, lang, err)
		h.toolingRender(w, r, id, nil, err, toolingCostStatus(err))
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
		order := ""
		if h.toolingCostWhole(r, *o) {
			order = o.ID
		}
		err = h.toolingSaveCosts(r, o.URL(), order, rows)
	}
	if err != nil {
		toolingFieldHead(w, lang, err)
		h.toolingOrderRender(w, r, nil, nil, err, toolingCostStatus(err))
		return
	}
	http.Redirect(w, r, o.URL()+"?msg="+url.QueryEscape(tr(lang, "Kosten gespeichert.")), http.StatusSeeOther)
}

// toolingSharpEvents: gültige Ergebnisse beim Schärfen – Reiter „Schärfungen“ samt Summe.
func toolingSharpEvents(list []toolingEventRow) []toolingEventRow {
	return slices.DeleteFunc(slices.Clone(list), func(e toolingEventRow) bool { return e.Undone != "" || !tooling.SharpCost(e.Action, e.Ordered) })
}

// toolingResultEvents: gültige Schritte, an denen ein Betrag stehen darf – „Kosten nachtragen“.
func toolingResultEvents(list []toolingEventRow) []toolingEventRow {
	var out []toolingEventRow
	for _, e := range list {
		if e.Undone == "" && tooling.CostAction(e.Action, e.External || e.Ordered || e.Cost != "") {
			out = append(out, e)
		}
	}
	return out
}
