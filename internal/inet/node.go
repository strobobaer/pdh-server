package inet

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Verbund: Beide Server sollen dieselben Zertifikate und denselben Proxy haben. pdh-ha überträgt den gewünschten Stand
// (Bundle) und meldet den vorhandenen (NodeInfo) mit dem Lebenszeichen; angewendet wird an jedem Server nur im Skript.

const (
	CertDir  = "/etc/pdh/internet/certs"
	StateDir = "/var/lib/pdh-internet"

	KeyEmpty = "leer" // Kennung eines Servers ohne Zertifikat und Proxy

	maxBundle = 3 << 20
	noteMax   = 400
)

// MaxBundle: größte angenommene Übertragung.
const MaxBundle = maxBundle

// Bundle: der ganze gewünschte Stand. Pass ist das Kennwort des Proxys: nur im Speicher und auf den gesicherten Wegen zwischen
// Agent, pdh-ha und dem anderen Server, nie in Protokoll oder Ablage.
type Bundle struct {
	Certs []string `json:"certs"` // PEM, je Eintrag ein Zertifikat
	Proxy *Proxy   `json:"proxy,omitempty"`
	Pass  string   `json:"pass,omitempty"`
	Ident string   `json:"ident,omitempty"` // eigenes Zertifikat samt Schlüssel, geheim wie das Kennwort
}

// NodeApply: Auftrag an den Agenten eines Servers.
type NodeApply struct {
	From      string `json:"from"` // Server, der den Auftrag führt, und seine Amtszeit
	Term      uint64 `json:"term"`
	Role      string `json:"role"` // Rolle des Servers, der ihn ausführt: RoleActive oder RolePassive
	ID        string `json:"id"`
	Action    string `json:"action"`
	By        string `json:"by"`
	Docker    bool   `json:"docker"`
	Nextcloud string `json:"nextcloud"`
	Frist     int    `json:"frist"` // Sekunden bis zur Rücknahme ohne Bestätigung
	Bundle    Bundle `json:"bundle"`
}

// Rollen, wie sie auch das Skript nennt.
const (
	RoleActive  = "aktiv"
	RolePassive = "passiv"
)

func rooted(root, p string) string { return filepath.Join(root, filepath.FromSlash(p)) }

// ReadCerts liest die Stammzertifikate dieses Servers (PEM); root = "" am Server.
func ReadCerts(root string) ([]string, error) {
	out := []string{}
	files, _ := filepath.Glob(rooted(root, CertDir+"/pdh-internet-*.crt"))
	slices.Sort(files)
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		c, err := Installed(raw)
		if err != nil {
			return nil, err
		}
		out = append(out, c.PEM)
	}
	return out, nil
}

// ReadBundle liest den Stand dieses Servers. Unlesbares, auch ein unbrauchbares eigenes Zertifikat, ist ein Fehler: Ein halber Stand
// geht nie weiter.
func ReadBundle(root string) (b Bundle, err error) {
	if b.Certs, err = ReadCerts(root); err != nil {
		return b, err
	}
	s, err := ReadProxyStand(root)
	if errors.Is(err, os.ErrNotExist) {
		if _, e := os.Lstat(rooted(root, ProxyDir+"/conf")); e == nil {
			return b, errors.New("conf unvollständig")
		}
		return b, nil
	} else if err != nil {
		return b, err
	}
	if err := s.Secrets(); err != nil {
		return b, err
	}
	b.Proxy, b.Pass, b.Ident = &s.Proxy, s.Pass, s.Ident
	return b, nil
}

// Key: Kennung zum Vergleich zweier Server. Der Proxy zählt mit seiner Kennung, sie wechselt mit jeder Änderung, auch des
// Kennworts. Aus dem Kennwort selbst entsteht nichts: Die Kennung steht im Lebenszeichen und auf der Seite.
func (b Bundle) Key() string {
	if len(b.Certs) == 0 && b.Proxy == nil {
		return KeyEmpty
	}
	var parts []string
	for _, c := range b.Certs {
		fp := "?"
		if i, err := Installed([]byte(c)); err == nil {
			fp = i.Fingerprint
		}
		parts = append(parts, fp)
	}
	slices.Sort(parts)
	if p := b.Proxy; p != nil {
		parts = append(parts, "proxy "+p.ID+" "+p.URL+" "+p.User+" "+strings.Join(p.Direct, " "))
		if p.Cert != "" { // ohne Zertifikat bleibt die Kennung dieselbe wie bei älteren Fassungen
			parts = append(parts, "cert "+p.Cert)
		}
	}
	s := sha256.Sum256([]byte(strings.Join(parts, "\n")))
	return hex.EncodeToString(s[:8])
}

// NodeInfo: Stand eines Servers fürs Lebenszeichen (klein, ohne Geheimnisse).
type NodeInfo struct {
	At    time.Time `json:"at"`
	Age   float64   `json:"age"`             // Sekunden seit dem Lesen
	Key   string    `json:"key"`             // "" = nicht lesbar
	Certs int       `json:"certs"`           // Zahl der Stammzertifikate
	Proxy string    `json:"proxy,omitempty"` // Adresse, ohne Benutzer
	Now   *Change   `json:"now,omitempty"`   // letzte Änderung
	Loose bool      `json:"loose,omitempty"` // hinterlegt, aber im System nicht (ganz) eingetragen
	Held  bool      `json:"held,omitempty"`  // Now sperrt andere Aufträge (Change.Holds)
	Ident bool      `json:"ident,omitempty"` // diese Fassung kann ein eigenes Zertifikat
}

// Blocks: Hier ist eine Änderung offen, die ein Update sperrt.
func (n *NodeInfo) Blocks() bool { return n != nil && n.Held }

// entered: Steht der hinterlegte Stand auch im System? Dateien allein (z. B. aus einer fremden Kopie von /etc/pdh) bewirken nichts.
func entered(root string, b Bundle) bool {
	for _, c := range b.Certs {
		i, err := Installed([]byte(c))
		if err != nil {
			return false
		}
		raw, err := os.ReadFile(rooted(root, "/usr/local/share/ca-certificates/pdh-internet-"+i.Fingerprint+".crt"))
		if got, e := Installed(raw); err != nil || e != nil || got.Fingerprint != i.Fingerprint {
			return false
		}
	}
	if b.Proxy == nil {
		return true
	}
	// Das Skript verteilt die Dateien unverändert: Was anders aussieht, gehört zu einem früheren Stand
	same := func(name, target string) bool {
		want, err := os.ReadFile(rooted(root, ProxyDir+"/"+name))
		got, e := os.ReadFile(rooted(root, target))
		return err == nil && e == nil && bytes.Equal(want, got)
	}
	return same("apt", "/etc/apt/apt.conf.d/96pdh-internet") &&
		(!b.Proxy.NeedsRelay() || same("unit", "/etc/systemd/system/pdh-internet.service"))
}

// ReadNode liest den Stand dieses Servers.
func ReadNode(root string, now time.Time) *NodeInfo {
	n := &NodeInfo{At: now, Ident: true}
	if b, err := ReadBundle(root); err == nil {
		n.Key, n.Certs, n.Loose = b.Key(), len(b.Certs), !entered(root, b)
		if b.Proxy != nil {
			n.Proxy = clip(b.Proxy.URL, 300)
		}
	}
	st, _ := os.ReadFile(rooted(root, StateDir+"/state"))
	note, _ := os.ReadFile(rooted(root, StateDir+"/hinweis"))
	if c := ParseChange(st, note); c != nil {
		for _, s := range []*string{&c.Msg, &c.Warn, &c.Note} {
			*s = clip(*s, noteMax)
		}
		c.By, c.ConfirmedBy, c.ID, c.Phase = clip(c.By, 80), clip(c.ConfirmedBy, 80), clip(c.ID, 64), clip(c.Phase, 20)
		n.Now, n.Held = c, c.Holds(root, now)
	}
	return n
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// Phasen eines Auftrags im Verbund.
const (
	JobPeer    = "peer"    // am anderen Server
	JobSelf    = "self"    // an diesem Server
	JobWait    = "wait"    // wartet auf die Bestätigung
	JobConfirm = "confirm" // bestätigt, der andere Server zieht nach
	JobBack    = "back"    // wird zurückgenommen
	JobDone    = "done"
	JobFailed  = "failed"
)

// Job: Auftrag im Verbund, wie ihn pdh-ha führt.
type Job struct {
	ID      string    `json:"id"`
	By      string    `json:"by"`
	Action  string    `json:"action"`
	Sync    bool      `json:"sync,omitempty"` // „Angleichen“: nur der andere Server
	Auto    bool      `json:"auto,omitempty"` // von selbst nachgeholt
	Lost    bool      `json:"lost,omitempty"` // gleicht nach einem Ausfall auf den vorigen Stand an
	Phase   string    `json:"phase"`
	Msg     string    `json:"msg,omitempty"`
	Started time.Time `json:"started"`
	Changed time.Time `json:"changed"`
}

func (j *Job) Open() bool {
	return j != nil && j.ID != "" && j.Phase != JobDone && j.Phase != JobFailed
}

// ClusterView: Sicht des Verbunds für die Seite (GET /v1/internet von pdh-ha).
type ClusterView struct {
	Active   bool      `json:"active"` // dieser Server ist der aktive
	SelfID   string    `json:"self_id"`
	PeerID   string    `json:"peer_id"`
	PeerSeen bool      `json:"peer_seen"`
	Self     *NodeInfo `json:"self,omitempty"`
	Peer     *NodeInfo `json:"peer,omitempty"` // nil = unbekannt, z. B. ältere Version
	Job      *Job      `json:"job,omitempty"`
	Witness  string    `json:"witness,omitempty"`
	Err      string    `json:"err,omitempty"` // Zustand des Verbunds nicht lesbar
}

// Vergleich der beiden Server.
const (
	Same    = "same"
	Differs = "differs"
	Unknown = "unknown"
)

// Compare: gleich, abweichend oder unbekannt. Solange eine Änderung läuft, ist nichts abweichend. Kann der andere Server seinen
// eigenen Stand nicht lesen, ist er abweichend: „Angleichen“ stellt ihn wieder her.
func (v *ClusterView) Compare() string {
	switch {
	case v == nil || !v.PeerSeen || v.Self == nil || v.Peer == nil || v.Self.Key == "":
		return Unknown
	case v.Self.Key == v.Peer.Key && !v.Self.Loose && !v.Peer.Loose:
		return Same
	}
	return Differs
}

// Busy: Eine Änderung ist offen, hier, am anderen Server oder als Auftrag.
func (v *ClusterView) Busy() bool {
	return v != nil && (v.Job.Open() || v.Self != nil && v.Self.Now.Open() || v.PeerSeen && v.Peer != nil && v.Peer.Now.Open())
}

// PeerProbe: „Verbindung prüfen“ am anderen Server.
type PeerProbe struct {
	ID      string   `json:"id"`
	Results []Result `json:"results,omitempty"`
	Err     string   `json:"err,omitempty"`
}

// ProbeAsk: Prüfauftrag an einen Server; Proxy samt Kennwort nur für neue Angaben.
type ProbeAsk struct {
	Keys  []string `json:"keys"`
	PEM   string   `json:"pem,omitempty"`
	Proxy *Proxy   `json:"proxy,omitempty"`
	Pass  string   `json:"pass,omitempty"`
	Ident string   `json:"ident,omitempty"`
}

// CheckIdent: Zertifikat, Schlüssel und Fingerabdruck gehören zusammen. Ein inzwischen abgelaufenes geht mit: Beide Server sollen
// denselben Stand haben.
func (p Proxy) CheckIdent(ident string) error {
	if p.Cert == "" {
		if ident != "" {
			return errors.New("Zertifikat ohne Fingerabdruck")
		}
		return nil
	}
	if !strings.HasPrefix(p.URL, "https://") {
		return errIdentHTTP
	}
	if len(ident) > maxIdent {
		return errors.New("Zertifikat zu groß")
	}
	c, err := IdentInfo([]byte(ident))
	if err != nil || c.Fingerprint != p.Cert {
		return errors.New("Zertifikat passt nicht zum Fingerabdruck")
	}
	_, err = identPair(ident)
	return err
}

// Check prüft einen übertragenen Proxy noch einmal wie eine Eingabe.
func (p Proxy) Check(pass, ident string) error {
	if err := p.CheckIdent(ident); err != nil {
		return err
	}
	if u, err := ParseProxyURL(p.URL); err != nil {
		return err
	} else if u != p.URL {
		return fmt.Errorf("Adresse %q", ShowAddr(p.URL))
	}
	if err := CheckLogin(p.User, pass); err != nil {
		return err
	}
	l, err := ParseExceptions(strings.Join(p.Direct, "\n"))
	if err == nil && !slices.Equal(l, p.Direct) && len(p.Direct) > 0 {
		err = errors.New("Ausnahmen")
	}
	return err
}
