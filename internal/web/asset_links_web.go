package web

// Block „Standort und Zugehörigkeit“ an den Stammdaten einer Anlage (Betriebsmittel Teil 1):
// Route POST /infrastructure/{id}/links. Die Regeln stehen in asset_links.go (saveAssetLinks).

import (
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"
)

// InfraLinksWeb speichert Standort, „Gehört zu“ und „Versorgt“ eines Geräts. Das Recht am Gerät
// (mit Abteilung) und die Sicht auf das Ziel prüft saveAssetLinks; die Rechte-Regel in gateRules
// und die Bau-Sperre (ConstructionWriteGuard) greifen davor. Dieselbe Prozess-Sperre wie beim
// Verschieben und Bearbeiten, damit sich zwei Umhängungen nicht kreuzen.
func (h *Handler) InfraLinksWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	lang := h.requestLang(r)
	in := parseAssetLinkForm(r)
	msg, err := withTreeLock(func() (string, error) { return h.saveAssetLinks(r, id, in) })
	back := "/infrastructure/" + id + "?tab=master"
	if err != nil {
		var le *assetLinkError
		if errors.As(err, &le) {
			err = errors.New(tr(lang, le.Msg))
		}
		infraRedirect(w, r, back, "", err)
		return
	}
	infraRedirect(w, r, back, tr(lang, msg), nil)
}
