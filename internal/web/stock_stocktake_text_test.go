package web

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// Zum Storno einer Inventur gehören zwei Rechte – die Ablehnung nennt beide.
func TestStocktakeReverseRefusalNamesBothRights(t *testing.T) {
	msg := (&Handler{}).stocktakeText(httptest.NewRequest("POST", "/inventory/stocktake/x/reverse", nil), stocktakeNoReverse)
	for _, right := range []string{"inventory.admin", "inventory.storno"} { // ohne Rechteverwaltung steht der Schlüssel da
		if !strings.Contains(msg, right) {
			t.Errorf("%q nennt %s nicht", msg, right)
		}
	}
}
