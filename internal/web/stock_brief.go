package web

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	"pdh/internal/core/listsort"
)

// Kurzansicht einer Zeile der Ersatzteilliste im neuen Rahmen (Baum und Detail – Paket 2
// Material, Plan 2026-12-02, Architektur 2): wie die Kurzansicht der Vorgänge (0.82.99,
// work_brief.go) klappt ein Klick auf die Zeile Eckdaten unter ihr auf – Bestand je Lagerort,
// Mindest- und Kritischer Bestand, reserviert, Hauptlieferant und die letzten Bewegungen.
// Knöpfe gibt es keine: template.wa-brief-ribbon bringt die Menüband-Gruppen „Ersatzteil“
// und „Reiter“ für genau dieses Teil mit, pdh-tree.js tauscht sie ohne Änderung aus.
// Sichtbarkeit wie die Detailseite (Lager-Recht und Abteilung, sonst 404).

const partBriefMovesMax = 5 // letzte Bewegungen

type partBriefData struct {
	ID, Name, Number, Unit, Category string
	StatusLabel, StatusClass         string
	Stock, Min, Crit, Reserved       string // Mengen (formatQty); Reserved "" = keine
	Supplier, SupplierID             string // Hauptlieferant
	Locs                             []PartStockRow
	Moves                            []PartMovementRow
	Lang                             string
	Groups                           []ribbonGroup // Menüband für dieses Teil (Ersatzteil, Reiter)
	InfraName                        string        // Anlage des Teils
	LastCounted                      string        // „zuletzt gezählt“ (stock_counted.go)
}

func (d partBriefData) Language() string { return d.Lang }

// PartBrief: GET /inventory/{id}/brief – Kurzansicht unter der Zeile der Ersatzteilliste.
func (h *Handler) PartBrief(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	// wie die Detailseite: ohne Lager-Recht oder fremde Abteilung = nicht vorhanden
	if !bareUUIDRe.MatchString(id) || !h.canSeeInventory(r) || !h.canSeePart(r, id) || h.db == nil {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()
	p, err := h.loadPartMaster(ctx, id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	lang := h.requestLang(r)
	h.partMaskInfra(r, &p)
	d := partBriefData{ID: p.ID, Name: p.Name, Number: p.PartNumber, Unit: p.Unit, Category: p.Category,
		StatusLabel: tr(lang, p.StatusLabel), StatusClass: p.StatusClass, InfraName: p.InfraName,
		Stock: formatQty(p.StockQty), Min: formatQty(p.MinQty), Crit: formatQty(p.CriticalQty), Lang: lang}
	if p.ReservedQty > 0 {
		d.Reserved = formatQty(p.ReservedQty)
	}
	if sup := h.partSuppliers(ctx, id); len(sup) > 0 { // bevorzugt, sonst günstigster (wie die Detailseite)
		d.Supplier, d.SupplierID = sup[0].Name, sup[0].PartnerID
	}
	// Pfade nur sichtbarer Orte; fremde als „Lagerort einer anderen Abteilung“ ohne Pfad
	sc, err := h.stockScopeFor(r)
	if err != nil {
		componentLog("lager").Error().Err(err).Msg("abteilungen für die kurzansicht")
		sc = stockScope{}
	}
	_, visPaths, foreign := h.stockVisiblePaths(ctx, sc)
	paths := map[string]string{}
	for nid := range foreign {
		paths[nid] = stockNodePath(lang, nid, visPaths, foreign)
	}
	for nid, pth := range visPaths {
		paths[nid] = pth
	}
	d.Locs = h.partStockRows(ctx, sc, id, paths)
	for i := range d.Locs {
		if d.Locs[i].Path == "(Lagerplatz nicht mehr aktiv)" {
			d.Locs[i].Path = tr(lang, d.Locs[i].Path)
		}
	}
	d.LastCounted = h.partsLastCounted(ctx, lang, sc, []string{id})[id]
	d.Moves = h.partMovements(ctx, h.movesRefSightOrNone(r), id, paths, partBriefMovesMax, listsort.Newest)
	for i := range d.Moves {
		d.Moves[i].TypeLabel = tr(lang, d.Moves[i].TypeLabel)
	}
	b := h.baseData(r, "inventory", "Ersatzteillager", "Unter Mindestbestand")
	d.Groups = h.partBriefRibbon(r, &b, id)
	w.Header().Set("Cache-Control", "no-store")
	h.renderFragment(w, "stock-brief", d)
}

// partBriefRibbon: die Gruppen „Ersatzteil“ und „Reiter“ des Menübands für die aufgeklappte
// Zeile – dieselbe Rechnung wie beim Laden der Liste mit ?open=.
func (h *Handler) partBriefRibbon(r *http.Request, b *BaseData, id string) []ribbonGroup {
	sel := stockSel{OpenID: id}
	// Liste mit Lagerort: Buchen mit festem Ort wie im Band der Liste (nur ein sichtbarer Ort)
	if l := r.URL.Query().Get("lagerort"); bareUUIDRe.MatchString(l) && h.canSeeStorage(r, l) {
		sel.NodeID = l
	}
	b.Stock = &stockFrame{Page: "parts", Sel: sel, ListQuery: stockListQuery(r.URL.Query()), CanKanban: h.stockCanKanban(r)}
	b.Stock.Acts = h.stockActsFor(r, b, sel)
	b.RecState = h.recStateFor(r, "part", id) // Taste „Status“ der aufgeklappten Zeile
	return stockBriefGroups(b)
}

// stockBriefGroups: aus dem Band der Ersatzteilliste nur die Gruppen, die die Kurzansicht tauscht.
func stockBriefGroups(b *BaseData) []ribbonGroup {
	var out []ribbonGroup
	for _, g := range stockPageActs(b).Band {
		if g.Label == tr(b.Lang, "Ersatzteil") || g.Label == tr(b.Lang, "Reiter") || g.Label == tr(b.Lang, recStateGroupLabel) {
			out = append(out, g)
		}
	}
	return out
}
