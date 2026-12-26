package web

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

// nOK am Bauteil und sein Ticket (Migration 493). Erledigen und Wiederöffnen führt der Auslöser auf
// tickets.status nach; hier stehen die Handgriffe: Bestätigen, Vermerk beim Umschalten von Hand,
// Sperrreihenfolge und Ticket-Sicht.

// nokDoneTicketSQL: das erledigte Ticket zur Stelle des Bauteils c, solange keine Meldung offen ist.
const nokDoneTicketSQL = `SELECT t.id, t.number FROM infra_nok_tickets n JOIN tickets t ON t.id = n.ticket_id
	WHERE n.infrastructure_id = c.infrastructure_id AND n.kind = c.kind AND n.position = c.position
	  AND t.status::text IN ('resolved', 'closed')
	  AND NOT EXISTS (SELECT 1 FROM infra_nok_tickets x JOIN tickets o ON o.id = x.ticket_id
		WHERE x.infrastructure_id = c.infrastructure_id AND x.kind = c.kind AND x.position = c.position
		  AND o.status::text IN ('open', 'in_progress', 'pending') AND o.archived_at IS NULL)
	ORDER BY n.created_at DESC LIMIT 1`

// nokLockPlaceTx sperrt in derselben Reihenfolge wie der Auslöser: erst die Tickets der Stelle, dann
// die Stelle, danach das Bauteil – so verklemmen sich Abschließen und Umschalten nicht.
func nokLockPlaceTx(ctx context.Context, tx pgx.Tx, infraID, kind string, pos int) error {
	if _, err := tx.Exec(ctx, `SELECT t.id FROM tickets t WHERE t.id IN (SELECT ticket_id FROM infra_nok_tickets
			WHERE infrastructure_id = $1::uuid AND kind = $2 AND position = $3)
		ORDER BY t.id FOR NO KEY UPDATE`, infraID, kind, pos); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, nokPlaceKey(infraID, kind, pos))
	return err
}

func nokPlaceKey(infraID, kind string, pos int) string {
	return "nok:" + infraID + ":" + kind + ":" + strconv.Itoa(pos)
}

// nokMarkTx: nach einem Umschalten von Hand. nOK nimmt die Bestätigung weg; OK setzt sie mit Person
// und, wenn das Ticket der Stelle schon erledigt ist, mit diesem Ticket – dann steht die alte Ursache
// nicht mehr am Bauteil (außer keepCause: gerade neu eingetragen).
func nokMarkTx(ctx context.Context, tx pgx.Tx, infraID, kind string, pos int, nok, keepCause bool, uid string) error {
	if nok {
		_, err := tx.Exec(ctx, `UPDATE infra_components SET ok_at = NULL, ok_by = NULL, ok_ticket_id = NULL
			WHERE infrastructure_id = $1::uuid AND kind = $2 AND position = $3`, infraID, kind, pos)
		return err
	}
	var ticket, cause string
	err := tx.QueryRow(ctx, `SELECT d.id::text, c.cause FROM infra_components c CROSS JOIN LATERAL (`+nokDoneTicketSQL+`) d
		WHERE c.infrastructure_id = $1::uuid AND c.kind = $2 AND c.position = $3`, infraID, kind, pos).Scan(&ticket, &cause)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	clearCause := ticket != "" && !keepCause
	if clearCause && cause != "" {
		if _, err := tx.Exec(ctx, `UPDATE infra_nok_tickets SET cause = $2 WHERE ticket_id = $1::uuid`, ticket, cause); err != nil {
			return err
		}
	}
	_, err = tx.Exec(ctx, `UPDATE infra_components SET ok_at = now(), ok_by = $4::uuid, ok_ticket_id = NULLIF($5, '')::uuid,
			cause = CASE WHEN $6 THEN '' ELSE cause END
		WHERE infrastructure_id = $1::uuid AND kind = $2 AND position = $3`, infraID, kind, pos, nullID(uid), ticket, clearCause)
	return err
}

// nokConfirm: ein rotes Bauteil auf OK bestätigen (idempotent). false = war schon OK.
func (h *Handler) nokConfirm(ctx context.Context, infraID string, k chamberKind, pos int, uid string) (bool, error) {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	if err := nokLockPlaceTx(ctx, tx, infraID, k.Key, pos); err != nil {
		return false, err
	}
	var cause string
	err = tx.QueryRow(ctx, `SELECT c.cause FROM infra_components c JOIN infrastructure i ON i.id = c.infrastructure_id AND i.type::text = $4
		WHERE c.infrastructure_id = $1::uuid AND c.kind = $2 AND c.position = $3 AND c.nok FOR UPDATE OF c`,
		infraID, k.Key, pos, chamberType).Scan(&cause)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if _, err := tx.Exec(ctx, `UPDATE infra_components SET nok = false, updated_by = $4::uuid, updated_at = NOW()
		WHERE infrastructure_id = $1::uuid AND kind = $2 AND position = $3`, infraID, k.Key, pos, nullID(uid)); err != nil {
		return false, err
	}
	// offene Meldung: wie beim Umschalten ein Vermerk am Ticket
	if _, err := h.nokComponentTx(ctx, tx, infraID, k, pos, false, "", uid); err != nil {
		return false, err
	}
	if err := nokMarkTx(ctx, tx, infraID, k.Key, pos, false, false, uid); err != nil {
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	note := k.One + " " + strconv.Itoa(pos) + ": OK bestätigt"
	if cause != "" {
		note += " – Ursache war: " + cause
	}
	h.addHistory(ctx, "infrastructure", infraID, "update", k.Label, "", note, note, uid)
	return true, nil
}

// ChamberConfirmWeb: POST /infrastructure/{id}/components/{kind}/{pos}/confirm – Recht wie Umschalten.
func (h *Handler) ChamberConfirmWeb(w http.ResponseWriter, r *http.Request) {
	infraID := chi.URLParam(r, "id")
	uid := getUser(r).ID
	if !h.canViewInfra(r) || uid == "" || !h.mayReportNOK(r, infraID) {
		infraForbidden(w)
		return
	}
	k, ok := chamberKindOf(chi.URLParam(r, "kind"))
	pos, err := strconv.Atoi(chi.URLParam(r, "pos"))
	if !ok || err != nil {
		http.Error(w, "Bauteil nicht gefunden", http.StatusBadRequest)
		return
	}
	done, err := h.nokConfirm(r.Context(), infraID, k, pos, uid)
	if err != nil {
		componentLog("trockenkammer").Error().Err(err).Msg("bestätigen")
		http.Redirect(w, r, chamberBack(infraID, k.Key, "", errors.New(friendlyDBError(err))), http.StatusSeeOther)
		return
	}
	msg := "Keine Änderungen"
	if done {
		msg = k.One + " " + strconv.Itoa(pos) + ": OK bestätigt"
	}
	http.Redirect(w, r, chamberBack(infraID, k.Key, msg, nil), http.StatusSeeOther)
}

// chamberTicketSight nimmt Kennung und Nummer der Tickets weg, die die Person nicht sehen darf.
func (h *Handler) chamberTicketSight(r *http.Request, groups []chamberGroup) {
	may := func(id string) bool { return id != "" && h.hasPermRec(r, "tickets.view", "ticket", id) }
	for i := range groups {
		for j := range groups[i].Slots {
			s := &groups[i].Slots[j]
			if !may(s.OKTicketID) {
				s.OKTicketID, s.OKTicketNo = "", 0
			}
			if !may(s.DoneTicketID) {
				s.DoneTicketID, s.DoneTicketNo = "", 0
			}
		}
	}
}

// nokTicketPlace: Bauteil eines nOK-Tickets („Motor 2“, "" = keines) für die Auswahl beim Fertigmelden.
func (h *Handler) nokTicketPlace(ctx context.Context, ticketID, lang string) string {
	var kind string
	var pos int
	if h.db.QueryRow(ctx, `SELECT n.kind, n.position FROM infra_nok_tickets n
		JOIN infrastructure i ON i.id = n.infrastructure_id AND i.type::text = $2
		JOIN infra_components c ON c.infrastructure_id = n.infrastructure_id AND c.kind = n.kind AND c.position = n.position
		WHERE n.ticket_id = $1::uuid`, ticketID, chamberType).Scan(&kind, &pos) != nil {
		return ""
	}
	k, ok := chamberKindOf(kind)
	if !ok {
		return ""
	}
	return tr(lang, k.One) + " " + strconv.Itoa(pos)
}
