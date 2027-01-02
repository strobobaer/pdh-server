package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"pdh/internal/core/assignees"
	"pdh/internal/core/urgency"
	"pdh/internal/core/vorgnr"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

// „Meine Vorgänge“: offene Arbeit eines Benutzers über Störungen, Tickets,
// Aufgaben, Wartungen (und fürs Startseiten-Widget Rüstzeiten). Gemeinsame
// Grundlage des Widgets „Meine Aufgaben“ (loadListMine) und der PDH-App
// (GET /api/app/v1/work).

// myWorkRow: eine Zeile aus myOpenWork. Number ist leer, wo die Art keine
// eigene Nummer hat (nur Rüstzeiten haben „RZ-…“).
type myWorkRow struct {
	Type, ID, Number, Title, Status, Priority, AssetID, AssetName string
	Due                                                           *time.Time // nur Datum (UTC-Mitternacht)
	UpdatedAt                                                     time.Time
}

// urgencyItem: für die zentrale Regel (internal/core/urgency); die Kennung (UUIDv7) ordnet nach Anlage.
func (w myWorkRow) urgencyItem() urgency.Item {
	it := urgency.Item{Prio: w.Priority, ID: w.ID}
	if w.Due != nil {
		it.Due = *w.Due
	}
	return it
}

// appWorkLimit: so viele Vorgänge liefert die App höchstens.
const appWorkLimit = 100

// myWorkKind: Alias der Tabelle und Bereichsart der Abteilungsbegrenzung je Vorgangsart.
var myWorkKind = map[string]struct{ alias, scopeRef string }{
	"ticket":      {"r", "ticket"},
	"fault":       {"r", "fault"},
	"task":        {"t", "task"}, // myTasksWhere nennt die Tabelle t
	"maintenance": {"r", "maintenance_task"},
	setupRef:      {"s", setupRef},
}

// myOpenWorkSQL: je Art der SELECT (Spalten: k, id, number, title, status,
// priority, asset_id, asset_name, due, updated_at). cond ist die
// Abteilungsbedingung (" AND …", Platzhalter $2/$3) oder leer.
func myOpenWorkSQL(kind, cond string) string {
	const cols = `, COALESCE(i.id::text, ''), COALESCE(i.name, '')`
	switch kind {
	case "ticket":
		return `SELECT 'ticket', r.id::text, ` + vorgnr.SQL(vorgnr.Ticket, "r") + `, r.title::text, r.status::text, r.priority::text` + cols + `, r.due_date::date, r.updated_at
			FROM tickets r LEFT JOIN infrastructure i ON i.id = r.infrastructure_id
			WHERE (r.assigned_to = $1::uuid OR ` + assignees.Cond(assignees.Ticket, "r", "$1::uuid") + ` OR r.responsible_to = $1::uuid OR r.assigned_group_id IN ` + myGroupIDs + `)
			  AND r.status IN ('open','in_progress','pending') AND r.archived_at IS NULL` + cond
	case "fault":
		return `SELECT 'fault', r.id::text, ` + vorgnr.SQL(vorgnr.Stoerung, "r") + `, r.title::text, r.status::text, r.severity::text` + cols + `, r.due_date::date, r.updated_at
			FROM faults r LEFT JOIN infrastructure i ON i.id = r.infrastructure_id
			WHERE (r.assigned_to = $1::uuid OR ` + assignees.Cond(assignees.Fault, "r", "$1::uuid") + ` OR r.responsible_to = $1::uuid OR r.assigned_group_id IN ` + myGroupIDs + `)
			  AND r.status IN ('detected','analyzing','in_progress','pending') AND r.archived_at IS NULL` + cond
	case "task":
		return `SELECT 'task', t.id::text, ` + vorgnr.SQL(vorgnr.Aufgabe, "t") + `, t.title::text, t.status::text, t.priority::text` + cols + `, t.due_date::date, t.updated_at
			FROM tasks t LEFT JOIN infrastructure i ON i.id = t.infrastructure_id
			WHERE ` + myTasksWhere + cond
	case "maintenance":
		return `SELECT 'maintenance', r.id::text, ` + vorgnr.SQL(vorgnr.Wartung, "r") + `, r.title::text, r.status::text, r.priority::text` + cols + `, r.due_date::date, r.updated_at
			FROM maintenance_tasks r LEFT JOIN infrastructure i ON i.id = r.infrastructure_id
			WHERE (r.assigned_to = $1::uuid OR ` + assignees.Cond(assignees.Maintenance, "r", "$1::uuid") + ` OR r.responsible_to = $1::uuid OR r.assigned_group_id IN ` + myGroupIDs + `)
			  AND r.status::text IN ('open','in_progress','pending') AND r.archived_at IS NULL` + cond
	case setupRef:
		// laufende Rüstzeiten beim Anlagenverantwortlichen, beim Schichtführer und bei weiteren Zuständigen (beendete nicht)
		return `SELECT 'setup', s.id::text, 'RZ-' || lpad(s.number::text, greatest(4, length(s.number::text)), '0'), (` + setupTitleSQL + `)::text, s.status::text, ''::text` + cols + `, NULL::date, s.updated_at
			FROM setup_times s LEFT JOIN infrastructure i ON i.id = s.infrastructure_id
			WHERE (s.responsible_to = $1::uuid OR s.assigned_to = $1::uuid OR ` + assignees.Cond(assignees.Setup, "s", "$1::uuid") + `) AND s.status = 'running' AND s.archived_at IS NULL AND s.kind = 'setup'` + cond
	}
	return ""
}

// myOpenWork liefert die offenen Vorgänge von uid der angegebenen Arten
// ("ticket", "fault", "task", "maintenance", setupRef), höchstens limit,
// sortiert nach der Dringlichkeit (internal/core/urgency): hoch/kritisch zuerst, dann Fälligkeit (leer zuletzt).
// Es gilt die Abteilungsbegrenzung des Benutzers; Rechte je Art prüft der Aufrufer.
func (h *Handler) myOpenWork(ctx context.Context, uid string, kinds []string, limit int) ([]myWorkRow, error) {
	return h.myOpenWorkIn(ctx, h.scopeForUserID(ctx, uid), uid, kinds, limit)
}

// myOpenWorkIn: wie myOpenWork in einer bestimmten Sicht (Team-Gerät: der gemeinsamen).
func (h *Handler) myOpenWorkIn(ctx context.Context, scope *deptScope, uid string, kinds []string, limit int) ([]myWorkRow, error) {
	args := []any{uid}
	var parts []string
	for _, k := range kinds {
		mk := myWorkKind[k]
		cond, a := sightSQL(scope, mk.scopeRef, mk.alias, len(args)) // je Art eigene Platzhalter
		if q := myOpenWorkSQL(k, cond); q != "" {
			parts = append(parts, q)
			args = append(args, a...)
		}
	}
	if len(parts) == 0 {
		return nil, nil
	}
	rows, err := h.db.Query(ctx, `SELECT * FROM (`+strings.Join(parts, "\nUNION ALL\n")+`) x(k, id, number, title, status, priority, asset_id, asset_name, due, updated_at)
		ORDER BY `+urgency.OrderBy("priority", "due", "", "id")+` LIMIT `+fmt.Sprint(limit), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []myWorkRow
	for rows.Next() {
		var w myWorkRow
		if err := rows.Scan(&w.Type, &w.ID, &w.Number, &w.Title, &w.Status, &w.Priority, &w.AssetID, &w.AssetName, &w.Due, &w.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// appAddWait: wartende Vorgänge tragen „wait_until“ (Datum oder null) – Termin der Wiedervorlage. Dazu trägt jeder Vorgang
// „late“: offen und überfällig. Wartende sind es nicht, außer unterbrochenen Wartungen, deren Termin zählt (sqlMaintLate, wait.go).
func (h *Handler) appAddWait(ctx context.Context, items []map[string]any) {
	var ids []string
	for _, it := range items {
		if it["status"] == waitStatus {
			id, _ := it["id"].(string)
			ids = append(ids, id)
		}
	}
	marks := h.waitMarks(ctx, ids)
	for _, it := range items {
		id, _ := it["id"].(string)
		if until, ok := marks[id]; ok {
			it["wait_until"] = nil
			if until != nil {
				it["wait_until"] = until.Format("2006-01-02")
			}
		}
	}
	counts, today := h.maintLate(ctx, ids), listToday().Format("2006-01-02")
	for _, it := range items {
		id, _ := it["id"].(string)
		due, _ := it["due"].(string)
		status, _ := it["status"].(string)
		it["late"] = due != "" && due < today && !appClosedStatus[status] && (status != waitStatus || counts[id])
	}
}

// appClosedStatus: abgeschlossen, in allen Arten.
var appClosedStatus = map[string]bool{"resolved": true, "closed": true, "done": true, "skipped": true}

// appAddAssignees: „assignees“ – alle Zuständigen [{id, name}], die Hauptperson zuerst; niemand = [].
// Eine Abfrage je Vorgangsart, nicht je Vorgang.
func (h *Handler) appAddAssignees(ctx context.Context, items []map[string]any) {
	ids := map[string][]string{}
	for _, it := range items {
		kind, _ := it["type"].(string)
		id, _ := it["id"].(string)
		ids[kind] = append(ids[kind], id)
	}
	for kind, list := range ids {
		people, err := assignees.Load(ctx, h.db, historyRef(kind), list)
		if err != nil { // ohne das Feld: die App zeigt den Vorgang wie bisher
			componentLog("app").Warn().Err(err).Str("art", kind).Msg("app: zuständige lesen")
			continue
		}
		for _, it := range items {
			if it["type"] == kind {
				id, _ := it["id"].(string)
				it["assignees"] = append([]assignees.Person{}, people[id]...)
			}
		}
	}
}

// AppWorkAPI: GET /api/app/v1/work – „Meine Vorgänge“ der App. Arten =
// allowed_types des Geräts ∩ Ansichtsrecht des Benutzers (wie das Widget).
func (h *Handler) AppWorkAPI(w http.ResponseWriter, r *http.Request) {
	u := getUser(r)
	dev := appDevice(r)
	if dev == nil || !h.appRight(r, permAppUse) {
		appJSONErr(w, http.StatusForbidden, "app_no_permission", "app_no_permission")
		return
	}
	var kinds []string
	for _, k := range []string{"fault", "ticket", "task", "maintenance"} {
		if appKindAllowed(dev, k) && h.appSees(r, k) {
			kinds = append(kinds, k)
		}
	}
	rows, err := h.appOpenWork(r, u.ID, kinds)
	if err != nil {
		componentLog("app").Error().Err(err).Msg("meine vorgänge")
		appJSONErr(w, http.StatusServiceUnavailable, "app_unavailable", "app_unavailable")
		return
	}
	items := appWorkItems(rows)
	h.appAddWait(r.Context(), items)
	h.appAddAssignees(r.Context(), items)
	terminalJSON(w, http.StatusOK, map[string]any{"items": items})
}

// appOpenWork: die offenen Vorgänge der Person; am Team-Gerät die aller Gewählten, soweit jede sie sehen darf.
func (h *Handler) appOpenWork(r *http.Request, uid string, kinds []string) ([]myWorkRow, error) {
	c := crewOf(r.Context())
	if c == nil {
		return h.myOpenWork(r.Context(), uid, kinds, appWorkLimit)
	}
	scope := h.requestScope(r)
	var out []myWorkRow
	seen := map[string]bool{}
	for _, u := range c.Members {
		rows, err := h.myOpenWorkIn(r.Context(), scope, u.ID, kinds, appWorkLimit)
		if err != nil {
			return nil, err
		}
		for _, x := range rows {
			if !seen[x.ID] {
				seen[x.ID] = true
				out = append(out, x)
			}
		}
	}
	urgency.Sort(out, myWorkRow.urgencyItem)
	return out[:min(len(out), appWorkLimit)], nil
}

// appViewPerm: Ansichtsrecht je Vorgangsart (leer = keines; Aufgaben sieht, wer
// nicht durch Abteilung oder Beteiligung ausgeschlossen ist). Gemeinsam für die
// Liste und die Einzelansicht.
var appViewPerm = map[string]string{"fault": "faults.view", "ticket": "tickets.view", "task": "", "maintenance": "maintenance.view"}

// appKindAllowed: darf das Gerät diese Vorgangsart (allowed_types)?
func appKindAllowed(dev *appDeviceCtx, kind string) bool {
	if dev == nil {
		return false
	}
	for _, t := range dev.AllowedTypes {
		if t == kind {
			return true
		}
	}
	return false
}

// appWorkAccess: Ergebnis der Zugriffsprüfung auf einen Vorgang.
type appWorkAccess int

const (
	appWorkForbidden appWorkAccess = iota // Art, Recht oder Abteilung verbieten es (403)
	appWorkNotFound                       // Art oder Vorgang gibt es nicht (404)
	appWorkOK                             // sichtbar; die can-Flags gelten
)

// appWorkPerms: was die App an einem Vorgang sehen und tun darf (Benutzer ∩ Gerät,
// nie mehr als das Web). Außer bei Access == appWorkOK sind alle Flags false.
//
//	Start   – Arbeit beginnen (Bearbeiten-Recht oder beteiligt, nicht abgeschlossen)
//	Action  – Maßnahme eintragen (canWriteAction und die Art/der Status nimmt Maßnahmen an)
//	Comment – Kommentar schreiben (nur Ticket, nicht abgeschlossen)
//	Step    – Checklistenschritt erfassen (nur Wartung, Bearbeiten-Recht oder beteiligt, offen)
//	Finish  – abschließen (canFinish)
//	Join    – sich zusätzlich zuständig machen (Recht wie Start, noch nicht zuständig, noch Platz)
//	Leave   – sich aus den Zuständigen nehmen (Recht wie Start, zuständig)
type appWorkPerms struct {
	Access                               appWorkAccess
	Start, Action, Comment, Step, Finish bool
	Join, Leave                          bool
	Closed                               bool // abgeschlossen oder archiviert (nur bei appWorkOK)
}

// See: Vorgang darf angezeigt werden.
func (p appWorkPerms) See() bool { return p.Access == appWorkOK }

// appWorkCan prüft, ob das App-Gerät samt Benutzer den Vorgang sehen darf, und
// bestimmt die erlaubten Aktionen nach den Regeln des Webs. r muss durch AppAuth
// gelaufen sein. Ein Fehler heißt: Datenbank nicht erreichbar (nichts freigeben).
func (h *Handler) appWorkCan(r *http.Request, kind, id string) (appWorkPerms, error) {
	_, ok := completionKinds[kind]
	if !ok { // „setup“ und alles Unbekannte gibt es in der App-Einzelansicht nicht
		return appWorkPerms{Access: appWorkNotFound}, nil
	}
	dev := appDevice(r)
	if dev == nil || !h.appRight(r, permAppUse) || !appKindAllowed(dev, kind) {
		return appWorkPerms{Access: appWorkForbidden}, nil
	}
	if c := crewOf(r.Context()); c != nil {
		return h.crewWorkCan(r, c, kind, id)
	}
	return h.workCan(r, kind, id)
}

// workCan: der gemeinsame Prüfkern von App und KI-Zugang (mcp_work.go) – Ansichtsrecht bzw.
// Beteiligung, Abteilungssicht, Bau-Sperre, Archiv und die erlaubten Aktionen wie im Web.
// Nur für die Arten aus completionKinds; der Aufrufer prüft seine eigenen Zugangsrechte vorher.
func (h *Handler) workCan(r *http.Request, kind, id string) (appWorkPerms, error) {
	k, ok := completionKinds[kind]
	if !ok {
		return appWorkPerms{Access: appWorkNotFound}, nil
	}
	if !bareUUIDRe.MatchString(id) || h.db == nil {
		return appWorkPerms{Access: appWorkNotFound}, nil
	}
	ctx := r.Context()
	var status string
	var archived bool
	switch err := h.db.QueryRow(ctx, `SELECT status::text, archived_at IS NOT NULL FROM `+k.Table+` WHERE id = $1::uuid`, id).Scan(&status, &archived); {
	case errors.Is(err, pgx.ErrNoRows):
		return appWorkPerms{Access: appWorkNotFound}, nil
	case err != nil:
		return appWorkPerms{}, err
	}
	ref := myWorkKind[kind].scopeRef // Bereichsart der Rechte („maintenance_task“)
	u := getUser(r)
	if u == nil || u.ID == "" {
		return appWorkPerms{Access: appWorkForbidden}, nil
	}
	// dieselbe Sicht wie die Seite des Vorgangs, und Abteilungssperre
	if !h.canViewRec(r, ref, id) {
		return appWorkPerms{Access: appWorkForbidden}, nil
	}
	if !h.recordInScope(ctx, h.requestScope(r), ref, id) {
		return appWorkPerms{Access: appWorkForbidden}, nil
	}
	// Stammabteilung eines Administrators: „beteiligt“ gilt erst innerhalb der Grenze. Die Oberfläche
	// prüft das im Rechte-Tor; App und KI-Zugang gehen daran vorbei.
	if h.gateSubject(u.ID, string(u.Role)) && h.adminHomeRecordBlocked(ctx, u.ID, string(u.Role), ref, id) {
		return appWorkPerms{Access: appWorkForbidden}, nil
	}
	p := appWorkPerms{Access: appWorkOK, Closed: closedStatus[status] || archived}
	// Abgeschlossen: nur ansehen. Betrachter schreiben in der App nie (strenger als
	// die Web-Wege Maßnahme/Kommentar, die Beteiligte ohne Rollenprüfung zulassen).
	if p.Closed || u.Role.Base() == "viewer" {
		return p, nil
	}
	involved := h.completionInvolved(r, k, id)
	p.Start = h.hasPermRec(r, k.EditPerm, ref, id) || involved
	if am, ok := actionModules[ref]; ok && am.Add != nil && am.Input(status) {
		p.Action = h.canWriteAction(r, ref, id)
	}
	p.Comment = kind == "ticket" && h.tickets != nil
	p.Step = kind == "maintenance" && (h.hasPermRec(r, k.EditPerm, ref, id) || h.hasPermRec(r, k.DonePerm, ref, id) || involved)
	p.Finish = h.canFinish(r, k, id)
	if p.Start {
		people, err := assignees.List(ctx, h.db, ref, id)
		if err != nil {
			return appWorkPerms{}, err
		}
		p.Leave = slices.Contains(people, strings.ToLower(u.ID))
		p.Join = !p.Leave && len(people) < assignees.Max
	}
	return p, nil
}

// appWorkDetail: Felder der Einzelansicht, art-übergreifend.
type appWorkDetail struct {
	Title, Description, Status, Priority, AssetID, AssetName string
	Due, UpdatedAt                                           string
	Actions                                                  []map[string]any
	Comments                                                 []map[string]any // nur Ticket
	Steps                                                    []map[string]any // nur Wartung
}

// appTimePtr: wie appTime, nil ohne Zeitpunkt.
func appTimePtr(t *time.Time) any {
	if t == nil {
		return nil
	}
	return appTime(*t)
}

func appTime(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func (h *Handler) appAssetName(ctx context.Context, id string) string {
	if id == "" || !bareUUIDRe.MatchString(id) {
		return ""
	}
	var name string
	_ = h.db.QueryRow(ctx, `SELECT COALESCE(name, '') FROM infrastructure WHERE id = $1::uuid`, id).Scan(&name)
	return name
}

func derefStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// loadAppWorkDetail liest den Vorgang über den Dienst seines Moduls. Jeder
// Lesefehler (auch von Maßnahmen, Kommentaren, Schritten) wird zurückgegeben –
// lieber „vorübergehend nicht verfügbar“ als stillschweigend leere Listen.
func (h *Handler) loadAppWorkDetail(ctx context.Context, kind, id string) (*appWorkDetail, error) {
	d := &appWorkDetail{}
	actions := func(n int, at func(i int) (string, string, time.Time)) {
		d.Actions = make([]map[string]any, 0, n)
		for i := 0; i < n; i++ {
			text, by, t := at(i)
			d.Actions = append(d.Actions, map[string]any{"text": text, "by": by, "at": appTime(t)})
		}
	}
	switch kind {
	case "fault":
		if h.faults == nil {
			return nil, errNoService
		}
		f, err := h.faults.GetByID(ctx, id)
		if err != nil {
			return nil, err
		}
		d.Title, d.Description, d.Status, d.Priority = f.Title, f.Description, string(f.Status), string(f.Severity)
		d.AssetID = derefStr(f.InfrastructureID)
		as, err := h.faults.GetActions(ctx, id)
		if err != nil {
			return nil, err
		}
		actions(len(as), func(i int) (string, string, time.Time) {
			return as[i].Description, as[i].CreatedByName, as[i].CreatedAt
		})
	case "ticket":
		if h.tickets == nil {
			return nil, errNoService
		}
		t, err := h.tickets.GetByID(ctx, id)
		if err != nil {
			return nil, err
		}
		d.Title, d.Description, d.Status, d.Priority = t.Title, t.Description, string(t.Status), string(t.Priority)
		d.AssetID = derefStr(t.InfrastructureID)
		as, err := h.tickets.GetActions(ctx, id)
		if err != nil {
			return nil, err
		}
		actions(len(as), func(i int) (string, string, time.Time) {
			return as[i].Description, as[i].CreatedByName, as[i].CreatedAt
		})
		cs, err := h.tickets.ListComments(ctx, id)
		if err != nil {
			return nil, err
		}
		d.Comments = []map[string]any{}
		for _, c := range cs {
			d.Comments = append(d.Comments, map[string]any{"text": c.Text, "by": c.UserName, "at": appTime(c.CreatedAt)})
		}
	case "task":
		if h.tasks == nil {
			return nil, errNoService
		}
		t, err := h.tasks.GetByID(ctx, id)
		if err != nil {
			return nil, err
		}
		d.Title, d.Description, d.Status, d.Priority = t.Title, t.Description, string(t.Status), string(t.Priority)
		d.AssetID = derefStr(t.InfrastructureID)
		as, err := h.tasks.GetActions(ctx, id)
		if err != nil {
			return nil, err
		}
		actions(len(as), func(i int) (string, string, time.Time) {
			return as[i].Description, as[i].CreatedByName, as[i].CreatedAt
		})
	case "maintenance":
		if h.maint == nil {
			return nil, errNoService
		}
		t, err := h.maint.GetTaskByID(ctx, id)
		if err != nil {
			return nil, err
		}
		d.Title, d.Description, d.Status, d.Priority = t.Title, t.Description, string(t.Status), string(t.Priority)
		d.AssetID = t.InfrastructureID
		as, err := h.maint.GetActions(ctx, id)
		if err != nil {
			return nil, err
		}
		actions(len(as), func(i int) (string, string, time.Time) {
			return as[i].Description, as[i].CreatedByName, as[i].CreatedAt
		})
		ss, err := h.maint.Steps(ctx, id)
		if err != nil {
			return nil, err
		}
		cs, _ := h.constructionCtxSight(ctx)
		maintNeutralSteps(ss, cs, constructionNeutralName)
		d.Steps = []map[string]any{}
		for _, s := range ss {
			d.Steps = append(d.Steps, map[string]any{"id": s.ID, "label": s.Label, "kind": s.ItemType, "value": s.Value,
				"done": s.Done, "required": s.Required, "min": s.MinValue, "max": s.MaxValue, "in_range": s.InRange,
				"unit": s.Unit, "options": s.Options, "previous": s.PrevValue, // Anlagenwerte
				"station_id": s.StationInfraID, "station_name": s.StationName, "checklist": s.ChecklistName, "sort": s.SortOrder,
				"checked_by": s.CheckedBy, "checked_at": appTimePtr(s.CheckedAt), "filled": s.Filled(),
				"version": s.Version}) // Stand: beim Speichern mitschicken (409 app_conflict, wenn inzwischen geändert)
		}
	default:
		return nil, pgx.ErrNoRows
	}
	if d.Actions == nil {
		d.Actions = []map[string]any{}
	}
	// Fälligkeit genau wie in der Liste (myOpenWorkSQL: due_date::date in der Zeitzone der Datenbank)
	var due *time.Time
	var updated time.Time
	if err := h.db.QueryRow(ctx, `SELECT due_date::date, updated_at FROM `+completionKinds[kind].Table+` WHERE id = $1::uuid`, id).Scan(&due, &updated); err != nil {
		return nil, err
	}
	d.UpdatedAt = appTime(updated)
	if due != nil {
		d.Due = due.Format("2006-01-02")
	}
	d.AssetName = h.appAssetName(ctx, d.AssetID)
	return d, nil
}

// appWorkDenied antwortet auf einen nicht sichtbaren Vorgang (404 bzw. 403);
// false heißt: sichtbar, weiter.
func appWorkDenied(w http.ResponseWriter, p appWorkPerms) bool {
	switch p.Access {
	case appWorkOK:
		return false
	case appWorkNotFound:
		appJSONErr(w, http.StatusNotFound, "app_not_found", "app_not_found")
	default:
		appJSONErr(w, http.StatusForbidden, "app_no_permission", "app_no_permission")
	}
	return true
}

// appUnavailable: 503 app_unavailable (vorübergehend; die App versucht es später erneut).
func appUnavailable(w http.ResponseWriter, err error, kind, id, what string) {
	componentLog("app").Error().Err(err).Str("art", kind).Str("vorgang", id).Msg(what)
	appJSONErr(w, http.StatusServiceUnavailable, "app_unavailable", "app_unavailable")
}

// AppWorkDetailAPI: GET /api/app/v1/work/{type}/{id} – ein Vorgang mit den
// Aktionen, die dieses Gerät und dieser Benutzer daran dürfen. Eine Kennung vom
// Telefon, die per Alias (app_id_aliases) auf einen bestehenden Vorgang zeigt,
// liefert diesen – mit seiner id.
func (h *Handler) AppWorkDetailAPI(w http.ResponseWriter, r *http.Request) {
	kind, id := chi.URLParam(r, "type"), chi.URLParam(r, "id")
	id, err := h.appResolveID(r.Context(), kind, id)
	if err != nil {
		appUnavailable(w, err, kind, id, "app: kennung auflösen")
		return
	}
	p, err := h.appWorkCan(r, kind, id)
	if err != nil {
		appUnavailable(w, err, kind, id, "vorgang prüfen")
		return
	}
	if appWorkDenied(w, p) {
		return
	}
	h.appWorkRespond(w, r, kind, id, p)
}

// appWorkRespond schreibt die Einzelansicht (gemeinsam für GET und alle
// schreibenden Wege, die danach den aktuellen Stand liefern).
func (h *Handler) appWorkRespond(w http.ResponseWriter, r *http.Request, kind, id string, p appWorkPerms) {
	h.appWorkRespondHint(w, r, kind, id, p, "")
}

// appWorkRespondHint: wie appWorkRespond, zusätzlich mit Hinweis "hint" (nur wenn
// nicht leer; siehe app_work_merge.go). "updated_at" ist der Stand für "base".
func (h *Handler) appWorkRespondHint(w http.ResponseWriter, r *http.Request, kind, id string, p appWorkPerms, hint string) {
	d, err := h.loadAppWorkDetail(h.stepContext(r), kind, id) // Vorwerte verborgener Anlagen bleiben weg
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			appJSONErr(w, http.StatusNotFound, "app_not_found", "app_not_found")
			return
		}
		appUnavailable(w, err, kind, id, "vorgang laden")
		return
	}
	hist := []map[string]any{}
	for _, x := range h.queryHistory(r.Context(), historyRef(kind), id, 20) {
		hist = append(hist, map[string]any{"action": x.Action, "by": x.UserName, "at": appTime(x.At), "message": x.Message})
	}
	out := map[string]any{
		"type": kind, "id": id, "number": "", "title": d.Title, "description": d.Description, "status": d.Status, "priority": d.Priority,
		"asset": map[string]string{"id": d.AssetID, "name": d.AssetName}, "due": nil,
		"actions": d.Actions, "history": hist, "updated_at": d.UpdatedAt,
		"can": map[string]bool{"start": p.Start, "action": p.Action, "comment": p.Comment, "step": p.Step, "finish": p.Finish,
			"join": p.Join, "leave": p.Leave},
	}
	if d.Due != "" {
		out["due"] = d.Due
	}
	h.appAddWait(r.Context(), []map[string]any{out})
	h.appAddAssignees(r.Context(), []map[string]any{out})
	if d.Comments != nil {
		out["comments"] = d.Comments
	}
	if d.Steps != nil {
		out["steps"] = d.Steps
		h.appAddRound(r, out, id, d.Steps)
	}
	if hint != "" {
		out["hint"] = hint
	}
	terminalJSON(w, http.StatusOK, out)
}
