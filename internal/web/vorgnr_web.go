package web

import (
	"context"
	"fmt"

	"pdh/internal/core/vorgnr"
)

// Fortlaufende Vorgangsnummer (Migration 447, internal/core/vorgnr): Anzeige-Hilfen der Web-Schicht.

// vorgNrOf lässt die fertig formatierte Nummer („ST-0012“) nur für die Arten gelten, die den
// Nummernkreis haben; Rüstzeiten tragen ihre RZ-Nummer schon im Titel.
func vorgNrOf(kind, number string) string {
	if _, ok := vorgnr.ArtOf(kind); ok {
		return number
	}
	return ""
}

// vorgNr formatiert die Nummer einer Art („fault“, „ticket“, „task“, „maintenance“, „project“);
// leer bei unbekannter Art oder ohne Nummer.
func vorgNr(kind string, n int) string {
	a, ok := vorgnr.ArtOf(kind)
	if !ok {
		return ""
	}
	return vorgnr.Format(a, n)
}

// vorgNrTitle: „ST-0012 · Titel“ (nur Titel ohne Nummer).
func vorgNrTitle(kind string, n int, title string) string {
	return joinSub(vorgNr(kind, n), title)
}

// recordNumber liefert die Vorgangsnummer („ST-0012“) des Datensatzes; leer für Arten ohne
// Nummernkreis (Rüstzeit, KVP, Anlage …) und wenn der Datensatz fehlt.
func (h *Handler) recordNumber(ctx context.Context, module, id string) string {
	art, ok := vorgnr.ArtOf(module)
	mi, known := recordModules[module]
	if !ok || !known || h.db == nil || id == "" {
		return ""
	}
	var n string
	_ = h.db.QueryRow(ctx, fmt.Sprintf(`SELECT %s FROM %s WHERE id = $1::uuid`, vorgnr.SQL(art, ""), mi.Table), id).Scan(&n)
	return n
}
