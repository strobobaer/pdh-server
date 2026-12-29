package rbac

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"
)

// Zusatzrolle (0.82.306, Entwurf 2026-12-21-zusatzrolle-keyuser-design.md): neben der normalen Rolle trägt eine Person
// eine zweite – „keyuser“ oder „admin“ (users.extra_role, Migration 430). Beide gelten zusammen mit der normalen Rolle.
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

// extraAdminAllowed: die ERLAUBNISLISTE des Zusatz-Administrators – nur diese Rechte der Abteilungsarbeit (Lesen und
// Tätigkeiten an Datensätzen, die zu einer Abteilung gehören) bekommt er, und nur in seiner Stammabteilung samt
// Unterabteilungen (plus kurz freigegebene Abteilungen, siehe ExtraGrantDept). Alles andere – Systemfunktionen,
// firmenweite Stammdaten und Einstellungen, Schnittstellen, Außenwirkung, Bereichsadministratoren des Systems und
// jedes künftig neu angelegte Recht – fehlt ihm automatisch, auch nach einer Kennwort-Freigabe. Ein neues Recht der
// Abteilungsarbeit wird hier ausdrücklich eingetragen; TestExtraAdminAllowlistNoSystemFunctions wacht nur darüber,
// dass nie ein Systemrecht auf die Liste gerät (ein vergessener Eintrag sperrt, er öffnet nichts).
var extraAdminAllowed = map[string]bool{}

func init() {
	for _, k := range []string{
		// Benutzerverwaltung: nur im eigenen Abteilungsbaum (Web-Paket: extra_role_guard.go); keine Rollen, kein Systembenutzer
		"system.manage_users",
		// Aufgaben, Projekte, Tickets, Störungen, Wartung, KVP, Vorgänge
		"tasks.view", "tasks.edit", "tasks.reopen", "tasks.planned", "tickets.planned", "faults.planned", "tasks.admin", "projects.view", "projects.edit", "projects.admin",
		"tickets.view", "tickets.edit", "tickets.reopen", "tickets.resolve", "tickets.admin",
		"faults.view", "faults.edit", "faults.reopen", "faults.resolve", "faults.admin",
		"maintenance.view", "maintenance.edit", "maintenance.complete", "maintenance.reopen", "maintenance.admin",
		"kvp.view", "kvp.manage", "kvp.admin", "work.board_move",
		// Anlagen, Stillstände, Rüsten
		"infrastructure.view", "infrastructure.edit", "infrastructure.readings", "infrastructure.obligations", "infrastructure.watch",
		"infrastructure.construction", "infrastructure.admin", "equipment.view", "equipment.admin", "downtime.view", "downtime.edit", "downtime.reopen", "downtime.admin",
		"setup.view", "setup.edit", "setup.reopen", "setup.admin", "hmi.view", "hmi.control",
		// Lager, Messmittel, Labor, Beschaffung, Betriebsmittel (ohne die firmenweiten Verwaltungsrechte)
		"inventory.view", "inventory.create", "inventory.edit", "inventory.bom", "inventory.book", "inventory.audit",
		"gauges.view", "gauges.edit", "gauges.issue", "gauges.calibrate",
		"tooling.view", "tooling.change", "tooling.sharpen", "tooling.retire", "tooling.edit",
		"lab.view", "lab.edit", "lab.request", "lab.test", "lab.release",
		"procurement.view", "procurement.kanban", "procurement.order", "procurement.purchase", "procurement.receive",
		"bm.issue", "bm.order", "bm.approve",
		// Schichten und Abwesenheit
		"shifts.view", "shifts.edit", "shifts.duties", "absences.request", "absences.view_all", "absences.approve",
		// Protokolle, Formulare, Managementsysteme, IT (nur Datensätze), Drucken, Auswertung
		"protocols.view", "protocols.create", "protocols.release", "forms.view", "forms.create", "forms.print", "forms.release",
		"ms.view", "ms.edit", "ms.approve", "legal.view", "legal.edit", "it.view", "it.edit", "printers.use", "printers.pages",
		"calendar.view", "statistics.view", "energy.view", "chat.use",
		// Anzeige der Bereiche in der Seitenleiste (blenden nur aus)
		"bereich.anlagen", "bereich.betriebsmittel", "bereich.labor", "bereich.material", "bereich.messmittel", "bereich.planung", "bereich.vorgaenge", "bereich.wissen",
	} {
		extraAdminAllowed[k] = true
	}
}

// ExtraAdminAllowed: steht das Recht auf der Erlaubnisliste des Zusatz-Administrators?
func ExtraAdminAllowed(key string) bool { return extraAdminAllowed[key] }

// ExtraAdminDenied: gehört das Recht NICHT zur Abteilungsarbeit (Systemfunktion, firmenweit, Schnittstelle …)?
func ExtraAdminDenied(key string) bool { return !extraAdminAllowed[key] }

// RightsWithin: liegen alle Rechte (Rolle roleKey plus gewährte Einzelrechte der Person userID, "" = nur Rolle) im Bereich
// dessen, was der Handelnde selbst hat – überall, wo das Recht überall gilt, nur in eigenen Abteilungen, wo es an eine
// Abteilung gebunden ist? Gegen Kontoübernahme: Der Zusatz-Administrator ändert Kennwort, E-Mail und Rolle einer Person
// oder vergibt eine Rolle nur, wenn er damit nichts erreicht, was er nicht selbst darf.
func (s *Service) RightsWithin(actorID, actorRole, userID, roleKey string) bool {
	type pd struct{ perm, dept string }
	var need []pd
	s.mu.RLock()
	for p, d := range s.permCache[roleKey] {
		need = append(need, pd{p, d})
	}
	if userID != "" {
		for p, o := range s.userOverrides[userID] {
			if o.Granted {
				need = append(need, pd{p, o.Department})
			}
		}
	}
	s.mu.RUnlock()
	for _, n := range need {
		all, depts := s.Scope(actorID, actorRole, n.perm)
		if all {
			continue
		}
		if n.dept == "" || len(depts) == 0 || !s.HasPermissionInDepartment(actorID, actorRole, n.perm, []string{n.dept}) {
			return false
		}
	}
	return true
}

// Kurze Freigaben fremder Abteilungen (Kennwort-Fenster): Person → Abteilung → Ablauf. Sie erweitern nur die Abteilungen
// der erlaubten Rechte, nie die Liste selbst. Die Freigabe der Sitzung prüft weiter das Web-Paket je Datensatz.
var extraGrants = struct {
	sync.Mutex
	m map[string]map[string]time.Time
}{m: map[string]map[string]time.Time{}}

// ExtraGrantDept: der Person bis zum Ablauf die erlaubten Rechte auch in dieser Abteilung geben.
func ExtraGrantDept(uid, dept string, until time.Time) {
	if uid == "" || dept == "" {
		return
	}
	extraGrants.Lock()
	defer extraGrants.Unlock()
	if extraGrants.m[uid] == nil {
		extraGrants.m[uid] = map[string]time.Time{}
	}
	extraGrants.m[uid][dept] = until
}

// ExtraRevokeGrants: alle kurzen Freigaben der Person entfernen.
func ExtraRevokeGrants(uid string) {
	extraGrants.Lock()
	delete(extraGrants.m, uid)
	extraGrants.Unlock()
}

func extraGrantedDepts(uid string) []string {
	extraGrants.Lock()
	defer extraGrants.Unlock()
	var out []string
	for d, until := range extraGrants.m[uid] {
		if time.Now().Before(until) {
			out = append(out, d)
		} else {
			delete(extraGrants.m[uid], d)
		}
	}
	return out
}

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
	reload := func() {
		defer s.extrasBusy.Store(false)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		started := time.Now().UnixNano()
		m, err := s.repo.loadExtraRoles(ctx)
		if err != nil {
			// Fail-closed: Lesefehler → die Zusatzrollen ruhen, bis das Lesen wieder gelingt (nie ein veralteter Stand).
			m = nil
		}
		s.mu.Lock()
		if s.extrasStamp.Load() < started { // ein vollständiges Neuladen währenddessen gewinnt
			s.extras = m
			s.extrasStamp.Store(started)
		}
		s.mu.Unlock()
	}
	if time.Since(time.Unix(0, last)) > extrasPauseAge {
		reload() // nach einer Pause sofort und vor der Prüfung neu lesen (nie mit einem alten Stand entscheiden)
		return
	}
	go reload()
}

// extrasPauseAge: ist der Stand älter, wartet der Zugriff auf das Neulesen, statt mit dem alten Stand zu entscheiden.
const extrasPauseAge = 30 * time.Second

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
//
// requested ist das ursprünglich geprüfte Recht (permissionKey kann ein abgeleitetes sein, z. B. das Bereichsadmin-Recht):
// Der Administrator bekommt es nur, wenn BEIDE auf der Erlaubnisliste stehen – so öffnet „infrastructure.admin“ nie
// „infrastructure.cyber“. Ergebnis: nie „überall“, sondern die Stammabteilung (samt Unterabteilungen, das lösen die
// Verbraucher auf) und die kurz freigegebenen Abteilungen.
func (s *Service) extraAdds(userID, permissionKey, requested string) (depts []string) {
	e, ok := s.extras[userID]
	if !ok || userID == "" {
		return nil
	}
	switch e.Kind {
	case ExtraAdmin:
		if e.Dept == "" || !extraAdminAllowed[permissionKey] || !extraAdminAllowed[requested] {
			return nil
		}
		// Nur Rechte, die die Rolle „admin“ überall hat (ein Recht mit Abteilung dort wird nicht erweitert).
		if d, ok := s.permCache["admin"][permissionKey]; ok && d == "" {
			return append([]string{e.Dept}, extraGrantedDepts(userID)...)
		}
	case ExtraKeyuser:
		i := strings.IndexByte(permissionKey, '.')
		if i <= 0 || notInAreaAdmin[permissionKey] || e.Dept == "" {
			return nil
		}
		for _, a := range e.Areas {
			if a == permissionKey[:i] && !extraAreaDeny[a] {
				return []string{e.Dept}
			}
		}
	}
	return nil
}
