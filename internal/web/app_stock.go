package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/modules/inventory"
	"pdh/pkg/database"
)

// Ersatzteile in der PDH-App: Lageransicht und Buchen (docs/app-arbeiten-api.md). Suche und Einzelansicht stehen in
// app_library.go (/parts).
//
//	GET  /api/app/v1/stock/places        Lagerorte als Liste mit Elternkennung und Zahl der Teile
//	GET  /api/app/v1/stock/places/{id}   Teile an diesem Ort („ohne“: ohne Lagerort)
//	GET  /api/app/v1/stock/targets       Orte, an denen gebucht werden darf (?art=)
//	GET  /api/app/v1/stock/parts         Teile zum Buchen: ?q= Suche, ?code= Scan, ?id= ein Teil
//	GET  /api/app/v1/stock/refs          Vorgänge als Bezug (?q=&art=)
//	POST /api/app/v1/stock/bookings      buchen, ganz oder gar nicht
//
// Gebucht wird mit denselben Prüfungen und demselben Kern wie auf „Material buchen“ (material_book.go).

const appBookBodyMax = 256 << 10

// appStockMe: was die Person im Lager darf (GET /me, „stock“). Fehlt es, ist der Server älter.
func (h *Handler) appStockMe(r *http.Request) map[string]any {
	arts := []map[string]any{}
	for _, a := range h.appBookArts(r) {
		arts = append(arts, map[string]any{"key": a.Key, "label": a.Label, "hint": a.Hint, "ref": a.NeedsRef, "correct": a.Correct})
	}
	return map[string]any{"view": h.canSeeInventory(r), "arts": arts, "reasons": bookingCorrectReasons}
}

// appBookArts: Buchungsarten der Person. Systembenutzer (Terminals) buchen nur am Terminal mit Karte.
func (h *Handler) appBookArts(r *http.Request) []bookArt {
	if u := getUser(r); u == nil || u.IsSystemUser {
		return nil
	}
	book, correct := h.canBookMaterial(r)
	var out []bookArt
	for _, a := range bookArts {
		if (a.Correct && correct) || (!a.Correct && book) {
			out = append(out, a)
		}
	}
	return out
}

func (h *Handler) appCanBook(r *http.Request) bool { return len(h.appBookArts(r)) > 0 }

// appBookPerm: das Recht zur Buchungsart.
func appBookPerm(a bookArt) string {
	if a.Correct {
		return "inventory.correct"
	}
	return "inventory.book"
}

// appStockTree: sichtbare Orte und die Zeilen (Teil × Ort) dazu.
func (h *Handler) appStockTree(r *http.Request) (nodes []treeFlat, typ map[string]string, rows []stockLeafRow, err error) {
	sc, err := h.stockScopeFor(r)
	if err != nil {
		return nil, nil, nil, err
	}
	all, err := h.stockNodes(r.Context())
	if err != nil {
		return nil, nil, nil, err
	}
	typ = make(map[string]string, len(all))
	for _, n := range all {
		typ[n.ID] = n.Type
	}
	if rows, err = h.stockTreeRows(r.Context(), sc, partFilter{}); err != nil {
		return nil, nil, nil, err
	}
	return visibleStockNodes(all, sc, deptListHas), typ, rows, nil
}

// AppStockPlacesAPI: GET /api/app/v1/stock/places. „parts“ zählt verschiedene Teile am Ort samt allem darunter.
func (h *Handler) AppStockPlacesAPI(w http.ResponseWriter, r *http.Request) {
	if !h.appLibraryGate(w, r, h.canSeeInventory) {
		return
	}
	nodes, typ, rows, err := h.appStockTree(r)
	if err != nil {
		appUnavailable(w, err, "stock", "", "lageransicht: lagerorte")
		return
	}
	items, none := appStockPlaces(nodes, typ, rows)
	terminalJSON(w, http.StatusOK, map[string]any{"items": items, "none": none})
}

// appStockPlaces: die Orte mit der Zahl verschiedener Teile samt allem darunter, dazu die Zahl der Teile ohne Lagerort.
func appStockPlaces(nodes []treeFlat, typ map[string]string, rows []stockLeafRow) (items []map[string]any, without int) {
	parent := make(map[string]string, len(nodes))
	for _, n := range nodes {
		parent[n.ID] = n.ParentID
	}
	seen := map[string]map[string]bool{}
	none := map[string]bool{}
	for _, x := range rows {
		if x.Inactive {
			continue
		}
		if x.NodeID == "" {
			none[x.PartID] = true
			continue
		}
		for id, i := x.NodeID, 0; id != "" && i < 64; i++ {
			up, ok := parent[id]
			if !ok { // fremder Ort
				break
			}
			if seen[id] == nil {
				seen[id] = map[string]bool{}
			}
			seen[id][x.PartID] = true
			id = up
		}
	}
	items = make([]map[string]any, 0, len(nodes))
	for _, n := range nodes {
		items = append(items, map[string]any{"id": n.ID, "parent": n.ParentID, "name": n.Name, "type": typ[n.ID],
			"type_label": storageNodeLabels[typ[n.ID]], "parts": len(seen[n.ID])})
	}
	return items, len(none)
}

// AppStockPlaceAPI: GET /api/app/v1/stock/places/{id} – die Teile genau an diesem Ort, nach Name, dazu die Orte
// direkt darunter („below“).
func (h *Handler) AppStockPlaceAPI(w http.ResponseWriter, r *http.Request) {
	if !h.appLibraryGate(w, r, h.canSeeInventory) {
		return
	}
	id, path := "", ""
	if chi.URLParam(r, "id") != stockTreeNoneID {
		var ok bool
		if id, ok = appLibraryID(w, r); !ok {
			return
		}
	}
	nodes, typ, rows, err := h.appStockTree(r)
	if err != nil {
		appUnavailable(w, err, "stock", id, "lageransicht: teile am ort")
		return
	}
	if id != "" {
		for _, n := range nodes {
			if n.ID == id {
				path = n.Path
			}
		}
		if path == "" {
			appLibraryNotFound(w)
			return
		}
	}
	below := []map[string]any{}
	if id != "" {
		places, _ := appStockPlaces(nodes, typ, rows)
		for _, p := range places {
			if p["parent"] == id {
				below = append(below, p)
			}
		}
	}
	items := []map[string]any{}
	for _, x := range rows {
		if x.NodeID != id || x.Inactive {
			continue
		}
		state, label, _ := partStatus(x.Stock, x.Min, x.Crit)
		items = append(items, map[string]any{"id": x.PartID, "number": x.Number, "name": x.Name, "unit": x.Unit,
			"qty": formatQty(x.Qty), "stock": formatQty(x.Stock), "state": state, "state_label": label})
	}
	sort.SliceStable(items, func(i, j int) bool {
		return strings.ToLower(items[i]["name"].(string)) < strings.ToLower(items[j]["name"].(string))
	})
	terminalJSON(w, http.StatusOK, map[string]any{"path": path, "below": below, "items": items})
}

// appBookArt: die Art aus der Anfrage, wenn die Person sie buchen darf.
func (h *Handler) appBookArt(r *http.Request, key string) (bookArt, bool) {
	for _, a := range h.appBookArts(r) {
		if a.Key == key {
			return a, true
		}
	}
	return bookArt{}, false
}

// AppStockTargetsAPI: GET /api/app/v1/stock/targets?art= – wohin ein Zugang, eine Rückgabe oder eine Korrektur gehen darf.
func (h *Handler) AppStockTargetsAPI(w http.ResponseWriter, r *http.Request) {
	if !h.appLibraryGate(w, r, h.appCanBook) {
		return
	}
	art, ok := h.appBookArt(r, r.URL.Query().Get("art"))
	if !ok {
		appJSONErr(w, http.StatusForbidden, "app_no_permission", "app_no_permission")
		return
	}
	sc, err := h.stockScopeFor(r, appBookPerm(art))
	var list []partnerOption
	if err == nil {
		list, _, _, err = h.loadStockPaths(r.Context(), sc)
	}
	if err != nil {
		appUnavailable(w, err, "stock", "", "buchen: lagerorte")
		return
	}
	items := make([]map[string]any, 0, len(list))
	for _, p := range list {
		items = append(items, map[string]any{"id": p.Value, "path": p.Label})
	}
	terminalJSON(w, http.StatusOK, map[string]any{"items": items})
}

// AppStockPartsAPI: GET /api/app/v1/stock/parts?art=&q=|code=|id= – Teile mit den Beständen, an denen gebucht werden darf.
func (h *Handler) AppStockPartsAPI(w http.ResponseWriter, r *http.Request) {
	if !h.appLibraryGate(w, r, h.appCanBook) {
		return
	}
	q := r.URL.Query()
	art, ok := h.appBookArt(r, q.Get("art"))
	if !ok {
		appJSONErr(w, http.StatusForbidden, "app_no_permission", "app_no_permission")
		return
	}
	text, id, loc := strings.TrimSpace(q.Get("q")), strings.ToLower(strings.TrimSpace(q.Get("id"))), ""
	if code := strings.TrimSpace(q.Get("code")); code != "" {
		text = code
		if pid, place, own := bookOwnQR(code); own {
			id, loc = strings.ToLower(pid), place
		}
	}
	items := []BookPart{}
	switch rr := []rune(text); {
	case id != "" && !bareUUIDRe.MatchString(id), id == "" && len(rr) < 2:
		terminalJSON(w, http.StatusOK, map[string]any{"items": items})
		return
	case len(rr) > 100:
		text = string(rr[:100])
	}
	parts, err := h.bookFindParts(r, text, id, appBookPerm(art))
	if err != nil {
		appUnavailable(w, err, "stock", id, "buchen: teile suchen")
		return
	}
	for _, p := range parts {
		p.Loc = loc
		items = append(items, p)
	}
	terminalJSON(w, http.StatusOK, map[string]any{"items": items})
}

// appBookKindOK: Vorgänge nur in den Arten, für die das Gerät freigegeben ist.
func appBookKindOK(r *http.Request) func(kind string) bool {
	dev := appDevice(r)
	return func(kind string) bool { return appKindAllowed(dev, appDocKinds[kind]) }
}

// AppStockRefsAPI: GET /api/app/v1/stock/refs?q=&art= – offene Vorgänge (Rückgabe: auch kürzlich abgeschlossene).
func (h *Handler) AppStockRefsAPI(w http.ResponseWriter, r *http.Request) {
	if !h.appLibraryGate(w, r, h.appCanBook) {
		return
	}
	q := []rune(strings.TrimSpace(r.URL.Query().Get("q")))
	if len(q) > 100 {
		q = q[:100]
	}
	items := []map[string]any{}
	for _, x := range h.bookingRefHits(r, string(q), r.URL.Query().Get("art") == "return", appBookKindOK(r)) {
		items = append(items, map[string]any{"ref": x.Value, "label": x.Label, "sub": x.Sub})
	}
	terminalJSON(w, http.StatusOK, map[string]any{"items": items})
}

type appBookInput struct {
	Art       string `json:"art"`
	Ref       string `json:"ref"`   // „kind:id“ …
	Infra     string `json:"infra"` // … oder die Anlage
	Reference string `json:"reference"`
	Notes     string `json:"notes"`
	Reason    string `json:"reason"`
	Items     []struct {
		Part  string `json:"part"`
		Place string `json:"place"`
		Qty   string `json:"qty"`
	} `json:"items"`
}

// appStepStock: Ergebnis in app_steps – eingetragen in der Buchungstransaktion selbst.
const appStepStock = "stock"

// appBookClaim trägt „gebucht“ für die Kennung des Telefons in derselben Transaktion ein wie die Buchung. Steht es
// schon da, bucht der Aufruf nichts (errBookDone). So bleibt es bei genau einer Buchung, auch wenn die Antwort verloren
// ging oder der Server zwischen Annehmen und Buchen ausfiel.
func appBookClaim(once string) func(ctx context.Context, tx pgx.Tx) error {
	return func(ctx context.Context, tx pgx.Tx) error {
		var typ string
		if err := tx.QueryRow(ctx, `SELECT COALESCE(result_type, '') FROM app_steps WHERE id = $1::uuid FOR UPDATE`, once).Scan(&typ); err != nil {
			return err
		}
		if typ != "" {
			return errBookDone
		}
		_, err := tx.Exec(ctx, `UPDATE app_steps SET result_type = $2, result_id = $1::uuid WHERE id = $1::uuid`, once, appStepStock)
		return err
	}
}

// AppStockBookAPI: POST /api/app/v1/stock/bookings. 200 = gebucht (auch bei einer Wiederholung), 422 = nichts gebucht
// mit Grund, 503 = unklar, mit derselben Kennung erneut versuchen.
func (h *Handler) AppStockBookAPI(w http.ResponseWriter, r *http.Request) {
	if !h.appLibraryGate(w, r, h.appCanBook) {
		return
	}
	done := func(msg string) { terminalJSON(w, http.StatusOK, map[string]any{"message": msg}) }
	if typ, _ := appStepResult(r); typ == appStepStock {
		done("Schon gebucht.")
		return
	}
	bad := func(err error) {
		appJSONErr(w, http.StatusUnprocessableEntity, "app_invalid_input", h.errText(r, err))
	}
	var in appBookInput
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, appBookBodyMax)).Decode(&in) != nil {
		bad(errors.New("Ungültige Eingabe."))
		return
	}
	art, ok := h.appBookArt(r, in.Art)
	if !ok {
		appJSONErr(w, http.StatusForbidden, "app_no_permission", "app_no_permission")
		return
	}
	perm := appBookPerm(art)
	if len(in.Items) == 0 || len(in.Items) > bookMaxPositions {
		bad(fmt.Errorf("Bitte 1 bis %d Teile hinzufügen", bookMaxPositions))
		return
	}
	var tgt bookTarget
	if art.NeedsRef {
		target := "record"
		if in.Infra != "" {
			target = "infra"
			if h.constructionSight(r).Locked(in.Infra) {
				bad(errors.New("Anlage nicht gefunden"))
				return
			}
		} else if kind, _, _ := strings.Cut(in.Ref, ":"); !appBookKindOK(r)(kind) {
			bad(errors.New("Für diesen Vorgang fehlt das Recht zum Buchen."))
			return
		}
		var err error
		if tgt, _, err = h.checkBookTarget(r, perm, target, in.Ref, in.Infra, art.Key == "return"); err != nil {
			bad(err)
			return
		}
		if !crewAll(r, func(r *http.Request) bool {
			_, _, err := h.checkBookTarget(r, perm, target, in.Ref, in.Infra, art.Key == "return")
			return err == nil
		}) {
			bad(errors.New("Nicht alle ausgewählten Personen dürfen hier buchen."))
			return
		}
	}
	notes := truncateRunes(strings.TrimSpace(in.Notes), 1000)
	if c := crewOf(r.Context()); c != nil { // gebucht wird einmal; wer dabei war, steht an der Buchung
		notes = strings.TrimSpace(notes + "\nTeam-Gerät „" + c.Team + "“: " + strings.Join(crewNames(c.Members), ", "))
	}
	reason := truncateRunes(strings.TrimSpace(in.Reason), 200)
	if art.Correct && reason == "" {
		bad(errors.New("Bitte einen Grund für die Korrektur angeben"))
		return
	}
	pos := make([]bookPos, len(in.Items))
	for i, x := range in.Items {
		pos[i] = bookPos{x.Part, x.Place, x.Qty}
	}
	items, paths, _, err := h.bookPositions(r, art, perm, tgt, pos, strings.TrimSpace(in.Reference), notes, reason)
	if err != nil {
		bad(err)
		return
	}
	ctx, actor := r.Context(), getUser(r).ID
	res, err := h.inv.BookBatchWith(ctx, items, actor, inventory.BookBatchOpts{BeforeBook: appBookClaim(appOnce(r))})
	if errors.Is(err, errBookDone) {
		appKeepOnce(r)
		done("Schon gebucht.")
		return
	}
	if err != nil {
		if !database.Technical(err) {
			appJSONErr(w, http.StatusUnprocessableEntity, "app_invalid_input", friendlyPartError(triggerError(err)))
			return
		}
		appKeepOnce(r) // vielleicht doch gebucht: die Kennung bleibt, der nächste Versuch klärt es
		appUnavailable(w, err, "stock", "", "material buchen")
		return
	}
	appKeepOnce(r)
	ctx = context.WithoutCancel(ctx) // gebucht ist gebucht, auch wenn das Telefon weg ist
	_, empty := h.bookFollowUp(ctx, art.Key, items, res, actor)
	msg := fmt.Sprintf("%s: %d Position(en) gebucht", art.Label, len(items))
	if len(empty) > 0 {
		for i, id := range empty {
			empty[i] = paths[id]
		}
		msg += " – jetzt leer: " + strings.Join(empty, ", ")
	}
	componentLog("lager").Info().Str("art", art.Key).Int("positionen", len(items)).Str("bezug", tgt.Label).Str("von", actor).Bool("app", true).Msg("material gebucht")
	done(msg)
}
