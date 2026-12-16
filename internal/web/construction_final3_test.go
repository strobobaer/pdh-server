package web

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// R3: scopePeople lehnt Aliase ab, die die Beteiligtenklausel selbst vergibt (record_assignees ra,
// project_members pm, user_group_members gm) – sonst entsteht „ra.ref_id = ra.id“ und die Abfrage
// scheitert.
func TestScopePeopleRejectsInnerAlias(t *testing.T) {
	task := scopeTables["task"]
	if got := scopeInnerAliases(task); !strings.Contains(strings.Join(got, ","), "ra") {
		t.Fatalf("Aliase der Aufgaben-Beteiligten nicht erkannt: %v", got)
	}
	if !scopeInnerAlias(task, "idp") { // Abteilungsklausel von sightCond
		t.Error("idp (Abteilungsklausel von sightCond) fehlt unter den vergebenen Aliasen")
	}
	for kind, st := range scopeTables {
		for _, a := range scopeInnerAliases(st) {
			func() {
				defer func() {
					if recover() == nil {
						t.Errorf("%s: scopePeople(%q) nimmt einen Alias der eigenen Beteiligtenklausel an", kind, a)
					}
				}()
				_ = scopePeople(st, a, 1)
			}()
		}
		// ein freier Alias geht, die Klausel bleibt ohne den fremden Alias
		if cond := scopePeople(st, "tk", 1); st.people != "" && !strings.Contains(cond, "tk.") {
			t.Errorf("%s: scopePeople(tk) = %q", kind, cond)
		}
	}
}

// sightCallNames: Hilfen, die einen Tabellenalias in eine Sicht-Bedingung einsetzen.
var sightCallNames = map[string]bool{
	"sightCond": true, "sightSQL": true, "partnerCond": true, "sightInfraCond": true, "sightLockCond": true,
	"scopePeople": true, "allowedIDsFor": true, "histPeople": true, "histInlineCond": true,
	"recScopeAt": true, "infraHistoryScope": true,
}

// innerAliasCalls: Aufrufe der Sicht-Hilfen in src, in deren Argumenten (auch verschachtelt) ein
// Textliteral steht, das eine Beteiligten- oder Abteilungsklausel schon als Alias vergibt.
func innerAliasCalls(fset *token.FileSet, af *ast.File, inner map[string]bool) []string {
	var out []string
	ast.Inspect(af, func(n ast.Node) bool {
		c, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		name := ""
		switch f := c.Fun.(type) {
		case *ast.Ident:
			name = f.Name
		case *ast.SelectorExpr:
			name = f.Sel.Name
		}
		if !sightCallNames[name] {
			return true
		}
		for _, a := range c.Args {
			ast.Inspect(a, func(x ast.Node) bool {
				if l, ok := x.(*ast.BasicLit); ok && l.Kind == token.STRING {
					if v, err := strconv.Unquote(l.Value); err == nil && inner[strings.ToLower(v)] {
						out = append(out, fset.Position(l.Pos()).String()+": "+name+" – Alias "+strconv.Quote(v)+" ist in einer Klausel schon vergeben")
					}
				}
				return true
			})
		}
		return true
	})
	return out
}

func innerAliasSet() map[string]bool {
	inner := map[string]bool{}
	for _, st := range scopeTables {
		for _, a := range scopeInnerAliases(st) {
			inner[strings.ToLower(a)] = true
		}
	}
	return inner
}

// R3/B3: keine Stelle ruft die Sicht mit einem Alias auf, den eine Klausel selbst vergibt (Beteiligte,
// Abteilungsklausel idp). Gelesen mit go/ast, damit Klammern und verschachtelte Argumente nicht täuschen.
func TestNoSightCallWithInnerAlias(t *testing.T) {
	inner := innerAliasSet()
	files, _ := filepath.Glob("*.go")
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		fset := token.NewFileSet()
		af, err := parser.ParseFile(fset, f, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		for _, msg := range innerAliasCalls(fset, af, inner) {
			t.Errorf("%s", msg)
		}
	}
}

// B3: der Wächter schlägt an – auch bei Klammern in den Argumenten und den Hilfen der Historie.
func TestInnerAliasGuardNegative(t *testing.T) {
	inner := innerAliasSet()
	cases := []struct {
		name, call string
		want       int
	}{
		{"einfach", `sightCond(s, "ra", 1)`, 1},
		{"Klammern vorher", `sightCond(f(a, b), "ra", 1)`, 1},
		{"verschachtelt", `scopePeople(st, strings.ToLower("ra"), 1)`, 1},
		{"histPeople", `histPeople("task", "ra", 1)`, 1},
		{"histInlineCond", `histInlineCond(kind, "pm", 1)`, 1},
		{"recScopeAt", `recScopeAt(kind, "gm", 1, 2)`, 1},
		{"infraHistoryScope", `infraHistoryScope(kind, "ra", 1)`, 1},
		{"idp", `sightLockCond(s, "idp", 0)`, 1},
		{"freier Alias", `histPeople("task", "tk", 1)`, 0},
	}
	for _, c := range cases {
		fset := token.NewFileSet()
		af, err := parser.ParseFile(fset, "x.go", "package web\nfunc f() { _ = "+c.call+" }\n", parser.SkipObjectResolution)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got := innerAliasCalls(fset, af, inner); len(got) != c.want {
			t.Errorf("%s: %d Funde statt %d: %v", c.name, len(got), c.want, got)
		}
	}
}