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
	Mail       string // Adresse, unter der das PDH sie eingeladen hat oder der Tresor sie kannte
	EmailTwice bool   // die Adresse haben mehrere Personen
	Dept       string
	Gone       string // "" = aktiv, sonst der Grund (Ausgeschieden …)
	May        bool   // Recht „Tresor nutzen“
	Consent    bool   // Aufklärung bestätigt
	Owner      bool   // als Hauptverwalter vorgesehen
	Account    string // zugeordnetes Konto
	MemberSeen bool   // war schon Mitglied der Organisation
	SeenOpen   bool   // zuletzt mit Zugang, aber ohne zweiten Faktor gesehen
	Revoked    string
}

type Dept struct{ ID, Name string }

type Input struct {
	Snap    Snapshot
	Org     string // "" = noch keine
	Key     bool   // Schlüssel der Organisation hinterlegt
	People  []Person
	Depts   []Dept
	LocksOK []string // Konten, bei denen ein Mensch das Sperren oder Entziehen bestätigt hat
	Recent  []string // Konten, denen das PDH in den letzten 24 Stunden ohne Rückfrage den Zugang genommen hat, gleich wie
}

// Cand: das Konto im Tresor, um das es bei einem Hinweis geht. Zugeordnet wird genau dieses, nicht „irgendeines mit der Adresse“.
type Cand struct {
	Account string `json:"account"`
	Email   string `json:"email"`
}

// Stray: Ein Mitglied trägt eine Kennung des PDH, zu der das PDH keine Person kennt.
type Stray struct {
	Account string `json:"account"`
	Email   string `json:"email"`
	User    string `json:"user"`
	Open    bool   `json:"open"` // nicht gesperrt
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
	NoteForeign   Note = "fremd"     // Adresse ist im Tresor, die Zuordnung ist aber nicht belegt
	NoteMissing   Note = "konto-weg" // zugeordnetes Konto gibt es nicht mehr
	NoteLeft      Note = "ausgetreten"
	NoteTwoFA     Note = "ohne-zweiten-faktor"
	NoteHand      Note = "von-hand-entzogen"
	NoteStaysHigh Note = "verwalter-ohne-recht" // Recht entzogen, ist im Tresor aber Verwalter
	NoteLocked    Note = "gesperrt"             // wieder aktiv, Konto noch gesperrt
	NoteNoReset   Note = "ohne-wiederherstellung"
	NoteMail      Note = "adresse-geaendert"   // PDH und Tresor kennen verschiedene Adressen
	NoteExtTwice  Note = "kennung-doppelt"     // mehrere Mitglieder tragen die Kennung der Person
	NoteLoose     Note = "ausgeschieden-offen" // ausgeschieden, das Konto ist aber nicht zugeordnet
	NoteOld       Note = "konto-ausgeschieden" // das Konto dieser Adresse gehört noch einer ausgeschiedenen Person
	NoteOther     Note = "konto-vergeben"      // … einer anderen, aktiven Person
	NoteLastOwner Note = "letzter-besitzer"    // ausgeschieden, wäre gesperrt aber der letzte „Besitzer“ mit Zugang
)

type Plan struct {
	Halt     []string // Einladen und Zurückgeben stehen still
	OrgHalt  string   // auch Entziehen und Gruppen stehen still
	Held     []string // Konten, die auf einen Menschen warten: weder sperren noch entziehen, und keine Gruppen
	OKLeft   []string // bestätigte Konten, bei denen es noch aussteht
	Lose     []string // Konten, die in diesem Durchgang ohne Rückfrage den Zugang verlieren
	Keep     []string // Besitzer, die das PDH nicht von selbst sperrt: Danach hätte keiner mehr Zugang
	Strays   []Stray
	Steps    []Step
	Groups   []ImportGroup
	GroupBad []string        // Gruppen, die das PDH nicht anfasst: jemand Unbekanntes steht darin
	Busy     map[string]bool // Abteilungen, deren Gruppe noch nicht stimmt
	Notes    map[string][]Note
	Cands    map[string]Cand   // je Person das Konto zum Hinweis
	Revoked  map[string]string // neuer Grund je Person
}

const (
	brakeMin  = 5 // erst darüber hält die Bremse an
	brakePart = 3 // … und nur, wenn es mehr als ein Drittel ist
)

// index: der Stand des Tresors, nach Kennung und Adresse nachschlagbar.
type index struct {
	acc    map[string]Account
	byMail map[string]Account
	mem    map[string]Member
	byExt  map[string][]string // Kennung der Person → Konten
	owner  map[string]*Person  // Konto → zugeordnete Person
}

func newIndex(in *Input) *index {
	ix := &index{map[string]Account{}, map[string]Account{}, map[string]Member{}, map[string][]string{}, map[string]*Person{}}
	for _, a := range in.Snap.Accounts {
		ix.acc[a.ID], ix.byMail[strings.ToLower(a.Email)] = a, a
	}
	for _, m := range in.Snap.Members {
		ix.mem[m.Account] = m
		if _, ok := ix.acc[m.Account]; ok && m.External != "" {
			ix.byExt[m.External] = append(ix.byExt[m.External], m.Account)
		}
	}
	for i, x := range in.People {
		if x.Account != "" {
			ix.owner[x.Account] = &in.People[i]
		}
	}
	return ix
}

// marked: nicht zugeordnete Konten mit der Kennung dieser Person. twice = es ist nicht eindeutig, welches ihres ist.
func (ix *index) marked(x Person) (ids []string, twice bool) {
	for _, a := range ix.byExt[x.User] {
		if a != x.Account && ix.owner[a] == nil {
			ids = append(ids, a)
		}
	}
	return ids, len(ids) > 1 || len(ids) == 1 && x.Account != ""
}

// known: das Konto unter einer der bekannten Adressen, das noch niemandem zugeordnet ist.
func (ix *index) known(mails ...string) (Account, bool) {
	for _, m := range mails {
		if a, ok := ix.byMail[strings.ToLower(m)]; ok && m != "" && ix.owner[a.ID] == nil {
			return a, true
		}
	}
	return Account{}, false
}

// Make plant einen Durchgang. Es entscheidet nur aus dem, was gemessen ist; jeder Schritt lässt sich wiederholen.
func Make(in Input) Plan {
	p := Plan{Notes: map[string][]Note{}, Cands: map[string]Cand{}, Revoked: map[string]string{}, Busy: map[string]bool{}}
	ix := newIndex(&in)
	p.halts(in)
	aim := p.aims(in, ix)
	p.owners(in, ix)
	p.brake(in, ix, aim)
	p.strays(in, ix)
	held := func(id string) bool { return slices.Contains(p.Held, id) || slices.Contains(p.Keep, id) }

	// Sperren hängt an nichts anderem als der Zuordnung
	for _, x := range in.People {
		if a, ok := ix.acc[x.Account]; ok && x.Gone != "" && a.Enabled && !held(a.ID) {
			p.Steps = append(p.Steps, Step{StepLock, x.User, a.ID, a.Email})
		}
	}
	for _, x := range in.People {
		note := func(n Note) { p.Notes[x.User] = append(p.Notes[x.User], n) }
		step := func(k StepKind, a, mail string) { p.Steps = append(p.Steps, Step{k, x.User, a, mail}) }
		cand := func(n Note, a Account) { note(n); p.Cands[x.User] = Cand{a.ID, a.Email} }
		a, has := ix.acc[x.Account]
		marks, twice := ix.marked(x)
		if twice && (x.Gone == "" || slices.ContainsFunc(marks, func(id string) bool { return ix.acc[id].Enabled })) {
			note(NoteExtTwice)
		}
		if x.Account == "" && len(marks) == 1 { // die Kennung hat das PDH vergeben: Das gilt auch für Ausgeschiedene
			step(StepLink, marks[0], ix.acc[marks[0]].Email)
			continue
		}
		if x.Gone != "" { // gesperrt ist das Konto schon oder gleich; dazu endet der Zugang zu den gemeinsamen Kennwörtern
			if x.Account == "" {
				mails := []string{x.Mail}
				if !x.EmailTwice {
					mails = append(mails, x.Email)
				}
				if b, ok := ix.known(mails...); ok && b.Enabled && !twice {
					cand(NoteLoose, b)
				}
				continue
			}
			if !has {
				note(NoteMissing)
			}
			if slices.Contains(p.Keep, x.Account) {
				note(NoteLastOwner)
			}
			m, is := ix.mem[x.Account]
			if mail := Email(a.Email); has && is && !m.Revoked() && m.Role == RoleUser && mail != "" && p.OrgHalt == "" && !held(a.ID) {
				step(StepRevoke, a.ID, mail)
			}
			continue
		}
		switch {
		case x.Account != "" && !has:
			note(NoteMissing)
			continue
		case x.Account == "":
			if twice || !x.May || !x.Consent {
				continue
			}
			old, taken := ix.byMail[x.Email]
			holder := ix.owner[old.ID]
			free, before := ix.known(x.Mail)
			switch {
			case taken && holder != nil && holder.Gone != "":
				cand(NoteOld, old)
			case x.EmailTwice:
				note(NoteTwice)
			case x.Email == "":
				note(NoteNoEmail)
			case taken && holder != nil:
				note(NoteOther)
			case taken: // nie ein zweites Mal einladen
				cand(NoteForeign, old)
			case before:
				cand(NoteForeign, free)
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
		m, is := ix.mem[a.ID]
		mail := Email(a.Email)
		switch {
		case !is && !x.May:
		case !is && x.MemberSeen:
			note(NoteLeft)
		case !is:
			if mail != "" && !moved && !twice && x.Consent && len(p.Halt) == 0 {
				step(StepInvite, a.ID, mail)
			}
		case !x.May && !m.Revoked():
			if m.Role != RoleUser {
				note(NoteStaysHigh)
			} else if mail != "" && p.OrgHalt == "" && !held(a.ID) {
				step(StepRevoke, a.ID, mail)
			}
		case m.Revoked() && x.May:
			why := x.Revoked
			if why == "" { // den Tresor vermutet das PDH nur dahinter, wenn es den fehlenden Faktor vorher gesehen hat
				why = RevokedHand
				if !a.TwoFA && x.SeenOpen {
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
			if m.External != x.User && mail != "" && p.OrgHalt == "" && !twice {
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
	p.groups(in, ix, aim)
	return p
}

// strays: Mitglieder mit einer Kennung des PDH, zu der es keine Person kennt (z. B. nach einer zurückgespielten Sicherung).
func (p *Plan) strays(in Input, ix *index) {
	for _, m := range in.Snap.Members {
		a, ok := ix.acc[m.Account]
		if ok && ValidID(m.External) && ix.owner[a.ID] == nil && !slices.ContainsFunc(in.People, func(x Person) bool { return x.User == m.External }) {
			p.Strays = append(p.Strays, Stray{a.ID, a.Email, m.External, a.Enabled})
		}
	}
}

// owners: Bliebe nach dem Sperren kein „Besitzer“ mit Zugang, könnte niemand mehr Personen bestätigen oder Konten
// wiederherstellen. Dann sperrt das PDH keinen von ihnen selbst; das entscheidet ein Mensch auf der Seite der Person.
func (p *Plan) owners(in Input, ix *index) {
	var gone []string
	for _, m := range in.Snap.Members {
		if m.Role != RoleOwner || m.Status != StatusConfirmed || !ix.acc[m.Account].Enabled || slices.Contains(in.LocksOK, m.Account) {
			continue
		}
		if x := ix.owner[m.Account]; x == nil || x.Gone == "" {
			return
		}
		gone = append(gone, m.Account)
	}
	p.Keep = gone
}

// brake: Verlören auf einmal viele den Zugang, wartet das auf einen Menschen – gleich ob durch Sperren, ein entzogenes Recht oder
// eine fehlende Abteilung. Bestätigt sind immer nur die gezeigten Konten; was das PDH an einem Tag schon genommen hat, zählt mit,
// jedes Konto einmal.
func (p *Plan) brake(in Input, ix *index, aim aims) {
	have, twice := pdhGroups(in.Snap)
	grouped := map[string]bool{}
	for _, g := range have {
		if !twice[g.External] && !ix.strangers(g) { // andere fasst das PDH nicht an, dort verliert niemand etwas
			for _, id := range g.Accounts {
				grouped[id] = true
			}
		}
	}
	count, lost := map[string]bool{}, map[string]bool{}
	for _, id := range in.Recent {
		count[id], lost[id] = true, true
	}
	var rest []string
	for _, x := range in.People {
		a, ok := ix.acc[x.Account]
		if !ok || !a.Enabled {
			continue
		}
		count[a.ID] = true
		m, is := ix.mem[a.ID]
		lose := x.Gone != ""
		if is && !m.Revoked() && p.OrgHalt == "" {
			lose = lose || !x.May && m.Role == RoleUser || in.Snap.Groups && grouped[a.ID] && !aim.in[a.ID]
		}
		switch {
		case !lose || slices.Contains(p.Keep, a.ID):
		case slices.Contains(in.LocksOK, a.ID):
			p.OKLeft = append(p.OKLeft, a.ID)
		default:
			rest, lost[a.ID] = append(rest, a.ID), true
		}
	}
	slices.Sort(rest)
	if len(rest) > 0 && len(lost) > brakeMin && len(lost)*brakePart > len(count) {
		p.Held = rest
	} else {
		p.Lose = rest
	}
}

// pdhGroups: die Gruppen des PDH im Tresor. twice = dieselbe Kennung steht mehrmals.
func pdhGroups(s Snapshot) (have map[string]Group, twice map[string]bool) {
	have, twice = map[string]Group{}, map[string]bool{}
	for _, g := range s.OrgGroup {
		if !strings.HasPrefix(g.External, GroupPrefix) {
			continue
		}
		if _, ok := have[g.External]; ok {
			twice[g.External] = true
		}
		have[g.External] = g
	}
	return have, twice
}

// strangers: In der Gruppe steht jemand, den das PDH nicht kennt.
func (ix *index) strangers(g Group) bool {
	return slices.ContainsFunc(g.Accounts, func(id string) bool { return ix.owner[id] == nil })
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

// aims: wer in die Gruppe seiner Abteilung gehört.
type aims struct {
	users map[string][]string // Abteilung → Personen
	in    map[string]bool     // Konten, die danach in einer Gruppe stehen
	wait  map[string]bool     // Gruppen (External), die gerade nicht zu bilden sind: Der Tresor kennt jemanden darin nicht eindeutig
}

func (p *Plan) aims(in Input, ix *index) aims {
	w := aims{map[string][]string{}, map[string]bool{}, map[string]bool{}}
	for _, x := range in.People {
		m, ok := ix.mem[x.Account]
		if x.Account == "" || !ok || x.Gone != "" || !x.May || !ix.acc[x.Account].Enabled || m.Revoked() || x.Dept == "" {
			continue
		}
		w.in[x.Account] = true
		if m.External == x.User && len(ix.byExt[x.User]) == 1 {
			w.users[x.Dept] = append(w.users[x.Dept], x.User)
			continue
		}
		for _, g := range in.Snap.OrgGroup { // erst nach dem Kennzeichnen; bis dahin bleibt sie, wo sie ist
			if slices.Contains(g.Accounts, x.Account) {
				w.wait[g.External] = true
			}
		}
	}
	return w
}

// groups: je Abteilung eine Gruppe. Der Tresor ersetzt die Mitglieder einer Gruppe immer ganz; geschickt wird nur, was abweicht.
// Wer die Abteilung wechselt, verlässt die alte Gruppe erst, wenn er in der neuen wirklich zu sehen ist.
func (p *Plan) groups(in Input, ix *index, aim aims) {
	if p.OrgHalt != "" || !in.Snap.Groups {
		return
	}
	names := map[string]string{}
	for _, d := range in.Depts {
		names[d.ID] = strings.TrimSpace(d.Name)
	}
	have, twice := pdhGroups(in.Snap)
	stay := map[string][]string{} // Gruppe → Personen, die auf ihre neue warten
	for d, us := range aim.users {
		to := GroupPrefix + d
		for _, u := range us {
			acc := ix.byExt[u][0]
			if !twice[to] && slices.Contains(have[to].Accounts, acc) {
				continue
			}
			for e, g := range have {
				if e != to && slices.Contains(g.Accounts, acc) {
					stay[e] = append(stay[e], u)
					p.Busy[strings.TrimPrefix(e, GroupPrefix)] = true
				}
			}
		}
	}
	ids := map[string]bool{}
	for d := range aim.users {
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
		users := append(slices.Clone(aim.users[dept]), stay[e]...)
		slices.Sort(users)
		target := make([]string, 0, len(users))
		for _, u := range users {
			target = append(target, ix.byExt[u][0])
		}
		slices.Sort(target)
		now := slices.Clone(g.Accounts)
		slices.Sort(now)
		if exists && slices.Equal(now, target) && g.Name == name && !twice[e] {
			continue
		}
		p.Busy[dept] = true
		if name == "" {
			name = "Abteilung"
		}
		if twice[e] || ix.strangers(g) {
			p.GroupBad = append(p.GroupBad, name)
			continue
		}
		if len(p.Held) > 0 || aim.wait[e] {
			continue
		}
		p.Groups = append(p.Groups, ImportGroup{External: e, Name: name, Members: append([]string{}, users...)})
	}
}

// Restlaufzeit gesperrter Konten.
const KeepLocked = 90 * 24 * time.Hour
