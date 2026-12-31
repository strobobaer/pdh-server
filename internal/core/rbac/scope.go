package rbac

import "strings"

// Rechte auf Abteilungsebene und Bereichsadministratoren.
//
// Jedes Recht gilt entweder in allen Abteilungen oder nur in einer Abteilung
// samt Unterabteilungen (role_permissions.department_id bzw.
// user_permissions.department_id, Migration 147). Das Recht
// „<bereich>.admin“ (z. B. faults.admin) schließt alle Rechte des Bereichs
// ein (faults.view, faults.edit, …) – in seiner Abteilung bzw. überall.

// Override: Einzelberechtigung eines Benutzers. Ein Verbot gilt überall,
// eine Erlaubnis in Department ("" = in allen Abteilungen).
type Override struct {
	Granted    bool
	Department string
}

// notInAreaAdmin: Rechte, die der Bereichsadministrator ausdrücklich NICHT einschließt.
// services.terminal ist Hostzugriff (Shell auf dem Server) – es gibt ihn nur einzeln und nur
// überall (Terminal zum Linux-Host, Migration 393). forms.slides (Folien des Infobildschirms gestalten, D6) wird nur
// ausdrücklich vergeben: der Formular-Administrator (forms.admin) schließt es nicht ein.
// mcp.setup (KI-Zugang „Einrichten“) ebenso: nur ausdrücklich, nicht über mcp.admin.
//
// mcp.read_external (Daten gehen an den KI-Anbieter, Rechte-Hierarchie 10c): wer es bisher über mcp.admin
// hatte, bekommt es per Migration 422 ausdrücklich.
//
// tooling.cost_view (Arbeitszeit in Euro, Migration 690) lässt den Stundensatz erkennen: Wer Werkzeuge verwaltet, soll ihn
// nicht nebenbei sehen.
var notInAreaAdmin = map[string]bool{"services.terminal": true, "forms.slides": true, "mcp.read_external": true, "mcp.setup": true, "tooling.cost_view": true}

// AreaAdminKey: das Bereichsadministrator-Recht, das permissionKey
// einschließt ("" = keins, z. B. für die Admin-Rechte selbst).
func AreaAdminKey(permissionKey string) string {
	i := strings.IndexByte(permissionKey, '.')
	if i <= 0 || strings.HasSuffix(permissionKey, ".admin") || notInAreaAdmin[permissionKey] {
		return ""
	}
	return permissionKey[:i] + ".admin"
}

// Scope: wo ein Benutzer ein Recht hat – überall (all) oder in den
// genannten Abteilungen (jeweils samt Unterabteilungen). Eine
// Einzelberechtigung hat Vorrang vor der Rolle; das Bereichsadministrator-
// Recht kommt hinzu. userID "" prüft nur die Rolle.
func (s *Service) Scope(userID, roleKey, permissionKey string) (all bool, departments []string) {
	if own, others := SplitCrew(roleKey); others != nil { // Team-Gerät: nur was alle dürfen (crew.go)
		return s.scopeCrew(userID, own, others, permissionKey)
	}
	if base, home, limited := strings.Cut(roleKey, limitMark); limited { // ohne zweiten Faktor (twofa.go)
		all, departments = s.Scope(userID, base, permissionKey)
		s.mu.RLock()
		defer s.mu.RUnlock()
		return s.restrictLocked(permissionKey, home, all, departments)
	}
	s.touchExtras()
	s.mu.RLock()
	defer s.mu.RUnlock()
	switch s.hierMode {
	case HierarchyOn:
		return s.scopeCalc(userID, roleKey, permissionKey, true)
	case HierarchyReport:
		all, departments = s.scopeCalc(userID, roleKey, permissionKey, false)
		if _, ok := impliedBy[permissionKey]; ok {
			nAll, nDepts := s.scopeCalc(userID, roleKey, permissionKey, true)
			if widens(all, departments, nAll, nDepts) {
				s.reportWiden(userID, roleKey, permissionKey)
			}
		}
		return all, departments
	}
	return s.scopeCalc(userID, roleKey, permissionKey, false)
}

// scopeCalc rechnet Scope ohne Sperre (der Aufrufer hält s.mu). hier = Rechte-Hierarchie einrechnen:
// die Tätigkeitsrechte, die permissionKey einschließen, zählen mit; ein Verbot von permissionKey
// an der Person geht allem vor.
func (s *Service) scopeCalc(userID, roleKey, permissionKey string, hier bool) (all bool, departments []string) {
	add := func(key string) {
		if all {
			return
		}
		if o, ok := s.userOverrides[userID][key]; ok && userID != "" {
			if !o.Granted {
				return
			}
			if o.Department == "" {
				all = true
				return
			}
			departments = append(departments, o.Department)
			return
		}
		if dept, ok := s.permCache[roleKey][key]; ok {
			if dept == "" {
				all = true
				return
			}
			departments = append(departments, dept)
		}
		// Zusatzrolle (extra.go): zählt nur ohne ausdrückliche Einzelberechtigung zu diesem Recht (die steht oben vorn).
		departments = append(departments, s.extraAdds(userID, key, permissionKey)...)
	}
	add(permissionKey)
	// ein ausdrückliches Verbot des Einzelrechts gilt auch gegen den Bereichsadmin und gegen jede Ableitung
	if !s.deniedLocked(userID, permissionKey) {
		if admin := AreaAdminKey(permissionKey); admin != "" {
			add(admin)
		}
		if hier {
			for _, k := range impliedBy[permissionKey] {
				add(k)
			}
		}
	}
	if all {
		departments = nil
	}
	return all, departments
}

// Denied: hat der Benutzer für dieses Recht ein ausdrückliches Einzelverbot? Ein Verbot gilt
// vor jedem Einschluss (z. B. „erstellen schließt lesen ein“).
func (s *Service) Denied(userID, permissionKey string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	o, ok := s.userOverrides[userID][permissionKey]
	return ok && userID != "" && !o.Granted
}

// HasPermissionInDepartment: hat der Benutzer das Recht für einen Datensatz
// der genannten Abteilungen? Datensätze ohne Abteilung gelten – wie bei der
// Sichtbarkeit – für alle, die das Recht irgendwo haben.
func (s *Service) HasPermissionInDepartment(userID, roleKey, permissionKey string, recordDepartments []string) bool {
	all, depts := s.Scope(userID, roleKey, permissionKey)
	if all {
		return true
	}
	if len(depts) == 0 {
		return false
	}
	if len(recordDepartments) == 0 {
		return true
	}
	for _, rd := range recordDepartments {
		if s.inAnyDepartment(rd, depts) {
			return true
		}
	}
	return false
}

// inAnyDepartment: liegt dept in einer der Abteilungen (oder darunter)?
func (s *Service) inAnyDepartment(dept string, roots []string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	seen := map[string]bool{}
	for d := dept; d != "" && !seen[d]; d = s.deptParent[d] {
		seen[d] = true
		for _, r := range roots {
			if r == d {
				return true
			}
		}
	}
	return false
}
