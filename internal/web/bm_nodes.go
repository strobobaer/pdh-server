package web

import (
	"context"
	"fmt"
	"net/http"

	"pdh/internal/modules/inventory"
)

// bmExcluded: Unterorte der Ausgabestelle point (Lagerort), an denen die Person das Recht perm nicht hat. Ein Ort
// ohne Recht schneidet seinen ganzen Zweig ab; die Ausgabestelle selbst ist über das Recht an ihr bereits geprüft.
func (h *Handler) bmExcluded(r *http.Request, point, perm string) ([]string, error) {
	if point == "" || !isUUIDString(point) || h.db == nil {
		return nil, nil
	}
	if h.hasPermEverywhere(r, perm) {
		return nil, nil
	}
	rows, err := h.db.Query(r.Context(), `WITH RECURSIVE sub AS (
			SELECT id, parent_id, 0 AS d FROM storage_nodes WHERE id = $1::uuid
			UNION ALL
			SELECT c.id, c.parent_id, sub.d + 1 FROM storage_nodes c JOIN sub ON c.parent_id = sub.id WHERE c.active AND sub.d < 50)
		SELECT id::text, COALESCE(parent_id::text, '') FROM sub WHERE id <> $1::uuid`, point)
	if err != nil {
		return nil, fmt.Errorf("unterorte der ausgabestelle laden: %w", err) // nie „keine Ausschlüsse“: der Aufrufer lehnt ab
	}
	defer rows.Close()
	children := map[string][]string{}
	for rows.Next() {
		var id, parent string
		if err := rows.Scan(&id, &parent); err != nil {
			return nil, fmt.Errorf("unterorte der ausgabestelle lesen: %w", err)
		}
		children[parent] = append(children[parent], id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("unterorte der ausgabestelle lesen: %w", err)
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
	return out, nil
}

// bmNodeAllowed: darf die Person an dem Lagerort buchen (alle Rechte aus perms)? Anders als hasPermRec lässt ein
// Datenbankfehler hier nie zu: Fehler → Ablehnung (die Buchung scheitert mit dem Fehler).
func (h *Handler) bmNodeAllowed(r *http.Request, node string, perms []string) (bool, error) {
	u := getUser(r)
	if h.db == nil || h.rbac == nil || u == nil {
		return false, nil
	}
	for _, perm := range perms {
		if !h.hasPerm(r, perm) {
			return false, nil
		}
	}
	// Abteilungen (und Sicht) werden genau einmal gelesen; recordPermCheck meldet den Lesefehler, die Entscheidung
	// fällt aus diesen Daten – ohne zweiten, bei einem Fehler freigebenden Lesevorgang.
	check, _, err := h.recordPermCheck(r.Context(), u.ID, string(u.Role), "storage", node)
	if err != nil {
		return false, err
	}
	for _, perm := range perms {
		if !check(perm) {
			return false, nil
		}
	}
	return true, nil
}

// bmExclCtx: Anfrage-Kontext mit den ausgeschlossenen Unterorten (siehe bmExcluded; mehrere Rechte: die Ausschlüsse
// aller Rechte, die Person braucht am Ort also alle) und der Rechteprüfung, die der Buchungskern in der Transaktion für
// jeden belasteten Ort samt Elternkette wiederholt (verschobene Orte, siehe inventory.WithBMNodeGuard). Ein Fehler beim
// Laden liefert keinen Kontext: der Aufrufer muss ablehnen.
func (h *Handler) bmExclCtx(r *http.Request, point string, perms ...string) (context.Context, error) {
	seen := map[string]bool{}
	var all []string
	for _, perm := range perms {
		ex, err := h.bmExcluded(r, point, perm)
		if err != nil {
			return nil, err
		}
		for _, id := range ex {
			if !seen[id] {
				seen[id] = true
				all = append(all, id)
			}
		}
	}
	ctx := inventory.WithBMExcluded(r.Context(), all)
	return inventory.WithBMNodeGuard(ctx, func(_ context.Context, node string) (bool, error) {
		return h.bmNodeAllowed(r, node, perms)
	}), nil
}

// bmScope hängt die Ausschlüsse an die Anfrage selbst, damit alle folgenden Abfragen sie nutzen. Bei einem Fehler
// bleibt die Anfrage unverändert und der Fehler wird zurückgegeben (nie „keine Einschränkung“).
func (h *Handler) bmScope(r *http.Request, point string, perms ...string) error {
	ctx, err := h.bmExclCtx(r, point, perms...)
	if err != nil {
		componentLog("bm").Error().Err(err).Msg("ortsrechte der ausgabestelle")
		return err
	}
	*r = *r.WithContext(ctx)
	return nil
}