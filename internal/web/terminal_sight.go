// Anlagen im Bau am Anlagenterminal (Projektmodus B2, Entwurf 4.3): ohne Karten-Anmeldung eines
// Mitglieds verrät das Terminal nichts über sie und ändert nichts an ihnen.
package web

import (
	"context"
	"net/http"
	"strings"

	"pdh/internal/core/users"
)

// terminalSightKey: die Person am Bildschirm, wenn die Anfrage schon auf sie umgestellt ist (formTermPerson).
type terminalSightKey struct{}

// terminalSightPerson: wer steht am Terminalbildschirm? Karten-Anmeldung (bzw. Testansicht), nie der
// Terminal-Benutzer. nil = niemand.
func (h *Handler) terminalSightPerson(r *http.Request) *users.User {
	if p, _ := r.Context().Value(terminalSightKey{}).(*users.User); p != nil {
		return p
	}
	if h.db == nil || !h.terminalScreen(r) {
		return nil
	}
	uid := h.terminalUserID(r)
	if uid == "" {
		return nil
	}
	p, err := h.screenPerson(r, uid)
	if err != nil {
		componentLog("terminal").Error().Err(err).Msg("kartensitzung lesen")
		return nil
	}
	return p
}

// terminalSight: Sicht auf Anlagen im Bau am Terminalbildschirm; ohne Person ist alles im Bau gesperrt.
func (h *Handler) terminalSight(r *http.Request) constructionSight {
	return h.personSight(r.Context(), h.terminalSightPerson(r))
}

// personSight: Sicht einer Person (nil = niemand).
func (h *Handler) personSight(ctx context.Context, p *users.User) constructionSight {
	if p == nil {
		return h.constructionSightFor(ctx, "", "")
	}
	return h.constructionSightFor(ctx, p.ID, string(p.Role))
}

// lockScope: nur die Bau-Sperre als SQL-Bedingung (sightLockCond, sightLockExpr) für eine Sicht.
func lockScope(cs constructionSight) deptScope {
	return deptScope{All: true, Blocked: cs.blockedIDs(), Broken: cs.Broken}
}

// open: nur die nicht gesperrten Anlagen.
func (s constructionSight) open(ids []string) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if !s.Locked(id) {
			out = append(out, id)
		}
	}
	return out
}

// terminalRequestSight: Sicht für das Schreibnetz. Auf den Wegen des Terminals handelt am Bildschirm die
// Person der Karte, nicht der Terminal-Benutzer (sonst käme auch ein Mitglied nicht durch).
func (h *Handler) terminalRequestSight(r *http.Request, u *users.User) constructionSight {
	if !u.IsSystemUser || h.db == nil || !strings.HasPrefix(r.URL.Path, "/terminal/") || !h.terminalScreen(r) {
		return h.personSight(r.Context(), u)
	}
	p, err := h.screenPerson(r, u.ID)
	if err != nil {
		componentLog("terminal").Error().Err(err).Msg("kartensitzung lesen")
		p = nil
	}
	return h.personSight(r.Context(), p)
}
