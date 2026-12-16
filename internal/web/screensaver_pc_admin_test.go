package web

import (
	"strings"
	"testing"
	"time"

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
			`Cert:\CurrentUser\Root`, `Cert:\LocalMachine\TrustedPublisher`, "Vertrauenswürdige Herausgeber", certSHA1(cs.Raw),
			`action="/admin/schoner-windows/code"`, `action="/admin/schoner-windows/befehl"`, `action="/admin/schoner-windows/signieren"`} {
			if !strings.Contains(out, want) {
				t.Errorf("neu=%v: %q fehlt", newFrame, want)
			}
		}
		for _, bad := range []string{"PRIVATE KEY", "sw-newcode", `id="sw-cmd"`} {
			if strings.Contains(out, bad) {
				t.Errorf("neu=%v: %q darf nicht stehen", newFrame, bad)
			}
		}
		// frisch erzeugt: Code und Befehl erscheinen
		d.NewCode, d.NewCodeProfile, d.NewCodeUses, d.NewCodeUntil = "ABCD-EFGH-JKLM", "Halle 1", 10, "16.12.2026 18:00"
		d.Command, d.CommandUntil, d.CommandFirst = pcInstallCommand("https://pdh.example/schoner/pc/datei/X", d.Program.SHA256, true), "12:15", true
		out = renderFrameForTest(t, "saver_windows", d)
		for _, want := range []string{"ABCD-EFGH-JKLM", "Get-FileHash", "InstallScreenSaver", "12:15"} {
			if !strings.Contains(out, want) {
				t.Errorf("neu=%v: %q fehlt nach dem Erzeugen", newFrame, want)
			}
		}
		// am Spiegel: Hinweis, keine Formulare (das Feld darf das Spiegel-Band der BaseData nicht überdecken)
		d.NewCode, d.Command, d.OnMirror = "", "", true
		out = renderFrameForTest(t, "saver_windows", d)
		if !strings.Contains(out, "Spiegelserver") || strings.Contains(out, `action="/admin/schoner-windows/`) {
			t.Errorf("neu=%v: Spiegel zeigt Formulare oder keinen Hinweis", newFrame)
		}
	}
}

// Befehle: PowerShell-Anführungszeichen, Prüfsumme groß, Aktualisieren ohne Einstellungsdialog.
func TestSaverPCCommands(t *testing.T) {
	cmd := pcInstallCommand("https://pdh.example/x'y", "abcdef", false)
	if !strings.Contains(cmd, "'https://pdh.example/x''y'") || !strings.Contains(cmd, "'ABCDEF'") || strings.Contains(cmd, "InstallScreenSaver") {
		t.Fatalf("Befehl: %s", cmd)
	}
	if !strings.Contains(cmd, `$z.befehl`) || !strings.Contains(cmd, "Move-Item -Force -LiteralPath $t -Destination $z") {
		t.Fatalf("Befehl legt nicht über eine Zwischendatei ab: %s", cmd)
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
	for _, want := range []string{"Zertifikat erneuern", `name="confirm" value="1"`, "data-ask=", "zertifikat.cer", strings.Repeat("AB", 20), strings.Repeat("cd", 32)} {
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
