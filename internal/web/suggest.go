package web

import (
	"context"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"pdh/internal/core/textmatch"
)

// Lernende Autovervollstaendigung (migrations/088). Felder mit
// data-suggest="<art>" bekommen waehrend der Eingabe Vorschlaege aus allen
// bisher gespeicherten Texten dieser Art; uebernommene Vorschlaege steigen in
// der Rangfolge. Der Index lernt alle 10 Minuten neu dazu.

type suggestKind struct {
	sql   string // liefert (text, zeitpunkt)
	lines bool   // jede Zeile ist eine Formulierung (Stichpunkte)
}

const suggestLimitRows = ` LIMIT 20000`

// Marke /*L:<alias>*/ in den Abfragen: wird durch die Bau-Sperre der leeren Person für die
// Anlage des Alias ersetzt (der Index gilt für alle Personen, also darf nichts aus gesperrten
// Anlagen darin stehen).
var suggestKinds = map[string]suggestKind{
	"title": {sql: `SELECT f.title, f.created_at FROM faults f WHERE true /*L:f*/ UNION ALL SELECT t.title, t.created_at FROM tickets t WHERE true /*L:t*/
		UNION ALL SELECT a.title, a.created_at FROM tasks a WHERE true /*L:a*/ UNION ALL SELECT m.title, m.created_at FROM maintenance_tasks m WHERE m.plan_id IS NULL /*L:m*/`},
	"description": {sql: `SELECT f.description, f.created_at FROM faults f WHERE COALESCE(f.description, '') <> '' /*L:f*/
		UNION ALL SELECT t.description, t.created_at FROM tickets t WHERE COALESCE(t.description, '') <> '' /*L:t*/
		UNION ALL SELECT a.description, a.created_at FROM tasks a WHERE COALESCE(a.description, '') <> '' /*L:a*/`},
	"action": {sql: `SELECT x.description, x.created_at FROM fault_actions x WHERE x.fault_id IN (SELECT f.id FROM faults f WHERE true /*L:f*/)
		UNION ALL SELECT x.description, x.created_at FROM ticket_actions x WHERE x.ticket_id IN (SELECT t.id FROM tickets t WHERE true /*L:t*/)
		UNION ALL SELECT x.description, x.created_at FROM maintenance_task_actions x WHERE x.task_id IN (SELECT m.id FROM maintenance_tasks m WHERE true /*L:m*/)
		UNION ALL SELECT x.description, x.created_at FROM task_actions x WHERE x.task_id IN (SELECT a.id FROM tasks a WHERE true /*L:a*/)`},
	"cause": {sql: `SELECT f.root_cause, f.updated_at FROM faults f WHERE COALESCE(f.root_cause, '') <> '' /*L:f*/
		UNION ALL SELECT t.root_cause, t.updated_at FROM tickets t WHERE COALESCE(t.root_cause, '') <> '' /*L:t*/
		UNION ALL SELECT a.root_cause, a.updated_at FROM tasks a WHERE COALESCE(a.root_cause, '') <> '' /*L:a*/`},
	"resolution": {sql: `SELECT f.resolution, f.updated_at FROM faults f WHERE COALESCE(f.resolution, '') <> '' /*L:f*/
		UNION ALL SELECT t.resolution, t.updated_at FROM tickets t WHERE COALESCE(t.resolution, '') <> '' /*L:t*/
		UNION ALL SELECT a.resolution, a.updated_at FROM tasks a WHERE COALESCE(a.resolution, '') <> '' /*L:a*/`},
	"comment": {sql: `SELECT c.text, c.created_at FROM ticket_comments c WHERE c.ticket_id IN (SELECT t.id FROM tickets t WHERE true /*L:t*/)
		UNION ALL SELECT c.text, c.created_at FROM infrastructure_comments c WHERE true /*L:c*/`},
	"training": {sql: `SELECT content, created_at FROM training_sessions WHERE content <> ''`, lines: true},
	"check": {sql: `SELECT s.value, s.updated_at FROM maintenance_task_steps s WHERE s.item_type = 'text' AND s.value <> ''
		AND s.task_id IN (SELECT m.id FROM maintenance_tasks m WHERE true /*L:m*/)`},
}

var suggestMark = regexp.MustCompile(`/\*L:(\w+)\*/`)

// suggestSQL ersetzt die Marken durch die Bau-Sperre der leeren Person (alles im Bau gesperrt);
// zweiter Wert: die Argumente dazu.
func suggestSQL(sql string, s *deptScope) (string, []any) {
	cond, args := sightLockCond(s, "x", 0)
	if cond == "" {
		return suggestMark.ReplaceAllString(sql, ""), nil
	}
	if !suggestMark.MatchString(sql) {
		return sql, nil // keine Marke, kein Platzhalter: Argumente ohne $n lehnt PostgreSQL ab
	}
	return suggestMark.ReplaceAllStringFunc(sql, func(m string) string {
		alias := suggestMark.FindStringSubmatch(m)[1]
		c, _ := sightLockCond(s, alias, 0)
		return " AND " + c
	}), args
}

const suggestTTL = 10 * time.Minute

// suggestLoadHook: nur für Tests – läuft mitten im Laden eines Vorschlagsindex. Im Betrieb nil.
var suggestLoadHook func()

type suggestCache struct {
	mu    sync.Mutex
	idx   map[string]*textmatch.Suggester
	built map[string]time.Time
	gen   uint64 // zählt jedes Verwerfen (forgetConstruction): ein davor begonnenes Laden wird nicht gespeichert
}

var suggestions = &suggestCache{idx: map[string]*textmatch.Suggester{}, built: map[string]time.Time{}}

// suggester liefert den (bei Bedarf neu gelernten) Index einer Feldart.
func (h *Handler) suggester(ctx context.Context, kind string) *textmatch.Suggester {
	k, ok := suggestKinds[kind]
	if !ok || h.db == nil {
		return nil
	}
	suggestions.mu.Lock()
	if s := suggestions.idx[kind]; s != nil && time.Since(suggestions.built[kind]) < suggestTTL {
		suggestions.mu.Unlock()
		return s
	}
	suggestions.mu.Unlock()
	// Hat sich die Sperre während des Aufbaus geändert, baut suggester den Index einmal neu auf; ändert sie sich
	// erneut, gibt es keine Vorschläge (fail-closed) – ein überholter Index geht nie an die Anfrage.
	for attempt := 0; attempt < 2; attempt++ {
		if s, ok := h.loadSuggester(ctx, k, kind); ok {
			return s
		}
	}
	return nil
}

// loadSuggester lädt den Index; ok ist false, wenn die Sperre dabei gewechselt hat (Index überholt).
func (h *Handler) loadSuggester(ctx context.Context, k suggestKind, kind string) (*textmatch.Suggester, bool) {
	suggestions.mu.Lock()
	gen := suggestions.gen
	suggestions.mu.Unlock()
	// Die Sperre ist beim Laden frei (Abfragen können dauern, forgetConstruction darf nicht warten).
	// Wer währenddessen zugleich lädt, lädt doppelt – harmlos.
	var samples []textmatch.Sample
	qsql, qargs := suggestSQL(k.sql, h.deptScopeFor(ctx, "", ""))
	rows, err := h.db.Query(ctx, `SELECT x.t, x.at FROM (`+qsql+`) AS x(t, at) ORDER BY x.at DESC NULLS LAST`+suggestLimitRows, qargs...)
	if err != nil {
		componentLog("vorschlaege").Error().Err(err).Str("art", kind).Msg("texte laden")
		suggestions.mu.Lock()
		defer suggestions.mu.Unlock()
		return suggestions.idx[kind], suggestions.gen == gen
	}
	for rows.Next() {
		var t *string
		var at *time.Time
		if rows.Scan(&t, &at) == nil && t != nil {
			smp := textmatch.Sample{Text: *t}
			if at != nil {
				smp.At = *at
			}
			samples = append(samples, smp)
		}
	}
	rows.Close()
	s := textmatch.NewSuggester(samples, k.lines, time.Now())
	if fb, err := h.db.Query(ctx, `SELECT phrase, accepted FROM text_suggestion_feedback WHERE kind = $1`, kind); err == nil {
		for fb.Next() {
			var p string
			var n int
			if fb.Scan(&p, &n) == nil {
				s.Feedback(p, n)
			}
		}
		fb.Close()
	}
	if hook := suggestLoadHook; hook != nil {
		hook()
	}
	suggestions.mu.Lock()
	defer suggestions.mu.Unlock()
	if suggestions.gen != gen { // zwischendurch verworfen: der Stand könnte gesperrte Texte enthalten
		return nil, false
	}
	suggestions.idx[kind], suggestions.built[kind] = s, time.Now()
	return s, true
}

// SuggestWeb: GET /suggest?k=<art>&q=<aktuelle Zeile>
func (h *Handler) SuggestWeb(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	line := q.Get("q")
	if len(line) > 500 {
		line = line[len(line)-500:]
	}
	res := textmatch.Result{Items: []string{}}
	if s := h.suggester(r.Context(), q.Get("k")); s != nil {
		suggestions.mu.Lock()
		res = s.Suggest(line, 6)
		suggestions.mu.Unlock()
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, res)
}

// SuggestAcceptWeb: POST /suggest/accept (k, text) – uebernommener Vorschlag.
func (h *Handler) SuggestAcceptWeb(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	kind := r.FormValue("k")
	text := strings.TrimSpace(r.FormValue("text"))
	if _, ok := suggestKinds[kind]; !ok || text == "" || len([]rune(text)) > 300 {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	key := textmatch.Normalize(text)
	if len(key) > 300 {
		key = key[:300]
	}
	_, err := h.db.Exec(r.Context(), `
		INSERT INTO text_suggestion_feedback (kind, phrase_key, phrase) VALUES ($1, $2, $3)
		ON CONFLICT (kind, phrase_key) DO UPDATE SET accepted = text_suggestion_feedback.accepted + 1, last_at = NOW()`, kind, key, text)
	if err == nil {
		suggestions.mu.Lock()
		if s := suggestions.idx[kind]; s != nil {
			s.Feedback(text, 1)
		}
		suggestions.mu.Unlock()
	}
	w.WriteHeader(http.StatusNoContent)
}
