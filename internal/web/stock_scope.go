package web

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"

	"pdh/internal/modules/inventory"
)

// Abteilung im Lager (Baum und Detail – Paket 2 Material, Plan 2026-12-02, Architektur 3 und 6).
//
//   - Lagerorte haben eine Abteilung (storage_nodes.department_id, Migration 241); ohne eigene
//     erben sie die des nächsten Elternknotens (Sicht storage_department).
//   - Ein Ersatzteil gehört zu den Abteilungen seiner Anlage und der Orte, an denen es Bestand
//     (qty <> 0) oder eine Reservierung hat (Sicht spare_part_department). Ohne beides sieht es
//     jeder mit einem Lager-Recht (inventoryPagePerms).
//   - Fehler beim Laden heißen „nicht sichtbar“ (fail-closed).
//
// Am Tag des Updates hat kein Lagerort eine Abteilung: dann gilt genau die bisherige Regel
// (Abteilung der Anlage), niemand mit einem Lager-Recht wird ausgesperrt.

// stockScope: wo die Person ein Lager-Recht hat. All = überall; sonst Depts (samt
// Unterabteilungen). Leer und nicht All = keine Sicht.
type stockScope struct {
	All   bool
	Depts []string
}

// stockScopeFor: Abteilungen, in denen die Person eines der Rechte hat (Vorgabe:
// inventoryPagePerms). Ohne Rechtedienst: keine Sicht.
func (h *Handler) stockScopeFor(r *http.Request, perms ...string) (stockScope, error) {
	if h.rbac == nil {
		return stockScope{}, nil
	}
	if len(perms) == 0 {
		perms = inventoryPagePerms
	}
	all, deps, ok, err := h.refPermScope(r, perms...)
	if err != nil {
		return stockScope{}, err
	}
	if all {
		return stockScope{All: true}, nil
	}
	if !ok {
		return stockScope{}, nil
	}
	return stockScope{Depts: deps}, nil
}

// none: keine Sicht (kein Lager-Recht).
func (s stockScope) none() bool { return !s.All && len(s.Depts) == 0 }

// sqlDepts: Argument für stockPartVisibleSQL/stockNodeVisibleSQL – nil = überall,
// sonst die Abteilungen (leer = nichts sichtbar, nie NULL).
func (s stockScope) sqlDepts() any {
	if s.All {
		return nil
	}
	if s.Depts == nil {
		return []string{}
	}
	return s.Depts
}

// seesDepts: sieht die Person einen Datensatz mit diesen wirksamen Abteilungen? Ohne
// Abteilung sieht ihn jeder mit einem Lager-Recht. inAny(d, Depts): liegt d in den
// Abteilungen (Depts enthalten die Unterabteilungen schon – deptListHas genügt).
func (s stockScope) seesDepts(effDepts []string, inAny func(string, []string) bool) bool {
	if s.All {
		return true
	}
	if len(s.Depts) == 0 {
		return false
	}
	if len(effDepts) == 0 {
		return true
	}
	for _, d := range effDepts {
		if inAny(d, s.Depts) {
			return true
		}
	}
	return false
}

// deptListHas: d steht in der Liste (für seesDepts mit stockScope.Depts).
func deptListHas(d string, list []string) bool { return slices.Contains(list, d) }

// stockPartDeptCTE: gemeinsamer Ausdruck für stockPartVisibleSQL – steht einmal am Anfang
// der Abfrage („WITH “ + stockPartDeptCTE [+ ", weitere AS (…)"]), damit die rekursiven
// Sichten einmal je Abfrage gerechnet werden, nicht je Zeile.
const stockPartDeptCTE = `pdept AS MATERIALIZED (SELECT part_id, department_id FROM spare_part_department)`

// stockPartVisibleSQL: Bedingung „Ersatzteil alias.id ist sichtbar“ für den Platzhalter $p
// (Wert: stockScope.sqlDepts()). Braucht stockPartDeptCTE in derselben Abfrage.
//   - $p NULL: überall;
//   - $p leer: nichts;
//   - sonst: Teil ohne Abteilung oder mit einer Abteilung aus $p.
func stockPartVisibleSQL(alias string, p int) string {
	col, ph := stockIDCol(alias), "$"+strconv.Itoa(p)+"::uuid[]"
	return `(` + ph + ` IS NULL OR (cardinality(` + ph + `) > 0 AND (` +
		col + ` NOT IN (SELECT part_id FROM pdept) OR ` +
		col + ` IN (SELECT part_id FROM pdept WHERE department_id = ANY(` + ph + `)))))`
}

// stockNodeVisibleSQL: Bedingung „Lagerort alias.id ist sichtbar“ für den Platzhalter $p
// (Wert: stockScope.sqlDepts()) über storage_department: Ort ohne Abteilung oder mit einer
// Abteilung aus $p; $p NULL = überall, leer = nichts.
func stockNodeVisibleSQL(alias string, p int) string {
	return stockNodeColVisibleSQL(stockIDCol(alias), p)
}

// stockNodeColVisibleSQL: wie stockNodeVisibleSQL für eine beliebige Spalte mit der Kennung
// eines Lagerorts (z. B. st.storage_node_id); eine leere Spalte (NULL) gilt als sichtbar.
func stockNodeColVisibleSQL(col string, p int) string {
	ph := "$" + strconv.Itoa(p) + "::uuid[]"
	return `(` + ph + ` IS NULL OR (cardinality(` + ph + `) > 0 AND (` + col + ` IS NULL OR ` +
		col + ` NOT IN (SELECT storage_node_id FROM storage_department WHERE department_id <> ALL(` + ph + `)))))`
}

func stockIDCol(alias string) string {
	if alias == "" {
		return "id"
	}
	return alias + ".id"
}

// canSeePart: darf die Person dieses Ersatzteil sehen (ein Lager-Recht in einer seiner
// Abteilungen; ohne Abteilung: ein Lager-Recht irgendwo)? Fehler: nein.
func (h *Handler) canSeePart(r *http.Request, id string) bool {
	return h.canSeeStockRec(r, "part", id)
}

// canSeeStorage: wie canSeePart für einen Lagerort (wirksame Abteilung des Orts).
func (h *Handler) canSeeStorage(r *http.Request, id string) bool {
	return h.canSeeStockRec(r, "storage", id)
}

func (h *Handler) canSeeStockRec(r *http.Request, refType, id string) bool {
	if h.rbac == nil || !bareUUIDRe.MatchString(id) {
		return false
	}
	if h.actorIsAdmin(r) {
		return true
	}
	u := getUser(r)
	some := false
	for _, p := range inventoryPagePerms {
		all, d := h.rbac.Scope(u.ID, string(u.Role), p)
		if all {
			return true
		}
		some = some || len(d) > 0
	}
	if !some {
		return false
	}
	depts, err := h.recordDepartmentsErr(r.Context(), refType, id)
	if err != nil {
		componentLog("rechte").Error().Err(err).Str("typ", refType).Msg("abteilung des datensatzes laden")
		return false
	}
	for _, p := range inventoryPagePerms {
		if h.hasPermIn(r, p, depts) {
			return true
		}
	}
	return false
}

// bookDeptsFor: Abteilung, in der eine Buchung des Teils pid am Ort loc das Recht braucht –
// die wirksame Abteilung des Orts; Ort ohne Abteilung (oder ohne Ort): die Abteilung der
// Anlage des Teils (Regel bis 0.82.99). Leer = keine Abteilung (Recht irgendwo genügt).
func (h *Handler) bookDeptsFor(ctx context.Context, pid, loc string) ([]string, error) {
	if h.db == nil {
		return nil, errRecordDeptNoDB
	}
	if !bareUUIDRe.MatchString(pid) {
		return nil, errors.New("ersatzteil: ungültige kennung")
	}
	if loc != "" && !bareUUIDRe.MatchString(loc) {
		return nil, errors.New("lagerort: ungültige kennung")
	}
	p := inventory.PartAtNode{PartID: pid, NodeID: loc}
	depts, err := h.bookDeptsForPairs(ctx, []inventory.PartAtNode{p})
	return depts[p], err
}

// bookDeptsForPairs: wie bookDeptsFor für viele Teile an ihren Orten in einer Abfrage
// (Inventur). Die Kennungen müssen gültig sein, sonst ein Fehler.
func (h *Handler) bookDeptsForPairs(ctx context.Context, pairs []inventory.PartAtNode) (map[inventory.PartAtNode][]string, error) {
	out := make(map[inventory.PartAtNode][]string, len(pairs))
	if len(pairs) == 0 {
		return out, nil
	}
	if h.db == nil {
		return nil, errRecordDeptNoDB
	}
	parts, nodes := make([]string, len(pairs)), make([]string, len(pairs))
	for i, p := range pairs {
		parts[i], nodes[i] = p.PartID, p.NodeID
	}
	rows, err := h.db.Query(ctx, `SELECT x.part, x.node, COALESCE(sd.department_id::text, ''), COALESCE(idp.department_id::text, '')
		FROM unnest($1::text[], $2::text[]) AS x(part, node)
		LEFT JOIN storage_department sd ON sd.storage_node_id = NULLIF(x.node, '')::uuid
		LEFT JOIN spare_parts p ON p.id = x.part::uuid
		LEFT JOIN infrastructure_department idp ON idp.infrastructure_id = p.infrastructure_id`, parts, nodes)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var p inventory.PartAtNode
		var locDept, plantDept string
		if err := rows.Scan(&p.PartID, &p.NodeID, &locDept, &plantDept); err != nil {
			return nil, err
		}
		out[p] = bookDeptChoice(locDept, plantDept)
	}
	return out, rows.Err()
}

// bookDeptChoice: Abteilung einer Buchung – die wirksame Abteilung des Lagerorts, ohne sie
// die der Anlage des Teils (Regel bis 0.82.99); beides leer = keine Abteilung.
func bookDeptChoice(locDept, plantDept string) []string {
	if locDept != "" {
		return []string{locDept}
	}
	if plantDept != "" {
		return []string{plantDept}
	}
	return nil
}

// mayAssignStorageDept: darf die Person einem Lagerort diese Abteilung geben? Nur mit
// eigenem inventory.edit in ihr (Muster mayGrantIn); "" (keine Abteilung) nur mit Recht überall.
func (h *Handler) mayAssignStorageDept(r *http.Request, dept string) bool {
	if h.rbac == nil {
		return false
	}
	return h.mayGrantIn(r, "inventory.edit", dept)
}

// storageDeptChangeOK: darf ein Lagerort seine Abteilung so ändern (Formular, Verschieben,
// Kopieren)? all = inventory.edit überall; canIn(d) = mayAssignStorageDept; oldEff/newEff =
// wirksame Abteilung vorher/nachher (geerbt oder eigen), newOwn = neue eigene Abteilung.
//  1. eine eigene Abteilung nur mit inventory.edit in ihr;
//  2. wird die wirksame Abteilung leer (vorher gesetzt), nur mit Recht überall;
//  3. eine neue wirksame Abteilung (auch geerbt vom neuen Elternknoten) nur mit Recht dort.
//
// Ohne Abteilungen (oldEff = newEff = "") immer erlaubt – niemand wird ausgesperrt.
func storageDeptChangeOK(all bool, canIn func(string) bool, oldEff, newOwn, newEff string) (ok bool, why string) {
	if all {
		return true, ""
	}
	if newOwn != "" && !canIn(newOwn) {
		return false, "Für diese Abteilung fehlt das Recht „Lager bearbeiten“."
	}
	if oldEff != "" && newEff == "" {
		return false, "Ohne Abteilung (für alle sichtbar) darf einen Lagerort nur stellen, wer das Lager überall bearbeiten darf."
	}
	if newEff != "" && newEff != oldEff && !canIn(newEff) {
		return false, "Der Lagerort käme damit in eine Abteilung, in der das Recht „Lager bearbeiten“ fehlt."
	}
	return true, ""
}
