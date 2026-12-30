// Package vaultnode: der Stand des Kennwort-Tresors im Verbund. Update-Agent und pdh-ha benutzen dieselben Formen.
//
// Der Stand liegt als Kommentar in PostgreSQL und wandert so mit der Replikation: an der Rolle pdh_tresor, was gewollt ist, an der
// Datenbank pdh_tresor, von welcher Version ihre Tabellen stammen. Beides ist für jeden Datenbankbenutzer lesbar – nie
// Geheimnisse hineinschreiben.
package vaultnode

import (
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	User = "pdh_tresor" // Benutzer, Rolle und Datenbank
	Unit = "pdh-tresor"

	DataDir = "/var/lib/pdh-tresor"
	ConfDir = "/etc/pdh-tresor"

	// Quellen der Datei-Spiegelung
	DataLabel = "tresor"
	ConfLabel = "tresor-etc"

	// ReadyFile: Meldung des Update-Agenten für pdh-ha (NodeInfo)
	ReadyFile = "/var/lib/pdh-tresor-meta/bereit.json"

	On   = "an"
	Off  = "aus"
	Gone = "entfernt"

	head = "pdh-tresor"
)

// Stand: was am Tresor gewollt ist.
type Stand struct {
	Nr      int64  // zählt mit jeder Änderung hoch
	Soll    string // On, Off, Gone; "" = noch kein Stand
	Live    bool   // unter seiner Adresse erreichbar
	Name    string
	Port    int
	Rev     string // übernommene Angaben (vergibt das PDH)
	MailRev string
	TestRev string
	TestAt  int64 // Unix-Zeit
	UID     int
	GID     int
	Env     string // SHA-256 der tresor.env
	Next    string // angekündigte Version: der andere Server legt sie bereit
	Version string // Stand der Tabellen (Kommentar der Datenbank)
}

var (
	wordRe    = regexp.MustCompile(`^[A-Za-z0-9._-]{1,253}$`)
	versionRe = regexp.MustCompile(`^1\.[0-9]{1,4}\.[0-9]{1,4}$`)
)

// Query liefert eine Zeile mit sechs Spalten, getrennt durch „|“; siehe ParseRow.
const Query = `SELECT (pg_is_in_recovery() OR current_setting('default_transaction_read_only')::boolean)::text, pg_is_in_recovery()::text, ` +
	`(SELECT count(*) FROM pg_roles WHERE rolname = 'pdh_tresor')::text, (SELECT count(*) FROM pg_database WHERE datname = 'pdh_tresor')::text, ` +
	`COALESCE((SELECT shobj_description(oid, 'pg_authid') FROM pg_roles WHERE rolname = 'pdh_tresor'), ''), ` +
	`COALESCE((SELECT shobj_description(oid, 'pg_database') FROM pg_database WHERE datname = 'pdh_tresor'), '')`

// DB: Antwort auf Query.
type DB struct {
	Stand
	ReadOnly bool // nichts zu schreiben: Standby oder abgeschottet
	Standby  bool
	Role     bool // es gibt die Rolle
	Exists   bool // … und die Datenbank
}

var ErrStand = errors.New("der Stand des Tresors in der Datenbank ist nicht lesbar")

func ParseRow(row string) (d DB, err error) {
	f := strings.Split(strings.TrimRight(row, "\r\n"), "|")
	if len(f) != 6 {
		return d, ErrStand
	}
	d.ReadOnly, d.Standby, d.Role, d.Exists = f[0] == "true", f[1] == "true", f[2] == "1", f[3] == "1"
	if d.Stand, err = Parse(f[4]); err != nil {
		return d, err
	}
	d.Version = ParseVersion(f[5])
	return d, nil
}

// ParseVersion: Kommentar der Datenbank; "" = keiner.
func ParseVersion(s string) string {
	if v, ok := strings.CutPrefix(s, head+" stand="); ok && versionRe.MatchString(v) {
		return v
	}
	return ""
}

// Parse liest den Kommentar der Rolle. Ein leerer Kommentar ist kein Fehler.
func Parse(s string) (st Stand, err error) {
	w := strings.Fields(s)
	if len(w) == 0 {
		return st, nil
	}
	if w[0] != head {
		return st, ErrStand
	}
	for _, kv := range w[1:] {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || !wordRe.MatchString(v) {
			return Stand{}, ErrStand
		}
		var nerr error
		switch k {
		case "nr":
			st.Nr, nerr = strconv.ParseInt(v, 10, 64)
		case "soll":
			st.Soll = v
		case "live":
			st.Live = v == "1"
		case "name":
			st.Name = v
		case "port":
			st.Port, nerr = strconv.Atoi(v)
		case "rev":
			st.Rev = v
		case "mail":
			st.MailRev = v
		case "test":
			st.TestRev = v
		case "test_at":
			st.TestAt, nerr = strconv.ParseInt(v, 10, 64)
		case "uid":
			st.UID, nerr = strconv.Atoi(v)
		case "gid":
			st.GID, nerr = strconv.Atoi(v)
		case "env":
			st.Env = v
		case "next":
			st.Next = v
		}
		if nerr != nil {
			return Stand{}, ErrStand
		}
	}
	if st.Soll != On && st.Soll != Off && st.Soll != Gone {
		return Stand{}, ErrStand
	}
	return st, nil
}

// Comment: der Kommentar für die Rolle. Alle Werte bestehen nur aus Buchstaben, Ziffern, Punkt und Strich.
func (st Stand) Comment() (string, error) {
	out := []string{head, "nr=" + strconv.FormatInt(st.Nr, 10), "soll=" + st.Soll}
	add := func(k, v string) {
		if v != "" && v != "0" {
			out = append(out, k+"="+v)
		}
	}
	if st.Live {
		add("live", "1")
	}
	add("name", st.Name)
	add("port", strconv.Itoa(st.Port))
	add("rev", st.Rev)
	add("mail", st.MailRev)
	add("test", st.TestRev)
	add("test_at", strconv.FormatInt(st.TestAt, 10))
	add("uid", strconv.Itoa(st.UID))
	add("gid", strconv.Itoa(st.GID))
	add("env", st.Env)
	add("next", st.Next)
	s := strings.Join(out, " ")
	back, err := Parse(s)
	st.Version = ""
	if err != nil || back != st {
		return "", ErrStand
	}
	return s, nil
}

// NodeInfo: was ein Server über sich meldet (bereit.json, Lebenszeichen).
type NodeInfo struct {
	At       time.Time `json:"at"`
	Ready    bool      `json:"ready"`             // könnte den Tresor übernehmen
	Problem  string    `json:"problem,omitempty"` // warum nicht
	Programs []string  `json:"programs,omitempty"`
}

// MaxAge: Eine ältere Meldung zählt nicht mehr.
const MaxAge = 20 * time.Minute

// Clip begrenzt, was ins Lebenszeichen geht.
func (n NodeInfo) Clip() NodeInfo {
	if r := []rune(n.Problem); len(r) > 300 {
		n.Problem = string(r[:300]) + " …"
	}
	if len(n.Programs) > 6 {
		n.Programs = n.Programs[len(n.Programs)-6:]
	}
	return n
}
