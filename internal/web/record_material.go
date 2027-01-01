package web

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"pdh/internal/core/stockscope"
	"pdh/internal/core/users"
	"pdh/internal/modules/inventory"
	"pdh/pkg/middleware"
	"pdh/pkg/response"
)

// Material am Vorgang (0.82.106, Entwurf 2026-12-03 Abschnitt 3): eine Regel für Auswahl,
// Reservieren und Entfernen an Störung, Ticket, Aufgabe und Wartungsauftrag.
//
// Wer: Bearbeiten-Recht der Art in der Abteilung des Vorgangs, oder beteiligt (recordInvolved), oder
// wer ihn im Assistenten fertig melden darf (completionInvolved, auch herrenlose), oder die Person
// der Fertigmeldung am Leitstand bzw. Anlagenterminal (Token „board-complete“ für genau diesen
// Vorgang). Nie ein Betrachter. Ein Systembenutzer (Anlagenterminal, Anzeigekonto) ohne Token ist
// keine Person: Für ihn zählen nur Bearbeiten-Recht und Beteiligung, nicht der herrenlose Vorgang.
// Nur an Vorgängen, die die Person sieht – mit Token wie im Assistenten ohne Abteilungsprüfung.
// Auswählen und Reservieren nur an offenen Vorgängen, Entfernen auch an erledigten, nichts an
// archivierten.
//
// Woraus: Lagerorte ohne Abteilung; Orte der Abteilungen des Vorgangs und der Person samt ihrer
// unter- und übergeordneten (keine Nachbarn); Orte, an denen die Person ohnehin bucht. Diese
// Ortsregel gilt nur hier, alle anderen Lagerwege bleiben bei stock_scope.go.
//
// Ein Fehler beim Laden heißt nie „erlaubt“ (500). Die Wege pending-parts stehen deshalb nicht in
// gateRules: Die Module fragen MaterialAllowed (main.go), ohne Verdrahtung antworten sie 503.

// MaterialAction: was jemand mit Material an einem Vorgang tun will.
type MaterialAction int

const (
	MaterialPick    MaterialAction = iota // Teile und Orte auswählen
	MaterialReserve                       // reservieren
	MaterialRemove                        // eine Reservierung entfernen oder zurückbuchen
)

const (
	materialNoPerm  = "Keine Berechtigung, für diesen Vorgang Material zu nehmen."
	materialNoPlace = "Aus diesem Lagerort darfst du für diesen Vorgang kein Material nehmen."
	materialNoPart  = "Dieses Ersatzteil gibt es nicht mehr. Bitte neu suchen."
	materialFailed  = "Die Berechtigung konnte nicht geprüft werden. Bitte später erneut versuchen."
	materialMaxHits = 20
)

// materialGrant: Ergebnis der Prüfung – die Anfrage mit der handelnden Person (auch bei einer
// Ablehnung, sobald sie feststeht) und, wenn erlaubt, die Abteilungen des Vorgangs.
type materialGrant struct {
	req   *http.Request
	depts []string
}

// materialAccess: darf die Person der Anfrage am Vorgang typ/id (wie in completionKinds) Material
// auswählen, reservieren oder entfernen? code 0 = erlaubt, req trägt dann die Person für getUser;
// sonst HTTP-Code und Text. Ein Vorgang, den sie nicht sieht, klingt wie ein unbekannter.
func (h *Handler) materialAccess(r *http.Request, typ, id string, act MaterialAction) (req *http.Request, code int, msg string) {
	g, code, msg := h.materialGate(r, typ, id, act)
	return g.req, code, msg
}

// materialGate: materialCheck für einen echten Versuch – ein „keine Berechtigung“ steht im Protokoll
// wie bei der Rechte-Sperre (perm_gate.go).
func (h *Handler) materialGate(r *http.Request, typ, id string, act MaterialAction) (materialGrant, int, string) {
	g, code, msg := h.materialCheck(r, typ, id, act)
	if code == http.StatusForbidden {
		logMaterialDenied(r, g, typ, id, "material am vorgang ohne berechtigung abgelehnt")
	}
	return g, code, msg
}

func logMaterialDenied(r *http.Request, g materialGrant, typ, id, msg string) {
	uid, _ := r.Context().Value(middleware.UserIDKey).(string) // Person nicht ladbar (z. B. nicht mehr aktiv)
	if g.req != nil {
		uid = getUser(g.req).ID
	}
	componentLog("rechte").Info().Str("user", uid).Str("art", typ).Str("vorgang", id).Str("pfad", r.URL.Path).Msg(msg)
}

// materialView: Knöpfe der Oberfläche am Vorgang – Auswahl und „Ersatzteil reservieren“ bzw.
// Entfernen und Zurückbuchen. Note: warum nicht reserviert werden kann. Eine Prüfung genügt: „erledigt“
// kommt erst, wenn die Person hier darf, und lässt das Entfernen zu.
type materialView struct {
	Reserve, Remove bool
	Note            string
}

func (h *Handler) materialView(r *http.Request, typ, id string) materialView {
	_, code, msg := h.materialCheck(r, typ, id, MaterialPick)
	return materialView{Reserve: code == 0, Remove: code == 0 || code == inventory.ErrRecordClosed.Status, Note: msg}
}

func (h *Handler) materialCheck(r *http.Request, typ, id string, act MaterialAction) (g materialGrant, code int, msg string) {
	var who *http.Request // steht die Person fest?
	deny := func(code int, text string) (materialGrant, int, string) {
		return materialGrant{req: who}, code, tr(h.requestLang(r), text)
	}
	failed := func(what string, err error) (materialGrant, int, string) {
		componentLog("lager").Error().Err(err).Str("art", typ).Str("vorgang", id).Msg("material am vorgang: " + what)
		return deny(http.StatusInternalServerError, materialFailed)
	}
	req, code, _ := h.stockAPIReq(r) // zuerst die Person – alle Prüfungen darunter brauchen sie
	switch {
	case code >= http.StatusInternalServerError:
		return deny(code, materialFailed)
	case code != 0:
		return deny(code, materialNoPerm)
	}
	r, who = req, req
	u, ctx := getUser(r), r.Context()
	unknown := inventory.ErrRecordUnknown
	k, ok := completionKinds[typ]
	if !ok || !bareUUIDRe.MatchString(id) {
		return deny(unknown.Status, unknown.Msg)
	}
	if h.db == nil {
		return failed("datenbank", errRecordDeptNoDB)
	}
	ref := refAlias(k.RefType) // Wartung: maintenance_task
	state := inventory.RecordState(ctx, h.db, ref, id)
	var refused *inventory.RecordError
	if state != nil && !errors.As(state, &refused) {
		return failed("zustand des vorgangs", state)
	}
	if refused == unknown {
		return deny(unknown.Status, unknown.Msg)
	}
	token := h.materialToken(r, typ, id, u.ID)
	if !token {
		s, err := h.deptScopeForErr(ctx, u.ID, string(u.Role))
		if err != nil {
			return failed("abteilungssicht", err)
		}
		visible, err := h.recordInScopeErr(ctx, s, ref, id)
		if err != nil {
			return failed("sicht auf den vorgang", err)
		}
		if !visible {
			return deny(unknown.Status, unknown.Msg)
		}
	}
	if u.ID == "" || u.Role.Base() == users.RoleViewer {
		return deny(http.StatusForbidden, materialNoPerm)
	}
	// Abteilung und Bau-Sperre des Vorgangs (recordPermCheck): ein Lesefehler verweigert
	check, depts, err := h.recordPermCheck(ctx, u.ID, string(u.Role), ref, id)
	if err != nil {
		return failed("abteilung des vorgangs", err)
	}
	allowed := token || check(k.EditPerm)
	if !allowed {
		if allowed, err = h.recordInvolvedErr(ctx, u.ID, ref, id); err != nil {
			return failed("beteiligung", err)
		}
	}
	if !allowed && !u.IsSystemUser { // herrenlose Vorgänge übernimmt nur eine Person, kein Gerät
		if allowed, err = h.completionInvolvedErr(r, k, id); err != nil {
			return failed("beteiligung", err)
		}
	}
	if !allowed {
		return deny(http.StatusForbidden, materialNoPerm)
	}
	if refused != nil && !(refused == inventory.ErrRecordClosed && act == MaterialRemove) {
		return deny(refused.Status, refused.Msg)
	}
	return materialGrant{req: r, depts: depts}, 0, ""
}

// boardToken: geprüftes Token der Fertigmeldung am Leitstand oder Anlagenterminal (Signatur, Ablauf,
// Rückzug beim Abmelden, Gerät und Einmal-Kennung des Terminals), das genau diese Anfrage an die
// Schnittstelle erlaubt: Vorgang und Person. Sonst ok = false. Auf den Seiten (z. B.
// /reservations/…) gilt es nie.
func (h *Handler) boardToken(r *http.Request) (typ, id, uid string, ok bool) {
	if h.jwtSecret == "" || !strings.HasPrefix(r.URL.Path, "/api/v1/") {
		return "", "", "", false
	}
	claims, _, valid := h.apiTokenClaims(r)
	if !valid {
		return "", "", "", false
	}
	scope, _ := claims["scope"].(string)
	ref, _ := claims["ref"].(string)
	if scope != boardCompleteScope || !middleware.ScopedTokenAllows(scope, ref, r.Method, r.URL.Path) {
		return "", "", "", false
	}
	if only, _ := claims["only"].(string); only != "" { // nur „Unterbrechen“ am Terminal
		return "", "", "", false
	}
	if tv, _ := claims["tv"].(string); tv != "" && !h.terminalTokenValid(r, claims) {
		return "", "", "", false
	}
	typ, id, _ = strings.Cut(ref, ":")
	uid, _ = claims["sub"].(string)
	return typ, id, uid, uid != ""
}

// boardTokenFor: geprüftes Token der Fertigmeldung für diesen Vorgang (refType wie in scopeTables)?
func (h *Handler) boardTokenFor(r *http.Request, refType, id string) bool {
	t, i, _, ok := h.boardToken(r)
	return ok && refAlias(t) == refType && i == id
}

// materialToken: meldet uid genau diesen Vorgang gerade am Leitstand oder Terminal fertig? Im
// Assistenten (/complete/…) hat authMiddleware das Token schon geprüft.
func (h *Handler) materialToken(r *http.Request, typ, id, uid string) bool {
	if boardCompleteFrom(r.Context()) {
		c := h.boardCompleteClaims(r)
		return c != nil && c["ref"] == typ+":"+id && c["sub"] == uid
	}
	t, i, sub, ok := h.boardToken(r)
	return ok && t == typ && i == id && sub == uid
}

// MaterialAllowed: Prüffunktion der Module für eine Vorgangsart (main.go, PendingPartAllowed). Mit
// Teil und Ort: reservieren – der Ort muss zur Auswahl gehören; beides leer: entfernen.
func (h *Handler) MaterialAllowed(typ string) func(r *http.Request, id, partID, nodeID string) (int, string) {
	return func(r *http.Request, id, partID, nodeID string) (int, string) {
		act := MaterialReserve
		if partID == "" && nodeID == "" {
			act = MaterialRemove
		}
		g, code, msg := h.materialGate(r, typ, id, act)
		if code != 0 || act == MaterialRemove {
			return code, msg
		}
		code, msg, err := h.materialPlace(g, partID, nodeID)
		if err != nil {
			componentLog("lager").Error().Err(err).Str("art", typ).Str("vorgang", id).Msg("material am vorgang: lagerort")
			return http.StatusInternalServerError, tr(h.requestLang(g.req), materialFailed)
		}
		if code == http.StatusForbidden {
			logMaterialDenied(r, g, typ, id, "material am vorgang: lagerort nicht erlaubt")
		}
		return code, tr(h.requestLang(g.req), msg)
	}
}

// materialScope: Lagerorte, aus denen die Person für diesen Vorgang nehmen darf, als stockScope für
// loadStockPaths. Orte ohne Abteilung gehören immer dazu – deshalb sind Depts nie leer.
func (h *Handler) materialScope(g materialGrant) (stockScope, error) {
	var book stockScope
	if h.systemBookOK(g.req) { // Systembenutzer: ihr inventory.book gilt nur mit Schalter und Karte
		var err error
		if book, err = h.stockScopeFor(g.req, "inventory.book"); err != nil || book.All {
			return book, err
		}
	}
	sc := stockScope{Depts: []string{uuid.Nil.String()}} // keine Abteilung hat diese Kennung
	var line []string
	if err := h.db.QueryRow(g.req.Context(), `
		WITH RECURSIVE base AS (
			SELECT d.id, d.parent_id FROM departments d
			 WHERE d.id::text = ANY($1::text[]) OR d.id = (SELECT department_id FROM users WHERE id = $2::uuid)
		), up AS (
			SELECT id, parent_id, 0 AS depth FROM base
			UNION ALL
			SELECT p.id, p.parent_id, up.depth + 1 FROM up JOIN departments p ON p.id = up.parent_id WHERE up.depth < 50
		), down AS (
			SELECT id, 0 AS depth FROM base
			UNION ALL
			SELECT c.id, down.depth + 1 FROM down JOIN departments c ON c.parent_id = down.id WHERE down.depth < 50
		)
		SELECT COALESCE(array_agg(x.id::text), '{}') FROM (SELECT id FROM up UNION SELECT id FROM down) x`,
		g.depts, getUser(g.req).ID).Scan(&line); err != nil {
		return stockScope{}, err
	}
	sc.Depts = append(append(sc.Depts, line...), book.Depts...)
	return sc, nil
}

// materialNodeOK: darf die Person für diesen Vorgang an den Lagerort (Regel der Auswahl)?
func (h *Handler) materialNodeOK(g materialGrant, node string) (bool, error) {
	if !bareUUIDRe.MatchString(node) {
		return false, nil
	}
	sc, err := h.materialScope(g)
	if err != nil {
		return false, err
	}
	return stockscope.NodeVisible(g.req.Context(), h.db, sc, node)
}

// materialPlace: gehören Lagerort und Teil zu dem, was die Auswahl zeigt? code 0 = ja. Zuerst der Ort;
// ein Teil, das an keinem erlaubten Ort geführt wird, klingt wie ein unbekanntes oder gelöschtes. Die
// Menge prüft erst die Buchung („nicht genug Bestand“).
func (h *Handler) materialPlace(g materialGrant, partID, nodeID string) (code int, msg string, err error) {
	partID, nodeID = strings.ToLower(strings.TrimSpace(partID)), strings.ToLower(strings.TrimSpace(nodeID)) // wie die Buchung
	sc, err := h.materialScope(g)
	if err != nil {
		return 0, "", err
	}
	_, paths, _, err := h.loadStockPaths(g.req.Context(), sc)
	if err != nil {
		return 0, "", err
	}
	if _, ok := paths[nodeID]; !ok {
		return http.StatusForbidden, materialNoPlace, nil
	}
	known := false
	if bareUUIDRe.MatchString(partID) {
		if err = h.db.QueryRow(g.req.Context(), `SELECT EXISTS (SELECT 1 FROM spare_parts sp JOIN spare_part_stock st ON st.part_id = sp.id
			WHERE sp.id = $1::uuid AND sp.active AND st.storage_node_id = ANY($2::uuid[]))`, partID, slices.Collect(maps.Keys(paths))).Scan(&known); err != nil {
			return 0, "", err
		}
	}
	if !known {
		return http.StatusNotFound, materialNoPart, nil
	}
	return 0, "", nil
}

// materialQuery: was gesucht ist – ein Teil (Kennung) oder Text.
type materialQuery struct{ part, loc, text string }

// materialQueryFrom: ?q= Suche, ?code= Scan (Etikett des PDH, sonst wie eine Suche), ?part= ein Teil
// per Kennung. ok = false: nichts zu suchen (unter 2 Zeichen, keine Kennung).
func materialQueryFrom(get func(string) string) (q materialQuery, ok bool) {
	if p := strings.TrimSpace(get("part")); p != "" {
		return materialQuery{part: strings.ToLower(p)}, bareUUIDRe.MatchString(p)
	}
	text := get("q")
	if c := strings.TrimSpace(get("code")); c != "" {
		if id, loc, own := bookOwnQR(c); own {
			return materialQuery{part: strings.ToLower(id), loc: strings.ToLower(loc)}, true
		}
		text = c
	}
	text = strings.TrimSpace(strings.ReplaceAll(strings.ToValidUTF8(text, ""), "\x00", "")) // beides lehnt Postgres ab
	if rr := []rune(text); len(rr) > 100 {
		text = string(rr[:100])
	}
	return materialQuery{text: text}, utf8.RuneCountInString(text) >= 2
}

// materialParts: höchstens 20 aktive Teile mit freier Menge an einem erlaubten Ort, je Teil diese
// Orte (größte Menge zuerst). Ein Treffer genau auf Nummer oder EAN steht vorn.
func (h *Handler) materialParts(g materialGrant, q materialQuery) ([]BookPart, error) {
	ctx := g.req.Context()
	sc, err := h.materialScope(g)
	if err != nil {
		return nil, err
	}
	_, paths, _, err := h.loadStockPaths(ctx, sc)
	if err != nil {
		return nil, err
	}
	args, cond, exact := []any{slices.Collect(maps.Keys(paths))}, "sp.id = $2::uuid", "false"
	if q.part != "" {
		args = append(args, q.part)
	} else {
		args = append(args, q.text, "%"+escapeLike(q.text)+"%")
		exact = `(lower(sp.part_number) = lower($2) OR sp.ean = $2)`
		cond = `(` + exact + ` OR sp.part_number ILIKE $3 OR sp.name ILIKE $3 OR COALESCE(sp.ean, '') ILIKE $3 OR COALESCE(sp.manufacturer_part, '') ILIKE $3)`
	}
	rows, err := h.db.Query(ctx, `
		WITH st AS MATERIALIZED (
			SELECT part_id, storage_node_id, qty FROM spare_part_stock WHERE qty > 0 AND storage_node_id = ANY($1::uuid[])
		), hit AS (
			SELECT sp.id, sp.part_number, sp.name, sp.unit, `+exact+` AS exact FROM spare_parts sp
			 WHERE sp.active AND `+cond+` AND sp.id IN (SELECT part_id FROM st)
			 ORDER BY exact DESC, sp.name, sp.id LIMIT `+itoa(materialMaxHits)+`
		)
		SELECT hit.id::text, hit.part_number, hit.name, hit.unit, st.storage_node_id::text, st.qty::float8
		  FROM hit JOIN st ON st.part_id = hit.id
		 ORDER BY hit.exact DESC, hit.name, hit.id, st.qty DESC, st.storage_node_id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BookPart{}
	for rows.Next() {
		var p BookPart
		var l BookLoc
		if err := rows.Scan(&p.ID, &p.Number, &p.Name, &p.Unit, &l.ID, &l.Qty); err != nil {
			return nil, err
		}
		if len(out) == 0 || out[len(out)-1].ID != p.ID {
			out = append(out, p)
		}
		l.Path = paths[l.ID]
		last := &out[len(out)-1]
		last.Locs = append(last.Locs, l)
		if l.ID == q.loc { // Lagerort vom Etikett, nur wenn er zur Wahl steht
			last.Loc = l.ID
		}
	}
	return out, rows.Err()
}

// MaterialPickAPI: GET /api/v1/material/{type}/{id}?q=…|code=…|part=… – Teile und Lagerorte für das
// Material an diesem Vorgang, ohne Preise und ohne Recht am Lager. Antwort: data = Liste von BookPart.
func (h *Handler) MaterialPickAPI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	typ, id := chi.URLParam(r, "type"), chi.URLParam(r, "id")
	g, code, msg := h.materialGate(r, typ, id, MaterialPick)
	if code != 0 {
		response.Error(w, code, msg)
		return
	}
	q, ok := materialQueryFrom(r.URL.Query().Get)
	if !ok {
		response.JSON(w, http.StatusOK, []BookPart{})
		return
	}
	parts, err := h.materialParts(g, q)
	if err != nil {
		if !errors.Is(err, context.Canceled) { // die Suche beim Tippen bricht frühere Anfragen ab
			componentLog("lager").Error().Err(err).Str("art", typ).Str("vorgang", id).Msg("material am vorgang: auswahl")
		}
		response.Error(w, http.StatusInternalServerError, tr(h.requestLang(g.req), "Die Suche ist fehlgeschlagen."))
		return
	}
	response.JSON(w, http.StatusOK, parts)
}
