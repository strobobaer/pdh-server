package web

// Drei Reiter im Bereich Verwaltung (Baum und Detail – Paket 3b, Aufgabe 22; Entwurf
// docs/superpowers/specs/2026-12-08-verwaltung-reiter-tailnet-design.md, Teil A):
// statt je einem Reiter für jede der rund 24 Verwaltungsseiten gibt es nur
//
//	Systemeinstellungen   → /core/settings (aktiv auf jeder Seite des Einstellbaums)
//	Benutzer & Abteilungen → /users (aktiv auf Benutzerliste, Person, Abteilungen & Gruppen, Organigramm)
//	Rollen & Rechte        → /admin/roles
//
// Ein Reiter erscheint nur, wenn mindestens eine Seite seines Baums für die Person sichtbar ist
// (b.Rail.Tabs enthält nur sichtbare Einträge). Die übrigen Seiten bleiben Mitglied des Bereichs
// (Bereichsleiste, Favoriten, Strg+K, Schnellstart, Firmenvorgabe); nur ihr Reiter entfällt. Die
// Funktionen der offenen Seite stehen unter dem aktiven Reiter. Das Band „Einstellungen“
// (areaSettings) bleibt unverändert. Nur im neuen Rahmen – der klassische hat keine Reiter.

const (
	verwTabSystem = "verw-system"
	verwTabPeople = "verw-people"
	verwTabRoles  = "verw-roles"
)

// verwTabOf: zu welchem der drei Reiter gehört ein Menüeintrag der Verwaltung?
func verwTabOf(key string) string {
	switch key {
	case "users", "orgunits", "orgchart":
		return verwTabPeople
	case "roles":
		return verwTabRoles
	}
	return verwTabSystem
}

// verwaltungTabs baut die drei Reiter aus den sichtbaren Einträgen des Bereichs (b.Rail.Tabs);
// pa sind die Funktionen der offenen Seite. Zweiter Rückgabewert: ein Reiter trägt die Gruppen
// der Seite (sonst greift der Rückfall „seite“ in ribbonFor).
func verwaltungTabs(b *BaseData, pa pageActs) ([]ribbonTab, bool) {
	l := func(s string) string { return tr(b.Lang, s) }
	first := map[string]navItem{}
	for _, it := range b.Rail.Tabs {
		t := verwTabOf(it.Key)
		if _, ok := first[t]; !ok || (it.Key == "users" && t == verwTabPeople) || (it.Key == "core" && t == verwTabSystem) {
			first[t] = it
		}
	}
	active := ""
	switch {
	case b.People != nil && b.People.Kind == "roles":
		active = verwTabRoles
	case b.People != nil:
		active = verwTabPeople
	case b.Settings != nil:
		active = verwTabSystem
	default:
		for _, it := range b.Rail.Tabs {
			if it.Page != "" && it.Page == b.Page {
				active = verwTabOf(it.Key)
				break
			}
		}
	}
	var tabs []ribbonTab
	carried := false
	for _, def := range []struct{ key, label string }{
		{verwTabSystem, l("Systemeinstellungen")}, {verwTabPeople, l("Benutzer & Abteilungen")}, {verwTabRoles, l("Rollen & Rechte")},
	} {
		it, ok := first[def.key]
		if !ok {
			continue
		}
		t := ribbonTab{Key: def.key, Label: def.label, Href: it.Href, Band: true, External: it.External}
		if def.key == active {
			t.Page, t.Selected, t.Groups = true, true, pa.Band
			carried = true
		}
		tabs = append(tabs, t)
	}
	return tabs, carried
}
