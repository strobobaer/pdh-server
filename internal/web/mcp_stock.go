package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"pdh/internal/modules/inventory"
)

// Material über den KI-Zugang: suchen (stock_find) und reservieren (stock_reserve) gehen sofort; Entnahme,
// Zugang, Rückgabe und Umbuchung schlägt die KI nur vor (stock_propose). Geprüft wird wie auf „Material buchen“
// und „Umbuchen“ – beim Vorschlagen, damit nichts Unmögliches wartet, und beim Bestätigen noch einmal.
// Teile, Mengen und Orte stehen nur in den Einzelheiten für die KI (mcpDetailError), nie im Protokoll.

const mcpStockMax = 20 // Positionen je Vorschlag

// mcpStockRefs: Bezug in den Werkzeugen → Art auf „Material buchen“.
var mcpStockRefs = map[string]string{"fault": "fault", "ticket": "ticket", "task": "task", "maintenance": "maintenance_task", "asset": "infrastructure"}

var mcpStockArts = map[string]string{"out": "Entnahme", "in": "Zugang", "return": "Rückgabe", "transfer": "Umbuchung"}

type stockProposalItem struct {
	Part string  `json:"part"`
	Node string  `json:"node"`
	To   string  `json:"to,omitempty"` // nur Umbuchung
	Qty  float64 `json:"qty"`
}

// stockProposal: eine vorgeschlagene Materialbuchung.
type stockProposal struct {
	Art       string              `json:"art"`                // out, in, return, transfer
	RefType   string              `json:"ref_type,omitempty"` // Schlüssel aus mcpStockRefs
	RefID     string              `json:"ref_id,omitempty"`
	Reference string              `json:"reference,omitempty"`
	Note      string              `json:"note,omitempty"`
	Items     []stockProposalItem `json:"items"`
}

func (s stockProposal) link() string {
	if s.RefID == "" {
		return ""
	}
	return s.RefType + ":" + s.RefID
}

func (s stockProposal) needsRef() bool { return s.Art == "out" || s.Art == "return" }

// stockDetail: neutraler Satz fürs Protokoll, Einzelheiten für die Person bzw. ihr KI-Werkzeug.
func stockDetail(msg, detail string) error {
	return &mcpDetailError{msg: msg + " Nichts gebucht.", detail: detail}
}

// bookingErrText: Fehler für die Seite – mit den Einzelheiten.
func bookingErrText(err error) error {
	var d *mcpDetailError
	if errors.As(err, &d) {
		return errors.New(d.detail)
	}
	return err
}

// mcpStockTarget: Bezug prüfen (Sicht, Recht, offen bzw. höchstens 90 Tage abgeschlossen, Anlage im Bau).
func (h *Handler) mcpStockTarget(r *http.Request, refType, refID string, returning bool) (bookTarget, error) {
	kind, ok := mcpStockRefs[refType]
	if !ok || !isUUIDString(refID) {
		return bookTarget{}, uiError("Bitte den Bezug angeben: ref_type (fault, ticket, task, maintenance oder asset) und ref_id. Nichts gebucht.")
	}
	u := getUser(r)
	if h.recordLocked(r.Context(), u.ID, string(u.Role), kind, refID) {
		return bookTarget{}, uiError("Für diesen Vorgang fehlt das Recht zum Buchen.")
	}
	target, ref, infra := "", kind+":"+refID, ""
	if kind == "infrastructure" {
		target, ref, infra = "infra", "", refID
	}
	tgt, _, err := h.checkBookTarget(r, "inventory.book", target, ref, infra, returning)
	if err != nil {
		if strings.Contains(err.Error(), "„") { // Titel des Vorgangs nicht ins Protokoll
			return bookTarget{}, stockDetail("Der Vorgang ist für diese Buchung schon zu lange abgeschlossen oder nicht offen.", trErr(h.mcpLang(r), err))
		}
		return bookTarget{}, err
	}
	return tgt, nil
}

// stockProposalCheck prüft Rechte, Teile, Orte, Inventur und Bestand und liefert die Zeilen für die Anzeige.
func (h *Handler) stockProposalCheck(r *http.Request, s stockProposal) (tgt bookTarget, lines []bookingLine, err error) {
	ctx, u := r.Context(), getUser(r)
	if u.Role.Base() == "viewer" || !h.hasPerm(r, "inventory.book") {
		return tgt, nil, uiError("Keine Berechtigung, Material zu buchen.")
	}
	if mcpStockArts[s.Art] == "" {
		return tgt, nil, uiError("Art: out (Entnahme), in (Zugang), return (Rückgabe) oder transfer (Umbuchung). Nichts gebucht.")
	}
	if len(s.Items) == 0 || len(s.Items) > mcpStockMax {
		return tgt, nil, trErrorf("Bitte 1 bis %d Positionen angeben. Nichts gebucht.", mcpStockMax)
	}
	if s.needsRef() {
		if tgt, err = h.mcpStockTarget(r, s.RefType, s.RefID, s.Art == "return"); err != nil {
			return tgt, nil, err
		}
	}
	_, paths, err := h.transferPlaces(r)
	if err != nil {
		return tgt, nil, errors.New(transferNoPlaces)
	}
	have := map[string]float64{} // Bestand je Teil und Ort, fortgeschrieben über die Positionen
	parts := map[string]BookPart{}
	var bad []string
	lang := h.mcpLang(r)
	for i, it := range s.Items {
		pos := tr(lang, "Position %d:", i+1) + " "
		p, known := parts[it.Part]
		if !known {
			if !isUUIDString(it.Part) {
				bad = append(bad, pos+tr(lang, "Teil fehlt (part_id aus stock_find)"))
				continue
			}
			if p, err = h.bookPartByID(r, it.Part, "inventory.book"); err != nil {
				if !errors.Is(err, errBookNoPart) {
					componentLog("mcp").Error().Err(err).Msg("teil für vorschlag lesen")
					return tgt, nil, uiError("Die Teile konnten nicht gelesen werden – bitte später erneut versuchen. Nichts gebucht.")
				}
				bad = append(bad, pos+tr(lang, "Teil nicht gefunden oder keine Berechtigung"))
				continue
			}
			parts[it.Part] = p
			for _, l := range p.Locs {
				have[p.ID+l.ID] = l.Qty
			}
		}
		if !(it.Qty > 0) || it.Qty >= 1e9 || math.Abs(it.Qty*1000-math.Round(it.Qty*1000)) > 1e-6 {
			bad = append(bad, pos+tr(lang, "Menge muss größer als 0 sein, höchstens drei Nachkommastellen"))
			continue
		}
		nodes := []string{it.Node}
		if s.Art == "transfer" {
			nodes = append(nodes, it.To)
			if it.Node == it.To {
				bad = append(bad, pos+tr(lang, "Von und Nach sind derselbe Lagerplatz"))
				continue
			}
		}
		fine := true
		for _, n := range nodes {
			switch {
			case !isUUIDString(n):
				bad, fine = append(bad, pos+p.Name+": "+tr(lang, "Lagerplatz fehlt.")+" "+stockPlacesText(lang, p, "")), false
			case paths[n] == "" || !h.bookAllowedAt(r, "inventory.book", p.ID, n):
				bad, fine = append(bad, pos+tr(lang, "Lagerplatz nicht gefunden oder dort fehlt das Recht zum Buchen")), false
			default:
				no, err := h.stockBusy(ctx, n)
				if err != nil {
					componentLog("mcp").Error().Err(err).Msg("inventur am lagerplatz lesen")
					return tgt, nil, uiError("Die Inventur konnte nicht geprüft werden – bitte später erneut versuchen. Nichts gebucht.")
				}
				if no != "" {
					bad, fine = append(bad, pos+tr(lang, "Am Lagerplatz „%s“ läuft die Inventur %s – bitte später erneut", paths[n], no)), false
				}
			}
			if !fine {
				break
			}
		}
		if !fine {
			continue
		}
		key := p.ID + it.Node
		before := have[key]
		after := before + it.Qty
		if s.Art == "out" || s.Art == "transfer" {
			if after = before - it.Qty; after < -0.0005 {
				bad = append(bad, pos+tr(lang, "%s: Bestand reicht nicht – frei sind %s.", p.Name, formatQty(max(before, 0))+" "+p.Unit)+" "+stockPlacesText(lang, p, it.Node))
				continue
			}
		}
		have[key] = after
		l := bookingLine{Part: p.Name, Number: p.Number, From: paths[it.Node], Qty: strings.TrimSpace(formatQty(it.Qty) + " " + p.Unit),
			Before: formatQty(before), After: formatQty(math.Round(after*1000) / 1000)}
		if s.Art == "transfer" {
			have[p.ID+it.To] += it.Qty
			l.To = paths[it.To]
		}
		lines = append(lines, l)
	}
	if len(bad) > 0 {
		return tgt, nil, stockDetail(fmt.Sprintf("Die Buchung passt nicht (%d Positionen).", len(bad)), strings.Join(bad, "\n"))
	}
	return tgt, lines, nil
}

// stockPlacesText: Plätze mit Bestand, an denen die Person buchen darf (ohne den Platz skip).
func stockPlacesText(lang string, p BookPart, skip string) string {
	var out []string
	for _, l := range p.Locs {
		if l.ID != skip && l.Qty > 0 && l.Path != "" {
			out = append(out, l.Path+" ("+strings.TrimSpace(formatQty(l.Qty)+" "+p.Unit)+")")
		}
	}
	if len(out) == 0 {
		return tr(lang, "Kein anderer Platz mit Bestand, an dem du buchen darfst.")
	}
	return tr(lang, "Andere Plätze:") + " " + strings.Join(out, "; ")
}

// stockBusy: Nummer der laufenden Inventur am Ort ("" = keine).
func (h *Handler) stockBusy(ctx context.Context, node string) (string, error) {
	var no string
	err := h.db.QueryRow(ctx, `SELECT number FROM inventory_sessions WHERE id = pdh_open_stocktake_for($1::uuid)`, node).Scan(&no)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return no, err
}

// stockDoubles: Positionen, die es in den letzten 24 Stunden schon als Buchung oder wartenden Vorschlag gab
// (Teil, Platz, Bezug, Menge), dazu die Kennungen dieser Buchungen und Vorschläge. skip: der Vorschlag selbst.
func (h *Handler) stockDoubles(r *http.Request, s stockProposal, tgt bookTarget, skip string) (map[int]bool, []string, error) {
	ctx := r.Context()
	typ := map[string]string{"out": string(inventory.MovementOut), "in": string(inventory.MovementIn), "return": string(inventory.MovementIn), "transfer": string(inventory.MovementTransfer)}[s.Art]
	out := map[int]bool{}
	var ids []string
	for i, it := range s.Items {
		var hits []string
		if err := h.db.QueryRow(ctx, `SELECT COALESCE(array_agg(m.id::text), '{}') FROM stock_movements m WHERE m.part_id = $1::uuid AND m.storage_node_id = $2::uuid
			AND m.type::text = $3 AND abs(m.qty - $4::numeric) < 0.0005 AND m.created_at > now() - interval '24 hours'
			AND CASE WHEN $5 = '' THEN num_nonnulls(m.fault_id, m.ticket_id, m.task_id, m.maintenance_task_id, m.infrastructure_id) = 0
				ELSE $5 IN (m.fault_id::text, m.ticket_id::text, m.task_id::text, m.maintenance_task_id::text, m.infrastructure_id::text) END`,
			it.Part, it.Node, typ, it.Qty, tgt.ID).Scan(&hits); err != nil {
			return nil, nil, err
		}
		if len(hits) > 0 {
			out[i] = true
			ids = append(ids, hits...)
		}
	}
	open, err := h.mcpBookingOpen(ctx, getUser(r).ID, mcpProposalStock, s.link())
	if err != nil {
		return nil, nil, err
	}
	for id, p := range open {
		if id == skip || p.Stock == nil || p.Stock.Art != s.Art {
			continue
		}
		for i, it := range s.Items {
			for _, o := range p.Stock.Items {
				if it == o {
					out[i] = true
					ids = append(ids, id)
				}
			}
		}
	}
	slices.Sort(ids)
	return out, slices.Compact(ids), nil
}

// mcpWaitingStock: Wartet zu dem Vorgang noch eine Entnahme, wird er über die KI nicht abgeschlossen – nach
// dem Abschluss ließe sie sich nicht mehr buchen, und „kein Material“ wäre falsch.
func (h *Handler) mcpWaitingStock(r *http.Request, kind, id string) error {
	open, err := h.mcpBookingOpen(r.Context(), getUser(r).ID, mcpProposalStock, kind+":"+strings.ToLower(id))
	if err != nil {
		componentLog("mcp").Error().Err(err).Msg("wartende materialvorschläge lesen")
		return errors.New("Die wartenden Vorschläge konnten nicht gelesen werden – bitte später erneut versuchen. Nichts geändert.")
	}
	for pid, p := range open {
		if p.Stock != nil && p.Stock.Art == "out" {
			return errors.New("Zu diesem Vorgang wartet noch eine Materialentnahme auf Bestätigung. Die Person muss sie erst im PDH buchen oder verwerfen: " +
				h.mcpBookingURL(r, pid) + " – Nichts geändert.")
		}
	}
	return nil
}

// ── Bestätigen ──────────────────────────────────────────────

func (h *Handler) stockProposalView(r *http.Request, p *mcpProposalRow, d *MCPBookingData) error {
	s, lang := *p.Booking.Stock, h.requestLang(r)
	fact := func(label, value string) {
		if value != "" {
			d.Facts = append(d.Facts, bookingFact{tr(lang, label), value})
		}
	}
	fact("Art", tr(lang, mcpStockArts[s.Art]))
	if p.AppliedAt != nil { // schon gebucht: Bestand und Bezug von heute sagen nichts mehr
		fact("Positionen", fmt.Sprint(len(s.Items)))
		fact("Bemerkung", s.Note)
		return nil
	}
	tgt, lines, err := h.stockProposalCheck(r, s)
	fact("Bezug", tgt.Label)
	fact("Referenz", s.Reference)
	fact("Bemerkung", s.Note)
	if err != nil {
		return errors.New(trErr(lang, bookingErrText(err)))
	}
	double, ids, err := h.stockDoubles(r, s, tgt, p.ID)
	if err != nil {
		componentLog("mcp").Error().Err(err).Msg("gleiche materialbuchungen lesen")
		return errors.New(tr(lang, "Gleiche Buchungen konnten nicht geprüft werden – bitte die Seite neu laden."))
	}
	for i := range lines {
		lines[i].Double = double[i]
	}
	if len(double) > 0 {
		d.Warnings = append(d.Warnings, tr(lang, "Dieselbe Buchung gab es in den letzten 24 Stunden schon, oder sie wartet als weiterer Vorschlag. Die Positionen sind markiert."))
	}
	d.Lines, d.Seen = lines, ids
	return nil
}

// applyStockProposal bucht. seen: die gleichen Buchungen, die die Person auf der Seite gesehen hat.
func (h *Handler) applyStockProposal(r *http.Request, p *mcpProposalRow, seen []string) error {
	ctx, u := r.Context(), getUser(r)
	s := *p.Booking.Stock
	tgt, _, err := h.stockProposalCheck(r, s)
	if err != nil {
		return bookingErrText(err)
	}
	me := firstNonEmpty(strings.TrimSpace(u.FirstName+" "+u.LastName), u.Username)
	note := strings.TrimSpace(s.Note + " (über den KI-Zugang, von " + me + " bestätigt)")
	parts := make([]string, len(s.Items))
	for i, it := range s.Items {
		parts[i] = it.Part
	}
	// In der Buchungstransaktion, mit gesperrtem Vorschlag, Vorgang und Teilen: alles noch einmal prüfen.
	var refused error
	claim := func(ctx context.Context, tx pgx.Tx) error {
		now, err := h.mcpBookingClaim(ctx, tx, r, p)
		if err != nil {
			refused = err
			return err
		}
		if err := inventory.LockStock(ctx, tx, parts); err != nil {
			return err
		}
		tgt, _, err := h.stockProposalCheck(now, s)
		if err != nil {
			refused = bookingErrText(err)
			return err
		}
		_, ids, err := h.stockDoubles(now, s, tgt, p.ID)
		if err != nil {
			componentLog("mcp").Error().Err(err).Msg("gleiche materialbuchungen lesen")
			refused = errBookingBroken
			return err
		}
		if slices.ContainsFunc(ids, func(id string) bool { return !slices.Contains(seen, id) }) {
			refused = errBookingAgain
			return refused
		}
		return nil
	}
	if s.Art == "transfer" {
		items := make([]inventory.TransferItem, len(s.Items))
		for i, it := range s.Items {
			items[i] = inventory.TransferItem{PartID: it.Part, FromNodeID: it.Node, ToNodeID: it.To, Qty: it.Qty}
		}
		_, _, err = h.inv.Transfer(ctx, items, u.ID, inventory.TransferOpts{Reference: s.Reference, Notes: note, Claim: claim})
		if refused != nil {
			return refused
		}
		return stockBookErr(err)
	}
	items := make([]inventory.BatchItem, len(s.Items))
	for i, it := range s.Items {
		items[i] = bookItem(s.Art, tgt, it.Part, it.Node, it.Qty, s.Reference, note, "")
	}
	res, err := h.inv.BookBatchWith(ctx, items, u.ID, inventory.BookBatchOpts{BeforeBook: claim})
	if refused != nil {
		return refused
	}
	if err != nil {
		return stockBookErr(err)
	}
	h.bookFollowUp(context.WithoutCancel(ctx), s.Art, items, res, u.ID)
	return nil
}

func stockBookErr(err error) error {
	if err == nil {
		return nil
	}
	return errors.New(friendlyPartError(triggerError(err)))
}

// ── Werkzeuge ───────────────────────────────────────────────

func (h *Handler) mcpStockFind(r *http.Request, raw json.RawMessage) (string, error) {
	a, err := mcpParseArgs(raw)
	if err != nil {
		return "", err
	}
	q, place := truncateRunes(a.Str("query"), 100), truncateRunes(a.Str("place"), 100)
	if len([]rune(q)) < 2 && len([]rune(place)) < 2 {
		return "", errors.New("Bitte query (Teil) oder place (Lagerplatz) mit mindestens 2 Zeichen angeben.")
	}
	type locOut struct {
		ID   string  `json:"id"`
		Path string  `json:"path"`
		Free float64 `json:"free"`
	}
	type partOut struct {
		ID     string   `json:"id"`
		Number string   `json:"number"`
		Name   string   `json:"name"`
		Unit   string   `json:"unit"`
		Places []locOut `json:"places"`
	}
	out := map[string]any{}
	if len([]rune(q)) >= 2 {
		found, err := h.bookFindParts(r, q, "", "inventory.book")
		if err != nil {
			componentLog("mcp").Error().Err(err).Msg("teile suchen")
			return "", errors.New("Die Teile konnten nicht gelesen werden – bitte später erneut versuchen.")
		}
		parts := []partOut{}
		for _, p := range found {
			o := partOut{p.ID, p.Number, mcpPlain(p.Name), p.Unit, []locOut{}}
			for _, l := range p.Locs {
				o.Places = append(o.Places, locOut{l.ID, l.Path, l.Qty})
			}
			parts = append(parts, o)
		}
		out["parts"] = parts
		if len(parts) >= 12 {
			out["note"] = "Es gibt vielleicht weitere Treffer – genauer suchen."
		}
	}
	if len([]rune(place)) >= 2 {
		list, _, err := h.transferPlaces(r)
		if err != nil {
			return "", errors.New(transferNoPlaces)
		}
		places := []map[string]string{}
		for _, p := range list {
			if len(places) < 20 && strings.Contains(strings.ToLower(p.Label), strings.ToLower(place)) {
				places = append(places, map[string]string{"id": p.Value, "path": p.Label})
			}
		}
		out["places"] = places
	}
	b, err := json.Marshal(out)
	return string(b), err
}

// mcpStockItems: Positionen aus den Argumenten; Mengen als Zahl oder Text („1,5“).
func mcpStockItems(a mcpArgs) ([]stockProposalItem, error) {
	list, _ := a["items"].([]any)
	if len(list) == 0 || len(list) > mcpStockMax {
		return nil, fmt.Errorf("Bitte 1 bis %d Positionen angeben (items). Nichts gebucht.", mcpStockMax)
	}
	out := make([]stockProposalItem, 0, len(list))
	for i, x := range list {
		m, ok := x.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("Position %d ist unvollständig. Nichts gebucht.", i+1)
		}
		p := mcpArgs(m)
		it := stockProposalItem{Part: strings.ToLower(p.Str("part_id")), Node: strings.ToLower(p.Str("place_id")), To: strings.ToLower(p.Str("to_place_id"))}
		var err error
		if it.Qty, err = mcpQty(p); err != nil {
			return nil, fmt.Errorf("Position %d: %w", i+1, err)
		}
		out = append(out, it)
	}
	return out, nil
}

func mcpQty(a mcpArgs) (float64, error) {
	if v, ok := a["qty"].(float64); ok {
		return v, nil
	}
	v, err := parseQty(a.Str("qty"))
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, errors.New("Bitte die Menge angeben (qty). Nichts gebucht.")
	}
	return v, nil
}

func (h *Handler) mcpStockReserve(r *http.Request, raw json.RawMessage) (string, error) {
	a, err := mcpParseArgs(raw)
	if err != nil {
		return "", err
	}
	it := stockProposalItem{Part: strings.ToLower(a.Str("part_id")), Node: strings.ToLower(a.Str("place_id"))}
	if it.Qty, err = mcpQty(a); err != nil {
		return "", err
	}
	// Reservieren nimmt das Teil vom Platz – geprüft wird wie eine Entnahme
	s := stockProposal{Art: "out", RefType: a.Str("ref_type"), RefID: strings.ToLower(a.Str("ref_id")), Items: []stockProposalItem{it}}
	tgt, _, err := h.stockProposalCheck(r, s)
	if err != nil {
		return "", err
	}
	ctx, u := r.Context(), getUser(r)
	items := []inventory.BatchItem{bookItem("reserve", tgt, it.Part, it.Node, it.Qty, "", "", "")}
	res, err := h.inv.BookBatchWith(ctx, items, u.ID, inventory.BookBatchOpts{BeforeBook: pageOnceClaimTx("ki-reserve", "/mcp/stock_reserve", u.ID, a.Str("request_id"))})
	switch {
	case errors.Is(err, errBookDone):
		return "", errors.New("Mit dieser request_id ist schon reserviert – nichts doppelt gebucht. Den Stand mit get_record prüfen.")
	case err != nil:
		return "", stockDetail("Das Teil konnte nicht reserviert werden.", stockBookErr(err).Error())
	}
	h.bookFollowUp(context.WithoutCancel(ctx), "reserve", items, res, u.ID)
	if s.RefType == "asset" {
		mcpAddRef(r, s.link())
		return `{"ok":true,"text":"Material reserviert."}`, nil
	}
	h.mcpWorkHistory(r, s.RefType, s.RefID, "Material reserviert")
	return h.mcpWorkResult(ctx, s.RefType, s.RefID, "Material reserviert.")
}

func (h *Handler) mcpStockPropose(r *http.Request, raw json.RawMessage) (string, error) {
	a, err := mcpParseArgs(raw)
	if err != nil {
		return "", err
	}
	s := stockProposal{Art: a.Str("kind")}
	if s.Items, err = mcpStockItems(a); err != nil {
		return "", err
	}
	if s.needsRef() {
		s.RefType, s.RefID = a.Str("ref_type"), strings.ToLower(a.Str("ref_id"))
	} else if a.Str("ref_id") != "" {
		return "", errors.New("Zugang und Umbuchung haben keinen Bezug – ref_type und ref_id weglassen. Nichts gebucht.")
	}
	if s.Art != "transfer" {
		for i := range s.Items {
			s.Items[i].To = ""
		}
	}
	if s.Note, err = mcpWorkText(a.Str("note"), 800, "Bemerkung"); err != nil {
		return "", err
	}
	if s.Reference, err = mcpWorkText(a.Str("reference"), 200, "Referenz"); err != nil {
		return "", err
	}
	tgt, lines, err := h.stockProposalCheck(r, s)
	if err != nil {
		return "", err
	}
	double, _, err := h.stockDoubles(r, s, tgt, "")
	if err != nil {
		componentLog("mcp").Error().Err(err).Msg("gleiche materialbuchungen lesen")
		return "", errors.New("Gleiche Buchungen konnten nicht geprüft werden – bitte später erneut versuchen. Nichts gebucht.")
	}
	id, err := h.mcpBookingAdd(r, mcpProposalStock, s.link(), fmt.Sprintf("%s: %d Position(en)", mcpStockArts[s.Art], len(lines)),
		bookingProposal{Area: mcpAreaStock, Stock: &s})
	if err != nil {
		return "", err
	}
	if s.link() != "" {
		mcpAddRef(r, s.link())
	}
	text := "Vorschlag angelegt. Das Material ist noch NICHT gebucht – die Person muss ihn innerhalb von 24 Stunden im PDH bestätigen."
	if len(double) > 0 {
		text += " Achtung: Dieselbe Buchung gab es in den letzten 24 Stunden schon, oder sie wartet als weiterer Vorschlag. Die Person darauf hinweisen."
	}
	return mcpBookingAnswer(h.mcpBookingURL(r, id), text)
}

func init() {
	str := func(d string) map[string]any { return map[string]any{"type": "string", "description": d} }
	needs := func(h *Handler, r *http.Request) bool { return h.hasPerm(r, "inventory.book") }
	refTypes := []string{"fault", "ticket", "task", "maintenance", "asset"}
	refType := map[string]any{"type": "string", "enum": refTypes, "description": "Bezug: Störung, Ticket, Aufgabe, Wartung oder Anlage (asset)"}
	qty := map[string]any{"type": "number", "exclusiveMinimum": 0, "description": "Menge in der Einheit des Teils"}
	mcpRegister(mcpTool{Name: "stock_find", ReadOnly: true, Idempotent: true, Area: mcpAreaStock, WriteKey: true,
		Description: "Ersatzteile suchen (Nummer, Name, EAN) mit freier Menge je Lagerplatz, oder Lagerplätze nach Namen (place) – nur Plätze, an denen die Person buchen darf. Bei mehreren Treffern die Person wählen lassen.",
		Schema:      map[string]any{"type": "object", "properties": map[string]any{"query": str("Suchtext für das Teil"), "place": str("Suchtext für einen Lagerplatz, z. B. für Zugang oder Umbuchung")}},
		Needs:       func(h *Handler, r *http.Request) bool { return h.hasPerm(r, permMCPStock) && needs(h, r) }, Run: (*Handler).mcpStockFind})
	mcpRegister(mcpTool{Name: "stock_reserve", Write: true, WritePerm: permMCPStock, Area: mcpAreaStock, NeedID: true, Needs: needs,
		Description: "Ein Teil für einen offenen Vorgang oder eine Anlage reservieren (gilt sofort). Teil und Lagerplatz aus stock_find; fehlt etwas, die Person fragen.",
		Schema: map[string]any{"type": "object", "properties": map[string]any{"ref_type": refType, "ref_id": str("Kennung des Vorgangs bzw. der Anlage"),
			"part_id": str("Kennung des Teils"), "place_id": str("Kennung des Lagerplatzes"), "qty": qty}, "required": []string{"ref_type", "ref_id", "part_id", "place_id", "qty"}},
		Run: (*Handler).mcpStockReserve})
	mcpRegister(mcpTool{Name: "stock_propose", Write: true, WritePerm: permMCPStock, Area: mcpAreaStock, NeedID: true, Needs: needs,
		Description: "Entnahme, Zugang, Rückgabe oder Umbuchung VORSCHLAGEN. Gebucht wird erst, wenn die Person den Vorschlag im PDH bestätigt – das immer dazusagen. " +
			"Entnahme und Rückgabe brauchen einen Vorgang oder eine Anlage. Teil, Lagerplatz und Menge nie erfinden.",
		Schema: map[string]any{"type": "object", "properties": map[string]any{
			"kind":     map[string]any{"type": "string", "enum": []string{"out", "in", "return", "transfer"}, "description": "out Entnahme, in Zugang, return Rückgabe, transfer Umbuchung"},
			"ref_type": refType, "ref_id": str("Kennung des Vorgangs bzw. der Anlage (nur out und return)"),
			"items": map[string]any{"type": "array", "minItems": 1, "maxItems": mcpStockMax, "items": map[string]any{"type": "object", "properties": map[string]any{
				"part_id": str("Kennung des Teils"), "place_id": str("Lagerplatz; bei transfer der bisherige"), "to_place_id": str("nur transfer: neuer Lagerplatz"), "qty": qty},
				"required": []string{"part_id", "place_id", "qty"}}},
			"reference": str("Referenz, z. B. Lieferscheinnummer (Zugang, Umbuchung)"), "note": str("Bemerkung")}, "required": []string{"kind", "items"}},
		Run: (*Handler).mcpStockPropose})
}
