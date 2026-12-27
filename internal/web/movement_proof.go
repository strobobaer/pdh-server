package web

// Nachweis in den Lagerbewegungen (Inventur Paket A): Preis und Wertänderung, Storno samt Grund,
// Verweis auf die Inventur, berichtigte Betriebsmittel-Ausgaben und das Formular „Stornieren“.
//
// Die Zeilen im Lagerbuch sind festgeschrieben. „Berichtigen“ einer Betriebsmittel-Ausgabe legt
// deshalb nur in bm_issues eine neue Fassung an; die Liste zeigt die berichtigten Angaben
// (movesBMJoin), das Detail daneben auch den ursprünglichen Stand.

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// movesBMJoin: die geltende berichtigte Fassung einer Betriebsmittel-Ausgabe zur Bewegung sm
// (beim Storno: zur stornierten Bewegung). Ohne Berichtigung bleibt bmc leer.
const movesBMJoin = `
	  LEFT JOIN bm_issues bmc ON bmc.movement_id = COALESCE(sm.cancels_id, sm.id) AND bmc.superseded_at IS NULL AND bmc.replaces_id IS NOT NULL
	  LEFT JOIN users bmu ON bmu.id = bmc.person_id`

// movesBMEffSQL: wirksame Anlage – nach einer Berichtigung die berichtigte (auch: keine mehr).
var movesBMEffSQL = `CASE WHEN bmc.id IS NOT NULL THEN bmc.infrastructure_id ELSE ` + movesEffSQL + ` END`

// movesBMRefSQL: Referenz – nach einer Berichtigung mit der berichtigten Person.
const movesBMRefSQL = `CASE WHEN bmc.id IS NOT NULL AND sm.reference ~ '^(Storno von )?(Ausgabe an|Rückgabe von) '
	    THEN CASE WHEN sm.reference LIKE 'Storno von %' THEN 'Storno von ' ELSE '' END
	         || CASE bmc.kind WHEN 'issue' THEN 'Ausgabe an ' ELSE 'Rückgabe von ' END
	         || COALESCE(NULLIF(btrim(concat_ws(' ', bmu.first_name, bmu.last_name)), ''), bmu.username, '')
	    ELSE COALESCE(sm.reference, '') END`

// movementProof: Zusatzangaben einer Bewegung für Liste und Detail.
type movementProof struct {
	Price, Value    string // "" = Preis zum Buchungszeitpunkt unbekannt
	StocktakeID     string
	StocktakeNumber string
	Reason          string // Grund von Storno oder Korrektur
	StornoOf        string // Stornobuchung: „Buchung vom …“
	CancelledAt     string // stornierte Buchung: wann, von wem, warum
	CancelledBy     string
	CancelReason    string
	Rewritten       bool // vor der Festschreibung aus einer Reservierung umgeschrieben
	Corrected       bool // Betriebsmittel-Ausgabe später berichtigt
}

// movementProofs ergänzt die Zeilen um Preis, Wert, Storno und Inventurbezug (eine Abfrage).
func (h *Handler) movementProofs(ctx context.Context, rows []MovementRow) error {
	if len(rows) == 0 {
		return nil
	}
	at := make(map[string]int, len(rows))
	ids := make([]string, len(rows))
	for i := range rows {
		ids[i], at[rows[i].ID] = rows[i].ID, i
	}
	res, err := h.db.Query(ctx, `
		SELECT sm.id::text, sm.unit_price::float8, sm.value_delta::float8, COALESCE(sm.stocktake_id::text, ''), COALESCE(s.number, ''),
		       COALESCE(sm.reason, ''), o.created_at, c.created_at, COALESCE(TRIM(cu.first_name || ' ' || cu.last_name), ''), COALESCE(c.reason, ''),
		       sm.type::text IN ('in', 'out') AND sm.reservation_id IS NOT NULL AND COALESCE(sm.notes, '') LIKE '%' || $2,
		       EXISTS (SELECT 1 FROM bm_issues b WHERE b.movement_id = COALESCE(sm.cancels_id, sm.id)
		                AND b.superseded_at IS NULL AND b.replaces_id IS NOT NULL)
		  FROM stock_movements sm
		  LEFT JOIN inventory_sessions s ON s.id = sm.stocktake_id
		  LEFT JOIN stock_movements o ON o.id = sm.cancels_id
		  LEFT JOIN stock_movements c ON c.cancels_id = sm.id
		  LEFT JOIN users cu ON cu.id = c.created_by
		 WHERE sm.id = ANY($1::uuid[])`, ids, movesFromRes)
	if err != nil {
		return err
	}
	defer res.Close()
	stamp := func(t *time.Time) string {
		if t == nil {
			return ""
		}
		return t.In(workLocation).Format(stocktakeTime)
	}
	for res.Next() {
		var id string
		var p movementProof
		var price, value *float64
		var orig, cancelled *time.Time
		if err := res.Scan(&id, &price, &value, &p.StocktakeID, &p.StocktakeNumber, &p.Reason, &orig, &cancelled,
			&p.CancelledBy, &p.CancelReason, &p.Rewritten, &p.Corrected); err != nil {
			return err
		}
		if price != nil {
			p.Price = formatEuro(*price)
		}
		if value != nil {
			p.Value = formatEuro(*value)
		}
		p.StornoOf, p.CancelledAt = stamp(orig), stamp(cancelled)
		if i, ok := at[id]; ok {
			rows[i].movementProof = p
		}
	}
	return res.Err()
}

// movesValueSum: Summe der Wertänderungen der Auswahl und wie viele Bestandsänderungen ohne Preis
// darin stehen.
func (h *Handler) movesValueSum(ctx context.Context, f movesFilter) (sum float64, noPrice int, err error) {
	where, args := f.where(true)
	err = h.db.QueryRow(ctx, f.movesRefSight.baseSQL()+` SELECT COALESCE(SUM(m.value_delta), 0)::float8,
		COUNT(*) FILTER (WHERE m.value_delta IS NULL AND m.qty_after <> m.qty_before) FROM m`+where, args...).Scan(&sum, &noPrice)
	return sum, noPrice, err
}

// ── Berichtigte Betriebsmittel-Ausgabe: der ursprüngliche Stand ──

// movementCorrection: was „Berichtigen“ geändert hat (nur im Detail).
type movementCorrection struct {
	CostCenter                              string // geltende Kostenstelle
	OrigPerson, OrigCostCenter, OrigInfra   string
	By, At, Reason                          string
}

// movementCorrectionFor: nil = nicht berichtigt. Den Anlagennamen des ursprünglichen Stands zeigt
// sie nur mit Sicht auf die Anlage (sight).
func (h *Handler) movementCorrectionFor(ctx context.Context, id string, sight movesRefSight, infraPaths map[string]string) (*movementCorrection, error) {
	c := &movementCorrection{}
	var origInfra string
	var visible bool
	var at *time.Time
	const person = `COALESCE(NULLIF(btrim(concat_ws(' ', %s.first_name, %s.last_name)), ''), %s.username, '')`
	name := func(a string) string { return strings.ReplaceAll(person, "%s", a) }
	err := h.db.QueryRow(ctx, `
		SELECT COALESCE(kc.number || ' · ' || kc.name, ''), `+name("ou")+`, COALESCE(ko.number || ' · ' || ko.name, ''),
		       COALESCE(o.infrastructure_id::text, ''),
		       o.infrastructure_id IS NULL OR NOT EXISTS (SELECT 1 FROM infrastructure_department d WHERE d.infrastructure_id = o.infrastructure_id)
		         OR $2::text[] IS NULL
		         OR EXISTS (SELECT 1 FROM infrastructure_department d WHERE d.infrastructure_id = o.infrastructure_id AND d.department_id::text = ANY($2::text[])),
		       `+name("su")+`, p.superseded_at, COALESCE(p.superseded_reason, '')
		  FROM stock_movements sm
		  JOIN bm_issues cur ON cur.movement_id = COALESCE(sm.cancels_id, sm.id) AND cur.superseded_at IS NULL AND cur.replaces_id IS NOT NULL
		  JOIN bm_issues p ON p.id = cur.replaces_id
		  JOIN bm_issues o ON o.movement_id = cur.movement_id AND o.replaces_id IS NULL
		  LEFT JOIN users ou ON ou.id = o.person_id
		  LEFT JOIN users su ON su.id = p.superseded_by
		  LEFT JOIN cost_centers kc ON kc.id = cur.cost_center_id
		  LEFT JOIN cost_centers ko ON ko.id = o.cost_center_id
		 WHERE sm.id = $1::uuid`, id, sight.infraDeps).
		Scan(&c.CostCenter, &c.OrigPerson, &c.OrigCostCenter, &origInfra, &visible, &c.By, &at, &c.Reason)
	switch {
	case err == pgx.ErrNoRows:
		return nil, nil
	case err != nil:
		return nil, err
	}
	switch {
	case origInfra == "":
	case sight.cs.Locked(origInfra):
		c.OrigInfra = constructionNeutralName
	case sight.infra && visible:
		c.OrigInfra = infraPaths[origInfra]
	}
	if origInfra != "" && c.OrigInfra == "" {
		c.OrigInfra = movesForeign
	}
	if at != nil {
		c.At = at.In(workLocation).Format(stocktakeTime)
	}
	return c, nil
}

// ── Stornieren ──

// movementStorno: das Formular „Stornieren“ bzw. warum es keins gibt.
type movementStorno struct {
	Allowed  bool
	Negative string // Rückfrage, wenn ein Bestand ins Minus ginge ("" = nicht)
	Transfer bool   // beide Seiten einer Umlagerung
	Hint     string // warum sich die Buchung nicht einzeln stornieren lässt
}

// movementStornoFor: darf die Person die Bewegung stornieren (inventory.storno am Lagerort jeder
// betroffenen Zeile, wie StockStornoWeb)? Gebucht wird erst dort, unter Sperre.
func (h *Handler) movementStornoFor(r *http.Request, id, typ string, cancelled bool) (movementStorno, error) {
	var s movementStorno
	if cancelled {
		return s, nil
	}
	switch typ {
	case "in", "out", "transfer", "correction":
	case "inventory", "count":
		s.Hint = "Inventurbuchungen lassen sich nur als ganze Inventur stornieren."
		return s, nil
	default:
		return s, nil
	}
	if h.rbac == nil || !h.hasPerm(r, "inventory.storno") || h.movementLocked(r.Context(), h.constructionSight(r), id) {
		return s, nil
	}
	ctx := r.Context()
	rows, err := h.db.Query(ctx, `
		SELECT sm.part_id::text, COALESCE(sm.storage_node_id::text, ''),
		       (COALESCE(st.qty, 0) - (sm.qty_after - sm.qty_before))::float8, sm.qty_after > sm.qty_before
		  FROM stock_movements sm
		  JOIN stock_movements x ON x.id = $1::uuid
		  LEFT JOIN spare_part_stock st ON st.part_id = sm.part_id AND st.storage_node_id = sm.storage_node_id
		 WHERE sm.id = x.id
		    OR (sm.transfer_id = x.transfer_id AND sm.part_id = x.part_id AND sm.qty = x.qty AND sm.type <> x.type AND sm.transfer_pos IS NOT DISTINCT FROM x.transfer_pos
		        AND NOT EXISTS (SELECT 1 FROM stock_movements c WHERE c.cancels_id = sm.id))
		 ORDER BY (sm.id = x.id) DESC, sm.id LIMIT 2`, id)
	if err != nil {
		return s, err
	}
	type side struct {
		part, node string
		rest       float64
		lowers     bool // das Storno senkt den Bestand
	}
	var sides []side
	for rows.Next() {
		var x side
		if err := rows.Scan(&x.part, &x.node, &x.rest, &x.lowers); err != nil {
			rows.Close()
			return s, err
		}
		sides = append(sides, x)
	}
	rows.Close()
	if err := rows.Err(); err != nil || len(sides) == 0 {
		return s, err
	}
	for _, x := range sides {
		if !h.bookAllowedAt(r, "inventory.storno", x.part, x.node) {
			return s, nil
		}
		if x.lowers && x.rest < 0 && s.Negative == "" {
			s.Negative = tr(h.requestLang(r), "Bestand am Ort wird %s – trotzdem stornieren?", formatQty(x.rest))
		}
	}
	s.Allowed, s.Transfer = true, len(sides) > 1
	return s, nil
}
