package web

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"pdh/internal/core/users"
	"pdh/internal/modules/inventory"
)

// Rechte im Lager je Handler (Baum und Detail – Paket 2 Material, Plan 2026-12-02,
// Architektur 6). Grundlage: stock_scope.go (Abteilung der Lagerorte und Ersatzteile).
// Am Tag des Updates hat kein Lagerort eine Abteilung – dann gilt überall die bisherige
// Regel, niemand mit einem Lager-Recht wird ausgesperrt.

// stockPermAll: hat die Person das Recht überall (oder ist Administrator)? Ohne
// Rechtedienst: nein.
func (h *Handler) stockPermAll(r *http.Request, perm string) bool {
	if h.actorIsAdmin(r) {
		return !h.adminHomeRestricted(r) // Stammabteilung gilt im Modus „on“ als Grenze (admin_home_gate.go)
	}
	if h.rbac == nil {
		return false
	}
	u := getUser(r)
	all, _ := h.rbac.Scope(u.ID, string(u.Role), perm)
	return all
}

// stockScopeForUserID: stockScope einer Person ohne Anfrage (Startseiten-Widgets).
func (h *Handler) stockScopeForUserID(ctx context.Context, uid string) (stockScope, error) {
	if h.db == nil || h.rbac == nil || uid == "" {
		return stockScope{}, nil
	}
	var role string
	if err := h.db.QueryRow(ctx, `SELECT role FROM users WHERE id = $1::uuid`, uid).Scan(&role); err != nil {
		return stockScope{}, err
	}
	r, err := http.NewRequestWithContext(context.WithValue(ctx, "user", &users.User{ID: uid, Role: users.Role(h.limitRole(ctx, uid, role))}), http.MethodGet, "/", nil)
	if err != nil {
		return stockScope{}, err
	}
	return h.stockScopeFor(r)
}

// stockVisiblePaths: aktive Lagerorte mit Pfad wie storagePaths, aber nur die für sc
// sichtbaren; der Pfad nennt nur sichtbare Namen (ein fremder Elternknoten fehlt darin).
// foreign: aktive Orte, die sc nicht sieht (Anzeige „Lagerort einer anderen Abteilung“).
// Mit sc.All genau wie storagePaths. Fehler beim Laden: protokolliert, bis dahin gelesene Orte.
func (h *Handler) stockVisiblePaths(ctx context.Context, sc stockScope) ([]partnerOption, map[string]string, map[string]bool) {
	list, byID, foreign, err := h.loadStockPaths(ctx, sc)
	if err != nil {
		componentLog("lager").Warn().Err(err).Msg("sichtbare lagerorte laden")
	}
	return list, byID, foreign
}

// loadStockPaths: wie stockVisiblePaths, mit Fehler – für Seiten, die sonst „gibt es nicht, oder dort
// fehlt das Recht“ melden würden.
func (h *Handler) loadStockPaths(ctx context.Context, sc stockScope) ([]partnerOption, map[string]string, map[string]bool, error) {
	byID, foreign := map[string]string{}, map[string]bool{}
	if h.db == nil {
		return nil, byID, foreign, nil
	}
	// die Sicht einmal je Ort, nicht je Ebene: storage_department ist selbst rekursiv
	rows, err := h.db.Query(ctx, `
		WITH RECURSIVE n AS MATERIALIZED (
			SELECT s.id, s.parent_id, s.name::text AS name, `+stockNodeVisibleSQL("s", 1)+` AS vis FROM storage_nodes s WHERE s.active
		), t AS (
			SELECT n.id, n.vis, CASE WHEN n.vis THEN n.name ELSE '' END AS path FROM n WHERE n.parent_id IS NULL
			UNION ALL
			SELECT n.id, n.vis, CASE WHEN n.vis THEN (CASE WHEN t.path = '' THEN n.name ELSE t.path || ' › ' || n.name END) ELSE t.path END
			FROM n JOIN t ON n.parent_id = t.id
		) SELECT id::text, vis, path FROM t ORDER BY path`, sc.Arg())
	if err != nil {
		return nil, byID, foreign, err
	}
	defer rows.Close()
	var list []partnerOption
	for rows.Next() {
		var id, path string
		var ok bool
		if rows.Scan(&id, &ok, &path) != nil {
			continue
		}
		if !ok {
			foreign[id] = true
			continue
		}
		list = append(list, partnerOption{Value: id, Label: path})
		byID[id] = path
	}
	return list, byID, foreign, rows.Err()
}

// stockNodePath: Pfad eines Lagerorts für die Anzeige – sichtbarer Pfad, sonst „Lagerort
// einer anderen Abteilung“ (ohne Pfad) bzw. "" (unbekannt oder nicht mehr aktiv).
func stockNodePath(lang, id string, byID map[string]string, foreign map[string]bool) string {
	if p := byID[id]; p != "" {
		return p
	}
	if foreign[id] {
		return tr(lang, "Lagerort einer anderen Abteilung")
	}
	return ""
}

// stockSubtreeIDs: sichtbare aktive Orte im Teilbaum von id (samt id) – leer, wenn id
// selbst nicht sichtbar ist. Fremde und inaktive Zwischenknoten fehlen, ihre sichtbaren
// Unterorte nicht. Eine Quelle mit dem Baum: stockNodes → visibleStockNodes → storageSubtree.
func (h *Handler) stockSubtreeIDs(ctx context.Context, sc stockScope, id string) ([]string, error) {
	if h.db == nil {
		return nil, errRecordDeptNoDB
	}
	if !bareUUIDRe.MatchString(id) {
		return nil, nil
	}
	nodes, err := h.stockNodes(ctx)
	if err != nil {
		return nil, err
	}
	return stockSubtreeOf(nodes, sc, id), nil
}

// stockSubtreeOf: wie stockSubtreeIDs aus schon geladenen Orten (ohne Datenbank).
func stockSubtreeOf(nodes []stockNode, sc stockScope, id string) []string {
	return storageSubtree(visibleStockNodes(nodes, sc, deptListHas), id)
}

// storageDeptOf: eigene und wirksame Abteilung eines Lagerorts ("" = keine).
func (h *Handler) storageDeptOf(ctx context.Context, id string) (own, eff string, err error) {
	if h.db == nil {
		return "", "", errRecordDeptNoDB
	}
	if !bareUUIDRe.MatchString(id) {
		return "", "", errors.New("lagerort: ungültige kennung")
	}
	err = h.db.QueryRow(ctx, `SELECT COALESCE(n.department_id::text, ''),
			COALESCE((SELECT department_id::text FROM storage_department WHERE storage_node_id = n.id), '')
		FROM storage_nodes n WHERE n.id = $1::uuid`, id).Scan(&own, &eff)
	return own, eff, err
}

// stockNodeDepts: eigene und wirksame Abteilung aller Lagerorte in einer Abfrage.
func (h *Handler) stockNodeDepts(ctx context.Context) (own, eff map[string]string, err error) {
	own, eff = map[string]string{}, map[string]string{}
	if h.db == nil {
		return own, eff, errRecordDeptNoDB
	}
	rows, err := h.db.Query(ctx, `SELECT n.id::text, COALESCE(n.department_id::text, ''), COALESCE(sd.department_id::text, '')
		FROM storage_nodes n LEFT JOIN storage_department sd ON sd.storage_node_id = n.id`)
	if err != nil {
		return own, eff, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, o, e string
		if err := rows.Scan(&id, &o, &e); err != nil {
			return own, eff, err
		}
		own[id], eff[id] = o, e
	}
	return own, eff, rows.Err()
}

// deptOne: eine Abteilung als Liste (leer = keine).
func deptOne(d string) []string {
	if d == "" {
		return nil
	}
	return []string{d}
}

// pruneStorageTreeByDept: nur sichtbare Lagerorte; die sichtbaren Unterorte eines fremden
// Orts hängen am nächsten sichtbaren Vorfahren (bzw. ganz oben).
func pruneStorageTreeByDept(ns []StorageNodeView, visible func(id string) bool) []StorageNodeView {
	var out []StorageNodeView
	for _, n := range ns {
		kids := pruneStorageTreeByDept(n.Children, visible)
		if visible(n.ID) {
			n.Children = kids
			out = append(out, n)
		} else {
			out = append(out, kids...)
		}
	}
	return out
}

// countStorageTypes: Anzahl der Orte je Art im (gefilterten) Baum – wie GetStats.
func countStorageTypes(ns []StorageNodeView, stats map[string]int) {
	for _, n := range ns {
		stats[n.Type]++
		countStorageTypes(n.Children, stats)
	}
}

// setStorageNodeDepts: eigene und wirksame Abteilung in die Knoten des Baums schreiben
// (Formular „Bearbeiten“ mit dem Feld Abteilung).
func setStorageNodeDepts(ns []StorageNodeView, own, eff map[string]string) {
	for i := range ns {
		ns[i].DeptOwn, ns[i].DeptEff = own[ns[i].ID], eff[ns[i].ID]
		setStorageNodeDepts(ns[i].Children, own, eff)
	}
}

// storageDeptChange: darf der Lagerort id (wirksame Abteilung oldEff, eigene oldOwn) die
// eigene Abteilung newOwn bekommen und unter newParent ("" = ganz oben) liegen?
// storageDeptChangeOK mit dem Grund in der Sprache der Anfrage. Fehler beim Laden heißen
// „nicht erlaubt“ (fail-closed).
func (h *Handler) storageDeptChange(r *http.Request, oldEff, oldOwn, newOwn, newParent string) (bool, string) {
	lang := h.requestLang(r)
	newEff := newOwn
	if newEff == "" && newParent != "" {
		_, pe, err := h.storageDeptOf(r.Context(), newParent)
		if err != nil {
			componentLog("lager").Error().Err(err).Msg("abteilung des ziel-lagerorts laden")
			return false, tr(lang, "Die Abteilung des Ziels konnte nicht gelesen werden.")
		}
		newEff = pe
	}
	setOwn := ""
	if newOwn != oldOwn {
		setOwn = newOwn
	}
	ok, why := storageDeptChangeOK(h.stockPermAll(r, "inventory.edit"), func(d string) bool { return h.mayAssignStorageDept(r, d) },
		oldEff, setOwn, newEff)
	if !ok {
		return false, tr(lang, why)
	}
	return true, ""
}

// deptNameOf: Name einer Abteilung für Historie und Meldungen ("–" = keine).
func (h *Handler) deptNameOf(ctx context.Context, id string) string {
	if id == "" {
		return "–"
	}
	var n string
	if h.db == nil || h.db.QueryRow(ctx, `SELECT name FROM departments WHERE id::text = $1`, id).Scan(&n) != nil || n == "" {
		return id
	}
	return n
}

// bookAllowedAt: darf die Person das Teil pid am Ort loc mit perm buchen? Das Recht gilt
// in der Abteilung des Orts; Ort ohne Abteilung: Abteilung der Anlage des Teils (Regel bis
// 0.82.99, bookDeptsFor). Ohne Rechtedienst oder bei einem Fehler: nein.
func (h *Handler) bookAllowedAt(r *http.Request, perm, pid, loc string) bool {
	if h.rbac == nil || !h.hasPerm(r, perm) {
		return false
	}
	depts, err := h.bookDeptsFor(r.Context(), pid, loc)
	if err != nil {
		componentLog("lager").Error().Err(err).Msg("abteilung der buchung laden")
		return false
	}
	return h.hasPermIn(r, perm, depts)
}

// stockAPIReq: Anfrage mit der angemeldeten Person für getUser (apiReq, api_guard.go) – ohne das
// Laden prüften die Rechte einen Gast und lehnten jede Person ab (Buchen und Inventur bis 0.82.102).
// code 0 = gefunden.
func (h *Handler) stockAPIReq(r *http.Request) (req *http.Request, code int, msg string) {
	return h.apiReq(r, stocktakeNoPerm)
}

// stocktakeCheckTimeout begrenzt die Rechteprüfung beim Buchen: Sie läuft in der
// Buchungstransaktion und braucht daneben eine zweite Verbindung. Sind alle Verbindungen mit
// Wartenden auf diese Buchung belegt, endet sie so mit einem Fehler statt nie.
const stocktakeCheckTimeout = 10 * time.Second

const (
	stocktakeNoPerm    = "keine Berechtigung (Lager buchen)"
	stocktakeNoBook    = "für einen Lagerort dieser Inventur fehlt das Recht zum Buchen"
	stocktakeNoCorrect = "für das Buchen der Inventur fehlt das Recht Bestandskorrektur"
	stocktakeNoCancel  = "zum Abbrechen dieser Inventur fehlt das Recht Bestandskorrektur"
	stocktakeNoReverse = "zum Stornieren einer Inventur fehlt das Recht Lager-Administration"
)

// stocktakeAccess: Person der Anfrage und Abteilungen der Lagerorte einer Inventur – samt
// Grundregel für alles an einer Inventur (ansehen, anlegen, zählen, abbrechen, buchen):
// inventory.book in der Abteilung jedes Orts, nie am Anlagenterminal. code 0 = erlaubt.
func (h *Handler) stocktakeAccess(r *http.Request, nodeIDs []string) (req *http.Request, depts map[string][]string, code int, msg string) {
	if req, code, msg = h.stockAPIReq(r); code != 0 {
		return nil, nil, code, msg
	}
	if h.rbac == nil || !h.hasPerm(req, "inventory.book") {
		return nil, nil, http.StatusForbidden, stocktakeNoPerm
	}
	if getUser(req).IsSystemUser {
		return nil, nil, http.StatusForbidden, "eine Inventur gibt es am Terminal nicht"
	}
	var ids []string
	seen := map[string]bool{}
	for _, id := range nodeIDs {
		if !bareUUIDRe.MatchString(id) {
			return nil, nil, http.StatusBadRequest, "ungültiger Lagerort"
		}
		if id = strings.ToLower(id); !seen[id] { // wie die Kennungen in depts
			seen[id] = true
			ids = append(ids, id)
		}
	}
	depts, ok := h.recordDepartmentsBatch(req.Context(), "storage", ids)
	if !ok {
		return nil, nil, http.StatusInternalServerError, "Abteilungen der Lagerorte nicht lesbar"
	}
	for _, id := range ids {
		if !h.hasPermIn(req, "inventory.book", depts[id]) {
			return nil, nil, http.StatusForbidden, stocktakeNoBook
		}
	}
	return req, depts, 0, ""
}

// InventoryStocktakeAllowed: Prüfung der Inventur-Schnittstelle /api/v1/inventory/stocktake
// (main.go, inventory.Handler.StocktakeAllowed) und der Seite mit den Lagerorten der Inventur.
// Fehler beim Laden heißen 500, nie „erlaubt“.
func (h *Handler) InventoryStocktakeAllowed(r *http.Request, nodeIDs []string) (int, string) {
	_, _, code, msg := h.stocktakeAccess(r, nodeIDs)
	return code, msg
}

// InventoryStocktakeBookAllowed: darf die Person die Inventur buchen (main.go,
// inventory.Handler.StocktakeBookAllowed)? Zusätzlich zur Grundregel (stocktakeAccess)
//   - inventory.correct an mindestens einem Ort der Inventur, auch ohne Differenzen;
//   - je Zeile mit Differenz (pairs) inventory.correct und inventory.book wie bei einer
//     Einzelbuchung (bookAllowedAt: Abteilung des Orts, ohne sie die der Anlage des Teils).
//
// Läuft in der Buchungstransaktion (stocktakeCheckTimeout).
func (h *Handler) InventoryStocktakeBookAllowed(r *http.Request, nodeIDs []string, pairs []inventory.PartAtNode) (int, string) {
	ctx, cancel := context.WithTimeout(r.Context(), stocktakeCheckTimeout)
	defer cancel()
	req, depts, code, msg := h.stocktakeAccess(r.WithContext(ctx), nodeIDs)
	if code != 0 {
		return code, msg
	}
	some := false
	for _, id := range nodeIDs {
		some = some || h.hasPermIn(req, "inventory.correct", depts[strings.ToLower(id)])
	}
	if !some {
		return http.StatusForbidden, stocktakeNoCorrect
	}
	pairDepts, err := h.bookDeptsForPairs(ctx, pairs)
	if err != nil {
		componentLog("lager").Error().Err(err).Msg("abteilungen der inventur-zeilen laden")
		return http.StatusInternalServerError, "Abteilungen der Inventur nicht lesbar"
	}
	for _, p := range pairs {
		if !h.hasPermIn(req, "inventory.correct", pairDepts[p]) {
			return http.StatusForbidden, stocktakeNoCorrect
		}
		if !h.hasPermIn(req, "inventory.book", pairDepts[p]) {
			return http.StatusForbidden, "für ein Teil dieser Inventur fehlt das Recht zum Buchen"
		}
	}
	return 0, ""
}

// InventoryStocktakeCancelAllowed: darf die Person die Inventur abbrechen (main.go,
// inventory.Handler.StocktakeCancelAllowed; Festlegung F2)? Wer sie angelegt hat, solange nichts
// gezählt ist – sonst nur mit inventory.correct an allen Orten. Läuft unter der Sperre der Inventur.
func (h *Handler) InventoryStocktakeCancelAllowed(r *http.Request, nodeIDs []string, info inventory.StocktakeCancelInfo) (int, string) {
	ctx, cancel := context.WithTimeout(r.Context(), stocktakeCheckTimeout)
	defer cancel()
	req, depts, code, msg := h.stocktakeAccess(r.WithContext(ctx), nodeIDs)
	if code != 0 {
		return code, msg
	}
	if !info.Counted && info.CreatedBy != "" && strings.EqualFold(info.CreatedBy, getUser(req).ID) {
		return 0, ""
	}
	for _, id := range nodeIDs {
		if !h.hasPermIn(req, "inventory.correct", depts[strings.ToLower(id)]) {
			return http.StatusForbidden, stocktakeNoCancel
		}
	}
	return 0, ""
}

// InventoryStocktakeReverseAllowed: darf die Person die gebuchte Inventur als Ganzes stornieren?
// An allen Orten Lager-Administration und das Storno-Recht.
func (h *Handler) InventoryStocktakeReverseAllowed(r *http.Request, nodeIDs []string) (int, string) {
	req, depts, code, msg := h.stocktakeAccess(r, nodeIDs)
	if code != 0 {
		return code, msg
	}
	for _, id := range nodeIDs {
		d := depts[strings.ToLower(id)]
		if !h.hasPermIn(req, "inventory.admin", d) || !h.hasPermIn(req, "inventory.storno", d) {
			return http.StatusForbidden, stocktakeNoReverse
		}
	}
	return 0, ""
}

// InventoryStocktakePartsAllowed: darf die Person diese Teile beim Zählen ergänzen oder
// zuordnen (main.go, inventory.Handler.StocktakePartsAllowed)? Aktiv und mit inventory.book
// sichtbar wie in der Teilesuche (transferParts). Ein fremdes Teil klingt wie ein fehlendes.
// bad: Stelle des ersten abgelehnten Teils in partIDs (-1 = liegt nicht an einem Teil).
func (h *Handler) InventoryStocktakePartsAllowed(r *http.Request, partIDs []string) (bad, status int, msg string) {
	req, code, msg := h.stockAPIReq(r)
	if code != 0 {
		return -1, code, msg
	}
	const missing = "das Ersatzteil gibt es nicht, oder für seine Abteilung fehlt das Recht zum Buchen"
	ids := make([]string, len(partIDs))
	var valid []string
	for i, id := range partIDs {
		if ids[i] = strings.ToLower(strings.TrimSpace(id)); bareUUIDRe.MatchString(ids[i]) {
			valid = append(valid, ids[i])
		}
	}
	sc, err := h.stockScopeFor(req, "inventory.book")
	var visible map[string]bool
	if err == nil && !sc.None() {
		visible, err = h.transferParts(req.Context(), sc, valid)
	}
	if err != nil {
		componentLog("lager").Error().Err(err).Msg("teile der inventur laden")
		return -1, http.StatusInternalServerError, "Ersatzteile nicht lesbar"
	}
	for i, id := range ids {
		if !visible[id] {
			return i, http.StatusBadRequest, missing
		}
	}
	return -1, 0, ""
}

// stocktakeRights: was darf die Person an einer Inventur (nur die Rechte – ob sie noch offen
// und fertig gezählt ist, steht in Sitzung und Zeilen)?
type stocktakeRights struct {
	See, Count, Book bool
	BookWhy          string // Grund, wenn Book fehlt (Text der Schnittstelle)
}

// stocktakeRightsFor: Rechte an einer Inventur aus ihren Zeilen – dieselben Prüfungen wie die
// Schnittstelle. Book berücksichtigt die Differenzen, soweit schon gezählt ist. Fehler: Die
// Rechte waren nicht lesbar, nichts ist erlaubt.
func (h *Handler) stocktakeRightsFor(r *http.Request, items []*inventory.StocktakeItem) (stocktakeRights, error) {
	nodes := make([]string, len(items))
	for i, it := range items {
		nodes[i] = it.StorageNodeID
	}
	if len(nodes) == 0 {
		return stocktakeRights{}, nil
	}
	check := func(code int, msg string) (bool, string, error) {
		if code != 0 && code != http.StatusForbidden {
			return false, "", inventory.StocktakeDenied(code, msg)
		}
		return code == 0, msg, nil
	}
	ok, why, err := check(h.InventoryStocktakeAllowed(r, nodes))
	if !ok {
		if err != nil {
			return stocktakeRights{}, err
		}
		// Nur Einsicht (inventory.audit an allen Orten): sehen, aber nicht zählen oder buchen
		audit, err := h.stocktakeAuditAll(r, nodes)
		return stocktakeRights{See: audit, BookWhy: why}, err
	}
	book, why, err := check(h.InventoryStocktakeBookAllowed(r, nodes, inventory.StocktakeBookPairs(items)))
	if err != nil {
		return stocktakeRights{}, err
	}
	return stocktakeRights{See: true, Count: true, Book: book, BookWhy: why}, nil
}
