package web

import (
	"errors"
	"net/http"

	"pdh/internal/modules/extsync"
)

// Eingangsbestätigung im Schritt „Rückmeldung“ des Abgleich-Profils (0.82.337): Legt der
// Abgleich eine Störmeldung oder ein Ticket neu an, entsteht genau ein Kommentar mit dem
// hier eingestellten Text. Speichern über POST /sync/{id}/ack-web (sync.edit am Profil,
// gateRules). Das Profil bleibt dabei im Zustand – es ändert sich nichts am Lesen oder
// Schreiben im Fremdsystem, der Kommentar kommt nur zu neuen Vorgängen hinzu.

// SyncAckView: Daten des Blocks „Eingangsbestätigung“.
type SyncAckView struct {
	Enabled bool
	Text    string
	MaxLen  int
	// Reports: Kommentare dieses Profils gehen ins Fremdsystem zurück (Kommentartabelle
	// festgelegt, Schreiben erlaubt) – der Hinweis im Formular folgt daraus.
	Reports bool
}

func syncAckView(p *extsync.Profile) *SyncAckView {
	v := &SyncAckView{MaxLen: extsync.AckMaxLen}
	if p.AckReply != nil {
		v.Enabled, v.Text = p.AckReply.Enabled, p.AckReply.Text
	}
	if ct := p.EffectiveCommentTable(); ct != nil && ct.Table != "" && ct.FKColumn != "" && ct.TextColumn != "" && len(p.KeyColumns) == 1 {
		v.Reports = true
	}
	return v
}

// SyncAckWeb: POST /sync/{id}/ack-web – Eingangsbestätigung speichern.
func (h *Handler) SyncAckWeb(w http.ResponseWriter, r *http.Request) {
	p, ok := h.syncProfile(w, r, permSyncEdit)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Formular konnte nicht gelesen werden", http.StatusBadRequest)
		return
	}
	fail := func(msg string) { http.Redirect(w, r, syncBack(p.ID, "feedback", "", msg), http.StatusSeeOther) }
	a := &extsync.AckReply{Enabled: r.FormValue("ack_enabled") == "1", Text: r.FormValue("ack_text")}
	a = a.Normalized()
	if err := a.Validate(); err != nil {
		fail(err.Error())
		return
	}
	p.AckReply = a
	if err := h.syncStore().SaveProfile(r.Context(), p, getUser(r).ID); err != nil {
		if errors.Is(err, extsync.ErrAckNoText) || errors.Is(err, extsync.ErrAckTooLong) {
			fail(err.Error())
			return
		}
		fail(syncUserMessage(err))
		return
	}
	msg := "Eingangsbestätigung ausgeschaltet"
	if a.Enabled {
		msg = "Eingangsbestätigung gespeichert – gilt für Meldungen, die ab jetzt neu angelegt werden"
	}
	http.Redirect(w, r, syncBack(p.ID, "feedback", msg, ""), http.StatusSeeOther)
}
