package web

// Persönliche Wahl zum Bildschirmschoner: Die Firmeneinstellung (screensaver.on) ist nur die Vorgabe; jede Person
// schaltet ihn im Benutzermenü für sich ein oder aus (users.ui_areas, Schlüssel saver). Windows-PCs haben keine Person
// und folgen weiter der Firmeneinstellung.

import (
	"context"
	"net/http"
	"strings"
)

const permSaverChoice = "profile.saver_choice"

// saverChoiceOn: eigene Wahl "on"/"off", sonst die Vorgabe der Firma.
func saverChoiceOn(company bool, own string) bool {
	switch own {
	case "on":
		return true
	case "off":
		return false
	}
	return company
}

// setOwnSaverChoice: merkt nur den Schlüssel saver. Gleich der Vorgabe = keine eigene Wahl mehr.
func (h *Handler) setOwnSaverChoice(ctx context.Context, uid string, on bool) error {
	val := "off"
	if on {
		val = "on"
	}
	if on == h.currentSaverSettings(ctx).On {
		val = ""
	}
	if h.db == nil { // nur Tests ohne Datenbank
		p := h.ownAreaPrefs(ctx, uid)
		p.Saver = val
		return h.setOwnAreaPrefs(ctx, uid, p)
	}
	_, err := h.db.Exec(ctx, `UPDATE users SET ui_areas = NULLIF(
			(COALESCE(ui_areas, '{}'::jsonb) - 'saver') || jsonb_strip_nulls(jsonb_build_object('saver', NULLIF($2::text, ''))), '{}'::jsonb)
		WHERE id = $1::uuid`, uid, val)
	return err
}

// saverUsable: Werden im Browser Folien ausgeliefert? Ja, wenn die Firma den Schoner eingeschaltet hat oder ihn
// jemand für sich eingeschaltet hat. Bei Lesefehler nein.
func (h *Handler) saverUsable(ctx context.Context) bool {
	if h.currentSaverSettings(ctx).On {
		return true
	}
	if h.db == nil {
		return false
	}
	var any bool
	if err := h.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE active AND ui_areas->>'saver' = 'on')`).Scan(&any); err != nil {
		componentLog("schoner").Error().Err(err).Msg("persönliche wahl lesen")
		return false
	}
	return any
}

// saverBrowserOn: Gilt für diesen Ausweis? Ein Windows-PC folgt der Firmeneinstellung, ein Browser auch den
// persönlichen Wahlen.
func (h *Handler) saverBrowserOn(ctx context.Context, pass saverPass) bool {
	if strings.HasPrefix(pass.Device, saverPCDevicePrefix) {
		return h.currentSaverSettings(ctx).On
	}
	return h.saverUsable(ctx)
}

// SaverChoiceSaveWeb: POST /account/saver (on=1|0) – gilt für die eigene Person.
func (h *Handler) SaverChoiceSaveWeb(w http.ResponseWriter, r *http.Request) {
	u := getUser(r)
	if u.ID == "" || u.IsSystemUser {
		http.Error(w, "nicht möglich", http.StatusForbidden)
		return
	}
	if !h.hasPerm(r, permSaverChoice) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	on := r.FormValue("on")
	if on != "0" && on != "1" {
		http.Error(w, "unbekannte Wahl", http.StatusBadRequest)
		return
	}
	if err := h.setOwnSaverChoice(r.Context(), u.ID, on == "1"); err != nil {
		componentLog("schoner").Error().Err(err).Msg("persönliche wahl speichern")
		http.Error(w, "nicht gespeichert", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, backTo(r), http.StatusSeeOther)
}
