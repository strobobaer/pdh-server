package vaultpeople

import (
	"slices"
	"strings"
	"time"
)

// Gründe, aus denen der Zugang zu den gemeinsamen Kennwörtern entzogen ist.
const (
	RevokedPDH   = "pdh"  // das PDH, weil das Recht fehlt: kommt mit dem Recht zurück
	RevokedTwoFA = "2fa"  // der Tresor, weil der zweite Faktor fehlt: kommt mit ihm zurück
	RevokedHand  = "hand" // ein Mensch im Tresor: gibt nur ein Mensch zurück
)

// Person: wie das PDH eine Person kennt.
type Person struct {
	User       string // Kennung im PDH
	Email      string // Email(…); "" = keine brauchbare
	EmailTwice bool   // die Adresse haben mehrere Personen
	Dept       string
	Gone       string // "" = aktiv, sonst der Grund (Ausgeschieden …)
	May        bool   // Recht „Tresor nutzen“
	Consent    bool   // Aufklärung bestätigt
	Owner      bool   // als Hauptverwalter vorgesehen
	Account    string // zugeordnetes Konto
	MemberSeen bool   // war schon Mitglied der Organisation
	Revoked    string
}

type Dept struct{ ID, Name string }

type Input struct {
	Snap    Snapshot
	Org     string // "" = noch keine
	Key     bool   // Schlüssel der Organisation hinterlegt
	People  []Person
	Depts   []Dept
	LocksOK int // so viele Sperren auf einmal hat ein Mensch bestätigt
}

type StepKind string

const (
	StepLock    StepKind = "sperren"     // Konto deaktivieren
	StepLink    StepKind = "zuordnen"    // eigene Einladung wiedererkannt
	StepFirst   StepKind = "erste"       // Hauptverwalter einladen, bevor es die Organisation gibt
	StepInvite  StepKind = "einladen"    // in die Organisation einladen
	StepRevoke  StepKind = "entziehen"   // Zugang zur Organisation nehmen
	StepRestore StepKind = "zurueck"     // … und zurückgeben
	StepTag     StepKind = "kennzeichen" // Kennung der Person am vorhandenen Mitglied setzen
)

type Step struct {
	Kind    StepKind
	User    string
	Account string
	Email   string // Adresse, unter der der Tresor die Person kennt
}

// Note: Hinweis zu einer Person. Die Texte stehen in noteText (Oberfläche).
type Note string

const (
	NoteNoEmail   Note = "keine-adresse"
	NoteTwice     Note = "adresse-doppelt"
	NoteForeign   Note = "fremd"     // Adresse ist im Tresor, aber nicht vom PDH eingeladen
	NoteMissing   Note = "konto-weg" // zugeordnetes Konto gibt es nicht mehr
	NoteLeft      Note = "ausgetreten"
	NoteTwoFA     Note = "ohne-zweiten-faktor"
	NoteHand      Note = "von-hand-entzogen"
	NoteStaysHigh Note = "verwalter-ohne-recht" // Recht entzogen, ist im Tresor aber Verwalter
	NoteLocked    Note = "gesperrt"             // wieder aktiv, Konto noch gesperrt
	NoteNoReset   Note = "ohne-wiederherstellung"
	NoteMail      Note = "adresse-geaendert" // PDH und Tresor kennen verschiedene Adressen
)

type Plan struct {
	Halt     []string // Einladen und Zurückgeben stehen still
	OrgHalt  string   // auch Entziehen und Gruppen stehen still
	HeldLock int      // so viele Sperren warten auf einen Menschen
	Steps    []Step
	Groups   []ImportGroup
	GroupBad []string // Gruppen, die das PDH nicht anfasst: jemand Unbekanntes steht darin
	Notes    map[string][]Note
	Revoked  map[string]string // neuer Grund je Person
}

const (
	brakeMin  = 5 // erst darüber hält die Bremse an
	brakePart = 3 // … und nur, wenn es mehr als ein Drittel ist
)

// Make plant einen Durchgang. Es entscheidet nur aus dem, was gemessen ist; jeder Schritt lässt sich wiederholen.
func Make(in Input) Plan {
	p := Plan{Notes: map[string][]Note{}, Revoked: map[string]string{}}
	acc, byMail := map[string]Account{}, map[string]Account{}
	for _, a := range in.Snap.Accounts {
		acc[a.ID], byMail[strings.ToLower(a.Email)] = a, a
	}
	mem := map[string]Member{}
	ext := map[string]int{}
	for _, m := range in.Snap.Members {
		mem[m.Account] = m
		if m.External != "" {
			ext[m.External]++
		}
	}
	linked := map[string]string{} // Konto → Person
	for _, x := range in.People {
		if x.Account != "" {
			linked[x.Account] = x.User
		}
	}
	p.locks(in, acc)
	p.halts(in)

	for _, x := range in.People {
		note := func(n Note) { p.Notes[x.User] = append(p.Notes[x.User], n) }
		step := func(k StepKind, a, mail string) { p.Steps = append(p.Steps, Step{k, x.User, a, mail}) }
		a, has := acc[x.Account]
		if x.Gone != "" { // gesperrt ist das Konto schon oder gleich; dazu endet der Zugang zu den gemeinsamen Kennwörtern
			if x.Account != "" && !has {
				note(NoteMissing)
			}
			m, is := mem[x.Account]
			if mail := Email(a.Email); has && is && !m.Revoked() && m.Role == RoleUser && mail != "" && p.OrgHalt == "" && p.HeldLock == 0 {
				step(StepRevoke, a.ID, mail)
			}
			continue
		}
		switch {
		case x.Account != "" && !has:
			note(NoteMissing)
			continue
		case x.Account == "":
			if !x.May || !x.Consent {
				continue
			}
			if x.Email == "" || x.EmailTwice {
				note(map[bool]Note{true: NoteTwice, false: NoteNoEmail}[x.EmailTwice])
				continue
			}
			old, taken := byMail[x.Email]
			switch {
			case taken && linked[old.ID] == "" && mem[old.ID].External == x.User:
				step(StepLink, old.ID, old.Email)
			case taken:
				note(NoteForeign)
			case in.Org == "" && x.Owner && in.Snap.Live && in.Snap.MailOK:
				step(StepFirst, "", x.Email)
			case len(p.Halt) == 0:
				step(StepInvite, "", x.Email)
			}
			continue
		}
		moved := x.Email != "" && x.Email != strings.ToLower(a.Email)
		if moved { // Einladen und Zurückgeben warten, bis die Adressen wieder gleich sind
			note(NoteMail)
		}
		if !a.Enabled {
			note(NoteLocked)
			continue
		}
		if in.Org == "" {
			continue
		}
		m, is := mem[a.ID]
		mail := Email(a.Email)
		switch {
		case !is && !x.May:
		case !is && x.MemberSeen:
			note(NoteLeft)
		case !is:
			if mail != "" && !moved && x.Consent && len(p.Halt) == 0 {
				step(StepInvite, a.ID, mail)
			}
		case !x.May && !m.Revoked():
			if m.Role != RoleUser {
				note(NoteStaysHigh)
			} else if mail != "" && p.OrgHalt == "" {
				step(StepRevoke, a.ID, mail)
			}
		case m.Revoked() && x.May:
			why := x.Revoked
			if why == "" {
				why = RevokedHand
				if !a.TwoFA {
					why = RevokedTwoFA
				}
				p.Revoked[x.User] = why
			}
			switch {
			case why == RevokedHand:
				note(NoteHand)
			case !a.TwoFA && m.Status != StatusInvited-128: // der Tresor nähme den Zugang gleich wieder weg
				note(NoteTwoFA)
			case mail != "" && !moved && len(p.Halt) == 0:
				step(StepRestore, a.ID, mail)
			}
		case !m.Revoked():
			if x.Revoked != "" {
				p.Revoked[x.User] = ""
			}
			if m.External != x.User && mail != "" && p.OrgHalt == "" {
				step(StepTag, a.ID, mail)
			}
			if a.Registered && !a.TwoFA {
				note(NoteTwoFA)
			}
			if m.Status >= StatusAccepted && !m.Recovery {
				note(NoteNoReset)
			}
		}
	}
	p.groups(in, acc, mem, ext, linked)
	return p
}

// locks: Wer ausgeschieden ist, dessen Konto wird gesperrt. Das hängt an nichts anderem als der Zuordnung.
func (p *Plan) locks(in Input, acc map[string]Account) {
	var steps []Step
	active := 0
	for _, x := range in.People {
		a, ok := acc[x.Account]
		if x.Account == "" || !ok || !a.Enabled {
			continue
		}
		active++
		if x.Gone != "" {
			steps = append(steps, Step{StepLock, x.User, a.ID, a.Email})
		}
	}
	if n := len(steps); n > brakeMin && n*brakePart > active && n > in.LocksOK {
		p.HeldLock = n
		return
	}
	p.Steps = append(p.Steps, steps...)
}

func (p *Plan) halts(in Input) {
	s := in.Snap
	switch {
	case in.Org == "":
		p.OrgHalt = "Im Tresor ist noch keine Organisation verbunden."
	case !slices.ContainsFunc(s.Orgs, func(o Org) bool { return o.ID == in.Org }):
		p.OrgHalt = "Die verbundene Organisation gibt es im Tresor nicht mehr."
	case !in.Key:
		p.OrgHalt = "Der Schlüssel der Organisation fehlt."
	}
	if p.OrgHalt != "" {
		p.Halt = append(p.Halt, p.OrgHalt)
	}
	if !s.Live {
		p.Halt = append(p.Halt, "Der Tresor ist nicht erreichbar geschaltet.")
	}
	if !s.MailOK {
		p.Halt = append(p.Halt, "Die Testmail ist noch nicht gelungen.")
	}
	if !s.Groups {
		p.Halt = append(p.Halt, "Der Tresor kennt noch keine Gruppen. Bitte auf der Karte „Angaben übernehmen“ drücken.")
	}
	if p.OrgHalt == "" {
		if miss := MissingPolicies(s.Policies); len(miss) > 0 {
			p.Halt = append(p.Halt, "Diese Richtlinien fehlen im Tresor: "+strings.Join(miss, ", ")+".")
		}
	}
}

// groups: je Abteilung eine Gruppe. Der Tresor ersetzt die Mitglieder einer Gruppe immer ganz; geschickt wird nur, was abweicht.
func (p *Plan) groups(in Input, acc map[string]Account, mem map[string]Member, ext map[string]int, linked map[string]string) {
	if p.OrgHalt != "" || !in.Snap.Groups {
		return
	}
	want := map[string][]string{} // Abteilung → Personen
	account := map[string]string{}
	for _, x := range in.People {
		m, ok := mem[x.Account]
		if x.Account == "" || !ok || x.Gone != "" || !x.May || !acc[x.Account].Enabled || m.Revoked() || x.Dept == "" {
			continue
		}
		if m.External != x.User || ext[x.User] > 1 { // erst nach dem Kennzeichnen
			continue
		}
		want[x.Dept] = append(want[x.Dept], x.User)
		account[x.User] = x.Account
	}
	names := map[string]string{}
	for _, d := range in.Depts {
		names[d.ID] = strings.TrimSpace(d.Name)
	}
	have := map[string]Group{}
	twice := map[string]bool{}
	for _, g := range in.Snap.OrgGroup {
		if !strings.HasPrefix(g.External, GroupPrefix) {
			continue
		}
		if _, ok := have[g.External]; ok {
			twice[g.External] = true
		}
		have[g.External] = g
	}
	ids := map[string]bool{}
	for d := range want {
		ids[GroupPrefix+d] = true
	}
	for e := range have {
		ids[e] = true
	}
	keys := make([]string, 0, len(ids))
	for e := range ids {
		keys = append(keys, e)
	}
	slices.Sort(keys)
	for _, e := range keys {
		g, exists := have[e]
		dept := strings.TrimPrefix(e, GroupPrefix)
		name := names[dept]
		if name == "" {
			name = g.Name
		}
		if len(name) > 100 {
			name = strings.ToValidUTF8(name[:100], "")
		}
		users := want[dept]
		slices.Sort(users)
		target := make([]string, 0, len(users))
		for _, u := range users {
			target = append(target, account[u])
		}
		slices.Sort(target)
		now := slices.Clone(g.Accounts)
		slices.Sort(now)
		if exists && slices.Equal(now, target) && g.Name == name && !twice[e] {
			continue
		}
		if name == "" {
			name = "Abteilung"
		}
		if twice[e] || slices.ContainsFunc(now, func(id string) bool { return linked[id] == "" }) {
			p.GroupBad = append(p.GroupBad, name)
			continue
		}
		p.Groups = append(p.Groups, ImportGroup{External: e, Name: name, Members: append([]string{}, users...)})
	}
}

// Restlaufzeit gesperrter Konten.
const KeepLocked = 90 * 24 * time.Hour
