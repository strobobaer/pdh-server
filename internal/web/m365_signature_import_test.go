package web

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/unicode"
)

func TestCleanSignatureHTML(t *testing.T) {
	src := `<html><head><style><!-- p.MsoNormal, li.MsoNormal {margin:0cm; font-size:11.0pt; font-family:"Calibri",sans-serif; mso-x:1} .bad{background:url(http://x/y)} @font-face{font-family:X;src:url(a)} --></style></head>
<body onload="x()"><!--[if gte mso 9]><xml>geheim</xml><![endif]-->
<p class=MsoNormal style="color:red;position:fixed;background-image:url('http://evil/')">Gruß <b onclick="a()">{Name}</b><o:p></o:p></p>
<script>alert(1)</script><iframe src="https://evil"></iframe><form action="https://evil"><input name=x>Text</form>
<a href="java&#10;script:alert(1)">weg</a> <a href="mailto:%%Email%%">%%Email%%</a> <a name="_MailAutoSig">Anker</a>
<img src="Standard-Dateien/image001.png"><img src="cid:abc"><img src="http://bilder.example/logo.png" width=100 onerror="x()"><img src="data:image/svg+xml;base64,AAAA"><img src="data:image/png;base64,AAAA">
<svg><script>1</script></svg><math><mtext><style><img src=x onerror=alert(1)></style></mtext></math></body></html>`
	out, notes, err := cleanSignatureHTML(src)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"script", "onclick", "onerror", "onload", "iframe", "form", "input", "url(", "position", "mso", "geheim", "evil", "svg", "cid:", "image001", "class", "o:p"} {
		if strings.Contains(strings.ToLower(out), bad) {
			t.Errorf("%q steht noch da: %s", bad, out)
		}
	}
	for _, want := range []string{`style="margin:0cm;font-size:11.0pt;font-family:&#39;Calibri&#39;,sans-serif;color:red"`, "<b>{Name}</b>", `href="mailto:%%Email%%"`, "weg", "Anker", "Text",
		`<img src="http://bilder.example/logo.png" width="100">`, `data:image/png;base64,AAAA`} {
		if !strings.Contains(out, want) {
			t.Errorf("%q fehlt: %s", want, out)
		}
	}
	all := strings.Join(notes, "\n")
	for _, want := range []string{"Skripte", "3 Bild", "bilder.example", "http)", "unzulässiger Adresse"} {
		if !strings.Contains(all, want) {
			t.Errorf("Hinweis %q fehlt: %s", want, all)
		}
	}
	// noch einmal säubern ändert nichts, auch nicht mit Zeilenenden aus dem Formular
	again, _, err := cleanSignatureHTML(strings.ReplaceAll(out, "\n", "\r\n"))
	if err != nil || again != out {
		t.Errorf("nicht stabil (%v):\n%s\n%s", err, out, again)
	}
	if _, _, err := cleanSignatureHTML(strings.Repeat("x", sigImportMaxRaw+1)); err == nil {
		t.Error("zu große Eingabe angenommen")
	}
	if _, _, err := cleanSignatureHTML(strings.Repeat("x", sigImportMaxClean+1)); err == nil {
		t.Error("zu großes Ergebnis angenommen")
	}
	if _, _, err := cleanSignatureHTML("<script>1</script>"); err == nil {
		t.Error("leeres Ergebnis angenommen")
	}
}

// Kleine Eingaben dürfen weder ein Vielfaches an Speicher noch an Ausgabe erzeugen.
func TestCleanSignatureHTMLBounded(t *testing.T) {
	var nested, css strings.Builder
	for i := range 20000 {
		fmt.Fprintf(&nested, "<b title=%d><p>", i)
		fmt.Fprintf(&css, ".k%d{color:red;padding:%s}\n", i, strings.Repeat("1px ", 20))
	}
	wide := "<style>.k{padding:" + strings.Repeat("1px ", 900) + "}</style>" + strings.Repeat(`<p class="k">x</p>`, 30000)
	for name, c := range map[string]struct {
		src string
		ok  bool
	}{
		"Formatierung und Absätze": {nested.String(), false},
		"tief":                     {strings.Repeat("<div>", 150000), false},
		"CSS-Regeln":               {"<style>" + css.String()[:900<<10] + "</style><p class=k1>x</p>", true},
		"CSS vervielfacht":         {wide, false},
		"Zeichen":                  {strings.Repeat("<", sigImportMaxRaw), false},
		"Attribute":                {"<p " + strings.Repeat("a=1 ", 200000) + ">x</p>", true},
		"Endmarken":                {"<p>x" + strings.Repeat("</b>", 200000), true},
	} {
		var m0, m1 runtime.MemStats
		runtime.ReadMemStats(&m0)
		start := time.Now()
		out, _, err := cleanSignatureHTML(c.src)
		runtime.ReadMemStats(&m1)
		if (err == nil) != c.ok || len(out) > sigImportMaxClean {
			t.Errorf("%s: %v, %d Byte", name, err, len(out))
		}
		if mb := (m1.TotalAlloc - m0.TotalAlloc) >> 20; mb > 64 || time.Since(start) > 10*time.Second {
			t.Errorf("%s: %d MB in %s", name, mb, time.Since(start))
		}
	}
}

// Fehlende Endmarken und Tabellen behalten ihren Aufbau.
func TestCleanSignatureHTMLStructure(t *testing.T) {
	for in, want := range map[string]string{
		"<ul><li>a<li>b</ul>c":      "<ul><li>a</li><li>b</li></ul>c",
		"<p>a<p>b":                  "<p>a</p><p>b</p>",
		"<p>a<br>b<br/>c</p></div>": "<p>a<br>b<br>c</p>",
		"<table><tr><td>a<td>b<tr><td><table><tr><td>i</table></table>": "<table><tr><td>a</td><td>b</td></tr><tr><td><table><tr><td>i</td></tr></table></td></tr></table>",
		"<div><table><tr><td>x</div>y</td></tr></table></div>":          "<div><table><tr><td>xy</td></tr></table></div>",
		"<b><i>a</b>b": "<b><i>a</i></b>b",
	} {
		if out, _, err := cleanSignatureHTML(in); err != nil || out != want {
			t.Errorf("%s\n= %s (%v)\nerwartet %s", in, out, err, want)
		}
	}
}

func TestSignatureFromCodeTwo(t *testing.T) {
	out, left := signatureFromCodeTwo(`<style>p{margin:0}</style>{First name} {Last name} {Title} {E-mail} {Phone as link} {RT}{Mobile}{/RT} {Vorname} {Name}`)
	if out != `<style>p{margin:0}</style>{Vorname} {Nachname} {Position} {E-Mail} {Phone as link} {RT}{Mobil}{/RT} {Vorname} {Name}` ||
		strings.Join(left, "|") != "{/RT}|{Phone as link}|{RT}" {
		t.Errorf("= %s %v", out, left)
	}
}

func TestSignatureStyleValues(t *testing.T) {
	for in, want := range map[string]string{
		`COLOR: #fff ; width:10px`: "color:#fff;width:10px", `color:expression(1)`: "", `background:url(x)`: "", `color:\75 rl`: "",
		`font-family:"A;B",x`: "font-family:'A;B',x", `color:red"`: "", `display:none`: "", `background:#eee`: "background:#eee",
	} {
		if got := cleanSignatureStyle(in); got != want {
			t.Errorf("%q = %q, erwartet %q", in, got, want)
		}
	}
}

func TestDecodeSignatureFile(t *testing.T) {
	const s = `<html><head><meta http-equiv=Content-Type content="text/html; charset=windows-1252"></head><body>Grüße – Köln</body></html>`
	w, _ := charmap.Windows1252.NewEncoder().String(s)
	u, _ := unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewEncoder().String(s)
	for name, raw := range map[string]string{"windows-1252": w, "utf-16": u, "utf-8": s, "utf-8 mit BOM": "\uFEFF" + s, "spät": strings.Repeat(" ", 2000) + s} {
		if got, err := decodeSignatureFile([]byte(raw)); err != nil || strings.TrimSpace(got) != s {
			t.Errorf("%s: %v %q", name, err, got)
		}
	}
	if _, err := decodeSignatureFile([]byte("PK\x00\x01")); err == nil {
		t.Error("Binärdatei angenommen")
	}
}

func TestSignatureFromExchange(t *testing.T) {
	out, unknown := signatureFromExchange(`%%DisplayName%% %%Phone%% %%phonenumber%% %%MobilePhone%% %%MobileNumber%% %%Email%% %%WindowsEmailAddress%% %%City%% 100%% sicher`)
	if out != `{Name} {Telefon} {Telefon} {Mobil} {Mobil} {E-Mail} {E-Mail} %%City%% 100%% sicher` || len(unknown) != 1 || unknown[0] != "%%City%%" {
		t.Errorf("= %q %v", out, unknown)
	}
}

func TestDepartmentFromRule(t *testing.T) {
	for _, c := range []struct {
		p, w      []string
		dept      string
		exact, ok bool
	}{
		{[]string{`Department:^Vertrieb$`}, nil, "Vertrieb", true, true},
		{[]string{`Department:^Vertrieb\ &\ Service\ \(Süd\)$`}, nil, "Vertrieb & Service (Süd)", true, true}, // [regex]::Escape
		{[]string{`Department:^` + regexp.QuoteMeta("A+B (1)") + `$`}, nil, "A+B (1)", true, true},
		{[]string{`Department:Vertrieb`}, nil, "", false, false},
		{[]string{`Department:^Ver.*$`}, nil, "", false, false},
		{[]string{`Department:^A\d$`}, nil, "", false, false},
		{[]string{`Department:^A$,^B$`}, nil, "", false, false},
		{[]string{`City:^A$`}, nil, "", false, false},
		{[]string{`Department:^A$`, `Department:^B$`}, nil, "", false, false},
		{nil, []string{`Department:Einkauf`}, "Einkauf", false, true},
		{nil, []string{`Department:Einkauf,Lager`}, "", false, false},
		{[]string{`Department:^$`}, nil, "", false, false},
		{nil, nil, "", false, false},
	} {
		if d, e, ok := departmentFromRule(c.p, c.w); d != c.dept || e != c.exact || ok != c.ok {
			t.Errorf("%v %v = %q %v %v", c.p, c.w, d, e, ok)
		}
	}
}

func TestSignatureFromRule(t *testing.T) {
	b64 := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	fixed := companyFixedPlaceholders(companyProfile{})
	have := []mailSignatureRow{{ID: "1", Name: "Standard", HTML: "<p>{Name}</p>"}}
	own := sigRuleJSON{Name: "PDH-Signatur: Standard", State: "Enabled", Mode: "Enforce", HTML: b64(signatureRuleHTML("<p>{Name}</p>", fixed)),
		Conditions: map[string]psStrings{"FromScope": {"InOrganization"}, "ExceptIfSubjectOrBodyContainsWords": {"pdhsig"}}}
	if it := signatureFromRule(own, have, fixed); !it.Own || len(it.Notes) != 1 || it.HTML != "<p>{Name}</p>" {
		t.Errorf("eigene Regel: %+v", it)
	}
	// gleicher Name, anderer Inhalt: wählbar, mit Hinweis
	diff := []mailSignatureRow{{ID: "1", Name: "Standard", HTML: "<p>anders</p>"}}
	if it := signatureFromRule(own, diff, fixed); it.Own || !strings.Contains(strings.Join(it.Notes, " "), "weicht aber vom Stand im PDH ab") {
		t.Errorf("eigene Regel mit anderem Inhalt: %+v", it)
	}
	// schon Übernommenes zählt nicht als eigene Gestaltung, auch bei gleichem Inhalt
	if it := signatureFromRule(own, []mailSignatureRow{{ID: "1", Name: "Standard", HTML: "<p>{Name}</p>", Origin: "exchange"}}, fixed); it.Own {
		t.Errorf("übernommene Regel: %+v", it)
	}
	if it := signatureFromRule(own, nil, fixed); it.Own || it.HTML != "<p>{Name}</p>" || it.Name != "Standard" || len(it.Notes) != 1 {
		t.Errorf("eigene Regel, hier unbekannt: %+v", it)
	}
	other := sigRuleJSON{Name: "Signatur Vertrieb", State: "Disabled", Mode: "Audit", Location: "Prepend", HTML: b64("<p>%%DisplayName%% %%City%% {Foo}</p>"),
		Conditions: map[string]psStrings{"SenderADAttributeMatchesPatterns": {"Department:^Vertrieb$"}, "SentToScope": {"NotInOrganization"}, "ExceptIfFrom": {"chef@firma.example"}}}
	it := signatureFromRule(other, have, fixed)
	all := strings.Join(it.Notes, "\n")
	if it.Own || it.Dept != "Vertrieb" || it.HTML != "<p>{Name} %%City%% {Foo}</p>" {
		t.Errorf("fremde Regel: %+v", it)
	}
	for _, want := range []string{"ausgeschaltet", "Testmodus", "über die Mail", "%%City%%", "{Foo}", "ExceptIfFrom = chef@firma.example; SentToScope = NotInOrganization"} {
		if !strings.Contains(all, want) {
			t.Errorf("Hinweis %q fehlt: %s", want, all)
		}
	}
	if it := signatureFromRule(sigRuleJSON{Name: "x", HTML: "%"}, nil, fixed); it.Err == "" {
		t.Error("kaputter Inhalt angenommen")
	}
}

func TestReadSignatureRules(t *testing.T) {
	f, err := readSignatureRules([]byte("\uFEFF" + `{"format":"pdh-signaturen-exchange","rules":[{"name":"A","html":"","conditions":{"From":"x","SentTo":["a","b"],"FromScope":null}}]}`))
	if err != nil || len(f.Rules[0].Conditions["From"]) != 1 || len(f.Rules[0].Conditions["SentTo"]) != 2 {
		t.Errorf("%v %+v", err, f)
	}
	for _, bad := range []string{``, `{}`, `[]`, `{"format":"pdh-signaturen-exchange","rules":[]}`, `{"format":"anders","rules":[{"name":"A"}]}`,
		`{"format":"pdh-signaturen-exchange","rules":[` + strings.Repeat(`{},`, sigImportMaxItems) + `{}]}`} {
		if _, err := readSignatureRules([]byte(bad)); err == nil {
			t.Errorf("angenommen: %.60s", bad)
		}
	}
}

// Das Skript darf in Exchange nichts ändern.
func TestSignatureReadScriptOnlyReads(t *testing.T) {
	s := signatureReadScript()
	for _, m := range regexp.MustCompile(`\b([A-Z][a-z]+)-([A-Z][A-Za-z]+)\b`).FindAllString(regexp.MustCompile(`(?m)^#.*$`).ReplaceAllString(s, ""), -1) {
		switch m {
		case "Get-TransportRule", "Get-Command", "Get-Location", "Get-Date", "Connect-ExchangeOnline", "Where-Object", "ForEach-Object", "New-Object", "Join-Path", "Test-Path", "ConvertTo-Json", "Write-Host":
		default:
			t.Errorf("unerwarteter Befehl %s", m)
		}
	}
	if strings.Contains(strings.ReplaceAll(s, "\r\n", ""), "\n") {
		t.Error("Skript braucht durchgehend CRLF")
	}
}

// Rundlauf mit nachgestelltem Get-TransportRule in echter PowerShell; ohne PowerShell übersprungen.
func TestSignatureReadScriptRuns(t *testing.T) {
	fixed := companyFixedPlaceholders(companyProfile{})
	sig := mailSignatureRow{Name: "Vertrieb", Department: "Vertrieb & Süd", HTML: "<p>Grüße {Name}</p>", Active: true}
	if !strings.Contains(signatureRulesScript([]mailSignatureRow{sig}, fixed, time.Now()), "PDH-Signatur: Vertrieb") {
		t.Fatal("Ausgangsregel fehlt")
	}
	ran := false
	for _, shell := range []string{"powershell.exe", "pwsh"} {
		exe, err := exec.LookPath(shell)
		if err != nil {
			continue
		}
		dir := t.TempDir()
		script := filepath.Join(dir, "lesen.ps1")
		stub := "function Get-TransportRule { param($ResultSize)\r\n" +
			"  [pscustomobject]@{ Name='PDH-Signatur: Vertrieb'; State='Enabled'; Mode='Enforce'; Description='Text'; ApplyHtmlDisclaimerLocation='Append'; FromScope='InOrganization';\r\n" +
			"    ApplyHtmlDisclaimerText=[Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('" + base64.StdEncoding.EncodeToString([]byte(signatureRuleHTML(sig.HTML, fixed))) + "'));\r\n" +
			"    SenderADAttributeMatchesPatterns=@('Department:^' + [regex]::Escape('Vertrieb & Süd') + '$'); SentTo=@('a@x.example','b@x.example'); ExceptIfSubjectOrBodyContainsWords=@('pdhsig') }\r\n" +
			"  [pscustomobject]@{ Name='ohne Signatur'; ApplyHtmlDisclaimerText=$null } }\r\n"
		if err := os.WriteFile(script, append([]byte{0xEF, 0xBB, 0xBF}, stub+signatureReadScript()...), 0o600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(exe, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", script)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", shell, err, out)
		}
		files, _ := filepath.Glob(filepath.Join(dir, sigImportFormat+"-*.json"))
		if len(files) != 1 {
			t.Fatalf("%s: %v", shell, files)
		}
		raw, err := os.ReadFile(files[0])
		if err != nil || !json.Valid(raw) {
			t.Fatalf("%s: %v", shell, err)
		}
		f, err := readSignatureRules(raw)
		if err != nil || len(f.Rules) != 1 {
			t.Fatalf("%s: %v %s", shell, err, raw)
		}
		it := signatureFromRule(f.Rules[0], nil, fixed)
		if it.HTML != sig.HTML || it.Dept != sig.Department || !strings.Contains(strings.Join(it.Notes, " "), "SentTo = a@x.example, b@x.example") {
			t.Errorf("%s: %+v", shell, it)
		}
		ran = true
	}
	if !ran {
		t.Skip("keine PowerShell")
	}
}

func TestM365ImportRenders(t *testing.T) {
	tmpl := loadTestTemplates(t)
	d := M365PageData{Tab: "signatures", CanManage: true, FromM365: true, Departments: []string{"Lager"}, Signatures: []mailSignatureRow{{ID: "s1", Name: "A", Origin: "exchange", OriginName: "Regel A", Imported: "02.01.2027 10:00", Locked: true}}}
	d.NewFrame = true
	out := renderPage(t, tmpl, "m365", d)
	for _, want := range []string{"/m365/signatures/import-script", `name="m365" value="1" checked`, "Stand aus Microsoft 365 vom 02.01.2027", "Ansehen", "/m365/signatures/push"} {
		if !strings.Contains(out, want) {
			t.Errorf("%q fehlt", want)
		}
	}
	if strings.Contains(out, `href="/m365/signatures/script"`) {
		t.Error("das Exchange-Skript wird trotz Microsoft 365 angeboten")
	}
	d.Import = &sigImportView{Title: "T", Items: []sigImportItem{
		{Name: "N", OriginName: "R1", Origin: "exchange", HTML: `<p>x</p></textarea><script>1</script>`, Dept: "Vertrieb", Preview: sigSafeFrame(`"><script>2</script>`, nil)},
		{Name: "O", OriginName: "R2", Own: true}, {Name: "E", OriginName: "R3", Err: "kaputt"}}}
	out = renderPage(t, tmpl, "m365", d)
	if strings.Count(out, `name="pick"`) != 1 || strings.Contains(out, "<script>1") || strings.Contains(out, "<script>2") || !strings.Contains(out, "Vertrieb (im PDH nicht vorhanden)") {
		t.Error("Vorschau: Auswahl oder Maskierung stimmt nicht")
	}
	d.Import, d.Edit = nil, &d.Signatures[0]
	if out = renderPage(t, tmpl, "m365", d); strings.Contains(out, "m3-sig-form") || !strings.Contains(out, "Nur lesbar") {
		t.Error("übernommene Signatur ist bearbeitbar")
	}
	// Schalter aus: wie bisher
	d.FromM365, d.Edit = false, nil
	if out = renderPage(t, tmpl, "m365", d); !strings.Contains(out, `href="/m365/signatures/script"`) || strings.Contains(out, "/m365/signatures/import-script") {
		t.Error("ausgeschaltet muss alles wie bisher sein")
	}
}
