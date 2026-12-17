package web

import (
	"encoding/json"
	"errors"
	"html/template"
	"io"
	"net/http"
	"sort"
	"strings"

	"github.com/go-chi/chi/v5"
)

// Leitstand im Raster (0.90.0, Entwurf 13.1): Der Leitstand liegt auf demselben Zwölf-Spalten-
// Raster wie die Startseite. Jeder Baustein hat Spalte, Zeile, Breite (1–12) und Höhe (1–6
// Zeilen); die Zeilen sind am Leitstand mindestens 88 px hoch und wachsen mit dem Inhalt (Listen
// und Tabellen am Wandbildschirm sollen nicht in der Kachel rollen). Bearbeitet wird im
// Mittelfeld des neuen Rahmens (/leitstand?bearbeiten=1) mit dem Raster-Editor der Startseite;
// speichern darf, wer „Leitstand verwalten“ in der Abteilung des Leitstands hat – ein Leitstand
// ohne Abteilung gilt für alle und verlangt das Recht überall.

// boardBlockHeights: Höhe eines Bausteins in Rasterzeilen, wenn keine eigene gespeichert ist.
var boardBlockHeights = map[string]int{
	"create": 1, "vorgaenge": 4, "zeitstrahl": 3, "kennzahlen": 1, "stoerungen": 3, "wartung": 3,
	"schichtplan": 4, "kalender": 4, "hinweis": 2, "links": 1, "dokumente": 4, "webseite": 4,
}

func boardBlockHeight(b BoardBlock) int {
	if b.Height >= 1 && b.Height <= gridMaxHeight {
		return b.Height
	}
	if h, ok := boardBlockHeights[b.Type]; ok {
		return h
	}
	return gridDefaultHeight
}

// sizeOfSpan: alte Breitenangabe (1–4 Viertel) zu einer Breite in Rasterspalten.
func sizeOfSpan(span int) int {
	return min(4, max(1, (span+2)/3))
}

// layoutBoardBlocks: Lage jedes Bausteins wie layoutWidgets der Startseite – eine gültige, freie
// Lage bleibt, sonst der erste freie Platz von oben links. Size folgt der Breite.
func layoutBoardBlocks(in []BoardBlock) []BoardBlock {
	if len(in) == 0 {
		return in
	}
	list := make([]WidgetInstance, len(in))
	for i, b := range in {
		list[i] = WidgetInstance{ID: b.ID, Type: b.Type, Size: b.Size, Col: b.Col, Row: b.Row, Span: b.Span, Height: boardBlockHeight(b)}
	}
	list = layoutWidgets(list)
	out := make([]BoardBlock, len(in))
	for i := range in {
		out[i] = in[i]
		out[i].Col, out[i].Row, out[i].Span, out[i].Height = list[i].Col, list[i].Row, list[i].Span, list[i].Height
		out[i].Size = sizeOfSpan(list[i].Span)
	}
	return out
}

// keepBoardRaster: Die Verwaltungsseite (/leitstaende/{id}) sendet Bausteine nur mit Reihenfolge
// und Breite (1–4). Ein Baustein, der schon im Raster lag, behält dort seine Lage und Höhe,
// solange seine Breite gleich blieb; eine geänderte Breite gilt und er wird neu eingerastet.
func keepBoardRaster(old, sent []BoardBlock) []BoardBlock {
	byID := map[string]BoardBlock{}
	for _, b := range old {
		byID[b.ID] = b
	}
	out := make([]BoardBlock, len(sent))
	for i, b := range sent {
		out[i] = b
		o, ok := byID[b.ID]
		if !ok || o.Type != b.Type || b.Span != 0 {
			continue
		}
		if b.Size == sizeOfSpan(o.Span) {
			out[i].Col, out[i].Row, out[i].Span, out[i].Height = o.Col, o.Row, o.Span, o.Height
		} else {
			out[i].Height = o.Height
		}
	}
	return out
}

// boardBlockStyles: Stil je Baustein – Lage im Raster und eine Reihenfolge für schmale
// Bildschirme (dort eine Spalte, von oben links nach unten rechts gelesen).
func boardBlockStyles(blocks []BoardBlock) []template.CSS {
	idx := make([]int, len(blocks))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool {
		x, y := blocks[idx[a]], blocks[idx[b]]
		if x.Row != y.Row {
			return x.Row < y.Row
		}
		return x.Col < y.Col
	})
	order := make([]int, len(blocks))
	for n, i := range idx {
		order[i] = n + 1
	}
	out := make([]template.CSS, len(blocks))
	for i, b := range blocks {
		// nur Zahlen aus der geprüften Zusammenstellung (sanitizeBoardBlocks)
		out[i] = template.CSS("order:" + itoa(order[i]) + ";" + gridStyle(b.Col, b.Row, b.Span, b.Height))
	}
	return out
}

// ── Bearbeiten im Mittelfeld ────────────────────────────────────

// leitBand: was das Band „Leitstand“ zeigt (page_actions.go).
type leitBand struct {
	Raster  bool // darf das Raster dieses Leitstands bearbeiten
	Editing bool // Seite ist der Raster-Editor (/leitstand?bearbeiten=1)
	Firm    bool // darf ihn als Standard für alle setzen (Recht überall)
}

// leitstandPageActs: Band „Leitstand“ (Vorlage Cockpit, Entwurf 12.1) – Bearbeiten öffnet das
// Raster im Mittelfeld; dort Widget hinzufügen, Auf Vorgabe zurücksetzen, Speichern und Abbrechen
// (Standardgruppe). Zuordnung und Weiterblättern bleiben auf der Verwaltungsseite.
func leitstandPageActs(b *BaseData) pageActs {
	l := func(s string) string { return tr(b.Lang, s) }
	var a pageActs
	var items []ribbonItem
	switch {
	case b.Leit.Editing:
		items = append(items,
			ribbonItem{Key: "addw", Label: l("Widget hinzufügen"), Icon: "ti-plus", Action: "addw"},
			ribbonItem{Key: "dash-reset", Label: l("Auf Vorgabe zurücksetzen"), Icon: "ti-restore", Action: "dash-reset", Tip: l("Aufbau ab Werk: Neu anlegen, Vorgänge, Zeitstrahl")},
			ribbonItem{Key: "leit-view", Label: l("Zur Ansicht"), Icon: "ti-eye", Href: "/leitstand"})
		a.Std = defaultStd(b, tplCockpit) // Speichern/Abbrechen nur in der Standardgruppe (F3)
	case b.Leit.Raster:
		items = append(items, ribbonItem{Key: "leit-edit", Label: l("Bearbeiten"), Icon: "ti-edit", Href: "/leitstand?bearbeiten=1"})
		a.Start = []ribbonItem{{Key: "leit-edit", Label: l("Bearbeiten"), Icon: "ti-edit", Href: "/leitstand?bearbeiten=1"}}
	}
	if b.CanManageLeitstand && b.LeitstandID != "" {
		items = append(items, ribbonItem{Key: "leit-admin", Label: l("Zuordnung"), Icon: "ti-adjustments", Href: "/leitstaende/" + b.LeitstandID,
			Tip: l("Vorgangsarten, Abteilung, Gruppe und Weiterblättern dieses Leitstands")})
	}
	if len(items) > 0 {
		a.Band = append(a.Band, ribbonGroup{Label: l("Leitstand"), Items: items})
	}
	if b.Leit.Firm && b.LeitstandID != "" && !b.Leit.Editing {
		a.Band = append(a.Band, ribbonGroup{Label: l("Firma"), Items: []ribbonItem{{Key: "leit-standard", Label: l("Als Standard für alle setzen"), Icon: "ti-users", Action: "leit-standard", Arg: b.LeitstandID}}})
	}
	a.Band = append(a.Band, ribbonGroup{Label: l("Anzeige"), Items: []ribbonItem{
		{Key: "leit-full", Label: l("Vollbild (Wandbildschirm)"), Icon: "ti-arrows-maximize", Href: "/global/?vollbild=1", Blank: true}}})
	return a
}

// canEditLeitstandRaster:„Leitstand verwalten“ in der Abteilung des Leitstands; ohne
// Abteilung gilt er für alle – dann nur mit dem Recht überall.
func (h *Handler) canEditLeitstandRaster(r *http.Request, b *leitstand) bool {
	if b == nil || b.ID == "" || !h.hasPerm(r, permLeitstand) {
		return false
	}
	if b.DepartmentID == "" {
		return h.hasPermEverywhere(r, permLeitstand)
	}
	return h.hasPermIn(r, permLeitstand, []string{b.DepartmentID})
}

const leitRasterCategory = "Bausteine des Leitstands"

// leitRasterDefs: der Baustein-Katalog als Widget-Katalog des Raster-Editors. Die Einstellungen
// von Hinweis, Webseite und anderen Leitständen stehen im Inhalt der Kachel (ls-raster-body),
// die Dokumente nutzen die Auswahl der Startseite.
func leitRasterDefs() []WidgetDef {
	var out []WidgetDef
	for _, d := range boardBlockDefsIcons() {
		cfg := ""
		if d.Config == "docs" {
			cfg = "docs"
		}
		icon := d.Icon
		if icon == "" {
			icon = "ti-square"
		}
		out = append(out, WidgetDef{Type: d.Type, Name: d.Name, icon: icon, Category: leitRasterCategory, Desc: d.Desc, Size: d.Size, Config: cfg, Single: d.Single})
	}
	return out
}

func leitRasterDef(t string) (WidgetDef, bool) {
	for _, d := range leitRasterDefs() {
		if d.Type == t {
			return d, true
		}
	}
	return WidgetDef{}, false
}

// LeitstandRasterData: Seite des Raster-Editors (dw-grid wie die Startseite).
type LeitstandRasterData struct {
	BaseData
	Board         *leitstand
	Widgets       []DashboardWidgetView
	WidgetCatalog []WidgetCatalogGroup
	WatchBoards   []watchBoard // bleibt leer – der Leitstand hat keine Schnellübersicht
	ProjectOpts   []UserOption // bleibt leer
	WidgetBase    string
}

// leitRasterViews: Kacheln und Katalog für den Editor.
func leitRasterViews(lang string, b *leitstand) ([]DashboardWidgetView, []WidgetCatalogGroup) {
	var views []DashboardWidgetView
	for _, bl := range b.Blocks {
		d, ok := leitRasterDef(bl.Type)
		if !ok {
			continue
		}
		d.Name, d.Desc = tr(lang, d.Name), tr(lang, d.Desc)
		title := d.Name
		if t := bl.Config["title"]; t != "" {
			title = t
		}
		inst := WidgetInstance{ID: bl.ID, Type: bl.Type, Size: bl.Size, Col: bl.Col, Row: bl.Row, Span: bl.Span, Height: bl.Height, Config: bl.Config}
		views = append(views, DashboardWidgetView{WidgetInstance: inst, Def: d, Title: title})
	}
	g := WidgetCatalogGroup{Name: tr(lang, leitRasterCategory)}
	for _, d := range leitRasterDefs() {
		d.Name, d.Desc = tr(lang, d.Name), tr(lang, d.Desc)
		g.Items = append(g.Items, d)
	}
	return views, []WidgetCatalogGroup{g}
}

// leitstandByID: Leitstand zur Kennung aus dem Pfad (nil = unbekannt).
func (h *Handler) leitstandByID(r *http.Request) *leitstand {
	id := chi.URLParam(r, "id")
	if !isUUIDString(id) {
		return nil
	}
	return h.leitstandWhere(r.Context(), "l.id = $1::uuid", id)
}

// leitRasterBody: Inhalt einer Kachel im Editor – Vorschau und die Einstellungen des Bausteins.
type leitRasterBody struct {
	Def    boardBlockDef
	Block  BoardBlock
	Boards []*leitstand // Auswahl „Andere Leitstände“
	Chosen map[string]bool
	Err    string
	Lang   string
}

func (b leitRasterBody) Language() string { return b.Lang }

// LeitstandRasterWidgetWeb: GET /leitstaende/{id}/raster/w/{bid} (bzw. w/new?type=…).
func (h *Handler) LeitstandRasterWidgetWeb(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	board := h.leitstandByID(r)
	if !h.canEditLeitstandRaster(r, board) {
		h.renderFragment(w, "ls-raster-body", leitRasterBody{Err: tr(lang, "Keine Berechtigung."), Lang: lang})
		return
	}
	bid := chi.URLParam(r, "bid")
	var blk *BoardBlock
	for _, x := range board.Blocks {
		if x.ID == bid {
			x := x
			blk = &x
			break
		}
	}
	if blk == nil && bid == "new" {
		if d, ok := boardBlockDefFor(r.URL.Query().Get("type")); ok {
			blk = &BoardBlock{ID: "new", Type: d.Type, Size: d.Size}
		}
	}
	if blk == nil {
		h.renderFragment(w, "ls-raster-body", leitRasterBody{Err: tr(lang, "Widget nicht gefunden – bitte Seite neu laden."), Lang: lang})
		return
	}
	d, _ := boardBlockDefFor(blk.Type)
	body := leitRasterBody{Def: d, Block: *blk, Lang: lang, Chosen: map[string]bool{}}
	if d.Config == "boards" {
		for _, o := range h.listLeitstaende(r.Context()) {
			if o.ID != board.ID && (o.Active || o.IsDefault) {
				body.Boards = append(body.Boards, o)
			}
		}
		for _, s := range strings.Split(blk.Config["boards"], ",") {
			body.Chosen[strings.TrimSpace(s)] = true
		}
	}
	h.renderFragment(w, "ls-raster-body", body)
}

var errLeitRasterNotSaved = errors.New("nicht gespeichert")

// LeitstandRasterSaveWeb: POST /leitstaende/{id}/raster/widgets – Zusammenstellung des Rasters
// (JSON wie die Startseite; {"reset":true} = Aufbau ab Werk).
func (h *Handler) LeitstandRasterSaveWeb(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	board := h.leitstandByID(r)
	if !h.canEditLeitstandRaster(r, board) {
		writeJSON(w, http.StatusForbidden, map[string]any{"success": false, "error": tr(lang, "Keine Berechtigung.")})
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 256<<10))
	var req struct {
		Reset   bool             `json:"reset"`
		Widgets []WidgetInstance `json:"widgets"`
	}
	if err != nil || json.Unmarshal(body, &req) != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"success": false, "error": tr(lang, "Ungültige Anfrage.")})
		return
	}
	blocks, err := leitRasterBlocks(req.Reset, req.Widgets)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"success": false, "error": err.Error()})
		return
	}
	data, _ := json.Marshal(blocks)
	if _, err := h.db.Exec(r.Context(), `UPDATE leitstaende SET blocks = $1::jsonb, updated_at = NOW() WHERE id = $2::uuid`, string(data), board.ID); err != nil {
		componentLog("leitstand").Error().Err(err).Str("leitstand", board.Slug).Msg("raster speichern")
		writeJSON(w, http.StatusInternalServerError, map[string]any{"success": false, "error": tr(lang, errLeitRasterNotSaved.Error())})
		return
	}
	componentLog("leitstand").Info().Str("leitstand", board.Slug).Str("user", getUser(r).ID).Msg("raster gespeichert")
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

// leitRasterBlocks: aus den Kacheln des Editors die geprüften Bausteine. Die Breite im Raster ist
// maßgeblich (der Editor führt Size nicht beim Ziehen der Ecke nach).
func leitRasterBlocks(reset bool, in []WidgetInstance) ([]BoardBlock, error) {
	if reset {
		return sanitizeBoardBlocks(defaultBoardBlocks()), nil
	}
	if len(in) > maxBoardBlocks {
		return nil, errors.New("höchstens " + itoa(maxBoardBlocks) + " Bausteine")
	}
	blocks := make([]BoardBlock, 0, len(in))
	for _, x := range in {
		size := x.Size
		if x.Span >= 1 && x.Span <= gridCols {
			size = sizeOfSpan(x.Span)
		}
		blocks = append(blocks, BoardBlock{ID: x.ID, Type: x.Type, Size: size, Config: x.Config, Col: x.Col, Row: x.Row, Span: x.Span, Height: x.Height})
	}
	return sanitizeBoardBlocks(blocks), nil
}
