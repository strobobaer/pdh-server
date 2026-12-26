package web

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"pdh/internal/modules/tickets"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

// nOK am Bauteil und sein Ticket (Migration 493). Erledigen und Wiederöffnen führt der Auslöser auf
// tickets.status nach; hier stehen die Handgriffe: Bestätigen, Vermerk beim Umschalten von Hand,
// Sperrreihenfolge und Ticket-Sicht.

// nokDoneTicketSQL: das Ticket der neuesten Meldung zur Stelle des Bauteils c, wenn es erledigt
// (nicht verworfen) und keine Meldung offen ist. Nie ein älteres an seiner Stelle: nok_reported_at
// hält die letzte Meldung auch fest, wenn ihr Ticket gelöscht ist.
const nokDoneTicketSQL = `SELECT t.id, t.number FROM (SELECT ticket_id, created_at, outcome FROM infra_nok_tickets
		WHERE infrastructure_id = c.infrastructure_id AND kind = c.kind AND position = c.position
		ORDER BY created_at DESC, ticket_id DESC LIMIT 1) n JOIN tickets t ON t.id = n.ticket_id
	WHERE t.status::text IN ('resolved', 'closed') AND n.outcome <> 'discarded'
	  AND n.created_at >= COALESCE(c.nok_reported_at, n.created_at)
	  AND NOT EXISTS (SELECT 1 FROM infra_nok_tickets x JOIN tickets o ON o.id = x.ticket_id
		WHERE x.infrastructure_id = c.infrastructure_id AND x.kind = c.kind AND x.position = c.position
		  AND o.status::text IN ('open', 'in_progress', 'pending') AND o.archived_at IS NULL)`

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
		if _, err := tx.Exec(ctx, `UPDATE infra_nok_tickets SET cause = $2 WHERE ticket_id = $1::uuid AND cause = ''`, ticket, cause); err != nil {
			return err
		}
	}
	_, err = tx.Exec(ctx, `UPDATE infra_components SET ok_at = now(), ok_by = $4::uuid, ok_ticket_id = NULLIF($5, '')::uuid,
			cause = CASE WHEN $6 THEN '' ELSE cause END
		WHERE infrastructure_id = $1::uuid AND kind = $2 AND position = $3`, infraID, kind, pos, nullID(uid), ticket, clearCause)
	return err
}

// errNokStale: die Seite zeigte ein anderes erledigtes Ticket als das, das jetzt gilt.
var errNokStale = tickets.ErrAlreadyClosed // „Inzwischen geändert – bitte die Seite neu laden.“

// nokConfirm: ein rotes Bauteil auf OK bestätigen (idempotent). ticketID ist das erledigte Ticket,
// das die Person gesehen hat; gilt inzwischen etwas anderes → errNokStale. false = war schon OK.
func (h *Handler) nokConfirm(ctx context.Context, infraID string, k chamberKind, pos int, ticketID, uid string) (bool, error) {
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
	var current string
	err = tx.QueryRow(ctx, `SELECT d.id::text FROM infra_components c CROSS JOIN LATERAL (`+nokDoneTicketSQL+`) d
		WHERE c.infrastructure_id = $1::uuid AND c.kind = $2 AND c.position = $3`, infraID, k.Key, pos).Scan(&current)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return false, err
	}
	if current == "" || current != ticketID {
		return false, errNokStale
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
	ticketID := r.FormValue("ticket")
	if ticketID != "" && !h.hasPermRec(r, "tickets.view", "ticket", ticketID) {
		infraForbidden(w)
		return
	}
	done, err := h.nokConfirm(r.Context(), infraID, k, pos, ticketID, uid)
	if errors.Is(err, errNokStale) {
		http.Redirect(w, r, chamberBack(infraID, k.Key, "", errors.New(tr(h.requestLang(r), err.Error()))), http.StatusSeeOther)
		return
	}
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

// chamberTicketSight nimmt weg, was nur sehen darf, wer das Ticket sieht: Link und Nummer, beim
// Hinweis „Ticket erledigt“ auch den Hinweis samt Knopf (er verriete die Erledigung).
func (h *Handler) chamberTicketSight(r *http.Request, all ...[]chamberGroup) {
	u := getUser(r)
	if !h.hasPerm(r, "tickets.view") {
		u = nil
	}
	if u == nil {
		h.chamberTicketSightFor(r.Context(), "", "", all...)
		return
	}
	h.chamberTicketSightFor(r.Context(), u.ID, string(u.Role), all...)
}

// chamberTicketSightFor: dasselbe ohne Anfrage (Widget); alle Tickets in einer Sammelprüfung.
// uid "" = sieht keines.
func (h *Handler) chamberTicketSightFor(ctx context.Context, uid, role string, all ...[]chamberGroup) {
	var ids []string
	seen := map[string]bool{}
	each := func(f func(*chamberSlot)) {
		for _, groups := range all {
			for i := range groups {
				for j := range groups[i].Slots {
					f(&groups[i].Slots[j])
				}
			}
		}
	}
	each(func(s *chamberSlot) {
		for _, id := range []string{s.OKTicketID, s.DoneTicketID} {
			if id != "" && !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
	})
	if len(ids) == 0 {
		return
	}
	may := func(string) bool { return false }
	if uid != "" {
		if check, ok := h.recordPermBatch(ctx, uid, role, "ticket", ids); ok {
			may = func(id string) bool { return check(id, "tickets.view") }
		} else {
			may = func(id string) bool { return h.recordPermFor(ctx, uid, role, "tickets.view", "ticket", id) }
		}
	}
	each(func(s *chamberSlot) {
		if s.OKTicketID != "" && !may(s.OKTicketID) {
			s.OKTicketID, s.OKTicketNo = "", 0
		}
		if s.DoneTicketID != "" && !may(s.DoneTicketID) {
			s.DoneTicketID, s.DoneTicketNo, s.Waiting = "", 0, false
		}
	})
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
