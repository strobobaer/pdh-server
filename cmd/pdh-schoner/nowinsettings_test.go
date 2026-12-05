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
}

// forbiddenAccess: Zugriffsrechte, die nie an registry.OpenKey gehen (nur registry.QUERY_VALUE ist erlaubt).
var forbiddenAccess = []string{"SET_VALUE", "ALL_ACCESS", "WRITE", "CREATE_SUB_KEY", "CREATE_LINK"}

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
		switch x := n.(type) {
		case *ast.Ident:
			if bad := hit(x.Name); bad != "" {
				report(x, "%s", bad)
			}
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
			if strings.Contains(strings.ToLower(s), "control panel") && !inFunc("readSaverSetup") {
				report(x, "Control Panel außerhalb von readSaverSetup")
			}
		case *ast.CallExpr:
			sel, ok := x.Fun.(*ast.SelectorExpr)
			if !ok {
				break
			}
			pkg, ok := sel.X.(*ast.Ident)
			if !ok || pkg.Name != "registry" {
				break
			}
			switch sel.Sel.Name {
			case "OpenKey":
				if len(x.Args) != 3 || !isRegistryConst(x.Args[2], "QUERY_VALUE") {
					report(x, "registry.OpenKey nur mit registry.QUERY_VALUE")
				}
			case "OpenRemoteKey":
				report(x, "registry.OpenRemoteKey")
			}
		case *ast.SelectorExpr:
			if pkg, ok := x.X.(*ast.Ident); ok && pkg.Name == "registry" {
				for _, a := range forbiddenAccess {
					if x.Sel.Name == a {
						report(x, "registry.%s", a)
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
}`
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "gut.go", good, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	if got := checkNoWinSettings(fset, f); len(got) != 0 {
		t.Errorf("erlaubte Formen gemeldet: %v", got)
	}
}
