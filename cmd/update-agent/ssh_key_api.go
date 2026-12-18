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
	Managed     bool   `json:"managed"` // vom PDH angelegt oder übernommen (Kennzeichnung, keine Optionen)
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
		if r < 0x20 || r == 0x7f {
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
		if len(c) > 80 {
			c = c[:80]
		}
		keys = append(keys, sshKeyInfo{
			Type: pk.Type(), Fingerprint: ssh.FingerprintSHA256(pk), Comment: sshPrintable(c),
			Managed: len(opts) == 0 && (comment == sshKeyMarker || strings.HasPrefix(comment, sshKeyMarker+" ")),
			Public:  strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pk))),
		})
	}
	return keys, others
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

// sshKeyTarget: Benutzer und Heimverzeichnis der Einheit pdh – sonst ein Satz, warum es nicht geht.
func (a *updateAgent) sshKeyTarget(ctx context.Context) (termAccount, error) {
	if a.mode != "systemd" {
		return termAccount{}, sshFail(503, "%s", sshDockerMsg)
	}
	acct, err := a.termAccountFor(ctx)
	if err != nil {
		return termAccount{}, sshFail(503, "%s", err.Error())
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

// sshOpenHome öffnet das Heimverzeichnis als os.Root (nichts darin führt über Verknüpfungen hinaus).
func sshOpenHome(acct termAccount) (*os.Root, error) {
	fi, err := os.Lstat(acct.Home)
	if err != nil || fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return nil, sshFail(503, "Das Heimverzeichnis von %s ist nicht lesbar oder eine Verknüpfung.", acct.Name)
	}
	if !sshOwned(fi, acct.UID) || sshKeyStrict && fi.Mode().Perm()&0o022 != 0 {
		return nil, sshFail(503, "Das Heimverzeichnis von %s gehört nicht dem Benutzer oder ist für andere beschreibbar. Der Agent ändert dort nichts.", acct.Name)
	}
	r, err := os.OpenRoot(acct.Home)
	if err != nil {
		return nil, sshFail(503, "Das Heimverzeichnis von %s ließ sich nicht öffnen.", acct.Name)
	}
	return r, nil
}

// sshEnsureDir prüft .ssh; create: legt es mit 0700 an, wenn es fehlt.
func sshEnsureDir(root *os.Root, acct termAccount, create bool) (exists bool, err error) {
	fi, err := root.Lstat(".ssh")
	switch {
	case errors.Is(err, os.ErrNotExist):
		if !create {
			return false, nil
		}
		if err := root.Mkdir(".ssh", 0o700); err != nil {
			return false, sshFail(503, "Der Ordner .ssh ließ sich nicht anlegen.")
		}
		if err := sshChownRoot(root, ".ssh", acct); err != nil {
			_ = root.Remove(".ssh")
			return false, err
		}
		return true, nil
	case err != nil:
		return false, sshFail(503, "Der Ordner .ssh ist nicht lesbar.")
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return false, sshFail(503, "Der Ordner .ssh ist eine Verknüpfung oder kein Ordner. Der Agent ändert dort nichts.")
	}
	if !sshOwned(fi, acct.UID) || sshKeyStrict && fi.Mode().Perm()&0o022 != 0 {
		return false, sshFail(503, "Der Ordner .ssh gehört nicht dem Benutzer %s oder ist für andere beschreibbar (sshd würde die Schlüssel ablehnen). Bitte von Hand korrigieren: chmod 700 und chown.", acct.Name)
	}
	return true, nil
}

func sshChownRoot(root *os.Root, name string, acct termAccount) error {
	if !sshKeyChown {
		return nil
	}
	uid, e1 := strconv.Atoi(acct.UID)
	gid, e2 := strconv.Atoi(acct.GID)
	if e1 != nil || e2 != nil {
		return sshFail(503, "Benutzerkennung nicht lesbar.")
	}
	if err := root.Chown(name, uid, gid); err != nil {
		return sshFail(503, "Besitzer ließ sich nicht setzen.")
	}
	return nil
}

// sshReadAuth liest authorized_keys (leer, wenn es sie nicht gibt).
func sshReadAuth(root *os.Root, acct termAccount) (data []byte, exists bool, err error) {
	fi, err := root.Lstat(".ssh/authorized_keys")
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, sshFail(503, "authorized_keys ist nicht lesbar.")
	}
	if !fi.Mode().IsRegular() {
		return nil, false, sshFail(503, "authorized_keys ist eine Verknüpfung oder keine normale Datei. Der Agent ändert sie nicht.")
	}
	if !sshOwned(fi, acct.UID) {
		return nil, false, sshFail(503, "authorized_keys gehört nicht dem Benutzer %s. Der Agent ändert sie nicht.", acct.Name)
	}
	if fi.Size() > sshAuthMax {
		return nil, false, sshFail(503, "authorized_keys ist größer als %d KiB. Der Agent ändert sie nicht.", sshAuthMax>>10)
	}
	f, err := root.Open(".ssh/authorized_keys")
	if err != nil {
		return nil, false, sshFail(503, "authorized_keys ist nicht lesbar.")
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, sshAuthMax+1))
	if err != nil || len(b) > sshAuthMax {
		return nil, false, sshFail(503, "authorized_keys ist nicht lesbar.")
	}
	return b, true, nil
}

// sshWriteFile schreibt eine neue Datei mit 0600 atomar (Temporärdatei, dann Umbenennen).
func sshWriteFile(root *os.Root, acct termAccount, name string, data []byte) error {
	var rnd [8]byte
	_, _ = rand.Read(rnd[:])
	tmp := ".ssh/.pdh-tmp-" + hex.EncodeToString(rnd[:])
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return sshFail(503, "Die Temporärdatei ließ sich nicht anlegen.")
	}
	fail := func(e error) error {
		_ = f.Close()
		_ = root.Remove(tmp)
		return e
	}
	if _, err := f.Write(data); err != nil {
		return fail(sshFail(503, "Schreiben nicht möglich."))
	}
	if err := f.Sync(); err != nil {
		return fail(sshFail(503, "Schreiben nicht möglich."))
	}
	if err := f.Close(); err != nil {
		_ = root.Remove(tmp)
		return sshFail(503, "Schreiben nicht möglich.")
	}
	if err := sshChownRoot(root, tmp, acct); err != nil {
		_ = root.Remove(tmp)
		return err
	}
	if err := root.Rename(tmp, name); err != nil {
		_ = root.Remove(tmp)
		return sshFail(503, "Die Datei ließ sich nicht ersetzen.")
	}
	return nil
}

// sshBackup legt die Sicherung an und räumt alte weg (die letzten sshBackupKeep bleiben). Name: Zeitstempel.
func sshBackup(root *os.Root, acct termAccount, old []byte) (string, error) {
	name := ".ssh/" + sshBakPrefix + sshKeyNow().UTC().Format("20060102-150405")
	// Gleiche Sekunde: Zähler anhängen, nie überschreiben.
	for i := 0; i < 100; i++ {
		cand := name
		if i > 0 {
			cand += "-" + strconv.Itoa(i)
		}
		if _, err := root.Lstat(cand); errors.Is(err, os.ErrNotExist) {
			name = cand
			break
		}
	}
	if err := sshWriteFile(root, acct, name, old); err != nil {
		return "", err
	}
	if d, err := root.Open(".ssh"); err == nil {
		ents, _ := d.ReadDir(-1)
		_ = d.Close()
		var baks []string
		for _, e := range ents {
			if strings.HasPrefix(e.Name(), sshBakPrefix) && e.Type().IsRegular() {
				baks = append(baks, e.Name())
			}
		}
		sort.Strings(baks)
		for len(baks) > sshBackupKeep {
			_ = root.Remove(".ssh/" + baks[0])
			baks = baks[1:]
		}
	}
	return filepath.Base(name), nil
}

// ── Aktionen ────────────────────────────────────────────────────────────────

func (a *updateAgent) sshKeyStateOf(ctx context.Context) (sshKeyState, error) {
	acct, err := a.sshKeyTarget(ctx)
	if err != nil {
		return sshKeyState{Reason: err.Error()}, nil
	}
	st := sshKeyState{Available: true, Account: acct.Name, File: filepath.ToSlash(filepath.Join(acct.Home, ".ssh", "authorized_keys"))}
	sshKeyMu.Lock()
	defer sshKeyMu.Unlock()
	root, err := sshOpenHome(acct)
	if err != nil {
		st.Available, st.Reason = false, err.Error()
		return st, nil
	}
	defer root.Close()
	exists, err := sshEnsureDir(root, acct, false)
	if err != nil {
		st.Available, st.Reason = false, err.Error()
		return st, nil
	}
	if !exists {
		return st, nil
	}
	data, _, err := sshReadAuth(root, acct)
	if err != nil {
		st.Available, st.Reason = false, err.Error()
		return st, nil
	}
	st.Keys, st.Others = sshKeyParseFile(data)
	return st, nil
}

// sshKeyAdd hängt die Zeile an, wenn der Schlüssel noch nicht in der Datei steht (idempotent). Vorhandene Zeilen
// bleiben unverändert. replace: nur für generate – ein vorhandener vom PDH angelegter Schlüssel blockiert.
func (a *updateAgent) sshKeyAdd(ctx context.Context, line string, pk ssh.PublicKey, blockIfManaged bool) (sshKeyResult, error) {
	acct, err := a.sshKeyTarget(ctx)
	if err != nil {
		return sshKeyResult{}, err
	}
	res := sshKeyResult{Fingerprint: ssh.FingerprintSHA256(pk), Type: pk.Type(), Account: acct.Name}
	res.Public = line
	sshKeyMu.Lock()
	defer sshKeyMu.Unlock()
	root, err := sshOpenHome(acct)
	if err != nil {
		return res, err
	}
	defer root.Close()
	if _, err := sshEnsureDir(root, acct, true); err != nil {
		return res, err
	}
	data, exists, err := sshReadAuth(root, acct)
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
			return res, nil
		}
	}
	if exists {
		bak, err := sshBackup(root, acct, data)
		if err != nil {
			return res, err
		}
		res.Backup = bak
	}
	out := append([]byte(nil), data...)
	if len(out) > 0 && out[len(out)-1] != '\n' {
		out = append(out, '\n')
	}
	out = append(out, []byte(line+"\n")...)
	if err := sshWriteFile(root, acct, ".ssh/authorized_keys", out); err != nil {
		return res, err
	}
	res.Added = true
	log.Printf("ssh-key: Schlüssel %s in authorized_keys von %s übernommen", res.Fingerprint, acct.Name)
	return res, nil
}

// sshKeyRemove entfernt genau die vom PDH gekennzeichnete Zeile mit diesem Fingerabdruck; alles andere bleibt.
func (a *updateAgent) sshKeyRemove(ctx context.Context, fp string) (sshKeyResult, error) {
	acct, err := a.sshKeyTarget(ctx)
	if err != nil {
		return sshKeyResult{}, err
	}
	res := sshKeyResult{Fingerprint: fp, Account: acct.Name}
	sshKeyMu.Lock()
	defer sshKeyMu.Unlock()
	root, err := sshOpenHome(acct)
	if err != nil {
		return res, err
	}
	defer root.Close()
	exists, err := sshEnsureDir(root, acct, false)
	if err != nil || !exists {
		return res, err
	}
	data, fexists, err := sshReadAuth(root, acct)
	if err != nil || !fexists {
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
	bak, err := sshBackup(root, acct, data)
	if err != nil {
		return res, err
	}
	res.Backup = bak
	out := strings.Join(keep, "\n")
	if err := sshWriteFile(root, acct, ".ssh/authorized_keys", []byte(out)); err != nil {
		return res, err
	}
	res.Removed = true
	log.Printf("ssh-key: Schlüssel %s aus authorized_keys von %s entfernt", fp, acct.Name)
	return res, nil
}

// sshKeyGenerate erzeugt ein ed25519-Paar. Der private Teil existiert nur in dieser Antwort.
func (a *updateAgent) sshKeyGenerate(ctx context.Context, label string) (sshKeyResult, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return sshKeyResult{}, sshFail(500, "Der Schlüssel ließ sich nicht erzeugen.")
	}
	sp, err := ssh.NewPublicKey(pub)
	if err != nil {
		return sshKeyResult{}, sshFail(500, "Der Schlüssel ließ sich nicht erzeugen.")
	}
	lb := sshKeyLabel(label)
	line := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sp))) + " " + sshKeyMarker
	if lb != "" {
		line += " " + lb
	}
	res, err := a.sshKeyAdd(ctx, line, sp, true)
	if err != nil {
		return res, err
	}
	blk, err := ssh.MarshalPrivateKey(priv, sshKeyMarker)
	if err != nil {
		// Der öffentliche Teil steht schon in der Datei – wieder entfernen, sonst bliebe ein Schlüssel ohne Besitzer.
		_, _ = a.sshKeyRemove(ctx, res.Fingerprint)
		return res, sshFail(500, "Der Schlüssel ließ sich nicht erzeugen.")
	}
	res.Private = string(pem.EncodeToMemory(blk))
	for i := range priv {
		priv[i] = 0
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
			Label string `json:"label"`
		}
		if !sshKeyBody(w, r, &req) {
			return
		}
		res, err := a.sshKeyGenerate(ctx, req.Label)
		sshKeyReply(w, res, err)
	})))
	mux.Handle("POST /v1/ssh/key/adopt", a.authorized(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := cfdHandlerCtxOf(w, r)
		defer cancel()
		var req struct {
			Public string `json:"public"`
			Label  string `json:"label"`
		}
		if !sshKeyBody(w, r, &req) {
			return
		}
		line, pk, err := sshKeyNormalize(req.Public, req.Label)
		if err != nil {
			sshKeyReply(w, sshKeyResult{}, err)
			return
		}
		res, err := a.sshKeyAdd(ctx, line, pk, false)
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
