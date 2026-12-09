package web

import (
	"context"
	"net/http"

	"pdh/internal/modules/inventory"
)

// bmExcluded: Unterorte der Ausgabestelle point (Lagerort), an denen die Person das Recht perm nicht hat. Ein Ort
// ohne Recht schneidet seinen ganzen Zweig ab; die Ausgabestelle selbst ist über das Recht an ihr bereits geprüft.
func (h *Handler) bmExcluded(r *http.Request, point, perm string) []string {
	if point == "" || !isUUIDString(point) || h.db == nil {
		return nil
	}
	if h.hasPermEverywhere(r, perm) {
		return nil
	}
	rows, err := h.db.Query(r.Context(), `WITH RECURSIVE sub AS (
			SELECT id, parent_id, 0 AS d FROM storage_nodes WHERE id = $1::uuid
			UNION ALL
			SELECT c.id, c.parent_id, sub.d + 1 FROM storage_nodes c JOIN sub ON c.parent_id = sub.id WHERE c.active AND sub.d < 50)
		SELECT id::text, COALESCE(parent_id::text, '') FROM sub WHERE id <> $1::uuid`, point)
	if err != nil {
		componentLog("bm").Error().Err(err).Msg("unterorte der ausgabestelle laden")
		return nil // dieselbe Regel wie hasPermRec bei Datenbankfehler; die Buchung selbst scheitert dann ebenfalls
	}
	defer rows.Close()
	children := map[string][]string{}
	for rows.Next() {
		var id, parent string
		if rows.Scan(&id, &parent) == nil {
			children[parent] = append(children[parent], id)
		}
	}
	var out []string
	var walk func(id string)
	walk = func(id string) {
		for _, c := range children[id] {
			if !h.hasPermRec(r, perm, "storage", c) {
				out = append(out, c)
				continue
			}
			walk(c)
		}
	}
	walk(point)
	return out
}

// bmExclCtx: Anfrage-Kontext mit den ausgeschlossenen Unterorten (siehe bmExcluded).
func (h *Handler) bmExclCtx(r *http.Request, point, perm string) context.Context {
	return inventory.WithBMExcluded(r.Context(), h.bmExcluded(r, point, perm))
}

// bmScope hängt die Ausschlüsse an die Anfrage selbst, damit alle folgenden Abfragen sie nutzen.
func (h *Handler) bmScope(r *http.Request, point, perm string) {
	*r = *r.WithContext(h.bmExclCtx(r, point, perm))
}
