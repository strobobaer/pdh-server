package web

// Nachweise zum Lagerbuch (Inventur Paket A, B4, B7, FE-16, FE-35):
//
//	GET /inventory/stock-at      Inventar zum Stichtag: Menge, Preis und Wert je Teil und Lagerort
//	GET /inventory/ledger-audit  Lagerbuch prüfen: rechnet die Tagessiegel nach
//
// Beide lesen nur. Recht inventory.audit: beim Inventar in der Abteilung des Lagerorts, beim
// Prüfen des Lagerbuchs überall (die Siegel gelten für das ganze Lager).

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	"pdh/internal/core/ledger"
)

// stockAtRow: ein Teil an einem Lagerort zum Stichtag.
type stockAtRow struct {
	PartID, Number, Name, Unit, Category string
	NodeID, Path                         string
	Qty, Price, Value                    string
	PriceNote                            string // „heutiger Stammpreis“ / „Preis unbekannt“
	NoProof                              bool   // Bestand ohne Buchungsnachweis
	qty, price, value                    float64
	priced                               bool
}

// stockAtSum: Summe eines Lagerorts oder einer Kategorie.
type stockAtSum struct {
	Name, Value string
	Count       int
	NoPrice     int
	value       float64
}

// StockAtData: Seite „Inventar zum Stichtag“.
type StockAtData struct {
	BaseData
	Date, Today      string
	Storage          string
	Storages         []partnerOption
	Rows             []stockAtRow
	ByPlace, ByGroup []stockAtSum
	Total            string
	NoPrice, NoProof int
	UseToday         bool // ohne Buchungspreis mit dem heutigen Stammpreis bewertet
	TodayURL         string
	Tools            listTools
	Error            string
}

// stockAuditNodes: die Lagerorte, an denen die Person Nachweise einsehen darf – auch ausgeblendete,
// denn zum Stichtag kann dort Bestand gelegen haben. Pfade wie loadStockPaths (ohne unsichtbare Ebenen).
func (h *Handler) stockAuditNodes(r *http.Request) ([]partnerOption, map[string]string, []stockNode, error) {
	sc, err := h.stockScopeFor(r, "inventory.audit")
	if err != nil {
		return nil, nil, nil, err
	}
	nodes, err := h.stockNodes(r.Context())
	if err != nil {
		return nil, nil, nil, err
	}
	byID := make(map[string]stockNode, len(nodes))
	for _, n := range nodes {
		byID[n.ID] = n
	}
	visible := func(n stockNode) bool { return !sc.None() && sc.Sees(deptOne(n.DeptEff), deptListHas) }
	allowed := map[string]string{} // Kennung -> Pfad; auch ohne Abteilung nur mit dem Recht
	var out []partnerOption
	for _, n := range nodes {
		if !visible(n) || !h.hasPermIn(r, "inventory.audit", deptOne(n.DeptEff)) {
			continue
		}
		path := n.Name
		seen := map[string]bool{n.ID: true}
		for cur := n.ParentID; cur != "" && !seen[cur]; {
			p, ok := byID[cur]
			if !ok {
				break
			}
			seen[cur] = true
			if visible(p) {
				path = p.Name + " › " + path
			}
			cur = p.ParentID
		}
		allowed[n.ID] = path
		out = append(out, partnerOption{Value: n.ID, Label: path})
	}
	sort.SliceStable(out, func(a, b int) bool { return naturalLess(out[a].Label, out[b].Label) })
	return out, allowed, nodes, nil
}

// stockAuditSubtree: der Lagerort root und alles darunter, soweit erlaubt.
func stockAuditSubtree(nodes []stockNode, allowed map[string]string, root string) []string {
	parent := make(map[string]string, len(nodes))
	for _, n := range nodes {
		parent[n.ID] = n.ParentID
	}
	var out []string
	for id := range allowed {
		seen := map[string]bool{}
		for cur := id; cur != "" && !seen[cur]; cur = parent[cur] {
			if cur == root {
				out = append(out, id)
				break
			}
			seen[cur] = true
		}
	}
	return out
}

// stockAtRows: pdh_stock_at für die Orte, mit Teiledaten. todayPrice: Zeilen ohne Buchungspreis mit
// dem heutigen Stammpreis bewerten.
func (h *Handler) stockAtRows(ctx context.Context, lang string, at time.Time, nodes []string, paths map[string]string, todayPrice bool) ([]stockAtRow, error) {
	rows, err := h.db.Query(ctx, `
		SELECT x.part_id::text, x.storage_node_id::text, x.qty::float8, x.unit_price::float8, x.no_proof,
		       COALESCE(p.part_number, ''), COALESCE(p.name, ''), COALESCE(p.unit, ''), COALESCE(p.category, ''),
		       CASE WHEN p.price > 0 THEN p.price END::float8
		  FROM pdh_stock_at($1, $2::uuid[]) x
		  JOIN spare_parts p ON p.id = x.part_id
		 WHERE x.qty <> 0`, at, nodes)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []stockAtRow
	for rows.Next() {
		var x stockAtRow
		var price, today *float64
		if err := rows.Scan(&x.PartID, &x.NodeID, &x.qty, &price, &x.NoProof, &x.Number, &x.Name, &x.Unit, &x.Category, &today); err != nil {
			return nil, err
		}
		x.Qty, x.Path = formatQty(x.qty), paths[x.NodeID]
		if price == nil && todayPrice && today != nil {
			price, x.PriceNote = today, tr(lang, "heutiger Stammpreis")
		}
		if price == nil {
			x.PriceNote = tr(lang, "Preis zum Buchungszeitpunkt unbekannt")
		} else {
			x.price, x.value, x.priced = *price, x.qty**price, true
			x.Price, x.Value = formatEuro(x.price), formatEuro(x.value)
		}
		out = append(out, x)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.SliceStable(out, func(a, b int) bool {
		if out[a].Path != out[b].Path {
			return naturalLess(out[a].Path, out[b].Path)
		}
		return naturalLess(out[a].Name+" "+out[a].Number, out[b].Name+" "+out[b].Number)
	})
	return out, nil
}

// stockAtSums: Summen nach key; unbewertete Zeilen werden gezählt, nicht mit 0 eingerechnet.
func stockAtSums(rows []stockAtRow, key func(stockAtRow) string) []stockAtSum {
	at := map[string]int{}
	var out []stockAtSum
	for _, x := range rows {
		k := key(x)
		i, ok := at[k]
		if !ok {
			i = len(out)
			at[k] = i
			out = append(out, stockAtSum{Name: k})
		}
		out[i].Count++
		if x.priced {
			out[i].value += x.value
		} else {
			out[i].NoPrice++
		}
	}
	for i := range out {
		out[i].Value = formatEuro(out[i].value)
	}
	slices.SortStableFunc(out, func(a, b stockAtSum) int {
		if naturalLess(a.Name, b.Name) {
			return -1
		}
		if naturalLess(b.Name, a.Name) {
			return 1
		}
		return 0
	})
	return out
}

// StockAtPage: GET /inventory/stock-at
func (h *Handler) StockAtPage(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	if getUser(r).IsSystemUser || !h.hasPerm(r, "inventory.audit") {
		http.Error(w, tr(lang, "Keine Berechtigung"), http.StatusForbidden)
		return
	}
	ctx, q := r.Context(), r.URL.Query()
	today := listToday()
	day := today
	if t, err := time.ParseInLocation("2006-01-02", q.Get("datum"), workLocation); err == nil {
		day = t
	}
	d := StockAtData{BaseData: h.baseData(r, "inventory-stock-at", "Inventar zum Stichtag", "Material"),
		Today: today.Format("2006-01-02"), UseToday: q.Get("bewerten") == "heute"}
	if day.Format("2006-01-02") > d.Today {
		day, d.Error = today, tr(lang, "Der Stichtag liegt in der Zukunft – gezeigt wird heute.")
	}
	d.Date = day.Format("2006-01-02")
	fail := func(err error) {
		componentLog("lager").Error().Err(err).Msg("inventar zum stichtag laden")
		http.Error(w, tr(lang, "Das Inventar konnte nicht geladen werden. Bitte erneut versuchen."), http.StatusInternalServerError)
	}
	options, allowed, all, err := h.stockAuditNodes(r)
	if err != nil {
		fail(err)
		return
	}
	d.Storages = options
	var nodes []string
	if v := strings.ToLower(q.Get("lagerort")); isUUIDString(v) && allowed[v] != "" {
		d.Storage = v
		nodes = stockAuditSubtree(all, allowed, v)
	} else {
		for id := range allowed {
			nodes = append(nodes, id)
		}
	}
	// Ende des Stichtags (Ortszeit)
	end := day.AddDate(0, 0, 1).Add(-time.Microsecond)
	if len(nodes) > 0 {
		if d.Rows, err = h.stockAtRows(ctx, lang, end, nodes, allowed, d.UseToday); err != nil {
			fail(err)
			return
		}
	}
	var total float64
	for _, x := range d.Rows {
		total += x.value
		if !x.priced {
			d.NoPrice++
		}
		if x.NoProof {
			d.NoProof++
		}
	}
	d.Total = formatEuro(total)
	d.ByPlace = stockAtSums(d.Rows, func(x stockAtRow) string { return x.Path })
	d.ByGroup = stockAtSums(d.Rows, func(x stockAtRow) string {
		if x.Category == "" {
			return tr(lang, "ohne Kategorie")
		}
		return x.Category
	})
	const base = "/inventory/stock-at"
	if q.Get("export") == "csv" {
		recs := make([][]string, 0, len(d.Rows))
		for _, x := range d.Rows {
			proof := ""
			if x.NoProof {
				proof = "Bestand ohne Buchungsnachweis"
			}
			recs = append(recs, []string{d.Date, x.Path, x.Number, x.Name, x.Category, x.Qty, x.Unit, x.Price, x.Value, x.PriceNote, proof})
		}
		writeListCSV(w, "inventar_"+d.Date+".csv", []string{"Stichtag", "Lagerort", "Teilenummer", "Teil", "Kategorie", "Menge", "Einheit",
			"Stückpreis", "Wert", "Preisangabe", "Hinweis"}, recs)
		return
	}
	clean := url.Values{"datum": {d.Date}}
	if d.Storage != "" {
		clean.Set("lagerort", d.Storage)
	}
	if d.UseToday {
		clean.Set("bewerten", "heute")
	}
	d.TodayURL = listURL(base, clean, map[string]string{"bewerten": "heute"})
	d.Tools = listToolsFor(&d.BaseData, base, clean, false, false, listURL(base, clean, map[string]string{"export": "csv"}),
		tr(lang, "%d Positionen zum %s", len(d.Rows), day.Format("02.01.2006")))
	w.Header().Set("Cache-Control", "no-store")
	h.render(w, "inventory_stock_at", d)
}

// ── Lagerbuch prüfen ─────────────────────────────────────────

// ledgerFinding: ein auffälliger Tag.
type ledgerFinding struct {
	Day, Text string
	Gap       bool // Lücke nach einer Wiederherstellung: erklärt, kein Fehler
}

// LedgerAuditData: Seite „Lagerbuch prüfen“. Ohne Zeilen des Lagerbuchs (FE-35).
type LedgerAuditData struct {
	BaseData
	Checked      bool
	OK           bool
	Since, Until string
	NoBase       bool
	Findings     []ledgerFinding
	Restores     []string
	Error        string
}

func germanDay(day string) string {
	if t, err := time.Parse("2006-01-02", day); err == nil {
		return t.Format("02.01.2006")
	}
	return day
}

// ledgerView: Ergebnis der Prüfung in Sätzen. Ein fehlendes Siegel zwischen Sicherungstag und
// Wiederherstellungstag ist eine erklärte Lücke, keine Veränderung – nicht aber für Tage, deren
// Siegel schon in der Sicherung standen.
func ledgerView(lang string, rep ledger.Report, d *LedgerAuditData) {
	d.Checked, d.NoBase = true, rep.NoBase
	d.Since, d.Until = germanDay(rep.Since), germanDay(rep.Until)
	restoreOf := func(day string) string {
		for _, x := range rep.Restores {
			if x.BackupDay != "" && day >= x.BackupDay && day > x.SealedUntil && (x.RestoreDay == "" || day <= x.RestoreDay) {
				return x.At.In(workLocation).Format("02.01.2006")
			}
		}
		return ""
	}
	bad := 0
	for _, day := range rep.Deviating {
		bad++
		d.Findings = append(d.Findings, ledgerFinding{Day: germanDay(day), Text: tr(lang, "Tag %s abweichend", germanDay(day))})
	}
	for _, day := range rep.Missing {
		if at := restoreOf(day); at != "" {
			d.Findings = append(d.Findings, ledgerFinding{Day: germanDay(day), Gap: true, Text: tr(lang, "%s: Lücke nach Wiederherstellung am %s", germanDay(day), at)})
			continue
		}
		bad++
		d.Findings = append(d.Findings, ledgerFinding{Day: germanDay(day), Text: tr(lang, "%s: Siegel fehlt", germanDay(day))})
	}
	for _, x := range rep.Restores {
		d.Restores = append(d.Restores, tr(lang, "Wiederhergestellt am %s (Sicherung vom %s)", x.At.In(workLocation).Format("02.01.2006 15:04"), germanDay(x.BackupDay)))
	}
	d.OK = !rep.NoBase && bad == 0
}

// LedgerAuditPage: GET /inventory/ledger-audit (?pruefen=1 rechnet nach)
func (h *Handler) LedgerAuditPage(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	if getUser(r).IsSystemUser || !h.stockPermAll(r, "inventory.audit") {
		http.Error(w, tr(lang, "Das Lagerbuch prüfen darf, wer das Recht „Lager-Nachweise einsehen“ überall hat."), http.StatusForbidden)
		return
	}
	d := LedgerAuditData{BaseData: h.baseData(r, "inventory-ledger-audit", "Lagerbuch prüfen", "Material")}
	if r.URL.Query().Get("pruefen") == "1" {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
		defer cancel()
		rep, err := ledger.Verify(ctx, h.db)
		if err != nil {
			componentLog("lager").Error().Err(err).Msg("lagerbuch prüfen")
			d.Error = tr(lang, "Die Prüfung konnte nicht durchgeführt werden. Bitte später erneut versuchen.")
		} else {
			ledgerView(lang, rep, &d)
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	h.render(w, "inventory_ledger_audit", d)
}
