package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Entscheidung 2: Das Programm schreibt keine Windows-Einstellungen – weder SCRNSAVE.EXE noch Wartezeit noch
// „Anmeldeseite bei Reaktivierung“. Diese Quelltextsuche (alle Dateien des Programms ohne Tests, für jedes
// Betriebssystem) verbietet die Wege dorthin; Kommentare zählen nicht.

// forbiddenNames: Bezeichner (auch als Teil eines Selektors wie registry.CreateKey) und Teile von Zeichenfolgen
// (z. B. NewProc("SystemParametersInfoW")), die nie vorkommen dürfen.
var forbiddenNames = []string{
	"SystemParametersInfo", "SPI_SET",
	"SetStringValue", "SetDWordValue", "SetQWordValue", "SetExpandStringValue", "SetMultiStringValue", "SetBinaryValue",
	"CreateKey", "DeleteValue", "DeleteKey",
	"RegSetValue", "RegSetKeyValue", "RegCreateKey", "RegDeleteKey", "RegDeleteValue", "RegDeleteTree", "RegCopyTree",
	"RegRestoreKey", "RegLoadKey", "RegReplaceKey", "SHSetValue", "SHRegSetUSValue", "SHDeleteKey", "SHDeleteValue",
	"desk.cpl", "InstallScreenSaver",
	// M8: keine anderen Programme starten (reg.exe, powercfg, rundll32 …)
	"CreateProcess", "StartProcess", "ForkExec", "WinExec", "ShellExecuteEx",
	// Aufgabe 14 (Selbst-Update): WinVerifyTrust und crypt32 nur prüfend – keine Zertifikate oder
	// Zertifikatsspeicher anlegen/ändern, nichts signieren, keine Vertrauensrichtlinie ändern, kein Tausch über einen
	// Neustart (schreibt PendingFileRenameOperations in die Registrierung), keine Aufgabenplanung.
	"CertOpenStore", "CertOpenSystemStore", "CertAddCertificate", "CertAddEncoded", "CertAddSerialized",
	"CertAddStoreToCollection", "CertDeleteCertificate", "CertSetCertificateContextProperty", "CertSaveStore",
	"CertControlStore", "PFXImportCertStore", "CryptUIWizImport", "SignerSign", "CryptSIPPutSignedDataMsg",
	"CryptSIPRemoveSignedDataMsg", "WintrustAddActionID", "WintrustRemoveActionID", "WintrustSetRegPolicyFlags",
	"WintrustAddDefaultForUsage", "WintrustSetDefaultIncludePEPageHashes", "DELAY_UNTIL_REBOOT",
	"Schedule.Service", "ITaskService",
}

// forbiddenAccess: Zugriffsrechte, die nie an registry.OpenKey gehen (nur registry.QUERY_VALUE ist erlaubt); in
// x/sys/windows dieselben mit KEY_ davor.
var forbiddenAccess = []string{"SET_VALUE", "ALL_ACCESS", "WRITE", "CREATE_SUB_KEY", "CREATE_LINK"}

// forbiddenImports: Pakete, mit denen sich Programme starten ließen.
var forbiddenImports = []string{"os/exec", "golang.org/x/sys/execabs"}

// onlyIn: Zeichenfolgen bzw. Bezeichner (Kleinschreibung), die nur in einer bestimmten Funktion ohne Empfänger stehen
// dürfen: das Lesen der Bildschirmschoner-Auswahl und das Öffnen der festen Seite von Microsoft, wenn WebView2 fehlt.
var onlyIn = map[string]string{"control panel": "readSaverSetup", "shellexecute": "noWebViewBox"}

// readKeyAccess: die einzigen Zugriffsrechte für windows.RegOpenKeyEx/RegOpenCurrentUser (nur lesen).
var readKeyAccess = map[string]bool{"KEY_READ": true, "KEY_QUERY_VALUE": true, "KEY_ENUMERATE_SUB_KEYS": true,
	"KEY_NOTIFY": true, "KEY_WOW64_64KEY": true, "KEY_WOW64_32KEY": true}

// readOnlyKeyAccess: Ausdruck aus nur lesenden windows.KEY_…-Rechten (auch mit |); Zahlen und Variablen nie.
func readOnlyKeyAccess(e ast.Expr) bool {
	switch x := e.(type) {
	case *ast.ParenExpr:
		return readOnlyKeyAccess(x.X)
	case *ast.BinaryExpr:
		return x.Op == token.OR && readOnlyKeyAccess(x.X) && readOnlyKeyAccess(x.Y)
	case *ast.SelectorExpr:
		pkg, ok := x.X.(*ast.Ident)
		return ok && pkg.Name == "windows" && readKeyAccess[x.Sel.Name]
	}
	return false
}

// checkNoWinSettings prüft eine Quelldatei und liefert die Funde.
func checkNoWinSettings(fset *token.FileSet, f *ast.File) []string {
	var out []string
	report := func(n ast.Node, format string, args ...any) {
		out = append(out, fmt.Sprintf("%s: %s", fset.Position(n.Pos()), fmt.Sprintf(format, args...)))
	}
	hit := func(s string) string {
		for _, bad := range forbiddenNames {
			if strings.Contains(strings.ToLower(s), strings.ToLower(bad)) {
				return bad
			}
		}
		return ""
	}
	// funcOf: die umschließende Funktion (Name) je Knoten, für die Ausnahme readSaverSetup
	var stack []ast.Node
	inFunc := func(name string) bool {
		for _, n := range stack {
			if fd, ok := n.(*ast.FuncDecl); ok && fd.Name.Name == name && fd.Recv == nil {
				return true
			}
		}
		return false
	}
	ast.Inspect(f, func(n ast.Node) bool {
		if n == nil {
			stack = stack[:len(stack)-1]
			return false
		}
		stack = append(stack, n)
		restricted := func(node ast.Node, s string) {
			for word, fn := range onlyIn {
				if strings.Contains(strings.ToLower(s), word) && !inFunc(fn) {
					report(node, "%s außerhalb von %s", word, fn)
				}
			}
		}
		switch x := n.(type) {
		case *ast.ImportSpec:
			if p, err := strconv.Unquote(x.Path.Value); err == nil {
				for _, bad := range forbiddenImports {
					if p == bad {
						report(x, "Paket %s (startet Programme)", p)
					}
				}
			}
		case *ast.Ident:
			if bad := hit(x.Name); bad != "" {
				report(x, "%s", bad)
			}
			restricted(x, x.Name)
		case *ast.BasicLit:
			if x.Kind != token.STRING {
				break
			}
			s, err := strconv.Unquote(x.Value)
			if err != nil {
				s = x.Value
			}
			if bad := hit(s); bad != "" {
				report(x, "Zeichenfolge mit %s", bad)
			}
			restricted(x, s)
			if strings.Contains(strings.ToLower(s), "regopen") {
				report(x, "Registrierung nur über registry bzw. windows.RegOpen… mit Leserecht, nicht über NewProc")
			}
		case *ast.CallExpr:
			sel, ok := x.Fun.(*ast.SelectorExpr)
			if !ok {
				break
			}
			pkg, ok := sel.X.(*ast.Ident)
			if !ok {
				break
			}
			switch {
			case pkg.Name == "registry" && sel.Sel.Name == "OpenKey":
				if len(x.Args) != 3 || !isRegistryConst(x.Args[2], "QUERY_VALUE") {
					report(x, "registry.OpenKey nur mit registry.QUERY_VALUE")
				}
			case pkg.Name == "registry" && sel.Sel.Name == "OpenRemoteKey":
				report(x, "registry.OpenRemoteKey")
			case sel.Sel.Name == "RegOpenKeyEx":
				if len(x.Args) != 5 || !readOnlyKeyAccess(x.Args[3]) {
					report(x, "RegOpenKeyEx nur mit lesenden windows.KEY_…-Rechten")
				}
			case sel.Sel.Name == "RegOpenCurrentUser":
				if len(x.Args) != 2 || !readOnlyKeyAccess(x.Args[0]) {
					report(x, "RegOpenCurrentUser nur mit lesenden windows.KEY_…-Rechten")
				}
			case strings.HasPrefix(sel.Sel.Name, "RegOpen"):
				report(x, "%s.%s (Zugriffsrecht nicht prüfbar)", pkg.Name, sel.Sel.Name)
			}
		case *ast.SelectorExpr:
			if pkg, ok := x.X.(*ast.Ident); ok && (pkg.Name == "registry" || pkg.Name == "windows") {
				for _, a := range forbiddenAccess {
					if x.Sel.Name == a || (pkg.Name == "windows" && x.Sel.Name == "KEY_"+a) {
						report(x, "%s.%s", pkg.Name, x.Sel.Name)
					}
				}
			}
		}
		return true
	})
	return out
}

func isRegistryConst(e ast.Expr, name string) bool {
	sel, ok := e.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	return ok && pkg.Name == "registry" && sel.Sel.Name == name
}

func TestNoWindowsSettingsWritten(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("keine Quelldateien: %v", err)
	}
	fset := token.NewFileSet()
	saverReader := false
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		f, err := parser.ParseFile(fset, name, src, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		for _, finding := range checkNoWinSettings(fset, f) {
			t.Error(finding)
		}
		for _, d := range f.Decls {
			if fd, ok := d.(*ast.FuncDecl); ok && fd.Name.Name == "readSaverSetup" && strings.Contains(string(src), `Control Panel\Desktop`) {
				saverReader = true
			}
		}
	}
	if !saverReader {
		t.Error("readSaverSetup liest Control Panel\\Desktop nicht (Prüfung der Ausnahme wirkungslos?)")
	}
}

// Die Prüfung selbst: jede verbotene Form wird gefunden, Kommentare und das Lesen in readSaverSetup nicht.
func TestNoWindowsSettingsChecker(t *testing.T) {
	bad := map[string]string{
		"spi":        `package p; var p = user32.NewProc("SystemParametersInfoW")`,
		"spi-const":  `package p; const SPI_SETSCREENSAVEACTIVE = 17`,
		"setstring":  `package p; func f(k registry.Key) { k.SetStringValue("SCRNSAVE.EXE", "x") }`,
		"setdword":   `package p; func f(k registry.Key) { k.SetDWordValue("x", 1) }`,
		"createkey":  `package p; func f() { registry.CreateKey(registry.CURRENT_USER, "x", registry.QUERY_VALUE) }`,
		"deletevalu": `package p; func f(k registry.Key) { k.DeleteValue("x") }`,
		"deletekey":  `package p; func f() { registry.DeleteKey(registry.CURRENT_USER, "x") }`,
		"regset":     `package p; var p = advapi.NewProc("RegSetValueExW")`,
		"regcreate":  `package p; var p = advapi.NewProc("RegCreateKeyExW")`,
		"deskcpl":    `package p; var a = []string{"rundll32", "desk.cpl,InstallScreenSaver", "x"}`,
		"install":    `package p; var a = "InstallScreenSaver"`,
		"setvalue":   `package p; func f() { registry.OpenKey(registry.CURRENT_USER, "x", registry.SET_VALUE) }`,
		"allaccess":  `package p; func f() { registry.OpenKey(registry.CURRENT_USER, "x", registry.ALL_ACCESS) }`,
		"mixed":      `package p; func f() { registry.OpenKey(registry.CURRENT_USER, "x", registry.QUERY_VALUE|registry.SET_VALUE) }`,
		"variable":   `package p; func f(a uint32) { registry.OpenKey(registry.CURRENT_USER, "x", a) }`,
		"desktop":    `package p; func readPolicy() { registry.OpenKey(registry.CURRENT_USER, ` + "`Control Panel\\Desktop`" + `, registry.QUERY_VALUE) }`,
		"desktop2":   `package p; var k = "Control Panel\\Desktop"`,
		"splitted":   `package p; var k = "Control Panel" + "\\Desktop"`,
		"method":     `package p; type x struct{}; func (x) readSaverSetup() { _ = "Control Panel\\Desktop" }`,
		// M8: x/sys/windows direkt, Programmaufrufe
		"regopen-set":   `package p; func f() { windows.RegOpenKeyEx(windows.HKEY_CURRENT_USER, nil, 0, windows.KEY_SET_VALUE, &k) }`,
		"regopen-write": `package p; func f() { windows.RegOpenKeyEx(windows.HKEY_CURRENT_USER, nil, 0, windows.KEY_WRITE, &k) }`,
		"regopen-all":   `package p; func f() { windows.RegOpenKeyEx(windows.HKEY_CURRENT_USER, nil, 0, windows.KEY_ALL_ACCESS, &k) }`,
		"regopen-mix":   `package p; func f() { windows.RegOpenKeyEx(windows.HKEY_CURRENT_USER, nil, 0, windows.KEY_READ|windows.KEY_CREATE_SUB_KEY, &k) }`,
		"regopen-var":   `package p; func f(a uint32) { windows.RegOpenKeyEx(windows.HKEY_CURRENT_USER, nil, 0, a, &k) }`,
		"regopen-zahl":  `package p; func f() { windows.RegOpenKeyEx(windows.HKEY_CURRENT_USER, nil, 0, 0x20006, &k) }`,
		"regopen-cu":    `package p; func f() { windows.RegOpenCurrentUser(windows.KEY_ALL_ACCESS, &k) }`,
		"regopen-proc":  `package p; var p = advapi.NewProc("RegOpenKeyExW")`,
		"key-const":     `package p; var a uint32 = windows.KEY_SET_VALUE`,
		"exec":          `package p; import "os/exec"; func f() { _ = exec.Command("reg", "add") }`,
		"execabs":       `package p; import "golang.org/x/sys/execabs"; func f() { _ = execabs.Command("powercfg") }`,
		"createproc":    `package p; func f() { windows.CreateProcess(nil, nil, nil, nil, false, 0, nil, nil, nil, nil) }`,
		"createproc-np": `package p; var p = kernel32.NewProc("CreateProcessW")`,
		"startproc":     `package p; func f() { os.StartProcess("reg.exe", nil, nil) }`,
		"forkexec":      `package p; func f() { syscall.ForkExec("reg.exe", nil, nil) }`,
		"winexec":       `package p; var p = kernel32.NewProc("WinExec")`,
		"shellexec":     `package p; func f() { windows.ShellExecute(0, nil, nil, nil, nil, 1) }`,
		"shellexec-np":  `package p; var p = shell32.NewProc("ShellExecuteW")`,
		"shellexec-ex":  `package p; var p = shell32.NewProc("ShellExecuteExW")`,
		// Aufgabe 14: Zertifikatsspeicher, Signieren, Vertrauensrichtlinie, Tausch beim Neustart, Aufgabenplanung
		"certopen":     `package p; func f() { windows.CertOpenStore(0, 0, 0, 0, 0) }`,
		"certopensys":  `package p; func f() { windows.CertOpenSystemStore(0, nil) }`,
		"certadd":      `package p; func f() { windows.CertAddCertificateContextToStore(0, nil, 0, nil) }`,
		"certadd-np":   `package p; var p = crypt32.NewProc("CertAddEncodedCertificateToStore")`,
		"certdel":      `package p; func f() { windows.CertDeleteCertificateFromStore(nil) }`,
		"certprop":     `package p; var p = crypt32.NewProc("CertSetCertificateContextProperty")`,
		"pfx":          `package p; func f() { windows.PFXImportCertStore(nil, nil, 0) }`,
		"signer":       `package p; var p = mssign.NewProc("SignerSignEx2")`,
		"wtpolicy":     `package p; var p = wintrust.NewProc("WintrustSetRegPolicyFlags")`,
		"reboot-move":  `package p; func f() { windows.MoveFileEx(nil, nil, windows.MOVEFILE_DELAY_UNTIL_REBOOT) }`,
		"taskschedule": `package p; var s = "Schedule.Service"`,
	}
	for name, src := range bad {
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, name+".go", src, 0)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(checkNoWinSettings(fset, f)) == 0 {
			t.Errorf("%s: nicht gefunden", name)
		}
	}
	good := `package p
// Kein SystemParametersInfo, kein SetStringValue, nie desk.cpl – nur ein Kommentar.
func readSaverSetup() {
	k, _ := registry.OpenKey(registry.CURRENT_USER, ` + "`Control Panel\\Desktop`" + `, registry.QUERY_VALUE)
	_, _, _ = k.GetStringValue("SCRNSAVE.EXE")
	_, _ = registry.OpenKey(registry.CURRENT_USER, ` + "`Software\\Policies\\Microsoft\\Windows\\Control Panel\\Desktop`" + `, registry.QUERY_VALUE)
}
func g() { _ = windows.RegOpenKeyEx(windows.HKEY_CURRENT_USER, nil, 0, windows.KEY_QUERY_VALUE|windows.KEY_WOW64_64KEY, &k) }
func noWebViewBox() { _ = windows.ShellExecute(0, nil, nil, nil, nil, 1) }
func trust(d *windows.WinTrustData) error { return windows.WinVerifyTrustEx(0, &windows.WINTRUST_ACTION_GENERIC_VERIFY_V2, d) }
var helper = wintrust.NewProc("WTHelperGetProvCertFromChain")
func rename(h windows.Handle, b *byte) error { return windows.SetFileInformationByHandle(h, windows.FileRenameInfo, b, 1) }
func secondName(a, b *uint16) error { return windows.CreateHardLink(a, b, 0) }`
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "gut.go", good, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	if got := checkNoWinSettings(fset, f); len(got) != 0 {
		t.Errorf("erlaubte Formen gemeldet: %v", got)
	}
}
