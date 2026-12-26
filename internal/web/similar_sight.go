package web

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"

	"pdh/internal/modules/faults"
	"pdh/pkg/response"
)

// Ähnliche Störungen (Detailseite, Analyse der Schnittstelle): nur die, die die Person sieht
// (view_scope.go). Eine gespeicherte Analyse stützt sich auch auf den Text dieser Störungen: sieht die
// Person eine davon nicht oder gibt es sie nicht mehr, bleibt statt des Analysetexts nur der Hinweis.

// similarShown / similarPool: angezeigt werden 5; gesucht werden alle Treffer (höchstens so viele wie
// Kandidaten, faults.FindSimilar), damit die Sicht vor der Kürzung wirkt.
const (
	similarShown = 5
	similarPool  = 1500
)

const msgAnalysisHidden = "Die Analyse ist ausgeblendet: Sie stützt sich auf Störungen, die du nicht ansehen darfst."

// visibleSimilar: die sichtbaren Treffer, höchstens similarShown (Sicht nil = alle).
func (h *Handler) visibleSimilar(ctx context.Context, s *deptScope, list []faults.SimilarFault) []faults.SimilarFault {
	out := []faults.SimilarFault{}
	ids := make([]string, len(list))
	for i, f := range list {
		ids[i] = f.ID
	}
	seen, err := h.visibleFaultIDs(ctx, s, ids)
	if err != nil {
		componentLog("rechte").Error().Err(err).Msg("sicht auf ähnliche störungen")
		return out
	}
	for _, f := range list {
		if len(out) == similarShown {
			break
		}
		if s == nil || seen[f.ID] {
			out = append(out, f)
		}
	}
	return out
}

// visibleFaultIDs: welche der Störungen es gibt und die Person sieht – in einer Abfrage.
func (h *Handler) visibleFaultIDs(ctx context.Context, s *deptScope, ids []string) (map[string]bool, error) {
	seen := map[string]bool{}
	if s == nil || len(ids) == 0 {
		return seen, nil
	}
	cond, args := sightSQL(s, "fault", "r", 1)
	rows, err := h.db.Query(ctx, `SELECT r.id::text FROM faults r WHERE r.id::text = ANY($1)`+cond, append([]any{ids}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		seen[id] = true
	}
	return seen, rows.Err()
}

// similarSourcesVisible: sieht die Person alle Störungen, aus denen eine Analyse stammt? Gelöschte
// Quellen lassen sich nicht mehr prüfen und zählen als nicht sichtbar.
func (h *Handler) similarSourcesVisible(ctx context.Context, s *deptScope, ids []string) bool {
	if s == nil || len(ids) == 0 {
		return true
	}
	seen, err := h.visibleFaultIDs(ctx, s, ids)
	if err != nil {
		componentLog("rechte").Error().Err(err).Msg("quellen der analyse prüfen")
		return false
	}
	for _, id := range ids {
		if !seen[id] {
			return false
		}
	}
	return true
}

var apiSimilarRe = regexp.MustCompile(`^/faults/[^/]+/(analysis|analyze)/?$`)

// apiSimilarFaults filtert die ähnlichen Störungen in den Antworten der Analyse.
func (h *Handler) apiSimilarFaults(next http.Handler, path string) http.Handler {
	if !apiSimilarRe.MatchString(path) {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		uid, valid := h.apiTokenUser(r)
		if !valid || h.users == nil { // ohne gültiges Token antwortet die Anmeldung mit 401
			next.ServeHTTP(w, r)
			return
		}
		u, err := h.users.GetByID(r.Context(), uid)
		if uid == "" || err != nil || u == nil {
			apiDenyJSON(w, "Kein Zugriff")
			return
		}
		s := h.deptScopeFor(r.Context(), u.ID, string(u.Role))
		if s == nil {
			next.ServeHTTP(w, r)
			return
		}
		rec := apiBuffered(next, r)
		body := rec.buf.Bytes()
		if rec.status == http.StatusOK {
			var doc map[string]any
			if err := json.Unmarshal(body, &doc); err != nil {
				response.Error(w, http.StatusNotFound, "keine analyse vorhanden")
				return
			}
			if data, ok := doc["data"].(map[string]any); ok {
				list, _ := data["similar_faults"].([]any)
				ids := []string{}
				for _, item := range list {
					m, _ := item.(map[string]any)
					id, _ := m["id"].(string)
					ids = append(ids, id)
				}
				if !h.similarSourcesVisible(r.Context(), s, ids) {
					data["summary"], data["possible_causes"], data["steps"] = msgAnalysisHidden, []any{}, []any{}
				}
				keep := []any{}
				for _, item := range list {
					m, _ := item.(map[string]any)
					if id, _ := m["id"].(string); id != "" && h.recordInScope(r.Context(), s, "fault", id) {
						keep = append(keep, item)
					}
				}
				data["similar_faults"] = keep
			}
			if body, err = json.Marshal(doc); err != nil {
				response.Error(w, http.StatusNotFound, "keine analyse vorhanden")
				return
			}
		}
		apiSendBuffered(w, rec, body)
	})
}
