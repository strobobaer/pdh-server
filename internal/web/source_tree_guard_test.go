package web

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// sourcePathRe: Pfade, die nur im Quellordner Sinn ergeben. sourceWordRe: Wörter, die auch etwas anderes heißen
// können (Bereiche, Schlüssel) – sie zählen nur in Aufrufen, die Dateien lesen.
var (
	sourcePathRe = regexp.MustCompile(`^(\./)*(\.\./|web/(templates|i18n|static)(/|$)|migrations(/|$)|(scripts|docs|deploy|grafana|nextcloud-app)/)`)
	sourceWordRe = regexp.MustCompile(`^(\./)*(\.\.|web|scripts|docs|deploy|grafana|nextcloud-app|VERSION|CHANGELOG\.md)$`)
)

// sourceTreeAllowed: begründete Ausnahmen „Datei|Anfang des Werts“. Alle lesen eingebettete Dateien oder sind nur
// für Entwicklung und Tests da.
var sourceTreeAllowed = []string{
	"programfiles.go|migrations",                                              // Unterordner der eingebetteten Dateien
	"programfiles.go|os.DirFS",                                                // Entwicklungsschalter PDH_DEV_FILES
	"pkg/database/migrations.go|os.DirFS",                                     // RunMigrations: nur Tests
	"internal/web/program_files.go|web/templates/",                            // der Helfer selbst
	"internal/web/esppdh_flash.go|web/static/vendor/esp-web-tools",            // Unterordner von pdh.Static
	"internal/web/tablericons/tablericons.go|web/static/vendor/tabler-icons/", // liest pdh.Static
	"internal/web/imprint.go|web/static/",                                     // Anfang eines Namens in pdh.Static (Lizenztexte)
	"internal/inet/stand.go|os.OpenRoot",                                      // Zustandsordner des Proxys am Server, kein Quellordner
}

const unknownPart = "\x00" // Teil eines Pfads, den der Wächter nicht kennt

// strScope kennt die Werte von Variablen und Konstanten (alle, die irgendwo zugewiesen werden).
type strScope map[string][]string

func callName(e ast.Expr) string {
	if s, ok := e.(*ast.SelectorExpr); ok {
		if x, ok := s.X.(*ast.Ident); ok {
			return x.Name + "." + s.Sel.Name
		}
		return "?." + s.Sel.Name
	}
	return ""
}

// values liefert die möglichen Werte eines Ausdrucks; Unbekanntes als unknownPart.
func (sc strScope) values(e ast.Expr) []string {
	unknown := []string{unknownPart}
	combine := func(a, b []string, sep string) []string {
		var out []string
		for _, x := range a {
			for _, y := range b {
				if out = append(out, x+sep+y); len(out) > 200 {
					return out
				}
			}
		}
		return out
	}
	switch v := e.(type) {
	case *ast.BasicLit:
		if v.Kind == token.STRING {
			if s, err := strconv.Unquote(v.Value); err == nil {
				return []string{s}
			}
		}
	case *ast.ParenExpr:
		return sc.values(v.X)
	case *ast.Ident:
		if len(sc[v.Name]) > 0 {
			return sc[v.Name]
		}
	case *ast.BinaryExpr:
		if v.Op == token.ADD {
			return combine(sc.values(v.X), sc.values(v.Y), "")
		}
	case *ast.CallExpr:
		switch callName(v.Fun) {
		case "filepath.Join", "path.Join":
			out := []string{""}
			for i, a := range v.Args {
				sep := "/"
				if i == 0 {
					sep = ""
				}
				out = combine(out, sc.values(a), sep)
			}
			for i := range out {
				out[i] = path.Clean(out[i])
			}
			return out
		case "filepath.FromSlash", "filepath.ToSlash", "filepath.Clean", "path.Clean":
			if len(v.Args) == 1 {
				return sc.values(v.Args[0])
			}
		}
	}
	return unknown
}

// learn merkt sich Zuweisungen in n: x := "a", x += "b", const/var, for _, x := range []string{…}.
func (sc strScope) learn(n ast.Node, deep bool) {
	add := func(name ast.Expr, vals []string) {
		if id, ok := name.(*ast.Ident); ok && id.Name != "_" {
			for _, v := range vals {
				if v != unknownPart {
					sc[id.Name] = append(sc[id.Name], v)
				}
			}
		}
	}
	ast.Inspect(n, func(n ast.Node) bool {
		switch v := n.(type) {
		case *ast.FuncDecl, *ast.FuncLit:
			return deep
		case *ast.AssignStmt:
			if len(v.Lhs) == len(v.Rhs) {
				for i := range v.Lhs {
					if v.Tok == token.ADD_ASSIGN {
						add(v.Lhs[i], sc.values(&ast.BinaryExpr{X: v.Lhs[i], Op: token.ADD, Y: v.Rhs[i]}))
					} else {
						add(v.Lhs[i], sc.values(v.Rhs[i]))
					}
				}
			}
		case *ast.ValueSpec:
			if len(v.Names) == len(v.Values) {
				for i := range v.Names {
					add(v.Names[i], sc.values(v.Values[i]))
				}
			}
		case *ast.RangeStmt:
			if l, ok := v.X.(*ast.CompositeLit); ok && v.Value != nil {
				for _, e := range l.Elts {
					add(v.Value, sc.values(e))
				}
			}
		}
		return true
	})
}

// embeddedRead: Aufruf liest aus dem Programm (fs.ReadFile(pdh.Static, …), t.ParseFS(pdh.Files(), …)).
func embeddedRead(c *ast.CallExpr) bool {
	name := callName(c.Fun)
	if len(c.Args) == 0 || !(strings.HasPrefix(name, "fs.") || strings.HasSuffix(name, ".ParseFS")) {
		return false
	}
	src := c.Args[0]
	if call, ok := src.(*ast.CallExpr); ok {
		src = call.Fun
	}
	return strings.HasPrefix(callName(src), "pdh.")
}

func diskRead(name string) bool {
	switch name {
	case "os.ReadFile", "os.Open", "os.OpenFile", "os.ReadDir", "os.Stat", "os.Lstat", "os.Chdir", "filepath.Glob", "filepath.Walk", "filepath.WalkDir",
		"filepath.Abs", "http.Dir", "http.ServeFile", "exec.Command", "exec.CommandContext":
		return true
	}
	return false
}

// sourceTreeReads meldet je gefundenem Wert die Zeile. pkg: Konstanten und Variablen des Pakets.
func sourceTreeReads(fset *token.FileSet, f *ast.File, pkg strScope) map[string]int {
	found := map[string]int{}
	hit := func(n ast.Node, what string) { found[what] = fset.Position(n.Pos()).Line }
	scan := func(root ast.Node, sc strScope) {
		var visit func(n ast.Node) bool
		visit = func(n ast.Node) bool {
			switch v := n.(type) {
			case *ast.ImportSpec:
				return false
			case *ast.SelectorExpr:
				switch name := callName(v); {
				case strings.HasSuffix(name, ".ParseFiles"), strings.HasSuffix(name, ".ParseGlob"), name == "database.RunMigrations",
					name == "os.DirFS", name == "os.OpenRoot", name == "os.CopyFS":
					hit(v, name)
				}
			case *ast.CallExpr:
				if embeddedRead(v) {
					return false
				}
				if diskRead(callName(v.Fun)) {
					for _, a := range v.Args {
						for _, s := range sc.values(a) {
							if sourcePathRe.MatchString(s) || sourceWordRe.MatchString(s) {
								hit(a, s)
							}
						}
					}
				}
				if n := callName(v.Fun); n == "filepath.Join" || n == "path.Join" {
					for _, s := range sc.values(v) {
						if sourcePathRe.MatchString(s) {
							hit(v, s)
						}
					}
				}
			case *ast.BinaryExpr, *ast.BasicLit:
				for _, s := range sc.values(v.(ast.Expr)) {
					if sourcePathRe.MatchString(s) {
						hit(v, s)
					}
				}
			}
			return true
		}
		ast.Inspect(root, visit)
	}
	for _, d := range f.Decls {
		sc := pkg
		if fn, ok := d.(*ast.FuncDecl); ok {
			sc = strScope{}
			for k, v := range pkg {
				sc[k] = v[:len(v):len(v)]
			}
			sc.learn(fn, true)
		}
		scan(d, sc)
	}
	return found
}

// Wächter: Der Server liest Vorlagen, Übersetzungen, Migrationen usw. nie aus dem Quellordner, sondern über
// pdh.Files() bzw. parsePages (program_files.go) – sonst startet er mitten in einem Update nicht mehr.
func TestNoRuntimeReadsFromSourceTree(t *testing.T) {
	for body, want := range map[string]bool{
		`t.ParseFiles(x)`:                                                    true,
		`t.ParseGlob(muster)`:                                                true,
		`b, err := os.ReadFile("VERSION")`:                                   true,
		`os.ReadDir("migrations")`:                                           true,
		`p := filepath.Join("web", "i18n")`:                                  true,
		`for _, p := range []string{"web/templates/" + name} { use(p) }`:     true,
		`for _, p := range []string{"docs", "x"} { os.ReadDir(p) }`:          true,
		`database.RunMigrations(ctx, pool, dir)`:                             true,
		`os.DirFS(dir)`:                                                      true,
		`os.ReadFile("../../" + name)`:                                       true,
		`os.ReadFile("grafana/" + name)`:                                     true,
		`os.ReadDir("grafana")`:                                              true,
		`p := "we" + "b/templates/" + name; os.ReadFile(p)`:                  true,
		"dir := \"docs\"\nos.ReadDir(dir)":                                   true,
		"dir := \"web\"\nos.ReadFile(filepath.Join(dir, \"static\", name))":  true,
		"dir := \"docs\"\ndir += \"/hilfe\"\nos.ReadDir(dir)":                true,
		`os.ReadDir(ordner)`:                                                 true, // Konstante des Pakets
		`exec.Command("bash", "scripts/x.sh")`:                               true,
		`os.ReadDir("..")`:                                                   true,
		`strings.Contains(name, "..")`:                                       false,
		`parsePages(t, "x.gohtml")`:                                          false,
		`fs.ReadFile(pdh.Static, "web/static/x.js")`:                         false,
		`t.ParseFS(pdh.Files(), "web/templates/x.gohtml")`:                   false,
		`fs.ReadFile(os.DirFS("."), "web/static/x.js")`:                      true,
		`os.ReadFile(filepath.Join(dir, "status"))`:                          false,
		`page := map[string]string{"docs": "grafana"}; use(page, "VERSION")`: false,
		`// früher: t.ParseFiles("web/templates/x.gohtml")`:                  false,
	} {
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, "x.go", "package x\nconst ordner = \"docs\"\nfunc f() {\n"+body+"\n}\n", 0)
		if err != nil {
			t.Fatalf("%q: %v", body, err)
		}
		pkg := strScope{}
		pkg.learn(f, false)
		if got := sourceTreeReads(fset, f, pkg); (len(got) > 0) != want {
			t.Errorf("Erkennung %q: %v, erwartet %v", body, got, want)
		}
	}

	root := filepath.Join("..", "..")
	fset := token.NewFileSet()
	packages := map[string]map[string]*ast.File{} // Ordner → Datei → Inhalt
	read := func(rel string) {
		f, err := parser.ParseFile(fset, filepath.Join(root, filepath.FromSlash(rel)), nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		dir := path.Dir(rel)
		if packages[dir] == nil {
			packages[dir] = map[string]*ast.File{}
		}
		packages[dir][rel] = f
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	isCode := func(name string) bool { return strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go") }
	for _, e := range entries {
		if !e.IsDir() && isCode(e.Name()) {
			read(e.Name())
		}
	}
	for _, top := range []string{"cmd/server", "internal", "pkg"} {
		err := filepath.WalkDir(filepath.Join(root, filepath.FromSlash(top)), func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !isCode(p) {
				return err
			}
			rel, err := filepath.Rel(root, p)
			if err == nil {
				read(filepath.ToSlash(rel))
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	seen, used := 0, map[string]bool{}
	for _, files := range packages {
		pkg := strScope{}
		for _, f := range files {
			pkg.learn(f, false)
		}
		for rel, f := range files {
			seen++
			for what, line := range sourceTreeReads(fset, f, pkg) {
				ok := false
				for _, a := range sourceTreeAllowed {
					if strings.HasPrefix(rel+"|"+what, a) {
						ok, used[a] = true, true
					}
				}
				if ok {
					continue
				}
				t.Errorf("%s:%d greift auf den Quellordner zu (%q) – stattdessen parsePages bzw. pdh.Files()/pdh.Migrations() nehmen", rel, line, what)
			}
		}
	}
	if seen < 300 {
		t.Fatalf("nur %d Dateien geprüft", seen)
	}
	for _, key := range sourceTreeAllowed {
		if !used[key] {
			t.Errorf("Ausnahme %s wird nicht mehr gebraucht – entfernen", key)
		}
	}
}
