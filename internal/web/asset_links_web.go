package web

// Block „Standort und Zugehörigkeit“ an den Stammdaten einer Anlage (Betriebsmittel Teil 1):
// Route POST /infrastructure/{id}/links. Die Regeln stehen in asset_links.go (saveAssetLinks).

import (
	"errors"
	"net/http"
	"strings"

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

// InfraPartsSearchWeb: GET /infrastructure/{id}/parts-search?q= – Ersatzteile zum Eintragen am Gerät
// (Suche nach Nummer, Name, EAN oder Herstellernummer). Nur mit dem Recht, das Gerät zu bearbeiten,
// und nur Teile mit Lagersicht der Person; höchstens zwölf Treffer.
func (h *Handler) InfraPartsSearchWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !isUUIDString(id) || !h.hasPermRec(r, "infrastructure.edit", "infrastructure", id) {
		completionJSON(w, http.StatusForbidden, map[string]any{"error": tr(h.requestLang(r), "Keine Berechtigung.")})
		return
	}
	h.partsSearchJSON(w, r)
}

// partsSearchJSON: Antwort der Teilesuche (?q=) für pdh-usespart.js; das Recht der Seite prüft der Aufrufer.
func (h *Handler) partsSearchJSON(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if rr := []rune(q); len(rr) < 2 {
		completionJSON(w, http.StatusOK, map[string]any{"results": []BookPart{}})
		return
	} else if len(rr) > 100 {
		q = string(rr[:100])
	}
	sc, err := h.stockScopeFor(r)
	if err != nil {
		componentLog("lager").Error().Err(err).Msg("abteilungen für die teilesuche")
		completionJSON(w, http.StatusInternalServerError, map[string]any{"error": tr(h.requestLang(r), "Die Suche ist fehlgeschlagen.")})
		return
	}
	out := []BookPart{}
	if !sc.None() {
		rows, err := h.db.Query(r.Context(), `WITH `+stockPartDeptCTE+` SELECT sp.id::text, sp.part_number, sp.name, sp.unit
			FROM spare_parts sp
			WHERE sp.active AND sp.hidden_at IS NULL AND `+stockPartVisibleSQL("sp", 1)+`
			  AND (lower(sp.part_number) = lower($2) OR COALESCE(sp.ean, '') = $2
			       OR sp.part_number ILIKE $3 OR sp.name ILIKE $3 OR COALESCE(sp.manufacturer_part, '') ILIKE $3)
			ORDER BY sp.name LIMIT 12`, sc.Arg(), q, "%"+escapeLike(q)+"%")
		if err != nil {
			componentLog("lager").Error().Err(err).Msg("teile suchen")
			completionJSON(w, http.StatusInternalServerError, map[string]any{"error": tr(h.requestLang(r), "Die Suche ist fehlgeschlagen.")})
			return
		}
		defer rows.Close()
		for rows.Next() {
			var p BookPart
			if rows.Scan(&p.ID, &p.Number, &p.Name, &p.Unit) == nil {
				p.Locs = []BookLoc{}
				out = append(out, p)
			}
		}
	}
	completionJSON(w, http.StatusOK, map[string]any{"results": out})
}
