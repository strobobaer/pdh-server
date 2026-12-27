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

	"github.com/jackc/pgx/v5"

	"pdh/internal/modules/inventory"
)

// Betriebsmittel-Lager (0.82.136, Teil 2): ein kleines Lager in der Abteilung des Terminals mit
// Mindest- und Höchstbestand je Artikel (storage_part_levels), Bezugs-Ausgabestelle (Zentrallager) und
// dem Schalter „Freigabe nötig“ (bm_stores), dazu die Terminalfunktion „Betriebsmittel-Lager“ (fn_bm):
// das Terminal gibt aus seinem Lager aus, nimmt zurück und bestellt (Teil 3).
//
//	POST /bm/store          Lagerort als Terminal-Lager festlegen oder ändern (bm.admin am Ort)
//	POST /bm/store/delete   Terminal-Lager aufheben (nicht mit offenen Aufträgen)
//	POST /bm/levels         Mindest- und Höchstbestand eines Artikels am Terminal-Lager (leer = löschen)
//	POST /bm/terminal       Terminal einem Terminal-Lager zuordnen
//
// Am Terminal (Systembenutzer) gilt: nur mit Schalter fn_bm, nur das zugeordnete Terminal-Lager, nur
// Ausgeben, Zurücknehmen und Bestellen; als Buchender steht die Person mit der Karte (wie „Material
// buchen“), in der Betriebsart „nur mit Karte“ geht es nur mit Karte.

// bmTerminalNode: das Terminal-Lager des Terminal-Benutzers ("" = keines).
func (h *Handler) bmTerminalNode(ctx context.Context, uid string) string {
	var n string
	_ = h.db.QueryRow(ctx, `SELECT COALESCE(bm_node_id::text, '') FROM terminal_settings WHERE user_id = $1::uuid`, uid).Scan(&n)
	return n
}

// bmTerminalActor: wer bucht am Terminal? Die Person mit der Karte; ohne Karte der Terminal-Benutzer, wenn die
// Betriebsart es erlaubt. ok=false: Funktion aus, kein Terminal-Lager oder Karte nötig.
func (h *Handler) bmTerminalActor(r *http.Request) (string, bool) {
	u := getUser(r)
	if u == nil || !u.IsSystemUser || h.db == nil {
		return "", false
	}
	set, _, err := h.terminalFunctions(r.Context(), u.ID)
	if err != nil || !set["bm"].Enabled || h.bmTerminalNode(r.Context(), u.ID) == "" {
		return "", false
	}
	if h.terminalDeviceSession(r) {
		if p, err := h.cardSessionPerson(r.Context(), u.ID); err == nil && p != nil {
			return p.ID, true
		}
	}
	if h.terminalVorgaengeModus(r.Context(), u.ID) != vorgModusOhneKarte {
		return "", false // Karte nötig
	}
	return u.ID, true
}

// bmTerminalUID: das Terminal, an dem gebucht wird (Systembenutzer oder Testansicht), sonst "".
func (h *Handler) bmTerminalUID(r *http.Request) string {
	if u := getUser(r); u != nil && u.IsSystemUser {
		return u.ID
	}
	if v := h.testView(r); v != nil {
		return v.TermID
	}
	return ""
}

// bmIsTerminal: Terminal (oder seine Testansicht) – dort gibt es nur Ausgabe, Rückgabe und Bestellung.
func (h *Handler) bmIsTerminal(r *http.Request) bool {
	return h.bmTerminalUID(r) != ""
}

// bmTerminalOpen: Schalter „Betriebsmittel-Lager“ an und ein Terminal-Lager zugeordnet.
func (h *Handler) bmTerminalOpen(ctx context.Context, uid string) bool {
	set, _, err := h.terminalFunctions(ctx, uid)
	return err == nil && set["bm"].Enabled && h.bmTerminalNode(ctx, uid) != ""
}

type bmStoreRow struct {
	Node, Path, Source, SourcePath, Infra, InfraPath string
	Approval                                         bool
	Terminals                                        string
}

type bmLevelRow struct {
	PartID, Number, Name, Unit, Min, Max, Stock, State string
}

type bmTerminalRow struct {
	UserID, Name, Node string
	Enabled            bool
}

// bmExtraTabs: zusätzliche Reiter und ob sie allein den Zugang zur Seite erlauben.
func (h *Handler) bmExtraTabs(r *http.Request) ([]bmTab, bool) {
	var t []bmTab
	if h.bmIsTerminal(r) {
		return t, false
	}
	canAdmin, canApprove, canIssue := h.hasPerm(r, "bm.admin"), h.hasPerm(r, "bm.approve"), h.hasPerm(r, "bm.issue")
	orders := canAdmin || canApprove || canIssue || h.hasPerm(r, "bm.order")
	if !orders { // Anlagenverantwortliche ohne Betriebsmittelrecht
		list, err := h.bmOrders(r, "", false)
		if err != nil {
			componentLog("bm").Error().Err(err).Msg("bestellungen laden")
		}
		orders = len(list) > 0
	}
	if orders {
		t = append(t, bmTab{"bestellungen", "Bestellungen", "ti-truck-delivery"})
	}
	if canAdmin || canApprove || canIssue {
		t = append(t, bmTab{"uebersicht", "Übersicht", "ti-chart-bar"})
	}
	if canAdmin {
		t = append(t, bmTab{"lager", "Terminal-Lager", "ti-building-store"})
	}
	return t, len(t) > 0
}

// bmLagerData: Daten des Reiters „Terminal-Lager“ (BMData.Extra).
type bmLagerData struct {
	Stores    []bmStoreRow
	Store     *bmStoreRow
	Levels    []bmLevelRow
	Sources   []partnerOption
	Terminals []bmTerminalRow
	Free      []partnerOption // Lagerorte, die noch kein Terminal-Lager sind
}

// bmExtraLoad lädt die Daten der zusätzlichen Reiter.
func (h *Handler) bmExtraLoad(r *http.Request, d *BMData, fail func(string, error)) {
	switch d.Tab {
	case "bestellungen":
		var err error
		if d.Orders, err = h.bmOrders(r, "", false); err != nil {
			fail("bestellungen laden", err)
		}
		if d.OrdersDone, err = h.bmOrders(r, "", true); err != nil {
			fail("abgeschlossene bestellungen laden", err)
		}
		return
	case "uebersicht":
		var err error
		if d.Overview, err = h.bmOverview(r); err != nil {
			fail("übersicht der terminal-lager laden", err)
		}
		return
	}
	if d.Tab != "lager" || !h.hasPerm(r, "bm.admin") {
		return
	}
	ctx := r.Context()
	x := &bmLagerData{}
	d.Extra = x
	nodes, err := h.bmNodes(r)
	if err != nil {
		fail("lagerorte laden", err)
		return
	}
	paths := map[string]string{}
	var editable []string
	for _, n := range nodes {
		paths[n.ID] = n.Path
		if n.CanEdit {
			editable = append(editable, n.ID)
		}
	}
	rows, err := h.db.Query(ctx, `SELECT s.storage_node_id::text, COALESCE(s.source_node_id::text, ''), s.approval_required, COALESCE(s.infrastructure_id::text, ''),
		COALESCE((SELECT string_agg(TRIM(u.first_name || ' ' || u.last_name), ', ' ORDER BY u.last_name) FROM terminal_settings ts JOIN users u ON u.id = ts.user_id WHERE ts.bm_node_id = s.storage_node_id), '')
		FROM bm_stores s WHERE s.storage_node_id = ANY($1::uuid[])`, editable)
	if err != nil {
		fail("terminal-lager laden", err)
		return
	}
	defer rows.Close()
	isStore := map[string]bool{}
	for rows.Next() {
		var s bmStoreRow
		if err := rows.Scan(&s.Node, &s.Source, &s.Approval, &s.Infra, &s.Terminals); err != nil {
			fail("terminal-lager lesen", err)
			return
		}
		s.Path = paths[s.Node]
		isStore[s.Node] = true
		x.Stores = append(x.Stores, s)
	}
	rows.Close()
	sort.Slice(x.Stores, func(i, j int) bool { return x.Stores[i].Path < x.Stores[j].Path })
	for _, n := range nodes {
		if n.CanEdit && !isStore[n.ID] {
			x.Free = append(x.Free, partnerOption{Value: n.ID, Label: n.Path})
		}
	}
	d.Anlagen = h.bmAnlagen(r)
	infra := map[string]string{}
	for _, a := range d.Anlagen {
		infra[a.Value] = a.Label
	}
	src, _, _ := h.bmStellenFor(r, "bm.admin")
	x.Sources = src
	srcPath := map[string]string{}
	for _, o := range src {
		srcPath[o.Value] = o.Label
	}
	cs := h.constructionSight(h.actingRequest(r))
	for i := range x.Stores {
		s := &x.Stores[i]
		s.InfraPath = infra[s.Infra]
		if cs.Locked(s.Infra) {
			s.InfraPath = tr(h.requestLang(r), constructionNeutralName)
		}
		s.SourcePath = srcPath[s.Source]
	}
	sel := r.URL.Query().Get("store")
	for i := range x.Stores {
		if x.Stores[i].Node == sel {
			x.Store = &x.Stores[i]
		}
	}
	if x.Store == nil && len(x.Stores) > 0 {
		x.Store = &x.Stores[0]
	}
	if x.Store != nil {
		lv, err := h.bmLevels(ctx, x.Store.Node)
		if err != nil {
			fail("mindest- und höchstbestand laden", err)
		}
		x.Levels = lv
		parts, err := h.bmPartSearch(ctx, d.PartsQ)
		if err != nil {
			fail("teile suchen", err)
		}
		d.Parts = parts
	}
	trs, err := h.db.Query(ctx, `SELECT u.id::text, TRIM(u.first_name || ' ' || u.last_name), COALESCE(ts.bm_node_id::text, ''), COALESCE(ts.fn_bm, false)
		FROM users u LEFT JOIN terminal_settings ts ON ts.user_id = u.id WHERE u.is_system_user AND u.active ORDER BY 2 LIMIT 200`)
	if err != nil {
		fail("terminals laden", err)
		return
	}
	defer trs.Close()
	for trs.Next() {
		var t bmTerminalRow
		if trs.Scan(&t.UserID, &t.Name, &t.Node, &t.Enabled) == nil {
			x.Terminals = append(x.Terminals, t)
		}
	}
}

// bmLevels: Mindest- und Höchstbestand je Artikel am Terminal-Lager, mit dem Bestand und dem Zustand
// (low = unter Minimum, high = über Maximum, ok).
func (h *Handler) bmLevels(ctx context.Context, node string) ([]bmLevelRow, error) {
	rows, err := h.db.Query(ctx, inventory.BMSubtree(ctx)+` SELECT sp.id::text, sp.part_number, sp.name, COALESCE(sp.unit, ''), l.min_qty::float8, l.max_qty::float8,
			COALESCE((SELECT SUM(s.qty) FROM spare_part_stock s WHERE s.part_id = l.part_id AND s.storage_node_id IN (SELECT id FROM sub)), 0)::float8
		FROM storage_part_levels l JOIN spare_parts sp ON sp.id = l.part_id
		WHERE l.storage_node_id = $1::uuid ORDER BY sp.name LIMIT 500`, node)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []bmLevelRow
	for rows.Next() {
		var x bmLevelRow
		var mn, mx, st float64
		if err := rows.Scan(&x.PartID, &x.Number, &x.Name, &x.Unit, &mn, &mx, &st); err != nil {
			return nil, err
		}
		x.Min, x.Max, x.Stock, x.State = formatQty(mn), formatQty(mx), formatQty(st), bmLevelState(st, mn, mx)
		out = append(out, x)
	}
	return out, rows.Err()
}

// bmLevelState: low = unter dem Mindestbestand, high = über dem Höchstbestand, sonst ok.
func bmLevelState(stock, min, max float64) string {
	switch {
	case stock < min:
		return "low"
	case stock > max:
		return "high"
	}
	return "ok"
}

// ── Schreibende Wege (bm.admin am Lagerort) ────────────────────────────────────────────────────

func (h *Handler) bmAdminForm(w http.ResponseWriter, r *http.Request) (node string, ok bool) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Ungültige Eingabe.", http.StatusBadRequest)
		return "", false
	}
	node = strings.ToLower(strings.TrimSpace(r.FormValue("node")))
	if h.bmIsTerminal(r) || !isUUIDString(node) || !h.hasPermRec(r, "bm.admin", "storage", node) {
		http.Error(w, "Keine Berechtigung.", http.StatusForbidden)
		return "", false
	}
	return node, true
}

func bmBackLager(w http.ResponseWriter, r *http.Request, node, msg string, err error) {
	keep := url.Values{"tab": {"lager"}}
	if isUUIDString(node) {
		keep.Set("store", node)
	}
	bmBack(w, r, keep, msg, err)
}

// BMStoreWeb: POST /bm/store
func (h *Handler) BMStoreWeb(w http.ResponseWriter, r *http.Request) {
	node, ok := h.bmAdminForm(w, r)
	if !ok {
		return
	}
	lang := h.requestLang(r)
	source := strings.ToLower(strings.TrimSpace(r.FormValue("source")))
	infra := strings.ToLower(strings.TrimSpace(r.FormValue("anlage")))
	approval := r.FormValue("approval") == "1"
	if source != "" && (!isUUIDString(source) || source == node) {
		bmBackLager(w, r, node, "", errors.New(tr(lang, "Das Bezugslager ist ungültig.")))
		return
	}
	if infra != "" && !isUUIDString(infra) {
		bmBackLager(w, r, node, "", errors.New(tr(lang, "Die Anlage gibt es nicht.")))
		return
	}
	ctx := r.Context()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		bmBackLager(w, r, node, "", err)
		return
	}
	defer tx.Rollback(ctx)
	// Zuerst die Zeile des Lagerorts sperren (gleiche Reihenfolge wie Aufheben, auch ohne bm_stores-Zeile), erst
	// dann lesen, ob er schon Terminal-Lager ist und ob er vorher Ausgabestelle war.
	// Der eigene Ort (FOR UPDATE) und das Bezugslager (FOR SHARE) werden immer nach Kennung geordnet gesperrt:
	// Speichern A→B und B→A gleichzeitig verklemmt sich so nicht.
	var wasPoint, nodeOK, srcPoint, nodeLoc bool
	ids := []string{node}
	if source != "" {
		ids = append(ids, source)
		sort.Strings(ids)
	}
	for _, id := range ids {
		if id == node {
			nodeOK = tx.QueryRow(ctx, `SELECT issue_point, type = 'lagerort' FROM storage_nodes WHERE id = $1::uuid AND active FOR UPDATE`, id).Scan(&wasPoint, &nodeLoc) == nil
		} else {
			// Bezugsstelle gemeinsam sperren: Aufheben (nimmt die Zeile ausschließlich) wartet, bis diese
			// Verweisung festgeschrieben ist und lässt die Stelle dann als Bezugslager stehen.
			_ = tx.QueryRow(ctx, `SELECT issue_point AND active AND type = 'lagerort' FROM storage_nodes WHERE id = $1::uuid FOR SHARE`, id).Scan(&srcPoint)
		}
	}
	if !nodeOK {
		bmBackLager(w, r, node, "", errors.New(tr(lang, "Der Lagerort ist kein Terminal-Lager.")))
		return
	}
	if !nodeLoc { // das Terminal-Lager ist eine Ausgabestelle und muss wie jede ein Lagerort sein
		bmBackLager(w, r, node, "", errors.New(tr(lang, "Eine Ausgabestelle muss ein Lagerort sein (kein Regal, Fach oder Platz).")))
		return
	}
	var exists, made bool
	err = tx.QueryRow(ctx, `SELECT true, made_issue_point FROM bm_stores WHERE storage_node_id = $1::uuid FOR UPDATE`, node).Scan(&exists, &made)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		bmBackLager(w, r, node, "", err)
		return
	}
	if source != "" {
		if !srcPoint {
			bmBackLager(w, r, node, "", errors.New(tr(lang, "Das Bezugslager muss eine Ausgabestelle sein.")))
			return
		}
	}
	if infra != "" {
		var n int
		if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM infrastructure WHERE id = $1::uuid`, infra).Scan(&n); err != nil || n == 0 {
			bmBackLager(w, r, node, "", errors.New(tr(lang, "Die Anlage gibt es nicht.")))
			return
		}
	}
	// Anlage im Bau (B2): eine gesperrte Anlage weder eintragen noch ersetzen
	var oldInfra string
	if err := tx.QueryRow(ctx, `SELECT COALESCE(infrastructure_id::text, '') FROM bm_stores WHERE storage_node_id = $1::uuid`, node).Scan(&oldInfra); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		bmBackLager(w, r, node, "", err)
		return
	}
	if cs := h.constructionSight(r); cs.Locked(oldInfra) || cs.Locked(infra) {
		bmBackLager(w, r, node, "", errors.New(msgConstructionLocked))
		return
	}
	// issue_point merken: war der Lagerort vorher keine Ausgabestelle, nimmt „Aufheben“ es wieder zurück
	made = made || (!exists && !wasPoint)
	if _, err := tx.Exec(ctx, `UPDATE storage_nodes SET issue_point = true WHERE id = $1::uuid`, node); err != nil {
		bmBackLager(w, r, node, "", err)
		return
	}
	if _, err := tx.Exec(ctx, `INSERT INTO bm_stores (storage_node_id, source_node_id, approval_required, infrastructure_id, made_issue_point)
		VALUES ($1::uuid, NULLIF($2, '')::uuid, $3, NULLIF($4, '')::uuid, $5)
		ON CONFLICT (storage_node_id) DO UPDATE SET source_node_id = EXCLUDED.source_node_id, approval_required = EXCLUDED.approval_required,
			infrastructure_id = EXCLUDED.infrastructure_id, made_issue_point = bm_stores.made_issue_point OR EXCLUDED.made_issue_point`,
		node, source, approval, infra, made); err != nil {
		bmBackLager(w, r, node, "", err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		bmBackLager(w, r, node, "", err)
		return
	}
	h.bmAutoStore(ctx, node)
	bmBackLager(w, r, node, tr(lang, "Gespeichert."), nil)
}

// BMStoreDeleteWeb: POST /bm/store/delete – nicht mit offenen Aufträgen. Löst alle Zuordnungen und
// Mindest-/Höchstbestände und nimmt „Ausgabestelle“ zurück, wenn erst das Terminal-Lager sie gesetzt hat.
func (h *Handler) BMStoreDeleteWeb(w http.ResponseWriter, r *http.Request) {
	node, ok := h.bmAdminForm(w, r)
	if !ok {
		return
	}
	lang := h.requestLang(r)
	ctx := r.Context()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		bmBackLager(w, r, node, "", err)
		return
	}
	defer tx.Rollback(ctx)
	// gleiche Sperrreihenfolge wie BMStoreWeb: erst der Lagerort, dann sein Terminal-Lager
	if _, err := tx.Exec(ctx, `SELECT 1 FROM storage_nodes WHERE id = $1::uuid FOR UPDATE`, node); err != nil {
		bmBackLager(w, r, node, "", err)
		return
	}
	var made bool
	var oldInfra string
	if err := tx.QueryRow(ctx, `SELECT made_issue_point, COALESCE(infrastructure_id::text, '') FROM bm_stores WHERE storage_node_id = $1::uuid FOR UPDATE`, node).Scan(&made, &oldInfra); err != nil {
		bmBackLager(w, r, node, "", errors.New(tr(lang, "Der Lagerort ist kein Terminal-Lager.")))
		return
	}
	if h.constructionSight(r).Locked(oldInfra) {
		bmBackLager(w, r, node, "", errors.New(msgConstructionLocked))
		return
	}
	var open int
	_ = tx.QueryRow(ctx, `SELECT COUNT(*) FROM bm_orders WHERE target_node_id = $1::uuid AND status IN ('pending', 'released')`, node).Scan(&open)
	if open > 0 {
		bmBackLager(w, r, node, "", errors.New(tr(lang, "Es gibt noch offene Aufträge für dieses Lager.")))
		return
	}
	for _, q := range []string{
		`UPDATE terminal_settings SET bm_node_id = NULL WHERE bm_node_id = $1::uuid`,
		`DELETE FROM storage_part_levels WHERE storage_node_id = $1::uuid`,
		`DELETE FROM bm_stores WHERE storage_node_id = $1::uuid`,
	} {
		if _, err := tx.Exec(ctx, q, node); err != nil {
			bmBackLager(w, r, node, "", err)
			return
		}
	}
	if made { // nicht, wenn das Lager Bezugslager eines anderen Terminal-Lagers ist
		if _, err := tx.Exec(ctx, `UPDATE storage_nodes SET issue_point = false WHERE id = $1::uuid
			AND NOT EXISTS (SELECT 1 FROM bm_stores WHERE source_node_id = $1::uuid)`, node); err != nil {
			bmBackLager(w, r, node, "", err)
			return
		}
	}
	if err := tx.Commit(ctx); err != nil {
		bmBackLager(w, r, node, "", err)
		return
	}
	bmBackLager(w, r, "", tr(lang, "Terminal-Lager aufgehoben."), nil)
}

// BMLevelsWeb: POST /bm/levels – Mindest- und Höchstbestand (beide leer = löschen).
func (h *Handler) BMLevelsWeb(w http.ResponseWriter, r *http.Request) {
	node, ok := h.bmAdminForm(w, r)
	if !ok {
		return
	}
	lang := h.requestLang(r)
	part := strings.ToLower(strings.TrimSpace(r.FormValue("part")))
	if !isUUIDString(part) {
		bmBackLager(w, r, node, "", errors.New(tr(lang, "Das Teil gibt es nicht.")))
		return
	}
	mnS, mxS := strings.TrimSpace(r.FormValue("min")), strings.TrimSpace(r.FormValue("max"))
	var mn, mx float64
	clear := mnS == "" && mxS == ""
	if !clear {
		var err1, err2 error
		mn, err1 = parseQty(mnS)
		mx, err2 = parseQty(mxS)
		if err1 != nil || err2 != nil || !(mn >= 0) || !(mx > 0) || mx < mn || mx > 1_000_000 {
			bmBackLager(w, r, node, "", errors.New(tr(lang, "Bitte Mindest- und Höchstbestand angeben (Höchstbestand größer als 0 und nicht unter dem Mindestbestand).")))
			return
		}
	}
	ctx := r.Context()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		bmBackLager(w, r, node, "", err)
		return
	}
	defer tx.Rollback(ctx)
	// gemeinsame Sperre mit „Aufheben“ (das nimmt FOR UPDATE auf derselben Zeile)
	var one int
	if err := tx.QueryRow(ctx, `SELECT 1 FROM bm_stores WHERE storage_node_id = $1::uuid FOR KEY SHARE`, node).Scan(&one); err != nil {
		bmBackLager(w, r, node, "", errors.New(tr(lang, "Der Lagerort ist kein Terminal-Lager.")))
		return
	}
	if clear {
		if _, err := tx.Exec(ctx, `DELETE FROM storage_part_levels WHERE part_id = $1::uuid AND storage_node_id = $2::uuid`, part, node); err != nil {
			bmBackLager(w, r, node, "", err)
			return
		}
	} else {
		tag, err := tx.Exec(ctx, `INSERT INTO storage_part_levels (part_id, storage_node_id, min_qty, max_qty)
			SELECT id, $2::uuid, $3, $4 FROM spare_parts WHERE id = $1::uuid AND active
			ON CONFLICT (part_id, storage_node_id) DO UPDATE SET min_qty = EXCLUDED.min_qty, max_qty = EXCLUDED.max_qty, updated_at = NOW()`,
			part, node, mn, mx)
		if err != nil || tag.RowsAffected() == 0 {
			bmBackLager(w, r, node, "", errors.New(tr(lang, "Das Teil gibt es nicht.")))
			return
		}
	}
	if err := tx.Commit(ctx); err != nil {
		bmBackLager(w, r, node, "", err)
		return
	}
	h.bmAutoStore(ctx, node)
	bmBackLager(w, r, node, tr(lang, "Gespeichert."), nil)
}

// bmMayAdminTerminal: darf die Person das Terminal (Systembenutzer) verwalten? bm.admin in dessen Abteilung,
// ohne Abteilung nur mit dem Recht überall.
func (h *Handler) bmMayAdminTerminal(r *http.Request, termUser string) bool {
	var dept string
	if err := h.db.QueryRow(r.Context(), `SELECT COALESCE(department_id::text, '') FROM users WHERE id = $1::uuid AND is_system_user`, termUser).Scan(&dept); err != nil {
		return false
	}
	if dept == "" {
		return h.hasPermEverywhere(r, "bm.admin")
	}
	return h.hasPermIn(r, "bm.admin", []string{dept})
}

// BMTerminalWeb: POST /bm/terminal – ein Terminal einem Terminal-Lager zuordnen (node leer = lösen).
// bm.admin ist nötig am bisherigen und am neuen Lager sowie in der Abteilung des Terminals.
func (h *Handler) BMTerminalWeb(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Ungültige Eingabe.", http.StatusBadRequest)
		return
	}
	lang := h.requestLang(r)
	user := strings.ToLower(strings.TrimSpace(r.FormValue("user")))
	node := strings.ToLower(strings.TrimSpace(r.FormValue("node")))
	if h.bmIsTerminal(r) || !isUUIDString(user) || (node != "" && !isUUIDString(node)) || !h.hasPerm(r, "bm.admin") || !h.bmMayAdminTerminal(r, user) {
		http.Error(w, "Keine Berechtigung.", http.StatusForbidden)
		return
	}
	ctx := r.Context()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		bmBackLager(w, r, node, "", err)
		return
	}
	defer tx.Rollback(ctx)
	if node != "" { // Terminal-Lager sperren (gemeinsam mit „Aufheben“)
		var one int
		if err := tx.QueryRow(ctx, `SELECT 1 FROM bm_stores WHERE storage_node_id = $1::uuid FOR KEY SHARE`, node).Scan(&one); err != nil {
			http.Error(w, "Keine Berechtigung.", http.StatusForbidden)
			return
		}
		if !h.hasPermRec(r, "bm.admin", "storage", node) {
			http.Error(w, "Keine Berechtigung.", http.StatusForbidden)
			return
		}
	}
	// Die Zeile des Terminal-Benutzers sperren, damit auch die erste Zuordnung (noch ohne terminal_settings-Zeile)
	// serialisiert ist; erst danach die bisherige Zuordnung lesen und prüfen.
	var lockedUser string
	if err := tx.QueryRow(ctx, `SELECT id::text FROM users WHERE id = $1::uuid AND is_system_user FOR UPDATE`, user).Scan(&lockedUser); err != nil {
		bmBackLager(w, r, node, "", errors.New(tr(lang, "Das Terminal gibt es nicht.")))
		return
	}
	var old string
	_ = tx.QueryRow(ctx, `SELECT COALESCE(bm_node_id::text, '') FROM terminal_settings WHERE user_id = $1::uuid`, user).Scan(&old)
	if old != "" && !h.hasPermRec(r, "bm.admin", "storage", old) {
		http.Error(w, "Keine Berechtigung.", http.StatusForbidden)
		return
	}
	if err := bmAssignTerminal(ctx, tx, user, node); err != nil {
		bmBackLager(w, r, node, "", errors.New(tr(lang, "Das Terminal gibt es nicht.")))
		return
	}
	if err := tx.Commit(ctx); err != nil {
		bmBackLager(w, r, node, "", err)
		return
	}
	bmBackLager(w, r, node, tr(lang, "Gespeichert."), nil)
}

func bmAssignTerminal(ctx context.Context, tx pgx.Tx, user, node string) error {
	if _, err := tx.Exec(ctx, `INSERT INTO terminal_settings (user_id) SELECT id FROM users WHERE id = $1::uuid AND is_system_user ON CONFLICT (user_id) DO NOTHING`, user); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `UPDATE terminal_settings SET bm_node_id = NULLIF($2, '')::uuid, updated_at = NOW() WHERE user_id = $1::uuid`, user, node)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("terminal %s", strconv.Quote(user))
	}
	return nil
}

// bmTerminalCardPerson: am Terminal mit Kartensitzung die Person mit der Karte (der Empfänger steht dann fest),
// sonst "".
func (h *Handler) bmTerminalCardPerson(r *http.Request) string {
	if v := h.testView(r); v != nil { // Testansicht: die angemeldete Person ist die Karteninhaberin
		if h.bmTerminalOpen(r.Context(), v.TermID) {
			return v.Person.ID
		}
		return ""
	}
	u := getUser(r)
	if u == nil || !u.IsSystemUser {
		return ""
	}
	if a, ok := h.bmTerminalActor(r); ok && a != u.ID {
		return a
	}
	return ""
}

// BMPersonWeb: POST /bm/person – Person über Namen oder Karte suchen. Die Kartennummer geht nur im
// Formularkörper mit, nie in die Adresse; zurück geht es mit der Kennung der Person.
func (h *Handler) BMPersonWeb(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Ungültige Eingabe.", http.StatusBadRequest)
		return
	}
	if _, ok := h.bmActor(r); !ok || (!h.bmIsTerminal(r) && !h.hasPerm(r, "bm.issue") && !h.hasPerm(r, "bm.order")) || h.bmTerminalCardPerson(r) != "" {
		http.Error(w, "Keine Berechtigung.", http.StatusForbidden)
		return
	}
	lang := h.requestLang(r)
	keep := url.Values{"tab": {r.FormValue("tab")}}
	if s := strings.ToLower(strings.TrimSpace(r.FormValue("stelle"))); isUUIDString(s) {
		keep.Set("stelle", s)
	}
	if keep.Get("tab") == "start" { // Kiosk: Art, Korb und Ziel bleiben erhalten, die Karte nie
		for _, k := range []string{"mode", "kst", "anlage", "abholung"} {
			if v := strings.TrimSpace(r.FormValue(k)); v != "" {
				keep.Set(k, v)
			}
		}
		keep.Set("step", "3")
		if r.FormValue("step") == "2" { // Rückgabe: die Person wird vor den Artikeln gewählt
			keep.Set("step", "2")
		}
		for k, v := range bmBasket(r.Form) {
			keep.Set(k, v)
		}
		for k, v := range bmPlaceSel(r.Form) {
			keep.Set(k, v)
		}
		for k, v := range bmDues(r.Form) {
			keep[k] = []string{v}
		}
	}
	if karte := truncateRunes(strings.TrimSpace(r.FormValue("karte")), 60); karte != "" {
		// Ort, Bremse je Absender und Nachschlagen in einer Prüfung (auth_check.go)
		out := h.checkCard(r, karte, "bm-person")
		if !out.OK || out.User == nil || out.User.IsSystemUser {
			msg := tr(lang, "Die Karte ist keiner Person zugeordnet.")
			if out.Place() || out.Blocked() || out.Down() {
				msg = out.Text(lang)
			}
			bmBack(w, r, keep, "", errors.New(msg))
			return
		}
		keep.Set("person", out.User.ID)
	} else if q := truncateRunes(strings.TrimSpace(r.FormValue("q")), 60); q != "" {
		keep.Set("q", q)
	}
	// Kein bmBack: das würde im Schritt 3 die Bestätigung „Gebucht“ zeigen. Hier wird nur gesucht.
	bookBackTo(w, r, "/bm", keep, "", nil)
}
