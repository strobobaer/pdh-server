package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"pdh/internal/core/assignees"
	"pdh/internal/core/urgency"
	"strconv"
	"strings"
	"time"

	"pdh/internal/modules/calc"
	"pdh/internal/modules/faults"
)

// Copilot-Werkzeuge: lesender Zugriff auf die PDH-Daten mit den Rechten der
// fragenden Person (Modulrechte *.view und Abteilungs-Sicht wie in den Listen).
// Es wird nichts geaendert und nichts ausserhalb des PDH abgefragt.

type copilotKind struct {
	Key, Label, Table, ScopeRef, Perm, TitleCol, URL, ActionsTable, ActionsFK, PrioCol string
	Archived                                                                           bool
}

var copilotKinds = []copilotKind{
	{"fault", "Störung", "faults", "fault", "faults.view", "title", "/faults/", "fault_actions", "fault_id", "severity", true},
	{"ticket", "Ticket", "tickets", "ticket", "tickets.view", "title", "/tickets/", "ticket_actions", "ticket_id", "priority", true},
	{"task", "Aufgabe", "tasks", "task", "tasks.view", "title", "/tasks/", "task_actions", "task_id", "priority", true},
	{"maintenance", "Wartungsauftrag", "maintenance_tasks", "maintenance_task", "maintenance.view", "title", "/maintenance/tasks/", "maintenance_task_actions", "task_id", "priority", true},
	{"project", "Projekt", "projects", "project", "", "name", "/projects/", "", "", "", false},
}

func copilotKindByKey(k string) (copilotKind, bool) {
	for _, c := range copilotKinds {
		if c.Key == k {
			return c, true
		}
	}
	return copilotKind{}, false
}

const copilotOpenCond = `r.status::text NOT IN ('resolved','closed','done','completed','skipped','archive')`

type copilotData struct {
	h      *Handler
	userID string
	scope  *deptScope
	can    func(string) bool
	conn   *copilotConn   // Frage von einer Verbindungsseite: zusätzliche Werkzeuge (copilot_mapping.go)
	energy *copilotEnergy // Frage von der Seite „Messstellen“ (energy_copilot.go)
	esppdh *copilotESPPDH // Frage von der Seite „Eigene Vorlagen“ (esppdh_copilot.go)
	// assetRead: Prüfung je Anlage (Fachrecht in der Abteilung der Anlage) für Messwerte
	// (import_values, asset_overview). Der KI-Zugang (MCP) setzt es; nil = wie bisher.
	assetRead func(perm string, ids []string) map[string]bool
	web       bool // Person hat „Im Internet nach einer Vorlage suchen“ angehakt (nur mit conn)
	// Ansichtsrecht für Projekte (limitProjects): Ohne Aufruf sieht der Copilot
	// keine Projekte (sicherer Ausgangszustand).
	projAll bool            // Recht überall: nichts zu filtern
	projIDs []string        // sonst: die sichtbaren Projekte
	projSet map[string]bool // dieselben als Menge
	// Sicht auf das Lager (limitStock): Ohne Aufruf gibt es keine Ersatzteile.
	stock stockScope
}

// limitStock: vom Lager zeigt der Copilot nur, was die Person auf den Seiten sieht (stock_scope.go) –
// Teile anderer Abteilungen gibt es nicht, fremde Lagerorte stehen neutral da. Fehler: kein Lager.
func (d *copilotData) limitStock(r *http.Request) {
	d.stock = d.h.storageSight(r)
}

// limitProjects: legt fest, welche Projekte der Copilot der Person zeigt –
// die, die sie mit Ansichtsrecht oder als Beteiligte sehen darf (viewIDs). Bei
// einem Fehler bleibt die Liste leer.
func (d *copilotData) limitProjects(r *http.Request) {
	all, visible, _, err := d.h.viewIDs(r, "project")
	d.projAll, d.projIDs, d.projSet = all, nil, map[string]bool{}
	if all {
		return
	}
	if err != nil {
		componentLog("copilot").Error().Err(err).Msg("sichtbare projekte laden")
		return
	}
	d.projIDs = visible
	for _, id := range visible {
		d.projSet[id] = true
	}
}

// projectVisible: darf der Copilot dieses Projekt zeigen?
func (d *copilotData) projectVisible(id string) bool {
	return d.projAll || d.projSet[id]
}

func (d *copilotData) allowed(k copilotKind) bool { return k.Perm == "" || d.can(k.Perm) }

// where: Grundbedingungen (Archiv, Abteilungs-Sicht, bei Projekten das
// Ansichtsrecht) ab Platzhalter n.
func (d *copilotData) where(k copilotKind, n int) (string, []any) {
	w := " WHERE TRUE"
	if k.Archived {
		w += " AND r.archived_at IS NULL"
	}
	s, args := sightSQL(d.scope, k.ScopeRef, "r", n)
	w += s
	if k.Key == "project" && !d.projAll {
		ids := d.projIDs
		if ids == nil {
			ids = []string{}
		}
		args = append(args, ids)
		w += fmt.Sprintf(" AND r.id::text = ANY($%d)", n+len(args))
	}
	return w, args
}

func jsonOut(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	s := string(b)
	if len(s) > 24000 { // genug fuer die Antwort, ohne das Kontextfenster zu fluten
		s = s[:24000] + `…(gekürzt)`
	}
	return s, nil
}

// assetSubtreeIDs: Anlagen, deren Name passt, samt allen Unteranlagen.
func (d *copilotData) assetSubtreeIDs(ctx context.Context, name string) []string {
	rows, err := d.h.db.Query(ctx, `
		WITH RECURSIVE sub AS (
			SELECT id FROM infrastructure WHERE name ILIKE $1 AND hidden_at IS NULL
			UNION SELECT i.id FROM infrastructure i JOIN sub ON i.parent_id = sub.id
		) SELECT id::text FROM sub LIMIT 500`, "%"+strings.TrimSpace(name)+"%")
	if err != nil {
		return nil
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	return ids
}

const assetPathSQL = `(WITH RECURSIVE up AS (
	SELECT a.id, a.parent_id, a.name::text AS path FROM infrastructure a WHERE a.id = %s
	UNION ALL SELECT p.id, p.parent_id, p.name || ' › ' || up.path FROM infrastructure p JOIN up ON p.id = up.parent_id
) SELECT path FROM up WHERE parent_id IS NULL LIMIT 1)`

func assetPathExpr(col string) string { return fmt.Sprintf(assetPathSQL, col) }

// ── Werkzeuge ────────────────────────────────────────────────

func copilotTools() []faults.CopilotTool {
	kinds := []any{"fault", "ticket", "task", "maintenance", "project", "asset", "part"}
	work := []any{"fault", "ticket", "task", "maintenance", "project"}
	return []faults.CopilotTool{
		{Name: "search", Description: "Volltextsuche im PDH über Störungen (fault), Tickets, Aufgaben (task), Wartungsaufträge (maintenance), Projekte, Anlagen (asset) und Ersatzteile (part). Sucht in Titel, Beschreibung, Lösung und Ursache. Alle Wörter müssen vorkommen. Für ähnliche frühere Fälle, Lösungen und Fundstellen.",
			Properties: map[string]any{
				"query": map[string]any{"type": "string", "description": "Suchbegriffe, z. B. 'Hydraulik Presse 3'"},
				"types": map[string]any{"type": "array", "items": map[string]any{"type": "string", "enum": kinds}, "description": "Nur diese Arten; leer = alle"},
				"limit": map[string]any{"type": "integer", "description": "höchstens so viele Treffer je Art (Standard 10, max. 30)"},
			}, Required: []string{"query"}},
		{Name: "get_record", Description: "Details eines Datensatzes: Beschreibung, Status, Priorität, Anlage mit Pfad, Beteiligte, Termine, Lösung/Ursache und die letzten Maßnahmen bzw. bei Ersatzteilen Bestand je Lagerplatz und Reservierungen, bei Anlagen Stammdaten.",
			Properties: map[string]any{
				"type": map[string]any{"type": "string", "enum": kinds},
				"id":   map[string]any{"type": "string", "description": "ID (UUID) aus einem anderen Werkzeug"},
			}, Required: []string{"type", "id"}},
		{Name: "list_records", Description: "Liste von Vorgängen mit Filtern – z. B. offene Störungen einer Anlage, überfällige Aufgaben, meine Tickets, was in den letzten 30 Tagen angelegt wurde.",
			Properties: map[string]any{
				"type":       map[string]any{"type": "string", "enum": work},
				"status":     map[string]any{"type": "string", "enum": []any{"open", "closed", "all"}, "description": "Standard open"},
				"asset":      map[string]any{"type": "string", "description": "Name (oder Teil davon) einer Anlage – Unteranlagen zählen mit"},
				"since_days": map[string]any{"type": "integer", "description": "nur in den letzten N Tagen angelegt"},
				"mine":       map[string]any{"type": "boolean", "description": "nur, wo die fragende Person zugewiesen oder verantwortlich ist"},
				"overdue":    map[string]any{"type": "boolean", "description": "nur überfällige (Fälligkeit überschritten, nicht erledigt; wartende zählen nicht, unterbrochene Wartungen schon)"},
				"limit":      map[string]any{"type": "integer", "description": "Standard 20, max. 50"},
			}, Required: []string{"type"}},
		{Name: "asset_overview", Description: "Überblick über eine Anlage: Pfad, Stammdaten, Unteranlagen, offene Störungen/Tickets/Wartungen, letzte gelöste Störungen mit Lösung, anstehende Wartungen, aktuelle Messwerte aus dem Import und eingebaute Ersatzteile.",
			Properties: map[string]any{"asset": map[string]any{"type": "string", "description": "Name, Teil des Namens oder ID der Anlage"}}, Required: []string{"asset"}},
		{Name: "part_stock", Description: "Ersatzteile mit Bestand: frei, reserviert, Mindestbestand, Lagerplätze, Hersteller-Teilenummer. Für Fragen wie 'Haben wir noch …?' oder 'Wo liegt …?'.",
			Properties: map[string]any{
				"query":     map[string]any{"type": "string", "description": "Name, Teilenummer oder Hersteller-Teilenummer; leer mit below_min = alle unter Mindestbestand"},
				"below_min": map[string]any{"type": "boolean", "description": "nur Teile unter Mindestbestand"},
			}},
		{Name: "statistics", Description: "Zahlen: Anzahl Vorgänge je Anlage, Status, Monat oder Schweregrad/Priorität im Zeitraum, dazu bei Störungen die mittlere Dauer bis zur Lösung.",
			Properties: map[string]any{
				"type":       map[string]any{"type": "string", "enum": []any{"fault", "ticket", "task", "maintenance"}},
				"group_by":   map[string]any{"type": "string", "enum": []any{"asset", "status", "month", "priority"}},
				"since_days": map[string]any{"type": "integer", "description": "Zeitraum in Tagen, Standard 90"},
				"asset":      map[string]any{"type": "string", "description": "optional: nur diese Anlage (mit Unteranlagen)"},
			}, Required: []string{"type", "group_by"}},
		{Name: "import_values", Description: "Aktuelle Messwerte und Zählerstände aus den Import-Verbindungen (z. B. Temperatur, Stückzahl, Störcode einer Maschine) mit Zeitpunkt.",
			Properties: map[string]any{"query": map[string]any{"type": "string", "description": "Bezeichnung des Werts oder Name der Anlage; leer = alle"}}},
		{Name: "due_maintenance", Description: "Wartungsaufträge, die in den nächsten N Tagen fällig oder bereits überfällig sind.",
			Properties: map[string]any{"days": map[string]any{"type": "integer", "description": "Standard 14"}, "asset": map[string]any{"type": "string"}}},
	}
}

func (d *copilotData) exec(ctx context.Context, name string, raw json.RawMessage) (string, error) {
	var in map[string]any
	_ = json.Unmarshal(raw, &in)
	str := func(k string) string { s, _ := in[k].(string); return strings.TrimSpace(s) }
	num := func(k string, def, lo, hi int) int {
		if f, ok := in[k].(float64); ok {
			n := int(f)
			if n < lo {
				return lo
			}
			if n > hi {
				return hi
			}
			return n
		}
		return def
	}
	flag := func(k string) bool { b, _ := in[k].(bool); return b }
	if d.energy != nil { // Seite „Messstellen“: nur ihre eigenen Werkzeuge
		if out, known, err := d.energy.exec(ctx, d, name, in); known {
			return out, err
		}
		return "", fmt.Errorf("unbekanntes Werkzeug %s", name)
	}
	if d.esppdh != nil { // Seite „Eigene Vorlagen“: ebenso
		if out, known, err := d.esppdh.exec(ctx, d, name, in); known {
			return out, err
		}
		return "", fmt.Errorf("unbekanntes Werkzeug %s", name)
	}
	switch name {
	case "search":
		var types []string
		if arr, ok := in["types"].([]any); ok {
			for _, t := range arr {
				if s, ok := t.(string); ok {
					types = append(types, s)
				}
			}
		}
		return d.search(ctx, str("query"), types, num("limit", 10, 1, 30))
	case "get_record":
		return d.getRecord(ctx, str("type"), str("id"))
	case "list_records":
		return d.listRecords(ctx, str("type"), firstNonEmpty(str("status"), "open"), str("asset"), num("since_days", 0, 0, 3650), flag("mine"), flag("overdue"), num("limit", 20, 1, 50))
	case "asset_overview":
		return d.assetOverview(ctx, str("asset"))
	case "part_stock":
		return d.partStock(ctx, str("query"), flag("below_min"))
	case "statistics":
		return d.statistics(ctx, str("type"), str("group_by"), num("since_days", 90, 1, 3650), str("asset"))
	case "import_values":
		return d.importValues(ctx, str("query"))
	case "due_maintenance":
		return d.dueMaintenance(ctx, num("days", 14, 0, 365), str("asset"))
	}
	if d.conn != nil {
		if out, known, err := d.conn.exec(ctx, d, name, in); known {
			return out, err
		}
	}
	return "", fmt.Errorf("unbekanntes Werkzeug %s", name)
}

func words(q string) []string {
	var out []string
	for _, w := range strings.Fields(q) {
		if w = strings.Trim(w, `"'.,;:!?()`); len([]rune(w)) >= 2 {
			out = append(out, w)
		}
		if len(out) == 8 {
			break
		}
	}
	return out
}

// likeAll: "<expr> ILIKE $n AND <expr> ILIKE $n+1 …" fuer jedes Wort.
func likeAll(expr string, ws []string, n int) (string, []any) {
	var parts []string
	var args []any
	for i, w := range ws {
		parts = append(parts, fmt.Sprintf("%s ILIKE $%d", expr, n+i+1))
		args = append(args, "%"+w+"%")
	}
	return strings.Join(parts, " AND "), args
}

func (d *copilotData) search(ctx context.Context, q string, types []string, limit int) (string, error) {
	ws := words(q)
	if len(ws) == 0 {
		return "", errors.New("Bitte Suchbegriffe angeben")
	}
	want := func(t string) bool {
		if len(types) == 0 {
			return true
		}
		for _, x := range types {
			if x == t {
				return true
			}
		}
		return false
	}
	type hit struct {
		Type, ID, Title, Status, Asset, Date, Snippet, URL string
	}
	var hits []hit
	for _, k := range copilotKinds {
		if !want(k.Key) || !d.allowed(k) {
			continue
		}
		text := "coalesce(r." + k.TitleCol + ",'') || ' ' || coalesce(r.description,'')"
		if k.Key == "fault" || k.Key == "ticket" || k.Key == "task" {
			text += " || ' ' || coalesce(r.resolution,'') || ' ' || coalesce(r.root_cause,'')"
		}
		if k.Key == "fault" {
			// symptoms ist jsonb (Liste von Texten), kein Array – array_to_string scheiterte.
			text += " || ' ' || coalesce((SELECT string_agg(x, ' ') FROM jsonb_array_elements_text(CASE WHEN jsonb_typeof(r.symptoms) = 'array' THEN r.symptoms ELSE '[]'::jsonb END) x),'')"
		}
		if k.Key == "maintenance" {
			text += " || ' ' || coalesce(r.notes,'')"
		}
		text = "(" + text + " || ' ' || coalesce(i.name,''))"
		cond, args := likeAll(text, ws, 0)
		w, wargs := d.where(k, len(args))
		args = append(args, wargs...)
		snippet := "coalesce(r.description,'')"
		if k.Key == "fault" || k.Key == "ticket" || k.Key == "task" {
			snippet = "coalesce(NULLIF(r.resolution,''), r.description, '')"
		}
		rows, err := d.h.db.Query(ctx, fmt.Sprintf(`SELECT r.id::text, r.%s, r.status::text, coalesce(i.name,''), to_char(r.created_at,'DD.MM.YYYY'), left(%s, 240)
			FROM %s r LEFT JOIN infrastructure i ON i.id = r.infrastructure_id %s AND %s ORDER BY r.created_at DESC LIMIT %d`,
			k.TitleCol, snippet, k.Table, w, cond, limit), args...)
		if err != nil {
			return "", err
		}
		for rows.Next() {
			var x hit
			if rows.Scan(&x.ID, &x.Title, &x.Status, &x.Asset, &x.Date, &x.Snippet) == nil {
				x.Type, x.URL = k.Key, k.URL+x.ID
				x.Status = statusLabel(x.Status)
				hits = append(hits, x)
			}
		}
		rows.Close()
	}
	if want("asset") {
		cond, args := likeAll("(name || ' ' || coalesce(description,'') || ' ' || coalesce(manufacturer,'') || ' ' || coalesce(model,'') || ' ' || coalesce(serial_no,''))", ws, 0)
		rows, err := d.h.db.Query(ctx, fmt.Sprintf(`SELECT id::text, name, coalesce(type::text,''), %s FROM infrastructure WHERE hidden_at IS NULL AND %s ORDER BY name LIMIT %d`, assetPathExpr("infrastructure.id"), cond, limit), args...)
		if err == nil {
			cs := d.h.constructionSightForUID(ctx, d.userID)
			for rows.Next() {
				var x hit
				var typ string
				if rows.Scan(&x.ID, &x.Title, &typ, &x.Asset) == nil {
					x.Type, x.Status, x.URL = "asset", typ, "/infrastructure/"+x.ID
					if cs.Locked(x.ID) { // Anlage im Bau: nur der oberste Knoten, gekennzeichnet
						if cs.Broken || cs.Root[x.ID] != x.ID {
							continue
						}
						x.Status = "im Bau"
					}
					hits = append(hits, x)
				}
			}
			rows.Close()
		}
	}
	if want("part") && d.can("inventory.view") {
		cond, args := likeAll("(name || ' ' || part_number || ' ' || coalesce(manufacturer_part,'') || ' ' || coalesce(description,'') || ' ' || coalesce(category,''))", ws, 0)
		args = append(args, d.stock.Arg())
		rows, err := d.h.db.Query(ctx, fmt.Sprintf(`WITH `+stockPartDeptCTE+` SELECT id::text, part_number || ' ' || name, stock_qty::text || ' ' || unit FROM spare_parts WHERE active AND hidden_at IS NULL AND %s AND %s ORDER BY name LIMIT %d`,
			cond, stockPartVisibleSQL("", len(args)), limit), args...)
		if err == nil {
			for rows.Next() {
				var x hit
				if rows.Scan(&x.ID, &x.Title, &x.Status) == nil {
					x.Type, x.URL, x.Status = "part", "/inventory/"+x.ID, "Bestand "+x.Status
					hits = append(hits, x)
				}
			}
			rows.Close()
		}
	}
	return jsonOut(map[string]any{"treffer": len(hits), "ergebnisse": hits})
}

func (d *copilotData) getRecord(ctx context.Context, typ, id string) (string, error) {
	if !uuidInPathRe.MatchString(id) {
		return "", errors.New("ungültige ID")
	}
	switch typ {
	case "asset":
		if d.h.constructionSightForUID(ctx, d.userID).Locked(constructionUUID(id)) {
			return "", errors.New(msgConstructionLocked)
		}
		var name, kind, desc, loc, serial, man, model, path string
		err := d.h.db.QueryRow(ctx, `SELECT name, coalesce(type::text,''), coalesce(description,''), coalesce(location,''), coalesce(serial_no,''), coalesce(manufacturer,''), coalesce(model,''), `+assetPathExpr("$1::uuid")+`
			FROM infrastructure WHERE id = $1::uuid`, id).Scan(&name, &kind, &desc, &loc, &serial, &man, &model, &path)
		if err != nil {
			return "", errors.New("Anlage nicht gefunden")
		}
		return jsonOut(map[string]any{"name": name, "pfad": path, "typ": kind, "beschreibung": desc, "standort": loc, "seriennummer": serial, "hersteller": man, "modell": model, "url": "/infrastructure/" + id})
	case "part":
		if !d.can("inventory.view") {
			return "", errors.New("keine Berechtigung für Ersatzteile")
		}
		return d.partStock(ctx, id, false)
	}
	k, ok := copilotKindByKey(typ)
	if !ok || !d.allowed(k) {
		return "", errors.New("keine Berechtigung oder unbekannte Art")
	}
	if !d.h.recordInScope(ctx, d.scope, k.ScopeRef, id) {
		return "", errors.New("dieser Vorgang ist für die fragende Person nicht sichtbar")
	}
	if k.Key == "project" && !d.projectVisible(id) {
		return "", errors.New("dieser Vorgang ist für die fragende Person nicht sichtbar")
	}
	extra := ", '' , ''"
	if k.Key == "fault" || k.Key == "ticket" || k.Key == "task" {
		extra = ", coalesce(r.resolution,''), coalesce(r.root_cause,'')"
	}
	prio := "''"
	if k.PrioCol != "" {
		prio = "coalesce(r." + k.PrioCol + "::text,'')"
	}
	due := "''"
	if k.Key != "project" {
		due = "coalesce(to_char(r.due_date,'DD.MM.YYYY'),'')"
	}
	var title, desc, status, pr, asset, created, assigned, responsible, creator, dueS, res, cause string
	q := fmt.Sprintf(`SELECT r.%s, coalesce(r.description,''), r.status::text, %s, coalesce(%s,''), to_char(r.created_at,'DD.MM.YYYY HH24:MI'),
		coalesce((SELECT first_name||' '||last_name FROM users WHERE id = r.assigned_to),''),
		coalesce((SELECT first_name||' '||last_name FROM users WHERE id = r.responsible_to),''),
		coalesce((SELECT first_name||' '||last_name FROM users WHERE id = r.created_by),''), %s %s
		FROM %s r WHERE r.id = $1::uuid`, k.TitleCol, prio, assetPathExpr("r.infrastructure_id"), due, extra, k.Table)
	if assignees.Supported(k.Key) { // alle Zuständigen, erste Person zuerst
		q = strings.Replace(q, "(SELECT first_name||' '||last_name FROM users WHERE id = r.assigned_to)",
			"(SELECT string_agg(u.first_name||' '||u.last_name, ', ' ORDER BY ra.position) FROM record_assignees ra JOIN users u ON u.id = ra.user_id WHERE ra.ref_type = '"+assignees.Ref(k.Key)+"' AND ra.ref_id = r.id)", 1)
	}
	if err := d.h.db.QueryRow(ctx, q, id).Scan(&title, &desc, &status, &pr, &asset, &created, &assigned, &responsible, &creator, &dueS, &res, &cause); err != nil {
		return "", fmt.Errorf("nicht gefunden: %w", err)
	}
	out := map[string]any{"art": k.Label, "titel": title, "beschreibung": desc, "status": statusLabel(status), "prioritaet": pr, "anlage": asset,
		"angelegt": created + " von " + creator, "zugewiesen": assigned, "verantwortlich": responsible, "faellig": dueS, "url": k.URL + id}
	if res != "" {
		out["loesung"] = res
	}
	if cause != "" {
		out["ursache"] = cause
	}
	// Störung ↔ Ticket: aus einer Störung erstelltes Ticket ist derselbe Vorgang
	var link string
	switch k.Key {
	case "fault":
		_ = d.h.db.QueryRow(ctx, `SELECT coalesce(linked_ticket_id::text,'') FROM faults WHERE id = $1::uuid`, id).Scan(&link)
		if link != "" {
			out["gleicher_vorgang"] = "Ticket /tickets/" + link
		}
	case "ticket":
		_ = d.h.db.QueryRow(ctx, `SELECT coalesce(linked_fault_id::text,'') FROM tickets WHERE id = $1::uuid`, id).Scan(&link)
		if link != "" {
			out["gleicher_vorgang"] = "Störung /faults/" + link
		}
	}
	if k.ActionsTable != "" {
		rows, err := d.h.db.Query(ctx, fmt.Sprintf(`SELECT to_char(a.created_at,'DD.MM.YYYY HH24:MI'), coalesce(u.first_name||' '||u.last_name,''), a.description
			FROM %s a LEFT JOIN users u ON u.id = a.created_by WHERE a.%s = $1::uuid ORDER BY a.created_at DESC LIMIT 15`, k.ActionsTable, k.ActionsFK), id)
		if err == nil {
			var acts []string
			for rows.Next() {
				var at, who, txt string
				if rows.Scan(&at, &who, &txt) == nil {
					acts = append(acts, at+" "+who+": "+txt)
				}
			}
			rows.Close()
			out["massnahmen"] = acts
		}
	}
	if k.Key != "project" && d.can("inventory.view") {
		rows, err := d.h.db.Query(ctx, `WITH `+stockPartDeptCTE+` SELECT p.part_number||' '||p.name, r.qty::text FROM spare_part_reservations r JOIN spare_parts p ON p.id = r.part_id
			WHERE r.kind = $1 AND r.ref_id = $2::uuid AND `+stockPartVisibleSQL("p", 3), k.ScopeRef, id, d.stock.Arg())
		if err == nil {
			var parts []string
			for rows.Next() {
				var n, q string
				if rows.Scan(&n, &q) == nil {
					parts = append(parts, q+" × "+n)
				}
			}
			rows.Close()
			if len(parts) > 0 {
				out["reservierte_teile"] = parts
			}
		}
	}
	return jsonOut(out)
}

// copilotPrioExpr: Spalte von Schweregrad/Priorität der Art (Alias r); ohne Spalte leer.
func copilotPrioExpr(k copilotKind) string {
	if k.PrioCol == "" {
		return "''"
	}
	return "r." + k.PrioCol
}

func (d *copilotData) listRecords(ctx context.Context, typ, status, asset string, sinceDays int, mine, overdue bool, limit int) (string, error) {
	k, ok := copilotKindByKey(typ)
	if !ok || !d.allowed(k) {
		return "", errors.New("keine Berechtigung oder unbekannte Art")
	}
	w, args := d.where(k, 0)
	switch status {
	case "open":
		w += " AND " + copilotOpenCond
	case "closed":
		w += " AND NOT " + copilotOpenCond
	}
	if asset != "" {
		ids := d.assetSubtreeIDs(ctx, asset)
		if len(ids) == 0 {
			return jsonOut(map[string]any{"hinweis": "keine Anlage mit diesem Namen gefunden", "ergebnisse": []any{}})
		}
		args = append(args, ids)
		w += fmt.Sprintf(" AND r.infrastructure_id::text = ANY($%d)", len(args))
	}
	if sinceDays > 0 {
		args = append(args, time.Now().AddDate(0, 0, -sinceDays))
		w += fmt.Sprintf(" AND r.created_at >= $%d", len(args))
	}
	if mine {
		args = append(args, d.userID)
		n := len(args)
		cond := fmt.Sprintf("r.responsible_to = $%d::uuid", n)
		if k.Key == "task" {
			cond += fmt.Sprintf(" OR EXISTS (SELECT 1 FROM task_assignees ta WHERE ta.task_id = r.id AND ta.user_id = $%d::uuid)", n)
		} else {
			cond += fmt.Sprintf(" OR r.assigned_to = $%d::uuid", n)
			if assignees.Supported(k.Key) {
				cond += " OR " + assignees.Cond(k.Key, "r", fmt.Sprintf("$%d::uuid", n))
			}
		}
		w += " AND (" + cond + ")"
	}
	dueCol := "r.due_date"
	if k.Key == "project" {
		dueCol = "r.end_date"
	}
	if overdue {
		w += " AND " + dueCol + " < CURRENT_DATE AND " + sqlDueCounts(k.Key, "r") + " AND " + copilotOpenCond
	}
	prio := "''"
	if k.PrioCol != "" {
		prio = "coalesce(r." + k.PrioCol + "::text,'')"
	}
	// Offene (status „open“ oder überfällig): Dringlichkeit (internal/core/urgency); sonst neueste zuerst
	order := "r.created_at DESC"
	if status == "open" || overdue {
		order = urgency.OrderBy(prio, dueCol, "r.created_at", "r.id")
	}
	var total int
	_ = d.h.db.QueryRow(ctx, fmt.Sprintf(`SELECT COUNT(*) FROM %s r %s`, k.Table, w), args...).Scan(&total)
	waitCol := "''"
	if waitKinds[k.Key] { // Wartende: Wiedervorlage mitnennen
		waitCol = "CASE WHEN r.status::text = 'pending' THEN coalesce(to_char(r.wait_until,'DD.MM.YYYY'),'ohne Termin') ELSE '' END"
	}
	rows, err := d.h.db.Query(ctx, fmt.Sprintf(`SELECT r.id::text, r.%s, r.status::text, %s, coalesce(i.name,''), to_char(r.created_at,'DD.MM.YYYY'), coalesce(to_char(%s,'DD.MM.YYYY'),''), `+waitCol+`
		FROM %s r LEFT JOIN infrastructure i ON i.id = r.infrastructure_id %s ORDER BY %s LIMIT %d`,
		k.TitleCol, prio, dueCol, k.Table, strings.Replace(w, " WHERE ", " WHERE ", 1), order, limit), args...)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	type item struct {
		ID, Titel, Status, Prioritaet, Anlage, Angelegt, Faellig, URL string
		Wiedervorlage                                                 string `json:",omitempty"`
	}
	var list []item
	for rows.Next() {
		var x item
		if rows.Scan(&x.ID, &x.Titel, &x.Status, &x.Prioritaet, &x.Anlage, &x.Angelegt, &x.Faellig, &x.Wiedervorlage) == nil {
			x.Status, x.URL = statusLabel(x.Status), k.URL+x.ID
			list = append(list, x)
		}
	}
	return jsonOut(map[string]any{"art": k.Label, "gesamt": total, "gezeigt": len(list), "ergebnisse": list})
}

// findAsset: beste Anlage zu Name/ID.
func (d *copilotData) findAsset(ctx context.Context, q string) (id, name string, err error) {
	if uuidInPathRe.MatchString(q) {
		err = d.h.db.QueryRow(ctx, `SELECT id::text, name FROM infrastructure WHERE id::text = $1`, q).Scan(&id, &name)
		return
	}
	cs := d.h.constructionSightForUID(ctx, d.userID)
	if cs.Broken {
		return "", "", errors.New(msgConstructionLocked)
	}
	err = d.h.db.QueryRow(ctx, `SELECT id::text, name FROM infrastructure WHERE hidden_at IS NULL AND name ILIKE $1 AND id <> ALL($3::uuid[])
		ORDER BY (lower(name) = lower($2)) DESC, length(name) LIMIT 1`, "%"+q+"%", q, cs.blockedIDs()).Scan(&id, &name)
	if err != nil {
		err = errors.New("keine Anlage mit diesem Namen gefunden")
	}
	return
}

func (d *copilotData) assetOverview(ctx context.Context, q string) (string, error) {
	id, _, err := d.findAsset(ctx, strings.TrimSpace(q))
	if err != nil {
		return "", err
	}
	base, err := d.getRecord(ctx, "asset", id)
	if err != nil {
		return "", err
	}
	out := map[string]any{}
	_ = json.Unmarshal([]byte(base), &out)
	cs := d.h.constructionSightForUID(ctx, d.userID)
	rows, err := d.h.db.Query(ctx, `SELECT id::text, name FROM infrastructure WHERE parent_id = $1::uuid AND hidden_at IS NULL ORDER BY name LIMIT 40`, id)
	if err == nil {
		var ch []string
		for rows.Next() {
			var cid, n string
			if rows.Scan(&cid, &n) == nil {
				if cs.Locked(cid) {
					if cs.Broken || cs.Root[cid] != cid {
						continue
					}
					n += " (im Bau)"
				}
				ch = append(ch, n)
			}
		}
		rows.Close()
		out["unteranlagen"] = ch
	}
	var sub []string
	for _, x := range d.assetSubtreeByID(ctx, id) {
		if !cs.Locked(x) { // eingebaute Teile und Messwerte gesperrter Unteranlagen nicht zeigen
			sub = append(sub, x)
		}
	}
	for _, kk := range []string{"fault", "ticket", "maintenance"} {
		k, _ := copilotKindByKey(kk)
		if !d.allowed(k) {
			continue
		}
		w, args := d.where(k, 1)
		args = append([]any{sub}, args...)
		rows, err := d.h.db.Query(ctx, fmt.Sprintf(`SELECT r.id::text, r.%s, r.status::text, to_char(r.created_at,'DD.MM.YYYY') FROM %s r %s AND r.infrastructure_id::text = ANY($1) AND %s ORDER BY %s LIMIT 15`,
			k.TitleCol, k.Table, w, copilotOpenCond, urgency.OrderBy(copilotPrioExpr(k), "r.due_date", "r.created_at", "r.id")), args...)
		if err == nil {
			var open []string
			for rows.Next() {
				var rid, t, s, dt string
				if rows.Scan(&rid, &t, &s, &dt) == nil {
					open = append(open, fmt.Sprintf("%s (%s, seit %s) %s%s", t, statusLabel(s), dt, k.URL, rid))
				}
			}
			rows.Close()
			out["offen_"+kk] = open
		}
	}
	if k, _ := copilotKindByKey("fault"); d.allowed(k) {
		w, args := d.where(k, 1)
		args = append([]any{sub}, args...)
		rows, err := d.h.db.Query(ctx, `SELECT r.title, coalesce(r.resolution,''), coalesce(r.root_cause,''), coalesce(to_char(r.resolved_at,'DD.MM.YYYY'),'') FROM faults r `+w+
			` AND r.infrastructure_id::text = ANY($1) AND NOT `+copilotOpenCond+` ORDER BY r.resolved_at DESC NULLS LAST LIMIT 10`, args...)
		if err == nil {
			var done []string
			for rows.Next() {
				var t, res, cause, dt string
				if rows.Scan(&t, &res, &cause, &dt) == nil {
					done = append(done, fmt.Sprintf("%s: %s – Lösung: %s; Ursache: %s", dt, t, firstNonEmpty(res, "–"), firstNonEmpty(cause, "–")))
				}
			}
			rows.Close()
			out["letzte_geloeste_stoerungen"] = done
		}
	}
	if !d.can("import.read") {
		// Messwerte nur mit dem Leserecht für Importe
	} else if vals, err := d.importValuesFor(ctx, "", sub); err == nil && len(vals) > 0 {
		out["messwerte"] = vals
	}
	if d.can("inventory.view") {
		rows, err := d.h.db.Query(ctx, `WITH `+stockPartDeptCTE+` SELECT part_number||' '||name||' (Bestand '||stock_qty::text||' '||unit||')' FROM spare_parts
			WHERE active AND hidden_at IS NULL AND infrastructure_id::text = ANY($1) AND `+stockPartVisibleSQL("", 2)+` ORDER BY name LIMIT 30`, sub, d.stock.Arg())
		if err == nil {
			var parts []string
			for rows.Next() {
				var s string
				if rows.Scan(&s) == nil {
					parts = append(parts, s)
				}
			}
			rows.Close()
			out["eingebaute_ersatzteile"] = parts
		}
	}
	return jsonOut(out)
}

func (d *copilotData) assetSubtreeByID(ctx context.Context, id string) []string {
	rows, err := d.h.db.Query(ctx, `WITH RECURSIVE sub AS (SELECT id FROM infrastructure WHERE id = $1::uuid UNION SELECT i.id FROM infrastructure i JOIN sub ON i.parent_id = sub.id) SELECT id::text FROM sub LIMIT 500`, id)
	if err != nil {
		return []string{id}
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var s string
		if rows.Scan(&s) == nil {
			ids = append(ids, s)
		}
	}
	return ids
}

func (d *copilotData) partStock(ctx context.Context, q string, belowMin bool) (string, error) {
	if !d.can("inventory.view") {
		return "", errors.New("keine Berechtigung für Ersatzteile")
	}
	where := "p.active AND p.hidden_at IS NULL"
	var args []any
	if uuidInPathRe.MatchString(q) {
		args = append(args, q)
		where += " AND p.id::text = $1"
	} else if ws := words(q); len(ws) > 0 {
		cond, a := likeAll("(p.name || ' ' || p.part_number || ' ' || coalesce(p.manufacturer_part,'') || ' ' || coalesce(p.manufacturer,'') || ' ' || coalesce(p.category,''))", ws, 0)
		where += " AND " + cond
		args = append(args, a...)
	} else if !belowMin {
		return "", errors.New("Bitte einen Suchbegriff angeben")
	}
	if belowMin {
		where += " AND p.min_qty > 0 AND p.stock_qty < p.min_qty"
	}
	args = append(args, d.stock.Arg())
	where += " AND " + stockPartVisibleSQL("p", len(args))
	_, paths, foreign := d.h.stockVisiblePaths(ctx, d.stock)
	rows, err := d.h.db.Query(ctx, `WITH `+stockPartDeptCTE+` SELECT p.id::text, p.part_number, p.name, coalesce(p.manufacturer_part,''), coalesce(p.category,''), p.unit, p.stock_qty::float8, p.min_qty::float8,
		coalesce((SELECT SUM(r.qty) FROM spare_part_reservations r WHERE r.part_id = p.id),0)::float8
		FROM spare_parts p WHERE `+where+` ORDER BY p.name LIMIT 25`, args...)
	if err != nil {
		return "", err
	}
	type part struct {
		ID, Teilenummer, Name, HerstellerNr, Kategorie, Einheit string
		Frei, Mindestbestand, Reserviert                        float64
		Lagerplaetze                                            []string
		URL                                                     string
	}
	var list []part
	for rows.Next() {
		var p part
		if rows.Scan(&p.ID, &p.Teilenummer, &p.Name, &p.HerstellerNr, &p.Kategorie, &p.Einheit, &p.Frei, &p.Mindestbestand, &p.Reserviert) == nil {
			p.URL = "/inventory/" + p.ID
			list = append(list, p)
		}
	}
	rows.Close()
	for i := range list {
		srows, err := d.h.db.Query(ctx, `SELECT storage_node_id::text, qty::float8 FROM spare_part_stock WHERE part_id = $1::uuid AND qty <> 0 ORDER BY qty DESC LIMIT 10`, list[i].ID)
		if err != nil {
			continue
		}
		for srows.Next() {
			var nid string
			var qty float64
			if srows.Scan(&nid, &qty) == nil {
				list[i].Lagerplaetze = append(list[i].Lagerplaetze, fmt.Sprintf("%s: %s", firstNonEmpty(stockNodePath("", nid, paths, foreign), "?"), formatQty(qty)))
			}
		}
		srows.Close()
	}
	return jsonOut(map[string]any{"hinweis": "Frei = verfügbarer Bestand; Reserviert ist bereits abgebucht und für Vorgänge vorgesehen", "teile": list})
}

func (d *copilotData) statistics(ctx context.Context, typ, groupBy string, sinceDays int, asset string) (string, error) {
	k, ok := copilotKindByKey(typ)
	if !ok || !d.allowed(k) || k.Key == "project" {
		return "", errors.New("keine Berechtigung oder unbekannte Art")
	}
	w, args := d.where(k, 0)
	args = append(args, time.Now().AddDate(0, 0, -sinceDays))
	w += fmt.Sprintf(" AND r.created_at >= $%d", len(args))
	if asset != "" {
		ids := d.assetSubtreeIDs(ctx, asset)
		args = append(args, ids)
		w += fmt.Sprintf(" AND r.infrastructure_id::text = ANY($%d)", len(args))
	}
	var group string
	switch groupBy {
	case "asset":
		group = "coalesce(i.name, 'ohne Anlage')"
	case "status":
		group = "r.status::text"
	case "month":
		group = "to_char(r.created_at, 'YYYY-MM')"
	case "priority":
		if k.PrioCol == "" {
			return "", errors.New("keine Priorität bei dieser Art")
		}
		group = "coalesce(r." + k.PrioCol + "::text,'–')"
	default:
		return "", errors.New("group_by: asset, status, month oder priority")
	}
	dur := "NULL::float8"
	if k.Key == "fault" {
		dur = "AVG(EXTRACT(EPOCH FROM (r.resolved_at - r.detected_at)) / 3600) FILTER (WHERE r.resolved_at IS NOT NULL)"
	}
	rows, err := d.h.db.Query(ctx, fmt.Sprintf(`SELECT %s AS g, COUNT(*), %s FROM %s r LEFT JOIN infrastructure i ON i.id = r.infrastructure_id %s GROUP BY g ORDER BY COUNT(*) DESC LIMIT 40`,
		group, dur, k.Table, w), args...)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	type row struct {
		Gruppe           string
		Anzahl           int
		MittlereDauerStd *float64 `json:",omitempty"`
	}
	var list []row
	for rows.Next() {
		var x row
		if rows.Scan(&x.Gruppe, &x.Anzahl, &x.MittlereDauerStd) == nil {
			if groupBy == "status" {
				x.Gruppe = statusLabel(x.Gruppe)
			}
			list = append(list, x)
		}
	}
	return jsonOut(map[string]any{"art": k.Label, "zeitraum_tage": sinceDays, "gruppiert_nach": groupBy, "werte": list})
}

type importValueRow struct {
	Bezeichnung, Anlage, Wert, Zeitpunkt, Verbindung string
	infraID                                          string // nur zum Filtern, nicht in der Ausgabe
}

func (d *copilotData) importValuesFor(ctx context.Context, q string, assetIDs []string) ([]importValueRow, error) {
	where := "TRUE"
	var args []any
	if ws := words(q); len(ws) > 0 {
		cond, a := likeAll("(m.name || ' ' || coalesce(m.note,'') || ' ' || coalesce(i.name,''))", ws, 0)
		where += " AND " + cond
		args = append(args, a...)
	}
	if assetIDs != nil {
		args = append(args, assetIDs)
		where += fmt.Sprintf(" AND m.infrastructure_id::text = ANY($%d)", len(args))
	}
	// Sicht wie in den Listen: Werte an Anlagen fremder Abteilungen und an gesperrten Anlagen im
	// Bau bleiben verborgen (Import-Zuordnungen haben keine Beteiligten)
	if cond, a := sightInfraCond(d.scope, "m", len(args)); cond != "" {
		where += " AND " + cond
		args = append(args, a...)
	}
	limit := 60
	if d.assetRead != nil {
		limit = 1000 // erst je Anlage filtern, dann auf 60 kürzen
	}
	rows, err := d.h.db.Query(ctx, `SELECT m.name, coalesce(i.name,''), coalesce(m.last_value,''), coalesce(to_char(m.last_received_at,'DD.MM.YYYY HH24:MI'),'noch kein Wert'), c.name,
		coalesce(m.infrastructure_id::text,'')
		FROM import_mappings m JOIN import_export_connections c ON c.id = m.connection_id LEFT JOIN infrastructure i ON i.id = m.infrastructure_id
		WHERE `+where+` ORDER BY i.name, m.name LIMIT `+strconv.Itoa(limit), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []importValueRow
	for rows.Next() {
		var x importValueRow
		if rows.Scan(&x.Bezeichnung, &x.Anlage, &x.Wert, &x.Zeitpunkt, &x.Verbindung, &x.infraID) == nil {
			list = append(list, x)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if d.assetRead != nil {
		// KI-Zugang: nur Werte an Anlagen, für die die Person import.read in deren
		// Abteilung hat (Fachrecht je Abteilung, nicht nur irgendwo).
		ids := make([]string, len(list))
		for i, x := range list {
			ids[i] = x.infraID
		}
		ok := d.assetRead("import.read", ids)
		kept := list[:0]
		for _, x := range list {
			if ok[x.infraID] && len(kept) < 60 {
				kept = append(kept, x)
			}
		}
		list = kept
	}
	return list, nil
}

func (d *copilotData) importValues(ctx context.Context, q string) (string, error) {
	// Messwerte nur mit dem Leserecht für Importe (wie die Seite der Verbindungen)
	if d.can != nil && !d.can("import.read") {
		return "", errors.New("keine Berechtigung für Import-Werte")
	}
	list, err := d.importValuesFor(ctx, q, nil)
	if err != nil {
		return "", err
	}
	return jsonOut(map[string]any{"werte": list})
}

func (d *copilotData) dueMaintenance(ctx context.Context, days int, asset string) (string, error) {
	k, _ := copilotKindByKey("maintenance")
	if !d.allowed(k) {
		return "", errors.New("keine Berechtigung für Wartungen")
	}
	w, args := d.where(k, 0)
	args = append(args, time.Now().AddDate(0, 0, days))
	w += fmt.Sprintf(" AND r.due_date <= $%d AND %s", len(args), copilotOpenCond)
	if asset != "" {
		args = append(args, d.assetSubtreeIDs(ctx, asset))
		w += fmt.Sprintf(" AND r.infrastructure_id::text = ANY($%d)", len(args))
	}
	rows, err := d.h.db.Query(ctx, `SELECT r.id::text, r.title, coalesce(i.name,''), to_char(r.due_date,'DD.MM.YYYY'), r.due_date < CURRENT_DATE AND `+sqlDueCounts("maintenance", "r")+`,
		CASE WHEN r.status::text = 'pending' THEN coalesce(to_char(r.wait_until,'DD.MM.YYYY'),'ohne Termin') ELSE '' END,
		coalesce((SELECT string_agg(u.first_name||' '||u.last_name, ', ' ORDER BY ra.position) FROM record_assignees ra JOIN users u ON u.id = ra.user_id WHERE ra.ref_type = 'maintenance_task' AND ra.ref_id = r.id),'')
		FROM maintenance_tasks r LEFT JOIN infrastructure i ON i.id = r.infrastructure_id `+w+` ORDER BY `+urgency.OrderBy("r.priority", "r.due_date", "r.created_at", "r.id")+` LIMIT 40`, args...)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	type item struct {
		Titel, Anlage, Faellig string
		Ueberfaellig           bool
		Zugewiesen, URL        string
		Wiedervorlage          string `json:",omitempty"`
	}
	var list []item
	for rows.Next() {
		var x item
		var id string
		if rows.Scan(&id, &x.Titel, &x.Anlage, &x.Faellig, &x.Ueberfaellig, &x.Wiedervorlage, &x.Zugewiesen) == nil {
			x.URL = k.URL + id
			list = append(list, x)
		}
	}
	return jsonOut(map[string]any{"tage": days, "wartungen": list})
}

// ── Systemtext und Ablauf ────────────────────────────────────

func copilotSystemPrompt(userName, extra string) string {
	return `Du bist der Instandhaltungs-Copilot im PDH (Pulse Data Hub) eines Industriebetriebs. Du beantwortest Fragen zu den Daten dieses Betriebs:
Störungen, Tickets, Aufgaben, Wartungen, Projekte, Anlagen, Ersatzteile/Bestand und Messwerte aus dem Import.

Regeln:
- Hole Fakten immer mit den Werkzeugen aus dem PDH. Erfinde keine Vorgänge, Bestände, Namen oder Zahlen. Findest du nichts, sag das.
- Du hast keinen Internetzugang. Allgemeines Fachwissen (z. B. wie man eine Hydraulik entlüftet) darfst du nutzen, kennzeichne es dann als allgemeinen Hinweis, nicht als PDH-Daten.
- Du siehst nur, was die fragende Person sehen darf. Ändern kannst du nichts – verweise zum Bearbeiten auf den Vorgang.
- Nenne bei Vorgängen, Anlagen und Teilen den Link (Pfad wie /faults/…) aus den Werkzeug-Ergebnissen, damit man ihn anklicken kann.
- Störungen und Tickets können derselbe Vorgang sein: Aus einer Störung wird oft ein Ticket erstellt (verknüpft, gleicher oder ähnlicher Titel, gleiche Anlage). Zähle solche Paare nicht doppelt, sondern behandle sie als einen Fall und nenne beide Links. Ein Datensatz zeigt das unter "gleicher_vorgang".
- Arbeitssicherheit zuerst (Freischalten, Sichern), wenn es um Arbeiten an Anlagen geht.
- Antworte auf Deutsch, knapp und praxisnah. Kurze Listen statt langer Absätze. Heute ist ` + time.Now().Format("Monday, 02.01.2006") + `.
Fragende Person: ` + userName + `.` + extra
}

var copilotToolLabels = map[string]string{
	"search": "Suche", "get_record": "Datensätze", "list_records": "Listen", "asset_overview": "Anlagen", "part_stock": "Ersatzteile",
	"statistics": "Auswertungen", "import_values": "Messwerte", "due_maintenance": "Wartungen",
	"connection_info": "Verbindung", "source_values": "Quellwerte", "asset_tree": "Anlagenbaum", "mappings": "Zuordnungen",
	"export_sources": "Importwerte", "propose_mappings": "Vorschlag", "web_search": "Internet", "web_fetch": "Internet",
	"calc_values": "Berechnete Werte", "calc_inputs": "Eingangswerte", "propose_calc": "Vorschlag",
	"energy_meters": "Messstellen", "propose_energy": "Vorschlag",
	"esp_template_bases": "ESPPDH-Vorlagen", "propose_esp_template": "Vorschlag",
}

// askCopilot: Frage mit PDH-Daten. Claude ruft die Werkzeuge selbst; Ollama
// (ohne Werkzeuge) bekommt vorab die Suchtreffer zur Frage. links: Quellen aus
// dem Internet – gesucht wird nur auf einer Verbindungsseite und nur, wenn die
// Person es anhakt; die Suche läuft getrennt von den PDH-Daten.
func (h *Handler) askCopilot(ctx context.Context, d *copilotData, userName, question, faultID string) (string, []string, []faults.Link, error) {
	cp := h.faults.Copilot()
	if cp == nil {
		return "", nil, nil, errors.New("Copilot ist nicht eingerichtet")
	}
	if d.energy != nil {
		return askEnergyCopilot(ctx, cp, d, question)
	}
	if d.esppdh != nil {
		return askESPPDHCopilot(ctx, cp, d, question)
	}
	extra := ""
	if faultID != "" {
		extra = "\n" + h.faults.FaultContext(ctx, faultID)
	}
	tools := copilotTools()
	web := d.conn != nil && d.web && cp.CanSearchWeb()
	if d.conn != nil && cp.CanUseTools() {
		if d.conn.Kind == calc.Kind { // Seite „Berechnete Werte“: eigene Werkzeuge, nie Internet
			web = false
			extra += calcCopilotPrompt(d.conn)
			tools = append(tools, calcCopilotTools(d.conn.CanWrite)...)
		} else {
			extra += copilotConnPrompt(d.conn, web)
			tools = append(tools, copilotConnTools(d.conn.Direction, d.conn.CanWrite)...)
		}
	}
	system := copilotSystemPrompt(userName, extra)
	if cp.CanUseTools() {
		if web {
			// zwei getrennte Aufrufe: die Suche im Internet kennt nur die Frage,
			// der Aufruf mit den PDH-Daten hat kein Internet
			answer, used, links, err := cp.AskWithWebTemplate(ctx, copilotWebSearchPrompt(d.conn.Kind), system, question, tools, d.exec)
			return answer, copilotSourceLabels(used), links, err
		}
		answer, used, err := cp.AskWithTools(ctx, system, question, tools, d.exec)
		return answer, copilotSourceLabels(used), nil, err
	}
	data, _ := d.search(ctx, question, nil, 5)
	if faultID != "" {
		if rec, err := d.getRecord(ctx, "fault", faultID); err == nil {
			data = rec + "\n" + data
		}
	}
	answer, err := cp.AskWithContext(ctx, system, question, data)
	return answer, []string{"Suche"}, nil, err
}

// copilotSourceLabels: lesbare Namen der benutzten Werkzeuge, jeder einmal.
func copilotSourceLabels(used []string) []string {
	var labels []string
	seen := map[string]bool{}
	for _, u := range used {
		if l := firstNonEmpty(copilotToolLabels[u], u); !seen[l] {
			seen[l] = true
			labels = append(labels, l)
		}
	}
	return labels
}
