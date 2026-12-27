package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"pdh/internal/modules/inventory"

	"github.com/jackc/pgx/v5"
)

// Betriebsmittel-Bestellung im Web (0.82.455, Entwurf 2026-12-09-betriebsmittelausgabe, Teil 3): Bestellen beim
// Zentrallager (Kiosk, Art „bestellung“, auch am Terminal), Freigeben, Stornieren, Buchen, Min/Max-Automatik und
// die Übersicht der Terminal-Lager. Gebucht wird allein im Kern (inventory, bm_order.go).
//
//	POST /bm/order/create    Bestellung anlegen (bm.order am Terminal-Lager)
//	POST /bm/order/approve   freigeben (bm.approve am Terminal-Lager oder Zentrallager, Anlagenverantwortliche)
//	POST /bm/order/cancel    stornieren (wie freigeben; dazu wer bestellt hat)
//	POST /bm/order/book      umbuchen (bm.issue am Zentrallager)
//
// Anlagenverantwortliche = verantwortliche Person der Anlage des Terminal-Lagers (auch geerbt), innerhalb ihrer
// Abteilungsgrenze. Am Terminal (und in seiner Testansicht) wird nur bestellt und die eigene Bestellung storniert.

const (
	bmOrderClosedShown = 30
	bmAutoEvery        = time.Minute
)

// bmOrderLine: eine Position in der Liste.
type bmOrderLine struct{ Name, Qty, Unit, Reserved string }

// bmOrderRow: ein Auftrag, den die Person sehen darf.
type bmOrderRow struct {
	ID, Target, Source, TargetPath, SourcePath string
	Status, StatusText, Origin, OriginText     string
	Note, By, At, RequestedBy                  string
	Lines                                      []bmOrderLine
	Open, Short, Mine                          bool
	CanApprove, CanCancel, CanBook             bool
}

// Summary: „3 Stk Handschuh, 1 Stk Schürze“.
func (o bmOrderRow) Summary() string {
	p := make([]string, 0, len(o.Lines))
	for _, l := range o.Lines {
		p = append(p, strings.TrimSpace(l.Qty+" "+l.Unit+" "+l.Name))
	}
	return strings.Join(p, ", ")
}

var bmOrderStatus = map[string]string{"pending": "wartet auf Freigabe", "released": "reserviert", "booked": "gebucht", "cancelled": "storniert"}

var bmOrderOrigin = map[string]string{"terminal": "Terminal", "manual": "von Hand", "auto": "Automatik"}

// bmNodePaths: Pfade der Lagerorte („Halle › Regal“).
func (h *Handler) bmNodePaths(ctx context.Context, ids []string) (map[string]string, error) {
	out := map[string]string{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := h.db.Query(ctx, `WITH RECURSIVE up AS (
			SELECT id AS leaf, parent_id, name::text AS path, 0 AS d FROM storage_nodes WHERE id = ANY($1::uuid[])
			UNION ALL
			SELECT up.leaf, p.parent_id, p.name || ' › ' || up.path, up.d + 1 FROM storage_nodes p JOIN up ON p.id = up.parent_id WHERE up.d < 50)
		SELECT DISTINCT ON (leaf) leaf::text, path FROM up ORDER BY leaf, d DESC`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, p string
		if err := rows.Scan(&id, &p); err != nil {
			return nil, err
		}
		out[id] = p
	}
	return out, rows.Err()
}

// bmOrderRights: wer was an Aufträgen darf, je Anfrage einmal nachgeschlagen.
type bmOrderRights struct {
	h     *Handler
	r     *http.Request
	uid   string
	term  string // Terminal (oder Testansicht), sonst ""
	node  string // dessen Terminal-Lager
	cache map[string]bool
}

func (h *Handler) bmOrderRights(r *http.Request) *bmOrderRights {
	x := &bmOrderRights{h: h, r: r, cache: map[string]bool{}, term: h.bmTerminalUID(r)}
	if x.term != "" {
		x.node = h.bmTerminalNode(r.Context(), x.term)
		x.uid, _ = h.bmActor(r)
	} else if u := getUser(r); u != nil {
		x.uid = u.ID
	}
	return x
}

func (x *bmOrderRights) has(perm, node string) bool {
	k := perm + "|" + node
	v, ok := x.cache[k]
	if !ok {
		v = x.h.hasPermRec(x.r, perm, "storage", node)
		x.cache[k] = v
	}
	return v
}

// responsible: ist die angemeldete Person Anlagenverantwortliche dieses Terminal-Lagers?
func (x *bmOrderRights) responsible(target, person string) bool {
	u := getUser(x.r)
	if x.term != "" || u == nil || u.IsSystemUser || person == "" || person != u.ID {
		return false
	}
	k := "resp|" + target
	v, ok := x.cache[k]
	if !ok {
		v = !x.h.adminHomeRecordBlocked(x.r.Context(), u.ID, string(u.Role), "storage", target)
		x.cache[k] = v
	}
	return v
}

// decide setzt Sicht und Knöpfe eines Auftrags; false: nicht sichtbar.
func (x *bmOrderRights) decide(o *bmOrderRow, responsible string) bool {
	if x.uid == "" {
		return false
	}
	o.Open = o.Status == inventory.BMOrderPending || o.Status == inventory.BMOrderReleased
	o.Mine = o.RequestedBy == x.uid
	if x.term != "" { // Terminal: nur das eigene Lager, nur die eigene Bestellung stornieren
		if o.Target != x.node {
			return false
		}
		o.CanCancel = o.Open && o.Mine && x.has("bm.order", o.Target)
		return true
	}
	resp := x.responsible(o.Target, responsible)
	both := func(perm string) bool { return x.has(perm, o.Target) || x.has(perm, o.Source) }
	approve := resp || both("bm.approve")
	see := approve || o.Mine || x.has("bm.order", o.Target) || both("bm.issue") || both("bm.admin")
	if !see {
		return false
	}
	o.CanApprove = o.Status == inventory.BMOrderPending && approve
	o.CanCancel = o.Open && (approve || (o.Mine && x.has("bm.order", o.Target)))
	o.CanBook = o.Status == inventory.BMOrderReleased && x.has("bm.issue", o.Source)
	return true
}

// bmOrders: die Aufträge, die die Person sehen darf – offene und (closed) die letzten abgeschlossenen. id
// beschränkt auf einen Auftrag.
func (h *Handler) bmOrders(r *http.Request, id string, closed bool) ([]bmOrderRow, error) {
	if h.db == nil {
		return nil, nil
	}
	ctx := r.Context()
	cond := "o.status IN ('pending', 'released')"
	var args []any
	limit := "500"
	if closed {
		cond = "o.status IN ('booked', 'cancelled')"
		limit = "200"
	}
	if id != "" {
		cond, args = "o.id = $1::uuid", []any{id}
	}
	rows, err := h.db.Query(ctx, `SELECT o.id::text, o.target_node_id::text, o.source_node_id::text, o.status, o.origin, o.note,
			COALESCE(o.requested_by::text, ''), COALESCE(TRIM(u.first_name || ' ' || u.last_name), ''), o.created_at,
			COALESCE(x.responsible_to::text, '')
		FROM bm_orders o
		LEFT JOIN users u ON u.id = o.requested_by
		LEFT JOIN bm_stores st ON st.storage_node_id = o.target_node_id
		LEFT JOIN infrastructure_responsible x ON x.infrastructure_id = st.infrastructure_id
		WHERE `+cond+` ORDER BY o.created_at DESC, o.id DESC LIMIT `+limit, args...)
	if err != nil {
		return nil, err
	}
	type raw struct {
		o    bmOrderRow
		resp string
		at   time.Time
	}
	var list []raw
	for rows.Next() {
		var x raw
		if err := rows.Scan(&x.o.ID, &x.o.Target, &x.o.Source, &x.o.Status, &x.o.Origin, &x.o.Note, &x.o.RequestedBy, &x.o.By, &x.at, &x.resp); err != nil {
			rows.Close()
			return nil, err
		}
		list = append(list, x)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rights := h.bmOrderRights(r)
	lang := h.requestLang(r)
	var out []bmOrderRow
	var ids, nodes []string
	for _, x := range list {
		o := x.o
		if !rights.decide(&o, x.resp) {
			continue
		}
		o.At = x.at.In(workLocation).Format("02.01.2006 15:04")
		o.StatusText, o.OriginText = tr(lang, bmOrderStatus[o.Status]), tr(lang, bmOrderOrigin[o.Origin])
		if rights.term != "" { // am Terminal stehen keine Namen
			o.By = ""
		}
		out = append(out, o)
		ids, nodes = append(ids, o.ID), append(nodes, o.Target, o.Source)
		if closed && len(out) >= bmOrderClosedShown {
			break
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	paths, err := h.bmNodePaths(ctx, nodes)
	if err != nil {
		return nil, err
	}
	at := map[string]int{}
	for i := range out {
		out[i].TargetPath, out[i].SourcePath = paths[out[i].Target], paths[out[i].Source]
		at[out[i].ID] = i
	}
	lines, err := h.db.Query(ctx, `SELECT i.order_id::text, sp.part_number || ' · ' || sp.name, i.qty::float8, COALESCE(sp.unit, ''), i.reserved_qty::float8
		FROM bm_order_items i JOIN spare_parts sp ON sp.id = i.part_id WHERE i.order_id = ANY($1::uuid[]) ORDER BY sp.name, sp.id`, ids)
	if err != nil {
		return nil, err
	}
	defer lines.Close()
	for lines.Next() {
		var oid, name, unit string
		var qty, res float64
		if err := lines.Scan(&oid, &name, &qty, &unit, &res); err != nil {
			return nil, err
		}
		o := &out[at[oid]]
		l := bmOrderLine{Name: name, Qty: formatQty(qty), Unit: unit}
		if o.Status == inventory.BMOrderReleased && res < qty {
			l.Reserved, o.Short = formatQty(res), true
		}
		o.Lines = append(o.Lines, l)
	}
	return out, lines.Err()
}

// bmOrderRecipients: die Anlagenverantwortliche des Terminal-Lagers (ohne die bestellende Person).
func (h *Handler) bmOrderRecipients(ctx context.Context, target, requester string) ([]string, error) {
	rows, err := h.db.Query(ctx, `SELECT u.id::text, u.role FROM bm_stores s
		JOIN infrastructure_responsible x ON x.infrastructure_id = s.infrastructure_id
		JOIN users u ON u.id = x.responsible_to AND u.active AND NOT u.is_system_user AND NOT u.is_bot
		WHERE s.storage_node_id = $1::uuid AND u.id::text <> $2`, target, requester)
	if err != nil {
		return nil, err
	}
	type p struct{ id, role string }
	var list []p
	for rows.Next() {
		var x p
		if err := rows.Scan(&x.id, &x.role); err != nil {
			rows.Close()
			return nil, err
		}
		list = append(list, x)
	}
	rows.Close()
	var out []string
	for _, x := range list {
		if !h.adminHomeRecordBlocked(ctx, x.id, x.role, "storage", target) {
			out = append(out, x.id)
		}
	}
	return out, rows.Err()
}

// bmOrderNotify meldet einen neuen Auftrag. Fehler werden nur protokolliert (der Auftrag steht).
func (h *Handler) bmOrderNotify(ctx context.Context, res inventory.BMOrderResult, target, requester string) {
	if res.ID == "" {
		return
	}
	to, err := h.bmOrderRecipients(ctx, target, requester)
	if err != nil {
		componentLog("bm").Error().Err(err).Msg("empfänger der bestellung")
		return
	}
	if len(to) == 0 {
		return
	}
	paths, err := h.bmNodePaths(ctx, []string{target})
	if err != nil {
		componentLog("bm").Error().Err(err).Msg("bestellung melden")
		return
	}
	rows, err := h.db.Query(ctx, `SELECT i.qty::float8, COALESCE(sp.unit, ''), sp.part_number || ' · ' || sp.name
		FROM bm_order_items i JOIN spare_parts sp ON sp.id = i.part_id WHERE i.order_id = $1::uuid ORDER BY sp.name LIMIT 20`, res.ID)
	if err != nil {
		componentLog("bm").Error().Err(err).Msg("bestellung melden")
		return
	}
	defer rows.Close()
	var lines []string
	for rows.Next() {
		var q float64
		var unit, name string
		if rows.Scan(&q, &unit, &name) == nil {
			lines = append(lines, strings.TrimSpace(formatQty(q)+" "+unit+" "+name))
		}
	}
	head := "📦 Betriebsmittel-Bestellung für „" + paths[target] + "“ ist reserviert – bitte prüfen:"
	if res.Status == inventory.BMOrderPending {
		head = "📦 Betriebsmittel-Bestellung für „" + paths[target] + "“ wartet auf Freigabe:"
	}
	h.systemNotify(ctx, to, head+"\n"+strings.Join(lines, "\n")+"\n/bm?tab=bestellungen")
}

// ── Schreibende Wege ──────────────────────────────────────────────────────────────────────────

// BMOrderCreateWeb: POST /bm/order/create
func (h *Handler) BMOrderCreateWeb(w http.ResponseWriter, r *http.Request) {
	actor, node, keep, ok := h.bmPrep(w, r, "bm.order")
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
	in := inventory.BMOrderNew{Target: node, Origin: "manual", RequestedBy: actor, Note: truncateRunes(r.FormValue("notes"), 500)}
	if h.bmIsTerminal(r) {
		in.Origin = "terminal"
	}
	for _, it := range items {
		in.Lines = append(in.Lines, inventory.BMOrderLine{PartID: it.PartID, Qty: it.Qty})
	}
	res, err := h.inv.BMCreateOrder(r.Context(), in, pdhSystemUserID, pageOnceClaimTx("bm", "/bm", getUser(r).ID, once))
	if err != nil {
		fail(err)
		return
	}
	h.bmOrderNotify(r.Context(), res, node, actor)
	componentLog("bm").Info().Str("lager", node).Int("positionen", len(in.Lines)).Msg("betriebsmittel bestellt")
	msg := tr(lang, "Bestellt. Die Menge ist im Zentrallager reserviert.")
	if res.Status == inventory.BMOrderPending {
		msg = tr(lang, "Bestellt. Die Bestellung wartet auf die Freigabe.")
	}
	bmBack(w, r, keep, msg, nil)
}

// bmOrderPrep: Formular lesen und den Auftrag mit den Rechten der Person laden.
func (h *Handler) bmOrderPrep(w http.ResponseWriter, r *http.Request, may func(bmOrderRow) bool) (bmOrderRow, string, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Ungültige Eingabe.", http.StatusBadRequest)
		return bmOrderRow{}, "", false
	}
	id := strings.ToLower(strings.TrimSpace(r.FormValue("id")))
	actor, aok := h.bmActor(r)
	if !isUUIDString(id) || !aok {
		http.Error(w, "Keine Berechtigung.", http.StatusForbidden)
		return bmOrderRow{}, "", false
	}
	list, err := h.bmOrders(r, id, false)
	if err != nil {
		componentLog("bm").Error().Err(err).Msg("bestellung laden")
		http.Error(w, "Die Daten konnten nicht geladen werden.", http.StatusServiceUnavailable)
		return bmOrderRow{}, "", false
	}
	if len(list) != 1 {
		http.Error(w, "Keine Berechtigung.", http.StatusForbidden)
		return bmOrderRow{}, "", false
	}
	o := list[0]
	// abgeschlossene Aufträge haben keine Knöpfe mehr: die Aktion meldet dann „inzwischen bearbeitet“
	if o.Open && !may(o) {
		http.Error(w, "Keine Berechtigung.", http.StatusForbidden)
		return bmOrderRow{}, "", false
	}
	if !o.Open {
		bmOrderBack(w, r, o, "", inventory.ErrBMOrderState)
		return bmOrderRow{}, "", false
	}
	return o, actor, true
}

// bmOrderBack: zurück in die Liste, am Terminal in den Kiosk.
func bmOrderBack(w http.ResponseWriter, r *http.Request, o bmOrderRow, msg string, err error) {
	keep := url.Values{"tab": {"bestellungen"}}
	if r.FormValue("tab") == "start" {
		keep = url.Values{"tab": {"start"}, "stelle": {o.Target}}
	}
	bmBack(w, r, keep, msg, err)
}

// BMOrderApproveWeb: POST /bm/order/approve
func (h *Handler) BMOrderApproveWeb(w http.ResponseWriter, r *http.Request) {
	if h.bmIsTerminal(r) {
		http.Error(w, "Am Terminal nicht möglich.", http.StatusForbidden)
		return
	}
	// ein schon freigegebener Auftrag: wer freigeben dürfte, bekommt die Meldung statt „keine Berechtigung“
	o, actor, ok := h.bmOrderPrep(w, r, func(o bmOrderRow) bool {
		return o.CanApprove || (o.Status == inventory.BMOrderReleased && o.CanCancel && !o.Mine)
	})
	if !ok {
		return
	}
	if err := h.inv.BMApproveOrder(r.Context(), o.ID, actor); err != nil {
		bmOrderBack(w, r, o, "", err)
		return
	}
	bmOrderBack(w, r, o, tr(h.requestLang(r), "Freigegeben und reserviert."), nil)
}

// BMOrderCancelWeb: POST /bm/order/cancel
func (h *Handler) BMOrderCancelWeb(w http.ResponseWriter, r *http.Request) {
	o, actor, ok := h.bmOrderPrep(w, r, func(o bmOrderRow) bool { return o.CanCancel })
	if !ok {
		return
	}
	if err := h.inv.BMCancelOrder(r.Context(), o.ID, actor); err != nil {
		bmOrderBack(w, r, o, "", err)
		return
	}
	bmOrderBack(w, r, o, tr(h.requestLang(r), "Bestellung storniert."), nil)
}

// BMOrderBookWeb: POST /bm/order/book – Umbuchung Zentrallager → Terminal-Lager.
func (h *Handler) BMOrderBookWeb(w http.ResponseWriter, r *http.Request) {
	if h.bmIsTerminal(r) {
		http.Error(w, "Am Terminal nicht möglich.", http.StatusForbidden)
		return
	}
	o, actor, ok := h.bmOrderPrep(w, r, func(o bmOrderRow) bool {
		// noch nicht freigegeben: wer am Zentrallager ausgeben darf, bekommt die Meldung
		return o.CanBook || (o.Status == inventory.BMOrderPending && h.hasPermRec(r, "bm.issue", "storage", o.Source))
	})
	if !ok {
		return
	}
	// jeder belastete Ort im Zentrallager braucht „ausgeben“
	err := h.inv.BMBookOrder(r.Context(), o.ID, actor, func(node string) (bool, error) { return h.bmNodeAllowed(r, node, []string{"bm.issue"}) })
	if err != nil {
		var short *inventory.BMOrderShortError
		if errors.As(err, &short) {
			err = errors.New(tr(h.requestLang(r), "Nicht genug Bestand im Bezugslager: von %s fehlen %s", short.Number, formatQty(short.Missing)))
		}
		bmOrderBack(w, r, o, "", err)
		return
	}
	h.bmAutoStore(r.Context(), o.Target)
	bmOrderBack(w, r, o, tr(h.requestLang(r), "Umbuchung gebucht."), nil)
}

// ── Min/Max-Automatik ─────────────────────────────────────────────────────────────────────────

// bmAutoStore prüft ein Lager (ist es kein Terminal-Lager, geschieht nichts).
func (h *Handler) bmAutoStore(ctx context.Context, node string) {
	if h.inv == nil || h.db == nil || !isUUIDString(node) {
		return
	}
	ctx = context.WithoutCancel(ctx)
	res, err := h.inv.BMAutoOrder(ctx, node, pdhSystemUserID)
	if err != nil {
		componentLog("bm").Error().Err(err).Str("lager", node).Msg("automatik-bestellung")
		return
	}
	h.bmOrderNotify(ctx, res, node, "")
}

// runBMAutoOrders: alle Terminal-Lager mit Mindestbeständen (erfasst jede Art der Buchung).
func (h *Handler) runBMAutoOrders(ctx context.Context) {
	stores, err := h.userIDList(ctx, `SELECT s.storage_node_id::text FROM bm_stores s WHERE s.source_node_id IS NOT NULL
		AND EXISTS (SELECT 1 FROM storage_part_levels l WHERE l.storage_node_id = s.storage_node_id) ORDER BY 1`)
	if err != nil {
		componentLog("bm").Error().Err(err).Msg("automatik-bestellung: terminal-lager laden")
		return
	}
	for _, s := range stores {
		h.bmAutoStore(ctx, s)
	}
}

// StartBMAutoOrders: jede Minute die Mindestbestände prüfen.
func (h *Handler) StartBMAutoOrders(ctx context.Context) {
	if h.db == nil || h.inv == nil {
		return
	}
	go func() {
		t := time.NewTicker(bmAutoEvery)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if h.maintSkip("bm-bestellung") {
					continue
				}
				runCtx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
				h.runBMAutoOrders(runCtx)
				cancel()
			}
		}
	}()
}

// ── Übersicht der Terminal-Lager ──────────────────────────────────────────────────────────────

// bmOvRow: ein Artikel eines Terminal-Lagers (Bestand samt Unterorten) gegen Min/Max.
// Partial: ein Teil des Bestands liegt in einem Unterlagerort, den die Person nicht sehen darf – dann ohne
// Bestand und Ampel.
type bmOvRow struct {
	Part, Unit, Stock, Open, Min, Max, State string
	Partial                                  bool
}

// bmOvPlace: Bestand an einem Unterlagerort.
type bmOvPlace struct{ Path, Part, Qty, Unit string }

type bmOvStore struct {
	Node, Path, Infra string
	Low               int
	Rows              []bmOvRow
	Places            []bmOvPlace
}

// bmOverview: die Terminal-Lager, an denen (oder an deren Bezugslager) die Person ausgeben, freigeben oder
// verwalten darf.
func (h *Handler) bmOverview(r *http.Request) ([]bmOvStore, error) {
	ctx := r.Context()
	rows, err := h.db.Query(ctx, `SELECT storage_node_id::text, COALESCE(source_node_id::text, ''), COALESCE(infrastructure_id::text, '') FROM bm_stores LIMIT 300`)
	if err != nil {
		return nil, err
	}
	type st struct{ node, source, infra string }
	var all []st
	for rows.Next() {
		var x st
		if err := rows.Scan(&x.node, &x.source, &x.infra); err != nil {
			rows.Close()
			return nil, err
		}
		all = append(all, x)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rights := h.bmOrderRights(r)
	at := func(node string) bool {
		return node != "" && (rights.has("bm.issue", node) || rights.has("bm.approve", node) || rights.has("bm.admin", node))
	}
	var out []bmOvStore
	var infra map[string]string
	var cs constructionSight
	for _, s := range all {
		if !at(s.node) && !at(s.source) {
			continue
		}
		paths, err := h.bmNodePaths(ctx, []string{s.node})
		if err != nil {
			return nil, err
		}
		o := bmOvStore{Node: s.node, Path: paths[s.node]}
		if s.infra != "" {
			if infra == nil {
				ar := h.actingRequest(r)
				infra, cs = infraPathByID(h.infraTreeFor(ar)), h.constructionSight(ar)
			}
			o.Infra = infra[s.infra]
			if cs.Locked(s.infra) {
				o.Infra = tr(h.requestLang(r), constructionNeutralName)
			}
		}
		if err := h.bmSnapshot(ctx, func(q bmQuerier) error {
			hidden, err := h.bmHiddenPlaces(ctx, q, rights, s.node)
			if err != nil {
				return err
			}
			if o.Rows, o.Low, err = h.bmOvRows(ctx, q, s.node, hidden); err != nil {
				return err
			}
			o.Places, err = h.bmOvPlaces(ctx, q, s.node, hidden)
			return err
		}); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

type bmQuerier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// bmSnapshot: Sichtbarkeit und Bestand aus demselben Datenstand (ein gerade verschobener Lagerort darf
// nicht an der Sperrliste vorbei in die Summe geraten).
func (h *Handler) bmSnapshot(ctx context.Context, fn func(bmQuerier) error) error {
	tx, err := h.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	return fn(tx)
}

// bmHiddenPlaces: Unterlagerorte einer anderen Abteilung, an denen die Person nicht ausgeben, freigeben oder
// verwalten darf. Ihr Bestand zählt in keiner Summe mit, die die Person sieht. Nie nil (SQL „= ANY“).
func (h *Handler) bmHiddenPlaces(ctx context.Context, q bmQuerier, rights *bmOrderRights, node string) ([]string, error) {
	rows, err := q.Query(ctx, inventory.BMSubtree(ctx)+`
		SELECT sub.id::text FROM sub LEFT JOIN storage_department d ON d.storage_node_id = sub.id
		WHERE sub.d > 0 AND COALESCE(d.department_id::text, '') <> COALESCE((SELECT department_id::text FROM storage_department WHERE storage_node_id = $1::uuid), '')`, node)
	if err != nil {
		return nil, err
	}
	var foreign []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		foreign = append(foreign, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := []string{}
	for _, id := range foreign {
		if !rights.has("bm.issue", id) && !rights.has("bm.approve", id) && !rights.has("bm.admin", id) {
			out = append(out, id)
		}
	}
	return out, nil
}

// bmOvRows: Artikel mit Min/Max oder sichtbarem Bestand am Lager; Zahl derer unter dem Minimum.
func (h *Handler) bmOvRows(ctx context.Context, q bmQuerier, node string, hidden []string) ([]bmOvRow, int, error) {
	rows, err := q.Query(ctx, inventory.BMSubtree(ctx)+`
		SELECT sp.part_number || ' · ' || sp.name, COALESCE(sp.unit, ''), COALESCE(b.qty, 0)::float8,
			COALESCE((SELECT SUM(i.qty) FROM bm_order_items i WHERE i.is_open AND i.part_id = sp.id AND i.target_node_id = $1::uuid), 0)::float8,
			l.min_qty::float8, l.max_qty::float8, COALESCE(b.hidden, false)
		FROM spare_parts sp
		LEFT JOIN (SELECT part_id, SUM(qty) FILTER (WHERE NOT storage_node_id = ANY($2::uuid[])) AS qty,
				bool_or(qty > 0 AND storage_node_id = ANY($2::uuid[])) AS hidden
			FROM spare_part_stock WHERE storage_node_id IN (SELECT id FROM sub) GROUP BY part_id) b ON b.part_id = sp.id
		LEFT JOIN storage_part_levels l ON l.part_id = sp.id AND l.storage_node_id = $1::uuid
		WHERE l.part_id IS NOT NULL OR b.qty > 0
		ORDER BY (l.min_qty IS NULL), sp.name, sp.id LIMIT 300`, node, hidden)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []bmOvRow
	low := 0
	for rows.Next() {
		var x bmOvRow
		var stock, open float64
		var mn, mx *float64
		if err := rows.Scan(&x.Part, &x.Unit, &stock, &open, &mn, &mx, &x.Partial); err != nil {
			return nil, 0, err
		}
		if !x.Partial {
			x.Stock = formatQty(stock)
		}
		if open > 0 {
			x.Open = formatQty(open)
		}
		if mn != nil && mx != nil {
			x.Min, x.Max = formatQty(*mn), formatQty(*mx)
			if !x.Partial {
				x.State = bmLevelState(stock, *mn, *mx)
			}
			if x.State == "low" {
				low++
			}
		}
		out = append(out, x)
	}
	return out, low, rows.Err()
}

// bmOvPlaces: Bestand je Unterlagerort, ohne die verborgenen Orte.
func (h *Handler) bmOvPlaces(ctx context.Context, q bmQuerier, node string, hidden []string) ([]bmOvPlace, error) {
	rows, err := q.Query(ctx, inventory.BMSubtree(ctx)+`
		SELECT s.storage_node_id::text, sp.part_number || ' · ' || sp.name, s.qty::float8, COALESCE(sp.unit, '')
		FROM spare_part_stock s JOIN sub ON sub.id = s.storage_node_id AND sub.d > 0 JOIN spare_parts sp ON sp.id = s.part_id
		WHERE s.qty > 0 AND NOT s.storage_node_id = ANY($2::uuid[]) ORDER BY s.storage_node_id, sp.name LIMIT 500`, node, hidden)
	if err != nil {
		return nil, err
	}
	var out []bmOvPlace
	var ids []string
	for rows.Next() {
		var p bmOvPlace
		var id string
		var q float64
		if err := rows.Scan(&id, &p.Part, &q, &p.Unit); err != nil {
			rows.Close()
			return nil, err
		}
		p.Qty = formatQty(q)
		out, ids = append(out, p), append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	paths, err := h.bmNodePaths(ctx, ids)
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i].Path = paths[ids[i]]
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

// ── Kiosk: Art „Bestellung“ ───────────────────────────────────────────────────────────────────

// bmHasSource: ist der Ort ein Terminal-Lager mit Bezugslager?
func (h *Handler) bmHasSource(ctx context.Context, node string) bool {
	var ok bool
	_ = h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM bm_stores WHERE storage_node_id = NULLIF($1, '')::uuid AND source_node_id IS NOT NULL)`, node).Scan(&ok)
	return ok
}

// bmKioskOrderTiles: Schritt 2 der Bestellung – Artikel mit Min/Max am Terminal-Lager zuerst, dazu alles, was
// im Bezugslager liegt. Bestellen geht auch, wenn gerade nichts da ist.
func (h *Handler) bmKioskOrderTiles(r *http.Request, d *BMData, k *bmKiosk, fail func(string, error)) {
	ctx := r.Context()
	if err := h.bmSnapshot(ctx, func(q bmQuerier) error { return h.bmOrderTiles(r, q, d, k) }); err != nil {
		fail("artikel laden", err)
	}
}

func (h *Handler) bmOrderTiles(r *http.Request, q bmQuerier, d *BMData, k *bmKiosk) error {
	ctx := r.Context()
	hidden, err := h.bmHiddenPlaces(ctx, q, h.bmOrderRights(r), d.Stelle)
	if err != nil {
		return err
	}
	args := []any{d.Stelle, hidden}
	cond := ""
	if k.Search != "" {
		args = append(args, "%"+escapeLike(k.Search)+"%")
		cond = ` AND (sp.part_number ILIKE $3 OR sp.name ILIKE $3)`
	}
	lang := h.requestLang(r)
	rows, err := q.Query(ctx, inventory.BMSubtree(ctx)+`, src AS (
			SELECT source_node_id AS id, 0 AS d FROM bm_stores WHERE storage_node_id = $1::uuid
			UNION ALL
			SELECT c.id, src.d + 1 FROM storage_nodes c JOIN src ON c.parent_id = src.id WHERE c.active AND src.d < 50 AND c.id <> $1::uuid)
		SELECT sp.id::text, sp.part_number, sp.name, COALESCE(sp.unit, ''), sp.price::float8, COALESCE(sp.description, ''), l.min_qty IS NOT NULL,
			COALESCE((SELECT SUM(s.qty) FROM spare_part_stock s WHERE s.part_id = sp.id AND s.storage_node_id IN (SELECT id FROM sub) AND NOT s.storage_node_id = ANY($2::uuid[])), 0)::float8,
			EXISTS (SELECT 1 FROM spare_part_stock s WHERE s.part_id = sp.id AND s.qty > 0 AND s.storage_node_id IN (SELECT id FROM sub) AND s.storage_node_id = ANY($2::uuid[]))
		FROM spare_parts sp
		LEFT JOIN storage_part_levels l ON l.part_id = sp.id AND l.storage_node_id = $1::uuid
		WHERE sp.active AND (l.part_id IS NOT NULL OR EXISTS (SELECT 1 FROM spare_part_stock s WHERE s.part_id = sp.id AND s.qty > 0 AND s.storage_node_id IN (SELECT id FROM src)))`+cond+`
		ORDER BY (l.min_qty IS NULL), sp.name, sp.id LIMIT 300`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	shown := map[string]bool{}
	for rows.Next() {
		var t bmKTile
		var price, qty float64
		var desc string
		var level, partial bool
		if err := rows.Scan(&t.ID, &t.Number, &t.Name, &t.Unit, &price, &desc, &level, &qty, &partial); err != nil {
			return err
		}
		_, img := splitPartImage(desc)
		t.Image, t.Key, t.Price = bmImageOK(img), "q_"+t.ID, formatMoney(price)
		t.QtyText = tr(lang, "im Terminal-Lager") + ": " + formatQty(qty)
		if partial {
			t.QtyText = tr(lang, "im Terminal-Lager") + ": " + tr(lang, "nicht vollständig sichtbar")
		}
		t.Value = k.Basket[t.Key]
		shown[t.Key] = true
		if level && k.Search == "" {
			k.Top = append(k.Top, t)
		} else {
			k.All = append(k.All, t)
		}
	}
	for key, v := range k.Basket {
		if strings.HasPrefix(key, "q_") && !shown[key] {
			k.Hidden = append(k.Hidden, bmKHidden{key, v})
		}
	}
	sort.Slice(k.Hidden, func(i, j int) bool { return k.Hidden[i].Name < k.Hidden[j].Name })
	return rows.Err()
}
