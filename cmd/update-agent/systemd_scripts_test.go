package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// systemd ersetzt in den Argumenten von systemd-run (also auch im Skript hinter „bash -c“) ${NAME} durch die Umgebung der
// Einheit – unbekannte Namen werden leer – und macht aus $$ ein $. Das passiert vor bash; --expand-environment=no gibt es
// erst ab systemd 254. Deshalb darf kein Skript des Agenten diese Formen enthalten, außer es steht hier mit Grund.
var systemdExpandRe = regexp.MustCompile(`\$\$|\$\{`)

var systemdScriptExempt = map[string]string{
	"drRsyncScript":    "läuft direkt per nsenter, nicht über systemd-run",
	"netApplyScript":   "äußeres Skript: bash ersetzt selbst, systemd-run bekommt nur Pfad und Werte",
	"netConfirmScript": "wie netApplyScript", "netDNSResultScript": "wie netApplyScript",
	"netResumeScript": "wie netApplyScript", "netMaintOffScript": "wie netApplyScript",
	"drEnableScript": "läuft direkt per nsenter (hostCommandEnv)", "drDisableScript": "wie drEnableScript",
	"drRefreshScript": "wie drEnableScript",
	"drGuardProtect":  "liegt als Datei auf dem Server, kommt über die Umgebung dorthin",
	"ncFind": "läuft direkt per nsenter", "ncCountScript": "läuft direkt per nsenter",
	"Ollama": "Abfrage direkt per nsenter (svcShell)",
}

func TestNoSystemdExpansionInScripts(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	seen := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		fs := token.NewFileSet()
		file, err := parser.ParseFile(fs, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range file.Decls {
			name := ""
			switch d := decl.(type) {
			case *ast.FuncDecl:
				name = d.Name.Name
			case *ast.GenDecl:
				if v, ok := d.Specs[0].(*ast.ValueSpec); ok {
					name = v.Names[0].Name
				}
			}
			ast.Inspect(decl, func(n ast.Node) bool {
				if v, ok := n.(*ast.ValueSpec); ok {
					name = v.Names[0].Name
				}
				lit, ok := n.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING || !strings.HasPrefix(lit.Value, "`") {
					return true
				}
				s, _ := strconv.Unquote(lit.Value)
				if !strings.Contains(s, "\n") {
					return true
				}
				seen++
				if m := systemdExpandRe.FindString(s); m != "" && systemdScriptExempt[name] == "" {
					t.Errorf("%s: %s enthält %q – systemd-run würde das vor bash ersetzen", f, name, m)
				}
				return true
			})
		}
	}
	if seen < 10 {
		t.Fatalf("nur %d Skripte gefunden – der Wächter sieht nichts mehr", seen)
	}
}
