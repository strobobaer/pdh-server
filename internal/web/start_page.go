package web

import (
	"context"
	"net/http"
)

// Seite nach der Anmeldung: Vorgabe Startseite, je Benutzer auch der Leitstand
// (users.ui_areas, Schlüssel start; Mein Konto). Wer eine bestimmte Seite aufgerufen
// hat (next), landet immer dort.
const startPageLeitstand = "leitstand"

// afterLogin: Ziel nach der Anmeldung für die Person uid; next kommt aus loginNext.
func (h *Handler) afterLogin(ctx context.Context, uid, next string) string {
	if next == "/" && h.ownAreaPrefs(ctx, uid).Start == startPageLeitstand {
		return "/leitstand"
	}
	return next
}

// setOwnStartPage: merkt nur diesen Schlüssel; alles andere in ui_areas bleibt.
func (h *Handler) setOwnStartPage(ctx context.Context, uid string, leitstand bool) error {
	if h.db == nil { // nur Tests ohne Datenbank
		p := h.ownAreaPrefs(ctx, uid)
		p.Start = ""
		if leitstand {
			p.Start = startPageLeitstand
		}
		return h.setOwnAreaPrefs(ctx, uid, p)
	}
	q := `UPDATE users SET ui_areas = NULLIF(COALESCE(ui_areas, '{}'::jsonb) - 'start', '{}'::jsonb) WHERE id = $1::uuid`
	if leitstand {
		q = `UPDATE users SET ui_areas = jsonb_set(COALESCE(ui_areas, '{}'::jsonb), '{start}', '"leitstand"') WHERE id = $1::uuid`
	}
	_, err := h.db.Exec(ctx, q, uid)
	return err
}

// StartPageSaveWeb: POST /account/start-page (start=leitstand, sonst Startseite).
func (h *Handler) StartPageSaveWeb(w http.ResponseWriter, r *http.Request) {
	u := getUser(r)
	if u.ID == "" || u.IsSystemUser {
		http.Error(w, "nicht möglich", http.StatusForbidden)
		return
	}
	if err := h.setOwnStartPage(r.Context(), u.ID, r.FormValue("start") == startPageLeitstand); err != nil {
		http.Error(w, friendlyDBError(err), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/account#account-start", http.StatusSeeOther)
}