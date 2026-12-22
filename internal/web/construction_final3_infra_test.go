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
	"slide_fill.go:":                 "Folien-Objekte im Terminal und Schoner (wie terminal_global.go): gezeigt wird nach dem Recht des Betrachters je Abteilung der Anlage, nicht nach der Person",
	"slide_data.go:slideValue":       "Messwert-Objekt einer Folie: nur mit Recht des Betrachters an den Abteilungen der Quelle-Anlage; die Anlage selbst wird nicht ausgegeben",
	"plant_color.go:plantColors":    "Farbvergabe (G2): liest nur die Kennungen aller Anlagen, damit die Farben stabil bleiben – keine Namen, keine Pfade",
	"setup_report.go:setupSlidePies": "Folie des Terminals (B2): die Anlagen kommen aus terminal_stats.go, schon auf das Terminal-Recht begrenzt; nur Namen dieser Anlagen",
}

// rawInfraFindings: prüft eine Quelldatei auf Zugriffe auf den Rohstand der Anlagen (mit Anlagen im
// Bau). Je Funktion (Name, bei Methoden ohne Empfänger) die Fundstelle:
//   - loadGlobalInfra: das Ergebnis (gi) darf bis zum Aufruf von gi.withoutBlocked – als eigene
//     Anweisung oder als gi = gi.withoutBlocked(…), im selben Block – nirgends benutzt werden
//     (auch gi.nodes nicht), und der Aufruf muss auf gi zurückwirken (kein „_ =“, keine zweite
//     Variable, nicht in einem inneren Block);
//   - jeder andere Aufruf von loadGlobalInfra (z. B. im Kopf einer if-Anweisung) gilt als nicht prüfbar;
//   - infraTreeRaw: nur in Dateien aus treeRawOK.
//
// loads nennt die Funktionen, die loadGlobalInfra aufrufen.
func rawInfraFindings(af *ast.File, treeRawOK bool) (found map[string]string, loads map[string]bool) {
	found, loads = map[string]string{}, map[string]bool{}
	isSel := func(e ast.Node, name string) (*ast.SelectorExpr, bool) {
		c, ok := e.(*ast.CallExpr)
		if !ok {
			return nil, false
		}
		s, ok := c.Fun.(*ast.SelectorExpr)
		return s, ok && s.Sel.Name == name
	}
	// guarded: withoutBlocked(arg) sichert nur mit einem Argument, das weder nil ist noch .nodes enthält.
	guarded := func(e ast.Node) bool {
		c, ok := e.(*ast.CallExpr)
		if !ok || len(c.Args) != 1 {
			return false
		}
		if id, ok := ast.Unparen(c.Args[0]).(*ast.Ident); ok && id.Name == "nil" {
			return false
		}
		bad := false
		ast.Inspect(c.Args[0], func(x ast.Node) bool {
			if s, ok := x.(*ast.SelectorExpr); ok && s.Sel.Name == "nodes" {
				bad = true
			}
			return !bad
		})
		return !bad
	}
	refs := func(n ast.Node, name string) bool {
		hit := false
		ast.Inspect(n, func(x ast.Node) bool {
			if id, ok := x.(*ast.Ident); ok && id.Name == name {
				hit = true
			}
			return !hit
		})
		return hit
	}
	// Funktionsliterale mit einem globalInfra-Parameter (auch außerhalb von Funktionen) wie benannte
	// Funktionen prüfen: .nodes dieses Parameters lesen heißt Rohstand benutzen.
	ast.Inspect(af, func(n ast.Node) bool {
		fl, ok := n.(*ast.FuncLit)
		if !ok {
			return true
		}
		vars := map[string]bool{}
		for _, fld := range fl.Type.Params.List {
			t := fld.Type
			if st, ok := t.(*ast.StarExpr); ok {
				t = st.X
			}
			if id, ok := t.(*ast.Ident); ok && id.Name == "globalInfra" {
				for _, nm := range fld.Names {
					vars[nm.Name] = true
				}
			}
		}
		if len(vars) == 0 {
			return true
		}
		ast.Inspect(fl.Body, func(x ast.Node) bool {
			if s, ok := x.(*ast.SelectorExpr); ok && s.Sel.Name == "nodes" {
				if id, ok := s.X.(*ast.Ident); ok && vars[id.Name] {
					found["(Funktionsliteral)"] = "liest .nodes eines globalInfra-Parameters in einem Funktionsliteral (Rohstand mit Anlagen im Bau)"
				}
			}
			return true
		})
		return true
	})
	for _, d := range af.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok || fd.Body == nil || fd.Name.Name == "loadGlobalInfra" || fd.Name.Name == "infraTreeRaw" {
			continue
		}
		fn := fd.Name.Name
		// (a) Parameter oder Empfänger vom Typ globalInfra: .nodes lesen heißt Rohstand benutzen.
		infraVars := map[string]bool{}
		collect := func(fl *ast.FieldList) {
			if fl == nil {
				return
			}
			for _, fld := range fl.List {
				t := fld.Type
				if st, ok := t.(*ast.StarExpr); ok {
					t = st.X
				}
				if id, ok := t.(*ast.Ident); ok && id.Name == "globalInfra" {
					for _, nm := range fld.Names {
						infraVars[nm.Name] = true
					}
				}
			}
		}
		collect(fd.Recv)
		collect(fd.Type.Params)
		if len(infraVars) > 0 {
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				if s, ok := n.(*ast.SelectorExpr); ok && s.Sel.Name == "nodes" {
					if id, ok := s.X.(*ast.Ident); ok && infraVars[id.Name] {
						found[fn] = "liest .nodes eines globalInfra-Parameters (Rohstand mit Anlagen im Bau)"
					}
				}
				return true
			})
		}
		total, checked := 0, 0
		ast.Inspect(fd.Body, func(n ast.Node) bool {
			if _, ok := isSel(n, "loadGlobalInfra"); ok {
				total++
				loads[fn] = true
			}
			if _, ok := isSel(n, "infraTreeRaw"); ok && !treeRawOK {
				found[fn] = "infraTreeRaw außerhalb der erlaubten Dateien – infraTreeFor(r) nehmen"
			}
			b, ok := n.(*ast.BlockStmt)
			if !ok {
				return true
			}
			for i, st := range b.List {
				as, ok := st.(*ast.AssignStmt)
				if !ok || len(as.Rhs) != 1 || len(as.Lhs) < 1 {
					continue
				}
				if _, ok := isSel(as.Rhs[0], "loadGlobalInfra"); !ok {
					continue
				}
				checked++
				id, ok := as.Lhs[0].(*ast.Ident)
				if !ok || id.Name == "_" {
					found[fn] = "Ergebnis von loadGlobalInfra wird nicht in einer Variablen gehalten"
					continue
				}
				done := false
				for _, nx := range b.List[i+1:] {
					if x, ok := nx.(*ast.ExprStmt); ok {
						if s, ok := isSel(x.X, "withoutBlocked"); ok && guarded(x.X) {
							if r, ok := s.X.(*ast.Ident); ok && r.Name == id.Name {
								done = true
								break
							}
						}
					}
					if x, ok := nx.(*ast.AssignStmt); ok && len(x.Rhs) == 1 && len(x.Lhs) == 1 {
						if s, ok := isSel(x.Rhs[0], "withoutBlocked"); ok && guarded(x.Rhs[0]) {
							l, lok := x.Lhs[0].(*ast.Ident)
							r, rok := s.X.(*ast.Ident)
							if lok && rok && l.Name == id.Name && r.Name == id.Name && x.Tok == token.ASSIGN {
								done = true
								break
							}
						}
					}
					if refs(nx, id.Name) {
						found[fn] = id.Name + " wird vor withoutBlocked benutzt (Rohstand mit Anlagen im Bau)"
						done = true
						break
					}
				}
				if !done && found[fn] == "" {
					found[fn] = "loadGlobalInfra ohne withoutBlocked im selben Block (Rohstand mit Anlagen im Bau)"
				}
			}
			return true
		})
		if total != checked && found[fn] == "" {
			found[fn] = "loadGlobalInfra in einer nicht prüfbaren Form (nur „gi, err := h.loadGlobalInfra(…)“ als eigene Anweisung)"
		}
	}
	return found, loads
}

// TestLoadGlobalInfraCallers: loadGlobalInfra liefert Namen und Pfade aller Anlagen samt denen im
// Bau. Wer es für eine Seite nutzt, ruft in derselben Funktion zuerst gi.withoutBlocked auf (oder steht
// mit Grund in loadGlobalInfraAllowed); gleiches für den rohen Anlagenbaum (infraTreeRaw).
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
		_, treeOK := infraTreeRawAllowed[f]
		found, _ := rawInfraFindings(af, treeOK)
		for fn, msg := range found {
			key := f + ":" + fn
			switch {
			case loadGlobalInfraAllowed[key] != "":
				used[key] = true
			case loadGlobalInfraAllowed[f+":"] != "":
				used[f+":"] = true
			default:
				t.Errorf("%s: %s (Ausnahme nur mit Grund in loadGlobalInfraAllowed)", key, msg)
			}
		}
	}
	for key, why := range loadGlobalInfraAllowed {
		if why != "" && !used[key] {
			t.Errorf("loadGlobalInfraAllowed: %s wird nicht mehr gebraucht", key)
		}
	}
}

// TestRawInfraFindingsNegative: der Wächter schlägt an, wenn der Rohstand ungeschützt benutzt wird.
func TestRawInfraFindingsNegative(t *testing.T) {
	const pre = "package web\nfunc (h *Handler) f() {\n"
	cases := []struct {
		name, body string
		treeOK     bool
		wantFound  bool
	}{
		{"richtig", "gi, err := h.loadGlobalInfra(ctx)\nif err != nil {\nreturn\n}\ngi.withoutBlocked(sc)\n_ = gi.nodes\n", false, false},
		{"richtig, zurückgeschrieben", "gi, err := h.loadGlobalInfra(ctx)\n_ = err\ngi = gi.withoutBlocked(sc)\n_ = gi.nodes\n", false, false},
		{"Ergebnis verworfen", "gi, _ := h.loadGlobalInfra(ctx)\n_ = gi.withoutBlocked(sc)\n_ = gi.nodes\n", false, true},
		{"andere Variable", "gi, _ := h.loadGlobalInfra(ctx)\ng2 := gi.withoutBlocked(sc)\n_ = g2\n", false, true},
		{"nach der ersten Benutzung", "gi, _ := h.loadGlobalInfra(ctx)\n_ = gi.nodes\ngi.withoutBlocked(sc)\n", false, true},
		{"nur gi.nodes", "gi, _ := h.loadGlobalInfra(ctx)\nfor id := range gi.nodes {\n_ = id\n}\n", false, true},
		{"im inneren Block", "gi, _ := h.loadGlobalInfra(ctx)\nif x {\ngi.withoutBlocked(sc)\n}\n_ = gi.nodes\n", false, true},
		{"im if-Kopf", "var gi *globalInfra\nvar err error\nif gi, err = h.loadGlobalInfra(ctx); err != nil {\nreturn\n}\ngi.withoutBlocked(sc)\n", false, true},
		{"infraTreeRaw ohne Erlaubnis", "t := h.infraTreeRaw(ctx)\n_ = t\n", false, true},
		{"infraTreeRaw erlaubt", "t := h.infraTreeRaw(ctx)\n_ = t\n", true, false},
		{"withoutBlocked(nil)", "gi, _ := h.loadGlobalInfra(ctx)\ngi.withoutBlocked(nil)\n_ = gi.nodes\n", false, true},
		{"withoutBlocked((nil))", "gi, _ := h.loadGlobalInfra(ctx)\ngi.withoutBlocked((nil))\n_ = gi.nodes\n", false, true},
		{"withoutBlocked(f(gi.nodes))", "gi, _ := h.loadGlobalInfra(ctx)\ngi.withoutBlocked(f(gi.nodes))\n_ = gi.nodes\n", false, true},
	}
	for _, c := range cases {
		af, err := parser.ParseFile(token.NewFileSet(), "x.go", pre+c.body+"}\n", parser.SkipObjectResolution)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		found, _ := rawInfraFindings(af, c.treeOK)
		if (len(found) > 0) != c.wantFound {
			t.Errorf("%s: gefunden %v, erwartet %v", c.name, found, c.wantFound)
		}
	}
}

// TestRawInfraParamNegative: eine Hilfsfunktion, die .nodes eines globalInfra-Parameters (oder
// -Empfängers) liest, ohne in der Erlaubnisliste zu stehen, wird gemeldet.
func TestRawInfraParamNegative(t *testing.T) {
	cases := []struct {
		name, src string
		want      bool
	}{
		{"Parameter", "package web\nfunc help(gi *globalInfra) int { return len(gi.nodes) }\n", true},
		{"Wert als Parameter", "package web\nfunc help(gi globalInfra) int { return len(gi.nodes) }\n", true},
		{"Empfänger", "package web\nfunc (gi *globalInfra) help() int { return len(gi.nodes) }\n", true},
		{"ohne .nodes", "package web\nfunc help(gi *globalInfra) int { return 1 }\n", false},
		{"Funktionsliteral", "package web\nvar help = func(gi *globalInfra) int { return len(gi.nodes) }\n", true},
		{"Literal in Funktion", "package web\nfunc outer() {\nhelp := func(gi globalInfra) int { return len(gi.nodes) }\n_ = help\n}\n", true},
		{"Literal ohne .nodes", "package web\nfunc outer() {\nhelp := func(gi globalInfra) int { return 1 }\n_ = help\n}\n", false},
		{"anderer Typ", "package web\nfunc help(gi *other) int { return len(gi.nodes) }\n", false},
	}
	for _, c := range cases {
		af, err := parser.ParseFile(token.NewFileSet(), "x.go", c.src, parser.SkipObjectResolution)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		found, _ := rawInfraFindings(af, false)
		if (len(found) > 0) != c.want {
			t.Errorf("%s: gefunden %v, erwartet %v", c.name, found, c.want)
		}
	}
}
