package web

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
)

// loadGlobalInfraAllowed: Funktionen, die den Rohstand der Anlagen (loadGlobalInfra, mit Anlagen im
// Bau) lesen, ohne withoutBlocked aufzurufen – Datei:Funktion und Grund. Jede andere Funktion
// bereitet den Stand für die Person auf (gi.withoutBlocked).
var loadGlobalInfraAllowed = map[string]string{
	"terminal_global.go:":            "Terminal-Folien (B2, construction_allow.txt: terminal_*.go) – das Terminal zeigt Vorgänge nach seinem Recht, nicht nach der Person",
	"setup_report.go:setupSlidePies": "Folie des Terminals (B2): die Anlagen kommen aus terminal_stats.go, schon auf das Terminal-Recht begrenzt; nur Namen dieser Anlagen",
}

// TestLoadGlobalInfraCallers: loadGlobalInfra liefert Namen und Pfade aller Anlagen samt denen im
// Bau. Wer es für eine Seite nutzt, ruft in derselben Funktion withoutBlocked auf (oder steht mit Grund
// in loadGlobalInfraAllowed).
func TestLoadGlobalInfraCallers(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	used := map[string]bool{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		af, err := parser.ParseFile(fset, f, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range af.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil || fd.Name.Name == "loadGlobalInfra" {
				continue
			}
			loads, restricts := false, false
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				if c, ok := n.(*ast.CallExpr); ok {
					if s, ok := c.Fun.(*ast.SelectorExpr); ok {
						switch s.Sel.Name {
						case "loadGlobalInfra":
							loads = true
						case "withoutBlocked":
							restricts = true
						}
					}
				}
				return true
			})
			if !loads || restricts {
				continue
			}
			key := f + ":" + fd.Name.Name
			switch {
			case loadGlobalInfraAllowed[key] != "":
				used[key] = true
			case loadGlobalInfraAllowed[f+":"] != "":
				used[f+":"] = true
			default:
				t.Errorf("%s: loadGlobalInfra ohne withoutBlocked – Anlagen im Bau stehen im Rohstand (Ausnahme nur mit Grund in loadGlobalInfraAllowed)", key)
			}
		}
	}
	for key, why := range loadGlobalInfraAllowed {
		if why != "" && !used[key] {
			t.Errorf("loadGlobalInfraAllowed: %s wird nicht mehr gebraucht", key)
		}
	}
}
