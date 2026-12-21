package web

import "context"

// Personenauswahlen für Aufträge (Zuständig, Zugewiesen, Verantwortlich, Wer war
// dabei?) zeigen zuerst nur die Instandhaltung; alle anderen erst mit „Alle
// Abteilungen anzeigen“. Die eine Regel dafür: Zur Instandhaltung gehört, wessen
// Abteilung oder eine übergeordnete Abteilung zur Einstellung
// completion.departments passt (Core-Einstellungen). Gefiltert wird nur die
// Anzeige (web/static/ui/pdh-team.js, Vorlage widgets/team_all.gohtml) – der
// Server nimmt weiterhin jede Person an.

type teamDept struct{ name, parent string }

// teamDeptSet: Abteilungen, die selbst oder über eine übergeordnete passen.
func teamDeptSet(depts map[string]teamDept, wanted []string) map[string]bool {
	return teamDeptSetBy(depts, wanted, false)
}

// teamDeptSetBy: wie teamDeptSet; mit exact=true muss der Abteilungsname (oder der einer übergeordneten) genau einem
// Begriff entsprechen (ohne Groß-/Kleinschreibung) statt ihn nur zu enthalten.
func teamDeptSetBy(depts map[string]teamDept, wanted []string, exact bool) map[string]bool {
	out := map[string]bool{}
	for id := range depts {
		seen := map[string]bool{} // Schutz vor Kreisen in den Stammdaten
		for cur := id; cur != "" && !seen[cur]; cur = depts[cur].parent {
			seen[cur] = true
			if (exact && deptEquals(depts[cur].name, wanted)) || (!exact && deptMatches(depts[cur].name, wanted)) {
				out[id] = true
				break
			}
		}
	}
	return out
}

// teamMembers: Kennungen aller Personen, die zur Instandhaltung gehören.
func (h *Handler) teamMembers(ctx context.Context, wanted []string) (map[string]bool, error) {
	return h.teamMembersBy(ctx, wanted, false)
}

// teamMembersBy: wie teamMembers; mit strict=true zählt nur die Abteilung über ihre Kennung (users.department_id) und
// nur bei genau passendem Namen (kein Teilstring, kein Freitext – strenge Regel des QR-Fertigmeldens, scan_jump.go).
func (h *Handler) teamMembersBy(ctx context.Context, wanted []string, strict bool) (map[string]bool, error) {
	rows, err := h.db.Query(ctx, `SELECT id::text, name, COALESCE(parent_id::text, '') FROM departments`)
	if err != nil {
		return nil, err
	}
	depts := map[string]teamDept{}
	for rows.Next() {
		var id string
		var d teamDept
		if err := rows.Scan(&id, &d.name, &d.parent); err != nil {
			rows.Close()
			return nil, err
		}
		depts[id] = d
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	ok := teamDeptSetBy(depts, wanted, strict)
	urows, err := h.db.Query(ctx, `SELECT id::text, COALESCE(department_id::text, ''), COALESCE(department, '') FROM users`)
	if err != nil {
		return nil, err
	}
	defer urows.Close()
	out := map[string]bool{}
	for urows.Next() {
		var id, deptID, text string
		if err := urows.Scan(&id, &deptID, &text); err != nil {
			return nil, err
		}
		if ok[deptID] || (!strict && deptMatches(text, wanted)) {
			out[id] = true
		}
	}
	return out, urows.Err()
}

// markTeam kennzeichnet Personen außerhalb der Instandhaltung (Other). Gehört
// niemand dazu (Abteilungen nicht gepflegt), sind alle gekennzeichnet – die
// Oberfläche zeigt dann alle und sagt das am Haken. Lässt sich die Regel nicht
// lesen, bleibt die Liste ungekennzeichnet (alle sichtbar).
func (h *Handler) markTeam(ctx context.Context, opts []UserOption) []UserOption {
	if h.db == nil {
		return opts
	}
	members, err := h.teamMembers(ctx, h.completionDepartments(ctx))
	if err != nil {
		return opts
	}
	for i := range opts {
		opts[i].Other = !members[opts[i].ID]
	}
	return opts
}

// assigneeOptions: userOptions für Auswahlen, mit denen Arbeit zugewiesen wird.
func (h *Handler) assigneeOptions(ctx context.Context) []UserOption {
	return h.markTeam(ctx, h.userOptions(ctx))
}

// teamOthers: Kennungen der Auswahl außerhalb der Instandhaltung (Schwellwerte).
func (h *Handler) teamOthers(ctx context.Context, choices []ThresholdChoice) map[string]bool {
	opts := make([]UserOption, len(choices))
	for i, c := range choices {
		opts[i] = UserOption{ID: c.Value}
	}
	out := map[string]bool{}
	for _, o := range h.markTeam(ctx, opts) {
		if o.Other {
			out[o.ID] = true
		}
	}
	return out
}
