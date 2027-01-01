package web

import (
	"net/http"
	"strings"
	"time"
)

// Wartung unterbrechen und woanders oder durch eine andere Person weitermachen
// (Entwurf 2026-12-05-rundgang-pausieren-design.md). Ein Abschnitt je Person beginnt mit dem ersten
// gespeicherten Punkt (maintenance.TouchSessionTx) und endet mit „Unterbrechen“, „Fertig“ oder nach zwei
// Stunden ohne Punkt (maint_session_job.go).

// vorgViaLeitstand: Herkunft eines Abschnitts, der am Leitstand begonnen wurde.
const vorgViaLeitstand = "leitstand"

// completionVia: Herkunft einer Anfrage an /complete/… – Token des Terminals (Karte oder gewählt), Token des
// Leitstands, sonst die angemeldete Sitzung im PDH.
func (h *Handler) completionVia(r *http.Request) string {
	c := h.boardCompleteClaims(r)
	if c == nil {
		return zeitViaPDH
	}
	if tv, _ := c["tv"].(string); tv == vorgViaKarte || tv == vorgViaGewaehlt {
		return tv
	}
	return vorgViaLeitstand
}

// parseOpenedAt: Öffnen des Assistenten (RFC 3339); unlesbar = keine Angabe.
func parseOpenedAt(s string) *time.Time {
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(s))
	if err != nil {
		return nil
	}
	return &t
}
