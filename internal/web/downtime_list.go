package web

import "net/http"

// downtimeLinkFaults setzt an den Stillständen den Titel der verknüpften Störung – nur, wo die
// Person sie ansehen darf (Abteilungssicht und Bau-Sperre wie in der Störungsliste, dazu
// faults.view bzw. faults.edit in ihrer Abteilung). Sonst bleibt FaultTitle leer und die
// Oberfläche nennt die Störung nicht.
func (h *Handler) downtimeLinkFaults(r *http.Request, entries []downtimeEntry) {
	var ids []string
	seen := map[string]bool{}
	for _, e := range entries {
		if e.FaultID != "" && !seen[e.FaultID] {
			seen[e.FaultID] = true
			ids = append(ids, e.FaultID)
		}
	}
	titles := map[string]string{}
	u := getUser(r)
	if len(ids) > 0 && h.db != nil && h.rbac != nil && u != nil {
		ctx := r.Context()
		sight := h.scopeAllowedIDs(r, "fault")
		check, batch := h.recordPermBatch(ctx, u.ID, string(u.Role), "fault", ids)
		may := func(id string) bool {
			if !sight.OK(id) {
				return false
			}
			if batch {
				return check(id, appViewPerm["fault"]) || check(id, "faults.edit")
			}
			return h.hasPermRec(r, appViewPerm["fault"], "fault", id) || h.hasPermRec(r, "faults.edit", "fault", id)
		}
		rows, err := h.db.Query(ctx, `SELECT id::text, title FROM faults WHERE id = ANY($1::uuid[])`, ids)
		if err != nil {
			componentLog("stillstand").Warn().Err(err).Msg("verknüpfte störungen")
		} else {
			defer rows.Close()
			for rows.Next() {
				var id, title string
				if rows.Scan(&id, &title) == nil {
					titles[id] = title
				}
			}
			rows.Close()
			for id := range titles { // erst nach dem Lesen prüfen (may fragt die Datenbank)
				if !may(id) {
					delete(titles, id)
				}
			}
		}
	}
	for i := range entries {
		entries[i].FaultTitle = titles[entries[i].FaultID]
		if entries[i].FaultTitle == "" {
			entries[i].FaultID = ""
		}
	}
}
