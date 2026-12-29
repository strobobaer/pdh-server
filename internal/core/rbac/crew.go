package rbac

import "strings"

// Team-Gerät (PDH-App, 0.82.495): Mehrere Personen arbeiten gemeinsam an einem Telefon. Es gilt nur, was alle dürfen.
//
// Die Rolle der handelnden Person trägt dann die übrigen Mitglieder: WithCrew(rolle, mitglieder). Wie bei der Marke aus
// twofa.go laufen alle Rechteprüfungen über Scope und schneiden dort die Rechte aller Mitglieder; Vergleiche
// „Rolle == admin“ greifen nicht (streng). Die Marke wird nie gespeichert (BaseRole beim Schreiben).

const (
	crewMark = "|team|"
	crewSep  = ";"
)

// CrewMember: ein weiteres Mitglied mit seiner wirksamen Rolle (auch ohne zweiten Faktor beschränkt).
type CrewMember struct{ UserID, Role string }

// WithCrew hängt die übrigen Mitglieder an die Rolle. Ohne weitere Mitglieder bleibt sie unverändert.
func WithCrew(roleKey string, others []CrewMember) string {
	if len(others) == 0 || strings.Contains(roleKey, crewMark) {
		return roleKey
	}
	parts := make([]string, len(others))
	for i, m := range others {
		parts[i] = m.UserID + "=" + m.Role
	}
	return roleKey + crewMark + strings.Join(parts, crewSep)
}

// SplitCrew: die eigene Rolle ohne Team und die übrigen Mitglieder (nil = kein Team).
func SplitCrew(roleKey string) (own string, others []CrewMember) {
	own, list, ok := strings.Cut(roleKey, crewMark)
	if !ok {
		return roleKey, nil
	}
	for _, p := range strings.Split(list, crewSep) {
		id, role, _ := strings.Cut(p, "=")
		others = append(others, CrewMember{UserID: id, Role: role})
	}
	return own, others
}

// scopeCrew: die Rechte aller Mitglieder geschnitten.
func (s *Service) scopeCrew(userID, own string, others []CrewMember, perm string) (all bool, departments []string) {
	all, departments = s.Scope(userID, own, perm)
	for _, m := range others {
		if !all && len(departments) == 0 {
			return false, nil
		}
		if m.UserID == "" { // unlesbar: kein Recht
			return false, nil
		}
		a, d := s.Scope(m.UserID, m.Role, perm)
		all, departments = s.intersect(all, departments, a, d)
	}
	return all, departments
}

// intersect: Abteilungen (jeweils samt Unterabteilungen), die in beiden Mengen liegen.
func (s *Service) intersect(all bool, depts []string, all2 bool, depts2 []string) (bool, []string) {
	switch {
	case all && all2:
		return true, nil
	case all:
		return false, depts2
	case all2:
		return false, depts
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []string
	seen := map[string]bool{}
	add := func(d string) {
		if !seen[d] {
			seen[d] = true
			out = append(out, d)
		}
	}
	for _, a := range depts {
		for _, b := range depts2 {
			switch {
			case s.belowLocked(a, b):
				add(a)
			case s.belowLocked(b, a):
				add(b)
			}
		}
	}
	return false, out
}
