package web

import (
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/grafanadb"
	"pdh/internal/schoner"
)

// Seite „Bildschirmschoner für Windows“ in beiden Rahmen: neuer Code und Befehl stehen nur, wenn sie gerade erzeugt
// wurden; Vertrauensbefehle ohne Schlüssel; fehlendes Werkzeug wird mit Befehl genannt.
func TestSaverWindowsPageRender(t *testing.T) {
	certPEM, keyPEM, err := newCodeSignCert("PDH", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	full, err := parseCodeSign(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	cs := full.Cert
	for _, newFrame := range []bool{false, true} {
		b := BaseData{Lang: "de", Page: "saver-windows", NewFrame: newFrame}
		b.Title = "Bildschirmschoner für Windows"
		b.Look = b.Brand.DefaultLook()
		d := SaverWindowsData{BaseData: b, ProgramVersion: schoner.ProgramVersion, Inside: true, SaverOn: true, CanSign: true, CanCert: true,
			Secure: true, BaseOK: true,
			Addrs: []saverWinAddr{{Key: "intern", Label: "Intern (Firmennetz, eingestellte Adresse)", Base: "https://pdh.example"},
				{Key: "tailnet", Label: "Tailnet (Tailscale)", Base: "https://pdh.tail1234.ts.net"},
				{Key: "cloudflare", Label: "Cloudflare (von außen)", Base: "https://pdh-cf.example"}},
			Profiles: []saverProfile{{ID: "01a18200-0000-7000-8000-000000000001", Name: "Halle 1"}, {ID: "01a18200-0000-7000-8000-000000000002", Name: "Büro", IsDefault: true}},
			PCs: []saverWinPC{{ID: "01a18200-0000-7000-8000-0000000000a1", Name: "PC-Meister", ProfileID: "01a18200-0000-7000-8000-000000000001",
				ProfileName: "Halle 1", Version: "0.9.0", Outdated: true, LastSeen: "16.12.2026 08:00"},
				{ID: "01a18200-0000-7000-8000-0000000000a2", Name: "PC-Alt", Revoked: true, Reason: "hand"}},
			Codes:       []pcCode{{ID: "01a18200-0000-7000-8000-0000000000c1", ProfileName: "Halle 1", MaxUses: 10, Uses: 3, ExpiresAt: time.Now().Add(time.Hour)}},
			HaveProgram: true, Program: pcProgram{Version: schoner.ProgramVersion, SHA256: strings.Repeat("ab", 32)},
			Sign: pcSignState{HaveBuild: true, HaveCert: true, Missing: errPCNoTool.Error()}, ToolInstall: "sudo apt-get install -y osslsigncode",
			CertPresent: true, CertName: cs.Subject.CommonName, CertValid: "01.01.2036", CertSHA1: certSHA1(cs.Raw), CertSHA256: pkiFingerprintRaw(cs.Raw),
			TrustUser: pcTrustCommand(cs.Raw, false), TrustMachine: pcTrustCommand(cs.Raw, true)}
		out := renderFrameForTest(t, "saver_windows", d)
		for _, want := range []string{"PC-Meister", "veraltet", "von Hand gesperrt", "3 von 10 genutzt", "apt-get install -y osslsigncode",
			`Cert:\CurrentUser\Root`, `Cert:\LocalMachine\Root`, "nicht unter „Vertrauenswürdige Herausgeber“", certSHA1(cs.Raw),
			`name="weg"`, `value="intern"`, `value="tailnet"`, `value="cloudflare"`, "https://pdh.tail1234.ts.net",
				"<details>", "nur bewusst wählen",
			`action="/admin/schoner-windows/code"`, `action="/admin/schoner-windows/befehl"`, `action="/admin/schoner-windows/signieren"`} {
			if !strings.Contains(out, want) {
				t.Errorf("neu=%v: %q fehlt", newFrame, want)
			}
		}
		// W1: kein Import unter „Vertrauenswürdige Herausgeber“; der Befehl für den Benutzer steht vor der Variante
		// für alle Benutzer, die erst aufgeklappt werden muss
		if strings.Contains(out, "TrustedPublisher") || strings.Contains(out, "„Vertrauenswürdige Herausgeber“ je") {
			t.Errorf("neu=%v: Import unter „Vertrauenswürdige Herausgeber“ angeboten", newFrame)
		}
		if iu, im, det := strings.Index(out, `id="sw-trust-user"`), strings.Index(out, `id="sw-trust-machine"`), strings.Index(out, "<details>"); iu < 0 || im < 0 || !(iu < det && det < im) {
			t.Errorf("neu=%v: Befehl für alle Benutzer nicht als bewusst gewählte Variante (user %d, details %d, machine %d)", newFrame, iu, det, im)
		}
		for _, bad := range []string{"PRIVATE KEY", "sw-newcode", `id="sw-cmd"`} {
			if strings.Contains(out, bad) {
				t.Errorf("neu=%v: %q darf nicht stehen", newFrame, bad)
			}
		}
		// frisch erzeugt: Code und Befehl erscheinen
		d.NewCode, d.NewCodeProfile, d.NewCodeUses, d.NewCodeUntil = "ABCD-EFGH-JKLM", "Halle 1", 10, "16.12.2026 18:00"
		d.Command, d.CommandUntil, d.CommandFirst = pcInstallCommand("https://pdh.example/schoner/pc/datei/X", d.Program.SHA256, certSHA1(cs.Raw), true), "12:15", true
		out = renderFrameForTest(t, "saver_windows", d)
		for _, want := range []string{"ABCD-EFGH-JKLM", "Get-FileHash", "InstallScreenSaver", "12:15"} {
			if !strings.Contains(out, want) {
				t.Errorf("neu=%v: %q fehlt nach dem Erzeugen", newFrame, want)
			}
		}
		// W3: unverschlüsselt aufgerufen – keine Befehle, kein Formular für Befehle, stattdessen Hinweis
		d.NewCode, d.Command = "", ""
		plain := d
		plain.Secure, plain.TrustUser, plain.TrustMachine = false, "", ""
		out = renderFrameForTest(t, "saver_windows", plain)
		if strings.Contains(out, "Import-Certificate") || strings.Contains(out, `action="/admin/schoner-windows/befehl"`) ||
			!strings.Contains(out, "nur, wenn diese Seite verschlüsselt (https) aufgerufen wird") {
			t.Errorf("neu=%v: ohne https Befehle angeboten oder kein Hinweis", newFrame)
		}
		noBase := d
		noBase.BaseOK = false
		if out = renderFrameForTest(t, "saver_windows", noBase); strings.Contains(out, `action="/admin/schoner-windows/befehl"`) ||
			!strings.Contains(out, "braucht das PDH eine https-Adresse") {
			t.Errorf("neu=%v: ohne brauchbare Adresse Befehlsformular angeboten", newFrame)
		}
		// am Spiegel: Hinweis, keine Formulare (das Feld darf das Spiegel-Band der BaseData nicht überdecken)
		d.OnMirror = true
		out = renderFrameForTest(t, "saver_windows", d)
		if !strings.Contains(out, "Spiegelserver") || strings.Contains(out, `action="/admin/schoner-windows/`) {
			t.Errorf("neu=%v: Spiegel zeigt Formulare oder keinen Hinweis", newFrame)
		}
	}
}

// Befehle: PowerShell-Anführungszeichen, Prüfsumme groß, Aktualisieren ohne Einstellungsdialog; signierte Datei mit
// Prüfung der Signatur auf den erwarteten Unterzeichner (W3), unsignierte nur mit Prüfsumme.
func TestSaverPCCommands(t *testing.T) {
	cmd := pcInstallCommand("https://pdh.example/x'y", "abcdef", "", false)
	if !strings.Contains(cmd, "'https://pdh.example/x''y'") || !strings.Contains(cmd, "'ABCDEF'") || strings.Contains(cmd, "InstallScreenSaver") {
		t.Fatalf("Befehl: %s", cmd)
	}
	if !strings.Contains(cmd, `$z.befehl`) || !strings.Contains(cmd, "Move-Item -Force -LiteralPath $t -Destination $z") {
		t.Fatalf("Befehl legt nicht über eine Zwischendatei ab: %s", cmd)
	}
	if strings.Contains(cmd, "Get-AuthenticodeSignature") || !strings.Contains(cmd, "nicht signiert") {
		t.Fatalf("unsignierte Datei: %s", cmd)
	}
	thumb := strings.Repeat("A1", 20)
	signed := pcInstallCommand("https://pdh.example/x", "abcdef", thumb, true)
	sig := strings.Index(signed, "Get-AuthenticodeSignature -LiteralPath $t")
	move := strings.Index(signed, "Move-Item")
	hash := strings.Index(signed, "Get-FileHash")
	if sig < 0 || move < 0 || !(hash < sig && sig < move) || !strings.Contains(signed, "$s.Status -ne 'Valid'") ||
		!strings.Contains(signed, "$s.SignerCertificate.Thumbprint -ne '"+thumb+"'") || !strings.Contains(signed, "Remove-Item -LiteralPath $t; throw") {
		t.Fatalf("signierte Datei ohne Prüfung des Unterzeichners vor dem Ablegen: %s", signed)
	}
}

// K1: PowerShell beendet einfache Zeichenketten auch an typografischen Anführungszeichen – alle werden verdoppelt;
// Adressen für Befehle nur https und druckbares ASCII.
func TestPSQuoteTypographic(t *testing.T) {
	for in, want := range map[string]string{
		"a'b":   "'a''b'",
		"a’b":   "'a’’b'",
		"‘x‚":   "'‘‘x‚‚'",
		"y‛":    "'y‛‛'",
		"ä\"$x": "'ä\"$x'",
	} {
		if got := psQuote(in); got != want {
			t.Errorf("psQuote(%q) = %q, erwartet %q", in, got, want)
		}
	}
	for u, ok := range map[string]bool{
		"https://pdh.example.com":           true,
		"https://pdh.example.com:8443/pfad": true,
		"http://pdh.example.com":            false,
		"https://":                          false,
		"https://pdh.example.com/a b":       false,
		"https://pdh.example.com/’;calc":    false,
		"https://pdh.example.com/\x07":      false,
		"https://pdh.exämple.com":           false,
		"":                                  false,
	} {
		if pcCommandURLOK(u) != ok {
			t.Errorf("pcCommandURLOK(%q) = %v", u, !ok)
		}
	}
}

// W1/W3: Der Vertrauensbefehl importiert nur unter „Stammzertifizierungsstellen“ (nie TrustedPublisher) und prüft
// vorher Fingerabdruck, ausschließlich Codesignatur und „keine Zertifizierungsstelle“.
func TestPCTrustCommandChecks(t *testing.T) {
	certPEM, keyPEM, err := newCodeSignCert("PDH", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	cs, err := parseCodeSign(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	for _, machine := range []bool{false, true} {
		cmd := pcTrustCommand(cs.Cert.Raw, machine)
		store := `Cert:\CurrentUser\Root`
		if machine {
			store = `Cert:\LocalMachine\Root`
		}
		imp := strings.Index(cmd, "Import-Certificate")
		for _, want := range []string{"$c.Thumbprint -ne '" + cs.SHA1 + "'", "'" + pcCodeSignEKU + "'", "$e.Count -ne 1",
			"X509BasicConstraintsExtension", "$bc.CertificateAuthority", store} {
			i := strings.Index(cmd, want)
			if i < 0 || (want != store && i > imp) {
				t.Errorf("machine=%v: %q fehlt oder steht nach dem Import:\n%s", machine, want, cmd)
			}
		}
		if strings.Contains(cmd, "TrustedPublisher") || strings.Count(cmd, "Import-Certificate") != 1 || strings.Contains(cmd, "PRIVATE") {
			t.Errorf("machine=%v: falscher Speicher oder Schlüssel im Befehl:\n%s", machine, cmd)
		}
	}
}

// W3: verschlüsselt ist nur TLS am PDH oder ein Proxy auf diesem Rechner mit X-Forwarded-Proto: https.
func TestSaverWinSecure(t *testing.T) {
	mk := func(remote, proto string, withTLS bool) *http.Request {
		r := httptest.NewRequest("GET", "/admin/schoner-windows", nil)
		r.RemoteAddr = remote
		if proto != "" {
			r.Header.Set("X-Forwarded-Proto", proto)
		}
		if !withTLS {
			r.TLS = nil
		} else {
			r.TLS = &tls.ConnectionState{}
		}
		return r
	}
	for name, c := range map[string]struct {
		r    *http.Request
		want bool
	}{
		"tls":                     {mk("192.0.2.5:1234", "", true), true},
		"proxy lokal https":       {mk("127.0.0.1:5555", "https", false), true},
		"proxy lokal ipv6":        {mk("[::1]:5555", "https", false), true},
		"lokal http":              {mk("127.0.0.1:5555", "http", false), false},
		"lokal ohne kopf":         {mk("127.0.0.1:5555", "", false), false},
		"firmennetz http":         {mk("10.1.2.3:4444", "", false), false},
		"fremd mit kopf":          {mk("192.0.2.9:4444", "https", false), false},
		"privat gefälschter kopf": {mk("10.1.2.3:4444", "https", false), false},
	} {
		if got := saverWinSecure(c.r); got != c.want {
			t.Errorf("%s: %v, erwartet %v", name, got, c.want)
		}
	}
}

// K3: Der private Schlüssel der Code-Signatur liegt in einer Spalte, die Grafana nie lesen darf (nicht in
// app_settings, die Grafana ganz liest); die Migration nimmt sie Grafana sofort weg und räumt app_settings auf.
func TestCodeSignKeyHiddenFromGrafana(t *testing.T) {
	if !grafanadb.Sensitive("private_key_enc") || grafanadb.Sensitive("cert_pem") {
		t.Fatal("Spalte des Schlüssels nicht als geheim erkannt")
	}
	b, err := os.ReadFile("../../migrations/356_screensaver_windows.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	m := string(b)
	for _, want := range []string{"CREATE TABLE IF NOT EXISTS code_sign_keys", "private_key_enc TEXT NOT NULL",
		"REVOKE ALL ON code_sign_keys FROM pdh_grafana", "GRANT SELECT (id, cert_pem, created_at) ON code_sign_keys TO pdh_grafana",
		"DELETE FROM app_settings WHERE key IN ('pki.codesign_cert', 'pki.codesign_key')"} {
		if !strings.Contains(m, want) {
			t.Errorf("Migration 356: %q fehlt", want)
		}
	}
	src, err := os.ReadFile("screensaver_pc_program.go")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(src), "pki.codesign") || strings.Contains(string(src), "setUpdateSetting") {
		t.Error("Code-Signatur wird noch in app_settings geschrieben")
	}
}

// K2: Reste früherer Signierläufe werden beim Start entfernt, andere Ordner bleiben.
func TestRemoveStaleSignDirs(t *testing.T) {
	dir := t.TempDir()
	for _, d := range []string{pcSignDirPrefix + "123", pcSignDirPrefix + "abc", "anderes-123"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, pcSignDirPrefix+"123", "schluessel.pem"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, pcSignDirPrefix+"datei"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if n := removeStaleSignDirs(dir); n != 2 {
		t.Fatalf("entfernt: %d", n)
	}
	for name, keep := range map[string]bool{pcSignDirPrefix + "123": false, pcSignDirPrefix + "abc": false, "anderes-123": true, pcSignDirPrefix + "datei": true} {
		if _, err := os.Stat(filepath.Join(dir, name)); (err == nil) != keep {
			t.Errorf("%s: noch da = %v, erwartet %v", name, err == nil, keep)
		}
	}
}

// W2: Signiert und ausgeliefert wird nur der Bau, den das Update festgehalten hat – Datei am festgehaltenen Pfad mit
// genau dem festgehaltenen SHA-256, Angaben nur für root beschreibbar. Sonst kein Bau und nichts zu signieren.
func TestSaverBuildRecord(t *testing.T) {
	dir := t.TempDir()
	scr := filepath.Join(dir, "bin", schoner.FileName)
	if err := os.MkdirAll(filepath.Dir(scr), 0o755); err != nil {
		t.Fatal(err)
	}
	data := append([]byte("MZ"), strings.Repeat("x", 500)...)
	if err := os.WriteFile(scr, data, 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	sha := hex.EncodeToString(sum[:])
	recPath := filepath.Join(dir, "rec.txt")
	oldPath, oldTrust := saverBuildRecordPath, saverRecordTrusted
	t.Cleanup(func() { saverBuildRecordPath, saverRecordTrusted = oldPath, oldTrust })
	saverBuildRecordPath = recPath
	trusted := true
	saverRecordTrusted = func(p string) error {
		if p != recPath {
			t.Errorf("geprüft: %s", p)
		}
		if !trusted {
			return errors.New("gehört nicht root")
		}
		return nil
	}
	write := func(s string) {
		if err := os.WriteFile(recPath, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// fehlt
	if _, err := saverPCBuildInfo(); !errors.Is(err, errPCNoRecord) {
		t.Fatalf("ohne Eintrag: %v", err)
	}
	write("sha256=" + sha + "\ncommit=abc1234\ndatei=" + scr + "\n")
	b, err := saverPCBuildInfo()
	if err != nil || b.SHA256 != sha || b.Commit != "abc1234" || b.Path != scr || b.Size != int64(len(data)) {
		t.Fatalf("gültiger Eintrag: %+v %v", b, err)
	}
	if _, got, err := readSaverBuild(); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("lesen: %v", err)
	}
	// nicht geschützt
	trusted = false
	if _, err := saverPCBuildInfo(); !errors.Is(err, errPCRecordUntrusted) {
		t.Fatalf("ungeschützt: %v", err)
	}
	trusted = true
	// Datei ausgetauscht (anderer Inhalt) → abgelehnt
	if err := os.WriteFile(scr, append(data, 'y'), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := saverPCBuildInfo(); !errors.Is(err, errPCBuildMismatch) {
		t.Fatalf("ausgetauscht: %v", err)
	}
	if _, _, ok := saverPCBuild(); ok {
		t.Fatal("ausgetauschter Bau gilt als Bau")
	}
	if err := os.WriteFile(scr, data, 0o644); err != nil {
		t.Fatal(err)
	}
	// unvollständige oder fremde Angaben
	for _, bad := range []string{
		"sha256=" + sha + "\ndatei=" + scr + "\n",
		"sha256=XYZ\ncommit=abc\ndatei=" + scr + "\n",
		"sha256=" + sha + "\ncommit=abc\ndatei=bin/" + schoner.FileName + "\n",
		"sha256=" + sha + "\ncommit=abc\ndatei=" + filepath.Join(dir, "bin", "andere.exe") + "\n",
		"sha256=" + sha + "\ncommit=abc\ndatei=" + dir + string(filepath.Separator) + "bin" + string(filepath.Separator) + ".." +
			string(filepath.Separator) + "bin" + string(filepath.Separator) + schoner.FileName + "\n",
		"sha256=" + sha + "\ncommit=a b\ndatei=" + scr + "\n",
	} {
		write(bad)
		if _, err := saverPCBuildInfo(); !errors.Is(err, errPCRecordUntrusted) {
			t.Errorf("Eintrag %q angenommen: %v", bad, err)
		}
	}
}

// Das Code-Signatur-Zertifikat taugt nur zum Signieren: keine CA, nur Codesignatur, ohne Sperrliste und OCSP.
func TestCodeSignCertShape(t *testing.T) {
	certPEM, keyPEM, err := newCodeSignCert("PDH", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	cs, err := parseCodeSign(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	c := cs.Cert
	if c.IsCA || c.BasicConstraintsValid || len(c.ExtKeyUsage) != 1 || c.ExtKeyUsage[0] != 3 /* x509.ExtKeyUsageCodeSigning */ ||
		len(c.CRLDistributionPoints) != 0 || len(c.OCSPServer) != 0 || c.NotAfter.Before(time.Now().AddDate(9, 11, 0)) {
		t.Fatalf("Zertifikat: CA=%v BC=%v EKU=%v CRL=%v", c.IsCA, c.BasicConstraintsValid, c.ExtKeyUsage, c.CRLDistributionPoints)
	}
	if len(cs.SHA256) != 64 || len(cs.SHA1) != 40 {
		t.Fatalf("Fingerabdrücke %q %q", cs.SHA256, cs.SHA1)
	}
}

// Karte „Code-Signatur“ auf der Zertifikatsseite: ohne Zertifikat „erstellen“, mit Zertifikat Fingerabdrücke und
// „erneuern“ mit Rückfrage, fehlendes Werkzeug mit Befehl, am Spiegel kein Formular, nie ein Schlüssel.
func TestPKICodeSignCardRenders(t *testing.T) {
	tmpl := loadTestTemplates(t)
	out := renderPage(t, tmpl, "pki", PKIPageData{CAName: "CA", CodeSignToolInstall: "sudo apt-get install -y osslsigncode"})
	for _, want := range []string{`id="code-signatur"`, "Zertifikat erstellen", `action="/core/settings/pki/codesign"`, "apt-get install -y osslsigncode"} {
		if !strings.Contains(out, want) {
			t.Errorf("ohne Zertifikat: %q fehlt", want)
		}
	}
	if strings.Contains(out, "zertifikat.cer") || strings.Contains(out, `name="confirm"`) {
		t.Error("ohne Zertifikat: Download oder Bestätigung angeboten")
	}
	d := PKIPageData{CAName: "CA", CodeSign: true, CodeSignName: "PDH Code-Signatur", CodeSignValid: "01.01.2036",
		CodeSignSHA1: strings.Repeat("AB", 20), CodeSignSHA256: strings.Repeat("cd", 32), CodeSignTool: true}
	out = renderPage(t, tmpl, "pki", d)
	for _, want := range []string{"Zertifikat erneuern", `name="confirm" value="1"`, "data-pdh-confirm=", "zertifikat.cer", strings.Repeat("AB", 20), strings.Repeat("cd", 32)} {
		if !strings.Contains(out, want) {
			t.Errorf("mit Zertifikat: %q fehlt", want)
		}
	}
	if strings.Contains(out, "osslsigncode. ") || strings.Contains(out, "PRIVATE KEY") {
		t.Error("mit Zertifikat und Werkzeug: Hinweis auf fehlendes Werkzeug oder Schlüssel")
	}
	d.CodeSignMirror = true
	if out = renderPage(t, tmpl, "pki", d); strings.Contains(out, `action="/core/settings/pki/codesign"`) {
		t.Error("am Spiegel: Formular angeboten")
	}
}
