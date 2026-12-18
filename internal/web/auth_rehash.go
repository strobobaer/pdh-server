package web

import (
	"context"

	"pdh/internal/core/users"
)

// rehashPassword hebt nach einer erfolgreichen Kennwortprüfung einen Hash mit zu niedrigen Kosten still auf
// users.PasswordCost an. Nicht am Spiegel und nicht in der Wartung; Sperrwerte und Konten ohne Kennwort
// bleiben unberührt (NeedsRehash). Fehler werden nur protokolliert – die Anmeldung gilt trotzdem.
func (h *Handler) rehashPassword(ctx context.Context, u *users.User, password string) {
	if u == nil || h.users == nil || h.Mirror().On || h.MaintLocked() || !users.NeedsRehash(u.PasswordHash) {
		return
	}
	if err := h.users.RehashAfterLogin(ctx, u, password); err != nil {
		componentLog("auth").Warn().Err(err).Str("benutzer", u.ID).Msg("kennwort-hash nicht auf neue kosten gehoben")
	}
}
