package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// sshKeyEnv: Agent mit einem Heimverzeichnis im Temp-Ordner; Besitzerprüfung und chown sind in Tests aus.
func sshKeyEnv(t *testing.T) (*updateAgent, string, *httptest.Server) {
	t.Helper()
	oOwner, oChown, oStrict := sshKeyOwner, sshKeyChown, sshKeyStrict
	sshKeyOwner = func(os.FileInfo) (string, bool) { return "1000", true }
	sshKeyChown, sshKeyStrict = false, false
	t.Cleanup(func() { sshKeyOwner, sshKeyChown, sshKeyStrict = oOwner, oChown, oStrict })
	home := t.TempDir()
	a := &updateAgent{token: strings.Repeat("t", 32), mode: "systemd"}
	a.termUser = func(context.Context) (termAccount, error) {
		return termAccount{Name: "michael", UID: "1000", GID: "1000", Home: home}, nil
	}
	mux := http.NewServeMux()
	a.sshRoutes(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return a, home, srv
}

func sshKeyCall(t *testing.T, a *updateAgent, srv *httptest.Server, method, path string, body any) (int, map[string]any) {
	t.Helper()
	var rd *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	} else {
		rd = bytes.NewReader(nil)
	}
	req, _ := http.NewRequest(method, srv.URL+path, rd)
	req.Header.Set("Authorization", "Bearer "+a.token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func edPub(t *testing.T) string {
	t.Helper()
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	sp, _ := ssh.NewPublicKey(pub)
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sp)))
}

func readAuth(t *testing.T, home string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(home, ".ssh", "authorized_keys"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestSSHKeyNormalizeRejects(t *testing.T) {
	good := edPub(t)
	rsa2048, _ := rsa.GenerateKey(rand.Reader, 2048)
	rp, _ := ssh.NewPublicKey(&rsa2048.PublicKey)
	cases := map[string]string{
		"leer":               "",
		"option command":     `command="rm -rf /" ` + good,
		"option from":        `from="1.2.3.4" ` + good,
		"zwei Zeilen":        good + "\n" + good,
		"Zeilenumbruch":      good + "\nssh-rsa AAAA",
		"Steuerzeichen":      good + " a\x01b",
		"kein Schlüssel":     "hallo welt",
		"privater Schlüssel": "-----BEGIN OPENSSH PRIVATE KEY-----",
		"rsa zu kurz":        strings.TrimSpace(string(ssh.MarshalAuthorizedKey(rp))),
		"zu lang":            good + " " + strings.Repeat("x", sshKeyLineMax),
	}
	for name, in := range cases {
		if _, _, err := sshKeyNormalize(in, ""); err == nil {
			t.Errorf("%s: angenommen", name)
		}
	}
}

func TestSSHKeyNormalizeBuildsOwnLine(t *testing.T) {
	good := edPub(t)
	line, _, err := sshKeyNormalize(good+" evil;rm -rf / $(x)", "Büro PC!")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(line, " pdh-ssh-key BroPC") || strings.ContainsAny(line, ";$()") {
		t.Errorf("Zeile: %q", line)
	}
	// Kommentar des Aufrufers wird (bereinigt) zur Beschriftung, wenn keine angegeben ist
	line, _, _ = sshKeyNormalize(good+" laptop@home", "")
	if !strings.HasSuffix(line, " pdh-ssh-key laptop@home") {
		t.Errorf("Zeile: %q", line)
	}
}

func TestSSHKeyAdoptIsIdempotentAndKeepsOthers(t *testing.T) {
	a, home, srv := sshKeyEnv(t)
	dir := filepath.Join(home, ".ssh")
	_ = os.MkdirAll(dir, 0o700)
	other := edPub(t)
	existing := "# eigener Eintrag\n" + `command="/bin/true",no-pty ` + other + " fremd" // ohne Zeilenende
	if err := os.WriteFile(filepath.Join(dir, "authorized_keys"), []byte(existing), 0o600); err != nil {
		t.Fatal(err)
	}
	mine := edPub(t)
	code, out := sshKeyCall(t, a, srv, "POST", "/v1/ssh/key/adopt", map[string]string{"public": mine + " Laptop", "label": "Laptop"})
	if code != 200 || out["added"] != true {
		t.Fatalf("adopt: %d %v", code, out)
	}
	got := readAuth(t, home)
	if !strings.HasPrefix(got, existing+"\n") || strings.Count(got, "\n") != 3 {
		t.Fatalf("vorhandene Zeilen verändert oder fehlend:\n%s", got)
	}
	if !strings.Contains(got, strings.Fields(mine)[1]+" pdh-ssh-key Laptop\n") {
		t.Errorf("neue Zeile fehlt:\n%s", got)
	}
	// zweites Mal: nichts doppelt, keine neue Sicherung nötig
	before := readAuth(t, home)
	code, out = sshKeyCall(t, a, srv, "POST", "/v1/ssh/key/adopt", map[string]string{"public": mine})
	if code != 200 || out["already"] != true || out["added"] == true || readAuth(t, home) != before {
		t.Fatalf("nicht idempotent: %d %v", code, out)
	}
	// dasselbe auch dann, wenn der Schlüssel schon ohne Kennzeichnung (fremd) in der Datei steht
	code, out = sshKeyCall(t, a, srv, "POST", "/v1/ssh/key/adopt", map[string]string{"public": other})
	if out["already"] != true || readAuth(t, home) != before {
		t.Fatalf("vorhandener fremder Schlüssel doppelt: %d %v", code, out)
	}
	// Sicherung mit 0600 vorhanden
	ents, _ := os.ReadDir(dir)
	baks := 0
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), sshBakPrefix) {
			baks++
		}
		if strings.HasPrefix(e.Name(), ".pdh-tmp-") {
			t.Errorf("Temporärdatei blieb: %s", e.Name())
		}
	}
	if baks != 1 {
		t.Errorf("Sicherungen: %d", baks)
	}
}

func TestSSHKeyGenerateShowsPrivateOnceAndStoresPublicOnly(t *testing.T) {
	a, home, srv := sshKeyEnv(t)
	code, out := sshKeyCall(t, a, srv, "POST", "/v1/ssh/key/generate", map[string]string{"label": "admin"})
	if code != 200 || out["added"] != true {
		t.Fatalf("generate: %d %v", code, out)
	}
	priv, _ := out["private"].(string)
	if !strings.HasPrefix(priv, "-----BEGIN OPENSSH PRIVATE KEY-----") {
		t.Fatalf("privater Schlüssel fehlt: %q", priv)
	}
	signer, err := ssh.ParsePrivateKey([]byte(priv))
	if err != nil {
		t.Fatal(err)
	}
	if ssh.FingerprintSHA256(signer.PublicKey()) != out["fingerprint"] {
		t.Error("Fingerabdruck passt nicht zum privaten Schlüssel")
	}
	file := readAuth(t, home)
	if strings.Contains(file, "PRIVATE") || !strings.Contains(file, "pdh-ssh-key admin") {
		t.Errorf("Datei:\n%s", file)
	}
	// Stand zeigt nie einen privaten Schlüssel
	_, st := sshKeyCall(t, a, srv, "GET", "/v1/ssh/key", nil)
	b, _ := json.Marshal(st)
	if strings.Contains(string(b), "PRIVATE") || strings.Contains(string(b), `"private"`) {
		t.Errorf("Stand enthält privaten Teil: %s", b)
	}
	// ein zweiter Schlüssel nur nach dem Entfernen des ersten
	code, out = sshKeyCall(t, a, srv, "POST", "/v1/ssh/key/generate", map[string]string{})
	if code != 409 || out["private"] != nil {
		t.Fatalf("zweiter Schlüssel: %d %v", code, out)
	}
}

func TestSSHKeyRemoveOnlyOwnMarkedLine(t *testing.T) {
	a, home, srv := sshKeyEnv(t)
	dir := filepath.Join(home, ".ssh")
	_ = os.MkdirAll(dir, 0o700)
	foreign := edPub(t)
	_ = os.WriteFile(filepath.Join(dir, "authorized_keys"), []byte(foreign+" fremd\n"), 0o600)
	fk, _, _, _, _ := ssh.ParseAuthorizedKey([]byte(foreign))
	fp := ssh.FingerprintSHA256(fk)
	// fremder, nicht gekennzeichneter Schlüssel wird nie entfernt
	code, out := sshKeyCall(t, a, srv, "POST", "/v1/ssh/key/remove", map[string]string{"fingerprint": fp})
	if code != 200 || out["removed"] == true || !strings.Contains(readAuth(t, home), "fremd") {
		t.Fatalf("fremder Schlüssel entfernt: %d %v", code, out)
	}
	_, gen := sshKeyCall(t, a, srv, "POST", "/v1/ssh/key/generate", map[string]string{})
	code, out = sshKeyCall(t, a, srv, "POST", "/v1/ssh/key/remove", map[string]string{"fingerprint": gen["fingerprint"].(string)})
	if code != 200 || out["removed"] != true {
		t.Fatalf("remove: %d %v", code, out)
	}
	if got := readAuth(t, home); got != foreign+" fremd\n" {
		t.Errorf("Datei nach dem Entfernen:\n%q", got)
	}
	if code, _ := sshKeyCall(t, a, srv, "POST", "/v1/ssh/key/remove", map[string]string{"fingerprint": "kaputt"}); code != 400 {
		t.Errorf("ungültiger Fingerabdruck: %d", code)
	}
}

func TestSSHKeyRefusesSymlinksAndWrongOwner(t *testing.T) {
	a, home, srv := sshKeyEnv(t)
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(home, ".ssh")); err != nil {
		t.Skip("keine Verknüpfungen möglich:", err)
	}
	code, out := sshKeyCall(t, a, srv, "POST", "/v1/ssh/key/adopt", map[string]string{"public": edPub(t)})
	if code == 200 {
		t.Fatalf(".ssh als Verknüpfung angenommen: %v", out)
	}
	if ents, _ := os.ReadDir(outside); len(ents) != 0 {
		t.Errorf("außerhalb geschrieben: %v", ents)
	}
	_ = os.Remove(filepath.Join(home, ".ssh"))
	_ = os.MkdirAll(filepath.Join(home, ".ssh"), 0o700)
	_ = os.WriteFile(filepath.Join(outside, "ziel"), []byte("x"), 0o600)
	if err := os.Symlink(filepath.Join(outside, "ziel"), filepath.Join(home, ".ssh", "authorized_keys")); err == nil {
		if code, _ := sshKeyCall(t, a, srv, "POST", "/v1/ssh/key/adopt", map[string]string{"public": edPub(t)}); code == 200 {
			t.Error("authorized_keys als Verknüpfung angenommen")
		}
		if b, _ := os.ReadFile(filepath.Join(outside, "ziel")); string(b) != "x" {
			t.Error("Ziel der Verknüpfung verändert")
		}
	}
	_ = os.Remove(filepath.Join(home, ".ssh", "authorized_keys"))
	sshKeyOwner = func(os.FileInfo) (string, bool) { return "0", true } // gehört root
	if code, _ := sshKeyCall(t, a, srv, "POST", "/v1/ssh/key/adopt", map[string]string{"public": edPub(t)}); code == 200 {
		t.Error("Heimverzeichnis eines anderen Besitzers angenommen")
	}
}

func TestSSHKeyBackupsKeepLastFive(t *testing.T) {
	a, home, srv := sshKeyEnv(t)
	o := sshKeyNow
	t.Cleanup(func() { sshKeyNow = o })
	base := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	i := 0
	sshKeyNow = func() time.Time { i++; return base.Add(time.Duration(i) * time.Second) }
	for n := 0; n < 8; n++ {
		if code, out := sshKeyCall(t, a, srv, "POST", "/v1/ssh/key/adopt", map[string]string{"public": edPub(t)}); code != 200 {
			t.Fatalf("adopt %d: %v", n, out)
		}
	}
	ents, _ := os.ReadDir(filepath.Join(home, ".ssh"))
	baks := 0
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), sshBakPrefix) {
			baks++
		}
	}
	if baks != sshBackupKeep {
		t.Errorf("Sicherungen: %d, erwartet %d", baks, sshBackupKeep)
	}
	if strings.Count(readAuth(t, home), "\n") != 8 {
		t.Error("nicht alle acht Schlüssel in der Datei")
	}
}

func TestSSHKeyStateAndModes(t *testing.T) {
	a, _, srv := sshKeyEnv(t)
	_, st := sshKeyCall(t, a, srv, "GET", "/v1/ssh/key", nil)
	if st["available"] != true || st["account"] != "michael" {
		t.Fatalf("Stand: %v", st)
	}
	a.mode = "docker"
	_, st = sshKeyCall(t, a, srv, "GET", "/v1/ssh/key", nil)
	if st["available"] == true {
		t.Errorf("Docker: %v", st)
	}
	if code, _ := sshKeyCall(t, a, srv, "POST", "/v1/ssh/key/generate", map[string]string{}); code != 503 {
		t.Errorf("Docker generate: %d", code)
	}
	// ohne Token: abgelehnt
	resp, _ := http.Get(srv.URL + "/v1/ssh/key")
	if resp.StatusCode != 401 {
		t.Errorf("ohne Token: %d", resp.StatusCode)
	}
}

func TestSSHKeyAccountNeverRoot(t *testing.T) {
	a, _, srv := sshKeyEnv(t)
	a.termUser = func(context.Context) (termAccount, error) {
		return termAccount{Name: "root", UID: "0", GID: "0", Home: "/root"}, nil
	}
	if code, _ := sshKeyCall(t, a, srv, "POST", "/v1/ssh/key/generate", map[string]string{}); code == 200 {
		t.Error("für root erzeugt")
	}
}

func TestSSHKeyRefusesWrongOwner(t *testing.T) {
	a, home, srv := sshKeyEnv(t)
	sshKeyOwner = func(os.FileInfo) (string, bool) { return "0", true } // gehört root
	if code, _ := sshKeyCall(t, a, srv, "POST", "/v1/ssh/key/adopt", map[string]string{"public": edPub(t)}); code == 200 {
		t.Error("Heimverzeichnis eines anderen Besitzers angenommen")
	}
	if _, err := os.Stat(filepath.Join(home, ".ssh")); err == nil {
		t.Error(".ssh trotz Ablehnung angelegt")
	}
}
