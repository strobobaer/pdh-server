package rbac

import "strings"

// Ohne zweiten Faktor wirken nur die Rechte in der eigenen Stammabteilung (Entwurf Zwei-Faktor, 0.82.466).
//
// Eine so beschränkte Sitzung trägt eine markierte Rolle: Limit(rolle, stammabteilung). Alle Rechteprüfungen laufen
// über Scope und sind damit ohne weiteres Zutun beschränkt; Vergleiche „Rolle == admin“ greifen nicht (streng),
// Rang 0 (verwaltet niemanden). Die Marke wird nie gespeichert (BaseRole beim Schreiben).

const limitMark = "|1f|"

// Limit markiert die Rolle als beschränkt auf die Stammabteilung home ("" = keine).
func Limit(roleKey, home string) string {
	if IsLimited(roleKey) {
		return roleKey
	}
	return roleKey + limitMark + home
}

// IsLimited: trägt die Rolle die Marke?
func IsLimited(roleKey string) bool { return strings.Contains(roleKey, limitMark) }

// BaseRole: die Rolle ohne Marke.
func BaseRole(roleKey string) string {
	base, _, _ := strings.Cut(roleKey, limitMark)
	return base
}

// limitedAreas: Bereiche, deren Rechte Datensätze mit Abteilung betreffen. Positivliste: Was hier fehlt, wirkt ohne
// zweiten Faktor nicht (Benutzer, Rollen, Server, Sicherung, Schnittstellen-Sonderrechte und alles Neue).
var limitedAreas = map[string]bool{
	"absences": true, "app": true, "attendance": true, "bereich": true, "bm": true, "calendar": true, "chat": true,
	"completion": true, "design": true, "downtime": true, "due": true, "energy": true, "equipment": true,
	"esppdh": true, "export": true, "faults": true, "forms": true, "gauges": true, "hmi": true,
	"infrastructure": true, "inventory": true, "it": true, "kvp": true, "lab": true, "leitstand": true,
	"legal": true, "maintenance": true, "mcp": true, "messenger": true, "ms": true, "printers": true,
	"procurement": true, "profile": true, "projects": true, "protocols": true, "screensaver": true, "setup": true,
	"shifts": true, "statistics": true, "tasks": true, "terminal": true, "tickets": true, "timetracking": true,
	"trainings": true, "work": true,
}

// limitedDenied: Verwaltungsrechte innerhalb dieser Bereiche.
var limitedDenied = map[string]bool{
	"app.admin": true, "mcp.admin": true, "mcp.setup": true, "mcp.read_external": true, "messenger.admin": true,
	"messenger.setup": true, "messenger.block": true,
}

// limitedExtra: Rechte außerhalb der Bereiche, die bleiben (Schnellanmeldung am Terminal).
var limitedExtra = map[string]bool{"system.override": true}

// limitedOwn: gelten auch ohne Stammabteilung – Eigenes und was ohne Abteilung für jeden gilt.
var limitedOwn = map[string]bool{"chat.use": true, "app.use": true, "absences.request": true, "messenger.use": true}

func limitedMay(perm string) bool {
	if limitedExtra[perm] {
		return true
	}
	area, _, _ := strings.Cut(perm, ".")
	return limitedAreas[area] && !limitedDenied[perm]
}

func ownPerm(perm string) bool {
	return limitedOwn[perm] || strings.HasPrefix(perm, "bereich.") || strings.HasPrefix(perm, "profile.")
}

// restrict (unter s.mu): das berechnete Recht auf die Stammabteilung schneiden.
func (s *Service) restrictLocked(perm, home string, all bool, depts []string) (bool, []string) {
	if !limitedMay(perm) || (!all && len(depts) == 0) {
		return false, nil
	}
	if home == "" {
		if ownPerm(perm) {
			return false, []string{noDepartment}
		}
		return false, nil
	}
	if all {
		return false, []string{home}
	}
	var out []string
	for _, d := range depts {
		switch {
		case s.belowLocked(d, home):
			out = append(out, d)
		case s.belowLocked(home, d):
			out = append(out, home)
		}
	}
	return false, out
}

// noDepartment: Kennung, die keine Abteilung ist – „Recht vorhanden, aber nirgends in einer Abteilung“.
const noDepartment = "00000000-0000-0000-0000-000000000000"

// belowLocked: liegt dept in root (oder ist es root)?
func (s *Service) belowLocked(dept, root string) bool {
	seen := map[string]bool{}
	for d := dept; d != "" && !seen[d]; d = s.deptParent[d] {
		seen[d] = true
		if d == root {
			return true
		}
	}
	return false
}
