package web

import (
	"context"
	"sort"
	"strings"
)

// Ansichtsrecht in der Abteilung für Störungen, Tickets, Aufgaben und Wartung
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
}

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
	lits := make([]string, 0, len(deps))
	for _, d := range deps {
		if bareUUIDRe.MatchString(d) {
			lits = append(lits, "'"+d+"'")
		}
	}
	if len(lits) == 0 {
		return involved
	}
	in := strings.Join(lits, ",")
	return "(" + alias + ".infrastructure_id IN (SELECT infrastructure_id FROM infrastructure_department WHERE department_id IN (" + in + "))" +
		" OR " + alias + ".assigned_group_id IN (SELECT id FROM user_groups WHERE department_id IN (" + in + "))" +
		// abteilungslos: weder Anlage noch Gruppe mit Abteilung. Als NOT IN (einmal gelesen), nicht je
		// Zeile – infrastructure_department ist rekursiv, mit NOT EXISTS dauert die Liste Sekunden.
		" OR ((" + alias + ".infrastructure_id IS NULL OR " + alias + ".infrastructure_id NOT IN (SELECT infrastructure_id FROM infrastructure_department WHERE infrastructure_id IS NOT NULL))" +
		" AND (" + alias + ".assigned_group_id IS NULL OR " + alias + ".assigned_group_id NOT IN (SELECT id FROM user_groups WHERE department_id IS NOT NULL)))" +
		" OR " + involved + ")"
}

// limitsSight: grenzen Rollen-Abteilung oder Bau-Sperre die Sicht ein? Eine Sicht nur mit
// Ansichtsrechten (All, nichts gesperrt) tut das nicht – Projekte ohne Anlage blieben sonst verborgen.
func (s *deptScope) limitsSight() bool {
	return s != nil && (!s.All || s.Broken || len(s.Blocked) > 0)
}

// viewCond: die Ansichtsrecht-Bedingung der Sicht ("" = keine). Mitglieder eines Projekts sehen die
// Vorgänge ihrer Anlagen im Bau wie Beteiligte (Projektmodus-Entwurf 4.2), auch ohne Ansichtsrecht.
func (s *deptScope) viewCond(kind, alias string) string {
	if s == nil {
		return ""
	}
	cond := s.Views.cond(s.UserID, kind, alias)
	if cond == "" {
		return ""
	}
	member := make([]string, 0, len(s.Member))
	for _, m := range s.Member {
		if bareUUIDRe.MatchString(m) {
			member = append(member, "'"+m+"'")
		}
	}
	if len(member) == 0 {
		return cond
	}
	return "(" + cond + " OR " + alias + ".infrastructure_id IN (" + strings.Join(member, ",") + "))"
}
