package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"pdh/internal/modules/inventory"
)

// Seite „Umbuchen“ (0.82.103): Teile von einem Lagerort an einen anderen, Seitenaufbau Aktion.
//
//	GET  /inventory/transfer   Seite (Vorbelegung ?teil=…&loc=<von>&nach=<nach>)
//	POST /inventory/transfer   alle Positionen als eine Umbuchung (inventory.Service.Transfer)
//
// Von und Nach gelten für alle Positionen. Recht: inventory.book, je Position an beiden Orten
// (bookAllowedAt); zur Wahl stehen nur Orte, an denen die Person buchen darf. Teilesuche, Scan,
// Positionsliste (pdh-book.js), Terminal-Regeln und Einmal-Kennung sind die von „Material
// buchen“ (material_book.go).

// StockTransferData: Seite „Umbuchen“.
type StockTransferData struct {
	BaseData
	Prefill          []BookPart
	Storages         []partnerOption // Orte, an denen die Person buchen darf
	From, To         string
	CanMovements     bool
	Reference, Notes string
	MaxPositions     int
	Terminal         *bookTerminal
	Once             string
	Restore          bool // nach einer abgelehnten Buchung: Positionen aus dem Browser zurückholen
	Message, Error   string
}

// transferNoPlaces: Lagerorte oder Abteilungen ließen sich nicht laden – das ist kein fehlendes Recht.
const transferNoPlaces = "Die Lagerorte konnten nicht geladen werden. Bitte erneut versuchen."

// transferReference: Referenz auf die 255 Zeichen der Spalte gekürzt (ohne „…“ wie bei
// truncateRunes, das wäre ein Zeichen zu viel).
func transferReference(s string) string {
	if rr := []rune(strings.TrimSpace(s)); len(rr) > 255 {
		return string(rr[:255])
	}
	return strings.TrimSpace(s)
}

// StockTransferPage: GET /inventory/transfer
func (h *Handler) StockTransferPage(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	if !h.hasPerm(r, "inventory.book") {
		http.Error(w, tr(lang, "Keine Berechtigung zum Umbuchen."), http.StatusForbidden)
		return
	}
	term, _, ok := h.bookTerminalFor(r)
	if !ok {
		http.Error(w, tr(lang, "Umbuchen ist an diesem Terminal nicht freigeschaltet."), http.StatusForbidden)
		return
	}
	q := r.URL.Query()
	d := StockTransferData{
		BaseData:     h.baseData(r, "inventory-transfer", "Umbuchen", "Material"),
		CanMovements: h.hasPerm(r, "inventory.view"), MaxPositions: inventory.MaxTransferItems, Terminal: term,
		Once: newBookOnce(), Message: q.Get("msg"), Error: q.Get("err"), Restore: q.Get("err") != "" && q.Get("ok") == "",
		Reference: transferReference(q.Get("reference")), Notes: truncateRunes(q.Get("notes"), 1000),
	}
	places, paths, err := h.transferPlaces(r)
	d.Storages = places
	if err != nil && d.Error == "" {
		d.Error = tr(lang, transferNoPlaces)
	}
	for _, x := range []struct {
		id  string
		dst *string
	}{{q.Get("loc"), &d.From}, {q.Get("nach"), &d.To}} {
		if id := strings.ToLower(x.id); paths[id] != "" {
			*x.dst = id
		} else if id != "" && d.Error == "" {
			d.Error = tr(lang, "Den Lagerort gibt es nicht, oder dort fehlt das Recht zum Buchen.")
		}
	}
	teile := q["teil"]
	if term != nil && term.NeedCard {
		teile = nil // ohne Karte keine Teiledaten (Bestände) – erst die Karte vorhalten
	}
	for _, id := range teile {
		if len(d.Prefill) >= 20 || !isUUIDString(id) {
			continue
		}
		if p, err := h.bookPartByID(r, id, "inventory.book"); err == nil {
			d.Prefill = append(d.Prefill, p)
		} else if msg := transferPartText(lang, err); d.Error == "" {
			d.Error = msg
		}
	}
	h.render(w, "inventory_transfer", d)
}

// transferPartText: Meldung zu einem Teil, das sich nicht vorbelegen ließ. Ein Ladefehler ist kein
// fehlendes Teil und kein fehlendes Recht – er steht im Protokoll.
func transferPartText(lang string, err error) string {
	if errors.Is(err, errBookNoPart) {
		return tr(lang, "Das Ersatzteil gibt es nicht, oder für seine Abteilung fehlt das Recht zum Buchen.")
	}
	componentLog("lager").Error().Err(err).Msg("ersatzteil zum umbuchen")
	return tr(lang, "Das Ersatzteil konnte nicht geladen werden. Bitte die Seite neu laden.")
}

// transferPlaces: Lagerorte, an denen die Person buchen darf, mit Pfad – ohne Namen von Orten
// fremder Abteilungen. Lassen sie sich nicht laden: keine Orte und ein Fehler (schon protokolliert).
func (h *Handler) transferPlaces(r *http.Request) ([]partnerOption, map[string]string, error) {
	sc, err := h.stockScopeFor(r, "inventory.book")
	if err != nil {
		componentLog("lager").Error().Err(err).Msg("abteilungen zum umbuchen")
		return nil, map[string]string{}, err
	}
	list, paths, _, err := h.loadStockPaths(r.Context(), sc)
	if err != nil {
		componentLog("lager").Error().Err(err).Msg("lagerorte zum umbuchen")
		return nil, map[string]string{}, err
	}
	return list, paths, nil
}

// transferParts: welche der Teile sind aktiv und für inventory.book sichtbar (wie die Teilesuche)?
func (h *Handler) transferParts(ctx context.Context, sc stockScope, ids []string) (map[string]bool, error) {
	out := map[string]bool{}
	rows, err := h.db.Query(ctx, `WITH `+stockPartDeptCTE+` SELECT sp.id::text FROM spare_parts sp
		WHERE sp.active AND sp.id = ANY($2::uuid[]) AND `+stockPartVisibleSQL("sp", 1), sc.sqlDepts(), ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// StockTransferWeb: POST /inventory/transfer – alle Positionen als eine Umbuchung, ganz oder gar nicht.
func (h *Handler) StockTransferWeb(w http.ResponseWriter, r *http.Request) {
	ctx, lang := r.Context(), h.requestLang(r)
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := r.ParseForm(); err != nil {
		http.Error(w, tr(lang, "Ungültige Eingabe."), http.StatusBadRequest)
		return
	}
	if !h.hasPerm(r, "inventory.book") {
		http.Error(w, tr(lang, "Keine Berechtigung zum Umbuchen."), http.StatusForbidden)
		return
	}
	term, card, ok := h.bookTerminalFor(r)
	if !ok {
		http.Error(w, tr(lang, "Umbuchen ist an diesem Terminal nicht freigeschaltet."), http.StatusForbidden)
		return
	}
	v := func(k string) string { return strings.TrimSpace(r.FormValue(k)) }
	from, to := strings.ToLower(v("from")), strings.ToLower(v("to"))
	reference, notes := transferReference(v("reference")), truncateRunes(v("notes"), 1000)
	keep := url.Values{} // Von und Nach bleiben auch nach dem Buchen stehen
	if isUUIDString(from) {
		keep.Set("loc", from)
	}
	if isUUIDString(to) {
		keep.Set("nach", to)
	}
	// fail: nichts gebucht (auch die Einmal-Kennung nicht) – zurück mit allen Eingaben
	fail := func(err error) {
		if reference != "" {
			keep.Set("reference", reference)
		}
		if notes != "" {
			keep.Set("notes", bookKeepText(notes))
		}
		if errors.Is(err, errBookDone) {
			keep.Set("ok", "1") // schon gebucht: die Positionen nicht noch einmal anbieten
		}
		bookBackTo(w, r, "/inventory/transfer", keep, "", err)
	}
	say := func(msg string) { fail(errors.New(msg)) }
	if term != nil && term.NeedCard {
		say(tr(lang, "Bitte zuerst am Terminal die Karte vorhalten."))
		return
	}
	once := v("once")
	if once == "" || len(once) > bookOnceMaxLen {
		fail(errBookStale)
		return
	}
	parts, qtys := r.Form["pos_part"], r.Form["pos_qty"]
	switch {
	case !isUUIDString(from) || !isUUIDString(to):
		say(tr(lang, "Bitte „Von Lagerort“ und „Nach Lagerort“ wählen"))
		return
	case from == to:
		say(tr(lang, "„Von Lagerort“ und „Nach Lagerort“ sind gleich"))
		return
	case len(parts) == 0:
		say(tr(lang, "Bitte mindestens ein Teil hinzufügen"))
		return
	case len(parts) > inventory.MaxTransferItems:
		say(tr(lang, "Höchstens %d Positionen je Umbuchung", inventory.MaxTransferItems))
		return
	case len(parts) != len(qtys):
		say(tr(lang, "Die Positionsliste ist unvollständig – bitte neu laden"))
		return
	}
	_, paths, err := h.transferPlaces(r)
	if err != nil {
		say(tr(lang, transferNoPlaces))
		return
	}
	if paths[from] == "" {
		say(tr(lang, "„Von Lagerort“: Den Lagerort gibt es nicht, oder dort fehlt das Recht zum Buchen."))
		return
	}
	if paths[to] == "" {
		say(tr(lang, "„Nach Lagerort“: Den Lagerort gibt es nicht, oder dort fehlt das Recht zum Buchen."))
		return
	}
	items := make([]inventory.TransferItem, len(parts))
	ids := make([]string, len(parts))
	for i := range parts {
		pid := strings.ToLower(strings.TrimSpace(parts[i]))
		if !isUUIDString(pid) {
			say(tr(lang, "Position %d: Das Ersatzteil gibt es nicht, oder für seine Abteilung fehlt das Recht zum Buchen.", i+1))
			return
		}
		qty, err := parseQty(qtys[i])
		if err != nil || !(qty > 0) { // auch „NaN“
			say(tr(lang, "Position %d: Bitte eine gültige Menge eingeben", i+1))
			return
		}
		ids[i] = pid
		items[i] = inventory.TransferItem{PartID: pid, FromNodeID: from, ToNodeID: to, Qty: qty}
	}
	sc, err := h.stockScopeFor(r, "inventory.book")
	var visible map[string]bool
	if err == nil {
		visible, err = h.transferParts(ctx, sc, ids)
	}
	if err != nil {
		componentLog("lager").Error().Err(err).Msg("teile der umbuchung laden")
		say(tr(lang, "Die Teile konnten nicht geladen werden. Bitte erneut versuchen."))
		return
	}
	// das Recht gilt je Position in der Abteilung beider Orte (Ort ohne Abteilung: Anlage des Teils)
	allowed := map[string]bool{}
	for i, pid := range ids {
		switch {
		case !visible[pid]:
			say(tr(lang, "Position %d: Das Ersatzteil gibt es nicht, oder für seine Abteilung fehlt das Recht zum Buchen.", i+1))
			return
		case allowed[pid]:
		case !h.bookAllowedAt(r, "inventory.book", pid, from):
			say(tr(lang, "Position %d: Für dieses Teil fehlt am „Von Lagerort“ das Recht zum Buchen.", i+1))
			return
		case !h.bookAllowedAt(r, "inventory.book", pid, to):
			say(tr(lang, "Position %d: Für dieses Teil fehlt am „Nach Lagerort“ das Recht zum Buchen.", i+1))
			return
		}
		allowed[pid] = true
	}
	actor := getUser(r).ID
	if card != nil {
		actor = card.ID // am Terminal: die Person mit der Karte bucht, mit dem Recht des Terminals
	}
	bookNotes := notes
	if term != nil {
		bookNotes = strings.TrimSpace(notes + " (am Terminal " + term.Name + ")")
	}
	id, moves, err := h.inv.Transfer(ctx, items, actor, inventory.TransferOpts{Reference: reference, Notes: bookNotes,
		Claim: pageOnceClaimTx("transfer", "/inventory/transfer", getUser(r).ID, once)})
	if err != nil {
		fail(err)
		return
	}
	// der Gesamtbestand je Teil bleibt gleich – Kanban-Karten müssen nicht abgeglichen werden
	msg := tr(lang, "%d Position(en) umgebucht: %s → %s", len(items), paths[from], paths[to])
	left := map[string]float64{} // Bestand am Quellort nach der letzten Bewegung je Teil
	for _, m := range moves {
		if m.StorageNodeID == from {
			if q, seen := left[m.PartID]; !seen || m.QtyAfter < q {
				left[m.PartID] = m.QtyAfter
			}
		}
	}
	empty := 0
	for _, q := range left {
		if q == 0 {
			empty++
		}
	}
	if empty > 0 {
		msg += " – " + tr(lang, "am Quellort jetzt leer: %d Teil(e)", empty)
	}
	componentLog("lager").Info().Str("umbuchung", id).Int("positionen", len(items)).Str("von", actor).Bool("terminal", term != nil).Msg("material umgebucht")
	bookBackTo(w, r, "/inventory/transfer", keep, msg, nil)
}
