package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"pdh/internal/modules/inventory"
)

// Betriebsmittelausgabe im Kiosk-Stil (0.82.141, Entwurf 2026-12-09-bm-kiosk): drei Schritte mit großen
// Kacheln – 1 Was (Ausgabe, Rückgabe, Reservierung), 2 Artikel (häufig genutzte oben, Suche, Korb),
// 3 Person und Buchen. Der Zustand (Art, Ausgabestelle, Korb, Person, Ziel) steht in der Adresse und in
// versteckten Feldern – ohne Skript arbeitet die Seite mit Formularen (GET bis Schritt 3, POST beim
// Buchen); pdh-bm.js macht daraus nur Zählen, Filtern und Zurückspringen. Die Kartennummer steht nie in
// der Adresse (POST /bm/person). Gebucht wird über denselben Kern wie bisher (inventory.BMBook, BMReserve).
//
//	POST /bm/reserve                Reservierung anlegen (bm.order an der Ausgabestelle)
//	POST /bm/reservation/cancel     Reservierung stornieren (die Person selbst oder bm.approve am Ort)
//	POST /bm/settings               Tage bis zum Verfall (bm.admin überall)

const (
	bmReserveDaysKey     = "bm.reserve_days"
	bmReserveDaysDefault = 7
	bmFreqDays           = 90
	bmTopCount           = 8
)

var bmModes = map[string]string{"ausgabe": "Ausgabe", "rueckgabe": "Rückgabe", "reservierung": "Reservierung", "bestellung": "Bestellung"}

// bmKTile: eine Artikel-Kachel (Ausgabe, Reservierung) oder ein Rückgabe-Posten.
type bmKTile struct {
	Key, ID, Number, Name, Unit, QtyText, Price, Image, Place, Value string // Key: Feldname der Menge
	Qty                                                              float64
	Freq                                                             int
	Out, Returnable                                                  bool
	// Places: Orte unter der Ausgabestelle mit Bestand (nur bei mehr als einem Ort); Auto: Rückgabe mit
	// Wahl „automatisch“ (Ort der letzten Ausgabe).
	Places []bmKPlace
	Auto   bool
	// DueText: nächstes Rückgabedatum (Rückgabe)
	DueText string
}

// bmKPlace: ein Unterort (Regal, Fach, Platz) mit Bestand zur Auswahl.
type bmKPlace struct {
	ID, Label, Qty string
	Sel            bool
}

// bmKLine: Zeile der Zusammenfassung in Schritt 3.
type bmKLine struct{ Name, Qty, Unit, Place string }

type bmKHidden struct{ Name, Value string }

type bmKRes struct {
	ID, Person, Part, Qty, Unit, Pickup, Stelle string
	Mine, CanCancel, Open, Checked              bool // Checked: Abholung vorher angekreuzt (nach einem Fehler), sonst nie vorab
}

type bmKPerson struct{ Name, Href string }

// bmKDue: Rückgabedatum je Rückgabeartikel im Korb (vorbelegt mit heute + Leihdauer).
type bmKDue struct{ Name, Part, Value string }

// bmKiosk: Daten der Kiosk-Ansicht (BMData.K).
type bmKiosk struct {
	Step, Mode, ModeLabel        string
	CanIssue, CanOrder           bool // an der gewählten Ausgabestelle
	CanStock                     bool // Terminal-Lager mit Bezugslager: beim Zentrallager bestellen
	Orders                       []bmOrderRow
	ShowPrice                    bool
	Top, All                     []bmKTile
	Held                         []bmKTile
	Search                       string
	Hidden                       []bmKHidden // Korb und Auswahl, die in diesem Schritt kein eigenes Feld haben
	Lines                        []bmKLine
	Count                        int
	PickReservations             []bmKRes // Schritt 3 Ausgabe: offene Reservierungen der Person
	OpenReservations             []bmKRes // Schritt 1: offene Reservierungen der Ausgabestelle
	PersonLinks                  []bmKPerson
	CostID, CostName             string
	CostFromInfra                bool
	TargetChecked, NoCost        bool
	Anlage, Kst                  string
	Pickup, PickupMin, PickupMax string
	ExpireDays                   int
	BackHref, Done               string
	Carry                        []bmKHidden
	Basket                       map[string]string
	Sel                          map[string]string // gewählte Unterorte „n_<Teil>“ → Lagerort
	Dues                         []bmKDue          // Schritt 3 Ausgabe
	DueHidden                    []bmKHidden       // eingegebene Daten in den anderen Formularen des Schritts
	DueMin, DueMax               string
}

// bmDues liest die Rückgabedaten „due_<Teil>“ aus Adresse oder Formular (leer = ohne Datum).
func bmDues(v url.Values) map[string]string {
	out := map[string]string{}
	for k, vs := range v {
		if len(vs) == 0 || len(k) != 40 || !strings.HasPrefix(k, "due_") || !isUUIDString(k[4:]) {
			continue
		}
		x := strings.TrimSpace(vs[0])
		if x != "" {
			if _, err := time.Parse("2006-01-02", x); err != nil {
				continue
			}
		}
		out[strings.ToLower(k)] = x
	}
	return out
}

// bmPlaceSel liest die gewählten Unterorte „n_<Teil>“ (Wert: Kennung des Lagerorts) aus Adresse oder Formular.
func bmPlaceSel(v url.Values) map[string]string {
	out := map[string]string{}
	for k, vs := range v {
		if len(vs) == 0 || len(k) != 38 || !strings.HasPrefix(k, "n_") {
			continue
		}
		x := strings.ToLower(strings.TrimSpace(vs[0]))
		if isUUIDString(k[2:]) && isUUIDString(x) {
			out[strings.ToLower(k)] = x
		}
	}
	return out
}

func bmKioskPerm(mode string) string {
	if mode == "reservierung" || mode == "bestellung" {
		return "bm.order"
	}
	return "bm.issue"
}

// bmBasket liest den Korb aus Adresse oder Formular: „q_<Teil>“ (Ausgabe, Reservierung) und
// „r_<Teil>|<Kostenstelle>|<Anlage>“ (Rückgabe), nur gültige positive Mengen.
func bmBasket(v url.Values) map[string]string {
	out := map[string]string{}
	for k, vs := range v {
		if len(vs) == 0 || (!strings.HasPrefix(k, "q_") && !strings.HasPrefix(k, "r_")) {
			continue
		}
		s := strings.TrimSpace(vs[0])
		if f, err := parseQty(s); err != nil || !(f > 0) || len(k) > 120 {
			continue
		}
		out[strings.ToLower(k)] = s
	}
	return out
}

// bmKioskURL baut die Adresse eines Schritts mit dem Zustand aus v.
func bmKioskURL(v url.Values, set map[string]string) string {
	o := url.Values{"tab": {"start"}}
	for _, k := range []string{"mode", "stelle", "person", "kst", "anlage", "abholung", "s", "ziel"} {
		if x := strings.TrimSpace(v.Get(k)); x != "" {
			o.Set(k, x)
		}
	}
	for k, x := range bmBasket(v) {
		o.Set(k, x)
	}
	for k, x := range bmPlaceSel(v) {
		o.Set(k, x)
	}
	for k, x := range bmDues(v) {
		o.Set(k, x)
	}
	for k, x := range set {
		if x == "" {
			o.Del(k)
		} else {
			o.Set(k, x)
		}
	}
	return "/bm?" + o.Encode()
}

func (h *Handler) bmReserveDays(ctx context.Context) int {
	n, err := strconv.Atoi(strings.TrimSpace(h.appSetting(ctx, bmReserveDaysKey, "")))
	if err != nil || n < 1 || n > 90 {
		return bmReserveDaysDefault
	}
	return n
}

func bmImageOK(s string) string {
	if strings.HasPrefix(s, "/") && !strings.HasPrefix(s, "//") || strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "http://") {
		return s
	}
	return ""
}

// bmKioskLoad lädt die Kiosk-Ansicht (Reiter „start“).
func (h *Handler) bmKioskLoad(r *http.Request, d *BMData, canIssue, canOrder bool, fail func(string, error)) {
	ctx, q := r.Context(), r.URL.Query()
	// Karteninhaber am Terminal: der Empfänger steht fest (d.Person kommt aus bm.go)
	k := &bmKiosk{ShowPrice: h.hasPerm(r, "bm.approve") || h.hasPerm(r, "bm.admin")}
	d.K = k
	d.Stellen, d.Stelle, d.StelleLabel = nil, "", ""
	var pathI, pathO map[string]string
	var stI, stO []partnerOption
	var err error
	if canIssue {
		if stI, pathI, err = h.bmStellenFor(r, "bm.issue"); err != nil {
			fail("ausgabestellen laden", err)
		}
	}
	if canOrder {
		if stO, pathO, err = h.bmStellenFor(r, "bm.order"); err != nil {
			fail("ausgabestellen laden", err)
		}
	}
	seen := map[string]bool{}
	paths := map[string]string{}
	for _, l := range [][]partnerOption{stI, stO} {
		for _, o := range l {
			if !seen[o.Value] {
				seen[o.Value] = true
				d.Stellen = append(d.Stellen, o)
				paths[o.Value] = o.Label
			}
		}
	}
	sort.Slice(d.Stellen, func(i, j int) bool { return d.Stellen[i].Label < d.Stellen[j].Label })
	if s := strings.ToLower(q.Get("stelle")); paths[s] != "" {
		d.Stelle, d.StelleLabel = s, paths[s]
	} else if len(d.Stellen) == 1 {
		d.Stelle, d.StelleLabel = d.Stellen[0].Value, d.Stellen[0].Label
	}
	k.CanIssue, k.CanOrder = pathI[d.Stelle] != "" && d.Stelle != "", pathO[d.Stelle] != "" && d.Stelle != ""
	k.CanStock = k.CanOrder && h.bmHasSource(ctx, d.Stelle)
	k.Mode = q.Get("mode")
	switch {
	case bmModes[k.Mode] == "", d.Stelle == "":
		k.Mode = ""
	case k.Mode == "reservierung" && !k.CanOrder, k.Mode == "bestellung" && !k.CanStock,
		(k.Mode == "ausgabe" || k.Mode == "rueckgabe") && !k.CanIssue:
		k.Mode = ""
	}
	k.ModeLabel = bmModes[k.Mode]
	if k.Mode != "" { // Unterorte ohne Recht zählen nicht (Bestand, Ortswahl, Buchung)
		if err := h.bmScope(r, d.Stelle, bmKioskPerm(k.Mode)); err != nil {
			fail("ortsrechte der ausgabestelle", err)
			k.Mode, k.ModeLabel = "", "" // ohne geprüfte Ortsrechte keine Buchungsansicht
		}
		ctx = r.Context()
	}
	k.Step = "1"
	switch q.Get("step") {
	case "2", "3", "done":
		if k.Mode != "" || q.Get("step") == "done" {
			k.Step = q.Get("step")
		}
	}
	basket := bmBasket(q)
	k.Basket, k.Sel = basket, bmPlaceSel(q)
	k.Search = truncateRunes(strings.TrimSpace(q.Get("s")), 60)
	k.ExpireDays = h.bmReserveDays(ctx)
	k.BackHref = bmKioskURL(q, map[string]string{"step": "", "mode": "", "s": ""})
	if d.Stelle == "" {
		k.BackHref = "/bm?tab=start"
	}
	for _, key := range []string{"person", "kst", "anlage", "abholung", "ziel"} { // Auswahl, die Schritt 2 unverändert weiterreicht
		if v := strings.TrimSpace(q.Get(key)); v != "" {
			k.Carry = append(k.Carry, bmKHidden{key, v})
		}
	}
	switch k.Step {
	case "1":
		h.bmKioskStep1(r, d, k, fail)
	case "2":
		k.BackHref = bmKioskURL(q, map[string]string{"step": "", "mode": "", "s": "", "person": ""})
		h.bmKioskStep2(r, d, k, fail)
	case "3":
		k.BackHref = bmKioskURL(q, map[string]string{"step": "2", "s": ""})
		h.bmKioskStep3(r, d, k, fail)
	case "done":
		k.BackHref = "/bm?tab=start&stelle=" + url.QueryEscape(d.Stelle)
		k.Done = d.Message
	}
}

// bmKioskStep1: Kacheln „Was möchtest du tun?“ und offene Reservierungen der Ausgabestelle.
func (h *Handler) bmKioskStep1(r *http.Request, d *BMData, k *bmKiosk, fail func(string, error)) {
	if d.Stelle == "" {
		return
	}
	actor, _ := h.bmActor(r)
	orders, err := h.bmOrders(r, "", false)
	if err != nil {
		fail("bestellungen laden", err)
	}
	for _, o := range orders {
		if o.Target == d.Stelle {
			k.Orders = append(k.Orders, o)
		}
	}
	approve := h.hasPermRec(r, "bm.approve", "storage", d.Stelle)
	// Reservierungen mit Namen sehen nur Berechtigte (Ausgabe oder Freigabe an der Stelle), sonst nur die eigenen
	seeAll := approve || h.hasPermRec(r, "bm.issue", "storage", d.Stelle)
	rows, err := h.db.Query(r.Context(), `SELECT b.id::text, b.person_id::text, TRIM(u.first_name || ' ' || u.last_name), sp.part_number || ' · ' || sp.name,
			b.qty::float8, COALESCE(sp.unit, ''), b.pickup_on
		FROM bm_reservations b JOIN spare_parts sp ON sp.id = b.part_id JOIN users u ON u.id = b.person_id
		WHERE b.status = 'open' AND b.storage_node_id = $1::uuid AND ($2::bool OR b.person_id = NULLIF($3, '')::uuid OR b.created_by = NULLIF($3, '')::uuid)
		ORDER BY b.pickup_on, u.last_name LIMIT 200`, d.Stelle, seeAll, actor)
	if err != nil {
		fail("reservierungen laden", err)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var x bmKRes
		var pid string
		var qty float64
		var on time.Time
		if err := rows.Scan(&x.ID, &pid, &x.Person, &x.Part, &qty, &x.Unit, &on); err != nil {
			fail("reservierungen lesen", err)
			return
		}
		x.Qty, x.Pickup, x.Mine, x.Open = formatQty(qty), on.Format("02.01.2006"), pid == actor, true
		x.CanCancel = x.Mine || approve
		k.OpenReservations = append(k.OpenReservations, x)
	}
}

// bmKioskStep2: Artikel-Kacheln (Ausgabe, Reservierung) oder Rückgabe-Posten der Person.
func (h *Handler) bmKioskStep2(r *http.Request, d *BMData, k *bmKiosk, fail func(string, error)) {
	ctx := r.Context()
	if k.Mode == "bestellung" {
		h.bmKioskOrderTiles(r, d, k, fail)
		return
	}
	if k.Mode == "rueckgabe" {
		bmPersonLinks(d, k, r.URL.Query()) // Namenssuche: Treffer zum Auswählen
		if d.Person != "" {
			held, err := h.bmReturnRows(r, d.Person, d.Stelle)
			if err != nil {
				fail("offene ausgaben", err)
			}
			for _, x := range held {
				key := "r_" + x.PartID + "|" + x.CostCenterID + "|" + x.InfraID
				k.Held = append(k.Held, bmKTile{Key: key, ID: x.PartID, Number: x.Number, Name: x.Name, Unit: x.Unit, QtyText: x.Qty, Qty: x.QtyNum, DueText: h.bmNextDue(ctx, d.Person, d.Stelle, x.PartID, x.CostCenterID, x.InfraID),
					Place: x.Place, Value: k.Basket[strings.ToLower(key)]})
			}
			var tiles []*bmKTile
			for i := range k.Held {
				tiles = append(tiles, &k.Held[i])
			}
			placed := h.bmKioskPlaces(ctx, d.Stelle, tiles, true, k.Sel, fail)
			for key, v := range k.Sel {
				if !placed[key] {
					k.Hidden = append(k.Hidden, bmKHidden{key, v})
				}
			}
		}
		return
	}
	args := []any{d.Stelle}
	cond := ""
	if k.Search != "" {
		args = append(args, "%"+escapeLike(k.Search)+"%")
		cond = ` AND (sp.part_number ILIKE $2 OR sp.name ILIKE $2)`
	}
	// Bestand der Ausgabestelle = Lagerort samt allen Unterorten (Regal, Fach, Platz)
	rows, err := h.db.Query(ctx, inventory.BMSubtree(ctx)+`
		SELECT id, part_number, name, unit, price, qty, returnable, descr, freq FROM (
		SELECT sp.id::text AS id, sp.part_number, sp.name, COALESCE(sp.unit, '') AS unit, sp.price::float8 AS price,
			COALESCE((SELECT SUM(s.qty) FROM spare_part_stock s WHERE s.part_id = sp.id AND s.storage_node_id IN (SELECT id FROM sub)), 0)::float8 AS qty,
			sp.returnable, COALESCE(sp.description, '') AS descr,
			(SELECT COUNT(*) FROM bm_issues_valid b WHERE b.part_id = sp.id AND b.storage_node_id = $1::uuid AND b.kind = 'issue'
			    AND b.created_at >= NOW() - interval '`+strconv.Itoa(bmFreqDays)+` days') AS freq
		FROM spare_parts sp
		WHERE sp.active AND (EXISTS (SELECT 1 FROM spare_part_stock s WHERE s.part_id = sp.id AND s.storage_node_id IN (SELECT id FROM sub))
			OR EXISTS (SELECT 1 FROM bm_issues_valid b WHERE b.part_id = sp.id AND b.storage_node_id = $1::uuid))`+cond+`) t
		ORDER BY freq DESC, (qty > 0) DESC, name LIMIT 300`, args...)
	if err != nil {
		fail("artikel laden", err)
		return
	}
	defer rows.Close()
	shown := map[string]bool{}
	for rows.Next() {
		var t bmKTile
		var price float64
		var desc string
		if err := rows.Scan(&t.ID, &t.Number, &t.Name, &t.Unit, &price, &t.Qty, &t.Returnable, &desc, &t.Freq); err != nil {
			fail("artikel lesen", err)
			return
		}
		_, img := splitPartImage(desc)
		t.Image, t.Key, t.Price = bmImageOK(img), "q_"+t.ID, formatMoney(price)
		t.QtyText, t.Out = formatQty(t.Qty), !(t.Qty > 0)
		t.Value = k.Basket[t.Key]
		shown[t.Key] = true
		if t.Freq > 0 && !t.Out && len(k.Top) < bmTopCount && k.Search == "" {
			k.Top = append(k.Top, t)
		} else {
			k.All = append(k.All, t)
		}
	}
	rows.Close()
	var tiles []*bmKTile
	for i := range k.Top {
		tiles = append(tiles, &k.Top[i])
	}
	for i := range k.All {
		tiles = append(tiles, &k.All[i])
	}
	placed := h.bmKioskPlaces(ctx, d.Stelle, tiles, false, k.Sel, fail)
	// Korb-Posten, die der Suchfilter nicht zeigt, bleiben als versteckte Felder erhalten
	for key, v := range k.Basket {
		if strings.HasPrefix(key, "q_") && !shown[key] {
			k.Hidden = append(k.Hidden, bmKHidden{key, v})
		}
	}
	for key, v := range bmDues(r.URL.Query()) { // Rückgabedaten aus Schritt 3 bleiben erhalten
		k.Hidden = append(k.Hidden, bmKHidden{key, v})
	}
	for key, v := range k.Sel { // gewählte Orte von Artikeln, deren Auswahl hier nicht erscheint
		if !placed[key] {
			k.Hidden = append(k.Hidden, bmKHidden{key, v})
		}
	}
	sort.Slice(k.Hidden, func(i, j int) bool { return k.Hidden[i].Name < k.Hidden[j].Name })
}

// bmKioskPlaces füllt bei Artikeln mit Bestand an mehreren Orten unter der Ausgabestelle die Ortsauswahl.
// Ausgabe und Reservierung: der Ort mit dem meisten Bestand ist vorgewählt (oder die frühere Wahl sel);
// Rückgabe (auto): „automatisch“ = Ort der letzten Ausgabe. Gibt zurück, für welche Felder „n_<Teil>“ eine Auswahl erscheint.
func (h *Handler) bmKioskPlaces(ctx context.Context, point string, tiles []*bmKTile, auto bool, sel map[string]string, fail func(string, error)) map[string]bool {
	placed := map[string]bool{}
	if len(tiles) == 0 || point == "" {
		return placed
	}
	ids := make([]string, 0, len(tiles))
	for _, t := range tiles {
		ids = append(ids, t.ID)
	}
	nrows, err := h.db.Query(ctx, inventory.BMSubtree(ctx)+` SELECT id::text, COALESCE(parent_id::text, ''), name::text FROM storage_nodes WHERE id IN (SELECT id FROM sub)`, point)
	if err != nil {
		fail("lagerorte laden", err)
		return placed
	}
	parent, name := map[string]string{}, map[string]string{}
	for nrows.Next() {
		var id, p, n string
		if nrows.Scan(&id, &p, &n) == nil {
			parent[id], name[id] = p, n
		}
	}
	nrows.Close()
	label := func(id string) string {
		var parts []string
		for i := 0; id != "" && id != point && i < 50; i++ {
			parts = append([]string{name[id]}, parts...)
			id = parent[id]
		}
		if len(parts) == 0 {
			return name[point]
		}
		return strings.Join(parts, " › ")
	}
	srows, err := h.db.Query(ctx, inventory.BMSubtree(ctx)+` SELECT s.part_id::text, s.storage_node_id::text, s.qty::float8 FROM spare_part_stock s
		WHERE s.part_id = ANY($2::uuid[]) AND s.storage_node_id IN (SELECT id FROM sub) AND s.qty > 0 ORDER BY s.qty DESC, s.storage_node_id`, point, ids)
	if err != nil {
		fail("bestand der orte laden", err)
		return placed
	}
	byPart := map[string][]bmKPlace{}
	for srows.Next() {
		var pid, nid string
		var q float64
		if srows.Scan(&pid, &nid, &q) == nil {
			byPart[pid] = append(byPart[pid], bmKPlace{ID: nid, Label: label(nid), Qty: formatQty(q)})
		}
	}
	srows.Close()
	for _, t := range tiles {
		pl := byPart[t.ID]
		key := "n_" + t.ID
		if len(pl) < 2 || placed[key] {
			continue
		}
		for i := range pl {
			if sel[key] == pl[i].ID {
				pl[i].Sel = true
			}
		}
		t.Places, t.Auto = pl, auto
		placed[key] = true
	}
	return placed
}

// bmKioskStep3: Zusammenfassung, Person, Ziel (Kostenstelle aus der Anlage) und Buchen.
func (h *Handler) bmKioskStep3(r *http.Request, d *BMData, k *bmKiosk, fail func(string, error)) {
	ctx, q := r.Context(), r.URL.Query()
	for key, v := range k.Basket {
		k.Hidden = append(k.Hidden, bmKHidden{key, v})
	}
	for key, v := range k.Sel {
		k.Hidden = append(k.Hidden, bmKHidden{key, v})
	}
	sort.Slice(k.Hidden, func(i, j int) bool { return k.Hidden[i].Name < k.Hidden[j].Name })
	k.Count = len(k.Basket)
	// Zusammenfassung mit Namen
	var ids []string
	for key := range k.Basket {
		id := key[2:]
		if i := strings.Index(id, "|"); i >= 0 {
			id = id[:i]
		}
		if isUUIDString(id) {
			ids = append(ids, id)
		}
	}
	names := map[string][3]string{}
	if len(ids) > 0 {
		if rows, err := h.db.Query(ctx, `SELECT id::text, part_number || ' · ' || name, COALESCE(unit, '') FROM spare_parts WHERE id = ANY($1::uuid[])`, ids); err == nil {
			for rows.Next() {
				var id, n, u string
				if rows.Scan(&id, &n, &u) == nil {
					names[id] = [3]string{n, u}
				}
			}
			rows.Close()
		}
	}
	keys := make([]string, 0, len(k.Basket))
	for key := range k.Basket {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		id := key[2:]
		if i := strings.Index(id, "|"); i >= 0 {
			id = id[:i]
		}
		k.Lines = append(k.Lines, bmKLine{Name: names[id][0], Qty: k.Basket[key], Unit: names[id][1]})
	}
	if k.Mode == "rueckgabe" && d.Person != "" {
		if held, err := h.bmReturnRows(r, d.Person, d.Stelle); err == nil {
			place := map[string]string{}
			for _, x := range held {
				place["r_"+x.PartID+"|"+x.CostCenterID+"|"+x.InfraID] = x.Place
			}
			for i, key := range keys {
				if i < len(k.Lines) {
					k.Lines[i].Place = place[key]
				}
			}
		}
	}
	// Ziel (Ausgabe): Anlage → Kostenstelle der Anlage (oder der übergeordneten), sonst von Hand
	if k.Mode == "ausgabe" {
		d.CostCenters = h.bmCostCenters(ctx)
		d.Anlagen = h.bmAnlagen(r)
		k.Anlage, k.Kst = strings.ToLower(q.Get("anlage")), strings.ToLower(q.Get("kst"))
		k.TargetChecked = q.Get("ziel") != "" || q.Get("err") != ""
		fromLast := false
		if d.Person != "" && q.Get("ziel") == "" && k.Anlage == "" && k.Kst == "" { // letzte Wahl dieser Person
			fromLast = true
			_ = h.db.QueryRow(ctx, `SELECT COALESCE(cost_center_id::text, ''), COALESCE(infrastructure_id::text, '') FROM bm_issues_valid
				WHERE person_id = $1::uuid AND kind = 'issue' ORDER BY created_at DESC LIMIT 1`, d.Person).Scan(&k.Kst, &k.Anlage)
		}
		if isUUIDString(k.Anlage) { // nur eine Anlage, die die Person sehen darf (Adresse oder letzte Ausgabe)
			seen := false
			for _, a := range d.Anlagen {
				if a.Value == k.Anlage {
					seen = true
					break
				}
			}
			if !seen {
				k.Anlage = ""
				if fromLast { // die Kostenstelle gehörte zu dieser Anlage: auch sie nicht vorbelegen
					k.Kst = ""
				}
			}
		}
		if isUUIDString(k.Anlage) {
			if cc, err := h.inv.InfraCostCenter(ctx, k.Anlage); err != nil {
				fail("kostenstelle der anlage", err)
			} else if cc != "" {
				k.CostID, k.CostFromInfra = cc, true
			}
		}
		if k.CostID == "" && isUUIDString(k.Kst) {
			k.CostID = k.Kst
		}
		if k.CostID != "" {
			for _, c := range d.CostCenters {
				if c.Value == k.CostID {
					k.CostName = c.Label
				}
			}
		} else if !isUUIDString(k.Anlage) { // eine Anlage ohne Kostenstelle genügt (Handwahl bleibt möglich)
			k.NoCost = true
		}
		if d.Person != "" {
			h.bmKioskPickList(r, d, k, fail)
		}
		h.bmKioskDues(r, d, k, ids, fail)
	}
	if k.Mode == "reservierung" {
		today := listToday()
		k.PickupMin, k.PickupMax = today.Format("2006-01-02"), today.AddDate(0, 0, 90).Format("2006-01-02")
		k.Pickup = q.Get("abholung")
		if t, err := time.Parse("2006-01-02", k.Pickup); err != nil || t.Before(today) || t.After(today.AddDate(0, 0, 90)) {
			k.Pickup = today.AddDate(0, 0, 1).Format("2006-01-02")
		}
	}
	bmPersonLinks(d, k, q)
}

// bmKioskDues: je Rückgabeartikel im Korb oder unter den Reservierungen ein Datumsfeld.
func (h *Handler) bmKioskDues(r *http.Request, d *BMData, k *bmKiosk, ids []string, fail func(string, error)) {
	q := r.URL.Query()
	entered := bmDues(q)
	for key, v := range entered {
		k.DueHidden = append(k.DueHidden, bmKHidden{key, v})
	}
	sort.Slice(k.DueHidden, func(i, j int) bool { return k.DueHidden[i].Name < k.DueHidden[j].Name })
	today := listToday()
	k.DueMin, k.DueMax = today.Format("2006-01-02"), today.AddDate(0, 0, inventory.MaxLoanDays).Format("2006-01-02")
	var picks []string
	for _, p := range k.PickReservations {
		picks = append(picks, p.ID)
	}
	rows, err := h.db.Query(r.Context(), `SELECT id::text, part_number || ' · ' || name, COALESCE(loan_days, 0) FROM spare_parts
		WHERE returnable AND (id = ANY($1::uuid[]) OR id IN (SELECT part_id FROM bm_reservations WHERE id = ANY($2::uuid[])))
		ORDER BY name, id`, ids, picks)
	if err != nil {
		fail("rückgabedaten laden", err)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var x bmKDue
		var days int
		if err := rows.Scan(&x.Part, &x.Name, &days); err != nil {
			fail("rückgabedaten lesen", err)
			return
		}
		if v, ok := entered["due_"+x.Part]; ok {
			x.Value = v
		} else if days > 0 {
			x.Value = today.AddDate(0, 0, days).Format("2006-01-02")
		}
		k.Dues = append(k.Dues, x)
	}
}

// bmNextDue: nächstes Rückgabedatum der offenen Leihen einer Rückgabe-Kachel ("" = keines).
func (h *Handler) bmNextDue(ctx context.Context, person, node, part, kst, infra string) string {
	if h.inv == nil {
		return ""
	}
	lots, err := h.inv.BMOpenLoans(ctx, inventory.BMLoanFilter{Nodes: []string{node}, Person: person, Part: part})
	if err != nil {
		componentLog("bm").Warn().Err(err).Msg("rückgabedatum laden")
		return ""
	}
	for _, l := range lots { // nach Datum sortiert
		if l.DueOn != nil && l.CostCenterID == kst && l.InfraID == infra {
			return l.DueOn.Format("02.01.2006")
		}
	}
	return ""
}

// bmPersonLinks: Treffer der Namenssuche mit Adresse (Korb und Auswahl bleiben erhalten); in Schritt 2 der
// Rückgabe und in Schritt 3.
func bmPersonLinks(d *BMData, k *bmKiosk, q url.Values) {
	for _, p := range d.Persons {
		k.PersonLinks = append(k.PersonLinks, bmKPerson{Name: p.Name, Href: bmKioskURL(q, map[string]string{"person": p.ID, "q": ""})})
	}
}

// bmKioskPickList: offene Reservierungen der Person an dieser Ausgabestelle (zum Abholen).
func (h *Handler) bmKioskPickList(r *http.Request, d *BMData, k *bmKiosk, fail func(string, error)) {
	rows, err := h.db.Query(r.Context(), `SELECT b.id::text, sp.part_number || ' · ' || sp.name, b.qty::float8, COALESCE(sp.unit, ''), b.pickup_on
		FROM bm_reservations b JOIN spare_parts sp ON sp.id = b.part_id
		WHERE b.status = 'open' AND b.person_id = $1::uuid AND b.storage_node_id = $2::uuid ORDER BY b.pickup_on, sp.name LIMIT 50`, d.Person, d.Stelle)
	if err != nil {
		fail("reservierungen laden", err)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var x bmKRes
		var qty float64
		var on time.Time
		if err := rows.Scan(&x.ID, &x.Part, &qty, &x.Unit, &on); err != nil {
			fail("reservierungen lesen", err)
			return
		}
		x.Qty, x.Pickup = formatQty(qty), on.Format("02.01.2006")
		x.Checked = r.URL.Query().Get("res_"+x.ID) != ""
		k.PickReservations = append(k.PickReservations, x)
	}
}

// ── Schreibende Wege ──────────────────────────────────────────────────────────────────────────

// bmCarry: Felder, die bei einem Fehler zurück in den Schritt 3 mitgehen (nur im Kiosk, Reiter „start“).
func bmCarry(r *http.Request, keep url.Values) {
	tb := r.FormValue("tab")
	if tb == "ausgabe" || tb == "rueckgabe" { // alte Formulare: Kiosk, Schritt 3
		keep.Set("mode", tb)
	} else if tb != "start" {
		return
	}
	keep.Set("tab", "start")
	keep.Set("step", "3")
	for _, k := range []string{"mode", "person", "kst", "anlage", "abholung"} {
		if v := strings.TrimSpace(r.FormValue(k)); v != "" && !(k == "mode" && keep.Get("mode") != "") {
			keep.Set(k, v)
		}
	}
	keep.Set("ziel", "1")
	for k, v := range bmBasket(r.Form) {
		keep.Set(k, v)
	}
	for k, v := range bmPlaceSel(r.Form) {
		keep.Set(k, v)
	}
	for k, v := range bmDues(r.Form) {
		keep[k] = []string{v}
	}
	for k := range r.Form {
		if strings.HasPrefix(k, "res_") && len(k) == 4+36 {
			keep.Set(k, "1")
		}
	}
}

// bmDoneKeep: nach dem Buchen zurück zur Bestätigungsseite (kein Korb, keine Person).
func bmDoneKeep(keep url.Values) url.Values {
	out := url.Values{"tab": {"start"}, "step": {"done"}}
	if s := keep.Get("stelle"); s != "" {
		out.Set("stelle", s)
	}
	if m := keep.Get("mode"); m != "" {
		out.Set("mode", m)
	}
	return out
}

// bmCostName: Nummer und Name einer Kostenstelle für die Bestätigung.
func (h *Handler) bmCostName(ctx context.Context, id string) string {
	var n string
	if isUUIDString(id) {
		_ = h.db.QueryRow(ctx, `SELECT number || ' · ' || name FROM cost_centers WHERE id = $1::uuid`, id).Scan(&n)
	}
	return n
}

// bmPickItems: gewählte Reservierungen („res_<Kennung>“) der Person an dieser Ausgabestelle als Positionen mit
// Abholung. Eine fremde oder schon geschlossene Reservierung meldet der Buchungskern.
func (h *Handler) bmPickItems(r *http.Request, node, person string) ([]inventory.BMItem, error) {
	var items []inventory.BMItem
	for k := range r.Form {
		if !strings.HasPrefix(k, "res_") || r.FormValue(k) == "" {
			continue
		}
		id := strings.ToLower(k[4:])
		if !isUUIDString(id) {
			return nil, errors.New("Ungültige Reservierung")
		}
		res, err := h.inv.GetBMReservation(r.Context(), id)
		if err != nil {
			return nil, err
		}
		if res == nil || res.Status != "open" || res.NodeID != node || res.PersonID != person {
			return nil, errors.New("Die Reservierung gibt es nicht mehr oder gehört einer anderen Person")
		}
		if res.BookNodeID != node && !h.hasPermRec(r, "bm.issue", "storage", res.BookNodeID) { // Ort der Reservierung: Recht dort nötig
			return nil, errors.New("Für den Lagerort dieser Reservierung fehlt das Recht zum Ausgeben")
		}
		items = append(items, inventory.BMItem{PartID: res.PartID, NodeID: node, Qty: res.Qty, ReservationID: res.ID})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].ReservationID < items[j].ReservationID })
	return items, nil
}

// BMReserveWeb: POST /bm/reserve – Reservierung für eine Person; die Menge wird sofort abgebucht.
func (h *Handler) BMReserveWeb(w http.ResponseWriter, r *http.Request) {
	actor, node, keep, ok := h.bmPrep(w, r, "bm.order")
	if !ok {
		return
	}
	bmCarry(r, keep)
	lang := h.requestLang(r)
	person := strings.ToLower(strings.TrimSpace(r.FormValue("person")))
	if t := h.bmTerminalUID(r); t != "" && actor != t {
		person = actor
	}
	if person != actor && !h.hasPermRec(r, "bm.issue", "storage", node) { // für andere nur mit Ausgaberecht an der Stelle
		person = actor
	}
	if person != actor { // für andere reservieren: am belasteten Unterort gilt dasselbe Recht wie an der Stelle (bm.issue)
		if err := h.bmScope(r, node, "bm.order", "bm.issue"); err != nil {
			http.Error(w, "Die Rechte der Lagerorte konnten nicht geprüft werden. Bitte später erneut versuchen.", http.StatusServiceUnavailable)
			return
		}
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
	today := listToday()
	on, perr := time.Parse("2006-01-02", strings.TrimSpace(r.FormValue("abholung")))
	if perr != nil || on.Before(today) || on.After(today.AddDate(0, 0, 90)) {
		fail(errors.New(tr(lang, "Bitte einen Abholtag in den nächsten 90 Tagen wählen.")))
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
	ids, err := h.inv.BMReserve(r.Context(), items, person, on, actor, pageOnceClaimTx("bm", "/bm", getUser(r).ID, once))
	if err != nil {
		fail(err)
		return
	}
	componentLog("bm").Info().Str("person", person).Int("positionen", len(ids)).Msg("betriebsmittel reserviert")
	bmBack(w, r, keep, tr(lang, "%d Position(en) reserviert, Abholung am %s", len(ids), on.Format("02.01.2006")), nil)
}

// BMReservationCancelWeb: POST /bm/reservation/cancel – die Person selbst (bm.order) oder bm.approve am Ort.
func (h *Handler) BMReservationCancelWeb(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Ungültige Eingabe.", http.StatusBadRequest)
		return
	}
	id := strings.ToLower(strings.TrimSpace(r.FormValue("id")))
	actor, aok := h.bmActor(r)
	if !isUUIDString(id) || !aok {
		http.Error(w, "Keine Berechtigung.", http.StatusForbidden)
		return
	}
	res, err := h.inv.GetBMReservation(r.Context(), id)
	if err != nil {
		bmBack(w, r, url.Values{"tab": {"start"}}, "", err)
		return
	}
	if res == nil {
		http.Error(w, "Die Reservierung gibt es nicht.", http.StatusNotFound)
		return
	}
	// die Person selbst oder wer die Reservierung angelegt hat (bm.order), sonst bm.approve – jeweils auch am Ort der Buchung
	atBook := func(perm string) bool {
		return h.hasPermRec(r, perm, "storage", res.NodeID) && (res.BookNodeID == res.NodeID || h.hasPermRec(r, perm, "storage", res.BookNodeID))
	}
	mine := (res.PersonID == actor || res.CreatedBy == actor) && atBook("bm.order")
	if !mine && (h.bmIsTerminal(r) || !atBook("bm.approve")) {
		http.Error(w, "Keine Berechtigung.", http.StatusForbidden)
		return
	}
	if t := h.bmTerminalUID(r); t != "" && h.bmTerminalNode(r.Context(), t) != res.NodeID {
		http.Error(w, "Dieses Terminal gibt nur aus seinem Terminal-Lager aus.", http.StatusForbidden)
		return
	}
	keep := url.Values{"tab": {"start"}, "stelle": {res.NodeID}}
	ok, err := h.inv.BMCloseReservation(r.Context(), id, "cancelled", actor)
	if err != nil {
		bmBack(w, r, keep, "", err)
		return
	}
	msg := tr(h.requestLang(r), "Reservierung storniert.")
	if !ok {
		msg = tr(h.requestLang(r), "Die Reservierung war schon abgeschlossen.")
	}
	bmBack(w, r, keep, msg, nil)
}

// BMSettingsWeb: POST /bm/settings – Tage bis zum Verfall nicht abgeholter Reservierungen.
func (h *Handler) BMSettingsWeb(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
	if err := r.ParseForm(); err != nil || h.bmIsTerminal(r) || !h.hasPermEverywhere(r, "bm.admin") {
		http.Error(w, "Keine Berechtigung.", http.StatusForbidden)
		return
	}
	keep := url.Values{"tab": {"stellen"}}
	n, err := strconv.Atoi(strings.TrimSpace(r.FormValue("days")))
	if err != nil || n < 1 || n > 90 {
		bmBack(w, r, keep, "", errors.New(tr(h.requestLang(r), "Bitte 1 bis 90 Tage angeben.")))
		return
	}
	if err := h.setAppSetting(r.Context(), bmReserveDaysKey, strconv.Itoa(n)); err != nil {
		bmBack(w, r, keep, "", err)
		return
	}
	bmBack(w, r, keep, tr(h.requestLang(r), "Gespeichert."), nil)
}

// StartBMExpiry: stündlich nicht abgeholte Reservierungen verfallen lassen (Abholtag + Tage < heute) und
// an Leihen erinnern (bm_loan.go).
func (h *Handler) StartBMExpiry(ctx context.Context) {
	if h.db == nil || h.inv == nil {
		return
	}
	go func() {
		timer := time.NewTimer(5 * time.Minute)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				if h.maintSkip("bm-reservierung") {
					timer.Reset(time.Minute)
					continue
				}
				runCtx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
				n, err := h.runBMExpiry(runCtx)
				if err != nil {
					componentLog("bm").Error().Err(err).Msg("reservierungen verfallen lassen")
				} else if n > 0 {
					componentLog("bm").Info().Int("reservierungen", n).Msg("reservierungen verfallen")
				}
				cancel()
				if time.Now().In(workLocation).Hour() >= 6 { // Erinnerungen an Leihen nicht nachts
					noteCtx, done := context.WithTimeout(context.Background(), 2*time.Minute)
					h.runBMLoanNotices(noteCtx)
					done()
				}
				timer.Reset(time.Hour)
			}
		}
	}()
}

// runBMExpiry: ein Lauf; liefert die Zahl der verfallenen Reservierungen.
func (h *Handler) runBMExpiry(ctx context.Context) (int, error) {
	days := h.bmReserveDays(ctx)
	return h.inv.BMExpireReservations(ctx, listToday().AddDate(0, 0, -days))
}

var _ = fmt.Sprintf
