package web

import (
	"fmt"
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

// allowEntry: eine Zeile aus testdata/construction_allow.txt.
type allowEntry struct {
	target string // „Aufgabe N“, „B2“ oder „kein Vorgang“
	why    string
}

// allowTargetRe: erlaubte Zielangaben. Aufgabe 12 prüft später, dass nur „B2“ und „kein Vorgang“ bleiben.
var allowTargetRe = regexp.MustCompile(`^(Aufgabe ([1-9]|1[0-3])|B2|kein Vorgang)$`)

// parseConstructionAllow: „datei.go<TAB>Ziel<TAB>Grund“ je Zeile, Muster wie terminal_*.go erlaubt,
// Leerzeilen und #-Zeilen übersprungen. Fehler: falsche Spaltenzahl, unbekanntes Ziel, leerer
// Grund, ungültiges Muster, doppelte Datei.
func parseConstructionAllow(src string) (map[string]allowEntry, []string) {
	out := map[string]allowEntry{}
	var errs []string
	for i, line := range strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n") {
		if strings.TrimSpace(line) == "" || strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		cols := strings.Split(line, "\t")
		if len(cols) != 3 {
			errs = append(errs, fmt.Sprintf("Zeile %d: erwartet „datei<TAB>Ziel<TAB>Grund“, gefunden %d Spalten", i+1, len(cols)))
			continue
		}
		name, target, why := strings.TrimSpace(cols[0]), strings.TrimSpace(cols[1]), strings.TrimSpace(cols[2])
		switch {
		case !strings.HasSuffix(name, ".go"):
			errs = append(errs, fmt.Sprintf("Zeile %d: %q ist keine .go-Datei", i+1, name))
		case !allowTargetRe.MatchString(target):
			errs = append(errs, fmt.Sprintf("Zeile %d: %s: Ziel %q – erlaubt „Aufgabe N“, „B2“, „kein Vorgang“", i+1, name, target))
		case why == "":
			errs = append(errs, fmt.Sprintf("Zeile %d: %s ohne Grund", i+1, name))
		default:
			if _, err := filepath.Match(name, ""); err != nil {
				errs = append(errs, fmt.Sprintf("Zeile %d: Muster %q: %v", i+1, name, err))
			} else if _, dup := out[name]; dup {
				errs = append(errs, fmt.Sprintf("Zeile %d: %s doppelt", i+1, name))
			} else {
				out[name] = allowEntry{target: target, why: why}
			}
		}
	}
	return out, errs
}

// constructionAllow liest testdata/construction_allow.txt (parseConstructionAllow).
func constructionAllow(t *testing.T) map[string]allowEntry {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "construction_allow.txt"))
	if err != nil {
		t.Fatal(err)
	}
	allow, errs := parseConstructionAllow(string(b))
	for _, e := range errs {
		t.Errorf("construction_allow.txt: %s", e)
	}
	return allow
}

func allowedFile(allow map[string]allowEntry, file string) bool {
	for pat := range allow {
		if ok, _ := filepath.Match(pat, file); ok {
			return true
		}
	}
	return false
}

// sightRecordTables: Vorgangstabellen mit Anlage, für die die Bau-Sperre gilt – aus dem Bestand
// (scopeTables ohne constructionExempt), nicht von Hand.
func sightRecordTables() []string {
	var out []string
	for rt, st := range scopeTables {
		if _, exempt := constructionExempt[rt]; !exempt {
			out = append(out, st.table)
		}
	}
	sort.Strings(out)
	return out
}

// Freigaben: Wer eine davon benutzt, hält sich an die zentrale Sichtregel.
var (
	sightInfraOK  = []string{"sightSQL(", "sightCond(", "sightLockCond(", "sightLockExpr(", "sightInfraCond("}
	sightRecordOK = append(append([]string{}, sightInfraOK...), "idSight", "scopeAllowedIDs(", "recordInScope")
)

// stripLineComments: Quelltext ohne reine Kommentarzeilen.
func stripLineComments(src string) string {
	lines := strings.Split(src, "\n")
	out := lines[:0]
	for _, l := range lines {
		if !strings.HasPrefix(strings.TrimSpace(l), "//") {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

func containsAny(src string, words []string) bool {
	for _, w := range words {
		if strings.Contains(src, w) {
			return true
		}
	}
	return false
}

// sightNeeds: braucht src einen Eintrag in construction_allow.txt? infra = fragt
// infrastructure_department ohne sightSQL/sightCond/sightLockCond/sightInfraCond; records = die
// abgefragten Vorgangstabellen (FROM/JOIN), wenn keine der Freigaben aus sightRecordOK vorkommt.
func sightNeeds(src string, tables []string) (infra bool, records []string) {
	code := stripLineComments(src)
	infra = strings.Contains(code, "infrastructure_department") && !containsAny(code, sightInfraOK)
	if containsAny(code, sightRecordOK) {
		return infra, nil
	}
	re := regexp.MustCompile(`(?i)\b(?:FROM|JOIN)\s+(` + strings.Join(tables, "|") + `)\b`)
	seen := map[string]bool{}
	for _, m := range re.FindAllStringSubmatch(code, -1) {
		t := strings.ToLower(m[1])
		if !seen[t] {
			seen[t] = true
			records = append(records, t)
		}
	}
	sort.Strings(records)
	return infra, records
}

// allowProblems: Einträge, die auf keine Datei passen oder keine Datei mehr brauchen (veraltet).
// needed = Dateien (ohne _test.go), die einen Eintrag brauchen; files = alle Dateien ohne _test.go.
func allowProblems(allow map[string]allowEntry, files []string, needed map[string]bool) []string {
	var out []string
	pats := make([]string, 0, len(allow))
	for p := range allow {
		pats = append(pats, p)
	}
	sort.Strings(pats)
	for _, p := range pats {
		matched, used := false, false
		for _, f := range files {
			if ok, _ := filepath.Match(p, f); ok {
				matched = true
				used = used || needed[f]
			}
		}
		switch {
		case !matched:
			out = append(out, p+": passt auf keine Datei – Eintrag entfernen")
		case !used:
			out = append(out, p+": veraltet – die Datei braucht keinen Eintrag mehr (nutzt die Sichtregel oder fragt nichts mehr ab)")
		}
	}
	return out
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
// sightCond, idSight). Jede Datei, die selbst nach Abteilungen von Anlagen fragt oder eine
// Vorgangstabelle mit Anlage abfragt (sightRecordTables), nutzt die Sichtregel oder steht mit
// Zielaufgabe und Grund in testdata/construction_allow.txt; veraltete und unbekannte Einträge
// sind Fehler.
func TestSightSQLEverywhere(t *testing.T) {
	all, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(all)
	var files []string
	for _, f := range all {
		if !strings.HasSuffix(f, "_test.go") {
			files = append(files, f)
		}
	}
	allow := constructionAllow(t)
	tables := sightRecordTables()
	if len(tables) < 5 {
		t.Fatalf("Vorgangstabellen aus scopeTables: %v", tables)
	}
	needed := map[string]bool{}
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
		infra, recs := sightNeeds(src, tables)
		if !infra && len(recs) == 0 {
			continue
		}
		needed[f] = true
		if allowedFile(allow, f) {
			continue
		}
		if infra {
			t.Errorf("%s: fragt infrastructure_department ab, ohne sightSQL/sightCond und ohne Eintrag in testdata/construction_allow.txt", f)
		}
		if len(recs) > 0 {
			t.Errorf("%s: fragt %s ab, ohne Sichtregel (sightSQL, sightCond, sightInfraCond, idSight, scopeAllowedIDs, recordInScope…) und ohne Eintrag in testdata/construction_allow.txt", f, strings.Join(recs, ", "))
		}
	}
	// Die Liste gilt auch für TestRecordPermThroughSight: eine Zeile ist erst veraltet, wenn keiner
	// der beiden Wächter sie braucht.
	for f := range recordPermNeeds(t, files) {
		needed[f] = true
	}
	for _, p := range allowProblems(allow, files, needed) {
		t.Errorf("construction_allow.txt: %s", p)
	}
}

// sightLockExpr: Sperrteil für einen Ausdruck – einmal ausgewertet, Platzhalter ab $n+1.
func TestSightLockExpr(t *testing.T) {
	if c, a := sightLockExpr(nil, "x.y", 3); c != "" || a != nil {
		t.Errorf("nil: %q %v", c, a)
	}
	if c, a := sightLockExpr(&deptScope{All: true}, "x.y", 3); c != "" || a != nil {
		t.Errorf("ohne Sperre: %q %v", c, a)
	}
	if c, a := sightLockExpr(&deptScope{Broken: true, Blocked: []string{"b"}}, "x.y", 3); c != "((x.y) IS NULL)" || a != nil {
		t.Errorf("Ladefehler: %q %v", c, a)
	}
	c, a := sightLockExpr(&deptScope{Blocked: []string{"b"}}, "CASE x END", 3)
	if c != "COALESCE((CASE x END) <> ALL($4::uuid[]), true)" || len(a) != 1 {
		t.Errorf("gesperrt: %q %v", c, a)
	}
	sightPlaceholdersOK(t, "sightLockExpr", c, a, 3)
}

// timeRecLockSQL: Sperre über den Vorgang der Buchung – mit geladener Liste der gesperrten Ziele,
// ohne sie als Menge aller Arten mit Anlage in SQL, bei Ladefehler des Bau-Stands über den
// Ausdruck (jeder Vorgang mit Anlage gesperrt).
func TestTimeRecLockSQL(t *testing.T) {
	if c, a := timeRecLockSQL(&deptScope{All: true}, nil, "te", 2); c != "" || a != nil {
		t.Errorf("ohne Sperre: %q %v", c, a)
	}
	for _, recs := range [][]string{nil, {"r"}} {
		if c, a := timeRecLockSQL(&deptScope{Broken: true}, recs, "te", 2); c != "(("+timeRecInfraSQL("te")+") IS NULL)" || a != nil {
			t.Errorf("Ladefehler: %q %v", c, a)
		}
	}
	withKinds := func(name, c string) {
		for _, k := range timeRefInfra {
			if in := strings.Contains(c, "'"+k.ref+"'"); in != (k.table != "" || k.self) {
				t.Errorf("%s: %s genannt = %v: %s", name, k.ref, in, c)
			}
		}
	}
	c, a := timeRecLockSQL(&deptScope{Blocked: []string{"b"}}, nil, "te", 2)
	withKinds("Menge in SQL", c)
	if !strings.HasPrefix(c, "COALESCE((te.ref_type::text, te.ref_id) NOT IN (") || len(a) != 1 {
		t.Errorf("Menge in SQL: %q %v", c, a)
	}
	sightPlaceholdersOK(t, "timeRecLockSQL", c, a, 2)
	c, a = timeRecLockSQL(&deptScope{Blocked: []string{"b"}}, []string{"r1", "r2"}, "ws", 2)
	withKinds("geladene Liste", c)
	if !strings.Contains(c, "ws.ref_id IS NULL OR ws.ref_id <> ALL($3::uuid[])") || len(a) != 1 {
		t.Errorf("geladene Liste: %q %v", c, a)
	}
	sightPlaceholdersOK(t, "timeRecLockSQL", c, a, 2)
	// geladen, aber leer (keine Vorgänge): die Liste bleibt eine Liste, nie die Unterabfrage
	if c, _ := timeRecLockSQL(&deptScope{Blocked: []string{"b"}}, []string{}, "te", 0); strings.Contains(c, "SELECT") {
		t.Errorf("leere geladene Liste: %q", c)
	}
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

	// Vorgangstabellen und infrastructure_department
	tables := sightRecordTables()
	for _, want := range []string{"faults", "tickets", "tasks", "maintenance_tasks", "setup_times", "downtimes"} {
		if !containsAny(strings.Join(tables, " ")+" ", []string{want + " "}) {
			t.Errorf("Vorgangstabelle %s fehlt in %v", want, tables)
		}
	}
	for _, exempt := range []string{"projects", "it_assets", "energy_meters"} {
		if containsAny(strings.Join(tables, " ")+" ", []string{exempt + " "}) {
			t.Errorf("%s ist von der Bau-Sperre ausgenommen, steht aber in %v", exempt, tables)
		}
	}
	for _, c := range []struct {
		name, src string
		infra     bool
		recs      string
	}{
		{"Liste", "q := `SELECT id FROM faults f WHERE f.status = 'open'`", false, "faults"},
		{"über Zeilen", "q := `SELECT t.id\n\t\tFROM\n\t\ttickets t`", false, "tickets"},
		{"JOIN, klein", "q := `select 1 from x join maintenance_tasks m on true`", false, "maintenance_tasks"},
		{"mehrere", "a := `FROM tasks a`; b := `FROM setup_times s JOIN downtimes d ON true`", false, "downtimes,setup_times,tasks"},
		{"ähnliche Namen", "q := `FROM task_assignees a JOIN ticket_comments c ON true JOIN faults_x f ON true`", false, ""},
		{"Kommentar", "// SELECT id FROM tickets\nx := 1", false, ""},
		{"mit sightSQL", "q := `FROM tickets t`; c, a := sightSQL(s, \"ticket\", \"t\", 0)", false, ""},
		{"mit idSight", "var v idSight; q := `FROM faults f`", false, ""},
		{"mit scopeAllowedIDs", "ok := h.scopeAllowedIDs(r, \"task\"); q := `FROM tasks t`", false, ""},
		{"mit recordInScope", "ok := h.recordInScopeErr(r, \"fault\", id); q := `FROM faults f`", false, ""},
		{"ausgenommene Art", "q := `FROM projects p JOIN it_assets a ON true`", false, ""},
		{"Abteilung", "q := `JOIN infrastructure_department idp ON true`", true, ""},
		{"Abteilung mit Sperrteil", "q := `JOIN infrastructure_department idp ON true`; c, _ := sightLockCond(s, \"x\", 0)", false, ""},
		{"Vorgang mit Sperrausdruck", "q := `FROM faults f`; c, _ := sightLockExpr(s, \"f.infrastructure_id\", 0)", false, ""},
		{"Abteilung mit recordInScope", "ok := h.recordInScope(r, \"fault\", id); q := `JOIN infrastructure_department idp ON true`", true, ""},
	} {
		infra, recs := sightNeeds(c.src, tables)
		if infra != c.infra || strings.Join(recs, ",") != c.recs {
			t.Errorf("%s: infra=%v recs=%v, erwartet infra=%v recs=%q", c.name, infra, recs, c.infra, c.recs)
		}
	}

	// Ausnahmeliste: Format, Ziele, veraltete und unbekannte Einträge
	allow, errs := parseConstructionAllow("# Kopf\n\n" +
		"a.go\tAufgabe 12\tListe\n" +
		"b_*.go\tB2\tTerminals\n" +
		"c.go\tkein Vorgang\tQuelle\n" +
		"d.go  Aufgabe 4  alt mit Leerzeichen\n" +
		"e.go\tAufgabe 99\tGrund\n" +
		"f.go\tspäter\tGrund\n" +
		"g.go\tB2\t \n" +
		"a.go\tB2\tdoppelt\n" +
		"h.txt\tB2\tkeine Go-Datei\n" +
		"[.go\tB2\tkaputtes Muster\n")
	if len(allow) != 3 || allow["a.go"] != (allowEntry{"Aufgabe 12", "Liste"}) || allow["b_*.go"].target != "B2" || allow["c.go"].target != "kein Vorgang" {
		t.Errorf("gelesen: %v", allow)
	}
	if len(errs) != 7 {
		t.Errorf("Fehler: %d %v", len(errs), errs)
	}
	probs := allowProblems(allow, []string{"a.go", "b_1.go", "b_2.go", "c.go", "x.go"}, map[string]bool{"a.go": true, "b_2.go": true})
	if strings.Join(probs, "|") != "c.go: veraltet – die Datei braucht keinen Eintrag mehr (nutzt die Sichtregel oder fragt nichts mehr ab)" {
		t.Errorf("veraltet: %v", probs)
	}
	if probs := allowProblems(map[string]allowEntry{"weg.go": {"B2", "x"}}, []string{"a.go"}, nil); len(probs) != 1 || !strings.Contains(probs[0], "passt auf keine Datei") {
		t.Errorf("unbekannt: %v", probs)
	}
}
