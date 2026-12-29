package web

import (
	"context"
	"fmt"
	"sort"
	"strings"
)

// Ansichtsrecht in der Abteilung für Störungen, Tickets, Aufgaben, Wartung, Rüstzeiten und Stillstände
// (docs/superpowers/specs/2026-12-05-ansichtsrechte-abteilung-design.md).
//
// Einen Vorgang sieht, wer das Ansichtsrecht seiner Art in der Abteilung des Vorgangs hat oder
// daran beteiligt ist; die Abteilung der Rolle begrenzt zusätzlich (sightCond). Bearbeiten,
// Abschließen und der Bereichsadministrator zählen als Ansehen; ein ausdrückliches Verbot des
// Ansichtsrechts an der Person geht vor. Abteilung des Vorgangs = Abteilung der Anlage oder der
// zuständigen Gruppe; ohne beides genügt das Recht irgendwo.
//
// Projektmitglieder sehen die Vorgänge ihrer Anlagen im Bau wie Beteiligte (viewCond).
//
// Die Regel ist Teil von deptScope und wirkt damit überall, wo die Abteilungssicht wirkt
// (sightCond, sightSQL, allowedIDsFor, recordInScope). Ohne angemeldete Person (öffentlicher
// Leitstand, Infobildschirm) gilt sie nicht.

// workViewPerms: je Art die Rechte, die das Ansehen erlauben; das erste ist das Ansichtsrecht.
var workViewPerms = map[string][]string{
	"ticket":           apiWorkViewPerms["ticket"],
	"fault":            apiWorkViewPerms["fault"],
	"task":             apiWorkViewPerms["task"],
	"maintenance_task": apiWorkViewPerms["maintenance_task"],
	"maintenance_plan": apiWorkViewPerms["maintenance_task"],
	setupRef:           {permSetupView, permSetupEdit},
	"downtime":         {permDowntimeView, permDowntimeEdit},
}

// ungrouped: Arten ohne zuständige Gruppe – ihre Abteilung ist allein die der Anlage.
var ungrouped = map[string]bool{setupRef: true, "downtime": true}

// workViews: die Arten, die die Person nicht überall ansehen darf, je mit den Abteilungen des
// Rechts (samt Unterabteilungen; leer = kein Recht, nur Beteiligung). Fehlende Art = überall.
type workViews map[string][]string

// workViewsFor: Ansichtsrechte der Person. Lassen sich die Abteilungen nicht lesen, bleibt nur
// die Beteiligung (nie „alles“) und der Fehler wird gemeldet.
func (h *Handler) workViewsFor(ctx context.Context, userID, roleKey string) (workViews, error) {
	if h.rbac == nil || userID == "" {
		return nil, nil
	}
	var out workViews
	var firstErr error
	subtree := map[string][]string{}
	for kind, perms := range workViewPerms {
		var roots []string
		all := false
		if !h.rbac.Denied(userID, perms[0]) {
			for _, p := range perms {
				a, d := h.rbac.Scope(userID, roleKey, p)
				all = all || a
				roots = append(roots, d...)
			}
		}
		if all {
			continue
		}
		deps := []string{}
		if len(roots) > 0 {
			sorted := append([]string{}, roots...)
			sort.Strings(sorted)
			key := strings.Join(sorted, ",")
			cached, ok := subtree[key]
			if !ok {
				var err error
				if cached, err = h.deptSubtree(ctx, roots); err != nil {
					firstErr, cached = err, []string{}
				}
				subtree[key] = cached
			}
			deps = append(deps, cached...)
		}
		if out == nil {
			out = workViews{}
		}
		out[kind] = deps
	}
	return out, firstErr
}

// cond: Bedingung „Ansichtsrecht oder beteiligt“ für den Vorgang der Art kind unter alias;
// "" = keine Einschränkung. Die Werte sind geprüfte Kennungen und stehen als Literale in der
// Bedingung – so lässt sie sich an jede Abfrage anhängen, ohne Platzhalter zu verschieben.
func (v workViews) cond(userID, kind, alias string) string {
	deps, limited := v[kind]
	if !limited {
		return ""
	}
	st := scopeTables[kind]
	involved := "FALSE"
	if bareUUIDRe.MatchString(userID) {
		involved = "(" + strings.ReplaceAll(scopePeople(st, alias, 0), "$0", "'"+userID+"'") + ")"
	}
	lits := uuidLiterals(deps)
	if lits == "" {
		return involved
	}
	return "(" + inDepartments(kind, alias, lits) + " OR " + involved + ")"
}

// uuidLiterals: die gültigen Kennungen als SQL-Liste 'a','b' ("" = keine).
func uuidLiterals(ids []string) string {
	lits := make([]string, 0, len(ids))
	for _, id := range ids {
		if bareUUIDRe.MatchString(id) {
			lits = append(lits, "'"+id+"'")
		}
	}
	return strings.Join(lits, ",")
}

// inDepartments: der Vorgang unter alias gehört zu einer der Abteilungen (Anlage oder Gruppe) oder zu
// keiner.
func inDepartments(kind, alias, in string) string {
	if ungrouped[kind] {
		return alias + ".infrastructure_id IN (SELECT infrastructure_id FROM infrastructure_department WHERE department_id IN (" + in + "))" +
			" OR " + alias + ".infrastructure_id IS NULL OR " + alias + ".infrastructure_id NOT IN (SELECT infrastructure_id FROM infrastructure_department WHERE infrastructure_id IS NOT NULL)"
	}
	return alias + ".infrastructure_id IN (SELECT infrastructure_id FROM infrastructure_department WHERE department_id IN (" + in + "))" +
		" OR " + alias + ".assigned_group_id IN (SELECT id FROM user_groups WHERE department_id IN (" + in + "))" +
		// abteilungslos: weder Anlage noch Gruppe mit Abteilung. Als NOT IN (einmal gelesen), nicht je
		// Zeile – infrastructure_department ist rekursiv, mit NOT EXISTS dauert die Liste Sekunden.
		" OR ((" + alias + ".infrastructure_id IS NULL OR " + alias + ".infrastructure_id NOT IN (SELECT infrastructure_id FROM infrastructure_department WHERE infrastructure_id IS NOT NULL))" +
		" AND (" + alias + ".assigned_group_id IS NULL OR " + alias + ".assigned_group_id NOT IN (SELECT id FROM user_groups WHERE department_id IS NOT NULL)))"
}

// ownerlessCond: der Vorgang hat keinen Zuständigen (weder Person noch Gruppe noch weitere Zuständige
// in record_assignees; bei der Wartung genügt die Spalte: gibt es jemanden, steht die erste Person dort).
var ownerlessCond = map[string]string{
	"fault": "%[1]s.assigned_to IS NULL AND %[1]s.assigned_group_id IS NULL" +
		" AND NOT EXISTS (SELECT 1 FROM record_assignees ox WHERE ox.ref_type = 'fault' AND ox.ref_id = %[1]s.id)",
	"ticket": "%[1]s.assigned_to IS NULL AND %[1]s.assigned_group_id IS NULL" +
		" AND NOT EXISTS (SELECT 1 FROM record_assignees ox WHERE ox.ref_type = 'ticket' AND ox.ref_id = %[1]s.id)",
	"task": "%[1]s.assigned_group_id IS NULL" +
		" AND NOT EXISTS (SELECT 1 FROM task_assignees ba WHERE ba.task_id = %[1]s.id)",
	"maintenance_task": "%[1]s.assigned_to IS NULL AND %[1]s.assigned_group_id IS NULL",
}

// unassignedCond: was ein Broker verteilt – ohne Zuständigen und noch offen, dieselbe Menge wie auf der
// Zuweisungsseite (unassignedKinds, assignment_new.go).
var unassignedCond = map[string]string{
	"fault":  ownerlessCond["fault"] + " AND %[1]s.status NOT IN ('resolved','closed') AND %[1]s.archived_at IS NULL",
	"ticket": ownerlessCond["ticket"] + " AND %[1]s.status NOT IN ('resolved','closed') AND %[1]s.archived_at IS NULL",
	"task":   ownerlessCond["task"] + " AND %[1]s.status NOT IN ('resolved','closed') AND %[1]s.archived_at IS NULL",
	"maintenance_task": ownerlessCond["maintenance_task"] + " AND %[1]s.status IN ('open','in_progress','pending')" +
		" AND %[1]s.archived_at IS NULL AND COALESCE(%[1]s.upcoming_from, %[1]s.due_date::date) <= CURRENT_DATE",
}

// limitsSight: grenzen Rollen-Abteilung oder Bau-Sperre die Sicht ein? Eine Sicht nur mit
// Ansichtsrechten (All, nichts gesperrt) tut das nicht – Projekte ohne Anlage blieben sonst verborgen.
func (s *deptScope) limitsSight() bool {
	return s != nil && (!s.All || s.Broken || len(s.Blocked) > 0)
}

// viewCond: die Bedingung der Sicht je Vorgang, die zusätzlich zur Abteilungs- und Bausicht gilt
// ("" = keine): Ansichtsrecht oder beteiligt. Mitglieder eines Projekts sehen die Vorgänge ihrer
// Anlagen im Bau wie Beteiligte (Projektmodus-Entwurf 4.2), Broker die nicht zugewiesenen Vorgänge
// ihrer Arten. Die Stammabteilung eines Administrators begrenzt alles davon.
func (s *deptScope) viewCond(kind, alias string) string {
	if s == nil {
		return ""
	}
	if len(s.And) > 0 {
		cond, _ := eachScope(s, 0, func(m *deptScope, _ int) (string, []any) { return m.viewCond(kind, alias), nil })
		return cond
	}
	cond := s.Views.cond(s.UserID, kind, alias)
	if cond != "" {
		if member := uuidLiterals(s.Member); member != "" {
			cond = "(" + cond + " OR " + alias + ".infrastructure_id IN (" + member + "))"
		}
		if containsStr(s.Ownerless, kind) { // Schalter rights.unassigned_open
			cond = "(" + cond + " OR (" + fmt.Sprintf(ownerlessCond[kind], alias) + "))"
		}
		if containsStr(s.Broker, kind) {
			cond = "(" + cond + " OR (" + fmt.Sprintf(unassignedCond[kind], alias) + "))"
		}
	}
	if _, work := workViewPerms[kind]; work && len(s.Home) > 0 {
		home := "(" + inDepartments(kind, alias, uuidLiterals(s.Home)) + ")"
		if cond == "" {
			return home
		}
		return "(" + cond + " AND " + home + ")"
	}
	return cond
}
