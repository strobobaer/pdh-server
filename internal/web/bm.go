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
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/modules/inventory"
)

// Betriebsmittelausgabe (0.82.136, Entwurf 2026-12-09-betriebsmittelausgabe). Eine Seite mit Reitern:
//
//	GET  /bm                       ?tab=ausgabe|rueckgabe|bestand|auswertung|stellen (Teil 1),
//	                               lager|bestellungen|uebersicht (Teile 2 und 3)
//	POST /bm/issue                 Ausgabe an eine Person (Kostenstelle oder Anlage Pflicht)
//	POST /bm/return                Rückgabe (nur Rücknahme-Artikel, höchstens die offene Menge)
//	POST /bm/move                  Zugang oder Abgang ohne Person an einer Ausgabestelle
//	POST /bm/point                 Lagerort als Ausgabestelle ein- oder ausschalten (bm.admin)
//	POST /bm/part/{id}/returnable  Haken „Rücknahme“ am Teil (bm.admin)
//
// Rechte (je Ausgabestelle in deren Abteilung, hasPermRec auf den Lagerort): bm.issue gibt aus, nimmt
// zurück und bucht Zu- und Abgang; bm.admin verwaltet Ausgabestellen und Rücknahme-Artikel.

const (
	bmMaxDays   = 731
	bmReportCap = 5000
)

type bmTab struct{ Key, Label, Icon string }

// bmStockRow: ein Teil an der Ausgabestelle.
type bmStockRow struct {
	ID, Number, Name, Unit, Price string
	Qty                           float64
	QtyText                       string
	Returnable                    bool
	Kind                          string // Art: loan, aid, consumable (bm_loan.go)
	LoanDays                      int
}

// bmHeldRow: was eine Person noch hat (Rückgabe) bzw. Übersicht „hat noch“.
type bmHeldRow struct {
	PersonID, Person, PartID, Number, Name, Unit, Qty string
	QtyNum                                            float64
	CostCenterID, InfraID, Place                      string // Verwendungsort der offenen Ausgabe
}

// bmReportRow: eine Zeile der Auswertung.
type bmReportRow struct {
	At, Kind, Person, Part, Qty, Unit, Cost, Target, Stelle string
	Void                                                    bool // storniert: sichtbar, zählt aber nicht
	LossNote                                                string
	// berichtigt: Person vor der Berichtigung und Grund; FixURL nur mit dem Recht zum Korrigieren
	Before, Why, FixURL string
	// FormURL: Ausgabe-/Übergabeschein (PDF) – nur mit „Formulare drucken“ und bm.issue/bm.admin an der Ausgabestelle
	FormURL string
}

// bmNodeRow: Lagerort in der Verwaltung der Ausgabestellen.
type bmNodeRow struct {
	ID, Path string
	Issue    bool
	CanEdit  bool
	// Responsible: verantwortliche Person der Ausgabestelle (leer: die Betriebsmittel-Administratoren)
	Responsible string
	// NotLocation: Altbestand – die Ausgabestelle hängt an einem Regal, Fach oder Platz (kein Lagerort).
	NotLocation bool
}

// BMData: Seite „Betriebsmittelausgabe“.
type BMData struct {
	BaseData
	Tab                  string
	Tabs                 []bmTab
	Stellen              []partnerOption
	Stelle, StelleLabel  string
	Q                    string
	CardLocked           bool // Terminal mit Karte: der Empfänger steht fest
	Persons              []UserOption
	Person, PersonName   string
	CostCenters, Anlagen []partnerOption
	CostCenter, Anlage   string
	Rows                 []bmStockRow
	Held                 []bmHeldRow
	Report               []bmReportRow
	From, To             string
	Total                string
	ExportURL            string
	Nodes                []bmNodeRow
	PartsQ               string
	Parts                []bmStockRow
	Once                 string
	Message, Error       string
	CanIssue, CanAdmin   bool
	Capped               bool
	Extra                any // Teile 2 und 3
	CanOrder             bool
	K                    *bmKiosk // Kiosk-Ansicht (Reiter „start“, bm_kiosk.go)
	ReserveDays          int      // Reiter „Ausgabestellen“: Tage bis zum Verfall
	Fix                  *bmFix   // Reiter „Auswertung“: Zeile berichtigen (bm_correct.go)
	// Reiter „Geliehen“ (bm_loan.go): offene Leihen und Ausbuchungen; Lot: aus der Benachrichtigung
	Loans []bmLoanRow
	// Reiter „Bestellungen“ und „Übersicht“ (bm_orders.go)
	Orders, OrdersDone []bmOrderRow
	Overview           []bmOvStore
	Losses             []bmLossRow
	Lot, Today         string
	People             []UserOption // Reiter „Ausgabestellen“: Auswahl der verantwortlichen Person
}

// bmActor: wer bucht? Personen mit ihrem Konto; ein Systembenutzer (Terminal) nur dort, wo der
// Schalter „Betriebsmittel-Lager“ es erlaubt (Teil 2: bmTerminalActor).
func (h *Handler) bmActor(r *http.Request) (string, bool) {
	u := getUser(r)
	if u == nil || u.ID == "" {
		return "", false
	}
	if u.IsSystemUser {
		return h.bmTerminalActor(r)
	}
	if v := h.testView(r); v != nil && !h.bmTerminalOpen(r.Context(), v.TermID) {
		return "", false
	}
	return u.ID, true
}

// bmStellenFor: sichtbare Ausgabestellen (Pfad), an denen perm gilt.
func (h *Handler) bmStellenFor(r *http.Request, perms ...string) ([]partnerOption, map[string]string, error) {
	ctx := r.Context()
	sc, err := h.stockScopeFor(r, perms...)
	if err != nil {
		return nil, nil, err
	}
	if sc.None() || h.db == nil {
		return nil, map[string]string{}, nil
	}
	list, byID, _ := h.stockVisiblePaths(ctx, sc)
	ids := make([]string, 0, len(list))
	for _, o := range list {
		ids = append(ids, o.Value)
	}
	rows, err := h.db.Query(ctx, `SELECT id::text FROM storage_nodes WHERE issue_point AND active AND type = 'lagerort' AND id = ANY($1::uuid[])`, ids)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	ok := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, nil, err
		}
		ok[id] = true
	}
	var out []partnerOption
	paths := map[string]string{}
	only := ""
	if t := h.bmTerminalUID(r); t != "" {
		only = h.bmTerminalNode(ctx, t) // ein Terminal sieht nur sein Terminal-Lager
	}
	for _, o := range list {
		if ok[o.Value] && (only == "" || o.Value == only) {
			out = append(out, o)
			paths[o.Value] = byID[o.Value]
		}
	}
	return out, paths, rows.Err()
}

func bmTabsFor(canIssue, canOrder, canAdmin bool, extra []bmTab) []bmTab {
	var t []bmTab
	if canIssue || canOrder { // Kiosk (0.82.141): Ausgabe, Rückgabe und Reservierung in drei Schritten
		t = append(t, bmTab{"start", "Ausgabe", "ti-hand-grab"})
	}
	if canIssue { // „ausgabe“ und „rueckgabe“ (Tabellen) gibt es weiter unter ?tab=…, ohne Reiter
		t = append(t, bmTab{"bestand", "Bestand", "ti-packages"}, bmTab{"auswertung", "Auswertung", "ti-report"})
	}
	t = append(t, extra...)
	if canAdmin {
		t = append(t, bmTab{"stellen", "Ausgabestellen", "ti-building-warehouse"})
	}
	return t
}

// BMPage: GET /bm
func (h *Handler) BMPage(w http.ResponseWriter, r *http.Request) {
	canIssue := h.hasPerm(r, "bm.issue")
	canAdmin := h.hasPerm(r, "bm.admin")
	canOrder := h.hasPerm(r, "bm.order")
	extra, extraOK := h.bmExtraTabs(r)
	// „Geliehen“: mit Ausgabe-, Verwaltungs- oder Freigaberecht; sonst nur, wer eigene Leihen hat oder
	// als verantwortliche Person über welche entscheidet
	showLoans := !h.bmIsTerminal(r) && (canIssue || canAdmin || h.hasPerm(r, "bm.approve"))
	if !showLoans && !h.bmIsTerminal(r) {
		rows, err := h.bmLoanRows(r, inventory.BMLoanFilter{})
		if err != nil {
			componentLog("bm").Error().Err(err).Msg("leihen laden")
		}
		showLoans = len(rows) > 0
	}
	if !canIssue && !canOrder && !canAdmin && !extraOK && !showLoans {
		http.Error(w, "Keine Berechtigung für die Betriebsmittelausgabe.", http.StatusForbidden)
		return
	}
	if _, ok := h.bmActor(r); !ok {
		http.Error(w, "Die Betriebsmittelausgabe ist an diesem Terminal nicht freigeschaltet.", http.StatusForbidden)
		return
	}
	ctx, q := r.Context(), r.URL.Query()
	d := BMData{
		BaseData: h.baseData(r, "bm", "Betriebsmittelausgabe", "Material"),
		CanIssue: canIssue, CanAdmin: canAdmin, CanOrder: canOrder, Once: newBookOnce(),
		Message: q.Get("msg"), Error: q.Get("err"), Q: truncateRunes(q.Get("q"), 60),
		PartsQ: truncateRunes(q.Get("teil"), 60),
	}
	if showLoans {
		extra = append([]bmTab{{"geliehen", "Geliehen", "ti-clock-hour-4"}}, extra...)
	}
	d.Tabs = bmTabsFor(canIssue, canOrder, canAdmin, extra)
	if h.bmIsTerminal(r) { // Terminal: nur der Kiosk-Ablauf (Ausgabe, Rückgabe, Reservierung)
		var keep []bmTab
		for _, t := range d.Tabs {
			if t.Key == "start" {
				keep = append(keep, t)
			}
		}
		d.Tabs = keep
	}
	if len(d.Tabs) == 0 {
		http.Error(w, "Keine Berechtigung für die Betriebsmittelausgabe.", http.StatusForbidden)
		return
	}
	d.Tab = d.Tabs[0].Key
	for _, t := range d.Tabs {
		if t.Key == q.Get("tab") {
			d.Tab = t.Key
		}
	}
	if tb := q.Get("tab"); tb == "ausgabe" || tb == "rueckgabe" { // alte Adressen: der Kiosk hat beide Reiter ersetzt
		nq := url.Values{"tab": {"start"}, "mode": {tb}}
		for _, k := range []string{"stelle", "person", "kst", "anlage"} {
			if v := strings.TrimSpace(q.Get(k)); v != "" {
				nq.Set(k, v)
			}
		}
		if nq.Get("stelle") != "" {
			nq.Set("step", "2")
		}
		http.Redirect(w, r, "/bm?"+nq.Encode(), http.StatusSeeOther)
		return
	}
	fail := func(what string, err error) {
		componentLog("bm").Error().Err(err).Msg(what)
		if d.Error == "" {
			d.Error = tr(d.Lang, "Die Daten konnten nicht geladen werden.")
		}
	}
	if canIssue { // Ausgabe, Rückgabe, Bestand, Auswertung: nur Stellen mit bm.issue (Verwaltung rechnet getrennt)
		stellen, paths, err := h.bmStellenFor(r, "bm.issue")
		if err != nil {
			fail("ausgabestellen laden", err)
		}
		d.Stellen = stellen
		if s := q.Get("stelle"); paths[s] != "" {
			d.Stelle, d.StelleLabel = s, paths[s]
		} else if len(stellen) == 1 {
			d.Stelle, d.StelleLabel = stellen[0].Value, stellen[0].Label
		}
	}
	// Person: Kennung oder Namenssuche (die Karte läuft über POST /bm/person, nie über die Adresse).
	// Am Terminal ist der Empfänger immer der Karteninhaber.
	if cardPerson := h.bmTerminalCardPerson(r); cardPerson != "" {
		_ = h.db.QueryRow(ctx, `SELECT id::text, TRIM(first_name || ' ' || last_name) FROM users WHERE id = $1::uuid AND active AND NOT is_system_user`, cardPerson).Scan(&d.Person, &d.PersonName)
		d.CardLocked = true
	} else if p := q.Get("person"); isUUIDString(p) {
		_ = h.db.QueryRow(ctx, `SELECT id::text, TRIM(first_name || ' ' || last_name) FROM users WHERE id = $1::uuid AND active AND NOT is_system_user`, p).Scan(&d.Person, &d.PersonName)
	}
	if d.Person == "" && d.Q != "" {
		d.Persons = h.bmFindPeople(ctx, d.Q)
		if len(d.Persons) == 1 {
			d.Person, d.PersonName = d.Persons[0].ID, d.Persons[0].Name
			d.Persons = nil
		}
	}
	if d.Tab == "bestand" && d.Stelle != "" {
		if err := h.bmScope(r, d.Stelle, "bm.issue"); err != nil {
			fail("ortsrechte der ausgabestelle", err)
			d.Stelle, d.StelleLabel = "", "" // ohne geprüfte Ortsrechte nichts zeigen
		}
		ctx = r.Context()
	}
	switch d.Tab {
	case "start":
		h.bmKioskLoad(r, &d, canIssue, canOrder, fail)
	case "bestand":
		var ids []string
		for _, o := range d.Stellen {
			ids = append(ids, o.Value)
		}
		if d.Stelle != "" {
			ids = []string{d.Stelle}
			rows, err := h.bmStockAt(ctx, d.Stelle, d.PartsQ)
			if err != nil {
				fail("bestand an der ausgabestelle", err)
			}
			d.Rows = rows
			parts, err := h.bmPartSearch(ctx, d.PartsQ)
			if err != nil {
				fail("teile suchen", err)
			}
			d.Parts = bmPartsNotIn(parts, d.Rows)
		}
		held, err := h.bmHeld(r, "", d.Stelle, ids)
		if err != nil {
			fail("hat noch", err)
		}
		d.Held = held
	case "auswertung":
		h.bmReport(w, r, &d, fail)
		if w.Header().Get("Content-Disposition") != "" {
			return
		}
	case "geliehen":
		rows, err := h.bmLoanRows(r, inventory.BMLoanFilter{})
		if err != nil {
			fail("leihen laden", err)
		}
		d.Loans, d.Lot, d.Today = rows, q.Get("lot"), listToday().Format("2006-01-02")
		if d.Losses, err = h.bmLossRows(r); err != nil {
			fail("ausbuchungen laden", err)
		}
	case "stellen":
		if !canAdmin {
			http.Error(w, "Keine Berechtigung.", http.StatusForbidden)
			return
		}
		nodes, err := h.bmNodes(r)
		if err != nil {
			fail("lagerorte laden", err)
		}
		d.Nodes = nodes
		d.People = h.userOptions(ctx)
		d.ReserveDays = h.bmReserveDays(ctx)
		parts, err := h.bmPartSearch(ctx, d.PartsQ)
		if err != nil {
			fail("teile suchen", err)
		}
		d.Parts = parts
	default:
		h.bmExtraLoad(r, &d, fail)
	}
	h.render(w, "bm", d)
}

// bmFindPeople: aktive Personen (ohne Systembenutzer) nach Namen, höchstens 20.
func (h *Handler) bmFindPeople(ctx context.Context, q string) []UserOption {
	rows, err := h.db.Query(ctx, `SELECT id::text, TRIM(first_name || ' ' || last_name) FROM users
		WHERE active AND NOT is_system_user AND (first_name || ' ' || last_name) ILIKE $1 ESCAPE '\' ORDER BY last_name, first_name LIMIT 20`,
		"%"+escapeLike(q)+"%")
	if err != nil {
		componentLog("bm").Warn().Err(err).Msg("personen suchen")
		return nil
	}
	defer rows.Close()
	var out []UserOption
	for rows.Next() {
		var u UserOption
		if rows.Scan(&u.ID, &u.Name) == nil {
			out = append(out, u)
		}
	}
	return out
}

func (h *Handler) bmCostCenters(ctx context.Context) []partnerOption {
	rows, err := h.db.Query(ctx, `SELECT id::text, number || ' · ' || name FROM cost_centers WHERE active ORDER BY number LIMIT 500`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []partnerOption
	for rows.Next() {
		var o partnerOption
		if rows.Scan(&o.Value, &o.Label) == nil {
			out = append(out, o)
		}
	}
	return out
}

func (h *Handler) bmAnlagen(r *http.Request) []partnerOption {
	ar := h.actingRequest(r)
	paths := infraPathByID(h.infraTreeFor(ar))
	cs := h.constructionSight(ar)
	out := make([]partnerOption, 0, len(paths))
	for id, p := range paths {
		if cs.Locked(id) { // Anlage im Bau: nicht wählbar
			continue
		}
		out = append(out, partnerOption{Value: id, Label: p})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Label < out[j].Label })
	if len(out) > 2000 {
		out = out[:2000]
	}
	return out
}

// bmStockAt: Teile mit Bestand an einer Ausgabestelle (optional gefiltert).
func (h *Handler) bmStockAt(ctx context.Context, node, filter string) ([]bmStockRow, error) {
	args := []any{node}
	cond := ""
	if filter != "" {
		args = append(args, "%"+escapeLike(filter)+"%")
		cond = ` AND (sp.part_number ILIKE $2 OR sp.name ILIKE $2)`
	}
	rows, err := h.db.Query(ctx, inventory.BMSubtree(ctx)+` SELECT sp.id::text, sp.part_number, sp.name, COALESCE(sp.unit, ''), sp.price::float8, SUM(s.qty)::float8, sp.returnable
		FROM spare_part_stock s JOIN spare_parts sp ON sp.id = s.part_id
		WHERE s.storage_node_id IN (SELECT id FROM sub) AND sp.active AND s.qty > 0`+cond+`
		GROUP BY sp.id, sp.part_number, sp.name, sp.unit, sp.price, sp.returnable ORDER BY sp.name LIMIT 300`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []bmStockRow
	for rows.Next() {
		var p bmStockRow
		var price float64
		if err := rows.Scan(&p.ID, &p.Number, &p.Name, &p.Unit, &price, &p.Qty, &p.Returnable); err != nil {
			return nil, err
		}
		p.Price, p.QtyText = formatMoney(price), formatQty(p.Qty)
		out = append(out, p)
	}
	return out, rows.Err()
}

func formatMoney(v float64) string {
	return strings.Replace(fmt.Sprintf("%.2f", v), ".", ",", 1)
}

// bmPartSearch: aktive Teile nach Nummer oder Name (für Zugang und Rücknahme-Haken), höchstens 30.
func (h *Handler) bmPartSearch(ctx context.Context, q string) ([]bmStockRow, error) {
	if strings.TrimSpace(q) == "" {
		return nil, nil
	}
	rows, err := h.db.Query(ctx, `SELECT id::text, part_number, name, COALESCE(unit, ''), price::float8, returnable, bm_consumable, COALESCE(loan_days, 0) FROM spare_parts
		WHERE active AND (part_number ILIKE $1 OR name ILIKE $1) ORDER BY name LIMIT 30`, "%"+escapeLike(q)+"%")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []bmStockRow
	for rows.Next() {
		var p bmStockRow
		var price float64
		var consumable bool
		if err := rows.Scan(&p.ID, &p.Number, &p.Name, &p.Unit, &price, &p.Returnable, &consumable, &p.LoanDays); err != nil {
			return nil, err
		}
		p.Price, p.Kind = formatMoney(price), bmKindOf(p.Returnable, consumable)
		out = append(out, p)
	}
	return out, rows.Err()
}

// bmPartsNotIn: die gefundenen Teile ohne die, die schon mit Bestand in der Tabelle stehen (jedes Teil nur
// einmal, sonst gäbe es zwei Mengenfelder gleichen Namens).
func bmPartsNotIn(parts, rows []bmStockRow) []bmStockRow {
	in := map[string]bool{}
	for _, x := range rows {
		in[x.ID] = true
	}
	var out []bmStockRow
	for _, p := range parts {
		if !in[p.ID] {
			out = append(out, p)
		}
	}
	return out
}

// bmReturnRows: was die Person an dieser Ausgabestelle zurückgeben kann – nur mit gewählter Stelle, sonst nichts.
// Die offene Menge gilt je Ausgabestelle (zurückgegeben wird dort, wo ausgegeben wurde).
func (h *Handler) bmReturnRows(r *http.Request, person, stelle string) ([]bmHeldRow, error) {
	if person == "" || stelle == "" {
		return nil, nil
	}
	return h.bmHeld(r, person, stelle, nil)
}

// bmHeld: was Personen noch haben (Ausgaben minus Rückgaben je Ausgabestelle, Person, Teil und Verwendungsort;
// nur Rücknahme-Artikel), begrenzt auf node (oder, ohne node, die Stellen aus nodes). Mit person nur diese Person.
func (h *Handler) bmHeld(r *http.Request, person, node string, nodes []string) ([]bmHeldRow, error) {
	if node != "" {
		nodes = []string{node}
	}
	if len(nodes) == 0 {
		return nil, nil
	}
	// Nur Buchungen der betrachteten Stellen: nichts anderer Stellen fließt in Anzeige oder Summe ein.
	args := []any{nodes}
	where := " AND b.storage_node_id = ANY($1::uuid[])"
	if person != "" {
		args = append(args, person)
		where += fmt.Sprintf(" AND b.person_id = $%d::uuid", len(args))
	}
	rows, err := h.db.Query(r.Context(), `SELECT b.person_id::text, TRIM(u.first_name || ' ' || u.last_name), sp.id::text, sp.part_number, sp.name, COALESCE(sp.unit, ''),
		SUM(CASE b.kind WHEN 'issue' THEN b.qty ELSE -b.qty END)::float8,
		COALESCE(b.cost_center_id::text, ''), COALESCE(cc.number || ' · ' || cc.name, ''), COALESCE(b.infrastructure_id::text, '')
		FROM bm_issues_valid b JOIN spare_parts sp ON sp.id = b.part_id JOIN users u ON u.id = b.person_id
		LEFT JOIN cost_centers cc ON cc.id = b.cost_center_id
		WHERE TRUE`+where+`
		GROUP BY b.storage_node_id, b.person_id, u.first_name, u.last_name, sp.id, sp.part_number, sp.name, sp.unit, b.cost_center_id, cc.number, cc.name, b.infrastructure_id
		HAVING SUM(CASE b.kind WHEN 'issue' THEN b.qty ELSE -b.qty END) > 0
			AND (bool_or(sp.returnable) OR bool_or(EXISTS (SELECT 1 FROM bm_loans l WHERE l.movement_id = b.movement_id)))
		ORDER BY u.last_name, u.first_name, sp.name, cc.number LIMIT 1000`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []bmHeldRow
	var infra map[string]string // erst laden, wenn eine Zeile eine Anlage nennt
	var cs constructionSight
	for rows.Next() {
		var x bmHeldRow
		if err := rows.Scan(&x.PersonID, &x.Person, &x.PartID, &x.Number, &x.Name, &x.Unit, &x.QtyNum, &x.CostCenterID, &x.Place, &x.InfraID); err != nil {
			return nil, err
		}
		x.Qty = formatQty(x.QtyNum)
		if x.InfraID != "" {
			if infra == nil {
				ar := h.actingRequest(r)
				infra, cs = infraPathByID(h.infraTreeFor(ar)), h.constructionSight(ar)
			}
			name := infra[x.InfraID]
			if cs.Locked(x.InfraID) {
				name = tr(h.requestLang(r), constructionNeutralName)
			}
			x.Place = strings.TrimSpace(x.Place + " " + name)
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// bmReport: Auswertung im Zeitraum nach Person, Kostenstelle und Anlage; mit ?export=csv als CSV.
func (h *Handler) bmReport(w http.ResponseWriter, r *http.Request, d *BMData, fail func(string, error)) {
	q := r.URL.Query()
	today := listToday()
	from, to := listDateRange(q, today.AddDate(0, 0, -29), today, bmMaxDays)
	d.From, d.To = from.Format("2006-01-02"), to.Format("2006-01-02")
	ctx := r.Context()
	_, paths, err := h.bmStellenFor(r, "bm.issue")
	if err != nil {
		fail("ausgabestellen laden", err)
		return
	}
	ids := make([]string, 0, len(paths))
	for id := range paths {
		ids = append(ids, id)
	}
	args := []any{from, to.AddDate(0, 0, 1), ids}
	cond := ""
	if isUUIDString(d.Person) {
		args = append(args, d.Person)
		cond += fmt.Sprintf(" AND b.person_id = $%d::uuid", len(args))
	}
	if isUUIDString(q.Get("kst")) {
		args = append(args, q.Get("kst"))
		cond += fmt.Sprintf(" AND b.cost_center_id = $%d::uuid", len(args))
	}
	if d.Stelle != "" {
		args = append(args, d.Stelle)
		cond += fmt.Sprintf(" AND b.storage_node_id = $%d::uuid", len(args))
	}
	rows, err := h.db.Query(ctx, `SELECT b.created_at, b.kind, TRIM(u.first_name || ' ' || u.last_name), sp.part_number || ' · ' || sp.name, b.qty::float8, COALESCE(sp.unit, ''),
		b.cost::float8, COALESCE(cc.number || ' · ' || cc.name, ''), COALESCE(b.infrastructure_id::text, ''), b.storage_node_id::text,
		b.storno_movement_id IS NOT NULL OR b.superseded_at IS NOT NULL, b.id::text, b.part_id::text, m.storage_node_id::text,
		COALESCE(TRIM(ou.first_name || ' ' || ou.last_name), ''), COALESCE(o.superseded_reason, ''), b.loss_charged, COALESCE(b.loss_note, '')
		FROM bm_issues b JOIN stock_movements m ON m.id = COALESCE(b.movement_id, b.loss_of)
		LEFT JOIN bm_issues o ON o.id = b.replaces_id LEFT JOIN users ou ON ou.id = o.person_id JOIN spare_parts sp ON sp.id = b.part_id JOIN users u ON u.id = b.person_id
		LEFT JOIN cost_centers cc ON cc.id = b.cost_center_id
		WHERE b.created_at >= $1 AND b.created_at < $2 AND b.storage_node_id = ANY($3::uuid[]) AND (b.superseded_at IS NULL OR b.kind = 'loss')`+cond+`
		ORDER BY b.created_at DESC LIMIT `+fmt.Sprint(bmReportCap+1), args...)
	if err != nil {
		fail("auswertung laden", err)
		return
	}
	defer rows.Close()
	var infra map[string]string // erst laden, wenn eine Zeile eine Anlage nennt
	var cs constructionSight
	var total float64
	type bmFixable struct {
		row            int
		id, part, node string
	}
	var fixable []bmFixable
	type bmFormRef struct {
		row           int
		id, node, grp string // grp: eine Buchung (Zeitpunkt, Art, Person) – sie kann mehrere Ausgabestellen umfassen
	}
	var formIDs []bmFormRef
	for rows.Next() {
		var at time.Time
		var kind, person, part, unit, kst, infraID, node string
		var qty, cost float64
		var void bool
		var id, partID, moveNode, before, why, lossNote string
		var charged bool
		if err := rows.Scan(&at, &kind, &person, &part, &qty, &unit, &cost, &kst, &infraID, &node, &void, &id, &partID, &moveNode, &before, &why, &charged, &lossNote); err != nil {
			fail("auswertung lesen", err)
			return
		}
		if len(d.Report) >= bmReportCap {
			d.Capped = true
			break
		}
		target := kst
		if infraID != "" {
			if infra == nil {
				ar := h.actingRequest(r)
				infra, cs = infraPathByID(h.infraTreeFor(ar)), h.constructionSight(ar)
			}
			p := infra[infraID]
			if cs.Locked(infraID) {
				p = tr(d.Lang, constructionNeutralName)
			}
			if p != "" {
				target = strings.TrimSpace(target + " " + p)
			}
		}
		label := "Ausgabe"
		if kind == "return" {
			label = "Rückgabe"
		}
		if kind == "loss" {
			label = "Bruch/Schwund (ohne Verrechnung)"
			if charged {
				label = "Bruch/Schwund (verrechnet)"
			}
		}
		if !void {
			total += cost
		}
		d.Report = append(d.Report, bmReportRow{At: at.In(workLocation).Format("02.01.2006 15:04"), Kind: label, Person: person, Part: part,
			Qty: formatQty(qty), Unit: unit, Cost: formatMoney(cost), Target: target, Stelle: paths[node], Void: void,
			Before: before, Why: why, LossNote: lossNote})
		locked := infraID != "" && cs.Locked(infraID)
		if locked { // Anlage im Bau: auch die Notiz zum Schwund bleibt verborgen
			d.Report[len(d.Report)-1].LossNote = ""
		}
		if !void && kind != "loss" && !locked { // das Recht wird nach dem Lesen geprüft (die Abfrage belegt noch eine Verbindung)
			fixable = append(fixable, bmFixable{len(d.Report) - 1, id, partID, moveNode})
			formIDs = append(formIDs, bmFormRef{len(d.Report) - 1, id, node, at.Format(time.RFC3339Nano) + "|" + kind + "|" + person})
		}
	}
	rows.Close()
	may := map[string]bool{}
	for _, f := range fixable {
		key := f.part + "|" + f.node
		ok, seen := may[key]
		if !seen {
			ok = h.bmMayCorrect(r, f.part, f.node)
			may[key] = ok
		}
		if ok {
			d.Report[f.row].FixURL = listURL("/bm", q, map[string]string{"fix": f.id, "msg": "", "err": "", "ok": ""})
		}
	}
	if h.hasPerm(r, permFormsPrint) {
		okNode := map[string]bool{}
		groupOK := map[string]bool{} // der Beleg gilt für die ganze Buchung: Link nur mit Recht an allen ihren Ausgabestellen
		for _, f := range formIDs {
			ok, seen := okNode[f.node]
			if !seen {
				a, _ := h.bmNodeAllowed(r, f.node, []string{"bm.issue"})
				b, _ := h.bmNodeAllowed(r, f.node, []string{"bm.admin"})
				ok = (a || b) && h.hasPermRec(r, permFormsPrint, "storage", f.node)
				okNode[f.node] = ok
			}
			if g, has := groupOK[f.grp]; !has {
				groupOK[f.grp] = ok
			} else {
				groupOK[f.grp] = g && ok
			}
		}
		for _, f := range formIDs {
			if groupOK[f.grp] {
				d.Report[f.row].FormURL = "/forms/ausgabeschein/bm/" + f.id
			}
		}
	}
	if fix := q.Get("fix"); isUUIDString(fix) {
		form, err := h.bmFixLoad(r, ids, fix)
		switch {
		case err == nil:
			d.Fix = form
		case d.Error == "":
			d.Error = tr(d.Lang, "Diese Zeile lässt sich nicht berichtigen.")
		}
	}
	d.Total = formatMoney(total)
	d.ExportURL = listURL("/bm", q, map[string]string{"export": "csv"})
	if q.Get("export") == "csv" {
		recs := make([][]string, 0, len(d.Report))
		for _, x := range d.Report {
			kind, cost := x.Kind, x.Cost
			if x.Void { // in der CSV ohne Kosten, damit eine Summe der Spalte stimmt
				kind, cost = kind+" (storniert)", ""
			}
			if x.Before != "" {
				kind += " (berichtigt: vorher " + x.Before + " – " + x.Why + ")"
			}
			recs = append(recs, []string{x.At, kind, x.Person, x.Part, x.Qty, x.Unit, cost, x.Target, x.Stelle})
		}
		writeListCSV(w, fmt.Sprintf("betriebsmittelausgabe_%s_%s.csv", d.From, d.To),
			[]string{"Zeitpunkt", "Art", "Person", "Teil", "Menge", "Einheit", "Kosten", "Kostenstelle/Anlage", "Ausgabestelle"}, recs)
	}
}

// bmNodes: Lagerorte der Verwaltung (alle sichtbaren, mit Schalter Ausgabestelle).
func (h *Handler) bmNodes(r *http.Request) ([]bmNodeRow, error) {
	ctx := r.Context()
	sc, err := h.stockScopeFor(r, "bm.admin")
	if err != nil {
		return nil, err
	}
	if sc.None() {
		return nil, nil
	}
	list, _, _ := h.stockVisiblePaths(ctx, sc)
	ids := make([]string, 0, len(list))
	for _, o := range list {
		ids = append(ids, o.Value)
	}
	rows, err := h.db.Query(ctx, `SELECT id::text, issue_point, type = 'lagerort', COALESCE(bm_responsible_id::text, '') FROM storage_nodes WHERE id = ANY($1::uuid[])`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	on, loc, resp := map[string]bool{}, map[string]bool{}, map[string]string{}
	for rows.Next() {
		var id string
		var ip, lo bool
		var who string
		if err := rows.Scan(&id, &ip, &lo, &who); err != nil {
			return nil, err
		}
		on[id], loc[id], resp[id] = ip, lo, who
	}
	// Nur Lagerorte (Regal, Fach und Platz können keine Ausgabestelle sein); ein Altbestand, der noch an einem
	// Unterort hängt, bleibt mit dem Hinweis „kein Lagerort“ sichtbar und kann nur aufgehoben werden.
	var out []bmNodeRow
	for _, o := range list {
		if !loc[o.Value] && !on[o.Value] {
			continue
		}
		out = append(out, bmNodeRow{ID: o.Value, Path: o.Label, Issue: on[o.Value], NotLocation: !loc[o.Value], Responsible: resp[o.Value], CanEdit: h.hasPermRec(r, "bm.admin", "storage", o.Value)})
	}
	return out, rows.Err()
}

// ── Schreibende Wege ──────────────────────────────────────────────────────────────────────────

func bmBack(w http.ResponseWriter, r *http.Request, keep url.Values, msg string, err error) {
	if err == nil && keep.Get("tab") == "start" && keep.Get("step") == "3" { // Kiosk: nach dem Buchen die Bestätigung
		keep = bmDoneKeep(keep)
	}
	bookBackTo(w, r, "/bm", keep, msg, err)
}

// bmParseQtys liest die Mengen des Formulars: „q_<Teil>“ (Ausgabe, Zu- und Abgang; bei der Rückgabe gilt der
// Verwendungsort aus den Feldern kst und anlage) und „r_<Teil>|<Kostenstelle>|<Anlage>“ (Rückgabe je
// Verwendungsort der offenen Ausgabe). Reihenfolge nach Teil.
func bmParseQtys(r *http.Request, node string) ([]inventory.BMItem, error) {
	var items []inventory.BMItem
	for k, vs := range r.Form {
		isQ, isR := strings.HasPrefix(k, "q_"), strings.HasPrefix(k, "r_")
		if (!isQ && !isR) || len(vs) == 0 || strings.TrimSpace(vs[0]) == "" {
			continue
		}
		pid, kst, anl := strings.ToLower(k[2:]), strings.ToLower(strings.TrimSpace(r.FormValue("kst"))), strings.ToLower(strings.TrimSpace(r.FormValue("anlage")))
		if isR {
			parts := strings.Split(k[2:], "|")
			if len(parts) != 3 {
				return nil, errors.New("Ungültiges Teil")
			}
			pid, kst, anl = strings.ToLower(parts[0]), strings.ToLower(parts[1]), strings.ToLower(parts[2])
		}
		if !isUUIDString(pid) || (kst != "" && !isUUIDString(kst)) || (anl != "" && !isUUIDString(anl)) {
			return nil, errors.New("Ungültiges Teil")
		}
		q, err := parseQty(vs[0])
		if err != nil || !(q >= 0) {
			return nil, errors.New("Bitte gültige Mengen eingeben")
		}
		if q == 0 {
			continue
		}
		bn := strings.ToLower(strings.TrimSpace(r.FormValue("n_" + pid))) // Unterort der Ausgabestelle (Regal, Fach, Platz)
		if bn != "" && !isUUIDString(bn) {
			return nil, errors.New("Ungültiger Lagerort")
		}
		items = append(items, inventory.BMItem{PartID: pid, NodeID: node, BookNodeID: bn, Qty: q, CostCenterID: kst, InfraID: anl})
	}
	sort.Slice(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if a.PartID != b.PartID {
			return a.PartID < b.PartID
		}
		if a.CostCenterID != b.CostCenterID {
			return a.CostCenterID < b.CostCenterID
		}
		return a.InfraID < b.InfraID
	})
	return items, nil
}

// bmPrep: gemeinsame Prüfungen der Buchungswege (Form lesen, Ausgabestelle, Recht, Handelnder).
func (h *Handler) bmPrep(w http.ResponseWriter, r *http.Request, perm string) (actor, node string, keep url.Values, ok bool) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Ungültige Eingabe.", http.StatusBadRequest)
		return
	}
	node = strings.ToLower(strings.TrimSpace(r.FormValue("stelle")))
	keep = url.Values{"tab": {r.FormValue("tab")}}
	if isUUIDString(node) {
		keep.Set("stelle", node)
	}
	bmCarry(r, keep)
	if !isUUIDString(node) || !h.hasPermRec(r, perm, "storage", node) {
		http.Error(w, "Keine Berechtigung an dieser Ausgabestelle.", http.StatusForbidden)
		return
	}
	if err := h.bmScope(r, node, perm); err != nil { // Unterorte ohne Recht nehmen keine Buchung an; ohne geprüfte Rechte keine Buchung
		http.Error(w, "Die Rechte der Lagerorte konnten nicht geprüft werden. Bitte später erneut versuchen.", http.StatusServiceUnavailable)
		return
	}
	a, aok := h.bmActor(r)
	if !aok {
		http.Error(w, "Die Betriebsmittelausgabe ist an diesem Terminal nicht freigeschaltet.", http.StatusForbidden)
		return
	}
	if t := h.bmTerminalUID(r); t != "" && h.bmTerminalNode(r.Context(), t) != node {
		http.Error(w, "Dieses Terminal gibt nur aus seinem Terminal-Lager aus.", http.StatusForbidden)
		return
	}
	return a, node, keep, true
}

func bmOnce(r *http.Request) (string, error) {
	once := strings.TrimSpace(r.FormValue("once"))
	if once == "" || len(once) > bookOnceMaxLen {
		return "", errBookStale
	}
	return once, nil
}

// BMIssueWeb: POST /bm/issue und /bm/return
func (h *Handler) BMBookWeb(kind inventory.BMKind) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		perm := "bm.issue"
		actor, node, keep, ok := h.bmPrep(w, r, perm)
		if !ok {
			return
		}
		lang := h.requestLang(r)
		person := strings.ToLower(strings.TrimSpace(r.FormValue("person")))
		// Der Karteninhaber wird genau einmal ermittelt (bmPrep) und gilt für Buchenden und Empfänger: Am
		// Terminal mit Karte ist der Empfänger immer der Karteninhaber, nie die Person aus dem Formular.
		if t := h.bmTerminalUID(r); t != "" && actor != t {
			person = actor
		}
		kst, anlage := strings.ToLower(strings.TrimSpace(r.FormValue("kst"))), strings.ToLower(strings.TrimSpace(r.FormValue("anlage")))
		if isUUIDString(person) {
			keep.Set("person", person)
		}
		if isUUIDString(kst) {
			keep.Set("kst", kst)
		}
		if isUUIDString(anlage) {
			keep.Set("anlage", anlage)
		}
		fail := func(err error) { bmBack(w, r, keep, "", err) }
		once, err := bmOnce(r)
		if err != nil {
			fail(err)
			return
		}
		if !isUUIDString(person) {
			fail(errors.New(tr(lang, "Bitte zuerst eine Person wählen.")))
			return
		}
		items, err := bmParseQtys(r, node)
		if err != nil {
			fail(err)
			return
		}
		if kind == inventory.BMIssue { // Reservierungen der Person abholen (Kiosk, Schritt 3)
			pk, err := h.bmPickItems(r, node, person)
			if err != nil {
				fail(err)
				return
			}
			items = append(items, pk...)
		}
		if len(items) == 0 {
			fail(errors.New(tr(lang, "Bitte mindestens eine Menge eingeben.")))
			return
		}
		// Anlage im Bau (B2): weder ausgeben noch zurücknehmen
		cs := h.constructionSight(h.actingRequest(r))
		if cs.Locked(anlage) || slices.ContainsFunc(items, func(it inventory.BMItem) bool { return cs.Locked(it.InfraID) }) {
			fail(errors.New(msgConstructionLocked))
			return
		}
		tg := inventory.BMTarget{PersonID: person, Notes: truncateRunes(r.FormValue("notes"), 500), Today: listToday()}
		if kind == inventory.BMIssue {
			dues := bmDues(r.Form)
			for i := range items {
				items[i].DueOn, items[i].DueSet = dues["due_"+items[i].PartID]
			}
			if !h.bmAskDueDays(w, r, person, items) {
				return
			}
		}
		if kind == inventory.BMIssue {
			if isUUIDString(anlage) {
				if _, seen := infraPathByID(h.infraTreeFor(r))[anlage]; !seen {
					fail(errors.New(tr(lang, "Die Anlage gibt es nicht.")))
					return
				}
				tg.InfraID = anlage
				// Die Kostenstelle kommt aus der Anlage (eigene, sonst die der übergeordneten): eine andere Wahl wird
				// abgelehnt, nicht stillschweigend ersetzt. Hat die Anlage keine, bleibt die Handwahl.
				cc, err := h.inv.InfraCostCenter(r.Context(), anlage)
				if err != nil {
					fail(err)
					return
				}
				if cc != "" {
					if isUUIDString(kst) && kst != cc {
						fail(errors.New(tr(lang, "Die Kostenstelle passt nicht zur gewählten Anlage.")))
						return
					}
					kst = cc
				}
			}
			if isUUIDString(kst) {
				var okKst bool
				if err := h.db.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM cost_centers WHERE id = $1::uuid AND active)`, kst).Scan(&okKst); err != nil || !okKst {
					fail(errors.New(tr(lang, "Die Kostenstelle gibt es nicht.")))
					return
				}
				tg.CostCenterID = kst
			}
			if tg.CostCenterID == "" && tg.InfraID == "" {
				fail(errors.New(tr(lang, "Bitte eine Kostenstelle oder eine Anlage wählen.")))
				return
			}
		}
		res, err := h.inv.BMBook(r.Context(), kind, items, tg, actor, pageOnceClaimTx("bm", "/bm", getUser(r).ID, once))
		if err != nil {
			fail(err)
			return
		}
		var cost float64
		for _, x := range res {
			cost += x.Cost
		}
		msg := tr(lang, "%d Position(en) ausgegeben, Kosten %s €", len(res), formatMoney(cost))
		if n := h.bmCostName(r.Context(), res[0].CostCenterID); n != "" && kind == inventory.BMIssue {
			msg += " · " + tr(lang, "Kostenstelle") + " " + n
		}
		if kind == inventory.BMReturn {
			msg = tr(lang, "%d Position(en) zurückgenommen, Gutschrift %s €", len(res), formatMoney(-cost))
		}
		componentLog("bm").Info().Str("art", string(kind)).Str("person", person).Int("positionen", len(res)).Msg("betriebsmittel gebucht")
		h.bmAutoStore(r.Context(), node) // Terminal-Lager unter dem Mindestbestand: gleich bestellen
		bmBack(w, r, keep, msg, nil)
	}
}

// BMMoveWeb: POST /bm/move – Zugang oder Abgang ohne Person.
func (h *Handler) BMMoveWeb(w http.ResponseWriter, r *http.Request) {
	if h.bmIsTerminal(r) {
		http.Error(w, "Am Terminal nicht möglich.", http.StatusForbidden)
		return
	}
	actor, node, keep, ok := h.bmPrep(w, r, "bm.issue")
	if !ok {
		return
	}
	lang := h.requestLang(r)
	fail := func(err error) { bmBack(w, r, keep, "", err) }
	once, err := bmOnce(r)
	if err != nil {
		fail(err)
		return
	}
	items, err := bmParseQtys(r, node)
	if err != nil {
		fail(err)
		return
	}
	if len(items) == 0 {
		fail(errors.New(tr(lang, "Bitte mindestens eine Menge eingeben.")))
		return
	}
	in := r.FormValue("art") != "out"
	if err := h.inv.BMStockMove(r.Context(), in, items, truncateRunes(r.FormValue("notes"), 500), actor, pageOnceClaimTx("bm", "/bm", getUser(r).ID, once)); err != nil {
		fail(err)
		return
	}
	h.bmAutoStore(r.Context(), node)
	msg := tr(lang, "%d Position(en) zugebucht", len(items))
	if !in {
		msg = tr(lang, "%d Position(en) abgebucht", len(items))
	}
	bmBack(w, r, keep, msg, nil)
}

// BMPointWeb: POST /bm/point – Lagerort zur Ausgabestelle machen oder zurücknehmen (bm.admin am Ort).
func (h *Handler) BMPointWeb(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Ungültige Eingabe.", http.StatusBadRequest)
		return
	}
	node := strings.ToLower(strings.TrimSpace(r.FormValue("node")))
	if !isUUIDString(node) || !h.hasPermRec(r, "bm.admin", "storage", node) {
		http.Error(w, "Keine Berechtigung.", http.StatusForbidden)
		return
	}
	on := r.FormValue("on") == "1"
	keep := url.Values{"tab": {"stellen"}}
	if on {
		tag, err := h.db.Exec(r.Context(), `UPDATE storage_nodes SET issue_point = true WHERE id = $1::uuid AND type = 'lagerort'`, node)
		if err != nil {
			bmBack(w, r, keep, "", err)
			return
		}
		if tag.RowsAffected() == 0 {
			bmBack(w, r, keep, "", errors.New(tr(h.requestLang(r), "Eine Ausgabestelle muss ein Lagerort sein (kein Regal, Fach oder Platz).")))
			return
		}
	} else {
		// Zählen und Abschalten in einer Transaktion unter derselben Zeilensperre wie BMReserve (FOR SHARE):
		// eine gleichzeitige Reservierung wird entweder gezählt oder lehnt die abgeschaltete Stelle ab.
		tx, err := h.db.Begin(r.Context())
		if err != nil {
			bmBack(w, r, keep, "", err)
			return
		}
		defer tx.Rollback(r.Context())
		var lockedID string
		if err := tx.QueryRow(r.Context(), `SELECT id::text FROM storage_nodes WHERE id = $1::uuid FOR UPDATE`, node).Scan(&lockedID); err != nil {
			bmBack(w, r, keep, "", err)
			return
		}
		// ein Terminal-Lager (Teil 2) hängt an seiner Bezugs-Ausgabestelle: erst dort lösen
		var used int
		if err := tx.QueryRow(r.Context(), `SELECT COUNT(*) FROM bm_stores WHERE source_node_id = $1::uuid`, node).Scan(&used); err != nil {
			bmBack(w, r, keep, "", err)
			return
		}
		if used > 0 {
			bmBack(w, r, keep, "", errors.New("Die Ausgabestelle ist Bezugslager eines Terminal-Lagers."))
			return
		}
		var openRes int // offene Reservierungen liegen als Menge am Ort: erst abholen oder stornieren
		if err := tx.QueryRow(r.Context(), `SELECT COUNT(*) FROM bm_reservations WHERE storage_node_id = $1::uuid AND status = 'open'`, node).Scan(&openRes); err != nil {
			bmBack(w, r, keep, "", err)
			return
		}
		var openOrders int // Bestellungen holen hier ihre Ware: erst buchen oder stornieren
		if err := tx.QueryRow(r.Context(), `SELECT COUNT(*) FROM bm_orders WHERE source_node_id = $1::uuid AND status IN ('pending', 'released')`, node).Scan(&openOrders); err != nil {
			bmBack(w, r, keep, "", err)
			return
		}
		if openOrders > 0 {
			bmBack(w, r, keep, "", errors.New(tr(h.requestLang(r), "Die Ausgabestelle hat noch offene Bestellungen. Bitte erst buchen oder stornieren.")))
			return
		}
		if openRes > 0 {
			bmBack(w, r, keep, "", errors.New(tr(h.requestLang(r), "Die Ausgabestelle hat noch offene Reservierungen. Bitte erst abholen oder stornieren.")))
			return
		}
		if _, err := tx.Exec(r.Context(), `UPDATE storage_nodes SET issue_point = false WHERE id = $1::uuid`, node); err != nil {
			bmBack(w, r, keep, "", err)
			return
		}
		if err := tx.Commit(r.Context()); err != nil {
			bmBack(w, r, keep, "", err)
			return
		}
	}
	bmBack(w, r, keep, tr(h.requestLang(r), "Gespeichert."), nil)
}

// BMReturnableWeb: POST /bm/part/{id}/returnable – Art und Leihdauer am Teil (bm.admin überall: das Teil
// gehört keinem Lagerort allein). Felder art (loan|aid|consumable) und days; on=1/0 wie bisher.
func (h *Handler) BMReturnableWeb(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Ungültige Eingabe.", http.StatusBadRequest)
		return
	}
	id := strings.ToLower(chi.URLParam(r, "id"))
	if !isUUIDString(id) || !h.hasPermRec(r, "bm.admin", "part", id) {
		http.Error(w, "Keine Berechtigung.", http.StatusForbidden)
		return
	}
	keep := url.Values{"tab": {"stellen"}, "teil": {truncateRunes(r.FormValue("teil"), 60)}}
	kind := r.FormValue("art")
	if kind == "" {
		kind = bmKindAid
		if r.FormValue("on") == "1" {
			kind = bmKindLoan
		}
	}
	returnable, consumable, days, err := bmKindValues(kind, r.FormValue("days"))
	if err != nil {
		bmBack(w, r, keep, "", err)
		return
	}
	tag, err := h.db.Exec(r.Context(), `UPDATE spare_parts SET returnable = $2, bm_consumable = $3, loan_days = NULLIF($4::int, 0) WHERE id = $1::uuid`, id, returnable, consumable, days)
	if err != nil || tag.RowsAffected() == 0 {
		bmBack(w, r, keep, "", errors.New("Das Teil gibt es nicht."))
		return
	}
	bmBack(w, r, keep, tr(h.requestLang(r), "Gespeichert."), nil)
}
