package web

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"pdh/internal/core/urgency"
	"pdh/pkg/appsettings"
)

// AssignmentNewPageData speist die modulübergreifende "Neue Zuweisung"-
// Seite: ein zentraler Einstieg, um Tickets, Aufgaben, Wartungen und
// Störungen direkt mit einem zuständigen Mitarbeiter anzulegen, statt
// jedes Modul einzeln aufzurufen. Erstellt wird weiterhin über die
// bestehenden JSON-APIs der jeweiligen Module (/api/v1/tickets/, /tasks/,
// /maintenance/tasks, /faults/) - hier wird nichts dupliziert.
type AssignmentNewPageData struct {
	BaseData
	Users                     []UserOption
	Groups                    []groupView // zuweisbare Gruppen (migrations/085)
	DefaultDueDaysTicket      int
	DefaultDueDaysTask        int
	DefaultDueDaysMaintenance int
	DefaultDueDaysFault       int
	// Vorbelegung von der QR-Infoseite (/a/<id>): ?type=&infra=&it=&back=
	PresetType               string
	PresetInfraID, InfraPath string
	PresetITID, ITName       string
	Back                     string // nach dem Anlegen hierher statt in die Liste
	// Aufgaben und Wartungen legen hier nur Administratoren und Manager an
	CanCreateRestricted bool
	// Rüstzeit anlegen (setup.edit): Knopf zur Seite /setup/new
	CanCreateSetup bool
	// Broker: offene, nicht zugewiesene Vorgaenge ihrer Arten als Schnelleinstieg
	Unassigned []unassignedGroup
}

type unassignedItem struct {
	ID, Ref, Title, Href, Priority, PrioLabel, Infra, Age, Creator string
}

type unassignedGroup struct {
	Kind, Ref, Label, Icon, ListURL string
	Items                           []unassignedItem
	More                            int
	CanAssign                       bool   // Broker dieser Art oder Admin
	Brokers                         string // wer sonst zuweist (Hinweis, wenn CanAssign fehlt)
}

// unassignedKinds: Art → Broker-Spalte, Tabelle und Darstellung (Reihenfolge der Anzeige).
var unassignedKinds = []struct {
	kind, column, ref, label, icon, href, list, query string
}{
	{"fault", "broker_faults", "fault", "Störungen", "", "/faults/", "/faults?unassigned=1",
		`SELECT f.id::text, f.title, f.severity::text, COALESCE(i.name,''), f.created_at, ` + unassignedCreator + ` FROM faults f
		LEFT JOIN infrastructure i ON i.id = f.infrastructure_id LEFT JOIN users cu ON cu.id = f.created_by
		WHERE f.assigned_to IS NULL AND f.assigned_group_id IS NULL
		AND NOT EXISTS (SELECT 1 FROM record_assignees a WHERE a.ref_type = 'fault' AND a.ref_id = f.id) AND f.status NOT IN ('resolved','closed') AND f.archived_at IS NULL ORDER BY ` + urgency.OrderBy("f.severity", "f.due_date", "f.created_at", "f.id")},
	{"ticket", "broker_tickets", "ticket", "Tickets", "", "/tickets/", "/tickets?unassigned=1",
		`SELECT t.id::text, t.title, t.priority::text, COALESCE(i.name,''), t.created_at, ` + unassignedCreator + ` FROM tickets t
		LEFT JOIN infrastructure i ON i.id = t.infrastructure_id LEFT JOIN users cu ON cu.id = t.created_by
		WHERE t.assigned_to IS NULL AND t.assigned_group_id IS NULL
		AND NOT EXISTS (SELECT 1 FROM record_assignees a WHERE a.ref_type = 'ticket' AND a.ref_id = t.id) AND t.status NOT IN ('resolved','closed') AND t.archived_at IS NULL ORDER BY ` + urgency.OrderBy("t.priority", "t.due_date", "t.created_at", "t.id")},
	{"task", "broker_tasks", "task", "Aufgaben", "", "/tasks/", "/tasks",
		`SELECT t.id::text, t.title, t.priority, COALESCE(i.name,''), t.created_at, ` + unassignedCreator + ` FROM tasks t
		LEFT JOIN infrastructure i ON i.id = t.infrastructure_id LEFT JOIN users cu ON cu.id = t.created_by
		WHERE t.assigned_group_id IS NULL AND t.status NOT IN ('resolved','closed') AND t.archived_at IS NULL
		AND NOT EXISTS (SELECT 1 FROM task_assignees a WHERE a.task_id = t.id) ORDER BY ` + urgency.OrderBy("t.priority", "t.due_date", "t.created_at", "t.id")},
	{"maintenance", "broker_maintenance", "maintenance_task", "Wartungen", "", "/maintenance/tasks/", "/maintenance",
		`SELECT m.id::text, m.title, m.priority::text, COALESCE(i.name,''), m.created_at, ` + unassignedCreator + ` FROM maintenance_tasks m
		LEFT JOIN infrastructure i ON i.id = m.infrastructure_id LEFT JOIN users cu ON cu.id = m.created_by
		WHERE m.assigned_to IS NULL AND m.assigned_group_id IS NULL AND m.status IN ('open','in_progress','pending') AND m.archived_at IS NULL
		AND COALESCE(m.upcoming_from, m.due_date::date) <= CURRENT_DATE
		ORDER BY ` + urgency.OrderBy("m.priority", "m.due_date", "m.created_at", "m.id")},
}

const unassignedPerKind = 15

// unassignedCreator: Name des Erstellers (Join „cu“ in den Abfragen oben).
const unassignedCreator = `COALESCE(cu.first_name || ' ' || cu.last_name, '')`

var assignPrioLabels = map[string]string{"low": "niedrig", "medium": "mittel", "high": "hoch", "critical": "kritisch"}

// brokerFlags: fuer welche Arten (Reihenfolge wie unassignedKinds) der Benutzer Broker ist.
func (h *Handler) brokerFlags(ctx context.Context, userID string) (flags [4]bool) {
	if h.db == nil || userID == "" {
		return
	}
	if row := userRowFrom(ctx, userID); row != nil {
		if row.active {
			flags = row.broker
		}
		return
	}
	_ = h.db.QueryRow(ctx, `SELECT broker_faults, broker_tickets, broker_tasks, broker_maintenance FROM users WHERE id = $1::uuid AND active`, userID).
		Scan(&flags[0], &flags[1], &flags[2], &flags[3])
	return
}

// brokerUnassigned: die offenen Vorgaenge ohne Zuweisung (Abteilungs-Sichtbarkeit
// beachtet), je Art hoechstens limit. all=false: nur die Arten, fuer die der
// Benutzer Broker ist; all=true: alle Arten (Zuweisungsseite), zuweisen darf
// der Broker der Art bzw. ein Admin (admin=true).
func (h *Handler) brokerUnassigned(ctx context.Context, r *http.Request, userID string, limit int, all, admin bool) []unassignedGroup {
	flags := h.brokerFlags(ctx, userID)
	now := time.Now()
	var out []unassignedGroup
	for k, def := range unassignedKinds {
		if !flags[k] && !all {
			continue
		}
		scope := h.scopeAllowedIDs(r, def.ref)
		g := unassignedGroup{Kind: def.kind, Ref: def.ref, Label: def.label, Icon: unassignedIcon(def.kind, def.icon), ListURL: def.list, CanAssign: flags[k] || admin}
		if !g.CanAssign {
			g.Brokers = strings.Join(h.chatNames(ctx, h.brokerIDs(ctx, def.ref)), ", ")
		}
		rows, err := h.db.Query(ctx, def.query)
		if err != nil {
			componentLog("zuweisung").Warn().Err(err).Str("art", def.kind).Msg("nicht zugewiesene nicht ladbar")
			continue
		}
		for rows.Next() {
			var id, title, prio, infra, creator string
			var created time.Time
			if rows.Scan(&id, &title, &prio, &infra, &created, &creator) != nil {
				continue
			}
			if !scope.OK(id) {
				continue
			}
			if len(g.Items) >= limit {
				g.More++
				continue
			}
			g.Items = append(g.Items, unassignedItem{ID: id, Ref: def.ref, Title: title, Href: def.href + id, Priority: prio,
				PrioLabel: assignPrioLabels[prio], Infra: infra, Age: unassignedAge(now.Sub(created)), Creator: creator})
		}
		rows.Close()
		out = append(out, g)
	}
	return out
}

// unassignedAge: „seit 5 Min.“, „seit 3 Std.“, „seit 2 Tagen“.
func unassignedAge(d time.Duration) string {
	switch {
	case d < time.Hour:
		return "seit " + strconv.Itoa(int(d.Minutes())) + " Min."
	case d < 48*time.Hour:
		return "seit " + strconv.Itoa(int(d.Hours())) + " Std."
	}
	return "seit " + strconv.Itoa(int(d.Hours()/24)) + " Tagen"
}

func (h *Handler) AssignmentNewPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	data := AssignmentNewPageData{
		BaseData:                  h.baseData(r, "assignments-new", "Neu anlegen", "Auftrag anlegen und zuweisen"),
		Users:                     h.assigneeOptions(ctx),
		Groups:                    h.loadGroups(ctx),
		DefaultDueDaysTicket:      appsettings.GetInt(ctx, h.db, appsettings.KeyDefaultDueDaysTicket, appsettings.DefaultDueDaysFallback),
		DefaultDueDaysTask:        appsettings.GetInt(ctx, h.db, appsettings.KeyDefaultDueDaysTask, appsettings.DefaultDueDaysFallback),
		DefaultDueDaysMaintenance: appsettings.GetInt(ctx, h.db, appsettings.KeyDefaultDueDaysMaintenance, appsettings.DefaultDueDaysFallback),
		DefaultDueDaysFault:       appsettings.GetInt(ctx, h.db, appsettings.KeyDefaultDueDaysFault, appsettings.DefaultDueDaysFallback),
	}
	data.CanCreateRestricted = h.isGlobalBoardAdminOrManager(r)
	data.CanCreateSetup = h.setupCan(r, permSetupEdit, "")
	q := r.URL.Query()
	switch t := q.Get("type"); t {
	case "ticket", "fault":
		data.PresetType = t
	case "task", "maintenance":
		if data.CanCreateRestricted {
			data.PresetType = t
		}
	}
	data.Unassigned = h.brokerUnassigned(ctx, r, getUser(r).ID, unassignedPerKind, false, false) // Schnelleinstieg: nur eigene Broker-Arten
	if id := q.Get("infra"); uuidInPathRe.MatchString(id) && len(id) == 36 {
		if err := h.db.QueryRow(ctx, `SELECT `+assetPathExpr("$1::uuid"), id).Scan(&data.InfraPath); err == nil && data.InfraPath != "" {
			data.PresetInfraID = id
		}
	}
	if id := q.Get("it"); uuidInPathRe.MatchString(id) && len(id) == 36 && h.canViewITRec(r, id) {
		if err := h.db.QueryRow(ctx, `SELECT name FROM it_assets WHERE id = $1::uuid`, id).Scan(&data.ITName); err == nil {
			data.PresetITID = id
		}
	}
	if b := q.Get("back"); strings.HasPrefix(b, "/a/") && loginNext(b) == b {
		data.Back = b
	}
	h.render(w, "assignment_new", data)
}

// unassignedIcon: Symbol einer Art im Kopf der Zuweisung – das der Vorgangsart aus dem Register
// (recordIcon), für andere Arten das feste.
func unassignedIcon(kind, fixed string) string {
	if _, ok := recordKindDefOf(kind); ok {
		return recordIcon(kind)
	}
	return fixed
}
