package web

// Verwaltungsbaum sortieren (Entwurf docs/superpowers/specs/2026-12-24-baum-stammdaten-design.md, Teil 3).
// settings_tree.go bleibt die Quelle für Namen, Adressen und Rechte. In den Firmeneinstellungen
// (app_settings, keyTreeOrder) steht nur, welcher Schlüssel in welcher Gruppe an welchem Platz steht.
// Sicht und Rechte ändern sich dadurch nicht.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"

	"github.com/jackc/pgx/v5"
)

const (
	keyTreeOrder  = "settings.tree_order"
	permTreeOrder = "system.tree_order"
	treeOrderPath = "/admin/gestaltung/baum"
)

// treeOrder: gespeicherte Ordnung – Gruppen der Reihe nach, je Gruppe ihre Blätter.
type treeOrder struct {
	Groups []string            `json:"g,omitempty"`
	Leaves map[string][]string `json:"l,omitempty"`
}

// parseTreeOrder: leer oder unlesbar = Vorgabe.
func parseTreeOrder(raw string) treeOrder {
	var o treeOrder
	if json.Unmarshal([]byte(raw), &o) != nil {
		return treeOrder{}
	}
	return o
}

// applyTreeOrder: die Gruppen in der gespeicherten Ordnung. Unbekannte und doppelte Schlüssel zählen
// nicht; was nicht gespeichert ist (neue Seiten späterer Updates), folgt in seiner Vorgabe-Gruppe am Ende.
func applyTreeOrder(groups []settingsGroupDef, o treeOrder) []settingsGroupDef {
	leaves := map[string]settingsLeafDef{}
	at := map[string]int{} // Gruppe → Platz in out
	for _, g := range groups {
		for _, l := range g.Leaves {
			leaves[l.Key] = l
		}
	}
	out := make([]settingsGroupDef, 0, len(groups))
	add := func(key string) {
		if _, done := at[key]; done {
			return
		}
		for _, g := range groups {
			if g.Key == key {
				at[key] = len(out)
				out = append(out, settingsGroupDef{Key: g.Key, Label: g.Label, Icon: g.Icon})
				return
			}
		}
	}
	for _, k := range o.Groups {
		add(k)
	}
	for _, g := range groups {
		add(g.Key)
	}
	placed := map[string]bool{}
	for i := range out {
		for _, k := range o.Leaves[out[i].Key] {
			if l, ok := leaves[k]; ok && !placed[k] {
				out[i].Leaves = append(out[i].Leaves, l)
				placed[k] = true
			}
		}
	}
	for _, g := range groups {
		for _, l := range g.Leaves {
			if !placed[l.Key] {
				i := at[g.Key]
				out[i].Leaves = append(out[i].Leaves, l)
			}
		}
	}
	return out
}

func treeOrderOf(groups []settingsGroupDef) treeOrder {
	o := treeOrder{Leaves: map[string][]string{}}
	for _, g := range groups {
		o.Groups = append(o.Groups, g.Key)
		for _, l := range g.Leaves {
			o.Leaves[g.Key] = append(o.Leaves[g.Key], l.Key)
		}
	}
	return o
}

// moveTreeItem: item vor before stellen ("" = ans Ende). item "g:…" = Gruppe (group bleibt leer),
// sonst ein Blatt, das in die Gruppe group kommt. ok = false: unbekannt oder unsinnig.
func moveTreeItem(groups []settingsGroupDef, item, group, before string) ([]settingsGroupDef, bool) {
	if item == before {
		return nil, false
	}
	o := treeOrderOf(groups)
	insert := func(list []string) ([]string, bool) {
		i := len(list)
		if before != "" {
			if i = slices.Index(list, before); i < 0 {
				return nil, false
			}
		}
		return slices.Insert(list, i, item), true
	}
	if i := slices.Index(o.Groups, item); i >= 0 {
		list, ok := insert(slices.Delete(o.Groups, i, i+1))
		o.Groups = list
		return applyTreeOrder(groups, o), ok
	}
	if !slices.Contains(o.Groups, group) {
		return nil, false
	}
	found := false
	for g, list := range o.Leaves {
		if i := slices.Index(list, item); i >= 0 {
			o.Leaves[g] = slices.Delete(list, i, i+1)
			found = true
		}
	}
	list, ok := insert(o.Leaves[group])
	if !found || !ok {
		return nil, false
	}
	o.Leaves[group] = list
	// Vorgabe-Gruppen ohne die verschobene Zuordnung: applyTreeOrder nimmt die gespeicherte zuerst
	return applyTreeOrder(groups, o), true
}

// groups: die Gruppen des Einstellbaums in der Ordnung der Firma.
func (c settingsCan) groups() []settingsGroupDef {
	return applyTreeOrder(settingsGroups, c.Order)
}

// readTreeOrder: anders als getUpdateSetting mit Fehler – ein Lesefehler darf beim Speichern nie
// die Ordnung der Firma durch die Vorgabe ersetzen.
func (h *Handler) readTreeOrder(ctx context.Context) (treeOrder, error) {
	if h.db == nil { // nur Tests ohne Datenbank
		return parseTreeOrder(h.getUpdateSetting(ctx, keyTreeOrder, "")), nil
	}
	var raw string
	err := h.db.QueryRow(ctx, `SELECT value FROM app_settings WHERE key=$1`, keyTreeOrder).Scan(&raw)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return treeOrder{}, err
	}
	return parseTreeOrder(raw), nil
}

// companyTreeOrder: für die Anzeige – bei einem Lesefehler die Vorgabe.
func (h *Handler) companyTreeOrder(ctx context.Context) treeOrder {
	o, _ := h.readTreeOrder(ctx)
	return o
}

// Seite „Verwaltungsbaum ordnen“.

// treeOrderMove: Ziel eines Knopfs nach oben bzw. unten; nil = geht nicht weiter.
type treeOrderMove struct{ Before string }

type treeOrderItem struct {
	Key, Label, Icon string
	Up, Down         *treeOrderMove
}

type treeOrderGroup struct {
	treeOrderItem
	Leaves []treeOrderItem
}

// UITreeOrderData: Daten der Seite ui_tree_order.
type UITreeOrderData struct {
	BaseData
	Groups []treeOrderGroup
	Saved  bool
}

// setTreeMoves: Ziele für nach oben / unten unter den sichtbaren Nachbarn.
func setTreeMoves(items []*treeOrderItem) {
	for i, it := range items {
		if i > 0 {
			it.Up = &treeOrderMove{Before: items[i-1].Key}
		}
		if i+1 < len(items) {
			it.Down = &treeOrderMove{}
			if i+2 < len(items) {
				it.Down.Before = items[i+2].Key
			}
		}
	}
}

// treeOrderView: nur was die Person sehen darf. Gruppen ohne sichtbares Blatt stehen nicht in der
// Liste (wie im Baum), bleiben aber Ziel von „In Gruppe“.
func treeOrderView(groups []settingsGroupDef, c settingsCan, lang string) []treeOrderGroup {
	var out []treeOrderGroup
	for _, g := range groups {
		v := treeOrderGroup{treeOrderItem: treeOrderItem{Key: g.Key, Label: tr(lang, g.Label), Icon: g.Icon}}
		for _, l := range g.Leaves {
			if l.Show(c) {
				v.Leaves = append(v.Leaves, treeOrderItem{Key: l.Key, Label: tr(lang, l.Label), Icon: settingsLeafIcon(l)})
			}
		}
		out = append(out, v)
	}
	var shown []*treeOrderItem
	for i := range out {
		var leaves []*treeOrderItem
		for j := range out[i].Leaves {
			leaves = append(leaves, &out[i].Leaves[j])
		}
		setTreeMoves(leaves)
		if len(leaves) > 0 {
			shown = append(shown, &out[i].treeOrderItem)
		}
	}
	setTreeMoves(shown)
	return out
}

// TreeOrderPage: GET /admin/gestaltung/baum – Recht „Verwaltungsbaum ordnen“ überall.
func (h *Handler) TreeOrderPage(w http.ResponseWriter, r *http.Request) {
	if !h.coreMay(r, permTreeOrder) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	o, err := h.readTreeOrder(r.Context())
	if err != nil {
		http.Error(w, "nicht lesbar", http.StatusInternalServerError)
		return
	}
	d := UITreeOrderData{BaseData: h.baseData(r, "tree-order", "Verwaltungsbaum ordnen", "Verwaltungsbaum ordnen"),
		Saved: r.URL.Query().Get("saved") == "1"}
	d.Groups = treeOrderView(applyTreeOrder(settingsGroups, o), h.settingsCanFor(r, &d.BaseData), d.Lang)
	h.render(w, "ui_tree_order", d)
}

// TreeOrderSaveWeb: POST /admin/gestaltung/baum – item/group/before verschiebt, reset=1 stellt die
// Vorgabe her. Gilt für alle.
func (h *Handler) TreeOrderSaveWeb(w http.ResponseWriter, r *http.Request) {
	if !h.coreMay(r, permTreeOrder) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	value, anchor := "", ""
	if r.FormValue("reset") != "1" {
		o, err := h.readTreeOrder(r.Context())
		if err != nil {
			http.Error(w, "nicht gespeichert", http.StatusInternalServerError)
			return
		}
		// Kein Sichtcheck: verschieben zeigt nichts an und gibt nichts frei.
		item := r.FormValue("item")
		next, ok := moveTreeItem(applyTreeOrder(settingsGroups, o), item, r.FormValue("group"), r.FormValue("before"))
		if !ok {
			http.Error(w, "unbekanntes Ziel", http.StatusBadRequest)
			return
		}
		raw, err := json.Marshal(treeOrderOf(next))
		if err != nil {
			http.Error(w, "nicht gespeichert", http.StatusInternalServerError)
			return
		}
		value, anchor = string(raw), "#k-"+item
	}
	if err := h.setUpdateSetting(r.Context(), keyTreeOrder, value); err != nil {
		http.Error(w, "nicht gespeichert", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, treeOrderPath+"?saved=1"+anchor, http.StatusSeeOther)
}
