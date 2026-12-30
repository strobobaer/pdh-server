package vaultpeople

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func id(n int) string { return fmt.Sprintf("00000000-0000-4000-8000-%012d", n) }

const org = "aaaaaaaa-0000-4000-8000-000000000001"

var allPolicies = []Policy{{0, true, "null"}, {1, true, `{"minLength":14}`}, {3, true, "null"}, {8, true, `{"autoEnrollEnabled":true}`}}

func good() Input {
	return Input{Org: org, Key: true, Depts: []Dept{{id(901), "Werkstatt"}, {id(902), "Büro"}},
		Snap: Snapshot{Live: true, MailOK: true, Groups: true, Orgs: []Org{{ID: org, HasKey: true}}, Policies: allPolicies}}
}

// member legt Person n mit Konto 100+n als bestätigtes Mitglied an.
func (in *Input) member(n int) (*Person, *Account, *Member) {
	in.People = append(in.People, Person{User: id(n), Email: fmt.Sprintf("p%d@example.org", n), Dept: id(901), May: true, Consent: true, Account: id(100 + n), MemberSeen: true})
	in.Snap.Accounts = append(in.Snap.Accounts, Account{ID: id(100 + n), Email: fmt.Sprintf("p%d@example.org", n), Enabled: true, Registered: true, TwoFA: true})
	in.Snap.Members = append(in.Snap.Members, Member{Account: id(100 + n), Status: StatusConfirmed, Role: RoleUser, External: id(n), Recovery: true})
	return &in.People[len(in.People)-1], &in.Snap.Accounts[len(in.Snap.Accounts)-1], &in.Snap.Members[len(in.Snap.Members)-1]
}

func kinds(p Plan) string {
	var out []string
	for _, s := range p.Steps {
		out = append(out, string(s.Kind))
	}
	return strings.Join(out, " ")
}

func TestPlanPerson(t *testing.T) {
	for _, c := range []struct {
		name  string
		ch    func(*Input, *Person, *Account, *Member)
		steps string
		note  Note
		rev   string // erwarteter neuer Grund, "-" = keiner
	}{
		{"alles gut", func(*Input, *Person, *Account, *Member) {}, "", "", "-"},
		{"ausgeschieden", func(_ *Input, x *Person, _ *Account, _ *Member) { x.Gone = "inaktiv" }, "sperren entziehen", "", "-"},
		{"ausgeschieden, Administrator", func(_ *Input, x *Person, _ *Account, m *Member) { x.Gone, m.Role = "inaktiv", RoleAdmin }, "sperren", "", "-"},
		{"ausgeschieden, letzter Besitzer", func(_ *Input, x *Person, _ *Account, m *Member) { x.Gone, m.Role = "inaktiv", RoleOwner }, "", NoteLastOwner, "-"},
		{"Recht zurück, andere Adresse", func(_ *Input, x *Person, _ *Account, m *Member) {
			x.Revoked, x.Email, m.Status = RevokedPDH, "neu@example.org", -126
		}, "", NoteMail, "-"},
		{"ausgeschieden ohne Organisation", func(in *Input, x *Person, _ *Account, _ *Member) {
			x.Gone, in.Org, in.Snap.Live, in.Snap.Policies = "inaktiv", "", false, nil
		}, "sperren", "", "-"},
		{"schon gesperrt", func(_ *Input, x *Person, a *Account, _ *Member) { x.Gone, a.Enabled = "inaktiv", false }, "entziehen", "", "-"},
		{"wieder da", func(_ *Input, _ *Person, a *Account, _ *Member) { a.Enabled = false }, "", NoteLocked, "-"},
		{"Recht weg", func(_ *Input, x *Person, _ *Account, _ *Member) { x.May = false }, "entziehen", "", "-"},
		{"Recht weg, Verwalter", func(_ *Input, x *Person, _ *Account, m *Member) { x.May, m.Role = false, RoleAdmin }, "", NoteStaysHigh, "-"},
		{"Recht weg, Richtlinie fehlt", func(in *Input, x *Person, _ *Account, _ *Member) { x.May, in.Snap.Policies = false, nil }, "entziehen", "", "-"},
		{"Recht zurück", func(_ *Input, x *Person, _ *Account, m *Member) { x.Revoked, m.Status = RevokedPDH, -126 }, "zurueck", "", "-"},
		{"Recht zurück, Richtlinie fehlt", func(in *Input, x *Person, _ *Account, m *Member) {
			x.Revoked, m.Status, in.Snap.Policies = RevokedPDH, -126, nil
		}, "", "", "-"},
		{"von Hand entzogen", func(_ *Input, _ *Person, _ *Account, m *Member) { m.Status = -126 }, "", NoteHand, RevokedHand},
		{"von Hand bleibt", func(_ *Input, x *Person, _ *Account, m *Member) { x.Revoked, m.Status = RevokedHand, -126 }, "", NoteHand, "-"},
		{"zweiter Faktor weg", func(_ *Input, x *Person, a *Account, m *Member) { a.TwoFA, m.Status, x.SeenOpen = false, -126, true }, "", NoteTwoFA, RevokedTwoFA},
		{"zweiter Faktor weg, nicht belegt", func(_ *Input, _ *Person, a *Account, m *Member) { a.TwoFA, m.Status = false, -126 }, "", NoteHand, RevokedHand},
		{"Zuordnung weg, ausgeschieden", func(_ *Input, x *Person, _ *Account, _ *Member) { x.Account, x.Gone = "", "inaktiv" }, "zuordnen", "", "-"},
		{"Zuordnung weg, ohne Recht", func(_ *Input, x *Person, _ *Account, _ *Member) { x.Account, x.May, x.Consent = "", false, false }, "zuordnen", "", "-"},
		{"Zuordnung weg, neue Adresse", func(_ *Input, x *Person, _ *Account, _ *Member) { x.Account, x.Email = "", "neu@example.org" }, "zuordnen", "", "-"},
		{"Kennung doppelt, nicht zugeordnet", func(in *Input, x *Person, _ *Account, _ *Member) {
			x.Account = ""
			in.Snap.Accounts = append(in.Snap.Accounts, Account{ID: id(777), Email: "z@example.org", Enabled: true})
			in.Snap.Members = append(in.Snap.Members, Member{Account: id(777), External: id(1)})
		}, "", NoteExtTwice, "-"},
		{"ausgeschieden, Konto unter alter Adresse", func(_ *Input, x *Person, _ *Account, m *Member) {
			x.Account, x.Gone, x.Mail, x.Email, m.External = "", "inaktiv", "p1@example.org", "neu@example.org", ""
		}, "", NoteLoose, "-"},
		{"ausgeschieden, Adresse gehört mehreren", func(_ *Input, x *Person, _ *Account, m *Member) {
			x.Account, x.Gone, x.EmailTwice, m.External = "", "inaktiv", true, ""
		}, "", "", "-"},
		{"früher eingeladen, neue Adresse", func(_ *Input, x *Person, _ *Account, m *Member) {
			x.Account, x.Mail, x.Email, m.External = "", "p1@example.org", "neu@example.org", ""
		}, "", NoteForeign, "-"},
		{"zweiter Faktor wieder da", func(_ *Input, x *Person, _ *Account, m *Member) { x.Revoked, m.Status = RevokedTwoFA, -126 }, "zurueck", "", "-"},
		{"im Tresor zurückgegeben", func(_ *Input, x *Person, _ *Account, _ *Member) { x.Revoked = RevokedHand }, "", "", ""},
		{"Konto weg", func(in *Input, _ *Person, _ *Account, _ *Member) { in.Snap.Accounts = nil }, "", NoteMissing, "-"},
		{"ausgetreten", func(in *Input, _ *Person, _ *Account, _ *Member) { in.Snap.Members = nil }, "", NoteLeft, "-"},
		{"zugeordnet, noch nie Mitglied", func(in *Input, x *Person, _ *Account, _ *Member) { in.Snap.Members, x.MemberSeen = nil, false }, "einladen", "", "-"},
		{"ohne Kennzeichen", func(_ *Input, _ *Person, _ *Account, m *Member) { m.External = "" }, "kennzeichen", "", "-"},
		{"ohne Wiederherstellung", func(_ *Input, _ *Person, _ *Account, m *Member) { m.Recovery = false }, "", NoteNoReset, "-"},
		{"Adresse geändert", func(_ *Input, x *Person, _ *Account, _ *Member) { x.Email = "neu@example.org" }, "", NoteMail, "-"},
		{"neu", func(in *Input, x *Person, _ *Account, _ *Member) {
			x.Account, x.MemberSeen, in.Snap.Accounts, in.Snap.Members = "", false, nil, nil
		}, "einladen", "", "-"},
		{"neu ohne Aufklärung", func(in *Input, x *Person, _ *Account, _ *Member) {
			x.Account, x.Consent, in.Snap.Accounts, in.Snap.Members = "", false, nil, nil
		}, "", "", "-"},
		{"neu ohne Recht", func(in *Input, x *Person, _ *Account, _ *Member) {
			x.Account, x.May, in.Snap.Accounts, in.Snap.Members = "", false, nil, nil
		}, "", "", "-"},
		{"neu, Schlüssel fehlt", func(in *Input, x *Person, _ *Account, _ *Member) {
			x.Account, in.Key, in.Snap.Accounts, in.Snap.Members = "", false, nil, nil
		}, "", "", "-"},
		{"neu, Adresse doppelt", func(in *Input, x *Person, _ *Account, _ *Member) {
			x.Account, x.EmailTwice, in.Snap.Accounts, in.Snap.Members = "", true, nil, nil
		}, "", NoteTwice, "-"},
		{"neu ohne Adresse", func(in *Input, x *Person, _ *Account, _ *Member) {
			x.Account, x.Email, in.Snap.Accounts, in.Snap.Members = "", "", nil, nil
		}, "", NoteNoEmail, "-"},
		{"fremdes Konto", func(_ *Input, x *Person, _ *Account, m *Member) { x.Account, m.External = "", "" }, "", NoteForeign, "-"},
		{"eigene Einladung nach Absturz", func(_ *Input, x *Person, _ *Account, _ *Member) { x.Account = "" }, "zuordnen", "", "-"},
		{"Hauptverwalter zuerst", func(in *Input, x *Person, _ *Account, _ *Member) {
			x.Account, x.Owner, in.Org, in.Snap.Accounts, in.Snap.Members, in.Snap.Policies = "", true, "", nil, nil, nil
		}, "erste", "", "-"},
		{"ohne Organisation wartet jeder andere", func(in *Input, x *Person, _ *Account, _ *Member) {
			x.Account, in.Org, in.Snap.Accounts, in.Snap.Members = "", "", nil, nil
		}, "", "", "-"},
	} {
		in := good()
		x, a, m := in.member(1)
		c.ch(&in, x, a, m)
		p := Make(in)
		if got := kinds(p); got != c.steps {
			t.Errorf("%s: Schritte %q, erwartet %q", c.name, got, c.steps)
		}
		if ns := p.Notes[id(1)]; c.note == "" && len(ns) > 0 || c.note != "" && !slices.Contains(ns, c.note) {
			t.Errorf("%s: Hinweise %v, erwartet %q", c.name, ns, c.note)
		}
		if r, ok := p.Revoked[id(1)]; ok != (c.rev != "-") || ok && r != c.rev {
			t.Errorf("%s: Grund %q (%v), erwartet %q", c.name, r, ok, c.rev)
		}
	}
}

// Nie wird etwas an einem Konto geplant, das keiner Person zugeordnet ist.
func TestPlanLeavesStrangersAlone(t *testing.T) {
	in := good()
	in.member(1)
	in.member(2)
	in.People = in.People[:1]
	in.People[0].Gone = "inaktiv"
	for _, s := range Make(in).Steps {
		if s.Account != id(101) {
			t.Errorf("fremdes Konto: %+v", s)
		}
	}
}

func TestPlanBrake(t *testing.T) {
	in := good()
	for n := range 12 {
		in.member(n + 1)
	}
	for i := range 6 {
		in.People[i].Gone = "inaktiv"
	}
	if p := Make(in); len(p.Held) != 6 || kinds(p) != "" {
		t.Fatalf("Bremse greift nicht: %d %q", len(p.Held), kinds(p))
	}
	six := make([]string, 6)
	for i := range six {
		six[i] = id(101 + i)
	}
	in.LocksOK = six
	if p := Make(in); len(p.Held) != 0 || strings.Count(kinds(p), "sperren") != 6 {
		t.Fatalf("bestätigt, aber %d %q", len(p.Held), kinds(p))
	}
	for i := range 6 { // dieselbe Zahl, andere Personen
		in.People[i].Gone, in.People[i+6].Gone = "", "inaktiv"
	}
	if p := Make(in); len(p.Held) != 6 || kinds(p) != "" || p.OKLeft != nil {
		t.Fatalf("alte Bestätigung gilt für andere: %v %q", p.Held, kinds(p))
	}
	for i := range 6 {
		in.People[i].Gone, in.People[i+6].Gone = "inaktiv", ""
	}
	in.LocksOK = nil
	in.People[5].Gone = ""
	if p := Make(in); len(p.Held) != 0 || strings.Count(kinds(p), "sperren") != 5 || strings.Count(kinds(p), "entziehen") != 5 {
		t.Fatal("fünf Sperren dürfen nicht warten")
	}
	if in.Recent = []string{id(112)}; len(Make(in).Held) != 5 {
		t.Fatal("was heute schon gesperrt wurde, zählt nicht mit")
	}
	if in.Recent = []string{id(101)}; len(Make(in).Held) != 0 {
		t.Fatal("dasselbe Konto zählt doppelt")
	}
}

// Den letzten Besitzer mit Zugang sperrt das PDH nicht von selbst, auch nicht zwei auf einmal.
func TestPlanLastOwner(t *testing.T) {
	in := good()
	for n := range 3 {
		in.member(n + 1)
	}
	in.Snap.Members[0].Role, in.Snap.Members[1].Role = RoleOwner, RoleOwner
	in.People[0].Gone = "inaktiv"
	if p := Make(in); kinds(p) != "sperren" || len(p.Keep) != 0 {
		t.Fatalf("ein zweiter ist noch da: %q %v", kinds(p), p.Keep)
	}
	in.Snap.Accounts[1].Enabled = false
	if p := Make(in); kinds(p) != "" || !slices.Equal(p.Keep, []string{id(101)}) || !slices.Contains(p.Notes[id(1)], NoteLastOwner) {
		t.Fatalf("letzter gesperrt: %q %v %v", kinds(p), p.Keep, p.Notes)
	}
	in.Snap.Accounts[1].Enabled, in.People[1].Gone, in.People[2].Gone = true, "inaktiv", "inaktiv"
	if p := Make(in); kinds(p) != "sperren entziehen" || len(p.Keep) != 2 {
		t.Fatalf("beide zugleich: %q %v", kinds(p), p.Keep)
	}
}

// Wechselt jemand die Abteilung, bleibt der alte Zugang, bis der neue da ist.
func TestPlanMoveWaits(t *testing.T) {
	in := good()
	in.member(1)
	in.member(2)
	in.People[0].Dept = id(902)
	in.Snap.OrgGroup = []Group{{External: GroupPrefix + id(901), Name: "Werkstatt", Accounts: []string{id(101), id(102)}},
		{External: GroupPrefix + id(902), Name: "Büro", Accounts: []string{id(999)}}}
	p := Make(in)
	if len(p.Groups) != 0 || len(p.GroupBad) != 1 || !p.Busy[id(901)] || !p.Busy[id(902)] {
		t.Fatalf("neue Gruppe geht nicht, alte trotzdem weg: %+v %v", p.Groups, p.Busy)
	}
	// Steht jemand ohne Abteilung nur in einer Gruppe, die das PDH nicht anfasst, verliert er nichts
	in.People[0].Dept, in.Snap.OrgGroup[0].Accounts = "", []string{id(102)}
	in.Snap.OrgGroup[1].Accounts = []string{id(999), id(101)}
	if p = Make(in); len(p.Lose) != 0 {
		t.Fatalf("zählt als Verlust: %v", p.Lose)
	}
}

// Recht weg, Abteilung weg und Ausscheiden zählen zusammen; angehalten bleibt alles, auch die Gruppe.
func TestPlanBrakeWhole(t *testing.T) {
	in := good()
	var all []string
	for n := range 12 {
		in.member(n + 1)
		all = append(all, id(101+n))
	}
	in.Snap.OrgGroup = []Group{{External: GroupPrefix + id(901), Name: "Werkstatt", Accounts: all}}
	if p := Make(in); len(p.Held) != 0 || len(p.Groups) != 0 {
		t.Fatalf("Ruhe: %v %v", p.Held, p.Groups)
	}
	for i := range 2 {
		in.People[i].Gone, in.People[i+2].May, in.People[i+4].Dept = "inaktiv", false, ""
	}
	p := Make(in)
	if len(p.Held) != 6 || kinds(p) != "" || len(p.Groups) != 0 || !p.Busy[id(901)] {
		t.Fatalf("%v %q %v", p.Held, kinds(p), p.Groups)
	}
	in.LocksOK = p.Held
	if p = Make(in); len(p.Held) != 0 || len(p.Groups) != 1 || len(p.Groups[0].Members) != 6 || kinds(p) != "sperren sperren entziehen entziehen entziehen entziehen" {
		t.Fatalf("bestätigt: %v %q %v", p.Held, kinds(p), p.Groups)
	}
	// Wechselt eine ganze Abteilung, verliert niemand den Zugang
	in.LocksOK = nil
	for i := range in.People {
		in.People[i].Gone, in.People[i].May, in.People[i].Dept = "", true, id(902)
	}
	if p = Make(in); len(p.Held) != 0 || len(p.Lose) != 0 || len(p.Groups) != 1 || p.Groups[0].Name != "Büro" {
		t.Fatalf("Umzug: %v %v", p.Held, p.Groups)
	}
	in.Snap.OrgGroup = append(in.Snap.OrgGroup, Group{External: GroupPrefix + id(902), Name: "Büro", Accounts: all})
	if p = Make(in); len(p.Held) != 0 || len(p.Groups) != 1 || len(p.Groups[0].Members) != 0 {
		t.Fatalf("Umzug, zweiter Schritt: %v %v", p.Held, p.Groups)
	}
}

func TestPlanUnclear(t *testing.T) {
	in := good()
	in.member(1)
	in.member(2)
	in.Snap.OrgGroup = []Group{{External: GroupPrefix + id(901), Name: "Werkstatt", Accounts: []string{id(101), id(102)}}}
	in.Snap.Accounts = append(in.Snap.Accounts, Account{ID: id(777), Email: "z@example.org", Enabled: true}, Account{ID: id(778), Email: "y@example.org", Enabled: true})
	in.Snap.Members = append(in.Snap.Members, Member{Account: id(777), External: id(1)}, Member{Account: id(778), External: id(55)})
	p := Make(in)
	if len(p.Groups) != 0 || !slices.Contains(p.Notes[id(1)], NoteExtTwice) || kinds(p) != "" {
		t.Errorf("doppelte Kennung: %v %v %q", p.Groups, p.Notes, kinds(p))
	}
	if !reflect.DeepEqual(p.Strays, []Stray{{id(778), "y@example.org", id(55), true}}) {
		t.Errorf("Unbekannte: %+v", p.Strays)
	}
	in.People[0].Gone = "inaktiv" // das zugeordnete Konto wird gesperrt, das zweite gemeldet
	if p = Make(in); kinds(p) != "sperren entziehen" || !slices.Contains(p.Notes[id(1)], NoteExtTwice) {
		t.Errorf("%q %v", kinds(p), p.Notes)
	}
	// Die Adresse gehört noch einer ausgeschiedenen oder einer anderen, aktiven Person
	for gone, want := range map[string]Note{"inaktiv": NoteOld, "": NoteOther} {
		in = good()
		in.member(1)
		in.People[0].Gone = gone
		in.People = append(in.People, Person{User: id(2), Email: "p1@example.org", EmailTwice: gone != "", May: true, Consent: true})
		if n := Make(in).Notes[id(2)]; !slices.Equal(n, []Note{want}) {
			t.Errorf("%q: %v", gone, n)
		}
	}
	// Noch nicht gekennzeichnet: Bis dahin fällt niemand aus der Gruppe
	in = good()
	in.member(1)
	in.Snap.Members[0].External = ""
	in.Snap.OrgGroup = []Group{{External: GroupPrefix + id(901), Name: "Werkstatt", Accounts: []string{id(101)}}}
	if p = Make(in); len(p.Groups) != 0 || kinds(p) != "kennzeichen" {
		t.Errorf("%v %q", p.Groups, kinds(p))
	}
}

func TestPlanGroups(t *testing.T) {
	in := good()
	in.member(1)
	in.member(2)
	in.People[1].Dept = id(902)
	want := []ImportGroup{{GroupPrefix + id(901), "Werkstatt", []string{id(1)}}, {GroupPrefix + id(902), "Büro", []string{id(2)}}}
	if g := Make(in).Groups; !reflect.DeepEqual(g, want) {
		t.Fatalf("%+v", g)
	}
	in.Snap.OrgGroup = []Group{{External: GroupPrefix + id(901), Name: "Werkstatt", Accounts: []string{id(101)}},
		{External: GroupPrefix + id(902), Name: "Büro", Accounts: []string{id(102)}}, {External: "", Name: "eigene", Accounts: []string{id(101)}}}
	if p := Make(in); len(p.Groups) != 0 || len(p.GroupBad) != 0 {
		t.Fatalf("nichts zu tun, geplant: %+v %v", p.Groups, p.GroupBad)
	}
	// Abteilungswechsel: erst in die neue hinein, dann aus der alten heraus
	in.People[0].Dept = id(902)
	want = []ImportGroup{{GroupPrefix + id(902), "Büro", []string{id(1), id(2)}}}
	if g := Make(in).Groups; !reflect.DeepEqual(g, want) {
		t.Fatalf("%+v", g)
	}
	in.Snap.OrgGroup[1].Accounts = []string{id(101), id(102)}
	want = []ImportGroup{{GroupPrefix + id(901), "Werkstatt", []string{}}}
	if g := Make(in).Groups; !reflect.DeepEqual(g, want) {
		t.Fatalf("%+v", g)
	}
	in.Snap.OrgGroup[1].Accounts = []string{id(102)}
	// Ausgeschiedene und Personen ohne Recht verlassen ihre Gruppe
	in.People[0].Dept, in.People[0].Gone, in.People[1].May = id(901), "inaktiv", false
	for _, g := range Make(in).Groups {
		if len(g.Members) != 0 {
			t.Errorf("%+v", g)
		}
	}
	// Steht jemand Unbekanntes darin, bleibt die Gruppe unberührt
	in = good()
	in.member(1)
	in.Snap.OrgGroup = []Group{{External: GroupPrefix + id(901), Name: "Werkstatt", Accounts: []string{id(999)}}}
	if p := Make(in); len(p.Groups) != 0 || !slices.Equal(p.GroupBad, []string{"Werkstatt"}) {
		t.Fatalf("%+v %v", p.Groups, p.GroupBad)
	}
	in.Snap.OrgGroup = []Group{{External: GroupPrefix + id(901), Name: "Werkstatt"}, {External: GroupPrefix + id(901), Name: "Werkstatt"}}
	if p := Make(in); len(p.Groups) != 0 || len(p.GroupBad) != 1 {
		t.Fatal("doppelte Gruppe geändert")
	}
	in.Snap.Groups = false
	if len(Make(in).Groups) != 0 {
		t.Fatal("Gruppen geschickt, obwohl der Tresor sie nicht kennt")
	}
}

func TestMissingPolicies(t *testing.T) {
	if m := MissingPolicies(allPolicies); len(m) != 0 {
		t.Fatal(m)
	}
	if m := MissingPolicies(nil); len(m) != 4 {
		t.Fatal(m)
	}
	weak := []Policy{{0, false, ""}, {1, true, `{"minLength":10}`}, {3, true, ""}, {8, true, `{"autoEnrollEnabled":false}`}}
	if m := MissingPolicies(weak); len(m) != 3 {
		t.Fatal(m)
	}
}

func TestEmailAndImport(t *testing.T) {
	for in, want := range map[string]string{" Anna.B@Example.org ": "anna.b@example.org", "a": "", "a@b": "", "a b@example.org": "", `"x"@example.org`: "", "a@example.org,b@example.org": "", "": ""} {
		if got := Email(in); got != want {
			t.Errorf("%q → %q", in, got)
		}
	}
	ok := ImportMember{Email: "a@example.org", External: id(1)}
	if err := CheckImport([]ImportMember{ok}, []ImportGroup{{GroupPrefix + id(2), "A", nil}}); err != nil {
		t.Error(err)
	}
	for _, m := range []ImportMember{{Email: "A@example.org", External: id(1)}, {Email: "a@example.org"}, {External: id(1)}} {
		if CheckImport([]ImportMember{m}, nil) == nil {
			t.Errorf("%+v angenommen", m)
		}
	}
	if CheckImport(nil, nil) == nil || CheckImport(nil, []ImportGroup{{"abt", "A", nil}}) == nil {
		t.Error("ungültige Übergabe angenommen")
	}
}
