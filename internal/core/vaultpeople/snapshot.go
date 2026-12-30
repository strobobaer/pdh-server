// Package vaultpeople: Personen und Abteilungen des Kennwort-Tresors (Vaultwarden), Etappe 3.
//
// Hier liegen der Stand, den der Update-Agent aus dem Tresor liest, und die Planung, was das PDH daraufhin tut. Beides
// kommt ohne Datenbank und Netz aus. Der Stand enthält nie Einträge, Schlüssel oder Namen von Sammlungen.
package vaultpeople

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Account: ein Konto im Tresor.
type Account struct {
	ID         string    `json:"id"`
	Email      string    `json:"email"`
	Enabled    bool      `json:"enabled"`
	Registered bool      `json:"registered"` // Master-Kennwort vergeben
	TwoFA      bool      `json:"twofa"`
	App        bool      `json:"app"` // Handy-App, Erweiterung oder Programm verbunden
	LastSeen   time.Time `json:"last_seen,omitzero"`
}

// Zustände einer Mitgliedschaft. Entzogen: im Tresor −128 + bisheriger Zustand (oder −1).
const (
	StatusInvited   = 0
	StatusAccepted  = 1
	StatusConfirmed = 2
)

const (
	RoleOwner = 0
	RoleAdmin = 1
	RoleUser  = 2
)

// Member: Mitgliedschaft in der Organisation.
type Member struct {
	Account  string `json:"account"`
	Status   int    `json:"status"`
	Role     int    `json:"role"`
	External string `json:"external"` // Kennung der Person im PDH
	Recovery bool   `json:"recovery"` // Kontowiederherstellung eingerichtet
}

func (m Member) Revoked() bool { return m.Status < 0 }

// Group: Gruppe der Organisation; External „pdh-abt-<Abteilung>“ = vom PDH gepflegt.
type Group struct {
	External    string   `json:"external"`
	Name        string   `json:"name"`
	Accounts    []string `json:"accounts"`
	Collections int      `json:"collections"`
	Managers    []string `json:"managers"` // Konten, die eine Sammlung dieser Gruppe verwalten
}

type Policy struct {
	Type    int    `json:"type"`
	Enabled bool   `json:"enabled"`
	Data    string `json:"data"`
}

type Org struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	HasKey bool   `json:"has_key"`
}

// Snapshot: der Stand des Tresors, in einem Zug gelesen.
type Snapshot struct {
	Version  string    `json:"version"`
	Live     bool      `json:"live"`
	MailOK   bool      `json:"mail_ok"`
	Groups   bool      `json:"groups_on"` // der Dienst kennt Gruppen (tresor.env)
	Orgs     []Org     `json:"orgs"`
	Accounts []Account `json:"accounts"`
	Members  []Member  `json:"members"`
	OrgGroup []Group   `json:"groups"`
	Policies []Policy  `json:"policies"`
}

// ImportMember und ImportGroup: was über die Verzeichnis-Schnittstelle des Tresors geht.
type ImportMember struct {
	Email    string `json:"email"`
	External string `json:"external"`
	Revoke   bool   `json:"revoke,omitempty"`
}

type ImportGroup struct {
	External string   `json:"external"`
	Name     string   `json:"name"`
	Members  []string `json:"members"` // Kennungen der Personen im PDH
}

const GroupPrefix = "pdh-abt-"

var (
	uuidRe  = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	emailRe = regexp.MustCompile(`^[^\s@"'<>(),;:\\]{1,64}@[a-z0-9](?:[a-z0-9.-]{0,251}[a-z0-9])?$`)
)

// ValidID: Kennung in der Schreibweise des Tresors (Kleinbuchstaben).
func ValidID(s string) bool { return uuidRe.MatchString(s) }

// Email in der Schreibweise des Tresors; "" = unbrauchbar.
func Email(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if len(s) > 254 || !emailRe.MatchString(s) || !strings.Contains(s[strings.LastIndexByte(s, '@'):], ".") {
		return ""
	}
	return s
}

// CheckImport prüft eine Übergabe, bevor sie an den Tresor geht.
func CheckImport(ms []ImportMember, gs []ImportGroup) error {
	if len(ms) > 500 || len(gs) > 1000 || len(ms)+len(gs) == 0 {
		return errors.New("Zu viele oder keine Angaben")
	}
	for _, m := range ms {
		if Email(m.Email) != m.Email || m.Email == "" || !ValidID(m.External) {
			return errors.New("Eine Person hat keine brauchbare Adresse")
		}
	}
	for _, g := range gs {
		if !ValidID(strings.TrimPrefix(g.External, GroupPrefix)) || !strings.HasPrefix(g.External, GroupPrefix) || g.Name == "" || len(g.Name) > 200 {
			return errors.New("Eine Gruppe ist ungültig")
		}
		for _, id := range g.Members {
			if !ValidID(id) {
				return errors.New("Eine Gruppe ist ungültig")
			}
		}
	}
	return nil
}

// Richtlinien der Organisation, wie sie im Tresor heißen.
const (
	polTwoFA     = 0
	polPassword  = 1
	polSingleOrg = 3
	polRecovery  = 8

	MinPassword = 14
)

// MissingPolicies: welche Pflicht-Richtlinien fehlen (Entwurf Abschnitt 5).
func MissingPolicies(ps []Policy) []string {
	on := map[int]Policy{}
	for _, p := range ps {
		if p.Enabled {
			on[p.Type] = p
		}
	}
	var out []string
	if _, ok := on[polSingleOrg]; !ok {
		out = append(out, "Einzelne Organisation")
	}
	var rec struct {
		Auto bool `json:"autoEnrollEnabled"`
	}
	if p, ok := on[polRecovery]; !ok || json.Unmarshal([]byte(p.Data), &rec) != nil || !rec.Auto {
		out = append(out, "Kontowiederherstellungsverwaltung mit automatischer Registrierung")
	}
	if _, ok := on[polTwoFA]; !ok {
		out = append(out, "Zwei-Faktor-Authentifizierung verlangen")
	}
	var pw struct {
		Min int `json:"minLength"`
	}
	if p, ok := on[polPassword]; !ok || json.Unmarshal([]byte(p.Data), &pw) != nil || pw.Min < MinPassword {
		out = append(out, fmt.Sprintf("Master-Passwort-Anforderungen mit mindestens %d Zeichen", MinPassword))
	}
	return out
}
