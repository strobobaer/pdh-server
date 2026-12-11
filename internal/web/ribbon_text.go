package web

import (
	"context"
	"net/http"
)

// Menüband: Vorgabe nur Symbole (Text beim Darüberfahren); je Benutzer auch mit Text
// (users.ui_areas, Schlüssel ribbontext; Mein Konto).

// setOwnRibbonText: merkt nur diesen Schlüssel; alles andere in ui_areas bleibt.
func (h *Handler) setOwnRibbonText(ctx context.Context, uid string, text bool) error {
	if h.db == nil { // nur Tests ohne Datenbank
		p := h.ownAreaPrefs(ctx, uid)
		p.RibbonText = text
		return h.setOwnAreaPrefs(ctx, uid, p)
	}
	q := `UPDATE users SET ui_areas = NULLIF(COALESCE(ui_areas, '{}'::jsonb) - 'ribbontext', '{}'::jsonb) WHERE id = $1::uuid`
	if text {
		q = `UPDATE users SET ui_areas = jsonb_set(COALESCE(ui_areas, '{}'::jsonb), '{ribbontext}', 'true') WHERE id = $1::uuid`
	}
	_, err := h.db.Exec(ctx, q, uid)
	return err
}

// RibbonTextSaveWeb: POST /account/ribbon-text (text=1 mit Text, sonst nur Symbole).
func (h *Handler) RibbonTextSaveWeb(w http.ResponseWriter, r *http.Request) {
	u := getUser(r)
	if u.ID == "" || u.IsSystemUser {
		http.Error(w, "nicht möglich", http.StatusForbidden)
		return
	}
	if err := h.setOwnRibbonText(r.Context(), u.ID, r.FormValue("text") == "1"); err != nil {
		http.Error(w, friendlyDBError(err), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/account#account-ribbon", http.StatusSeeOther)
}

// treeMovable: die Seite zeigt einen Baum, den die Person per Ziehen ordnen darf –
// dann steht unter „Einstellungen“ der Schalter „Bearbeitungsmodus“ (Vorgabe aus).
func treeMovable(b *BaseData) bool {
	if v := b.SideTree(); v != nil && v.MoveURL != "" {
		return true
	}
	if b.navCan == nil {
		return false
	}
	switch b.Page { // Listenansichten, deren Baum in der Mitte steht
	case "infrastructure":
		return b.navCan("infrastructure.edit")
	case "storage":
		return b.navCan("inventory.edit")
	}
	return false
}