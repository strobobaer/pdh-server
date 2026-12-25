package web

import (
	"context"
	"errors"
	"maps"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/modules/inventory"
)

// Stücklisten im Vorgang (0.82.313, Entwurf docs/superpowers/specs/2026-12-21-stuecklisten-ersatzteile-design.md):
// im Reiter „Ersatzteile“ von Störung, Ticket und Aufgabe eine Stückliste übernehmen und aus der Teileliste des Vorgangs eine
// Stückliste speichern.
//
//   - Übernehmen folgt „Material am Vorgang“ (record_material.go, materialGate): Bearbeiten-Recht der Art oder beteiligt,
//     nur an offenen Vorgängen. Die Stückliste selbst muss die Person sehen dürfen (inventory.view an ihrer Abteilung).
//   - „Gleich reservieren“: je Position reserviert PDH aus den Lagerorten, aus denen die Person für diesen Vorgang nehmen
//     darf (materialScope), das Teil mit der Menge der Stückliste mal Faktor – zuerst aus dem Ort mit dem größten Bestand.
//     Reicht der Bestand nicht, wird reserviert, was da ist; der Rest bleibt als Bedarf („nicht reserviert“) stehen.
//   - Ohne „Gleich reservieren“ und für Freitext-Teile wird nichts gebucht: Die Position steht als Bedarf am Vorgang
//     (Tabelle record_part_needs, Migration 433). Ein Bedarf mit angelegtem Teil lässt sich später reservieren.
//   - Die Stückliste bucht nichts. Gebucht wird nur über inventory.Service.Reserve, dieselbe Buchung wie „Ersatzteil reservieren“.
//   - Alle Wege liegen bewusst nicht in gateRules (wie pending-parts, perm_gate.go): Sie fragen materialGate. Nur „als Stückliste
//     speichern“ braucht zusätzlich inventory.bom (Regel in gateRules).

// bomKindOf: Art des Vorgangs in der URL (wie in completionKinds) → Art im Lager-Modul.
func bomKindOf(typ string) (string, bool) {
	if _, ok := completionKinds[typ]; !ok {
		return "", false
	}
	if typ == "maintenance" {
		return "maintenance_task", true
	}
	return typ, true
}

// bomRefColumn: Spalte des Vorgangs in stock_movements.
var bomRefColumn = map[string]string{"fault": "fault_id", "ticket": "ticket_id", "task": "task_id", "maintenance_task": "maintenance_task_id"}

const (
	bomFactorMax = 1000.0
	bomNeedsMax  = 500
)

func bomRound3(x float64) float64 { return math.Round(x*1000) / 1000 }

type bomNeedRow struct {
	ID, PartID, Number, Name, Unit, BomName, QtyText string
	Free                                             bool
}

type bomUseRow struct{ Name, When, Factor string }

type bomPick struct {
	ID, Name, Dept string
	Items, Free    int
}

// bomCardData: der Kasten „Stücklisten“ im Reiter „Ersatzteile“.
type bomCardData struct {
	Lang, Type, ID string
	CanApply       bool // Vorgang offen und die Person darf Material nehmen
	CanRemove      bool // die Person darf Material am Vorgang zurücknehmen: Bedarf entfernen
	CanSave        bool // inventory.bom (und sie darf den Vorgang sehen)
	CanCreate      bool // inventory.create: „Teil anlegen“ bei einem Bedarf ohne Teil
	Depts          []partnerOption
	Boms           []bomPick
	Needs          []bomNeedRow
	Uses           []bomUseRow
}

func (d bomCardData) Language() string { return d.Lang }

func bomJSONErr(w http.ResponseWriter, code int, msg string) {
	completionJSON(w, code, map[string]any{"success": false, "error": msg})
}

// BomCard: GET /inventory/boms/card/{type}/{id} – HTML des Kastens. 204: für diese Person gibt es hier nichts zu zeigen.
func (h *Handler) BomCard(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	typ, id := chi.URLParam(r, "type"), strings.ToLower(chi.URLParam(r, "id"))
	kind, ok := bomKindOf(typ)
	if !ok || !bareUUIDRe.MatchString(id) || h.db == nil {
		http.NotFound(w, r)
		return
	}
	mv := h.materialView(r, typ, id)
	if !mv.Reserve && !mv.Remove {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	ctx := r.Context()
	d := bomCardData{Lang: h.requestLang(r), Type: typ, ID: id, CanApply: mv.Reserve, CanRemove: mv.Remove,
		CanSave: h.hasPerm(r, permPartBom), CanCreate: h.hasPerm(r, "inventory.create")}
	rows, err := h.db.Query(ctx, `SELECT n.id::text, COALESCE(n.part_id::text, ''), n.free_number,
			CASE WHEN n.part_id IS NULL THEN n.free_name ELSE COALESCE(sp.name, n.free_name) END,
			n.unit, COALESCE(b.name, ''), n.qty::float8, COALESCE(n.bom_id::text, '')
		FROM record_part_needs n LEFT JOIN spare_parts sp ON sp.id = n.part_id LEFT JOIN part_boms b ON b.id = n.bom_id
		WHERE n.kind = $1 AND n.ref_id = $2::uuid ORDER BY n.created_at, n.id`, kind, id)
	if err != nil {
		componentLog("lager").Error().Err(err).Msg("stückliste im vorgang: bedarf laden")
		http.Error(w, tr(d.Lang, "Die Stücklisten konnten nicht geladen werden."), http.StatusInternalServerError)
		return
	}
	needBoms := []string{} // Stückliste je Bedarfszeile (Anlage im Bau: Name neutral)
	for rows.Next() {
		var n bomNeedRow
		var qty float64
		var bomID string
		if err := rows.Scan(&n.ID, &n.PartID, &n.Number, &n.Name, &n.Unit, &n.BomName, &qty, &bomID); err != nil {
			rows.Close()
			http.Error(w, tr(d.Lang, "Die Stücklisten konnten nicht geladen werden."), http.StatusInternalServerError)
			return
		}
		n.Free, n.QtyText = n.PartID == "", formatQty(qty)
		d.Needs, needBoms = append(d.Needs, n), append(needBoms, bomID)
	}
	rows.Close()
	// Stückliste einer Anlage im Bau: an fremden Vorgängen nennt sie für Nicht-Beteiligte keinen Namen.
	neutral := func(bomID, name string) string {
		if u := getUser(r); bomID != "" && h.recordLocked(ctx, u.ID, string(u.Role), partBomRef, bomID) {
			return tr(d.Lang, constructionNeutralName)
		}
		return name
	}
	for i := range d.Needs {
		d.Needs[i].BomName = neutral(needBoms[i], d.Needs[i].BomName)
	}
	urows, err := h.db.Query(ctx, `SELECT COALESCE(b.name, u.bom_name), u.factor::float8, u.created_at, COALESCE(u.bom_id::text, '')
		FROM part_bom_uses u LEFT JOIN part_boms b ON b.id = u.bom_id
		WHERE u.kind = $1 AND u.ref_id = $2::uuid ORDER BY u.created_at DESC, u.id LIMIT 20`, kind, id)
	if err == nil {
		useBoms := []string{} // erst nach dem Lesen prüfen (keine Abfrage bei offenem Ergebnis)
		for urows.Next() {
			var u bomUseRow
			var f float64
			var at time.Time
			var bomID string
			if urows.Scan(&u.Name, &f, &at, &bomID) == nil {
				u.Factor, u.When = formatQty(f), at.In(workLocation).Format("02.01.2006 15:04")
				d.Uses, useBoms = append(d.Uses, u), append(useBoms, bomID)
			}
		}
		urows.Close()
		for i := range d.Uses {
			d.Uses[i].Name = neutral(useBoms[i], d.Uses[i].Name)
		}
	}
	if d.CanApply {
		d.Boms = h.bomPicks(r)
	}
	if d.CanSave {
		d.Depts = h.bomDeptOptions(r)
		d.CanSave = len(d.Depts) > 0 || h.bomTargetOK(r, "")
	}
	if len(d.Boms) == 0 && len(d.Needs) == 0 && len(d.Uses) == 0 && !d.CanSave {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	h.renderFragment(w, "bom-card", d)
}

// bomPicks: die aktiven Stücklisten mit Positionen, die die Person sehen darf.
func (h *Handler) bomPicks(r *http.Request) []bomPick {
	rows, err := h.db.Query(r.Context(), `SELECT b.id::text, b.name, COALESCE(dp.name, ''), count(i.id), count(i.id) FILTER (WHERE i.part_id IS NULL)
		FROM part_boms b LEFT JOIN departments dp ON dp.id = b.department_id JOIN part_bom_items i ON i.bom_id = b.id
		WHERE b.active GROUP BY b.id, dp.name ORDER BY lower(b.name), b.id LIMIT `+strconv.Itoa(bomListMax))
	if err != nil {
		componentLog("lager").Error().Err(err).Msg("stückliste im vorgang: listen laden")
		return nil
	}
	defer rows.Close()
	var all []bomPick
	for rows.Next() {
		var p bomPick
		if rows.Scan(&p.ID, &p.Name, &p.Dept, &p.Items, &p.Free) == nil {
			all = append(all, p)
		}
	}
	ids := make([]string, len(all))
	for i, p := range all {
		ids[i] = p.ID
	}
	check := h.bomCheck(r, ids)
	var out []bomPick
	for _, p := range all {
		if check(p.ID, "inventory.view") {
			out = append(out, p)
		}
	}
	return out
}

// bomReserved: eine reservierte Menge (für die Antwort).
type bomReserved struct {
	Number, Name, Place string
	Qty                 float64
}

// bomReserve reserviert need von einem Teil für den Vorgang, soweit Bestand an erlaubten Lagerorten da ist (größter
// Bestand zuerst). Liefert, was reserviert wurde, und wie viel noch fehlt. Ein Fehler, der den Vorgang selbst betrifft
// (abgeschlossen, unbekannt), bricht ab; ein Ort, an dem es nicht klappt (z. B. gesperrt durch eine Inventur), wird übersprungen.
func (h *Handler) bomReserve(ctx context.Context, g materialGrant, kind, ref, part string, need float64) (done []bomReserved, rest float64, err error) {
	rest = need
	sc, err := h.materialScope(g)
	if err != nil {
		return nil, need, err
	}
	_, paths, _, err := h.loadStockPaths(ctx, sc)
	if err != nil {
		return nil, need, err
	}
	rows, err := h.db.Query(ctx, `SELECT st.storage_node_id::text, st.qty::float8, sp.part_number, sp.name
		FROM spare_part_stock st JOIN spare_parts sp ON sp.id = st.part_id
		WHERE st.part_id = $1::uuid AND sp.active AND st.qty > 0 AND st.storage_node_id = ANY($2::uuid[])
		ORDER BY st.qty DESC, st.storage_node_id`, part, slices.Collect(maps.Keys(paths)))
	if err != nil {
		return nil, need, err
	}
	type slot struct {
		node, num, name string
		qty             float64
	}
	var slots []slot
	for rows.Next() {
		var s slot
		if err := rows.Scan(&s.node, &s.qty, &s.num, &s.name); err != nil {
			rows.Close()
			return nil, need, err
		}
		slots = append(slots, s)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, need, err
	}
	uid := getUser(g.req).ID
	for _, s := range slots {
		if rest < 0.0005 {
			break
		}
		take := bomRound3(math.Min(rest, s.qty))
		if take <= 0 {
			continue
		}
		if _, err := h.inv.Reserve(inventory.OnceContext(g.req), kind, ref, part, s.node, take, uid); err != nil {
			var re *inventory.RecordError
			if errors.As(err, &re) {
				return done, rest, err
			}
			componentLog("lager").Warn().Err(err).Str("art", kind).Str("vorgang", ref).Msg("stückliste im vorgang: ort übersprungen")
			continue
		}
		done = append(done, bomReserved{Number: s.num, Name: s.name, Place: paths[s.node], Qty: take})
		rest = bomRound3(rest - take)
	}
	if rest < 0.0005 {
		rest = 0
	}
	return done, rest, nil
}

// bomAddNeed trägt einen Bedarf am Vorgang ein; gleiche Zeilen (Stückliste, Teil bzw. Nummer und Name) werden addiert.
func (h *Handler) bomAddNeed(ctx context.Context, kind, ref, bom, part, number, name, unit string, qty float64, uid string) error {
	_, err := h.db.Exec(ctx, `INSERT INTO record_part_needs (kind, ref_id, bom_id, part_id, free_number, free_name, unit, qty, created_by)
		VALUES ($1, $2::uuid, NULLIF($3,'')::uuid, NULLIF($4,'')::uuid, $5, $6, $7, $8, NULLIF($9,'')::uuid)
		ON CONFLICT (kind, ref_id, (COALESCE(bom_id, '00000000-0000-0000-0000-000000000000'::uuid)),
			(COALESCE(part_id, '00000000-0000-0000-0000-000000000000'::uuid)), (lower(free_number)), (lower(free_name)))
		DO UPDATE SET qty = record_part_needs.qty + EXCLUDED.qty`,
		kind, ref, bom, part, number, name, unit, qty, uid)
	return err
}

func (h *Handler) bomNeedCount(ctx context.Context, kind, ref string) (int, error) {
	var n int
	err := h.db.QueryRow(ctx, `SELECT count(*) FROM record_part_needs WHERE kind = $1 AND ref_id = $2::uuid`, kind, ref).Scan(&n)
	return n, err
}

// BomApply: POST /inventory/boms/apply – Felder type, id, bom, factor, reserve (1 = gleich reservieren).
func (h *Handler) BomApply(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	if foreignSite(r) {
		bomJSONErr(w, http.StatusForbidden, tr(lang, "Keine Berechtigung"))
		return
	}
	if err := r.ParseForm(); err != nil {
		bomJSONErr(w, http.StatusBadRequest, tr(lang, "Die Eingabe konnte nicht gelesen werden. Bitte noch einmal versuchen."))
		return
	}
	typ, id, bom := r.PostFormValue("type"), strings.ToLower(r.PostFormValue("id")), strings.ToLower(r.PostFormValue("bom"))
	kind, ok := bomKindOf(typ)
	if !ok || !bareUUIDRe.MatchString(id) || !bareUUIDRe.MatchString(bom) || h.db == nil || h.inv == nil {
		bomJSONErr(w, http.StatusNotFound, tr(lang, "Diese Stückliste gibt es nicht oder du darfst sie nicht sehen."))
		return
	}
	g, code, msg := h.materialGate(r, typ, id, MaterialReserve)
	if code != 0 {
		bomJSONErr(w, code, msg)
		return
	}
	ctx, uid := r.Context(), getUser(g.req).ID
	factor := 1.0
	if s := strings.TrimSpace(r.PostFormValue("factor")); s != "" {
		f, err := strconv.ParseFloat(strings.Replace(s, ",", ".", 1), 64)
		if err != nil || math.IsNaN(f) || f <= 0 || f > bomFactorMax {
			bomJSONErr(w, http.StatusBadRequest, tr(lang, "Der Faktor muss eine Zahl größer als 0 sein, zum Beispiel 2 oder 0,5."))
			return
		}
		factor = bomRound3(f)
		if factor <= 0 {
			bomJSONErr(w, http.StatusBadRequest, tr(lang, "Der Faktor ist zu klein."))
			return
		}
	}
	reserve := r.PostFormValue("reserve") == "1"
	// Die Stückliste: aktiv und für die Person sichtbar (sonst wie unbekannt)
	var bomName string
	var active bool
	err := h.db.QueryRow(ctx, `SELECT name, active FROM part_boms WHERE id = $1::uuid`, bom).Scan(&bomName, &active)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && (!active || !h.hasPermRec(g.req, "inventory.view", partBomRef, bom))) {
		bomJSONErr(w, http.StatusNotFound, tr(lang, "Diese Stückliste gibt es nicht oder du darfst sie nicht sehen."))
		return
	}
	if err != nil {
		componentLog("lager").Error().Err(err).Msg("stückliste übernehmen: laden")
		bomJSONErr(w, http.StatusInternalServerError, h.errText(r, err))
		return
	}
	type item struct {
		part, number, name, unit string
		qty                      float64
	}
	rows, err := h.db.Query(ctx, `SELECT COALESCE(i.part_id::text, ''),
			CASE WHEN i.part_id IS NULL THEN i.free_number ELSE COALESCE(sp.part_number, i.free_number) END,
			CASE WHEN i.part_id IS NULL THEN i.free_name ELSE COALESCE(sp.name, i.free_name) END,
			i.unit, i.qty::float8
		FROM part_bom_items i LEFT JOIN spare_parts sp ON sp.id = i.part_id
		WHERE i.bom_id = $1::uuid ORDER BY i.pos, i.created_at, i.id`, bom)
	if err != nil {
		bomJSONErr(w, http.StatusInternalServerError, h.errText(r, err))
		return
	}
	var items []item
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.part, &it.number, &it.name, &it.unit, &it.qty); err != nil {
			rows.Close()
			bomJSONErr(w, http.StatusInternalServerError, h.errText(r, err))
			return
		}
		items = append(items, it)
	}
	rows.Close()
	if len(items) == 0 {
		bomJSONErr(w, http.StatusBadRequest, tr(lang, "Diese Stückliste hat noch keine Positionen."))
		return
	}
	var already int
	_ = h.db.QueryRow(ctx, `SELECT count(*) FROM part_bom_uses WHERE bom_id = $1::uuid AND kind = $2 AND ref_id = $3::uuid`, bom, kind, id).Scan(&already)
	if n, err := h.bomNeedCount(ctx, kind, id); err != nil || n+len(items) > bomNeedsMax {
		bomJSONErr(w, http.StatusBadRequest, tr(lang, "Am Vorgang stehen schon sehr viele Bedarfe. Bitte erst Positionen abarbeiten."))
		return
	}
	var reserved []bomReserved
	var needs []map[string]any
	for _, it := range items {
		need := bomRound3(it.qty * factor)
		if need <= 0 {
			continue
		}
		rest := need
		if reserve && it.part != "" {
			done, left, err := h.bomReserve(ctx, g, kind, id, it.part, need)
			reserved = append(reserved, done...)
			rest = left
			if err != nil {
				var re *inventory.RecordError
				if errors.As(err, &re) {
					bomJSONErr(w, re.Status, tr(lang, re.Msg))
					return
				}
				componentLog("lager").Error().Err(err).Str("art", kind).Str("vorgang", id).Msg("stückliste übernehmen: reservieren")
				rest = need - sumReserved(done)
				if rest < 0 {
					rest = 0
				}
			}
		}
		if rest > 0 {
			if err := h.bomAddNeed(ctx, kind, id, bom, it.part, it.number, it.name, it.unit, rest, uid); err != nil {
				componentLog("lager").Error().Err(err).Msg("stückliste übernehmen: bedarf")
				bomJSONErr(w, http.StatusInternalServerError, h.errText(r, err))
				return
			}
			needs = append(needs, map[string]any{"number": it.number, "name": it.name, "qty": rest, "unit": it.unit, "free": it.part == ""})
		}
	}
	if _, err := h.db.Exec(ctx, `INSERT INTO part_bom_uses (bom_id, bom_name, kind, ref_id, factor, reserved, created_by)
		VALUES ($1::uuid, $2, $3, $4::uuid, $5, $6, NULLIF($7,'')::uuid)`, bom, bomName, kind, id, factor, reserve, uid); err != nil {
		componentLog("lager").Warn().Err(err).Msg("stückliste übernehmen: verlauf")
	}
	text := tr(lang, "%d Position(en) reserviert, %d als Bedarf vorgemerkt.", len(reserved), len(needs))
	if already > 0 {
		text += " " + tr(lang, "Diese Stückliste war hier schon übernommen – die Mengen sind dazugekommen.")
	}
	completionJSON(w, http.StatusOK, map[string]any{"success": true, "message": text, "reserved": reserved, "needs": needs,
		"repeat": already > 0, "booked": len(reserved) > 0})
}

func sumReserved(l []bomReserved) float64 {
	var s float64
	for _, x := range l {
		s += x.Qty
	}
	return bomRound3(s)
}

// bomNeedRec: ein Bedarf mit seinem Vorgang.
type bomNeedRec struct {
	ID, Kind, Ref, Part string
	Qty                 float64
}

func (h *Handler) bomLoadNeed(r *http.Request, id string) (bomNeedRec, error) {
	n := bomNeedRec{ID: id}
	err := h.db.QueryRow(r.Context(), `SELECT kind, ref_id::text, COALESCE(part_id::text, ''), qty::float8 FROM record_part_needs WHERE id = $1::uuid`, id).
		Scan(&n.Kind, &n.Ref, &n.Part, &n.Qty)
	return n, err
}

// BomNeedDelete: POST /inventory/boms/needs/{nid}/delete – einen Bedarf entfernen (wer Material am Vorgang nehmen darf).
func (h *Handler) BomNeedDelete(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	nid := strings.ToLower(chi.URLParam(r, "nid"))
	if foreignSite(r) || !bareUUIDRe.MatchString(nid) || h.db == nil {
		bomJSONErr(w, http.StatusForbidden, tr(lang, "Keine Berechtigung"))
		return
	}
	n, err := h.bomLoadNeed(r, nid)
	if errors.Is(err, pgx.ErrNoRows) {
		bomJSONErr(w, http.StatusNotFound, tr(lang, "Diesen Bedarf gibt es nicht mehr."))
		return
	}
	if err != nil {
		bomJSONErr(w, http.StatusInternalServerError, h.errText(r, err))
		return
	}
	if _, code, msg := h.materialGate(r, reservationTyp(n.Kind), n.Ref, MaterialRemove); code != 0 {
		bomJSONErr(w, code, msg)
		return
	}
	if _, err := h.db.Exec(r.Context(), `DELETE FROM record_part_needs WHERE id = $1::uuid`, nid); err != nil {
		bomJSONErr(w, http.StatusInternalServerError, h.errText(r, err))
		return
	}
	completionJSON(w, http.StatusOK, map[string]any{"success": true, "message": tr(lang, "Der Bedarf ist entfernt.")})
}

// BomNeedReserve: POST /inventory/boms/needs/{nid}/reserve – einen Bedarf mit angelegtem Teil reservieren, soweit Bestand da ist.
func (h *Handler) BomNeedReserve(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	nid := strings.ToLower(chi.URLParam(r, "nid"))
	if foreignSite(r) || !bareUUIDRe.MatchString(nid) || h.db == nil || h.inv == nil {
		bomJSONErr(w, http.StatusForbidden, tr(lang, "Keine Berechtigung"))
		return
	}
	ctx := r.Context()
	n, err := h.bomLoadNeed(r, nid)
	if errors.Is(err, pgx.ErrNoRows) {
		bomJSONErr(w, http.StatusNotFound, tr(lang, "Diesen Bedarf gibt es nicht mehr."))
		return
	}
	if err != nil {
		bomJSONErr(w, http.StatusInternalServerError, h.errText(r, err))
		return
	}
	g, code, msg := h.materialGate(r, reservationTyp(n.Kind), n.Ref, MaterialReserve)
	if code != 0 {
		bomJSONErr(w, code, msg)
		return
	}
	if n.Part == "" {
		bomJSONErr(w, http.StatusBadRequest, tr(lang, "Dieses Teil ist im Lager noch nicht angelegt. Es lässt sich erst reservieren, wenn es angelegt ist."))
		return
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		bomJSONErr(w, http.StatusInternalServerError, h.errText(r, err))
		return
	}
	defer tx.Rollback(ctx) //nolint:errcheck // nach Commit wirkungslos
	var qty float64
	if err := tx.QueryRow(ctx, `SELECT qty::float8 FROM record_part_needs WHERE id = $1::uuid FOR UPDATE`, nid).Scan(&qty); err != nil {
		bomJSONErr(w, http.StatusNotFound, tr(lang, "Diesen Bedarf gibt es nicht mehr."))
		return
	}
	done, rest, err := h.bomReserve(ctx, g, n.Kind, n.Ref, n.Part, qty)
	var re *inventory.RecordError
	if err != nil && errors.As(err, &re) {
		bomJSONErr(w, re.Status, tr(lang, re.Msg))
		return
	}
	if err != nil {
		componentLog("lager").Error().Err(err).Msg("bedarf reservieren")
		rest = bomRound3(qty - sumReserved(done))
	}
	if len(done) > 0 {
		if rest > 0 {
			_, err = tx.Exec(ctx, `UPDATE record_part_needs SET qty = $2 WHERE id = $1::uuid`, nid, rest)
		} else {
			_, err = tx.Exec(ctx, `DELETE FROM record_part_needs WHERE id = $1::uuid`, nid)
		}
		if err == nil {
			err = tx.Commit(ctx)
		}
		if err != nil {
			bomJSONErr(w, http.StatusInternalServerError, h.errText(r, err))
			return
		}
	}
	text := tr(lang, "Reserviert.")
	switch {
	case len(done) == 0:
		text = tr(lang, "Es ist kein Bestand an einem Lagerort da, aus dem du für diesen Vorgang nehmen darfst. Der Bedarf bleibt stehen.")
	case rest > 0:
		text = tr(lang, "Teilweise reserviert: es fehlen noch %s.", formatQty(rest))
	}
	completionJSON(w, http.StatusOK, map[string]any{"success": len(done) > 0, "message": text, "reserved": done, "booked": len(done) > 0})
}

// BomFromRecord: POST /inventory/boms/from-record – Felder type, id, name, department_id: die Teile des Vorgangs (reserviert,
// verbraucht und als Bedarf vorgemerkt) als neue Stückliste speichern. Verlangt inventory.bom (gateRules) und das Recht, am
// Vorgang Material zu nehmen.
func (h *Handler) BomFromRecord(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	if foreignSite(r) {
		bomJSONErr(w, http.StatusForbidden, tr(lang, "Keine Berechtigung"))
		return
	}
	if err := r.ParseForm(); err != nil {
		bomJSONErr(w, http.StatusBadRequest, tr(lang, "Die Eingabe konnte nicht gelesen werden. Bitte noch einmal versuchen."))
		return
	}
	typ, id := r.PostFormValue("type"), strings.ToLower(r.PostFormValue("id"))
	kind, ok := bomKindOf(typ)
	if !ok || !bareUUIDRe.MatchString(id) || h.db == nil {
		bomJSONErr(w, http.StatusNotFound, tr(lang, "Diesen Vorgang gibt es nicht."))
		return
	}
	g, code, msg := h.materialGate(r, typ, id, MaterialRemove)
	if code != 0 {
		bomJSONErr(w, code, msg)
		return
	}
	f, msg := bomHeaderFrom(r)
	if msg != "" {
		bomJSONErr(w, http.StatusBadRequest, tr(lang, msg))
		return
	}
	if !h.bomTargetOK(g.req, f.dept) {
		bomJSONErr(w, http.StatusForbidden, tr(lang, "Dafür fehlt dir das Recht in dieser Abteilung."))
		return
	}
	ctx := r.Context()
	col := bomRefColumn[kind]
	rows, err := h.db.Query(ctx, `
		WITH src AS (
			SELECT rv.part_id, rv.qty FROM spare_part_reservations rv WHERE rv.kind = $1 AND rv.ref_id = $2::uuid
			UNION ALL
			SELECT sm.part_id, sm.qty FROM stock_movements sm WHERE sm.type::text = 'consume' AND sm.`+col+` = $2::uuid
		)
		SELECT s.part_id::text, sp.part_number, sp.name, COALESCE(sp.unit, ''), sum(s.qty)::float8
		FROM src s JOIN spare_parts sp ON sp.id = s.part_id
		GROUP BY s.part_id, sp.part_number, sp.name, sp.unit ORDER BY sp.part_number, s.part_id`, kind, id)
	if err != nil {
		componentLog("lager").Error().Err(err).Msg("stückliste aus vorgang: teile laden")
		bomJSONErr(w, http.StatusInternalServerError, h.errText(r, err))
		return
	}
	type line struct {
		part, number, name, unit string
		qty                      float64
	}
	var lines []line
	byPart := map[string]int{}
	for rows.Next() {
		var l line
		if err := rows.Scan(&l.part, &l.number, &l.name, &l.unit, &l.qty); err != nil {
			rows.Close()
			bomJSONErr(w, http.StatusInternalServerError, h.errText(r, err))
			return
		}
		byPart[l.part] = len(lines)
		lines = append(lines, l)
	}
	rows.Close()
	nrows, err := h.db.Query(ctx, `SELECT COALESCE(n.part_id::text, ''), CASE WHEN n.part_id IS NULL THEN n.free_number ELSE COALESCE(sp.part_number, n.free_number) END,
			CASE WHEN n.part_id IS NULL THEN n.free_name ELSE COALESCE(sp.name, n.free_name) END, n.unit, n.qty::float8
		FROM record_part_needs n LEFT JOIN spare_parts sp ON sp.id = n.part_id WHERE n.kind = $1 AND n.ref_id = $2::uuid ORDER BY n.created_at, n.id`, kind, id)
	if err != nil {
		bomJSONErr(w, http.StatusInternalServerError, h.errText(r, err))
		return
	}
	for nrows.Next() {
		var l line
		if err := nrows.Scan(&l.part, &l.number, &l.name, &l.unit, &l.qty); err != nil {
			nrows.Close()
			bomJSONErr(w, http.StatusInternalServerError, h.errText(r, err))
			return
		}
		if i, found := byPart[l.part]; found && l.part != "" {
			lines[i].qty += l.qty
			continue
		}
		lines = append(lines, l)
	}
	nrows.Close()
	if len(lines) == 0 {
		bomJSONErr(w, http.StatusBadRequest, tr(lang, "An diesem Vorgang stehen noch keine Teile, die sich als Stückliste speichern ließen."))
		return
	}
	if len(lines) > bomMaxItems {
		bomJSONErr(w, http.StatusBadRequest, tr(lang, "Das sind zu viele Positionen für eine Stückliste."))
		return
	}
	uid := getUser(g.req).ID
	tx, err := h.db.Begin(ctx)
	if err != nil {
		bomJSONErr(w, http.StatusInternalServerError, h.errText(r, err))
		return
	}
	defer tx.Rollback(ctx) //nolint:errcheck // nach Commit wirkungslos
	var bomID string
	err = tx.QueryRow(ctx, `INSERT INTO part_boms (name, description, department_id, created_by, updated_by)
		VALUES ($1, $2, NULLIF($3,'')::uuid, NULLIF($4,'')::uuid, NULLIF($4,'')::uuid) RETURNING id::text`, f.name, f.desc, f.dept, uid).Scan(&bomID)
	if bomIsUnique(err) {
		bomJSONErr(w, http.StatusConflict, tr(lang, "Eine Stückliste mit diesem Namen gibt es in dieser Abteilung schon."))
		return
	}
	for i, l := range lines {
		if err != nil {
			break
		}
		q := bomRound3(l.qty)
		if q <= 0 {
			q = 0.001
		}
		_, err = tx.Exec(ctx, `INSERT INTO part_bom_items (bom_id, pos, part_id, free_number, free_name, qty, unit)
			VALUES ($1::uuid, $2, NULLIF($3,'')::uuid, $4, $5, $6, $7)`, bomID, i+1, l.part, truncateRunes0(l.number, bomNumberMax), truncateRunes0(l.name, bomNameMax), q, truncateRunes0(l.unit, bomUnitMax))
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		componentLog("lager").Error().Err(err).Msg("stückliste aus vorgang speichern")
		bomJSONErr(w, http.StatusInternalServerError, h.errText(r, err))
		return
	}
	completionJSON(w, http.StatusOK, map[string]any{"success": true, "bom": bomID, "url": "/inventory/boms?bom=" + bomID,
		"message": tr(lang, "Die Stückliste „%s“ ist gespeichert (%d Positionen).", f.name, len(lines))})
}

// truncateRunes0: kürzt auf n Zeichen ohne Auslassungszeichen (Feldlängen der Tabelle).
func truncateRunes0(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}
