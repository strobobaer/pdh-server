package main

// SSH-Zugang über Cloudflare: Schlüssel erstellen und übernehmen (Entwurf 2026-12-18-ssh-schluessel).
// Der Agent verwaltet NUR Zeilen mit der Kennzeichnung „pdh-ssh-key“ in der authorized_keys des Dienstbenutzers
// (Benutzer der Einheit pdh, nie root, nie aus Angaben des Aufrufers). Er ändert weder sshd noch dessen
// Einstellungen und löscht nie Schlüssel, die er nicht selbst angelegt hat.
//
//   GET  /v1/ssh/key           → Stand: Benutzer, Datei, öffentliche Schlüssel samt Fingerabdruck
//   POST /v1/ssh/key/generate  → neuer ed25519-Schlüssel; öffentlicher Teil kommt in die Datei, der private Teil
//                                steht genau einmal in dieser Antwort (nie gespeichert, nie protokolliert)
//   POST /v1/ssh/key/adopt     {public, label} → fremden öffentlichen Schlüssel prüfen und übernehmen
//   POST /v1/ssh/key/remove    {fingerprint}   → nur einen vom PDH angelegten Schlüssel wieder entfernen
//
// Sicherheit: Alle Dateizugriffe laufen über os.Root im Heimverzeichnis (kein Verlassen über Verknüpfungen),
// Heimverzeichnis, .ssh und authorized_keys müssen dem Benutzer gehören und dürfen nicht für Gruppe/andere
// beschreibbar sein, Verknüpfungen werden abgelehnt, geschrieben wird atomar (Temporärdatei 0600, dann Umbenennen),
// vorher entsteht eine Sicherung (die letzten fünf bleiben). Die Schlüsselzeile wird nie in eine Shell gegeben.

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

const (
	sshKeyMarker  = "pdh-ssh-key"
	sshAuthMax    = 256 << 10
	sshBackupKeep = 5
	sshKeyLineMax = 4096
	sshRSAMinBits = 3072
	sshBakPrefix  = "authorized_keys.pdh-bak-"
	sshAuthName   = "authorized_keys"
	// sshFromOpt: die einzige Option, die der Agent selbst setzt – der Schlüssel gilt nur für Verbindungen, die
	// von dieser Maschine kommen (cloudflared leitet über 127.0.0.1 oder ::1 an den sshd weiter).
	sshFromOpt = `from="127.0.0.1,::1"`
	// Die beiden festen Einschränkungen des Agenten: keine Weiterleitung des SSH-Agenten und von X11 über diesen Schlüssel.
	sshNoFwdOpts = "no-agent-forwarding,no-X11-forwarding"
	sshDirScanMax = 1000
)

// sshKeyMu: alle Zugriffe auf die Datei nacheinander.
var sshKeyMu sync.Mutex

// Nähte für Tests (auf Windows gibt es weder Besitzer noch chown).
var (
	sshKeyOwner   = sshFileOwner
	sshKeyChown   = true
	sshKeyStrict  = true // Rechtebits prüfen (auf Windows in Tests aus)
	sshKeyNow     = time.Now
	sshKeyFPRe    = regexp.MustCompile(`^SHA256:[A-Za-z0-9+/]{43}$`)
	sshKeyLabelRe = regexp.MustCompile(`[^A-Za-z0-9@._-]`)
)

// sshKeyAllowed: erlaubte Schlüsselarten (keine Zertifikate, kein DSA).
var sshKeyAllowed = map[string]bool{
	ssh.KeyAlgoED25519:    true,
	ssh.KeyAlgoECDSA256:   true,
	ssh.KeyAlgoECDSA384:   true,
	ssh.KeyAlgoECDSA521:   true,
	ssh.KeyAlgoRSA:        true,
	ssh.KeyAlgoSKED25519:  true,
	ssh.KeyAlgoSKECDSA256: true,
}

type sshKeyInfo struct {
	Type        string `json:"type"`
	Fingerprint string `json:"fingerprint"`
	Comment     string `json:"comment,omitempty"`
	Managed     bool   `json:"managed"`    // vom PDH angelegt oder übernommen (Kennzeichnung, nur eigene Optionen)
	Restricted  bool   `json:"restricted"` // gilt nur über den Tunnel (from="127.0.0.1,::1")
	Public      string `json:"public,omitempty"`
}

type sshKeyState struct {
	Available bool         `json:"available"`
	Reason    string       `json:"reason,omitempty"`
	Account   string       `json:"account,omitempty"`
	File      string       `json:"file,omitempty"`
	Keys      []sshKeyInfo `json:"keys,omitempty"`
	Others    int          `json:"others"` // Zeilen, die keine lesbaren Schlüssel sind (Kommentare nicht gezählt)
}

type sshKeyResult struct {
	Added       bool   `json:"added"`
	Removed     bool   `json:"removed"`
	Already     bool   `json:"already"`
	Fingerprint string `json:"fingerprint"`
	Type        string `json:"type"`
	Public      string `json:"public"`
	Account     string `json:"account"`
	Private     string `json:"private,omitempty"`
	Backup      string `json:"backup,omitempty"`
	Restricted  bool   `json:"restricted"`
	Managed     bool   `json:"managed"` // nur bei „already“: die vorhandene Zeile trägt die PDH-Kennzeichnung
}

// sshKeyErr: Fehler mit Kennung und Satz für die Anzeige.
type sshKeyErr struct {
	Code   int
	Reason string
}

func (e *sshKeyErr) Error() string { return e.Reason }

func sshFail(code int, format string, a ...any) error {
	return &sshKeyErr{Code: code, Reason: fmt.Sprintf(format, a...)}
}

// ── Prüfen ──────────────────────────────────────────────────────────────────

// sshKeyLabel: freiwillige Beschriftung – nur harmlose Zeichen, höchstens 40.
func sshKeyLabel(s string) string {
	s = sshKeyLabelRe.ReplaceAllString(strings.TrimSpace(s), "")
	if len(s) > 40 {
		s = s[:40]
	}
	return s
}

// sshKeyNormalize prüft eine einzelne öffentliche Schlüsselzeile und baut die Zeile, die wirklich geschrieben wird:
// „<Art> <Schlüssel> pdh-ssh-key[ <Beschriftung>]“. Optionen („command=…“, „from=…“), Zertifikate, mehrere Zeilen,
// Steuerzeichen, zu kurze RSA-Schlüssel und alte Arten werden abgelehnt; der Kommentar des Aufrufers wird nie übernommen.
func sshKeyNormalize(raw, label string) (string, ssh.PublicKey, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil, sshFail(400, "Bitte eine öffentliche Schlüsselzeile eintragen (sie beginnt mit „ssh-ed25519“ oder „ssh-rsa“).")
	}
	if len(raw) > sshKeyLineMax || strings.ContainsAny(raw, "\r\n\x00") {
		return "", nil, sshFail(400, "Es ist genau eine Zeile erlaubt (ohne Zeilenumbruch, höchstens %d Zeichen).", sshKeyLineMax)
	}
	for _, r := range raw {
		if (r < 0x20 && r != '\t') || r == 0x7f {
			return "", nil, sshFail(400, "Die Zeile enthält Steuerzeichen.")
		}
	}
	pk, comment, opts, rest, err := ssh.ParseAuthorizedKey([]byte(raw))
	if err != nil {
		return "", nil, sshFail(400, "Das ist keine öffentliche Schlüsselzeile (erwartet: „<Art> <Schlüssel> [Kommentar]“, zum Beispiel aus der Datei id_ed25519.pub).")
	}
	if len(opts) > 0 {
		return "", nil, sshFail(400, "Die Zeile enthält Optionen (zum Beispiel command= oder from=). Sie werden nicht übernommen; bitte nur „<Art> <Schlüssel>“ eintragen.")
	}
	if len(bytes.TrimSpace(rest)) > 0 {
		return "", nil, sshFail(400, "Es ist genau eine Zeile erlaubt.")
	}
	if !sshKeyAllowed[pk.Type()] {
		return "", nil, sshFail(400, "Die Schlüsselart %s wird nicht übernommen (erlaubt: ssh-ed25519, ecdsa, rsa ab %d Bit, FIDO-Schlüssel).", pk.Type(), sshRSAMinBits)
	}
	if pk.Type() == ssh.KeyAlgoRSA {
		if cp, ok := pk.(ssh.CryptoPublicKey); ok {
			if rk, ok := cp.CryptoPublicKey().(*rsa.PublicKey); ok && rk.N.BitLen() < sshRSAMinBits {
				return "", nil, sshFail(400, "Der RSA-Schlüssel ist zu kurz (%d Bit, mindestens %d).", rk.N.BitLen(), sshRSAMinBits)
			}
		}
	}
	lb := sshKeyLabel(label)
	if lb == "" {
		lb = sshKeyLabel(comment)
	}
	line := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pk))) + " " + sshKeyMarker
	if lb != "" && lb != sshKeyMarker {
		line += " " + lb
	}
	return line, pk, nil
}

// sshKeyParseFile liest die Zeilen der Datei: Schlüssel samt Kennzeichnung; Zeilen, die kein Schlüssel sind, zählen
// nur („others“) und bleiben unverändert.
func sshKeyParseFile(data []byte) (keys []sshKeyInfo, others int) {
	for _, ln := range strings.Split(string(data), "\n") {
		t := strings.TrimSpace(ln)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		pk, comment, opts, _, err := ssh.ParseAuthorizedKey([]byte(t))
		if err != nil {
			others++
			continue
		}
		c := comment
		if r := []rune(c); len(r) > 80 { // nach Zeichen kürzen, nie mitten in einem Zeichen
			c = string(r[:80])
		}
		own, from := sshOwnOptions(opts)
		keys = append(keys, sshKeyInfo{
			Type: pk.Type(), Fingerprint: ssh.FingerprintSHA256(pk), Comment: sshPrintable(c),
			Managed:    own && (comment == sshKeyMarker || strings.HasPrefix(comment, sshKeyMarker+" ")),
			Restricted: from,
			Public:  strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pk))),
		})
	}
	return keys, others
}

// sshOwnOptions: bestehen die Optionen nur aus dem, was der Agent selbst setzt (from=Loopback, no-agent-forwarding,
// no-X11-forwarding – jeweils höchstens einmal)? from: die Loopback-Einschränkung ist gesetzt. Keine Optionen zählen
// ebenfalls als eigen (Zeilen früherer Stände).
func sshOwnOptions(opts []string) (own, from bool) {
	seen := map[string]bool{}
	for _, o := range opts {
		switch o {
		case sshFromOpt, "no-agent-forwarding", "no-X11-forwarding":
			if seen[o] {
				return false, false
			}
			seen[o] = true
		default:
			return false, false
		}
	}
	return true, seen[sshFromOpt]
}

func sshPrintable(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
}

// ── Datei ───────────────────────────────────────────────────────────────────
//
// Alle Zugriffe laufen über geöffnete Handles: Das Heimverzeichnis und .ssh werden als os.Root geöffnet und danach
// am Handle geprüft (Art, Besitzer, Rechte); authorized_keys wird mit O_NOFOLLOW geöffnet und am Handle geprüft
// (normale Datei, Besitzer, ein Verweis, Größe). Der Besitzer neuer Dateien wird mit fchown am offenen Handle gesetzt,
// nie über einen Pfad.

// sshKeyTarget: Benutzer und Heimverzeichnis der Einheit pdh – sonst ein Satz, warum es nicht geht.
func (a *updateAgent) sshKeyTarget(ctx context.Context) (termAccount, error) {
	if a.mode != "systemd" {
		return termAccount{}, sshFail(503, "%s", sshDockerMsg)
	}
	acct, err := a.termAccountFor(ctx)
	if err != nil {
		return termAccount{}, sshFail(503, "%s", err.Error())
	}
	if acct.UID == "0" || acct.Name == "root" || acct.UID == "" {
		return termAccount{}, sshFail(503, "Der Dienst läuft als root – dort legt der Agent keine Schlüssel an.")
	}
	home := acct.Home
	if home == "" || !filepath.IsAbs(home) || filepath.Clean(home) != home || home == "/" || home == "/root" || strings.HasPrefix(home, "/proc") || strings.HasPrefix(home, "/sys") {
		return termAccount{}, sshFail(503, "Der Benutzer %s hat kein verwendbares Heimverzeichnis.", acct.Name)
	}
	return acct, nil
}

func sshOwned(fi os.FileInfo, uid string) bool {
	o, ok := sshKeyOwner(fi)
	return ok && o == uid
}

func sshIDs(acct termAccount) (int, int, error) {
	uid, e1 := strconv.Atoi(acct.UID)
	gid, e2 := strconv.Atoi(acct.GID)
	if e1 != nil || e2 != nil || uid <= 0 {
		return 0, 0, sshFail(503, "Benutzerkennung nicht lesbar.")
	}
	return uid, gid, nil
}

// sshFchown setzt den Besitzer am offenen Handle (nie über einen Pfad).
func sshFchown(f *os.File, acct termAccount) error {
	if !sshKeyChown {
		return nil
	}
	uid, gid, err := sshIDs(acct)
	if err != nil {
		return err
	}
	if err := f.Chown(uid, gid); err != nil {
		return sshFail(503, "Besitzer ließ sich nicht setzen.")
	}
	return nil
}

// sshOpenHome öffnet das Heimverzeichnis als os.Root (nichts darin führt über Verknüpfungen hinaus) und prüft es
// am geöffneten Handle.
func sshOpenHome(acct termAccount) (*os.Root, error) {
	if fi, err := os.Lstat(acct.Home); err != nil || fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return nil, sshFail(503, "Das Heimverzeichnis von %s ist nicht lesbar oder eine Verknüpfung.", acct.Name)
	}
	r, err := os.OpenRoot(acct.Home)
	if err != nil {
		return nil, sshFail(503, "Das Heimverzeichnis von %s ließ sich nicht öffnen.", acct.Name)
	}
	fi, err := r.Stat(".")
	if err != nil || !fi.IsDir() || !sshOwned(fi, acct.UID) || sshKeyStrict && fi.Mode().Perm()&0o022 != 0 {
		_ = r.Close()
		return nil, sshFail(503, "Das Heimverzeichnis von %s gehört nicht dem Benutzer oder ist für andere beschreibbar. Der Agent ändert dort nichts.", acct.Name)
	}
	return r, nil
}

// sshOpenSSH öffnet .ssh als eigenes os.Root und prüft es am Handle. create: legt .ssh mit 0700 an, wenn es fehlt.
func sshOpenSSH(home *os.Root, acct termAccount, create bool) (sub *os.Root, exists bool, err error) {
	fi, err := home.Lstat(".ssh")
	switch {
	case errors.Is(err, os.ErrNotExist):
		if !create {
			return nil, false, nil
		}
		if err := sshMkdirOwned(home, acct); err != nil {
			return nil, false, err
		}
	case err != nil:
		return nil, false, sshFail(503, "Der Ordner .ssh ist nicht lesbar.")
	case fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir():
		return nil, false, sshFail(503, "Der Ordner .ssh ist eine Verknüpfung oder kein Ordner. Der Agent ändert dort nichts.")
	}
	sub, err = home.OpenRoot(".ssh")
	if err != nil {
		return nil, false, sshFail(503, "Der Ordner .ssh ließ sich nicht öffnen.")
	}
	dfi, err := sub.Stat(".")
	if err != nil || !dfi.IsDir() {
		_ = sub.Close()
		return nil, false, sshFail(503, "Der Ordner .ssh ist nicht lesbar.")
	}
	if !sshOwned(dfi, acct.UID) || sshKeyStrict && dfi.Mode().Perm()&0o022 != 0 {
		_ = sub.Close()
		return nil, false, sshFail(503, "Der Ordner .ssh gehört nicht dem Benutzer %s oder ist für andere beschreibbar (sshd würde die Schlüssel ablehnen). Bitte von Hand korrigieren: chmod 700 und chown.", acct.Name)
	}
	return sub, true, nil
}

// sshStamp: Stand der Datei beim Lesen – vor dem Ersetzen erneut verglichen (ein gleichzeitiges ssh-copy-id soll
// nicht überschrieben werden).
type sshStamp struct {
	exists bool
	size   int64
	mod    time.Time
	fi     os.FileInfo // Gerät/Inode (os.SameFile)
}

// sshReadAuth liest authorized_keys am geöffneten Handle (leer, wenn es die Datei nicht gibt). os.Root.OpenFile
// folgt Verknüpfungen in der letzten Komponente, deshalb: Lstat zuerst (Verknüpfung, FIFO, Gerät → ablehnen),
// dann mit O_NOFOLLOW|O_NONBLOCK öffnen und am Handle gegenprüfen (gleiche Datei wie beim Lstat, normale Datei).
func sshReadAuth(sub *os.Root, acct termAccount) (data []byte, st sshStamp, err error) {
	lfi, err := sub.Lstat(sshAuthName)
	if errors.Is(err, os.ErrNotExist) {
		return nil, sshStamp{}, nil
	}
	if err != nil {
		return nil, sshStamp{}, sshFail(503, "authorized_keys ist nicht lesbar.")
	}
	if !lfi.Mode().IsRegular() {
		return nil, sshStamp{}, sshFail(503, "authorized_keys ist eine Verknüpfung oder keine normale Datei. Der Agent ändert sie nicht.")
	}
	f, err := sub.OpenFile(sshAuthName, os.O_RDONLY|sshNoFollow|sshNonBlock, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil, sshStamp{}, sshFail(409, "authorized_keys hat sich währenddessen geändert. Bitte noch einmal versuchen.")
	}
	if err != nil {
		return nil, sshStamp{}, sshFail(503, "authorized_keys ist nicht lesbar oder eine Verknüpfung. Der Agent ändert sie nicht.")
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, sshStamp{}, sshFail(503, "authorized_keys ist nicht lesbar.")
	}
	if !os.SameFile(lfi, fi) {
		return nil, sshStamp{}, sshFail(409, "authorized_keys hat sich währenddessen geändert. Bitte noch einmal versuchen.")
	}
	if !fi.Mode().IsRegular() {
		return nil, sshStamp{}, sshFail(503, "authorized_keys ist eine Verknüpfung oder keine normale Datei. Der Agent ändert sie nicht.")
	}
	if !sshOwned(fi, acct.UID) {
		return nil, sshStamp{}, sshFail(503, "authorized_keys gehört nicht dem Benutzer %s. Der Agent ändert sie nicht.", acct.Name)
	}
	if fi.Size() > sshAuthMax {
		return nil, sshStamp{}, sshFail(503, "authorized_keys ist größer als %d KiB. Der Agent ändert sie nicht.", sshAuthMax>>10)
	}
	b, err := io.ReadAll(io.LimitReader(f, sshAuthMax+1))
	if err != nil || len(b) > sshAuthMax {
		return nil, sshStamp{}, sshFail(503, "authorized_keys ist nicht lesbar.")
	}
	return b, sshStamp{exists: true, size: fi.Size(), mod: fi.ModTime(), fi: fi}, nil
}

// sshWriteFile schreibt eine neue Datei mit 0600 atomar (Temporärdatei im geöffneten .ssh, dann Umbenennen).
// expect != nil: vor dem Ersetzen muss die Datei noch so sein wie beim Lesen, sonst 409.
func sshWriteFile(sub *os.Root, acct termAccount, name string, data []byte, expect *sshStamp) error {
	var rnd [8]byte
	_, _ = rand.Read(rnd[:])
	tmp := ".pdh-tmp-" + hex.EncodeToString(rnd[:])
	f, err := sub.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|sshNoFollow, 0o600)
	if err != nil {
		return sshFail(503, "Die Temporärdatei ließ sich nicht anlegen.")
	}
	fail := func(e error) error {
		_ = f.Close()
		_ = sub.Remove(tmp)
		return e
	}
	if err := sshFchown(f, acct); err != nil {
		return fail(err)
	}
	if _, err := f.Write(data); err != nil {
		return fail(sshFail(503, "Schreiben nicht möglich."))
	}
	if err := f.Sync(); err != nil {
		return fail(sshFail(503, "Schreiben nicht möglich."))
	}
	if err := f.Close(); err != nil {
		_ = sub.Remove(tmp)
		return sshFail(503, "Schreiben nicht möglich.")
	}
	if expect != nil {
		fi, err := sub.Lstat(name)
		now := sshStamp{}
		if err == nil {
			now = sshStamp{exists: true, size: fi.Size(), mod: fi.ModTime(), fi: fi}
		} else if !errors.Is(err, os.ErrNotExist) {
			_ = sub.Remove(tmp)
			return sshFail(503, "authorized_keys ist nicht lesbar.")
		}
		same := now.exists == expect.exists && now.size == expect.size && now.mod.Equal(expect.mod)
		if same && now.fi != nil && expect.fi != nil && !os.SameFile(now.fi, expect.fi) {
			same = false // ersetzt (zum Beispiel durch ssh-copy-id), auch bei gleicher Größe und Zeit
		}
		if !same {
			_ = sub.Remove(tmp)
			return sshFail(409, "authorized_keys hat sich währenddessen geändert. Es wurde nichts geschrieben – bitte noch einmal versuchen.")
		}
	}
	if err := sub.Rename(tmp, name); err != nil {
		_ = sub.Remove(tmp)
		return sshFail(503, "Die Datei ließ sich nicht ersetzen.")
	}
	return nil
}

// sshBackup legt die Sicherung an und räumt alte weg (die letzten sshBackupKeep bleiben). Name: Zeitstempel.
func sshBackup(sub *os.Root, acct termAccount, old []byte) (string, error) {
	name := sshBakPrefix + sshKeyNow().UTC().Format("20060102-150405")
	// Gleiche Sekunde: Zähler anhängen, nie überschreiben.
	base := name
	for i := 0; i < 100; i++ {
		cand := base
		if i > 0 {
			cand += "-" + strconv.Itoa(i)
		}
		if _, err := sub.Lstat(cand); errors.Is(err, os.ErrNotExist) {
			name = cand
			break
		}
	}
	if err := sshWriteFile(sub, acct, name, old, nil); err != nil {
		return "", err
	}
	if d, err := sub.Open("."); err == nil {
		ents, _ := d.ReadDir(sshDirScanMax + 1)
		_ = d.Close()
		if len(ents) > sshDirScanMax {
			return name, nil // ungewöhnlich großer Ordner: nicht aufräumen, nichts weiter lesen
		}
		var baks []string
		for _, e := range ents {
			if strings.HasPrefix(e.Name(), sshBakPrefix) && e.Type().IsRegular() {
				baks = append(baks, e.Name())
			}
		}
		sort.Strings(baks)
		for len(baks) > sshBackupKeep {
			_ = sub.Remove(baks[0])
			baks = baks[1:]
		}
	}
	return name, nil
}

// ── Aktionen ────────────────────────────────────────────────────────────────

// sshKeyOpen: Heimverzeichnis und .ssh geöffnet; die Aufrufer rufen close().
func sshKeyOpen(acct termAccount, create bool) (sub *os.Root, exists bool, closeFn func(), err error) {
	home, err := sshOpenHome(acct)
	if err != nil {
		return nil, false, func() {}, err
	}
	sub, exists, err = sshOpenSSH(home, acct, create)
	if err != nil || !exists {
		_ = home.Close()
		return nil, false, func() {}, err
	}
	return sub, true, func() { _ = sub.Close(); _ = home.Close() }, nil
}

func (a *updateAgent) sshKeyStateOf(ctx context.Context) (sshKeyState, error) {
	acct, err := a.sshKeyTarget(ctx)
	if err != nil {
		return sshKeyState{Reason: err.Error()}, nil
	}
	st := sshKeyState{Available: true, Account: acct.Name, File: filepath.ToSlash(filepath.Join(acct.Home, ".ssh", sshAuthName))}
	sshKeyMu.Lock()
	defer sshKeyMu.Unlock()
	sub, exists, closeFn, err := sshKeyOpen(acct, false)
	defer closeFn()
	if err != nil {
		st.Available, st.Reason = false, err.Error()
		return st, nil
	}
	if !exists {
		return st, nil
	}
	data, _, err := sshReadAuth(sub, acct)
	if err != nil {
		st.Available, st.Reason = false, err.Error()
		return st, nil
	}
	st.Keys, st.Others = sshKeyParseFile(data)
	return st, nil
}

// sshKeyAdd hängt die Zeile an, wenn der Schlüssel noch nicht in der Datei steht (idempotent). Vorhandene Zeilen
// bleiben unverändert. line: „<Art> <Schlüssel> pdh-ssh-key[ Beschriftung]“ ohne Optionen; der Agent setzt
// from="127.0.0.1,::1" davor, außer direct (auch im Firmennetz erlaubt). blockIfManaged: nur für generate – ein
// vorhandener vom PDH angelegter Schlüssel blockiert.
func (a *updateAgent) sshKeyAdd(ctx context.Context, line string, pk ssh.PublicKey, blockIfManaged, direct bool) (sshKeyResult, error) {
	acct, err := a.sshKeyTarget(ctx)
	if err != nil {
		return sshKeyResult{}, err
	}
	res := sshKeyResult{Fingerprint: ssh.FingerprintSHA256(pk), Type: pk.Type(), Account: acct.Name, Restricted: !direct}
	res.Public = line
	sshKeyMu.Lock()
	defer sshKeyMu.Unlock()
	sub, _, closeFn, err := sshKeyOpen(acct, true)
	defer closeFn()
	if err != nil {
		return res, err
	}
	data, stamp, err := sshReadAuth(sub, acct)
	if err != nil {
		return res, err
	}
	keys, _ := sshKeyParseFile(data)
	for _, k := range keys {
		if blockIfManaged && k.Managed {
			return res, sshFail(409, "Es gibt schon einen vom PDH angelegten Schlüssel (%s). Entferne ihn zuerst, wenn du einen neuen erzeugen willst.", k.Fingerprint)
		}
	}
	for _, k := range keys {
		if k.Fingerprint == res.Fingerprint {
			res.Already = true
			res.Restricted, res.Managed = k.Restricted, k.Managed
			return res, nil
		}
	}
	if stamp.exists {
		bak, err := sshBackup(sub, acct, data)
		if err != nil {
			return res, err
		}
		res.Backup = bak
	}
	written := sshNoFwdOpts + " " + line
	if !direct {
		written = sshFromOpt + "," + sshNoFwdOpts + " " + line
	}
	out := append([]byte(nil), data...)
	if len(out) > 0 && out[len(out)-1] != '\n' {
		out = append(out, '\n')
	}
	out = append(out, []byte(written+"\n")...)
	if err := sshWriteFile(sub, acct, sshAuthName, out, &stamp); err != nil {
		return res, err
	}
	res.Added = true
	log.Printf("ssh-key: Schlüssel %s in authorized_keys von %s übernommen (nur Tunnel: %v)", res.Fingerprint, acct.Name, !direct)
	return res, nil
}

// sshKeyRemove entfernt genau die vom PDH gekennzeichnete Zeile mit diesem Fingerabdruck; alles andere bleibt
// (auch eine Zeile mit fremden Optionen, selbst wenn sie die Kennzeichnung trägt).
func (a *updateAgent) sshKeyRemove(ctx context.Context, fp string) (sshKeyResult, error) {
	acct, err := a.sshKeyTarget(ctx)
	if err != nil {
		return sshKeyResult{}, err
	}
	res := sshKeyResult{Fingerprint: fp, Account: acct.Name}
	sshKeyMu.Lock()
	defer sshKeyMu.Unlock()
	sub, exists, closeFn, err := sshKeyOpen(acct, false)
	defer closeFn()
	if err != nil || !exists {
		return res, err
	}
	data, stamp, err := sshReadAuth(sub, acct)
	if err != nil || !stamp.exists {
		return res, err
	}
	var keep []string
	removed := false
	for _, ln := range strings.Split(string(data), "\n") {
		t := strings.TrimSpace(ln)
		if t != "" && !strings.HasPrefix(t, "#") {
			if ks, _ := sshKeyParseFile([]byte(t)); len(ks) == 1 && ks[0].Managed && ks[0].Fingerprint == fp {
				removed = true
				continue
			}
		}
		keep = append(keep, ln)
	}
	if !removed {
		return res, nil
	}
	bak, err := sshBackup(sub, acct, data)
	if err != nil {
		return res, err
	}
	res.Backup = bak
	out := strings.Join(keep, "\n")
	if err := sshWriteFile(sub, acct, sshAuthName, []byte(out), &stamp); err != nil {
		return res, err
	}
	res.Removed = true
	log.Printf("ssh-key: Schlüssel %s aus authorized_keys von %s entfernt", fp, acct.Name)
	return res, nil
}

// sshKeyGenerate erzeugt ein ed25519-Paar. Der private Teil steht nur in dieser Antwort; im Speicher des Agenten
// werden Schlüssel und PEM-Puffer nach dem Aufbau der Antwort überschrieben (die Zeichenkette der Antwort und die
// JSON-Puffer der Standardbibliothek lassen sich nicht überschreiben – sie bleiben bis zur Speicherbereinigung).
func (a *updateAgent) sshKeyGenerate(ctx context.Context, label string, direct bool) (sshKeyResult, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return sshKeyResult{}, sshFail(500, "Der Schlüssel ließ sich nicht erzeugen.")
	}
	defer func() {
		for i := range priv {
			priv[i] = 0
		}
	}()
	sp, err := ssh.NewPublicKey(pub)
	if err != nil {
		return sshKeyResult{}, sshFail(500, "Der Schlüssel ließ sich nicht erzeugen.")
	}
	lb := sshKeyLabel(label)
	line := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sp))) + " " + sshKeyMarker
	if lb != "" {
		line += " " + lb
	}
	res, err := a.sshKeyAdd(ctx, line, sp, true, direct)
	if err != nil {
		return res, err
	}
	blk, err := ssh.MarshalPrivateKey(priv, sshKeyMarker)
	if err != nil {
		// Der öffentliche Teil steht schon in der Datei – wieder entfernen, sonst bliebe ein Schlüssel ohne Besitzer.
		_, _ = a.sshKeyRemove(ctx, res.Fingerprint)
		return res, sshFail(500, "Der Schlüssel ließ sich nicht erzeugen.")
	}
	pemBytes := pem.EncodeToMemory(blk)
	res.Private = string(pemBytes)
	for i := range pemBytes {
		pemBytes[i] = 0
	}
	for i := range blk.Bytes {
		blk.Bytes[i] = 0
	}
	return res, nil
}

// ── Schnittstelle ───────────────────────────────────────────────────────────

func sshKeyReply(w http.ResponseWriter, res sshKeyResult, err error) {
	w.Header().Set("Cache-Control", "no-store")
	if err != nil {
		var ke *sshKeyErr
		code, reason := 500, "Das hat nicht geklappt."
		if errors.As(err, &ke) {
			code, reason = ke.Code, ke.Reason
		}
		writeUpdateJSON(w, code, map[string]string{"error": "ssh_key", "reason": reason})
		return
	}
	writeUpdateJSON(w, http.StatusOK, res)
}

func sshKeyBody(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(v); err != nil && !errors.Is(err, io.EOF) {
		writeUpdateJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request"})
		return false
	}
	return true
}

func (a *updateAgent) sshKeyRoutes(mux *http.ServeMux) {
	mux.Handle("GET /v1/ssh/key", a.authorized(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := cfdHandlerCtxOf(w, r)
		defer cancel()
		st, _ := a.sshKeyStateOf(ctx)
		w.Header().Set("Cache-Control", "no-store")
		writeUpdateJSON(w, http.StatusOK, st)
	})))
	mux.Handle("POST /v1/ssh/key/generate", a.authorized(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := cfdHandlerCtxOf(w, r)
		defer cancel()
		var req struct {
			Label  string `json:"label"`
			Direct bool   `json:"direct"`
		}
		if !sshKeyBody(w, r, &req) {
			return
		}
		res, err := a.sshKeyGenerate(ctx, req.Label, req.Direct)
		sshKeyReply(w, res, err)
	})))
	mux.Handle("POST /v1/ssh/key/adopt", a.authorized(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := cfdHandlerCtxOf(w, r)
		defer cancel()
		var req struct {
			Public string `json:"public"`
			Label  string `json:"label"`
			Direct bool   `json:"direct"`
		}
		if !sshKeyBody(w, r, &req) {
			return
		}
		line, pk, err := sshKeyNormalize(req.Public, req.Label)
		if err != nil {
			sshKeyReply(w, sshKeyResult{}, err)
			return
		}
		res, err := a.sshKeyAdd(ctx, line, pk, false, req.Direct)
		sshKeyReply(w, res, err)
	})))
	mux.Handle("POST /v1/ssh/key/remove", a.authorized(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := cfdHandlerCtxOf(w, r)
		defer cancel()
		var req struct {
			Fingerprint string `json:"fingerprint"`
		}
		if !sshKeyBody(w, r, &req) {
			return
		}
		if !sshKeyFPRe.MatchString(req.Fingerprint) {
			sshKeyReply(w, sshKeyResult{}, sshFail(400, "Ungültiger Fingerabdruck."))
			return
		}
		res, err := a.sshKeyRemove(ctx, req.Fingerprint)
		sshKeyReply(w, res, err)
	})))
}
