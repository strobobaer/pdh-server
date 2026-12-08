package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/archive"
)

// Reiter „Vorgänge“ an der Anlage (0.82.102): alle Vorgänge der Anlage (und
// auf Wunsch ihrer Unteranlagen) mit Zustand offen, erledigt oder archiviert –
// archivierte nur zum Ansehen. Arten: Ticket, Störung, Aufgabe, Wartung,
// Rüstzeit (samt Ordnung & Sauberkeit) und Stillstand. Seit 0.82.105 ist alles
// erreichbar: der Kopf nennt die Gesamtzahlen, „Weitere laden“ hängt je 200
// Zeilen an (Seitenmarke statt OFFSET – nichts doppelt, nichts übersprungen).

const infraRecordsLimit = 200 // Zeilen je Schritt

// infraRecordKinds: Reihenfolge und Schlüssel der Arten im Filter.
var infraRecordKinds = []string{"fault", "ticket", "task", "maintenance_task", "setup", "downtime"}

// infraRecordsCTE: je Art Zeilen (kind, id, title, state, closed_at, at, who_id, who, url),
// gefiltert in „hits“. Der Zustand kommt aus archive.Kinds: archiviert = archived_at gesetzt,
// erledigt = DoneCond, sonst offen. Parameter: $1 Anlage, $2 Unteranlagen, $3 Suche, $4 von,
// $5 bis, $6 Arten, $7 Zustand (leer = alle), $8 Benutzer, $9 Abteilungen, $10 eingeschränkt.
// Liste und Zählung nehmen dieselbe Abfrage und damit dieselbe Rechte- und Abteilungssicht.
func infraRecordsCTE() string {
	k := archive.Kinds
	state := func(kind string) string {
		return `CASE WHEN archived_at IS NOT NULL THEN 'archiviert' WHEN ` + k[kind].DoneCond + ` THEN 'erledigt' ELSE 'offen' END`
	}
	closed := func(kind string) string {
		return `CASE WHEN archived_at IS NOT NULL OR ` + k[kind].DoneCond + ` THEN ` + k[kind].ClosedExpr + ` END`
	}
	return `
WITH RECURSIVE` + infraScopeCTE + `,` + scopeFreeCTE("scope", 9) + `,
recs AS (
	SELECT 'fault'::text AS kind, id::text AS id, title::text AS title, ` + state("fault") + ` AS state,
	       ` + closed("fault") + ` AS closed_at, created_at AS at, assigned_to AS who_id, '' AS who, '/faults/' || id AS url, severity::text AS prio
	  FROM faults WHERE infrastructure_id IN (SELECT id FROM scope) AND ` + recScope("fault", "faults") + `
	UNION ALL
	SELECT 'ticket', id::text, title::text, ` + state("ticket") + `, ` + closed("ticket") + `, created_at, assigned_to, '', '/tickets/' || id, priority::text
	  FROM tickets WHERE infrastructure_id IN (SELECT id FROM scope) AND ` + recScope("ticket", "tickets") + `
	UNION ALL
	SELECT 'task', id::text, title::text, ` + state("task") + `, ` + closed("task") + `, created_at, NULL::uuid, '', '/tasks/' || id, priority::text
	  FROM tasks WHERE infrastructure_id IN (SELECT id FROM scope) AND ` + recScope("task", "tasks") + `
	UNION ALL
	SELECT 'maintenance_task', id::text, title::text, ` + state("maintenance_task") + `, ` + closed("maintenance_task") + `, COALESCE(completed_at, due_date::timestamptz, created_at),
	       assigned_to, '', '/maintenance/tasks/' || id, priority::text
	  FROM maintenance_tasks WHERE infrastructure_id IN (SELECT id FROM scope) AND ` + recScope("maintenance_task", "maintenance_tasks") + `
	UNION ALL
	SELECT 'setup', s.id::text, (` + setupTitleSQL + `)::text, ` + state("setup") + `, ` + closed("setup") + `, s.started_at, s.assigned_to, '', '/setup/' || s.id, ''::text
	  FROM setup_times s WHERE s.infrastructure_id IN (SELECT id FROM scope) AND ` + recScope("setup", "s") + `
	UNION ALL
	SELECT 'downtime', id::text, reason_name::text, ` + state("downtime") + `, ` + closed("downtime") + `, started_at, NULL::uuid, actor_name::text, '', ''::text
	  FROM downtimes WHERE infrastructure_id IN (SELECT id FROM scope) AND ` + recScope("downtime", "downtimes") + `
),
hits AS (
	SELECT * FROM recs
	 WHERE ($3::text = '' OR title ILIKE $3::text)
	   AND ($4::date IS NULL OR at >= $4::date)
	   AND ($5::date IS NULL OR at < $5::date + 1)
	   AND ($6::text[] IS NULL OR kind = ANY($6::text[]))
	   AND ($7::text = '' OR state = $7::text)
)`
}

// infraRecordsSQL: die nächsten Zeilen nach der Seitenmarke ($11 Zeitpunkt, NULL = von vorn,
// $12 Art, $13 Kennung; $14 Grenze), neueste zuerst. Die Namen der Zuständigen erst für die
// Zeilen der Seite.
func infraRecordsSQL() string {
	const who = `COALESCE(NULLIF(TRIM(COALESCE(u.first_name,'') || ' ' || COALESCE(u.last_name,'')), ''), '')`
	return infraRecordsCTE() + `,
page AS (
	SELECT * FROM hits
	 WHERE $11::timestamptz IS NULL OR at < $11::timestamptz OR at = $11::timestamptz AND (kind, id) > ($12::text, $13::text)
	 ORDER BY at DESC, kind, id
	 LIMIT $14
)
SELECT p.kind, p.id, p.title, p.state, p.closed_at, p.at, COALESCE(p.prio, ''),
       COALESCE(CASE WHEN p.kind = 'task' THEN (SELECT string_agg(` + who + `, ', ') FROM task_assignees tas JOIN users u ON u.id = tas.user_id WHERE tas.task_id = p.id::uuid)
                     WHEN p.who_id IS NOT NULL THEN (SELECT ` + who + ` FROM users u WHERE u.id = p.who_id) END, p.who, ''), p.url
  FROM page p
 ORDER BY p.at DESC, p.kind, p.id`
}

// recScope: Abteilungssicht der Art in der Abfrage ($8 Benutzer, $9 Abteilungen, $10
// eingeschränkt) wie scopeCond: Anlage ohne Abteilung, in einer erlaubten oder beteiligt. Die
// Abteilungen der Anlagen stehen einmal in „free“ – je Zeile nachgesehen dauerte es bei 3000
// Vorgängen fast eine Sekunde.
func recScope(kind, alias string) string { return recScopeAt(kind, alias, 8, 10) }

// recScopeAt: dieselbe Bedingung mit frei gewählten Platzhaltern ($pUser Benutzer, $pScoped
// eingeschränkt) – auch für die Anlagen-Historie. Erlaubte Anlagen stehen in der CTE „free“.
func recScopeAt(kind, alias string, pUser, pScoped int) string {
	return fmt.Sprintf("(NOT $%d::bool OR %s.infrastructure_id IN (SELECT id FROM free) OR %s)",
		pScoped, alias, scopePeople(scopeTables[kind], alias, pUser))
}

// scopeFreeCTE: CTE „free“ – die Anlagen aus src ohne Abteilung oder in einer erlaubten ($pDeps).
func scopeFreeCTE(src string, pDeps int) string {
	return fmt.Sprintf(`
free AS MATERIALIZED (
	SELECT s.id FROM %s s LEFT JOIN infrastructure_department d ON d.infrastructure_id = s.id
	 WHERE d.department_id IS NULL OR d.department_id::text = ANY($%d)
)`, src, pDeps)
}

// infraRecordsMark: Seitenmarke „Zeitpunkt|Art|Kennung“ der letzten gezeigten Zeile.
type infraRecordsMark struct {
	At       *time.Time // nil = von vorn
	Kind, ID string
}

func (m infraRecordsMark) String() string {
	return m.At.UTC().Format(time.RFC3339Nano) + "|" + m.Kind + "|" + m.ID
}

// parseInfraRecordsMark: eine ungültige Marke heißt „von vorn“.
func parseInfraRecordsMark(s string) infraRecordsMark {
	p := strings.Split(s, "|")
	if len(p) != 3 || !bareUUIDRe.MatchString(p[2]) {
		return infraRecordsMark{}
	}
	at, err := time.Parse(time.RFC3339Nano, p[0])
	if err != nil {
		return infraRecordsMark{}
	}
	return infraRecordsMark{At: &at, Kind: p[1], ID: p[2]}
}

// InfraRecordRow: eine Zeile der Liste.
type InfraRecordRow struct {
	Kind, ID, Title, State, Who, URL string
	Prio                             string // Priorität der Art (leer bei Rüstzeit und Stillstand)
	Sym                              symbol // Art-Symbol, nur im neuen Rahmen (InfraRecordsResult.Symbols)
	PrioLabel                        string // für Bildschirmleser: „Priorität: Hoch“, nur bei offenen Vorgängen
	ClosedLabel                      string
	Reopen                           string // archiviert und zurückholbar: Adresse des Fensters (record_reopen.go)
}

// InfraRecordsResult: Daten der Fragmente „infra-records-results“ (Kopf mit Zahlen und erste
// Zeilen) und „infra-records-more“ (weitere Zeilen).
type InfraRecordsResult struct {
	Lang    string
	Rows    []InfraRecordRow
	Counts  []InfraRecordCount // je Zustand zur gewählten Filterung, offen zuerst
	Total   int
	Shown   int    // Zeilen bis hier, samt den vorigen Schritten
	MoreURL string // „Weitere laden“; leer = alles gezeigt
	Next    bool   // ein weiterer Schritt: nur Zeilen, ohne Kopf
	Failed  bool   // Laden gescheitert: nur Meldung und Knopf zum Wiederholen
	Symbols bool   // neuer Rahmen: Art-Symbol vor dem Text der Spalte „Art“ (klassisch unverändert)
}

// InfraRecordCount: so viele Vorgänge der Filterung stehen in diesem Zustand.
type InfraRecordCount struct {
	State string
	N     int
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

// infraRecordViewPerm: Ansichtsrecht je Art; ohne das Recht erscheinen die Zeilen der Art nicht.
var infraRecordViewPerm = map[string]string{
	"fault": "faults.view", "ticket": "tickets.view", "task": "tasks.view",
	"maintenance_task": "maintenance.view", "setup": "setup.view", "downtime": "downtime.view",
}

// infraRecordKindsVisible: die Arten, für die die Person das Ansichtsrecht hat.
func (h *Handler) infraRecordKindsVisible(r *http.Request) map[string]bool {
	out := map[string]bool{}
	for _, k := range infraRecordKinds {
		if h.hasPerm(r, infraRecordViewPerm[k]) {
			out[k] = true
		}
	}
	return out
}

// loadInfraRecords lädt die nächsten Vorgänge der Anlage, beim ersten Schritt samt
// Gesamtzahlen. Nur Arten mit Ansichtsrecht; die Abteilungssicht (wie in den Listen: Anlage in
// der Abteilung oder beteiligt) gilt in der Abfrage selbst, so stimmen Zeilen und Zahlen.
func (h *Handler) loadInfraRecords(ctx context.Context, r *http.Request, infraID string) (*InfraRecordsResult, error) {
	kinds, state, search, from, to, children := parseInfraRecordsFilter(r)
	visible := h.infraRecordKindsVisible(r)
	kindList := []string{}
	for _, k := range infraRecordKinds {
		if visible[k] && (kinds == nil || kinds[k]) {
			kindList = append(kindList, k)
		}
	}
	scoped, userID, deps := false, "00000000-0000-0000-0000-000000000000", []string{}
	if s := h.requestScope(r); s != nil {
		scoped, userID, deps = true, s.UserID, append(deps, s.Departments...)
	}
	args := []any{infraID, children, search, from, to, kindList, state, userID, deps, scoped}
	q := r.URL.Query()
	mark := parseInfraRecordsMark(q.Get("after"))
	res := &InfraRecordsResult{Lang: h.requestLang(r), Symbols: h.frameOf(r)}
	if mark.At == nil {
		if err := h.countInfraRecords(ctx, res, args); err != nil {
			return nil, err
		}
	} else { // Zahlen nur für die Anzeige „400 von 450“
		res.Next = true
		res.Shown, _ = strconv.Atoi(q.Get("shown"))
		res.Total, _ = strconv.Atoi(q.Get("total"))
	}
	rows, err := h.db.Query(ctx, infraRecordsSQL(), append(args, mark.At, mark.Kind, mark.ID, infraRecordsLimit+1)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var last infraRecordsMark
	for rows.Next() {
		var row InfraRecordRow
		var closed, at *time.Time
		if err := rows.Scan(&row.Kind, &row.ID, &row.Title, &row.State, &closed, &at, &row.Prio, &row.Who, &row.URL); err != nil {
			return nil, err
		}
		if closed != nil {
			row.ClosedLabel = closed.Local().Format("02.01.2006")
		}
		if len(res.Rows) == infraRecordsLimit {
			res.MoreURL = last.String()
			break
		}
		last = infraRecordsMark{At: at, Kind: row.Kind, ID: row.ID}
		if res.Symbols {
			row.Sym = kindSymbol(res.Lang, row.Kind, row.Prio, row.State == "offen")
			if row.State == "offen" {
				row.PrioLabel = prioritySymbol(res.Lang, row.Prio).Label
			}
		}
		res.Rows = append(res.Rows, row)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	res.Shown += len(res.Rows)
	if res.MoreURL != "" {
		q.Set("after", res.MoreURL)
		q.Set("shown", strconv.Itoa(res.Shown))
		q.Set("total", strconv.Itoa(res.Total))
		res.MoreURL = infraRecordsURL(infraID, q)
	}
	h.fillInfraReopen(r, res.Rows)
	return res, nil
}

func infraRecordsURL(infraID string, q url.Values) string {
	return "/infrastructure/" + url.PathEscape(infraID) + "/records?" + q.Encode()
}

// countInfraRecords: Gesamtzahl je Zustand zur gewählten Filterung (args wie infraRecordsCTE).
func (h *Handler) countInfraRecords(ctx context.Context, res *InfraRecordsResult, args []any) error {
	rows, err := h.db.Query(ctx, infraRecordsCTE()+`
SELECT state, count(*)::int FROM hits GROUP BY state
 ORDER BY CASE state WHEN 'offen' THEN 0 WHEN 'erledigt' THEN 1 ELSE 2 END`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var c InfraRecordCount
		if err := rows.Scan(&c.State, &c.N); err != nil {
			return err
		}
		res.Counts = append(res.Counts, c)
		res.Total += c.N
	}
	return rows.Err()
}

// fillInfraReopen: Knopf „Aus dem Archiv zurückholen“ an archivierten Zeilen, die die Person
// zurückholen darf – je Art eine Abfrage der Abteilungen (sonst je Zeile, wie mayReopen).
// Für Stillstände ist das der einzige Weg (sie haben keine Detailseite).
func (h *Handler) fillInfraReopen(r *http.Request, rows []InfraRecordRow) {
	byKind := map[string][]int{}
	for i, row := range rows {
		if row.State == "archiviert" {
			byKind[row.Kind] = append(byKind[row.Kind], i)
		}
	}
	for kind, idx := range byKind {
		rk, ok := reopenKinds[kind]
		if !ok || !h.hasPerm(r, rk.Perm) {
			continue
		}
		ids := make([]string, len(idx))
		for j, i := range idx {
			ids[j] = rows[i].ID
		}
		var depts map[string][]string
		batch := false
		if h.rbac != nil {
			depts, batch = h.recordDepartmentsBatch(r.Context(), kind, ids)
		}
		for _, i := range idx {
			allowed := false
			if batch {
				allowed = h.hasPermIn(r, rk.Perm, depts[rows[i].ID])
			} else {
				allowed = h.mayReopen(r, kind, rows[i].ID)
			}
			if allowed {
				rows[i].Reopen = reopenURL(kind, rows[i].ID)
			}
		}
	}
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
		if q := r.URL.Query(); parseInfraRecordsMark(q.Get("after")).At != nil {
			// „Weitere laden“: die Antwort ersetzt die Zeile mit dem Knopf – er kommt mit
			// derselben Marke wieder, samt Meldung
			res := &InfraRecordsResult{Lang: h.requestLang(r), Next: true, Failed: true, MoreURL: infraRecordsURL(id, q)}
			res.Shown, _ = strconv.Atoi(q.Get("shown"))
			res.Total, _ = strconv.Atoi(q.Get("total"))
			h.renderFragment(w, "infra-records-more", res)
			return
		}
		fmt.Fprint(w, `<div style="color:var(--red);font-size:12px">Die Vorgänge konnten nicht geladen werden.</div>`)
		return
	}
	if res.Next {
		h.renderFragment(w, "infra-records-more", res)
		return
	}
	h.renderFragment(w, "infra-records-results", res)
}
