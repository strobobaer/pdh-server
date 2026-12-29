package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"pdh/internal/core/assignees"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/listsort"
	"pdh/internal/modules/inventory"
)

// Buchungs-Helfer, die „Material buchen“ (material_book.go) weiter nutzt: Vorgänge als Bezug
// (bookingRefKinds, bookingRefLabel, BookingRefsWeb), Bewegungen eines Teils (partMovements) und
// Reservierungen „verbraucht“ buchen. Die alte Buchungsseite /inventory/{id}/booking leitet seit
// 0.82.97 auf „Material buchen“ weiter (PartBookingRedirect).

// Gründe für die Korrektur (Freitext zusätzlich möglich)
var bookingCorrectReasons = []string{"Zählfehler", "Fehlbuchung", "Schwund", "Bruch / Verlust", "Ausschuss / defekt", "Fund", "Sonstiges"}

// bookingRefKinds: Vorgangsarten für Entnahme, Reservierung und Rückgabe (Schlüssel = Art im
// Lager-Modul, siehe inventory.reservationKinds); Closed = Zeitpunkt des Abschlusses.
var bookingRefKinds = []struct{ Kind, Label, Table, URL, Open, Closed string }{
	{"fault", "Störung", "faults", "/faults/", "r.status::text IN ('detected', 'analyzing', 'in_progress', 'pending')", "COALESCE(r.resolved_at, r.archived_at, r.updated_at)"},
	{"ticket", "Ticket", "tickets", "/tickets/", "r.status::text IN ('open', 'in_progress', 'pending')", "COALESCE(r.resolved_at, r.archived_at, r.updated_at)"},
	{"task", "Aufgabe", "tasks", "/tasks/", "r.status IN ('open', 'in_progress', 'pending')", "COALESCE(r.resolved_at, r.archived_at, r.updated_at)"},
	{"maintenance_task", "Wartung", "maintenance_tasks", "/maintenance/tasks/", "r.status::text IN ('open', 'in_progress', 'pending')", "COALESCE(r.completed_at, r.updated_at)"},
}

// canBookParts: Buchen verlangt inventory.book (seit 0.82.97 nicht mehr inventory.edit; Migration 240
// gibt es allen, die es über inventory.edit hatten) – ein Terminal nur mit Schalter und Karte.
func (h *Handler) canBookParts(r *http.Request) bool {
	return h.hasPerm(r, "inventory.book") && h.systemBookOK(r)
}
func (h *Handler) canCorrectParts(r *http.Request) bool {
	return h.hasPerm(r, "inventory.correct") && h.systemBookOK(r)
}

// movesOrder: ORDER BY der Lagerbewegungen (Alias sm für stock_movements, u für den Benutzer),
// mit der Zeilenkennung als festem Gleichstand. Nach Art stehen beide Seiten einer Umbuchung zusammen.
func movesOrder(m listsort.Mode) string {
	return logOrderSQL(m, "sm.created_at", "NULLIF(TRIM(u.first_name || ' ' || u.last_name), '')", "(CASE WHEN sm.transfer_id IS NOT NULL THEN 'transfer' ELSE sm.type::text END)") + ", sm.id"
}

// partMovements: letzte Bewegungen eines Teils mit Bezug (Vorgang oder Anlage), soweit ihn die Person
// sehen darf (movement_ref.go).
func (h *Handler) partMovements(ctx context.Context, sight movesRefSight, partID string, paths map[string]string, limit int, mode listsort.Mode) []PartMovementRow {
	rows, err := h.db.Query(ctx, `WITH `+movesDeptCTE+`
		SELECT sm.created_at, sm.type::text, sm.transfer_id IS NOT NULL, sm.qty::float8, sm.qty_before::float8, sm.qty_after::float8,
		       COALESCE(sm.storage_node_id::text, ''), COALESCE(TRIM(u.first_name || ' ' || u.last_name), ''),
		       COALESCE(sm.reference, ''), COALESCE(sm.notes, ''),
		       `+sight.colsSQL(3)+`
		FROM stock_movements sm
		LEFT JOIN users u ON u.id = sm.created_by`+movesRefJoins+`
		WHERE sm.part_id = $1::uuid ORDER BY `+movesOrder(mode)+` LIMIT $2`, append([]any{partID, limit}, sight.args()...)...)
	if err != nil {
		componentLog("lager").Error().Err(err).Str("teil", partID).Msg("bewegungen des teils laden")
		return nil
	}
	defer rows.Close()
	var out []PartMovementRow
	for rows.Next() {
		var mv PartMovementRow
		var qty, before, after float64
		var node string
		var transfer bool
		var at time.Time
		var ref movementRef
		if err := rows.Scan(append([]any{&at, &mv.TypeKey, &transfer, &qty, &before, &after, &node, &mv.User, &mv.Reference, &mv.Notes}, ref.dest()...)...); err != nil {
			componentLog("lager").Error().Err(err).Str("teil", partID).Msg("bewegung des teils lesen")
			continue
		}
		mv.Date = at.Local().Format("02.01.2006 15:04")
		mv.TypeLabel = movementLabel(mv.TypeKey, transfer)
		mv.Qty, mv.Before, mv.After, mv.Path = formatQty(qty), formatQty(before), formatQty(after), paths[node]
		sight.mark(&ref)
		mv.RecordURL, mv.RecordLabel = ref.link(sight.lang)
		mv.Reference, mv.Notes = ref.texts(mv.Reference, mv.Notes)
		out = append(out, mv)
	}
	if err := rows.Err(); err != nil {
		componentLog("lager").Error().Err(err).Str("teil", partID).Msg("bewegungen des teils unvollständig")
	}
	return out
}

// bookingRefLabel prüft einen Vorgang (muss offen sein) und liefert seine Bezeichnung.
func (h *Handler) bookingRefLabel(ctx context.Context, kind, id string) (string, error) {
	if !uuidInPathRe.MatchString(id) {
		return "", errors.New("Vorgang ungültig")
	}
	for _, k := range bookingRefKinds {
		if k.Kind != kind {
			continue
		}
		var title string
		var open bool
		if err := h.db.QueryRow(ctx, `SELECT r.title, (`+k.Open+` AND r.archived_at IS NULL) FROM `+k.Table+` r WHERE r.id = $1::uuid`, id).Scan(&title, &open); err != nil {
			return "", trErrorf("%s nicht gefunden", trWord(k.Label))
		}
		if !open {
			return "", trErrorf("%s „%s“ ist bereits abgeschlossen", trWord(k.Label), title)
		}
		return k.Label + ": " + title, nil
	}
	return "", errors.New("Unbekannte Vorgangsart")
}

// BookingRefsWeb: GET /inventory/booking/refs?q=[&art=return] – offene Vorgänge für die
// Zuordnung (eigene zuerst, dann die neuesten), bei einer Rückgabe auch die in den letzten 90
// Tagen abgeschlossenen. Achtet auf Abteilungsrechte; ob gebucht werden darf, prüft das Buchen.
func (h *Handler) BookingRefsWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canBookParts(r) {
		completionJSON(w, http.StatusForbidden, map[string]any{"error": "keine berechtigung"})
		return
	}
	hits := h.bookingRefHits(r, strings.TrimSpace(r.URL.Query().Get("q")), r.URL.Query().Get("art") == "return", nil)
	out := make([]map[string]string, 0, len(hits))
	for _, x := range hits {
		out = append(out, map[string]string{"value": x.Value, "label": x.Label, "sub": x.Sub})
	}
	completionJSON(w, http.StatusOK, map[string]any{"results": out})
}

// bookingRefHit: ein Vorgang als möglicher Bezug (Value = „kind:id“).
type bookingRefHit struct {
	Value, Label, Sub string
	mine              bool
	at                string
}

// bookingRefHits: höchstens 25 Vorgänge für die Zuordnung, eigene zuerst, dann die neuesten. only begrenzt die
// Arten (nil = alle), für die Freigabe des App-Geräts.
func (h *Handler) bookingRefHits(r *http.Request, q string, returning bool, only func(kind string) bool) []bookingRefHit {
	ctx := r.Context()
	uid := getUser(r).ID
	scope := h.requestScope(r)
	var hits []bookingRefHit
	for _, k := range bookingRefKinds {
		if only != nil && !only(k.Kind) {
			continue
		}
		args := []any{"%" + q + "%", nullID(uid)}
		state := "(" + k.Open + ` AND r.archived_at IS NULL)`
		if returning { // Rückgabe: auch in den letzten 90 Tagen abgeschlossene Vorgänge
			state = "(" + state + " OR " + k.Closed + fmt.Sprintf(" >= now() - interval '%d days')", bookReturnDays)
		}
		where := state + ` AND ($1 = '%%' OR r.title ILIKE $1 OR COALESCE(i.name, '') ILIKE $1 OR r.id::text = TRIM(BOTH '%' FROM $1))`
		if s, a := sightSQL(scope, k.Kind, "r", len(args)); s != "" {
			where += s
			args = append(args, a...)
		}
		mine := `r.created_by = $2::uuid`
		if k.Kind != "task" {
			mine += ` OR r.assigned_to = $2::uuid`
			if assignees.Supported(k.Kind) {
				mine += ` OR ` + assignees.Cond(k.Kind, "r", "$2::uuid")
			}
		} else {
			mine += ` OR EXISTS (SELECT 1 FROM task_assignees ta WHERE ta.task_id = r.id AND ta.user_id = $2::uuid)`
		}
		rows, err := h.db.Query(ctx, `SELECT r.id::text, r.title, COALESCE(i.name, ''), r.created_at, (`+mine+`)
			FROM `+k.Table+` r LEFT JOIN infrastructure i ON i.id = r.infrastructure_id
			WHERE `+where+` ORDER BY r.created_at DESC LIMIT 15`, args...)
		if err != nil {
			componentLog("lager").Warn().Err(err).Str("art", k.Kind).Msg("vorgänge für buchung")
			continue
		}
		for rows.Next() {
			var id, title, infra string
			var at struct{ t time.Time }
			var mine bool
			if rows.Scan(&id, &title, &infra, &at.t, &mine) != nil {
				continue
			}
			sub := at.t.Local().Format("02.01.2006")
			if infra != "" {
				sub = infra + " · " + sub
			}
			hits = append(hits, bookingRefHit{Value: k.Kind + ":" + id, Label: k.Label + ": " + title, Sub: sub, mine: mine, at: at.t.UTC().Format("20060102150405")})
		}
		rows.Close()
	}
	// eigene zuerst, dann neueste
	for i := 1; i < len(hits); i++ {
		for j := i; j > 0; j-- {
			a, b := hits[j-1], hits[j]
			if (b.mine && !a.mine) || (a.mine == b.mine && b.at > a.at) {
				hits[j-1], hits[j] = b, a
			} else {
				break
			}
		}
	}
	if len(hits) > 25 {
		hits = hits[:25]
	}
	return hits
}

func signedQty(v float64) string {
	if v > 0 {
		return "+" + formatQty(v)
	}
	return formatQty(v)
}

// ReservationConsumeWeb: POST /reservations/{kind}/{ref}/{id}/consume – eine
// Reservierung als verbraucht buchen (Anlagen-Reservierungen haben keinen
// Vorgangsabschluss, der das sonst erledigt).
func (h *Handler) ReservationConsumeWeb(w http.ResponseWriter, r *http.Request) {
	k, ok := reservationKinds[chi.URLParam(r, "kind")]
	if !ok {
		completionJSON(w, http.StatusNotFound, map[string]any{"success": false, "error": "Unbekannte Vorgangsart."})
		return
	}
	ref, id := chi.URLParam(r, "ref"), chi.URLParam(r, "id")
	if k[0] == "infrastructure" {
		if code, msg := h.plantReservationOK(r, ref); code != 0 {
			completionJSON(w, code, map[string]any{"success": false, "error": tr(h.requestLang(r), msg)})
			return
		}
	} else if code, msg := h.reservationConsumeOK(r, k[0], ref, id); code != 0 {
		completionJSON(w, code, map[string]any{"success": false, "error": msg})
		return
	}
	if !uuidInPathRe.MatchString(id) {
		completionJSON(w, http.StatusNotFound, map[string]any{"success": false, "error": upperFirst(inventory.ErrPendingUnknown.Error())})
		return
	}
	// Verbrauchen ist eine Entnahme am Vorgang: an archivierten Vorgängen gesperrt
	// (erst zurückholen); die Rückgabe (…/return) gibt nur Bestand frei und bleibt erlaubt.
	if err := h.recordWritable(r.Context(), k[0], ref); err != nil {
		completionJSON(w, http.StatusLocked, map[string]any{"success": false, "error": h.archiveBlockMsg(r)})
		return
	}
	if err := h.inv.ConsumeReservation(r.Context(), k[0], ref, id); err != nil {
		completionJSON(w, http.StatusBadRequest, map[string]any{"success": false, "error": h.errText(r, err)})
		return
	}
	completionJSON(w, http.StatusOK, map[string]any{"success": true})
}
