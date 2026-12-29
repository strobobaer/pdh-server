package web

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"pdh/internal/core/tooling"
)

// Werkzeugarchiv: Scannen (Paket 4). Ein Werkzeug erkennt das PDH am QR-Code des Etiketts (…/werkzeuge/{id}), an seiner
// Nummer (WZ-…) und – wo kein Etikett hält – an der eingravierten Nummer. Gesucht wird nur unter den sichtbaren.

var toolingQRRe = regexp.MustCompile(`/werkzeuge/([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12})(?:[/?#].*)?$`)

// toolingCode: Kennung aus dem QR-Code, sonst der Text selbst.
func toolingCode(code string) string {
	code = strings.TrimSpace(code)
	if m := toolingQRRe.FindStringSubmatch(code); m != nil {
		return strings.ToLower(m[1])
	}
	return code
}

// toolingHits: Werkzeuge zu einem Code. Kennung und Nummer sind eindeutig; bei der Gravur gehen Werkzeuge im Bestand den
// ausgemusterten vor (eine Gravur darf danach neu vergeben werden).
func toolingHits(list []toolingItem, code string) []toolingItem {
	code = toolingCode(code)
	if code == "" {
		return nil
	}
	var here, gone []toolingItem
	for _, t := range list {
		switch {
		case strings.EqualFold(t.ID, code) || strings.EqualFold(t.Number, code):
			return []toolingItem{t}
		case !strings.EqualFold(strings.TrimSpace(t.Engraved), code):
		case t.Status == tooling.Retired:
			gone = append(gone, t)
		default:
			here = append(here, t)
		}
	}
	if len(here) > 0 {
		return here
	}
	return gone
}

// toolingScanTarget: Ziel eines gescannten Werkzeugs ("" = kein Werkzeug). Eine Gravur ist oft nur eine kurze Zahl: Gibt es
// auch ein Ersatzteil mit dieser Nummer, gilt das Teil.
func (h *Handler) toolingScanTarget(r *http.Request, code string) string {
	key := toolingCode(code)
	if h.db == nil || key == "" || len(key) > 200 || !h.hasPerm(r, permToolingView) {
		return ""
	}
	if key != strings.TrimSpace(code) { // QR-Code: Die Akte prüft das Recht und sagt, was los ist
		return toolingURL + "/" + key
	}
	sight, err := h.toolingSight(r)
	var list []toolingItem
	if err == nil {
		list, err = h.toolingItems(r.Context(), sight, `lower(i.number) = lower($2) OR lower(btrim(i.engraved_no)) = lower($2)`, key)
	}
	if err != nil {
		componentLog("werkzeuge").Error().Err(err).Msg("gescanntes werkzeug suchen")
		return ""
	}
	hits := toolingHits(list, key)
	if len(hits) == 0 {
		return ""
	}
	if !strings.EqualFold(hits[0].Number, key) && h.hasPerm(r, "inventory.view") && len(h.matchParts(r.Context(), normCodes(key), nil, "")) > 0 {
		return ""
	}
	if len(hits) == 1 {
		return hits[0].URL()
	}
	return toolingURL + "?liste=1&q=" + url.QueryEscape(key)
}
