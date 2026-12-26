package web

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"pdh/internal/core/origin"
	"pdh/internal/modules/tickets"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

// nOK aus der Anlagen-Schnellübersicht wird ein Ticket (Migration 276): beim Bauteil höchstens
// ein offenes je Stelle, an der Anlage je Meldung eines. „Wieder OK“ vermerkt das Ticket nur –
// abschließen (mit Zeit und Material) bleibt Sache eines Menschen.

const nokOriginLabel = "Schnellübersicht nOK"

// nokOpenTicket: das offene Ticket zu einem Bauteil ("" = keines).
func nokOpenTicket(ctx context.Context, tx pgx.Tx, infraID, kind string, pos int) (string, error) {
	var id string
	err := tx.QueryRow(ctx, `SELECT t.id::text FROM infra_nok_tickets n JOIN tickets t ON t.id = n.ticket_id
		WHERE n.infrastructure_id = $1::uuid AND n.kind = $2 AND n.position = $3
		  AND t.status::text IN ('open','in_progress','pending') AND t.archived_at IS NULL
		ORDER BY t.created_at DESC LIMIT 1`, infraID, kind, pos).Scan(&id)
	if err == pgx.ErrNoRows {
		return "", nil
	}
	return id, err
}

// nokCreateTx legt das Ticket samt Zuordnung an. Der Aufrufer ruft nach dem Commit AfterCreate.
func (h *Handler) nokCreateTx(ctx context.Context, tx pgx.Tx, infraID, kind string, pos int, title, desc, uid string) (*tickets.Ticket, error) {
	if rs := []rune(title); len(rs) > 200 {
		title = string(rs[:200])
	}
	in := &tickets.CreateInput{
		Title: title, Description: desc, Priority: tickets.PriorityMedium, InfrastructureID: &infraID,
		Origin: origin.Web, OriginLabel: nokOriginLabel,
	}
	// Zuständig an der Anlage (auch geerbt): das neue Ticket geht an diese Person.
	resp, err := nokAssignee(ctx, tx, infraID)
	if err != nil {
		return nil, err
	}
	if resp != "" {
		in.AssignedTo = &resp
	}
	t, err := h.tickets.CreateInTx(ctx, tx, in, uid)
	if err != nil {
		return nil, err
	}
	_, err = tx.Exec(ctx, `INSERT INTO infra_nok_tickets (ticket_id, infrastructure_id, kind, position) VALUES ($1::uuid, $2::uuid, $3, $4)`,
		t.ID, infraID, kind, pos)
	return t, err
}

// nokComponentTx: Bauteil wurde auf nOK bzw. wieder auf OK gesetzt. Liefert ein neu angelegtes
// Ticket (sonst nil).
func (h *Handler) nokComponentTx(ctx context.Context, tx pgx.Tx, infraID string, k chamberKind, pos int, nok bool, cause, uid string) (*tickets.Ticket, error) {
	if h.tickets == nil || uid == "" {
		return nil, nil
	}
	// Zwei gleichzeitige Klicks legen kein zweites Ticket an.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, nokPlaceKey(infraID, k.Key, pos)); err != nil {
		return nil, err
	}
	open, err := nokOpenTicket(ctx, tx, infraID, k.Key, pos)
	if err != nil {
		return nil, err
	}
	place := k.One + " " + strconv.Itoa(pos)
	if open != "" {
		note := place + ": wieder OK (Schnellübersicht)"
		if nok {
			note = place + ": erneut nOK (Schnellübersicht)"
		}
		_, err = h.tickets.AddCommentTx(ctx, tx, open, uid, note)
		return nil, err
	}
	if !nok {
		return nil, nil
	}
	var name string
	if err := tx.QueryRow(ctx, `SELECT name FROM infrastructure WHERE id = $1::uuid`, infraID).Scan(&name); err != nil {
		return nil, err
	}
	desc := "In der Anlagen-Schnellübersicht als nOK gemeldet: " + place + "."
	if cause != "" {
		desc += "\nUrsache: " + cause
	}
	return h.nokCreateTx(ctx, tx, infraID, k.Key, pos, name+" – "+place+" nOK", desc, uid)
}

// watchShownName: Name der Anlage, wenn die Übersicht sie als Karte oder Unteranlage zeigt.
func watchShownName(body watchCards, infraID string) string {
	for _, c := range body.Cards {
		if c.ID == infraID {
			return c.Name
		}
		for _, ch := range c.Children {
			if ch.ID == infraID {
				return ch.Name
			}
		}
	}
	return ""
}

// mayReportNOK: Ansehen (oder Bearbeiten) in der Abteilung dieser Anlage reicht für nOK und zurück auf OK.
func (h *Handler) mayReportNOK(r *http.Request, infraID string) bool {
	return h.hasPermRec(r, "infrastructure.view", "infrastructure", infraID) ||
		h.hasPermRec(r, "infrastructure.edit", "infrastructure", infraID)
}

// watchChambers: die Bauteile aller Karten.
func watchChambers(body watchCards) [][]chamberGroup {
	var all [][]chamberGroup
	for _, c := range body.Cards {
		all = append(all, c.Chamber)
	}
	return all
}

// watchRights: Knöpfe nur an Anlagen, an denen die Person schalten und melden darf.
func (h *Handler) watchRights(r *http.Request, body *watchCards) {
	h.chamberTicketSight(r, watchChambers(*body)...) // Ticket-Link und Hinweis nur mit Sicht aufs Ticket
	if getUser(r).ID == "" {
		return
	}
	for i := range body.Cards {
		c := &body.Cards[i]
		c.CanToggle = h.mayReportNOK(r, c.ID)
		c.CanAssign = h.hasPermRec(r, "infrastructure.edit", "infrastructure", c.ID)
		for j := range c.Children {
			c.Children[j].CanToggle = h.mayReportNOK(r, c.Children[j].ID)
		}
	}
}

// PlantWatchNOKWeb: POST /plant-watch/{id}/nok (infra, text, only) – nOK an einer Anlage der
// Übersicht melden (auch Unteranlage). Melden darf, wer die Anlage ansehen darf (mayReportNOK).
func (h *Handler) PlantWatchNOKWeb(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	lang := h.requestLang(r)
	uid := getUser(r).ID
	if !h.canViewInfra(r) || uid == "" {
		infraForbidden(w)
		return
	}
	r.ParseForm()
	infraID := r.FormValue("infra")
	text := strings.TrimSpace(r.FormValue("text"))
	if rs := []rune(text); len(rs) > 500 {
		text = string(rs[:500])
	}
	var b *watchBoard
	for _, x := range h.watchBoards(ctx, uid, h.canManageWatch(r)) {
		if x.ID == chi.URLParam(r, "id") {
			x := x
			b = &x
		}
	}
	if b == nil {
		http.Error(w, tr(lang, "Übersicht nicht gefunden oder nicht freigegeben"), http.StatusNotFound)
		return
	}
	if text == "" {
		http.Error(w, tr(lang, "Bitte kurz beschreiben, was nicht in Ordnung ist"), http.StatusBadRequest)
		return
	}
	h.loadWatchContent(ctx, b)
	cs := h.constructionSight(r)
	// Nur Anlagen, die diese Übersicht der Person zeigt.
	name := watchShownName(h.watchBody(ctx, b, false, lang, cs), infraID)
	if name == "" || h.tickets == nil {
		http.Error(w, tr(lang, "Anlage ist nicht Teil dieser Übersicht"), http.StatusBadRequest)
		return
	}
	if !h.mayReportNOK(r, infraID) {
		infraForbidden(w)
		return
	}
	line, _, _ := strings.Cut(text, "\n")
	fail := func(err error) {
		componentLog("schnelluebersicht").Error().Err(err).Msg("nok melden")
		http.Error(w, friendlyDBError(err), http.StatusInternalServerError)
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		fail(err)
		return
	}
	defer tx.Rollback(ctx)
	t, err := h.nokCreateTx(ctx, tx, infraID, "", 0, name+": nOK – "+strings.TrimSpace(line), text, uid)
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		fail(err)
		return
	}
	h.tickets.AfterCreate(t)
	h.addHistory(ctx, "infrastructure", infraID, "update", "nOK", "", text, "nOK gemeldet (Schnellübersicht)", uid)
	body := h.watchBodyUnder(ctx, b, r.FormValue("only") == "1", lang, cs, h.watchNodeFor(r))
	h.watchRights(r, &body)
	h.watchUnmask(r, &body)
	h.renderFragment(w, "pw-cards", body)
}
