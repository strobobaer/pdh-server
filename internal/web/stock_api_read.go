package web

import (
	"context"
	"net/http"

	"pdh/internal/core/stockscope"
	"pdh/internal/core/storage"
	"pdh/pkg/middleware"
)

// Lager-Schnittstelle (0.82.104): Prüfungen für /api/v1/inventory und /api/v1/storage, verdrahtet in
// cmd/server/main.go. Was jemand sieht, ist dieselbe Regel wie auf den Lagerseiten (stock_scope.go).

// stockNoSight: ohne eines der Rechte, die auch die Seite „Ersatzteile“ öffnen (inventoryPagePerms).
const stockNoSight = "keine berechtigung (lager ansehen)"

// StockSight: was die angemeldete Person im Lager sieht (inventory.Handler.Sight und
// storage.Handler.Sight). Ohne Lager-Recht 403; sind Person oder Abteilungen nicht lesbar, 500.
// Systembenutzer (Terminals) sehen dasselbe wie auf der Seite „Ersatzteile“: Es zählt ihr Recht.
func (h *Handler) StockSight(r *http.Request) (stockscope.Sight, int, string) {
	req, code, msg := h.stockAPIReq(r)
	if code == http.StatusForbidden {
		msg = stockNoSight
	}
	if code != 0 {
		return stockscope.Sight{}, code, msg
	}
	sc, err := h.stockScopeFor(req)
	if err != nil {
		componentLog("lager").Error().Err(err).Msg("abteilungen für die lager-schnittstelle")
		return stockscope.Sight{}, http.StatusInternalServerError, "abteilungen nicht lesbar"
	}
	if sc.none() {
		return stockscope.Sight{}, http.StatusForbidden, stockNoSight
	}
	return stockscope.Sight(sc), 0, ""
}

// PartAssetAllowed: Anlage eines Teils über die Schnittstelle setzen, ändern oder entfernen
// (inventory.Handler.AssetAllowed) – dieselben Prüfungen wie in den Stammdaten; beim Anlegen
// (partID leer) zählt das Recht zum Anlegen in der Abteilung der Anlage.
func (h *Handler) PartAssetAllowed(r *http.Request, partID, oldInfra, newInfra string) (int, string) {
	req, code, msg := h.stockAPIReq(r)
	if code == http.StatusForbidden {
		msg = "keine berechtigung (lager bearbeiten)"
	}
	if code != 0 {
		return code, msg
	}
	perm := "inventory.edit"
	if partID == "" {
		perm = "inventory.create"
	}
	return h.partInfraChange(req, perm, partID, oldInfra, newInfra)
}

// stocktakeOpenFor: Ablehnung „am Lagerort läuft eine Inventur“ für die Person uid – ohne den Namen
// eines Unterorts, den sie nicht sieht.
func (h *Handler) stocktakeOpenFor(r *http.Request, uid string, open *storage.StocktakeOpenError) error {
	sight, _, _ := h.StockSight(r.WithContext(context.WithValue(r.Context(), middleware.UserIDKey, uid)))
	return h.storage.HideStocktakeNode(r.Context(), open, sight)
}
