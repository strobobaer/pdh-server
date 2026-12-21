package web

import (
	"errors"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"pdh/internal/modules/inventory"
)

// Stücklisten bei den Ersatzteilen (0.82.312, Entwurf docs/superpowers/specs/2026-12-21-stuecklisten-ersatzteile-design.md).
//
// Eine Stückliste ist eine benannte Liste von Ersatzteilen mit Menge. Sie ist reine Planung und bucht nichts
// (Tabellen part_boms und part_bom_items, Migration 432). Seite: Lager → Stücklisten (/inventory/boms).
//
//   - Sehen: inventory.view an der Abteilung der Stückliste (Stückliste ohne Abteilung: für alle mit dem Recht).
//   - Anlegen und pflegen: inventory.bom (hasPermRec am Datensatz „part_bom“), das Ziel einer Abteilung zusätzlich über
//     scopeHome/hasPermIn. Endgültig löschen nur inventory.admin (Bereichsadministrator Lager); sonst „inaktiv setzen“.
//   - Eine Position ist ein angelegtes Teil (part_id) oder ein Freitext-Teil („nicht im Lager“). Nummer und Name stehen
//     immer in der Zeile; wird das Teil gelöscht, bleibt die Position als Freitext stehen.

const (
	partBomRef  = "part_bom"      // Datensatzart der Stücklisten (perm_gate.go, Abteilungsprüfung)
	permPartBom = "inventory.bom" // Stücklisten anlegen und pflegen

	bomNameMax   = 200
	bomNumberMax = 120
	bomUnitMax   = 30
	bomNoteMax   = 500
	bomDescMax   = 2000
	bomMaxItems  = 500
	bomListMax   = 2000
)

// bomListRow: eine Stückliste in der Liste links.
type bomListRow struct {
	ID, Name, Dept string
	Active         bool
	Items          int
}

// bomItemView: eine Position der gewählten Stückliste.
type bomItemView struct {
	ID, PartID, Number, Name, Unit, Note string
	QtyText, QtyInput                    string
	Free                                 bool // kein angelegtes Teil: „nicht im Lager“
	Link                                 bool // die Person darf die Teilseite sehen
}

// bomView: die gewählte Stückliste samt Positionen.
type bomView struct {
	ID, Name, Description, DeptID, DeptName string
	InfraID, InfraPath                      string // Anlage, an der die Stückliste hängt (Migration 434), "" = keine
	Active, CanEdit, CanDelete              bool
	Items                                   []bomItemView
	FreeCount                               int
	EditItem                                string
}

// PartBomsPageData: Seite „Stücklisten“.
type PartBomsPageData struct {
	BaseData
	Boms      []bomListRow
	Cur       *bomView
	Depts     []partnerOption
	Infras    []partnerOption // Anlagen, an die die Person die gewählte Stückliste hängen darf (infrastructure.edit)
	Import    *bomImportView // Vorschau eines Datei-Imports (part_bom_import.go), nil = keine
	Query     string
	All       bool // auch inaktive zeigen
	NewMode   bool
	CanCreate bool
	Notice    string
	Err       string
}

// bomPageMessages: Meldungen der Seite (ok=…).
var bomPageMessages = map[string]string{
	"created":      "Die Stückliste ist angelegt.",
	"saved":        "Die Stückliste ist gespeichert.",
	"deleted":      "Die Stückliste ist gelöscht.",
	"item_saved":   "Die Position ist gespeichert.",
	"item_added":   "Die Position ist hinzugefügt.",
	"item_deleted": "Die Position ist entfernt.",
	"imported":     "Der Import ist übernommen.",
}

// bomCheck: Recht je Stückliste (Abteilung beachtet) für viele Stücklisten mit wenigen Abfragen; fällt bei einem Fehler auf
// den Einzelweg zurück.
func (h *Handler) bomCheck(r *http.Request, ids []string) func(id, perm string) bool {
	u := getUser(r)
	if u != nil && h.db != nil && h.rbac != nil {
		if check, ok := h.recordPermBatch(r.Context(), u.ID, string(u.Role), partBomRef, ids); ok {
			return func(id, perm string) bool { return h.hasPerm(r, perm) && check(id, perm) }
		}
	}
	return func(id, perm string) bool { return h.hasPermRec(r, perm, partBomRef, id) }
}

// bomTargetOK: darf die Person Stücklisten in dieser Abteilung ("" = ohne Abteilung, für alle) anlegen?
func (h *Handler) bomTargetOK(r *http.Request, dept string) bool {
	if dept == "" {
		all, _ := h.scopeHome(r, permPartBom)
		return all
	}
	if !bareUUIDRe.MatchString(dept) || !h.departmentExists(r, dept) {
		return false
	}
	return h.hasPermIn(r, permPartBom, []string{dept})
}

func (h *Handler) bomDeptOptions(r *http.Request) []partnerOption {
	var out []partnerOption
	for _, o := range h.simpleOptions(r.Context(), `SELECT id::text, name FROM departments WHERE active ORDER BY lower(name), id`) {
		if h.bomTargetOK(r, o.Value) {
			out = append(out, o)
		}
	}
	return out
}

// PartBomsPage: GET /inventory/boms[?bom=<id>|neu=1&q=…&alle=1]
func (h *Handler) PartBomsPage(w http.ResponseWriter, r *http.Request) {
	h.partBomsRender(w, r, nil)
}

// partBomsRender zeigt die Seite; imp ≠ nil: zusätzlich die Vorschau eines Imports (part_bom_import.go) und – bei einer
// bestehenden Stückliste – diese als gewählte.
func (h *Handler) partBomsRender(w http.ResponseWriter, r *http.Request, imp *bomImportView) {
	lang := h.requestLang(r)
	if u := getUser(r); u == nil || u.IsSystemUser || !h.hasPerm(r, "inventory.view") {
		http.Error(w, tr(lang, "Keine Berechtigung"), http.StatusForbidden)
		return
	}
	ctx, q := r.Context(), r.URL.Query()
	d := PartBomsPageData{
		BaseData: h.baseData(r, "inventory-boms", "Stücklisten", "Material"),
		Query:    strings.TrimSpace(q.Get("q")),
		All:      q.Get("alle") == "1",
		NewMode:  q.Get("neu") == "1",
		Notice:   tr(lang, bomPageMessages[q.Get("ok")]),
		Import:   imp,
	}
	if q.Get("ok") == "imported" {
		d.Notice = bomImportNotice(q)
	}
	if m := strings.TrimSpace(q.Get("fehler")); m != "" {
		d.Err = truncateRunes(m, 300)
	}
	fail := func(err error) {
		componentLog("lager").Error().Err(err).Msg("stücklisten laden")
		http.Error(w, tr(lang, "Die Stücklisten konnten nicht geladen werden. Bitte erneut versuchen."), http.StatusInternalServerError)
	}
	rows, err := h.db.Query(ctx, `SELECT b.id::text, b.name, COALESCE(dp.name, ''), b.active,
			(SELECT count(*) FROM part_bom_items i WHERE i.bom_id = b.id)
		FROM part_boms b LEFT JOIN departments dp ON dp.id = b.department_id
		WHERE ($1 OR b.active) AND ($2 = '' OR b.name ILIKE '%' || $2 || '%' OR b.description ILIKE '%' || $2 || '%')
		ORDER BY lower(b.name), b.id LIMIT `+strconv.Itoa(bomListMax), d.All, escapeLike(d.Query))
	if err != nil {
		fail(err)
		return
	}
	var all []bomListRow
	for rows.Next() {
		var x bomListRow
		if err := rows.Scan(&x.ID, &x.Name, &x.Dept, &x.Active, &x.Items); err != nil {
			rows.Close()
			fail(err)
			return
		}
		all = append(all, x)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		fail(err)
		return
	}
	ids := make([]string, len(all))
	for i, x := range all {
		ids[i] = x.ID
	}
	check := h.bomCheck(r, ids)
	for _, x := range all {
		if check(x.ID, "inventory.view") {
			d.Boms = append(d.Boms, x)
		}
	}
	d.CanCreate = h.hasPerm(r, permPartBom)
	if d.CanCreate || d.NewMode {
		d.Depts = h.bomDeptOptions(r)
		d.CanCreate = d.CanCreate && (len(d.Depts) > 0 || h.bomTargetOK(r, ""))
	}
	bomQ := q.Get("bom")
	if imp != nil && imp.BomID != "" {
		bomQ = imp.BomID
	}
	if id := strings.ToLower(bomQ); bareUUIDRe.MatchString(id) {
		if cur, err := h.bomLoad(r, id, q.Get("pos")); err != nil {
			fail(err)
			return
		} else if cur == nil {
			d.Err = tr(lang, "Diese Stückliste gibt es nicht oder du darfst sie nicht sehen.")
		} else {
			d.Cur = cur
			if cur.DeptID != "" && !slices.ContainsFunc(d.Depts, func(o partnerOption) bool { return o.Value == cur.DeptID }) {
				d.Depts = append(d.Depts, partnerOption{Value: cur.DeptID, Label: cur.DeptName}) // die jetzige Abteilung bleibt wählbar
			}
			if cur.CanEdit {
				d.Infras = h.bomInfraOptions(r, cur)
			}
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	h.render(w, "inventory_boms", d)
}

// bomLoad: die Stückliste samt Positionen für die Anzeige; nil = unbekannt oder nicht sichtbar. edit = Position im Bearbeiten.
func (h *Handler) bomLoad(r *http.Request, id, edit string) (*bomView, error) {
	ctx := r.Context()
	v := &bomView{ID: id}
	err := h.db.QueryRow(ctx, `SELECT b.name, b.description, COALESCE(b.department_id::text, ''), COALESCE(dp.name, ''), b.active,
			COALESCE(b.infrastructure_id::text, ''), COALESCE(`+assetPathExpr("b.infrastructure_id")+`, '')
		FROM part_boms b LEFT JOIN departments dp ON dp.id = b.department_id WHERE b.id = $1::uuid`, id).
		Scan(&v.Name, &v.Description, &v.DeptID, &v.DeptName, &v.Active, &v.InfraID, &v.InfraPath)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !h.hasPermRec(r, "inventory.view", partBomRef, id) {
		return nil, nil
	}
	v.CanEdit = h.hasPermRec(r, permPartBom, partBomRef, id)
	v.CanDelete = h.hasPermRec(r, "inventory.admin", partBomRef, id)
	if bareUUIDRe.MatchString(edit) && v.CanEdit {
		v.EditItem = strings.ToLower(edit)
	}
	rows, err := h.db.Query(ctx, `SELECT i.id::text, COALESCE(i.part_id::text, ''),
			CASE WHEN i.part_id IS NULL THEN i.free_number ELSE COALESCE(sp.part_number, i.free_number) END,
			CASE WHEN i.part_id IS NULL THEN i.free_name ELSE COALESCE(sp.name, i.free_name) END,
			i.unit, i.note, i.qty::float8
		FROM part_bom_items i LEFT JOIN spare_parts sp ON sp.id = i.part_id
		WHERE i.bom_id = $1::uuid ORDER BY i.pos, i.created_at, i.id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var it bomItemView
		var qty float64
		if err := rows.Scan(&it.ID, &it.PartID, &it.Number, &it.Name, &it.Unit, &it.Note, &qty); err != nil {
			return nil, err
		}
		it.Free = it.PartID == ""
		it.QtyText = formatQty(qty)
		it.QtyInput = it.QtyText
		if it.Free {
			v.FreeCount++
		}
		v.Items = append(v.Items, it)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var partIDs []string
	for _, it := range v.Items {
		if it.PartID != "" {
			partIDs = append(partIDs, it.PartID)
		}
	}
	if u := getUser(r); len(partIDs) > 0 && u != nil {
		if check, ok := h.recordPermBatch(ctx, u.ID, string(u.Role), "part", partIDs); ok {
			for i := range v.Items {
				v.Items[i].Link = v.Items[i].PartID != "" && check(v.Items[i].PartID, "inventory.view")
			}
		}
	}
	return v, nil
}

// bomBack: zurück zur Seite (gewählte Stückliste), mit Meldung (ok) oder Fehlertext.
func bomBack(w http.ResponseWriter, r *http.Request, id, ok, errMsg string) {
	u := "/inventory/boms"
	if id != "" {
		u += "?bom=" + url.QueryEscape(id)
	}
	switch {
	case errMsg != "":
		u += sepFor(u) + "fehler=" + url.QueryEscape(errMsg)
	case ok != "":
		u += sepFor(u) + "ok=" + url.QueryEscape(ok)
	}
	http.Redirect(w, r, u, http.StatusSeeOther)
}

func bomIsUnique(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "23505"
}

// bomHeader: die gelesenen Felder des Kopfes.
type bomHeader struct {
	name, desc, dept string
	infra            string // Anlage ("" = keine); nur gültig mit infraSet
	infraSet         bool   // das Formular nennt die Anlage (ältere Formulare tun es nicht: dann bleibt sie unverändert)
	active           bool
}

func bomHeaderFrom(r *http.Request) (bomHeader, string) {
	f := bomHeader{
		name:   strings.Join(strings.Fields(r.PostFormValue("name")), " "),
		desc:   strings.TrimSpace(strings.ToValidUTF8(strings.ReplaceAll(r.PostFormValue("description"), "\x00", ""), "")),
		dept:   strings.ToLower(strings.TrimSpace(r.PostFormValue("department_id"))),
		active: r.PostFormValue("active") != "0",
	}
	if _, ok := r.PostForm["infrastructure_id"]; ok {
		f.infraSet, f.infra = true, strings.ToLower(strings.TrimSpace(r.PostFormValue("infrastructure_id")))
	}
	switch {
	case f.infra != "" && !bareUUIDRe.MatchString(f.infra):
		return f, "Die Anlage ist ungültig."
	case f.name == "":
		return f, "Bitte einen Namen für die Stückliste eingeben."
	case utf8.RuneCountInString(f.name) > bomNameMax:
		return f, "Der Name ist zu lang."
	case utf8.RuneCountInString(f.desc) > bomDescMax:
		return f, "Die Beschreibung ist zu lang."
	case f.dept != "" && !bareUUIDRe.MatchString(f.dept):
		return f, "Die Abteilung ist ungültig."
	}
	return f, ""
}

// PartBomCreateWeb: POST /inventory/boms – neue Stückliste (name, description, department_id).
func (h *Handler) PartBomCreateWeb(w http.ResponseWriter, r *http.Request) {
	if foreignSite(r) || !h.hasPerm(r, permPartBom) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	if err := r.ParseForm(); err != nil {
		bomBack(w, r, "", "", "Die Eingabe konnte nicht gelesen werden. Bitte noch einmal versuchen.")
		return
	}
	f, msg := bomHeaderFrom(r)
	if msg != "" {
		bomBack(w, r, "", "", msg)
		return
	}
	if !h.bomTargetOK(r, f.dept) {
		bomBack(w, r, "", "", "Dafür fehlt dir das Recht in dieser Abteilung.")
		return
	}
	var id string
	err := h.db.QueryRow(r.Context(), `INSERT INTO part_boms (name, description, department_id, created_by, updated_by)
		VALUES ($1, $2, NULLIF($3,'')::uuid, NULLIF($4,'')::uuid, NULLIF($4,'')::uuid) RETURNING id::text`,
		f.name, f.desc, f.dept, getUser(r).ID).Scan(&id)
	switch {
	case bomIsUnique(err):
		bomBack(w, r, "", "", "Eine Stückliste mit diesem Namen gibt es in dieser Abteilung schon.")
		return
	case err != nil:
		componentLog("lager").Error().Err(err).Msg("stückliste anlegen")
		bomBack(w, r, "", "", plainErr(err))
		return
	}
	bomBack(w, r, id, "created", "")
}

// bomGuard: gemeinsame Prüfung der Schreibwege an einer Stückliste: gleiche Herkunft, gültige Kennung, Recht an der
// Abteilung der Stückliste. ok = false: die Antwort ist schon gegeben.
func (h *Handler) bomGuard(w http.ResponseWriter, r *http.Request, perm string) (id string, ok bool) {
	id = strings.ToLower(chi.URLParam(r, "id"))
	if foreignSite(r) || !bareUUIDRe.MatchString(id) || !h.hasPermRec(r, perm, partBomRef, id) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return "", false
	}
	if err := r.ParseForm(); err != nil {
		bomBack(w, r, id, "", "Die Eingabe konnte nicht gelesen werden. Bitte noch einmal versuchen.")
		return "", false
	}
	return id, true
}

// bomLock sperrt die Stückliste und prüft das Recht noch einmal an ihrer jetzigen Abteilung (sie kann sich geändert haben).
// code 0 = in Ordnung.
func (h *Handler) bomLock(r *http.Request, tx pgx.Tx, id, perm string) int {
	var one int
	err := tx.QueryRow(r.Context(), `SELECT 1 FROM part_boms WHERE id = $1::uuid FOR UPDATE`, id).Scan(&one)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return http.StatusNotFound
	case err != nil:
		return http.StatusInternalServerError
	case !h.hasPermRec(r, perm, partBomRef, id):
		return http.StatusForbidden
	}
	return 0
}

// PartBomEditWeb: POST /inventory/boms/{id}/edit – Name, Beschreibung, Abteilung, aktiv.
func (h *Handler) PartBomEditWeb(w http.ResponseWriter, r *http.Request) {
	id, ok := h.bomGuard(w, r, permPartBom)
	if !ok {
		return
	}
	f, msg := bomHeaderFrom(r)
	if msg != "" {
		bomBack(w, r, id, "", msg)
		return
	}
	ctx := r.Context()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		bomBack(w, r, id, "", plainErr(err))
		return
	}
	defer tx.Rollback(ctx) //nolint:errcheck // nach Commit wirkungslos
	switch h.bomLock(r, tx, id, permPartBom) {
	case http.StatusNotFound:
		http.NotFound(w, r)
		return
	case http.StatusForbidden:
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	case http.StatusInternalServerError:
		bomBack(w, r, id, "", "Die Stückliste konnte gerade nicht gespeichert werden.")
		return
	}
	// Das Ziel gilt einzeln: eine neue Abteilung muss die Person pflegen dürfen (eine unveränderte nicht noch einmal)
	var curDept string
	if err = tx.QueryRow(ctx, `SELECT COALESCE(department_id::text, '') FROM part_boms WHERE id = $1::uuid`, id).Scan(&curDept); err != nil {
		bomBack(w, r, id, "", plainErr(err))
		return
	}
	if f.dept != curDept && !h.bomTargetOK(r, f.dept) {
		bomBack(w, r, id, "", "Dafür fehlt dir das Recht in dieser Abteilung.")
		return
	}
	// Anlage anhängen oder lösen: zusätzlich infrastructure.edit an der alten und der neuen Anlage (am Datensatz)
	var curInfra string
	if err = tx.QueryRow(ctx, `SELECT COALESCE(infrastructure_id::text, '') FROM part_boms WHERE id = $1::uuid`, id).Scan(&curInfra); err != nil {
		bomBack(w, r, id, "", plainErr(err))
		return
	}
	newInfra := curInfra
	if f.infraSet && f.infra != curInfra {
		if msg := h.bomInfraChangeOK(r, curInfra, f.infra); msg != "" {
			bomBack(w, r, id, "", msg)
			return
		}
		newInfra = f.infra
	}
	_, err = tx.Exec(ctx, `UPDATE part_boms SET name = $2, description = $3, department_id = NULLIF($4,'')::uuid, active = $5,
			infrastructure_id = NULLIF($7,'')::uuid, updated_at = NOW(), updated_by = NULLIF($6,'')::uuid WHERE id = $1::uuid`,
		id, f.name, f.desc, f.dept, f.active, getUser(r).ID, newInfra)
	if err == nil && newInfra != curInfra {
		err = h.bomInfraHistory(ctx, tx, getUser(r).ID, f.name, curInfra, newInfra)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	switch {
	case bomIsUnique(err):
		bomBack(w, r, id, "", "Eine Stückliste mit diesem Namen gibt es in dieser Abteilung schon.")
	case err != nil:
		componentLog("lager").Error().Err(err).Msg("stückliste speichern")
		bomBack(w, r, id, "", plainErr(err))
	default:
		bomBack(w, r, id, "saved", "")
	}
}

// PartBomDeleteWeb: POST /inventory/boms/{id}/delete – endgültig löschen, nur Bereichsadministrator Lager (inventory.admin).
func (h *Handler) PartBomDeleteWeb(w http.ResponseWriter, r *http.Request) {
	id := strings.ToLower(chi.URLParam(r, "id"))
	if foreignSite(r) || !bareUUIDRe.MatchString(id) || !h.isAreaAdmin(r, partBomRef, id) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	tag, err := h.db.Exec(r.Context(), `DELETE FROM part_boms WHERE id = $1::uuid`, id)
	if err != nil {
		componentLog("lager").Error().Err(err).Msg("stückliste löschen")
		bomBack(w, r, id, "", plainErr(err))
		return
	}
	if tag.RowsAffected() == 0 {
		http.NotFound(w, r)
		return
	}
	bomBack(w, r, "", "deleted", "")
}

// bomItemForm: die gelesenen Felder einer Position.
type bomItemForm struct {
	number, name, unit, note string
	qty                      float64
}

func bomItemFormFrom(r *http.Request) (bomItemForm, string) {
	clean := func(s string) string { return strings.Join(strings.Fields(strings.ToValidUTF8(s, "")), " ") }
	f := bomItemForm{
		number: clean(r.PostFormValue("number")), name: clean(r.PostFormValue("name")),
		unit: clean(r.PostFormValue("unit")), note: strings.TrimSpace(strings.ToValidUTF8(strings.ReplaceAll(r.PostFormValue("note"), "\x00", ""), "")),
	}
	q, err := strconv.ParseFloat(strings.Replace(strings.TrimSpace(r.PostFormValue("qty")), ",", ".", 1), 64)
	switch {
	case f.number == "" && f.name == "":
		return f, "Bitte eine Teilenummer oder eine Bezeichnung eingeben."
	case err != nil || math.IsNaN(q) || math.IsInf(q, 0):
		return f, "Bitte eine Menge eingeben, zum Beispiel 2 oder 0,5."
	case q <= 0:
		return f, "Die Menge muss größer als 0 sein."
	case q > inventory.MaxQty:
		return f, "Die Menge ist zu groß."
	case utf8.RuneCountInString(f.number) > bomNumberMax, utf8.RuneCountInString(f.name) > bomNameMax,
		utf8.RuneCountInString(f.unit) > bomUnitMax, utf8.RuneCountInString(f.note) > bomNoteMax:
		return f, "Ein Feld ist zu lang."
	}
	f.qty = math.Round(q*1000) / 1000
	if f.qty <= 0 {
		return f, "Die Menge ist zu klein (höchstens drei Nachkommastellen)."
	}
	return f, ""
}

// bomResolved: Ergebnis der Zuordnung einer Eingabe zu einem Teil.
type bomResolved struct{ partID, number, name, unit string }

// bomResolvePart: ordnet die eingegebene Teilenummer einem aktiven, sichtbaren Teil zu. Ein unbekanntes oder nicht
// sichtbares Teil wird ein Freitext-Teil („nicht im Lager“) und braucht dann eine Bezeichnung (msg).
func (h *Handler) bomResolvePart(r *http.Request, f bomItemForm) (res bomResolved, msg string, err error) {
	res = bomResolved{number: f.number, name: f.name, unit: f.unit}
	if f.number != "" {
		var id, num, name, unit string
		err = h.db.QueryRow(r.Context(), `SELECT sp.id::text, sp.part_number, sp.name, COALESCE(sp.unit, '') FROM spare_parts sp
			WHERE sp.active AND lower(sp.part_number) = lower($1) ORDER BY sp.id LIMIT 1`, f.number).Scan(&id, &num, &name, &unit)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			err = nil
		case err != nil:
			return res, "", err
		case h.hasPermRec(r, "inventory.view", "part", id):
			res = bomResolved{partID: id, number: num, name: name, unit: f.unit}
			if res.unit == "" {
				res.unit = unit
			}
			return res, "", nil
		}
	}
	if res.name == "" {
		return res, "Die Teilenummer ist im Lager nicht bekannt. Bitte eine Bezeichnung eingeben – das Teil steht dann als „nicht im Lager“ in der Liste.", nil
	}
	return res, "", nil
}

// PartBomItemSaveWeb: POST /inventory/boms/{id}/items (neue Position) und /items/{iid}/edit (Position ändern).
func (h *Handler) PartBomItemSaveWeb(w http.ResponseWriter, r *http.Request) {
	id, ok := h.bomGuard(w, r, permPartBom)
	if !ok {
		return
	}
	iid := strings.ToLower(chi.URLParam(r, "iid"))
	creating := iid == ""
	if !creating && !bareUUIDRe.MatchString(iid) {
		http.NotFound(w, r)
		return
	}
	back := func(okCode, msg string) {
		if msg != "" && !creating {
			bomBackItem(w, r, id, iid, msg)
			return
		}
		bomBack(w, r, id, okCode, msg)
	}
	f, msg := bomItemFormFrom(r)
	if msg != "" {
		back("", msg)
		return
	}
	res, msg, err := h.bomResolvePart(r, f)
	if err != nil {
		componentLog("lager").Error().Err(err).Msg("stückliste: teil zuordnen")
		back("", plainErr(err))
		return
	}
	if msg != "" {
		back("", msg)
		return
	}
	ctx := r.Context()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		back("", plainErr(err))
		return
	}
	defer tx.Rollback(ctx) //nolint:errcheck // nach Commit wirkungslos
	switch h.bomLock(r, tx, id, permPartBom) {
	case http.StatusNotFound:
		http.NotFound(w, r)
		return
	case http.StatusForbidden:
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	case http.StatusInternalServerError:
		back("", "Die Position konnte gerade nicht gespeichert werden.")
		return
	}
	if creating {
		var n int
		if err = tx.QueryRow(ctx, `SELECT count(*) FROM part_bom_items WHERE bom_id = $1::uuid`, id).Scan(&n); err == nil && n >= bomMaxItems {
			back("", "Die Stückliste hat schon die größte Zahl an Positionen.")
			return
		}
		if err == nil {
			_, err = tx.Exec(ctx, `INSERT INTO part_bom_items (bom_id, pos, part_id, free_number, free_name, qty, unit, note)
				VALUES ($1::uuid, COALESCE((SELECT max(pos) + 1 FROM part_bom_items WHERE bom_id = $1::uuid), 1), NULLIF($2,'')::uuid, $3, $4, $5, $6, $7)`,
				id, res.partID, res.number, res.name, f.qty, res.unit, f.note)
		}
	} else {
		var tag pgconn.CommandTag
		tag, err = tx.Exec(ctx, `UPDATE part_bom_items SET part_id = NULLIF($3,'')::uuid, free_number = $4, free_name = $5, qty = $6, unit = $7, note = $8
			WHERE id = $2::uuid AND bom_id = $1::uuid`, id, iid, res.partID, res.number, res.name, f.qty, res.unit, f.note)
		if err == nil && tag.RowsAffected() == 0 {
			http.NotFound(w, r)
			return
		}
	}
	if err == nil {
		_, err = tx.Exec(ctx, `UPDATE part_boms SET updated_at = NOW(), updated_by = NULLIF($2,'')::uuid WHERE id = $1::uuid`, id, getUser(r).ID)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		componentLog("lager").Error().Err(err).Msg("stückliste: position speichern")
		back("", plainErr(err))
		return
	}
	if creating {
		bomBack(w, r, id, "item_added", "")
		return
	}
	bomBack(w, r, id, "item_saved", "")
}

// bomBackItem: zurück zur Seite mit der Position im Bearbeiten und dem Fehlertext.
func bomBackItem(w http.ResponseWriter, r *http.Request, id, iid, msg string) {
	http.Redirect(w, r, "/inventory/boms?bom="+url.QueryEscape(id)+"&pos="+url.QueryEscape(iid)+"&fehler="+url.QueryEscape(msg), http.StatusSeeOther)
}

// PartBomItemDeleteWeb: POST /inventory/boms/{id}/items/{iid}/delete – Position entfernen.
func (h *Handler) PartBomItemDeleteWeb(w http.ResponseWriter, r *http.Request) {
	id, ok := h.bomGuard(w, r, permPartBom)
	if !ok {
		return
	}
	iid := strings.ToLower(chi.URLParam(r, "iid"))
	if !bareUUIDRe.MatchString(iid) {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		bomBack(w, r, id, "", plainErr(err))
		return
	}
	defer tx.Rollback(ctx) //nolint:errcheck // nach Commit wirkungslos
	switch h.bomLock(r, tx, id, permPartBom) {
	case http.StatusNotFound:
		http.NotFound(w, r)
		return
	case http.StatusForbidden:
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	case http.StatusInternalServerError:
		bomBack(w, r, id, "", "Die Position konnte gerade nicht entfernt werden.")
		return
	}
	tag, err := tx.Exec(ctx, `DELETE FROM part_bom_items WHERE id = $2::uuid AND bom_id = $1::uuid`, id, iid)
	if err == nil && tag.RowsAffected() > 0 {
		_, err = tx.Exec(ctx, `UPDATE part_boms SET updated_at = NOW(), updated_by = NULLIF($2,'')::uuid WHERE id = $1::uuid`, id, getUser(r).ID)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		componentLog("lager").Error().Err(err).Msg("stückliste: position entfernen")
		bomBack(w, r, id, "", plainErr(err))
		return
	}
	bomBack(w, r, id, "item_deleted", "")
}
