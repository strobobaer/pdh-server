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
		{"ausgeschieden, Hauptverwalter", func(_ *Input, x *Person, _ *Account, m *Member) { x.Gone, m.Role = "inaktiv", RoleOwner }, "sperren", "", "-"},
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
		{"zweiter Faktor weg", func(_ *Input, _ *Person, a *Account, m *Member) { a.TwoFA, m.Status = false, -126 }, "", NoteTwoFA, RevokedTwoFA},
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
	if p := Make(in); p.HeldLock != 6 || kinds(p) != "" {
		t.Fatalf("Bremse greift nicht: %d %q", p.HeldLock, kinds(p))
	}
	in.LocksOK = 6
	if p := Make(in); p.HeldLock != 0 || strings.Count(kinds(p), "sperren") != 6 {
		t.Fatalf("bestätigt, aber %d %q", p.HeldLock, kinds(p))
	}
	in.LocksOK = 5 // seit der Bestätigung sind es mehr geworden
	if Make(in).HeldLock != 6 {
		t.Fatal("alte Bestätigung gilt für mehr Konten")
	}
	in.LocksOK = 0
	in.People[5].Gone = ""
	if p := Make(in); p.HeldLock != 0 || strings.Count(kinds(p), "sperren") != 5 || strings.Count(kinds(p), "entziehen") != 5 {
		t.Fatal("fünf Sperren dürfen nicht warten")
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
	// Abteilungswechsel: aus der alten heraus, in die neue hinein
	in.People[0].Dept = id(902)
	want = []ImportGroup{{GroupPrefix + id(901), "Werkstatt", []string{}}, {GroupPrefix + id(902), "Büro", []string{id(1), id(2)}}}
	if g := Make(in).Groups; !reflect.DeepEqual(g, want) {
		t.Fatalf("%+v", g)
	}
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
