package main

import (
	"context"
	"crypto"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Zertifikate (Let's Encrypt): Das PDH holt das Zertifikat und übergibt es
// hier. Der Agent legt die Dateien unter /etc/ssl/pdh/<name>/ ab, schreibt die
// nginx-Seite des PDH bzw. tauscht in der Nextcloud-Seite nur die beiden
// Zertifikatszeilen, prüft mit „nginx -t“, lädt nginx neu und nimmt bei einem
// Fehler alles wieder zurück. Ohne Zertifikate läuft hier nichts: Der Agent
// startet unverändert, nur GET /v1/certs/status antwortet (ohne nginx leer).

const (
	certRootDir    = "/etc/ssl/pdh"
	nginxEtcDir    = "/etc/nginx"
	certPDHSite    = "pdh.conf"
	certSiteHeader = "# Vom PDH-Update-Agent geschrieben"
	certSwapError  = "Nextcloud-Seite hat nicht genau ein Zertifikat – nicht geändert"
)

// certRuntime hält die Haken des Agenten für Zertifikate. Leer = Betrieb auf dem
// Host (Pfade über /proc/1/root, Befehle über nsenter); Tests ersetzen die Felder.
type certRuntime struct {
	mu       sync.Mutex
	fs       func(p string) string                                                  // nil = a.hp (Host-Pfad)
	run      func(ctx context.Context, name string, args ...string) (string, error) // nil = Befehl im Host-Namensraum
	hasNginx func() bool                                                            // nil = nginx-Programm im Host vorhanden
	chgrp    func(path, group string) error                                         // nil = Gruppe setzen, soweit es sie gibt
}

func (a *updateAgent) certPath(p string) string {
	if a.certs.fs != nil {
		return a.certs.fs(p)
	}
	return a.hp(p)
}

func (a *updateAgent) certRun(ctx context.Context, name string, args ...string) (string, error) {
	if a.certs.run != nil {
		return a.certs.run(ctx, name, args...)
	}
	full := append([]string{"-t", "1", "-m", "-u", "-i", "-n", "--", name}, args...)
	out, err := exec.CommandContext(ctx, "nsenter", full...).CombinedOutput()
	return string(out), err
}

func (a *updateAgent) certNginxPresent() bool {
	if a.certs.hasNginx != nil {
		return a.certs.hasNginx()
	}
	for _, p := range []string{"/usr/sbin/nginx", "/usr/bin/nginx", "/usr/local/sbin/nginx", "/usr/local/bin/nginx"} {
		if st, err := os.Stat(a.certPath(p)); err == nil && !st.IsDir() {
			return true
		}
	}
	return false
}

// certLayout: nginxLayout auf den Dateien des Hosts.
func (a *updateAgent) certLayout() (sitesDir, group string) {
	readFile := func(p string) ([]byte, error) { return os.ReadFile(a.certPath(p)) }
	exists := func(p string) bool { _, err := os.Stat(a.certPath(p)); return err == nil }
	return nginxLayout(readFile, exists)
}

func (a *updateAgent) certChgrp(path, group string) error {
	if a.certs.chgrp != nil {
		return a.certs.chgrp(path, group)
	}
	if group == "" {
		return nil
	}
	g, err := user.LookupGroup(group)
	if err != nil {
		return nil // Gruppe gibt es nicht: root liest die Dateien ohnehin (nginx-Hauptprozess)
	}
	gid, err := strconv.Atoi(g.Gid)
	if err != nil {
		return nil
	}
	return os.Chown(path, 0, gid)
}

var certLabelRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// certValidName: nur ein Rechnername in Kleinbuchstaben (Punkte trennen die
// Teile). Damit kann der Name nie aus dem Ordner /etc/ssl/pdh ausbrechen und
// nie Zeichen enthalten, die in der nginx-Seite etwas bedeuten.
func certValidName(s string) bool {
	if s == "" || len(s) > 253 {
		return false
	}
	for _, label := range strings.Split(s, ".") {
		if !certLabelRe.MatchString(label) {
			return false
		}
	}
	return true
}

var certUpstreamRe = regexp.MustCompile(`^http://(127\.0\.0\.1|localhost):([0-9]{1,5})$`)

// certValidUpstream: das PDH läuft immer auf demselben Rechner; nur diese
// Form darf in die nginx-Seite geschrieben werden. Port 80 und 443 gehören
// nginx selbst – die Seite zeigte sonst auf sich selbst.
func certValidUpstream(s string) bool {
	m := certUpstreamRe.FindStringSubmatch(s)
	if m == nil {
		return false
	}
	port, err := strconv.Atoi(m[2])
	return err == nil && port >= 1 && port <= 65535 && port != 80 && port != 443
}

var certAbsPathRe = regexp.MustCompile(`^/[A-Za-z0-9._/-]+$`)

// certValidConfPath: ein absoluter Pfad ohne Sonderzeichen und ohne „..“, wie er
// in eine ssl_certificate-Zeile gehört.
func certValidConfPath(s string) bool {
	if !certAbsPathRe.MatchString(s) || len(s) > 400 {
		return false
	}
	for _, part := range strings.Split(s, "/") {
		if part == ".." {
			return false
		}
	}
	return true
}

// certMQTTSite: eigene nginx-Seite je MQTT-Namen (WebSocket des Brokers über 443).
func certMQTTSite(name string) string { return "mqtt-" + name + ".conf" }

var certProxyPassRe = regexp.MustCompile(`(?m)^\s*proxy_pass\s+(\S+);`)

// certMQTTUpstream: Ziel der vom Agenten geschriebenen MQTT-Seite des Namens ("" = keine).
func (a *updateAgent) certMQTTUpstream(sitesDir, name string) string {
	target, exists, own, err := a.certOwnSite(a.certPath(sitesDir + "/" + certMQTTSite(name)))
	if err != nil || !exists || !own {
		return ""
	}
	data, err := os.ReadFile(target)
	if err != nil {
		return ""
	}
	if m := certProxyPassRe.FindSubmatch(data); m != nil {
		return string(m[1])
	}
	return ""
}

func certDir(name string) string       { return certRootDir + "/" + name }
func certChainPath(name string) string { return certDir(name) + "/fullchain.pem" }
func certKeyPath(name string) string   { return certDir(name) + "/privkey.pem" }

// certSiteConf: nginx-Seite für den PDH-Namen – 443 mit dem Zertifikat und
// Weiterreichen an das PDH; mit redirect leitet 80 auf https um. Ohne
// (Tunnel erreicht das PDH über nginx Port 80) gäbe die Weiterleitung eine Schleife.
// Mit v6 hört die Seite zusätzlich auf IPv6 (listen [::]:…).
func certSiteConf(name, upstream string, redirect, v6 bool) string {
	var b strings.Builder
	b.WriteString(certSiteHeader + " (Zertifikate). Änderungen gehen beim nächsten Zertifikatslauf verloren.\n")
	if redirect {
		b.WriteString("server {\n")
		b.WriteString("    listen 80;\n")
		if v6 {
			b.WriteString("    listen [::]:80;\n")
		}
		b.WriteString("    server_name " + name + ";\n")
		b.WriteString("    return 301 https://$host$request_uri;\n")
		b.WriteString("}\n\n")
	}
	b.WriteString("server {\n")
	b.WriteString("    listen 443 ssl;\n")
	if v6 {
		b.WriteString("    listen [::]:443 ssl;\n")
	}
	b.WriteString("    server_name " + name + ";\n\n")
	b.WriteString("    ssl_certificate " + certChainPath(name) + ";\n")
	b.WriteString("    ssl_certificate_key " + certKeyPath(name) + ";\n")
	b.WriteString("    ssl_protocols TLSv1.2 TLSv1.3;\n\n")
	b.WriteString("    client_max_body_size 0;\n\n")
	b.WriteString("    " + certGitInclude + "\n\n")
	b.WriteString("    location / {\n")
	b.WriteString("        proxy_pass " + upstream + ";\n")
	b.WriteString("        proxy_http_version 1.1;\n")
	b.WriteString("        proxy_set_header Host $host;\n")
	b.WriteString("        proxy_set_header X-Real-IP $remote_addr;\n")
	b.WriteString("        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;\n")
	b.WriteString("        proxy_set_header X-Forwarded-Proto https;\n")
	b.WriteString("        proxy_set_header Upgrade $http_upgrade;\n")
	b.WriteString("        proxy_set_header Connection \"upgrade\";\n")
	b.WriteString("        proxy_buffering off;\n")
	b.WriteString("        proxy_read_timeout 3600s;\n")
	b.WriteString("    }\n")
	b.WriteString("}\n")
	return b.String()
}

// certGitInclude bindet die Weiterleitung /git/ → Gitea in die PDH-Seite ein, wenn sie auf dem
// Server eingerichtet ist (snippets/pdh-git.conf, von Hand). Mit Platzhalter ist eine fehlende
// Datei für nginx kein Fehler. Ohne die Zeile ginge /git/ nach jedem Zertifikatslauf verloren.
const certGitInclude = "include /etc/nginx/snippets/pdh-git*.conf;"

// certSiteV6Off: Vermerk direkt nach der Kopfzeile, wenn nginx die IPv6-Zeilen nicht
// angenommen hat und die Seite deshalb nur auf IPv4 hört (certSiteStale gilt dann nicht).
const certSiteV6Off = "# ipv6: aus (nginx)"

// certSiteConfV4Only: Seite ohne IPv6-Zeilen, mit dem Vermerk certSiteV6Off.
func certSiteConfV4Only(name, upstream string, redirect bool) string {
	s := certSiteConf(name, upstream, redirect, false)
	i := strings.IndexByte(s, '\n')
	return s[:i+1] + certSiteV6Off + "\n" + s[i+1:]
}

// certHasIPv6: hat der Server IPv6? (/proc/net/if_inet6 vorhanden und nicht leer).
// Variable, damit Tests sie ersetzen können.
var certHasIPv6 = func() bool {
	b, err := os.ReadFile("/proc/net/if_inet6")
	return err == nil && len(strings.TrimSpace(string(b))) > 0
}

var (
	certLineRe      = regexp.MustCompile(`(?m)^([ \t]*ssl_certificate[ \t]+)([^;\s]+)([ \t]*;)`)
	certKeyLineRe   = regexp.MustCompile(`(?m)^([ \t]*ssl_certificate_key[ \t]+)([^;\s]+)([ \t]*;)`)
	certServerNameR = regexp.MustCompile(`(?m)^[ \t]*server_name[ \t]+([^;]+);`)
)

// certCurrentPaths nennt die Zertifikatspfade einer Nextcloud-Seite mit genau
// einem Paar; sonst den Fehler von certSwapLines. Mehrere server-Blöcke (typisch:
// Port-80-Weiterleitung und ein 443-Block) sind in Ordnung, solange es nur ein Paar gibt.
func certCurrentPaths(conf string) (cert, key string, err error) {
	c := certLineRe.FindAllStringSubmatch(conf, -1)
	k := certKeyLineRe.FindAllStringSubmatch(conf, -1)
	if len(c) != 1 || len(k) != 1 {
		return "", "", errors.New(certSwapError)
	}
	return c[0][2], k[0][2], nil
}

// certOnlyName: Trägt jeder server-Block der Datei den Namen? Nur dann gehört das eine
// Zertifikatspaar sicher zu diesem Namen. Bedient die Datei auch andere Namen, könnte das
// Paar zu einer fremden Seite gehören – die wird nie angefasst.
func certOnlyName(conf, name string) bool {
	lines := certServerNameR.FindAllStringSubmatch(conf, -1)
	if len(lines) == 0 {
		return false
	}
	for _, m := range lines {
		hit := false
		for _, f := range strings.Fields(m[1]) {
			if f == name {
				hit = true
			}
		}
		if !hit {
			return false
		}
	}
	return true
}

// certSwapLines ersetzt in einer Nextcloud-Seite nur die beiden Pfade der
// Zertifikatszeilen; alles andere bleibt byte-gleich. Gibt es nicht genau ein
// Paar, kommt der Fehler und die Seite unverändert zurück.
func certSwapLines(conf, certPath, keyPath string) (string, error) {
	if _, _, err := certCurrentPaths(conf); err != nil {
		return conf, err
	}
	out := certLineRe.ReplaceAllString(conf, "${1}"+certPath+"${3}")
	out = certKeyLineRe.ReplaceAllString(out, "${1}"+keyPath+"${3}")
	return out, nil
}

var certUserRe = regexp.MustCompile(`(?m)^[ \t]*user[ \t]+([A-Za-z0-9_.-]+)(?:[ \t]+[A-Za-z0-9_.-]+)?[ \t]*;`)

// nginxLayout liest, wo nginx seine Seiten sucht und unter welchem Benutzer es
// läuft: Debian/Ubuntu → sites-enabled, sonst conf.d. Die Gruppe ist der
// Benutzer aus nginx.conf, sonst der übliche Name der Verteilung.
func nginxLayout(readFile func(string) ([]byte, error), exists func(string) bool) (sitesDir, group string) {
	sitesDir = nginxEtcDir + "/conf.d"
	group = "nginx"
	if exists(nginxEtcDir + "/sites-enabled") {
		sitesDir = nginxEtcDir + "/sites-enabled"
		group = "www-data"
	}
	if data, err := readFile(nginxEtcDir + "/nginx.conf"); err == nil {
		if m := certUserRe.FindSubmatch(data); m != nil {
			group = string(m[1])
		}
	}
	return sitesDir, group
}

// certParse prüft Kette und Schlüssel, bevor etwas geschrieben wird, und
// liefert den Fingerabdruck (SHA-256 der DER-Form, Kleinbuchstaben-Hex) des
// ersten Zertifikats. Die Fehlertexte enthalten nie PEM.
func certParse(chainPEM, keyPEM string) (fingerprint string, err error) {
	rest := []byte(chainPEM)
	var leaf *x509.Certificate
	for {
		var blk *pem.Block
		blk, rest = pem.Decode(rest)
		if blk == nil {
			break
		}
		if blk.Type != "CERTIFICATE" {
			return "", errors.New("Zertifikatskette enthält etwas anderes als Zertifikate")
		}
		c, perr := x509.ParseCertificate(blk.Bytes)
		if perr != nil {
			return "", errors.New("Zertifikat in der Kette ist nicht lesbar")
		}
		if leaf == nil {
			leaf = c
		}
	}
	if leaf == nil || len(strings.TrimSpace(string(rest))) > 0 {
		return "", errors.New("Zertifikatskette ist leer oder nicht lesbar")
	}
	kb, krest := pem.Decode([]byte(keyPEM))
	if kb == nil || len(strings.TrimSpace(string(krest))) > 0 {
		return "", errors.New("Schlüssel ist leer oder nicht lesbar")
	}
	var key any
	var kerr error
	switch kb.Type {
	case "PRIVATE KEY":
		key, kerr = x509.ParsePKCS8PrivateKey(kb.Bytes)
	case "EC PRIVATE KEY":
		key, kerr = x509.ParseECPrivateKey(kb.Bytes)
	case "RSA PRIVATE KEY":
		key, kerr = x509.ParsePKCS1PrivateKey(kb.Bytes)
	default:
		kerr = errors.New("unbekannte Schlüsselart")
	}
	if kerr != nil {
		return "", errors.New("Schlüssel ist nicht lesbar")
	}
	signer, ok := key.(interface{ Public() crypto.PublicKey })
	pub, ok2 := leaf.PublicKey.(interface{ Equal(crypto.PublicKey) bool })
	if !ok || !ok2 || !pub.Equal(signer.Public()) {
		return "", errors.New("Schlüssel passt nicht zum Zertifikat")
	}
	sum := sha256.Sum256(leaf.Raw)
	return hex.EncodeToString(sum[:]), nil
}

// certScrub kürzt die Ausgabe eines Befehls für die Antwort; Zeilen, die nach
// Schlüsselmaterial aussehen, fallen weg.
func certScrub(s string) string {
	var keep []string
	for _, l := range strings.Split(strings.TrimSpace(s), "\n") {
		if strings.Contains(l, "-----") || strings.Contains(l, "PRIVATE KEY") {
			continue
		}
		keep = append(keep, l)
	}
	out := strings.TrimSpace(strings.Join(keep, "\n"))
	if len(out) > 2000 {
		out = out[:2000] + " …"
	}
	return out
}

// certBackup hält den Stand einer Datei im Speicher, um ihn wiederherzustellen;
// eine Datei, die es noch nicht gab, wird beim Zurücknehmen wieder entfernt.
type certBackup struct {
	path    string
	data    []byte
	mode    os.FileMode
	existed bool
	link    string // gesetzt: path war eine Verknüpfung auf diesen Text
}

func certTake(path string) (certBackup, error) {
	b := certBackup{path: path}
	st, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return b, nil
	}
	if err != nil {
		return b, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return b, err
	}
	b.data, b.mode, b.existed = data, st.Mode().Perm(), true
	return b, nil
}

func (b certBackup) restore() error {
	if b.link != "" {
		if err := os.Remove(b.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return os.Symlink(b.link, b.path)
	}
	if !b.existed {
		if err := os.Remove(b.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := os.WriteFile(b.path, b.data, b.mode); err != nil {
		return err
	}
	return os.Chmod(b.path, b.mode)
}

// certWriteAtomic schreibt in eine Nachbardatei (*.neu) und benennt um.
func (a *updateAgent) certWriteAtomic(path string, data []byte, mode os.FileMode, group string) error {
	tmp := path + ".neu"
	if err := os.WriteFile(tmp, data, mode); err != nil {
		return err
	}
	fail := func(err error) error {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Chmod(tmp, mode); err != nil {
		return fail(err)
	}
	if err := a.certChgrp(tmp, group); err != nil {
		return fail(err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fail(err)
	}
	return nil
}

type certRequest struct {
	Name        string `json:"name"`
	ChainPEM    string `json:"chain_pem"`
	KeyPEM      string `json:"key_pem"`
	Role        string `json:"role"` // pdh | nextcloud | mqtt | "" (nur Dateien)
	Upstream    string `json:"upstream"`
	RestoreCert string `json:"restore_cert"`
	RestoreKey  string `json:"restore_key"`
	Redirect    *bool  `json:"redirect"` // Port 80 leitet um; fehlt (älterer Aufrufer) = ja
}

func certFail(w http.ResponseWriter, status int, msg string) {
	writeMountJSON(w, status, map[string]any{"ok": false, "error": msg})
}

// certResolve folgt Verknüpfungen einer nginx-Seite. Absolute Ziele gelten im
// Host (nicht im Namensraum des Agenten, sonst landet ein Schreibzugriff auf
// dessen schreibgeschütztem /etc); relative Ziele gelten ab dem Ordner der Verknüpfung.
func (a *updateAgent) certResolve(p string) (string, error) {
	for i := 0; i < 8; i++ {
		st, err := os.Lstat(p)
		if err != nil {
			if i == 0 && errors.Is(err, os.ErrNotExist) {
				return p, nil // am Pfad selbst liegt nichts
			}
			return "", err // Verknüpfung ins Leere oder nicht zugänglich
		}
		if st.Mode()&os.ModeSymlink == 0 {
			return p, nil
		}
		t, err := os.Readlink(p)
		if err != nil {
			return "", err
		}
		if strings.HasPrefix(t, "/") || filepath.IsAbs(t) {
			p = a.certPath(filepath.ToSlash(t))
		} else {
			p = filepath.Join(filepath.Dir(p), t)
		}
	}
	return "", errors.New("zu viele Verknüpfungen")
}

type certSite struct {
	entry string // Dateiname im Seiten-Ordner
	path  string // aufgelöste Datei, in die geschrieben wird
}

// certSitesWithName nennt alle Seiten im Seiten-Ordner (außer pdh.conf), deren
// server_name den Namen enthält.
func (a *updateAgent) certSitesWithName(sitesDir, name string) ([]certSite, error) {
	return a.certSitesNamed(sitesDir, name, certPDHSite)
}

// certSitesNamed: wie certSitesWithName, lässt aber die Datei skip aus.
func (a *updateAgent) certSitesNamed(sitesDir, name, skip string) ([]certSite, error) {
	entries, err := os.ReadDir(a.certPath(sitesDir))
	if err != nil {
		return nil, errors.New("nginx-Seiten sind nicht lesbar")
	}
	var found []certSite
	for _, e := range entries {
		if e.Name() == skip || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		p, err := a.certResolve(a.certPath(sitesDir + "/" + e.Name()))
		if err != nil {
			continue
		}
		if st, err := os.Stat(p); err != nil || st.IsDir() {
			continue
		}
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		for _, m := range certServerNameR.FindAllStringSubmatch(string(data), -1) {
			hit := false
			for _, f := range strings.Fields(m[1]) {
				if f == name {
					hit = true
				}
			}
			if hit {
				found = append(found, certSite{entry: e.Name(), path: p})
				break
			}
		}
	}
	return found, nil
}

// certFindNextcloudSite sucht die eine Nextcloud-Seite (aufgelöster Pfad).
func (a *updateAgent) certFindNextcloudSite(sitesDir, name string) (string, error) {
	found, err := a.certSitesWithName(sitesDir, name)
	if err != nil {
		return "", err
	}
	found = a.certWithoutOwnMQTT(sitesDir, name, found)
	switch len(found) {
	case 0:
		return "", errors.New("Keine Nextcloud-Seite mit diesem Namen gefunden – nicht geändert")
	case 1:
		return found[0].path, nil
	}
	return "", errors.New("Mehrere nginx-Seiten tragen diesen Namen – nicht geändert")
}

// certWithoutOwnMQTT lässt die vom Agenten geschriebene MQTT-Seite des Namens aus der Liste:
// Sie ist keine fremde Seite – wechselt der Name die Rolle, räumt der Agent sie selbst weg.
func (a *updateAgent) certWithoutOwnMQTT(sitesDir, name string, sites []certSite) []certSite {
	entry := certMQTTSite(name)
	_, exists, own, err := a.certOwnSite(a.certPath(sitesDir + "/" + entry))
	if err != nil || !exists || !own {
		return sites
	}
	out := sites[:0:0]
	for _, s := range sites {
		if s.entry != entry {
			out = append(out, s)
		}
	}
	return out
}

// certOwnSite prüft die PDH-Seite: target ist die Datei, in die geschrieben wird
// (hinter Verknüpfungen), exists/own sagen, ob es sie gibt und ob der Agent sie
// geschrieben hat. Nur wenn am Pfad wirklich nichts liegt, gilt sie als frei; jeder
// andere Lesefehler (Verknüpfung ins Leere, keine Rechte) ist ein Fehler, und die
// Seite darf dann nicht angefasst werden.
func (a *updateAgent) certOwnSite(path string) (target string, exists, own bool, err error) {
	target, err = a.certResolve(path)
	if err != nil {
		return "", false, false, err
	}
	data, err := os.ReadFile(target)
	if errors.Is(err, os.ErrNotExist) {
		return target, false, true, nil
	}
	if err != nil {
		return "", false, false, err
	}
	return target, true, strings.HasPrefix(string(data), certSiteHeader), nil
}

// certRestoreAll stellt alle Sicherungen wieder her und nennt die Dateien, bei
// denen das nicht gelang (nur Dateinamen).
func certRestoreAll(backups []certBackup) []string {
	var failed []string
	for _, b := range backups {
		if err := b.restore(); err != nil {
			failed = append(failed, filepath.Base(b.path))
		}
	}
	return failed
}

// certRollbackText: Satz für die Antwort, ehrlich auch bei unvollständigem Rückweg.
func certRollbackText(failed []string) string {
	if len(failed) == 0 {
		return "alles zurückgenommen"
	}
	return "Zurücknehmen aber unvollständig, bitte prüfen: " + strings.Join(failed, ", ")
}

// certRollbackNote: Zusatz für Fehlertexte, wenn das Zurücknehmen nicht vollständig war.
func certRollbackNote(failed []string) string {
	if len(failed) == 0 {
		return ""
	}
	return " (Zurücknehmen unvollständig, bitte prüfen: " + strings.Join(failed, ", ") + ")"
}

// certApplyNginx prüft die Konfiguration und lädt nginx neu. Bei einem Fehler
// stellt rollback den vorigen Stand her; nginx läuft dann mit der alten Konfiguration weiter.
func (a *updateAgent) certApplyNginx(ctx context.Context, rollback func() []string) error {
	return a.certApplyNginxFallback(ctx, rollback, nil)
}

// certApplyNginxFallback: wie certApplyNginx; scheitert „nginx -t“ und gibt es fallback,
// schreibt fallback einen Ersatzstand (true = geschrieben) und nginx wird einmal neu geprüft.
func (a *updateAgent) certApplyNginxFallback(ctx context.Context, rollback func() []string, fallback func() bool) error {
	out, err := a.certRun(ctx, "nginx", "-t")
	if err != nil && fallback != nil && fallback() {
		out, err = a.certRun(ctx, "nginx", "-t")
	}
	if err != nil {
		failed := rollback()
		text := certScrub(out)
		if text == "" {
			text = err.Error()
		}
		return fmt.Errorf("nginx -t meldet einen Fehler, %s: %s", certRollbackText(failed), text)
	}
	if out, err := a.certRun(ctx, "systemctl", "reload", "nginx"); err != nil {
		failed := rollback()
		_, _ = a.certRun(ctx, "systemctl", "reload", "nginx")
		text := certScrub(out)
		if text == "" {
			text = err.Error()
		}
		return fmt.Errorf("nginx lässt sich nicht neu laden, %s: %s", certRollbackText(failed), text)
	}
	a.vault.recheck.Store(true) // die Sperre des Kennwort-Tresors nach jeder Änderung an nginx nachprüfen
	return nil
}

func (a *updateAgent) certRead(w http.ResponseWriter, r *http.Request) (certRequest, bool) {
	var req certRequest
	if a.mode != "systemd" {
		certFail(w, http.StatusOK, "Zertifikate werden nur im systemd-Betrieb eingerichtet")
		return req, false
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&req); err != nil {
		certFail(w, http.StatusBadRequest, "ungültige Anfrage")
		return req, false
	}
	if !certValidName(req.Name) {
		certFail(w, http.StatusBadRequest, "ungültiger Name")
		return req, false
	}
	if req.Role != "" && req.Role != "pdh" && req.Role != "nextcloud" && req.Role != "mqtt" {
		certFail(w, http.StatusBadRequest, "unbekannte Rolle")
		return req, false
	}
	return req, true
}

// certInstallHandler: POST /v1/certs/install
func (a *updateAgent) certInstallHandler(w http.ResponseWriter, r *http.Request) {
	req, ok := a.certRead(w, r)
	if !ok {
		return
	}
	if req.Role == "pdh" && !certValidUpstream(req.Upstream) {
		certFail(w, http.StatusBadRequest, "ungültige Adresse des PDH (erwartet http://127.0.0.1:<Port>)")
		return
	}
	if req.Role == "mqtt" && !certValidUpstream(req.Upstream) {
		certFail(w, http.StatusBadRequest, "ungültige Adresse des MQTT-Brokers (erwartet http://127.0.0.1:<WebSocket-Port>)")
		return
	}
	fingerprint, err := certParse(req.ChainPEM, req.KeyPEM)
	if err != nil {
		certFail(w, http.StatusBadRequest, err.Error())
		return
	}
	a.certs.mu.Lock()
	defer a.certs.mu.Unlock()
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()

	// Rolle pdh/nextcloud schreibt bzw. ändert eine nginx-Seite. Geht der Seiten-Schritt
	// nicht (nginx fehlt, fremde Seite, Nextcloud-Seite ohne genau ein Zertifikat …), legt
	// der Agent die Dateien trotzdem ab wie bei Rolle "" und sagt im Hinweis (note), was von
	// Hand zu tun ist; die Seite bleibt dann unberührt. Rolle "" schreibt nur die Dateien;
	// ist nginx da, wird trotzdem geprüft und neu geladen (eine von Hand geschriebene Seite
	// übernimmt so das erneuerte Zertifikat), ohne nginx genügt das Ablegen.
	withNginx := a.certNginxPresent()
	sitesDir, group := a.certLayout()
	var sitePath, siteData, prevCert, prevKey, note string
	siteV4 := "" // PDH-Seite mit IPv6-Zeilen: Ersatz ohne IPv6, falls nginx sie nicht annimmt
	where := "Zertifikat liegt unter " + certDir(req.Name) + "/. "
	byHand := func(refusal string) {
		note = where + refusal + ". Bitte das Zertifikat dort von Hand eintragen."
	}
	if req.Role == "nextcloud" && !withNginx {
		note = where + "nginx ist nicht eingerichtet. Die Nextcloud-Seite legt das PDH nicht selbst an – bitte nginx für Nextcloud einrichten und das Zertifikat dort eintragen."
	} else if req.Role != "" && !withNginx {
		note = where + "nginx ist nicht eingerichtet – das nächste Update installiert es, danach richtet das PDH die Seite ein."
	} else {
		switch req.Role {
		case "pdh":
			target, _, own, err := a.certOwnSite(a.certPath(sitesDir + "/" + certPDHSite))
			if err != nil || !own {
				byHand("Die nginx-Seite " + certPDHSite + " stammt nicht vom Update-Agent oder ist nicht lesbar – nicht geändert")
				break
			}
			others, err := a.certSitesWithName(sitesDir, req.Name)
			if err != nil {
				byHand(err.Error() + " – nicht geändert")
				break
			}
			others = a.certWithoutOwnMQTT(sitesDir, req.Name, others) // wird unten weggeräumt
			if len(others) > 0 {
				byHand("Der Name wird schon von der nginx-Seite " + others[0].entry + " bedient – nicht geändert")
				break
			}
			redirect := req.Redirect == nil || *req.Redirect
			sitePath = target // hinter einer Verknüpfung: die Zieldatei, die Verknüpfung bleibt
			v6 := a.certWantV6(sitesDir, certPDHSite)
			siteData = certSiteConf(req.Name, req.Upstream, redirect, v6)
			if v6 {
				siteV4 = certSiteConfV4Only(req.Name, req.Upstream, redirect)
			}
		case "mqtt":
			// Eigene Datei je Name; pdh.conf bleibt unberührt. Ohne Umleitung von Port 80.
			entry := certMQTTSite(req.Name)
			target, _, own, err := a.certOwnSite(a.certPath(sitesDir + "/" + entry))
			if err != nil || !own {
				byHand("Die nginx-Seite " + entry + " stammt nicht vom Update-Agent oder ist nicht lesbar – nicht geändert")
				break
			}
			others, err := a.certSitesNamed(sitesDir, req.Name, entry) // auch pdh.conf zählt
			if err != nil {
				byHand(err.Error() + " – nicht geändert")
				break
			}
			if len(others) > 0 {
				byHand("Der Name wird schon von der nginx-Seite " + others[0].entry + " bedient – nicht geändert")
				break
			}
			sitePath = target
			v6 := a.certWantV6(sitesDir, entry)
			siteData = certSiteConf(req.Name, req.Upstream, false, v6)
			if v6 {
				siteV4 = certSiteConfV4Only(req.Name, req.Upstream, false)
			}
		case "nextcloud":
			// Seite zuerst prüfen: Weicht sie ab, wird sie nicht angefasst.
			p, err := a.certFindNextcloudSite(sitesDir, req.Name)
			if err != nil {
				byHand(err.Error())
				break
			}
			file := " (Datei " + filepath.Base(p) + ")"
			old, err := os.ReadFile(p)
			if err != nil {
				byHand("Nextcloud-Seite ist nicht lesbar – nicht geändert" + file)
				break
			}
			if !certOnlyName(string(old), req.Name) {
				byHand("Die nginx-Seite bedient auch andere Namen – nicht geändert" + file)
				break
			}
			pc, pk, err := certCurrentPaths(string(old))
			if err != nil {
				byHand(err.Error() + file)
				break
			}
			sw, err := certSwapLines(string(old), certChainPath(req.Name), certKeyPath(req.Name))
			if err != nil {
				byHand(err.Error() + file)
				break
			}
			sitePath, siteData, prevCert, prevKey = p, sw, pc, pk
		}
	}

	// Trägt kein Broker mehr den Namen (Rolle nicht mqtt), verschwindet die eigene MQTT-Seite.
	// Liegt sie hinter einer Verknüpfung, geht auch die Verknüpfung weg (sonst zeigt sie ins Leere).
	staleMQTT, staleLink, staleLinkText := "", "", ""
	if req.Role != "mqtt" && withNginx {
		p := a.certPath(sitesDir + "/" + certMQTTSite(req.Name))
		if target, exists, own, err := a.certOwnSite(p); err == nil && exists && own {
			staleMQTT = target
			if target != p {
				if lt, lerr := os.Readlink(p); lerr == nil {
					staleLink, staleLinkText = p, lt
				}
			}
		}
	}

	// Vor dem Schreiben merken, welches Zertifikat jeder andere Name bekommt (certs_guard.go).
	// Der eigene Name zählt nicht; das eigene Zertifikat (bisher und neu) kennt die Prüfung.
	var guardNames []string
	var guardBefore map[string]string
	guardOwn := map[string]bool{fingerprint: true}
	if withNginx && sitePath != "" && (req.Role == "pdh" || req.Role == "mqtt") {
		skip := certPDHSite
		if req.Role == "mqtt" {
			skip = certMQTTSite(req.Name)
		}
		for _, n := range a.certOtherNames(skip) {
			if n != strings.ToLower(req.Name) {
				guardNames = append(guardNames, n)
			}
		}
		if len(guardNames) > 0 {
			if old, err := os.ReadFile(a.certPath(certChainPath(req.Name))); err == nil {
				if fp := certChainFP(old); fp != "" {
					guardOwn[fp] = true
				}
			}
			guardBefore = certProbeAll(ctx, guardNames, certHasIPv6())
		}
	}

	chainFile := a.certPath(certChainPath(req.Name))
	keyFile := a.certPath(certKeyPath(req.Name))
	if staleMQTT == "" && note != "" && certSameFile(chainFile, req.ChainPEM) && certSameFile(keyFile, req.KeyPEM) {
		// Gleicher Stand schon abgelegt (täglicher Abgleich), keine Seite zu schreiben:
		// nichts ändern, nginx nicht neu laden.
		writeMountJSON(w, http.StatusOK, map[string]any{"ok": true, "fingerprint": fingerprint, "note": note})
		return
	}
	dir := a.certPath(certDir(req.Name))
	dirExisted := false
	if st, err := os.Stat(dir); err == nil && st.IsDir() {
		dirExisted = true
	}
	rootExisted := false
	if st, err := os.Stat(a.certPath(certRootDir)); err == nil && st.IsDir() {
		rootExisted = true
	}
	var backups []certBackup
	paths := []string{chainFile, keyFile}
	if sitePath != "" {
		paths = append(paths, sitePath)
	}
	if staleMQTT != "" {
		paths = append(paths, staleMQTT) // immer zuletzt: backups[2] bleibt die Seite
	}
	for _, p := range paths {
		b, err := certTake(p)
		if err != nil {
			certFail(w, http.StatusOK, "Bestehende Datei ist nicht lesbar: "+filepath.Base(p))
			return
		}
		backups = append(backups, b)
	}
	if staleLink != "" {
		backups = append(backups, certBackup{path: staleLink, link: staleLinkText})
	}
	rollback := func() []string {
		failed := certRestoreAll(backups)
		if !dirExisted {
			_ = os.Remove(dir) // nur der selbst angelegte, nun leere Ordner
			if !rootExisted {
				_ = os.Remove(a.certPath(certRootDir))
			}
		}
		return failed
	}

	if err := os.MkdirAll(dir, 0o750); err != nil {
		certFail(w, http.StatusOK, "Ordner für das Zertifikat lässt sich nicht anlegen"+certRollbackNote(rollback()))
		return
	}
	_ = os.Chmod(dir, 0o750)
	_ = a.certChgrp(dir, group)
	if err := a.certWriteAtomic(chainFile, []byte(req.ChainPEM), 0o644, group); err != nil {
		certFail(w, http.StatusOK, "Zertifikat lässt sich nicht schreiben"+certRollbackNote(rollback()))
		return
	}
	if err := a.certWriteAtomic(keyFile, []byte(req.KeyPEM), 0o640, group); err != nil {
		certFail(w, http.StatusOK, "Schlüssel lässt sich nicht schreiben"+certRollbackNote(rollback()))
		return
	}
	if staleMQTT != "" {
		err := error(nil)
		if staleLink != "" {
			err = os.Remove(staleLink)
		}
		if err == nil {
			err = os.Remove(staleMQTT)
		}
		if err != nil {
			certFail(w, http.StatusOK, "Die nginx-Seite "+certMQTTSite(req.Name)+" lässt sich nicht entfernen"+certRollbackNote(rollback()))
			return
		}
	}
	if sitePath != "" {
		if req.Role == "pdh" || req.Role == "mqtt" {
			err = a.certWriteAtomic(sitePath, []byte(siteData), 0o644, "")
		} else {
			// sitePath ist die aufgelöste Zieldatei; die Verknüpfung selbst bleibt.
			err = a.certWriteAtomic(sitePath, []byte(siteData), backups[2].mode, "")
		}
		if err != nil {
			certFail(w, http.StatusOK, "nginx-Seite lässt sich nicht schreiben"+certRollbackNote(rollback()))
			return
		}
	}
	if withNginx {
		// Nimmt nginx die IPv6-Zeilen der PDH-Seite nicht an, einmal ohne sie versuchen.
		var fallback func() bool
		usedV4 := false
		if siteV4 != "" && sitePath != "" {
			fallback = func() bool {
				if a.certWriteAtomic(sitePath, []byte(siteV4), 0o644, "") != nil {
					return false
				}
				usedV4 = true
				return true
			}
		}
		if err := a.certApplyNginxFallback(ctx, rollback, fallback); err != nil {
			certFail(w, http.StatusOK, err.Error())
			return
		}
		if usedV4 {
			note = "nginx nimmt die IPv6-Zeilen nicht an – die Seite hört nur auf IPv4 (Datei " + filepath.Base(sitePath) + ")"
		}
		if guardBefore != nil {
			key, bad := certDisturbed(guardBefore, certProbeSettled(ctx, guardNames, certHasIPv6()), guardOwn)
			if bad && siteV4 != "" && !usedV4 && a.certWriteAtomic(sitePath, []byte(siteV4), 0o644, "") == nil {
				if _, err := a.certRun(ctx, "nginx", "-t"); err == nil {
					if _, err := a.certRun(ctx, "systemctl", "reload", "nginx"); err == nil {
						a.vault.recheck.Store(true)
						k2, bad2 := certDisturbed(guardBefore, certProbeSettled(ctx, guardNames, certHasIPv6()), guardOwn)
						if !bad2 {
							_, name := certProbeKey(key)
							note = "Die Seite hört nur auf IPv4 – mit IPv6 bekäme " + name + " ein anderes Zertifikat (Datei " + filepath.Base(sitePath) + ")"
						}
						key, bad = k2, bad2
					}
				}
			}
			if bad {
				failed := rollback()
				_, _ = a.certRun(ctx, "systemctl", "reload", "nginx")
				addr, name := certProbeKey(key)
				certFail(w, http.StatusOK, "Die neue nginx-Seite würde "+name+" stören (über "+addr+" käme ein anderes Zertifikat) – zurückgenommen"+certRollbackNote(failed))
				return
			}
		}
	}
	resp := map[string]any{"ok": true, "fingerprint": fingerprint}
	// Vorige Pfade nur melden, wenn die Seite umgestellt wurde und noch nicht auf unser Zertifikat zeigte.
	if req.Role == "nextcloud" && sitePath != "" && prevCert != certChainPath(req.Name) {
		resp["previous_cert"], resp["previous_key"] = prevCert, prevKey
	}
	if note != "" {
		resp["note"] = note
	}
	writeMountJSON(w, http.StatusOK, resp)
}

// certSameFile: liegt am Pfad genau dieser Inhalt?
func certSameFile(path, data string) bool {
	b, err := os.ReadFile(path)
	return err == nil && string(b) == data
}

// certFolderBackup hält den Inhalt des Zertifikatsordners im Speicher.
type certFolderBackup struct {
	dir   string
	files map[string][]byte
	modes map[string]os.FileMode
	group string
}

func (a *updateAgent) certTakeFolder(dir, group string) (certFolderBackup, error) {
	fb := certFolderBackup{dir: dir, files: map[string][]byte{}, modes: map[string]os.FileMode{}, group: group}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return fb, nil
	}
	if err != nil {
		return fb, err
	}
	for _, e := range entries {
		if !e.Type().IsRegular() {
			return fb, errors.New("Zertifikatsordner enthält mehr als Dateien")
		}
		p := filepath.Join(dir, e.Name())
		data, err := os.ReadFile(p)
		if err != nil {
			return fb, err
		}
		st, err := os.Stat(p)
		if err != nil {
			return fb, err
		}
		fb.files[e.Name()], fb.modes[e.Name()] = data, st.Mode().Perm()
	}
	return fb, nil
}

// restore legt den Ordner mit denselben Dateien wieder an; gibt die Namen zurück, die nicht gelangen.
func (a *updateAgent) restoreFolder(fb certFolderBackup) []string {
	if len(fb.files) == 0 {
		return nil
	}
	var failed []string
	if err := os.MkdirAll(fb.dir, 0o750); err != nil {
		return []string{filepath.Base(fb.dir)}
	}
	_ = os.Chmod(fb.dir, 0o750)
	_ = a.certChgrp(fb.dir, fb.group)
	for name, data := range fb.files {
		if err := a.certWriteAtomic(filepath.Join(fb.dir, name), data, fb.modes[name], fb.group); err != nil {
			failed = append(failed, name)
		}
	}
	sort.Strings(failed)
	return failed
}

// certSiteReferencing sucht unter allen Seiten die erste, die noch auf den
// Zertifikatsordner des Namens verweist. Eine Seite, die sich nicht auflösen
// oder lesen lässt, zählt als „kann nicht sagen“ und wird ebenfalls genannt.
func (a *updateAgent) certSiteReferencing(sitesDir, name string) (entry string, found bool, err error) {
	entries, err := os.ReadDir(a.certPath(sitesDir))
	if err != nil {
		return "", false, errors.New("nginx-Seiten sind nicht lesbar")
	}
	needle := certDir(name) + "/"
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		p, rerr := a.certResolve(a.certPath(sitesDir + "/" + e.Name()))
		if rerr != nil {
			return e.Name(), true, nil
		}
		st, serr := os.Stat(p)
		if serr != nil {
			return e.Name(), true, nil
		}
		if st.IsDir() {
			continue
		}
		data, rerr := os.ReadFile(p)
		if rerr != nil {
			return e.Name(), true, nil
		}
		if strings.Contains(string(data), needle) {
			return e.Name(), true, nil
		}
	}
	return "", false, nil
}

// certRemoveHandler: POST /v1/certs/remove
//
// Unveränderlich für jede Rolle: Der Zertifikatsordner verschwindet nur, wenn keine
// nginx-Seite mehr darauf verweist. Seite und Ordner werden als ein Satz geändert;
// scheitert „nginx -t“, kommt alles zurück.
func (a *updateAgent) certRemoveHandler(w http.ResponseWriter, r *http.Request) {
	req, ok := a.certRead(w, r)
	if !ok {
		return
	}
	// Ohne gemerkte Pfade wurde die Nextcloud-Seite nie umgestellt (Einrichten hat nur die
	// Dateien abgelegt): Dann gilt dasselbe wie bei Rolle "" – die Verweisprüfung entscheidet.
	restore := req.RestoreCert != "" || req.RestoreKey != ""
	if req.Role == "nextcloud" && restore && (!certValidConfPath(req.RestoreCert) || !certValidConfPath(req.RestoreKey)) {
		certFail(w, http.StatusBadRequest, "Vorige Zertifikatspfade der Nextcloud-Seite fehlen oder sind ungültig")
		return
	}
	a.certs.mu.Lock()
	defer a.certs.mu.Unlock()
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()

	dir := a.certPath(certDir(req.Name))
	if !a.certNginxPresent() {
		// Ohne nginx gibt es keine Seite, die die Dateien braucht.
		if err := os.RemoveAll(dir); err != nil {
			certFail(w, http.StatusOK, "Zertifikatsdateien lassen sich nicht löschen")
			return
		}
		writeMountJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}

	sitesDir, group := a.certLayout()
	var backups []certBackup
	undo := func() []string { return certRestoreAll(backups) }
	refuse := func(msg string) {
		certFail(w, http.StatusOK, msg+certRollbackNote(undo()))
	}

	// dropOwn entfernt eine vom Agenten geschriebene Seite (false = abgelehnt, Antwort ist raus).
	// Eine fremde oder fehlende Seite bleibt; die Verweisprüfung unten entscheidet.
	dropOwn := func(entry string) bool {
		p := a.certPath(sitesDir + "/" + entry)
		target, exists, own, err := a.certOwnSite(p)
		if err != nil {
			refuse("Die nginx-Seite " + entry + " lässt sich nicht prüfen – nicht geändert")
			return false
		}
		if !exists || !own {
			return true
		}
		b, terr := certTake(target)
		if terr != nil {
			refuse("Die nginx-Seite " + entry + " ist nicht lesbar – nicht geändert")
			return false
		}
		if target != p { // Verknüpfung: erst sie, dann das Ziel
			lt, lerr := os.Readlink(p)
			if lerr != nil {
				refuse("Die nginx-Seite " + entry + " ist nicht lesbar – nicht geändert")
				return false
			}
			backups = append(backups, certBackup{path: p, link: lt})
			if err := os.Remove(p); err != nil {
				refuse("Die nginx-Seite " + entry + " lässt sich nicht entfernen – nicht geändert")
				return false
			}
		}
		backups = append(backups, b)
		if err := os.Remove(target); err != nil {
			refuse("Die nginx-Seite " + entry + " lässt sich nicht entfernen – nicht geändert")
			return false
		}
		return true
	}
	// Die eigene MQTT-Seite des Namens geht bei jeder Rolle mit weg.
	if !dropOwn(certMQTTSite(req.Name)) {
		return
	}

	switch req.Role {
	case "pdh":
		if !dropOwn(certPDHSite) {
			return
		}
	case "nextcloud":
		if !restore {
			break // nie umgestellt: wie Rolle ""
		}
		// Keine, mehrere oder eine unlesbare Seite: nichts zurückzutauschen, keine Seite wird
		// angefasst – die Verweisprüfung unten entscheidet (eine unlesbare Seite hält den Ordner).
		p, err := a.certFindNextcloudSite(sitesDir, req.Name)
		if err != nil {
			break
		}
		old, err := os.ReadFile(p)
		if err != nil {
			break
		}
		// Nur zurücktauschen, wenn die Seite noch auf den eigenen Ordner zeigt; sonst bleibt
		// sie unberührt, und die Verweisprüfung unten entscheidet über den Ordner.
		if cur, curKey, cerr := certCurrentPaths(string(old)); cerr != nil || cur != certChainPath(req.Name) || curKey != certKeyPath(req.Name) {
			break
		}
		sw, err := certSwapLines(string(old), req.RestoreCert, req.RestoreKey)
		if err != nil {
			certFail(w, http.StatusOK, err.Error())
			return
		}
		b, err := certTake(p)
		if err != nil {
			certFail(w, http.StatusOK, "Nextcloud-Seite ist nicht lesbar")
			return
		}
		backups = append(backups, b)
		if sw != string(old) {
			if err := a.certWriteAtomic(p, []byte(sw), b.mode, ""); err != nil {
				refuse("Nextcloud-Seite lässt sich nicht schreiben")
				return
			}
		}
	}

	// Verweist noch eine Seite auf den Ordner (oder lässt sich eine nicht prüfen), bleibt alles.
	if entry, found, err := a.certSiteReferencing(sitesDir, req.Name); err != nil {
		refuse(err.Error())
		return
	} else if found {
		refuse("Die nginx-Seite " + entry + " verweist noch auf das Zertifikat oder ist nicht lesbar – nicht geändert")
		return
	}

	fb, err := a.certTakeFolder(dir, group)
	if err != nil {
		refuse("Zertifikatsordner ist nicht lesbar – nicht geändert")
		return
	}
	rollback := func() []string {
		failed := a.restoreFolder(fb)
		return append(failed, certRestoreAll(backups)...)
	}
	if err := os.RemoveAll(dir); err != nil {
		certFail(w, http.StatusOK, "Zertifikatsdateien lassen sich nicht löschen"+certRollbackNote(rollback()))
		return
	}
	if err := a.certApplyNginx(ctx, rollback); err != nil {
		certFail(w, http.StatusOK, err.Error())
		return
	}
	writeMountJSON(w, http.StatusOK, map[string]any{"ok": true})
}

type certStatusEntry struct {
	Name        string `json:"name"`
	NotAfter    string `json:"not_after"`
	Fingerprint string `json:"fingerprint"`
	Site        bool   `json:"site"` // eine nginx-Seite verweist auf /etc/ssl/pdh/<name>/
	// MQTTUpstream: Ziel der eigenen MQTT-Seite des Namens ("" = keine oder veraltet).
	MQTTUpstream string `json:"mqtt_upstream,omitempty"`
}

// certSiteTexts liest alle lesbaren nginx-Seiten (hinter Verknüpfungen). Ohne nginx oder
// ohne lesbaren Seiten-Ordner: nichts. Nicht lesbare Seiten zählen hier nicht – der Status
// sagt nur, ob eine Seite sicher verweist.
func (a *updateAgent) certSiteTexts() []string {
	var out []string
	for _, f := range a.certSiteFiles() {
		out = append(out, f.text)
	}
	return out
}

// certSiteFile: eine Seite im Seiten-Ordner (Eintrag, aufgelöster Inhalt).
type certSiteFile struct{ entry, text string }

// certSiteFiles: wie certSiteTexts, mit dem Namen des Eintrags.
func (a *updateAgent) certSiteFiles() []certSiteFile {
	if !a.certNginxPresent() {
		return nil
	}
	sitesDir, _ := a.certLayout()
	entries, err := os.ReadDir(a.certPath(sitesDir))
	if err != nil {
		return nil
	}
	var out []certSiteFile
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		p, err := a.certResolve(a.certPath(sitesDir + "/" + e.Name()))
		if err != nil {
			continue
		}
		if st, err := os.Stat(p); err != nil || st.IsDir() {
			continue
		}
		if data, err := os.ReadFile(p); err == nil {
			out = append(out, certSiteFile{entry: e.Name(), text: string(data)})
		}
	}
	return out
}

var (
	certListen443Re   = regexp.MustCompile(`(?m)^[ \t]*listen[ \t]+(?:[0-9.]+:)?443\b`)
	certListen443V6Re = regexp.MustCompile(`(?m)^[ \t]*listen[ \t]+\[[^\]]*\]:443\b`)
)

// certWantV6: Soll eine Seite des Agenten zusätzlich auf IPv6 hören? Nur, wenn der Server
// IPv6 hat und jede andere Seite auf Port 443 ebenfalls auf IPv6 hört – sonst bekäme jeder
// Aufruf über IPv6 (auch der Tunnel über ::1) für deren Namen das Zertifikat dieser Seite.
// skipEntry ist die eigene Datei. Nicht lesbare Seiten zählen als „nur IPv4“.
func (a *updateAgent) certWantV6(sitesDir, skipEntry string) bool {
	if !certHasIPv6() {
		return false
	}
	entries, err := os.ReadDir(a.certPath(sitesDir))
	if err != nil {
		return false
	}
	for _, e := range entries {
		if e.Name() == skipEntry || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		p, err := a.certResolve(a.certPath(sitesDir + "/" + e.Name()))
		if err != nil {
			return false
		}
		if st, err := os.Stat(p); err != nil || st.IsDir() {
			continue
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return false
		}
		if certListen443Re.Match(data) && !certListen443V6Re.Match(data) {
			return false
		}
	}
	return true
}

// certStatusHandler: GET /v1/certs/status – ohne nginx oder ohne Ordner eine
// leere Liste, kein Fehler.
func (a *updateAgent) certStatusHandler(w http.ResponseWriter, _ *http.Request) {
	certs := []certStatusEntry{}
	entries, err := os.ReadDir(a.certPath(certRootDir))
	if err == nil {
		var sites []certSiteFile
		if len(entries) > 0 {
			sites = a.certSiteFiles()
		}
		sitesDir := ""
		if len(sites) > 0 {
			sitesDir, _ = a.certLayout()
		}
		uses := func(name string) bool {
			needle := certDir(name) + "/"
			for _, s := range sites {
				if strings.Contains(s.text, needle) && !certSiteStale(s.text, a.certWantV6(sitesDir, s.entry)) {
					return true
				}
			}
			return false
		}
		for _, e := range entries {
			if !e.IsDir() || !certValidName(e.Name()) {
				continue
			}
			data, err := os.ReadFile(a.certPath(certChainPath(e.Name())))
			if err != nil {
				continue
			}
			blk, _ := pem.Decode(data)
			if blk == nil || blk.Type != "CERTIFICATE" {
				continue
			}
			c, err := x509.ParseCertificate(blk.Bytes)
			if err != nil {
				continue
			}
			sum := sha256.Sum256(c.Raw)
			entry := certStatusEntry{
				Name:        e.Name(),
				NotAfter:    c.NotAfter.UTC().Format(time.RFC3339),
				Fingerprint: hex.EncodeToString(sum[:]),
				Site:        uses(e.Name()),
			}
			if sitesDir != "" && entry.Site {
				entry.MQTTUpstream = a.certMQTTUpstream(sitesDir, e.Name())
			}
			certs = append(certs, entry)
		}
	}
	sort.Slice(certs, func(i, j int) bool { return certs[i].Name < certs[j].Name })
	writeMountJSON(w, http.StatusOK, map[string]any{"ok": true, "nginx": a.mode == "systemd" && a.certNginxPresent(), "certs": certs})
}

// certSiteStale: eine vom Update-Agent geschriebene PDH-Seite, der die Gitea-Einbindung
// (certGitInclude) oder bei vorhandenem IPv6 die IPv6-Zeile fehlt. Der Status meldet sie als "ohne Seite", damit das PDH sie
// einmal neu einrichtet. Fremde Dateien (ohne Kopfzeile) bleiben unberührt; eine Seite mit dem
// Vermerk certSiteV6Off (nginx hat die IPv6-Zeilen abgelehnt) gilt nicht als veraltet.
func certSiteStale(text string, v6 bool) bool {
	if !strings.HasPrefix(text, certSiteHeader) {
		return false
	}
	if !strings.Contains(text, certGitInclude) {
		return true
	}
	return v6 && !strings.Contains(text, "listen [::]:443 ssl;") && !strings.Contains(text, "\n"+certSiteV6Off+"\n")
}
