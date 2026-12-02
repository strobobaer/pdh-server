package web

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/archive"
)

// Reiter „Vorgänge“ an der Anlage (0.82.102): alle Vorgänge der Anlage (und
// auf Wunsch ihrer Unteranlagen) mit Zustand offen, erledigt oder archiviert –
// archivierte nur zum Ansehen. Arten: Ticket, Störung, Aufgabe, Wartung,
// Rüstzeit (samt Ordnung & Sauberkeit) und Stillstand.

const infraRecordsLimit = 200

// infraRecordKinds: Reihenfolge und Schlüssel der Arten im Filter.
var infraRecordKinds = []string{"fault", "ticket", "task", "maintenance_task", "setup", "downtime"}

// infraRecordsSQL liefert je Art Zeilen (kind, id, title, state, closed_at, who, url).
// Der Zustand kommt aus archive.Kinds: archiviert = archived_at gesetzt, erledigt = DoneCond,
// sonst offen. Parameter: $1 Anlage, $2 Unteranlagen, $3 Suche, $4 von, $5 bis, $6 Grenze,
// $7 Arten (NULL = alle), $8 Zustand (leer = alle).
func infraRecordsSQL() string {
	const who = `COALESCE(NULLIF(TRIM(COALESCE(u.first_name,'') || ' ' || COALESCE(u.last_name,'')), ''), '')`
	k := archive.Kinds
	state := func(kind string) string {
		return `CASE WHEN archived_at IS NOT NULL THEN 'archiviert' WHEN ` + k[kind].DoneCond + ` THEN 'erledigt' ELSE 'offen' END`
	}
	closed := func(kind string) string {
		return `CASE WHEN archived_at IS NOT NULL OR ` + k[kind].DoneCond + ` THEN ` + k[kind].ClosedExpr + ` END`
	}
	return `
WITH RECURSIVE` + infraScopeCTE + `,
recs AS (
	SELECT 'fault'::text AS kind, id::text AS id, title::text AS title, ` + state("fault") + ` AS state,
	       ` + closed("fault") + ` AS closed_at, created_at AS at,
	       (SELECT ` + who + ` FROM users u WHERE u.id = faults.assigned_to) AS who, '/faults/' || id AS url
	  FROM faults WHERE infrastructure_id IN (SELECT id FROM scope)
	UNION ALL
	SELECT 'ticket', id::text, title::text, ` + state("ticket") + `, ` + closed("ticket") + `, created_at,
	       (SELECT ` + who + ` FROM users u WHERE u.id = tickets.assigned_to), '/tickets/' || id
	  FROM tickets WHERE infrastructure_id IN (SELECT id FROM scope)
	UNION ALL
	SELECT 'task', id::text, title::text, ` + state("task") + `, ` + closed("task") + `, created_at,
	       (SELECT COALESCE(string_agg(` + who + `, ', '), '') FROM task_assignees tas JOIN users u ON u.id = tas.user_id WHERE tas.task_id = tasks.id),
	       '/tasks/' || id
	  FROM tasks WHERE infrastructure_id IN (SELECT id FROM scope)
	UNION ALL
	SELECT 'maintenance_task', id::text, title::text, ` + state("maintenance_task") + `, ` + closed("maintenance_task") + `, COALESCE(completed_at, due_date::timestamptz, created_at),
	       (SELECT ` + who + ` FROM users u WHERE u.id = maintenance_tasks.assigned_to), '/maintenance/tasks/' || id
	  FROM maintenance_tasks WHERE infrastructure_id IN (SELECT id FROM scope)
	UNION ALL
	SELECT 'setup', s.id::text, (` + setupTitleSQL + `)::text, ` + state("setup") + `, ` + closed("setup") + `, s.started_at,
	       (SELECT ` + who + ` FROM users u WHERE u.id = s.assigned_to), '/setup/' || s.id
	  FROM setup_times s WHERE s.infrastructure_id IN (SELECT id FROM scope)
	UNION ALL
	SELECT 'downtime', id::text, reason_name::text, ` + state("downtime") + `, ` + closed("downtime") + `, started_at,
	       actor_name::text, ''
	  FROM downtimes WHERE infrastructure_id IN (SELECT id FROM scope)
)
SELECT kind, id, title, state, closed_at, at, COALESCE(who, ''), url
  FROM recs
 WHERE ($3::text = '' OR title ILIKE $3::text)
   AND ($4::date IS NULL OR at >= $4::date)
   AND ($5::date IS NULL OR at < $5::date + 1)
   AND ($7::text[] IS NULL OR kind = ANY($7::text[]))
   AND ($8::text = '' OR state = $8::text)
 ORDER BY at DESC
 LIMIT $6`
}

// InfraRecordRow: eine Zeile der Liste.
type InfraRecordRow struct {
	Kind, ID, Title, State, Who, URL string
	ClosedLabel                      string
}

// InfraRecordsResult: Daten des Fragments „infra-records-results“.
type InfraRecordsResult struct {
	Lang      string
	Rows      []InfraRecordRow
	Truncated bool
}

// Language für die Übersetzung im Fragment.
func (r *InfraRecordsResult) Language() string { return r.Lang }

// parseInfraRecordsFilter: Art (leer = alle), Zustand, Zeitraum, Suche und Unteranlagen
// (ohne Formular standardmäßig an).
func parseInfraRecordsFilter(r *http.Request) (kinds map[string]bool, state, search string, from, to *time.Time, children bool) {
	q := r.URL.Query()
	for _, k := range q["kind"] {
		for _, known := range infraRecordKinds {
			if k == known {
				if kinds == nil {
					kinds = map[string]bool{}
				}
				kinds[k] = true
			}
		}
	}
	switch s := q.Get("state"); s {
	case "offen", "erledigt", "archiviert":
		state = s
	}
	if v := strings.TrimSpace(q.Get("q")); v != "" {
		search = likePattern(v)
	}
	if t, err := time.Parse("2006-01-02", q.Get("from")); err == nil {
		from = &t
	}
	if t, err := time.Parse("2006-01-02", q.Get("to")); err == nil {
		to = &t
	}
	children = q.Get("children") == "1" || q.Get("filtered") == ""
	return
}

// loadInfraRecords lädt die Vorgänge der Anlage; Zeilen von Vorgängen außerhalb der
// eigenen Abteilung fallen weg (wie in der Anlagen-Historie).
func (h *Handler) loadInfraRecords(ctx context.Context, r *http.Request, infraID string) (*InfraRecordsResult, error) {
	kinds, state, search, from, to, children := parseInfraRecordsFilter(r)
	var kindList []string
	for _, k := range infraRecordKinds {
		if kinds[k] {
			kindList = append(kindList, k)
		}
	}
	s := h.requestScope(r)
	// Mit Abteilungsfilter großzügig lesen, damit nach dem Filtern noch genug übrig sind.
	fetch := infraRecordsLimit + 1
	if s != nil {
		fetch = 2000
	}
	rows, err := h.db.Query(ctx, infraRecordsSQL(), infraID, children, search, from, to, fetch, kindList, state)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	res := &InfraRecordsResult{Lang: h.requestLang(r)}
	allowed := map[string]bool{}
	for rows.Next() {
		var row InfraRecordRow
		var closed, at *time.Time
		if err := rows.Scan(&row.Kind, &row.ID, &row.Title, &row.State, &closed, &at, &row.Who, &row.URL); err != nil {
			return nil, err
		}
		if s != nil {
			key := row.Kind + "|" + row.ID
			ok, seen := allowed[key]
			if !seen {
				ok = h.recordInScope(ctx, s, row.Kind, row.ID)
				allowed[key] = ok
			}
			if !ok {
				continue
			}
		}
		if closed != nil {
			row.ClosedLabel = closed.Local().Format("02.01.2006")
		}
		if len(res.Rows) == infraRecordsLimit {
			res.Truncated = true
			break
		}
		res.Rows = append(res.Rows, row)
	}
	return res, rows.Err()
}

// InfraRecordsWeb liefert das Fragment des Reiters „Vorgänge“ (htmx).
func (h *Handler) InfraRecordsWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canViewInfra(r) {
		infraForbidden(w)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if h.db == nil {
		fmt.Fprint(w, `<div style="color:var(--red);font-size:12px">Keine Datenbank</div>`)
		return
	}
	id := chi.URLParam(r, "id")
	res, err := h.loadInfraRecords(r.Context(), r, id)
	if err != nil {
		componentLog("anlagen").Error().Err(err).Str("anlage", id).Msg("anlagen-vorgaenge laden")
		fmt.Fprintf(w, `<div style="color:var(--red);font-size:12px">Fehler: %s</div>`, esc(err.Error()))
		return
	}
	h.renderFragment(w, "infra-records-results", res)
}
