package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/modules/inventory"
)

// Seiten „Inventur“ (0.82.103), Seitenaufbau Aktion:
//
//	GET  /inventory/stocktake              offene Inventuren und „Neue Inventur“ (Vorbelegung ?loc=<Ort>)
//	POST /inventory/stocktake              anlegen: ein Lagerort samt Unterorten
//	GET  /inventory/stocktake/{id}         Zählliste; geschlossen: nur lesen. ?zeilen=1: nur die Zeilen (JSON)
//	POST /inventory/stocktake/{id}/counts  Zwischenstand: nur die geänderten Zeilen (JSON)
//	POST /inventory/stocktake/{id}/items   Teil an einem Ort der Inventur ergänzen (JSON)
//	POST /inventory/stocktake/{id}/book    Differenzen buchen, Inventur schließen (JSON)
//	POST /inventory/stocktake/{id}/cancel  abbrechen mit Grund, nichts buchen (JSON)
//	POST /inventory/stocktake/{id}/confirm eigene Zählung bestätigen (JSON)
//	POST /inventory/stocktake/{id}/reverse gebuchte Inventur als Ganzes stornieren (Formular)
//
// Regeln und Sperren stehen im Kern (inventory/stocktake.go), die Rechte in stock_rights.go –
// hier wird beides nur aufgerufen. Am Anlagenterminal gibt es die Inventur nicht.
//
// Die Zeilen baut immer die Vorlage „st-list“: beim Öffnen der Seite und als Antwort auf jedes
// Speichern. pdh-stocktake.js übernimmt daraus, was sich geändert hat, und lässt eigene noch
// nicht gespeicherte Eingaben stehen.

// stocktakeRow: eine Zeile der Zählliste.
type stocktakeRow struct {
	ID, Part, Number, Name, EAN, Unit string // Part "" = leerer Platz
	Expected, Counted                 string // Counted "" = noch nicht gezählt
	Reserved                          string // am Ort reserviert ("" = nichts): schon abgebucht, nicht mitzählen
	Diff, DiffClass                   string // ok | warn (mehr) | err (weniger)
	Meta                              string // gezählt von … am …
	NoPart                            bool   // Menge ohne Teil: so lässt sich nicht buchen
}

// stocktakeGroup: die Zeilen eines Lagerorts.
type stocktakeGroup struct {
	Node, Path string
	Rows       []stocktakeRow
}

// stocktakeView: die Zählliste (Vorlage „st-list“).
type stocktakeView struct {
	Lang           string
	Open           bool
	Groups         []stocktakeGroup
	Counted, Total int
	Diffs          int // Zeilen, die beim Buchen eine Korrektur ergeben
}

func (v stocktakeView) Language() string { return v.Lang }

// stocktakeBand: was die Person gerade darf (Menüband und Knöpfe der Zählliste).
type stocktakeBand struct {
	ID     string  // für die Drucktasten
	Count  workAct // Speichern, Scannen
	Book   workAct
	Cancel workAct
}

// stocktakeConfirm: Stand der Bestätigungen an der offenen Inventur.
type stocktakeConfirm struct {
	Text string // „Bestätigt: 2 von 3 Zählenden“ ("" = noch hat niemand gezählt)
	Mine bool   // die Person hat gezählt und noch nicht (wieder) bestätigt
}

// StocktakePageData: Zählliste einer Inventur.
type StocktakePageData struct {
	BaseData
	ID, Number     string
	Place          string
	Started        string // angelegt: Person, Zeit
	Closed         string // gebucht oder abgebrochen: Person, Zeit („–“ = nicht bekannt)
	Booked         bool   // gebucht (auch: später storniert)
	Reversed       string // storniert: Person, Zeit ("" = nicht storniert)
	Reason         string // Grund des Abbruchs bzw. Stornos
	CanReverse     bool
	Cancel         workAct
	Confirm        stocktakeConfirm
	View           stocktakeView
	Book           workAct
	CanMovements   bool
	Message, Error string
	Proof          stocktakeProofData // Unterlagen (stocktake_docs.go)
}

// stocktakeSummary: eine offene Inventur in der Übersicht.
type stocktakeSummary struct {
	ID, Number, Place  string
	Started            string
	Counted, Total     int
}

// StocktakeListData: Übersicht der Inventuren.
type StocktakeListData struct {
	BaseData
	Open           []stocktakeSummary
	Places         []partnerOption // Orte, an denen samt allen Unterorten gezählt werden darf
	Place          string
	Message, Error string
}

// stocktakeNoPlace: neutral – ein fremder Ort klingt wie ein fehlender.
const stocktakeNoPlace = "Den Lagerort gibt es nicht, oder dort oder an einem Unterort fehlt das Recht zum Buchen."

// stocktakeTime: Zeitformat der Inventurseiten.
const stocktakeTime = "02.01.2006 15:04"

// stocktakeAccessOK: gibt es die Inventur für diese Person (Recht zum Buchen irgendwo, kein
// Terminal)? false = Antwort 403 geschrieben.
func (h *Handler) stocktakeAccessOK(w http.ResponseWriter, r *http.Request) bool {
	lang := h.requestLang(r)
	if getUser(r).IsSystemUser {
		http.Error(w, tr(lang, "Eine Inventur gibt es am Terminal nicht."), http.StatusForbidden)
		return false
	}
	if !h.hasPerm(r, "inventory.book") {
		http.Error(w, tr(lang, "Keine Berechtigung für die Inventur."), http.StatusForbidden)
		return false
	}
	return true
}

// stocktakeBlocked: aktive Lagerorte, an denen oder unter denen sc einen aktiven Ort nicht sieht –
// eine Inventur umfasst alle Unterorte, also kann man sie dort nicht anlegen.
func stocktakeBlocked(nodes []stockNode, sc stockScope) map[string]bool {
	byID := make(map[string]stockNode, len(nodes))
	for _, n := range nodes {
		byID[n.ID] = n
	}
	out := map[string]bool{}
	for _, n := range nodes {
		if !n.Active || sc.Sees(deptOne(n.DeptEff), deptListHas) {
			continue
		}
		for id := n.ID; id != "" && !out[id] && byID[id].Active; id = byID[id].ParentID {
			out[id] = true
		}
	}
	return out
}

// stocktakePlaces: Lagerorte für „Neue Inventur“ mit Pfad.
func (h *Handler) stocktakePlaces(r *http.Request) ([]partnerOption, error) {
	sc, err := h.stockScopeFor(r, "inventory.book")
	if err != nil {
		return nil, err
	}
	nodes, err := h.stockNodes(r.Context())
	if err != nil {
		return nil, err
	}
	blocked := stocktakeBlocked(nodes, sc)
	list, _, _, err := h.loadStockPaths(r.Context(), sc)
	if err != nil {
		return nil, err
	}
	var out []partnerOption
	for _, p := range list {
		if !blocked[p.Value] {
			out = append(out, p)
		}
	}
	sort.SliceStable(out, func(a, b int) bool { return naturalLess(out[a].Label, out[b].Label) })
	return out, nil
}

// stocktakeHiddenName: neutrale Bezeichnung statt des Namens eines Orts, den sc nicht sieht ("" =
// der Name darf stehen). Gilt für die Seiten und für die Schnittstelle (InventoryStocktakeNames).
func stocktakeHiddenName(lang, id string, sc stockScope, paths map[string]string, foreign map[string]bool) string {
	switch {
	case sc.All || paths[id] != "":
		return ""
	case foreign[id]:
		return tr(lang, "Lagerort einer anderen Abteilung")
	}
	return tr(lang, "Lagerort nicht mehr aktiv")
}

// stocktakePlaceName: Bereich einer Inventur („von – bis“) ohne Namen fremder Orte.
func stocktakePlaceName(lang string, s *inventory.StocktakeSession, sc stockScope, paths map[string]string, foreign map[string]bool) string {
	name := func(id, plain string) string {
		if hidden := stocktakeHiddenName(lang, id, sc, paths, foreign); hidden != "" {
			return hidden
		}
		if paths[id] != "" {
			return paths[id]
		}
		return plain // nicht mehr aktiver Ort
	}
	from := name(s.FromNodeID, s.FromName)
	if s.FromNodeID == s.ToNodeID {
		return from
	}
	return from + " – " + name(s.ToNodeID, s.ToName)
}

// InventoryStocktakeNames: Orte der Inventuren an der Schnittstelle (main.go, inventory.Handler.StocktakeNames) –
// die Person sieht dieselben Namen wie auf der Seite.
func (h *Handler) InventoryStocktakeNames(r *http.Request, sessions []*inventory.StocktakeSession) error {
	req, code, msg := h.stockAPIReq(r)
	if code != 0 {
		return inventory.StocktakeDenied(code, msg)
	}
	sc, err := h.stockScopeFor(req, "inventory.book")
	if err != nil {
		return err
	}
	_, paths, foreign := h.stockVisiblePaths(req.Context(), sc)
	lang := h.requestLang(req)
	for _, s := range sessions {
		if hidden := stocktakeHiddenName(lang, s.FromNodeID, sc, paths, foreign); hidden != "" {
			s.FromName = hidden
		}
		if hidden := stocktakeHiddenName(lang, s.ToNodeID, sc, paths, foreign); hidden != "" {
			s.ToName = hidden
		}
	}
	return nil
}

// InventoryStocktakeItems: Teile einer Zählliste, die die Person nicht sehen darf, neutral und ohne
// Nummer (Seite und Schnittstelle: main.go, inventory.Handler.StocktakeItems). Zählen darf sie die
// Zeile trotzdem – das Recht gilt für den Lagerort.
//
// Ein Teil gilt dort, wo es liegt (stock_scope.go): An einem Ort mit Abteilung steht es beim Namen –
// wer die Inventur sieht, hat dort das Recht –, auch wenn der Bestand inzwischen 0 ist. Offen sind nur
// Orte ohne Abteilung: Dort entscheiden die Abteilungen des Teils (Anlage, andere Orte).
func (h *Handler) InventoryStocktakeItems(r *http.Request, items []*inventory.StocktakeItem) error {
	req, code, msg := h.stockAPIReq(r)
	if code != 0 {
		return inventory.StocktakeDenied(code, msg)
	}
	sc, err := h.stockScopeFor(req)
	if err != nil || sc.All {
		return err
	}
	var parts, nodes []string
	for _, it := range items {
		if it.PartID != nil {
			parts, nodes = append(parts, *it.PartID), append(nodes, it.StorageNodeID)
		}
	}
	rows, err := h.db.Query(req.Context(), `WITH `+stockPartDeptCTE+` SELECT x.id::text, x.node::text
		FROM unnest($2::uuid[], $3::uuid[]) AS x(id, node)
		WHERE x.node NOT IN (SELECT storage_node_id FROM storage_department) AND NOT `+stockPartVisibleSQL("x", 1),
		sc.Arg(), parts, nodes)
	if err != nil {
		return err
	}
	defer rows.Close()
	hidden := map[inventory.PartAtNode]bool{}
	for rows.Next() {
		var p inventory.PartAtNode
		if err := rows.Scan(&p.PartID, &p.NodeID); err != nil {
			return err
		}
		hidden[p] = true
	}
	if err := rows.Err(); err != nil {
		return err
	}
	neutral := tr(h.requestLang(req), "Ersatzteil einer anderen Abteilung")
	for _, it := range items {
		if it.PartID != nil && hidden[inventory.PartAtNode{PartID: *it.PartID, NodeID: it.StorageNodeID}] {
			it.PartName, it.PartNumber, it.PartHidden = neutral, "", true
		}
	}
	return nil
}

// stocktakePeople: Namen der Personen in einer Abfrage.
func (h *Handler) stocktakePeople(ctx context.Context, ids []string) (map[string]string, error) {
	out := map[string]string{}
	rows, err := h.db.Query(ctx, `SELECT id::text, TRIM(first_name || ' ' || last_name) FROM users WHERE id = ANY($1::uuid[])`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		out[id] = name
	}
	return out, rows.Err()
}

// stocktakeByAt: „Anna Muster, 03.12.2026 14:05“ – was davon bekannt ist.
func stocktakeByAt(people map[string]string, id *string, at *time.Time, layout string) string {
	var p []string
	if id != nil && people[*id] != "" {
		p = append(p, people[*id])
	}
	if at != nil {
		p = append(p, at.In(workLocation).Format(layout))
	}
	return strings.Join(p, ", ")
}

// StocktakeListPage: GET /inventory/stocktake
func (h *Handler) StocktakeListPage(w http.ResponseWriter, r *http.Request) {
	if !h.stocktakeAccessOK(w, r) {
		return
	}
	q := r.URL.Query()
	d := StocktakeListData{BaseData: h.baseData(r, "inventory-stocktake", "Inventur", "Material"), Message: q.Get("msg"), Error: q.Get("err")}
	var err error
	if d.Open, err = h.openStocktakes(r); err == nil {
		d.Places, err = h.stocktakePlaces(r)
	}
	if err != nil {
		componentLog("lager").Error().Err(err).Msg("inventuren laden")
		http.Error(w, tr(d.Lang, "Die Inventuren konnten nicht geladen werden. Bitte erneut versuchen."), http.StatusInternalServerError)
		return
	}
	if loc := strings.ToLower(q.Get("loc")); loc != "" {
		for _, p := range d.Places {
			if p.Value == loc {
				d.Place = loc
			}
		}
		if d.Place == "" && d.Error == "" && d.Message == "" {
			d.Error = tr(d.Lang, stocktakeNoPlace)
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	h.render(w, "inventory_stocktake", d)
}

// openStocktakes: die offenen Inventuren, an deren Orten die Person zählen darf.
func (h *Handler) openStocktakes(r *http.Request) ([]stocktakeSummary, error) {
	ctx, lang := r.Context(), h.requestLang(r)
	list, err := h.inv.OpenStocktakesFor(ctx, func(nodes []string) (int, string) { return h.InventoryStocktakeAllowed(r, nodes) })
	if err != nil || len(list) == 0 {
		return nil, err
	}
	sc, err := h.stockScopeFor(r, "inventory.book")
	if err != nil {
		return nil, err
	}
	_, paths, foreign := h.stockVisiblePaths(ctx, sc)
	ids, users := make([]string, len(list)), make([]string, len(list))
	for i, s := range list {
		ids[i], users[i] = s.ID, s.CreatedBy
	}
	people, err := h.stocktakePeople(ctx, users)
	if err != nil {
		return nil, err
	}
	counts := map[string][2]int{}
	rows, err := h.db.Query(ctx, `SELECT session_id::text, COUNT(counted_qty), COUNT(*) FROM inventory_session_items
		WHERE session_id = ANY($1::uuid[]) GROUP BY session_id`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var c [2]int
		if err := rows.Scan(&id, &c[0], &c[1]); err != nil {
			return nil, err
		}
		counts[id] = c
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]stocktakeSummary, len(list))
	for i, s := range list {
		out[i] = stocktakeSummary{ID: s.ID, Number: s.Number, Place: stocktakePlaceName(lang, s, sc, paths, foreign),
			Started: stocktakeByAt(people, &s.CreatedBy, &s.CreatedAt, stocktakeTime), Counted: counts[s.ID][0], Total: counts[s.ID][1]}
	}
	return out, nil
}

// StocktakeCreateWeb: POST /inventory/stocktake – Inventur über einen Lagerort samt Unterorten.
func (h *Handler) StocktakeCreateWeb(w http.ResponseWriter, r *http.Request) {
	if !h.stocktakeAccessOK(w, r) {
		return
	}
	ctx, lang := r.Context(), h.requestLang(r)
	loc := strings.ToLower(strings.TrimSpace(r.FormValue("loc")))
	fail := func(msg string) {
		v := url.Values{"err": {msg}}
		if isUUIDString(loc) {
			v.Set("loc", loc)
		}
		http.Redirect(w, r, "/inventory/stocktake?"+v.Encode(), http.StatusSeeOther)
	}
	if loc == "" {
		fail(tr(lang, "Bitte einen Lagerort wählen."))
		return
	}
	places, err := h.stocktakePlaces(r)
	if err != nil {
		fail(h.stocktakeCreateText(r, err))
		return
	}
	offered := false
	for _, p := range places {
		offered = offered || p.Value == loc
	}
	if !offered {
		fail(tr(lang, stocktakeNoPlace))
		return
	}
	s, _, err := h.inv.CreateStocktake(ctx, &inventory.CreateStocktakeInput{FromNodeID: loc, ToNodeID: loc}, getUser(r).ID, func(nodes []string) error {
		return inventory.StocktakeDenied(h.InventoryStocktakeAllowed(r, nodes))
	})
	if err != nil {
		fail(h.stocktakeCreateText(r, err))
		return
	}
	componentLog("lager").Info().Str("inventur", s.ID).Str("von", getUser(r).ID).Msg("inventur angelegt")
	http.Redirect(w, r, "/inventory/stocktake/"+s.ID, http.StatusSeeOther)
}

// stocktakeCreateText: Meldung zu einem Fehler beim Anlegen. Fachlich sind nur Ablehnungen des Kerns
// (StocktakeError) und Sperren der Datenbank (triggerError); alles andere steht nur im Protokoll.
func (h *Handler) stocktakeCreateText(r *http.Request, err error) string {
	var se *inventory.StocktakeError
	if errors.As(err, &se) {
		return h.stocktakeText(r, se.Msg)
	}
	if t := triggerError(err); t != err {
		return upperFirst(t.Error())
	}
	componentLog("lager").Error().Err(err).Msg("inventur anlegen")
	return tr(h.requestLang(r), "Die Inventur konnte nicht angelegt werden. Bitte erneut versuchen.")
}

// stocktakeLoaded: eine Inventur, die die Person sehen darf.
type stocktakeLoaded struct {
	Session *inventory.StocktakeSession
	Items   []*inventory.StocktakeItem
	Band    stocktakeBand
	Place   string
	View    stocktakeView
	People  map[string]string
	Confirm stocktakeConfirm
}

func (s *stocktakeLoaded) open() bool { return s.Session.Status == inventory.StocktakeOpen }

// loadStocktake: Inventur mit Zeilen, Rechten und Anzeige. Die Zahl der Abfragen hängt nicht von
// der Zahl der Zeilen ab. Unbekannte und fremde Inventuren sind beide ein StocktakeError 404.
func (h *Handler) loadStocktake(r *http.Request, id string) (*stocktakeLoaded, error) {
	ctx, lang := r.Context(), h.requestLang(r)
	notFound := inventory.StocktakeDenied(http.StatusNotFound, "inventur nicht gefunden")
	if !isUUIDString(id) {
		return nil, notFound
	}
	d := &stocktakeLoaded{}
	var err error
	if d.Items, err = h.inv.GetStocktakeItems(ctx, id); err != nil {
		return nil, err
	}
	if len(d.Items) == 0 {
		return nil, notFound
	}
	rights, err := h.stocktakeRightsFor(r, d.Items)
	if err != nil {
		return nil, err
	}
	if !rights.See {
		return nil, notFound
	}
	if d.Session, err = h.inv.GetStocktakeSession(ctx, id); errors.Is(err, pgx.ErrNoRows) {
		return nil, notFound
	} else if err != nil {
		return nil, err
	}
	switch d.Session.Status {
	case inventory.StocktakeOpen:
		d.Band.Count, d.Band.Book = workAct{OK: rights.Count}, workAct{OK: rights.Book}
		if !rights.Book {
			d.Band.Book.Why = h.stocktakeText(r, rights.BookWhy)
		}
		if err := h.stocktakeOpenState(r, d); err != nil {
			return nil, err
		}
	case inventory.StocktakeBooked:
		d.Band.Count.Why = tr(lang, "Die Inventur ist schon gebucht.")
		d.Band.Book, d.Band.Cancel = d.Band.Count, d.Band.Count
	case inventory.StocktakeReversed:
		d.Band.Count.Why = tr(lang, "Die Inventur wurde storniert.")
		d.Band.Book, d.Band.Cancel = d.Band.Count, d.Band.Count
	default:
		d.Band.Count.Why = tr(lang, "Die Inventur wurde abgebrochen.")
		d.Band.Book, d.Band.Cancel = d.Band.Count, d.Band.Count
	}
	return d, h.stocktakeDetails(r, d)
}

// stocktakeOpenState: darf die Person abbrechen, und wie steht es um die Bestätigungen.
func (h *Handler) stocktakeOpenState(r *http.Request, d *stocktakeLoaded) error {
	lang, me := h.requestLang(r), strings.ToLower(getUser(r).ID)
	info := inventory.StocktakeCancelInfo{CreatedBy: d.Session.CreatedBy}
	nodes := make([]string, len(d.Items))
	for i, it := range d.Items {
		nodes[i] = it.StorageNodeID
		info.Counted = info.Counted || it.CountedQty != nil
	}
	switch code, msg := h.InventoryStocktakeCancelAllowed(r, nodes, info); code {
	case 0:
		d.Band.Cancel.OK = true
	case http.StatusForbidden:
		d.Band.Cancel.Why = h.stocktakeText(r, msg)
	default:
		return inventory.StocktakeDenied(code, msg)
	}
	counters, err := h.inv.StocktakeCounters(r.Context(), d.Session.ID)
	if err != nil || len(counters) == 0 {
		return err
	}
	done := 0
	var missing []string
	for _, c := range counters {
		if c.Confirmed {
			done++
			continue
		}
		missing = append(missing, c.Name)
		d.Confirm.Mine = d.Confirm.Mine || c.UserID == me
	}
	d.Confirm.Text = tr(lang, "Bestätigt: %d von %d Zählenden", done, len(counters))
	if len(missing) > 0 {
		d.Confirm.Text += " · " + tr(lang, "Unterschrift fehlt: %s", strings.Join(missing, ", "))
	}
	return nil
}

// stocktakeDetails: Pfade, Personen und Teiledaten dazu, daraus die Anzeige.
func (h *Handler) stocktakeDetails(r *http.Request, d *stocktakeLoaded) error {
	ctx, lang := r.Context(), h.requestLang(r)
	if err := h.InventoryStocktakeItems(r, d.Items); err != nil {
		return err
	}
	sc, err := h.stockScopeFor(r, "inventory.book")
	if err != nil {
		return err
	}
	_, paths, foreign := h.stockVisiblePaths(ctx, sc)
	d.Place = stocktakePlaceName(lang, d.Session, sc, paths, foreign)
	users, parts := []string{d.Session.CreatedBy}, []string{}
	for _, id := range []*string{d.Session.BookedBy, d.Session.CancelledBy, d.Session.ReversedBy} {
		if id != nil {
			users = append(users, *id)
		}
	}
	for _, it := range d.Items {
		if it.CountedBy != nil {
			users = append(users, *it.CountedBy)
		}
		if it.PartID != nil {
			parts = append(parts, *it.PartID)
		}
	}
	if d.People, err = h.stocktakePeople(ctx, users); err != nil {
		return err
	}
	info := map[string][2]string{}
	rows, err := h.db.Query(ctx, `SELECT id::text, COALESCE(unit, ''), COALESCE(ean, '') FROM spare_parts WHERE id = ANY($1::uuid[])`, parts)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var x [2]string
		if err := rows.Scan(&id, &x[0], &x[1]); err != nil {
			return err
		}
		info[id] = x
	}
	if err := rows.Err(); err != nil {
		return err
	}
	d.View = buildStocktakeView(lang, d.open(), d.Items, paths, info, d.People)
	return nil
}

// buildStocktakeView: Zeilen nach Lagerort gruppiert („Fach 2“ vor „Fach 10“), darin nach
// Teilenummer. info: Einheit und EAN je Teil.
func buildStocktakeView(lang string, open bool, items []*inventory.StocktakeItem, paths map[string]string, info map[string][2]string, people map[string]string) stocktakeView {
	v := stocktakeView{Lang: lang, Open: open, Total: len(items)}
	at := map[string]int{}
	for _, it := range items {
		g, ok := at[it.StorageNodeID]
		if !ok {
			path := paths[it.StorageNodeID]
			if path == "" { // nicht mehr aktiv; wer hier zählen darf, darf den Namen sehen
				path = it.StorageName
			}
			g = len(v.Groups)
			at[it.StorageNodeID] = g
			v.Groups = append(v.Groups, stocktakeGroup{Node: it.StorageNodeID, Path: path})
		}
		row := stocktakeRow{ID: it.ID, Number: it.PartNumber, Name: it.PartName, Expected: formatQty(it.ExpectedQty)}
		if it.PartID != nil {
			row.Part, row.Unit, row.EAN = *it.PartID, info[*it.PartID][0], info[*it.PartID][1]
			if it.PartHidden {
				row.EAN = ""
			}
		}
		if it.ReservedQty > 0 { // nur an offenen Inventuren
			row.Reserved = formatQty(it.ReservedQty)
		}
		if it.CountedQty != nil {
			v.Counted++
			row.Counted = formatQty(*it.CountedQty)
			row.Diff, row.DiffClass = stocktakeDiff(*it.CountedQty, it.ExpectedQty)
			row.NoPart = it.PartID == nil && *it.CountedQty != 0
			if it.PartID != nil && row.DiffClass != "ok" {
				v.Diffs++
			}
			if by := stocktakeByAt(people, it.CountedBy, it.CountedAt, "02.01. 15:04"); by != "" {
				row.Meta = tr(lang, "gezählt: %s", by)
			}
		}
		v.Groups[g].Rows = append(v.Groups[g].Rows, row)
	}
	sort.SliceStable(v.Groups, func(a, b int) bool { return naturalLess(v.Groups[a].Path, v.Groups[b].Path) })
	for _, g := range v.Groups {
		sort.SliceStable(g.Rows, func(a, b int) bool { return naturalLess(g.Rows[a].Number, g.Rows[b].Number) })
	}
	return v
}

// stocktakeDiff: Ist minus Soll auf drei Stellen mit Vorzeichen und Farbe (pdh-stocktake.js rechnet
// beim Tippen genauso).
func stocktakeDiff(counted, expected float64) (text, class string) {
	switch d := math.Round((counted-expected)*1000) / 1000; {
	case d > 0:
		return "+" + formatQty(d), "warn"
	case d < 0:
		return "−" + formatQty(-d), "err"
	default:
		return "0", "ok"
	}
}

// stocktakeText: Text der Schnittstelle (klein geschrieben, deutsch) für die Seite.
func (h *Handler) stocktakeText(r *http.Request, msg string) string {
	lang := h.requestLang(r)
	switch msg {
	case stocktakeNoCorrect:
		return permWhy(lang, h.workPermLabels(r)("inventory.correct"), false, nil)
	case stocktakeNoCancel:
		return permWhy(lang, h.workPermLabels(r)("inventory.correct"), false, nil)
	case stocktakeNoReverse:
		return permWhy(lang, h.workPermLabels(r)("inventory.admin"), false, nil)
	case stocktakeNoPerm:
		return permWhy(lang, h.workPermLabels(r)("inventory.book"), false, nil)
	case stocktakeNoBook:
		return tr(lang, "Für einen Lagerort dieser Inventur fehlt das Recht zum Buchen.")
	}
	return upperFirst(msg)
}

// StocktakePage: GET /inventory/stocktake/{id}
func (h *Handler) StocktakePage(w http.ResponseWriter, r *http.Request) {
	if !h.stocktakeAccessOK(w, r) {
		return
	}
	id, q := strings.ToLower(chi.URLParam(r, "id")), r.URL.Query()
	if q.Get("zeilen") == "1" {
		d, err := h.stocktakeState(r, id, "")
		if err != nil {
			h.stocktakeFail(w, r, id, nil, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		completionJSON(w, http.StatusOK, d)
		return
	}
	s, err := h.loadStocktake(r, id)
	if err != nil {
		lang := h.requestLang(r)
		var se *inventory.StocktakeError
		if errors.As(err, &se) && se.Status == http.StatusNotFound {
			http.Error(w, tr(lang, "Die Inventur gibt es nicht, oder dir fehlt das Recht dafür."), http.StatusNotFound)
			return
		}
		componentLog("lager").Error().Err(err).Str("inventur", id).Msg("inventur laden")
		http.Error(w, tr(lang, "Die Inventur konnte nicht geladen werden. Bitte erneut versuchen."), http.StatusInternalServerError)
		return
	}
	status := s.Session.Status
	d := StocktakePageData{BaseData: h.baseData(r, "inventory-stocktake", "Inventur", "Material"), ID: id, Number: s.Session.Number, Place: s.Place,
		Started: stocktakeByAt(s.People, &s.Session.CreatedBy, &s.Session.CreatedAt, stocktakeTime),
		Booked:  status == inventory.StocktakeBooked || status == inventory.StocktakeReversed,
		View:    s.View, Book: s.Band.Book, Cancel: s.Band.Cancel, Confirm: s.Confirm,
		CanMovements: h.hasPerm(r, "inventory.view"), Message: q.Get("msg"), Error: q.Get("err")}
	if !s.open() {
		by, at := s.Session.BookedBy, s.Session.BookedAt
		if status == inventory.StocktakeCancelled {
			by, at, d.Reason = s.Session.CancelledBy, s.Session.CancelledAt, s.Session.CancelReason
		}
		if d.Closed = stocktakeByAt(s.People, by, at, stocktakeTime); d.Closed == "" {
			d.Closed = "–" // vor 0.82.103 abgebrochen: Person und Zeit fehlen
		}
	}
	switch status {
	case inventory.StocktakeReversed:
		d.Reversed, d.Reason = stocktakeByAt(s.People, s.Session.ReversedBy, s.Session.ReversedAt, stocktakeTime), s.Session.ReversedReason
	case inventory.StocktakeBooked:
		nodes := make([]string, len(s.Items))
		for i, it := range s.Items {
			nodes[i] = it.StorageNodeID
		}
		code, _ := h.InventoryStocktakeReverseAllowed(r, nodes)
		d.CanReverse = code == 0
	}
	if d.Proof, err = h.stocktakeProof(r, id, s.open(), s.Items); err != nil {
		componentLog("lager").Error().Err(err).Str("inventur", id).Msg("unterlagen der inventur laden")
	}
	s.Band.ID = id
	d.Stocktake = &s.Band
	if d.NewFrame {
		d.Ribbon = ribbonFor(&d.BaseData) // baseData kennt den Stand der Inventur noch nicht
	}
	w.Header().Set("Cache-Control", "no-store")
	h.render(w, "inventory_stocktake_count", d)
}

// stocktakeState: Antwort an die offene Zählliste – alle Zeilen neu, die Gruppe „Aktion“ des
// Menübands und ob gebucht werden darf (hängt an den Differenzen). row: gerade ergänzte Zeile.
// Geschlossen: ErrStocktakeClosed.
func (h *Handler) stocktakeState(r *http.Request, id, row string) (map[string]any, error) {
	s, err := h.loadStocktake(r, id)
	if err != nil {
		return nil, err
	}
	if !s.open() {
		return nil, inventory.ErrStocktakeClosed
	}
	list, err := h.fragment("st-list", s.View)
	if err != nil {
		return nil, err
	}
	b := BaseData{Lang: s.View.Lang, Stocktake: &s.Band}
	band, err := h.fragment("st-band", stocktakeBandData{Lang: b.Lang, Group: stocktakeActs(&b).Band[0]})
	if err != nil {
		return nil, err
	}
	return map[string]any{"html": list, "band": band, "book": s.Band.Book.OK, "why": s.Band.Book.Why, "row": row,
		"cancel": s.Band.Cancel.OK, "cancelWhy": s.Band.Cancel.Why, "confirm": s.Confirm.Text, "confirmMine": s.Confirm.Mine}, nil
}

// stocktakeSaved: Antwort, nachdem Zählen oder Ergänzen gespeichert ist – immer 200, sonst hielte die
// Seite Gespeichertes für verloren. Ist die Inventur inzwischen zu oder lässt sich die Liste nicht
// laden, steht statt der Zeilen saved und ein Hinweis darin (pdh-stocktake.js, take).
func (h *Handler) stocktakeSaved(w http.ResponseWriter, r *http.Request, id, row string) {
	d, err := h.stocktakeState(r, id, row)
	if err != nil {
		lang, closed := h.requestLang(r), errors.Is(err, inventory.ErrStocktakeClosed)
		note := tr(lang, "Gespeichert. Die Zählliste ließ sich aber nicht auffrischen – bitte „Zählliste neu laden“.")
		if closed {
			note = tr(lang, "Gespeichert. Die Inventur wurde inzwischen gebucht oder abgebrochen – „Stand ansehen“ zeigt, wie sie ausging.")
		} else {
			componentLog("lager").Error().Err(err).Str("inventur", id).Msg("zählliste nach dem speichern laden")
		}
		d = map[string]any{"saved": true, "closed": closed, "note": note, "row": row}
	}
	w.Header().Set("Cache-Control", "no-store")
	completionJSON(w, http.StatusOK, d)
}

// stocktakeBandData: Gruppe „Aktion“ zum Austauschen im Menüband (Vorlage „st-band“).
type stocktakeBandData struct {
	Lang  string
	Group ribbonGroup
}

func (d stocktakeBandData) Language() string { return d.Lang }

// fragment: benannter Baustein als Text (wie renderFragment, aber mit Fehler statt Meldung im Text).
func (h *Handler) fragment(name string, data any) (string, error) {
	t, err := h.tmpl.Clone()
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	if err := bindLang(t, langOf(data)).ExecuteTemplate(&buf, name, data); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// stocktakeFail: Fehler als JSON. ids: Kennungen der gesendeten Zeilen – ein Fehler an einer Zeile
// nennt Lagerort und Teil. reload: die Zählliste ist veraltet; closed: die Inventur ist zu.
func (h *Handler) stocktakeFail(w http.ResponseWriter, r *http.Request, sid string, ids []string, err error) {
	lang := h.requestLang(r)
	code, msg, row := http.StatusInternalServerError, tr(lang, "Die Inventur ist gerade nicht erreichbar. Bitte erneut versuchen."), ""
	var re *inventory.StocktakeRowError
	if errors.As(err, &re) {
		err = re.Err
		if re.Row >= 1 && re.Row <= len(ids) {
			row = ids[re.Row-1]
		}
	}
	var se *inventory.StocktakeError
	changed, closed := errors.Is(err, inventory.ErrStocktakeChanged), errors.Is(err, inventory.ErrStocktakeClosed)
	switch {
	case closed:
		code, msg = http.StatusConflict, tr(lang, "Die Inventur ist nicht mehr offen – sie wurde schon gebucht oder abgebrochen.")
	case changed:
		code, msg = http.StatusConflict, tr(lang, "Diese Zeile hat inzwischen jemand geändert. Gespeichert wurde nichts, deine Eingaben stehen noch da. Bitte die Zählliste neu laden.")
	case errors.As(err, &se):
		code, msg = se.Status, h.stocktakeText(r, se.Msg)
	default:
		if t := triggerError(err); t != err { // Sperre in der Datenbank, z. B. ein archiviertes Teil
			code, msg = http.StatusConflict, upperFirst(t.Error())
		} else {
			componentLog("lager").Error().Err(err).Str("inventur", sid).Msg("inventur")
		}
	}
	if label, now := h.stocktakeRowLabel(r, sid, row); label != "" {
		if changed && now != "" { // was dort jetzt steht und von wem
			msg = tr(lang, "Hier steht inzwischen %s. Gespeichert wurde nichts, deine Eingaben stehen noch da. Bitte die Zählliste neu laden und entscheiden.", now)
		}
		msg = label + ": " + msg
	}
	var unconfirmed *inventory.StocktakeUnconfirmedError
	completionJSON(w, code, map[string]any{"error": msg, "row": row, "reload": changed, "closed": closed, "unconfirmed": errors.As(err, &unconfirmed)})
}

// stocktakeRowLabel: „Regal 1 › Fach 2 · 6205 Rillenkugellager“ für Fehlertexte ("" = ohne Zeile).
// now: was dort gezählt ist, „3,5 (gezählt: Anna Muster, 03.12. 14:05)“ ("" = noch nichts).
func (h *Handler) stocktakeRowLabel(r *http.Request, sid, row string) (label, now string) {
	if row == "" {
		return "", ""
	}
	s, err := h.loadStocktake(r, sid)
	if err != nil {
		return "", ""
	}
	for _, g := range s.View.Groups {
		for _, x := range g.Rows {
			if x.ID != row {
				continue
			}
			if x.Counted != "" {
				now = x.Counted + " (" + x.Meta + ")"
			}
			if x.Part == "" {
				return g.Path + " · " + tr(s.View.Lang, "kein Teil"), now
			}
			return g.Path + " · " + strings.TrimSpace(x.Number+" "+x.Name), now
		}
	}
	return "", ""
}

// stocktakeWrite: Kennung und Lagerorte einer Inventur, an der die Person zählen darf. ok = false:
// Antwort geschrieben.
func (h *Handler) stocktakeWrite(w http.ResponseWriter, r *http.Request) (id string, nodes []string, ok bool) {
	if !h.stocktakeAccessOK(w, r) {
		return "", nil, false
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4<<20)
	id = strings.ToLower(chi.URLParam(r, "id"))
	nodes, err := h.inv.StocktakeSessionNodes(r.Context(), id)
	if err == nil && len(nodes) == 0 {
		err = inventory.StocktakeDenied(http.StatusNotFound, "inventur nicht gefunden")
	}
	if err == nil {
		err = inventory.StocktakeDenied(h.InventoryStocktakeAllowed(r, nodes))
	}
	if err != nil {
		h.stocktakeFail(w, r, id, nil, err)
		return "", nil, false
	}
	return id, nodes, true
}

// stocktakeCount: eine geänderte Zeile der Seite. Seen und SeenQty: Teil und gezählte Menge, die die
// Seite dort zeigt ("" = keins bzw. noch nicht gezählt); Part: zugeordnetes Teil ("" = keine Änderung);
// Mengen mit Komma oder Punkt.
type stocktakeCount struct {
	ID      string `json:"id"`
	Seen    string `json:"seen"`
	SeenQty string `json:"seen_qty"`
	Part    string `json:"part"`
	Qty     string `json:"qty"`
}

// StocktakeCountsWeb: POST /inventory/stocktake/{id}/counts – alle gesendeten Zeilen oder keine.
func (h *Handler) StocktakeCountsWeb(w http.ResponseWriter, r *http.Request) {
	id, _, ok := h.stocktakeWrite(w, r)
	if !ok {
		return
	}
	var in struct {
		Items []stocktakeCount `json:"items"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		h.stocktakeFail(w, r, id, nil, inventory.StocktakeDenied(http.StatusBadRequest, "ungültige eingabe"))
		return
	}
	ids := make([]string, len(in.Items))
	items := make([]inventory.CountItemInput, len(in.Items))
	var parts []string
	var partRow []int // Zeile (ab 1) je Teil in parts
	for i := range in.Items {
		ids[i] = strings.ToLower(in.Items[i].ID)
	}
	fail := func(row int, err error) {
		h.stocktakeFail(w, r, id, ids, &inventory.StocktakeRowError{Row: row, Err: err})
	}
	for i := range in.Items {
		it := &in.Items[i]
		qty, err := parseQty(it.Qty)
		if err != nil || !(qty >= 0) { // auch „NaN“
			fail(i+1, inventory.StocktakeDenied(http.StatusBadRequest, tr(h.requestLang(r), "Bitte eine gültige Menge eingeben")))
			return
		}
		qty = math.Round(qty*1000) / 1000
		items[i] = inventory.CountItemInput{ItemID: it.ID, SeenPartID: &it.Seen, SeenCountedQty: &it.SeenQty, CountedQty: &qty}
		if it.Part != "" {
			items[i].PartID = &it.Part
			parts, partRow = append(parts, it.Part), append(partRow, i+1)
		}
	}
	if len(parts) > 0 {
		if bad, code, msg := h.InventoryStocktakePartsAllowed(r, parts); bad >= 0 {
			fail(partRow[bad], inventory.StocktakeDenied(code, msg))
			return
		} else if code != 0 {
			h.stocktakeFail(w, r, id, nil, inventory.StocktakeDenied(code, msg))
			return
		}
	}
	if err := h.inv.SubmitCounts(r.Context(), id, &inventory.SubmitCountsInput{Items: items, Source: inventory.CountSourcePage}, getUser(r).ID); err != nil {
		h.stocktakeFail(w, r, id, ids, err)
		return
	}
	h.stocktakeSaved(w, r, id, "")
}

// StocktakeItemsWeb: POST /inventory/stocktake/{id}/items – Teil an einem Ort der Inventur ergänzen.
func (h *Handler) StocktakeItemsWeb(w http.ResponseWriter, r *http.Request) {
	id, _, ok := h.stocktakeWrite(w, r)
	if !ok {
		return
	}
	var in struct {
		Node string `json:"node"`
		Part string `json:"part"`
	}
	err := json.NewDecoder(r.Body).Decode(&in)
	if err != nil {
		err = inventory.StocktakeDenied(http.StatusBadRequest, "ungültige eingabe")
	} else {
		_, code, msg := h.InventoryStocktakePartsAllowed(r, []string{in.Part})
		err = inventory.StocktakeDenied(code, msg)
	}
	var added *inventory.StocktakeItem
	if err == nil {
		added, err = h.inv.AddStocktakeItem(r.Context(), id, in.Node, in.Part, getUser(r).ID)
	}
	if err != nil {
		h.stocktakeFail(w, r, id, nil, err)
		return
	}
	h.stocktakeSaved(w, r, id, added.ID)
}

// StocktakeBooked: Folgen einer gebuchten Inventur, auch über die Schnittstelle (main.go) –
// Kanban-Karten je Teil mit Differenz nach dem neuen Bestand abgleichen wie „Material buchen“.
func (h *Handler) StocktakeBooked(ctx context.Context, pairs []inventory.PartAtNode) {
	ctx = context.WithoutCancel(ctx)
	seen := map[string]bool{}
	for _, p := range pairs {
		if !seen[p.PartID] {
			seen[p.PartID] = true
			h.kanbanSync(ctx, p.PartID)
		}
	}
}

// StocktakeBookWeb: POST /inventory/stocktake/{id}/book – die Rechte je Differenz prüft der Kern
// in der Buchungstransaktion über InventoryStocktakeBookAllowed.
func (h *Handler) StocktakeBookWeb(w http.ResponseWriter, r *http.Request) {
	id, nodes, ok := h.stocktakeWrite(w, r)
	if !ok {
		return
	}
	reason := stocktakeWebReason(r)
	var booked []inventory.PartAtNode
	if err := h.inv.BookStocktakeChecked(r.Context(), id, getUser(r).ID, func(p []inventory.PartAtNode) error {
		booked = p
		return inventory.StocktakeDenied(h.InventoryStocktakeBookAllowed(r, nodes, p))
	}, inventory.BookStocktakeOpts{WithoutConfirmationReason: reason}); err != nil {
		h.stocktakeFail(w, r, id, nil, h.inv.BookRefusal(r.Context(), id, err, func(items []*inventory.StocktakeItem) error { return h.InventoryStocktakeItems(r, items) }))
		return
	}
	h.StocktakeBooked(r.Context(), booked)
	h.stocktakeDocuments(r.Context(), id)
	lang := h.requestLang(r)
	msg := tr(lang, "Inventur gebucht: %d Korrektur(en).", len(booked))
	if len(booked) == 0 {
		msg = tr(lang, "Inventur gebucht: Alles stimmt, keine Korrektur nötig.")
	}
	if n, err := h.inv.StocktakeWithoutPrice(r.Context(), id); err != nil {
		componentLog("lager").Error().Err(err).Str("inventur", id).Msg("positionen ohne preis zählen")
	} else if n > 0 {
		msg += " " + tr(lang, "%d Position(en) ohne Preis – der Wert der Differenzen ist unvollständig.", n)
	}
	componentLog("lager").Info().Str("inventur", id).Int("korrekturen", len(booked)).Str("von", getUser(r).ID).Msg("inventur gebucht")
	completionJSON(w, http.StatusOK, map[string]any{"url": "/inventory/stocktake/" + id + "?" + url.Values{"msg": {msg}}.Encode()})
}

// stocktakeWebReason: Feld „reason“ der Seite ("" = keins).
func stocktakeWebReason(r *http.Request) string {
	var in struct {
		Reason string `json:"reason"`
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil {
		return ""
	}
	return in.Reason
}

// StocktakeConfirmWeb: POST /inventory/stocktake/{id}/confirm – die eigene Zählung bestätigen.
func (h *Handler) StocktakeConfirmWeb(w http.ResponseWriter, r *http.Request) {
	id, _, ok := h.stocktakeWrite(w, r)
	if !ok {
		return
	}
	if err := h.inv.ConfirmStocktake(r.Context(), id, getUser(r).ID); err != nil {
		h.stocktakeFail(w, r, id, nil, err)
		return
	}
	h.stocktakeSaved(w, r, id, "")
}

// StocktakeReverseWeb: POST /inventory/stocktake/{id}/reverse – die gebuchte Inventur als Ganzes
// stornieren (Formular der Seite). negativ=1: auch ins Minus.
func (h *Handler) StocktakeReverseWeb(w http.ResponseWriter, r *http.Request) {
	id, nodes, ok := h.stocktakeWrite(w, r)
	if !ok {
		return
	}
	if code, msg := h.InventoryStocktakeReverseAllowed(r, nodes); code != 0 {
		http.Error(w, h.stocktakeText(r, msg), code)
		return
	}
	lang := h.requestLang(r)
	moves, err := h.inv.ReverseStocktake(r.Context(), id, getUser(r).ID, r.FormValue("reason"),
		inventory.ReverseStocktakeOpts{AllowNegative: r.FormValue("negativ") == "1"})
	v := url.Values{}
	if err != nil {
		var se *inventory.StocktakeError
		var neg *inventory.NegativeStockError
		switch {
		case errors.As(err, &neg):
			v.Set("err", tr(lang, "Ein Bestand würde dadurch %s. Zum Stornieren bitte den Haken „auch ins Minus“ setzen.", formatQty(neg.Would)))
		case errors.As(err, &se):
			v.Set("err", h.stocktakeText(r, se.Msg))
		case triggerError(err) != err:
			v.Set("err", upperFirst(triggerError(err).Error()))
		default:
			componentLog("lager").Error().Err(err).Str("inventur", id).Msg("inventur stornieren")
			v.Set("err", tr(lang, "Die Inventur konnte nicht storniert werden. Bitte erneut versuchen."))
		}
	} else {
		pairs := make([]inventory.PartAtNode, len(moves))
		for i, m := range moves {
			pairs[i] = inventory.PartAtNode{PartID: m.PartID, NodeID: m.StorageNodeID}
		}
		h.StocktakeBooked(r.Context(), pairs)
		h.stocktakeDocuments(r.Context(), id)
		componentLog("lager").Info().Str("inventur", id).Int("buchungen", len(moves)).Str("von", getUser(r).ID).Msg("inventur storniert")
		v.Set("msg", tr(lang, "Inventur storniert: %d Gegenbuchung(en).", len(moves)))
	}
	http.Redirect(w, r, "/inventory/stocktake/"+id+"?"+v.Encode(), http.StatusSeeOther)
}

// StocktakeCancelWeb: POST /inventory/stocktake/{id}/cancel
func (h *Handler) StocktakeCancelWeb(w http.ResponseWriter, r *http.Request) {
	id, nodes, ok := h.stocktakeWrite(w, r)
	if !ok {
		return
	}
	if err := h.inv.CancelStocktake(r.Context(), id, getUser(r).ID, stocktakeWebReason(r), func(info inventory.StocktakeCancelInfo) error {
		return inventory.StocktakeDenied(h.InventoryStocktakeCancelAllowed(r, nodes, info))
	}); err != nil {
		h.stocktakeFail(w, r, id, nil, err)
		return
	}
	h.stocktakeDocuments(r.Context(), id)
	componentLog("lager").Info().Str("inventur", id).Str("von", getUser(r).ID).Msg("inventur abgebrochen")
	msg := tr(h.requestLang(r), "Inventur abgebrochen. Es wurde nichts gebucht, die Lagerorte sind wieder frei.")
	completionJSON(w, http.StatusOK, map[string]any{"url": "/inventory/stocktake?" + url.Values{"msg": {msg}}.Encode()})
}

// stocktakeActs: Menüband der Inventur (pageActions); ohne Stand (b.Stocktake) die Übersicht.
func stocktakeActs(b *BaseData) pageActs {
	l := func(s string) string { return tr(b.Lang, s) }
	var a pageActs
	var log []ribbonItem
	if s := b.Stocktake; s == nil {
		neu := ribbonItem{Key: "st-new", Label: l("Neue Inventur"), Icon: "ti-plus", Action: "show", Arg: "st-new", Primary: true}
		a.Band = []ribbonGroup{{Label: l("Aktion"), Items: []ribbonItem{neu}}}
		a.Start = []ribbonItem{neu}
	} else {
		gate := func(it ribbonItem, x workAct) ribbonItem { return stockGate(b.Lang, it, x) }
		save := gate(ribbonItem{Key: "st-save", Label: l("Speichern"), Icon: "ti-device-floppy", Action: "st-save", Primary: true, Tip: l("Gezählte Mengen speichern")}, s.Count)
		a.Band = []ribbonGroup{
			{Label: l("Aktion"), Items: []ribbonItem{save,
				gate(ribbonItem{Key: "st-book", Label: l("Buchen"), Icon: "ti-check", Action: "st-book", Tip: l("Differenzen buchen und die Inventur abschließen")}, s.Book),
				gate(ribbonItem{Key: "st-cancel", Label: l("Abbrechen"), Icon: "ti-x", Action: "st-cancel", Tip: l("Inventur abbrechen, ohne zu buchen (mit Nachfrage)")}, s.Cancel)}},
			{Label: l("Zählen"), Items: []ribbonItem{
				gate(ribbonItem{Key: "st-scan", Label: l("Scannen"), Icon: "ti-scan", Action: "st-scan", Tip: l("Code mit dem Scanner lesen")}, s.Count)}},
		}
		base := "/inventory/stocktake/" + s.ID
		a.Band = append(a.Band, ribbonGroup{Label: l("Drucken"), Items: []ribbonItem{
			{Key: "st-countlist", Label: l("Zählliste drucken"), Icon: "ti-printer", Href: base + "/countlist", Blank: true},
			{Key: "st-protocol", Label: l("Protokoll ansehen"), Icon: "ti-file-text", Href: base + "/protocol", Blank: true}}})
		a.Start = []ribbonItem{save}
		log = []ribbonItem{{Key: "st-all", Label: l("Alle Inventuren"), Icon: "ti-list-check", Href: "/inventory/stocktake"}}
	}
	if b.navCan != nil && b.navCan("inventory.view") {
		log = append(log, ribbonItem{Key: "st-moves", Label: l("Lagerbewegungen"), Icon: "ti-history", Href: "/inventory/movements?art=inventory"})
	}
	if len(log) > 0 {
		a.Band = append(a.Band, ribbonGroup{Label: l("Verlauf"), Items: log})
	}
	return a
}
