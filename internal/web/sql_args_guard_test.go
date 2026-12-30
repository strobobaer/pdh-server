package web

import (
	"crypto/sha256"
	"fmt"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

var sqlParamNo = regexp.MustCompile(`\$(\d+)`)

type paramSet map[int]bool

func (s paramSet) add(o paramSet) {
	for n := range o {
		s[n] = true
	}
}

// sqlArgScan: Quelltext eines Pakets; consts = Texte auf Paketebene.
type sqlArgScan struct {
	consts map[string]ast.Expr
	// je Funktion: Eltern jedes Knotens und die Zuweisungen je Name
	parent map[ast.Node]ast.Node
	writes map[string][]*ast.AssignStmt
	inits  map[string]bool // im Kopf übergeben: Inhalt unbekannt
	seen   paramSet        // Parameter, die irgendwo im Text vorkommen
}

// branches: die Verzweigungen, in denen n steht (if-Zweig, case, Schleifenrumpf).
func (s *sqlArgScan) branches(n ast.Node) []ast.Node {
	var out []ast.Node
	for c, p := n, s.parent[n]; p != nil; c, p = p, s.parent[p] {
		switch x := p.(type) {
		case *ast.IfStmt:
			if c == x.Body || c == x.Else {
				out = append(out, c)
			}
		case *ast.CaseClause, *ast.CommClause, *ast.FuncLit:
			out = append(out, p)
		case *ast.ForStmt:
			if c == x.Body {
				out = append(out, c)
			}
		case *ast.RangeStmt:
			if c == x.Body {
				out = append(out, c)
			}
		}
	}
	return out
}

// sure: läuft jeder Weg zu at über n? Nur dann steht n in keiner Verzweigung, in der nicht auch at steht.
func (s *sqlArgScan) sure(n, at ast.Node) bool {
	have := map[ast.Node]bool{}
	for _, b := range s.branches(at) {
		have[b] = true
	}
	for _, b := range s.branches(n) {
		if !have[b] {
			return false
		}
	}
	return true
}

// always: Parameter, die in jedem Fall im Text stehen; known = false, wenn ein Teil nicht zu lesen ist.
func (s *sqlArgScan) always(e ast.Expr, at ast.Node, depth int) (paramSet, bool) {
	out := paramSet{}
	if depth > 6 {
		return out, false
	}
	switch x := e.(type) {
	case *ast.BasicLit:
		if q, err := strconv.Unquote(x.Value); err == nil {
			for _, m := range sqlParamNo.FindAllStringSubmatch(q, -1) {
				n, _ := strconv.Atoi(m[1])
				out[n], s.seen[n] = true, true
			}
		}
		return out, true
	case *ast.ParenExpr:
		return s.always(x.X, at, depth)
	case *ast.BinaryExpr:
		l, a := s.always(x.X, at, depth)
		r, b := s.always(x.Y, at, depth)
		l.add(r)
		return l, a && b
	case *ast.CallExpr: // fmt.Sprintf("… $1 …", …)
		if sel, ok := x.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Sprintf" && len(x.Args) > 0 {
			known := true
			for _, a := range x.Args {
				p, k := s.always(a, at, depth+1)
				out.add(p)
				known = known && k
			}
			return out, known
		}
		return out, false
	case *ast.Ident:
		ws := s.writes[x.Name]
		if len(ws) == 0 {
			if c, ok := s.consts[x.Name]; ok {
				return s.always(c, at, depth+1)
			}
			return out, false
		}
		known := !s.inits[x.Name]
		more := paramSet{}
		var alts []paramSet
		for _, w := range ws {
			if w.Pos() >= at.Pos() {
				continue
			}
			var rhs ast.Expr
			for i, l := range w.Lhs {
				if id, ok := l.(*ast.Ident); ok && id.Name == x.Name && len(w.Rhs) == len(w.Lhs) {
					rhs = w.Rhs[i]
				}
			}
			if rhs == nil {
				known = false
				continue
			}
			adds := w.Tok == token.ADD_ASSIGN
			p, k := paramSet{}, true
			if rest, ok := withoutHead(rhs, x.Name); ok { // q = q + "…"
				adds = true
				for _, r := range rest {
					rp, rk := s.always(r, w, depth+1)
					p.add(rp)
					k = k && rk
				}
			} else {
				p, k = s.always(rhs, w, depth+1)
			}
			known = known && k
			sure := s.sure(w, at)
			switch {
			case adds:
				if sure {
					more.add(p)
				}
			case sure:
				alts, more = []paramSet{p}, paramSet{}
			default:
				alts = append(alts, p)
			}
		}
		for i, a := range alts {
			if i == 0 {
				out.add(a)
				continue
			}
			for n := range out {
				if !a[n] {
					delete(out, n)
				}
			}
		}
		out.add(more)
		return out, known
	}
	return out, false
}

// withoutHead: die Teile von name + a + b nach name; false, wenn der Text nicht mit name beginnt.
func withoutHead(e ast.Expr, name string) (rest []ast.Expr, ok bool) {
	for {
		b, is := e.(*ast.BinaryExpr)
		if !is {
			break
		}
		rest, e = append(rest, b.Y), b.X
	}
	id, is := e.(*ast.Ident)
	return rest, is && id.Name == name && len(rest) > 0
}

// firstArgs: args := []any{a, b} … Query(ctx, q, args...) – so viele Werte gibt der Aufruf in jedem Fall mit.
func (s *sqlArgScan) firstArgs(c *ast.CallExpr) int {
	id, ok := c.Args[len(c.Args)-1].(*ast.Ident)
	if !ok || len(c.Args) != 3 {
		return 0
	}
	n := 0
	for _, w := range s.writes[id.Name] {
		if w.Pos() >= c.Pos() || !s.sure(w, c) || len(w.Lhs) != len(w.Rhs) {
			continue
		}
		for i, l := range w.Lhs {
			if li, ok := l.(*ast.Ident); ok && li.Name == id.Name {
				if lit, ok := w.Rhs[i].(*ast.CompositeLit); ok {
					n = len(lit.Elts)
				}
			}
		}
	}
	return n
}

type sqlArgFinding struct {
	at      token.Position
	where   string // Datei:Funktion
	call    string // der Aufruf im Wortlaut und die Prüfsumme der Textteile, aus denen die Abfrage entsteht
	missing []int
}

// key: woran eine Ausnahme hängt – genau dieser Aufruf mit genau diesen Parametern, nicht die ganze Funktion.
func (f sqlArgFinding) key() string { return fmt.Sprintf("%s %s %v", f.where, f.call, f.missing) }

// callText: der Aufruf im Wortlaut. Steht die Abfrage in Variablen, gehört die Prüfsumme ihrer Zuweisungen dazu: Ändert sich
// die Abfrage, ist die Ausnahme neu zu prüfen.
func (s *sqlArgScan) callText(set *token.FileSet, c *ast.CallExpr) string {
	text := func(n ast.Node) string {
		var b strings.Builder
		_ = printer.Fprint(&b, set, n)
		return strings.Join(strings.Fields(b.String()), " ")
	}
	sum := sha256.New()
	ast.Inspect(c.Args[1], func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok {
			for _, w := range s.writes[id.Name] {
				sum.Write([]byte(text(w)))
			}
		}
		return true
	})
	return fmt.Sprintf("%s #%x", text(c), sum.Sum(nil)[:4])
}

// scanSQLArgs sucht Aufrufe mit fester Parameterliste, deren zusammengesetzter Text nicht jeden Parameter sicher enthält.
func scanSQLArgs(set *token.FileSet, files []*ast.File) (found []sqlArgFinding, checked int) {
	consts := map[string]ast.Expr{}
	for _, f := range files {
		for _, d := range f.Decls {
			g, ok := d.(*ast.GenDecl)
			if !ok {
				continue
			}
			for _, sp := range g.Specs {
				if v, ok := sp.(*ast.ValueSpec); ok && len(v.Names) == len(v.Values) {
					for i, n := range v.Names {
						consts[n.Name] = v.Values[i]
					}
				}
			}
		}
	}
	for _, f := range files {
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			s := &sqlArgScan{consts: consts, parent: map[ast.Node]ast.Node{}, writes: map[string][]*ast.AssignStmt{}, inits: map[string]bool{}}
			var stack []ast.Node
			ast.Inspect(fn, func(n ast.Node) bool {
				if n == nil {
					stack = stack[:len(stack)-1]
					return true
				}
				if len(stack) > 0 {
					s.parent[n] = stack[len(stack)-1]
				}
				stack = append(stack, n)
				switch x := n.(type) {
				case *ast.AssignStmt:
					for _, l := range x.Lhs {
						if id, ok := l.(*ast.Ident); ok {
							s.writes[id.Name] = append(s.writes[id.Name], x)
						}
					}
				case *ast.Field:
					for _, id := range x.Names {
						s.inits[id.Name] = true
					}
				}
				return true
			})
			ast.Inspect(fn, func(n ast.Node) bool {
				c, ok := n.(*ast.CallExpr)
				if !ok || len(c.Args) < 3 {
					return true
				}
				sel, ok := c.Fun.(*ast.SelectorExpr)
				if !ok || (sel.Sel.Name != "Exec" && sel.Sel.Name != "Query" && sel.Sel.Name != "QueryRow") {
					return true
				}
				given := len(c.Args) - 2
				if c.Ellipsis.IsValid() {
					given = s.firstArgs(c)
				}
				if given == 0 {
					return true
				}
				s.seen = paramSet{}
				have, known := s.always(c.Args[1], c, 0)
				checked++
				var missing []int
				for i := 1; i <= given; i++ {
					if !have[i] && (known || s.seen[i]) {
						missing = append(missing, i)
					}
				}
				if len(missing) > 0 {
					at := set.Position(c.Pos())
					found = append(found, sqlArgFinding{at, filepath.Base(at.Filename) + ":" + fn.Name.Name, s.callText(set, c), missing})
				}
				return true
			})
		}
	}
	return found, checked
}

// Ein Aufruf mit mehr Werten, als der Text Parameter nennt, scheitert immer („mismatched param and argument count“) – so
// blieb jeder KVP-Vorschlag beim nächsten Schritt stecken. Gefährlich sind Texte, die je nach Fall zusammengesetzt werden:
// Jeder fest mitgegebene Wert muss in jedem Zweig vorkommen, sonst den Wert erst zusammen mit seinem Textteil anhängen.
// Was der Test nicht lesen kann (Text aus einer Funktion), meldet er nur, wenn der Parameter an anderer Stelle vorkommt.
func TestSQLFixedArgsAlwaysUsed(t *testing.T) {
	exempt := map[string]string{
		"store.go:SetDue q.Exec(ctx, `UPDATE `+k.table+` SET `+set+` WHERE `+k.keyColumn()+` = $1::uuid`, id, value) #20591141 [2]": "k.write und die Vorgabe nennen beide $2 (kinds.go)",
		`attachments.go:CheckTarget q.QueryRow(ctx, query, refID) #5da53a6d [1]`:                                                    "jeder Zweig nennt $1, ohne Zweig kehrt die Funktion vorher zurück",
		"measure_sources.go:measureSourceUsers h.db.Query(ctx, `SELECT DISTINCT i.name FROM measure_sources s JOIN import_mappings m ON m.id = s.mapping_id JOIN infrastructure i ON i.id = s.infrastructure_id WHERE `+cond+` ORDER BY 1`, params...) #b2bc1e62 [1]": "jeder Zweig nennt $1, ohne Zweig kehrt die Funktion vorher zurück",
		`wait.go:waitMarks h.db.Query(ctx, q, ids) #8627137d [1]`:                                              "die Schleife läuft immer über vier feste Tabellen",
		`copilot_data.go:getRecord d.h.db.QueryRow(ctx, q, id) #cd17e12d [1]`:                                  "strings.Replace tauscht nur einen anderen Teil",
		"perm_gate.go:recordScopeIn q.QueryRow(ctx, `SELECT COALESCE((`+iq+`), ''), `+dsel, id) #331cf394 [1]": "ohne beide Abfragen kehrt die Funktion vorher zurück",
	}
	// Gegenprobe: der Fehler aus KVPAdvanceWeb und seine richtigen Fassungen
	for _, c := range []struct {
		body string
		bad  bool
	}{
		{"set := `a=$1`; if x { set += `, b=$3` }; db.Exec(ctx, `UPDATE t SET `+set+` WHERE id=$2`, 1, 2, 3)", true},
		{"q := `a=$1`; switch { case x: q = `TRUE` }; db.Query(ctx, q, 1)", true},
		{"args := []any{1}; q := ``; if x { q = `a=$1` }; db.Query(ctx, q, args...)", true},
		{"set := `a=$1`; if x { set += `, b=b` }; db.Exec(ctx, `UPDATE t SET `+set+` WHERE id=$2`, 1, 2)", false},
		{"q := `a=$1`; if x { q = q + ` AND c` }; db.Query(ctx, q, 1)", false},
		{"if x { q := `a=$1`; q += ` AND b=$2`; db.Query(ctx, q, 1, 2) }", false},
		{"args := []any{1}; q := `a=$1`; if x { args = append(args, 2); q += ` AND b=$2` }; db.Query(ctx, q, args...)", false},
	} {
		set := token.NewFileSet()
		f, err := parser.ParseFile(set, "probe.go", "package p\nfunc f() { "+c.body+" }", 0)
		if err != nil {
			t.Fatal(err)
		}
		if found, _ := scanSQLArgs(set, []*ast.File{f}); (len(found) > 0) != c.bad {
			t.Errorf("Gegenprobe %q: %v", c.body, found)
		}
	}

	dirs := map[string]bool{}
	for _, root := range []string{"../../internal", "../../cmd", "../../pkg"} {
		if err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err == nil && strings.HasSuffix(p, ".go") && !strings.HasSuffix(p, "_test.go") {
				dirs[filepath.Dir(p)] = true
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	total, used := 0, map[string]bool{}
	for dir := range dirs {
		names, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		set := token.NewFileSet()
		var files []*ast.File
		for _, n := range names {
			if strings.HasSuffix(n, "_test.go") {
				continue
			}
			f, err := parser.ParseFile(set, n, nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			files = append(files, f)
		}
		found, n := scanSQLArgs(set, files)
		total += n
		for _, f := range found {
			if k := f.key(); exempt[k] != "" && !used[k] { // jede Ausnahme gilt für einen Aufruf
				used[k] = true
				continue
			}
			t.Errorf("%s:%d (%s): Der Text nennt die Parameter %v nicht in jedem Fall, mitgegeben werden sie immer. Kennung: %s", filepath.ToSlash(f.at.Filename), f.at.Line, f.where, f.missing, f.key())
		}
	}
	for w := range exempt {
		if !used[w] {
			t.Errorf("Ausnahme %s wird nicht mehr gebraucht", w)
		}
	}
	if total < 4000 {
		t.Errorf("nur %d Aufrufe geprüft", total)
	}
}
