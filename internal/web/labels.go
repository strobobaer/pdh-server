package web

import (
	"cmp"
	"context"
	"fmt"
	"html/template"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"rsc.io/qr"
)

// Lagerplatz-Etiketten fuer Ersatzteile: Lagerplatz, Bezeichnung,
// Mindestmenge, Teilenummer und QR-Code auf den Artikel im PDH.
// Druckseite ohne PDH-Rahmen, fuer Etikettendrucker (Rolle) und A4-Boegen.

type labelSize struct {
	Key, Label string
	W, H       float64 // Etikett in mm
	Sheet      bool    // A4-Bogen statt Rolle
	Cols, Rows int
	MarginTop  float64
	MarginLeft float64
	GapX, GapY float64
	Compact    bool // kleine Etiketten: weniger Zeilen
}

var labelSizes = []labelSize{
	{Key: "62x29", Label: "Brother QL 62 × 29 mm", W: 62, H: 29, Compact: true},
	{Key: "62x50", Label: "Brother QL 62 × 50 mm", W: 62, H: 50},
	{Key: "54x25", Label: "Dymo 54 × 25 mm (11352)", W: 54, H: 25, Compact: true},
	{Key: "57x32", Label: "Dymo 57 × 32 mm (11354)", W: 57, H: 32, Compact: true},
	{Key: "89x36", Label: "Dymo 89 × 36 mm (99012)", W: 89, H: 36},
	{Key: "100x50", Label: "Thermo 100 × 50 mm", W: 100, H: 50},
	// Hochkant: eigene Größen mit vertauschten Seiten, nichts wird gedreht. Ob ein Rollendrucker sie annimmt, hängt am Band.
	{Key: "29x62", Label: "Brother QL 29 × 62 mm (hochkant)", W: 29, H: 62},
	{Key: "50x62", Label: "Brother QL 50 × 62 mm (hochkant)", W: 50, H: 62},
	{Key: "25x54", Label: "Dymo 25 × 54 mm (hochkant)", W: 25, H: 54},
	{Key: "32x57", Label: "Dymo 32 × 57 mm (hochkant)", W: 32, H: 57},
	{Key: "36x89", Label: "Dymo 36 × 89 mm (hochkant)", W: 36, H: 89},
	{Key: "50x100", Label: "Thermo 50 × 100 mm (hochkant)", W: 50, H: 100},
	{Key: "a4-70x37", Label: "A4-Bogen 3 × 8 (70 × 37 mm)", W: 70, H: 37, Sheet: true, Cols: 3, Rows: 8, MarginTop: 0.5},
	{Key: "a4-105x42", Label: "A4-Bogen 2 × 7 (105 × 42,3 mm)", W: 105, H: 42.3, Sheet: true, Cols: 2, Rows: 7, MarginTop: 0.4},
	{Key: "a4-70x42", Label: "A4-Bogen 3 × 7 (70 × 42,3 mm)", W: 70, H: 42.3, Sheet: true, Cols: 3, Rows: 7, MarginTop: 0.4},
}

// upright: eine der festen Hochkant-Größen.
func (s labelSize) upright() bool { return s.Key != "" && s.W < s.H }

func labelSizeByKey(k string) labelSize {
	for _, s := range allLabelSizes() {
		if s.Key == k {
			return s
		}
	}
	return labelSizes[0]
}

// qrSVG rendert einen QR-Code (Fehlerkorrektur M) als SVG mit Ruhezone.
func qrSVG(text string) (template.HTML, error) {
	code, err := qr.Encode(text, qr.M)
	if err != nil {
		return "", err
	}
	const quiet = 4
	n := code.Size + 2*quiet
	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" shape-rendering="crispEdges"><rect width="%d" height="%d" fill="#fff"/><path fill="#000" d="`, n, n, n, n)
	for y := 0; y < code.Size; y++ {
		for x := 0; x < code.Size; {
			if !code.Black(x, y) {
				x++
				continue
			}
			run := 1
			for x+run < code.Size && code.Black(x+run, y) {
				run++
			}
			fmt.Fprintf(&b, "M%d %dh%dv1h-%dz", x+quiet, y+quiet, run, run)
			x += run
		}
	}
	b.WriteString(`"/></svg>`)
	return template.HTML(b.String()), nil // nur selbst erzeugtes Markup
}

// publicBaseURL: PDH_PUBLIC_URL, sonst aus der Anfrage (Proxy-Header beachten).
func (h *Handler) publicBaseURL(r *http.Request) string {
	if u := strings.TrimRight(strings.TrimSpace(h.mailConfig().PublicURL), "/"); u != "" {
		return u
	}
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	host := r.Header.Get("X-Forwarded-Host")
	if host == "" {
		host = r.Host
	}
	return scheme + "://" + host
}

type labelItem struct {
	PartID, PartNumber, Name, Category, Unit, MinQty string
	Location, LocationLeaf                           string
	NodeID                                           string // Lagerplatz des Etiketts (QR → Buchung an diesem Platz)
	Manufacturer                                     string // Hersteller (zweite Zeile unter der Teilenummer)
	MPN, EAN                                         string // Hersteller-Teilenummer, EAN (Etiketten-Designer)
	URL                                              string
	Parts                                            []labelPart // Felder nach dem Designer-Layout
	QR                                               template.HTML
	// Anlagen-/IT-Etiketten (asset_info.go): Nummer ohne "Nr."-Praefix,
	// rechts unten ein Hinweis statt der Mindestmenge
	Asset            bool
	NumKey, RightKey string
	Right            string
	// eigene Vorlagen: Anlage des Teils (Pfad) bzw. fertige Werte je Feld (Anlage, IT, Kanban)
	Kind   string // asset | it (leer: aus Asset abgeleitet)
	Infra  string
	Values map[string]string
}

// numText: Nummer unten links (Teile-Nr. bzw. Serien-/Inventarnummer).
func (it labelItem) numText() string {
	if it.Asset {
		return it.PartNumber
	}
	return "Nr. " + it.PartNumber
}

// rightText: unten rechts – Mindestmenge bzw. Hinweis auf Anlagen-Etiketten.
func (it labelItem) rightText() string {
	if it.Asset {
		return it.Right
	}
	return strings.TrimSpace("Min " + it.MinQty + " " + it.Unit)
}

// headText: oberste Zeile – Lagerplatz bzw. Name der Anlage.
func (it labelItem) headText() string {
	return firstNonEmpty(it.LocationLeaf, "ohne Lagerplatz")
}

// pathText: der ganze Lagerpfad fürs Etikett, mit „-“ getrennt (Lager-Regal-Fach-Platz).
func (it labelItem) pathText() string { return strings.ReplaceAll(it.Location, " › ", "-") }

// HasPath: Lagerpfad nur an Ersatzteil-Etiketten und nur, wenn er mehr sagt als der Lagerplatz.
func (it labelItem) HasPath() bool {
	return !it.Asset && it.Location != "" && it.Location != it.LocationLeaf
}

// capLines begrenzt die Höhe des Pfads auf max Zeilen. Reicht das auch in kleinster Schrift
// nicht, bleibt das Ende (Regal, Fach, Platz) stehen und der Anfang wird mit „…“ gekürzt.
func capLines(lines []string, max int, fits func(string) bool) []string {
	if len(lines) <= max {
		return lines
	}
	lines = lines[len(lines)-max:]
	r := []rune(lines[0])
	for len(r) > 1 && !fits("…"+string(r)) {
		r = r[1:]
	}
	lines[0] = "…" + string(r)
	return lines
}

// pathLines bricht den Lagerpfad in Zeilen, die passen – möglichst nach „-“ oder Leerzeichen.
// Es geht kein Zeichen verloren.
func pathLines(t string, fits func(string) bool) []string {
	var lines []string
	r := []rune(t)
	for len(r) > 1 && !fits(string(r)) {
		cut, hard := 0, 1
		for i := len(r) - 1; i > 0; i-- {
			if !fits(string(r[:i])) {
				continue
			}
			hard = max(hard, i)
			if r[i-1] == '-' || r[i-1] == ' ' {
				cut = i
				break
			}
		}
		if cut == 0 {
			cut = hard // keine Trennstelle: hart umbrechen
		}
		lines = append(lines, string(r[:cut]))
		r = r[cut:]
	}
	return append(lines, string(r))
}

// fitPt: Schriftgröße (pt), bei der t etwa in w mm passt – höchstens size, mindestens 3,5 pt.
func fitPt(t string, w, size float64) float64 {
	if n := len([]rune(t)); n > 0 {
		size = math.Min(size, math.Max(3.5, w/(float64(n)*0.19)))
	}
	return size
}

type LabelsPageData struct {
	printView
	Size                labelSize
	Sizes               []labelSize
	Labels              []labelItem
	Pages               [][]*labelItem // Seiten (A4) bzw. einzelne Etiketten (Rolle)
	Copies              int
	BadCopies, BadStart string // abgelehnte Eingaben (badCount)
	Start               int
	ShowCat             bool
	Params              []struct{ Key, Value string } // Auswahl fuer das Einstellungsformular
	Title               string
	Logo                string // Drucklogo (Erscheinungsbild: "Logo auf Etiketten")
	Error               string
	// direkt drucken (printers.go): eingerichtete, aktive Drucker
	Printers  []labelPrintOption
	Printer   string // gewählter Drucker ("" = dieses Gerät)
	Stand     string // Prüfsumme der gezeigten Daten
	FixedSize string // Größe des Etiketts im gewählten Drucker, "" = frei wählbar
	LogoOnly  bool   // das Logo steht nur beim Drucken über dieses Gerät auf dem Etikett
	// Formular- und Druckadresse (Ersatzteile: /inventory/labels, Anlagen: /a/labels)
	Action, PrintURL string
	Assets           bool // Anlagen-/IT-Etiketten: keine Kategorie-Auswahl
	// Auswahl nach Lagerort (Lager, Regal, Fach, Platz) und Etiketten-Designer
	Tree       []storageTreeOption
	StockOnly  bool
	NeedSelect bool         // noch nichts gewählt
	Layout     *labelLayout // ein gestaltetes Layout wird benutzt (nil = alles mitgeliefert)
	CanDesign  bool
	DesignURL  string
	DesignKind string // Art für „Designer“ ohne Vorlage; leer = nach Assets
	// Vorlagen (label_print.go)
	Choices     []labelKindChoice
	Notes       []labelPrintNote // Freitext beim Drucken je Art; leer = keine Vorlage zeigt einen
	SizeSel     string           // Wert des Größenfelds, "" = wie Vorlage
	AllDesigned bool             // jedes Etikett aus einer Vorlage
}

// PartLabelsPage erzeugt die Druckansicht. Auswahl (kombinierbar):
//
//	part=ID (mehrfach)  - alle Lagerplaetze dieser Teile (loc=NODE: nur dieser Platz)
//	node=ID             - alle Teile an diesem Lagerplatz inkl. Unterplaetze
//	list=1&cat=&q=&status=&lagerort= - alle Teile des aktuellen Listenfilters (lagerort: Ort
//	                       samt sichtbarer Unterorte, nur Etiketten dort; "ohne": ohne Lagerort)
func (h *Handler) PartLabelsPage(w http.ResponseWriter, r *http.Request) {
	if !h.hasPerm(r, "inventory.view") && !h.hasPerm(r, "inventory.edit") {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	ctx := r.Context()
	q := r.URL.Query()
	data := LabelsPageData{
		Size: labelSizeByKey(q.Get("size")), Sizes: labelSizes,
		ShowCat: q.Get("cat_line") != "0",
		Title:   "Lagerplatz-Etiketten",
		Logo:    h.labelLogo(),
	}
	var bad error
	data.Copies, data.Start, bad = labelCounts(q)
	data.BadCopies, data.BadStart = labelBad(q)
	// Lagerorte wählt der Baum im Formular selbst (node, stock)
	for _, k := range []string{"part", "loc", "list", "cat", "q", "status", "lagerort"} {
		for _, v := range q[k] {
			data.Params = append(data.Params, struct{ Key, Value string }{k, v})
		}
	}
	// Abteilung (0.82.100): nur sichtbare Teile und Lagerorte; Fehler heißen „nichts sichtbar“
	sc, err := h.stockScopeFor(r)
	if err != nil {
		componentLog("etiketten").Error().Err(err).Msg("abteilungen für etiketten")
		sc = stockScope{}
	}
	data.Tree, data.StockOnly = h.storageTree(ctx, q["node"], sc), q.Get("stock") == "1"
	var items []labelItem
	if len(q["part"]) == 0 && len(q["node"]) == 0 && q.Get("list") != "1" {
		data.NeedSelect = true
	} else {
		if items, err = h.loadLabelItems(ctx, q, sc); err != nil {
			data.Error = plainErr(err)
		}
	}
	if bad != nil {
		data.Error = trErr(h.requestLang(r), bad)
	}
	base := h.publicBaseURL(r)
	for i := range items {
		items[i].URL = partLabelURL(base, items[i])
	}
	h.renderLabelsPage(w, r, data, items)
}

// renderLabelsPage: Druckansicht (QR-Codes, Kopien, A4-Seiten) fuer fertige Etiketten.
func (h *Handler) renderLabelsPage(w http.ResponseWriter, r *http.Request, data LabelsPageData, items []labelItem) {
	ctx := r.Context()
	if data.Action == "" {
		data.Action, data.PrintURL = "/inventory/labels", "/inventory/labels/print"
	}
	data.Printers = h.printersFor(r, false)
	for i := range items {
		if svg, err := qrSVG(items[i].URL); err == nil {
			items[i].QR = svg
		}
	}
	// Vorlage und Größe (label_print.go); ohne Vorlage bleibt alles wie mitgeliefert
	job := h.labelJobFor(ctx, items, r.URL.Query())
	data.Size, data.SizeSel, data.Choices = job.Size, job.SizeSel, job.Choices
	if job.Layouts["part"].shows("infra") {
		h.fillLabelInfra(r, items)
	}
	if data.Assets {
		data.Notes = job.printNotes(r.URL.Query())
	}
	data.printView, data.Stand = h.printViewFor(r), labelStand(items, job.Layouts, job.Size)
	layouts := job.Layouts
	if p := h.labelTarget(r, data.Printers, job.Size.Sheet || job.Size.poster()); p != nil {
		data.Printer, data.Logo = p.ID, "" // Logo nur beim Drucken über den Browser
		if s, ok := printerLabelSize(p, job.Size.upright()); ok {
			layouts, data.Size, data.FixedSize = layouts.fitTo(job.Size, s), s, s.Label
		}
	}
	layouts.apply(items, data.Logo)
	applyBuiltin(items, data.Size, data.ShowCat, data.Logo)
	for _, it := range items {
		data.LogoOnly = data.LogoOnly || slices.ContainsFunc(it.Parts, func(p labelPart) bool { return p.Kind == "logo" })
	}
	data.AllDesigned = job.Layouts.allDesigned(items)
	for _, l := range job.Layouts {
		data.Layout = l
	}
	data.CanDesign = h.canLabelDesign(r)
	data.DesignURL = "/labels/designer"
	if job.Template != "" {
		data.DesignURL += "/" + job.Template
	} else if data.Assets {
		data.DesignURL += "?art=" + cmp.Or(data.DesignKind, "asset")
	} else {
		data.DesignURL += "?art=part"
	}
	// Vorlagenwahl behalten, solange noch nichts ausgewählt ist
	for _, k := range []string{"tpl", "tpl_asset", "tpl_it", "tpl_tool"} {
		if v := r.URL.Query().Get(k); v != "" && len(job.Choices) == 0 {
			data.Params = append(data.Params, struct{ Key, Value string }{k, v})
		}
	}
	// Kopien und (bei A4) uebersprungene Felder bereits benutzter Boegen
	var flat []*labelItem
	if data.Size.Sheet {
		for i := 0; i < data.Start; i++ {
			flat = append(flat, nil)
		}
	}
	for i := range items {
		for c := 0; c < data.Copies; c++ {
			flat = append(flat, &items[i])
		}
	}
	data.Labels = items
	per := 1
	if data.Size.Sheet {
		per = data.Size.Cols * data.Size.Rows
	}
	for i := 0; i < len(flat); i += per {
		end := i + per
		if end > len(flat) {
			end = len(flat)
		}
		data.Pages = append(data.Pages, flat[i:end])
	}
	h.renderPlain(w, "labels", "labels-page", data)
}

// printCount: eine Zahl der Druckansicht (Anzahl, freie Felder). Fehlt sie ganz, gilt def; leer, keine ganze Zahl oder
// außerhalb der Grenzen wird abgelehnt, nie still begrenzt.
func printCount(v url.Values, field, label string, def, min, max int) (int, error) {
	if !v.Has(field) {
		return def, nil
	}
	n, err := strconv.Atoi(strings.TrimSpace(v.Get(field)))
	if err != nil || n < min || n > max {
		return def, inField(field, trErrorf("%s: Bitte eine ganze Zahl von %d bis %d eingeben.", trWord(label), min, max))
	}
	return n, nil
}

// badCount: die abgelehnte Eingabe dieses Feldes, wie sie war. Sie bleibt im Feld stehen und sperrt „Drucken“ und „Als PDF
// speichern“ (pdh-print.js), bis die Vorschau mit einer gültigen Zahl neu geladen ist; "" = in Ordnung.
func badCount(v url.Values, field string, bad error) string {
	if bad == nil || errField(bad) != field {
		return ""
	}
	return cmp.Or(strings.TrimSpace(v.Get(field)), "leer")
}

// labelCounts: Anzahl und freie Felder am Anfang eines Bogens.
func labelCounts(v url.Values) (copies, start int, err error) {
	copies, e1 := printCount(v, "copies", "Anzahl", 1, 1, 50)
	start, e2 := printCount(v, "start", "Freie Felder am Anfang", 0, 0, 40)
	return copies, start, cmp.Or(e1, e2)
}

// labelBad: Sind beide Zahlen falsch, bleiben beide stehen und sperren den Druck, auch wenn die Meldung nur die erste nennt.
func labelBad(v url.Values) (copies, start string) {
	one := func(field string) string {
		if !v.Has(field) {
			return ""
		}
		_, _, err := labelCounts(url.Values{field: v[field]})
		return badCount(v, field, err)
	}
	return one("copies"), one("start")
}

func clampInt(s string, def, min, max int) int {
	v, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return def
	}
	if v < min {
		return min
	}
	if v > max {
		return max
	}
	return v
}

const maxLabels = 1000

// loadLabelItems: Etiketten der Auswahl q – nur Teile und Lagerorte, die sc sieht (Bestand an
// fremden Orten ergibt ein Etikett ohne Lagerort bzw. bei der Auswahl nach Ort keines).
func (h *Handler) loadLabelItems(ctx context.Context, q map[string][]string, sc stockScope) ([]labelItem, error) {
	get := func(k string) string {
		if v := q[k]; len(v) > 0 {
			return strings.TrimSpace(v[0])
		}
		return ""
	}
	if sc.None() {
		return nil, nil
	}
	_, paths, _ := h.stockVisiblePaths(ctx, sc)
	where := []string{"sp.active"}
	var args []interface{}
	add := func(cond string, v interface{}) {
		args = append(args, v)
		where = append(where, strings.ReplaceAll(cond, "$?", "$"+strconv.Itoa(len(args))))
	}
	stockCond := "true"
	switch {
	case len(q["part"]) > 0:
		add("sp.id::text = ANY($?::text[])", q["part"])
		if loc := get("loc"); loc != "" {
			args = append(args, loc)
			stockCond = "st.storage_node_id::text = $" + strconv.Itoa(len(args))
		}
	case get("node") != "":
		// ein oder mehrere Lagerorte (Lager, Regal, Fach, Platz) – jeweils mit allen Unterplätzen
		args = append(args, q["node"])
		stockCond = fmt.Sprintf(`st.storage_node_id IN (
			WITH RECURSIVE sub AS (SELECT id FROM storage_nodes WHERE id::text = ANY($%d::text[])
			                       UNION ALL SELECT n.id FROM storage_nodes n JOIN sub ON n.parent_id = sub.id)
			SELECT id FROM sub)`, len(args))
		if get("stock") == "1" {
			stockCond += " AND st.qty > 0"
		}
		where = append(where, "st.part_id IS NOT NULL")
	case get("list") == "1":
		switch cat := get("cat"); cat {
		case "":
		case partNoCategory:
			where = append(where, "COALESCE(sp.category, '') = ''")
		default:
			add("sp.category = $?", cat)
		}
		switch get("status") {
		case "low":
			where = append(where, "sp.stock_qty <= sp.min_qty")
		case "critical":
			where = append(where, "sp.stock_qty <= sp.critical_qty")
		case "empty":
			where = append(where, "sp.stock_qty <= 0")
		case "nosupplier":
			where = append(where, "NOT EXISTS (SELECT 1 FROM spare_part_suppliers s WHERE s.part_id = sp.id)")
		}
		if s := get("q"); s != "" {
			add(`(sp.part_number || ' ' || sp.name || ' ' || COALESCE(sp.category, '') || ' ' || COALESCE(sp.manufacturer_part, '')) ILIKE $?`, likePattern(s))
		}
		// Lagerort der Liste (Menüband „Etikett drucken“): wie der Ortsfilter der Ersatzteilliste –
		// Teile mit Bestand im sichtbaren Teilbaum, Etiketten nur für Plätze darin
		switch lo := get("lagerort"); {
		case lo == stockTreeNoneID:
			where = append(where, `NOT EXISTS (SELECT 1 FROM spare_part_stock s2 JOIN storage_nodes n2 ON n2.id = s2.storage_node_id AND n2.active
				WHERE s2.part_id = sp.id AND s2.qty <> 0)`)
		case bareUUIDRe.MatchString(lo):
			sub, err := h.stockSubtreeIDs(ctx, sc, lo)
			if err != nil {
				return nil, err
			}
			if len(sub) == 0 {
				return nil, nil // fremder oder unbekannter Ort: keine Etiketten
			}
			args = append(args, sub)
			n := len(args)
			where = append(where, fmt.Sprintf(`EXISTS (SELECT 1 FROM spare_part_stock s2 WHERE s2.part_id = sp.id AND s2.qty <> 0
				AND s2.storage_node_id = ANY($%d::uuid[]))`, n))
			stockCond = fmt.Sprintf("st.storage_node_id = ANY($%d::uuid[]) AND st.qty <> 0", n)
		}
	default:
		return nil, fmt.Errorf("keine Auswahl – Etiketten aus einem Ersatzteil, einem Lagerplatz oder der Ersatzteilliste aufrufen")
	}
	args = append(args, sc.Arg())
	where = append(where, stockPartVisibleSQL("sp", len(args)))
	stockCond = "(" + stockCond + ") AND " + stockNodeColVisibleSQL("st.storage_node_id", len(args))
	rows, err := h.db.Query(ctx, `WITH `+stockPartDeptCTE+`
		SELECT sp.id::text, sp.part_number, sp.name, COALESCE(sp.category, ''), sp.unit, sp.min_qty::float8,
		       COALESCE(st.storage_node_id::text, ''), COALESCE(NULLIF(lmf.name, ''), sp.manufacturer, ''), COALESCE(sp.manufacturer_part, ''), COALESCE(sp.ean, '')
		FROM spare_parts sp
		LEFT JOIN business_partners lmf ON lmf.id = sp.manufacturer_id
		LEFT JOIN spare_part_stock st ON st.part_id = sp.id AND `+stockCond+`
		WHERE `+strings.Join(where, " AND ")+`
		ORDER BY sp.name, st.storage_node_id
		LIMIT `+strconv.Itoa(maxLabels), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []labelItem
	for rows.Next() {
		var it labelItem
		var min float64
		var node string
		if rows.Scan(&it.PartID, &it.PartNumber, &it.Name, &it.Category, &it.Unit, &min, &node, &it.Manufacturer, &it.MPN, &it.EAN) != nil {
			continue
		}
		it.MinQty = formatQty(min)
		it.NodeID = node
		if node != "" {
			it.Location = paths[node]
			if parts := strings.Split(it.Location, " › "); len(parts) > 0 {
				it.LocationLeaf = parts[len(parts)-1]
			}
		}
		items = append(items, it)
	}
	// Sortierung nach Lagerplatz, damit die Etiketten in Regal-Reihenfolge kommen
	sortLabelsByLocation(items)
	return items, rows.Err()
}

func sortLabelsByLocation(items []labelItem) {
	for i := 1; i < len(items); i++ {
		for j := i; j > 0 && labelLess(items[j], items[j-1]); j-- {
			items[j], items[j-1] = items[j-1], items[j]
		}
	}
}

func labelLess(a, b labelItem) bool {
	if a.Location != b.Location {
		if a.Location == "" || b.Location == "" {
			return b.Location == ""
		}
		return naturalLess(a.Location, b.Location)
	}
	return strings.ToLower(a.Name) < strings.ToLower(b.Name)
}

// naturalLess vergleicht "Fach 2" < "Fach 10".
func naturalLess(a, b string) bool {
	for a != "" && b != "" {
		ad, bd := leadingDigits(a), leadingDigits(b)
		if ad != "" && bd != "" {
			an, _ := strconv.Atoi(ad)
			bn, _ := strconv.Atoi(bd)
			if an != bn {
				return an < bn
			}
			a, b = a[len(ad):], b[len(bd):]
			continue
		}
		ra, rb := strings.ToLower(a[:1]), strings.ToLower(b[:1])
		if ra != rb {
			return ra < rb
		}
		a, b = a[1:], b[1:]
	}
	return len(a) < len(b)
}

func leadingDigits(s string) string {
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	return s[:i]
}

// partLabelURL: Ziel des QR-Codes auf dem Ersatzteil-Etikett – direkt die
// Buchungserfassung, am Lagerplatz des Etiketts vorausgewählt.
func partLabelURL(base string, it labelItem) string {
	u := base + "/inventory/" + it.PartID + "/booking"
	if it.NodeID != "" {
		u += "?loc=" + it.NodeID
	}
	return u
}
