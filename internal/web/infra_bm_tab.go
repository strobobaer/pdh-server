package web

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
)

// Reiter „Betriebsmittel“ am Anlagenstamm (0.82.413): Ausgaben, Rückgaben und Bruch/Schwund, die auf die
// Anlage samt Unteranlagen gebucht sind – nur gültige Fassungen (bm_issues_valid: ohne stornierte und
// berichtigte). Die Summe je Artikel sehen alle, die die Anlage sehen. Einzelbuchungen wie in der
// Auswertung: die eigenen jede Person, fremde nur mit bm.issue an der Ausgabestelle.

const infraBMRowsMax = 500

type infraBMSum struct{ Part, Unit, Issued, Returned, Lost, Cost string }

type infraBMRow struct{ At, Kind, Person, Part, Qty, Unit, Cost, Plant string }

type infraBMData struct {
	Lang   string
	Sums   []infraBMSum
	Total  string
	Rows   []infraBMRow
	Hidden bool // es gibt Buchungen anderer, die die Person nicht einzeln sieht
	Capped bool
	Err    string
}

func (d infraBMData) Language() string { return d.Lang }

// infraBMScope: die Anlage samt Unteranlagen, ohne gesperrte Anlagen im Bau und was darunter liegt.
func (h *Handler) infraBMScope(r *http.Request, id string) ([]string, map[string]string, error) {
	rows, err := h.db.Query(r.Context(), `WITH RECURSIVE sub AS (
			SELECT id, name FROM infrastructure WHERE id = $1::uuid
			UNION SELECT i.id, i.name FROM infrastructure i JOIN sub ON i.parent_id = sub.id
		) SELECT id::text, name FROM sub`, id)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	names := map[string]string{}
	for rows.Next() {
		var x, name string
		if err := rows.Scan(&x, &name); err != nil {
			return nil, nil, err
		}
		names[x] = name
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	tree, err := h.infraTreeForErr(r)
	if err != nil {
		return nil, nil, err
	}
	for _, n := range tree {
		if n.Locked && n.ID != id {
			for x := range infraSubtreeIDs(tree, n.ID) {
				delete(names, x)
			}
		}
	}
	ids := make([]string, 0, len(names))
	for x := range names {
		ids = append(ids, x)
	}
	return ids, names, nil
}

// infraBMTab: den Reiter gibt es, sobald etwas auf die Anlage oder darunter gebucht ist.
func (h *Handler) infraBMTab(ctx context.Context, id string) bool {
	if h.db == nil {
		return false
	}
	var has bool
	if err := h.db.QueryRow(ctx, `WITH RECURSIVE sub AS (
			SELECT id FROM infrastructure WHERE id = $1::uuid
			UNION SELECT i.id FROM infrastructure i JOIN sub ON i.parent_id = sub.id
		) SELECT EXISTS (SELECT 1 FROM bm_issues_valid WHERE infrastructure_id IN (SELECT id FROM sub))`, id).Scan(&has); err != nil {
		componentLog("bm").Warn().Err(err).Str("anlage", id).Msg("betriebsmittel der anlage prüfen")
	}
	return has
}

// InfraBMTab: GET /infrastructure/{id}/bm-tab – Fragment des Reiters „Betriebsmittel“.
func (h *Handler) InfraBMTab(w http.ResponseWriter, r *http.Request) {
	id := strings.ToLower(chi.URLParam(r, "id"))
	if !bareUUIDRe.MatchString(id) || h.db == nil || !h.hasPermRec(r, "infrastructure.view", "infrastructure", id) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	d := infraBMData{Lang: h.requestLang(r)}
	if err := h.infraBMLoad(r, id, &d); err != nil {
		componentLog("bm").Error().Err(err).Str("anlage", id).Msg("betriebsmittel der anlage laden")
		d = infraBMData{Lang: d.Lang, Err: tr(d.Lang, "Die Buchungen konnten nicht geladen werden. Bitte erneut versuchen.")}
	}
	w.Header().Set("Cache-Control", "no-store")
	h.renderFragment(w, "infra-bm", d)
}

func (h *Handler) infraBMLoad(r *http.Request, id string, d *infraBMData) error {
	ctx := r.Context()
	ids, plants, err := h.infraBMScope(r, id)
	if err != nil {
		return err
	}
	rows, err := h.db.Query(ctx, `SELECT sp.part_number || ' · ' || sp.name, COALESCE(sp.unit, ''),
			COALESCE(SUM(b.qty) FILTER (WHERE b.kind = 'issue'), 0)::float8,
			COALESCE(SUM(b.qty) FILTER (WHERE b.kind = 'return'), 0)::float8,
			COALESCE(SUM(b.qty) FILTER (WHERE b.kind = 'loss'), 0)::float8,
			SUM(b.cost)::float8, SUM(SUM(b.cost)) OVER ()::float8
		FROM bm_issues_valid b JOIN spare_parts sp ON sp.id = b.part_id
		WHERE b.infrastructure_id = ANY($1::uuid[])
		GROUP BY sp.id, sp.part_number, sp.name, sp.unit ORDER BY sp.name, sp.part_number`, ids)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var x infraBMSum
		var out, back, lost, cost, total float64
		if err := rows.Scan(&x.Part, &x.Unit, &out, &back, &lost, &cost, &total); err != nil {
			return err
		}
		x.Issued, x.Returned, x.Lost, x.Cost = formatQty(out), formatQty(back), formatQty(lost), formatMoney(cost)
		d.Sums, d.Total = append(d.Sums, x), formatMoney(total)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()

	// Einzelbuchungen: die Rechte je Ausgabestelle vorab (keine Abfrage während einer offenen Abfrage)
	stations, err := h.db.Query(ctx, `SELECT DISTINCT storage_node_id::text FROM bm_issues_valid WHERE infrastructure_id = ANY($1::uuid[])`, ids)
	if err != nil {
		return err
	}
	defer stations.Close()
	var all []string
	for stations.Next() {
		var n string
		if err := stations.Scan(&n); err != nil {
			return err
		}
		all = append(all, n)
	}
	if err := stations.Err(); err != nil {
		return err
	}
	stations.Close()
	allowed := []string{}
	for _, n := range all {
		if h.hasPermRec(r, "bm.issue", "storage", n) {
			allowed = append(allowed, n)
		}
	}
	uid := ""
	if u := getUser(r); u != nil {
		uid = u.ID
	}
	const see = ` AND (b.storage_node_id = ANY($2::uuid[]) OR b.person_id = NULLIF($3, '')::uuid)`
	if err := h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM bm_issues_valid b WHERE b.infrastructure_id = ANY($1::uuid[]) AND NOT (FALSE`+
		strings.Replace(see, " AND (", " OR ", 1)+`)`, ids, allowed, uid).Scan(&d.Hidden); err != nil {
		return err
	}
	list, err := h.db.Query(ctx, `SELECT b.created_at, b.kind, i.loss_charged IS TRUE, TRIM(u.first_name || ' ' || u.last_name),
			sp.part_number || ' · ' || sp.name, b.qty::float8, COALESCE(sp.unit, ''), b.cost::float8, b.infrastructure_id::text
		FROM bm_issues_valid b JOIN bm_issues i ON i.id = b.id JOIN users u ON u.id = b.person_id JOIN spare_parts sp ON sp.id = b.part_id
		WHERE b.infrastructure_id = ANY($1::uuid[])`+see+`
		ORDER BY b.created_at DESC, b.id DESC LIMIT $4`, ids, allowed, uid, infraBMRowsMax+1)
	if err != nil {
		return err
	}
	defer list.Close()
	for list.Next() {
		var x infraBMRow
		var at time.Time
		var kind, plant string
		var charged bool
		var qty, cost float64
		if err := list.Scan(&at, &kind, &charged, &x.Person, &x.Part, &qty, &x.Unit, &cost, &plant); err != nil {
			return err
		}
		if len(d.Rows) >= infraBMRowsMax {
			d.Capped = true
			break
		}
		switch {
		case kind == "issue":
			x.Kind = "Ausgabe"
		case kind == "return":
			x.Kind = "Rückgabe"
		case charged:
			x.Kind = "Bruch/Schwund (verrechnet)"
		default:
			x.Kind = "Bruch/Schwund (ohne Verrechnung)"
		}
		x.At, x.Qty, x.Cost = at.In(workLocation).Format("02.01.2006 15:04"), formatQty(qty), formatMoney(cost)
		if plant != id {
			x.Plant = plants[plant]
		}
		d.Rows = append(d.Rows, x)
	}
	return list.Err()
}
