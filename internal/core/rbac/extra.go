package rbac

import (
	"context"
	"sort"
	"strings"
	"time"
)

// Zusatzrolle (0.82.306, Entwurf 2026-12-21-zusatzrolle-keyuser-design.md): neben der normalen Rolle trägt eine Person
// eine zweite – „keyuser“ oder „admin“ (users.extra_role, Migration 429). Beide gelten zusammen mit der normalen Rolle.
//
//   - Keyuser: die Bereichsadministrator-Rechte (<bereich>.admin und damit alle Rechte des Bereichs) der gewählten
//     Bereiche, nur in der Abteilung der Person samt Unterabteilungen. Keine Systemrechte, keine Rechtevergabe.
//   - Administrator: alle Rechte der Rolle „admin“. Die Abteilungsgrenze (Stammabteilung, Kennwortabfrage außerhalb)
//     setzt das Web-Paket durch (admin_home*.go) – unabhängig vom Schalter rights.admin_home.
//
// Die Zusatzrolle zählt nur, solange die Person aktiv ist und users.department_id noch die Abteilung der Vergabe ist
// (der Lader prüft es, eine Datenbankauslösung entzieht sie beim Wechsel). Alles Unklare gilt als „keine Zusatzrolle“.

// Zusatzrollen (Werte von users.extra_role).
const (
	ExtraKeyuser = "keyuser"
	ExtraAdmin   = "admin"
)

// ExtraRole: die geladene Zusatzrolle einer Person.
type ExtraRole struct {
	Kind  string   // ExtraKeyuser | ExtraAdmin
	Dept  string   // Abteilung der Person (= Abteilung der Vergabe)
	Areas []string // Bereiche des Keyusers (Präfix vor dem Punkt, z. B. "faults")
}

// extraAreaDeny: Bereiche, die nie an einen Keyuser gehen (Außenwirkung beziehungsweise Zugriff auf den Server).
// Dazu zählen alle Bereiche, deren Rechte ohne Datensatz geprüft werden (h.hasPerm genügt jede Abteilung) und so
// über die Abteilung hinaus wirken würden, sowie Systembereiche. Im Zweifel gesperrt (0.82.306).
var extraAreaDeny = map[string]bool{
	"mcp": true, "services": true, "sync": true, "datanet": true, "devices": true, "esppdh": true,
	"app": true, "directory": true, "leitstand": true, "it": true, "energy": true,
	"system": true, "security": true, "backup": true, "users": true,
}

// extraAdminDenyPrefixes / extraAdminDenyKeys: Rechte, die der Zusatz-Administrator nie bekommt – Systemfunktionen ohne
// Abteilungsbezug. Dazu kommen alle Rechte der Kategorien in extraAdminDenyCategories (aus der Datenbank gelesen).
// Ausnahme extraAdminKeep: die Benutzerverwaltung (nur innerhalb seines Abteilungsbaums, siehe Web-Paket).
var (
	extraAdminDenyPrefixes   = []string{"system.", "services.", "mcp.", "security.", "backup."}
	extraAdminDenyKeys       = map[string]bool{"users.system": true, "devices.admin": true, "users.extra_role_admin": true, "users.extra_role_keyuser": true}
	extraAdminDenyCategories = map[string]bool{"System & Sicherheit": true, "Dienste": true, "KI-Zugang": true, "VPN": true, "Datennetz": true}
	extraAdminKeep           = map[string]bool{"system.manage_users": true}
)

// extraAdminDenied: bekommt der Zusatz-Administrator dieses Recht nicht? (category: Kategorie aus der Datenbank, "" = unbekannt)
func extraAdminDenied(key, category string) bool {
	if extraAdminKeep[key] {
		return false
	}
	if extraAdminDenyKeys[key] || extraAdminDenyCategories[category] {
		return true
	}
	for _, p := range extraAdminDenyPrefixes {
		if strings.HasPrefix(key, p) {
			return true
		}
	}
	return false
}

// loadExtraAdminDeny: die Rechte, die der Zusatz-Administrator nie bekommt (nach Kategorie und Namen).
func (r *Repository) loadExtraAdminDeny(ctx context.Context) (map[string]bool, error) {
	perms, err := r.ListPermissions(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, p := range perms {
		if extraAdminDenied(p.Key, p.Category) {
			out[p.Key] = true
		}
	}
	return out, nil
}

// ExtraAdminDenied: gehört das Recht zu den Systemfunktionen, die der Zusatz-Administrator nicht bekommt?
func ExtraAdminDenied(key string) bool { return extraAdminDenied(key, "") }

// extrasMaxAge: so alt darf der Stand der Zusatzrollen höchstens werden, bevor ein Zugriff ihn im Hintergrund neu liest
// (Sicherheitsnetz für Wege, die Abteilung oder Zusatzrolle ändern, ohne RefreshCache zu rufen, und für andere Server).
const extrasMaxAge = 3 * time.Second

// touchExtras: liest die Zusatzrollen im Hintergrund neu, wenn der Stand älter als extrasMaxAge ist.
func (s *Service) touchExtras() {
	if s.repo == nil || s.repo.db == nil {
		return
	}
	last := s.extrasStamp.Load()
	if last == 0 || time.Since(time.Unix(0, last)) < extrasMaxAge {
		return
	}
	if !s.extrasBusy.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer s.extrasBusy.Store(false)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		started := time.Now().UnixNano()
		m, err := s.repo.loadExtraRoles(ctx)
		if err != nil {
			return
		}
		s.mu.Lock()
		if s.extrasStamp.Load() < started { // ein vollständiges Neuladen währenddessen gewinnt
			s.extras = m
			s.extrasStamp.Store(started)
		}
		s.mu.Unlock()
	}()
}

// ExtraAreaChoices: die Bereiche, aus denen ein Keyuser gewählt werden kann (jeder Bereich mit einem
// <bereich>.admin-Recht), mit Anzeigename aus dem Recht.
type ExtraAreaChoice struct{ Area, Label string }

// ExtraAreaChoices liest die wählbaren Bereiche aus den Rechten.
func (s *Service) ExtraAreaChoices(ctx context.Context) ([]ExtraAreaChoice, error) {
	perms, err := s.repo.ListPermissions(ctx)
	if err != nil {
		return nil, err
	}
	var out []ExtraAreaChoice
	for _, p := range perms {
		area, ok := strings.CutSuffix(p.Key, ".admin")
		if !ok || area == "" || strings.Contains(area, ".") || extraAreaDeny[area] {
			continue
		}
		out = append(out, ExtraAreaChoice{Area: area, Label: p.Label})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Label < out[j].Label })
	return out, nil
}

// ValidExtraArea: ist das ein wählbarer Bereich (nur Kleinbuchstaben, Ziffern, Unterstrich, nicht gesperrt)?
func ValidExtraArea(a string) bool {
	if a == "" || extraAreaDeny[a] {
		return false
	}
	for _, c := range a {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}

// loadExtraRoles: alle gültigen Zusatzrollen (aktiv, Abteilung unverändert, Art bekannt).
func (r *Repository) loadExtraRoles(ctx context.Context) (map[string]ExtraRole, error) {
	rows, err := r.db.Query(ctx, `
		SELECT id::text, extra_role, department_id::text, COALESCE(extra_role_areas, '{}')
		  FROM users
		 WHERE extra_role IS NOT NULL AND active AND department_id IS NOT NULL
		   AND extra_role_dept_id = department_id AND extra_role IN ('keyuser', 'admin') AND role::text <> 'admin'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]ExtraRole{}
	for rows.Next() {
		var id string
		var e ExtraRole
		if err := rows.Scan(&id, &e.Kind, &e.Dept, &e.Areas); err != nil {
			return nil, err
		}
		out[id] = e
	}
	return out, rows.Err()
}

// ExtraRoleOf: die Zusatzrolle der Person (ok = hat eine gültige).
func (s *Service) ExtraRoleOf(userID string) (ExtraRole, bool) {
	if userID == "" {
		return ExtraRole{}, false
	}
	s.touchExtras()
	s.mu.RLock()
	defer s.mu.RUnlock()
	e, ok := s.extras[userID]
	return e, ok
}

// IsExtraAdmin: trägt die Person die Zusatzrolle „Administrator“ (gültig, mit Stammabteilung)?
func (s *Service) IsExtraAdmin(userID string) bool {
	e, ok := s.ExtraRoleOf(userID)
	return ok && e.Kind == ExtraAdmin
}

// extraAdds: Zusatzrolle der Person → Abteilungen/„überall“ für dieses Recht (der Aufrufer hält s.mu).
// Administrator: die Rechte der Rolle „admin“. Keyuser: Rechte der gewählten Bereiche in der Abteilung der Person,
// nie die Rechte, die der Bereichsadministrator ausdrücklich nicht einschließt, und nie ein Recht ohne Bereich.
func (s *Service) extraAdds(userID, permissionKey string) (all bool, dept string) {
	e, ok := s.extras[userID]
	if !ok || userID == "" {
		return false, ""
	}
	switch e.Kind {
	case ExtraAdmin:
		// Systemfunktionen ohne Abteilungsbezug bleiben den Administratoren vorbehalten. Ist die Sperrliste nicht
		// geladen (kein RefreshCache), gilt nur die Namensregel – nie „alles erlaubt“.
		if s.extraDeny[permissionKey] || extraAdminDenied(permissionKey, "") {
			return false, ""
		}
		if d, ok := s.permCache["admin"][permissionKey]; ok {
			return d == "", d
		}
	case ExtraKeyuser:
		i := strings.IndexByte(permissionKey, '.')
		if i <= 0 || notInAreaAdmin[permissionKey] || e.Dept == "" {
			return false, ""
		}
		for _, a := range e.Areas {
			if a == permissionKey[:i] && !extraAreaDeny[a] {
				return false, e.Dept
			}
		}
	}
	return false, ""
}
