package web

import (
	"context"
	"net/http"

	"pdh/internal/core/users"
)

// Projektmodus B2, Teil Lager: kleine Helfer, die Lager, Betriebsmittel und Teile gemeinsam nutzen.

// actingRequest: die Anfrage mit der Person, die handelt, als Benutzer. Am Terminal (auch Testansicht) ist das
// die Person am Bildschirm, ohne Karte niemand – nie der Terminal-Systembenutzer; sonst bleibt die Anfrage.
// Nur für Sichtprüfungen (constructionSight, infraTreeFor), nicht zum Buchen.
func (h *Handler) actingRequest(r *http.Request) *http.Request {
	term := h.bmTerminalUID(r)
	if term == "" {
		return r
	}
	person, err := h.screenPerson(r, term)
	if err != nil {
		componentLog("rechte").Error().Err(err).Msg("anlage im bau: person am terminal laden")
		person = nil
	}
	if person == nil {
		person = &users.User{}
	}
	return r.WithContext(context.WithValue(r.Context(), "user", person))
}

// partMaskInfra: die Anlage eines Teils für Personen, die sie nicht sehen (im Bau): Name nur als Pfad bis zum
// obersten Knoten im Bau, Verweis höchstens auf diesen. true = gesperrt (das Feld ist dann nicht änderbar).
func (h *Handler) partMaskInfra(r *http.Request, p *PartMaster) bool {
	label, locked := h.constructionInfraLabel(r, p.InfraID, p.InfraName)
	if !locked {
		return false
	}
	root := h.constructionSight(r).Root[constructionUUID(p.InfraID)]
	p.InfraID, p.InfraName = root, label
	return true
}
