package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/go-chi/chi/v5"

	"pdh/internal/modules/inventory"
)

// StockStornoWeb: POST /inventory/movements/{id}/storno – Gegenbuchung zu einer Lagerbuchung
// (Inventur Paket A, B8). Felder: reason (Pflicht), negativ=1 (die Rückfrage „Bestand würde
// negativ“ wurde bestätigt). Sonderrecht inventory.storno je Zeile in der Abteilung des Lagerorts
// (Teil und Ort wie beim Buchen, bookAllowedAt; inventory.correct reicht nicht); bei einer Umlagerung
// gilt es an beiden Orten. Das gilt auch für Ausgaben der Betriebsmittel.
// Die Antwort geht zurück auf die Liste der Lagerbewegungen (Meldung oder Fehler).
func (h *Handler) StockStornoWeb(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Ungültige Eingabe.", http.StatusBadRequest)
		return
	}
	back := "/inventory/movements"
	// die Filter der Liste behalten (back = ihre Abfrage; der Pfad steht fest)
	keep := url.Values{}
	if q, err := url.ParseQuery(r.FormValue("back")); err == nil {
		for _, k := range []string{"von", "bis", "art", "q", "teil", "lagerort", "anlage", "vorgang", "person", "gruppe"} {
			if v := q.Get(k); v != "" {
				keep.Set(k, v)
			}
		}
	}
	if s := strings.TrimSpace(r.FormValue("sel")); isUUIDString(s) {
		keep.Set("sel", s)
	}
	fail := func(err error) { bookBackTo(w, r, back, keep, "", err) }
	if h.inv == nil || h.rbac == nil {
		fail(errors.New("Das Lager ist nicht verfügbar."))
		return
	}
	id := strings.ToLower(strings.TrimSpace(chi.URLParam(r, "id")))
	if !isUUIDString(id) {
		fail(errors.New("Buchung nicht gefunden"))
		return
	}
	reason := strings.TrimSpace(r.FormValue("reason"))
	if len([]rune(reason)) > 200 {
		reason = string([]rune(reason)[:200])
	}
	user := getUser(r)
	if user == nil {
		http.Error(w, "Bitte neu anmelden.", http.StatusUnauthorized)
		return
	}
	check := func(orig []*inventory.StockMovement) error {
		ctx, cancel := context.WithTimeout(r.Context(), stocktakeCheckTimeout)
		defer cancel()
		r2 := r.WithContext(ctx)
		cs := h.constructionSight(r2)
		for _, o := range orig {
			if h.movementLocked(ctx, cs, o.ID) {
				return errors.New(msgConstructionLocked)
			}
			if !h.bookAllowedAt(r2, "inventory.storno", o.PartID, o.StorageNodeID) {
				return errors.New("Für diese Buchung fehlt am Lagerort das Recht zum Stornieren.")
			}
		}
		return nil
	}
	moves, err := h.inv.Storno(r.Context(), id, reason, user.ID, inventory.StornoOpts{
		AllowNegative: r.FormValue("negativ") == "1", Check: check})
	if err != nil {
		var neg *inventory.NegativeStockError
		if errors.As(err, &neg) {
			fail(errors.New("Das Storno würde den Bestand am Lagerort negativ machen (vorhanden: " +
				formatQty(neg.Have) + "). Zum Bestätigen bitte „Auch wenn der Bestand ins Minus geht“ ankreuzen."))
			return
		}
		fail(err)
		return
	}
	componentLog("lager").Info().Str("storno", id).Int("zeilen", len(moves)).Str("von", user.ID).Msg("lagerbuchung storniert")
	msg := "Buchung storniert."
	if len(moves) > 1 {
		msg = "Umlagerung storniert (beide Seiten)."
	}
	bookBackTo(w, r, back, keep, msg, nil)
}
