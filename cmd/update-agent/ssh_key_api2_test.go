package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// Weitere Fälle der Prüfung (Optionen, Zertifikate, DSA, Leerraum, Kennzeichnung im Kommentar).
func TestSSHKeyNormalizeMoreCases(t *testing.T) {
	good := edPub(t)
	rej := map[string]string{
		"restrict":            "restrict " + good,
		"cert-authority":      "cert-authority " + good,
		"no-touch-required":   "no-touch-required " + good,
		"Option mit Komma":    `no-pty,command="x" ` + good,
		"Zertifikat":          "ssh-ed25519-cert-v01@openssh.com AAAAIHNzaC1lZDI1NTE5LWNlcnQtdjAxQG9wZW5zc2guY29t",
		"RSA-Zertifikat":      "ssh-rsa-cert-v01@openssh.com AAAA",
		"DSA":                 "ssh-dss AAAAB3NzaC1kc3MAAACBAP",
		"sk-Schlüssel kaputt": "sk-ssh-ed25519@openssh.com AAAA",
		"Tab-Zeilenumbruch":   good + "\t\n" + good,
	}
	for name, in := range rej {
		if _, _, err := sshKeyNormalize(in, ""); err == nil {
			t.Errorf("%s: angenommen", name)
		}
	}
	// Tabulator und mehrere Leerzeichen zwischen den Feldern sind erlaubt und ergeben eine saubere Zeile.
	parts := strings.Fields(good)
	line, _, err := sshKeyNormalize("  "+parts[0]+" \t "+parts[1]+"   mein  rechner  ", "")
	if err != nil {
		t.Fatalf("Leerraum: %v", err)
	}
	if strings.ContainsAny(line, "\t") || strings.Contains(line, "  ") || !strings.Contains(line, " "+sshKeyMarker) {
		t.Errorf("Zeile nicht sauber: %q", line)
	}
	// Kommentar mit der Kennzeichnung darf keine zweite Kennzeichnung oder Option einschleusen.
	line, _, err = sshKeyNormalize(good+" pdh-ssh-key", "")
	if err != nil || strings.Count(line, sshKeyMarker) != 1 {
		t.Errorf("Kommentar mit Kennzeichnung: %q %v", line, err)
	}
	line, _, err = sshKeyNormalize(good+" x", `pdh-ssh-key from="1.2.3.4"`)
	if err != nil || strings.Contains(line, `"`) || strings.HasPrefix(line, "from") {
		t.Errorf("Beschriftung mit Option: %q %v", line, err)
	}
	// RSA ab 3072 Bit geht, kürzer nicht (schon geprüft) – 3072 hier mit echter Erzeugung.
	rk, _ := rsa.GenerateKey(rand.Reader, 3072)
	rp, _ := ssh.NewPublicKey(&rk.PublicKey)
	if _, _, err := sshKeyNormalize(strings.TrimSpace(string(ssh.MarshalAuthorizedKey(rp))), ""); err != nil {
		t.Errorf("RSA 3072: %v", err)
	}
}

// Der Agent setzt from=… selbst; „direkt“ lässt es weg; die Zeile bleibt „vom PDH“ (entfernbar).
func TestSSHKeyAdoptSetsFromOption(t *testing.T) {
	a, home, srv := sshKeyEnv(t)
	k1, k2 := edPub(t), edPub(t)
	if c, _ := sshKeyCall(t, a, srv, "POST", "/v1/ssh/key/adopt", map[string]any{"public": k1}); c != 200 {
		t.Fatalf("adopt: %d", c)
	}
	if c, _ := sshKeyCall(t, a, srv, "POST", "/v1/ssh/key/adopt", map[string]any{"public": k2, "direct": true}); c != 200 {
		t.Fatalf("adopt direkt: %d", c)
	}
	got := readAuth(t, home)
	var restricted, open int
	for _, ln := range strings.Split(strings.TrimSpace(got), "\n") {
		if !strings.Contains(ln, "no-agent-forwarding,no-X11-forwarding ") {
			t.Errorf("ohne Weiterleitungs-Sperren: %q", ln)
		}
		if strings.HasPrefix(ln, sshFromOpt+","+sshNoFwdOpts+" ") {
			restricted++
			if !strings.Contains(ln, strings.Fields(k1)[1]) {
				t.Errorf("from= an der falschen Zeile: %q", ln)
			}
		} else {
			open++
			if strings.Contains(ln, "from=") {
				t.Errorf("direkt mit from=: %q", ln)
			}
		}
	}
	if restricted != 1 || open != 1 {
		t.Fatalf("Zeilen: %d mit, %d ohne from=\n%s", restricted, open, got)
	}
	_, st := sshKeyCall(t, a, srv, "GET", "/v1/ssh/key", nil)
	for _, k := range st["keys"].([]any) {
		m := k.(map[string]any)
		if m["managed"] != true {
			t.Errorf("nicht als eigener Schlüssel erkannt: %v", m)
		}
	}
	// Die öffentliche Zeile in der Antwort enthält nie from= (sie wird weitergegeben).
	a, _, srv = sshKeyEnv(t)
	_, res := sshKeyCall(t, a, srv, "POST", "/v1/ssh/key/generate", map[string]any{})
	if p, _ := res["public"].(string); strings.Contains(p, "from=") || res["restricted"] != true {
		t.Errorf("generate: public=%q restricted=%v", p, res["restricted"])
	}
}

// Eine gekennzeichnete Zeile mit fremden Optionen ist nicht „vom PDH“ und wird nie entfernt.
func TestSSHKeyRemoveKeepsMarkedLineWithForeignOptions(t *testing.T) {
	a, home, srv := sshKeyEnv(t)
	k := edPub(t)
	fp := ""
	if pk, _, _, _, err := ssh.ParseAuthorizedKey([]byte(k)); err == nil {
		fp = ssh.FingerprintSHA256(pk)
	}
	for _, opt := range []string{`command="/bin/true" `, `no-pty `, `restrict `, `from="10.0.0.1" `} {
		dir := filepath.Join(home, ".ssh")
		_ = os.MkdirAll(dir, 0o700)
		line := opt + k + " " + sshKeyMarker + "\n"
		if err := os.WriteFile(filepath.Join(dir, "authorized_keys"), []byte(line), 0o600); err != nil {
			t.Fatal(err)
		}
		c, out := sshKeyCall(t, a, srv, "POST", "/v1/ssh/key/remove", map[string]any{"fingerprint": fp})
		if c != 200 || out["removed"] == true {
			t.Errorf("%q: entfernt (%d %v)", opt, c, out)
		}
		if readAuth(t, home) != line {
			t.Errorf("%q: Datei verändert", opt)
		}
	}
}

// Wurde die Datei seit dem Lesen geändert (zum Beispiel durch ssh-copy-id), wird nichts geschrieben.
func TestSSHKeyWriteDetectsConcurrentChange(t *testing.T) {
	_, home, _ := sshKeyEnv(t)
	acct := termAccount{Name: "michael", UID: "1000", GID: "1000", Home: home}
	hr, err := sshOpenHome(acct)
	if err != nil {
		t.Fatal(err)
	}
	defer hr.Close()
	sub, _, err := sshOpenSSH(hr, acct, true)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	p := filepath.Join(home, ".ssh", "authorized_keys")
	if err := os.WriteFile(p, []byte("# alt\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, stamp, err := sshReadAuth(sub, acct)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("# alt\n# fremd ergänzt\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	err = sshWriteFile(sub, acct, sshAuthName, []byte("neu\n"), &stamp)
	if ke, ok := err.(*sshKeyErr); !ok || ke.Code != 409 {
		t.Fatalf("erwartet 409, bekam %v", err)
	}
	b, _ := os.ReadFile(p)
	if !strings.Contains(string(b), "fremd ergänzt") {
		t.Errorf("Datei überschrieben: %q", b)
	}
	ents, _ := os.ReadDir(filepath.Join(home, ".ssh"))
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), ".pdh-tmp-") {
			t.Errorf("Temporärdatei übrig: %s", e.Name())
		}
	}
}

// Läuft der Dienst als root, legt der Agent nichts an.
func TestSSHKeyRefusesRootAccount(t *testing.T) {
	a, home, srv := sshKeyEnv(t)
	a.termUser = func(context.Context) (termAccount, error) {
		return termAccount{Name: "root", UID: "0", GID: "0", Home: home}, nil
	}
	if c, _ := sshKeyCall(t, a, srv, "POST", "/v1/ssh/key/adopt", map[string]any{"public": edPub(t)}); c == 200 {
		t.Fatal("root angenommen")
	}
	if _, err := os.Stat(filepath.Join(home, ".ssh")); err == nil {
		t.Error(".ssh bei root angelegt")
	}
}

func TestSSHKeyNowSeamStillUsed(t *testing.T) {
	// Sicherung trägt die Zeit der Naht (Gegenprobe zu den Umbauten an sshBackup).
	o := sshKeyNow
	sshKeyNow = func() time.Time { return time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC) }
	t.Cleanup(func() { sshKeyNow = o })
	a, home, srv := sshKeyEnv(t)
	_ = os.MkdirAll(filepath.Join(home, ".ssh"), 0o700)
	_ = os.WriteFile(filepath.Join(home, ".ssh", "authorized_keys"), []byte("# x\n"), 0o600)
	if c, _ := sshKeyCall(t, a, srv, "POST", "/v1/ssh/key/adopt", map[string]any{"public": edPub(t)}); c != 200 {
		t.Fatal(c)
	}
	if _, err := os.Stat(filepath.Join(home, ".ssh", sshBakPrefix+"20261218-100000")); err != nil {
		t.Errorf("Sicherung fehlt: %v", err)
	}
}

// K7: Das Protokoll des Agenten enthält den privaten Teil nie (auch nicht Teile des PEM-Textes).
func TestSSHKeyAgentLogNeverHasPrivatePart(t *testing.T) {
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	a, _, srv := sshKeyEnv(t)
	_, res := sshKeyCall(t, a, srv, "POST", "/v1/ssh/key/generate", map[string]any{"label": "x"})
	priv, _ := res["private"].(string)
	if !strings.Contains(priv, "PRIVATE KEY") {
		t.Fatalf("kein privater Schlüssel in der Antwort: %v", res)
	}
	body := strings.Join(strings.Split(strings.TrimSpace(priv), "\n")[1:3], "")
	out := buf.String()
	if strings.Contains(out, "PRIVATE KEY") || strings.Contains(out, body[:40]) {
		t.Errorf("privater Teil im Protokoll:\n%s", out)
	}
}