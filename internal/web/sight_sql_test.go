package web

import (
	"bufio"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

var sightPlaceholderRe = regexp.MustCompile(`\$(\d+)`)

// sightPlaceholdersOK: die Bedingung nutzt genau die Platzhalter $n+1 … $n+len(args), jeden mindestens einmal.
func sightPlaceholdersOK(t *testing.T, name, cond string, args []any, n int) {
	t.Helper()
	seen := map[int]bool{}
	for _, m := range sightPlaceholderRe.FindAllStringSubmatch(cond, -1) {
		k, _ := strconv.Atoi(m[1])
		seen[k] = true
	}
	if len(seen) != len(args) {
		t.Errorf("%s: %d verschiedene Platzhalter, %d Argumente: %s", name, len(seen), len(args), cond)
		return
	}
	for k := n + 1; k <= n+len(args); k++ {
		if !seen[k] {
			t.Errorf("%s: Platzhalter $%d fehlt (n=%d): %s", name, k, n, cond)
		}
	}
}

func TestSightSQLPlaceholders(t *testing.T) {
	dept := func() *deptScope { return &deptScope{UserID: "u1", Departments: []string{"d1", "d2"}} }
	cases := map[string]*deptScope{
		"nur Abteilung":                 {UserID: "u1", Departments: []string{"d1"}},
		"nur Sperre (All)":              {UserID: "u1", All: true, Blocked: []string{"b1", "b2"}},
		"Abteilung + Sperre + Mitglied": {UserID: "u1", Departments: []string{"d1"}, Blocked: []string{"b1"}, Member: []string{"m1"}},
		"Broken (All)":                  {UserID: "u1", All: true, Broken: true},
		"Broken mit Abteilung":          {UserID: "u1", Departments: []string{"d1"}, Broken: true},
		"Mitglied (All)":                {UserID: "u1", All: true, Member: []string{"m1"}, Blocked: []string{"b1"}},
	}
	types := []string{"ticket", "fault", "task", "maintenance_task", "maintenance_plan", setupRef, "downtime", esppdhRef, "project", "it_asset", meterRef}
	for name, s := range cases {
		for _, typ := range types {
			for _, n := range []int{0, 3} {
				label := name + "/" + typ + "/n=" + strconv.Itoa(n)
				cond, args := sightCond(s, typ, "r", n)
				sightPlaceholdersOK(t, label, cond, args, n)
				sql, sargs := sightSQL(s, typ, "r", n)
				if cond == "" {
					if sql != "" || sargs != nil {
						t.Errorf("%s: sightSQL %q bei leerer Bedingung", label, sql)
					}
				} else if sql != " AND "+cond || len(sargs) != len(args) {
					t.Errorf("%s: sightSQL %q passt nicht zu sightCond %q", label, sql, cond)
				}
				_, exempt := constructionExempt[typ]
				if exempt && strings.Contains(cond, "<> ALL") {
					t.Errorf("%s: ausgenommener Typ mit Sperre: %s", label, cond)
				}
				if exempt && s.All && cond != "" {
					t.Errorf("%s: ausgenommener Typ ohne Abteilungsgrenze nicht leer: %s", label, cond)
				}
				if exempt && strings.Contains(cond, "ANY($") && strings.Contains(cond, "::uuid[]") {
					t.Errorf("%s: ausgenommener Typ mit Anlagenliste (Mitglied/Sperre): %s", label, cond)
				}
				if !exempt && len(s.Blocked) > 0 && !s.Broken && !strings.Contains(cond, "r.infrastructure_id <> ALL($") {
					t.Errorf("%s: Sperre fehlt: %s", label, cond)
				}
				if !exempt && s.Broken && !strings.Contains(cond, "(r.infrastructure_id IS NULL)") {
					t.Errorf("%s: Broken ohne „nur ohne Anlage“: %s", label, cond)
				}
			}
		}
	}
	// ausgenommene Typen: bei Broken mit Abteilungsgrenze genau die Abteilungsbedingung
	for typ := range constructionExempt {
		plain, pa := sightCond(dept(), typ, "r", 2)
		broken := dept()
		broken.Broken, broken.Blocked, broken.Member = true, []string{"b"}, []string{"m"}
		got, ga := sightCond(broken, typ, "r", 2)
		if got != plain || len(ga) != len(pa) {
			t.Errorf("%s: Sperre wirkt auf ausgenommenen Typ:\n%s\nstatt\n%s", typ, got, plain)
		}
	}
	// fault mit Broken (All): nur Vorgänge ohne Anlage
	if c, a := sightCond(&deptScope{UserID: "u", All: true, Broken: true}, "fault", "f", 0); c != "(f.infrastructure_id IS NULL)" || len(a) != 0 {
		t.Errorf("fault/Broken: %q %v", c, a)
	}
	// esppdh_device mit Sperre: gesperrt
	if c, _ := sightCond(&deptScope{UserID: "u", All: true, Blocked: []string{"b"}}, esppdhRef, "e", 0); !strings.Contains(c, "e.infrastructure_id <> ALL($1::uuid[])") {
		t.Errorf("esppdh_device/Sperre: %q", c)
	}
	// nil und unbekannter Typ: keine Bedingung
	if c, a := sightSQL(nil, "fault", "r", 0); c != "" || a != nil {
		t.Errorf("nil: %q %v", c, a)
	}
	if c, a := sightSQL(dept(), "unbekannt", "r", 0); c != "" || a != nil {
		t.Errorf("unbekannter Typ: %q %v", c, a)
	}
	// Argumente in der Reihenfolge der Platzhalter: Benutzer, Abteilungen, Mitglied, Sperre
	s := &deptScope{UserID: "u1", Departments: []string{"d1"}, Member: []string{"m1"}, Blocked: []string{"b1"}}
	c, a := sightCond(s, "ticket", "r", 3)
	if len(a) != 4 || a[0] != "u1" {
		t.Fatalf("Argumente: %v", a)
	}
	for i, want := range []string{"d1", "m1", "b1"} {
		if l, ok := a[i+1].([]string); !ok || len(l) != 1 || l[0] != want {
			t.Errorf("Argument %d = %v, erwartet [%s]", i+5, a[i+1], want)
		}
	}
	if !strings.Contains(c, "r.created_by = $4::uuid") || !strings.Contains(c, "ANY($5)") ||
		!strings.Contains(c, "r.infrastructure_id = ANY($6::uuid[])") || !strings.Contains(c, "r.infrastructure_id <> ALL($7::uuid[])") {
		t.Errorf("Platzhalter falsch zugeordnet: %s", c)
	}
	// ohne Beteiligung (Import-Zuordnungen): kein Benutzer-Platzhalter
	c, a = sightInfraCond(&deptScope{UserID: "u1", Departments: []string{"d1"}, Blocked: []string{"b1"}}, "m", 2)
	sightPlaceholdersOK(t, "sightInfraCond", c, a, 2)
	if len(a) != 2 || strings.Contains(c, "created_by") || !strings.Contains(c, "m.infrastructure_id <> ALL($4::uuid[])") {
		t.Errorf("sightInfraCond: %s %v", c, a)
	}
}

// TestInfraRecordsCTEPlaceholders: der Reiter „Vorgänge“ rechnet die Sicht je Anlage vorab; seine
// Platzhalter müssen ab $8 lückenlos zu den Argumenten passen, Beteiligte nie ohne Sperrteil.
func TestInfraRecordsCTEPlaceholders(t *testing.T) {
	cases := map[string]*deptScope{
		"ohne":                          nil,
		"nur Abteilung":                 {UserID: "u1", Departments: []string{"d1"}},
		"nur Sperre (All)":              {UserID: "u1", All: true, Blocked: []string{"b1"}},
		"Abteilung + Sperre + Mitglied": {UserID: "u1", Departments: []string{"d1"}, Blocked: []string{"b1"}, Member: []string{"m1"}},
		"Broken mit Abteilung":          {UserID: "u1", Departments: []string{"d1"}, Broken: true},
		"Broken (All)":                  {UserID: "u1", All: true, Broken: true},
	}
	for name, s := range cases {
		cte, args := infraRecordsCTE(s)
		seen := map[int]bool{}
		for _, m := range sightPlaceholderRe.FindAllStringSubmatch(cte, -1) {
			k, _ := strconv.Atoi(m[1])
			seen[k] = true
		}
		if len(seen) != 7+len(args) {
			t.Errorf("%s: %d Platzhalter, %d Argumente", name, len(seen), 7+len(args))
		}
		for k := 1; k <= 7+len(args); k++ {
			if !seen[k] {
				t.Errorf("%s: $%d fehlt", name, k)
			}
		}
		switch {
		case s == nil:
			if strings.Contains(cte, " vis ") || len(args) != 0 {
				t.Errorf("%s: ohne Sicht keine Einschränkung: %v", name, args)
			}
		case !s.All:
			if !strings.Contains(cte, "IN (SELECT id FROM unlocked)") || args[len(args)-1] != "u1" {
				t.Errorf("%s: Beteiligte nur mit Sperrteil, Benutzer zuletzt: %v", name, args)
			}
			if s.Broken && !strings.Contains(cte, "x.infrastructure_id IS NULL") {
				t.Errorf("%s: Ladefehler muss alle Anlagen sperren", name)
			}
		}
	}
}

func TestIDSight(t *testing.T) {
	var none *idSight
	if !none.OK("x") || none.SQL("r.id::text", new([]any)) != "" {
		t.Error("nil muss alles zeigen")
	}
	allow := &idSight{allow: map[string]bool{"a": true}}
	if !allow.OK("a") || allow.OK("b") {
		t.Error("Liste")
	}
	args := []any{1, 2}
	if got := allow.SQL("r.id::text", &args); got != " AND r.id::text = ANY($3)" || len(args) != 3 {
		t.Errorf("Liste SQL: %q %v", got, args)
	}
	empty := &idSight{allow: map[string]bool{}}
	if empty.OK("a") {
		t.Error("leere Liste zeigt nichts")
	}
	deny := &idSight{deny: map[string]bool{"x": true}}
	if deny.OK("x") || !deny.OK("y") {
		t.Error("Ausschluss")
	}
	args = nil
	if got := deny.SQL("r.id::text", &args); got != " AND NOT (r.id::text = ANY($1))" || len(args) != 1 {
		t.Errorf("Ausschluss SQL: %q %v", got, args)
	}
	args = nil
	if got := (&idSight{deny: map[string]bool{}}).SQL("r.id::text", &args); got != "" || len(args) != 0 {
		t.Errorf("leerer Ausschluss: %q", got)
	}
	// Liste für Aufrufer, die eine Menge brauchen: nur Ausschlüsse ergeben (fail-closed) nichts
	if m := deny.allowSet(); m == nil || len(m) != 0 {
		t.Errorf("allowSet bei Ausschlüssen: %v", m)
	}
	if none.allowSet() != nil || !allow.allowSet()["a"] {
		t.Error("allowSet")
	}
}

// constructionAllow liest testdata/construction_allow.txt: „datei.go  Grund“, Muster wie terminal_*.go erlaubt.
func constructionAllow(t *testing.T) map[string]string {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", "construction_allow.txt"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	out := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, why, _ := strings.Cut(line, " ")
		if strings.TrimSpace(why) == "" {
			t.Errorf("construction_allow.txt: %s ohne Grund", name)
		}
		out[name] = strings.TrimSpace(why)
	}
	return out
}

func allowedFile(allow map[string]string, file string) bool {
	for pat := range allow {
		if ok, _ := filepath.Match(pat, file); ok {
			return true
		}
	}
	return false
}

// deptScopeFieldReads: Stellen, an denen field eines deptScope gelesen wird (ohne Typprüfung:
// Namen, die als deptScope deklariert sind oder aus den bekannten Funktionen kommen).
func deptScopeFieldReads(fset *token.FileSet, f *ast.File, field string, scopeFields map[string]bool) []string {
	scopeVars := map[string]bool{}
	isScopeType := func(e ast.Expr) bool {
		if st, ok := e.(*ast.StarExpr); ok {
			e = st.X
		}
		id, ok := e.(*ast.Ident)
		return ok && id.Name == "deptScope"
	}
	scopeFuncs := map[string]bool{"requestScope": true, "deptScopeFor": true, "deptScopeForErr": true, "scopeForUserID": true}
	ast.Inspect(f, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.Field:
			if isScopeType(x.Type) {
				for _, nm := range x.Names {
					scopeVars[nm.Name] = true
				}
			}
		case *ast.ValueSpec:
			if x.Type != nil && isScopeType(x.Type) {
				for _, nm := range x.Names {
					scopeVars[nm.Name] = true
				}
			}
		case *ast.AssignStmt:
			for i, rhs := range x.Rhs {
				if u, ok := rhs.(*ast.UnaryExpr); ok {
					rhs = u.X
				}
				switch r := rhs.(type) {
				case *ast.CallExpr:
					name := ""
					switch fn := r.Fun.(type) {
					case *ast.SelectorExpr:
						name = fn.Sel.Name
					case *ast.Ident:
						name = fn.Name
					}
					if scopeFuncs[name] && i < len(x.Lhs) {
						if id, ok := x.Lhs[i].(*ast.Ident); ok {
							scopeVars[id.Name] = true
						}
					}
				case *ast.CompositeLit:
					if isScopeType(r.Type) && i < len(x.Lhs) {
						if id, ok := x.Lhs[i].(*ast.Ident); ok {
							scopeVars[id.Name] = true
						}
					}
				}
			}
		}
		return true
	})
	var out []string
	ast.Inspect(f, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != field {
			return true
		}
		hit := false
		switch x := sel.X.(type) {
		case *ast.Ident:
			hit = scopeVars[x.Name]
		case *ast.SelectorExpr:
			hit = scopeFields[x.Sel.Name]
		case *ast.CallExpr:
			switch fn := x.Fun.(type) {
			case *ast.SelectorExpr:
				hit = scopeFuncs[fn.Sel.Name]
			case *ast.Ident:
				hit = scopeFuncs[fn.Name]
			}
		}
		if hit {
			out = append(out, fset.Position(sel.Pos()).String())
		}
		return true
	})
	return out
}

// TestSightSQLEverywhere: Abteilungsgrenze und Bau-Sperre stehen nur in dept_scope.go (sightSQL,
// sightCond, idSight); Dateien, die selbst nach Abteilungen von Anlagen fragen, stehen mit Grund
// in testdata/construction_allow.txt oder nutzen sightSQL/sightCond.
func TestSightSQLEverywhere(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(files)
	allow := constructionAllow(t)
	for pat := range allow {
		if m, _ := filepath.Glob(pat); len(m) == 0 {
			t.Errorf("construction_allow.txt: %s passt auf keine Datei", pat)
		}
	}
	fset := token.NewFileSet()
	parsed := map[string]*ast.File{}
	// Felder vom Typ deptScope (z. B. copilotData.scope) im ganzen Paket
	scopeFields := map[string]bool{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		af, err := parser.ParseFile(fset, f, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		parsed[f] = af
		ast.Inspect(af, func(n ast.Node) bool {
			if st, ok := n.(*ast.StructType); ok {
				for _, fl := range st.Fields.List {
					typ := fl.Type
					if s, ok := typ.(*ast.StarExpr); ok {
						typ = s.X
					}
					if id, ok := typ.(*ast.Ident); ok && id.Name == "deptScope" {
						for _, nm := range fl.Names {
							scopeFields[nm.Name] = true
						}
					}
				}
			}
			return true
		})
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		src := string(b)
		if strings.Contains(src, "scopeSQL(") {
			t.Errorf("%s: scopeSQL gibt es nicht mehr – sightSQL nehmen", f)
		}
		if f == "dept_scope.go" {
			continue
		}
		for _, old := range []string{"scopeCond(", "scopeWhere("} {
			if strings.Contains(src, old) {
				t.Errorf("%s: %s nur in dept_scope.go – sightCond nehmen", f, old)
			}
		}
		for _, pos := range deptScopeFieldReads(fset, parsed[f], "Departments", scopeFields) {
			t.Errorf("%s: .Departments eines deptScope gelesen – sightSQL/sightCond nehmen", pos)
		}
		if sqlMentions(src, "infrastructure_department") && !allowedFile(allow, f) &&
			!strings.Contains(src, "sightSQL(") && !strings.Contains(src, "sightCond(") && !strings.Contains(src, "sightLockCond(") {
			t.Errorf("%s: fragt infrastructure_department ab, ohne sightSQL/sightCond und ohne Eintrag in testdata/construction_allow.txt", f)
		}
	}
}

// sqlMentions: kommt word außerhalb von Zeilenkommentaren vor?
func sqlMentions(src, word string) bool {
	for _, line := range strings.Split(src, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "//") {
			continue
		}
		if strings.Contains(line, word) {
			return true
		}
	}
	return false
}

// Der Wächter selbst: er erkennt das Lesen von .Departments auf den üblichen Wegen.
func TestSightSQLEverywhereDetects(t *testing.T) {
	src := `package web
type holder struct{ scope *deptScope }
func a(h *Handler, r *http.Request) { s := h.requestScope(r); _ = s.Departments }
func b(s *deptScope) { _ = s.Departments }
func c(d *holder) { _ = d.scope.Departments }
func d(h *Handler, r *http.Request) { _ = h.requestScope(r).Departments }
func e() { var s *deptScope; _ = s.Departments }
func ok(x struct{ Departments []string }) { _ = x.Departments }
`
	fset := token.NewFileSet()
	af, err := parser.ParseFile(fset, "probe.go", src, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	if got := deptScopeFieldReads(fset, af, "Departments", map[string]bool{"scope": true}); len(got) != 5 {
		t.Fatalf("erkannt: %v", got)
	}
}
