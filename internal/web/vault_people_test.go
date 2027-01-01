package web

import (
	"strings"
	"testing"
	"time"

	"pdh/internal/core/vaultpeople"
)

func vpTime(d time.Duration) *time.Time { t := time.Now().Add(-d); return &t }
func vpInt(n int) *int                  { return &n }

func vpActs(p vaultPerson, manage, admin bool) string {
	var on []string
	owner := ""
	if !admin {
		owner = "nein"
	}
	for _, a := range vaultActs(p, manage, admin, owner) {
		if a.Why == "" {
			on = append(on, a.Key)
		}
	}
	return strings.Join(on, " ")
}

func TestVaultActs(t *testing.T) {
	ready := vaultPerson{RowID: "r", Person: "p", User: "p", May: true, ConsentAt: vpTime(time.Hour), Account: "a", Origin: "eingeladen", Enabled: true, Registered: true, TwoFA: true, Status: vpInt(2), Role: vpInt(2)}
	with := func(f func(*vaultPerson)) vaultPerson { p := ready; f(&p); return p }
	cand := vaultpeople.Cand{Account: "b", Email: "b@example.org"}
	for _, c := range []struct {
		name          string
		p             vaultPerson
		manage, admin string
	}{
		{"eingerichtet", ready, "abmelden sperren", "besitzer abmelden sperren zweiter-faktor"},
		{"ohne zweiten Faktor", with(func(p *vaultPerson) { p.TwoFA = false }), "abmelden sperren", "abmelden sperren"},
		{"wartet auf Bestätigung", with(func(p *vaultPerson) { p.Status = vpInt(1) }), "abmelden sperren", "abmelden sperren zweiter-faktor"},
		{"Administrator im Tresor", with(func(p *vaultPerson) { p.Role = vpInt(1) }), "", "besitzer abmelden sperren zweiter-faktor"},
		{"ohne Recht am Tresor", with(func(p *vaultPerson) { p.May = false }), "abmelden sperren", "abmelden sperren zweiter-faktor"},
		{"noch nichts", vaultPerson{May: true}, "", ""},
		{"nie benutzt", with(func(p *vaultPerson) { p.Registered, p.TwoFA, p.Status, p.Role = false, false, nil, nil }), "erneut sperren", "erneut sperren"},
		{"nie benutzt, in der Organisation", with(func(p *vaultPerson) { p.Registered, p.TwoFA, p.Status = false, false, vpInt(0) }), "sperren", "sperren"},
		{"zugeordnet, nie benutzt", with(func(p *vaultPerson) { p.Registered, p.TwoFA, p.Origin = false, false, "zugeordnet" }), "sperren", "sperren"},
		{"nie benutzt, Verwalter", with(func(p *vaultPerson) { p.Registered, p.TwoFA, p.Role = false, false, vpInt(1) }), "", "sperren"},
		{"Besitzer", with(func(p *vaultPerson) { p.Role = vpInt(0) }), "", "abmelden sperren zweiter-faktor"},
		{"ausgeschieden, nicht zugeordnet", vaultPerson{Gone: "weg", Cand: cand, Notes: []string{string(vaultpeople.NoteLoose)}}, "zuordnen", "zuordnen"},
		{"Konto einer ausgeschiedenen Person", vaultPerson{May: true, Cand: cand, Notes: []string{string(vaultpeople.NoteOld)}}, "", "uebernehmen"},
		{"fremdes Konto", vaultPerson{May: true, Cand: cand, Notes: []string{string(vaultpeople.NoteForeign)}}, "zuordnen", "zuordnen"},
		{"fremdes Konto, noch unbekannt", vaultPerson{May: true, Notes: []string{string(vaultpeople.NoteForeign)}}, "", ""},
		{"von Hand entzogen", with(func(p *vaultPerson) {
			p.Revoked, p.Notes, p.Status = "hand", []string{string(vaultpeople.NoteHand)}, vpInt(-126)
		}), "zurueck abmelden sperren", "zurueck abmelden sperren zweiter-faktor"},
		{"gesperrt, aktiv", with(func(p *vaultPerson) { p.Enabled, p.LockedAt = false, vpTime(time.Hour) }), "", "entsperren loeschen"},
		{"ausgeschieden", with(func(p *vaultPerson) { p.Enabled, p.LockedAt, p.Gone = false, vpTime(time.Hour), "im PDH deaktiviert" }), "", "loeschen"},
		{"ausgeschieden, 90 Tage", with(func(p *vaultPerson) {
			p.Enabled, p.LockedAt, p.Gone = false, vpTime(91*24*time.Hour), "im PDH deaktiviert"
		}), "", "behalten loeschen"},
		{"Konto fehlt", with(func(p *vaultPerson) { p.Notes = []string{string(vaultpeople.NoteMissing)} }), "erneut", "erneut"},
	} {
		if got := vpActs(c.p, true, false); got != c.manage {
			t.Errorf("%s, vault.manage: %q statt %q", c.name, got, c.manage)
		}
		if got := vpActs(c.p, true, true); got != c.admin {
			t.Errorf("%s, vault.admin: %q statt %q", c.name, got, c.admin)
		}
		if got := vpActs(c.p, false, false); got != "" {
			t.Errorf("%s ohne Recht: %q", c.name, got)
		}
		for _, a := range vaultActs(c.p, true, true, "") {
			if want := map[bool]string{true: "b", false: c.p.Account}[a.Key == "zuordnen" || a.Key == "uebernehmen"]; a.Konto != want {
				t.Errorf("%s, %s gilt %q statt %q", c.name, a.Key, a.Konto, want)
			}
			if (a.Key == "loeschen" || a.Key == "zweiter-faktor" || a.Key == "uebernehmen" || a.Key == "besitzer") && !a.Password {
				t.Errorf("%s ohne Kennwort", a.Key)
			}
		}
	}
	for _, status := range []*int{nil, vpInt(0)} { // ein ausgegrauter Knopf verspricht nichts
		for _, a := range vaultActs(with(func(p *vaultPerson) { p.Registered, p.TwoFA, p.Status, p.Origin = false, false, status, "eingeladen" }), true, true, "") {
			if a.Key == "erneut" && ((a.Text == "") != (status != nil) || (a.Why != "") != (status != nil)) {
				t.Errorf("erneut einladen, Stand %v: %+v", status, a)
			}
		}
	}
	for n := range vaultNoteText {
		if len((vaultPerson{Notes: []string{string(n)}}).NoteTexts()) != 1 {
			t.Errorf("%s ohne Text", n)
		}
	}
}

func TestVaultActTexts(t *testing.T) {
	p := vaultPerson{Name: "Erika Muster", Person: "p", Account: "a", Enabled: true, Registered: true, Status: vpInt(2), Role: vpInt(0)}
	ask := func(p vaultPerson, key string) string {
		for _, a := range vaultActs(p, true, true, "") {
			if a.Key == key {
				return a.Confirm
			}
		}
		return ""
	}
	if s := ask(p, "sperren"); strings.Contains(s, "letzte") {
		t.Error(s)
	}
	if p.LastOwner = true; !strings.Contains(ask(p, "sperren"), "letzte Hauptverwalter") {
		t.Error("letzter Besitzer ohne eigene Warnung")
	}
	if p.LockedAt = vpTime(time.Hour); !strings.Contains(ask(p, "loeschen"), "?") {
		t.Error("Löschen fragt nicht nach")
	}
}

func TestVaultSteps(t *testing.T) {
	now := func(p vaultPerson) int {
		for i, s := range vaultSteps(p) {
			if s.Now {
				return i + 1
			}
		}
		return 0
	}
	p := vaultPerson{}
	for i, f := range []func(){func() {}, func() { p.ConsentAt = vpTime(0) }, func() { p.Account = "a" }, func() { p.Registered, p.TwoFA, p.Enabled, p.Status = true, true, true, vpInt(1) },
		func() { p.Status = vpInt(2) }} {
		if f(); now(p) != i+1 {
			t.Errorf("Schritt %d statt %d", now(p), i+1)
		}
	}
	if p.App = true; now(p) != 0 {
		t.Error("fertig, aber noch ein Schritt offen")
	}
}

func TestVaultPeopleDue(t *testing.T) {
	now := time.Now()
	keys := func(st vaultPeopleState, ps ...vaultPerson) string {
		var out []string
		for _, m := range vaultPeopleDue(st, ps, now) {
			out = append(out, m.Key)
			if strings.Contains(m.Text, "Erika") {
				t.Errorf("Name in der Meldung: %s", m.Text)
			}
		}
		return strings.Join(out, " ")
	}
	p := vaultPerson{RowID: "r", Name: "Erika", May: true, ConsentAt: vpTime(time.Hour), Account: "a"}
	with := func(f func(*vaultPerson)) vaultPerson { q := p; f(&q); return q }
	last := with(func(p *vaultPerson) {
		p.Gone, p.LockSince, p.Notes = "weg", vpTime(time.Hour), []string{string(vaultpeople.NoteLastOwner)}
	})
	if a := vaultPeopleAlarm(vaultPeopleState{HeldLock: 7}, []vaultPerson{last}, now); !strings.Contains(a, "7 Personen") || !strings.Contains(a, "„Zum Besitzer machen“") {
		t.Errorf("Statusleiste: %q", a)
	}
	for _, c := range []struct {
		want string
		st   vaultPeopleState
		p    vaultPerson
	}{
		{"", vaultPeopleState{Org: "o", Owners: 2}, p},
		{"", vaultPeopleState{}, with(func(p *vaultPerson) { p.Gone, p.LockSince = "weg", vpTime(5*time.Minute) })},
		{"alarm", vaultPeopleState{}, with(func(p *vaultPerson) { p.Gone, p.LockSince = "weg", vpTime(16*time.Minute) })},
		{"", vaultPeopleState{}, with(func(p *vaultPerson) {
			p.Gone, p.LockSince, p.LockedAt = "weg", vpTime(16*time.Minute), vpTime(time.Minute)
		})},
		{"alarm", vaultPeopleState{HeldLock: 7}, p},
		{"warten", vaultPeopleState{Org: "o", Owners: 2}, with(func(p *vaultPerson) { p.Status = vpInt(1) })},
		{"halt", vaultPeopleState{Org: "o", Owners: 2, Halt: []string{"x"}}, with(func(p *vaultPerson) { p.Account = "" })},
		{"faktor", vaultPeopleState{Org: "o", Owners: 2, OwnersOpen: 1}, p},
		{"einer", vaultPeopleState{Org: "o", Owners: 1}, p},
		{"besitzer", vaultPeopleState{Org: "o", Owners: 1, Kept: 1}, last},
		{"alarm besitzer", vaultPeopleState{Org: "o", Owners: 1, Kept: 1, HeldLock: 7}, last},
		{"keiner", vaultPeopleState{Org: "o", OrgName: "Betrieb"}, p},
		{"", vaultPeopleState{Org: "o"}, p}, // gerade erst verbunden, noch nicht gemessen
		{"alarm", vaultPeopleState{}, with(func(p *vaultPerson) { p.Account, p.Gone, p.Notes = "", "weg", []string{string(vaultpeople.NoteLoose)} })},
		{"alarm", vaultPeopleState{Stray: []vaultpeople.Stray{{Open: true}}}, p},
		{"", vaultPeopleState{Stray: []vaultpeople.Stray{{}}}, p},
		{"wiederherstellung", vaultPeopleState{Org: "o", Owners: 2}, with(func(p *vaultPerson) { p.Role, p.Notes = vpInt(2), []string{string(vaultpeople.NoteNoReset)} })},
		{"", vaultPeopleState{Err: "x", ErrSince: now.Add(-10 * time.Minute)}, p},
		{"fehler", vaultPeopleState{Err: "x", ErrSince: now.Add(-61 * time.Minute)}, p},
		{"", vaultPeopleState{}, with(func(p *vaultPerson) { p.LockedAt = vpTime(89 * 24 * time.Hour) })},
		{"alt", vaultPeopleState{}, with(func(p *vaultPerson) { p.LockedAt = vpTime(91 * 24 * time.Hour) })},
		{"", vaultPeopleState{}, with(func(p *vaultPerson) { p.LockedAt, p.RemindedAt = vpTime(91*24*time.Hour), vpTime(29*24*time.Hour) })},
		{"alt", vaultPeopleState{}, with(func(p *vaultPerson) { p.LockedAt, p.RemindedAt = vpTime(130*24*time.Hour), vpTime(31*24*time.Hour) })},
	} {
		if got := keys(c.st, c.p); got != c.want {
			t.Errorf("%q statt %q: %+v", got, c.want, c.st)
		}
	}
}
